package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

func init() {
	logCmd.Flags().IntP("max-count", "n", 0, "limit the number of commits to output")
	logCmd.Flags().Bool("oneline", false, "show each commit on a single line")
	logCmd.Flags().Bool("stat", false, "show changed files for each commit")
}

var logCmd = &cobra.Command{
	Use:   "log",
	Short: "Show local commit logs",
	Run: func(cmd *cobra.Command, args []string) {
		maxCount, _ := cmd.Flags().GetInt("max-count")
		oneline, _ := cmd.Flags().GetBool("oneline")
		stat, _ := cmd.Flags().GetBool("stat")

		r, err := repo.NewStore()
		if err != nil {
			ui.PrintErr("failed to open repository store", err.Error(), nil)
			os.Exit(1)
		}

		commits := r.Commits()
		if len(commits) == 0 {
			ui.PrintInfo("no commits yet", "", nil)
			return
		}

		headID := r.HeadID()
		remoteHeadID := r.RemoteHeadID()

		shown := 0
		for i := len(commits) - 1; i >= 0; i-- {
			if maxCount > 0 && shown >= maxCount {
				break
			}
			c := commits[i]
			shown++

			refs := commitRefs(c.ID, headID, remoteHeadID)
			if oneline {
				idStr := ui.Paint(c.ID[:7], ui.Warn, false, os.Stdout)
				if refs != "" {
					fmt.Printf("%s %s %s\n", idStr, ui.Paint(refs, ui.Accent, false, os.Stdout), c.Message)
				} else {
					fmt.Printf("%s %s\n", idStr, c.Message)
				}
				continue
			}

			header := fmt.Sprintf("commit %s", c.ID)
			header = ui.Paint(header, ui.Warn, true, os.Stdout)
			if refs != "" {
				header += " " + ui.Paint(refs, ui.Accent, false, os.Stdout)
			}
			fmt.Println(header)
			fmt.Printf("Date:   %s\n\n", c.Timestamp.Local().Format("Mon Jan 2 15:04:05 2006 -0700"))
			fmt.Printf("    %s\n", c.Message)

			if stat {
				fmt.Println()
				for _, ch := range c.Changes {
					switch ch.Op {
					case repo.OpAdd:
						fmt.Printf("    A  %s\n", ch.Key)
					case repo.OpModify:
						fmt.Printf("    M  %s\n", ch.Key)
					case repo.OpDelete:
						fmt.Printf("    D  %s\n", ch.Key)
					case repo.OpRename:
						fmt.Printf("    R  %s -> %s\n", ch.OldKey, ch.Key)
					}
				}
			}
			fmt.Println()
		}
	},
}

func commitRefs(id, headID, remoteHeadID string) string {
	var refs []string
	if id == headID {
		refs = append(refs, "HEAD")
	}
	if id == remoteHeadID {
		refs = append(refs, "origin")
	}
	if len(refs) == 0 {
		return ""
	}
	return "(" + strings.Join(refs, ", ") + ")"
}
