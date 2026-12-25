# Jira Data Center Worklogs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add native `atlctl jira worklog list|add|edit|delete` commands for Jira Data Center REST API v2 with full `atlctl` write safety, accurate remaining-estimate previews, duplicate warnings, leak canaries, and updated documentation/skills.

**Architecture:** Extend `internal/safety` with a verb-aware `CheckOwnerAction`, implement pure Jira worklog domain types, duration/timestamp/estimate/duplicate logic, and REST v2 client methods in `internal/jira`, and wire thin Cobra commands in `internal/cli` with a testable `Runtime.Now` clock seam. Always send validated integer `timeSpent` strings and strict `2006-01-02T15:04:05.000-0700` `started` timestamps to Jira while calibrating preview math and duplicate matching via `GET /rest/api/2/configuration`.

**Tech Stack:** Go (`net/http`, `encoding/json`, `testing`), Cobra (`github.com/spf13/cobra`), `internal/httpx`, `internal/safety`, `internal/output`, Node test runner (`node --test`) for OpenCode plugin manifest checks.

**Spec:** `docs/superpowers/specs/2026-12-25-jira-worklog-design.md`

## Global Constraints

- Layer boundaries (`AGENTS.md`): `internal/jira` must never print to stdout/stderr, read CLI flags, or include CLI flag names (`--time`, `--started`, etc.) in error messages; `internal/cli` is the only layer that knows about CLI flags or printing; `internal/output` must not import other `internal/*` packages; `internal/httpx` retries GET/HEAD only.
- Data Center REST API v2 only (`/rest/api/2/issue/{key}/worklog[/{id}]`, `/rest/api/2/issue/{key}?fields=summary,timetracking`, `/rest/api/2/configuration`); `adjustEstimate`, `newEstimate`, `reduceBy`, `increaseBy` are URL query parameters only.
- Security & privacy: zero real URLs, issue keys, user names, or tokens anywhere in code, fixtures, docs, or commits (use synthetic `PROJ-123`, `jira.example.com`, `ipetrov`, etc.); worklog comment text and PATs must never appear in `journal.jsonl`, `--debug`, stdout on error, or error messages.
- Strict input safety: reject unitless durations (`30`, `0`), decimal durations (`1.5h`), duplicate units (`1h 2h`), date-only `--started YYYY-MM-DD`, wall-clock fractional seconds without offset, non-numeric `worklogID`, and blank `--visibility ""` with exit code `2` and 0 HTTP requests.
- `read_only` instances must reject `add|edit|delete` with exit code `5` and 0 HTTP requests; without `--yes`, write commands must exit `10` with 0 mutating requests.
- Never bump `0.3.0` minimum/plugin versions (deferred to release prep); do not commit `docs/session-transfer-*.md` or `.local/`.

## Review Focus

1. **Fractional `workingHoursPerDay` (e.g., `7.5`) from `/rest/api/2/configuration`:** `1d` must compute `27000s` (not truncate to `7h`), `FormatDurationWithConfig(27000, cfg)` must return `"1d"`, and `FormatDurationWithConfig(36000, cfg)` must return `"1d 2h 30m"` (pinned in Task 2).
2. **Mixed-case / extra-whitespace duration tokens (`"  1H   30M  "`) and case-folded duplicate units (`"1h 2H"`):** canonicalized to `"1h 30m"` on the wire and in duplicate matching; `"1h 2H"` rejected with exit `2` (pinned in Task 2).
3. **Duplicate detection across timezone boundaries (server UTC `+0000` vs caller `+03:00`):** an entry at `2026-12-24T22:00:00.000+0000` falls on `2026-12-25` in `+03:00` and MUST match a `2026-12-25 10:00+03:00` add, while `2026-12-24T20:00:00.000+0000` MUST NOT (pinned in Task 2).
4. **Clearing comment with `--comment ""` vs omitting `--comment` on `edit`:** `--comment ""` sends `"comment": ""` and shows a diff removing the old comment; omitting `--comment` omits `"comment"` from the `PUT` JSON; matching text ignoring a single trailing `\n` is treated as unchanged (pinned in Tasks 3 and 6).
5. **Untrusted ANSI/control characters and `worklogID` dot-segment traversal (`..`, `.`):** `list` sanitizes `key`, `summary`, `comment`, and `timetracking` strings via `output.OneLine` / `output.Table.Render`; `worklogID` `".."` / `"."` / `"12/34"` fails with exit `2` (`invalid_worklog_id`) and 0 HTTP calls in both `internal/cli` and `internal/jira` (pinned in Tasks 2, 3, 4, and 6).

---

## File Map

- Modify: `internal/safety/gate.go` — add `CheckOwnerAction`, delegate `CheckOwner`.
- Modify: `internal/safety/gate_test.go` — test `CheckOwnerAction("edit"|"delete"|"")`.
- Modify: `internal/jira/types.go` — add `TimeTracking`, `TimeTrackingConfig`, `Worklog` (+ `StartedTime()`), `WorklogsResult`, `WorklogDiagnostics`.
- Create: `internal/jira/worklog_time.go` — `ValidateWorklogID`, `ParsedDuration`, `ParseWorklogDuration`, `FormatDurationHM`, `FormatDurationWithConfig`, `ParseWorklogStarted`, `FormatJiraStarted`, `WorklogOp`, `AdjustEstimate`, `EstimatePreview`, `ComputeRemainingEstimate`, `FindDuplicateWorklogs`.
- Create: `internal/jira/worklog_time_test.go` — unit tests for all pure worklog helpers.
- Create: `internal/jira/worklog.go` — `WorklogListOptions`, `AddWorklogInput`, `EditWorklogInput`, `DeleteWorklogInput`, `GetIssueTimeTracking`, `GetTimeTrackingConfig`, `GetWorklogs`, `GetWorklog`, `AddWorklog`, `EditWorklog`, `DeleteWorklog`.
- Create: `internal/jira/worklog_test.go` — HTTP mock tests for all Jira worklog client methods.
- Modify: `internal/cli/root.go` — add `Runtime.Now`, `app.now()`, `"atlctl jira worklog list": true` in `outputFlagSupportedCommands`.
- Modify: `internal/cli/jira.go` — register `worklog` subcommand group and update `jira` help text.
- Create: `internal/cli/jira_worklog.go` — `newJiraWorklogCmd` (`list`, `add`, `edit`, `delete`) and rendering/validation helpers.
- Create: `internal/cli/jira_worklog_test.go` — end-to-end CLI tests for `list`, `add`, `edit`, `delete`.
- Modify: `internal/cli/read_test.go`, `internal/cli/jira_write_test.go`, `internal/cli/canary_test.go` — Stage 1 mock route, write-gate / `read_only` suites, Stage 1 & Stage 2 token/comment leak canaries.
- Modify: `README.md`, `CHANGELOG.md`, `skills/cli/SKILL.md`, `skills/cli/references/jira.md`, `skills/cli/references/output.md`, `skills/cli/references/safety.md` — user and agent documentation.

---

### Task 1: Verb-aware ownership check (`safety.CheckOwnerAction`)

**Files:**
- Modify: `internal/safety/gate.go:49-80`
- Test: `internal/safety/gate_test.go:335-360`

**Interfaces:**
- Produces: `func CheckOwnerAction(action, kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey string) error` in package `safety`; preserves `func CheckOwner(kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey string) error` delegating to `CheckOwnerAction("delete", ...)`.

- [ ] **Step 1: Write the failing test in `internal/safety/gate_test.go`**

Append `TestCheckOwnerAction` testing:
- `CheckOwnerAction("edit", "worklog", "10421", "IPetrov", "", "ipetrov", "") == nil`
- `CheckOwnerAction("edit", "worklog", "10421", "", "JIRAUSER100", "", "jirauser100") == nil`
- `CheckOwnerAction("edit", "worklog", "10421", "asmirnova", "JIRAUSER2", "ipetrov", "JIRAUSER1")`: `output.ExitCodeOf(err) == output.ExitPermission`, `ce.Code == "not_owner"`, `ce.Message == "cannot edit worklog 10421: owned by asmirnova, current user is ipetrov"`, `ce.Hint == "only your own items can be edited via atlctl; use the web UI for others"`.
- `CheckOwnerAction("delete", "worklog", "10421", "asmirnova", "", "ipetrov", "")`: `ce.Message == "cannot delete worklog 10421: owned by asmirnova, current user is ipetrov"`, `ce.Hint == "only your own items can be deleted via atlctl; use the web UI for others"`.
- `CheckOwnerAction("", "comment", "10", "asmirnova", "", "ipetrov", "")` defaults `action` to `"delete"`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test -v ./internal/safety -run TestCheckOwnerAction`
Expected: FAIL with `undefined: CheckOwnerAction`

- [ ] **Step 3: Implement `CheckOwnerAction` in `internal/safety/gate.go`**

Refactor `CheckOwner` to call `CheckOwnerAction("delete", kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey)`. In `CheckOwnerAction`, default blank `strings.TrimSpace(action)` to `"delete"`, map `"edit"` → past participle `"edited"` (and default `"deleted"`), and preserve exact matching/fallback logic (`unknown`) from existing `CheckOwner`.

- [ ] **Step 4: Run safety package tests**

Run: `go test -race -v ./internal/safety`
Expected: PASS (all existing `TestCheckOwnerAndVersion` and new `TestCheckOwnerAction` pass)

- [ ] **Step 5: Commit**

```bash
git add internal/safety/gate.go internal/safety/gate_test.go
git commit -m "feat(safety): add verb-aware CheckOwnerAction helper"
```

---

### Task 2: Domain worklog types, ID/duration/timestamp parsing, estimate preview math, and duplicate detection

**Files:**
- Modify: `internal/jira/types.go` (append after `SharedName`)
- Create: `internal/jira/worklog_time.go`
- Test: `internal/jira/worklog_time_test.go`

**Interfaces:**
- Consumes: `jira.User`, `jira.Visibility`, `jira.parseJiraTime`, `jira.numOffsetRe`, `jira.fracSecondRe`, `output.NewError`, `output.ExitUsage`.
- Produces:
  - Types in `internal/jira/types.go`: `TimeTracking`, `TimeTrackingConfig`, `Worklog` (with `func (w Worklog) StartedTime() (time.Time, bool)`), `WorklogsResult`, `WorklogDiagnostics`.
  - Functions & types in `internal/jira/worklog_time.go`:
    - `func ValidateWorklogID(raw string) (string, error)`
    - `type ParsedDuration struct { Raw string; Seconds int64; KnownSeconds bool }`
    - `func ParseWorklogDuration(raw string, cfg *TimeTrackingConfig, allowZero bool) (ParsedDuration, error)`
    - `func FormatDurationHM(seconds int64) string`
    - `func FormatDurationWithConfig(seconds int64, cfg *TimeTrackingConfig) string`
    - `func ParseWorklogStarted(raw string, loc *time.Location) (time.Time, error)`
    - `func FormatJiraStarted(t time.Time) string`
    - `type WorklogOp uint8` (`WorklogOpAdd`, `WorklogOpEdit`, `WorklogOpDelete`)
    - `type AdjustEstimate struct { Mode string; NewEstimate string; NewEstimateParsed *ParsedDuration; ReduceBy string; ReduceByParsed *ParsedDuration; IncreaseBy string; IncreaseByParsed *ParsedDuration }`
    - `type EstimatePreview struct { BeforeDisplay string; AfterDisplay string; BeforeSeconds *int64; AfterSeconds *int64; Unchanged bool; ServerCalculated bool }`
    - `func ComputeRemainingEstimate(op WorklogOp, current TimeTracking, adjust AdjustEstimate, oldSpentSec int64, newSpent *ParsedDuration, cfg *TimeTrackingConfig) EstimatePreview`
    - `func FindDuplicateWorklogs(existing []Worklog, me *User, started time.Time, dur ParsedDuration) []Worklog`

- [ ] **Step 1: Write the failing unit tests in `internal/jira/worklog_time_test.go`**

Cover every contract and Review Focus item:
- `TestValidateWorklogID`: accepts `"10001"`, `"  42  "` → `"42"`; rejects `""`, `"   "`, `".."`, `"."`, `"12/34"`, `"10a"`, `"-1"` with `output.ExitUsage` (`invalid_worklog_id`).
- `TestParseWorklogDuration`:
  - Valid with `cfg == nil`: `"30m"` → `Raw:"30m", Seconds:1800, KnownSeconds:true`; `"  1H   30M  "` → `Raw:"1h 30m", Seconds:5400, KnownSeconds:true`; `"1d"` → `Raw:"1d", KnownSeconds:false`; `"0m"` with `allowZero=true` → `Seconds:0, KnownSeconds:true`; `"0d"` with `allowZero=true` and `cfg == nil` → `KnownSeconds:false` (accepted).
  - Valid with `cfg = &TimeTrackingConfig{Enabled:true, WorkingHoursPerDay:7.5, WorkingDaysPerWeek:5}` (Review Focus #1): `"1d"` → `Seconds:27000, KnownSeconds:true`; `"1w"` → `Seconds:135000, KnownSeconds:true`; `"1d 2h 30m"` → `Seconds:36000, KnownSeconds:true`.
  - Invalid (all exit `2`, `invalid_duration`, NO `--time`/`--new-estimate` in error text): `""`, `"30"`, `"0"` (even `allowZero=true`), `"0m"` (`allowZero=false`), `"0d"` (`allowZero=false`, `cfg == nil`), `"1.5h"` / `"1,5h"` (hint contains `1h 30m`), `"1h 2h"`, `"1h 2H"` (Review Focus #2), `"+30m"`, `"-30m"`, `"1_0m"`, `"1e2m"`, `"30s"`, `"1h30m"` (missing space between tokens), `"9999999999999999999w"` (overflow).
- `TestFormatDurations`:
  - `FormatDurationHM`: `0` → `"0m"`, `45` → `"45s"`, `90` → `"1m 30s"`, `1800` → `"30m"`, `3600` → `"1h"`, `5400` → `"1h 30m"`.
  - `FormatDurationWithConfig` with `7.5h/day, 5d/week` (Review Focus #1): `27000` → `"1d"`, `36000` → `"1d 2h 30m"`, `135000` → `"1w"`, `45` → `"45s"`; with `cfg == nil` delegates to `FormatDurationHM`.
- `TestParseAndFormatWorklogStarted`:
  - Wall-clock `"2026-12-24 10:00"`, `"2026-12-24T10:00:30"` in fixed `loc` (`+03:00`).
  - Explicit offsets: `"2026-12-24T10:00:00Z"` → `FormatJiraStarted` == `"2026-12-24T10:00:00.000+0000"` (never `Z`); `"2026-12-24 10:00+03:00"` → `"2026-12-24T10:00:00.000+0300"`; `"2026-12-24T10:00:00.123-0500"` → `"2026-12-24T10:00:00.123-0500"`.
  - Rejected (`invalid_started`, exit `2`, NO `--started` in error text): `""`, `"2026-12-24"` (date-only), `"2026-12-24 10:00:00.123"` (wall-clock fractional seconds), `"2026-12-24T10:00+25:00"` (invalid offset).
- `TestComputeRemainingEstimate`:
  - `add`/`auto`: `rem=14400` (`4h`), `newSpent=30m` → `BeforeDisplay:"4h"`, `AfterDisplay:"3h 30m"`, `AfterSeconds=12600`; `rem=nil` → `BeforeDisplay:"—"`, `AfterDisplay:"0m"`, `AfterSeconds=0`; `rem=900` (`15m`), `newSpent=30m` → clamped `0m`; `newSpent=1d` with `cfg==nil` → `ServerCalculated:true`, `AfterDisplay:"server-calculated"`, `AfterSeconds:nil`.
  - `add`/`leave`: `rem=14400` → `Unchanged:true`; `rem=nil` → `BeforeDisplay:"—"`, `AfterDisplay:"—"`, `Unchanged:true`.
  - `add`/`new`: `newEstimate=2h` → `AfterDisplay:"2h"`, `AfterSeconds=7200`; `newEstimate=0m` → `AfterDisplay:"0m"`, `AfterSeconds=0`.
  - `add`/`manual`: `reduceBy=1h`, `rem=14400` → `3h`; `rem=nil` → `0m`.
  - `edit`/`auto`: `rem=14400`, `old=1800`, `new=3600` → `3h 30m`; `old=3600`, `new=1800` → `4h 30m`; `rem=nil`, `old=3600`, `new=1800` → `30m`; `newSpent == nil` (unchanged time) → `Unchanged: true` when `rem != nil`.
  - `delete`/`auto`: `rem=12600`, `old=1800` → `4h`; `rem=nil`, `old=1800` → `BeforeDisplay:"—"`, `AfterDisplay:"30m"`, `AfterSeconds=1800`.
  - `delete`/`manual`: `increaseBy=1h`, `rem=nil` → `1h`.
  - Consistent formatting: when Jira returns `RemainingEstimate: "13.5h"` and `RemainingEstimateSeconds: 48600` with `8h/day` config, BOTH `BeforeDisplay` and `AfterDisplay` use `FormatDurationWithConfig` (`"1d 5h 30m"` -> `"1d 5h"`).
- `TestFindDuplicateWorklogs`:
  - Same user (case-insensitive username OR user key), same day, equivalent duration (`60m` matches `TimeSpentSeconds: 3600`).
  - Timezone boundary (Review Focus #3): existing UTC `"2026-12-24T22:00:00.000+0000"` matches target `2026-12-25 10:00+03:00`; existing UTC `"2026-12-24T20:00:00.000+0000"` does NOT match.
  - Ignores other authors, different days, and different durations; fallback raw string match when `!dur.KnownSeconds`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/jira -run 'TestValidateWorklogID|TestParseWorklogDuration|TestFormatDurations|TestParseAndFormatWorklogStarted|TestComputeRemainingEstimate|TestFindDuplicateWorklogs'`
Expected: FAIL (undefined symbols)

- [ ] **Step 3: Implement types in `internal/jira/types.go` and helpers in `internal/jira/worklog_time.go`**

Add the JSON-tagged domain structs to `internal/jira/types.go` (matching §6.1 of the spec exactly, with `*int64` on `TimeTracking` seconds and `StartedTime()` on `Worklog`). Implement all functions in `internal/jira/worklog_time.go`:
- Use checked `int64` arithmetic (`math.MaxInt64` overflow checks) in `ParseWorklogDuration`; convert `cfg.WorkingHoursPerDay * 3600` safely via `math.Round` (verifying `math.IsNaN`/`math.IsInf`/range before casting to `int64`).
- In `FormatDurationWithConfig`, compute whole-second day/week units (`daySec = int64(math.Round(cfg.WorkingHoursPerDay * 3600))`, `weekSec = int64(math.Round(cfg.WorkingDaysPerWeek * float64(daySec)))`) when both `> 0`; render `w`, `d`, `h`, `m`, and leftover `s` (if `seconds % 60 != 0`).
- In `ParseWorklogStarted`, check `fracSecondRe` on wall-clock inputs before parsing (matching `ParseTimeBound`), and validate numeric offset `hh <= 23 && mm <= 59` via `numOffsetRe`.

- [ ] **Step 4: Run tests**

Run: `go test -race -v ./internal/jira -run 'TestValidateWorklogID|TestParseWorklogDuration|TestFormatDurations|TestParseAndFormatWorklogStarted|TestComputeRemainingEstimate|TestFindDuplicateWorklogs'`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/jira/types.go internal/jira/worklog_time.go internal/jira/worklog_time_test.go
git commit -m "feat(jira): add worklog types, duration/time parsers, estimate math, and duplicate check"
```

---

### Task 3: Jira DC worklog REST v2 client (`internal/jira/worklog.go`)

**Files:**
- Create: `internal/jira/worklog.go`
- Test: `internal/jira/worklog_test.go`

**Interfaces:**
- Consumes: Task 2 types/helpers (`ValidateWorklogID`, `FormatJiraStarted`, `TimeTracking`, `TimeTrackingConfig`, `Worklog`, `WorklogsResult`, `WorklogDiagnostics`, `AdjustEstimate`), plus `internal/jira` package helpers (`rawUser`, `normalizeRFC3339`, `parseJiraTime`, `stringifyAny`, `normalizeAuthors`, `authorMatchesAny`, `TimeBound`).
- Produces:
  - `type WorklogListOptions struct { Authors []string; Since *TimeBound; Until *TimeBound }`
  - `type AddWorklogInput struct { TimeSpent string; Started time.Time; Comment *string; Visibility *Visibility; Adjust AdjustEstimate }`
  - `type EditWorklogInput struct { TimeSpent *string; Started *time.Time; Comment *string; Visibility *Visibility; Adjust AdjustEstimate }`
  - `type DeleteWorklogInput struct { Adjust AdjustEstimate }`
  - `func (c *Client) GetIssueTimeTracking(ctx context.Context, key string) (string, TimeTracking, error)`
  - `func (c *Client) GetTimeTrackingConfig(ctx context.Context) (*TimeTrackingConfig, error)`
  - `func (c *Client) GetWorklogs(ctx context.Context, key string, opts WorklogListOptions) (*WorklogsResult, error)`
  - `func (c *Client) GetWorklog(ctx context.Context, key, worklogID string) (*Worklog, error)`
  - `func (c *Client) AddWorklog(ctx context.Context, key string, in AddWorklogInput) (*Worklog, error)`
  - `func (c *Client) EditWorklog(ctx context.Context, key, worklogID string, in EditWorklogInput) (*Worklog, error)`
  - `func (c *Client) DeleteWorklog(ctx context.Context, key, worklogID string, in DeleteWorklogInput) error`

- [ ] **Step 1: Write the failing HTTP mock tests in `internal/jira/worklog_test.go`**

Test with `httptest.NewServer` + `httpx.New`:
- `TestGetIssueTimeTracking`: parses summary + populated `timetracking` (`*int64` pointers) and unset `timetracking: {}` (`nil` pointers) vs explicit `0` (`*int64 == 0`).
- `TestGetTimeTrackingConfig`: parses `timeTrackingEnabled` (`true`/`false`), float `workingHoursPerDay: 7.5`, `workingDaysPerWeek: 5`.
- `TestGetWorklogs`:
  - Sends single `GET /rest/api/2/issue/PROJ-123?fields=summary,timetracking` and single `GET /rest/api/2/issue/PROJ-123/worklog` (no `startAt`/`maxResults` params).
  - Stable-sorts oldest-first by `started`; normalizes `started`/`created`/`updated` to RFC 3339 while `StartedTime()` preserves parsed `time.Time`.
  - Filters by `Authors` (username, key, display name) + records `UnmatchedAuthors` only when `Fetched > 0`; filters by `Since`/`Until` + increments `UnparsedDates` on garbage `started`.
  - Detects `Truncated: true` when `total > len(worklogs)`.
  - Empty response yields non-nil `Worklogs: []Worklog{}`, `ShownSeconds: 0`, `ShownFormatted: "0m"`.
- `TestGetWorklog`: fetches `GET /rest/api/2/issue/PROJ-123/worklog/10421`; rejects `".."` and `"."` with exit `2` (`invalid_worklog_id`) and **0 HTTP requests** (Review Focus #5).
- `TestAddWorklog`:
  - Sends `POST /rest/api/2/issue/PROJ-123/worklog` with query params (`adjustEstimate=auto`, `adjustEstimate=new&newEstimate=2h`, `adjustEstimate=manual&reduceBy=30m`, `adjustEstimate=leave`) — NEVER in JSON body.
  - Sends `timeSpent` string, `started` in `2006-01-02T15:04:05.000-0700` (`+0000` for UTC), optional `comment` (omitted when `nil`), optional `visibility`.
  - Returns `invalid_response` (exit `1`) when server `201` omits `id`.
- `TestEditWorklog`:
  - Rejects `Adjust.Mode == "manual"` (exit `2`, 0 HTTP requests) and invalid `worklogID` `".."` (exit `2`, 0 HTTP requests).
  - Sends `PUT /rest/api/2/issue/PROJ-123/worklog/10421?adjustEstimate=...` with ONLY non-nil fields: omitting `Comment` omits `"comment"` key, `Comment: ptr("")` sends `"comment": ""` (Review Focus #4), non-nil `Visibility` is always included.
  - Returns `invalid_response` when server `200` omits `id`.
- `TestDeleteWorklog`:
  - Rejects invalid `worklogID` `".."` with exit `2` and **0 HTTP requests** (Review Focus #5).
  - Sends `DELETE /rest/api/2/issue/PROJ-123/worklog/10421` with query params (`auto`, `leave`, `new`+`newEstimate`, `manual`+`increaseBy`); succeeds on HTTP `204`, errors on unexpected `200`.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/jira -run 'TestGetIssueTimeTracking|TestGetTimeTrackingConfig|TestGetWorklogs|TestGetWorklog|TestAddWorklog|TestEditWorklog|TestDeleteWorklog'`
Expected: FAIL (undefined methods)

- [ ] **Step 3: Implement `internal/jira/worklog.go`**

Implement raw JSON unmarshal structs (`rawTimeTracking`, `rawWorklog`), `buildAdjustQuery(op WorklogOp, adjust AdjustEstimate) (url.Values, error)`, and all 7 `Client` methods matching the spec (§3 and §6.1). Ensure `Worklogs` is always non-nil (`[]Worklog{}`), `ValidateWorklogID` runs before building any `/worklog/{id}` URL, and `EditWorklog` rejects `manual` before sending HTTP.

- [ ] **Step 4: Run `internal/jira` tests**

Run: `go test -race -v ./internal/jira`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/jira/worklog.go internal/jira/worklog_test.go
git commit -m "feat(jira): implement Jira DC worklog REST v2 client"
```

---

### Task 4: CLI `Runtime.Now` seam, `jira worklog` group wiring, and `jira worklog list`

**Files:**
- Modify: `internal/cli/root.go:24-44,70-80,180-196`
- Modify: `internal/cli/jira.go:20-108`
- Create: `internal/cli/jira_worklog.go`
- Test: `internal/cli/jira_worklog_test.go`

**Interfaces:**
- Consumes: Task 2 (`WorklogsResult`, `FormatDurationHM`, `ParseTimeBound`, `TimeRangeEmpty`) and Task 3 (`Client.GetWorklogs`, `WorklogListOptions`).
- Produces:
  - `Runtime.Now func() time.Time` (`nil` → `time.Now`) and `func (a *app) now() time.Time` in `internal/cli/root.go`.
  - `"atlctl jira worklog list": true` in `outputFlagSupportedCommands`.
  - `func newJiraWorklogCmd(a *app) *cobra.Command` registered in `newJiraCmd` (`internal/cli/jira.go`).
  - `atlctl jira worklog list TARGET [--author USER]... [--since DATE] [--until DATE] [--reverse] [-o FILE] [--json]`.

- [ ] **Step 1: Write failing CLI tests for `jira worklog list` in `internal/cli/jira_worklog_test.go`**

Include a `runCLIWithNow` helper injecting `Runtime.Now` and a `worklogTestServer` mock. Test:
- `TestJiraWorklogListTextJSONAndOutputFile`:
  - Text output: `[personal · <host>]`, `PROJ-123: Upload fails`, table `ID | STARTED | AUTHOR | SPENT | COMMENT`, single-line comment truncation, inactive author suffix `(inactive)`, `shown 2 of 2 worklogs (total shown: 1h 30m)`, `Time tracking: Original: 4h | Logged: 1h 30m | Remaining: 2h 30m`.
  - `--reverse` reverses row order.
  - `--json`: `schema_version: 1`, `worklogs` array with RFC 3339 timestamps, `shown_seconds`, `shown_formatted`, `time_tracking` object with `*_seconds` pointers (`null` when unset).
  - `-o FILE` (both text and `--json`) writes file and prints `written: ...`.
- `TestJiraWorklogListFiltersWarningsEmptyAndSanitization`:
  - `--author`, `--since`, `--until` filter correctly; stderr warnings emitted for `Truncated`, `UnparsedDates`, and `UnmatchedAuthors` (skipped when `total == 0`).
  - Empty issue (`PROJ-123: no worklogs`, `shown 0 of 0 worklogs (total shown: 0m)`, AND `Time tracking:` line still printed) and empty filter match (`no worklogs match the filters` + `Time tracking:` line).
  - Pre-HTTP filter errors (`--author ""`, invalid `--since`, `--since` > `--until`, invalid target) return exit `2` with **0 HTTP requests**.
  - Hostile ANSI/control chars in `summary`, `comment`, and `timetracking` strings are replaced/collapsed (no `\x1b` in stdout — Review Focus #5).

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/cli -run TestJiraWorklogList`
Expected: FAIL (`unknown command "worklog"` / `Runtime.Now` undefined)

- [ ] **Step 3: Implement `Runtime.Now`, wire `worklogCmd`, and implement `jira worklog list`**

- In `internal/cli/root.go`: add `Now func() time.Time` to `Runtime`, add `(a *app) now() time.Time` returning `time.Now()` when nil, and add `"atlctl jira worklog list": true` to `outputFlagSupportedCommands`.
- In `internal/cli/jira.go`: update `newJiraCmd` `Short`/`Long` descriptions to mention worklogs and register `newJiraWorklogCmd(a)`.
- In `internal/cli/jira_worklog.go`: implement `newJiraWorklogCmd(a)` (with `newJiraWorklogListCmd(a)`), pre-HTTP filter validation mirroring `internal/cli/jira_history.go:46-81`, `worklogWarnings(w)` stderr warnings, and `formatWorklogsText(res, w)` using `output.OneLine(..., 0)` on untrusted header/summary/timetracking strings and `output.OneLine(comment, 80)` inside the table.

- [ ] **Step 4: Run tests**

Run: `go test -race -v ./internal/cli -run TestJiraWorklogList`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli/root.go internal/cli/jira.go internal/cli/jira_worklog.go internal/cli/jira_worklog_test.go
git commit -m "feat(cli): add jira worklog list command and Runtime.Now seam"
```

---

### Task 5: CLI `jira worklog add` command

**Files:**
- Modify: `internal/cli/jira_worklog.go`
- Test: `internal/cli/jira_worklog_test.go`

**Interfaces:**
- Consumes: Task 2 (`ParseWorklogDuration`, `ParseWorklogStarted`, `ComputeRemainingEstimate`, `FindDuplicateWorklogs`, `AdjustEstimate`, `EstimatePreview`), Task 3 (`GetTimeTrackingConfig`, `GetWorklogs`, `GetIssueTimeTracking`, `AddWorklog`, `AddWorklogInput`), Task 4 (`a.now()`, `newJiraWorklogCmd`), `safety.CheckReadOnly`, `safety.ExecuteWrite`, `safety.CheckJiraWikiWarnings`, `jira.ParseVisibility`, `readTextInput`, `formatQuotedBody`.
- Produces:
  - `atlctl jira worklog add TARGET --time DURATION [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--reduce-by DURATION]`.
  - Shared worklog write helpers in `internal/cli/jira_worklog.go` (`loadWorklogConfig`, `validateAdjustFlags`, `formatRemainingLine`, `appendErrorHint`, `normalizeWorklogNotFound`) reused by Task 6.

- [ ] **Step 1: Write failing CLI tests for `jira worklog add` in `internal/cli/jira_worklog_test.go`**

Test with deterministic `Runtime.Now` (`2026-12-25 11:45:37.456+03:00`):
- `TestJiraWorklogAddValidationZeroHTTP`: missing `--time`, unitless `--time 30`, decimal `--time 1.5h`, duplicate unit `--time "1h 2h"`, date-only `--started 2026-12-24`, wall-clock fractional `--started "2026-12-24 10:00:00.123"`, blank `--visibility ""`, `--comment` + `--comment-file` together, unpaired `--new-estimate 2h` without `--adjust-estimate new`, `--adjust-estimate new` without `--new-estimate`, unpaired `--reduce-by 30m` without `--adjust-estimate manual`, `--adjust-estimate manual` without `--reduce-by`, `--new-estimate 0` (unitless) — ALL exit `2` with **0 HTTP requests**.
- `TestJiraWorklogAddReadOnlyZeroHTTP`: `read_only: true` returns exit `5` with empty stdout and **0 HTTP requests**.
- `TestJiraWorklogAddPreviewAndYes`:
  - Preview without `--yes`: exit `10`, 0 mutating requests, only 1 issue GET (`GetWorklogs` reuses `Summary` and `TimeTracking`, never calls `GetIssueTimeTracking` separately). Text shows `Remaining estimate: 4h -> 3h 30m (adjust: auto)`, `(now; re-evaluated on --yes — pin with --started "2026-12-25 11:45+03:00")`, quoted comment, wiki warnings for `**bold**`, and duplicate warning when current user already logged `30m` on `2026-12-25`.
  - Preview `--json`: verifies `preview: true`, `target`, `changes` (`time_spent`, `time_spent_seconds`, `started`, `started_defaulted: true`, `adjust_estimate`, `remaining_before`, `remaining_before_seconds`, `remaining_after`, `remaining_after_seconds`, `comment`, `comment_lines`, `visibility`), `warnings` array.
  - `--yes` execution: exit `0`; `POST /rest/api/2/issue/PROJ-123/worklog?adjustEstimate=auto` sends `timeSpent: "30m"`, `started: "2026-12-25T11:45:37.000+0300"` (truncated to second), `comment`, `visibility`; prints duplicate `warning:` to `stderr` before `POST` (non-blocking); JSON `data.result` has `{id, issue, url, started, time_spent, time_spent_seconds, adjust_estimate}` (NO `comment`); `journal.jsonl` records `command: "jira worklog add"`, `target: "PROJ-123"`, `details` with `worklog_id`, `time_spent`, `time_spent_seconds`, `started`, `adjust_estimate`, `visibility` (and `new_estimate`/`reduce_by` when used), NO comment text.
  - `--yes` with `--comment-file -` (stdin CRLF→LF normalization), `--adjust-estimate new --new-estimate 0m`, `--adjust-estimate manual --reduce-by 1h`, and `--adjust-estimate leave`: verifies query params, normalized comment body, and journal details.
- `TestJiraWorklogAddConfigAndDuplicateDegradation`:
  - `timeTrackingEnabled: false` → exit `1` (`time_tracking_disabled`) before preview.
  - `/configuration` HTTP `403` / `500` / malformed JSON → degrades gracefully (`cfg = nil`; `30m` still calculates `Remaining`, `1d` shows `server-calculated`), while `/configuration` HTTP `401` / login redirect / network error propagates immediately (does NOT degrade or make extra calls).
  - Duplicate check degradation: `GetWorklogs` returning `Truncated: true` emits `duplicate check incomplete: ...` warning; non-auth HTTP `500` on `GET .../worklog` falls back to `GetIssueTimeTracking` and emits `duplicate check skipped: ...` without blocking `add`; `401` on `Myself` propagates exit `5` with auth hint.
- `TestJiraWorklogAddPostAmbiguousFailureHint`:
  - On `--yes`, HTTP `500` (`ExitNetwork`, code `7`), truncated JSON on `201` (`invalid_json`, code `1`), and `201` without `id` (`invalid_response`, code `1`) ALL include `atlctl jira worklog list PROJ-123` in the error hint (preserving any existing `httpx` hint on code `7`).

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/cli -run TestJiraWorklogAdd`
Expected: FAIL (unknown command `add`)

- [ ] **Step 3: Implement `newJiraWorklogAddCmd` and shared helpers in `internal/cli/jira_worklog.go`**

Follow the exact pre-flight sequence in spec §6.3:
1. Local flag/duration(`cfg=nil`)/started/visibility/target checks (0 HTTP).
2. `resolveJira` + `safety.CheckReadOnly` (0 HTTP on `read_only`).
3. `loadWorklogConfig(ctx, jc)` with selective degradation (only degrade on non-auth HTTP `403`/`404`/`5xx` or `invalid_json`; propagate `ctx.Err()`, `timeout`, `network_error`, `unauthorized`, `auth_login_redirect`; exit `1` `time_tracking_disabled` if `!cfg.Enabled`), then re-parse durations with `cfg`.
4. Fetch worklogs + `Myself` for summary/timetracking + duplicate warnings (with selective degradation and fallback to `GetIssueTimeTracking` if `GET .../worklog` fails with non-auth/non-network HTTP error).
5. `safety.ExecuteWrite`: emit duplicate/degradation warnings in `Preview.Warnings` (`!Yes`) and to `a.rt.Err` (`Yes`, before `POST`); append `worklog list` retry hint on `AddWorklog` errors with `ExitNetwork`, `invalid_json`, or `invalid_response`.

Register `newJiraWorklogAddCmd(a)` in `newJiraWorklogCmd(a)`.

- [ ] **Step 4: Run tests**

Run: `go test -race -v ./internal/cli -run 'TestJiraWorklog(List|Add)'`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli/jira_worklog.go internal/cli/jira_worklog_test.go
git commit -m "feat(cli): add jira worklog add command with estimate preview and duplicate warnings"
```

---

### Task 6: CLI `jira worklog edit` & `delete` commands + write-gate & leak canary tests

**Files:**
- Modify: `internal/cli/jira_worklog.go`
- Modify: `internal/cli/jira_worklog_test.go`
- Modify: `internal/cli/read_test.go:30-75`
- Modify: `internal/cli/jira_write_test.go` (extend `writeTestServer`, `TestNoMutationSentWithoutYesAcrossAllJiraWrites`, `TestJiraAllTenWriteCommandsReadOnlyNoRequests`)
- Modify: `internal/cli/canary_test.go` (Stage 1 read + error-status loop; Stage 2 write + failed writes + journal)

**Interfaces:**
- Consumes: Task 1 (`safety.CheckOwnerAction`), Task 2 (`ValidateWorklogID`, `ParseWorklogDuration`, `ParseWorklogStarted`, `ComputeRemainingEstimate`), Task 3 (`GetWorklog`, `EditWorklog`, `EditWorklogInput`, `DeleteWorklog`, `DeleteWorklogInput`), Task 5 shared helpers in `internal/cli/jira_worklog.go`.
- Produces:
  - `atlctl jira worklog edit TARGET WORKLOG_ID [--time DURATION] [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new] [--new-estimate DURATION]`.
  - `atlctl jira worklog delete TARGET WORKLOG_ID [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--increase-by DURATION]`.

- [ ] **Step 1: Write failing tests for `edit`, `delete`, write gates, and leak canaries**

In `internal/cli/jira_worklog_test.go`:
- `TestJiraWorklogEditValidationOwnershipNoOpAndApply`:
  - 0-HTTP exit `2` errors: bare `edit PROJ-123 10421` (`no_changes`), invalid ID `".."` / `"abc"` (`invalid_worklog_id`), `--adjust-estimate manual` (`invalid_adjust_estimate`), unpaired `--new-estimate`, `--visibility ""`, decimal `--time 1.5h`, date-only `--started 2026-12-24`.
  - `read_only`: exit `5`, 0 HTTP requests.
  - Non-owner: exit `5` (`not_owner`, message contains `"cannot edit worklog 10421"`), even when passed identical values (verifying `CheckOwnerAction` runs BEFORE no-op check!).
  - Wrong-issue empty-JSON 404 from Jira 10.3: exit `4`, message `"worklog 99999 not found on PROJ-123"`, hint `"list worklogs with 'atlctl jira worklog list PROJ-123'"`.
  - No-op with matching fields (including `--started` in different offset representing same second, `--comment` differing only by trailing `\n`): exit `0`, `"No changes:"`, JSON `{"changed": false, "id": "10421", "issue": "PROJ-123"}`, `journal: false`, 0 mutations.
  - No-op fields + explicit `--adjust-estimate new --new-estimate 2h`: exit `2` (`no_changes`) with hint, 0 mutations.
  - Non-time edit (`--comment "Updated"` without `--adjust-estimate`): sends `PUT ...?adjustEstimate=leave` and preserves `existing.Visibility` in PUT body; preview shows unified diff, `Visibility: role:Developers (kept)`, wiki warnings.
  - Passing unchanged `--visibility role:Developers` + `--time 1h`: STILL includes `"visibility": {"type":"role","value":"Developers"}` in `PUT` body!
  - Clearing comment with `--comment ""` sends `"comment": ""` in `PUT`; omitting `--comment` omits `"comment"` from `PUT` (Review Focus #4).
  - `--yes` text & JSON `data.result` (`{id, issue, url, started, time_spent, time_spent_seconds, updated_fields, adjust_estimate}`, no comment text) and `journal.jsonl` (`target: "PROJ-123/10421"`, `updated_fields`, `adjust_estimate`, `new_estimate`).
- `TestJiraWorklogDeleteValidationOwnershipPreviewAndApply`:
  - 0-HTTP exit `2` errors: invalid ID `".."` / `""`, unpaired `--new-estimate` / `--increase-by`, `--increase-by 0m`.
  - `read_only`: exit `5`, 0 HTTP requests.
  - Non-owner: exit `5` (`not_owner`, message contains `"cannot delete worklog 10421"`).
  - Wrong-issue empty-JSON 404: exit `4`, `"worklog 99999 not found on PROJ-123"` + hint.
  - Preview (exit `10`, 0 mutations): shows ID, author, started, time spent, `Remaining estimate: before -> after`, visibility, quoted comment.
  - `--yes` (exit `0`): `DELETE` with `auto`, `leave`, `new`+`newEstimate`, `manual`+`increaseBy`; JSON `data.result` `{deleted: true, issue, worklog_id, adjust_estimate}`; `journal.jsonl` (`target: "PROJ-123/10421"`, `worklog_id`, `time_spent`, `time_spent_seconds`, `adjust_estimate`, `increase_by`, no comment text).

In `internal/cli/read_test.go`, `internal/cli/jira_write_test.go`, `internal/cli/canary_test.go`:
- `setupStage1TestEnv`: add `/rest/api/2/issue/PROJ-123/worklog` synthetic JSON route (and handle `?fields=summary,timetracking` on `/rest/api/2/issue/PROJ-123` without altering `issue_full.json` golden output).
- `writeTestServer`: add `/rest/api/2/configuration`, `/rest/api/2/issue/PROJ-123/worklog`, `/rest/api/2/issue/PROJ-123/worklog/10421` (GET/PUT/DELETE), and `timetracking` in `/rest/api/2/issue/PROJ-123`.
- Add `jira worklog add|edit|delete` to `TestNoMutationSentWithoutYesAcrossAllJiraWrites` and `TestJiraAllTenWriteCommandsReadOnlyNoRequests` (and non-owner checks in `TestJiraWriteReadOnlyAndOwnershipEnforcement`).
- `TestTokenCanaryStage1`: add `jira worklog list PROJ-123 --debug` & `--debug --json` asserting `code == 0`, table/JSON content, and zero token leak; add `jira worklog list PROJ-1` to the HTTP 400–500 error-status loop.
- `TestTokenCanaryStage2WritesAndJournal`: add `jira worklog add`, `edit`, `delete` (both success and failed HTTP 400/500 with `worklogCommentSecret`) verifying zero PAT or comment secret leakage in stdout, stderr, `--debug`, and `journal.jsonl`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/cli -run 'TestJiraWorklog(Edit|Delete)|TestNoMutationSentWithoutYesAcrossAllJiraWrites|TestTokenCanaryStage'`
Expected: FAIL (unknown commands `edit`/`delete`)

- [ ] **Step 3: Implement `newJiraWorklogEditCmd` and `newJiraWorklogDeleteCmd` in `internal/cli/jira_worklog.go`**

Wire both into `newJiraWorklogCmd(a)`, strictly following spec §6.3:
- `CheckOwnerAction("edit"|"delete", "worklog", ...)` BEFORE `edit` no-op check.
- `effectiveVis` always sent on `PUT` when non-nil; `adjustEstimate=leave` on non-time `edit` when `--adjust-estimate` was not explicitly set.
- `normalizeWorklogNotFound(err, target.Key, worklogID)` replaces HTTP 404 on `GetWorklog` with clean message + `worklog list` hint.
- Exact `PreviewData`, `WriteResult`, and `journal.jsonl` fields matching spec §6.3.

- [ ] **Step 4: Run all Go tests across the workspace**

Run: `go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli/jira_worklog.go internal/cli/jira_worklog_test.go internal/cli/read_test.go internal/cli/jira_write_test.go internal/cli/canary_test.go
git commit -m "feat(cli): add jira worklog edit and delete commands with write-gate and canary tests"
```

---

### Task 7: Documentation, agent skills, host permissions, and full repository verification

**Files:**
- Modify: `README.md:15,120-150`
- Modify: `CHANGELOG.md:7-10`
- Modify: `skills/cli/SKILL.md:1-64`
- Modify: `skills/cli/references/jira.md`
- Modify: `skills/cli/references/output.md`
- Modify: `skills/cli/references/safety.md:1-245`

**Interfaces:**
- Consumes: Finalized CLI commands, flags, JSON schemas, and safety rules from Tasks 1–6.
- Produces: Synchronized docs and agent skills across Claude Code, Antigravity, Codex, and OpenCode v2.

- [ ] **Step 1: Update `README.md` and `CHANGELOG.md`**

- `README.md`:
  - Line 15: change `restricts deletions to your own objects` → `restricts worklog edits and object deletions to your own objects`.
  - Under `Jira (Read & Write)` → `Read & metadata`: add `atlctl jira worklog list TARGET [--author USER]... [--since DATE] [--until DATE] [--reverse] [-o FILE]`.
  - Under `Write`: add `atlctl jira worklog add|edit|delete` entries with their flags.
- `CHANGELOG.md`: add concise bullet under `## [Unreleased]` (`### Added`) describing `jira worklog list|add|edit|delete` (do NOT bump `0.3.0`).

- [ ] **Step 2: Update `skills/cli/SKILL.md` and `skills/cli/references/*.md`**

- `skills/cli/SKILL.md`:
  - Update frontmatter `description` to mention logging/inspecting time (`worklogs`). Keep `name: cli` and minimum version `0.3.0`.
  - Under `### Read`: add `atlctl jira worklog list PROJ-123` (`--author`, `--since`, `--until`, `--reverse`, `--json`, `-o FILE`) and a dedicated line: `Logging or inspecting worklogs / spent time → jira worklog, never a browser.`
  - Under `### Write`: add `jira worklog add|edit|delete`.
- `skills/cli/references/jira.md`: add a `## Worklogs (jira worklog)` section with `list`, `add`, `edit`, `delete` examples, `adjustEstimate` modes (`auto` default, `leave`, `new`+`--new-estimate`, `manual`+`--reduce-by`/`--increase-by`; no `manual` on `edit`), strict integer duration tokens (no decimals / unitless numbers), strict `--started` rules (optional = now, pin with `--started` across delayed confirmations, date-only rejected), timezone note (wall-clock `--started` and duplicate day use local TZ; `list --since/--until` use server offset), and the hidden *Log Work* field caveat.
- `skills/cli/references/output.md`: add `jira worklog list` to the `-o FILE` read commands list and document `jira worklog list --json` schema.
- `skills/cli/references/safety.md`:
  - Update own-object bullet to note that both Jira worklog edits and deletes require author == authenticated user (exit `5`).
  - Add `jira worklog list` to ALL FOUR host allow-lists: Claude Code (`"Bash(atlctl jira worklog list *)"`), Google Antigravity (`"command(atlctl jira worklog list)"`), OpenAI Codex CLI (`prefix_rule(pattern=["atlctl", "jira", "worklog", "list"], decision="allow")`), OpenCode v2 (`{ "action": "shell", "resource": "atlctl jira worklog list *", "effect": "allow" }`).
  - Add `jira worklog list` to BOTH `-o FILE` prefix-rule warning notes (Antigravity and Codex).
  - Add `jira worklog add`, `edit`, `delete` to Codex `prompt` rules.

- [ ] **Step 3: Run all repository verification checks from `AGENTS.md`**

Run:
```bash
gofmt -l .
go vet ./...
golangci-lint run
go test -race ./...
CGO_ENABLED=0 go build ./cmd/atlctl && rm -f atlctl
node --test tests/opencode/plugin.test.mjs
agy plugin validate .
```
Expected:
- `gofmt -l .` produces no output
- `go vet ./...` exits 0
- `golangci-lint run` exits 0 with 0 issues
- `go test -race ./...` exits 0
- `CGO_ENABLED=0 go build ./cmd/atlctl` exits 0
- `node --test tests/opencode/plugin.test.mjs` passes all tests (including OpenCode v2 `safety.md` JSON validation!)
- `agy plugin validate .` exits 0

- [ ] **Step 4: Commit documentation and skill updates**

```bash
git add README.md CHANGELOG.md skills/cli/SKILL.md skills/cli/references/jira.md skills/cli/references/output.md skills/cli/references/safety.md
git commit -m "docs: document jira worklog commands and update agent skills"
```
