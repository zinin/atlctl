package safety

import (
	"fmt"
	"strings"
)

// DefaultDiffMaxLines is the maximum number of unified diff lines displayed before truncation (§11.6).
const DefaultDiffMaxLines = 400

type diffOpKind int

const (
	opEqual diffOpKind = iota
	opDelete
	opInsert
)

type diffOp struct {
	kind diffOpKind
	line string
}

// UnifiedDiff computes a standard unified diff with 3 lines of context between oldText and newText.
// Texts that are identical or differ only by a trailing newline return an empty diff with zero counts.
// If the rendered diff exceeds maxLines (default 400), output is truncated with a "+N -M lines" summary.
func UnifiedDiff(oldLabel, newLabel, oldText, newText string, maxLines int) (diff string, added int, removed int, truncated bool) {
	oldNorm := strings.ReplaceAll(oldText, "\r\n", "\n")
	newNorm := strings.ReplaceAll(newText, "\r\n", "\n")
	if oldNorm == newNorm {
		return "", 0, 0, false
	}
	if maxLines <= 0 {
		maxLines = DefaultDiffMaxLines
	}

	a := splitDiffLines(oldNorm)
	b := splitDiffLines(newNorm)
	ops, fallback := myersDiff(a, b)

	for _, op := range ops {
		switch op.kind {
		case opInsert:
			added++
		case opDelete:
			removed++
		}
	}
	if added == 0 && removed == 0 {
		return "", 0, 0, false
	}

	lines := formatUnifiedHunks(oldLabel, newLabel, ops, 3)
	if len(lines) > maxLines {
		truncated = true
		lines = append(lines[:maxLines], fmt.Sprintf("... (truncated; +%d -%d lines)", added, removed))
	}
	if fallback {
		lines = append(lines, "(line diff skipped: more than 1000 changed lines; showing full replacement)")
	}
	return strings.Join(lines, "\n") + "\n", added, removed, truncated
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Split(trimmed, "\n")
}

// myersDiff computes a shortest edit script between line slices a and b.
// Edit distance above 1000 lines falls back to a full replacement (delete-all/insert-all),
// bounding snapshot memory to ~16 MiB (1001 × 2001 ints), and reports fallback=true.
func myersDiff(a, b []string) ([]diffOp, bool) {
	n, m := len(a), len(b)
	maxD := n + m
	const capD = 1000
	if maxD > capD {
		maxD = capD
	}
	offset := maxD
	v := make([]int, 2*maxD+1)
	trace := make([][]int, 0, 64)

	found := false
	for d := 0; d <= maxD; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
		if found {
			break
		}
	}

	if !found {
		ops := make([]diffOp, 0, n+m)
		for _, line := range a {
			ops = append(ops, diffOp{kind: opDelete, line: line})
		}
		for _, line := range b {
			ops = append(ops, diffOp{kind: opInsert, line: line})
		}
		return ops, true
	}

	// Backtrack to construct edit operations.
	var rev []diffOp
	x, y := n, m
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[offset+k-1] < prev[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, diffOp{kind: opEqual, line: a[x-1]})
			x--
			y--
		}
		if x == prevX {
			rev = append(rev, diffOp{kind: opInsert, line: b[prevY]})
		} else {
			rev = append(rev, diffOp{kind: opDelete, line: a[prevX]})
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		rev = append(rev, diffOp{kind: opEqual, line: a[x-1]})
		x--
		y--
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, false
}

func formatUnifiedHunks(oldLabel, newLabel string, ops []diffOp, context int) []string {
	type indexedOp struct {
		op   diffOp
		oldN int // 1-based line number in old
		newN int // 1-based line number in new
	}
	indexed := make([]indexedOp, len(ops))
	oldLine, newLine := 1, 1
	for i, op := range ops {
		indexed[i] = indexedOp{op: op, oldN: oldLine, newN: newLine}
		switch op.kind {
		case opEqual:
			oldLine++
			newLine++
		case opDelete:
			oldLine++
		case opInsert:
			newLine++
		}
	}

	type span struct{ start, end int }
	var spans []span
	for i, item := range indexed {
		if item.op.kind == opEqual {
			continue
		}
		s := i - context
		if s < 0 {
			s = 0
		}
		e := i + context + 1
		if e > len(indexed) {
			e = len(indexed)
		}
		if len(spans) > 0 && s <= spans[len(spans)-1].end {
			if e > spans[len(spans)-1].end {
				spans[len(spans)-1].end = e
			}
		} else {
			spans = append(spans, span{start: s, end: e})
		}
	}

	out := []string{
		"--- " + oldLabel,
		"+++ " + newLabel,
	}
	for _, sp := range spans {
		slice := indexed[sp.start:sp.end]
		oldStart, newStart := 0, 0
		oldCount, newCount := 0, 0
		for _, item := range slice {
			if item.op.kind != opInsert {
				if oldStart == 0 {
					oldStart = item.oldN
				}
				oldCount++
			}
			if item.op.kind != opDelete {
				if newStart == 0 {
					newStart = item.newN
				}
				newCount++
			}
		}
		if oldCount == 0 && len(slice) > 0 {
			oldStart = slice[0].oldN - 1
		}
		if newCount == 0 && len(slice) > 0 {
			newStart = slice[0].newN - 1
		}
		out = append(out, fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount))
		for _, item := range slice {
			switch item.op.kind {
			case opEqual:
				out = append(out, " "+item.op.line)
			case opDelete:
				out = append(out, "-"+item.op.line)
			case opInsert:
				out = append(out, "+"+item.op.line)
			}
		}
	}
	return out
}
