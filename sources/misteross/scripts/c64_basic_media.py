#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Compile numbered BASIC V2 listings to a PRG or a fresh 35-track D64."""
import argparse
from pathlib import Path
import re
import struct

START = 0x0801
WORD = struct.Struct('<H')
# The order in FES Open C64's RESLST matters. INPUT# precedes INPUT, for example.
CODES = {word: 128 + i for i, word in enumerate("""
    END FOR NEXT DATA INPUT# INPUT DIM READ LET GOTO RUN IF RESTORE GOSUB RETURN
    REM STOP ON WAIT LOAD SAVE VERIFY DEF POKE PRINT# PRINT CONT LIST CLR CMD
    SYS OPEN CLOSE GET NEW TAB( TO FN SPC( THEN NOT STEP + - * / ^ AND OR > = <
    SGN INT ABS USR FRE POS SQR RND LOG EXP COS SIN TAN ATN PEEK LEN STR$ VAL ASC
    CHR$ LEFT$ RIGHT$ MID$ GO
""".split())}
CODES['?'] = CODES['PRINT']
SPECIAL = str.maketrans({'π': '\xff', 'Π': '\xff', '↑': '^', '←': '_', '£': '\\'})


def tokenize(text):
    """Match the ROM's normal entry mode, including unquoted DATA fields."""
    if '\xff' in text:
        raise ValueError('use π for pi')
    text = text.translate(SPECIAL)
    if any(not (' ' <= c <= '_' or 'a' <= c <= 'z' or c == '\xff') for c in text):
        raise ValueError('use plain keyboard characters, £, π, ↑ or ←')
    text = ''.join(c.upper() if 'a' <= c <= 'z' else c for c in text)
    body = bytearray()
    quoted = data = False
    while text:
        if not (quoted or data):
            token = next((name for name in CODES if text.startswith(name)), None)
            if token:
                body.append(CODES[token])
                text = text[len(token):]
                if token == 'REM':
                    body.extend(text.encode('latin-1'))
                    break
                data = token == 'DATA'
                continue
        if text[0] == '"':
            quoted = not quoted
        if text[0] == ':' and not quoted:
            data = False
        body.append(ord(text[0]))
        text = text[1:]
    if quoted:
        raise ValueError('missing closing quote')
    return body


def program(path):
    result = bytearray(WORD.pack(START))
    previous = -1
    for pos, line in enumerate(path.read_text(encoding='utf-8-sig').splitlines(), 1):
        if not line.strip():
            continue
        match = re.fullmatch(r'([0-9]{1,5}) +(\S.*)', line)
        if not match or len(line) > 79:
            raise ValueError(f'{path}:{pos} needs a line number, a space and code in 79 columns')
        number = int(match[1])
        if not previous < number < 64000:
            raise ValueError(f'{path}:{pos} needs increasing line numbers from 0 to 63999')
        previous = number
        try:
            body = tokenize(match[2])
        except ValueError as error:
            raise ValueError(f'{path}:{pos} {error}') from error
        following = START + len(result) - 2 + 5 + len(body)
        if following + 2 >= 0xA000:
            raise ValueError(f'{path} exceeds BASIC program memory')
        result += WORD.pack(following) + WORD.pack(number) + body + b'\0'
    if previous < 0:
        raise ValueError(f'{path} has no program lines')
    return result + b'\0\0'


def disk(paths, label):
    if not 1 <= len(paths) <= 8:
        raise ValueError('provide one to eight listings per disk')
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9 ._-]{0,15}', label):
        raise ValueError('the disk label must be 1-16 plain characters')
    label = label.upper().encode('ascii')
    names = set()
    data = bytearray(174848)
    tracks = [0] + [21]*17 + [19]*7 + [18]*6 + [17]*5
    used = {(18, 0), (18, 1)}
    available = sum(tracks) - tracks[18]

    def block(t, s):
        if not 1 <= t <= 35 or not 0 <= s < tracks[t]:
            raise ValueError((t, s))
        offset = (sum(tracks[:t]) + s)*256
        return memoryview(data)[offset:offset+256]

    # Fill the tracks nearest the directory first. The stride must visit
    # every sector once, including the 18-sector tracks.
    order = [*range(17, 0, -1), *range(19, 36)]
    slots = iter((t, ((5 if tracks[t] == 18 else 10)*i) % tracks[t])
                 for t in order for i in range(tracks[t]))
    directory = block(18, 1)
    directory[:2] = bytes([0, 255])
    for n, path in enumerate(paths):
        name = path.stem
        if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9 ._-]{0,15}', name) or name.endswith(' '):
            raise ValueError(f'{path} needs a short disk name such as MYPROG.bas')
        name = name.upper()
        if name in names:
            raise ValueError(f'duplicate disk name {name}')
        names.add(name)
        raw = program(path)
        pieces = [raw[p:p+254] for p in range(0, len(raw), 254)]
        if len(pieces) > available:
            raise ValueError('disk full, move a program to another disk')
        available -= len(pieces)
        chain = [next(slots) for _ in pieces]
        used.update(chain)
        i = n*32
        directory[i+2:i+5] = bytes([0x82, *chain[0]])
        directory[i+5:i+21] = name.encode('ascii').ljust(16, b'\xa0')
        directory[i+30:i+32] = WORD.pack(len(chain))
        for index, payload in enumerate(pieces):
            sector = block(*chain[index])
            last = index == len(chain) - 1
            sector[:2] = bytes((0, len(payload)+1) if last else chain[index+1])
            sector[2:2+len(payload)] = payload
    bam = block(18, 0)
    bam[:4] = bytes([18, 1, 65, 0])
    for track in range(1, 36):
        for slot in range(tracks[track]):
            if (track, slot) not in used:
                bam[4*track] += 1
                bam[4*track + 1 + slot//8] |= 1 << (slot % 8)
    bam[144:171] = label.ljust(18, b'\xa0') + b'64\xa02A' + b'\xa0'*4
    return bytes(data)


def basic_lab(label='FES BASIC LAB'):
    """Put the menu first so Shift+RUN/STOP always starts it."""
    folder = Path(__file__).resolve().parents[1] / 'firmware/c64/examples'
    return disk([folder / f'{name}.bas' for name in ('START', 'HELLO', 'PALETTE', 'WAVES', 'NOTES')], label)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('output', type=Path, help='new .prg or .d64 file')
    parser.add_argument('listings', nargs='*', type=Path, help='BASIC text files in disk order')
    parser.add_argument('--label', help='D64 volume label')
    parser.add_argument('--lab', action='store_true', help='build the complete BASIC Lab disk with Field Notes 64')
    args = parser.parse_args()
    try:
        if args.lab:
            if args.listings or args.output.suffix.lower() != '.d64':
                parser.error('use --lab with a .d64 output and no extra listings')
            raw = basic_lab() if args.label is None else basic_lab(args.label)
        elif args.output.suffix.lower() == '.prg' and len(args.listings) == 1:
            raw = program(args.listings[0])
        elif args.output.suffix.lower() == '.d64':
            raw = disk(args.listings, args.label if args.label is not None else 'MY C64 PROGRAMS')
        else:
            parser.error('use .prg with one listing or .d64 with one to eight')
        with args.output.open('xb') as f:
            f.write(raw)
    except (OSError, ValueError) as error:
        parser.exit(1, f'{error}\n')


if __name__ == '__main__':
    main()
