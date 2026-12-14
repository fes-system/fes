# SPDX-License-Identifier: GPL-3.0-only
"""FES Console. Original eight-dot designs, with CP437 box rules drawn at the target height."""
import unicodedata


# One byte across, MSB at left. The eighth dot is normally the gutter.
SYMBOLS = """
0000000000000000 7c82aa82ba827c00 7cfed6fec6fe7c00 6cfefefe7c381000
10387cfe7c381000 387c38d6fe541000 10387cfefe101000 0000383838000000
ffffc7c7c7ffffff 0038448244380000 ffc7bb7dbbc7ffff 0e060a7088887000
3844444438103810 1e12121272f06000 3e223e2226eecc00 105438ee38541000
80c0f0fcf0c08000 02061e7e1e060200 1038541054381000 6c6c6c6c6c006c00
7ed6d67616161600 3c60386c38180c78 000000007e7e7e00 103854105438107c
10387c1010101000 101010107c381000 00180cfe0c180000 003060fe60300000
0000c0c0c0fe0000 002844fe44280000 0010387cfefe0000 00fefe7c38100000
"""
ASCII = """
0000000000000000 183c3c1818001800 6c6c480000000000 6c6cfe6cfe6c6c00
107cd07c16fc1000 62a64c183264c600 386c6c78dacc7600 1818300000000000
0c18303030180c00 30180c0c0c183000 006c38fe386c0000 0018187e18180000
0000000000181830 0000007e00000000 0000000000181800 02060c183060c000
7cc6ced6e6c67c00 1838581818187e00 7cc6061c70c0fe00 7cc6063c06c67c00
0c1c3c6cccfe0c00 fec0fc0606c67c00 3c60c0fcc6c67c00 fe060c1830303000
7cc6c67cc6c67c00 7cc6c67e060c7800 0018180000181800 0018180000181830
0c18306030180c00 00007e007e000000 6030180c18306000 7cc6061c18001800
7c82b6aaaea07c00 10386cc6fec6c600 fcc6c6fcc6c6fc00 7cc6c0c0c0c67c00
f8ccc6c6c6ccf800 fec0c0f8c0c0fe00 fec0c0f8c0c0c000 7cc6c0cec6c67e00
c6c6c6fec6c6c600 7e18181818187e00 3e0c0c0c0ccc7800 c6ccd8f0d8ccc600
c0c0c0c0c0c0fe00 c6eefed6c6c6c600 c6e6f6decec6c600 7cc6c6c6c6c67c00
fcc6c6fcc0c0c000 7cc6c6c6d6cc7600 fcc6c6fcd8ccc600 7cc6c07c06c67c00
7e18181818181800 c6c6c6c6c6c67c00 c6c6c6c66c381000 c6c6c6d6feeec600
c6c66c386cc6c600 6666663c18181800 fe060c183060fe00 3c30303030303c00
80c06030180c0600 3c0c0c0c0c0c3c00 10386cc600000000 00000000000000ff
30180c0000000000 00007c067ec67e00 c0c0fcc6c6c6fc00 00007cc6c0c67c00
06067ec6c6c67e00 00007cc6fec07c00 1c3030fc30303000 00007ec6c67e067c
c0c0fcc6c6c6c600 1800381818183c00 0c001c0c0c0ccc78 c0c0ccd8f0d8cc00
3818181818183c00 0000ecfed6d6c600 0000fcc6c6c6c600 00007cc6c6c67c00
0000fcc6c6fcc0c0 00007ec6c67e0606 0000dcfac0c0c000 00007ec07c06fc00
3030fc3030361c00 0000c6c6c6c67e00 0000c6c66c381000 0000c6d6d6fe6c00
0000c66c386cc600 0000c6c6c67e067c 0000fe0c1830fe00 0e18187018180e00
1818181818181800 7018180e18187000 72dc000000000000 0010386cc6fe0000
"""
MATH = """
000076cccccc7600 78ccc6dcc6dcc0c0 fec0c0c0c0c0c000 0000fe6c6c6c6c00
fec0603060c0fe00 00007ec6c6c67c00 00006666667c6060 0000fe3030301c00
387cd6d67c381000 7cc6c6fec6c67c00 7cc6c6c66c6cee00 1e30387cc6c67c00
00006c92926c0000 027cced6e67c8000 3c60c0fcc0603c00 7cc6c6c6c6c6c600
007e007e007e0000 0018187e18187e00 6030183060007e00 0c1830180c007e00
0e18181818181818 1818181818181870 0018007e00180000 00326c00326c0000
386c6c3800000000 0000003838000000 0000001818000000 0e0c0c0c6c3c1c00
6c36363600000000 780c38607c000000 00007c7c7c7c0000 0000000000000000
"""
SPECIAL = {
    'æ': '0000ec36fcd87e00', 'Æ': '3e6ccccefcccce00',
    '¢': '10107cc0c07c1010', '£': '386c60f86060fe00', '¥': '66663c7e187e1800',
    '₧': 'e0a0ee4aaead2900', 'ƒ': '0e18187e18181870', 'ª': '386c3c003c000000',
    'º': '386c38003c000000', '¿': '1800183860c67c00', '⌐': '000000fec0c00000',
    '¬': '000000fe06060000', '½': '82c488923a4e0000', '¼': '82c48892365f0200',
    '¡': '180018183c3c1800', '«': '0000366cd86c3600', '»': '0000d86c366cd800',
}
ACCENTS = {'\u0300': (48, 24), '\u0301': (12, 24), '\u0302': (24, 36),
           '\u0308': (102, 0), '\u030a': (24, 24), '\u0303': (50, 76)}


def designs():
    glyphs = [bytes.fromhex(word) for word in (SYMBOLS + ASCII).split()]
    assert len(glyphs) == 128
    for code in range(128, 176):
        ch = bytes([code]).decode('cp437')
        if ch in SPECIAL:
            rows = bytes.fromhex(SPECIAL[ch])
        else:
            base, mark = unicodedata.normalize('NFD', ch)
            rows = glyphs[ord(base)]
            if mark == '\u0327':
                rows = rows[:7] + b'\x30'
            elif base.isupper():
                rows = bytes([ACCENTS[mark][0]]) + rows[:3] + rows[4:]
            else:
                rows = bytes(ACCENTS[mark]) + rows[2:]
        glyphs.append(rows)
    glyphs += [bytes(8)] * 48
    glyphs.extend(bytes.fromhex(word) for word in MATH.split())
    assert len(glyphs) == 256 and all(len(g) == 8 for g in glyphs)
    return glyphs


# Up, right, down, left. Each direction has zero, one or two strokes.
LINES = """
1010 1011 1012 2021 0021 0012 2022 2020 0022 2002 2001 1002 0011
1100 1101 0111 1110 0101 1111 1210 2110 2200 0220 2202 0222 2220
0202 2222 1202 2101 0121 0212 2100 1200 0210 0120 2121 1212 1001 0110
""".split()


def rules(code, height):
    if code < 179:
        return bytes(((0x22, 0x88), (0x55, 0xaa), (0xdd, 0x77))[code-176][y & 1] for y in range(height))
    if code >= 219:
        return bytes((255, 255 * (y >= height//2), 240, 15, 255 * (y < height//2))[code-219]
                     for y in range(height))
    up, right, down, left = map(int, LINES[code - 179])
    pixels = bytearray(height)
    mid = height // 2

    def rails(count):
        return [0] if count == 1 else [-1, 1] if count else []

    # For double corners and tees, run the outer rail to the far joint and
    # stop the inner one at the near joint. No spurs in the centre of a cross.
    for sign, count in ((-1, up), (1, down)):
        for dx in rails(count):
            join = 0 if (left or right) != 2 else (-1 if dx < 0 and not left or dx > 0 and not right else 1)
            for y in range(height):
                if (y - mid) * sign >= join or (not left and not right):
                    pixels[y] |= 0x80 >> (4 + dx * 2)
    for sign, count in ((-1, left), (1, right)):
        for dy in rails(count):
            join = 0 if (up or down) != 2 else (-2 if dy < 0 and not up or dy > 0 and not down else 2)
            for x in range(8):
                if (x - 4) * sign >= join or (not up and not down):
                    pixels[mid + dy] |= 0x80 >> x
    return pixels


def font(height):
    result = bytearray()
    for code, rows in enumerate(designs()):
        if 176 <= code <= 223:
            result.extend(rules(code, height))
        elif height == 8:
            result.extend(rows)
        else:
            # Keep the normal baseline above the two-line underline cursor.
            # Only the last design row (descenders) can overlap the cursor.
            counts = (1, 2, 2, 1, 2, 2, 1, 2) if height == 16 else (1, 2, 1, 2, 1, 2, 1, 2)
            result.extend(bytes(2 if height == 16 else 1))
            for row, count in zip(rows, counts):
                result.extend([row] * count)
            result.append(0)
    assert len(result) == height * 256
    return result
