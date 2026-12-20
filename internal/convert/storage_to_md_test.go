package convert

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorageToMarkdownGoldenTable(t *testing.T) {
	opts := StorageToMarkdownOptions{
		BaseURL:     "https://wiki.example.com",
		JiraBaseURL: "https://jira.example.com",
		SpaceKey:    "DEV",
		PageID:      "123456",
		ResolveUser: func(userKey, username string) (string, string, bool) {
			if userKey == "userkey-1" || username == "ipetrov" {
				return "Ivan Petrov", "ipetrov", true
			}
			return "", "", false
		},
	}

	cases := []struct {
		name      string
		xml       string
		wantParts []string
		forbid    []string
	}{
		{
			name:      "basic_formatting_and_strip",
			xml:       `<h1>Title</h1><p><strong>bold</strong> <em>ital</em> <del>del</del> <span style="text-decoration: line-through;">s2</span> <span style="color: red;">plain</span> <u>under</u> <sup>2</sup> <code>x</code></p><hr/><p>line1<br/>line2</p>`,
			wantParts: []string{"# Title", "**bold**", "*ital*", "~~del~~", "~~s2~~", "plain", "under", "2", "`x`", "---"},
			forbid:    []string{"<span", "<u", "<sup", "color:"},
		},
		{
			name:      "relative_link_and_lists_and_tasks",
			xml:       `<p><a href="/display/DEV/Home">Home</a></p><ul><li>one<ul><li>nested</li></ul></li></ul><ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>Done</ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Todo</ac:task-body></ac:task></ac:task-list>`,
			wantParts: []string{"[Home](https://wiki.example.com/display/DEV/Home)", "- one", "- nested", "- [x] Done", "- [ ] Todo"},
		},
		{
			name:      "table_spans_br_lists_pipe_nested",
			xml:       `<table><tbody><tr><th>Col A</th><th>Col B</th><th>Col C</th></tr><tr><td colspan="2"><p>P1</p><p>P2 | pipe</p></td><td rowspan="2"><ul><li>item1</li><li>item2</li></ul></td></tr><tr><td><table><tr><td>in1</td></tr><tr><td>in2</td></tr></table></td><td>cell</td></tr></tbody></table>`,
			wantParts: []string{"| Col A | Col B | Col C |", `P1<br>P2 \| pipe`, "• item1<br>• item2", "[table: 2 rows]"},
			forbid:    []string{"<table", "<tr", "<td"},
		},
		{
			name: "code_noformat_panels_expand_status_jira",
			xml: `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:parameter ac:name="title">main.go</ac:parameter><ac:plain-text-body><![CDATA[fmt.Println("hi")]]></ac:plain-text-body></ac:structured-macro>` +
				`<ac:structured-macro ac:name="noformat"><ac:plain-text-body><![CDATA[raw > text]]></ac:plain-text-body></ac:structured-macro>` +
				`<ac:structured-macro ac:name="warning"><ac:parameter ac:name="title">Watch out</ac:parameter><ac:rich-text-body><p>Careful now.</p></ac:rich-text-body></ac:structured-macro>` +
				`<ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">Details</ac:parameter><ac:rich-text-body><p>Hidden body.</p></ac:rich-text-body></ac:structured-macro>` +
				`<p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">READY</ac:parameter></ac:structured-macro> ` +
				`<ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">PROJ-42</ac:parameter></ac:structured-macro> ` +
				`<ac:structured-macro ac:name="jira"><ac:parameter ac:name="jqlQuery">project = PROJ</ac:parameter></ac:structured-macro></p>`,
			wantParts: []string{
				"**main.go**",
				"```go\nfmt.Println(\"hi\")\n```",
				"```\nraw > text\n```",
				"> [!warning] Watch out",
				"> Careful now.",
				"> [!expand] Details",
				"> Hidden body.",
				"[READY]",
				"[PROJ-42](https://jira.example.com/browse/PROJ-42)",
				"[Jira query: project = PROJ]",
			},
		},
		{
			name: "dynamic_anchor_excerpt_include_diagram_unknown",
			xml: `<ac:structured-macro ac:name="toc"/><ac:structured-macro ac:name="anchor"><ac:parameter ac:name="">top</ac:parameter></ac:structured-macro><ac:placeholder>Type here</ac:placeholder>` +
				`<ac:structured-macro ac:name="excerpt"><ac:rich-text-body><p>Keep me</p></ac:rich-text-body></ac:structured-macro>` +
				`<ac:structured-macro ac:name="include"><ac:parameter ac:name=""><ac:link><ri:page ri:content-title="Shared Doc"/></ac:link></ac:parameter></ac:structured-macro>` +
				`<ac:structured-macro ac:name="drawio"><ac:parameter ac:name="diagramName">arch.drawio</ac:parameter></ac:structured-macro>` +
				`<ac:structured-macro ac:name="custom-widget"><ac:parameter ac:name="url">https://example.org</ac:parameter></ac:structured-macro>`,
			wantParts: []string{
				"*[toc]*",
				"Keep me",
				"*[include: Shared Doc]*",
				"*[diagram drawio: arch.drawio]*",
				"*[macro custom-widget: https://example.org]*",
			},
			forbid: []string{"Type here", "top"},
		},
		{
			name: "links_images_emoticon_time_comment_layout",
			xml: `<ac:layout><ac:layout-section><ac:layout-cell><p>` +
				`<ac:link><ri:user ri:userkey="userkey-1"/></ac:link> ` +
				`<ac:link><ri:user ri:userkey="unknown-key"/></ac:link> ` +
				`<ac:link><ri:page ri:content-title="API Guide"/></ac:link> ` +
				`<ac:link><ri:attachment ri:filename="spec 1.pdf"/></ac:link>` +
				`</p></ac:layout-cell><ac:layout-cell><p>` +
				`<ac:image ac:alt="Diagram"><ri:attachment ri:filename="arch.png"/></ac:image> ` +
				`<ac:image><ri:url ri:value="https://cdn.example.com/logo.png"/></ac:image> ` +
				`<ac:emoticon ac:name="tick"/> <ac:emoticon ac:name="custom-emoji"/> ` +
				`<time datetime="2026-12-01"/> <ac:inline-comment-marker ac:ref="r1">noted</ac:inline-comment-marker>` +
				`</p></ac:layout-cell></ac:layout-section></ac:layout>`,
			wantParts: []string{
				"[@Ivan Petrov](user:ipetrov)",
				"[@user](user:key:unknown-key)",
				"[API Guide](https://wiki.example.com/display/DEV/API+Guide)",
				"[spec 1.pdf](attachment:spec%201.pdf)",
				"![Diagram](attachment:arch.png)",
				"![](https://cdn.example.com/logo.png)",
				"✅",
				":custom-emoji:",
				"2026-12-01",
				"noted",
			},
		},
		{
			name: "multiline_code_macro_and_space_link",
			xml: `<p><ac:link><ri:space ri:space-key="DOCS"/></ac:link> — documentation</p>` +
				`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">bash</ac:parameter>` +
				`<ac:plain-text-body><![CDATA[line1` + "\n" + `  line2` + "\n" + `line3]]></ac:plain-text-body></ac:structured-macro>`,
			wantParts: []string{
				"[DOCS](https://wiki.example.com/display/DOCS) — documentation",
				"```bash\nline1\n  line2\nline3\n```",
			},
		},
		{
			name:      "empty_storage",
			xml:       `   `,
			wantParts: []string{""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StorageToMarkdown(tc.xml, opts)
			if err != nil {
				t.Fatalf("StorageToMarkdown: %v", err)
			}
			if tc.name == "empty_storage" && got != "" {
				t.Fatalf("empty storage got %q, want empty", got)
			}
			for _, want := range tc.wantParts {
				if want != "" && !strings.Contains(got, want) {
					t.Errorf("output missing %q\n--- got ---\n%s", want, got)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(got, bad) {
					t.Errorf("output contains forbidden %q\n--- got ---\n%s", bad, got)
				}
			}
		})
	}

	// Golden file pair check.
	xmlBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "convert", "page_sample.xml"))
	if err != nil {
		t.Fatalf("read golden xml: %v", err)
	}
	wantMD, err := os.ReadFile(filepath.Join("..", "..", "testdata", "convert", "page_sample.md"))
	if err != nil {
		t.Fatalf("read golden md: %v", err)
	}
	gotMD, err := StorageToMarkdown(string(xmlBytes), opts)
	if err != nil {
		t.Fatalf("StorageToMarkdown golden: %v", err)
	}
	if strings.TrimSpace(gotMD) != strings.TrimSpace(string(wantMD)) {
		t.Fatalf("golden mismatch:\n--- got ---\n%s\n--- want ---\n%s", gotMD, string(wantMD))
	}
}

func TestStorageToMarkdownExactGoldenCases(t *testing.T) {
	opts := StorageToMarkdownOptions{
		BaseURL:     "https://wiki.example.com",
		JiraBaseURL: "https://jira.example.com",
		SpaceKey:    "DEV",
		PageID:      "123456",
	}
	cases := []struct {
		name string
		xml  string
		want string
	}{
		{
			name: "inline_status_in_paragraph",
			xml:  `<p>Status: <ac:structured-macro ac:name="status"><ac:parameter ac:name="title">DONE</ac:parameter></ac:structured-macro> and more text</p>`,
			want: "Status: [DONE] and more text",
		},
		{
			name: "inline_jira_in_paragraph",
			xml:  `<p>See <ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">PROJ-1</ac:parameter></ac:structured-macro> for details</p>`,
			want: "See [PROJ-1](https://jira.example.com/browse/PROJ-1) for details",
		},
		{
			name: "inline_status_in_heading",
			xml:  `<h2>Release <ac:structured-macro ac:name="status"><ac:parameter ac:name="title">GA</ac:parameter></ac:structured-macro></h2>`,
			want: "## Release [GA]",
		},
		{
			name: "code_preserves_blank_lines_and_nbsp",
			xml:  "<p>Outside\u00a0space</p><ac:structured-macro ac:name=\"code\"><ac:parameter ac:name=\"language\">python</ac:parameter><ac:plain-text-body><![CDATA[def a():\n    return \"a\u00a0b\"\n\n\ndef b():\n    pass]]></ac:plain-text-body></ac:structured-macro>",
			want: "Outside space\n\n```python\ndef a():\n    return \"a\u00a0b\"\n\n\ndef b():\n    pass\n```",
		},
		{
			name: "pre_block",
			xml:  "<pre>raw\n  indented</pre>",
			want: "```\nraw\n  indented\n```",
		},
		{
			name: "blockquote",
			xml:  `<blockquote><p>Quoted text</p></blockquote>`,
			want: "> Quoted text",
		},
		{
			name: "ordered_list",
			xml:  `<ol><li>first</li><li>second</li></ol>`,
			want: "1. first\n2. second",
		},
		{
			name: "headings_h2_to_h6",
			xml:  `<h2>H2</h2><h3>H3</h3><h4>H4</h4><h5>H5</h5><h6>H6</h6>`,
			want: "## H2\n\n### H3\n\n#### H4\n\n##### H5\n\n###### H6",
		},
		{
			name: "task_with_nested_list",
			xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Do <strong>this</strong><ul><li>sub</li></ul></ac:task-body></ac:task></ac:task-list>`,
			want: "- [ ] Do **this**\n  - sub",
		},
		{
			name: "panel_with_code_collapses_empty_quote_lines",
			xml:  `<ac:structured-macro ac:name="panel"><ac:parameter ac:name="title">Example</ac:parameter><ac:rich-text-body><p>Intro</p><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[fmt.Println("hi")]]></ac:plain-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro>`,
			want: "> [!panel] Example\n> Intro\n>\n> ```go\n> fmt.Println(\"hi\")\n> ```",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StorageToMarkdown(tc.xml, opts)
			if err != nil {
				t.Fatalf("StorageToMarkdown: %v", err)
			}
			if got != tc.want {
				t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
			}
		})
	}
}

func TestStorageToMarkdownMultilineContainers(t *testing.T) {
	opts := StorageToMarkdownOptions{
		BaseURL:     "https://wiki.example.com",
		JiraBaseURL: "https://jira.example.com",
		SpaceKey:    "DEV",
		PageID:      "123456",
	}

	t.Run("ordered_list_code_macro_and_heading", func(t *testing.T) {
		xml := `<ol><li><p>Run script:</p><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">py</ac:parameter><ac:plain-text-body><![CDATA[a = 1
b = 2
c = 3]]></ac:plain-text-body></ac:structured-macro><h3>Result</h3></li></ol>`
		want := "1. Run script:\n\n   ```py\n   a = 1\n   b = 2\n   c = 3\n   ```\n\n   ### Result"
		got, err := StorageToMarkdown(xml, opts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}
		if got != want {
			t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, want)
		}
	})

	t.Run("ordered_list_noformat_and_pre", func(t *testing.T) {
		xml := `<ol><li><p>Noformat:</p><ac:structured-macro ac:name="noformat"><ac:plain-text-body><![CDATA[x = 1
y = 2]]></ac:plain-text-body></ac:structured-macro></li><li><p>Pre:</p><pre>p1
p2</pre></li></ol>`
		want := "1. Noformat:\n\n   ```\n   x = 1\n   y = 2\n   ```\n2. Pre:\n\n   ```\n   p1\n   p2\n   ```"
		got, err := StorageToMarkdown(xml, opts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}
		if got != want {
			t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, want)
		}
	})

	t.Run("blockquote_multiline_code_with_blank_lines", func(t *testing.T) {
		xml := `<blockquote><p>Example:</p><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[a

b]]></ac:plain-text-body></ac:structured-macro></blockquote>`
		want := "> Example:\n>\n> ```go\n> a\n>\n> b\n> ```"
		got, err := StorageToMarkdown(xml, opts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}
		if got != want {
			t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, want)
		}
	})

	t.Run("blockquote_escaped_block_start_markers", func(t *testing.T) {
		cases := []struct {
			name string
			xml  string
			want string
		}{
			{"atx_header", `<blockquote><p># literal</p></blockquote>`, `> \# literal`},
			{"unordered_list", `<blockquote><p>- item</p></blockquote>`, `> \- item`},
			{"ordered_list", `<blockquote><p>1. num</p></blockquote>`, `> 1\. num`},
			{"nested_quote", `<blockquote><p>&gt; q</p></blockquote>`, `> &gt; q`},
			{"divider", `<blockquote><p>---</p></blockquote>`, `> \---`},
			{"tilde_fence", `<blockquote><p>~~~</p></blockquote>`, `> \~~~`},
			{"callout_literal", `<blockquote><p>[!note] Literal</p></blockquote>`, `> \[!note] Literal`},
			{"br_hard_break", `<blockquote><p>Line 1<br/>Line 2</p></blockquote>`, "> Line 1  \n> Line 2"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := StorageToMarkdown(tc.xml, opts)
				if err != nil {
					t.Fatalf("StorageToMarkdown: %v", err)
				}
				if got != tc.want {
					t.Fatalf("markdown mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
				}
				rt, err := MarkdownToStorage(got, MarkdownToStorageOptions{BaseURL: opts.BaseURL, PageID: opts.PageID})
				if err != nil {
					t.Fatalf("MarkdownToStorage: %v", err)
				}
				if rt != tc.xml {
					t.Fatalf("round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", rt, tc.xml)
				}
			})
		}
		// Unescaped [!note] emitted directly by an inline macro inside a blockquote must still be escaped.
		t.Run("unescaped_callout_header_guard", func(t *testing.T) {
			xml := `<blockquote><p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">!note</ac:parameter></ac:structured-macro> Literal</p></blockquote>`
			got, err := StorageToMarkdown(xml, opts)
			if err != nil {
				t.Fatalf("StorageToMarkdown: %v", err)
			}
			want := `> \[!note] Literal`
			if got != want {
				t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, want)
			}
		})
	})

	t.Run("callout_first_child_hr_and_ol_start_2", func(t *testing.T) {
		cases := []struct {
			name string
			xml  string
			want string
		}{
			{
				name: "hr",
				xml:  `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Title</ac:parameter><ac:rich-text-body><hr/></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!info] Title\n>\n> ---",
			},
			{
				name: "ol_start_2",
				xml:  `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Title</ac:parameter><ac:rich-text-body><ol start="2"><li>Two</li></ol></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!info] Title\n>\n> 2. Two",
			},
			{
				name: "setext_equals_paragraph",
				xml:  `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Title</ac:parameter><ac:rich-text-body><p>===</p></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!info] Title\n>\n> ===",
			},
			{
				name: "escaped_block_start_in_callout",
				xml:  `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Title</ac:parameter><ac:rich-text-body><p># literal</p><p>- item</p></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!info] Title\n> \\# literal\n>\n> \\- item",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := StorageToMarkdown(tc.xml, opts)
				if err != nil {
					t.Fatalf("StorageToMarkdown: %v", err)
				}
				if got != tc.want {
					t.Fatalf("markdown mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
				}
				rt, err := MarkdownToStorage(got, MarkdownToStorageOptions{BaseURL: opts.BaseURL, PageID: opts.PageID})
				if err != nil {
					t.Fatalf("MarkdownToStorage: %v", err)
				}
				if rt != tc.xml {
					t.Fatalf("round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", rt, tc.xml)
				}
			})
		}
	})

	t.Run("callout_title_escapes_markdown_delimiters", func(t *testing.T) {
		cases := []struct {
			name string
			xml  string
			want string
		}{
			{
				name: "backslash_and_paired_emphasis",
				xml:  `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Step 1: a\b *c*</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!info] Step 1: a\\\\b \\*c\\*\n> Body",
			},
			{
				name: "backticks_and_strikethrough",
				xml:  "<ac:structured-macro ac:name=\"tip\"><ac:parameter ac:name=\"title\">Run `cmd` and ~~old~~</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro>",
				want: "> [!tip] Run \\`cmd\\` and \\~\\~old\\~\\~\n> Body",
			},
			{
				name: "html_entity",
				xml:  `<ac:structured-macro ac:name="note"><ac:parameter ac:name="title">A &amp;copy; B</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!note] A \\&copy; B\n> Body",
			},
			{
				name: "angle_bracket_url",
				xml:  `<ac:structured-macro ac:name="warning"><ac:parameter ac:name="title">See &lt;https://example.com&gt;</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro>`,
				want: "> [!warning] See \\<https://example.com\\>\n> Body",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := StorageToMarkdown(tc.xml, opts)
				if err != nil {
					t.Fatalf("StorageToMarkdown: %v", err)
				}
				if got != tc.want {
					t.Fatalf("markdown mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
				}
				rt, err := MarkdownToStorage(got, MarkdownToStorageOptions{BaseURL: opts.BaseURL, PageID: opts.PageID})
				if err != nil {
					t.Fatalf("MarkdownToStorage: %v", err)
				}
				if rt != tc.xml {
					t.Fatalf("round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", rt, tc.xml)
				}
			})
		}
	})

	t.Run("deeply_nested_ol_callout_ul_code_preserves_blank_lines_and_nbsp", func(t *testing.T) {
		xml := "<ol><li><p>Outer\u00a0text</p>" +
			`<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Tip</ac:parameter><ac:rich-text-body>` +
			"<ul><li><p>Inner\u00a0text</p>" +
			"<ac:structured-macro ac:name=\"code\"><ac:parameter ac:name=\"language\">txt</ac:parameter><ac:plain-text-body><![CDATA[line1\n\n\nline2\u00a0end]]></ac:plain-text-body></ac:structured-macro>" +
			`</li></ul></ac:rich-text-body></ac:structured-macro></li></ol>`
		got, err := StorageToMarkdown(xml, opts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}
		if !strings.Contains(got, "1. Outer text") {
			t.Fatalf("expected NBSP replaced outside code (Outer), got:\n%q", got)
		}
		if !strings.Contains(got, "   > - Inner text") {
			t.Fatalf("expected NBSP replaced outside code (Inner), got:\n%q", got)
		}
		if !strings.Contains(got, "   >   line2\u00a0end") {
			t.Fatalf("expected NBSP preserved inside deeply nested code block, got:\n%q", got)
		}
		want := "1. Outer text\n\n   > [!info] Tip\n   > - Inner text\n   >\n   >   ```txt\n   >   line1\n   >   \n   >   \n   >   line2\u00a0end\n   >   ```"
		if got != want {
			t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, want)
		}
		rt, err := MarkdownToStorage(got, MarkdownToStorageOptions{BaseURL: opts.BaseURL, PageID: opts.PageID})
		if err != nil {
			t.Fatalf("MarkdownToStorage: %v", err)
		}
		if !strings.Contains(rt, "line1\n\n\nline2\u00a0end") {
			t.Fatalf("expected round-tripped code to preserve double blank line and NBSP, got:\n%s", rt)
		}
	})

	t.Run("task_body_br_multiparagraph_and_blocks", func(t *testing.T) {
		cases := []struct {
			name string
			xml  string
			want string
		}{
			{
				name: "br_hard_break",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Line 1<br/>Line 2</ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Line 1  \n  Line 2",
			},
			{
				name: "multi_paragraph",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>` + "\n  " + `<p>A</p>` + "\n  " + `<p>B</p>` + "\n" + `</ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] A\n\n  B",
			},
			{
				name: "leading_text_plus_paragraph",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Para 1<p>Para 2</p></ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Para 1\n\n  Para 2",
			},
			{
				name: "empty_blockquote_between_paragraph_and_text",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>First</p><blockquote></blockquote>Second</ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] First\n\n  Second",
			},
			{
				name: "empty_paragraph_between_paragraph_and_text",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>First</p><p></p>Second</ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] First\n\n  Second",
			},
			{
				name: "nested_code_table_blockquote_heading",
				xml: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Check:</p>` +
					`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">sh</ac:parameter><ac:plain-text-body><![CDATA[cmd1` + "\n\n" + `cmd2]]></ac:plain-text-body></ac:structured-macro>` +
					`<table><tbody><tr><th>K</th><th>V</th></tr><tr><td>a</td><td>1</td></tr></tbody></table>` +
					`<blockquote><p># note</p></blockquote>` +
					`<h3>Sub</h3>` +
					`</ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Check:\n\n  ```sh\n  cmd1\n  \n  cmd2\n  ```\n\n  | K | V |\n  | --- | --- |\n  | a | 1 |\n\n  > \\# note\n\n  ### Sub",
			},
			{
				name: "nested_ol_start_2",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Parent</p><ol start="2"><li>Child</li></ol></ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Parent\n\n  2. Child",
			},
			{
				name: "nested_ol_start_0",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Parent</p><ol start="0"><li>Zero</li></ol></ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Parent\n\n  0. Zero",
			},
			{
				name: "nested_ol_start_1_and_omitted_compact",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Parent</p><ol start="1"><li>One</li></ol></ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Parent 2</p><ol><li>One</li></ol></ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Parent\n  1. One\n- [ ] Parent 2\n  1. One",
			},
			{
				name: "nested_task_list_compact",
				xml:  `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Parent</p><ac:task-list><ac:task><ac:task-id>2</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>Child</ac:task-body></ac:task></ac:task-list></ac:task-body></ac:task></ac:task-list>`,
				want: "- [ ] Parent\n  - [x] Child",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := StorageToMarkdown(tc.xml, opts)
				if err != nil {
					t.Fatalf("StorageToMarkdown: %v", err)
				}
				if got != tc.want {
					t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
				}
			})
		}
	})

	t.Run("table_cell_multiline_code_macro_single_row", func(t *testing.T) {
		xml := `<table><tbody><tr><th>Code</th><th>Desc</th></tr><tr><td><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[line1
line2]]></ac:plain-text-body></ac:structured-macro></td><td>ok</td></tr></tbody></table>`
		got, err := StorageToMarkdown(xml, opts)
		if err != nil {
			t.Fatalf("StorageToMarkdown: %v", err)
		}
		lines := strings.Split(got, "\n")
		if len(lines) != 3 {
			t.Fatalf("expected 3 GFM table lines (header, sep, 1 row), got %d:\n%s", len(lines), got)
		}
		wantRow := "| ```go<br>line1<br>line2<br>``` | ok |"
		if lines[2] != wantRow {
			t.Fatalf("row mismatch:\n--- got ---\n%q\n--- want ---\n%q", lines[2], wantRow)
		}
	})

	t.Run("empty_and_blank_edge_code_macros_in_li", func(t *testing.T) {
		cases := []struct {
			name string
			xml  string
			want string
		}{
			{
				name: "empty_code_in_li",
				xml:  `<ol><li><p>Empty:</p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[]]></ac:plain-text-body></ac:structured-macro></li></ol>`,
				want: "1. Empty:\n\n   ```\n   ```",
			},
			{
				name: "leading_blank_line_in_li",
				xml:  "<ol><li><p>Lead:</p><ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[\nline1]]></ac:plain-text-body></ac:structured-macro></li></ol>",
				want: "1. Lead:\n\n   ```\n   \n   line1\n   ```",
			},
			{
				name: "trailing_blank_lines_in_li",
				xml:  "<ol><li><p>Trail:</p><ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[line1\n\n]]></ac:plain-text-body></ac:structured-macro></li></ol>",
				want: "1. Trail:\n\n   ```\n   line1\n   ```",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := StorageToMarkdown(tc.xml, opts)
				if err != nil {
					t.Fatalf("StorageToMarkdown: %v", err)
				}
				if got != tc.want {
					t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
				}
			})
		}
	})

	t.Run("normalize_outside_fences_ignores_inner_markers", func(t *testing.T) {
		in := "1. Item\n   \n   ```\n   - ```\n   a\u00a0b\n   ```\n   \n> ```\n> > ```\n> c\u00a0d\n> ```\n\nOut\u00a0side"
		want := "1. Item\n\n   ```\n   - ```\n   a\u00a0b\n   ```\n\n> ```\n> > ```\n> c\u00a0d\n> ```\n\nOut side"
		if got := normalizeOutsideFences(in); got != want {
			t.Fatalf("normalizeOutsideFences mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, want)
		}
	})
}

func TestAttachmentSchemeStorageToMarkdown(t *testing.T) {
	optSets := []struct {
		name string
		opts StorageToMarkdownOptions
	}{
		{
			name: "empty_base_and_page_id",
			opts: StorageToMarkdownOptions{},
		},
		{
			name: "populated_base_and_page_id",
			opts: StorageToMarkdownOptions{
				BaseURL:  "https://wiki.example.com",
				SpaceKey: "DEV",
				PageID:   "123456",
			},
		},
	}

	cases := []struct {
		name string
		xml  string
		want string
	}{
		{
			name: "plain_attachment_link",
			xml:  `<p><ac:link><ri:attachment ri:filename="report.pdf"/></ac:link></p>`,
			want: `[report.pdf](attachment:report.pdf)`,
		},
		{
			name: "cyrillic_unencoded_dest_and_label",
			xml:  `<p><ac:link><ri:attachment ri:filename="файл.pdf"/><ac:plain-text-link-body><![CDATA[отчёт]]></ac:plain-text-link-body></ac:link></p>`,
			want: `[отчёт](attachment:файл.pdf)`,
		},
		{
			name: "space_in_filename",
			xml:  `<p><ac:link><ri:attachment ri:filename="spec 1.pdf"/></ac:link></p>`,
			want: `[spec 1.pdf](attachment:spec%201.pdf)`,
		},
		{
			name: "plain_filename_punctuation_escaped",
			xml:  `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/></ac:link></p>`,
			want: `[\_draft\_ (1).pdf](attachment:_draft_%20%281%29.pdf)`,
		},
		{
			name: "plain_body_punctuation_escaped",
			xml:  "<p><ac:link><ri:attachment ri:filename=\"doc.pdf\"/><ac:plain-text-link-body><![CDATA[a\\b [c] *d* _e_ `f` ~g~]]></ac:plain-text-link-body></ac:link></p>",
			want: `[a\\b \[c\] \*d\* \_e\_ ` + "\\`f\\`" + ` \~g\~](attachment:doc.pdf)`,
		},
		{
			name: "rich_link_body_not_double_escaped",
			xml:  `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/><ac:link-body><strong>_draft_ (1).pdf</strong></ac:link-body></ac:link></p>`,
			want: `[**\_draft_ (1).pdf**](attachment:_draft_%20%281%29.pdf)`,
		},
		{
			name: "rich_link_body_with_closing_bracket_escaped_by_commonmark",
			xml:  `<p><ac:link><ri:attachment ri:filename="doc.pdf"/><ac:link-body><strong>a]b</strong></ac:link-body></ac:link></p>`,
			want: `[**a\]b**](attachment:doc.pdf)`,
		},
		{
			name: "empty_rich_link_body_falls_back_and_escapes_filename",
			xml:  `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/><ac:link-body></ac:link-body></ac:link></p>`,
			want: `[\_draft\_ (1).pdf](attachment:_draft_%20%281%29.pdf)`,
		},
		{
			name: "nbsp_filename_percent_encoded",
			xml:  "<p><ac:link><ri:attachment ri:filename=\"a\u00a0b.pdf\"/></ac:link></p>",
			want: `[a b.pdf](attachment:a%C2%A0b.pdf)`,
		},
		{
			name: "attachment_image_basic",
			xml:  `<p><ac:image ac:alt="Diagram"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			want: `![Diagram](attachment:arch.png)`,
		},
		{
			name: "attachment_image_alt_escapes_bracket_and_backslash",
			xml:  `<p><ac:image ac:alt="a]b\c"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			want: `![a\]b\\c](attachment:arch.png)`,
		},
		{
			name: "attachment_image_with_spaces_and_parens",
			xml:  `<p><ac:image ac:alt="a]b"><ri:attachment ri:filename="arch (1).png"/></ac:image></p>`,
			want: `![a\]b](attachment:arch%20%281%29.png)`,
		},
		{
			name: "filename_with_entity_ampersand",
			xml:  `<p><ac:link><ri:attachment ri:filename="report&amp;copy;.pdf"/></ac:link></p>`,
			want: `[report\&copy;.pdf](attachment:report%26copy;.pdf)`,
		},
		{
			name: "plain_body_escapes_html_autolink_and_entity",
			xml:  `<p><ac:link><ri:attachment ri:filename="doc.pdf"/><ac:plain-text-link-body><![CDATA[<b>&copy; <https://example.com></b>]]></ac:plain-text-link-body></ac:link></p>`,
			want: `[\<b\>\&copy; \<https://example.com\>\</b\>](attachment:doc.pdf)`,
		},
		{
			name: "attachment_image_alt_escapes_html_autolink_and_entity",
			xml:  `<p><ac:image ac:alt="&lt;b&gt;&amp;copy; &lt;https://example.com&gt;&lt;/b&gt;"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			want: `![\<b\>\&copy; \<https://example.com\>\</b\>](attachment:arch.png)`,
		},
		{
			name: "url_image_alt_escapes_html_autolink_and_entity",
			xml:  `<p><ac:image ac:alt="&lt;b&gt;&amp;copy; &lt;https://example.com&gt;&lt;/b&gt;"><ri:url ri:value="https://cdn.example.com/logo.png"/></ac:image></p>`,
			want: `![\<b\>\&copy; \<https://example.com\>\</b\>](https://cdn.example.com/logo.png)`,
		},
	}

	for _, os := range optSets {
		t.Run(os.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					got, err := StorageToMarkdown(tc.xml, os.opts)
					if err != nil {
						t.Fatalf("StorageToMarkdown: %v", err)
					}
					if got != tc.want {
						t.Fatalf("mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, tc.want)
					}
				})
			}
		})
	}

	t.Run("encodeAttachmentDest_characters", func(t *testing.T) {
		destCases := []struct {
			in   string
			want string
		}{
			{"report.pdf", "attachment:report.pdf"},
			{"файл.pdf", "attachment:файл.pdf"},
			{"spec 1.pdf", "attachment:spec%201.pdf"},
			{"_draft_ (1).pdf", "attachment:_draft_%20%281%29.pdf"},
			{"a\u00a0b.pdf", "attachment:a%C2%A0b.pdf"},
			{"a\u3000b.pdf", "attachment:a%E3%80%80b.pdf"},
			{"100%done.pdf", "attachment:100%25done.pdf"},
			{"a\x00\x1f\x7f\u0080\u009fb.pdf", "attachment:a%00%1F%7F%C2%80%C2%9Fb.pdf"},
			{`a(b)c<d>e\f"g'h#i?j.pdf`, "attachment:a%28b%29c%3Cd%3Ee%5Cf%22g%27h%23i%3Fj.pdf"},
			{"report&copy;.pdf", "attachment:report%26copy;.pdf"},
		}
		for _, tc := range destCases {
			if got := encodeAttachmentDest(tc.in); got != tc.want {
				t.Errorf("encodeAttachmentDest(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})
}

func TestChooseFenceLinear(t *testing.T) {
	if got := chooseFence("plain text"); got != "```" {
		t.Fatalf("0 backticks = %q, want ```", got)
	}
	if got := chooseFence("a `` b"); got != "```" {
		t.Fatalf("2 backticks = %q, want ```", got)
	}
	if got := chooseFence("a ``` b"); got != "````" {
		t.Fatalf("3 backticks = %q, want ````", got)
	}
	huge := strings.Repeat("`", 200000)
	got := chooseFence(huge)
	if len(got) != 200001 {
		t.Fatalf("200000 backticks fence len = %d, want 200001", len(got))
	}
}

func TestRenderTableBoundsColumnsAndCells(t *testing.T) {
	opts := StorageToMarkdownOptions{BaseURL: "https://wiki.example.com", SpaceKey: "DEV", PageID: "1"}

	// 1. Wide table with repeated colspan="100" exceeding 200 columns caps at 200 columns + truncation notice.
	wideXML := `<table><tr><th colspan="100">A</th><th colspan="100">B</th><th colspan="100">C</th></tr><tr><td>1</td><td>2</td></tr></table>`
	gotWide, err := StorageToMarkdown(wideXML, opts)
	if err != nil {
		t.Fatalf("wide table convert: %v", err)
	}
	lines := strings.Split(gotWide, "\n")
	if len(lines) < 3 {
		t.Fatalf("unexpected wide table output:\n%s", gotWide)
	}
	// Header row has maxTableColumns+1 pipes.
	if cols := strings.Count(lines[0], "|") - 1; cols != maxTableColumns {
		t.Fatalf("wide table column count = %d, want %d", cols, maxTableColumns)
	}
	if !strings.Contains(gotWide, "*[table truncated: showing 2 of 2 rows, 200 of more columns]*") {
		t.Fatalf("expected column truncation line in output:\n%s", gotWide)
	}

	// 2. Table exceeding maxTableCells (5010 rows x 200 expanded cols = 1,002,000 cells) caps at 5000 rows.
	var sb strings.Builder
	sb.WriteString("<table>")
	row := `<tr><td colspan="100">x</td><td colspan="100">y</td></tr>`
	for i := 0; i < 5010; i++ {
		sb.WriteString(row)
	}
	sb.WriteString("</table>")

	gotBig, err := StorageToMarkdown(sb.String(), opts)
	if err != nil {
		t.Fatalf("big table convert: %v", err)
	}
	if !strings.Contains(gotBig, "*[table truncated: showing 5000 of 5010 rows, 200 of 200 columns]*") {
		t.Fatalf("expected row/cell truncation line; tail:\n%s", gotBig[max(0, len(gotBig)-200):])
	}
	// 5000 data rows + 1 separator row = 5001 table rows, plus blank line + truncation notice = 5003 lines.
	bigLines := strings.Split(gotBig, "\n")
	if len(bigLines) != 5003 {
		t.Fatalf("big table line count = %d, want 5003", len(bigLines))
	}
}

func FuzzStorageToMarkdown(f *testing.F) {
	f.Add(`<p>Hello <strong>world</strong></p>`)
	f.Add(`<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x > y]]></ac:plain-text-body></ac:structured-macro>`)
	f.Add(`<table><tr><td colspan="3">a</td></tr><tr><td rowspan="2">b</td></tr></table>`)
	f.Add(`<ac:link><ri:page ri:content-title="Test"/></ac:link>`)
	f.Fuzz(func(_ *testing.T, input string) {
		_, _ = StorageToMarkdown(input, StorageToMarkdownOptions{
			BaseURL:  "https://wiki.example.com",
			SpaceKey: "DEV",
			PageID:   "1",
		})
	})
}
