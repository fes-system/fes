#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Compare three isolated 286 instruction streams to TOPBENCH submissions.

Use a checkout of https://github.com/MobyGamer/TOPBENCH at
ffff934c87f00774aab930f4b5fbc1f91bbc8586. Only the timed instruction
bodies are assembled. There is no DOS, Zen timer, display test or score.
"""
import argparse
import hashlib
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


# Upstream file and assembled x86 bytes. Check both to catch an encoding
# change, e.g. a different choice of immediate width or segment prefix.
SUITES = {
    '_MBLOCK': ('MemoryTest',
                'd0e493339dc314672c24a4c270884a2d71fb1f2c9b2bc2d4d13c8d67cb1b11b8',
                '649e6474e34107e9a06947b72b7073e3a88fc5172f6b9c457202079f145d6582'),
    '_EA': ('MemEATest',
            'd346debd2d622922e95a104107108f9a113326d4a43d24e1bc3c8a0a4b372e2e',
            '9f801ef15c78d181068cd02e22d5cfd0ba57b48d5d024bb5526780ff278e8d88'),
    '_3DGAMES': ('3DGameTest',
                 'a924d0b024570ec305d49e1b211ac0583ae8ca8c90e9248bf99d691dcd5df110',
                 '2d4fbdea2253683b3141813ebfee2a949b5b033976502fdd602c976e683797c2'),
}
DATABASE = 'ebe465c3adc9200e5b7a9a01ffe7e547afc9054e3723009c5028c48ac47cef4c'

# Constants from BTSUITES.PAS. Use the same data layout as the bus fixture.
HEADER = """
.code16
.intel_syntax noprefix
.arch i286
.equ scratchspace, 0x3000
.equ bufsize, 257
.equ buf1, 0x2200
.equ buf2, 0x2204
.equ disp8, 1
.equ disp16, 257
.equ w, 0x2002
.equ b, 0x2000
.global _start
_start:
"""
TRAILER = """
 hlt
donothingnear:
 ret
donothingfar:
 retf
"""


def verified(path, digest):
    data = path.read_bytes()
    if hashlib.sha256(data).hexdigest() != digest:
        raise ValueError(f'unexpected SHA-256 for {path.name}')
    return data


def assemble(body, work):
    # Extract the measured region from the pinned Pascal inline assembler.
    src = re.sub(r'\{[^}]*\}|\(\*.*?\*\)', '', body.decode('ascii'), flags=re.S)
    src = src.split('call _PZTimerOn; popf')[1].split('pushf; cli; call _PZTimerOff')[0]
    src = re.sub(r'[ \t]+', ' ', src.lower()).strip().replace('@', '.L')
    src = re.sub(r'\$([a-f0-9]+)', r'0x\1', src)
    src = re.sub(r'\b([01]+)b\b', r'0b\1', src)
    # Spell out Pascal's implicit types, segment overrides and far call.
    src = src.replace('bx,scratchspace', 'bx,[scratchspace]').replace('les di,buf1', 'les di,[buf1]')
    src = src.replace('seges ', 'es ').replace('byte [', 'byte ptr [')
    src = src.replace('imul [w]', 'imul word ptr [w]').replace('add [w],0x', 'add word ptr [w],0x')
    src = src.replace('cmp [b],0x', 'cmp byte ptr [b],0x')
    src = src.replace('call donothingfar', 'lcall 0,offset donothingfar')
    subprocess.run(['as', '--32', '-o', 'body.o'], cwd=work, check=True,
                   text=True, input=HEADER + src + TRAILER)
    subprocess.run(['ld', '-m', 'elf_i386', '--oformat=binary', '-Ttext=0x1000',
                    'body.o', '-o', 'body.bin'], cwd=work, check=True)
    return work / 'body.bin'


def machines(data):
    for section in re.split(r'(?m)^\[UID', data.decode('latin1'))[1:]:
        row = dict(line.split('=', 1) for line in section.splitlines()[1:] if '=' in line)
        if row.get('CPU') != 'Intel 80286' or row.get('CPUspeed') != '12 MHz':
            continue
        if row['Machine'] != 'IBM PC/XT (With Breakthrough 286)':
            yield row


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path, help='pinned TOPBENCH source directory')
    parser.add_argument('runner', type=Path, help='path to the native Vfes_286 executable')
    args = parser.parse_args()
    boards = list(machines(verified(args.source / 'DATABASE.INI', DATABASE)))
    print('Times in microseconds at 12 MHz')
    print('Workload       RTL RAM waits 0 / 1 / 2      Hardware range')
    with TemporaryDirectory() as work:
        for name, (field, source_sha, code_sha) in SUITES.items():
            path = assemble(verified(args.source / (name + '.INC'), source_sha), Path(work))
            verified(path, code_sha)
            output = subprocess.check_output([args.runner.resolve(), '--topbench', path], text=True)
            cycles = {int(w): int(c) for w, c in (line.split() for line in output.splitlines())}
            times = ' / '.join(f'{cycles[w]/12:.2f}' for w in (0, 1, 2))
            real = [int(board[field]) for board in boards]
            print(f'{field:<14} {times:<30} {min(real)} to {max(real)} ({len(real)} reports)')


if __name__ == '__main__':
    main()
