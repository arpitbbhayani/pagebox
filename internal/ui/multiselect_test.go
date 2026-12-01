package ui

import (
	"bytes"
	"strings"
	"testing"
)

func TestMultiSelectModelNavigationAndSelection(t *testing.T) {
	items := []string{"a.md", "b.md", "c.md", "d.md"}
	m := newMultiSelectModel("select documents to remove", items, 2)

	// Select first item (a.md)
	m.handleKey([]byte{' '})
	// Move down twice (b.md -> c.md) using arrow key and 'j'
	m.handleKey([]byte{0x1b, '[', 'B'})
	m.handleKey([]byte{'j'})
	if m.cursor != 2 {
		t.Fatalf("expected cursor 2, got %d", m.cursor)
	}
	if m.offset != 1 {
		t.Fatalf("expected scroll offset 1 for maxRows=2, got %d", m.offset)
	}
	// Select c.md
	m.handleKey([]byte{' '})
	// Confirm with Enter
	m.handleKey([]byte{'\r'})

	if !m.done || m.canceled {
		t.Fatalf("expected done=true, canceled=false; got done=%v canceled=%v", m.done, m.canceled)
	}
	got := m.selectedItems()
	if len(got) != 2 || got[0] != "a.md" || got[1] != "c.md" {
		t.Fatalf("expected [a.md c.md], got %v", got)
	}
}

func TestMultiSelectModelToggleAllAndCancel(t *testing.T) {
	items := []string{"one.md", "two.md"}
	m := newMultiSelectModel("remove", items, 10)

	// 'a' selects all
	m.handleKey([]byte{'a'})
	if m.selectedCount() != 2 {
		t.Fatalf("expected 2 selected after 'a', got %d", m.selectedCount())
	}
	// 'a' again deselects all
	m.handleKey([]byte{'a'})
	if m.selectedCount() != 0 {
		t.Fatalf("expected 0 selected after second 'a', got %d", m.selectedCount())
	}

	// Render check
	var buf bytes.Buffer
	out, lines := m.render(&buf)
	if lines < 4 {
		t.Fatalf("expected at least 4 rendered lines, got %d", lines)
	}
	if !strings.Contains(out, "[ ] one.md") || !strings.Contains(out, "space toggle") {
		t.Fatalf("unexpected render output:\n%s", out)
	}

	// Esc cancels
	m.handleKey([]byte{0x1b})
	if !m.done || !m.canceled {
		t.Fatalf("expected Esc to cancel")
	}
}
