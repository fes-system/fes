#!/usr/bin/env python3
"""Test the original SCC68070 CPU engine through Verilator.

No downloads, compiler cache or hardware access."""
import argparse
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
RTL = ROOT / 'cores/fes-common/rtl/m68070'
SIM = ROOT / 'cores/fes-common/sim/m68070'
BENCHES = {'cpu': 'cpu_tb.cpp'}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verilator', default='verilator')
    parser.add_argument('--case', choices=tuple(BENCHES), action='append')
    args = parser.parse_args(argv)
    for case in args.case or BENCHES:
        output = ROOT / 'build/sim/fes-m68070' / case
        output.mkdir(parents=True, exist_ok=True)
        print('SCC68070 ' + case + ' bench:', flush=True)
        # --public-flat-rw lets the bench read the registers; it adds no
        # debug interface to the synthesizable RTL.
        subprocess.run([
            args.verilator, '--cc', '--exe', '--build', '-j', '2', '-Wall', '--public-flat-rw',
            '--top-module', 'fes_68070_cpu', '--Mdir', str(output),
            str(RTL / 'fes_68070_cpu.sv'), str(SIM / BENCHES[case]),
            '-CFLAGS', '-O2 -std=c++17 -I' + str(SIM),
        ], check=True)
        subprocess.run([str(output / 'Vfes_68070_cpu')], check=True)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
