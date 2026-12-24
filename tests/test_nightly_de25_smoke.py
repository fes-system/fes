import hashlib
import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch


ADAPTER = Path(__file__).resolve().parents[1] / "scripts/powerboat/nightly-de25-smoke.py"


class NightlyDe25SmokeTest(unittest.TestCase):
    def test_records_claim_software_and_runs_checker_on_required_frames(self):
        for kit in ("D25", "CBL", "K03"):
            with self.subTest(kit=kit):
                self.check_kit(kit)

    def test_refuses_a_kit_that_is_not_de25(self):
        for bad in ("A", "B", "bad-kit", ""):
            with (self.subTest(kit=bad),
                  patch.dict(os.environ, dict(C_KIT=bad, C_OUT="/nonexistent"), clear=True),
                  self.assertRaisesRegex(SystemExit, "DE25 kit short name")):
                runpy.run_path(str(ADAPTER))

    def test_pcxt_runs_the_dos_program_on_the_unscaled_frame(self):
        with tempfile.TemporaryDirectory() as directory:
            env = dict(C_KIT="CBL", C_OUT=directory, FES_NIGHTLY_CORE="fes.pcxt-dos", C_API="http://127.0.0.1:1",
                       C_VID="/dev/video", C_TARGET="de25", C_FOGCAST="fogcast")
            done = subprocess.CompletedProcess([], 0, b"software", b"")
            with patch.dict(os.environ, env, clear=True), patch("subprocess.run", return_value=done) as run:
                runpy.run_path(str(ADAPTER))
            (command,), options = run.call_args
            self.assertEqual(command[1:], [ADAPTER.with_name("nightly-pcxt-dos-smoke.py"), "result.json"])
            self.assertEqual(options["env"], dict(
                env, C_VID="http://127.0.0.1:1/api/v1/session/frame?source=raw&format=png"))
            self.assertTrue(options["check"])

    def check_kit(self, kit):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            out = root / "out"
            frames = out / "fr"
            frames.mkdir(parents=True)
            expected_frames = [frames / name for name in
                               ("05-boot-000.png", "10-core.png", "11-core.png")]
            for frame in expected_frames:
                frame.write_bytes(b"frame")
            checker = root / "checker.py"
            checker.write_text("# fixture\n")
            invocations = []

            package = root / ("a" * 64 + ".fcore")
            package.write_bytes(b"sealed MENU")
            digest = hashlib.sha256(package.read_bytes()).hexdigest()
            result = out / "menu-result.json"
            smoke = dict(verdict="PASS", kit=kit, head="b" * 40, core_id="fes.menu",
                         package_id=package.stem, package=str(package))
            result.write_text(json.dumps(smoke))

            def fake_run(argv, **kwargs):
                invocations.append((argv, kwargs))
                if argv[0] == Path(root) / "lander-hilq/kits/kssh":
                    self.assertEqual(argv[1], kit)
                    self.assertIn("active-$name", argv[2])
                    return subprocess.CompletedProcess(argv, 0, b"running-software\n", b"")
                self.assertEqual(Path(argv[1]), checker)
                self.assertEqual(argv[2], "--output")
                self.assertEqual(Path(argv[3]), out / "hil-check.json")
                self.assertEqual(argv[4:], expected_frames)
                Path(argv[3]).write_text('{"verdict":"PASS"}\n')
                return subprocess.CompletedProcess(argv, 0)

            env = dict(C_KIT=kit, C_OUT=str(out), FES_NIGHTLY_CORE="fes.menu",
                       C_HEAD=smoke["head"], C_PKG=str(package), C_PKG_SHA256=digest,
                       FES_NIGHTLY_CHECKER=str(checker))
            with (patch.dict(os.environ, env, clear=True),
                  patch.object(Path, "home", return_value=root),
                  patch("subprocess.run", side_effect=fake_run)):
                runpy.run_path(str(ADAPTER))

            self.assertEqual(len(invocations), 2)
            self.assertEqual(json.loads(result.read_bytes()), dict(smoke, archive_sha256=digest))
            self.assertEqual((out / "release-software.txt").read_text(), "running-software\n")
            self.assertEqual((out / "hil-check.json").read_text(), '{"verdict":"PASS"}\n')

            with (patch.dict(os.environ, dict(env, C_PKG_SHA256="0" * 64), clear=True),
                  patch.object(Path, "home", return_value=root),
                  patch("subprocess.run", side_effect=fake_run),
                  self.assertRaisesRegex(SystemExit, "archive differs")):
                runpy.run_path(str(ADAPTER))


if __name__ == "__main__":
    unittest.main()
