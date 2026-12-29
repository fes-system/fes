#!/usr/bin/env python3
"""Original, ROM-free arcade diagnostics for DE25 qualification."""
from __future__ import annotations

import hashlib

TITLES = {
    'mister.sprint1': 'FES Sprint 1 synthetic diagnostic',
    'mister.sprint2': 'FES Sprint 2 synthetic diagnostic',
    'mister.ultratank': 'FES Ultra Tank synthetic diagnostic',
    'mister.solomonskey': 'FES Solomon synthetic diagnostic',
}

# These are observations of prior synthetic candidate builds, not evidence
# that another sealed package is qualified.
FRAMES = {
    'mister.sprint1': (320, 206, '906d373261996187'),
    'mister.sprint2': (320, 206, '99e243a16c4c7f41'),
    'mister.ultratank': (320, 230, '6ccfd853df0ee76a'),
    'mister.solomonskey': (257, 224, '2eb8fb67b1e2f9b2'),
}


def _pattern(i: int) -> int:
    return (i * 57 + i // 5 + 13) & 255


def _sprint() -> bytes:
    image = bytearray(_pattern(i) for i in range(10528))
    image[:19] = bytes.fromhex('a2008a9d00009d00019d00029d0003e84c0220')
    image[2044:2048] = bytes.fromhex('00200020')
    for i in range(10240, 10496):
        n = i % 128
        image[i] = 10 if 109 <= n <= 113 else 11 if 114 <= n <= 116 else 14 if n == 117 else 0
    image[10496:10498] = bytes([1]) * 2
    image[10498:10512] = bytes([129]) * 14
    image[10512:10528] = bytes([224]) * 16
    return bytes(image)


def _tank() -> bytes:
    program = bytearray([234] * 2048)
    program[:19] = bytes.fromhex('a2008a9d00009d00019d00029d0003e84c0230')
    program[2044:2048] = bytes.fromhex('00300030')
    image = bytearray(14080)
    for i in range(14080):
        if i < 8192:
            index = i % 2048
            value = program[index] if i < 4096 or index >= 2044 else 234
            image[i] = value % 16 if (i // 2048) % 2 == 0 else value // 16
        elif i >= 13824:
            image[i] = ((i - 13824) * 3 + 1) % 32
        elif 12288 <= i < 12800:
            n = ((i - 12288) % 128) * 2
            image[i] = (10 if n >= 230 else 0) + (4 if n >= 250 else 0) + (1 if 240 <= n < 246 else 0)
        else:
            image[i] = _pattern(i)
    return bytes(image)


def _solomon() -> bytes:
    image = bytearray(0x41000)
    for i in range(0x10000, 0x30000):
        n = i & 0xffff
        image[i] = ((n * 73 + (n // 32) * 17 + 31) ^ (n // 8)) & 255
    program = bytes.fromhex('f331ffcf2100d07d77237cfee020f82100e47d77237cfee620f82100e00680af772310fc18fe')
    image[0x34000:0x34000 + len(program)] = program
    return bytes(image)


def diagnostic(core: str) -> str:
    if core not in TITLES:
        raise ValueError(f'no synthetic diagnostic for {core}')
    payload = _sprint() if core in ('mister.sprint1', 'mister.sprint2') else _tank() if core == 'mister.ultratank' else _solomon()
    digest = hashlib.md5(payload, usedforsecurity=False).hexdigest()
    encoded = ' '.join(f'{b:02x}' for b in payload)
    return (f'<misterromdescription><name>{TITLES[core]}</name>'
            f'<rbf>{core.removeprefix("mister.")}</rbf><rom index="0" md5="{digest}">'
            f'<part>{encoded}</part></rom></misterromdescription>')


def select(core: str, games: list[dict]) -> str:
    matches = [game['id'] for game in games if game.get('title') == TITLES.get(core)
               and game.get('system') == 'arcade' and game.get('id')]
    if core not in TITLES or len(matches) != 1:
        raise ValueError(f'expected exactly one {core} synthetic diagnostic: {matches}')
    return matches[0]


def frame_matches(core: str, frame: dict | None) -> bool:
    expected = FRAMES.get(core)
    return (expected is not None and isinstance(frame, dict) and frame.get('settled') is True
            and (frame.get('w'), frame.get('h'), frame.get('center_sha')) == expected
            and (frame.get('bright_frac') or 0) > 0.01)
