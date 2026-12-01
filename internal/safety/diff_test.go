package safety

import (
	"fmt"
	"strings"
	"testing"
)

func TestUnifiedDiffAndTruncationAt400Lines(t *testing.T) {
	// Identical texts -> empty diff.
	d, add, rem, trunc := UnifiedDiff("old", "new", "a\nb\n", "a\r\nb\r\n", 400)
	if d != "" || add != 0 || rem != 0 || trunc {
		t.Fatalf("identical diff = (%q, %d, %d, %v), want empty", d, add, rem, trunc)
	}

	// Standard hunk formatting.
	oldText := "line 1\nline 2\nline 3\nline 4\nline 5\n"
	newText := "line 1\nline 2\nline THREE\nline 4\nline 5\nline 6\n"
	d, add, rem, trunc = UnifiedDiff("before", "after", oldText, newText, 400)
	if trunc {
		t.Fatal("small diff must not truncate")
	}
	if add != 2 || rem != 1 {
		t.Fatalf("add=%d rem=%d, want 2, 1\ndiff:\n%s", add, rem, d)
	}
	for _, want := range []string{"--- before", "+++ after", "@@ ", "-line 3", "+line THREE", "+line 6"} {
		if !strings.Contains(d, want) {
			t.Fatalf("diff missing %q:\n%s", want, d)
		}
	}

	// Large diff exceeding 400 lines triggers truncation and summary "+N -M lines".
	var oldB, newB strings.Builder
	for i := 1; i <= 250; i++ {
		fmt.Fprintf(&oldB, "old line %03d\n", i)
		fmt.Fprintf(&newB, "new line %03d\n", i)
	}
	d, add, rem, trunc = UnifiedDiff("a", "b", oldB.String(), newB.String(), 400)
	if !trunc {
		t.Fatal("expected truncation for 500+ line diff")
	}
	if add != 250 || rem != 250 {
		t.Fatalf("add=%d rem=%d, want 250, 250", add, rem)
	}
	lines := strings.Split(strings.TrimSuffix(d, "\n"), "\n")
	if len(lines) > 401 {
		t.Fatalf("truncated diff has %d lines, want <= 401", len(lines))
	}
	if !strings.Contains(d, "+250 -250 lines") {
		t.Fatalf("expected '+250 -250 lines' summary in truncated diff, got tail: %q", lines[len(lines)-1])
	}
}
