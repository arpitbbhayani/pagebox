package main

import (
	"os"
	"path/filepath"
	"testing"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
)

func TestResolveServeTarget(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	docsDir := filepath.Join(tmpHome, "pagebox")
	_ = os.MkdirAll(filepath.Join(docsDir, "guides"), 0755)
	docInDocs := filepath.Join(docsDir, "guides", "setup.md")
	_ = os.WriteFile(docInDocs, []byte("# Setup"), 0644)

	externalFile := filepath.Join(t.TempDir(), "standalone.html")
	_ = os.WriteFile(externalFile, []byte("<h1>Standalone</h1>"), 0644)

	cfg := pbconfig.DefaultConfig()
	cfg.DocsDir = docsDir
	idx, _ := index.NewStore()

	// 1. Direct external file path
	gotPath, gotID, err := resolveServeTarget(externalFile, cfg, idx)
	if err != nil {
		t.Fatalf("external file: %v", err)
	}
	if gotPath != externalFile || gotID != "standalone" {
		t.Errorf("external: got (%q, %q), want (%q, %q)", gotPath, gotID, externalFile, "standalone")
	}

	// 2. Document ID inside DocsDir (without extension)
	gotPath, gotID, err = resolveServeTarget("guides/setup", cfg, idx)
	if err != nil {
		t.Fatalf("doc id: %v", err)
	}
	if gotPath != docInDocs || gotID != "guides/setup" {
		t.Errorf("doc id: got (%q, %q), want (%q, %q)", gotPath, gotID, docInDocs, "guides/setup")
	}

	// 3. Rejects directory
	if _, _, err := resolveServeTarget(docsDir, cfg, idx); err == nil {
		t.Errorf("expected error when passing a directory")
	}

	// 4. Rejects missing file
	if _, _, err := resolveServeTarget("does-not-exist", cfg, idx); err == nil {
		t.Errorf("expected error for missing page")
	}
}

func TestBrowserCommand(t *testing.T) {
	name, args := browserCommand("darwin", "http://localhost:8732")
	if name != "open" || len(args) != 1 || args[0] != "http://localhost:8732" {
		t.Errorf("darwin: got %q %v", name, args)
	}
	name, args = browserCommand("windows", "http://localhost:8732")
	if name != "rundll32" || len(args) != 2 || args[1] != "http://localhost:8732" {
		t.Errorf("windows: got %q %v", name, args)
	}
	name, args = browserCommand("linux", "http://localhost:8732")
	if (name != "xdg-open" && name != "wslview") || len(args) != 1 || args[0] != "http://localhost:8732" {
		t.Errorf("linux: got %q %v", name, args)
	}
}
