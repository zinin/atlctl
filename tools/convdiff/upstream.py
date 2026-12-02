#!/usr/bin/env python3
"""Dev-only bridge invoking upstream mcp-atlassian==0.24.8 BasePreprocessor.process_html_content.

Reads Confluence storage XHTML from stdin and writes Markdown to stdout (§16.3).
Run via: uvx --from mcp-atlassian==0.24.8 python tools/convdiff/upstream.py
"""

import os
import sys

from mcp_atlassian.preprocessing.base import BasePreprocessor


def main() -> None:
    raw = sys.stdin.read()
    base_url = os.environ.get("CONVDIFF_BASE_URL", "https://wiki.example.com")
    space_key = os.environ.get("CONVDIFF_SPACE_KEY", "DEV")
    preprocessor = BasePreprocessor(base_url=base_url)
    _, processed_markdown = preprocessor.process_html_content(raw, space_key=space_key)
    sys.stdout.write(processed_markdown)


if __name__ == "__main__":
    main()
