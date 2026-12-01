package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/server"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

var mvCmd = &cobra.Command{
	Use:   "mv <source>... <destination>",
	Short: "Move or rename documents and folders and stage the change",
	Long: `Renames a document or moves documents and folders locally and stages the rename for the next commit, like git mv.

A source is a document (by id or file name) or a folder. If the destination is
an existing folder, or ends with "/", sources are moved into it; otherwise the
single source is renamed to the destination. A destination without a document
extension keeps the source's extension.

Remote storage is not modified until you run 'pagebox commit' and 'pagebox push'.`,
	Args: cobra.MinimumNArgs(2),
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

		srcs, dst := args[:len(args)-1], args[len(args)-1]
		entries := idx.List()
		moves, err := planMoves(entries, srcs, dst, destIsDir(cfg.DocsDir, entries, dst))
		if err != nil {
			ui.PrintErr("cannot move", err.Error(), nil)
			os.Exit(1)
		}

		failed := 0
		for _, m := range moves {
			if err := moveDocLocal(m, force, cfg, r, idx); err != nil {
				ui.PrintErr("move failed", fmt.Sprintf("%s: %v", m.from.ID, err), nil)
				failed++
				continue
			}
			ui.PrintOk("moved", fmt.Sprintf("%s → %s", m.from.Key, m.toKey), nil)
		}

		if err := server.WriteIndexFile(cfg, idx); err != nil {
			ui.PrintWarn("failed to update index.html", err.Error(), nil)
		}
		_ = server.WriteRobotsFile(cfg)

		if failed > 0 {
			os.Exit(2)
		}
	},
}

// move is a planned relocation of one document to a new key.
type move struct {
	from  index.Entry
	toKey string
}

// destIsDir reports whether dst names a folder rather than a new file name.
func destIsDir(docsDir string, entries []index.Entry, dst string) bool {
	if strings.HasSuffix(dst, "/") {
		return true
	}
	clean := cleanKey(dst)
	if clean == "" {
		return true
	}
	if fi, err := os.Stat(filepath.Join(docsDir, filepath.FromSlash(clean))); err == nil && fi.IsDir() {
		return true
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Key, clean+"/") {
			return true
		}
	}
	return false
}

func cleanKey(p string) string {
	p = path.Clean("/" + filepath.ToSlash(strings.TrimSpace(p)))
	return strings.TrimPrefix(p, "/")
}

// planMoves resolves sources (documents or folders) against the index and computes
// the destination key of every affected document, rejecting conflicts.
func planMoves(entries []index.Entry, srcs []string, dst string, dstIsDir bool) ([]move, error) {
	if len(srcs) > 1 && !dstIsDir {
		return nil, fmt.Errorf("destination %q is not a folder", dst)
	}
	dstKey := cleanKey(dst)

	var moves []move
	for _, src := range srcs {
		s := cleanKey(src)
		if s == "" {
			return nil, fmt.Errorf("invalid source %q", src)
		}

		var file *index.Entry
		for i := range entries {
			e := entries[i]
			if e.Key == s || e.ID == s || index.TrimDocExt(e.Key) == index.TrimDocExt(s) {
				file = &entries[i]
				break
			}
		}

		if file != nil {
			target := dstKey
			if dstIsDir {
				target = path.Join(dstKey, path.Base(file.Key))
			} else if index.TrimDocExt(target) == target {
				target += path.Ext(file.Key)
			}
			moves = append(moves, move{from: *file, toKey: target})
			continue
		}

		prefix := s + "/"
		found := false
		base := dstKey
		if dstIsDir {
			base = path.Join(dstKey, path.Base(s))
		}
		if base == s || strings.HasPrefix(base+"/", prefix) {
			return nil, fmt.Errorf("cannot move %q into itself", src)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Key, prefix) {
				moves = append(moves, move{from: e, toKey: path.Join(base, strings.TrimPrefix(e.Key, prefix))})
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("no document or folder named %q", src)
		}
	}

	moving := make(map[string]bool, len(moves))
	for _, m := range moves {
		moving[m.from.Key] = true
	}
	taken := make(map[string]string)
	for _, e := range entries {
		if !moving[e.Key] {
			taken[index.TrimDocExt(e.Key)] = e.Key
		}
	}
	seen := make(map[string]bool)
	for _, m := range moves {
		id := index.TrimDocExt(m.toKey)
		if m.toKey == "" || strings.HasPrefix(m.toKey, "..") || index.IsIgnoredDoc(id, m.toKey) {
			return nil, fmt.Errorf("invalid destination %q", m.toKey)
		}
		if other, ok := taken[id]; ok {
			return nil, fmt.Errorf("%s already exists", other)
		}
		if seen[id] {
			return nil, fmt.Errorf("multiple documents would be moved to %s", m.toKey)
		}
		seen[id] = true
	}

	// A document may not share a name with a folder, ignoring extensions.
	var ids []string
	for _, e := range entries {
		if !moving[e.Key] {
			ids = append(ids, index.TrimDocExt(e.Key))
		}
	}
	for _, m := range moves {
		ids = append(ids, index.TrimDocExt(m.toKey))
	}
	for _, m := range moves {
		id := index.TrimDocExt(m.toKey)
		if other, clash := index.FolderConflict(id, ids); clash {
			return nil, fmt.Errorf("%s conflicts with %s: a file and a folder cannot share a name", m.toKey, other)
		}
	}

	sort.Slice(moves, func(i, j int) bool { return moves[i].from.Key < moves[j].from.Key })
	return moves, nil
}

// moveDocLocal relocates one document locally and stages the rename in repo.Store.
func moveDocLocal(m move, force bool, cfg pbconfig.Config, r *repo.Store, idx *index.Store) error {
	e := m.from
	if e.State == index.StatePlaceholder {
		return fmt.Errorf("not downloaded locally (run 'pagebox pull %s' first)", e.ID)
	}
	if e.State == index.StateDiverged && !force {
		return fmt.Errorf("diverged from remote (use --force to move your local copy)")
	}

	oldPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(e.Key))
	newPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(m.toKey))
	newID := index.TrimDocExt(m.toKey)

	if _, err := os.Stat(oldPath); err != nil {
		return fmt.Errorf("local file missing: %w", err)
	}
	if !force {
		if _, err := os.Stat(newPath); err == nil {
			return fmt.Errorf("%s already exists locally", m.toKey)
		}
	}

	hashHex, size, err := r.WriteBlobFromFile(oldPath)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(newPath), 0755); err != nil {
		return err
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		return err
	}
	pruneEmptyDirs(cfg.DocsDir, filepath.Dir(oldPath))

	// Update staging area
	prevStaged, wasStaged := r.GetStaged(e.ID)
	if wasStaged {
		_ = r.Unstage(e.ID)
	}
	if wasStaged && prevStaged.Op == repo.OpAdd {
		// Never committed yet: just stage as OpAdd under new ID/Key
		_ = r.Stage(repo.StagedChange{
			ID:       newID,
			Key:      m.toKey,
			Op:       repo.OpAdd,
			BlobHash: hashHex,
			Size:     size,
			StagedAt: time.Now(),
		})
	} else {
		origID, origKey := e.ID, e.Key
		if wasStaged && prevStaged.Op == repo.OpRename {
			origID, origKey = prevStaged.OldID, prevStaged.OldKey
		}
		_ = r.Stage(repo.StagedChange{
			ID:       newID,
			Key:      m.toKey,
			Op:       repo.OpRename,
			OldID:    origID,
			OldKey:   origKey,
			BlobHash: hashHex,
			Size:     size,
			StagedAt: time.Now(),
		})
	}

	// Re-key local index
	_ = idx.Update(newID, func(n *index.Entry) {
		n.ID = newID
		n.Key = m.toKey
		n.LocalSHA256 = hashHex
		n.Size = size
		n.State = index.StateDirty
		n.BaseETag = ""
		n.RemoteETag = ""
	})
	if newID != e.ID {
		_ = idx.Delete(e.ID)
	}
	return nil
}

// pruneEmptyDirs removes dir and its parents while they are empty, stopping at root.
func pruneEmptyDirs(root, dir string) {
	for dir != root && strings.HasPrefix(dir, root) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
