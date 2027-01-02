/* SPDX-License-Identifier: GPL-3.0-or-later */
#ifndef FES_SH4_BRIDGE_H
#define FES_SH4_BRIDGE_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/*
 * Dreamcast SH-4 hybrid AppCore <-> FPGA bridge contract (ADR 0020).
 *
 * Plane 1a (LWH2F MMIO @ ctx->mmio_core, 64 KiB page):
 *   Cold/moderate-rate Holly, AICA, Maple, G1, G2 register accesses.
 * Plane 2b (Tier B coherent L3 arena @ ctx->coherent_mem):
 *   - Cache-line 0: FPGA -> ARM status/IRQ mirror (LDAXR + WFE doorbell).
 *   - Cache-lines 1..N: Lock-free SPSC Store Queue -> TA 32 B burst ring.
 */

/* LWH2F MMIO register offsets (32-bit word accesses). */
#define FES_SH4_MMIO_ADDR      0x00u /* Guest physical address */
#define FES_SH4_MMIO_WDATA     0x04u /* Write payload */
#define FES_SH4_MMIO_CTRL      0x08u /* Launch/control word */
#define FES_SH4_MMIO_RDATA     0x0Cu /* Read payload */
#define FES_SH4_MMIO_STATUS    0x10u /* Busy/error/IRQ status */
#define FES_SH4_MMIO_CYCLE_LO  0x14u /* FPGA cycle counter low 32 bits */
#define FES_SH4_MMIO_CYCLE_HI  0x18u /* FPGA cycle counter high 32 bits */
#define FES_SH4_MMIO_SQ_FLUSH  0x1Cu /* Launch 32 B Store Queue burst from SQ_BUF[0..7] to ADDR */
#define FES_SH4_MMIO_SQ_BUF0    0x20u /* 8 x 32-bit SQ payload staging words (0x20..0x3C) */
#define FES_SH4_MMIO_IRQ_ACK    0x40u /* Write bit 0 to pulse irq_ack for 1 cycle */
#define FES_SH4_MMIO_COH_KICK   0x44u /* Write sq_head to kick autonomous coherent-L3 SQ DMA */
#define FES_SH4_MMIO_COH_CTRL   0x48u /* Coherent DMA control (enable/doorbell/clear/reset) */
#define FES_SH4_MMIO_COH_STATUS 0x4Cu /* Coherent DMA status & drained burst count */
#define FES_SH4_MMIO_COH_SQ_TAIL 0x50u /* Autonomous consumer tail index (RO) */
#define FES_SH4_MMIO_COH_SEQ    0x54u /* Autonomous doorbell sequence counter (RO) */
#define FES_SH4_MMIO_COH_DIAG   0x58u /* Fault counters: [27:24] first_state, [23:16] db, [15:8] tail, [7:0] rd */
#define FES_SH4_MMIO_COH_DIAG2  0x5Cu /* RD diag: [31:24] sq_w0[7:0], [23:16] fault_we, [11:8] max_addr, [7:0] last_we */
#define FES_SH4_MMIO_HOLLY_ROWS   0x60u /* Holly VRAM window row fetch count (RO) */
#define FES_SH4_MMIO_HOLLY_HITS   0x64u /* Holly VRAM window cache hit count (RO) */
#define FES_SH4_MMIO_HOLLY_RDS    0x68u /* Holly VRAM window read count (RO) */
#define FES_SH4_MMIO_HOLLY_STAT   0x6Cu /* [31] fault, [30] grant_valid, [29:0] frame_done_count (RO) */
#define FES_SH4_MMIO_AUDIO_PUSH   0x70u /* Push signed 16-bit PCM @ 48 kHz (WO) */
#define FES_SH4_MMIO_AUDIO_STATUS 0x74u /* PCM FIFO fill level [9:0] (RO) */
#define FES_SH4_MMIO_DISP_FB_ADDR 0x78u /* Holly FB_R_SOF1/address [23:0] (RO) */
#define FES_SH4_MMIO_DISP_FB_CTRL 0x7Cu /* Holly FB_R_CTRL [31:0] (RO) */
#define FES_SH4_MMIO_DISP_FB_SIZE 0x80u /* Holly FB_R_SIZE [31:0] (RO) */
#define FES_SH4_MMIO_DISP_VO_INFO 0x84u /* [24] field_number, [23:0] border_color (RO) */
#define FES_SH4_MMIO_HOLLY_EVENT  0x88u /* Pulse holly_normal_event[21:0] for 1 cycle (WO) */

#define FES_SH4_MMIO_CTRL_GO       (1u << 0)
#define FES_SH4_MMIO_CTRL_WRITE    (1u << 1)
#define FES_SH4_MMIO_CTRL_SIZE_B   (0u << 2)
#define FES_SH4_MMIO_CTRL_SIZE_W   (1u << 2)
#define FES_SH4_MMIO_CTRL_SIZE_L   (2u << 2)

#define FES_SH4_MMIO_STATUS_BUSY        (1u << 0)
#define FES_SH4_MMIO_STATUS_ERR         (1u << 1)
#define FES_SH4_MMIO_STATUS_IRQ_PENDING (1u << 2)

#define FES_SH4_COH_CTRL_ENABLE         (1u << 0)
#define FES_SH4_COH_CTRL_FORCE_DOORBELL (1u << 1)
#define FES_SH4_COH_CTRL_CLEAR_FAULT    (1u << 2)
#define FES_SH4_COH_CTRL_RESET_RING     (1u << 3)

#define FES_SH4_COH_STATUS_DMA_BUSY     (1u << 0)
#define FES_SH4_COH_STATUS_FAULT        (1u << 1)
#define FES_SH4_COH_STATUS_ENABLED      (1u << 2)
#define FES_SH4_COH_STATUS_SQ_PENDING   (1u << 3)

/* Tier B coherent arena layout. */
#define FES_SH4_COHERENT_MAGIC       0x53483443u /* "SH4C" */
#define FES_SH4_COHERENT_VERSION     1u
#define FES_SH4_SQ_RING_CAPACITY     256u        /* Power of two */
#define FES_SH4_SQ_RING_MASK         (FES_SH4_SQ_RING_CAPACITY - 1u)

#define FES_SH4_COH_FLAG_IRQ_VALID   (1u << 0)
#define FES_SH4_COH_FLAG_DMA_ACTIVE  (1u << 1)
#define FES_SH4_COH_FLAG_RESET_REQ   (1u << 2)

/* One 64-byte cache-line Store Queue burst entry (TA polygon / VRAM write). */
typedef struct fes_sh4_sq_entry {
    uint32_t dst_addr; /* Target physical address (32-byte aligned) */
    uint32_t _pad[7];
    uint32_t words[8]; /* 32-byte Store Queue payload */
} fes_sh4_sq_entry_t;

/*
 * Tier B coherent L3 shared structure (16 KiB + 256 B header).
 * Each producer/consumer index occupies its own 64-byte cache line to prevent
 * false sharing between Cortex-A76 (perf0) and the FPGA ACE5-Lite master.
 */
typedef struct fes_sh4_coherent {
    /* Cache-line 0 (0x00): FPGA -> ARM status/IRQ mirror (doorbell on seq). */
    uint32_t magic;            /* 0x00: FES_SH4_COHERENT_MAGIC */
    uint32_t version;          /* 0x04: FES_SH4_COHERENT_VERSION */
    uint32_t seq;              /* 0x08: Monotonic counter bumped by FPGA on update */
    uint32_t holly_irq_level;  /* 0x0C: 0..15 encoded SH-4 IRL level */
    uint32_t holly_irq_event;  /* 0x10: Interrupt exception code / pending mask */
    uint32_t vblank_count;     /* 0x14: Incremented by FPGA on Holly VBlank */
    uint32_t ta_done_count;    /* 0x18: Incremented by FPGA on TA list complete */
    uint32_t dma_busy;         /* 0x1C: Non-zero while Holly/AICA/G1 DMA active */
    uint32_t flags;            /* 0x20: FES_SH4_COH_FLAG_* */
    uint32_t _pad0[7];         /* 0x24..0x3F */

    /* Cache-line 1 (0x40): ARM producer index for SQ burst ring. */
    uint32_t sq_head;          /* 0x40 */
    uint32_t sq_drops;         /* 0x44: Incremented if ring full during try_push */
    uint32_t _pad1[14];        /* 0x48..0x7F */

    /* Cache-line 2 (0x80): FPGA consumer index for SQ burst ring. */
    uint32_t sq_tail;          /* 0x80 */
    uint32_t _pad2[15];        /* 0x84..0xBF */

    /* Cache-line 3 (0xC0): Reserved / ARM telemetry. */
    uint32_t arm_pc_sample;    /* 0xC0 */
    uint32_t arm_jit_blocks;   /* 0xC4 */
    uint32_t arm_sq_pushed;    /* 0xC8 */
    uint32_t _pad3[13];        /* 0xCC..0xFF */

    /* 0x100: 256 * 64 B = 16 KiB Store Queue burst ring. */
    fes_sh4_sq_entry_t sq_ring[FES_SH4_SQ_RING_CAPACITY];
} fes_sh4_coherent_t;

#if defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
_Static_assert(sizeof(fes_sh4_sq_entry_t) == 64u, "SQ entry must be one cache line");
_Static_assert(sizeof(fes_sh4_coherent_t) == 0x100u + (FES_SH4_SQ_RING_CAPACITY * 64u),
               "coherent arena layout mismatch");
#endif

/* Lock-free SPSC push of one 32-byte Store Queue burst into coherent L3 ring. */
static inline int fes_sh4_sq_try_push(fes_sh4_coherent_t *coh,
                                      uint32_t dst_addr,
                                      const uint32_t words[8]) {
    if (!coh || !words) {
        return -1;
    }
    uint32_t head = __atomic_load_n(&coh->sq_head, __ATOMIC_RELAXED);
    uint32_t tail = __atomic_load_n(&coh->sq_tail, __ATOMIC_ACQUIRE);
    if ((head - tail) >= FES_SH4_SQ_RING_CAPACITY) {
        __atomic_fetch_add(&coh->sq_drops, 1u, __ATOMIC_RELAXED);
        return -1;
    }
    fes_sh4_sq_entry_t *slot = &coh->sq_ring[head & FES_SH4_SQ_RING_MASK];
    slot->dst_addr = dst_addr & 0xFFFFFFE0u;
    for (uint32_t i = 0u; i < 8u; ++i) {
        slot->words[i] = words[i];
    }
    __atomic_store_n(&coh->sq_head, head + 1u, __ATOMIC_RELEASE);
    __atomic_fetch_add(&coh->arm_sq_pushed, 1u, __ATOMIC_RELAXED);
    return 0;
}

/*
 * Submit one 32-byte Store Queue burst through the plane-1a MMIO bridge
 * registers (ADDR + SQ_BUF[0..7] + SQ_FLUSH). Returns 0 on submit, -1 if busy.
 */
static inline int fes_sh4_mmio_submit_sq(
    void (*reg_write)(void *user, uint32_t byte_off, uint32_t val),
    uint32_t (*reg_read)(void *user, uint32_t byte_off),
    void *user,
    uint32_t dst_addr,
    const uint32_t words[8],
    uint32_t max_polls)
{
    if (!reg_write || !reg_read || !words) {
        return -1;
    }
    uint32_t ready = 0u;
    for (uint32_t i = 0u; i < max_polls; ++i) {
        if (!(reg_read(user, FES_SH4_MMIO_STATUS) & FES_SH4_MMIO_STATUS_BUSY)) {
            ready = 1u;
            break;
        }
    }
    if (!ready) {
        return -1;
    }
    reg_write(user, FES_SH4_MMIO_ADDR, dst_addr & 0xFFFFFFE0u);
    for (uint32_t w = 0u; w < 8u; ++w) {
        reg_write(user, FES_SH4_MMIO_SQ_BUF0 + (w * 4u), words[w]);
    }
    reg_write(user, FES_SH4_MMIO_SQ_FLUSH, 1u);
    return 0;
}

#ifdef __cplusplus
}
#endif

#endif /* FES_SH4_BRIDGE_H */
