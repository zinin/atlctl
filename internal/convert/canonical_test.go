package convert

import (
	"strings"
	"testing"
)

func TestCheckMarkdownEditableLosslessPages(t *testing.T) {
	resolveUser := func(userKey, username string) (string, string, bool) {
		if userKey == "uk-123" || username == "ipetrov" {
			return "Ivan Petrov", "ipetrov", true
		}
		return "", "", false
	}
	toMD := StorageToMarkdownOptions{
		BaseURL:     "https://wiki.example.com",
		SpaceKey:    "DEV",
		PageID:      "123456",
		ResolveUser: resolveUser,
	}
	toStorage := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}

	cases := []struct {
		name    string
		storage string
	}{
		{
			name:    "headings and inline formatting aliases",
			storage: `<h1>Heading</h1><p><b>Bold</b>, <i>italic</i>, <s>strike</s>, <span style="text-decoration: line-through;">css-strike</span>, <code>code</code></p><p> </p>`,
		},
		{
			name:    "lists and task-list ignoring ac:task-id",
			storage: `<ul><li><p>One</p></li><li><p>Two</p></li></ul><ac:task-list><ac:task><ac:task-id>99</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body><span class="placeholder-inline-tasks">Ship it</span></ac:task-body></ac:task></ac:task-list>`,
		},
		{
			name:    "code macro with language and ignored editor attrs",
			storage: `<ac:structured-macro ac:name="code" ac:schema-version="1" ac:macro-id="abc-123" ac:local-id="l1" local-id="l2" data-local-id="l3"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[fmt.Println("ok")]]></ac:plain-text-body></ac:structured-macro>`,
		},
		{
			name:    "callout macros with title",
			storage: `<ac:structured-macro ac:name="info" ac:macro-id="m1"><ac:parameter ac:name="title">Note</ac:parameter><ac:rich-text-body><p>Details here.</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">More</ac:parameter><ac:rich-text-body><p>Hidden</p></ac:rich-text-body></ac:structured-macro>`,
		},
		{
			name:    "simple GFM table",
			storage: `<table><thead><tr><th>Name</th><th>Value</th></tr></thead><tbody><tr><td><p>A</p></td><td><p>1</p></td></tr></tbody></table>`,
		},
		{
			name:    "page link with same body and userkey mention and plain image",
			storage: `<p>See <ac:link><ri:page ri:content-title="Home" ri:space-key="DEV"/><ac:plain-text-link-body><![CDATA[Home]]></ac:plain-text-link-body></ac:link> and <ac:link><ri:user ri:userkey="uk-123"/></ac:link></p><p><ac:image ac:alt="Arch"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
		},
		{
			name:    "empty page",
			storage: ``,
		},
		{
			name:    "confluence 10.2 invisible editor attributes and none code language",
			storage: `<ac:task-list data-uuid="u-1"><ac:task contenteditable="false"><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>Check</ac:task-body></ac:task></ac:task-list><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">none</ac:parameter><ac:plain-text-body><![CDATA[plain]]></ac:plain-text-body></ac:structured-macro><table data-snooker-col-series="1" data-snooker-locked-cols="0" data-mce-resize="false"><tbody><tr><th>H</th></tr><tr><td>V</td></tr></tbody></table>`,
		},
		{
			name:    "markdown special characters escaped on export",
			storage: `<p>snake_case [x] a &lt; b &amp; c</p>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ed, err := CheckMarkdownEditable(tc.storage, toMD, toStorage)
			if err != nil {
				t.Fatalf("CheckMarkdownEditable: %v", err)
			}
			if !ed.Editable {
				t.Fatalf("expected Editable=true for %q, got false with reasons: %v", tc.name, ed.Reasons)
			}
			if ed.FirstDiff != nil {
				t.Fatalf("expected FirstDiff=nil for lossless case %q, got %+v", tc.name, ed.FirstDiff)
			}
		})
	}
}

func TestCheckMarkdownEditableRejectsLossyFeatures(t *testing.T) {
	toMD := StorageToMarkdownOptions{BaseURL: "https://wiki.example.com", SpaceKey: "DEV", PageID: "123456"}
	toStorage := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "123456"}

	cases := []struct {
		name       string
		storage    string
		wantReason string
	}{
		{
			name:       "colgroup",
			storage:    `<table><colgroup><col style="width:100px"/><col/></colgroup><tbody><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></tbody></table>`,
			wantReason: "colgroup",
		},
		{
			name:       "colspan",
			storage:    `<table><tbody><tr><th colspan="2">Span</th></tr><tr><td>1</td><td>2</td></tr></tbody></table>`,
			wantReason: "merged",
		},
		{
			name:       "code macro with title",
			storage:    `<ac:structured-macro ac:name="code"><ac:parameter ac:name="title">main.go</ac:parameter><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[x := 1]]></ac:plain-text-body></ac:structured-macro>`,
			wantReason: "code macro with title",
		},
		{
			name:       "code macro with collapse",
			storage:    `<ac:structured-macro ac:name="code"><ac:parameter ac:name="collapse">true</ac:parameter><ac:plain-text-body><![CDATA[x := 1]]></ac:plain-text-body></ac:structured-macro>`,
			wantReason: "collapse",
		},
		{
			name:       "status macro",
			storage:    `<p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">DONE</ac:parameter></ac:structured-macro></p>`,
			wantReason: "status macro",
		},
		{
			name:       "toc macro",
			storage:    `<ac:structured-macro ac:name="toc"/><p>Body</p>`,
			wantReason: "toc macro",
		},
		{
			name:       "image width attribute",
			storage:    `<p><ac:image ac:width="300" ac:align="center"><ri:attachment ri:filename="a.png"/></ac:image></p>`,
			wantReason: "image attributes",
		},
		{
			name:       "time element",
			storage:    `<p>Due <time datetime="2026-12-01"/></p>`,
			wantReason: "time",
		},
		{
			name:       "emoticon",
			storage:    `<p>Done <ac:emoticon ac:name="tick"/></p>`,
			wantReason: "emoticon",
		},
		{
			name:       "span color",
			storage:    `<p><span style="color: rgb(255,0,0);">Alert</span></p>`,
			wantReason: "color",
		},
		{
			name:       "preformatted block",
			storage:    `<pre>raw pre block</pre>`,
			wantReason: "preformatted",
		},
		{
			name:       "unsafe link scheme",
			storage:    `<p><a href="javascript:void(0)">x</a></p>`,
			wantReason: "unsafe link scheme",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ed, err := CheckMarkdownEditable(tc.storage, toMD, toStorage)
			if err != nil {
				t.Fatalf("CheckMarkdownEditable: %v", err)
			}
			if ed.Editable {
				t.Fatalf("expected Editable=false for %q", tc.name)
			}
			joined := strings.ToLower(strings.Join(ed.Reasons, "; "))
			if !strings.Contains(joined, strings.ToLower(tc.wantReason)) {
				t.Fatalf("reasons %v missing %q", ed.Reasons, tc.wantReason)
			}
			if tc.name == "unsafe link scheme" {
				if ed.FirstDiff != nil {
					t.Fatalf("expected FirstDiff=nil for %q, got %+v", tc.name, ed.FirstDiff)
				}
			} else {
				if ed.FirstDiff == nil {
					t.Fatalf("expected non-nil FirstDiff for %q", tc.name)
				}
				if ed.FirstDiff.Location == "" {
					t.Fatalf("expected non-empty FirstDiff.Location for %q", tc.name)
				}
				if ed.FirstDiff.Before == ed.FirstDiff.After {
					t.Fatalf("expected FirstDiff.Before != FirstDiff.After for %q, both %q", tc.name, ed.FirstDiff.Before)
				}
			}
		})
	}

	// Verify reasons are deduplicated and capped at 5.
	manyLossy := `<ac:structured-macro ac:name="toc"/>
		<ac:structured-macro ac:name="status"><ac:parameter ac:name="title">A</ac:parameter></ac:structured-macro>
		<ac:structured-macro ac:name="status"><ac:parameter ac:name="title">B</ac:parameter></ac:structured-macro>
		<p><time datetime="2026-12-01"/> <ac:emoticon ac:name="smile"/> <span style="color:red">R</span></p>
		<p><ac:image ac:width="200"><ri:attachment ri:filename="a.png"/></ac:image></p>
		<table><colgroup><col/></colgroup><tbody><tr><th colspan="2">H</th></tr></tbody></table>`
	ed, err := CheckMarkdownEditable(manyLossy, toMD, toStorage)
	if err != nil {
		t.Fatalf("CheckMarkdownEditable(many): %v", err)
	}
	if ed.Editable {
		t.Fatal("expected Editable=false")
	}
	if len(ed.Reasons) == 0 || len(ed.Reasons) > 5 {
		t.Fatalf("expected 1..5 deduplicated reasons, got %d: %v", len(ed.Reasons), ed.Reasons)
	}
}

func TestCanonicalEqualAndFormatCanonical(t *testing.T) {
	a := `<p><b>Hello</b>   world</p><p></p><ac:structured-macro ac:schema-version="1" ac:name="code" ac:macro-id="111"><ac:plain-text-body><![CDATA[x < y]]></ac:plain-text-body></ac:structured-macro>`
	b := `<p><strong>Hello</strong> world</p><ac:structured-macro ac:name="code"><ac:plain-text-body>x &lt; y</ac:plain-text-body></ac:structured-macro>`

	eq, err := CanonicalEqual(a, b, nil, "")
	if err != nil {
		t.Fatalf("CanonicalEqual: %v", err)
	}
	if !eq {
		t.Fatal("expected CanonicalEqual=true for equivalent storage fragments")
	}

	diffEq, err := CanonicalEqual(`<p>Hello</p>`, `<p>Goodbye</p>`, nil, "")
	if err != nil {
		t.Fatalf("CanonicalEqual(diff): %v", err)
	}
	if diffEq {
		t.Fatal("expected CanonicalEqual=false for different text")
	}

	sameSpaceEq, err := CanonicalEqual(
		`<p>See <ac:link><ri:page ri:content-title="Home"/></ac:link>.</p>`,
		`<p>See <ac:link><ri:page ri:content-title="Home" ri:space-key="DEV"/></ac:link>.</p>`,
		nil, "DEV",
	)
	if err != nil {
		t.Fatalf("CanonicalEqual(defaultSpace): %v", err)
	}
	if !sameSpaceEq {
		t.Fatal("expected CanonicalEqual=true for same-space link with defaultSpace")
	}

	formatted, err := FormatCanonical(`<p b="2" a="1">Hello</p><ul><li>One</li><li>Two</li></ul>`)
	if err != nil {
		t.Fatalf("FormatCanonical: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(formatted), "\n")
	if len(lines) < 4 {
		t.Fatalf("expected multi-line element-per-line output, got:\n%s", formatted)
	}
	if !strings.Contains(formatted, `<p a="1" b="2">`) {
		t.Fatalf("expected sorted attributes in FormatCanonical:\n%s", formatted)
	}
}

func TestFormatCanonicalPreservesPreAndQuotedShowsInlineWhitespace(t *testing.T) {
	preIndented, err := FormatCanonical(`<pre>  x</pre>`)
	if err != nil {
		t.Fatalf("FormatCanonical(pre indented): %v", err)
	}
	prePlain, err := FormatCanonical(`<pre>x</pre>`)
	if err != nil {
		t.Fatalf("FormatCanonical(pre plain): %v", err)
	}
	if preIndented == prePlain || preIndented != "<pre>  x</pre>\n" || prePlain != "<pre>x</pre>\n" {
		t.Fatalf("expected distinct untrimmed pre output, got indented=%q plain=%q", preIndented, prePlain)
	}

	qWithSpace, err := FormatCanonicalQuoted(`<p><b>A</b> <i>B</i></p>`)
	if err != nil {
		t.Fatalf("FormatCanonicalQuoted(with space): %v", err)
	}
	qNoSpace, err := FormatCanonicalQuoted(`<p><b>A</b><i>B</i></p>`)
	if err != nil {
		t.Fatalf("FormatCanonicalQuoted(no space): %v", err)
	}
	if !strings.Contains(qWithSpace, "  \" \"\n") {
		t.Fatalf("expected quoted space line in FormatCanonicalQuoted:\n%s", qWithSpace)
	}
	if strings.Contains(qNoSpace, "\" \"") {
		t.Fatalf("unexpected space line in FormatCanonicalQuoted without space:\n%s", qNoSpace)
	}
	if !strings.Contains(qWithSpace, `<b>"A"</b>`) {
		t.Fatalf("expected quoted single text child in FormatCanonicalQuoted:\n%s", qWithSpace)
	}
}

func TestCanonicalizeLinearMergeAdjacentText(t *testing.T) {
	const count = 100000
	children := make([]*Node, 0, count*2)
	for i := 0; i < count; i++ {
		children = append(children,
			&Node{Kind: TextNode, Text: " a "},
			&Node{Kind: ElementNode, Name: "ac:task-id"},
		)
	}
	root := &Node{
		Kind: ElementNode,
		Name: syntheticRootTag,
		Children: []*Node{{
			Kind:     ElementNode,
			Name:     "p",
			Children: children,
		}},
	}
	canon := Canonicalize(root, nil)
	if len(canon.Children) != 1 || len(canon.Children[0].Children) != 1 {
		t.Fatalf("unexpected canonical tree shape: %d / %d", len(canon.Children), len(canon.Children[0].Children))
	}
	want := strings.TrimSpace(strings.Repeat("a ", count))
	if got := canon.Children[0].Children[0].Text; got != want {
		t.Fatalf("merged text length=%d, want=%d", len(got), len(want))
	}
}

func TestCanonicalizeBlockSeparatedParagraphs(t *testing.T) {
	toMD := StorageToMarkdownOptions{BaseURL: "https://wiki.example.com", SpaceKey: "DEV", PageID: "123456"}
	toStorage := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "123456"}

	equalCases := []struct {
		name string
		a    string
		b    string
	}{
		{
			name: "li leading p before table",
			a:    `<li><p>Intro</p><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li>`,
			b:    `<li>Intro<table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li>`,
		},
		{
			name: "li leading p before code macro",
			a:    `<li>Intro<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></li>`,
			b:    `<li><p>Intro</p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></li>`,
		},
		{
			name: "li leading p before h3",
			a:    `<li>Intro<h3>Sub</h3></li>`,
			b:    `<li><p>Intro</p><h3>Sub</h3></li>`,
		},
		{
			name: "li leading p before blockquote",
			a:    `<li><p>Intro</p><blockquote><p>Q</p></blockquote></li>`,
			b:    `<li>Intro<blockquote><p>Q</p></blockquote></li>`,
		},
		{
			name: "li trailing p after table",
			a:    `<li><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table><p>Outro</p></li>`,
			b:    `<li><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>Outro</li>`,
		},
		{
			name: "li middle p between two block containers",
			a:    `<li><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table><p>Mid</p><blockquote><p>Q</p></blockquote></li>`,
			b:    `<li><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>Mid<blockquote><p>Q</p></blockquote></li>`,
		},
		{
			name: "li leading p before callout macro",
			a:    `<li><p>Intro</p><ac:structured-macro ac:name="info"><ac:rich-text-body><p>Note</p></ac:rich-text-body></ac:structured-macro></li>`,
			b:    `<li>Intro<ac:structured-macro ac:name="info"><ac:rich-text-body><p>Note</p></ac:rich-text-body></ac:structured-macro></li>`,
		},
		{
			name: "li leading p before hr pre and layout",
			a:    `<li><p>A</p><hr/><p>B</p><pre>code</pre><p>C</p><ac:layout><ac:layout-section><ac:layout-cell><p>D</p></ac:layout-cell></ac:layout-section></ac:layout></li>`,
			b:    `<li>A<hr/>B<pre>code</pre>C<ac:layout><ac:layout-section><ac:layout-cell><p>D</p></ac:layout-cell></ac:layout-section></ac:layout></li>`,
		},
		{
			name: "task-body leading p before code macro",
			a:    `<ac:task-body><p>Intro</p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></ac:task-body>`,
			b:    `<ac:task-body>Intro<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></ac:task-body>`,
		},
		{
			name: "td and th leading p before nested list",
			a:    `<table><tbody><tr><th><p>Head</p><ul><li>H1</li></ul></th></tr><tr><td><p>Cell</p><ul><li>C1</li></ul></td></tr></tbody></table>`,
			b:    `<table><tbody><tr><th>Head<ul><li>H1</li></ul></th></tr><tr><td>Cell<ul><li>C1</li></ul></td></tr></tbody></table>`,
		},
		{
			name: "td and th p with code macro and trailing p after nested table",
			a:    `<table><tbody><tr><th><p>Head</p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></th></tr><tr><td><table><tbody><tr><td>Inner</td></tr></tbody></table><p>Outro</p></td></tr></tbody></table>`,
			b:    `<table><tbody><tr><th>Head<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></th></tr><tr><td><table><tbody><tr><td>Inner</td></tr></tbody></table>Outro</td></tr></tbody></table>`,
		},
		{
			name: "pretty-printed li p before table",
			a:    "<li>\n  <p>Intro</p>\n  <table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>\n</li>",
			b:    `<li>Intro<table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li>`,
		},
		{
			name: "pretty-printed li tight text before and after table",
			a:    "<li>\n  Intro\n  <table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>\n  Outro\n</li>",
			b:    `<li>Intro<table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>Outro</li>`,
		},
		{
			name: "pretty-printed td and th p before nested list",
			a:    "<table><tbody><tr>\n  <th>\n    <p>Head</p>\n    <ul><li>H1</li></ul>\n  </th>\n</tr><tr>\n  <td>\n    <p>Cell</p>\n    <ul><li>C1</li></ul>\n  </td>\n</tr></tbody></table>",
			b:    `<table><tbody><tr><th>Head<ul><li>H1</li></ul></th></tr><tr><td>Cell<ul><li>C1</li></ul></td></tr></tbody></table>`,
		},
		{
			name: "pretty-printed task-body p before code macro",
			a:    "<ac:task-body>\n  <p>Intro</p>\n  <ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro>\n</ac:task-body>",
			b:    `<ac:task-body>Intro<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></ac:task-body>`,
		},
		{
			name: "pretty-printed multi-paragraph matches compact multi-paragraph",
			a:    "<li>\n  <p>A</p>\n  <p>B</p>\n</li>",
			b:    `<li><p>A</p><p>B</p></li>`,
		},
	}

	for _, tc := range equalCases {
		t.Run("equal/"+tc.name, func(t *testing.T) {
			eq, err := CanonicalEqual(tc.a, tc.b, nil, "")
			if err != nil {
				t.Fatalf("CanonicalEqual: %v", err)
			}
			if !eq {
				t.Fatalf("expected CanonicalEqual=true for %q", tc.name)
			}
		})
	}

	editableCases := []struct {
		name    string
		storage string
	}{
		{
			name:    "ul li p plus table (Bug B)",
			storage: `<ul><li><p>Intro</p><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li></ul>`,
		},
		{
			name:    "ol li p plus table (Bug B)",
			storage: `<ol><li><p>Intro</p><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li></ol>`,
		},
		{
			name:    "ul li tight text plus code macro",
			storage: `<ul><li>Intro<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></li></ul>`,
		},
		{
			name:    "ul li p plus code macro",
			storage: `<ul><li><p>Intro</p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></li></ul>`,
		},
		{
			name:    "ul li tight text plus h3",
			storage: `<ul><li>Intro<h3>Sub</h3></li></ul>`,
		},
		{
			name:    "ul li p plus h3",
			storage: `<ul><li><p>Intro</p><h3>Sub</h3></li></ul>`,
		},
		{
			name:    "ul li p plus blockquote",
			storage: `<ul><li><p>Intro</p><blockquote><p>Q</p></blockquote></li></ul>`,
		},
		{
			name:    "task-body p plus table",
			storage: `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Intro</p><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></ac:task-body></ac:task></ac:task-list>`,
		},
		{
			name:    "pretty-printed ul li p plus table",
			storage: "<ul>\n  <li>\n    <p>Intro</p>\n    <table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>\n  </li>\n</ul>",
		},
		{
			name:    "pretty-printed task-body p plus table",
			storage: "<ac:task-list>\n  <ac:task>\n    <ac:task-id>1</ac:task-id>\n    <ac:task-status>incomplete</ac:task-status>\n    <ac:task-body>\n      <p>Intro</p>\n      <table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>\n    </ac:task-body>\n  </ac:task>\n</ac:task-list>",
		},
	}

	for _, tc := range editableCases {
		t.Run("editable/"+tc.name, func(t *testing.T) {
			ed, err := CheckMarkdownEditable(tc.storage, toMD, toStorage)
			if err != nil {
				t.Fatalf("CheckMarkdownEditable: %v", err)
			}
			if !ed.Editable {
				t.Fatalf("expected Editable=true for %q, got false with reasons: %v", tc.name, ed.Reasons)
			}
			if ed.FirstDiff != nil {
				t.Fatalf("expected FirstDiff=nil for lossless case %q, got %+v", tc.name, ed.FirstDiff)
			}
		})
	}

	notEqualCases := []struct {
		name string
		a    string
		b    string
	}{
		{
			name: "li multi-paragraph preserved",
			a:    `<li><p>A</p><p>B</p></li>`,
			b:    `<li>AB</li>`,
		},
		{
			name: "td multi-paragraph preserved",
			a:    `<td><p>A</p><p>B</p></td>`,
			b:    `<td>AB</td>`,
		},
		{
			name: "th multi-paragraph preserved",
			a:    `<th><p>A</p><p>B</p></th>`,
			b:    `<th>AB</th>`,
		},
		{
			name: "task-body multi-paragraph preserved",
			a:    `<ac:task-body><p>A</p><p>B</p></ac:task-body>`,
			b:    `<ac:task-body>AB</ac:task-body>`,
		},
		{
			name: "li p before inline status macro not unwrapped",
			a:    `<li><p>A</p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter></ac:structured-macro></li>`,
			b:    `<li>A<ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter></ac:structured-macro></li>`,
		},
		{
			name: "li p before inline jira macro not unwrapped",
			a:    `<li><p>A</p><ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">DEV-1</ac:parameter></ac:structured-macro></li>`,
			b:    `<li>A<ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">DEV-1</ac:parameter></ac:structured-macro></li>`,
		},
		{
			name: "li p before inline anchor macro not unwrapped",
			a:    `<li><p>A</p><ac:structured-macro ac:name="anchor"><ac:parameter ac:name="">top</ac:parameter></ac:structured-macro></li>`,
			b:    `<li>A<ac:structured-macro ac:name="anchor"><ac:parameter ac:name="">top</ac:parameter></ac:structured-macro></li>`,
		},
		{
			name: "li attributed p before table not unwrapped",
			a:    `<li><p style="text-align:center">Intro</p><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li>`,
			b:    `<li>Intro<table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li>`,
		},
		{
			name: "li inline text before p not unwrapped",
			a:    `<li>Intro<p>Para</p></li>`,
			b:    `<li>IntroPara</li>`,
		},
		{
			name: "li multi-paragraph after table preserved",
			a:    `<li><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table><p>A</p><p>B</p></li>`,
			b:    `<li><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>AB</li>`,
		},
		{
			name: "pretty-printed li multi-paragraph stays distinct from merged text",
			a:    "<li>\n  <p>A</p>\n  <p>B</p>\n</li>",
			b:    `<li>AB</li>`,
		},
		{
			name: "li preserves space between inline siblings",
			a:    `<li><strong>A</strong> <em>B</em></li>`,
			b:    `<li><strong>A</strong><em>B</em></li>`,
		},
		{
			name: "td preserves space between inline siblings",
			a:    `<td><strong>A</strong> <em>B</em></td>`,
			b:    `<td><strong>A</strong><em>B</em></td>`,
		},
		{
			name: "task-body preserves space between inline siblings",
			a:    `<ac:task-body><strong>A</strong> <em>B</em></ac:task-body>`,
			b:    `<ac:task-body><strong>A</strong><em>B</em></ac:task-body>`,
		},
	}

	for _, tc := range notEqualCases {
		t.Run("not_equal/"+tc.name, func(t *testing.T) {
			eq, err := CanonicalEqual(tc.a, tc.b, nil, "")
			if err != nil {
				t.Fatalf("CanonicalEqual: %v", err)
			}
			if eq {
				t.Fatalf("expected CanonicalEqual=false for %q", tc.name)
			}
		})
	}

	// Explicitly verify canonical AST retains <p> before inline status macro.
	t.Run("ast/status_macro_keeps_p", func(t *testing.T) {
		root, err := ParseStorage(`<li><p>A</p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter></ac:structured-macro></li>`)
		if err != nil {
			t.Fatalf("ParseStorage: %v", err)
		}
		canon := Canonicalize(root, nil)
		if len(canon.Children) != 1 || canon.Children[0].Name != "li" {
			t.Fatalf("unexpected root shape: %+v", canon)
		}
		li := canon.Children[0]
		if len(li.Children) != 2 || li.Children[0].Kind != ElementNode || li.Children[0].Name != "p" {
			t.Fatalf("expected leading <p> to be preserved before inline status macro, got children: %+v", li.Children)
		}
	})
}

func TestAttachmentSchemeRoundTrip(t *testing.T) {
	optPairs := []struct {
		name      string
		toMD      StorageToMarkdownOptions
		toStorage MarkdownToStorageOptions
	}{
		{
			name:      "empty_base_and_page_id",
			toMD:      StorageToMarkdownOptions{},
			toStorage: MarkdownToStorageOptions{},
		},
		{
			name: "populated_base_and_page_id",
			toMD: StorageToMarkdownOptions{
				BaseURL:  "https://wiki.example.com",
				SpaceKey: "DEV",
				PageID:   "123456",
			},
			toStorage: MarkdownToStorageOptions{
				BaseURL: "https://wiki.example.com",
				PageID:  "123456",
			},
		},
	}

	cases := []struct {
		name    string
		storage string
		wantMD  string
	}{
		{
			name:    "plain_attachment_link",
			storage: `<p><ac:link><ri:attachment ri:filename="report.pdf"/></ac:link></p>`,
			wantMD:  `[report.pdf](attachment:report.pdf)`,
		},
		{
			name:    "cyrillic_filename_and_label",
			storage: `<p><ac:link><ri:attachment ri:filename="файл.pdf"/><ac:plain-text-link-body><![CDATA[отчёт]]></ac:plain-text-link-body></ac:link></p>`,
			wantMD:  `[отчёт](attachment:файл.pdf)`,
		},
		{
			name:    "filename_with_space",
			storage: `<p><ac:link><ri:attachment ri:filename="spec 1.pdf"/></ac:link></p>`,
			wantMD:  `[spec 1.pdf](attachment:spec%201.pdf)`,
		},
		{
			name:    "plain_filename_punctuation",
			storage: `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/></ac:link></p>`,
			wantMD:  `[\_draft\_ (1).pdf](attachment:_draft_%20%281%29.pdf)`,
		},
		{
			name:    "rich_link_body_not_double_escaped",
			storage: `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/><ac:link-body><strong>_draft_ (1).pdf</strong></ac:link-body></ac:link></p>`,
			wantMD:  `[**\_draft_ (1).pdf**](attachment:_draft_%20%281%29.pdf)`,
		},
		{
			name:    "rich_link_body_both_underscores_before_marker",
			storage: `<p><ac:link><ri:attachment ri:filename="_draft_.pdf"/><ac:link-body><strong>_draft_</strong></ac:link-body></ac:link></p>`,
			wantMD:  `[**\_draft\_**](attachment:_draft_.pdf)`,
		},
		{
			name:    "rich_link_body_closing_bracket",
			storage: `<p><ac:link><ri:attachment ri:filename="doc.pdf"/><ac:link-body><strong>a]b</strong></ac:link-body></ac:link></p>`,
			wantMD:  `[**a\]b**](attachment:doc.pdf)`,
		},
		{
			name:    "plain_link_body_not_double_escaped",
			storage: `<p><ac:link><ri:attachment ri:filename="_draft_ (1).pdf"/><ac:link-body>_draft_ (1).pdf</ac:link-body></ac:link></p>`,
			wantMD:  `[\_draft_ (1).pdf](attachment:_draft_%20%281%29.pdf)`,
		},
		{
			name:    "nbsp_filename_default_label",
			storage: "<p><ac:link><ri:attachment ri:filename=\"a\u00a0b.pdf\"/></ac:link></p>",
			wantMD:  `[a b.pdf](attachment:a%C2%A0b.pdf)`,
		},
		{
			name:    "nbsp_filename_matching_plain_body",
			storage: "<p><ac:link><ri:attachment ri:filename=\"a\u00a0b.pdf\"/><ac:plain-text-link-body><![CDATA[a\u00a0b.pdf]]></ac:plain-text-link-body></ac:link></p>",
			wantMD:  `[a b.pdf](attachment:a%C2%A0b.pdf)`,
		},
		{
			name:    "nbsp_filename_custom_label",
			storage: "<p><ac:link><ri:attachment ri:filename=\"a\u00a0b.pdf\"/><ac:plain-text-link-body><![CDATA[Download]]></ac:plain-text-link-body></ac:link></p>",
			wantMD:  `[Download](attachment:a%C2%A0b.pdf)`,
		},
		{
			name:    "special_chars_percent_hash_question",
			storage: `<p><ac:link><ri:attachment ri:filename="100% #1? (v2).pdf"/></ac:link></p>`,
			wantMD:  `[100% #1? (v2).pdf](attachment:100%25%20%231%3F%20%28v2%29.pdf)`,
		},
		{
			name:    "attachment_image_basic",
			storage: `<p><ac:image ac:alt="Diagram"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			wantMD:  `![Diagram](attachment:arch.png)`,
		},
		{
			name:    "attachment_image_escaped_alt",
			storage: `<p><ac:image ac:alt="a]b\c"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			wantMD:  `![a\]b\\c](attachment:arch.png)`,
		},
		{
			name:    "attachment_image_alt_underscores",
			storage: `<p><ac:image ac:alt="A _B_ C"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			wantMD:  `![A \_B\_ C](attachment:arch.png)`,
		},
		{
			name:    "attachment_image_alt_asterisks",
			storage: `<p><ac:image ac:alt="A *B* C"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			wantMD:  `![A \*B\* C](attachment:arch.png)`,
		},
		{
			name:    "attachment_image_alt_backticks_and_tildes",
			storage: "<p><ac:image ac:alt=\"use `cmd` and ~~old~~\"><ri:attachment ri:filename=\"arch.png\"/></ac:image></p>",
			wantMD:  "![use \\`cmd\\` and \\~\\~old\\~\\~](attachment:arch.png)",
		},
		{
			name:    "attachment_image_alt_brackets",
			storage: `<p><ac:image ac:alt="[tag]"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			wantMD:  `![\[tag\]](attachment:arch.png)`,
		},
		{
			name:    "url_image_alt_markdown_delimiters",
			storage: "<p><ac:image ac:alt=\"A _B_ *C* `d` ~~e~~\"><ri:url ri:value=\"https://cdn.example.com/logo.png\"/></ac:image></p>",
			wantMD:  "![A \\_B\\_ \\*C\\* \\`d\\` \\~\\~e\\~\\~](https://cdn.example.com/logo.png)",
		},
		{
			name:    "attachment_image_nbsp_filename",
			storage: "<p><ac:image ac:alt=\"Diagram\"><ri:attachment ri:filename=\"a\u00a0b.png\"/></ac:image></p>",
			wantMD:  `![Diagram](attachment:a%C2%A0b.png)`,
		},
		{
			name:    "filename_with_entity_ampersand",
			storage: `<p><ac:link><ri:attachment ri:filename="report&amp;copy;.pdf"/></ac:link></p>`,
			wantMD:  `[report\&copy;.pdf](attachment:report%26copy;.pdf)`,
		},
		{
			name:    "plain_label_with_html_autolink_and_entity",
			storage: `<p><ac:link><ri:attachment ri:filename="doc.pdf"/><ac:plain-text-link-body><![CDATA[<b>&copy; <https://example.com></b>]]></ac:plain-text-link-body></ac:link></p>`,
			wantMD:  `[\<b\>\&copy; \<https://example.com\>\</b\>](attachment:doc.pdf)`,
		},
		{
			name:    "attachment_image_alt_html_autolink_and_entity",
			storage: `<p><ac:image ac:alt="&lt;b&gt;&amp;copy; &lt;https://example.com&gt;&lt;/b&gt;"><ri:attachment ri:filename="arch.png"/></ac:image></p>`,
			wantMD:  `![\<b\>\&copy; \<https://example.com\>\</b\>](attachment:arch.png)`,
		},
		{
			name:    "url_image_alt_html_autolink_and_entity",
			storage: `<p><ac:image ac:alt="&lt;b&gt;&amp;copy; &lt;https://example.com&gt;&lt;/b&gt;"><ri:url ri:value="https://cdn.example.com/logo.png"/></ac:image></p>`,
			wantMD:  `![\<b\>\&copy; \<https://example.com\>\</b\>](https://cdn.example.com/logo.png)`,
		},
	}

	for _, op := range optPairs {
		t.Run(op.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					md, err := StorageToMarkdown(tc.storage, op.toMD)
					if err != nil {
						t.Fatalf("StorageToMarkdown: %v", err)
					}
					if md != tc.wantMD {
						t.Fatalf("Markdown mismatch:\n--- got ---\n%q\n--- want ---\n%q", md, tc.wantMD)
					}
					ed, err := CheckMarkdownEditable(tc.storage, op.toMD, op.toStorage)
					if err != nil {
						t.Fatalf("CheckMarkdownEditable: %v", err)
					}
					if !ed.Editable {
						rt, _ := MarkdownToStorage(md, op.toStorage)
						t.Fatalf("expected Editable=true, got false (reasons=%v)\nmd: %q\nrt: %s", ed.Reasons, md, rt)
					}
					if ed.FirstDiff != nil {
						t.Fatalf("expected FirstDiff=nil, got %+v", ed.FirstDiff)
					}
				})
			}
		})
	}
}

func TestIsBlockContainerSibling(t *testing.T) {
	trueTags := []string{
		"ul", "ol", "ac:task-list", "table", "blockquote", "pre", "hr",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"ac:layout", "ac:layout-section", "ac:layout-cell",
		"TABLE", " H3 ",
	}
	for _, tag := range trueTags {
		if !isBlockContainerSibling(&Node{Kind: ElementNode, Name: tag}) {
			t.Errorf("isBlockContainerSibling(%q) = false, want true", tag)
		}
	}

	falseTags := []string{"p", "span", "strong", "em", "a", "br", "ac:link", "ac:image", "div"}
	for _, tag := range falseTags {
		if isBlockContainerSibling(&Node{Kind: ElementNode, Name: tag}) {
			t.Errorf("isBlockContainerSibling(%q) = true, want false", tag)
		}
	}

	if isBlockContainerSibling(nil) {
		t.Error("isBlockContainerSibling(nil) = true, want false")
	}
	if isBlockContainerSibling(&Node{Kind: TextNode, Text: "text"}) {
		t.Error("isBlockContainerSibling(TextNode) = true, want false")
	}

	macroCases := []struct {
		name string
		want bool
	}{
		{name: "code", want: true},
		{name: "CODE", want: true},
		{name: "info", want: true},
		{name: "expand", want: true},
		{name: "toc", want: true},
		{name: "", want: true},
		{name: "status", want: false},
		{name: "STATUS", want: false},
		{name: "jira", want: false},
		{name: " Jira ", want: false},
		{name: "anchor", want: false},
		{name: "Anchor", want: false},
	}
	for _, tc := range macroCases {
		var attrs []Attr
		if tc.name != "" {
			attrs = []Attr{{Name: "ac:name", Value: tc.name}}
		}
		got := isBlockContainerSibling(&Node{Kind: ElementNode, Name: "ac:structured-macro", Attrs: attrs})
		if got != tc.want {
			t.Errorf("isBlockContainerSibling(macro %q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCollectLossyReasonsCrossPageAttachmentAndAnchor(t *testing.T) {
	toMD := StorageToMarkdownOptions{BaseURL: "https://wiki.example.com", SpaceKey: "DEV"}
	toStorage := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "123"}

	cases := []struct {
		name       string
		storage    string
		wantReason string
	}{
		{
			name:       "cross_page_attachment_link_with_ri_page",
			storage:    `<p><ac:link><ri:attachment ri:filename="spec.pdf"><ri:page ri:content-title="Other Page" ri:space-key="DEV"/></ri:attachment></ac:link></p>`,
			wantReason: "cross-page attachment reference",
		},
		{
			name:       "cross_page_attachment_image_with_ri_page",
			storage:    `<p><ac:image ac:alt="Diagram"><ri:attachment ri:filename="arch.png"><ri:page ri:content-title="Other Page" ri:space-key="DEV"/></ri:attachment></ac:image></p>`,
			wantReason: "cross-page attachment reference",
		},
		{
			name:       "cross_page_attachment_link_with_ri_blog_post_case_insensitive",
			storage:    `<p><ac:link><ri:attachment ri:filename="notes.pdf"><RI:BLOG-POST ri:content-title="Release" ri:posting-day="2026-01-01"/></ri:attachment></ac:link></p>`,
			wantReason: "cross-page attachment reference",
		},
		{
			name:       "ac_link_with_section_anchor",
			storage:    `<p><ac:link ac:anchor="Overview"><ri:page ri:content-title="Architecture" ri:space-key="DEV"/></ac:link></p>`,
			wantReason: "page section anchor",
		},
		{
			name:       "ac_link_same_page_section_anchor",
			storage:    `<p><ac:link ac:anchor="Summary"><ac:plain-text-link-body><![CDATA[Jump]]></ac:plain-text-link-body></ac:link></p>`,
			wantReason: "page section anchor",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, err := ParseStorage(tc.storage)
			if err != nil {
				t.Fatalf("ParseStorage: %v", err)
			}
			reasons := collectLossyReasons(root)
			if !strings.Contains(strings.Join(reasons, ", "), tc.wantReason) {
				t.Fatalf("collectLossyReasons = %v, want %q", reasons, tc.wantReason)
			}
			ed, err := CheckMarkdownEditable(tc.storage, toMD, toStorage)
			if err != nil {
				t.Fatalf("CheckMarkdownEditable: %v", err)
			}
			if ed.Editable {
				t.Fatalf("expected Editable=false for %s", tc.name)
			}
			if !strings.Contains(strings.Join(ed.Reasons, ", "), tc.wantReason) {
				t.Fatalf("Editability.Reasons = %v, want %q", ed.Reasons, tc.wantReason)
			}
		})
	}

	t.Run("same_page_attachment_and_blank_anchor_not_flagged", func(t *testing.T) {
		xml := `<p><ac:link><ri:attachment ri:filename="local.pdf"/></ac:link><ac:link ac:anchor="   "><ri:page ri:content-title="Other" ri:space-key="DEV"/></ac:link></p>`
		root, err := ParseStorage(xml)
		if err != nil {
			t.Fatalf("ParseStorage: %v", err)
		}
		if reasons := collectLossyReasons(root); len(reasons) != 0 {
			t.Fatalf("expected no lossy reasons, got %v", reasons)
		}
	})
}
