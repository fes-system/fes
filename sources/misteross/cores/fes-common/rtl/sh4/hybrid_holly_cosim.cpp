// SPDX-License-Identifier: GPL-3.0-or-later
// End-to-end Verilator co-simulation of the Hybrid Dreamcast SH-4 AppCore
// (fes_sh4_bridge.sv + sh4_interp.c + sh4_appcore.c) against the real
// fes_sh7091 peripheral fabric and internal Holly PVR/TA RTL.

#include "Vfes_sh4_bram_system.h"
#include "verilated.h"

#include "fes_appcore.h"
#include "fes_appcore_cosim.h"
#include "fes_sh4_bridge.h"
#include "sh4_state.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

extern "C" const fes_appcore_export_t _fes_appcore_exp_g_sh4_vt;

// Bridge word offsets (matching fes_sh4_bridge.sv & fes_sh4_bridge.h).
static constexpr uint8_t BR_ADDR     = 0x00u;
static constexpr uint8_t BR_WDATA    = 0x01u;
static constexpr uint8_t BR_CTRL     = 0x02u;
static constexpr uint8_t BR_RDATA    = 0x03u;
static constexpr uint8_t BR_STATUS   = 0x04u;
static constexpr uint8_t BR_CYCLE_LO = 0x05u;
static constexpr uint8_t BR_CYCLE_HI = 0x06u;
static constexpr uint8_t BR_SQ_FLUSH = 0x07u;
static constexpr uint8_t BR_SQ_BUF0  = 0x08u;
static constexpr uint8_t BR_IRQ_ACK  = 0x10u;

// SH7091 on-chip register addresses.
static constexpr uint32_t TMU_TSTR  = 0xFFD80004u;
static constexpr uint32_t TMU_TCOR0 = 0xFFD80008u;
static constexpr uint32_t TMU_TCNT0 = 0xFFD8000Cu;
static constexpr uint32_t TMU_TCR0  = 0xFFD80010u;
static constexpr uint32_t INTC_IPRA = 0xFFD00004u;

// Holly / PVR register addresses (P2 uncached aliases).
static constexpr uint32_t PVR_ID            = 0xA05F8000u;
static constexpr uint32_t PVR_REVISION      = 0xA05F8004u;
static constexpr uint32_t PVR_SOFTRESET     = 0xA05F8008u;
static constexpr uint32_t PVR_VO_BORDER_COL = 0xA05F8040u;
static constexpr uint32_t PVR_FB_R_CTRL     = 0xA05F8044u;
static constexpr uint32_t PVR_TA_OL_BASE    = 0xA05F8124u;
static constexpr uint32_t PVR_TA_ISP_BASE   = 0xA05F8128u;
static constexpr uint32_t PVR_TA_OL_LIMIT   = 0xA05F812Cu;
static constexpr uint32_t PVR_TA_ISP_LIMIT  = 0xA05F8130u;
static constexpr uint32_t PVR_TA_NEXT_OPB   = 0xA05F8134u;
static constexpr uint32_t PVR_TA_ITP_CURR   = 0xA05F8138u;
static constexpr uint32_t PVR_TA_TILE_CLIP  = 0xA05F813Cu;
static constexpr uint32_t PVR_TA_ALLOC_CTRL = 0xA05F8140u;
static constexpr uint32_t PVR_TA_LIST_INIT  = 0xA05F8144u;
static constexpr uint32_t PVR_TA_NEXT_OPB_I = 0xA05F8164u;

// TA Polygon FIFO physical address (POST_TA_SQ target: addr[28:23] == 0x20).
static constexpr uint32_t TA_FIFO_ADDR = 0x10000000u;

struct CosimRig {
    Vfes_sh4_bram_system dut;
    std::vector<uint8_t> ram;
    std::vector<uint8_t> bios;
    std::vector<uint8_t> vram;
    fes_sh4_coherent_t   coh;

    uint64_t ticks = 0;
    bool     ext_read_pending = false;
    uint32_t ext_read_word = 0;

    // Telemetry observed on real Holly RTL ports.
    uint64_t pvr_accept_count = 0;
    uint64_t pvr_accept_last_count = 0;
    uint64_t pvr_mem_write_count = 0;
    uint64_t pvr_mem_read_count = 0;
    uint64_t sq_drained_bursts = 0;
    uint32_t last_pvr_word = 0;
    uint32_t last_pvr_addr = 0;
    uint32_t last_irq_level = 0;
    uint32_t last_irq_event = 0;
    bool     saw_irq_pending = false;
    bool     saw_irq_ack_pulse = false;
    uint64_t bus_timeout_errors = 0;

    CosimRig()
        : ram(SH4_RAM_SIZE, 0),
          bios(SH4_BIOS_SIZE, 0),
          vram(8u * 1024u * 1024u, 0) {
        std::memset(&coh, 0, sizeof(coh));
        coh.magic = FES_SH4_COHERENT_MAGIC;
        coh.version = FES_SH4_COHERENT_VERSION;

        dut.clk = 0;
        dut.cpu_clk = 0;
        dut.reset = 1;
        dut.rtc_tick = 0;
        dut.bus_tick = 1;
        dut.watchdog_tick = 1;
        dut.peripheral_tick = 1;
        dut.ext_mem_ready = 1;
        dut.ext_mem_line_done = 0;
        dut.ext_mem_rvalid = 0;
        dut.ext_mem_r_last = 1;
        dut.ext_mem_pair = 0;
        dut.ext_mem_first = 0;
        dut.ext_mem_partner = 0;
        dut.ext_mem_full = 0;
        dut.ext_mem_payload = 0;
        dut.ext_mem_rdata = 0;
        dut.pvr_mem_pack_next = 0;
        dut.pvr_mem_pack_prefetch = 0;
        dut.sci_rxd = 1;
        dut.sci_sck = 1;
        dut.scif_rxd = 1;
        dut.scif_cts_n = 1;
        dut.scif_tick = 0;
        dut.gpio_in = 0;
        dut.ddt_valid = 0;
        dut.ddt_kind = 0;
        dut.ddt_command = 0;
        dut.device_ready = 1;
        dut.device_rdata = 0;
        dut.pvr_ready = 1;
        dut.holly_frame_ready = 1;
        dut.pvr_hint_taken = 0;
        dut.pvr_bin_pending = 0;
        dut.pvr_bin_done = 0;
        dut.pvr_bin_unretired = 0;
        dut.pvr_row_inflight = 0;
        dut.pvr_row_retire = 0;
        dut.pvr_mem_ready = 0;
        dut.pvr_mem_rdata = 0;
        dut.pvr_region_offer = 0;
        dut.pvr_texture_offer = 0;
        dut.pvr_region_line_tag = 0;
        dut.pvr_region_line_available = 0;
        dut.pvr_region_snoop = 0;
        dut.pvr_region_snoop_line = 0;
        dut.pvr_ta_progress = 0;
        dut.pvr_ta_next_opb = 0;
        dut.pvr_ta_itp_current = 0;
        dut.pvr_reference_tick = 0;
        dut.holly_normal_event = 0;
        dut.holly_external_level = 0;
        dut.holly_error_event = 0;
        dut.maple_tx_ready = 1;
        dut.maple_rx_valid = 0;
        dut.maple_rx_last = 0;
        dut.maple_rx_data = 0;
        dut.gd_dmarq = 0;
        dut.gd_rx_valid = 0;
        dut.gd_tx_ready = 1;
        dut.gd_task_ready = 1;
        dut.gd_rx_data = 0;
        dut.g2_hardware_trigger = 0;
        dut.g2_ready = 0;
        dut.g2_rdata = 0;
        dut.g2_timeout = 0;
        dut.g2_retire_pending = 0;
        dut.g2_retired = 0;
        dut.irq_level = 0;
        dut.irq_event = 0;
        dut.nmi = 0;
        dut.nmi_while_blocked = 0;
        dut.load_we = 0;
        dut.load_word_addr = 0;
        dut.load_data = 0;
        dut.framebuffer_read = 0;
        dut.framebuffer_read_beat = 0;
        dut.bridge_write = 0;
        dut.bridge_read = 0;
        dut.bridge_addr = 0;
        dut.bridge_wdata = 0;

        dut.eval();
        for (int i = 0; i < 8; ++i) tick();
        dut.reset = 0;
        for (int i = 0; i < 4; ++i) tick();
    }

    static uint32_t load_u32(const std::vector<uint8_t> &mem, uint32_t off) {
        uint32_t v = 0;
        if (off + 4u <= mem.size()) std::memcpy(&v, &mem[off], 4u);
        return v;
    }

    static void store_u32(std::vector<uint8_t> &mem, uint32_t off, uint32_t val, uint8_t mask) {
        if (off + 4u > mem.size()) return;
        for (int b = 0; b < 4; ++b) {
            if (mask & (1u << b)) mem[off + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xFFu);
        }
    }

    void service_memories_pre_edge() {
        dut.ext_mem_rvalid = ext_read_pending ? 1 : 0;
        dut.ext_mem_rdata = ext_read_word;
        dut.ext_mem_r_last = 1;
        ext_read_pending = false;

        dut.pvr_mem_ready = 0;
        dut.pvr_reference_tick = (ticks & 1u) ? 1 : 0;
        dut.eval();

        if (dut.ext_mem_valid && dut.ext_mem_ready) {
            uint32_t addr = dut.ext_mem_addr & 0x1FFFFFFFu;
            bool is_write = dut.ext_mem_wstrb != 0;
            if (addr >= SH4_RAM_BASE && addr < SH4_RAM_BASE + SH4_RAM_SIZE) {
                uint32_t off = (addr - SH4_RAM_BASE) & ~3u;
                if (is_write) {
                    store_u32(ram, off, dut.ext_mem_wdata, dut.ext_mem_wstrb);
                } else {
                    ext_read_word = load_u32(ram, off);
                    ext_read_pending = true;
                }
            } else if (!is_write && addr < SH4_BIOS_SIZE) {
                ext_read_word = load_u32(bios, addr & ~3u);
                ext_read_pending = true;
            } else if (!is_write) {
                ext_read_word = 0;
                ext_read_pending = true;
            }
        }

        if (dut.pvr_mem_valid) {
            uint32_t voff = dut.pvr_mem_address & 0x007FFFFCu;
            dut.pvr_mem_ready = 1;
            if (dut.pvr_mem_write) {
                store_u32(vram, voff, dut.pvr_mem_wdata, dut.pvr_mem_mask);
                ++pvr_mem_write_count;
            } else {
                dut.pvr_mem_rdata = load_u32(vram, voff);
                ++pvr_mem_read_count;
            }
            // Settle combinational ready paths (scene_ready, port_done) before posedge clk,
            // matching bios_probe.cpp's eval() discipline.
            dut.eval();
        }

        if (dut.pvr_accept) {
            ++pvr_accept_count;
            if (dut.pvr_last) ++pvr_accept_last_count;
            last_pvr_word = dut.pvr_data;
            last_pvr_addr = dut.pvr_address;
        }
        if (dut.irq_ack) {
            saw_irq_ack_pulse = true;
        }
    }

    void tick() {
        service_memories_pre_edge();
        dut.clk = 1;
        dut.cpu_clk = 1;
        dut.eval();
        dut.clk = 0;
        dut.cpu_clk = 0;
        dut.eval();
        ++ticks;
    }

    void bridge_write(uint8_t word_off, uint32_t val) {
        dut.bridge_write = 1;
        dut.bridge_read = 0;
        dut.bridge_addr = word_off;
        dut.bridge_wdata = val;
        tick();
        dut.bridge_write = 0;
    }

    uint32_t bridge_read(uint8_t word_off) {
        dut.bridge_write = 0;
        dut.bridge_read = 1;
        dut.bridge_addr = word_off;
        tick();
        uint32_t val = dut.bridge_rdata;
        dut.bridge_read = 0;
        return val;
    }

    uint32_t wait_idle(uint32_t max_ticks = 4096u) {
        for (uint32_t i = 0; i < max_ticks; ++i) {
            uint32_t st = bridge_read(BR_STATUS);
            if (st & FES_SH4_MMIO_STATUS_IRQ_PENDING) {
                saw_irq_pending = true;
                last_irq_level = (st >> 12) & 0xFu;
                last_irq_event = (st >> 16) & 0xFFFu;
            }
            if (!(st & FES_SH4_MMIO_STATUS_BUSY)) return st;
        }
        uint32_t st = bridge_read(BR_STATUS);
        if (bus_timeout_errors < 3u) {
            std::fprintf(stderr,
                "  TIMEOUT #%llu: status=0x%08x ctrl=0x%08x addr=0x%08x "
                "ext_v=%u ext_a=0x%08x ext_w=0x%x pvr_v=%u pvr_acc=%u pvr_rdy=%u soft_rst=0x%x trace_ta=0x%x\n",
                (unsigned long long)(bus_timeout_errors + 1u), st,
                bridge_read(BR_CTRL), bridge_read(BR_ADDR),
                (unsigned)dut.ext_mem_valid, (unsigned)dut.ext_mem_addr, (unsigned)dut.ext_mem_wstrb,
                (unsigned)dut.pvr_valid, (unsigned)dut.pvr_accept, (unsigned)dut.pvr_ready,
                (unsigned)dut.pvr_soft_reset, (unsigned)dut.trace_ta);
        }
        ++bus_timeout_errors;
        return st;
    }

    void bus_write(uint32_t phys_addr, uint32_t val, uint32_t size) {
        uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                           (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                          FES_SH4_MMIO_CTRL_SIZE_L;
        wait_idle();
        bridge_write(BR_ADDR, phys_addr);
        bridge_write(BR_WDATA, val);
        bridge_write(BR_CTRL, FES_SH4_MMIO_CTRL_GO | FES_SH4_MMIO_CTRL_WRITE | sz_bits);
        wait_idle();
    }

    uint32_t bus_read(uint32_t phys_addr, uint32_t size) {
        uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                           (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                          FES_SH4_MMIO_CTRL_SIZE_L;
        wait_idle();
        bridge_write(BR_ADDR, phys_addr);
        bridge_write(BR_CTRL, FES_SH4_MMIO_CTRL_GO | sz_bits);
        wait_idle();
        return bridge_read(BR_RDATA);
    }

    static void sq_reg_write(void *user, uint32_t byte_off, uint32_t val) {
        static_cast<CosimRig *>(user)->bridge_write(static_cast<uint8_t>(byte_off / 4u), val);
    }

    static uint32_t sq_reg_read(void *user, uint32_t byte_off) {
        return static_cast<CosimRig *>(user)->bridge_read(static_cast<uint8_t>(byte_off / 4u));
    }

    void drain_sq_ring() {
        while (coh.sq_tail != coh.sq_head) {
            const fes_sh4_sq_entry_t &e = coh.sq_ring[coh.sq_tail & FES_SH4_SQ_RING_MASK];
            if (fes_sh4_mmio_submit_sq(sq_reg_write, sq_reg_read, this,
                                       e.dst_addr, e.words, 4096u) != 0) {
                ++bus_timeout_errors;
                break;
            }
            coh.sq_tail += 1u;
            ++sq_drained_bursts;
        }
    }

    void sync_irq_to_state(sh4_state_t *st) {
        uint32_t status = bridge_read(BR_STATUS);
        if (status & FES_SH4_MMIO_STATUS_IRQ_PENDING) {
            saw_irq_pending = true;
            last_irq_level = (status >> 12) & 0xFu;
            last_irq_event = (status >> 16) & 0xFFFu;
            st->pending_irq_level = last_irq_level;
            st->pending_irq_event = last_irq_event;
            coh.holly_irq_level = last_irq_level;
            coh.holly_irq_event = last_irq_event;
            coh.flags |= FES_SH4_COH_FLAG_IRQ_VALID;
            coh.seq += 1u;
        } else {
            st->pending_irq_level = 0;
            st->pending_irq_event = 0;
            coh.flags &= ~FES_SH4_COH_FLAG_IRQ_VALID;
        }
    }
};

static uint32_t cb_read(void *user, uint32_t phys_addr, uint32_t size) {
    return static_cast<CosimRig *>(user)->bus_read(phys_addr, size);
}

static void cb_write(void *user, uint32_t phys_addr, uint32_t val, uint32_t size) {
    static_cast<CosimRig *>(user)->bus_write(phys_addr, val, size);
}

static void cb_sq_flush(void *user, uint32_t dst_addr, const uint32_t words[8]) {
    (void)dst_addr;
    (void)words;
    static_cast<CosimRig *>(user)->drain_sq_ring();
}

static void init_sh4(sh4_state_t *st, CosimRig *rig) {
    sh4_reset(st);
    st->ram = rig->ram.data();
    st->ram_size = static_cast<uint32_t>(rig->ram.size());
    st->bios = rig->bios.data();
    st->bios_size = static_cast<uint32_t>(rig->bios.size());
    st->coherent = &rig->coh;
    st->read_cb = cb_read;
    st->write_cb = cb_write;
    st->sq_flush_cb = cb_sq_flush;
    st->bus_user = rig;
    // Enable interrupts (SR.MD=1, SR.BL=0, SR.IMASK=0).
    sh4_set_sr(st, SH4_SR_MD);
}

// SH-4 opcode encoders (tiny helper for inline guest tests).
static inline uint16_t op_mov_l_disp_pc(uint8_t rn, uint8_t disp4) {
    return static_cast<uint16_t>(0xD000u | (rn << 8) | disp4);
}
static inline uint16_t op_mov_l_store(uint8_t rm, uint8_t rn) {
    return static_cast<uint16_t>(0x2002u | (rn << 8) | (rm << 4));
}
static inline uint16_t op_mov_w_store(uint8_t rm, uint8_t rn) {
    return static_cast<uint16_t>(0x2001u | (rn << 8) | (rm << 4));
}
static inline uint16_t op_mov_b_store(uint8_t rm, uint8_t rn) {
    return static_cast<uint16_t>(0x2000u | (rn << 8) | (rm << 4));
}
static inline uint16_t op_mov_l_load(uint8_t rm, uint8_t rn) {
    return static_cast<uint16_t>(0x6002u | (rn << 8) | (rm << 4));
}
static inline uint16_t op_pref(uint8_t rn) {
    return static_cast<uint16_t>(0x0083u | (rn << 8));
}
static inline uint16_t op_nop() { return 0x0009u; }

static void emit_u16(std::vector<uint8_t> &ram, uint32_t off, uint16_t val) {
    ram[off] = static_cast<uint8_t>(val & 0xFFu);
    ram[off + 1u] = static_cast<uint8_t>((val >> 8) & 0xFFu);
}

static void emit_u32(std::vector<uint8_t> &ram, uint32_t off, uint32_t val) {
    std::memcpy(&ram[off], &val, 4u);
}

static bool test_tmu0_and_intc(CosimRig &rig) {
    std::puts("[1/4] SH7091 TMU0 + INTC real RTL via sh4_interp.c ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    // Run SH-4 guest code from 0x8C001000 that programs INTC.IPRA and TMU0.
    // Literal pool starts at 0x8C001040.
    const uint32_t code = 0x1000u;
    const uint32_t lit  = 0x1040u;
    emit_u32(rig.ram, lit + 0x00u, INTC_IPRA);
    emit_u32(rig.ram, lit + 0x04u, 0x0000A000u); // TMU0 priority = 10
    emit_u32(rig.ram, lit + 0x08u, TMU_TCOR0);
    emit_u32(rig.ram, lit + 0x0Cu, 0x00000008u);
    emit_u32(rig.ram, lit + 0x10u, TMU_TCNT0);
    emit_u32(rig.ram, lit + 0x14u, 0x00000008u);
    emit_u32(rig.ram, lit + 0x18u, TMU_TCR0);
    emit_u32(rig.ram, lit + 0x1Cu, 0x00000020u); // UNIE=1, prescaler=Pphi/4
    emit_u32(rig.ram, lit + 0x20u, TMU_TSTR);
    emit_u32(rig.ram, lit + 0x24u, 0x00000001u); // Start TMU0

    auto disp_for = [&](uint32_t pc_off, uint32_t lit_off) -> uint8_t {
        uint32_t base = (pc_off + 4u) & ~3u;
        return static_cast<uint8_t>((lit_off - base) / 4u);
    };

    uint32_t p = code;
    // IPRA = 0xA000
    emit_u16(rig.ram, p, op_mov_l_disp_pc(1, disp_for(p, lit + 0x00u))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_disp_pc(2, disp_for(p, lit + 0x04u))); p += 2;
    emit_u16(rig.ram, p, op_mov_w_store(2, 1)); p += 2;
    // TCOR0 = 8
    emit_u16(rig.ram, p, op_mov_l_disp_pc(1, disp_for(p, lit + 0x08u))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_disp_pc(2, disp_for(p, lit + 0x0Cu))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_store(2, 1)); p += 2;
    // TCNT0 = 8
    emit_u16(rig.ram, p, op_mov_l_disp_pc(1, disp_for(p, lit + 0x10u))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_disp_pc(2, disp_for(p, lit + 0x14u))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_store(2, 1)); p += 2;
    // TCR0 = 0x20 (UNIE)
    emit_u16(rig.ram, p, op_mov_l_disp_pc(1, disp_for(p, lit + 0x18u))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_disp_pc(2, disp_for(p, lit + 0x1Cu))); p += 2;
    emit_u16(rig.ram, p, op_mov_w_store(2, 1)); p += 2;
    // TSTR = 1 (start TMU0)
    emit_u16(rig.ram, p, op_mov_l_disp_pc(1, disp_for(p, lit + 0x20u))); p += 2;
    emit_u16(rig.ram, p, op_mov_l_disp_pc(2, disp_for(p, lit + 0x24u))); p += 2;
    emit_u16(rig.ram, p, op_mov_b_store(2, 1)); p += 2;
    emit_u16(rig.ram, p, op_nop()); p += 2;

    st.pc = 0x8C000000u + code;
    st.vbr = 0x8C002000u;
    for (int i = 0; i < 16; ++i) sh4_step_one(&st);

    // Wait for TMU0 to decrement and fire underflow IRQ into INTC.
    bool saw_decrement = false;
    uint32_t tcnt = 8;
    for (int i = 0; i < 160; ++i) {
        rig.tick();
        if ((i & 7) == 7) {
            tcnt = sh4_read32(&st, TMU_TCNT0);
            if (tcnt < 8u) saw_decrement = true;
            rig.sync_irq_to_state(&st);
            if (st.pending_irq_level == 10u) break;
        }
    }

    if (!saw_decrement) {
        std::fprintf(stderr, "FAIL: TMU0 TCNT0 did not decrement (tcnt=%u)\n", tcnt);
        return false;
    }
    if (st.pending_irq_level != 10u || st.pending_irq_event != 0x400u) {
        std::fprintf(stderr, "FAIL: Expected TMU0 IRQ level=10 event=0x400, got level=%u event=0x%x\n",
                     st.pending_irq_level, st.pending_irq_event);
        return false;
    }
    int took = sh4_try_take_irq(&st);
    rig.bridge_write(BR_IRQ_ACK, 1u);
    rig.tick();
    // TMU0 is an internal SH7091 IRQ (ext_ack only asserts for external IRQs in
    // fes_sh7091_intc.sv). Confirm stopping TMU0 and clearing TCR0.UNF clears STATUS.
    uint32_t tcr_before = sh4_read16(&st, TMU_TCR0);
    sh4_write8(&st, TMU_TSTR, 0u);
    sh4_write16(&st, TMU_TCR0, 0u);
    for (int i = 0; i < 4; ++i) rig.tick();
    uint32_t status_after = rig.bridge_read(BR_STATUS);

    if (!took || st.pc != 0x8C002600u || !(tcr_before & 0x0100u) ||
        (status_after & FES_SH4_MMIO_STATUS_IRQ_PENDING)) {
        std::fprintf(stderr, "FAIL: IRQ delivery mismatch (took=%d pc=0x%08x tcr=0x%x status_after=0x%08x)\n",
                     took, st.pc, tcr_before, status_after);
        return false;
    }
    std::printf("  PASS: TMU0 decremented (last tcnt=%u, UNF=1), INTC IRQ level=10 event=0x400 -> VBR+0x600, cleared\n",
                tcnt);
    return true;
}

static bool test_holly_pvr_regs(CosimRig &rig) {
    std::puts("[2/4] Real Holly PVR/SB config & display registers ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    uint32_t id = sh4_read32(&st, PVR_ID);
    uint32_t rev = sh4_read32(&st, PVR_REVISION);
    if (id != 0x17FD11DBu || rev != 0x00000011u) {
        std::fprintf(stderr, "FAIL: Holly PVR ID/REV mismatch: id=0x%08x rev=0x%08x\n", id, rev);
        return false;
    }

    // Write & read back display and TA configuration registers through real Holly RTL.
    sh4_write32(&st, PVR_VO_BORDER_COL, 0x00123456u);
    sh4_write32(&st, PVR_FB_R_CTRL, 0x00000005u);
    sh4_write32(&st, PVR_TA_OL_BASE, 0x00000000u);
    sh4_write32(&st, PVR_TA_ISP_BASE, 0x00080000u);
    sh4_write32(&st, PVR_TA_OL_LIMIT, 0x0007FFFFu);
    sh4_write32(&st, PVR_TA_ISP_LIMIT, 0x001FFFFFu);
    sh4_write32(&st, PVR_TA_TILE_CLIP, 0x000E0013u);
    sh4_write32(&st, PVR_TA_ALLOC_CTRL, 0x00000001u);
    sh4_write32(&st, PVR_TA_NEXT_OPB_I, 0x00000000u);
    sh4_write32(&st, PVR_TA_LIST_INIT, 0x80000000u);

    uint32_t border = sh4_read32(&st, PVR_VO_BORDER_COL);
    uint32_t isp_base = sh4_read32(&st, PVR_TA_ISP_BASE);
    uint32_t ol_limit = sh4_read32(&st, PVR_TA_OL_LIMIT);
    uint32_t tile_clip = sh4_read32(&st, PVR_TA_TILE_CLIP);
    uint32_t alloc_ctrl = sh4_read32(&st, PVR_TA_ALLOC_CTRL);
    if (border != 0x00123456u || isp_base != 0x00080000u ||
        ol_limit != 0x0007FFFFu || tile_clip != 0x000E0013u || alloc_ctrl != 0x00000001u) {
        std::fprintf(stderr, "FAIL: Holly reg readback mismatch border=0x%x isp=0x%x ol_lim=0x%x clip=0x%x alloc=0x%x\n",
                     border, isp_base, ol_limit, tile_clip, alloc_ctrl);
        return false;
    }
    std::printf("  PASS: PVR_ID=0x%08x PVR_REV=0x%08x border=0x%06x TA_ISP_BASE=0x%08x\n",
                id, rev, border, isp_base);
    return true;
}

static bool test_sq_pref_to_holly_ta(CosimRig &rig) {
    std::puts("[3/4] Store Queue PREF -> coherent ring -> fes_sh4_bridge mem_sq -> Holly TA ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    // Release Holly TA/CORE/SDRAM soft reset (resets to 0x7 on real hardware/RTL)
    // and initialize TA before streaming Store Queue bursts.
    sh4_write32(&st, PVR_SOFTRESET, 0u);
    for (int i = 0; i < 8; ++i) rig.tick();
    sh4_write32(&st, PVR_TA_OL_BASE, 0x00000000u);
    sh4_write32(&st, PVR_TA_ISP_BASE, 0x00080000u);
    sh4_write32(&st, PVR_TA_OL_LIMIT, 0x0007FFFFu);
    sh4_write32(&st, PVR_TA_ISP_LIMIT, 0x001FFFFFu);
    sh4_write32(&st, PVR_TA_TILE_CLIP, 0x000E0013u);
    sh4_write32(&st, PVR_TA_ALLOC_CTRL, 0x00000001u);
    sh4_write32(&st, PVR_TA_NEXT_OPB_I, 0x00000000u);
    sh4_write32(&st, PVR_TA_LIST_INIT, 0x80000000u);
    for (int i = 0; i < 8; ++i) rig.tick();

    // Program QACR0/QACR1 for TA Polygon FIFO (0x1000_0000 -> bits [4:2] = 4 -> 0x10).
    sh4_write32(&st, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&st, SH4_MMIO_QACR1, 0x10u);

    // Send 1 Polygon Parameter (32 B) + 3 vertices (32 B each) + End-of-List (32 B).
    const uint32_t packets[5][8] = {
        // Opaque untextured polygon parameter header (list 0, depth=ALWAYS, SRC=ONE/DST=ZERO, packed color).
        {0x80800000u, 0xC0000000u, 0x20000000u, 0x00000000u, 0u, 0u, 0u, 0u},
        // Vertex 0: packed color, (x=100, y=100, z=1)
        {0xE0000000u, sh4_f32_to_u32(100.0f), sh4_f32_to_u32(100.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFFFF0000u, 0u},
        // Vertex 1
        {0xE0000000u, sh4_f32_to_u32(200.0f), sh4_f32_to_u32(100.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFF00FF00u, 0u},
        // Vertex 2 (End of Strip)
        {0xF0000000u, sh4_f32_to_u32(150.0f), sh4_f32_to_u32(200.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFF0000FFu, 0u},
        // End of List marker
        {0x00000000u, 0u, 0u, 0u, 0u, 0u, 0u, 0u},
    };

    const uint64_t before_accept = rig.pvr_accept_count;
    const uint64_t before_bursts = rig.sq_drained_bursts;
    const uint32_t before_drops = rig.coh.sq_drops;

    // Emit SH-4 SQ writes + PREF instruction through sh4_step_one().
    for (int i = 0; i < 5; ++i) {
        uint32_t sq_addr = SH4_SQ_BASE + static_cast<uint32_t>(i * 32);
        for (uint32_t w = 0; w < 8u; ++w) {
            sh4_write32(&st, sq_addr + w * 4u, packets[i][w]);
        }
        // Execute actual SH-4 PREF @R4 instruction via interpreter.
        st.r[4] = sq_addr;
        emit_u16(rig.ram, 0x1800u, op_pref(4));
        st.pc = 0x8C001800u;
        sh4_step_one(&st);
    }

    // Immediately issue an ordinary MMIO read without an extra wait_idle()
    // after the final SQ burst; bus_read() must interlock cleanly on BUSY.
    uint32_t id_after_sq = sh4_read32(&st, PVR_ID);
    if (id_after_sq != 0x17FD11DBu) {
        std::fprintf(stderr, "FAIL: post-SQ PVR_ID readback mismatch: 0x%08x\n", id_after_sq);
        return false;
    }

    // Allow Holly TA OPB init (300 tiles for 640x480 @ ~2 ticks/tile) and the
    // posted Store Queue staging FIFO to drain completely into Holly TA.
    for (int i = 0; i < 4096; ++i) {
        rig.tick();
        if ((rig.pvr_accept_count - before_accept) >= 40u && i > 64) {
            for (int j = 0; j < 64; ++j) rig.tick();
            break;
        }
    }

    const uint64_t bursts_sent = rig.sq_drained_bursts - before_bursts;
    const uint64_t accepted_words = rig.pvr_accept_count - before_accept;
    const uint32_t drops = rig.coh.sq_drops - before_drops;

    if (bursts_sent != 5u || drops != 0u || accepted_words < 40u) {
        std::fprintf(stderr,
                     "FAIL: SQ->TA mismatch bursts=%llu drops=%u pvr_accept=%llu pvr_last=%llu vram_wr=%llu prims=%u trace_ta=0x%x last_addr=0x%08x\n",
                     (unsigned long long)bursts_sent, drops,
                     (unsigned long long)accepted_words,
                     (unsigned long long)rig.pvr_accept_last_count,
                     (unsigned long long)rig.pvr_mem_write_count,
                     (unsigned)rig.dut.holly_primitive_count,
                     (unsigned)rig.dut.trace_ta,
                     rig.last_pvr_addr);
        return false;
    }

    std::printf("  PASS: 5 SQ bursts (40 words) drained via POST_TA_SQ -> pvr_accept=%llu (last=%llu) drops=0 vram_wr=%llu prims=%u\n",
                (unsigned long long)accepted_words,
                (unsigned long long)rig.pvr_accept_last_count,
                (unsigned long long)rig.pvr_mem_write_count,
                (unsigned)rig.dut.holly_primitive_count);
    return true;
}

static bool test_appcore_cosim_lifecycle(CosimRig &rig) {
    std::puts("[4/4] fes_appcore_cosim.h lifecycle with sh4_hybrid_vtable ...");
    uint32_t mmio_shadow[64];
    std::memset(mmio_shadow, 0, sizeof(mmio_shadow));

    // Seed CYCLE_LO/HI from the live FPGA bridge.
    for (int i = 0; i < 16; ++i) rig.tick();
    mmio_shadow[FES_SH4_MMIO_CYCLE_LO / 4u] = rig.bridge_read(BR_CYCLE_LO);
    mmio_shadow[FES_SH4_MMIO_CYCLE_HI / 4u] = rig.bridge_read(BR_CYCLE_HI);

    fes_cosim_session_t sess;
    static uint8_t scratch[4096];
    static uint8_t shared[4096];
    if (std::strcmp(_fes_appcore_exp_g_sh4_vt.name, "sh4_hybrid") != 0) {
        std::fprintf(stderr, "FAIL: unexpected export name '%s'\n", _fes_appcore_exp_g_sh4_vt.name);
        return false;
    }
    fes_cosim_init_session(&sess, _fes_appcore_exp_g_sh4_vt.vtable, FES_SLOT_PERF0, 200000000ull,
                           scratch, sizeof(scratch),
                           shared, sizeof(shared),
                           rig.ram.data(), rig.ram.size(),
                           mmio_shadow, sizeof(mmio_shadow));
    fes_cosim_configure_coherent(&sess, &rig.coh, sizeof(rig.coh));

    int rc = fes_cosim_start(&sess);
    if (rc != 0) {
        std::fprintf(stderr, "FAIL: fes_cosim_start returned %d\n", rc);
        return false;
    }
    sess.stop_flag = 1u;
    sess.vtable->run(&sess.ctx);
    fes_cosim_deliver_irq(&sess, 6u);
    fes_cosim_stop(&sess);
    if (sess.irq_count != 1u || mmio_shadow[FES_SH4_MMIO_CYCLE_LO / 4u] == 0u) {
        std::fprintf(stderr, "FAIL: lifecycle check irq_count=%llu cycle_lo=%u\n",
                     (unsigned long long)sess.irq_count, mmio_shadow[FES_SH4_MMIO_CYCLE_LO / 4u]);
        return false;
    }
    std::printf("  PASS: sh4_hybrid export start/run/irq/stop OK, live FPGA CYCLE_LO=%u\n",
                mmio_shadow[FES_SH4_MMIO_CYCLE_LO / 4u]);
    return true;
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    CosimRig rig;

    bool ok = true;
    ok = test_tmu0_and_intc(rig) && ok;
    ok = test_holly_pvr_regs(rig) && ok;
    ok = test_sq_pref_to_holly_ta(rig) && ok;
    ok = test_appcore_cosim_lifecycle(rig) && ok;

    if (rig.bus_timeout_errors != 0u) {
        std::fprintf(stderr, "FAIL: %llu bridge bus timeouts occurred\n",
                     (unsigned long long)rig.bus_timeout_errors);
        ok = false;
    }

    if (ok) {
        std::printf("ALL 4/4 HYBRID DREAMCAST SH-4 HOLLY CO-SIM TESTS PASSED (ticks=%llu)\n",
                    (unsigned long long)rig.ticks);
        return 0;
    }
    return 1;
}
