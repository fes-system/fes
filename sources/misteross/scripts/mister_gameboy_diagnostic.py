#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Emit original Game Boy diagnostics for video, audio, joypad and battery RAM.

The MiSTer core's bundled fast boot ROM starts this cartridge. The cartridge
contains its own test graphics, a stereo square wave and two rows that display
the active-low direction and button groups. There are no external ROM assets.
"""
import argparse
from pathlib import Path


def diagnostic(battery=False, color=False):
    code = bytearray()
    labels = {}
    branches = []
    jumps = []

    def emit(*values):
        code.extend(values)

    def mark(name):
        labels[name] = len(code)

    def jr(opcode, label):
        emit(opcode, 0)
        branches.append((len(code) - 1, label))

    def jp(opcode, label):
        emit(opcode, 0, 0)
        jumps.append((len(code) - 2, label))

    def ldh(port, value):
        emit(0x3E, value, 0xE0, port)

    emit(0xF3, 0x31, 0xFF, 0xDF)  # DI; LD SP,$DFFF
    emit(0xF0, 0x40, 0xCB, 0x7F)  # test LCD enable before waiting for VBlank
    jr(0x28, "lcd_off")
    mark("wait_lcd_off")
    emit(0xF0, 0x44, 0xFE, 144)
    jr(0x38, "wait_lcd_off")
    mark("lcd_off")
    ldh(0x40, 0)
    ldh(0x42, 0)
    ldh(0x43, 0)
    ldh(0x47, 0xE4)
    if color:
        ldh(0x68, 0x80)  # BG palette 0, auto-increment on writes
        for value in (0x7FFF, 0x001F, 0x03E0, 0x7C00):
            ldh(0x69, value & 255)
            ldh(0x69, value >> 8)
        ldh(0x4F, 1)  # Force palette 0 and bank 0 for every map cell.
        emit(0x21, 0x00, 0x98, 0x01, 0x00, 0x04)
        mark("clear_attributes")
        emit(0x36, 0, 0x23, 0x0B, 0x78, 0xB1)
        jr(0x20, "clear_attributes")
        ldh(0x4F, 0)
    emit(0x21, 0x00, 0x80)  # LD HL,$8000
    tiles = (
        bytes([0, 0] * 8),
        bytes([0xFF, 0xFF] + [0x81, 0x81] * 6 + [0xFF, 0xFF]),
        bytes([0xFF, 0xFF] * 8),
        bytes([0x55, 0x00, 0xAA, 0xFF] * 4),
    )
    if color:
        tiles += (bytes([255, 0] * 8), bytes([0, 255] * 8), bytes([255, 255] * 8))
    for tile in tiles:
        for byte in tile:
            emit(0x36, byte, 0x23)  # LD (HL),byte; INC HL

    emit(0x21, 0x00, 0x98, 0x01, 0x00, 0x04)  # HL=$9800, BC=$0400
    mark("clear_map")
    emit(0x36, 0, 0x23, 0x0B, 0x78, 0xB1)  # fill the whole map with tile 0
    jr(0x20, "clear_map")
    for row in range(2, 11):
        address = 0x9800 + row * 32 + 2
        emit(0x21, address & 255, address >> 8)
        for column in range(16):
            tile = 4 + min(column // 5, 2) if color else (3 if (column ^ row) & 1 else 1)
            emit(0x36, tile, 0x23)

    ldh(0x40, 0x91)
    ldh(0x26, 0)
    ldh(0x26, 0x80)
    ldh(0x24, 0x77)
    ldh(0x25, 0x11)
    ldh(0x10, 0)
    ldh(0x11, 0x80)
    ldh(0x12, 0xA0)
    ldh(0x13, 0xD6)
    ldh(0x14, 0x86)  # duty 50%, about 440 Hz on both channels

    if battery:
        # Prove a bank beyond the first 32 KiB is readable before saving.
        emit(0x3E, 2, 0xEA, 0x00, 0x20, 0xFA, 0x00, 0x40, 0xE0, 0x80)
        emit(0x3E, 0x0A, 0xEA, 0x00, 0x00)  # MBC1 RAM enable

    mark("wait_visible")
    emit(0xF0, 0x44, 0xFE, 144)
    jr(0x30, "wait_visible")
    mark("wait_vblank")
    emit(0xF0, 0x44, 0xFE, 144)
    jr(0x38, "wait_vblank")
    for group, address in ((0x20, 0x9986), (0x10, 0x99C6)):
        ldh(0, group)
        emit(0xF0, 0, 0xF0, 0, 0x4F)  # settle JOYP, then latch its pins in C
        emit(0x21, address & 255, address >> 8, 0x06, 4)
        mark(f"paint_{group}")
        emit(0x36, 1, 0xCB, 0x41)  # released outline; BIT 0,C
        jr(0x20, f"released_{group}")
        emit(0x36, 2)  # pressed solid tile
        mark(f"released_{group}")
        emit(0x23, 0x23, 0xCB, 0x39, 0x05)
        jr(0x20, f"paint_{group}")
    if battery:
        # The two bottom indicators retain the results after button release.
        # A writes the signature. B checks it without writing cartridge RAM.
        markers = ((0xA010, 0x6D), (0xA011, 0xB3), (0xBFFE, 0x29), (0xBFFF, 0xC5))
        emit(0xF0, 0x80, 0xFE, 0xA7)
        jp(0xC2, "wait_visible")
        emit(0xF0, 0, 0xCB, 0x47)  # A is active low in the button group
        jr(0x20, "check_b")
        for address, value in markers:
            emit(0x3E, value, 0xEA, address & 255, address >> 8)
        emit(0x3E, 2, 0xEA, 0xE6, 0x99)
        mark("check_b")
        emit(0xF0, 0, 0xCB, 0x4F)
        jp(0xC2, "wait_visible")
        for address, value in markers:
            emit(0xFA, address & 255, address >> 8, 0xFE, value)
            jr(0x20, "invalid_save")
        emit(0x3E, 2)
        jr(0x18, "show_save_check")
        mark("invalid_save")
        emit(0x3E, 3)
        mark("show_save_check")
        emit(0xEA, 0xE8, 0x99)
        jp(0xC3, "wait_visible")
    else:
        jr(0x18, "wait_visible")

    for offset, label in branches:
        relative = labels[label] - offset - 1
        assert -128 <= relative <= 127
        code[offset] = relative & 255

    for offset, label in jumps:
        code[offset:offset + 2] = (0x150 + labels[label]).to_bytes(2, "little")

    rom = bytearray(65536 if battery else 32768)
    rom[0x100:0x104] = bytes([0x00, 0xC3, 0x50, 0x01])
    rom[0x134:0x13F] = b"FES DMG A/V"
    if battery:
        rom[0x134:0x13F] = b"FES MBC1 AV"
        rom[0x147:0x14A] = bytes([3, 1, 2])  # MBC1+RAM+battery, 64 KiB ROM, 8 KiB RAM
        rom[0x8000] = 0xA7
    if color:
        rom[0x134:0x13F] = b"FES CGB A/V"
        rom[0x143] = 0xc0
    rom[0x14D] = (-sum(rom[0x134:0x14D]) - 25) & 255
    rom[0x150:0x150 + len(code)] = code
    checksum = sum(rom) & 65535
    rom[0x14E:0x150] = checksum.to_bytes(2, "big")
    return rom


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--battery", action="store_true", help="build the MBC1 battery RAM diagnostic")
    mode.add_argument("--color", action="store_true", help="build the CGB-only ROM diagnostic")
    args = parser.parse_args()
    args.output.write_bytes(diagnostic(args.battery, args.color))
