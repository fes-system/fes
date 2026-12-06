"""Tests for scripts/check_third_party.py."""
import subprocess
import tempfile
import unittest
from pathlib import Path

import scripts.check_third_party as ctp

ROW_DOC = "# x\n\n| Path | Licence |\n| --- | --- |\n| `{path}` | MIT |\n"


class CheckThirdPartyTests(unittest.TestCase):
    def repo(self, files):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        for rel, text in files.items():
            p = root / rel
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text(text)
        subprocess.run(["git", "init", "-q", str(root)], check=True)
        subprocess.run(["git", "-C", str(root), "add", "-A"], check=True)
        return root

    def test_documented_component_with_licence_passes(self):
        root = self.repo({
            "a/vendor/lib/LICENSE": "MIT",
            "a/vendor/lib/x.v": "module x; endmodule",
            "docs/licensing/README.md": ROW_DOC.format(path="a/vendor/lib"),
        })
        self.assertEqual(ctp.check(root), [])

    def test_header_licence_grant_counts(self):
        root = self.repo({
            "a/vendor/lib/x.h": "/* Permission is granted to anyone */",
            "docs/licensing/README.md": ROW_DOC.format(path="a/vendor/lib"),
        })
        self.assertEqual(ctp.check(root), [])

    def test_missing_licence_and_row_fail(self):
        root = self.repo({
            "a/third_party/lib/x.c": "int x;",
            "docs/licensing/README.md": "# x\n",
        })
        errors = ctp.check(root)
        self.assertTrue(any("no LICENSE" in e for e in errors))
        self.assertTrue(any("no row" in e for e in errors))

    def test_stale_row_fails(self):
        root = self.repo({
            "docs/licensing/README.md": ROW_DOC.format(path="gone/vendor/lib"),
        })
        self.assertTrue(any("not tracked" in e for e in ctp.check(root)))

    def test_every_path_in_first_cell_is_parsed(self):
        doc = "| `a/vendor/one`, `b/vendor/two` | MIT |\n"
        self.assertEqual(ctp.documented_paths(doc), {"a/vendor/one", "b/vendor/two"})
        root = self.repo({
            "a/vendor/one/LICENSE": "MIT",
            "b/vendor/two/LICENSE": "MIT",
            "docs/licensing/README.md": doc,
        })
        self.assertEqual(ctp.check(root), [])

    def test_stale_second_path_fails(self):
        root = self.repo({
            "a/vendor/one/LICENSE": "MIT",
            "docs/licensing/README.md": "| `a/vendor/one`, `gone/thing` | MIT |\n",
        })
        self.assertTrue(any("gone/thing" in e for e in ctp.check(root)))

    def test_repository_is_clean(self):
        self.assertEqual(ctp.check(ctp.ROOT), [])


if __name__ == "__main__":
    unittest.main()
