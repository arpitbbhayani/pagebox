package repo

import (
	"fmt"
	"strings"
)

type diffOp byte

const (
	diffEqual  diffOp = ' '
	diffDelete diffOp = '-'
	diffInsert diffOp = '+'
)

type diffLine struct {
	op   diffOp
	text string
}

// UnifiedDiff produces a standard unified diff between oldText and newText.
// Returns "" if the two texts are identical.
func UnifiedDiff(oldName, newName, oldText, newText string) string {
	if oldText == newText {
		return ""
	}
	a := splitLines(oldText)
	b := splitLines(newText)

	edits := computeLineDiff(a, b)
	return formatUnified(oldName, newName, edits, 3)
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	// If the string ends with a trailing newline, drop the empty trailing split element.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// computeLineDiff computes a line-level LCS diff. For very large files (>2000 lines each),
// it falls back to a simple full-replacement diff to keep memory bounded.
func computeLineDiff(a, b []string) []diffLine {
	n, m := len(a), len(b)
	if n == 0 {
		out := make([]diffLine, m)
		for i, l := range b {
			out[i] = diffLine{op: diffInsert, text: l}
		}
		return out
	}
	if m == 0 {
		out := make([]diffLine, n)
		for i, l := range a {
			out[i] = diffLine{op: diffDelete, text: l}
		}
		return out
	}

	// Trim common prefix and suffix to speed up typical edits.
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}

	aMid := a[prefix : n-suffix]
	bMid := b[prefix : m-suffix]

	var midEdits []diffLine
	if len(aMid)*len(bMid) > 4_000_000 {
		for _, l := range aMid {
			midEdits = append(midEdits, diffLine{op: diffDelete, text: l})
		}
		for _, l := range bMid {
			midEdits = append(midEdits, diffLine{op: diffInsert, text: l})
		}
	} else {
		midEdits = lcsDiff(aMid, bMid)
	}

	out := make([]diffLine, 0, prefix+len(midEdits)+suffix)
	for i := 0; i < prefix; i++ {
		out = append(out, diffLine{op: diffEqual, text: a[i]})
	}
	out = append(out, midEdits...)
	for i := n - suffix; i < n; i++ {
		out = append(out, diffLine{op: diffEqual, text: a[i]})
	}
	return out
}

func lcsDiff(a, b []string) []diffLine {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var out []diffLine
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, diffLine{op: diffEqual, text: a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, diffLine{op: diffDelete, text: a[i]})
			i++
		} else {
			out = append(out, diffLine{op: diffInsert, text: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffLine{op: diffDelete, text: a[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffLine{op: diffInsert, text: b[j]})
	}
	return out
}

func formatUnified(oldName, newName string, edits []diffLine, context int) string {
	type hunkRange struct{ start, end int }
	var ranges []hunkRange
	for i, e := range edits {
		if e.op == diffEqual {
			continue
		}
		s := i - context
		if s < 0 {
			s = 0
		}
		en := i + context + 1
		if en > len(edits) {
			en = len(edits)
		}
		if len(ranges) > 0 && s <= ranges[len(ranges)-1].end {
			ranges[len(ranges)-1].end = en
		} else {
			ranges = append(ranges, hunkRange{start: s, end: en})
		}
	}
	if len(ranges) == 0 {
		return ""
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n", oldName)
	fmt.Fprintf(&sb, "+++ %s\n", newName)

	// Precompute 1-based line numbers before each edit index.
	oldLine := make([]int, len(edits)+1)
	newLine := make([]int, len(edits)+1)
	ol, nl := 1, 1
	for i, e := range edits {
		oldLine[i] = ol
		newLine[i] = nl
		if e.op != diffInsert {
			ol++
		}
		if e.op != diffDelete {
			nl++
		}
	}
	oldLine[len(edits)] = ol
	newLine[len(edits)] = nl

	for _, r := range ranges {
		oldStart := oldLine[r.start]
		newStart := newLine[r.start]
		oldCount, newCount := 0, 0
		for i := r.start; i < r.end; i++ {
			if edits[i].op != diffInsert {
				oldCount++
			}
			if edits[i].op != diffDelete {
				newCount++
			}
		}
		if oldCount == 0 {
			oldStart = 0
		}
		if newCount == 0 {
			newStart = 0
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for i := r.start; i < r.end; i++ {
			sb.WriteByte(byte(edits[i].op))
			sb.WriteString(edits[i].text)
			sb.WriteByte('\n')
		}
	}

	return sb.String()
}
