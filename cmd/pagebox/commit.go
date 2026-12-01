package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/server"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

func init() {
	commitCmd.Flags().StringP("message", "m", "", "commit message")
	commitCmd.Flags().BoolP("all", "a", false, "automatically stage modified and deleted tracked documents")
}

var commitCmd = &cobra.Command{
	Use:   "commit -m <message>",
	Short: "Record staged changes to the local commit history",
	Long: `Creates a new local commit from all staged changes (from 'pagebox add', 'pagebox rm', or 'pagebox mv').
Nothing is uploaded to remote storage until you run 'pagebox push'.`,
	Run: func(cmd *cobra.Command, args []string) {
		message, _ := cmd.Flags().GetString("message")
		allFlag, _ := cmd.Flags().GetBool("all")

		message = strings.TrimSpace(message)
		if message == "" {
			ui.PrintErr("commit message is required", `use -m "your commit message"`, nil)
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

		if allFlag {
			stageTrackedChanges(cfg.DocsDir, r, idx)
		}

		base := baselineTree(r, idx)
		c, err := r.CreateCommit(message, base)
		if err != nil {
			if errors.Is(err, repo.ErrNothingToCommit) {
				ui.PrintInfo("nothing to commit", `stage changes with "pagebox add" first`, nil)
				return
			}
			ui.PrintErr("commit failed", err.Error(), nil)
			os.Exit(1)
		}

		if err := server.WriteIndexFile(cfg, idx); err != nil {
			ui.PrintWarn("failed to update index.html", err.Error(), nil)
		}
		_ = server.WriteRobotsFile(cfg)

		fmt.Printf("[%s] %s\n", c.ID, c.Message)
		fmt.Printf(" %s\n", formatChangeSummary(c.Changes))
	},
}

// stageTrackedChanges stages all modified and deleted tracked documents (used by `commit -a`).
func stageTrackedChanges(docsDir string, r *repo.Store, idx *index.Store) {
	ws := computeWorkingStatus(docsDir, r, idx)
	for _, te := range ws.UnstagedModified {
		fullPath := filepath.Join(docsDir, filepath.FromSlash(te.Key))
		hashHex, size, err := r.WriteBlobFromFile(fullPath)
		if err != nil {
			continue
		}
		op := repo.OpModify
		oldID, oldKey := "", ""
		if prev, ok := r.GetStaged(te.ID); ok {
			op = prev.Op
			oldID = prev.OldID
			oldKey = prev.OldKey
		}
		_ = r.Stage(repo.StagedChange{
			ID:       te.ID,
			Key:      te.Key,
			Op:       op,
			OldID:    oldID,
			OldKey:   oldKey,
			BlobHash: hashHex,
			Size:     size,
			StagedAt: time.Now(),
		})
		_ = idx.Update(te.ID, func(e *index.Entry) {
			e.ID = te.ID
			e.Key = te.Key
			e.LocalSHA256 = hashHex
			e.Size = size
			if e.State == index.StateCached {
				e.State = index.StateDirty
			}
		})
	}
	for _, te := range ws.UnstagedDeleted {
		_ = r.Stage(repo.StagedChange{
			ID:       te.ID,
			Key:      te.Key,
			Op:       repo.OpDelete,
			StagedAt: time.Now(),
		})
		_ = idx.Delete(te.ID)
	}
}

func formatChangeSummary(changes []repo.StagedChange) string {
	var added, modified, deleted, renamed int
	for _, ch := range changes {
		switch ch.Op {
		case repo.OpAdd:
			added++
		case repo.OpModify:
			modified++
		case repo.OpDelete:
			deleted++
		case repo.OpRename:
			renamed++
		}
	}
	var parts []string
	if added > 0 {
		parts = append(parts, fmt.Sprintf("%d added", added))
	}
	if modified > 0 {
		parts = append(parts, fmt.Sprintf("%d modified", modified))
	}
	if renamed > 0 {
		parts = append(parts, fmt.Sprintf("%d renamed", renamed))
	}
	if deleted > 0 {
		parts = append(parts, fmt.Sprintf("%d deleted", deleted))
	}
	noun := "file"
	if len(changes) != 1 {
		noun = "files"
	}
	return fmt.Sprintf("%d %s changed (%s)", len(changes), noun, strings.Join(parts, ", "))
}
