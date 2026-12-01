package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/server"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

func init() {
	restoreCmd.Flags().BoolP("staged", "S", false, "unstage files from the staging area")
	restoreCmd.Flags().StringP("source", "s", "", "restore working tree files from a specific commit (e.g. HEAD~1)")

	resetCmd.Flags().Bool("soft", false, "move HEAD to target commit and keep changes staged")
	resetCmd.Flags().Bool("mixed", false, "move HEAD and unstage changes (default)")
	resetCmd.Flags().Bool("hard", false, "move HEAD, clear stage, and reset working tree files")
}

var restoreCmd = &cobra.Command{
	Use:   "restore [flags] <path>...",
	Short: "Restore working tree files or unstage staged changes",
	Long: `Restores documents in the working tree from the staging area or a commit, or unstages changes with --staged, like git restore.`,
	Args:  cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		staged, _ := cmd.Flags().GetBool("staged")
		source, _ := cmd.Flags().GetString("source")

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

		if staged {
			unstaged := unstageMatching(args, r, idx)
			if unstaged == 0 {
				ui.PrintInfo("nothing to unstage", "", nil)
				return
			}
			_ = server.WriteIndexFile(cfg, idx)
			_ = server.WriteRobotsFile(cfg)
			return
		}

		// Determine source tree
		var srcTree map[string]repo.TreeEntry
		if source != "" {
			c, ok := r.GetCommit(source)
			if !ok {
				ui.PrintErr("unknown commit reference", source, nil)
				os.Exit(1)
			}
			srcTree = c.Tree
		} else {
			srcTree = indexTree(r, idx)
		}

		restored := 0
		var keys []string
		byKey := make(map[string]repo.TreeEntry, len(srcTree))
		for _, te := range srcTree {
			keys = append(keys, te.Key)
			byKey[te.Key] = te
		}
		sort.Strings(keys)

		for _, key := range keys {
			te := byKey[key]
			matched := false
			for _, a := range args {
				if matchArgToKey(a, te.ID, te.Key) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			data, err := r.ReadBlob(te.BlobHash)
			if err != nil {
				ui.PrintErr("cannot restore (snapshot unavailable)", te.Key, nil)
				continue
			}
			dest := filepath.Join(cfg.DocsDir, filepath.FromSlash(te.Key))
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				ui.PrintErr("failed to create directory", err.Error(), nil)
				continue
			}
			if err := os.WriteFile(dest, data, 0644); err != nil {
				ui.PrintErr("failed to write file", err.Error(), nil)
				continue
			}
			_ = idx.Update(te.ID, func(e *index.Entry) {
				e.ID = te.ID
				e.Key = te.Key
				e.LocalSHA256 = te.BlobHash
				e.Size = te.Size
				if e.BaseETag != "" {
					e.State = index.StateCached
				}
			})
			ui.PrintOk("restored", te.Key, nil)
			restored++
		}

		if restored == 0 {
			ui.PrintErr("pathspec did not match any known document", args[0], nil)
			os.Exit(1)
		}
		_ = server.WriteIndexFile(cfg, idx)
		_ = server.WriteRobotsFile(cfg)
	},
}

func unstageMatching(args []string, r *repo.Store, idx *index.Store) int {
	base := baselineTree(r, idx)
	count := 0
	for _, c := range r.Staged() {
		matched := len(args) == 0
		for _, a := range args {
			if matchArgToKey(a, c.ID, c.Key) || (c.OldID != "" && matchArgToKey(a, c.OldID, c.OldKey)) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		_ = r.Unstage(c.ID)
		switch c.Op {
		case repo.OpAdd:
			_ = idx.Delete(c.ID)
		case repo.OpDelete:
			if be, ok := base[c.ID]; ok {
				_ = idx.Update(be.ID, func(e *index.Entry) {
					e.ID = be.ID
					e.Key = be.Key
					e.LocalSHA256 = be.BlobHash
					e.Size = be.Size
				})
			}
		case repo.OpModify:
			if be, ok := base[c.ID]; ok {
				_ = idx.Update(be.ID, func(e *index.Entry) {
					e.LocalSHA256 = be.BlobHash
					e.Size = be.Size
				})
			}
		case repo.OpRename:
			_ = idx.Delete(c.ID)
			if be, ok := base[c.OldID]; ok {
				_ = idx.Update(be.ID, func(e *index.Entry) {
					e.ID = be.ID
					e.Key = be.Key
					e.LocalSHA256 = be.BlobHash
					e.Size = be.Size
				})
			}
		}
		ui.PrintOk("unstaged", c.Key, nil)
		count++
	}
	return count
}

var resetCmd = &cobra.Command{
	Use:   "reset [--soft | --mixed | --hard] [commit | path...]",
	Short: "Reset current HEAD or unstage changes",
	Long: `Unstages changes or resets HEAD to a specified commit, like git reset.

Examples:
  pagebox reset                 Unstage all staged changes
  pagebox reset doc.md          Unstage doc.md
  pagebox reset --soft HEAD~1   Undo the last commit, keeping its changes staged
  pagebox reset --hard HEAD     Discard all staged and unstaged changes`,
	Run: func(cmd *cobra.Command, args []string) {
		soft, _ := cmd.Flags().GetBool("soft")
		mixed, _ := cmd.Flags().GetBool("mixed")
		hard, _ := cmd.Flags().GetBool("hard")

		modeCount := 0
		if soft {
			modeCount++
		}
		if mixed {
			modeCount++
		}
		if hard {
			modeCount++
		}
		if modeCount > 1 {
			ui.PrintErr("only one of --soft, --mixed, or --hard may be specified", "", nil)
			os.Exit(1)
		}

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

		// Case 1: no mode flags -> either unstage all (no args) or unstage matching paths / reset to ref
		if !soft && !mixed && !hard {
			if len(args) == 0 {
				n := unstageMatching(nil, r, idx)
				if n == 0 {
					ui.PrintInfo("nothing to reset", "", nil)
				}
				_ = server.WriteIndexFile(cfg, idx)
				_ = server.WriteRobotsFile(cfg)
				return
			}
			// If single arg is a valid commit ref, treat as --mixed <ref>; otherwise treat as pathspecs to unstage
			if len(args) == 1 {
				if _, ok := r.GetCommit(args[0]); ok {
					mixed = true
				}
			}
			if !mixed {
				n := unstageMatching(args, r, idx)
				if n == 0 {
					ui.PrintInfo("nothing to unstage", "", nil)
				}
				_ = server.WriteIndexFile(cfg, idx)
				_ = server.WriteRobotsFile(cfg)
				return
			}
		}

		targetRef := "HEAD"
		if len(args) > 0 {
			targetRef = args[0]
		}
		mode := "mixed"
		if soft {
			mode = "soft"
		} else if hard {
			mode = "hard"
		}

		oldHead, hasOldHead := r.HeadCommit()
		target, err := r.ResetHead(targetRef, mode)
		if err != nil {
			ui.PrintErr("reset failed", err.Error(), nil)
			os.Exit(1)
		}

		if hard {
			// Remove files that were in oldHead but not in target
			if hasOldHead {
				for id, te := range oldHead.Tree {
					if _, keep := target.Tree[id]; !keep {
						p := filepath.Join(cfg.DocsDir, filepath.FromSlash(te.Key))
						_ = os.Remove(p)
						pruneEmptyDirs(cfg.DocsDir, filepath.Dir(p))
						_ = idx.Delete(id)
					}
				}
			}
			// Restore every file in target.Tree
			for _, te := range target.Tree {
				data, err := r.ReadBlob(te.BlobHash)
				if err != nil {
					ui.PrintWarn("could not restore blob", te.Key, nil)
					continue
				}
				dest := filepath.Join(cfg.DocsDir, filepath.FromSlash(te.Key))
				_ = os.MkdirAll(filepath.Dir(dest), 0755)
				_ = os.WriteFile(dest, data, 0644)
				_ = idx.Update(te.ID, func(e *index.Entry) {
					e.ID = te.ID
					e.Key = te.Key
					e.LocalSHA256 = te.BlobHash
					e.Size = te.Size
					if e.BaseETag != "" {
						e.State = index.StateCached
					}
				})
			}
			_ = server.WriteIndexFile(cfg, idx)
			_ = server.WriteRobotsFile(cfg)
		}

		ui.PrintOk(fmt.Sprintf("HEAD is now at %s", target.ID), target.Message, nil)
	},
}
