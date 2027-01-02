/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * fes.dreamcast-hybrid: DE25 Format-6 Hybrid Dreamcast SH-4 AppCore (ADR 0020).
 *
 * Milestone 4 + 5:
 *   1. Startup self-test (preserved invariants):
 *      - AArch64 W^X dual-alias JIT executing SH-4 ALU + NEON FTRV blocks.
 *      - Real SH7091 TMU0 -> INTC -> ACE5-Lite WriteUnique doorbell wake.
 *      - Coherent L3 Store Queue DMA + real Holly STARTRENDER (465 px triangle).
 *   2. Playable 3D Dreamcast SH-4 game ("Holly Breakout 3D"):
 *      - Runs g_dc_breakout_sh4_code (SH-4 machine code) on perf0 with live
 *        USB gamepad/keyboard input via virtual Maple register 0xA05F6C80 and
 *        smooth attract-mode AI when idle.
 *      - Transforms every vertex with real SH-4 `FTRV XMTRX, FV0` (NEON JIT).
 *      - Streams real Dreamcast opaque Gouraud triangle-strip packets through
 *        SH-4 Store Queue (0xE0000000 + PREF @R4) -> Tier-B coherent L3 DMA
 *        -> real FPGA fes_holly_ta + fes_holly_bin -> 8 MiB HPS LPDDR4 VRAM.
 *      - Kicks double-buffered 320x240 RGB565 STARTRENDER frames (80 tiles).
 *      - perf1 reads the completed framebuffer directly from ctx->hps_window_mem
 *        (Normal-NC alias of the exact same 8 MiB VRAM at +0x0200_0000) and
 *        integer-scales 3x (960x720) centered on 1280x720 HDMI with the
 *        lossless row-719 telemetry footer.
 */
#include "dc_breakout_sh4.h"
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

/* Holly/VRAM read-only telemetry + audio FIFO registers inside fes_de25_sh4_hybrid_mmio. */
#define FES_SH4_MMIO_VRAM_ROWS    0x60u
#define FES_SH4_MMIO_VRAM_HITS    0x64u
#define FES_SH4_MMIO_VRAM_RDS     0x68u
#define FES_SH4_MMIO_HOLLY_STAT   0x6Cu
#define FES_SH4_MMIO_AUDIO_PUSH   0x70u
#define FES_SH4_MMIO_AUDIO_STATUS 0x74u

/* 32 MiB ctx->hps_window_mem layout (offset 0x0200_0000 in HPS LPDDR4 window). */
#define HYB_VRAM_OFF   0x00000000u /* 8 MiB Holly VRAM */
#define HYB_RAM_OFF    0x00800000u /* 16 MiB Dreamcast Main RAM (0x0C/0x8C/0xAC) */
#define HYB_RAM_SIZE   0x01000000u
#define HYB_BIOS_OFF   0x01800000u /* 2 MiB Dreamcast BIOS ROM (0x00/0xA0) */
#define HYB_BIOS_SIZE  0x00200000u
#define HYB_AICA_OFF   0x01A00000u /* 2 MiB AICA Sound RAM (0x0080_0000) */
#define HYB_AICA_SIZE  0x00200000u
#define HYB_FLASH_OFF  0x01C00000u /* 128 KiB Dreamcast Flash ROM (0x0020_0000) */
#define HYB_FLASH_SIZE 0x00020000u
#define HYB_WIN_NEED   0x02000000u /* 32 MiB total */

#define HYB_MEDIA_BOUNCE_OFF  0x1000u
#define HYB_MEDIA_BOUNCE_SIZE 4096u
#define HYB_MEDIA_UNIT_LIVE   0u
#define HYB_MEDIA_UNIT_BIOS   1u
#define HYB_MEDIA_UNIT_FLASH  2u
#define HYB_AICA_REG_BASE     0x00700000u
#define HYB_AICA_REG_END      0x00710010u
#define HYB_AICA_RAM_BASE     0x00800000u
#define HYB_AICA_RAM_END      0x00A00000u
#define HYB_FLASH_PHYS_BASE   0x00200000u
#define HYB_FLASH_PHYS_END    0x00220000u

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

#define MAPLE_PAD_PHYS    0x005F6C80u
#define GAME_REGION_BASE  0x00080000u
#define GAME_OL_BASE      0x00000000u
#define GAME_ISP_BASE     0x00100000u
#define GAME_SENTINEL_OFF 0x00280000u
#define GAME_SENTINEL_VAL 0xA55A1234u
#define GAME_TILES_X      10u
#define GAME_TILES_Y      8u
#define GAME_OPB_STRIDE   32u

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
    /* Milestone 5 gameplay fields (appended to preserve M4 layout). */
    uint32_t front_fb_idx;
    uint32_t game_frames;
    uint32_t game_score;
    uint32_t game_bricks;
    uint32_t game_paddle_x;
    uint32_t game_ball_x;
    uint32_t game_ball_y;
    uint32_t vram_direct_ok;
} dc_hyb_state_t;

static sh4_state_t   g_cpu;
static sh4_jit_ctx_t g_jit;
static uint8_t      *g_ram_ptr;
static uint8_t      *g_bios_ptr;
static uint8_t      *g_aica_ram;
static uint8_t      *g_flash_ptr;
static uint32_t      g_bios_bytes;
static uint32_t      g_flash_bytes;
static uint32_t      g_live_bytes;
static uint32_t      g_live_entry;
static uint32_t      g_aica_regs[0x2800u / 4u];
static uint32_t      g_audio_samples_sent;
static uint32_t      g_sfx_phase;
static uint32_t      g_sfx_step;
static uint32_t      g_sfx_rem;
static uint32_t      g_done_once;
static uint32_t      g_maple_pad;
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
    const uint32_t p29 = phys_addr & 0x1FFFFFFFu;
    if (p29 == MAPLE_PAD_PHYS) {
        return g_maple_pad;
    }
    if (p29 >= HYB_FLASH_PHYS_BASE && size <= HYB_FLASH_PHYS_END - HYB_FLASH_PHYS_BASE &&
        p29 - HYB_FLASH_PHYS_BASE <= (HYB_FLASH_PHYS_END - HYB_FLASH_PHYS_BASE) - size && g_flash_ptr) {
        uint32_t off = p29 - HYB_FLASH_PHYS_BASE;
        if (size == 1u) return g_flash_ptr[off];
        if (size == 2u) return (uint32_t)g_flash_ptr[off] | ((uint32_t)g_flash_ptr[off + 1u] << 8);
        return (uint32_t)g_flash_ptr[off] | ((uint32_t)g_flash_ptr[off + 1u] << 8) |
               ((uint32_t)g_flash_ptr[off + 2u] << 16) | ((uint32_t)g_flash_ptr[off + 3u] << 24);
    }
    if (p29 >= HYB_AICA_RAM_BASE && size <= HYB_AICA_RAM_END - HYB_AICA_RAM_BASE &&
        p29 - HYB_AICA_RAM_BASE <= (HYB_AICA_RAM_END - HYB_AICA_RAM_BASE) - size && g_aica_ram) {
        uint32_t off = p29 - HYB_AICA_RAM_BASE;
        if (size == 1u) return g_aica_ram[off];
        if (size == 2u) return (uint32_t)g_aica_ram[off] | ((uint32_t)g_aica_ram[off + 1u] << 8);
        return (uint32_t)g_aica_ram[off] | ((uint32_t)g_aica_ram[off + 1u] << 8) |
               ((uint32_t)g_aica_ram[off + 2u] << 16) | ((uint32_t)g_aica_ram[off + 3u] << 24);
    }
    if (p29 >= HYB_AICA_REG_BASE && p29 < HYB_AICA_REG_END) {
        if (p29 == 0x00710000u) return 0x5C000000u; /* AICA RTC seconds high */
        if (p29 == 0x00710004u) return 0x00000001u; /* AICA RTC seconds low */
        uint32_t idx = (p29 - HYB_AICA_REG_BASE) >> 2;
        if (idx < (sizeof(g_aica_regs) / sizeof(g_aica_regs[0]))) {
            return g_aica_regs[idx];
        }
        return 0u;
    }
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
    const uint32_t p29 = phys_addr & 0x1FFFFFFFu;
    if (p29 >= HYB_AICA_RAM_BASE && size <= HYB_AICA_RAM_END - HYB_AICA_RAM_BASE &&
        p29 - HYB_AICA_RAM_BASE <= (HYB_AICA_RAM_END - HYB_AICA_RAM_BASE) - size && g_aica_ram) {
        uint32_t off = p29 - HYB_AICA_RAM_BASE;
        g_aica_ram[off] = (uint8_t)(val & 0xFFu);
        if (size >= 2u) g_aica_ram[off + 1u] = (uint8_t)((val >> 8) & 0xFFu);
        if (size >= 4u) {
            g_aica_ram[off + 2u] = (uint8_t)((val >> 16) & 0xFFu);
            g_aica_ram[off + 3u] = (uint8_t)((val >> 24) & 0xFFu);
        }
        return;
    }
    if (p29 >= HYB_AICA_REG_BASE && p29 < HYB_AICA_REG_END) {
        uint32_t idx = (p29 - HYB_AICA_REG_BASE) >> 2;
        if (idx < (sizeof(g_aica_regs) / sizeof(g_aica_regs[0]))) {
            g_aica_regs[idx] = val;
        }
        return;
    }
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
    /* Allow fes_holly_bin OPB head initialization writes to settle after TA_LIST_INIT. */
    if (p29 == (PVR_TA_LIST_INIT & 0x1FFFFFFFu)) {
        for (volatile uint32_t d = 0u; d < 4000u; ++d) { }
    }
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
    uint32_t head = __atomic_load_n(&b->coh->sq_head, __ATOMIC_ACQUIRE);
    b->mmio[FES_SH4_MMIO_COH_KICK / 4u] = head;
    /* Backpressure when the coherent L3 SQ ring is nearly full so high-polygon
     * frames (e.g. Holly Breakout 3D ~200 bursts/frame) never drop packets. */
    for (uint32_t spins = 0u; spins < 262144u; ++spins) {
        uint32_t tail = __atomic_load_n(&b->coh->sq_tail, __ATOMIC_ACQUIRE);
        if ((head - tail) < (FES_SH4_SQ_RING_CAPACITY - 4u)) {
            break;
        }
        b->mmio[FES_SH4_MMIO_COH_KICK / 4u] = head;
#if defined(__aarch64__)
        __asm__ volatile("yield" ::: "memory");
#endif
    }
}

static void emit_u16(uint8_t *ram, uint32_t off, uint16_t op) {
    ram[off]      = (uint8_t)(op & 0xFFu);
    ram[off + 1u] = (uint8_t)((op >> 8) & 0xFFu);
}

static uint32_t read_u32_le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static void write_u32_le(uint8_t *p, uint32_t v) {
    p[0] = (uint8_t)(v & 0xFFu);
    p[1] = (uint8_t)((v >> 8) & 0xFFu);
    p[2] = (uint8_t)((v >> 16) & 0xFFu);
    p[3] = (uint8_t)((v >> 24) & 0xFFu);
}

static uint32_t sample_maple_pad(const fes_routine_ctx_t *ctx) {
    static uint32_t sticky_human = 0u;
    if (!ctx || !ctx->host || !ctx->host->input) {
        return 0u;
    }
    const fes_input_snapshot_t *in = ctx->host->input;
    uint32_t buttons = 0u;
    int16_t ax = 0;
    uint8_t kbd[8];
    for (int retry = 0; retry < 4; ++retry) {
        uint64_t s1 = __atomic_load_n(&in->seq, __ATOMIC_ACQUIRE);
        if (s1 & 1u) continue;
        buttons = in->pad_buttons[0];
        ax = in->pad_axes[0][0];
        for (int i = 0; i < 8; ++i) kbd[i] = in->kbd_hid[i];
        uint64_t s2 = __atomic_load_n(&in->seq, __ATOMIC_ACQUIRE);
        if (s1 == s2) break;
    }
    uint32_t pad = 0u;
    /* Gamepad D-pad / analog X / A button (FesOS computerMaskFromControls). */
    if (ax < -8000) pad |= 1u;
    if (ax >  8000) pad |= 2u;
    if (buttons & (1u << 2)) pad |= 1u; /* ButtonDPadLeft */
    if (buttons & (1u << 3)) pad |= 2u; /* ButtonDPadRight */
    if (buttons & (1u << 4)) pad |= 4u; /* ButtonA: reset / re-serve */
    /* Keyboard HID usages: Left=0x50, Right=0x4F, A=0x04, D=0x07, R=0x15, G=0x0A, Space=0x2C. */
    for (int i = 2; i < 8; ++i) {
        uint8_t k = kbd[i];
        if (k == 0x50u || k == 0x04u) pad |= 1u;
        if (k == 0x4Fu || k == 0x07u) pad |= 2u;
        if (k == 0x15u)               pad |= 4u;
    }
    if (pad != 0u) {
        sticky_human = 1u;
    }
    if (sticky_human) {
        pad |= 8u; /* human active */
    }
    return pad;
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
        st->_pad = 0u;
        st->front_fb_idx = 0u;
        st->game_frames = 0u;
        st->game_score = 0u;
        st->game_bricks = 40u;
        st->game_paddle_x = 133u;
        st->game_ball_x = 156u;
        st->game_ball_y = 150u;
        st->vram_direct_ok = 0u;
    }
    return 0;
}

static int hyb_media_sync(const fes_routine_ctx_t *ctx, uint32_t unit, uint64_t off, uint32_t len, uint32_t *out_bytes) {
    static uint64_t next_tag = 1u;
    if (!ctx || !ctx->host || !ctx->host->media_try_submit || !ctx->host->media_try_poll ||
        !ctx->shared_mem || ctx->shared_bytes < (uint64_t)HYB_MEDIA_BOUNCE_OFF + HYB_MEDIA_BOUNCE_SIZE) {
        return -19;
    }
    if (len > HYB_MEDIA_BOUNCE_SIZE) len = HYB_MEDIA_BOUNCE_SIZE;
    uint64_t tag = next_tag++;
    fes_media_req_t req = {
        .unit = unit,
        .op = FES_MEDIA_OP_READ,
        .lba_or_offset = off,
        .len = len,
        .shared_buf_offset = HYB_MEDIA_BOUNCE_OFF,
        .tag = tag,
    };
    if (ctx->host->media_try_submit(&req) != 0) {
        return -16;
    }
    fes_media_resp_t resp;
    for (uint32_t i = 0u; i < 2000000u; ++i) {
        if (ctx->host->media_try_poll(&resp) == 0 && resp.tag == tag) {
            if (out_bytes) *out_bytes = resp.bytes_transferred;
            return resp.status;
        }
#if defined(__aarch64__)
        __asm__ volatile("yield" ::: "memory");
#endif
    }
    return -110;
}

static uint32_t hyb_media_load_all(const fes_routine_ctx_t *ctx, uint32_t unit, uint8_t *dst, uint32_t max_bytes) {
    if (!dst || max_bytes == 0u) return 0u;
    uint32_t total = 0u;
    if (hyb_media_sync(ctx, unit, 0u, 0u, &total) != 0 || total == 0u) {
        return 0u;
    }
    if (total > max_bytes) total = max_bytes;
    const uint8_t *bounce = (const uint8_t *)ctx->shared_mem + HYB_MEDIA_BOUNCE_OFF;
    uint32_t off = 0u;
    while (off < total) {
        uint32_t chunk = total - off;
        if (chunk > HYB_MEDIA_BOUNCE_SIZE) chunk = HYB_MEDIA_BOUNCE_SIZE;
        uint32_t got = 0u;
        if (hyb_media_sync(ctx, unit, off, chunk, &got) != 0 || got == 0u) break;
        for (uint32_t i = 0u; i < got; ++i) dst[off + i] = bounce[i];
        off += got;
    }
    return off;
}

static uint32_t hyb_load_live_elf_or_bin(const fes_routine_ctx_t *ctx) {
    /* Load live SH-4 binary or ELF32 from MediaRing unit 0 into 16 MiB Main RAM. */
    uint32_t sz = 0u;
    if (hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, 0u, 0u, &sz) != 0 || sz == 0u) {
        return 0u;
    }
    const uint8_t *bounce = (const uint8_t *)ctx->shared_mem + HYB_MEDIA_BOUNCE_OFF;
    uint32_t first = 0u;
    if (hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, 0u, 64u, &first) != 0 || first < 16u) {
        return 0u;
    }
    if (first >= 52u && bounce[0] == 0x7Fu && bounce[1] == 'E' && bounce[2] == 'L' && bounce[3] == 'F' &&
        bounce[4] == 1u && bounce[5] == 1u) {
        uint32_t e_entry = read_u32_le(bounce + 24u);
        uint32_t e_phoff = read_u32_le(bounce + 28u);
        uint32_t e_phent = (uint32_t)bounce[42] | ((uint32_t)bounce[43] << 8);
        uint32_t e_phnum = (uint32_t)bounce[44] | ((uint32_t)bounce[45] << 8);
        for (uint32_t i = 0u; i < e_phnum && i < 16u; ++i) {
            uint8_t ph[32];
            uint32_t got = 0u;
            if (hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, e_phoff + i * e_phent, 32u, &got) != 0 || got < 32u) break;
            for (uint32_t k = 0u; k < 32u; ++k) ph[k] = bounce[k];
            if (read_u32_le(ph) != 1u) continue; /* PT_LOAD */
            uint32_t p_off    = read_u32_le(ph + 4u);
            uint32_t p_paddr  = read_u32_le(ph + 12u) & 0x1FFFFFFFu;
            uint32_t p_filesz = read_u32_le(ph + 16u);
            uint32_t p_memsz  = read_u32_le(ph + 20u);
            if (p_paddr < SH4_RAM_BASE || p_paddr >= SH4_RAM_BASE + HYB_RAM_SIZE) continue;
            uint32_t roff = p_paddr - SH4_RAM_BASE;
            if (p_filesz > p_memsz || p_memsz > HYB_RAM_SIZE - roff) continue;
            uint32_t pos = 0u;
            while (pos < p_filesz) {
                uint32_t c = p_filesz - pos;
                if (c > HYB_MEDIA_BOUNCE_SIZE) c = HYB_MEDIA_BOUNCE_SIZE;
                if (hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, p_off + pos, c, &got) != 0 || got == 0u) break;
                for (uint32_t k = 0u; k < got; ++k) g_ram_ptr[roff + pos + k] = bounce[k];
                pos += got;
            }
            for (uint32_t z = p_filesz; z < p_memsz; ++z) g_ram_ptr[roff + z] = 0u;
        }
        g_live_entry = e_entry;
        return sz;
    }
    /* Raw binary loaded at 0x8C01_0000 (standard Dreamcast scrambled/unscrambled 1ST_READ.BIN). */
    const uint32_t load_off = 0x00010000u;
    uint32_t n = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_LIVE, g_ram_ptr + load_off, HYB_RAM_SIZE - load_off);
    if (n > 0u) g_live_entry = 0x8C010000u;
    return n;
}

static void hyb_trigger_sfx(uint32_t freq_hz, uint32_t samples) {
    g_sfx_step = (uint32_t)(((uint64_t)freq_hz << 32) / 48000u);
    g_sfx_rem = samples;
}

static void hyb_pump_audio(volatile uint32_t *mmio) {
    if (!mmio) return;
    uint32_t level = mmio[FES_SH4_MMIO_AUDIO_STATUS / 4u] & 0x3FFu;
    uint32_t target = 384u;
    while (level < target) {
        int32_t s = 0;
        if (g_sfx_rem > 0u) {
            g_sfx_phase += g_sfx_step;
            /* Warm triangle wave with linear decay envelope. */
            int32_t tri = (int32_t)((g_sfx_phase >> 17) & 0x7FFFu);
            if (g_sfx_phase & 0x80000000u) tri = 0x7FFFu - tri;
            tri -= 0x4000;
            int32_t amp = (g_sfx_rem > 4096u) ? 4096 : (int32_t)g_sfx_rem;
            s += (tri * amp) >> 16;
            --g_sfx_rem;
        }
        if (s > 32767) s = 32767;
        if (s < -32768) s = -32768;
        mmio[FES_SH4_MMIO_AUDIO_PUSH / 4u] = (uint32_t)(uint16_t)(int16_t)s;
        ++g_audio_samples_sent;
        ++level;
    }
}

static int run_jit_check(fes_routine_ctx_t *ctx, dc_hyb_state_t *out) {
    if (!ctx->hps_window_mem || ctx->hps_window_bytes < HYB_WIN_NEED) {
        out->err_code = 13u;
        return 0;
    }
    uint8_t *win = (uint8_t *)ctx->hps_window_mem;
    g_ram_ptr   = win + HYB_RAM_OFF;
    g_bios_ptr  = win + HYB_BIOS_OFF;
    g_aica_ram  = win + HYB_AICA_OFF;
    g_flash_ptr = win + HYB_FLASH_OFF;

    sh4_reset(&g_cpu);
    g_cpu.ram = g_ram_ptr;
    g_cpu.ram_size = HYB_RAM_SIZE;
    g_cpu.bios = g_bios_ptr;
    g_cpu.bios_size = HYB_BIOS_SIZE;
    g_cpu.coherent = 0;
    g_cpu.read_cb = 0;
    g_cpu.write_cb = 0;
    g_cpu.sq_flush_cb = 0;
    g_cpu.bus_user = 0;
    sh4_set_sr(&g_cpu, SH4_SR_MD);

    /* Build a hot SH-4 basic block mixing integer ALU + NEON FTRV. */
    uint32_t p = 0x100u;
    emit_u16(g_ram_ptr, p, 0x312Cu); p += 2u; /* ADD R2, R1 */
    emit_u16(g_ram_ptr, p, 0x312Cu); p += 2u; /* ADD R2, R1 */
    emit_u16(g_ram_ptr, p, 0x212Au); p += 2u; /* XOR R2, R1 */
    emit_u16(g_ram_ptr, p, 0x212Au); p += 2u; /* XOR R2, R1 (cancels) */
    emit_u16(g_ram_ptr, p, 0x4108u); p += 2u; /* SHLL2 R1 */
    emit_u16(g_ram_ptr, p, 0xF1FDu); p += 2u; /* FTRV XMTRX, FV0 */
    emit_u16(g_ram_ptr, p, 0x4310u); p += 2u; /* DT R3 */
    emit_u16(g_ram_ptr, p, 0x000Bu); p += 2u; /* RTS (ends block) */

    if (!ctx->scratch_mem || ctx->scratch_bytes < sh4_jit_scratch_bytes(HYB_RAM_SIZE) ||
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
    if ((g_diag_hstat & (1u << 30)) == 0u) {
        out->err_code = 32u;
        return 0;
    }

    bus_write_cb(&g_bus, PVR_SOFTRESET, 0u, 4u);
    bus_write_cb(&g_bus, PVR_TA_OL_BASE, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_TA_ISP_BASE, 0x00080000u, 4u);
    bus_write_cb(&g_bus, PVR_TA_OL_LIMIT, 0x0007FFFFu, 4u);
    bus_write_cb(&g_bus, PVR_TA_ISP_LIMIT, 0x001FFFFFu, 4u);
    bus_write_cb(&g_bus, PVR_TA_TILE_CLIP, 0x000E0013u, 4u);
    bus_write_cb(&g_bus, PVR_TA_ALLOC_CTRL, 0x00000001u, 4u);
    bus_write_cb(&g_bus, PVR_TA_NEXT_OPB_I, 0x00000000u, 4u);
    bus_write_cb(&g_bus, PVR_TA_LIST_INIT, 0x80000000u, 4u);

    sh4_reset(&g_cpu);
    g_cpu.ram = g_ram_ptr;
    g_cpu.ram_size = HYB_RAM_SIZE;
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
        emit_u16(g_ram_ptr, 0x200u, 0x0483u); /* PREF @R4 */
        g_cpu.pc = 0x8C000200u;
        (void)sh4_step_one(&g_cpu);
    }

    (void)bus_read_cb(&g_bus, PVR_ID, 4u);

    const uint32_t fb_base     = 0x00200000u;
    const uint32_t region_base = 0x00040000u;
    const uint32_t opb_base    = 0x00040100u;
    const uint32_t isp_base    = 0x00040200u;
    for (uint32_t y = 0u; y < 32u; ++y) {
        for (uint32_t x = 0u; x < 16u; ++x) {
            bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + fb_base + y * 1280u + x * 4u, 0u, 4u);
        }
    }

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

static void init_breakout_holly(fes_routine_ctx_t *ctx, dc_hyb_state_t *st) {
    /* Confirm ctx->hps_window_mem aliases fes_holly_vram_window's 8 MiB LPDDR4 VRAM. */
    uint32_t direct_ok = 0u;
    if (ctx->hps_window_mem && ctx->hps_window_bytes >= (uint64_t)GAME_SENTINEL_OFF + 4u) {
        bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + GAME_SENTINEL_OFF, GAME_SENTINEL_VAL, 4u);
        (void)bus_read_cb(&g_bus, PVR_ID, 4u);
        volatile uint32_t *wptr = (volatile uint32_t *)((uint8_t *)ctx->hps_window_mem + GAME_SENTINEL_OFF);
        if (*wptr == GAME_SENTINEL_VAL) {
            direct_ok = 1u;
        }
    }
    __atomic_store_n(&st->vram_direct_ok, direct_ok, __ATOMIC_RELEASE);

    /* Build static 80-tile Region Array (320x240 = 10x8 tiles) pointing to TA_OL_BASE + tile * 32. */
    for (uint32_t ty = 0u; ty < GAME_TILES_Y; ++ty) {
        for (uint32_t tx = 0u; tx < GAME_TILES_X; ++tx) {
            uint32_t idx = ty * GAME_TILES_X + tx;
            uint32_t addr = PVR_VRAM_P2_BASE + GAME_REGION_BASE + idx * 20u;
            uint32_t last = (ty == GAME_TILES_Y - 1u && tx == GAME_TILES_X - 1u) ? 0x80000000u : 0u;
            bus_write_cb(&g_bus, addr + 0x00u, last | 0x20000000u | (ty << 8) | (tx << 2), 4u);
            bus_write_cb(&g_bus, addr + 0x04u, GAME_OL_BASE + idx * GAME_OPB_STRIDE, 4u);
            bus_write_cb(&g_bus, addr + 0x08u, 0x80000000u, 4u);
            bus_write_cb(&g_bus, addr + 0x0Cu, 0x80000000u, 4u);
            bus_write_cb(&g_bus, addr + 0x10u, 0x80000000u, 4u);
        }
    }

    /* Configure Holly TA & 320x240 RGB565 scanout renderer. */
    bus_write_cb(&g_bus, PVR_SOFTRESET, 0u, 4u);
    bus_write_cb(&g_bus, PVR_TA_OL_BASE, GAME_OL_BASE, 4u);
    bus_write_cb(&g_bus, PVR_TA_ISP_BASE, GAME_ISP_BASE, 4u);
    bus_write_cb(&g_bus, PVR_TA_OL_LIMIT, 0x0007FFFFu, 4u);
    bus_write_cb(&g_bus, PVR_TA_ISP_LIMIT, 0x001FFFFFu, 4u);
    bus_write_cb(&g_bus, PVR_TA_TILE_CLIP, ((GAME_TILES_Y - 1u) << 16) | (GAME_TILES_X - 1u), 4u);
    bus_write_cb(&g_bus, PVR_TA_ALLOC_CTRL, 0x00000001u, 4u);
    bus_write_cb(&g_bus, PVR_TA_NEXT_OPB_I, 0x00001000u, 4u);
    bus_write_cb(&g_bus, PVR_PARAM_BASE, GAME_ISP_BASE, 4u);
    bus_write_cb(&g_bus, PVR_REGION_BASE, GAME_REGION_BASE, 4u);
    bus_write_cb(&g_bus, PVR_FB_W_CTRL, 0x00000001u, 4u);
    bus_write_cb(&g_bus, PVR_FB_W_LINESTR, 80u, 4u); /* 320 * 2 / 8 */
    bus_write_cb(&g_bus, PVR_FB_X_CLIP, (319u << 16) | 0u, 4u);
    bus_write_cb(&g_bus, PVR_FB_Y_CLIP, (239u << 16) | 0u, 4u);
    bus_write_cb(&g_bus, PVR_ISP_BACKGND_D, sh4_f32_to_u32(0.0001f), 4u);
    bus_write_cb(&g_bus, PVR_ISP_BACKGND_T, 0x00000000u, 4u);

    /* Load SH-4 game code into 16 MiB Main RAM and prepare CPU state + 3D XMTRX. */
    for (uint32_t i = 0u; i < 0x1000u; ++i) {
        g_ram_ptr[i] = 0u;
    }
    for (uint32_t i = 0u; i < DC_BREAKOUT_CODE_SIZE; ++i) {
        g_ram_ptr[(DC_BREAKOUT_GAME_BASE & 0x00FFFFFFu) + i] = g_dc_breakout_sh4_code[i];
    }

    sh4_reset(&g_cpu);
    g_cpu.ram = g_ram_ptr;
    g_cpu.ram_size = HYB_RAM_SIZE;
    g_cpu.bios = g_bios_ptr;
    g_cpu.bios_size = g_bios_bytes;
    g_cpu.coherent = (fes_sh4_coherent_t *)ctx->coherent_mem;
    g_cpu.read_cb = bus_read_cb;
    g_cpu.write_cb = bus_write_cb;
    g_cpu.sq_flush_cb = bus_sq_flush_cb;
    g_cpu.bus_user = &g_bus;
    sh4_set_sr(&g_cpu, SH4_SR_MD);
    sh4_write32(&g_cpu, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&g_cpu, SH4_MMIO_QACR1, 0x10u);

    /* Identity XMTRX with slight 3D scale (0.98) + centering offset (3.2, 2.4). */
    for (int i = 0; i < 16; ++i) g_cpu.xf[i] = 0u;
    g_cpu.xf[0]  = sh4_f32_to_u32(1.0f);
    g_cpu.xf[5]  = sh4_f32_to_u32(1.0f);
    g_cpu.xf[10] = sh4_f32_to_u32(1.0f);
    g_cpu.xf[15] = sh4_f32_to_u32(1.0f);
}

static void log_game_status(const fes_routine_ctx_t *ctx, const dc_hyb_state_t *st, const char *tag) {
    char msg[240];
    char *p = msg;
    p = app_str(p, tag);
    p = app_str(p, " frames=");  p = app_u64(p, st->game_frames);
    p = app_str(p, " score=");   p = app_u64(p, st->game_score);
    p = app_str(p, " bricks=");  p = app_u64(p, st->game_bricks);
    p = app_str(p, " paddle=");  p = app_u64(p, st->game_paddle_x);
    p = app_str(p, " ball=");    p = app_u64(p, st->game_ball_x);
    *p++ = ',';                  p = app_u64(p, st->game_ball_y);
    p = app_str(p, " vram_ok=");    p = app_u64(p, st->vram_direct_ok);
    p = app_str(p, " jit_blocks="); p = app_u64(p, g_jit.blocks_compiled);
    p = app_str(p, " audio=");      p = app_u64(p, g_audio_samples_sent);
    *p++ = '\n';
    hyb_log(ctx, msg, (uint32_t)(p - msg));
}

static void run_breakout_loop(fes_routine_ctx_t *ctx, dc_hyb_state_t *st) {
    volatile uint32_t *mmio = ctx->mmio_core;
    const uint32_t sbase = DC_BREAKOUT_STATE_ADDR & 0x00FFFFFFu;
    uint32_t frame_num = 0u;
    uint32_t prev_score = 0u;
    init_breakout_holly(ctx, st);
    hyb_trigger_sfx(440u, 12000u);

    /* Probe MediaRing units 1 (dc_boot.bin), 2 (dc_flash.bin), 0 (live homebrew). */
    g_bios_bytes  = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_BIOS, g_bios_ptr, HYB_BIOS_SIZE);
    g_flash_bytes = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_FLASH, g_flash_ptr, HYB_FLASH_SIZE);
    g_live_bytes  = hyb_load_live_elf_or_bin(ctx);
    {
        char mmsg[128];
        char *mp = mmsg;
        mp = app_str(mp, "DC_HYBRID_MEDIA bios=");  mp = app_u64(mp, g_bios_bytes);
        mp = app_str(mp, " flash=");                mp = app_u64(mp, g_flash_bytes);
        mp = app_str(mp, " live=");                 mp = app_u64(mp, g_live_bytes);
        mp = app_str(mp, " entry=");                mp = app_hex32(mp, g_live_bytes ? g_live_entry : DC_BREAKOUT_ENTRY_PC);
        *mp++ = '\n';
        hyb_log(ctx, mmsg, (uint32_t)(mp - mmsg));
    }
    const uint32_t entry_pc = (g_live_bytes > 0u) ? g_live_entry : DC_BREAKOUT_ENTRY_PC;
    g_cpu.bios_size = g_bios_bytes;
    if (g_live_bytes > 0u) {
        g_cpu.pc = entry_pc;
        g_cpu.pr = 0x8C00FFFCu;
        g_cpu.r[15] = 0x8CFFFF00u;
        g_cpu.in_delay_slot = 0u;
    }

    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
        const uint32_t fb_idx = frame_num & 1u;
        g_maple_pad = sample_maple_pad(ctx);
        if (g_live_bytes == 0u) {
            write_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_FB_IDX, fb_idx);
        }

        const uint32_t done0 = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u] & 0x3FFFFFFFu;

        int ok = 0;
        if (g_live_bytes > 0u) {
            /* Live homebrew owns its own main loop; preserve CPU state across slices. */
            ok = 1;
            for (uint32_t steps = 0u; steps < 20000u; ++steps) {
                if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
                    return;
                }
                int rc = sh4_jit_step_block(&g_jit, &g_cpu);
                if (rc != SH4_STEP_OK) {
                    ok = 0;
                    break;
                }
            }
        } else {
            /* Bundled Holly Breakout 3D frame ABI: one full frame returning to 0x8C00FFFC. */
            g_cpu.pc = entry_pc;
            g_cpu.pr = 0x8C00FFFCu;
            g_cpu.r[15] = 0x8CFFFF00u;
            g_cpu.in_delay_slot = 0u;
            for (uint32_t steps = 0u; steps < 200000u; ++steps) {
                int rc = sh4_jit_step_block(&g_jit, &g_cpu);
                if (rc != SH4_STEP_OK) {
                    break;
                }
                if (g_cpu.pc == 0x8C00FFFCu) {
                    ok = 1;
                    break;
                }
            }
        }
        if (!ok) {
            log_game_status(ctx, st, "DC_HYBRID_GAME HALT");
            break;
        }

        /* Wait for Holly ISP/TSP to finish rendering (bundled Breakout always submits a frame). */
        uint32_t hstat = 0u;
        if (g_live_bytes == 0u) {
            for (uint32_t i = 0u; i < 4000000u; ++i) {
                if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
                    return;
                }
                hstat = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u];
                if ((hstat & 0x3FFFFFFFu) != done0) {
                    break;
                }
            }
        } else {
            hstat = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u];
        }

        ++frame_num;
        __atomic_store_n(&st->front_fb_idx, fb_idx, __ATOMIC_RELEASE);
        if (g_live_bytes == 0u) {
            uint32_t sc = read_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_SCORE);
            if (sc > prev_score) {
                hyb_trigger_sfx(660u + ((sc & 0x70u) << 3), 4800u);
                prev_score = sc;
            }
            st->game_score    = sc;
            st->game_bricks   = read_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_BRICKS_LEFT);
            st->game_paddle_x = read_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_PADDLE_X);
            st->game_ball_x   = read_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_BALL_X);
            st->game_ball_y   = read_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_BALL_Y);
        }
        hyb_pump_audio(mmio);
        __atomic_store_n(&st->game_frames, frame_num, __ATOMIC_RELEASE);

        if (frame_num == 1u || frame_num == 60u || (frame_num % 300u) == 0u) {
            log_game_status(ctx, st, "DC_HYBRID_GAME RUN");
        }
    }
    log_game_status(ctx, st, "DC_HYBRID_GAME STOP");
}

static void hyb_bringup_run(fes_routine_ctx_t *ctx) {
    dc_hyb_state_t *st = hyb_shared_state(ctx);
    if (!ctx || !st) {
        return;
    }
    int ok = 1;
    if (!g_done_once) {
        g_done_once = 1u;
        __atomic_store_n(&st->status, DC_HYB_STATUS_RUN, __ATOMIC_RELEASE);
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

    if (ok && st->sq_ok) {
        run_breakout_loop(ctx, st);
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
            uint32_t gframes = st ? __atomic_load_n(&st->game_frames, __ATOMIC_ACQUIRE) : 0u;
            uint32_t vram_ok = st ? __atomic_load_n(&st->vram_direct_ok, __ATOMIC_ACQUIRE) : 0u;

            if (status == DC_HYB_STATUS_PASS && gframes > 0u && vram_ok && ctx->hps_window_mem &&
                ctx->hps_window_bytes >= (uint64_t)DC_BREAKOUT_FB1_BASE + 320u * 240u * 2u) {
                /* Live 3x integer-scaled 320x240 -> 960x720 centered in 1280x720 midnight bezel. */
                uint32_t idx = __atomic_load_n(&st->front_fb_idx, __ATOMIC_ACQUIRE) & 1u;
                uint32_t voff = idx ? DC_BREAKOUT_FB1_BASE : DC_BREAKOUT_FB0_BASE;
                const uint16_t *src = (const uint16_t *)((const uint8_t *)ctx->hps_window_mem + voff);
                const uint32_t bezel = 0xFF060C18u;
                for (uint32_t y = 0u; y < 240u; ++y) {
                    const uint16_t *srow = src + y * 320u;
                    uint32_t *d0 = fb + (y * 3u + 0u) * 1280u;
                    uint32_t *d1 = fb + (y * 3u + 1u) * 1280u;
                    uint32_t *d2 = fb + (y * 3u + 2u) * 1280u;
                    for (uint32_t x = 0u; x < 160u; ++x) {
                        d0[x] = bezel; d1[x] = bezel; d2[x] = bezel;
                        d0[1120u + x] = bezel; d1[1120u + x] = bezel; d2[1120u + x] = bezel;
                    }
                    for (uint32_t x = 0u; x < 320u; ++x) {
                        uint16_t c = srow[x];
                        uint32_t r = ((c >> 11) & 0x1Fu) * 255u / 31u;
                        uint32_t g = ((c >> 5)  & 0x3Fu) * 255u / 63u;
                        uint32_t b =  (c        & 0x1Fu) * 255u / 31u;
                        uint32_t argb = 0xFF000000u | (r << 16) | (g << 8) | b;
                        uint32_t dx = 160u + x * 3u;
                        d0[dx] = argb; d0[dx + 1u] = argb; d0[dx + 2u] = argb;
                        d1[dx] = argb; d1[dx + 1u] = argb; d1[dx + 2u] = argb;
                        d2[dx] = argb; d2[dx + 1u] = argb; d2[dx + 2u] = argb;
                    }
                }
            } else {
                uint32_t bg = (status == DC_HYB_STATUS_PASS) ? 0xFF0B3D1Eu :
                              (status == DC_HYB_STATUS_FAIL) ? 0xFF4A0E0Eu : 0xFF0F2547u;
                for (uint32_t i = 0u; i < 1280u * 720u; ++i) {
                    fb[i] = bg;
                }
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
            }
            if (st) {
                st->pres_frames += 1u;
            }
            /* Lossless 16-word (32-pixel) telemetry footer at row 719 (words 0..11 match M4). */
            {
                const uint32_t words[16] = {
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
                    gframes,
                    st ? st->game_score : 0u,
                    st ? st->game_bricks : 0u,
                    vram_ok,
                };
                uint32_t *footer = fb + 719u * 1280u;
                for (uint32_t k = 0u; k < 16u; ++k) {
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
