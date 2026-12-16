#!/usr/bin/env python3
"""Test the CD-i machine's processor and system controller through Verilator.

Needs no downloads, compiler cache or hardware access."""
import argparse
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
RTL = ROOT / 'cores/fes-cdi/rtl'
SIM = ROOT / 'cores/fes-cdi/sim'
M68070 = ROOT / 'cores/fes-common/rtl/m68070'
CPU = ('fes_68070.sv', 'fes_68070_onchip.sv', 'fes_68070_timer.sv', 'fes_68070_uart.sv', 'fes_68070_i2c.sv',
       'fes_68070_dma.sv', 'fes_68070_cpu.sv')
# case: (top module, RTL, bench)
BENCHES = {
    'mcd212': ('cdi_mcd212', (RTL / 'cdi_mcd212.sv', RTL / 'cdi_mcd212_control.sv', RTL / 'cdi_mcd212_picture.sv'), 'mcd212_tb.cpp'),
    'm48t08': ('cdi_m48t08', (RTL / 'cdi_m48t08.sv',), 'm48t08_tb.cpp'),
    'hc05i8_host': ('cdi_hc05i8_host', (RTL / 'cdi_hc05i8_host.sv',), 'hc05i8_host_tb.cpp'),
    'slave': ('cdi_slave', (RTL / 'cdi_slave.sv', RTL / 'cdi_hc05i8_host.sv'), 'slave_tb.cpp'),
    'cd': ('cdi_cd_top', (SIM / 'cdi_cd_top.sv', RTL / 'cdi_slave.sv', RTL / 'cdi_hc05i8_host.sv', RTL / 'cdi_drive.sv', RTL / 'cdi_mcd221.sv', RTL / 'cdi_adpcm.sv'), 'cd_tb.cpp'),
    'machine': ('cdi_machine', (RTL / 'cdi_machine.sv', RTL / 'cdi_mcd212.sv', RTL / 'cdi_mcd212_control.sv', RTL / 'cdi_mcd212_picture.sv', RTL / 'cdi_m48t08.sv', RTL / 'cdi_hc05i8_host.sv', RTL / 'cdi_slave.sv', RTL / 'cdi_mcd221.sv', RTL / 'cdi_adpcm.sv', RTL / 'cdi_drive.sv',
                *(M68070 / name for name in CPU)),
                'machine_tb.cpp'),
}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verilator', default='verilator')
    parser.add_argument('--case', choices=tuple(BENCHES), action='append')
    args = parser.parse_args(argv)
    for case in args.case or BENCHES:
        output = ROOT / 'build/sim/fes-cdi' / case
        output.mkdir(parents=True, exist_ok=True)
        top, rtl, bench = BENCHES[case]
        print('CD-i ' + case + ' bench:', flush=True)
        subprocess.run([
            args.verilator, '--cc', '--exe', '--build', '-j', '2', '-Wall',
            '--top-module', top, '--Mdir', str(output),
            *(str(path) for path in rtl), str(SIM / bench),
            '-CFLAGS', '-O2 -std=c++17',
        ], check=True)
        subprocess.run([str(output / ('V' + top))], check=True)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
