r"""MkDocs hook: turn links that leave docs/ into links to the file on GitHub.

The pages are written to read well on GitHub too, so they link to code and
READMEs with relative paths such as ../go-server/notification-service/README.md.
Those files are not part of the site. This hook rewrites each such link to
https://github.com/<repo>/blob/master/<path> (tree/ for a folder) before the
page is rendered. A link to a folder inside docs/ goes to its README.md page,
or to GitHub when it has none. Other links inside docs/, absolute URLs and
anchors are untouched, and so is anything inside a fenced code block.

It also fixes one difference between GitHub and Python-Markdown tables: GitHub
needs a pipe inside a code span in a table cell escaped (`PUT\|GET`), while
Python-Markdown never splits a cell inside backticks and would show the
backslash. The escape is dropped there before rendering.
"""

from __future__ import annotations

import os
import posixpath
import re

BRANCH = "master"

# [text](target) and [text](target "title"); the target has no spaces.
INLINE_LINK = re.compile(r"(\]\()([^)\s]+)((?:\s+\"[^\"]*\")?\))")
# [label]: target
REFERENCE_LINK = re.compile(r"^(\s*\[[^\]]+\]:\s*)(\S+)", re.MULTILINE)
CODE_SPAN = re.compile(r"`[^`\n]+`")
FENCE = re.compile(r"^\s*(```|~~~)")
SCHEME = re.compile(r"^[a-zA-Z][a-zA-Z0-9+.-]*:")


def _github_url(repo_url: str, docs_dir: str, page_dir: str, target: str) -> str | None:
    """Return the new target for a link MkDocs cannot serve, or None to keep it."""
    if not target or target.startswith(("#", "/")) or SCHEME.match(target):
        return None
    path, _, fragment = target.partition("#")
    if not path:
        return None
    resolved = posixpath.normpath(posixpath.join("docs", page_dir, path))
    if resolved == "docs" or resolved.startswith("docs/"):
        # Inside the site. A file is MkDocs' job. A folder (archived/, contract/)
        # has a page only when it holds a README.md: link to that, else to GitHub.
        inside = os.path.join(docs_dir, *resolved.split("/")[1:])
        if not os.path.isdir(inside):
            return None
        if os.path.isfile(os.path.join(inside, "README.md")):
            readme = path.rstrip("/") + "/README.md"
            return f"{readme}#{fragment}" if fragment else readme
        return f"{repo_url}/tree/{BRANCH}/{resolved}"
    if resolved.startswith(".."):
        return None  # outside the repository: leave it for the validator to report
    is_folder = path.endswith("/") or "." not in posixpath.basename(resolved)
    if resolved == ".":
        url = f"{repo_url}/tree/{BRANCH}"
    else:
        url = f"{repo_url}/{'tree' if is_folder else 'blob'}/{BRANCH}/{resolved}"
    return f"{url}#{fragment}" if fragment else url


def _rewrite(text: str, repo_url: str, docs_dir: str, page_dir: str) -> str:
    def inline(match: re.Match[str]) -> str:
        url = _github_url(repo_url, docs_dir, page_dir, match.group(2))
        return match.group(0) if url is None else f"{match.group(1)}{url}{match.group(3)}"

    def reference(match: re.Match[str]) -> str:
        url = _github_url(repo_url, docs_dir, page_dir, match.group(2))
        return match.group(0) if url is None else f"{match.group(1)}{url}"

    text = REFERENCE_LINK.sub(reference, INLINE_LINK.sub(inline, text))
    return "".join(_unescape_table_pipes(line) for line in text.splitlines(keepends=True))


def _unescape_table_pipes(line: str) -> str:
    if not line.lstrip().startswith("|") or "\\|" not in line:
        return line
    return CODE_SPAN.sub(lambda m: m.group(0).replace("\\|", "|"), line)


def on_page_markdown(markdown, page, config, files):  # noqa: ARG001 (MkDocs hook signature)
    repo_url = (config.get("repo_url") or "").rstrip("/")
    if not repo_url:
        return markdown
    docs_dir = config["docs_dir"]
    page_dir = posixpath.dirname(page.file.src_uri)

    out: list[str] = []
    chunk: list[str] = []
    fence: str | None = None
    for line in markdown.splitlines(keepends=True):
        opener = FENCE.match(line)
        if fence is None and opener:
            out.append(_rewrite("".join(chunk), repo_url, docs_dir, page_dir))
            chunk = []
            fence = opener.group(1)
            out.append(line)
        elif fence is not None:
            out.append(line)
            if line.strip().startswith(fence):
                fence = None
        else:
            chunk.append(line)
    out.append(_rewrite("".join(chunk), repo_url, docs_dir, page_dir))
    return "".join(out)
