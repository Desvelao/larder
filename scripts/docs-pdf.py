"""Builds the documentation PDF from the Markdown files.

    python3 -I scripts/docs-pdf.py <repository> <output.pdf>

Run through ./dev.sh docs-pdf, which provides markdown-it-py (CommonMark, as
GitHub renders it) and WeasyPrint.
The chapters, their order and their parts are listed in CHAPTERS. Links between
included files become links inside the PDF; links to other files become text.
"""
import datetime
import html
import os
import re
import sys

from markdown_it import MarkdownIt
from weasyprint import HTML

# (part, source file, title in the contents or None for the file's first heading)
CHAPTERS = [
    ("Getting started", "docs/quickstart.md", None),
    ("Getting started", "deploy/INSTALL.md", None),
    ("User manual", "docs/user-manual/README.md", "Overview"),
    ("User manual", "docs/user-manual/signing-in.md", None),
    ("User manual", "docs/user-manual/backup.md", None),
    ("User manual", "docs/user-manual/trusted-devices.md", None),
    ("User manual", "docs/user-manual/plans.md", None),
    ("User manual", "docs/user-manual/templates.md", None),
    ("User manual", "docs/user-manual/restore.md", None),
    ("User manual", "docs/user-manual/health.md", None),
    ("User manual", "docs/user-manual/history-and-audit.md", None),
    ("User manual", "docs/user-manual/account.md", None),
    ("User manual", "docs/user-manual/settings.md", None),
    ("User manual", "docs/user-manual/safety.md", None),
    ("User manual", "docs/user-manual/troubleshooting.md", None),
    ("Recovery", "deploy/RESTORE.md", None),
    ("Reference", "docs/custom-step-types.md", None),
    ("Development", "docs/development.md", None),
]

CSS = """
@page {
  size: A4; margin: 20mm 18mm 22mm;
  @bottom-center { content: counter(page); font: 9pt 'Noto Sans'; color: #666; }
  @top-right { content: string(chapter); font: 8pt 'Noto Sans'; color: #888; }
}
@page :first { @bottom-center { content: none; } @top-right { content: none; } }
html { font: 10pt/1.45 'Noto Sans', sans-serif; color: #1a1a1a; }
.cover { text-align: left; padding-top: 70mm; break-after: page; }
.cover h1 { font-size: 34pt; margin: 0; border: none; }
.cover .sub { font-size: 18pt; color: #444; margin-top: 4mm; }
.cover .date { font-size: 11pt; color: #666; margin-top: 12mm; }
.contents { break-after: page; }
.contents h1 { border: none; }
.contents ul { list-style: none; padding: 0; margin: 0; }
.contents li.toc-part { font-weight: bold; margin-top: 3mm; }
.contents li.toc-chapter { padding-left: 6mm; }
.contents a { color: inherit; text-decoration: none; }
.contents a::after {
  content: leader('.') target-counter(attr(href), page);
}
section.chapter { break-before: page; }
.chapter > .label { font-size: 8pt; letter-spacing: .12em; text-transform: uppercase; color: #777; }
.chapter > .source { font: 8pt 'DejaVu Sans Mono', monospace; color: #999; margin-bottom: 4mm; }
.chapter h1 { string-set: chapter content(text); }
h1 { font-size: 20pt; margin: 2mm 0 4mm; border-bottom: 1px solid #ccc; padding-bottom: 2mm; }
h2 { font-size: 14pt; margin: 6mm 0 2mm; break-after: avoid; }
h3 { font-size: 11.5pt; margin: 5mm 0 2mm; break-after: avoid; }
h4, h5, h6 { font-size: 10.5pt; margin: 4mm 0 1.5mm; break-after: avoid; }
a { color: #0b5cad; text-decoration: none; }
code { font: 8.8pt 'DejaVu Sans Mono', monospace; background: #f3f3f3; padding: 0 .2em; border-radius: 2px; }
pre { background: #f5f5f5; border: 1px solid #e2e2e2; border-radius: 3px; padding: 2.5mm 3mm;
      white-space: pre-wrap; overflow-wrap: anywhere; break-inside: avoid; }
pre code { background: none; padding: 0; font-size: 8.3pt; }
table { border-collapse: collapse; width: 100%; margin: 3mm 0; font-size: 8.6pt; }
th, td { border: 1px solid #d6d6d6; padding: 1.2mm 1.8mm; text-align: left; vertical-align: top;
         overflow-wrap: anywhere; }
th { background: #f0f0f0; }
td code, th code { word-break: break-all; }
tr { break-inside: avoid; }
blockquote { margin: 3mm 0; padding: 1mm 4mm; border-left: 3px solid #c9a227; background: #fbf8ec; }
li { margin: .6mm 0; }
"""


MD = MarkdownIt("commonmark", {"html": True}).enable("table").enable("strikethrough")


def slug(text):
    """GitHub's heading anchor: lower case, punctuation removed, spaces to dashes."""
    text = re.sub(r"<[^>]+>", "", html.unescape(text)).strip().lower()
    return re.sub(r"[^\w\- ]", "", text).replace(" ", "-")


def chapter_id(path):
    return "ch-" + re.sub(r"[^a-z0-9]+", "-", path.lower()).strip("-")


def render(root, part, path, title, ids):
    text = open(os.path.join(root, path), encoding="utf-8").read()
    body = MD.render(text)
    me = ids[path]
    seen = {}

    def heading(m):
        level, attrs, inner = m.group(1), m.group(2), m.group(3)
        s = slug(inner)
        n = seen.get(s, 0)
        seen[s] = n + 1
        anchor = s if n == 0 else f"{s}-{n}"
        return f'<h{level} id="{me}--{anchor}">{inner}</h{level}>'

    body = re.sub(r"<h([1-6])([^>]*)>(.*?)</h\1>", heading, body, flags=re.S)

    def link(m):
        href, inner = html.unescape(m.group(1)), m.group(2)
        if re.match(r"^[a-z][a-z0-9+.-]*:", href):
            return m.group(0)
        target, _, anchor = href.partition("#")
        dest = os.path.normpath(os.path.join(os.path.dirname(path), target)) if target else path
        if dest in ids:
            ref = f"#{ids[dest]}--{anchor}" if anchor else f"#{ids[dest]}"
            return f'<a href="{html.escape(ref)}">{inner}</a>'
        return inner  # a file that is not in the PDF: keep the words only

    body = re.sub(r'<a href="([^"]*)">(.*?)</a>', link, body, flags=re.S)
    if title is None:
        m = re.search(r"^#\s+(.+)$", text, flags=re.M)
        title = m.group(1).strip() if m else path
    section = (
        f'<section class="chapter" id="{me}">'
        f'<div class="label">{html.escape(part)}</div>'
        f'<div class="source">{html.escape(path)}</div>{body}</section>'
    )
    return title, section


def main():
    root, out = sys.argv[1], sys.argv[2]
    ids = {path: chapter_id(path) for _, path, _ in CHAPTERS}
    contents, sections, last_part = [], [], None
    for part, path, title in CHAPTERS:
        title, section = render(root, part, path, title, ids)
        if part != last_part:
            contents.append(f'<li class="toc-part"><a href="#{ids[path]}">{html.escape(part)}</a></li>')
            last_part = part
        contents.append(f'<li class="toc-chapter"><a href="#{ids[path]}">{html.escape(title)}</a></li>')
        sections.append(section)
    name = html.escape(os.environ["APP_NAME"])  # from app.env, through ./dev.sh docs-pdf
    today = datetime.date.today()
    doc = f"""<!doctype html><html lang="en"><head><meta charset="utf-8">
<title>{name} documentation</title><style>{CSS}</style></head><body>
<div class="cover"><h1>{name}</h1><div class="sub">Documentation</div>
<div class="date">{today.day} {today:%B %Y}</div></div>
<nav class="contents"><h1>Contents</h1><ul>{''.join(contents)}</ul></nav>
{''.join(sections)}
</body></html>"""
    HTML(string=doc, base_url=root).write_pdf(out)


if __name__ == "__main__":
    main()
