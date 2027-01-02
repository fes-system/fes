"""Wet PLL source staging and independent managed GHRD constraint attestation."""
import gzip
from hashlib import sha256
import json
from pathlib import Path
import re
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from boards.de25nano.scanout import linux_dma
from test_dreamcast_wet_profile import build, managed

ROOT = build.MISTEROSS
REFERENCE_LINE = b"create_clock -name dreamcast_audio_ref50 -period 20.000 [get_ports CLOCK1_50]\n"


class WetClockSourceTests(unittest.TestCase):
    def test_guest_clock_only_switches_the_existing_audio_input(self):
        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            core, extras = build.prepare_system(
                tree, board_loader=True, board_gdrom=True, hps_boot=True, native_aica=True,
                aica_sdram=True, aica_audio=True, aica_wet_dsp=True, aica_wave_service=True,
            )
            path = tree / (build.PROJECT + ".sv")
            build.board_top(tree, core, extras, managed=True, aica_sdram=True, aica_audio=True)
            ordinary = path.read_text()
            physical, _, _ = build.board_top(tree, core, extras, managed=True,
                aica_sdram=True, aica_audio=True, wet_audio_ref=True)
            self.assertIn("CLOCK1_50", physical)
            audio_anchor = "    fes_dreamcast_audio guest_audio (\n        .CLOCK0_50(CLOCK0_50),"
            self.assertEqual(ordinary.count(audio_anchor), 1)
            expect = ordinary.replace(audio_anchor, audio_anchor.replace("(CLOCK0_50)", "(CLOCK1_50)"))
            expect = expect.replace("    input wire CLOCK0_50,\n",
                                    "    input wire CLOCK0_50,\n    input wire CLOCK1_50,\n", 1)
            self.assertEqual(path.read_text(), expect)
            with self.assertRaises(ValueError):
                build.board_top(tree, core, extras, managed=True, wet_audio_ref=True)

    def test_memory_system_is_connected_as_on_the_mister_board(self):
        # The same system on the other board top, which a fitted port uses.
        board = (build.HERE.parent / "mister_shell/fes_mister_lpddr_board.v").read_text()
        instance = board[board.index("fes_mister_emif_b memory ("):]
        connections = lambda text: dict(re.findall(r"\.(\w+)\(((?:[^()]|\([^()]*\))*)\)", text))
        self.assertEqual(set(connections(instance)), set(build.MEMORY_PORTS))
        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            for jtag in (True, False):
                core, extras = build.prepare_system(tree, board_loader=True, board_gdrom=True, hps_boot=True,
                                                    **({} if jtag else {"jtag_loader": False}))
                build.board_top(tree, core, extras, managed=True)
                text = (tree / (build.PROJECT + ".sv")).read_text()
                memory = text[text.index(f"    {build.MEMORY} memory ("):]
                memory, reader = memory.split(");\n", 1)
                memory = connections(memory)
                self.assertEqual({name for name in memory if name.startswith("loader_")} != set(), jtag)
                self.assertEqual({name for name in memory if not name.startswith("loader_")}, set(build.MEMORY_PORTS))
                # The calibration port reads one address and never writes.
                lite = {name.removeprefix(build.PREFIX + "s0_axi4lite_"): net for name, net in memory.items()
                        if "axi4lite" in name}
                self.assertEqual(lite["araddr"], build.CALIBRATION_STATUS)
                for name, net in lite.items():
                    if name[:2] in ("aw", "wd", "ws", "wv", "br") and build.MEMORY_PORTS[
                            build.PREFIX + "s0_axi4lite_" + name][0] == "input":
                        self.assertEqual(net, "'0", name)
                self.assertEqual(connections(reader), {
                    "clk": "CLOCK0_50", "reset_n": "calibration_reset_n", "calibrated": "calibrated",
                    "arvalid": "cal_arvalid", "arready": "cal_arready", "rdata_calibrated": "cal_rdata[0]",
                    "rvalid": "cal_rvalid", "rready": "cal_rready"})

    def test_ip_comes_from_quartus_and_is_checked(self):
        runs = []
        hps = SimpleNamespace(run_logged=lambda command, *_: runs.append(command[-1].rpartition("/")[2]))
        with tempfile.TemporaryDirectory() as temp, patch.object(build.LPDDR4B, "check") as check, \
                patch.object(build.audio, "check_pll") as pll:
            folder = Path(temp)
            build.make_ip(hps, "qsys", folder, folder, aica_audio=True, jtag_loader=False)
            self.assertEqual(runs, ["ip_files.tcl", build.LPDDR4B.SCRIPT])
            check.assert_called_once_with(folder, build.MEMORY)
            pll.assert_called_once()
            with self.assertRaisesRegex(ValueError, "no JTAG loader"):
                build.make_ip(hps, "qsys", folder, folder)
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp, "av_pll.ip")
            for text in ('<ip xmlns:b="b" xmlns:a="a"/>', '<ip xmlns:a="a" xmlns:b="b"/>'):
                path.write_text(text)
                self.assertEqual(build.audio.pll_digest(path), sha256(b"<ip></ip>").hexdigest())
            path.write_text("<ip")
            self.assertIsNone(build.audio.pll_digest(path))

    def test_locations_require_known_pin_exact_roles_and_no_conflict(self):
        qsf = 'set_location_assignment PIN_V16 -to CLOCK1_50\n'
        qsf += 'set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to CLOCK1_50\n'
        qsf += 'set_global_assignment -name HPS_INITIALIZATION "HPS FIRST"\n'
        staged = managed.wet_audio_locations(qsf)
        self.assertEqual(managed.wet_audio_locations(staged, staged=True), staged)
        for atom, site in managed.WET_AUDIO_PLL_SITES.items():
            row = f"set_location_assignment {site} -to {{{atom}}}\n"
            for bad in (staged.replace(row, ""), staged + row,
                        staged + f"set_location_assignment {site} -to other\n",
                        staged.replace(row, row.replace(site, "IOPLL_X63_Y53_N0"))):
                with self.subTest(atom=atom, bad=bad), self.assertRaises(ValueError):
                    managed.wet_audio_locations(bad, staged=True)
        for bad in (staged, qsf.replace("PIN_V16", "PIN_V12"), qsf.replace("HPS FIRST", "FPGA FIRST")):
            with self.assertRaises(ValueError):
                managed.wet_audio_locations(bad)

    def test_managed_sdc_derivation_requires_explicit_wet_setting(self):
        fixture = ROOT / "tests/fixtures/de25_managed_jtag_sdc.json.gz"
        files = json.loads(gzip.decompress(fixture.read_bytes()))["files"]
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            project.mkdir()
            for name, text in files.items():
                (project / name).write_text(text)
            linux_dma.retire_managed_jtag_constraints(project)
            sdc = project / "ghrd_timing.sdc"
            dry = sdc.read_bytes()
            with self.assertRaises(ValueError):
                linux_dma.verify_managed_debug_constraints(project, wet_audio_ref=True)
            receipt = linux_dma.add_wet_audio_reference(project)
            wet = sdc.read_bytes()
            self.assertIn(REFERENCE_LINE, wet)
            self.assertEqual(wet.replace(b"\n" + REFERENCE_LINE, b""), dry)
            self.assertEqual(linux_dma.verify_managed_debug_constraints(project, wet_audio_ref=True), receipt)
            with self.assertRaises(ValueError):
                linux_dma.verify_managed_debug_constraints(project)
            with self.assertRaises(ValueError):
                linux_dma.add_wet_audio_reference(project)
            sdc.write_bytes(wet.replace(b"20.000 [get_ports CLOCK1_50]", b"40.000 [get_ports CLOCK1_50]"))
            with self.assertRaises(ValueError):
                linux_dma.verify_managed_debug_constraints(project, wet_audio_ref=True)
