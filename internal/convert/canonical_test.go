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
