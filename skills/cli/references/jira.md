# Jira Data Center Commands

All Jira text (descriptions and comments) is returned and sent as **raw Jira wiki markup** — no Markdown conversion.

## Supported Targets

- Issue key: `PROJ-123` (case-insensitive)
- Browse URL: `<base>/browse/PROJ-123` (query/fragment ignored)
- Project URL: `<base>/projects/P/issues/PROJ-123`
- REST URL: `<base>/rest/api/2/issue/PROJ-123`

## Reading Issues & Metadata

```bash
atlctl jira issue get PROJ-123
atlctl jira issue get PROJ-123 --comments all
atlctl jira issue get PROJ-123 --comments 0
atlctl jira issue get PROJ-123 --fields "Epic Link,customfield_10100"
atlctl jira issue get PROJ-123 --all-fields
atlctl jira issue get PROJ-123 --json
atlctl jira issue get PROJ-123 -o /tmp/issue.txt

atlctl jira comment get PROJ-123 20001 --rendered
atlctl jira issue transitions PROJ-123
atlctl jira project meta PROJ
atlctl jira project meta PROJ --type Bug
atlctl jira project components PROJ
atlctl jira field search "epic" --custom
atlctl jira field options "Environment Type" --project PROJ --type Bug
atlctl jira field options customfield_10200 --issue PROJ-123
atlctl jira link types
atlctl jira user search petrov --project PROJ
atlctl jira user search petrov --issue PROJ-123
```

Notes:
- `jira user search` always uses Data Center `username=` (never cloud `query=`).
- `jira issue transitions` and `jira project meta --type` cap printed allowed values at 20 (`…`) in text mode; `--json` returns the complete list.
- `jira field search` places exact matches first; confirm the exact field name or ID before passing `--field`.
- `jira issue get --all-fields` without `--fields` prints each custom field value on one line in text mode, cut at 120 characters with `…`, and adds a hint line when any value was cut; use `--fields NAME|ID` or `--json` for full values.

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
- `--field` takes a field name or ID (repeat it or separate with commas; pass a name that itself contains a comma, such as `Progress, %`, as its own `--field` value). Unknown names are not an error: history keeps deleted fields and old names. Some system fields appear in history under their own labels: `Fix Version` (`fixVersions`), `Version` (`versions`), `Component` (`components`), `Link` (`issuelinks`), `Key` (`issuekey`), `WorklogId` and `WorklogTimeSpent` (both `worklog`). The label selects only its own entries; the field ID or current name selects all labels of that field (`--field worklog` returns both worklog labels). Pseudo-fields without a Jira field (`Workflow`, `RemoteIssueLink`, `ProjectImport`, `Epic Child`) are matched by name. If a current custom field is named `Workflow`, `RemoteIssueLink` or `ProjectImport`, `--field` with that name returns the entries of both and warns; pass the custom field's ID to get only it.
- `--since`/`--until` accept `YYYY-MM-DD`, `YYYY-MM-DD HH:MM[:SS]` (compared as displayed, in the server's offset) or a timestamp with an offset (`2026-12-01T10:00:00+03:00`, or the `2026-11-28 10:05+03:00` form atlctl prints). Both bounds are inclusive at the given precision.
- `--author` matches a username, user key, or exact display name; repeat the flag for several authors.

Limits (read the warnings on stderr):
- History records only changes made through Jira events. Computed or scripted fields and values written around events never appear, so the current value may differ from the last entry.
- Values set when the issue was created have no entries. A field with a value but no entries was most likely set at creation (see `created` in `jira issue get`).
- Jira Data Center stores field names, not IDs: older entries of a renamed custom field use its old name. When `--field` targets a custom field, atlctl prints a `hint:` with custom field names from the history that are not current fields; add the old name to `--field`. If that old name is also the name of a current field, `--field` with the name returns the entries of both and warns; pass the field ID to get only the current field.
- When several fields share a name, history cannot tell them apart: with `--field`, atlctl warns about such names and keeps all their entries. `field_id` in `--json` is resolved by atlctl and is empty when it cannot be determined (shared names, old or deleted fields, pseudo-fields).

## Worklogs (`jira worklog`)

Use `jira worklog` for inspecting and logging spent time on a Jira issue. Never open a browser for worklogs.

```bash
# List worklogs (oldest first; --reverse puts newest first)
atlctl jira worklog list PROJ-123
atlctl jira worklog list PROJ-123 --author ipetrov --since 2026-12-01 --until 2026-12-31
atlctl jira worklog list PROJ-123 --reverse --json
atlctl jira worklog list PROJ-123 -o /tmp/worklogs.txt

# Add a worklog (preview first -> exit 10, then re-run with --yes after user confirmation)
atlctl jira worklog add PROJ-123 --time 30m --comment 'Investigated upload timeout.'
atlctl jira worklog add PROJ-123 --time '1h 30m' --started '2026-12-24 10:00' --adjust-estimate leave --yes
atlctl jira worklog add PROJ-123 --time 2h --adjust-estimate new --new-estimate 0m --yes
atlctl jira worklog add PROJ-123 --time 1h --adjust-estimate manual --reduce-by 30m --visibility role:Developers --yes

# Edit your own worklog (at least one of --time, --started, --comment/--comment-file, --visibility)
atlctl jira worklog edit PROJ-123 10421 --time '1h 30m' --comment 'Updated root-cause note.'
atlctl jira worklog edit PROJ-123 10421 --comment '' --yes   # clears comment; leaves remaining estimate untouched
atlctl jira worklog edit PROJ-123 10421 --time 2h --adjust-estimate new --new-estimate 1h --yes

# Delete your own worklog
atlctl jira worklog delete PROJ-123 10421
atlctl jira worklog delete PROJ-123 10421 --adjust-estimate manual --increase-by 30m --yes
```

Rules and caveats:
- **Duration syntax (strict integer tokens):** `--time`, `--new-estimate`, `--reduce-by`, and `--increase-by` accept only whitespace-separated integer tokens with unique units `w`, `d`, `h`, `m` (for example `30m`, `'1h 30m'`, `1d`). Decimal durations (`1.5h`) and unitless bare numbers (`30`, `0`) are rejected with exit code `2` (avoids Jira Data Center locale-dependent decimal-separator bugs and default-unit surprises — write `'1h 30m'` instead of `1.5h`). `--time`, `--reduce-by`, and `--increase-by` require at least `1m`; `--new-estimate` allows zero with an explicit unit (`0m`, `0h`, `0d`, `0w`). `atlctl` sends your validated duration string directly to Jira and calibrates preview remaining-estimate math against `/rest/api/2/configuration`.
- **Remaining estimate (`--adjust-estimate`):**
  - `auto` (default): Jira reduces remaining estimate on `add`, adjusts by delta on `edit` when `--time` changes, or increases it on `delete` (on unestimated issues, `auto` sets remaining estimate from `—` to `0m` on `add` and to the deleted duration on `delete`). On `edit` when `--time` is unchanged and `--adjust-estimate` is omitted, `atlctl` sends `adjustEstimate=leave` so remaining estimate stays untouched.
  - `leave`: keeps remaining estimate unchanged.
  - `new`: requires explicit `--adjust-estimate new --new-estimate DURATION` (allows `0m`).
  - `manual`: requires explicit `--adjust-estimate manual --reduce-by DURATION` on `add`, or `--adjust-estimate manual --increase-by DURATION` on `delete`. **`manual` is not supported on `edit`** (rejected with exit code `2`). Passing `--new-estimate`, `--reduce-by`, or `--increase-by` without the matching `--adjust-estimate` mode exits `2`.
- **`--started` rules:** Optional on `add` (defaults to "now" in the local timezone; preview shows the timestamp with offset and notes that `--yes` re-evaluates "now" — pin it with `--started "<timestamp>"` when confirmation is delayed so the logged timestamp matches the approved preview). Whenever `--started` is passed on `add` or `edit`, **both date and time are required** (for example `'2026-12-24 10:00'` or `'2026-12-24T10:00:00+03:00'`); date-only `YYYY-MM-DD` is rejected with exit code `2`.
- **Timezones:** Wall-clock `--started` values (without an explicit offset) use the **local timezone**. The same-day duplicate check on `add` compares calendar days in the timezone of `--started`: the local timezone when `--started` is omitted or has no offset, otherwise the offset it carries. When you pass an offset, pass the user's own one rather than a UTC `Z` timestamp, or an entry logged on the same local day can be missed. In contrast, `jira worklog list --since`/`--until` values without an explicit offset use each worklog record's **server offset** (same as `jira issue history`).
- **Ownership, visibility, and comments:** `edit` and `delete` enforce `author == authenticated user` (exit `5` otherwise; use the web UI for other users' entries). `--visibility role:NAME|group:NAME` restricts visibility; omitting `--visibility` on `edit` preserves existing visibility, and passing `--visibility ""` is rejected with exit `2`. Worklog comments use Jira wiki markup (`--comment` or `--comment-file`, `-` for stdin) and are checked for wiki markup traps in preview.
- **Duplicate protection & retry safety:** `add` warns (non-blocking, in preview `Warnings` and on `stderr` before `POST` on `--yes`) if you already logged the same duration on the same issue and calendar day. Never blindly retry `add` after a network/timeout or response-parse error — check `atlctl jira worklog list KEY` first to avoid double-logging.
- **Hidden *Log Work* field caveat:** If the *Log Work* field is hidden for a project in Jira, `GET /rest/api/2/issue/{key}/worklog` returns HTTP `200` with an empty list (`worklogs: []`), so an empty `list` output does not prove no time was logged.

## Searching with JQL

`atlctl jira search` calls Data Center `POST /rest/api/2/search` with `validateQuery: true`.

```bash
atlctl jira search 'project = PROJ AND status != Done ORDER BY updated DESC'
atlctl jira search 'assignee = currentUser()' --limit 100 --start 0 --fields "Epic Link"
atlctl jira search 'text ~ "timeout"' --json
```

Default `--limit` is `50`, maximum `1000`.

## Attachments (Read & Write)

```bash
atlctl jira attachment list PROJ-123
atlctl jira attachment download PROJ-123
atlctl jira attachment download PROJ-123 --only image/,.log
atlctl jira attachment download PROJ-123 10501 "screen 1.jpg" --dir ./tmp/att
atlctl jira attachment download PROJ-123 --force

# Upload (preview first, then add --yes)
atlctl jira attachment upload PROJ-123 screenshot.png
atlctl jira attachment upload PROJ-123 screenshot.png --yes
atlctl jira attachment upload PROJ-123 ./out.log --name debug.log

# Delete your own attachment (preview lists !name / [^name] mentions in description & comments)
atlctl jira attachment delete PROJ-123 10500
atlctl jira attachment delete PROJ-123 10500 --yes
```

Files download straight to `<git-root>/docs/jira-attachments/<KEY>/` (or `<cwd>/docs/jira-attachments/<KEY>/` outside git). Only the metadata table and paths enter stdout; file contents are never printed. Always tell the user the directory where files were written.

## Writing Comments, Issues, Transitions, and Links

Always run write commands **without `--yes`** first (exit code `10`), review the preview and any Markdown trap warnings with the user, and re-run the exact same command with `--yes` only after approval.

Text flags (`--body` / `--body-file`, `--description` / `--description-file`, `--comment` / `--comment-file`) accept `-` to read from stdin and normalize CRLF to LF.

```bash
# Comments
atlctl jira comment add PROJ-123 --body 'Fixed in commit abc123.' --visibility role:Developers
atlctl jira comment add PROJ-123 --body-file note.wiki --yes
atlctl jira comment edit PROJ-123 20001 --body-file updated.wiki --yes
atlctl jira comment delete PROJ-123 20001 --yes

# Issues
atlctl jira issue create --project PROJ --type Bug --summary 'Upload fails on spaces' \
  --description-file desc.wiki --priority Major --assignee ipetrov \
  --components backend --labels upload,urgent --field 'Epic Link=PROJ-50'
atlctl jira issue update PROJ-123 --summary 'New summary' --add-label verified --remove-label wip
atlctl jira issue update PROJ-123 --field 'Severity=High' --fields-json extra.json --yes
atlctl jira issue transition PROJ-123 'Resolve Issue' --resolution Fixed --comment 'Deployed.' --yes
atlctl jira issue delete PROJ-123 --yes              # requires creator=you, DELETE_ISSUES, and no subtasks (or --with-subtasks when all subtasks are also created by you)

# Links (FROM <outward-phrase> TO; inward phrase automatically swaps sides)
atlctl jira link create PROJ-1 blocks PROJ-2 --yes
atlctl jira link create PROJ-2 'is blocked by' PROJ-1 --yes
```

Before creating or updating issues with custom fields, inspect `jira project meta P --type T` or `jira field options FIELD --issue KEY`. `--field` resolves field names or IDs and coerces values from Jira's schema (`user` → `{"name": ...}`, `option` → `{"value": ...}`, `priority`/`component`/`version` → `{"name": ...}`, comma-separated arrays); use `--fields-json FILE` for complex custom field payloads (its keys are field IDs such as `summary` or `customfield_10200`, not display names — only `--field` resolves display names).

## Jira Wiki Markup Traps & Comment Guidelines

Jira Data Center renders descriptions and comments with **Jira wiki markup**, not CommonMark. Avoid these real-world pitfalls:

- **No Markdown bold or backticks:** `**bold**` and `` `code` `` / ```` ``` ```` do not render as intended. Use `*bold*`, `{{monospace}}`, and `{code:java}...{code}` (or `{noformat}...{noformat}`).
- **Curly braces `{name}` are parsed as macros:** Even inside `{{...}}`, a single `{exKey}` (such as `{{/api/{exKey}}}`) breaks the surrounding monospace block. Write placeholders without curly braces (`<exKey>` or plain words), or escape them.
- **Square brackets `[]` are parsed as links:** Text like `conforming[].signatures` splits into a broken link. Escape empty brackets as `\[\]`.
- **Leading `#` is a numbered list, not a heading:** `# Title` turns into `1. Title`. Use `h2. Title` for headings, and `1)` or `-` for lists.
- **Underscores `_`:** A single `_` strictly between letters/digits (`ERR_0001_02`) or escaped (`\_`) is safe, but double underscores (`__init__`) trigger emphasis/italic formatting — escape or wrap in `{{...}}`. Wrap URLs containing `_` in explicit links: `[label|https://example.com/a_b]`.
- **Trailing period after bare URLs:** Jira excludes a trailing `.` immediately after a bare URL; keep sentence punctuation separate or use `[label|url]`.
- **User mentions:** Use `[~username]` with the Jira `username` (from `jira user search`), never the display name.
- **Images in comments:** Upload the image first with a filename containing only `[A-Za-z0-9._-]` (spaces break `!name|thumbnail!`), then embed it as `!screenshot.png|thumbnail!`. To replace an image, upload under a new filename; the old attachment stays until explicitly deleted.
- **Always verify rendered HTML:** After posting or editing a comment, run `atlctl jira comment get KEY ID --rendered` and inspect `renderedBody` (stray `<del>`, `<em>`, or `<strong>` tags signal broken wiki markup) instead of trusting the write response alone.
- **Comment tone:** Write concisely, colleague to colleague. Put the conclusion in the first sentence, support every claim with concrete evidence (HTTP status, issue key, log snippet, or link), and skip boilerplate headings or form-like sections inside comments.
