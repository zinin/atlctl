# Jira Issue History (`atlctl jira issue history`) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a read-only `atlctl jira issue history TARGET` command that shows a Jira Data Center issue's change history (the History tab) with `--field`/`--since`/`--until`/`--author`/`--reverse` filters, text/`--json`/`-o FILE` output and agent-safe diagnostics, plus two small side changes (`custom_fields` in `jira search --json`, one-line long values in `jira issue get --all-fields` text).

**Architecture:** `internal/jira` fetches `GET /rest/api/2/issue/{key}?expand=changelog&fields=summary` and `GET /rest/api/2/field`, normalizes records, derives `field_id`, applies filters with pure functions and returns structured diagnostics (never flag-mentioning text). `internal/cli` parses flags before any network call, renders the table/JSON, and turns diagnostics into `warning:`/`hint:` lines on stderr. `internal/output` gains one sanitizing single-line helper shared by the history table and `--all-fields`.

**Tech Stack:** Go 1.27 (`net/http`, `net/http/httptest`, `encoding/json`, `time`, `slices`, `maps`), Cobra, Node test runner (`node --test`), `golangci-lint`, `agy plugin validate`.

**Spec:** [docs/superpowers/specs/2026-12-19-jira-issue-history-design.md](../specs/2026-12-19-jira-issue-history-design.md) (Russian). Read it before starting; section numbers below (§6.3 etc.) refer to it.

## Global Constraints

- **Layers (`AGENTS.md`):** `internal/jira` never prints and never names CLI flags (no `--field`/`--author` in its strings); `internal/cli` is the only layer for flags, output and stderr warnings; `internal/output` imports no other `internal/*` package.
- **Jira DC REST v2 only:** `GET /rest/api/2/issue/{key}?expand=changelog&fields=summary` and `GET /rest/api/2/field`. No `/changelog` endpoint, no Cloud APIs, no pagination of changelog.
- **Request order:** issue changelog first, then `/rest/api/2/field`; argument errors (exit 2) are detected before profile resolution and before any HTTP request.
- **JSON (`schema_version: 1`) is additive only:** new keys are `custom_fields` (search items) and `truncated` (history, `omitempty`); arrays are `[]`, never `null`; a missing author is `null`; keys are `snake_case`; timestamps RFC 3339.
- **Text:** first line `[<profile> · <host>]`; times via `output.FormatTime`; LF; no ANSI; history FROM/TO ≤ 80 runes; `--all-fields` values ≤ 120 runes; empty value `—`.
- **Exit codes:** `0` success (including empty results and warnings), `1` response without `changelog`, `2` usage (target, date format, empty date range, empty `--field`/`--author`), `3` config, `4` HTTP 404, `5` 401/403/login redirect, `7` network/timeout/429/5xx.
- **Privacy:** all fixtures synthetic; never commit real hosts, issue keys, names or field values; live-verification output stays in chat.
- **Checks:** `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `CGO_ENABLED=0 go build ./cmd/atlctl`, `node --test tests/opencode/plugin.test.mjs`, `agy plugin validate .`. Run build/test/lint commands through the `build-forge:build-runner` agent when the harness provides it.

## Review Focus

1. **Moved issue:** the request key differs from the key Jira returns (issue moved to another project) — output and JSON must show the returned key. *(Pinned in Task 6: "moved key".)*
2. **Non-string `from`/`to`:** a changelog item with numeric `from`/`to` (e.g. `3600`) must decode and print as `"3600"`, not fail the whole command. *(Pinned in Task 6: "numeric values".)*
3. **Overlapping `--field` specs:** `--field status --field Status` or `--field fixVersions --field "Fix Version"` must list each matching item once. *(Pinned in Task 6: "duplicates collapse", "id and history name overlap".)*
4. **Identical `created` timestamps:** records with the same `created` keep server order, and `--reverse` is the exact inverse. *(Pinned in Task 6: "identical created" and Task 7: reverse test.)*
5. **Browse-URL target with a lowercase key:** `<base>/browse/proj-123` must resolve the profile by URL and work like `PROJ-123`. *(Pinned in Task 7: `TestJiraIssueHistoryReverseAndURLTarget`.)*

---

## File Structure

- `internal/output/table.go` / `internal/output/output_test.go` — `OneLine` helper (sanitize controls, collapse whitespace, truncate).
- `internal/jira/types.go` — `SearchItem.CustomFields`; history JSON types (`IssueHistory`, `HistoryRecord`, `HistoryItem`) and diagnostics types (`HistoryDiagnostics`, `AmbiguousSpec`, `SharedName`).
- `internal/jira/client.go` — `Search` fills `CustomFields`; `normalizeRFC3339` delegates parsing to `parseJiraTime`.
- `internal/jira/history_time.go` / `history_time_test.go` — `TimeBound`, `ParseTimeBound`, interval checks, `parseJiraTime`.
- `internal/jira/history_fields.go` / `history_fields_test.go` — field index, `field_id` derivation, spec splitting, category-aware `--field` matcher.
- `internal/jira/history.go` / `history_test.go` — `HistoryOptions`, `(*Client).GetIssueHistory`.
- `internal/cli/jira_history.go` / `jira_history_test.go` — the Cobra command, text renderer, warning texts.
- `internal/cli/jira.go` — registration, `Long` texts, `formatIssueText` compact mode for `--all-fields`.
- `internal/cli/root.go` — `-o` whitelist entry.
- `internal/cli/read_test.go`, `internal/cli/canary_test.go` — shared test env seam, canary and JSON-output coverage.
- `testdata/jira/history_fields.json`, `testdata/jira/history_issue.json`, `testdata/golden/jira_issue_history.txt` — synthetic fixtures.
- `skills/cli/SKILL.md`, `skills/cli/references/{jira,safety,output}.md`, `README.md`, `CHANGELOG.md` — docs and host recipes.

---

### Task 1: `output.OneLine` helper

**Files:**
- Modify: `internal/output/table.go`
- Test: `internal/output/output_test.go`

**Interfaces:**
- Consumes: existing `output.Truncate(s string, maxRunes int) string`.
- Produces: `func OneLine(s string, maxRunes int) (string, bool)` — returns the single-line value and `true` only when runes were cut.

- [ ] **Step 1: Write the failing test** (append to `internal/output/output_test.go`)

```go
func TestOneLine(t *testing.T) {
	cases := []struct {
		name, in string
		max      int
		want     string
		cut      bool
	}{
		{"collapses whitespace", "  line1\n\n\tline2\r\nline3  ", 80, "line1 line2 line3", false},
		{"short multiline is not a cut", "a\nb", 120, "a b", false},
		{"truncates with ellipsis", strings.Repeat("x", 130), 120, strings.Repeat("x", 119) + "…", true},
		{"exact length is not a cut", strings.Repeat("я", 80), 80, strings.Repeat("я", 80), false},
		{"C0 escape replaced", "a\x1b[31mb\x00c\x7fd", 80, "a\uFFFD[31mb\uFFFDc\uFFFDd", false},
		{"C1 CSI replaced", "a\u009bb", 80, "a\uFFFDb", false},
		{"nbsp is whitespace", "a\u00a0\u00a0b", 80, "a b", false},
		{"blank", " \n\t ", 80, "", false},
		{"no limit", strings.Repeat("x", 200), 0, strings.Repeat("x", 200), false},
	}
	for _, tc := range cases {
		got, cut := OneLine(tc.in, tc.max)
		if got != tc.want || cut != tc.cut {
			t.Fatalf("%s: OneLine(%q, %d) = (%q, %v), want (%q, %v)", tc.name, tc.in, tc.max, got, cut, tc.want, tc.cut)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/output -run TestOneLine -v`
Expected: FAIL (`undefined: OneLine`).

- [ ] **Step 3: Implement `OneLine(s string, maxRunes int) (string, bool)` in `internal/output/table.go`**

Rune classes, checked in this order: whitespace = `' '`, `\t`, `\n`, `\r`, `\v`, `\f`, or `r > 0x9f && unicode.IsSpace(r)`; control = `r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)` → `U+FFFD`. Whitespace runs become one space, leading/trailing whitespace is dropped. If `maxRunes > 0` and the result has more runes, return `Truncate(result, maxRunes), true`. Doc comment says it is safe for untrusted values printed outside `Table`.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/output -v`
Expected: PASS (all output tests).

- [ ] **Step 5: Commit**

```bash
git add internal/output/table.go internal/output/output_test.go
git commit -m "feat(output): add OneLine helper for sanitized single-line values"
```

---

### Task 2: `custom_fields` in `jira search --json`

**Files:**
- Modify: `internal/jira/types.go` (`SearchItem`), `internal/jira/client.go` (`Search`)
- Test: `internal/jira/client_test.go`, `internal/cli/read_test.go`

**Interfaces:**
- Produces: `SearchItem.CustomFields map[string]string` with tag `json:"custom_fields,omitempty"`, a separate copy (`maps.Clone`) of `ExtraFields`; `nil` when `--fields` is not used.

- [ ] **Step 1: Write the failing tests**

In `internal/jira/client_test.go`:

```go
func TestSearchCustomFieldsMirrorExtraFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/field" {
			_, _ = w.Write(readFixture(t, "fields.json"))
			return
		}
		_, _ = w.Write(readFixture(t, "search.json"))
	}))
	defer srv.Close()
	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	res, err := c.Search(context.Background(), SearchOptions{JQL: "project = PROJ", Limit: 1, ExtraFields: []string{"Epic Link"}})
	if err != nil {
		t.Fatal(err)
	}
	it := res.Issues[0]
	if it.CustomFields["Epic Link"] != "PROJ-50" || !maps.Equal(it.CustomFields, it.ExtraFields) {
		t.Fatalf("custom_fields must mirror extra_fields: %+v vs %+v", it.CustomFields, it.ExtraFields)
	}
	it.CustomFields["Epic Link"] = "changed"
	if it.ExtraFields["Epic Link"] != "PROJ-50" {
		t.Fatal("custom_fields must be a separate map copy")
	}
	res, err = c.Search(context.Background(), SearchOptions{JQL: "project = PROJ", Limit: 1})
	if err != nil || res.Issues[0].CustomFields != nil || res.Issues[0].ExtraFields != nil {
		t.Fatalf("without extra fields both maps must be nil: %+v err=%v", res.Issues[0], err)
	}
}
```

In `internal/cli/read_test.go`:

```go
func TestJiraSearchJSONCustomFieldsMirrorExtraFields(t *testing.T) {
	cfgPath, _, _, cleanup := setupStage1TestEnv(t, "tok")
	defer cleanup()
	tmp := t.TempDir()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "search", "project = PROJ", "--fields", "Epic Link", "--json")
	if code != 0 {
		t.Fatalf("search failed: code=%d err=%q", code, errOut)
	}
	var env struct {
		Data struct {
			Issues []struct {
				CustomFields map[string]string `json:"custom_fields"`
				ExtraFields  map[string]string `json:"extra_fields"`
			} `json:"issues"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if got := env.Data.Issues[0]; got.CustomFields["Epic Link"] != "PROJ-50" || got.ExtraFields["Epic Link"] != "PROJ-50" {
		t.Fatalf("expected both keys with Epic Link: %+v", got)
	}
	_, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "search", "project = PROJ", "--json")
	if strings.Contains(out, "custom_fields") || strings.Contains(out, "extra_fields") {
		t.Fatalf("without --fields neither key may appear: %s", out)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/jira -run TestSearchCustomFieldsMirrorExtraFields -v && go test ./internal/cli -run TestJiraSearchJSONCustomFieldsMirrorExtraFields -v`
Expected: FAIL (`it.CustomFields undefined` / missing `custom_fields`).

- [ ] **Step 3: Implement**

Add the field to `SearchItem` (after `ExtraFields`); in `Search`, right after `item.ExtraFields = buildCustomFieldsMap(entries)`, set `item.CustomFields = maps.Clone(item.ExtraFields)`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/jira ./internal/cli -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/jira/types.go internal/jira/client.go internal/jira/client_test.go internal/cli/read_test.go
git commit -m "feat(jira): mirror requested search fields under custom_fields in JSON"
```

---

### Task 3: One-line long values in `jira issue get --all-fields` text

**Files:**
- Modify: `internal/cli/jira.go` (`newJiraIssueGetCmd`, `formatIssueText`)
- Test: `internal/cli/read_test.go`

**Interfaces:**
- Consumes: `output.OneLine` (Task 1).
- Produces: `func formatIssueText(res profile.Resolved, issue *jira.Issue, compactCustom bool) string`; both callers pass `allFields && len(splitCSV(fieldsFlag)) == 0`.

- [ ] **Step 1: Write the failing tests** (append to `internal/cli/read_test.go`)

```go
const allFieldsHint = "  (long values shortened; use --fields NAME|ID or --json for full values)\n"

func TestFormatIssueTextCompactCustomFields(t *testing.T) {
	res := profile.Resolved{ProfileName: "personal", InstanceURL: "https://jira.example.com"}
	issue := &jira.Issue{Key: "PROJ-1", Summary: "S", CustomFields: map[string]string{
		"Development": strings.Repeat("x", 130),
		"Notes":       "line1\nline2",
		"Raw":         "a\x1b[31mb",
	}}
	compact := formatIssueText(res, issue, true)
	for _, want := range []string{
		"  Development: " + strings.Repeat("x", 119) + "…\n",
		"  Notes: line1 line2\n",
		"  Raw: a\uFFFD[31mb\n",
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("compact output missing %q:\n%s", want, compact)
		}
	}
	if strings.Count(compact, allFieldsHint) != 1 {
		t.Fatalf("hint must appear exactly once:\n%s", compact)
	}
	full := formatIssueText(res, issue, false)
	if !strings.Contains(full, "  Development: "+strings.Repeat("x", 130)+"\n") || strings.Contains(full, allFieldsHint) {
		t.Fatalf("non-compact output must keep full values and no hint:\n%s", full)
	}
	short := formatIssueText(res, &jira.Issue{Key: "PROJ-1", CustomFields: map[string]string{"Notes": "line1\nline2"}}, true)
	if strings.Contains(short, allFieldsHint) {
		t.Fatalf("collapsing a short multi-line value must not print the hint:\n%s", short)
	}
}

func TestJiraIssueGetAllFieldsCompactsLongValues(t *testing.T) {
	long := strings.Repeat("y", 130)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/field":
			_, _ = w.Write([]byte(`[{"id":"customfield_10999","name":"Development","custom":true}]`))
		case "/rest/api/2/issue/PROJ-9":
			_, _ = w.Write([]byte(`{"id":"1","key":"PROJ-9","names":{"customfield_10999":"Development"},"fields":{"summary":"S","customfield_10999":"` + long + `"}}`))
		case "/rest/api/2/issue/PROJ-9/remotelink":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cfgPath := writeTestConfig(t, srv.URL, false, "tok")
	tmp := t.TempDir()
	outFile := filepath.Join(tmp, "issue.txt")
	code, _, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-9", "--all-fields", "--comments", "0", "-o", outFile)
	if code != 0 {
		t.Fatalf("get -o failed: code=%d err=%q", code, errOut)
	}
	raw, _ := os.ReadFile(outFile)
	if !strings.Contains(string(raw), "  Development: "+strings.Repeat("y", 119)+"…\n") || !strings.Contains(string(raw), allFieldsHint) {
		t.Fatalf("-o FILE must use the compact form:\n%s", raw)
	}
	code, out, _ := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "get", "PROJ-9", "--all-fields", "--fields", "Development", "--comments", "0")
	if code != 0 || !strings.Contains(out, "  Development: "+long+"\n") || strings.Contains(out, allFieldsHint) {
		t.Fatalf("--all-fields with --fields must keep full values: code=%d\n%s", code, out)
	}
}
```

(`profile` and `jira` imports are needed in `read_test.go`.)

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/cli -run 'TestFormatIssueTextCompactCustomFields|TestJiraIssueGetAllFieldsCompactsLongValues' -v`
Expected: FAIL (too many arguments to `formatIssueText` / missing compact output).

- [ ] **Step 3: Implement**

Add the `compactCustom` parameter. In the `Custom fields:` loop, when `compactCustom`, print `output.OneLine(value, 120)` and remember whether any call returned `true`; after the loop print `allFieldsHint`'s text once if so. Update both call sites in `newJiraIssueGetCmd` (stdout and `-o FILE`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/cli -v`
Expected: PASS (including the unchanged `jira_issue_get.txt` golden).

- [ ] **Step 5: Commit**

```bash
git add internal/cli/jira.go internal/cli/read_test.go
git commit -m "feat(cli): shorten long --all-fields values to one line in jira issue get text"
```

---

### Task 4: History time bounds

**Files:**
- Create: `internal/jira/history_time.go`
- Modify: `internal/jira/client.go` (`normalizeRFC3339`)
- Test: `internal/jira/history_time_test.go`

**Interfaces:**
- Produces:
  - `type TimeBound struct { wall bool; at time.Time; unit timeUnit }` (unexported fields; `unit` is one of `unitDay`, `unitMinute`, `unitSecond`, `unitExact`)
  - `func ParseTimeBound(raw string) (TimeBound, error)` — plain `error` (no flag names)
  - `func (b TimeBound) AllowsSince(rec time.Time) bool`
  - `func (b TimeBound) AllowsUntil(rec time.Time) bool`
  - `func TimeRangeEmpty(since, until TimeBound) bool`
  - `func parseJiraTime(raw string) (time.Time, bool)` — the layouts currently in `normalizeRFC3339`; `normalizeRFC3339` becomes `parseJiraTime` + `Format(time.RFC3339)`.

- [ ] **Step 1: Write the failing tests** (`internal/jira/history_time_test.go`)

```go
func mustBound(t *testing.T, s string) *TimeBound {
	t.Helper()
	b, err := ParseTimeBound(s)
	if err != nil {
		t.Fatalf("ParseTimeBound(%q): %v", s, err)
	}
	return &b
}

func jt(t *testing.T, s string) time.Time {
	t.Helper()
	v, ok := parseJiraTime(s)
	if !ok {
		t.Fatalf("parseJiraTime(%q) failed", s)
	}
	return v
}

func TestParseTimeBoundFormats(t *testing.T) {
	for _, s := range []string{"2026-12-01", "2026-12-01T10:00", "2026-12-01 10:00", "2026-12-01T10:00:05",
		"2026-12-01 10:00:05", "2026-11-28 10:05+03:00", "2026-12-01T10:00Z", "2026-12-01T10:00:05+03:00",
		"2026-12-01T10:00:05+0300", "2026-12-01 10:00:05-05:00", "2026-12-01T10:00:05.432+03:00", "2026-12-01T07:00:05.5Z"} {
		if _, err := ParseTimeBound(s); err != nil {
			t.Fatalf("ParseTimeBound(%q) unexpected error: %v", s, err)
		}
	}
	for _, s := range []string{"", "2026/12/01", "yesterday", "2026-12-01T25:00", "2026-12-01T10:00:05.123", "01.12.2026"} {
		if _, err := ParseTimeBound(s); err == nil {
			t.Fatalf("ParseTimeBound(%q) must fail", s)
		}
	}
}

func TestTimeBoundInclusiveIntervals(t *testing.T) {
	cases := []struct {
		bound string
		until bool
		rec   string
		want  bool
	}{
		{"2026-12-01", true, "2026-12-01T23:59:59.999+0300", true},
		{"2026-12-01", true, "2026-12-02T00:00:00.000+0300", false},
		{"2026-12-01T10:00", true, "2026-12-01T10:00:59.999+0300", true},
		{"2026-12-01T10:00", true, "2026-12-01T10:01:00.000+0300", false},
		{"2026-12-01T10:00:05+03:00", true, "2026-12-01T10:00:05.432+0300", true},
		{"2026-12-01T10:00:05.000+03:00", true, "2026-12-01T10:00:05.432+0300", false},
		{"2026-12-01T10:00", false, "2026-12-01T10:00:00.000+0500", true},
		{"2026-12-01T10:00", false, "2026-12-01T09:59:59.000+0500", false},
		{"2026-12-01T10:00+03:00", false, "2026-12-01T12:00:00.000+0500", true},
		{"2026-12-01T10:00+03:00", false, "2026-12-01T11:59:00.000+0500", false},
		{"2026-11-28 10:05+03:00", false, "2026-11-28T10:05:00.000+0300", true},
	}
	for _, tc := range cases {
		b := mustBound(t, tc.bound)
		got := b.AllowsSince(jt(t, tc.rec))
		if tc.until {
			got = b.AllowsUntil(jt(t, tc.rec))
		}
		if got != tc.want {
			t.Fatalf("bound %q until=%v rec %q: got %v want %v", tc.bound, tc.until, tc.rec, got, tc.want)
		}
	}
}

func TestTimeRangeEmpty(t *testing.T) {
	cases := []struct {
		since, until string
		want         bool
	}{
		{"2026-12-01T15:00", "2026-12-01", false},
		{"2026-12-02", "2026-12-01", true},
		{"2026-12-01T10:00:30", "2026-12-01T10:00", false},
		{"2026-12-01T10:01", "2026-12-01T10:00", true},
		{"2026-12-01T10:00+03:00", "2026-12-01T09:00+03:00", true},
		{"2026-12-02", "2026-12-01T00:00+03:00", false}, // mixed kinds are not compared
	}
	for _, tc := range cases {
		if got := TimeRangeEmpty(*mustBound(t, tc.since), *mustBound(t, tc.until)); got != tc.want {
			t.Fatalf("TimeRangeEmpty(%q, %q) = %v, want %v", tc.since, tc.until, got, tc.want)
		}
	}
}

func TestNormalizeRFC3339DropsFractionButParseKeepsIt(t *testing.T) {
	if got := normalizeRFC3339("2026-12-01T09:12:45.432+0300"); got != "2026-12-01T09:12:45+03:00" {
		t.Fatalf("normalizeRFC3339 = %q", got)
	}
	if jt(t, "2026-12-01T09:12:45.432+0300").Nanosecond() != 432000000 {
		t.Fatal("parseJiraTime must keep milliseconds")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/jira -run 'TestParseTimeBound|TestTimeBound|TestTimeRangeEmpty|TestNormalizeRFC3339' -v`
Expected: FAIL (`undefined: ParseTimeBound`).

- [ ] **Step 3: Implement in `internal/jira/history_time.go`**

Parsing (input trimmed; `T` or a space between date and time):
- wall layouts: `2006-01-02` (`unitDay`), `2006-01-02T15:04` / `2006-01-02 15:04` (`unitMinute`), `2006-01-02T15:04:05` / `2006-01-02 15:04:05` (`unitSecond`); wall-clock components are stored in `at` as UTC.
- absolute layouts: the minute and second forms followed by `Z07:00` or `-0700` (`unitMinute` / `unitSecond`).
- Go accepts a fractional second even when the layout has none, so detect a fraction in the raw text (regexp `:\d{2}[.,]\d+`): with an offset it makes the bound `unitExact`; without an offset it is an error (`fractional seconds in %q require an explicit offset`). Any other mismatch: `unrecognized date or time %q`.

Semantics (§6.4): `start(loc)` is the wall components in `loc` for wall bounds, else `at`; `end` is `start + 1 day/1 minute/1 second`. `AllowsSince(rec)`: `!rec.Before(start(rec.Location()))`. `AllowsUntil(rec)`: exact → `!rec.After(start)`, else `rec.Before(end(rec.Location()))`. `TimeRangeEmpty`: `false` when one bound is wall and the other absolute; otherwise (wall bounds compared in UTC) `since.start` not before `until.end`, or after `until.start` when `until` is exact.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/jira -v`
Expected: PASS (existing client tests still pass after the `normalizeRFC3339` refactor).

- [ ] **Step 5: Commit**

```bash
git add internal/jira/history_time.go internal/jira/history_time_test.go internal/jira/client.go
git commit -m "feat(jira): add history time bounds with precision-based inclusive intervals"
```

---

### Task 5: History types, field index and `--field` matcher

**Files:**
- Modify: `internal/jira/types.go` (history types)
- Create: `internal/jira/history_fields.go`, `testdata/jira/history_fields.json`
- Test: `internal/jira/history_fields_test.go`

**Interfaces:**
- Consumes: `Field` (`internal/jira/types.go`).
- Produces (types in `types.go`):

```go
type IssueHistory struct {
	Key         string             `json:"key"`
	Summary     string             `json:"summary"`
	Total       int                `json:"total"`
	Shown       int                `json:"shown"`
	Truncated   bool               `json:"truncated,omitempty"`
	Histories   []HistoryRecord    `json:"histories"`
	Diagnostics HistoryDiagnostics `json:"-"`
}
type HistoryRecord struct {
	ID        string        `json:"id"`
	Created   string        `json:"created"`
	Author    *User         `json:"author"`
	Items     []HistoryItem `json:"items"`
	createdAt time.Time     // parsed created; zero when createdOK is false
	createdOK bool
}
type HistoryItem struct {
	Field         string `json:"field"`
	FieldID       string `json:"field_id"`
	FieldType     string `json:"field_type"`
	From          string `json:"from"`
	FromString    string `json:"from_string"`
	To            string `json:"to"`
	ToString      string `json:"to_string"`
	serverFieldID bool   // FieldID came from Jira's fieldId
}
// HistoryDiagnostics slices are nil when there is nothing to report (tests compare with reflect.DeepEqual).
type HistoryDiagnostics struct {
	Fetched            int             // records Jira returned
	ReportedTotal      int             // changelog.total (0 when absent)
	UnmatchedFields    []string        // typo candidates, in spec order
	UnmatchedAuthors   []string        // --author values with no author in the full history
	AmbiguousFields    []AmbiguousSpec // spec matched both system and custom fields
	SharedNames        []SharedName    // shown items whose name several current custom fields share
	UnknownCustomNames []string        // rename-hint candidates, sorted, deduplicated, uncapped
	UnparsedDates      int             // records dropped by --since/--until because created did not parse
}
type AmbiguousSpec struct {
	Spec     string
	FieldIDs []string // sorted
}
type SharedName struct {
	Name     string
	FieldIDs []string // sorted
}
```

- Produces (in `history_fields.go`, unexported):
  - `func foldKey(s string) string` — `strings.ToLower(strings.TrimSpace(s))`.
  - `func isHistoryKnownName(spec string) bool` — the §6.3 table keys (`fix version`, `version`, `component`, `link`, `key`, `worklogid`, `worklogtimespent`) or pseudo-fields (`workflow`, `remoteissuelink`, `projectimport`, `epic child`).
  - `func newFieldIndex(fields []Field) *fieldIndex`
  - `func (x *fieldIndex) deriveFieldID(fieldType, name, serverID string) string` — §6.3 steps 1–4.
  - `func (x *fieldIndex) candidates(spec string) []Field` — exact case-sensitive ID → that field only; else fold-ID ∪ fold-name matches, deduplicated, sorted by ID.
  - `func (x *fieldIndex) isCurrentCustomName(name string) bool`
  - `func (x *fieldIndex) sharedCustomIDs(name string) []string` — sorted IDs when ≥ 2 current custom fields share `name`, else `nil`.
  - `func splitFieldSpecs(raw []string, x *fieldIndex, historyNames map[string]bool) []string` — whole value first (candidate, known name, or `historyNames[foldKey(v)]`), else comma split; trims, drops empties, deduplicates by `foldKey`, keeps first spelling.
  - `func newFieldFilter(x *fieldIndex, specs []string) *fieldFilter`
  - `func (f *fieldFilter) matches(it HistoryItem) bool`
  - `func (f *fieldFilter) ambiguous() []AmbiguousSpec`
  - `func (f *fieldFilter) unresolved() []string` — specs with no candidates that are not known names (typo candidates before the history-name check).
  - `func (f *fieldFilter) wantsRenameHint() bool` — any spec with a custom candidate, or any unresolved spec.

- [ ] **Step 1: Create the fixture `testdata/jira/history_fields.json`**

```json
[
  {"id": "summary", "name": "Summary", "custom": false},
  {"id": "status", "name": "Status", "custom": false},
  {"id": "assignee", "name": "Assignee", "custom": false},
  {"id": "priority", "name": "Priority", "custom": false},
  {"id": "description", "name": "Description", "custom": false},
  {"id": "environment", "name": "Environment", "custom": false},
  {"id": "fixVersions", "name": "Fix Version/s", "custom": false},
  {"id": "issuelinks", "name": "Linked Issues", "custom": false},
  {"id": "worklog", "name": "Log Work", "custom": false},
  {"id": "customfield_10104", "name": "Sprint", "custom": true},
  {"id": "customfield_10500", "name": "Due Window", "custom": true},
  {"id": "customfield_10601", "name": "Team", "custom": true},
  {"id": "customfield_10602", "name": "Team", "custom": true},
  {"id": "customfield_10700", "name": "Environment", "custom": true},
  {"id": "customfield_10800", "name": "Готовность, %", "custom": true}
]
```

- [ ] **Step 2: Write the failing tests** (`internal/jira/history_fields_test.go`)

```go
func loadHistoryIndex(t *testing.T) *fieldIndex {
	t.Helper()
	var fs []Field
	if err := json.Unmarshal(readFixture(t, "history_fields.json"), &fs); err != nil {
		t.Fatal(err)
	}
	return newFieldIndex(fs)
}

func TestDeriveHistoryFieldID(t *testing.T) {
	x := loadHistoryIndex(t)
	cases := []struct{ typ, name, server, want string }{
		{"jira", "status", "", "status"},
		{"jira", "Fix Version", "", "fixVersions"},
		{"jira", "Link", "", "issuelinks"},
		{"jira", "WorklogId", "", "worklog"},
		{"jira", "WorklogTimeSpent", "", "worklog"},
		{"jira", "environment", "", "environment"},
		{"jira", "Workflow", "", ""},
		{"custom", "Sprint", "", "customfield_10104"},
		{"custom", "environment", "", "customfield_10700"},
		{"custom", "Team", "", ""},
		{"custom", "Old Due Window", "", ""},
		{"custom", "готовность, %", "", "customfield_10800"},
		{"custom", "Old Due Window", "customfield_10500", "customfield_10500"},
	}
	for _, tc := range cases {
		if got := x.deriveFieldID(tc.typ, tc.name, tc.server); got != tc.want {
			t.Fatalf("deriveFieldID(%q, %q, %q) = %q, want %q", tc.typ, tc.name, tc.server, got, tc.want)
		}
	}
}

func TestFieldCandidates(t *testing.T) {
	x := loadHistoryIndex(t)
	ids := func(fs []Field) []string {
		out := []string{}
		for _, f := range fs {
			out = append(out, f.ID)
		}
		return out
	}
	cases := map[string][]string{
		"environment":       {"environment"},
		"customfield_10700": {"customfield_10700"},
		"Environment":       {"customfield_10700", "environment"},
		"Status":            {"status"},
		"fix version/s":     {"fixVersions"},
		"Team":              {"customfield_10601", "customfield_10602"},
		"Link":              {},
		"Nope":              {},
	}
	for spec, want := range cases {
		if got := ids(x.candidates(spec)); !slices.Equal(got, want) {
			t.Fatalf("candidates(%q) = %v, want %v", spec, got, want)
		}
	}
}

func TestSplitFieldSpecs(t *testing.T) {
	x := loadHistoryIndex(t)
	hist := map[string]bool{"old due window": true, "team": true}
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"Готовность, %"}, []string{"Готовность, %"}},
		{[]string{"status,Sprint"}, []string{"status", "Sprint"}},
		{[]string{" status , ", "Status"}, []string{"status"}},
		{[]string{"Old Due Window,Due Window"}, []string{"Old Due Window", "Due Window"}},
		{[]string{"Foo, Bar"}, []string{"Foo", "Bar"}},
		{[]string{"", " , "}, []string{}},
	}
	for _, tc := range cases {
		got := splitFieldSpecs(tc.in, x, hist)
		if got == nil {
			got = []string{}
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("splitFieldSpecs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFieldFilterMatchesByCategory(t *testing.T) {
	x := loadHistoryIndex(t)
	item := func(typ, name, id string) HistoryItem { return HistoryItem{FieldType: typ, Field: name, FieldID: id} }
	all := []HistoryItem{
		item("jira", "environment", "environment"), item("custom", "Environment", "customfield_10700"),
		item("custom", "Team", ""), item("jira", "WorklogId", "worklog"), item("jira", "WorklogTimeSpent", "worklog"),
		item("jira", "Fix Version", "fixVersions"), item("jira", "Link", "issuelinks"),
		item("custom", "Old Due Window", ""), item("custom", "Due Window", "customfield_10500"), item("jira", "Workflow", ""),
	}
	cases := []struct {
		specs []string
		want  []string
	}{
		{[]string{"customfield_10700"}, []string{"Environment"}},
		{[]string{"environment"}, []string{"environment"}},
		{[]string{"Environment"}, []string{"environment", "Environment"}},
		{[]string{"customfield_10601"}, []string{"Team"}},
		{[]string{"Team"}, []string{"Team"}},
		{[]string{"worklog"}, []string{"WorklogId", "WorklogTimeSpent"}},
		{[]string{"Log Work"}, []string{"WorklogId", "WorklogTimeSpent"}},
		{[]string{"WorklogTimeSpent"}, []string{"WorklogTimeSpent"}},
		{[]string{"fixVersions"}, []string{"Fix Version"}},
		{[]string{"Fix Version/s"}, []string{"Fix Version"}},
		{[]string{"Fix Version"}, []string{"Fix Version"}},
		{[]string{"issuelinks"}, []string{"Link"}},
		{[]string{"Link"}, []string{"Link"}},
		{[]string{"Old Due Window"}, []string{"Old Due Window"}},
		{[]string{"customfield_10500"}, []string{"Due Window"}},
		{[]string{"Workflow"}, []string{"Workflow"}},
		{[]string{"status"}, []string{}},
	}
	for _, tc := range cases {
		f := newFieldFilter(x, tc.specs)
		got := []string{}
		for _, it := range all {
			if f.matches(it) {
				got = append(got, it.Field)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("specs %q matched %q, want %q", tc.specs, got, tc.want)
		}
	}
}

func TestFieldFilterDiagnostics(t *testing.T) {
	x := loadHistoryIndex(t)
	f := newFieldFilter(x, []string{"Environment", "Team", "Typo", "Workflow"})
	wantAmb := []AmbiguousSpec{{Spec: "Environment", FieldIDs: []string{"customfield_10700", "environment"}}}
	if got := f.ambiguous(); !reflect.DeepEqual(got, wantAmb) {
		t.Fatalf("ambiguous() = %+v, want %+v", got, wantAmb)
	}
	if got := f.unresolved(); !slices.Equal(got, []string{"Typo"}) {
		t.Fatalf("unresolved() = %q", got)
	}
	if !f.wantsRenameHint() {
		t.Fatal("custom candidate or unresolved spec must want the rename hint")
	}
	g := newFieldFilter(x, []string{"status", "Workflow"})
	if g.wantsRenameHint() || len(g.unresolved()) != 0 || len(g.ambiguous()) != 0 {
		t.Fatalf("system-only specs need no diagnostics: %+v %+v %v", g.unresolved(), g.ambiguous(), g.wantsRenameHint())
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/jira -run 'TestDeriveHistoryFieldID|TestFieldCandidates|TestSplitFieldSpecs|TestFieldFilter' -v`
Expected: FAIL (`undefined: newFieldIndex`).

- [ ] **Step 4: Implement the types and `history_fields.go`**

Matching rules are §6.3 points 1–5: for each spec keep its candidates and a `byName` flag (`isHistoryKnownName(spec) || len(candidates) == 0`). An item matches when (`byName` and `foldKey(it.Field) == foldKey(spec)`) or, for some candidate `F`: custom `F` → `it.FieldType == "custom"` and (`it.FieldID == F.ID` or (`it.FieldID == ""` and `foldKey(it.Field) == foldKey(F.Name)`)); system `F` → `it.FieldType != "custom"` and `it.FieldID == F.ID`. `ambiguous()` reports a spec only when its candidates include both system and custom fields. Reuse field lookup logic with `resolveFieldSpecs` where it fits; `resolveFieldSpecs` itself keeps its strict behaviour.

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/jira -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/jira/types.go internal/jira/history_fields.go internal/jira/history_fields_test.go testdata/jira/history_fields.json
git commit -m "feat(jira): add history field index with category-aware field matching"
```

---

### Task 6: `GetIssueHistory`

**Files:**
- Create: `internal/jira/history.go`, `testdata/jira/history_issue.json`
- Test: `internal/jira/history_test.go`

**Interfaces:**
- Consumes: Task 4 (`TimeBound`, `parseJiraTime`), Task 5 (types, `newFieldIndex`, `splitFieldSpecs`, `newFieldFilter`), existing `GetFields`, `rawUser.toUser`, `normalizeRFC3339`, `stringifyAny`.
- Produces:

```go
type HistoryOptions struct {
	Fields  []string   // raw --field values (non-empty, trimmed); split inside the domain
	Authors []string   // raw --author values (non-empty, trimmed); never split
	Since   *TimeBound
	Until   *TimeBound
}
func (c *Client) GetIssueHistory(ctx context.Context, key string, opts HistoryOptions) (*IssueHistory, error)
```

Missing `changelog` → `output.NewError(output.ExitError, "changelog_missing", fmt.Sprintf("Jira returned no changelog for %s", key), "")`.

- [ ] **Step 1: Create the fixture `testdata/jira/history_issue.json`** (record `10004` is deliberately before `10003`)

```json
{
  "id": "10123",
  "key": "PROJ-123",
  "fields": {"summary": "Upload fails for files with spaces"},
  "changelog": {
    "startAt": 0, "maxResults": 7, "total": 7,
    "histories": [
      {"id": "10001", "author": {"name": "ipetrov", "key": "JIRAUSER10100", "displayName": "Ivan Petrov", "active": true},
       "created": "2026-11-28T10:05:00.000+0300",
       "items": [
         {"field": "status", "fieldtype": "jira", "from": "1", "fromString": "Open", "to": "3", "toString": "In Progress"},
         {"field": "assignee", "fieldtype": "jira", "from": null, "fromString": null, "to": "ipetrov", "toString": "Ivan Petrov"}]},
      {"id": "10002", "created": "2026-11-29T09:00:00.000+0300",
       "items": [
         {"field": "Sprint", "fieldtype": "custom", "from": "1", "fromString": "Sprint 1", "to": "2", "toString": "Sprint 2"}]},
      {"id": "10004", "author": {"name": "osidorov", "key": "JIRAUSER10300", "displayName": "[X] Oleg Sidorov (Inactive)", "active": false},
       "created": "2026-12-01T09:12:45.432+0300",
       "items": [
         {"field": "Old Due Window", "fieldtype": "custom", "from": null, "fromString": null, "to": "2026-12-15", "toString": "15/Dec/26"},
         {"field": "description", "fieldtype": "jira", "from": null, "fromString": "Reproduced on *develop*.", "to": null,
          "toString": "Reproduced on *develop* with {{a b.txt}}.\nSteps:\n1. Upload a file whose name contains spaces\n2. Observe HTTP 500 from the upload endpoint"}]},
      {"id": "10003", "author": null, "created": "2026-11-30T13:31:00.000+0300",
       "items": [
         {"field": "Fix Version", "fieldtype": "jira", "from": null, "fromString": null, "to": "10400", "toString": "1.4"},
         {"field": "Link", "fieldtype": "jira", "from": null, "fromString": null, "to": "PROJ-124", "toString": "This issue blocks PROJ-124"}]},
      {"id": "10005", "author": {"name": "asmirnova", "key": "JIRAUSER10200", "displayName": "Anna Smirnova", "active": true},
       "created": "2026-12-02T18:40:00.000+0300",
       "items": [
         {"field": "Due Window", "fieldtype": "custom", "from": "2026-12-15", "fromString": "15/Dec/26", "to": "2026-12-20", "toString": "20/Dec/26"},
         {"field": "Team", "fieldtype": "custom", "from": "1", "fromString": "Alpha", "to": "2", "toString": "Beta"}]},
      {"id": "10006", "author": {"name": "ipetrov", "key": "JIRAUSER10100", "displayName": "Ivan Petrov", "active": true},
       "created": "2026-12-03T08:00:00.000+0300",
       "items": [
         {"field": "environment", "fieldtype": "jira", "from": null, "fromString": "staging", "to": null, "toString": "production"},
         {"field": "Environment", "fieldtype": "custom", "from": null, "fromString": "A", "to": null, "toString": "B"},
         {"field": "WorklogId", "fieldtype": "jira", "from": null, "fromString": null, "to": "30001", "toString": "30001"},
         {"field": "WorklogTimeSpent", "fieldtype": "jira", "from": "3600", "fromString": "3600", "to": "7200", "toString": "7200"},
         {"field": "Готовность, %", "fieldtype": "custom", "from": null, "fromString": "10", "to": null, "toString": "20"},
         {"field": "Workflow", "fieldtype": "jira", "from": "10000", "fromString": "Default", "to": "10100", "toString": "Software"},
         {"field": "priority", "fieldtype": "jira", "from": "3", "fromString": "", "to": "2", "toString": "High"}]},
      {"id": "10007", "author": {"name": "ipetrov", "key": "JIRAUSER10100", "displayName": "Ivan Petrov", "active": true},
       "created": "2026-12-04T10:00:00.000+0300", "items": []}
    ]
  }
}
```

- [ ] **Step 2: Write the failing tests** (`internal/jira/history_test.go`)

```go
func newHistoryTestClient(t *testing.T, issueJSON string) (*Client, *[]string) {
	t.Helper()
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/field":
			_, _ = w.Write(readFixture(t, "history_fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write([]byte(issueJSON))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	return New(hc), &reqs
}

func historyIDs(h *IssueHistory) []string {
	out := []string{}
	for _, r := range h.Histories {
		out = append(out, r.ID)
	}
	return out
}

func historyPairs(h *IssueHistory) []string {
	out := []string{}
	for _, r := range h.Histories {
		for _, it := range r.Items {
			out = append(out, r.ID+":"+it.Field)
		}
	}
	return out
}

func TestGetIssueHistoryNormalizesSortsAndDerivesIDs(t *testing.T) {
	c, reqs := newHistoryTestClient(t, string(readFixture(t, "history_issue.json")))
	h, err := c.GetIssueHistory(context.Background(), "PROJ-123", HistoryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/rest/api/2/issue/PROJ-123?expand=changelog&fields=summary", "/rest/api/2/field"}; !slices.Equal(*reqs, want) {
		t.Fatalf("requests = %q, want %q", *reqs, want)
	}
	if h.Key != "PROJ-123" || h.Summary != "Upload fails for files with spaces" || h.Total != 7 || h.Shown != 7 || h.Truncated {
		t.Fatalf("header fields: %+v", h)
	}
	if got := historyIDs(h); !slices.Equal(got, []string{"10001", "10002", "10003", "10004", "10005", "10006", "10007"}) {
		t.Fatalf("order = %q", got)
	}
	if h.Histories[3].Created != "2026-12-01T09:12:45+03:00" || h.Histories[1].Author != nil || h.Histories[2].Author != nil {
		t.Fatalf("created/author normalization: %+v", h.Histories[1:4])
	}
	if a := h.Histories[3].Author; a == nil || a.Username != "osidorov" || a.Active {
		t.Fatalf("inactive author: %+v", a)
	}
	if h.Histories[6].Items == nil || len(h.Histories[6].Items) != 0 {
		t.Fatal("empty items must be a non-nil empty slice")
	}
	ids := map[string]string{}
	for _, r := range h.Histories {
		for _, it := range r.Items {
			ids[it.Field] = it.FieldID
		}
	}
	want := map[string]string{
		"status": "status", "assignee": "assignee", "Sprint": "customfield_10104", "Fix Version": "fixVersions",
		"Link": "issuelinks", "Old Due Window": "", "description": "description", "Due Window": "customfield_10500",
		"Team": "", "environment": "environment", "Environment": "customfield_10700", "WorklogId": "worklog",
		"WorklogTimeSpent": "worklog", "Готовность, %": "customfield_10800", "Workflow": "", "priority": "priority",
	}
	if !maps.Equal(ids, want) {
		t.Fatalf("field ids = %v, want %v", ids, want)
	}
	assignee := h.Histories[0].Items[1]
	priority := h.Histories[5].Items[6]
	if assignee.From != "" || assignee.FromString != "" || priority.FromString != "" || priority.From != "3" {
		t.Fatalf("null/empty values: %+v %+v", assignee, priority)
	}
}

func TestGetIssueHistoryFieldFilterAndDiagnostics(t *testing.T) {
	fixture := string(readFixture(t, "history_issue.json"))
	cases := []struct {
		name      string
		fields    []string
		pairs     []string
		unknown   []string
		shared    []SharedName
		ambiguous []AmbiguousSpec
		unmatched []string
	}{
		{"current name hints old name", []string{"Due Window"}, []string{"10005:Due Window"}, []string{"Old Due Window"}, nil, nil, nil},
		{"id hints old name", []string{"customfield_10500"}, []string{"10005:Due Window"}, []string{"Old Due Window"}, nil, nil, nil},
		{"old and new names", []string{"Old Due Window,Due Window"}, []string{"10004:Old Due Window", "10005:Due Window"}, nil, nil, nil, nil},
		{"shared name via id", []string{"customfield_10601"}, []string{"10005:Team"}, []string{"Old Due Window"},
			[]SharedName{{Name: "Team", FieldIDs: []string{"customfield_10601", "customfield_10602"}}}, nil, nil},
		{"system vs custom ambiguity", []string{"Environment"}, []string{"10006:environment", "10006:Environment"}, []string{"Old Due Window"},
			nil, []AmbiguousSpec{{Spec: "Environment", FieldIDs: []string{"customfield_10700", "environment"}}}, nil},
		{"system only", []string{"environment"}, []string{"10006:environment"}, nil, nil, nil, nil},
		{"typo", []string{"Stauts"}, []string{}, []string{"Old Due Window"}, nil, nil, []string{"Stauts"}},
		{"pseudo field", []string{"Workflow"}, []string{"10006:Workflow"}, nil, nil, nil, nil},
		{"comma inside a field name", []string{"Готовность, %"}, []string{"10006:Готовность, %"}, []string{"Old Due Window"}, nil, nil, nil},
		{"duplicates collapse", []string{"status", "Status"}, []string{"10001:status"}, nil, nil, nil, nil},
		{"id and history name overlap", []string{"fixVersions", "Fix Version"}, []string{"10003:Fix Version"}, nil, nil, nil, nil},
	}
	for _, tc := range cases {
		c, _ := newHistoryTestClient(t, fixture)
		h, err := c.GetIssueHistory(context.Background(), "PROJ-123", HistoryOptions{Fields: tc.fields})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		d := h.Diagnostics
		if got := historyPairs(h); !slices.Equal(got, tc.pairs) {
			t.Fatalf("%s: pairs = %q, want %q", tc.name, got, tc.pairs)
		}
		if !slices.Equal(d.UnknownCustomNames, tc.unknown) || !reflect.DeepEqual(d.SharedNames, tc.shared) ||
			!reflect.DeepEqual(d.AmbiguousFields, tc.ambiguous) || !slices.Equal(d.UnmatchedFields, tc.unmatched) {
			t.Fatalf("%s: diagnostics = %+v", tc.name, d)
		}
		if h.Total != 7 || h.Shown != len(h.Histories) {
			t.Fatalf("%s: total/shown = %d/%d", tc.name, h.Total, h.Shown)
		}
	}
}

func TestGetIssueHistoryAuthorsAndTimeFilters(t *testing.T) {
	fixture := string(readFixture(t, "history_issue.json"))
	cases := []struct {
		name      string
		opts      HistoryOptions
		ids       []string
		unmatched []string
	}{
		{"username", HistoryOptions{Authors: []string{"ipetrov"}}, []string{"10001", "10006", "10007"}, nil},
		{"key", HistoryOptions{Authors: []string{"JIRAUSER10200"}}, []string{"10005"}, nil},
		{"display name folded", HistoryOptions{Authors: []string{"anna smirnova"}}, []string{"10005"}, nil},
		{"inactive", HistoryOptions{Authors: []string{"osidorov"}}, []string{"10004"}, nil},
		{"several", HistoryOptions{Authors: []string{"ipetrov", "asmirnova"}}, []string{"10001", "10005", "10006", "10007"}, nil},
		{"comma is not split", HistoryOptions{Authors: []string{"ipetrov, asmirnova"}}, []string{}, []string{"ipetrov, asmirnova"}},
		{"author check uses the full history", HistoryOptions{Authors: []string{"asmirnova"}, Since: mustBound(t, "2026-12-03")}, []string{}, nil},
		{"day range", HistoryOptions{Since: mustBound(t, "2026-12-01"), Until: mustBound(t, "2026-12-02")}, []string{"10004", "10005"}, nil},
		{"until second includes millis", HistoryOptions{Until: mustBound(t, "2026-12-01T09:12:45+03:00")}, []string{"10001", "10002", "10003", "10004"}, nil},
		{"until wall minute", HistoryOptions{Until: mustBound(t, "2026-12-01 09:12")}, []string{"10001", "10002", "10003", "10004"}, nil},
		{"since wall minute", HistoryOptions{Since: mustBound(t, "2026-12-01T09:13")}, []string{"10005", "10006", "10007"}, nil},
	}
	for _, tc := range cases {
		c, _ := newHistoryTestClient(t, fixture)
		h, err := c.GetIssueHistory(context.Background(), "PROJ-123", tc.opts)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := historyIDs(h); !slices.Equal(got, tc.ids) || !slices.Equal(h.Diagnostics.UnmatchedAuthors, tc.unmatched) {
			t.Fatalf("%s: ids=%q unmatched=%q", tc.name, got, h.Diagnostics.UnmatchedAuthors)
		}
	}
}

func TestGetIssueHistoryEdgeResponses(t *testing.T) {
	ctx := context.Background()
	rec := func(id, created, items string) string {
		return `{"id":"` + id + `","created":"` + created + `","items":[` + items + `]}`
	}
	status := `{"field":"status","fieldtype":"jira","fromString":"Open","toString":"Done"}`
	issue := func(key, changelog string) string {
		return `{"key":"` + key + `","fields":{"summary":"S"}` + changelog + `}`
	}

	t.Run("missing changelog", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", ""))
		_, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.ExitCode != output.ExitError || ce.Code != "changelog_missing" {
			t.Fatalf("want changelog_missing exit 1, got %v", err)
		}
	})
	t.Run("truncated", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":5,"histories":[`+
			rec("1", "2026-12-01T10:00:00.000+0300", status)+`,`+rec("2", "2026-12-02T10:00:00.000+0300", status)+`]}`))
		h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if h.Total != 5 || !h.Truncated || h.Diagnostics.Fetched != 2 || h.Diagnostics.ReportedTotal != 5 {
			t.Fatalf("truncation: %+v", h)
		}
	})
	t.Run("total absent or smaller", func(t *testing.T) {
		for _, cl := range []string{`"histories":[`, `"total":0,"histories":[`} {
			c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{`+cl+rec("1", "2026-12-01T10:00:00.000+0300", status)+`]}`))
			h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
			if h.Total != 1 || h.Truncated {
				t.Fatalf("%s: total=%d truncated=%v", cl, h.Total, h.Truncated)
			}
		}
	})
	t.Run("empty history skips not-found checks", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":0,"histories":[]}`))
		h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Authors: []string{"nobody"}, Fields: []string{"Typo"}})
		if h.Histories == nil || h.Shown != 0 || len(h.Diagnostics.UnmatchedAuthors) != 0 || len(h.Diagnostics.UnmatchedFields) != 0 {
			t.Fatalf("empty history: %+v", h)
		}
	})
	t.Run("unparsed created", func(t *testing.T) {
		body := issue("PROJ-123", `,"changelog":{"total":2,"histories":[`+rec("1", "garbage", status)+`,`+rec("2", "2026-12-02T10:00:00.000+0300", status)+`]}`)
		c, _ := newHistoryTestClient(t, body)
		h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if !slices.Equal(historyIDs(h), []string{"1", "2"}) {
			t.Fatalf("no time filter keeps server order: %q", historyIDs(h))
		}
		c, _ = newHistoryTestClient(t, body)
		h, _ = c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Since: mustBound(t, "2026-12-01")})
		if !slices.Equal(historyIDs(h), []string{"2"}) || h.Diagnostics.UnparsedDates != 1 {
			t.Fatalf("time filter drops unparsed records: %q %+v", historyIDs(h), h.Diagnostics)
		}
	})
	t.Run("moved key", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("NEW-5", `,"changelog":{"total":0,"histories":[]}`))
		h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if h.Key != "NEW-5" {
			t.Fatalf("key = %q, want NEW-5", h.Key)
		}
	})
	t.Run("numeric values", func(t *testing.T) {
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+
			rec("1", "2026-12-01T10:00:00.000+0300", `{"field":"timespent","fieldtype":"jira","from":3600,"fromString":"3600","to":7200,"toString":"7200"}`)+`]}`))
		h, err := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if err != nil || h.Histories[0].Items[0].From != "3600" || h.Histories[0].Items[0].To != "7200" {
			t.Fatalf("numeric values: %+v err=%v", h, err)
		}
	})
	t.Run("rename candidates and server fieldId", func(t *testing.T) {
		items := `{"field":"Team","fieldtype":"custom","fieldId":"customfield_10601","fromString":"A","toString":"B"},` +
			`{"field":"Epic Child","fieldtype":"custom","fromString":"","toString":"PROJ-7"},` +
			`{"field":"Summary","fieldtype":"custom","fromString":"x","toString":"y"}`
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":1,"histories":[`+rec("1", "2026-12-01T10:00:00.000+0300", items)+`]}`))
		h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{Fields: []string{"customfield_10601"}})
		if h.Diagnostics.SharedNames != nil || h.Histories[0].Items[0].FieldID != "customfield_10601" {
			t.Fatalf("server fieldId must win and suppress the shared-name warning: %+v", h)
		}
		// Epic Child is never a candidate; an old custom name equal to a system field name ("Summary") is.
		if !slices.Equal(h.Diagnostics.UnknownCustomNames, []string{"Summary"}) {
			t.Fatalf("rename candidates = %q", h.Diagnostics.UnknownCustomNames)
		}
	})
	t.Run("identical created keeps server order", func(t *testing.T) {
		same := "2026-12-01T10:00:00.000+0300"
		c, _ := newHistoryTestClient(t, issue("PROJ-123", `,"changelog":{"total":2,"histories":[`+rec("2", same, status)+`,`+rec("1", same, status)+`]}`))
		h, _ := c.GetIssueHistory(ctx, "PROJ-123", HistoryOptions{})
		if !slices.Equal(historyIDs(h), []string{"2", "1"}) {
			t.Fatalf("stable order: %q", historyIDs(h))
		}
	})
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/jira -run TestGetIssueHistory -v`
Expected: FAIL (`c.GetIssueHistory undefined`).

- [ ] **Step 4: Implement `GetIssueHistory` in `internal/jira/history.go`**

Decode the issue into an unexported raw struct: `key`, `fields.summary`, `changelog` as a pointer (`total *int`, `histories`); history `id any`, `author *rawUser`, `created string`, `items`; item values `from`/`fromString`/`to`/`toString` as `any` (string as is, `nil` → `""`, numbers via `stringifyAny`), `fieldId string`. Pipeline, in this order:

1. GET the issue (`url.Values` with `expand=changelog`, `fields=summary`); `changelog == nil` → `changelog_missing`.
2. `GetFields`, `newFieldIndex`.
3. Build records: `normalizeRFC3339(created)` for output, `parseJiraTime` for `createdAt`/`createdOK`, `Author: raw.Author.toUser()`, `FieldID: x.deriveFieldID(...)`, `serverFieldID` when Jira sent one; `Items` never `nil`.
4. Stable sort by `createdAt` only when every record parsed.
5. Counters: `Fetched`, `ReportedTotal`, `Total`, `Truncated` (§6.2).
6. Full-history checks (skipped when there are no records): history name set (`foldKey(item.Field)`), `UnmatchedAuthors` (value equal by `strings.EqualFold` to no author's username, key or display name), `splitFieldSpecs`, `newFieldFilter`, `UnmatchedFields` = `unresolved()` specs whose `foldKey` is not in the history name set, `AmbiguousFields` = `ambiguous()`.
7. Record filters: with `Since`/`Until` set, drop records with `!createdOK` (count `UnparsedDates`) and apply `AllowsSince`/`AllowsUntil`; with authors set, keep records whose author matches any value.
8. With field specs: keep only matching items, drop records left without items; collect `SharedNames` from kept items that are custom, have `FieldID == ""`, `!serverFieldID` and `sharedCustomIDs(name) != nil` (one entry per name, ordered by name); if `wantsRenameHint()`, `UnknownCustomNames` = sorted unique names of custom items in step-7 records that are not matched, not `isCurrentCustomName`, and not `Epic Child`.
9. `Shown = len(Histories)`; `Histories` never `nil`; diagnostic slices stay `nil` when empty.

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/jira -race -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/jira/history.go internal/jira/history_test.go testdata/jira/history_issue.json
git commit -m "feat(jira): add GetIssueHistory with filters and structured diagnostics"
```

---

### Task 7: CLI command `jira issue history`

**Files:**
- Create: `internal/cli/jira_history.go`, `internal/cli/jira_history_test.go`, `testdata/golden/jira_issue_history.txt`
- Modify: `internal/cli/jira.go` (register, `Long` texts), `internal/cli/root.go` (`outputFlagSupportedCommands`), `internal/cli/read_test.go` (`setupStage1TestEnv`, `TestJSONOutputFileUnescapedAndEnvelopeMetadata`), `internal/cli/canary_test.go`

**Interfaces:**
- Consumes: `jira.ParseTimeBound`, `jira.TimeRangeEmpty`, `(*jira.Client).GetIssueHistory`, `jira.HistoryOptions`, `jira.IssueHistory` (Tasks 4–6); `output.OneLine` (Task 1); `writeTestConfig` (`internal/cli/jira_write_test.go`), `runCLI`, `mustReadTestdata`.
- Produces: `newJiraIssueHistoryCmd(a *app) *cobra.Command`; `formatIssueHistoryText(res profile.Resolved, h *jira.IssueHistory) string`; `historyWarnings(h *jira.IssueHistory) []string`.

**Fixed copy:**
- `Short`: `Show who changed which Jira issue fields and when (the History tab)`
- `Long`: `Print the change history of a Jira issue (the web UI's History tab) via GET /rest/api/2/issue/{key}?expand=changelog: who changed which field and when, with old and new values, oldest first. Filter with --field (name or ID; repeat it or separate with commas), --since/--until (YYYY-MM-DD, YYYY-MM-DD HH:MM[:SS], or a timestamp with an offset; inclusive) and --author (username, user key, or display name; repeat the flag for several authors). Text output shortens values to one line; --json returns full values. Limits: history only records changes made through Jira events (computed or scripted fields and values written around events never appear), values set at creation have no entries, and Jira Data Center stores field names, not IDs, so renamed custom fields appear under their old names.`
- `Example`: `  atlctl jira issue history PROJ-123\n  atlctl jira issue history PROJ-123 --field Status --field customfield_10500 --since 2026-12-01\n  atlctl jira issue history PROJ-123 --author ipetrov --reverse --json`
- Usage errors (`output.ExitUsage`): `empty_field_filter` — `--field requires a non-empty field name or ID`; `empty_author_filter` — `--author requires a non-empty username, user key, or display name`; `invalid_time` — `invalid --since value "X": <domain error>` (or `--until`) with hint `use YYYY-MM-DD, YYYY-MM-DD HH:MM[:SS], or a timestamp with an offset such as 2026-12-01T10:00:00+03:00`; `invalid_time_range` — `--since is after --until; the time range is empty`.
- Warnings, in this order: `warning: Jira returned %d of %d history records; the rest is not available through the REST API`; `warning: %d history record(s) excluded by --since/--until: their timestamps could not be parsed`; per spec `warning: --field %q is not a Jira field and does not occur in this issue's history`; per spec `warning: --field %q matches several fields (%s); pass a field ID to narrow the result` (IDs joined `", "`); per name `warning: history field name %q is shared by fields %s; Jira Data Center stores only names in history, so these changes may belong to any of them`; per value `warning: --author %q did not match any author in this issue's history`; last `hint: the history also has custom fields that are not current Jira fields (renamed or deleted): %s; if one of them is an old name of the field you need, add it to --field` (first 10 names `%q` joined `", "`, then `, … and N more` when longer).
- Text: `KEY: summary`; empty → `KEY: no history records` when `Total == 0`, else `no history records match the filters`; footer `shown N of M history records`.

- [ ] **Step 1: Create the golden file `testdata/golden/jira_issue_history.txt`** (exact bytes; `<HOST>` is replaced in the test; trailing newline after the footer)

```
[personal · <HOST>]
PROJ-123: Upload fails for files with spaces
DATE                    AUTHOR               FIELD             FROM                      TO
2026-11-28 10:05+03:00  ipetrov              status            Open                      In Progress
2026-11-28 10:05+03:00  ipetrov              assignee          —                         Ivan Petrov
2026-11-29 09:00+03:00  —                    Sprint            Sprint 1                  Sprint 2
2026-11-30 13:31+03:00  —                    Fix Version       —                         1.4
2026-11-30 13:31+03:00  —                    Link              —                         This issue blocks PROJ-124
2026-12-01 09:12+03:00  osidorov (inactive)  Old Due Window    —                         15/Dec/26
2026-12-01 09:12+03:00  osidorov (inactive)  description       Reproduced on *develop*.  Reproduced on *develop* with {{a b.txt}}. Steps: 1. Upload a file whose name co…
2026-12-02 18:40+03:00  asmirnova            Due Window        15/Dec/26                 20/Dec/26
2026-12-02 18:40+03:00  asmirnova            Team              Alpha                     Beta
2026-12-03 08:00+03:00  ipetrov              environment       staging                   production
2026-12-03 08:00+03:00  ipetrov              Environment       A                         B
2026-12-03 08:00+03:00  ipetrov              WorklogId         —                         30001
2026-12-03 08:00+03:00  ipetrov              WorklogTimeSpent  3600                      7200
2026-12-03 08:00+03:00  ipetrov              Готовность, %     10                        20
2026-12-03 08:00+03:00  ipetrov              Workflow          Default                   Software
2026-12-03 08:00+03:00  ipetrov              priority          3                         High
2026-12-04 10:00+03:00  ipetrov              —                 —                         —
shown 7 of 7 history records
```

- [ ] **Step 2: Write the failing tests** (`internal/cli/jira_history_test.go`)

```go
// newHistoryCLIServer serves history_fields.json and the given issue body; status != 0 answers every request with that status.
func newHistoryCLIServer(t *testing.T, issueBody []byte, status int) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"errorMessages":["synthetic failure"]}`))
			return
		}
		switch r.URL.Path {
		case "/rest/api/2/project": // bare keys refresh the project cache; a 404 here would add a stderr warning
			_, _ = w.Write([]byte(`[{"key":"PROJ"}]`))
		case "/rest/api/2/field":
			_, _ = w.Write(mustReadTestdata(t, "jira", "history_fields.json"))
		case "/rest/api/2/issue/PROJ-123":
			_, _ = w.Write(issueBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

func TestJiraIssueHistoryTextGoldenAndOutputFiles(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	tmp := t.TempDir()
	want := strings.ReplaceAll(string(mustReadTestdata(t, "golden", "jira_issue_history.txt")), "<HOST>", config.DisplayHost(url))
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123")
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("golden mismatch code=%d err=%q\n--- got ---\n%s\n--- want ---\n%s", code, errOut, out, want)
	}
	txt := filepath.Join(tmp, "h.txt")
	code, out, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "-o", txt)
	raw, _ := os.ReadFile(txt)
	if code != 0 || !strings.HasPrefix(out, "written: "+txt+" (") || string(raw) != want {
		t.Fatalf("-o text: code=%d out=%q", code, out)
	}
	js := filepath.Join(tmp, "h.json")
	code, _, _ = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--json", "-o", js)
	raw, _ = os.ReadFile(js)
	if code != 0 || !strings.Contains(string(raw), `"key": "PROJ-123"`) {
		t.Fatalf("-o json: code=%d\n%s", code, raw)
	}
}

func TestJiraIssueHistoryJSONEnvelope(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	code, out, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123", "--json")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	var env struct {
		SchemaVersion int    `json:"schema_version"`
		Profile       string `json:"profile"`
		Data          struct {
			Key       string `json:"key"`
			Total     int    `json:"total"`
			Shown     int    `json:"shown"`
			Histories []struct {
				ID     string          `json:"id"`
				Author json.RawMessage `json:"author"`
				Items  []struct {
					Field   string `json:"field"`
					FieldID string `json:"field_id"`
				} `json:"items"`
			} `json:"histories"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	d := env.Data
	if env.SchemaVersion != 1 || env.Profile != "personal" || d.Key != "PROJ-123" || d.Total != 7 || d.Shown != 7 || len(d.Histories) != 7 {
		t.Fatalf("envelope: %+v", env)
	}
	if string(d.Histories[1].Author) != "null" || string(d.Histories[2].Author) != "null" || strings.Contains(out, `"truncated"`) || !strings.Contains(out, `"items":[]`) {
		t.Fatalf("null author / truncated / empty items:\n%s", out)
	}
	if d.Histories[4].Items[1].Field != "Team" || d.Histories[4].Items[1].FieldID != "" || d.Histories[1].Items[0].FieldID != "customfield_10104" {
		t.Fatalf("field ids: %+v", d.Histories)
	}
}

func TestJiraIssueHistoryReverseAndURLTarget(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	code, out, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, "jira", "issue", "history", url+"/browse/proj-123", "--reverse", "--json")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	var env struct {
		Data struct {
			Histories []struct {
				ID string `json:"id"`
			} `json:"histories"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(out), &env)
	got := []string{}
	for _, h := range env.Data.Histories {
		got = append(got, h.ID)
	}
	if !slices.Equal(got, []string{"10007", "10006", "10005", "10004", "10003", "10002", "10001"}) {
		t.Fatalf("reverse order = %q", got)
	}
	_, out, _ = runCLI(t, cfgPath, t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123", "--reverse")
	if lines := strings.Split(out, "\n"); !strings.HasPrefix(lines[3], "2026-12-04 10:00+03:00") {
		t.Fatalf("text reverse first row: %q", lines[3])
	}
}

func TestJiraIssueHistoryWarningsText(t *testing.T) {
	url, _ := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	tmp := t.TempDir()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123",
		"--field", "Stauts", "--field", "Environment", "--field", "customfield_10601")
	wantErr := `warning: --field "Stauts" is not a Jira field and does not occur in this issue's history
warning: --field "Environment" matches several fields (customfield_10700, environment); pass a field ID to narrow the result
warning: history field name "Team" is shared by fields customfield_10601, customfield_10602; Jira Data Center stores only names in history, so these changes may belong to any of them
hint: the history also has custom fields that are not current Jira fields (renamed or deleted): "Old Due Window"; if one of them is an old name of the field you need, add it to --field
`
	if code != 0 || errOut != wantErr || !strings.HasSuffix(out, "shown 2 of 7 history records\n") {
		t.Fatalf("code=%d\nstderr:\n%s\nstdout:\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--author", "nobody")
	if code != 0 || errOut != "warning: --author \"nobody\" did not match any author in this issue's history\n" ||
		!strings.Contains(out, "no history records match the filters\nshown 0 of 7 history records\n") {
		t.Fatalf("author warning: code=%d err=%q out=%q", code, errOut, out)
	}

	emptyURL, _ := newHistoryCLIServer(t, []byte(`{"key":"PROJ-123","fields":{"summary":"S"},"changelog":{"total":0,"histories":[]}}`), 0)
	emptyCfg := writeTestConfig(t, emptyURL, false, "tok")
	code, out, errOut = runCLI(t, emptyCfg, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--author", "nobody")
	if code != 0 || errOut != "" || !strings.Contains(out, "PROJ-123: no history records\nshown 0 of 0 history records\n") {
		t.Fatalf("empty history: code=%d err=%q out=%q", code, errOut, out)
	}

	truncURL, _ := newHistoryCLIServer(t, []byte(`{"key":"PROJ-123","fields":{"summary":"S"},"changelog":{"total":5,"histories":[`+
		`{"id":"1","created":"garbage","items":[{"field":"status","fieldtype":"jira","fromString":"Open","toString":"Done"}]},`+
		`{"id":"2","created":"2026-12-02T10:00:00.000+0300","items":[{"field":"status","fieldtype":"jira","fromString":"Done","toString":"Open"}]}]}}`), 0)
	truncCfg := writeTestConfig(t, truncURL, false, "tok")
	code, out, errOut = runCLI(t, truncCfg, tmp, "", nil, "jira", "issue", "history", "PROJ-123", "--since", "2026-12-01", "--json")
	if code != 0 || errOut != "warning: Jira returned 2 of 5 history records; the rest is not available through the REST API\n"+
		"warning: 1 history record(s) excluded by --since/--until: their timestamps could not be parsed\n" || !strings.Contains(out, `"truncated":true`) {
		t.Fatalf("truncated: code=%d err=%q out=%q", code, errOut, out)
	}
}

func TestHistoryWarningsCapsRenameHint(t *testing.T) {
	names := []string{}
	for i := 1; i <= 12; i++ {
		names = append(names, fmt.Sprintf("F%02d", i))
	}
	got := historyWarnings(&jira.IssueHistory{Diagnostics: jira.HistoryDiagnostics{UnknownCustomNames: names}})
	want := `hint: the history also has custom fields that are not current Jira fields (renamed or deleted): "F01", "F02", "F03", "F04", "F05", "F06", "F07", "F08", "F09", "F10", … and 2 more; if one of them is an old name of the field you need, add it to --field`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q", got)
	}
}

func TestFormatIssueHistoryTextAuthorLabelsAndEmptyItems(t *testing.T) {
	res := profile.Resolved{ProfileName: "personal", InstanceURL: "https://jira.example.com"}
	h := &jira.IssueHistory{Key: "PROJ-1", Summary: "S", Total: 3, Shown: 3, Histories: []jira.HistoryRecord{
		{ID: "1", Created: "2026-12-01T10:00:00+03:00", Author: &jira.User{DisplayName: "[X] Old User (Inactive)"}, Items: []jira.HistoryItem{{Field: "status", ToString: "Done"}}},
		{ID: "2", Created: "2026-12-01T11:00:00+03:00", Author: &jira.User{Username: "jdoe"}, Items: []jira.HistoryItem{{Field: "status", ToString: "Open"}}},
		{ID: "3", Created: "2026-12-01T12:00:00+03:00", Author: &jira.User{Key: "JIRAUSER1", Active: true}, Items: []jira.HistoryItem{}},
	}}
	out := formatIssueHistoryText(res, h)
	for _, want := range []string{"[X] Old User (Inactive)  status", "jdoe (inactive)", "JIRAUSER1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "(Inactive) (inactive)") || !strings.Contains(out, "2026-12-01 12:00+03:00  JIRAUSER1") {
		t.Fatalf("labels / empty-items row:\n%s", out)
	}
}

func TestJiraIssueHistoryUsageErrorsSendNoRequests(t *testing.T) {
	url, hits := newHistoryCLIServer(t, mustReadTestdata(t, "jira", "history_issue.json"), 0)
	cfgPath := writeTestConfig(t, url, false, "tok")
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"not-a-key"}, "invalid Jira target"},
		{[]string{"PROJ-123", "--since", "2026/12/01"}, `invalid --since value "2026/12/01"`},
		{[]string{"PROJ-123", "--until", "tomorrow"}, `invalid --until value "tomorrow"`},
		{[]string{"PROJ-123", "--since", "2026-12-02", "--until", "2026-12-01"}, "--since is after --until"},
		{[]string{"PROJ-123", "--field", ""}, "--field requires a non-empty field name or ID"},
		{[]string{"PROJ-123", "--field", " , "}, "--field requires a non-empty field name or ID"},
		{[]string{"PROJ-123", "--author", "  "}, "--author requires a non-empty username, user key, or display name"},
	}
	for _, tc := range cases {
		code, _, errOut := runCLI(t, cfgPath, t.TempDir(), "", nil, append([]string{"jira", "issue", "history"}, tc.args...)...)
		if code != output.ExitUsage || !strings.Contains(errOut, tc.want) {
			t.Fatalf("%v: code=%d err=%q", tc.args, code, errOut)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("usage errors sent %d HTTP requests", n)
	}
}

func TestJiraIssueHistoryHTTPErrorCodes(t *testing.T) {
	for status, want := range map[int]int{404: output.ExitNotFound, 401: output.ExitPermission, 403: output.ExitPermission, 500: output.ExitNetwork} {
		url, _ := newHistoryCLIServer(t, nil, status)
		code, _, errOut := runCLI(t, writeTestConfig(t, url, false, "tok"), t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123")
		if code != want {
			t.Fatalf("status %d: code=%d want %d err=%q", status, code, want, errOut)
		}
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	closedURL := srv.URL
	srv.Close()
	code, _, _ := runCLI(t, writeTestConfig(t, closedURL, false, "tok"), t.TempDir(), "", nil, "jira", "issue", "history", "PROJ-123")
	if code != output.ExitNetwork {
		t.Fatalf("closed server: code=%d", code)
	}
}
```

Then the shared seams:
- In `setupStage1TestEnv` (`internal/cli/read_test.go`), case `"/rest/api/2/issue/PROJ-123"`: serve `history_issue.json` when `r.URL.Query().Get("expand") == "changelog"`, else `issue_full.json`.
- In `TestJSONOutputFileUnescapedAndEnvelopeMetadata` add `{"jira_issue_history", jiraURL, []string{"jira", "issue", "history", "PROJ-123", "--json"}, filepath.Join(tmp, "history.json")}`.
- In `TestTokenCanaryStage1` (`internal/cli/canary_test.go`) add `{"jira", "issue", "history", "PROJ-123", "--debug"}` and `{"jira", "issue", "history", "PROJ-123", "--debug", "--json"}` to `readInvocations`, and `{"jira", "issue", "history", "PROJ-1", "--debug"}` to the HTTP-error loop.

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/cli -run 'History|TestJSONOutputFileUnescapedAndEnvelopeMetadata|TestTokenCanaryStage1' -v`
Expected: FAIL (`unknown command "history"` / undefined `formatIssueHistoryText`).

- [ ] **Step 4: Implement `internal/cli/jira_history.go` and the wiring**

Flags: `--field` and `--author` via `StringArrayVar`, `--since`/`--until` via `StringVar`, `--reverse` via `BoolVar`. `RunE` order: (1) `--field` changed and no non-empty comma part in any value → `empty_field_filter`; `--author` changed and every value blank → `empty_author_filter`; (2) parse `--since`/`--until` with `jira.ParseTimeBound` → `invalid_time`; both set and `jira.TimeRangeEmpty` → `invalid_time_range`; (3) `a.resolveJira(ctx, args[0], "")`; (4) `GetIssueHistory` with trimmed non-empty values; (5) `slices.Reverse(h.Histories)` when `--reverse`; (6) print `historyWarnings(h)` lines to `a.rt.Err`; (7) `-o`/`--json`/text exactly like `jira issue get`. Renderer: `output.Table` with `DATE`, `AUTHOR`, `FIELD`, `FROM`, `TO`; author label = username, else display name, else key; `—` when nil; ` (inactive)` appended when `!Active` and the label does not already contain `(inactive)` case-insensitively; value = `ToString`/`FromString` when non-blank, else `To`/`From`, through `output.OneLine(v, 80)`, `—` when empty; a record without items renders one row with `—` in FIELD/FROM/TO. Register `newJiraIssueHistoryCmd(a)` in the `issue` group; add `"atlctl jira issue history": true` to `outputFlagSupportedCommands`; mention change history in the `Long` of the `jira` group (`...transition issues, read issue change history, manage comments...`) and of the `issue` group (`...attachments, comments, and change history.`).

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/cli -race -v`
Expected: PASS (all CLI tests, including canary and the existing goldens).

- [ ] **Step 6: Commit**

```bash
git add internal/cli/jira_history.go internal/cli/jira_history_test.go internal/cli/jira.go internal/cli/root.go internal/cli/read_test.go internal/cli/canary_test.go testdata/golden/jira_issue_history.txt
git commit -m "feat(cli): add jira issue history command"
```

---

### Task 8: Skill, references, README and CHANGELOG

**Files:**
- Modify: `skills/cli/SKILL.md`, `skills/cli/references/jira.md`, `skills/cli/references/safety.md`, `skills/cli/references/output.md`, `README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: the command, flags and messages from Task 7; JSON keys from Tasks 2 and 6.

Do not change version numbers (minimum version in skills, plugin manifests, `package.json`): a separate release commit does that.

- [ ] **Step 1: `skills/cli/SKILL.md`**

- Frontmatter `description`: after `Jira or Confluence Data Center issues,` insert `issue change history (who changed which field and when),`.
- Section 4 › Read, after the Jira line, add:
  - `- Jira change history: \`atlctl jira issue history PROJ-123\` (\`--field F\`, \`--since DATE\`, \`--until DATE\`, \`--author USER\`, \`--reverse\`, \`--json\`)`
  - `- Change history and the History tab → \`jira issue history\`, never a browser.`

- [ ] **Step 2: `skills/cli/references/jira.md`** — new section after "Reading Issues & Metadata":

```markdown
## Change History (`jira issue history`)

Use `jira issue history` for the History tab: who changed which field, when, and from what to what. Never open a browser for it.

```bash
atlctl jira issue history PROJ-123
atlctl jira issue history PROJ-123 --field Status --field customfield_10500
atlctl jira issue history PROJ-123 --field "Fix Version/s" --since 2026-12-01 --until "2026-12-15 18:00"
atlctl jira issue history PROJ-123 --author ipetrov --author asmirnova --reverse
atlctl jira issue history PROJ-123 --json
```

- Oldest first; `--reverse` puts the newest first. Text shortens values to one line (80 characters); `--json` returns full values (for example the complete `description` before and after an edit).
- `--field` takes a field name or ID (repeat it or separate with commas). Unknown names are not an error: history keeps deleted fields, old names, and pseudo-fields such as `Link`, `Attachment`, `WorklogId`, `Workflow`.
- `--since`/`--until` accept `YYYY-MM-DD`, `YYYY-MM-DD HH:MM[:SS]` (compared as displayed, in the server's offset) or a timestamp with an offset (`2026-12-01T10:00:00+03:00`, or the `2026-11-28 10:05+03:00` form atlctl prints). Both bounds are inclusive at the given precision.
- `--author` matches a username, user key, or exact display name; repeat the flag for several authors.

Limits (read the warnings on stderr):
- History records only changes made through Jira events. Computed or scripted fields and values written around events never appear, so the current value may differ from the last entry.
- Values set when the issue was created have no entries. A field with a value but no entries was most likely set at creation (see `created` in `jira issue get`).
- Jira Data Center stores field names, not IDs: older entries of a renamed custom field use its old name. When `--field` targets a custom field, atlctl prints a `hint:` with custom field names from the history that are not current fields; add the old name to `--field`.
- When several fields share a name, history cannot tell them apart: atlctl warns and keeps all such entries. `field_id` in `--json` is resolved by atlctl and is empty when it cannot be determined.
```

- [ ] **Step 3: `skills/cli/references/safety.md`**

- Claude Code `allow`: `"Bash(atlctl jira issue history *)",` after `jira issue transitions`.
- Antigravity `allow`: `"command(atlctl jira issue history)",` after `jira issue transitions`.
- Codex: `prefix_rule(pattern=["atlctl", "jira", "issue", "history"], decision="allow")` after the `transitions` rule.
- OpenCode v2: `{ "action": "shell", "resource": "atlctl jira issue history *", "effect": "allow" },` after `jira issue transitions`.
- In both "Prefix rules cannot exclude flags" notes, add `jira issue history` to the list of commands that also allow `-o FILE`.

- [ ] **Step 4: `skills/cli/references/output.md`**

- `-o FILE` bullet: add `jira issue history` to the list of read commands writing the entire output.
- `--json` section, new bullets:
  - `` - Requested fields (`--fields`) are under `custom_fields` in both `jira issue get --json` and `jira search --json` (`jira search` also keeps `extra_fields` for compatibility). ``
  - `` - `jira issue history --json`: `{"key", "summary", "total", "shown", "truncated"?, "histories": [{"id", "created", "author": {...} | null, "items": [{"field", "field_id", "field_type", "from", "from_string", "to", "to_string"}]}]}`; `total` counts the issue's history records, `shown` those after filters, and `truncated: true` appears only when Jira returned fewer records than it reported. ``

- [ ] **Step 5: `README.md` and `CHANGELOG.md`**

- README, "Read & metadata" list, after `jira issue get`: `` - `atlctl jira issue history TARGET [--field F]... [--since DATE] [--until DATE] [--author USER]... [--reverse] [-o FILE]` ``.
- CHANGELOG `## [Unreleased]`:

```markdown
### Added
- **Jira issue history:** `jira issue history TARGET` reads the change history (the History tab) via `expand=changelog`: who changed which field and when, with old and new values. Filters `--field` (name or ID, category-aware, with a hint for renamed custom fields and warnings for typos, ambiguous and shared names), `--since`/`--until`, `--author`, `--reverse`; `--json` (`schema_version: 1`) and `-o FILE`.
- `jira search --json` also returns requested fields under `custom_fields`, like `jira issue get --json`; `extra_fields` stays for compatibility.

### Changed
- `jira issue get --all-fields` text output shortens each custom field value to one line of at most 120 characters, with a hint to use `--fields NAME|ID` or `--json` for full values; JSON output is unchanged.
```

- [ ] **Step 6: Verify**

Run: `node --test tests/opencode/plugin.test.mjs`
Expected: all tests pass (the OpenCode recipe in `safety.md` is still valid JSON).
Run: `agy plugin validate .`
Expected: validation succeeds (skip with a note if `agy` is not installed).
Run: `grep -c "jira issue history" skills/cli/references/safety.md`
Expected: `6`.

- [ ] **Step 7: Commit**

```bash
git add skills/cli/SKILL.md skills/cli/references/jira.md skills/cli/references/safety.md skills/cli/references/output.md README.md CHANGELOG.md
git commit -m "docs: document jira issue history and requested-field JSON keys"
```

---

### Task 9: Final checks, live verification and cleanup

**Files:**
- Remove (untracked): `.local/probe/`, `/tmp/claude-1000/s/949723901277/scratchpad/probe`

**Interfaces:**
- Consumes: the built `./atlctl` binary.

- [ ] **Step 1: Run the full check suite**

Run, in order: `gofmt -l .` (expected: no output), `go vet ./...` (no output), `golangci-lint run` (`0 issues.`), `go test -race ./...` (all `ok`), `CGO_ENABLED=0 go build ./cmd/atlctl` (exit 0), `node --test tests/opencode/plugin.test.mjs` (pass), `agy plugin validate .` (valid).

- [ ] **Step 2: Live GET-only verification with `./atlctl`** (read commands only; never `--yes`; keys and hosts stay in chat)

For each profile from `atlctl profile list` (Jira 9.12, 10.3, 11.3):
- `./atlctl --profile P jira issue history KEY --json` on a long-history issue found with `./atlctl --profile P jira search 'ORDER BY updated DESC' --limit 20`: `total` equals the number of `histories`, no `truncated`, run time reasonable (the 6733-record case took ≈5 s in research).
- `--field fixVersions` (or `Status`) returns only that field; a custom field by name and by `customfield_…` ID returns the same entries.
- On an instance with a renamed custom field, `--field <current name>` prints the `hint:` with the old name.
- `--since`/`--until` with a date copied from the text output narrows the result; `--author` with an inactive user's username works and shows `(inactive)`.

Expected: every check behaves as in §6; report results in chat without hosts or keys.

- [ ] **Step 3: Remove the research probe**

Run: `rm -rf .local/probe /tmp/claude-1000/s/949723901277/scratchpad/probe && git status --short`
Expected: no tracked changes; the probe is gone.

- [ ] **Step 4: PR reminder (no commit here)**

Before opening the PR (per the user's workflow): `git rm -r docs/superpowers` and commit `chore: remove superpowers design and plan docs before PR`; never commit `docs/prompt-*.md` or `docs/session-transfer-*.md`.
