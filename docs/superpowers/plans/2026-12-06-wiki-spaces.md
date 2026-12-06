# Confluence Data Center Spaces (`atlctl wiki space ...`) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add `atlctl wiki space list|get|create|update` commands for Confluence Data Center with URL-aware space target parsing, full `internal/safety` write guards, agent skill/permission recipes, and comprehensive tests.

**Architecture:** Extend `internal/profile` with a dedicated `ParseConfluenceSpaceTarget` parser (disjoint from page target parsing in `ParseConfluenceTarget`), add space domain types (`SpaceSummary`, `SpaceDetails`, `SpaceHomepage`) and REST methods in `internal/confluence/space.go`, wire Cobra commands and `-o` support in `internal/cli`, and update all four host permission recipes plus CLI docs.

**Tech Stack:** Go (`net/http`, `net/url`, `regexp`, `testing`, `net/http/httptest`), Cobra (`github.com/spf13/cobra`), Node test runner (`node --test`), `golangci-lint`, `agy plugin validate`.

**Spec:** [docs/superpowers/specs/2026-12-06-wiki-spaces-design.md](../specs/2026-12-06-wiki-spaces-design.md)

## Global Constraints

- **Layer boundaries (`AGENTS.md`):** `internal/confluence` must never print to stdout/stderr or know about CLI flags; `internal/cli` is the sole layer for Cobra flags, profile resolution, output rendering, and `safety.ExecuteWrite`; `internal/output` must not import other `internal/*` packages; `internal/httpx` is the sole HTTP transport.
- **Data Center REST only:** Use `/rest/api/space`, `/rest/api/space/_private`, `/rest/api/space/{spaceKey}`, and `/rest/api/content/{id}`. No `archive`, `restore`, or `delete` subcommands.
- **Preserve existing schemas and contracts:** Do not modify `confluence.Space{Key, Name}` (embedded in `Page`), `ParseConfluenceTarget` (page target validation stays strict), or `profile.Resolver.ResolvePair` (its `cross_instance_move` error contract is asserted by existing tests).
- **JSON & output invariants:** `schema_version: 1`, `snake_case` keys, missing objects as `null`, lists as `[]` (never `null`), LF-normalized text, header `[<profile> · <host>]`, exit codes `0/1/2/3/4/5/6/7/10`.
- **Write safety & zero leaks:** Check `safety.CheckReadOnly` (`exit 5`) before network reads or preview; zero mutating POST/PUT without `--yes` (`exit 10`, JSON `{"preview": true, ...}`); `journal.jsonl` must never store tokens or space description text; never commit real URLs, keys, names, or tokens (all fixtures synthetic).

## Review Focus

1. **URL encoding, query strings, fragments, and encoded traversal in `ParseConfluenceSpaceTarget`:** Browser space URLs like `/confluence/display/%7Euser%40corp.local/?src=sidebar#top` must decode cleanly to `~user@corp.local`, while encoded traversal (`%2F`, `%2E%2E`) and page URLs (`/display/DEV/Home`) must fail with `exit 2`. *(Pinned in Task 1.)*
2. **Pagination edge cases in `ListSpaces`:** When Confluence DC returns fewer items than requested `want` with `_links.next != ""`, `ListSpaces` must continue paginating; when a chunk has more items than remaining `limit` (even with empty `_links.next`), it must trim to `limit` and return `more = true`; when `results` is empty despite `_links.next`, it must stop immediately without looping. *(Pinned in Task 2.)*
3. **Resilience when `POST /rest/api/space` omits expanded `homepage` and follow-up `GetSpace` fails:** Because space creation is non-idempotent, a transient failure on the enrichment `GET` must not fail `CreateSpace`; it must still return the created space with `homepage.id` extracted from `_expandable.homepage` if present. *(Pinned in Task 2.)*
4. **CRLF and trailing-newline handling in `wiki space update --description`:** CRLF from the server vs identical LF input must trigger `No changes.` (`exit 0`, 0 PUTs); a trailing-newline-only edit (where `safety.UnifiedDiff` returns `""`) must still preview with `(description whitespace/newline change)` (`exit 10`) and apply with `--yes`. *(Pinned in Task 4.)*
5. **Non-ID `--homepage` targets (`SPACE:Title`, `/x/<tiny>`) and unexpanded PUT responses in `wiki space update`:** Resolving `--homepage` via `fetchWikiPage` must compare space keys case-insensitively (`dev` vs `DEV`) and preserve rendered `Homepage: <id> (<title>)` even when the server's `PUT` response omits the expanded `homepage` object. *(Pinned in Task 4.)*

---

## File Structure

- `internal/profile/target.go` / `internal/profile/target_test.go` — `ConfluenceSpaceTarget`, `ParseConfluenceSpaceTarget`, space URL and existing-key validation.
- `internal/cli/profile.go` / `internal/cli/manage_test.go` — `profile resolve` fallback to `ParseConfluenceSpaceTarget`.
- `internal/confluence/types.go` — `SpaceHomepage`, `SpaceSummary`, `SpaceDetails`.
- `internal/confluence/client.go` — `spacesPageSize` field on `Client` (default `50`).
- `internal/confluence/space.go` / `internal/confluence/space_test.go` — `ValidateNewSpaceKey`, `ListSpacesOptions`, `ListSpaces`, `GetSpace`, `CreateSpace`, `UpdateSpace`.
- `internal/cli/wiki_space.go` / `internal/cli/wiki_space_test.go` — `wiki space` group and `list`, `get`, `create`, `update` subcommands plus full CLI/safety/canary tests.
- `internal/cli/wiki.go` — attach `newWikiSpaceCmd(a)` to `newWikiCmd(a)` and update `wiki` `Short`/`Long`.
- `internal/cli/root.go` — whitelist `"atlctl wiki space list"` and `"atlctl wiki space get"` in `outputFlagSupportedCommands`.
- `skills/cli/SKILL.md`, `skills/cli/references/wiki.md`, `skills/cli/references/safety.md`, `skills/cli/references/output.md`, `README.md` — CLI recipes, `-o` behavior, and all 4 host permission recipes.

---

### Task 1: Space Target Parsing & `profile resolve` Integration

**Files:**
- Modify: `internal/profile/target.go`
- Test: `internal/profile/target_test.go`
- Modify: `internal/cli/profile.go:164-206`
- Test: `internal/cli/manage_test.go`

**Interfaces:**
- Consumes: existing `output.NewError(output.ExitUsage, ...)` and `splitNonEmpty` in `internal/profile/target.go`.
- Produces:
  - `type ConfluenceSpaceTarget struct { SpaceKey string; RawURL string }` in `internal/profile`
  - `func ParseConfluenceSpaceTarget(raw string) (ConfluenceSpaceTarget, error)` in `internal/profile` (error code `"invalid_confluence_space_target"`, exit `output.ExitUsage`)

- [ ] **Step 1: Write failing tests for `ParseConfluenceSpaceTarget` in `internal/profile/target_test.go`**

Add `TestParseConfluenceSpaceTargets` covering:
- Bare keys accepted: `"DEV"` -> `SpaceKey:"DEV", RawURL:""`; `"ds"` -> `"ds"`; `"~jdoe"` -> `"~jdoe"`; `"~j.doe"` -> `"~j.doe"`; `"~user@corp.local"` -> `"~user@corp.local"`; `"  DEV  "` -> `"DEV"`.
- Space URLs accepted (`RawURL != ""`):
  - `"https://wiki.example.com/display/DEV"` -> `"DEV"`
  - `"https://wiki.example.com/display/~jdoe/"` -> `"~jdoe"`
  - `"https://corp.example.com/confluence/display/%7Euser%40corp.local/?src=sidebar#top"` -> `"~user@corp.local"` *(Review Focus #1)*
  - `"https://wiki.example.com/spaces/DEV"` -> `"DEV"`
  - `"https://wiki.example.com/spaces/DEV/overview?src=nav"` -> `"DEV"`
  - `"https://corp.example.com/confluence/spaces/~jdoe/overview/"` -> `"~jdoe"`
  - `"https://wiki.example.com/spaces/viewspace.action?key=DEV"` -> `"DEV"`
  - `"https://corp.example.com/confluence/spaces/viewspace.action?key=~jdoe"` -> `"~jdoe"`
  - `"https://wiki.example.com/rest/api/space/DEV"` -> `"DEV"`
  - `"https://wiki.example.com/rest/api/space/~jdoe/"` -> `"~jdoe"`
- Rejected (`output.ExitCodeOf(err) == output.ExitUsage`, code `"invalid_confluence_space_target"`):
  - `""`, `"   "`, `"~"`, `"."`, `".."`, `"DEV:Home"`, `"DEV/sub"`, `"DEV?x=1"`, `"DEV#frag"`, `strings.Repeat("A", 256)`
  - `"https://wiki.example.com/display/DEV/Home"` (page URL)
  - `"https://wiki.example.com/spaces/DEV/pages/12345"` (page URL)
  - `"https://wiki.example.com/pages/viewpage.action?pageId=12345"` (page URL)
  - `"https://wiki.example.com/display/%2E%2E"` and `"https://wiki.example.com/display/a%2Fb"` *(Review Focus #1)*
  - `"https:/wiki.example.com/display/DEV"`, `"ftp://wiki.example.com/display/DEV"`, `"https://wiki.example.com/unknown/DEV"`

- [ ] **Step 2: Write failing test for `profile resolve` with space URLs in `internal/cli/manage_test.go`**

Add `TestProfileResolveConfluenceSpaceTargets`:
- Configure two profiles (`personal` -> `https://wiki-a.example.com`, `work` -> `https://wiki-b.example.com`, no default).
- Assert `atlctl profile resolve https://wiki-b.example.com/display/DEV` exits `0` with `Profile:  work`, `Product:  confluence`, `Rule:     url`.
- Assert `atlctl profile resolve https://wiki-a.example.com/spaces/~jdoe/overview --product confluence` exits `0` with `Profile:  personal`.
- Assert `atlctl profile resolve DEV --product confluence --profile work` exits `0` with `Profile:  work`.
- Assert `atlctl profile resolve DEV` (bare key without `--product`) still exits `2` (`invalid_target`).

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/profile ./internal/cli -run "TestParseConfluenceSpaceTargets|TestProfileResolveConfluenceSpaceTargets"`
Expected: FAIL (`undefined: ParseConfluenceSpaceTarget`)

- [ ] **Step 4: Implement `ConfluenceSpaceTarget` and `ParseConfluenceSpaceTarget` in `internal/profile/target.go`**

Implement:
- `type ConfluenceSpaceTarget struct { SpaceKey string; RawURL string }`
- `func ParseConfluenceSpaceTarget(raw string) (ConfluenceSpaceTarget, error)`
- `func parseConfluenceSpaceURL(raw string) (ConfluenceSpaceTarget, error)`:
  - Parse URL, require `http`/`https` and non-empty `u.Host`.
  - Check `strings.HasSuffix(strings.ToLower(u.Path), "/spaces/viewspace.action")`: extract `u.Query().Get("key")`.
  - Split `u.EscapedPath()` with `splitNonEmpty(..., "/")` and match exact terminal shapes:
    - `segs[i] == "display" && i+1 == len(segs)-1` -> unescape `segs[i+1]`
    - `segs[i] == "spaces" && (i+1 == len(segs)-1 || (i+2 == len(segs)-1 && segs[i+2] == "overview"))` -> unescape `segs[i+1]`
    - `segs[i] == "rest" && i+3 == len(segs)-1 && segs[i+1] == "api" && segs[i+2] == "space"` -> unescape `segs[i+3]`
  - Reject if `url.PathUnescape` errors or `!isValidExistingSpaceKey(key)`.
- `func isValidExistingSpaceKey(key string) bool`:
  - `len(key) >= 1 && len(key) <= 255`, not `"."`, `".."`, `"~"`; no rune with `unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("/\\?#:[]", r)`.
- `func confSpaceTargetErr(raw string) error`: `ExitUsage`, code `"invalid_confluence_space_target"`, hint listing supported forms (`SPACE_KEY, ~username, <base>/display/SPACE, <base>/spaces/SPACE[/overview], <base>/spaces/viewspace.action?key=SPACE, <base>/rest/api/space/SPACE`).

- [ ] **Step 5: Wire `ParseConfluenceSpaceTarget` fallback in `internal/cli/profile.go:164-206`**

In `newProfileResolveCmd`:
- In `case ""`: after `ParseJiraTarget` and `ParseConfluenceTarget` fail, if `strings.Contains(target, "://")`, try `profile.ParseConfluenceSpaceTarget(target)` -> set `req.Product = profile.ProductConfluence` and `req.TargetURL = st.RawURL`.
- In `case "confluence", "wiki"`: if `ParseConfluenceTarget(target)` fails, try `profile.ParseConfluenceSpaceTarget(target)` -> set `req.TargetURL = st.RawURL`; only return error if both fail.

- [ ] **Step 6: Run tests to verify they pass**

Run: `go test -race ./internal/profile ./internal/cli -run "TestParseConfluence|TestProfile"`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/profile/target.go internal/profile/target_test.go internal/cli/profile.go internal/cli/manage_test.go
git commit -m "feat(profile): add Confluence space target parser and profile resolve support"
```

---

### Task 2: Confluence Space Domain Types & Client Methods

**Files:**
- Modify: `internal/confluence/types.go`
- Modify: `internal/confluence/client.go:18-45`
- Create: `internal/confluence/space.go`
- Create: `internal/confluence/space_test.go`

**Interfaces:**
- Consumes: `httpx.Client` (`GetJSON`, `PostJSON`, `PutJSON`, `RewriteToBase`, `BaseURL`), `output.NewError`, `Client.http` in `internal/confluence`.
- Produces (all in package `confluence`):
  - `type SpaceHomepage struct { ID string `json:"id"`; Title string `json:"title,omitempty"` }`
  - `type SpaceSummary struct { ID int64 `json:"id,omitempty"`; Key, Name, Type, Status string; Homepage *SpaceHomepage; URL string }` (all `snake_case` JSON tags)
  - `type SpaceDetails struct { ID int64 `json:"id,omitempty"`; Key, Name, Type, Status, Description string; Homepage *SpaceHomepage; Labels []string; URL string }` (all `snake_case` JSON tags)
  - `type ListSpacesOptions struct { Type, Status string; Limit int; All bool }`
  - `func ValidateNewSpaceKey(key string) error` (code `"invalid_space_key"`, exit `output.ExitUsage`)
  - `func (c *Client) ListSpaces(ctx context.Context, opts ListSpacesOptions) ([]SpaceSummary, bool, error)`
  - `func (c *Client) GetSpace(ctx context.Context, spaceKey string) (*SpaceDetails, error)`
  - `func (c *Client) CreateSpace(ctx context.Context, key, name, description string, private bool) (*SpaceDetails, error)`
  - `func (c *Client) UpdateSpace(ctx context.Context, key, name, description, homepageID string) (*SpaceDetails, error)`

- [ ] **Step 1: Write failing tests in `internal/confluence/space_test.go`**

Write tests covering every method and Review Focus #2 and #3:
1. `TestValidateNewSpaceKey`:
   - Valid: `"A"`, `"DEV"`, `"ds"`, `"Space123"`, `strings.Repeat("a", 255)`.
   - Invalid (`output.ExitCodeOf(err) == output.ExitUsage`, code `"invalid_space_key"`): `""`, `"~user"`, `"DEV-1"`, `"DEV_1"`, `"DEV.1"`, `"DEV 1"`, `"ТЕСТ"`, `strings.Repeat("A", 256)`.
2. `TestListSpacesFiltersAndPagination`:
   - Verify query params `type=global`, `status=current`, `expand=homepage,status`, `limit`, `start`.
   - Set `c.spacesPageSize = 2`: test multi-page fetch across 3 pages returning `more=false`, and hitting `--limit 3` returning `more=true`.
   - **Review Focus #2 (short server chunk + `_links.next`):** Client asks `limit=50`, server returns 2 items per page with `_links.next != ""` -> `ListSpaces` fetches page 2 (`start=2`) and returns all items!
   - **Review Focus #2 (mid-page trim without `_links.next`):** Client asks `limit=2`, server returns 3 items with `_links.next == ""` -> returns 2 items and `more == true`.
   - **Review Focus #2 (empty page with stuck `_links.next`):** Server returns `{"results":[],"_links":{"next":"/rest/api/space?start=0"}}` -> terminates immediately on 1 request, returns non-nil empty slice `[]SpaceSummary{}` and `more == false`.
   - Test `All: true` fetches past default 50 up to available items.
3. `TestGetSpaceGlobalPersonalAndFallback`:
   - Global space `DEV` with `description.plain` containing `\r\n` (normalized to `\n`), `homepage` (`id`, `title`), `metadata.labels.results`, `_links.webui` rehosted with context path `/confluence`.
   - Personal space `~jdoe`: verify exact request `r.URL.Path == "/rest/api/space/~jdoe"` and `expand=description.plain,homepage,metadata.labels,status`.
   - Unexpanded homepage fallback: `"homepage": {}` + `"_expandable": {"homepage": "/rest/api/content/777"}` -> `Homepage: &SpaceHomepage{ID: "777"}`; missing `_links.webui` -> fallback URL `<base>/display/<escapedKey>`; empty labels -> non-nil `[]string{}` (marshals as `[]`).
   - HTTP 404 -> `ExitNotFound`, 401 -> `ExitPermission`, 500 -> `ExitNetwork`.
4. `TestCreateSpacePublicPrivateAndHomepageFallback`:
   - `private=false` -> `POST /rest/api/space`; `private=true` -> `POST /rest/api/space/_private`.
   - Verify request body always contains `key`, `name`, `description.plain.{value, representation:"plain"}` (even when `description == ""`).
   - Direct response with expanded `homepage` -> zero follow-up GET requests, returns `homepage.id` and `homepage.title`.
   - Response without expanded `homepage` (only `_expandable.homepage: "/rest/api/content/555"`) -> performs follow-up `GET /rest/api/space/DEV?...` and returns enriched `Homepage{ID:"555", Title:"Home"}`.
   - **Review Focus #3 (follow-up GET fails with HTTP 503):** `CreateSpace` still returns `err == nil` with `Key: "DEV"` and `Homepage: &SpaceHomepage{ID: "555"}` from `_expandable.homepage`!
   - Response with empty `key` -> `ExitError`, code `"invalid_response"`.
5. `TestUpdateSpacePayloadAndPersonalKey`:
   - Name + description update without homepage change (`homepageID == ""`): verify `PUT /rest/api/space/DEV` body has `key`, `name`, `description.plain.{value, representation:"plain"}` and does **NOT** contain `"homepage"` key.
   - Clearing description (`description == ""`): verify `description.plain.value == ""` and `"description"` is NOT `null`.
   - Changing homepage (`homepageID == "888"`): verify `PUT` body includes `"homepage": {"id": "888"}`.
   - Personal space update (`key == "~jdoe"`): verify path `/rest/api/space/~jdoe`.
   - Response with empty `key` -> `ExitError`, code `"invalid_response"`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/confluence -run "TestValidateNewSpaceKey|TestListSpaces|TestGetSpace|TestCreateSpace|TestUpdateSpace"`
Expected: FAIL (`undefined: ValidateNewSpaceKey`, etc.)

- [ ] **Step 3: Add `SpaceHomepage`, `SpaceSummary`, `SpaceDetails` to `internal/confluence/types.go` and `spacesPageSize` to `internal/confluence/client.go`**

- In `internal/confluence/types.go`, leave `Space` (lines 19–23) unchanged; add `SpaceHomepage`, `SpaceSummary`, `SpaceDetails` with exact `snake_case` JSON tags matching the Interfaces block above.
- In `internal/confluence/client.go`, add constants `defaultSpacePage = 50`, `maxAllSpaces = 2000`, `spaceListExpand = "homepage,status"`, `spaceGetExpand = "description.plain,homepage,metadata.labels,status"`, and field `spacesPageSize int` initialized to `defaultSpacePage` in `New`.

- [ ] **Step 4: Implement `internal/confluence/space.go`**

Implement `ValidateNewSpaceKey`, `ListSpacesOptions`, `ListSpaces`, `GetSpace`, `CreateSpace`, `UpdateSpace`, plus internal `rawSpace` unmarshaling and `parseRawSpaceSummary` / `parseRawSpaceDetails` / `extractExpandableContentID` helpers:
- `newSpaceKeyRe = regexp.MustCompile("^[A-Za-z0-9]{1,255}$")`.
- `extractExpandableContentID(raw string) string`: match trailing `/content/<digits>` (ignoring query params) and return `<digits>` or `""`.
- Normalize description newlines via `strings.ReplaceAll(raw.Description.Plain.Value, "\r\n", "\n")`.
- In `ListSpaces`: track `trimmedMidPage := false`; when `len(out) >= maxItems` with remaining results in `page.Results`, set `trimmedMidPage = true` and break; stop loop when `len(page.Results) == 0` or `(len(page.Results) < want && !lastHadNext)`; return `more = len(out) >= maxItems && (lastHadNext || trimmedMidPage)`.
- In `CreateSpace`: only do best-effort follow-up `c.GetSpace(ctx, parsed.Key)` when `parsed.Homepage == nil || parsed.Homepage.ID == "" || parsed.Homepage.Title == ""`.

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test -race ./internal/confluence/...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/confluence/types.go internal/confluence/client.go internal/confluence/space.go internal/confluence/space_test.go
git commit -m "feat(confluence): add space types, validation, and REST client methods"
```

---

### Task 3: CLI Read Commands (`wiki space list`, `wiki space get`) & `-o` Wiring

**Files:**
- Create: `internal/cli/wiki_space.go`
- Modify: `internal/cli/wiki.go:19-82`
- Modify: `internal/cli/root.go:191-196`
- Create: `internal/cli/wiki_space_test.go`

**Interfaces:**
- Consumes:
  - `profile.ParseConfluenceSpaceTarget(raw string) (profile.ConfluenceSpaceTarget, error)` (Task 1)
  - `confluence.ListSpacesOptions`, `confluence.SpaceSummary`, `confluence.SpaceDetails`, `(*confluence.Client).ListSpaces`, `(*confluence.Client).GetSpace` (Task 2)
  - Existing `app.resolveWiki`, `app.writer`, `output.FormatHeader`, `output.Table`, `output.Truncate`, `output.MarshalEnvelopeIndented`, `config.DisplayHost`.
- Produces:
  - `func newWikiSpaceCmd(a *app) *cobra.Command` wired into `newWikiCmd`
  - `func (a *app) resolveWikiSpace(ctx context.Context, rawTarget string) (profile.Resolved, *config.Config, *confluence.Client, profile.ConfluenceSpaceTarget, error)`
  - `func formatSpaceHomepage(hp *confluence.SpaceHomepage) string` (reused by Task 4)

- [ ] **Step 1: Write failing CLI tests for `wiki space list` and `wiki space get` in `internal/cli/wiki_space_test.go`**

Create a synthetic `wikiSpaceTestServer` (in-memory spaces map containing global `DEV`, archived `OLD`, and personal `~jdoe`, plus pages map and mutation recorder for reuse in Task 4) and tests:
1. `TestWikiSpaceListTextJSONFiltersPaginationAndOutputFile`:
   - Default `atlctl wiki space list`: exit `0`, header `[personal · ...]`, table headers `KEY`, `TYPE`, `STATUS`, `NAME`, `HOMEPAGE`, rows for `DEV` (showing `100` in `HOMEPAGE`) and `~jdoe`, `total shown: 2`.
   - `--type personal` and `--status archived` pass exact query params and filter output; empty result prints `No spaces found.` and `--json` returns `"spaces": []` (not `null`).
   - `--limit 1`: prints `note: showing first 1 spaces; more exist` to stderr and `--json` sets `"truncated": true`, `"schema_version": 1`.
   - `--all`: fetches all spaces without `truncated`.
   - `-o FILE` in text mode and `--json` mode: writes file with `0600` perms, prints `written: <path>` / `{"written": ..., "bytes": ...}` to stdout.
   - Invalid `--type foo`, invalid `--status foo`, invalid `--limit 0`: exit `2` (`invalid_type`, `invalid_status`, `invalid_limit`), 0 HTTP requests.
2. `TestWikiSpaceGetGlobalPersonalURLAndOutputFile`:
   - `atlctl wiki space get DEV`: exit `0`, header, `Space DEV: Development`, `Type: global | Status: current`, `Homepage: 100 (Home)`, `Labels: engineering, docs`, `URL: ...`, `---\nDevelopment space description.`.
   - `atlctl wiki space get ~jdoe`: exit `0`, verifies server saw `/rest/api/space/~jdoe`; when description is empty prints `Description: —` (no `---`); when homepage is nil prints `Homepage: —`; when labels empty prints `Labels: —`.
   - `atlctl wiki space get <wiki2URL>/display/DEV` with two profiles and no default: selects profile 2 via URL rule #2!
   - `--json`: `schema_version: 1`, `data.key`, `data.homepage`, `data.labels` (`[]`, never `null`), `data.description`, `data.url`.
   - `-o FILE`: text and `--json` write full output to file.
   - Missing space `NOPE`: exit `4`; invalid target `DEV:Home`: exit `2`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/cli -run "TestWikiSpaceList|TestWikiSpaceGet"`
Expected: FAIL (`unknown command "space" for "atlctl wiki"`)

- [ ] **Step 3: Implement `wiki space`, `list`, `get`, and wiring**

- In `internal/cli/root.go:191-196`: add `"atlctl wiki space list": true` and `"atlctl wiki space get": true` to `outputFlagSupportedCommands`.
- In `internal/cli/wiki.go:19-82`: add `newWikiSpaceCmd(a)` to `cmd.AddCommand(...)` and mention `spaces` in `wiki` `Short`/`Long`.
- In `internal/cli/wiki_space.go`:
  - `newWikiSpaceCmd(a)` adding `newWikiSpaceListCmd(a)` and `newWikiSpaceGetCmd(a)`.
  - `resolveWikiSpace(ctx, rawTarget)` parsing `profile.ParseConfluenceSpaceTarget(rawTarget)` and resolving `profile.ProductConfluence` with `TargetURL: target.RawURL`.
  - `newWikiSpaceListCmd(a)`:
    - Flags: `--type`, `--status`, `--limit` (default `50`), `--all` (default `false`).
    - Normalize `--type` and `--status` via `strings.ToLower(strings.TrimSpace(...))`; validate `--type` (`global|personal`), `--status` (`current|archived`), and `cmd.Flags().Changed("limit") && limit <= 0`.
    - Emit stderr note `note: showing first %d spaces; more exist\n` when `more == true`.
    - Format text table (`KEY`, `TYPE`, `STATUS`, `NAME`, `HOMEPAGE`) via `formatWikiSpaceListText`; JSON payload `{"spaces": items}` (plus `"truncated": true` when `more`); support `-o FILE` via `w.WriteToFile`.
  - `newWikiSpaceGetCmd(a)`:
    - `Use: "get TARGET"`, `Args: cobra.ExactArgs(1)`.
    - Format card via `formatWikiSpaceGetText` (`Space KEY: Name`, `Type: ... | Status: ...`, `Homepage: ...`, `Labels: ...`, `URL: ...`, then `---\n<desc>\n` or `Description: —\n`); JSON payload `space` directly; support `-o FILE` via `w.WriteToFile`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/cli -run "TestWikiSpaceList|TestWikiSpaceGet"`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli/root.go internal/cli/wiki.go internal/cli/wiki_space.go internal/cli/wiki_space_test.go
git commit -m "feat(cli): add atlctl wiki space list and get commands"
```

---

### Task 4: CLI Write Commands (`wiki space create`, `wiki space update`) & Safety/Canary Tests

**Files:**
- Modify: `internal/cli/wiki_space.go`
- Modify: `internal/cli/wiki_space_test.go`

**Interfaces:**
- Consumes:
  - `confluence.ValidateNewSpaceKey`, `(*confluence.Client).GetSpace`, `(*confluence.Client).CreateSpace`, `(*confluence.Client).UpdateSpace` (Task 2)
  - `app.resolveWikiSpace`, `formatSpaceHomepage` (Task 3)
  - Existing `app.resolveWiki`, `app.fetchWikiPage`, `app.executeWrite`, `requirePageContent`, `readTextInput`, `formatQuotedBody`, `safety.CheckReadOnly`, `safety.UnifiedDiff`, `safety.DefaultDiffMaxLines`, `safety.WriteResult`, `profile.ParseConfluenceTarget`.
- Produces:
  - `atlctl wiki space create` and `atlctl wiki space update TARGET` wired into `newWikiSpaceCmd`.

- [ ] **Step 1: Write failing tests for `wiki space create` and `wiki space update` in `internal/cli/wiki_space_test.go`**

Extend `wikiSpaceTestServer` to support `POST /rest/api/space`, `POST /rest/api/space/_private`, `PUT /rest/api/space/{key}`, `GET /rest/api/content/{id}`, `GET /rest/api/content?spaceKey=...&title=...`, `/x/<tiny>` redirect, `failMutate` (t.Errorf if any POST/PUT arrives without `--yes`), `failWriteStatus`, and `failGetStatus`. Add tests:
1. `TestWikiSpaceCreateValidationGuardsPreviewAndApply`:
   - Invalid `--key` (`~user`, `DEV-1`, `""`, >255 chars) -> exit `2`, 0 HTTP calls.
   - Missing `--name` or conflicting `--description` + `--description-file` -> exit `2`, 0 HTTP calls.
   - `read_only: true` -> exit `5`, 0 HTTP calls (before pre-check & preview).
   - Duplicate key (`--key DEV`) -> exit `6` (`space_already_exists`), 0 POSTs.
   - Non-404 pre-check error: server returns 403 -> exit `5`; server returns 500 -> exit `7` (must not be swallowed as "available").
   - Preview without `--yes` (text & `--json`): exit `10`, 0 POSTs, JSON `data.preview == true`, `data.operation`, `data.target`, `data.changes`, `data.warnings` (`[]`).
   - `--yes` public space with `--description-file` (file and `-` stdin): `POST /rest/api/space`, exit `0`, stdout shows `Created space NEW1: New Space`, `Homepage: 500 (New Space Home)`, `URL: ...`; JSON `data.result.homepage.id == "500"`.
   - `--yes --private`: hits `POST /rest/api/space/_private`, stdout shows `Created private space`, journal entry has `"command":"wiki space create"`, `"private":true`, `"homepage_id":"500"`.
   - `-o FILE` on `create` -> exit `2` (`unsupported_output_flag`).
2. `TestWikiSpaceUpdateValidationNoOpPreviewApplyAndCrossInstance`:
   - No update flags -> exit `2` (`no_updates`); `--name ""` -> exit `2` (`invalid_name`); `--homepage ""` -> exit `2` (`invalid_homepage`).
   - `read_only: true` -> exit `5`, 0 HTTP calls.
   - Missing space `NOPE` -> exit `4`.
   - `--homepage` belonging to another space (`OLD` page ID) -> exit `2` (`homepage_wrong_space`), 0 PUTs; `--homepage` pointing to a `blogpost` -> exit `2` (`not_a_page`), 0 PUTs.
   - Cross-instance URL mismatch (`<wiki1>/display/DEV --homepage <wiki2>/pages/viewpage.action?pageId=200`): exit `3`, JSON `error.code == "cross_instance_homepage"`, message does NOT mention `"moves"`.
   - Asymmetric URL with ambiguous profile (two profiles, no default: `DEV --homepage <wiki2>/pages/viewpage.action?pageId=200`): exit `3`, JSON `error.code == "profile_unresolved"`.
   - **Review Focus #4 (no-op with CRLF vs LF):** Server holds `"Line 1\r\nLine 2"`, user passes `--description "Line 1\nLine 2"` -> exit `0`, stdout contains `No changes.`, JSON `data.result.changed == false`, `data.journal == false`, 0 PUTs, no journal file created.
   - **Review Focus #4 (trailing-newline-only edit):** Server holds `"Line 1"`, user passes `--description $'Line 1\n'` -> preview exits `10` with `(description whitespace/newline change)`, `--yes` sends `PUT` and exits `0`.
   - Preview without `--yes` (name + description + homepage changes, text & `--json`): exit `10`, 0 PUTs, shows `Name: ... -> ...`, `Homepage: ... -> ...`, unified diff of description, JSON `preview: true`.
   - `--yes` name-only update: sends `PUT /rest/api/space/DEV` with preserved existing `description.plain.value` and NO `"homepage"` field in JSON payload.
   - `--yes` clearing description (`--description ""`): sends `description.plain.value == ""` (not `null`).
   - **Review Focus #5 (`SPACE:Title` and `/x/<tiny>` homepage target + case-insensitive space key + unexpanded PUT response):** `atlctl wiki space update dev --homepage 'DEV:Overview' --yes` and `--homepage <base>/x/AbCd12 --yes` succeed, validate space case-insensitively, send `"homepage":{"id":"101"}`, and print `Homepage: 101 (Overview)` even when mock PUT response omits `homepage`.
   - Personal space `~jdoe` update -> hits `PUT /rest/api/space/~jdoe`, exit `0`.
   - `-o FILE` on `update` -> exit `2` (`unsupported_output_flag`).
3. `TestWikiSpaceWriteCanaryNoTokenOrDescriptionLeaks`:
   - Run `create` and `update` with `--yes --debug --json` using a canary PAT and secret description marker: assert neither leaks to stdout, stderr, or `journal.jsonl` on success AND on HTTP 400 / HTTP 500 responses that echo the `Authorization` header (and assert `"result":"error"` is journaled on failed `--yes` calls).

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/cli -run "TestWikiSpaceCreate|TestWikiSpaceUpdate|TestWikiSpaceWriteCanary"`
Expected: FAIL (`unknown command "create"` / `"update"`)

- [ ] **Step 3: Implement `resolveWikiSpaceWithHomepage`, `newWikiSpaceCreateCmd`, and `newWikiSpaceUpdateCmd` in `internal/cli/wiki_space.go`**

Wire both into `newWikiSpaceCmd(a)`:
- `resolveWikiSpaceWithHomepage(ctx, rawSpace, rawHomepage)`:
  - Parse `spaceTarget` via `profile.ParseConfluenceSpaceTarget(rawSpace)` and `hpTarget` via `profile.ParseConfluenceTarget(rawHomepage)`.
  - Resolve `spaceReq` via `resolver.Resolve(ctx, ...)` (so ambiguous bare key fails with `profile_unresolved`, exit `3`).
  - If `hpTarget.RawURL != ""`: resolve `hpReq` via `resolver.Resolve(ctx, ...)`; if `res2.InstanceURL != res1.InstanceURL`, return `output.NewError(output.ExitConfig, "cross_instance_homepage", fmt.Sprintf("space and homepage belong to different Confluence instances (%s vs %s); cannot set a homepage from another instance", config.DisplayHost(res1.InstanceURL), config.DisplayHost(res2.InstanceURL)), "verify both the space and homepage page belong to the same Confluence instance")`.
  - Log debug, `profile.RequireToken`, construct `confluence.Client`.
- `newWikiSpaceCreateCmd(a)`:
  - Flags: `--key`, `--name`, `--description`, `--description-file`, `--private`.
  - Exact validation order from Spec §5.3: validate key/name/description/UTF-8 -> `resolveWiki(ctx, "")` -> `safety.CheckReadOnly` -> `cc.GetSpace(ctx, key)` pre-check (nil -> `ExitConflict` `"space_already_exists"`, non-404 -> propagate error, 404 -> proceed) -> `a.executeWrite` (`command: "wiki space create"`, `target: key`, journal `details: {"space_key", "private", "homepage_id"}`).
- `newWikiSpaceUpdateCmd(a)`:
  - Flags: `--name`, `--description`, `--description-file`, `--homepage`.
  - Exact order from Spec §5.3: require ≥1 flag (`no_updates`), validate non-empty `--name`/`--homepage` and UTF-8 description -> resolve space (and homepage if set) -> `safety.CheckReadOnly` -> `cc.GetSpace` -> if `--homepage` fetch page via `fetchWikiPage`, check `requirePageContent`, check `strings.EqualFold(hpPage.Space.Key, cur.Key)` (`homepage_wrong_space`, exit `2`) -> no-op check (`No changes.`, exit `0`, `WriteResult{..., Journal: false}`) -> build diff preview (`safety.UnifiedDiff`, fallback `(description whitespace/newline change)` when `descChanged && diffText == ""`) -> `a.executeWrite` (`command: "wiki space update"`, `target: cur.Key`, journal `details: {"space_key", "fields"}`; if `updated.Homepage == nil && newHomepageID != ""`, populate `&confluence.SpaceHomepage{ID: newHomepageID, Title: newHomepageTitle}`, and if `updated.Homepage != nil && updated.Homepage.Title == "" && updated.Homepage.ID == newHomepageID`, fill `updated.Homepage.Title = newHomepageTitle`).

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/cli -run "TestWikiSpace"`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli/wiki_space.go internal/cli/wiki_space_test.go
git commit -m "feat(cli): add atlctl wiki space create and update commands"
```

---

### Task 5: Skills, Host Permissions, README & Full Verification

**Files:**
- Modify: `skills/cli/SKILL.md`
- Modify: `skills/cli/references/wiki.md`
- Modify: `skills/cli/references/safety.md`
- Modify: `skills/cli/references/output.md`
- Modify: `README.md`

**Interfaces:**
- Consumes: Final CLI command names, flags, exit codes, and `-o` support from Tasks 1–4.
- Produces: Updated agent skills, all 4 host permission recipes (Claude Code, Google Antigravity, Codex CLI, OpenCode v2), and README command reference passing `tests/opencode/plugin.test.mjs` and `agy plugin validate .`.

- [ ] **Step 1: Update `skills/cli/SKILL.md`, `skills/cli/references/wiki.md`, `skills/cli/references/output.md`, and `README.md`**

- `skills/cli/SKILL.md`:
  - Add `spaces` to frontmatter `description`.
  - Under `Quick Recipes -> Read -> Wiki`: add `wiki space list` and `wiki space get KEY`.
  - Under `Quick Recipes -> Write`: add `wiki space create --key K --name N [--private]` and `wiki space update TARGET [--name N] [--description T] [--homepage TARGET]`.
- `skills/cli/references/wiki.md`:
  - Add space URL targets under `Supported Targets` (`<base>/display/SPACE`, `<base>/spaces/SPACE[/overview]`, `<base>/spaces/viewspace.action?key=SPACE`, `<base>/rest/api/space/SPACE`).
  - Add `## Spaces (Read & Write)` section with examples for `list`, `get` (including `~user`), `create` (including `--private` and passing returned `homepage.id` to `wiki page create --parent`), and `update` (including `--homepage` and no-op).
- `skills/cli/references/output.md`:
  - Add `wiki space list` and `wiki space get` to the `-o FILE` bullet listing full-output commands.
- `README.md`:
  - Add `wiki space list`, `wiki space get` under Confluence Read and `wiki space create`, `wiki space update` under Confluence Write.

- [ ] **Step 2: Update all 4 host permission recipes in `skills/cli/references/safety.md`**

- **Claude Code (`allow`):** add `"Bash(atlctl wiki space list*)"` (no space before `*` so bare `atlctl wiki space list` matches) and `"Bash(atlctl wiki space get *)"`.
- **Google Antigravity (`allow`):** add `"command(atlctl wiki space list)"` and `"command(atlctl wiki space get)"`, and list them in the `-o FILE` note below the block.
- **OpenAI Codex CLI:** add `prefix_rule(..., decision="allow")` for `["atlctl", "wiki", "space", "list"]` and `["atlctl", "wiki", "space", "get"]`; add `prefix_rule(..., decision="prompt")` for `["atlctl", "wiki", "space", "create"]` and `["atlctl", "wiki", "space", "update"]`; update the `-o FILE` note below the block.
- **OpenCode v2:** add `{ "action": "shell", "resource": "atlctl wiki space list *", "effect": "allow" }` and `{ "action": "shell", "resource": "atlctl wiki space get *", "effect": "allow" }` before the trailing `--yes`/`-y`/`-o` `ask` rules.

- [ ] **Step 3: Run the full repository verification suite (`AGENTS.md`)**

Run each check and verify passing output:
1. `gofmt -l .` — expected: empty output
2. `go vet ./...` — expected: exit 0, no issues
3. `golangci-lint run` — expected: exit 0, 0 issues
4. `go test -race ./...` — expected: exit 0, all packages PASS
5. `CGO_ENABLED=0 go build ./cmd/atlctl` — expected: exit 0 (`/atlctl` is listed in `.gitignore`)
6. `node --test tests/opencode/plugin.test.mjs` — expected: exit 0, all tests PASS
7. `agy plugin validate .` — expected: exit 0 (valid)

- [ ] **Step 4: Commit documentation updates**

```bash
git add skills/cli/SKILL.md skills/cli/references/wiki.md skills/cli/references/safety.md skills/cli/references/output.md README.md
git commit -m "docs: document atlctl wiki space commands and host permissions"
```
