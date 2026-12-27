# SPDX-License-Identifier: GPL-3.0-or-later
"""Two PETSCII screen-code banks. Bit 7 is the left edge of an 8-pixel row.

Use the FES diagnostic face for capitals, @ and digits. The rest of the
typeface and symbols below are new drawings. Blocks and lines run all the
way to the cell boundary so games can tile them without gaps.
"""

# Eight rows from top to bottom. Descenders use the last row.
LOWER = """
00003c063e663e00 60607c6666667c00 00003e6060603e00 06063e6666663e00
00003c667e603e00 0e18183c18181800 00003e66663e063c 60607c6666666600
1800381818183c00 06000e060606063c 6060666c786c6600 3818181818183c00
0000767f6b636300 00007c6666666600 00003c6666663c00 00007c66667c6060
00003e66663e0606 00006e7060606000 00003e603c067c00 00183e1818180e00
0000666666663e00 00006666663c1800 000063636b7f3600 0000663c183c6600
00006666663e063c 00007e0c18307e00
"""
# [ pound ] up left space   ! through /   : through ?
SIGNS = """
3c30303030303c00 1c36307830367e00 3c0c0c0c0c0c3c00 183c7e1818181800
0018307e30180000 0000000000000000 1818181818001800 3636240000000000
36367f367f363600 183e603c067c1800 60660c1830660600 386c6c386e663b00
1818300000000000 0c18303030180c00 30180c0c0c183000 00663cff3c660000
0018187e18180000 0000000000181830 0000007e00000000 0000000000181800
00060c1830600000 0018180018180000 0018180018183000 060c1830180c0600
00007e007e000000 6030180c18306000 3c66060c18001800
"""


def drawings(first, rows):
    return {i: bytes.fromhex(bits) for i, bits in enumerate(rows.split(), first)}


def graphics():
    def vertical(mask):
        return bytes([mask] * 8)

    def stripe(start, end):
        return bytes(255 if start <= y < end else 0 for y in range(8))

    def join(directions):
        return bytes((24 if ('n' if y < 4 else 's') in directions else 0) |
                     ((240 * ('w' in directions)) | (15 * ('e' in directions))
                      if y in (3, 4) else 0) for y in range(8))

    def halves(top, bottom):
        return bytes([top] * 4 + [bottom] * 4)

    diagonal = bytes(0xc0 >> y for y in range(8))
    other = diagonal[::-1]
    shapes = [
        # $40..$4f
        stripe(3, 5), bytes.fromhex('183c7effff18183c'), vertical(16), stripe(3, 4),
        stripe(2, 3), stripe(1, 2), stripe(5, 6), vertical(32),
        vertical(4), bytes.fromhex('000000f0fc1c1818'), bytes.fromhex('1818383f0f000000'),
        bytes.fromhex('18181cfcf0000000'), bytes.fromhex('80808080808080ff'),
        diagonal, other, bytes.fromhex('ff80808080808080'),
        # $50..$5f
        bytes.fromhex('ff01010101010101'), bytes.fromhex('003c7e7e7e7e3c00'), stripe(6, 7),
        bytes.fromhex('0066ffff7e3c1800'), vertical(64), bytes.fromhex('0000000f3f381818'),
        bytes(a | b for a, b in zip(diagonal, other)), bytes.fromhex('003c664242663c00'),
        bytes.fromhex('183c18ffff18183c'), vertical(2), bytes.fromhex('183c7eff7e3c1800'),
        join('nsew'), bytes([0xa0, 0x50] * 4), vertical(24), bytes.fromhex('00007e3666666600'),
        bytes(255 >> y for y in range(8)),
        # $60..$6f
        vertical(0), vertical(240), stripe(4, 8), stripe(0, 1),
        stripe(7, 8), vertical(128), bytes([0xaa, 0x55] * 4), vertical(1),
        bytes([0] * 4 + [0xaa, 0x55] * 2), bytes((255 << y) & 255 for y in range(8)),
        vertical(3), join('nse'), halves(0, 15), join('ne'), join('sw'), stripe(6, 8),
        # $70..$7f
        join('es'), join('new'), join('sew'), join('nsw'), vertical(192), vertical(224),
        vertical(7), stripe(0, 2), stripe(0, 3), stripe(5, 8), bytes.fromhex('01010101010101ff'),
        halves(0, 240), halves(15, 0), join('nw'), halves(240, 0), halves(240, 15),
    ]
    return dict(enumerate(shapes, 64))


def characters(block_face):
    signs = SIGNS.split()
    upper = {**block_face, **graphics(), **drawings(27, ' '.join(signs[:21])),
             **drawings(58, ' '.join(signs[21:]))}
    text = {**upper, **drawings(1, LOWER)}
    for code in range(1, 27):
        text[64 + code] = upper[code]
    text[94] = bytes([0x33, 0x33, 0xcc, 0xcc] * 2)
    text[95] = bytes([0x88, 0x44, 0x22, 0x11] * 2)
    text[105] = text[95][::-1]
    text[122] = bytes.fromhex('000103066c783000')

    def bank(glyphs):
        if any(len(glyphs[i]) != 8 for i in range(128)):
            raise ValueError('expected eight raster rows per glyph')
        normal = b''.join(bytes(glyphs[i]) for i in range(128))
        return normal + bytes(b ^ 255 for b in normal)

    return bank(upper) + bank(text)
