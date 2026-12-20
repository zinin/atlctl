package convert

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/zinin/atlctl/internal/output"
)

const maxEditabilityReasons = 5

// Editability reports whether a Confluence page can be round-tripped through
// Markdown without losing visible content or formatting (§12.4).
type Editability struct {
	Editable  bool           `json:"editable"`
	Reasons   []string       `json:"reasons,omitempty"`
	FirstDiff *RoundTripDiff `json:"first_diff,omitempty"`
}

// invisibleEditorAttrs are Confluence 10.2 editor metadata attributes that carry no visible content (§12.4, §20.9).
var invisibleEditorAttrs = map[string]bool{
	"ac:macro-id":              true,
	"ac:schema-version":        true,
	"ac:local-id":              true,
	"local-id":                 true,
	"data-local-id":            true,
	"data-uuid":                true,
	"contenteditable":          true,
	"data-snooker-col-series":  true,
	"data-snooker-locked-cols": true,
	"data-mce-resize":          true,
}

var containerOnlyTags = map[string]bool{
	syntheticRootTag:      true,
	"ul":                  true,
	"ol":                  true,
	"table":               true,
	"tbody":               true,
	"thead":               true,
	"tfoot":               true,
	"tr":                  true,
	"ac:task-list":        true,
	"ac:task":             true,
	"ac:structured-macro": true,
	"ac:link":             true,
	"ac:image":            true,
	"blockquote":          true,
	"ac:rich-text-body":   true,
	"ac:layout":           true,
	"ac:layout-section":   true,
	"ac:layout-cell":      true,
}

var blockTrimTags = map[string]bool{
	syntheticRootTag:          true,
	"p":                       true,
	"h1":                      true,
	"h2":                      true,
	"h3":                      true,
	"h4":                      true,
	"h5":                      true,
	"h6":                      true,
	"li":                      true,
	"td":                      true,
	"th":                      true,
	"div":                     true,
	"blockquote":              true,
	"ac:rich-text-body":       true,
	"ac:task-body":            true,
	"ac:task-status":          true,
	"ac:parameter":            true,
	"ac:plain-text-link-body": true,
	"ac:link-body":            true,
}

// Canonicalize returns a canonicalized clone of root per §12.4 for lossless round-trip comparison.
func Canonicalize(root *Node, resolveUser UserResolver) *Node {
	return canonicalizeWithSpace(root, resolveUser, "")
}

func canonicalizeWithSpace(root *Node, resolveUser UserResolver, defaultSpace string) *Node {
	if root == nil {
		return &Node{Kind: ElementNode, Name: syntheticRootTag}
	}
	res := canonNode(root, resolveUser, defaultSpace, false, "")
	if len(res) == 1 && res[0].Kind == ElementNode {
		return res[0]
	}
	return &Node{Kind: ElementNode, Name: syntheticRootTag, Children: res}
}

func canonNode(n *Node, resolveUser UserResolver, defaultSpace string, preserveWS bool, parentTag string) []*Node {
	if n.Kind == TextNode {
		text := strings.ReplaceAll(n.Text, "\r\n", "\n")
		if preserveWS {
			return []*Node{{Kind: TextNode, Text: text}}
		}
		collapsed := collapseWhitespace(text)
		if collapsed == "" {
			return nil
		}
		return []*Node{{Kind: TextNode, Text: collapsed}}
	}

	tag := strings.ToLower(strings.TrimSpace(n.Name))
	if tag == "ac:task-id" {
		return nil
	}

	// Copy and filter attributes.
	attrs := make([]Attr, 0, len(n.Attrs))
	for _, a := range n.Attrs {
		an := strings.ToLower(strings.TrimSpace(a.Name))
		if invisibleEditorAttrs[an] {
			continue
		}
		attrs = append(attrs, Attr{Name: an, Value: a.Value})
	}

	// Tag equivalences (§12.4).
	switch tag {
	case "b":
		tag = "strong"
	case "i":
		tag = "em"
	case "s", "strike":
		tag = "del"
	case "span":
		if isPureLineThroughSpan(attrs) {
			tag = "del"
			attrs = nil
		} else if parentTag == "ac:task-body" && isPlaceholderTaskSpan(attrs) {
			var unwrapped []*Node
			for _, ch := range n.Children {
				unwrapped = append(unwrapped, canonNode(ch, resolveUser, defaultSpace, preserveWS, parentTag)...)
			}
			return unwrapped
		}
	}

	// Normalize user mentions so ri:userkey and ri:username for the same user compare equal (§12.4).
	if tag == "ri:user" {
		attrs = canonicalizeUserAttrs(attrs, resolveUser)
	}
	// Default space key for same-space page links.
	if tag == "ri:page" && defaultSpace != "" {
		hasSpace := false
		for _, a := range attrs {
			if a.Name == "ri:space-key" && strings.TrimSpace(a.Value) != "" {
				hasSpace = true
				break
			}
		}
		if !hasSpace {
			attrs = append(attrs, Attr{Name: "ri:space-key", Value: defaultSpace})
		}
	}

	slices.SortFunc(attrs, func(a, b Attr) int {
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.Value, b.Value)
	})

	childPreserve := preserveWS || tag == "ac:plain-text-body" || tag == "pre"

	var children []*Node
	for _, ch := range n.Children {
		children = append(children, canonNode(ch, resolveUser, defaultSpace, childPreserve, tag)...)
	}

	// Merge adjacent text nodes (including former CDATA segments).
	children = mergeAdjacentText(children, childPreserve)

	if childPreserve {
		for _, ch := range children {
			if ch.Kind == TextNode {
				ch.Text = strings.TrimRight(ch.Text, "\n")
			}
		}
	} else {
		if containerOnlyTags[tag] {
			children = dropWhitespaceOnlyText(children)
		}
		if blockTrimTags[tag] {
			children = trimEdgeText(children)
		}
	}

	// Table normalization: merge attribute-less thead/tbody rows into a single tbody.
	if tag == "table" {
		children = canonicalizeTableChildren(children)
	}

	// Unwrap attribute-less <p> separated by block boundaries inside <li>, <td>, <th>, <ac:task-body>.
	if tag == "li" || tag == "td" || tag == "th" || tag == "ac:task-body" {
		children = trimBlockAdjacentWhitespace(children)
		children = unwrapBlockSeparatedParagraphs(children)
		children = mergeAdjacentText(children, false)
		children = trimEdgeText(children)
	}

	// Canonicalize ac:link bodies equal to page title or attachment filename (§12.4).
	if tag == "ac:link" {
		children = canonicalizeAcLinkChildren(children)
	}

	// Canonicalize ac:structured-macro parameters (code language normalization + sorted param order).
	if tag == "ac:structured-macro" {
		macroName := strings.ToLower(strings.TrimSpace(findAttrValue(attrs, "ac:name")))
		children = canonicalizeMacroChildren(macroName, children)
	}

	// Drop empty attribute-less paragraphs (§12.4).
	if tag == "p" && len(attrs) == 0 && isEmptyParagraphChildren(children) {
		return nil
	}

	return []*Node{{
		Kind:     ElementNode,
		Name:     tag,
		Attrs:    attrs,
		Children: children,
	}}
}

func isPureLineThroughSpan(attrs []Attr) bool {
	if len(attrs) != 1 || attrs[0].Name != "style" {
		return false
	}
	decls := strings.Split(attrs[0].Value, ";")
	foundStrike := false
	for _, d := range decls {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		k, v, ok := strings.Cut(d, ":")
		if !ok {
			return false
		}
		if strings.EqualFold(strings.TrimSpace(k), "text-decoration") &&
			strings.EqualFold(strings.TrimSpace(v), "line-through") {
			foundStrike = true
			continue
		}
		return false
	}
	return foundStrike
}

func isPlaceholderTaskSpan(attrs []Attr) bool {
	return len(attrs) == 1 && attrs[0].Name == "class" && strings.TrimSpace(attrs[0].Value) == "placeholder-inline-tasks"
}

func canonicalizeUserAttrs(attrs []Attr, resolveUser UserResolver) []Attr {
	var userKey, username string
	for _, a := range attrs {
		switch a.Name {
		case "ri:userkey":
			userKey = strings.TrimSpace(a.Value)
		case "ri:username":
			username = strings.TrimSpace(a.Value)
		}
	}
	if resolveUser != nil && (userKey != "" || username != "") {
		if _, resolved, ok := resolveUser(userKey, username); ok && resolved != "" {
			return []Attr{{Name: "ri:username", Value: strings.ToLower(strings.TrimSpace(resolved))}}
		}
	}
	if username != "" {
		return []Attr{{Name: "ri:username", Value: strings.ToLower(username)}}
	}
	return attrs
}

func canonicalizeTableChildren(children []*Node) []*Node {
	var out []*Node
	var rows []*Node
	flushRows := func() {
		if len(rows) > 0 {
			out = append(out, &Node{Kind: ElementNode, Name: "tbody", Children: rows})
			rows = nil
		}
	}
	for _, ch := range children {
		if ch.Kind == ElementNode && (ch.Name == "thead" || ch.Name == "tbody") && len(ch.Attrs) == 0 {
			for _, r := range ch.Children {
				if r.Kind == ElementNode && r.Name == "tr" {
					rows = append(rows, r)
				} else {
					flushRows()
					out = append(out, r)
				}
			}
			continue
		}
		if ch.Kind == ElementNode && ch.Name == "tr" {
			rows = append(rows, ch)
			continue
		}
		flushRows()
		out = append(out, ch)
	}
	flushRows()
	return out
}

var blockContainerSiblingTags = map[string]bool{
	"ul":                true,
	"ol":                true,
	"ac:task-list":      true,
	"table":             true,
	"blockquote":        true,
	"pre":               true,
	"hr":                true,
	"h1":                true,
	"h2":                true,
	"h3":                true,
	"h4":                true,
	"h5":                true,
	"h6":                true,
	"ac:layout":         true,
	"ac:layout-section": true,
	"ac:layout-cell":    true,
}

var inlineMacroNames = map[string]bool{
	"status": true,
	"jira":   true,
	"anchor": true,
}

func isBlockContainerSibling(n *Node) bool {
	if n == nil || n.Kind != ElementNode {
		return false
	}
	tag := strings.ToLower(strings.TrimSpace(n.Name))
	if blockContainerSiblingTags[tag] {
		return true
	}
	if tag == "ac:structured-macro" {
		macroName := strings.ToLower(strings.TrimSpace(findAttrValue(n.Attrs, "ac:name")))
		return !inlineMacroNames[macroName]
	}
	return false
}

func isBlockLevelChild(n *Node) bool {
	return n != nil && n.Kind == ElementNode && (strings.EqualFold(strings.TrimSpace(n.Name), "p") || isBlockContainerSibling(n))
}

func trimBlockAdjacentWhitespace(children []*Node) []*Node {
	if len(children) == 0 {
		return children
	}
	var out []*Node
	for i, ch := range children {
		if ch != nil && ch.Kind == TextNode {
			text := ch.Text
			if i > 0 && isBlockLevelChild(children[i-1]) {
				text = strings.TrimLeft(text, " ")
			}
			if i+1 < len(children) && isBlockLevelChild(children[i+1]) {
				text = strings.TrimRight(text, " ")
			}
			if text != ch.Text {
				if out == nil {
					out = make([]*Node, 0, len(children))
					out = append(out, children[:i]...)
				}
				if text != "" {
					out = append(out, &Node{Kind: TextNode, Text: text})
				}
				continue
			}
		}
		if out != nil {
			out = append(out, ch)
		}
	}
	if out == nil {
		return children
	}
	return out
}

func unwrapBlockSeparatedParagraphs(children []*Node) []*Node {
	if len(children) == 0 {
		return children
	}
	var out []*Node
	for i, ch := range children {
		if ch != nil && ch.Kind == ElementNode && strings.EqualFold(strings.TrimSpace(ch.Name), "p") && len(ch.Attrs) == 0 &&
			(i == 0 || isBlockContainerSibling(children[i-1])) &&
			(i == len(children)-1 || isBlockContainerSibling(children[i+1])) {
			if out == nil {
				out = make([]*Node, 0, len(children)+len(ch.Children))
				out = append(out, children[:i]...)
			}
			out = append(out, ch.Children...)
			continue
		}
		if out != nil {
			out = append(out, ch)
		}
	}
	if out == nil {
		return children
	}
	return out
}

func canonicalizeAcLinkChildren(children []*Node) []*Node {
	var targetTitle string
	for _, ch := range children {
		if ch.Kind != ElementNode {
			continue
		}
		switch ch.Name {
		case "ri:page":
			targetTitle = strings.TrimSpace(findAttrValue(ch.Attrs, "ri:content-title"))
		case "ri:attachment":
			targetTitle = strings.TrimSpace(findAttrValue(ch.Attrs, "ri:filename"))
		}
	}
	normTarget := strings.TrimSpace(collapseWhitespace(targetTitle))
	out := make([]*Node, 0, len(children))
	for _, ch := range children {
		if ch.Kind == ElementNode && (ch.Name == "ac:plain-text-link-body" || ch.Name == "ac:link-body") {
			plainOnly := true
			for _, gc := range ch.Children {
				if gc.Kind != TextNode {
					plainOnly = false
					break
				}
			}
			if plainOnly {
				txt := strings.TrimSpace(ch.TextContent())
				if txt == "" || (normTarget != "" && txt == normTarget) {
					continue
				}
				// Unify plain-only link-body and plain-text-link-body.
				ch = &Node{
					Kind:     ElementNode,
					Name:     "ac:plain-text-link-body",
					Children: []*Node{{Kind: TextNode, Text: txt}},
				}
			}
		}
		out = append(out, ch)
	}
	return out
}

func canonicalizeMacroChildren(macroName string, children []*Node) []*Node {
	var params []*Node
	var others []*Node
	for _, ch := range children {
		if ch.Kind == ElementNode && ch.Name == "ac:parameter" {
			if macroName == "code" && strings.EqualFold(findAttrValue(ch.Attrs, "ac:name"), "language") {
				raw := strings.TrimSpace(ch.TextContent())
				if canon, ok := NormalizeCodeLanguage(raw); ok {
					ch = &Node{
						Kind:     ElementNode,
						Name:     "ac:parameter",
						Attrs:    ch.Attrs,
						Children: []*Node{{Kind: TextNode, Text: canon}},
					}
				}
			}
			params = append(params, ch)
		} else {
			others = append(others, ch)
		}
	}
	slices.SortFunc(params, func(a, b *Node) int {
		return cmp.Compare(findAttrValue(a.Attrs, "ac:name"), findAttrValue(b.Attrs, "ac:name"))
	})
	return append(params, others...)
}

func isEmptyParagraphChildren(children []*Node) bool {
	if len(children) == 0 {
		return true
	}
	if len(children) == 1 {
		ch := children[0]
		if ch.Kind == TextNode && strings.TrimSpace(ch.Text) == "" {
			return true
		}
		if ch.Kind == ElementNode && ch.Name == "br" && len(ch.Attrs) == 0 {
			return true
		}
	}
	return false
}

func collapseWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inWS := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u00a0' {
			if !inWS {
				b.WriteByte(' ')
				inWS = true
			}
			continue
		}
		inWS = false
		b.WriteRune(r)
	}
	return b.String()
}

func mergeAdjacentText(children []*Node, preserveWS bool) []*Node {
	if len(children) == 0 {
		return nil
	}
	out := make([]*Node, 0, len(children))
	for i := 0; i < len(children); {
		ch := children[i]
		if ch.Kind != TextNode {
			out = append(out, ch)
			i++
			continue
		}
		j := i + 1
		for j < len(children) && children[j].Kind == TextNode {
			j++
		}
		if j == i+1 {
			out = append(out, ch)
		} else {
			var b strings.Builder
			for k := i; k < j; k++ {
				b.WriteString(children[k].Text)
			}
			combined := b.String()
			if !preserveWS {
				combined = collapseWhitespace(combined)
			}
			ch.Text = combined
			out = append(out, ch)
		}
		i = j
	}
	return out
}

func dropWhitespaceOnlyText(children []*Node) []*Node {
	out := make([]*Node, 0, len(children))
	for _, ch := range children {
		if ch.Kind == TextNode && strings.TrimSpace(ch.Text) == "" {
			continue
		}
		out = append(out, ch)
	}
	return out
}

func trimEdgeText(children []*Node) []*Node {
	for len(children) > 0 && children[0].Kind == TextNode {
		children[0].Text = strings.TrimLeft(children[0].Text, " ")
		if children[0].Text == "" {
			children = children[1:]
		} else {
			break
		}
	}
	for len(children) > 0 && children[len(children)-1].Kind == TextNode {
		last := children[len(children)-1]
		last.Text = strings.TrimRight(last.Text, " ")
		if last.Text == "" {
			children = children[:len(children)-1]
		} else {
			break
		}
	}
	return children
}

func findAttrValue(attrs []Attr, name string) string {
	for _, a := range attrs {
		if strings.EqualFold(a.Name, name) {
			return a.Value
		}
	}
	return ""
}

func nodesEqual(a, b *Node) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Kind != b.Kind || a.Name != b.Name || a.Text != b.Text {
		return false
	}
	if len(a.Attrs) != len(b.Attrs) || len(a.Children) != len(b.Children) {
		return false
	}
	for i := range a.Attrs {
		if a.Attrs[i] != b.Attrs[i] {
			return false
		}
	}
	for i := range a.Children {
		if !nodesEqual(a.Children[i], b.Children[i]) {
			return false
		}
	}
	return true
}

// CanonicalEqual compares two Confluence storage XHTML fragments after §12.4 canonicalization.
func CanonicalEqual(storageA, storageB string, resolveUser UserResolver, defaultSpace string) (bool, error) {
	rootA, err := ParseStorage(storageA)
	if err != nil {
		return false, err
	}
	rootB, err := ParseStorage(storageB)
	if err != nil {
		return false, err
	}
	return nodesEqual(canonicalizeWithSpace(rootA, resolveUser, defaultSpace), canonicalizeWithSpace(rootB, resolveUser, defaultSpace)), nil
}

// CheckMarkdownEditable verifies whether storage survives XHTML -> Markdown -> XHTML
// without losing visible structure or formatting (§12.4).
func CheckMarkdownEditable(storage string, toMDOpts StorageToMarkdownOptions, toStorageOpts MarkdownToStorageOptions) (Editability, error) {
	if strings.TrimSpace(storage) == "" {
		return Editability{Editable: true}, nil
	}
	origRoot, err := ParseStorage(storage)
	if err != nil {
		return Editability{}, err
	}
	md, err := StorageToMarkdown(storage, toMDOpts)
	if err != nil {
		return Editability{}, err
	}
	rtStorage, err := MarkdownToStorage(md, toStorageOpts)
	if err != nil {
		var ce *output.CLIError
		if errors.As(err, &ce) && ce.Code == "unsafe_url" {
			return Editability{Editable: false, Reasons: []string{"unsafe link scheme"}}, nil
		}
		return Editability{}, err
	}
	rtRoot, err := ParseStorage(rtStorage)
	if err != nil {
		return Editability{}, err
	}

	canonOrig := canonicalizeWithSpace(origRoot, toMDOpts.ResolveUser, toMDOpts.SpaceKey)
	canonRT := canonicalizeWithSpace(rtRoot, toMDOpts.ResolveUser, toMDOpts.SpaceKey)
	if nodesEqual(canonOrig, canonRT) {
		return Editability{Editable: true}, nil
	}

	reasons := collectLossyReasons(origRoot)
	if len(reasons) == 0 {
		reasons = []string{"formatting differs after Markdown round-trip"}
	}
	return Editability{
		Editable:  false,
		Reasons:   reasons,
		FirstDiff: findFirstDiff(canonOrig, canonRT),
	}, nil
}

func collectLossyReasons(root *Node) []string {
	var reasons []string
	seen := map[string]bool{}
	add := func(r string) {
		if r == "" || seen[r] || len(reasons) >= maxEditabilityReasons {
			return
		}
		seen[r] = true
		reasons = append(reasons, r)
	}

	var walk func(n *Node, inTable bool, parentTag string)
	walk = func(n *Node, inTable bool, parentTag string) {
		if len(reasons) >= maxEditabilityReasons {
			return
		}
		if n.Kind != ElementNode {
			return
		}
		tag := strings.ToLower(strings.TrimSpace(n.Name))
		switch tag {
		case "colgroup", "col":
			add("table column widths (colgroup)")
		case "table":
			if inTable {
				add("nested table")
			}
			inTable = true
		case "td", "th":
			if cs := parseSpan(n.Attr("colspan")); cs > 1 {
				add("merged table cells")
			}
			if rs := parseSpan(n.Attr("rowspan")); rs > 1 {
				add("merged table cells")
			}
		case "ac:structured-macro":
			name := strings.ToLower(strings.TrimSpace(n.Attr("ac:name")))
			switch {
			case name == "code":
				for _, ch := range n.Children {
					if ch.Kind == ElementNode && strings.EqualFold(ch.Name, "ac:parameter") {
						pn := strings.ToLower(strings.TrimSpace(ch.Attr("ac:name")))
						switch pn {
						case "language":
							if raw := strings.TrimSpace(ch.TextContent()); raw != "" {
								if _, ok := NormalizeCodeLanguage(raw); !ok {
									add("code macro with unsupported language")
								}
							}
						case "title":
							add("code macro with title")
						case "collapse":
							add("code macro with collapse parameter")
						default:
							add("code macro parameters")
						}
					}
				}
			case calloutMacros[name]:
				for _, ch := range n.Children {
					if ch.Kind == ElementNode && strings.EqualFold(ch.Name, "ac:parameter") {
						pn := strings.ToLower(strings.TrimSpace(ch.Attr("ac:name")))
						if pn != "title" {
							add(name + " macro parameters")
						}
					}
				}
			case name != "":
				add(name + " macro")
			default:
				add("unknown macro")
			}
		case "ac:image":
			for _, a := range n.Attrs {
				an := strings.ToLower(strings.TrimSpace(a.Name))
				if invisibleEditorAttrs[an] || an == "ac:alt" {
					continue
				}
				add("image attributes")
				break
			}
		case "ri:attachment":
			for _, ch := range n.Children {
				if ch != nil && ch.Kind == ElementNode {
					ct := strings.ToLower(strings.TrimSpace(ch.Name))
					if ct == "ri:page" || ct == "ri:blog-post" {
						add("cross-page attachment reference")
						break
					}
				}
			}
		case "ac:link":
			if strings.TrimSpace(n.Attr("ac:anchor")) != "" {
				add("page section anchor")
			}
		case "time":
			add("date (time)")
		case "ac:emoticon":
			add("emoticon")
		case "ac:layout", "ac:layout-section":
			add("page layout")
		case "ac:inline-comment-marker":
			add("inline comments")
		case "ac:placeholder":
			add("template placeholder")
		case "u", "sub", "sup":
			add("underline/subscript/superscript")
		case "pre":
			add("preformatted block (pre)")
		case "font":
			add("text color/styling")
		case "span":
			var filtered []Attr
			for _, a := range n.Attrs {
				an := strings.ToLower(strings.TrimSpace(a.Name))
				if !invisibleEditorAttrs[an] {
					filtered = append(filtered, Attr{Name: an, Value: a.Value})
				}
			}
			if !isPureLineThroughSpan(filtered) && (parentTag != "ac:task-body" || !isPlaceholderTaskSpan(filtered)) {
				if len(filtered) > 0 {
					add("text color/styling")
				}
			}
		}

		for _, ch := range n.Children {
			walk(ch, inTable, tag)
		}
	}
	walk(root, false, "")
	return reasons
}

// FormatCanonical formats Confluence storage XHTML deterministically (one element per line,
// sorted attributes) so unified diffs on --format storage edits remain human-readable (§11.6).
func FormatCanonical(storage string) (string, error) {
	return formatCanonical(storage, false)
}

// FormatCanonicalQuoted is like FormatCanonical, except outside preserved-whitespace contexts
// (pre, ac:plain-text-body) text nodes are kept untrimmed and rendered via strconv.Quote so
// whitespace-only differences remain visible in storage diffs.
func FormatCanonicalQuoted(storage string) (string, error) {
	return formatCanonical(storage, true)
}

func formatCanonical(storage string, quoteText bool) (string, error) {
	if strings.TrimSpace(storage) == "" {
		return "", nil
	}
	root, err := ParseStorage(storage)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, ch := range root.Children {
		writeFormattedNode(&b, ch, 0, false, quoteText)
	}
	return b.String(), nil
}

func writeFormattedNode(b *strings.Builder, n *Node, depth int, preserveWS, quoteText bool) {
	indent := strings.Repeat("  ", depth)
	if n.Kind == TextNode {
		if preserveWS {
			if n.IsCDATA {
				b.WriteString(indent)
				b.WriteString("<![CDATA[")
				b.WriteString(escapeCDATA(n.Text))
				b.WriteString("]]>\n")
			} else {
				b.WriteString(indent)
				b.WriteString(xmlEscapeText(n.Text))
				b.WriteByte('\n')
			}
			return
		}
		if quoteText {
			b.WriteString(indent)
			b.WriteString(strconv.Quote(n.Text))
			b.WriteByte('\n')
			return
		}
		trimmed := strings.TrimSpace(n.Text)
		if trimmed == "" {
			return
		}
		b.WriteString(indent)
		b.WriteString(xmlEscapeText(trimmed))
		b.WriteByte('\n')
		return
	}

	attrs := append([]Attr(nil), n.Attrs...)
	slices.SortFunc(attrs, func(a, b Attr) int {
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.Value, b.Value)
	})

	b.WriteString(indent)
	b.WriteByte('<')
	b.WriteString(n.Name)
	for _, a := range attrs {
		b.WriteByte(' ')
		b.WriteString(a.Name)
		b.WriteString(`="`)
		b.WriteString(xmlEscapeAttr(a.Value))
		b.WriteByte('"')
	}

	if len(n.Children) == 0 {
		b.WriteString("/>\n")
		return
	}

	isPlainBody := strings.EqualFold(n.Name, "ac:plain-text-body")
	if isPlainBody {
		b.WriteString("><![CDATA[")
		b.WriteString(escapeCDATA(n.TextContent()))
		b.WriteString("]]></")
		b.WriteString(n.Name)
		b.WriteString(">\n")
		return
	}

	childPreserve := preserveWS || strings.EqualFold(n.Name, "pre")

	// Single short text child stays on the same line for concise, readable storage diffs.
	if len(n.Children) == 1 && n.Children[0].Kind == TextNode && !strings.Contains(n.Children[0].Text, "\n") {
		if n.Children[0].IsCDATA {
			b.WriteString("><![CDATA[")
			b.WriteString(escapeCDATA(n.Children[0].Text))
			b.WriteString("]]></")
			b.WriteString(n.Name)
			b.WriteString(">\n")
			return
		}
		raw := n.Children[0].Text
		if childPreserve {
			if raw == "" {
				b.WriteString("/>\n")
				return
			}
			b.WriteByte('>')
			b.WriteString(xmlEscapeText(raw))
			b.WriteString("</")
			b.WriteString(n.Name)
			b.WriteString(">\n")
			return
		}
		if quoteText {
			if raw == "" {
				b.WriteString("/>\n")
				return
			}
			b.WriteByte('>')
			b.WriteString(strconv.Quote(raw))
			b.WriteString("</")
			b.WriteString(n.Name)
			b.WriteString(">\n")
			return
		}
		txt := strings.TrimSpace(raw)
		if txt == "" {
			b.WriteString("/>\n")
			return
		}
		b.WriteByte('>')
		b.WriteString(xmlEscapeText(txt))
		b.WriteString("</")
		b.WriteString(n.Name)
		b.WriteString(">\n")
		return
	}

	b.WriteString(">\n")
	for _, ch := range n.Children {
		writeFormattedNode(b, ch, depth+1, childPreserve, quoteText)
	}
	b.WriteString(indent)
	b.WriteString("</")
	b.WriteString(n.Name)
	b.WriteString(">\n")
}
