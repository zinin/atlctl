# atlctl

Single-binary CLI and multi-agent skills for **Jira and Confluence Data Center** — no MCP server required.

Built for coding agents (Claude Code, Codex CLI, Google Antigravity, OpenCode v2, Grok) and humans working across multiple unrelated Jira and Confluence Data Center instances.

## Highlights

- **Multi-instance profile resolution:** Store all profiles and Personal Access Tokens (PATs) in one `0600` config file. `atlctl` picks the right instance from `--profile`, URL (including aliases), Jira project key cache, working directory, or default profile — and asks instead of guessing when ambiguous.
- **Attachments stay out of LLM context:** Downloads stream directly to disk (`docs/jira-attachments/<KEY>/`, `docs/wiki-attachments/<pageId>-<slug>/`) with symlink and path-traversal guards. Only metadata tables enter stdout.
- **Data Center REST only:** Jira `/rest/api/2/*` (`POST /rest/api/2/search`, `username=` user search), Confluence DC `/rest/api/*`, `/rest/experimental/content/{id}/version`, `/rest/applinks/1.0/manifest`, `/pages/movepage.action`.
- **Clean Confluence Markdown:** Lenient XML parsing (`encoding/xml`) + `html-to-markdown/v2` with custom rules for Confluence macros, GFM tables, task lists, mentions, and links — no HTML metadata comments or raw HTML tables.
- **Safe writes:** Every mutating operation previews without `--yes` (exit code `10`), enforces `read_only`, restricts worklog edits and object deletions to your own objects, checks Confluence page versions and lossless Markdown editability, and appends to `journal.jsonl` without bodies or tokens.
- **Single static binary:** Zero CGO, cross-compiled for Linux, macOS, and Windows (`amd64`/`arm64`).

## Installation

### Via Plugin Setup Skill (Recommended for Agents)

Install the `atlctl` plugin in your agent host and run setup:

- **Claude Code / Codex / Grok:** install the `atlctl` plugin and invoke `/atlctl:setup`.
- **Google Antigravity:** run `agy plugin install https://github.com/zinin/atlctl`, then invoke the `setup` skill.
- **OpenCode v2** (Linux, macOS, Windows; zero npm dependencies):
  ```sh
  opencode plugin add github:zinin/atlctl
  ```
  Or add `"github:zinin/atlctl"` to `"plugins"` in `~/.config/opencode/opencode.jsonc` (pin a release tag with `github:zinin/atlctl#vX.Y.Z` once published, or track the default branch with `github:zinin/atlctl#master`). Then run `/atlctl-setup` (or `@atlctl-setup`) inside OpenCode.
  - *Windows fallback:* if Git-backed plugin installation fails in a restricted Windows environment, clone the repository locally and add its absolute directory path (not `~/...`; use forward slashes like `C:/path/to/atlctl` or escaped backslashes `C:\\path\\to\\atlctl`) to `"plugins"` in `opencode.jsonc`.

### Via Install Scripts

Linux / macOS (installs to `~/.local/bin/atlctl`):

```sh
sh scripts/install.sh --add-to-path
```

Windows PowerShell 5.1+ (installs to `%USERPROFILE%\.local\bin\atlctl.exe`):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/install.ps1 -AddToPath
```

Or download a release archive and `checksums.txt` directly from GitHub Releases.

## Configuration & Profiles

Config file locations:
- **Linux & macOS:** `$XDG_CONFIG_HOME/atlctl/config.yaml` (default `~/.config/atlctl/config.yaml`, must be mode `0600`)
- **Windows:** `%APPDATA%\atlctl\config.yaml` (*Note: POSIX file permissions are not checked on Windows; rely on your Windows user profile ACLs.*)

Override with `--config PATH` or `ATLCTL_CONFIG`.

Example `config.yaml`:

```yaml
version: 1
default_profile: personal
profiles:
  personal:
    description: "Personal Jira and Confluence"
    jira: https://jira.example.com
    confluence: https://wiki.example.com
    paths:
      - ~/src/home-lab
  work:
    description: "Work project A"
    jira: https://jira.work.example.com
    confluence: https://wiki.work.example.com
    paths:
      - /srv/src/project-a
instances:
  https://jira.example.com:
    token: "<PAT>"
  https://wiki.work.example.com:
    token: "<PAT>"
    read_only: false
    ca_file: ~/.config/atlctl/work-ca.pem
    aliases:
      - https://confluence.work.example.com
```

Create profiles and log in (tokens are prompted without echo and never passed as CLI arguments):

```bash
atlctl profile add personal --description "Personal" \
  --jira https://jira.example.com --confluence https://wiki.example.com --default
atlctl auth login https://jira.example.com
atlctl auth login https://wiki.example.com
atlctl doctor
```

### Profile Resolution Order

1. Explicit `--profile NAME` or `ATLCTL_PROFILE`
2. Target URL matching an instance's primary URL or `aliases` (tokens are never sent to aliases)
3. Jira project key prefix via local project cache (`projects.json`, 7-day TTL)
4. Working directory matching `profiles.<name>.paths` (symlink-resolved, longest component-wise prefix)
5. `default_profile`
6. Exit code `3` listing configured profiles

## Commands Summary

### Setup, Profiles & Diagnostics

- `atlctl version [--json]`
- `atlctl profile list | resolve [TARGET] | add | remove | use | unuse | default`
- `atlctl auth login URL | logout URL | status`
- `atlctl config show | path | alias add|remove`
- `atlctl doctor`
- `atlctl completion bash|zsh|fish|powershell`

### Jira (Read & Write)

Read & metadata:
- `atlctl jira issue get TARGET [--fields LIST] [--all-fields] [--comments N|all] [-o FILE]`
- `atlctl jira issue history TARGET [--field F]... [--since DATE] [--until DATE] [--author USER]... [--reverse] [-o FILE]`
- `atlctl jira search JQL [--limit N] [--start N] [--fields LIST] [-o FILE]`
- `atlctl jira comment get TARGET COMMENT_ID [--rendered]`
- `atlctl jira worklog list TARGET [--author USER]... [--since DATE] [--until DATE] [--reverse] [-o FILE]`
- `atlctl jira issue transitions TARGET`
- `atlctl jira project meta PROJECT [--type TYPE]`
- `atlctl jira project components PROJECT`
- `atlctl jira field search QUERY [--custom]`
- `atlctl jira field options FIELD (--project P --type TYPE | --issue TARGET)`
- `atlctl jira link types`
- `atlctl jira user search QUERY [--project P | --issue TARGET]`
- `atlctl jira attachment list TARGET`
- `atlctl jira attachment download TARGET [ID|NAME...] [--dir DIR] [--only FILTERS] [--force]`

Write (preview with exit code `10` unless `--yes` is passed):
- `atlctl jira comment add TARGET (--body T | --body-file F) [--visibility role:NAME|group:NAME]`
- `atlctl jira comment edit TARGET COMMENT_ID (--body T | --body-file F)`
- `atlctl jira comment delete TARGET COMMENT_ID`
- `atlctl jira worklog add TARGET --time DURATION [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--reduce-by DURATION]`
- `atlctl jira worklog edit TARGET WORKLOG_ID [--time DURATION] [--started TIMESTAMP] [--comment T | --comment-file F] [--visibility role:NAME|group:NAME] [--adjust-estimate auto|leave|new] [--new-estimate DURATION]`
- `atlctl jira worklog delete TARGET WORKLOG_ID [--adjust-estimate auto|leave|new|manual] [--new-estimate DURATION] [--increase-by DURATION]`
- `atlctl jira issue create --project P --type TYPE --summary S [--description T | --description-file F] [--field K=V]... [--fields-json FILE] [--parent KEY] [--assignee U] [--labels a,b] [--components x,y] [--priority N]`
- `atlctl jira issue update TARGET [--summary S] [--description T | --description-file F] [--field K=V]... [--add-label L]... [--remove-label L]... [--fields-json FILE]`
- `atlctl jira issue delete TARGET [--with-subtasks]`
- `atlctl jira issue transition TARGET TRANSITION [--field K=V]... [--fields-json FILE] [--comment T | --comment-file F] [--resolution NAME]`
- `atlctl jira link create FROM TYPE TO [--comment T]`
- `atlctl jira attachment upload TARGET FILE... [--name NAME]`
- `atlctl jira attachment delete TARGET ATTACHMENT_ID`

### Confluence (Read & Write)

Read & offline:
- `atlctl wiki page get TARGET [--format md|storage] [-o FILE] [--version N]`
- `atlctl wiki page versions TARGET [--limit N]`
- `atlctl wiki search [CQL] [--text WORDS] [--title WORDS] [--space S] [--type TYPE] [--limit N] [--start N] [-o FILE]`
- `atlctl wiki page children TARGET [--limit N | --all]`
- `atlctl wiki comment list TARGET [--limit N]`
- `atlctl wiki attachment list TARGET`
- `atlctl wiki attachment download TARGET [ID|NAME...] [--dir DIR] [--only FILTERS] [--force]`
- `atlctl wiki space list [--type global|personal] [--status current|archived] [--limit N | --all] [-o FILE]`
- `atlctl wiki space get TARGET [-o FILE]`
- `atlctl wiki convert --to storage|md [FILE] [-o FILE] [--base-url URL] [--space S] [--page-id ID] [--jira-url URL] [--profile NAME]`

Write (preview with exit code `10` unless `--yes` is passed):
- `atlctl wiki page create (--space S | --parent TARGET) --title T (--body-file F | --body T) [--format md|storage] [--allow-duplicate-title]`
- `atlctl wiki page update TARGET --base-version N (--body-file F | --body T) [--format md|storage] [--title T] [--message M] [--minor] [--allow-duplicate-title] [--replace-body]`
- `atlctl wiki page move TARGET --parent TARGET [--position append|above|below]`
- `atlctl wiki page delete TARGET`
- `atlctl wiki page restore TARGET --version N [--message M]`
- `atlctl wiki comment add TARGET (--body T | --body-file F) [--format md|storage] [--reply-to COMMENT_ID]`
- `atlctl wiki comment delete COMMENT_ID [--page TARGET]`
- `atlctl wiki label add TARGET LABEL...`
- `atlctl wiki label remove TARGET LABEL`
- `atlctl wiki attachment upload TARGET FILE... [--comment T] [--replace] [--name NAME]`
- `atlctl wiki attachment delete TARGET ATTACHMENT_ID`
- `atlctl wiki space create --key K --name N [--description T | --description-file F] [--private]`
- `atlctl wiki space update TARGET [--name N] [--description T | --description-file F] [--homepage TARGET]`

Global flags: `--profile`, `--config`, `--json`, `-o/--output`, `-y/--yes`, `--debug`, `--timeout`.

## Write Safety & Host Permissions

`atlctl` runs as the same OS user as the agent, so enforce final write approval in your agent host:
- **Claude Code:** allow read commands in `~/.claude/settings.json` and add `"ask"` rules for `--yes`/`-y` and for `-o`/`--output`/`--dir` (`"Bash(*atlctl* -o*)"`, `"Bash(*atlctl*--output*)"`, `"Bash(*atlctl*--dir*)"`) (lexical-matching caveat: these are accidental-write guards, not a hard security boundary).
- **Antigravity:** list only read command prefixes (`command(atlctl jira issue get)`, etc.) in `~/.gemini/antigravity-cli/settings.json` under `permissions.allow`.
- **Codex CLI:** configure Starlark `prefix_rule` entries in `~/.codex/rules/default.rules` with `decision="allow"` for read commands and `decision="prompt"` for write commands.
- **OpenCode v2:** default agents allow `shell` unless restricted; add ordered last-match-wins `permissions` rules in `~/.config/opencode/opencode.json(c)` with `*atlctl*` set to `ask`, read subcommands set to `allow`, trailing `ask` rules for `--yes`/`-y`/`-o`/`--output`/`--dir`, and `deny` on reading `config.yaml`.

Prefix-based hosts (Antigravity, Codex) cannot exclude `-o`/`--output`/`--dir` flags from allowed read prefixes; see [skills/cli/references/safety.md](skills/cli/references/safety.md) for trade-offs and full copy-pasteable configs.

## Agent Skills

- [skills/cli/SKILL.md](skills/cli/SKILL.md) — core agent workflow, safety rules, exit codes, and links to domain references
- [skills/setup/SKILL.md](skills/setup/SKILL.md) — binary installation, profile setup, PAT login guidance, and `atlctl doctor`

## Releasing (Maintainers)

1. Update version in `.claude-plugin/plugin.json`, `.antigravity-plugin/plugin.json`, `package.json`, minimum version in `skills/cli/SKILL.md` and `skills/setup/SKILL.md`, and `CHANGELOG.md`.
2. Commit and tag `vX.Y.Z`, then push the tag — `.github/workflows/release.yml` runs GoReleaser to publish archives and `checksums.txt`.

## License & Acknowledgments

[MIT](LICENSE). See [NOTICE](NOTICE) for third-party attributions (`mcp-atlassian` and `atlassian-scout`).

Jira and Confluence are trademarks of Atlassian. `atlctl` is not affiliated with or endorsed by Atlassian.
