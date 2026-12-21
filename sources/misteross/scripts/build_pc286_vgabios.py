#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build the pinned LGPL VGA BIOS for an actual 286, separately from PC386."""

import argparse
import hashlib
import os
from pathlib import Path
import shutil
import tempfile
import subprocess
import sys

import build_pc386_firmware as tools


ROOT = Path(__file__).resolve().parents[1]
FES_VGA_LOCK = ROOT / 'cores/fes-pc286/firmware/fes_at286/vga.lock'


def build_fes_vga(output: Path, download: bool) -> None:
    output.parent.mkdir(parents=True, exist_ok=True)
    source = ROOT / 'cores/fes-pc386/firmware/fes_at/build.py'
    with tempfile.TemporaryDirectory(dir=output.parent) as temp:
        work = Path(temp)
        command = [sys.executable, str(source), '--vga286', str(work)]
        if download:
            command.append('--download')
        subprocess.run(command, check=True)
        data = (work / 'fes-vga286.bin').read_bytes()
        digest = hashlib.sha256(data).hexdigest()
        if digest != FES_VGA_LOCK.read_text().strip():
            raise tools.FirmwareError('FES VGA/286 ROM differs from vga.lock')
        if len(data) != 0x8000 or data[:3] != b'\x55\xaa\x40' or sum(data) & 255:
            raise tools.FirmwareError('invalid FES VGA/286 ROM layout or checksum')
        output.write_bytes(data)
        shutil.copyfile(work / 'fes-vga286.lst', output.with_suffix('.lst'))
    print(f'{output} {digest}')


def build(output: Path, download: bool) -> None:
    lock = tools.read_lock()
    compiler = tools.dev86(download, 4)
    env = dict(os.environ, PATH=f'{compiler / "bin"}:{compiler / "lib/bcc"}:{os.environ["PATH"]}',
               LC_ALL='C')
    output.parent.mkdir(parents=True, exist_ok=True)
    log = output.with_suffix('.log')
    log.write_text('')
    with tempfile.TemporaryDirectory(dir=output.parent) as temp:
        work = Path(temp) / 'vgabios'
        shutil.copytree(tools.verify_sources('vgabios'), work)
        src = work / 'vgabios.c'
        code = src.read_text()

        def exact(old: str, new: str) -> None:
            nonlocal code
            if code.count(old) != 1:
                raise tools.FirmwareError(f'expected one pinned VGA BIOS fragment: {old!r}')
            code = code.replace(old, new)

        # as86 must expand distant Jcc as an inverted short branch and JMP,
        # never as a 386 0F 8x instruction. VBE and PCI are not compiled in.
        exact('use16 386', 'use16 286')
        # The VGA (not VBE) state save/restore stores two 4-byte IVT entries.
        # Copy each as two words so the guest need not use operand size 32.
        for offset in (0x007c, 0x010c):
            low, high = f'0x{offset:04x}', f'0x{offset + 2:04x}'
            vector = '0x1F' if offset == 0x007c else '0x43'
            exact(f'  mov   eax, {low} ;; INT {vector}\n  stosd',
                  f'  mov   ax, {low}\n  stosw\n  mov   ax, {high}\n  stosw')
            exact(f'  lodsd\n  seg   es\n  mov   {low}, eax ;; INT {vector}',
                  f'  lodsw\n  seg   es\n  mov   {low}, ax\n  lodsw\n  seg   es\n  mov   {high}, ax')
        src.write_text(code)
        rom = tools._bcc_build(work, src.name, [
            f'-DVGABIOS_VERS="{lock["vgabios"]["version"]}"',
            f'-DVGABIOS_DATE="{lock["vgabios"]["date"]}"',
        ], '-u', log, env)
        data = rom.read_bytes()
        if len(data) != 0x8000 or data[:2] != b'\x55\xaa' or sum(data) & 255:
            raise tools.FirmwareError('unexpected 286 VGA BIOS option-ROM size or checksum')
        output.write_bytes(data)
        shutil.copyfile(work / 'vgabios.txt', output.with_suffix('.txt'))
    print(f'{output} {hashlib.sha256(data).hexdigest()}')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--download', action='store_true')
    parser.add_argument('--fes-vga', action='store_true', help='build the original 286-only FES VGA ROM')
    args = parser.parse_args()
    try:
        if args.fes_vga:
            build_fes_vga(args.output, args.download)
        else:
            build(args.output, args.download)
    except tools.FirmwareError as ex:
        parser.exit(1, f'{ex}\n')
