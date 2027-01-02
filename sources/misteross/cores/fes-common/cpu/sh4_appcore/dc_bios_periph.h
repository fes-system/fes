/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * Freestanding Dreamcast BIOS & retail peripheral models for fes.dreamcast-hybrid.
 *
 * Zero libc/libm dependencies; compiles identically under host gcc and
 * freestanding aarch64-linux-gnu-gcc.
 */
#ifndef FES_DC_BIOS_PERIPH_H
#define FES_DC_BIOS_PERIPH_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define DC_FLASH_SIZE       0x00020000u /* 128 KiB */
#define DC_AICA_RAM_SIZE    0x00200000u /* 2 MiB */

/* Holly G1/G2/Maple/PVR/Sort physical bases (masked to 29 bits). */
#define DC_FLASH_BASE       0x00200000u
#define DC_FLASH_END        0x00220000u
#define DC_GDROM_BASE       0x005F7000u
#define DC_GDROM_END        0x005F7100u
#define DC_G1_CTRL_BASE     0x005F7400u
#define DC_G1_CTRL_END      0x005F7500u
#define DC_G2_DMA_BASE      0x005F7800u
#define DC_G2_DMA_END       0x005F78C0u
#define DC_PVR_DMA_BASE     0x005F7C00u
#define DC_PVR_DMA_END      0x005F7C20u
#define DC_MODEM_BASE       0x00600000u
#define DC_MODEM_END        0x00600800u
#define DC_AICA_REG_BASE    0x00700000u
#define DC_AICA_REG_END     0x00708000u
#define DC_AICA_RTC_BASE    0x00710000u
#define DC_AICA_RTC_END     0x00710010u
#define DC_AICA_RAM_BASE    0x00800000u
#define DC_AICA_RAM_END     0x00A00000u
#define DC_G2_EXP_BASE      0x01000000u
#define DC_G2_EXP_END       0x02000000u

/* Default Dreamcast AICA RTC epoch timestamp (~2001-01-01 in 1950-epoch secs). */
#define DC_AICA_RTC_DEFAULT 0x5FEC0000u

/* AMD/Fujitsu 128 KiB NOR flash command states (matches fes_dreamcast_flash.sv). */
typedef enum dc_flash_mode {
    DC_FLASH_ARRAY = 0,
    DC_FLASH_UNLOCK,
    DC_FLASH_COMMAND,
    DC_FLASH_PROGRAM,
    DC_FLASH_ERASE_UNLOCK,
    DC_FLASH_ERASE_CONFIRM,
    DC_FLASH_ERASE_SELECT,
    DC_FLASH_ID
} dc_flash_mode_t;

typedef struct dc_aica_arm {
    uint32_t r[16];
    uint32_t banks[6][7];
    uint32_t spsr[6];
    uint32_t psr;
    int32_t  credit;
    uint32_t enabled;
    uint32_t fault;
    uint32_t fault_pc;
    uint32_t fault_op;
} dc_aica_arm_t;

typedef struct dc_aica {
    uint8_t       *wave_ram; /* Caller-owned 2 MiB AICA Wave RAM (HYB_AICA_OFF) */
    uint32_t       master_control;
    uint32_t       arm_video_control;
    uint32_t       timers[3];
    uint32_t       dividers[3];
    uint32_t       irq_enable[2];
    uint32_t       irq_pending[2];
    uint32_t       irq_level[3];
    uint32_t       arm_irq_input_level;
    uint32_t       arm_irq_input;
    uint32_t       arm_irq_latch;
    uint32_t       arm_irq_pending;
    dc_aica_arm_t  arm;
    uint32_t       voices[64][18];
    uint32_t       effect_output[18];
    uint32_t       coefficients[128];
    uint32_t       addresses[64];
    uint32_t       program[512];
    uint32_t       dsp_work[(0x45C8u - 0x4000u) / 4u];
} dc_aica_t;

typedef struct dc_modem {
    uint32_t stage; /* 0=off, 1=reset, 2=ctrl_test, 3=dsp_test, 4=idle */
    uint8_t  regs[33];
    uint64_t deadline;
    uint32_t accessed;
} dc_modem_t;

typedef struct dc_gdrom {
    uint32_t phase; /* 0=idle,1=resetting,2=cmd_busy,3=recv_pkt,4=send_reply,5=set_mode */
    uint64_t deadline;
    uint8_t  status;
    uint8_t  error;
    uint8_t  reason;
    uint8_t  device;
    uint8_t  command;
    uint8_t  control;
    uint8_t  sense;
    uint8_t  features;
    uint8_t  sector_count;
    uint8_t  asc;
    uint16_t count;
    uint32_t irq;
    uint32_t unsupported;
    uint8_t  packet[12];
    uint8_t  reply[408];
    uint8_t  mode[32];
    uint32_t position;
    uint32_t reply_size;
    uint32_t mode_end;
    uint32_t pkt_cmds;
    /* G1 control / ROM reactivation registers (0x005F7400..0x005F74FC). */
    uint32_t g1_rom_status;
    uint32_t g1_reset_seen;
    uint32_t g1_regs[64];
} dc_gdrom_t;

typedef struct dc_bios_periph {
    uint8_t        *flash; /* Caller-owned 128 KiB Flash ROM (HYB_FLASH_OFF) */
    dc_flash_mode_t flash_mode;
    uint32_t        flash_writes;

    uint32_t        rtc_seconds;
    uint32_t        rtc_write_enable;
    uint32_t        rtc_sample_acc;

    dc_aica_t       aica;
    dc_modem_t      modem;
    dc_gdrom_t      gdrom;

    /* G2 DMA register shadows (0x005F7800..0x005F78BC). */
    uint32_t        g2_regs[48];
    /* PVR DMA register shadows (0x005F7C00..0x005F7C1C). */
    uint32_t        pvr_dma_regs[8];

    /* Diagnostics / telemetry. */
    uint32_t        maple_devinfo_count;
    uint32_t        maple_getcond_count;
    uint32_t        last_gdrom_cmd;
    uint32_t        last_gdrom_pkt;
    uint32_t        last_unhandled_addr;
} dc_bios_periph_t;

/* Active-low Dreamcast Maple controller button mask (matches KOS / Maple spec). */
#define DC_PAD_C      (1u << 0)
#define DC_PAD_B      (1u << 1)
#define DC_PAD_A      (1u << 2)
#define DC_PAD_START  (1u << 3)
#define DC_PAD_UP     (1u << 4)
#define DC_PAD_DOWN   (1u << 5)
#define DC_PAD_LEFT   (1u << 6)
#define DC_PAD_RIGHT  (1u << 7)
#define DC_PAD_Z      (1u << 8)
#define DC_PAD_Y      (1u << 9)
#define DC_PAD_X      (1u << 10)
#define DC_PAD_D      (1u << 11)

/* Seed a valid 128 KiB US/English NTSC Dreamcast Flash ROM image. */
void dc_flash_seed_default(uint8_t *flash_128k);

/* Reset all peripheral state while keeping caller-owned wave_ram and flash pointers. */
void dc_periph_init(dc_bios_periph_t *p, uint8_t *aica_ram_2m, uint8_t *flash_128k);

/* Advance AICA ARM7/timers, RTC, and GD-ROM timed phases. */
void dc_periph_tick(dc_bios_periph_t *p, uint64_t sh4_cycles, uint32_t audio_samples);

/* Returns Holly ASIC external IRQ level bits: bit 0 = GD-ROM, bit 1 = AICA. */
uint32_t dc_periph_ext_irq_level(const dc_bios_periph_t *p);

/* Returns 1 if address (29-bit phys) was serviced, 0 otherwise. */
int dc_periph_read(dc_bios_periph_t *p, uint64_t sh4_cycles, uint32_t p29, uint32_t size, uint32_t *out);
int dc_periph_write(dc_bios_periph_t *p, uint64_t sh4_cycles, uint32_t p29, uint32_t val, uint32_t size);

/* Execute a G2 AICA DMA transfer from Main RAM to AICA Wave RAM. Returns 1 if ISTNRM bit 15 should pulse. */
int dc_g2_dma_kick(dc_bios_periph_t *p, uint8_t *main_ram, uint32_t ram_size);

/* Execute a full Maple DMA descriptor walk (full 29-word SEGA-licensed DEVINFO + GETCOND). */
void dc_maple_handle_dma(dc_bios_periph_t *p,
                         uint8_t *main_ram,
                         uint32_t ram_size,
                         uint32_t mdstar,
                         uint32_t mden,
                         uint32_t pad_buttons_active_high,
                         uint8_t joyx,
                         uint8_t joyy,
                         uint8_t ltrig,
                         uint8_t rtrig);

/* Utility: returns 1 if a prefix buffer matches a 2 MiB Sega Dreamcast BIOS ROM header. */
int dc_is_bios_header(const uint8_t *hdr, uint32_t hdr_len, uint32_t total_size);

/* Utility: returns 1 if buffer matches a 2 MiB Sega Dreamcast BIOS ROM image. */
int dc_is_bios_image(const uint8_t *buf, uint32_t size);

#ifdef __cplusplus
}
#endif

#endif /* FES_DC_BIOS_PERIPH_H */
