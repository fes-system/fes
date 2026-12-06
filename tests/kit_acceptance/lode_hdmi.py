"""Decode the Lode Runner HUD in the normalized C64 HDMI viewport."""
import numpy as np
from PIL import Image

from lode_video import DIGITS, observe

DISK_SHA = 'e7eb5220fa1018a4246ca1fee30e77fb0c15a5bf93c4be84c764304396d12c05'
FILTER = 'format=rgb24,crop=ih*4/3:ih:(iw-ow)/2:0,scale=384:272:flags=neighbor'


def pixels(path):
    with Image.open(path) as image:
        return np.asarray(image.convert('RGB'))


def aligned(rgb, offset):
    x, y = offset
    screen = np.zeros((312, 520, 3), dtype=np.uint8)
    screen[y:y + 272, x:x + 384] = rgb
    # The HDMI decoder leaves small green fringes beside dark HUD pixels.
    hud_green = screen[234:242, :, 1]
    hud_green[hud_green < 100] = 0
    return screen


def row_at(rgb, offset, t, frame):
    return observe(aligned(rgb, offset), t, frame)


def find_offset(rgb):
    """Find the C64 HUD alignment from the complete attract-demo digits."""
    r, g, b = rgb.transpose(2, 0, 1)
    green = (g >= 100) & (g > r) & (g > b)
    glyph = next(bits for bits, value in DIGITS.items() if value == '1')
    bitmap = np.unpackbits(np.frombuffer(glyph, dtype=np.uint8)).reshape(8, 8)
    candidates = np.lib.stride_tricks.sliding_window_view(green[200:249, 278:357], (8, 8))
    for yy, xx in zip(*np.nonzero(np.all(candidates == bitmap, axis=(-2, -1)))):
        offset = (426 - int(xx) - 278, 234 - int(yy) - 200)
        if not 0 <= offset[0] <= 136 or not 0 <= offset[1] <= 40:
            continue
        row = row_at(rgb, offset, 0, 0)
        if row and (row['score'], row['men'], row['level']) == (2125, 5, 1) and row['board'] >= 2500:
            return offset
    return None


def abort_cue(row):
    return row is not None and (row['men'], row['level']) == (4, 1) and row['board'] >= 2500
