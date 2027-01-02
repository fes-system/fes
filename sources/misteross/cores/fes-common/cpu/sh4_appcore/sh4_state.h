/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef FES_SH4_STATE_H
#define FES_SH4_STATE_H

#include "fes_sh4_bridge.h"

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* Dreamcast physical memory map constants. */
#define SH4_BIOS_BASE   0x00000000u
#define SH4_BIOS_SIZE   0x00200000u /* 2 MiB */
#define SH4_RAM_BASE    0x0C000000u
#define SH4_RAM_SIZE    0x01000000u /* 16 MiB */
#define SH4_RAM_MASK    (SH4_RAM_SIZE - 1u)
#define SH4_SQ_BASE     0xE0000000u
#define SH4_SQ_END      0xE4000000u
#define SH4_MMIO_QACR0  0xFF000038u
#define SH4_MMIO_QACR1  0xFF00003Cu
#define SH4_RESET_PC    0xA0000000u

/* SR register bits. */
#define SH4_SR_T        (1u << 0)
#define SH4_SR_S        (1u << 1)
#define SH4_SR_IMASK_SH 4u
#define SH4_SR_IMASK    (0xFu << SH4_SR_IMASK_SH)
#define SH4_SR_Q        (1u << 8)
#define SH4_SR_M        (1u << 9)
#define SH4_SR_FD       (1u << 15)
#define SH4_SR_BL       (1u << 28)
#define SH4_SR_RB       (1u << 29)
#define SH4_SR_MD       (1u << 30)
#define SH4_SR_MASK     0x700083F3u

/* FPSCR register bits. */
#define SH4_FPSCR_PR    (1u << 19)
#define SH4_FPSCR_SZ    (1u << 20)
#define SH4_FPSCR_FR    (1u << 21)
#define SH4_FPSCR_RESET 0x00040001u

/* SH-4 exception vectors (relative to VBR). */
#define SH4_VEC_GENERAL   0x100u
#define SH4_VEC_TLB_MISS  0x400u
#define SH4_VEC_INTERRUPT 0x600u

/* Exception codes. */
#define SH4_EXPEVT_TRAPA    0x160u
#define SH4_EXPEVT_ILLEGAL  0x180u
#define SH4_EXPEVT_SLOT_ILL 0x1A0u
#define SH4_EXPEVT_FPU_DIS  0x800u

/* Status returned by sh4_step_one(). */
#define SH4_STEP_OK         0
#define SH4_STEP_SLEEP      1
#define SH4_STEP_HALTED     2
#define SH4_STEP_UNHANDLED  3

typedef uint32_t (*sh4_bus_read_fn)(void *user, uint32_t phys_addr, uint32_t size);
typedef void     (*sh4_bus_write_fn)(void *user, uint32_t phys_addr, uint32_t value, uint32_t size);
typedef void     (*sh4_sq_flush_fn)(void *user, uint32_t dst_addr, const uint32_t words[8]);
typedef void     (*sh4_sleep_fn)(void *user);

/*
 * Complete freestanding SH-4 architectural state.
 * Field offsets are kept plain and predictable so the AArch64 JIT can load
 * and store registers directly using offsetof(sh4_state_t, ...).
 */
#ifdef __cplusplus
#define SH4_ALIGN16 alignas(16)
#else
#define SH4_ALIGN16 _Alignas(16)
#endif

typedef struct sh4_state {
    uint32_t r[16];
    uint32_t r_bank[8];

    uint32_t pc;
    uint32_t pr;
    uint32_t gbr;
    uint32_t vbr;
    uint32_t ssr;
    uint32_t spc;
    uint32_t sgr;
    uint32_t dbr;
    uint32_t sr;
    uint32_t mach;
    uint32_t macl;
    uint32_t fpscr;
    uint32_t fpul;

    SH4_ALIGN16 uint32_t fr[16];
    SH4_ALIGN16 uint32_t xf[16];

    uint32_t sq[2][8];
    uint32_t qacr0;
    uint32_t qacr1;

    uint64_t cycles;

    uint32_t in_delay_slot;
    uint32_t delay_target;
    uint32_t sleeping;
    uint32_t halted;
    uint32_t pending_irq_level;
    uint32_t pending_irq_event;
    uint32_t last_expevt;
    uint32_t unhandled_opcode;
    uint32_t unhandled_pc;

    /* Fast-path backing memory pointers. */
    uint8_t            *ram;
    uint32_t            ram_size;
    const uint8_t      *bios;
    uint32_t            bios_size;
    fes_sh4_coherent_t *coherent;

    /* Optional page-dirty bitmask for SMC / OCBI invalidation (4 KiB pages). */
    uint8_t            *code_dirty_pages;
    uint32_t            code_dirty_count;

    /* Cold-path bus callbacks (Holly/AICA/Maple/G1/G2/SH7091 on-chip regs). */
    sh4_bus_read_fn     read_cb;
    sh4_bus_write_fn    write_cb;
    sh4_sq_flush_fn     sq_flush_cb;
    sh4_sleep_fn        sleep_cb;
    void               *bus_user;

    /* Milestone 9 SH-4 architectural state (appended to preserve field offsets). */
    uint32_t            tra;
    uint32_t            last_intevt;
    uint32_t            ccr;
    uint32_t            mmucr;
    uint32_t            pteh;
    uint32_t            ptel;
    uint32_t            ttb;
    uint32_t            tea;
    uint32_t            cache_flush_seq;
    uint8_t             ocram[8192];

    /* Option 1 internal SH-4 P4 registers (appended to preserve JIT offsets). */
    uint32_t            ptea;
    uint32_t            basra;
    uint32_t            basrb;
    uint32_t            bara;
    uint32_t            bamra;
    uint32_t            bbra;
    uint32_t            barb;
    uint32_t            bamrb;
    uint32_t            bbrb;
    uint32_t            bdrb;
    uint32_t            bdmrb;
    uint32_t            brcr;
    uint32_t           *jit_code_lines;
    uint32_t            jit_code_lines_words;
    uint32_t            jit_smc_pending;

#define SH4_SMC_SPAN_CAP 16u
    uint32_t            smc_span_off[SH4_SMC_SPAN_CAP];
    uint32_t            smc_span_end[SH4_SMC_SPAN_CAP];
    uint32_t            smc_span_count;
    uint32_t            smc_span_overflow;
} sh4_state_t;

/* Strict-aliasing-safe float<->uint32 helpers (zero libc dependency). */
static inline float sh4_u32_to_f32(uint32_t bits) {
    union {
        uint32_t u;
        float    f;
    } v;
    v.u = bits;
    return v.f;
}

static inline uint32_t sh4_f32_to_u32(float val) {
    union {
        uint32_t u;
        float    f;
    } v;
    v.f = val;
    return v.u;
}

static inline uint32_t sh4_virt_to_phys(uint32_t addr) {
    /* Map P0/P1/P2/P3 cached/uncached aliases (0x0000_0000..0xDFFF_FFFF). */
    if (addr < 0xE0000000u) {
        return addr & 0x1FFFFFFFu;
    }
    return addr;
}

/* State and bank management. */
void sh4_reset(sh4_state_t *st);
void sh4_swap_reg_bank(sh4_state_t *st);
void sh4_swap_fp_bank(sh4_state_t *st);
void sh4_set_sr(sh4_state_t *st, uint32_t new_sr);
void sh4_set_fpscr(sh4_state_t *st, uint32_t new_fpscr);

/* Exceptions and interrupts. */
void sh4_raise_exception(sh4_state_t *st, uint32_t vec_offset, uint32_t expevt);
int  sh4_try_take_irq(sh4_state_t *st);

/* Memory and Store Queue access. */
uint32_t sh4_read8(sh4_state_t *st, uint32_t addr);
uint32_t sh4_read16(sh4_state_t *st, uint32_t addr);
uint32_t sh4_read32(sh4_state_t *st, uint32_t addr);
void     sh4_write8(sh4_state_t *st, uint32_t addr, uint32_t val);
void     sh4_write16(sh4_state_t *st, uint32_t addr, uint32_t val);
void     sh4_write32(sh4_state_t *st, uint32_t addr, uint32_t val);
void     sh4_pref(sh4_state_t *st, uint32_t addr);

/* Freestanding FPU math primitives (no libm). */
float sh4_sqrtf(float x);
float sh4_fsrra(float x);
void  sh4_fsca(uint32_t angle_u16, float *out_sin, float *out_cos);
float sh4_fipr(const uint32_t a[4], const uint32_t b[4]);
void  sh4_ftrv(const uint32_t mtx[16], uint32_t vec[4]);

/* Interpreter execution. */
int      sh4_step_one(sh4_state_t *st);
uint64_t sh4_run_cycles(sh4_state_t *st, uint64_t max_cycles);

#ifdef __cplusplus
}
#endif

#endif /* FES_SH4_STATE_H */
