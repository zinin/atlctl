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
- Protect agents from double-logging by warning when the current user already logged the same duration on the same issue and calendar day, and by instructing callers to inspect `worklog list` before retrying after an ambiguous `POST` failure.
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
- Never accept decimal durations (avoids Jira DC locale-dependent decimal-separator bugs such as `1.5h` → `15h` on non-English profiles) or unitless durations (`30` → `30d`).
- Never accept date-only `--started YYYY-MM-DD` (prevents silent midnight/timezone day-shift bugs).

## 3. Constraints and Jira Data Center API Contract

### Architecture & Security (`AGENTS.md`)
- `internal/jira`: pure domain package; never prints to stdout/stderr, reads CLI flags, or puts CLI flag names (`--time`, `--started`, etc.) in error messages.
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
- **Duration syntax (`DateUtils`):** Jira DC rejects duplicate unit tokens (`1h 2h`), requires whole-minute precision, and in DC <10.3.5 (including 9.12.x and early 10.3.x; JRASERVER-30128 / JRASERVER-78336) interprets `.` in decimals like `1.5h` according to the user's profile locale (turning `1.5h` into `15h` or returning HTTP 400). Restricting v1 to integer tokens (`1h 30m`, `30m`, `1d`) with unique units `w|d|h|m` eliminates both traps completely.
- **Unestimated issues under `auto`:** On an issue with no remaining estimate (`remainingEstimateSeconds == nil`), Jira DC's `auto` adjustment treats `null` as `0` and transitions `timeestimate: null -> 0` (JRASERVER-11336, verified on DC 10.3.26).
- **Hidden *Log Work* field:** If *Log Work* is hidden for the project, `GET .../worklog` returns an empty list (`200`, `worklogs: []`). Document this caveat in `--help` and `skills/cli/references/jira.md`.
- **Truncation check:** `GET .../worklog` returns `{startAt, maxResults, total, worklogs}`. If `total > len(worklogs)`, set `truncated: true` in JSON and print a stderr warning (same pattern as `jira issue history`) without looping on unsupported pagination params.
- **Worklog `PUT`:** Editable fields are `comment`, `visibility`, `started`, `timeSpent` / `timeSpentSeconds`. At least one field change is required by Jira. Always send `"visibility": effectiveVis` whenever `effectiveVis != nil` (whether `--visibility` was passed or preserved from `existing.Visibility`), guarding against DC versions that strip visibility when omitted (mirroring `EditComment`).
- **Worklog IDs:** Jira DC `worklog.id` is numeric (`^[0-9]+$`). Rejecting non-numeric IDs in both `internal/cli` and `internal/jira` prevents dot-segment traversal (`..` / `.`) where `url.PathEscape("..")` leaves `..` intact and `DELETE /rest/api/2/issue/{key}/worklog/..` could resolve to `DELETE /rest/api/2/issue/{key}` (`204 No Content`).
- **Wrong-issue 404 body:** Jira DC 10.3 returns `404` with `{"errorMessages":[],"errors":{}}` when fetching/editing/deleting a worklog ID that does not belong to `TARGET`; CLI replaces the raw JSON message with `worklog <ID> not found on <KEY>` and hint `list worklogs with 'atlctl jira worklog list <KEY>'`.
- **Time-tracking configuration:** `GET /rest/api/2/configuration` returns `timeTrackingEnabled` (`bool`) and `timeTrackingConfiguration` (`workingHoursPerDay` `float64`, `workingDaysPerWeek` `float64`).

## 4. Approaches Considered

1. **Approach 1 (Picked): Server-authoritative `timeSpent` string + `/rest/api/2/configuration`-calibrated preview math; ownership guard + Jira 403 (no `mypermissions`).**
   - Pure domain in `internal/jira/worklog.go`, CLI in `internal/cli/jira_worklog.go`, and verb-aware `safety.CheckOwnerAction` in `internal/safety/gate.go`.
   - Always send `timeSpent` as a validated string to Jira (Jira remains authoritative for `1d`/`1w` rules) and `started` formatted as `2006-01-02T15:04:05.000-0700`.
   - Fetch `GET /rest/api/2/configuration` on writes to validate `timeTrackingEnabled`, compute accurate `Remaining: before -> after` previews (even for `1d`/`1w`), and compare duplicates in seconds (`1h` == `60m`). Gracefully degrade to `cfg = nil` only on non-auth HTTP errors (`403`/`404`/`5xx`) or malformed config JSON (never swallowing `ctx.Err()`, network/timeout, or 401/login errors).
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
  - Optional on `add`; when omitted, defaults to "now" in the local timezone (explicitly displayed with timezone offset in preview, noting that `--yes` re-evaluates "now" unless pinned with `--started`).
  - When provided (on `add` or `edit`), **time is required** — date-only `YYYY-MM-DD` is rejected with exit code `2` so agents explicitly specify when a backdated entry lands in the worklog.
- **Duplicate detection on `add`:** check existing worklogs of the current user and emit a non-blocking warning when an entry with the same duration already exists on the same issue and calendar day (shown in `Preview.Warnings` without `--yes`, and printed to `stderr` before `POST` on `--yes`).
- **Approach:** Approach 1 above.

### Design Calls Made by Agent (Confirm During Review)
1. **Strict integer duration tokens with explicit unique units:** Accept only whitespace-separated ASCII integer tokens `^[0-9]+[wdhmWDHM]$` with no duplicate units (e.g., `30m`, `1h 30m`, `1d`). Reject bare numbers (`30`, `0`) with exit `2` (prevents `30` becoming `30d` under `defaultUnit: day`) and reject decimals (`1.5h`) with exit `2` + hint `use integer units, e.g. 1h 30m instead of 1.5h` (prevents Jira DC locale bugs where `1.5h` becomes `15h` and whole-minute `DateUtils` rejections).
2. **Minimum duration bounds:** `--time`, `--reduce-by`, and `--increase-by` must evaluate to `>= 60` seconds (1 minute, Jira DC's minimum worklog granularity). `--new-estimate` allows zero with an explicit unit (`0m`, `0h`, `0d`, `0w`, rejecting bare `0`) so remaining estimate can be zeroed out when finishing a task.
3. **`timeTrackingEnabled: false` & `/configuration` degradation:** When `GET /rest/api/2/configuration` succeeds and reports `timeTrackingEnabled: false`, fail `add`/`edit`/`delete` before preview with exit code `1` (`time_tracking_disabled`). Propagate `ctx.Err()`, network/timeout (`timeout`, `network_error`), and auth errors (`unauthorized`, `auth_login_redirect`) immediately; degrade to `cfg = nil` only on non-auth HTTP status errors (`403`, `404`, `5xx`) or malformed config JSON.
4. **Unfiltered & filtered totals on `list`:** `worklog list` makes only 2 GETs (`issue?fields=summary,timetracking` and `worklog`, skipping `/configuration`). The shown total (`shown_formatted`) is formatted unambiguously in hours and minutes (`Xh Ym`, preserving any leftover seconds on legacy entries), while the issue's overall `Original / Logged / Remaining` strings come from Jira's `timetracking`.
5. **No-op, bare-`edit`, and non-time `edit` handling:**
   - Bare `jira worklog edit TARGET ID` with none of `--time`, `--started`, `--comment`/`--comment-file`, or `--visibility` fails locally with exit code `2` (`no_changes`, matching `jira issue update`) before any HTTP calls.
   - If all supplied worklog fields match the existing entry (checked **after** `CheckOwnerAction`):
     - When `--adjust-estimate new` was explicitly passed, return exit code `2` (`no_changes`) with hint `change a worklog field or use 'atlctl jira issue update' to adjust remaining estimate` (never silently succeed with exit `0` without applying the requested `--new-estimate`).
     - Otherwise, print `No changes: ...` and exit `0` with zero mutations (`journal: false` in `--json`).
   - When `edit` changes non-time fields (`--comment`, `--started`, `--visibility`) without changing `--time` and `--adjust-estimate` was not explicitly passed, send `adjustEstimate=leave` on the wire so Jira guarantees `remainingEstimate` stays untouched (`null` stays `null`).
6. **Strict pairing for estimate flags:** `--new-estimate` requires explicit `--adjust-estimate new`, and `--reduce-by` (`add`) / `--increase-by` (`delete`) require explicit `--adjust-estimate manual`. Passing them when `--adjust-estimate` is omitted (defaults to `auto`) or set to another mode exits `2` (`invalid_flag_combination`) with a hint naming the required `--adjust-estimate` mode.
7. **Own-object ownership on `edit` and `delete` via `safety.CheckOwnerAction`:** Add `CheckOwnerAction(action, kind, ...)` in `internal/safety/gate.go` producing `"cannot edit worklog ..."` / `"cannot delete worklog ..."` and keep `CheckOwner(...)` delegating to `CheckOwnerAction("delete", ...)` for full backward compatibility.
8. **Worklog comment wiki warnings:** Run `safety.CheckJiraWikiWarnings` on non-empty `--comment` / `--comment-file` in `add` and `edit`.
9. **Ambiguous `POST` failure hint:** Inside `add`'s `ExecuteWrite.Execute`, when `AddWorklog` fails with `ExitNetwork` (code `7`) OR error code `"invalid_json"` / `"invalid_response"` (code `1`, e.g., truncated `201` response or missing `id`), append `; check 'atlctl jira worklog list <KEY>' before retrying to avoid duplicate worklogs` to the error hint (preserving any existing hint instead of using `withHint` which skips non-empty hints).
10. **Clearing visibility on `edit`:** Not adding a separate `--clear-visibility` flag in v1; omitting `--visibility` preserves existing visibility, passing `--visibility role:NAME|group:NAME` replaces it, and passing `--visibility ""` explicitly is rejected with exit `2`.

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
  - unexported `startedAt time.Time`, `startedOK bool`, exposed read-only via `func (w Worklog) StartedTime() (time.Time, bool)`.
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
- Input, option, and estimate types (`internal/jira/worklog.go`):
  - `WorklogOp` (`WorklogOpAdd`, `WorklogOpEdit`, `WorklogOpDelete`)
  - `AdjustEstimate`:
    - `Mode string` (`"auto"`, `"leave"`, `"new"`, `"manual"`)
    - `NewEstimate string` (canonical duration string for `new`)
    - `NewEstimateParsed *ParsedDuration` (optional parsed duration for preview math)
    - `ReduceBy string` (canonical duration string for `add` + `manual`)
    - `ReduceByParsed *ParsedDuration`
    - `IncreaseBy string` (canonical duration string for `delete` + `manual`)
    - `IncreaseByParsed *ParsedDuration`
  - `ParsedDuration`:
    - `Raw string` (canonical space-separated lowercase tokens, e.g. `"1h 30m"`)
    - `Seconds int64`
    - `KnownSeconds bool`
  - `EstimatePreview`:
    - `BeforeDisplay string`
    - `AfterDisplay string`
    - `BeforeSeconds *int64` (`nil` if unset)
    - `AfterSeconds *int64` (`nil` if server-calculated or unset)
    - `Unchanged bool`
    - `ServerCalculated bool`
  - `WorklogListOptions`:
    - `Authors []string`
    - `Since *TimeBound`
    - `Until *TimeBound`
  - `AddWorklogInput`:
    - `TimeSpent string`
    - `Started time.Time`
    - `Comment string`
    - `HasComment bool` (or `Comment *string`; omits `"comment"` when unset)
    - `Visibility *Visibility`
    - `Adjust AdjustEstimate`
  - `EditWorklogInput`:
    - `TimeSpent *string` (`nil` = unchanged/omitted)
    - `Started *time.Time` (`nil` = unchanged/omitted)
    - `Comment *string` (`nil` = unchanged/omitted; pointer to `""` = send `"comment": ""` to clear comment)
    - `Visibility *Visibility` (effective visibility: always sent when non-nil)
    - `Adjust AdjustEstimate`
  - `DeleteWorklogInput`:
    - `Adjust AdjustEstimate`

#### Duration, ID, and Timestamp Helpers (`internal/jira/worklog.go`)
- `ValidateWorklogID(raw string) (string, error)`:
  - Trims whitespace and requires `^[0-9]+$`; otherwise returns `output.NewError(output.ExitUsage, "invalid_worklog_id", ...)`. Called in both `internal/cli` (0 HTTP) and `internal/jira` (`GetWorklog`, `EditWorklog`, `DeleteWorklog`).
- `ParseWorklogDuration(raw string, cfg *TimeTrackingConfig, allowZero bool) (ParsedDuration, error)`:
  - Splits `raw` on ASCII whitespace into tokens; requires at least one token.
  - Each token must match strict ASCII integer syntax `^[0-9]+[wdhmWDHM]$` (no decimals, no `+`/`-`, no `_`, no scientific notation). If a token looks decimal (`^[0-9]+[.,][0-9]+[wdhmWDHM]$`), return exit `2` (`invalid_duration`) with hint `use integer units, e.g. 1h 30m instead of 1.5h`.
  - Rejects duplicate units (e.g., `1h 2h`) with exit `2` (`invalid_duration`).
  - Rejects unitless bare numbers (`30`, `0`) with exit `2` (`invalid_duration`) and hint `specify units such as 30m, 1h 30m, or 1d`.
  - Canonicalizes `Raw` as single-space-separated lowercase tokens (e.g., `"1h 30m"`).
  - Computes `Seconds` with overflow-safe `int64` multiplication/addition (rejecting overflow with exit `2`, `invalid_duration`):
    - Exact (`KnownSeconds = true`) when only `h`/`m` are present.
    - When `d`/`w` are present: exact if `cfg != nil && cfg.WorkingHoursPerDay > 0` (and `cfg.WorkingDaysPerWeek > 0` for `w`), validating finite non-overflowing seconds (`workingHoursPerDay * 3600` whole-second/minute-safe conversion); otherwise `KnownSeconds = false` (still validates syntax and ensures at least one positive token when `!allowZero`).
  - Bounds check: when `KnownSeconds == true`, requires `Seconds >= 60` if `!allowZero`, or `Seconds >= 0` if `allowZero`.
  - Domain error strings never mention CLI flag names (`--time`, `--new-estimate`, etc.).
- `FormatDurationHM(seconds int64) string`: formats non-negative seconds as `"Xh Ym"` / `"Xh"` / `"Ym"` / `"0m"`, preserving any positive sub-minute remainder (`45s`, `1m 30s`) so legacy/API non-zero durations never render as `"0m"`.
- `FormatDurationWithConfig(seconds int64, cfg *TimeTrackingConfig) string`: formats non-negative seconds using `w`/`d`/`h`/`m` (preserving any sub-minute `s` remainder) when `cfg` has valid positive `WorkingHoursPerDay` and `WorkingDaysPerWeek`, otherwise delegates to `FormatDurationHM`.
- `ParseWorklogStarted(raw string, loc *time.Location) (time.Time, error)`:
  - Rejects empty input and date-only `YYYY-MM-DD` with exit `2` (`invalid_started`) and hint `include both date and time, e.g. 2026-12-24 10:00 or 2026-12-24T10:00:00+03:00`.
  - Rejects wall-clock timestamps with fractional seconds and no explicit offset (matching `ParseTimeBound` in `history_time.go:73`).
  - Accepts wall-clock layouts (`2006-01-02 15:04`, `2006-01-02T15:04`, `2006-01-02 15:04:05`, `2006-01-02T15:04:05`) interpreted in `loc` (default `time.Local`), and explicit-offset layouts (`2006-01-02T15:04Z07:00`, `2006-01-02 15:04Z07:00`, `2006-01-02T15:04-0700`, `2006-01-02 15:04-0700`, plus seconds and fractional seconds `time.RFC3339` / `time.RFC3339Nano` / Jira's `-0700`). Rejects invalid numeric offsets (hours > 23 or minutes > 59). Domain error strings never mention `--started`.
- `FormatJiraStarted(t time.Time) string`:
  - Formats `t` strictly as `2006-01-02T15:04:05.000-0700` (Go's `-0700` formats UTC as `+0000`, never `Z`, never colon).

#### Remaining Estimate Calculation (`EstimatePreview`)
Pure function `ComputeRemainingEstimate(op WorklogOp, current TimeTracking, adjust AdjustEstimate, oldSpentSec int64, newSpent *ParsedDuration, cfg *TimeTrackingConfig) EstimatePreview`:
- Consistent formatting: when `current.RemainingEstimateSeconds != nil`, format **both** `BeforeDisplay` and computed `AfterDisplay` with the same formatter (`FormatDurationWithConfig` when `cfg != nil`, else `FormatDurationHM`) so previews never mix formats like `13.5h -> 1d 4h`. When `current.RemainingEstimateSeconds == nil`, `BeforeDisplay` is `"—"` (and `BeforeSeconds` is `nil`).
- Base value for arithmetic when `current.RemainingEstimateSeconds == nil`: `0` (matching Jira DC `auto` and `manual` behavior).
- Modes:
  - `leave`: `AfterDisplay = BeforeDisplay`, `AfterSeconds = BeforeSeconds`, `Unchanged = true`.
  - `new`: if `adjust.NewEstimateParsed != nil && adjust.NewEstimateParsed.KnownSeconds` → format `AfterSeconds = &sec` via same formatter; else `AfterDisplay = adjust.NewEstimate`, `AfterSeconds = nil`.
  - `manual` on `add` (`reduceBy`): if `adjust.ReduceByParsed != nil && adjust.ReduceByParsed.KnownSeconds` → `after = max(0, base - reduceSec)`, formatted; else `AfterDisplay = "server-calculated"`, `ServerCalculated = true`.
  - `manual` on `delete` (`increaseBy`): if `adjust.IncreaseByParsed != nil && adjust.IncreaseByParsed.KnownSeconds` → `after = base + increaseSec`, formatted; else `AfterDisplay = "server-calculated"`, `ServerCalculated = true`.
  - `auto`:
    - On `add`: if `newSpent != nil && newSpent.KnownSeconds` → `after = max(0, base - newSpent.Seconds)` (`— -> 0m` when `rem == nil`); else `AfterDisplay = "server-calculated"`, `ServerCalculated = true`.
    - On `edit`: if `newSpent == nil` (time not changed; caller uses `leave` unless `--adjust-estimate auto` was explicit) → `after = base` (`Unchanged = current.RemainingEstimateSeconds != nil`); else if `newSpent.KnownSeconds` → `after = max(0, base - (newSpent.Seconds - oldSpentSec))`; else `AfterDisplay = "server-calculated"`, `ServerCalculated = true`.
    - On `delete`: `after = base + oldSpentSec` (`— -> <oldSpent>` when `rem == nil`).

#### Duplicate Detection (`FindDuplicateWorklogs`)
- Given `existing []Worklog`, current user `me *User`, target `started time.Time`, and `dur ParsedDuration`:
  - Matches entries where:
    1. Entry author matches `me` (case-insensitive username or user key match, same rule as `CheckOwner`).
    2. Entry `startedOK` is true, and when converted to `started.Location()`, has the same `(Year, Month, Day)` as `started`.
    3. Duration matches: if `dur.KnownSeconds` → `wl.TimeSpentSeconds == dur.Seconds`; otherwise case-insensitive canonicalized `wl.TimeSpent == dur.Raw`.
  - Returns matching `[]Worklog` (in chronological order).

#### Client Methods (`internal/jira/worklog.go`)
- `GetIssueTimeTracking(ctx, key) (summary string, tt TimeTracking, err error)` — `GET /rest/api/2/issue/{key}?fields=summary,timetracking`.
- `GetTimeTrackingConfig(ctx) (*TimeTrackingConfig, error)` — `GET /rest/api/2/configuration`.
- `GetWorklogs(ctx, key, opts WorklogListOptions) (*WorklogsResult, error)` — fetches summary/timetracking + `GET /rest/api/2/issue/{key}/worklog`, stable-sorts oldest-first by `startedAt` (when all parse), filters by `Authors` (reusing `normalizeAuthors`/`authorMatchesAny`) and `Since`/`Until` (reusing `TimeBound.AllowsSince`/`AllowsUntil` against `startedAt`), computes `ShownSeconds`/`ShownFormatted` and `Diagnostics`.
- `GetWorklog(ctx, key, worklogID) (*Worklog, error)` — validates `worklogID`, calls `GET /rest/api/2/issue/{key}/worklog/{id}`.
- `AddWorklog(ctx, key, AddWorklogInput) (*Worklog, error)` — `POST /rest/api/2/issue/{key}/worklog?...`, validates returned `id` is non-empty (`invalid_response` otherwise).
- `EditWorklog(ctx, key, worklogID, EditWorklogInput) (*Worklog, error)` — validates `worklogID`, rejects `Adjust.Mode == "manual"`, calls `PUT /rest/api/2/issue/{key}/worklog/{id}?...`, validates returned `id` is non-empty (`invalid_response` otherwise).
- `DeleteWorklog(ctx, key, worklogID, DeleteWorklogInput) error` — validates `worklogID`, calls `DELETE /rest/api/2/issue/{key}/worklog/{id}?...`, verifies HTTP `204 No Content`.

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

- Add `Now func() time.Time` to `cli.Runtime` (`nil` defaults to `time.Now`). Derive wall-clock `--started` timezone and defaulted "now" (truncated to `time.Second`) from `Now()` / `Now().Location()` so tests are independent of host `TZ`.
- Register `worklogCmd` under `newJiraCmd` in `internal/cli/jira.go` (and update `newJiraCmd`'s `Short`/`Long` help text to mention worklogs) with subcommands:
  - `list TARGET [--author USER]... [--since DATE] [--until DATE] [--reverse]`
  - `add TARGET --time DURATION [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--reduce-by DURATION]`
  - `edit TARGET WORKLOG_ID [--time DURATION] [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new] [--new-estimate DURATION]`
  - `delete TARGET WORKLOG_ID [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--increase-by DURATION]`
- Add `"atlctl jira worklog list": true` to `outputFlagSupportedCommands` in `internal/cli/root.go`.

#### Pre-Flight Validation & Execution Order
- **`list` (0 HTTP on usage errors):**
  1. Validate `--author` (if changed and all blank → exit `2`, `empty_author_filter`), `--since`/`--until` via `jira.ParseTimeBound` (exit `2`, `invalid_time`, `historyTimeBoundHint`), `jira.TimeRangeEmpty` (exit `2`, `invalid_time_range`), and `profile.ParseJiraTarget` — matching `internal/cli/jira_history.go:46-81`.
  2. `resolveJira` → `jc.GetWorklogs(...)`.
  3. Apply `--reverse` (`slices.Reverse(res.Worklogs)`).
  4. Emit stderr warnings (`a.rt.Err`) for `Truncated`, `UnparsedDates`, and `UnmatchedAuthors` (only when `Fetched > 0`, matching `historyWarnings`).
- **`add` / `edit` / `delete` (strict 0-HTTP invariants):**
  1. Local validation (0 HTTP):
     - `ValidateWorklogID` on `edit`/`delete`.
     - Flag presence & conflicts: `--time` required on `add`; at least one of `--time`/`--started`/`--comment`/`--comment-file`/`--visibility` required on `edit` (exit `2`, `no_changes`); `--comment` and `--comment-file` mutually exclusive; if `--visibility` flag is `Changed` with blank value → exit `2` (`invalid_visibility`).
     - Strict estimate flag pairing: `--adjust-estimate` in allowed set (`auto|leave|new|manual` for `add`/`delete`, `auto|leave|new` for `edit` — `manual` exits `2`, `invalid_adjust_estimate`); `--new-estimate` required iff explicit `--adjust-estimate new`; `--reduce-by` (`add`) / `--increase-by` (`delete`) required iff explicit `--adjust-estimate manual`.
     - Parse duration syntax locally with `cfg = nil` (`ParseWorklogDuration(raw, nil, allowZero)`), parse `--started` via `ParseWorklogStarted(raw, now.Location())`, parse `--visibility`, and `profile.ParseJiraTarget`.
  2. `resolveJira` → `safety.CheckReadOnly` (0 HTTP requests on `read_only`, exit `5`).
  3. `GetTimeTrackingConfig` (propagate `ctx.Err()`, `timeout`, `network_error`, `unauthorized`, `auth_login_redirect`; degrade to `cfg = nil` on non-auth HTTP `403`/`404`/`5xx` or malformed JSON; if `cfg != nil && !cfg.Enabled` → exit `1`, `time_tracking_disabled`). Re-evaluate `ParseWorklogDuration(raw, cfg, allowZero)` so `d`/`w` seconds are resolved (catching overflow or sub-minute edge cases before preview).
  4. Resource reads & guards:
     - `add`: fetch summary/timetracking and check duplicates via `GetWorklogs` (reusing its `Summary` and `TimeTracking`, never calling `GetIssueTimeTracking` separately) + `Myself` (with `withAuthHint`) in **both** preview (`!Yes`) and `--yes` modes:
       - Propagate `ctx.Err()`, `timeout`, `network_error`, `unauthorized`, and `auth_login_redirect` immediately (never swallow dead network or rejected tokens).
       - If reading `worklog` or `myself` fails with a non-auth/non-network HTTP error (e.g. `403`/`5xx`), fall back to `GetIssueTimeTracking` for summary/timetracking if needed, do not block `add`, and record warning `duplicate check skipped: <reason>`. If `GetWorklogs` succeeds with `Truncated == true`, still check returned entries and record warning `duplicate check incomplete: Jira returned <fetched> of <total> worklogs`.
       - Emit any duplicate/degradation warnings in `Preview.Warnings` when `!Yes`, and print them to `a.rt.Err` (`warning: ...`) before sending `POST` when `Yes` (non-blocking).
     - `edit` / `delete`: `GetIssueTimeTracking` + `GetWorklog` (replace 404 with `worklog <ID> not found on <KEY>` + hint `list worklogs with 'atlctl jira worklog list <KEY>'`) + `Myself` (with `withAuthHint`) → `safety.CheckOwnerAction("edit"|"delete", ...)` (exit `5` BEFORE any no-op check!).
  5. `edit` field comparison & no-op check:
     - `--time` changed iff `parsedTime.KnownSeconds && parsedTime.Seconds != existing.TimeSpentSeconds` OR (`!parsedTime.KnownSeconds && !strings.EqualFold(parsedTime.Raw, normalizeSpaces(existing.TimeSpent))`).
     - `--started` changed iff `!existingOK || !parsedStarted.Truncate(time.Second).Equal(existingTime.Truncate(time.Second))`.
     - `--comment`/`--comment-file` changed iff `strings.TrimSuffix(newComment, "\n") != strings.TrimSuffix(strings.ReplaceAll(existing.Comment, "\r\n", "\n"), "\n")` (same rule as `jira comment edit`).
     - `--visibility` changed iff `existing.Visibility == nil || !strings.EqualFold(existing.Visibility.Type, parsedVis.Type) || existing.Visibility.Value != parsedVis.Value`.
     - If no worklog field changed: if `--adjust-estimate new` was passed → exit `2` (`no_changes`, with hint); else emit `No changes` (`exit 0`, `journal: false`).
     - Effective `PUT` visibility: `effectiveVis = parsedVis` if `--visibility` was passed, else `existing.Visibility`; always sent in `PUT` when `effectiveVis != nil`.
     - Effective `PUT` `adjustEstimate`: if `--time` did not change and `--adjust-estimate` was not explicitly passed → send `"leave"`.
  6. `safety.ExecuteWrite` (`WriteRequest.Target`: `target.Key` on `add`, `target.Key + "/" + worklogID` on `edit`/`delete`).

#### Text & JSON Contracts (`schema_version: 1`)
- **`list` text:**
  - Header `[<profile> · <host>]`
  - `<KEY>: <summary>` (both sanitized with `output.OneLine(..., 0)`)
  - Table `ID | STARTED | AUTHOR | SPENT | COMMENT` (comment via `output.OneLine(c, 80)`, empty → `—`; author via `formatHistoryAuthor`-style helper with `(inactive)` suffix).
  - Empty cases mirror `jira issue history` (`<KEY>: no worklogs` or `no worklogs match the filters`).
  - Footer: `shown <M> of <N> worklogs (total shown: <shown_formatted>)`
  - Time tracking line (always printed, including on 0 worklogs / 0 matches; untrusted Jira strings sanitized with `output.OneLine(..., 0)`): `Time tracking: Original: <orig> | Logged: <logged> | Remaining: <rem>` (`—` for unset components).
- **`list` JSON:** `WorklogsResult` inside `schema_version: 1` envelope (`worklogs` always `[]`).
- **Preview text (exit `10`):**
  - Rendered via `output.RenderPreviewText`.
  - Shows operation (`add worklog to KEY (summary)`, `edit worklog ID on KEY (summary)`, `delete worklog ID on KEY (summary)`), time spent (`old -> new` on edit), started timestamp with timezone offset (on `add` without `--started`: `<ts> (now; re-evaluated on --yes — pin with --started "<ts>")`), visibility (when set or `(kept)`), `Remaining estimate: <before> -> <after> (adjust: <mode>)` (or `<before> (unchanged, adjust: <mode>)`), quoted comment (`formatQuotedBody` on `add`/`delete`) or unified diff (`safety.UnifiedDiff` on `edit`), and `Warnings:` (wiki markup traps + duplicate warnings).
- **Preview JSON (`PreviewData`, exit `10`):**
  - `target`: `{"issue", "summary"}` on `add`; `{"issue", "summary", "worklog_id", "author"}` on `edit`/`delete`.
  - `changes`:
    - `add`: `time_spent`, `time_spent_seconds` (`*int64`, `null` if unknown), `started` (RFC 3339), `started_defaulted` (`bool`), `adjust_estimate`, `new_estimate` (omitempty), `reduce_by` (omitempty), `remaining_before`, `remaining_before_seconds` (`*int64`), `remaining_after`, `remaining_after_seconds` (`*int64`), optional `visibility`, optional `comment` / `comment_lines`.
    - `edit`: `updated_fields`, `adjust_estimate`, `new_estimate` (omitempty), `remaining_before`, `remaining_before_seconds`, `remaining_after`, `remaining_after_seconds`, optional `time_spent_before`/`time_spent_after`, `started_before`/`started_after`, `visibility` (or `visibility_before`/`visibility_after`), optional `diff`/`added_lines`/`removed_lines`.
    - `delete`: `time_spent`, `time_spent_seconds`, `started`, `adjust_estimate`, `new_estimate` (omitempty), `increase_by` (omitempty), `remaining_before`, `remaining_before_seconds`, `remaining_after`, `remaining_after_seconds`, optional `visibility`, optional `comment`.
  - `warnings`: `[]string` (always `[]`, never `null`).
- **No-op `edit` output (exit `0`):**
  - Text: header + `No changes: worklog <ID> on <KEY> already has these values\n`.
  - JSON (`WriteResult`): `operation`, `target`, `result: {"changed": false, "id": worklogID, "issue": target.Key}`, `journal: false`.
- **Executed `--yes` output (exit `0`, never includes comment text in `result`):**
  - `add`:
    - Text: header, `Added worklog <ID> to <KEY> (<timeSpent>, started <formatted>)`, `URL: <base>/browse/<KEY>`.
    - JSON `result`: `{"id", "issue", "url", "started", "time_spent", "time_spent_seconds", "adjust_estimate"}`.
  - `edit`:
    - Text: header, `Updated worklog <ID> on <KEY> (<updated_fields>)`, `URL: <base>/browse/<KEY>`.
    - JSON `result`: `{"id", "issue", "url", "started", "time_spent", "time_spent_seconds", "updated_fields", "adjust_estimate"}`.
  - `delete`:
    - Text: header, `Deleted worklog <ID> from <KEY>`.
    - JSON `result`: `{"deleted": true, "issue": target.Key, "worklog_id": worklogID, "adjust_estimate": adjustMode}`.
- **Audit `journal.jsonl` details (NEVER include comment text or tokens):**
  - `jira worklog add`: `worklog_id`, `time_spent`, `time_spent_seconds`, `started`, `adjust_estimate`, plus `new_estimate` / `reduce_by` / `visibility` when set.
  - `jira worklog edit`: `worklog_id`, `updated_fields`, `adjust_estimate`, plus `time_spent` / `time_spent_seconds` / `new_estimate` / `visibility` when applicable.
  - `jira worklog delete`: `worklog_id`, `time_spent`, `time_spent_seconds`, `adjust_estimate`, plus `new_estimate` / `increase_by` when set.

### 6.4 Documentation, Skills, and Tests
- `README.md`: add `jira worklog list` to Read & metadata, `jira worklog add|edit|delete` to Write, and update line 15 (`restricts deletions to your own objects` → `restricts worklog edits and object deletions to your own objects`).
- `CHANGELOG.md`: add concise bullet under `## [Unreleased]`.
- `skills/cli/SKILL.md`: mention worklogs / logging time in frontmatter `description`, add `jira worklog list` to Read with explicit line `"Logging or inspecting worklogs / spent time → jira worklog, never a browser"`, add `jira worklog add|edit|delete` to Write.
- `skills/cli/references/jira.md`: add Worklogs section (recipes, `adjustEstimate` modes, strict integer duration & `--started` rules, pinning `--started` across delayed confirmations, timezone difference between wall-clock `--started`/duplicate day in local TZ vs `list --since/--until` in server offset, and hidden *Log Work* field caveat).
- `skills/cli/references/output.md`: add `jira worklog list` under `-o FILE` and document its `--json` shape.
- `skills/cli/references/safety.md`: add `jira worklog list` to all four host allow-lists (Claude Code, Antigravity, Codex, OpenCode v2) AND to both `-o FILE` prefix-rule warning notes (Antigravity and Codex); add `jira worklog add|edit|delete` to Codex `prompt` rules; update "Own-object deletes" note to include own-object worklog edits and deletions.
- `internal/cli/jira.go`: update `newJiraCmd` `Short` and `Long` help strings to mention worklogs.
- Tests:
  - `internal/safety/gate_test.go`: `CheckOwnerAction` tests (`edit` and `delete`).
  - `internal/jira/worklog_test.go`: `ValidateWorklogID` (rejects `""`, `".."`, `"."`, `"12a"`, accepts `"10001"`), integer-only duration parsing/formatting (rejects decimals, duplicate units, bare numbers, `+`/`_`/`1e2`, `int64` overflow; allows `0m` when `allowZero`; sub-minute legacy display), `started` parsing & `+0000`/offset wire formatting (rejects date-only and wall-clock fractional seconds; no CLI flag names in errors), estimate calculations across all ops & modes (`nil -> 0m` under `auto`, consistent before/after formatting), duplicate detection, HTTP mocks for `GetWorklogs` (filters, sorting, truncation, unparseable dates), `GetWorklog`, `GetTimeTrackingConfig`, `AddWorklog`, `EditWorklog` (rejects `manual`, preserves `visibility` when unchanged), `DeleteWorklog`.
  - `internal/cli/jira_worklog_test.go`: full CLI coverage using deterministic `Runtime.Now` for `list` (text, sanitization, empty, filtered, warnings, `--reverse`, `--json`, `-o FILE`, 0-HTTP filter errors), `add`, `edit`, `delete` (preview exit `10`, `--yes` exit `0` text & JSON schemas, `read_only` exit `5` with 0 HTTP calls, ownership exit `5` before no-op, no-op edit exit `0` vs explicit `--adjust-estimate new` exit `2`, non-time `edit` sending `adjustEstimate=leave`, wrong-issue 404 message, duplicate warning on preview and `stderr` warning on `--yes`, duplicate-check degradation on truncated/non-auth failure vs propagation on auth/network failure, wiki warnings, `POST` exit-7 & `invalid_json`/`invalid_response` retry hint, `timeTrackingEnabled: false`, `/configuration` selective degradation vs auth/network propagation, `--visibility ""` exit `2`, usage errors exit `2` with 0 HTTP calls).
  - `internal/cli/jira_write_test.go`: extend `TestNoMutationSentWithoutYesAcrossAllJiraWrites` and `TestJiraAllTenWriteCommandsReadOnlyNoRequests` to cover `worklog add|edit|delete`.
  - `internal/cli/canary_test.go` & `internal/cli/read_test.go`: add synthetic `/rest/api/2/issue/PROJ-123/worklog` route to `setupStage1TestEnv`; add `jira worklog list` to Stage 1 read canary (asserting exit `0` and table output) AND to the HTTP 400–500 error-status loop; add `jira worklog add|edit|delete` (success + HTTP 400/500 failure) to Stage 2 write/journal canary verifying zero PAT or worklog comment leakage.

## 7. Left to the Builder
- Exact file splitting inside `internal/jira/` (single `worklog.go` vs splitting duration/time helpers into `worklog_time.go`) as long as package boundaries hold.
- Exact wording of CLI `--help` examples and non-contractual text labels, keeping existing `atlctl` style.
- Exact order of helper test fixtures in `testdata/jira/` (strictly synthetic).
