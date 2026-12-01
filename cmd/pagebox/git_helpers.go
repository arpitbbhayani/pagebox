package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
)

// baselineTree returns the effective committed/synced snapshot of tracked documents:
// HEAD's tree merged with any synced (non-placeholder) entries from index.json that
// were pulled from remote since the last commit.
func baselineTree(r *repo.Store, idx *index.Store) map[string]repo.TreeEntry {
	tree := make(map[string]repo.TreeEntry)
	if head, ok := r.HeadCommit(); ok {
		for id, te := range head.Tree {
			tree[id] = te
		}
	}
	if idx != nil {
		for _, e := range idx.List() {
			if _, exists := tree[e.ID]; exists {
				continue
			}
			if e.BaseETag != "" && e.State != index.StatePlaceholder {
				tree[e.ID] = repo.TreeEntry{
					ID:       e.ID,
					Key:      e.Key,
					BlobHash: e.LocalSHA256,
					Size:     e.Size,
				}
			}
		}
	}
	return tree
}

// indexTree returns the expected tree after applying all staged changes on top of baselineTree.
func indexTree(r *repo.Store, idx *index.Store) map[string]repo.TreeEntry {
	tree := baselineTree(r, idx)
	for _, c := range r.Staged() {
		switch c.Op {
		case repo.OpAdd, repo.OpModify:
			tree[c.ID] = repo.TreeEntry{
				ID:       c.ID,
				Key:      c.Key,
				BlobHash: c.BlobHash,
				Size:     c.Size,
			}
		case repo.OpDelete:
			delete(tree, c.ID)
		case repo.OpRename:
			delete(tree, c.OldID)
			tree[c.ID] = repo.TreeEntry{
				ID:       c.ID,
				Key:      c.Key,
				BlobHash: c.BlobHash,
				Size:     c.Size,
			}
		}
	}
	return tree
}

type workingStatus struct {
	Staged           []repo.StagedChange
	UnstagedModified []repo.TreeEntry
	UnstagedDeleted  []repo.TreeEntry
	Untracked        []string
}

func (ws workingStatus) IsClean() bool {
	return len(ws.Staged) == 0 && len(ws.UnstagedModified) == 0 && len(ws.UnstagedDeleted) == 0 && len(ws.Untracked) == 0
}

// computeWorkingStatus compares HEAD -> stage -> working tree (docsDir) purely locally.
func computeWorkingStatus(docsDir string, r *repo.Store, idx *index.Store) workingStatus {
	ws := workingStatus{
		Staged: r.Staged(),
	}
	expected := indexTree(r, idx)

	for _, te := range expected {
		fullPath := filepath.Join(docsDir, filepath.FromSlash(te.Key))
		fi, err := os.Stat(fullPath)
		if err != nil || fi.IsDir() {
			ws.UnstagedDeleted = append(ws.UnstagedDeleted, te)
			continue
		}
		hashHex, _, err := computeFileHash(fullPath)
		if err != nil {
			continue
		}
		if te.BlobHash != "" && hashHex != te.BlobHash {
			ws.UnstagedModified = append(ws.UnstagedModified, te)
		}
	}

	if docsDir != "" {
		files, err := collectAllDocFiles(docsDir)
		if err == nil {
			for _, rel := range files {
				id := index.TrimDocExt(rel)
				if _, ok := expected[id]; !ok {
					ws.Untracked = append(ws.Untracked, rel)
				}
			}
		}
	}

	sort.Slice(ws.UnstagedModified, func(i, j int) bool { return ws.UnstagedModified[i].Key < ws.UnstagedModified[j].Key })
	sort.Slice(ws.UnstagedDeleted, func(i, j int) bool { return ws.UnstagedDeleted[i].Key < ws.UnstagedDeleted[j].Key })
	sort.Strings(ws.Untracked)
	return ws
}

// matchArgToKey reports whether a user-supplied path/id argument matches a document key or ID.
func matchArgToKey(arg, id, key string) bool {
	clean := cleanKey(arg)
	if clean == "" || clean == "." {
		return true
	}
	if clean == id || clean == key || index.TrimDocExt(clean) == id {
		return true
	}
	if strings.HasPrefix(key, clean+"/") || strings.HasPrefix(id, clean+"/") {
		return true
	}
	return false
}
