#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Assemble the original 8088 FES XT 8 KiB system ROM and its POST symbols."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / 'cores/fes-pcxt/firmware/fes_xt'
DEFAULT_OUTPUT = ROOT / 'build/firmware/fes-xt'
LOCK = SOURCE / 'rom.lock'


def build(output, *, update_lock=False):
    output = Path(output).resolve()
    output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output) as temp:
        obj = Path(temp) / 'bios.o'
        raw = Path(temp) / 'bios.raw'
        subprocess.run(['as', '--32', '-I', str(SOURCE), '-I', str(SOURCE.parent), '-o', str(obj), str(SOURCE / 'bios.S')], check=True)
        subprocess.run(['ld', '-m', 'elf_i386', '-Ttext', '0', '-e', 'reset', '--oformat', 'binary',
                        '-o', str(raw), str(obj)], check=True)
        data = bytearray(raw.read_bytes())
        if len(data) != 8192 or data[0x1ff0:0x1ff5] != bytes.fromhex('ea000000fe') or data[-2] != 0xfe:
            raise ValueError('XT ROM must be 8 KiB, reset at FFFF0 and have the XT model byte')
        data[-1] = -sum(data) & 255
        if sum(data) & 255:
            raise ValueError('XT ROM checksum')
        symbols = {}
        for entry in subprocess.check_output(['nm', '-n', str(obj)], text=True).splitlines():
            value, kind, name = entry.split()
            if name in ('reset', 'post_complete', 'boot', 'no_boot', 'memory_failed', 'warm_reset', 'graphics_font'):
                symbols[name] = 0xfe000 + int(value, 16)
        if set(symbols) != {'reset', 'post_complete', 'boot', 'no_boot', 'memory_failed', 'warm_reset', 'graphics_font'}:
            raise ValueError('missing XT POST symbols')
    fingerprint = hashlib.sha256(data).hexdigest()
    if update_lock:
        LOCK.write_text(fingerprint + '\n')
        (SOURCE / 'fes-xt.bin').write_bytes(data)
    elif LOCK.read_text().strip() != fingerprint:
        raise ValueError('FES XT ROM differs from rom.lock; regenerate it after a reviewed firmware change')
    if (SOURCE / 'fes-xt.bin').read_bytes() != data:
        raise ValueError('FES XT ROM differs from the tracked distribution image')
    rom = output / 'fes-xt.bin'
    rom.write_bytes(data)
    info = {'name': 'FES XT BIOS 1.00', 'filename': rom.name, 'size': len(data),
            'sha256': fingerprint, 'license': 'GPL-3.0-only',
            'source_files': {p.name: hashlib.sha256(p.read_bytes()).hexdigest()
                             for p in (SOURCE / 'bios.S', SOURCE / 'video.inc', SOURCE / 'floppy.inc',
                                       SOURCE.parent / 'cga-font-8x8.bin')},
            'symbols': symbols}
    (output / 'bios.json').write_text(json.dumps(info, indent=2) + '\n')
    return rom, info


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, default=DEFAULT_OUTPUT)
    parser.add_argument('--update-lock', action='store_true', help='record the deliberately changed ROM digest')
    args = parser.parse_args()
    rom, info = build(args.output, update_lock=args.update_lock)
    print(rom, info['sha256'])


if __name__ == '__main__':
    main()
