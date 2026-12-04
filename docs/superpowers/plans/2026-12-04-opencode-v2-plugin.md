# OpenCode v2 Plugin Support Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add standalone, cross-platform OpenCode v2 plugin support (`atlctl-cli` and `atlctl-setup` skills, `/atlctl-setup` command, documentation, permissions recipe, and CI tests) to `atlctl` without affecting Claude Code, Codex CLI, Google Antigravity, Grok, or Go builds.

**Architecture:** Add root `package.json` and zero-dependency ESM `index.js` implementing OpenCode v2's `{ id, setup }` server plugin contract using `ctx.skill.transform` and `ctx.command.transform`. Update existing agent skills and documentation minimally (leaving `skills/*/SKILL.md` frontmatter `name` untouched so existing harnesses keep working identically), and add cross-platform `node --test` unit tests to GitHub Actions CI.

**Tech Stack:** Node.js ESM (`node:fs`, `node:path`, `node:url`, `node:test`, `node:assert/strict`), OpenCode v2 Plugin API, GitHub Actions, Go toolchain (regression verification only).

**Spec:** [docs/superpowers/specs/2026-12-04-opencode-v2-plugin-design.md](../specs/2026-12-04-opencode-v2-plugin-design.md)

## Global Constraints

- OpenCode v2 only — no V1 `plugin` / `config` hook / `experimental.chat.messages.transform` compatibility layer.
- Zero external JS runtime dependencies — only Node.js built-ins (`node:fs`, `node:path`, `node:url`).
- Cross-platform across Linux, macOS, and Windows: OS-native absolute `path` via `path.join`/`fileURLToPath`, CRLF and UTF-8 BOM safe `SKILL.md` parsing, both `scripts/install.sh` and `scripts/install.ps1` included in `package.json` `files`.
- Do NOT place plugin files under `.opencode/plugins/` (prevents double-loading when OpenCode opens this repository).
- Do NOT change `name: cli` in `skills/cli/SKILL.md` or `name: setup` in `skills/setup/SKILL.md`, and do NOT modify `.claude-plugin/plugin.json` or `.antigravity-plugin/plugin.json`.
- Keep `package.json` `version` equal to `.claude-plugin/plugin.json` and `.antigravity-plugin/plugin.json` (`0.1.0`).
- OpenCode v2 `Skill.Info` payload MUST contain only `{ id, name, path, content }` and optional non-empty `{ description }` (`additionalProperties: false`, no `location` or `slash`).
- Never throw unhandled exceptions out of `setup()` or transform callbacks; catch and log with `console.error`.
- Never inspect or modify the user's real `~/.config/opencode/opencode.json` or `~/.config/atlctl/config.yaml`.

## Review Focus

1. **Windows CRLF + UTF-8 BOM in `SKILL.md`:** A file saved with `\uFEFF` and `\r\n` line endings must still strip YAML frontmatter cleanly and yield a clean `description` without trailing `\r` or dangling quotes. (Pinned in Task 1.)
2. **OpenCode transform replay & downstream mutation:** Replaying a registered `ctx.skill.transform` callback after a consumer mutates an earlier added skill object must still emit uncorrupted skill payloads. (Pinned in Task 1.)
3. **Hostile or partial OpenCode host context:** If `editor.add` throws for one skill, or `ctx.command` is missing/throws, or `ctx` is null/empty, `setup()` must not reject and surviving registrations must still run. (Pinned in Task 1.)
4. **Missing/empty `description` or missing frontmatter in `SKILL.md`:** Must omit the `description` key (never set `undefined` or `""`) and preserve body content without crashing. (Pinned in Task 1.)
5. **Multi-agent manifest version & `files` drift:** `package.json` `version` must match `.claude-plugin/plugin.json` and `.antigravity-plugin/plugin.json`, and every entry in `package.json` `files`, `main`, and `exports["."]` must exist on disk. (Pinned in Task 1.)

---

### Task 1: OpenCode v2 Plugin Package, Entrypoint, and Unit Tests

**Files:**
- Create: `package.json`
- Create: `index.js`
- Create: `tests/opencode/plugin.test.mjs`

**Interfaces:**
- Consumes: `skills/*/SKILL.md`, `.claude-plugin/plugin.json`, `.antigravity-plugin/plugin.json`, `scripts/install.sh`, `scripts/install.ps1`
- Produces:
  - `package.json` (`name: "atlctl"`, `version: "0.1.0"`, `type: "module"`, `main: "./index.js"`, `exports: { ".": "./index.js" }`, `files: [...]`)
  - `index.js` exports:
    - `export function parseFrontmatter(raw)` → `{ frontmatter: Record<string, string>, content: string }`
    - `export function loadSkills(skillsDir)` → `Array<{ id: string, name: string, description?: string, path: string, content: string }>`
    - `export default { id: "atlctl", async setup(ctx) {} }`

- [ ] **Step 1: Write failing unit tests in `tests/opencode/plugin.test.mjs`**

Create `tests/opencode/plugin.test.mjs` using `node:test` and `node:assert/strict` with tests covering:
1. `package.json manifest and cross-agent invariants`:
   - `package.json` has `name === "atlctl"`, `type === "module"`, `main === "./index.js"`, `exports["."] === "./index.js"`.
   - `package.json` has no `dependencies` or empty `dependencies`.
   - `package.json.version` equals `.claude-plugin/plugin.json` `version` and `.antigravity-plugin/plugin.json` `version`.
   - Every path in `package.json.files` exists on disk, including `"index.js"`, `"skills"`, `"scripts/install.sh"`, `"scripts/install.ps1"`.
   - `skills/cli/SKILL.md` frontmatter preserves `name: cli` and `skills/setup/SKILL.md` preserves `name: setup`.
   - No `.opencode/plugins/` directory exists in the repo root.
2. `parseFrontmatter handles LF, CRLF, BOM, quotes, block scalars, and plain markdown`:
   - Parses `\uFEFF---\r\nname: setup\r\ndescription: "Line one\r\n  line two"\r\n---\r\n# Body\r\n` → `frontmatter.name === "setup"`, `frontmatter.description === "Line one line two"`, `content === "# Body\r\n"`.
   - Parses single-quoted multi-line values (`'Foo\n  bar'`) and YAML folded/literal block scalars (`>`, `|-`).
   - Leaves unbalanced quotes intact; returns `{ frontmatter: {}, content: raw }` (BOM stripped) when no frontmatter block is present.
3. `setup registers real atlctl skills matching OpenCode v2 Skill.Info schema`:
   - Calls `plugin.setup(ctx)` with mock `ctx.skill.transform` and `ctx.command.transform`.
   - Asserts `plugin.id === "atlctl"`.
   - Asserts registered skill IDs are `["atlctl-cli", "atlctl-setup"]` in sorted order.
   - For each skill:
     - `skill.name === skill.id`
     - `path.isAbsolute(skill.path)` and `fs.existsSync(skill.path)` and `skill.path` ends with `path.join("skills", dirName, "SKILL.md")`
     - `typeof skill.description === "string" && skill.description.length > 0`
     - `typeof skill.content === "string" && skill.content.trim().length > 0 && !skill.content.startsWith("---")`
     - Keys are strictly a subset of `["id", "name", "description", "path", "content"]` (`!("location" in skill)` and `!("slash" in skill)`).
4. `skill transform replays cleanly without mutation leakage`:
   - Captures the callback passed to `ctx.skill.transform`, runs it once and mutates the added skill's `name` and `content`, then runs the same callback a second time and asserts the second run receives fresh, unmutated values.
5. `loadSkills handles synthetic directories, hidden dirs, missing frontmatter, and empty description`:
   - Creates temp dir with: `.hidden/SKILL.md` (skipped), `no-skill-file/README.md` (skipped), `plain/SKILL.md` (no frontmatter → `id: "atlctl-plain"`, `!("description" in skill)`), `empty-desc/SKILL.md` (`description: ""` → `!("description" in skill)`), `crlf/SKILL.md` (BOM + CRLF).
   - Asserts exact IDs `["atlctl-crlf", "atlctl-empty-desc", "atlctl-plain"]` and omitted `description` when empty/missing.
6. `setup isolates errors from hostile editor.add, failing command transform, and partial ctx`:
   - `editor.add` throws on `"atlctl-cli"` → `setup()` resolves without throwing, `"atlctl-setup"` still registers, and `/atlctl-setup` command still registers.
   - `ctx.command.transform` throws → `setup()` resolves without throwing and skills still register.
   - `setup(null)`, `setup({})`, `setup({ skill: {} })` resolve without throwing.
7. `setup registers /atlctl-setup command and forwards prompt, args, attachments, and delivery`:
   - Asserts command `name === "atlctl-setup"`, non-empty `description`, `typeof execute === "function"`.
   - Calling `execute({ sessionID: "s1", prompt: { text: "", attachments: [{ id: "a1" }] }, delivery: "steer" })` calls `ctx.session.prompt` with `sessionID: "s1"`, `attachments: [{ id: "a1" }]`, `delivery: "steer"`, and `text` instructing the model to load `atlctl-setup`.
   - Calling `execute({ sessionID: "s2", prompt: { text: "  profile work  " }, delivery: "queue" })` appends `"profile work"` after a blank line.
   - Calling `execute` when `ctx.session?.prompt` is undefined resolves cleanly without throwing.

- [ ] **Step 2: Run tests to verify they fail**

Run: `node --test tests/opencode/plugin.test.mjs`
Expected: FAIL (missing `package.json` / `index.js`).

- [ ] **Step 3: Create `package.json` and `index.js`**

1. Create `package.json` at repo root with:
   - `"name": "atlctl"`, `"version": "0.1.0"`, `"description": "Multi-instance CLI and skills for Jira and Confluence Data Center without MCP"`, `"type": "module"`, `"main": "./index.js"`, `"exports": { ".": "./index.js" }`, `"files": ["index.js", "skills", "scripts/install.sh", "scripts/install.ps1", "LICENSE", "NOTICE", "README.md"]`, `"repository"`, `"license": "MIT"`, `"keywords"`.
2. Create `index.js` at repo root using only `node:fs`, `node:path`, `node:url`:
   - `parseFrontmatter(raw)`: strips leading `\uFEFF`, matches `^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)([\s\S]*)$`, handles plain `key: value`, single/double-quoted multi-line continuations, and YAML block scalars (`>`, `|`, `>-`, `|+`, etc.); unquotes matching outer quotes only after continuations are assembled.
   - `loadSkills(skillsDir)`: returns `[]` if `!fs.existsSync(skillsDir)`; reads directory entries sorted with `a.name.localeCompare(b.name, 'en')`; skips non-directories, dotfiles, and dirs without `SKILL.md`; builds frozen/plain skill objects `{ id: \`atlctl-${entry.name}\`, name: \`atlctl-${entry.name}\`, ...(description ? { description } : {}), path: skillPath, content }`.
   - `setup(ctx)`:
     - Guards `if (!ctx || typeof ctx !== 'object') return;`.
     - If `typeof ctx.skill?.transform === 'function'`: calls `loadSkills(defaultSkillsDir)` once, registers `await ctx.skill.transform((editor) => { for (const skill of skills) { try { editor.add({ ...skill }); } catch (err) { console.error(...); } } })` inside `try/catch`.
     - If `typeof ctx.command?.transform === 'function'`: registers `/atlctl-setup` inside `try/catch` with `name: "atlctl-setup"`, `description: "Install or update atlctl, configure Jira/Confluence Data Center profiles, and run atlctl doctor"`, and `execute({ sessionID, prompt, delivery })` forwarding to `ctx.session.prompt` when available.
   - `export default { id: 'atlctl', setup };`.

- [ ] **Step 4: Run unit tests to verify they pass**

Run: `node --test tests/opencode/plugin.test.mjs`
Expected: PASS (all tests green).

- [ ] **Step 5: Commit Task 1**

```bash
git add package.json index.js tests/opencode/plugin.test.mjs
git commit -m "feat: add OpenCode v2 plugin package, entrypoint, and unit tests"
```

---

### Task 2: Update Skills, OpenCode v2 Safety Permissions, and Documentation

**Files:**
- Modify: `skills/setup/SKILL.md:19-25`
- Modify: `skills/cli/SKILL.md:10-20`
- Modify: `skills/cli/references/safety.md:160-178`
- Modify: `README.md:1-36`, `README.md:159-182`
- Modify: `AGENTS.md:5-36`
- Modify: `CHANGELOG.md:7-10`

**Interfaces:**
- Consumes: Task 1 skill IDs (`atlctl-cli`, `atlctl-setup`), slash command (`/atlctl-setup`), package install target (`github:zinin/atlctl`), and test command (`node --test tests/opencode/plugin.test.mjs`).
- Produces: User- and agent-facing docs for OpenCode v2 across Linux, macOS, and Windows.

- [ ] **Step 1: Update `skills/setup/SKILL.md` and `skills/cli/SKILL.md`**

- In `skills/setup/SKILL.md`:
  - Keep frontmatter `name: setup` and `description:` unchanged.
  - Update Step 2's second bullet to include OpenCode alongside Antigravity, Codex, and Grok: resolve `<plugin_root>` as two levels up (`../..`) from this skill's directory / `SKILL.md` path (`<plugin_root>/skills/setup/SKILL.md` → `<plugin_root>`) and invoke `<plugin_root>/scripts/install.sh` (or `install.ps1` on Windows) with the literal absolute path.
- In `skills/cli/SKILL.md`:
  - Keep frontmatter `name: cli` and `description:` unchanged.
  - Step 1: mention `atlctl-setup` alongside `/atlctl:setup` (`switch to the setup skill (/atlctl:setup or atlctl-setup)`).
  - Hard Rule 1: append `~/.config/opencode/opencode.json` / `opencode.jsonc` to the never-read credential config list.

- [ ] **Step 2: Add OpenCode v2 permissions recipe to `skills/cli/references/safety.md`**

Append `### OpenCode v2 (~/.config/opencode/opencode.jsonc)` after the Codex CLI section:
- Explicitly note that OpenCode v2's default agent policy starts with `{ "action": "*", "resource": "*", "effect": "allow" }`, and rules are evaluated **last-match-wins**, so a broad `*atlctl*` `ask` rule MUST come before read `allow` rules and flag-guard `ask` rules MUST come after them.
- Provide copy-pasteable JSONC block with:
  1. `{ "action": "shell", "resource": "*atlctl*", "effect": "ask" }` (covers all write subcommands, `auth`, `profile add/remove`, `atlctl.exe`, and full-path invocations).
  2. Read-only `allow` rules for the 25 read subcommands (`atlctl version *`, `atlctl profile list *`, `atlctl profile resolve *`, `atlctl auth status *`, `atlctl config show *`, `atlctl config path *`, `atlctl doctor *`, `atlctl jira issue get *`, `atlctl jira issue transitions *`, `atlctl jira comment get *`, `atlctl jira project meta *`, `atlctl jira project components *`, `atlctl jira field search *`, `atlctl jira field options *`, `atlctl jira link types *`, `atlctl jira user search *`, `atlctl jira search *`, `atlctl jira attachment list *`, `atlctl jira attachment download *`, `atlctl wiki page get *`, `atlctl wiki page versions *`, `atlctl wiki search *`, `atlctl wiki page children *`, `atlctl wiki comment list *`, `atlctl wiki attachment list *`, `atlctl wiki attachment download *`).
  3. Trailing `ask` guards: `*atlctl*--yes*`, `*atlctl* -y`, `*atlctl* -y *`, `*atlctl* -o*`, `*atlctl*--output*`, `*atlctl*--dir*`.
  4. `deny` rules on `read`: `~/.config/atlctl/config.yaml` and `~/AppData/Roaming/atlctl/config.yaml`.
- Note OpenCode v2's shell scanner covers Bash, Zsh, POSIX `sh`, and PowerShell, plus the same lexical-matching accidental-write guard caveat as Claude Code.

- [ ] **Step 3: Update `README.md`, `AGENTS.md`, and `CHANGELOG.md`**

- `README.md`:
  - Add OpenCode v2 to intro sentence (`Claude Code, Codex CLI, Google Antigravity, OpenCode v2, Grok`).
  - Under `### Via Plugin Setup Skill (Recommended for Agents)`: add explicit OpenCode v2 install instructions:
    - CLI: `opencode plugin add github:zinin/atlctl` (or add `"github:zinin/atlctl"` to `"plugins"` in `~/.config/opencode/opencode.jsonc`), then run `/atlctl-setup` (or `@atlctl-setup`).
    - Windows fallback note: if Git-backed plugin installation fails in a restricted Windows environment, clone the repository locally and add its absolute directory path (not `~/...`) to `"plugins"` in `opencode.jsonc`.
  - Under `## Write Safety & Host Permissions`: add bullet for **OpenCode v2** summarizing the last-match-wins `permissions` pattern and default-allow warning.
  - Under `## Releasing (Maintainers)`: include `package.json` alongside `.claude-plugin/plugin.json` and `.antigravity-plugin/plugin.json`.
- `AGENTS.md`:
  - Add `OpenCode v2 plugin tests: node --test tests/opencode/plugin.test.mjs` under `## Build, Test, and Lint`.
  - Add `~/.config/opencode/opencode.json(c)` to the never-read user token configs rule.
- `CHANGELOG.md`:
  - Add OpenCode v2 plugin entry under `## [Unreleased]` → `### Added`.

- [ ] **Step 4: Verify skill parsing, JSONC validity, and Antigravity manifest**

Run:
- `node --test tests/opencode/plugin.test.mjs` (confirms updated `SKILL.md` files still pass all schema & frontmatter invariants)
- `agy plugin validate .` (confirms no new warnings beyond the expected root `AGENTS.md` notice)

Expected: All unit tests PASS; `agy plugin validate .` reports `Validation passed with 1 warning` (unchanged).

- [ ] **Step 5: Commit Task 2**

```bash
git add skills/setup/SKILL.md skills/cli/SKILL.md skills/cli/references/safety.md README.md AGENTS.md CHANGELOG.md
git commit -m "docs: document OpenCode v2 plugin setup and permissions"
```

---

### Task 3: Cross-Platform CI Step and End-to-End Verification

**Files:**
- Modify: `.github/workflows/ci.yml:1-60`

**Interfaces:**
- Consumes: `tests/opencode/plugin.test.mjs` from Task 1 and updated docs/skills from Task 2.
- Produces: Automated CI verification on `ubuntu-latest`, `macos-latest`, and `windows-latest`.

- [ ] **Step 1: Add Node.js OpenCode plugin tests to `.github/workflows/ci.yml`**

In `.github/workflows/ci.yml` inside the `test` matrix job (which already runs on `[ubuntu-latest, macos-latest, windows-latest]`):
- Add `actions/setup-node@v4` with `node-version: "22"`.
- Add step `Run OpenCode plugin tests` running `node --test tests/opencode/plugin.test.mjs`.

- [ ] **Step 2: Commit Task 3**

```bash
git add .github/workflows/ci.yml
git commit -m "ci: run OpenCode v2 plugin tests across Linux, macOS, and Windows"
```

- [ ] **Step 3: Isolated live verification on local `opencode v2.4.4`**

Run a temporary standalone OpenCode v2 server in a scratch temp directory with isolated `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME` (never touching `~/.config/opencode/opencode.json`), configured with `{"$schema":"https://opencode.ai/config.json","plugins":["/opt/github/zinin/atlctl"]}`:
- Query `GET /api/plugin`: assert `id === "atlctl"` and `state.status === "active"`.
- Query `GET /api/skill`: assert `atlctl-cli` and `atlctl-setup` exist with expected `path`, non-empty `description`, and frontmatter-free `content`.
- Query `GET /api/command`: assert `atlctl-setup` exists with expected `description`.
- Shut down the temporary server and delete the temp directory; verify `~/.config/opencode/opencode.json` mtime/contents were untouched.

- [ ] **Step 4: Full Go and multi-agent regression verification**

Run and verify every check passes:
- `gofmt -l .` (empty output)
- `go vet ./...`
- `golangci-lint run`
- `go test -race ./...`
- `CGO_ENABLED=0 go build ./cmd/atlctl`
- `node --test tests/opencode/plugin.test.mjs`
- `agy plugin validate .`
- `git diff master -- .claude-plugin .antigravity-plugin` (empty diff — existing manifests untouched)
