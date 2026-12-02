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

func TestUnifiedDiffExactOutput(t *testing.T) {
	t.Run("middle change with 3 lines of context", func(t *testing.T) {
		oldText := "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\nl9\n"
		newText := "l1\nl2\nl3\nl4\nFIVE\nl6\nl7\nl8\nl9\n"
		got, add, rem, trunc := UnifiedDiff("old", "new", oldText, newText, 400)
		want := "--- old\n" +
			"+++ new\n" +
			"@@ -2,7 +2,7 @@\n" +
			" l2\n" +
			" l3\n" +
			" l4\n" +
			"-l5\n" +
			"+FIVE\n" +
			" l6\n" +
			" l7\n" +
			" l8\n"
		if add != 1 || rem != 1 || trunc || got != want {
			t.Fatalf("got (add=%d rem=%d trunc=%v):\n%s\nwant:\n%s", add, rem, trunc, got, want)
		}
	})

	t.Run("pure insertion into empty old text", func(t *testing.T) {
		got, add, rem, trunc := UnifiedDiff("old", "new", "", "alpha\nbeta\ngamma\n", 400)
		want := "--- old\n" +
			"+++ new\n" +
			"@@ -0,0 +1,3 @@\n" +
			"+alpha\n" +
			"+beta\n" +
			"+gamma\n"
		if add != 3 || rem != 0 || trunc || got != want {
			t.Fatalf("got (add=%d rem=%d trunc=%v):\n%s\nwant:\n%s", add, rem, trunc, got, want)
		}
	})

	t.Run("pure deletion to empty new text", func(t *testing.T) {
		got, add, rem, trunc := UnifiedDiff("old", "new", "alpha\nbeta\n", "", 400)
		want := "--- old\n" +
			"+++ new\n" +
			"@@ -1,2 +0,0 @@\n" +
			"-alpha\n" +
			"-beta\n"
		if add != 0 || rem != 2 || trunc || got != want {
			t.Fatalf("got (add=%d rem=%d trunc=%v):\n%s\nwant:\n%s", add, rem, trunc, got, want)
		}
	})

	t.Run("two nearby changes merge into one hunk", func(t *testing.T) {
		oldText := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"
		newText := "1\nTWO\n3\n4\n5\n6\n7\nEIGHT\n9\n10\n"
		got, add, rem, trunc := UnifiedDiff("old", "new", oldText, newText, 400)
		want := "--- old\n" +
			"+++ new\n" +
			"@@ -1,10 +1,10 @@\n" +
			" 1\n" +
			"-2\n" +
			"+TWO\n" +
			" 3\n" +
			" 4\n" +
			" 5\n" +
			" 6\n" +
			" 7\n" +
			"-8\n" +
			"+EIGHT\n" +
			" 9\n" +
			" 10\n"
		if add != 2 || rem != 2 || trunc || got != want {
			t.Fatalf("got (add=%d rem=%d trunc=%v):\n%s\nwant:\n%s", add, rem, trunc, got, want)
		}
	})

	t.Run("two distant changes stay in two hunks", func(t *testing.T) {
		oldText := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n"
		newText := "1\nTWO\n3\n4\n5\n6\n7\n8\n9\n10\nELEVEN\n12\n"
		got, add, rem, trunc := UnifiedDiff("old", "new", oldText, newText, 400)
		want := "--- old\n" +
			"+++ new\n" +
			"@@ -1,5 +1,5 @@\n" +
			" 1\n" +
			"-2\n" +
			"+TWO\n" +
			" 3\n" +
			" 4\n" +
			" 5\n" +
			"@@ -8,5 +8,5 @@\n" +
			" 8\n" +
			" 9\n" +
			" 10\n" +
			"-11\n" +
			"+ELEVEN\n" +
			" 12\n"
		if add != 2 || rem != 2 || trunc || got != want {
			t.Fatalf("got (add=%d rem=%d trunc=%v):\n%s\nwant:\n%s", add, rem, trunc, got, want)
		}
	})

	t.Run("truncation summary line exact output", func(t *testing.T) {
		got, add, rem, trunc := UnifiedDiff("old", "new", "a\nb\nc\n", "A\nB\nC\n", 5)
		want := "--- old\n" +
			"+++ new\n" +
			"@@ -1,3 +1,3 @@\n" +
			"-a\n" +
			"-b\n" +
			"... (truncated; +3 -3 lines)\n"
		if add != 3 || rem != 3 || !trunc || got != want {
			t.Fatalf("got (add=%d rem=%d trunc=%v):\n%s\nwant:\n%s", add, rem, trunc, got, want)
		}
	})
}

func TestUnifiedDiffFallbackCap(t *testing.T) {
	const fallbackNote = "(line diff skipped: more than 1000 changed lines; showing full replacement)"

	t.Run("600 dissimilar lines trigger fallback note after truncation", func(t *testing.T) {
		var oldB, newB strings.Builder
		for i := 1; i <= 600; i++ {
			fmt.Fprintf(&oldB, "old %04d\n", i)
			fmt.Fprintf(&newB, "new %04d\n", i)
		}
		d, add, rem, trunc := UnifiedDiff("old", "new", oldB.String(), newB.String(), 400)
		if add != 600 || rem != 600 || !trunc {
			t.Fatalf("got add=%d rem=%d trunc=%v, want 600, 600, true", add, rem, trunc)
		}
		lines := strings.Split(strings.TrimSuffix(d, "\n"), "\n")
		if len(lines) < 2 {
			t.Fatalf("unexpected short diff:\n%s", d)
		}
		if lines[len(lines)-2] != "... (truncated; +600 -600 lines)" {
			t.Fatalf("penultimate line = %q, want truncation summary", lines[len(lines)-2])
		}
		if lines[len(lines)-1] != fallbackNote {
			t.Fatalf("final line = %q, want %q", lines[len(lines)-1], fallbackNote)
		}

		// Without truncation, fallback note is still appended as the final line.
		dFull, addFull, remFull, truncFull := UnifiedDiff("old", "new", oldB.String(), newB.String(), 2000)
		if addFull != 600 || remFull != 600 || truncFull {
			t.Fatalf("full got add=%d rem=%d trunc=%v, want 600, 600, false", addFull, remFull, truncFull)
		}
		fullLines := strings.Split(strings.TrimSuffix(dFull, "\n"), "\n")
		if fullLines[len(fullLines)-1] != fallbackNote {
			t.Fatalf("untruncated final line = %q, want %q", fullLines[len(fullLines)-1], fallbackNote)
		}
	})

	t.Run("few hundred changed lines stay below cap with minimal diff and no note", func(t *testing.T) {
		var oldB, newB strings.Builder
		for i := 1; i <= 500; i++ {
			if i <= 200 {
				fmt.Fprintf(&oldB, "before %04d\n", i)
				fmt.Fprintf(&newB, "after %04d\n", i)
			} else {
				fmt.Fprintf(&oldB, "same %04d\n", i)
				fmt.Fprintf(&newB, "same %04d\n", i)
			}
		}
		d, add, rem, trunc := UnifiedDiff("old", "new", oldB.String(), newB.String(), 1000)
		if add != 200 || rem != 200 || trunc {
			t.Fatalf("got add=%d rem=%d trunc=%v, want 200, 200, false", add, rem, trunc)
		}
		if strings.Contains(d, fallbackNote) {
			t.Fatalf("diff below cap must not contain fallback note:\n%s", d)
		}
		if strings.Contains(d, "-same 0201") || strings.Contains(d, "+same 0201") || !strings.Contains(d, " same 0201\n") {
			t.Fatalf("expected minimal diff keeping unchanged line 201 as context")
		}
	})
}

func TestUnifiedDiffTrailingNewlineOnlyIsEmpty(t *testing.T) {
	for _, pair := range [][2]string{
		{"x\ny", "x\ny\n"},
		{"x\ny\n", "x\ny"},
		{"single", "single\n"},
	} {
		d, add, rem, trunc := UnifiedDiff("a", "b", pair[0], pair[1], 0)
		if d != "" || add != 0 || rem != 0 || trunc {
			t.Fatalf("UnifiedDiff(%q, %q) = (%q, %d, %d, %v), want empty diff and zero counts",
				pair[0], pair[1], d, add, rem, trunc)
		}
	}
}
