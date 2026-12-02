package safety

import (
	"strings"
	"testing"
)

func TestCheckJiraWikiWarningsAllTraps(t *testing.T) {
	input := strings.Join([]string{
		"This has **bold** text",
		"Inline `code` snippet",
		"```go",
		"fmt.Println(1)",
		"```",
		"# Heading line",
		"Path uses {exKey} placeholder and {{/api/{itemId}}}",
		"See [docs](https://example.com/docs) for details",
		"Array field conforming[].signatures fails",
		"Python __init__ method",
		"Valid Jira: *bold*, {{mono}}, {code:java}",
		"**ignored inside code block** `x` # h {exKey} __init__ [a](https://x) a[].b",
		"{code}",
		"{noformat}",
		"**ignored inside noformat**",
		"{noformat}",
		"Valid macros: {quote}q{quote} {panel:title=T}p{panel} {color:red}r{color}",
		"Safe identifiers: RBS_0000_39 and escaped \\[\\] and \\{exKey}",
	}, "\n")

	warnings := CheckJiraWikiWarnings(input)
	joined := strings.Join(warnings, "\n")

	wantSubstrings := []string{
		"line 1:",  // **bold**
		"line 2:",  // `code`
		"line 3:",  // ```go
		"line 6:",  // # Heading
		"line 7:",  // {exKey}
		"line 8:",  // [docs](https://...)
		"line 9:",  // conforming[].signatures
		"line 10:", // __init__
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected warning for %q in:\n%s", want, joined)
		}
	}

	// Must NOT warn on valid lines or inside {code}/{noformat} blocks.
	for _, forbiddenLine := range []string{"line 11:", "line 12:", "line 13:", "line 14:", "line 15:", "line 16:", "line 17:", "line 18:"} {
		if strings.Contains(joined, forbiddenLine) {
			t.Errorf("unexpected false-positive warning on %s in:\n%s", forbiddenLine, joined)
		}
	}
}
