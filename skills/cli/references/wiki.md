# Confluence Data Center Commands

## Supported Targets

Page targets:
- Numeric page ID: `123456`
- Space and exact title: `SPACE:Page Title` (personal spaces start with `~`, e.g. `~user:My Note`)
- View URL: `<base>/pages/viewpage.action?pageId=N` or `?spaceKey=S&title=T`
- Display URL: `<base>/display/SPACE/Title+With+Pluses`
- Modern URL: `<base>/spaces/SPACE/pages/N/...`
- Short link: `<base>/x/<tiny>`
- Attachment download URL: `<base>/download/attachments/N/<filename>`

Space targets (`wiki space get`, `wiki space update`; space URLs also work with `profile resolve`):
- Space key: `DEV` (global) or `~user` (personal; quote `'~user'` in shells so `~` is not expanded)
- Space URLs: `<base>/display/SPACE`, `<base>/spaces/SPACE[/overview]`, `<base>/spaces/viewspace.action?key=SPACE`, `<base>/rest/api/space/SPACE`

## Reading Pages & Versions

```bash
atlctl wiki page get 123456
atlctl wiki page get 'DEV:Architecture'
atlctl wiki page get 123456 --format storage -o page.xml
atlctl wiki page get 123456 --format md -o page.md
atlctl wiki page get 123456 --version 5
atlctl wiki page get 123456 --json
atlctl wiki page versions 123456 --limit 20
```

- Default `--format md` renders clean Markdown without HTML metadata comments or raw HTML tables.
- Every `wiki page get` reports `Markdown editable: yes` or `no (<reasons>)` — appending `; first diff at <location>: before <before> | after <after>` when canonical trees diverge (and `markdown_editable`, optional `markdown_editable_reasons`, and optional `markdown_editable_diff` in JSON, omitted if conversion stops earlier such as on `unsafe link scheme`), computed by verifying whether the page round-trips losslessly through Markdown.
- With `-o FILE`, `wiki page get` writes **only the body** to `FILE` and prints metadata + `body: <path> (<bytes>, <lines>, <format>)` to stdout. Use `-o` for large pages or before editing.
- An empty page prints `(empty page)` (not an error).

## Searching Confluence (CQL)

```bash
atlctl wiki search --text "backup strategy" --space "~user"
atlctl wiki search --title "api-gateway" --type page
atlctl wiki search 'space = DEV AND label = runbook' --limit 50
```

Tip: Confluence CQL tokenizes hyphenated words; when searching for hyphenated page names, prefer `--title` (`title ~ "..."`).

## Child Pages & Comments (Read)

```bash
atlctl wiki page children 123456
atlctl wiki page children 123456 --all
atlctl wiki comment list 123456 --limit 100
```

Note: `wiki page children` returns API order, which may differ from manual sidebar order in the browser. `wiki comment list` shows both `footer` and `inline` comments with thread `parent_id` and Markdown bodies.

## Editing & Creating Pages (Write)

Always run write commands **without `--yes`** first (exit code `10`), show the preview/diff to the user, and apply with `--yes` only after confirmation.

### Safe Storage Edit Workflow (works for every page, including macros/tables)

```bash
# 1. Export current storage XHTML and note the Version number
atlctl wiki page get 123456 --format storage -o page.xml

# 2. Edit page.xml locally, then preview canonicalized XHTML diff (exit 10)
atlctl wiki page update 123456 --base-version 12 --body-file page.xml --message "Update section"

# 3. Apply after user confirmation
atlctl wiki page update 123456 --base-version 12 --body-file page.xml --message "Update section" --yes
```

### Editing via Markdown (only when `Markdown editable: yes`)

```bash
# 1. Export current page as Markdown and note the Version number
atlctl wiki page get 123456 --format md -o page.md

# 2. Edit page.md locally, then preview diff (exit 10)
atlctl wiki page update 123456 --base-version 12 --body-file page.md

# 3. Apply after user confirmation
atlctl wiki page update 123456 --base-version 12 --body-file page.md --yes
```

- **Why a page may fail `Markdown editable`:** pages containing macros other than `code` and the `info`/`note`/`warning`/`tip`/`panel`/`expand` callouts, macro parameters other than code `language` and callout `title`, merged cells (`colspan`/`rowspan`), `colgroup` column widths, nested tables, page layouts, inline comments, template placeholders, image attributes other than `ac:alt`, dates (`time`), emoticons, `pre`, `u`/`sub`/`sup`, custom text colors/styling, or markup whose canonical form changes on round-trip cannot be edited losslessly via Markdown.
- **Reading first-diff diagnostics:** when round-trip verification fails because canonical trees diverge, both `wiki page get` and `wiki page update --format md` (`exit 6`) pinpoint the first canonical mismatch as `first diff at <location>: before <before> | after <after>` (for example, `first diff at section "Overview" > macro "toc" 1: before <ac:structured-macro ac:name="toc"/> | after <p><em>[toc]</em></p>`). In `--json`, this optional field appears under `markdown_editable_diff` (`wiki page get`) or `error.details.first_diff` (`wiki page update`), and is omitted if conversion stops before tree comparison (such as on `unsafe link scheme`).
- **Recovery paths when `Markdown editable: no (...)`:**
  1. **Preserve existing Confluence markup (recommended):** export raw storage XHTML (`atlctl wiki page get TARGET --format storage -o page.xml`), edit `page.xml`, and apply with `wiki page update TARGET --base-version N --body-file page.xml`.
  2. **Intentionally overwrite the whole page from Markdown:** pass `--replace-body` (see below) if removing macros or non-Markdown formatting is desired.
- Invisible editor attributes (`ac:macro-id`, `ac:schema-version`, `ac:local-id`, `ac:task-id`, etc.) and empty paragraphs may be normalized away on Markdown edits.
- If the canonical body and title match the server's current page, `wiki page update` prints `No changes.` and exits `0` without sending a PUT.
- If someone edited the page after version `N`, `--base-version N` fails with exit code `6`; re-read and re-apply.

### Replacing a Page Body from Markdown (`--replace-body`)

```bash
# 1. Preview canonical storage XHTML diff and removed macros/elements warnings (exit 10)
atlctl wiki page update 123456 --base-version 12 --body-file page.md --replace-body

# 2. Apply after user confirmation
atlctl wiki page update 123456 --base-version 12 --body-file page.md --replace-body --yes
```

- Valid **only** with `--format md` (explicit `--format md` or inferred from `.md`/`.markdown`; combining `--replace-body` with `--format storage` exits `2`).
- Skips the Markdown round-trip check and overwrites the entire page body from Markdown, while keeping `--base-version`, `read_only`, duplicate-title detection, `No changes.` no-op detection, preview/`--yes`, and `journal.jsonl` logging (`replace_body: true`) enforced.
- Preview always renders a **canonical storage XHTML diff** (not a Markdown diff) and lists warnings for every macro or Confluence-only element the replacement will remove (e.g., `will remove macro "toc" (1)`, `will remove table column widths (colgroup) (1)`).

### Markdown Syntax for Confluence Links, Attachments & Macros

- **Confluence page links:** `[Architecture](https://wiki.example.com/display/DEV/Architecture)` (URL-encode spaces as `+` or `%20`; uses the instance base URL, or `--base-url`/`--profile` in `wiki convert`, to emit `<ac:link><ri:page .../></ac:link>`).
- **Attachment links (no `pageId` required):** `[Spec PDF](attachment:spec.pdf)` or `[report.pdf](attachment:report.pdf)`. Works on `wiki page create` (before a page ID exists), `wiki page update`, and offline `wiki convert`. Percent-encode spaces and Markdown-active punctuation (`%`, `(`, `)`, `#`, `?`), e.g. `attachment:spec%20%28v2%29.pdf`; non-ASCII UTF-8 characters stay readable (`attachment:отчёт.pdf`). Legacy `<base>/download/attachments/<pageId>/<file>` URLs are still accepted on input.
- **Attachment images:** `![Architecture diagram](attachment:diagram.png)`. Bare filenames (`![alt](diagram.png)`) and legacy `/download/attachments/<pageId>/<file>` URLs are also accepted on input. `wiki page get --format md` and `wiki convert --to md` always emit `attachment:<filename>` for both attachment links and images.
- **User mentions:** `[@Display Name](user:username)` (offline `wiki convert --to md` emits `[@user](user:key:<userkey>)` when only `ri:userkey` is present).
- **Callout macros:** blockquotes starting with `> [!info]`, `> [!note]`, `> [!warning]`, `> [!tip]`, `> [!panel]`, or `> [!expand]` (optional title on the first line).

### Create, Move, Restore, Delete Pages

```bash
# Create (format inferred from .md vs .xml/.html/.storage, or pass --format)
# Markdown bodies can reference other Confluence pages and future attachments via attachment: links/images:
#   See [Architecture](https://wiki.example.com/display/DEV/Architecture), [spec.pdf](attachment:spec.pdf), and ![Diagram](attachment:diagram.png).
atlctl wiki page create --parent 654321 --title "New Runbook" --body-file runbook.md
atlctl wiki page create --parent 654321 --title "New Runbook" --body-file runbook.md --yes
atlctl wiki attachment upload 789012 spec.pdf diagram.png         # preview attachment upload to the created page ID
atlctl wiki attachment upload 789012 spec.pdf diagram.png --yes   # apply after confirmation

atlctl wiki page create --space DEV --title "Design" --body-file design.xml --yes
# Case-insensitive duplicate titles in the same space exit 6 unless --allow-duplicate-title is passed

# Move (polls Confluence up to 30s to confirm parent & space; exit 7 if unconfirmed — never blindly retry)
atlctl wiki page move 123456 --parent 654321 --position append
atlctl wiki page move 123456 --parent 654321 --yes

# Restore historical version N as a new version (default message: "Restored from version N")
# Refuses a case-insensitive duplicate title in the same space (exit 6) unless --allow-duplicate-title is passed
atlctl wiki page restore 123456 --version 10
atlctl wiki page restore 123456 --version 10 --yes

# Delete (only your own page with 0 children; moves page to space trash)
atlctl wiki page delete 123456
atlctl wiki page delete 123456 --yes
```

## Offline Conversion (`wiki convert`)

Convert between GitHub Flavored Markdown and Confluence storage XHTML locally using the same converter engine as `wiki page get`/`create`/`update`:

```bash
# Markdown -> storage XHTML (from file or stdin)
atlctl wiki convert --to storage guide.md
atlctl wiki convert --to storage guide.md -o page.xml
cat guide.md | atlctl wiki convert --to storage --base-url https://wiki.example.com

# Storage XHTML -> Markdown (from file or stdin)
atlctl wiki convert --to md page.xml --space DEV --base-url https://wiki.example.com --jira-url https://jira.example.com
atlctl wiki convert --to md - < page.xml

# Write raw converted body to file or return structured JSON
atlctl wiki convert --to storage guide.md -o page.xml --json
atlctl wiki convert --to md page.xml --json

# Pull Confluence/Jira base URLs from a local profile without network or token
atlctl wiki convert --to storage guide.md --profile work
```

- **Offline guarantees:** never makes HTTP calls, never requires a token, and does not read `config.yaml` unless `--profile NAME` is explicitly passed on the CLI (ambient `ATLCTL_PROFILE`, `ATLCTL_URL`, `ATLCTL_TOKEN`, and `ATLCTL_PRODUCT` environment variables are ignored).
- **Required flag & input:** `--to storage|md`; reads `[FILE]` or stdin when `[FILE]` is omitted or `-`.
- **Optional context flags:**
  - `--base-url URL`: Confluence base URL for `/display/SPACE/Title` page links and legacy `/download/attachments/` URLs.
  - `--space KEY`: default Confluence space key for same-space page links (used with `--to md`).
  - `--page-id ID`: Confluence page ID for legacy `/download/attachments/<pageId>/<file>` URL resolution (used with `--to storage`).
  - `--jira-url URL`: Jira base URL for rendering `jira` issue macros as links (used with `--to md`).
  - `--profile NAME`: loads `confluence` and `jira` base URLs from `config.yaml` (explicit `--base-url` / `--jira-url` override profile values).
- **Output:** text stdout prints the raw converted body with **no** `[<profile> · <host>]` banner so pipes and redirects work directly. `-o FILE` writes the raw converted body atomically (`0600`) in both text and `--json` modes; stdout reports `written: <path> (<bytes> bytes)` (text) or `{"written": ..., "bytes": ...}` (`--json`). `--json` without `-o` returns `data: {"format": "storage"|"md", "value": "...", "bytes": <n>}`.

## Comments, Labels & Attachments (Write)

```bash
# Each write previews without --yes (exit 10); add --yes only after the user confirms

# Comments (default md; .xml/.html/.xhtml/.storage --body-file implies storage unless --format is given; pass --reply-to COMMENT_ID for threaded replies)
atlctl wiki comment add 123456 --body "Reviewed, looks accurate."
atlctl wiki comment add 123456 --body-file reply.md --reply-to 9001 --yes
atlctl wiki comment delete 9001 --page 123456 --yes    # own comments without replies only

# Labels (lowercase, no whitespace)
atlctl wiki label add 123456 runbook ops --yes
atlctl wiki label remove 123456 ops --yes

# Attachments (download, upload, replace, delete)
atlctl wiki attachment list 123456
atlctl wiki attachment download 123456 --only image/,.pdf
atlctl wiki attachment upload 123456 diagram.png --comment "v1"
atlctl wiki attachment upload 123456 diagram.png --replace --comment "v2" --yes
atlctl wiki attachment delete 123456 att12345 --yes   # own attachments only; re-lists after DELETE
```

Files download to `<git-root>/docs/wiki-attachments/<pageId>-<slug>/`. Confluence JPEG recompression (chunked response without `Content-Length`) is handled cleanly with status `rebuilt`. Always tell the user the directory where files were written. Uploading an attachment with an existing filename exits `6` unless `--replace` is passed.

## Spaces (Read & Write)

```bash
# List spaces (default --limit 50; --all fetches up to 2000; supports --json and -o FILE)
atlctl wiki space list
atlctl wiki space list --type personal
atlctl wiki space list --status archived --json
atlctl wiki space list --all -o spaces.txt

# Get a space card by key, personal ~user key, or space URL (supports --json and -o FILE)
atlctl wiki space get DEV
atlctl wiki space get '~user'
atlctl wiki space get https://wiki.example.com/display/DEV
atlctl wiki space get DEV --json -o space.json

# Create a public or --private space (preview without --yes -> exit 10; existing key -> exit 6)
atlctl wiki space create --key DEV --name "Development" --description "Team docs"
atlctl wiki space create --key DEV --name "Development" --description "Team docs" --yes
atlctl wiki space create --key PRIV --name "Private Docs" --private --yes

# Pass the created homepage.id (printed as Homepage: <id> (<title>) or JSON data.result.homepage.id)
# to create a child page under the new space's home page:
atlctl wiki page create --parent 123456 --title "Onboarding" --body-file onboarding.md --yes

# Update space name, plain-text description, and/or homepage (preview without --yes -> exit 10)
atlctl wiki space update DEV --name "Engineering"
atlctl wiki space update DEV --description-file desc.txt --homepage 123456 --yes
atlctl wiki space update DEV --homepage 'DEV:Overview' --yes
atlctl wiki space update '~user' --description "" --yes
```

- Space keys for `wiki space create` must be 1..255 ASCII letters or digits (`A-Z`, `a-z`, `0-9`, case preserved); existing keys fail with exit code `6`.
- `wiki space list` emits `note: showing first N spaces; more exist` on stderr (and `"truncated": true` in JSON) if pagination stops at `--limit` or the `--all` cap (`2000`).
- `wiki space update` preserves the existing description when `--description`/`--description-file` is omitted (pass `--description ""` to clear it; `--description-file -` reads stdin). `--homepage` accepts a page ID, `SPACE:Title`, or page URL in the same space and Confluence instance.
- If the requested name, description, and homepage already match the server, `wiki space update` prints `No changes.` and exits `0` without sending a PUT.
