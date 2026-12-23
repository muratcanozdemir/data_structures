"""Run the Python examples in the book so they cannot go stale."""

import re
import unittest
from pathlib import Path

DOCS = Path(__file__).resolve().parent.parent / "doc"


class DocExamplesTest(unittest.TestCase):
    def test_examples_run(self):
        count = 0
        for page in sorted(DOCS.glob("*.md")):
            blocks = re.findall(r"^```python\n(.*?)^```", page.read_text(), re.M | re.S)
            for block in blocks:
                if "{{#include" in block:
                    continue
                with self.subTest(page=page.name):
                    exec(compile(block, page.name, "exec"), {})
                    count += 1
        self.assertEqual(count, 23)

    def test_included_sources_exist(self):
        for page in DOCS.glob("*.md"):
            for target in re.findall(r"\{\{#include (.+?)\}\}", page.read_text()):
                path, _, anchor = target.partition(":")
                self.assertTrue((DOCS / path).is_file(), f"{page.name}: {path}")
                if anchor:
                    self.assertIn(f"ANCHOR: {anchor}\n", (DOCS / path).read_text())

    def test_anchors_are_closed_and_used(self):
        """Every ANCHOR in the code has its end and a page that shows it, and the other way round."""
        root = DOCS.parent
        used = set()
        for page in DOCS.glob("*.md"):
            for target in re.findall(r"\{\{#include (.+?)\}\}", page.read_text()):
                path, _, anchor = target.partition(":")
                if anchor:
                    used.add(((DOCS / path).resolve(), anchor))
        found = set()
        for path in sorted((root / "capstone").rglob("*")):
            if not path.is_file() or path.suffix not in {".go", ".mjs", ".tla", ".js", ".sh"}:
                continue
            text = path.read_text()
            starts = re.findall(r"^\s*(?://|\\\*) ANCHOR: (\S+)", text, re.M)
            ends = re.findall(r"^\s*(?://|\\\*) ANCHOR_END: (\S+)", text, re.M)
            with self.subTest(file=str(path.relative_to(root))):
                self.assertEqual(sorted(starts), sorted(ends), "an ANCHOR without its ANCHOR_END, or the reverse")
            found |= {(path.resolve(), a) for a in starts}
        self.assertEqual(sorted(used - found), [], "included anchors that no code has")
        self.assertEqual(sorted(found - used), [], "anchors in the code that no page includes")


class CapstoneCoverageTest(unittest.TestCase):
    def test_every_package_is_in_the_book(self):
        root = DOCS.parent
        text = (root / "README.md").read_text() + "".join(p.read_text() for p in DOCS.glob("*.md"))
        for path in sorted((root / "capstone").iterdir()):
            if not path.is_dir() or not any(path.glob("*.go")):
                continue
            name = path.name
            with self.subTest(package=name):
                self.assertRegex(text, rf"`{name}`|capstone/{name}\b|\./{name}\b|/{name}/", f"{name} is in no page")

    def test_introduction_lists_capstones_by_part(self):
        """Each is under the part of the book it is in, and in the book's order."""
        part, chapters = None, []
        for line in (DOCS / "SUMMARY.md").read_text().splitlines():
            if line.startswith("# "):
                part = line[2:]
            elif page := re.search(r"\]\((\w+\.md)\)", line):
                chapters.append((part, page[1]))
        intro = (DOCS / "introduction.md").read_text()
        listed = intro[intro.index("capstones, written in Go") : intro.index("Each capstone ends")]
        found, heading = [], None
        for line in listed.splitlines():
            if title := re.fullmatch(r"\*\*(.+)\*\*", line):
                heading = title[1]
            elif line.startswith("- "):
                found.append((heading, re.search(r"\((\w+\.md)\)|$", line)[1]))
        # A bullet whose link is on its second line is found by the rest of it.
        self.assertNotIn(None, [page for _, page in found], "a bullet's first line has no link")
        for entry in found:
            self.assertIn(entry, chapters)
        self.assertEqual(found, sorted(found, key=chapters.index))

    def test_capstone_count(self):
        root = DOCS.parent
        readme = (root / "README.md").read_text()
        rows = re.search(r"## Capstones.*?\n\n(.*?)\n\n", readme, re.S).group(1).splitlines()[2:]
        intro = re.search(r"([\w-]+) capstones, written in Go", (DOCS / "introduction.md").read_text()).group(1)
        words = "eighteen nineteen twenty twenty-one twenty-two twenty-three twenty-four twenty-five twenty-six twenty-seven twenty-eight twenty-nine thirty thirty-one thirty-two thirty-three thirty-four thirty-five thirty-six thirty-seven thirty-eight thirty-nine forty forty-one forty-two forty-three forty-four forty-five forty-six forty-seven forty-eight forty-nine fifty fifty-one fifty-two fifty-three fifty-four fifty-five fifty-six fifty-seven fifty-eight".split()
        self.assertEqual(words.index(intro.lower()) + 18, len(rows), "introduction.md")
        self.assertIn(f"{intro.lower()} systems", readme)
