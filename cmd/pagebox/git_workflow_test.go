package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/repo"
	"github.com/arpitbhayani/pagebox/internal/storage"
)

type memStorage struct {
	files   map[string][]byte
	putKeys []string
	delKeys []string
}

func newMemStorage() *memStorage {
	return &memStorage{files: make(map[string][]byte)}
}

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func (m *memStorage) Put(ctx context.Context, key string, body io.Reader, size int64, etag string) (string, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	if etag != "" && etag != storage.Overwrite {
		cur, ok := m.files[key]
		if !ok || md5Hex(cur) != etag {
			return "", storage.ErrPreconditionFailed
		}
	}
	m.files[key] = data
	m.putKeys = append(m.putKeys, key)
	return md5Hex(data), nil
}

func (m *memStorage) Get(ctx context.Context, key string, etag string) (io.ReadCloser, string, error) {
	data, ok := m.files[key]
	if !ok {
		return nil, "", storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), md5Hex(data), nil
}

func (m *memStorage) Delete(ctx context.Context, key string) error {
	if _, ok := m.files[key]; !ok {
		return storage.ErrNotFound
	}
	delete(m.files, key)
	m.delKeys = append(m.delKeys, key)
	return nil
}

func (m *memStorage) List(ctx context.Context) ([]storage.Object, error) {
	out := make([]storage.Object, 0, len(m.files))
	for k, v := range m.files {
		out = append(out, storage.Object{Key: k, ETag: md5Hex(v), Size: int64(len(v))})
	}
	return out, nil
}

func setupGitTestEnv(t *testing.T) (string, *memStorage) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	docsDir := filepath.Join(tmpHome, "pagebox")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}

	cfg := pbconfig.DefaultConfig()
	cfg.DocsDir = docsDir
	cfg.Backend = "s3"
	cfg.Bucket = "test-bucket"
	if err := pbconfig.Save(cfg); err != nil {
		t.Fatal(err)
	}

	mem := newMemStorage()
	old := storageNew
	storageNew = func(c pbconfig.Config) (storage.Storage, error) {
		return mem, nil
	}
	t.Cleanup(func() { storageNew = old })
	return docsDir, mem
}

func TestGitWorkflowAddCommitPushLogStatus(t *testing.T) {
	docsDir, mem := setupGitTestEnv(t)

	// 1. Write a new file -> status shows untracked
	docPath := filepath.Join(docsDir, "guide.md")
	_ = os.WriteFile(docPath, []byte("# Guide\nline 1\n"), 0644)

	out := captureStdout(func() {
		statusCmd.Flags().Set("short", "true")
		defer statusCmd.Flags().Set("short", "false")
		statusCmd.SetArgs([]string{})
		_ = statusCmd.Execute()
	})
	if !strings.Contains(out, "?? guide.md") {
		t.Fatalf("expected untracked guide.md, got:\n%s", out)
	}

	// 2. add -> stages locally, does NOT push to S3
	_ = captureStdout(func() {
		addCmd.SetArgs([]string{"guide.md"})
		_ = addCmd.Execute()
	})
	if len(mem.putKeys) != 0 {
		t.Fatalf("add must not touch remote storage, got puts: %v", mem.putKeys)
	}

	// 3. diff --staged shows added content
	diffOut := captureStdout(func() {
		diffCmd.Flags().Set("staged", "true")
		defer diffCmd.Flags().Set("staged", "false")
		diffCmd.SetArgs([]string{})
		_ = diffCmd.Execute()
	})
	if !strings.Contains(diffOut, "+# Guide") {
		t.Fatalf("expected staged diff to show '+# Guide', got:\n%s", diffOut)
	}

	// 4. commit -> creates local commit, still does NOT push to S3
	commitOut := captureStdout(func() {
		commitCmd.Flags().Set("message", "add guide")
		defer commitCmd.Flags().Set("message", "")
		commitCmd.SetArgs([]string{})
		_ = commitCmd.Execute()
	})
	if !strings.Contains(commitOut, "add guide") {
		t.Fatalf("expected commit output with message, got:\n%s", commitOut)
	}
	if len(mem.putKeys) != 0 {
		t.Fatalf("commit must not touch remote storage, got puts: %v", mem.putKeys)
	}

	// 5. push -> uploads committed doc to S3 and advances origin
	_ = captureStdout(func() {
		pushCmd.SetArgs([]string{})
		_ = pushCmd.Execute()
	})
	if string(mem.files["guide.md"]) != "# Guide\nline 1\n" {
		t.Fatalf("expected guide.md on remote after push, got %q", string(mem.files["guide.md"]))
	}

	// 6. log --oneline shows (HEAD, origin)
	logOut := captureStdout(func() {
		logCmd.Flags().Set("oneline", "true")
		defer logCmd.Flags().Set("oneline", "false")
		logCmd.SetArgs([]string{})
		_ = logCmd.Execute()
	})
	if !strings.Contains(logOut, "(HEAD, origin)") || !strings.Contains(logOut, "add guide") {
		t.Fatalf("expected log with (HEAD, origin), got:\n%s", logOut)
	}
}

func TestGitWorkflowMvRmRestoreDiffFetchPull(t *testing.T) {
	docsDir, mem := setupGitTestEnv(t)

	// Seed a committed & pushed doc
	docPath := filepath.Join(docsDir, "notes.md")
	_ = os.WriteFile(docPath, []byte("hello\nworld\n"), 0644)
	_ = captureStdout(func() {
		addCmd.SetArgs([]string{"notes.md"})
		_ = addCmd.Execute()
	})
	_ = captureStdout(func() {
		commitCmd.Flags().Set("message", "initial notes")
		defer commitCmd.Flags().Set("message", "")
		commitCmd.SetArgs([]string{})
		_ = commitCmd.Execute()
	})
	_ = captureStdout(func() {
		pushCmd.SetArgs([]string{})
		_ = pushCmd.Execute()
	})

	// Edit working tree, verify diff, then restore working tree
	_ = os.WriteFile(docPath, []byte("hello\nchanged\n"), 0644)
	diffOut := captureStdout(func() {
		diffCmd.SetArgs([]string{})
		_ = diffCmd.Execute()
	})
	if !strings.Contains(diffOut, "-world\n+changed") {
		t.Fatalf("expected working tree diff, got:\n%s", diffOut)
	}

	_ = captureStdout(func() {
		restoreCmd.SetArgs([]string{"notes.md"})
		_ = restoreCmd.Execute()
	})
	restored, _ := os.ReadFile(docPath)
	if string(restored) != "hello\nworld\n" {
		t.Fatalf("expected notes.md restored, got %q", string(restored))
	}

	// mv locally -> does NOT touch S3 until commit + push
	_ = captureStdout(func() {
		mvCmd.SetArgs([]string{"notes.md", "docs/notes.md"})
		_ = mvCmd.Execute()
	})
	if _, ok := mem.files["notes.md"]; !ok {
		t.Fatalf("mv must not delete remote notes.md before push")
	}
	if _, ok := mem.files["docs/notes.md"]; ok {
		t.Fatalf("mv must not upload remote docs/notes.md before push")
	}

	_ = captureStdout(func() {
		commitCmd.Flags().Set("message", "move notes into docs")
		defer commitCmd.Flags().Set("message", "")
		commitCmd.SetArgs([]string{})
		_ = commitCmd.Execute()
	})
	_ = captureStdout(func() {
		pushCmd.SetArgs([]string{})
		_ = pushCmd.Execute()
	})
	if _, ok := mem.files["notes.md"]; ok {
		t.Fatalf("expected old remote key notes.md deleted on push")
	}
	if string(mem.files["docs/notes.md"]) != "hello\nworld\n" {
		t.Fatalf("expected new remote key docs/notes.md uploaded on push")
	}

	// rm locally -> does NOT delete from S3 until commit + push
	_ = captureStdout(func() {
		deleteCmd.SetArgs([]string{"docs/notes.md"})
		_ = deleteCmd.Execute()
	})
	if _, err := os.Stat(filepath.Join(docsDir, "docs", "notes.md")); !os.IsNotExist(err) {
		t.Fatalf("expected local docs/notes.md removed")
	}
	if _, ok := mem.files["docs/notes.md"]; !ok {
		t.Fatalf("rm must not delete remote key before push")
	}

	_ = captureStdout(func() {
		commitCmd.Flags().Set("message", "remove notes")
		defer commitCmd.Flags().Set("message", "")
		commitCmd.SetArgs([]string{})
		_ = commitCmd.Execute()
	})
	_ = captureStdout(func() {
		pushCmd.SetArgs([]string{})
		_ = pushCmd.Execute()
	})
	if _, ok := mem.files["docs/notes.md"]; ok {
		t.Fatalf("expected remote docs/notes.md deleted on push")
	}

	// Remote adds a new file -> fetch detects without downloading; pull downloads it
	mem.files["remote.md"] = []byte("# From Remote\n")
	fetchOut := captureStdout(func() {
		fetchCmd.SetArgs([]string{})
		_ = fetchCmd.Execute()
	})
	if !strings.Contains(fetchOut, "remote.md") {
		t.Fatalf("expected fetch to report remote.md, got:\n%s", fetchOut)
	}
	if _, err := os.Stat(filepath.Join(docsDir, "remote.md")); !os.IsNotExist(err) {
		t.Fatalf("fetch must not download remote.md into docsDir")
	}

	_ = captureStdout(func() {
		pullCmd.SetArgs([]string{})
		_ = pullCmd.Execute()
	})
	pulled, err := os.ReadFile(filepath.Join(docsDir, "remote.md"))
	if err != nil || string(pulled) != "# From Remote\n" {
		t.Fatalf("expected pull to download remote.md, got %q (err=%v)", string(pulled), err)
	}

	// Verify pulled file has its blob cached in repo.Store for diff/restore
	idx, _ := index.NewStore()
	e, ok := idx.Get("remote")
	if !ok {
		t.Fatalf("expected remote in index")
	}
	r, _ := repo.NewStore()
	if !r.HasBlob(e.LocalSHA256) {
		t.Fatalf("expected pulled file blob to be cached in repo.Store")
	}
}
