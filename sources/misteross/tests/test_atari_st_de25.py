"""The Atari ST's DE25 machine and package against the shared DE25 rules (ADR 0013)."""
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

from boards.de25nano.producers import build_atari_st_package as atari_st
from scripts import quartus_jobs
from tests import (test_build_de25_machine_package as machine_package, test_de25_machine_constraints,
                   test_de25_machine_findings, test_de25nano_machines)

ROOT = Path(__file__).resolve().parents[1]
BOARD = ROOT / "boards/de25nano"
AtariStDerivations = test_de25nano_machines.suite("de25_atari_st_build_tests", "atari-st")


class AtariStMachineTest(unittest.TestCase):
    @unittest.skipUnless(shutil.which("tclsh"), "Tcl required")
    def test_sdc_gp_endpoint_patterns_are_literal(self):
        test_de25_machine_constraints.check_sdc(self, BOARD / "atari-st/atari-st-clocks.sdc")

    def test_uses_the_window_and_no_response_fifo_storage(self):
        source = (BOARD / "atari-st/build.py").read_text()
        self.assertIn("\nWINDOW = True\n", source)
        self.assertNotIn("RESPONSE_FIFO_STORAGE", source)

    def test_signoff_table_reviews_the_min_scanout_frame_status_rows(self):
        test_de25_machine_findings.check_min_scanout_frame_status(
            self, "fes.atari-st", "atari-st/atari-st-clocks.sdc")

    def test_a_package_record_selects_the_signoff_review(self):
        findings = test_de25_machine_findings.mf
        with tempfile.TemporaryDirectory() as temporary:
            fit = Path(temporary) / "signoff"
            fit.mkdir()
            (fit.parent / "build-inputs.json").write_text(json.dumps({"parameters": {
                "core_id": "fes.atari-st", "signoff_findings_review_policy": findings.POLICY}}))
            self.assertTrue(findings.selected(fit))

    def test_build_and_producer_declare_the_vendor_archive(self):
        for relative in ("boards/de25nano/atari-st/build.py", atari_st.RECIPE):
            with self.subTest(path=relative):
                self.assertIsNotNone(quartus_jobs._VENDOR_DECL.search((ROOT / relative).read_text(encoding="utf-8")))
                self.assertEqual(quartus_jobs.resolve_vendor_need(None, ["python3", relative]), "de25")

    @unittest.skipUnless(test_de25nano_machines.TOOLS, "requires Verilator and C++")
    def test_520st_on_the_standard_shell(self):
        test_de25nano_machines.MachineSimulationTests.simulate(self, "atari-st", 2400)


class AtariStPackageTest(machine_package.MachineProducerFixture):
    PRODUCERS = (atari_st,)

    def test_record_binds_model_memory_clock_and_firmware(self):
        machine_package.check_record(self, atari_st, "520st", 196608, "fes.atari-st", "atari-st-firmware",
                                     guest_memory="hps-window", machine_clock_hz=52222222)
        with self.assertRaisesRegex(machine_package.shared.BuildError, "no model"):
            self.record(atari_st, "1040st")

    def test_manifest_is_the_runtime_contract(self):
        machine_package.check_manifest(
            self, atari_st, "520st", 196608, "fes.atari-st", "atari-st-firmware",
            {"fes.mouse.relative", "fes.media.atari-st-floppy", "fes.media.atari-st-floppy-write",
             "fes.media.atari-st-floppy-geometry"} | machine_package.WINDOW_INTERFACES,
            {"fes.capture.de25-native"}, 0)

    def test_package_carries_source_notices_and_provenance(self):
        record, _ = machine_package.check_source_notice(
            self, atari_st, "520st", ("Hatari v2.5.0", "Copyright 2012 Paulo Simoes"))
        self.assertTrue(set(atari_st.SOURCE_NOTICE.verified_paths()) <= set(json.loads(record)["source_inputs"]))


class AtariStVideoPartReadsTest(unittest.TestCase):
    """tools/audit_video_part_reads.py finds this family's producer by its name."""

    def observe(self, output, *arguments):
        return subprocess.run([sys.executable, "-B", str(ROOT / "tools/audit_video_part_reads.py"),
                               "--producer", "atari-st", "--root", str(ROOT), "--output", str(output),
                               "--", *arguments, "--help"], text=True, capture_output=True, check=False)

    def test_the_real_producer_runs_under_the_observer(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / "reads"
            result = self.observe(output)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("--variant", result.stdout)
            receipt = json.loads((output / "result.json").read_text())
            script = ROOT / "scripts/build_atari_st_video_part.py"
            self.assertEqual((receipt["status"], receipt["producer_sha256"]),
                             ("completed", hashlib.sha256(script.read_bytes()).hexdigest()))
            refused = self.observe(Path(temporary) / "override", "--roo=/elsewhere")
            self.assertNotEqual(refused.returncode, 0)
            self.assertIn("source root only", refused.stderr)

    def test_tool_and_test_files_stay_out_of_the_part_closure(self):
        from scripts import build_atari_st_video_part
        from scripts.functional_execution import source_roots_for_inputs
        from scripts.source_closure import covered
        roots = source_roots_for_inputs(build_atari_st_video_part.INPUTS)
        for path in ("tools/audit_video_part_reads.py", "tests/test_audit_video_part_reads.py"):
            self.assertFalse(covered(path, roots), roots)


if __name__ == "__main__":
    unittest.main()
