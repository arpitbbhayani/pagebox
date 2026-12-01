package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/server"
	"github.com/arpitbhayani/pagebox/internal/storage"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

var storageNew = storage.New

func init() {
	pushCmd.Flags().BoolP("force", "f", false, "overwrite remote objects even if remote changed")
}

var pushCmd = &cobra.Command{
	Use:   "push [id]",
	Short: "Update remote storage with local commits",
	Long: `Pushes all unpushed local commits (adds, edits, renames, and deletions) to remote storage and regenerates index.html.
Refuses to overwrite remote changes unless --force is passed.`,
	Run: func(cmd *cobra.Command, args []string) {
		force, _ := cmd.Flags().GetBool("force")

		cfg, err := pbconfig.Load()
		if err != nil {
			ui.PrintErr("failed to load config", err.Error(), nil)
			os.Exit(1)
		}

		idx, err := index.NewStore()
		if err != nil {
			ui.PrintErr("failed to open index", err.Error(), nil)
			os.Exit(1)
		}

		r, err := repo.NewStore()
		if err != nil {
			ui.PrintErr("failed to open repository store", err.Error(), nil)
			os.Exit(1)
		}

		unpushed := r.UnpushedCommits()
		if len(unpushed) == 0 {
			ui.PrintOk("everything up to date", "", nil)
			ws := computeWorkingStatus(cfg.DocsDir, r, idx)
			if len(ws.Staged) > 0 {
				ui.Hint("you have staged changes; commit them before pushing:", nil)
				ui.Command(`pagebox commit -m "your message"`, nil)
			} else if len(ws.UnstagedModified) > 0 || len(ws.UnstagedDeleted) > 0 || len(ws.Untracked) > 0 {
				ui.Hint("you have uncommitted local changes:", nil)
				ui.Command(`pagebox add -A && pagebox commit -m "your message"`, nil)
			}
			return
		}

		store, err := storageNew(cfg)
		if err != nil {
			ui.PrintErr("failed to init storage", err.Error(), nil)
			os.Exit(1)
		}

		// Reconcile remote metadata so index.html includes all remote files
		reconcileRemoteMetadata(cfg, store, idx)

		filterID := ""
		if len(args) > 0 {
			filterID = index.TrimDocExt(cleanKey(args[0]))
		}

		if err := pushCommits(unpushed, filterID, force, cfg, store, r, idx); err != nil {
			if errors.Is(err, storage.ErrPreconditionFailed) {
				os.Exit(3)
			}
			os.Exit(2)
		}

		if filterID == "" {
			head := unpushed[len(unpushed)-1]
			if err := r.MarkPushed(head.ID); err != nil {
				ui.PrintWarn("pushed to remote, but failed to update remote_head", err.Error(), nil)
			}
		}

		// Update index.html and robots.txt locally and push to remote storage
		updateAndPushIndexHTML(cfg, store, idx)
	},
}

type pushOp struct {
	id       string
	key      string
	op       repo.ChangeOp
	oldID    string
	oldKey   string
	blobHash string
	size     int64
}

// collapseCommitChanges reduces a chronological list of unpushed commits into the minimal
// set of remote operations to apply to S3.
func collapseCommitChanges(commits []repo.Commit) (puts []pushOp, deletes []pushOp) {
	putMap := make(map[string]pushOp)
	delMap := make(map[string]pushOp)

	for _, c := range commits {
		for _, ch := range c.Changes {
			switch ch.Op {
			case repo.OpAdd, repo.OpModify:
				delete(delMap, ch.Key)
				putMap[ch.ID] = pushOp{
					id:       ch.ID,
					key:      ch.Key,
					op:       ch.Op,
					blobHash: ch.BlobHash,
					size:     ch.Size,
				}
			case repo.OpDelete:
				if prev, ok := putMap[ch.ID]; ok {
					delete(putMap, ch.ID)
					if prev.op == repo.OpAdd {
						// Added and deleted within the same unpushed window: nothing to delete remotely.
						continue
					}
					if prev.op == repo.OpRename && prev.oldKey != "" {
						delMap[prev.oldKey] = pushOp{id: prev.oldID, key: prev.oldKey, op: repo.OpDelete}
						continue
					}
				}
				delMap[ch.Key] = pushOp{id: ch.ID, key: ch.Key, op: repo.OpDelete}
			case repo.OpRename:
				origOldID, origOldKey := ch.OldID, ch.OldKey
				wasAddedLocally := false
				if prev, ok := putMap[ch.OldID]; ok {
					delete(putMap, ch.OldID)
					if prev.op == repo.OpAdd {
						wasAddedLocally = true
					} else if prev.op == repo.OpRename {
						origOldID, origOldKey = prev.oldID, prev.oldKey
					}
				}
				delete(delMap, ch.Key)
				if wasAddedLocally {
					putMap[ch.ID] = pushOp{
						id:       ch.ID,
						key:      ch.Key,
						op:       repo.OpAdd,
						blobHash: ch.BlobHash,
						size:     ch.Size,
					}
				} else {
					putMap[ch.ID] = pushOp{
						id:       ch.ID,
						key:      ch.Key,
						op:       repo.OpRename,
						oldID:    origOldID,
						oldKey:   origOldKey,
						blobHash: ch.BlobHash,
						size:     ch.Size,
					}
					delMap[origOldKey] = pushOp{id: origOldID, key: origOldKey, op: repo.OpDelete}
				}
			}
		}
	}

	for _, p := range putMap {
		puts = append(puts, p)
	}
	for _, d := range delMap {
		deletes = append(deletes, d)
	}
	sort.Slice(puts, func(i, j int) bool { return puts[i].key < puts[j].key })
	sort.Slice(deletes, func(i, j int) bool { return deletes[i].key < deletes[j].key })
	return puts, deletes
}

func pushCommits(commits []repo.Commit, filterID string, force bool, cfg pbconfig.Config, store storage.Storage, r *repo.Store, idx *index.Store) error {
	puts, deletes := collapseCommitChanges(commits)

	for _, p := range puts {
		if filterID != "" && p.id != filterID {
			continue
		}
		if err := pushBlob(p, force, cfg, store, r, idx); err != nil {
			return err
		}
	}

	for _, d := range deletes {
		if filterID != "" && d.id != filterID {
			continue
		}
		sp := ui.NewSpinner(fmt.Sprintf("Removing %s", d.key))
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := store.Delete(ctx, d.key)
		cancel()
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			sp.Stop(false)
			ui.PrintErr("failed to delete remote key", fmt.Sprintf("%s: %v", d.key, err), nil)
			return err
		}
		_ = idx.Delete(d.id)
		sp.Stop(true)
		ui.PrintOk("deleted remotely", d.key, nil)
	}

	return nil
}

func pushBlob(p pushOp, force bool, cfg pbconfig.Config, store storage.Storage, r *repo.Store, idx *index.Store) error {
	var body *os.File
	var size int64
	var err error

	if p.blobHash != "" && r.HasBlob(p.blobHash) {
		body, size, err = r.OpenBlob(p.blobHash)
	} else {
		localPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(p.key))
		body, err = os.Open(localPath)
		if err == nil {
			if fi, serr := body.Stat(); serr == nil {
				size = fi.Size()
			}
		}
	}
	if err != nil {
		ui.PrintErr("could not open committed blob", fmt.Sprintf("%s: %v", p.key, err), nil)
		return err
	}
	defer body.Close()

	sp := ui.NewSpinner(fmt.Sprintf("Pushing %s", p.id))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	expectedEtag := ""
	if force {
		expectedEtag = storage.Overwrite
	} else if entry, ok := idx.Get(p.id); ok && p.op != repo.OpAdd && p.op != repo.OpRename {
		expectedEtag = entry.BaseETag
	}

	newEtag, err := store.Put(ctx, p.key, body, size, expectedEtag)
	if err != nil {
		sp.Stop(false)
		if errors.Is(err, storage.ErrPreconditionFailed) {
			_ = idx.Update(p.id, func(e *index.Entry) {
				e.State = index.StateDiverged
			})
			ui.PrintErr("push rejected: remote changed since your last sync", p.id, nil)
			ui.Command(fmt.Sprintf("pagebox pull %s", p.id), nil)
			return err
		}
		ui.PrintErr("push failed", fmt.Sprintf("%s: %v", p.id, err), nil)
		return err
	}

	_ = idx.Update(p.id, func(e *index.Entry) {
		e.ID = p.id
		e.Key = p.key
		e.State = index.StateCached
		e.BaseETag = newEtag
		e.RemoteETag = newEtag
		e.LocalSHA256 = p.blobHash
		e.Size = size
		e.LastSyncedAt = time.Now()
	})

	sp.Stop(true)
	ui.PrintOk("pushed document", p.id, nil)
	return nil
}

func reconcileRemoteMetadata(cfg pbconfig.Config, store storage.Storage, idx *index.Store) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	objects, err := store.List(ctx)
	if err != nil {
		return
	}
	syncRemoteToIndex(idx, objects)
}

func updateAndPushIndexHTML(cfg pbconfig.Config, store storage.Storage, idx *index.Store) {
	if err := server.WriteIndexFile(cfg, idx); err != nil {
		ui.PrintWarn("failed to update index.html", err.Error(), nil)
	}
	if err := server.WriteRobotsFile(cfg); err != nil {
		ui.PrintWarn("failed to update robots.txt", err.Error(), nil)
	}

	indexPath := filepath.Join(cfg.DocsDir, "index.html")
	if f, err := os.Open(indexPath); err == nil {
		if stat, err := f.Stat(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, _ = store.Put(ctx, "index.html", f, stat.Size(), "")
			cancel()
		}
		_ = f.Close()
	}

	robotsPath := filepath.Join(cfg.DocsDir, "robots.txt")
	if f, err := os.Open(robotsPath); err == nil {
		if stat, err := f.Stat(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, _ = store.Put(ctx, "robots.txt", f, stat.Size(), "")
			cancel()
		}
		_ = f.Close()
	}
}
