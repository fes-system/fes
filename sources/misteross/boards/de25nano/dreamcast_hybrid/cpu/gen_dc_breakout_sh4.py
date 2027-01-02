#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-or-later
"""Generate dc_breakout_sh4.h: a real Dreamcast SH-4 "Holly Breakout 3D" game.

The emitted SH-4 machine code runs inside the fes.dreamcast-hybrid AppCore
(AArch64 W^X JIT with NEON FTRV XMTRX transforms + SH-4 interpreter) and
drives real Dreamcast Holly PVR/TA hardware directly via:
  - Virtual Maple pad register @ 0xA05F6C80 (live USB gamepad/keyboard)
  - SH-4 XMTRX 4x4 perspective matrix transform (`FTRV XMTRX, FV0`)
  - SH-4 Store Queue (`0xE0000000` + `PREF @R4`) streaming opaque Gouraud
    triangle-strip packets through Tier-B coherent L3 DMA into fes_holly_ta
  - PVR_TA_LIST_INIT / PVR_FB_W_SOF1 / PVR_STARTRENDER

One call to DC_BREAKOUT_ENTRY executes a single complete game frame (physics,
collision, HUD, 3D FTRV transforms, TA submission, and STARTRENDER kick) and
returns via RTS so the host loop can await holly_frame_done and honor stop_req.

Usage:
    python3 gen_dc_breakout_sh4.py [output_header.h]
"""

from __future__ import annotations

import struct
import sys
from pathlib import Path

# Memory layout inside SH-4 guest RAM (base 0x8C000000).
GAME_BASE = 0x8C001000
ENTRY_PC = GAME_BASE
STATE_ADDR = 0x8C000800

# State struct layout (uint32_t / int32_t / float slots at STATE_ADDR).
OFF_FRAME_CNT   = 0x00  # uint32
OFF_SCORE       = 0x04  # uint32
OFF_LIVES       = 0x08  # uint32
OFF_BRICKS_LEFT = 0x0C  # uint32
OFF_BALL_X      = 0x10  # int32 (screen px, 0..319)
OFF_BALL_Y      = 0x14  # int32 (screen px, 0..239)
OFF_BALL_VX     = 0x18  # int32
OFF_BALL_VY     = 0x1C  # int32
OFF_PADDLE_X    = 0x20  # int32 (left edge px)
OFF_FB_IDX      = 0x24  # uint32 (0 or 1, backbuffer being rendered this frame)
OFF_PAD_LAST    = 0x28  # uint32
OFF_WAVE        = 0x2C  # uint32
OFF_BRICKS      = 0x30  # 40 * uint32 (5 rows x 8 cols: 1=alive, 0=broken)
OFF_STATE_END   = 0x30 + 40 * 4  # 0xD0

# Playfield geometry (320x240, 10x8 tiles).
SCREEN_W = 320
SCREEN_H = 240
LEFT_WALL = 16
RIGHT_WALL = 304
TOP_WALL = 22
BRICK_ROWS = 5
BRICK_COLS = 8
BRICK_W = 32
BRICK_H = 12
BRICK_GAP_X = 3
BRICK_GAP_Y = 3
BRICK_X0 = 22
BRICK_Y0 = 36
PADDLE_Y = 212
PADDLE_W = 54
PADDLE_H = 10
BALL_SZ = 8

# Hardware registers (P2 uncached aliases).
MAPLE_PAD_REG     = 0xA05F6C80  # bit0=L, bit1=R, bit2=A/reset, bit3=human_active
PVR_ID            = 0xA05F8000
PVR_STARTRENDER   = 0xA05F8014
PVR_FB_W_SOF1     = 0xA05F8060
PVR_TA_LIST_INIT  = 0xA05F8144
SH4_SQ0           = 0xE0000000
SH4_SQ1           = 0xE0000020

FB0_BASE = 0x00200000
FB1_BASE = 0x00240000

# Brick colors (top ARGB, bottom ARGB) for 5 rows.
ROW_COLORS = [
    (0xFFFF3A52, 0xFFB81028),  # coral red
    (0xFFFFA020, 0xFFC05800),  # amber orange
    (0xFFE8FF30, 0xFF90B800),  # lime gold
    (0xFF28F0D8, 0xFF008898),  # neon cyan
    (0xFFB870FF, 0xFF6020B8),  # violet
]


def f32(val: float) -> int:
    return struct.unpack("<I", struct.pack("<f", float(val)))[0]


class SH4Asm:
    """Minimal little-endian SH-4 assembler supporting the exact opcodes in sh4_interp/jit."""

    def __init__(self, base: int) -> None:
        self.base = base
        self.words: list[int] = []
        self.labels: dict[str, int] = {}
        self.relocs: list[tuple[int, str, str]] = []  # (idx, kind, label)
        self.pool: list[tuple[str, int]] = []
        self.pool_seen: dict[int, str] = {}
        self.pool_id = 0

    def pc(self) -> int:
        return self.base + len(self.words) * 2

    def label(self, name: str) -> None:
        if name in self.labels:
            raise ValueError(f"duplicate label {name}")
        self.labels[name] = self.pc()

    def lit(self, val: int) -> str:
        val &= 0xFFFFFFFF
        if val not in self.pool_seen:
            lbl = f"__lit_{self.pool_id}_{val:08x}"
            self.pool_seen[val] = lbl
            self.pool.append((lbl, val))
        return self.pool_seen[val]

    def emit(self, op: int) -> None:
        self.words.append(op & 0xFFFF)

    # --- Basic ops ---
    def nop(self) -> None: self.emit(0x0009)
    def rts(self) -> None: self.emit(0x000B)
    def mov_i(self, imm: int, rn: int) -> None:
        if not (-128 <= imm <= 127):
            raise ValueError(f"mov_i out of range: {imm}")
        self.emit(0xE000 | (rn << 8) | (imm & 0xFF))
    def mov(self, rm: int, rn: int) -> None: self.emit(0x6003 | (rn << 8) | (rm << 4))
    def mov_l_load(self, rm: int, rn: int, disp: int = 0) -> None:
        assert disp % 4 == 0 and 0 <= disp // 4 <= 15
        self.emit(0x5000 | (rn << 8) | (rm << 4) | (disp // 4))
    def mov_l_store(self, rm: int, rn: int, disp: int = 0) -> None:
        assert disp % 4 == 0 and 0 <= disp // 4 <= 15
        self.emit(0x1000 | (rn << 8) | (rm << 4) | (disp // 4))
    def mov_l_lit(self, val: int, rn: int) -> None:
        lbl = self.lit(val)
        self.relocs.append((len(self.words), "lit", lbl))
        self.emit(0xD000 | (rn << 8))
    def add_i(self, imm: int, rn: int) -> None:
        assert -128 <= imm <= 127
        self.emit(0x7000 | (rn << 8) | (imm & 0xFF))
    def add(self, rm: int, rn: int) -> None: self.emit(0x300C | (rn << 8) | (rm << 4))
    def sub(self, rm: int, rn: int) -> None: self.emit(0x3008 | (rn << 8) | (rm << 4))
    def neg(self, rm: int, rn: int) -> None: self.emit(0x600B | (rn << 8) | (rm << 4))
    def and_r(self, rm: int, rn: int) -> None: self.emit(0x2009 | (rn << 8) | (rm << 4))
    def or_r(self, rm: int, rn: int) -> None: self.emit(0x200B | (rn << 8) | (rm << 4))
    def xor_r(self, rm: int, rn: int) -> None: self.emit(0x200A | (rn << 8) | (rm << 4))
    def tst_i(self, imm: int) -> None: self.emit(0xC800 | (imm & 0xFF))
    def tst(self, rm: int, rn: int) -> None: self.emit(0x2008 | (rn << 8) | (rm << 4))
    def cmp_eq(self, rm: int, rn: int) -> None: self.emit(0x3000 | (rn << 8) | (rm << 4))
    def cmp_eq_i(self, imm: int) -> None:
        assert -128 <= imm <= 127
        self.emit(0x8800 | (imm & 0xFF))
    def cmp_ge(self, rm: int, rn: int) -> None: self.emit(0x3003 | (rn << 8) | (rm << 4))
    def cmp_gt(self, rm: int, rn: int) -> None: self.emit(0x3007 | (rn << 8) | (rm << 4))
    def cmp_hs(self, rm: int, rn: int) -> None: self.emit(0x3002 | (rn << 8) | (rm << 4))
    def cmp_hi(self, rm: int, rn: int) -> None: self.emit(0x3006 | (rn << 8) | (rm << 4))
    def cmp_pl(self, rn: int) -> None: self.emit(0x4015 | (rn << 8))
    def cmp_pz(self, rn: int) -> None: self.emit(0x4011 | (rn << 8))
    def shll2(self, rn: int) -> None: self.emit(0x4008 | (rn << 8))
    def shll8(self, rn: int) -> None: self.emit(0x4018 | (rn << 8))
    def shlr(self, rn: int) -> None: self.emit(0x4001 | (rn << 8))
    def shlr2(self, rn: int) -> None: self.emit(0x4009 | (rn << 8))
    def shlr8(self, rn: int) -> None: self.emit(0x4019 | (rn << 8))
    def shal(self, rn: int) -> None: self.emit(0x4020 | (rn << 8))
    def shar(self, rn: int) -> None: self.emit(0x4021 | (rn << 8))
    def pref(self, rn: int) -> None: self.emit(0x0083 | (rn << 8))
    def dt(self, rn: int) -> None: self.emit(0x4010 | (rn << 8))
    def push(self, rn: int) -> None: self.emit(0x2F06 | (rn << 4))  # MOV.L Rn, @-R15
    def pop(self, rn: int) -> None: self.emit(0x60F6 | (rn << 8))   # MOV.L @R15+, Rn
    def sts_pr(self, rn: int) -> None: self.emit(0x002A | (rn << 8))
    def lds_pr(self, rn: int) -> None: self.emit(0x402A | (rn << 8))
    def stsm_pr(self) -> None: self.emit(0x4F22)  # STS.L PR, @-R15
    def ldsm_pr(self) -> None: self.emit(0x4F26)  # LDS.L @R15+, PR

    # --- Branches ---
    def bt(self, lbl: str) -> None:
        self.relocs.append((len(self.words), "br8", lbl))
        self.emit(0x8900)
    def bf(self, lbl: str) -> None:
        self.relocs.append((len(self.words), "br8", lbl))
        self.emit(0x8B00)
    def bra(self, lbl: str) -> None:
        self.relocs.append((len(self.words), "br12", lbl))
        self.emit(0xA000)
    def bsr(self, lbl: str) -> None:
        self.relocs.append((len(self.words), "br12", lbl))
        self.emit(0xB000)
    def jsr(self, rn: int) -> None: self.emit(0x400B | (rn << 8))
    def mov_l_addr(self, lbl: str, rn: int) -> None:
        plbl = f"__addr_{lbl}_{len(self.words)}"
        self.relocs.append((len(self.words), "lit", plbl))
        self.pool.append((plbl, f"@{lbl}"))
        self.emit(0xD000 | (rn << 8))

    def flush_pool(self) -> None:
        if not self.pool:
            return
        if (self.pc() & 2) != 0:
            self.nop()
        for lbl, val in self.pool:
            self.labels[lbl] = self.pc()
            if isinstance(val, str) and val.startswith("@"):
                self.relocs.append((len(self.words), "abs32", val[1:]))
                self.words.append(0)
                self.words.append(0)
            else:
                self.words.append(val & 0xFFFF)
                self.words.append((val >> 16) & 0xFFFF)
        self.pool = []
        self.pool_seen = {}
        self.pool_id += 1

    # --- FPU ---
    def lds_fpul(self, rn: int) -> None: self.emit(0x405A | (rn << 8))
    def sts_fpul(self, rn: int) -> None: self.emit(0x005A | (rn << 8))
    def flds_fpul(self, fn: int) -> None: self.emit(0xF01D | (fn << 8))
    def fsts_fpul(self, fn: int) -> None: self.emit(0xF00D | (fn << 8))
    def float_fpul(self, fn: int) -> None: self.emit(0xF02D | (fn << 8))
    def fldi0(self, fn: int) -> None: self.emit(0xF08D | (fn << 8))
    def fldi1(self, fn: int) -> None: self.emit(0xF09D | (fn << 8))
    def fmov_load(self, rm: int, fn: int) -> None: self.emit(0xF008 | (fn << 8) | (rm << 4))
    def fmov_store(self, fm: int, rn: int) -> None: self.emit(0xF00A | (rn << 8) | (fm << 4))
    def ftrv_fv0(self) -> None: self.emit(0xF1FD)  # FTRV XMTRX, FV0

    def finish(self) -> bytes:
        self.flush_pool()
        # Resolve relocations.
        for idx, kind, lbl in self.relocs:
            if lbl not in self.labels:
                raise KeyError(f"missing label {lbl}")
            src_pc = self.base + idx * 2
            dst = self.labels[lbl]
            if kind == "abs32":
                self.words[idx] = dst & 0xFFFF
                self.words[idx + 1] = (dst >> 16) & 0xFFFF
            elif kind == "lit":
                base_pc = (src_pc + 4) & ~3
                diff = dst - base_pc
                if diff < 0 or (diff % 4) != 0 or diff // 4 > 255:
                    raise ValueError(f"lit pool out of range: {lbl} diff={diff} at pc={src_pc:#x}")
                self.words[idx] = (self.words[idx] & 0xFF00) | (diff // 4)
            elif kind == "br8":
                diff = (dst - (src_pc + 4)) // 2
                if not (-128 <= diff <= 127):
                    raise ValueError(f"br8 out of range: {lbl} diff={diff} at pc={src_pc:#x}")
                self.words[idx] = (self.words[idx] & 0xFF00) | (diff & 0xFF)
            elif kind == "br12":
                diff = (dst - (src_pc + 4)) // 2
                if not (-2048 <= diff <= 2047):
                    raise ValueError(f"br12 out of range: {lbl} diff={diff} at pc={src_pc:#x}")
                self.words[idx] = (self.words[idx] & 0xF000) | (diff & 0xFFF)
        out = bytearray()
        for w in self.words:
            out.extend(struct.pack("<H", w))
        return bytes(out)


def build_program() -> tuple[bytes, dict[str, int]]:
    a = SH4Asm(GAME_BASE)

    # Global registers across dc_breakout_frame:
    #   R14 = STATE_ADDR (0x8C000800)
    #   R13 = active SQ slot toggle (0 or 32)
    #   R12 = SH4_SQ0 (0xE0000000)
    #   R11 = row/scratch pointer in helper loops
    #   R15 = stack (caller sets SP = 0x8C00FF00)

    a.label("entry")
    a.stsm_pr()
    a.mov_l_lit(STATE_ADDR, 14)
    a.mov_l_lit(SH4_SQ0, 12)
    a.mov_i(0, 13)

    # Check frame_cnt == 0 -> initialize wave / state.
    a.mov_l_load(14, 0, OFF_FRAME_CNT)
    a.cmp_eq_i(0)
    a.bf("read_input")
    a.bsr("reset_game")
    a.nop()

    # Read virtual Maple pad register @ 0xA05F6C80 into R1.
    a.label("read_input")
    a.mov_l_lit(MAPLE_PAD_REG, 2)
    a.mov_l_load(2, 1, 0)
    a.mov_l_store(1, 14, OFF_PAD_LAST)

    # Bit 2: manual reset/re-serve when pressed.
    a.mov(1, 0)
    a.tst_i(4)
    a.bt("check_human")
    a.bsr("reset_game")
    a.nop()
    a.mov_l_load(14, 1, OFF_PAD_LAST)

    # Bit 3: human active -> use Left(bit0) / Right(bit1), else attract-mode AI.
    a.label("check_human")
    a.mov(1, 0)
    a.tst_i(8)
    a.bt("ai_paddle")
    # Human mode: Left moves -5, Right moves +5.
    a.mov_l_load(14, 3, OFF_PADDLE_X)
    a.mov(1, 0)
    a.tst_i(1)
    a.bt("check_right")
    a.add_i(-5, 3)
    a.label("check_right")
    a.mov(1, 0)
    a.tst_i(2)
    a.bt("clamp_paddle")
    a.add_i(5, 3)
    a.bra("clamp_paddle")
    a.nop()

    # Attract-mode AI: smoothly steer paddle center toward ball_x.
    a.label("ai_paddle")
    a.mov_l_load(14, 3, OFF_PADDLE_X)
    a.mov(3, 4)
    a.add_i(PADDLE_W // 2 - BALL_SZ // 2, 4)  # paddle center
    a.mov_l_load(14, 5, OFF_BALL_X)
    a.cmp_gt(4, 5)  # ball_x > center?
    a.bt("ai_right")
    a.cmp_gt(5, 4)  # center > ball_x?
    a.bt("ai_left")
    a.bra("clamp_paddle")
    a.nop()
    a.label("ai_right")
    a.add_i(4, 3)
    a.bra("clamp_paddle")
    a.nop()
    a.label("ai_left")
    a.add_i(-4, 3)

    # Clamp paddle_x to [LEFT_WALL + 4, RIGHT_WALL - PADDLE_W - 4].
    a.label("clamp_paddle")
    a.mov_l_lit(LEFT_WALL + 4, 4)
    a.cmp_ge(4, 3) # paddle_x >= LEFT_WALL+4?
    a.bt("clamp_hi")
    a.mov(4, 3)
    a.label("clamp_hi")
    a.mov_l_lit(RIGHT_WALL - PADDLE_W - 4, 4)
    a.cmp_ge(3, 4) # MAX >= paddle_x?
    a.bt("save_paddle")
    a.mov(4, 3)
    a.label("save_paddle")
    a.mov_l_store(3, 14, OFF_PADDLE_X)

    # Update ball position: ball_x += ball_vx, ball_y += ball_vy.
    a.mov_l_load(14, 5, OFF_BALL_X)
    a.mov_l_load(14, 6, OFF_BALL_Y)
    a.mov_l_load(14, 7, OFF_BALL_VX)
    a.mov_l_load(14, 8, OFF_BALL_VY)
    a.add(7, 5)
    a.add(8, 6)

    # Left wall bounce.
    a.mov_l_lit(LEFT_WALL, 4)
    a.cmp_ge(4, 5)
    a.bt("check_wall_r")
    a.mov(4, 5)
    a.neg(7, 7)

    # Right wall bounce.
    a.label("check_wall_r")
    a.mov_l_lit(RIGHT_WALL - BALL_SZ, 4)
    a.cmp_ge(5, 4)
    a.bt("check_wall_t")
    a.mov(4, 5)
    a.neg(7, 7)

    # Top wall bounce.
    a.label("check_wall_t")
    a.mov_l_lit(TOP_WALL, 4)
    a.cmp_ge(4, 6)
    a.bt("check_paddle")
    a.mov(4, 6)
    a.neg(8, 8)

    # Paddle collision (only if ball_vy > 0).
    a.label("check_paddle")
    a.cmp_pl(8)
    a.bf("check_miss")
    a.mov_l_lit(PADDLE_Y - BALL_SZ, 4)
    a.cmp_ge(4, 6) # ball_y >= PADDLE_Y - BALL_SZ
    a.bf("check_miss")
    a.mov_l_lit(PADDLE_Y + 6, 4)
    a.cmp_ge(6, 4) # PADDLE_Y + 6 >= ball_y
    a.bf("check_miss")
    # Horizontal overlap: ball_x + BALL_SZ >= paddle_x && paddle_x + PADDLE_W >= ball_x
    a.mov(5, 4)
    a.add_i(BALL_SZ, 4)
    a.cmp_ge(3, 4)
    a.bf("check_miss")
    a.mov(3, 4)
    a.add_i(PADDLE_W, 4)
    a.cmp_ge(5, 4)
    a.bf("check_miss")
    # Bounce off paddle!
    a.mov_l_lit(PADDLE_Y - BALL_SZ, 6)
    a.neg(8, 8)
    # Slight angle adjustment based on hit offset vs paddle center.
    a.mov(5, 0)
    a.sub(3, 0)
    a.add_i(-(PADDLE_W // 2 - BALL_SZ // 2), 0)
    a.mov_i(8, 4)
    a.cmp_gt(4, 0)
    a.bt("vx_pos")
    a.mov_i(-8, 4)
    a.cmp_gt(0, 4)
    a.bt("vx_neg")
    a.bra("check_miss")
    a.nop()
    a.label("vx_pos")
    a.mov_i(3, 7)
    a.bra("check_miss")
    a.nop()
    a.label("vx_neg")
    a.mov_i(-3, 7)

    # Bottom miss check: if ball_y >= SCREEN_H - 8 -> miss!
    a.label("check_miss")
    a.mov_l_lit(SCREEN_H - 8, 4)
    a.cmp_ge(4, 6)
    a.bf("save_ball")
    # Lose a life, re-serve ball.
    a.mov_l_load(14, 0, OFF_LIVES)
    a.add_i(-1, 0)
    a.cmp_pl(0)
    a.bt("re_serve")
    a.bsr("reset_game")
    a.nop()
    a.bra("ball_done")
    a.nop()
    a.label("re_serve")
    a.mov_l_store(0, 14, OFF_LIVES)
    a.mov_l_lit(156, 5)
    a.mov_l_lit(150, 6)
    a.mov_i(3, 7)
    a.mov_i(-3, 8)

    a.label("save_ball")
    a.mov_l_store(5, 14, OFF_BALL_X)
    a.mov_l_store(6, 14, OFF_BALL_Y)
    a.mov_l_store(7, 14, OFF_BALL_VX)
    a.mov_l_store(8, 14, OFF_BALL_VY)
    a.label("ball_done")
    a.bra("after_pool1")
    a.nop()
    a.flush_pool()
    a.label("after_pool1")

    # Brick collision loop (5 rows x 8 cols).
    a.bsr("collide_bricks")
    a.nop()

    # Check if wave cleared -> respawn bricks and bump wave.
    a.mov_l_load(14, 0, OFF_BRICKS_LEFT)
    a.cmp_eq_i(0)
    a.bf("render_start")
    a.mov_l_load(14, 1, OFF_WAVE)
    a.add_i(1, 1)
    a.mov_l_store(1, 14, OFF_WAVE)
    a.bsr("refill_bricks")
    a.nop()

    # ================================================================
    # Real Dreamcast Holly TA rendering via Store Queue + NEON FTRV!
    # ================================================================
    a.label("render_start")
    a.mov_l_lit(PVR_TA_LIST_INIT, 2)
    a.mov_l_lit(0x80000000, 3)
    a.mov_l_store(3, 2, 0)

    # Emit Opaque Polygon Header (untextured, Gouraud, depth=ALWAYS, cull=NONE).
    a.bsr("emit_poly_hdr")
    a.nop()

    # Background playfield slab (subtle deep blue-black gradient).
    a.mov_l_lit(LEFT_WALL, 4)
    a.mov_l_lit(TOP_WALL, 5)
    a.mov_l_lit(RIGHT_WALL, 6)
    a.mov_l_lit(SCREEN_H - 6, 7)
    a.mov_l_lit(0xFF0A1428, 8)
    a.mov_l_lit(0xFF102444, 9)
    a.bsr("emit_quad_3d")
    a.nop()

    # Left / Right / Top 3D metallic arcade borders.
    a.mov_l_lit(LEFT_WALL - 6, 4)
    a.mov_l_lit(TOP_WALL - 6, 5)
    a.mov_l_lit(LEFT_WALL, 6)
    a.mov_l_lit(SCREEN_H - 6, 7)
    a.mov_l_lit(0xFF40B8FF, 8)
    a.mov_l_lit(0xFF1848A0, 9)
    a.bsr("emit_quad_3d")
    a.nop()

    a.mov_l_lit(RIGHT_WALL, 4)
    a.mov_l_lit(TOP_WALL - 6, 5)
    a.mov_l_lit(RIGHT_WALL + 6, 6)
    a.mov_l_lit(SCREEN_H - 6, 7)
    a.mov_l_lit(0xFF40B8FF, 8)
    a.mov_l_lit(0xFF1848A0, 9)
    a.bsr("emit_quad_3d")
    a.nop()

    a.mov_l_lit(LEFT_WALL - 6, 4)
    a.mov_l_lit(TOP_WALL - 6, 5)
    a.mov_l_lit(RIGHT_WALL + 6, 6)
    a.mov_l_lit(TOP_WALL, 7)
    a.mov_l_lit(0xFF70E0FF, 8)
    a.mov_l_lit(0xFF2070D0, 9)
    a.bsr("emit_quad_3d")
    a.nop()

    # Render all alive bricks (5 rows x 8 cols).
    a.bsr("render_bricks")
    a.nop()

    # Render HUD: lives pips (top-left) and score progress bar (top-right).
    a.bsr("render_hud")
    a.nop()

    # Render Paddle (gradient emerald -> cyan).
    a.mov_l_load(14, 4, OFF_PADDLE_X)
    a.mov_l_lit(PADDLE_Y, 5)
    a.mov(4, 6)
    a.add_i(PADDLE_W, 6)
    a.mov_l_lit(PADDLE_Y + PADDLE_H, 7)
    a.mov_l_lit(0xFF30FFB0, 8)
    a.mov_l_lit(0xFF0078D8, 9)
    a.bsr("emit_quad_3d")
    a.nop()

    # Render Ball (bright white -> gold).
    a.mov_l_load(14, 4, OFF_BALL_X)
    a.mov_l_load(14, 5, OFF_BALL_Y)
    a.mov(4, 6)
    a.add_i(BALL_SZ, 6)
    a.mov(5, 7)
    a.add_i(BALL_SZ, 7)
    a.mov_l_lit(0xFFFFFFFF, 8)
    a.mov_l_lit(0xFFFFD840, 9)
    a.bsr("emit_quad_3d")
    a.nop()

    # Emit END_OF_LIST packet via SQ.
    a.bsr("emit_eol")
    a.nop()

    # Interlock on PVR_ID read so SQ drains before STARTRENDER.
    a.mov_l_lit(PVR_ID, 2)
    a.mov_l_load(2, 0, 0)

    # Double-buffer SOF1 based on OFF_FB_IDX.
    a.mov_l_load(14, 0, OFF_FB_IDX)
    a.cmp_eq_i(0)
    a.bt("use_fb0")
    a.mov_l_lit(FB1_BASE, 3)
    a.bra("kick_render")
    a.nop()
    a.label("use_fb0")
    a.mov_l_lit(FB0_BASE, 3)

    a.label("kick_render")
    a.mov_l_lit(PVR_FB_W_SOF1, 2)
    a.mov_l_store(3, 2, 0)
    a.mov_l_lit(PVR_STARTRENDER, 2)
    a.mov_i(1, 3)
    a.mov_l_store(3, 2, 0)

    # Advance frame_cnt.
    a.mov_l_load(14, 0, OFF_FRAME_CNT)
    a.add_i(1, 0)
    a.mov_l_store(0, 14, OFF_FRAME_CNT)

    a.ldsm_pr()
    a.rts()
    a.nop()
    a.flush_pool()

    # ================================================================
    # Helper: reset_game
    # ================================================================
    a.label("reset_game")
    a.stsm_pr()
    a.mov_i(0, 0)
    a.mov_l_store(0, 14, OFF_SCORE)
    a.mov_i(3, 0)
    a.mov_l_store(0, 14, OFF_LIVES)
    a.mov_i(1, 0)
    a.mov_l_store(0, 14, OFF_WAVE)
    a.mov_l_lit(156, 0)
    a.mov_l_store(0, 14, OFF_BALL_X)
    a.mov_l_lit(150, 0)
    a.mov_l_store(0, 14, OFF_BALL_Y)
    a.mov_i(3, 0)
    a.mov_l_store(0, 14, OFF_BALL_VX)
    a.mov_i(-3, 0)
    a.mov_l_store(0, 14, OFF_BALL_VY)
    a.mov_l_lit(133, 0)
    a.mov_l_store(0, 14, OFF_PADDLE_X)
    a.bsr("refill_bricks")
    a.nop()
    a.ldsm_pr()
    a.rts()
    a.nop()

    # ================================================================
    # Helper: refill_bricks
    # ================================================================
    a.label("refill_bricks")
    a.mov(14, 1)
    a.add_i(OFF_BRICKS, 1)
    a.mov_i(BRICK_ROWS * BRICK_COLS, 2)
    a.mov_i(1, 0)
    a.label("rf_loop")
    a.mov_l_store(0, 1, 0)
    a.add_i(4, 1)
    a.dt(2)
    a.bf("rf_loop")
    a.mov_i(BRICK_ROWS * BRICK_COLS, 0)
    a.mov_l_store(0, 14, OFF_BRICKS_LEFT)
    a.rts()
    a.nop()

    # ================================================================
    # Helper: collide_bricks
    # ================================================================
    a.label("collide_bricks")
    a.mov_l_load(14, 5, OFF_BALL_X)
    a.mov_l_load(14, 6, OFF_BALL_Y)
    a.mov_l_load(14, 7, OFF_BALL_VX)
    a.mov_l_load(14, 8, OFF_BALL_VY)
    a.mov(14, 11)
    a.add_i(OFF_BRICKS, 11)
    a.mov_i(0, 1)  # row = 0
    a.label("cb_row")
    a.mov_i(0, 2)  # col = 0
    a.label("cb_col")
    a.mov_l_load(11, 0, 0)
    a.cmp_eq_i(1)
    a.bf("cb_next")
    # Compute brick rect: bx = BRICK_X0 + col * (BRICK_W + BRICK_GAP_X), by = BRICK_Y0 + row * (BRICK_H + BRICK_GAP_Y)
    # Use shift/add loops (no MUL dependency on MACL!).
    a.mov(2, 4)
    a.add(4, 4); a.add(2, 4) # col * 3
    a.mov(2, 3)
    a.shll2(3); a.shll2(3); a.add(3, 3) # col * 32
    a.add(4, 3) # col * 35
    a.add_i(BRICK_X0, 3) # bx0 in R3
    # by0 = BRICK_Y0 + row * 15 (16 - 1)
    a.mov(1, 4)
    a.shll2(4); a.shll2(4)
    a.sub(1, 4)
    a.add_i(BRICK_Y0, 4) # by0 in R4
    # Check overlap: ball_x + BALL_SZ >= bx0 && ball_x <= bx0 + BRICK_W
    #             && ball_y + BALL_SZ >= by0 && ball_y <= by0 + BRICK_H
    a.mov(5, 0); a.add_i(BALL_SZ, 0)
    a.cmp_ge(3, 0); a.bf("cb_next")
    a.mov(3, 0); a.add_i(BRICK_W, 0)
    a.cmp_ge(5, 0); a.bf("cb_next")
    a.mov(6, 0); a.add_i(BALL_SZ, 0)
    a.cmp_ge(4, 0); a.bf("cb_next")
    a.mov(4, 0); a.add_i(BRICK_H, 0)
    a.cmp_ge(6, 0); a.bf("cb_next")
    # Hit! Clear brick, score += 10, bricks_left -= 1, ball_vy = -ball_vy, return.
    a.mov_i(0, 0)
    a.mov_l_store(0, 11, 0)
    a.mov_l_load(14, 0, OFF_SCORE)
    a.add_i(10, 0)
    a.mov_l_store(0, 14, OFF_SCORE)
    a.mov_l_load(14, 0, OFF_BRICKS_LEFT)
    a.add_i(-1, 0)
    a.mov_l_store(0, 14, OFF_BRICKS_LEFT)
    a.neg(8, 8)
    a.mov_l_store(8, 14, OFF_BALL_VY)
    a.rts()
    a.nop()

    a.label("cb_next")
    a.add_i(4, 11)
    a.add_i(1, 2)
    a.mov_i(BRICK_COLS, 0)
    a.cmp_eq(0, 2)
    a.bf("cb_col")
    a.add_i(1, 1)
    a.mov_i(BRICK_ROWS, 0)
    a.cmp_eq(0, 1)
    a.bf("cb_row")
    a.rts()
    a.nop()

    # ================================================================
    # Helper: render_bricks
    # ================================================================
    a.label("render_bricks")
    a.stsm_pr()
    a.mov(14, 11)
    a.add_i(OFF_BRICKS, 11)
    a.mov_i(0, 1)  # row = 0
    a.label("rb_row")
    a.mov_i(0, 2)  # col = 0
    a.label("rb_col")
    a.mov_l_load(11, 0, 0)
    a.cmp_eq_i(1)
    a.bf("rb_next")
    # Save row/col/ptr on stack.
    a.push(1); a.push(2); a.push(11)
    # bx0 = BRICK_X0 + col * 35
    a.mov(2, 4); a.add(4, 4); a.add(2, 4)
    a.mov(2, 3); a.shll2(3); a.shll2(3); a.add(3, 3)
    a.add(4, 3); a.add_i(BRICK_X0, 3)
    a.mov(3, 4)
    # by0 = BRICK_Y0 + row * 15
    a.mov(1, 5); a.shll2(5); a.shll2(5); a.sub(1, 5); a.add_i(BRICK_Y0, 5)
    a.mov(4, 6); a.add_i(BRICK_W, 6)
    a.mov(5, 7); a.add_i(BRICK_H, 7)
    # Lookup row color table at label "row_colors".
    a.mov_l_addr("row_colors", 0)
    a.mov(1, 3); a.shll2(3); a.add(3, 3)  # row * 8
    a.add(3, 0)
    a.mov_l_load(0, 8, 0)
    a.mov_l_load(0, 9, 4)
    a.bsr("emit_quad_3d")
    a.nop()
    a.pop(11); a.pop(2); a.pop(1)
    a.label("rb_next")
    a.add_i(4, 11)
    a.add_i(1, 2)
    a.mov_i(BRICK_COLS, 0)
    a.cmp_eq(0, 2)
    a.bf("rb_col")
    a.add_i(1, 1)
    a.mov_i(BRICK_ROWS, 0)
    a.cmp_eq(0, 1)
    a.bf("rb_row")
    a.ldsm_pr()
    a.rts()
    a.nop()

    # ================================================================
    # Helper: render_hud (lives pips + score bar inside top border)
    # ================================================================
    a.label("render_hud")
    a.stsm_pr()
    # Lives pips at y = 5..12, x = 18 + i*14
    a.mov_l_load(14, 1, OFF_LIVES)
    a.mov_i(18, 2)
    a.label("rh_life")
    a.cmp_pl(1)
    a.bf("rh_score")
    a.push(1); a.push(2)
    a.mov(2, 4)
    a.mov_i(5, 5)
    a.mov(2, 6); a.add_i(10, 6)
    a.mov_i(13, 7)
    a.mov_l_lit(0xFFFF4868, 8)
    a.mov_l_lit(0xFFC01030, 9)
    a.bsr("emit_quad_3d")
    a.nop()
    a.pop(2); a.pop(1)
    a.add_i(14, 2)
    a.add_i(-1, 1)
    a.bra("rh_life")
    a.nop()

    # Score bar at right: width = min(score / 2, 160)
    a.label("rh_score")
    a.mov_l_load(14, 1, OFF_SCORE)
    a.shlr(1)
    a.cmp_pl(1)
    a.bt("rh_bar_ok")
    a.mov_i(4, 1)  # minimum visible bar
    a.label("rh_bar_ok")
    a.mov_l_lit(160, 0)
    a.cmp_ge(1, 0)
    a.bt("rh_draw_bar")
    a.mov(0, 1)
    a.label("rh_draw_bar")
    a.mov_l_lit(RIGHT_WALL, 6)
    a.mov(6, 4)
    a.sub(1, 4)
    a.mov_i(5, 5)
    a.mov_i(13, 7)
    a.mov_l_lit(0xFFFFE840, 8)
    a.mov_l_lit(0xFFFF8800, 9)
    a.bsr("emit_quad_3d")
    a.nop()
    a.ldsm_pr()
    a.rts()
    a.nop()

    # ================================================================
    # Helper: emit_poly_hdr (SQ burst)
    # ================================================================
    a.label("emit_poly_hdr")
    a.mov(12, 10)
    a.add(13, 10)
    a.mov_l_lit(0x80840002, 0); a.mov_l_store(0, 10, 0)  # opaque poly, strip_len=4, Gouraud=1, packed color
    a.mov_l_lit(0xC0000000, 0); a.mov_l_store(0, 10, 4)  # depth=ALWAYS, cull=NONE
    a.mov_l_lit(0x20000000, 0); a.mov_l_store(0, 10, 8)
    a.mov_i(0, 0)
    a.mov_l_store(0, 10, 12)
    a.mov_l_store(0, 10, 16)
    a.mov_l_store(0, 10, 20)
    a.mov_l_store(0, 10, 24)
    a.mov_l_store(0, 10, 28)
    a.pref(10)
    a.mov_i(32, 0); a.xor_r(0, 13)
    a.rts()
    a.nop()

    # ================================================================
    # Helper: emit_eol (SQ burst)
    # ================================================================
    a.label("emit_eol")
    a.mov(12, 10)
    a.add(13, 10)
    a.mov_i(0, 0)
    for d in range(0, 32, 4):
        a.mov_l_store(0, 10, d)
    a.pref(10)
    a.mov_i(32, 0); a.xor_r(0, 13)
    a.rts()
    a.nop()

    # ================================================================
    # Helper: emit_quad_3d (R4=x0, R5=y0, R6=x1, R7=y1, R8=col_top, R9=col_bot)
    # Uses REAL SH-4 `FTRV XMTRX, FV0` on every vertex!
    # ================================================================
    a.label("emit_quad_3d")
    a.stsm_pr()
    # v0 = (x0, y0, col_top, 0xE0000000)
    a.push(4); a.push(5); a.push(6); a.push(7); a.push(8); a.push(9)
    a.mov(4, 1); a.mov(5, 2); a.mov(8, 3); a.mov_l_lit(0xE0000000, 0)
    a.bsr("emit_vtx_ftrv")
    a.nop()
    a.pop(9); a.pop(8); a.pop(7); a.pop(6); a.pop(5); a.pop(4)

    # v1 = (x1, y0, col_top, 0xE0000000)
    a.push(4); a.push(5); a.push(6); a.push(7); a.push(8); a.push(9)
    a.mov(6, 1); a.mov(5, 2); a.mov(8, 3); a.mov_l_lit(0xE0000000, 0)
    a.bsr("emit_vtx_ftrv")
    a.nop()
    a.pop(9); a.pop(8); a.pop(7); a.pop(6); a.pop(5); a.pop(4)

    # v2 = (x0, y1, col_bot, 0xE0000000)
    a.push(4); a.push(5); a.push(6); a.push(7); a.push(8); a.push(9)
    a.mov(4, 1); a.mov(7, 2); a.mov(9, 3); a.mov_l_lit(0xE0000000, 0)
    a.bsr("emit_vtx_ftrv")
    a.nop()
    a.pop(9); a.pop(8); a.pop(7); a.pop(6); a.pop(5); a.pop(4)

    # v3 = (x1, y1, col_bot, 0xF0000000 EOL)
    a.mov(6, 1); a.mov(7, 2); a.mov(9, 3); a.mov_l_lit(0xF0000000, 0)
    a.bsr("emit_vtx_ftrv")
    a.nop()
    a.ldsm_pr()
    a.rts()
    a.nop()

    # ================================================================
    # Helper: emit_vtx_ftrv (R0=cmd, R1=x_int, R2=y_int, R3=argb)
    # Runs real `FTRV XMTRX, FV0` (NEON JIT fast path on AArch64!).
    # ================================================================
    a.label("emit_vtx_ftrv")
    a.mov(12, 10)
    a.add(13, 10)
    a.lds_fpul(1); a.float_fpul(0)   # FR0 = (float)x
    a.lds_fpul(2); a.float_fpul(1)   # FR1 = (float)y
    a.fldi1(2)                       # FR2 = 1.0f (z)
    a.fldi1(3)                       # FR3 = 1.0f (w)
    a.ftrv_fv0()                     # FV0 = XMTRX * FV0 (real NEON 4x4!)
    a.mov_l_store(0, 10, 0)          # cmd (0xE0000000 / 0xF0000000)
    a.flds_fpul(0); a.sts_fpul(1); a.mov_l_store(1, 10, 4)   # x float
    a.flds_fpul(1); a.sts_fpul(1); a.mov_l_store(1, 10, 8)   # y float
    a.flds_fpul(2); a.sts_fpul(1); a.mov_l_store(1, 10, 12)  # z float
    a.mov_i(0, 1)
    a.mov_l_store(1, 10, 16)         # u = 0
    a.mov_l_store(1, 10, 20)         # v = 0
    a.mov_l_store(3, 10, 24)         # ARGB
    a.mov_l_store(1, 10, 28)         # offset color = 0
    a.pref(10)
    a.mov_i(32, 0); a.xor_r(0, 13)
    a.rts()
    a.nop()

    # Align and append row color table.
    if (a.pc() & 2) != 0:
        a.nop()
    a.label("row_colors")
    for c_top, c_bot in ROW_COLORS:
        a.words.append(c_top & 0xFFFF)
        a.words.append((c_top >> 16) & 0xFFFF)
        a.words.append(c_bot & 0xFFFF)
        a.words.append((c_bot >> 16) & 0xFFFF)

    code = a.finish()
    return code, a.labels


def emit_header(code: bytes, labels: dict[str, int], out_path: Path) -> None:
    lines = [
        "/* SPDX-License-Identifier: GPL-3.0-or-later */",
        "/* Auto-generated by gen_dc_breakout_sh4.py — do not edit by hand. */",
        "#ifndef FES_DC_BREAKOUT_SH4_H",
        "#define FES_DC_BREAKOUT_SH4_H",
        "",
        "#include <stdint.h>",
        "",
        f"#define DC_BREAKOUT_GAME_BASE     0x{GAME_BASE:08X}u",
        f"#define DC_BREAKOUT_ENTRY_PC      0x{ENTRY_PC:08X}u",
        f"#define DC_BREAKOUT_STATE_ADDR    0x{STATE_ADDR:08X}u",
        f"#define DC_BREAKOUT_MAPLE_PAD_REG 0x{MAPLE_PAD_REG:08X}u",
        f"#define DC_BREAKOUT_FB0_BASE      0x{FB0_BASE:08X}u",
        f"#define DC_BREAKOUT_FB1_BASE      0x{FB1_BASE:08X}u",
        f"#define DC_BREAKOUT_SCREEN_W      {SCREEN_W}u",
        f"#define DC_BREAKOUT_SCREEN_H      {SCREEN_H}u",
        "",
        f"#define DC_BREAKOUT_OFF_FRAME_CNT   0x{OFF_FRAME_CNT:02X}u",
        f"#define DC_BREAKOUT_OFF_SCORE       0x{OFF_SCORE:02X}u",
        f"#define DC_BREAKOUT_OFF_LIVES       0x{OFF_LIVES:02X}u",
        f"#define DC_BREAKOUT_OFF_BRICKS_LEFT 0x{OFF_BRICKS_LEFT:02X}u",
        f"#define DC_BREAKOUT_OFF_BALL_X      0x{OFF_BALL_X:02X}u",
        f"#define DC_BREAKOUT_OFF_BALL_Y      0x{OFF_BALL_Y:02X}u",
        f"#define DC_BREAKOUT_OFF_PADDLE_X    0x{OFF_PADDLE_X:02X}u",
        f"#define DC_BREAKOUT_OFF_FB_IDX      0x{OFF_FB_IDX:02X}u",
        f"#define DC_BREAKOUT_OFF_WAVE        0x{OFF_WAVE:02X}u",
        "",
        f"#define DC_BREAKOUT_CODE_SIZE {len(code)}u",
        "",
        "static const uint8_t g_dc_breakout_sh4_code[DC_BREAKOUT_CODE_SIZE] = {",
    ]
    for i in range(0, len(code), 12):
        chunk = ", ".join(f"0x{b:02X}" for b in code[i:i + 12])
        lines.append(f"    {chunk},")
    lines += [
        "};",
        "",
        "#endif /* FES_DC_BREAKOUT_SH4_H */",
        "",
    ]
    out_path.write_text("\n".join(lines), encoding="utf-8")


def main() -> int:
    code, labels = build_program()
    out_path = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).with_name("dc_breakout_sh4.h")
    emit_header(code, labels, out_path)
    print(f"Generated {out_path} ({len(code)} bytes, entry=0x{ENTRY_PC:08x}, labels={len(labels)})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
