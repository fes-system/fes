/* SPDX-License-Identifier: GPL-3.0-or-later */
#include "fes_appcore.h"
#include "fes_sh4_bridge.h"
#include "sh4_jit_arm64.h"
#include "sh4_state.h"

#include <stdint.h>

/*
 * Dreamcast SH-4 hybrid AppCore entry point (fes.appcore.v1, ADR 0020).
 *
 * Slot topology (recommended):
 *   Core 0 (eff1) : FesOS / Linux host + GDI media service
 *   perf0  (A76)  : "sh4_hybrid" (exclusive, jit_bytes >= 1 MiB, Tier B coherent arena)
 *   perf1  (A76)  : hdmi_scanout (or custom presenter)
 *   eff0   (A55)  : usb_input + audio_fifo
 */

typedef struct sh4_runtime {
    sh4_state_t    cpu;
    sh4_jit_ctx_t  jit;
    int            jit_ready;
    int            coh_dma_enabled;
    uint32_t       last_coh_seq;
    volatile uint32_t *mmio;
} sh4_runtime_t;

static sh4_runtime_t g_rt;

static int mmio_wait_idle(sh4_runtime_t *rt) {
    for (uint32_t i = 0u; i < 65536u; ++i) {
        if (rt->coh_dma_enabled) {
            uint32_t cst = rt->mmio[FES_SH4_MMIO_COH_STATUS / 4u];
            if (cst & (FES_SH4_COH_STATUS_DMA_BUSY | FES_SH4_COH_STATUS_SQ_PENDING)) {
                continue;
            }
        }
        if (!(rt->mmio[FES_SH4_MMIO_STATUS / 4u] & FES_SH4_MMIO_STATUS_BUSY)) {
            return 1;
        }
    }
    return 0;
}

static uint32_t mmio_bus_read(void *user, uint32_t phys_addr, uint32_t size) {
    sh4_runtime_t *rt = (sh4_runtime_t *)user;
    if (!rt || !rt->mmio || !mmio_wait_idle(rt)) {
        return 0u;
    }
    uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                       (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                      FES_SH4_MMIO_CTRL_SIZE_L;
    rt->mmio[FES_SH4_MMIO_ADDR / 4u] = phys_addr;
    rt->mmio[FES_SH4_MMIO_CTRL / 4u] = FES_SH4_MMIO_CTRL_GO | sz_bits;
    if (!mmio_wait_idle(rt)) {
        return 0u;
    }
    return rt->mmio[FES_SH4_MMIO_RDATA / 4u];
}

static void mmio_bus_write(void *user, uint32_t phys_addr, uint32_t value, uint32_t size) {
    sh4_runtime_t *rt = (sh4_runtime_t *)user;
    if (!rt || !rt->mmio || !mmio_wait_idle(rt)) {
        return;
    }
    uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                       (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                      FES_SH4_MMIO_CTRL_SIZE_L;
    rt->mmio[FES_SH4_MMIO_ADDR / 4u]  = phys_addr;
    rt->mmio[FES_SH4_MMIO_WDATA / 4u] = value;
    rt->mmio[FES_SH4_MMIO_CTRL / 4u]  = FES_SH4_MMIO_CTRL_GO | FES_SH4_MMIO_CTRL_WRITE | sz_bits;
    (void)mmio_wait_idle(rt);
}

static uint32_t mmio_reg_read(void *user, uint32_t byte_off) {
    sh4_runtime_t *rt = (sh4_runtime_t *)user;
    return rt->mmio[byte_off / 4u];
}

static void mmio_reg_write(void *user, uint32_t byte_off, uint32_t val) {
    sh4_runtime_t *rt = (sh4_runtime_t *)user;
    rt->mmio[byte_off / 4u] = val;
}

static void mmio_sq_flush(void *user, uint32_t dst_addr, const uint32_t words[8]) {
    sh4_runtime_t *rt = (sh4_runtime_t *)user;
    if (!rt || !rt->mmio || !words) {
        return;
    }
    fes_sh4_coherent_t *coh = rt->cpu.coherent;
    if (coh) {
        if (rt->coh_dma_enabled) {
            uint32_t head = __atomic_load_n(&coh->sq_head, __ATOMIC_ACQUIRE);
            rt->mmio[FES_SH4_MMIO_COH_KICK / 4u] = head;
            /* Backpressure before the ring fills so subsequent PREF pushes never drop. */
            for (uint32_t i = 0u; i < 65536u; ++i) {
                uint32_t tail = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);
                if ((head - tail) < (FES_SH4_SQ_RING_CAPACITY - 1u)) {
                    break;
                }
            }
            return;
        }
        /* Drain pending coherent-ring entries through ADDR + SQ_BUF[0..7] + SQ_FLUSH. */
        for (;;) {
            uint32_t tail = __atomic_load_n(&coh->sq_tail, __ATOMIC_RELAXED);
            uint32_t head = __atomic_load_n(&coh->sq_head, __ATOMIC_ACQUIRE);
            if (tail == head) {
                break;
            }
            const fes_sh4_sq_entry_t *e = &coh->sq_ring[tail & FES_SH4_SQ_RING_MASK];
            if (fes_sh4_mmio_submit_sq(mmio_reg_write, mmio_reg_read, rt,
                                       e->dst_addr, e->words, 65536u) != 0) {
                break;
            }
            __atomic_store_n(&coh->sq_tail, tail + 1u, __ATOMIC_RELEASE);
        }
        return;
    }
    (void)fes_sh4_mmio_submit_sq(mmio_reg_write, mmio_reg_read, rt,
                                 dst_addr, words, 65536u);
}

static void poll_coherent_irq(sh4_runtime_t *rt) {
    fes_sh4_coherent_t *coh = rt->cpu.coherent;
    if (!coh) {
        return;
    }
    uint32_t flags = __atomic_load_n(&coh->flags, __ATOMIC_ACQUIRE);
    if (flags & FES_SH4_COH_FLAG_IRQ_VALID) {
        rt->cpu.pending_irq_level = __atomic_load_n(&coh->holly_irq_level, __ATOMIC_RELAXED);
        rt->cpu.pending_irq_event = __atomic_load_n(&coh->holly_irq_event, __ATOMIC_RELAXED);
    } else {
        rt->cpu.pending_irq_level = 0u;
        rt->cpu.pending_irq_event = 0u;
    }
}

static void sh4_sleep_wait(void *user) {
    sh4_runtime_t *rt = (sh4_runtime_t *)user;
    if (!rt || !rt->cpu.coherent || !rt->jit.app_ctx) {
        return;
    }
    fes_sh4_coherent_t *coh = rt->cpu.coherent;
    uint32_t new_seq = fes_coherent_wait_change32(&coh->seq, rt->last_coh_seq, rt->jit.app_ctx->stop_req);
    rt->last_coh_seq = new_seq;
    poll_coherent_irq(rt);
}

static int sh4_appcore_init(fes_routine_ctx_t *ctx) {
    if (!ctx || ctx->abi_version != FES_APPCORE_ABI_VERSION) {
        return -1;
    }
    sh4_runtime_t *rt = &g_rt;
    rt->mmio = ctx->mmio_core;
    rt->jit_ready = 0;
    rt->coh_dma_enabled = 0;
    rt->last_coh_seq = 0u;

    rt->cpu.ram = (ctx->hps_window_mem && ctx->hps_window_bytes >= SH4_RAM_SIZE)
        ? (uint8_t *)ctx->hps_window_mem : 0;
    rt->cpu.ram_size = rt->cpu.ram ? SH4_RAM_SIZE : 0u;
    rt->cpu.bios = 0;
    rt->cpu.bios_size = 0u;

    if (ctx->coherent_mem && ctx->coherent_bytes >= sizeof(fes_sh4_coherent_t)) {
        fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)ctx->coherent_mem;
        if (coh->magic == FES_SH4_COHERENT_MAGIC && coh->version == FES_SH4_COHERENT_VERSION) {
            rt->cpu.coherent = coh;
            rt->last_coh_seq = __atomic_load_n(&coh->seq, __ATOMIC_ACQUIRE);
        } else {
            rt->cpu.coherent = coh;
        }
    } else {
        rt->cpu.coherent = 0;
    }

    if (rt->mmio && rt->cpu.coherent &&
        ctx->mmio_core_bytes >= (uint64_t)(FES_SH4_MMIO_COH_SEQ + 4u)) {
        rt->mmio[FES_SH4_MMIO_COH_CTRL / 4u] = FES_SH4_COH_CTRL_ENABLE;
        if (rt->mmio[FES_SH4_MMIO_COH_STATUS / 4u] & FES_SH4_COH_STATUS_ENABLED) {
            rt->coh_dma_enabled = 1;
        }
    }

    rt->cpu.read_cb = mmio_bus_read;
    rt->cpu.write_cb = mmio_bus_write;
    rt->cpu.sq_flush_cb = mmio_sq_flush;
    rt->cpu.sleep_cb = sh4_sleep_wait;
    rt->cpu.bus_user = rt;

    sh4_reset(&rt->cpu);

    rt->jit.app_ctx = ctx;
    if (ctx->scratch_mem && ctx->scratch_bytes >= sh4_jit_scratch_bytes(rt->cpu.ram_size) &&
        ctx->jit_rw && ctx->jit_rx && ctx->jit_bytes >= 4096u) {
        if (sh4_jit_init(&rt->jit, ctx, &rt->cpu, ctx->scratch_mem, ctx->scratch_bytes) == 0) {
            rt->jit_ready = 1;
        }
    }
    return 0;
}

static void sh4_appcore_run(fes_routine_ctx_t *ctx) {
    sh4_runtime_t *rt = &g_rt;
    if (!ctx) {
        return;
    }
    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
        poll_coherent_irq(rt);
        int rc = rt->jit_ready ? sh4_jit_step_block(&rt->jit, &rt->cpu)
                               : sh4_step_one(&rt->cpu);
        if (rt->cpu.coherent) {
            __atomic_store_n(&rt->cpu.coherent->arm_pc_sample, rt->cpu.pc, __ATOMIC_RELAXED);
        }
        if (rc == SH4_STEP_HALTED || rc == SH4_STEP_UNHANDLED) {
            break;
        }
        if (rc == SH4_STEP_SLEEP && !rt->cpu.coherent) {
            break;
        }
    }
}

static void sh4_appcore_quiesce(fes_routine_ctx_t *ctx) {
    (void)ctx;
    sh4_runtime_t *rt = &g_rt;
    if (rt->jit_ready) {
        sh4_jit_flush(&rt->jit);
    }
}

static void sh4_appcore_on_irq(fes_routine_ctx_t *ctx, uint32_t fpga_irq_line) {
    (void)ctx;
    sh4_runtime_t *rt = &g_rt;
    poll_coherent_irq(rt);
    if (rt->cpu.pending_irq_level == 0u && fpga_irq_line > 0u) {
        rt->cpu.pending_irq_level = (fpga_irq_line <= 15u) ? fpga_irq_line : 15u;
        rt->cpu.pending_irq_event = 0x200u + (fpga_irq_line << 5);
    }
}

static const fes_routine_vtable_t g_sh4_vt = {
    FES_APPCORE_ABI_VERSION,
    0u,
    sh4_appcore_init,
    sh4_appcore_run,
    0,
    sh4_appcore_quiesce,
    sh4_appcore_on_irq,
};

FES_APPCORE_EXPORT("sh4_hybrid", g_sh4_vt);
