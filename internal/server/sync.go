package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/storage"
)

// SyncLoop watches the local docs directory for filesystem changes and updates
// the local index and index.html for the web viewer. It never pushes to remote
// storage automatically; remote updates happen explicitly via `pagebox commit`
// and `pagebox push`.
type SyncLoop struct {
	cfg     pbconfig.Config
	idx     *index.Store
	store   storage.Storage
	watcher *fsnotify.Watcher
}

func NewSyncLoop(cfg pbconfig.Config, idx *index.Store, store storage.Storage) (*SyncLoop, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	return &SyncLoop{
		cfg:     cfg,
		idx:     idx,
		store:   store,
		watcher: watcher,
	}, nil
}

func (s *SyncLoop) Start(ctx context.Context) error {
	defer s.watcher.Close()

	if err := os.MkdirAll(s.cfg.DocsDir, 0755); err != nil {
		return err
	}

	if err := s.setupWatcher(s.cfg.DocsDir); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-s.watcher.Events:
			if !ok {
				return nil
			}
			s.handleFSEvent(event)
		case err, ok := <-s.watcher.Errors:
			if !ok {
				return nil
			}
			log.Printf("watcher error: %v", err)
		}
	}
}

func (s *SyncLoop) setupWatcher(dir string) error {
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			// Skip hidden dirs (like .git, .pagebox)
			if strings.HasPrefix(info.Name(), ".") && path != dir {
				return filepath.SkipDir
			}
			return s.watcher.Add(path)
		}
		return nil
	})
}

func (s *SyncLoop) handleFSEvent(event fsnotify.Event) {
	if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
		_ = s.watcher.Add(event.Name)
		return
	}

	rel, err := filepath.Rel(s.cfg.DocsDir, event.Name)
	if err != nil {
		return
	}
	slashRel := filepath.ToSlash(rel)
	if index.IsIgnoredDoc(index.TrimDocExt(slashRel), slashRel) {
		return
	}

	id := index.TrimDocExt(slashRel)

	if event.Op&fsnotify.Write == fsnotify.Write || event.Op&fsnotify.Create == fsnotify.Create {
		s.markLocalChange(id, slashRel)
	}
}

func (s *SyncLoop) markLocalChange(id, key string) {
	entry, tracked := s.idx.Get(id)
	if !tracked {
		// Untracked files remain untracked until staged via `pagebox add`.
		return
	}

	currentHash := hashFile(filepath.Join(s.cfg.DocsDir, filepath.FromSlash(key)))
	if currentHash == "" || currentHash == entry.LocalSHA256 {
		return
	}

	_ = s.idx.Update(id, func(e *index.Entry) {
		if e.State == index.StateCached {
			e.State = index.StateDirty
		}
		e.LocalSHA256 = currentHash
	})

	_ = WriteIndexFile(s.cfg, s.idx)
}

func hashFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	hash := sha256.New()
	_, _ = io.Copy(hash, f)
	return hex.EncodeToString(hash.Sum(nil))
}
