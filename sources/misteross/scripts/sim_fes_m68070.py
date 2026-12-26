#!/usr/bin/env python3
"""Test the original SCC68070 CPU engine through Verilator.

The default cases need no downloads, compiler cache or hardware access.
--case lockstep compares the engine with an external emulator, which
scripts/fes_68070_oracle.py provisions; it downloads only with --download."""
import argparse
from pathlib import Path
import subprocess
import sys

if __package__ in (None, ''):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from scripts import fes_68070_oracle

ROOT = Path(__file__).resolve().parents[1]
RTL = ROOT / 'cores/fes-common/rtl/m68070'
SIM = ROOT / 'cores/fes-common/sim/m68070'
CPU = ('fes_68070_cpu.sv',)
PART = ('fes_68070.sv', 'fes_68070_onchip.sv', 'fes_68070_timer.sv', 'fes_68070_uart.sv', 'fes_68070_i2c.sv', 'fes_68070_dma.sv',
        'fes_68070_cpu.sv')
# case: (top module, RTL, bench)
BENCHES = {
    'cpu': ('fes_68070_cpu', CPU, 'cpu_tb.cpp'),
    'part': ('fes_68070', PART, 'part_tb.cpp'),
    'lockstep': ('fes_68070_cpu', CPU, 'lockstep_tb.cpp'),
}
DEFAULT = ('cpu', 'part')


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verilator', default='verilator')
    parser.add_argument('--case', choices=tuple(BENCHES), action='append')
    parser.add_argument('--download', action='store_true', help='let lockstep fetch its oracle')
    parser.add_argument('--first-seed', type=int, default=1)
    parser.add_argument('--seeds', type=int, default=200)
    parser.add_argument('--steps', type=int, default=2000)
    args = parser.parse_args(argv)
    for case in args.case or DEFAULT:
        output = ROOT / 'build/sim/fes-m68070' / case
        output.mkdir(parents=True, exist_ok=True)
        top, rtl, bench = BENCHES[case]
        print('SCC68070 ' + case + ' bench:', flush=True)
        # --public-flat-rw lets the bench read the registers; it adds no
        # debug interface to the synthesizable RTL.
        flags, objects, arguments = '-O2 -std=c++17 -I' + str(SIM), [], []
        if case == 'lockstep':
            oracle_flags, objects = fes_68070_oracle.provision(args.download)
            flags += ' ' + ' '.join(flag.replace('"', '\\"') for flag in oracle_flags)
            arguments = [str(args.first_seed), str(args.seeds), str(args.steps)]
        subprocess.run([
            args.verilator, '--cc', '--exe', '--build', '-j', '2', '-Wall', '--public-flat-rw',
            '--top-module', top, '--Mdir', str(output),
            *(str(RTL / name) for name in rtl), str(SIM / bench), *(str(path) for path in objects),
            '-CFLAGS', flags,
        ], check=True)
        subprocess.run([str(output / ('V' + top)), *arguments], check=True)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
