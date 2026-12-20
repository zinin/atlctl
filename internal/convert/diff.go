package convert

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/zinin/atlctl/internal/output"
)

const (
	maxSectionTitleRunes = 60
	maxLabelNameRunes    = 60
	maxDiffSnippetRunes  = 120
	compactNodeByteLimit = 64 * 1024
)

// RoundTripDiff pinpoints the first canonical node where original storage
// and Markdown round-trip storage diverge.
type RoundTripDiff struct {
	Location string `json:"location"`
	Before   string `json:"before"`
	After    string `json:"after"`
}

var transparentDiffWrappers = map[string]bool{
	"tbody":              true,
	"thead":              true,
	"tfoot":              true,
	"ac:task-body":       true,
	"ac:rich-text-body":  true,
	"ac:plain-text-body": true,
}

func isTransparentWrapper(tag string) bool {
	return transparentDiffWrappers[strings.ToLower(strings.TrimSpace(tag))]
}

func isHeadingTag(tag string) bool {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	default:
		return false
	}
}

func attrsEqual(a, b []Attr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func friendlyKind(n *Node) string {
	if n == nil || n.Kind != ElementNode {
		return ""
	}
	tag := strings.ToLower(strings.TrimSpace(n.Name))
	switch tag {
	case "p":
		return "paragraph"
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return "heading"
	case "ol":
		return "ordered list"
	case "ul":
		return "bullet list"
	case "li":
		return "item"
	case "table":
		return "table"
	case "tr":
		return "row"
	case "td", "th":
		return "cell"
	case "blockquote":
		return "blockquote"
	case "ac:task-list":
		return "task list"
	case "ac:task":
		return "task"
	case "pre":
		return "preformatted block"
	case "hr":
		return "divider"
	case "ac:link":
		return "link"
	case "ac:image":
		return "image"
	case "ac:structured-macro":
		rawName := strings.ToLower(strings.TrimSpace(n.Attr("ac:name")))
		if rawName == "code" {
			return "code block"
		}
		name, _ := output.OneLine(rawName, maxLabelNameRunes)
		if name == "" {
			return "macro"
		}
		return fmt.Sprintf("macro %q", name)
	default:
		sanitized, _ := output.OneLine(tag, maxLabelNameRunes)
		return sanitized
	}
}

// findFirstDiff walks two canonical storage ASTs and returns the first
// mismatching node with its human-readable section/block path and snippets.
func findFirstDiff(orig, rt *Node) *RoundTripDiff {
	if nodesEqual(orig, rt) {
		return nil
	}
	if orig == nil || rt == nil || orig.Kind != rt.Kind || orig.Kind != ElementNode || orig.Name != rt.Name || !attrsEqual(orig.Attrs, rt.Attrs) {
		var path []string
		if orig != nil && orig.Kind == ElementNode && orig.Name != syntheticRootTag {
			path = appendSegment(path, orig, map[string]int{})
		} else if rt != nil && rt.Kind == ElementNode && rt.Name != syntheticRootTag {
			path = appendSegment(path, rt, map[string]int{})
		}
		return makeDiff(path, orig, rt)
	}
	return diffTopLevel(orig, rt)
}

func diffTopLevel(orig, rt *Node) *RoundTripDiff {
	var currentSection string
	counters := map[string]int{}

	sectionPath := func() []string {
		if currentSection == "" {
			return nil
		}
		return []string{fmt.Sprintf("section %q", currentSection)}
	}

	minLen := min(len(orig.Children), len(rt.Children))
	for i := 0; i < minLen; i++ {
		ac, bc := orig.Children[i], rt.Children[i]
		if nodesEqual(ac, bc) {
			if ac.Kind == ElementNode && isHeadingTag(ac.Name) {
				currentSection, _ = output.OneLine(ac.TextContent(), maxSectionTitleRunes)
				counters = map[string]int{}
			} else {
				recordMatchingChild(ac, counters)
			}
			continue
		}
		return diffMismatchedPair(ac, bc, sectionPath(), counters)
	}

	if len(orig.Children) != len(rt.Children) {
		path := sectionPath()
		if len(orig.Children) > minLen {
			extra := orig.Children[minLen]
			path = appendSegment(path, extra, counters)
			return makeDiff(path, extra, nil)
		}
		extra := rt.Children[minLen]
		path = appendSegment(path, extra, counters)
		return makeDiff(path, nil, extra)
	}
	return nil
}

func diffContainerChildren(a, b *Node, path []string, counters map[string]int) *RoundTripDiff {
	minLen := min(len(a.Children), len(b.Children))
	for i := 0; i < minLen; i++ {
		ac, bc := a.Children[i], b.Children[i]
		if nodesEqual(ac, bc) {
			recordMatchingChild(ac, counters)
			continue
		}
		return diffMismatchedPair(ac, bc, path, counters)
	}
	if len(a.Children) != len(b.Children) {
		if len(a.Children) > minLen {
			extra := a.Children[minLen]
			nextPath := appendSegment(path, extra, counters)
			return makeDiff(nextPath, extra, nil)
		}
		extra := b.Children[minLen]
		nextPath := appendSegment(path, extra, counters)
		return makeDiff(nextPath, nil, extra)
	}
	return nil
}

func diffMismatchedPair(ac, bc *Node, path []string, counters map[string]int) *RoundTripDiff {
	if ac != nil && bc != nil && ac.Kind == ElementNode && bc.Kind == ElementNode && ac.Name == bc.Name && attrsEqual(ac.Attrs, bc.Attrs) {
		if isTransparentWrapper(ac.Name) {
			return diffContainerChildren(ac, bc, path, counters)
		}
		nextPath := appendSegment(path, ac, counters)
		return diffContainerChildren(ac, bc, nextPath, map[string]int{})
	}
	nextPath := appendSegment(path, ac, counters)
	return makeDiff(nextPath, ac, bc)
}

func recordMatchingChild(n *Node, counters map[string]int) {
	if n == nil || n.Kind != ElementNode {
		return
	}
	if isTransparentWrapper(n.Name) {
		for _, ch := range n.Children {
			recordMatchingChild(ch, counters)
		}
		return
	}
	if kind := friendlyKind(n); kind != "" {
		counters[kind]++
	}
}

func appendSegment(path []string, n *Node, counters map[string]int) []string {
	if n == nil || n.Kind != ElementNode {
		return path
	}
	kind := friendlyKind(n)
	if kind == "" {
		return path
	}
	counters[kind]++
	return append(path, fmt.Sprintf("%s %d", kind, counters[kind]))
}

func makeDiff(path []string, a, b *Node) *RoundTripDiff {
	loc := strings.Join(path, " > ")
	loc, _ = output.OneLine(loc, 0)
	if loc == "" {
		loc = "document"
	}
	before, after := formatDiffPair(a, b, maxDiffSnippetRunes)
	return &RoundTripDiff{
		Location: loc,
		Before:   before,
		After:    after,
	}
}

func formatDiffPair(a, b *Node, maxRunes int) (string, string) {
	if a == nil && b == nil {
		return "(missing)", "(missing)"
	}
	if a == nil {
		after := formatSingleNode(b, maxRunes)
		if after == "(missing)" {
			after = output.Truncate(strconv.Quote(serializeCompactNode(b, compactNodeByteLimit)), maxRunes)
		}
		return "(missing)", after
	}
	if b == nil {
		before := formatSingleNode(a, maxRunes)
		if before == "(missing)" {
			before = output.Truncate(strconv.Quote(serializeCompactNode(a, compactNodeByteLimit)), maxRunes)
		}
		return before, "(missing)"
	}

	var rawA, rawB string
	if a.Kind == ElementNode && b.Kind == ElementNode && a.Name == b.Name && !attrsEqual(a.Attrs, b.Attrs) {
		rawA = serializeOpeningTag(a)
		rawB = serializeOpeningTag(b)
	} else {
		limit := 0
		if a.Kind != b.Kind || (a.Kind == ElementNode && b.Kind == ElementNode && a.Name != b.Name) {
			limit = compactNodeByteLimit
		}
		rawA = serializeCompactNode(a, limit)
		rawB = serializeCompactNode(b, limit)
		if rawA == rawB && a.Kind != b.Kind {
			if a.Kind == TextNode {
				rawA = strconv.Quote(a.Text)
			} else {
				rawB = strconv.Quote(b.Text)
			}
		}
	}

	fullA, _ := output.OneLine(rawA, 0)
	fullB, _ := output.OneLine(rawB, 0)
	if fullA == fullB && rawA != rawB {
		fullA = strconv.Quote(rawA)
		fullB = strconv.Quote(rawB)
	}
	if fullA == "" && fullB != "" {
		if rawA == "" {
			fullA = "(empty)"
		} else {
			fullA = strconv.Quote(rawA)
		}
		if fullA == fullB {
			fullA = strconv.Quote(rawA)
			fullB = strconv.Quote(rawB)
		}
	} else if fullB == "" && fullA != "" {
		if rawB == "" {
			fullB = "(empty)"
		} else {
			fullB = strconv.Quote(rawB)
		}
		if fullA == fullB {
			fullA = strconv.Quote(rawA)
			fullB = strconv.Quote(rawB)
		}
	}

	return windowDiffStrings(fullA, fullB, maxRunes)
}

func formatSingleNode(n *Node, maxRunes int) string {
	raw := serializeCompactNode(n, compactNodeByteLimit)
	one, _ := output.OneLine(raw, maxRunes)
	if one == "" {
		if raw == "" {
			return "(empty)"
		}
		return output.Truncate(strconv.Quote(raw), maxRunes)
	}
	return one
}

func serializeOpeningTag(n *Node) string {
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(n.Name)
	writeSortedAttrs(&b, n.Attrs)
	b.WriteByte('>')
	return b.String()
}

func writeSortedAttrs(b *strings.Builder, attrs []Attr) {
	if len(attrs) == 0 {
		return
	}
	sorted := append([]Attr(nil), attrs...)
	slices.SortFunc(sorted, func(a, b Attr) int {
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.Value, b.Value)
	})
	for _, a := range sorted {
		b.WriteByte(' ')
		b.WriteString(a.Name)
		b.WriteString(`="`)
		b.WriteString(xmlAttrReplacer.Replace(a.Value))
		b.WriteByte('"')
	}
}

func serializeCompactNode(n *Node, limitBytes int) string {
	if n == nil {
		return "(missing)"
	}
	if n.Kind == TextNode {
		return n.Text
	}
	var b strings.Builder
	writeCompactElement(&b, n, limitBytes)
	return b.String()
}

func writeCompactElement(b *strings.Builder, n *Node, limitBytes int) {
	if limitBytes > 0 && b.Len() >= limitBytes {
		return
	}
	if n.Kind == TextNode {
		b.WriteString(xmlTextReplacer.Replace(n.Text))
		return
	}
	b.WriteByte('<')
	b.WriteString(n.Name)
	writeSortedAttrs(b, n.Attrs)
	if len(n.Children) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	for _, ch := range n.Children {
		if limitBytes > 0 && b.Len() >= limitBytes {
			break
		}
		writeCompactElement(b, ch, limitBytes)
	}
	if limitBytes == 0 || b.Len() < limitBytes {
		b.WriteString("</")
		b.WriteString(n.Name)
		b.WriteByte('>')
	}
}

func windowDiffStrings(a, b string, maxRunes int) (string, string) {
	if maxRunes <= 0 {
		return a, b
	}
	ta := output.Truncate(a, maxRunes)
	tb := output.Truncate(b, maxRunes)
	if ta != tb || a == b || maxRunes < 2 {
		return ta, tb
	}

	ra := []rune(a)
	rb := []rune(b)
	diffIdx := 0
	for diffIdx < len(ra) && diffIdx < len(rb) && ra[diffIdx] == rb[diffIdx] {
		diffIdx++
	}

	contextBefore := min(20, max(0, (maxRunes-3)/4))
	start := max(1, diffIdx-contextBefore)
	if maxRunes >= 3 && diffIdx-start >= maxRunes-2 {
		start = diffIdx - (maxRunes - 3)
	} else if maxRunes == 2 {
		start = diffIdx
	}
	return sliceWindow(ra, start, maxRunes), sliceWindow(rb, start, maxRunes)
}

func sliceWindow(r []rune, start, maxRunes int) string {
	if start > len(r) {
		start = len(r)
	}
	tail := r[start:]
	budget := maxRunes - 1
	if len(tail) <= budget {
		return "…" + string(tail)
	}
	if budget <= 1 {
		return "…" + string(tail[:budget])
	}
	return "…" + string(tail[:budget-1]) + "…"
}

// DiffLostElements compares Confluence storage XHTML fragments and returns
// deterministically sorted human-readable warnings for every macro or lossy
// Confluence feature whose occurrence count decreases from curStorage to newStorage.
func DiffLostElements(curStorage, newStorage string) ([]string, error) {
	curRoot, err := ParseStorage(curStorage)
	if err != nil {
		return nil, err
	}
	newRoot, err := ParseStorage(newStorage)
	if err != nil {
		return nil, err
	}

	curCounts := countLossyElements(curRoot)
	newCounts := countLossyElements(newRoot)

	var warnings []string
	for label, curN := range curCounts {
		newN := newCounts[label]
		if curN <= newN {
			continue
		}
		if newN == 0 {
			warnings = append(warnings, fmt.Sprintf("will remove %s (%d)", label, curN))
		} else {
			warnings = append(warnings, fmt.Sprintf("will remove %d of %d %s", curN-newN, curN, label))
		}
	}
	slices.Sort(warnings)
	return warnings, nil
}

func countLossyElements(root *Node) map[string]int {
	counts := map[string]int{}
	if root == nil {
		return counts
	}

	var walk func(n *Node, inTable, inColgroup, inLayout bool, parentTag string)
	walk = func(n *Node, inTable, inColgroup, inLayout bool, parentTag string) {
		if n == nil || n.Kind != ElementNode {
			return
		}
		tag := strings.ToLower(strings.TrimSpace(n.Name))
		switch tag {
		case "colgroup":
			counts["table column widths (colgroup)"]++
			inColgroup = true
		case "col":
			if !inColgroup {
				counts["table column widths (colgroup)"]++
			}
		case "table":
			if inTable {
				counts["nested table"]++
			}
			inTable = true
		case "td", "th":
			if parseSpan(n.Attr("colspan")) > 1 || parseSpan(n.Attr("rowspan")) > 1 {
				counts["merged table cells"]++
			}
		case "ac:structured-macro":
			rawName := strings.ToLower(strings.TrimSpace(n.Attr("ac:name")))
			name, _ := output.OneLine(rawName, maxLabelNameRunes)
			if name == "" {
				name = "unknown"
			}
			counts[fmt.Sprintf("macro %q", name)]++
			switch {
			case rawName == "code":
				var hasUnsupportedLang, hasTitle, hasCollapse, hasOther bool
				for _, ch := range n.Children {
					if ch.Kind == ElementNode && strings.EqualFold(strings.TrimSpace(ch.Name), "ac:parameter") {
						pn := strings.ToLower(strings.TrimSpace(ch.Attr("ac:name")))
						switch pn {
						case "language":
							if raw := strings.TrimSpace(ch.TextContent()); raw != "" {
								if _, ok := NormalizeCodeLanguage(raw); !ok {
									hasUnsupportedLang = true
								}
							}
						case "title":
							hasTitle = true
						case "collapse":
							hasCollapse = true
						default:
							hasOther = true
						}
					}
				}
				if hasUnsupportedLang {
					counts["code macro with unsupported language"]++
				}
				if hasTitle {
					counts["code macro with title"]++
				}
				if hasCollapse {
					counts["code macro with collapse parameter"]++
				}
				if hasOther {
					counts["code macro parameters"]++
				}
			case calloutMacros[rawName]:
				hasExtraParam := false
				for _, ch := range n.Children {
					if ch.Kind == ElementNode && strings.EqualFold(strings.TrimSpace(ch.Name), "ac:parameter") {
						pn := strings.ToLower(strings.TrimSpace(ch.Attr("ac:name")))
						if pn != "title" {
							hasExtraParam = true
							break
						}
					}
				}
				if hasExtraParam {
					counts[rawName+" macro parameters"]++
				}
			}
		case "ac:image":
			for _, a := range n.Attrs {
				an := strings.ToLower(strings.TrimSpace(a.Name))
				if invisibleEditorAttrs[an] || an == "ac:alt" {
					continue
				}
				counts["image attributes"]++
				break
			}
		case "ri:attachment":
			for _, ch := range n.Children {
				if ch != nil && ch.Kind == ElementNode {
					ct := strings.ToLower(strings.TrimSpace(ch.Name))
					if ct == "ri:page" || ct == "ri:blog-post" {
						counts["cross-page attachment reference"]++
						break
					}
				}
			}
		case "ac:link":
			if strings.TrimSpace(n.Attr("ac:anchor")) != "" {
				counts["page section anchor"]++
			}
		case "time":
			counts["date (time)"]++
		case "ac:emoticon":
			counts["emoticon"]++
		case "ac:layout":
			counts["page layout"]++
			inLayout = true
		case "ac:layout-section":
			if !inLayout {
				counts["page layout"]++
			}
		case "ac:inline-comment-marker":
			counts["inline comments"]++
		case "ac:placeholder":
			counts["template placeholder"]++
		case "u", "sub", "sup":
			counts["underline/subscript/superscript"]++
		case "pre":
			counts["preformatted block (pre)"]++
		case "font":
			counts["text color/styling"]++
		case "span":
			var filtered []Attr
			for _, a := range n.Attrs {
				an := strings.ToLower(strings.TrimSpace(a.Name))
				if !invisibleEditorAttrs[an] {
					filtered = append(filtered, Attr{Name: an, Value: a.Value})
				}
			}
			if len(filtered) > 0 && !isPureLineThroughSpan(filtered) && (parentTag != "ac:task-body" || !isPlaceholderTaskSpan(filtered)) {
				counts["text color/styling"]++
			}
		}

		for _, ch := range n.Children {
			walk(ch, inTable, inColgroup, inLayout, tag)
		}
	}
	walk(root, false, false, false, "")
	return counts
}
