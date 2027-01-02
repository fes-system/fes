/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef FES_SH4_JIT_ARM64_H
#define FES_SH4_JIT_ARM64_H

#include "fes_appcore.h"
#include "sh4_state.h"

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/*
 * Freestanding AArch64 basic-block JIT for the Dreamcast SH-4 AppCore.
 *
 * Uses the dual-alias W^X arena provided by fes.appcore.v1:
 *   - Writes encoded AArch64 instructions into ctx->jit_rw
 *   - Calls fes_jit_publish_range() (DC CVAU + DSB ISH + IC IVAU + DSB/ISB)
 *   - Executes from ctx->jit_rx
 *
 * Block cache metadata and dirty-page tracking live inside ctx->scratch_mem.
 */

#define SH4_JIT_CACHE_ENTRIES   16384u /* Power of two */
#define SH4_JIT_WAYS            2u
#define SH4_JIT_SETS            (SH4_JIT_CACHE_ENTRIES / SH4_JIT_WAYS)
#define SH4_JIT_SET_MASK        (SH4_JIT_SETS - 1u)
#define SH4_JIT_CACHE_MASK      (SH4_JIT_CACHE_ENTRIES - 1u)
#define SH4_JIT_MAX_BLOCK_INSNS 64u
#define SH4_JIT_MAX_EMIT_WORDS  1024u

typedef void (*sh4_jit_block_fn)(sh4_state_t *st);

typedef struct sh4_jit_entry {
    uint32_t sh4_pc;
    uint32_t mode_key;   /* Relevant FPSCR/SR mode bits */
    uint32_t jit_offset; /* Byte offset inside jit_rw / jit_rx */
    uint32_t jit_bytes;  /* Emitted AArch64 bytes */
    uint32_t insn_count; /* SH-4 instructions covered */
    uint32_t ram_off;    /* Main RAM byte offset for byte-accurate SMC, or ~0u */
} sh4_jit_entry_t;

typedef struct sh4_jit_ctx {
    fes_routine_ctx_t *app_ctx;
    sh4_jit_entry_t   *table;      /* SH4_JIT_CACHE_ENTRIES entries */
    uint8_t           *dirty_pages;
    uint32_t           dirty_count;
    uint32_t          *code_lines;
    uint32_t           code_lines_words;
    sh4_state_t       *cpu;
    uint32_t           jit_cursor; /* Next free byte offset in jit_rw */
    uint32_t           jit_cap;    /* Total bytes in jit_rw / jit_rx */
    uint32_t           blocks_compiled;
    uint32_t           cache_flushes;
    uint32_t           smc_invalidations;
    uint32_t           last_cache_flush_seq;
} sh4_jit_ctx_t;

/* Minimum scratch_mem required to host the JIT metadata table + dirty bitmap + 64B line bitmap. */
static inline uint64_t sh4_jit_scratch_bytes(uint32_t ram_size) {
    uint64_t pages = ((uint64_t)ram_size + 4095ULL) >> 12;
    uint64_t dirty_aligned = (pages + 3ULL) & ~3ULL;
    uint64_t line_words = ((((uint64_t)ram_size + 63ULL) >> 6) + 31ULL) >> 5;
    return (uint64_t)sizeof(sh4_jit_entry_t) * SH4_JIT_CACHE_ENTRIES + dirty_aligned + line_words * 4ULL;
}

/* AArch64 instruction encoder helpers (exposed for host unit verification). */
uint32_t sh4_a64_nop(void);
uint32_t sh4_a64_ret(uint32_t rn);
uint32_t sh4_a64_movz(uint32_t sf, uint32_t rd, uint32_t imm16, uint32_t hw);
uint32_t sh4_a64_movk(uint32_t sf, uint32_t rd, uint32_t imm16, uint32_t hw);
uint32_t sh4_a64_add_imm(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t imm12);
uint32_t sh4_a64_sub_imm(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t imm12);
uint32_t sh4_a64_add_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm);
uint32_t sh4_a64_sub_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm);
uint32_t sh4_a64_and_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm);
uint32_t sh4_a64_orr_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm);
uint32_t sh4_a64_eor_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm);
uint32_t sh4_a64_lsl_imm(uint32_t rd, uint32_t rn, uint32_t shift);
uint32_t sh4_a64_lsr_imm(uint32_t rd, uint32_t rn, uint32_t shift);
uint32_t sh4_a64_ldr_uoff(uint32_t size_log2, uint32_t rt, uint32_t rn, uint32_t byte_off);
uint32_t sh4_a64_str_uoff(uint32_t size_log2, uint32_t rt, uint32_t rn, uint32_t byte_off);
uint32_t sh4_a64_stp_pre(uint32_t rt1, uint32_t rt2, uint32_t rn, int32_t imm_bytes);
uint32_t sh4_a64_ldp_post(uint32_t rt1, uint32_t rt2, uint32_t rn, int32_t imm_bytes);
uint32_t sh4_a64_blr(uint32_t rn);
uint32_t sh4_a64_subs_reg(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t rm);
uint32_t sh4_a64_subs_imm(uint32_t sf, uint32_t rd, uint32_t rn, uint32_t imm12);
uint32_t sh4_a64_cset(uint32_t rd, uint32_t cond);
uint32_t sh4_a64_csel(uint32_t rd, uint32_t rn, uint32_t rm, uint32_t cond);
uint32_t sh4_a64_b_cond(uint32_t cond, int32_t byte_off);
uint32_t sh4_a64_neon_fmul_4s(uint32_t vd, uint32_t vn, uint32_t vm);
uint32_t sh4_a64_neon_fmla_4s_elem(uint32_t vd, uint32_t vn, uint32_t vm, uint32_t idx);

/* Lifecycle & execution. */
int sh4_jit_init(sh4_jit_ctx_t *jctx,
                 fes_routine_ctx_t *app_ctx,
                 sh4_state_t *st,
                 void *scratch_mem,
                 uint64_t scratch_bytes);
void sh4_jit_flush(sh4_jit_ctx_t *jctx);
void sh4_jit_invalidate_dirty(sh4_jit_ctx_t *jctx);

/*
 * Compile one SH-4 basic block starting at st->pc into `out_buf` (raw words).
 * Returns the number of AArch64 words emitted, or 0 if opcode at PC is cold.
 * Sets *out_insns to the number of SH-4 instructions compiled.
 */
uint32_t sh4_jit_compile_words(const sh4_state_t *st,
                               uint32_t start_pc,
                               uint32_t *out_buf,
                               uint32_t max_words,
                               uint32_t *out_insns);

/* Lookup or compile+publish a block for st->pc, returning its entry or NULL. */
sh4_jit_entry_t *sh4_jit_lookup_or_compile(sh4_jit_ctx_t *jctx, const sh4_state_t *st);

/* Execute one block via JIT (on AArch64) or fall back to sh4_step_one(). */
int sh4_jit_step_block(sh4_jit_ctx_t *jctx, sh4_state_t *st);

#ifdef __cplusplus
}
#endif

#endif /* FES_SH4_JIT_ARM64_H */
