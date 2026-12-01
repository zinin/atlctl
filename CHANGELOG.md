# Changelog

All notable changes to `atlctl` are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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
