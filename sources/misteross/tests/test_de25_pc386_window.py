"""The DE25 pc386 window's directed benches: the control block's grant rules, the arbiter, the hold path
through the guards, and the fault record."""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile
import unittest

from boards.de25nano.machine.window_guard import retarget_window_guard

ROOT = Path(__file__).resolve().parents[1]
PC386 = ROOT / 'boards/de25nano/pc386'
SHARED_RTL = ROOT / 'boards/de25nano/shared-rtl'
COMMON = ROOT / 'cores/fes-common'


@unittest.skipUnless(shutil.which('verilator'), 'Verilator is required for the window benches')
class De25Pc386WindowBenchTests(unittest.TestCase):
    def run_bench(self, top, rtl, bench, extra=(), seeds=('1',), *, guard=False):
        with tempfile.TemporaryDirectory() as work:
            if guard:
                source = COMMON / 'rtl/fes_hps_ddr_guard.v'
                derived = Path(work) / source.name
                derived.write_bytes(retarget_window_guard(source.read_bytes())[0])
                extra = (*extra, derived)
            subprocess.run(['verilator', '--cc', '--exe', '--build', '-O2', '-Wno-fatal', '--top-module', top,
                            f'-I{PC386}', f'-I{SHARED_RTL}', f'-I{COMMON / "generated"}', '--Mdir', work, str(PC386 / rtl),
                            *map(str, extra), str(PC386 / bench)],
                           check=True, capture_output=True, text=True)
            for seed in seeds:
                with self.subTest(seed=seed):
                    result = subprocess.run([str(Path(work) / f'V{top}')], capture_output=True, text=True,
                                            env={**os.environ, 'SEED': seed})
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                    self.assertIn('PASS', result.stdout)

    def test_486dx_cached_cpu_port(self):
        for max_burst in (2, 255):
            with self.subTest(max_burst=max_burst):
                self.run_bench('fes_i486dx_read_cache', 'i486dx/fes_i486dx_read_cache.sv',
                               'i486dx/sim/read_cache_tb.cpp', ('-GINDEX_BITS=4', f'-GMAX_BURST={max_burst}',
                                                              '-CFLAGS', f'-DREAD_CACHE_MAX_BURST={max_burst}'),
                               seeds=('1', '2', '3'))

    def test_486dx_production_cache_capacity(self):
        for ram_mib in (16, 32):
            with self.subTest(ram_mib=ram_mib):
                self.run_bench('fes_i486dx_read_cache', 'i486dx/fes_i486dx_read_cache.sv',
                               'i486dx/sim/read_cache_tb.cpp',
                               ('-GINDEX_BITS=13', '-GMAX_BURST=2', "-GBANK_HIGH_INDEX=1'b1", f'-GRAM_MIB={ram_mib}',
                                '-CFLAGS', f'-DREAD_CACHE_INDEX_BITS=13 -DREAD_CACHE_MAX_BURST=2 -DREAD_CACHE_RAM_MIB={ram_mib}'),
                               seeds=('1', '2', '3'))

    def test_control_grant_rules(self):
        self.run_bench('fes_de25_hps_window_control', SHARED_RTL / 'fes_de25_hps_window_control.v',
                       SHARED_RTL / 'window_control_tb.cpp')

    def test_arbiter(self):
        # Write gaps, guard-style cuts, 4 KiB crossings: three seeds.
        self.run_bench('fes_de25_window_arbiter', SHARED_RTL / 'fes_de25_window_arbiter.v', SHARED_RTL / 'window_arbiter_tb.cpp',
                       seeds=('1', '2', '3'))

    def test_holds_cut_bursts_through_the_guards(self):
        self.run_bench('window_hold_tb', SHARED_RTL / 'window_hold_tb.v', SHARED_RTL / 'window_hold_tb.cpp',
                       (SHARED_RTL / 'fes_de25_hps_window.v', SHARED_RTL / 'fes_de25_window_arbiter.v'),
                       seeds=('1', '2', '3'), guard=True)

    def test_hps_reset_holds_pc386_until_a_fresh_grant_reaches_a_held_machine(self):
        self.run_bench('pc386_reset_hold_tb', 'fes_de25_pc386_standard.v',
                       'sim/pc386_reset_hold_tb.cpp',
                       (SHARED_RTL / 'fes_de25_hps_window.v', PC386 / 'sim/pc386_reset_hold_tb.v'), guard=True)
        wrapper = (PC386 / 'fes_de25_pc386_standard.v').read_text()
        self.assertIn('.p0_reset(p0_reset), .p1_reset(p1_reset), .p2_reset(p2_reset)', wrapper)
        for port in range(3):
            self.assertIn(f'assign p{port}_reset = p{port}_guard_reset || restart_held[{port+1}];', wrapper)
        self.assertIn('.reset(arb_reset || restart_held[4])', wrapper)
        self.assertIn('.hold(window_hold)', wrapper)
        self.assertIn('.machine_held(window_hold)', wrapper)

    def test_fault_record_keeps_the_first_fault(self):
        self.run_bench('fes_de25_hps_window', SHARED_RTL / 'fes_de25_hps_window.v', SHARED_RTL / 'window_fault_tb.cpp',
                       guard=True)


if __name__ == '__main__':
    unittest.main()
