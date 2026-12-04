# AGENTS.md

Developer guidelines for coding agents working on `atlctl`.

## Build, Test, and Lint

- Format: `gofmt -l .` (must produce no output)
- Vet: `go vet ./...`
- Lint: `golangci-lint run`
- Unit & race tests: `go test -race ./...`
- Static binary build: `CGO_ENABLED=0 go build ./cmd/atlctl`
- OpenCode v2 plugin tests: `node --test tests/opencode/plugin.test.mjs`
- Plugin manifest check (when `agy` is installed): `agy plugin validate .` (note: `--strict` reports one expected warning because the root `AGENTS.md` is deliberately not a plugin rule; do not move or rename `AGENTS.md`)

## Architecture and Layer Boundaries

- `cmd/atlctl`: entry point only.
- `internal/cli`: Cobra commands, flags, profile resolution, output wiring, `--yes` gate. The ONLY layer that knows about CLI flags or printing.
- `internal/output`: text and JSON (`schema_version: 1`) rendering, tables, previews, typed exit codes (`0..8, 10`). Must not import other `internal/*` packages.
- `internal/safety`: preview/`--yes` gate, `read_only`, owner/version checks, unified diff, Jira wiki warnings, `journal.jsonl`.
- `internal/config`: comment-preserving YAML load/save (0600 perms), OS paths, URL normalization, `Secret`, `TokenStore`.
- `internal/profile`: 6-rule profile/instance resolver, target parsers, Jira project cache.
- `internal/httpx`: sole HTTP transport layer (origin-locked Bearer PAT, TLS/`ca_file`, retries for GET/HEAD only, cross-origin redirect auth stripping, login-page detection, rehosting, `--debug` redaction).
- `internal/jira`, `internal/confluence`, `internal/convert`, `internal/attach`: pure domain packages; MUST NEVER print to stdout/stderr or know about CLI flags.
- `internal/version`: build metadata injected via `-ldflags`.

## Security and Data Center Rules

- **No private data in the repository:** never commit real server URLs, project/issue keys, page IDs/content, colleague names, tokens, or external local paths. All fixtures in `testdata/` must be synthetic.
- **No token leaks:** tokens live only in `config` (`Secret`, masked by `String`/`GoString`/`MarshalText`/`MarshalJSON`) and `httpx` (`Authorization: Bearer` header sent only to the exact primary instance origin — never to aliases or cross-origin redirects). Never print tokens in stdout, stderr, `--debug`, errors, or `journal.jsonl`.
- **Never read user token configs:** never inspect `config.yaml`, `.mcp.json`, `~/.claude.json`, `~/.gemini/config/mcp_config.json`, `~/.codex/config.toml`, or `~/.config/opencode/opencode.json(c)`.
- **Data Center REST only:** Jira `/rest/api/2/*` (`POST /rest/api/2/search`, never `/search/jql`; `username=` param, never `query=`). Confluence DC `/rest/api/*`, `/rest/experimental/content/{id}/version`, `/rest/applinks/1.0/manifest`, `/pages/movepage.action`.
- **Never commit `docs/session-transfer-*.md` or `.local/`.**
