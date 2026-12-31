/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * Reference hybrid core routine exercising fes.appcore.v1 Tier A + Tier B coupling:
 *   - Core-private 64 KiB MMIO page ("FAP1" magic, 64-bit cycle counter, mailbox, IRQ)
 *   - hps_window_slice shared DDR transform
 *   - Async SPSC MediaRing request/response
 *   - Direct FPGA IRQ -> on_irq() W1C acknowledgment
 *   - Tier B coherent arena (256 KiB): in-place XOR transform + delayed doorbell
 *     wakeup via fes_coherent_wait_change32()
 */
#include "fes_appcore.h"

#include <stdint.h>

#define MMIO_MAGIC      0
#define MMIO_VERSION    1
#define MMIO_CYC_LO     2
#define MMIO_CYC_HI     3
#define MMIO_REG0       4
#define MMIO_REG1       5
#define MMIO_REG2       6
#define MMIO_REG3       7
#define MMIO_ACCUM      8
#define MMIO_IRQ_CTRL   9

#define MMIO_COH_CMD          16
#define MMIO_COH_STATUS       17
#define MMIO_COH_OFFSET       18
#define MMIO_COH_DELAY_CYCLES 19
#define MMIO_COH_ARG          20
#define MMIO_COH_ISSUE_CYC_LO 21

#define SHARED_IRQ_CNT  0
#define SHARED_MEDIA_OK 1
#define SHARED_STEP_CNT 2
#define SHARED_LAST_CYC 3
#define SHARED_COH_OK   4

static int demo_init(fes_routine_ctx_t *ctx) {
    if (!ctx || !ctx->mmio_core || !ctx->shared_mem || !ctx->hps_window_mem) {
        return -1;
    }
    if (ctx->mmio_core[MMIO_MAGIC] != 0x46415031u || ctx->mmio_core[MMIO_VERSION] != 1u) {
        return -2;
    }
    uint32_t *shared = (uint32_t *)ctx->shared_mem;
    shared[SHARED_IRQ_CNT] = 0;
    shared[SHARED_MEDIA_OK] = 0;
    shared[SHARED_STEP_CNT] = 0;
    shared[SHARED_LAST_CYC] = 0;
    shared[SHARED_COH_OK] = 0;

    /* Enable FPGA IRQ line. */
    ctx->mmio_core[MMIO_IRQ_CTRL] = 1u;
    if (ctx->host && ctx->host->log_utf8) {
        ctx->host->log_utf8("INIT_OK", 7u);
    }
    return 0;
}

static uint32_t demo_step(fes_routine_ctx_t *ctx, uint64_t now_cntpct) {
    (void)now_cntpct;
    uint32_t *shared = (uint32_t *)ctx->shared_mem;
    uint32_t *win = (uint32_t *)ctx->hps_window_mem;
    uint32_t step_idx = shared[SHARED_STEP_CNT];

    /* Read coherent 64-bit FPGA cycle timestamp (low read latches high). */
    uint32_t cyc_lo = ctx->mmio_core[MMIO_CYC_LO];
    uint32_t cyc_hi = ctx->mmio_core[MMIO_CYC_HI];
    (void)cyc_hi;
    shared[SHARED_LAST_CYC] = cyc_lo;

    /* Drive hardware accumulator mailbox from hps_window_mem[0..3]. */
    ctx->mmio_core[MMIO_REG0] = win[0];
    ctx->mmio_core[MMIO_REG1] = win[1];
    ctx->mmio_core[MMIO_REG2] = win[2];
    ctx->mmio_core[MMIO_REG3] = win[3];
    win[4] = ctx->mmio_core[MMIO_ACCUM];

    /* Submit one MediaRing READ on step 0 and poll completion. */
    if (step_idx == 0u && ctx->host && ctx->host->media_try_submit) {
        fes_media_req_t req;
        req.unit = 0u;
        req.op = FES_MEDIA_OP_READ;
        req.lba_or_offset = 128u;
        req.len = 64u;
        req.shared_buf_offset = 0x100u;
        req.tag = 0x55aau;
        (void)ctx->host->media_try_submit(&req);
    }
    if (ctx->host && ctx->host->media_try_poll) {
        fes_media_resp_t resp;
        if (ctx->host->media_try_poll(&resp) && resp.tag == 0x55aau && resp.status == 0) {
            shared[SHARED_MEDIA_OK] = resp.bytes_transferred;
        }
    }

    /* Pulse FPGA IRQ (keep enable bit 0 set, set trigger bit 2). */
    if (step_idx == 1u) {
        ctx->mmio_core[MMIO_IRQ_CTRL] = 5u;
    }

    /* Step 2: Exercise Tier B coherent arena XOR transform + delayed WFE doorbell. */
    if (step_idx == 2u && ctx->coherent_mem && ctx->coherent_bytes >= 256u) {
        volatile uint32_t *coh = (volatile uint32_t *)ctx->coherent_mem;
        uint32_t i;
        for (i = 0; i < 16u; ++i) {
            coh[i] = 0x10203000u + i;
        }
        /* Wait for FPGA XOR transform at offset 0 via MMIO trigger + WFE hook. */
        ctx->mmio_core[MMIO_COH_OFFSET] = 0u;
        ctx->mmio_core[MMIO_COH_ARG] = 0x5a5a5a5au;
        ctx->mmio_core[MMIO_COH_CMD] = 4u;
        uint32_t transformed = fes_coherent_wait_change32(&coh[0], 0x10203000u, ctx->stop_req);
        if (transformed != (0x10203000u ^ 0x5a5a5a5au)) {
            shared[SHARED_COH_OK] = 0xbad00001u;
            return FES_STEP_DID_WORK;
        }
        /* Now arm delayed doorbell write to offset 0x40 (word 16..31). */
        coh[16 + 14] = 0u;
        coh[16 + 15] = 0u;
        ctx->mmio_core[MMIO_COH_OFFSET] = 64u;
        ctx->mmio_core[MMIO_COH_DELAY_CYCLES] = 12u;
        ctx->mmio_core[MMIO_COH_ARG] = 0x0000c0deu;
        ctx->mmio_core[MMIO_COH_CMD] = 3u;
        uint32_t db_magic = fes_coherent_wait_change32(&coh[16 + 15], 0u, ctx->stop_req);
        if (db_magic == 0x4442454cu && coh[16 + 14] == 0x0000c0deu) {
            shared[SHARED_COH_OK] = 1u;
        } else {
            shared[SHARED_COH_OK] = 0xbad00002u;
        }
    }

    shared[SHARED_STEP_CNT] = step_idx + 1u;
    return FES_STEP_DID_WORK;
}

static void demo_quiesce(fes_routine_ctx_t *ctx) {
    if (ctx && ctx->mmio_core) {
        ctx->mmio_core[MMIO_IRQ_CTRL] = 2u; /* disable + W1C */
    }
}

static void demo_on_irq(fes_routine_ctx_t *ctx, uint32_t fpga_irq_line) {
    (void)fpga_irq_line;
    uint32_t *shared = (uint32_t *)ctx->shared_mem;
    /* W1C irq_pending while keeping irq_enable=1. */
    ctx->mmio_core[MMIO_IRQ_CTRL] = 3u;
    shared[SHARED_IRQ_CNT] += 1u;
}

static const fes_routine_vtable_t g_demo_vtable = {
    FES_APPCORE_ABI_VERSION,
    0u,
    demo_init,
    0,
    demo_step,
    demo_quiesce,
    demo_on_irq,
};

FES_APPCORE_EXPORT("hybrid_demo", g_demo_vtable);
