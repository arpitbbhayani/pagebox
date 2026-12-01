package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSinglePageServerHTML(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "hello.html")
	_ = os.WriteFile(page, []byte("<!DOCTYPE html><html><body><h1>Hello Single Page</h1></body></html>"), 0644)

	srv := NewSinglePage(page, "hello")

	// "/" renders the viewer shell pointing to /?raw=1
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /: expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `src="/?raw=1"`) {
		t.Errorf("expected iframe src='/?raw=1', got:\n%s", rec.Body.String())
	}

	// "/?raw=1" serves raw HTML
	rawRec := httptest.NewRecorder()
	srv.ServeHTTP(rawRec, httptest.NewRequest(http.MethodGet, "/?raw=1", nil))
	if rawRec.Code != http.StatusOK {
		t.Fatalf("GET /?raw=1: expected 200, got %d", rawRec.Code)
	}
	if !strings.Contains(rawRec.Body.String(), "Hello Single Page") {
		t.Errorf("expected raw HTML content, got:\n%s", rawRec.Body.String())
	}

	// Any other path returns 404
	otherRec := httptest.NewRecorder()
	srv.ServeHTTP(otherRec, httptest.NewRequest(http.MethodGet, "/other-page", nil))
	if otherRec.Code != http.StatusNotFound {
		t.Fatalf("GET /other-page: expected 404, got %d", otherRec.Code)
	}
}

func TestSinglePageServerMarkdown(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "guide.md")
	_ = os.WriteFile(page, []byte("---\ntitle: \"My Guide\"\n---\n\n# Heading\n\nBody text.\n"), 0644)

	srv := NewSinglePage(page, "guide")

	// "/" renders viewer shell with frontmatter title and iframe src="/?render=1"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /: expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "My Guide") {
		t.Errorf("expected frontmatter title 'My Guide' in viewer")
	}
	if !strings.Contains(body, `src="/?render=1"`) {
		t.Errorf("expected iframe src='/?render=1' for markdown")
	}

	// "/?render=1" renders markdown client-side template
	renderRec := httptest.NewRecorder()
	srv.ServeHTTP(renderRec, httptest.NewRequest(http.MethodGet, "/?render=1", nil))
	if renderRec.Code != http.StatusOK {
		t.Fatalf("GET /?render=1: expected 200, got %d", renderRec.Code)
	}
	if !strings.Contains(renderRec.Body.String(), "Body text.") {
		t.Errorf("expected markdown body in rendered page")
	}

	// "/?raw=1" serves raw markdown
	rawRec := httptest.NewRecorder()
	srv.ServeHTTP(rawRec, httptest.NewRequest(http.MethodGet, "/?raw=1", nil))
	if rawRec.Code != http.StatusOK {
		t.Fatalf("GET /?raw=1: expected 200, got %d", rawRec.Code)
	}
	if !strings.Contains(rawRec.Header().Get("Content-Type"), "text/markdown") {
		t.Errorf("expected text/markdown Content-Type, got %s", rawRec.Header().Get("Content-Type"))
	}
}
