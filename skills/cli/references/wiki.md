# Confluence Data Center Commands

## Supported Targets

- Numeric page ID: `123456`
- Space and exact title: `SPACE:Page Title` (personal spaces start with `~`, e.g. `~user:My Note`)
- View URL: `<base>/pages/viewpage.action?pageId=N` or `?spaceKey=S&title=T`
- Display URL: `<base>/display/SPACE/Title+With+Pluses`
- Modern URL: `<base>/spaces/SPACE/pages/N/...`
- Short link: `<base>/x/<tiny>`
- Attachment download URL: `<base>/download/attachments/N/<filename>`

## Reading Pages

```bash
atlctl wiki page get 123456
atlctl wiki page get 'DEV:Architecture'
atlctl wiki page get 123456 --format storage -o page.xml
atlctl wiki page get 123456 --format md -o page.md
atlctl wiki page get 123456 --version 5
atlctl wiki page get 123456 --json
```

- Default `--format md` renders clean Markdown without HTML metadata comments or raw HTML tables.
- With `-o FILE`, `wiki page get` writes **only the body** to `FILE` and prints page metadata + `body: <path> (<bytes>, <lines>, <format>)` to stdout. Use `-o` for large pages.
- An empty page prints `(empty page)` (not an error).

## Searching Confluence (CQL)

```bash
atlctl wiki search --text "backup strategy" --space "~user"
atlctl wiki search --title "api-gateway" --type page
atlctl wiki search 'space = DEV AND label = runbook' --limit 50
```

Tip: Confluence CQL tokenizes hyphenated words; when searching for hyphenated page names, prefer `--title` (`title ~ "..."`).

## Child Pages and Comments

```bash
atlctl wiki page children 123456
atlctl wiki page children 123456 --all
atlctl wiki comment list 123456 --limit 100
```

Note: `wiki page children` returns API order, which may differ from manual sidebar order in the browser. `wiki comment list` shows both `footer` and `inline` comments with thread `parent_id` and Markdown bodies.

## Attachments

```bash
atlctl wiki attachment list 123456
atlctl wiki attachment download 123456
atlctl wiki attachment download 123456 --only image/,.pdf
atlctl wiki attachment download https://wiki.example.com/download/attachments/123456/diagram.png
```

Files download to `<git-root>/docs/wiki-attachments/<pageId>-<slug>/`. Confluence JPEG recompression (chunked response without `Content-Length`) is handled cleanly with status `rebuilt`. Always tell the user the directory where files were written.
