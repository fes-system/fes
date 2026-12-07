from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import nightly_catalog


SPEC = '''publisher_id = "org.fes.official"
channel = "stable"

[[cores]]
core_id = "fes.zx81"
release_scope = "v1"
archive = "fcore/de10_nano/fes.zx81.fcore"

[[cores]]
core_id = "fes.zx81"
release_scope = "v1"
archive = "fcore/de25_nano/fes.zx81.fcore"

  [cores.compatibility]
  platform = "de25_nano"

[[cores]]
core_id = "fes.pong"
release_scope = "held-back"
archive = "fcore/de10_nano/fes.pong.fcore"
'''


class NightlySpecTest(unittest.TestCase):
    def spec(self, text=SPEC):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        path = Path(tmp.name) / "official.toml"
        path.write_text(text)
        return path

    def test_rows_follow_qualified_cells_per_platform(self):
        cells = {("de25_nano", "fes.zx81"): {"archive": "/store/objects/a/core.fcore"},
                 ("de10_nano", "fes.pong"): {"archive": "/store/objects/b/core.fcore"},
                 ("de10_nano", "fes.sms"): {"archive": "/store/objects/c/core.fcore"},
                 ("de10_nano", "fes.menu"): {"archive": "/store/objects/d/core.fcore"}}
        spec, unlisted = nightly_catalog.nightly_spec(self.spec(), cells)
        self.assertEqual(spec["channel"], "nightly")
        self.assertEqual(spec["publisher_id"], "org.fes.official")
        rows = {(r.get("compatibility", {}).get("platform", "de10_nano"), r["core_id"]): r for r in spec["cores"]}
        # The DE10 ZX81 cell has no qualified object, so only its DE25 row ships.
        self.assertEqual(sorted(rows), [("de10_nano", "fes.pong"), ("de25_nano", "fes.zx81")])
        self.assertEqual(rows[("de25_nano", "fes.zx81")]["archive"], "/store/objects/a/core.fcore")
        # Spec metadata such as release scope carries over unchanged.
        self.assertEqual(rows[("de10_nano", "fes.pong")]["release_scope"], "held-back")
        # A qualified cell with no official row is reported, MENU excepted.
        self.assertEqual(unlisted, ["de10_nano/fes.sms"])

    def test_refuses_other_publishers_and_empty_feeds(self):
        with self.assertRaises(ValueError):
            nightly_catalog.nightly_spec(self.spec(SPEC.replace("org.fes.official", "org.example")), {})
        with self.assertRaises(ValueError):
            nightly_catalog.nightly_spec(self.spec(), {("de10_nano", "fes.sms"): {"archive": "/x"}})


if __name__ == "__main__":
    unittest.main()
