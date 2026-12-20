# Confluence Markdown Round-Trip Fidelity, Diagnostics, `--replace-body`, Offline `wiki convert`, and `attachment:` Links Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ensure Confluence pages created by `atlctl` from Markdown reliably round-trip through `CheckMarkdownEditable`, report exact first-mismatch diagnostics when round-trip fails, add `--replace-body` and offline `atlctl wiki convert`, and support `pageId`-free `attachment:` links/images.

**Architecture:** Fix `StorageToMarkdown` (`internal/convert/storage_to_md.go`) by switching from the custom `\x1e` newline marker to `html-to-markdown/v2`'s `marker.MarkerCodeBlockNewline`, overriding `blockquote` with marker-aware quoting and pre-prefix `ctx.UnEscapeContent`, fixing `ac:task-body`/`renderTableCell`/`normalizeOutsideFences`, and unifying `attachment:` encoding/decoding. Extend `internal/convert` canonicalization (`unwrapBlockSeparatedParagraphs`) and add `internal/convert/diff.go` for `RoundTripDiff` and `DiffLostElements`, then wire diagnostics, `--replace-body`, and offline `wiki convert` cleanly through `internal/output` and `internal/cli`.

**Tech Stack:** Go 1.27 (`encoding/xml`, `golang.org/x/net/html`), `github.com/JohannesKaufmann/html-to-markdown/v2@v2.5.2`, `github.com/yuin/goldmark@v1.8.7`, `github.com/spf13/cobra`.

**Spec:** `docs/superpowers/specs/2026-12-20-wiki-markdown-roundtrip-design.md`

## Global Constraints

- `internal/convert` is a pure domain package: MUST NEVER print to stdout/stderr or know about CLI flags (may import `internal/output` for typed errors and `output.OneLine`).
- `internal/output` MUST NOT import any other `internal/*` package.
- `internal/cli` is the sole layer knowing CLI flags, printing, stderr hints, and `--yes` wiring.
- All fixtures and corpus documents MUST be 100% synthetic (no real URLs, keys, page IDs, names, or tokens).
- Offline `wiki convert` MUST NEVER perform HTTP calls or require a token; without explicit `--profile`, it MUST NOT load `config.yaml`; with explicit `--profile`, it MUST read `config.yaml` via `loadConfigFile()` ignoring `ATLCTL_PROFILE`/`ATLCTL_URL`/`ATLCTL_TOKEN`/`ATLCTL_PRODUCT`.
- Preserve existing JSON keys (`markdown_editable`, `markdown_editable_reasons`, existing `error` fields); omit new optional fields when empty (`omitempty`).
- Do NOT bump version numbers (`CHANGELOG.md` entries go under `## [Unreleased]`).
- All checks from `AGENTS.md` must pass: `gofmt -l .`, `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `CGO_ENABLED=0 go build ./cmd/atlctl`, `node --test tests/opencode/plugin.test.mjs`, `agy plugin validate .`.

## Review Focus

1. **Deeply nested containers with blank lines and NBSP inside fenced code (`ol > li > callout > ul > li > code` containing `\n\n` and `\u00a0`):** `normalizeOutsideFences` must recognize the deeply nested fence and preserve both blank lines and `\u00a0` verbatim. *(Pinned in Task 1 & Task 5.)*
2. **Rich vs plain attachment labels with Markdown punctuation (`[**_draft_ (1).pdf**](attachment:_draft_%20%281%29.pdf)` vs `[_draft_ (1).pdf](attachment:_draft_%20%281%29.pdf)`):** Backslash-escaping must apply only to plain labels (`filename` / `ac:plain-text-link-body`), never double-escaping rich `<ac:link-body>` markup. *(Pinned in Task 3.)*
3. **Offline `wiki convert` isolation from ambient environment variables:** `ATLCTL_URL`/`ATLCTL_TOKEN`/`ATLCTL_PRODUCT` and `ATLCTL_PROFILE` must never hijack `wiki convert --profile work` or fail `wiki convert` when no `config.yaml` exists. *(Pinned in Task 7.)*
4. **`--replace-body` edge cases (`--format storage` rejected pre-network with exit 2; no-op canonical match exits 0 without PUT; unparseable storage falls back to warning instead of crashing preview):** Verified in both domain and CLI layers. *(Pinned in Task 4 & Task 6.)*
5. **`findFirstDiff` on >120-rune shared prefixes, attribute-only diffs past rune 120, and untrusted control characters/newlines in `ac:name`:** Must always return non-empty single-line sanitized `Location` and strictly distinct `Before != After` within 120 runes. *(Pinned in Task 4.)*

## File Structure

- `internal/convert/storage_to_md.go` — `marker.MarkerCodeBlockNewline`, `blockquote`/`callout` rendering with `ctx.UnEscapeContent` + `prefixQuoteLines`, `renderTaskBody`, `renderTableCell` marker fix, container-aware `normalizeOutsideFences`, `attachment:` rendering with label/alt escaping.
- `internal/convert/md_to_storage.go` — `renderTaskItem` multi-paragraph `<p>` wrapping, `parseAttachmentScheme` for links and images.
- `internal/convert/canonical.go` — `unwrapBlockSeparatedParagraphs` (`isBlockContainerSibling`), `Editability.FirstDiff` wiring.
- `internal/convert/diff.go` *(new)* — `RoundTripDiff`, `findFirstDiff`, `formatDiffPair`, `DiffLostElements`.
- `internal/convert/diff_test.go` *(new)* — focused unit tests for `findFirstDiff` and `DiffLostElements`.
- `internal/convert/roundtrip_test.go` *(new)* — `simulateConfluenceNormalization` + full synthetic Markdown round-trip regression corpus.
- `internal/convert/{storage_to_md_test.go,md_to_storage_test.go,canonical_test.go}` & `testdata/convert/md2storage_links_images.{md,xml}` — feature unit tests and updated attachment expectations.
- `internal/output/{errors.go,output.go,output_test.go}` — optional `Details any` on `CLIError` (`WithDetails`) and `errorPayload` (`details,omitempty`).
- `internal/cli/{jira_write.go,root.go,wiki.go,wiki_write.go,wiki_convert.go}` — shared `readBoundedInput`, `outputFlagSupportedCommands` entry, editability diagnostics, `--replace-body`, offline `wiki convert`.
- `internal/cli/{wiki_write_test.go,wiki_convert_test.go,canary_test.go}` — CLI tests for diagnostics, `--replace-body`, `wiki convert`, and token/body canary checks.
- `skills/cli/{SKILL.md,references/wiki.md,references/safety.md,references/output.md}`, `README.md`, `CHANGELOG.md` — user/agent documentation and host permission recipes.

---

### Task 1: Fix `StorageToMarkdown` Multiline Indentation, Quote/Callout Escaping, Task Bodies, Table Cells, and Fence Normalization

**Files:**
- Modify: `internal/convert/storage_to_md.go:110-580,845-870`
- Modify: `internal/convert/md_to_storage.go:478-545`
- Test: `internal/convert/storage_to_md_test.go`, `internal/convert/md_to_storage_test.go`

**Interfaces:**
- Consumes: `github.com/JohannesKaufmann/html-to-markdown/v2/marker.MarkerCodeBlockNewline`
- Produces: Cleanly indented Markdown output from `StorageToMarkdown` for all multiline blocks inside `li`, `blockquote`, callout macros, `ac:task-body`, and `td`/`th`; symmetric `<ac:task-body><p>A</p><p>B</p></ac:task-body>` from `MarkdownToStorage` for multi-paragraph task items.

- [ ] **Step 1: Write failing tests for all multiline container and escaping bugs**

Add tests in `internal/convert/storage_to_md_test.go` and `internal/convert/md_to_storage_test.go`:
- `TestStorageToMarkdownMultilineContainers` in `internal/convert/storage_to_md_test.go`:
  - Ordered list item containing `<p>` + multiline `code` macro followed by `<h3>` (Spec §1A) — every code line and closing fence indented by 3 spaces (`   a = 1\n   b = 2\n   c = 3\n   ``` `), no trailing spaces on blank lines outside code.
  - Ordered list item containing multiline `noformat` and `<pre>` blocks — every line indented by 3 spaces.
  - `<blockquote>` containing `<p>` + multiline `code` macro with blank lines (`a\n\nb`) — every code line prefixed with `> ` / `>`.
  - `<blockquote>` with escaped block-start markers (`<p># literal</p>`, `<p>- item</p>`, `<p>1. num</p>`, `<p>&gt; q</p>`, `<p>---</p>`, `<p>~~~</p>`, `<p>[!note] Literal</p>`) — stays backslash-escaped (`> \# literal`, `> \[!note] Literal`, etc.).
  - Callout (`info`) whose first block child is `<hr/>` and callout whose first block child is `<ol start="2"><li>Two</li></ol>` — emits `> [!info] Title\n>\n> ---` and `> [!info] Title\n>\n> 2. Two` so round-trip preserves callout macro.
  - Deeply nested `ol > li > callout > ul > li > code` containing `\n\n` and `\u00a0` (Review Focus #1) — preserves both blank lines and `\u00a0` inside the fence while replacing `\u00a0` outside.
  - `ac:task-body` with `<br/>` hard line break (`Line 1<br/>Line 2`), multi-paragraph `<p>A</p><p>B</p>`, leading text + `<p>Para 2</p>`, and nested `code`, `table`, `blockquote`, `h3` — preserves `<br/>` (`- [ ] Line 1  \n  Line 2`) and indents every block line by 2 spaces.
  - `<td>` containing a multiline `code` macro (`line1\nline2`) — renders on a single GFM table row with `<br>`, never splitting the table row.
  - Empty `code` macro (`<![CDATA[]]>`) and `code` macro with leading/trailing blank lines inside `li` — exact fence boundaries without extra lines.
- `TestMarkdownToStorageMultiParagraphTaskItem` in `internal/convert/md_to_storage_test.go`:
  - `- [ ] First\n\n  Second\n` produces `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body><p>First</p><p>Second</p></ac:task-body></ac:task></ac:task-list>`.
  - Single-paragraph `- [ ] Done` and `- [ ] Parent\n  - child` stay unwrapped (`<ac:task-body>Done</ac:task-body>`).

- [ ] **Step 2: Run new tests to verify they fail**

Run: `go test -v ./internal/convert -run 'TestStorageToMarkdownMultilineContainers|TestMarkdownToStorageMultiParagraphTaskItem'`
Expected: FAIL on unindented code lines, missing `> ` prefixes, lost escapes, corrupted callout `<hr/>`/`<ol start="2">`, flattened task `<br/>`, split table cell, and unwrapped multi-paragraph task item.

- [ ] **Step 3: Implement container fixes in `internal/convert/storage_to_md.go` and `internal/convert/md_to_storage.go`**

In `internal/convert/storage_to_md.go`:
- Import `github.com/JohannesKaufmann/html-to-markdown/v2/marker`.
- Remove `const codeNewlineMarker = "\x1e"` and the custom `PostRenderer` in `confluencePlugin.Init` (let `commonmark.handlePostRenderCodeBlockNewline` convert `marker.BytesMarkerCodeBlockNewline` → `\n`).
- In `renderMacro` (`code` and `noformat`): use `codeMarker := string(marker.MarkerCodeBlockNewline)` for the newline after `fence+lang`, inside `codeText`, and before closing `fence` (for empty `codeText`, emit `fence + lang + codeMarker + fence`).
- Add `prefixQuoteLines(body string) string` handling both `\n` and `codeMarker`:
  - Trim leading/trailing ASCII spaces, tabs, and `\n` (never `codeMarker`) and collapse `"  \n\n"` / `"  \n  \n"` / `"  \n \n"` → `"\n\n"`.
  - For `\n`-delimited lines: trim trailing spaces only on blank lines (preserving `  ` hard line breaks on non-blank lines), collapse consecutive blank lines to a single `>`, prefix non-blank lines with `> `.
  - For `codeMarker`-delimited lines: never collapse blank lines; emit `codeMarker + ">"` for empty lines and `codeMarker + "> " + line` for non-empty lines.
- Register `"blockquote"` renderer (`converter.TagTypeBlock`, priority `prio`): render children, call `ctx.UnEscapeContent`, trim outer `\n`/spaces, if the first trimmed line matches `reCalloutHeader` backslash-escape its leading `[`, then emit `"\n\n" + prefixQuoteLines(inner) + "\n\n"`.
- Update `calloutMacros` renderer: for `richBody`, run `ctx.UnEscapeContent` before `prefixQuoteLines`; if `body != ""`, inspect the first line (trimmed of up to 3 leading spaces) and join `header` with `"\n>\n"` when that line is a Setext underline/thematic break (`-` or `=` runs) or an ordered list marker with numeric value `!= 1`, otherwise join with `"\n"`.
- Update `renderTaskBody`: run `ctx.UnEscapeContent` on rendered head/block segments before indenting; in `flushHead`, split on `\n` so line 0 joins `headParts` and continuation lines (from `<br/>`) go to `subLines` with `"  "` indent; treat `ul`, `ol`, `ac:task-list`, `table`, `blockquote`, `pre`, `hr`, `h1`–`h6`, non-inline `ac:structured-macro`, and subsequent `<p>` (after flushing `headNodes` and checking `len(headParts) > 0 || len(subLines) > 0`) as `subLines`, prefixing both `\n` and `codeMarker` with `"  "` (blank non-code lines stay `""`; no blank line before nested lists, blank line before non-list blocks when preceded by content).
- In `renderTableCell`: replace `string(marker.MarkerCodeBlockNewline)` with `"\n"` right before `strings.ReplaceAll(s, "\n", "<br>")`.
- Rewrite `normalizeOutsideFences` with `stripContainerPrefix(line string) (quoteDepth int, rest string)` stripping repeating spaces/tabs, `>` (counting `quoteDepth`), and list markers (`- `, `* `, `+ `, `digits. `, `digits) `) for fence open/close detection; keep lines verbatim while `inFence`; outside fences replace `\u00a0` with `" "`, normalize whitespace-only lines (`strings.Trim(ln, " \t") == ""`) to `""`, and collapse `blankRun > 1`.

In `internal/convert/md_to_storage.go`:
- In `renderTaskItem`: when `first` is `*ast.Paragraph` and `first.NextSibling()` (or any subsequent sibling) is `*ast.Paragraph`, wrap the rendered inline content of `first` (after stripping `TaskCheckBox` and leading horizontal whitespace) in `<p>...</p>`.

- [ ] **Step 4: Run `internal/convert` tests to verify green**

Run: `go test -race -v ./internal/convert`
Expected: PASS (all existing golden tests and all new multiline/escaping tests pass).

- [ ] **Step 5: Commit**

```bash
git add internal/convert/storage_to_md.go internal/convert/md_to_storage.go internal/convert/storage_to_md_test.go internal/convert/md_to_storage_test.go
git commit -m "fix(convert): preserve multiline indentation, quote escapes, and task blocks in Markdown export"
```

---

### Task 2: Canonicalize Block-Separated `<p>` Inside `li`, `td`, `th`, and `ac:task-body`

**Files:**
- Modify: `internal/convert/canonical.go:195-210,315-340`
- Test: `internal/convert/canonical_test.go`

**Interfaces:**
- Consumes: Existing `Canonicalize` / `CheckMarkdownEditable` pipeline in `internal/convert/canonical.go`.
- Produces: `unwrapBlockSeparatedParagraphs(children []*Node) []*Node` and `isBlockContainerSibling(n *Node) bool` inside `internal/convert`.

- [ ] **Step 1: Write failing tests in `internal/convert/canonical_test.go`**

Add `TestCanonicalizeBlockSeparatedParagraphs`:
- `<li><p>Intro</p><table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table></li>` equals `<li>Intro<table>...</table></li>` via `CanonicalEqual`, and passes `CheckMarkdownEditable` (Bug B).
- `<li>Intro<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro></li>` equals `<li><p>Intro</p><ac:structured-macro ac:name="code">...</ac:structured-macro></li>` and passes `CheckMarkdownEditable`.
- `<li>Intro<h3>Sub</h3></li>` equals `<li><p>Intro</p><h3>Sub</h3></li>` and passes `CheckMarkdownEditable`.
- `<li><p>Intro</p><blockquote><p>Q</p></blockquote></li>` equals `<li>Intro<blockquote><p>Q</p></blockquote></li>`.
- `<li><table>...</table><p>Outro</p></li>` equals `<li><table>...</table>Outro</li>`.
- Multi-paragraph preservation (negative cases): `<li><p>A</p><p>B</p></li>` does NOT equal `<li>AB</li>`; `<td><p>A</p><p>B</p></td>` does NOT equal `<td>AB</td>`; `<li><p>A</p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter></ac:structured-macro></li>` does NOT unwrap `<p>A</p>` (inline macro is not a block container).

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -v ./internal/convert -run TestCanonicalizeBlockSeparatedParagraphs`
Expected: FAIL on `table`, `code` macro, `h3`, `blockquote`, and trailing `<p>` cases.

- [ ] **Step 3: Replace `unwrapSingleLeadingParagraph` with `unwrapBlockSeparatedParagraphs` in `internal/convert/canonical.go`**

- Implement `isBlockContainerSibling(n *Node) bool`: true for `ElementNode` with lowercase `Name` in `{"ul", "ol", "ac:task-list", "table", "blockquote", "pre", "hr", "h1", "h2", "h3", "h4", "h5", "h6", "ac:layout", "ac:layout-section", "ac:layout-cell"}`, OR `"ac:structured-macro"` whose lowercase `ac:name` is NOT in `{"status", "jira", "anchor"}`.
- Implement `unwrapBlockSeparatedParagraphs(children []*Node) []*Node`: unwrap an attribute-less `<p>` at index `i` iff `(i == 0 || isBlockContainerSibling(children[i-1])) && (i == len(children)-1 || isBlockContainerSibling(children[i+1]))`.
- Call it from `canonNode` for `li`, `td`, `th`, `ac:task-body` (keeping `mergeAdjacentText` and `trimEdgeText` after it).

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -race ./internal/convert`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/convert/canonical.go internal/convert/canonical_test.go
git commit -m "fix(convert): canonicalize block-separated paragraphs inside list items and cells"
```

---

### Task 3: Add Unified `attachment:` Scheme for Links and Images

**Files:**
- Modify: `internal/convert/storage_to_md.go:675-745`
- Modify: `internal/convert/md_to_storage.go:635-745`
- Modify: `internal/convert/storage_to_md_test.go:105-120`
- Modify: `internal/convert/md_to_storage_test.go`
- Modify: `internal/convert/canonical_test.go`
- Modify: `testdata/convert/md2storage_links_images.md`, `testdata/convert/md2storage_links_images.xml`

**Interfaces:**
- Consumes: Existing `renderAcLink`, `renderAcImage`, `renderLink`, `renderImage`, `parsePageAttachmentURL`, `isBareFilename`.
- Produces: `encodeAttachmentDest(filename string) string`, `escapeAttachmentLabel(s string) string`, `escapeImageAlt(s string) string`, `parseAttachmentScheme(dest string) (string, bool)` inside `internal/convert`.

- [ ] **Step 1: Write failing tests for `attachment:` encoding, decoding, escaping, and round-trip**

Add tests in `internal/convert/storage_to_md_test.go`, `internal/convert/md_to_storage_test.go`, and `internal/convert/canonical_test.go`:
- `TestAttachmentSchemeRoundTrip` (in `canonical_test.go` or `storage_to_md_test.go`):
  - `StorageToMarkdown` with empty `BaseURL` and `PageID` AND with populated `BaseURL` + `PageID` both emit:
    - `[report.pdf](attachment:report.pdf)`
    - `[отчёт](attachment:файл.pdf)` (Cyrillic unencoded)
    - `[spec 1.pdf](attachment:spec%201.pdf)`
    - `[\_draft\_ (1).pdf](attachment:_draft_%20%281%29.pdf)` (plain filename punctuation escaped)
    - `[**\_draft\_ (1).pdf**](attachment:_draft_%20%281%29.pdf)` (Review Focus #2: rich `<ac:link-body><strong>_draft_ (1).pdf</strong></ac:link-body>` is NOT double-escaped)
    - Filename with `\u00a0` (`a\u00a0b.pdf`) encodes `%C2%A0` and round-trips cleanly.
    - `![Diagram](attachment:arch.png)` and `![a\]b](attachment:arch.png)`.
  - `MarkdownToStorage` accepts all of:
    - `[label](attachment:report.pdf)` and `[report.pdf](attachment:report.pdf)` (omits body when label == filename)
    - `[label](attachment:файл.pdf)`, `[label](attachment:spec%201.pdf)`, `[label](<attachment:spec 1.pdf>)`, `[label](attachment:100%done.pdf)` (fallback when unescaped `%`), `[label](ATTACHMENT:report.pdf)` (case-insensitive)
    - Legacy `[label](https://wiki.example.com/download/attachments/123456/report.pdf)` still works
    - `![alt](attachment:arch.png)`, `![alt](diagram.png)`, `![alt](https://wiki.example.com/download/attachments/123456/arch.png)` all produce `<ac:image ...><ri:attachment ri:filename="..."/></ac:image>`
    - Rejects/does not treat as `ri:attachment`: `attachment:`, `attachment:..`, `attachment:a/b.pdf`, `attachment:a\b.pdf`, `attachment:report.pdf#page=2`.
  - Update existing `TestStorageToMarkdownGoldenTable` expectations in `storage_to_md_test.go` for `spec 1.pdf` (`[spec 1.pdf](attachment:spec%201.pdf)`) and `arch.png` (`![Diagram](attachment:arch.png)`), and add an `attachment:` case to `testdata/convert/md2storage_links_images.{md,xml}`.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test -v ./internal/convert -run 'TestAttachmentScheme|TestStorageToMarkdownGoldenTable|TestMarkdownToStorageGoldenTable'`
Expected: FAIL because `attachment:` is not emitted or parsed yet.

- [ ] **Step 3: Implement `attachment:` encoding/escaping in `storage_to_md.go` and decoding in `md_to_storage.go`**

In `internal/convert/storage_to_md.go`:
- Implement `encodeAttachmentDest(filename string) string`: prefix `"attachment:"`, iterate UTF-8 runes; percent-encode (`%XX` uppercase hex per UTF-8 byte) `%`, ASCII `<= 0x20`, `0x7F`, `0x80..0x9F`, any `unicode.IsSpace(r)` (including `\u00a0`), and `(`, `)`, `<`, `>`, `\`, `"`, `'`, `#`, `?`; write all other runes verbatim.
- Implement `escapeAttachmentLabel(s string) string` (backslash-escaping `\`, `[`, `]`, `*`, `_`, `` ` ``, `~`) and `escapeImageAlt(s string) string` (backslash-escaping `\` and `]`).
- In `renderAcLink` (`<ri:attachment>`): track whether `linkText` came from `<ac:link-body>` (`isRich`); when `filename != ""`, escape `label` with `escapeAttachmentLabel` only when `!isRich`, and emit `[%s](%s)` with `encodeAttachmentDest(filename)` unconditionally.
- In `renderAcImage` (`<ri:attachment>`): when `filename != ""`, emit `![%s](%s)` with `escapeImageAlt(alt)` and `encodeAttachmentDest(filename)` unconditionally.

In `internal/convert/md_to_storage.go`:
- Implement `parseAttachmentScheme(dest string) (string, bool)`: case-insensitive `"attachment:"` prefix, reject empty remainder or unencoded `#`, `url.PathUnescape` with fallback to raw on error, reject empty / `"."` / `".."` / `/` / `\`.
- In `renderLink`: check `parseAttachmentScheme(dest)` before `parsePageAttachmentURL(dest)` (sharing the `<ac:link><ri:attachment .../>` emission helper).
- In `renderImage`: check `parseAttachmentScheme(dest)` before `parsePageAttachmentURL(dest)` and `isBareFilename(dest)`, and exclude `strings.HasPrefix(lower, "attachment:")` in `isBareFilename`.

- [ ] **Step 4: Run `internal/convert` tests**

Run: `go test -race ./internal/convert`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/convert/storage_to_md.go internal/convert/md_to_storage.go internal/convert/storage_to_md_test.go internal/convert/md_to_storage_test.go internal/convert/canonical_test.go testdata/convert/md2storage_links_images.md testdata/convert/md2storage_links_images.xml
git commit -m "feat(convert): support unified attachment: links and images without pageId"
```

---

### Task 4: First-Mismatch Diagnostics (`RoundTripDiff`, `findFirstDiff`) and `DiffLostElements`

**Files:**
- Create: `internal/convert/diff.go`
- Modify: `internal/convert/canonical.go:15-22,570-590`
- Create: `internal/convert/diff_test.go`
- Modify: `internal/convert/canonical_test.go`

**Interfaces:**
- Consumes: `Node`, `Attr`, `ParseStorage`, `nodesEqual`, `invisibleEditorAttrs`, `calloutMacros`, `parseSpan`, `NormalizeCodeLanguage`, `isPureLineThroughSpan`, `isPlaceholderTaskSpan`, `output.OneLine` (`func(string, int) (string, bool)`).
- Produces:
  - `type RoundTripDiff struct { Location string \`json:"location"\`; Before string \`json:"before"\`; After string \`json:"after"\` }`
  - `Editability.FirstDiff *RoundTripDiff \`json:"first_diff,omitempty"\``
  - `func DiffLostElements(curStorage, newStorage string) ([]string, error)`

- [ ] **Step 1: Write failing tests in `internal/convert/diff_test.go` and `internal/convert/canonical_test.go`**

In `internal/convert/diff_test.go`:
- `TestFindFirstDiffSectionAndBlockPath`:
  - Document with `<h2>8. Next steps</h2><ol><li><p>First</p></li><li><p>Second</p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter></ac:structured-macro></li></ol>` → `CheckMarkdownEditable` returns `Editable == false`, `FirstDiff != nil`, `Location` contains `section "8. Next steps"`, `ordered list 1`, `item 2`, and `Before != After` (`Before` mentions `status`, `After` mentions `[OK]`).
- `TestFindFirstDiffTopLevelWithoutHeading`:
  - Single top-level `<ac:structured-macro ac:name="toc"/>` (no heading) → `Location == "macro \"toc\" 1"` (never empty!).
  - Extra top-level child on original or round-trip → `Location` names extra child (fallback `"document"`), `After == "(missing)"` or `Before == "(missing)"`.
- `TestFindFirstDiffLongPrefixAndAttrDiffAndSanitization` (Review Focus #5):
  - Two paragraphs sharing a 150-rune identical prefix and differing only at rune 155 → `Before != After`, both `<= 120` runes, both start with `"…"` showing the diverging tail.
  - Element attribute-only diff past rune 120 (`<ac:image ac:alt="<130-char alt>" ac:width="300">`) → `Before != After`, shows opening-tag / attribute difference (`ac:width="300"`).
  - Untrusted `ac:name="bad\n\x07macro"` → `Location` has no newlines or C0/C1 control chars (`output.OneLine` sanitized).
- `TestDiffLostElements`:
  - Macro removals: 2 `toc` → 0 yields `will remove macro "toc" (2)`; 3 `code` → 1 yields `will remove 2 of 3 macro "code"`; 1 `code` → 2 emits no warning for `code`.
  - Non-macro counting rules: `<colgroup><col/><col/></colgroup>` counts as 1 `table column widths (colgroup)`, plus 1 per bare `<col/>` outside `<colgroup>`; `<td colspan="2" rowspan="3">` counts as 1 `merged table cells` (not 2); `code` macro with two unknown params counts at most 1 per parameter category; `invisibleEditorAttrs` ignored; output deterministically sorted.
  - Parse-error contract (Review Focus #4): storage exceeding `MaxStorageBytes` returns `(nil, err)` with `err != nil`.

In `internal/convert/canonical_test.go`:
- Verify every lossy case in `TestCheckMarkdownEditableRejectsLossyFeatures` (except `unsafe link scheme`) populates a non-nil `FirstDiff` with non-empty `Location` and `Before != After`.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test -v ./internal/convert -run 'TestFindFirstDiff|TestDiffLostElements|TestCheckMarkdownEditableRejectsLossyFeatures'`
Expected: FAIL (undefined `RoundTripDiff`, `FirstDiff`, `DiffLostElements`).

- [ ] **Step 3: Implement `internal/convert/diff.go` and wire `FirstDiff` in `internal/convert/canonical.go`**

In `internal/convert/diff.go`:
- Define `RoundTripDiff` (`Location`, `Before`, `After` JSON tags).
- Implement `findFirstDiff(orig, rt *Node) *RoundTripDiff`:
  - Walk top-level children tracking `currentSection` (`currentSection, _ = output.OneLine(h.TextContent(), 60)` when matching `h1`..`h6` is passed, resetting per-section block counters).
  - Transparent containers (`tbody`, `thead`, `tfoot`, `ac:task-body`, `ac:rich-text-body`, `ac:plain-text-body`) descend without adding a path segment.
  - Friendly labels per Spec §5.3 with `output.OneLine` sanitization on macro/unknown tag names and on the final joined `Location` (always appending the mismatched/extra child's segment; fallback `"document"`).
  - `formatDiffPair(a, b *Node, maxRunes int) (string, string)`: serialize compact single-line XML/text via `output.OneLine`; for same-tag attr-only diffs serialize only the opening tag; if truncated snippets collide (`before == after`), window both normalized strings around their first differing rune with `"…"` prefix so `before != after` always holds within `maxRunes`.
- Implement `DiffLostElements(curStorage, newStorage string) ([]string, error)`:
  - Parse both inputs via `ParseStorage` (returning `(nil, err)` on error).
  - Count macros and non-macro lossy features per Spec §5.4 exact per-node rules.
  - Emit sorted `will remove <label> (<curCount>)` (when `newCount == 0`) or `will remove <curCount-newCount> of <curCount> <label>` (when `newCount > 0`).

In `internal/convert/canonical.go`:
- Add `FirstDiff *RoundTripDiff \`json:"first_diff,omitempty"\`` to `Editability`.
- In `CheckMarkdownEditable`: when `!nodesEqual(canonOrig, canonRT)`, set `FirstDiff: findFirstDiff(canonOrig, canonRT)`.

- [ ] **Step 4: Run `internal/convert` tests**

Run: `go test -race ./internal/convert`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/convert/diff.go internal/convert/diff_test.go internal/convert/canonical.go internal/convert/canonical_test.go
git commit -m "feat(convert): add first-mismatch round-trip diagnostics and lost-element diff"
```

---

### Task 5: Add Synthetic Markdown Round-Trip Regression Corpus

**Files:**
- Create: `internal/convert/roundtrip_test.go`

**Interfaces:**
- Consumes: `MarkdownToStorage`, `StorageToMarkdown`, `ParseStorage`, `ValidateStorage`, `CheckMarkdownEditable`, `Editability.FirstDiff`.
- Produces: Permanent regression test suite `TestMarkdownRoundTripCorpus` and `TestStorageDirectMultilineIndentation` in `internal/convert`.

- [ ] **Step 1: Write `internal/convert/roundtrip_test.go`**

Implement `simulateConfluenceNormalization(storage string) string` applying realistic Confluence DC server mutations:
- Add `ac:macro-id`, `ac:schema-version`, `ac:local-id` on `ac:structured-macro`; `data-uuid` on `ac:task-list`; `contenteditable="false"` on `ac:task`; `data-snooker-col-series="1" data-snooker-locked-cols="0" data-mce-resize="false"` on `table`.
- Convert empty `<th></th>`/`<td></td>` to `<th/>`/`<td/>`, wrap first `<tr>` in `<thead>`, insert empty `<p></p>`, alias `<strong>`/`<em>`/`<del>` to `<b>`/`<i>`/`<s>`, and inject `<span class="placeholder-inline-tasks">...</span>` as a direct child of `<ac:task-body>` wrapping inline head text (never inside `<p>` or around block children).

Add table-driven `TestMarkdownRoundTripCorpus` running `MarkdownToStorage` → `ValidateStorage` → `simulateConfluenceNormalization` → `CheckMarkdownEditable` (asserting `Editable == true` and `FirstDiff == nil`) across all synthetic cases in Spec §5.7:
- Case 1A synthetic reproduction (`1. **Update balance:** formulas:\n\n   ```\n   a = 1\n   b = 2\n   c = 3\n   ```\n\n### Next`).
- Case 1B synthetic reproduction (`1. **Expected values** if no leave taken:\n\n   | Date | Value |\n   | --- | --- |\n   | 14.01 | 60 |`).
- Ordered & unordered lists with nested: table, code block (with & without language), blockquote (including `> \#`, `> \-`, `> 1\.`, `> \[!note]`), callouts (`info`, `warning`, `expand`, plus callout starting with `---` and callout starting with `2. Two`), headings (`### Sub`), 3-level mixed `ul`/`ol`, multiple paragraphs, `<br/>` (`  \n`).
- Deeply nested `ol > li > callout > ul > li > code` with `\n\n` and `\u00a0` (Review Focus #1).
- Task lists with nested lists, `<br/>`, multi-paragraph items, nested code/table/blockquote/heading.
- Loose and tight lists (tight list + code, tight list + heading, loose list + table, loose list + multiple paragraphs).
- Tables with empty header (`|  |  |`), links, inline code, `<br>`, escaped pipes `\|`.
- Code blocks with empty body, single & multiple blank lines, `\u00a0`, lines starting with `#`, `|`, `>`, `-`, `1.`, and triple backticks inside (4-backtick fence) at top level, in lists, in blockquotes, and in callouts.
- Links & images: external `https://`, Jira URL, Confluence page links (`<base>/display/SPACE/Title` with spaces, Cyrillic, parentheses, custom label, rich bold label), attachment links (`attachment:report.pdf`, `attachment:файл.pdf`, `attachment:spec%201.pdf`, `attachment:_draft_.pdf`, `\u00a0` filename, custom label, rich label), attachment images (`attachment:arch.png`, `![a\]b](attachment:arch.png)`, bare `diagram.png`), remote image, user mentions (`[@Ivan Petrov](user:ipetrov)`).

Add `TestStorageDirectMultilineIndentation` verifying direct `StorageToMarkdown` output for `noformat` inside `<li>`, `<pre>` inside `<li>`, and multiline `code` inside `<td>`/`<th>`.

- [ ] **Step 2: Run the regression corpus (including `-race` and `-count=1`)**

Run: `go test -race -count=1 -v ./internal/convert -run 'TestMarkdownRoundTripCorpus|TestStorageDirectMultilineIndentation'`
Expected: PASS (if any corpus case reveals a genuine converter edge case, fix it in `internal/convert` and re-run until 100% green).

- [ ] **Step 3: Commit**

```bash
git add internal/convert/roundtrip_test.go
git commit -m "test(convert): add synthetic Markdown round-trip regression corpus"
```

---

### Task 6: Add `output.CLIError.Details`, CLI Editability Diagnostics, and `wiki page update --replace-body`

**Files:**
- Modify: `internal/output/errors.go:22-65`
- Modify: `internal/output/output.go:40-48,180-210`
- Modify: `internal/output/output_test.go`
- Modify: `internal/cli/wiki.go:280-345`
- Modify: `internal/cli/wiki_write.go:348-560`
- Modify: `internal/cli/wiki_write_test.go`
- Modify: `internal/cli/canary_test.go:240-300`

**Interfaces:**
- Consumes: `convert.Editability.FirstDiff`, `convert.RoundTripDiff`, `convert.DiffLostElements`.
- Produces:
  - `CLIError.Details any` and `func (e *CLIError) WithDetails(details any) *CLIError` in `internal/output`.
  - `markdown_editable_diff` field in `wiki page get --json`; `error.details` in `wiki page update --json` (`exit 6`).
  - `--replace-body` flag on `atlctl wiki page update`.

- [ ] **Step 1: Write failing tests in `internal/output/output_test.go`, `internal/cli/wiki_write_test.go`, and `internal/cli/canary_test.go`**

In `internal/output/output_test.go`:
- `TestWriteErrorJSONWithAndWithoutDetails`: `NewError(...).WithDetails(map[string]any{"k": "v"})` includes `"details":{"k":"v"}` in JSON error output; plain `NewError(...)` omits `"details"` completely (preserving `testdata/golden/output_error.json`).

In `internal/cli/wiki_write_test.go`:
- Update/add non-editable `wiki page get` assertions: text line `Markdown editable: no (...; first diff at ...: before ... | after ...)`, JSON includes `markdown_editable_diff` (`location`, `before`, `after`).
- Add `TestWikiPageUpdateDiagnosticsAndReplaceBody`:
  - `wiki page update` on non-editable page (without `--replace-body`) exits `6`, text `error:` includes `first diff at ...`, `hint:` mentions both `--format storage -o page.xml` and `--replace-body`; `--json` stderr includes `error.details.reasons` and `error.details.first_diff.{location,before,after}`.
  - `--replace-body` with `--format storage` exits `2` (`invalid_flag_combination`) before any HTTP request (Review Focus #4).
  - `--replace-body` with `--format md` on page containing `toc` macro + `colgroup` (without `--yes`): exits `10`, preview text and JSON show canonical storage diff (NOT Markdown diff), `changes.replace_body == true`, and `warnings` includes `"--replace-body skips Markdown round-trip verification and overwrites the entire page body"`, `will remove macro "toc" (1)`, and `will remove table column widths (colgroup) (1)`; zero PUT sent.
  - `--replace-body` with stale `--base-version` still exits `6`; on `read_only` instance still exits `5`; when canonical storage & title match, exits `0` with `No changes.` and zero PUT (Review Focus #4).
  - `--replace-body --yes` sends PUT with converted storage, exits `0`, and logs `"replace_body":true` in `journal.jsonl` without body content.
- In `internal/cli/canary_test.go`: after the existing `wiki page update` (which bumps page `100` to version `6`) in `TestTokenCanaryStage3WikiWrites`, set `ws.pageStorage` to a non-editable page containing a `toc` macro and run `{"wiki", "page", "update", "100", "--base-version", "6", "--body-file", mdFile, "--replace-body", "--yes", "--debug", "--json"}` verifying zero token/body leaks in stdout/stderr/`journal.jsonl`.

- [ ] **Step 2: Run new tests to verify failure**

Run: `go test -v ./internal/output -run TestWriteErrorJSONWithAndWithoutDetails && go test -v ./internal/cli -run 'TestWikiPageUpdateDiagnosticsAndReplaceBody|TestTokenCanaryStage3WikiWrites'`
Expected: FAIL (missing `WithDetails`, missing `--replace-body`, missing `markdown_editable_diff`/`error.details`).

- [ ] **Step 3: Implement `output.CLIError.Details`, diagnostics wiring, and `--replace-body`**

In `internal/output/errors.go` and `internal/output/output.go`:
- Add `Details any` to `CLIError` and `func (e *CLIError) WithDetails(details any) *CLIError` (returning `e`).
- Add `Details any \`json:"details,omitempty"\`` to `errorPayload` and copy `ce.Details` in `WriteError`.

In `internal/cli/wiki.go`:
- Add helper `formatEditabilitySummary(ed convert.Editability) string`: join `ed.Reasons` with `", "`, and if `ed.FirstDiff != nil`, append `fmt.Sprintf("; first diff at %s: before %s | after %s", ed.FirstDiff.Location, ed.FirstDiff.Before, ed.FirstDiff.After)`.
- In `newWikiPageGetCmd`: use `formatEditabilitySummary(editability)` in text mode; in JSON mode set `data["markdown_editable_diff"] = editability.FirstDiff` when non-nil.

In `internal/cli/wiki_write.go`:
- Add `var replaceBody bool` and `--replace-body` flag on `newWikiPageUpdateCmd`; update Cobra `Long` and `Example` to document `--replace-body`.
- Reject `replaceBody && format != "md"` before network calls (`ExitUsage`, `invalid_flag_combination`).
- When `format == "md" && !replaceBody`: on `!ed.Editable`, attach `WithDetails(details)` (containing `"reasons"` and optional `"first_diff"`) to the `ExitConflict` `not_markdown_editable` error, format message with `formatEditabilitySummary(ed)`, and update hint to mention `--replace-body`.
- When `format == "md" && replaceBody`: skip `CheckMarkdownEditable`, convert and validate `newStorage`, compute canonical storage diff (`FormatCanonical` / `FormatCanonicalQuoted`), collect `warnings` starting with `"--replace-body skips Markdown round-trip verification and overwrites the entire page body"` + `convert.DiffLostElements(cur.StorageBody, newStorage)` (appending `"could not inspect current page storage for removed macros/elements"` if `DiffLostElements` returns an error), pass `warnings` to BOTH `output.PreviewData.Warnings` and `output.RenderPreviewText`, set `changes["replace_body"] = true`, and include `"replace_body": true` in journal `details`.

- [ ] **Step 4: Run `internal/output` and `internal/cli` tests**

Run: `go test -race ./internal/output ./internal/cli`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/output/errors.go internal/output/output.go internal/output/output_test.go internal/cli/wiki.go internal/cli/wiki_write.go internal/cli/wiki_write_test.go internal/cli/canary_test.go
git commit -m "feat(cli): add round-trip mismatch diagnostics and wiki page update --replace-body"
```

---

### Task 7: Add Offline `atlctl wiki convert` Command

**Files:**
- Modify: `internal/cli/jira_write.go:79-125` (extract shared `readBoundedInput`)
- Create: `internal/cli/wiki_convert.go`
- Modify: `internal/cli/wiki.go:18-75` (register `newWikiConvertCmd`)
- Modify: `internal/cli/root.go:180-195` (add `"atlctl wiki convert": true` to `outputFlagSupportedCommands`)
- Create: `internal/cli/wiki_convert_test.go`
- Modify: `internal/cli/canary_test.go:25-65`

**Interfaces:**
- Consumes: `convert.MarkdownToStorage`, `convert.StorageToMarkdown`, `convert.ValidateStorage`, `app.loadConfigFile`, `validateMarkdownInput`, `validateStorageInput`, `output.Writer.WriteToFile`, `output.Writer.WriteJSON`, `output.Writer.WriteText`.
- Produces: `readBoundedInput(filePath string, in io.Reader, label string) (string, error)` in `internal/cli`; `atlctl wiki convert --to storage|md [FILE]` subcommand.

- [ ] **Step 1: Write failing tests in `internal/cli/wiki_convert_test.go` and `internal/cli/canary_test.go`**

In `internal/cli/wiki_convert_test.go`:
- `TestWikiConvertOfflineMarkdownAndStorage`:
  - `--to storage` from file and from stdin (omitted arg and `-`): outputs valid storage XHTML with NO `[profile · host]` banner, works with nonexistent `--config` path and bogus `ATLCTL_PROFILE` / `ATLCTL_URL` / `ATLCTL_TOKEN` / `ATLCTL_PRODUCT` env vars (Review Focus #3).
  - `--to md` from file and stdin: outputs clean Markdown with `attachment:` links, `--space`, `--base-url`, `--jira-url`.
  - `--to storage` with `--base-url` and `--page-id` converts `<base>/display/DEV/Home` to `<ri:page>` and both `attachment:doc.pdf` and `/download/attachments/123/doc.pdf` to `<ri:attachment>`.
  - `-o FILE` (text and `--json`): writes raw converted body atomically (`0600`) to `FILE`; text stdout prints `written: <path> (<n> bytes)`; `--json` stdout prints envelope `data: {"written": path, "bytes": n}` while `FILE` contains raw body (NOT JSON envelope).
  - `--json` without `-o`: prints envelope `data: {"format": "storage"|"md", "value": ..., "bytes": ...}`.
  - `--profile work` (explicit flag): reads `config.yaml` via `loadConfigFile()` even when `ATLCTL_URL`/`ATLCTL_TOKEN`/`ATLCTL_PRODUCT` are set in env (Review Focus #3), fills `base-url` and `jira-url` without requiring any token for that instance, and CLI `--base-url`/`--jira-url` override profile values.
  - Validation errors: missing/invalid `--to` (`exit 2`, `invalid_to_format`), empty file arg `""` (`exit 2`), missing file (`exit 2`, `file_not_found`), invalid UTF-8 for `--to storage` (`exit 2`, `invalid_utf8`), empty explicit `--profile ""` (`exit 2`, `invalid_profile`), unknown `--profile nope` (`exit 3`, `profile_not_found`), `-o -` (`exit 2`, `invalid_output_path`).
- In `internal/cli/canary_test.go`: add `{"wiki", "convert", "--to", "storage", "--profile", "personal", "--debug"}` and `{"wiki", "convert", "--to", "storage", "--profile", "personal", "--debug", "--json"}` (with simple Markdown on stdin) to `TestTokenCanaryStage1` asserting zero token leaks.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test -v ./internal/cli -run 'TestWikiConvert|TestTokenCanaryStage1'`
Expected: FAIL (`unknown command "convert"`).

- [ ] **Step 3: Implement `readBoundedInput`, `internal/cli/wiki_convert.go`, and command registration**

In `internal/cli/jira_write.go`:
- Extract `readBoundedInput(filePath string, in io.Reader, label string) (string, error)` from `readTextInput` (handling `"-"` with `nil`-stdin fallback to `os.Stdin`, 20 MiB cap `maxTextInputBytes`, `file_not_found` / `file_read_error` / `stdin_read_error` / `input_too_large`, CRLF → LF) and have `readTextInput` call it.

In `internal/cli/wiki_convert.go`:
- Implement `newWikiConvertCmd(a *app) *cobra.Command`:
  - `Use: "convert [FILE]"`, `Args: cobra.MaximumNArgs(1)`.
  - Flags: `--to` (`storage` or `md`, required), `--base-url`, `--space`, `--page-id`, `--jira-url`.
  - Validate `--to`, validate `args[0]` if present (reject empty/whitespace).
  - Resolve explicit `--profile` via `cmd.Flags().Changed("profile")`: trim whitespace (reject empty with `ExitUsage`/`invalid_profile`), load via `a.loadConfigFile()`, look up `cfg.Profiles[profName]` (`ExitConfig`/`profile_not_found` if absent), fill unset `baseURL` / `jiraURL` without checking tokens or constructing `httpx.Client`.
  - Read input via `readBoundedInput` (`"-"` when `len(args) == 0`).
  - Run conversion (`MarkdownToStorage` + `validateStorageInput` for `"storage"`, `StorageToMarkdown` for `"md"`).
  - Render output per Spec §5.5 (`w.WriteToFile` for `-o FILE`, `w.WriteJSON` for `--json`, raw `w.WriteText` with trailing `\n` for non-empty plain stdout).

In `internal/cli/wiki.go` and `internal/cli/root.go`:
- Register `newWikiConvertCmd(a)` under `wiki` in `newWikiCmd` (and update `wiki` `Short`/`Long` to mention offline conversion).
- Add `"atlctl wiki convert": true` to `outputFlagSupportedCommands` in `internal/cli/root.go`.

- [ ] **Step 4: Run `internal/cli` tests**

Run: `go test -race ./internal/cli`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli/jira_write.go internal/cli/wiki_convert.go internal/cli/wiki.go internal/cli/root.go internal/cli/wiki_convert_test.go internal/cli/canary_test.go
git commit -m "feat(cli): add offline atlctl wiki convert command"
```

---

### Task 8: Update Documentation, Host Permission Recipes, and Run Full Verification

**Files:**
- Modify: `skills/cli/references/wiki.md`
- Modify: `skills/cli/SKILL.md`
- Modify: `skills/cli/references/safety.md`
- Modify: `skills/cli/references/output.md`
- Modify: `README.md`
- Modify: `CHANGELOG.md`

**Interfaces:**
- Consumes: Final CLI flags, exit codes, JSON fields, and attachment syntax implemented in Tasks 1–7.
- Produces: Complete, accurate user and agent documentation plus all 4 host permission recipes updated for `atlctl wiki convert`.

- [ ] **Step 1: Update skill docs, `README.md`, and `CHANGELOG.md`**

- `skills/cli/references/wiki.md`:
  - Document why pages may fail `Markdown editable`, how first-diff diagnostics read (`first diff at ...`), and both recovery workflows (edit storage XHTML OR `wiki page update --replace-body`).
  - Document `--replace-body` on `wiki page update` (with `--format md` only, canonical storage diff + lost-elements warnings, `--base-version` + `--yes`).
  - Add an Offline Conversion section for `atlctl wiki convert --to storage|md [FILE]` (stdin, `-o`, `--json`, `--base-url`, `--space`, `--page-id`, `--jira-url`, explicit `--profile`).
  - Document Markdown link/image syntax for Confluence pages (`[label](<base>/display/SPACE/Title)`) and attachments (`[label](attachment:file.pdf)`, `![alt](attachment:diagram.png)`), including an example under page creation.
- `skills/cli/SKILL.md`:
  - Update Rule 5 (Formats) to mention `--replace-body` for intentional full-body Markdown replacement and `wiki convert` for offline conversion.
  - Add `wiki convert` to Quick Recipes (Read) and mention `--replace-body` in Quick Recipes (Write).
- `skills/cli/references/safety.md`:
  - Update Confluence integrity guards with `--replace-body`.
  - Add `atlctl wiki convert` to all 4 host permission allow-lists (Claude Code: `"Bash(atlctl wiki convert *)"`, Antigravity: `"command(atlctl wiki convert)"`, Codex CLI: `prefix_rule(pattern=["atlctl", "wiki", "convert"], decision="allow")`, OpenCode v2: `{ "action": "shell", "resource": "atlctl wiki convert *", "effect": "allow" }`) and add `wiki convert` to the `-o FILE` caveat notes for Antigravity and Codex.
- `skills/cli/references/output.md`:
  - Note `wiki convert` as an exception to the `[<profile> · <host>]` banner rule in text stdout.
  - Add a dedicated `-o FILE` bullet for `wiki convert -o FILE` (writes raw converted body in both text and `--json` modes; stdout prints `written: ...` or JSON `{"written", "bytes"}`).
  - Document optional `error.details` in `--json` error envelopes and `markdown_editable_diff` in `wiki page get --json`.
- `README.md`: add `atlctl wiki convert` and `--replace-body` to Confluence commands summary.
- `CHANGELOG.md`: add concise entries under `## [Unreleased]` (`### Added`, `### Changed`, `### Fixed`) without bumping any version number.

- [ ] **Step 2: Run every verification check from `AGENTS.md`**

Run:
```bash
gofmt -l .
go vet ./...
golangci-lint run
go test -race -count=1 ./...
CGO_ENABLED=0 go build ./cmd/atlctl
node --test tests/opencode/plugin.test.mjs
agy plugin validate .
```
Expected:
- `gofmt -l .` produces no output
- `go vet ./...` exits 0
- `golangci-lint run` reports `0 issues.`
- `go test -race -count=1 ./...` all packages `ok`
- `CGO_ENABLED=0 go build ./cmd/atlctl` exits 0
- `node --test tests/opencode/plugin.test.mjs` all tests pass
- `agy plugin validate .` passes (with only the single expected root `AGENTS.md` warning)

- [ ] **Step 3: Commit documentation**

```bash
git add skills/cli/SKILL.md skills/cli/references/wiki.md skills/cli/references/safety.md skills/cli/references/output.md README.md CHANGELOG.md
git commit -m "docs: document wiki convert, --replace-body, attachment links, and round-trip diagnostics"
```
