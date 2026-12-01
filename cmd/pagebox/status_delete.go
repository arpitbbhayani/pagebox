package main

import (
	"errors"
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
		allFlag, _ := cmd.Flags().GetBool("all")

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
			printShortStatus(ws, allFlag, r, idx)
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

		if ws.IsClean() && !allFlag {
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
			ui.Hint(`use "pagebox commit -m <message>" to commit`, nil)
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
			ui.Hint(`use "pagebox add <file>..." to stage changes`, nil)
		}

		if len(ws.Untracked) > 0 {
			count := len(ws.Untracked)
			ui.Heading("Untracked files", &count, nil)
			for _, u := range ws.Untracked {
				ui.PrintStep(u, "untracked", nil)
			}
			ui.Hint(`use "pagebox add <file>..." to include in what will be committed`, nil)
		}

		if allFlag {
			printTrackedDocs(cfg.DocsDir, r, idx, ws)
		}
	},
}

var lsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List all tracked documents locally",
	Run: func(cmd *cobra.Command, args []string) {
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
		printTrackedDocs(cfg.DocsDir, r, idx, ws)
	},
}

func printTrackedDocs(docsDir string, r *repo.Store, idx *index.Store, ws workingStatus) {
	stagedByID := make(map[string]repo.StagedChange, len(ws.Staged))
	for _, c := range ws.Staged {
		stagedByID[c.ID] = c
	}
	modByID := make(map[string]bool, len(ws.UnstagedModified))
	for _, te := range ws.UnstagedModified {
		modByID[te.ID] = true
	}
	delByID := make(map[string]bool, len(ws.UnstagedDeleted))
	for _, te := range ws.UnstagedDeleted {
		delByID[te.ID] = true
	}

	type docRow struct {
		key   string
		state string
		size  int64
	}

	byID := make(map[string]docRow)
	for id, te := range indexTree(r, idx) {
		st := "tracked"
		if e, ok := idx.Get(id); ok && e.BaseETag != "" {
			st = "synced"
		}
		if c, ok := stagedByID[id]; ok {
			st = "staged (" + string(c.Op) + ")"
		}
		if modByID[id] {
			st = "modified"
		} else if delByID[id] {
			st = "deleted"
		}
		size := te.Size
		if size == 0 && docsDir != "" {
			if fi, err := os.Stat(filepath.Join(docsDir, filepath.FromSlash(te.Key))); err == nil {
				size = fi.Size()
			}
		}
		byID[id] = docRow{key: te.Key, state: st, size: size}
	}

	// Include remote-only placeholders known in index.json
	for _, e := range idx.List() {
		if _, ok := byID[e.ID]; ok {
			continue
		}
		if e.State == index.StatePlaceholder {
			byID[e.ID] = docRow{key: e.Key, state: "remote", size: e.Size}
		}
	}

	if len(byID) == 0 {
		ui.PrintInfo("no tracked documents", "", nil)
		return
	}

	docs := make([]docRow, 0, len(byID))
	for _, d := range byID {
		docs = append(docs, d)
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].key < docs[j].key })

	count := len(docs)
	ui.Heading("Tracked documents", &count, nil)

	var rows [][]interface{}
	for _, d := range docs {
		sizeStr := formatSize(d.size)
		if d.state == "remote" || d.state == "deleted" {
			sizeStr = "-"
		}
		rows = append(rows, []interface{}{d.key, d.state, sizeStr})
	}

	colorFn := func(cell string) string {
		switch {
		case cell == "synced" || cell == "tracked":
			return ui.Ok
		case strings.HasPrefix(cell, "staged"):
			return ui.Accent
		case cell == "modified":
			return ui.Warn
		case cell == "deleted":
			return ui.Err
		case cell == "remote":
			return ui.Info
		default:
			return ""
		}
	}

	ui.Table(rows, &ui.ColorCol{Index: 1, Fn: colorFn}, []int{2}, nil)
}

func printShortStatus(ws workingStatus, showAll bool, r *repo.Store, idx *index.Store) {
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

	if showAll {
		for _, te := range indexTree(r, idx) {
			get(te.Key)
		}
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
	statusCmd.Flags().BoolP("all", "a", false, "also list all tracked documents")
	deleteCmd.Flags().Bool("cached", false, "only remove from the index, keep the local file")
	deleteCmd.Flags().BoolP("force", "f", false, "override up-to-date check")
}

var deleteCmd = &cobra.Command{
	Use:   "rm [path...]",
	Short: "Remove documents from the working tree and stage the deletion",
	Long: `Removes documents from the working tree (unless --cached is passed) and stages the deletion for the next commit, like git rm.
When called with no arguments, opens an interactive checkbox selector to choose which tracked documents to remove.
Remote storage is not modified until you run 'pagebox commit' and 'pagebox push'.`,
	Args: cobra.ArbitraryArgs,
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
		ws := computeWorkingStatus(cfg.DocsDir, r, idx)

		if len(args) == 0 {
			seenKey := make(map[string]bool)
			var keys []string
			for _, te := range current {
				if !seenKey[te.Key] {
					seenKey[te.Key] = true
					keys = append(keys, te.Key)
				}
			}
			for _, u := range ws.Untracked {
				if !seenKey[u] {
					seenKey[u] = true
					keys = append(keys, u)
				}
			}
			sort.Strings(keys)
			if len(keys) == 0 {
				ui.PrintInfo("no documents to remove", "", nil)
				return
			}
			selected, err := ui.MultiSelect("select documents to remove", keys)
			if err != nil {
				if errors.Is(err, ui.ErrCancelled) {
					ui.PrintInfo("cancelled", "", nil)
					return
				}
				ui.PrintErr("failed to select documents", err.Error(), nil)
				os.Exit(1)
			}
			if len(selected) == 0 {
				ui.PrintInfo("nothing selected", "", nil)
				return
			}
			args = selected
		}

		var trackedTargets []repo.TreeEntry
		var untrackedTargets []string
		seenTracked := make(map[string]bool)
		seenUntracked := make(map[string]bool)

		for _, arg := range args {
			matched := false
			for id, te := range current {
				if matchArgToKey(arg, id, te.Key) {
					matched = true
					if !seenTracked[id] {
						seenTracked[id] = true
						trackedTargets = append(trackedTargets, te)
					}
				}
			}
			for _, u := range ws.Untracked {
				uid := index.TrimDocExt(u)
				if matchArgToKey(arg, uid, u) {
					matched = true
					if !seenUntracked[u] {
						seenUntracked[u] = true
						untrackedTargets = append(untrackedTargets, u)
					}
				}
			}
			if !matched {
				ui.PrintErr("pathspec did not match any document", arg, nil)
				os.Exit(1)
			}
		}

		sort.Slice(trackedTargets, func(i, j int) bool { return trackedTargets[i].Key < trackedTargets[j].Key })
		sort.Strings(untrackedTargets)

		for _, te := range trackedTargets {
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

		for _, rel := range untrackedTargets {
			if cached {
				ui.PrintWarn("skipped untracked file (--cached)", rel, nil)
				continue
			}
			localPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(rel))
			if err := os.Remove(localPath); err != nil && !os.IsNotExist(err) {
				ui.PrintErr("failed to remove file", fmt.Sprintf("%s: %v", rel, err), nil)
				continue
			}
			pruneEmptyDirs(cfg.DocsDir, filepath.Dir(localPath))
			fmt.Printf("rm '%s'\n", rel)
		}

		if err := server.WriteIndexFile(cfg, idx); err != nil {
			ui.PrintWarn("failed to update index.html", err.Error(), nil)
		}
		_ = server.WriteRobotsFile(cfg)
	},
}

func formatSize(b int64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func quoteList(items []string) string {
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = "'" + it + "'"
	}
	return strings.Join(quoted, ", ")
}
