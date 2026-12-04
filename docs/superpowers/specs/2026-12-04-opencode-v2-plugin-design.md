# OpenCode v2 Plugin Support for `atlctl` — Design

**Date:** 2026-12-04
**Branch:** `feature/opencode-v2`
**Size:** Small change

## Intent & Why

Allow colleagues and users who run **only OpenCode v2** (on Linux, macOS, or Windows) to install and use `atlctl` as a first-class plugin without manual repo cloning, external npm dependencies, or other agent harnesses installed.

## Goals, Non-Goals, Anti-Goals

### Goals
- Standalone OpenCode v2 plugin in this repository installable via `opencode plugin add github:zinin/atlctl` (or a local directory path in `opencode.json(c)`).
- Cross-platform support across Linux, macOS, and Windows (OS-native absolute paths, CRLF/BOM-safe `SKILL.md` parsing, both `scripts/install.sh` and `scripts/install.ps1` packaged).
- Register both `atlctl` skills in OpenCode v2's flat skill namespace without ID collisions (`atlctl-cli`, `atlctl-setup`).
- Register a `/atlctl-setup` slash command in OpenCode v2 so new users can run setup directly from the TUI.
- Document OpenCode v2 installation (including Windows fallback) and V2 `permissions` rules (especially important because OpenCode v2 defaults to `allow` on `shell`).
- Automated cross-platform tests in CI (Linux, macOS, Windows) plus isolated live verification on OpenCode v2.

### Non-Goals
- OpenCode v1 support (`plugin` singular key, V1 `config` hook, `experimental.chat.messages.transform`).
- Wrapping `atlctl` subcommands in custom JS tools via `ctx.tool.transform` (the CLI + `shell` permissions remain the sole execution path).
- Session-start bootstrap hooks (`atlctl` relies on on-demand skill discovery in every harness).
- Publishing to the public npm registry (GitHub repository install via `opencode plugin add github:zinin/atlctl` is sufficient).

### Anti-Goals
- Breaking or degrading `atlctl` in Claude Code, Codex CLI, Google Antigravity (`agy`), Grok, or Go build/test/lint/release pipelines.
- Adding runtime npm dependencies (`@opencode/plugin`, `effect`, etc.) or build/transpile steps.
- Modifying `skills/cli/SKILL.md` or `skills/setup/SKILL.md` frontmatter `name` fields (`cli` / `setup`), which Claude Code, Codex, Grok, and Antigravity rely on.
- Placing the plugin inside `.opencode/plugins/`, which would double-load the plugin when OpenCode is opened inside the `atlctl` repository itself.

## Constraints

- Zero external JS runtime dependencies — pure ESM using only Node built-ins (`node:fs`, `node:path`, `node:url`).
- OpenCode v2 `Skill.Info` schema contract: required fields `{ id, name, path, content }` + optional `{ description, autoinvoke }`, `additionalProperties: false`; `path` must be an absolute OS-native file path; `content` must have YAML frontmatter stripped; no deprecated fields (`location`, `slash`).
- OpenCode v2 `Command.Info` contract via `ctx.command.transform`: `{ name, description, execute({ sessionID, prompt, delivery }) }`.
- Fault isolation: failures inside `setup()` or individual `editor.add()` calls must be caught and logged to `console.error`, never throwing unhandled exceptions that could disable the OpenCode v2 server generation.
- Keep `package.json` `version` synchronized with `.claude-plugin/plugin.json` and `.antigravity-plugin/plugin.json`.
- Never inspect or leak user credentials/configs; add `~/.config/opencode/opencode.json(c)` to the never-read config list in `skills/cli/SKILL.md` and `AGENTS.md`.

## Approaches Considered

1. **Zero-dependency V2 plugin + `/atlctl-setup` slash command (chosen):**
   Add root `package.json` and `index.js` implementing `{ id: "atlctl", setup(ctx) }` with `ctx.skill.transform` (registering `atlctl-cli` and `atlctl-setup`) and `ctx.command.transform` (registering `/atlctl-setup`).
   - *Trade-off:* Adds two small JS metadata/entry files to the Go repo root and adds `package.json` to the release version checklist, in exchange for one-command cross-platform install, collision-free skill IDs, and familiar `/atlctl-setup` UX.
2. **Zero-dependency V2 plugin with skills only (not chosen):**
   Same package/entrypoint, omitting `ctx.command.transform`.
   - *Trade-off:* Slightly smaller API surface, but users only get `@atlctl-setup` and natural-language triggering, missing `/atlctl-setup` in the `/` command palette.
3. **Manual `skills` directory path / JS tool wrappers (rejected):**
   Manual `git clone` + `"skills": [...]` fails the colleague-distribution goal and exposes bare `cli`/`setup` IDs; wrapping CLI commands in JS tools duplicates the CLI and bypasses `shell` permission policies.

## Design Summary

### 1. Package & Plugin Entrypoint (`package.json`, `index.js`)
- `package.json`: `"name": "atlctl"`, `"version": "0.1.0"`, `"type": "module"`, `"main": "./index.js"`, `"exports": { ".": "./index.js" }`, `"files": ["index.js", "skills", "scripts/install.sh", "scripts/install.ps1", "LICENSE", "NOTICE", "README.md"]`.
- `index.js`:
  - Exports `parseFrontmatter(raw)` (exported for unit tests; strips optional UTF-8 BOM, supports `\n` and `\r\n`, single/double-quoted values with multi-line continuations, YAML block scalars `>`/`|` with optional chomping) and `default` plugin object `{ id: "atlctl", setup }`.
  - Scans `<plugin_root>/skills` (resolved via `fileURLToPath(import.meta.url)`), sorted deterministically by directory name, skipping hidden directories, reading `<dir>/SKILL.md`.
  - Builds immutable skill snapshots once before registering `ctx.skill.transform` so OpenCode transform replays incur no extra disk I/O and emit fresh shallow copies: `{ id: "atlctl-" + dir, name: "atlctl-" + dir, ...(description ? { description } : {}), path: skillPath, content }`.
  - Registers skills only when `typeof ctx?.skill?.transform === "function"`; wraps the transform and each `editor.add()` individually in `try/catch`.
  - Registers `/atlctl-setup` when `typeof ctx?.command?.transform === "function"` (isolated in its own `try/catch`); `execute({ sessionID, prompt, delivery })` calls `ctx.session.prompt` (if available) instructing the model to load the `atlctl-setup` skill and follow its steps, preserving `prompt` fields (attachments, etc.), extra text, and `delivery`.

### 2. Skills & Documentation Updates
- `skills/setup/SKILL.md`: Add OpenCode to Step 2's `../..` plugin-root resolution instructions (OpenCode returns the skill's base directory when loading `SKILL.md`, so `../..` resolves `<plugin_root>` on Linux, macOS, and Windows).
- `skills/cli/SKILL.md`: Mention `atlctl-setup` alongside `/atlctl:setup` in Step 1; add `~/.config/opencode/opencode.json(c)` to Hard Rule 1's never-read credential config list.
- `skills/cli/references/safety.md`: Add **OpenCode v2 (`~/.config/opencode/opencode.jsonc`)** section with ordered last-match-wins `permissions`:
  1. Broad guard `{ "action": "shell", "resource": "*atlctl*", "effect": "ask" }` (critical because OpenCode v2 defaults to `allow` on `shell`).
  2. Read-only `allow` rules for the 25 read subcommands (`atlctl version *`, ..., `atlctl wiki attachment download *`).
  3. Trailing `ask` guards for write/output flags (`*atlctl*--yes*`, `*atlctl* -y`, `*atlctl* -y *`, `*atlctl* -o*`, `*atlctl*--output*`, `*atlctl*--dir*`).
  4. `deny` rules on `read` for `~/.config/atlctl/config.yaml` and `~/AppData/Roaming/atlctl/config.yaml`.
  5. Note lexical-matching caveats and cross-platform shell scanner coverage (Bash, Zsh, POSIX `sh`, PowerShell).
- `README.md`: Add OpenCode v2 to intro, installation (`opencode plugin add github:zinin/atlctl`, `opencode.json(c)` snippet, Windows fallback), Write Safety summary, and maintainer release checklist (`package.json` version).
- `AGENTS.md` & `CHANGELOG.md`: Add `opencode.json(c)` to the never-read rule, add `node --test tests/opencode/plugin.test.mjs` to Build/Test/Lint, and record the addition under `[Unreleased]`.

### 3. Tests & Verification
- `tests/opencode/plugin.test.mjs` (`node --test`, zero external dependencies): verifies `package.json` manifest/version/files consistency, `Skill.Info` contract on real `skills/`, CRLF/BOM/quoted/block-scalar frontmatter parsing, replay immutability, hostile `editor.add` resilience, `/atlctl-setup` command registration and invocation (with/without args & attachments), and graceful handling of missing/incomplete `ctx`.
- `.github/workflows/ci.yml`: run `node --test tests/opencode/plugin.test.mjs` across `ubuntu-latest`, `macos-latest`, and `windows-latest`.
- Local verification:
  - Isolated `opencode v2.4.4 --standalone` check (separate temp `XDG_CONFIG_HOME`, never touching `~/.config/opencode/opencode.json`) confirming plugin active, `atlctl-cli` and `atlctl-setup` registered in `/api/skill`, and `atlctl-setup` registered in `/api/command`.
  - Regression checks: `gofmt -l .`, `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `CGO_ENABLED=0 go build ./cmd/atlctl`, `agy plugin validate .`, and verification that `.claude-plugin/plugin.json`, `.antigravity-plugin/plugin.json`, and `skills/*/SKILL.md` frontmatter remain intact.

## What's Left to the Builder

- Exact wording of documentation paragraphs and test fixture names, while honoring all schema fields, IDs, rules, and compatibility constraints above.
