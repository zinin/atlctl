---
name: setup
description: Install or update the atlctl binary, configure Jira and Confluence Data Center profiles, guide user PAT login, and verify setup with atlctl doctor.
---

# atlctl Setup & Installation

Follow these steps in order to install/update `atlctl` and verify the user's instances.

## 1. Check existing binary

Run `atlctl version --json` (in Antigravity, use `BypassSandbox: true` if the sandbox blocks PATH or config access).
Minimum required version: `0.2.0`.

## 2. Install or update binary (if missing or older)

Tell the user the exact version and target path (`~/.local/bin/atlctl` on Linux/macOS, `%USERPROFILE%\.local\bin\atlctl.exe` on Windows) and ask for confirmation before running the install script.

Locate the install script from the plugin root:
- **Claude Code:** `${CLAUDE_PLUGIN_ROOT}/scripts/install.sh` (or `${CLAUDE_PLUGIN_ROOT}/scripts/install.ps1` on Windows).
- **Antigravity, Codex, Grok, OpenCode:** resolve the plugin root as two levels up (`../..`) from this skill's directory / `SKILL.md` path (i.e. `<plugin_root>/skills/setup/SKILL.md` → `<plugin_root>`), and invoke `<plugin_root>/scripts/install.sh` (or `install.ps1` on Windows) with the literal absolute path.

Run:
- Linux / macOS: `sh "<plugin_root>/scripts/install.sh"`
- Windows: `powershell -NoProfile -ExecutionPolicy Bypass -File "<plugin_root>\scripts\install.ps1"`

The script downloads the release archive and `checksums.txt`, verifies SHA-256, and installs atomically without root or package managers.

## 3. PATH check

If `~/.local/bin` (or `%USERPROFILE%\.local\bin`) is not in `PATH`, offer to re-run the script with `--add-to-path` (`-AddToPath` on Windows) or leave shell profiles unchanged. Until a new shell is opened, invoke `atlctl` by its full path (`~/.local/bin/atlctl`).

## 4. Configure profiles and tokens

Run `atlctl profile list`.

If no profiles are configured yet:
1. Ask the user for profile names, descriptions, Jira/Confluence URLs, and optional project directory paths.
2. Create profiles with:
   ```bash
   atlctl profile add <NAME> --description "<DESC>" --jira <JIRA_URL> --confluence <WIKI_URL> [--default]
   ```
3. Ask the user to run `atlctl auth login <URL>` **in their own terminal** for each Jira and Confluence URL.
   - **NEVER** ask the user to paste a token into chat.
   - **NEVER** read `config.yaml`, `.mcp.json`, or any other credential file.

## 5. Verify with `atlctl doctor`

Run `atlctl doctor` and report the table of checks (config permissions, reachability, server versions, authentication, base URL alignment, cache/journal writability). If a base URL warning appears, offer to run `atlctl config alias add <INSTANCE_URL> <REPORTED_URL>`.
