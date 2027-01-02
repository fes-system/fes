"""Unit tests for the shared DE25 128-bit PCM2 stereo capture writer."""
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))
from scripts.verilator_waivers import lint_config  # noqa: E402
SHARED = ROOT / "boards/de25nano/shared-rtl"
RTL = SHARED / "fes_de25_pcm_capture.v"
TB = SHARED / "pcm_capture_tb.cpp"


class De25PcmCaptureTest(unittest.TestCase):
    @unittest.skipUnless(shutil.which("verilator"), "verilator not installed")
    def test_lint_and_verilator_simulation(self):
        subprocess.run(
            ["verilator", *lint_config(), "--lint-only", "-Wall", "--top-module", "fes_de25_pcm_capture", str(RTL)],
            check=True,
        )
        # The same bench on the second of two rates, with the first too fast for it.
        rate = ["-GSAMPLE_ACC_INC=16'd1", "-GSAMPLE_ACC_MOD=16'd64"]
        second = ["-GSAMPLE_ACC_INC=16'd1", "-GSAMPLE_ACC_MOD=16'd3", "-GALT_ACC_INC=16'd1", "-GALT_ACC_MOD=16'd64",
                  "-CFLAGS", "-DALT_RATE"]
        for top, options in (("fes_de25_pcm_capture", rate), ("fes_de25_pcm_capture_rates", second)):
            with self.subTest(top=top), tempfile.TemporaryDirectory(prefix="fes-pcm-capture-") as tmp:
                subprocess.run(
                    [
                        "verilator", *lint_config(), "--cc", "--exe", "--build", "-j", "4", "-O2", "-Wall",
                        *options, "--top-module", top, "--prefix", "Vfes_de25_pcm_capture",
                        "--Mdir", tmp,
                        str(RTL), str(TB),
                    ],
                    check=True,
                )
                subprocess.run([str(Path(tmp) / "Vfes_de25_pcm_capture")], check=True)


if __name__ == "__main__":
    unittest.main()
