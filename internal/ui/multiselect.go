package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// ErrCancelled is returned when the user cancels an interactive prompt.
var ErrCancelled = errors.New("cancelled")

// multiSelectModel holds the pure interactive state for checkbox multi-selection.
type multiSelectModel struct {
	title    string
	items    []string
	checked  map[int]bool
	cursor   int
	offset   int
	maxRows  int
	done     bool
	canceled bool
}

func newMultiSelectModel(title string, items []string, maxRows int) *multiSelectModel {
	if maxRows <= 0 {
		maxRows = 15
	}
	return &multiSelectModel{
		title:   title,
		items:   items,
		checked: make(map[int]bool),
		maxRows: maxRows,
	}
}

func (m *multiSelectModel) selectedCount() int {
	return len(m.checked)
}

func (m *multiSelectModel) selectedItems() []string {
	var out []string
	for i, item := range m.items {
		if m.checked[i] {
			out = append(out, item)
		}
	}
	return out
}

func (m *multiSelectModel) moveUp() {
	if m.cursor > 0 {
		m.cursor--
		if m.cursor < m.offset {
			m.offset = m.cursor
		}
	}
}

func (m *multiSelectModel) moveDown() {
	if m.cursor < len(m.items)-1 {
		m.cursor++
		if m.cursor >= m.offset+m.maxRows {
			m.offset = m.cursor - m.maxRows + 1
		}
	}
}

func (m *multiSelectModel) toggleCurrent() {
	if len(m.items) == 0 {
		return
	}
	if m.checked[m.cursor] {
		delete(m.checked, m.cursor)
	} else {
		m.checked[m.cursor] = true
	}
}

func (m *multiSelectModel) toggleAll() {
	if len(m.checked) == len(m.items) {
		m.checked = make(map[int]bool)
		return
	}
	for i := range m.items {
		m.checked[i] = true
	}
}

// handleKey processes raw key bytes and updates model state.
func (m *multiSelectModel) handleKey(buf []byte) {
	if len(buf) == 0 {
		return
	}
	// Escape sequences (arrow keys, bare Esc)
	if buf[0] == 0x1b {
		if len(buf) == 1 {
			m.canceled = true
			m.done = true
			return
		}
		if len(buf) >= 3 && buf[1] == '[' {
			switch buf[2] {
			case 'A': // Up arrow
				m.moveUp()
			case 'B': // Down arrow
				m.moveDown()
			}
		}
		return
	}

	switch buf[0] {
	case 0x03: // Ctrl-C
		m.canceled = true
		m.done = true
	case 'q', 'Q':
		m.canceled = true
		m.done = true
	case '\r', '\n':
		m.done = true
	case ' ':
		m.toggleCurrent()
	case 'k', 'K':
		m.moveUp()
	case 'j', 'J':
		m.moveDown()
	case 'a', 'A':
		m.toggleAll()
	}
}

// render formats the selector lines and returns the rendered string and line count.
func (m *multiSelectModel) render(w io.Writer) (string, int) {
	var lines []string

	// Title + selection count
	countText := fmt.Sprintf("(%d selected)", m.selectedCount())
	lines = append(lines, fmt.Sprintf("%s %s", strong(m.title, w), dim(countText, w)))

	visible := len(m.items)
	if visible > m.maxRows {
		visible = m.maxRows
	}

	end := m.offset + visible
	if end > len(m.items) {
		end = len(m.items)
	}

	for i := m.offset; i < end; i++ {
		pointer := " "
		if i == m.cursor {
			pointer = accent("›", w)
		}

		box := dim("[ ]", w)
		if m.checked[i] {
			box = Paint("[x]", Accent, true, w)
		}

		label := m.items[i]
		if i == m.cursor {
			label = strong(label, w)
		}

		lines = append(lines, fmt.Sprintf("  %s %s %s", pointer, box, label))
	}

	if len(m.items) > m.maxRows {
		scrollInfo := fmt.Sprintf("  showing %d-%d of %d", m.offset+1, end, len(m.items))
		lines = append(lines, dim(scrollInfo, w))
	}

	hints := "  ↑/↓ move  space toggle  a all  enter confirm  q/esc cancel"
	lines = append(lines, dim(hints, w))

	return strings.Join(lines, "\r\n"), len(lines)
}

// MultiSelect displays an interactive checkbox selector on the terminal and returns
// the selected items in original order. Returns ErrCancelled if aborted.
func MultiSelect(title string, items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if !isTTY(os.Stdin) || !isTTY(os.Stdout) {
		return nil, fmt.Errorf("interactive selection requires a terminal; pass file paths as arguments")
	}

	fd := int(os.Stdin.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = term.Restore(fd, oldState)
	}()

	maxRows := 15
	if _, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil && h > 6 {
		if h-5 < maxRows {
			maxRows = h - 5
		}
	}

	m := newMultiSelectModel(title, items, maxRows)

	// Hide cursor during interaction
	fmt.Fprint(os.Stdout, "\033[?25l")
	defer fmt.Fprint(os.Stdout, "\033[?25h")

	prevLines := 0
	redraw := func() {
		if prevLines > 1 {
			fmt.Fprintf(os.Stdout, "\033[%dA", prevLines-1)
		}
		fmt.Fprint(os.Stdout, "\r\033[J")
		out, n := m.render(os.Stdout)
		fmt.Fprint(os.Stdout, out)
		prevLines = n
	}

	redraw()

	buf := make([]byte, 8)
	for !m.done {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			m.canceled = true
			break
		}
		m.handleKey(buf[:n])
		if !m.done {
			redraw()
		}
	}

	// Clear the interactive menu from screen before returning
	if prevLines > 1 {
		fmt.Fprintf(os.Stdout, "\033[%dA", prevLines-1)
	}
	fmt.Fprint(os.Stdout, "\r\033[J")

	if m.canceled {
		return nil, ErrCancelled
	}
	return m.selectedItems(), nil
}
