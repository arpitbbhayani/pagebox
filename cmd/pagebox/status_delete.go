package main

import (
	"fmt"
	"os"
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

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the working tree status (staged, unstaged, untracked, and sync state)",
	Run: func(cmd *cobra.Command, args []string) {
		shortFlag, _ := cmd.Flags().GetBool("short")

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

		ws := computeWorkingStatus(cfg.DocsDir, r, idx)

		if shortFlag {
			printShortStatus(ws)
			return
		}

		unpushed := r.UnpushedCommits()
		if len(unpushed) > 0 {
			plural := "commit"
			if len(unpushed) > 1 {
				plural = "commits"
			}
			ui.PrintInfo(fmt.Sprintf("Your local repository is ahead of remote by %d %s", len(unpushed), plural), `use "pagebox push" to publish your local commits`, nil)
		}

		// Show cached remote status learned from the last `pagebox fetch`
		var staleCount, placeholderCount, divergedCount int
		for _, e := range idx.List() {
			switch e.State {
			case index.StateStale:
				staleCount++
			case index.StatePlaceholder:
				placeholderCount++
			case index.StateDiverged:
				divergedCount++
			}
		}
		if divergedCount > 0 {
			ui.PrintErr(fmt.Sprintf("%d diverged document(s) from last fetch", divergedCount), `resolve with "pagebox pull <id> --force"`, nil)
		}
		if staleCount > 0 || placeholderCount > 0 {
			ui.PrintWarn(fmt.Sprintf("remote has %d updated and %d undownloaded document(s)", staleCount, placeholderCount), `use "pagebox pull" to update`, nil)
		}

		if ws.IsClean() {
			if len(unpushed) == 0 && divergedCount == 0 && staleCount == 0 && placeholderCount == 0 {
				ui.PrintOk("nothing to commit, working tree clean", "", nil)
			} else {
				ui.PrintInfo("nothing to commit, working tree clean", "", nil)
			}
			return
		}

		if len(ws.Staged) > 0 {
			count := len(ws.Staged)
			ui.Heading("Changes to be committed", &count, nil)
			for _, c := range ws.Staged {
				switch c.Op {
				case repo.OpAdd:
					ui.PrintOk("new file:", c.Key, nil)
				case repo.OpModify:
					ui.PrintOk("modified:", c.Key, nil)
				case repo.OpDelete:
					ui.PrintOk("deleted:", c.Key, nil)
				case repo.OpRename:
					ui.PrintOk("renamed:", fmt.Sprintf("%s -> %s", c.OldKey, c.Key), nil)
				}
			}
			ui.Hint(`use "pagebox restore --staged <file>..." to unstage`, nil)
		}

		unstagedCount := len(ws.UnstagedModified) + len(ws.UnstagedDeleted)
		if unstagedCount > 0 {
			ui.Heading("Changes not staged for commit", &unstagedCount, nil)
			for _, te := range ws.UnstagedModified {
				ui.PrintWarn("modified:", te.Key, nil)
			}
			for _, te := range ws.UnstagedDeleted {
				ui.PrintWarn("deleted:", te.Key, nil)
			}
			ui.Hint(`use "pagebox add <file>..." to stage or "pagebox restore <file>..." to discard`, nil)
		}

		if len(ws.Untracked) > 0 {
			count := len(ws.Untracked)
			ui.Heading("Untracked files", &count, nil)
			for _, u := range ws.Untracked {
				ui.PrintStep(u, "untracked", nil)
			}
			ui.Hint(`use "pagebox add <file>..." to include in what will be committed`, nil)
		}
	},
}

func printShortStatus(ws workingStatus) {
	type line struct {
		x, y byte
		path string
	}
	byKey := make(map[string]*line)
	get := func(k string) *line {
		l, ok := byKey[k]
		if !ok {
			l = &line{x: ' ', y: ' ', path: k}
			byKey[k] = l
		}
		return l
	}

	for _, c := range ws.Staged {
		switch c.Op {
		case repo.OpAdd:
			get(c.Key).x = 'A'
		case repo.OpModify:
			get(c.Key).x = 'M'
		case repo.OpDelete:
			get(c.Key).x = 'D'
		case repo.OpRename:
			l := get(c.Key)
			l.x = 'R'
			l.path = fmt.Sprintf("%s -> %s", c.OldKey, c.Key)
		}
	}
	for _, te := range ws.UnstagedModified {
		get(te.Key).y = 'M'
	}
	for _, te := range ws.UnstagedDeleted {
		get(te.Key).y = 'D'
	}

	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		l := byKey[k]
		fmt.Printf("%c%c %s\n", l.x, l.y, l.path)
	}
	for _, u := range ws.Untracked {
		fmt.Printf("?? %s\n", u)
	}
}

func init() {
	statusCmd.Flags().BoolP("short", "s", false, "give the output in short format")
	deleteCmd.Flags().Bool("cached", false, "only remove from the index, keep the local file")
	deleteCmd.Flags().BoolP("force", "f", false, "override up-to-date check")
}

var deleteCmd = &cobra.Command{
	Use:     "rm <path>...",
	Aliases: []string{"delete"},
	Short:   "Remove documents from the working tree and stage the deletion",
	Long: `Removes documents from the working tree (unless --cached is passed) and stages the deletion for the next commit, like git rm.
Remote storage is not modified until you run 'pagebox commit' and 'pagebox push'.`,
	Args: cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		cached, _ := cmd.Flags().GetBool("cached")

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

		base := baselineTree(r, idx)
		current := indexTree(r, idx)

		var targets []repo.TreeEntry
		seen := make(map[string]bool)
		for _, arg := range args {
			matched := false
			for id, te := range current {
				if matchArgToKey(arg, id, te.Key) {
					matched = true
					if !seen[id] {
						seen[id] = true
						targets = append(targets, te)
					}
				}
			}
			if !matched {
				ui.PrintErr("pathspec did not match any tracked document", arg, nil)
				os.Exit(1)
			}
		}

		sort.Slice(targets, func(i, j int) bool { return targets[i].Key < targets[j].Key })

		for _, te := range targets {
			if _, inBase := base[te.ID]; !inBase {
				// Only staged as new (never committed): just unstage and remove from index
				_ = r.Unstage(te.ID)
			} else {
				_ = r.Stage(repo.StagedChange{
					ID:       te.ID,
					Key:      te.Key,
					Op:       repo.OpDelete,
					StagedAt: time.Now(),
				})
			}

			_ = idx.Delete(te.ID)

			if !cached {
				localPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(te.Key))
				_ = os.Remove(localPath)
				pruneEmptyDirs(cfg.DocsDir, filepath.Dir(localPath))
			}

			fmt.Printf("rm '%s'\n", te.Key)
		}

		if err := server.WriteIndexFile(cfg, idx); err != nil {
			ui.PrintWarn("failed to update index.html", err.Error(), nil)
		}
		_ = server.WriteRobotsFile(cfg)
	},
}

func quoteList(items []string) string {
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = "'" + it + "'"
	}
	return strings.Join(quoted, ", ")
}
