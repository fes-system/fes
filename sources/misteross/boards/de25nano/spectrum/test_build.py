"""Derivation contracts for the DE25 ZX Spectrum component (no simulator or Quartus)."""
from pathlib import Path
import hashlib
import importlib.util
import sys
import unittest

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
SPECTRUM = ROOT / "cores/fes-spectrum/rtl"


def load(name):
    spec = importlib.util.spec_from_file_location("de25_spectrum_" + name, HERE / (name + ".py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


derive = load("derive")


class Derivations(unittest.TestCase):
    def test_machine_gains_only_the_firmware_port_and_registered_resets(self):
        source = (SPECTRUM / "spectrum_machine.sv").read_bytes()
        result, record = derive.retarget_machine(source)
        self.assertNotIn(b"spectrum_rom", result)
        self.assertNotIn(b"ROM_FILE", result)
        self.assertEqual(result.count(b"fes_spectrum_firmware_rom #(.KIB(FIRMWARE_KIB)) rom ("), 1)
        self.assertEqual(result.count(b"firmware_write_enable"), 2)
        self.assertEqual(record["source_sha256"], derive.sha(source))
        # Every other line of the DE10 machine is compiled as it is.
        kept = set(source.splitlines())
        added = [line for line in result.splitlines() if line not in kept]
        self.assertEqual(len(added), 27)

    def test_a_changed_machine_is_refused(self):
        source = (SPECTRUM / "spectrum_machine.sv").read_bytes()
        with self.assertRaises(ValueError):
            derive.retarget_machine(source.replace(b"spectrum_rom #(", b"spectrum_rom  #("))
        with self.assertRaises(ValueError):
            derive.retarget_machine(source + derive.ROM_BEFORE)

    def test_block_memory_hints_are_the_only_ram_change(self):
        for name in derive.RAM_FILES:
            source = (SPECTRUM / name).read_bytes()
            result, _ = derive.retarget_ram(name, source)
            self.assertNotIn(b"M10K", result.replace(b"M10K blocks", b""))
            self.assertEqual(result.replace(b'"M20K"', b'"M10K"'), source)

    def test_transport_selects_standard_includes(self):
        source = (HERE.parent / "zx81-hps/fes_de25_computer.v").read_bytes()
        result, _ = derive.transport(source)
        self.assertEqual(result.count(b"\nmodule "), 1)
        self.assertIn(b"module fes_de25_computer_transport (", result)
        self.assertIn(b'`include "generated/fes_de25_computer.vh"', result)
        self.assertIn(b"`FES_DE25_COMPUTER_VIDEO_STATUS_OFFSET: read_value = video_status", result)
        with self.assertRaises(ValueError):
            derive.transport(source.replace(derive.TRANSPORT_MARKER, b""))

    def test_component_lists_every_staged_file(self):
        build = load("build")
        derived_expected = {"spectrum_machine_de25.sv", "spectrum_ram_de25.v", "spectrum_tape_de25.v",
                            "fes_de25_computer_transport.v"}
        files, derived, _ = build.board.component_files(
            build, build.board.capture(build, model="spectrum"), model="spectrum")
        tcl = files["fes_de25_spectrum_standard_hw.tcl"].decode()
        named = set()
        for group in __import__("re").findall(r"foreach file \{([^}]*)\}", tcl):
            named |= set(group.split())
        named.add("fes_de25_spectrum_standard.v")
        staged = {Path(name).name for name in files} - {"fes_de25_spectrum_standard_hw.tcl"}
        self.assertEqual(named, staged)
        self.assertEqual(set(derived), derived_expected)

    def test_signoff_bases_match_spectrum_sdc_and_sources(self):
        if str(ROOT) not in sys.path:
            sys.path.insert(0, str(ROOT))
        table = load("signoff_bases")
        for rel, expected in table.SOURCES.items():
            self.assertEqual(hashlib.sha256((ROOT / rel).read_bytes()).hexdigest(), expected, rel)
        sdc = (HERE / "spectrum-clocks.sdc").read_text()
        for line in (*table.WINDOW_BASE_SDC, *table.WINDOW_FAULT_SDC, *table.MIN_SCANOUT_SDC):
            self.assertIn(line, sdc)


if __name__ == "__main__":
    unittest.main()
