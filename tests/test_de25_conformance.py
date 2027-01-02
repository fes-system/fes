import ast
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import io
import json
import math
import os
import shutil
import struct
import subprocess
import tarfile
import tempfile
import threading
import unittest
import zlib
from pathlib import Path
from unittest import mock

from scripts import de25_conformance as conf

# The ST image matches FogCast's atarist.FormatSerial("FES TEST", 80, 2, 9, "FES")
# byte for byte (checked with a Go test when the fixture was written).
ATARI_ST_BLANK_SHA256 = "ace18d4f561886b05aa761198e5c1758fcae61d69c2061c36880978b10775b5f"


class Fixtures(unittest.TestCase):
    def test_zx81_p_layout(self):
        data = conf.zx81_p("FES TAPE OK")
        d_file, _, vars_, _, e_line = struct.unpack_from("<HHHHH", data, 3)
        self.assertEqual(0x4009 + len(data), e_line)
        self.assertEqual(vars_ + 1, e_line)
        self.assertEqual(data[-1], 0x80)
        # The Sinclair ROM clears a loaded display on 1 and 2 KiB machines, so
        # the text must come from a program that LOAD starts.
        program = data[0x407D - 0x4009:d_file - 0x4009]
        line = b"\xf5\x0b" + conf.zx81_text("FES TAPE OK") + b"\x0b\x76"
        self.assertEqual(program, b"\x00\x0a" + struct.pack("<H", len(line)) + line)
        nxtlin = struct.unpack_from("<H", data, 0x4029 - 0x4009)[0]
        self.assertEqual(nxtlin, 0x407D, "LOAD must run the program")
        self.assertEqual(data[d_file - 0x4009:vars_ - 0x4009], b"\x76" * 25)

    def test_zx80_o_layout(self):
        data = conf.zx80_o("FES TAPE OK")
        vars_, e_line = struct.unpack_from("<HH", data, 0x08)
        self.assertEqual(0x4000 + len(data), e_line)
        self.assertEqual(vars_ + 1, e_line)
        self.assertEqual(data[-1], 0x80)
        self.assertEqual(struct.unpack_from("<H", data, 0x04)[0], e_line, "P_PTR is the edit line")
        program = data[0x28:vars_ - 0x4000]
        self.assertEqual(program, b"\x00\x01\xfe" + conf.zx81_text("FES TAPE OK") + b"\x76")
        self.assertEqual(data[0], 0xFF, "no report pending")
        self.assertEqual(struct.unpack_from("<H", data, 0x02)[0], 0xFFFE, "a command, not a running line")

    def test_zx81_text_rejects_unmapped(self):
        with self.assertRaises(ValueError):
            conf.zx81_text("OK!")

    def test_spectrum_tap_blocks_and_checksums(self):
        data = conf.spectrum_tap("FES TAPE OK")
        blocks, offset = [], 0
        while offset < len(data):
            (length,) = struct.unpack_from("<H", data, offset)
            block = data[offset + 2:offset + 2 + length]
            x = 0
            for b in block:
                x ^= b
            self.assertEqual(x, 0, "block checksum")
            blocks.append(block)
            offset += 2 + length
        header, body = blocks
        self.assertEqual((header[0], header[1]), (0x00, 0x00))
        self.assertEqual(header[2:12], b"FES       ")
        size, autostart, prog = struct.unpack_from("<HHH", header, 12)
        self.assertEqual((autostart, size, prog), (10, len(body) - 2, len(body) - 2))
        self.assertEqual(body[0], 0xFF)
        # 10 PRINT "FES TAPE OK": BEEP 2,9
        self.assertIn(b'\xF5"FES TAPE OK":\xD7' + b"2\x0E\x00\x00\x02\x00\x00," + b"9\x0E\x00\x00\x09\x00\x00\x0D", body)

    def test_spectrum_tzx_and_pzx_carry_the_tap_blocks(self):
        blocks = conf.spectrum_program_blocks("FES TAPE OK")
        tap = conf.spectrum_tap("FES TAPE OK")
        self.assertEqual(b"".join(struct.pack("<H", len(b)) + b for b in blocks), tap)
        tzx = conf.spectrum_tzx("FES TAPE OK")
        self.assertEqual(tzx[:10], b"ZXTape!\x1a\x01\x14")
        offset, found = 10, []
        while offset < len(tzx):
            self.assertEqual(tzx[offset], 0x10)
            pause, length = struct.unpack_from("<HH", tzx, offset + 1)
            self.assertEqual(pause, 1000)
            found.append(tzx[offset + 5:offset + 5 + length])
            offset += 5 + length
        self.assertEqual(found, blocks)
        pzx = conf.spectrum_pzx("FES TAPE OK")
        offset, tags, data = 0, [], []
        while offset < len(pzx):
            tag, (size,) = pzx[offset:offset + 4], struct.unpack_from("<I", pzx, offset + 4)
            body = pzx[offset + 8:offset + 8 + size]
            tags.append(tag)
            if tag == b"PULS":
                pilot, length, sync1, sync2 = struct.unpack("<HHHH", body)
                self.assertEqual((pilot & 0x7FFF, length, sync1, sync2),
                                 (8063 if not data else 3223, 2168, 667, 735))
            if tag == b"DATA":
                bits, tail, p0, p1, *pulses = struct.unpack_from("<IHBBHHHH", body)
                block = body[16:]
                self.assertEqual((bits, tail, p0, p1, pulses), (0x80000000 | 8 * len(block), 945, 2, 2,
                                                                [855, 855, 1710, 1710]))
                data.append(block)
            offset += 8 + size
        self.assertEqual(tags, [b"PZXT"] + [b"PULS", b"DATA", b"PAUS"] * 2)
        self.assertEqual(data, blocks)

    def test_spectrum_print_code_draws_with_the_rom_font(self):
        # Interpret the few Z80 instructions the code uses, with a font whose
        # glyph bytes are their character codes.
        def run(mem, pc, sp):
            r = dict(a=0, b=0, c=0, d=0, e=0, h=0, l=0)
            ports = []
            hl = lambda: r["h"] << 8 | r["l"]
            def put_hl(v):
                r["h"], r["l"] = v >> 8 & 0xFF, v & 0xFF
            def rel(o):
                return o - 256 if o > 127 else o
            for _ in range(100000):
                op = mem[pc]
                if op == 0xF3:
                    pc += 1
                elif op in (0x01, 0x11, 0x21):
                    hi, lo = {0x01: "bc", 0x11: "de", 0x21: "hl"}[op]
                    r[lo], r[hi] = mem[pc + 1], mem[pc + 2]
                    pc += 3
                elif op in (0x3E, 0x06, 0x26):
                    r[{0x3E: "a", 0x06: "b", 0x26: "h"}[op]] = mem[pc + 1]
                    pc += 2
                elif op == 0xED and mem[pc + 1] == 0x79:
                    ports.append((r["b"] << 8 | r["c"], r["a"]))
                    pc += 2
                elif op == 0x7E:
                    r["a"] = mem[hl()]
                    pc += 1
                elif op == 0xB7:
                    pc += 1
                elif op == 0x28:
                    pc += 2 + (rel(mem[pc + 1]) if r["a"] == 0 else 0)
                elif op == 0x18:
                    if mem[pc + 1] == 0xFE:
                        return ports
                    pc += 2 + rel(mem[pc + 1])
                elif op in (0xE5, 0xD5):
                    hi, lo = ("h", "l") if op == 0xE5 else ("d", "e")
                    sp -= 2
                    mem[sp], mem[sp + 1] = r[lo], r[hi]
                    pc += 1
                elif op in (0xE1, 0xD1):
                    hi, lo = ("h", "l") if op == 0xE1 else ("d", "e")
                    r[lo], r[hi] = mem[sp], mem[sp + 1]
                    sp += 2
                    pc += 1
                elif op == 0x6F:
                    r["l"] = r["a"]
                    pc += 1
                elif op == 0x29:
                    put_hl(hl() * 2)
                    pc += 1
                elif op == 0x09:
                    put_hl(hl() + (r["b"] << 8 | r["c"]))
                    pc += 1
                elif op == 0x12:
                    mem[r["d"] << 8 | r["e"]] = r["a"]
                    pc += 1
                elif op == 0x23:
                    put_hl(hl() + 1)
                    pc += 1
                elif op in (0x14, 0x1C):
                    reg = "d" if op == 0x14 else "e"
                    r[reg] = (r[reg] + 1) & 0xFF
                    pc += 1
                elif op == 0x10:
                    r["b"] = (r["b"] - 1) & 0xFF
                    pc += 2 + (rel(mem[pc + 1]) if r["b"] else 0)
                else:
                    self.fail(f"opcode {op:#x} at {pc:#x}")
            self.fail("the code never reached its loop")

        def memory():
            mem = bytearray(65536)
            for ch in range(32, 128):
                mem[0x3D00 + (ch - 32) * 8:0x3D00 + (ch - 31) * 8] = bytes([ch]) * 8
            return mem

        def row_text(mem):
            # Character row 10: every pixel line holds the glyph byte.
            base = 0x4000 | 0x0800 | 2 << 5
            lines = {bytes(mem[base + (k << 8):base + (k << 8) + 32]) for k in range(8)}
            self.assertEqual(len(lines), 1)
            return lines.pop().strip(b"\x00")

        sna = conf.spectrum_sna48("FES SNAPSHOT OK")
        self.assertEqual(len(sna), 27 + 49152)
        mem = memory()
        mem[0x4000:] = sna[27:]
        (sp,) = struct.unpack_from("<H", sna, 23)
        pc = mem[sp] | mem[sp + 1] << 8
        self.assertEqual(run(mem, pc, sp + 2), [(0x1FFD, 0x04), (0x7FFD, 0x10)])
        self.assertEqual(row_text(mem), b"FES SNAPSHOT OK")
        for machine, mode, p1ffd in (("128", 4, None), ("plus3", 7, 0x04)):
            z80 = conf.spectrum_z80(machine, "FES PAGED SNAPSHOT OK")
            (extra,) = struct.unpack_from("<H", z80, 30)
            pc, hw, p7ffd = struct.unpack_from("<HBB", z80, 32)
            self.assertEqual((extra, pc, hw, p7ffd), (55 if p1ffd else 54, 0xC000, mode, 0x17))
            if p1ffd is not None:
                self.assertEqual(z80[32 + 54], p1ffd)
            pages, offset = {}, 32 + extra
            while offset < len(z80):
                length, page = struct.unpack_from("<HB", z80, offset)
                self.assertEqual(length, 0xFFFF)
                pages[page] = z80[offset + 3:offset + 3 + 16384]
                offset += 3 + 16384
            self.assertEqual(sorted(pages), list(range(3, 11)))
            self.assertEqual(pages[8][0x1800:0x1B00], b"\x38" * 768)
            mem = memory()
            mem[0xC000:] = pages[10]  # bank 7, which $7FFD = $17 pages in
            self.assertEqual(run(mem, 0xC000, 0xBF00), [])
            self.assertEqual(row_text(mem), b"FES PAGED SNAPSHOT OK")

    def test_c64_d64_is_empty_and_formatted(self):
        data = conf.c64_blank_d64()
        self.assertEqual(len(data), 174848)
        bam = data[0x16500:0x16600]
        self.assertEqual(bam[0:3], bytes([18, 1, 0x41]))
        free = sum(bam[4 * t] for t in range(1, 36) if t != 18)
        self.assertEqual(free, 664)
        for t, sectors in enumerate(conf.C64_TRACK_SECTORS, 1):
            bits = int.from_bytes(bam[4 * t + 1:4 * t + 4], "little")
            self.assertEqual(bin(bits).count("1"), bam[4 * t])
            self.assertLess(bits, 1 << sectors)
        self.assertEqual(bam[0x90:0x98], b"FES TEST")
        self.assertEqual(data[0x16600:0x16602], b"\x00\xFF")

    def test_c64_program_d64_holds_a_four_block_prg(self):
        data = conf.c64_program_d64()
        self.assertEqual(len(data), 174848)
        def sector(track, n):
            start = 256 * (sum(conf.C64_TRACK_SECTORS[:track - 1]) + n)
            return data[start:start + 256]
        bam = sector(18, 0)
        self.assertEqual(sum(bam[4 * t] for t in range(1, 36) if t != 18), 660)
        self.assertEqual(bam[0x90:0x9B], b"FES PROGRAM")
        self.assertEqual(bam[0xA2:0xA4], b"PR")
        self.assertEqual(int.from_bytes(bam[4 * 17 + 1:4 * 17 + 4], "little") & 0b100000000011000000001, 0)
        entry = sector(18, 1)[2:32]
        self.assertEqual(entry[0], 0x82)  # a closed PRG
        self.assertEqual(entry[3:19].rstrip(b"\xA0"), b"FES")
        self.assertEqual(entry[28:30], b"\x04\x00")
        # Follow the file's chain the way the drive does.
        prg, track, n, seen = b"", entry[1], entry[2], []
        while track:
            block = sector(track, n)
            seen.append(n)
            track, n = block[0], block[1]
            prg += block[2:] if track else block[2:n + 1]
        self.assertEqual(seen, [0, 10, 20, 9])
        self.assertEqual(prg[:2], b"\x01\x08")
        # Walk the BASIC link chain from $0801: every line, then the 0 end link.
        address, lines = 0x0801, []
        while True:
            at = address - 0x0801 + 2
            link, = struct.unpack("<H", prg[at:at + 2])
            if link == 0:
                break
            number, = struct.unpack("<H", prg[at + 2:at + 4])
            body = prg[at + 4:link - 0x0801 + 2 - 1]
            lines.append((number, body))
            self.assertEqual(prg[link - 0x0801 + 2 - 1], 0)
            address = link
        self.assertEqual(len(prg), at + 2)
        self.assertEqual([n for n, _ in lines], list(range(1, 14)) + [100])
        self.assertEqual(lines[-1][1], b'\x99"FES DISK OK"')

    def test_atari_st_blank_matches_fogcast(self):
        data = conf.atari_st_blank()
        self.assertEqual(hashlib.sha256(data).hexdigest(), ATARI_ST_BLANK_SHA256)
        self.assertNotEqual(sum(struct.unpack(">256H", data[:512])) & 0xFFFF, 0x1234)

    def test_plus3_dsk_layout(self):
        data = conf.plus3_blank_dsk()
        self.assertTrue(data.startswith(b"EXTENDED CPC DSK File\r\nDisk-Info\r\n"))
        self.assertEqual((data[48], data[49]), (40, 1))
        self.assertEqual(len(data), 256 + 40 * (256 + 9 * 512))
        track0 = data[256:512]
        self.assertEqual(track0[:12], b"Track-Info\r\n")
        self.assertEqual([track0[24 + 8 * k + 2] for k in range(9)], list(range(1, 10)))
        self.assertEqual(set(data[512:512 + 9 * 512]), {0xE5})

    def test_trd_layout(self):
        data = conf.trdos_blank_trd()
        self.assertEqual(len(data), 655360)
        info = data[0x800:0x900]
        self.assertEqual((info[0xE3], info[0xE4], info[0xE7]), (0x16, 0, 0x10))
        self.assertEqual(struct.unpack_from("<H", info, 0xE5)[0], 2544)

    def test_nes_text_cartridge(self):
        data = conf.nes_text_rom("FES NES OK")
        # iNES NROM: one 16 KiB PRG bank, one 8 KiB CHR bank, mapper 0.
        self.assertEqual(data[:8], b"NES\x1a\x01\x01\x00\x00")
        self.assertEqual(len(data), 16 + 16384 + 8192)
        prg, chr_rom = data[16:16 + 16384], data[16 + 16384:]
        self.assertEqual(struct.unpack_from("<3H", prg, 0x3FFA), (0xC06F, 0xC000, 0xC06F))
        self.assertEqual((prg[0x6C:0x6F], prg[0x6F]), (bytes([0x4C, 0x6C, 0xC0]), 0x40))
        # Rows 14 and 15: each letter is four tiles, centred, spaces blank.
        # The letters' tiles follow their sorted order (E F K N O S): F is
        # the second, tiles 5 to 8.
        rows = prg[0x90:0xD0]
        self.assertEqual(rows[6:8], bytes([5, 6]))
        self.assertEqual(rows[32 + 6:32 + 8], bytes([7, 8]))
        self.assertEqual(rows[12:14], bytes(2))
        self.assertEqual(sum(1 for t in rows if t), 4 * 8)
        # F's top bar, doubled: its top-left tile's first rows are 0x3F.
        self.assertEqual(chr_rom[16 * 5:16 * 5 + 2], bytes([0x3F, 0x3F]))
        with self.assertRaises(ValueError):
            conf.nes_text_rom("X" * 17)

    @staticmethod
    def run_nes(data, frame_cycles, miss=False, limit=2_000_000, screen=(0x21C0, 0x2200)):
        """Run an NROM or UNROM cartridge's CPU on just the opcodes the test cartridges use,
        with a PPU that raises the vblank flag every `frame_cycles` CPU cycles.
        Returns `screen` of the PPU's memory, rows 14 and 15, once it idles. With
        miss, the read that meets the third rise sees 0: the timed frame's flag
        is lost, as when a read lands on the cycle it rises."""
        prg = data[16:16 + 16384 * data[4]]
        ram, vram = bytearray(0x800), bytearray(0x4000)
        state = {"bank": 0, "flag": False, "next": frame_cycles, "addr": 0, "latch": [], "rises": 0, "missed": False}
        a = x = y = 0
        c = z = n = False
        cycles = 0

        def read(addr):
            if addr < 0x2000:
                return ram[addr & 0x7FF]
            if addr == 0x2002:
                flag, state["flag"] = state["flag"], False
                if miss and state["rises"] == 3 and flag:
                    state["missed"] = True
                    return 0
                return 0x80 if flag else 0
            if addr >= 0x8000:
                return prg[addr - 0x10000 if addr >= 0xC000 else 16384 * state["bank"] + (addr & 0x3FFF)]
            raise AssertionError("read %04X" % addr)

        def write(addr, value):
            if addr < 0x2000:
                ram[addr & 0x7FF] = value
            elif addr == 0x2006:
                state["latch"].append(value)
                if len(state["latch"]) == 2:
                    state["addr"] = state["latch"][0] << 8 | state["latch"][1]
                    state["latch"] = []
            elif addr == 0x2007:
                vram[state["addr"] & 0x3FFF] = value
                state["addr"] += 1
            elif addr >= 0x8000 and data[6] >> 4 == 2:
                assert read(addr) == value, "bus conflict at %04X" % addr
                state["bank"] = value & 7
            elif addr not in (0x2000, 0x2001, 0x2005):
                raise AssertionError("write %04X" % addr)

        def word(addr):
            return read(addr) | read(addr + 1) << 8

        def nz(value):
            nonlocal z, n
            z, n = value == 0, bool(value & 0x80)
            return value

        def branch(taken):
            nonlocal pc, cycles
            offset = read(pc)
            pc += 1
            if taken:
                target = (pc + (offset - 256 if offset & 0x80 else offset)) & 0xFFFF
                cycles += 1 + ((target ^ pc) >> 8 != 0)
                pc = target

        pc = word(0xFFFC)
        while cycles < limit:
            while cycles >= state["next"]:
                state["flag"] = True
                state["rises"] += 1
                state["next"] += frame_cycles
            op = read(pc)
            pc += 1
            if op in (0x78, 0xD8):
                cycles += 2
            elif op == 0xA2:
                x = nz(read(pc)); pc += 1; cycles += 2
            elif op == 0xA0:
                y = nz(read(pc)); pc += 1; cycles += 2
            elif op == 0xA9:
                a = nz(read(pc)); pc += 1; cycles += 2
            elif op == 0x9A:
                cycles += 2
            elif op == 0x8D:
                write(word(pc), a); pc += 2; cycles += 4
            elif op == 0x85:
                write(read(pc), a); pc += 1; cycles += 3
            elif op == 0x2C:
                value = read(word(pc)); pc += 2; cycles += 4
                z, n = (a & value) == 0, bool(value & 0x80)
            elif op == 0xBD:
                a = nz(read(word(pc) + x)); pc += 2; cycles += 4
            elif op == 0xB1:
                base = read(read(pc)) | read(read(pc) + 1) << 8
                a = nz(read(base + y)); pc += 1; cycles += 5
            elif op == 0xE8:
                x = nz((x + 1) & 0xFF); cycles += 2
            elif op == 0xC8:
                y = nz((y + 1) & 0xFF); cycles += 2
            elif op == 0xCA:
                x = nz((x - 1) & 0xFF); cycles += 2
            elif op == 0x88:
                y = nz((y - 1) & 0xFF); cycles += 2
            elif op in (0xE0, 0xC0):
                reg = x if op == 0xE0 else y
                value = read(pc); pc += 1; cycles += 2
                c = reg >= value
                nz((reg - value) & 0xFF)
            elif op in (0xC9, 0xD1):
                value = read(pc) if op == 0xC9 else read((read(read(pc)) | read(read(pc) + 1) << 8) + y)
                pc += 1; cycles += 2 if op == 0xC9 else 5
                c = a >= value
                nz((a - value) & 0xFF)
            elif op in (0x8A, 0x98):
                a = nz(x if op == 0x8A else y); cycles += 2
            elif op == 0x9D:
                write(word(pc) + x, a); pc += 2; cycles += 5
            elif op in (0xAD, 0xAE, 0xAC):
                value = nz(read(word(pc))); pc += 2; cycles += 4
                a, x, y = (value if op == code else reg for code, reg in ((0xAD, a), (0xAE, x), (0xAC, y)))
            elif op in (0xA5, 0x45, 0x05):
                value = read(read(pc)); pc += 1; cycles += 3
                a = nz({0xA5: value, 0x45: a ^ value, 0x05: a | value}[op])
            elif op == 0x5D:
                a = nz(a ^ read(word(pc) + x)); pc += 2; cycles += 4
            elif op in (0xE6, 0xC6):
                at = read(pc); pc += 1; cycles += 5
                write(at, nz((read(at) + (1 if op == 0xE6 else -1)) & 0xFF))
            elif op in (0x06, 0x26):
                at = read(pc); pc += 1; cycles += 5
                value = read(at) << 1 | (c and op == 0x26)
                c = value > 0xFF
                write(at, nz(value & 0xFF))
            elif op in (0x10, 0xD0, 0xF0, 0x90, 0xB0):
                cycles += 2
                branch({0x10: not n, 0xD0: not z, 0xF0: z, 0x90: not c, 0xB0: c}[op])
            elif op == 0x4C:
                target = word(pc)
                if target == pc - 1:
                    assert state["missed"] == miss
                    return bytes(vram[slice(*screen)])
                pc = target; cycles += 3
            else:
                raise AssertionError("opcode %02X at %04X" % (op, pc - 1))
        raise AssertionError("the cartridge never idled")

    def test_nes_region_cartridge_names_the_frame_rate(self):
        data = conf.nes_region_rom()
        # NES 2.0, NROM, timing 1 (PAL): the NES core's auto region takes PAL.
        self.assertEqual(data[:8], b"NES\x1a\x01\x01\x00\x08")
        self.assertEqual((data[7] >> 2 & 3, data[12] & 3), (2, 1))
        self.assertEqual(len(data), 16 + 16384 + 8192)
        _, (ntsc, pal) = conf._nes_text_tiles([conf.NES_NTSC_TEXT, conf.NES_PAL_TEXT])
        self.assertNotEqual(ntsc, pal)
        # NTSC, PAL and Dendy frames in CPU cycles.
        for cycles, rows in ((29781, ntsc), (33248, pal), (35464, pal)):
            with self.subTest(cycles=cycles):
                self.assertEqual(self.run_nes(data, cycles), rows)
                self.assertEqual(self.run_nes(data, cycles, miss=True), rows)
        # The NTSC header changes only the timing byte.
        ntsc_header = conf.nes_region_rom(pal=False)
        self.assertEqual(ntsc_header[12], 0)
        self.assertEqual(ntsc_header[:12] + ntsc_header[13:], data[:12] + data[13:])
        # The text cartridge runs on the same model.
        text = conf.nes_text_rom("FES NES OK")
        self.assertEqual(self.run_nes(text, 29781), text[16 + 0x90:16 + 0xD0])

    def test_nes_data_cartridge_counts_wrong_bytes(self):
        data = conf.nes_data_rom(1)
        # iNES UNROM: eight 16 KiB PRG banks, CHR RAM, mapper 2.
        self.assertEqual(data[:8], b"NES\x1a\x08\x00\x20\x00")
        self.assertEqual(len(data), 16 + 8 * 16384)
        tiles, (good, bad) = conf._nes_text_tiles([conf.NES_DATA_GOOD_TEXT, conf.NES_DATA_BAD_TEXT])
        self.assertEqual(self.run_nes(data, 29781, limit=8_000_000), good)
        # Three wrong bytes, one in the first bank and two in the last one checked.
        worn = bytearray(data)
        for at in (0, 7 * 16384 - 2, 7 * 16384 - 1):
            worn[16 + at] ^= 0x10
        screen = self.run_nes(bytes(worn), 29781, limit=8_000_000, screen=(0, 0x2400))
        self.assertEqual(screen[0x21C0:0x2200], bad)
        self.assertEqual([bool(tile) for tile in screen[0x2248:0x2258]], [False] * 14 + [True] * 2)
        # The letters went into CHR RAM, and the count's tile is solid.
        self.assertEqual(screen[:0x250], tiles[:0x250])
        self.assertEqual(screen[16 * screen[0x2257]:][:8], b"\xff" * 8)
        # X and Y of the wait: 30 seconds are 1800 frames.
        low, high = conf.FIXTURES["nes-fes-data.nes"]()[16 + 7 * 16384 + 0x204:][:2]
        self.assertEqual(((low or 256) + 256 * (high - 1)), 1800)
        for seconds in (0, 1001):
            with self.assertRaises(ValueError):
                conf.nes_data_rom(seconds)

    def test_pce_text_cartridge(self):
        # Execute the HuCard's HuC6280 subset from reset. Sample the display
        # while pressing II, then I, then after the cartridge stops polling.
        spec = conf.load_spec()["cores"]["mister.fes-pce"]
        self.assertIn("no_media_video", spec)
        steps = {step["name"]: step for step in spec["steps"]}
        fixture = steps["rom_imported"]["cli"][1].removeprefix("fixture:")
        self.assertEqual(steps["rom_entry"]["cli"][-1], "{rom}=" + fixture)
        rom = conf.FIXTURES[fixture]()
        self.assertEqual(len(rom), 32768)
        pc = struct.unpack_from("<H", rom, 0x1FFE)[0] - 0xE000
        io, vdc, vram, screens = {}, {}, [None] * 32768, []
        a = x = y = reg = lo = address = 0
        zero = False

        def fetch():
            nonlocal pc
            self.assertTrue(0 <= pc < 0x1FFE)
            pc += 1
            return rom[pc - 1]

        for _ in range(10_000):
            op = fetch()
            if op in (0x78, 0xD4, 0xD8, 0x9A, 0xEA):  # SEI, CSH, CLD, TXS, NOP
                continue
            if op == 0x53:
                self.assertEqual(a, {1: 0xFF, 2: 0xF8}[fetch()])
            elif op == 0xA9: a = fetch()
            elif op == 0xA2: x = fetch()
            elif op == 0xA0: y = fetch()
            elif op == 0x03: reg = fetch()
            elif op == 0x13: lo = fetch()
            elif op == 0x23:
                value = lo | fetch() << 8
                vdc[reg] = value
                if reg == 0:
                    address = value
                if reg == 2:
                    vram[address] = value
                    address += 1
            elif op in (0x8D, 0x9C):
                io.setdefault(fetch() | fetch() << 8, []).append(a if op == 0x8D else 0)
            elif op == 0xAD:
                self.assertEqual(fetch() | fetch() << 8, 0x1000)
                self.assertEqual(io[0x1000], [1, 3, 1, 0])
                screens.append(vram[:1024])
                a = (0xFD, 0xFE)[len(screens) - 1]  # buttons II and I, active low
            elif op == 0x29:
                a &= fetch()
                zero = a == 0
            elif op == 0xCA:
                x = (x - 1) & 255
                zero = x == 0
            elif op == 0x88:
                y = (y - 1) & 255
                zero = y == 0
            elif op == 0xD0:
                offset = fetch()
                if not zero:
                    pc += offset - 256 if offset >= 128 else offset
            elif op == 0x80:
                self.assertEqual(fetch(), 0xFE)
                break
            else:
                self.fail(f"unexpected opcode {op:02x} at {pc - 1:04x}")
        else:
            self.fail("never reached the idle loop")

        pad = steps["pad_and_tone"]
        self.assertEqual(pad["pad"], ["b"])  # I, a PC Engine pad's right button
        tiles, (boot, pressed) = conf._nes_text_tiles(
            [steps["rom_runs"]["expect"]["ocr"], pad["expect"]["ocr"]])
        self.assertNotEqual(boot, pressed)
        self.assertEqual(vdc[5], 0x80)
        self.assertEqual(io[0x404], [255, 0])
        self.assertEqual(io[0x405], [1, 0])
        self.assertEqual(len(screens), 2)
        for screen, rows in zip([*screens, vram[:1024]], [boot, boot, pressed]):
            expected = [64] * 1024
            expected[13 * 32:15 * 32] = [64 + t for t in rows]
            self.assertEqual(screen, expected)
        for i in range(1 + max(boot + pressed)):
            self.assertEqual(vram[1024 + i * 16:1040 + i * 16], list(tiles[i * 16:i * 16 + 8]) + [0] * 8)
        audio = pad["expect"]["audio"]
        self.assertTrue(audio["required"])
        self.assertEqual(io[0x800], [0])
        self.assertEqual(io[0x801], [0xFF])
        self.assertEqual(io[0x804], [0, 0x9F])
        self.assertEqual(io[0x805], [0xFF])
        self.assertEqual(io[0x806], [5] * 16 + [27] * 16)
        period = io[0x802][0] | io[0x803][0] << 8
        self.assertEqual(audio["tone_hz"], round(3579545 / (32 * period)))

    @staticmethod
    def run_snes(rom, limit=200_000):
        """Run a LoROM cartridge's 65816 on just the opcodes the text cartridge
        uses, from its emulation-mode reset vector, and return the PPU state it
        leaves: VRAM words, CGRAM bytes, BGMODE, BG1SC, BG12NBA, TM, INIDISP."""
        def fetch(addr):
            return rom[addr - 0x8000]
        pc, x, a, xwide, emulation = struct.unpack_from("<H", rom, 0x7FFC)[0], 0, 0, False, True
        vram, cgram, regs = [0] * 0x8000, [], {}
        vaddr, low, z = 0, 0, False
        def write(addr, value):
            nonlocal vaddr, low
            regs[addr] = value
            if addr == 0x2116: vaddr = (vaddr & 0xFF00) | value
            elif addr == 0x2117: vaddr = (vaddr & 0xFF) | value << 8
            elif addr == 0x2118: low = value
            elif addr == 0x2119:
                assert regs.get(0x2115) == 0x80
                vram[vaddr & 0x7FFF] = low | value << 8; vaddr += 1
            elif addr == 0x2122: cgram.append(value)
        for _ in range(limit):
            op = fetch(pc)
            if op == 0x80 and fetch(pc + 1) == 0xFE:
                break
            word = lambda: fetch(pc + 1) | fetch(pc + 2) << 8
            if op in (0x78, 0x18): pc += 1
            elif op == 0xFB: emulation = False; pc += 1
            elif op == 0xC2: xwide = xwide or bool(fetch(pc + 1) & 0x10); pc += 2
            elif op == 0xE2: pc += 2
            elif op == 0x9A: pc += 1
            elif op == 0xA2:
                if xwide: x = word(); pc += 3
                else: x = fetch(pc + 1); pc += 2
                z = x == 0
            elif op == 0xA9: a = fetch(pc + 1); z = a == 0; pc += 2
            elif op == 0x8D: write(word(), a); pc += 3
            elif op == 0x9C: write(word(), 0); pc += 3
            elif op == 0xBD: a = fetch(word() + x); z = a == 0; pc += 3
            elif op == 0xE8: x = (x + 1) & 0xFFFF; z = x == 0; pc += 1
            elif op == 0xCA: x = (x - 1) & 0xFFFF; z = x == 0; pc += 1
            elif op == 0xE0: z = x == word(); pc += 3
            elif op == 0xD0:
                offset = fetch(pc + 1)
                pc += 2 + (offset - 256 if offset & 0x80 else offset) if not z else 2
            else:
                raise AssertionError(f"opcode {op:02x} at {pc:04x}")
        else:
            raise AssertionError("never reached the idle loop")
        assert not emulation and xwide
        return vram, cgram, {k: regs.get(k) for k in (0x2105, 0x2107, 0x210B, 0x212C, 0x2100)}

    def test_snes_text_cartridge(self):
        rom = conf.snes_text_rom("FES SNES OK")
        self.assertEqual(len(rom), 32768)
        # A LoROM header Main_MiSTer's scoring takes: map $20, 32 KiB, no RAM,
        # USA, a checksum and complement that add up, reset at $8000.
        self.assertEqual(rom[0x7FD5:0x7FDA], bytes([0x20, 0x00, 0x05, 0x00, 0x01]))
        complement, checksum = struct.unpack_from("<HH", rom, 0x7FDC)
        self.assertEqual((complement ^ checksum, sum(rom) & 0xFFFF), (0xFFFF, checksum))
        self.assertEqual(rom[0], 0x78)  # sei at the reset vector
        vram, cgram, regs = self.run_snes(rom)
        # Mode 0, BG1's map at word $0400 and tiles at 0, BG1 shown, blank off.
        self.assertEqual(regs, {0x2105: 0, 0x2107: 4, 0x210B: 0, 0x212C: 1, 0x2100: 0x0F})
        self.assertEqual(cgram, [0xFF, 0x7F] + [0] * 6)  # white backdrop, black 1-3
        # Rows 14 and 15 hold nes_text_rom's layout, palette 0; the rest is tile 0.
        _, [rows] = conf._nes_text_tiles(["FES SNES OK"])
        self.assertEqual(vram[0x05C0:0x0600], list(rows))
        self.assertEqual(sum(1 for w in vram[0x0400:0x0800] if w), sum(1 for t in rows if t))
        # F (sorted E F K N O S: the second letter) is tiles 5 to 8; its top
        # bar doubled is plane 0 of the first rows, plane 1 clear.
        self.assertEqual(vram[8 * 5:8 * 5 + 2], [0x3F, 0x3F])
        with self.assertRaises(ValueError):
            conf.snes_text_rom("X" * 17)

    @staticmethod
    def run_gba(rom, limit=100_000):
        """Runs the cartridge's ARM code from 0x08000000 until it branches to
        itself: the few data-processing, load/store and branch forms the text
        cartridge uses. Returns DISPCNT and VRAM's first 76800 bytes."""
        regs, z, pc = [0] * 16, False, 0x08000000
        io, vram = {}, bytearray(0x18000)

        def word(address):
            return struct.unpack_from("<I", rom, address - 0x08000000)[0]
        for _ in range(limit):
            op = word(pc)
            cond, nxt = op >> 28, pc + 4
            take = cond == 0xE or (cond == 0x1 and not z)
            if (op >> 25) & 7 == 5:  # b / bne
                offset = op & 0xFFFFFF
                offset -= (1 << 24) if offset & 0x800000 else 0
                target = pc + 8 + 4 * offset
                if take and target == pc:
                    return io.get(0x04000000), bytes(vram[:76800])
                pc = target if take else nxt
                continue
            assert cond == 0xE, f"condition {cond:x} at {pc:08x}"
            rd, rn = (op >> 12) & 15, (op >> 16) & 15
            if (op >> 25) & 7 == 1:  # data processing, immediate
                rot = 2 * ((op >> 8) & 15)
                imm = ((op & 0xFF) >> rot | (op & 0xFF) << (32 - rot)) & 0xFFFFFFFF if rot else op & 0xFF
                opcode, s = (op >> 21) & 15, (op >> 20) & 1
                value = {0xD: imm, 0xC: regs[rn] | imm, 0x4: regs[rn] + imm, 0x2: regs[rn] - imm}[opcode]
                regs[rd] = value & 0xFFFFFFFF
                if s:
                    z = regs[rd] == 0
            elif op & 0x0FF000F0 == 0x01C000B0:  # strh rd, [rn]
                assert regs[rn] == 0x04000000
                io[regs[rn]] = regs[rd] & 0xFFFF
            elif op & 0x0FF00FFF == 0x04900004:  # ldr rd, [rn], #4
                regs[rd] = word(regs[rn])
                regs[rn] += 4
            elif op & 0x0FF00FFF == 0x04800004:  # str rd, [rn], #4
                assert 0x06000000 <= regs[rn] < 0x06018000
                struct.pack_into("<I", vram, regs[rn] - 0x06000000, regs[rd])
                regs[rn] += 4
            else:
                raise AssertionError(f"opcode {op:08x} at {pc:08x}")
            pc = nxt
        raise AssertionError("never reached the idle loop")

    def test_gba_text_cartridge(self):
        rom = conf.gba_text_rom("FES GBA OK")
        self.assertEqual(len(rom), 0x20000)
        # A header whose complement adds up, and a branch to the code at 0xC0.
        self.assertEqual((sum(rom[0xA0:0xBE]) + 0x19) & 0xFF, 0)
        self.assertEqual((rom[0xB2], rom[0:4]), (0x96, struct.pack("<I", 0xEA00002E)))
        dispcnt, vram = self.run_gba(rom)
        self.assertEqual(dispcnt, 0x0403)  # mode 3, BG2 on
        pixels = struct.unpack("<38400H", vram)
        # White but for the letters on rows 72 to 85 (glyph row 7 is blank): F is the first, its top
        # bar doubled (glyph row 0x7E) from x = 160 - 80 + 2.
        black = [i for i, v in enumerate(pixels) if v == 0]
        self.assertEqual(set(pixels), {0x7FFF, 0})
        self.assertEqual((min(black) // 240, max(black) // 240), (72, 85))
        self.assertEqual(pixels[72 * 240 + 40:72 * 240 + 56], (0x7FFF,) * 2 + (0,) * 12 + (0x7FFF,) * 2)
        with self.assertRaises(ValueError):
            conf.gba_text_rom("X" * 16)

    @staticmethod
    def run_megadrive(rom, version, read):
        """Runs the data cartridge's 68000 code, just the instructions it uses,
        until it branches to itself. read(address, reader) gives each word that
        the program compares; the reader is "68000", or "VRAM" or "CRAM" for a
        DMA there. Returns the VDP's registers, VRAM, CRAM and VSRAM (words)."""
        d, a, zero, stack, calls = [0] * 8, [0] * 8, [False], [], []
        regs, vram, cram, vsram = [0] * 32, [0xDEAD] * 0x8000, [0xDEAD] * 64, [0xDEAD] * 40
        port, first = [0, 0], []  # the data port's code and address; the first half of a command

        def word(at): return struct.unpack_from(">H", rom, at)[0]
        def long(at): return struct.unpack_from(">I", rom, at)[0]
        def signed(value, bits): return value - (value >> bits - 1 << bits)

        def data_write(value):
            memory = {1: vram, 3: cram, 5: vsram}[port[0]]
            memory[(port[1] >> 1) % len(memory)] = value
            port[1] += regs[15]

        def data_read():
            value = {0: vram, 8: cram}[port[0]][port[1] >> 1]
            port[1] += regs[15]
            return value if port[0] == 0 else value & 0x0EEE | 0x1000  # CRAM keeps nine bits, the rest is undefined

        def control(value):
            if not first and value >> 14 == 2:
                regs[value >> 8 & 31] = value & 0xFF
            elif not first:
                first.append(value)
            else:
                command = first.pop()
                port[:] = command >> 14 | value >> 2 & 12, command & 0x3FFF | (value & 3) << 14
                if value & 0x80:
                    length, source = regs[20] << 8 | regs[19], (regs[23] << 16 | regs[22] << 8 | regs[21]) * 2
                    # A DMA is switched on and stays within 128 KiB, where its source would wrap.
                    assert regs[1] & 0x10 and source >> 17 == (source + 2 * length - 1) >> 17
                    for at in range(source, source + 2 * length, 2):
                        data_write(read(at, "VRAM" if port[0] == 1 else "CRAM"))

        def store(address, size, value):
            if size == 4 and address == 0xA14000:
                assert value == 0x53454741  # "SEGA", which a console with TMSS waits for
                return
            for shift in range(8 * size - 16, -1, -16):
                {0xC00000: data_write, 0xC00004: control}[address](value >> shift & 0xFFFF)

        def decode(pc):
            """The instruction at pc: its action, which returns a new pc or None, and the address after it."""
            op, x = word(pc), word(pc + 2)
            r, n, near = op & 7, op >> 9 & 7, pc + 2 + signed(x, 16)
            if op >> 12 in (1, 2, 3):  # move
                size, mode, to, end = {1: 1, 2: 4, 3: 2}[op >> 12], op >> 3 & 7, op >> 6 & 7, pc + 2
                mask = (1 << 8 * size) - 1
                if mode < 2:
                    source = lambda: (d, a)[mode][r] & mask
                elif mode == 2:
                    assert a[r] == 0xC00000
                    source = data_read
                elif (mode, r) == (3, 7):
                    source = stack.pop
                elif mode == 3:
                    def source():
                        a[r] += size
                        return (read(a[r] - size, "68000") if a[r] > 0x10000 else word(a[r] - size))
                elif r == 0:
                    source, end = lambda: long(x), pc + 4
                elif r == 3:
                    source, end = lambda: word(pc + 2 + (x & 0xFF) + d[x >> 12]), pc + 4
                else:
                    value, end = (long(pc + 2), pc + 6) if size == 4 else (x, pc + 4)
                    source = lambda: value
                if to == 0:
                    def act():
                        value = source()
                        d[n], zero[0] = d[n] & ~mask | value, value == 0
                elif to == 1:
                    def act(): a[n] = source()
                elif to == 2:
                    def act(): store(a[n], size, source())
                elif to == 4:
                    def act(): stack[:] = divmod(source(), 0x10000)[::-1]
                else:
                    target, end = long(end), end + 4
                    def act(): store(target, size, source())
                return act, end
            if op >> 12 == 7:  # moveq
                return lambda: d.__setitem__(n, signed(op & 0xFF, 8) & 0xFFFFFFFF), pc + 2
            if op >> 12 == 6:  # bra, bsr, bne, beq
                kind, target = op >> 8 & 15, pc + 2 + signed(op & 0xFF, 8)
                def act():
                    if kind == 1:
                        calls.append(pc + 2)
                    return target if kind < 2 or (kind == 7) == zero[0] else None
                return act, pc + 2
            if op & 0xFFF8 == 0x51C8:  # dbra
                def act():
                    count = d[r] - 1 & 0xFFFF
                    d[r] = d[r] & ~0xFFFF | count
                    return near if count != 0xFFFF else None
                return act, pc + 4
            if op & 0xF1FF == 0x41F9:  # lea address,An
                return lambda: a.__setitem__(n, long(pc + 2)), pc + 6
            if op & 0xF1F8 in (0x41E8, 0x41F8):  # lea x(Ar),An or x(pc),An
                return lambda: a.__setitem__(n, near if op & 0x10 else a[r] + signed(x, 16)), pc + 4
            if op & 0xF1F8 in (0x8040, 0xC040, 0xD040, 0xB140):  # or, and, add Dr,Dn; eor Dn,Dr
                kind, to = op >> 12, r if op >> 12 == 11 else n
                def act():
                    p, q = d[n], d[r]
                    d[to] = d[to] & ~0xFFFF | {8: p | q, 12: p & q, 13: p + q, 11: p ^ q}[kind] & 0xFFFF
                return act, pc + 2
            if op & 0xF1F8 == 0xE088:  # lsr.l
                return lambda: d.__setitem__(r, d[r] >> (n or 8)), pc + 2
            action, length = {
                0x46FC: (lambda: None, 4),                                                      # move to sr
                0x4845: (lambda: d.__setitem__(5, d[5] >> 16 | (d[5] & 0xFFFF) << 16), 2),      # swap d5
                0x4A46: (lambda: zero.__setitem__(0, d[6] & 0xFFFF == 0), 2),                   # tst d6
                0x4E75: (calls.pop, 2),                                                         # rts
                0xCAFC: (lambda: d.__setitem__(5, (d[5] & 0xFFFF) * x), 4),                     # mulu #x,d5
                0x0645: (lambda: d.__setitem__(5, d[5] & ~0xFFFF | d[5] + x & 0xFFFF), 4),      # add #x,d5
                0xB5FC: (lambda: zero.__setitem__(0, a[2] == long(pc + 2)), 6),                 # cmpa.l #x,a2
                0xC039: (lambda: zero.__setitem__(0, d[0] & version == 0), 6),                  # and.b $A10001,d0
                0x0839: (lambda: zero.__setitem__(0, not version >> x & 1), 8),                 # btst #x,$A10001
            }[op]
            return action, pc + length

        known, pc = {}, long(4)
        while word(pc) != 0x60FE:
            if pc not in known:
                known[pc] = decode(pc)
            action, following = known[pc]
            pc = action() or following
        return regs, vram, cram, vsram

    def test_megadrive_data_cartridge(self):
        rom = conf.megadrive_data_rom(size=0x20000)  # one block of data
        pal = conf.megadrive_data_rom(pal=True, size=0x20000)
        # A header that names the console, the ROM's size and the region, and the sum of the words after it.
        self.assertEqual((rom[0x100:0x110], rom[0x1F0:0x1F4], pal[0x1F0:0x1F4]), (b"SEGA MEGA DRIVE ", b"U   ", b"E   "))
        self.assertEqual(rom[:0x1F0] + rom[0x1F1:], pal[:0x1F0] + pal[0x1F1:])
        self.assertEqual(struct.unpack_from(">4I", rom, 0x1A0), (0, 0x1FFFF, 0xFF0000, 0xFFFFFF))
        words = struct.unpack(">65536H", rom)
        self.assertEqual(words[0x18E // 2], sum(words[0x100:]) & 0xFFFF)
        self.assertEqual(words[0x8000:0x8003], (0x4F5D, 0xCF5C, 0x4F5B))  # block 1, step $7FFF
        full = conf.megadrive_data_rom()
        self.assertEqual((len(full), full[0x200:0x2B2]), (1 << 20, rom[0x200:0x2B2]))
        self.assertEqual(struct.unpack_from(">H", full, 0xFFFFE)[0], (15 * 0x3D29 + 0x1234 + 32767) & 0xFFFF)

        tiles, (fails, ntsc_passes, pal_passes) = conf._nes_text_tiles(
            [conf.MEGADRIVE_FAIL_TEXT, conf.MEGADRIVE_NTSC_TEXT, conf.MEGADRIVE_PAL_TEXT])
        for version, rows in ((0xA1, ntsc_passes), (0xE0, pal_passes)):  # overseas NTSC with TMSS, PAL without
            regs, vram, cram, vsram = self.run_megadrive(rom, version, lambda at, reader: words[at // 2])
            # The text on rows 14 and 15 of plane A, all else blank; black on white, 32 columns, screen on.
            self.assertEqual(vram[0x61C0:0x6200], list(rows))
            self.assertFalse(any(vram[0x400:0x61C0] + vram[0x6200:]))
            self.assertEqual((cram[:2], vsram[:2], regs[1] & 0x54, regs[2], regs[7], regs[12], regs[16]),
                             ([0x0EEE, 0], [0, 0], 0x44, 0x30, 0, 0, 0))
            for tile in range(1 + max(rows)):
                pixels = b"".join(struct.pack(">H", w) for w in vram[16 * tile:16 * tile + 16])
                self.assertEqual([int(p) for p in pixels.hex()],
                                 [line >> bit & 1 for line in tiles[16 * tile:16 * tile + 8] for bit in range(7, -1, -1)])
        # One bit that arrives too late once, in the second pass, is enough for any reader.
        for reader in ("68000", "VRAM", "CRAM"):
            seen = []
            def late(at, by):
                if (at, by) == (0x1FFFE, reader):
                    seen.append(words[at // 2])
                    return seen[-1] if len(seen) == 1 else seen[-1] & seen[-1] - 1
                return words[at // 2]
            with self.subTest(reader=reader):
                self.assertEqual(self.run_megadrive(rom, 0xA0, late)[1][0x61C0:0x6200], list(fails))
                self.assertEqual(len(seen), 2)

    def test_every_fixture_is_deterministic(self):
        for name, make in conf.FIXTURES.items():
            if make is conf.pc386_freedos:
                continue  # built by the pc386 FreeDOS builder: test_pc386_freedos
            if make is conf.nes_240p_suite:
                continue  # downloaded and digest-checked: test_nes_240p_suite
            self.assertEqual(make(), make(), name)

    def test_nes_240p_suite(self):
        data = b"NES fixture"
        digest = hashlib.sha256(data).hexdigest()
        with mock.patch.object(conf.urllib.request, "urlopen", side_effect=lambda *a, **kw: io.BytesIO(data)) as urlopen, \
                mock.patch.object(conf, "NES_240P_SHA256", digest):
            self.assertEqual(conf.nes_240p_suite(), data)
            urlopen.assert_called_once_with(conf.NES_240P_URL, timeout=60)
        with mock.patch.object(conf.urllib.request, "urlopen", return_value=io.BytesIO(data)), \
                mock.patch.object(conf, "NES_240P_SHA256", "0" * 64):
            with self.assertRaisesRegex(ValueError, "pinned digest"):
                conf.nes_240p_suite()

    def test_pc386_freedos(self):
        commands = []

        def run(cmd, **kw):
            commands.append((cmd, kw))
            if cmd[1:2] == ["scripts/build_pc386_freedos_image.py"]:
                image = Path(kw["cwd"]) / "build/sim/fes-pc386/freedos.img"
                image.parent.mkdir(parents=True, exist_ok=True)
                image.write_bytes(b"disk")
            return subprocess.CompletedProcess(cmd, 0)
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(conf, "MISTEROSS", Path(tmp)), \
                mock.patch.object(conf.subprocess, "run", run):
            self.assertEqual(conf.pc386_freedos(), b"disk")
        (build, build_kw), *copies = commands
        self.assertEqual(build[1:], ["scripts/build_pc386_freedos_image.py", "--profile", "boot", "--download"])
        self.assertTrue(build_kw["check"])
        self.assertEqual([mcopy[-1] for mcopy, _ in copies], ["::FESBEEP.COM", "::FESMOUSE.COM"])
        for mcopy, mcopy_kw in copies:
            self.assertEqual(mcopy[:2], ["mcopy", "-i"])
            self.assertTrue(mcopy[2].endswith("@@32256"), "the FAT16 partition at sector 63")
            self.assertTrue(mcopy_kw["check"])
            self.assertEqual(mcopy_kw["env"]["SOURCE_DATE_EPOCH"], "1793016000", "the builder's file time")


class Spec(unittest.TestCase):
    def write(self, cores):
        tmp = Path(tempfile.mkdtemp()) / "spec.json"
        tmp.write_text(json.dumps({"format": 1, "cores": cores}))
        return tmp

    def test_checked_in_spec_loads(self):
        spec = conf.load_spec()
        for core in ("fes.zx81", "fes.spectrum", "fes.c64", "fes.atari-st"):
            self.assertIn(core, spec["cores"])

    def test_key_tokens(self):
        self.assertEqual(conf.key_tap("p"), (0x1013, 0))
        self.assertEqual(conf.key_tap("shift+2"), (0x101F, 0x02))
        self.assertEqual(conf.key_tap("ctrl+p"), (0x1013, 0x01))
        self.assertEqual(conf.key_tap("enter"), (0x1028, 0))
        for bad in ("hyper+p", "pp", "shift+"):
            with self.assertRaises(ValueError):
                conf.key_tap(bad)

    def test_rejects_bad_steps(self):
        bad = [
            [{"name": "a", "keys": ["p"], "mouse": [1, 1, 0]}],
            [{"name": "a"}],
            [{"keys": ["p"], "expect": {"change": 0.1}}],
            [{"name": "a", "keys": ["nope"]}],
            [{"name": "a", "media": ["change-disk", "missing.d64"]}],
            [{"name": "a", "keys": ["p"], "expect": {"pixels": 1}}],
            [{"name": "a", "keys": ["p"]}, {"name": "a", "keys": ["q"]}],
        ]
        for steps in bad:
            with self.subTest(steps=steps), self.assertRaises(ValueError):
                conf.load_spec(self.write({"fes.x": {"steps": steps}}))

    def test_axis_step_checks_player_axis_and_range(self):
        good = {"name": "paddle", "axis": [1, "left-y", -24000], "expect": {"capture": True}}
        self.assertEqual(conf.load_spec(self.write({"mister.pong": {"steps": [good]}}))
                         ["cores"]["mister.pong"]["steps"], [good])
        for axis in ([], [0, "left-y"], [2, "left-y", 1], [True, "left-y", 1],
                     [0, "bad", 1], [0, [], 1], [0, "left-y", 32768], [0, "left-y", True]):
            with self.subTest(axis=axis), self.assertRaises(ValueError):
                conf.load_spec(self.write({"mister.pong": {"steps": [{"name": "axis", "axis": axis}]}}))
        for capture in (False, 1, "true"):
            with self.subTest(capture=capture), self.assertRaises(ValueError):
                conf.load_spec(self.write({"mister.pong": {"steps": [{"name": "axis", "axis": [0, "left-y", 1],
                                                                      "expect": {"capture": capture}}]}}))

    def test_pong_paddle_requires_a_captured_low_high_pair(self):
        low = {"name": "low", "axis": [0, "left-y", -24000], "expect": {"capture": True}}
        high = {"name": "high", "axis": [0, "left-y", 24000],
                "expect": {"capture": True, "pong_paddle": 1}}
        self.assertEqual(conf.load_spec(self.write({"mister.pong": {"steps": [low, high]}}))
                         ["cores"]["mister.pong"]["steps"], [low, high])
        bad = [
            ("mister.pong", [high]),
            ("mister.pong", [low, {**high, "expect": {"capture": True, "pong_paddle": 2}}]),
            ("mister.pong", [{**low, "expect": {}}, high]),
            ("mister.pong", [low, {**high, "axis": [0, "left-y", -1]}]),
            ("fes.other", [low, high]),
        ]
        for core, steps in bad:
            with self.subTest(core=core, steps=steps), self.assertRaises(ValueError):
                conf.load_spec(self.write({core: {"steps": steps}}))

    def test_pending_lists_uncovered_media_and_mouse(self):
        steps = [{"covers": ["fes.media.atari-st-floppy"]}]
        interfaces = ["fes.keyboard.hid", "fes.media.atari-st-floppy", "fes.media.atari-st-floppy-write",
                      "fes.mouse.relative", "fes.video.fixed-720p60"]
        self.assertEqual(conf.pending_interfaces(steps, interfaces),
                         ["fes.media.atari-st-floppy-write", "fes.mouse.relative"])

    def test_spec_covers_every_declared_kind_for_its_cores(self):
        audio = "fes.audio.pcm-s16-stereo-48k"
        # What each sealed DE25 package declares (fes.media/mouse/audio only).
        declared = {
            "fes.zx81": [audio, "fes.media.zx81-tape", "fes.media.zx81-tape-write", "fes.machine.model"],
            "fes.spectrum": [audio, "fes.media.spectrum-tape", "fes.media.spectrum-disk",
                             "fes.media.spectrum-disk-plus3", "fes.media.spectrum-disk-trdos",
                             "fes.media.spectrum-snapshot", "fes.media.spectrum-snapshot-128",
                             "fes.media.spectrum-snapshot-plus3", "fes.machine.model"],
            "fes.c64": [audio, "fes.media.c64-disk", "fes.media.c64-disk-write",
                        "fes.media.c64-tape", "fes.machine.model"],
            "fes.atari-st": [audio, "fes.mouse.relative", "fes.media.atari-st-floppy",
                             "fes.media.atari-st-floppy-write", "fes.media.atari-st-floppy-geometry"],
            "fes.pcxt-dos": [audio, "fes.media.pcxt-floppy", "fes.media.pcxt-floppy-write"],
            "fes.pc386": [audio, "fes.mouse.relative", "fes.media.ata-disk"],
            "fes.model3": [audio],
            "mister.nes": [audio, "fes.media.blob", "fes.media.blob-stream"],
            "mister.fes-pce": [audio, "fes.media.blob", "fes.media.blob-stream"],
            "mister.snes": [audio, "fes.media.blob", "fes.media.blob-stream"],
            "mister.megacd": [audio, "fes.media.blob", "fes.media.blob-stream"],
            "mister.gba": [audio, "fes.media.blob", "fes.media.blob-stream"],
            "mister.pong": [audio, "fes.media.blob", "fes.media.blob-stream"],
            "fes.cdi": [audio, "fes.media.atapi-cd", "fes.mouse.relative"],
            **{f"mister.{name}": [audio, "fes.media.blob", "fes.media.blob-stream"] for name in (
                "gameboy", "neogeo", "psx", "n64", "megadrive", "svi328", "jtcps1", "jtcps15", "jtcps2", "jts16", "jts16b", "jts18",
                "jtoutrun", "jtharier", "jtshanon",
                "pacman", "pengo", "druaga", "timepilot", "arkanoid", "ladybug", "taitosj", "colecovision")},
        }
        # Checks not written yet must show as pending, never as covered.
        pending = {}
        spec = conf.load_spec()["cores"]
        self.assertEqual(set(spec), set(declared))
        for core, interfaces in declared.items():
            self.assertEqual(conf.pending_interfaces(spec[core]["steps"], interfaces,
                                                     spec[core].get("not_applicable")),
                             pending.get(core, []), core)
        self.assertEqual(list(spec["fes.zx81"]["not_applicable"]), [audio])
        self.assertEqual(list(spec["mister.nes"]["not_applicable"]), [audio])
        self.assertEqual(list(spec["mister.snes"]["not_applicable"]), [audio])
        self.assertEqual(list(spec["mister.gba"]["not_applicable"]), [audio])

    def test_pong_audio_is_required_during_live_game(self):
        steps = conf.load_spec()["cores"]["mister.pong"]["steps"]
        sound_index = next(i for i, step in enumerate(steps) if step.get("name") == "game_sound")
        started_index = next(i for i, step in enumerate(steps) if step.get("name") == "game_started")
        sound = steps[sound_index]
        self.assertGreater(sound_index, started_index)
        self.assertEqual(sound["api"], "/api/v1/session")
        self.assertIn("fes.audio.pcm-s16-stereo-48k", sound["covers"])
        self.assertTrue(sound["expect"]["audio"]["required"])
        self.assertGreater(sound["expect"]["audio"]["min_rms"], 0)
        self.assertGreaterEqual(sound["settle"], 10)

    def test_zx81_runs_every_model_and_is_put_back(self):
        steps = conf.load_spec()["cores"]["fes.zx81"]["steps"]
        models = [(i, s["put"]["machine_model"]) for i, s in enumerate(steps) if "put" in s]
        # The Timex machines run with the memory they were sold with.
        self.assertEqual([(m["model"], m["memory"]) for _, m in models], [(2, 1), (3, 1), (1, 0), (0, 0)])
        self.assertEqual(models[-1][0], len(steps) - 1, "the last step leaves the setup as a ZX81")
        for (start, _), (end, _) in zip(models, models[1:]):
            loads = [s for s in steps[start:end] if s.get("expect", {}).get("ocr") == "FES TAPE OK"]
            self.assertEqual(len(loads), 1)
        zx80 = steps[models[2][0]:]
        # A ZX80 .o is the entry's cassette, selected before launch.
        self.assertEqual([s["cli"][0] for s in zx80 if "cli" in s],
                         ["core-media-install", "core-media-select", "launch", "stop"])
        self.assertFalse(any({"saved_tape", "saved_tapes_now"} & set(s.get("expect", {})) for s in zx80))

    def test_spectrum_runs_as_every_model_and_is_put_back(self):
        steps = conf.load_spec()["cores"]["fes.spectrum"]["steps"]
        models = [s["put"]["machine_model"]["model"] for s in steps if "put" in s]
        self.assertEqual(models, [1, 2, 3, 0])
        self.assertIn("put", steps[-1], "the last step leaves the setup as a 48K")
        # The kit takes a setting only while nothing runs.
        running = [s["cli"][0] if "cli" in s else "put" for s in steps if "put" in s or s.get("cli", [""])[0] in ("stop", "launch")]
        self.assertEqual(running, ["stop", "put", "launch"] * 3 + ["stop", "put"])

    def test_c64_media_extensions_follow_the_sealed_package(self):
        steps = conf.load_spec()["cores"]["fes.c64"]["steps"]
        disk = "fes.media.c64-disk"
        tape = "fes.media.c64-tape"

        def selected(*extensions):
            return {s.get("name"): s for s in conf.applicable_steps(steps, [disk, *extensions])}

        self.assertIn("program_runs", selected())
        self.assertNotIn("work_disk_made", selected(tape))
        self.assertNotIn("c64_tape_mounts", selected(disk + "-write"))
        current = selected(tape, disk + "-write")
        self.assertEqual(current["fresh_disk_changed"]["expect"], {"shelf_kept": "{work}"})
        tap = conf.FIXTURES[current["c64_tape_mounts"]["media"][1]]()
        self.assertEqual(tap[:14], b"C64-TAPE-RAW\x01\x00")
        self.assertEqual(int.from_bytes(tap[16:20], "little"), len(tap) - 20)
        self.assertEqual(current["c64_tape_runs"]["expect"]["ocr"], "REAL TAPE 42")
        with self.assertRaisesRegex(ValueError, "requires_interface"):
            conf.load_spec(self.write({"fes.x": {"steps": [{"keys": ["x"], "requires_interface": tape}]}}))

    def test_c64_runs_as_every_model_and_is_put_back(self):
        steps = conf.load_spec()["cores"]["fes.c64"]["steps"]
        models = [s["put"]["machine_model"]["model"] for s in steps if "put" in s]
        self.assertEqual(models, [1, 2, 3, 4, 5, 0])
        self.assertIn("put", steps[-1], "the last step leaves the setup as a PAL C64")
        # Each model proves its own clock: the SID pitch follows it.
        tones = [s["name"] for s in steps if s.get("expect", {}).get("audio", {}).get("tone_hz")]
        self.assertEqual(len(tones), 6)

    def test_put_is_the_body_of_an_api_step(self):
        for bad in ({"name": "a", "keys": ["p"], "put": {}}, {"name": "a", "api": "/api/v1/x", "put": "body"}):
            with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, "put"):
                conf.load_spec(self.write({"fes.x": {"steps": [bad]}}))

    def test_key_gap_is_bounded_seconds(self):
        steps = [{"name": "a", "keys": ["p"]}]
        spec = conf.load_spec(self.write({"fes.x": {"key_gap": 0.6, "steps": steps}}))
        self.assertEqual(spec["cores"]["fes.x"]["key_gap"], 0.6)
        for gap in (0.1, 3, True, "0.6"):
            with self.subTest(gap=gap), self.assertRaisesRegex(ValueError, "key_gap"):
                conf.load_spec(self.write({"fes.x": {"key_gap": gap, "steps": steps}}))

    def test_zx81_paces_keys(self):
        self.assertGreaterEqual(conf.load_spec()["cores"]["fes.zx81"]["key_gap"], 0.5)

    def test_api_step_shape(self):
        for step in ({"name": "a", "api": "http://x/api/v1/session"},
                     {"name": "a", "keys": ["p"], "expect": {"saved_tape": "saved"}},
                     {"name": "a", "keys": ["p"], "bind": {"game": "game_id"}},
                     {"name": "a", "api": "/api/v1/x", "expect": {"saved_tape": "saved"}},
                     {"name": "a", "cli": ["core-hard-disk-install", "fixture:nope.img"]}):
            path = self.write({"fes.x": {"steps": [step]}})
            with self.subTest(step=step), self.assertRaises(ValueError):
                conf.load_spec(path)
        conf.load_spec(self.write({"fes.x": {"steps": [{"name": "a", "api": "/api/v1/session", "bind": {"g": "game_id"}}]}}))

    def test_no_media_video_needs_a_reason(self):
        steps = [{"name": "a", "keys": ["p"]}]
        conf.load_spec(self.write({"fes.x": {"no_media_video": "the console shows black with no cartridge",
                                             "steps": steps}}))
        for reason in ("short", 1):
            with self.subTest(reason=reason), self.assertRaises(ValueError):
                conf.load_spec(self.write({"fes.x": {"no_media_video": reason, "steps": steps}}))

    def test_not_applicable_needs_a_reason(self):
        for na in ({"fes.audio.x": "short"}, {"fes.keyboard.hid": "a reason that is long enough here"}):
            path = self.write({"fes.x": {"not_applicable": na, "steps": [{"name": "a", "keys": ["p"]}]}})
            with self.subTest(na=na), self.assertRaises(ValueError):
                conf.load_spec(path)

    def test_text_keys(self):
        self.assertEqual(conf.expand_keys(["text:poke54276,17", "enter"]),
                         ["p", "o", "k", "e", "5", "4", "2", "7", "6", "comma", "1", "7", "enter"])
        self.assertEqual(conf.expand_keys(["text:beep 2,9"])[4], "space")
        with self.assertRaises(ValueError):
            conf.expand_keys(['text:load"$"'])
        self.assertEqual(conf.key_tap("ctrl+alt+delete"), (0x104C, 0x05))

    def test_bind_needs_cli(self):
        path = self.write({"fes.x": {"steps": [{"name": "a", "keys": ["p"], "bind": {"g": "game_id"}}]}})
        with self.assertRaises(ValueError):
            conf.load_spec(path)

    def test_audio_expectation_needs_min_rms(self):
        for audio in ({"tone_hz": 440}, {"min_rms": 1, "pitch": 2}, {"min_rms": 1, "required": False}):
            path = self.write({"fes.x": {"steps": [{"name": "a", "keys": ["p"], "expect": {"audio": audio}}]}})
            with self.subTest(audio=audio), self.assertRaises(ValueError):
                conf.load_spec(path)

    def test_boot_screen_needs_a_known_core(self):
        step = {"name": "a", "cli": ["launch", "g"], "expect": {"boot_screen": True}}
        conf.load_spec(self.write({"fes.c64": {"steps": [step]}}))
        for core, expect in (("fes.x", {"boot_screen": True}), ("fes.c64", {"boot_screen": "yes"})):
            path = self.write({core: {"steps": [dict(step, expect=expect)]}})
            with self.subTest(core=core, expect=expect), self.assertRaises(ValueError):
                conf.load_spec(path)


class Audio(unittest.TestCase):
    def wav(self, seconds, tone=None, amplitude=8000):
        import math, wave
        path = Path(tempfile.mkdtemp()) / "a.wav"
        frames = bytearray()
        for i in range(int(48000 * seconds)):
            v = int(amplitude * math.sin(2 * math.pi * tone * i / 48000)) if tone else 0
            frames += struct.pack("<hh", v, v)
        with wave.open(str(path), "wb") as f:
            f.setnchannels(2); f.setsampwidth(2); f.setframerate(48000); f.writeframes(bytes(frames))
        return path

    def test_tone_at_the_right_rate(self):
        windows = conf.audio_windows(self.wav(1.0, 807.3))
        self.assertTrue(all(abs(f - 807.3) < 807.3 * 0.03 for _, f in windows))
        ok, note = conf.judge_audio(windows, {"tone_hz": 807.3, "tolerance": 0.03, "min_rms": 500})
        self.assertTrue(ok, note)
        # The same tone played 5% fast is the wrong rate.
        ok, note = conf.judge_audio(conf.audio_windows(self.wav(1.0, 847.7)),
                                    {"tone_hz": 807.3, "tolerance": 0.03, "min_rms": 500})
        self.assertFalse(ok, note)

    def test_silence_and_quiet_fail(self):
        self.assertFalse(conf.judge_audio(conf.audio_windows(self.wav(1.0)), {"min_rms": 300})[0])
        quiet = conf.audio_windows(self.wav(1.0, 440, amplitude=100))
        self.assertFalse(conf.judge_audio(quiet, {"min_rms": 300})[0])
        self.assertTrue(conf.judge_audio(conf.audio_windows(self.wav(1.0, 440)), {"min_rms": 300})[0])

    def test_a_short_tone_is_not_held(self):
        ok, note = conf.judge_audio(conf.audio_windows(self.wav(0.3, 440)),
                                    {"tone_hz": 440, "min_rms": 500})
        self.assertFalse(ok, note)


class Units(unittest.TestCase):
    def test_both_reply_shapes(self):
        unit = {"interface": {"id": "fes.media.pcxt-floppy"}, "state": "ready"}
        self.assertEqual(conf.media_unit_states({"core_package": {"media_units": [unit]}}),
                         {"fes.media.pcxt-floppy": "ready"})
        self.assertEqual(conf.media_unit_states({"CorePackage": {"media_units": [unit]}}),
                         {"fes.media.pcxt-floppy": "ready"})
        self.assertEqual(conf.media_unit_states({}), {})


class Frames(unittest.TestCase):
    def test_pong_paddle_requires_a_tall_moving_shape_on_the_correct_side(self):
        width, height = 100, 100

        def frame(left_y, right_y, ball_y):
            raw = bytearray(width * height * 3)
            for x0, y0, w, h in ((12, left_y, 3, 10), (81, right_y, 3, 10),
                                 (78, 4, 3, 20), (20, ball_y, 3, 3)):
                for y in range(y0, y0 + h):
                    for x in range(x0, x0 + w):
                        i = (y * width + x) * 3
                        raw[i:i + 3] = b"\xff\xff\xff"
            return bytes(raw)

        low, left, both, ball = (frame(15, 15, 40), frame(70, 15, 45),
                                 frame(70, 70, 50), frame(15, 15, 60))

        def check(a, b, player):
            with mock.patch("scripts.de25_conformance.png_dimensions", return_value=(width, height)), \
                 mock.patch("scripts.de25_conformance.rgb", side_effect=[a, b]):
                return conf.pong_paddle_change(Path("before"), Path("after"), player)[0]

        self.assertTrue(check(low, left, 1))
        self.assertFalse(check(low, left, 2))
        self.assertTrue(check(left, both, 2))
        self.assertFalse(check(left, both, 1))
        self.assertFalse(check(low, low, 1))
        self.assertFalse(check(low, ball, 1))
        self.assertFalse(check(left, low, 1), "movement in the wrong direction must fail")
        with mock.patch("scripts.de25_conformance.png_dimensions", side_effect=[(width, height), (99, 100)]):
            self.assertFalse(conf.pong_paddle_change(Path("before"), Path("after"), 1)[0])
    def test_text_rows_finds_and_splits_rows(self):
        width, height = 64, 60
        raw = bytearray(width * height * 3)
        def stripes(y0, y1):
            for y in range(y0, y1):
                for x in range(0, width, 4):
                    i = (y * width + x) * 3
                    raw[i:i + 6] = bytes([255]) * 6
        stripes(2, 12)    # one row
        stripes(20, 30)   # another
        stripes(36, 56)   # two rows with no gap between them
        bands = conf.text_rows(bytes(raw), width, min_edges=4, pad=0)
        self.assertEqual(bands, [(2, 12), (20, 30), (36, 46), (46, 56)])
        self.assertEqual(conf.text_rows(bytes(width * height * 3), width), [])

    def test_text_rows_finds_native_7px_rows_without_bleed(self):
        width, height = 384, 272
        bg = bytes([46, 44, 155])
        fg = bytes([112, 109, 235])
        raw = bytearray(bg * (width * height))

        def paint_text(y0, y1):
            for y in range(y0, y1):
                for x in range(40, 220, 3):
                    i = (y * width + x) * 3
                    raw[i:i + 3] = fg

        # Simulate C64 7px rows: reverse-video row (171..178) with 1px solid bar
        # on y=178 (4 transitions), then 664 BLOCKS FREE. (179..186) and READY. (187..194).
        paint_text(171, 178)
        raw[(178 * width + 48) * 3:(178 * width + 250) * 3] = fg * (250 - 48)
        paint_text(179, 186)
        paint_text(187, 194)

        self.assertEqual(conf.text_rows(bytes(raw), width), [(171, 178), (179, 186), (187, 194)])
        self.assertEqual(conf.text_rows(b"", width), [])
        self.assertEqual(conf.text_rows(bytes(raw), 0), [])

    def test_text_rows_preserves_hd_threshold_and_padding(self):
        width, height = 1280, 720
        raw = bytearray(width * height * 3)

        def paint_text(y0, y1):
            for y in range(y0, y1):
                for x in range(40, 400, 4):
                    i = (y * width + x) * 3
                    raw[i:i + 6] = bytes([255]) * 6

        paint_text(100, 107)  # 7px noise: ignored at >=500p
        paint_text(200, 220)  # 20px text row: kept with pad=4
        self.assertEqual(conf.text_rows(bytes(raw), width), [(196, 224)])

    def test_frame_delta(self):
        a = bytes(300)
        self.assertEqual(conf.frame_delta(a, a), 0.0)
        b = bytes([255]) * 300
        self.assertEqual(conf.frame_delta(a, b), 1.0)
        dark = bytes([10]) * 300
        self.assertEqual(conf.frame_delta(a, dark), 0.0)
        self.assertEqual(conf.frame_delta(a, dark, threshold=24), 1.0)
        self.assertIsNone(conf.frame_delta(a, bytes(3)))
        self.assertIsNone(conf.frame_delta(b"", b""))

    @unittest.skipUnless(shutil.which("ffmpeg"), "ffmpeg not installed")
    def test_picture_change_across_a_display_mode_change(self):
        def png(path, width, height, colour):
            rows = b"".join(b"\0" + b"".join(bytes(colour(x / width, y / height)) for x in range(width))
                            for y in range(height))
            chunk = lambda kind, data: (struct.pack(">I", len(data)) + kind + data
                                        + struct.pack(">I", zlib.crc32(kind + data)))
            path.write_bytes(conf.PNG_MAGIC + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0))
                             + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))
            return path

        def picture(x, y):  # a bright box with fine stripes in it, on black
            inside = 0.25 < x < 0.75 and 0.25 < y < 0.75
            return (255, 255, 0) if inside and int(x * 96) % 2 else (0, 0, 0)

        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp)
            shell = png(tmp / "shell.png", 768, 280, picture)
            same = png(tmp / "same.png", 720, 240, picture)
            title = png(tmp / "title.png", 720, 240, lambda x, y: (0, 0, 255) if y < 0.5 else (0, 0, 0))
            self.assertEqual(conf.picture_change(shell, same), (0.0, " (768x280 to 720x240)"))
            delta, note = conf.picture_change(shell, title)
            self.assertGreater(delta, 0.3)
            self.assertEqual(note, " (768x280 to 720x240)")
            self.assertEqual(conf.picture_change(same, same), (0.0, ""))
            truncated = tmp / "truncated.png"
            truncated.write_bytes(title.read_bytes()[:40])
            self.assertIsNone(conf.picture_change(shell, truncated)[0])

    def test_normalise(self):
        self.assertIn(conf.normalise("blocks free"), conf.normalise("664 BLOCKS\nFREE."))


def units(state, interface="fes.media.x-disk"):
    return {"state": "active", "core_package": {"media_units": [
        {"unit": 0, "interface": {"id": interface, "major": 1, "minor": 0}, "state": state}]}}


class FakeHost:
    def __init__(self, tap_ok=True, cli_rc=0, unit_state="ready", later=None):
        self.taps, self.calls = [], []
        self.tap_ok, self.cli_rc, self.unit_state = tap_ok, cli_rc, unit_state
        self.later = list(later or [])

    def req(self, path):
        return units(self.later.pop(0) if self.later else self.unit_state)

    def input_session(self):
        return "s1"

    def tap(self, session_id, token):
        self.taps.append(token)
        return {"ok": self.tap_ok}

    replies = {}

    def cli(self, *args):
        self.calls.append(args)
        reply = self.replies.get(args[0], units(self.unit_state))
        return self.cli_rc, reply, "ok"


class FakeRecorder:
    tone = None

    def __init__(self, evidence, kit):
        self.path = Path(evidence) / "a.wav"

    def start(self):
        pass

    def stop(self):
        Audio.wav(Audio(), 1.0, self.tone).replace(self.path)


class Run(unittest.TestCase):
    def run_steps(self, steps, host, frames, ocr_text="", **kw):
        out = Path(tempfile.mkdtemp())
        seq = iter(frames)
        with mock.patch.object(conf, "grab", lambda video, dest: dest.write_bytes(b"png") or True), \
             mock.patch.object(conf, "rgb", lambda path: next(seq)), \
             mock.patch.object(conf, "ocr", lambda path: ocr_text), \
             mock.patch.object(conf.time, "sleep", lambda s: None):
            return conf.run("fes.x", steps, ["fes.media.x-disk"], host, "/dev/null", out, **kw)

    def test_keys_change_frame_and_idle(self):
        still, moved = bytes(300), bytes([255]) * 300
        steps = [{"name": "k", "keys": ["p"], "covers": ["fes.keyboard.hid"],
                  "expect": {"idle_max": 0.0001, "change": 0.0003}}]
        # start/idle, idle/after
        report = self.run_steps(steps, FakeHost(), [still, still, still, moved])
        self.assertEqual(report["checks"]["k"]["ok"], True, report)
        self.assertEqual(report["pending"], ["fes.media.x-disk"])
        report = self.run_steps(steps, FakeHost(), [still, still, still, still])
        self.assertFalse(report["checks"]["k"]["ok"])
        report = self.run_steps(steps, FakeHost(), [still, moved, moved, still])
        self.assertFalse(report["checks"]["k"]["ok"], "a moving screen is not an idle baseline")
        report = self.run_steps(steps, FakeHost(tap_ok=False), [still, still, still, moved])
        self.assertFalse(report["checks"]["k"]["ok"])

    def test_media_needs_the_unit_ready(self):
        steps = [{"name": "m", "media": ["change-disk", "c64-fes-blank.d64"], "covers": ["fes.media.x-disk"]}]
        host = FakeHost()
        report = self.run_steps(steps, host, [])
        self.assertTrue(report["checks"]["m"]["ok"], report)
        self.assertEqual(report["pending"], [])
        self.assertEqual(host.calls[0][0], "change-disk")
        self.assertTrue(host.calls[0][1].endswith("c64-fes-blank.d64"))
        self.assertTrue(Path(host.calls[0][1]).is_file())
        loading = FakeHost(unit_state="loading", later=["loading", "ready"])
        self.assertTrue(self.run_steps(steps, loading, [])["checks"]["m"]["ok"], "loading then ready")
        self.assertFalse(self.run_steps(steps, FakeHost(unit_state="empty"), [])["checks"]["m"]["ok"])
        self.assertFalse(self.run_steps(steps, FakeHost(cli_rc=1), [])["checks"]["m"]["ok"])
        other = [{"name": "m", "media": ["change-disk", "c64-fes-blank.d64"], "covers": ["fes.media.y-disk"]}]
        self.assertFalse(self.run_steps(other, FakeHost(), [])["checks"]["m"]["ok"], "no unit for the covered kind")

    def test_cli_binds_values_for_later_steps(self):
        host = FakeHost()
        host.replies = {"shelf-new": {"game_id": "g1", "media_id": "m1"},
                        "shelf": {"disks": [{"game_id": "g1", "kept": "changes", "kept_revision": "r1"}]}}
        steps = [{"name": "made", "cli": ["shelf-new", "{core_id}", "T {stamp}", "{package_id}", "freedos"],
                  "bind": {"game": "game_id", "media": "media_id"}},
                 {"name": "in", "cli": ["insert-library-disk", "{game}", "{media}"],
                  "covers": ["fes.media.x-disk"], "expect": {"units": True}},
                 {"name": "kept", "cli": ["shelf", "{core_id}"], "expect": {"shelf_kept": "{game}"}}]
        report = self.run_steps(steps, host, [], package_id="p" * 64)
        self.assertEqual(report["verdict"], "PASS", report)
        self.assertEqual(host.calls[0][1], "fes.x")
        self.assertEqual(host.calls[0][3], "p" * 64)
        self.assertEqual(host.calls[1], ("insert-library-disk", "g1", "m1"))
        host.replies["shelf"] = {"disks": [{"game_id": "g1", "kept": "none", "kept_revision": "r1"}]}
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["kept"]["ok"], "saved but never written")
        host.replies["shelf"] = {"disks": [{"game_id": "g1"}]}
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["kept"]["ok"], "nothing kept")
        host.replies["shelf-new"] = {}
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["made"]["ok"], "nothing to bind")

    def test_saved_tape_round_trip(self):
        host = FakeHost()
        tapes = {"tapes": [{"id": "starter-1", "media_id": "a" * 64},
                           {"id": "saved-" + "b" * 64, "media_id": "b" * 64},
                           {"id": "saved-" + "c" * 64, "media_id": "c" * 64}]}
        host.replies = {"status": {"game_id": "g1"}}
        sessions = iter(["s1", "s2"])
        host.input_session = lambda: next(sessions)
        before = {"tapes": [{"id": "starter-1", "media_id": "a" * 64},
                            {"id": "saved-" + "b" * 64, "media_id": "b" * 64}]}
        reads = []

        def req(path):
            host.calls.append(("GET", path))
            reads.append(path)
            return before if len(reads) == 1 else tapes
        host.req = req
        steps = [{"name": "game", "cli": ["status"], "bind": {"game": "game_id"}},
                 {"name": "known", "api": "/api/v1/library/zx81-tapes?game_id={game}",
                  "expect": {"saved_tapes_now": True}},
                 {"name": "line", "keys": ["text:rem {nonce}"]},
                 {"name": "saves", "keys": ["s", "enter"]},
                 {"name": "listed", "api": "/api/v1/library/zx81-tapes?game_id={game}",
                  "expect": {"saved_tape": "saved"}},
                 {"name": "again", "cli": ["launch", "{game}"]},
                 {"name": "mounts", "cli": ["change-tape", "{saved}"]},
                 {"name": "loads", "keys": ["j", "enter"]}]
        report = self.run_steps(steps, host, [])
        self.assertEqual(report["verdict"], "PASS", report)
        self.assertEqual(host.taps[:4], ["r", "e", "m", "space"])
        self.assertTrue(len(host.taps) > 4 and all(t.isdigit() for t in host.taps[4:24]), host.taps)
        self.assertIn(("GET", "/api/v1/library/zx81-tapes?game_id=g1"), host.calls)
        self.assertIn(("launch", "g1"), host.calls)
        self.assertIn(("change-tape", "c" * 64), host.calls, "the newest saved program")
        reads.clear()
        tapes["tapes"] = list(before["tapes"])
        sessions = iter(["s1", "s2"])
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["listed"]["ok"],
                         "an earlier run's save is not this run's")
        reads.clear()
        tapes["tapes"] = tapes["tapes"][:1]
        sessions = iter(["s1", "s2"])
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["listed"]["ok"], "nothing saved")
        reads.clear()
        tapes["tapes"] = [{"id": "saved-x", "media_id": "x"}]
        sessions = iter(["s1", ""])
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["again"]["ok"], "relaunch without input")
        host.req = lambda path: {"error": 500, "body": ""}
        sessions = iter(["s1", "s2"])
        self.assertFalse(self.run_steps(steps, host, [])["checks"]["listed"]["ok"], "API error")

    def test_cli_fixture_argument(self):
        host = FakeHost()
        host.replies = {"core-hard-disk-install": {"media_id": "d" * 64}}
        steps = [{"name": "made", "cli": ["core-hard-disk-install", "fixture:pc386-freedos.img"],
                  "bind": {"disk": "media_id"}},
                 {"name": "chosen", "cli": ["core-media-select", "g1", "{package_id}", "none", "{disk}", "hard-disk"]}]
        with mock.patch.dict(conf.FIXTURES, {"pc386-freedos.img": lambda: b"\0" * 512}):
            report = self.run_steps(steps, host, [], package_id="pkg")
        self.assertEqual(report["verdict"], "PASS", report)
        install = [c for c in host.calls if c[0] == "core-hard-disk-install"][0]
        self.assertEqual(Path(install[1]).name, "pc386-freedos.img")
        self.assertEqual(Path(install[1]).read_bytes(), b"\0" * 512)
        self.assertIn(("core-media-select", "g1", "pkg", "none", "d" * 64, "hard-disk"), host.calls)

        def broken():
            raise subprocess.CalledProcessError(1, ["mcopy"], stderr=b"mcopy: no such image")
        with mock.patch.dict(conf.FIXTURES, {"pc386-freedos.img": broken}):
            report = self.run_steps(steps, FakeHost(), [])
        self.assertFalse(report["checks"]["made"]["ok"])
        self.assertIn("no such image", report["checks"]["made"]["detail"])

    def test_put_sends_the_filled_body(self):
        steps = [{"name": "read", "api": "/api/v1/x", "bind": {"revision": "revision"}},
                 {"name": "set", "api": "/api/v1/x", "put": {"expected_revision": "{revision}", "machine_model": {"model": 1}}}]
        host, calls = FakeHost(), []

        def req(path, data=None, method=None):
            calls.append((path, data, method))
            return {"revision": "r1"}

        host.req = req
        self.assertEqual(self.run_steps(steps, host, [])["verdict"], "PASS")
        self.assertEqual(calls, [("/api/v1/x", None, None),
                                 ("/api/v1/x", {"expected_revision": "r1", "machine_model": {"model": 1}}, "PUT")])

    def test_zx80_tape_selection_is_idempotent(self):
        spec = conf.load_spec()["cores"]["fes.zx81"]["steps"]
        named = {step.get("name"): step for step in spec if step.get("name")}
        steps = [named[name] for name in ("session_game", "zx80_tape_imported",
                                          "zx80_tape_selection_read", "zx80_tape_selected")]
        tape_id = "a" * 64
        for entry, expected in (({}, "none"), ({"media_id": tape_id}, tape_id)):
            with self.subTest(current_media=entry):
                host = FakeHost()
                host.replies = {"status": {"game_id": "g1"},
                                "core-media-install": {"media_id": tape_id}}
                reads = []

                def req(path):
                    reads.append(path)
                    return dict(entry)

                host.req = req
                with mock.patch.dict(conf.FIXTURES,
                                     {"zx80-fes-tape-ok.o": lambda: b"ZX80 tape fixture"}):
                    report = self.run_steps(steps, host, [], package_id="pkg")
                self.assertEqual(report["verdict"], "PASS", report)
                self.assertEqual(reads, ["/api/v1/library/core-entries/g1"])
                self.assertIn(("core-media-select", "g1", "pkg", expected, tape_id, "cassette"),
                              host.calls)

    def test_fesbeep_com_plays_the_tone_then_exits(self):
        com = conf.fesbeep_com()
        self.assertEqual(com[:4], bytes([0xB0, 0xB6, 0xE6, 0x43]), "PIT channel 2, square wave")
        self.assertEqual(int.from_bytes(com[5:7], "little"), 2712, "1193182 / 440")
        loop = com.index(bytes([0x26, 0xA1, 0x6C, 0x00]))
        jb = com.index(bytes([0x72]), loop)
        self.assertEqual(jb + 2 + int.from_bytes(com[jb + 1:jb + 2], "little", signed=True), loop)
        self.assertEqual(int.from_bytes(com[jb - 2:jb], "little"), 40)
        self.assertEqual(com[-5:], bytes([0xB8, 0x00, 0x4C, 0xCD, 0x21]), "exit to DOS")

    def test_fesmouse_com_waits_for_right_and_down_then_exits(self):
        com = conf.fesmouse_com()
        org = 0x100

        def at(offset, code):
            self.assertEqual(com[offset - org:offset - org + len(code)], bytes(code), hex(offset))

        def rel8(offset):
            return offset + 2 + int.from_bytes(com[offset - org + 1:offset - org + 2], "little", signed=True)

        def word(offset):
            return int.from_bytes(com[offset - org:offset - org + 2], "little")

        def text(offset):
            return com[offset - org:com.index(b"$", offset - org)]

        # INT 15h C205 (3-byte packets), C207 (the handler), C200 BH=1 (on), each jc fail.
        at(0x100, [0xB8, 0x05, 0xC2, 0xB7, 0x03, 0xCD, 0x15])
        at(0x10B, [0xBB])
        self.assertEqual(word(0x10C), 0x170, "the handler's offset")
        at(0x10E, [0xB8, 0x07, 0xC2, 0xCD, 0x15])
        at(0x115, [0xB8, 0x00, 0xC2, 0xB7, 0x01, 0xCD, 0x15])
        fail = 0x152
        self.assertEqual({rel8(o) for o in (0x107, 0x113, 0x11C)}, {fail})
        self.assertEqual(text(word(fail + 1)), b"MOUSE FAIL\r\n")
        self.assertEqual(text(word(0x11F)), b"FESMOUSE READY\r\n")
        # Done when sumx >= 32 (jl) and sumy <= -32 (jg), else until the tick count runs out.
        sumx, sumy = word(0x131), word(0x138)
        self.assertEqual((com[0x133 - org], com[0x13A - org]), (0x20, 0xE0))
        self.assertEqual((com[0x134 - org], com[0x13B - org]), (0x7C, 0x7F))
        self.assertEqual(text(word(0x13E)), b"MOUSE RIGHT DOWN\r\n")
        self.assertEqual(word(0x149), 364, "20 s of timer ticks")
        self.assertEqual(rel8(0x14B), 0x12F, "jb wait")
        self.assertEqual(text(word(0x14E)), b"MOUSE NONE\r\n")
        # The handler adds sign-extended X and Y to the two sums, then returns far.
        self.assertEqual((word(0x184), word(0x196)), (sumx, sumy))
        self.assertEqual((com[0x17C - org], com[0x18E - org]), (0x10, 0x20), "status X and Y sign bits")
        self.assertEqual(com[0x19A - org], 0xCB, "retf")
        self.assertEqual((sumx, sumy), (0x19B, 0x19D))
        self.assertEqual(com[0x166 - org:0x170 - org], bytes([0x5A, 0xB4, 0x09, 0xCD, 0x21, 0xB8, 0x00, 0x4C,
                                                                0xCD, 0x21]), "print, exit to DOS")

    def test_audio_expectation_records_the_step(self):
        steps = [{"name": "t", "keys": ["enter"], "expect": {"audio": {"tone_hz": 440, "min_rms": 500}}}]
        FakeRecorder.tone = 440
        report = self.run_steps(steps, FakeHost(), [], kit="D25", recorder=FakeRecorder)
        self.assertTrue(report["checks"]["t"]["ok"], report)
        FakeRecorder.tone = 600
        self.assertFalse(self.run_steps(steps, FakeHost(), [], kit="D25", recorder=FakeRecorder)["checks"]["t"]["ok"])
        self.assertFalse(self.run_steps(steps, FakeHost(), [], recorder=FakeRecorder)["checks"]["t"]["ok"],
                         "no kit capture named")

    def test_recorder_stops_when_step_action_raises(self):
        class TrackingRecorder(FakeRecorder):
            instances = []

            def __init__(self, evidence, kit):
                super().__init__(evidence, kit)
                self.started = False
                self.stopped = False
                self.instances.append(self)

            def start(self):
                self.started = True

            def stop(self):
                self.stopped = True
                super().stop()

        class RaisingHost(FakeHost):
            def tap(self, session_id, token):
                raise RuntimeError("injected input failure")

        TrackingRecorder.instances.clear()
        FakeRecorder.tone = 440
        steps = [{"name": "t", "keys": ["enter"],
                  "expect": {"audio": {"tone_hz": 440, "min_rms": 500}}}]
        with self.assertRaisesRegex(RuntimeError, "injected input failure"):
            self.run_steps(steps, RaisingHost(), [], kit="D25", recorder=TrackingRecorder)
        self.assertEqual(len(TrackingRecorder.instances), 1)
        self.assertTrue(TrackingRecorder.instances[0].started)
        self.assertTrue(TrackingRecorder.instances[0].stopped)

    def test_audio_cleanup_incomplete_aborts_later_steps(self):
        class IncompleteRecorder(FakeRecorder):
            def stop(self):
                error = conf.AudioError("recorder is still running")
                error.audio_cleanup_incomplete = True
                raise error

        steps = [
            {"name": "audio", "cli": ["first"],
             "expect": {"audio": {"tone_hz": 440, "min_rms": 500}}},
            {"name": "later", "cli": ["later"]},
        ]
        host = FakeHost()
        report = self.run_steps(steps, host, [], kit="D25", recorder=IncompleteRecorder)
        self.assertFalse(report["checks"]["audio"]["ok"], report)
        self.assertIn("audio cleanup incomplete", report["checks"]["audio"]["detail"])
        self.assertNotIn("later", report["checks"])
        self.assertEqual(host.calls, [("first",)])
        self.assertEqual(report["verdict"], "FAIL")

    def test_ocr_expectation(self):
        steps = [{"name": "o", "keys": ["enter"], "expect": {"ocr": "BLOCKS FREE"}}]
        self.assertTrue(self.run_steps(steps, FakeHost(), [], "664 blocks free.")["checks"]["o"]["ok"])
        self.assertFalse(self.run_steps(steps, FakeHost(), [], "?FILE NOT FOUND")["checks"]["o"]["ok"])

    def test_boot_screen_expectation(self):
        steps = [{"name": "r", "cli": ["launch", "g"], "expect": {"boot_screen": True}}]
        for seen, decoded in ((True, b"frame"), (False, b"frame"), (True, OSError("unreadable"))):
            def decode(path):
                if isinstance(decoded, Exception):
                    raise decoded
                return decoded
            with self.subTest(seen=seen, decoded=decoded), \
                 mock.patch.dict(conf.de25_boot_screen.CHECKS, {"fes.x": lambda raw: (seen, "READY")}), \
                 mock.patch.object(conf.de25_boot_screen, "decode", decode):
                check = self.run_steps(steps, FakeHost(), [])["checks"]["r"]
            self.assertEqual(check["ok"], seen and not isinstance(decoded, Exception), check)
            self.assertIn("boot screen", check["detail"])

    def test_unnamed_step_failure_is_reported(self):
        steps = [{"keys": ["enter"]}, {"name": "o", "keys": ["p"]}]
        report = self.run_steps(steps, FakeHost(tap_ok=False), [])
        self.assertIn("step0", report["checks"])
        self.assertEqual(report["verdict"], "FAIL")


class Main(unittest.TestCase):
    def test_core_without_steps_exits_3(self):
        tmp = Path(tempfile.mkdtemp())
        package = tmp / "x.fcore"
        with tarfile.open(package, "w") as archive:
            raw = b'[core]\nid = "fes.menu"\n'
            info = tarfile.TarInfo("manifest.toml")
            info.size = len(raw)
            archive.addfile(info, io.BytesIO(raw))
        with mock.patch("sys.stdout", io.StringIO()):
            rc = conf.main(["--core", "fes.menu", "--package", str(package), "--api", "http://x",
                            "--fogcast", "/bin/false", "--video", "/dev/null", "--out", str(tmp / "o")])
        self.assertEqual(rc, 3)

    def test_package_interfaces(self):
        tmp = Path(tempfile.mkdtemp())
        package = tmp / "x.fcore"
        raw = b'[core]\nid = "fes.c64"\n[[interfaces]]\nid = "fes.media.c64-disk"\nmajor = 1\nminor = 0\n'
        with tarfile.open(package, "w:gz") as archive:
            info = tarfile.TarInfo("manifest.toml")
            info.size = len(raw)
            archive.addfile(info, io.BytesIO(raw))
        self.assertEqual(conf.package_interfaces(package), ["fes.media.c64-disk"])

    def test_hil_ffmpeg_invocations_disable_stdin(self):
        root = Path(__file__).resolve().parents[1]
        for rel in (
            "scripts/de25_conformance.py",
            "scripts/de25_boot_screen.py",
            "scripts/de25_pc386_smoke.py",
            "scripts/powerboat/hil-de25-menu.py",
        ):
            tree = ast.parse((root / rel).read_text())
            cmd_lists = [
                [elt.value for elt in node.elts if isinstance(elt, ast.Constant) and isinstance(elt.value, str)]
                for node in ast.walk(tree)
                if isinstance(node, ast.List)
                and any(isinstance(elt, ast.Constant) and elt.value == "ffmpeg" for elt in node.elts)
            ]
            self.assertTrue(cmd_lists, f"expected ffmpeg invocation list in {rel}")
            for cmds in cmd_lists:
                self.assertIn("-nostdin", cmds, f"missing -nostdin in {rel}: {cmds}")

        with tempfile.TemporaryDirectory() as tmp:
            png = Path(tmp) / "frame.png"
            png.write_bytes(b"fake")
            recorded = []

            def fake_run(cmd, **kwargs):
                recorded.append((cmd, kwargs.get("stdin")))
                if "-rawvideo" in cmd or "rawvideo" in cmd:
                    return subprocess.CompletedProcess(cmd, 0, stdout=b"\x00" * (1280 * 16 * 3))
                return subprocess.CompletedProcess(cmd, 1, stdout="")

            with mock.patch("scripts.de25_conformance.subprocess.run", side_effect=fake_run):
                self.assertFalse(conf.grab("/dev/video0", Path(tmp) / "missing.png"))
                conf.rgb(png)
            with mock.patch("scripts.de25_conformance.subprocess.run", side_effect=fake_run), \
                 mock.patch("scripts.de25_conformance.tesseract", return_value=""), \
                 mock.patch("scripts.de25_conformance.text_rows", return_value=[(0, 16)]):
                conf.ocr(png)

        self.assertTrue(recorded)
        for cmd, stdin_arg in recorded:
            self.assertEqual(stdin_arg, subprocess.DEVNULL, f"expected DEVNULL stdin for {cmd}")
            self.assertIn("-nostdin", cmd, f"missing -nostdin for {cmd}")

    def test_png_dimensions_and_http_grab(self) -> None:
        import struct
        ihdr = struct.pack(">IIBBBBB", 352, 288, 8, 2, 0, 0, 0)
        png_bytes = b"\x89PNG\r\n\x1a\n" + struct.pack(">I", 13) + b"IHDR" + ihdr + b"\x00" * 120
        with tempfile.TemporaryDirectory() as tmp:
            dest = Path(tmp) / "shot.png"

            class _Resp:
                def __init__(self, payload: bytes):
                    self._payload = payload
                def read(self, _n: int = -1) -> bytes:
                    return self._payload
                def __enter__(self):
                    return self
                def __exit__(self, *_):
                    return False

            opener = mock.MagicMock()
            opener.open.return_value = _Resp(png_bytes)
            with mock.patch("scripts.de25_conformance.urllib.request.build_opener", return_value=opener):
                self.assertTrue(conf.grab("http://127.0.0.1:8787/api/v1/session/frame?source=auto&format=png", dest))
            self.assertEqual(conf.png_dimensions(dest), (352, 288))
            self.assertEqual(dest.read_bytes(), png_bytes)

            # Raw (<500px tall) frame triggers 2x nearest-neighbor OCR filters with true width.
            filters = []
            def fake_run(cmd, **_kw):
                if "-vf" in cmd:
                    filters.append(cmd[cmd.index("-vf") + 1])
                if "rawvideo" in cmd:
                    return subprocess.CompletedProcess(cmd, 0, stdout=b"\x00" * (352 * 288 * 3))
                return subprocess.CompletedProcess(cmd, 0, stdout="")

            seen_width = []
            with mock.patch("scripts.de25_conformance.subprocess.run", side_effect=fake_run), \
                 mock.patch("scripts.de25_conformance.tesseract", return_value=""), \
                 mock.patch("scripts.de25_conformance.text_rows", side_effect=lambda _raw, w: (seen_width.append(w) or [])):
                conf.ocr(dest)
            self.assertEqual(seen_width, [352])
            self.assertIn("scale=iw*2:ih*2:flags=neighbor,format=gray", filters)
            self.assertIn("scale=iw*2:ih*2:flags=neighbor,format=gray,negate", filters)

    def test_ocr_reads_double_width_frames_at_displayed_height(self) -> None:
        def filters_for(width: int, height: int) -> list[str]:
            filters = []

            def fake_run(cmd, **_kw):
                if "-vf" in cmd:
                    filters.append(cmd[cmd.index("-vf") + 1])
                return subprocess.CompletedProcess(cmd, 0, stdout=b"" if "rawvideo" in cmd else "")

            with tempfile.TemporaryDirectory() as tmp, \
                 mock.patch("scripts.de25_conformance.subprocess.run", side_effect=fake_run), \
                 mock.patch("scripts.de25_conformance.tesseract", return_value=""):
                png = Path(tmp) / "frame.png"
                png.write_bytes(b"\x89PNG\r\n\x1a\n" + struct.pack(">I", 13) + b"IHDR"
                                + struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0) + b"\x00" * 120)
                conf.ocr(png)
            return filters

        tall = ["scale=iw:ih*2:flags=neighbor,format=gray", "scale=iw:ih*2:flags=neighbor,format=gray,negate"]
        self.assertEqual(filters_for(512, 224)[-2:], tall)
        for size in ((256, 224), (384, 272), (1280, 720)):
            with self.subTest(size=size):
                self.assertFalse(set(tall) & set(filters_for(*size)))

    def test_ocr_small_and_hd_frames(self) -> None:
        def make_png(width: int, height: int) -> bytes:
            ihdr = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
            return b"\x89PNG\r\n\x1a\n" + struct.pack(">I", 13) + b"IHDR" + ihdr + b"\x00" * 120

        with tempfile.TemporaryDirectory() as tmp:
            small_png = Path(tmp) / "small.png"
            small_png.write_bytes(make_png(384, 272))
            raw_small = bytearray([46, 44, 155] * (384 * 272))
            for y in range(179, 186):
                for x in range(40, 200, 3):
                    i = (y * 384 + x) * 3
                    raw_small[i:i + 3] = bytes([112, 109, 235])

            calls = []

            def fake_run(cmd, **_kw):
                if "-vf" in cmd:
                    calls.append(("vf", cmd[cmd.index("-vf") + 1], Path(cmd[-1]).name))
                if "rawvideo" in cmd:
                    return subprocess.CompletedProcess(cmd, 0, stdout=bytes(raw_small))
                return subprocess.CompletedProcess(cmd, 0, stdout="")

            tess_calls = []
            with mock.patch("scripts.de25_conformance.subprocess.run", side_effect=fake_run), \
                 mock.patch("scripts.de25_conformance.tesseract", side_effect=lambda p, psm: (tess_calls.append((p.name, psm)) or "")):
                conf.ocr(small_png)

            frame_filters = [f for _, f, name in calls if name.startswith("frame-")]
            row_filters = [f for _, f, name in calls if name.startswith("row-")]
            self.assertNotIn("format=gray,scale=iw/2:-1:flags=area", frame_filters)
            self.assertIn("scale=iw*4:ih*4:flags=neighbor,format=gray,normalize", frame_filters)
            self.assertIn("scale=iw*4:ih*4:flags=neighbor,format=gray,normalize,negate", frame_filters)
            self.assertEqual(row_filters, [
                "crop=iw:7:0:179,format=gray,normalize,scale=iw*4:ih*4:flags=bicubic,eq=contrast=2,pad=iw+32:ih+32:16:16:white",
                "crop=iw:7:0:179,format=gray,normalize,negate,scale=iw*4:ih*4:flags=bicubic,eq=contrast=2,pad=iw+32:ih+32:16:16:white",
            ])
            self.assertIn(("row-0179-0.png", 7), tess_calls)
            self.assertIn(("row-0179-1.png", 7), tess_calls)

            hd_png = Path(tmp) / "hd.png"
            hd_png.write_bytes(make_png(1280, 720))
            calls.clear()
            tess_calls.clear()
            raw_hd = bytearray(1280 * 720 * 3)
            for y in range(100, 120):
                for x in range(40, 400, 4):
                    i = (y * 1280 + x) * 3
                    raw_hd[i:i + 6] = bytes([255]) * 6

            def fake_run_hd(cmd, **_kw):
                if "-vf" in cmd:
                    calls.append(("vf", cmd[cmd.index("-vf") + 1], Path(cmd[-1]).name))
                if "rawvideo" in cmd:
                    return subprocess.CompletedProcess(cmd, 0, stdout=bytes(raw_hd))
                return subprocess.CompletedProcess(cmd, 0, stdout="")

            with mock.patch("scripts.de25_conformance.subprocess.run", side_effect=fake_run_hd), \
                 mock.patch("scripts.de25_conformance.tesseract", side_effect=lambda p, psm: (tess_calls.append((p.name, psm)) or "")):
                conf.ocr(hd_png)

            self.assertEqual(
                [f for _, f, name in calls if name.startswith("frame-")],
                ["format=gray", "format=gray,negate", "format=gray,scale=iw/2:-1:flags=area"],
            )
            self.assertEqual(
                [f for _, f, name in calls if name.startswith("row-")],
                ["crop=iw:28:0:96,format=gray"],
            )
            self.assertIn(("row-0096.png", 7), tess_calls)

    def test_skip_hdmi_audio_marks_report_and_passes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "out"
            host = mock.MagicMock()
            host.input_session.return_value = "s1"
            host.tap.return_value = {"ok": True}
            steps = [{"name": "tone", "keys": ["space"], "expect": {"audio": {"min_rms": 200}}}]
            with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                 mock.patch("scripts.de25_conformance.time.sleep"):
                report = conf.run("fes.spectrum", steps, ["fes.audio.hdmi"], host, "http://127.0.0.1/frame", out,
                                  skip_hdmi_audio=True)
            self.assertEqual(report["verdict"], "PASS")
            self.assertTrue(report["skipped_hdmi_audio"])
            self.assertIn("skipped_hdmi_audio", report["checks"]["tone"]["detail"])

    def _start_wav_server(self, *, status: int = 200, source: str = "fpga_fifo",
                          amplitude: float = 8000.0, freq_hz: float = 440.0,
                          chunks: int = 40):
        frames_per_chunk = 960  # 20 ms at 48 kHz
        wav_header = struct.pack(
            "<4sI4s4sIHHIIHH4sI",
            b"RIFF", 0xFFFFFFFF, b"WAVE",
            b"fmt ", 16, 1, 2, 48000, 48000 * 4, 4, 16,
            b"data", 0xFFFFFFFF,
        )

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, format, *args):
                return

            def do_GET(self):
                if status != 200:
                    self.send_response(status)
                    self.send_header("Content-Type", "text/plain")
                    self.end_headers()
                    self.wfile.write(b"unavailable")
                    return
                self.send_response(200)
                self.send_header("Content-Type", "audio/wav")
                if source:
                    self.send_header("X-FES-Audio-Source", source)
                self.end_headers()
                try:
                    self.wfile.write(wav_header)
                    self.wfile.flush()
                    phase = 0
                    for _ in range(chunks):
                        buf = bytearray()
                        for _i in range(frames_per_chunk):
                            v = int(amplitude * math.sin(2.0 * math.pi * freq_hz * phase / 48000.0)) if amplitude else 0
                            buf.extend(struct.pack("<hh", v, v))
                            phase += 1
                        self.wfile.write(buf)
                        self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError, OSError):
                    pass

        srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        return srv, t, f"http://127.0.0.1:{srv.server_port}/api/v1/session/audio/stream?format=wav"

    def _recorder_after(self, tmp: str, *, recorded_s: float, elapsed_s: float):
        rec = conf.NetworkAudioRecorder(Path(tmp), "http://127.0.0.1/unused")
        rec.frames = int(recorded_s * 48000)
        rec._first_audio = 100.0
        return rec, mock.patch("scripts.de25_conformance.time.monotonic", return_value=100.0 + elapsed_s)

    def test_network_audio_recorder_refuses_a_recording_shorter_than_real_time(self) -> None:
        # The 2026-12-22 CD-i kit recordings: 5.6 s of sound from 20.5 s.
        for recorded_s, elapsed_s in ((5.6, 20.5), (18.0, 20.5), (1.0, 3.0)):
            with self.subTest(recorded_s=recorded_s), tempfile.TemporaryDirectory() as tmp:
                rec, clock = self._recorder_after(tmp, recorded_s=recorded_s, elapsed_s=elapsed_s)
                with clock, self.assertRaisesRegex(conf.AudioError, "lost sound"):
                    rec.stop()

    def test_network_audio_recorder_accepts_a_real_time_recording(self) -> None:
        for recorded_s, elapsed_s in ((20.3, 20.5), (0.1, 0.2), (30.0, 5.0)):
            with self.subTest(recorded_s=recorded_s), tempfile.TemporaryDirectory() as tmp:
                rec, clock = self._recorder_after(tmp, recorded_s=recorded_s, elapsed_s=elapsed_s)
                with clock:
                    rec.stop()

    def test_network_audio_fpga_fifo_tone_passes(self) -> None:
        srv, t, url = self._start_wav_server(source="fpga_fifo", amplitude=8000.0, freq_hz=440.0, chunks=50)
        try:
            with tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp) / "out"
                host = mock.MagicMock()
                host.input_session.return_value = "s1"
                host.tap.return_value = {"ok": True}
                steps = [{"name": "tone", "keys": ["space"], "expect": {"audio": {"min_rms": 200, "tone_hz": 440}}}]
                # Give the daemon reader thread a moment to capture the streamed chunks.
                real_sleep = __import__("time").sleep
                with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                     mock.patch("scripts.de25_conformance.time.sleep", side_effect=lambda _: real_sleep(0.15)):
                    report = conf.run("fes.spectrum", steps, ["fes.audio.hdmi"], host,
                                      "http://127.0.0.1/frame", out, audio_url=url)
                self.assertEqual(report["verdict"], "PASS")
                self.assertEqual(report["audio_source"], "fpga_fifo")
                self.assertNotIn("skipped_hdmi_audio", report)
        finally:
            srv.shutdown()
            srv.server_close()
            t.join(timeout=2)

    def test_network_audio_fpga_fifo_silence_fails(self) -> None:
        srv, t, url = self._start_wav_server(source="fpga_fifo", amplitude=0.0, chunks=50)
        try:
            with tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp) / "out"
                host = mock.MagicMock()
                host.input_session.return_value = "s1"
                host.tap.return_value = {"ok": True}
                steps = [{"name": "tone", "keys": ["space"], "expect": {"audio": {"min_rms": 200}}}]
                real_sleep = __import__("time").sleep
                with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                     mock.patch("scripts.de25_conformance.time.sleep", side_effect=lambda _: real_sleep(0.15)):
                    report = conf.run("fes.spectrum", steps, ["fes.audio.hdmi"], host,
                                      "http://127.0.0.1/frame", out, audio_url=url)
                self.assertEqual(report["verdict"], "FAIL")
                self.assertEqual(report["audio_source"], "fpga_fifo")
        finally:
            srv.shutdown()
            srv.server_close()
            t.join(timeout=2)

    def test_network_audio_silence_fallback_skips_when_allowed(self) -> None:
        srv, t, url = self._start_wav_server(source="silence", amplitude=0.0, chunks=10)
        try:
            with tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp) / "out"
                host = mock.MagicMock()
                host.input_session.return_value = "s1"
                host.tap.return_value = {"ok": True}
                steps = [{"name": "tone", "keys": ["space"], "expect": {"audio": {"min_rms": 200}}}]
                with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                     mock.patch("scripts.de25_conformance.time.sleep"):
                    report = conf.run("fes.spectrum", steps, ["fes.audio.hdmi"], host,
                                      "http://127.0.0.1/frame", out,
                                      skip_hdmi_audio=True, audio_url=url)
                self.assertEqual(report["verdict"], "PASS")
                self.assertTrue(report["skipped_hdmi_audio"])
                self.assertEqual(report["audio_source"], "silence")
        finally:
            srv.shutdown()
            srv.server_close()
            t.join(timeout=2)

    def test_required_sound_is_never_skipped(self) -> None:
        still, moved = bytes(300), bytes([255]) * 300
        steps = conf.load_spec()["cores"]["mister.neogeo"]["steps"]
        # Launched with sound and a moving picture, then the faults one at a time.
        for source, amplitude, frames, failed in (
                ("fpga_fifo", 8000.0, (still, moved, still), []),
                ("fpga_fifo", 0.0, (still, moved, still), ["game_plays", "game_still_plays"]),
                ("silence", 0.0, (still, moved, still), ["game_plays", "game_still_plays"]),
                (None, 0.0, (still, moved, still), ["game_plays", "game_still_plays"]),
                ("fpga_fifo", 8000.0, (still, still, still), ["game_plays", "game_still_plays"]),
                ("fpga_fifo", 8000.0, (still, moved, moved), ["game_still_plays"])):
            srv, t, url = (self._start_wav_server(status=404) if source is None else
                           self._start_wav_server(source=source, amplitude=amplitude, chunks=50))
            try:
                with self.subTest(source=source, amplitude=amplitude, failed=failed), \
                        tempfile.TemporaryDirectory() as tmp:
                    host = mock.MagicMock()
                    host.input_session.return_value = "s1"
                    host.cli.return_value = (0, {}, "ok")
                    host.req.side_effect = lambda path: {"games": [{"id": "g1"}]} if "games" in path else {}
                    launched, plays, later = frames
                    seq = iter([launched, plays, plays, later])
                    real_sleep = __import__("time").sleep
                    with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                         mock.patch("scripts.de25_conformance.rgb", side_effect=lambda path: next(seq)), \
                         mock.patch("scripts.de25_conformance.time.sleep", side_effect=lambda _: real_sleep(0.15)):
                        report = conf.run("mister.neogeo", steps, ["fes.audio.pcm-s16-stereo-48k"], host,
                                          "http://127.0.0.1/frame", Path(tmp) / "out",
                                          skip_hdmi_audio=True, audio_url=url)
                    host.cli.assert_any_call("launch", "g1")
                    self.assertEqual([n for n, c in report["checks"].items() if not c["ok"]], failed, report)
                    self.assertEqual(report["pending"], [])
            finally:
                srv.shutdown()
                srv.server_close()
                t.join(timeout=2)

    def test_pad_buttons_are_pressed_and_released(self) -> None:
        host = conf.Host("http://127.0.0.1", "fogcast", Path("/nonexistent"))
        for replies, sent, verdict in (([{}, {}], [1, 0], "PASS"), ([{"error": 409}], [1], "FAIL")):
            with self.subTest(verdict=verdict), tempfile.TemporaryDirectory() as tmp, \
                    mock.patch.object(host, "req", side_effect=replies) as req, \
                    mock.patch.object(host, "cli", return_value=(0, {}, "ok")) as cli, \
                    mock.patch.object(host, "input_session", return_value="s1"), \
                    mock.patch("scripts.de25_conformance.grab", return_value=True), \
                    mock.patch("scripts.de25_conformance.time.sleep"):
                report = conf.run("mister.pengo", [
                    {"name": "launched", "cli": ["launch", "game:a.bin"]}, {"name": "coin", "pad": ["coin"]}],
                    [], host, "http://127.0.0.1/frame", Path(tmp), games=Path("/games"))
                cli.assert_called_once_with("launch", "/games/a.bin")
                events = [call.args[1]["event"] for call in req.call_args_list]
                self.assertEqual([(e["Action"], e["Code"], e["Kind"]) for e in events], [(a, 112, 1) for a in sent])
                self.assertEqual(report["verdict"], verdict)

    def test_a_pad_step_attaches_input_without_a_launch_or_keys(self):
        for session, pressed, verdict in (("s1", ["left", "up"], "PASS"), ("", [], "FAIL")):
            with self.subTest(session=session), tempfile.TemporaryDirectory() as tmp:
                host = mock.MagicMock()
                host.input_session.return_value = session
                host.press.return_value = {}
                with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                     mock.patch("scripts.de25_conformance.time.sleep"):
                    report = conf.run("fes.cdi", [{"name": "moves", "pad": ["left", "up"]}], [], host,
                                      "http://127.0.0.1/frame", Path(tmp))
                self.assertEqual([call.args[0] for call in host.press.call_args_list], pressed)
                self.assertEqual(report["verdict"], verdict)

    def test_axis_is_neutralised_after_capture_and_on_error(self):
        for replies, verdict in (([{}, {}], "PASS"),
                                 ([{"error": 409}, {}], "FAIL"),
                                 ([{}, {"error": 503}], "FAIL"),
                                 ([OSError("set failed"), {}], "FAIL"),
                                 ([{}, OSError("neutral failed")], "FAIL")):
            with self.subTest(verdict=verdict, replies=replies), tempfile.TemporaryDirectory() as tmp:
                host = conf.Host("http://127.0.0.1", "fogcast", Path("/nonexistent"))
                events = []
                answers = iter(replies)
                def request(path, body):
                    events.append(("axis", body["event"]))
                    result = next(answers)
                    if isinstance(result, Exception):
                        raise result
                    return result
                def grab(video, dest):
                    events.append(("capture", str(dest)))
                    return True
                with mock.patch.object(host, "req", side_effect=request), \
                     mock.patch.object(host, "input_session", return_value="s1"), \
                     mock.patch("scripts.de25_conformance.grab", side_effect=grab), \
                     mock.patch("scripts.de25_conformance.time.sleep"):
                    report = conf.run("mister.pong", [{"name": "paddle", "axis": [1, "left-y", -24000],
                                                        "expect": {"capture": True}}],
                                      [], host, "http://127.0.0.1/frame", Path(tmp))
                axis_events = [e for kind, e in events if kind == "axis"]
                self.assertEqual([(e["Player"], e["Device"], e["Kind"], e["Action"], e["Code"], e["Value"])
                                  for e in axis_events], [(1, 1, 2, 2, 201, -24000), (1, 1, 2, 2, 201, 0)])
                self.assertEqual([kind for kind, _ in events], ["capture", "axis", "capture", "axis"])
                self.assertEqual(report["verdict"], verdict)

    def test_axis_neutralises_when_capture_fails_and_stops_when_neutral_fails(self):
        for captures, neutral_ok, expected_calls in (([True, False], True, 4), ([True, True], False, 2)):
            with self.subTest(captures=captures, neutral_ok=neutral_ok), tempfile.TemporaryDirectory() as tmp:
                host = mock.MagicMock()
                host.input_session.return_value = "s1"
                host.axis.side_effect = [{}, {} if neutral_ok else {"error": 503}, {}, {}]
                steps = [{"name": "first", "axis": [0, "left-y", 24000], "expect": {"capture": True}},
                         {"name": "second", "axis": [1, "left-y", 24000], "expect": {"capture": True}}]
                with mock.patch("scripts.de25_conformance.grab", side_effect=captures + [True]), \
                     mock.patch("scripts.de25_conformance.time.sleep"):
                    report = conf.run("mister.pong", steps, [], host, "http://127.0.0.1/frame", Path(tmp))
                self.assertEqual(host.axis.call_count, expected_calls)
                self.assertEqual(host.axis.call_args_list[1].args, (0, "left-y", 0))
                self.assertEqual(report["verdict"], "FAIL")
                self.assertEqual("second" in report["checks"], neutral_ok)

    def test_axis_does_not_send_without_input_session(self):
        with tempfile.TemporaryDirectory() as tmp:
            host = mock.MagicMock()
            host.input_session.return_value = ""
            with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                 mock.patch("scripts.de25_conformance.time.sleep"):
                report = conf.run("mister.pong", [{"name": "paddle", "axis": [0, "left-y", 24000]}],
                                  [], host, "http://127.0.0.1/frame", Path(tmp))
            host.axis.assert_not_called()
            self.assertEqual(report["verdict"], "FAIL")

    def test_pong_paddle_result_is_required_and_axes_are_neutralised(self):
        steps = [
            {"name": "low", "axis": [0, "left-y", -24000], "expect": {"capture": True}},
            {"name": "high", "axis": [0, "left-y", 24000], "expect": {"capture": True, "pong_paddle": 1}},
        ]
        for moved in (True, False):
            with self.subTest(moved=moved), tempfile.TemporaryDirectory() as tmp:
                host = mock.MagicMock()
                host.input_session.return_value = "s1"
                host.axis.return_value = {}
                with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                     mock.patch("scripts.de25_conformance.pong_paddle_change", return_value=(moved, "paddle")) as check, \
                     mock.patch("scripts.de25_conformance.time.sleep"):
                    report = conf.run("mister.pong", steps, [], host, "http://127.0.0.1/frame", Path(tmp))
                self.assertEqual(check.call_args.args[0].name, "f00-low.png")
                self.assertEqual(check.call_args.args[1].name, "f01-high.png")
                self.assertEqual(check.call_args.args[2], 1)
                self.assertEqual([call.args for call in host.axis.call_args_list],
                                 [(0, "left-y", -24000), (0, "left-y", 0),
                                  (0, "left-y", 24000), (0, "left-y", 0)])
                self.assertEqual(report["verdict"], "PASS" if moved else "FAIL")

    def test_game_missing_from_the_library_fails(self) -> None:
        self.assertEqual(conf.reply_field({"games": [{"id": "g1"}]}, "games.0.id"), "g1")
        for reply in ({"games": []}, {"games": None}, {}):
            self.assertEqual(conf.reply_field(reply, "games.0.id"), "")

    def test_network_audio_http_404_skips_when_allowed(self) -> None:
        srv, t, url = self._start_wav_server(status=404)
        try:
            with tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp) / "out"
                host = mock.MagicMock()
                host.input_session.return_value = "s1"
                host.tap.return_value = {"ok": True}
                steps = [{"name": "tone", "keys": ["space"], "expect": {"audio": {"min_rms": 200}}}]
                with mock.patch("scripts.de25_conformance.grab", return_value=True), \
                     mock.patch("scripts.de25_conformance.time.sleep"):
                    report = conf.run("fes.spectrum", steps, ["fes.audio.hdmi"], host,
                                      "http://127.0.0.1/frame", out,
                                      skip_hdmi_audio=True, audio_url=url)
                self.assertEqual(report["verdict"], "PASS")
                self.assertTrue(report["skipped_hdmi_audio"])
        finally:
            srv.shutdown()
            srv.server_close()
            t.join(timeout=2)


if __name__ == "__main__":
    unittest.main()
