"""Wet PLL source staging and independent managed GHRD constraint attestation."""
import gzip
import json
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.scanout import linux_dma
from test_dreamcast_wet_profile import build, managed

ROOT = build.MISTEROSS
REFERENCE_LINE = b"create_clock -name dreamcast_audio_ref50 -period 20.000 [get_ports CLOCK1_50]\n"
HPS_CLOCK_QSF = ('set_location_assignment PIN_V16  -to CLOCK1_50\n'
                 'set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to CLOCK1_50\n'
                 'set_global_assignment -name HPS_INITIALIZATION "HPS FIRST"\n')


class WetClockSourceTests(unittest.TestCase):
    def test_guest_clock_only_switches_the_existing_audio_input(self):
        memory = [f"{build.PREFIX}mem_{i}" for i in range(12)]
        calibration = [f"{build.PREFIX}s0_axi4lite_test_{i}" for i in range(19)]
        vendor = {
            "EMIF_Qsys/EMIF_Qsys_bb.v": "module mock(\n" +
            ",\n".join(f"input wire {name}" for name in memory + calibration) + "\n);",
            "golden_top.v": "\n".join(f".{name}(LPDDR4B_TEST_{i})" for i, name in enumerate(memory)),
        }
        with tempfile.TemporaryDirectory() as temp:
            tree = Path(temp)
            core, extras = build.prepare_system(
                tree, board_loader=True, board_gdrom=True, hps_boot=True, native_aica=True,
                aica_sdram=True, aica_audio=True, aica_wet_dsp=True, aica_wave_service=True,
            )
            path = tree / (build.PROJECT + ".sv")
            build.board_top(tree, core, extras, vendor, managed=True, aica_sdram=True, aica_audio=True)
            ordinary = path.read_text()
            physical, _, _ = build.board_top(tree, core, extras, vendor, managed=True,
                aica_sdram=True, aica_audio=True, wet_audio_ref=True)
            self.assertIn("CLOCK1_50", physical)
            audio_anchor = "    fes_dreamcast_audio guest_audio (\n        .CLOCK0_50(CLOCK0_50),"
            self.assertEqual(ordinary.count(audio_anchor), 1)
            expect = ordinary.replace(audio_anchor, audio_anchor.replace("(CLOCK0_50)", "(CLOCK1_50)"))
            expect = expect.replace("    input wire CLOCK0_50,\n",
                                    "    input wire CLOCK0_50,\n    input wire CLOCK1_50,\n", 1)
            self.assertEqual(path.read_text(), expect)
            with self.assertRaises(ValueError):
                build.board_top(tree, core, extras, vendor, managed=True, wet_audio_ref=True)

    def test_locations_require_known_pin_exact_roles_and_no_conflict(self):
        qsf = HPS_CLOCK_QSF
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

    def test_gapc_attests_physical_clock_path_and_constraint(self):
        fixture = ROOT / "tests/fixtures/de25_managed_jtag_sdc.json.gz"
        files = json.loads(gzip.decompress(fixture.read_bytes()))["files"]
        qsf = managed.wet_audio_locations(HPS_CLOCK_QSF)
        top = build.instance(build.PROJECT, "dreamcast_guest", {"CLOCK0_50": "CLOCK0_50", "CLOCK1_50": "CLOCK1_50"})
        guest = build.instance("fes_dreamcast_audio", "guest_audio", {"CLOCK0_50": "CLOCK1_50"})
        with tempfile.TemporaryDirectory() as temp:
            project = Path(temp) / "project"
            project.mkdir()
            for name, text in files.items():
                (project / name).write_text(text)
            linux_dma.retire_managed_jtag_constraints(project)
            with self.assertRaises(ValueError):
                managed.verify_gapc_audio_reference(project, qsf, top, guest)
            linux_dma.add_wet_audio_reference(project)
            managed.verify_gapc_audio_reference(project, qsf, top, guest)
            for args in ((HPS_CLOCK_QSF, top, guest),
                         (qsf, top.replace(".CLOCK1_50(CLOCK1_50)", ".CLOCK1_50(CLOCK0_50)"), guest),
                         (qsf, top.replace(".CLOCK0_50(CLOCK0_50)", ".CLOCK0_50(CLOCK1_50)"), guest),
                         (qsf, top, guest.replace(".CLOCK0_50(CLOCK1_50)", ".CLOCK0_50(CLOCK0_50)"))):
                with self.subTest(args=args), self.assertRaises(ValueError):
                    managed.verify_gapc_audio_reference(project, *args)
