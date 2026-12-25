# Output Formats and Conventions

## General Rules

- `stdout`: command results only. `stderr`: warnings, hints, errors, `--debug`.
- UTF-8 without BOM, `\n` line endings, no ANSI color codes.
- Every text response starts with `[<profile> · <host>]` (including non-default port and context path if present), except offline `wiki convert`, which writes the raw converted Markdown or storage XHTML directly to `stdout` without a banner.
- Timestamps in text mode: `YYYY-MM-DD HH:MM±HH:MM` (server offset preserved).
- Users: `Display Name (username)`.
- Output larger than 100 KiB without `-o` emits `hint: output is >100 KB; consider -o FILE` on `stderr` without silently truncating.

## `-o FILE`

- `wiki page get -o FILE`: writes **only the page body** (Markdown or storage XHTML) to `FILE`, and writes metadata plus `body: <path> (<bytes> bytes, <lines> lines, <format>)` to `stdout`.
- `wiki convert -o FILE`: writes the **raw converted body** (Markdown or storage XHTML) atomically (`0600`) to `FILE` in both text and `--json` modes, and prints `written: <path> (<bytes> bytes)` to `stdout` (or a `--json` envelope whose `data` is `{"written": "<path>", "bytes": <n>}`).
- Other read commands (`jira issue get`, `jira issue history`, `jira worklog list`, `jira search`, `wiki search`, `wiki space list`, `wiki space get`): write the entire output to `FILE` (the JSON envelope with `--json`) and print `written: <path> (<bytes> bytes)` to `stdout`; with `--json`, `stdout` gets an envelope whose `data` is `{"written": "<path>", "bytes": <n>}` instead of that line.
- `-o -` is rejected (exit code `2`).

## `--json` Mode

All `--json` responses use a versioned envelope:

```json
{"schema_version": 1, "profile": "personal", "instance": "https://jira.example.com", "data": {}}
```

- Field names are `snake_case`; timestamps are RFC 3339; sizes are integer bytes; missing objects are `null`; lists are always arrays (`[]`, never `null`).
- On error in `--json` mode, `stdout` stays empty and `stderr` receives:

```json
{"schema_version":1,"error":{"code":"not_found","exit_code":4,"message":"...","hint":"..."}}
```

- Error objects may include an optional `details` field with structured diagnostics (for example, `wiki page update --format md` returning `not_markdown_editable` sets `error.details` to `{"reasons": [...]}` with optional `"first_diff": {"location", "before", "after"}`, present when canonical trees diverge and omitted if conversion stops earlier such as on `unsafe link scheme`).
- On write preview (without `--yes`), exit code is `10` and `data` contains `{"preview": true, "operation": "...", "target": {...}, "changes": {...}, "warnings": [...]}`.
- `wiki page get --json`: includes `markdown_editable`, optional `markdown_editable_reasons`, and optional `markdown_editable_diff: {"location", "before", "after"}` (present when canonical trees diverge; omitted if conversion stops earlier such as on `unsafe link scheme`).
- `wiki convert --json` (without `-o`): returns `data: {"format": "storage"|"md", "value": "...", "bytes": <n>}` (omitting `profile` when `--profile` is not passed, and omitting `instance` when no Confluence base URL is provided via `--base-url` or `--profile`).
- Requested fields (`--fields`) are under `custom_fields` in both `jira issue get --json` and `jira search --json` (`jira search` also keeps `extra_fields` for compatibility).
- `jira issue history --json`: `{"key", "summary", "total", "shown", "truncated"?, "histories": [{"id", "created", "author": {...} | null, "items": [{"field", "field_id", "field_type", "from", "from_string", "to", "to_string"}]}]}`; `total` counts the issue's history records, `shown` those after filters, and `truncated: true` appears only when Jira returned fewer records than it reported.
- `jira worklog list --json`: `{"key", "summary", "total", "shown", "truncated"?, "shown_seconds", "shown_formatted", "time_tracking": {"original_estimate", "remaining_estimate", "time_spent", "original_estimate_seconds": <int|null>, "remaining_estimate_seconds": <int|null>, "time_spent_seconds": <int|null>}, "worklogs": [{"id", "issue_id", "author": {...} | null, "update_author": {...} | null, "started", "created", "updated", "time_spent", "time_spent_seconds", "comment", "visibility": {"type", "value"} | null}]}`; `total` counts the issue's worklogs, `shown` those after filters, `shown_seconds`/`shown_formatted` sum the shown entries, `time_tracking.*_seconds` are `null` when unset (`0` for explicit `0m`), and `truncated: true` appears only when Jira returned fewer worklogs than it reported.

## `--debug`

Pass `--debug` or set `ATLCTL_DEBUG=1` to log one diagnostic line per HTTP request to `stderr` (method, URL with JQL/CQL truncated to 300 chars, HTTP status, elapsed time, bytes) plus the profile resolution rule. Headers, tokens, and request/response bodies are never logged.
