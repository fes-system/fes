# SPDX-License-Identifier: GPL-3.0-or-later
"""Generate a small original ARM-state test image, no external assembler."""

from pathlib import Path
import struct
import sys

code = []
literals = []
labels = {}
branches = []


def emit(op):
    code.append(op)


def label(name):
    labels[name] = len(code)


def branch(name, cond=0xe):
    branches.append((len(code), name, cond))
    emit(0)


def literal(rd, word):
    literals.append((len(code), rd, word))
    emit(0)


def str_word(rd, rn, off=0):
    emit(0xe5800000 | rn << 16 | rd << 12 | off)


def ldr_word(rd, rn, off=0):
    emit(0xe5900000 | rn << 16 | rd << 12 | off)


def strh(rd, rn):
    emit(0xe1c000b0 | rn << 16 | rd << 12)


def ldrh(rd, rn):
    emit(0xe1d000b0 | rn << 16 | rd << 12)


def strb(rd, rn, off=0):
    emit(0xe5c00000 | rn << 16 | rd << 12 | off)


def ldrb(rd, rn, off=0):
    emit(0xe5d00000 | rn << 16 | rd << 12 | off)


def write16(addr, value):
    literal(1, addr)
    literal(0, value)
    strh(0, 1)


def snapshot(address, off, byte=None):
    literal(1, address)
    if byte is None:
        ldrh(0, 1)
    else:
        ldrb(0, 1, byte)
    str_word(0, 2, off)


def add1(register):
    emit(0xe2800001 | register << 16 | register << 12)


def cmp(rn, rm):
    emit(0xe1500000 | rn << 16 | rm)


# ARM boot starts at byte zero. No interrupt mode changes are needed.
literal(2, 0x1000)  # independently observed wave mailbox
literal(1, 0x2000)  # synthetic two-frame PCM waveform created by the ARM
literal(0, 0xf8000400)
str_word(0, 1)

# MIXS byte-lane setup and readback before the voice/program is enabled.
write16(0x80457c, 0x1234)
literal(1, 0x80457c)
literal(0, 0xa5)
strb(0, 1, 1)  # signed upper byte; preserve 0x34
write16(0x804578, 0x0009)
snapshot(0x80457c, 0x04)
snapshot(0x80457c, 0x08, 1)
snapshot(0x804578, 0x0c)

write16(0x802800, 0x000f)  # master unity
write16(0x802000, 0x0f1f)  # EF0 unity, hard left
write16(0x803000, 0x7ff8)  # COEF0=4095 in the DSP arithmetic
literal(1, 0x803404)
literal(0, 0xb0)
strb(0, 1, 1)  # PC0: MIXS0 * COEF0, using real ARM high-byte store
write16(0x803418, 0x1002)  # PC1: last result into EFREG0
snapshot(0x802000, 0x10)
snapshot(0x803000, 0x14)
snapshot(0x803404, 0x18)
snapshot(0x803418, 0x1c)

# All voice configuration and the key-on execute come from the ARM.
write16(0x800004, 0x2000)  # sample start
write16(0x80000c, 2)       # loop end
write16(0x800020, 0x00f0)  # unity DSP send, MIXS0
write16(0x800024, 0x0f00)  # unity direct, both channels
write16(0x800028, 0x0040)  # VOFF ignores the synthesized envelope
write16(0x800000, 0xc200)  # PCM16 looping, key-on + execute
literal(0, 0x41524341)
str_word(0, 2)

# Live effect and accumulator polls. Observe both phases separately to
# avoid incorrectly assuming the two different CPU reads are atomic.
literal(4, 1023)
literal(5, 0xf800)
literal(6, 1024)
literal(7, 0xf800)
literal(8, 0x804580)
literal(9, 0x804504)
literal(10, 0x80457c)
literal(11, 0xa534)
label("poll")
ldrh(0, 8)
cmp(0, 4)
branch("ef_negative", 1)  # NE
str_word(0, 2, 0x20)
label("ef_negative")
cmp(0, 5)
branch("mix", 1)
str_word(0, 2, 0x24)
label("mix")
ldrh(0, 9)
cmp(0, 6)
branch("mix_negative", 1)
str_word(0, 2, 0x28)
label("mix_negative")
cmp(0, 7)
branch("count", 1)
str_word(0, 2, 0x2c)
label("count")
# While the real voice and DSP are running, exercise writes to the
# software side of the published epoch on an independent lane.
strh(11, 10)
ldrh(0, 10)
cmp(0, 11)
branch("next_loop", 1)
str_word(0, 2, 0x34)
label("next_loop")
ldr_word(0, 2, 0x30)
add1(0)
str_word(0, 2, 0x30)
branch("poll")

for idx, target, cond in branches:
    code[idx] = cond << 28 | 0x0a000000 | ((labels[target] - idx - 2) & 0x00ffffff)

for idx, rd, value in literals:
    offset = 4 * (len(code) - idx - 2)
    assert 0 <= offset < 4096
    code[idx] = 0xe59f0000 | rd << 12 | offset
    code.append(value)

Path(sys.argv[1]).write_bytes(struct.pack(f"<{len(code)}I", *code))
