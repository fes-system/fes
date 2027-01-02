#!/usr/bin/env python3
"""Run the Kit D25 conformance steps for one live core session.

hil-de25-core.sh calls this after the core's boot frames, while the session
is still active.  The steps are data (config/de25-conformance.json): HID key
taps through the host's confirmed tap, a relative mouse move, media
changes through the FogCast CLI with fixtures this tool generates, other
FogCast CLI commands (a fixture:<name> argument is that fixture's path, and a
game:<name> argument a file of the core's staged test game), pad buttons and
stick axes, and
host API steps, which read a path or put a JSON body to it.  A step
passes on its command result and, when it says so, on the frame capture: a
pixel change or the motion of a Pong paddle against the frame taken just before the step, text that
tesseract reads off the screen, the core's boot screen recognised by its
layout (de25_boot_screen.py, the check a fresh machine passes), or sound on the kit's HDMI audio capture
(non-silent, and at a stated tone frequency when the step plays a known
tone, which checks the machine's audio rate).  Sound marked "required" fails
the step when none could be recorded; otherwise a run on network capture skips
the sound check when the package streams none.

Every fes.media.*, fes.mouse.*, fes.audio.* and fes.machine.* interface the package
declares must be
covered by a step, or named not_applicable with the reason.  Interfaces
nobody covers are listed as pending, so a missing check is visible rather
than silently passing.

Exit status: 0 all checks pass, 1 a check failed, 3 the core has no steps.
The JSON report goes to <out>/conformance.json and to stdout.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import random
import re
import base64
import zlib
import shutil
import socket
import struct
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import tomllib
import urllib.error
import urllib.request
import wave
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from pcxt_game_audio_capture import AudioError, AudioRecorder  # noqa: E402
import de25_boot_screen  # noqa: E402

SPEC = Path(__file__).resolve().parent.parent / "config" / "de25-conformance.json"
# The tree with the core's own files: a native family's, when the nightly kit worker names one.
CORE_MISTEROSS = Path(os.environ.get("FES_NIGHTLY_CORE_TREE", SPEC.parent.parent)) / "sources" / "misteross"
HID_BASE = 0x1000
COVERED_PREFIXES = ("fes.media.", "fes.mouse.", "fes.audio.", "fes.machine.")

# USB HID keyboard usages (page 0x07).
USAGES = {**{chr(ord("a") + i): 0x04 + i for i in range(26)},
          **{str(i): 0x1E + i - 1 for i in range(1, 10)}, "0": 0x27,
          "enter": 0x28, "escape": 0x29, "backspace": 0x2A, "tab": 0x2B, "space": 0x2C,
          "minus": 0x2D, "equal": 0x2E, "backslash": 0x31, "semicolon": 0x33, "comma": 0x36, "period": 0x37, "slash": 0x38,
          "delete": 0x4C, "right": 0x4F, "left": 0x50, "down": 0x51, "up": 0x52, "leftctrl": 0xE0}
TEXT_KEYS = {" ": "space", ",": "comma", ".": "period", "-": "minus", "=": "equal", "/": "slash"}
# Pad button codes of the host's input events. "coin" is the R button: the
# MiSTer arcade cores name R as their default for Coin ("jn,...,R").
PAD_BUTTONS = {"up": 100, "down": 101, "left": 102, "right": 103, "a": 104, "b": 105, "start": 106, "select": 107,
               "x": 109, "coin": 112}
PAD_AXES = {"left-x": 200, "left-y": 201, "right-x": 202, "right-y": 203}
MODIFIERS = {"ctrl": 0x01, "shift": 0x02, "alt": 0x04}


def expand_keys(tokens: list[str]) -> list[str]:
    """Key tokens with any "text:..." token spelled out one unshifted key per
    character (letters, digits, space and , . - = /)."""
    out = []
    for token in tokens:
        if not token.startswith("text:"):
            out.append(token)
            continue
        for ch in token[5:].lower():
            key = TEXT_KEYS.get(ch, ch)
            if key not in USAGES:
                raise ValueError(f"no plain key for {ch!r} in {token!r}")
            out.append(key)
    return out


def key_tap(token: str) -> tuple[int, int]:
    """Return (event code, modifier byte) for a token such as "shift+p"."""
    *mods, key = token.split("+")
    if key not in USAGES or any(m not in MODIFIERS for m in mods):
        raise ValueError(f"unknown key {token!r}")
    bits = 0
    for m in mods:
        bits |= MODIFIERS[m]
    return HID_BASE + USAGES[key], bits


# ---------------------------------------------------------------- fixtures

def zx81_text(text: str) -> bytes:
    """ZX81 character codes: space 0x00, digits 0x1C.., letters 0x26.."""
    out = bytearray()
    for ch in text.upper():
        if ch == " ":
            out.append(0x00)
        elif ch.isdigit():
            out.append(0x1C + int(ch))
        elif "A" <= ch <= "Z":
            out.append(0x26 + ord(ch) - ord("A"))
        else:
            raise ValueError(f"no ZX81 code for {ch!r}")
    return bytes(out)


def zx81_p(message: str) -> bytes:
    """A ZX81 .p whose one line, 10 PRINT "message", runs when LOAD ends.

    The text comes from the program, not from a saved display: with 1 or 2 KiB
    of RAM the Sinclair ROM clears the screen after LOAD.  The display is the
    collapsed one such a machine saves, which also loads on 16 KiB.  The file
    is memory 0x4009..E_LINE-1.
    """
    program_at = 0x407D
    line = b"\xf5\x0b" + zx81_text(message) + b"\x0b\x76"  # PRINT "message"
    program = struct.pack(">H", 10) + struct.pack("<H", len(line)) + line
    d_file = program_at + len(program)
    display = b"\x76" * 25
    vars_ = d_file + len(display)
    e_line = vars_ + 1
    sv = bytearray()
    sv += bytes([0])                                   # VERSN
    sv += struct.pack("<H", 0)                         # E_PPC
    sv += struct.pack("<HH", d_file, d_file + 1)       # D_FILE, DF_CC
    sv += struct.pack("<HH", vars_, 0)                 # VARS, DEST
    sv += struct.pack("<HHH", e_line, e_line + 4, 0)   # E_LINE, CH_ADD, X_PTR
    sv += struct.pack("<HH", e_line + 5, e_line + 5)   # STKBOT, STKEND
    sv += bytes([0]) + struct.pack("<H", 0x405D)       # BERG, MEM
    sv += bytes([0, 2]) + struct.pack("<H", 0)         # unused, DF_SZ, S_TOP
    sv += struct.pack("<H", 0xFFFF) + bytes([0x00, 55])  # LAST_K, DB_ST, MARGIN
    sv += struct.pack("<HH", program_at, 0) + bytes([0])  # NXTLIN (autorun), OLDPPC, FLAGX
    sv += struct.pack("<HH", 0, 0x0C8D)                # STRLEN, T_ADDR
    sv += struct.pack("<HHH", 0, 0xFFFF, 0)            # SEED, FRAMES, COORDS
    sv += bytes([0xBC, 0x21, 0x18, 0x40])              # PR_CC, S_POSN, CDFLAG
    sv += bytes(32) + b"\x76"                          # PRBUFF
    sv += bytes(30) + bytes(2)                         # MEMBOT, unused
    assert 0x4009 + len(sv) == program_at, hex(0x4009 + len(sv))
    return bytes(sv + program + display + b"\x80")


def zx80_o(message: str) -> bytes:
    """A ZX80 .o holding the program `1 REM message`.

    The file is memory 0x4000..E_LINE-1: the system variables, the program
    and the variables' end marker. The ZX80 saves no display: after LOAD the
    ROM lists the program at the top of the screen, so the message shows.
    Character codes are the ZX81's for space, digits and letters; REM is
    token 0xFE (cores/fes-zx81/openrom-zx80/tables.asm).
    """
    program = struct.pack(">H", 1) + b"\xfe" + zx81_text(message) + b"\x76"
    vars_ = 0x4028 + len(program)
    e_line = vars_ + 1
    sv = bytearray()
    sv += bytes([0xFF, 0x04])                                      # ERR_NR (OK), FLAGS
    sv += struct.pack("<HHH", 0xFFFE, e_line, 1)                   # PPC (command), P_PTR, E_PPC
    sv += struct.pack("<HH", vars_, e_line)                        # VARS, E_LINE
    sv += struct.pack("<HHH", e_line + 2, e_line + 2, e_line + 2)  # D_FILE, DF_EA, DF_END: rebuilt
    sv += bytes([2]) + struct.pack("<HHH", 0, 0, 0)                # DF_SZ, S_TOP, X_PTR, OLDPPC
    sv += bytes([0]) + struct.pack("<HHHH", 0, 0, 0, 0)            # FLAGX, T_ADDR, SEED, FRAMES, DEST
    sv += struct.pack("<H", 0) + bytes([0x21, 0x17])               # RESULT, S_POSN, S_LINE
    sv += struct.pack("<H", e_line)                                # CH_ADD
    assert len(sv) == 0x4028 - 0x4000, len(sv)
    return bytes(sv + program + b"\x80")


def _tap_block(flag: int, body: bytes) -> bytes:
    data = bytes([flag]) + body
    check = 0
    for b in data:
        check ^= b
    data += bytes([check])
    return struct.pack("<H", len(data)) + data


def spectrum_number(value: int) -> bytes:
    """A small integer as BASIC stores it in a line: digits, then 0x0E and
    the five-byte integer form."""
    return str(value).encode() + b"\x0E\x00\x00" + struct.pack("<H", value) + b"\x00"


def spectrum_tap(message: str) -> bytes:
    """A .tap holding `10 PRINT "message": BEEP 2,9`, autostarting at line 10.

    BEEP 2,9 sounds A above middle C (440 Hz) for two seconds once the
    program has loaded, which checks the machine's audio rate."""
    line = (b"\xF5\"" + message.encode("ascii") + b"\":\xD7" + spectrum_number(2) + b","
            + spectrum_number(9) + b"\x0D")
    program = struct.pack(">H", 10) + struct.pack("<H", len(line)) + line
    header = (bytes([0]) + b"FES".ljust(10, b" ")
              + struct.pack("<HHH", len(program), 10, len(program)))
    return _tap_block(0x00, header) + _tap_block(0xFF, program)


def spectrum_program_blocks(message: str) -> list[bytes]:
    """The flagged, checksummed blocks of spectrum_tap(message), without
    their .tap length words."""
    tap, blocks = spectrum_tap(message), []
    while tap:
        size = struct.unpack("<H", tap[:2])[0]
        blocks.append(tap[2:2 + size])
        tap = tap[2 + size:]
    return blocks


def spectrum_tzx(message: str) -> bytes:
    """spectrum_tap(message) as a TZX 1.20 of standard-speed (0x10) blocks."""
    out = bytearray(b"ZXTape!\x1a\x01\x14")
    for block in spectrum_program_blocks(message):
        out += b"\x10" + struct.pack("<HH", 1000, len(block)) + block
    return bytes(out)


def _pzx_block(tag: bytes, body: bytes) -> bytes:
    return tag + struct.pack("<I", len(body)) + body


def spectrum_pzx(message: str) -> bytes:
    """spectrum_tap(message) as a PZX 1.0 tape in ROM loader timings: a PULS
    pilot and sync, then a DATA block, for each block, with a second's pause
    after each."""
    out = bytearray(_pzx_block(b"PZXT", b"\x01\x00"))
    for block in spectrum_program_blocks(message):
        pilot = 8063 if block[0] < 0x80 else 3223
        out += _pzx_block(b"PULS", struct.pack("<HHHH", 0x8000 | pilot, 2168, 667, 735))
        # An odd number of pulses leaves the level high for the data.
        bits = 0x80000000 | 8 * len(block)
        out += _pzx_block(b"DATA", struct.pack("<IHBBHHHH", bits, 945, 2, 2, 855, 855, 1710, 1710) + block)
        out += _pzx_block(b"PAUS", struct.pack("<I", 3500000))
    return bytes(out)


def spectrum_print_code(origin: int, message: str, select_48_rom: bool = False, row: int = 10) -> bytes:
    """Z80 code at origin that disables interrupts, prints message on a
    character row with the 48 BASIC ROM's character set at $3D00 and loops.
    The ROM, not the fixture, supplies the font, so the text is only right
    when the 48 BASIC ROM is paged in at $0000.

    select_48_rom first writes $04 to $1FFD and $10 to $7FFD, which selects
    the 48 BASIC ROM on every model: the +2A/+3 takes both, the 128K and
    the Pentagon decode $1FFD as $7FFD so the second write wins, and the 48K
    ignores both."""
    column = (32 - len(message)) // 2
    screen = 0x4000 | (row & 0x18) << 8 | (row & 7) << 5 | column
    paging = bytes([0x01, 0xFD, 0x1F, 0x3E, 0x04, 0xED, 0x79,   # ld bc,$1FFD; ld a,4; out (c),a
                    0x06, 0x7F, 0x3E, 0x10, 0xED, 0x79])        # ld b,$7F; ld a,$10; out (c),a
    code = bytearray([0xF3]) + (paging if select_48_rom else b"") + bytearray([
        0x21, 0, 0,                    # ld hl,message
        0x11, screen & 0xFF, screen >> 8,  # ld de,screen
        0x7E, 0xB7, 0x28, 0x1A,        # next: ld a,(hl); or a; jr z,done
        0xE5, 0xD5,                    # push hl; push de
        0x6F, 0x26, 0x00,              # ld l,a; ld h,0
        0x29, 0x29, 0x29,              # add hl,hl (x3): the glyph's offset
        0x01, 0x00, 0x3C, 0x09,        # ld bc,$3D00-$100; add hl,bc
        0x06, 0x08,                    # ld b,8
        0x7E, 0x12, 0x23, 0x14, 0x10, 0xFA,  # line: ld a,(hl); ld (de),a; inc hl; inc d; djnz line
        0xD1, 0xE1, 0x23, 0x1C,        # pop de; pop hl; inc hl; inc e
        0x18, 0xE2,                    # jr next
        0x18, 0xFE,                    # done: jr done
    ])
    hl = 2 + (len(paging) if select_48_rom else 0)
    code[hl:hl + 2] = struct.pack("<H", origin + len(code))
    return bytes(code) + message.encode("ascii") + b"\x00"


def spectrum_sna48(message: str) -> bytes:
    """A 48K .sna whose PC (popped from its stack) prints message: blank
    white screen, code at $8000. A 48K restore leaves the paging as reset
    set it, so the code selects the 48 BASIC ROM on the paged models."""
    ram = bytearray(49152)
    ram[0x1800:0x1B00] = b"\x38" * 768
    code = spectrum_print_code(0x8000, message, select_48_rom=True)
    ram[0x4000:0x4000 + len(code)] = code
    ram[0x7EFE:0x7F00] = struct.pack("<H", 0x8000)
    header = struct.pack("<BHHHHHHHHHBBHHBB", 0x3F, 0, 0, 0, 0, 0, 0, 0, 0x5C3A, 0, 0, 0, 0, 0x7EFE + 0x4000, 1, 7)
    return header + bytes(ram)


def spectrum_z80(machine: str, message: str) -> bytes:
    """A version 3 .z80 for the 128K (hardware mode 4) or the +2A/+3 (mode 7)
    whose code, in bank 7 at $C000, prints message. Only the snapshot's
    paging puts the code there ($7FFD = $17: bank 7, ROM 1) and the 48 BASIC
    ROM's font at $3D00: on the +2A/+3 that ROM is ROM 3, which also needs
    $1FFD bit 2. With either port wrong the screen never shows the message."""
    if machine == "128":
        mode, p1ffd = 4, 0
    elif machine == "plus3":
        mode, p1ffd = 7, 0x04
    else:
        raise ValueError(machine)
    banks = {b: bytearray(16384) for b in range(8)}
    banks[5][0x1800:0x1B00] = b"\x38" * 768
    code = spectrum_print_code(0xC000, message)
    banks[7][0:len(code)] = code
    header = bytearray(30)
    # PC 0 in the base header selects version 2 or 3; SP is in bank 2.
    struct.pack_into("<BBHHHHBBB", header, 0, 0, 0, 0, 0, 0, 0xBF00, 0x3F, 0, 7 << 1)
    struct.pack_into("<HHHHBBHHBBB", header, 13, 0, 0, 0, 0, 0, 0, 0x5C3A, 0, 0, 0, 1)
    extra = bytearray(55 if machine == "plus3" else 54)
    struct.pack_into("<HBB", extra, 0, 0xC000, mode, 0x17)
    if machine == "plus3":
        extra[54] = p1ffd
    out = bytearray(header) + struct.pack("<H", len(extra)) + extra
    for b in range(8):
        out += struct.pack("<HB", 0xFFFF, b + 3) + banks[b]
    return bytes(out)


C64_TRACK_SECTORS = [21] * 17 + [19] * 7 + [18] * 6 + [17] * 5


def c64_blank_d64(name: str = "FES TEST", disk_id: bytes = b"FE") -> bytes:
    """A formatted, empty 35-track D64 (664 blocks free)."""
    image = bytearray(256 * sum(C64_TRACK_SECTORS))
    bam_offset = 256 * sum(C64_TRACK_SECTORS[:17])
    bam = bytearray(256)
    bam[0:4] = bytes([18, 1, 0x41, 0])
    for track, sectors in enumerate(C64_TRACK_SECTORS, 1):
        free = (1 << sectors) - 1
        if track == 18:
            free &= ~0b11
        entry = bytes([bin(free).count("1")]) + free.to_bytes(3, "little")
        bam[4 * track:4 * track + 4] = entry
    bam[0x90:0xA0] = name.encode("ascii").ljust(16, b"\xA0")
    bam[0xA0:0xAB] = b"\xA0\xA0" + disk_id + b"\xA0" + b"2A" + b"\xA0" * 4
    image[bam_offset:bam_offset + 256] = bam
    image[bam_offset + 256 + 1] = 0xFF
    return bytes(image)


def c64_basic(lines: list[tuple[int, bytes]]) -> bytes:
    """A tokenised BASIC program as a PRG file, loaded at $0801."""
    out, address = bytearray(), 0x0801
    for number, body in lines:
        address += 4 + len(body) + 1
        out += struct.pack("<HH", address, number) + body + b"\x00"
    return struct.pack("<H", 0x0801) + bytes(out) + b"\x00\x00"


def c64_tap() -> bytes:
    """A C64 pulse tape containing a BASIC marker never typed by the test."""
    # The original HELLO marker is encoded with the FES Open C64 tape tool.
    # Its compressed bytes keep the host conformance fixture independent of
    # whether the separately maintained C64 family is assembled locally.
    packed = (
        'c-rmTF;2rU6b9gMAa98M39%!D%mq0T2STk$Z9kF{h7Og!FKS%<a_l(GV#|GgdMxkp`cmHF<6&8rug_&E0000000000'
        '00000000000000000000008_;jVL9`&$*Q~`uA4Gx!&n0F=nkSF<yH*=WJ|kY;R3^y*Z1^{awpW$97gy&#hkTxsPtU'
        '-k7!e^VnKhFL(7<wl<yX&3(&cGMP*!lgVT<nM~HRbspM3_0|gm`xE7PVPL)KJiX5g1HHX`ZEkH{XgD(Aw=f`+$z(E_'
        'OeT}bWHJi_0000009<ju|CpNl+1uQd@1{oHJ{7|==w*$(1!~NCtJ|BU^2qw;uwxse=JD;fH`m?YxV7KMn9WaN{yoNL'
        '@ca24&&KhefAd?v(D$>`&kOB^-tY~vQn=F'
    )
    data = zlib.decompress(base64.b85decode(packed))
    if hashlib.sha256(data).hexdigest() != "514aea3ffbc535497e68523fd340925c9781daf35f36592b46409e10f0e4c4d9":
        raise ValueError("C64 conformance tape fixture changed")
    return data


C64_PROGRAM_SECTORS = (0, 10, 20, 9)  # track 17, the 1541's interleave of 10


def c64_program_d64(message: str = "FES DISK OK") -> bytes:
    """A formatted D64, "FES PROGRAM" with its own disk ID, holding one
    four-block PRG, "FES": thirteen 60-character
    REM lines, then a line that prints `message`. RUN reaches the print only
    when every block of the file was read in order, and the directory shows
    660 blocks free (664 on the blank disk). The ID differs from the blank
    disk's, as two real disks' would, so the drive sees a new disk."""
    lines = [(n, b"\x8F" + b"X" * 60) for n in range(1, 14)]  # REM
    lines.append((100, b'\x99"' + message.encode("ascii") + b'"'))  # PRINT
    prg = c64_basic(lines)
    blocks = [prg[i:i + 254] for i in range(0, len(prg), 254)]
    assert len(blocks) == len(C64_PROGRAM_SECTORS), len(blocks)
    image = bytearray(c64_blank_d64("FES PROGRAM", b"PR"))

    def offset(track: int, sector: int) -> int:
        return 256 * (sum(C64_TRACK_SECTORS[:track - 1]) + sector)
    for n, (sector, data) in enumerate(zip(C64_PROGRAM_SECTORS, blocks)):
        link = bytes([17, C64_PROGRAM_SECTORS[n + 1]]) if n + 1 < len(blocks) else bytes([0, len(data) + 1])
        image[offset(17, sector):offset(17, sector) + 256] = (link + data).ljust(256, b"\x00")
    bam = offset(18, 0)
    free = int.from_bytes(image[bam + 4 * 17 + 1:bam + 4 * 17 + 4], "little")
    for sector in C64_PROGRAM_SECTORS:
        free &= ~(1 << sector)
    image[bam + 4 * 17:bam + 4 * 17 + 4] = bytes([bin(free).count("1")]) + free.to_bytes(3, "little")
    entry = bytes([0x82, 17, C64_PROGRAM_SECTORS[0]]) + b"FES".ljust(16, b"\xA0") + bytes(9)
    entry += struct.pack("<H", len(blocks))
    directory = offset(18, 1)
    image[directory + 2:directory + 2 + len(entry)] = entry
    return bytes(image)


def atari_st_blank(label: str = "FES TEST") -> bytes:
    """A 720 KiB data disk laid out as FogCast's own blank ST disk."""
    image = bytearray(737280)
    boot = memoryview(image)[:512]
    boot[0:2] = b"\xEB\x3C"
    boot[2:8] = b"FES1.0"
    boot[8:11] = b"FES"
    boot[11:28] = struct.pack("<HBHBHHBHHH", 512, 2, 1, 2, 112, 1440, 0xF9, 5, 9, 2)
    # EmuTOS non-executable checksum: the word sum must not be 0x1234.
    total = sum(struct.unpack(">255H", bytes(boot[:510])))
    check = (0x1234 - total) & 0xFFFF
    boot[510:512] = bytes([check >> 8, (check + 1) & 0xFF])
    for fat in range(2):
        start = 512 * (1 + 5 * fat)
        image[start:start + 3] = b"\xF9\xFF\xFF"
    root = 512 * 11
    image[root:root + 11] = label.encode("ascii").ljust(11, b" ")
    image[root + 11] = 0x08
    return bytes(image)


def plus3_blank_dsk() -> bytes:
    """An extended CPC DSK of a freshly formatted +3 disk: 40 tracks, one side,
    nine 512-byte sectors numbered 1-9, every byte 0xE5."""
    tracks, sectors = 40, 9
    track_size = 256 + sectors * 512
    header = bytearray(256)
    header[0:34] = b"EXTENDED CPC DSK File\r\nDisk-Info\r\n"
    header[34:48] = b"FES conform   "
    header[48], header[49] = tracks, 1
    for t in range(tracks):
        header[52 + t] = track_size // 256
    out = bytearray(header)
    for t in range(tracks):
        info = bytearray(256)
        info[0:12] = b"Track-Info\r\n"
        info[16], info[17] = t, 0
        info[20], info[21], info[22], info[23] = 2, sectors, 0x4E, 0xE5
        for k in range(sectors):
            info[24 + 8 * k:32 + 8 * k] = bytes([t, 0, k + 1, 2, 0, 0]) + struct.pack("<H", 512)
        out += info + b"\xE5" * (sectors * 512)
    return bytes(out)


def trdos_blank_trd(label: str = "FES TEST") -> bytes:
    """An empty 80-track double-sided TR-DOS disk (2544 free sectors)."""
    image = bytearray(80 * 2 * 16 * 256)
    info = memoryview(image)[8 * 256:9 * 256]
    info[0xE1], info[0xE2], info[0xE3], info[0xE4] = 0, 1, 0x16, 0
    info[0xE5:0xE7] = struct.pack("<H", 2544)
    info[0xE7] = 0x10
    info[0xEA:0xF3] = b" " * 9
    info[0xF5:0xFD] = label.encode("ascii").ljust(8, b" ")
    return bytes(image)


class FixtureError(RuntimeError):
    """A fixture could not be made, so its step fails."""


def fesbeep_com(hz: int = 440, ticks: int = 40) -> bytes:
    """A DOS program that sounds the PC speaker at hz for ticks BIOS timer
    ticks (55 ms each), then exits."""
    divisor = round(1193182 / hz)
    return bytes([
        0xB0, 0xB6, 0xE6, 0x43,                  # mov al,0B6h; out 43h,al: PIT channel 2, square wave
        0xB8, divisor & 0xFF, divisor >> 8,      # mov ax,divisor
        0xE6, 0x42, 0x88, 0xE0, 0xE6, 0x42,      # out 42h,al; mov al,ah; out 42h,al
        0xE4, 0x61, 0x0C, 0x03, 0xE6, 0x61,      # in al,61h; or al,3; out 61h,al: speaker on
        0xB8, 0x40, 0x00, 0x8E, 0xC0,            # mov ax,40h; mov es,ax: the BIOS data area
        0x26, 0x8B, 0x1E, 0x6C, 0x00,            # mov bx,[es:6Ch]: the tick count now
        0x26, 0xA1, 0x6C, 0x00, 0x29, 0xD8,      # wait: mov ax,[es:6Ch]; sub ax,bx
        0x3D, ticks & 0xFF, ticks >> 8, 0x72, 0xF5,  # cmp ax,ticks; jb wait
        0xE4, 0x61, 0x24, 0xFC, 0xE6, 0x61,      # in al,61h; and al,0FCh; out 61h,al: speaker off
        0xB8, 0x00, 0x4C, 0xCD, 0x21,            # mov ax,4C00h; int 21h
    ])


def fesmouse_com(ticks: int = 364) -> bytes:
    """A DOS program that reads the PS/2 mouse through the BIOS's INT 15h C2xx
    services (the ones CuteMouse uses), sums each packet's signed dx and dy,
    and prints MOUSE RIGHT DOWN once the pointer has gone at least 32 counts
    right and 32 down (PS/2 Y is positive upward), or MOUSE NONE after ticks
    BIOS timer ticks (55 ms each). It prints FESMOUSE READY once the mouse is
    on, turns it off again, and exits. Assembled from 8086 source; offsets are
    for a .COM loaded at 100h."""
    code = bytes.fromhex(
        "b805c2 b703 cd15 7249"          # 100: mov ax,0C205h; mov bh,3; int 15h; jc fail: reset, 3-byte packets
        "0e 07 bb7001 b807c2 cd15 723d"  # 109: push cs; pop es; mov bx,handler; mov ax,0C207h; int 15h; jc fail
        "b800c2 b701 cd15 7234"          # 115: mov ax,0C200h; mov bh,1; int 15h; jc fail: mouse on
        "ba9f01 b409 cd21"               # 11E: mov dx,ready; mov ah,9; int 21h
        "b84000 8ec0 268b366c00"         # 125: mov ax,40h; mov es,ax; mov si,[es:6Ch]: the tick count now
        "833e9b0120 7c0c"                # 12F: wait: cmp word [sumx],32; jl notyet
        "833e9d01e0 7f05"                # 136: cmp word [sumy],-32; jg notyet
        "bab001 eb13"                    # 13D: mov dx,ok; jmp report
        "26a16c00 29f0"                  # 142: notyet: mov ax,[es:6Ch]; sub ax,si
        + "3d" + ticks.to_bytes(2, "little").hex() + "72e2"  # 148: cmp ax,ticks; jb wait
        + "bac301 eb03"                  # 14D: mov dx,none; jmp report
        "bad001"                         # 152: fail: mov dx,failed
        "52 b800c2 b700 cd15"            # 155: report: push dx; mov ax,0C200h; mov bh,0; int 15h: mouse off
        "31db 8ec3 b807c2 cd15"          # 15D: xor bx,bx; mov es,bx; mov ax,0C207h; int 15h: no handler
        "5a b409 cd21 b8004c cd21"       # 166: pop dx; mov ah,9; int 21h; mov ax,4C00h; int 21h
        # 170: handler, called far per packet: [bp+0Ah] X, [bp+8] Y, [bp+0Ch] status (bit 4 X sign, bit 5 Y sign)
        "55 89e5 50"                     # 170: push bp; mov bp,sp; push ax
        "8a460a b400 f6460c10 7402 b4ff"  # 174: mov al,[bp+0Ah]; mov ah,0; test byte [bp+0Ch],10h; jz +2; mov ah,0FFh
        "2e01069b01"                     # 181: add [cs:sumx],ax
        "8a4608 b400 f6460c20 7402 b4ff"  # 186: mov al,[bp+8]; mov ah,0; test byte [bp+0Ch],20h; jz +2; mov ah,0FFh
        "2e01069d01"                     # 193: add [cs:sumy],ax
        "58 5d cb"                       # 198: pop ax; pop bp; retf
        "0000 0000"                      # 19B: sumx, sumy
    )
    return code + b"FESMOUSE READY\r\n$MOUSE RIGHT DOWN\r\n$MOUSE NONE\r\n$MOUSE FAIL\r\n$"  # 19F 1B0 1C3 1D0


# 8x8 glyphs, the top row first and bit 7 the leftmost pixel.
NES_FONT = {
    " ": [0] * 8,
    "E": [0x7E, 0x60, 0x60, 0x7C, 0x60, 0x60, 0x7E, 0x00],
    "F": [0x7E, 0x60, 0x60, 0x7C, 0x60, 0x60, 0x60, 0x00],
    "K": [0x66, 0x6C, 0x78, 0x70, 0x78, 0x6C, 0x66, 0x00],
    "N": [0x63, 0x73, 0x7B, 0x6F, 0x67, 0x63, 0x63, 0x00],  # a thin diagonal: OCR read the 0x7E bar as W or H
    "O": [0x3C, 0x66, 0x66, 0x66, 0x66, 0x66, 0x3C, 0x00],
    "S": [0x3C, 0x66, 0x60, 0x3C, 0x06, 0x66, 0x3C, 0x00],
    "A": [0x18, 0x3C, 0x66, 0x66, 0x7E, 0x66, 0x66, 0x00],
    "C": [0x3C, 0x66, 0x60, 0x60, 0x60, 0x66, 0x3C, 0x00],
    "D": [0x78, 0x6C, 0x66, 0x66, 0x66, 0x6C, 0x78, 0x00],
    "L": [0x60, 0x60, 0x60, 0x60, 0x60, 0x60, 0x7E, 0x00],
    "P": [0x7C, 0x66, 0x66, 0x7C, 0x60, 0x60, 0x60, 0x00],
    "T": [0x7E, 0x18, 0x18, 0x18, 0x18, 0x18, 0x18, 0x00],
    "B": [0x7C, 0x66, 0x66, 0x7C, 0x66, 0x66, 0x7C, 0x00],
    "G": [0x3C, 0x66, 0x60, 0x6E, 0x66, 0x66, 0x3E, 0x00],
    "I": [0x3C, 0x18, 0x18, 0x18, 0x18, 0x18, 0x3C, 0x00],
}


def _nes_text_tiles(messages):
    """CHR ROM holding every letter of `messages`, and for each message its two
    nametable rows (64 tile numbers): each letter is its 8x8 glyph doubled,
    four tiles, in the letters' sorted order from tile 1."""
    if any(len(message) > 16 for message in messages):
        raise ValueError("an NES text line holds 16 letters")
    letters = sorted(set("".join(messages)) - {" "})
    chr_rom = bytearray(8192)
    for k, letter in enumerate(letters):
        glyph = NES_FONT[letter]
        big = [[(glyph[y // 2] >> (7 - x // 2)) & 1 for x in range(16)] for y in range(16)]
        for quarter, (top, left) in enumerate(((0, 0), (0, 8), (8, 0), (8, 8))):
            tile = 16 * (1 + 4 * k + quarter)
            for row in range(8):
                bits = big[top + row][left:left + 8]
                chr_rom[tile + row] = sum(bit << (7 - i) for i, bit in enumerate(bits))
    all_rows = []
    for message in messages:
        rows = [[0] * 32, [0] * 32]
        left = (32 - 2 * len(message)) // 2
        for i, letter in enumerate(message):
            if letter == " ":
                continue
            first = 1 + 4 * letters.index(letter)
            rows[0][left + 2 * i:left + 2 * i + 2] = [first, first + 1]
            rows[1][left + 2 * i:left + 2 * i + 2] = [first + 2, first + 3]
        all_rows.append(bytes(rows[0] + rows[1]))
    return chr_rom, all_rows


def nes_text_rom(message: str) -> bytes:
    """An iNES NROM cartridge (16 KiB PRG, 8 KiB CHR, NTSC) that shows
    `message` in black 16x16 letters across the middle of a white screen.

    The program waits for the PPU, writes the palette, clears the first
    nametable, copies two rows of tiles there, turns the background on and
    idles with NMI off. Each letter is its 8x8 glyph doubled, four tiles.
    Assembled from 6502 source; addresses are in the PRG bank at $C000.
    """
    chr_rom, [rows] = _nes_text_tiles([message])
    code = bytes.fromhex(
        "78 d8 a2ff 9a"            # C000: sei; cld; ldx #$FF; txs
        "a900 8d0020 8d0120"       # C005: lda #0; sta PPUCTRL; sta PPUMASK
        "2c0220 10fb"              # C00D: bit PPUSTATUS; bpl C00D: the first vblank
        "2c0220 10fb"              # C012: bit PPUSTATUS; bpl C012: the second
        "a93f 8d0620 a900 8d0620"  # C017: PPUADDR = $3F00
        "a200 bd80c0 8d0720"       # C021: ldx #0; lda C080,x; sta PPUDATA
        "e8 e004 d0f5"             # C029: inx; cpx #4; bne C023
        "a920 8d0620 a900 8d0620"  # C02E: PPUADDR = $2000
        "a004 a200 8d0720"         # C038: ldy #4; ldx #0; sta PPUDATA (a = 0)
        "ca d0fa 88 d0f5"          # C03F: dex; bne C03C; dey; bne C03A: 1 KiB of tile 0
        "a921 8d0620 a9c0 8d0620"  # C045: PPUADDR = $21C0, row 14
        "a200 bd90c0 8d0720"       # C04F: ldx #0; lda C090,x; sta PPUDATA
        "e8 e040 d0f5"             # C057: inx; cpx #64; bne C051
        "a900 8d0520 8d0520"       # C05C: lda #0; PPUSCROLL = 0, 0
        "8d0020 a90a 8d0120"       # C064: sta PPUCTRL; lda #$0A; sta PPUMASK: background on
        "4c6cc0 40"                # C06C: jmp C06C; C06F: rti (NMI and IRQ)
    )
    prg = bytearray(16384)
    prg[:len(code)] = code
    prg[0x80:0x84] = bytes([0x30, 0x0F, 0x0F, 0x0F])      # C080: white backdrop, black letters
    prg[0x90:0xD0] = rows                                 # C090: rows 14 and 15
    prg[0x3FFA:0x4000] = bytes([0x6F, 0xC0, 0x00, 0xC0, 0x6F, 0xC0])  # NMI, RESET, IRQ
    header = b"NES\x1a" + bytes([1, 1, 0, 0]) + bytes(8)
    return header + bytes(prg) + bytes(chr_rom)


def pce_text_rom() -> bytes:
    """Original headerless 32 KiB HuCard. I on the first pad changes the
    displayed text permanently, so the capture can follow the button release.
    I is the pad's right button (FES's B), as on a real PC Engine pad.
    The HuC6280 runs in bank zero at $E000. All VDC writes use immediate
    ST0 (register), ST1 (low byte) and ST2 (high byte) instructions.
    """
    tiles, (boot, pressed) = _nes_text_tiles(["FES PCE OK", "FES PAD OK"])
    code = bytearray.fromhex(
        "78 d4 d8"                      # SEI, CSH (fast clock), CLD
        "a9ff 5301 a9f8 5302 a2ff 9a"   # TAM: I/O at $0000, RAM at $2000, TXS
        "9c0004 9c0204 9c0304"          # VCE: 256 pixels, palette address 0
        "a9ff 8d0404 a901 8d0504"       # white backdrop ($1FF)
        "9c0404 9c0504"                 # colour 1 black
    )

    def word(value):
        code.extend((0x13, value & 255, 0x23, value >> 8))

    def vdc(register, value):
        code.extend((0x03, register))
        word(value)

    # 256 x 224, 32 x 32 map. The first free tile after the map is 64.
    for reg, value in enumerate((0, 0, 0, 0, 0, 0x0202, 0x041F, 0x0F02, 0x00DF, 3), 5):
        vdc(reg, value)
    vdc(0, 0)
    code.extend(bytes.fromhex(
        "0302 a200 a004"                # select VRAM data, X = 0, Y = 4
        "1340 2300 ca d0f9 88 d0f6"    # write blank tile 64, 4 x 256 times
    ))
    for index in range(1 + max(boot + pressed)):
        # A PCE tile has eight words for planes 0/1 and eight for 2/3.
        for bits in tiles[index * 16:index * 16 + 8]:
            word(bits)
        for _ in range(8):
            word(0)

    def show(rows):
        vdc(0, 13 * 32)
        code.extend((0x03, 2))
        for index in rows:
            word(64 + index)

    show(boot)
    vdc(5, 0x0080)  # enable background
    code.extend(bytes.fromhex(
        "9c0008 a9ff 8d0108 8d0508"    # PSG channel 0, full stereo balance
        "9c0408 a9e0 8d0208 9c0308"    # waveform mode, 3579545 / (224 * 32) Hz
    ))
    for level in (5, 27):
        code.extend((0xA9, level))
        code.extend(bytes.fromhex("8d0608") * 16)  # half a square wave
    code.extend(bytes.fromhex(
        "a99f 8d0408"                   # sound on, full volume
        "a901 8d0010 a903 8d0010"       # pad SEL, then SEL + CLR
        "a901 8d0010 9c0010 ea ea"     # first pad, button nibble, settle
        "ad0010 2901 d0f9"             # wait for active-low button I
    ))
    show(pressed)
    code.extend((0x80, 0xFE))           # BRA to itself
    rom = bytearray(32768)
    rom[:len(code)] = code
    struct.pack_into("<H", rom, 0x1FFE, 0xE000)
    return bytes(rom)


def snes_text_rom(message: str) -> bytes:
    """A 32 KiB LoROM SNES cartridge (NTSC, no RAM, no chip) that shows
    `message` in black 16x16 letters across the middle of a white screen,
    laid out as nes_text_rom lays out its message.

    The program enters native mode with 16-bit X, forces blank, takes BG mode
    0 with BG1's tiles at VRAM 0 and its map at word $0400, writes a white
    backdrop and black colours 1-3, copies the letters' 2bpp tiles, clears the
    map, writes rows 14 and 15, shows BG1 and idles with NMI off. Assembled
    from 65816 source; ROM offset 0 is $8000, tiles at $9000, rows at $A000.
    """
    nes_tiles, [rows] = _nes_text_tiles([message])
    count = 1 + max(rows)
    tiles = bytearray(16 * count)
    for tile in range(count):
        for row in range(8):  # NES plane 0 row: SNES 2bpp row is plane 0 then plane 1
            tiles[16 * tile + 2 * row] = nes_tiles[16 * tile + row]
            tiles[16 * tile + 2 * row + 1] = nes_tiles[16 * tile + 8 + row]
    code = bytes.fromhex(
        "78 18 fb c210 e220"       # 8000: sei; clc; xce: native; rep #$10; sep #$20
        "a2ff1f 9a"                # 8007: ldx #$1FFF; txs
        "a98f 8d0021 9c0042"       # 800B: INIDISP = $8F: forced blank; NMITIMEN = 0
        "9c0521 a904 8d0721"       # 8013: BGMODE = 0; BG1SC = $04: map at word $0400
        "9c0b21"                   # 801B: BG12NBA = 0: tiles at word 0
        "9c0d21 9c0d21 9c0e21 9c0e21"  # 801E: BG1HOFS = BG1VOFS = 0
        "9c2121 a9ff 8d2221 a97f 8d2221"  # 802A: CGADD = 0; colour 0 = $7FFF, white
        "a20600 9c2221 ca d0fa"    # 8037: colours 1-3 = 0, black
        "a980 8d1521 9c1621 9c1721"  # 8040: VMAIN = $80; VMADD = 0
        "a20000 bd0090 8d1821 e8 bd0090 8d1921 e8"  # 804B: the tiles, a word at a time
        + "e0" + struct.pack("<H", len(tiles)).hex() + "d0ed"  # 805C: cpx #size; bne 804E
        "a900 8d1621 a904 8d1721"  # 8061: VMADD = $0400
        "a20004 9c1821 9c1921 ca d0f7"  # 806B: 1 Ki words of tile 0
        "a9c0 8d1621 a905 8d1721"  # 8077: VMADD = $05C0, row 14
        "a20000 bd00a0 8d1821 9c1921 e8 e04000 d0f1"  # 8081: 64 map entries, palette 0
        "a901 8d2c21 a90f 8d0021"  # 8093: TM = BG1; INIDISP = $0F
        "80fe 40"                  # 809D: bra 809D; 809F: rti (NMI, IRQ, BRK, COP)
    )
    if len(tiles) > 0x1000:
        raise ValueError("an SNES text line holds 16 letters")
    rom = bytearray(32768)
    rom[:len(code)] = code
    rom[0x1000:0x1000 + len(tiles)] = tiles
    rom[0x2000:0x2040] = rows
    rom[0x7FC0:0x7FD5] = b"FES TEXT".ljust(21)
    rom[0x7FD5:0x7FDA] = bytes([0x20, 0x00, 0x05, 0x00, 0x01])  # LoROM, ROM only, 32 KiB, no RAM, USA
    for vector in (0x7FE4, 0x7FE6, 0x7FEA, 0x7FEE, 0x7FF4, 0x7FFA, 0x7FFE):
        rom[vector:vector + 2] = struct.pack("<H", 0x809F)
    rom[0x7FFC:0x7FFE] = struct.pack("<H", 0x8000)
    rom[0x7FDC:0x7FE0] = bytes([0xFF, 0xFF, 0x00, 0x00])
    checksum = sum(rom) & 0xFFFF
    struct.pack_into("<HH", rom, 0x7FDC, checksum ^ 0xFFFF, checksum)
    return bytes(rom)


def gba_text_rom(message: str) -> bytes:
    """A 128 KiB GBA cartridge that shows `message` in black 16x16 letters
    across the middle of a white 240x160 screen, laid out as nes_text_rom lays
    out its message (each letter its 8x8 glyph doubled).

    The program sets bitmap mode 3 with BG2 on, copies the 240x160 15-bit
    picture from ROM offset 0x200 into VRAM a word at a time and idles. Its
    header holds no Nintendo logo: the core's open-source BIOS does not check
    one. Assembled from ARM source; ROM offset 0 is 0x08000000.
    """
    if len(message) > 15:
        raise ValueError("a GBA text line holds 15 letters")
    white, black = 0x7FFF, 0x0000
    picture = [[white] * 240 for _ in range(160)]
    left = (240 - 16 * len(message)) // 2
    for i, letter in enumerate(message):
        if letter == " ":
            continue
        glyph = NES_FONT[letter]
        for y in range(16):
            for x in range(16):
                if (glyph[y // 2] >> (7 - x // 2)) & 1:
                    picture[72 + y][left + 16 * i + x] = black
    code = bytes.fromhex("".join(struct.pack("<I", word).hex() for word in (
        0xE3A00301,  # 080000C0: mov r0, #0x04000000
        0xE3A01B01,  # 080000C4: mov r1, #0x400
        0xE3811003,  # 080000C8: orr r1, r1, #3: DISPCNT = mode 3, BG2 on
        0xE1C010B0,  # 080000CC: strh r1, [r0]
        0xE3A00406,  # 080000D0: mov r0, #0x06000000: VRAM
        0xE3A01302,  # 080000D4: mov r1, #0x08000000
        0xE2811C02,  # 080000D8: add r1, r1, #0x200: the picture
        0xE3A02B4B,  # 080000DC: mov r2, #0x12C00: 240 x 160 x 2 bytes
        0xE4913004,  # 080000E0: ldr r3, [r1], #4
        0xE4803004,  # 080000E4: str r3, [r0], #4
        0xE2522004,  # 080000E8: subs r2, r2, #4
        0x1AFFFFFB,  # 080000EC: bne 080000E0
        0xEAFFFFFE,  # 080000F0: b 080000F0
    )))
    rom = bytearray(0x20000)
    rom[0:4] = struct.pack("<I", 0xEA00002E)        # 08000000: b 080000C0
    rom[0xA0:0xAC] = b"FES TEXT".ljust(12, b"\0")   # title
    rom[0xAC:0xB0] = b"FEST"                         # game code
    rom[0xB0:0xB2] = b"00"                           # maker
    rom[0xB2] = 0x96                                 # fixed value
    rom[0xBD] = (-(sum(rom[0xA0:0xBD]) + 0x19)) & 0xFF  # header complement
    rom[0xC0:0xC0 + len(code)] = code
    struct.pack_into("<38400H", rom, 0x200, *[pixel for row in picture for pixel in row])
    return bytes(rom)


NES_PAL_TEXT = "FES NES PAL"
NES_NTSC_TEXT = "FES NES NTSC"


def nes_region_rom(pal: bool = True) -> bytes:
    """An NES 2.0 NROM cartridge whose header names PAL timing (or NTSC with
    pal False). It times one
    frame in CPU cycles and shows NES_PAL_TEXT for a 50 Hz frame (PAL 33,248
    or Dendy 35,464 cycles) or NES_NTSC_TEXT for a 60 Hz one (29,781), laid
    out as nes_text_rom lays out its message.

    The count loop takes 12 cycles (13 when X wraps), so Y, its high byte,
    ends 9 for NTSC, 10 for PAL and 11 for Dendy. Reading PPUSTATUS on the
    cycle the vblank flag rises can miss that frame; a count of 15 or more
    is such a miss and is taken again.
    """
    chr_rom, (ntsc_rows, pal_rows) = _nes_text_tiles([NES_NTSC_TEXT, NES_PAL_TEXT])
    code = bytes.fromhex(
        "78 d8 a2ff 9a"            # C000: sei; cld; ldx #$FF; txs
        "a900 8d0020 8d0120"       # C005: lda #0; sta PPUCTRL; sta PPUMASK
        "2c0220 10fb"              # C00D: bit PPUSTATUS; bpl C00D: a vblank
        "2c0220 10fb"              # C012: bit PPUSTATUS; bpl C012: one frame later
        "a200 a000"                # C017: ldx #0; ldy #0
        "e8 d001 c8"               # C01B: inx; bne C01F; iny
        "2c0220 10f7"              # C01F: bit PPUSTATUS; bpl C01B: the next vblank
        "c00f b0ef"                # C024: cpy #15; bcs C017: a missed flag, again
        "a910 c00a 9002 a950"      # C028: lda #<C110 (NTSC); cpy #10; bcc C030; lda #<C150 (PAL)
        "8500 a9c1 8501"           # C030: the rows' pointer at $00
        "a93f 8d0620 a900 8d0620"  # C036: PPUADDR = $3F00
        "a200 bd00c1 8d0720"       # C040: ldx #0; lda C100,x; sta PPUDATA
        "e8 e004 d0f5"             # C048: inx; cpx #4; bne C042
        "a920 8d0620 a900 8d0620"  # C04D: PPUADDR = $2000
        "a004 a200 8d0720"         # C057: ldy #4; ldx #0; sta PPUDATA (a = 0)
        "ca d0fa 88 d0f5"          # C05E: dex; bne C05B; dey; bne C059: 1 KiB of tile 0
        "a921 8d0620 a9c0 8d0620"  # C064: PPUADDR = $21C0, row 14
        "a000 b100 8d0720"         # C06E: ldy #0; lda ($00),y; sta PPUDATA
        "c8 c040 d0f6"             # C075: iny; cpy #64; bne C070
        "a900 8d0520 8d0520"       # C07A: lda #0; PPUSCROLL = 0, 0
        "8d0020 a90a 8d0120"       # C082: sta PPUCTRL; lda #$0A; sta PPUMASK: background on
        "4c8ac0 40"                # C08A: jmp C08A; C08D: rti (NMI and IRQ)
    )
    prg = bytearray(16384)
    prg[:len(code)] = code
    prg[0x100:0x104] = bytes([0x30, 0x0F, 0x0F, 0x0F])    # C100: white backdrop, black letters
    prg[0x110:0x150] = ntsc_rows                          # C110
    prg[0x150:0x190] = pal_rows                           # C150
    prg[0x3FFA:0x4000] = bytes([0x8D, 0xC0, 0x00, 0xC0, 0x8D, 0xC0])  # NMI, RESET, IRQ
    # NES 2.0 (byte 7 bits 2-3 = 2), no PRG or CHR RAM, timing 1 (PAL) or 0 (NTSC).
    header = b"NES\x1a" + bytes([1, 1, 0, 0x08, 0, 0, 0, 0, 1 if pal else 0, 0, 0, 0])
    return header + bytes(prg) + bytes(chr_rom)


NES_DATA_GOOD_TEXT = "FES DATA GOOD"
NES_DATA_BAD_TEXT = "FES DATA BAD"


def nes_data_rom(seconds: int = 30) -> bytes:
    """An iNES UNROM cartridge (128 KiB PRG, CHR RAM, NTSC) that leaves most
    of its ROM unread for `seconds`, then compares seven of its eight banks
    with the pattern they were made with. It shows NES_DATA_GOOD_TEXT, or
    NES_DATA_BAD_TEXT over the number of wrong bytes in binary (16 tiles,
    black for a 1), laid out as nes_text_rom lays out its message.

    The core keeps the cartridge in SDRAM, whose rows fade unless they are
    refreshed or read. The wait runs from a few bytes of the fixed bank and
    draws tile 0 only, so a core that never refreshes shows it here. The text
    cartridge and the test suite did not: they read their whole program at once.
    """
    if not 1 <= seconds <= 1000:
        raise ValueError("the wait is 1 to 1000 seconds")
    tiles, (good, bad) = _nes_text_tiles([NES_DATA_GOOD_TEXT, NES_DATA_BAD_TEXT])
    black = 1 + 4 * len(set(NES_DATA_GOOD_TEXT + NES_DATA_BAD_TEXT) - {" "})
    tiles[16 * black:16 * black + 8] = bytes([0xFF]) * 8
    code = bytes.fromhex(
        "78 d8 a2ff 9a"                 # C000: sei; cld; ldx #$FF; txs
        "a900 8d0020 8d0120"            # C005: lda #0; sta PPUCTRL; sta PPUMASK
        "2c0220 10fb"                   # C00D: bit PPUSTATUS; bpl C00D: the first vblank
        "2c0220 10fb"                   # C012: bit PPUSTATUS; bpl C012: the second
        "a93f 8d0620 a900 8d0620"       # C017: PPUADDR = $3F00
        "a200 bd00c2 8d0720"            # C021: ldx #0; lda C200,x; sta PPUDATA
        "e8 e004 d0f5"                  # C029: inx; cpx #4; bne C023
        "a900 8d0620 8d0620"            # C02E: PPUADDR = $0000
        "8500 a9c4 8501"                # C036: the letters' pointer at $00: C400
        "a203 a000"                     # C03C: ldx #3: three pages; ldy #0
        "b100 8d0720 c8 d0f8"           # C040: lda ($00),y; sta PPUDATA; iny; bne C040
        "e601 ca d0f3"                  # C048: inc $01; dex; bne C040
        "a920 8d0620 a900 8d0620"       # C04D: PPUADDR = $2000
        "a004 a200 8d0720"              # C057: ldy #4; ldx #0; sta PPUDATA (a = 0)
        "ca d0fa 88 d0f7"               # C05E: dex; bne C05B; dey; bne C05B: 1 KiB of tile 0
        "8d0520 8d0520"                 # C064: PPUSCROLL = 0, 0
        "a90a 8d0120"                   # C06A: lda #$0A; sta PPUMASK: a blank picture, drawn
        "ae04c2 ac05c2"                 # C06F: ldx C204; ldy C205: the frames to wait
        "2c0220 10fb"                   # C075: bit PPUSTATUS; bpl C075
        "ca d0f8 88 d0f5"               # C07A: dex; bne C075; dey; bne C075
        "a900 8504 8505 a200"           # C080: the count of wrong bytes at $04; ldx #0: the bank
        "8a 9d08c2"                     # C088: txa; sta C208,x: bank x at $8000
        "a900 8500 a980 8501"           # C08C: the pointer at $00: 8000
        "a501 5d10c2 8503 a000"         # C094: the page's value: its number eor C210,x; ldy #0
        "98 4503 d100 d012"             # C09D: tya; eor $03; cmp ($00),y; bne C0B6
        "c8 d0f6"                       # C0A4: iny; bne C09D
        "e601 a501 c9c0 d0e5"           # C0A7: inc $01; lda $01; cmp #$C0; bne C094
        "e8 e007 d0d4 f00c"             # C0AF: inx; cpx #7; bne C088; beq C0C2
        "e604 d0ea e605 d0e6"           # C0B6: inc $04; bne C0A4; inc $05; bne C0A4
        "c605 d0e2"                     # C0BE: dec $05; bne C0A4: the high byte stays at 255
        "2c0220 10fb"                   # C0C2: bit PPUSTATUS; bpl C0C2
        "a900 8d0120"                   # C0C7: lda #0; sta PPUMASK
        "a920 8500 a9c2 8501"           # C0CC: the good message's rows: C220
        "a504 0505 f021"                # C0D4: lda $04; ora $05; beq C0FB
        "a960 8500"                     # C0DA: the bad message's rows: C260
        "a922 8d0620 a948 8d0620"       # C0DE: PPUADDR = $2248, row 18
        "a210 0604 2605"                # C0E8: ldx #16; asl $04; rol $05: the count, high bit first
        "a900 9003 ad06c2"              # C0EE: lda #0; bcc C0F5; lda C206: a black tile for a 1
        "8d0720 ca d0ef"                # C0F5: sta PPUDATA; dex; bne C0EA
        "a921 8d0620 a9c0 8d0620"       # C0FB: PPUADDR = $21C0, row 14
        "a000 b100 8d0720"              # C105: ldy #0; lda ($00),y; sta PPUDATA
        "c8 c040 d0f6"                  # C10C: iny; cpy #64; bne C107
        "a900 8d0520 8d0520"            # C111: lda #0; PPUSCROLL = 0, 0
        "a90a 8d0120"                   # C119: lda #$0A; sta PPUMASK
        "4c1ec1 40"                     # C11E: jmp C11E; rti (NMI and IRQ)
    )
    salts = bytes([0x00, 0xFF, 0x55, 0xAA, 0x33, 0xCC, 0x0F])
    prg = bytearray(16384)
    prg[:len(code)] = code
    prg[0x200:0x204] = bytes([0x30, 0x0F, 0x0F, 0x0F])    # C200: white backdrop, black letters
    wait = 60 * seconds - 1
    prg[0x204:0x206] = bytes([(wait + 1) & 0xFF, (wait >> 8) + 1])  # C204: X and Y of the wait
    prg[0x206] = black                                    # C206
    prg[0x208:0x210] = bytes(range(8))                    # C208: UNROM wants the ROM to agree with a bank write
    prg[0x210:0x217] = salts                              # C210
    prg[0x220:0x260] = good                               # C220
    prg[0x260:0x2A0] = bad                                # C260
    prg[0x400:0x700] = tiles[:0x300]                      # C400
    prg[0x3FFA:0x4000] = bytes([0x21, 0xC1, 0x00, 0xC0, 0x21, 0xC1])  # NMI, RESET, IRQ
    banks = b"".join(bytes(low ^ page ^ salt for page in range(0x80, 0xC0) for low in range(256)) for salt in salts)
    header = b"NES\x1a" + bytes([8, 0, 0x20, 0]) + bytes(8)
    return header + banks + bytes(prg)


MEGADRIVE_NTSC_TEXT = "SEGA NTSC PASS"
MEGADRIVE_PAL_TEXT = "SEGA PAL PASS"
MEGADRIVE_FAIL_TEXT = "SEGA FAIL"


def megadrive_data_rom(pal: bool = False, size: int = 1 << 20) -> bytes:
    """A Mega Drive cartridge that checks every word of its own data and then
    shows one of the texts above, laid out as nes_text_rom lays out its
    message. A game still looks right on a core that takes a few SDRAM words
    too early; here a single wrong bit in 3 million words read shows.

    The data starts at $10000: word i of 64 KiB block b is b * $3D29 + $1234 +
    i * step, with one of four steps. Twice over, the 68000 reads each block,
    one DMA copies it to VRAM and 1,024 DMAs of 32 words to CRAM, and every
    word is compared (in CRAM the nine bits it keeps). The screen is black
    meanwhile, about 15 s. The header names the region, the text the one that
    the console reports. Assembled from 68000 source.
    """
    nes_tiles, rows = _nes_text_tiles([MEGADRIVE_FAIL_TEXT, MEGADRIVE_NTSC_TEXT, MEGADRIVE_PAL_TEXT])
    # An NES tile's plane 0 row as eight 4-bit pixels, colour 1 on 0; tile 0 stays blank.
    tiles = b"".join(bytes((line >> (7 - x) & 1) << 4 | line >> (6 - x) & 1 for x in range(0, 8, 2))
                     for tile in range(1, 1 + max(map(max, rows))) for line in nes_tiles[16 * tile:16 * tile + 8])
    code = bytes.fromhex(
        "46fc2700 41f900c00004 43f900c00000"  # 0200: move #$2700,sr; lea $C00004,a0; lea $C00000,a1: VDP control, data
        "700f c03900a10001 6708"           # 0210: moveq #15,d0; and.b $A10001,d0; beq 0222: no TMSS
        "23f8010000a14000"                 # 021A: move.l $100,$A14000: "SEGA"
        "45fa014a 7012 309a 51c8fffc"      # 0222: lea 036E,a2; moveq #18,d0; move (a2)+,(a0); dbra d0,0228: registers
        "7c00 20bcc07e0000 3286"           # 022E: moveq #0,d6: no wrong bits yet; colour 63, the backdrop: black
        "7e01 45f900010000"                # 0238: moveq #1,d7; 023A: lea $10000,a2: a pass
        "2a0a 4845 7803 c845 d844 383b4072"  # 0240: a block: d5 = a2 >> 16; d4 = steps[d5 & 3]
        "cafc3d29 06451234"                # 024E: mulu #$3D29,d5; add #$1234,d5: its first word
        "264a 3605 303c7fff"               # 0256: move.l a2,a3; move d5,d3; move #32767,d0
        "321b b741 8c41 d644 51c8fff6"     # 025E: d6 |= (a3)+ ^ d3; d3 += d4; dbra d0,025E: the 68000 reads it
        "264a 223c93009480 287c40000080 614c"  # 026A: a DMA of 32,768 words to VRAM 0
        "20bc00000000 3605 74ff 303c7fff 6166"  # 027A: VRAM from 0 on, compared
        "3605 343c0eee 287cc0000080"       # 028A: move d5,d3; move #$0EEE,d2: CRAM's bits; a4: a DMA to CRAM 0
        "223c93209400 6128"                # 0296: a DMA of 32 words
        "7020 2080 701f 614a"              # 029E: CRAM from 0 on, compared
        "47eb0040 300b 66e8"               # 02A6: lea 64(a3),a3; move a3,d0; bne 0296
        + "244b b5fc" + struct.pack(">I", size).hex() + "6688"  # 02AE: move.l a3,a2; cmpa.l #size,a2; bne 0240
        + "51cfff80 6042"                  # 02B8: dbra d7,023A; bra 0300
        "9e37 7fff 5555 0001"              # 02BE: the steps
        "2081 200b e288"                   # 02C6: a DMA from a3: d1 its length registers, a4 its command
        "323c9500 1200 3081 e088"          # 02CC: registers 21 to 23: the source, in words
        "323c9600 1200 3081 e088"
        "323c9700 1200 3081"
        "2f0c 309f 309f 4e75"              # 02E8: move.l a4,-(sp); move (sp)+,(a0) twice, from RAM as Sega asks; rts
        "3211 b741 c242 8c41 d644 51c8fff4 4e75"  # 02F0: d6 |= ((a1) ^ d3) & d2; d3 += d4; dbra d0,02F0; rts
        "7200 20bc40000000 303c3fff 2281 51c8fffc"  # 0300: clear VRAM
        "20bc40000010 2281"                # 0312: VSRAM: no scrolling
        "20bcc0000000 22bc0eee0000"        # 031A: CRAM: white, black
        "20bc40200000 45fa0252"            # 0326: VRAM $20, tile 1; lea 0580,a2
        + "303c" + struct.pack(">H", len(tiles) // 2 - 1).hex() + "329a 51c8fffc"  # 0330: the letters
        + "45fa00c4 4a46 6612"             # 033A: lea 0400,a2; tst d6; bne 0354: wrong bits
        "45ea0080 0839000600a10001 6704 45ea0080"  # 0342: the NTSC text, or PAL's when bit 6 of $A10001 is set
        "20bc43800003 703f 329a 51c8fffc"  # 0354: 64 map entries: rows 14 and 15 of plane A, at $C000
        "30bc8700 20bc8c008144 60fe"       # 0362: backdrop colour 0; 32 columns, screen on; 036C: bra 036C
        # 036E: H40, screen off, DMA on, planes $C000 and $E000 of 32x32, sprites $F000, backdrop 63, scroll table $FC00
        "8004 8114 8230 8300 8407 8578 8600 873f 8800 8900 8aff 8b00 8c81 8d3f 8e00 8f02 9000 9100 9200"
    )
    rom = bytearray(size)
    rom[:0x100] = struct.pack(">64I", 0xFFFE00, 0x200, *[0x36C] * 62)  # stack, entry, every exception
    rom[0x100:0x200] = b" " * 256
    for at, field in ((0x100, b"SEGA MEGA DRIVE (C)FES  2026.DEC"), (0x120, b"FES DATA CHECK"), (0x150, b"FES DATA CHECK"),
                      (0x180, b"GM 00000000-00"), (0x190, b"J"), (0x1F0, b"E" if pal else b"U"),
                      (0x1A0, struct.pack(">4I", 0, size - 1, 0xFF0000, 0xFFFFFF)),
                      (0x200, code), (0x400, struct.pack(">192H", *b"".join(rows))), (0x580, tiles)):
        rom[at:at + len(field)] = field
    for block in range(1, size >> 16):
        step = (0x9E37, 0x7FFF, 0x5555, 0x0001)[block & 3]
        struct.pack_into(">32768H", rom, block << 16,
                         *[(block * 0x3D29 + 0x1234 + i * step) & 0xFFFF for i in range(32768)])
    struct.pack_into(">H", rom, 0x18E, sum(struct.unpack_from(f">{(size - 0x200) // 2}H", rom, 0x200)) & 0xFFFF)
    return bytes(rom)


# Real NES software: Damian Yerrick's port of Artemio Urbina's 240p Test
# Suite (GPL-2.0-or-later), an UNROM cartridge with CHR RAM. Fetched from its
# release at test time and checked against the pinned digest; not committed.
NES_240P_URL = "https://github.com/pinobatch/240p-test-mini/releases/download/v0.23/240pee.nes"
NES_240P_SHA256 = "04f01d7372f66ea2befe325b9bd655a9fcc395a31fa46d9466286bb8f9d2e62e"


def nes_240p_suite() -> bytes:
    with urllib.request.urlopen(NES_240P_URL, timeout=60) as response:
        data = response.read(1 << 20)
    if hashlib.sha256(data).hexdigest() != NES_240P_SHA256:
        raise ValueError("240pee.nes does not match its pinned digest")
    return data


def pc386_freedos() -> bytes:
    """pc386's FreeDOS boot disk, built by build_pc386_freedos_image.py from
    its pinned sources (the kernel, FreeCOM and AUTOEXEC.BAT's VER), with
    FESBEEP.COM and FESMOUSE.COM added in C:\\ at the builder's fixed file time."""
    subprocess.run([sys.executable, "scripts/build_pc386_freedos_image.py", "--profile", "boot", "--download"],
                   cwd=CORE_MISTEROSS, check=True, capture_output=True, timeout=1800)
    with tempfile.TemporaryDirectory() as tmp:
        disk = Path(tmp) / "freedos.img"
        shutil.copyfile(CORE_MISTEROSS / "build/sim/fes-pc386/freedos.img", disk)
        for name, program in (("FESBEEP.COM", fesbeep_com()), ("FESMOUSE.COM", fesmouse_com())):
            (Path(tmp) / name).write_bytes(program)
            # The FAT16 partition starts at cylinder 0, head 1: sector 63.
            subprocess.run(["mcopy", "-i", f"{disk}@@{63 * 512}", str(Path(tmp) / name), "::" + name],
                           check=True, capture_output=True, timeout=60,
                           env={"MTOOLS_SKIP_CHECK": "1", "MTOOLSRC": "/dev/null", "PATH": "/usr/bin:/bin",
                                "SOURCE_DATE_EPOCH": "1793016000", "TZ": "UTC"})
        return disk.read_bytes()


# Seconds between key taps.  A core whose ROM takes longer over a key (the
# 1 KiB ZX81 redraws a collapsed display) sets a longer key_gap.
KEY_GAP = 0.15

FIXTURES = {
    "zx81-fes-tape-ok.p": lambda: zx81_p("FES TAPE OK"),
    "zx80-fes-tape-ok.o": lambda: zx80_o("FES TAPE OK"),
    "spectrum-fes-tape-ok.tap": lambda: spectrum_tap("FES TAPE OK"),
    "spectrum-fes-tape-pulses.pzx": lambda: spectrum_pzx("FES TAPE PULSES OK"),
    "spectrum-fes-tape-blocks.tzx": lambda: spectrum_tzx("FES TAPE BLOCKS OK"),
    "spectrum-fes-snapshot-48.sna": lambda: spectrum_sna48("FES SNAPSHOT OK"),
    "spectrum-fes-snapshot-128.z80": lambda: spectrum_z80("128", "FES PAGED SNAPSHOT OK"),
    "spectrum-fes-snapshot-plus3.z80": lambda: spectrum_z80("plus3", "FES PLUS SNAPSHOT OK"),
    "c64-fes-blank.d64": c64_blank_d64,
    "c64-fes-play.tap": c64_tap,
    "c64-fes-program.d64": c64_program_d64,
    "atari-st-fes-blank.st": atari_st_blank,
    "plus3-fes-blank.dsk": plus3_blank_dsk,
    "trdos-fes-blank.trd": trdos_blank_trd,
    "pc386-freedos.img": pc386_freedos,
    "nes-fes-text.nes": lambda: nes_text_rom("FES NES OK"),
    "nes-fes-ntsc-timed.nes": lambda: nes_region_rom(pal=False),
    "nes-fes-pal.nes": nes_region_rom,
    "nes-fes-data.nes": nes_data_rom,
    "nes-240p-suite.nes": nes_240p_suite,
    "pce-fes-text.pce": pce_text_rom,
    "snes-fes-text.sfc": lambda: snes_text_rom("FES SNES OK"),
    "gba-fes-text.gba": lambda: gba_text_rom("FES GBA OK"),
    "megadrive-fes-data.md": megadrive_data_rom,
    "megadrive-fes-data-pal.md": lambda: megadrive_data_rom(pal=True),
}


# ---------------------------------------------------------------- spec

def load_spec(path: Path = SPEC) -> dict:
    spec = json.loads(path.read_text())
    if spec.get("format") != 1 or not isinstance(spec.get("cores"), dict):
        raise ValueError("unsupported conformance spec")
    for core, entry in spec["cores"].items():
        gap = entry.get("key_gap", KEY_GAP)
        if isinstance(gap, bool) or not isinstance(gap, (int, float)) or not KEY_GAP <= gap <= 2:
            raise ValueError(f"{core}: key_gap is seconds between key taps, {KEY_GAP} to 2")
        blank = entry.get("no_media_video")
        if blank is not None and (not isinstance(blank, str) or len(blank) < 20):
            raise ValueError(f"{core}: no_media_video is the stated reason the core shows no picture without media")
        for interface, reason in (entry.get("not_applicable") or {}).items():
            if not interface.startswith(COVERED_PREFIXES) or not isinstance(reason, str) or len(reason) < 20:
                raise ValueError(f"{core}: not_applicable needs a covered interface and a stated reason")
        names = set()
        tapes_read = False
        for index, step in enumerate(entry["steps"]):
            name = step.get("name")
            if "requires_interface" in step:
                required = step["requires_interface"]
                if not isinstance(required, str) or not required.startswith(COVERED_PREFIXES) or required not in step.get("covers", []):
                    raise ValueError(f"{core}: requires_interface must name an interface the step covers")
            if name:
                if name in names:
                    raise ValueError(f"{core}: step {name} repeated")
                names.add(name)
            elif "expect" in step:
                raise ValueError(f"{core}: a step with an expectation needs a name")
            actions = [k for k in ("keys", "pad", "axis", "mouse", "media", "cli", "api") if k in step]
            if len(actions) != 1:
                raise ValueError(f"{core}: each step does exactly one of keys, pad, axis, mouse, media, cli or api")
            if "api" in step and not (isinstance(step["api"], str) and step["api"].startswith("/api/v1/")):
                raise ValueError(f"{core}: an api step names one /api/v1/ path")
            if "put" in step and ("api" not in step or not isinstance(step["put"], dict)):
                raise ValueError(f"{core}: put is the JSON body of an api step")
            # A text: token may name a run variable ({stamp}); check it spelled
            # with a digit in each variable's place.
            for token in expand_keys([re.sub(r"\{[a-z_]+\}", "0", t) for t in step.get("keys", [])]):
                key_tap(token)
            if set(step.get("pad", [])) - set(PAD_BUTTONS):
                raise ValueError(f"{core}: unknown pad button in {name}")
            if "axis" in step:
                axis = step["axis"]
                if (not isinstance(axis, list) or len(axis) != 3 or type(axis[0]) is not int
                        or axis[0] not in (0, 1) or not isinstance(axis[1], str) or axis[1] not in PAD_AXES
                        or type(axis[2]) is not int or not -32768 <= axis[2] <= 32767):
                    raise ValueError(f"{core}: axis needs [player, axis name, signed 16-bit value]")
            if "bind" in step and "cli" not in step and "api" not in step:
                raise ValueError(f"{core}: only a cli or api step binds values")
            media = step.get("media")
            if media and len(media) > 1 and media[1] not in FIXTURES:
                raise ValueError(f"{core}: unknown fixture {media[1]}")
            for arg in step.get("cli", []):
                if arg.startswith("fixture:") and arg[len("fixture:"):] not in FIXTURES:
                    raise ValueError(f"{core}: unknown fixture {arg}")
            expect = step.get("expect", {})
            if set(expect) - {"idle_max", "change", "capture", "pong_paddle", "ocr", "audio", "units", "shelf_kept", "saved_tape",
                               "saved_tapes_now", "boot_screen"}:
                raise ValueError(f"{core}: unknown expectation in {name}")
            if "capture" in expect and expect["capture"] is not True:
                raise ValueError(f"{core}: capture expectation must be true")
            if "pong_paddle" in expect:
                player = expect["pong_paddle"]
                previous = entry["steps"][index - 1] if index else {}
                before_axis, after_axis = previous.get("axis"), step.get("axis")
                if (core != "mister.pong" or type(player) is not int or player not in (1, 2)
                        or not isinstance(before_axis, list) or not isinstance(after_axis, list)
                        or len(before_axis) != 3 or len(after_axis) != 3
                        or before_axis[:2] != [player - 1, "left-y"] or after_axis[:2] != before_axis[:2]
                        or type(before_axis[2]) is not int or before_axis[2] >= 0
                        or type(after_axis[2]) is not int or after_axis[2] <= 0
                        or previous.get("expect", {}).get("capture") is not True or expect.get("capture") is not True):
                    raise ValueError(f"{core}: pong_paddle needs captured low/high left-y steps for that player")
            if "boot_screen" in expect and (expect["boot_screen"] is not True
                                            or core not in de25_boot_screen.CHECKS):
                raise ValueError(f"{core}: boot_screen is true, for a core de25_boot_screen.py knows")
            audio = expect.get("audio")
            if audio is not None and (set(audio) - {"tone_hz", "tolerance", "min_rms", "required"}
                                      or "min_rms" not in audio or audio.get("required", True) is not True):
                raise ValueError(f"{core}: audio expectation in {name} needs min_rms, "
                                 "and only tone_hz/tolerance/required besides")
            if {"saved_tape", "saved_tapes_now"} & set(expect) and "api" not in step:
                raise ValueError(f"{core}: saved_tape and saved_tapes_now read a tape list from an api step")
            if expect.get("saved_tapes_now"):
                tapes_read = True
            if "saved_tape" in expect and not tapes_read:
                raise ValueError(f"{core}: saved_tape needs an earlier saved_tapes_now step")
            if set(expect) & {"change", "capture", "pong_paddle", "ocr", "audio", "units", "shelf_kept", "saved_tape", "saved_tapes_now",
                              "boot_screen"} and not name:
                raise ValueError(f"{core}: unnamed step with an expectation")
    return spec


def reply_field(value: object, field: str) -> str:
    """A field of an API reply as text; "games.0.id" reaches into lists and objects.  Missing is ""."""
    for part in field.split("."):
        if isinstance(value, list) and part.isdigit() and int(part) < len(value):
            value = value[int(part)]
        elif isinstance(value, dict):
            value = value.get(part, "")
        else:
            return ""
    return str(value)


def package_interfaces(package: Path) -> list[str]:
    with tarfile.open(package, "r:*") as archive:
        member = archive.extractfile("manifest.toml")
        if member is None:
            raise ValueError("package manifest missing")
        manifest = tomllib.loads(member.read().decode())
    return [i["id"] for i in manifest.get("interfaces", [])]


def applicable_steps(steps: list[dict], interfaces: list[str]) -> list[dict]:
    """Only exercise an extension on a package that declares it."""
    return [s for s in steps if "requires_interface" not in s or s["requires_interface"] in interfaces]


def pending_interfaces(steps: list[dict], interfaces: list[str], not_applicable: dict | None = None) -> list[str]:
    covered = {c for step in steps for c in step.get("covers", [])} | set(not_applicable or {})
    return sorted(i for i in interfaces if i.startswith(COVERED_PREFIXES) and i not in covered)


# ---------------------------------------------------------------- frames

PNG_MAGIC = b"\x89PNG\r\n\x1a\n"
RESIZED_GRID = (64, 48)


def png_dimensions(path: Path) -> tuple[int, int] | None:
    """Return (width, height) from a PNG IHDR header, or None if unavailable."""
    try:
        with path.open("rb") as f:
            hdr = f.read(24)
    except OSError:
        return None
    if len(hdr) < 24 or hdr[:8] != PNG_MAGIC or hdr[12:16] != b"IHDR":
        return None
    width, height = struct.unpack(">II", hdr[16:24])
    return (width, height) if width > 0 and height > 0 else None


def grab(video: str, dest: Path) -> bool:
    if video.startswith(("http://", "https://")):
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        tmp = dest.with_suffix(dest.suffix + ".tmp")
        for _ in range(6):
            try:
                with opener.open(urllib.request.Request(video), timeout=15) as resp:
                    data = resp.read(16 * 1024 * 1024)
                if len(data) > 100 and data[:8] == PNG_MAGIC:
                    tmp.write_bytes(data)
                    tmp.replace(dest)
                    return True
            except (urllib.error.URLError, TimeoutError, OSError):
                pass
            time.sleep(1.5)
        try:
            tmp.unlink(missing_ok=True)
        except OSError:
            pass
        return False
    for attempt in range(6):
        cmd = ["timeout", "-k", "5", "25", "ffmpeg", "-nostdin", "-loglevel", "error", "-y", "-f", "v4l2"]
        cmd += ["-input_format", "mjpeg"] if attempt % 2 else []
        cmd += ["-i", video, "-vf", "select=gte(n\\,15)", "-frames:v", "1", str(dest)]
        if subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True).returncode == 0 and dest.exists() and dest.stat().st_size > 2000:
            return True
        time.sleep(1.5)
    return False


def rgb(path: Path, grid: tuple[int, int] | None = None) -> bytes:
    """The frame's pixels, or the mean colour of each cell of a `grid` (columns, rows) laid over it."""
    scale = ["-vf", f"scale={grid[0]}:{grid[1]}:flags=area"] if grid else []
    return subprocess.run(["ffmpeg", "-nostdin", "-loglevel", "error", "-i", str(path), *scale, "-f", "rawvideo",
                           "-pix_fmt", "rgb24", "-"], stdin=subprocess.DEVNULL, capture_output=True).stdout


def frame_delta(a: bytes, b: bytes, threshold: int = 96) -> float | None:
    """Fraction of sampled pixels whose RGB moved by more than `threshold` in total."""
    if not a or len(a) != len(b):
        return None
    n = d = 0
    for i in range(0, len(a) - 2, 12):
        n += 1
        d += abs(a[i] - b[i]) + abs(a[i + 1] - b[i + 1]) + abs(a[i + 2] - b[i + 2]) > threshold
    return d / n


def picture_change(before: Path, after: Path) -> tuple[float | None, str]:
    """frame_delta of two captures, and a note when their sizes differ.

    A core may change its display mode between them, and a network capture then
    changes size.  Such a pair is compared cell by cell on one coarse grid, so
    the picture has to change: the same picture at another size gives 0.
    """
    old, new = png_dimensions(before), png_dimensions(after)
    if old == new or old is None or new is None:
        return frame_delta(rgb(before), rgb(after)), ""
    note = f" ({old[0]}x{old[1]} to {new[0]}x{new[1]})"
    return frame_delta(rgb(before, RESIZED_GRID), rgb(after, RESIZED_GRID)), note


def pong_paddle_change(before: Path, after: Path, player: int) -> tuple[bool, str]:
    """Find a tall paddle moving down on its own side of two raw Pong frames."""
    size = png_dimensions(before)
    if not size or size != png_dimensions(after) or player not in (1, 2):
        return False, "paddle frames missing, resized or invalid player"
    width, height = size
    old, new = rgb(before), rgb(after)
    if len(old) != width * height * 3 or len(new) != len(old):
        return False, "paddle frame pixels could not be decoded"
    x0, x1 = ((0.08, 0.35) if player == 1 else (0.65, 0.92))
    minimum = max(5, round(height * 0.035))

    def spans(bits):
        result, start = [], None
        for y, bit in enumerate([*bits, False]):
            if bit and start is None:
                start = y
            elif not bit and start is not None:
                if y - start >= minimum:
                    result.append((start, y - 1))
                start = None
        return result

    matches = []
    for x in range(round(width * x0), round(width * x1)):
        old_only, new_only = [], []
        for y in range(height):
            i = (y * width + x) * 3
            a, b = sum(old[i:i + 3]), sum(new[i:i + 3])
            old_only.append(a > 384 and b < 192)
            new_only.append(b > 384 and a < 192)
        for start, end in spans(old_only):
            for dest, last in spans(new_only):
                if (dest + last - start - end) / 2 >= height * 0.25:
                    matches.append((x, (start, end), (dest, last)))
    for a, b in zip(matches, matches[1:]):
        if b[0] == a[0] + 1 and a[1:] == b[1:]:
            return True, f"player {player} paddle x={a[0]}..{b[0]} y={a[1]} to {a[2]} ({width}x{height})"
    return False, f"player {player} paddle movement not found ({width}x{height})"


def normalise(text: str) -> str:
    return "".join(ch for ch in text.upper() if ch.isalnum())


def text_rows(raw: bytes, width: int, min_edges: int = 6, pad: int | None = None) -> list[tuple[int, int]]:
    """Bands of scanlines that carry text, found by colour edges along each line.

    Borders and plain fields give a handful of edges per line; a line through
    characters gives many.  Bands are padded and clipped to the frame.
    """
    if width <= 0 or len(raw) < 3 * width:
        return []
    height = len(raw) // (3 * width)
    small = height < 500
    step = 3 if small else 6
    min_height = 5 if small else 8
    if pad is None:
        pad = 0 if small else 4
    inked = []
    for y in range(height):
        row = raw[y * width * 3:(y + 1) * width * 3]
        edges = 0
        for x in range(step, width * 3 - 2, step):
            edges += (
                abs(row[x] - row[x - step])
                + abs(row[x + 1] - row[x - step + 1])
                + abs(row[x + 2] - row[x - step + 2])
                > 96
            )
        inked.append(edges >= min_edges)
    runs, start = [], None
    for y, ink in enumerate(inked + [False]):
        if ink and start is None:
            start = y
        elif not ink and start is not None:
            if y - start >= min_height:
                runs.append((start, y))
            start = None
    if not runs:
        return []
    # Rows with no gap between them (a reverse-video line above a text line)
    # merge into one run: cut runs taller than 1.5 rows into row-sized pieces.
    row = sorted(b - a for a, b in runs)[len(runs) // 2]
    bands = []
    for a, b in runs:
        pieces = max(1, round((b - a) / row)) if b - a > 1.5 * row else 1
        for k in range(pieces):
            top, bottom = a + (b - a) * k // pieces, a + (b - a) * (k + 1) // pieces
            bands.append((max(0, top - pad), min(height, bottom + pad)))
    return bands


def tesseract(png: Path, psm: int) -> str:
    return subprocess.run(["tesseract", str(png), "-", "--psm", str(psm)], capture_output=True, text=True).stdout


def _ffmpeg_filter(src: Path, dest: Path, filt: str) -> None:
    subprocess.run(
        ["ffmpeg", "-nostdin", "-loglevel", "error", "-y", "-i", str(src), "-vf", filt, str(dest)],
        stdin=subprocess.DEVNULL,
        capture_output=True,
    )


def ocr(path: Path) -> str:
    """Every reading of the frame, joined: the whole frame as captured,
    inverted and scaled as appropriate for its resolution, then each text row
    on its own.  Tesseract misreads blocky machine fonts in a full-screen
    layout (a reverse-video line can swallow the line below it) but reads them
    reliably one row at a time."""
    work = path.with_suffix(".ocr")
    work.mkdir(exist_ok=True)
    texts = []
    dims = png_dimensions(path)
    small = dims is not None and dims[1] < 500
    if small:
        scale = 4 if dims[1] < 360 else 2
        filters = [
            "format=gray",
            "format=gray,negate",
            "scale=iw*2:ih*2:flags=neighbor,format=gray",
            "scale=iw*2:ih*2:flags=neighbor,format=gray,negate",
            f"scale=iw*{scale}:ih*{scale}:flags=neighbor,format=gray,normalize",
            f"scale=iw*{scale}:ih*{scale}:flags=neighbor,format=gray,normalize,negate",
        ]
        if dims[0] > 2 * dims[1]:
            # Double-width pixels (SNES, 512x224) flatten the letters until K
            # reads as F: also read the frame at its displayed height.
            filters += [
                "scale=iw:ih*2:flags=neighbor,format=gray",
                "scale=iw:ih*2:flags=neighbor,format=gray,negate",
            ]
    else:
        filters = ["format=gray", "format=gray,negate", "format=gray,scale=iw/2:-1:flags=area"]
    for n, filt in enumerate(filters):
        png = work / f"frame-{n}.png"
        _ffmpeg_filter(path, png, filt)
        texts.append(tesseract(png, 6))
    raw = rgb(path)
    width = dims[0] if dims is not None else (1920 if len(raw) >= 1920 * 1080 * 3 else 1280)
    for top, bottom in text_rows(raw, width):
        crop = f"crop=iw:{bottom - top}:0:{top}"
        if not small:
            png = work / f"row-{top:04d}.png"
            _ffmpeg_filter(path, png, f"{crop},format=gray")
            texts.append(tesseract(png, 7))
            continue
        row_filters = (
            f"{crop},format=gray,normalize,scale=iw*{scale}:ih*{scale}:flags=bicubic,eq=contrast=2,pad=iw+32:ih+32:16:16:white",
            f"{crop},format=gray,normalize,negate,scale=iw*{scale}:ih*{scale}:flags=bicubic,eq=contrast=2,pad=iw+32:ih+32:16:16:white",
        )
        for k, filt in enumerate(row_filters):
            png = work / f"row-{top:04d}-{k}.png"
            _ffmpeg_filter(path, png, filt)
            texts.append(tesseract(png, 7))
    return "\n".join(texts)


def audio_windows(path: Path, window: int = 4800) -> list[tuple[float, float | None]]:
    """(rms, frequency) per 100 ms window of a 48 kHz stereo s16 WAV.

    The frequency is from zero crossings of the mono mix about its mean; it
    is None for windows too quiet to measure.
    """
    with wave.open(str(path), "rb") as f:
        if (f.getnchannels(), f.getsampwidth()) != (2, 2):
            raise ValueError("expected 16-bit stereo audio")
        rate = f.getframerate()
        raw = f.readframes(f.getnframes())
    samples = struct.unpack(f"<{len(raw) // 2}h", raw)
    mono = [(samples[i] + samples[i + 1]) / 2 for i in range(0, len(samples) - 1, 2)]
    out = []
    for start in range(0, len(mono) - window + 1, window):
        chunk = mono[start:start + window]
        mean = sum(chunk) / window
        centred = [x - mean for x in chunk]
        rms = (sum(x * x for x in centred) / window) ** 0.5
        crossings = sum(1 for a, b in zip(centred, centred[1:]) if (a < 0) != (b < 0))
        out.append((rms, crossings * rate / (2 * window) if rms >= 50 else None))
    return out


def judge_audio(windows: list[tuple[float, float | None]], expect: dict) -> tuple[bool, str]:
    """Loud enough somewhere; and, for a tone, held for half a second at its frequency."""
    loud = [w for w in windows if w[0] >= expect["min_rms"]]
    peak = max((w[0] for w in windows), default=0.0)
    if "tone_hz" not in expect:
        return bool(loud), f"peak_rms={peak:.0f} loud_windows={len(loud)}/{len(windows)}"
    tone, tol = expect["tone_hz"], expect.get("tolerance", 0.03)
    best = run = 0
    for rms, freq in windows:
        run = run + 1 if rms >= expect["min_rms"] and freq and abs(freq - tone) <= tone * tol else 0
        best = max(best, run)
    freqs = sorted(round(f) for r, f in windows if f and r >= expect["min_rms"])
    median = freqs[len(freqs) // 2] if freqs else None
    return best >= 5, f"peak_rms={peak:.0f} tone {tone}Hz held {best / 10:.1f}s median_loud_hz={median}"


# ---------------------------------------------------------------- host

class Host:
    def __init__(self, api: str, fogcast: str, out: Path):
        self.api, self.fogcast, self.out = api.rstrip("/"), fogcast, out
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def req(self, path: str, data: dict | None = None, timeout: float = 45, method: str | None = None) -> dict:
        body = None if data is None else json.dumps(data).encode()
        headers = {} if data is None else {"Content-Type": "application/json"}
        try:
            with self.opener.open(urllib.request.Request(self.api + path, data=body, headers=headers, method=method),
                                  timeout=timeout) as r:
                raw = r.read(1 << 20)
        except urllib.error.HTTPError as e:
            return {"error": e.code, "body": e.read(4096).decode(errors="replace")}
        return json.loads(raw) if raw else {}

    def input_session(self) -> str:
        for _ in range(10):
            inp = self.req("/api/v1/session/input")
            if inp.get("state") == "attached" and inp.get("ready") and inp.get("session_id"):
                return inp["session_id"]
            time.sleep(1)
        return ""

    def tap(self, session_id: str, token: str) -> dict:
        code, mods = key_tap(token)
        body = {"session_id": session_id,
                "event": {"Player": 0, "Device": 0, "Kind": 0, "Action": 1, "Code": code, "Value": 0}}
        if mods:
            body["modifiers"] = mods
        return self.req("/api/v1/session/input/tap", body)

    def press(self, button: str) -> dict:
        for action in (1, 0):
            reply = self.req("/api/v1/session/input/event", {"event": {
                "Player": 0, "Device": 1, "Kind": 1, "Action": action, "Code": PAD_BUTTONS[button], "Value": 0}})
            if "error" in reply:
                break
            time.sleep(0.2)
        return reply

    def axis(self, player: int, axis: str, value: int) -> dict:
        return self.req("/api/v1/session/input/event", {"event": {
            "Player": player, "Device": 1, "Kind": 2, "Action": 2,
            "Code": PAD_AXES[axis], "Value": value}})

    def cli(self, *args: str) -> tuple[int, dict, str]:
        # A media change can outlive its reply (the host finishes it under its
        # own deadline, up to 150 s), and the session answers BUSY meanwhile.
        # Retry through that, and keep every attempt: the first one says why.
        attempts = []
        deadline = time.monotonic() + 180
        while True:
            started = time.monotonic()
            r = subprocess.run([self.fogcast, "--api", self.api, "--json", *args],
                               capture_output=True, text=True, timeout=300)
            text = (r.stdout + r.stderr).strip()
            attempts.append({"seconds": round(time.monotonic() - started, 1), "rc": r.returncode, "out": text[:400]})
            if r.returncode == 0 or '"code":"BUSY"' not in text or time.monotonic() > deadline:
                break
            time.sleep(2)
        with (self.out / "cli-attempts.jsonl").open("a") as log:
            log.write(json.dumps({"args": [Path(a).name if "/" in a else a for a in args], "attempts": attempts}) + "\n")
        if len(attempts) > 1:
            text = f"[{len(attempts)} attempts; first rc={attempts[0]['rc']} after {attempts[0]['seconds']}s: {attempts[0]['out'][:160]}] " + text
        try:
            value = json.loads(r.stdout) if r.stdout.strip().startswith("{") else {}
        except ValueError:
            value = {}
        return r.returncode, value, text


def media_unit_states(session: dict) -> dict[str, str]:
    """Interface id -> unit state from a session or CLI status reply. The
    library-disk commands print the host client's session struct, whose
    outer fields keep their Go names (CorePackage)."""
    package = session.get("core_package") or session.get("CorePackage") or {}
    units = package.get("media_units") or []
    return {u.get("interface", {}).get("id", ""): u.get("state", "") for u in units if isinstance(u, dict)}


def wait_units(host, value: dict, covers: list[str]) -> tuple[bool, str]:
    """The covered media units read "ready", polling while one is "loading"
    or, after a launch, until the session lists it."""
    units = media_unit_states(value)
    wanted = [c for c in covers if c in units]
    for _ in range(20):
        if wanted and all(units[c] == "ready" for c in wanted):
            break
        time.sleep(1)
        units = media_unit_states(host.req("/api/v1/session"))
        wanted = [c for c in covers if c in units]
    if not wanted:
        return False, f"no unit for {covers} in {sorted(units)}"
    return all(units[c] == "ready" for c in wanted), "units " + ", ".join(f"{c}={units[c]}" for c in wanted)


# ---------------------------------------------------------------- network audio


def _read_exact(stream, size: int) -> bytes:
    buf = bytearray()
    while len(buf) < size:
        chunk = stream.read(size - len(buf))
        if not chunk:
            raise AudioError(f"truncated WAV stream header ({len(buf)}/{size} bytes)")
        buf.extend(chunk)
    return bytes(buf)


def _shutdown_response(resp) -> None:
    if resp is None:
        return
    try:
        raw = getattr(getattr(resp, "fp", None), "raw", None)
        sock = getattr(raw, "_sock", None)
        if sock is not None:
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
    except Exception:  # noqa: BLE001
        pass
    try:
        resp.close()
    except OSError:
        pass


# Real time a network recording may miss: the fixed part covers buffering at
# each end and one source change, the share covers clock and pacing differences.
# The stream sends nothing while a core is launched, stopped or replaced, so a
# recording must not span one.
AUDIO_LOSS_ALLOWANCE_S = 0.5
AUDIO_LOSS_SHARE = 0.05


class NetworkAudioRecorder:
    """Record 48 kHz stereo s16le PCM from a streaming /v1/audio/stream?format=wav URL."""

    def __init__(self, evidence: Path, audio_url: str, *,
                 headers: dict[str, str] | None = None,
                 connect_timeout: float = 15.0) -> None:
        self.evidence = Path(evidence)
        self.audio_url = audio_url
        self.headers = dict(headers or {})
        self.connect_timeout = connect_timeout
        self.path = self.evidence / "network-audio.wav"
        if self.path.exists():
            raise AudioError("network audio evidence already exists")
        self.source = ""
        self.frames = 0
        self._first_audio: float | None = None
        self._resp = None
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._error: BaseException | None = None
        self._lock = threading.Lock()

    def start(self) -> None:
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        req = urllib.request.Request(self.audio_url, headers=self.headers)
        try:
            resp = opener.open(req, timeout=self.connect_timeout)
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            raise AudioError(f"failed to open network audio stream: {exc}") from exc
        try:
            status = getattr(resp, "status", None)
            if status is None:
                status = resp.getcode()
            if status != 200:
                raise AudioError(f"unexpected HTTP status {status} from network audio stream")
            ctype = (resp.headers.get("Content-Type") or "").split(";", 1)[0].strip().lower()
            if ctype != "audio/wav":
                raise AudioError(f"unexpected Content-Type {ctype!r} from network audio stream")
            self.source = (resp.headers.get("X-FES-Audio-Source") or "").strip().lower()
            hdr = _read_exact(resp, 44)
            if hdr[:4] != b"RIFF" or hdr[8:12] != b"WAVE" or hdr[12:16] != b"fmt ":
                raise AudioError("invalid RIFF/WAVE header on network audio stream")
            fmt_size, audio_fmt, channels, sample_rate, _, _, bits_per_sample = struct.unpack_from("<IHHIIHH", hdr, 16)
            if (fmt_size, audio_fmt, channels, sample_rate, bits_per_sample) != (16, 1, 2, 48000, 16):
                raise AudioError(
                    f"unsupported WAV format fmt_size={fmt_size} audio_fmt={audio_fmt} "
                    f"channels={channels} rate={sample_rate} bits={bits_per_sample}"
                )
            if hdr[36:40] != b"data":
                raise AudioError("missing WAV data chunk on network audio stream")
        except BaseException:
            _shutdown_response(resp)
            raise
        self._resp = resp
        self._thread = threading.Thread(target=self._pump, daemon=True)
        self._thread.start()

    def _pump(self) -> None:
        remainder = b""
        try:
            with wave.open(str(self.path), "wb") as wf:
                wf.setnchannels(2)
                wf.setsampwidth(2)
                wf.setframerate(48000)
                while not self._stop.is_set():
                    chunk = self._resp.read(4096)
                    if not chunk:
                        break
                    data = remainder + chunk
                    aligned = (len(data) // 4) * 4
                    if aligned:
                        wf.writeframes(data[:aligned])
                        with self._lock:
                            if self._first_audio is None:
                                self._first_audio = time.monotonic()
                            self.frames += aligned // 4
                    remainder = data[aligned:]
        except BaseException as exc:  # noqa: BLE001
            if not self._stop.is_set():
                self._error = exc
        finally:
            _shutdown_response(self._resp)

    def check(self) -> None:
        if self._error is not None:
            raise AudioError(f"network audio stream failed: {self._error}") from self._error
        if self._thread is not None and not self._thread.is_alive() and not self._stop.is_set():
            raise AudioError("network audio stream ended unexpectedly")

    def stop(self, *, allow_empty: bool = False) -> None:
        stopped = time.monotonic()
        self._stop.set()
        _shutdown_response(self._resp)
        if self._thread is not None:
            self._thread.join(timeout=5.0)
            if self._thread.is_alive():
                error = AudioError("network audio reader thread did not stop within 5 seconds")
                error.audio_cleanup_incomplete = True
                raise error
        if self._error is not None:
            raise AudioError(f"network audio stream failed: {self._error}") from self._error
        with self._lock:
            frames, first_audio = self.frames, self._first_audio
        if allow_empty:
            return
        if frames <= 0:
            raise AudioError("network audio stream captured zero frames")
        # The stream is live, so a recording shorter than the time it took has
        # lost sound. WAV carries no sequence numbers to show where.
        elapsed, recorded = stopped - first_audio, frames / 48000
        if elapsed - recorded > AUDIO_LOSS_ALLOWANCE_S + AUDIO_LOSS_SHARE * elapsed:
            raise AudioError(f"network audio stream lost sound: {recorded:.1f} s recorded in {elapsed:.1f} s")


# ---------------------------------------------------------------- run

def run(core: str, steps: list[dict], interfaces: list[str], host: Host, video: str, out: Path,
        kit: str | None = None, recorder=AudioRecorder, package_id: str = "",
        not_applicable: dict | None = None, key_gap: float = KEY_GAP,
        skip_hdmi_audio: bool = False, audio_url: str | None = None,
        network_recorder=NetworkAudioRecorder, games: Path | None = None) -> dict:
    out.mkdir(parents=True, exist_ok=True)
    fixtures = out / "fixtures"
    fixtures.mkdir(exist_ok=True)
    checks: dict[str, dict] = {}
    steps = applicable_steps(steps, interfaces)
    report = {"core": core, "checks": checks, "pending": pending_interfaces(steps, interfaces, not_applicable),
              "not_applicable": not_applicable or {}}

    def check(name, ok, detail):
        checks[name] = {"ok": bool(ok), "detail": detail}

    # nonce is unique to the run (date, time and random digits) for content
    # that must never repeat, such as a program saved to a content-addressed shelf.
    variables = {"core_id": core, "package_id": package_id, "stamp": time.strftime("%H%M%S"),
                 "nonce": time.strftime("%Y%m%d%H%M%S") + f"{random.randrange(10**6):06d}"}
    session_id = ""
    known_saves: set[str] = set()
    if any("keys" in s for s in steps):
        session_id = host.input_session()
        check("input_attached", bool(session_id), session_id or "no attached input session")
    previous = out / "f-start.png"
    grab(video, previous)
    for index, step in enumerate(steps):
        name = step.get("name") or f"step{index}"
        expect = step.get("expect", {})
        before = previous
        if "idle_max" in expect:
            time.sleep(2)
            idle = out / f"f{index:02d}-idle.png"
            grab(video, idle)
            idle_delta = frame_delta(rgb(before), rgb(idle))
            before = idle
        detail, ok, grabbed = [], True, False
        axis_reset = None
        rec = None
        recorder_started = False
        cleanup_incomplete = False
        if "audio" in expect:
            may_skip = skip_hdmi_audio and not expect["audio"].get("required")
            if audio_url:
                try:
                    evidence = out / f"audio-{index:02d}-{name}"
                    evidence.mkdir(exist_ok=True)
                    rec = network_recorder(evidence, audio_url)
                    rec.start()
                    source = (getattr(rec, "source", "") or "").strip().lower()
                    if source == "silence" and may_skip:
                        try:
                            rec.stop(allow_empty=True)
                        except (AudioError, OSError, ValueError, wave.Error) as stop_exc:
                            cleanup_incomplete = bool(getattr(stop_exc, "audio_cleanup_incomplete", False))
                            if cleanup_incomplete:
                                ok = False
                                detail.append(f"audio cleanup incomplete: {stop_exc}; aborting remaining steps")
                            else:
                                detail.append(f"skipped_hdmi_audio (network silence stop note: {stop_exc})")
                        rec = None
                        report["skipped_hdmi_audio"] = True
                        report["audio_source"] = "silence"
                        detail.append("skipped_hdmi_audio (network audio source=silence)")
                    else:
                        recorder_started = True
                        report["audio_source"] = source or "network"
                except (AudioError, OSError) as exc:
                    rec = None
                    cleanup_incomplete = bool(getattr(exc, "audio_cleanup_incomplete", False))
                    if cleanup_incomplete:
                        ok = False
                        detail.append(f"audio cleanup incomplete: {exc}; aborting remaining steps")
                    elif may_skip:
                        report["skipped_hdmi_audio"] = True
                        detail.append(f"skipped_hdmi_audio (network audio unavailable: {exc})")
                    else:
                        ok = False
                        detail.append(f"network audio capture did not start: {exc}")
            elif may_skip:
                report["skipped_hdmi_audio"] = True
                detail.append("skipped_hdmi_audio")
            else:
                try:
                    if not kit:
                        raise AudioError("no kit audio capture named")
                    evidence = out / f"audio-{index:02d}-{name}"
                    evidence.mkdir()
                    rec = recorder(evidence, kit)
                    rec.start()
                    recorder_started = True
                except (AudioError, OSError) as exc:
                    rec, ok = None, False
                    cleanup_incomplete = bool(getattr(exc, "audio_cleanup_incomplete", False))
                    if cleanup_incomplete:
                        detail.append(f"audio cleanup incomplete: {exc}; aborting remaining steps")
                    else:
                        detail.append(f"audio capture did not start: {exc}")
        # The step's own action sets ok next; sound that was not recorded still fails it.
        recording = ok
        if not cleanup_incomplete:
            try:
                if "keys" in step:
                    for token in expand_keys([t.format(**variables) for t in step["keys"]]):
                        if not session_id:
                            ok = False
                            detail.append("no input session")
                            break
                        r = host.tap(session_id, token)
                        if r.get("ok") is not True:
                            ok = False
                            detail.append(f"{token}: {r}")
                            break
                        time.sleep(key_gap)
                    detail.append("keys " + " ".join(step["keys"]))
                elif "pad" in step:
                    session_id = session_id or host.input_session()   # none yet when no step before typed or launched
                    ok = bool(session_id)
                    for button in step["pad"] if ok else []:
                        reply = host.press(button)
                        if "error" in reply:
                            ok = False
                            detail.append(f"{button}: {reply}")
                            break
                        time.sleep(0.5)
                    detail.append("pad " + " ".join(step["pad"]) + ("" if session_id else ": no input session"))
                elif "axis" in step:
                    session_id = session_id or host.input_session()
                    ok = bool(session_id)
                    player, axis, value = step["axis"]
                    if ok:
                        axis_reset = (player, axis)
                        try:
                            reply = host.axis(player, axis, value)
                        except (OSError, ValueError) as exc:
                            ok = False
                            detail.append(f"axis failed: {exc}")
                        else:
                            if "error" in reply:
                                ok = False
                                detail.append(f"axis: {reply}")
                    detail.append(f"axis player={player} {axis}={value}" + ("" if session_id else ": no input session"))
                elif "mouse" in step:
                    dx, dy, buttons = step["mouse"]
                    rc, _, text = host.cli("mouse", str(dx), str(dy), str(buttons))
                    ok = rc == 0
                    detail.append(f"mouse {dx},{dy} rc={rc} {text[:120]}")
                elif "media" in step:
                    command, *rest = step["media"]
                    args = [command]
                    if rest:
                        path = fixtures / rest[0]
                        path.write_bytes(FIXTURES[rest[0]]())
                        args.append(str(path))
                    rc, value, text = host.cli(*args)
                    ok = rc == 0
                    if ok and rest:
                        good, note = wait_units(host, value, step.get("covers", []))
                        ok = good
                        detail.append(note)
                    detail.append(f"{' '.join(args[:1] + [Path(a).name for a in args[1:]])} rc={rc} {text[:160]}")
                elif "api" in step:
                    path = step["api"].format(**variables)
                    if "put" in step:
                        body = {k: v.format(**variables) if isinstance(v, str) else v for k, v in step["put"].items()}
                        value = host.req(path, body, method="PUT")
                    else:
                        value = host.req(path)
                    ok = isinstance(value, dict) and "error" not in value
                    for var, field in step.get("bind", {}).items():
                        bound = reply_field(value, field) if ok else ""
                        if var == "expected_media_id":
                            # core-media-select uses "none" for an empty current
                            # selection; keep this exception scoped to its expected-ID bind.
                            variables[var] = (bound or "none") if ok else ""
                        else:
                            variables[var] = bound
                            ok = ok and bool(bound)
                    # A program captured by SAVE is listed as "saved-<media ID>",
                    # oldest first. The shelf is durable, so saved_tape binds the
                    # newest save that the last saved_tapes_now read did not list:
                    # an earlier run's save of the same program never passes.
                    saved = [t.get("media_id", "") for t in value.get("tapes", [])
                             if isinstance(t, dict) and str(t.get("id", "")).startswith("saved-")] if ok else []
                    if expect.get("saved_tapes_now"):
                        known_saves = set(saved)
                        detail.append(f"saved tapes before {len(saved)}")
                    if "saved_tape" in expect:
                        new = [m for m in saved if m and m not in known_saves]
                        variables[expect["saved_tape"]] = new[-1] if new else ""
                        ok = ok and bool(new)
                        detail.append(f"saved tapes {len(saved)}, new {len(new)}")
                    detail.append(f"{'PUT' if 'put' in step else 'GET'} {path} {json.dumps(value)[:160]}")
                else:
                    args = []
                    for arg in step["cli"]:
                        # A fixture:<name> argument is that fixture, written here.
                        if arg.startswith("fixture:"):
                            fixture = fixtures / arg[len("fixture:"):]
                            try:
                                fixture.write_bytes(FIXTURES[fixture.name]())
                            except (OSError, subprocess.SubprocessError) as exc:
                                stderr = getattr(exc, "stderr", b"") or b""
                                text = stderr.decode(errors="replace") if isinstance(stderr, bytes) else str(stderr)
                                raise FixtureError(f"fixture {fixture.name} not built: {exc} {text[-300:]}") from exc
                            args.append(str(fixture))
                        elif arg.startswith("game:"):
                            args.append(str((games or Path()) / arg[len("game:"):]))
                        else:
                            args.append(arg.format(**variables))
                    rc, value, text = host.cli(*args)
                    ok = rc == 0
                    if ok and args[0] == "launch":
                        # A relaunched machine has a new input session.
                        session_id = host.input_session()
                        ok = bool(session_id)
                        detail.append(f"input {session_id or 'not attached'}")
                    for var, field in step.get("bind", {}).items():
                        variables[var] = str(value.get(field, ""))
                        ok = ok and bool(variables[var])
                    if ok and expect.get("units"):
                        good, note = wait_units(host, value, step.get("covers", []))
                        ok = good
                        detail.append(note)
                    if "shelf_kept" in expect:
                        game = expect["shelf_kept"].format(**variables)
                        disks = {d.get("game_id"): d for d in value.get("disks", []) if isinstance(d, dict)}
                        # The shelf marks a disk "changes" only when the saved
                        # image differs from the one inserted: the core wrote.
                        disk = disks.get(game) or {}
                        kept, revision = disk.get("kept", ""), disk.get("kept_revision", "")
                        ok = ok and kept == "changes" and bool(revision)
                        detail.append(f"shelf {game} kept={kept or 'none'} kept_revision={revision or 'none'}")
                    detail.append(f"{' '.join(args)} rc={rc} {text[:160]}")
                time.sleep(step.get("settle", 1))
                after = out / f"f{index:02d}-{name}.png"
                grabbed = grab(video, after)
                if "idle_max" in expect:
                    ok = ok and idle_delta is not None and idle_delta <= expect["idle_max"]
                    detail.append(f"idle_delta={idle_delta}")
                if expect.get("capture"):
                    ok = ok and grabbed
                    detail.append("frame captured" if grabbed else "frame capture failed")
                if "pong_paddle" in expect:
                    moved, note = (pong_paddle_change(before, after, expect["pong_paddle"])
                                   if grabbed else (False, "paddle frame capture failed"))
                    ok = ok and moved
                    detail.append(note)
                if "change" in expect:
                    delta, resized = picture_change(before, after) if grabbed else (None, "")
                    ok = ok and delta is not None and delta >= expect["change"]
                    detail.append(f"delta={delta}{resized}")
                if "ocr" in expect:
                    text = ocr(after) if grabbed else ""
                    (out / f"f{index:02d}-{name}.txt").write_text(text)
                    found = normalise(expect["ocr"]) in normalise(text)
                    ok = ok and found
                    detail.append(f"ocr {expect['ocr']!r} {'found' if found else 'missing'}")
                if expect.get("boot_screen"):
                    try:
                        seen, note = (de25_boot_screen.CHECKS[core](de25_boot_screen.decode(str(after)))
                                      if grabbed else (False, "no frame"))
                    except (OSError, ValueError, subprocess.SubprocessError) as exc:
                        seen, note = False, f"frame not read: {exc}"
                    ok = ok and seen
                    detail.append(f"boot screen {note}")
            except FixtureError as exc:
                ok = False
                detail.append(str(exc))
                for var in step.get("bind", {}):
                    variables[var] = ""
            finally:
                if axis_reset is not None:
                    try:
                        reply = host.axis(*axis_reset, 0)
                        if "error" in reply:
                            ok = False
                            cleanup_incomplete = True
                            detail.append(f"axis neutral failed: {reply}")
                    except (OSError, ValueError) as exc:
                        ok = False
                        cleanup_incomplete = True
                        detail.append(f"axis neutral failed: {exc}")
                if recorder_started:
                    try:
                        rec.stop()
                    except (AudioError, OSError, ValueError, wave.Error) as exc:
                        ok = False
                        cleanup_incomplete = cleanup_incomplete or bool(getattr(exc, "audio_cleanup_incomplete", False))
                        detail.append(f"audio capture failed: {exc}")
                        if cleanup_incomplete:
                            detail.append("audio cleanup incomplete; aborting remaining steps")
                    else:
                        try:
                            good, note = judge_audio(audio_windows(rec.path), expect["audio"])
                            ok = ok and good
                            detail.append(note)
                        except (AudioError, OSError, ValueError, wave.Error) as exc:
                            ok = False
                            detail.append(f"audio capture failed: {exc}")
        ok = ok and recording
        if not cleanup_incomplete:
            previous = after if grabbed else previous
        if step.get("name"):
            check(name, ok, "; ".join(detail))
        elif not ok:
            check(name, False, "; ".join(detail))
        if cleanup_incomplete:
            break
    report["verdict"] = "PASS" if checks and all(c["ok"] for c in checks.values()) else "FAIL"
    return report


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--core", required=True)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--api", required=True)
    parser.add_argument("--fogcast", required=True)
    parser.add_argument("--video", required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--spec", type=Path, default=SPEC)
    parser.add_argument("--package-id", default="", help="installed package ID, for {package_id} in cli steps")
    parser.add_argument("--kit", help="kit whose HDMI audio capture the audio steps record (D25)")
    parser.add_argument("--skip-hdmi-audio", action="store_true",
                        help="skip HDMI audio capture checks when running with network frame capture")
    parser.add_argument("--audio-url", default="",
                        help="streaming WAV URL (e.g. /api/v1/session/audio/stream?format=wav) for network audio checks")
    parser.add_argument("--games", type=Path, help="the core's staged test game (de25_hil_games.py), for game: arguments")
    args = parser.parse_args(argv)
    entry = load_spec(args.spec)["cores"].get(args.core)
    if not entry:
        print(json.dumps({"core": args.core, "verdict": "NO_STEPS"}))
        return 3
    report = run(args.core, entry["steps"], package_interfaces(args.package),
                 Host(args.api, args.fogcast, args.out), args.video, args.out, kit=args.kit,
                 package_id=args.package_id, not_applicable=entry.get("not_applicable"),
                 key_gap=entry.get("key_gap", KEY_GAP),
                 skip_hdmi_audio=args.skip_hdmi_audio,
                 audio_url=args.audio_url or None, games=args.games)
    if entry.get("no_media_video"):
        # The smoke's core_video check (a picture with no media) is not
        # applicable, for the stated reason.
        report["no_media_video"] = entry["no_media_video"]
    text = json.dumps(report, indent=2)
    (args.out / "conformance.json").write_text(text + "\n")
    print(text)
    return 0 if report["verdict"] == "PASS" else 1


if __name__ == "__main__":
    sys.exit(main())
