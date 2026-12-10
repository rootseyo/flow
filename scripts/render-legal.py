#!/usr/bin/env python3
"""Render docs/legal/{terms,privacy}.ko.md into the pages served at /terms and /privacy.

Supports the subset the policies use: one '#' title, '##' sections, '>' maintainer notes
(dropped), numbered and bulleted lists, pipe tables and paragraphs.
Run: python3 scripts/render-legal.py
"""
import html
import pathlib

ROOT = pathlib.Path(__file__).resolve().parent.parent
PAGES = {"terms": "이용약관", "privacy": "개인정보 처리방침"}
HEAD = """<!doctype html>
<html lang="ko">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>{title}</title>
    <meta name="description" content="BrightNetworks가 운영하는 워크플로 자동화 서비스 BrightFlow의 {label}입니다." />
    <link rel="canonical" href="https://app.brightnetworks.kr/{name}" />
    <meta property="og:type" content="article" />
    <meta property="og:site_name" content="BrightFlow" />
    <meta property="og:title" content="{title}" />
    <meta property="og:url" content="https://app.brightnetworks.kr/{name}" />
    <meta property="og:image" content="https://app.brightnetworks.kr/og-image.png" />
    <meta property="og:locale" content="ko_KR" />
    <meta name="twitter:card" content="summary_large_image" />
    <link rel="stylesheet" href="/legal.css" />
    <link rel="icon" href="/favicon.ico" sizes="32x32" />
    <link rel="icon" href="/icon.svg" type="image/svg+xml" />
    <link rel="apple-touch-icon" href="/apple-touch-icon.png" />
  </head>
  <body>
    <main>
      <!-- Generated from docs/legal/{name}.ko.md by scripts/render-legal.py. Do not edit. -->
      <header>
        <nav>
          <a href="/">BrightFlow</a>
{nav}
        </nav>
      </header>
"""


def cells(line):
    return [html.escape(c.strip()) for c in line.strip().strip("|").split("|")]


def render(name):
    lines = (ROOT / "docs/legal" / f"{name}.ko.md").read_text(encoding="utf-8").splitlines()
    title = lines[0].lstrip("# ").strip()
    nav = "\n".join(
        f'          <a href="/{page}"{" aria-current=\"page\"" if page == name else ""}>{label}</a>'
        for page, label in PAGES.items()
    )
    out = [HEAD.format(title=html.escape(title), name=name, label=PAGES[name], nav=nav), f"      <h1>{html.escape(title)}</h1>"]
    i = 1
    while i < len(lines):
        line = lines[i].strip()
        if not line or line.startswith(">"):
            i += 1
        elif line.startswith("## "):
            out.append(f"      <h2>{html.escape(line[3:])}</h2>")
            i += 1
        elif line.startswith("|"):
            rows = []
            while i < len(lines) and lines[i].strip().startswith("|"):
                rows.append(lines[i])
                i += 1
            head = "".join(f"<th>{c}</th>" for c in cells(rows[0]))
            body = "\n".join(
                "            <tr>" + "".join(f"<td>{c}</td>" for c in cells(r)) + "</tr>" for r in rows[2:]
            )
            out.append(
                f'      <div class="table">\n        <table>\n          <thead><tr>{head}</tr></thead>\n'
                f"          <tbody>\n{body}\n          </tbody>\n        </table>\n      </div>"
            )
        elif line[:1].isdigit() and ". " in line[:4] or line.startswith("- "):
            tag = "ul" if line.startswith("- ") else "ol"
            items = []
            while i < len(lines) and lines[i].strip() and (
                lines[i].strip().startswith("- ") if tag == "ul" else lines[i].strip()[:1].isdigit()
            ):
                items.append(lines[i].strip().split(" ", 1)[1])
                i += 1
            out.append(f"      <{tag}>\n" + "\n".join(f"        <li>{html.escape(t)}</li>" for t in items) + f"\n      </{tag}>")
        else:
            cls = ' class="meta"' if line.startswith("시행일:") else ""
            out.append(f"      <p{cls}>{html.escape(line)}</p>")
            i += 1
    out.append("    </main>\n  </body>\n</html>\n")
    (ROOT / "web/public" / f"{name}.html").write_text("\n".join(out), encoding="utf-8")


for page in PAGES:
    render(page)
