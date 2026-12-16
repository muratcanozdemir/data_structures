"""Check the book's links, so that a renamed page or heading cannot leave a dead one."""

import re
import unittest
from pathlib import Path

DOCS = Path(__file__).resolve().parent.parent / "doc"


def anchors(text):
    """The ids mdBook gives the headings: lowercase, spaces to hyphens, punctuation dropped."""
    text = re.sub(r"^```.*?^```", "", text, flags=re.M | re.S)  # comments in code are not headings
    found = set()
    for heading in re.findall(r"^#{1,6}\s+(.*?)\s*$", text, re.M):
        heading = re.sub(r"[`*_]|<[^>]+>", "", re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", heading))
        found.add(re.sub(r"[^\w\- ]", "", heading.lower()).replace(" ", "-"))
    return found


def links(text):
    text = re.sub(r"^```.*?^```", "", text, flags=re.M | re.S)
    text = re.sub(r"`[^`\n]*`", "", text)
    return re.findall(r"\]\(([^)\s]+)\)", text)


class LinkTest(unittest.TestCase):
    def test_internal_links_resolve(self):
        pages = {p.name: p.read_text() for p in DOCS.glob("*.md")}
        for name, text in sorted(pages.items()):
            for target in links(text):
                if re.match(r"[a-z]+:", target):
                    continue  # external: a network check would make the tests flaky
                page, _, fragment = target.partition("#")
                with self.subTest(page=name, link=target):
                    page = page or name
                    self.assertIn(page, pages, f"{name} links to a page that is not there")
                    if fragment:
                        self.assertIn(fragment, anchors(pages[page]), f"{name}: no heading {fragment} in {page}")

    def test_summary_lists_every_page(self):
        listed = re.findall(r"\]\(([^)]+\.md)\)", (DOCS / "SUMMARY.md").read_text())
        for name in listed:
            self.assertTrue((DOCS / name).is_file(), f"SUMMARY.md lists {name}, which is not there")
        unlisted = {p.name for p in DOCS.glob("*.md")} - set(listed) - {"SUMMARY.md"}
        self.assertEqual(unlisted, set(), "pages that the book does not show")
