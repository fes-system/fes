/* SPDX-License-Identifier: GPL-3.0-or-later */
/*
 * Freestanding C11 Dreamcast BIOS & retail peripheral models for
 * fes.dreamcast-hybrid (Option 1).
 *
 * Direct freestanding ports of:
 *   - sources/libmister-runtime/src/native/dreamcast/aica_arm.h
 *   - sources/libmister-runtime/src/native/dreamcast/bios_g2_devices.h
 *   - sources/libmister-runtime/src/native/dreamcast/bios_gdrom.h
 *   - sources/misteross/cores/fes-common/rtl/sh4/bios_maple_pad.h
 *   - sources/misteross/boards/de25nano/dreamcast/fes_dreamcast_flash.sv
 */
#include "dc_bios_periph.h"

/* ------------------------------------------------------------------ */
/* Zero-libc helpers                                                   */
/* ------------------------------------------------------------------ */

static void dc_memzero(void *dst, uint32_t n) {
    uint8_t *b = (uint8_t *)dst;
    for (uint32_t i = 0u; i < n; ++i) {
        b[i] = 0u;
    }
}

static void dc_memset_byte(void *dst, uint8_t v, uint32_t n) {
    uint8_t *b = (uint8_t *)dst;
    for (uint32_t i = 0u; i < n; ++i) {
        b[i] = v;
    }
}

static void dc_memcpy_bytes(void *dst, const void *src, uint32_t n) {
    uint8_t *d = (uint8_t *)dst;
    const uint8_t *s = (const uint8_t *)src;
    for (uint32_t i = 0u; i < n; ++i) {
        d[i] = s[i];
    }
}

static uint32_t dc_rd32_le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static void dc_wr32_le(uint8_t *p, uint32_t v) {
    p[0] = (uint8_t)(v & 0xFFu);
    p[1] = (uint8_t)((v >> 8) & 0xFFu);
    p[2] = (uint8_t)((v >> 16) & 0xFFu);
    p[3] = (uint8_t)((v >> 24) & 0xFFu);
}

static int dc_memeq_cstr(const uint8_t *p, const char *s, uint32_t n) {
    for (uint32_t i = 0u; i < n; ++i) {
        if (p[i] != (uint8_t)s[i]) {
            return 0;
        }
    }
    return 1;
}

int dc_is_bios_header(const uint8_t *hdr, uint32_t hdr_len, uint32_t total_size) {
    if (!hdr || total_size != 0x00200000u || hdr_len < 0x7C0u) {
        return 0;
    }
    /* Dreamcast retail BIOS images carry "SEGA SEGAKATANA" at +0x7B0. */
    if (dc_memeq_cstr(hdr + 0x7B0u, "SEGA SEGAKATANA", 15u)) {
        return 1;
    }
    return 0;
}

int dc_is_bios_image(const uint8_t *buf, uint32_t size) {
    return dc_is_bios_header(buf, size, size);
}

/* ------------------------------------------------------------------ */
/* 128 KiB NOR Flash (AMD/Fujitsu command FSM + factory seeding)       */
/* ------------------------------------------------------------------ */

void dc_flash_seed_default(uint8_t *flash_128k) {
    if (!flash_128k) {
        return;
    }
    static const char factory_record[16] = "00110Dreamcast  "; /* NTSC / US / English */
    static const char partition_sig[16]  = "KATANA_FLASH____";
    static const uint32_t part_offs[3]   = { 0x1C000u, 0x10000u, 0x00000u };

    dc_memset_byte(flash_128k, 0xFFu, DC_FLASH_SIZE);
    dc_memcpy_bytes(flash_128k + 0x1A000u, factory_record, 16u);
    dc_memcpy_bytes(flash_128k + 0x1A0A0u, factory_record, 16u);
    for (uint32_t i = 0u; i < 3u; ++i) {
        uint32_t off = part_offs[i];
        dc_memcpy_bytes(flash_128k + off, partition_sig, 16u);
        flash_128k[off + 16u] = (uint8_t)(2u + i);
        flash_128k[off + 17u] = 0u;
    }
}

static void dc_flash_erase_range(dc_bios_periph_t *p, uint32_t first, uint32_t last) {
    if (!p->flash) {
        return;
    }
    if (last > DC_FLASH_SIZE) {
        last = DC_FLASH_SIZE;
    }
    for (uint32_t addr = first; addr < last; ++addr) {
        /* Protected factory sector: 0x1A000..0x1BFFF */
        if (addr >= 0x1A000u && addr < 0x1C000u) {
            continue;
        }
        p->flash[addr] = 0xFFu;
    }
}

static void dc_flash_write_byte(dc_bios_periph_t *p, uint32_t off, uint8_t val) {
    if (!p->flash || off >= DC_FLASH_SIZE) {
        return;
    }
    uint32_t unlock_addr = off & 0xFFFu;
    int first_unlock  = (unlock_addr == 0x555u) || (unlock_addr == 0xAAAu);
    int second_unlock = ((off & 0xFFFFu) == 0x02AAu) || ((off & 0xFFFFu) == 0x2AAAu) || (unlock_addr == 0x555u);
    int protected_sec = (off >= 0x1A000u && off < 0x1C000u);

    switch (p->flash_mode) {
    case DC_FLASH_ARRAY:
        if (first_unlock && val == 0xAAu) p->flash_mode = DC_FLASH_UNLOCK;
        break;
    case DC_FLASH_UNLOCK:
        p->flash_mode = (second_unlock && val == 0x55u) ? DC_FLASH_COMMAND : DC_FLASH_ARRAY;
        break;
    case DC_FLASH_COMMAND:
        if (val == 0xA0u)      p->flash_mode = DC_FLASH_PROGRAM;
        else if (val == 0x80u) p->flash_mode = DC_FLASH_ERASE_UNLOCK;
        else if (val == 0x90u) p->flash_mode = DC_FLASH_ID;
        else                   p->flash_mode = DC_FLASH_ARRAY;
        break;
    case DC_FLASH_PROGRAM:
        if (!protected_sec) {
            p->flash[off] &= val; /* NOR flash can only clear bits during program. */
            p->flash_writes += 1u;
        }
        p->flash_mode = DC_FLASH_ARRAY;
        break;
    case DC_FLASH_ERASE_UNLOCK:
        p->flash_mode = (first_unlock && val == 0xAAu) ? DC_FLASH_ERASE_CONFIRM : DC_FLASH_ARRAY;
        break;
    case DC_FLASH_ERASE_CONFIRM:
        p->flash_mode = (second_unlock && val == 0x55u) ? DC_FLASH_ERASE_SELECT : DC_FLASH_ARRAY;
        break;
    case DC_FLASH_ERASE_SELECT:
        if (val == 0x10u) {
            dc_flash_erase_range(p, 0u, DC_FLASH_SIZE);
            p->flash_writes += 1u;
        } else if (val == 0x30u && !protected_sec) {
            uint32_t first = 0u, last = 0x10000u;
            if (off < 0x10000u)      { first = 0x00000u; last = 0x10000u; }
            else if (off < 0x18000u) { first = 0x10000u; last = 0x18000u; }
            else if (off < 0x1A000u) { first = 0x18000u; last = 0x1A000u; }
            else                     { first = 0x1C000u; last = 0x20000u; }
            dc_flash_erase_range(p, first, last);
            p->flash_writes += 1u;
        }
        p->flash_mode = DC_FLASH_ARRAY;
        break;
    case DC_FLASH_ID:
        if (val == 0xF0u || val == 0xFFu) {
            p->flash_mode = DC_FLASH_ARRAY;
        }
        break;
    default:
        p->flash_mode = DC_FLASH_ARRAY;
        break;
    }
}

static uint8_t dc_flash_read_byte(const dc_bios_periph_t *p, uint32_t off) {
    if (!p->flash || off >= DC_FLASH_SIZE) {
        return 0xFFu;
    }
    if (p->flash_mode == DC_FLASH_ID) {
        if ((off & 3u) == 0u) return 0x04u; /* Fujitsu manufacturer ID */
        if ((off & 3u) == 1u) return 0xADu; /* MBM29LV001/002 family */
        return 0x00u;
    }
    return p->flash[off];
}

/* ------------------------------------------------------------------ */
/* AICA + ARM7DI interpreter                                           */
/* ------------------------------------------------------------------ */

#define ARM_N (1u << 31)
#define ARM_Z (1u << 30)
#define ARM_C (1u << 29)
#define ARM_V (1u << 28)

static const uint16_t k_voice_masks[18] = {
    0x47FFu, 0xFFFFu, 0xFFFFu, 0xFFFFu, 0xFFDFu, 0x7FFFu, 0x7BFFu, 0xFFFFu,
    0x00FFu, 0x0F1Fu, 0xFF7Fu, 0x1FFFu, 0x1FFFu, 0x1FFFu, 0x1FFFu, 0x1FFFu,
    0x1F1Fu, 0x1F1Fu
};

static uint32_t dc_arm_bank(uint32_t psr) {
    switch (psr & 31u) {
    case 0x11u: return 1u;
    case 0x12u: return 2u;
    case 0x13u: return 3u;
    case 0x17u: return 4u;
    case 0x1Bu: return 5u;
    default:    return 0u;
    }
}

static void dc_arm_set_psr(dc_aica_arm_t *arm, uint32_t psr) {
    uint32_t old = dc_arm_bank(arm->psr);
    uint32_t nxt = dc_arm_bank(psr);
    if (old != nxt) {
        for (uint32_t i = 8u; i < 15u; ++i) {
            uint32_t from = (i < 13u && old != 1u) ? 0u : old;
            uint32_t to   = (i < 13u && nxt != 1u) ? 0u : nxt;
            arm->banks[from][i - 8u] = arm->r[i];
            arm->r[i] = arm->banks[to][i - 8u];
        }
    }
    arm->psr = psr;
}

static void dc_arm_exception(dc_aica_arm_t *arm, uint32_t mode, uint32_t vec, uint32_t link, uint32_t mask) {
    uint32_t old = arm->psr;
    dc_arm_set_psr(arm, (old & ~0x3Fu) | mode | mask);
    arm->spsr[dc_arm_bank(arm->psr)] = old;
    arm->r[14] = link;
    arm->r[15] = vec;
}

static int dc_arm_cond(uint32_t psr, uint32_t cond) {
    int n = (psr & ARM_N) != 0u;
    int z = (psr & ARM_Z) != 0u;
    int c = (psr & ARM_C) != 0u;
    int v = (psr & ARM_V) != 0u;
    switch (cond >> 1) {
    case 0u: return z != (int)(cond & 1u);
    case 1u: return c != (int)(cond & 1u);
    case 2u: return n != (int)(cond & 1u);
    case 3u: return v != (int)(cond & 1u);
    case 4u: return (c && !z) != (int)(cond & 1u);
    case 5u: return (n == v) != (int)(cond & 1u);
    case 6u: return (!z && n == v) != (int)(cond & 1u);
    default: return cond == 14u;
    }
}

static uint32_t dc_arm_ror(uint32_t v, uint32_t n) {
    n &= 31u;
    return n ? ((v >> n) | (v << (32u - n))) : v;
}

static uint32_t dc_arm_shift(uint32_t v, uint32_t kind, uint32_t count, int imm, int *carry) {
    if (count == 0u) {
        if (!imm || kind == 0u) return v;
        if (kind == 3u) {
            int low = (v & 1u) != 0u;
            v = (v >> 1) | (*carry ? ARM_N : 0u);
            *carry = low;
            return v;
        }
        count = 32u;
    }
    switch (kind) {
    case 0u:
        *carry = (count <= 32u) && (((v >> (32u - count)) & 1u) != 0u);
        return (count < 32u) ? (v << count) : 0u;
    case 1u:
        *carry = (count <= 32u) && (((v >> (count - 1u)) & 1u) != 0u);
        return (count < 32u) ? (v >> count) : 0u;
    case 2u: {
        uint32_t bit = (count >= 32u) ? 31u : (count - 1u);
        *carry = ((v >> bit) & 1u) != 0u;
        return (count < 32u) ? ((v >> count) | ((v & ARM_N) ? (~0u << (32u - count)) : 0u))
                             : ((v & ARM_N) ? ~0u : 0u);
    }
    default:
        v = dc_arm_ror(v, count);
        *carry = (v & ARM_N) != 0u;
        return v;
    }
}

static void dc_aica_latch_arm_irq(dc_aica_t *a) {
    if (a->arm_irq_pending || !a->arm_irq_input) return;
    a->arm_irq_latch = a->arm_irq_input_level;
    a->arm_irq_pending = 1u;
}

static void dc_aica_update_arm_irq(dc_aica_t *a) {
    uint32_t pending = a->irq_pending[0] & a->irq_enable[0];
    a->arm_irq_input = (pending != 0u) ? 1u : 0u;
    if (!pending) return;
    uint32_t src = 0u;
    while (!(pending & (1u << src))) ++src;
    if (src > 7u) src = 7u;
    a->arm_irq_input_level = 0u;
    for (uint32_t i = 0u; i < 3u; ++i) {
        a->arm_irq_input_level |= ((a->irq_level[i] >> src) & 1u) << i;
    }
    dc_aica_latch_arm_irq(a);
}

static int dc_aica_access(dc_aica_t *a, uint32_t address, int pio, int write, uint8_t mask, uint32_t wdata, uint32_t *rdata) {
    if (address >= DC_AICA_RAM_BASE && address < DC_AICA_RAM_END) {
        if (!a->wave_ram) {
            *rdata = 0u;
            return 1;
        }
        uint8_t *word = a->wave_ram + (address - DC_AICA_RAM_BASE);
        uint32_t r = 0u;
        for (uint32_t lane = 0u; lane < 4u; ++lane) {
            if (write && (mask & (1u << lane))) {
                word[lane] = (uint8_t)(wdata >> (8u * lane));
            }
            r |= (uint32_t)word[lane] << (8u * lane);
        }
        *rdata = r;
        return 1;
    }
    if (!pio || address < DC_AICA_REG_BASE || address >= DC_AICA_REG_END) {
        return 0;
    }
    uint32_t lanes = ((mask & 1u) ? 0xFFu : 0u) | ((mask & 2u) ? 0xFF00u : 0u);
    uint32_t offset = address - DC_AICA_REG_BASE;
    uint32_t irq = (offset >= 0x28B4u) ? 1u : 0u;
    uint32_t *reg = 0;
    uint32_t writable = 0u;

    switch (offset) {
    case 0x2800u:
        reg = &a->master_control;
        writable = 0x830Fu;
        break;
    case 0x2890u:
    case 0x2894u:
    case 0x2898u: {
        uint32_t idx = (offset - 0x2890u) / 4u;
        reg = &a->timers[idx];
        writable = 0x7FFu;
        if (write && ((*reg ^ wdata) & lanes & 0x700u)) {
            a->dividers[idx] = 0u;
        }
        break;
    }
    case 0x289Cu:
    case 0x28B4u:
        reg = &a->irq_enable[irq];
        writable = 0x7FFu;
        break;
    case 0x28A0u:
    case 0x28B8u:
        if (write && (wdata & lanes & (1u << 5))) {
            a->irq_pending[irq] |= (1u << 5);
            if (irq == 0u) dc_aica_update_arm_irq(a);
        }
        *rdata = a->irq_pending[irq];
        return 1;
    case 0x28A4u:
    case 0x28BCu:
        if (write) {
            a->irq_pending[irq] &= ~(wdata & lanes & 0x7FFu);
            if (irq == 0u) dc_aica_update_arm_irq(a);
        }
        *rdata = 0u;
        return 1;
    case 0x28A8u:
    case 0x28ACu:
    case 0x28B0u:
        reg = &a->irq_level[(offset - 0x28A8u) / 4u];
        writable = 0xFFu;
        break;
    case 0x2C00u: {
        uint32_t sel = lanes & 0xFF01u;
        if (write) {
            a->arm_video_control = (a->arm_video_control & ~sel) | (wdata & sel);
            if (sel & 1u) {
                uint32_t held = wdata & 1u;
                if (!a->arm.enabled && !held) {
                    a->arm_irq_input = 0u;
                    a->arm_irq_input_level = 0u;
                    a->arm_irq_pending = 0u;
                    a->arm_irq_latch = 0u;
                    dc_memzero(&a->arm, sizeof(a->arm));
                    a->arm.psr = 0xD3u;
                }
                a->arm.enabled = !held;
            }
        }
        *rdata = a->arm_video_control;
        return 1;
    }
    default:
        if (offset < 0x2000u && (offset & 0x7Fu) < 0x48u) {
            uint32_t field = (offset & 0x7Fu) / 4u;
            reg = &a->voices[offset / 0x80u][field];
            writable = k_voice_masks[field];
        } else if (offset >= 0x2000u && offset < 0x2048u) {
            reg = &a->effect_output[(offset - 0x2000u) / 4u];
            writable = 0x0F1Fu;
        } else if (offset >= 0x3000u && offset < 0x3200u) {
            reg = &a->coefficients[(offset - 0x3000u) / 4u];
            writable = 0xFFF8u;
        } else if (offset >= 0x3200u && offset < 0x3300u) {
            reg = &a->addresses[(offset - 0x3200u) / 4u];
            writable = 0xFFFFu;
        } else if (offset >= 0x3400u && offset < 0x3C00u) {
            reg = &a->program[(offset - 0x3400u) / 4u];
            writable = 0xFFFFu;
        } else if (offset >= 0x4000u && offset < 0x45C8u) {
            reg = &a->dsp_work[(offset - 0x4000u) / 4u];
            if (offset >= 0x45C0u)                    writable = 0u;
            else if (offset >= 0x4580u || (offset & 4u)) writable = 0xFFFFu;
            else                                      writable = (offset >= 0x4500u) ? 0xFu : 0xFFu;
        } else {
            *rdata = 0u;
            return 1;
        }
        break;
    }

    if (write) {
        uint32_t sel = lanes & writable;
        *reg = (*reg & ~sel) | (wdata & sel);
        if (offset == 0x289Cu) dc_aica_update_arm_irq(a);
    }
    *rdata = *reg;
    return 1;
}

static uint32_t dc_aica_arm_read(dc_aica_t *a, uint32_t address, uint32_t width) {
    address &= 0x00FFFFFFu;
    if (address < DC_AICA_RAM_BASE) {
        if (!a->wave_ram) return 0u;
        uint32_t idx = (address & (DC_AICA_RAM_SIZE - 1u)) & ~(width - 1u);
        uint32_t word = 0u;
        for (uint32_t i = 0u; i < width; ++i) {
            word |= (uint32_t)a->wave_ram[idx + i] << (8u * i);
        }
        uint32_t rot = (address & 3u) * 8u;
        return (width == 4u && rot) ? ((word >> rot) | (word << (32u - rot))) : word;
    }
    uint32_t offset = address & 0x7FFFu;
    if (offset == 0x2D00u) return a->arm_irq_latch;
    if (offset == 0x2D04u) return 0u;
    uint32_t word = 0u;
    (void)dc_aica_access(a, DC_AICA_REG_BASE + (offset & ~3u), 1, 0, 0xFu, 0u, &word);
    return (word >> (8u * (offset & 3u))) & ((width == 1u) ? 0xFFu : 0xFFFFu);
}

static void dc_aica_arm_write(dc_aica_t *a, uint32_t address, uint32_t width, uint32_t value) {
    address &= 0x00FFFFFFu;
    if (address < DC_AICA_RAM_BASE) {
        if (!a->wave_ram) return;
        uint32_t idx = (address & (DC_AICA_RAM_SIZE - 1u)) & ~(width - 1u);
        for (uint32_t i = 0u; i < width; ++i) {
            a->wave_ram[idx + i] = (uint8_t)(value >> (8u * i));
        }
        return;
    }
    uint32_t offset = address & 0x7FFFu;
    if (offset == 0x2D00u) return;
    if (offset == 0x2D04u) {
        if (value & 1u) {
            a->arm_irq_pending = 0u;
            dc_aica_latch_arm_irq(a);
        }
        return;
    }
    uint32_t reply = 0u;
    uint32_t lane = offset & 3u;
    uint8_t m = (uint8_t)(((width == 1u) ? 1u : 3u) << lane);
    (void)dc_aica_access(a, DC_AICA_REG_BASE + (offset & ~3u), 1, 1, m, value << (8u * lane), &reply);
}

static inline uint32_t dc_arm_reg(const dc_aica_arm_t *arm, uint32_t pc, uint32_t i) {
    return (i == 15u) ? (pc + 8u) : arm->r[i];
}

static inline void dc_arm_result(dc_aica_arm_t *arm, uint32_t dst, uint32_t val, int restore) {
    if (dst == 15u && restore && dc_arm_bank(arm->psr)) {
        dc_arm_set_psr(arm, arm->spsr[dc_arm_bank(arm->psr)]);
    }
    arm->r[dst] = (dst == 15u) ? (val & ~3u) : val;
}

static uint32_t dc_arm_add(uint32_t x, uint32_t y, int cy, int *carry, int *ov) {
    uint64_t sum = (uint64_t)x + (uint64_t)y + (uint64_t)(cy ? 1u : 0u);
    uint32_t out = (uint32_t)sum;
    *carry = (sum >> 32) != 0u;
    *ov = ((~(x ^ y) & (x ^ out) & ARM_N) != 0u);
    return out;
}

static uint32_t dc_arm_step(dc_aica_t *a) {
    dc_aica_arm_t *arm = &a->arm;
    uint32_t pc = arm->r[15];
    if (a->arm_irq_pending && !(arm->psr & 0x40u)) {
        dc_arm_exception(arm, 0x11u, 0x1Cu, pc + 4u, 0xC0u);
        return 3u;
    }
    uint32_t op = dc_aica_arm_read(a, pc, 4u);
    arm->r[15] = pc + 4u;
    if (!dc_arm_cond(arm->psr, op >> 28)) {
        return 1u;
    }
    uint32_t rd = (op >> 12) & 15u;
    uint32_t rn = (op >> 16) & 15u;
    uint32_t rm = op & 15u;

    /* BX */
    if ((op & 0x0FFFFFF0u) == 0x012FFF10u) {
        uint32_t t = dc_arm_reg(arm, pc, rm);
        if (t & 1u) { arm->fault = 1u; arm->fault_pc = pc; arm->fault_op = op; return 1u; }
        dc_arm_result(arm, 15u, t, 0);
        return 3u;
    }
    /* B / BL */
    if ((op & 0x0E000000u) == 0x0A000000u) {
        if (op & (1u << 24)) arm->r[14] = pc + 4u;
        uint32_t off = (op & 0x00FFFFFFu) << 2;
        if (off & 0x02000000u) off |= 0xFC000000u;
        arm->r[15] = pc + 8u + off;
        return 3u;
    }
    /* MRS */
    if ((op & 0x0FBF0FFFu) == 0x010F0000u) {
        uint32_t v = (op & (1u << 22)) ? arm->spsr[dc_arm_bank(arm->psr)] : arm->psr;
        dc_arm_result(arm, rd, v, 0);
        return 1u;
    }
    /* MSR */
    if ((op & 0x0DB0F000u) == 0x0120F000u && ((op & (1u << 25)) || !(op & 0xFF0u))) {
        uint32_t mask = 0u;
        for (uint32_t i = 0u; i < 4u; ++i) {
            if (op & (1u << (16u + i))) mask |= 0xFFu << (8u * i);
        }
        uint32_t v = (op & (1u << 25)) ? dc_arm_ror(op & 255u, ((op >> 8) & 15u) * 2u) : dc_arm_reg(arm, pc, rm);
        if (op & (1u << 22)) {
            uint32_t bk = dc_arm_bank(arm->psr);
            if (bk) arm->spsr[bk] = (arm->spsr[bk] & ~mask) | (v & mask);
        } else {
            mask &= ((arm->psr & 31u) == 0x10u) ? 0xF0000000u : 0xF00000DFu;
            dc_arm_set_psr(arm, (arm->psr & ~mask) | (v & mask));
        }
        return 1u;
    }
    /* MUL / MLA */
    if ((op & 0x0FC000F0u) == 0x00000090u) {
        uint32_t v = dc_arm_reg(arm, pc, rm) * dc_arm_reg(arm, pc, (op >> 8) & 15u);
        if (op & (1u << 21)) v += dc_arm_reg(arm, pc, rd);
        dc_arm_result(arm, rn, v, 0);
        if (op & (1u << 20)) {
            arm->psr = (arm->psr & ~(ARM_N | ARM_Z)) | (v & ARM_N) | ((v == 0u) ? ARM_Z : 0u);
        }
        return 3u;
    }
    /* LDM / STM */
    if ((op & 0x0E000000u) == 0x08000000u) {
        uint32_t list = op & 0xFFFFu;
        uint32_t count = 0u;
        for (uint32_t i = 0u; i < 16u; ++i) count += (list >> i) & 1u;
        if (!count) { arm->fault = 1u; arm->fault_pc = pc; arm->fault_op = op; return 1u; }
        int pre  = (op & (1u << 24)) != 0u;
        int up   = (op & (1u << 23)) != 0u;
        int user = (op & (1u << 22)) != 0u;
        int wb   = (op & (1u << 21)) != 0u;
        int load = (op & (1u << 20)) != 0u;
        if (user && !(load && (list & 0x8000u))) { arm->fault = 1u; arm->fault_pc = pc; arm->fault_op = op; return 1u; }
        uint32_t base = dc_arm_reg(arm, pc, rn);
        uint32_t addr = up ? (base + (pre ? 4u : 0u)) : (base - 4u * count + (pre ? 0u : 4u));
        uint32_t next_pc = 0u;
        for (uint32_t i = 0u; i < 16u; ++i) {
            if (!((list >> i) & 1u)) continue;
            if (load) {
                uint32_t w = dc_aica_arm_read(a, addr, 4u);
                if (i == 15u) next_pc = w;
                else dc_arm_result(arm, i, w, 0);
            } else {
                dc_aica_arm_write(a, addr, 4u, (i == 15u) ? (pc + 12u) : dc_arm_reg(arm, pc, i));
            }
            addr += 4u;
        }
        if (wb && !(load && (list & (1u << rn)))) {
            arm->r[rn] = up ? (base + 4u * count) : (base - 4u * count);
        }
        if (load && (list & 0x8000u)) {
            dc_arm_result(arm, 15u, next_pc, user);
        }
        return count + 2u;
    }
    /* LDR/STR/LDRH/STRH/LDRSB/LDRSH */
    int half = ((op & 0x0E000090u) == 0x00000090u) && ((op & 0x60u) != 0u);
    if (half || (op & 0x0C000000u) == 0x04000000u) {
        int pre  = (op & (1u << 24)) != 0u;
        int up   = (op & (1u << 23)) != 0u;
        int wb   = (op & (1u << 21)) != 0u;
        int load = (op & (1u << 20)) != 0u;
        uint32_t off = op & 0xFFFu;
        int carry = (arm->psr & ARM_C) != 0u;
        uint32_t kind = (op >> 5) & 3u;
        if (half) {
            off = (op & (1u << 22)) ? (((op >> 4) & 0xF0u) | rm) : dc_arm_reg(arm, pc, rm);
        } else if (op & (1u << 25)) {
            if (op & 16u) { arm->fault = 1u; arm->fault_pc = pc; arm->fault_op = op; return 1u; }
            off = dc_arm_shift(dc_arm_reg(arm, pc, rm), kind, (op >> 7) & 31u, 1, &carry);
        }
        uint32_t base = dc_arm_reg(arm, pc, rn);
        uint32_t adj  = up ? (base + off) : (base - off);
        uint32_t addr = pre ? adj : base;
        uint32_t width = half ? ((kind == 2u) ? 1u : 2u) : ((op & (1u << 22)) ? 1u : 4u);
        if (load) {
            uint32_t v = dc_aica_arm_read(a, addr, width);
            if (half && kind == 2u && (v & 0x80u))   v |= 0xFFFFFF00u;
            if (half && kind == 3u && (v & 0x8000u)) v |= 0xFFFF0000u;
            dc_arm_result(arm, rd, v, 0);
        } else {
            if (half && kind != 1u) { arm->fault = 1u; arm->fault_pc = pc; arm->fault_op = op; return 1u; }
            dc_aica_arm_write(a, addr, width, (rd == 15u) ? (pc + 12u) : dc_arm_reg(arm, pc, rd));
        }
        if ((!pre || wb) && !(load && rd == rn)) {
            dc_arm_result(arm, rn, adj, 0);
        }
        return (load ? 3u : 2u) + ((load && rd == 15u) ? 2u : 0u);
    }
    /* Data processing */
    if ((op & 0x0C000000u) == 0u && ((op & (1u << 25)) || (op & 0x90u) != 0x90u)) {
        int imm      = (op & (1u << 25)) != 0u;
        int regshift = !imm && ((op & 16u) != 0u);
        uint32_t alu = (op >> 21) & 15u;
        int test     = (alu >= 8u && alu <= 11u);
        int flags    = (op & (1u << 20)) != 0u;
        if (test && !flags) { arm->fault = 1u; arm->fault_pc = pc; arm->fault_op = op; return 1u; }
        int carry = (arm->psr & ARM_C) != 0u;
        int ov    = (arm->psr & ARM_V) != 0u;
        uint32_t av = dc_arm_reg(arm, pc, rn);
        uint32_t bv;
        if (imm) {
            bv = dc_arm_ror(op & 255u, ((op >> 8) & 15u) * 2u);
            if ((op >> 8) & 15u) carry = (bv & ARM_N) != 0u;
        } else {
            uint32_t sreg = dc_arm_reg(arm, pc, rm) + ((regshift && rm == 15u) ? 4u : 0u);
            uint32_t cnt  = regshift ? (dc_arm_reg(arm, pc, (op >> 8) & 15u) & 255u) : ((op >> 7) & 31u);
            bv = dc_arm_shift(sreg, (op >> 5) & 3u, cnt, !regshift, &carry);
        }
        uint32_t v;
        switch (alu) {
        case 0u: case 8u:  v = av & bv; break;
        case 1u: case 9u:  v = av ^ bv; break;
        case 2u: case 10u: v = dc_arm_add(av, ~bv, 1, &carry, &ov); break;
        case 3u:           v = dc_arm_add(bv, ~av, 1, &carry, &ov); break;
        case 4u: case 11u: v = dc_arm_add(av, bv, 0, &carry, &ov); break;
        case 5u:           v = dc_arm_add(av, bv, (arm->psr & ARM_C) != 0u, &carry, &ov); break;
        case 6u:           v = dc_arm_add(av, ~bv, (arm->psr & ARM_C) != 0u, &carry, &ov); break;
        case 7u:           v = dc_arm_add(bv, ~av, (arm->psr & ARM_C) != 0u, &carry, &ov); break;
        case 12u:          v = av | bv; break;
        case 13u:          v = bv; break;
        case 14u:          v = av & ~bv; break;
        default:           v = ~bv; break;
        }
        if (flags && (rd != 15u || test)) {
            arm->psr = (arm->psr & ~(ARM_N | ARM_Z | ARM_C | ARM_V)) |
                       (v & ARM_N) | ((v == 0u) ? ARM_Z : 0u) |
                       (carry ? ARM_C : 0u) | (ov ? ARM_V : 0u);
        }
        if (!test) dc_arm_result(arm, rd, v, flags);
        return 1u + (regshift ? 1u : 0u) + ((rd == 15u && !test) ? 2u : 0u);
    }
    /* SWI */
    if ((op & 0x0F000000u) == 0x0F000000u) {
        dc_arm_exception(arm, 0x13u, 8u, pc + 4u, 0x80u);
        return 3u;
    }
    arm->fault = 1u;
    arm->fault_pc = pc;
    arm->fault_op = op;
    return 1u;
}

static void dc_aica_tick(dc_aica_t *a) {
    if (a->arm.enabled && !a->arm.fault) {
        a->arm.credit += 512;
        while (a->arm.credit > 0 && !a->arm.fault) {
            a->arm.credit -= (int32_t)dc_arm_step(a);
        }
    }
    uint32_t events = (1u << 10);
    for (uint32_t i = 0u; i < 3u; ++i) {
        uint32_t lim = 1u << (a->timers[i] >> 8);
        if (++a->dividers[i] >= lim) {
            a->dividers[i] = 0u;
            uint32_t cnt = (a->timers[i] + 1u) & 0xFFu;
            a->timers[i] = (a->timers[i] & 0x700u) | cnt;
            if (cnt == 0u) events |= 1u << (6u + i);
        }
    }
    a->irq_pending[0] |= events;
    a->irq_pending[1] |= events;
    dc_aica_update_arm_irq(a);
}

/* ------------------------------------------------------------------ */
/* Offline Rockwell Modem (G2 0x00600000..0x006007FF)                  */
/* ------------------------------------------------------------------ */

static void dc_modem_word(dc_modem_t *m, uint32_t lo, uint32_t hi, uint16_t val) {
    m->regs[lo] = (uint8_t)(val & 0xFFu);
    m->regs[hi] = (uint8_t)((val >> 8) & 0xFFu);
}

static void dc_modem_advance(dc_modem_t *m, uint64_t cyc) {
    const uint64_t test_cycles = 20000u; /* completes rapidly in hybrid appcore */
    if (m->stage == 2u && cyc >= m->deadline) {
        m->stage = 3u;
        m->deadline = cyc + test_cycles;
        dc_modem_word(m, 0x1Au, 0x1Bu, 0xF083u);
        dc_modem_word(m, 0x18u, 0x19u, 0x46EEu);
        dc_modem_word(m, 0x16u, 0x17u, 0x00FAu);
        dc_modem_word(m, 0x14u, 0x15u, 0x0A09u);
        dc_modem_word(m, 0x12u, 0x13u, 0x3730u);
        dc_modem_word(m, 0x00u, 0x11u, 0x2041u);
    }
    if (m->stage == 3u && cyc >= m->deadline) {
        m->stage = 4u;
        dc_memzero(m->regs, sizeof(m->regs));
        m->regs[0x1Eu] = 0x08u; /* TX buffer empty */
    }
}

static int dc_modem_access(dc_modem_t *m, uint64_t cyc, uint32_t p29, int write, uint8_t mask, uint32_t wdata, uint32_t *rdata) {
    if (p29 < DC_MODEM_BASE || p29 >= DC_MODEM_END) {
        return 0;
    }
    m->accessed += 1u;
    uint32_t word = (p29 - DC_MODEM_BASE) >> 2;
    if (word < 0x100u) {
        *rdata = (word & 1u) ? 0x10u : 0x01u;
        return 1;
    }
    uint32_t reg = word - 0x100u;
    if (reg >= sizeof(m->regs)) {
        *rdata = 0u;
        return 1;
    }
    dc_modem_advance(m, cyc);
    *rdata = m->regs[reg];
    if (!write || !(mask & 1u)) {
        return 1;
    }
    uint8_t val = (uint8_t)(wdata & 0xFFu);
    if (reg == 0x20u && val == 0u) {
        m->stage = 1u;
        dc_memzero(m->regs, sizeof(m->regs));
    } else if (reg == 0x20u && m->stage == 1u) {
        m->stage = 2u;
        m->deadline = cyc + 20000u;
        m->regs[0x20u] = val;
        m->regs[0x1Eu] = 0x08u;
        dc_modem_word(m, 0x1Cu, 0x1Du, 0xEA3Cu);
        dc_modem_word(m, 0x1Au, 0x1Bu, 0x5536u);
        dc_modem_word(m, 0x18u, 0x19u, 0x5F4Cu);
        dc_modem_word(m, 0x16u, 0x17u, 0x3835u);
        dc_modem_word(m, 0x14u, 0x15u, 0x0801u);
        dc_modem_word(m, 0x12u, 0x13u, 0x3730u);
        dc_modem_word(m, 0x00u, 0x11u, 0x4241u);
    } else if (m->stage == 4u) {
        m->regs[reg] = val;
    }
    return 1;
}

/* ------------------------------------------------------------------ */
/* No-disc GD-ROM task file & G1 control (0x005F7000..0x005F74FF)      */
/* ------------------------------------------------------------------ */

#define GD_READY      0x40u
#define GD_BUSY       0x80u
#define GD_DRQ        0x08u
#define GD_CHECK      0x01u
#define GD_NO_DISC    0x07u
#define GD_NOT_READY  0x02u
#define GD_CMD_DELAY  16u

static void dc_gdrom_reset_tf(dc_gdrom_t *g) {
    g->status = 0u;
    g->error = 1u;
    g->reason = 1u;
    g->device = 0xA0u;
    g->count = 0xEB14u;
    g->sense = 0u;
    g->features = 0u;
    g->sector_count = 0u;
    g->asc = 0u;
    g->irq = 0u;
    g->phase = 0u;
}

static void dc_gdrom_init(dc_gdrom_t *g) {
    static const uint8_t default_mode[32] = {
        0, 0, 0, 0, 0, 0xB4, 0x19, 0, 0, 8,
        'S', 'E', ' ', ' ', ' ', ' ', ' ', ' ',
        'R', 'e', 'v', ' ', '6', '.', '4', '3',
        '9', '9', '0', '4', '0', '8'
    };
    dc_memzero(g, sizeof(*g));
    dc_gdrom_reset_tf(g);
    g->status = GD_READY;
    dc_memcpy_bytes(g->mode, default_mode, 32u);
    g->g1_rom_status = 2u; /* reset state matching fes_dreamcast_g1.sv */
}

static void dc_gdrom_complete(dc_gdrom_t *g, uint8_t sense, uint8_t error, uint8_t asc) {
    g->sense = sense;
    g->asc = asc;
    g->error = (uint8_t)((sense << 4) | error);
    g->status = (uint8_t)(GD_READY | ((sense || error) ? GD_CHECK : 0u));
    g->reason = 3u;
    g->irq = 1u;
    g->phase = 0u;
}

static void dc_gdrom_reply(dc_gdrom_t *g, uint32_t size) {
    if (size == 0u) {
        dc_gdrom_complete(g, 0u, 0u, 0u);
        return;
    }
    g->count = (uint16_t)size;
    g->reply_size = size;
    g->position = 0u;
    g->status = GD_READY | GD_DRQ;
    g->reason = 2u;
    g->irq = 1u;
    g->phase = 4u;
}

static void dc_gdrom_packet(dc_gdrom_t *g) {
    uint8_t op = g->packet[0];
    g->pkt_cmds += 1u;
    if (op == 0x00u || op == 0x14u || op == 0x15u || op == 0x20u ||
        op == 0x21u || op == 0x30u || op == 0x31u || op == 0x40u) {
        dc_gdrom_complete(g, GD_NOT_READY, 0u, 0x3Au); /* Medium not present */
        return;
    }
    dc_memzero(g->reply, sizeof(g->reply));
    switch (op) {
    case 0x10u: { /* REQUEST STATUS (no disc -> 7) */
        uint8_t status[10] = { GD_NO_DISC, 0, 0, 0, 0, 0, 0, 0, 0, 0 };
        uint32_t off = g->packet[2];
        if (off > 10u) off = 10u;
        uint32_t sz = g->packet[4];
        if (sz > 10u - off) sz = 10u - off;
        dc_memcpy_bytes(g->reply, status + off, sz);
        dc_gdrom_reply(g, sz);
        break;
    }
    case 0x11u: { /* REQUEST MODE */
        uint32_t off = g->packet[2];
        if (off > 32u) off = 32u;
        uint32_t sz = g->packet[4];
        if (sz > 32u - off) sz = 32u - off;
        dc_memcpy_bytes(g->reply, g->mode + off, sz);
        dc_gdrom_reply(g, sz);
        break;
    }
    case 0x12u: { /* SET MODE */
        uint32_t off = g->packet[2];
        if (off > 10u) off = 10u;
        uint32_t cnt = g->packet[4];
        if (cnt > 10u - off) cnt = 10u - off;
        if (cnt == 0u) { dc_gdrom_complete(g, 0u, 0u, 0u); break; }
        g->position = off;
        g->count = (uint16_t)cnt;
        g->mode_end = off + cnt;
        g->status = GD_READY | GD_DRQ;
        g->reason = 0u;
        g->irq = 1u;
        g->phase = 5u;
        break;
    }
    case 0x13u: { /* REQUEST ERROR */
        g->reply[0] = 0xF0u;
        g->reply[2] = g->sense;
        g->reply[8] = g->asc;
        uint32_t sz = (g->packet[4] > 10u) ? 10u : g->packet[4];
        dc_gdrom_reply(g, sz);
        break;
    }
    case 0x70u:
    case 0x71u:
        dc_gdrom_complete(g, 5u, 0u, 0x24u);
        break;
    default:
        g->unsupported = 1u;
        dc_gdrom_complete(g, 5u, 0u, 0x20u);
        break;
    }
}

static void dc_gdrom_tick(dc_gdrom_t *g, uint64_t cyc) {
    if ((g->phase != 1u && g->phase != 2u) || cyc < g->deadline) {
        return;
    }
    if (g->phase == 1u) {
        dc_gdrom_reset_tf(g);
        return;
    }
    switch (g->command) {
    case 0x00u: /* NOP */
        dc_gdrom_complete(g, g->sense, 4u, g->asc);
        break;
    case 0x08u: /* DEVICE RESET */
        dc_gdrom_reset_tf(g);
        break;
    case 0xEFu: { /* SET FEATURES */
        int pio = (g->sector_count <= 1u) || (g->sector_count >= 8u && g->sector_count <= 12u);
        int dma = (g->sector_count >= 0x20u && g->sector_count <= 0x22u);
        dc_gdrom_complete(g, 0u, (g->features == 3u && (pio || dma)) ? 0u : 4u, 0u);
        break;
    }
    case 0x90u: /* EXECUTE DIAGNOSTICS */
        dc_gdrom_complete(g, 0u, 1u, 0u);
        break;
    case 0xA0u: /* PACKET */
        g->phase = 3u;
        g->status = GD_READY | GD_DRQ;
        g->reason = 1u;
        g->position = 0u;
        break;
    default:
        g->unsupported = 1u;
        dc_gdrom_complete(g, 5u, 4u, 0x20u);
        break;
    }
}

static int dc_gdrom_access(dc_bios_periph_t *p, uint64_t cyc, uint32_t p29, int write, uint32_t size, uint32_t val, uint32_t *out) {
    dc_gdrom_t *g = &p->gdrom;
    if (p29 == 0x005F7080u) {
        *out = 0u;
        if (write && g->phase == 3u) {
            g->packet[g->position++] = (uint8_t)(val & 0xFFu);
            g->packet[g->position++] = (uint8_t)((val >> 8) & 0xFFu);
            if (g->position >= 12u) {
                p->last_gdrom_pkt = g->packet[0];
                dc_gdrom_packet(g);
            }
        } else if (write && g->phase == 5u) {
            g->mode[g->position++] = (uint8_t)(val & 0xFFu);
            if (g->position < g->mode_end) g->mode[g->position++] = (uint8_t)((val >> 8) & 0xFFu);
            if (g->position >= g->mode_end) dc_gdrom_complete(g, 0u, 0u, 0u);
        } else if (!write && g->phase == 4u) {
            uint32_t r = g->reply[g->position++];
            if (g->position < g->reply_size) r |= (uint32_t)g->reply[g->position++] << 8;
            *out = r;
            if (g->position >= g->reply_size) dc_gdrom_complete(g, 0u, 0u, 0u);
        }
        (void)size;
        return 1;
    }
    switch (p29) {
    case 0x005F7018u:
        if (write) {
            int resetting = (g->control & 4u) != 0u;
            g->control = (uint8_t)(val & 6u);
            if (g->control & 4u) {
                g->phase = 1u;
                g->status = GD_BUSY;
                g->irq = 0u;
                g->deadline = ~0ULL;
            } else if (resetting) {
                g->deadline = cyc + GD_CMD_DELAY;
            }
        }
        *out = g->status;
        return 1;
    case 0x005F7084u:
        if (write) g->features = (uint8_t)(val & 0xFFu);
        *out = g->error;
        return 1;
    case 0x005F7088u:
        if (write) g->sector_count = (uint8_t)(val & 0xFFu);
        *out = g->reason;
        return 1;
    case 0x005F708Cu:
        *out = GD_NO_DISC;
        return 1;
    case 0x005F7090u:
        if (write) g->count = (uint16_t)((g->count & 0xFF00u) | (val & 0xFFu));
        *out = g->count & 0xFFu;
        return 1;
    case 0x005F7094u:
        if (write) g->count = (uint16_t)((g->count & 0x00FFu) | ((val & 0xFFu) << 8));
        *out = (g->count >> 8) & 0xFFu;
        return 1;
    case 0x005F7098u:
        if (write) g->device = (uint8_t)(val & 0xFFu);
        *out = g->device;
        return 1;
    case 0x005F709Cu: {
        uint8_t op = (uint8_t)(val & 0xFFu);
        int resetting = (g->phase == 1u) || (g->phase == 2u && g->command == 0x08u);
        if (!write) {
            g->irq = 0u;
        } else if (g->phase == 0u || (op == 0x08u && g->phase != 1u) || (op == 0x00u && !resetting)) {
            g->irq = 0u;
            g->command = op;
            p->last_gdrom_cmd = op;
            g->deadline = cyc + GD_CMD_DELAY;
            g->phase = 2u;
            g->status = GD_BUSY;
        }
        *out = g->status;
        return 1;
    }
    default:
        *out = 0u;
        return 1;
    }
}

/* ------------------------------------------------------------------ */
/* Public lifecycle & bus dispatch                                     */
/* ------------------------------------------------------------------ */

void dc_periph_init(dc_bios_periph_t *p, uint8_t *aica_ram_2m, uint8_t *flash_128k) {
    if (!p) {
        return;
    }
    dc_memzero(p, sizeof(*p));
    p->flash = flash_128k;
    p->flash_mode = DC_FLASH_ARRAY;
    p->rtc_seconds = DC_AICA_RTC_DEFAULT;
    p->aica.wave_ram = aica_ram_2m;
    p->aica.arm.psr = 0xD3u;
    dc_gdrom_init(&p->gdrom);
}

void dc_periph_tick(dc_bios_periph_t *p, uint64_t sh4_cycles, uint32_t audio_samples) {
    if (!p) {
        return;
    }
    dc_gdrom_tick(&p->gdrom, sh4_cycles);
    dc_modem_advance(&p->modem, sh4_cycles);
    for (uint32_t i = 0u; i < audio_samples; ++i) {
        dc_aica_tick(&p->aica);
    }
    p->rtc_sample_acc += audio_samples;
    while (p->rtc_sample_acc >= 44100u) {
        p->rtc_sample_acc -= 44100u;
        p->rtc_seconds += 1u;
    }
}

uint32_t dc_periph_ext_irq_level(const dc_bios_periph_t *p) {
    if (!p) {
        return 0u;
    }
    uint32_t gd_irq = (p->gdrom.irq && !(p->gdrom.control & 2u)) ? 1u : 0u;
    uint32_t ai_irq = ((p->aica.irq_pending[1] & p->aica.irq_enable[1]) != 0u) ? 2u : 0u;
    return gd_irq | ai_irq;
}

int dc_periph_read(dc_bios_periph_t *p, uint64_t sh4_cycles, uint32_t p29, uint32_t size, uint32_t *out) {
    if (!p || !out) {
        return 0;
    }
    if (p29 >= DC_FLASH_BASE && p29 < DC_FLASH_END && size <= (DC_FLASH_END - p29)) {
        uint32_t off = p29 - DC_FLASH_BASE;
        uint32_t v = 0u;
        for (uint32_t i = 0u; i < size; ++i) {
            v |= (uint32_t)dc_flash_read_byte(p, off + i) << (8u * i);
        }
        *out = v;
        return 1;
    }
    if (p29 >= DC_GDROM_BASE && p29 < DC_GDROM_END) {
        return dc_gdrom_access(p, sh4_cycles, p29, 0, size, 0u, out);
    }
    if (p29 >= DC_G1_CTRL_BASE && p29 < DC_G1_CTRL_END) {
        uint32_t word = (p29 - DC_G1_CTRL_BASE) >> 2;
        if (p29 == 0x005F74B0u) { *out = 1u; return 1; } /* G1SYSM */
        if (p29 == 0x005F74ECu) { *out = p->gdrom.g1_rom_status; return 1; } /* G1ROMSTATUS */
        if (p29 == 0x005F7418u) { *out = 0u; return 1; } /* GDST idle */
        *out = (word < 64u) ? p->gdrom.g1_regs[word] : 0u;
        return 1;
    }
    if (p29 >= DC_G2_DMA_BASE && p29 < DC_G2_DMA_END) {
        uint32_t word = (p29 - DC_G2_DMA_BASE) >> 2;
        *out = (word < 48u) ? p->g2_regs[word] : 0u;
        return 1;
    }
    if (p29 >= DC_PVR_DMA_BASE && p29 < DC_PVR_DMA_END) {
        uint32_t word = (p29 - DC_PVR_DMA_BASE) >> 2;
        *out = (word < 8u) ? p->pvr_dma_regs[word] : 0u;
        return 1;
    }
    if (p29 >= DC_MODEM_BASE && p29 < DC_MODEM_END) {
        return dc_modem_access(&p->modem, sh4_cycles, p29, 0, (uint8_t)((size == 1u) ? 1u : 3u), 0u, out);
    }
    if (p29 >= DC_AICA_RTC_BASE && p29 < DC_AICA_RTC_END) {
        if (p29 == 0x00710000u)      *out = (p->rtc_seconds >> 16) & 0xFFFFu;
        else if (p29 == 0x00710004u) *out = p->rtc_seconds & 0xFFFFu;
        else if (p29 == 0x00710008u) *out = p->rtc_write_enable;
        else                         *out = 0u;
        return 1;
    }
    if ((p29 >= DC_AICA_RAM_BASE && p29 < DC_AICA_RAM_END) ||
        (p29 >= DC_AICA_REG_BASE && p29 < DC_AICA_REG_END)) {
        uint32_t aligned = p29 & ~3u;
        uint32_t w = 0u;
        (void)dc_aica_access(&p->aica, aligned, (p29 < DC_AICA_RAM_BASE), 0, 0xFu, 0u, &w);
        uint32_t sh = (p29 & 3u) * 8u;
        if (size == 1u)      *out = (w >> sh) & 0xFFu;
        else if (size == 2u) *out = (w >> sh) & 0xFFFFu;
        else                 *out = w;
        return 1;
    }
    if (p29 >= DC_G2_EXP_BASE && p29 < DC_G2_EXP_END) {
        *out = 0u;
        return 1;
    }
    return 0;
}

int dc_periph_write(dc_bios_periph_t *p, uint64_t sh4_cycles, uint32_t p29, uint32_t val, uint32_t size) {
    uint32_t dummy = 0u;
    if (!p) {
        return 0;
    }
    if (p29 >= DC_FLASH_BASE && p29 < DC_FLASH_END) {
        uint32_t off = p29 - DC_FLASH_BASE;
        if (size == 1u) {
            dc_flash_write_byte(p, off, (uint8_t)(val & 0xFFu));
        } else {
            for (uint32_t i = 0u; i < size; ++i) {
                dc_flash_write_byte(p, off + i, (uint8_t)((val >> (8u * i)) & 0xFFu));
            }
        }
        return 1;
    }
    if (p29 >= DC_GDROM_BASE && p29 < DC_GDROM_END) {
        return dc_gdrom_access(p, sh4_cycles, p29, 1, size, val, &dummy);
    }
    if (p29 >= DC_G1_CTRL_BASE && p29 < DC_G1_CTRL_END) {
        uint32_t word = (p29 - DC_G1_CTRL_BASE) >> 2;
        if (p29 == 0x005F74E4u) { /* G1RESET: BIOS ROM checksum/reactivation */
            p->gdrom.g1_reset_seen += 1u;
            p->gdrom.g1_rom_status = (val == 0x000003FFu || val == 0x001FFFFFu) ? 3u : 2u;
            return 1;
        }
        if (word < 64u) p->gdrom.g1_regs[word] = val;
        return 1;
    }
    if (p29 >= DC_G2_DMA_BASE && p29 < DC_G2_DMA_END) {
        uint32_t word = (p29 - DC_G2_DMA_BASE) >> 2;
        if (word < 48u) p->g2_regs[word] = val;
        return 1;
    }
    if (p29 >= DC_PVR_DMA_BASE && p29 < DC_PVR_DMA_END) {
        uint32_t word = (p29 - DC_PVR_DMA_BASE) >> 2;
        if (word < 8u) p->pvr_dma_regs[word] = val;
        return 1;
    }
    if (p29 >= DC_MODEM_BASE && p29 < DC_MODEM_END) {
        return dc_modem_access(&p->modem, sh4_cycles, p29, 1, 1u, val, &dummy);
    }
    if (p29 >= DC_AICA_RTC_BASE && p29 < DC_AICA_RTC_END) {
        if (p29 == 0x00710008u) {
            p->rtc_write_enable = val & 1u;
        } else if (p->rtc_write_enable) {
            if (p29 == 0x00710000u)      p->rtc_seconds = (p->rtc_seconds & 0x0000FFFFu) | ((val & 0xFFFFu) << 16);
            else if (p29 == 0x00710004u) p->rtc_seconds = (p->rtc_seconds & 0xFFFF0000u) | (val & 0xFFFFu);
        }
        return 1;
    }
    if ((p29 >= DC_AICA_RAM_BASE && p29 < DC_AICA_RAM_END) ||
        (p29 >= DC_AICA_REG_BASE && p29 < DC_AICA_REG_END)) {
        uint32_t aligned = p29 & ~3u;
        uint32_t sh = (p29 & 3u) * 8u;
        uint8_t m = (uint8_t)(((size == 1u) ? 1u : (size == 2u) ? 3u : 0xFu) << (p29 & 3u));
        uint32_t w = (size == 4u) ? val : (val << sh);
        (void)dc_aica_access(&p->aica, aligned, (p29 < DC_AICA_RAM_BASE), 1, m, w, &dummy);
        return 1;
    }
    if (p29 >= DC_G2_EXP_BASE && p29 < DC_G2_EXP_END) {
        return 1;
    }
    return 0;
}

int dc_g2_dma_kick(dc_bios_periph_t *p, uint8_t *main_ram, uint32_t ram_size) {
    if (!p || !main_ram || !p->aica.wave_ram) {
        return 0;
    }
    /* G2 AICA channel 0: STAG=0x00, STAR=0x04, LEN=0x08, DIR=0x0C, TSEL=0x10, EN=0x14, ST=0x18 */
    if (!(p->g2_regs[5] & 1u)) {
        p->g2_regs[6] = 0u;
        return 0;
    }
    uint32_t dst_phys = p->g2_regs[0] & 0x1FFFFFFFu;
    uint32_t src_off  = p->g2_regs[1] & 0x00FFFFE0u;
    uint32_t len      = p->g2_regs[2] & 0x00FFFFE0u;
    uint32_t dir      = p->g2_regs[3] & 1u; /* 0: Main RAM -> G2, 1: G2 -> Main RAM */
    if (dst_phys >= DC_AICA_RAM_BASE && dst_phys < DC_AICA_RAM_END) {
        uint32_t aoff = dst_phys - DC_AICA_RAM_BASE;
        for (uint32_t i = 0u; i < len && (src_off + i) < ram_size && (aoff + i) < DC_AICA_RAM_SIZE; ++i) {
            if (dir == 0u) p->aica.wave_ram[aoff + i] = main_ram[src_off + i];
            else           main_ram[src_off + i] = p->aica.wave_ram[aoff + i];
        }
    }
    p->g2_regs[6] = 0u; /* clear ADST */
    return 1;
}

void dc_maple_handle_dma(dc_bios_periph_t *p,
                         uint8_t *main_ram,
                         uint32_t ram_size,
                         uint32_t mdstar,
                         uint32_t mden,
                         uint32_t pad_buttons_active_high,
                         uint8_t joyx,
                         uint8_t joyy,
                         uint8_t ltrig,
                         uint8_t rtrig) {
    if (!p || !main_ram || !(mden & 1u)) {
        return;
    }
    uint32_t cur = mdstar & 0x00FFFFE0u;
    for (uint32_t n = 0u; n < 16u; ++n) {
        if (cur + 12u > ram_size) break;
        const uint8_t *d = main_ram + cur;
        uint32_t w0        = dc_rd32_le(d + 0u);
        uint32_t res_ptr   = dc_rd32_le(d + 4u) & 0x00FFFFFCu;
        uint32_t cmd_word  = dc_rd32_le(d + 8u);
        uint32_t last      = (w0 >> 31) & 1u;
        uint32_t port      = (w0 >> 16) & 3u;
        uint32_t pattern   = (w0 >> 8) & 7u;
        uint32_t words_len = w0 & 0xFFu;
        uint32_t cmd       = cmd_word & 0xFFu;
        uint32_t addr_field = (cmd_word >> 8) & 0xFFFFu;

        /* Skip non-data descriptor patterns (e.g. NOP / Gun). */
        if (pattern != 0u) {
            if (last) break;
            cur += 8u;
            continue;
        }

        if (res_ptr + 4u <= ram_size) {
            /* Port A main controller sits at addr 0x20. Sub-devices (VMU) or ports B-D timeout. */
            if (port != 0u || (addr_field & 0x20u) == 0u) {
                dc_wr32_le(main_ram + res_ptr, 0xFFFFFFFFu);
            } else if (cmd == 0x01u && res_ptr + 116u <= ram_size) {
                /* Full 29-word (116-byte) SEGA-licensed Dreamcast Controller DEVINFO. */
                static const char name[]    = "Dreamcast Controller";
                static const char license[] = "Produced By or Under License From SEGA ENTERPRISES,LTD.";
                uint8_t info[96];
                dc_memset_byte(info, ' ', sizeof(info));
                info[0] = 0xFFu;
                info[1] = 0x00u;
                dc_memcpy_bytes(info + 2u, name, 20u);
                dc_memcpy_bytes(info + 32u, license, 55u);
                info[92] = 0xAEu; info[93] = 0x01u;
                info[94] = 0xF4u; info[95] = 0x01u;

                dc_wr32_le(main_ram + res_ptr + 0u,  0x05u | (0x20u << 16) | (28u << 24));
                dc_wr32_le(main_ram + res_ptr + 4u,  0x01000000u); /* MAPLE_FUNC_CONTROLLER */
                dc_wr32_le(main_ram + res_ptr + 8u,  0xFE060F00u);
                dc_wr32_le(main_ram + res_ptr + 12u, 0u);
                dc_wr32_le(main_ram + res_ptr + 16u, 0u);
                dc_memcpy_bytes(main_ram + res_ptr + 20u, info, sizeof(info));
                p->maple_devinfo_count += 1u;
            } else if (cmd == 0x09u && res_ptr + 16u <= ram_size) {
                uint16_t btns = (uint16_t)(0xFFFFu ^ (pad_buttons_active_high & 0xFFFFu));
                uint32_t cond = (uint32_t)btns | ((uint32_t)rtrig << 16) | ((uint32_t)ltrig << 24);
                dc_wr32_le(main_ram + res_ptr + 0u,  0x08u | (0x20u << 16) | (3u << 24));
                dc_wr32_le(main_ram + res_ptr + 4u,  0x01000000u);
                dc_wr32_le(main_ram + res_ptr + 8u,  cond);
                dc_wr32_le(main_ram + res_ptr + 12u, (uint32_t)joyx | ((uint32_t)joyy << 8) | (128u << 16) | (128u << 24));
                p->maple_getcond_count += 1u;
            } else if (cmd == 0x03u || cmd == 0x04u) {
                dc_wr32_le(main_ram + res_ptr, 0x00200007u); /* Device reply ACK */
            } else {
                dc_wr32_le(main_ram + res_ptr, 0x002000FDu); /* Unknown command */
            }
        }
        if (last) break;
        cur += 8u + (words_len + 1u) * 4u;
    }
}
