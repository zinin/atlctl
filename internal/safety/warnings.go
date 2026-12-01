package safety

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	reCodeTag     = regexp.MustCompile(`(?i)\{(code|noformat)(?::[^}\n]*)?\}`)
	reBoldMD      = regexp.MustCompile(`(^|[^\\])\*\*[^*\n]+\*\*`)
	reBacktick    = regexp.MustCompile("(^|[^\\\\`])`[^`\n]+`")
	reHeadingMD   = regexp.MustCompile(`^\s*#{1,6}\s+\S`)
	reMacroToken  = regexp.MustCompile(`^\{([A-Za-z][A-Za-z0-9_-]*)(?::[^}\n]*)?\}`)
	reLinkMD      = regexp.MustCompile(`(^|[^\\])\[[^\]\n]+\]\([^)\s]+\)`)
	reDoubleUnder = regexp.MustCompile(`(^|[^\\])__[^_\s][^_\n]*__`)
)

var knownJiraMacros = map[string]bool{
	"code":     true,
	"noformat": true,
	"quote":    true,
	"panel":    true,
	"color":    true,
}

// CheckJiraWikiWarnings scans Jira comment/description text for common Markdown
// and Jira wiki markup traps (§11.4, Appendix C). Lines inside {code} and {noformat}
// blocks are skipped to avoid false positives.
func CheckJiraWikiWarnings(text string) []string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	var warnings []string
	activeBlock := "" // "" | "code" | "noformat"

	for idx, line := range lines {
		lineNum := idx + 1
		startedInBlock := activeBlock != ""
		active, nextBlock := extractUnprotectedText(line, activeBlock)
		activeBlock = nextBlock

		if active == "" {
			continue
		}

		hasFence := strings.Contains(active, "```")
		if hasFence {
			warnings = append(warnings, fmt.Sprintf("line %d: triple backticks (\"```\") look like Markdown; Jira wiki code block is {code}...{code}", lineNum))
		} else if reBacktick.MatchString(active) {
			warnings = append(warnings, fmt.Sprintf("line %d: backticks (`...`) look like Markdown; Jira wiki monospace is {{...}}", lineNum))
		}

		if reBoldMD.MatchString(active) {
			warnings = append(warnings, fmt.Sprintf(`line %d: "**...**" looks like Markdown; Jira wiki bold is *...*`, lineNum))
		}

		if !startedInBlock && reHeadingMD.MatchString(active) {
			warnings = append(warnings, fmt.Sprintf(`line %d: leading "#" starts a numbered list in Jira wiki, not a heading (use h1./h2. or 1)/-)`, lineNum))
		}

		for _, macro := range findUnknownMacros(active) {
			warnings = append(warnings, fmt.Sprintf(`line %d: "{%s}" will be parsed as a Jira macro; avoid curly braces or escape them`, lineNum, macro))
		}

		if reLinkMD.MatchString(active) {
			warnings = append(warnings, fmt.Sprintf(`line %d: "[text](url)" looks like Markdown; Jira wiki link is [text|url]`, lineNum))
		}

		if hasAdjacentEmptyBrackets(active) {
			warnings = append(warnings, fmt.Sprintf(`line %d: unescaped "[]" adjacent to text may be parsed as a Jira link; escape as \[\]`, lineNum))
		}

		if reDoubleUnder.MatchString(active) {
			warnings = append(warnings, fmt.Sprintf(`line %d: "__...__" triggers emphasis in Jira wiki; escape underscores or wrap in {{...}}`, lineNum))
		}
	}

	return warnings
}

// extractUnprotectedText strips segments enclosed by {code}...{code} or {noformat}...{noformat}
// from line, returning the text outside code blocks and the updated block state for the next line.
func extractUnprotectedText(line, activeBlock string) (string, string) {
	var out strings.Builder
	pos := 0
	for pos < len(line) {
		loc := reCodeTag.FindStringSubmatchIndex(line[pos:])
		if loc == nil {
			if activeBlock == "" {
				out.WriteString(line[pos:])
			}
			break
		}
		tagStart := pos + loc[0]
		tagEnd := pos + loc[1]
		tagName := strings.ToLower(line[pos+loc[2] : pos+loc[3]])

		if activeBlock == "" {
			// Check for escaped \{code}.
			if tagStart > 0 && line[tagStart-1] == '\\' {
				out.WriteString(line[pos:tagEnd])
				pos = tagEnd
				continue
			}
			out.WriteString(line[pos:tagStart])
			activeBlock = tagName
		} else if activeBlock == tagName {
			activeBlock = ""
		}
		pos = tagEnd
	}
	return out.String(), activeBlock
}

// findUnknownMacros finds unescaped {name} or {name:...} tokens outside known Jira macros.
// Double braces {{ and }} (Jira monospace) are skipped as delimiters, while single {word} inside them is still checked.
func findUnknownMacros(s string) []string {
	var found []string
	seen := map[string]bool{}
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if i+1 < len(s) && ((s[i] == '{' && s[i+1] == '{') || (s[i] == '}' && s[i+1] == '}')) {
			i += 2
			continue
		}
		if s[i] == '{' {
			if m := reMacroToken.FindStringSubmatch(s[i:]); m != nil {
				name := m[1]
				if !knownJiraMacros[strings.ToLower(name)] && !seen[name] {
					seen[name] = true
					found = append(found, name)
				}
				i += len(m[0])
				continue
			}
		}
		i++
	}
	return found
}

// hasAdjacentEmptyBrackets detects unescaped "[]" touching non-whitespace (e.g. conforming[].signatures).
func hasAdjacentEmptyBrackets(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '[' && s[i+1] == ']' {
			if i > 0 && s[i-1] == '\\' {
				continue
			}
			leftAdj := i > 0 && s[i-1] != ' ' && s[i-1] != '\t'
			rightAdj := i+2 < len(s) && s[i+2] != ' ' && s[i+2] != '\t'
			if leftAdj || rightAdj {
				return true
			}
		}
	}
	return false
}
