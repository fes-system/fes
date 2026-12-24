"""Derivation contracts for the DE25 Commodore 64 component (no simulator or Quartus)."""
from pathlib import Path
import hashlib
import importlib.util
import re
import sys
import unittest

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
C64 = ROOT / "cores/fes-c64/rtl"


def load(name):
    spec = importlib.util.spec_from_file_location("de25_c64_" + name, HERE / (name + ".py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


derive = load("derive")


class Derivations(unittest.TestCase):
    def test_machine_uses_uploaded_firmware_and_external_disk(self):
        source = (C64 / "c64_machine.sv").read_bytes()
        result, record = derive.retarget_machine(source)
        self.assertNotIn(b"c64_rom ", result)
        self.assertEqual(result.count(b"fes_c64_firmware_rom rom ("), 1)
        self.assertEqual(result.count(b"firmware_write_enable"), 2)
        self.assertEqual(record["source_sha256"], derive.sha(source))
        self.assertNotIn(b"c64_disk_store", result)
        self.assertIn(derive.FETCH_PORTS, result)
        self.assertIn(b".disk_fetch(disk_fetch), .disk_fetch_ready(disk_fetch_ready)", result)
        # Every subsystem takes its own registered reset; none takes the term.
        self.assertNotIn(b".reset(system_reset)", result)
        for group in derive.RESET_GROUPS:
            self.assertEqual(result.count(b".reset(reset_" + group.encode() + b")"), 1)
        # The CPU read bus is declared before anything uses it.
        declaration = result.index(b"    wire [7:0] read_data;")
        self.assertLess(declaration, result.index(b"read_data", declaration - 1) + 1)
        self.assertEqual(result.find(b"read_data"), declaration + len(b"    wire [7:0] "))
        self.assertIn(b"    assign read_data =\n", result)
        self.assertNotIn(b"wire [7:0] read_data =", result)

    def test_a_changed_machine_is_refused(self):
        source = (C64 / "c64_machine.sv").read_bytes()
        with self.assertRaises(ValueError):
            derive.retarget_machine(source.replace(b"    c64_rom rom (", b"    c64_rom  rom ("))
        with self.assertRaises(ValueError):
            derive.retarget_machine(source + derive.ROM_BEFORE)

    def test_block_memory_hints_are_the_only_ram_change(self):
        for name, changes in derive.RAM_FILES.items():
            source = (C64 / name).read_bytes()
            result, _ = derive.retarget_ram(name, source)
            self.assertNotIn(b"M10K", re.sub(rb"//[^\n]*", b"", result))
            for before, after, _ in changes:
                result = result.replace(after, before)
            self.assertEqual(result, source)

    def test_gcr_builder_consumes_only_available_disk_bytes(self):
        source = (C64 / "c64_d64_medium.sv").read_bytes()
        result, record = derive.retarget_medium(source)
        for state in (b"ID_GET0", b"ID_GET1", b"READ_GET"):
            self.assertIn(state + b":if(disk_fetch_ready)begin", result)
        self.assertEqual(record["source_sha256"], derive.sha(source))
        with self.assertRaises(ValueError):
            derive.retarget_medium(source.replace(b"READ_GET:begin", b"READ_GET: begin"))

    def test_frame_store_is_inferred_and_its_reader_reset_synchronized(self):
        source = (C64 / "c64_frame_store.sv").read_bytes()
        result, record = derive.retarget_frame_store(source)
        self.assertNotIn(b"MISTRAL", result)
        self.assertNotIn(b"FES_SIMULATION", result)
        self.assertEqual(result.count(b'(* ramstyle = "M20K" *) reg [7:0] page'), 3)
        self.assertIn(b"read_code <= published_code; read_loaded <= 1'b1;", result)
        self.assertIn(b"frame_start && request_sync != acknowledge", result)
        self.assertEqual(record["derived_sha256"], derive.sha(result))

    def test_vic_exports_raw_pixels_without_frame_store(self):
        source = (C64 / "c64_vic.v").read_bytes()
        result, record = derive.retarget_vic(source)
        self.assertNotIn(b"c64_frame_store", result)
        self.assertIn(b"output wire        raw_pixel_valid,", result)
        self.assertIn(b"wire [17:0] write_address={native_y,write_x};", result)
        self.assertIn(b"assign raw_frame_done = !reset && native_frame_start && frame_started;", result)
        self.assertEqual(record["source_sha256"], derive.sha(source))
        with self.assertRaises(ValueError):
            derive.retarget_vic(source.replace(derive.VIC_SCANOUT_MARKER, b""))

    def test_transport_slice_is_the_shared_module(self):
        source = (HERE.parent / "zx81-hps/fes_de25_computer.v").read_bytes()
        result, _ = derive.transport(source)
        self.assertEqual(result.count(b"\nmodule "), 1)
        self.assertIn(b"module fes_de25_computer_transport (", result)
        with self.assertRaises(ValueError):
            derive.transport(source.replace(derive.TRANSPORT_MARKER, b""))

    def test_no_cyclone_primitive_is_staged(self):
        build = load("build")
        files, _, _ = build.board.component_files(build, build.board.capture(build))
        for name, data in files.items():
            if name.endswith((".v", ".sv")):
                self.assertNotIn(b"MISTRAL_", data, name)
                self.assertNotIn(b"cyclonev_", data, name)

    def test_component_lists_every_staged_file(self):
        build = load("build")
        files, derived, _ = build.board.component_files(build, build.board.capture(build))
        tcl = files["fes_de25_c64_standard_hw.tcl"].decode()
        named = set()
        for group in re.findall(r"foreach file \{([^}]*)\}", tcl):
            named |= set(group.split())
        named.add("fes_de25_c64_standard.v")
        staged = {Path(name).name for name in files} - {"fes_de25_c64_standard_hw.tcl"}
        self.assertEqual(named, staged)
        self.assertNotIn("c64_frame_store_de25.sv", staged)
        self.assertIn("fes_de25_raw_capture_dyn.v", staged)
        for name, data in files.items():
            if name.endswith((".v", ".sv", ".vh")):
                includes = re.findall(rb'(?m)^\s*`include "([^"]+)"', data)
                for included in includes:
                    self.assertIn(Path(included.decode()).name, staged, name)
        self.assertEqual(set(derived), {"c64_machine_de25.sv", "c64_ram_de25.v", "c64_color_ram_de25.v",
            "c64_d64_medium_de25.sv", "c64_vic_de25.v", "c64_sid_8580_lookup_de25.sv",
            "fes_de25_computer_transport.v"})
        self.assertEqual(build.FIRMWARE_BYTES, {"c64": 36864})

    def test_signoff_bases_match_c64_sdc_and_sources(self):
        if str(ROOT) not in sys.path:
            sys.path.insert(0, str(ROOT))
        table = load("signoff_bases")
        for rel, expected in table.SOURCES.items():
            self.assertEqual(hashlib.sha256((ROOT / rel).read_bytes()).hexdigest(), expected, rel)
        sdc = (HERE / "c64-clocks.sdc").read_text()
        for line in (*table.WINDOW_BASE_SDC, *table.WINDOW_FAULT_SDC, *table.MIN_SCANOUT_SDC):
            self.assertIn(line, sdc)

    def test_vic_color_address_flp_40006_basis(self):
        if str(ROOT) not in sys.path:
            sys.path.insert(0, str(ROOT))
        from boards.de25nano.scanout import machine_findings
        table = load("signoff_bases")
        rule = "FLP-40006 - Pipelining Registers That Might Be Recoverable"
        header = (
            "; Bus Name ; Recommended Pipelining Stage Adjustment ; "
            "Minimum Average Slack of One Bit Across Bus ; Bus Width ; Waived ;\n"
        )
        bus = "soc_inst|subsys_periph|fes_scanout|fes_scanout|core|machine|vic|color_address"

        def report(rows):
            summary = f"; {rule} ; Low ; {len(rows)} ; 0 ; resource-usage ;\n"
            if not rows:
                return summary
            body = "".join(f"; {' ; '.join(r)} ;\n" for r in rows)
            return f"{summary}\nStatus: FAIL\n; {rule} ;\n{header}{body}"

        [entry] = machine_findings.review(report([[bus, "-1", "18.421", "18", ""]]), "", table.BASES)
        self.assertEqual(entry["violations"], 1)
        self.assertEqual([(g["name"], g["rows"]) for g in entry["groups"] if g["rows"]],
                         [("c64-vic-color-address-pipeline", 1)])
        self.assertEqual(machine_findings.review(report([]), "", table.BASES), [])
        for bad in (
            [bus.replace("color_address", "other_bus"), "-1", "18.421", "18", ""],
            [bus, "-1", "18.421", "17", ""],
            [bus, "-2", "18.421", "18", ""],
        ):
            with self.subTest(bad=bad), self.assertRaisesRegex(machine_findings.BuildError, "matches 0 bases"):
                machine_findings.review(report([bad]), "", table.BASES)


if __name__ == "__main__":
    unittest.main()
