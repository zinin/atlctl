# Profiles and Instance Resolution

`atlctl` stores all profiles and per-instance Personal Access Tokens (PATs) in one file:
- Linux / macOS: `$XDG_CONFIG_HOME/atlctl/config.yaml` (default `~/.config/atlctl/config.yaml`, mode `0600`)
- Windows: `%APPDATA%\atlctl\config.yaml`

Never open or read this file directly. Inspect configuration only through:
- `atlctl profile list`
- `atlctl profile resolve [TARGET] [--product jira|confluence]`
- `atlctl config show` (tokens are masked as `<set>` / `<missing>`)
- `atlctl auth status`
- `atlctl doctor`

## Six-Rule Resolution Order

1. **Explicit profile:** `--profile NAME` or `ATLCTL_PROFILE`. If the target is a URL whose host does not belong to that profile (including `aliases`), `atlctl` fails with exit code `3`.
2. **Target URL:** Matches the instance's primary URL or any configured `aliases` (ignoring `http`/`https` default ports). Tokens are **never** sent to alias addresses; requests always go to the primary instance URL.
3. **Jira issue/project key:** Looks up the project prefix (`PROJ` in `PROJ-123`) in the Jira project cache (`projects.json`, 7-day TTL, refreshed once on cache miss). Ambiguous keys across multiple Jira instances tie-break by directory profile, then `default_profile`, otherwise exit `3`.
4. **Working directory:** Matches `cwd` (with symlinks resolved) against `profiles.<name>.paths` using component-wise longest prefix.
5. **Default profile:** `default_profile` if set.
6. **Exit code `3`:** Lists configured profiles and asks you to pass a full URL, `--profile NAME`, or ask the user.

After an HTTP 404 or server error, `atlctl` never silently retries another profile.

## Managing Profiles and Aliases

Agents may add/update non-secret profile metadata and aliases when asked:
- `atlctl profile add NAME --description "..." --jira URL --confluence URL --path DIR [--default]`
- `atlctl profile use NAME [--path DIR]` (defaults to enclosing git repo root)
- `atlctl profile unuse [--path DIR]`
- `atlctl profile default NAME|--unset`
- `atlctl config alias add INSTANCE_URL ALIAS_URL`

Only the user enters tokens — in their own terminal via `atlctl auth login URL`.
