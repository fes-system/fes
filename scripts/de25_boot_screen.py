#!/usr/bin/env python3
"""Recognise a core's boot screen in a DE25 HIL capture.

`scripts/powerboat/hil-de25-core.sh` runs this on the two core frames of every
D25 package smoke and adds a `boot_screen` check when the core has one. Each
check but the RAM Tester's recognises the screen a core shows after reset by
its layout, not by a stored image or OCR, so it holds for any position or
scale of the machine's picture. The RAM Tester draws its text at a fixed
place with its own font, so its check reads that text:

- `fes.zx81`: white paper, empty but for the inverse K cursor at the bottom
  left. Every model of the core starts there: the Timex models run the open
  ZX81 ROM, and the open ZX80 ROM keeps the original's edit-line place.
- `fes.spectrum`: 48K grey paper with only the copyright line at the bottom, the
  model a new setup starts as.
- `fes.c64`: the READY screen, a dark blue field in a light blue border with
  text only in its top rows.
- `fes.pcxt-dos`: the GLaBIOS POST, a block of grey and coloured text on a
  black screen.
- `fes.atari-st`: the GEM desktop.
- `fes.ramtest`: the board SDRAM PASS line and both LPDDR NOT TESTED lines,
  read at 720p with the tester's own 8x8 font. The runner also checks the
  RUNNING-to-PASS sequence against the active session.
- `fes.amiga` and the other Amiga models: the family's own diagnostic
  (`smoke.rom`), which ends in a green "Every test passed" or in a red line
  that counts the failed tests.

Cores without a boot-screen check exit 3 even when no frames were captured.
A console such as PC Engine can wait in reset for its cartridge. The smoke
driver checks video and loaded-media conformance separately.

OCR cannot read the Atari ST desktop:
its menu text is large and pixelated and the desktop is a dithered fill.

The Atari ST check recognises a GEM desktop by its layout, not by a stored
image, so it holds for EmuTOS and TOS, any desktop colour, and any position or
scale of the ST picture: a large field of one mid-tone colour, a dark rule
along the top of that field, and a light menu strip above the rule with text
in it. Frames are reduced with ffmpeg's area filter first, which averages the
dither into a flat colour.

Usage: de25_boot_screen.py --core fes.atari-st FRAME [FRAME ...]
Prints one JSON object to stdout. Exit 0 when every frame matches, 1 when any
does not, 2 for a bad frame or usage, and 3 when the core has no boot-screen
check. It does not write the D25 smoke result files.
"""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from collections import Counter
from pathlib import Path

WIDTH, HEIGHT = 480, 270


def luma(p):
    return (299 * p[0] + 587 * p[1] + 114 * p[2]) // 1000


def decode(path: str, width: int = WIDTH, height: int = HEIGHT) -> bytes:
    """A frame as rgb24 at width x height, area-averaged."""
    raw = subprocess.run(
        ["ffmpeg", "-nostdin", "-loglevel", "error", "-i", path, "-vf", f"scale={width}:{height}:flags=area",
         "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
        stdin=subprocess.DEVNULL, capture_output=True, check=True, timeout=60).stdout
    if len(raw) != width * height * 3:
        raise ValueError(f"{path}: decoded {len(raw)} bytes, expected {width * height * 3}")
    return raw


def _pixels(raw: bytes, width: int, height: int):
    if len(raw) != width * height * 3:
        raise ValueError("frame size does not match its dimensions")
    return [[tuple(raw[(y * width + x) * 3:(y * width + x) * 3 + 3]) for x in range(width)]
            for y in range(height)]


def _span(values, threshold):
    """First and last index whose value reaches threshold, or None."""
    hits = [i for i, v in enumerate(values) if v >= threshold]
    return (hits[0], hits[-1]) if hits else None


def gem_desktop(raw: bytes, width: int = WIDTH, height: int = HEIGHT) -> tuple[bool, str]:
    """Whether an rgb24 frame shows a GEM desktop, and why."""
    px = _pixels(raw, width, height)

    # The machine's picture: the rows and columns that are mostly not black.
    rows = _span([sum(luma(p) > 40 for p in row) / width for row in px], 0.25)
    cols = _span([sum(luma(px[y][x]) > 40 for y in range(height)) / height for x in range(width)], 0.25)
    if not rows or not cols:
        return False, "no picture"
    top, bottom = rows
    left, right = cols
    area = (bottom - top + 1) * (right - left + 1)
    if area < 0.08 * width * height:
        return False, f"picture too small ({area} cells)"

    # The desktop colour: the commonest mid-tone colour in the picture.
    def quantise(p):
        return tuple(c // 24 for c in p)
    counts = Counter(quantise(px[y][x]) for y in range(top, bottom + 1) for x in range(left, right + 1)
                     if 50 <= luma(px[y][x]) <= 225)
    if not counts:
        return False, "no mid-tone colour"
    key, _ = counts.most_common(1)[0]
    centre = tuple(c * 24 + 12 for c in key)

    def desk(p):
        return sum(abs(a - b) for a, b in zip(p, centre)) <= 60
    mask = [[desk(px[y][x]) for x in range(width)] for y in range(height)]
    drows = _span([sum(r[left:right + 1]) / (right - left + 1) for r in mask], 0.5)
    dcols = _span([sum(mask[y][x] for y in range(top, bottom + 1)) / (bottom - top + 1)
                   for x in range(width)], 0.3)
    if not drows or not dcols:
        return False, f"no desktop field of colour {centre}"
    dt, db = drows
    dl, dr = dcols
    dwidth, dheight = dr - dl + 1, db - dt + 1
    field = sum(mask[y][x] for y in range(dt, db + 1) for x in range(dl, dr + 1))
    if dwidth * dheight < 0.35 * area:
        return False, f"desktop field covers {dwidth * dheight}/{area} cells of the picture"
    if field < 0.75 * dwidth * dheight:
        return False, f"desktop field is {field}/{dwidth * dheight} desktop colour"

    # The menu bar's rule: a row across the field just above it, clearly
    # darker than the field. The rule is a few pixels thick, so after the
    # area filter it is a blend of black and its neighbours: judge it
    # against the field's own brightness rather than as black.
    limit = luma(centre) - 30

    def dark(y):
        return sum(luma(px[y][x]) < limit for x in range(dl, dr + 1)) / dwidth
    rule = next((y for y in range(dt - 1, max(top, dt - 4) - 1, -1) if dark(y) >= 0.8), None)
    if rule is None:
        return False, "no dark rule above the desktop field"

    # The menu strip: light, with text, above the rule.
    strip_height = max(3, dheight // 20)
    strip = [px[y][x] for y in range(max(top, rule - strip_height), rule) for x in range(dl, dr + 1)]
    if not strip:
        return False, "no menu strip above the rule"
    light = sum(luma(p) > 170 for p in strip) / len(strip)
    ink = sum(luma(p) < 140 for p in strip) / len(strip)
    if light < 0.5 or not 0.02 <= ink <= 0.45:
        return False, f"menu strip is {light:.2f} light with {ink:.2f} ink"
    return True, (f"GEM desktop: field {dwidth}x{dheight} colour {centre}, "
                  f"rule at row {rule}, menu strip {light:.2f} light {ink:.2f} ink")


RAM_FONT = Path(__file__).resolve().parents[1] / "sources/misteross/cores/fes-ramtest/rtl/ram_font.v"
# The managed DE25 RAM Tester's text screen (boards/de25nano/ramtest/managed/
# status_video.v): 8x8 glyphs in 36 columns from playfield x = 16, the
# 320x240 playfield shown 3x from x = 160 in 720p. Its frames are read at 720p.
RAMTEST_SIZE = (1280, 720)
RAMTEST_RESULTS = {"waiting": "SDRAM 128M WAIT", "running": "SDRAM 128M RUNNING",
                   "pass": "SDRAM 128M PASS", "fail": "SDRAM 128M FAIL", "stopped": "SDRAM 128M STOPPED"}
RAMTEST_LINES = {1: "DE25 RAM TEST", 18: "FPGA LPDDR NOT TESTED", 19: "HPS LPDDR NOT TESTED"}
RAMTEST_MISMATCH = 0.03


def ram_font(path: Path = RAM_FONT) -> dict[str, int]:
    """The RAM Tester's glyphs, as ram_font.v defines them: one 64-bit row-major bitmap per character."""
    glyphs = {ch: int(bits, 16) for ch, bits in
              re.findall(r'"(.)": bitmap = 64\'h([0-9A-Fa-f]{16});', path.read_text())}
    glyphs.setdefault(" ", 0)
    return glyphs


def ramtest_cells(raw: bytes, row: int, columns: int, width: int = RAMTEST_SIZE[0],
                  height: int = RAMTEST_SIZE[1]) -> list[tuple[int, tuple[int, int, int] | None]]:
    """Each text cell of one row as a 64-bit ink bitmap, with the brightest ink colour seen."""
    if len(raw) != width * height * 3:
        raise ValueError("frame size does not match its dimensions")
    cells = []
    for column in range(columns):
        bits, ink = 0, None
        for by in range(8):
            for bx in range(8):
                # The centre of the glyph pixel's 3x3 block in 720p, scaled to the frame.
                x = (160 + 3 * (16 + column * 8 + bx) + 1) * width // 1280
                y = (3 * (row * 8 + by) + 1) * height // 720
                p = raw[(y * width + x) * 3:(y * width + x) * 3 + 3]
                bits <<= 1
                if max(p) >= 128:
                    bits |= 1
                    if ink is None or sum(p) > sum(ink):
                        ink = tuple(p)
        cells.append((bits, ink))
    return cells


def _mismatch(cells, text: str, font: dict[str, int]) -> float:
    text = text.ljust(len(cells))
    wrong = sum(bin(bits ^ font[ch]).count("1") if ch in font else 64
                for (bits, _), ch in zip(cells, text))
    return wrong / (64 * len(cells))


def _read_hex(cells, font: dict[str, int]) -> str:
    digits = {ch: font[ch] for ch in "0123456789ABCDEF" if ch in font}
    return "".join(min(digits, key=lambda ch: bin(bits ^ digits[ch]).count("1")) for bits, _ in cells)


def ramtest_screen(raw: bytes, width: int = RAMTEST_SIZE[0], height: int = RAMTEST_SIZE[1],
                   font: dict[str, int] | None = None) -> tuple[bool, str]:
    """Read the managed SDRAM result line and both untested-bank lines with the tester's own font.

    Each glyph pixel is sampled at the centre of its 3x3 block; a line matches
    when at most 3% of its sampled pixels differ from the font's. The result
    is the one candidate line that matches, so a blank, stale, running,
    stopped or failed frame is never a pass.
    """
    font = font or ram_font()
    for row, text in RAMTEST_LINES.items():
        if _mismatch(ramtest_cells(raw, row, len(text) + 1, width, height), text, font) > RAMTEST_MISMATCH:
            return False, f"line {row} is not {text!r}"
    cells = ramtest_cells(raw, 5, 19, width, height)
    scores = sorted((_mismatch(cells, text, font), name) for name, text in RAMTEST_RESULTS.items())
    if scores[0][0] > RAMTEST_MISMATCH:
        return False, f"no SDRAM result line ({scores[0][1]} differs by {scores[0][0]:.0%})"
    state = scores[0][1]
    inks = [ink for _, ink in cells if ink]
    if state == "pass" and not all(ink[1] > max(ink[0], ink[2]) for ink in inks):
        return False, "SDRAM PASS line is not green"
    errors = _read_hex(ramtest_cells(raw, 9, 17, width, height)[9:17], font)
    return state == "pass", (f"SDRAM 128 MiB {state}; FPGA LPDDR and HPS LPDDR not tested; "
                             f"errors {errors}")


def ramtest_transition(running_seen, stable, ok, detail):
    """Require a RUNNING observation before two consecutive passing frames."""
    if detail.startswith("SDRAM 128 MiB running;"):
        return True, 0
    return running_seen, stable + 1 if running_seen and ok else 0


# Consecutive identical final frames (pass, fail or stopped; never waiting or running) after
# which the tester has finished and its screen will not change again.
RAMTEST_SETTLED_FRAMES = 6


def ramtest_settled(previous, streak, detail):
    """Count consecutive identical final results: (detail, streak) after this frame.

    The tester's result never changes once it has finished, so the harness can
    stop waiting. A settled screen is still no pass without a RUNNING frame:
    only the transition proves the result is this launch's.
    """
    final = detail.startswith(("SDRAM 128 MiB pass;", "SDRAM 128 MiB fail;", "SDRAM 128 MiB stopped;"))
    if not final:
        return detail, 0
    return detail, streak + 1 if detail == previous else 1


def ramtest_session_identity(status):
    """Return one fully observed launch and runtime identity, or None."""
    core = status.get("core_package") or {}
    runtime = status.get("runtime_input") or {}
    connection = status.get("connection") or {}
    required = (status.get("id"), status.get("flight_id"), status.get("target"),
                status.get("target_id"), status.get("game_id"), core.get("package_id"), core.get("build_id"))
    generation = core.get("generation")
    instance = runtime.get("runtime_instance")
    if (status.get("state") != "active" or not all(isinstance(v, str) and v.strip() for v in required) or
            type(generation) is not int or generation <= 0 or runtime.get("kind") != "described" or
            not isinstance(instance, str) or not re.fullmatch(r"[0-9a-f]{32}", instance) or
            instance == "0" * 32 or runtime.get("package_id") != core.get("package_id") or
            runtime.get("generation") != generation or
            (connection.get("target_id") and connection.get("target_id") != status.get("target_id"))):
        return None
    return (*required, generation, instance, status.get("input_agent_instance") or "",
            connection.get("boot_id") or "")


def ramtest_session_bound(before, after, game, package, target, target_id):
    """Require the same active host flight, target and runtime incarnation."""
    first, last = ramtest_session_identity(before), ramtest_session_identity(after)
    return bool(first and first == last and first[4] == game and first[5] == package and
                first[2] == target and first[3] == target_id and target and target_id)


def _picture(px, width, height):
    """The machine's picture: (top, bottom, left, right) of the mostly not-black area, or None."""
    rows = _span([sum(luma(p) > 40 for p in row) / width for row in px], 0.25)
    cols = _span([sum(luma(px[y][x]) > 40 for y in range(height)) / height for x in range(width)], 0.25)
    if not rows or not cols:
        return None
    return rows[0], rows[1], cols[0], cols[1]


def _cells(px, box):
    top, bottom, left, right = box
    return [(x, y, px[y][x]) for y in range(top, bottom + 1) for x in range(left, right + 1)]


def _light_picture(px, width, height, minimum):
    """The picture box and its cells when at least `minimum` of it is light paper."""
    box = _picture(px, width, height)
    if box is None:
        return None, None, "no picture"
    top, bottom, left, right = box
    # The same floor as the GEM desktop check: below it the picture is too
    # coarse for the layout tests, which are all relative to the picture.
    if (bottom - top + 1) * (right - left + 1) < 0.08 * width * height:
        return None, None, "picture too small"
    # Drop the picture's outer two cells: a scaled capture blends its edge
    # with the black around it, and that blend is not ink.
    box = (top + 2, bottom - 2, left + 2, right - 2)
    cells = _cells(px, box)
    light = sum(luma(p) > 180 for _, _, p in cells) / len(cells)
    if light < minimum:
        return None, None, f"paper is {light:.2f} light"
    return box, cells, ""


def _ink_band(cells, box, threshold=120):
    """The rows holding dark ink, and the ink's horizontal span, relative to the picture."""
    top, bottom, left, right = box
    ink = [(x, y) for x, y, p in cells if luma(p) < threshold]
    if not ink:
        return None
    ys = [y for _, y in ink]
    xs = [x for x, _ in ink]
    height, width = bottom - top + 1, right - left + 1
    return {"count": len(ink), "width": max(xs) - min(xs) + 1, "height": max(ys) - min(ys) + 1,
            "top": (min(ys) - top) / height, "bottom": (max(ys) - top) / height,
            "left": (min(xs) - left) / width, "right": (max(xs) - left) / width}


def zx81_k_cursor(raw: bytes, width: int = WIDTH, height: int = HEIGHT) -> tuple[bool, str]:
    """ZX81 after reset: white paper, empty but for the inverse K cursor at the bottom left."""
    px = _pixels(raw, width, height)
    box, cells, why = _light_picture(px, width, height, 0.97)
    if box is None:
        return False, why
    ink = _ink_band(cells, box)
    if ink is None or ink["count"] < 4:
        return False, "no cursor"
    if ink["width"] < 2 or ink["height"] < max(3, ((box[1] - box[0] + 1) + 99) // 100):
        return False, "ink is smaller than one cursor cell"
    if ink["right"] - ink["left"] > 0.05 or ink["bottom"] - ink["top"] > 0.06:
        return False, "ink is more than one cursor cell"
    if ink["top"] < 0.7 or ink["right"] > 0.25:
        return False, f"cursor is not at the bottom left ({ink['left']:.2f}, {ink['top']:.2f})"
    return True, f"ZX81 K cursor at ({ink['left']:.2f}, {ink['top']:.2f}) of the picture"


def _copyright_line(cells, box) -> tuple[bool, str]:
    """A Spectrum copyright line: one line of dark ink near the bottom, across much of the picture."""
    top, bottom, left, right = box
    height = bottom - top + 1
    rows = sorted({y for x, y, p in cells if luma(p) < 120 and (y - top) / height >= 0.8})
    if not rows:
        return False, "no copyright line"
    if (rows[-1] - rows[0] + 1) / height > 0.06:
        return False, "bottom ink is taller than one line"
    xs = [x for x, y, p in cells if luma(p) < 120 and rows[0] <= y <= rows[-1]]
    picture_width = right - left + 1
    line_width = max(xs) - min(xs) + 1
    line_height = rows[-1] - rows[0] + 1
    if len(xs) < max(12, (picture_width + 24) // 25):
        return False, f"bottom line has too little ink ({len(xs)} pixels)"
    density = len(xs) / (line_width * line_height)
    if density < 0.04:
        return False, f"bottom line is too sparse ({density:.3f} ink density)"
    span = (max(xs) - min(xs)) / picture_width
    if span < 0.4:
        return False, f"bottom line spans {span:.2f} of the picture"
    return True, f"copyright line spans {span:.2f}"


def spectrum_48k(raw: bytes, width: int = WIDTH, height: int = HEIGHT) -> tuple[bool, str]:
    """48K Spectrum after reset: grey paper, black ink only in the copyright line at the bottom."""
    px = _pixels(raw, width, height)
    box, cells, why = _light_picture(px, width, height, 0.9)
    if box is None:
        return False, why
    colour = sum(max(p) - min(p) > 40 for _, _, p in cells) / len(cells)
    if colour > 0.002:
        return False, f"picture has colour ({colour:.3f})"
    ink = _ink_band(cells, box)
    if ink is None or ink["top"] < 0.8:
        return False, "ink above the copyright line"
    ok, detail = _copyright_line(cells, box)
    return ok, ("48K Spectrum: " + detail) if ok else detail


def c64_basic_ready(raw: bytes, width: int = WIDTH, height: int = HEIGHT) -> tuple[bool, str]:
    """C64 after reset: a dark blue field in a light blue border, text only in its top rows."""
    px = _pixels(raw, width, height)
    box = _picture(px, width, height)
    if box is None:
        return False, "no picture"
    top, bottom, left, right = box
    pwidth, pheight = right - left + 1, bottom - top + 1
    cells = _cells(px, box)

    def blue(p):
        # The NTSC field is $212E78, so its blue is 120 before a capture loses any.
        return p[2] >= 100 and p[2] - max(p[0], p[1]) >= 50
    if sum(blue(p) for _, _, p in cells) / len(cells) < 0.85:
        return False, "picture is not blue"
    field = [(x, y) for x, y, p in cells if blue(p) and luma(p) < 70]
    if not field:
        return False, "no dark field"
    fl, fr = min(x for x, _ in field), max(x for x, _ in field)
    ft, fb = min(y for _, y in field), max(y for _, y in field)
    share = (fr - fl + 1) * (fb - ft + 1) / (pwidth * pheight)
    margins = ((fl - left) / pwidth, (right - fr) / pwidth, (ft - top) / pheight, (bottom - fb) / pheight)
    if not 0.45 <= share <= 0.9 or min(margins) < 0.03:
        return False, f"field covers {share:.2f} of the picture with margins {min(margins):.2f}"
    ink = [y for y in range(ft, fb + 1) if sum(luma(px[y][x]) >= 90 for x in range(fl, fr + 1)) >= 2]
    if not ink:
        return False, "no text in the field"
    depth = (ink[-1] - ft) / (fb - ft + 1)
    lines = 1 + sum(1 for a, b in zip(ink, ink[1:]) if b - a > 1)
    if depth > 0.3 or (ink[0] - ft) / (fb - ft + 1) > 0.1 or lines < 3:
        return False, f"text is {lines} lines down to {depth:.2f} of the field"
    return True, f"C64 READY screen: field {share:.2f} of the picture, {lines} text lines in the top {depth:.2f}"


def pcxt_glabios_post(raw: bytes, width: int = WIDTH, height: int = HEIGHT) -> tuple[bool, str]:
    """PC/XT GLaBIOS POST: a block of grey and coloured text on a black screen."""
    px = _pixels(raw, width, height)
    every = [(x, y, px[y][x]) for y in range(height) for x in range(width)]
    black = sum(luma(p) < 30 for _, _, p in every) / len(every)
    if black < 0.85:
        return False, f"screen is {black:.2f} black"
    # The picture's edge is black on black, so the layout is measured on the
    # text block itself: a POST table wider than it is tall, not a screenful.
    text = [(x, y, p) for x, y, p in every if luma(p) >= 50]
    if len(text) < 150:
        return False, "no text"
    xs, ys = [x for x, _, _ in text], [y for _, y, _ in text]
    block_width, block_height = max(xs) - min(xs) + 1, max(ys) - min(ys) + 1
    aspect = block_width / block_height
    if not 1.1 <= aspect <= 3.0:
        return False, f"text block is {block_width}x{block_height}, not a POST table"
    density = len(text) / (block_width * block_height)
    if not 0.03 <= density <= 0.4:
        return False, f"text block is {density:.2f} ink"

    def hue(p):
        r, g, b = p
        if g >= r + 40 and b >= r + 40:
            return "cyan"
        if r >= b + 60 and g >= b + 60:
            return "yellow"
        if g >= r + 40 and g >= b + 40:
            return "green"
        if max(p) - min(p) < 30:
            return "grey"
        return "other"
    # Measure the colours on the POST table: the text down to its last
    # coloured row. A host with its bundled FreeDOS disk boots on into grey
    # kernel text below the table, which is not part of the POST.
    hues = [(y, hue(p)) for _, y, p in text]
    coloured = [y for y, h in hues if h in ("cyan", "green", "yellow")]
    if not coloured:
        return False, "POST text has no colour"
    table = [h for y, h in hues if y <= max(coloured)]
    counts = Counter(table)
    share = {name: counts[name] / len(table) for name in ("grey", "cyan", "green", "yellow")}
    low = [name for name, value in share.items() if value < 0.03]
    if low:
        return False, "POST text has too little " + ", ".join(low)
    return True, "GLaBIOS POST: " + ", ".join(f"{name} {value:.2f}" for name, value in share.items())


def pcxt_default_rom(selection, expected_sha256):
    """Prove the host selected the bundled ROM without storing a user choice."""
    return (selection.get("bundled_default") is True
            and selection.get("media_id") == ""
            and selection.get("bundled_media_id") == expected_sha256)


def pcxt_fes_xt_dos(raw: bytes, width=1280, height=720):
    """Match the actual FreeDOS prompt using the XT package's CGA font."""
    if __package__:
        from . import pcxt_dos_hil_acceptance as dos
    else:
        import pcxt_dos_hil_acceptance as dos
    try:
        proof = dos.find_prompt(width, height, raw, dos.load_font())
        return True, f"FES XT DOS prompt at row {proof['row']} column {proof['column']}, score {proof['score']}"
    except ValueError as error:
        return False, str(error)


# The Amiga family's diagnostic (cores/fes-amiga/diagnostic/main.c in fes-amiga):
# 200 lines with a rainbow in the first 48 and colour bars from line 184 on. Between
# them are 16 rows of 80 characters, 8 lines each from line 52. A test's result is
# green or red in columns 35 to 38 and 75 to 78, and row 12 has the summary.
AMIGA_SIZE = (1280, 720)
AMIGA_RESULTS = [(row, column) for column, rows in ((35, range(2, 12)), (75, range(2, 11))) for row in rows]
AMIGA_RUNNING = "the diagnostic has not finished"


def _amiga_ink(p):
    r, g, b = p
    if g >= 130 and g - max(r, b) >= 50:
        return "green"
    if r >= 150 and r - max(g, b) >= 60:
        return "red"
    return None


def amiga_diagnostic(raw: bytes, width: int = AMIGA_SIZE[0], height: int = AMIGA_SIZE[1]) -> tuple[bool, str]:
    """Whether the Amiga diagnostic's screen says that every test passed."""
    px = _pixels(raw, width, height)

    def warm(p):
        return max(p[0], p[1]) - p[2] >= 35
    # Text is thin and its background blue: only the rainbow and the bars have this much
    # red, yellow and green in a line. The rainbow is red at both ends.
    rows = [sum(map(warm, row)) >= 0.2 * width for row in px]
    blocks, start = [], None
    for y, wide in enumerate([*rows, False]):
        if wide and start is None:
            start = y
        elif not wide and start is not None:
            if y - start >= height // 60:
                blocks.append((start, y))
            start = None
    if len(blocks) != 2:
        return False, "not the Amiga diagnostic's screen: no rainbow above colour bars"
    (first, top), (bottom, _) = blocks
    columns = [x for x in range(width) if warm(px[(first + top) // 2][x])]
    left, span = columns[0], columns[-1] + 1 - columns[0]
    line = (bottom - top) / 136

    def inks(row, first, last):
        """The coloured pixels in some characters of a row."""
        found = Counter(_amiga_ink(px[y][x])
                        for y in range(round(top + (4 + 8 * row) * line), round(top + (12 + 8 * row) * line))
                        for x in range(round(left + first * span / 80), round(left + last * span / 80)))
        return found["green"], found["red"]

    # A letter has at least 12 of its 64 dots set; half of one is more than noise.
    enough = 6 * (span / 640) * line
    results = [inks(row, column, column + 4) for row, column in AMIGA_RESULTS]
    passed = sum(green >= enough for green, _ in results)
    failed = sum(red >= enough for _, red in results)
    green, red = inks(12, 1, 20)
    if failed or red >= enough:
        return False, f"the diagnostic reports failed tests ({failed} marked red, {passed} green)"
    if green < 5 * enough:
        return False, f"{AMIGA_RUNNING} ({passed} tests passed so far)"
    if passed < 10:
        return False, f"only {passed} tests are marked as passed"
    return True, f"Every test passed ({passed} marked green)"


def amiga_unfinished(frame: str) -> bool:
    """Whether a later capture can still show the diagnostic's result: a missing one, or one without it yet."""
    try:
        ok, detail = amiga_diagnostic(decode(frame, *AMIGA_SIZE))
    except (OSError, ValueError, subprocess.SubprocessError):
        return True
    return not ok and not detail.startswith("the diagnostic reports")


CHECKS = {
    "fes.atari-st": gem_desktop,
    "fes.ramtest": ramtest_screen,
    "fes.zx81": zx81_k_cursor,
    "fes.spectrum": spectrum_48k,
    "fes.c64": c64_basic_ready,
    "fes.pcxt-dos": pcxt_glabios_post,
}


def core_check(core):
    """The check of a core, or None. Every Amiga model runs the same diagnostic."""
    return amiga_diagnostic if core == "fes.amiga" or core.startswith("fes.amiga-") else CHECKS.get(core)


# Checks that read their frame at a size other than WIDTH x HEIGHT.
SIZES = {"fes.ramtest": RAMTEST_SIZE}


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--core", required=True)
    parser.add_argument("--pcxt-fes-xt", action="store_true", help="check the FES XT default boot to FreeDOS")
    parser.add_argument("frames", nargs="*")
    args = parser.parse_args(argv)
    check = pcxt_fes_xt_dos if args.pcxt_fes_xt and args.core == "fes.pcxt-dos" else core_check(args.core)
    size = AMIGA_SIZE if check is amiga_diagnostic else SIZES.get(args.core, (WIDTH, HEIGHT))
    if check is None:
        print(json.dumps({"core": args.core, "checked": False}))
        return 3
    if not args.frames:
        print(json.dumps({"core": args.core, "checked": False, "error": "no boot frames captured"}))
        return 2
    results = {}
    try:
        for frame in args.frames:
            if check is pcxt_fes_xt_dos:
                # Match glyph centers at the capture's native resolution.
                if __package__:
                    from . import pcxt_dos_hil_acceptance as dos
                else:
                    import pcxt_dos_hil_acceptance as dos
                width, height, rgb, _ = dos.decode_capture(frame)
                ok, detail = check(rgb, width, height)
            else:
                ok, detail = check(decode(frame, *size))
            results[frame] = {"ok": ok, "detail": detail}
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(json.dumps({"core": args.core, "checked": False, "error": str(error)[:300]}))
        return 2
    ok = all(r["ok"] for r in results.values())
    print(json.dumps({"core": args.core, "checked": True, "ok": ok, "frames": results}))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
