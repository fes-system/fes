#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Build a replaceable firmware image for fes.c64 using only Python 3."""
import argparse
import hashlib
from pathlib import Path
import runpy

ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / 'cores/fes-c64/openrom'
DIAGNOSTIC = ROOT / 'cores/fes-c64/diagnostic'
OUTPUT = ROOT / 'build/c64-openrom'

# BASIC calls math functions and the IEC file handlers in the KERNAL
# bank. Link both banks in one address space. The drive is a second CPU.
COMPUTER = (
    (0xa000, 0xc000, ('basic.inc', 'basic.asm')),
    (0xe000, 0xe510, ('kernal.inc', 'math.asm', 'language.asm', 'kernal.asm')),
    (0xe510, 0xea24, ('screen.asm', 'keyboard.asm', 'iec.asm')),
    (0xea24, 0xeb81, ('irq.asm',)),
    (0xeb81, 0xed00, ('keymap.asm',)),
    (0xed00, 0xfce2, ('editor.asm', 'channels.asm', 'basic_io.asm', 'tape.asm')),
    (0xfce2, 0xff80, ('interrupts.asm',)),
    (0xff80, 0x10000, ('vectors.asm',)),
)
DRIVE = (
    (0xc000, 0xfffa, ('drive.inc', 'drive.asm', 'disk.asm', 'dos.asm',
                      'directory.asm', 'commands.asm', 'write.asm', 'save.asm')),
    (0xfffa, 0x10000, ('drive_vectors.asm',)),
)


def assemble(sections):
    """Use only the in-tree assembler, even if another project imports asm6502."""
    assembler = runpy.run_path(str(DIAGNOSTIC / 'asm6502.py'))['Assembler']
    text = []
    for address, _, names in sections:
        text.append(f'.org {address}')
        for name in names:
            text.append((SOURCE / name).read_text(encoding='ascii'))
        text.append(f'end_{address:04x}:')
    start = sections[0][0]
    asm = assembler(start, 65536 - start)
    data = asm.assemble('\n'.join(text))
    for address, limit, names in sections:
        end = asm.symbols[f'end_{address:04x}']
        if end > limit:
            raise ValueError(f'{names} exceed ${limit:04x} by {end - limit} bytes')
    if end != 65536:
        raise ValueError('CPU vectors must end at $ffff')
    return data, asm.symbols


def build():
    machine, cpu_symbols = assemble(COMPUTER)
    drive, drive_symbols = assemble(DRIVE)
    face = runpy.run_path(str(DIAGNOSTIC / 'font.py'))['GLYPHS']
    font = runpy.run_path(str(SOURCE / 'characters.py'))['characters'](face)
    if len(font) != 4096:
        raise ValueError('invalid font size')
    parts = dict(basic=machine[:8192], kernal=machine[-8192:], chargen=font, drive=drive)
    return parts, cpu_symbols, drive_symbols


def write_roms(output):
    parts, cpu, drive = build()
    output.mkdir(parents=True, exist_ok=True)
    for name, symbols in [('computer', cpu), ('drive', drive)]:
        ordered = sorted(symbols.items(), key=lambda p: p[1])
        (output / (name + '.sym')).write_text(''.join(f'{v:04x} {n}\n' for n, v in ordered))
    for name, data in parts.items():
        (output / (name + '.rom')).write_bytes(data)
    image = b''.join(parts.values())
    path = output / 'c64-firmware.bin'
    path.write_bytes(image)
    print(f'{hashlib.sha256(image).hexdigest()}  {path} ({len(image)} bytes)')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output-dir', type=Path, default=OUTPUT)
    parser.add_argument('--image', type=Path,
                        help="write only the core's one image here: BASIC, KERNAL, characters, drive")
    args = parser.parse_args()
    if args.image:
        args.image.write_bytes(b''.join(build()[0].values()))
        return
    write_roms(args.output_dir)


if __name__ == '__main__':
    main()
