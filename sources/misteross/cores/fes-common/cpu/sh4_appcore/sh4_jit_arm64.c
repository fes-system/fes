/* SPDX-License-Identifier: GPL-3.0-or-later */
#include "sh4_jit_arm64.h"

#include <stddef.h>

/*
 * Freestanding AArch64 basic-block JIT encoder and cache manager for the
 * Dreamcast SH-4 hybrid AppCore.
 *
 * Register convention inside compiled blocks:
 *   x19 : sh4_state_t *st (callee-saved)
 *   x20 : uint8_t *ram    (callee-saved, fast-path base)
 *   w9, w10, w11, x12     : scratch registers
 *   x29, x30              : saved frame pointer & link register
 */

#define A64_SP      31u
#define A64_ZR      31u
#define A64_LR      30u
#define A64_FP      29u
#define A64_ST      19u
#define A64_NEXT_PC 20u

#define A64_COND_EQ 0u
#define A64_COND_NE 1u
#define A64_COND_HS 2u
#define A64_COND_HI 8u
#define A64_COND_GE 10u
#define A64_COND_GT 12u

/* ------------------------------------------------------------------ */
/* AArch64 encoding primitives                                         */
/* ------------------------------------------------------------------ */

uint32_t sh4_a64_nop(void) {
    return 0xD503201Fu;
}

uint32_t sh4_a64_ret(uint32_t rn) {
    return 0xD65F0000u | ((rn & 31u) << 5);
}

uint32_t sh4_a64_movz(uint32_t sf, uint32_t rd, uint32_t imm16, uint32_t hw) {
    return ((sf & 1u) << 31) | 0x52800000u | ((hw & 3u) << 21) |
           ((imm16 & 0xFFFFu) << 5) | (rd & 31u);
}

uint32_t sh4_a64_movk(uint32_t sf, uint32_t rd, uint32_t imm16, uint32_t hw) {
    return ((sf & 1u) << 31) | 0x72800000u | ((hw & 3u) << 21) |
           ((imm16 & 0xFFFFu) << 5) | (rd & 31u);
}

uint32_t sh4_a64_add_imm(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t imm12) {
    return ((sf & 1u) << 31) | 0x11000000u |
           ((imm12 & 0xFFFu) << 10) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_sub_imm(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t imm12) {
    return ((sf & 1u) << 31) | 0x51000000u |
           ((imm12 & 0xFFFu) << 10) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_subs_imm(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t imm12) {
    return ((sf & 1u) << 31) | 0x71000000u |
           ((imm12 & 0xFFFu) << 10) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_add_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm) {
    return ((sf & 1u) << 31) | 0x0B000000u |
           ((rm & 31u) << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_sub_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm) {
    return ((sf & 1u) << 31) | 0x4B000000u |
           ((rm & 31u) << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_subs_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm) {
    return ((sf & 1u) << 31) | 0x6B000000u |
           ((rm & 31u) << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_and_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm) {
    return ((sf & 1u) << 31) | 0x0A000000u |
           ((rm & 31u) << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_orr_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm) {
    return ((sf & 1u) << 31) | 0x2A000000u |
           ((rm & 31u) << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_eor_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm) {
    return ((sf & 1u) << 31) | 0x4A000000u |
           ((rm & 31u) << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

/* 32-bit LSL via UBFM Wd, Wn, #(-shift & 31), #(31 - shift). */
uint32_t sh4_a64_lsl_imm(uint32_t rd, uint32_t rn, uint32_t shift) {
    uint32_t s = shift & 31u;
    uint32_t immr = (32u - s) & 31u;
    uint32_t imms = 31u - s;
    return 0x53000000u | (immr << 16) | (imms << 10) | ((rn & 31u) << 5) | (rd & 31u);
}

/* 32-bit LSR via UBFM Wd, Wn, #shift, #31. */
uint32_t sh4_a64_lsr_imm(uint32_t rd, uint32_t rn, uint32_t shift) {
    uint32_t s = shift & 31u;
    return 0x53007C00u | (s << 16) | ((rn & 31u) << 5) | (rd & 31u);
}

/* Unsigned scaled offset load: size_log2 = 2 (32-bit), 3 (64-bit). */
uint32_t sh4_a64_ldr_uoff(uint32_t size_log2, uint32_t rt, uint32_t rn, uint32_t byte_off) {
    uint32_t sz = size_log2 & 3u;
    uint32_t imm12 = (byte_off >> sz) & 0xFFFu;
    return (sz << 30) | 0x39400000u | (imm12 << 10) | ((rn & 31u) << 5) | (rt & 31u);
}

/* Unsigned scaled offset store: size_log2 = 2 (32-bit), 3 (64-bit). */
uint32_t sh4_a64_str_uoff(uint32_t size_log2, uint32_t rt, uint32_t rn, uint32_t byte_off) {
    uint32_t sz = size_log2 & 3u;
    uint32_t imm12 = (byte_off >> sz) & 0xFFFu;
    return (sz << 30) | 0x39000000u | (imm12 << 10) | ((rn & 31u) << 5) | (rt & 31u);
}

uint32_t sh4_a64_stp_pre(uint32_t rt1, uint32_t rt2, uint32_t rn, int32_t imm_bytes) {
    uint32_t imm7 = (uint32_t)(imm_bytes >> 3) & 0x7Fu;
    return 0xA9800000u | (imm7 << 15) | ((rt2 & 31u) << 10) | ((rn & 31u) << 5) | (rt1 & 31u);
}

uint32_t sh4_a64_ldp_post(uint32_t rt1, uint32_t rt2, uint32_t rn, int32_t imm_bytes) {
    uint32_t imm7 = (uint32_t)(imm_bytes >> 3) & 0x7Fu;
    return 0xA8C00000u | (imm7 << 15) | ((rt2 & 31u) << 10) | ((rn & 31u) << 5) | (rt1 & 31u);
}

uint32_t sh4_a64_blr(uint32_t rn) {
    return 0xD63F0000u | ((rn & 31u) << 5);
}

/* CSET Wd, cond -> CSINC Wd, WZR, WZR, invert(cond). */
uint32_t sh4_a64_cset(uint32_t rd, uint32_t cond) {
    uint32_t inv = (cond ^ 1u) & 15u;
    return 0x1A9F07E0u | (inv << 12) | (rd & 31u);
}

/* CSEL Wd, Wn, Wm, cond. */
uint32_t sh4_a64_csel(uint32_t rd, uint32_t rn, uint32_t rm, uint32_t cond) {
    return 0x1A800000u | ((rm & 31u) << 16) | ((cond & 15u) << 12) |
           ((rn & 31u) << 5) | (rd & 31u);
}

uint32_t sh4_a64_b_cond(uint32_t cond, int32_t byte_off) {
    uint32_t imm19 = (uint32_t)(byte_off >> 2) & 0x7FFFFu;
    return 0x54000000u | (imm19 << 5) | (cond & 15u);
}

/* NEON FMUL Vd.4S, Vn.4S, Vm.4S (for FIPR / FTRV vector paths). */
uint32_t sh4_a64_neon_fmul_4s(uint32_t vd, uint32_t vn, uint32_t vm) {
    return 0x6E20DC00u | ((vm & 31u) << 16) | ((vn & 31u) << 5) | (vd & 31u);
}

/* NEON FMLA Vd.4S, Vn.4S, Vm.S[idx] (4x4 matrix-vector multiply-accumulate). */
uint32_t sh4_a64_neon_fmla_4s_elem(uint32_t vd, uint32_t vn, uint32_t vm, uint32_t idx) {
    uint32_t l = idx & 1u;
    uint32_t h = (idx >> 1) & 1u;
    return 0x4F801000u | (h << 11) | ((vm & 15u) << 16) | (l << 21) |
           ((vn & 31u) << 5) | (vd & 31u);
}

/* ------------------------------------------------------------------ */
/* Emission buffer helpers                                             */
/* ------------------------------------------------------------------ */

typedef struct emit_buf {
    uint32_t *words;
    uint32_t  count;
    uint32_t  cap;
    int       overflow;
} emit_buf_t;

static void emit(emit_buf_t *b, uint32_t w) {
    if (b->count < b->cap) {
        b->words[b->count++] = w;
    } else {
        b->overflow = 1;
    }
}

static void emit_mov_u32(emit_buf_t *b, uint32_t rd, uint32_t val) {
    emit(b, sh4_a64_movz(0u, rd, val & 0xFFFFu, 0u));
    if (val >> 16) {
        emit(b, sh4_a64_movk(0u, rd, (val >> 16) & 0xFFFFu, 1u));
    }
}

static void emit_mov_u64(emit_buf_t *b, uint32_t rd, uint64_t val) {
    emit(b, sh4_a64_movz(1u, rd, (uint32_t)(val & 0xFFFFu), 0u));
    for (uint32_t hw = 1u; hw < 4u; ++hw) {
        uint32_t part = (uint32_t)((val >> (hw * 16u)) & 0xFFFFu);
        if (part != 0u) {
            emit(b, sh4_a64_movk(1u, rd, part, hw));
        }
    }
}

static inline uint32_t off_r(uint32_t idx) {
    return (uint32_t)offsetof(sh4_state_t, r) + idx * 4u;
}

static inline uint32_t off_fr(uint32_t idx) {
    return (uint32_t)offsetof(sh4_state_t, fr) + idx * 4u;
}

static inline uint32_t off_xf(uint32_t idx) {
    return (uint32_t)offsetof(sh4_state_t, xf) + idx * 4u;
}

static void emit_set_t(emit_buf_t *b, uint32_t cond) {
    /* w9 = cset(cond); w10 = st->sr & ~1; st->sr = w10 | w9 */
    emit(b, sh4_a64_cset(9u, cond));
    emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
    emit(b, sh4_a64_lsr_imm(10u, 10u, 1u));
    emit(b, sh4_a64_lsl_imm(10u, 10u, 1u));
    emit(b, sh4_a64_orr_reg(0u, 10u, 10u, 9u));
    emit(b, sh4_a64_str_uoff(2u, 10u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
}

#if defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
_Static_assert((offsetof(sh4_state_t, fr) & 15u) == 0u,
               "sh4_state_t.fr must be 16-byte aligned for NEON Q-loads/stores");
_Static_assert((offsetof(sh4_state_t, xf) & 15u) == 0u,
               "sh4_state_t.xf must be 16-byte aligned for NEON Q-loads/stores");
#endif

/* Emit NEON 4x4 matrix * 4-vector multiply (SH-4 FTRV XMTRX, FVn). */
static void emit_neon_ftrv(emit_buf_t *b, uint32_t vn) {
    /* Load XMTRX columns (v0..v3) and FVn (v4) via LDR Q (128-bit). */
    uint32_t xf_off = off_xf(0u);
    uint32_t fv_off = off_fr(vn & 0xCu);
    for (uint32_t col = 0u; col < 4u; ++col) {
        uint32_t imm12 = ((xf_off + col * 16u) >> 4) & 0xFFFu;
        emit(b, 0x3DC00000u | (imm12 << 10) | (A64_ST << 5) | col); /* LDR Qcol, [x19, #off] */
    }
    emit(b, 0x3DC00000u | (((fv_off >> 4) & 0xFFFu) << 10) | (A64_ST << 5) | 4u); /* LDR Q4 */
    /* v5 = col0 * v4.s[0] ; v5 += col1 * v4.s[1] + col2 * v4.s[2] + col3 * v4.s[3] */
    emit(b, 0x4F809000u | (4u << 16) | (0u << 5) | 5u); /* FMUL V5.4S, V0.4S, V4.S[0] */
    emit(b, sh4_a64_neon_fmla_4s_elem(5u, 1u, 4u, 1u));
    emit(b, sh4_a64_neon_fmla_4s_elem(5u, 2u, 4u, 2u));
    emit(b, sh4_a64_neon_fmla_4s_elem(5u, 3u, 4u, 3u));
    emit(b, 0x3D800000u | (((fv_off >> 4) & 0xFFFu) << 10) | (A64_ST << 5) | 5u); /* STR Q5 */
}

/* C helper trampolines called from compiled blocks for cold RAM-miss MMIO. */
static uint32_t jit_helper_read8s(sh4_state_t *st, uint32_t addr) {
    return (uint32_t)(int32_t)(int8_t)sh4_read8(st, addr);
}

static uint32_t jit_helper_read32(sh4_state_t *st, uint32_t addr) {
    return sh4_read32(st, addr);
}

static uint32_t jit_helper_read16s(sh4_state_t *st, uint32_t addr) {
    return (uint32_t)(int32_t)(int16_t)sh4_read16(st, addr);
}

static void jit_helper_write8(sh4_state_t *st, uint32_t addr, uint32_t val) {
    sh4_write8(st, addr, val);
}

static void jit_helper_write16(sh4_state_t *st, uint32_t addr, uint32_t val) {
    sh4_write16(st, addr, val);
}

static void jit_helper_write32(sh4_state_t *st, uint32_t addr, uint32_t val) {
    sh4_write32(st, addr, val);
}

static void jit_helper_pref(sh4_state_t *st, uint32_t addr) {
    sh4_pref(st, addr);
}

static inline void emit_call_read(emit_buf_t *b, uint32_t sz, uint32_t addr_reg, uint32_t dst_sh4_reg) {
    uint64_t fn = (sz == 1u) ? (uint64_t)(uintptr_t)&jit_helper_read8s :
                  (sz == 2u) ? (uint64_t)(uintptr_t)&jit_helper_read16s :
                               (uint64_t)(uintptr_t)&jit_helper_read32;
    emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
    if (addr_reg != 1u) {
        emit(b, 0x2A0003E0u | (addr_reg << 16) | 1u); /* MOV W1, Waddr */
    }
    emit_mov_u64(b, 12u, fn);
    emit(b, sh4_a64_blr(12u));
    emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, off_r(dst_sh4_reg)));
}

static inline void emit_call_write(emit_buf_t *b, uint32_t sz, uint32_t addr_reg, uint32_t val_reg) {
    uint64_t fn = (sz == 1u) ? (uint64_t)(uintptr_t)&jit_helper_write8 :
                  (sz == 2u) ? (uint64_t)(uintptr_t)&jit_helper_write16 :
                               (uint64_t)(uintptr_t)&jit_helper_write32;
    emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
    if (addr_reg != 1u) {
        emit(b, 0x2A0003E0u | (addr_reg << 16) | 1u); /* MOV W1, Waddr */
    }
    if (val_reg != 2u) {
        emit(b, 0x2A0003E0u | (val_reg << 16) | 2u); /* MOV W2, Wval */
    }
    emit_mov_u64(b, 12u, fn);
    emit(b, sh4_a64_blr(12u));
}

static inline uint32_t sh4_a64_ldr_s_uoff(uint32_t st, uint32_t rn, uint32_t byte_off) {
    return 0xBD400000u | (((byte_off >> 2) & 0xFFFu) << 10) | ((rn & 31u) << 5) | (st & 31u);
}

static inline uint32_t sh4_a64_str_s_uoff(uint32_t st, uint32_t rn, uint32_t byte_off) {
    return 0xBD000000u | (((byte_off >> 2) & 0xFFFu) << 10) | ((rn & 31u) << 5) | (st & 31u);
}

/* ------------------------------------------------------------------ */
/* Basic-block compiler                                                */
/* ------------------------------------------------------------------ */

static int emit_one_sh4_insn(emit_buf_t *b, const sh4_state_t *st, uint32_t pc, uint16_t op, int *is_end) {
    uint32_t hi = (op >> 12) & 0xFu;
    uint32_t n  = (op >> 8) & 0xFu;
    uint32_t m  = (op >> 4) & 0xFu;
    uint32_t lo = op & 0xFu;

    *is_end = 0;

    if (op == 0x0009u) { /* NOP */
        emit(b, sh4_a64_nop());
        return 1;
    }
    if (op == 0x0008u) { /* CLRT */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
        emit(b, sh4_a64_lsr_imm(9u, 9u, 1u));
        emit(b, sh4_a64_lsl_imm(9u, 9u, 1u));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
        return 1;
    }
    if (op == 0x0018u) { /* SETT */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
        emit_mov_u32(b, 10u, 1u);
        emit(b, sh4_a64_orr_reg(0u, 9u, 9u, 10u));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
        return 1;
    }
    if (hi == 0x0u && m == 0x2u && lo == 0x9u) { /* MOVT Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
        emit(b, 0x12000129u); /* AND W9, W9, #1 */
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0xDu) { /* MOV.L @(disp*4, PC), Rn */
        uint32_t addr = (pc & ~3u) + 4u + ((uint32_t)(op & 0xFFu) << 2);
        emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
        emit_mov_u32(b, 1u, addr);
        emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_read32);
        emit(b, sh4_a64_blr(12u));
        emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x9u) { /* MOV.W @(disp*2, PC), Rn */
        uint32_t addr = pc + 4u + ((uint32_t)(op & 0xFFu) << 1);
        emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
        emit_mov_u32(b, 1u, addr);
        emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_read16s);
        emit(b, sh4_a64_blr(12u));
        emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x6u && (lo == 0x7u || lo == 0xBu || lo >= 0xCu)) { /* NOT / NEG / EXTU / EXTS */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(m)));
        if (lo == 0x7u)      emit(b, 0x2A2003E0u | (9u << 16) | 9u); /* ORN W9, WZR, W9 */
        else if (lo == 0xBu) emit(b, sh4_a64_sub_reg(0u, 9u, A64_ZR, 9u));
        else if (lo == 0xCu) emit(b, 0x53001C00u | (9u << 5) | 9u); /* UXTB */
        else if (lo == 0xDu) emit(b, 0x53003C00u | (9u << 5) | 9u); /* UXTH */
        else if (lo == 0xEu) emit(b, 0x13001C00u | (9u << 5) | 9u); /* SXTB */
        else                 emit(b, 0x13003C00u | (9u << 5) | 9u); /* SXTH */
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0xEu) { /* MOV #imm, Rn */
        uint32_t imm = (uint32_t)(int32_t)(int8_t)(op & 0xFFu);
        emit_mov_u32(b, 9u, imm);
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x7u) { /* ADD #imm, Rn */
        int32_t imm = (int32_t)(int8_t)(op & 0xFFu);
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        if (imm >= 0) {
            emit(b, sh4_a64_add_imm(0u, 9u, 9u, (uint32_t)imm));
        } else {
            emit(b, sh4_a64_sub_imm(0u, 9u, 9u, (uint32_t)(-imm)));
        }
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x6u && lo == 0x3u) { /* MOV Rm, Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(m)));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x3u && (lo == 0xCu || lo == 0x8u)) { /* ADD / SUB Rm, Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
        emit(b, lo == 0xCu ? sh4_a64_add_reg(0u, 9u, 9u, 10u)
                           : sh4_a64_sub_reg(0u, 9u, 9u, 10u));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x2u && (lo == 0x9u || lo == 0xAu || lo == 0xBu)) { /* AND / XOR / OR */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
        if (lo == 0x9u) emit(b, sh4_a64_and_reg(0u, 9u, 9u, 10u));
        else if (lo == 0xAu) emit(b, sh4_a64_eor_reg(0u, 9u, 9u, 10u));
        else emit(b, sh4_a64_orr_reg(0u, 9u, 9u, 10u));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x3u && (lo == 0x0u || lo == 0x2u || lo == 0x3u || lo == 0x6u || lo == 0x7u)) {
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
        emit(b, sh4_a64_subs_reg(0u, A64_ZR, 9u, 10u));
        uint32_t cond = (lo == 0x0u) ? A64_COND_EQ :
                        (lo == 0x2u) ? A64_COND_HS :
                        (lo == 0x3u) ? A64_COND_GE :
                        (lo == 0x6u) ? A64_COND_HI : A64_COND_GT;
        emit_set_t(b, cond);
        return 1;
    }
    if (hi == 0x4u) {
        uint32_t sub = op & 0xFFu;
        if (sub == 0x08u || sub == 0x18u || sub == 0x28u) { /* SHLL2/8/16 */
            uint32_t sh = (sub == 0x08u) ? 2u : (sub == 0x18u) ? 8u : 16u;
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
            emit(b, sh4_a64_lsl_imm(9u, 9u, sh));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
            return 1;
        }
        if (sub == 0x09u || sub == 0x19u || sub == 0x29u) { /* SHLR2/8/16 */
            uint32_t sh = (sub == 0x09u) ? 2u : (sub == 0x19u) ? 8u : 16u;
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
            emit(b, sh4_a64_lsr_imm(9u, 9u, sh));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
            return 1;
        }
        if (sub == 0x10u) { /* DT Rn */
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
            emit(b, sh4_a64_subs_imm(0u, 9u, 9u, 1u));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
            emit_set_t(b, A64_COND_EQ);
            return 1;
        }
        if (sub == 0x15u || sub == 0x11u) { /* CMP/PL / CMP/PZ */
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
            emit(b, sh4_a64_subs_reg(0u, A64_ZR, 9u, A64_ZR));
            emit_set_t(b, (sub == 0x15u) ? A64_COND_GT : A64_COND_GE);
            return 1;
        }
        if (sub == 0x00u || sub == 0x20u || sub == 0x01u || sub == 0x21u) { /* SHLL/SHAL/SHLR/SHAR */
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
            if (sub == 0x00u || sub == 0x20u) {
                emit(b, sh4_a64_lsr_imm(10u, 9u, 31u));
                emit(b, sh4_a64_lsl_imm(9u, 9u, 1u));
            } else if (sub == 0x01u) {
                emit(b, 0x1200012Au); /* AND W10, W9, #1 */
                emit(b, sh4_a64_lsr_imm(9u, 9u, 1u));
            } else {
                emit(b, 0x1200012Au); /* AND W10, W9, #1 */
                emit(b, 0x13017C00u | (9u << 5) | 9u); /* ASR W9, W9, #1 */
            }
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
            emit(b, sh4_a64_lsr_imm(9u, 9u, 1u));
            emit(b, sh4_a64_lsl_imm(9u, 9u, 1u));
            emit(b, sh4_a64_orr_reg(0u, 9u, 9u, 10u));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
            return 1;
        }
    }
    if (hi == 0x8u && n == 0x8u) { /* CMP/EQ #imm, R0 */
        uint32_t imm = (uint32_t)(int32_t)(int8_t)(op & 0xFFu);
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(0u)));
        emit_mov_u32(b, 10u, imm);
        emit(b, sh4_a64_subs_reg(0u, A64_ZR, 9u, 10u));
        emit_set_t(b, A64_COND_EQ);
        return 1;
    }
    if (hi == 0x5u) { /* MOV.L @(disp*4, Rm), Rn -> helper call for exact RAM/MMIO/SQ */
        emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(m)));
        if (lo != 0u) {
            emit(b, sh4_a64_add_imm(0u, 1u, 1u, lo << 2));
        }
        emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_read32);
        emit(b, sh4_a64_blr(12u));
        emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x1u) { /* MOV.L Rm, @(disp*4, Rn) -> helper call for exact RAM/MMIO/SQ/SMC */
        emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
        if (lo != 0u) {
            emit(b, sh4_a64_add_imm(0u, 1u, 1u, lo << 2));
        }
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_r(m)));
        emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_write32);
        emit(b, sh4_a64_blr(12u));
        return 1;
    }
    if (hi == 0x2u && (lo == 0x0u || lo == 0x1u || lo == 0x2u)) { /* MOV.B/W/L Rm, @Rn */
        uint32_t sz = (lo == 0x0u) ? 1u : (lo == 0x1u) ? 2u : 4u;
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_r(m)));
        emit_call_write(b, sz, 1u, 2u);
        return 1;
    }
    if (hi == 0x2u && (lo == 0x4u || lo == 0x5u || lo == 0x6u)) { /* MOV.B/W/L Rm, @-Rn */
        uint32_t sz = (lo == 0x4u) ? 1u : (lo == 0x5u) ? 2u : 4u;
        /* Load Rm BEFORE decrementing Rn so MOV Rm, @-Rm stores original value. */
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_r(m)));
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
        emit(b, sh4_a64_sub_imm(0u, 1u, 1u, sz));
        emit(b, sh4_a64_str_uoff(2u, 1u, A64_ST, off_r(n)));
        emit_call_write(b, sz, 1u, 2u);
        return 1;
    }
    if (hi == 0x2u && lo == 0x8u) { /* TST Rm, Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
        emit(b, sh4_a64_and_reg(0u, 9u, 9u, 10u));
        emit(b, sh4_a64_subs_imm(0u, A64_ZR, 9u, 0u));
        emit_set_t(b, A64_COND_EQ);
        return 1;
    }
    if (hi == 0x2u && lo == 0xDu) { /* XTRCT Rm, Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
        emit(b, sh4_a64_lsr_imm(9u, 9u, 16u));
        emit(b, sh4_a64_lsl_imm(10u, 10u, 16u));
        emit(b, sh4_a64_orr_reg(0u, 9u, 9u, 10u));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x6u && (lo == 0x0u || lo == 0x1u || lo == 0x2u)) { /* MOV.B/W/L @Rm, Rn */
        uint32_t sz = (lo == 0x0u) ? 1u : (lo == 0x1u) ? 2u : 4u;
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(m)));
        emit_call_read(b, sz, 1u, n);
        return 1;
    }
    if (hi == 0x6u && (lo == 0x4u || lo == 0x5u || lo == 0x6u)) { /* MOV.B/W/L @Rm+, Rn */
        uint32_t sz = (lo == 0x4u) ? 1u : (lo == 0x5u) ? 2u : 4u;
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(m)));
        emit_call_read(b, sz, 1u, n);
        if (m != n) {
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(m)));
            emit(b, sh4_a64_add_imm(0u, 9u, 9u, sz));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(m)));
        }
        return 1;
    }
    if (hi == 0x6u && lo == 0x8u) { /* SWAP.B Rm, Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(m)));
        emit(b, sh4_a64_lsr_imm(10u, 9u, 16u));
        emit(b, sh4_a64_lsl_imm(10u, 10u, 16u)); /* upper 16 bits */
        emit(b, 0x12001D2Bu); /* AND W11, W9, #0xFF */
        emit(b, sh4_a64_lsl_imm(11u, 11u, 8u));
        emit(b, sh4_a64_orr_reg(0u, 10u, 10u, 11u));
        emit(b, sh4_a64_lsr_imm(9u, 9u, 8u));
        emit(b, 0x12001D29u); /* AND W9, W9, #0xFF */
        emit(b, sh4_a64_orr_reg(0u, 10u, 10u, 9u));
        emit(b, sh4_a64_str_uoff(2u, 10u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x6u && lo == 0x9u) { /* SWAP.W Rm, Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(m)));
        emit(b, 0x13894129u); /* EXTR W9, W9, W9, #16 (ROR #16) */
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x0u && (lo == 0x4u || lo == 0x5u || lo == 0x6u)) { /* MOV.B/W/L Rm, @(R0, Rn) */
        uint32_t sz = (lo == 0x4u) ? 1u : (lo == 0x5u) ? 2u : 4u;
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(0u)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(n)));
        emit(b, sh4_a64_add_reg(0u, 1u, 9u, 10u));
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_r(m)));
        emit_call_write(b, sz, 1u, 2u);
        return 1;
    }
    if (hi == 0x0u && (lo == 0xCu || lo == 0xDu || lo == 0xEu)) { /* MOV.B/W/L @(R0, Rm), Rn */
        uint32_t sz = (lo == 0xCu) ? 1u : (lo == 0xDu) ? 2u : 4u;
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(0u)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
        emit(b, sh4_a64_add_reg(0u, 1u, 9u, 10u));
        emit_call_read(b, sz, 1u, n);
        return 1;
    }
    if (hi == 0x0u && m == 0x8u && lo == 0x3u) { /* PREF @Rn */
        emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
        emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_pref);
        emit(b, sh4_a64_blr(12u));
        return 1;
    }
    if (hi == 0x0u && lo == 0xAu && (m == 0x2u || m == 0x5u)) { /* STS PR/FPUL, Rn */
        uint32_t field = (m == 0x2u) ? (uint32_t)offsetof(sh4_state_t, pr)
                                     : (uint32_t)offsetof(sh4_state_t, fpul);
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, field));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x4u && ((op & 0xFFu) == 0x2Au || (op & 0xFFu) == 0x5Au)) { /* LDS Rn, PR/FPUL */
        uint32_t field = ((op & 0xFFu) == 0x2Au) ? (uint32_t)offsetof(sh4_state_t, pr)
                                                 : (uint32_t)offsetof(sh4_state_t, fpul);
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, field));
        return 1;
    }
    if (hi == 0x4u && (op & 0xFFu) == 0x22u) { /* STS.L PR, @-Rn */
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
        emit(b, sh4_a64_sub_imm(0u, 1u, 1u, 4u));
        emit(b, sh4_a64_str_uoff(2u, 1u, A64_ST, off_r(n)));
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, (uint32_t)offsetof(sh4_state_t, pr)));
        emit_call_write(b, 4u, 1u, 2u);
        return 1;
    }
    if (hi == 0x4u && (op & 0xFFu) == 0x26u) { /* LDS.L @Rn+, PR */
        emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
        emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_read32);
        emit(b, sh4_a64_blr(12u));
        emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, (uint32_t)offsetof(sh4_state_t, pr)));
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(n)));
        emit(b, sh4_a64_add_imm(0u, 9u, 9u, 4u));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(n)));
        return 1;
    }
    if (hi == 0x8u && (n == 0x0u || n == 0x1u)) { /* MOV.B/W R0, @(disp, Rm) */
        uint32_t sz = (n == 0x0u) ? 1u : 2u;
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(m)));
        if (lo != 0u) {
            emit(b, sh4_a64_add_imm(0u, 1u, 1u, lo * sz));
        }
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_r(0u)));
        emit_call_write(b, sz, 1u, 2u);
        return 1;
    }
    if (hi == 0x8u && (n == 0x4u || n == 0x5u)) { /* MOV.B/W @(disp, Rm), R0 */
        uint32_t sz = (n == 0x4u) ? 1u : 2u;
        emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(m)));
        if (lo != 0u) {
            emit(b, sh4_a64_add_imm(0u, 1u, 1u, lo * sz));
        }
        emit_call_read(b, sz, 1u, 0u);
        return 1;
    }
    if (hi == 0xCu && n == 0x7u) { /* MOVA @(disp*4, PC), R0 */
        uint32_t addr = ((pc + 4u) & 0xFFFFFFFCu) + ((uint32_t)(op & 0xFFu) << 2);
        emit_mov_u32(b, 9u, addr);
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(0u)));
        return 1;
    }
    if (hi == 0xCu && (n == 0x8u || n == 0x9u || n == 0xAu || n == 0xBu)) { /* TST/AND/XOR/OR #imm, R0 */
        uint32_t imm = op & 0xFFu;
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(0u)));
        emit_mov_u32(b, 10u, imm);
        if (n == 0x8u) {
            emit(b, sh4_a64_and_reg(0u, 9u, 9u, 10u));
            emit(b, sh4_a64_subs_imm(0u, A64_ZR, 9u, 0u));
            emit_set_t(b, A64_COND_EQ);
        } else {
            if (n == 0x9u)      emit(b, sh4_a64_and_reg(0u, 9u, 9u, 10u));
            else if (n == 0xAu) emit(b, sh4_a64_eor_reg(0u, 9u, 9u, 10u));
            else                emit(b, sh4_a64_orr_reg(0u, 9u, 9u, 10u));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(0u)));
        }
        return 1;
    }
    if (hi == 0xFu && lo == 0xDu && (m == 0x0u || m == 0x1u || m == 0x8u || m == 0x9u) &&
        !(st->sr & SH4_SR_FD)) { /* FSTS / FLDS / FLDI0 / FLDI1 */
        if (m == 0x0u) {
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, fpul)));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_fr(n)));
        } else if (m == 0x1u) {
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_fr(n)));
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, fpul)));
        } else {
            emit_mov_u32(b, 9u, (m == 0x8u) ? 0u : 0x3F800000u);
            emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_fr(n)));
        }
        return 1;
    }
    if (hi == 0xFu && lo == 0xEu && !(st->sr & SH4_SR_FD) && !(st->fpscr & SH4_FPSCR_PR)) { /* FMAC FR0, FRm, FRn */
        emit(b, sh4_a64_ldr_s_uoff(0u, A64_ST, off_fr(0u)));
        emit(b, sh4_a64_ldr_s_uoff(1u, A64_ST, off_fr(m)));
        emit(b, sh4_a64_ldr_s_uoff(2u, A64_ST, off_fr(n)));
        emit(b, 0x1F010802u); /* FMADD S2, S0, S1, S2 */
        emit(b, sh4_a64_str_s_uoff(2u, A64_ST, off_fr(n)));
        return 1;
    }
    if (hi == 0xFu && (lo == 0x6u || lo == 0x7u || lo == 0x8u || lo == 0x9u || lo == 0xAu || lo == 0xBu) &&
        !(st->sr & SH4_SR_FD) && !(st->fpscr & SH4_FPSCR_SZ)) {
        /* Single-precision FMOV.S memory ops */
        if (lo == 0x8u || lo == 0x9u) {
            emit(b, 0xAA0003E0u | (A64_ST << 16)); /* MOV X0, X19 */
            emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(m)));
            emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_read32);
            emit(b, sh4_a64_blr(12u));
            emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, off_fr(n)));
            if (lo == 0x9u) {
                emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(m)));
                emit(b, sh4_a64_add_imm(0u, 9u, 9u, 4u));
                emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_r(m)));
            }
            return 1;
        }
        if (lo == 0x6u) {
            emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(0u)));
            emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(m)));
            emit(b, sh4_a64_add_reg(0u, 1u, 9u, 10u));
            emit(b, 0xAA0003E0u | (A64_ST << 16));
            emit_mov_u64(b, 12u, (uint64_t)(uintptr_t)&jit_helper_read32);
            emit(b, sh4_a64_blr(12u));
            emit(b, sh4_a64_str_uoff(2u, 0u, A64_ST, off_fr(n)));
            return 1;
        }
        if (lo == 0xAu || lo == 0xBu) {
            emit(b, sh4_a64_ldr_uoff(2u, 1u, A64_ST, off_r(n)));
            if (lo == 0xBu) {
                emit(b, sh4_a64_sub_imm(0u, 1u, 1u, 4u));
                emit(b, sh4_a64_str_uoff(2u, 1u, A64_ST, off_r(n)));
            }
            emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_fr(m)));
            emit_call_write(b, 4u, 1u, 2u);
            return 1;
        }
        /* lo == 0x7u: FMOV.S FRm, @(R0, Rn) */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_r(0u)));
        emit(b, sh4_a64_ldr_uoff(2u, 10u, A64_ST, off_r(n)));
        emit(b, sh4_a64_add_reg(0u, 1u, 9u, 10u));
        emit(b, sh4_a64_ldr_uoff(2u, 2u, A64_ST, off_fr(m)));
        emit_call_write(b, 4u, 1u, 2u);
        return 1;
    }
    if (hi == 0xFu && lo == 0xCu && !(st->sr & SH4_SR_FD) && !(st->fpscr & SH4_FPSCR_SZ)) {
        /* Single-precision FMOV FRm, FRn */
        emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, off_fr(m)));
        emit(b, sh4_a64_str_uoff(2u, 9u, A64_ST, off_fr(n)));
        return 1;
    }
    if (hi == 0xFu && (lo == 0x0u || lo == 0x1u || lo == 0x2u) &&
        !(st->sr & SH4_SR_FD) && !(st->fpscr & SH4_FPSCR_PR)) {
        /* Single-precision FADD / FSUB / FMUL FRm, FRn */
        emit(b, sh4_a64_ldr_s_uoff(0u, A64_ST, off_fr(n)));
        emit(b, sh4_a64_ldr_s_uoff(1u, A64_ST, off_fr(m)));
        if (lo == 0x0u)      emit(b, 0x1E212800u); /* FADD S0, S0, S1 */
        else if (lo == 0x1u) emit(b, 0x1E213800u); /* FSUB S0, S0, S1 */
        else                 emit(b, 0x1E210800u); /* FMUL S0, S0, S1 */
        emit(b, sh4_a64_str_s_uoff(0u, A64_ST, off_fr(n)));
        return 1;
    }
    if (hi == 0xFu && lo == 0xDu && m == 0xFu && (n & 3u) == 0x1u && !(st->sr & SH4_SR_FD)) {
        /* FTRV XMTRX, FVn -> native NEON 4x4 matrix * 4-vector. */
        emit_neon_ftrv(b, n);
        return 1;
    }
    return 0;
}

static void emit_branch_t_select(emit_buf_t *b, uint32_t taken_pc, uint32_t fall_pc, uint32_t cond) {
    emit(b, sh4_a64_ldr_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, sr)));
    emit(b, 0x12000129u); /* AND W9, W9, #1 */
    emit(b, sh4_a64_subs_imm(0u, A64_ZR, 9u, 0u));
    emit_mov_u32(b, 10u, taken_pc);
    emit_mov_u32(b, 11u, fall_pc);
    emit(b, sh4_a64_csel(A64_NEXT_PC, 10u, 11u, cond));
}

static int is_pc_rel_delay_slot(uint16_t slot_op) {
    uint32_t shi = slot_op >> 12;
    return (shi == 0x9u || shi == 0xDu || (slot_op >> 8) == 0xC7u);
}

uint32_t sh4_jit_compile_words(const sh4_state_t *st,
                               uint32_t start_pc,
                               uint32_t *out_buf,
                               uint32_t max_words,
                               uint32_t *out_insns) {
    if (!st || !out_buf || max_words < 16u) {
        if (out_insns) *out_insns = 0u;
        return 0u;
    }

    emit_buf_t b = { out_buf, 0u, max_words, 0 };

    /* Prologue: STP x29, x30, [sp, #-32]!; STP x19, x20, [sp, #16]; MOV x19, x0 */
    emit(&b, sh4_a64_stp_pre(A64_FP, A64_LR, A64_SP, -32));
    emit(&b, 0xA9010000u | (A64_NEXT_PC << 10) | (A64_SP << 5) | A64_ST); /* STP x19, x20, [sp, #16] */
    emit(&b, 0xAA0003E0u | (0u << 16) | A64_ST); /* MOV x19, x0 */

    uint32_t pc = start_pc;
    uint32_t compiled = 0u;
    uint32_t body_start = b.count;
    int has_branch_pc = 0;
    while (compiled < SH4_JIT_MAX_BLOCK_INSNS && (b.cap - b.count) >= 48u) {
        /* Stop at 4 KiB page boundaries so every block tracks exactly one RAM page. */
        if (compiled > 0u && (pc & 0xFFFu) == 0u) {
            break;
        }
        uint16_t op = (uint16_t)sh4_read16((sh4_state_t *)st, pc);
        int is_end = 0;
        if (!emit_one_sh4_insn(&b, st, pc, op, &is_end)) {
            uint32_t hi = op >> 12;
            uint32_t top8 = op & 0xFF00u;
            /* Non-delayed conditional branches: BT (0x89xx) / BF (0x8Bxx). */
            if ((top8 == 0x8900u || top8 == 0x8B00u) && (b.cap - b.count) >= 24u) {
                int32_t d = (int32_t)(int8_t)(op & 0xFFu) << 1;
                uint32_t taken_pc = pc + 4u + (uint32_t)d;
                uint32_t cond = (top8 == 0x8900u) ? A64_COND_NE : A64_COND_EQ;
                emit_branch_t_select(&b, taken_pc, pc + 2u, cond);
                compiled += 1u;
                pc += 2u;
                has_branch_pc = 1;
                break;
            }
            /* Delayed branches: BRA, BSR, RTS, JMP @Rn, JSR @Rn, BT/S, BF/S. */
            int is_delayed = (hi == 0xAu || hi == 0xBu || op == 0x000Bu ||
                              (op & 0xF0FFu) == 0x402Bu || (op & 0xF0FFu) == 0x400Bu ||
                              top8 == 0x8D00u || top8 == 0x8F00u);
            if (is_delayed && (compiled + 2u) <= SH4_JIT_MAX_BLOCK_INSNS &&
                (b.cap - b.count) >= 64u && ((pc + 2u) & 0xFFFu) != 0u) {
                uint16_t slot_op = (uint16_t)sh4_read16((sh4_state_t *)st, pc + 2u);
                if (!is_pc_rel_delay_slot(slot_op)) {
                    uint32_t saved_cnt = b.count;
                    if (hi == 0xAu) { /* BRA disp12 */
                        int32_t d = (int32_t)((uint32_t)(op & 0xFFFu) << 20) >> 19;
                        emit_mov_u32(&b, A64_NEXT_PC, pc + 4u + (uint32_t)d);
                    } else if (hi == 0xBu) { /* BSR disp12 */
                        int32_t d = (int32_t)((uint32_t)(op & 0xFFFu) << 20) >> 19;
                        emit_mov_u32(&b, 9u, pc + 4u);
                        emit(&b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, pr)));
                        emit_mov_u32(&b, A64_NEXT_PC, pc + 4u + (uint32_t)d);
                    } else if (op == 0x000Bu) { /* RTS */
                        emit(&b, sh4_a64_ldr_uoff(2u, A64_NEXT_PC, A64_ST, (uint32_t)offsetof(sh4_state_t, pr)));
                    } else if ((op & 0xF0FFu) == 0x402Bu) { /* JMP @Rn */
                        emit(&b, sh4_a64_ldr_uoff(2u, A64_NEXT_PC, A64_ST, off_r((op >> 8) & 0xFu)));
                    } else if ((op & 0xF0FFu) == 0x400Bu) { /* JSR @Rn */
                        emit(&b, sh4_a64_ldr_uoff(2u, A64_NEXT_PC, A64_ST, off_r((op >> 8) & 0xFu)));
                        emit_mov_u32(&b, 9u, pc + 4u);
                        emit(&b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, pr)));
                    } else { /* BT/S (0x8Dxx) / BF/S (0x8Fxx) */
                        int32_t d = (int32_t)(int8_t)(op & 0xFFu) << 1;
                        uint32_t taken_pc = pc + 4u + (uint32_t)d;
                        uint32_t cond = (top8 == 0x8D00u) ? A64_COND_NE : A64_COND_EQ;
                        emit_branch_t_select(&b, taken_pc, pc + 4u, cond);
                    }
                    int slot_end = 0;
                    if (emit_one_sh4_insn(&b, st, pc + 2u, slot_op, &slot_end) &&
                        slot_end == 0 && !b.overflow) {
                        compiled += 2u;
                        pc += 4u;
                        has_branch_pc = 1;
                        break;
                    }
                    b.count = saved_cnt;
                    b.overflow = 0;
                }
            }
            break;
        }
        compiled++;
        pc += 2u;
        if (is_end) {
            break;
        }
    }

    if (compiled == 0u || b.overflow || b.count == body_start) {
        if (out_insns) *out_insns = 0u;
        return 0u;
    }

    /* Epilogue: advance st->pc and st->cycles, restore callee-saved regs, RET. */
    if (has_branch_pc) {
        emit(&b, sh4_a64_str_uoff(2u, A64_NEXT_PC, A64_ST, (uint32_t)offsetof(sh4_state_t, pc)));
    } else {
        emit_mov_u32(&b, 9u, pc);
        emit(&b, sh4_a64_str_uoff(2u, 9u, A64_ST, (uint32_t)offsetof(sh4_state_t, pc)));
    }
    emit(&b, sh4_a64_ldr_uoff(3u, 10u, A64_ST, (uint32_t)offsetof(sh4_state_t, cycles)));
    emit(&b, sh4_a64_add_imm(1u, 10u, 10u, compiled));
    emit(&b, sh4_a64_str_uoff(3u, 10u, A64_ST, (uint32_t)offsetof(sh4_state_t, cycles)));
    emit(&b, 0xA9410000u | (A64_NEXT_PC << 10) | (A64_SP << 5) | A64_ST); /* LDP x19, x20, [sp, #16] */
    emit(&b, sh4_a64_ldp_post(A64_FP, A64_LR, A64_SP, 32));
    emit(&b, sh4_a64_ret(A64_LR));

    if (b.overflow) {
        if (out_insns) *out_insns = 0u;
        return 0u;
    }
    if (out_insns) {
        *out_insns = compiled;
    }
    return b.count;
}

/* ------------------------------------------------------------------ */
/* Block cache & execution                                             */
/* ------------------------------------------------------------------ */

static uint32_t sh4_jit_mode_key(const sh4_state_t *st) {
    return ((st->sr & (SH4_SR_FD | SH4_SR_RB)) |
            (st->fpscr & (SH4_FPSCR_PR | SH4_FPSCR_SZ | SH4_FPSCR_FR)));
}

static uint32_t sh4_jit_set_index(uint32_t pc) {
    uint32_t p29 = pc & 0x1FFFFFFFu;
    return ((p29 >> 1) ^ (p29 >> 14)) & SH4_JIT_SET_MASK;
}

static uint32_t sh4_jit_ram_off(const sh4_state_t *st, uint32_t pc) {
    uint32_t phys = sh4_virt_to_phys(pc);
    if (phys >= SH4_RAM_BASE && phys < SH4_RAM_BASE + st->ram_size) {
        return phys - SH4_RAM_BASE;
    }
    return 0xFFFFFFFFu;
}

void sh4_jit_flush(sh4_jit_ctx_t *jctx) {
    if (!jctx || !jctx->table) {
        return;
    }
    for (uint32_t i = 0u; i < SH4_JIT_CACHE_ENTRIES; ++i) {
        jctx->table[i].sh4_pc = 0xFFFFFFFFu;
        jctx->table[i].jit_bytes = 0u;
        jctx->table[i].insn_count = 0u;
        jctx->table[i].ram_off = 0xFFFFFFFFu;
    }
    for (uint32_t p = 0u; p < jctx->dirty_count; ++p) {
        jctx->dirty_pages[p] = 0u;
    }
    if (jctx->code_lines) {
        for (uint32_t w = 0u; w < jctx->code_lines_words; ++w) {
            jctx->code_lines[w] = 0u;
        }
    }
    if (jctx->cpu) {
        jctx->cpu->smc_span_count = 0u;
        jctx->cpu->smc_span_overflow = 0u;
        jctx->cpu->jit_smc_pending = 0u;
    }
    jctx->jit_cursor = 0u;
    jctx->cache_flushes += 1u;
    if (jctx->app_ctx && jctx->app_ctx->host && jctx->app_ctx->host->jit_flush_all) {
        jctx->app_ctx->host->jit_flush_all();
    }
}

void sh4_jit_invalidate_dirty(sh4_jit_ctx_t *jctx) {
    if (!jctx || !jctx->table || !jctx->dirty_pages) {
        return;
    }
    if (jctx->cpu && jctx->code_lines && !jctx->cpu->jit_smc_pending) {
        return;
    }
    if (jctx->cpu) {
        uint32_t max_back = (SH4_JIT_MAX_BLOCK_INSNS * 2u) - 2u;
        for (uint32_t s = 0u; s < jctx->cpu->smc_span_count; ++s) {
            uint32_t woff = jctx->cpu->smc_span_off[s];
            uint32_t wend = jctx->cpu->smc_span_end[s];
            uint32_t scan_start = (woff > max_back) ? ((woff - max_back) & ~1u) : 0u;
            for (uint32_t cand = scan_start; cand < wend; cand += 2u) {
                uint32_t set = sh4_jit_set_index(SH4_RAM_BASE + cand);
                for (uint32_t way = 0u; way < SH4_JIT_WAYS; ++way) {
                    sh4_jit_entry_t *ent = &jctx->table[set * SH4_JIT_WAYS + way];
                    if (ent->jit_bytes > 0u && ent->ram_off != 0xFFFFFFFFu &&
                        ent->ram_off < wend && (ent->ram_off + ent->insn_count * 2u) > woff) {
                        ent->sh4_pc = 0xFFFFFFFFu;
                        ent->jit_bytes = 0u;
                        ent->insn_count = 0u;
                        ent->ram_off = 0xFFFFFFFFu;
                        jctx->smc_invalidations += 1u;
                    }
                }
            }
        }
    }
    if (!jctx->cpu || jctx->cpu->smc_span_overflow) {
        int any = 0;
        for (uint32_t p = 0u; p < jctx->dirty_count; ++p) {
            if (jctx->dirty_pages[p]) {
                any = 1;
                break;
            }
        }
        if (any) {
            for (uint32_t i = 0u; i < SH4_JIT_CACHE_ENTRIES; ++i) {
                uint32_t roff = jctx->table[i].ram_off;
                if (roff != 0xFFFFFFFFu && (roff >> 12) < jctx->dirty_count &&
                    jctx->dirty_pages[roff >> 12]) {
                    jctx->table[i].sh4_pc = 0xFFFFFFFFu;
                    jctx->table[i].jit_bytes = 0u;
                    jctx->table[i].insn_count = 0u;
                    jctx->table[i].ram_off = 0xFFFFFFFFu;
                    jctx->smc_invalidations += 1u;
                }
            }
            for (uint32_t p = 0u; p < jctx->dirty_count; ++p) {
                if (jctx->dirty_pages[p]) {
                    jctx->dirty_pages[p] = 0u;
                    if (jctx->code_lines && (p * 2u + 1u) < jctx->code_lines_words) {
                        jctx->code_lines[p * 2u + 0u] = 0u;
                        jctx->code_lines[p * 2u + 1u] = 0u;
                    }
                }
            }
        }
    }
    if (jctx->cpu) {
        jctx->cpu->smc_span_count = 0u;
        jctx->cpu->smc_span_overflow = 0u;
        jctx->cpu->jit_smc_pending = 0u;
    }
}

int sh4_jit_init(sh4_jit_ctx_t *jctx,
                 fes_routine_ctx_t *app_ctx,
                 sh4_state_t *st,
                 void *scratch_mem,
                 uint64_t scratch_bytes) {
    if (!jctx || !app_ctx || !st || !scratch_mem) {
        return -1;
    }
    uint64_t need = sh4_jit_scratch_bytes(st->ram_size);
    if (scratch_bytes < need || !app_ctx->jit_rw || !app_ctx->jit_rx || app_ctx->jit_bytes < 4096u) {
        return -1;
    }

    jctx->app_ctx = app_ctx;
    jctx->cpu = st;
    jctx->table = (sh4_jit_entry_t *)scratch_mem;
    jctx->dirty_pages = (uint8_t *)scratch_mem + sizeof(sh4_jit_entry_t) * SH4_JIT_CACHE_ENTRIES;
    jctx->dirty_count = (st->ram_size + 4095u) >> 12;
    uint32_t dirty_aligned = (jctx->dirty_count + 3u) & ~3u;
    jctx->code_lines = (uint32_t *)(jctx->dirty_pages + dirty_aligned);
    jctx->code_lines_words = (((st->ram_size + 63u) >> 6) + 31u) >> 5;
    st->jit_code_lines = jctx->code_lines;
    st->jit_code_lines_words = jctx->code_lines_words;
    st->jit_smc_pending = 0u;
    jctx->jit_cursor = 0u;
    jctx->jit_cap = (app_ctx->jit_bytes > 0xFFFFFFFFu) ? 0xFFFFFFFFu : (uint32_t)app_ctx->jit_bytes;
    jctx->blocks_compiled = 0u;
    jctx->cache_flushes = 0u;
    jctx->smc_invalidations = 0u;
    jctx->last_cache_flush_seq = st->cache_flush_seq;

    st->code_dirty_pages = jctx->dirty_pages;
    st->code_dirty_count = jctx->dirty_count;

    sh4_jit_flush(jctx);
    return 0;
}

sh4_jit_entry_t *sh4_jit_lookup_or_compile(sh4_jit_ctx_t *jctx, const sh4_state_t *st) {
    if (!jctx || !jctx->table || !jctx->app_ctx || !jctx->app_ctx->jit_rw) {
        return NULL;
    }
    if (st->cache_flush_seq != jctx->last_cache_flush_seq) {
        sh4_jit_flush(jctx);
        jctx->last_cache_flush_seq = st->cache_flush_seq;
    }
    sh4_jit_invalidate_dirty(jctx);

    uint32_t pc = st->pc;
    uint32_t mode = sh4_jit_mode_key(st);
    uint32_t set = sh4_jit_set_index(pc);
    sh4_jit_entry_t *base = &jctx->table[set * SH4_JIT_WAYS];
    for (uint32_t w = 0u; w < SH4_JIT_WAYS; ++w) {
        if (base[w].sh4_pc == pc && base[w].mode_key == mode && base[w].jit_bytes > 0u) {
            return &base[w];
        }
    }
    uint16_t op0 = (uint16_t)sh4_read16((sh4_state_t *)st, pc);
    if (op0 == 0x002Bu || op0 == 0x001Bu) { /* RTE / SLEEP */
        return NULL;
    }

    uint32_t scratch_words[SH4_JIT_MAX_EMIT_WORDS];
    uint32_t insns = 0u;
    uint32_t words = sh4_jit_compile_words(st, pc, scratch_words, SH4_JIT_MAX_EMIT_WORDS, &insns);
    if (words == 0u || insns == 0u) {
        return NULL;
    }

    uint32_t bytes = words * 4u;
    uint32_t aligned = (bytes + 63u) & ~63u;
    if (aligned > jctx->jit_cap) {
        return NULL;
    }
    if (jctx->jit_cursor + aligned > jctx->jit_cap) {
        sh4_jit_flush(jctx);
    }

    sh4_jit_entry_t *ent = NULL;
    for (uint32_t w = 0u; w < SH4_JIT_WAYS; ++w) {
        if (base[w].jit_bytes == 0u) {
            ent = &base[w];
            break;
        }
    }
    if (!ent) {
        ent = &base[jctx->blocks_compiled & (SH4_JIT_WAYS - 1u)];
    }

    uint32_t off = jctx->jit_cursor;
    uint32_t *dst = (uint32_t *)(jctx->app_ctx->jit_rw + off);
    for (uint32_t i = 0u; i < words; ++i) {
        dst[i] = scratch_words[i];
    }
    fes_jit_publish_range(jctx->app_ctx, off, bytes);

    ent->sh4_pc = pc;
    ent->mode_key = mode;
    ent->jit_offset = off;
    ent->jit_bytes = bytes;
    ent->insn_count = insns;
    ent->ram_off = sh4_jit_ram_off(st, pc);
    if (ent->ram_off != 0xFFFFFFFFu && jctx->code_lines) {
        uint32_t soff = ent->ram_off;
        uint32_t eoff = soff + insns * 2u - 1u;
        for (uint32_t ln = (soff >> 6); ln <= (eoff >> 6); ++ln) {
            uint32_t w = ln >> 5;
            if (w < jctx->code_lines_words) {
                jctx->code_lines[w] |= (1u << (ln & 31u));
            }
        }
    }

    jctx->jit_cursor += aligned;
    jctx->blocks_compiled += 1u;
    if (st->coherent) {
        __atomic_store_n(&st->coherent->arm_jit_blocks, jctx->blocks_compiled, __ATOMIC_RELAXED);
    }
    return ent;
}

int sh4_jit_step_block(sh4_jit_ctx_t *jctx, sh4_state_t *st) {
#if defined(__aarch64__)
    if (!st->halted && !st->sleeping && !st->in_delay_slot && jctx && jctx->table) {
        (void)sh4_try_take_irq(st);
        sh4_jit_entry_t *ent = sh4_jit_lookup_or_compile(jctx, st);
        if (ent) {
            sh4_jit_block_fn fn = (sh4_jit_block_fn)(uintptr_t)((const uint8_t *)jctx->app_ctx->jit_rx + ent->jit_offset);
            fn(st);
            return SH4_STEP_OK;
        }
    }
#else
    (void)jctx;
#endif
    return sh4_step_one(st);
}
