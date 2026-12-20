// Confluence XHTML storage -> Markdown conversion rules.
// Macro handling order and placeholder conventions informed by mcp-atlassian
// (https://github.com/sooperset/mcp-atlassian, src/mcp_atlassian/preprocessing/base.py, MIT License).
package convert

import (
	"bytes"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/marker"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"golang.org/x/net/html"
)

// UserResolver resolves a Confluence ri:user (by userkey or username) to (displayName, username, ok).
type UserResolver func(userKey, username string) (displayName, resolvedUsername string, ok bool)

// StorageToMarkdownOptions configures XHTML -> Markdown conversion (§12.2).
type StorageToMarkdownOptions struct {
	BaseURL     string
	JiraBaseURL string
	SpaceKey    string
	// PageID is retained for compatibility; StorageToMarkdown always emits attachment:<filename>.
	PageID      string
	ResolveUser UserResolver
}

var (
	dynamicMacros = map[string]bool{
		"toc":                  true,
		"children":             true,
		"pagetree":             true,
		"recently-updated":     true,
		"contentbylabel":       true,
		"livesearch":           true,
		"attachments":          true,
		"contributors":         true,
		"gallery":              true,
		"blog-posts":           true,
		"space-details":        true,
		"recently-used-labels": true,
		"popular-labels":       true,
		"pagetreesearch":       true,
		"profile-picture":      true,
		"viewdoc":              true,
		"viewpdf":              true,
		"viewxls":              true,
		"viewppt":              true,
		"view-file":            true,
	}
	calloutMacros = map[string]bool{
		"info":    true,
		"note":    true,
		"warning": true,
		"tip":     true,
		"panel":   true,
		"expand":  true,
	}
	diagramMacros = map[string]bool{
		"drawio":     true,
		"gliffy":     true,
		"plantuml":   true,
		"mermaid":    true,
		"lucidchart": true,
	}
)

// StorageToMarkdown parses Confluence DC storage XHTML and renders clean Markdown (§12.2).
func StorageToMarkdown(storage string, opts StorageToMarkdownOptions) (string, error) {
	if strings.TrimSpace(storage) == "" {
		return "", nil
	}
	root, err := ParseStorage(storage)
	if err != nil {
		return "", err
	}
	doc := ToHTMLNode(root)
	return renderHTMLDoc(doc, opts)
}

func renderHTMLDoc(doc *html.Node, opts StorageToMarkdownOptions) (string, error) {
	conv := converter.NewConverter(
		converter.WithPlugins(
			base.NewBasePlugin(),
			commonmark.NewCommonmarkPlugin(
				commonmark.WithHorizontalRule("---"),
				commonmark.WithListEndComment(false),
			),
			strikethrough.NewStrikethroughPlugin(),
			&confluencePlugin{opts: opts},
		),
	)
	out, err := conv.ConvertNode(doc)
	if err != nil {
		return "", err
	}
	s := strings.ReplaceAll(string(out), "\r\n", "\n")
	s = normalizeOutsideFences(s)
	return strings.TrimSpace(s), nil
}

func stripContainerPrefix(line string) (quoteDepth int, rest string) {
	i := 0
	n := len(line)
	for i < n {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		if line[i] == '>' {
			quoteDepth++
			i++
			if i < n && (line[i] == ' ' || line[i] == '\t') {
				i++
			}
			continue
		}
		if (line[i] == '-' || line[i] == '*' || line[i] == '+') &&
			i+1 < n && (line[i+1] == ' ' || line[i+1] == '\t') {
			i += 2
			continue
		}
		if line[i] >= '0' && line[i] <= '9' {
			j := i
			for j < n && j-i < 9 && line[j] >= '0' && line[j] <= '9' {
				j++
			}
			if j+1 < n && (line[j] == '.' || line[j] == ')') && (line[j+1] == ' ' || line[j+1] == '\t') {
				i = j + 2
				continue
			}
		}
		break
	}
	return quoteDepth, line[i:]
}

func stripFenceContinuation(line string, maxQuotes int) (quoteDepth int, rest string) {
	i := 0
	n := len(line)
	for quoteDepth < maxQuotes && i < n {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n || line[i] != '>' {
			break
		}
		quoteDepth++
		i++
		if i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return quoteDepth, line[i:]
}

func parseFenceOpen(line string) (char byte, length int, ok bool) {
	i := 0
	for i < 3 && i < len(line) && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	ch := line[i]
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	n := j - i
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(line[j:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(line string, char byte, minLen int) bool {
	i := 0
	for i < 3 && i < len(line) && line[i] == ' ' {
		i++
	}
	j := i
	for j < len(line) && line[j] == char {
		j++
	}
	if j-i < minLen {
		return false
	}
	return strings.Trim(line[j:], " \t") == ""
}

func normalizeOutsideFences(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0
	fenceQuoteDepth := 0
	blankRun := 0

	for _, ln := range lines {
		if inFence {
			depth, rest := stripFenceContinuation(ln, fenceQuoteDepth)
			if fenceQuoteDepth > 0 && depth < fenceQuoteDepth {
				inFence = false
			} else {
				out = append(out, ln)
				blankRun = 0
				if isFenceClose(rest, fenceChar, fenceLen) {
					inFence = false
				}
				continue
			}
		}

		ln = strings.ReplaceAll(ln, "\u00a0", " ")
		if strings.Trim(ln, " \t") == "" {
			ln = ""
			blankRun++
			if blankRun > 1 {
				continue
			}
			out = append(out, ln)
			continue
		}
		blankRun = 0
		depth, rest := stripContainerPrefix(ln)
		if fc, fl, ok := parseFenceOpen(rest); ok {
			inFence = true
			fenceChar = fc
			fenceLen = fl
			fenceQuoteDepth = depth
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

type confluencePlugin struct {
	opts            StorageToMarkdownOptions
	plainTextBodies map[*html.Node]string
}

func (p *confluencePlugin) Name() string { return "confluence" }

func (p *confluencePlugin) Init(conv *converter.Converter) error {
	prio := converter.PriorityEarly - 10
	p.plainTextBodies = map[*html.Node]string{}

	// Resolve relative hrefs on <a> elements, snapshot raw <ac:plain-text-body> text
	// before base.preRenderCollapse strips newlines, and guard empty inline Confluence nodes.
	conv.Register.PreRenderer(func(_ converter.Context, doc *html.Node) {
		var walk func(*html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode {
				if n.Data == "ac:plain-text-body" {
					p.plainTextBodies[n] = htmlNodeRawText(n)
				}
				if n.Data == "a" && p.opts.BaseURL != "" {
					for i := range n.Attr {
						if n.Attr[i].Key == "href" {
							n.Attr[i].Val = resolveRelativeURL(p.opts.BaseURL, n.Attr[i].Val)
						}
					}
				}
				if n.Data == "ac:structured-macro" {
					name := strings.ToLower(strings.TrimSpace(htmlAttr(n, "ac:name")))
					if name == "status" || name == "jira" || name == "anchor" {
						n.Data = "atlctl-inline-macro"
					}
				}
				if isEmptyInlineConfluenceNode(n) {
					n.AppendChild(&html.Node{Type: html.TextNode, Data: "x"})
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(doc)
	}, converter.PriorityEarly)

	// Mark ri:* children inline so collapse never treats them as block boundaries.
	for _, riTag := range []string{"ri:page", "ri:user", "ri:attachment", "ri:url", "ri:space", "ac:parameter"} {
		conv.Register.TagType(riTag, converter.TagTypeInline, prio)
	}

	// Remove placeholders completely.
	conv.Register.TagType("ac:placeholder", converter.TagTypeRemove, prio)

	// Strip formatting-only tags without losing text (§12.2).
	for _, tag := range []string{"u", "sub", "sup", "font", "ac:inline-comment-marker"} {
		conv.Register.RendererFor(tag, converter.TagTypeInline, func(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
			ctx.RenderChildNodes(ctx, w, n)
			return converter.RenderSuccess
		}, prio)
	}

	// <span>: detect CSS line-through -> ~~...~~, strip all other styles/colors.
	conv.Register.RendererFor("span", converter.TagTypeInline, func(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		style := strings.ToLower(htmlAttr(n, "style"))
		if strings.Contains(style, "line-through") {
			inner := renderChildrenToString(ctx, n)
			if strings.TrimSpace(inner) != "" {
				_, _ = w.WriteString("~~" + strings.TrimSpace(inner) + "~~")
			}
			return converter.RenderSuccess
		}
		ctx.RenderChildNodes(ctx, w, n)
		return converter.RenderSuccess
	}, prio)

	// Layout containers: render cells sequentially separated by blank lines.
	conv.Register.RendererFor("ac:layout", converter.TagTypeBlock, p.renderBlockChildren, prio)
	conv.Register.RendererFor("ac:layout-section", converter.TagTypeBlock, p.renderBlockChildren, prio)
	conv.Register.RendererFor("ac:layout-cell", converter.TagTypeBlock, func(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		inner := strings.TrimSpace(renderChildrenToString(ctx, n))
		if inner != "" {
			_, _ = w.WriteString("\n\n" + inner + "\n\n")
		}
		return converter.RenderSuccess
	}, prio)

	// Task lists (§12.2).
	conv.Register.RendererFor("ac:task-list", converter.TagTypeBlock, p.renderTaskList, prio)

	// Blockquotes: preserve code-block newline markers and block-start escapes.
	conv.Register.RendererFor("blockquote", converter.TagTypeBlock, p.renderBlockquote, prio)

	// Confluence macros (§12.2).
	conv.Register.RendererFor("ac:structured-macro", converter.TagTypeBlock, p.renderMacro, prio)
	conv.Register.RendererFor("atlctl-inline-macro", converter.TagTypeInline, p.renderMacro, prio)

	// Confluence links, images, emoticons, dates (§12.2).
	conv.Register.RendererFor("ac:link", converter.TagTypeInline, p.renderAcLink, prio)
	conv.Register.RendererFor("ac:image", converter.TagTypeInline, p.renderAcImage, prio)
	conv.Register.RendererFor("ac:emoticon", converter.TagTypeInline, p.renderEmoticon, prio)
	conv.Register.RendererFor("time", converter.TagTypeInline, p.renderTime, prio)

	// Horizontal rule as "---" (§12.2).
	conv.Register.RendererFor("hr", converter.TagTypeBlock, func(_ converter.Context, w converter.Writer, _ *html.Node) converter.RenderStatus {
		_, _ = w.WriteString("\n\n---\n\n")
		return converter.RenderSuccess
	}, prio)

	// GFM tables with colspan/rowspan, <br>, bullet lists, escaped pipes, nested tables (§12.2).
	conv.Register.RendererFor("table", converter.TagTypeBlock, p.renderTable, prio)

	return nil
}

func (p *confluencePlugin) renderBlockChildren(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	ctx.RenderChildNodes(ctx, w, n)
	return converter.RenderSuccess
}

func (p *confluencePlugin) renderTaskList(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	var lines []string
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "ac:task" {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(childElementText(c, "ac:task-status")))
		box := "[ ]"
		if status == "complete" {
			box = "[x]"
		}
		bodyNode := findHTMLChild(c, "ac:task-body")
		head, subLines := p.renderTaskBody(ctx, bodyNode)
		if head != "" {
			lines = append(lines, fmt.Sprintf("- %s %s", box, head))
		} else {
			lines = append(lines, fmt.Sprintf("- %s", box))
		}
		lines = append(lines, subLines...)
	}
	if len(lines) > 0 {
		_, _ = w.WriteString("\n\n" + strings.Join(lines, "\n") + "\n\n")
	}
	return converter.RenderSuccess
}

func isTaskListChild(n *html.Node) bool {
	return n.Type == html.ElementNode && (n.Data == "ul" || n.Data == "ol" || n.Data == "ac:task-list")
}

func isTaskNonListBlockChild(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.Data {
	case "table", "blockquote", "pre", "hr", "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	case "ac:structured-macro":
		name := strings.ToLower(strings.TrimSpace(htmlAttr(n, "ac:name")))
		return name != "status" && name != "jira" && name != "anchor"
	}
	return false
}

func appendIndentedTaskLines(subLines []string, raw string) []string {
	codeMarker := string(marker.MarkerCodeBlockNewline)
	indentedMarker := codeMarker + "  "
	prevBlank := len(subLines) > 0 && subLines[len(subLines)-1] == ""
	for _, ln := range strings.Split(raw, "\n") {
		if !strings.Contains(ln, codeMarker) && strings.Trim(ln, " \t") == "" {
			if prevBlank {
				continue
			}
			prevBlank = true
			subLines = append(subLines, "")
			continue
		}
		prevBlank = false
		ln = strings.ReplaceAll(ln, codeMarker, indentedMarker)
		subLines = append(subLines, "  "+ln)
	}
	return subLines
}

func (p *confluencePlugin) renderTaskBody(ctx converter.Context, bodyNode *html.Node) (string, []string) {
	if bodyNode == nil {
		return "", nil
	}
	var headParts []string
	var headNodes []*html.Node
	var subLines []string

	renderTrimmed := func(nodes ...*html.Node) string {
		var buf bytes.Buffer
		ctx.RenderNodes(ctx, &buf, nodes...)
		s := string(ctx.UnEscapeContent(buf.Bytes()))
		s = strings.ReplaceAll(s, "\r\n", "\n")
		return strings.Trim(s, " \t\n")
	}

	flushHead := func() {
		if len(headNodes) == 0 {
			return
		}
		s := renderTrimmed(headNodes...)
		headNodes = headNodes[:0]
		if s == "" {
			return
		}
		if len(headParts) > 0 || len(subLines) > 0 {
			if len(subLines) == 0 || subLines[len(subLines)-1] != "" {
				subLines = append(subLines, "")
			}
			subLines = appendIndentedTaskLines(subLines, s)
			return
		}
		lines := strings.Split(s, "\n")
		codeMarker := string(marker.MarkerCodeBlockNewline)
		headParts = append(headParts, strings.ReplaceAll(lines[0], codeMarker, codeMarker+"  "))
		if len(lines) > 1 {
			subLines = appendIndentedTaskLines(subLines, strings.Join(lines[1:], "\n"))
		}
	}

	appendBlock := func(ch *html.Node, blankBefore bool) {
		s := renderTrimmed(ch)
		if s == "" {
			return
		}
		hasContent := len(headParts) > 0 || len(subLines) > 0
		if blankBefore && hasContent {
			if len(subLines) == 0 || subLines[len(subLines)-1] != "" {
				subLines = append(subLines, "")
			}
		}
		subLines = appendIndentedTaskLines(subLines, s)
	}

	for ch := bodyNode.FirstChild; ch != nil; ch = ch.NextSibling {
		if isTaskListChild(ch) {
			flushHead()
			blankBefore := false
			if ch.Data == "ol" {
				if start, err := strconv.Atoi(strings.TrimSpace(htmlAttr(ch, "start"))); err == nil && start != 1 {
					blankBefore = true
				}
			}
			appendBlock(ch, blankBefore)
			continue
		}
		if isTaskNonListBlockChild(ch) {
			flushHead()
			appendBlock(ch, true)
			continue
		}
		if ch.Type == html.ElementNode && ch.Data == "p" {
			flushHead()
			if len(headParts) > 0 || len(subLines) > 0 {
				appendBlock(ch, true)
			} else {
				headNodes = append(headNodes, ch)
			}
			continue
		}
		headNodes = append(headNodes, ch)
	}
	flushHead()
	return strings.Join(headParts, " "), subLines
}

func prefixQuoteLines(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.Trim(body, " \t\n")
	if body == "" {
		return ""
	}
	body = strings.ReplaceAll(body, "  \n\n", "\n\n")
	body = strings.ReplaceAll(body, "  \n  \n", "\n\n")
	body = strings.ReplaceAll(body, "  \n \n", "\n\n")

	codeMarker := string(marker.MarkerCodeBlockNewline)
	var b strings.Builder
	prevBlank := false
	first := true

	for _, ln := range strings.Split(body, "\n") {
		if !strings.Contains(ln, codeMarker) {
			if strings.Trim(ln, " \t") == "" {
				if prevBlank {
					continue
				}
				prevBlank = true
				if !first {
					b.WriteByte('\n')
				}
				first = false
				b.WriteByte('>')
				continue
			}
			prevBlank = false
			if !first {
				b.WriteByte('\n')
			}
			first = false
			b.WriteString("> ")
			b.WriteString(ln)
			continue
		}

		prevBlank = false
		if !first {
			b.WriteByte('\n')
		}
		first = false
		parts := strings.Split(ln, codeMarker)
		for i, part := range parts {
			if i > 0 {
				b.WriteString(codeMarker)
			}
			if part == "" {
				b.WriteByte('>')
			} else {
				b.WriteString("> ")
				b.WriteString(part)
			}
		}
	}
	return b.String()
}

func calloutNeedsBlankSeparator(body string) bool {
	firstLine, _, _ := strings.Cut(body, "\n")
	firstLine, _, _ = strings.Cut(firstLine, string(marker.MarkerCodeBlockNewline))

	spaces := 0
	for spaces < 3 && spaces < len(firstLine) && firstLine[spaces] == ' ' {
		spaces++
	}
	s := firstLine[spaces:]

	trimmed := strings.TrimRight(s, " \t")
	if trimmed != "" && (trimmed[0] == '-' || trimmed[0] == '=') {
		ch := trimmed[0]
		allSame := true
		for i := 1; i < len(trimmed); i++ {
			if trimmed[i] != ch {
				allSame = false
				break
			}
		}
		if allSame {
			return true
		}
	}

	j := 0
	for j < len(s) && j < 9 && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j > 0 && j < len(s) && (s[j] == '.' || s[j] == ')') && (j+1 == len(s) || s[j+1] == ' ' || s[j+1] == '\t') {
		if n, err := strconv.Atoi(s[:j]); err == nil && n != 1 {
			return true
		}
	}
	return false
}

func (p *confluencePlugin) renderBlockquote(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	raw := renderChildrenToString(ctx, n)
	inner := string(ctx.UnEscapeContent([]byte(raw)))
	inner = strings.ReplaceAll(inner, "\r\n", "\n")
	inner = strings.Trim(inner, " \t\n")
	if inner == "" {
		return converter.RenderSuccess
	}
	firstLine, _, _ := strings.Cut(inner, "\n")
	firstLine, _, _ = strings.Cut(firstLine, string(marker.MarkerCodeBlockNewline))
	if idx := strings.IndexByte(firstLine, '['); idx >= 0 && reCalloutHeader.MatchString(strings.TrimSpace(firstLine)) {
		inner = inner[:idx] + `\` + inner[idx:]
	}
	_, _ = w.WriteString("\n\n" + prefixQuoteLines(inner) + "\n\n")
	return converter.RenderSuccess
}

func (p *confluencePlugin) renderMacro(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	name := strings.ToLower(strings.TrimSpace(htmlAttr(n, "ac:name")))
	params := macroParams(n)
	plainBody := findHTMLChild(n, "ac:plain-text-body")
	richBody := findHTMLChild(n, "ac:rich-text-body")

	switch {
	case name == "code" || name == "noformat":
		lang := ""
		title := ""
		if name == "code" {
			lang = strings.TrimSpace(params["language"])
			title = strings.TrimSpace(params["title"])
		}
		codeText := ""
		if plainBody != nil {
			codeText = p.plainText(plainBody)
		} else if richBody != nil {
			codeText = htmlNodeRawText(richBody)
		}
		codeText = strings.ReplaceAll(codeText, "\r\n", "\n")
		codeText = strings.TrimRight(codeText, "\n")
		fence := chooseFence(codeText)
		codeMarker := string(marker.MarkerCodeBlockNewline)
		var b strings.Builder
		b.WriteString("\n\n")
		if title != "" {
			b.WriteString("**" + title + "**\n\n")
		}
		b.WriteString(fence + lang + codeMarker)
		if codeText != "" {
			b.WriteString(strings.ReplaceAll(codeText, "\n", codeMarker) + codeMarker)
		}
		b.WriteString(fence + "\n\n")
		_, _ = w.WriteString(b.String())
		return converter.RenderSuccess

	case calloutMacros[name]:
		title := strings.TrimSpace(params["title"])
		header := "> [!" + name + "]"
		if title != "" {
			header += " " + escapePlainLinkText(title)
		}
		var body string
		if richBody != nil {
			raw := renderChildrenToString(ctx, richBody)
			body = string(ctx.UnEscapeContent([]byte(raw)))
		} else if plainBody != nil {
			body = p.plainText(plainBody)
		}
		body = strings.ReplaceAll(body, "\r\n", "\n")
		body = strings.Trim(body, " \t\n")
		var out strings.Builder
		out.WriteString("\n\n")
		out.WriteString(header)
		if body != "" {
			if calloutNeedsBlankSeparator(body) {
				out.WriteString("\n>\n")
			} else {
				out.WriteByte('\n')
			}
			out.WriteString(prefixQuoteLines(body))
		}
		out.WriteString("\n\n")
		_, _ = w.WriteString(out.String())
		return converter.RenderSuccess

	case name == "status":
		title := strings.TrimSpace(params["title"])
		if title != "" {
			_, _ = w.WriteString("[" + title + "]")
		}
		return converter.RenderSuccess

	case name == "jira":
		if key := strings.TrimSpace(params["key"]); key != "" {
			if p.opts.JiraBaseURL != "" {
				_, _ = fmt.Fprintf(w, "[%s](%s/browse/%s)", key, strings.TrimRight(p.opts.JiraBaseURL, "/"), key)
			} else {
				_, _ = w.WriteString("[" + key + "]")
			}
			return converter.RenderSuccess
		}
		jql := strings.TrimSpace(params["jqlquery"])
		if jql == "" {
			jql = strings.TrimSpace(params["jql"])
		}
		if jql != "" {
			_, _ = fmt.Fprintf(w, "[Jira query: %s]", jql)
			return converter.RenderSuccess
		}
		_, _ = w.WriteString("*[macro jira]*")
		return converter.RenderSuccess

	case name == "anchor":
		return converter.RenderSuccess

	case name == "excerpt":
		if richBody != nil {
			inner := strings.TrimSpace(renderChildrenToString(ctx, richBody))
			if inner != "" {
				_, _ = w.WriteString("\n\n" + inner + "\n\n")
			}
		}
		return converter.RenderSuccess

	case name == "include" || name == "excerpt-include":
		targetTitle := extractIncludeTitle(n, params)
		if targetTitle != "" {
			_, _ = fmt.Fprintf(w, "\n\n*[include: %s]*\n\n", targetTitle)
		} else {
			_, _ = fmt.Fprintf(w, "\n\n*[%s]*\n\n", name)
		}
		return converter.RenderSuccess

	case diagramMacros[name]:
		diagName := firstNonEmpty(params["diagramname"], params["name"], params["filename"], params["title"])
		if diagName != "" {
			_, _ = fmt.Fprintf(w, "\n\n*[diagram %s: %s]*\n\n", name, diagName)
		} else {
			_, _ = fmt.Fprintf(w, "\n\n*[diagram %s]*\n\n", name)
		}
		return converter.RenderSuccess

	case dynamicMacros[name]:
		_, _ = fmt.Fprintf(w, "\n\n*[%s]*\n\n", name)
		return converter.RenderSuccess

	default:
		title := strings.TrimSpace(params["title"])
		var body string
		if richBody != nil {
			body = strings.TrimSpace(renderChildrenToString(ctx, richBody))
		} else if plainBody != nil {
			body = strings.TrimSpace(p.plainText(plainBody))
		}
		if title != "" || body != "" {
			var b strings.Builder
			b.WriteString("\n\n")
			if title != "" {
				b.WriteString("**" + title + "**\n\n")
			}
			if body != "" {
				b.WriteString(body + "\n\n")
			}
			_, _ = w.WriteString(b.String())
			return converter.RenderSuccess
		}
		detail := firstNonEmpty(params["key"], params["jqlquery"], params["jql"], params["url"])
		if detail != "" {
			_, _ = fmt.Fprintf(w, "\n\n*[macro %s: %s]*\n\n", name, detail)
		} else if name != "" {
			_, _ = fmt.Fprintf(w, "\n\n*[macro %s]*\n\n", name)
		}
		return converter.RenderSuccess
	}
}

func (p *confluencePlugin) renderAcLink(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	linkText := ""
	isRich := false
	if body := findHTMLChild(n, "ac:plain-text-link-body"); body != nil {
		linkText = strings.TrimSpace(htmlNodeRawText(body))
	} else if body := findHTMLChild(n, "ac:link-body"); body != nil {
		linkCtx := ctx.WithValue("is_inside_link", true)
		linkText = strings.TrimSpace(renderChildrenToString(linkCtx, body))
		isRich = linkText != ""
	}

	if u := findHTMLChild(n, "ri:user"); u != nil {
		userKey := strings.TrimSpace(htmlAttr(u, "ri:userkey"))
		username := strings.TrimSpace(htmlAttr(u, "ri:username"))
		if p.opts.ResolveUser != nil {
			if dn, uname, ok := p.opts.ResolveUser(userKey, username); ok && uname != "" {
				if dn == "" {
					dn = uname
				}
				_, _ = fmt.Fprintf(w, "[@%s](user:%s)", dn, uname)
				return converter.RenderSuccess
			}
		}
		if username != "" {
			label := username
			if linkText != "" {
				label = linkText
			}
			_, _ = fmt.Fprintf(w, "[@%s](user:%s)", label, username)
			return converter.RenderSuccess
		}
		if userKey != "" {
			_, _ = fmt.Fprintf(w, "[@user](user:key:%s)", userKey)
			return converter.RenderSuccess
		}
		_, _ = w.WriteString("@user")
		return converter.RenderSuccess
	}

	if page := findHTMLChild(n, "ri:page"); page != nil {
		title := strings.TrimSpace(htmlAttr(page, "ri:content-title"))
		space := strings.TrimSpace(htmlAttr(page, "ri:space-key"))
		if space == "" {
			space = p.opts.SpaceKey
		}
		label := linkText
		if label == "" {
			label = title
		}
		if title != "" && space != "" && p.opts.BaseURL != "" {
			encodedTitle := url.QueryEscape(title)
			href := fmt.Sprintf("%s/display/%s/%s", strings.TrimRight(p.opts.BaseURL, "/"), url.PathEscape(space), encodedTitle)
			_, _ = fmt.Fprintf(w, "[%s](%s)", label, href)
			return converter.RenderSuccess
		}
		_, _ = w.WriteString(label)
		return converter.RenderSuccess
	}

	if att := findHTMLChild(n, "ri:attachment"); att != nil {
		filename := strings.TrimSpace(htmlAttr(att, "ri:filename"))
		label := linkText
		if label == "" {
			label = filename
			isRich = false
		}
		if filename != "" {
			if !isRich {
				label = escapePlainLinkText(label)
			}
			_, _ = fmt.Fprintf(w, "[%s](%s)", label, encodeAttachmentDest(filename))
			return converter.RenderSuccess
		}
		_, _ = w.WriteString(label)
		return converter.RenderSuccess
	}

	if sp := findHTMLChild(n, "ri:space"); sp != nil {
		spaceKey := strings.TrimSpace(htmlAttr(sp, "ri:space-key"))
		label := linkText
		if label == "" {
			label = spaceKey
		}
		if spaceKey != "" && p.opts.BaseURL != "" {
			href := fmt.Sprintf("%s/display/%s", strings.TrimRight(p.opts.BaseURL, "/"), url.PathEscape(spaceKey))
			_, _ = fmt.Fprintf(w, "[%s](%s)", label, href)
			return converter.RenderSuccess
		}
		_, _ = w.WriteString(label)
		return converter.RenderSuccess
	}

	if linkText != "" {
		_, _ = w.WriteString(linkText)
	}
	return converter.RenderSuccess
}

func (p *confluencePlugin) plainText(n *html.Node) string {
	if raw, ok := p.plainTextBodies[n]; ok {
		return raw
	}
	return htmlNodeRawText(n)
}

func (p *confluencePlugin) renderAcImage(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	alt := strings.TrimSpace(htmlAttr(n, "ac:alt"))
	if att := findHTMLChild(n, "ri:attachment"); att != nil {
		filename := strings.TrimSpace(htmlAttr(att, "ri:filename"))
		if filename != "" {
			_, _ = fmt.Fprintf(w, "![%s](%s)", escapePlainLinkText(alt), encodeAttachmentDest(filename))
		}
		return converter.RenderSuccess
	}
	if u := findHTMLChild(n, "ri:url"); u != nil {
		src := strings.TrimSpace(htmlAttr(u, "ri:value"))
		if src != "" {
			_, _ = fmt.Fprintf(w, "![%s](%s)", escapePlainLinkText(alt), src)
		}
		return converter.RenderSuccess
	}
	return converter.RenderSuccess
}

const attachmentUpperHex = "0123456789ABCDEF"

func encodeAttachmentDest(filename string) string {
	var b strings.Builder
	b.Grow(len("attachment:") + len(filename))
	b.WriteString("attachment:")
	for i := 0; i < len(filename); {
		r, size := utf8.DecodeRuneInString(filename[i:])
		if r == utf8.RuneError && size == 1 {
			c := filename[i]
			b.WriteByte('%')
			b.WriteByte(attachmentUpperHex[c>>4])
			b.WriteByte(attachmentUpperHex[c&0x0F])
			i++
			continue
		}
		if shouldEncodeAttachmentRune(r) {
			for j := i; j < i+size; j++ {
				c := filename[j]
				b.WriteByte('%')
				b.WriteByte(attachmentUpperHex[c>>4])
				b.WriteByte(attachmentUpperHex[c&0x0F])
			}
		} else {
			b.WriteString(filename[i : i+size])
		}
		i += size
	}
	return b.String()
}

func shouldEncodeAttachmentRune(r rune) bool {
	if r <= 0x20 || r == 0x7F || (r >= 0x80 && r <= 0x9F) || unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '%', '(', ')', '<', '>', '\\', '"', '\'', '#', '?', '&':
		return true
	}
	return false
}

var plainLinkTextEscaper = strings.NewReplacer(
	`\`, `\\`,
	`[`, `\[`,
	`]`, `\]`,
	`*`, `\*`,
	`_`, `\_`,
	"`", "\\`",
	`~`, `\~`,
	`<`, `\<`,
	`>`, `\>`,
	`&`, `\&`,
)

func escapePlainLinkText(s string) string {
	return plainLinkTextEscaper.Replace(s)
}

func (p *confluencePlugin) renderEmoticon(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	name := strings.ToLower(strings.TrimSpace(htmlAttr(n, "ac:name")))
	_, _ = w.WriteString(renderEmoticon(name))
	return converter.RenderSuccess
}

func (p *confluencePlugin) renderTime(_ converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
	dt := strings.TrimSpace(htmlAttr(n, "datetime"))
	if dt == "" {
		dt = strings.TrimSpace(htmlNodeRawText(n))
	}
	_, _ = w.WriteString(dt)
	return converter.RenderSuccess
}

// --- GFM Table Renderer (§12.2) ---

const (
	maxTableColumns = 200
	maxTableCells   = 1_000_000
)

func (p *confluencePlugin) renderTable(ctx converter.Context, w converter.Writer, tbl *html.Node) converter.RenderStatus {
	rows := collectDirectTableRows(tbl)
	if len(rows) == 0 {
		return converter.RenderSuccess
	}

	// Build normalized grid expanding colspan and rowspan (content in first cell, empty in spanned cells)
	// while enforcing column and total expanded cell limits during expansion.
	type spanTracker struct {
		remaining int
	}
	var grid [][]string
	var activeRowspans []spanTracker
	maxCols := 0
	colsTruncated := false
	rowsTruncated := false

	for _, tr := range rows {
		if (maxCols > 0 && (len(grid)+1)*maxCols > maxTableCells) || (maxCols == 0 && len(grid) >= maxTableCells) {
			rowsTruncated = true
			break
		}

		var rowCells []string
		col := 0

		consumeRowspans := func() {
			for col < len(activeRowspans) && activeRowspans[col].remaining > 0 {
				rowCells = append(rowCells, "")
				activeRowspans[col].remaining--
				col++
			}
		}

		for cell := tr.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Type != html.ElementNode || (cell.Data != "td" && cell.Data != "th") {
				continue
			}
			consumeRowspans()

			if col >= maxTableColumns {
				colsTruncated = true
				break
			}

			colspan := parseSpan(htmlAttr(cell, "colspan"))
			rowspan := parseSpan(htmlAttr(cell, "rowspan"))
			text := p.renderTableCell(ctx, cell)

			if col+colspan > maxTableColumns {
				colsTruncated = true
				colspan = maxTableColumns - col
			}
			for c := 0; c < colspan; c++ {
				if c == 0 {
					rowCells = append(rowCells, text)
				} else {
					rowCells = append(rowCells, "")
				}
				for len(activeRowspans) <= col {
					activeRowspans = append(activeRowspans, spanTracker{})
				}
				if rowspan > 1 {
					activeRowspans[col].remaining = rowspan - 1
				}
				col++
			}
		}
		consumeRowspans()

		candCols := maxCols
		if len(rowCells) > candCols {
			candCols = len(rowCells)
		}
		if candCols > 0 && (len(grid)+1)*candCols > maxTableCells {
			rowsTruncated = true
			break
		}
		maxCols = candCols
		grid = append(grid, rowCells)
	}

	if maxCols == 0 {
		return converter.RenderSuccess
	}

	var b strings.Builder
	b.WriteString("\n\n")
	for rIdx, row := range grid {
		b.WriteString("| ")
		for c := 0; c < maxCols; c++ {
			val := ""
			if c < len(row) {
				val = row[c]
			}
			if c > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(val)
		}
		b.WriteString(" |\n")
		if rIdx == 0 {
			b.WriteString("|")
			for c := 0; c < maxCols; c++ {
				b.WriteString(" --- |")
			}
			b.WriteByte('\n')
		}
	}
	if rowsTruncated || colsTruncated {
		colPart := fmt.Sprintf("%d of %d columns", maxCols, maxCols)
		if colsTruncated {
			colPart = fmt.Sprintf("%d of more columns", maxCols)
		}
		fmt.Fprintf(&b, "\n*[table truncated: showing %d of %d rows, %s]*\n", len(grid), len(rows), colPart)
	}
	b.WriteByte('\n')
	_, _ = w.WriteString(b.String())
	return converter.RenderSuccess
}

func (p *confluencePlugin) renderTableCell(ctx converter.Context, cell *html.Node) string {
	var parts []string
	var walk func(*html.Node)
	walk = func(parent *html.Node) {
		var inlineBuf []*html.Node
		flushInline := func() {
			if len(inlineBuf) == 0 {
				return
			}
			var buf bytes.Buffer
			ctx.RenderNodes(ctx, &buf, inlineBuf...)
			s := strings.TrimSpace(string(ctx.UnEscapeContent(buf.Bytes())))
			if s != "" {
				s = strings.ReplaceAll(s, "\r\n", "\n")
				s = strings.ReplaceAll(s, string(marker.MarkerCodeBlockNewline), "\n")
				s = strings.ReplaceAll(s, "\n", "<br>")
				parts = append(parts, s)
			}
			inlineBuf = inlineBuf[:0]
		}

		for c := parent.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				switch c.Data {
				case "table":
					flushInline()
					nRows := len(collectDirectTableRows(c))
					parts = append(parts, fmt.Sprintf("[table: %d rows]", nRows))
					continue
				case "p", "div", "h1", "h2", "h3", "h4", "h5", "h6":
					flushInline()
					walk(c)
					continue
				case "ul", "ol":
					flushInline()
					for li := c.FirstChild; li != nil; li = li.NextSibling {
						if li.Type == html.ElementNode && li.Data == "li" {
							liText := p.renderTableCell(ctx, li)
							if liText != "" {
								parts = append(parts, "• "+liText)
							}
						}
					}
					continue
				case "br":
					flushInline()
					continue
				}
			}
			inlineBuf = append(inlineBuf, c)
		}
		flushInline()
	}

	walk(cell)
	joined := strings.Join(parts, "<br>")
	joined = strings.ReplaceAll(joined, "\u00a0", " ")
	joined = strings.ReplaceAll(joined, `\|`, "|")
	joined = strings.ReplaceAll(joined, "|", `\|`)
	return strings.TrimSpace(joined)
}

func isEmptyInlineConfluenceNode(n *html.Node) bool {
	switch n.Data {
	case "ac:link", "ac:image", "ac:emoticon":
		return strings.TrimSpace(htmlNodeRawText(n)) == ""
	case "time":
		return strings.TrimSpace(htmlAttr(n, "datetime")) != "" && strings.TrimSpace(htmlNodeRawText(n)) == ""
	case "ac:structured-macro", "atlctl-inline-macro":
		name := strings.ToLower(strings.TrimSpace(htmlAttr(n, "ac:name")))
		return (name == "status" || name == "jira") && strings.TrimSpace(htmlNodeRawText(n)) == ""
	default:
		return false
	}
}

func collectDirectTableRows(tbl *html.Node) []*html.Node {
	var rows []*html.Node
	for c := tbl.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		switch c.Data {
		case "tr":
			rows = append(rows, c)
		case "thead", "tbody", "tfoot":
			for r := c.FirstChild; r != nil; r = r.NextSibling {
				if r.Type == html.ElementNode && r.Data == "tr" {
					rows = append(rows, r)
				}
			}
		}
	}
	return rows
}

func parseSpan(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return 1
	}
	if n > 100 {
		return 100
	}
	return n
}

// --- Helpers ---

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func findHTMLChild(n *html.Node, tag string) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && strings.EqualFold(c.Data, tag) {
			return c
		}
	}
	return nil
}

func childElementText(n *html.Node, tag string) string {
	ch := findHTMLChild(n, tag)
	if ch == nil {
		return ""
	}
	return htmlNodeRawText(ch)
}

func htmlNodeRawText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func renderChildrenToString(ctx converter.Context, n *html.Node) string {
	var buf bytes.Buffer
	ctx.RenderChildNodes(ctx, &buf, n)
	return buf.String()
}

func macroParams(macro *html.Node) map[string]string {
	out := map[string]string{}
	for c := macro.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "ac:parameter" {
			k := strings.ToLower(strings.TrimSpace(htmlAttr(c, "ac:name")))
			out[k] = htmlNodeRawText(c)
		}
	}
	return out
}

func extractIncludeTitle(macro *html.Node, params map[string]string) string {
	for c := macro.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "ac:parameter" {
			if link := findHTMLChild(c, "ac:link"); link != nil {
				if page := findHTMLChild(link, "ri:page"); page != nil {
					if t := strings.TrimSpace(htmlAttr(page, "ri:content-title")); t != "" {
						return t
					}
				}
			}
			if page := findHTMLChild(c, "ri:page"); page != nil {
				if t := strings.TrimSpace(htmlAttr(page, "ri:content-title")); t != "" {
					return t
				}
			}
		}
	}
	return strings.TrimSpace(params[""])
}

func chooseFence(code string) string {
	longest := 0
	cur := 0
	for i := 0; i < len(code); i++ {
		if code[i] == '`' {
			cur++
			if cur > longest {
				longest = cur
			}
		} else {
			cur = 0
		}
	}
	n := longest + 1
	if n < 3 {
		n = 3
	}
	return strings.Repeat("`", n)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func resolveRelativeURL(baseURL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.Contains(href, "://") || strings.HasPrefix(href, "mailto:") {
		return href
	}
	b, err := url.Parse(strings.TrimRight(baseURL, "/") + "/")
	if err != nil {
		return href
	}
	if strings.HasPrefix(href, "/") {
		basePath := strings.TrimRight(b.Path, "/")
		if basePath != "" && href != basePath && !strings.HasPrefix(href, basePath+"/") {
			return b.Scheme + "://" + b.Host + basePath + href
		}
		return b.Scheme + "://" + b.Host + href
	}
	ref, err := url.Parse(href)
	if err != nil {
		return href
	}
	return b.ResolveReference(ref).String()
}
