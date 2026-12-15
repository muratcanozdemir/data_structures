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

    def test_capstone_count(self):
        root = DOCS.parent
        readme = (root / "README.md").read_text()
        rows = re.search(r"## Capstones.*?\n\n(.*?)\n\n", readme, re.S).group(1).splitlines()[2:]
        intro = re.search(r"([\w-]+) capstones, written in Go", (DOCS / "introduction.md").read_text()).group(1)
        words = "eighteen nineteen twenty twenty-one twenty-two twenty-three".split()
        self.assertEqual(words.index(intro.lower()) + 18, len(rows), "introduction.md")
        self.assertIn(f"{intro.lower()} systems", readme)
