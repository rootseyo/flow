#!/usr/bin/env python3
"""Render the policies in docs/legal into the static pages the app serves.

/terms and /privacy are the policies accepted at sign-up; /atlassian/... are the pages
registered with Atlassian for the Jira connection, in English and Korean.

Supports the subset the policies use: one '#' title, '##' sections, '>' maintainer notes
(dropped), numbered and bulleted lists, pipe tables, paragraphs and [text](/path) links.
Run: python3 scripts/render-legal.py
"""
import html
import pathlib
import re

ROOT = pathlib.Path(__file__).resolve().parent.parent
GENERAL = [("/terms", "이용약관"), ("/privacy", "개인정보 처리방침")]
ENGLISH = [("/atlassian/terms", "Terms of Service"), ("/atlassian/privacy", "Privacy Policy")]
KOREAN = [("/atlassian/ko/terms", "이용약관"), ("/atlassian/ko/privacy", "개인정보 처리방침")]
KO = "BrightNetworks가 운영하는 워크플로 자동화 서비스 BrightFlow의 {}입니다."
KO_ATLASSIAN = "BrightFlow에 Atlassian 제품을 연결할 때 적용되는 {}입니다."
EN_ATLASSIAN = "{} for connecting Atlassian products to BrightFlow, a workflow automation service by BrightNetworks."
# source in docs/legal, page in web/public, path, language, navigation, description, same page in the other language
PAGES = [
    ("terms.ko.md", "terms.html", "/terms", "ko", GENERAL, KO, None),
    ("privacy.ko.md", "privacy.html", "/privacy", "ko", GENERAL, KO, None),
    ("atlassian-terms.en.md", "atlassian-terms.en.html", "/atlassian/terms", "en", ENGLISH, EN_ATLASSIAN, "/atlassian/ko/terms"),
    ("atlassian-privacy.en.md", "atlassian-privacy.en.html", "/atlassian/privacy", "en", ENGLISH, EN_ATLASSIAN, "/atlassian/ko/privacy"),
    ("atlassian-terms.ko.md", "atlassian-terms.ko.html", "/atlassian/ko/terms", "ko", KOREAN, KO_ATLASSIAN, "/atlassian/terms"),
    ("atlassian-privacy.ko.md", "atlassian-privacy.ko.html", "/atlassian/ko/privacy", "ko", KOREAN, KO_ATLASSIAN, "/atlassian/privacy"),
]
HEAD = """<!doctype html>
<html lang="{lang}">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>{title}</title>
    <meta name="description" content="{description}" />
    <link rel="canonical" href="https://app.brightnetworks.kr{path}" />
{alternate}    <meta property="og:type" content="article" />
    <meta property="og:site_name" content="BrightFlow" />
    <meta property="og:title" content="{title}" />
    <meta property="og:url" content="https://app.brightnetworks.kr{path}" />
    <meta property="og:image" content="https://app.brightnetworks.kr/og-image.png" />
    <meta property="og:locale" content="{locale}" />
    <meta name="twitter:card" content="summary_large_image" />
    <link rel="stylesheet" href="/legal.css" />
    <link rel="icon" href="/favicon.ico" sizes="32x32" />
    <link rel="icon" href="/icon.svg" type="image/svg+xml" />
    <link rel="apple-touch-icon" href="/apple-touch-icon.png" />
  </head>
  <body>
    <main>
      <!-- Generated from docs/legal/{source} by scripts/render-legal.py. Do not edit. -->
      <header>
        <nav>
          <a href="/">BrightFlow</a>
{nav}
        </nav>
      </header>
"""


def text(value):
    return re.sub(r"\[([^\]]+)\]\((/[^)\s]*)\)", r'<a href="\2">\1</a>', html.escape(value))


def cells(line):
    return [text(c.strip()) for c in line.strip().strip("|").split("|")]


def render(source, page, path, lang, links, description, other):
    lines = (ROOT / "docs/legal" / source).read_text(encoding="utf-8").splitlines()
    title = lines[0].lstrip("# ").strip()
    nav = [
        f'          <a href="{href}"{" aria-current=\"page\"" if href == path else ""}>{label}</a>'
        for href, label in links
    ]
    alternate = ""
    if other:
        code, name = ("ko", "한국어") if lang == "en" else ("en", "English")
        nav.append(f'          <a href="{other}" lang="{code}" hreflang="{code}">{name}</a>')
        alternate = f'    <link rel="alternate" hreflang="{code}" href="https://app.brightnetworks.kr{other}" />\n'
    head = HEAD.format(
        lang=lang, title=html.escape(title), description=description.format(dict(links)[path]), path=path,
        alternate=alternate, locale="ko_KR" if lang == "ko" else "en_US", source=source, nav="\n".join(nav),
    )
    out = [head, f"      <h1>{html.escape(title)}</h1>"]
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
            out.append(f"      <{tag}>\n" + "\n".join(f"        <li>{text(t)}</li>" for t in items) + f"\n      </{tag}>")
        else:
            cls = ' class="meta"' if line.startswith(("시행일:", "Effective date:")) else ""
            out.append(f"      <p{cls}>{text(line)}</p>")
            i += 1
    out.append("    </main>\n  </body>\n</html>\n")
    (ROOT / "web/public" / page).write_text("\n".join(out), encoding="utf-8")


for spec in PAGES:
    render(*spec)
