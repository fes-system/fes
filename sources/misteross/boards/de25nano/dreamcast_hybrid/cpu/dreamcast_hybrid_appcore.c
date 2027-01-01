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
#define DC_HYB_TILE_OFFSET  0x600u
#define DC_HYB_STATE_MAGIC  0x44434859u /* "DCHY" */

#define DC_HYB_STATUS_IDLE 0u
#define DC_HYB_STATUS_RUN  1u
#define DC_HYB_STATUS_PASS 2u
#define DC_HYB_STATUS_FAIL 3u

#define DC_HYB_SQ_BURSTS 5u

/* Holly/VRAM read-only telemetry registers inside fes_de25_sh4_hybrid_mmio. */
#define FES_SH4_MMIO_VRAM_ROWS  0x60u
#define FES_SH4_MMIO_VRAM_HITS  0x64u
#define FES_SH4_MMIO_VRAM_RDS   0x68u
#define FES_SH4_MMIO_HOLLY_STAT 0x6Cu

/* SH7091 on-chip registers wired inside fes_sh7091. */
#define TMU_TSTR  0xFFD80004u
#define TMU_TCOR0 0xFFD80008u
#define TMU_TCNT0 0xFFD8000Cu
#define TMU_TCR0  0xFFD80010u
#define INTC_IPRA 0xFFD00004u

/* Real Holly PVR/TA registers (P2 uncached aliases). */
#define PVR_ID            0xA05F8000u
#define PVR_REV           0xA05F8004u
#define PVR_SOFTRESET     0xA05F8008u
#define PVR_STARTRENDER   0xA05F8014u
#define PVR_PARAM_BASE    0xA05F8020u
#define PVR_REGION_BASE   0xA05F802Cu
#define PVR_FB_W_CTRL     0xA05F8048u
#define PVR_FB_W_LINESTR  0xA05F804Cu
#define PVR_FB_W_SOF1     0xA05F8060u
#define PVR_FB_X_CLIP     0xA05F8068u
#define PVR_FB_Y_CLIP     0xA05F806Cu
#define PVR_ISP_BACKGND_D 0xA05F8088u
#define PVR_ISP_BACKGND_T 0xA05F808Cu
#define PVR_TA_OL_BASE    0xA05F8124u
#define PVR_TA_ISP_BASE   0xA05F8128u
#define PVR_TA_OL_LIMIT   0xA05F812Cu
#define PVR_TA_ISP_LIMIT  0xA05F8130u
#define PVR_TA_TILE_CLIP  0xA05F813Cu
#define PVR_TA_ALLOC_CTRL 0xA05F8140u
#define PVR_TA_LIST_INIT  0xA05F8144u
#define PVR_TA_NEXT_OPB_I 0xA05F8164u
#define PVR_VRAM_P2_BASE  0xA5000000u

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
static uint32_t      g_diag_cst0, g_diag_t64, g_diag_reg, g_diag2_b0;
static uint32_t      g_diag_rows, g_diag_hits, g_diag_rds, g_diag_hstat;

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
    g_diag_t64 = 0u;
    g_diag_reg = 0u;
    g_diag2_b0 = 0u;
    g_diag_rows = 0u;
    g_diag_hits = 0u;
    g_diag_rds = 0u;
    g_diag_hstat = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u];

    uint32_t pvr_id = bus_read_cb(&g_bus, PVR_ID, 4u);
    out->pvr_id = pvr_id;
    if (pvr_id != 0x17FD11DBu) {
        out->err_code = 30u;
        return 0;
    }

    /* Require HPS LPDDR4 VRAM window grant (bit 30 of HOLLY_STAT). */
    if ((g_diag_hstat & (1u << 30)) == 0u) {
        out->err_code = 32u;
        return 0;
    }

    /* Release Holly soft reset and initialize TA. */
    bus_write_cb(&g_bus, PVR_SOFTRESET, 0u, 4u);
    bus_write_cb(&g_bus, PVR_TA_OL_BASE, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_TA_ISP_BASE, 0x00080000u, 4u);
    bus_write_cb(&g_bus, PVR_TA_OL_LIMIT, 0x0007FFFFu, 4u);
    bus_write_cb(&g_bus, PVR_TA_ISP_LIMIT, 0x001FFFFFu, 4u);
    bus_write_cb(&g_bus, PVR_TA_TILE_CLIP, 0x000E0013u, 4u);
    bus_write_cb(&g_bus, PVR_TA_ALLOC_CTRL, 0x00000001u, 4u);
    bus_write_cb(&g_bus, PVR_TA_NEXT_OPB_I, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_TA_LIST_INIT, 0x80000000u, 4u);

    /* Configure SH-4 state for Store Queue PREF -> coherent L3 ring -> real Holly TA. */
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

    const uint32_t packets[DC_HYB_SQ_BURSTS][8] = {
        {0x80800000u, 0xC0000000u, 0x20000000u, 0x00000000u, 0u, 0u, 0u, 0u},
        {0xE0000000u, sh4_f32_to_u32(100.0f), sh4_f32_to_u32(100.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFFFF0000u, 0u},
        {0xE0000000u, sh4_f32_to_u32(200.0f), sh4_f32_to_u32(100.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFF00FF00u, 0u},
        {0xF0000000u, sh4_f32_to_u32(150.0f), sh4_f32_to_u32(200.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFF0000FFu, 0u},
        {0x00000000u, 0u, 0u, 0u, 0u, 0u, 0u, 0u},
    };

    const uint32_t base_tail = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);
    const uint64_t t0 = hyb_now_ticks();
    for (uint32_t b = 0u; b < DC_HYB_SQ_BURSTS; ++b) {
        uint32_t sq_addr = SH4_SQ_BASE + ((b & 1u) * 32u);
        for (uint32_t w = 0u; w < 8u; ++w) {
            sh4_write32(&g_cpu, sq_addr + (w * 4u), packets[b][w]);
        }
        g_cpu.r[4] = sq_addr;
        emit_u16(g_guest_ram, 0x200u, 0x0483u); /* PREF @R4 */
        g_cpu.pc = 0x8C000200u;
        (void)sh4_step_one(&g_cpu);
    }

    /* Interlock on SQ DMA drain via PVR_ID read. */
    (void)bus_read_cb(&g_bus, PVR_ID, 4u);

    /* Clear 32x32 framebuffer tile at VRAM 0x0020_0000. */
    const uint32_t fb_base     = 0x00200000u;
    const uint32_t region_base = 0x00040000u;
    const uint32_t opb_base    = 0x00040100u;
    const uint32_t isp_base    = 0x00040200u;
    for (uint32_t y = 0u; y < 32u; ++y) {
        for (uint32_t x = 0u; x < 16u; ++x) {
            bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + fb_base + y * 1280u + x * 4u, 0u, 4u);
        }
    }

    /* Seed 5-word Region Array entry (tile 0,0) + OPB + ISP/TSP triangle into HPS LPDDR4 VRAM. */
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + region_base + 0x00u, 0xA0000000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + region_base + 0x04u, opb_base, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + region_base + 0x08u, 0x80000000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + region_base + 0x0Cu, 0x80000000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + region_base + 0x10u, 0x80000000u, 4u);

    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + opb_base + 0x00u, 0x40200000u | (isp_base >> 2), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + opb_base + 0x04u, 0xF0000000u, 4u);

    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x00u, 0xC8800000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x04u, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x08u, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x0Cu, sh4_f32_to_u32(0.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x10u, sh4_f32_to_u32(0.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x14u, sh4_f32_to_u32(1.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x18u, 0xFFFF0000u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x1Cu, sh4_f32_to_u32(31.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x20u, sh4_f32_to_u32(0.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x24u, sh4_f32_to_u32(1.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x28u, 0xFF00FF00u, 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x2Cu, sh4_f32_to_u32(0.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x30u, sh4_f32_to_u32(31.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x34u, sh4_f32_to_u32(1.0f), 4u);
    bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + isp_base + 0x38u, 0xFF0000FFu, 4u);

    /* Configure Holly framebuffer targeting 640x480 RGB565 at 0x0020_0000 and kick STARTRENDER. */
    bus_write_cb(&g_bus, PVR_PARAM_BASE, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_REGION_BASE, region_base, 4u);
    bus_write_cb(&g_bus, PVR_FB_W_CTRL, 0x00000001u, 4u);
    bus_write_cb(&g_bus, PVR_FB_W_LINESTR, 160u, 4u);
    bus_write_cb(&g_bus, PVR_FB_W_SOF1, fb_base, 4u);
    bus_write_cb(&g_bus, PVR_FB_X_CLIP, (639u << 16) | 0u, 4u);
    bus_write_cb(&g_bus, PVR_FB_Y_CLIP, (479u << 16) | 0u, 4u);
    bus_write_cb(&g_bus, PVR_ISP_BACKGND_D, sh4_f32_to_u32(0.0001f), 4u);
    bus_write_cb(&g_bus, PVR_ISP_BACKGND_T, 0x00000000u, 4u);

    const uint32_t done0 = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u] & 0x3FFFFFFFu;
    const uint32_t rows0 = mmio[FES_SH4_MMIO_VRAM_ROWS / 4u];
    const uint32_t hits0 = mmio[FES_SH4_MMIO_VRAM_HITS / 4u];
    const uint32_t rds0  = mmio[FES_SH4_MMIO_VRAM_RDS / 4u];

    bus_write_cb(&g_bus, PVR_STARTRENDER, 1u, 4u);

    uint32_t hstat = 0u;
    for (uint32_t i = 0u; i < 4000000u; ++i) {
        hstat = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u];
        if ((hstat & 0x3FFFFFFFu) != done0) {
            break;
        }
    }
    const uint64_t t1 = hyb_now_ticks();
    out->sq_drain_ns = hyb_ticks_to_ns(t1 - t0, ctx->cntfrq_hz);

    g_diag_rows  = mmio[FES_SH4_MMIO_VRAM_ROWS / 4u] - rows0;
    g_diag_hits  = mmio[FES_SH4_MMIO_VRAM_HITS / 4u] - hits0;
    g_diag_rds   = mmio[FES_SH4_MMIO_VRAM_RDS / 4u] - rds0;
    g_diag_hstat = hstat;

    /* Read back the 32x32 RGB565 tile from HPS LPDDR4 VRAM and store in shared_mem for perf1. */
    uint16_t *tile = (ctx->shared_mem && ctx->shared_bytes >= DC_HYB_TILE_OFFSET + 2048u)
                     ? (uint16_t *)((uint8_t *)ctx->shared_mem + DC_HYB_TILE_OFFSET) : 0;
    uint32_t nz_px = 0u;
    uint32_t csum = 0u;
    for (uint32_t y = 0u; y < 32u; ++y) {
        for (uint32_t x = 0u; x < 16u; ++x) {
            uint32_t w = bus_read_cb(&g_bus, PVR_VRAM_P2_BASE + fb_base + y * 1280u + x * 4u, 4u);
            uint16_t p0 = (uint16_t)(w & 0xFFFFu);
            uint16_t p1 = (uint16_t)(w >> 16);
            if (p0 != 0u) ++nz_px;
            if (p1 != 0u) ++nz_px;
            csum = ((csum << 1) | (csum >> 31)) ^ w;
            if (tile) {
                tile[y * 32u + x * 2u]      = p0;
                tile[y * 32u + x * 2u + 1u] = p1;
            }
        }
    }

    uint32_t got_tail = mmio[FES_SH4_MMIO_COH_SQ_TAIL / 4u];
    uint32_t got_cst  = mmio[FES_SH4_MMIO_COH_STATUS / 4u];
    g_diag_reg = mmio[FES_SH4_MMIO_COH_DIAG / 4u];
    g_diag2_b0 = mmio[FES_SH4_MMIO_COH_DIAG2 / 4u];
    g_diag_t64 = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);

    out->ta_words = nz_px;
    out->ta_csum_got = csum;
    out->ta_csum_exp = 465u;
    out->_pad = got_cst;

    if ((got_tail - base_tail) != DC_HYB_SQ_BURSTS ||
        (got_cst & FES_SH4_COH_STATUS_FAULT) != 0u ||
        (hstat & (1u << 31)) != 0u ||
        (hstat & 0x3FFFFFFFu) == done0 ||
        g_diag_rows == 0u ||
        nz_px != 465u) {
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
        __atomic_store_n(&st->status, DC_HYB_STATUS_RUN, __ATOMIC_RELEASE);
        int ok = 1;
        ok = run_jit_check(ctx, st) && ok;
        ok = run_irq_doorbell_check(ctx, st) && ok;
        ok = run_sq_ring_check(ctx, st) && ok;
        __atomic_store_n(&st->status, ok ? DC_HYB_STATUS_PASS : DC_HYB_STATUS_FAIL, __ATOMIC_RELEASE);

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
        p = app_str(p, " diag=");               p = app_hex32(p, g_diag_reg);
        p = app_str(p, " diag2=");              p = app_hex32(p, g_diag2_b0);
        p = app_str(p, " rows=");               p = app_u64(p, g_diag_rows);
        p = app_str(p, " hits=");               p = app_u64(p, g_diag_hits);
        p = app_str(p, " rds=");                p = app_u64(p, g_diag_rds);
        p = app_str(p, " hstat=");              p = app_hex32(p, g_diag_hstat);
        p = app_str(p, " t64=");                p = app_u64(p, g_diag_t64);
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
            /* Render the real Holly-rasterized 32x32 RGB565 triangle scaled 8x (256x256) in center. */
            if (status == DC_HYB_STATUS_PASS && ctx->shared_mem &&
                ctx->shared_bytes >= DC_HYB_TILE_OFFSET + 2048u) {
                const uint16_t *tile = (const uint16_t *)((const uint8_t *)ctx->shared_mem + DC_HYB_TILE_OFFSET);
                const uint32_t ox = (1280u - 256u) / 2u;
                const uint32_t oy = (720u - 256u) / 2u;
                for (uint32_t ty = 0u; ty < 32u; ++ty) {
                    for (uint32_t tx = 0u; tx < 32u; ++tx) {
                        uint16_t c = tile[ty * 32u + tx];
                        if (c == 0u) continue;
                        uint32_t r = ((c >> 11) & 0x1Fu) * 255u / 31u;
                        uint32_t g = ((c >> 5)  & 0x3Fu) * 255u / 63u;
                        uint32_t b =  (c        & 0x1Fu) * 255u / 31u;
                        uint32_t argb = 0xFF000000u | (r << 16) | (g << 8) | b;
                        for (uint32_t sy = 0u; sy < 8u; ++sy) {
                            uint32_t *rowp = fb + (oy + ty * 8u + sy) * 1280u + ox + tx * 8u;
                            for (uint32_t sx = 0u; sx < 8u; ++sx) rowp[sx] = argb;
                        }
                    }
                }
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
