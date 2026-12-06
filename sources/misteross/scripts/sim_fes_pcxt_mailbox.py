#!/usr/bin/env python3
"""Exercise the opt-in PC/XT computer mailbox against real HDL."""
import os
from pathlib import Path
import subprocess
import verilator_config as lint

ROOT = Path(__file__).resolve().parents[1]
CHIPSET = ROOT / 'cores/fes-pcxt/sim/chipset.vlt'
VERILATOR = os.environ.get('VERILATOR', 'verilator')


def main():
    output = ROOT / 'build/sim/fes-pcxt/mailbox'
    output.mkdir(parents=True, exist_ok=True)
    subprocess.run([VERILATOR, '--cc', '--exe', '--build',
        '--top-module', 'fes_computer_mailbox_pcxt', '-Wall',
        '-I' + str(ROOT / 'cores/fes-common/generated'), lint.config(VERILATOR, CHIPSET, output), '--Mdir', str(output),
        '-CFLAGS', '-std=c++17 -O2',
        str(ROOT / 'cores/fes-common/rtl/fes_computer_mailbox.v'),
        str(ROOT / 'cores/fes-common/sim/computer_mailbox_pcxt_tb.cpp')], check=True)
    subprocess.run([str(output / 'Vfes_computer_mailbox_pcxt')], cwd=ROOT, check=True)
    dos = output.parent / 'mailbox-dos-capabilities'
    dos.mkdir(parents=True, exist_ok=True)
    subprocess.run([VERILATOR, '--cc', '--exe', '--build',
        '--top-module', 'fes_computer_mailbox_pcxt', '-Wall',
        "-GENABLE_AUDIO=1'b1", "-GENABLE_KEYBOARD=1'b1",
        '-I' + str(ROOT / 'cores/fes-common/generated'), lint.config(VERILATOR, CHIPSET, dos), '--Mdir', str(dos),
        '-CFLAGS', '-std=c++17 -O2 -DPCXT_DOS_CAPABILITIES',
        str(ROOT / 'cores/fes-common/rtl/fes_computer_mailbox.v'),
        str(ROOT / 'cores/fes-common/sim/computer_mailbox_pcxt_tb.cpp')], check=True)
    subprocess.run([str(dos / 'Vfes_computer_mailbox_pcxt')], cwd=ROOT, check=True)
    writable = output.parent / 'mailbox-write'
    writable.mkdir(parents=True, exist_ok=True)
    subprocess.run([VERILATOR, '--cc', '--exe', '--build',
        '--top-module', 'fes_computer_mailbox_pcxt', '-Wall', "-GENABLE_WRITE=1'b1",
        '-I' + str(ROOT / 'cores/fes-common/generated'), lint.config(VERILATOR, CHIPSET, writable), '--Mdir', str(writable),
        '-CFLAGS', '-std=c++17 -O2 -DPCXT_WRITE_TEST=1',
        str(ROOT / 'cores/fes-common/rtl/fes_computer_mailbox.v'),
        str(ROOT / 'cores/fes-common/sim/computer_mailbox_pcxt_tb.cpp')], check=True)
    subprocess.run([str(writable / 'Vfes_computer_mailbox_pcxt')], cwd=ROOT, check=True)
    combined = output.parent / 'mailbox-dos-write'
    combined.mkdir(parents=True, exist_ok=True)
    subprocess.run([VERILATOR, '--cc', '--exe', '--build',
        '--top-module', 'fes_computer_mailbox_pcxt', '-Wall',
        "-GENABLE_WRITE=1'b1", "-GENABLE_AUDIO=1'b1", "-GENABLE_KEYBOARD=1'b1",
        '-I' + str(ROOT / 'cores/fes-common/generated'), lint.config(VERILATOR, CHIPSET, combined), '--Mdir', str(combined),
        '-CFLAGS', '-std=c++17 -O2 -DPCXT_WRITE_TEST=1 -DPCXT_DOS_CAPABILITIES',
        str(ROOT / 'cores/fes-common/rtl/fes_computer_mailbox.v'),
        str(ROOT / 'cores/fes-common/sim/computer_mailbox_pcxt_tb.cpp')], check=True)
    subprocess.run([str(combined / 'Vfes_computer_mailbox_pcxt')], cwd=ROOT, check=True)
    abi = output / 'abi-union'
    abi.mkdir(parents=True, exist_ok=True)
    subprocess.run([VERILATOR, '--cc', '--exe', '--build',
        '--top-module', 'computer_mailbox_pcxt_abi_top', '-Wall',
        '-I' + str(ROOT / 'cores/fes-common/generated'), lint.config(VERILATOR, CHIPSET, abi), '--Mdir', str(abi),
        '-CFLAGS', '-std=c++17 -O2',
        str(ROOT / 'cores/fes-common/rtl/fes_computer_mailbox.v'),
        str(ROOT / 'cores/fes-common/sim/computer_mailbox_pcxt_abi_top.sv'),
        str(ROOT / 'cores/fes-common/sim/computer_mailbox_pcxt_abi_tb.cpp')], check=True)
    subprocess.run([str(abi / 'Vcomputer_mailbox_pcxt_abi_top')], cwd=ROOT, check=True)
    settings = output / 'machine-settings'
    settings.mkdir(parents=True, exist_ok=True)
    # The top names its mailbox instance `mailbox`, which Verilator 5.032
    # reads as the standard package's class unless that package is left out.
    subprocess.run([VERILATOR, '--cc', '--exe', '--build', '--no-std-package',
        '--top-module', 'machine_settings_top', '-Wall',
        '-I' + str(ROOT / 'cores/fes-common/generated'), lint.config(VERILATOR, CHIPSET, settings), '--Mdir', str(settings),
        '-CFLAGS', '-std=c++17 -O2',
        str(ROOT / 'cores/fes-common/rtl/fes_computer_mailbox.v'),
        str(ROOT / 'cores/fes-pcxt/rtl/pcxt_machine_settings.sv'),
        str(ROOT / 'cores/fes-pcxt/sim/machine_settings_top.sv'),
        str(ROOT / 'cores/fes-pcxt/sim/machine_settings_tb.cpp')], check=True)
    subprocess.run([str(settings / 'Vmachine_settings_top')], cwd=ROOT, check=True)


if __name__ == '__main__':
    main()
