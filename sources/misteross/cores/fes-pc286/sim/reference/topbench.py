#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Compare four isolated 286 instruction streams to TOPBENCH submissions.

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
    '_OPCODES': ('OpcodeTest',
                 '249a3256b5274677016f141760f21f1e5fdb34acd0babc9aa0a0018808b14a2e',
                 'de17a78fe65fc53edcd91ac2a3cae8bee28075b035e1808d5d077776432d8571'),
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
    if 'foow' in src:
        # _OPCODES uses typed Pascal variables both with and without
        # brackets. FOOw and FOOb are constants in BTSUITES.PAS.
        src = src.replace('foow', '0x1234').replace('foob', '0x12')
        src = re.sub(r'\[b\]|\bb\b', 'byte ptr [b]', src)
        src = re.sub(r'\[w\]|\bw\b', 'word ptr [w]', src)
        src = re.sub(r'\b([0-9][0-9a-f]*)h\b', r'0x\1', src)
        src = re.sub(r'\bseg(cs|ds|ss) ', r'\1 ', src)
        src = src.replace('db ', '.byte ')
        # Match the IRET stub at 0000:0300 used for INT 1Ch.
        src = src.replace('call donothinginterrupt', 'lcall 0,0x300')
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


def timed_at(runner, path, waits):
    """Time the same aligned body and its empty control on the complete AT bus."""
    work = path.parent
    code = path.read_bytes()
    source = Path(__file__).with_name('at_bench.S').resolve()

    def run(end_ip):
        subprocess.run(['as', '--32', '--defsym', f'ram_wait={waits}', '-o', 'at.o', source],
                       check=True, cwd=work)
        subprocess.run(['objcopy', '-O', 'verilog', '-j', '.text', 'at.o', 'at.hex'],
                       check=True, cwd=work)
        text = subprocess.check_output([runner, '+rom=at.hex', f'+endip={end_ip:x}'],
                                       cwd=work, text=True, timeout=60)
        result = re.search(r'^NEAT ticks=(\d+) refreshes=(\d+)$', text, re.M)
        if not result:
            raise ValueError('missing AT measurement')
        return tuple(map(int, result.groups()))

    total, refreshes = run(0x1000 + len(code) - 2)
    if refreshes == 0:
        raise ValueError('no refresh during measured code')
    path.write_bytes(b'\xf4')
    try:
        control, _ = run(0x1001)
    finally:
        path.write_bytes(code)
    if total <= control:
        raise ValueError('invalid AT benchmark time')
    return (total - control) / 12


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path, help='pinned TOPBENCH source directory')
    parser.add_argument('runner', type=Path, help='path to the native Vfes_286 executable')
    parser.add_argument('--at', type=Path, help='optional Vnative_at_bus_tb with PIT refresh and NEAT waits')
    args = parser.parse_args()
    boards = list(machines(verified(args.source / 'DATABASE.INI', DATABASE)))
    print('Times in microseconds at 12 MHz')
    at_header = 'NEAT 0 / 1 waits     ' if args.at else ''
    print('Workload       RTL RAM waits 0 / 1 / 2        ' + at_header + 'Hardware range')
    with TemporaryDirectory() as work:
        for name, (field, source_sha, code_sha) in SUITES.items():
            path = assemble(verified(args.source / (name + '.INC'), source_sha), Path(work))
            verified(path, code_sha)
            output = subprocess.check_output([args.runner.resolve(), '--topbench', path], text=True)
            cycles = {int(w): int(c) for w, c in (line.split() for line in output.splitlines())}
            times = ' / '.join(f'{cycles[w]/12:.2f}' for w in (0, 1, 2))
            real = [int(board[field]) for board in boards]
            at = ''
            if args.at:
                at = ' / '.join(f'{timed_at(args.at.resolve(), path, w):.2f}' for w in (0, 1)).ljust(21)
            print(f'{field:<14} {times:<30} {at}{min(real)} to {max(real)} ({len(real)} reports)')


if __name__ == '__main__':
    main()
