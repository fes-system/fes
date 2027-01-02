"""FesOS builds run without an experimental env interlock while enforcing board validation."""
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class EmbeddedBuildValidationTests(unittest.TestCase):
    def run_direct(self, board, options=()):
        env = dict(os.environ, BOARD="de25-nano")
        (ROOT / "out").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / "out", prefix="embedded-validate-") as name:
            root = Path(name)
            marker, compiler, output = root / "invoked", root / "compiler", root / "output"
            compiler.write_text(
                f"#!{sys.executable}\nfrom pathlib import Path\n"
                f"Path({str(marker)!r}).touch()\nraise SystemExit(99)\n"
            )
            compiler.chmod(0o700)
            result = subprocess.run(
                [sys.executable, str(ROOT / "platform/embedded/fesos/run.py"),
                 "probe", "--board", board, "--compiler", str(compiler),
                 "--output", str(output),
                 *(["--qemu", str(compiler)] if board == "qemu" else []), *options],
                env=env, capture_output=True, text=True, timeout=10,
            )
            self.assertFalse(marker.exists(), result.stdout + result.stderr)
            self.assertFalse(output.exists())
            return result

    def test_interlock_file_removed(self):
        self.assertFalse((ROOT / "platform/embedded/experiment.py").exists())

    def test_direct_run_reaches_each_boards_own_validation_without_env_opt_in(self):
        for board, options, message in (
            ("qemu", ("--arm64-features",), "--arm64-features requires --board de25-nano"),
            ("qemu", ("--sd-bus-width", "4"), "SD transport options require --board de25-nano"),
            ("qemu", ("--sd-multi-block",), "SD transport options require --board de25-nano"),
            ("qemu", ("--sd-cmd23",), "SD transport options require --board de25-nano"),
            ("qemu", ("--sd-adma2",), "SD transport options require --board de25-nano"),
            ("qemu", ("--appliance-writable-storage",), "SD write diagnostics require --board de25-nano"),
            ("de25-nano", (), "--board de25-nano requires --profile from the firmware handoff"),
        ):
            with self.subTest(board=board, options=options):
                result = self.run_direct(board, options)
                self.assertEqual(result.returncode, 2)
                self.assertIn(message, result.stderr)

    def test_launcher_make_targets_forward_the_same_inputs_and_output(self):
        inputs = ["--uboot-build", "/u-boot", "--entry-build", "/entry", "--native-build", "/sdk",
                  "--recovery-kit", "/recovery", "--launcher-staging", "/launcher files",
                  "--recovery-profile", "return-trace", "--recovery-source-root", "/source"]
        for output in ("out/de25-nano-embedded", "out/custom image"):
            for target, script in (("de25-embedded-image", "launcher_image.py"),
                                   ("verify-de25-embedded-image", "launcher_image_verify.py")):
                with self.subTest(target=target, output=output):
                    command = ["make", "--no-print-directory", "--dry-run", target, "PYTHON=python3",
                               "DE25_EMBEDDED_ARGS=" + shlex.join(inputs)]
                    if output != "out/de25-nano-embedded":
                        command.append("DE25_EMBEDDED_OUTPUT=" + output)
                    run = subprocess.run(command, cwd=ROOT, check=True, capture_output=True, text=True)
                    self.assertEqual(shlex.split(run.stdout.splitlines()[-1]), [
                        "python3", "platform/embedded/nano/" + script, *inputs, "--output", output,
                    ])

    def test_dualboot_make_targets_forward_the_same_inputs_and_output(self):
        inputs = ["--linux-image", "/linux.img", "--selector-uboot-build", "/selector",
                  "--fesos-uboot-build", "/tamago", "--fesos-staging", "/staging files",
                  "--default-os", "fesos"]
        for output in ("out/de25-nano-dualboot", "out/custom dualboot"):
            for target, script in (("de25-dualboot-image", "dualboot_image.py"),
                                   ("verify-de25-dualboot-image", "dualboot_image_verify.py")):
                with self.subTest(target=target, output=output):
                    command = ["make", "--no-print-directory", "--dry-run", target, "PYTHON=python3",
                               "DE25_DUALBOOT_ARGS=" + shlex.join(inputs)]
                    if output != "out/de25-nano-dualboot":
                        command.append("DE25_DUALBOOT_OUTPUT=" + output)
                    run = subprocess.run(command, cwd=ROOT, check=True, capture_output=True, text=True)
                    self.assertEqual(shlex.split(run.stdout.splitlines()[-1]), [
                        "python3", "platform/embedded/nano/" + script, *inputs, "--output", output,
                    ])
