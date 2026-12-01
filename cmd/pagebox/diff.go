package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

func init() {
	diffCmd.Flags().Bool("staged", false, "show diff of staged changes against HEAD")
	diffCmd.Flags().Bool("cached", false, "alias for --staged")
	diffCmd.Flags().Bool("stat", false, "show a diffstat summary instead of full patch")
}

var diffCmd = &cobra.Command{
	Use:   "diff [path...]",
	Short: "Show changes between working tree, staging area, and commits",
	Long: `Shows unified diffs of document changes, like git diff.
By default compares the working tree against the staging area (or HEAD if unstaged).
Use --staged (or --cached) to compare staged changes against HEAD.`,
	Run: func(cmd *cobra.Command, args []string) {
		staged, _ := cmd.Flags().GetBool("staged")
		cached, _ := cmd.Flags().GetBool("cached")
		statOnly, _ := cmd.Flags().GetBool("stat")
		if cached {
			staged = true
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

		matchesArgs := func(id, key string) bool {
			if len(args) == 0 {
				return true
			}
			for _, a := range args {
				if matchArgToKey(a, id, key) {
					return true
				}
			}
			return false
		}

		if staged {
			base := baselineTree(r, idx)
			for _, c := range r.Staged() {
				if !matchesArgs(c.ID, c.Key) && (c.OldID == "" || !matchesArgs(c.OldID, c.OldKey)) {
					continue
				}
				var oldText, newText string
				oldName, newName := "a/"+c.Key, "b/"+c.Key
				switch c.Op {
				case repo.OpAdd:
					oldName = "/dev/null"
					if b, err := r.ReadBlob(c.BlobHash); err == nil {
						newText = string(b)
					}
				case repo.OpModify:
					if be, ok := base[c.ID]; ok {
						if b, err := r.ReadBlob(be.BlobHash); err == nil {
							oldText = string(b)
						}
					}
					if b, err := r.ReadBlob(c.BlobHash); err == nil {
						newText = string(b)
					}
				case repo.OpDelete:
					newName = "/dev/null"
					if be, ok := base[c.ID]; ok {
						if b, err := r.ReadBlob(be.BlobHash); err == nil {
							oldText = string(b)
						}
					}
				case repo.OpRename:
					oldName = "a/" + c.OldKey
					newName = "b/" + c.Key
					if be, ok := base[c.OldID]; ok {
						if b, err := r.ReadBlob(be.BlobHash); err == nil {
							oldText = string(b)
						}
					}
					if b, err := r.ReadBlob(c.BlobHash); err == nil {
						newText = string(b)
					}
				}
				printDiff(oldName, newName, oldText, newText, statOnly)
			}
			return
		}

		// Working tree vs indexTree
		expected := indexTree(r, idx)
		keys := make([]string, 0, len(expected))
		byKey := make(map[string]repo.TreeEntry, len(expected))
		for _, te := range expected {
			keys = append(keys, te.Key)
			byKey[te.Key] = te
		}
		sort.Strings(keys)

		for _, key := range keys {
			te := byKey[key]
			if !matchesArgs(te.ID, te.Key) {
				continue
			}
			var oldText string
			if b, err := r.ReadBlob(te.BlobHash); err == nil {
				oldText = string(b)
			}
			fullPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(te.Key))
			raw, err := os.ReadFile(fullPath)
			if err != nil {
				if os.IsNotExist(err) {
					printDiff("a/"+te.Key, "/dev/null", oldText, "", statOnly)
				}
				continue
			}
			newText := string(raw)
			if oldText == newText {
				continue
			}
			printDiff("a/"+te.Key, "b/"+te.Key, oldText, newText, statOnly)
		}
	},
}

func printDiff(oldName, newName, oldText, newText string, statOnly bool) {
	patch := repo.UnifiedDiff(oldName, newName, oldText, newText)
	if patch == "" {
		return
	}
	if statOnly {
		var adds, dels int
		for _, line := range strings.Split(patch, "\n") {
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
				adds++
			} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
				dels++
			}
		}
		name := strings.TrimPrefix(newName, "b/")
		if newName == "/dev/null" {
			name = strings.TrimPrefix(oldName, "a/")
		}
		fmt.Printf(" %s | +%d -%d\n", name, adds, dels)
		return
	}

	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ "):
			fmt.Println(ui.Paint(line, ui.Dim, true, os.Stdout))
		case strings.HasPrefix(line, "@@ "):
			fmt.Println(ui.Paint(line, ui.Info, false, os.Stdout))
		case strings.HasPrefix(line, "+"):
			fmt.Println(ui.Paint(line, ui.Ok, false, os.Stdout))
		case strings.HasPrefix(line, "-"):
			fmt.Println(ui.Paint(line, ui.Err, false, os.Stdout))
		default:
			fmt.Println(line)
		}
	}
}
