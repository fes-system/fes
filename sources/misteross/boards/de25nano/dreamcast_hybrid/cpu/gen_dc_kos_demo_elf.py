#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Generate a deterministic standalone EM_SH ELF32 640x480 Dreamcast demo.

Exercises real Dreamcast/KOS bring-up paths on fes.dreamcast-hybrid:
  - Enables SH-4 CCR.ORA/ICI and uses OCRAM (0x7C001000) as scratch state.
  - Emits SCIF console banners ("KOS_DEMO_BOOT ...", "KOS_DEMO_FRAME").
  - Uploads 32x32 RGB565 + 32x32 ARGB4444 scan-order textures via LMMODE0=0
    Store Queues (QACR0=0x10, 0xE1180000 / 0xE1181000 -> 0x11180000 / 0x11181000).
  - Builds a 300-tile 640x480 (20x15) Region Array with Opaque (list 0) and
    Translucent (list 2) OPBs (TA_ALLOC_CTRL = 0x00000101).
  - Polls Maple DMA (Port A Get Condition 0x09) for D-Pad Left/Right steering.
  - Submits Opaque textured geometry via SH7091 CH2-DMA and Translucent
    alpha-blended ARGB4444 geometry via SH-4 Store Queues.
  - Double-buffers 640x480 RGB565 via FB_W_SOF1 / FB_R_SOF1 / FB_R_CTRL / FB_R_SIZE.
"""
from __future__ import annotations

import argparse
from pathlib import Path
import struct

LOAD_BASE = 0x8C010000
MAPLE_TX_ADDR = 0x8C020000
MAPLE_RX_ADDR = 0x8C020100
OP_DMA_BUF = 0x8C021000
OCRAM_SCRATCH = 0x7C001000

TEX0_OFF = 0x00180000  # 32x32 RGB565 scan-order (2048 B)
TEX1_OFF = 0x00181000  # 32x32 ARGB4444 scan-order (2048 B)
FB0_OFF = 0x00200000   # 640x480 RGB565 (0x96000 B)
FB1_OFF = 0x00300000   # 640x480 RGB565 (0x96000 B)
REGION_OFF = 0x00080000
OL_BASE = 0x00000000
ISP_BASE = 0x00100000
NEXT_OPB = 0x00006000

TILES_X = 20  # 640 / 32
TILES_Y = 15  # 480 / 32


def f32(val: float) -> int:
    return struct.unpack("<I", struct.pack("<f", val))[0]


def make_rgb565_tex() -> list[int]:
    """32x32 RGB565 checkerboard (cyan/gold/navy) as 512 little-endian u32 words."""
    px = []
    for y in range(32):
        for x in range(32):
            bx, by = x // 8, y // 8
            if x == 0 or y == 0 or x == 31 or y == 31:
                c = 0xFFFF  # crisp white border
            elif (bx ^ by) & 1:
                c = 0x07FF  # bright cyan
            else:
                c = 0xFEA0 if (bx + by) & 2 else 0x0016  # gold / deep navy
            px.append(c)
    return [px[i] | (px[i + 1] << 16) for i in range(0, len(px), 2)]


def make_argb4444_tex() -> list[int]:
    """32x32 ARGB4444 translucent glass (magenta/emerald, alpha border) as 512 u32 words."""
    px = []
    for y in range(32):
        for x in range(32):
            if x < 2 or y < 2 or x >= 30 or y >= 30:
                c = 0x2FFF  # subtle translucent rim
            elif ((x // 4) ^ (y // 4)) & 1:
                c = 0x9F2C  # ~60% alpha magenta
            else:
                c = 0xA2EA  # ~65% alpha emerald
            px.append(c)
    return [px[i] | (px[i + 1] << 16) for i in range(0, len(px), 2)]


class Sh4Asm:
    """Tiny deterministic little-endian SH-4 assembler with PC-relative pools."""

    def __init__(self, base: int) -> None:
        self.base = base
        self.buf = bytearray()
        self.labels: dict[str, int] = {}
        self.fixups: list[tuple[int, str, str]] = []  # (off, kind, label)
        self.lits: list[tuple[int, str]] = []  # (val, label)
        self.lit_map: dict[int, str] = {}
        self.sym_slots: dict[str, int] = {}
        self.pending_syms: list[str] = []
        self.data_blobs: list[tuple[str, bytes, int]] = []

    @property
    def pc(self) -> int:
        return self.base + len(self.buf)

    def label(self, name: str) -> None:
        self.labels[name] = len(self.buf)

    def emit(self, op: int) -> None:
        self.buf.extend(struct.pack("<H", op & 0xFFFF))

    def align(self, n: int) -> None:
        while (len(self.buf) % n) != 0:
            self.buf.append(0)

    def lit(self, val: int) -> str:
        val &= 0xFFFFFFFF
        if val not in self.lit_map:
            lbl = f"__lit_{val:08x}_{len(self.lits)}"
            self.lit_map[val] = lbl
            self.lits.append((val, lbl))
        return self.lit_map[val]

    def data(self, name: str, payload: bytes, align: int = 4) -> None:
        self.data_blobs.append((name, payload, align))

    # --- Instructions ---
    def nop(self) -> None: self.emit(0x0009)
    def rts(self) -> None: self.emit(0x000B)
    def mov_i(self, imm: int, rn: int) -> None: self.emit(0xE000 | (rn << 8) | (imm & 0xFF))
    def mov_r(self, rm: int, rn: int) -> None: self.emit(0x6003 | (rn << 8) | (rm << 4))
    def add_i(self, imm: int, rn: int) -> None: self.emit(0x7000 | (rn << 8) | (imm & 0xFF))
    def add_r(self, rm: int, rn: int) -> None: self.emit(0x300C | (rn << 8) | (rm << 4))
    def sub_r(self, rm: int, rn: int) -> None: self.emit(0x3008 | (rn << 8) | (rm << 4))
    def and_r(self, rm: int, rn: int) -> None: self.emit(0x2009 | (rn << 8) | (rm << 4))
    def or_r(self, rm: int, rn: int) -> None: self.emit(0x200B | (rn << 8) | (rm << 4))
    def xor_r(self, rm: int, rn: int) -> None: self.emit(0x200A | (rn << 8) | (rm << 4))
    def tst_r(self, rm: int, rn: int) -> None: self.emit(0x2008 | (rn << 8) | (rm << 4))
    def cmp_eq_i(self, imm: int) -> None: self.emit(0x8800 | (imm & 0xFF))
    def cmp_eq_r(self, rm: int, rn: int) -> None: self.emit(0x3000 | (rn << 8) | (rm << 4))
    def cmp_gt_r(self, rm: int, rn: int) -> None: self.emit(0x3007 | (rn << 8) | (rm << 4))
    def cmp_ge_r(self, rm: int, rn: int) -> None: self.emit(0x3003 | (rn << 8) | (rm << 4))
    def cmp_pl(self, rn: int) -> None: self.emit(0x4015 | (rn << 8))
    def shll(self, rn: int) -> None: self.emit(0x4000 | (rn << 8))
    def shll2(self, rn: int) -> None: self.emit(0x4008 | (rn << 8))
    def shll8(self, rn: int) -> None: self.emit(0x4018 | (rn << 8))
    def shlr(self, rn: int) -> None: self.emit(0x4001 | (rn << 8))
    def shlr2(self, rn: int) -> None: self.emit(0x4009 | (rn << 8))
    def dt(self, rn: int) -> None: self.emit(0x4010 | (rn << 8))
    def movl_ld(self, rm: int, rn: int, disp_w: int = 0) -> None: self.emit(0x5000 | (rn << 8) | (rm << 4) | (disp_w & 0xF))
    def movl_st(self, rm: int, rn: int, disp_w: int = 0) -> None: self.emit(0x1000 | (rn << 8) | (rm << 4) | (disp_w & 0xF))
    def movl_inc(self, rm: int, rn: int) -> None: self.emit(0x6006 | (rn << 8) | (rm << 4))
    def movw_ld(self, rm: int, rn: int) -> None: self.emit(0x6001 | (rn << 8) | (rm << 4))
    def movb_inc(self, rm: int, rn: int) -> None: self.emit(0x6004 | (rn << 8) | (rm << 4))
    def movb_st(self, rm: int, rn: int) -> None: self.emit(0x2000 | (rn << 8) | (rm << 4))
    def pref(self, rn: int) -> None: self.emit(0x0083 | (rn << 8))
    def lds_fpul(self, rn: int) -> None: self.emit(0x405A | (rn << 8))
    def sts_fpul(self, rn: int) -> None: self.emit(0x005A | (rn << 8))
    def float_fpul(self, fr: int) -> None: self.emit(0xF02D | (fr << 8))
    def fadd(self, fm: int, fn: int) -> None: self.emit(0xF000 | (fn << 8) | (fm << 4))
    def fmov_st(self, fm: int, rn: int) -> None: self.emit(0xF00A | (rn << 8) | (fm << 4))
    def fmov_ld(self, rm: int, fn: int) -> None: self.emit(0xF008 | (fn << 8) | (rm << 4))
    def sts_pr_dec(self, rn: int) -> None: self.emit(0x4022 | (rn << 8))
    def lds_pr_inc(self, rn: int) -> None: self.emit(0x4026 | (rn << 8))
    def movl_lit(self, val: int, rn: int) -> None:
        lbl = self.lit(val)
        self.fixups.append((len(self.buf), "movl_pc", lbl))
        self.emit(0xD000 | (rn << 8))
    def movl_sym(self, lbl: str, rn: int) -> None:
        if lbl not in self.sym_slots and lbl not in self.pending_syms:
            self.pending_syms.append(lbl)
        self.fixups.append((len(self.buf), "movl_pc_sym", lbl))
        self.emit(0xD000 | (rn << 8))
    def bt(self, lbl: str) -> None:
        self.fixups.append((len(self.buf), "b8", lbl))
        self.emit(0x8900)
    def bf(self, lbl: str) -> None:
        self.fixups.append((len(self.buf), "b8", lbl))
        self.emit(0x8B00)
    def bra(self, lbl: str) -> None:
        self.fixups.append((len(self.buf), "b12", lbl))
        self.emit(0xA000)
    def bsr(self, lbl: str) -> None:
        self.fixups.append((len(self.buf), "b12", lbl))
        self.emit(0xB000)

    def store_reg(self, addr: int, val: int) -> None:
        self.movl_lit(addr, 0)
        self.movl_lit(val, 1)
        self.movl_st(1, 0)

    def finalize(self) -> bytes:
        # Emit symbol-address slots then literal pool on 4-byte boundary.
        # (Any mid-function flush_pool() already resolved earlier refs.)
        self.flush_pool(jump_over=False)
        for name, payload, align in self.data_blobs:
            self.align(align)
            self.labels[name] = len(self.buf)
            self.buf.extend(payload)
        # Patch symbol pointer slots.
        for lbl, slot_off in self.sym_slots.items():
            addr = self.base + self.labels[lbl]
            struct.pack_into("<I", self.buf, slot_off, addr)
        # Patch branch & PC-relative fixups.
        for off, kind, lbl in self.fixups:
            op = struct.unpack_from("<H", self.buf, off)[0]
            if kind == "movl_pc" or kind == "movl_pc_sym":
                target = self.labels[lbl] if kind == "movl_pc" else self.sym_slots[lbl]
                pc_base = (off & ~3) + 4
                disp = (target - pc_base) // 4
                assert 0 <= disp <= 255, f"{kind} disp out of range: {disp} for {lbl}"
                op = (op & 0xFF00) | disp
            elif kind == "b8":
                target = self.labels[lbl]
                disp = (target - (off + 4)) // 2
                assert -128 <= disp <= 127, f"b8 disp out of range: {disp} for {lbl}"
                op = (op & 0xFF00) | (disp & 0xFF)
            elif kind == "b12":
                target = self.labels[lbl]
                disp = (target - (off + 4)) // 2
                assert -2048 <= disp <= 2047, f"b12 disp out of range: {disp} for {lbl}"
                op = (op & 0xF000) | (disp & 0xFFF)
            struct.pack_into("<H", self.buf, off, op)
        return bytes(self.buf)

    def flush_pool(self, jump_over: bool = True) -> None:
        if not self.lits and not self.pending_syms:
            return
        skip_lbl = f"__pool_skip_{len(self.buf)}"
        if jump_over:
            self.bra(skip_lbl)
            self.nop()
        self.align(4)
        for lbl in self.pending_syms:
            self.sym_slots[lbl] = len(self.buf)
            self.buf.extend(b"\x00\x00\x00\x00")
        self.pending_syms.clear()
        for val, lbl in self.lits:
            self.labels[lbl] = len(self.buf)
            self.buf.extend(struct.pack("<I", val))
        self.lits.clear()
        self.lit_map.clear()
        if jump_over:
            self.label(skip_lbl)


def emit_sq_upload(a: Sh4Asm, tex_sym: str, dst_sq_addr: int, words_count: int) -> None:
    """Copy `words_count` u32 words (multiple of 8) from `tex_sym` via SQ @ dst_sq_addr."""
    assert words_count % 8 == 0
    a.movl_sym(tex_sym, 4)        # r4 = src
    a.movl_lit(dst_sq_addr, 5)    # r5 = SQ dst (0xE1180000 / 0xE1181000)
    a.mov_i(words_count // 8, 6)  # r6 = burst count
    lbl = f"sq_up_{tex_sym}"
    a.label(lbl)
    for w in range(8):
        a.movl_inc(4, 7)
        a.movl_st(7, 5, w)
    a.pref(5)
    a.add_i(32, 5)
    a.dt(6)
    a.bf(lbl)


def build_code() -> bytes:
    a = Sh4Asm(LOAD_BASE)

    # --- Entry point ---
    a.label("start")
    # Enable CCR.ORA | CCR.ICI | CCR.ICE (0x0821) and exercise OCRAM scratch.
    a.store_reg(0xFF00001C, 0x0821)
    a.store_reg(OCRAM_SCRATCH, 0)       # frame counter
    a.store_reg(OCRAM_SCRATCH + 4, 80)  # horizontal X offset (pixels)
    a.store_reg(OCRAM_SCRATCH + 8, 2)   # velocity X

    # Print boot banner on SCIF.
    a.movl_sym("str_boot", 4)
    a.bsr("scif_puts")
    a.nop()

    # Configure LMMODE0 = 0 (64-bit interleaved texture path) & QACR0/1 = 0x10.
    a.store_reg(0xA05F6884, 0)
    a.store_reg(0xA05F6888, 0)
    a.store_reg(0xFF000038, 0x10)
    a.store_reg(0xFF00003C, 0x10)

    # Upload 32x32 RGB565 texture 0 -> 0x11180000 and ARGB4444 texture 1 -> 0x11181000.
    emit_sq_upload(a, "tex0_rgb565", 0xE1000000 | TEX0_OFF, 512)
    emit_sq_upload(a, "tex1_argb4444", 0xE1000000 | TEX1_OFF, 512)
    a.flush_pool(jump_over=True)

    # Build 300-tile 640x480 (20x15) Region Array with Opaque (list 0) + Translucent (list 2) OPBs.
    a.movl_lit(0xA5000000 | REGION_OFF, 4)  # r4 = region write cursor
    a.movl_lit(OL_BASE, 5)                  # r5 = OPB cursor
    a.mov_i(0, 6)                           # r6 = ty
    a.label("ra_y")
    a.mov_i(0, 7)                           # r7 = tx
    a.label("ra_x")
    # word 0: (last ? 0x80000000 : 0) | 0x20000000 | (ty << 8) | (tx << 2)
    a.mov_r(6, 0)
    a.shll8(0)
    a.mov_r(7, 1)
    a.shll2(1)
    a.or_r(1, 0)
    a.movl_lit(0x20000000, 2)
    a.or_r(2, 0)
    # Check if ty == 14 && tx == 19 -> set LAST bit 0x80000000
    a.mov_r(0, 3)  # save control word
    a.mov_i(TILES_Y - 1, 0)
    a.cmp_eq_r(6, 0)
    a.bf("ra_not_last")
    a.mov_i(TILES_X - 1, 0)
    a.cmp_eq_r(7, 0)
    a.bf("ra_not_last")
    a.movl_lit(0x80000000, 2)
    a.or_r(2, 3)
    a.label("ra_not_last")
    a.movl_st(3, 4, 0)        # word 0: tile control
    a.movl_st(5, 4, 1)        # word 1: opaque OPB (ol_base + idx * 32)
    a.movl_lit(0x80000000, 2)
    a.movl_st(2, 4, 2)        # word 2: opaque modifier (empty)
    a.movl_lit(TILES_X * TILES_Y * 32, 1)
    a.add_r(5, 1)
    a.movl_st(1, 4, 3)        # word 3: translucent OPB (ol_base + 300*32 + idx * 32)
    a.movl_st(2, 4, 4)        # word 4: translucent modifier (empty)
    a.add_i(20, 4)
    a.add_i(32, 5)
    a.add_i(1, 7)
    a.mov_i(TILES_X, 0)
    a.cmp_eq_r(7, 0)
    a.bf("ra_x")
    a.add_i(1, 6)
    a.mov_i(TILES_Y, 0)
    a.cmp_eq_r(6, 0)
    a.bf("ra_y")

    # Configure Holly TA & 640x480 RGB565 scanout.
    a.store_reg(0xA05F8008, 0)                           # PVR_SOFTRESET = 0
    a.store_reg(0xA05F8124, OL_BASE)                     # TA_OL_BASE
    a.store_reg(0xA05F8128, ISP_BASE)                    # TA_ISP_BASE
    a.store_reg(0xA05F812C, 0x0007FFFF)                  # TA_OL_LIMIT
    a.store_reg(0xA05F8130, 0x0017FFFF)                  # TA_ISP_LIMIT
    a.store_reg(0xA05F813C, ((TILES_Y - 1) << 16) | (TILES_X - 1))  # TA_TILE_CLIP
    a.store_reg(0xA05F8140, 0x00000101)                  # TA_ALLOC_CTRL: Opaque + Translucent 32B
    a.store_reg(0xA05F8164, NEXT_OPB)                    # TA_NEXT_OPB_INIT
    a.store_reg(0xA05F8020, ISP_BASE)                    # PARAM_BASE
    a.store_reg(0xA05F802C, REGION_OFF)                  # REGION_BASE
    a.store_reg(0xA05F8048, 0x00000001)                  # FB_W_CTRL: RGB565
    a.store_reg(0xA05F804C, 160)                         # FB_W_LINESTRIDE = 640*2/8
    a.store_reg(0xA05F8068, (639 << 16) | 0)             # FB_X_CLIP
    a.store_reg(0xA05F806C, (479 << 16) | 0)             # FB_Y_CLIP
    a.store_reg(0xA05F8088, f32(0.0001))                 # ISP_BACKGND_D
    a.store_reg(0xA05F808C, 0)                           # ISP_BACKGND_T
    a.store_reg(0xA05F8044, 0x00800005)                  # FB_R_CTRL: 640x480 RGB565 enable
    a.store_reg(0xA05F805C, (1 << 20) | (479 << 10) | 319)  # FB_R_SIZE: 640x480
    a.store_reg(0xA05F8050, FB0_OFF)                     # FB_R_SOF1
    a.store_reg(0xA05F8054, FB0_OFF)                     # FB_R_SOF2
    a.store_reg(0xA05F80D0, 0)                           # SPG_CONTROL
    a.flush_pool(jump_over=True)

    # --- Per-frame loop ---
    a.label("frame_loop")
    # 1. Trigger Maple DMA Get Condition on Port A.
    a.movl_lit(MAPLE_TX_ADDR, 4)
    a.movl_lit(0x80000000 | (0 << 16) | 1, 1)  # last=1, port=0, words=1
    a.movl_st(1, 4, 0)
    a.movl_lit(MAPLE_RX_ADDR & 0x00FFFFFF, 1)
    a.movl_st(1, 4, 1)
    a.movl_lit(0x01000009, 1)                  # Get Condition (cmd=0x09), func=CONTROLLER
    a.movl_st(1, 4, 2)
    a.store_reg(0xA05F6C04, MAPLE_TX_ADDR & 0x00FFFFFF)
    a.store_reg(0xA05F6C14, 1)
    a.store_reg(0xA05F6C18, 1)

    # Read OCRAM frame counter (r8), X pos (r9), vel (r10).
    a.movl_lit(OCRAM_SCRATCH, 11)
    a.movl_ld(11, 8, 0)
    a.movl_ld(11, 9, 1)
    a.movl_ld(11, 10, 2)

    # Steer X position using Maple active-low D-pad Left (0x40) / Right (0x80).
    a.movl_lit(MAPLE_RX_ADDR + 8, 0)
    a.movw_ld(0, 1)
    a.mov_i(0x40, 2)
    a.tst_r(2, 1)
    a.bf("no_left")
    a.add_i(-12, 9)
    a.label("no_left")
    a.movl_lit(0x0080, 2)
    a.tst_r(2, 1)
    a.bf("no_right")
    a.add_i(12, 9)
    a.label("no_right")

    # Bounce X between 40 and 360 so the demo always animates smoothly.
    a.add_r(10, 9)
    a.movl_lit(360, 0)
    a.cmp_gt_r(0, 9)
    a.bf("chk_min")
    a.mov_i(-4, 10)
    a.label("chk_min")
    a.mov_i(40, 0)
    a.cmp_gt_r(9, 0)
    a.bf("save_state")
    a.mov_i(4, 10)
    a.label("save_state")
    a.movl_st(9, 11, 1)
    a.movl_st(10, 11, 2)

    # Convert x0 (r9) -> float fr0, x0 + 220 -> float fr1.
    a.lds_fpul(9)
    a.float_fpul(0)
    a.mov_r(9, 1)
    a.movl_lit(220, 2)
    a.add_r(2, 1)
    a.lds_fpul(1)
    a.float_fpul(1)

    # 2. Initialize Holly TA for new frame.
    a.store_reg(0xA05F8144, 0x80000000)  # TA_LIST_INIT

    # 3. Copy Opaque template to OP_DMA_BUF (11 * 32 = 352 bytes), patch animated textured quad X.
    a.movl_sym("opaque_pkts", 4)
    a.movl_lit(OP_DMA_BUF, 5)
    a.mov_i(88, 6)  # 352 / 4 = 88 words
    a.label("cp_op")
    a.movl_inc(4, 7)
    a.movl_st(7, 5)
    a.add_i(4, 5)
    a.dt(6)
    a.bf("cp_op")

    # Patch vertex X of the textured opaque quad (packets 6,7,8,9 -> offset 192,224,256,288, +4).
    a.movl_lit(OP_DMA_BUF + 196, 5)
    a.fmov_st(0, 5)
    a.add_i(32, 5)
    a.fmov_st(1, 5)
    a.add_i(32, 5)
    a.fmov_st(0, 5)
    a.add_i(32, 5)
    a.fmov_st(1, 5)

    # Submit Opaque List 0 via SH7091 CH2-DMA -> Holly TA (0x10000000).
    a.store_reg(0xFFA00020, OP_DMA_BUF & 0x00FFFFFF)  # SAR2
    a.store_reg(0xFFA00028, 352 // 32)                # DMATCR2
    a.store_reg(0xFFA0002C, 0x12C1)                   # CHCR2
    a.store_reg(0xA05F6800, 0x10000000)               # SB_C2DSTAT
    a.store_reg(0xA05F6804, 352)                      # SB_C2DLEN
    a.store_reg(0xA05F6808, 1)                        # SB_C2DST = go

    # 4. Submit Translucent List 2 ARGB4444 quad via SH-4 Store Queues.
    # Shift translucent quad slightly right/down for clear overlap over textured opaque panel.
    a.mov_r(9, 1)
    a.add_i(90, 1)
    a.lds_fpul(1)
    a.float_fpul(2)  # tx0
    a.movl_lit(220, 2)
    a.add_r(2, 1)
    a.lds_fpul(1)
    a.float_fpul(3)  # tx1

    a.movl_sym("trans_pkts", 4)
    a.movl_lit(0xE0000000, 5)
    a.mov_i(6, 6)  # 6 bursts (hdr + 4 verts + EOL)
    a.label("sq_tr")
    for w in range(8):
        a.movl_inc(4, 7)
        a.movl_st(7, 5, w)
    # Patch X coordinates on vertex packets (r6 == 5,4,3,2 -> v0,v1,v2,v3).
    a.mov_i(5, 0)
    a.cmp_eq_r(6, 0)
    a.bf("not_v0")
    a.mov_r(5, 1)
    a.add_i(4, 1)
    a.fmov_st(2, 1)
    a.label("not_v0")
    a.mov_i(4, 0)
    a.cmp_eq_r(6, 0)
    a.bf("not_v1")
    a.mov_r(5, 1)
    a.add_i(4, 1)
    a.fmov_st(3, 1)
    a.label("not_v1")
    a.mov_i(3, 0)
    a.cmp_eq_r(6, 0)
    a.bf("not_v2")
    a.mov_r(5, 1)
    a.add_i(4, 1)
    a.fmov_st(2, 1)
    a.label("not_v2")
    a.mov_i(2, 0)
    a.cmp_eq_r(6, 0)
    a.bf("not_v3")
    a.mov_r(5, 1)
    a.add_i(4, 1)
    a.fmov_st(3, 1)
    a.label("not_v3")
    a.pref(5)
    a.dt(6)
    a.bf("sq_tr")

    # Select double buffer (FB0 / FB1) from frame_num & 1.
    a.mov_r(8, 0)
    a.mov_i(1, 1)
    a.tst_r(1, 0)
    a.bt("use_fb0")
    a.movl_lit(FB1_OFF, 12)
    a.bra("do_render")
    a.nop()
    a.label("use_fb0")
    a.movl_lit(FB0_OFF, 12)
    a.label("do_render")

    # Clear pending render-done IRQ bit (2), write FB_W_SOF1, kick STARTRENDER.
    a.store_reg(0xA05F6900, 0x00000004)
    a.movl_lit(0xA05F8060, 0)
    a.movl_st(12, 0)
    a.store_reg(0xA05F8014, 1)

    # Wait for ASIC_ISTNRM bit 2 (PVR_RENDERDONE) with bounded safety counter.
    a.movl_lit(0xA05F6900, 0)
    a.movl_lit(200000, 6)
    a.label("wait_render")
    a.movl_ld(0, 1)
    a.mov_i(4, 2)
    a.tst_r(2, 1)
    a.bf("render_done")
    a.dt(6)
    a.bf("wait_render")
    a.label("render_done")
    a.store_reg(0xA05F6900, 0x00000004)

    # VSync-lock front buffer flip: wait for ASIC_ISTNRM VBLANK_IN (bit 3) before swapping SOF1/SOF2.
    a.store_reg(0xA05F6900, 0x00000008)
    a.movl_lit(0xA05F6900, 0)
    a.movl_lit(500000, 6)
    a.label("wait_vblank")
    a.movl_ld(0, 1)
    a.mov_i(8, 2)
    a.tst_r(2, 1)
    a.bf("vblank_hit")
    a.dt(6)
    a.bf("wait_vblank")
    a.label("vblank_hit")
    a.store_reg(0xA05F6900, 0x00000008)

    # Flip front scanout register to the completed 640x480 framebuffer.
    a.movl_lit(0xA05F8050, 0)
    a.movl_st(12, 0)
    a.movl_lit(0xA05F8054, 0)
    a.movl_st(12, 0)
    a.store_reg(0xA05F80D0, 0)  # SPG_CONTROL

    # Increment frame counter & log KOS_DEMO_FRAME on frames 1 and 4.
    a.add_i(1, 8)
    a.movl_st(8, 11, 0)
    a.mov_i(1, 0)
    a.cmp_eq_r(8, 0)
    a.bt("log_frame")
    a.mov_i(4, 0)
    a.cmp_eq_r(8, 0)
    a.bf("frame_next")
    a.label("log_frame")
    a.movl_sym("str_frame", 4)
    a.bsr("scif_puts")
    a.nop()
    a.label("frame_next")
    a.bra("frame_loop")
    a.nop()

    # --- Helper: scif_puts(r4 = cstr) ---
    a.label("scif_puts")
    a.movl_lit(0xFFE8000C, 0)
    a.label("scif_loop")
    a.movb_inc(4, 1)
    a.mov_r(1, 2)
    a.mov_i(0, 3)
    a.cmp_eq_r(3, 2)
    a.bt("scif_done")
    a.movb_st(1, 0)
    a.bra("scif_loop")
    a.nop()
    a.label("scif_done")
    a.rts()
    a.nop()

    # --- Data & Packet Templates ---
    def pkt(words: list[int]) -> bytes:
        assert len(words) == 8
        return struct.pack("<8I", *words)

    tcw_rgb565 = 0x0C000000 | (TEX0_OFF >> 3)
    tcw_argb4444 = 0x14000000 | (TEX1_OFF >> 3)

    opaque_data = b"".join([
        # Backdrop untextured quad (deep midnight blue -> teal gradient)
        pkt([0x80840002, 0xC0000000, 0x20000000, 0, 0, 0, 0, 0]),
        pkt([0xE0000000, f32(0.0),   f32(0.0),   f32(0.5), 0, 0, 0xFF0A1428, 0]),
        pkt([0xE0000000, f32(639.0), f32(0.0),   f32(0.5), 0, 0, 0xFF0A1E3A, 0]),
        pkt([0xE0000000, f32(0.0),   f32(479.0), f32(0.5), 0, 0, 0xFF143458, 0]),
        pkt([0xF0000000, f32(639.0), f32(479.0), f32(0.5), 0, 0, 0xFF0D2B4C, 0]),
        # Textured RGB565 opaque 3D panel (list 0)
        pkt([0x8084000A, 0xC0000000, 0x20800012, tcw_rgb565, 0, 0, 0, 0]),
        pkt([0xE0000000, f32(80.0),  f32(70.0),  f32(1.0), f32(0.0), f32(0.0), 0xFFFFFFFF, 0]),
        pkt([0xE0000000, f32(300.0), f32(70.0),  f32(1.0), f32(1.0), f32(0.0), 0xFFFFFFFF, 0]),
        pkt([0xE0000000, f32(80.0),  f32(310.0), f32(1.0), f32(0.0), f32(1.0), 0xFFFFFFFF, 0]),
        pkt([0xF0000000, f32(300.0), f32(310.0), f32(1.0), f32(1.0), f32(1.0), 0xFFFFFFFF, 0]),
        # EOL
        pkt([0] * 8),
    ])

    trans_data = b"".join([
        # Textured ARGB4444 translucent glass quad (list 2, SRCALPHA/INVSRCALPHA)
        pkt([0x8284000A, 0xC0000000, 0x94800012, tcw_argb4444, 0, 0, 0, 0]),
        pkt([0xE0000000, f32(170.0), f32(160.0), f32(2.0), f32(0.0), f32(0.0), 0xFFFFFFFF, 0]),
        pkt([0xE0000000, f32(390.0), f32(160.0), f32(2.0), f32(1.0), f32(0.0), 0xFFFFFFFF, 0]),
        pkt([0xE0000000, f32(170.0), f32(400.0), f32(2.0), f32(0.0), f32(1.0), 0xFFFFFFFF, 0]),
        pkt([0xF0000000, f32(390.0), f32(400.0), f32(2.0), f32(1.0), f32(1.0), 0xFFFFFFFF, 0]),
        # EOL
        pkt([0] * 8),
    ])

    a.data("str_boot", b"KOS_DEMO_BOOT 640x480 TEXTURED+TRANSLUCENT\n\x00", 4)
    a.data("str_frame", b"KOS_DEMO_FRAME\n\x00", 4)
    a.data("opaque_pkts", opaque_data, 32)
    a.data("trans_pkts", trans_data, 32)
    a.data("tex0_rgb565", struct.pack("<512I", *make_rgb565_tex()), 32)
    a.data("tex1_argb4444", struct.pack("<512I", *make_argb4444_tex()), 32)

    return a.finalize()


def wrap_elf32_sh(code: bytes) -> bytes:
    """Wrap payload in a minimal valid little-endian EM_SH ELF32 executable."""
    ehdr_size = 52
    phdr_size = 32
    p_offset = 0x100
    pad = b"\x00" * (p_offset - (ehdr_size + phdr_size))
    ehdr = struct.pack(
        "<16sHHIIIIIHHHHHH",
        b"\x7fELF\x01\x01\x01" + b"\x00" * 9,
        2,          # ET_EXEC
        42,         # EM_SH
        1,          # EV_CURRENT
        LOAD_BASE,  # e_entry
        ehdr_size,  # e_phoff
        0,          # e_shoff
        0,          # e_flags
        ehdr_size,  # e_ehsize
        phdr_size,  # e_phentsize
        1,          # e_phnum
        0, 0, 0,
    )
    phdr = struct.pack(
        "<IIIIIIII",
        1,          # PT_LOAD
        p_offset,
        LOAD_BASE,  # p_vaddr
        LOAD_BASE,  # p_paddr
        len(code),  # p_filesz
        len(code),  # p_memsz
        7,          # PF_R | PF_W | PF_X
        32,         # p_align
    )
    return ehdr + phdr + pad + code


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--output", required=True, help="Output EM_SH ELF32 file path")
    args = ap.parse_args()
    out = Path(args.output)
    out.parent.mkdir(parents=True, exist_ok=True)
    elf = wrap_elf32_sh(build_code())
    out.write_bytes(elf)
    print(f"wrote {out} ({len(elf)} bytes, entry=0x{LOAD_BASE:08x})")


if __name__ == "__main__":
    main()
