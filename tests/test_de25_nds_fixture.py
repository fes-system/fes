"""Offline checks for DS fixture provenance, the pool guard and the smoke client."""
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


class TestNDSFixture(unittest.TestCase):
    def setUp(self):
        self.work = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.package = self.work / "core.fcore"
        self.output = self.work / "cards"
        self.staged = self.work / "prebuilt"
        self.staged.mkdir()
        self.manifest()
        guests = ("touch", "save", "flash", "kites", "parquet", "ribbons", "loopback",
                  "capacity", "regatta", "clock", "wdepth", "buttons")
        self.images = {name: name.encode() for name in guests}
        self.assertEqual(set(self.images), set(fixture.CARDS))
        for name, data in self.images.items():
            (self.staged / (name + ".nds")).write_bytes(data)
        cards = {name: hashlib.sha256(data).hexdigest() for name, data in self.images.items()}
        self.enterContext(mock.patch.object(fixture, "CARDS", cards))
        self.files = {f"cores/fes-nds/diagnostic/{name}": name.encode() for name in fixture.SOURCES}
        digests = {Path(path).name: hashlib.sha256(data).hexdigest() for path, data in self.files.items()}
        self.enterContext(mock.patch.object(fixture, "SOURCES", digests))
        family = {"family": "nds", "cores": ["fes.nds"], "fes_ref": "b" * 40}
        self.read = self.enterContext(mock.patch.object(fixture.native_core, "read_family",
                                                        return_value=(self.files, family)))
        self.enterContext(mock.patch.object(fixture.native_core, "blob",
                                            side_effect=lambda repo, sha, path: self.files[path]))
        self.build = self.enterContext(mock.patch.object(fixture, "build", side_effect=lambda work, guest: self.images[guest]))

    def manifest(self, repository=fixture.REPOSITORY, revision="a"*40, core="fes.nds"):
        body = f'[core]\nid="{core}"\n[source]\nrepository="{repository}"\nrevision="{revision}"\n'.encode()
        with tarfile.open(self.package, "w") as archive:
            info = tarfile.TarInfo("manifest.toml")
            info.size = len(body)
            archive.addfile(info, io.BytesIO(body))

    def assert_cards(self):
        for guest, data in self.images.items():
            self.assertEqual((self.output / (guest + ".nds")).read_bytes(), data)

    def test_changed_button_probe_stops_before_build(self):
        with mock.patch.object(fixture, "BUTTONS_SHA256", "0" * 64):
            with self.assertRaisesRegex(ValueError, "controller probe"):
                fixture.prepare(self.package, self.output)
        self.build.assert_not_called()
        self.assertFalse(self.output.exists())

    def test_exact_family_revision(self):
        fixture.prepare(self.package, self.output)
        self.read.assert_called_once_with(fixture.REPOSITORY, "a" * 40, mock.ANY)
        self.build.assert_has_calls([mock.call(mock.ANY, name) for name in self.images], any_order=True)
        self.assert_cards()

    def test_no_fetch_for_foreign_or_unpinned_package(self):
        for changed in ({"repository": "https://example.invalid"}, {"revision": "main"}, {"core": "fes.menu"}):
            self.manifest(**changed)
            with self.assertRaisesRegex(ValueError, "sealed DS"):
                fixture.prepare(self.package, self.output)
        self.read.assert_not_called()

    def test_changed_sources_block_build_and_prestaged(self):
        for path, original in self.files.items():
            self.files[path] = original + b"!"
            for candidate in (None, self.staged):
                with self.subTest(path=path, candidate=candidate), self.assertRaisesRegex(ValueError, "review changed"):
                    fixture.prepare(self.package, self.output, candidate)
            self.files[path] = original
        self.build.assert_not_called()
        self.assertFalse(self.output.exists())

    def test_missing_parquet_source_blocks_build_and_prestaged(self):
        del self.files["cores/fes-nds/diagnostic/parquet9.S"]
        missing = "missing DS diagnostic source .*parquet9"
        for candidate in (None, self.staged):
            with self.subTest(candidate=candidate), self.assertRaisesRegex(ValueError, missing):
                fixture.prepare(self.package, self.output, candidate)
        self.build.assert_not_called()
        self.assertFalse(self.output.exists())

    def test_prestaged_digest(self):
        for guest, data in self.images.items():
            card = self.staged / (guest + ".nds")
            card.write_bytes(data + b"!")
            with self.subTest(guest=guest), self.assertRaisesRegex(ValueError, guest + " card digest mismatch"):
                fixture.prepare(self.package, self.output, self.staged)
            self.assertFalse(self.output.exists())
            card.write_bytes(data)
        fixture.prepare(self.package, self.output, self.staged)
        self.build.assert_not_called()
        self.assert_cards()

    def test_incomplete_card_set(self):
        for guest, data in self.images.items():
            card = self.staged / (guest + ".nds")
            card.unlink()
            with self.subTest(guest=guest), self.assertRaises(FileNotFoundError):
                fixture.prepare(self.package, self.output, self.staged)
            self.assertFalse(self.output.exists())
            card.write_bytes(data)
        self.build.assert_not_called()
        self.build.side_effect = lambda work, name: b"bad" if name == "loopback" else self.images[name]
        with self.assertRaisesRegex(ValueError, "loopback card digest mismatch"):
            fixture.prepare(self.package, self.output)
        self.assertFalse(self.output.exists())

    def test_output_must_be_new(self):
        self.output.mkdir()
        prior = self.output / "touch.nds"
        prior.write_bytes(b"existing")
        with self.assertRaises(FileExistsError):
            fixture.prepare(self.package, self.output)
        self.assertEqual(prior.read_bytes(), b"existing")


class TestSharedArm7Fixture(unittest.TestCase):
    def test_entry_points(self):
        for guest in ("wdepth", "parquet"):
            with (self.subTest(guest=guest), tempfile.TemporaryDirectory() as work,
                  mock.patch.object(subprocess, "run") as run):
                work = Path(work)
                (work / (guest + ".nds")).write_bytes(guest.encode())
                self.assertEqual(fixture.build(work, guest), guest.encode())
                commands = [call.args[0] for call in run.call_args_list]
                self.assertIn(("arm-none-eabi-as", "-o", guest + "9.o", guest + "9.S"), commands)
                self.assertIn(("arm-none-eabi-as", "-o", "arm7.o", "arm7.S"), commands)
                self.assertEqual(commands[-1][-4:], ("image.py", guest + "9.bin", "arm7.bin", guest + ".nds"))


class TestButtonsFixture(unittest.TestCase):
    def test_controller_entry_points(self):
        with tempfile.TemporaryDirectory() as work, mock.patch.object(subprocess, "run") as run:
            work = Path(work)
            (work / "buttons.nds").write_bytes(b"buttons")
            self.assertEqual(fixture.build(work, "buttons"), b"buttons")
        commands = [call.args[0] for call in run.call_args_list]
        self.assertIn(("arm-none-eabi-as", "-o", "buttons9.o", "buttons.S"), commands)
        self.assertIn(("arm-none-eabi-as", "--defsym", "ARM7=1", "-o", "buttons7.o", "buttons.S"), commands)
        self.assertEqual(commands[-1][-4:], ("image.py", "buttons9.bin", "buttons7.bin", "buttons.nds"))


class TestClockFixture(unittest.TestCase):
    def test_clock_entry_points(self):
        with tempfile.TemporaryDirectory() as work, mock.patch.object(subprocess, "run") as run:
            work = Path(work)
            (work / "clock.nds").write_bytes(b"clock")
            self.assertEqual(fixture.build(work, "clock"), b"clock")
        commands = [call.args[0] for call in run.call_args_list]
        self.assertIn(("arm-none-eabi-as", "-o", "clock9.o", "clock9.S"), commands)
        self.assertIn(("arm-none-eabi-as", "--defsym", "ARM7=1", "-o", "clock7.o", "clock9.S"), commands)
        self.assertIn(("arm-none-eabi-objcopy", "-O", "binary", "-j", ".text", "clock7.o", "clock7.bin"), commands)
        self.assertEqual(commands[-1][-4:], ("image.py", "clock9.bin", "clock7.bin", "clock.nds"))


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
