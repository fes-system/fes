# SPDX-License-Identifier: MIT
"""pc386_system lints clean with the status ring off (the default) and on.

The system benches build with the ring on, so nothing else elaborates the
default: a signal only the ring drove would go unnoticed there."""
from pathlib import Path
import shutil
import subprocess
import sys
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
from scripts import sim_fes_pc386 as sim  # noqa: E402


@unittest.skipUnless(shutil.which('verilator'), 'Verilator is required to lint pc386_system')
class StatusRingOptionTest(unittest.TestCase):
    def lint(self, *parameters):
        """Verilator's lint of pc386_system as the system bench builds it, with these -G parameters."""
        waivers = [sim.CORE / 'sim' / name for name in ('system_probe.vlt', 'pc386.vlt', 'pc386_audio.vlt', 'pc386_vga.vlt')]
        compat = (['-DFES_PC386_VERILATOR_5054', str(sim.CORE / 'sim/pc386_verilator_5054.vlt')]
                  if sim.verilator_supports_procassinit('verilator') else [])
        command = ['verilator', '--lint-only', '--top-module', 'pc386_system', '-Wall', '-Wno-UNUSEDSIGNAL',
                   '-Wno-DECLFILENAME', '-Wno-TIMESCALEMOD', *map(str, waivers), *compat,
                   *(f'-I{sim.COMMON / path}' for path in ('vendor/kf8259', 'vendor/kf8253', 'generated')),
                   *parameters, *map(str, sim.SYSTEM_RTL)]
        return subprocess.run(command, cwd=sim.ROOT, capture_output=True, text=True)

    def test_the_default_build_has_no_ring_and_drives_everything(self):
        result = self.lint()
        self.assertEqual(result.returncode, 0, result.stderr[-2000:])

    def test_the_ring_build_lints_clean(self):
        result = self.lint("-GSTATUS_RING=1'b1")
        self.assertEqual(result.returncode, 0, result.stderr[-2000:])

    def test_the_clock_count_runs_outside_the_ring(self):
        system = (sim.CORE / 'rtl/pc386_system.sv').read_text()
        status = (sim.CORE / 'rtl/pc386_status.sv').read_text()
        self.assertIn("always @(posedge clk) system_clocks <= system_clocks + 64'd1;", system)
        self.assertIn('input wire [63:0] clocks', status)


if __name__ == '__main__':
    unittest.main()
