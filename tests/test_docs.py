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
