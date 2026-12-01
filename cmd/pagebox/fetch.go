package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

var fetchCmd = &cobra.Command{
	Use:   "fetch",
	Short: "Download metadata from remote storage without modifying local files",
	Long: `Queries remote storage and updates local tracking metadata (remote-only, stale, diverged, and removed-remotely documents)
without modifying any files in your docs directory, like git fetch.`,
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

		store, err := storageNew(cfg)
		if err != nil {
			ui.PrintErr("failed to init storage", err.Error(), nil)
			os.Exit(1)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		sp := ui.NewSpinner("Fetching from remote storage")
		objects, err := store.List(ctx)
		if err != nil {
			sp.Stop(false)
			ui.PrintErr("failed to list remote objects", err.Error(), nil)
			os.Exit(1)
		}
		sp.Stop(true)

		remote := remoteDocs(objects)
		var diverged, stale, missing, gone []index.Entry
		now := time.Now()

		for id, rem := range remote {
			e, _ := idx.Get(id)
			e.ID, e.Key = id, rem.Key
			st, sha := compareDoc(cfg.DocsDir, e, rem)

			switch st {
			case statusRemoteOnly:
				missing = append(missing, e)
			case statusStale:
				stale = append(stale, e)
			case statusDiverged:
				diverged = append(diverged, e)
			}

			_ = idx.Update(id, func(entry *index.Entry) {
				entry.ID, entry.Key = id, rem.Key
				entry.RemoteETag = rem.ETag
				entry.LastPolledAt = now
				switch st {
				case statusClean:
					entry.State = index.StateCached
					entry.BaseETag = rem.ETag
					entry.LocalSHA256 = sha
					entry.Size = rem.Size
				case statusRemoteOnly:
					entry.State = index.StatePlaceholder
				case statusStale:
					entry.State = index.StateStale
				case statusDirty:
					entry.State = index.StateDirty
					entry.LocalSHA256 = sha
				case statusDiverged:
					entry.State = index.StateDiverged
					entry.LocalSHA256 = sha
				}
			})
		}

		// Tracked locally with BaseETag but absent from remote
		for _, e := range idx.List() {
			if _, ok := remote[e.ID]; ok {
				continue
			}
			localPath := filepath.Join(cfg.DocsDir, filepath.FromSlash(e.Key))
			if fi, err := os.Stat(localPath); err == nil && !fi.IsDir() && (e.BaseETag == "" || e.State == index.StateNew) {
				continue
			}
			gone = append(gone, e)
		}

		for _, l := range [][]index.Entry{diverged, stale, missing, gone} {
			sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
		}

		if len(diverged) == 0 && len(stale) == 0 && len(missing) == 0 && len(gone) == 0 {
			ui.PrintOk("already up to date", fmt.Sprintf("%d remote documents", len(remote)), nil)
			return
		}

		if len(missing) > 0 {
			c := len(missing)
			ui.Heading("new on remote", &c, nil)
			for _, e := range missing {
				ui.PrintStep(e.Key, "not downloaded", nil)
			}
		}
		if len(stale) > 0 {
			c := len(stale)
			ui.Heading("updated on remote", &c, nil)
			for _, e := range stale {
				ui.PrintWarn(e.Key, "newer version on remote", nil)
			}
		}
		if len(diverged) > 0 {
			c := len(diverged)
			ui.Heading("diverged", &c, nil)
			for _, e := range diverged {
				ui.PrintErr(e.Key, "both local and remote changed", nil)
			}
		}
		if len(gone) > 0 {
			c := len(gone)
			ui.Heading("removed remotely", &c, nil)
			for _, e := range gone {
				ui.PrintWarn(e.Key, "no longer on remote", nil)
			}
		}

		ui.Hint("integrate remote updates into your working tree:", nil)
		ui.Command("pagebox pull", nil)
	},
}
