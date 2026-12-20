package convert

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/output"
)

func TestNormalizeCodeLanguage(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"python", "python", true},
		{"py", "python", true},
		{"js", "javascript", true},
		{"sh", "bash", true},
		{"shell", "bash", true},
		{"yml", "yaml", true},
		{"ps1", "powershell", true},
		{"Go", "go", true},
		{"c++", "cpp", true},
		{"none", "none", true},
		{"unknownlang", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeCodeLanguage(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeCodeLanguage(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMarkdownToStorageGoldenTable(t *testing.T) {
	opts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}
	cases := []string{
		"md2storage_basic",
		"md2storage_gfm",
		"md2storage_links_images",
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			mdBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "convert", name+".md"))
			if err != nil {
				t.Fatalf("read md: %v", err)
			}
			wantBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "convert", name+".xml"))
			if err != nil {
				t.Fatalf("read xml: %v", err)
			}
			got, err := MarkdownToStorage(string(mdBytes), opts)
			if err != nil {
				t.Fatalf("MarkdownToStorage: %v", err)
			}
			want := strings.TrimSpace(string(wantBytes))
			if got != want {
				t.Fatalf("mismatch for %s:\ngot:\n%s\nwant:\n%s", name, got, want)
			}
			// Every generated XHTML storage fragment must parse cleanly via ParseStorage.
			if _, err := ParseStorage(got); err != nil {
				t.Fatalf("ParseStorage failed on generated XHTML for %s: %v\n%s", name, err, got)
			}
		})
	}

	// Verify all 6 callout types work case-insensitively.
	for _, kind := range []string{"info", "note", "warning", "tip", "panel", "expand"} {
		md := "> [!" + strings.ToUpper(kind) + "] Title\n> Body"
		got, err := MarkdownToStorage(md, opts)
		if err != nil {
			t.Fatalf("callout %s: %v", kind, err)
		}
		if !strings.Contains(got, `ac:name="`+kind+`"`) || !strings.Contains(got, `<ac:parameter ac:name="title">Title</ac:parameter>`) {
			t.Fatalf("callout %s unexpected output: %s", kind, got)
		}
	}
}

func TestMarkdownToStorageSplitsCDATASentinel(t *testing.T) {
	md := "```xml\n<tag><![CDATA[inner]]></tag>\n```\n"
	got, err := MarkdownToStorage(md, MarkdownToStorageOptions{})
	if err != nil {
		t.Fatalf("MarkdownToStorage: %v", err)
	}
	if !strings.Contains(got, "]]]]><![CDATA[>") {
		t.Fatalf("expected split CDATA sentinel in output:\n%s", got)
	}
	root, err := ParseStorage(got)
	if err != nil {
		t.Fatalf("ParseStorage failed on split CDATA: %v\n%s", err, got)
	}
	if !strings.Contains(root.TextContent(), "<![CDATA[inner]]>") {
		t.Fatalf("decoded CDATA text lost sentinel, got %q", root.TextContent())
	}
}

func TestMarkdownToStorageEscapesEntitiesAndSpecialCases(t *testing.T) {
	opts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}

	cases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "backslash escapes in paragraph",
			md:   `\*x\* \_y\_ \[z\]`,
			want: `<p>*x* _y_ [z]</p>`,
		},
		{
			name: "escaped pipe in table cell",
			md:   "| Col |\n| --- |\n| a\\|b |\n",
			want: `<table><tbody><tr><th>Col</th></tr><tr><td>a|b</td></tr></tbody></table>`,
		},
		{
			name: "html entities and numeric references",
			md:   `&amp; &copy; &#65; \&amp;`,
			want: `<p>&amp; © A &amp;amp;</p>`,
		},
		{
			name: "code span keeps raw text literal",
			md:   "`\\*x\\* &copy;`",
			want: `<p><code>\*x\* &amp;copy;</code></p>`,
		},
		{
			name: "escaped callout title",
			md:   "> [!info] A \\* B &amp; C\n> Body\n",
			want: `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">A * B &amp; C</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro>`,
		},
		{
			name: "escaped callout marker stays blockquote",
			md:   "> \\[!note] Literal\n",
			want: `<blockquote><p>[!note] Literal</p></blockquote>`,
		},
		{
			name: "blockquote starting with code span callout marker stays blockquote",
			md:   "> `[!warning]` literal\n",
			want: `<blockquote><p><code>[!warning]</code> literal</p></blockquote>`,
		},
		{
			name: "blockquote starting with strong callout marker stays blockquote",
			md:   "> **[!note]** text\n",
			want: `<blockquote><p><strong>[!note]</strong> text</p></blockquote>`,
		},
		{
			name: "blockquote starting with link callout marker stays blockquote",
			md:   "> [!note](https://example.com)\n",
			want: `<blockquote><p><a href="https://example.com">!note</a></p></blockquote>`,
		},
		{
			name: "blockquote starting with bracketed link callout marker stays blockquote",
			md:   "> [[!note]](https://example.com)\n",
			want: `<blockquote><p><a href="https://example.com">[!note]</a></p></blockquote>`,
		},
		{
			name: "callout title with inline markup stays callout",
			md:   "> [!info] Title with **bold**\n> Body\n",
			want: `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Title with bold</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro>`,
		},
		{
			name: "escaped link destination and title",
			md:   `[click](https://example.org/a\(b\)?x=1&amp;y=2 "A \* B &copy;")`,
			want: `<p><a href="https://example.org/a(b)?x=1&amp;y=2" title="A * B ©">click</a></p>`,
		},
		{
			name: "escaped page link destination",
			md:   `[A (B)](https://wiki.example.com/display/DEV/A+\(B\))`,
			want: `<p><ac:link><ri:page ri:content-title="A (B)" ri:space-key="DEV"/></ac:link></p>`,
		},
		{
			name: "escaped image alt and task item",
			md:   "- [x] \\*done\\* &copy;\n\n![A \\* B](img\\_1.png)\n",
			want: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>*done* ©</ac:task-body></ac:task></ac:task-list><p><ac:image ac:alt="A * B"><ri:attachment ri:filename="img_1.png"/></ac:image></p>`,
		},
		{
			name: "multiline html block keeps closure line",
			md:   "<!--\ncomment\n-->\n",
			want: "<p>&lt;!--\ncomment\n--&gt;\n</p>",
		},
		{
			name: "angle bracket email autolink",
			md:   `<user@example.com>`,
			want: `<p><a href="mailto:user@example.com">user@example.com</a></p>`,
		},
		{
			name: "gfm linkified email autolink",
			md:   `Contact user@example.com today.`,
			want: `<p>Contact <a href="mailto:user@example.com">user@example.com</a> today.</p>`,
		},
		{
			name: "rich inline page link equal to title preserves markup",
			md:   `[**Home**](https://wiki.example.com/display/DEV/Home)`,
			want: `<p><ac:link><ri:page ri:content-title="Home" ri:space-key="DEV"/><ac:link-body><strong>Home</strong></ac:link-body></ac:link></p>`,
		},
		{
			name: "rich and plain attachment links",
			md:   `[**doc.pdf**](https://wiki.example.com/download/attachments/123456/doc.pdf) [Download](https://wiki.example.com/download/attachments/123456/doc.pdf) [doc.pdf](https://wiki.example.com/download/attachments/123456/doc.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="doc.pdf"/><ac:link-body><strong>doc.pdf</strong></ac:link-body></ac:link> <ac:link><ri:attachment ri:filename="doc.pdf"/><ac:plain-text-link-body><![CDATA[Download]]></ac:plain-text-link-body></ac:link> <ac:link><ri:attachment ri:filename="doc.pdf"/></ac:link></p>`,
		},
		{
			name: "page link with fragment stays standard hyperlink",
			md:   `[s](https://wiki.example.com/display/DEV/Page#Section)`,
			want: `<p><a href="https://wiki.example.com/display/DEV/Page#Section">s</a></p>`,
		},
		{
			name: "page link with query stays standard hyperlink",
			md:   `[s](https://wiki.example.com/display/DEV/Page?focusedCommentId=1)`,
			want: `<p><a href="https://wiki.example.com/display/DEV/Page?focusedCommentId=1">s</a></p>`,
		},
		{
			name: "attachment link with fragment stays standard hyperlink",
			md:   `[r](https://wiki.example.com/download/attachments/123456/report.pdf#page=3)`,
			want: `<p><a href="https://wiki.example.com/download/attachments/123456/report.pdf#page=3">r</a></p>`,
		},
		{
			name: "attachment link with query strips query into ri:attachment",
			md:   `[r](https://wiki.example.com/download/attachments/123456/report.pdf?version=2&modificationDate=1&api=v2)`,
			want: `<p><ac:link><ri:attachment ri:filename="report.pdf"/><ac:plain-text-link-body><![CDATA[r]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "attachment image with query strips query into ri:attachment",
			md:   `![a](https://wiki.example.com/download/attachments/123456/pic.png?version=1)`,
			want: `<p><ac:image ac:alt="a"><ri:attachment ri:filename="pic.png"/></ac:image></p>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarkdownToStorage(tc.md, opts)
			if err != nil {
				t.Fatalf("MarkdownToStorage: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			if _, err := ParseStorage(got); err != nil {
				t.Fatalf("ParseStorage failed: %v\n%s", err, got)
			}
		})
	}
}

func TestMarkdownToStorageMultiParagraphTaskItem(t *testing.T) {
	opts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}
	cases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "two_paragraphs_wrapped_in_p",
			md:   "- [ ] First\n\n  Second\n",
			want: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>First</p><p>Second</p></ac:task-body></ac:task></ac:task-list>`,
		},
		{
			name: "paragraph_code_paragraph_wrapped_in_p",
			md:   "- [x] First\n\n  ```go\n  x := 1\n  ```\n\n  Third\n",
			want: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body><p>First</p><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[x := 1]]></ac:plain-text-body></ac:structured-macro><p>Third</p></ac:task-body></ac:task></ac:task-list>`,
		},
		{
			name: "single_paragraph_stays_unwrapped",
			md:   "- [ ] Done\n",
			want: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Done</ac:task-body></ac:task></ac:task-list>`,
		},
		{
			name: "single_paragraph_with_nested_list_stays_unwrapped",
			md:   "- [ ] Parent\n  - child\n",
			want: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Parent<ul><li>child</li></ul></ac:task-body></ac:task></ac:task-list>`,
		},
		{
			name: "loose_single_paragraph_tasks_stay_unwrapped",
			md:   "- [ ] One\n\n- [ ] Two\n",
			want: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>One</ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Two</ac:task-body></ac:task></ac:task-list>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarkdownToStorage(tc.md, opts)
			if err != nil {
				t.Fatalf("MarkdownToStorage: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			if _, err := ParseStorage(got); err != nil {
				t.Fatalf("ParseStorage failed: %v\n%s", err, got)
			}
		})
	}
}

func TestMarkdownToStorageNestingDepthGuards(t *testing.T) {
	assertTooDeep := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected markdown_too_deep error, got nil")
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "markdown_too_deep" || ce.ExitCode != output.ExitUsage {
			t.Fatalf("expected ExitUsage/markdown_too_deep, got %#v (%v)", err, err)
		}
	}

	t.Run("300_blockquotes_rejected_pre_parse", func(t *testing.T) {
		_, err := MarkdownToStorage(strings.Repeat(">", 300)+"x", MarkdownToStorageOptions{})
		assertTooDeep(t, err)
	})

	t.Run("100k_list_markers_single_line_fast", func(t *testing.T) {
		in := strings.Repeat("+ ", 100000) + "x"
		start := time.Now()
		_, err := MarkdownToStorage(in, MarkdownToStorageOptions{})
		elapsed := time.Since(start)
		assertTooDeep(t, err)
		if elapsed >= time.Second {
			t.Fatalf("100k markers took %v, want well under 1s", elapsed)
		}
	})

	t.Run("200_blockquotes_fuzz_counterexample", func(t *testing.T) {
		out, err := MarkdownToStorage(strings.Repeat(">", 200)+"0", MarkdownToStorageOptions{})
		if err != nil {
			assertTooDeep(t, err)
			return
		}
		if _, perr := ParseStorage(out); perr != nil {
			t.Fatalf("ParseStorage rejected output: %v", perr)
		}
	})

	t.Run("multiline_indented_list_rejected_post_render", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 205; i++ {
			b.WriteString(strings.Repeat("  ", i))
			b.WriteString("- x\n")
		}
		_, err := MarkdownToStorage(b.String(), MarkdownToStorageOptions{})
		assertTooDeep(t, err)
	})
}

func TestAttachmentSchemeMarkdownToStorage(t *testing.T) {
	optSets := []struct {
		name string
		opts MarkdownToStorageOptions
	}{
		{
			name: "empty_base_and_page_id",
			opts: MarkdownToStorageOptions{},
		},
		{
			name: "populated_base_and_page_id",
			opts: MarkdownToStorageOptions{
				BaseURL: "https://wiki.example.com",
				PageID:  "123456",
			},
		},
	}

	cases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "link_with_custom_label",
			md:   `[label](attachment:report.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="report.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_label_equals_filename_omits_body",
			md:   `[report.pdf](attachment:report.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="report.pdf"/></ac:link></p>`,
		},
		{
			name: "link_rich_body_preserved",
			md:   `[**\_draft\_ (1).pdf**](attachment:_draft_%20%281%29.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/><ac:link-body><strong>_draft_ (1).pdf</strong></ac:link-body></ac:link></p>`,
		},
		{
			name: "link_cyrillic_unencoded",
			md:   `[отчёт](attachment:файл.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="файл.pdf"/><ac:plain-text-link-body><![CDATA[отчёт]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_percent_encoded_space",
			md:   `[label](attachment:spec%201.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="spec 1.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_angle_bracket_space",
			md:   `[label](<attachment:spec 1.pdf>)`,
			want: `<p><ac:link><ri:attachment ri:filename="spec 1.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_unescaped_percent_fallback",
			md:   `[label](attachment:100%done.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="100%done.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_case_insensitive_scheme",
			md:   `[label](ATTACHMENT:report.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="report.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_encoded_hash_allowed",
			md:   `[label](attachment:a%23b.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="a#b.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "link_nbsp_percent_encoded_matching_label_omits_body",
			md:   `[a b.pdf](attachment:a%C2%A0b.pdf)`,
			want: "<p><ac:link><ri:attachment ri:filename=\"a\u00a0b.pdf\"/></ac:link></p>",
		},
		{
			name: "image_attachment_scheme",
			md:   `![alt](attachment:arch.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
		},
		{
			name: "image_bare_filename",
			md:   `![alt](diagram.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:attachment ri:filename="diagram.png"/></ac:image></p>`,
		},
		{
			name: "image_escaped_alt",
			md:   `![a\]b](attachment:arch.png)`,
			want: `<p><ac:image ac:alt="a]b"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
		},
		{
			name: "reject_empty_link",
			md:   `[label](attachment:)`,
			want: `<p><a href="attachment:">label</a></p>`,
		},
		{
			name: "reject_whitespace_only_link",
			md:   `[label](attachment:%20)`,
			want: `<p><a href="attachment:%20">label</a></p>`,
		},
		{
			name: "reject_dot_link",
			md:   `[label](attachment:.)`,
			want: `<p><a href="attachment:.">label</a></p>`,
		},
		{
			name: "reject_dotdot_link",
			md:   `[label](attachment:..)`,
			want: `<p><a href="attachment:..">label</a></p>`,
		},
		{
			name: "reject_encoded_dotdot_link",
			md:   `[label](attachment:%2e%2e)`,
			want: `<p><a href="attachment:%2e%2e">label</a></p>`,
		},
		{
			name: "reject_padded_dotdot_link",
			md:   `[x](attachment:%20..%20)`,
			want: `<p><a href="attachment:%20..%20">x</a></p>`,
		},
		{
			name: "reject_padded_dot_link",
			md:   `[x](attachment:%20.%20)`,
			want: `<p><a href="attachment:%20.%20">x</a></p>`,
		},
		{
			name: "reject_slash_link",
			md:   `[label](attachment:a/b.pdf)`,
			want: `<p><a href="attachment:a/b.pdf">label</a></p>`,
		},
		{
			name: "reject_encoded_slash_link",
			md:   `[label](attachment:a%2Fb.pdf)`,
			want: `<p><a href="attachment:a%2Fb.pdf">label</a></p>`,
		},
		{
			name: "reject_backslash_link",
			md:   `[label](attachment:a\b.pdf)`,
			want: `<p><a href="attachment:a\b.pdf">label</a></p>`,
		},
		{
			name: "reject_encoded_backslash_link",
			md:   `[label](attachment:a%5Cb.pdf)`,
			want: `<p><a href="attachment:a%5Cb.pdf">label</a></p>`,
		},
		{
			name: "reject_fragment_link",
			md:   `[label](attachment:report.pdf#page=2)`,
			want: `<p><a href="attachment:report.pdf#page=2">label</a></p>`,
		},
		{
			name: "reject_empty_image_not_bare_filename",
			md:   `![alt](attachment:)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:"/></ac:image></p>`,
		},
		{
			name: "reject_dotdot_image_not_bare_filename",
			md:   `![alt](attachment:..)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:.."/></ac:image></p>`,
		},
		{
			name: "reject_uppercase_dotdot_image",
			md:   `![alt](ATTACHMENT:..)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="ATTACHMENT:.."/></ac:image></p>`,
		},
		{
			name: "reject_padded_dotdot_image",
			md:   `![x](attachment:%20..%20)`,
			want: `<p><ac:image ac:alt="x"><ri:url ri:value="attachment:%20..%20"/></ac:image></p>`,
		},
		{
			name: "reject_slash_image",
			md:   `![alt](attachment:a/b.pdf)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a/b.pdf"/></ac:image></p>`,
		},
		{
			name: "reject_backslash_image",
			md:   `![alt](attachment:a\b.pdf)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a\b.pdf"/></ac:image></p>`,
		},
		{
			name: "reject_encoded_backslash_image",
			md:   `![alt](attachment:a%5Cb.pdf)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a%5Cb.pdf"/></ac:image></p>`,
		},
		{
			name: "reject_fragment_image_not_bare_filename",
			md:   `![alt](attachment:report.pdf#page=2)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:report.pdf#page=2"/></ac:image></p>`,
		},
		{
			name: "reject_nul_control_link",
			md:   `[label](attachment:%00)`,
			want: `<p><a href="attachment:%00">label</a></p>`,
		},
		{
			name: "reject_lf_control_link",
			md:   `[label](attachment:a%0Ab.pdf)`,
			want: `<p><a href="attachment:a%0Ab.pdf">label</a></p>`,
		},
		{
			name: "reject_cr_control_link",
			md:   `[label](attachment:a%0Db.pdf)`,
			want: `<p><a href="attachment:a%0Db.pdf">label</a></p>`,
		},
		{
			name: "reject_tab_control_link",
			md:   `[label](attachment:a%09b.pdf)`,
			want: `<p><a href="attachment:a%09b.pdf">label</a></p>`,
		},
		{
			name: "reject_c0_control_link",
			md:   `[label](attachment:a%1Fb.pdf)`,
			want: `<p><a href="attachment:a%1Fb.pdf">label</a></p>`,
		},
		{
			name: "reject_del_control_link",
			md:   `[label](attachment:a%7Fb.pdf)`,
			want: `<p><a href="attachment:a%7Fb.pdf">label</a></p>`,
		},
		{
			name: "reject_c1_control_link",
			md:   `[label](attachment:a%C2%85b.pdf)`,
			want: `<p><a href="attachment:a%C2%85b.pdf">label</a></p>`,
		},
		{
			name: "reject_nul_control_image",
			md:   `![alt](attachment:%00)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:%00"/></ac:image></p>`,
		},
		{
			name: "reject_lf_control_image",
			md:   `![alt](attachment:a%0Ab.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a%0Ab.png"/></ac:image></p>`,
		},
		{
			name: "reject_cr_control_image",
			md:   `![alt](attachment:a%0Db.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a%0Db.png"/></ac:image></p>`,
		},
		{
			name: "reject_tab_control_image",
			md:   `![alt](attachment:a%09b.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a%09b.png"/></ac:image></p>`,
		},
		{
			name: "reject_del_control_image",
			md:   `![alt](attachment:a%7Fb.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a%7Fb.png"/></ac:image></p>`,
		},
		{
			name: "reject_c1_control_image",
			md:   `![alt](attachment:a%C2%9Fb.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:a%C2%9Fb.png"/></ac:image></p>`,
		},
		{
			name: "reject_leading_space_link",
			md:   `[foo.pdf](attachment:%20foo.pdf)`,
			want: `<p><a href="attachment:%20foo.pdf">foo.pdf</a></p>`,
		},
		{
			name: "reject_trailing_space_link",
			md:   `[foo.pdf](attachment:foo.pdf%20)`,
			want: `<p><a href="attachment:foo.pdf%20">foo.pdf</a></p>`,
		},
		{
			name: "reject_leading_nbsp_link",
			md:   `[foo.pdf](attachment:%C2%A0foo.pdf)`,
			want: `<p><a href="attachment:%C2%A0foo.pdf">foo.pdf</a></p>`,
		},
		{
			name: "reject_leading_space_image",
			md:   `![alt](attachment:%20foo.pdf)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:%20foo.pdf"/></ac:image></p>`,
		},
		{
			name: "reject_trailing_space_image",
			md:   `![alt](attachment:foo.pdf%20)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:foo.pdf%20"/></ac:image></p>`,
		},
		{
			name: "reject_leading_nbsp_image",
			md:   `![alt](attachment:%C2%A0foo.pdf)`,
			want: `<p><ac:image ac:alt="alt"><ri:url ri:value="attachment:%C2%A0foo.pdf"/></ac:image></p>`,
		},
		{
			name: "image_nbsp_percent_encoded_allowed",
			md:   `![Diagram](attachment:a%C2%A0b.png)`,
			want: "<p><ac:image ac:alt=\"Diagram\"><ri:attachment ri:filename=\"a\u00a0b.png\"/></ac:image></p>",
		},
	}

	for _, os := range optSets {
		t.Run(os.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					got, err := MarkdownToStorage(tc.md, os.opts)
					if err != nil {
						t.Fatalf("MarkdownToStorage: %v", err)
					}
					if got != tc.want {
						t.Fatalf("mismatch:\ngot:\n%s\nwant:\n%s", got, tc.want)
					}
					if _, err := ParseStorage(got); err != nil {
						t.Fatalf("ParseStorage failed: %v\n%s", err, got)
					}
				})
			}
		})
	}

	// Legacy /download/attachments/<pageId>/<file> URLs remain supported when BaseURL + PageID are set.
	legacyOpts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}
	legacyCases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "legacy_link",
			md:   `[label](https://wiki.example.com/download/attachments/123456/report.pdf)`,
			want: `<p><ac:link><ri:attachment ri:filename="report.pdf"/><ac:plain-text-link-body><![CDATA[label]]></ac:plain-text-link-body></ac:link></p>`,
		},
		{
			name: "legacy_image",
			md:   `![alt](https://wiki.example.com/download/attachments/123456/arch.png)`,
			want: `<p><ac:image ac:alt="alt"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
		},
	}
	for _, tc := range legacyCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarkdownToStorage(tc.md, legacyOpts)
			if err != nil {
				t.Fatalf("MarkdownToStorage: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestMarkdownToStorageUnsafeURLSchemes(t *testing.T) {
	opts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}

	unsafeCases := []struct {
		name string
		md   string
	}{
		{"javascript_link", `[x](javascript:alert(1))`},
		{"javascript_upper", `[x](JAVASCRIPT:alert(1))`},
		{"javascript_control_entity", `[x](java&#9;script:alert(1))`},
		{"javascript_autolink", `<javascript:alert(1)>`},
		{"data_html_image", `![a](data:text/html;base64,PHNjcmlwdD4=)`},
		{"vbscript_link", `[x](vbscript:msgbox)`},
	}
	for _, tc := range unsafeCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			_, err := MarkdownToStorage(tc.md, opts)
			if err == nil {
				t.Fatalf("expected unsafe_url error for %q, got nil", tc.md)
			}
			var ce *output.CLIError
			if !errors.As(err, &ce) || ce.Code != "unsafe_url" || ce.ExitCode != output.ExitUsage {
				t.Fatalf("expected ExitUsage/unsafe_url for %q, got %#v (%v)", tc.md, err, err)
			}
		})
	}

	safeCases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "data_image_png",
			md:   `![a](data:image/png;base64,iVBORw0KGgo=)`,
			want: `<p><ac:image ac:alt="a"><ri:url ri:value="data:image/png;base64,iVBORw0KGgo="/></ac:image></p>`,
		},
		{
			name: "https_link",
			md:   `[x](https://example.com)`,
			want: `<p><a href="https://example.com">x</a></p>`,
		},
		{
			name: "mailto_link",
			md:   `[x](mailto:a@b.c)`,
			want: `<p><a href="mailto:a@b.c">x</a></p>`,
		},
		{
			name: "file_link",
			md:   `[x](file://server/share)`,
			want: `<p><a href="file://server/share">x</a></p>`,
		},
		{
			name: "user_mention",
			md:   `[@u](user:u)`,
			want: `<p><ac:link><ri:user ri:username="u"/></ac:link></p>`,
		},
	}
	for _, tc := range safeCases {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			got, err := MarkdownToStorage(tc.md, opts)
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.md, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func FuzzMarkdownToStorage(f *testing.F) {
	seeds := []string{
		"# Hello\n\n**bold** `code`",
		"```go\nif a > b && c < d { _ = \"]]>\" }\n```",
		"> [!info] Title\n> line 1\n>\n> - [x] task\n",
		"| a | b |\n| - | - |\n| 1<br>2 | <script>x</script> |\n",
		"![alt](pic.png) [@u](user:u) [p](https://wiki.example.com/display/S/T)",
		"\x00\x07\x0b<div>raw</div>]]>",
		strings.Repeat(">", 200) + "0",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	opts := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "42"}
	f.Fuzz(func(t *testing.T, md string) {
		if len(md) > 64*1024 {
			return
		}
		out, err := MarkdownToStorage(md, opts)
		if err != nil {
			return
		}
		if _, perr := ParseStorage(out); perr != nil {
			t.Fatalf("ParseStorage failed on MarkdownToStorage output: %v\nmd=%q\nout=%q", perr, md, out)
		}
		if verr := ValidateStorage(out); verr != nil {
			t.Fatalf("ValidateStorage failed on MarkdownToStorage output: %v\nmd=%q\nout=%q", verr, md, out)
		}
	})
}
