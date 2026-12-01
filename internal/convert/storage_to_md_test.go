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
				"[spec 1.pdf](https://wiki.example.com/download/attachments/123456/spec%201.pdf)",
				"![Diagram](https://wiki.example.com/download/attachments/123456/arch.png)",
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
