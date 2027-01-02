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
#include "dc_bios_periph.h"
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
#define FES_SH4_MMIO_DISP_FB_ADDR 0x78u
#define FES_SH4_MMIO_DISP_FB_CTRL 0x7Cu
#define FES_SH4_MMIO_DISP_FB_SIZE 0x80u
#define FES_SH4_MMIO_DISP_VO_INFO    0x84u
#define FES_SH4_MMIO_HOLLY_EVENT     0x88u
#define FES_SH4_MMIO_HOLLY_EXT_LEVEL 0x8Cu
#define FES_SH4_MMIO_DISP_VBLANK_SEQ 0x90u
#define FES_SH4_MMIO_DISP_FB_SOF2    0x94u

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
#define PVR_VO_BORDER_COL 0xA05F8040u
#define PVR_FB_R_CTRL     0xA05F8044u
#define PVR_FB_W_CTRL     0xA05F8048u
#define PVR_FB_W_LINESTR  0xA05F804Cu
#define PVR_FB_R_SOF1     0xA05F8050u
#define PVR_FB_R_SOF2     0xA05F8054u
#define PVR_FB_R_SIZE     0xA05F805Cu
#define PVR_FB_W_SOF1     0xA05F8060u
#define PVR_FB_X_CLIP     0xA05F8068u
#define PVR_FB_Y_CLIP     0xA05F806Cu
#define PVR_ISP_BACKGND_D 0xA05F8088u
#define PVR_ISP_BACKGND_T 0xA05F808Cu
#define PVR_SPG_CONTROL   0xA05F80D0u
#define PVR_TA_OL_BASE    0xA05F8124u
#define PVR_TA_ISP_BASE   0xA05F8128u
#define PVR_TA_OL_LIMIT   0xA05F812Cu
#define PVR_TA_ISP_LIMIT  0xA05F8130u
#define PVR_TA_TILE_CLIP  0xA05F813Cu
#define PVR_TA_ALLOC_CTRL 0xA05F8140u
#define PVR_TA_LIST_INIT  0xA05F8144u
#define PVR_TA_NEXT_OPB_I 0xA05F8164u
#define PVR_VRAM_P2_BASE  0xA5000000u

/* System Bus / Holly ASIC / Maple / CH2-DMA / SH7091 DMAC / SCIF physical addresses. */
#define SB_C2DSTAT_PHYS   0x005F6800u
#define SB_C2DLEN_PHYS    0x005F6804u
#define SB_C2DST_PHYS     0x005F6808u
#define SB_SDST_PHYS      0x005F6818u
#define SB_LMMODE0_PHYS   0x005F6884u
#define SB_LMMODE1_PHYS   0x005F6888u
#define SB_FFST_PHYS      0x005F688Cu
#define ASIC_ISTNRM_PHYS  0x005F6900u
#define ASIC_ISTERR_PHYS  0x005F6908u
#define ASIC_IML2NRM_PHYS 0x005F6910u
#define ASIC_IML2EXT_PHYS 0x005F6914u
#define ASIC_IML2ERR_PHYS 0x005F6918u
#define ASIC_IML4NRM_PHYS 0x005F6920u
#define ASIC_IML4EXT_PHYS 0x005F6924u
#define ASIC_IML4ERR_PHYS 0x005F6928u
#define ASIC_IML6NRM_PHYS 0x005F6930u
#define ASIC_IML6EXT_PHYS 0x005F6934u
#define ASIC_IML6ERR_PHYS 0x005F6938u
#define SB_MDSTAR_PHYS    0x005F6C04u
#define SB_MDTSEL_PHYS    0x005F6C10u
#define SB_MDEN_PHYS      0x005F6C14u
#define SB_MDST_PHYS      0x005F6C18u
#define SB_PDSTAR_PHYS    0x005F7C04u
#define SB_PDLEN_PHYS     0x005F7C08u
#define SB_PDDIR_PHYS     0x005F7C0Cu
#define SB_PDTSEL_PHYS    0x005F7C10u
#define SB_PDEN_PHYS      0x005F7C14u
#define SB_PDST_PHYS      0x005F7C18u
#define SB_ADST_PHYS      0x005F7818u
#define SH4_SAR2_PHYS     0x1FA00020u
#define SH4_DAR2_PHYS     0x1FA00024u
#define SH4_DMATCR2_PHYS  0x1FA00028u
#define SH4_CHCR2_PHYS    0x1FA0002Cu
#define SH4_DMAOR_PHYS    0x1FA00040u
#define SH4_SCIF_BASE     0x1FE80000u
#define SH4_SCIF_END      0x1FE80028u
#define SH4_SCFTDR2_PHYS  0x1FE8000Cu
#define SH4_SCFSR2_PHYS   0x1FE80010u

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
    /* Milestone 7+9 display & live homebrew telemetry (appended). */
    uint32_t disp_w;
    uint32_t disp_h;
    uint32_t live_loads;
    uint32_t live_frames;
    /* Option 1 BIOS & VSync display shadow fields (appended). */
    uint32_t bios_mode;
    uint32_t fb_r_ctrl;
    uint32_t fb_r_size;
    uint32_t fb_r_sof1;
    uint32_t fb_r_sof2;
} dc_hyb_state_t;

static sh4_state_t      g_cpu;
static sh4_jit_ctx_t    g_jit;
static dc_bios_periph_t g_periph;
static uint8_t         *g_vram_ptr;
static uint8_t         *g_ram_ptr;
static uint8_t         *g_bios_ptr;
static uint8_t         *g_aica_ram;
static uint8_t         *g_flash_ptr;
static uint32_t         g_bios_bytes;
static uint32_t         g_sd_bios_bytes;
static uint32_t         g_bios_from_unit0;
static uint32_t         g_flash_bytes;
static uint32_t         g_live_bytes;
static uint32_t         g_live_entry;
static uint32_t         g_live_sig;
static uint32_t         g_live_active;
static uint32_t         g_bios_mode;
static uint32_t         g_tex_cache_dirty;
static uint32_t         g_lmmode0;
static uint32_t         g_lmmode1;
static uint32_t         g_mdstar;
static uint32_t         g_mdtsel;
static uint32_t         g_mden;
static uint32_t         g_mdst;
static uint32_t         g_msys;
static uint32_t         g_c2dstat;
static uint32_t         g_c2dlen;
static uint32_t         g_c2dst;
static uint32_t         g_sar2;
static uint32_t         g_dar2;
static uint32_t         g_dmatcr2;
static uint32_t         g_chcr2;
static uint32_t         g_dmaor;
static uint32_t         g_last_ext_irq;
static uint32_t         g_last_coh_seq;
static uint32_t         g_last_holly_done;
static char             g_scif_buf[160];
static uint32_t         g_scif_len;
static const fes_routine_ctx_t *g_app_ctx;
static dc_hyb_state_t  *g_shared_st;
static uint32_t         g_audio_samples_sent;
static uint32_t         g_sfx_phase;
static uint32_t         g_sfx_step;
static uint32_t         g_sfx_rem;
static uint32_t         g_done_once;
static uint32_t         g_maple_pad;
static uint32_t         g_maple_buttons;
static uint8_t          g_maple_joyx;
static uint8_t          g_maple_joyy;
static uint8_t          g_maple_ltrig;
static uint8_t          g_maple_rtrig;
static uint32_t         g_diag_cst0, g_diag_t64, g_diag_reg, g_diag2_b0;
static uint32_t         g_diag_rows, g_diag_hits, g_diag_rds, g_diag_hstat;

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

static uint32_t bus_raw_read32(volatile uint32_t *mmio, uint32_t phys_addr) {
    if (!mmio || !bus_wait_idle(mmio)) return 0u;
    mmio[FES_SH4_MMIO_ADDR / 4u] = phys_addr;
    mmio[FES_SH4_MMIO_CTRL / 4u] = FES_SH4_MMIO_CTRL_GO | FES_SH4_MMIO_CTRL_SIZE_L;
    if (!bus_wait_idle(mmio)) return 0u;
    return mmio[FES_SH4_MMIO_RDATA / 4u];
}

static void bus_raw_write32(volatile uint32_t *mmio, uint32_t phys_addr, uint32_t val) {
    if (!mmio || !bus_wait_idle(mmio)) return;
    mmio[FES_SH4_MMIO_ADDR / 4u]  = phys_addr;
    mmio[FES_SH4_MMIO_WDATA / 4u] = val;
    mmio[FES_SH4_MMIO_CTRL / 4u]  = FES_SH4_MMIO_CTRL_GO | FES_SH4_MMIO_CTRL_WRITE | FES_SH4_MMIO_CTRL_SIZE_L;
    (void)bus_wait_idle(mmio);
}

static inline uint32_t hyb_vram_bank_off(uint32_t area_addr, int interleaved64) {
    uint32_t off = area_addr & 0x007FFFFCu;
    if (interleaved64) {
        return ((off & 4u) ? 0x00400000u : 0u) + ((off >> 3) << 2);
    }
    return off;
}

static void hyb_vram_write32(uint32_t area_addr, uint32_t val, int interleaved64) {
    if (!g_vram_ptr) return;
    uint32_t boff = hyb_vram_bank_off(area_addr, interleaved64);
    volatile uint32_t *dst = (volatile uint32_t *)(g_vram_ptr + boff);
    *dst = val;
    g_tex_cache_dirty = 1u;
}

static uint32_t hyb_vram_read32(uint32_t area_addr, int interleaved64) {
    if (!g_vram_ptr) return 0u;
    uint32_t boff = hyb_vram_bank_off(area_addr, interleaved64);
    volatile uint32_t *src = (volatile uint32_t *)(g_vram_ptr + boff);
    return *src;
}

static void hyb_scif_flush(void) {
    if (g_scif_len == 0u || !g_app_ctx) {
        g_scif_len = 0u;
        return;
    }
    char line[180];
    char *p = app_str(line, "DC_SCIF: ");
    for (uint32_t i = 0u; i < g_scif_len && i < 150u; ++i) {
        *p++ = g_scif_buf[i];
    }
    *p++ = '\n';
    hyb_log(g_app_ctx, line, (uint32_t)(p - line));
    g_scif_len = 0u;
}

static void hyb_scif_putc(uint8_t ch) {
    if (ch == '\r') return;
    if (ch == '\n') {
        hyb_scif_flush();
        return;
    }
    if (g_scif_len < sizeof(g_scif_buf) - 1u) {
        g_scif_buf[g_scif_len++] = (char)ch;
    }
    if (g_scif_len >= 120u) {
        hyb_scif_flush();
    }
}

static void bus_sq_flush_cb(void *user, uint32_t dst_addr, const uint32_t words[8]);
static uint32_t read_u32_le(const uint8_t *p);
static void write_u32_le(uint8_t *p, uint32_t v);

static void hyb_pulse_holly_event(volatile uint32_t *mmio, uint32_t mask) {
    if (!mmio) return;
    mmio[FES_SH4_MMIO_HOLLY_EVENT / 4u] = mask;
}

static void hyb_sync_ext_irq(volatile uint32_t *mmio) {
    if (!mmio) return;
    uint32_t ext = dc_periph_ext_irq_level(&g_periph);
    if (ext != g_last_ext_irq) {
        g_last_ext_irq = ext;
        mmio[FES_SH4_MMIO_HOLLY_EXT_LEVEL / 4u] = ext;
    }
}

static void hyb_handle_maple_dma(volatile uint32_t *mmio) {
    if (!g_ram_ptr || !(g_mden & 1u)) {
        g_mdst = 0u;
        return;
    }
    dc_maple_handle_dma(
        &g_periph, g_ram_ptr, HYB_RAM_SIZE, g_mdstar, g_mden,
        g_maple_buttons, g_maple_joyx, g_maple_joyy, g_maple_ltrig, g_maple_rtrig);
    g_mdst = 0u;
    hyb_pulse_holly_event(mmio, 1u << 12); /* ASIC_EVT_MAPLE_DMA */
}

static void hyb_handle_pvr_dma(volatile uint32_t *mmio) {
    if (!g_ram_ptr || !g_vram_ptr || !(g_periph.pvr_dma_regs[5] & 1u)) {
        g_periph.pvr_dma_regs[6] = 0u;
        return;
    }
    /* Match fes_dreamcast_pvr_dma.sv: PDSTAP = reg[0], PDSTAR = reg[1], PDLEN = reg[2], PDDIR = reg[3]. */
    uint32_t pvr_addr = g_periph.pvr_dma_regs[0] & 0x1FFFFFE0u;
    uint32_t ram_addr = g_periph.pvr_dma_regs[1] & 0x1FFFFFE0u;
    uint32_t len      = g_periph.pvr_dma_regs[2] & 0x00FFFFE0u;
    uint32_t dir      = g_periph.pvr_dma_regs[3] & 1u; /* 0: RAM->PVR, 1: PVR->RAM */

    if ((ram_addr >> 26) != 3u) {
        g_periph.pvr_dma_regs[6] = 0u;
        return;
    }
    uint32_t ram_off = ram_addr & 0x00FFFFE0u;
    uint32_t area    = (pvr_addr >> 24) & 0x1Fu;

    if ((pvr_addr & 0x1FFFF000u) == 0x005F9000u) {
        if (!mmio) {
            g_periph.pvr_dma_regs[6] = 0u;
            return;
        }
        uint32_t pal_off = pvr_addr & 0xFFFu;
        for (uint32_t pos = 0u;
             pos < len && (pal_off + pos + 4u) <= 0x1000u && (ram_off + pos + 4u) <= HYB_RAM_SIZE;
             pos += 4u) {
            uint32_t paddr = 0xA0000000u | (pvr_addr + pos);
            if (dir == 0u) {
                bus_raw_write32(mmio, paddr, read_u32_le(g_ram_ptr + ram_off + pos));
            } else {
                write_u32_le(g_ram_ptr + ram_off + pos, bus_raw_read32(mmio, paddr));
            }
        }
    } else if ((pvr_addr >> 26) == 1u || area == 0x11u || area == 0x13u) {
        int il = (area == 0x04u) ? 1 :
                 (area == 0x05u) ? 0 :
                 (area == 0x11u) ? ((g_lmmode0 & 1u) == 0u) :
                 (area == 0x13u) ? ((g_lmmode1 & 1u) == 0u) :
                                   ((pvr_addr & 0x01000000u) == 0u);
        uint32_t vram_off = pvr_addr & 0x007FFFE0u;
        for (uint32_t pos = 0u;
             pos < len && (vram_off + pos + 4u) <= 0x00800000u && (ram_off + pos + 4u) <= HYB_RAM_SIZE;
             pos += 4u) {
            if (dir == 0u) {
                hyb_vram_write32(vram_off + pos, read_u32_le(g_ram_ptr + ram_off + pos), il);
            } else {
                write_u32_le(g_ram_ptr + ram_off + pos, hyb_vram_read32(vram_off + pos, il));
            }
        }
    } else {
        g_periph.pvr_dma_regs[6] = 0u;
        return;
    }
    g_periph.pvr_dma_regs[6] = 0u;
    hyb_pulse_holly_event(mmio, 1u << 11); /* ASIC_EVT_PVR_VRAM_DMA */
}

static void hyb_handle_ch2_dma(hyb_bus_t *b) {
    if (!b || !g_ram_ptr || !(g_chcr2 & 1u)) {
        g_c2dst = 0u;
        return;
    }
    uint32_t src = g_sar2 & 0x00FFFFE0u;
    uint32_t len = g_c2dlen & 0x00FFFFE0u;
    uint32_t dst = g_c2dstat;
    uint32_t area = (dst >> 24) & 0x1Fu;
    uint32_t is_ta = (area == 0x10u || area == 0x12u);

    uint32_t pos = 0u;
    while (pos < len && (src + pos + 32u) <= HYB_RAM_SIZE) {
        uint32_t words[8];
        for (uint32_t w = 0u; w < 8u; ++w) {
            words[w] = read_u32_le(g_ram_ptr + src + pos + w * 4u);
        }
        uint32_t bdst = dst + pos;
        if (is_ta && b->coh) {
            if (fes_sh4_sq_try_push(b->coh, bdst, words) != 0) {
                for (uint32_t retry = 0u; retry < 64u; ++retry) {
                    bus_sq_flush_cb(b, bdst, words);
                    if (fes_sh4_sq_try_push(b->coh, bdst, words) == 0) {
                        break;
                    }
                }
            }
            bus_sq_flush_cb(b, bdst, words);
        } else {
            bus_sq_flush_cb(b, bdst, words);
        }
        pos += 32u;
    }
    g_sar2 += pos;
    g_dmatcr2 = 0u;
    g_chcr2 |= 2u; /* TE transfer end */
    g_c2dlen = 0u;
    g_c2dst = 0u;
    /* Causal ordering: ensure all coherent L3 SQ bursts have drained into Holly TA
     * before firing C2DMA completion (ISTNRM bit 19). */
    (void)bus_wait_idle(b->mmio);
    hyb_pulse_holly_event(b->mmio, 1u << 19); /* ASIC_EVT_PVR_DMA */
}

static void hyb_poll_holly_irq(volatile uint32_t *mmio, fes_sh4_coherent_t *coh) {
    if (coh) {
        uint32_t flags = __atomic_load_n(&coh->flags, __ATOMIC_ACQUIRE);
        uint32_t lvl   = __atomic_load_n(&coh->holly_irq_level, __ATOMIC_ACQUIRE);
        uint32_t ev    = __atomic_load_n(&coh->holly_irq_event, __ATOMIC_ACQUIRE);
        g_last_coh_seq = __atomic_load_n(&coh->seq, __ATOMIC_ACQUIRE);
        if ((flags & FES_SH4_COH_FLAG_IRQ_VALID) && lvl > 0u) {
            g_cpu.pending_irq_level = lvl;
            g_cpu.pending_irq_event = ev;
        } else {
            g_cpu.pending_irq_level = 0u;
            g_cpu.pending_irq_event = 0u;
        }
        return;
    }
    if (mmio) {
        uint32_t st = mmio[FES_SH4_MMIO_STATUS / 4u];
        if (st & FES_SH4_MMIO_STATUS_IRQ_PENDING) {
            uint32_t lvl = (st >> 12) & 0xFu;
            uint32_t ev  = (st >> 16) & 0xFFFu;
            g_cpu.pending_irq_level = lvl;
            g_cpu.pending_irq_event = ev;
        } else {
            g_cpu.pending_irq_level = 0u;
            g_cpu.pending_irq_event = 0u;
        }
    }
}

static void hyb_sleep_cb(void *user) {
    hyb_bus_t *b = (hyb_bus_t *)user;
    for (uint32_t i = 0u; i < 64u; ++i) {
        if (g_app_ctx && g_app_ctx->stop_req &&
            __atomic_load_n(g_app_ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
            return;
        }
        if (b) hyb_poll_holly_irq(b->mmio, b->coh);
        if (g_cpu.pending_irq_level > 0u) return;
#if defined(__aarch64__)
        __asm__ volatile("yield" ::: "memory");
#endif
    }
}

static uint32_t bus_read_cb(void *user, uint32_t phys_addr, uint32_t size) {
    const uint32_t p29 = phys_addr & 0x1FFFFFFFu;
    hyb_bus_t *b = (hyb_bus_t *)user;
    if (p29 == MAPLE_PAD_PHYS) {
        return g_maple_pad;
    }
    if (p29 == SB_LMMODE0_PHYS) return g_lmmode0;
    if (p29 == SB_LMMODE1_PHYS) return g_lmmode1;
    if (p29 == SB_FFST_PHYS)    return 0u;
    if (p29 == SB_MDSTAR_PHYS)  return g_mdstar;
    if (p29 == SB_MDTSEL_PHYS)  return g_mdtsel;
    if (p29 == SB_MDEN_PHYS)    return g_mden;
    if (p29 == SB_MDST_PHYS)    return g_mdst;
    if (p29 == SB_C2DSTAT_PHYS) return g_c2dstat;
    if (p29 == SB_C2DLEN_PHYS)  return g_c2dlen;
    if (p29 == SB_C2DST_PHYS)   return g_c2dst;
    if (p29 == SH4_SAR2_PHYS)   return g_sar2;
    if (p29 == SH4_DAR2_PHYS)   return g_dar2;
    if (p29 == SH4_DMATCR2_PHYS)return g_dmatcr2;
    if (p29 == SH4_CHCR2_PHYS)  return g_chcr2;
    if (p29 == SH4_DMAOR_PHYS)  return g_dmaor;
    if (p29 >= SH4_SCIF_BASE && p29 < SH4_SCIF_END) {
        if (p29 == SH4_SCFSR2_PHYS) return 0x0060u; /* TDFE | TEND */
        return 0u;
    }
    /* Dreamcast BIOS/retail peripherals (Flash, GD-ROM, G1, G2 DMA, PVR DMA, Modem, AICA, RTC). */
    {
        uint32_t pv = 0u;
        if (dc_periph_read(&g_periph, g_cpu.cycles, p29, size, &pv)) {
            if (b && b->mmio) hyb_sync_ext_irq(b->mmio);
            return pv;
        }
    }
    /* Note: Palette (0x005F9000..0x005F9FFF) & Fog (0x005F8200..0x005F83FF) are NOT
     * intercepted here — they live on-chip in fes_holly_vram_window.sv so FPGA Holly
     * TSP sees exact CPU writes. */
    if (g_live_active && g_vram_ptr && ((p29 >= 0x04000000u && p29 < 0x04800000u) ||
                                        (p29 >= 0x05000000u && p29 < 0x05800000u))) {
        int il = (p29 < 0x05000000u);
        uint32_t w = hyb_vram_read32(p29 & ~3u, il);
        uint32_t sh = (p29 & 3u) * 8u;
        if (size == 1u) return (w >> sh) & 0xFFu;
        if (size == 2u) return (w >> sh) & 0xFFFFu;
        return w;
    }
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
    hyb_bus_t *b = (hyb_bus_t *)user;
    if (p29 == SB_LMMODE0_PHYS) { g_lmmode0 = val; return; }
    if (p29 == SB_LMMODE1_PHYS) { g_lmmode1 = val; return; }
    if (p29 == SB_MDSTAR_PHYS)  { g_mdstar = val; return; }
    if (p29 == SB_MDTSEL_PHYS)  { g_mdtsel = val; return; }
    if (p29 == SB_MDEN_PHYS)    { g_mden = val; return; }
    if (p29 == SB_MDST_PHYS) {
        g_mdst = val;
        if ((val & 1u) && b && b->mmio) hyb_handle_maple_dma(b->mmio);
        return;
    }
    if (p29 == MAPLE_PAD_PHYS)  { g_msys = val; return; }
    if (p29 == SB_C2DSTAT_PHYS) { g_c2dstat = val; return; }
    if (p29 == SB_C2DLEN_PHYS)  { g_c2dlen = val; return; }
    if (p29 == SB_C2DST_PHYS) {
        g_c2dst = val;
        if ((val & 1u) && b) hyb_handle_ch2_dma(b);
        return;
    }
    if (p29 == SB_SDST_PHYS) {
        return;
    }
    if (p29 == SB_ADST_PHYS) {
        if ((val & 1u) && dc_g2_dma_kick(&g_periph, g_ram_ptr, HYB_RAM_SIZE) && b && b->mmio) {
            hyb_pulse_holly_event(b->mmio, 1u << 15); /* ASIC_EVT_G2_AICA_DMA */
        }
        return;
    }
    if (p29 == SB_PDST_PHYS) {
        g_periph.pvr_dma_regs[6] = val;
        if ((val & 1u) && b && b->mmio) hyb_handle_pvr_dma(b->mmio);
        return;
    }
    if (p29 == SH4_SAR2_PHYS)    { g_sar2 = val; return; }
    if (p29 == SH4_DAR2_PHYS)    { g_dar2 = val; return; }
    if (p29 == SH4_DMATCR2_PHYS) { g_dmatcr2 = val; return; }
    if (p29 == SH4_CHCR2_PHYS)   { g_chcr2 = val; return; }
    if (p29 == SH4_DMAOR_PHYS)   { g_dmaor = val; return; }
    if (p29 == ASIC_ISTNRM_PHYS || p29 == ASIC_ISTERR_PHYS) {
        if (b && b->mmio) {
            bus_raw_write32(b->mmio, phys_addr, val);
            b->mmio[FES_SH4_MMIO_IRQ_ACK / 4u] = 1u;
            hyb_poll_holly_irq(b->mmio, b->coh);
        }
        return;
    }
    if (p29 >= SH4_SCIF_BASE && p29 < SH4_SCIF_END) {
        if (p29 == SH4_SCFTDR2_PHYS) {
            hyb_scif_putc((uint8_t)(val & 0xFFu));
        }
        return;
    }
    /* Dreamcast BIOS/retail peripherals (Flash, GD-ROM, G1, G2 DMA, PVR DMA, Modem, AICA, RTC). */
    if (dc_periph_write(&g_periph, g_cpu.cycles, p29, val, size)) {
        if (b && b->mmio) hyb_sync_ext_irq(b->mmio);
        return;
    }
    /* Mirror display register writes for 480i/480p diagnostics & fallback. */
    if (g_shared_st) {
        if (p29 == (PVR_FB_R_CTRL & 0x1FFFFFFFu)) __atomic_store_n(&g_shared_st->fb_r_ctrl, val, __ATOMIC_RELEASE);
        else if (p29 == (PVR_FB_R_SIZE & 0x1FFFFFFFu)) __atomic_store_n(&g_shared_st->fb_r_size, val, __ATOMIC_RELEASE);
        else if (p29 == (PVR_FB_R_SOF1 & 0x1FFFFFFFu)) __atomic_store_n(&g_shared_st->fb_r_sof1, val, __ATOMIC_RELEASE);
        else if (p29 == (PVR_FB_R_SOF2 & 0x1FFFFFFFu)) __atomic_store_n(&g_shared_st->fb_r_sof2, val, __ATOMIC_RELEASE);
    }
    if (g_live_active && g_vram_ptr && ((p29 >= 0x04000000u && p29 < 0x04800000u) ||
                                        (p29 >= 0x05000000u && p29 < 0x05800000u))) {
        int il = (p29 < 0x05000000u);
        if (size == 4u) {
            hyb_vram_write32(p29 & ~3u, val, il);
        } else {
            uint32_t oldw = hyb_vram_read32(p29 & ~3u, il);
            uint32_t sh = (p29 & 3u) * 8u;
            uint32_t mask = (size == 1u) ? (0xFFu << sh) : (0xFFFFu << sh);
            hyb_vram_write32(p29 & ~3u, (oldw & ~mask) | ((val << sh) & mask), il);
        }
        return;
    }
    if (!b || !b->mmio || !bus_wait_idle(b->mmio)) {
        return;
    }
    /* Invalidate Holly texture cache + vram_window 1-line cache via direct_flush before STARTRENDER. */
    if (p29 == (PVR_STARTRENDER & 0x1FFFFFFFu) && g_tex_cache_dirty) {
        uint32_t v0 = bus_raw_read32(b->mmio, 0xA57FFFF0u);
        bus_raw_write32(b->mmio, 0xA57FFFF0u, v0);
        g_tex_cache_dirty = 0u;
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
    uint32_t area = (dst_addr >> 24) & 0x1Fu;
    if (area == 0x04u || area == 0x05u || area == 0x11u || area == 0x13u) {
        int il = (area == 0x04u) ? 1 :
                 (area == 0x05u) ? 0 :
                 (area == 0x11u) ? ((g_lmmode0 & 1u) == 0u) :
                                   ((g_lmmode1 & 1u) == 0u);
        for (uint32_t w = 0u; w < 8u; ++w) {
            hyb_vram_write32(dst_addr + (w * 4u), words[w], il);
        }
        return;
    }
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
     * frames (e.g. Holly Breakout 3D ~200 bursts/frame, BIOS Menu ~1,174 bursts/frame)
     * never drop packets. */
    for (uint32_t spins = 0u; spins < 4000000u; ++spins) {
        if ((spins & 0xFFFu) == 0xFFFu && g_app_ctx && g_app_ctx->stop_req &&
            __atomic_load_n(g_app_ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
            break;
        }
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
    uint32_t buttons = 0u;
    int16_t ax = 0;
    int16_t ay = 0;
    uint8_t kbd[8] = {0};
    if (ctx && ctx->host && ctx->host->input) {
        const fes_input_snapshot_t *in = ctx->host->input;
        for (int retry = 0; retry < 4; ++retry) {
            uint64_t s1 = __atomic_load_n(&in->seq, __ATOMIC_ACQUIRE);
            if (s1 & 1u) continue;
            buttons = in->pad_buttons[0];
            ax = in->pad_axes[0][0];
            ay = in->pad_axes[0][1];
            for (int i = 0; i < 8; ++i) kbd[i] = in->kbd_hid[i];
            uint64_t s2 = __atomic_load_n(&in->seq, __ATOMIC_ACQUIRE);
            if (s1 == s2) break;
        }
    }
    uint32_t pad = 0u;
    uint32_t dc_btns = 0u;
    uint8_t jx = 128u, jy = 128u, lt = 0u, rt = 0u;
    /* Gamepad D-pad / analog X/Y / face buttons (FesOS computerMaskFromControls). */
    if (ax < -8000) { pad |= 1u; dc_btns |= DC_PAD_LEFT;  jx = 32u; }
    if (ax >  8000) { pad |= 2u; dc_btns |= DC_PAD_RIGHT; jx = 224u; }
    if (ay < -8000) { dc_btns |= DC_PAD_UP;   jy = 32u; }
    if (ay >  8000) { dc_btns |= DC_PAD_DOWN; jy = 224u; }
    if (buttons & (1u << 0)) dc_btns |= DC_PAD_UP;    /* ButtonDPadUp */
    if (buttons & (1u << 1)) dc_btns |= DC_PAD_DOWN;  /* ButtonDPadDown */
    if (buttons & (1u << 2)) { pad |= 1u; dc_btns |= DC_PAD_LEFT; }
    if (buttons & (1u << 3)) { pad |= 2u; dc_btns |= DC_PAD_RIGHT; }
    if (buttons & (1u << 4)) { pad |= 4u; dc_btns |= DC_PAD_A; }
    if (buttons & (1u << 5)) dc_btns |= DC_PAD_B;
    if (buttons & (1u << 6)) dc_btns |= DC_PAD_X;
    if (buttons & (1u << 7)) dc_btns |= DC_PAD_Y;
    if (buttons & (1u << 8)) lt = 255u;
    if (buttons & (1u << 9)) rt = 255u;
    if (buttons & (1u << 10)) dc_btns |= DC_PAD_START;
    /* Keyboard HID usages: Arrows, WASD, Enter=Start, Z/Space=A, X=B, R=A/Reset. */
    for (int i = 2; i < 8; ++i) {
        uint8_t k = kbd[i];
        if (k == 0x52u || k == 0x1Au) { dc_btns |= DC_PAD_UP; jy = 32u; }
        if (k == 0x51u || k == 0x16u) { dc_btns |= DC_PAD_DOWN; jy = 224u; }
        if (k == 0x50u || k == 0x04u) { pad |= 1u; dc_btns |= DC_PAD_LEFT; jx = 32u; }
        if (k == 0x4Fu || k == 0x07u) { pad |= 2u; dc_btns |= DC_PAD_RIGHT; jx = 224u; }
        if (k == 0x15u || k == 0x1Du || k == 0x2Cu) { pad |= 4u; dc_btns |= DC_PAD_A; }
        if (k == 0x1Bu) dc_btns |= DC_PAD_B;
        if (k == 0x28u) dc_btns |= DC_PAD_START;
    }
    g_maple_buttons = dc_btns;
    g_maple_joyx = jx;
    g_maple_joyy = jy;
    g_maple_ltrig = lt;
    g_maple_rtrig = rt;
    if (pad != 0u || dc_btns != 0u) {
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
        st->disp_w = 320u;
        st->disp_h = 240u;
        st->live_loads = 0u;
        st->live_frames = 0u;
        st->bios_mode = 0u;
        st->fb_r_ctrl = 0u;
        st->fb_r_size = 0u;
        st->fb_r_sof1 = 0u;
        st->fb_r_sof2 = 0u;
    }
    return 0;
}

static uint32_t hyb_media_max_chunk(const fes_routine_ctx_t *ctx) {
    if (!ctx || !ctx->shared_mem ||
        ctx->shared_bytes < (uint64_t)HYB_MEDIA_BOUNCE_OFF + HYB_MEDIA_BOUNCE_SIZE) {
        return 0u;
    }
    uint64_t avail = ctx->shared_bytes - (uint64_t)HYB_MEDIA_BOUNCE_OFF;
    if (avail > 0xF000u) {
        avail = 0xF000u; /* up to 60 KiB per request inside 64 KiB shared_mem */
    }
    return (uint32_t)(avail & ~0xFFFu);
}

static int hyb_media_sync(const fes_routine_ctx_t *ctx, uint32_t unit, uint64_t off, uint32_t len, uint32_t *out_bytes) {
    static uint64_t next_tag = 1u;
    uint32_t max_chunk = hyb_media_max_chunk(ctx);
    if (!ctx || !ctx->host || !ctx->host->media_try_submit || !ctx->host->media_try_poll ||
        max_chunk == 0u) {
        return -19;
    }
    if (len > max_chunk) len = max_chunk;
    /* Bounded drain of stale completed responses. Zero-init tag so an empty-ring
     * trampoline that erroneously returns 0 without writing *out exits immediately. */
    for (uint32_t d = 0u; d < FES_MEDIA_RING_CAPACITY; ++d) {
        fes_media_resp_t stale = {0u, 0, 0u};
        if (ctx->host->media_try_poll(&stale) != 0 || stale.tag == 0u) {
            break;
        }
    }
    uint64_t tag = next_tag++;
    if (tag == 0u) tag = next_tag++;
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
    const int use_timer = (ctx->cntfrq_hz > 0u) && (hyb_now_ticks() > 0u);
    const uint64_t deadline = use_timer ? (hyb_now_ticks() + (ctx->cntfrq_hz / 2u)) : 0u;
    for (uint32_t i = 0u; use_timer || i < 40000000u; ++i) {
        if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
            return -4;
        }
        fes_media_resp_t resp = {0u, 0, 0u};
        if (ctx->host->media_try_poll(&resp) == 0 && resp.tag == tag) {
            if (out_bytes) *out_bytes = resp.bytes_transferred;
            return resp.status;
        }
        if (use_timer && ((i & 0xFFu) == 0xFFu) && hyb_now_ticks() >= deadline) {
            break;
        }
#if defined(__aarch64__)
        __asm__ volatile("yield" ::: "memory");
#endif
    }
    return -110;
}

static uint32_t hyb_media_load_all(const fes_routine_ctx_t *ctx, uint32_t unit, uint8_t *dst, uint32_t max_bytes) {
    if (!dst || max_bytes == 0u) return 0u;
    uint32_t max_chunk = hyb_media_max_chunk(ctx);
    if (max_chunk == 0u) return 0u;
    uint32_t total = 0u;
    if (hyb_media_sync(ctx, unit, 0u, 0u, &total) != 0 || total == 0u) {
        return 0u;
    }
    if (total > max_bytes) total = max_bytes;
    const uint8_t *bounce = (const uint8_t *)ctx->shared_mem + HYB_MEDIA_BOUNCE_OFF;
    uint32_t off = 0u;
    while (off < total) {
        uint32_t chunk = total - off;
        if (chunk > max_chunk) chunk = max_chunk;
        uint32_t got = 0u;
        if (hyb_media_sync(ctx, unit, off, chunk, &got) != 0 || got == 0u) break;
        for (uint32_t i = 0u; i < got; ++i) dst[off + i] = bounce[i];
        off += got;
    }
    return off;
}

static int hyb_probe_live_media(const fes_routine_ctx_t *ctx, uint32_t *out_bytes, uint32_t *out_sig) {
    uint32_t sz = 0u;
    if (out_bytes) *out_bytes = 0u;
    if (out_sig) *out_sig = 0u;
    int rc = hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, 0u, 0u, &sz);
    if (rc == -19 || (rc == 0 && sz == 0u)) {
        /* Authoritative empty / ejected unit 0 (-ENODEV or 0-byte). */
        return 0;
    }
    if (rc != 0) {
        /* Transient ring busy/timeout: caller preserves current state. */
        return rc;
    }
    if (out_sig) {
        uint32_t max_chunk = hyb_media_max_chunk(ctx);
        if (max_chunk == 0u) return -19;
        const uint8_t *bounce = (const uint8_t *)ctx->shared_mem + HYB_MEDIA_BOUNCE_OFF;
        uint32_t h = 2166136261u ^ sz;
        if (sz <= (1024u * 1024u)) {
            /* Hash every byte for ELFs/homebrew <= 1 MiB so any same-size rebuild reloads. */
            uint32_t off = 0u;
            while (off < sz) {
                uint32_t chunk = sz - off;
                if (chunk > max_chunk) chunk = max_chunk;
                uint32_t got = 0u;
                int crc = hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, off, chunk, &got);
                if (crc != 0 || got == 0u) {
                    return (crc != 0) ? crc : -5;
                }
                for (uint32_t i = 0u; i < got; ++i) {
                    h = (h ^ bounce[i]) * 16777619u;
                }
                off += got;
            }
        } else {
            /* Sample 4 page-aligned 4 KiB windows for large images (>1 MiB). */
            uint32_t offs[4] = {
                0u,
                0x1000u,
                ((sz / 2u) & ~0xFFFu),
                ((sz - HYB_MEDIA_BOUNCE_SIZE) & ~0xFFFu),
            };
            for (uint32_t w = 0u; w < 4u; ++w) {
                uint32_t got = 0u;
                int crc = hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, offs[w], HYB_MEDIA_BOUNCE_SIZE, &got);
                if (crc != 0 || got == 0u) {
                    return (crc != 0) ? crc : -5;
                }
                h = (h ^ offs[w]) * 16777619u;
                for (uint32_t i = 0u; i < got; ++i) {
                    h = (h ^ bounce[i]) * 16777619u;
                }
            }
        }
        *out_sig = h ? h : 1u;
    }
    if (out_bytes) *out_bytes = sz;
    return 0;
}

static uint32_t hyb_load_live_elf_or_bin(const fes_routine_ctx_t *ctx) {
    /* Load live SH-4 binary or ELF32 from MediaRing unit 0 into 16 MiB Main RAM. */
    uint32_t max_chunk = hyb_media_max_chunk(ctx);
    if (max_chunk == 0u) {
        return 0u;
    }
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
            if (hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, e_phoff + i * e_phent, 32u, &got) != 0 || got < 32u) {
                return 0u;
            }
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
                if (c > max_chunk) c = max_chunk;
                if (hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, p_off + pos, c, &got) != 0 || got == 0u) break;
                for (uint32_t k = 0u; k < got; ++k) g_ram_ptr[roff + pos + k] = bounce[k];
                pos += got;
            }
            if (pos < p_filesz) {
                return 0u;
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
    g_vram_ptr  = win + HYB_VRAM_OFF;
    g_ram_ptr   = win + HYB_RAM_OFF;
    g_bios_ptr  = win + HYB_BIOS_OFF;
    g_aica_ram  = win + HYB_AICA_OFF;
    g_flash_ptr = win + HYB_FLASH_OFF;
    g_app_ctx   = ctx;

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
    emit_u16(g_ram_ptr, p, 0x0000u);          /* Illegal sentinel keeps block at 7 insns */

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
    bus_write_cb(&g_bus, PVR_FB_R_CTRL, 0x00000005u, 4u); /* enable + RGB565 + vclk_div=0 */
    bus_write_cb(&g_bus, PVR_FB_R_SIZE, (1u << 20) | (239u << 10) | 159u, 4u);
    bus_write_cb(&g_bus, PVR_FB_R_SOF1, DC_BREAKOUT_FB0_BASE, 4u);
    bus_write_cb(&g_bus, PVR_FB_R_SOF2, DC_BREAKOUT_FB0_BASE, 4u);
    bus_write_cb(&g_bus, PVR_SPG_CONTROL, 0u, 4u);
    bus_write_cb(&g_bus, PVR_FB_X_CLIP, (319u << 16) | 0u, 4u);
    bus_write_cb(&g_bus, PVR_FB_Y_CLIP, (239u << 16) | 0u, 4u);
    bus_write_cb(&g_bus, PVR_ISP_BACKGND_D, sh4_f32_to_u32(0.0001f), 4u);
    bus_write_cb(&g_bus, PVR_ISP_BACKGND_T, 0x00000000u, 4u);
    bus_write_cb(&g_bus, 0xA05F8040u, 0x00000000u, 4u); /* VO_BORDER_COL */
    for (uint32_t off = 0u; off < 0x40u; off += 4u) {
        bus_write_cb(&g_bus, PVR_VRAM_P2_BASE + GAME_ISP_BASE + off, 0u, 4u);
    }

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
    g_cpu.bios = (g_bios_bytes == HYB_BIOS_SIZE) ? g_bios_ptr : 0;
    g_cpu.bios_size = g_bios_bytes;
    g_cpu.coherent = (fes_sh4_coherent_t *)ctx->coherent_mem;
    g_cpu.read_cb = bus_read_cb;
    g_cpu.write_cb = bus_write_cb;
    g_cpu.sq_flush_cb = bus_sq_flush_cb;
    g_cpu.sleep_cb = hyb_sleep_cb;
    g_cpu.bus_user = &g_bus;
    g_live_active = 0u;
    g_bios_mode = 0u;
    g_tex_cache_dirty = 0u;
    g_lmmode0 = 0u;
    g_lmmode1 = 0u;
    g_scif_len = 0u;
    g_mdst = 0u;
    g_mden = 0u;
    g_c2dst = 0u;
    g_chcr2 = 0u;
    g_last_ext_irq = 0u;
    if (g_bus.mmio) g_bus.mmio[FES_SH4_MMIO_HOLLY_EXT_LEVEL / 4u] = 0u;
    if (st) {
        __atomic_store_n(&st->bios_mode, 0u, __ATOMIC_RELEASE);
        __atomic_store_n(&st->fb_r_ctrl, 0x00000005u, __ATOMIC_RELEASE);
        __atomic_store_n(&st->fb_r_size, (1u << 20) | (239u << 10) | 159u, __ATOMIC_RELEASE);
        __atomic_store_n(&st->fb_r_sof1, DC_BREAKOUT_FB0_BASE, __ATOMIC_RELEASE);
        __atomic_store_n(&st->fb_r_sof2, DC_BREAKOUT_FB0_BASE, __ATOMIC_RELEASE);
    }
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

static void hyb_reset_fpga_for_guest(volatile uint32_t *mmio) {
    if (!mmio) {
        return;
    }
    mmio[FES_SH4_MMIO_HOLLY_EXT_LEVEL / 4u] = 0u;

    /* Reset SH7091 TMU & INTC left active by self-test/Breakout. */
    hyb_bus_t tb = { mmio, 0 };
    bus_write_cb(&tb, TMU_TSTR, 0u, 1u);
    bus_write_cb(&tb, TMU_TCR0, 0u, 2u);
    bus_write_cb(&tb, 0xFFD8001Cu, 0u, 2u); /* TMU_TCR1 */
    bus_write_cb(&tb, 0xFFD80028u, 0u, 2u); /* TMU_TCR2 */
    bus_write_cb(&tb, INTC_IPRA, 0u, 2u);
    bus_write_cb(&tb, 0xFFD00008u, 0u, 2u); /* INTC_IPRB */
    bus_write_cb(&tb, 0xFFD0000Cu, 0u, 2u); /* INTC_IPRC */

    /* Clear Holly ASIC interrupt masks and stale latches. */
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML2NRM_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML2EXT_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML2ERR_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML4NRM_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML4EXT_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML4ERR_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML6NRM_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML6EXT_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_IML6ERR_PHYS, 0u);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_ISTNRM_PHYS, 0x003FFFFFu);
    bus_raw_write32(mmio, 0xA0000000u | ASIC_ISTERR_PHYS, 0xFFFFFFFFu);

    /* Reset Holly PVR registers modified by Breakout to hardware power-on defaults. */
    bus_raw_write32(mmio, PVR_SOFTRESET, 7u);
    bus_raw_write32(mmio, PVR_SOFTRESET, 0u);
    bus_raw_write32(mmio, PVR_FB_R_CTRL, 0u);
    bus_raw_write32(mmio, PVR_PARAM_BASE, 0u);
    bus_raw_write32(mmio, PVR_REGION_BASE, 0u);
    bus_raw_write32(mmio, 0xA05F8030u, 0u);           /* SPAN_SORT_CFG */
    bus_raw_write32(mmio, 0xA05F807Cu, 0x0007DF77u);  /* FPU_PARAM_CFG */
    bus_raw_write32(mmio, 0xA05F8080u, 0x00000007u);  /* HALF_OFFSET */
    bus_raw_write32(mmio, 0xA05F8098u, 0x00402000u);  /* ISP_FEED_CFG */
    bus_raw_write32(mmio, 0xA05F80E4u, 0u);           /* TEXT_CONTROL */
    bus_raw_write32(mmio, 0xA05F8108u, 0u);           /* PAL_RAM_CTRL */
    bus_raw_write32(mmio, 0xA05F811Cu, 0x000000FFu);  /* PT_ALPHA_REF */
    mmio[FES_SH4_MMIO_IRQ_ACK / 4u] = 1u;
}

static void hyb_start_bios_mode(const fes_routine_ctx_t *ctx, dc_hyb_state_t *st, uint32_t probe_sig, const char *src_tag) {
    sh4_jit_flush(&g_jit);
    g_live_active = 1u;
    g_bios_mode = 1u;
    g_tex_cache_dirty = 0u;
    g_lmmode0 = 0u;
    g_lmmode1 = 0u;
    g_scif_len = 0u;
    g_mdst = 0u;
    g_mden = 0u;
    g_c2dst = 0u;
    g_chcr2 = 0u;
    g_last_ext_irq = 0u;
    g_live_sig = probe_sig;
    g_live_entry = SH4_RESET_PC;
    g_bios_bytes = HYB_BIOS_SIZE;
    if (g_flash_bytes != HYB_FLASH_SIZE) {
        dc_flash_seed_default(g_flash_ptr);
    }
    dc_periph_init(&g_periph, g_aica_ram, g_flash_ptr);
    /* Clear all 16 MiB Main RAM and 8 MiB VRAM so no Breakout artifacts collide with 0x00200000. */
    if (g_ram_ptr) {
        uint64_t *rp = (uint64_t *)g_ram_ptr;
        for (uint32_t i = 0u; i < (HYB_RAM_SIZE / 8u); ++i) rp[i] = 0u;
    }
    if (g_vram_ptr) {
        uint64_t *vp = (uint64_t *)g_vram_ptr;
        for (uint32_t i = 0u; i < (0x00800000u / 8u); ++i) vp[i] = 0u;
    }
    hyb_reset_fpga_for_guest(ctx->mmio_core);
    sh4_reset(&g_cpu);
    g_cpu.ram = g_ram_ptr;
    g_cpu.ram_size = HYB_RAM_SIZE;
    g_cpu.bios = g_bios_ptr;
    g_cpu.bios_size = HYB_BIOS_SIZE;
    g_cpu.coherent = (fes_sh4_coherent_t *)ctx->coherent_mem;
    g_cpu.read_cb = bus_read_cb;
    g_cpu.write_cb = bus_write_cb;
    g_cpu.sq_flush_cb = bus_sq_flush_cb;
    g_cpu.sleep_cb = hyb_sleep_cb;
    g_cpu.bus_user = &g_bus;
    g_last_holly_done = ctx->mmio_core ? (ctx->mmio_core[FES_SH4_MMIO_HOLLY_STAT / 4u] & 0x3FFFFFFFu) : 0u;
    __atomic_store_n(&st->bios_mode, 1u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->fb_r_ctrl, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->fb_r_size, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->fb_r_sof1, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->fb_r_sof2, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->live_frames, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->live_loads, st->live_loads + 1u, __ATOMIC_RELEASE);
    char bmsg[128];
    char *bp = app_str(bmsg, "DC_HYBRID_BIOS_BOOT src=");
    bp = app_str(bp, src_tag);
    bp = app_str(bp, " bytes=");
    bp = app_u64(bp, HYB_BIOS_SIZE);
    *bp++ = '\n';
    hyb_log(ctx, bmsg, (uint32_t)(bp - bmsg));
}

static void hyb_restore_sd_bios(const fes_routine_ctx_t *ctx) {
    if (!g_bios_from_unit0) {
        return;
    }
    g_bios_from_unit0 = 0u;
    if (g_sd_bios_bytes == HYB_BIOS_SIZE) {
        uint32_t n = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_BIOS, g_bios_ptr, HYB_BIOS_SIZE);
        g_bios_bytes = (n == HYB_BIOS_SIZE && dc_is_bios_image(g_bios_ptr, HYB_BIOS_SIZE)) ? HYB_BIOS_SIZE : 0u;
        g_sd_bios_bytes = g_bios_bytes;
    } else {
        g_bios_bytes = 0u;
        for (uint32_t i = 0u; i < 4096u; ++i) {
            g_bios_ptr[i] = 0u;
        }
    }
}

static void hyb_start_live_media(const fes_routine_ctx_t *ctx, dc_hyb_state_t *st, uint32_t probe_sig, uint32_t probe_sz) {
    sh4_jit_flush(&g_jit);
    if (probe_sz == HYB_BIOS_SIZE && ctx->shared_mem &&
        ctx->shared_bytes >= (uint64_t)HYB_MEDIA_BOUNCE_OFF + HYB_MEDIA_BOUNCE_SIZE) {
        uint32_t got = 0u;
        int rc = hyb_media_sync(ctx, HYB_MEDIA_UNIT_LIVE, 0u, HYB_MEDIA_BOUNCE_SIZE, &got);
        const uint8_t *bounce = (const uint8_t *)ctx->shared_mem + HYB_MEDIA_BOUNCE_OFF;
        if (rc == 0 && got == HYB_MEDIA_BOUNCE_SIZE && dc_is_bios_header(bounce, got, probe_sz)) {
            uint32_t n = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_LIVE, g_bios_ptr, HYB_BIOS_SIZE);
            if (n == HYB_BIOS_SIZE && dc_is_bios_image(g_bios_ptr, HYB_BIOS_SIZE)) {
                g_bios_from_unit0 = 1u;
                g_live_bytes = HYB_BIOS_SIZE;
                hyb_start_bios_mode(ctx, st, probe_sig, "unit0");
                return;
            }
            /* Unexpected partial read or mismatch after header probe: restore unit-1 BIOS. */
            g_bios_from_unit0 = 1u;
            hyb_restore_sd_bios(ctx);
        }
    }
    hyb_restore_sd_bios(ctx);
    g_live_active = 1u;
    g_bios_mode = 0u;
    g_tex_cache_dirty = 0u;
    g_lmmode0 = 0u;
    g_lmmode1 = 0u;
    g_scif_len = 0u;
    g_mdst = 0u;
    g_mden = 0u;
    g_c2dst = 0u;
    g_chcr2 = 0u;
    g_last_ext_irq = 0u;
    hyb_reset_fpga_for_guest(ctx->mmio_core);
    dc_periph_init(&g_periph, g_aica_ram, g_flash_ptr);
    g_live_bytes = hyb_load_live_elf_or_bin(ctx);
    g_live_sig = probe_sig;
    if (g_live_bytes == 0u) {
        g_live_active = 0u;
        return;
    }
    sh4_reset(&g_cpu);
    g_cpu.ram = g_ram_ptr;
    g_cpu.ram_size = HYB_RAM_SIZE;
    g_cpu.bios = (g_bios_bytes == HYB_BIOS_SIZE) ? g_bios_ptr : 0;
    g_cpu.bios_size = g_bios_bytes;
    g_cpu.coherent = (fes_sh4_coherent_t *)ctx->coherent_mem;
    g_cpu.read_cb = bus_read_cb;
    g_cpu.write_cb = bus_write_cb;
    g_cpu.sq_flush_cb = bus_sq_flush_cb;
    g_cpu.sleep_cb = hyb_sleep_cb;
    g_cpu.bus_user = &g_bus;
    sh4_set_sr(&g_cpu, SH4_SR_MD);
    sh4_write32(&g_cpu, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&g_cpu, SH4_MMIO_QACR1, 0x10u);
    g_cpu.pc = g_live_entry;
    g_cpu.pr = 0x8C00FFFCu;
    g_cpu.r[15] = 0x8CFFFE00u;
    g_cpu.in_delay_slot = 0u;
    g_last_holly_done = ctx->mmio_core[FES_SH4_MMIO_HOLLY_STAT / 4u] & 0x3FFFFFFFu;
    __atomic_store_n(&st->bios_mode, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->live_frames, 0u, __ATOMIC_RELEASE);
    __atomic_store_n(&st->live_loads, st->live_loads + 1u, __ATOMIC_RELEASE);
    char hmsg[128];
    char *hp = app_str(hmsg, "DC_HYBRID_MEDIA_HOTLOAD bytes=");
    hp = app_u64(hp, g_live_bytes);
    hp = app_str(hp, " entry=");
    hp = app_hex32(hp, g_live_entry);
    *hp++ = '\n';
    hyb_log(ctx, hmsg, (uint32_t)(hp - hmsg));
}

static void run_breakout_loop(fes_routine_ctx_t *ctx, dc_hyb_state_t *st) {
    volatile uint32_t *mmio = ctx->mmio_core;
    const uint32_t sbase = DC_BREAKOUT_STATE_ADDR & 0x00FFFFFFu;
    uint32_t frame_num = 0u;
    uint32_t prev_score = 0u;
    uint32_t slice_cnt = 0u;
    uint32_t live_frames = 0u;
    g_app_ctx = ctx;
    g_shared_st = st;
    init_breakout_holly(ctx, st);
    hyb_trigger_sfx(440u, 12000u);

    /* Probe MediaRing units 1 (dc_boot.bin), 2 (dc_flash.bin), 0 (live BIOS/homebrew). */
    g_bios_from_unit0 = 0u;
    g_sd_bios_bytes = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_BIOS, g_bios_ptr, HYB_BIOS_SIZE);
    if (g_sd_bios_bytes != HYB_BIOS_SIZE || !dc_is_bios_image(g_bios_ptr, HYB_BIOS_SIZE)) {
        g_sd_bios_bytes = 0u;
    }
    g_bios_bytes    = g_sd_bios_bytes;
    g_flash_bytes   = hyb_media_load_all(ctx, HYB_MEDIA_UNIT_FLASH, g_flash_ptr, HYB_FLASH_SIZE);
    if (g_flash_bytes != HYB_FLASH_SIZE) {
        dc_flash_seed_default(g_flash_ptr);
    }
    dc_periph_init(&g_periph, g_aica_ram, g_flash_ptr);
    {
        uint32_t init_sig = 0u;
        uint32_t init_sz = 0u;
        if (hyb_probe_live_media(ctx, &init_sz, &init_sig) == 0 && init_sz > 0u) {
            hyb_start_live_media(ctx, st, init_sig, init_sz);
        } else if (g_sd_bios_bytes == HYB_BIOS_SIZE && dc_is_bios_image(g_bios_ptr, HYB_BIOS_SIZE)) {
            g_live_bytes = 0u;
            g_live_sig = 0u;
            hyb_start_bios_mode(ctx, st, 0u, "unit1");
        } else {
            g_live_bytes = 0u;
            g_live_sig = 0u;
            g_live_active = 0u;
            g_bios_mode = 0u;
        }
    }
    {
        char mmsg[128];
        char *mp = mmsg;
        mp = app_str(mp, "DC_HYBRID_MEDIA bios=");  mp = app_u64(mp, g_bios_bytes);
        mp = app_str(mp, " flash=");                mp = app_u64(mp, g_flash_bytes);
        mp = app_str(mp, " live=");                 mp = app_u64(mp, g_live_bytes);
        mp = app_str(mp, " entry=");                mp = app_hex32(mp, g_live_active ? g_live_entry : DC_BREAKOUT_ENTRY_PC);
        *mp++ = '\n';
        hyb_log(ctx, mmsg, (uint32_t)(mp - mmsg));
    }
    g_cpu.bios_size = g_bios_bytes;

    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
        const uint32_t fb_idx = frame_num & 1u;
        g_maple_pad = sample_maple_pad(ctx);

        /* Periodically check MediaRing unit 0 for hot-loaded or ejected BIOS/ELF32/.bin media. */
        const uint32_t probe_period = g_live_active ? 64u : 15u;
        if ((slice_cnt % probe_period) == 0u) {
            uint32_t ps = 0u;
            uint32_t pz = 0u;
            if (hyb_probe_live_media(ctx, &pz, &ps) == 0) {
                if (pz > 0u && (g_live_bytes == 0u || ps != g_live_sig)) {
                    hyb_start_live_media(ctx, st, ps, pz);
                    live_frames = 0u;
                } else if (pz == 0u && g_live_bytes > 0u) {
                    hyb_scif_flush();
                    g_live_bytes = 0u;
                    g_live_sig = 0u;
                    live_frames = 0u;
                    hyb_restore_sd_bios(ctx);
                    if (g_sd_bios_bytes == HYB_BIOS_SIZE && g_bios_bytes == HYB_BIOS_SIZE &&
                        dc_is_bios_image(g_bios_ptr, HYB_BIOS_SIZE)) {
                        hyb_start_bios_mode(ctx, st, 0u, "unit1");
                    } else {
                        g_live_active = 0u;
                        g_bios_mode = 0u;
                        sh4_jit_flush(&g_jit);
                        init_breakout_holly(ctx, st);
                    }
                    __atomic_store_n(&st->live_frames, 0u, __ATOMIC_RELEASE);
                    hyb_log(ctx, "DC_HYBRID_MEDIA_EJECT\n", 22u);
                }
            }
        }
        ++slice_cnt;

        if (!g_live_active) {
            write_u32_le(g_ram_ptr + sbase + DC_BREAKOUT_OFF_FB_IDX, fb_idx);
        }

        const uint32_t done0 = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u] & 0x3FFFFFFFu;

        int ok = 0;
        if (g_live_active) {
            /* Live BIOS or homebrew owns its main loop; preserve CPU state across slices.
             * Real 59.94 Hz VBlanks & Holly IRQs come natively from FPGA pvr_display + root_bus. */
            static uint32_t s_last_vb_seq = 0u;
            static uint32_t s_bios_diag_cnt = 0u;
            static uint32_t s_bios_diag_slice = 0u;
            ok = 1;
            fes_sh4_coherent_t *coh = (fes_sh4_coherent_t *)ctx->coherent_mem;
            hyb_poll_holly_irq(mmio, coh);
            uint32_t step_budget = g_bios_mode ? 80000u : 20000u;
            for (uint32_t steps = 0u; steps < step_budget; ++steps) {
                if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
                    hyb_scif_flush();
                    return;
                }
                if (coh && __atomic_load_n(&coh->seq, __ATOMIC_ACQUIRE) != g_last_coh_seq) {
                    hyb_poll_holly_irq(mmio, coh);
                }
                if ((steps & 0x7Fu) == 0u) {
                    dc_periph_tick(&g_periph, g_cpu.cycles, 1u);
                    hyb_sync_ext_irq(mmio);
                    if (mmio) {
                        uint32_t cur_vb = mmio[FES_SH4_MMIO_DISP_VBLANK_SEQ / 4u];
                        if (cur_vb != s_last_vb_seq) {
                            s_last_vb_seq = cur_vb;
                            if ((g_mden & 1u) && (g_mdtsel & 1u)) {
                                hyb_handle_maple_dma(mmio);
                            }
                        }
                    }
                }
                int rc = sh4_jit_step_block(&g_jit, &g_cpu);
                if (rc == SH4_STEP_SLEEP) {
                    g_cpu.cycles += 64u;
                    continue;
                }
                if (rc != SH4_STEP_OK) {
                    ok = 0;
                    break;
                }
            }
            if (g_bios_mode) {
                if ((s_bios_diag_slice++ % 120u) == 0u && s_bios_diag_cnt < 24u) {
                    s_bios_diag_cnt++;
                    char dmsg[288];
                    char *dp = app_str(dmsg, "DC_HYBRID_BIOS_DIAG pc=");
                    dp = app_hex32(dp, g_cpu.pc);
                    dp = app_str(dp, " cyc=");      dp = app_u64(dp, g_cpu.cycles);
                    dp = app_str(dp, " lf=");       dp = app_u64(dp, live_frames);
                    dp = app_str(dp, " jit=");      dp = app_u64(dp, g_jit.blocks_compiled);
                    dp = app_str(dp, " g1=");       dp = app_u64(dp, g_periph.gdrom.g1_reset_seen);
                    dp = app_str(dp, " gdp=");      dp = app_u64(dp, g_periph.gdrom.pkt_cmds);
                    dp = app_str(dp, " mdm=");      dp = app_u64(dp, g_periph.modem.stage);
                    dp = app_str(dp, " aica=");     dp = app_u64(dp, g_periph.aica.arm.enabled);
                    dp = app_str(dp, " map=");      dp = app_u64(dp, g_periph.maple_devinfo_count);
                    dp = app_str(dp, " fbc=");      dp = app_hex32(dp, st ? st->fb_r_ctrl : 0u);
                    dp = app_str(dp, " fbs=");      dp = app_hex32(dp, st ? st->fb_r_size : 0u);
                    dp = app_str(dp, " s1=");       dp = app_hex32(dp, st ? st->fb_r_sof1 : 0u);
                    dp = app_str(dp, " s2=");       dp = app_hex32(dp, st ? st->fb_r_sof2 : 0u);
                    dp = app_str(dp, " hst=");      dp = app_hex32(dp, mmio ? mmio[FES_SH4_MMIO_HOLLY_STAT / 4u] : 0u);
                    dp = app_str(dp, " vbl=");      dp = app_u64(dp, mmio ? mmio[FES_SH4_MMIO_DISP_VBLANK_SEQ / 4u] : 0u);
                    *dp++ = '\n';
                    hyb_log(ctx, dmsg, (uint32_t)(dp - dmsg));
                }
            } else {
                s_bios_diag_slice = 0u;
                s_bios_diag_cnt = 0u;
            }
        } else {
            /* Bundled Holly Breakout 3D frame ABI: one full frame returning to 0x8C00FFFC. */
            g_cpu.pc = DC_BREAKOUT_ENTRY_PC;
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
            hyb_scif_flush();
            log_game_status(ctx, st, "DC_HYBRID_GAME HALT");
            break;
        }

        /* Wait for Holly ISP/TSP to finish rendering (bundled Breakout always submits a frame). */
        uint32_t hstat = 0u;
        if (!g_live_active) {
            for (uint32_t i = 0u; i < 4000000u; ++i) {
                if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
                    return;
                }
                hstat = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u];
                if ((hstat & 0x3FFFFFFFu) != done0) {
                    break;
                }
            }
            bus_raw_write32(mmio, PVR_FB_R_SOF1, fb_idx ? DC_BREAKOUT_FB1_BASE : DC_BREAKOUT_FB0_BASE);
            bus_raw_write32(mmio, PVR_FB_R_SOF2, fb_idx ? DC_BREAKOUT_FB1_BASE : DC_BREAKOUT_FB0_BASE);
            bus_raw_write32(mmio, PVR_SPG_CONTROL, 0u);
        } else {
            hstat = mmio[FES_SH4_MMIO_HOLLY_STAT / 4u];
            uint32_t cur_done = hstat & 0x3FFFFFFFu;
            if (cur_done != g_last_holly_done) {
                live_frames += (cur_done - g_last_holly_done);
                g_last_holly_done = cur_done;
                __atomic_store_n(&st->live_frames, live_frames, __ATOMIC_RELEASE);
            }
        }

        ++frame_num;
        __atomic_store_n(&st->front_fb_idx, fb_idx, __ATOMIC_RELEASE);
        if (!g_live_active) {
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
    hyb_scif_flush();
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
    uint32_t last_vb = 0u;
    while (!ctx->stop_req || __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) == 0u) {
        volatile uint32_t *pmmio = ctx->mmio_core;
        /* VSync-lock to Holly's 59.94 Hz / 50 Hz VBlank sequence counter (20 ms cap). */
        if (pmmio && ctx->cntfrq_hz > 0u) {
            uint64_t deadline = hyb_now_ticks() + (ctx->cntfrq_hz / 50u);
            while (pmmio[FES_SH4_MMIO_DISP_VBLANK_SEQ / 4u] == last_vb) {
                if (ctx->stop_req && __atomic_load_n(ctx->stop_req, __ATOMIC_ACQUIRE) != 0u) {
                    return;
                }
                if (hyb_now_ticks() >= deadline) {
                    break;
                }
#if defined(__aarch64__)
                __asm__ volatile("yield" ::: "memory");
#else
                break;
#endif
            }
            last_vb = pmmio[FES_SH4_MMIO_DISP_VBLANK_SEQ / 4u];
        }

        slot = fes_presenter_back_slot(ctx, slot);
        uint32_t *fb = (uint32_t *)ctx->scanout_slots[slot & 1u];
        if (fb) {
            uint32_t status = st ? __atomic_load_n(&st->status, __ATOMIC_ACQUIRE) : DC_HYB_STATUS_IDLE;
            uint32_t gframes = st ? __atomic_load_n(&st->game_frames, __ATOMIC_ACQUIRE) : 0u;
            uint32_t vram_ok = st ? __atomic_load_n(&st->vram_direct_ok, __ATOMIC_ACQUIRE) : 0u;
            uint32_t bios_on = st ? __atomic_load_n(&st->bios_mode, __ATOMIC_ACQUIRE) : 0u;

            if (status == DC_HYB_STATUS_PASS && gframes > 0u && vram_ok && ctx->hps_window_mem &&
                ctx->hps_window_bytes >= 0x00800000u) {
                uint32_t fb_sof1 = pmmio ? (pmmio[FES_SH4_MMIO_DISP_FB_ADDR / 4u] & 0x007FFFFCu) : 0u;
                uint32_t fb_sof2 = pmmio ? (pmmio[FES_SH4_MMIO_DISP_FB_SOF2 / 4u] & 0x007FFFFCu) : 0u;
                uint32_t fb_ctrl = pmmio ? pmmio[FES_SH4_MMIO_DISP_FB_CTRL / 4u] : 0u;
                uint32_t fb_size = pmmio ? pmmio[FES_SH4_MMIO_DISP_FB_SIZE / 4u] : 0u;
                uint32_t vo_info = pmmio ? pmmio[FES_SH4_MMIO_DISP_VO_INFO / 4u] : 0u;
                if (bios_on && st && (fb_ctrl & 1u) == 0u) {
                    uint32_t sc = __atomic_load_n(&st->fb_r_ctrl, __ATOMIC_ACQUIRE);
                    if (sc & 1u) {
                        fb_ctrl = sc;
                        fb_size = __atomic_load_n(&st->fb_r_size, __ATOMIC_ACQUIRE);
                        fb_sof1 = __atomic_load_n(&st->fb_r_sof1, __ATOMIC_ACQUIRE) & 0x007FFFFCu;
                        fb_sof2 = __atomic_load_n(&st->fb_r_sof2, __ATOMIC_ACQUIRE) & 0x007FFFFCu;
                    }
                }
                if (st && fb_sof2 == 0u) {
                    fb_sof2 = __atomic_load_n(&st->fb_r_sof2, __ATOMIC_ACQUIRE) & 0x007FFFFCu;
                }
                uint32_t depth   = (fb_ctrl >> 2) & 3u;
                uint32_t x_words = (fb_size & 0x3FFu) + 1u;
                uint32_t y_lines = ((fb_size >> 10) & 0x3FFu) + 1u;
                uint32_t modulus = (fb_size >> 20) & 0x3FFu;
                uint32_t rw      = (depth == 3u) ? x_words :
                                   (depth == 2u) ? ((x_words * 4u) / 3u) :
                                                   (x_words * 2u);
                uint32_t bpp_bytes = (depth == 3u) ? 4u : (depth == 2u) ? 3u : 2u;
                uint32_t field_pitch = (x_words + (modulus ? (modulus - 1u) : 0u)) * 4u;
                uint32_t bezel = bios_on ? (0xFF000000u | (vo_info & 0x00FFFFFFu)) : 0xFF060C18u;

                uint32_t interlaced = (y_lines <= 250u) ? 1u : 0u;
                if (interlaced && (fb_sof2 < fb_sof1 || (fb_sof2 - fb_sof1) > field_pitch)) {
                    uint32_t s1 = st ? (__atomic_load_n(&st->fb_r_sof1, __ATOMIC_ACQUIRE) & 0x007FFFFCu) : 0u;
                    uint32_t s2 = st ? (__atomic_load_n(&st->fb_r_sof2, __ATOMIC_ACQUIRE) & 0x007FFFFCu) : 0u;
                    if (s2 >= s1 && (s2 - s1) <= field_pitch && s1 + field_pitch * (y_lines - 1u) + rw * bpp_bytes <= 0x00800000u) {
                        fb_sof1 = s1;
                        fb_sof2 = s2;
                    } else {
                        fb_sof2 = fb_sof1 + (field_pitch >> 1);
                    }
                }
                uint32_t max_base   = (interlaced && fb_sof2 > fb_sof1) ? fb_sof2 : fb_sof1;

                if ((fb_ctrl & 1u) && rw == 640u && y_lines >= 200u && y_lines <= 480u &&
                    max_base + field_pitch * (y_lines - 1u) + rw * bpp_bytes <= 0x00800000u) {
                    if (st) {
                        __atomic_store_n(&st->disp_w, 640u, __ATOMIC_RELEASE);
                        __atomic_store_n(&st->disp_h, 480u, __ATOMIC_RELEASE);
                    }
                    const uint8_t *vram = (const uint8_t *)ctx->hps_window_mem;
                    for (uint32_t dy = 0u; dy < 720u; ++dy) {
                        uint32_t sy = (dy * 2u) / 3u;
                        uint32_t *drow = fb + dy * 1280u;
                        uint32_t row_off;
                        uint32_t valid_row = 1u;
                        if (!interlaced) {
                            if (sy >= y_lines) {
                                valid_row = 0u;
                                row_off = fb_sof1;
                            } else {
                                row_off = fb_sof1 + sy * field_pitch;
                            }
                        } else {
                            uint32_t pair = sy >> 1;
                            if (pair >= y_lines) {
                                valid_row = 0u;
                                row_off = fb_sof1;
                            } else {
                                uint32_t base_f = (sy & 1u) ? (fb_sof2 ? fb_sof2 : fb_sof1) : fb_sof1;
                                row_off = base_f + pair * field_pitch;
                            }
                        }
                        if (!valid_row || row_off + rw * bpp_bytes > 0x00800000u) {
                            for (uint32_t x = 0u; x < 1280u; ++x) {
                                drow[x] = bezel;
                            }
                            continue;
                        }
                        for (uint32_t x = 0u; x < 160u; ++x) {
                            drow[x] = bezel;
                            drow[1120u + x] = bezel;
                        }
                        if (depth == 3u) {
                            const uint32_t *srow = (const uint32_t *)(vram + row_off);
                            for (uint32_t dx = 0u; dx < 960u; ++dx) {
                                drow[160u + dx] = 0xFF000000u | srow[(dx * 2u) / 3u];
                            }
                        } else if (depth == 2u) {
                            const uint8_t *srow = vram + row_off;
                            for (uint32_t dx = 0u; dx < 960u; ++dx) {
                                uint32_t sx = (dx * 2u) / 3u;
                                uint32_t b = srow[sx * 3u + 0u];
                                uint32_t g = srow[sx * 3u + 1u];
                                uint32_t r = srow[sx * 3u + 2u];
                                drow[160u + dx] = 0xFF000000u | (r << 16) | (g << 8) | b;
                            }
                        } else if (depth == 0u) {
                            const uint16_t *srow = (const uint16_t *)(vram + row_off);
                            for (uint32_t dx = 0u; dx < 960u; ++dx) {
                                uint16_t c = srow[(dx * 2u) / 3u];
                                uint32_t r = ((c >> 10) & 0x1Fu) * 255u / 31u;
                                uint32_t g = ((c >> 5)  & 0x1Fu) * 255u / 31u;
                                uint32_t b =  (c        & 0x1Fu) * 255u / 31u;
                                drow[160u + dx] = 0xFF000000u | (r << 16) | (g << 8) | b;
                            }
                        } else {
                            const uint16_t *srow = (const uint16_t *)(vram + row_off);
                            for (uint32_t dx = 0u; dx < 960u; ++dx) {
                                uint16_t c = srow[(dx * 2u) / 3u];
                                uint32_t r = ((c >> 11) & 0x1Fu) * 255u / 31u;
                                uint32_t g = ((c >> 5)  & 0x3Fu) * 255u / 63u;
                                uint32_t b =  (c        & 0x1Fu) * 255u / 31u;
                                drow[160u + dx] = 0xFF000000u | (r << 16) | (g << 8) | b;
                            }
                        }
                    }
                } else if (bios_on) {
                    /* BIOS boot blank before video enable: show VO_BORDER_COL cleanly. */
                    if (st) {
                        __atomic_store_n(&st->disp_w, 640u, __ATOMIC_RELEASE);
                        __atomic_store_n(&st->disp_h, 480u, __ATOMIC_RELEASE);
                    }
                    for (uint32_t i = 0u; i < 1280u * 720u; ++i) {
                        fb[i] = bezel;
                    }
                } else {
                    uint32_t idx = __atomic_load_n(&st->front_fb_idx, __ATOMIC_ACQUIRE) & 1u;
                    uint32_t voff = ((fb_ctrl & 1u) && rw == 320u && y_lines == 240u &&
                                     fb_sof1 + 320u * 240u * 2u <= 0x00800000u)
                                    ? fb_sof1
                                    : (idx ? DC_BREAKOUT_FB1_BASE : DC_BREAKOUT_FB0_BASE);
                    if (st) {
                        __atomic_store_n(&st->disp_w, 320u, __ATOMIC_RELEASE);
                        __atomic_store_n(&st->disp_h, 240u, __ATOMIC_RELEASE);
                    }
                    const uint16_t *src = (const uint16_t *)((const uint8_t *)ctx->hps_window_mem + voff);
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
            /* Lossless 20-word (40-pixel) telemetry footer at row 719 (words 0..15 match M4/M5). */
            {
                const uint32_t words[20] = {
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
                    st ? __atomic_load_n(&st->disp_w, __ATOMIC_ACQUIRE) : 0u,
                    st ? __atomic_load_n(&st->disp_h, __ATOMIC_ACQUIRE) : 0u,
                    st ? __atomic_load_n(&st->live_loads, __ATOMIC_ACQUIRE) : 0u,
                    st ? __atomic_load_n(&st->live_frames, __ATOMIC_ACQUIRE) : 0u,
                };
                uint32_t *footer = fb + 719u * 1280u;
                for (uint32_t k = 0u; k < 20u; ++k) {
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
