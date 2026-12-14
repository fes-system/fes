#!/usr/bin/env python3
"""Run unit tests and Verilator simulation for the shared FES clock synthesis library."""
import argparse
from pathlib import Path
import subprocess
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
RTL = ROOT / 'cores/fes-common/rtl/clock'
SIM = ROOT / 'cores/fes-common/sim/clock'


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verilator', default='verilator')
    args = parser.parse_args(argv)

    print('Clock solver unit tests:', flush=True)
    subprocess.run([sys.executable, '-m', 'unittest', '-v', str(RTL / 'test_pll_calc.py')], check=True)

    output = ROOT / 'build/sim/fes-clock'
    output.mkdir(parents=True, exist_ok=True)
    print('Clock RTL Verilator unit bench:', flush=True)
    waivers = ('UNUSEDSIGNAL', 'UNUSEDPARAM', 'PINCONNECTEMPTY', 'SYNCASYNCNET')
    procassinit = subprocess.run(
        [args.verilator, '-Wno-PROCASSINIT', '--version'],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    ).returncode == 0
    cmd = [
        args.verilator, '--cc', '--exe', '--build', '-j', '2', '-Wall',
        *['-Wno-' + w for w in waivers],
        *(['-Wno-PROCASSINIT'] if procassinit else []),
        '--top-module', 'clock_unit_top',
        '--Mdir', str(output),
        str(RTL / 'fes_clock_cascade_ctrl.v'),
        str(RTL / 'fes_dps_frac_stepper.v'),
        str(RTL / 'fes_hvio_cdiv_mod.v'),
        str(RTL / 'fes_dps_hvio_avl.v'),
        str(RTL / 'fes_pll_reconfig_hvio.v'),
        str(RTL / 'fes_dps_native_phy.v'),
        str(RTL / 'fes_clock_measure.v'),
        str(SIM / 'fes_sim_hvio_iopll.v'),
        str(SIM / 'fes_sim_native_dps_iopll.v'),
        str(SIM / 'clock_unit_top.v'),
        str(SIM / 'clock_unit_tb.cpp'),
    ]
    subprocess.run(cmd, check=True)
    subprocess.run([str(output / 'Vclock_unit_top')], check=True)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
