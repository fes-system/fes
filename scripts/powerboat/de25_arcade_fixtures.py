#!/usr/bin/env python3
"""Original, ROM-free arcade diagnostics for DE25 qualification."""
from __future__ import annotations

import hashlib

TITLES = {
    'mister.sprint1': 'FES Sprint 1 synthetic diagnostic',
    'mister.sprint2': 'FES Sprint 2 synthetic diagnostic',
    'mister.ultratank': 'FES Ultra Tank synthetic diagnostic',
    'mister.solomonskey': 'FES Solomon synthetic diagnostic',
    'mister.ninjakun': 'FES Ninja-Kun synthetic diagnostic',
}

# These are observations of prior synthetic candidate builds, not evidence
# that another sealed package is qualified.
FRAMES = {
    'mister.sprint1': (320, 206, '5633333333333354569a9a9a9a9a9a7f567070707070706d565858565858586356b4b4b4b4b4b4895632323232323254569f9f9f9f9f9f80566d6d6d6d6d6d6c'),
    'mister.sprint2': (320, 206, '5633333333333354569a9a9a9a9a9a7f567070707070706d5658585b5858586356b4b4b4b4b4b4895632323232323254569f9f9f9f9f9f80566d6d6d6d6d6d6c'),
    'mister.ultratank': (320, 230, '686b6b6b6b6b6b6b786b5f6b6b6b6b6b686b6b6b6b6b6b6b686b6b6b6b6b6b6b686b6b6b6b6b6b6b686b6b6b6b6b6b6b686b6b6b6b6b6b6b6862646462646466'),
    'mister.solomonskey': (257, 224, '7a7d838288898e8c7a8081818b898c8b7c7f8785898a92907f848484908e8f8d71757e7b807f888675787a7b84848584757b807e85848b89787a7e7f86868a88'),
    'mister.ninjakun': (257, 192, '9983715c9e89715b9b8b6a5a9e89725c9b8a715c9d8b715b9b8a725d9e89715d9c8b725c9d8a725b9a8b705c9e8a715a998a735b9e89715d9c8a715b9e8b725c'),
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


def _ninja() -> bytes:
    image = bytearray(0x20000)
    for i in range(0x10000):
        image[i] = ((i * 73 + (i // 32) * 17 + 31) ^ (i // 8)) & 255
    program = bytes.fromhex('f32100c07dee5a77237cfee020f618fe')
    image[0x10000:0x10000 + len(program)] = program
    image[0x18000:0x18003] = bytes.fromhex('f318fe')
    return bytes(image)


def diagnostic(core: str) -> str:
    if core not in TITLES:
        raise ValueError(f'no synthetic diagnostic for {core}')
    payload = _sprint() if core in ('mister.sprint1', 'mister.sprint2') else _tank() if core == 'mister.ultratank' else _ninja() if core == 'mister.ninjakun' else _solomon()
    digest = hashlib.md5(payload, usedforsecurity=False).hexdigest()
    encoded = ' '.join(f'{b:02x}' for b in payload)
    config = '<rom index="1"><part>00</part></rom>' if core == 'mister.ninjakun' else ''
    return (f'<misterromdescription><name>{TITLES[core]}</name>'
            f'<rbf>{core.removeprefix("mister.")}</rbf>{config}<rom index="0" md5="{digest}">'
            f'<part>{encoded}</part></rom></misterromdescription>')


def select(core: str, games: list[dict]) -> str:
    matches = [game['id'] for game in games if game.get('title') == TITLES.get(core)
               and game.get('system') == 'arcade' and game.get('id')]
    if core not in TITLES or len(matches) != 1:
        raise ValueError(f'expected exactly one {core} synthetic diagnostic: {matches}')
    return matches[0]


def frame_matches(core: str, frame: dict | None) -> bool:
    expected = FRAMES.get(core)
    if (expected is None or not isinstance(frame, dict) or frame.get('settled') is not True
            or (frame.get('w'), frame.get('h')) != expected[:2]
            or (frame.get('bright_frac') or 0) <= 0.01):
        return False
    signature = frame.get('arcade_grid')
    if not isinstance(signature, str) or len(signature) != 128:
        return False
    try:
        actual, reference = bytes.fromhex(signature), bytes.fromhex(expected[2])
    except ValueError:
        return False
    differences = [abs(a - b) for a, b in zip(actual, reference)]
    # Minor sprite changes can affect a few pixels. Reject blank or unrelated
    # frames while allowing only bounded changes to the coarse pattern.
    return len(differences) == 64 and max(differences) <= 8 and sum(differences) <= 48
