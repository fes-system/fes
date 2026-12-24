#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build and authenticate the original FES VGA option ROM for the 80286."""

import argparse
import hashlib
from pathlib import Path
import shutil
import tempfile
import subprocess
import sys

import build_pc386_firmware as tools


ROOT = Path(__file__).resolve().parents[1]
FES_VGA_LOCK = ROOT / 'cores/fes-pc286/firmware/fes_at286/vga.lock'


def build(output: Path, download: bool) -> None:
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


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--download', action='store_true')
    args = parser.parse_args()
    try:
        build(args.output, args.download)
    except tools.FirmwareError as ex:
        parser.exit(1, f'{ex}\n')
