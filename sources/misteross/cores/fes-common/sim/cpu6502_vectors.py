#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-or-later
"""Run the built-in NMOS bus cases or a local SingleStepTests/65x02 corpus."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess


def encode(initial, final, cycles):
    fields = [*initial, *final, len(cycles)]
    for address, data, kind in cycles:
        fields.extend((address, data, {'read': 0, 'write': 1}[kind]))
    return ' '.join(map(str, fields)) + '\n'


def smoke():
    # PC, S, A, X, Y, P. Independent short traces for the undocumented
    # instructions, including both outcomes of indexed high-byte corruption.
    for opcode in (0x02, 0x12, 0x22, 0x32, 0x42, 0x52, 0x62, 0x72, 0x92, 0xb2, 0xd2, 0xf2):
        cycles = [(0x200, opcode, 'read'), (0x201, 0, 'read')]
        cycles.extend((address, 0, 'read') for address in (0xffff, 0xfffe, 0xfffe, 0xffff, 0xffff))
        yield encode((0x200, 0xfd, 0, 0, 0, 4), (0x201, 0xfd, 0, 0, 0, 4), cycles)

    for opcode, p, a, x, flags in (
        (0x6b, 0, 0x37, 0x51, 0x40),  # AND $6f, rotate, V from bits 6 xor 5
        (0x6b, 8, 0x9d, 0x51, 0x49),  # both decimal adjustments
        (0x8b, 0, 0x40, 0x51, 0),
        (0xab, 0, 0x6e, 0x6e, 0),
    ):
        initial_a = 0xff if opcode == 0x6b else 0
        yield encode((0x200, 0xfd, initial_a, 0x51, 0, p), (0x202, 0xfd, a, x, 0, flags),
                     [(0x200, opcode, 'read'), (0x201, 0x6f, 'read')])

    # $32f8 indexed by Y=$25 or X=$17. $32+1 masks the store byte.
    for opcode, dummy, target, data in (
        (0x9b, 0x321d, 0x131d, 0x13), (0x9f, 0x321d, 0x131d, 0x13),
        (0x9e, 0x321d, 0x131d, 0x13), (0x9c, 0x320f, 0x210f, 0x21),
        (0x93, 0x321d, 0x131d, 0x13),
    ):
        cycles = [(0x200, opcode, 'read')]
        if opcode == 0x93:
            cycles += [(0x201, 0xff, 'read'), (0xff, 0xf8, 'read'), (0, 0x32, 'read')]
        else:
            cycles += [(0x201, 0xf8, 'read'), (0x202, 0x32, 'read')]
        cycles += [(dummy, 0, 'read'), (target, data, 'write')]
        yield encode((0x200, 0xfd, 0xb3, 0x17, 0x25, 4),
                     (0x202 if opcode == 0x93 else 0x203, 0x13 if opcode == 0x9b else 0xfd,
                      0xb3, 0x17, 0x25, 4), cycles)
    yield encode((0x200, 0xfd, 0, 0x17, 0x25, 4), (0x203, 0xfd, 0, 0x17, 0x25, 4),
                 [(0x200, 0x9e, 'read'), (0x201, 0, 'read'), (0x202, 0x32, 'read'),
                  (0x3225, 0, 'read'), (0x3225, 0x13, 'write')])
    yield encode((0x200, 0x37, 0, 0, 1, 0x80), (0x203, 0x16, 0x16, 0x16, 1, 0),
                 [(0x200, 0xbb, 'read'), (0x201, 0xff, 'read'), (0x202, 0x12, 'read'),
                  (0x1200, 0, 'read'), (0x1300, 0x9e, 'read')])


def corpus(directory):
    digest = hashlib.sha256()
    for opcode in range(256):
        path = directory / f'{opcode:02x}.json'
        raw = path.read_bytes()
        digest.update(raw)
        vectors = json.loads(raw)
        if len(vectors) != 10000:
            raise ValueError(f"{path}: expected 10000 cases")
        for case in vectors:
            cycles = case['cycles']
            if not cycles or cycles[0] != [case['initial']['pc'], opcode, 'read']:
                raise ValueError(f"{path}: bad opcode fetch in {case['name']}")
            initial, final = ([case[phase][key] for key in ('pc', 's', 'a', 'x', 'y', 'p')]
                              for phase in ('initial', 'final'))
            yield encode(initial, final, cycles)
    if digest.hexdigest() != '60fc10c2ece36f30f4750e2a4b169544e388ef81cb7837ea56b96ef99cadd1f8':
        raise ValueError('unexpected NMOS vector corpus digest')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('model', type=Path)
    parser.add_argument('--directory', type=Path)
    args = parser.parse_args()
    cases = corpus(args.directory) if args.directory else smoke()
    with subprocess.Popen([args.model], stdin=subprocess.PIPE, text=True) as proc:
        with proc.stdin:
            proc.stdin.writelines(cases)
        return proc.wait()


if __name__ == '__main__':
    raise SystemExit(main())
