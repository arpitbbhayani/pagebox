package repo

import (
	"strings"
	"testing"
)

func TestStoreStageCommitAndReset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	s, err := NewStore()
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	hash1, size1, err := s.WriteBlob([]byte("# Hello\nworld\n"))
	if err != nil {
		t.Fatalf("WriteBlob: %v", err)
	}

	if err := s.Stage(StagedChange{
		ID:       "hello",
		Key:      "hello.md",
		Op:       OpAdd,
		BlobHash: hash1,
		Size:     size1,
	}); err != nil {
		t.Fatalf("Stage: %v", err)
	}

	if len(s.Staged()) != 1 {
		t.Fatalf("expected 1 staged change, got %d", len(s.Staged()))
	}

	c1, err := s.CreateCommit("initial commit", nil)
	if err != nil {
		t.Fatalf("CreateCommit: %v", err)
	}
	if len(s.Staged()) != 0 {
		t.Fatalf("expected stage cleared after commit")
	}
	if s.HeadID() != c1.ID {
		t.Fatalf("expected HEAD %s, got %s", c1.ID, s.HeadID())
	}
	if len(s.UnpushedCommits()) != 1 {
		t.Fatalf("expected 1 unpushed commit, got %d", len(s.UnpushedCommits()))
	}

	// Second commit modifies hello.md
	hash2, size2, err := s.WriteBlob([]byte("# Hello\nupdated\n"))
	if err != nil {
		t.Fatalf("WriteBlob: %v", err)
	}
	_ = s.Stage(StagedChange{
		ID:       "hello",
		Key:      "hello.md",
		Op:       OpModify,
		BlobHash: hash2,
		Size:     size2,
	})
	c2, err := s.CreateCommit("update hello", nil)
	if err != nil {
		t.Fatalf("CreateCommit 2: %v", err)
	}
	if c2.Parent != c1.ID {
		t.Fatalf("expected parent %s, got %s", c1.ID, c2.Parent)
	}

	// Prefix lookup and HEAD~1
	if got, ok := s.GetCommit("HEAD~1"); !ok || got.ID != c1.ID {
		t.Fatalf("HEAD~1 = %v (%v), want %s", got.ID, ok, c1.ID)
	}
	if got, ok := s.GetCommit(c1.ID[:6]); !ok || got.ID != c1.ID {
		t.Fatalf("prefix lookup = %v (%v), want %s", got.ID, ok, c1.ID)
	}

	// Mark pushed
	if err := s.MarkPushed(c2.ID); err != nil {
		t.Fatalf("MarkPushed: %v", err)
	}
	if len(s.UnpushedCommits()) != 0 {
		t.Fatalf("expected 0 unpushed commits after MarkPushed")
	}

	// Soft reset to HEAD~1 puts change back in stage
	if _, err := s.ResetHead("HEAD~1", "soft"); err != nil {
		t.Fatalf("ResetHead soft: %v", err)
	}
	if s.HeadID() != c1.ID {
		t.Fatalf("expected HEAD %s after soft reset, got %s", c1.ID, s.HeadID())
	}
	staged := s.Staged()
	if len(staged) != 1 || staged[0].Op != OpModify || staged[0].BlobHash != hash2 {
		t.Fatalf("expected modified hello.md staged after soft reset, got %+v", staged)
	}
}

func TestUnifiedDiff(t *testing.T) {
	old := "line1\nline2\nline3\n"
	cur := "line1\nline2-edited\nline3\nline4\n"
	diff := UnifiedDiff("a/doc.md", "b/doc.md", old, cur)
	if !strings.Contains(diff, "--- a/doc.md") || !strings.Contains(diff, "+++ b/doc.md") {
		t.Fatalf("missing diff headers:\n%s", diff)
	}
	if !strings.Contains(diff, "-line2\n+line2-edited\n") {
		t.Fatalf("missing edit hunk:\n%s", diff)
	}
	if !strings.Contains(diff, "+line4\n") {
		t.Fatalf("missing added line:\n%s", diff)
	}
	if UnifiedDiff("a/x", "b/x", old, old) != "" {
		t.Fatalf("expected empty diff for identical texts")
	}
}
