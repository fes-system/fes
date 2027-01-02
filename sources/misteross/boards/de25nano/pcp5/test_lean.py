"""Exercise guest I/O on the lean motherboard's actual DE25-derived AT RTL."""
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.pc386 import derive
from boards.de25nano.pcp5 import lean
from boards.de25nano.pcp5.fit_shell import HERE, MODULE, fixture
from scripts import sim_fes_pc386 as sim


def lean_sources():
    rtl = MODULE / "cores/fes-pc386/rtl"
    files = {}
    for part, transform in (("at_core", derive.retarget_at_core), ("machine", derive.retarget_machine),
                            ("system", derive.retarget_system), ("rtc", derive.retarget_rtc),
                            ("ata", derive.retarget_ata), ("uart", derive.retarget_uart),
                            ("io", derive.retarget_io)):
        name = "pc386_" + part + ".sv"
        files[name], _ = transform((rtl / name).read_bytes())
    return lean.configure(files)


class LeanTests(unittest.TestCase):
    def test_derived_machine_and_same_boundary(self):
        sources = lean_sources()
        self.assertEqual(fixture("shell", {}), fixture("lean", {}))
        system = sources["pc386_system.sv"]
        machine = sources["pc386_machine.sv"]
        self.assertIn(b"EMS_PAGES = 8'd0", system)
        self.assertIn(b".ems_pages(EMS_PAGES)", system)
        self.assertNotIn(b".floppy_type(6'd0)", system)
        self.assertNotIn(b"pc386_ems ems (", machine)
        self.assertIn(b"pc386_atapi #(", sources["pc386_at_core.sv"])
        self.assertIn(b"pc386_floppy_verify floppy_verify_pass (", machine)
        self.assertIn(b"pc386_fdc #(", sources["pc386_at_core.sv"])
        self.assertIn(b"pc386_vga #(", machine)
        self.assertIn(b"pc386_audio #(", system)

    def test_at_cpu_ports(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(sim, "OUTPUT", Path(temp)):
            files = lean_sources()
            derived = Path(temp) / "rtl"
            derived.mkdir()
            rtl = []
            for path in sim.AT_RTL:
                if path.name in files:
                    replacement = derived / path.name
                    replacement.write_bytes(files[path.name])
                    rtl.append(replacement)
                else:
                    rtl.append(path)
            executable = sim.verilate("verilator", "lean", "pc386_at_core", tuple(rtl),
                                      HERE / "lean_devices_tb.cpp", [], 4)
            run = subprocess.run([executable], capture_output=True, text=True, timeout=30)
            self.assertEqual(run.returncode, 0, run.stdout + run.stderr)


if __name__ == "__main__":
    unittest.main()
