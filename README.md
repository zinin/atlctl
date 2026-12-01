# atlctl

Command-line tool and agent skills for Jira and Confluence Data Center.

**Status:** early design, nothing to install yet.

## Goals

- Give coding agents (Claude Code, Codex, Google Antigravity and others) what they need from Jira and Confluence Data Center through a shell command, without an MCP server.
- Work with several unrelated Jira and Confluence instances and pick the right one for each project.
- Download attachments straight to disk, keeping file contents out of the model's context; upload and delete them too.
- Ship as one self-contained binary for Linux, macOS and Windows.

atlctl takes [mcp-atlassian](https://github.com/sooperset/mcp-atlassian) (MIT) as its reference implementation.

Jira and Confluence are trademarks of Atlassian. atlctl is not affiliated with or endorsed by Atlassian.

## License

[MIT](LICENSE)
