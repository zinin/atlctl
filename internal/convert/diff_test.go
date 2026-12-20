package convert

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func assertSingleLineSanitized(t *testing.T, label, s string) {
	t.Helper()
	for _, r := range s {
		if r == '\n' || r == '\r' || r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			t.Errorf("%s contains unsanitized control/newline rune %U in %q", label, r, s)
		}
	}
}

func TestFindFirstDiffSectionAndBlockPath(t *testing.T) {
	toMD := StorageToMarkdownOptions{BaseURL: "https://wiki.example.com", SpaceKey: "DEV", PageID: "123456"}
	toStorage := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "123456"}

	storage := `<h2>8. Next steps</h2><ol><li><p>First</p></li><li><p>Second</p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter></ac:structured-macro></li></ol>`
	ed, err := CheckMarkdownEditable(storage, toMD, toStorage)
	if err != nil {
		t.Fatalf("CheckMarkdownEditable: %v", err)
	}
	if ed.Editable {
		t.Fatal("expected Editable=false")
	}
	if ed.FirstDiff == nil {
		t.Fatal("expected non-nil FirstDiff")
	}
	for _, want := range []string{`section "8. Next steps"`, `ordered list 1`, `item 2`} {
		if !strings.Contains(ed.FirstDiff.Location, want) {
			t.Errorf("FirstDiff.Location = %q, want substring %q", ed.FirstDiff.Location, want)
		}
	}
	if ed.FirstDiff.Before == ed.FirstDiff.After {
		t.Fatalf("expected Before != After, both %q", ed.FirstDiff.Before)
	}
	if !strings.Contains(ed.FirstDiff.Before, "status") {
		t.Errorf("FirstDiff.Before = %q, expected to mention status", ed.FirstDiff.Before)
	}
	if !strings.Contains(ed.FirstDiff.After, "[OK]") {
		t.Errorf("FirstDiff.After = %q, expected to mention [OK]", ed.FirstDiff.After)
	}

	t.Run("heading mismatch preserves prior section", func(t *testing.T) {
		orig, err := ParseStorage(`<h2>Intro</h2><p>Body</p><h3>Expected</h3>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<h2>Intro</h2><p>Body</p><h3>Actual</h3>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != `section "Intro" > heading 1` {
			t.Errorf("Location = %q, want %q", d.Location, `section "Intro" > heading 1`)
		}
		if d.Before != "Expected" || d.After != "Actual" {
			t.Errorf("Before=%q After=%q, want Expected/Actual", d.Before, d.After)
		}
	})

	t.Run("transparent wrappers omitted from path", func(t *testing.T) {
		orig, err := ParseStorage(`<table><tbody><tr><td>A</td></tr><tr><td>B</td></tr></tbody></table>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<table><tbody><tr><td>A</td></tr><tr><td>C</td></tr></tbody></table>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "table 1 > row 2 > cell 1" {
			t.Errorf("Location = %q, want %q", d.Location, "table 1 > row 2 > cell 1")
		}
		if d.Before != "B" || d.After != "C" {
			t.Errorf("Before=%q After=%q, want B/C", d.Before, d.After)
		}

		origTask, err := ParseStorage(`<ac:task-list><ac:task><ac:task-status>incomplete</ac:task-status><ac:task-body><p>One</p><p>Two</p></ac:task-body></ac:task></ac:task-list>`)
		if err != nil {
			t.Fatalf("ParseStorage(origTask): %v", err)
		}
		rtTask, err := ParseStorage(`<ac:task-list><ac:task><ac:task-status>incomplete</ac:task-status><ac:task-body><p>One</p><p>Three</p></ac:task-body></ac:task></ac:task-list>`)
		if err != nil {
			t.Fatalf("ParseStorage(rtTask): %v", err)
		}
		dt := findFirstDiff(Canonicalize(origTask, nil), Canonicalize(rtTask, nil))
		if dt == nil {
			t.Fatal("expected non-nil task diff")
		}
		if dt.Location != "task list 1 > task 1 > paragraph 2" {
			t.Errorf("Location = %q, want %q", dt.Location, "task list 1 > task 1 > paragraph 2")
		}

		// Multiple table section wrappers preserve continuous row counting under table.
		origMulti := &Node{
			Kind: ElementNode,
			Name: syntheticRootTag,
			Children: []*Node{{
				Kind: ElementNode,
				Name: "table",
				Children: []*Node{
					{Kind: ElementNode, Name: "thead", Children: []*Node{{Kind: ElementNode, Name: "tr", Children: []*Node{{Kind: ElementNode, Name: "th", Children: []*Node{{Kind: TextNode, Text: "H"}}}}}}},
					{Kind: ElementNode, Name: "tbody", Children: []*Node{{Kind: ElementNode, Name: "tr", Children: []*Node{{Kind: ElementNode, Name: "td", Children: []*Node{{Kind: TextNode, Text: "Old"}}}}}}},
				},
			}},
		}
		rtMulti := &Node{
			Kind: ElementNode,
			Name: syntheticRootTag,
			Children: []*Node{{
				Kind: ElementNode,
				Name: "table",
				Children: []*Node{
					{Kind: ElementNode, Name: "thead", Children: []*Node{{Kind: ElementNode, Name: "tr", Children: []*Node{{Kind: ElementNode, Name: "th", Children: []*Node{{Kind: TextNode, Text: "H"}}}}}}},
					{Kind: ElementNode, Name: "tbody", Children: []*Node{{Kind: ElementNode, Name: "tr", Children: []*Node{{Kind: ElementNode, Name: "td", Children: []*Node{{Kind: TextNode, Text: "New"}}}}}}},
				},
			}},
		}
		dm := findFirstDiff(origMulti, rtMulti)
		if dm == nil {
			t.Fatal("expected non-nil multi-wrapper table diff")
		}
		if dm.Location != "table 1 > row 2 > cell 1" {
			t.Errorf("Location = %q, want %q", dm.Location, "table 1 > row 2 > cell 1")
		}
	})
}

func TestFindFirstDiffTopLevelWithoutHeading(t *testing.T) {
	toMD := StorageToMarkdownOptions{BaseURL: "https://wiki.example.com", SpaceKey: "DEV", PageID: "123456"}
	toStorage := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "123456"}

	t.Run("single top-level toc macro", func(t *testing.T) {
		ed, err := CheckMarkdownEditable(`<ac:structured-macro ac:name="toc"/>`, toMD, toStorage)
		if err != nil {
			t.Fatalf("CheckMarkdownEditable: %v", err)
		}
		if ed.Editable {
			t.Fatal("expected Editable=false")
		}
		if ed.FirstDiff == nil {
			t.Fatal("expected non-nil FirstDiff")
		}
		if ed.FirstDiff.Location != `macro "toc" 1` {
			t.Errorf("Location = %q, want %q", ed.FirstDiff.Location, `macro "toc" 1`)
		}
		if !strings.Contains(ed.FirstDiff.Before, "toc") {
			t.Errorf("Before = %q, expected to contain toc", ed.FirstDiff.Before)
		}
		if !strings.Contains(ed.FirstDiff.After, "[toc]") {
			t.Errorf("After = %q, expected to contain [toc]", ed.FirstDiff.After)
		}
		if ed.FirstDiff.Before == ed.FirstDiff.After {
			t.Fatalf("expected Before != After, both %q", ed.FirstDiff.Before)
		}
	})

	t.Run("extra top-level element on original", func(t *testing.T) {
		orig, err := ParseStorage(`<p>Keep</p><p>Dropped</p>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<p>Keep</p>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "paragraph 2" {
			t.Errorf("Location = %q, want %q", d.Location, "paragraph 2")
		}
		if d.After != "(missing)" {
			t.Errorf("After = %q, want (missing)", d.After)
		}
		if !strings.Contains(d.Before, "Dropped") {
			t.Errorf("Before = %q, want substring Dropped", d.Before)
		}
	})

	t.Run("extra top-level element on round-trip", func(t *testing.T) {
		orig, err := ParseStorage(`<p>Keep</p>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<p>Keep</p><hr/>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "divider 1" {
			t.Errorf("Location = %q, want %q", d.Location, "divider 1")
		}
		if d.Before != "(missing)" {
			t.Errorf("Before = %q, want (missing)", d.Before)
		}
		if d.After != "<hr/>" {
			t.Errorf("After = %q, want <hr/>", d.After)
		}
	})

	t.Run("extra bare top-level text falls back to document", func(t *testing.T) {
		orig := &Node{
			Kind:     ElementNode,
			Name:     syntheticRootTag,
			Children: []*Node{{Kind: TextNode, Text: "orphan"}},
		}
		rt := &Node{Kind: ElementNode, Name: syntheticRootTag}
		d := findFirstDiff(orig, rt)
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "document" {
			t.Errorf("Location = %q, want %q", d.Location, "document")
		}
		if d.Before != "orphan" || d.After != "(missing)" {
			t.Errorf("Before=%q After=%q, want orphan/(missing)", d.Before, d.After)
		}

		dRev := findFirstDiff(rt, orig)
		if dRev == nil {
			t.Fatal("expected non-nil reverse diff")
		}
		if dRev.Location != "document" {
			t.Errorf("Location = %q, want %q", dRev.Location, "document")
		}
		if dRev.Before != "(missing)" || dRev.After != "orphan" {
			t.Errorf("Before=%q After=%q, want (missing)/orphan", dRev.Before, dRev.After)
		}
	})
}

func TestFindFirstDiffLongPrefixAndAttrDiffAndSanitization(t *testing.T) {
	t.Run("long shared prefix windows around divergence", func(t *testing.T) {
		prefix := strings.Repeat("a", 150)
		orig, err := ParseStorage(`<p>` + prefix + `12345ALPHA_TAIL</p>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<p>` + prefix + `12345BETA_TAIL</p>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "paragraph 1" {
			t.Errorf("Location = %q, want paragraph 1", d.Location)
		}
		if d.Before == d.After {
			t.Fatalf("expected Before != After, both %q", d.Before)
		}
		if n := utf8.RuneCountInString(d.Before); n > 120 {
			t.Errorf("Before length = %d runes, want <= 120: %q", n, d.Before)
		}
		if n := utf8.RuneCountInString(d.After); n > 120 {
			t.Errorf("After length = %d runes, want <= 120: %q", n, d.After)
		}
		if !strings.HasPrefix(d.Before, "…") || !strings.HasPrefix(d.After, "…") {
			t.Errorf("expected both snippets to start with ellipsis, got Before=%q After=%q", d.Before, d.After)
		}
		if !strings.Contains(d.Before, "ALPHA_TAIL") || !strings.Contains(d.After, "BETA_TAIL") {
			t.Errorf("expected diverging tails in snippets, got Before=%q After=%q", d.Before, d.After)
		}
	})

	t.Run("attribute-only diff past rune 120 shows opening-tag attr difference", func(t *testing.T) {
		longAlt := strings.Repeat("x", 130)
		orig, err := ParseStorage(`<p><ac:image ac:alt="` + longAlt + `" ac:width="300"><ri:attachment ri:filename="diagram.png"/></ac:image></p>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<p><ac:image ac:alt="` + longAlt + `"><ri:attachment ri:filename="diagram.png"/></ac:image></p>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "paragraph 1 > image 1" {
			t.Errorf("Location = %q, want %q", d.Location, "paragraph 1 > image 1")
		}
		if d.Before == d.After {
			t.Fatalf("expected Before != After, both %q", d.Before)
		}
		if n := utf8.RuneCountInString(d.Before); n > 120 {
			t.Errorf("Before length = %d runes, want <= 120: %q", n, d.Before)
		}
		if n := utf8.RuneCountInString(d.After); n > 120 {
			t.Errorf("After length = %d runes, want <= 120: %q", n, d.After)
		}
		if !strings.Contains(d.Before, `ac:width="300"`) {
			t.Errorf("Before = %q, expected to contain ac:width=\"300\"", d.Before)
		}
	})

	t.Run("untrusted macro name and heading sanitized with OneLine", func(t *testing.T) {
		orig := &Node{
			Kind: ElementNode,
			Name: syntheticRootTag,
			Children: []*Node{
				{
					Kind:     ElementNode,
					Name:     "h2",
					Children: []*Node{{Kind: TextNode, Text: "Sec\n\x07\u0085Title"}},
				},
				{
					Kind:  ElementNode,
					Name:  "ac:structured-macro",
					Attrs: []Attr{{Name: "ac:name", Value: "bad\n\x07macro"}},
				},
			},
		}
		rt := &Node{
			Kind: ElementNode,
			Name: syntheticRootTag,
			Children: []*Node{
				{
					Kind:     ElementNode,
					Name:     "h2",
					Children: []*Node{{Kind: TextNode, Text: "Sec\n\x07\u0085Title"}},
				},
			},
		}
		d := findFirstDiff(orig, rt)
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		assertSingleLineSanitized(t, "Location", d.Location)
		assertSingleLineSanitized(t, "Before", d.Before)
		assertSingleLineSanitized(t, "After", d.After)
		if !strings.Contains(d.Location, "macro") {
			t.Errorf("Location = %q, expected macro segment", d.Location)
		}
	})

	t.Run("whitespace-only diff in code body does not collide", func(t *testing.T) {
		orig, err := ParseStorage(`<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[line1

line2]]></ac:plain-text-body></ac:structured-macro>`)
		if err != nil {
			t.Fatalf("ParseStorage(orig): %v", err)
		}
		rt, err := ParseStorage(`<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[line1
line2]]></ac:plain-text-body></ac:structured-macro>`)
		if err != nil {
			t.Fatalf("ParseStorage(rt): %v", err)
		}
		d := findFirstDiff(Canonicalize(orig, nil), Canonicalize(rt, nil))
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "code block 1" {
			t.Errorf("Location = %q, want code block 1", d.Location)
		}
		if d.Before == d.After {
			t.Fatalf("expected Before != After for whitespace-only diff, both %q", d.Before)
		}
		assertSingleLineSanitized(t, "Before", d.Before)
		assertSingleLineSanitized(t, "After", d.After)
	})

	t.Run("text node looking like XML element does not collide with element node", func(t *testing.T) {
		orig := &Node{
			Kind:     ElementNode,
			Name:     syntheticRootTag,
			Children: []*Node{{Kind: TextNode, Text: "<p>hello</p>"}},
		}
		rt := &Node{
			Kind: ElementNode,
			Name: syntheticRootTag,
			Children: []*Node{{
				Kind:     ElementNode,
				Name:     "p",
				Children: []*Node{{Kind: TextNode, Text: "hello"}},
			}},
		}
		d := findFirstDiff(orig, rt)
		if d == nil {
			t.Fatal("expected non-nil diff")
		}
		if d.Location != "document" {
			t.Errorf("Location = %q, want document", d.Location)
		}
		if d.Before == d.After {
			t.Fatalf("expected Before != After, both %q", d.Before)
		}
	})

	t.Run("two differing root text nodes return non-nil diff", func(t *testing.T) {
		orig := &Node{Kind: TextNode, Text: "before text"}
		rt := &Node{Kind: TextNode, Text: "after text"}
		d := findFirstDiff(orig, rt)
		if d == nil {
			t.Fatal("expected non-nil diff for differing TextNodes")
		}
		if d.Location != "document" {
			t.Errorf("Location = %q, want document", d.Location)
		}
		if d.Before != "before text" || d.After != "after text" {
			t.Errorf("Before=%q After=%q, want before text / after text", d.Before, d.After)
		}
	})

	t.Run("formatDiffPair bounds large element vs text node", func(t *testing.T) {
		children := make([]*Node, 0, 20000)
		for i := 0; i < 20000; i++ {
			children = append(children, &Node{
				Kind:     ElementNode,
				Name:     "span",
				Children: []*Node{{Kind: TextNode, Text: "x"}},
			})
		}
		largeElem := &Node{Kind: ElementNode, Name: "div", Children: children}
		textNode := &Node{Kind: TextNode, Text: "plain text"}

		before, after := formatDiffPair(largeElem, textNode, maxDiffSnippetRunes)
		if before == after {
			t.Fatalf("expected distinct snippets, both %q", before)
		}
		if n := utf8.RuneCountInString(before); n > maxDiffSnippetRunes {
			t.Errorf("before length = %d runes, want <= %d", n, maxDiffSnippetRunes)
		}
		if n := utf8.RuneCountInString(after); n > maxDiffSnippetRunes {
			t.Errorf("after length = %d runes, want <= %d", n, maxDiffSnippetRunes)
		}
		if !strings.HasPrefix(before, "<div") || after != "plain text" {
			t.Errorf("unexpected snippets: before=%q after=%q", before, after)
		}

		// Also verify compactNodeByteLimit caps serialization in both node orders.
		rawBefore, _ := formatDiffPair(largeElem, textNode, 0)
		if len(rawBefore) > compactNodeByteLimit+64 {
			t.Errorf("expected ElementNode serialization bounded by compactNodeByteLimit (%d), got %d bytes", compactNodeByteLimit, len(rawBefore))
		}
		_, rawAfter := formatDiffPair(textNode, largeElem, 0)
		if len(rawAfter) > compactNodeByteLimit+64 {
			t.Errorf("expected reversed ElementNode serialization bounded by compactNodeByteLimit (%d), got %d bytes", compactNodeByteLimit, len(rawAfter))
		}
	})

	t.Run("formatDiffPair disambiguates literal (missing) text node from nil", func(t *testing.T) {
		literalMissing := &Node{Kind: TextNode, Text: "(missing)"}

		before, after := formatDiffPair(nil, literalMissing, maxDiffSnippetRunes)
		if before != "(missing)" || after != `"(missing)"` {
			t.Errorf("nil vs literal (missing): got before=%q after=%q, want (missing) / \"(missing)\"", before, after)
		}

		beforeRev, afterRev := formatDiffPair(literalMissing, nil, maxDiffSnippetRunes)
		if beforeRev != `"(missing)"` || afterRev != "(missing)" {
			t.Errorf("literal (missing) vs nil: got before=%q after=%q, want \"(missing)\" / (missing)", beforeRev, afterRev)
		}
	})
}

func TestDiffLostElements(t *testing.T) {
	t.Run("macro removal counts", func(t *testing.T) {
		cur := `<ac:structured-macro ac:name="toc"/>
			<ac:structured-macro ac:name="TOC"/>
			<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[a]]></ac:plain-text-body></ac:structured-macro>
			<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[b]]></ac:plain-text-body></ac:structured-macro>
			<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[c]]></ac:plain-text-body></ac:structured-macro>`
		next := `<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[a]]></ac:plain-text-body></ac:structured-macro>`

		got, err := DiffLostElements(cur, next)
		if err != nil {
			t.Fatalf("DiffLostElements: %v", err)
		}
		want := []string{
			`will remove 2 of 3 macro "code"`,
			`will remove macro "toc" (2)`,
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}

		// Increasing macro count emits no warning.
		curOne := `<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[a]]></ac:plain-text-body></ac:structured-macro>`
		nextTwo := curOne + curOne
		gotInc, err := DiffLostElements(curOne, nextTwo)
		if err != nil {
			t.Fatalf("DiffLostElements(increase): %v", err)
		}
		if len(gotInc) != 0 {
			t.Fatalf("expected no warnings when macro count increases, got %#v", gotInc)
		}
	})

	t.Run("non-macro counting rules and deterministic sort", func(t *testing.T) {
		cur := `
			<table>
				<colgroup><col style="width:50px"/><col style="width:50px"/></colgroup>
				<col style="width:20px"/>
				<tbody>
					<tr><td colspan="2" rowspan="3">Merged</td><td><table><tbody><tr><td>Inner</td></tr></tbody></table></td></tr>
				</tbody>
			</table>
			<ac:structured-macro ac:name="code" ac:macro-id="m1" ac:schema-version="1">
				<ac:parameter ac:name="linenumbers">true</ac:parameter>
				<ac:parameter ac:name="theme">Midnight</ac:parameter>
				<ac:parameter ac:name="title">demo.go</ac:parameter>
				<ac:parameter ac:name="collapse">true</ac:parameter>
				<ac:parameter ac:name="language">unknownlang</ac:parameter>
				<ac:plain-text-body><![CDATA[x]]></ac:plain-text-body>
			</ac:structured-macro>
			<ac:structured-macro ac:name="info">
				<ac:parameter ac:name="title">Keep</ac:parameter>
				<ac:parameter ac:name="icon">false</ac:parameter>
				<ac:parameter ac:name="extra">1</ac:parameter>
				<ac:rich-text-body><p>Info</p></ac:rich-text-body>
			</ac:structured-macro>
			<ac:layout><ac:layout-section><ac:layout-cell><p>A</p></ac:layout-cell></ac:layout-section><ac:layout-section><ac:layout-cell><p>B</p></ac:layout-cell></ac:layout-section></ac:layout>
			<ac:layout-section><ac:layout-cell><p>Bare</p></ac:layout-cell></ac:layout-section>
			<p>
				<ac:inline-comment-marker ac:ref="r1">c</ac:inline-comment-marker>
				<ac:placeholder>p</ac:placeholder>
				<time datetime="2026-12-01"/>
				<ac:emoticon ac:name="tick"/>
				<u>u</u><sub>sub</sub><sup>sup</sup>
				<font color="red">f</font>
				<span style="color:red">s</span>
				<span style="text-decoration: line-through;">ok-strike</span>
				<span data-local-id="ignored-only">ok-invisible</span>
				<ac:image ac:alt="Diagram" ac:width="300" ac:align="center"><ri:attachment ri:filename="a.png"/></ac:image>
				<ac:image ac:alt="Plain" ac:local-id="ignored"><ri:attachment ri:filename="b.png"/></ac:image>
			</p>
			<ac:task-list><ac:task><ac:task-body><span class="placeholder-inline-tasks">Task</span></ac:task-body></ac:task></ac:task-list>
			<pre>preformatted</pre>
		`
		got, err := DiffLostElements(cur, `<p>Replaced</p>`)
		if err != nil {
			t.Fatalf("DiffLostElements: %v", err)
		}
		if !slices.IsSorted(got) {
			t.Fatalf("expected deterministically sorted output, got %#v", got)
		}

		want := []string{
			`will remove code macro parameters (1)`,
			`will remove code macro with collapse parameter (1)`,
			`will remove code macro with title (1)`,
			`will remove code macro with unsupported language (1)`,
			`will remove date (time) (1)`,
			`will remove emoticon (1)`,
			`will remove image attributes (1)`,
			`will remove info macro parameters (1)`,
			`will remove inline comments (1)`,
			`will remove macro "code" (1)`,
			`will remove macro "info" (1)`,
			`will remove merged table cells (1)`,
			`will remove nested table (1)`,
			`will remove page layout (2)`,
			`will remove preformatted block (pre) (1)`,
			`will remove table column widths (colgroup) (2)`,
			`will remove template placeholder (1)`,
			`will remove text color/styling (2)`,
			`will remove underline/subscript/superscript (3)`,
		}
		if !slices.Equal(got, want) {
			t.Fatalf("warnings mismatch:\ngot:  %#v\nwant: %#v", got, want)
		}
	})

	t.Run("invisible editor attrs ignored", func(t *testing.T) {
		cur := `<p><span data-uuid="u1" contenteditable="false">Hi</span><ac:image ac:alt="A" data-mce-resize="false"><ri:attachment ri:filename="a.png"/></ac:image></p><table><tbody><tr><td colspan="1" rowspan="1">A</td></tr></tbody></table>`
		got, err := DiffLostElements(cur, `<p>Hi</p>`)
		if err != nil {
			t.Fatalf("DiffLostElements: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected no warnings for invisibleEditorAttrs and span=1 only, got %#v", got)
		}
	})

	t.Run("unnamed macro and supported code language", func(t *testing.T) {
		cur := `<ac:structured-macro/><ac:structured-macro ac:name="code"><ac:parameter ac:name="language">golang</ac:parameter><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro>`
		got, err := DiffLostElements(cur, `<p>ok</p>`)
		if err != nil {
			t.Fatalf("DiffLostElements: %v", err)
		}
		want := []string{
			`will remove macro "code" (1)`,
			`will remove macro "unknown" (1)`,
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("untrusted macro name sanitized with OneLine", func(t *testing.T) {
		// End-to-end DiffLostElements with XML-valid newline + C1 control char.
		cur := `<ac:structured-macro ac:name="bad&#10;&#x85;macro"/>`
		got, err := DiffLostElements(cur, `<p>ok</p>`)
		if err != nil {
			t.Fatalf("DiffLostElements: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 warning, got %#v", got)
		}
		assertSingleLineSanitized(t, "warning", got[0])
		want := "will remove macro \"bad \uFFFDmacro\" (1)"
		if got[0] != want {
			t.Fatalf("got %q, want %q", got[0], want)
		}

		// Direct countLossyElements with C0 control char (bad\n\x07macro) matching AST sanitization.
		counts := countLossyElements(&Node{
			Kind: ElementNode,
			Name: syntheticRootTag,
			Children: []*Node{{
				Kind:  ElementNode,
				Name:  "ac:structured-macro",
				Attrs: []Attr{{Name: "ac:name", Value: "bad\n\x07macro"}},
			}},
		})
		wantKey := "macro \"bad \uFFFDmacro\""
		if counts[wantKey] != 1 || len(counts) != 1 {
			t.Fatalf("countLossyElements = %#v, want single key %q: 1", counts, wantKey)
		}
		for k := range counts {
			assertSingleLineSanitized(t, "count key", k)
		}
	})

	t.Run("parse error on oversized storage", func(t *testing.T) {
		oversized := strings.Repeat("a", MaxStorageBytes+1)
		got, err := DiffLostElements(oversized, `<p>ok</p>`)
		if err == nil || got != nil {
			t.Fatalf("expected (nil, err) for oversized curStorage, got (%#v, %v)", got, err)
		}
		got, err = DiffLostElements(`<p>ok</p>`, oversized)
		if err == nil || got != nil {
			t.Fatalf("expected (nil, err) for oversized newStorage, got (%#v, %v)", got, err)
		}
	})

	t.Run("cross_page_attachment_and_section_anchor", func(t *testing.T) {
		cur := `<p>` +
			`<ac:link><ri:attachment ri:filename="spec.pdf"><ri:page ri:content-title="Other" ri:space-key="DEV"/></ri:attachment></ac:link>` +
			`<ac:image ac:alt="Diagram"><ri:attachment ri:filename="img.png"><RI:BLOG-POST ri:content-title="Post" ri:posting-day="2026-01-01"/></ri:attachment></ac:image>` +
			`<ac:link ac:anchor="sec1"><ri:page ri:content-title="Other" ri:space-key="DEV"/></ac:link>` +
			`<ac:link ac:anchor="sec2"><ac:plain-text-link-body><![CDATA[Jump]]></ac:plain-text-link-body></ac:link>` +
			`<ac:link><ri:attachment ri:filename="local.pdf"/></ac:link>` +
			`<ac:link ac:anchor="   "><ri:page ri:content-title="Other" ri:space-key="DEV"/></ac:link>` +
			`</p>`
		got, err := DiffLostElements(cur, `<p>Replaced</p>`)
		if err != nil {
			t.Fatalf("DiffLostElements: %v", err)
		}
		want := []string{
			`will remove cross-page attachment reference (2)`,
			`will remove page section anchor (2)`,
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}

		// Same-page attachments and blank anchors produce no warnings.
		localOnly := `<p><ac:link><ri:attachment ri:filename="local.pdf"/></ac:link><ac:image><ri:attachment ri:filename="img.png"/></ac:image><ac:link ac:anchor=" "><ri:page ri:content-title="P"/></ac:link></p>`
		gotLocal, err := DiffLostElements(localOnly, `<p>Replaced</p>`)
		if err != nil {
			t.Fatalf("DiffLostElements(localOnly): %v", err)
		}
		if len(gotLocal) != 0 {
			t.Fatalf("expected no warnings for same-page attachments and blank anchors, got %#v", gotLocal)
		}
	})
}
