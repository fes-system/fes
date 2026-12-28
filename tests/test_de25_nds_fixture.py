"""Offline checks for Beacon provenance, the pool guard and the smoke client."""
import hashlib
import io
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
import de25_nds_fixture as fixture


class TestBeaconFixture(unittest.TestCase):
    def setUp(self):
        self.work = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.package = self.work / "core.fcore"
        self.card = self.work / "card.nds"
        self.save = self.work / "save.nds"
        self.manifest()
        self.image = b"reviewed card"
        self.eeprom = b"reviewed save"
        self.files = {f"cores/fes-nds/diagnostic/{name}": name.encode() for name in fixture.SOURCES}
        digests = {Path(path).name: hashlib.sha256(data).hexdigest() for path, data in self.files.items()}
        self.enterContext(mock.patch.object(fixture, "SOURCES", digests))
        self.enterContext(mock.patch.object(fixture, "BEACON", hashlib.sha256(self.image).hexdigest()))
        self.enterContext(mock.patch.object(fixture, "SAVE", hashlib.sha256(self.eeprom).hexdigest()))
        family = {"family": "nds", "cores": ["fes.nds"], "fes_ref": "b" * 40}
        self.read = self.enterContext(mock.patch.object(fixture.native_core, "read_family",
                                                        return_value=(self.files, family)))
        self.enterContext(mock.patch.object(fixture.native_core, "blob",
                                            side_effect=lambda repo, sha, path: self.files[path]))
        self.build = self.enterContext(mock.patch.object(fixture, "build", side_effect=[self.image, self.eeprom]))

    def manifest(self, repository=fixture.REPOSITORY, revision="a"*40, core="fes.nds"):
        body = f'[core]\nid="{core}"\n[source]\nrepository="{repository}"\nrevision="{revision}"\n'.encode()
        with tarfile.open(self.package, "w") as archive:
            info = tarfile.TarInfo("manifest.toml")
            info.size = len(body)
            archive.addfile(info, io.BytesIO(body))

    def test_exact_family_revision(self):
        fixture.prepare(self.package, self.card, self.save)
        self.read.assert_called_once_with(fixture.REPOSITORY, "a" * 40, mock.ANY)
        self.assertEqual(self.build.call_args_list, [mock.call(mock.ANY, "touch"), mock.call(mock.ANY, "save")])
        self.assertEqual(self.save.read_bytes(), self.eeprom)
        self.assertEqual(self.card.read_bytes(), self.image)

    def test_no_fetch_for_foreign_or_unpinned_package(self):
        for changed in ({"repository": "https://example.invalid"}, {"revision": "main"}, {"core": "fes.menu"}):
            self.manifest(**changed)
            with self.assertRaisesRegex(ValueError, "sealed DS"):
                fixture.prepare(self.package, self.card, self.save)
        self.read.assert_not_called()

    def test_changed_sources_block_build_and_prestaged(self):
        staged = self.work / "staged.nds"
        staged.write_bytes(self.image)
        for path, original in self.files.items():
            self.files[path] = original + b"!"
            for candidate in (None, staged):
                with self.assertRaisesRegex(ValueError, "review changed"):
                    fixture.prepare(self.package, self.card, self.save, candidate)
            self.files[path] = original
        self.build.assert_not_called()
        self.assertFalse(self.card.exists())

    def test_prestaged_digest(self):
        staged = self.work / "staged.nds"
        staged.write_bytes(self.image)
        staged_save = self.work / "staged-save.nds"
        staged_save.write_bytes(self.eeprom)
        for cards in ((staged_save, staged_save), (staged, staged)):
            with self.assertRaisesRegex(ValueError, "digest"):
                fixture.prepare(self.package, self.card, self.save, *cards)
            self.assertFalse(self.card.exists())
            self.assertFalse(self.save.exists())
        fixture.prepare(self.package, self.card, self.save, staged, staged_save)
        self.build.assert_not_called()
        self.assertEqual(self.card.read_bytes(), self.image)
        self.assertEqual(self.save.read_bytes(), self.eeprom)


class TestBeaconSmoke(unittest.TestCase):
    def test_pool_required_before_smoke(self):
        script = (ROOT / "scripts/powerboat/hil-de25-core.sh").read_text()
        body = script[script.index("NEEDS_CORE_SMOKE=0"):script.index("# Several ports show")]
        with tempfile.TemporaryDirectory() as work:
            for held, serial, token in (("0", "local", "claim"), ("1", "other", "claim"), ("1", "local", "")):
                result = subprocess.run(
                    ["bash", "-c", "set -eu; PKGS=(dummy); CORE_IDS=(fes.nds); " + body],
                    env={"D": work, "TMPDIR_PATH": work, "SERIAL": "local", "DE25_POOL_HELD": held,
                         "DE25_SERIAL": serial, "DE25_CLAIM_TOKEN": token},
                    capture_output=True, timeout=5)
                self.assertEqual(result.returncode, 3, result.stderr)
                self.assertIn(b"needs a pool claim", result.stdout)
                self.assertEqual((Path(work) / "verdict").read_text().strip(), "NOTSTARTED")

    @unittest.skipUnless(shutil.which("go"), "requires Go")
    def test_targetclient(self):
        smoke = ROOT / "scripts/powerboat/de25_nds_smoke"
        subprocess.run(["go", "test", "-mod=readonly", "-buildvcs=false", "-timeout=40s",
                        smoke / "main.go", smoke / "main_test.go"],
                       cwd=ROOT / "sources/FogCast", timeout=180, check=True)
