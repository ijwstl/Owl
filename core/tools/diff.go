package tools

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	diffContextLines = 3
	maxDPMatrixCells = 4_000_000 // ~16MB int32 DP table cap before falling back to block diff
)

type diffOpKind uint8

const (
	diffEqual diffOpKind = iota
	diffDelete
	diffInsert
)

type diffOp struct {
	kind    diffOpKind
	line    string
	oldLine int // 1-based line number in before (for Equal/Delete) or next old line (for Insert)
	newLine int // 1-based line number in after (for Equal/Insert) or next new line (for Delete)
}

// UnifiedDiff computes a readable unified diff between before and after with 3 lines of context.
// It uses prefix/suffix trimming + LCS dynamic programming, gracefully falling back to a
// contiguous block replacement if the differing region exceeds maxDPMatrixCells.
func UnifiedDiff(path, before, after string) (diffText string, added int, removed int) {
	if before == after {
		return "", 0, 0
	}

	aLines, aEndsNL := splitDiffLines(before)
	bLines, bEndsNL := splitDiffLines(after)

	// Trim identical prefix and suffix to shrink the LCS problem dramatically on large files.
	prefix := 0
	minLen := len(aLines)
	if len(bLines) < minLen {
		minLen = len(bLines)
	}
	for prefix < minLen && aLines[prefix] == bLines[prefix] {
		prefix++
	}

	suffix := 0
	for suffix < len(aLines)-prefix && suffix < len(bLines)-prefix &&
		aLines[len(aLines)-1-suffix] == bLines[len(bLines)-1-suffix] {
		suffix++
	}

	midA := aLines[prefix : len(aLines)-suffix]
	midB := bLines[prefix : len(bLines)-suffix]

	var midOps []diffOp
	// Edge case: only trailing newline changed while line contents remained identical.
	if len(midA) == 0 && len(midB) == 0 && aEndsNL != bEndsNL && len(aLines) > 0 {
		prefix = len(aLines) - 1
		suffix = 0
		lastLine := aLines[prefix]
		midOps = []diffOp{
			{kind: diffDelete, line: lastLine},
			{kind: diffInsert, line: lastLine},
		}
	} else {
		midOps = diffMiddle(midA, midB)
	}

	ops := make([]diffOp, 0, len(aLines)+len(bLines))

	oldNum := 1
	newNum := 1
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: diffEqual, line: aLines[i], oldLine: oldNum, newLine: newNum})
		oldNum++
		newNum++
	}

	for _, op := range midOps {
		switch op.kind {
		case diffEqual:
			ops = append(ops, diffOp{kind: diffEqual, line: op.line, oldLine: oldNum, newLine: newNum})
			oldNum++
			newNum++
		case diffDelete:
			ops = append(ops, diffOp{kind: diffDelete, line: op.line, oldLine: oldNum, newLine: newNum})
			oldNum++
			removed++
		case diffInsert:
			ops = append(ops, diffOp{kind: diffInsert, line: op.line, oldLine: oldNum, newLine: newNum})
			newNum++
			added++
		}
	}

	for i := len(aLines) - suffix; i < len(aLines); i++ {
		ops = append(ops, diffOp{kind: diffEqual, line: aLines[i], oldLine: oldNum, newLine: newNum})
		oldNum++
		newNum++
	}

	if added == 0 && removed == 0 {
		return "", 0, 0
	}

	displayPath := formatDiffPath(path)

	type hunkRange struct {
		start int
		end   int // exclusive
	}
	var hunks []hunkRange
	for i, op := range ops {
		if op.kind == diffEqual {
			continue
		}
		start := i - diffContextLines
		if start < 0 {
			start = 0
		}
		end := i + diffContextLines + 1
		if end > len(ops) {
			end = len(ops)
		}
		if len(hunks) > 0 && start <= hunks[len(hunks)-1].end {
			if end > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = end
			}
		} else {
			hunks = append(hunks, hunkRange{start: start, end: end})
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", displayPath, displayPath)

	for _, h := range hunks {
		slice := ops[h.start:h.end]
		oldStart := slice[0].oldLine
		newStart := slice[0].newLine
		oldCount := 0
		newCount := 0
		for _, op := range slice {
			switch op.kind {
			case diffEqual:
				oldCount++
				newCount++
			case diffDelete:
				oldCount++
			case diffInsert:
				newCount++
			}
		}
		if oldCount == 0 {
			oldStart--
		}
		if newCount == 0 {
			newStart--
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range slice {
			switch op.kind {
			case diffEqual:
				b.WriteByte(' ')
				b.WriteString(op.line)
				b.WriteByte('\n')
			case diffDelete:
				b.WriteByte('-')
				b.WriteString(op.line)
				b.WriteByte('\n')
			case diffInsert:
				b.WriteByte('+')
				b.WriteString(op.line)
				b.WriteByte('\n')
			}
		}
	}

	return b.String(), added, removed
}

func diffMiddle(a, b []string) []diffOp {
	m := len(a)
	n := len(b)
	if m == 0 {
		ops := make([]diffOp, n)
		for j, line := range b {
			ops[j] = diffOp{kind: diffInsert, line: line}
		}
		return ops
	}
	if n == 0 {
		ops := make([]diffOp, m)
		for i, line := range a {
			ops[i] = diffOp{kind: diffDelete, line: line}
		}
		return ops
	}

	// Graceful fallback for very large differing sections to keep memory and latency bounded.
	if int64(m)*int64(n) > maxDPMatrixCells {
		ops := make([]diffOp, 0, m+n)
		for _, line := range a {
			ops = append(ops, diffOp{kind: diffDelete, line: line})
		}
		for _, line := range b {
			ops = append(ops, diffOp{kind: diffInsert, line: line})
		}
		return ops
	}

	// Bottom-up suffix LCS DP table: dp[i*(n+1)+j] = LCS(a[i:], b[j:]).
	cols := n + 1
	dp := make([]int32, (m+1)*cols)
	for i := m - 1; i >= 0; i-- {
		rowOffset := i * cols
		nextRowOffset := (i + 1) * cols
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[rowOffset+j] = dp[nextRowOffset+j+1] + 1
			} else {
				down := dp[nextRowOffset+j]
				right := dp[rowOffset+j+1]
				if down >= right {
					dp[rowOffset+j] = down
				} else {
					dp[rowOffset+j] = right
				}
			}
		}
	}

	ops := make([]diffOp, 0, m+n)
	i, j := 0, 0
	for i < m || j < n {
		if i < m && j < n && a[i] == b[j] {
			ops = append(ops, diffOp{kind: diffEqual, line: a[i]})
			i++
			j++
		} else if i < m && (j == n || dp[(i+1)*cols+j] >= dp[i*cols+j+1]) {
			ops = append(ops, diffOp{kind: diffDelete, line: a[i]})
			i++
		} else {
			ops = append(ops, diffOp{kind: diffInsert, line: b[j]})
			j++
		}
	}
	return ops
}

func splitDiffLines(s string) ([]string, bool) {
	if s == "" {
		return nil, false
	}
	endsNL := strings.HasSuffix(s, "\n")
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Split(trimmed, "\n"), endsNL
}

func formatDiffPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "file"
	}
	p = filepath.ToSlash(filepath.Clean(p))
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "file"
	}
	return p
}
