"""Focused test of the high-clock display reply derivation and RAM binding."""
from pathlib import Path
import subprocess
import tempfile
import unittest

from boards.de25nano.pcp5 import video_mailboxes

HERE = Path(__file__).resolve().parent
RTL = HERE.parents[2] / "cores/fes-pc386/rtl"


class VideoMailboxTests(unittest.TestCase):
    def test_native_ram_report_requires_width_and_two_clocks(self):
        header = "; Name ; Type ; Mode ; Clock Mode ; Port A Depth ; Port A Width ; Port B Depth ; Port B Width ; M20K blocks ;\n"
        report = "; Fitter RAM Summary ;\n" + header + "".join(
            f"; board|{name}|data_store|RAM ; M20K ; Simple Dual Port ; Dual Clocks ; 2 ; {width} ; 2 ; {width} ; 1.000 ;\n"
            for name, width in (("display|crossing|reply_payload", 17),))
        self.assertEqual(list(video_mailboxes.fit_evidence(report)), ["reply_payload"])
        with self.assertRaisesRegex(ValueError, "display[|]crossing[|]reply_payload"):
            video_mailboxes.fit_evidence(report.replace("Dual Clocks", "Single Clock", 1))
        with self.assertRaisesRegex(ValueError, "display[|]crossing[|]reply_payload"):
            video_mailboxes.fit_evidence(report.replace("; 17 ;", "; 18 ;", 1))

    def test_async_display_board_clock_bindings(self):
        display = video_mailboxes.DISPLAY_CDC
        files = {
            "fes_de25_pc386_standard.v": (HERE.parent / "pc386/fes_de25_pc386_standard.v").read_bytes(),
            "fes_de25_min_session_display.v": (HERE.parent / "scanout/fes_de25_min_session_display.v").read_bytes(),
            display: video_mailboxes.derive_display_reply((RTL.parents[1] / "fes-common/rtl" / display).read_bytes()),
        }
        video_mailboxes.check_display_clocks(files)
        files[display] = files[display].replace(b".rd_clk(clk_sys)", b".rd_clk(pixel_clk)")
        with self.assertRaisesRegex(ValueError, "display reply clock binding"):
            video_mailboxes.check_display_clocks(files)

    def test_async_display_reply(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            display = path / video_mailboxes.DISPLAY_CDC
            display.write_bytes(video_mailboxes.derive_display_reply(
                (RTL.parents[1] / "fes-common/rtl" / display.name).read_bytes()))
            run = subprocess.run(
                ["verilator", "--binary", "--timing", "--assert", "--top-module", "video_mailboxes_tb",
                 "-Wno-fatal", "-j", "2", "--Mdir", str(path / "obj"),
                 *(str(HERE / name) for name in video_mailboxes.RTL), str(display),
                 str(HERE / "video_mailboxes_tb.sv")],
                text=True, capture_output=True, timeout=60)
            self.assertEqual(run.returncode, 0, run.stderr)
            run = subprocess.run([str(path / "obj/Vvideo_mailboxes_tb")], text=True,
                                 capture_output=True, timeout=15)
            self.assertEqual(run.returncode, 0, run.stdout + run.stderr)
            self.assertIn("video mailbox PASS", run.stdout)


if __name__ == "__main__":
    unittest.main()
