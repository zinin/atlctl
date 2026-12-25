# Design: Jira Data Center Worklogs (`atlctl jira worklog`)

## 1. Intent and Why

`atlctl` lets coding agents and humans work with Jira and Confluence Data Center without a browser or MCP server. Today `atlctl` handles issues, comments, history, links, and attachments, but cannot inspect or log time (`worklog`):

- There is no `jira worklog` command group.
- `jira issue update --field` cannot add worklogs because Jira DC exposes worklogs on dedicated sub-resource endpoints (`/rest/api/2/issue/{key}/worklog[/{id}]`), not as editable fields.
- Calling Jira REST directly violates Hard Rule 1 of `skills/cli/SKILL.md` ("atlctl only").
- In a real session where a user asked an agent to log 30 minutes to two tickets, comments went through `atlctl` but time logging had to be done manually in the browser.

This design adds native `atlctl jira worklog list|add|edit|delete` commands matching `atlctl`'s write-safety model (`read_only`, preview without `--yes` exiting `10`, own-object enforcement, Jira wiki markup warnings, audit `journal.jsonl` without comment text or tokens).

## 2. Goals, Non-Goals, and Anti-Goals

### Goals
- Inspect all worklogs on a Jira issue (`list`) with client-side filters (`--author`, `--since`, `--until`, `--reverse`), total shown duration, issue time-tracking summary, `--json`, and `-o FILE`.
- Log time (`add`), edit existing own worklogs (`edit`), and delete own worklogs (`delete`) for one target issue per invocation.
- Show the concrete side effect on remaining estimate (`Remaining estimate: before -> after`) in write previews before `--yes`.
- Protect agents from double-logging by warning in `add` preview when the current user already logged the same duration on the same issue and calendar day, and by instructing callers to inspect `worklog list` before retrying after a `POST` network/5xx error.
- Keep strict layer boundaries, zero token/comment leaks, and up-to-date documentation and agent skills across all four supported hosts (Claude Code, Antigravity, Codex, OpenCode v2).

### Non-Goals (v1)
- Multi-ticket batch logging in a single command (`add KEY1 KEY2 ...`).
- Tempo Timesheets API or Tempo-specific work attributes/accounts (confirmed Tempo is not installed on target DC instances; standard Jira worklog endpoints apply).
- Editing or deleting other users' worklogs (even with `EDIT_ALL_WORKLOGS` / `DELETE_ALL_WORKLOGS` — use the web UI for others).
- Pre-flight `/rest/api/2/mypermissions` gating before preview (rely on ownership checks for `edit`/`delete` and Jira HTTP 403 → exit `5`, consistent with `jira comment`).
- Changing `jira issue get` to format `worklog` or `timetracking`.
- Bumping release versions (`0.3.0`, plugin manifests) — deferred to release preparation.

### Anti-Goals
- Never silently mutate `remainingEstimate` without showing the effect in preview.
- Never auto-retry `POST`, `PUT`, or `DELETE` requests (`httpx` retries GET/HEAD only).
- Never leak worklog comment text or PATs to `journal.jsonl`, `--debug`, stdout on error, or error messages.
- Never hardcode `8h/day` or `5d/week` for duration conversion or send client-computed `timeSpentSeconds` instead of the user's `timeSpent` string.
- Never accept date-only `--started YYYY-MM-DD` (prevents silent midnight/timezone day-shift bugs).

## 3. Constraints and Jira Data Center API Contract

### Architecture & Security (`AGENTS.md`)
- `internal/jira`: pure domain package; never prints to stdout/stderr or reads CLI flags.
- `internal/cli`: Cobra commands, flags, profile resolution, text/JSON rendering, `--yes` wiring.
- `internal/output`: must not import other `internal/*` packages.
- `internal/safety`: `CheckReadOnly`, `CheckOwnerAction` (extending `CheckOwner`), `ExecuteWrite`, `CheckJiraWikiWarnings`, `UnifiedDiff`, `Journal`.
- `internal/httpx`: sole HTTP transport; GET/HEAD retries only.
- All fixtures, examples, docs, and tests must be strictly synthetic (`PROJ-123`, `jira.example.com`, `ipetrov`, etc.).

### Jira DC REST API v2 Facts (verified against Jira DC 9.12, 10.3, and 11.3 `IssueResource` & `ConfigurationResource`)

| Operation | Endpoint | Success | Query Parameters |
|---|---|---|---|
| List all | `GET /rest/api/2/issue/{key}/worklog` | `200` | None (`IssueResource.getIssueWorklog` accepts no pagination params in DC 9.12–11.3; returns all worklogs in one response) |
| Get one | `GET /rest/api/2/issue/{key}/worklog/{id}` | `200` | None |
| Add | `POST /rest/api/2/issue/{key}/worklog` | `201` | `adjustEstimate=auto\|leave\|new\|manual`, `newEstimate` (for `new`), `reduceBy` (for `manual`) |
| Edit | `PUT /rest/api/2/issue/{key}/worklog/{id}` | `200` | `adjustEstimate=auto\|leave\|new` (**no `manual`**), `newEstimate` (for `new`) |
| Delete | `DELETE /rest/api/2/issue/{key}/worklog/{id}` | `204` | `adjustEstimate=auto\|leave\|new\|manual`, `newEstimate` (for `new`), `increaseBy` (for `manual`) |
| Issue summary & tracking | `GET /rest/api/2/issue/{key}?fields=summary,timetracking` | `200` | `fields=summary,timetracking` |
| Time-tracking config | `GET /rest/api/2/configuration` | `200` | None (accessible to any authenticated Jira user since Jira 6.4) |

Key Jira DC specifics:
- **`adjustEstimate`, `newEstimate`, `reduceBy`, `increaseBy` must be URL query parameters**, never JSON body fields.
- **`started` wire format:** strictly `2006-01-02T15:04:05.000-0700` (milliseconds + numeric offset without colon; UTC must be `+0000`, never `Z`, never `+03:00`). Always sent explicitly on `POST` (omitting `started` can fail with 400/500 on some DC versions).
- **Hidden *Log Work* field:** if *Log Work* is hidden for the project, `GET .../worklog` returns an empty list (`200`, `worklogs: []`). Document this caveat in `--help` and `skills/cli/references/jira.md`.
- **Truncation check:** `GET .../worklog` returns `{startAt, maxResults, total, worklogs}`. If `total > len(worklogs)`, set `truncated: true` in JSON and print a stderr warning (same pattern as `jira issue history`) without looping on unsupported pagination params.
- **Worklog `PUT`:** editable fields are `comment`, `visibility`, `started`, `timeSpent` / `timeSpentSeconds`. At least one change is required by Jira. Unset fields are kept; to guard against DC version quirks, preserve `existing.Visibility` in `PUT` payloads when visibility was already set and `--visibility` was not passed (mirroring `EditComment`).
- **Time-tracking configuration:** `GET /rest/api/2/configuration` returns `timeTrackingEnabled` (`bool`) and `timeTrackingConfiguration` (`workingHoursPerDay` `float64`, `workingDaysPerWeek` `float64`, `timeFormat`, `defaultUnit`).

## 4. Approaches Considered

1. **Approach 1 (Picked): Server-authoritative `timeSpent` string + `/rest/api/2/configuration`-calibrated preview math; ownership guard + Jira 403 (no `mypermissions`).**
   - Pure domain in `internal/jira/worklog.go`, CLI in `internal/cli/jira_worklog.go`, and verb-aware `safety.CheckOwnerAction` in `internal/safety/gate.go`.
   - Always send `timeSpent` verbatim as a string to Jira (Jira remains authoritative for `1d`/`1w` rules) and `started` formatted as `2006-01-02T15:04:05.000-0700`.
   - Fetch `GET /rest/api/2/configuration` on writes to validate `timeTrackingEnabled`, validate duration syntax before `--yes`, compute accurate `Remaining: before -> after` previews (even for `1d`/`1w`), and compare duplicates in seconds (`1h` == `60m`). Gracefully degrade if `/configuration` errors (still compute exact math for `h`/`m`; show `auto (server-calculated)` for `d`/`w`).
   - Enforce ownership (`CheckOwnerAction`) before preview on `edit`/`delete`, and let Jira enforce project permissions (HTTP 403 → exit `5`) to avoid DC version mismatches in `mypermissions` keys (`WORK_ON_ISSUES` vs `WORK_ISSUE`, `*_OWN_WORKLOGS` vs `*_ALL_WORKLOGS`).
   - *Trade-off:* +1 lightweight GET (`/configuration`) on writes; missing project permission surfaces at `--yes` rather than preview.

2. **Approach 2 (Rejected): No `/rest/api/2/configuration` call and no local duration parsing.**
   - Saves 1 GET on writes, but previews cannot show concrete `Remaining: before -> after`, `--time` typos surface only after `--yes`, and duplicate detection fails on equivalent forms (`1h` vs `60m`).

3. **Approach 3 (Rejected): Strict `/rest/api/2/mypermissions` pre-flight + sending `timeSpentSeconds`.**
   - Catches missing project permissions at preview, but risks false-negative blocks from DC 9/10/11 `mypermissions` key variations (like `DELETE_ISSUE` vs `DELETE_ISSUES` in `issue delete`) and shifts `1d`/`1w` rounding authority from Jira to `atlctl`.

## 5. User Decisions vs. Design Calls

### Explicitly Decided by User
- **Command set (v1):** full set — `list`, `add`, `edit`, `delete`.
- **Targets per command:** one target issue per invocation (no batch multi-ticket `add`).
- **Default `--adjust-estimate`:** `auto` (matching Jira), with explicit `Remaining estimate: before -> after` in preview.
- **`--started` semantics:**
  - Optional on `add`; when omitted, defaults to "now" in the local timezone (explicitly displayed with timezone offset in preview).
  - When provided (on `add` or `edit`), **time is required** — date-only `YYYY-MM-DD` is rejected with exit code `2` so agents explicitly specify when a backdated entry lands in the worklog.
- **Duplicate detection on `add`:** check existing worklogs of the current user and emit a non-blocking `Warning` in preview when an entry with the same duration already exists on the same issue and calendar day.
- **Approach:** Approach 1 above.

### Design Calls Made by Agent (Confirm During Review)
1. **Explicit duration units required:** Reject bare numbers without unit suffixes (e.g., `--time 30`) with exit code `2`. Because a Jira instance's `defaultUnit` may be `"day"`, a bare `30` could silently log 30 days. Require explicit `w`, `d`, `h`, `m` tokens (e.g., `30m`, `1h 30m`, `1.5h`, `1d`).
2. **Minimum duration bounds:** `--time`, `--reduce-by`, and `--increase-by` must be `>= 60` seconds (1 minute, Jira DC's minimum worklog granularity). `--new-estimate` allows `0` (`0m`, `0h`) so remaining estimate can be zeroed out when finishing a task.
3. **`timeTrackingEnabled: false` handling:** When `GET /rest/api/2/configuration` succeeds and explicitly reports `timeTrackingEnabled: false`, fail `add`/`edit`/`delete` before preview with exit code `1` (`time_tracking_disabled`) and a clear message rather than letting preview succeed and fail at `--yes`. If `/configuration` itself fails (e.g. 403/404/5xx), degrade gracefully (`cfg = nil`) and continue without blocking the write.
4. **Unfiltered & filtered totals on `list`:** `worklog list` makes only 2 GETs (`issue?fields=summary,timetracking` and `worklog`, skipping `/configuration`). The shown total (`shown_formatted`) is formatted unambiguously in hours and minutes (`Xh Ym`, or `0m`), while the issue's overall `Original / Logged / Remaining` strings come verbatim from Jira's `timetracking`.
5. **No-op and bare-`edit` handling:** Bare `jira worklog edit TARGET ID` with none of `--time`, `--started`, `--comment`/`--comment-file`, or `--visibility` fails locally with exit code `2` (`no_changes`, matching `jira issue update`) before any HTTP calls — Jira DC requires at least one worklog field change on `PUT`. Likewise, if all supplied worklog fields match the existing entry (ignoring a trailing newline on comment as in `jira comment edit`), `edit` reports `No changes: ...` and exits `0` with zero mutations (`journal: false` in `--json`), even if `--adjust-estimate` was passed (estimate-only changes are not sent on an unchanged worklog; if `--adjust-estimate new` was passed, the `No changes` message notes that a worklog field must change to adjust the estimate via `worklog edit`).
6. **Strict pairing for estimate flags:** `--new-estimate` requires explicit `--adjust-estimate new`, and `--reduce-by` (`add`) / `--increase-by` (`delete`) require explicit `--adjust-estimate manual`. Passing them when `--adjust-estimate` is omitted (defaults to `auto`) or set to another mode exits `2` (`invalid_flag_combination`) with a hint naming the required `--adjust-estimate` mode — no implicit mode inference on write mutations.
7. **Own-object ownership on `edit` and `delete` via `safety.CheckOwnerAction`:** Add `CheckOwnerAction(action, kind, ...)` in `internal/safety/gate.go` producing `"cannot edit worklog ..."` / `"cannot delete worklog ..."` and keep `CheckOwner(...)` delegating to `CheckOwnerAction("delete", ...)` for full backward compatibility.
8. **Worklog comment wiki warnings:** Run `safety.CheckJiraWikiWarnings` on non-empty `--comment` / `--comment-file` in `add` and `edit` (Jira DC renders worklog comments with Wiki Style Renderer when enabled).
9. **`POST` network/5xx error hint:** On `add --yes`, when `AddWorklog` returns an error with `ExitNetwork` (code `7`), append `; check 'atlctl jira worklog list <KEY>' before retrying to avoid duplicate worklogs` to the existing error hint (cannot use `withHint` unchanged because `httpx` network errors already set a non-empty `Hint`).
10. **Clearing visibility on `edit`:** Not adding a separate `--clear-visibility` flag in v1; omitting `--visibility` preserves existing visibility, passing `--visibility role:NAME|group:NAME` replaces it.

## 6. Detailed Specification

### 6.1 Domain Layer (`internal/jira/worklog.go`, `internal/jira/types.go`)

#### Types (`internal/jira/types.go`)
- `TimeTracking`:
  - `OriginalEstimate string` (`json:"original_estimate"`)
  - `RemainingEstimate string` (`json:"remaining_estimate"`)
  - `TimeSpent string` (`json:"time_spent"`)
  - `OriginalEstimateSeconds *int64` (`json:"original_estimate_seconds"`)
  - `RemainingEstimateSeconds *int64` (`json:"remaining_estimate_seconds"`)
  - `TimeSpentSeconds *int64` (`json:"time_spent_seconds"`)
  - Pointer `*int64` distinguishes an unset estimate (`nil` → JSON `null`) from an explicit `0m` (`0`).
- `TimeTrackingConfig`:
  - `Enabled bool`
  - `WorkingHoursPerDay float64`
  - `WorkingDaysPerWeek float64`
  - `TimeFormat string`
  - `DefaultUnit string`
- `Worklog`:
  - `ID string` (`json:"id"`)
  - `IssueID string` (`json:"issue_id"`)
  - `Author *User` (`json:"author"`)
  - `UpdateAuthor *User` (`json:"update_author"`)
  - `Started string` (`json:"started"`, RFC 3339 normalized via `normalizeRFC3339`)
  - `Created string` (`json:"created"`, RFC 3339 normalized)
  - `Updated string` (`json:"updated"`, RFC 3339 normalized)
  - `TimeSpent string` (`json:"time_spent"`)
  - `TimeSpentSeconds int64` (`json:"time_spent_seconds"`)
  - `Comment string` (`json:"comment"`)
  - `Visibility *Visibility` (`json:"visibility"`)
  - unexported `startedAt time.Time`, `startedOK bool` for sorting/filtering/duplicate checks.
- `WorklogsResult`:
  - `Key string` (`json:"key"`)
  - `Summary string` (`json:"summary"`)
  - `Total int` (`json:"total"`)
  - `Shown int` (`json:"shown"`)
  - `Truncated bool` (`json:"truncated,omitempty"`)
  - `ShownSeconds int64` (`json:"shown_seconds"`)
  - `ShownFormatted string` (`json:"shown_formatted"`)
  - `TimeTracking TimeTracking` (`json:"time_tracking"`)
  - `Worklogs []Worklog` (`json:"worklogs"`, always `[]`, never `null`)
  - `Diagnostics WorklogDiagnostics` (`json:"-"`)
- `WorklogDiagnostics`:
  - `Fetched int`
  - `ReportedTotal int`
  - `UnmatchedAuthors []string`
  - `UnparsedDates int`

#### Duration & Timestamp Helpers (`internal/jira/worklog.go`)
- `ParseWorklogDuration(raw string, cfg *TimeTrackingConfig, allowZero bool) (ParsedDuration, error)`:
  - Accepts one or more whitespace-separated `<number><unit>` tokens (units `w`, `d`, `h`, `m`, case-insensitive; non-negative finite decimals like `1.5h`, `0.5d`, `30m`, `1h 30m`).
  - Rejects empty strings, bare numbers without unit, negative values, unknown units, or unparseable syntax (exit `2`, `invalid_duration`).
  - Computes `Seconds` (`int64`, `KnownSeconds bool`):
    - Always exact (`KnownSeconds = true`) when only `h`/`m` are present.
    - When `d`/`w` are present: exact if `cfg != nil && cfg.WorkingHoursPerDay > 0` (and `cfg.WorkingDaysPerWeek > 0` for `w`), computing `math.Round(val * unitSeconds)`; otherwise `KnownSeconds = false` (still validates syntax and ensures at least one positive token when `!allowZero`).
  - When `KnownSeconds == true`: requires `Seconds >= 60` if `!allowZero`, or `Seconds >= 0` if `allowZero`.
  - Preserves canonical trimmed raw string for sending to Jira as `timeSpent` / `newEstimate` / `reduceBy` / `increaseBy`.
- `FormatDurationHM(seconds int64) string`: formats non-negative seconds as `"Xh Ym"`, `"Xh"`, `"Ym"`, or `"0m"` (for `list` shown sum and fallback formatting).
- `FormatDurationWithConfig(seconds int64, cfg *TimeTrackingConfig) string`: formats non-negative seconds using `w`/`d`/`h`/`m` when `cfg` has valid positive `WorkingHoursPerDay` and `WorkingDaysPerWeek`, otherwise delegates to `FormatDurationHM`.
- `ParseWorklogStarted(raw string, loc *time.Location) (time.Time, error)`:
  - Rejects empty input and date-only `YYYY-MM-DD` with exit `2` (`invalid_started`) and hint `include both date and time, e.g. 2026-12-24 10:00 or 2026-12-24T10:00:00+03:00`.
  - Accepts wall-clock layouts (`2006-01-02 15:04`, `2006-01-02T15:04`, `2006-01-02 15:04:05`, `2006-01-02T15:04:05`) interpreted in `loc` (default `time.Local`), and explicit-offset layouts (`2006-01-02T15:04Z07:00`, `2006-01-02 15:04Z07:00`, `2006-01-02T15:04-0700`, `2006-01-02 15:04-0700`, plus seconds and fractional seconds `time.RFC3339` / `time.RFC3339Nano` / Jira's `-0700`). Rejects invalid numeric offsets (hours > 23 or minutes > 59), reusing validation patterns from `history_time.go`.
- `FormatJiraStarted(t time.Time) string`:
  - Formats `t` strictly as `2006-01-02T15:04:05.000-0700`. Explicitly guarantees UTC produces `+0000` (Go's `-0700` layout always formats numeric offset `+0000`, never `Z`, and never includes a colon).

#### Remaining Estimate Calculation (`EstimatePreview`)
Pure function `ComputeRemainingEstimate(op WorklogOp, current TimeTracking, adjust AdjustEstimate, oldSpentSec int64, newSpent ParsedDuration, cfg *TimeTrackingConfig) EstimatePreview`:
- `BeforeDisplay`: `current.RemainingEstimate` (or `"—"` if `current.RemainingEstimateSeconds == nil` and string empty).
- Modes:
  - `leave`: `AfterDisplay = BeforeDisplay`, `Unchanged = true`.
  - `new`: `AfterDisplay = adjust.NewEstimate` (or formatted from parsed seconds if known).
  - `manual` on `add` (`reduceBy`): if `current.RemainingEstimateSeconds == nil` → `AfterDisplay = "0m"` (or server-calculated note if `reduceBy` unknown); else if `reduceBy` seconds known → `max(0, *rem - reduceSec)` formatted via `FormatDurationWithConfig`; else `"server-calculated"`.
  - `manual` on `delete` (`increaseBy`): base = `0` if `rem == nil` else `*rem`; if `increaseBy` seconds known → `base + increaseSec` formatted; else `"server-calculated"`.
  - `auto`:
    - On `add`: if `rem == nil` → `"—"` (no estimate set on issue); else if `newSpent.KnownSeconds` → `max(0, *rem - newSpent.Seconds)` formatted; else `"server-calculated"`.
    - On `edit`: if time unchanged → unchanged; else if `rem == nil` → `"—"`; else if `newSpent.KnownSeconds` → `max(0, *rem - (newSpent.Seconds - oldSpentSec))` formatted; else `"server-calculated"`.
    - On `delete`: if `rem == nil` → `"—"` (deleting a worklog on an unestimated issue leaves estimate unset); else `*rem + oldSpentSec` formatted.

#### Duplicate Detection (`FindDuplicateWorklogs`)
- Given `existing []Worklog`, current user `me *User`, target `started time.Time`, and `dur ParsedDuration`:
  - Matches entries where:
    1. Entry author matches `me` (case-insensitive username or user key match, same rule as `CheckOwner`).
    2. Entry `startedOK` is true, and when converted to `started.Location()`, has the same `(Year, Month, Day)` as `started`.
    3. Duration matches: if `dur.KnownSeconds` → `wl.TimeSpentSeconds == dur.Seconds`; otherwise case-insensitive trimmed `wl.TimeSpent == dur.Raw` (normalized internal spaces).
  - Returns matching `[]Worklog` (in chronological order) so CLI turns each into a preview `Warning`.

#### Client Methods (`internal/jira/worklog.go`)
- `GetIssueTimeTracking(ctx, key) (summary string, tt TimeTracking, err error)` — `GET /rest/api/2/issue/{key}?fields=summary,timetracking`.
- `GetTimeTrackingConfig(ctx) (*TimeTrackingConfig, error)` — `GET /rest/api/2/configuration`.
- `GetWorklogs(ctx, key, opts WorklogListOptions) (*WorklogsResult, error)` — fetches summary/timetracking + `GET /rest/api/2/issue/{key}/worklog`, stable-sorts oldest-first by `startedAt` (when all parse), filters by `Authors` (reusing `normalizeAuthors`/`authorMatchesAny`) and `Since`/`Until` (reusing `TimeBound.AllowsSince`/`AllowsUntil` against `startedAt`), computes `ShownSeconds`/`ShownFormatted` and `Diagnostics`.
- `GetWorklog(ctx, key, worklogID) (*Worklog, error)` — `GET /rest/api/2/issue/{key}/worklog/{id}`.
- `AddWorklog(ctx, key, AddWorklogInput) (*Worklog, error)` — `POST /rest/api/2/issue/{key}/worklog?...`, validates returned `id` is non-empty.
- `EditWorklog(ctx, key, worklogID, EditWorklogInput) (*Worklog, error)` — `PUT /rest/api/2/issue/{key}/worklog/{id}?...`, rejects `adjustEstimate == "manual"`, validates returned `id` is non-empty.
- `DeleteWorklog(ctx, key, worklogID, DeleteWorklogInput) error` — `DELETE /rest/api/2/issue/{key}/worklog/{id}?...`, verifies HTTP `204 No Content`.

### 6.2 Safety Layer (`internal/safety/gate.go`)

Add `CheckOwnerAction`:
```go
func CheckOwnerAction(action, kind, objectID, ownerUsername, ownerKey, currentUsername, currentKey string) error
```
- `action`: `"delete"` (default if blank) or `"edit"`.
- Error code: `output.ExitPermission` (`5`), `"not_owner"`.
- Message: `fmt.Sprintf("cannot %s %s %s: owned by %s, current user is %s", action, kind, objectID, ownerDisp, currDisp)`.
- Hint: `"only your own items can be <deleted|edited> via atlctl; use the web UI for others"`.
- Existing `CheckOwner(...)` delegates directly to `CheckOwnerAction("delete", ...)`.

### 6.3 CLI Layer (`internal/cli/jira_worklog.go`, `jira.go`, `root.go`)

- Register `worklogCmd` under `newJiraCmd` in `internal/cli/jira.go` with subcommands:
  - `list TARGET [--author USER]... [--since DATE] [--until DATE] [--reverse]`
  - `add TARGET --time DURATION [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--reduce-by DURATION]`
  - `edit TARGET WORKLOG_ID [--time DURATION] [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new] [--new-estimate DURATION]`
    - Requires at least one of `--time`, `--started`, `--comment`, `--comment-file`, or `--visibility` (exit `2` before HTTP calls otherwise).
    - `PUT` body includes only the fields being changed, plus `existing.Visibility` whenever visibility was already set and `--visibility` was not passed.
  - `delete TARGET WORKLOG_ID [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--increase-by DURATION]`
- Flag pairing rules across `add`/`edit`/`delete`:
  - `--new-estimate` is required iff `--adjust-estimate new` is explicitly set (exit `2` otherwise).
  - `--reduce-by` (`add`) and `--increase-by` (`delete`) are required iff `--adjust-estimate manual` is explicitly set (exit `2` otherwise).
  - `--adjust-estimate manual` on `edit` exits `2` (`invalid_adjust_estimate`).
- Add `"atlctl jira worklog list": true` to `outputFlagSupportedCommands` in `internal/cli/root.go`.

#### Text & JSON Formats
- **`list` text:**
  - Header `[<profile> · <host>]`
  - `<KEY>: <summary>`
  - Table `ID | STARTED | AUTHOR | SPENT | COMMENT` (comment normalized via `output.OneLine(c, 80)`, empty → `—`; author via `formatHistoryAuthor`-style helper with `(inactive)` suffix).
  - Footer: `shown <M> of <N> worklogs (total shown: <Xh Ym>)`
  - Time tracking line: `Time tracking: Original: <orig> | Logged: <logged> | Remaining: <rem>` (using `—` for unset components).
  - Empty cases mirror `jira issue history` (`<KEY>: no worklogs` or `no worklogs match the filters`).
- **`list` JSON:** `WorklogsResult` inside standard `schema_version: 1` envelope (keys in `snake_case`, timestamps RFC 3339, `worklogs` always `[]`).
- **`add` / `edit` / `delete` preview (exit `10`, zero mutations):**
  - Rendered via `safety.ExecuteWrite` + `output.RenderPreviewText`.
  - Text includes: operation with issue key and summary, duration (`old -> new` on edit), started timestamp with timezone offset (`(now)` when defaulted on `add`), visibility (when set or kept), `Remaining estimate: <before> -> <after> (adjust: <mode>)` (or `(unchanged)`), quoted comment (`formatQuotedBody` on `add`/`delete`) or unified diff (`safety.UnifiedDiff` on `edit`), and `Warnings:` (wiki markup traps + possible duplicate on `add`).
  - JSON preview (`PreviewData`): `target` has `issue`, `summary` (and `worklog_id`, `author` on `edit`/`delete`); `changes` has structured fields (including `remaining_before`, `remaining_after`, `adjust_estimate`); `warnings` is `[]string` (never `null`).
- **Audit `journal.jsonl` details (NEVER include comment text or tokens):**
  - `jira worklog add`: `worklog_id`, `time_spent`, `time_spent_seconds`, `started`, `adjust_estimate`, optional `visibility`.
  - `jira worklog edit`: `worklog_id`, `updated_fields`, `adjust_estimate`, optional `time_spent`, `time_spent_seconds`.
  - `jira worklog delete`: `worklog_id`, `time_spent`, `time_spent_seconds`, `adjust_estimate`.

### 6.4 Documentation, Skills, and Tests
- `README.md`: add `jira worklog list` to Read & metadata and `jira worklog add|edit|delete` to Write.
- `CHANGELOG.md`: add concise bullet under `## [Unreleased]`.
- `skills/cli/SKILL.md`: mention worklogs / logging time in frontmatter `description`, add `jira worklog list` to Read with explicit line `"Logging or inspecting worklogs / spent time → jira worklog, never a browser"`, add `jira worklog add|edit|delete` to Write.
- `skills/cli/references/jira.md`: add Worklogs section (recipes, `adjustEstimate` modes, strict `--started` rule, hidden *Log Work* field caveat).
- `skills/cli/references/output.md`: add `jira worklog list` under `-o FILE` and document its `--json` shape.
- `skills/cli/references/safety.md`: add `jira worklog list` to all four host allow-lists (Claude Code, Antigravity, Codex, OpenCode v2), add `jira worklog add|edit|delete` to Codex `prompt` rules, and note own-object ownership enforcement for worklog edit and delete.
- Tests:
  - `internal/safety/gate_test.go`: `CheckOwnerAction` tests (`edit` and `delete`).
  - `internal/jira/worklog_test.go`: duration parsing/formatting, `started` parsing & `+0000`/offset wire formatting, estimate calculations across all ops & modes, duplicate detection, HTTP mocks for `GetWorklogs` (filters, sorting, truncation, unparseable dates), `GetWorklog`, `GetTimeTrackingConfig`, `AddWorklog`, `EditWorklog`, `DeleteWorklog`.
  - `internal/cli/jira_worklog_test.go`: full CLI coverage for `list`, `add`, `edit`, `delete` (preview exit `10`, `--yes` exit `0`, `read_only` exit `5` with 0 HTTP calls, ownership exit `5`, no-op edit exit `0`, duplicate warning, wiki warnings, `POST` exit-7 retry hint, `timeTrackingEnabled: false`, `/configuration` graceful fallback, `-o FILE`, `--json`, usage errors exit `2`).
  - `internal/cli/jira_write_test.go`: extend `TestNoMutationSentWithoutYesAcrossAllJiraWrites` and `TestJiraAllTenWriteCommandsReadOnlyNoRequests` (or rename to cover all Jira write commands including `worklog add|edit|delete`).
  - `internal/cli/canary_test.go`: add `jira worklog list` to Stage 1 canary and `jira worklog add|edit|delete` (success + HTTP 400/500 failure) to Stage 2 write/journal canary verifying zero PAT or worklog comment leakage.

## 7. Left to the Builder
- Exact file splitting inside `internal/jira/` (single `worklog.go` vs splitting duration/time helpers into `worklog_time.go`) as long as package boundaries hold.
- Exact wording of CLI `--help` examples and non-contractual text labels, keeping existing `atlctl` style.
- Injectable clock hook on `app` or helper function for deterministic unit testing of `--started`-omitted ("now") behavior.
- Exact order of helper test fixtures in `testdata/jira/` (strictly synthetic).
