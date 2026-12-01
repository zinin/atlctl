# Jira Data Center Commands

All Jira text (descriptions and comments) is returned and sent as **raw Jira wiki markup** — no Markdown conversion.

## Supported Targets

- Issue key: `PROJ-123` (case-insensitive)
- Browse URL: `<base>/browse/PROJ-123` (query/fragment ignored)
- Project URL: `<base>/projects/P/issues/PROJ-123`
- REST URL: `<base>/rest/api/2/issue/PROJ-123`

## Reading Issues

```bash
atlctl jira issue get PROJ-123
atlctl jira issue get PROJ-123 --comments all
atlctl jira issue get PROJ-123 --comments 0
atlctl jira issue get PROJ-123 --fields "Epic Link,customfield_10100"
atlctl jira issue get PROJ-123 --all-fields
atlctl jira issue get PROJ-123 --json
atlctl jira issue get PROJ-123 -o /tmp/issue.txt
```

Default output includes summary, type, status, priority, resolution, assignee, reporter, dates, labels, components, versions, parent, subtasks, links, remote links, attachment metadata table, description, and up to the latest 100 comments in chronological order.

## Searching with JQL

`atlctl jira search` calls Data Center `POST /rest/api/2/search` with `validateQuery: "strict"`.

```bash
atlctl jira search 'project = PROJ AND status != Done ORDER BY updated DESC'
atlctl jira search 'assignee = currentUser()' --limit 100 --start 0 --fields "Epic Link"
atlctl jira search 'text ~ "timeout"' --json
```

Default `--limit` is `50`, maximum `1000`.

## Attachments

```bash
atlctl jira attachment list PROJ-123
atlctl jira attachment download PROJ-123
atlctl jira attachment download PROJ-123 --only image/,.log
atlctl jira attachment download PROJ-123 10501 "screen 1.jpg" --dir ./tmp/att
atlctl jira attachment download PROJ-123 --force
```

Files download straight to `<git-root>/docs/jira-attachments/<KEY>/` (or `<cwd>/docs/jira-attachments/<KEY>/` outside git). Only the metadata table and paths enter stdout; file contents are never printed. Always tell the user the directory where files were written.
