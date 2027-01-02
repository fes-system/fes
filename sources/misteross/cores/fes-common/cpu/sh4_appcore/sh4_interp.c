/* SPDX-License-Identifier: GPL-3.0-or-later */
#include "sh4_state.h"

/*
 * Freestanding C11 SH-4 interpreter for the fes.appcore.v1 Dreamcast hybrid
 * CPU core. Zero libc/libm dependencies; compiles identically under host gcc
 * (for unit/co-sim tests) and freestanding aarch64-linux-gnu-gcc.
 */

static inline uint32_t sh4_sign_ext8(uint32_t v) {
    return (uint32_t)(int32_t)(int8_t)(v & 0xFFu);
}

static inline uint32_t sh4_sign_ext16(uint32_t v) {
    return (uint32_t)(int32_t)(int16_t)(v & 0xFFFFu);
}

static inline uint32_t sh4_load_u16_le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8);
}

static inline uint32_t sh4_load_u32_le(const uint8_t *p) {
    return (uint32_t)p[0] |
           ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) |
           ((uint32_t)p[3] << 24);
}

static inline void sh4_store_u16_le(uint8_t *p, uint32_t v) {
    p[0] = (uint8_t)(v & 0xFFu);
    p[1] = (uint8_t)((v >> 8) & 0xFFu);
}

static inline void sh4_store_u32_le(uint8_t *p, uint32_t v) {
    p[0] = (uint8_t)(v & 0xFFu);
    p[1] = (uint8_t)((v >> 8) & 0xFFu);
    p[2] = (uint8_t)((v >> 16) & 0xFFu);
    p[3] = (uint8_t)((v >> 24) & 0xFFu);
}

static inline void sh4_mark_code_dirty_span(sh4_state_t *st, uint32_t ram_off, uint32_t bytes) {
    if (st->code_dirty_pages && st->code_dirty_count > 0u && bytes > 0u) {
        uint32_t end_off = ram_off + bytes - 1u;
        uint32_t p0 = ram_off >> 12;
        uint32_t p1 = end_off >> 12;
        if (p0 >= st->code_dirty_count) {
            return;
        }
        if (p1 >= st->code_dirty_count) {
            p1 = st->code_dirty_count - 1u;
            end_off = (st->code_dirty_count << 12) - 1u;
        }
        if (st->jit_code_lines && st->jit_code_lines_words > 0u) {
            uint32_t l0 = ram_off >> 6;
            uint32_t l1 = end_off >> 6;
            uint32_t hit = 0u;
            for (uint32_t ln = l0; ln <= l1; ++ln) {
                uint32_t w = ln >> 5;
                if (w < st->jit_code_lines_words && (st->jit_code_lines[w] & (1u << (ln & 31u)))) {
                    hit = 1u;
                    break;
                }
            }
            if (!hit) {
                return;
            }
        }
        uint32_t wend = end_off + 1u;
        if (st->smc_span_count > 0u) {
            uint32_t idx = st->smc_span_count - 1u;
            uint32_t lo = (ram_off < st->smc_span_off[idx]) ? ram_off : st->smc_span_off[idx];
            uint32_t hi = (wend > st->smc_span_end[idx]) ? wend : st->smc_span_end[idx];
            if (ram_off <= st->smc_span_end[idx] && wend >= st->smc_span_off[idx] && (hi - lo) <= 256u) {
                st->smc_span_off[idx] = lo;
                st->smc_span_end[idx] = hi;
                st->jit_smc_pending = 1u;
                return;
            }
        }
        if (st->smc_span_count < SH4_SMC_SPAN_CAP) {
            uint32_t idx = st->smc_span_count++;
            st->smc_span_off[idx] = ram_off;
            st->smc_span_end[idx] = wend;
        } else {
            for (uint32_t p = p0; p <= p1; ++p) {
                st->code_dirty_pages[p] = 1u;
            }
            st->smc_span_overflow = 1u;
        }
        st->jit_smc_pending = 1u;
    }
}

void sh4_reset(sh4_state_t *st) {
    if (!st) {
        return;
    }
    uint8_t *ram = st->ram;
    uint32_t ram_size = st->ram_size;
    const uint8_t *bios = st->bios;
    uint32_t bios_size = st->bios_size;
    fes_sh4_coherent_t *coh = st->coherent;
    uint8_t *dirty = st->code_dirty_pages;
    uint32_t dirty_cnt = st->code_dirty_count;
    uint32_t *clines = st->jit_code_lines;
    uint32_t clines_words = st->jit_code_lines_words;
    sh4_bus_read_fn rcb = st->read_cb;
    sh4_bus_write_fn wcb = st->write_cb;
    sh4_sq_flush_fn scb = st->sq_flush_cb;
    sh4_sleep_fn slcb = st->sleep_cb;
    void *user = st->bus_user;

    uint8_t *dst = (uint8_t *)st;
    for (uint32_t i = 0u; i < (uint32_t)sizeof(*st); ++i) {
        dst[i] = 0u;
    }

    st->pc = SH4_RESET_PC;
    st->sr = SH4_SR_MD | SH4_SR_RB | SH4_SR_BL | SH4_SR_IMASK;
    st->fpscr = SH4_FPSCR_RESET;
    st->ram = ram;
    st->ram_size = ram_size;
    st->bios = bios;
    st->bios_size = bios_size;
    st->coherent = coh;
    st->code_dirty_pages = dirty;
    st->code_dirty_count = dirty_cnt;
    st->jit_code_lines = clines;
    st->jit_code_lines_words = clines_words;
    st->read_cb = rcb;
    st->write_cb = wcb;
    st->sq_flush_cb = scb;
    st->sleep_cb = slcb;
    st->bus_user = user;
}

void sh4_swap_reg_bank(sh4_state_t *st) {
    for (uint32_t i = 0u; i < 8u; ++i) {
        uint32_t tmp = st->r[i];
        st->r[i] = st->r_bank[i];
        st->r_bank[i] = tmp;
    }
}

void sh4_swap_fp_bank(sh4_state_t *st) {
    for (uint32_t i = 0u; i < 16u; ++i) {
        uint32_t tmp = st->fr[i];
        st->fr[i] = st->xf[i];
        st->xf[i] = tmp;
    }
}

void sh4_set_sr(sh4_state_t *st, uint32_t new_sr) {
    uint32_t old_sr = st->sr;
    uint32_t masked = new_sr & SH4_SR_MASK;
    if ((old_sr ^ masked) & SH4_SR_RB) {
        sh4_swap_reg_bank(st);
    }
    st->sr = masked;
}

void sh4_set_fpscr(sh4_state_t *st, uint32_t new_fpscr) {
    uint32_t old_fpscr = st->fpscr;
    if ((old_fpscr ^ new_fpscr) & SH4_FPSCR_FR) {
        sh4_swap_fp_bank(st);
    }
    st->fpscr = new_fpscr & 0x003FFFFFu;
}

void sh4_raise_exception(sh4_state_t *st, uint32_t vec_offset, uint32_t expevt) {
    st->ssr = st->sr;
    st->spc = st->pc;
    st->sgr = st->r[15];
    st->last_expevt = expevt;
    sh4_set_sr(st, st->sr | SH4_SR_MD | SH4_SR_RB | SH4_SR_BL);
    st->pc = st->vbr + vec_offset;
    st->in_delay_slot = 0u;
    st->sleeping = 0u;
}

int sh4_try_take_irq(sh4_state_t *st) {
    if (st->in_delay_slot) {
        return 0;
    }
    if (st->sr & SH4_SR_BL) {
        return 0;
    }
    uint32_t mask = (st->sr & SH4_SR_IMASK) >> SH4_SR_IMASK_SH;
    if (st->pending_irq_level == 0u || st->pending_irq_level <= mask) {
        return 0;
    }
    uint32_t ev = st->pending_irq_event;
    st->pending_irq_level = 0u;
    st->pending_irq_event = 0u;
    st->last_intevt = ev;
    sh4_raise_exception(st, SH4_VEC_INTERRUPT, ev);
    return 1;
}

/* ------------------------------------------------------------------ */
/* Memory & Store Queue access                                         */
/* ------------------------------------------------------------------ */

static inline uint32_t sh4_ocram_offset(uint32_t addr) {
    /* Support both contiguous 0x7C000000..0x7C001FFF and split-bank 0x7C000000/0x7C002000. */
    return (addr & 0x2000u) ? (0x1000u | (addr & 0xFFFu)) : (addr & 0x1FFFu);
}

static inline int sh4_is_ocram(const sh4_state_t *st, uint32_t phys) {
    /* Only P0..P3 physical 0x1C000000..0x1FFFFFFF (0x7C000000..0x7FFFFFFF); never P4 regs (0xFFxxxxxx). */
    return (st->ccr & 0x20u) != 0u && phys < 0x20000000u && (phys & 0x1C000000u) == 0x1C000000u;
}

static int sh4_p4_read(const sh4_state_t *st, uint32_t addr, uint32_t size, uint32_t *out) {
    /* Memory-mapped IC/OC/ITLB/UTLB address & data arrays (0xF000_0000..0xF7FF_FFFF). */
    if (addr >= 0xF0000000u && addr < 0xF8000000u) {
        *out = 0u;
        return 1;
    }
    /* SDMR2 / SDMR3 SDRAM mode register dummy aperture (0xFF90_0000..0xFF97_FFFF). */
    if (addr >= 0xFF900000u && addr < 0xFF980000u) {
        *out = 0u;
        return 1;
    }
    uint32_t aligned = addr & ~3u;
    uint32_t val = 0u;
    int hit = 0;
    if (aligned >= 0xFF000000u && aligned <= 0xFF000044u) {
        switch (aligned) {
        case 0xFF000000u: val = st->pteh; hit = 1; break;
        case 0xFF000004u: val = st->ptel; hit = 1; break;
        case 0xFF000008u: val = st->ttb; hit = 1; break;
        case 0xFF00000Cu: val = st->tea; hit = 1; break;
        case 0xFF000010u: val = st->mmucr; hit = 1; break;
        case 0xFF000014u: val = st->basra; hit = 1; break;
        case 0xFF000018u: val = st->basrb; hit = 1; break;
        case 0xFF00001Cu: val = st->ccr; hit = 1; break;
        case 0xFF000020u: val = st->tra; hit = 1; break;
        case 0xFF000024u: val = st->last_expevt; hit = 1; break;
        case 0xFF000028u: val = st->last_intevt; hit = 1; break;
        case 0xFF000030u: val = 0x040205C1u; hit = 1; break; /* SH7091 PVR */
        case 0xFF000034u: val = st->ptea; hit = 1; break;
        case SH4_MMIO_QACR0: val = st->qacr0; hit = 1; break;
        case SH4_MMIO_QACR1: val = st->qacr1; hit = 1; break;
        case 0xFF000044u: val = 0x00000100u; hit = 1; break; /* SH7091 PRR */
        default: break;
        }
    } else if (aligned >= 0xFF200000u && aligned <= 0xFF200024u) {
        switch (aligned) {
        case 0xFF200000u: val = st->bara; hit = 1; break;
        case 0xFF200004u: val = st->bamra; hit = 1; break;
        case 0xFF200008u: val = st->bbra; hit = 1; break;
        case 0xFF20000Cu: val = st->barb; hit = 1; break;
        case 0xFF200010u: val = st->bamrb; hit = 1; break;
        case 0xFF200014u: val = st->bbrb; hit = 1; break;
        case 0xFF200018u: val = st->bdrb; hit = 1; break;
        case 0xFF20001Cu: val = st->bdmrb; hit = 1; break;
        case 0xFF200020u: val = st->brcr; hit = 1; break;
        default: break;
        }
    }
    if (!hit) {
        return 0;
    }
    uint32_t sh = (addr & 3u) * 8u;
    if (size == 1u)      *out = (val >> sh) & 0xFFu;
    else if (size == 2u) *out = (val >> sh) & 0xFFFFu;
    else                 *out = val;
    return 1;
}

static int sh4_p4_write(sh4_state_t *st, uint32_t addr, uint32_t val, uint32_t size) {
    /* Memory-mapped IC/OC/ITLB/UTLB address & data arrays (0xF000_0000..0xF7FF_FFFF). */
    if (addr >= 0xF0000000u && addr < 0xF8000000u) {
        if (addr < 0xF1000000u) {
            st->cache_flush_seq += 1u;
        }
        return 1;
    }
    /* SDMR2 / SDMR3 SDRAM mode register dummy aperture (0xFF90_0000..0xFF97_FFFF). */
    if (addr >= 0xFF900000u && addr < 0xFF980000u) {
        return 1;
    }
    uint32_t aligned = addr & ~3u;
    uint32_t sh = (addr & 3u) * 8u;
    uint32_t mask = (size == 1u) ? (0xFFu << sh) :
                    (size == 2u) ? (0xFFFFu << sh) : 0xFFFFFFFFu;
    uint32_t wval = (size == 4u) ? val : ((val << sh) & mask);

    if (aligned >= 0xFF000000u && aligned <= 0xFF000044u) {
        switch (aligned) {
        case 0xFF000000u: st->pteh = (st->pteh & ~mask) | wval; return 1;
        case 0xFF000004u: st->ptel = (st->ptel & ~mask) | wval; return 1;
        case 0xFF000008u: st->ttb = (st->ttb & ~mask) | wval; return 1;
        case 0xFF00000Cu: st->tea = (st->tea & ~mask) | wval; return 1;
        case 0xFF000010u: st->mmucr = ((st->mmucr & ~mask) | wval) & ~0x04u; return 1; /* TI self-clears */
        case 0xFF000014u: st->basra = (st->basra & ~mask) | (wval & 0xFFu); return 1;
        case 0xFF000018u: st->basrb = (st->basrb & ~mask) | (wval & 0xFFu); return 1;
        case 0xFF00001Cu: {
            uint32_t nv = (st->ccr & ~mask) | wval;
            if (nv & 0x0808u) { /* CCR.ICI | CCR.OCI */
                st->cache_flush_seq += 1u;
            }
            st->ccr = nv & ~0x0808u; /* ICI/OCI self-clear */
            return 1;
        }
        case 0xFF000020u: st->tra = (st->tra & ~mask) | wval; return 1;
        case 0xFF000024u: st->last_expevt = (st->last_expevt & ~mask) | wval; return 1;
        case 0xFF000028u: st->last_intevt = (st->last_intevt & ~mask) | wval; return 1;
        case 0xFF000034u: st->ptea = (st->ptea & ~mask) | wval; return 1;
        case SH4_MMIO_QACR0: st->qacr0 = ((st->qacr0 & ~mask) | wval) & 0x1Cu; return 1;
        case SH4_MMIO_QACR1: st->qacr1 = ((st->qacr1 & ~mask) | wval) & 0x1Cu; return 1;
        case 0xFF000030u:
        case 0xFF000044u: return 1;
        default: break;
        }
    } else if (aligned >= 0xFF200000u && aligned <= 0xFF200024u) {
        switch (aligned) {
        case 0xFF200000u: st->bara = (st->bara & ~mask) | wval; return 1;
        case 0xFF200004u: st->bamra = (st->bamra & ~mask) | wval; return 1;
        case 0xFF200008u: st->bbra = (st->bbra & ~mask) | wval; return 1;
        case 0xFF20000Cu: st->barb = (st->barb & ~mask) | wval; return 1;
        case 0xFF200010u: st->bamrb = (st->bamrb & ~mask) | wval; return 1;
        case 0xFF200014u: st->bbrb = (st->bbrb & ~mask) | wval; return 1;
        case 0xFF200018u: st->bdrb = (st->bdrb & ~mask) | wval; return 1;
        case 0xFF20001Cu: st->bdmrb = (st->bdmrb & ~mask) | wval; return 1;
        case 0xFF200020u: st->brcr = (st->brcr & ~mask) | wval; return 1;
        default: break;
        }
    }
    return 0;
}

uint32_t sh4_read8(sh4_state_t *st, uint32_t addr) {
    uint32_t p4 = 0u;
    if (addr >= 0xF0000000u && sh4_p4_read(st, addr, 1u, &p4)) {
        return p4;
    }
    uint32_t phys = sh4_virt_to_phys(addr);
    if (sh4_is_ocram(st, phys)) {
        return st->ocram[sh4_ocram_offset(phys)];
    }
    if (phys >= SH4_RAM_BASE && phys < (SH4_RAM_BASE + st->ram_size) && st->ram) {
        return st->ram[phys - SH4_RAM_BASE];
    }
    if (phys < st->bios_size && st->bios) {
        return st->bios[phys];
    }
    if (st->read_cb) {
        return st->read_cb(st->bus_user, phys, 1u) & 0xFFu;
    }
    return 0u;
}

uint32_t sh4_read16(sh4_state_t *st, uint32_t addr) {
    uint32_t p4 = 0u;
    if (addr >= 0xF0000000u && sh4_p4_read(st, addr, 2u, &p4)) {
        return p4;
    }
    uint32_t phys = sh4_virt_to_phys(addr);
    if (sh4_is_ocram(st, phys)) {
        return sh4_load_u16_le(st->ocram + (sh4_ocram_offset(phys) & ~1u));
    }
    if (phys >= SH4_RAM_BASE && phys + 1u < (SH4_RAM_BASE + st->ram_size) && st->ram) {
        return sh4_load_u16_le(st->ram + (phys - SH4_RAM_BASE));
    }
    if (phys + 1u < st->bios_size && st->bios) {
        return sh4_load_u16_le(st->bios + phys);
    }
    if (st->read_cb) {
        return st->read_cb(st->bus_user, phys, 2u) & 0xFFFFu;
    }
    return 0u;
}

uint32_t sh4_read32(sh4_state_t *st, uint32_t addr) {
    if (addr >= SH4_SQ_BASE && addr < SH4_SQ_END) {
        return st->sq[(addr >> 5) & 1u][(addr >> 2) & 7u];
    }
    uint32_t p4 = 0u;
    if (addr >= 0xF0000000u && sh4_p4_read(st, addr, 4u, &p4)) {
        return p4;
    }
    uint32_t phys = sh4_virt_to_phys(addr);
    if (sh4_is_ocram(st, phys)) {
        return sh4_load_u32_le(st->ocram + (sh4_ocram_offset(phys) & ~3u));
    }
    if (phys >= SH4_RAM_BASE && phys + 3u < (SH4_RAM_BASE + st->ram_size) && st->ram) {
        return sh4_load_u32_le(st->ram + (phys - SH4_RAM_BASE));
    }
    if (phys + 3u < st->bios_size && st->bios) {
        return sh4_load_u32_le(st->bios + phys);
    }
    if (st->read_cb) {
        return st->read_cb(st->bus_user, phys, 4u);
    }
    return 0u;
}

void sh4_write8(sh4_state_t *st, uint32_t addr, uint32_t val) {
    if (addr >= 0xF0000000u && sh4_p4_write(st, addr, val, 1u)) {
        return;
    }
    uint32_t phys = sh4_virt_to_phys(addr);
    if (sh4_is_ocram(st, phys)) {
        st->ocram[sh4_ocram_offset(phys)] = (uint8_t)(val & 0xFFu);
        return;
    }
    if (phys >= SH4_RAM_BASE && phys < (SH4_RAM_BASE + st->ram_size) && st->ram) {
        uint32_t off = phys - SH4_RAM_BASE;
        st->ram[off] = (uint8_t)(val & 0xFFu);
        sh4_mark_code_dirty_span(st, off, 1u);
        return;
    }
    if (st->write_cb) {
        st->write_cb(st->bus_user, phys, val & 0xFFu, 1u);
    }
}

void sh4_write16(sh4_state_t *st, uint32_t addr, uint32_t val) {
    if (addr >= 0xF0000000u && sh4_p4_write(st, addr, val, 2u)) {
        return;
    }
    uint32_t phys = sh4_virt_to_phys(addr);
    if (sh4_is_ocram(st, phys)) {
        sh4_store_u16_le(st->ocram + (sh4_ocram_offset(phys) & ~1u), val);
        return;
    }
    if (phys >= SH4_RAM_BASE && phys + 1u < (SH4_RAM_BASE + st->ram_size) && st->ram) {
        uint32_t off = phys - SH4_RAM_BASE;
        sh4_store_u16_le(st->ram + off, val);
        sh4_mark_code_dirty_span(st, off, 2u);
        return;
    }
    if (st->write_cb) {
        st->write_cb(st->bus_user, phys, val & 0xFFFFu, 2u);
    }
}

void sh4_write32(sh4_state_t *st, uint32_t addr, uint32_t val) {
    if (addr >= SH4_SQ_BASE && addr < SH4_SQ_END) {
        st->sq[(addr >> 5) & 1u][(addr >> 2) & 7u] = val;
        return;
    }
    if (addr >= 0xF0000000u && sh4_p4_write(st, addr, val, 4u)) {
        return;
    }
    uint32_t phys = sh4_virt_to_phys(addr);
    if (sh4_is_ocram(st, phys)) {
        sh4_store_u32_le(st->ocram + (sh4_ocram_offset(phys) & ~3u), val);
        return;
    }
    if (phys >= SH4_RAM_BASE && phys + 3u < (SH4_RAM_BASE + st->ram_size) && st->ram) {
        uint32_t off = phys - SH4_RAM_BASE;
        sh4_store_u32_le(st->ram + off, val);
        sh4_mark_code_dirty_span(st, off, 4u);
        return;
    }
    if (st->write_cb) {
        st->write_cb(st->bus_user, phys, val, 4u);
    }
}

void sh4_pref(sh4_state_t *st, uint32_t addr) {
    if (addr < SH4_SQ_BASE || addr >= SH4_SQ_END) {
        return;
    }
    uint32_t bank = (addr >> 5) & 1u;
    uint32_t qacr = bank ? st->qacr1 : st->qacr0;
    uint32_t dst = ((qacr & 0x1Cu) << 24) | (addr & 0x03FFFFE0u);
    const uint32_t *words = st->sq[bank];
    if (dst >= SH4_RAM_BASE && dst + 32u <= (SH4_RAM_BASE + st->ram_size) && st->ram) {
        uint32_t roff = dst - SH4_RAM_BASE;
        for (uint32_t w = 0u; w < 8u; ++w) {
            sh4_store_u32_le(st->ram + roff + w * 4u, words[w]);
        }
        sh4_mark_code_dirty_span(st, roff, 32u);
        return;
    }
    /* Push only Holly TA polygon/YUV bursts (0x10xxxxxx / 0x12xxxxxx) to the
     * coherent L3 ring; direct VRAM/LMMODE destinations go straight to sq_flush_cb. */
    uint32_t area = (dst >> 24) & 0x1Fu;
    uint32_t is_ta = (area == 0x10u || area == 0x12u);

    if (is_ta && st->coherent) {
        if (fes_sh4_sq_try_push(st->coherent, dst, words) != 0 && st->sq_flush_cb) {
            uint32_t prev_tail = __atomic_load_n(&st->coherent->sq_tail, __ATOMIC_ACQUIRE);
            for (uint32_t retry = 0u; retry < 64u; ++retry) {
                st->sq_flush_cb(st->bus_user, dst, words);
                uint32_t cur_tail = __atomic_load_n(&st->coherent->sq_tail, __ATOMIC_ACQUIRE);
                if (cur_tail == prev_tail) {
                    break;
                }
                prev_tail = cur_tail;
                if (fes_sh4_sq_try_push(st->coherent, dst, words) == 0) {
                    break;
                }
            }
        }
    }
    if (st->sq_flush_cb) {
        st->sq_flush_cb(st->bus_user, dst, words);
    }
}

/* ------------------------------------------------------------------ */
/* Freestanding FPU math primitives (zero libm)                        */
/* ------------------------------------------------------------------ */

float sh4_sqrtf(float x) {
#if defined(__aarch64__)
    float res;
    __asm__("fsqrt %s0, %s1" : "=w"(res) : "w"(x));
    return res;
#else
    if (x <= 0.0f) {
        return (x == 0.0f) ? x : sh4_u32_to_f32(0x7FC00000u);
    }
    /* Initial guess via IEEE-754 exponent halving + 4 Newton-Raphson steps. */
    uint32_t bits = sh4_f32_to_u32(x);
    bits = 0x1FBD1DF5u + (bits >> 1);
    float g = sh4_u32_to_f32(bits);
    for (int i = 0; i < 4; ++i) {
        g = 0.5f * (g + x / g);
    }
    return g;
#endif
}

float sh4_fsrra(float x) {
    return 1.0f / sh4_sqrtf(x);
}

/*
 * Freestanding minimax approximation for SH-4 FSCA (16-bit full-circle angle).
 * Accurate to < 2e-7 across all 65536 input angles (better than SH-4 HW table).
 */
static float sh4_sin_reduced(float x) {
    /* Valid for |x| <= pi/4. */
    float x2 = x * x;
    return x * (1.0f + x2 * (-0.16666667f +
           x2 * (0.0083333310f +
           x2 * (-0.00019840874f +
           x2 * 2.7525562e-6f))));
}

static float sh4_cos_reduced(float x) {
    /* Valid for |x| <= pi/4. */
    float x2 = x * x;
    return 1.0f + x2 * (-0.5f +
           x2 * (0.041666641f +
           x2 * (-0.0013888397f +
           x2 * 2.4760495e-5f)));
}

void sh4_fsca(uint32_t angle_u16, float *out_sin, float *out_cos) {
    /* Map [0, 65536) -> octant + reduced offset in [-pi/4, pi/4]. */
    const float k_pi_over_4 = 0.7853981633974483f;
    uint32_t a = angle_u16 & 0xFFFFu;
    /* Quarter-circle = 16384; shift by 8192 for nearest octant rounding. */
    uint32_t q = ((a + 8192u) >> 14) & 3u;
    int32_t rem = (int32_t)a - (int32_t)(q * 16384u);
    if (rem > 32768) {
        rem -= 65536;
    }
    float t = ((float)rem / 8192.0f) * k_pi_over_4;
    float s = sh4_sin_reduced(t);
    float c = sh4_cos_reduced(t);
    switch (q) {
    case 0u: *out_sin =  s; *out_cos =  c; break;
    case 1u: *out_sin =  c; *out_cos = -s; break;
    case 2u: *out_sin = -s; *out_cos = -c; break;
    default: *out_sin = -c; *out_cos =  s; break;
    }
}

float sh4_fipr(const uint32_t a[4], const uint32_t b[4]) {
    float sum = 0.0f;
    for (int i = 0; i < 4; ++i) {
        sum += sh4_u32_to_f32(a[i]) * sh4_u32_to_f32(b[i]);
    }
    return sum;
}

void sh4_ftrv(const uint32_t mtx[16], uint32_t vec[4]) {
    /* SH-4 column-major 4x4 matrix * 4-vector. */
    float x = sh4_u32_to_f32(vec[0]);
    float y = sh4_u32_to_f32(vec[1]);
    float z = sh4_u32_to_f32(vec[2]);
    float w = sh4_u32_to_f32(vec[3]);
    for (int row = 0; row < 4; ++row) {
        float acc = sh4_u32_to_f32(mtx[row + 0])  * x +
                    sh4_u32_to_f32(mtx[row + 4])  * y +
                    sh4_u32_to_f32(mtx[row + 8])  * z +
                    sh4_u32_to_f32(mtx[row + 12]) * w;
        vec[row] = sh4_f32_to_u32(acc);
    }
}

/* ------------------------------------------------------------------ */
/* FPU opcode execution (0xF***)                                       */
/* ------------------------------------------------------------------ */

static inline double sh4_get_dr(const sh4_state_t *st, uint32_t reg) {
    uint32_t idx = reg & 0xEu;
    union { uint64_t u; double d; } v;
    v.u = ((uint64_t)st->fr[idx] << 32) | (uint64_t)st->fr[idx + 1u];
    return v.d;
}

static inline void sh4_set_dr(sh4_state_t *st, uint32_t reg, double val) {
    uint32_t idx = reg & 0xEu;
    union { uint64_t u; double d; } v;
    v.d = val;
    st->fr[idx]      = (uint32_t)(v.u >> 32);
    st->fr[idx + 1u] = (uint32_t)v.u;
}

static double sh4_sqrtd(double x) {
#if defined(__aarch64__)
    double res;
    __asm__("fsqrt %d0, %d1" : "=w"(res) : "w"(x));
    return res;
#else
    if (x <= 0.0) {
        if (x == 0.0) return x;
        union { uint64_t u; double d; } nanv = { 0x7FF8000000000000ULL };
        return nanv.d;
    }
    union { uint64_t u; double d; } v;
    v.d = x;
    v.u = 0x1FF7A3BEA91D9B1BULL + (v.u >> 1);
    double g = v.d;
    for (int i = 0; i < 6; ++i) {
        g = 0.5 * (g + x / g);
    }
    return g;
#endif
}

static int sh4_exec_fpu(sh4_state_t *st, uint16_t op) {
    if (st->sr & SH4_SR_FD) {
        /* FPU-disabled is restartable: save the faulting instruction PC in SPC. */
        st->pc -= 2u;
        sh4_raise_exception(st, SH4_VEC_GENERAL, SH4_EXPEVT_FPU_DIS);
        return SH4_STEP_OK;
    }
    uint32_t n = (op >> 8) & 0xFu;
    uint32_t m = (op >> 4) & 0xFu;
    uint32_t lo = op & 0xFu;
    uint32_t pr = (st->fpscr & SH4_FPSCR_PR) != 0u;

    switch (lo) {
    case 0x0u: /* FADD */
        if (pr) sh4_set_dr(st, n, sh4_get_dr(st, n) + sh4_get_dr(st, m));
        else    st->fr[n] = sh4_f32_to_u32(sh4_u32_to_f32(st->fr[n]) + sh4_u32_to_f32(st->fr[m]));
        return SH4_STEP_OK;
    case 0x1u: /* FSUB */
        if (pr) sh4_set_dr(st, n, sh4_get_dr(st, n) - sh4_get_dr(st, m));
        else    st->fr[n] = sh4_f32_to_u32(sh4_u32_to_f32(st->fr[n]) - sh4_u32_to_f32(st->fr[m]));
        return SH4_STEP_OK;
    case 0x2u: /* FMUL */
        if (pr) sh4_set_dr(st, n, sh4_get_dr(st, n) * sh4_get_dr(st, m));
        else    st->fr[n] = sh4_f32_to_u32(sh4_u32_to_f32(st->fr[n]) * sh4_u32_to_f32(st->fr[m]));
        return SH4_STEP_OK;
    case 0x3u: /* FDIV */
        if (pr) sh4_set_dr(st, n, sh4_get_dr(st, n) / sh4_get_dr(st, m));
        else    st->fr[n] = sh4_f32_to_u32(sh4_u32_to_f32(st->fr[n]) / sh4_u32_to_f32(st->fr[m]));
        return SH4_STEP_OK;
    case 0x4u: /* FCMP/EQ */
        if (pr ? (sh4_get_dr(st, n) == sh4_get_dr(st, m))
               : (sh4_u32_to_f32(st->fr[n]) == sh4_u32_to_f32(st->fr[m]))) {
            st->sr |= SH4_SR_T;
        } else {
            st->sr &= ~SH4_SR_T;
        }
        return SH4_STEP_OK;
    case 0x5u: /* FCMP/GT */
        if (pr ? (sh4_get_dr(st, n) > sh4_get_dr(st, m))
               : (sh4_u32_to_f32(st->fr[n]) > sh4_u32_to_f32(st->fr[m]))) {
            st->sr |= SH4_SR_T;
        } else {
            st->sr &= ~SH4_SR_T;
        }
        return SH4_STEP_OK;
    case 0x6u: { /* FMOV.S @(R0,Rm), FRn */
        uint32_t addr = st->r[0] + st->r[m];
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t idx = n & 0xEu;
            /* On SH-4 hardware (matching fes_sh4.sv:1635), SZ=1 FMOV maps the
             * lower address (addr+0) to the even register (idx) and addr+4 to idx+1. */
            if (n & 1u) {
                st->xf[idx]     = sh4_read32(st, addr);
                st->xf[idx + 1] = sh4_read32(st, addr + 4u);
            } else {
                st->fr[idx]     = sh4_read32(st, addr);
                st->fr[idx + 1] = sh4_read32(st, addr + 4u);
            }
        } else {
            st->fr[n] = sh4_read32(st, addr);
        }
        return SH4_STEP_OK;
    }
    case 0x7u: { /* FMOV.S FRm, @(R0,Rn) */
        uint32_t addr = st->r[0] + st->r[n];
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t idx = m & 0xEu;
            if (m & 1u) {
                sh4_write32(st, addr, st->xf[idx]);
                sh4_write32(st, addr + 4u, st->xf[idx + 1]);
            } else {
                sh4_write32(st, addr, st->fr[idx]);
                sh4_write32(st, addr + 4u, st->fr[idx + 1]);
            }
        } else {
            sh4_write32(st, addr, st->fr[m]);
        }
        return SH4_STEP_OK;
    }
    case 0x8u: /* FMOV.S @Rm, FRn */
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t idx = n & 0xEu;
            if (n & 1u) {
                st->xf[idx]     = sh4_read32(st, st->r[m]);
                st->xf[idx + 1] = sh4_read32(st, st->r[m] + 4u);
            } else {
                st->fr[idx]     = sh4_read32(st, st->r[m]);
                st->fr[idx + 1] = sh4_read32(st, st->r[m] + 4u);
            }
        } else {
            st->fr[n] = sh4_read32(st, st->r[m]);
        }
        return SH4_STEP_OK;
    case 0x9u: /* FMOV.S @Rm+, FRn */
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t idx = n & 0xEu;
            uint32_t a = st->r[m];
            if (n & 1u) {
                st->xf[idx]     = sh4_read32(st, a);
                st->xf[idx + 1] = sh4_read32(st, a + 4u);
            } else {
                st->fr[idx]     = sh4_read32(st, a);
                st->fr[idx + 1] = sh4_read32(st, a + 4u);
            }
            st->r[m] = a + 8u;
        } else {
            st->fr[n] = sh4_read32(st, st->r[m]);
            st->r[m] += 4u;
        }
        return SH4_STEP_OK;
    case 0xAu: /* FMOV.S FRm, @Rn */
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t idx = m & 0xEu;
            if (m & 1u) {
                sh4_write32(st, st->r[n], st->xf[idx]);
                sh4_write32(st, st->r[n] + 4u, st->xf[idx + 1]);
            } else {
                sh4_write32(st, st->r[n], st->fr[idx]);
                sh4_write32(st, st->r[n] + 4u, st->fr[idx + 1]);
            }
        } else {
            sh4_write32(st, st->r[n], st->fr[m]);
        }
        return SH4_STEP_OK;
    case 0xBu: /* FMOV.S FRm, @-Rn */
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t idx = m & 0xEu;
            st->r[n] -= 8u;
            if (m & 1u) {
                sh4_write32(st, st->r[n], st->xf[idx]);
                sh4_write32(st, st->r[n] + 4u, st->xf[idx + 1]);
            } else {
                sh4_write32(st, st->r[n], st->fr[idx]);
                sh4_write32(st, st->r[n] + 4u, st->fr[idx + 1]);
            }
        } else {
            st->r[n] -= 4u;
            sh4_write32(st, st->r[n], st->fr[m]);
        }
        return SH4_STEP_OK;
    case 0xCu: /* FMOV FRm, FRn */
        if (st->fpscr & SH4_FPSCR_SZ) {
            uint32_t dst = n & 0xEu;
            uint32_t src = m & 0xEu;
            uint32_t a = (m & 1u) ? st->xf[src]     : st->fr[src];
            uint32_t b = (m & 1u) ? st->xf[src + 1] : st->fr[src + 1];
            if (n & 1u) {
                st->xf[dst] = a; st->xf[dst + 1] = b;
            } else {
                st->fr[dst] = a; st->fr[dst + 1] = b;
            }
        } else {
            st->fr[n] = st->fr[m];
        }
        return SH4_STEP_OK;
    case 0xEu: /* FMAC FR0, FRm, FRn */
        st->fr[n] = sh4_f32_to_u32(
            sh4_u32_to_f32(st->fr[0]) * sh4_u32_to_f32(st->fr[m]) +
            sh4_u32_to_f32(st->fr[n])
        );
        return SH4_STEP_OK;
    case 0xDu:
        switch (m) {
        case 0x0u: st->fr[n] = st->fpul; return SH4_STEP_OK; /* FSTS FPUL, FRn */
        case 0x1u: st->fpul = st->fr[n]; return SH4_STEP_OK; /* FLDS FRn, FPUL */
        case 0x2u: /* FLOAT FPUL, FRn/DRn */
            if (pr) sh4_set_dr(st, n, (double)(int32_t)st->fpul);
            else    st->fr[n] = sh4_f32_to_u32((float)(int32_t)st->fpul);
            return SH4_STEP_OK;
        case 0x3u: /* FTRC FRn/DRn, FPUL */
            st->fpul = pr ? (uint32_t)(int32_t)sh4_get_dr(st, n)
                          : (uint32_t)(int32_t)sh4_u32_to_f32(st->fr[n]);
            return SH4_STEP_OK;
        case 0x4u: /* FNEG */
            st->fr[pr ? (n & 0xEu) : n] ^= 0x80000000u;
            return SH4_STEP_OK;
        case 0x5u: /* FABS */
            st->fr[pr ? (n & 0xEu) : n] &= 0x7FFFFFFFu;
            return SH4_STEP_OK;
        case 0x6u: /* FSQRT */
            if (pr) sh4_set_dr(st, n, sh4_sqrtd(sh4_get_dr(st, n)));
            else    st->fr[n] = sh4_f32_to_u32(sh4_sqrtf(sh4_u32_to_f32(st->fr[n])));
            return SH4_STEP_OK;
        case 0x7u: /* FSRRA */
            st->fr[n] = sh4_f32_to_u32(sh4_fsrra(sh4_u32_to_f32(st->fr[n])));
            return SH4_STEP_OK;
        case 0x8u: /* FLDI0 */
            st->fr[n] = 0x00000000u;
            return SH4_STEP_OK;
        case 0x9u: /* FLDI1 */
            st->fr[n] = 0x3F800000u;
            return SH4_STEP_OK;
        case 0xAu: /* FCNVSD FPUL, DRn */
            sh4_set_dr(st, n, (double)sh4_u32_to_f32(st->fpul));
            return SH4_STEP_OK;
        case 0xBu: /* FCNVDS DRn, FPUL */
            st->fpul = sh4_f32_to_u32((float)sh4_get_dr(st, n));
            return SH4_STEP_OK;
        case 0xEu: { /* FIPR FVm, FVn */
            uint32_t vn = (n & 0xCu);
            uint32_t vm = ((n & 3u) << 2);
            st->fr[vn + 3u] = sh4_f32_to_u32(sh4_fipr(&st->fr[vm], &st->fr[vn]));
            return SH4_STEP_OK;
        }
        case 0xFu: {
            if ((n & 3u) == 0x1u) { /* FTRV XMTRX, FVn */
                uint32_t vn = n & 0xCu;
                sh4_ftrv(st->xf, &st->fr[vn]);
                return SH4_STEP_OK;
            }
            if ((n & 1u) == 0x0u) { /* FSCA FPUL, DRn */
                uint32_t dr = n & 0xEu;
                float s = 0.0f, c = 0.0f;
                sh4_fsca(st->fpul, &s, &c);
                st->fr[dr]      = sh4_f32_to_u32(s);
                st->fr[dr + 1u] = sh4_f32_to_u32(c);
                return SH4_STEP_OK;
            }
            if (n == 0x3u) { /* FSCHG */
                st->fpscr ^= SH4_FPSCR_SZ;
                return SH4_STEP_OK;
            }
            if (n == 0x7u) { /* FPRCHG */
                st->fpscr ^= SH4_FPSCR_PR;
                return SH4_STEP_OK;
            }
            if (n == 0xBu) { /* FRCHG */
                sh4_set_fpscr(st, st->fpscr ^ SH4_FPSCR_FR);
                return SH4_STEP_OK;
            }
            break;
        }
        default:
            break;
        }
        break;
    default:
        break;
    }
    st->unhandled_opcode = op;
    st->unhandled_pc = st->pc - 2u;
    return SH4_STEP_UNHANDLED;
}

/* ------------------------------------------------------------------ */
/* Core SH-4 single-instruction step                                   */
/* ------------------------------------------------------------------ */

static void sh4_set_delay_branch(sh4_state_t *st, uint32_t target) {
    st->in_delay_slot = 1u;
    st->delay_target = target;
}

int sh4_step_one(sh4_state_t *st) {
    if (st->halted) {
        return SH4_STEP_HALTED;
    }
    if (st->sleeping) {
        if (!sh4_try_take_irq(st)) {
            return SH4_STEP_SLEEP;
        }
    }
    if (!st->in_delay_slot) {
        (void)sh4_try_take_irq(st);
    }

    uint32_t cur_pc = st->pc;
    uint16_t op = (uint16_t)sh4_read16(st, cur_pc);
    uint32_t was_delay = st->in_delay_slot;
    uint32_t saved_target = st->delay_target;

    st->pc = cur_pc + 2u;
    if (was_delay) {
        st->in_delay_slot = 0u;
    }
    st->cycles += 1u;

    uint32_t hi = (op >> 12) & 0xFu;
    uint32_t n  = (op >> 8) & 0xFu;
    uint32_t m  = (op >> 4) & 0xFu;
    uint32_t lo = op & 0xFu;
    int rc = SH4_STEP_OK;

    switch (hi) {
    case 0x0u:
        switch (lo) {
        case 0x2u:
            switch (m) {
            case 0x0u: st->r[n] = st->sr; break;   /* STC SR */
            case 0x1u: st->r[n] = st->gbr; break;  /* STC GBR */
            case 0x2u: st->r[n] = st->vbr; break;  /* STC VBR */
            case 0x3u: st->r[n] = st->ssr; break;  /* STC SSR */
            case 0x4u: st->r[n] = st->spc; break;  /* STC SPC */
            case 0x8u: case 0x9u: case 0xAu: case 0xBu:
            case 0xCu: case 0xDu: case 0xEu: case 0xFu:
                st->r[n] = st->r_bank[m - 8u];     /* STC Rm_BANK */
                break;
            default: rc = SH4_STEP_UNHANDLED; break;
            }
            break;
        case 0x3u:
            switch (m) {
            case 0x0u: st->pr = st->pc + 2u; sh4_set_delay_branch(st, st->pc + 2u + st->r[n]); break; /* BSRF */
            case 0x2u: sh4_set_delay_branch(st, st->pc + 2u + st->r[n]); break; /* BRAF */
            case 0x8u: sh4_pref(st, st->r[n]); break; /* PREF @Rn */
            case 0x9u: /* OCBI @Rn */
                if (st->code_dirty_pages && st->code_dirty_count > 0u) {
                    uint32_t phys = sh4_virt_to_phys(st->r[n]);
                    if (phys >= SH4_RAM_BASE && phys < SH4_RAM_BASE + st->ram_size) {
                        sh4_mark_code_dirty_span(st, (phys - SH4_RAM_BASE) & ~31u, 32u);
                    }
                }
                break;
            case 0xAu: /* OCBP @Rn */
            case 0xBu: /* OCBWB @Rn */
                break;
            case 0xCu: /* MOVCA.L R0, @Rn */
                sh4_write32(st, st->r[n], st->r[0]);
                break;
            default: rc = SH4_STEP_UNHANDLED; break;
            }
            break;
        case 0x4u: sh4_write8(st, st->r[0] + st->r[n], st->r[m]); break;
        case 0x5u: sh4_write16(st, st->r[0] + st->r[n], st->r[m]); break;
        case 0x6u: sh4_write32(st, st->r[0] + st->r[n], st->r[m]); break;
        case 0x7u: st->macl = (uint32_t)((int32_t)st->r[n] * (int32_t)st->r[m]); break; /* MUL.L */
        case 0x8u:
            switch (m) {
            case 0x0u: st->sr &= ~SH4_SR_T; break; /* CLRT */
            case 0x1u: st->sr |= SH4_SR_T; break;  /* SETT */
            case 0x2u: st->macl = 0u; st->mach = 0u; break; /* CLRMAC */
            case 0x3u: break; /* LDTLB (no-op) */
            case 0x4u: st->sr &= ~SH4_SR_S; break; /* CLRS */
            case 0x5u: st->sr |= SH4_SR_S; break;  /* SETS */
            default: rc = SH4_STEP_UNHANDLED; break;
            }
            break;
        case 0x9u:
            switch (m) {
            case 0x0u: break; /* NOP */
            case 0x1u: st->sr &= ~(SH4_SR_M | SH4_SR_Q | SH4_SR_T); break; /* DIV0U */
            case 0x2u: st->r[n] = (st->sr & SH4_SR_T) ? 1u : 0u; break; /* MOVT */
            default: rc = SH4_STEP_UNHANDLED; break;
            }
            break;
        case 0xAu:
            switch (m) {
            case 0x0u: st->r[n] = st->mach; break;
            case 0x1u: st->r[n] = st->macl; break;
            case 0x2u: st->r[n] = st->pr; break;
            case 0x3u: st->r[n] = st->sgr; break;
            case 0x5u: st->r[n] = st->fpul; break;
            case 0x6u: st->r[n] = st->fpscr; break;
            case 0xFu: st->r[n] = st->dbr; break;
            default: rc = SH4_STEP_UNHANDLED; break;
            }
            break;
        case 0xBu:
            switch (m) {
            case 0x0u: sh4_set_delay_branch(st, st->pr); break; /* RTS */
            case 0x1u: /* SLEEP */
                st->sleeping = 1u;
                if (st->sleep_cb) {
                    st->sleep_cb(st->bus_user);
                }
                if (sh4_try_take_irq(st)) {
                    rc = SH4_STEP_OK;
                } else {
                    rc = SH4_STEP_SLEEP;
                }
                break;
            case 0x2u: /* RTE */
                sh4_set_delay_branch(st, st->spc);
                sh4_set_sr(st, st->ssr);
                break;
            default: rc = SH4_STEP_UNHANDLED; break;
            }
            break;
        case 0xCu: st->r[n] = sh4_sign_ext8(sh4_read8(st, st->r[0] + st->r[m])); break;
        case 0xDu: st->r[n] = sh4_sign_ext16(sh4_read16(st, st->r[0] + st->r[m])); break;
        case 0xEu: st->r[n] = sh4_read32(st, st->r[0] + st->r[m]); break;
        case 0xFu: { /* MAC.L @Rm+, @Rn+ */
            int64_t a = (int64_t)(int32_t)sh4_read32(st, st->r[m]);
            st->r[m] += 4u;
            int64_t b = (int64_t)(int32_t)sh4_read32(st, st->r[n]);
            st->r[n] += 4u;
            int64_t acc = (int64_t)(((uint64_t)st->mach << 32) | (uint64_t)st->macl);
            acc += a * b;
            if (st->sr & SH4_SR_S) {
                if (acc > 0x00007FFFFFFFFFFFLL) acc = 0x00007FFFFFFFFFFFLL;
                else if (acc < -0x0000800000000000LL) acc = -0x0000800000000000LL;
            }
            st->mach = (uint32_t)((uint64_t)acc >> 32);
            st->macl = (uint32_t)(uint64_t)acc;
            break;
        }
        default: rc = SH4_STEP_UNHANDLED; break;
        }
        break;

    case 0x1u: /* MOV.L Rm, @(disp*4, Rn) */
        sh4_write32(st, st->r[n] + (lo << 2), st->r[m]);
        break;

    case 0x2u:
        switch (lo) {
        case 0x0u: sh4_write8(st, st->r[n], st->r[m]); break;
        case 0x1u: sh4_write16(st, st->r[n], st->r[m]); break;
        case 0x2u: sh4_write32(st, st->r[n], st->r[m]); break;
        case 0x4u: st->r[n] -= 1u; sh4_write8(st, st->r[n], st->r[m]); break;
        case 0x5u: st->r[n] -= 2u; sh4_write16(st, st->r[n], st->r[m]); break;
        case 0x6u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->r[m]); break;
        case 0x7u: { /* DIV0S */
            uint32_t sr = st->sr & ~(SH4_SR_Q | SH4_SR_M | SH4_SR_T);
            uint32_t q = (st->r[n] >> 31) & 1u;
            uint32_t mb = (st->r[m] >> 31) & 1u;
            if (q) sr |= SH4_SR_Q;
            if (mb) sr |= SH4_SR_M;
            if (q ^ mb) sr |= SH4_SR_T;
            st->sr = sr;
            break;
        }
        case 0x8u: /* TST */
            if ((st->r[n] & st->r[m]) == 0u) st->sr |= SH4_SR_T;
            else st->sr &= ~SH4_SR_T;
            break;
        case 0x9u: st->r[n] &= st->r[m]; break;
        case 0xAu: st->r[n] ^= st->r[m]; break;
        case 0xBu: st->r[n] |= st->r[m]; break;
        case 0xCu: /* CMP/STR */
            {
                uint32_t tmp = st->r[n] ^ st->r[m];
                if (((tmp & 0xFFu) == 0u) || ((tmp & 0xFF00u) == 0u) ||
                    ((tmp & 0xFF0000u) == 0u) || ((tmp & 0xFF000000u) == 0u)) {
                    st->sr |= SH4_SR_T;
                } else {
                    st->sr &= ~SH4_SR_T;
                }
            }
            break;
        case 0xDu: st->r[n] = (st->r[n] >> 16) | (st->r[m] << 16); break; /* XTRCT */
        case 0xEu: st->macl = (uint32_t)(st->r[n] & 0xFFFFu) * (uint32_t)(st->r[m] & 0xFFFFu); break; /* MULU.W */
        case 0xFu: st->macl = (uint32_t)((int32_t)(int16_t)st->r[n] * (int32_t)(int16_t)st->r[m]); break; /* MULS.W */
        default: break;
        }
        break;

    case 0x3u:
        switch (lo) {
        case 0x0u: if (st->r[n] == st->r[m]) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T; break;
        case 0x2u: if (st->r[n] >= st->r[m]) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T; break;
        case 0x3u: if ((int32_t)st->r[n] >= (int32_t)st->r[m]) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T; break;
        case 0x4u: { /* DIV1 */
            uint32_t old_q = (st->sr & SH4_SR_Q) ? 1u : 0u;
            uint32_t mb = (st->sr & SH4_SR_M) ? 1u : 0u;
            uint32_t q = (st->r[n] >> 31) & 1u;
            uint32_t rn = (st->r[n] << 1) | ((st->sr & SH4_SR_T) ? 1u : 0u);
            uint32_t tmp0 = rn;
            uint32_t tmp1;
            if (old_q == mb) {
                rn -= st->r[m];
                tmp1 = (rn > tmp0) ? 1u : 0u;
            } else {
                rn += st->r[m];
                tmp1 = (rn < tmp0) ? 1u : 0u;
            }
            q ^= tmp1 ^ mb;
            st->r[n] = rn;
            st->sr &= ~(SH4_SR_Q | SH4_SR_T);
            if (q) st->sr |= SH4_SR_Q;
            if ((q ^ mb) == 0u) st->sr |= SH4_SR_T;
            break;
        }
        case 0x5u: { /* DMULU.L */
            uint64_t p = (uint64_t)st->r[n] * (uint64_t)st->r[m];
            st->mach = (uint32_t)(p >> 32);
            st->macl = (uint32_t)p;
            break;
        }
        case 0x6u: if (st->r[n] > st->r[m]) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T; break;
        case 0x7u: if ((int32_t)st->r[n] > (int32_t)st->r[m]) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T; break;
        case 0x8u: st->r[n] -= st->r[m]; break;
        case 0xAu: { /* SUBC */
            uint32_t tmp0 = st->r[n];
            uint32_t c = (st->sr & SH4_SR_T) ? 1u : 0u;
            uint32_t tmp1 = tmp0 - st->r[m];
            uint32_t res = tmp1 - c;
            st->r[n] = res;
            if (tmp0 < tmp1 || tmp1 < res) st->sr |= SH4_SR_T;
            else st->sr &= ~SH4_SR_T;
            break;
        }
        case 0xBu: { /* SUBV */
            int32_t d = (int32_t)st->r[n];
            int32_t s = (int32_t)st->r[m];
            int32_t r = (int32_t)((uint32_t)d - (uint32_t)s);
            st->r[n] = (uint32_t)r;
            if (((d ^ s) & (d ^ r)) < 0) st->sr |= SH4_SR_T;
            else st->sr &= ~SH4_SR_T;
            break;
        }
        case 0xCu: st->r[n] += st->r[m]; break;
        case 0xDu: { /* DMULS.L */
            int64_t p = (int64_t)(int32_t)st->r[n] * (int64_t)(int32_t)st->r[m];
            st->mach = (uint32_t)((uint64_t)p >> 32);
            st->macl = (uint32_t)(uint64_t)p;
            break;
        }
        case 0xEu: { /* ADDC */
            uint32_t tmp0 = st->r[n];
            uint32_t c = (st->sr & SH4_SR_T) ? 1u : 0u;
            uint32_t tmp1 = tmp0 + st->r[m];
            uint32_t res = tmp1 + c;
            st->r[n] = res;
            if (tmp1 < tmp0 || res < tmp1) st->sr |= SH4_SR_T;
            else st->sr &= ~SH4_SR_T;
            break;
        }
        case 0xFu: { /* ADDV */
            int32_t d = (int32_t)st->r[n];
            int32_t s = (int32_t)st->r[m];
            int32_t r = (int32_t)((uint32_t)d + (uint32_t)s);
            st->r[n] = (uint32_t)r;
            if (((~(d ^ s)) & (d ^ r)) < 0) st->sr |= SH4_SR_T;
            else st->sr &= ~SH4_SR_T;
            break;
        }
        default: rc = SH4_STEP_UNHANDLED; break;
        }
        break;

    case 0x4u:
        switch (op & 0xFFu) {
        case 0x00u: /* SHLL */
            if (st->r[n] & 0x80000000u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] <<= 1;
            break;
        case 0x01u: /* SHLR */
            if (st->r[n] & 1u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] >>= 1;
            break;
        case 0x04u: /* ROTL */
            if (st->r[n] & 0x80000000u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] = (st->r[n] << 1) | (st->r[n] >> 31);
            break;
        case 0x05u: /* ROTR */
            if (st->r[n] & 1u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] = (st->r[n] >> 1) | (st->r[n] << 31);
            break;
        case 0x08u: st->r[n] <<= 2; break; /* SHLL2 */
        case 0x09u: st->r[n] >>= 2; break; /* SHLR2 */
        case 0x0Bu: st->pr = st->pc + 2u; sh4_set_delay_branch(st, st->r[n]); break; /* JSR @Rn */
        case 0x0Eu: sh4_set_sr(st, st->r[n]); break; /* LDC Rn, SR */
        case 0x10u: /* DT Rn */
            st->r[n] -= 1u;
            if (st->r[n] == 0u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            break;
        case 0x11u: /* CMP/PZ */
            if ((int32_t)st->r[n] >= 0) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            break;
        case 0x15u: /* CMP/PL */
            if ((int32_t)st->r[n] > 0) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            break;
        case 0x18u: st->r[n] <<= 8; break; /* SHLL8 */
        case 0x19u: st->r[n] >>= 8; break; /* SHLR8 */
        case 0x1Bu: { /* TAS.B @Rn */
            uint32_t v = sh4_read8(st, st->r[n]);
            if (v == 0u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            sh4_write8(st, st->r[n], v | 0x80u);
            break;
        }
        case 0x1Eu: st->gbr = st->r[n]; break; /* LDC Rn, GBR */
        case 0x20u: /* SHAL */
            if (st->r[n] & 0x80000000u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] <<= 1;
            break;
        case 0x21u: /* SHAR */
            if (st->r[n] & 1u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] = (uint32_t)((int32_t)st->r[n] >> 1);
            break;
        case 0x24u: { /* ROTCL */
            uint32_t t = (st->sr & SH4_SR_T) ? 1u : 0u;
            if (st->r[n] & 0x80000000u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] = (st->r[n] << 1) | t;
            break;
        }
        case 0x25u: { /* ROTCR */
            uint32_t t = (st->sr & SH4_SR_T) ? 0x80000000u : 0u;
            if (st->r[n] & 1u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            st->r[n] = (st->r[n] >> 1) | t;
            break;
        }
        case 0x28u: st->r[n] <<= 16; break; /* SHLL16 */
        case 0x29u: st->r[n] >>= 16; break; /* SHLR16 */
        case 0x2Au: st->pr = st->r[n]; break; /* LDS Rn, PR */
        case 0x2Bu: sh4_set_delay_branch(st, st->r[n]); break; /* JMP @Rn */
        case 0x2Eu: st->vbr = st->r[n]; break; /* LDC Rn, VBR */
        case 0x0Au: st->mach = st->r[n]; break; /* LDS Rn, MACH */
        case 0x1Au: st->macl = st->r[n]; break; /* LDS Rn, MACL */
        case 0x5Au: st->fpul = st->r[n]; break; /* LDS Rn, FPUL */
        case 0x6Au: sh4_set_fpscr(st, st->r[n]); break; /* LDS Rn, FPSCR */
        case 0x26u: st->pr = sh4_read32(st, st->r[n]); st->r[n] += 4u; break; /* LDS.L @Rm+, PR */
        case 0x22u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->pr); break; /* STS.L PR, @-Rn */
        case 0x06u: st->mach = sh4_read32(st, st->r[n]); st->r[n] += 4u; break;
        case 0x16u: st->macl = sh4_read32(st, st->r[n]); st->r[n] += 4u; break;
        case 0x56u: st->fpul = sh4_read32(st, st->r[n]); st->r[n] += 4u; break;
        case 0x66u: sh4_set_fpscr(st, sh4_read32(st, st->r[n])); st->r[n] += 4u; break;
        case 0x02u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->mach); break;
        case 0x12u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->macl); break;
        case 0x52u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->fpul); break;
        case 0x62u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->fpscr); break;
        case 0x0Eu + 0x30u: st->ssr = st->r[n]; break; /* 0x3E LDC Rn, SSR */
        case 0x4Eu: st->spc = st->r[n]; break; /* LDC Rn, SPC */
        case 0xFAu: st->dbr = st->r[n]; break; /* LDC Rn, DBR */
        case 0x32u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->sgr); break; /* STC.L SGR, @-Rn */
        case 0xF2u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->dbr); break; /* STC.L DBR, @-Rn */
        case 0xF6u: st->dbr = sh4_read32(st, st->r[n]); st->r[n] += 4u; break; /* LDC.L @Rn+, DBR */
        case 0x03u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->sr); break;  /* STC.L SR, @-Rn */
        case 0x13u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->gbr); break; /* STC.L GBR, @-Rn */
        case 0x23u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->vbr); break; /* STC.L VBR, @-Rn */
        case 0x33u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->ssr); break; /* STC.L SSR, @-Rn */
        case 0x43u: st->r[n] -= 4u; sh4_write32(st, st->r[n], st->spc); break; /* STC.L SPC, @-Rn */
        case 0x07u: { uint32_t v = sh4_read32(st, st->r[n]); st->r[n] += 4u; sh4_set_sr(st, v); break; } /* LDC.L @Rn+, SR */
        case 0x17u: st->gbr = sh4_read32(st, st->r[n]); st->r[n] += 4u; break; /* LDC.L @Rn+, GBR */
        case 0x27u: st->vbr = sh4_read32(st, st->r[n]); st->r[n] += 4u; break; /* LDC.L @Rn+, VBR */
        case 0x37u: st->ssr = sh4_read32(st, st->r[n]); st->r[n] += 4u; break; /* LDC.L @Rn+, SSR */
        case 0x47u: st->spc = sh4_read32(st, st->r[n]); st->r[n] += 4u; break; /* LDC.L @Rn+, SPC */
        default:
            if (lo == 0xFu) { /* MAC.W @Rm+, @Rn+ */
                int32_t a = (int32_t)(int16_t)sh4_read16(st, st->r[m]);
                st->r[m] += 2u;
                int32_t b = (int32_t)(int16_t)sh4_read16(st, st->r[n]);
                st->r[n] += 2u;
                if (st->sr & SH4_SR_S) {
                    int64_t acc = (int64_t)(int32_t)st->macl + (int64_t)a * (int64_t)b;
                    if (acc > 0x7FFFFFFFLL) {
                        st->macl = 0x7FFFFFFFu;
                        st->mach |= 1u;
                    } else if (acc < -0x80000000LL) {
                        st->macl = 0x80000000u;
                        st->mach |= 1u;
                    } else {
                        st->macl = (uint32_t)(int32_t)acc;
                    }
                } else {
                    int64_t acc = (int64_t)(((uint64_t)st->mach << 32) | (uint64_t)st->macl);
                    acc += (int64_t)a * (int64_t)b;
                    st->mach = (uint32_t)((uint64_t)acc >> 32);
                    st->macl = (uint32_t)(uint64_t)acc;
                }
            } else if (lo == 0x3u && m >= 0x8u) { /* STC.L Rm_BANK, @-Rn */
                st->r[n] -= 4u;
                sh4_write32(st, st->r[n], st->r_bank[m - 8u]);
            } else if (lo == 0x7u && m >= 0x8u) { /* LDC.L @Rn+, Rm_BANK */
                st->r_bank[m - 8u] = sh4_read32(st, st->r[n]);
                st->r[n] += 4u;
            } else if (lo == 0xCu) { /* SHAD */
                int32_t s = (int32_t)st->r[m];
                if (s >= 0) st->r[n] <<= (s & 31);
                else if ((s & 31) == 0) st->r[n] = (st->r[n] & 0x80000000u) ? 0xFFFFFFFFu : 0u;
                else st->r[n] = (uint32_t)((int32_t)st->r[n] >> ((-s) & 31));
            } else if (lo == 0xDu) { /* SHLD */
                int32_t s = (int32_t)st->r[m];
                if (s >= 0) st->r[n] <<= (s & 31);
                else if ((s & 31) == 0) st->r[n] = 0u;
                else st->r[n] >>= ((-s) & 31);
            } else if (lo == 0xEu && m >= 0x8u) {
                st->r_bank[m - 8u] = st->r[n];
            } else {
                rc = SH4_STEP_UNHANDLED;
            }
            break;
        }
        break;

    case 0x5u: /* MOV.L @(disp*4, Rm), Rn */
        st->r[n] = sh4_read32(st, st->r[m] + (lo << 2));
        break;

    case 0x6u:
        switch (lo) {
        case 0x0u: st->r[n] = sh4_sign_ext8(sh4_read8(st, st->r[m])); break;
        case 0x1u: st->r[n] = sh4_sign_ext16(sh4_read16(st, st->r[m])); break;
        case 0x2u: st->r[n] = sh4_read32(st, st->r[m]); break;
        case 0x3u: st->r[n] = st->r[m]; break;
        case 0x4u: st->r[n] = sh4_sign_ext8(sh4_read8(st, st->r[m])); if (m != n) st->r[m] += 1u; break;
        case 0x5u: st->r[n] = sh4_sign_ext16(sh4_read16(st, st->r[m])); if (m != n) st->r[m] += 2u; break;
        case 0x6u: st->r[n] = sh4_read32(st, st->r[m]); if (m != n) st->r[m] += 4u; break;
        case 0x7u: st->r[n] = ~st->r[m]; break;
        case 0x8u: st->r[n] = (st->r[m] & 0xFFFF0000u) | ((st->r[m] & 0xFFu) << 8) | ((st->r[m] >> 8) & 0xFFu); break;
        case 0x9u: st->r[n] = (st->r[m] << 16) | (st->r[m] >> 16); break;
        case 0xAu: { /* NEGC */
            uint32_t tmp = 0u - st->r[m];
            uint32_t c = (st->sr & SH4_SR_T) ? 1u : 0u;
            uint32_t res = tmp - c;
            st->r[n] = res;
            if (0u < tmp || tmp < res) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            break;
        }
        case 0xBu: st->r[n] = 0u - st->r[m]; break; /* NEG */
        case 0xCu: st->r[n] = st->r[m] & 0xFFu; break; /* EXTU.B */
        case 0xDu: st->r[n] = st->r[m] & 0xFFFFu; break; /* EXTU.W */
        case 0xEu: st->r[n] = sh4_sign_ext8(st->r[m]); break; /* EXTS.B */
        case 0xFu: st->r[n] = sh4_sign_ext16(st->r[m]); break; /* EXTS.W */
        }
        break;

    case 0x7u: /* ADD #imm, Rn */
        st->r[n] += sh4_sign_ext8(op & 0xFFu);
        break;

    case 0x8u:
        switch (n) {
        case 0x0u: sh4_write8(st, st->r[m] + lo, st->r[0]); break;
        case 0x1u: sh4_write16(st, st->r[m] + (lo << 1), st->r[0]); break;
        case 0x4u: st->r[0] = sh4_sign_ext8(sh4_read8(st, st->r[m] + lo)); break;
        case 0x5u: st->r[0] = sh4_sign_ext16(sh4_read16(st, st->r[m] + (lo << 1))); break;
        case 0x8u: /* CMP/EQ #imm, R0 */
            if (st->r[0] == sh4_sign_ext8(op & 0xFFu)) st->sr |= SH4_SR_T;
            else st->sr &= ~SH4_SR_T;
            break;
        case 0x9u: /* BT disp */
            if (st->sr & SH4_SR_T) st->pc = cur_pc + 4u + (sh4_sign_ext8(op & 0xFFu) << 1);
            break;
        case 0xBu: /* BF disp */
            if (!(st->sr & SH4_SR_T)) st->pc = cur_pc + 4u + (sh4_sign_ext8(op & 0xFFu) << 1);
            break;
        case 0xDu: /* BT/S disp */
            if (st->sr & SH4_SR_T) sh4_set_delay_branch(st, cur_pc + 4u + (sh4_sign_ext8(op & 0xFFu) << 1));
            break;
        case 0xFu: /* BF/S disp */
            if (!(st->sr & SH4_SR_T)) sh4_set_delay_branch(st, cur_pc + 4u + (sh4_sign_ext8(op & 0xFFu) << 1));
            break;
        default: rc = SH4_STEP_UNHANDLED; break;
        }
        break;

    case 0x9u: /* MOV.W @(disp*2, PC), Rn */
        st->r[n] = sh4_sign_ext16(sh4_read16(st, cur_pc + 4u + ((op & 0xFFu) << 1)));
        break;

    case 0xAu: { /* BRA disp12 */
        int32_t d = (int32_t)((uint32_t)(op & 0xFFFu) << 20) >> 19;
        sh4_set_delay_branch(st, cur_pc + 4u + (uint32_t)d);
        break;
    }

    case 0xBu: { /* BSR disp12 */
        int32_t d = (int32_t)((uint32_t)(op & 0xFFFu) << 20) >> 19;
        st->pr = cur_pc + 4u;
        sh4_set_delay_branch(st, cur_pc + 4u + (uint32_t)d);
        break;
    }

    case 0xCu:
        switch (n) {
        case 0x0u: sh4_write8(st, st->gbr + (op & 0xFFu), st->r[0]); break;
        case 0x1u: sh4_write16(st, st->gbr + ((op & 0xFFu) << 1), st->r[0]); break;
        case 0x2u: sh4_write32(st, st->gbr + ((op & 0xFFu) << 2), st->r[0]); break;
        case 0x3u: /* TRAPA #imm */
            st->tra = (uint32_t)(op & 0xFFu) << 2;
            sh4_raise_exception(st, SH4_VEC_GENERAL, SH4_EXPEVT_TRAPA);
            break;
        case 0x4u: st->r[0] = sh4_sign_ext8(sh4_read8(st, st->gbr + (op & 0xFFu))); break;
        case 0x5u: st->r[0] = sh4_sign_ext16(sh4_read16(st, st->gbr + ((op & 0xFFu) << 1))); break;
        case 0x6u: st->r[0] = sh4_read32(st, st->gbr + ((op & 0xFFu) << 2)); break;
        case 0x7u: st->r[0] = ((cur_pc + 4u) & 0xFFFFFFFCu) + ((op & 0xFFu) << 2); break; /* MOVA */
        case 0x8u: /* TST #imm, R0 */
            if ((st->r[0] & (op & 0xFFu)) == 0u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            break;
        case 0x9u: st->r[0] &= (op & 0xFFu); break;
        case 0xAu: st->r[0] ^= (op & 0xFFu); break;
        case 0xBu: st->r[0] |= (op & 0xFFu); break;
        case 0xCu: { /* TST.B #imm, @(R0, GBR) */
            uint32_t v = sh4_read8(st, st->gbr + st->r[0]);
            if ((v & (op & 0xFFu)) == 0u) st->sr |= SH4_SR_T; else st->sr &= ~SH4_SR_T;
            break;
        }
        case 0xDu: { /* AND.B #imm, @(R0, GBR) */
            uint32_t a = st->gbr + st->r[0];
            sh4_write8(st, a, sh4_read8(st, a) & (op & 0xFFu));
            break;
        }
        case 0xEu: { /* XOR.B #imm, @(R0, GBR) */
            uint32_t a = st->gbr + st->r[0];
            sh4_write8(st, a, sh4_read8(st, a) ^ (op & 0xFFu));
            break;
        }
        case 0xFu: { /* OR.B #imm, @(R0, GBR) */
            uint32_t a = st->gbr + st->r[0];
            sh4_write8(st, a, sh4_read8(st, a) | (op & 0xFFu));
            break;
        }
        default: rc = SH4_STEP_UNHANDLED; break;
        }
        break;

    case 0xDu: /* MOV.L @(disp*4, PC), Rn */
        st->r[n] = sh4_read32(st, ((cur_pc + 4u) & 0xFFFFFFFCu) + ((op & 0xFFu) << 2));
        break;

    case 0xEu: /* MOV #imm, Rn */
        st->r[n] = sh4_sign_ext8(op & 0xFFu);
        break;

    case 0xFu:
        rc = sh4_exec_fpu(st, op);
        break;
    }

    if (was_delay && rc == SH4_STEP_OK) {
        st->pc = saved_target;
    }
    if (rc == SH4_STEP_UNHANDLED) {
        st->unhandled_opcode = op;
        st->unhandled_pc = cur_pc;
        st->halted = 1u;
    }
    return rc;
}

uint64_t sh4_run_cycles(sh4_state_t *st, uint64_t max_cycles) {
    uint64_t start = st->cycles;
    while ((st->cycles - start) < max_cycles) {
        int rc = sh4_step_one(st);
        if (rc != SH4_STEP_OK) {
            break;
        }
    }
    return st->cycles - start;
}
