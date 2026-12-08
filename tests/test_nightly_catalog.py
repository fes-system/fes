from pathlib import Path
import sys
import subprocess
import tempfile
import unittest
from unittest.mock import patch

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


GNU_MV = subprocess.run(["mv", "--version"], capture_output=True).returncode == 0


@unittest.skipUnless(GNU_MV, "the origin's switch uses GNU mv -T")
class UploadTest(unittest.TestCase):
    """upload() run against a local directory standing in for the origin."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)
        self.origin = self.work / "origin"
        (self.origin / "v2").mkdir(parents=True)
        (self.origin / "generations").mkdir()
        real_run = subprocess.run

        def local(command, **kwargs):
            if command[0] == "ssh":
                return real_run(["bash", "-c", " ".join(command[2:])], **kwargs)
            return real_run([part.removeprefix("origin-host:") for part in command], **kwargs)
        patcher = patch.object(nightly_catalog.subprocess, "run", side_effect=local)
        patcher.start()
        self.addCleanup(patcher.stop)

    def feed(self, name, blobs):
        feed = self.work / name
        (feed / "blobs").mkdir(parents=True)
        for blob, data in blobs.items():
            (feed / "blobs" / blob).write_text(data)
        for file in ("index.json", "index.json.sig", "channel-key.json", "channel-key.json.sig"):
            (feed / file).write_text(name + file)
            # As if staged under umask 077.
            (feed / file).chmod(0o600)
        return feed

    def test_new_generation_keeps_previous_blobs(self):
        first = nightly_catalog.upload(self.feed("one", {"a": "A1", "b": "B"}), "origin-host", str(self.origin))
        second = nightly_catalog.upload(self.feed("two", {"a": "A2", "c": "C"}), "origin-host", str(self.origin))
        self.assertIsNone(first["previous"])
        live = (self.origin / "v2" / "nightly").resolve()
        self.assertEqual(live.name, second["generation"])
        self.assertEqual((live / "index.json").read_text(), "twoindex.json")
        blobs = {p.name: p.read_text() for p in (live / "blobs").iterdir()}
        # b survives for kits still on the first index; the new a is not overwritten.
        self.assertEqual(blobs, {"a": "A2", "b": "B", "c": "C"})
        old = self.origin / "generations" / first["generation"] / "blobs"
        self.assertEqual((old / "a").read_text(), "A1")
        # Every upload, not only the first, leaves the certificate world-readable.
        self.assertEqual((live / "channel-key.json").stat().st_mode & 0o777, 0o644)


if __name__ == "__main__":
    unittest.main()
