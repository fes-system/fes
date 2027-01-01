/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * fes.dreamcast-hybrid: DE25 Format-6 silicon bring-up core (ADR 0020).
 *
 * Exercises all three pillars of the Hybrid Dreamcast SH-4 AppCore on real
 * Agilex 5 + Cortex-A76 silicon:
 *   1. AArch64 W^X dual-alias JIT executing SH-4 integer ALU + NEON FTRV blocks.
 *   2. Real SH7091 TMU0 -> INTC -> fes_sh4_sq_dma -> ACE5-Lite WriteUnique
 *      doorbell waking Cortex-A76 perf0 via LDAXR+WFE.
 *   3. Autonomous Tier-B coherent L3 Store Queue ring draining 64 x 32-byte
 *      bursts (2048 B) into the FPGA TA checksum sink via ACE5-Lite ReadOnce.
 */
#include "fes_appcore.h"
#include "fes_sh4_bridge.h"
#include "sh4_jit_arm64.h"
#include "sh4_state.h"

#include <stdint.h>

#define DC_HYB_STATE_OFFSET 0x500u
#define DC_HYB_STATE_MAGIC  0x44434859u /* "DCHY" */

#define DC_HYB_STATUS_IDLE 0u
#define DC_HYB_STATUS_RUN  1u
#define DC_HYB_STATUS_PASS 2u
#define DC_HYB_STATUS_FAIL 3u

#define DC_HYB_SQ_BURSTS 64u

/* SH7091 on-chip registers wired inside fes_de25_sh4_hybrid_mmio. */
#define TMU_TSTR  0xFFD80004u
#define TMU_TCOR0 0xFFD80008u
#define TMU_TCNT0 0xFFD8000Cu
#define TMU_TCR0  0xFFD80010u
#define INTC_IPRA 0xFFD00004u

/* PVR/TA bring-up registers inside fes_de25_sh4_hybrid_mmio. */
#define PVR_ID          0xA05F8000u
#define PVR_REV         0xA05F8004u
#define PVR_BORDER      0xA05F8040u
#define TA_WORD_COUNT   0xA05F8044u
#define TA_CHECKSUM     0xA05F8048u

typedef struct dc_hyb_state {
    uint32_t magic;
    uint32_t status;
    uint32_t jit_ok;
    uint32_t irq_ok;
    uint32_t sq_ok;
    uint32_t err_code;
    uint32_t jit_blocks;
    uint32_t jit_insns;
    uint64_t jit_ns;
    uint64_t irq_wake_ns;
    uint32_t irq_level;
    uint32_t irq_event;
    uint32_t irq_seq;
    uint32_t pvr_id;
    uint32_t ta_words;
    uint32_t ta_csum_got;
    uint32_t ta_csum_exp;
    uint64_t sq_drain_ns;
    uint32_t pres_frames;
    uint32_t _pad;
} dc_hyb_state_t;

static sh4_state_t   g_cpu;
static sh4_jit_ctx_t g_jit;
static uint8_t       g_guest_ram[4096];
static uint32_t      g_done_once;
static uint32_t      g_diag_cst0, g_diag_cst1, g_diag_w1, g_diag_c1, g_diag_exp1, g_diag_t1, g_diag_fb, g_diag_t64;
static uint32_t      g_diag_reg, g_diag2_b0, g_diag2_b1, g_diag_chg_b, g_diag2_chg;

static inline uint64_t hyb_now_ticks(void) {
#if defined(__aarch64__)
    uint64_t v;
    __asm__ volatile("isb; mrs %0, cntvct_el0" : "=r"(v) :: "memory");
    return v;
#else
    return 0u;
#endif
}

static inline uint64_t hyb_ticks_to_ns(uint64_t ticks, uint64_t freq_hz) {
    if (freq_hz == 0u) {
        return ticks;
    }
    return (ticks / freq_hz) * 1000000000ULL +
           ((ticks % freq_hz) * 1000000000ULL) / freq_hz;
}

static dc_hyb_state_t *hyb_shared_state(fes_routine_ctx_t *ctx) {
    if (!ctx || !ctx->shared_mem ||
        ctx->shared_bytes < (uint64_t)DC_HYB_STATE_OFFSET + sizeof(dc_hyb_state_t)) {
        return 0;
    }
    return (dc_hyb_state_t *)((uint8_t *)ctx->shared_mem + DC_HYB_STATE_OFFSET);
}

static char *app_str(char *p, const char *s) {
    while (*s) {
        *p++ = *s++;
    }
    return p;
}

static char *app_u64(char *p, uint64_t v) {
    char tmp[24];
    int n = 0;
    if (v == 0u) {
        *p++ = '0';
        return p;
    }
    while (v > 0u) {
        tmp[n++] = (char)('0' + (v % 10u));
        v /= 10u;
    }
    while (n > 0) {
        *p++ = tmp[--n];
    }
    return p;
}

static char *app_hex32(char *p, uint32_t v) {
    static const char hex[] = "0123456789abcdef";
    *p++ = '0';
    *p++ = 'x';
    for (int i = 28; i >= 0; i -= 4) {
        *p++ = hex[(v >> i) & 0xFu];
    }
    return p;
}

static void hyb_log(const fes_routine_ctx_t *ctx, const char *msg, uint32_t len) {
    if (ctx && ctx->host && ctx->host->log_utf8) {
        ctx->host->log_utf8(msg, len);
    }
}

typedef struct hyb_bus {
    volatile uint32_t *mmio;
    fes_sh4_coherent_t *coh;
} hyb_bus_t;

static hyb_bus_t g_bus;

static int bus_wait_idle(volatile uint32_t *mmio) {
    for (uint32_t i = 0u; i < 262144u; ++i) {
        uint32_t cst = mmio[FES_SH4_MMIO_COH_STATUS / 4u];
        if (cst & (FES_SH4_COH_STATUS_DMA_BUSY | FES_SH4_COH_STATUS_SQ_PENDING)) {
            continue;
        }
        if (!(mmio[FES_SH4_MMIO_STATUS / 4u] & FES_SH4_MMIO_STATUS_BUSY)) {
            return 1;
        }
    }
    return 0;
}

static uint32_t bus_read_cb(void *user, uint32_t phys_addr, uint32_t size) {
    hyb_bus_t *b = (hyb_bus_t *)user;
    if (!b || !b->mmio || !bus_wait_idle(b->mmio)) {
        return 0u;
    }
    uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                       (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                      FES_SH4_MMIO_CTRL_SIZE_L;
    b->mmio[FES_SH4_MMIO_ADDR / 4u] = phys_addr;
    b->mmio[FES_SH4_MMIO_CTRL / 4u] = FES_SH4_MMIO_CTRL_GO | sz_bits;
    if (!bus_wait_idle(b->mmio)) {
        return 0u;
    }
    return b->mmio[FES_SH4_MMIO_RDATA / 4u];
}

static void bus_write_cb(void *user, uint32_t phys_addr, uint32_t val, uint32_t size) {
    hyb_bus_t *b = (hyb_bus_t *)user;
    if (!b || !b->mmio || !bus_wait_idle(b->mmio)) {
        return;
    }
    uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                       (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                      FES_SH4_MMIO_CTRL_SIZE_L;
    b->mmio[FES_SH4_MMIO_ADDR / 4u]  = phys_addr;
    b->mmio[FES_SH4_MMIO_WDATA / 4u] = val;
    b->mmio[FES_SH4_MMIO_CTRL / 4u]  = FES_SH4_MMIO_CTRL_GO | FES_SH4_MMIO_CTRL_WRITE | sz_bits;
    (void)bus_wait_idle(b->mmio);
}

static void bus_sq_flush_cb(void *user, uint32_t dst_addr, const uint32_t words[8]) {
    (void)dst_addr;
    (void)words;
    hyb_bus_t *b = (hyb_bus_t *)user;
    if (!b || !b->mmio || !b->coh) {
        return;
    }
    __atomic_thread_fence(__ATOMIC_RELEASE);
#if defined(__aarch64__)
    __asm__ volatile("dsb sy" ::: "memory");
#endif
    b->mmio[FES_SH4_MMIO_COH_KICK / 4u] = __atomic_load_n(&b->coh->sq_head, __ATOMIC_ACQUIRE);
}

static void emit_u16(uint8_t *ram, uint32_t off, uint16_t op) {
    ram[off]      = (uint8_t)(op & 0xFFu);
    ram[off + 1u] = (uint8_t)((op >> 8) & 0xFFu);
}

static int hyb_init(fes_routine_ctx_t *ctx) {
    dc_hyb_state_t *st = hyb_shared_state(ctx);
    if (st && st->magic != DC_HYB_STATE_MAGIC) {
        st->magic = DC_HYB_STATE_MAGIC;
        st->status = DC_HYB_STATUS_IDLE;
        st->jit_ok = 0u;
        st->irq_ok = 0u;
        st->sq_ok = 0u;
        st->err_code = 0u;
        st->jit_blocks = 0u;
        st->jit_insns = 0u;
        st->jit_ns = 0u;
        st->irq_wake_ns = 0u;
        st->irq_level = 0u;
        st->irq_event = 0u;
        st->irq_seq = 0u;
        st->pvr_id = 0u;
        st->ta_words = 0u;
        st->ta_csum_got = 0u;
        st->ta_csum_exp = 0u;
        st->sq_drain_ns = 0u;
        st->pres_frames = 0u;
    }
    return 0;
}

static int run_jit_check(fes_routine_ctx_t *ctx, dc_hyb_state_t *out) {
    sh4_reset(&g_cpu);
    g_cpu.ram = g_guest_ram;
    g_cpu.ram_size = sizeof(g_guest_ram);
    g_cpu.bios = 0;
    g_cpu.bios_size = 0u;
    g_cpu.coherent = 0;
    g_cpu.read_cb = 0;
    g_cpu.write_cb = 0;
    g_cpu.sq_flush_cb = 0;
    g_cpu.bus_user = 0;
    sh4_set_sr(&g_cpu, SH4_SR_MD);

    /* Build a hot SH-4 basic block mixing integer ALU + NEON FTRV. */
    uint32_t p = 0x100u;
    emit_u16(g_guest_ram, p, 0x312Cu); p += 2u; /* ADD R2, R1 */
    emit_u16(g_guest_ram, p, 0x312Cu); p += 2u; /* ADD R2, R1 */
    emit_u16(g_guest_ram, p, 0x212Au); p += 2u; /* XOR R2, R1 */
    emit_u16(g_guest_ram, p, 0x212Au); p += 2u; /* XOR R2, R1 (cancels) */
    emit_u16(g_guest_ram, p, 0x4108u); p += 2u; /* SHLL2 R1 */
    emit_u16(g_guest_ram, p, 0xF1FDu); p += 2u; /* FTRV XMTRX, FV0 */
    emit_u16(g_guest_ram, p, 0x4310u); p += 2u; /* DT R3 */
    emit_u16(g_guest_ram, p, 0x000Bu); p += 2u; /* RTS (ends block) */

    if (!ctx->scratch_mem || ctx->scratch_bytes < sh4_jit_scratch_bytes(sizeof(g_guest_ram)) ||
        !ctx->jit_rw || !ctx->jit_rx || ctx->jit_bytes < 4096u) {
        out->err_code = 10u;
        return 0;
    }
    if (sh4_jit_init(&g_jit, ctx, &g_cpu, ctx->scratch_mem, ctx->scratch_bytes) != 0) {
        out->err_code = 11u;
        return 0;
    }

    /* Identity XMTRX and FV0 = (1, 2, 3, 4). */
    for (uint32_t i = 0u; i < 16u; ++i) {
        g_cpu.xf[i] = ((i % 5u) == 0u) ? sh4_f32_to_u32(1.0f) : 0u;
    }
    g_cpu.fr[0] = sh4_f32_to_u32(1.0f);
    g_cpu.fr[1] = sh4_f32_to_u32(2.0f);
    g_cpu.fr[2] = sh4_f32_to_u32(3.0f);
    g_cpu.fr[3] = sh4_f32_to_u32(4.0f);
    g_cpu.r[1] = 1u;
    g_cpu.r[2] = 3u;
    g_cpu.r[3] = 256u;

    const uint64_t t0 = hyb_now_ticks();
    for (uint32_t i = 0u; i < 256u; ++i) {
        g_cpu.pc = 0x8C000100u;
        (void)sh4_jit_step_block(&g_jit, &g_cpu);
    }
    const uint64_t t1 = hyb_now_ticks();
    out->jit_ns = hyb_ticks_to_ns(t1 - t0, ctx->cntfrq_hz);
    out->jit_blocks = g_jit.blocks_compiled;
    out->jit_insns = 256u * 7u;

    /* Verify R3 decremented to 0, T=1, FV0 preserved by identity FTRV, and R1 math exact. */
    uint32_t exp_r1 = 1u;
    for (uint32_t i = 0u; i < 256u; ++i) {
        exp_r1 = (exp_r1 + 6u) << 2;
    }
    if (g_cpu.r[1] != exp_r1 || g_cpu.r[3] != 0u ||
        g_cpu.fr[0] != sh4_f32_to_u32(1.0f) ||
        g_cpu.fr[3] != sh4_f32_to_u32(4.0f) ||
        g_jit.blocks_compiled == 0u) {
        out->err_code = 12u;
        return 0;
    }
    out->jit_ok = 1u;
    return 1;
}

static int run_irq_doorbell_check(fes_routine_ctx_t *ctx, dc_hyb_state_t *out) {
    volatile uint32_t *mmio = ctx->mmio_core;
    fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)ctx->coherent_mem;
    if (!mmio || !coh || ctx->coherent_bytes < sizeof(fes_sh4_coherent_t)) {
        out->err_code = 20u;
        return 0;
    }

    /* Reset ring and enable autonomous coherent DMA + initial doorbell. */
    mmio[FES_SH4_MMIO_COH_CTRL / 4u] = FES_SH4_COH_CTRL_RESET_RING;
    coh->sq_head = 0u;
    coh->sq_tail = 0u;
    coh->sq_drops = 0u;
    coh->arm_sq_pushed = 0u;
    __atomic_thread_fence(__ATOMIC_RELEASE);
#if defined(__aarch64__)
    __asm__ volatile("dsb sy" ::: "memory");
#endif
    mmio[FES_SH4_MMIO_COH_CTRL / 4u] = FES_SH4_COH_CTRL_ENABLE | FES_SH4_COH_CTRL_FORCE_DOORBELL;
    if (!bus_wait_idle(mmio)) {
        out->err_code = 21u;
        return 0;
    }
    uint32_t seq_before = fes_coherent_arm_monitor32(&coh->seq);

    /* Program real SH7091 INTC.IPRA + TMU0 (level 10, event 0x400). */
    g_bus.mmio = mmio;
    g_bus.coh = coh;
    bus_write_cb(&g_bus, INTC_IPRA, 0xA000u, 2u);
    bus_write_cb(&g_bus, TMU_TCOR0, 32u, 4u);
    bus_write_cb(&g_bus, TMU_TCNT0, 32u, 4u);
    bus_write_cb(&g_bus, TMU_TCR0, 0x0020u, 2u);

    const uint64_t t0 = hyb_now_ticks();
    bus_write_cb(&g_bus, TMU_TSTR, 0x01u, 1u);

    uint32_t new_seq = fes_coherent_wait_change32(&coh->seq, seq_before, ctx->stop_req);
    const uint64_t t1 = hyb_now_ticks();
    out->irq_wake_ns = hyb_ticks_to_ns(t1 - t0, ctx->cntfrq_hz);
    out->irq_seq = new_seq;
    out->irq_level = __atomic_load_n(&coh->holly_irq_level, __ATOMIC_ACQUIRE);
    out->irq_event = __atomic_load_n(&coh->holly_irq_event, __ATOMIC_ACQUIRE);
    uint32_t flags = __atomic_load_n(&coh->flags, __ATOMIC_ACQUIRE);

    /* Stop TMU0 and clear underflow flag. */
    mmio[FES_SH4_MMIO_IRQ_ACK / 4u] = 1u;
    bus_write_cb(&g_bus, TMU_TSTR, 0x00u, 1u);
    bus_write_cb(&g_bus, TMU_TCR0, 0x0000u, 2u);

    if (new_seq == seq_before || out->irq_level != 10u || out->irq_event != 0x400u ||
        !(flags & FES_SH4_COH_FLAG_IRQ_VALID)) {
        out->err_code = 22u;
        return 0;
    }
    out->irq_ok = 1u;
    return 1;
}

static int run_sq_ring_check(fes_routine_ctx_t *ctx, dc_hyb_state_t *out) {
    volatile uint32_t *mmio = ctx->mmio_core;
    fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)ctx->coherent_mem;

    g_bus.mmio = mmio;
    g_bus.coh = coh;

    g_diag_cst0 = mmio[FES_SH4_MMIO_COH_STATUS / 4u];
    g_diag_cst1 = 0u;
    g_diag_w1 = 0u;
    g_diag_c1 = 0u;
    g_diag_exp1 = 0u;
    g_diag_t1 = 0u;
    g_diag_fb = 0xFFu;
    g_diag_t64 = 0u;
    g_diag_reg = 0u;
    g_diag2_b0 = 0u;
    g_diag2_b1 = 0u;
    g_diag_chg_b = 0xFFu;
    g_diag2_chg = 0u;

    uint32_t pvr_id = bus_read_cb(&g_bus, PVR_ID, 4u);
    out->pvr_id = pvr_id;
    if (pvr_id != 0x17FD11DBu) {
        out->err_code = 30u;
        return 0;
    }

    /* Reset TA word counter & checksum inside fes_de25_sh4_hybrid_mmio. */
    bus_write_cb(&g_bus, TA_WORD_COUNT, 0u, 4u);
    bus_write_cb(&g_bus, TA_CHECKSUM, 0u, 4u);
    bus_write_cb(&g_bus, PVR_BORDER, 0x00123456u, 4u);

    /* Configure SH-4 state for Store Queue PREF -> coherent L3 ring. */
    sh4_reset(&g_cpu);
    g_cpu.ram = g_guest_ram;
    g_cpu.ram_size = sizeof(g_guest_ram);
    g_cpu.coherent = coh;
    g_cpu.read_cb = bus_read_cb;
    g_cpu.write_cb = bus_write_cb;
    g_cpu.sq_flush_cb = bus_sq_flush_cb;
    g_cpu.bus_user = &g_bus;
    sh4_set_sr(&g_cpu, SH4_SR_MD);
    sh4_write32(&g_cpu, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&g_cpu, SH4_MMIO_QACR1, 0x10u);

    /* Compute expected rotate-XOR checksum matching fes_de25_sh4_hybrid_mmio.sv. */
    uint32_t exp_csum = 0u;
    const uint32_t base_tail = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);
    const uint64_t t0 = hyb_now_ticks();
    for (uint32_t b = 0u; b < DC_HYB_SQ_BURSTS; ++b) {
        uint32_t sq_addr = SH4_SQ_BASE + ((b & 1u) * 32u);
        for (uint32_t w = 0u; w < 8u; ++w) {
            uint32_t val = ((b + 1u) * 0x9E3779B9u) ^ ((w + 1u) * 0x85EBCA6Bu);
            sh4_write32(&g_cpu, sq_addr + (w * 4u), val);
            exp_csum = ((exp_csum << 1) | (exp_csum >> 31)) ^ val;
        }
        g_cpu.r[4] = sq_addr;
        emit_u16(g_guest_ram, 0x200u, 0x0483u); /* PREF @R4 */
        g_cpu.pc = 0x8C000200u;
        (void)sh4_step_one(&g_cpu);

        (void)bus_wait_idle(mmio);
        uint32_t d2 = mmio[FES_SH4_MMIO_COH_DIAG2 / 4u];
        if (b == 0u) {
            g_diag_cst1 = mmio[FES_SH4_MMIO_COH_STATUS / 4u];
            g_diag_w1 = bus_read_cb(&g_bus, TA_WORD_COUNT, 4u);
            g_diag_c1 = bus_read_cb(&g_bus, TA_CHECKSUM, 4u);
            g_diag_exp1 = exp_csum;
            g_diag_t1 = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);
            g_diag2_b0 = d2;
        } else if (b == 1u) {
            g_diag2_b1 = d2;
        }
        if (b >= 1u && g_diag_chg_b == 0xFFu && (d2 >> 24) != (g_diag2_b0 >> 24)) {
            g_diag_chg_b = b;
            g_diag2_chg = d2;
        }
        if (g_diag_fb == 0xFFu &&
            (mmio[FES_SH4_MMIO_COH_STATUS / 4u] & FES_SH4_COH_STATUS_FAULT) != 0u) {
            g_diag_fb = b;
        }
    }

    /* Interlock on DMA completion via ordinary PVR_ID read. */
    (void)bus_read_cb(&g_bus, PVR_ID, 4u);
    const uint64_t t1 = hyb_now_ticks();
    out->sq_drain_ns = hyb_ticks_to_ns(t1 - t0, ctx->cntfrq_hz);

    uint32_t got_tail  = mmio[FES_SH4_MMIO_COH_SQ_TAIL / 4u];
    uint32_t got_words = bus_read_cb(&g_bus, TA_WORD_COUNT, 4u);
    uint32_t got_csum  = bus_read_cb(&g_bus, TA_CHECKSUM, 4u);
    uint32_t got_cst   = mmio[FES_SH4_MMIO_COH_STATUS / 4u];
    g_diag_reg = mmio[FES_SH4_MMIO_COH_DIAG / 4u];
    g_diag_t64 = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);

    out->ta_words = got_words;
    out->ta_csum_got = got_csum;
    out->ta_csum_exp = exp_csum;
    out->_pad = got_cst;

    if ((got_tail - base_tail) != DC_HYB_SQ_BURSTS ||
        got_words != (DC_HYB_SQ_BURSTS * 8u) ||
        got_csum != exp_csum ||
        (got_cst & FES_SH4_COH_STATUS_FAULT) != 0u) {
        out->err_code = 31u;
        return 0;
    }
    out->sq_ok = 1u;
    return 1;
}

static void hyb_bringup_run(fes_routine_ctx_t *ctx) {
    dc_hyb_state_t *st = hyb_shared_state(ctx);
    if (!ctx || !st) {
        return;
    }
    if (!g_done_once) {
        g_done_once = 1u;
        st->status = DC_HYB_STATUS_RUN;
        int ok = 1;
        ok = run_jit_check(ctx, st) && ok;
        ok = run_irq_doorbell_check(ctx, st) && ok;
        ok = run_sq_ring_check(ctx, st) && ok;
        st->status = ok ? DC_HYB_STATUS_PASS : DC_HYB_STATUS_FAIL;

        char msg[320];
        char *p = msg;
        p = app_str(p, ok ? "DC_HYBRID_SILICON PASS" : "DC_HYBRID_SILICON FAIL");
        p = app_str(p, " jit_ok="); p = app_u64(p, st->jit_ok);
        p = app_str(p, " jit_ns="); p = app_u64(p, st->jit_ns);
        p = app_str(p, " irq_ok="); p = app_u64(p, st->irq_ok);
        p = app_str(p, " irq_ns="); p = app_u64(p, st->irq_wake_ns);
        p = app_str(p, " sq_ok=");  p = app_u64(p, st->sq_ok);
        p = app_str(p, " sq_ns=");  p = app_u64(p, st->sq_drain_ns);
        p = app_str(p, " words=");  p = app_u64(p, st->ta_words);
        p = app_str(p, " csum=");   p = app_hex32(p, st->ta_csum_got);
        p = app_str(p, " exp=");    p = app_hex32(p, st->ta_csum_exp);
        p = app_str(p, " cst=");    p = app_hex32(p, st->_pad);
        p = app_str(p, " err=");    p = app_u64(p, st->err_code);
        *p++ = '\n';
        hyb_log(ctx, msg, (uint32_t)(p - msg));

        p = msg;
        p = app_str(p, "DC_HYBRID_DIAG cst0="); p = app_hex32(p, g_diag_cst0);
        p = app_str(p, " cst1=");               p = app_hex32(p, g_diag_cst1);
        p = app_str(p, " w1=");                 p = app_u64(p, g_diag_w1);
        p = app_str(p, " c1=");                 p = app_hex32(p, g_diag_c1);
        p = app_str(p, " exp1=");               p = app_hex32(p, g_diag_exp1);
        p = app_str(p, " t1=");                 p = app_u64(p, g_diag_t1);
        p = app_str(p, " fb=");                 p = app_u64(p, g_diag_fb);
        p = app_str(p, " t64=");                p = app_u64(p, g_diag_t64);
        *p++ = '\n';
        hyb_log(ctx, msg, (uint32_t)(p - msg));

        p = msg;
        p = app_str(p, "DC_HYBRID_DIAG2 b0="); p = app_hex32(p, g_diag2_b0);
        p = app_str(p, " b1=");               p = app_hex32(p, g_diag2_b1);
        p = app_str(p, " chgb=");             p = app_u64(p, g_diag_chg_b);
        p = app_str(p, " chgv=");             p = app_hex32(p, g_diag2_chg);
        p = app_str(p, " d=");                p = app_hex32(p, g_diag_reg);
        *p++ = '\n';
        hyb_log(ctx, msg, (uint32_t)(p - msg));
    }

    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
#if defined(__aarch64__)
        __asm__ volatile("yield" ::: "memory");
#else
        break;
#endif
    }
}

static void hyb_presenter_run(fes_routine_ctx_t *ctx) {
    if (!ctx || !ctx->host || !ctx->host->scanout_present) {
        return;
    }
    dc_hyb_state_t *st = hyb_shared_state(ctx);
    uint32_t slot = fes_presenter_back_slot(ctx, 0u);
    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
        slot = fes_presenter_back_slot(ctx, slot);
        uint32_t *fb = (uint32_t *)ctx->scanout_slots[slot & 1u];
        if (fb) {
            uint32_t status = st ? __atomic_load_n(&st->status, __ATOMIC_ACQUIRE) : DC_HYB_STATUS_IDLE;
            uint32_t bg = (status == DC_HYB_STATUS_PASS) ? 0xFF0B3D1Eu :
                          (status == DC_HYB_STATUS_FAIL) ? 0xFF4A0E0Eu : 0xFF0F2547u;
            for (uint32_t i = 0u; i < 1280u * 720u; ++i) {
                fb[i] = bg;
            }
            if (st) {
                st->pres_frames += 1u;
            }
            /* Lossless 12-word (24-pixel) machine-readable telemetry footer at row 719,
             * pixels 0..23 (matching appcore_bench.c's RGB pixel encoding). */
            {
                const uint32_t words[12] = {
                    DC_HYB_STATE_MAGIC,
                    status,
                    st ? st->jit_ok : 0u,
                    st ? st->irq_ok : 0u,
                    st ? st->sq_ok : 0u,
                    st ? st->err_code : 0u,
                    st ? (uint32_t)st->jit_ns : 0u,
                    st ? (uint32_t)st->irq_wake_ns : 0u,
                    st ? (uint32_t)st->sq_drain_ns : 0u,
                    st ? st->ta_words : 0u,
                    st ? st->ta_csum_got : 0u,
                    st ? st->pres_frames : 0u,
                };
                uint32_t *footer = fb + 719u * 1280u;
                for (uint32_t k = 0u; k < 12u; ++k) {
                    const uint32_t w = words[k];
                    footer[k * 2u]      = 0xFF000000u | (((w >> 24) & 0xFFu) << 16) | (((w >> 16) & 0xFFu) << 8);
                    footer[k * 2u + 1u] = 0xFF000000u | (((w >> 8)  & 0xFFu) << 16) |  (w & 0xFFu);
                }
            }
            if (ctx->host->scanout_present(slot & 1u, 0u) == 0) {
                slot = fes_presenter_back_slot(ctx, slot ^ 1u);
            }
        }
#if defined(__aarch64__)
        for (volatile uint32_t d = 0u; d < 200000u; ++d) { }
#else
        break;
#endif
    }
}

static void hyb_quiesce(fes_routine_ctx_t *ctx) {
    (void)ctx;
}

static const fes_routine_vtable_t g_bringup_vt = {
    FES_APPCORE_ABI_VERSION, 0u, hyb_init, hyb_bringup_run, 0, hyb_quiesce, 0,
};
static const fes_routine_vtable_t g_presenter_vt = {
    FES_APPCORE_ABI_VERSION, 0u, hyb_init, hyb_presenter_run, 0, hyb_quiesce, 0,
};

FES_APPCORE_EXPORT("sh4_hybrid_bringup", g_bringup_vt);
FES_APPCORE_EXPORT("dc_hybrid_presenter", g_presenter_vt);
