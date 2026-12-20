// Markdown -> Confluence DC XHTML storage format converter (§12.3).
// Task list (ac:task-list / sequential ac:task-id) conventions informed by mcp-atlassian
// (https://github.com/sooperset/mcp-atlassian, src/mcp_atlassian/preprocessing/confluence.py:1084-1188, MIT License).
package convert

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	mdhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/zinin/atlctl/internal/output"
)

// MarkdownToStorageOptions configures Markdown -> Confluence storage conversion (§12.3).
type MarkdownToStorageOptions struct {
	BaseURL string
	PageID  string
}

var (
	mdParser        = goldmark.New(goldmark.WithExtensions(extension.GFM))
	reCalloutHeader = regexp.MustCompile(`(?i)^\[!(info|note|warning|tip|panel|expand)\](?:\s+(.*))?$`)
)

func markdownTooDeepError() error {
	return output.NewError(
		output.ExitUsage,
		"markdown_too_deep",
		fmt.Sprintf("Markdown nesting exceeds %d levels", MaxDepth),
		"flatten deeply nested quotes or lists",
	)
}

func exceedsMarkdownNestingLimit(norm string) bool {
	for start := 0; start < len(norm); {
		end := strings.IndexByte(norm[start:], '\n')
		var line string
		if end < 0 {
			line = norm[start:]
			start = len(norm)
		} else {
			line = norm[start : start+end]
			start += end + 1
		}

		i := 0
		n := len(line)
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		depth := 0
		for i < n {
			switch {
			case line[i] == '>':
				i++
				depth++
			case (line[i] == '-' || line[i] == '+' || line[i] == '*') && i+1 < n && (line[i+1] == ' ' || line[i+1] == '\t'):
				i += 2
				depth++
			case line[i] >= '0' && line[i] <= '9':
				j := i
				for j < n && j-i < 9 && line[j] >= '0' && line[j] <= '9' {
					j++
				}
				if j+1 < n && (line[j] == '.' || line[j] == ')') && (line[j+1] == ' ' || line[j+1] == '\t') {
					i = j + 2
					depth++
				} else {
					i = n
					continue
				}
			default:
				i = n
				continue
			}
			if depth > MaxDepth {
				return true
			}
			for i < n && (line[i] == ' ' || line[i] == '\t') {
				i++
			}
		}
	}
	return false
}

// MarkdownToStorage parses GFM Markdown and renders strict Confluence DC storage XHTML (§12.3).
// Raw HTML is escaped as literal text, with <br> inside GFM table cells as the sole exception.
func MarkdownToStorage(md string, opts MarkdownToStorageOptions) (string, error) {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return "", nil
	}
	if exceedsMarkdownNestingLimit(norm) {
		return "", markdownTooDeepError()
	}
	src := []byte(norm)
	doc := mdParser.Parser().Parse(text.NewReader(src))

	r := &storageRenderer{
		src:     src,
		baseURL: strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"),
		pageID:  strings.TrimSpace(opts.PageID),
	}
	r.renderChildren(doc)
	if r.unsafeURL != "" {
		return "", output.NewError(
			output.ExitUsage,
			"unsafe_url",
			fmt.Sprintf("Markdown contains a link or image with an unsafe URL scheme: %q", truncateBytesUTF8(r.unsafeURL, 80)),
			"remove or replace the link",
		)
	}
	out := r.b.String()
	if _, err := ParseStorage(out); err != nil {
		var ce *output.CLIError
		if errors.As(err, &ce) && ce.Code == "storage_too_deep" {
			return "", markdownTooDeepError()
		}
	}
	return out, nil
}

type storageRenderer struct {
	src         []byte
	baseURL     string
	pageID      string
	b           strings.Builder
	taskCounter int
	inTableCell bool
	unsafeURL   string
}

func (r *storageRenderer) checkUnsafeURL(dest string) {
	if r.unsafeURL == "" && isUnsafeURL(dest) {
		r.unsafeURL = dest
	}
}

func isUnsafeURL(dest string) bool {
	var b strings.Builder
	b.Grow(len(dest))
	for _, r := range dest {
		if r <= 0x1F || r == 0x7F || unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	norm := b.String()
	if strings.HasPrefix(norm, "javascript:") || strings.HasPrefix(norm, "vbscript:") {
		return true
	}
	if strings.HasPrefix(norm, "data:") {
		if strings.HasPrefix(norm, "data:image/png") ||
			strings.HasPrefix(norm, "data:image/gif") ||
			strings.HasPrefix(norm, "data:image/jpeg") ||
			strings.HasPrefix(norm, "data:image/webp") {
			return false
		}
		return true
	}
	return false
}

func truncateBytesUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func (r *storageRenderer) renderChildren(n ast.Node) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		r.renderNode(c)
	}
}

func (r *storageRenderer) renderNode(n ast.Node) {
	switch node := n.(type) {
	case *ast.Document:
		r.renderChildren(node)

	case *ast.Heading:
		level := node.Level
		if level < 1 {
			level = 1
		}
		if level > 6 {
			level = 6
		}
		fmt.Fprintf(&r.b, "<h%d>", level)
		r.renderChildren(node)
		fmt.Fprintf(&r.b, "</h%d>", level)

	case *ast.Paragraph:
		r.b.WriteString("<p>")
		r.renderChildren(node)
		r.b.WriteString("</p>")

	case *ast.TextBlock:
		r.renderChildren(node)

	case *ast.ThematicBreak:
		r.b.WriteString("<hr/>")

	case *ast.Blockquote:
		r.renderBlockquote(node)

	case *ast.FencedCodeBlock:
		info := string(node.Language(r.src))
		r.renderCodeMacro(info, collectBlockLines(node, r.src))

	case *ast.CodeBlock:
		r.renderCodeMacro("", collectBlockLines(node, r.src))

	case *ast.HTMLBlock:
		raw := collectBlockLines(node, r.src)
		if node.HasClosure() {
			raw += string(node.ClosureLine.Value(r.src))
		}
		if strings.TrimSpace(raw) != "" {
			r.b.WriteString("<p>")
			r.b.WriteString(xmlEscapeText(raw))
			r.b.WriteString("</p>")
		}

	case *ast.List:
		r.renderList(node)

	case *extast.Table:
		r.renderTable(node)

	case *ast.Emphasis:
		tag := "em"
		if node.Level >= 2 {
			tag = "strong"
		}
		r.b.WriteString("<" + tag + ">")
		r.renderChildren(node)
		r.b.WriteString("</" + tag + ">")

	case *extast.Strikethrough:
		r.b.WriteString("<del>")
		r.renderChildren(node)
		r.b.WriteString("</del>")

	case *ast.CodeSpan:
		r.b.WriteString("<code>")
		r.b.WriteString(xmlEscapeText(collectInlineText(node, r.src)))
		r.b.WriteString("</code>")

	case *ast.Link:
		r.renderLink(node)

	case *ast.AutoLink:
		dest := string(node.URL(r.src))
		label := string(node.Label(r.src))
		if node.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(dest), "mailto:") {
			dest = "mailto:" + dest
		}
		r.checkUnsafeURL(dest)
		r.b.WriteString(`<a href="`)
		r.b.WriteString(xmlEscapeAttr(dest))
		r.b.WriteString(`">`)
		r.b.WriteString(xmlEscapeText(label))
		r.b.WriteString(`</a>`)

	case *ast.Image:
		r.renderImage(node)

	case *ast.RawHTML:
		var rawBuf strings.Builder
		for i := 0; i < node.Segments.Len(); i++ {
			seg := node.Segments.At(i)
			rawBuf.Write(seg.Value(r.src))
		}
		raw := rawBuf.String()
		if r.inTableCell && isRawBRTag(raw) {
			r.b.WriteString("<br/>")
		} else {
			r.b.WriteString(xmlEscapeText(raw))
		}

	case *ast.Text:
		raw := node.Segment.Value(r.src)
		var val string
		if node.IsRaw() {
			val = string(raw)
		} else {
			val = decodeMarkdownInline(raw)
		}
		r.b.WriteString(xmlEscapeText(val))
		if node.HardLineBreak() {
			r.b.WriteString("<br/>")
		} else if node.SoftLineBreak() {
			r.b.WriteByte('\n')
		}

	case *ast.String:
		val := string(node.Value)
		if !node.IsRaw() && !node.IsCode() {
			val = decodeMarkdownInline(node.Value)
		}
		r.b.WriteString(xmlEscapeText(val))

	case *extast.TaskCheckBox:
		// Handled at list-item level inside renderTaskList.

	default:
		r.renderChildren(n)
	}
}

func (r *storageRenderer) renderCodeMacro(info, code string) {
	code = strings.TrimSuffix(code, "\n")
	r.b.WriteString(`<ac:structured-macro ac:name="code">`)
	if lang, ok := NormalizeCodeLanguage(info); ok {
		r.b.WriteString(`<ac:parameter ac:name="language">`)
		r.b.WriteString(xmlEscapeText(lang))
		r.b.WriteString(`</ac:parameter>`)
	}
	r.b.WriteString(`<ac:plain-text-body><![CDATA[`)
	r.b.WriteString(escapeCDATA(code))
	r.b.WriteString(`]]></ac:plain-text-body></ac:structured-macro>`)
}

func (r *storageRenderer) renderBlockquote(bq *ast.Blockquote) {
	if macroName, title, firstRest, restBlocks, ok := r.parseCallout(bq); ok {
		fmt.Fprintf(&r.b, `<ac:structured-macro ac:name="%s">`, macroName)
		if title != "" {
			r.b.WriteString(`<ac:parameter ac:name="title">`)
			r.b.WriteString(xmlEscapeText(title))
			r.b.WriteString(`</ac:parameter>`)
		}
		r.b.WriteString(`<ac:rich-text-body>`)
		if len(firstRest) > 0 {
			r.b.WriteString(`<p>`)
			for _, inl := range firstRest {
				r.renderNode(inl)
			}
			r.b.WriteString(`</p>`)
		}
		for _, blk := range restBlocks {
			r.renderNode(blk)
		}
		r.b.WriteString(`</ac:rich-text-body></ac:structured-macro>`)
		return
	}

	r.b.WriteString("<blockquote>")
	r.renderChildren(bq)
	r.b.WriteString("</blockquote>")
}

func (r *storageRenderer) parseCallout(bq *ast.Blockquote) (macroName, title string, firstRest []ast.Node, restBlocks []ast.Node, ok bool) {
	first, isPara := bq.FirstChild().(*ast.Paragraph)
	if !isPara || first.FirstChild() == nil {
		return "", "", nil, nil, false
	}

	// Collect inline nodes belonging to the first line of the paragraph, and track
	// leading consecutive plain-text nodes before the first non-Text inline child.
	var leadingPlainBuf strings.Builder
	var lineBuf strings.Builder
	var afterBreak ast.Node
	inLeadingPlain := true
	for c := first.FirstChild(); c != nil; c = c.NextSibling() {
		if tn, isText := c.(*ast.Text); isText {
			seg := tn.Segment.Value(r.src)
			if inLeadingPlain {
				leadingPlainBuf.Write(seg)
			}
			lineBuf.Write(seg)
			if tn.SoftLineBreak() || tn.HardLineBreak() {
				afterBreak = c.NextSibling()
				break
			}
		} else {
			inLeadingPlain = false
			lineBuf.WriteString(collectRawInlineText(c, r.src))
		}
	}

	if !reCalloutHeader.MatchString(strings.TrimSpace(leadingPlainBuf.String())) {
		return "", "", nil, nil, false
	}

	headerLine := strings.TrimSpace(lineBuf.String())
	m := reCalloutHeader.FindStringSubmatch(headerLine)
	if m == nil {
		return "", "", nil, nil, false
	}

	macroName = strings.ToLower(m[1])
	title = strings.TrimSpace(decodeMarkdownInline([]byte(m[2])))
	for c := afterBreak; c != nil; c = c.NextSibling() {
		firstRest = append(firstRest, c)
	}
	for blk := first.NextSibling(); blk != nil; blk = blk.NextSibling() {
		restBlocks = append(restBlocks, blk)
	}
	return macroName, title, firstRest, restBlocks, true
}

func (r *storageRenderer) renderList(list *ast.List) {
	// Partition consecutive list items into task-list runs vs regular ul/ol runs.
	var items []*ast.ListItem
	for c := list.FirstChild(); c != nil; c = c.NextSibling() {
		if li, ok := c.(*ast.ListItem); ok {
			items = append(items, li)
		}
	}

	i := 0
	for i < len(items) {
		if _, isTask := extractTaskCheckBox(items[i]); isTask {
			r.b.WriteString("<ac:task-list>")
			for i < len(items) {
				checked, ok := extractTaskCheckBox(items[i])
				if !ok {
					break
				}
				r.renderTaskItem(items[i], checked)
				i++
			}
			r.b.WriteString("</ac:task-list>")
			continue
		}

		tag := "ul"
		if list.IsOrdered() {
			tag = "ol"
		}
		if list.IsOrdered() && list.Start != 1 {
			fmt.Fprintf(&r.b, `<ol start="%d">`, list.Start)
		} else {
			r.b.WriteString("<" + tag + ">")
		}
		for i < len(items) {
			if _, isTask := extractTaskCheckBox(items[i]); isTask {
				break
			}
			r.b.WriteString("<li>")
			r.renderChildren(items[i])
			r.b.WriteString("</li>")
			i++
		}
		r.b.WriteString("</" + tag + ">")
	}
}

func extractTaskCheckBox(li *ast.ListItem) (checked bool, ok bool) {
	first := li.FirstChild()
	if first == nil {
		return false, false
	}
	switch first.(type) {
	case *ast.TextBlock, *ast.Paragraph:
		if cb, isCB := first.FirstChild().(*extast.TaskCheckBox); isCB {
			return cb.IsChecked, true
		}
	}
	return false, false
}

func (r *storageRenderer) renderTaskItem(li *ast.ListItem, checked bool) {
	r.taskCounter++
	status := "incomplete"
	if checked {
		status = "complete"
	}
	fmt.Fprintf(&r.b, "<ac:task><ac:task-id>%d</ac:task-id><ac:task-status>%s</ac:task-status><ac:task-body>", r.taskCounter, status)

	first := li.FirstChild()
	if first != nil {
		wrapFirstPara := false
		if _, isPara := first.(*ast.Paragraph); isPara {
			for sib := first.NextSibling(); sib != nil; sib = sib.NextSibling() {
				if _, ok := sib.(*ast.Paragraph); ok {
					wrapFirstPara = true
					break
				}
			}
		}
		if wrapFirstPara {
			r.b.WriteString("<p>")
		}
		// Render inline nodes after the TaskCheckBox without an extra <p> wrapper
		// unless this task item contains multiple paragraphs.
		trimLead := true
		for c := first.FirstChild(); c != nil; c = c.NextSibling() {
			if _, isCB := c.(*extast.TaskCheckBox); isCB {
				continue
			}
			if trimLead {
				trimLead = false
				if tn, ok := c.(*ast.Text); ok {
					raw := bytes.TrimLeft(tn.Segment.Value(r.src), " \t")
					var val string
					if tn.IsRaw() {
						val = string(raw)
					} else {
						val = decodeMarkdownInline(raw)
					}
					r.b.WriteString(xmlEscapeText(val))
					if tn.HardLineBreak() {
						r.b.WriteString("<br/>")
					} else if tn.SoftLineBreak() {
						r.b.WriteByte('\n')
					}
					continue
				}
			}
			r.renderNode(c)
		}
		if wrapFirstPara {
			r.b.WriteString("</p>")
		}
		for blk := first.NextSibling(); blk != nil; blk = blk.NextSibling() {
			r.renderNode(blk)
		}
	}
	r.b.WriteString("</ac:task-body></ac:task>")
}

func (r *storageRenderer) renderTable(tbl *extast.Table) {
	r.b.WriteString("<table><tbody>")
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		switch rowNode := row.(type) {
		case *extast.TableHeader:
			r.b.WriteString("<tr>")
			for cell := rowNode.FirstChild(); cell != nil; cell = cell.NextSibling() {
				r.b.WriteString("<th>")
				prev := r.inTableCell
				r.inTableCell = true
				r.renderChildren(cell)
				r.inTableCell = prev
				r.b.WriteString("</th>")
			}
			r.b.WriteString("</tr>")
		case *extast.TableRow:
			r.b.WriteString("<tr>")
			for cell := rowNode.FirstChild(); cell != nil; cell = cell.NextSibling() {
				r.b.WriteString("<td>")
				prev := r.inTableCell
				r.inTableCell = true
				r.renderChildren(cell)
				r.inTableCell = prev
				r.b.WriteString("</td>")
			}
			r.b.WriteString("</tr>")
		}
	}
	r.b.WriteString("</tbody></table>")
}

func (r *storageRenderer) renderLink(link *ast.Link) {
	dest := decodeMarkdownDestination(link.Destination)
	r.checkUnsafeURL(dest)

	// 1. User mention: [@Name](user:username) or [@user](user:key:<userkey>) (§12.3).
	if strings.HasPrefix(dest, "user:") {
		rest := strings.TrimPrefix(dest, "user:")
		if strings.HasPrefix(rest, "key:") {
			uk := strings.TrimPrefix(rest, "key:")
			if uk != "" {
				r.b.WriteString(`<ac:link><ri:user ri:userkey="`)
				r.b.WriteString(xmlEscapeAttr(uk))
				r.b.WriteString(`"/></ac:link>`)
				return
			}
		} else if rest != "" {
			r.b.WriteString(`<ac:link><ri:user ri:username="`)
			r.b.WriteString(xmlEscapeAttr(rest))
			r.b.WriteString(`"/></ac:link>`)
			return
		}
	}

	// 2. Confluence page link: [text](<base>/display/SPACE/Title) (§12.3).
	if space, title, ok := r.parseDisplayPageURL(dest); ok {
		r.b.WriteString(`<ac:link><ri:page ri:content-title="`)
		r.b.WriteString(xmlEscapeAttr(title))
		r.b.WriteString(`" ri:space-key="`)
		r.b.WriteString(xmlEscapeAttr(space))
		r.b.WriteString(`"/>`)
		if hasRichInlineChildren(link) {
			r.b.WriteString(`<ac:link-body>`)
			r.renderChildren(link)
			r.b.WriteString(`</ac:link-body>`)
		} else if plain := strings.TrimSpace(collectInlineText(link, r.src)); plain != "" && plain != title {
			r.b.WriteString(`<ac:plain-text-link-body><![CDATA[`)
			r.b.WriteString(escapeCDATA(plain))
			r.b.WriteString(`]]></ac:plain-text-link-body>`)
		}
		r.b.WriteString(`</ac:link>`)
		return
	}

	// 3. Confluence attachment link: [text](attachment:<file>) or legacy [text](<base>/download/attachments/<pageId>/<file>).
	if filename, ok := parseAttachmentScheme(dest); ok {
		r.renderAttachmentLink(link, filename)
		return
	}
	if !strings.Contains(dest, "#") {
		if filename, ok := r.parsePageAttachmentURL(dest); ok {
			r.renderAttachmentLink(link, filename)
			return
		}
	}

	// 4. Standard hyperlink.
	r.b.WriteString(`<a href="`)
	r.b.WriteString(xmlEscapeAttr(dest))
	r.b.WriteByte('"')
	if len(link.Title) > 0 {
		r.b.WriteString(` title="`)
		r.b.WriteString(xmlEscapeAttr(decodeMarkdownInline(link.Title)))
		r.b.WriteByte('"')
	}
	r.b.WriteByte('>')
	r.renderChildren(link)
	r.b.WriteString(`</a>`)
}

func (r *storageRenderer) renderImage(img *ast.Image) {
	dest := decodeMarkdownDestination(img.Destination)
	r.checkUnsafeURL(dest)
	alt := strings.TrimSpace(collectInlineText(img, r.src))

	r.b.WriteString(`<ac:image`)
	if alt != "" {
		r.b.WriteString(` ac:alt="`)
		r.b.WriteString(xmlEscapeAttr(alt))
		r.b.WriteByte('"')
	}
	r.b.WriteByte('>')

	if filename, ok := parseAttachmentScheme(dest); ok {
		r.b.WriteString(`<ri:attachment ri:filename="`)
		r.b.WriteString(xmlEscapeAttr(filename))
		r.b.WriteString(`"/>`)
	} else if filename, ok := r.parsePageAttachmentURL(dest); ok {
		r.b.WriteString(`<ri:attachment ri:filename="`)
		r.b.WriteString(xmlEscapeAttr(filename))
		r.b.WriteString(`"/>`)
	} else if isBareFilename(dest) {
		r.b.WriteString(`<ri:attachment ri:filename="`)
		r.b.WriteString(xmlEscapeAttr(dest))
		r.b.WriteString(`"/>`)
	} else {
		r.b.WriteString(`<ri:url ri:value="`)
		r.b.WriteString(xmlEscapeAttr(dest))
		r.b.WriteString(`"/>`)
	}
	r.b.WriteString(`</ac:image>`)
}

func (r *storageRenderer) renderAttachmentLink(link *ast.Link, filename string) {
	r.b.WriteString(`<ac:link><ri:attachment ri:filename="`)
	r.b.WriteString(xmlEscapeAttr(filename))
	r.b.WriteString(`"/>`)
	if hasRichInlineChildren(link) {
		r.b.WriteString(`<ac:link-body>`)
		r.renderChildren(link)
		r.b.WriteString(`</ac:link-body>`)
	} else if plain := strings.TrimSpace(collectInlineText(link, r.src)); plain != "" &&
		plain != filename &&
		strings.TrimSpace(collapseWhitespace(plain)) != strings.TrimSpace(collapseWhitespace(filename)) {
		r.b.WriteString(`<ac:plain-text-link-body><![CDATA[`)
		r.b.WriteString(escapeCDATA(plain))
		r.b.WriteString(`]]></ac:plain-text-link-body>`)
	}
	r.b.WriteString(`</ac:link>`)
}

func parseAttachmentScheme(dest string) (string, bool) {
	const prefix = "attachment:"
	if len(dest) <= len(prefix) || !strings.EqualFold(dest[:len(prefix)], prefix) {
		return "", false
	}
	raw := dest[len(prefix):]
	if strings.Contains(raw, "#") {
		return "", false
	}
	name, err := url.PathUnescape(raw)
	if err != nil {
		name = raw
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name || trimmed == "." || trimmed == ".." || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7F || (r >= 0x80 && r <= 0x9F) {
			return "", false
		}
	}
	return name, true
}

func (r *storageRenderer) parseDisplayPageURL(dest string) (space, title string, ok bool) {
	if r.baseURL == "" {
		return "", "", false
	}
	prefix := r.baseURL + "/display/"
	if !strings.HasPrefix(dest, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(dest, prefix)
	if strings.ContainsAny(rest, "?#") {
		return "", "", false
	}
	rawSpace, rawTitle, hasSlash := strings.Cut(rest, "/")
	if !hasSlash || rawSpace == "" || rawTitle == "" || strings.Contains(rawTitle, "/") {
		return "", "", false
	}
	sp, err1 := url.PathUnescape(rawSpace)
	ti, err2 := url.QueryUnescape(rawTitle)
	if err1 != nil || err2 != nil || sp == "" || ti == "" {
		return "", "", false
	}
	return sp, ti, true
}

func (r *storageRenderer) parsePageAttachmentURL(dest string) (string, bool) {
	if r.baseURL == "" || r.pageID == "" {
		return "", false
	}
	prefix := r.baseURL + "/download/attachments/" + r.pageID + "/"
	if !strings.HasPrefix(dest, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(dest, prefix)
	if idx := strings.IndexAny(rest, "?#"); idx >= 0 {
		rest = rest[:idx]
	}
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	name, err := url.PathUnescape(rest)
	if err != nil || name == "" {
		return "", false
	}
	return name, true
}

func isBareFilename(dest string) bool {
	if dest == "" || strings.Contains(dest, "://") || strings.ContainsAny(dest, `/\`) {
		return false
	}
	lower := strings.ToLower(dest)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "user:") || strings.HasPrefix(lower, "attachment:") {
		return false
	}
	return true
}

func isRawBRTag(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s == "<br>" || s == "<br/>" || s == "<br />"
}

func hasRichInlineChildren(parent ast.Node) bool {
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		switch c.(type) {
		case *ast.Text, *ast.String:
			continue
		default:
			return true
		}
	}
	return false
}

func collectBlockLines(n ast.Node, src []byte) string {
	lines := n.Lines()
	var b strings.Builder
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(src))
	}
	return b.String()
}

func collectInlineText(n ast.Node, src []byte) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(cur ast.Node) {
		switch node := cur.(type) {
		case *ast.Text:
			raw := node.Segment.Value(src)
			if node.IsRaw() {
				b.Write(raw)
			} else {
				b.WriteString(decodeMarkdownInline(raw))
			}
			if node.SoftLineBreak() || node.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			if node.IsRaw() || node.IsCode() {
				b.Write(node.Value)
			} else {
				b.WriteString(decodeMarkdownInline(node.Value))
			}
		case *ast.RawHTML:
			for i := 0; i < node.Segments.Len(); i++ {
				seg := node.Segments.At(i)
				b.Write(seg.Value(src))
			}
		default:
			for c := cur.FirstChild(); c != nil; c = c.NextSibling() {
				walk(c)
			}
		}
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		walk(c)
	}
	return b.String()
}

func collectRawInlineText(n ast.Node, src []byte) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(cur ast.Node) {
		switch node := cur.(type) {
		case *ast.Text:
			b.Write(node.Segment.Value(src))
			if node.SoftLineBreak() || node.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(node.Value)
		case *ast.RawHTML:
			for i := 0; i < node.Segments.Len(); i++ {
				seg := node.Segments.At(i)
				b.Write(seg.Value(src))
			}
		default:
			for c := cur.FirstChild(); c != nil; c = c.NextSibling() {
				walk(c)
			}
		}
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		walk(c)
	}
	return b.String()
}

var goldmarkHTMLUnescaper = strings.NewReplacer(
	"&amp;", "&",
	"&lt;", "<",
	"&gt;", ">",
	"&quot;", `"`,
)

// decodeMarkdownInline decodes CommonMark backslash escapes and HTML5 named/numeric
// character references with the exact semantics of goldmark's html.DefaultWriter.Write,
// returning the plain unescaped string ready for XML/CDATA escaping.
func decodeMarkdownInline(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	buf.Grow(len(raw))
	bw := bufio.NewWriter(&buf)
	mdhtml.DefaultWriter.Write(bw, raw)
	_ = bw.Flush()
	return goldmarkHTMLUnescaper.Replace(buf.String())
}

// decodeMarkdownDestination unescapes link and image destinations the way goldmark
// does for hrefs (without percent-encoding).
func decodeMarkdownDestination(raw []byte) string {
	b := util.UnescapePunctuations(raw)
	b = util.ResolveNumericReferences(b)
	b = util.ResolveEntityNames(b)
	return strings.TrimSpace(string(b))
}

// sanitizeXMLText removes invalid XML 1.0 control runes and replaces invalid UTF-8 bytes
// so generated storage XHTML always parses cleanly with encoding/xml.
func sanitizeXMLText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		i += size
		if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r != 0xFFFE && r != 0xFFFF) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	xmlTextReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	xmlAttrReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
)

func xmlEscapeText(s string) string {
	return xmlTextReplacer.Replace(sanitizeXMLText(s))
}

func xmlEscapeAttr(s string) string {
	return xmlAttrReplacer.Replace(sanitizeXMLText(s))
}

func escapeCDATA(s string) string {
	return strings.ReplaceAll(sanitizeXMLText(s), "]]>", "]]]]><![CDATA[>")
}
