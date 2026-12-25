# Changelog

All notable changes to `atlctl` are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.4.0] - 2026-12-25

### Added
- **Jira worklogs:** `jira worklog list|add|edit|delete` commands for inspecting and managing logged time on Jira Data Center issues (`/rest/api/2/issue/{key}/worklog`): `list` with `--author`, `--since`/`--until`, `--reverse`, issue time-tracking summary, `--json` (`schema_version: 1`), and `-o FILE`; `add`, `edit`, and `delete` with strict integer duration validation, required time on `--started`, `--adjust-estimate` modes (`auto`/`leave`/`new`/`manual`; no `manual` on `edit`) calibrated against `/rest/api/2/configuration`, remaining-estimate impact previews, same-day duplicate-entry warnings, own-object ownership enforcement on edits and deletions (exit `5`), Jira wiki markup warnings, `--yes` gate, and `journal.jsonl` logging without comment text.

## [0.3.0] - 2026-12-20

### Added
- **Jira issue history:** `jira issue history TARGET` reads the change history (the History tab) via `expand=changelog`: who changed which field and when, with old and new values. Filters `--field` (name or ID, category-aware, with a hint for renamed custom fields and warnings for typos, ambiguous and shared names), `--since`/`--until`, `--author`, `--reverse`; `--json` (`schema_version: 1`) and `-o FILE`.
- `jira search --json` also returns requested fields under `custom_fields`, like `jira issue get --json`; `extra_fields` stays for compatibility.
- **Offline Confluence converter:** `wiki convert --to storage|md [FILE]` converts between Markdown and Confluence storage XHTML locally without network access or tokens; supports stdin, `-o FILE`, `--json`, `--base-url`, `--space`, `--page-id`, `--jira-url`, and explicit `--profile` (reads base URLs from `config.yaml` without requiring auth).
- **Full-body Markdown replacement:** `wiki page update --replace-body` (with `--format md`) skips Markdown round-trip verification to intentionally overwrite a page body from Markdown, previews a canonical storage XHTML diff with warnings for removed macros/elements, and keeps `--base-version`, `read_only`, duplicate-title, `--yes`, and `journal.jsonl` guards active.
- **Round-trip mismatch diagnostics:** `wiki page get` and rejected `wiki page update --format md` (`exit 6`) pinpoint the first canonical mismatch (`first diff at <location>: before ... | after ...`) in text output and expose `markdown_editable_diff` (`wiki page get --json`) and optional `error.details` (`reasons`, `first_diff`) in `--json` error envelopes.
- **`attachment:` links and images:** `MarkdownToStorage` and `StorageToMarkdown` support page-ID-free `[label](attachment:<filename>)` links and `![alt](attachment:<filename>)` images (with minimal percent-encoding so non-ASCII filenames remain readable), enabling attachment links on `wiki page create` and offline `wiki convert`.

### Changed
- `jira issue get --all-fields` text output shortens each custom field value to one line of at most 120 characters, with a hint to use `--fields NAME|ID` or `--json` for full values; JSON output is unchanged.
- `StorageToMarkdown` now emits unified `attachment:<filename>` destinations for Confluence attachment links and images (`MarkdownToStorage` keeps backward compatibility with `<base>/download/attachments/<pageId>/<file>` URLs and bare image filenames).

### Fixed
- **Confluence Markdown round-trip fidelity:** preserved multiline continuation indentation and quoting for code blocks, tables, blockquotes, callouts, and task items inside lists and containers; preserved block-start escapes in blockquotes, callouts, and task bodies; canonicalized block-separated `<p>` wrappers inside list items, table cells, and task bodies; and escaped remote image alt text so Markdown-authored pages survive Confluence server normalization and pass `Markdown editable` checks.

## [0.2.0] - 2026-12-07

### Added
- **OpenCode v2 plugin support:** zero-dependency ESM plugin (`package.json`, `index.js`) registering `atlctl-cli` and `atlctl-setup` skills via `ctx.skill.transform` and the `/atlctl-setup` slash command via `ctx.command.transform`, cross-platform unit tests (`tests/opencode/plugin.test.mjs`), OpenCode v2 install docs, and ordered V2 `permissions` recipe.
- **Confluence spaces:** `wiki space list|get|create|update` commands for Confluence Data Center global and personal spaces: `list` with `--type`/`--status` filters, `--limit`/`--all` pagination and `-o FILE`; `get` by space key, `~username` or space URL; `create` (public or `--private`) and `update` (name, plain-text description, homepage) behind the `read_only` check, preview/`--yes` gate, no-op detection and `journal.jsonl`; updated `skills/cli` recipes and host permission configs.

## [0.1.0] - 2026-12-02

### Added
- **Stage 1 — Core & Read:**
  - Multi-instance YAML configuration (`config.yaml`, mode `0600`) with comment-preserving atomic saves, URL normalization, aliases, `Secret` masking, `TokenStore` interface, and `ATLCTL_URL`/`ATLCTL_TOKEN`/`ATLCTL_PRODUCT` env override.
  - Hardened `httpx` transport with origin-locked Bearer PAT authentication, cross-origin redirect auth stripping, login-page/HTML detection, GET/HEAD-only retries honoring `Retry-After`, custom CA PEM support, 64 MiB JSON cap, streaming idle timeout, response URL rehosting, and `--debug` redaction.
  - Six-rule profile/instance resolver with Jira project cache (`projects.json`, 7-day TTL) and target parsers for all Jira and Confluence Data Center URL forms (including `/x/<tiny>` short links).
  - Management commands: `version`, `profile list|resolve|add|remove|use|unuse|default`, `auth login|logout|status`, `config show|path|alias add|remove`, `doctor`, and `completion`.
  - Jira DC read commands: `jira issue get`, `jira search` (`POST /rest/api/2/search`), `jira attachment list`, `jira attachment download`.
  - Confluence DC read commands: `wiki page get` (clean Markdown via lenient XML parser + `html-to-markdown/v2`, raw storage, `-o`, `--version`), `wiki search`, `wiki page children`, `wiki comment list`, `wiki attachment list`, `wiki attachment download`.
  - Safe streaming attachment downloader with Windows/macOS/Linux filename sanitization, NFC/casefold collision handling, symlink escape protection, `.part` atomic writes, and Confluence chunked JPEG `rebuilt` handling.
  - JSON (`schema_version: 1`) envelope, typed exit codes (`0..8, 10`), and `journal.jsonl` foundation.
  - Plugin manifests (`.claude-plugin/plugin.json`, `.antigravity-plugin/plugin.json`), cross-platform install scripts (`scripts/install.sh`, `scripts/install.ps1`), and agent skills (`skills/cli`, `skills/setup`).
- **Stage 2 — Jira Writes:**
  - Write safety framework (`internal/safety`): preview/`--yes` gate (exit `10`), `read_only` enforcement before preview (exit `5`), own-object delete checks, optimistic version check helper, unified diff with 400-line truncation, Jira wiki Markdown trap warnings, and cross-process locked `journal.jsonl` rotation.
  - Stage 2 Jira DC read commands: `jira comment get [--rendered]`, `jira issue transitions`, `jira project meta [--type]`, `jira project components`, `jira field search [--custom]`, `jira field options`, `jira link types`, and `jira user search` (`username=` param).
  - Stage 2 Jira DC write commands: `jira comment add|edit|delete`, `jira issue create|update|delete|transition`, `jira link create` (with cross-instance guard), and `jira attachment upload|delete` (explicit per-part `Content-Type`, partial upload exit `8`, mention scan, and post-delete verification).
  - Updated `skills/cli` with Jira write recipes, Jira wiki markup traps, and expanded host permission configs.
- **Stage 3 — Wiki Writes:**
  - Markdown → Confluence DC storage XHTML converter (`internal/convert/md_to_storage.go`, `goldmark` GFM, `ac:task-list`, callout macros, CDATA `]]>` splitting, language normalization, raw HTML escaping except table `<br/>`) with fuzzing.
  - XHTML canonicalizer, deterministic 1-element-per-line diff pretty-printer, and lossless `Markdown editable` round-trip check (`internal/convert/canonical.go`).
  - Confluence DC write & version APIs and CLI commands: `wiki page versions`, `wiki page create|update|move|delete|restore`, `wiki comment add|delete`, `wiki label add|remove`, `wiki attachment upload [--replace]|delete` (with optimistic `--base-version`, case-insensitive duplicate title guard, `movepage.action` confirmation polling, and `#1729` post-delete re-list check).
  - Dev-only corpus converter comparison tool (`tools/convdiff`) and finalized Stage 3 skills and documentation.

[Unreleased]: https://github.com/zinin/atlctl/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/zinin/atlctl/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/zinin/atlctl/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/zinin/atlctl/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/zinin/atlctl/releases/tag/v0.1.0
