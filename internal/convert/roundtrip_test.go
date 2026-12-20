package convert

import (
	"fmt"
	"strings"
	"testing"
)

// simulateConfluenceNormalization rewrites generated storage XHTML with realistic
// Confluence DC server mutations: editor metadata attributes, <thead> wrapping,
// self-closing empty cells (<th/>/<td/>), empty <p></p> paragraphs, <b>/<i>/<s>
// aliases, and <span class="placeholder-inline-tasks"> around inline task-body
// head text (never inside <p> or wrapping block children).
func simulateConfluenceNormalization(storage string) string {
	if strings.TrimSpace(storage) == "" {
		return storage
	}
	root, err := ParseStorage(storage)
	if err != nil {
		panic(fmt.Sprintf("simulateConfluenceNormalization: ParseStorage failed: %v", err))
	}

	macroSeq := 0
	taskListSeq := 0

	hasAttr := func(attrs []Attr, name string) bool {
		for _, a := range attrs {
			if strings.EqualFold(a.Name, name) {
				return true
			}
		}
		return false
	}
	addAttr := func(n *Node, name, value string) {
		if !hasAttr(n.Attrs, name) {
			n.Attrs = append(n.Attrs, Attr{Name: name, Value: value})
		}
	}

	var mutate func(n *Node)
	mutate = func(n *Node) {
		if n.Kind != ElementNode {
			return
		}
		for _, ch := range n.Children {
			mutate(ch)
		}

		switch strings.ToLower(strings.TrimSpace(n.Name)) {
		case "strong":
			n.Name = "b"
		case "em":
			n.Name = "i"
		case "del":
			n.Name = "s"
		case "ac:structured-macro":
			macroSeq++
			addAttr(n, "ac:macro-id", fmt.Sprintf("macro-id-%04d", macroSeq))
			addAttr(n, "ac:schema-version", "1")
			addAttr(n, "ac:local-id", fmt.Sprintf("local-id-%04d", macroSeq))
		case "ac:task-list":
			taskListSeq++
			addAttr(n, "data-uuid", fmt.Sprintf("task-list-uuid-%04d", taskListSeq))
		case "ac:task":
			addAttr(n, "contenteditable", "false")
		case "ac:task-body":
			wrapTaskBodyInlineHead(n)
		case "table":
			addAttr(n, "data-snooker-col-series", "1")
			addAttr(n, "data-snooker-locked-cols", "0")
			addAttr(n, "data-mce-resize", "false")
			wrapFirstTableRowInThead(n)
		case "th", "td":
			if isAllWhitespaceChildren(n.Children) {
				n.Children = nil
			}
		}
	}

	for _, ch := range root.Children {
		mutate(ch)
	}

	// Insert empty <p></p> paragraphs like the Confluence DC editor does around
	// top-level block elements and at the end of a page.
	if len(root.Children) > 0 {
		out := make([]*Node, 0, len(root.Children)+2)
		for _, ch := range root.Children {
			out = append(out, ch)
			if ch.Kind == ElementNode {
				tag := strings.ToLower(strings.TrimSpace(ch.Name))
				if tag == "table" || tag == "ac:structured-macro" {
					out = append(out, &Node{Kind: ElementNode, Name: "p"})
				}
			}
		}
		out = append(out, &Node{Kind: ElementNode, Name: "p"})
		root.Children = out
	}

	var b strings.Builder
	for _, ch := range root.Children {
		serializeSimulatedNode(&b, ch)
	}
	return b.String()
}

func isSimulatedTaskBlockChild(n *Node) bool {
	if n == nil || n.Kind != ElementNode {
		return false
	}
	tag := strings.ToLower(strings.TrimSpace(n.Name))
	if tag == "p" || tag == "div" {
		return true
	}
	return isBlockContainerSibling(n)
}

func isAllWhitespaceChildren(children []*Node) bool {
	for _, ch := range children {
		if ch.Kind != TextNode || strings.TrimSpace(ch.Text) != "" {
			return false
		}
	}
	return true
}

func wrapTaskBodyInlineHead(taskBody *Node) {
	if len(taskBody.Children) == 0 {
		return
	}
	inlineCount := 0
	for inlineCount < len(taskBody.Children) && !isSimulatedTaskBlockChild(taskBody.Children[inlineCount]) {
		inlineCount++
	}
	if inlineCount == 0 {
		return
	}
	leading := taskBody.Children[:inlineCount]
	if isAllWhitespaceChildren(leading) {
		return
	}
	if inlineCount == 1 && leading[0].Kind == ElementNode &&
		strings.EqualFold(leading[0].Name, "span") &&
		isPlaceholderTaskSpan(leading[0].Attrs) {
		return
	}
	span := &Node{
		Kind:     ElementNode,
		Name:     "span",
		Attrs:    []Attr{{Name: "class", Value: "placeholder-inline-tasks"}},
		Children: append([]*Node(nil), leading...),
	}
	rest := taskBody.Children[inlineCount:]
	taskBody.Children = append([]*Node{span}, rest...)
}

func wrapFirstTableRowInThead(tbl *Node) {
	for _, ch := range tbl.Children {
		if ch.Kind == ElementNode && strings.EqualFold(ch.Name, "thead") {
			return
		}
	}

	for i, ch := range tbl.Children {
		if ch.Kind != ElementNode {
			continue
		}
		tag := strings.ToLower(strings.TrimSpace(ch.Name))
		if tag == "tbody" {
			rowIdx := -1
			for j, sub := range ch.Children {
				if sub.Kind == ElementNode && strings.EqualFold(sub.Name, "tr") {
					rowIdx = j
					break
				}
			}
			if rowIdx < 0 {
				return
			}
			firstRow := ch.Children[rowIdx]
			ch.Children = append(ch.Children[:rowIdx], ch.Children[rowIdx+1:]...)
			thead := &Node{Kind: ElementNode, Name: "thead", Children: []*Node{firstRow}}
			if len(ch.Children) == 0 {
				tbl.Children[i] = thead
			} else {
				out := make([]*Node, 0, len(tbl.Children)+1)
				out = append(out, tbl.Children[:i]...)
				out = append(out, thead, ch)
				out = append(out, tbl.Children[i+1:]...)
				tbl.Children = out
			}
			return
		}
		if tag == "tr" {
			thead := &Node{Kind: ElementNode, Name: "thead", Children: []*Node{ch}}
			var bodyRows []*Node
			var tail []*Node
			for _, rem := range tbl.Children[i+1:] {
				if rem.Kind == ElementNode && strings.EqualFold(rem.Name, "tr") {
					bodyRows = append(bodyRows, rem)
				} else {
					tail = append(tail, rem)
				}
			}
			out := make([]*Node, 0, len(tbl.Children)+1)
			out = append(out, tbl.Children[:i]...)
			out = append(out, thead)
			if len(bodyRows) > 0 {
				out = append(out, &Node{Kind: ElementNode, Name: "tbody", Children: bodyRows})
			}
			out = append(out, tail...)
			tbl.Children = out
			return
		}
	}
}

func serializeSimulatedNode(b *strings.Builder, n *Node) {
	if n.Kind == TextNode {
		if n.IsCDATA {
			b.WriteString("<![CDATA[")
			b.WriteString(escapeCDATA(n.Text))
			b.WriteString("]]>")
		} else {
			b.WriteString(xmlEscapeText(n.Text))
		}
		return
	}

	b.WriteByte('<')
	b.WriteString(n.Name)
	for _, a := range n.Attrs {
		b.WriteByte(' ')
		b.WriteString(a.Name)
		b.WriteString(`="`)
		b.WriteString(xmlEscapeAttr(a.Value))
		b.WriteByte('"')
	}

	lowerTag := strings.ToLower(strings.TrimSpace(n.Name))
	if lowerTag == "ac:plain-text-body" || lowerTag == "ac:plain-text-link-body" {
		b.WriteString("><![CDATA[")
		b.WriteString(escapeCDATA(n.TextContent()))
		b.WriteString("]]></")
		b.WriteString(n.Name)
		b.WriteByte('>')
		return
	}

	if len(n.Children) == 0 {
		if lowerTag == "p" && len(n.Attrs) == 0 {
			b.WriteString("></")
			b.WriteString(n.Name)
			b.WriteByte('>')
			return
		}
		b.WriteString("/>")
		return
	}

	b.WriteByte('>')
	for _, ch := range n.Children {
		serializeSimulatedNode(b, ch)
	}
	b.WriteString("</")
	b.WriteString(n.Name)
	b.WriteByte('>')
}

func TestSimulateConfluenceNormalizationMutations(t *testing.T) {
	raw := `<p><strong>B</strong> <em>I</em> <del>S</del></p>` +
		`<table><tbody><tr><th></th><th>H</th></tr><tr><td></td><td>V</td></tr></tbody></table>` +
		`<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[<strong>keep</strong>]]></ac:plain-text-body></ac:structured-macro>` +
		`<ac:task-list>` +
		`<ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Inline <strong>task</strong><ul><li>sub</li></ul></ac:task-body></ac:task>` +
		`<ac:task><ac:task-id>2</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body><p>First</p><p>Second</p></ac:task-body></ac:task>` +
		`</ac:task-list>`

	got := simulateConfluenceNormalization(raw)
	if err := ValidateStorage(got); err != nil {
		t.Fatalf("ValidateStorage(normalized): %v\nxml: %s", err, got)
	}

	wantSubstrings := []string{
		`<b>B</b> <i>I</i> <s>S</s>`,
		`data-snooker-col-series="1"`,
		`data-snooker-locked-cols="0"`,
		`data-mce-resize="false"`,
		`<thead><tr><th/><th>H</th></tr></thead><tbody><tr><td/><td>V</td></tr></tbody>`,
		`ac:macro-id="macro-id-0001"`,
		`ac:schema-version="1"`,
		`ac:local-id="local-id-0001"`,
		`<![CDATA[<strong>keep</strong>]]>`,
		`data-uuid="task-list-uuid-0001"`,
		`contenteditable="false"`,
		`<ac:task-body><span class="placeholder-inline-tasks">Inline <b>task</b></span><ul><li>sub</li></ul></ac:task-body>`,
		`<ac:task-body><p>First</p><p>Second</p></ac:task-body>`,
		`<p></p>`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("normalized storage missing %q\ngot: %s", want, got)
		}
	}
}

func TestMarkdownRoundTripCorpus(t *testing.T) {
	resolveUser := func(userKey, username string) (string, string, bool) {
		if userKey == "uk-123" || strings.EqualFold(username, "ipetrov") {
			return "Ivan Petrov", "ipetrov", true
		}
		return "", "", false
	}
	toStorageOpts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}
	toMDOpts := StorageToMarkdownOptions{
		BaseURL:     "https://wiki.example.com",
		JiraBaseURL: "https://jira.example.com",
		SpaceKey:    "DEV",
		PageID:      "123456",
		ResolveUser: resolveUser,
	}

	cases := []struct {
		name          string
		md            string
		toMDOpts      *StorageToMarkdownOptions
		toStorageOpts *MarkdownToStorageOptions
	}{
		// --- Section 1 synthetic reproductions ---
		{
			name: "case_1a_ordered_list_multiline_code_then_heading",
			md: "1. **Update balance:** formulas:\n\n" +
				"   ```\n" +
				"   a = 1\n" +
				"   b = 2\n" +
				"   c = 3\n" +
				"   ```\n\n" +
				"### Next\n",
		},
		{
			name: "case_1b_ordered_list_with_table",
			md: "1. **Expected values** if no leave taken:\n\n" +
				"   | Date | Value |\n" +
				"   | --- | --- |\n" +
				"   | 14.01 | 60 |\n",
		},
		{
			name: "case_1_combined_multi_item_ordered_list",
			md: "1. **Update balance:** formulas:\n\n" +
				"   ```\n" +
				"   a = 1\n" +
				"   b = 2\n" +
				"   c = 3\n" +
				"   ```\n\n" +
				"2. **Expected values** if no leave taken:\n\n" +
				"   | Date | Value |\n" +
				"   | --- | --- |\n" +
				"   | 14.01 | 60 |\n" +
				"   | 15.01 | 65 |\n\n" +
				"### Next\n\n" +
				"Summary paragraph.\n",
		},

		// --- Ordered & unordered lists with nested blocks ---
		{
			name: "unordered_list_with_nested_table",
			md: "- Table item:\n\n" +
				"  | Key | Val |\n" +
				"  | --- | --- |\n" +
				"  | alpha | 1 |\n" +
				"  | beta | 2 |\n\n" +
				"- Next bullet\n",
		},
		{
			name: "ordered_and_unordered_lists_with_code_with_and_without_lang",
			md: "1. Go example:\n\n" +
				"   ```go\n" +
				"   package main\n\n" +
				"   func main() {}\n" +
				"   ```\n\n" +
				"2. Plain example:\n\n" +
				"   ```\n" +
				"   plain line 1\n" +
				"   plain line 2\n" +
				"   ```\n\n" +
				"- Unordered SQL:\n\n" +
				"  ```sql\n" +
				"  SELECT 1;\n" +
				"  ```\n\n" +
				"- Unordered plain:\n\n" +
				"  ```\n" +
				"  raw text\n" +
				"  ```\n",
		},
		{
			name: "lists_with_nested_blockquotes_and_escaped_block_starts",
			md: "1. Quoted literal markers:\n\n" +
				"   > \\# not a heading\n" +
				"   >\n" +
				"   > \\- not a bullet\n" +
				"   >\n" +
				"   > 1\\. not a list\n" +
				"   >\n" +
				"   > \\> not a nested quote\n" +
				"   >\n" +
				"   > \\--- not a divider\n" +
				"   >\n" +
				"   > \\~~~ not a fence\n" +
				"   >\n" +
				"   > \\[!note] not a callout\n\n" +
				"- Unordered quote:\n\n" +
				"  > \\[!note] literal callout syntax\n" +
				"  >\n" +
				"  > Second paragraph with **bold** and *italic*.\n",
		},
		{
			name: "lists_with_nested_callouts_info_warning_expand_hr_ol_start",
			md: "1. Info callout:\n\n" +
				"   > [!info] Summary\n" +
				"   > Helpful context.\n\n" +
				"2. Warning callout starting with divider:\n\n" +
				"   > [!warning] Watch out\n" +
				"   >\n" +
				"   > ---\n" +
				"   >\n" +
				"   > After divider.\n\n" +
				"- Expand callout starting with ol start 2:\n\n" +
				"  > [!expand] Steps\n" +
				"  >\n" +
				"  > 2. Two\n" +
				"  > 3. Three\n",
		},
		{
			name: "top_level_callouts_all_types_and_edge_starts",
			md: "> [!info] Info Title\n" +
				"> Info body.\n\n" +
				"> [!note]\n" +
				"> Untitled note.\n\n" +
				"> [!tip] Tip Title\n" +
				">\n" +
				"> ---\n" +
				">\n" +
				"> After rule.\n\n" +
				"> [!panel] Panel Title\n" +
				">\n" +
				"> 2. Starts at two\n" +
				"> 3. Continues at three\n\n" +
				"> [!warning] Table in callout\n" +
				"> | Col A | Col B |\n" +
				"> | --- | --- |\n" +
				"> | 1 | 2 |\n\n" +
				"> [!expand] Title only\n",
		},
		{
			name: "blockquote_nested_quote_and_list_with_code",
			md: "> Outer quote\n" +
				">\n" +
				"> > Nested quote with **bold**\n" +
				">\n" +
				"> - Quoted list item\n" +
				">\n" +
				">   ```go\n" +
				">   a := 1\n" +
				">\n" +
				">   b := 2\n" +
				">   ```\n",
		},
		{
			name: "ordered_list_custom_start_and_nested_task_list",
			md: "3. Third item:\n" +
				"   - [ ] Subtask open\n" +
				"   - [x] Subtask done\n" +
				"4. Fourth item\n",
		},
		{
			name: "callout_containing_task_list_with_multiline_code",
			md: "> [!info] Checklist\n" +
				"> - [ ] Run script\n" +
				">\n" +
				">   ```bash\n" +
				">   echo a\n" +
				">\n" +
				">   echo b\n" +
				">   ```\n" +
				"> - [x] Verify output\n",
		},
		{
			name: "lists_with_nested_headings",
			md: "1. Section item:\n\n" +
				"   ### Sub\n\n" +
				"   Body under sub.\n\n" +
				"- Bullet with headings:\n\n" +
				"  # H1 inside\n\n" +
				"  ## H2 inside\n\n" +
				"  #### H4 inside\n\n" +
				"  ##### H5 inside\n\n" +
				"  ###### H6 inside\n",
		},
		{
			name: "three_level_mixed_ul_ol",
			md: "1. Level 1 ordered\n" +
				"   - Level 2 unordered A\n" +
				"     1. Level 3 ordered i\n" +
				"     2. Level 3 ordered ii\n" +
				"   - Level 2 unordered B\n" +
				"2. Level 1 ordered second\n\n" +
				"- Root bullet\n" +
				"  1. Nested ordered\n" +
				"     - Deep bullet 1\n" +
				"     - Deep bullet 2\n",
		},
		{
			name: "lists_with_multiple_paragraphs_and_hard_breaks",
			md: "1. First paragraph line 1  \n" +
				"   First paragraph line 2\n\n" +
				"   Second paragraph in ordered item.\n\n" +
				"2. Simple ordered item\n\n" +
				"- Bullet line 1  \n" +
				"  Bullet line 2\n\n" +
				"  Second paragraph in bullet item.\n",
		},

		// --- Deeply nested container (Review Focus #1) ---
		{
			name: "deep_nested_ol_li_callout_ul_li_code_blank_lines_and_nbsp",
			md: "1. Outer step:\n\n" +
				"   > [!note] Deep container\n" +
				"   > - Inner bullet:\n" +
				"   >\n" +
				"   >   ```python\n" +
				"   >   first = 1\n" +
				"   >\n" +
				"   >   second = \"a\u00a0b\"\n" +
				"   >\n" +
				"   >\n" +
				"   >   third = 3\n" +
				"   >   ```\n" +
				"   >\n" +
				"   > - Sibling bullet\n\n" +
				"2. Final step\n",
		},

		// --- Task lists ---
		{
			name: "task_list_nested_lists_ul_ol_and_task",
			md: "- [x] Parent done\n" +
				"  - Bullet child\n" +
				"  - Second bullet\n" +
				"- [ ] Parent with ordered\n" +
				"  1. Step one\n" +
				"  2. Step two\n" +
				"- [ ] Parent with nested tasks\n" +
				"  - [x] Subtask done\n" +
				"  - [ ] Subtask open\n",
		},
		{
			name: "task_list_hard_breaks_and_multi_paragraph",
			md: "- [ ] First line  \n" +
				"  Second line\n" +
				"- [x] Para one\n\n" +
				"  Para two\n" +
				"- [ ] Single line trailing task\n",
		},
		{
			name: "task_list_nested_code_table_blockquote_heading",
			md: "- [ ] Task with code\n\n" +
				"  ```bash\n" +
				"  echo one\n\n" +
				"  echo two\n" +
				"  ```\n" +
				"- [x] Task with table\n\n" +
				"  | Col A | Col B |\n" +
				"  | --- | --- |\n" +
				"  | 1 | 2 |\n" +
				"- [ ] Task with quote\n\n" +
				"  > Quoted note\n" +
				"- [ ] Task with heading\n\n" +
				"  ### Task Section\n",
		},
		{
			name: "task_list_code_then_followup_paragraph_and_callout",
			md: "- [ ] First step:\n\n" +
				"  ```go\n" +
				"  x := 1\n\n" +
				"  y := 2\n" +
				"  ```\n\n" +
				"  Follow-up paragraph.\n\n" +
				"- [x] Second step with callout:\n\n" +
				"  > [!warning] Caution\n" +
				"  > Check before proceeding.\n",
		},

		// --- Loose and tight lists ---
		{
			name: "tight_list_with_code",
			md: "- Run command\n" +
				"  ```bash\n" +
				"  echo hi\n" +
				"  ```\n" +
				"- Done\n",
		},
		{
			name: "tight_list_with_heading",
			md: "- Intro\n" +
				"  ### Tight Sub\n" +
				"- Outro\n",
		},
		{
			name: "loose_list_with_table",
			md: "- First item\n\n" +
				"  | A | B |\n" +
				"  | --- | --- |\n" +
				"  | 1 | 2 |\n\n" +
				"- Second item\n",
		},
		{
			name: "loose_list_with_multiple_paragraphs",
			md: "- Alpha para 1\n\n" +
				"  Alpha para 2\n\n" +
				"- Beta para 1\n\n" +
				"  Beta para 2\n",
		},

		// --- Tables ---
		{
			name: "table_empty_header_and_empty_cells",
			md: "|  |  |\n" +
				"| --- | --- |\n" +
				"| value |  |\n" +
				"|  | other |\n",
		},
		{
			name: "table_header_only",
			md: "| Only A | Only B |\n" +
				"| --- | --- |\n",
		},
		{
			name: "table_links_inline_code_br_escaped_pipes",
			md: "| Item | Details | Notes |\n" +
				"| --- | --- | --- |\n" +
				"| [Docs](https://example.org/docs) | `a \\| b` | line1<br>line2 |\n" +
				"| [Spec](attachment:spec%201.pdf) | **bold** and *italic* | left \\| right |\n" +
				"| [API Guide](https://wiki.example.com/display/DEV/API+Guide) | ~~old~~ | plain |\n",
		},

		// --- Code blocks across top-level, lists, blockquotes, and callouts ---
		{
			name: "code_blocks_top_level_edge_cases",
			md: "```\n```\n\n" +
				"```go\n```\n\n" +
				"```text\n" +
				"line 1\n\n" +
				"line 2\n\n\n" +
				"nbsp\u00a0here\n" +
				"# hash\n" +
				"| pipe |\n" +
				"> quote\n" +
				"- dash\n" +
				"1. numbered\n" +
				"```\n\n" +
				"````markdown\n" +
				"```go\n" +
				"fmt.Println(1)\n" +
				"```\n" +
				"````\n",
		},
		{
			name: "code_blocks_inside_lists_edge_cases",
			md: "- Empty code:\n\n" +
				"  ```\n" +
				"  ```\n\n" +
				"- Multiline blanks, NBSP, and markers:\n\n" +
				"  ```\n" +
				"  a\n\n" +
				"  b\n\n\n" +
				"  x\u00a0y\n" +
				"  # heading\n" +
				"  | col |\n" +
				"  > gt\n" +
				"  - item\n" +
				"  1. ord\n" +
				"  ```\n\n" +
				"1. Four-backtick fence in ordered list:\n\n" +
				"   ````\n" +
				"   ```\n" +
				"   inner\n" +
				"   ```\n" +
				"   ````\n",
		},
		{
			name: "code_blocks_inside_blockquotes_edge_cases",
			md: "> Empty code in quote:\n" +
				">\n" +
				"> ```\n" +
				"> ```\n" +
				">\n" +
				"> Multiline blanks, NBSP, and markers:\n" +
				">\n" +
				"> ```\n" +
				"> a\n" +
				">\n" +
				"> b\n" +
				">\n" +
				">\n" +
				"> x\u00a0y\n" +
				"> # h\n" +
				"> | p |\n" +
				"> > q\n" +
				"> - d\n" +
				"> 1. n\n" +
				"> ```\n" +
				">\n" +
				"> ````\n" +
				"> ```\n" +
				"> fenced\n" +
				"> ```\n" +
				"> ````\n",
		},
		{
			name: "code_blocks_inside_callouts_edge_cases",
			md: "> [!info] Empty code\n" +
				"> ```\n" +
				"> ```\n\n" +
				"> [!warning] Complex code\n" +
				"> ```\n" +
				"> first\n" +
				">\n" +
				"> second\n" +
				">\n" +
				">\n" +
				"> nbsp\u00a0val\n" +
				"> # comment\n" +
				"> | table |\n" +
				"> > quote\n" +
				"> - dash\n" +
				"> 1. one\n" +
				"> ```\n\n" +
				"> [!expand] Nested backticks\n" +
				"> ````\n" +
				"> ```\n" +
				"> inner\n" +
				"> ```\n" +
				"> ````\n",
		},

		// --- Links, images, and user mentions ---
		{
			name: "external_and_jira_links",
			md:   "Visit [Example Portal](https://example.org/guide?tab=1) and [PROJ-123](https://jira.example.com/browse/PROJ-123).\n",
		},
		{
			name: "confluence_page_links_variants",
			md: "- Spaces: [API Guide](https://wiki.example.com/display/DEV/API+Guide)\n" +
				"- Cyrillic encoded: [Руководство](https://wiki.example.com/display/DEV/%D0%A0%D1%83%D0%BA%D0%BE%D0%B2%D0%BE%D0%B4%D1%81%D1%82%D0%B2%D0%BE)\n" +
				"- Cyrillic raw: [Руководство](https://wiki.example.com/display/DEV/Руководство)\n" +
				"- Parentheses encoded: [Release Plan (v2)](https://wiki.example.com/display/DEV/Release+Plan+%28v2%29)\n" +
				"- Parentheses raw: [Release Plan (v2)](https://wiki.example.com/display/DEV/Release+Plan+(v2))\n" +
				"- Custom label: [Read API docs](https://wiki.example.com/display/DEV/API+Guide)\n" +
				"- Rich bold label: [**API Guide**](https://wiki.example.com/display/DEV/API+Guide)\n",
		},
		{
			name: "attachment_links_variants",
			md: "- Plain: [report.pdf](attachment:report.pdf)\n" +
				"- Cyrillic: [файл.pdf](attachment:файл.pdf)\n" +
				"- Space encoded: [spec 1.pdf](attachment:spec%201.pdf)\n" +
				"- Underscore filename: [\\_draft\\_.pdf](attachment:_draft_.pdf)\n" +
				"- Underscore rich label: [_draft_.pdf](attachment:_draft_.pdf)\n" +
				"- NBSP filename space label: [a b.pdf](attachment:a%C2%A0b.pdf)\n" +
				"- NBSP filename nbsp label: [a\u00a0b.pdf](attachment:a%C2%A0b.pdf)\n" +
				"- Special chars: [100% #1? (v2).pdf](attachment:100%25%20%231%3F%20%28v2%29.pdf)\n" +
				"- Custom label: [Download Report](attachment:report.pdf)\n" +
				"- Rich label: [**Quarterly** report](attachment:report.pdf)\n" +
				"- Legacy download URL: [legacy.pdf](https://wiki.example.com/download/attachments/123456/legacy.pdf)\n",
		},
		{
			name: "attachment_links_and_images_without_base_url_or_page_id",
			md: "See [report.pdf](attachment:report.pdf), [файл.pdf](attachment:файл.pdf), " +
				"[spec 1.pdf](attachment:spec%201.pdf), [\\_draft\\_.pdf](attachment:_draft_.pdf), " +
				"[**Bold** file](attachment:report.pdf).\n\n" +
				"![Architecture](attachment:arch.png)\n\n" +
				"![a\\]b](attachment:arch.png)\n\n" +
				"![Diagram](diagram.png)\n",
			toMDOpts:      &StorageToMarkdownOptions{},
			toStorageOpts: &MarkdownToStorageOptions{},
		},
		{
			name: "images_attachment_bare_remote_and_escaped_alt",
			md: "![Architecture](attachment:arch.png)\n\n" +
				"![a\\]b](attachment:arch.png)\n\n" +
				"![Diagram](diagram.png)\n\n" +
				"![Remote Logo](https://cdn.example.com/logo.png)\n\n" +
				"![a\\]b\\\\c](https://cdn.example.com/logo.png)\n",
		},
		{
			name: "ordered_list_ten_plus_items_with_code_and_yaml_indent",
			md: "1. First with YAML:\n\n" +
				"   ```yaml\n" +
				"   root:\n" +
				"     child:\n" +
				"       - a\n" +
				"       - b\n" +
				"   ```\n\n" +
				"2. Two\n" +
				"3. Three\n" +
				"4. Four\n" +
				"5. Five\n" +
				"6. Six\n" +
				"7. Seven\n" +
				"8. Eight\n" +
				"9. Nine\n" +
				"10. Tenth with code and CDATA marker:\n\n" +
				"    ```xml\n" +
				"    <tag><![CDATA[val]]></tag>\n" +
				"    ```\n",
		},
		{
			name: "list_item_starting_directly_with_block_children",
			md: "- ```go\n" +
				"  x := 1\n" +
				"  y := 2\n" +
				"  ```\n" +
				"- > Quoted directly\n" +
				"- > [!info] Direct callout\n" +
				"  > Body text.\n",
		},
		{
			name: "nested_callout_and_blockquote_inside_callout",
			md: "> [!info] Outer\n" +
				"> > Plain quote inside callout\n\n" +
				"> [!expand] Outer expand\n" +
				"> > [!warning] Inner warning\n" +
				"> > Nested callout body.\n",
		},
		{
			name: "task_list_formatted_head_and_nested_table_in_deep_list",
			md: "- [x] **Bold** and `code` task\n" +
				"- [ ] *Italic* and ~~strike~~ task\n\n" +
				"- Level 1\n" +
				"  - Level 2 with table:\n\n" +
				"    | K | V |\n" +
				"    | --- | --- |\n" +
				"    | a | 1 |\n",
		},
		{
			name: "user_mentions",
			md:   "Assigned to [@Ivan Petrov](user:ipetrov) and fallback [@user](user:key:uk-999).\n",
		},
		{
			name: "blockquote_inline_markup_callout_markers",
			md: "> `[!warning]` literal\n\n" +
				"> **[!note]** text\n\n" +
				"> [!note](https://example.com)\n\n" +
				"> [[!note]](https://example.com)\n",
		},
		{
			name: "task_list_with_nested_ol_start_non_one",
			md: "- [ ] Parent\n\n" +
				"  2. Child\n" +
				"  3. Next\n" +
				"- [x] Zero start\n\n" +
				"  0. Zero\n" +
				"- [ ] Compact\n" +
				"  1. One\n" +
				"- [ ] Bullet\n" +
				"  - Sub\n",
		},
		{
			name: "callout_titles_with_markdown_delimiters_entities_and_autolinks",
			md: "> [!info] Step 1: a\\\\b \\*c\\*\n" +
				"> Body 1\n\n" +
				"> [!tip] Run \\`cmd\\` and \\~\\~old\\~\\~\n" +
				"> Body 2\n\n" +
				"> [!note] A \\&copy; B\n" +
				"> Body 3\n\n" +
				"> [!warning] See \\<https://example.com\\>\n" +
				"> Body 4\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mdOpts := toMDOpts
			if tc.toMDOpts != nil {
				mdOpts = *tc.toMDOpts
			}
			storageOpts := toStorageOpts
			if tc.toStorageOpts != nil {
				storageOpts = *tc.toStorageOpts
			}

			storage, err := MarkdownToStorage(tc.md, storageOpts)
			if err != nil {
				t.Fatalf("MarkdownToStorage failed: %v", err)
			}
			if err := ValidateStorage(storage); err != nil {
				t.Fatalf("ValidateStorage(generated) failed: %v\nstorage: %s", err, storage)
			}

			normalized := simulateConfluenceNormalization(storage)
			if err := ValidateStorage(normalized); err != nil {
				t.Fatalf("ValidateStorage(normalized) failed: %v\nnormalized: %s", err, normalized)
			}

			ed, err := CheckMarkdownEditable(normalized, mdOpts, storageOpts)
			if err != nil {
				t.Fatalf("CheckMarkdownEditable failed: %v\nnormalized: %s", err, normalized)
			}
			if !ed.Editable || ed.FirstDiff != nil {
				exportedMD, _ := StorageToMarkdown(normalized, mdOpts)
				rtStorage, _ := MarkdownToStorage(exportedMD, storageOpts)
				t.Fatalf("round-trip failed: Editable=%v Reasons=%v FirstDiff=%+v\n--- input md ---\n%s\n--- normalized storage ---\n%s\n--- exported md ---\n%s\n--- rt storage ---\n%s",
					ed.Editable, ed.Reasons, ed.FirstDiff, tc.md, normalized, exportedMD, rtStorage)
			}
		})
	}
}

func TestStorageDirectMultilineIndentation(t *testing.T) {
	toMDOpts := StorageToMarkdownOptions{
		BaseURL:  "https://wiki.example.com",
		SpaceKey: "DEV",
		PageID:   "123456",
	}
	toStorageOpts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}

	t.Run("noformat_inside_ul_and_ol_li", func(t *testing.T) {
		xml := `<ul><li><p>Log output:</p>` +
			`<ac:structured-macro ac:name="noformat"><ac:plain-text-body><![CDATA[line 1` + "\n\n" + `# still code` + "\n" + `line 3]]></ac:plain-text-body></ac:structured-macro>` +
			`</li><li><p>Next</p></li></ul>` +
			`<ol><li><p>Ordered noformat:</p>` +
			`<ac:structured-macro ac:name="noformat"><ac:plain-text-body><![CDATA[alpha` + "\n" + `beta]]></ac:plain-text-body></ac:structured-macro>` +
			`</li></ol>`

		md, err := StorageToMarkdown(xml, toMDOpts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}

		wantUL := "- Log output:\n\n" +
			"  ```\n" +
			"  line 1\n" +
			"  \n" +
			"  # still code\n" +
			"  line 3\n" +
			"  ```"
		wantOL := "1. Ordered noformat:\n\n" +
			"   ```\n" +
			"   alpha\n" +
			"   beta\n" +
			"   ```"
		if !strings.Contains(md, wantUL) {
			t.Errorf("unordered list noformat indentation mismatch\n--- got ---\n%q\n--- want substring ---\n%q", md, wantUL)
		}
		if !strings.Contains(md, wantOL) {
			t.Errorf("ordered list noformat indentation mismatch\n--- got ---\n%q\n--- want substring ---\n%q", md, wantOL)
		}

		// Verify noformat remains intentionally lossy vs code on round-trip.
		ed, err := CheckMarkdownEditable(xml, toMDOpts, toStorageOpts)
		if err != nil {
			t.Fatalf("CheckMarkdownEditable: %v", err)
		}
		if ed.Editable {
			t.Fatalf("expected noformat to remain non-editable on round-trip, got Editable=true")
		}
		if !strings.Contains(strings.Join(ed.Reasons, ", "), "noformat") {
			t.Errorf("expected noformat reason, got %v", ed.Reasons)
		}
	})

	t.Run("pre_inside_ul_and_ol_li", func(t *testing.T) {
		xml := `<ul><li><p>Pre block:</p><pre>first` + "\n\n" + `# comment` + "\n" + `last</pre></li><li><p>After</p></li></ul>` +
			`<ol><li><p>Ordered pre:</p><pre>one` + "\n" + `two</pre></li></ol>`

		md, err := StorageToMarkdown(xml, toMDOpts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}

		wantUL := "- Pre block:\n\n" +
			"  ```\n" +
			"  first\n" +
			"  \n" +
			"  # comment\n" +
			"  last\n" +
			"  ```"
		wantOL := "1. Ordered pre:\n\n" +
			"   ```\n" +
			"   one\n" +
			"   two\n" +
			"   ```"
		if !strings.Contains(md, wantUL) {
			t.Errorf("unordered list <pre> indentation mismatch\n--- got ---\n%q\n--- want substring ---\n%q", md, wantUL)
		}
		if !strings.Contains(md, wantOL) {
			t.Errorf("ordered list <pre> indentation mismatch\n--- got ---\n%q\n--- want substring ---\n%q", md, wantOL)
		}
	})

	t.Run("multiline_code_inside_th_and_td", func(t *testing.T) {
		xml := `<table><tbody>` +
			`<tr>` +
			`<th><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[hdr1` + "\n" + `hdr2]]></ac:plain-text-body></ac:structured-macro></th>` +
			`<th>Description</th>` +
			`</tr>` +
			`<tr>` +
			`<td><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[a := 1` + "\n\n" + `b := 2]]></ac:plain-text-body></ac:structured-macro></td>` +
			`<td><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x` + "\n" + `y]]></ac:plain-text-body></ac:structured-macro></td>` +
			`</tr>` +
			`</tbody></table>`

		md, err := StorageToMarkdown(xml, toMDOpts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}

		lines := strings.Split(md, "\n")
		if len(lines) != 3 {
			t.Fatalf("expected single 3-line GFM table (header, sep, body), got %d lines:\n%s", len(lines), md)
		}
		for i, ln := range lines {
			if !strings.HasPrefix(ln, "|") || !strings.HasSuffix(ln, "|") {
				t.Errorf("table line %d is not a valid GFM row: %q", i, ln)
			}
		}
		if !strings.Contains(lines[0], "hdr1<br>hdr2") {
			t.Errorf("header cell multiline code not collapsed with <br>: %q", lines[0])
		}
		if !strings.Contains(lines[2], "a := 1<br><br>b := 2") {
			t.Errorf("body cell multiline go code not collapsed with <br>: %q", lines[2])
		}
		if !strings.Contains(lines[2], "x<br>y") {
			t.Errorf("second body cell multiline code not collapsed with <br>: %q", lines[2])
		}
	})
}
