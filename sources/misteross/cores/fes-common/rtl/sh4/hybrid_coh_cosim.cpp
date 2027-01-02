// SPDX-License-Identifier: GPL-3.0-or-later
// End-to-end Verilator co-simulation of the Hybrid Dreamcast SH-4 AppCore
// over the real Tier-B DE25 Coherent L3 Arena:
//   fes_de25_coherent_arena (256-bit ACE5-Lite manager + DMA guard)
//   + fes_sh4_sq_dma (autonomous SQ ring drain & IRQ doorbell)
//   + fes_sh4_bridge + real fes_sh7091 + internal Holly PVR/TA RTL
//   + real sh4_interp.c / sh4_jit_arm64.c / sh4_appcore.c

#include "Vhybrid_coh_cosim_top.h"
#include "verilated.h"

#include "fes_appcore.h"
#include "fes_appcore_cosim.h"
#include "fes_sh4_bridge.h"
#include "sh4_state.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

extern "C" const fes_appcore_export_t _fes_appcore_exp_g_sh4_vt;

// Coherent arena CSR offsets (from fes_de25_coherent_arena.vh).
static constexpr uint8_t CSR_ID             = 0x00u;
static constexpr uint8_t CSR_STATUS         = 0x08u;
static constexpr uint8_t CSR_COMMAND        = 0x0Cu;
static constexpr uint8_t CSR_GRANT_LO       = 0x10u;
static constexpr uint8_t CSR_GRANT_HI       = 0x14u;
static constexpr uint8_t CSR_GRANT_SPAN     = 0x18u;
static constexpr uint8_t CSR_GENERATION_LO  = 0x1Cu;
static constexpr uint8_t CSR_DOORBELL_COUNT = 0x28u;

static constexpr uint32_t kArenaID       = 0x44324341u;
static constexpr uint32_t kCoherentBase  = 0x84000000u;
static constexpr uint32_t kCoherentBytes = 256u * 1024u;

// MMIO word offsets (0x00..0x10 -> fes_sh4_bridge; 0x11..0x15 -> fes_sh4_sq_dma).
static constexpr uint8_t REG_ADDR        = 0x00u;
static constexpr uint8_t REG_WDATA       = 0x01u;
static constexpr uint8_t REG_CTRL        = 0x02u;
static constexpr uint8_t REG_RDATA       = 0x03u;
static constexpr uint8_t REG_STATUS      = 0x04u;
static constexpr uint8_t REG_CYCLE_LO    = 0x05u;
static constexpr uint8_t REG_CYCLE_HI    = 0x06u;
static constexpr uint8_t REG_IRQ_ACK     = 0x10u;
static constexpr uint8_t REG_COH_KICK    = 0x11u;
static constexpr uint8_t REG_COH_CTRL    = 0x12u;
static constexpr uint8_t REG_COH_STATUS  = 0x13u;
static constexpr uint8_t REG_COH_SQ_TAIL = 0x14u;
static constexpr uint8_t REG_COH_SEQ     = 0x15u;

// SH7091 on-chip register addresses.
static constexpr uint32_t TMU_TSTR  = 0xFFD80004u;
static constexpr uint32_t TMU_TCOR0 = 0xFFD80008u;
static constexpr uint32_t TMU_TCNT0 = 0xFFD8000Cu;
static constexpr uint32_t TMU_TCR0  = 0xFFD80010u;
static constexpr uint32_t INTC_IPRA = 0xFFD00004u;

// Holly / PVR register addresses (P2 uncached aliases).
static constexpr uint32_t PVR_ID            = 0xA05F8000u;
static constexpr uint32_t PVR_SOFTRESET     = 0xA05F8008u;
static constexpr uint32_t PVR_STARTRENDER   = 0xA05F8014u;
static constexpr uint32_t PVR_PARAM_BASE    = 0xA05F8020u;
static constexpr uint32_t PVR_REGION_BASE   = 0xA05F802Cu;
static constexpr uint32_t PVR_FB_W_CTRL     = 0xA05F8048u;
static constexpr uint32_t PVR_FB_W_LINESTR  = 0xA05F804Cu;
static constexpr uint32_t PVR_FB_W_SOF1     = 0xA05F8060u;
static constexpr uint32_t PVR_FB_X_CLIP     = 0xA05F8068u;
static constexpr uint32_t PVR_FB_Y_CLIP     = 0xA05F806Cu;
static constexpr uint32_t PVR_ISP_BACKGND_D = 0xA05F8088u;
static constexpr uint32_t PVR_ISP_BACKGND_T = 0xA05F808Cu;
static constexpr uint32_t PVR_TA_OL_BASE    = 0xA05F8124u;
static constexpr uint32_t PVR_TA_ISP_BASE   = 0xA05F8128u;
static constexpr uint32_t PVR_TA_OL_LIMIT   = 0xA05F812Cu;
static constexpr uint32_t PVR_TA_ISP_LIMIT  = 0xA05F8130u;
static constexpr uint32_t PVR_TA_TILE_CLIP  = 0xA05F813Cu;
static constexpr uint32_t PVR_TA_ALLOC_CTRL = 0xA05F8140u;
static constexpr uint32_t PVR_TA_LIST_INIT  = 0xA05F8144u;
static constexpr uint32_t PVR_TA_NEXT_OPB_I = 0xA05F8164u;
static constexpr uint32_t kWinGrantBase     = 0x80000000u;

struct CohRig;
static CohRig *g_rig = nullptr;

struct CohRig {
    Vhybrid_coh_cosim_top dut;
    std::vector<uint8_t> ram;
    std::vector<uint8_t> bios;
    std::vector<uint8_t> vram;
    alignas(64) uint8_t  arena_mem[kCoherentBytes];

    fes_sh4_coherent_t *coh() {
        return reinterpret_cast<fes_sh4_coherent_t *>(arena_mem);
    }

    uint64_t ticks = 0;
    bool     ext_read_pending = false;
    uint32_t ext_read_word = 0;

    // ACE5-Lite responder state.
    bool     aw_active = false;
    uint32_t aw_addr = 0;
    uint32_t wr_beats = 0;
    uint32_t wr_line_buf[16]{};
    bool     ar_active = false;
    uint32_t ar_addr = 0;
    uint32_t rd_beats = 0;
    uint64_t ace_reads = 0;
    uint64_t ace_writes = 0;
    bool     ace_attr_error = false;

    // 128-bit Avalon-MM HPS-window responder state.
    bool     win_rd_pending = false;
    bool     win_wr_resp_pending = false;
    uint32_t win_rd_addr = 0;

    // Holly telemetry.
    uint64_t pvr_accept_count = 0;
    uint64_t pvr_accept_last_count = 0;
    uint64_t win_write_count = 0;
    uint64_t holly_frame_done_count = 0;
    uint64_t bus_timeout_errors = 0;
    uint32_t wait_hook_ticks = 0;
    uint32_t last_seen_seq = 0;

    CohRig()
        : ram(SH4_RAM_SIZE, 0),
          bios(SH4_BIOS_SIZE, 0),
          vram(8u * 1024u * 1024u, 0) {
        std::memset(arena_mem, 0, sizeof(arena_mem));
        coh()->magic = FES_SH4_COHERENT_MAGIC;
        coh()->version = FES_SH4_COHERENT_VERSION;

        dut.clk = 0;
        dut.reset = 1;
        dut.core_hold = 1;
        dut.mmio_write = 0;
        dut.mmio_read = 0;
        dut.mmio_addr = 0;
        dut.mmio_wdata = 0;
        dut.vblank_pulse = 0;
        dut.ta_done_pulse = 0;
        dut.avs_address = 0;
        dut.avs_read = 0;
        dut.avs_write = 0;
        dut.avs_byteenable = 0xFu;
        dut.avs_writedata = 0;
        dut.m_awready = 1;
        dut.m_wready = 1;
        dut.m_bid = 0;
        dut.m_bresp = 0;
        dut.m_buser = 0;
        dut.m_bvalid = 0;
        dut.m_arready = 1;
        dut.m_rid = 0;
        dut.m_rresp = 0;
        dut.m_rlast = 0;
        dut.m_ruser = 0;
        dut.m_rvalid = 0;
        dut.ext_mem_ready = 1;
        dut.ext_mem_rvalid = 0;
        dut.ext_mem_r_last = 1;
        dut.ext_mem_rdata = 0;
        dut.pvr_ready = 1;
        dut.win_waitrequest = 0;
        for (int w = 0; w < 4; ++w) dut.win_readdata[w] = 0;
        dut.win_readdatavalid = 0;
        dut.pvr_reference_tick = 0;
        dut.holly_normal_event = 0;
        dut.holly_external_level = 0;

        dut.eval();
        for (int i = 0; i < 8; ++i) tick();
        dut.reset = 0;
        for (int i = 0; i < 4; ++i) tick();
        g_rig = this;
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

    void check_ace_aw_attrs() {
        if (dut.m_awmmusecsid != 0 || dut.m_awmmusid != 14 ||
            dut.m_awdomain != 2 || dut.m_awsnoop != 0 ||
            dut.m_awcache != 0xF || dut.m_awprot != 3 || dut.m_awuser != 0x0C) {
            std::fprintf(stderr, "FAIL: ACE5-Lite AW attr mismatch sid=%u dom=%u snoop=%u cache=0x%x prot=%u user=0x%x\n",
                         (unsigned)dut.m_awmmusid, (unsigned)dut.m_awdomain, (unsigned)dut.m_awsnoop,
                         (unsigned)dut.m_awcache, (unsigned)dut.m_awprot, (unsigned)dut.m_awuser);
            ace_attr_error = true;
        }
    }

    void check_ace_ar_attrs() {
        if (dut.m_armmusecsid != 0 || dut.m_armmusid != 14 ||
            dut.m_ardomain != 2 || dut.m_arsnoop != 0 ||
            dut.m_arcache != 0xF || dut.m_arprot != 3 || dut.m_aruser != 0x0C) {
            std::fprintf(stderr, "FAIL: ACE5-Lite AR attr mismatch sid=%u dom=%u snoop=%u cache=0x%x prot=%u user=0x%x\n",
                         (unsigned)dut.m_armmusid, (unsigned)dut.m_ardomain, (unsigned)dut.m_arsnoop,
                         (unsigned)dut.m_arcache, (unsigned)dut.m_arprot, (unsigned)dut.m_aruser);
            ace_attr_error = true;
        }
    }

    void tick() {
        // Prepare external RAM/BIOS and Holly VRAM before posedge clk.
        dut.ext_mem_rvalid = ext_read_pending ? 1 : 0;
        dut.ext_mem_rdata = ext_read_word;
        dut.ext_mem_r_last = 1;
        ext_read_pending = false;

        dut.win_readdatavalid = 0;
        dut.win_writeresponsevalid = win_wr_resp_pending ? 1 : 0;
        win_wr_resp_pending = false;
        if (win_rd_pending) {
            uint32_t voff = (win_rd_addr - kWinGrantBase) & (static_cast<uint32_t>(vram.size()) - 16u);
            for (int w = 0; w < 4; ++w) {
                dut.win_readdata[w] = load_u32(vram, voff + w * 4u);
            }
            dut.win_readdatavalid = 1;
            win_rd_pending = false;
        }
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

        const bool win_wr_hs = dut.win_write && !dut.win_waitrequest;
        const bool win_rd_hs = dut.win_read && !dut.win_waitrequest;
        const uint32_t win_addr_s = dut.win_address;
        const uint16_t win_be_s = static_cast<uint16_t>(dut.win_byteenable);
        uint32_t win_wdata_s[4];
        for (int w = 0; w < 4; ++w) win_wdata_s[w] = dut.win_writedata[w];

        if (dut.holly_frame_done) {
            ++holly_frame_done_count;
        }

        if (dut.pvr_accept) {
            ++pvr_accept_count;
            if (dut.pvr_last) ++pvr_accept_last_count;
        }

        // Sample ACE5-Lite handshakes right before posedge clk.
        const bool aw_hs = dut.m_awvalid && dut.m_awready;
        const uint32_t aw_addr_s = dut.m_awaddr;
        const bool w_hs = dut.m_wvalid && dut.m_wready;
        const bool w_last = dut.m_wlast != 0;
        uint32_t wdata_s[8];
        std::memcpy(wdata_s, dut.m_wdata.data(), 32u);
        const bool b_hs = dut.m_bvalid && dut.m_bready;
        const bool ar_hs = dut.m_arvalid && dut.m_arready;
        const uint32_t ar_addr_s = dut.m_araddr;
        const bool r_hs = dut.m_rvalid && dut.m_rready;

        dut.clk = 1;
        dut.eval();
        dut.clk = 0;

        if (win_wr_hs) {
            if (win_addr_s >= kWinGrantBase && win_addr_s + 16u <= kWinGrantBase + vram.size()) {
                uint32_t voff = win_addr_s - kWinGrantBase;
                for (int b = 0; b < 16; ++b) {
                    if (win_be_s & (1u << b)) {
                        vram[voff + b] = static_cast<uint8_t>((win_wdata_s[b / 4] >> ((b % 4) * 8)) & 0xFFu);
                    }
                }
                ++win_write_count;
            }
            win_wr_resp_pending = true;
        }
        if (win_rd_hs) {
            win_rd_pending = true;
            win_rd_addr = win_addr_s;
        }
        dut.eval();
        ++ticks;

        // Update ACE5-Lite responder post-edge.
        if (aw_hs) {
            check_ace_aw_attrs();
            assert(aw_addr_s >= kCoherentBase && aw_addr_s + 64u <= kCoherentBase + kCoherentBytes);
            aw_active = true;
            aw_addr = aw_addr_s;
            wr_beats = 0;
        }
        if (b_hs) {
            dut.m_bvalid = 0;
        }
        if (w_hs && aw_active) {
            assert(wr_beats < 2u);
            std::memcpy(&wr_line_buf[wr_beats * 8u], wdata_s, 32u);
            ++wr_beats;
            if (w_last) {
                assert(wr_beats == 2u);
                const uint32_t off = aw_addr - kCoherentBase;
                assert(off + 64u <= kCoherentBytes);
                // Commit the full 64-byte cache line atomically on w_last to
                // match Agilex 5 CCU/DSU L3 WriteUnique snoop atomicity.
                std::memcpy(arena_mem + off, wr_line_buf, 64u);
                dut.m_bvalid = 1;
                dut.m_bresp = 0;
                aw_active = false;
                ++ace_writes;
            }
        }
        if (ar_hs) {
            check_ace_ar_attrs();
            assert(ar_addr_s >= kCoherentBase && ar_addr_s + 64u <= kCoherentBase + kCoherentBytes);
            ar_active = true;
            ar_addr = ar_addr_s;
            rd_beats = 0;
            ++ace_reads;
        }
        if (r_hs && rd_beats == 2u) {
            dut.m_rvalid = 0;
            ar_active = false;
        } else if (ar_active && (!dut.m_rvalid || r_hs)) {
            const uint32_t off = (ar_addr - kCoherentBase) + rd_beats * 32u;
            assert(off + 32u <= kCoherentBytes);
            std::memcpy(dut.m_rdata.data(), arena_mem + off, 32u);
            dut.m_rvalid = 1;
            dut.m_rresp = 0;
            dut.m_rlast = (rd_beats == 1u) ? 1 : 0;
            ++rd_beats;
        }
    }

    // Coherent arena CSR read/write helpers.
    uint32_t csr_read(uint8_t off) {
        dut.avs_address = off;
        dut.avs_read = 1;
        dut.avs_write = 0;
        for (int i = 0; i < 8; ++i) {
            tick();
            dut.avs_read = 0;
            if (dut.avs_readdatavalid) return dut.avs_readdata;
        }
        return 0;
    }

    void csr_write(uint8_t off, uint32_t val) {
        dut.avs_address = off;
        dut.avs_write = 1;
        dut.avs_read = 0;
        dut.avs_byteenable = 0xFu;
        dut.avs_writedata = val;
        for (int i = 0; i < 8; ++i) {
            tick();
            dut.avs_write = 0;
            if (dut.avs_writeresponsevalid) break;
        }
    }

    void mmio_write(uint8_t word_off, uint32_t val) {
        dut.mmio_write = 1;
        dut.mmio_read = 0;
        dut.mmio_addr = word_off;
        dut.mmio_wdata = val;
        tick();
        dut.mmio_write = 0;
    }

    uint32_t mmio_read(uint8_t word_off) {
        dut.mmio_write = 0;
        dut.mmio_read = 1;
        dut.mmio_addr = word_off;
        tick();
        uint32_t val = dut.mmio_rdata;
        dut.mmio_read = 0;
        return val;
    }

    uint32_t wait_idle(uint32_t max_ticks = 8192u) {
        for (uint32_t i = 0; i < max_ticks; ++i) {
            uint32_t cst = mmio_read(REG_COH_STATUS);
            if (!(cst & (FES_SH4_COH_STATUS_DMA_BUSY | FES_SH4_COH_STATUS_SQ_PENDING))) {
                uint32_t st = mmio_read(REG_STATUS);
                if (!(st & FES_SH4_MMIO_STATUS_BUSY)) return st;
            }
        }
        ++bus_timeout_errors;
        std::fprintf(stderr, "FAIL: timeout waiting idle cst=0x%08x st=0x%08x tail=%u kick=%u\n",
                     mmio_read(REG_COH_STATUS), mmio_read(REG_STATUS),
                     mmio_read(REG_COH_SQ_TAIL), mmio_read(REG_COH_KICK));
        return mmio_read(REG_STATUS);
    }

    void wait_dma_idle(uint32_t max_ticks = 8192u) {
        for (uint32_t i = 0; i < max_ticks; ++i) {
            uint32_t cst = mmio_read(REG_COH_STATUS);
            if (!(cst & (FES_SH4_COH_STATUS_DMA_BUSY | FES_SH4_COH_STATUS_SQ_PENDING))) {
                // Allow fes_de25_coherent_arena_control's 2-FF db_toggle_sync CDC
                // synchronizer to update DOORBELL_COUNT before callers read CSRs.
                for (int j = 0; j < 4; ++j) tick();
                return;
            }
        }
        ++bus_timeout_errors;
    }

    void bus_write(uint32_t phys_addr, uint32_t val, uint32_t size) {
        uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                           (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                          FES_SH4_MMIO_CTRL_SIZE_L;
        wait_idle();
        mmio_write(REG_ADDR, phys_addr);
        mmio_write(REG_WDATA, val);
        mmio_write(REG_CTRL, FES_SH4_MMIO_CTRL_GO | FES_SH4_MMIO_CTRL_WRITE | sz_bits);
        wait_idle();
    }

    uint32_t bus_read(uint32_t phys_addr, uint32_t size) {
        uint32_t sz_bits = (size == 1u) ? FES_SH4_MMIO_CTRL_SIZE_B :
                           (size == 2u) ? FES_SH4_MMIO_CTRL_SIZE_W :
                                          FES_SH4_MMIO_CTRL_SIZE_L;
        wait_idle();
        mmio_write(REG_ADDR, phys_addr);
        mmio_write(REG_CTRL, FES_SH4_MMIO_CTRL_GO | sz_bits);
        wait_idle();
        return mmio_read(REG_RDATA);
    }
};

// Hook invoked by fes_coherent_wait_change32() in non-AArch64 Verilator co-sim.
extern "C" void fes_cosim_on_coherent_wait(void) {
    if (!g_rig) return;
    g_rig->tick();
    ++g_rig->wait_hook_ticks;
    if (g_rig->wait_hook_ticks > 2000u) {
        std::fprintf(stderr, "FAIL: fes_cosim_on_coherent_wait exceeded 2000 ticks\n");
        std::abort();
    }
}

static uint32_t cb_read(void *user, uint32_t phys_addr, uint32_t size) {
    return static_cast<CohRig *>(user)->bus_read(phys_addr, size);
}

static void cb_write(void *user, uint32_t phys_addr, uint32_t val, uint32_t size) {
    static_cast<CohRig *>(user)->bus_write(phys_addr, val, size);
}

// Autonomous coherent-L3 SQ kick: caller already pushed into coh->sq_ring.
static void cb_sq_flush(void *user, uint32_t dst_addr, const uint32_t words[8]) {
    (void)dst_addr;
    (void)words;
    CohRig *rig = static_cast<CohRig *>(user);
    rig->mmio_write(REG_COH_KICK, rig->coh()->sq_head);
}

static volatile uint32_t g_stop_flag = 0;

static void cb_sleep_wait(void *user) {
    CohRig *rig = static_cast<CohRig *>(user);
    rig->wait_hook_ticks = 0;
    uint32_t new_seq = fes_coherent_wait_change32(&rig->coh()->seq, rig->last_seen_seq, &g_stop_flag);
    rig->last_seen_seq = new_seq;
}

static void init_sh4(sh4_state_t *st, CohRig *rig) {
    sh4_reset(st);
    st->ram = rig->ram.data();
    st->ram_size = static_cast<uint32_t>(rig->ram.size());
    st->bios = rig->bios.data();
    st->bios_size = static_cast<uint32_t>(rig->bios.size());
    st->coherent = rig->coh();
    st->read_cb = cb_read;
    st->write_cb = cb_write;
    st->sq_flush_cb = cb_sq_flush;
    st->sleep_cb = cb_sleep_wait;
    st->bus_user = rig;
    sh4_set_sr(st, SH4_SR_MD);
}

static inline void emit_u16(std::vector<uint8_t> &ram, uint32_t off, uint16_t val) {
    ram[off] = static_cast<uint8_t>(val & 0xFFu);
    ram[off + 1u] = static_cast<uint8_t>((val >> 8) & 0xFFu);
}

static inline uint16_t op_pref(uint8_t rn) {
    return static_cast<uint16_t>(0x0083u | (rn << 8));
}

static bool test_arena_grant_and_doorbell(CohRig &rig) {
    std::puts("[1/4] Coherent arena CSR grant + FORCE_DOORBELL ACE5-Lite WriteUnique ...");
    uint32_t id = rig.csr_read(CSR_ID);
    if (id != kArenaID) {
        std::fprintf(stderr, "FAIL: arena CSR ID=0x%08x expected 0x%08x\n", id, kArenaID);
        return false;
    }
    rig.csr_write(CSR_GRANT_LO, kCoherentBase);
    rig.csr_write(CSR_GRANT_HI, 0u);
    rig.csr_write(CSR_GRANT_SPAN, kCoherentBytes);
    rig.csr_write(CSR_GENERATION_LO, 1u);
    rig.csr_write(0x20u, 0u); // GENERATION_HI
    rig.csr_write(CSR_COMMAND, 1u); // GRANT (requires core_hold == 1)
    for (int i = 0; i < 6; ++i) rig.tick();
    uint32_t ast = rig.csr_read(CSR_STATUS);
    if (!(ast & 1u)) {
        std::fprintf(stderr, "FAIL: arena STATUS=0x%08x missing GRANTED bit\n", ast);
        return false;
    }
    rig.dut.core_hold = 0;
    for (int i = 0; i < 4; ++i) rig.tick();

    // Zero cache-line 0 so we prove ACE5-Lite WriteUnique actually populates it.
    std::memset(rig.arena_mem, 0, 64u);
    rig.mmio_write(REG_COH_CTRL, FES_SH4_COH_CTRL_ENABLE | FES_SH4_COH_CTRL_FORCE_DOORBELL);
    rig.wait_dma_idle();

    const fes_sh4_coherent_t *c = rig.coh();
    uint32_t db_count = rig.csr_read(CSR_DOORBELL_COUNT);
    if (c->magic != FES_SH4_COHERENT_MAGIC || c->version != FES_SH4_COHERENT_VERSION ||
        c->seq != 1u || db_count != 1u) {
        std::fprintf(stderr, "FAIL: doorbell mismatch magic=0x%08x ver=%u seq=%u db_count=%u\n",
                     c->magic, c->version, c->seq, db_count);
        return false;
    }
    rig.last_seen_seq = c->seq;
    std::printf("  PASS: ID=0x%08x magic=SH4C ver=%u seq=%u DOORBELL_COUNT=%u\n",
                id, c->version, c->seq, db_count);
    return true;
}

static bool test_tmu0_autonomous_doorbell_wake(CohRig &rig) {
    std::puts("[2/4] SH7091 TMU0 -> autonomous ACE5-Lite doorbell wakes SH-4 SLEEP ...");
    sh4_state_t st;
    init_sh4(&st, &rig);
    st.vbr = 0x8C002000u;

    // Configure INTC + TMU0 (level 10, event 0x400).
    sh4_write16(&st, INTC_IPRA, 0xA000u);
    sh4_write32(&st, TMU_TCOR0, 8u);
    sh4_write32(&st, TMU_TCNT0, 8u);
    sh4_write16(&st, TMU_TCR0, 0x0020u); // UNIE=1
    sh4_write8(&st, TMU_TSTR, 0x01u);

    const uint32_t db_before = rig.csr_read(CSR_DOORBELL_COUNT);
    const uint32_t seq_before = rig.last_seen_seq;

    // Execute SH-4 SLEEP (0x001B). sleep_cb spins inside fes_coherent_wait_change32
    // advancing Verilator ticks until fes_sh4_sq_dma writes cache-line 0.
    emit_u16(rig.ram, 0x1000u, 0x001Bu);
    st.pc = 0x8C001000u;
    sh4_step_one(&st);

    // Allow b_hs + 2-FF db_toggle_sync CDC synchronizer to update DOORBELL_COUNT.
    for (int i = 0; i < 6; ++i) rig.tick();
    const fes_sh4_coherent_t *c = rig.coh();
    const uint32_t db_after = rig.csr_read(CSR_DOORBELL_COUNT);
    if (c->seq <= seq_before || db_after <= db_before ||
        c->holly_irq_level != 10u || c->holly_irq_event != 0x400u ||
        !(c->flags & FES_SH4_COH_FLAG_IRQ_VALID)) {
        std::fprintf(stderr, "FAIL: autonomous IRQ doorbell mismatch seq=%u->%u db=%u->%u lvl=%u evt=0x%x flags=0x%x\n",
                     seq_before, c->seq, db_before, db_after,
                     c->holly_irq_level, c->holly_irq_event, c->flags);
        return false;
    }

    // Sync pending IRQ directly from the coherent L3 mirror and verify vectoring.
    st.pending_irq_level = c->holly_irq_level;
    st.pending_irq_event = c->holly_irq_event;
    int took = sh4_try_take_irq(&st);
    rig.mmio_write(REG_IRQ_ACK, 1u);
    rig.tick();

    // Clear TMU0 and verify fes_sh4_sq_dma autonomously publishes cleared IRQ.
    sh4_write8(&st, TMU_TSTR, 0u);
    sh4_write16(&st, TMU_TCR0, 0u);
    for (int i = 0; i < 4; ++i) rig.tick();
    rig.wait_dma_idle();
    const uint32_t db_cleared = rig.csr_read(CSR_DOORBELL_COUNT);

    if (!took || st.pc != 0x8C002600u || (c->flags & FES_SH4_COH_FLAG_IRQ_VALID) ||
        db_cleared <= db_after) {
        std::fprintf(stderr, "FAIL: wake/clear mismatch took=%d pc=0x%08x flags=0x%x db_clr=%u (after=%u)\n",
                     took, st.pc, c->flags, db_cleared, db_after);
        return false;
    }
    rig.last_seen_seq = c->seq;
    std::printf("  PASS: Woke from SLEEP in %u ticks (lvl=10 evt=0x400 -> VBR+0x600), cleared seq=%u db=%u\n",
                rig.wait_hook_ticks, c->seq, db_cleared);
    return true;
}

static bool test_coherent_sq_ring_to_holly_ta(CohRig &rig) {
    std::puts("[3/4] Autonomous Tier-B coherent L3 SQ ring -> Holly TA + PVR_ID interlock ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    // Release Holly soft reset and initialize TA.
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

    // Configure QACR0/QACR1 for TA Polygon FIFO (0x1000_0000).
    sh4_write32(&st, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&st, SH4_MMIO_QACR1, 0x10u);

    const uint32_t packets[5][8] = {
        {0x80800000u, 0xC0000000u, 0x20000000u, 0x00000000u, 0u, 0u, 0u, 0u},
        {0xE0000000u, sh4_f32_to_u32(100.0f), sh4_f32_to_u32(100.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFFFF0000u, 0u},
        {0xE0000000u, sh4_f32_to_u32(200.0f), sh4_f32_to_u32(100.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFF00FF00u, 0u},
        {0xF0000000u, sh4_f32_to_u32(150.0f), sh4_f32_to_u32(200.0f), sh4_f32_to_u32(1.0f), 0u, 0u, 0xFF0000FFu, 0u},
        {0x00000000u, 0u, 0u, 0u, 0u, 0u, 0u, 0u},
    };

    const uint64_t before_accept = rig.pvr_accept_count;
    const uint64_t before_reads = rig.ace_reads;
    const uint64_t before_writes = rig.ace_writes;

    // Emit 5 SQ PREF bursts into coherent L3 ring, kicking fes_sh4_sq_dma autonomously.
    for (int i = 0; i < 5; ++i) {
        uint32_t sq_addr = SH4_SQ_BASE + static_cast<uint32_t>(i * 32);
        for (uint32_t w = 0; w < 8u; ++w) {
            sh4_write32(&st, sq_addr + w * 4u, packets[i][w]);
        }
        st.r[4] = sq_addr;
        emit_u16(rig.ram, 0x1800u, op_pref(4));
        st.pc = 0x8C001800u;
        sh4_step_one(&st);
    }

    // Immediate post-SQ MMIO read interlocks on DMA_BUSY/SQ_PENDING inside bus_read().
    uint32_t id_after_sq = sh4_read32(&st, PVR_ID);
    if (id_after_sq != 0x17FD11DBu) {
        std::fprintf(stderr, "FAIL: post-SQ PVR_ID mismatch 0x%08x\n", id_after_sq);
        return false;
    }

    // Allow Holly TA OPB init and posted SQ FIFO to drain completely.
    for (int i = 0; i < 4096; ++i) {
        rig.tick();
        if ((rig.pvr_accept_count - before_accept) >= 40u && i > 64) {
            for (int j = 0; j < 64; ++j) rig.tick();
            break;
        }
    }

    const uint64_t accepted = rig.pvr_accept_count - before_accept;
    const uint64_t sq_reads = rig.ace_reads - before_reads;
    const uint64_t sq_writes = rig.ace_writes - before_writes;
    const uint32_t tail = rig.coh()->sq_tail;
    const uint32_t drops = rig.coh()->sq_drops;

    if (accepted < 40u || sq_reads != 5u || sq_writes < 5u || tail != 5u || drops != 0u) {
        std::fprintf(stderr, "FAIL: SQ ring->TA mismatch pvr_accept=%llu ace_rd=%llu ace_wr=%llu tail=%u drops=%u win_wr=%llu\n",
                     (unsigned long long)accepted, (unsigned long long)sq_reads,
                     (unsigned long long)sq_writes, tail, drops,
                     (unsigned long long)rig.win_write_count);
        return false;
    }

    std::printf("  PASS: 5 ACE5-Lite ReadOnce -> Holly TA pvr_accept=%llu tail=%u drops=0 win_wr=%llu\n",
                (unsigned long long)accepted, tail, (unsigned long long)rig.win_write_count);
    return true;
}

static bool test_holly_startrender_to_vram_window(CohRig &rig) {
    std::puts("[5/5] Holly STARTRENDER -> ISP/TSP -> fes_holly_vram_window -> 8 MiB VRAM ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    const uint32_t fb_base     = 0x00200000u;
    const uint32_t region_base = 0x00040000u;
    const uint32_t opb_base    = 0x00040100u;
    const uint32_t isp_base    = 0x00040200u;
    std::memset(&rig.vram[fb_base], 0, 640u * 480u * 2u);
    std::memset(&rig.vram[region_base], 0, 0x1000u);

    auto put_vram = [&](uint32_t off, uint32_t val) {
        std::memcpy(&rig.vram[off], &val, 4u);
    };

    // 5-word Region Array entry for tile (0,0) (32x32 px), last_region=1, presort=1.
    put_vram(region_base + 0x00u, 0xA0000000u); // tile (0,0), last region, presort
    put_vram(region_base + 0x04u, opb_base);    // opaque OPB
    put_vram(region_base + 0x08u, 0x80000000u); // opaque modifier (empty)
    put_vram(region_base + 0x0Cu, 0x80000000u); // translucent (empty)
    put_vram(region_base + 0x10u, 0x80000000u); // translucent modifier (empty)

    // Opaque OPB: 1 triangle strip pointing to ISP block at isp_base, then EOL.
    put_vram(opb_base + 0x00u, 0x40200000u | (isp_base >> 2));
    put_vram(opb_base + 0x04u, 0xF0000000u);

    // Untextured opaque triangle covering tile (0,0) (0..31, 0..31), depth=ALWAYS.
    put_vram(isp_base + 0x00u, 0xC8800000u);
    put_vram(isp_base + 0x04u, 0x00000000u);
    put_vram(isp_base + 0x08u, 0x00000000u);
    put_vram(isp_base + 0x0Cu, sh4_f32_to_u32(0.0f));
    put_vram(isp_base + 0x10u, sh4_f32_to_u32(0.0f));
    put_vram(isp_base + 0x14u, sh4_f32_to_u32(1.0f));
    put_vram(isp_base + 0x18u, 0xFFFF0000u);
    put_vram(isp_base + 0x1Cu, sh4_f32_to_u32(31.0f));
    put_vram(isp_base + 0x20u, sh4_f32_to_u32(0.0f));
    put_vram(isp_base + 0x24u, sh4_f32_to_u32(1.0f));
    put_vram(isp_base + 0x28u, 0xFF00FF00u);
    put_vram(isp_base + 0x2Cu, sh4_f32_to_u32(0.0f));
    put_vram(isp_base + 0x30u, sh4_f32_to_u32(31.0f));
    put_vram(isp_base + 0x34u, sh4_f32_to_u32(1.0f));
    put_vram(isp_base + 0x38u, 0xFF0000FFu);

    // Configure Holly PVR render pipeline targeting 640x480 RGB565 at VRAM 0x0020_0000.
    sh4_write32(&st, PVR_PARAM_BASE, 0x00000000u);
    sh4_write32(&st, PVR_REGION_BASE, region_base);
    sh4_write32(&st, PVR_FB_W_CTRL, 0x00000001u);      // RGB565
    sh4_write32(&st, PVR_FB_W_LINESTR, 160u);          // 640 * 2 / 8
    sh4_write32(&st, PVR_FB_W_SOF1, fb_base);
    sh4_write32(&st, PVR_FB_X_CLIP, (639u << 16) | 0u);
    sh4_write32(&st, PVR_FB_Y_CLIP, (479u << 16) | 0u);
    sh4_write32(&st, PVR_ISP_BACKGND_D, sh4_f32_to_u32(0.0001f));
    sh4_write32(&st, PVR_ISP_BACKGND_T, 0x00000000u);

    const uint64_t rows0 = rig.dut.vram_row_count;
    const uint64_t done0 = rig.holly_frame_done_count;
    const uint64_t hits0 = rig.dut.vram_cache_hits;
    const uint64_t rd0 = rig.dut.vram_rd_count;

    sh4_write32(&st, PVR_STARTRENDER, 1u);

    // Run until holly_frame_done fires or generous cap reached.
    bool saw_done = false;
    for (int i = 0; i < 600000; ++i) {
        rig.tick();
        if (rig.holly_frame_done_count > done0) {
            saw_done = true;
            for (int j = 0; j < 256; ++j) rig.tick();
            break;
        }
    }

    // Count non-zero RGB565 pixels in tile (0,0) (0..31, 0..31).
    uint64_t nz_total = 0;
    uint64_t nz_tile = 0;
    for (uint32_t y = 0; y < 480u; ++y) {
        for (uint32_t x = 0; x < 640u; ++x) {
            uint16_t px = 0;
            std::memcpy(&px, &rig.vram[fb_base + (y * 640u + x) * 2u], 2u);
            if (px != 0u) {
                ++nz_total;
                if (x < 32u && y < 32u) ++nz_tile;
            }
        }
    }

    const uint64_t rows = rig.dut.vram_row_count - rows0;
    const uint64_t hits = rig.dut.vram_cache_hits - hits0;
    const uint64_t rds = rig.dut.vram_rd_count - rd0;
    if (!saw_done || rows == 0u || nz_tile == 0u) {
        std::fprintf(stderr, "FAIL: STARTRENDER mismatch done=%d rows=%llu rd=%llu hits=%llu nz_total=%llu nz_tile=%llu\n",
                     (int)saw_done, (unsigned long long)rows, (unsigned long long)rds,
                     (unsigned long long)hits, (unsigned long long)nz_total, (unsigned long long)nz_tile);
        return false;
    }
    std::printf("  PASS: done=1 rows=%llu rd=%llu cache_hits=%llu nz_total=%llu nz_tile=%llu\n",
                (unsigned long long)rows, (unsigned long long)rds, (unsigned long long)hits,
                (unsigned long long)nz_total, (unsigned long long)nz_tile);
    return true;
}

static bool test_appcore_lifecycle_and_counters(CohRig &rig) {
    std::puts("[4/4] fes_appcore_cosim.h lifecycle + final DMA/ACE5-Lite counters ...");
    uint32_t mmio_shadow[64];
    std::memset(mmio_shadow, 0, sizeof(mmio_shadow));
    mmio_shadow[FES_SH4_MMIO_CYCLE_LO / 4u] = rig.mmio_read(REG_CYCLE_LO);
    mmio_shadow[FES_SH4_MMIO_CYCLE_HI / 4u] = rig.mmio_read(REG_CYCLE_HI);
    mmio_shadow[FES_SH4_MMIO_COH_STATUS / 4u] = rig.mmio_read(REG_COH_STATUS);

    fes_cosim_session_t sess;
    static uint8_t scratch[4096];
    static uint8_t shared[4096];
    fes_cosim_init_session(&sess, _fes_appcore_exp_g_sh4_vt.vtable, FES_SLOT_PERF0, 200000000ull,
                           scratch, sizeof(scratch), shared, sizeof(shared),
                           rig.ram.data(), rig.ram.size(),
                           mmio_shadow, sizeof(mmio_shadow));
    fes_cosim_configure_coherent(&sess, rig.arena_mem, sizeof(rig.arena_mem));

    if (fes_cosim_start(&sess) != 0) {
        std::fprintf(stderr, "FAIL: fes_cosim_start failed\n");
        return false;
    }
    sess.stop_flag = 1u;
    sess.vtable->run(&sess.ctx);
    fes_cosim_stop(&sess);

    const uint32_t cst = rig.mmio_read(REG_COH_STATUS);
    const uint32_t tail = rig.mmio_read(REG_COH_SQ_TAIL);
    const uint32_t drained = cst >> 16;
    const bool fault = (cst & FES_SH4_COH_STATUS_FAULT) != 0u;

    if (tail != 5u || drained != 5u || fault || rig.ace_reads < 5u || rig.ace_writes < 7u) {
        std::fprintf(stderr, "FAIL: final counters tail=%u drained=%u fault=%d ace_rd=%llu ace_wr=%llu\n",
                     tail, drained, (int)fault,
                     (unsigned long long)rig.ace_reads, (unsigned long long)rig.ace_writes);
        return false;
    }
    std::printf("  PASS: COH_SQ_TAIL=%u SQ_DRAINED=%u fault=0 ace_reads=%llu ace_writes=%llu\n",
                tail, drained, (unsigned long long)rig.ace_reads, (unsigned long long)rig.ace_writes);
    return true;
}

static bool test_real_holly_ta_auto_bin_multitile(CohRig &rig) {
    std::puts("[6/6] Real Holly TA auto-binning 320x240 (10x8 tiles), 2 animated frames ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    const uint32_t fb_bases[2] = {0x00200000u, 0x00240000u};
    const uint32_t region_base = 0x00080000u;
    const uint32_t ol_base     = 0x00000000u;
    const uint32_t tiles_x     = 10u; // 320 / 32
    const uint32_t tiles_y     = 8u;  // 240 / 32
    const uint32_t opb_stride  = 32u; // TA_ALLOC_CTRL[1:0] == 1 -> 32B/block

    std::memset(&rig.vram[ol_base], 0, 0x100000u);
    std::memset(&rig.vram[fb_bases[0]], 0, 320u * 240u * 2u);
    std::memset(&rig.vram[fb_bases[1]], 0, 320u * 240u * 2u);

    auto put_vram = [&](uint32_t off, uint32_t val) {
        std::memcpy(&rig.vram[off], &val, 4u);
    };

    // Build static 80-tile Region Array pointing at TA_OL_BASE + tile * 32.
    for (uint32_t ty = 0; ty < tiles_y; ++ty) {
        for (uint32_t tx = 0; tx < tiles_x; ++tx) {
            uint32_t idx = ty * tiles_x + tx;
            uint32_t addr = region_base + idx * 20u;
            uint32_t last = (ty == tiles_y - 1u && tx == tiles_x - 1u) ? 0x80000000u : 0u;
            put_vram(addr + 0x00u, last | 0x20000000u | (ty << 8) | (tx << 2));
            put_vram(addr + 0x04u, ol_base + idx * opb_stride);
            put_vram(addr + 0x08u, 0x80000000u);
            put_vram(addr + 0x0Cu, 0x80000000u);
            put_vram(addr + 0x10u, 0x80000000u);
        }
    }

    sh4_write32(&st, PVR_SOFTRESET, 0u);
    for (int i = 0; i < 8; ++i) rig.tick();
    sh4_write32(&st, PVR_TA_OL_BASE, ol_base);
    sh4_write32(&st, PVR_TA_ISP_BASE, 0x00100000u);
    sh4_write32(&st, PVR_TA_OL_LIMIT, 0x0007FFFFu);
    sh4_write32(&st, PVR_TA_ISP_LIMIT, 0x001FFFFFu);
    sh4_write32(&st, PVR_TA_TILE_CLIP, ((tiles_y - 1u) << 16) | (tiles_x - 1u));
    sh4_write32(&st, PVR_TA_ALLOC_CTRL, 0x00000001u); // 32B ascending opaque OPBs
    sh4_write32(&st, PVR_TA_NEXT_OPB_I, 0x00001000u); // past 80 * 32B heads
    sh4_write32(&st, PVR_PARAM_BASE, 0x00100000u);
    sh4_write32(&st, PVR_REGION_BASE, region_base);
    sh4_write32(&st, PVR_FB_W_CTRL, 0x00000001u); // RGB565
    sh4_write32(&st, PVR_FB_W_LINESTR, 80u);      // 320 * 2 / 8
    sh4_write32(&st, PVR_FB_X_CLIP, (319u << 16) | 0u);
    sh4_write32(&st, PVR_FB_Y_CLIP, (239u << 16) | 0u);
    sh4_write32(&st, PVR_ISP_BACKGND_D, sh4_f32_to_u32(0.0001f));
    sh4_write32(&st, PVR_ISP_BACKGND_T, 0x00000000u);
    sh4_write32(&st, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&st, SH4_MMIO_QACR1, 0x10u);

    auto emit_sq = [&](const uint32_t pkt[8], uint32_t slot) {
        uint32_t sq_addr = SH4_SQ_BASE + ((slot & 1u) * 32u);
        for (uint32_t w = 0; w < 8u; ++w) {
            sh4_write32(&st, sq_addr + w * 4u, pkt[w]);
        }
        st.r[4] = sq_addr;
        emit_u16(rig.ram, 0x1800u, op_pref(4));
        st.pc = 0x8C001800u;
        sh4_step_one(&st);
    };

    auto emit_quad = [&](float x0, float y0, float x1, float y1, float z, uint32_t c0, uint32_t c1, uint32_t &slot) {
        const uint32_t v0[8] = {0xE0000000u, sh4_f32_to_u32(x0), sh4_f32_to_u32(y0), sh4_f32_to_u32(z), 0u, 0u, c0, 0u};
        const uint32_t v1[8] = {0xE0000000u, sh4_f32_to_u32(x1), sh4_f32_to_u32(y0), sh4_f32_to_u32(z), 0u, 0u, c0, 0u};
        const uint32_t v2[8] = {0xE0000000u, sh4_f32_to_u32(x0), sh4_f32_to_u32(y1), sh4_f32_to_u32(z), 0u, 0u, c1, 0u};
        const uint32_t v3[8] = {0xF0000000u, sh4_f32_to_u32(x1), sh4_f32_to_u32(y1), sh4_f32_to_u32(z), 0u, 0u, c1, 0u};
        emit_sq(v0, slot++);
        emit_sq(v1, slot++);
        emit_sq(v2, slot++);
        emit_sq(v3, slot++);
    };

    uint64_t nz_frames[2] = {0, 0};
    uint32_t csum_frames[2] = {0, 0};
    uint32_t tiles_hit[2] = {0, 0};
    uint64_t rows_frames[2] = {0, 0};

    for (uint32_t f = 0; f < 2u; ++f) {
        sh4_write32(&st, PVR_TA_LIST_INIT, 0x80000000u);
        // Wait for OPB head initialization writes to settle before streaming polygons.
        for (int i = 0; i < 6000; ++i) rig.tick();

        uint32_t slot = 0;
        const uint64_t pvr_acc0 = rig.pvr_accept_count;
        const uint64_t win_wr0  = rig.win_write_count;
        const uint32_t hdr[8] = {0x80840002u, 0xC0000000u, 0x20000000u, 0u, 0u, 0u, 0u, 0u};
        emit_sq(hdr, slot++);
        // Brick spanning multiple tiles (x: 16..112, y: 16..48)
        emit_quad(16.0f, 16.0f, 112.0f, 48.0f, 1.0f, 0xFFFF3030u, 0xFFFF9020u, slot);
        // Moving ball spanning different tiles between frame 0 and frame 1
        float bx = (f == 0u) ? 40.0f : 140.0f;
        float by = (f == 0u) ? 100.0f : 140.0f;
        emit_quad(bx, by, bx + 20.0f, by + 20.0f, 2.0f, 0xFFFFFFFFu, 0xFF00E0FFu, slot);
        // Paddle at bottom (y: 204..216)
        float px = (f == 0u) ? 110.0f : 150.0f;
        emit_quad(px, 204.0f, px + 64.0f, 216.0f, 2.0f, 0xFF00FF80u, 0xFF0080FFu, slot);
        const uint32_t eol[8] = {0u, 0u, 0u, 0u, 0u, 0u, 0u, 0u};
        emit_sq(eol, slot++);

        // Interlock on SQ drain and let Holly binner finish writing OPB/ISP to VRAM.
        (void)sh4_read32(&st, PVR_ID);
        for (int i = 0; i < 40000; ++i) rig.tick();
        const uint64_t pvr_acc = rig.pvr_accept_count - pvr_acc0;
        const uint64_t win_wr  = rig.win_write_count - win_wr0;

        const uint64_t done0 = rig.holly_frame_done_count;
        const uint64_t rows0 = rig.dut.vram_row_count;
        const uint64_t rds0  = rig.dut.vram_rd_count;
        const uint64_t hits0 = rig.dut.vram_cache_hits;
        sh4_write32(&st, PVR_FB_W_SOF1, fb_bases[f]);
        sh4_write32(&st, PVR_STARTRENDER, 1u);

        bool saw_done = false;
        for (int i = 0; i < 1200000; ++i) {
            rig.tick();
            if (rig.holly_frame_done_count > done0) {
                saw_done = true;
                for (int j = 0; j < 256; ++j) rig.tick();
                break;
            }
        }
        rows_frames[f] = rig.dut.vram_row_count - rows0;
        if (!saw_done) {
            std::fprintf(stderr, "FAIL: frame %u STARTRENDER timeout (rows=%llu fault=%u)\n",
                         f, (unsigned long long)rows_frames[f], (unsigned)rig.dut.holly_scene_fault);
            return false;
        }
        uint32_t hit_mask = 0;
        uint32_t csum = 2166136261u;
        uint16_t px_brick = 0, px_ball = 0, px_pad = 0;
        std::memcpy(&px_brick, &rig.vram[fb_bases[f] + (24u * 320u + 40u) * 2u], 2u);
        std::memcpy(&px_ball,  &rig.vram[fb_bases[f] + ((f == 0u ? 108u : 148u) * 320u + (f == 0u ? 48u : 148u)) * 2u], 2u);
        std::memcpy(&px_pad,   &rig.vram[fb_bases[f] + (210u * 320u + (f == 0u ? 130u : 170u)) * 2u], 2u);
        for (uint32_t y = 0; y < 240u; ++y) {
            for (uint32_t x = 0; x < 320u; ++x) {
                uint16_t pxv = 0;
                std::memcpy(&pxv, &rig.vram[fb_bases[f] + (y * 320u + x) * 2u], 2u);
                if (pxv != 0u) {
                    ++nz_frames[f];
                    uint32_t tid = (y / 32u) * 10u + (x / 32u);
                    if (tid < 32u) hit_mask |= (1u << tid);
                    else ++tiles_hit[f]; // count above 32 just to ensure multi-row
                }
                csum = (csum ^ pxv) * 16777619u;
            }
        }
        csum_frames[f] = csum;
        tiles_hit[f] = static_cast<uint32_t>(__builtin_popcount(hit_mask)) + (tiles_hit[f] ? 1u : 0u);
        std::printf("  frame %u: rows=%llu rd=%llu hits=%llu nz=%llu tiles_hit>=%u csum=0x%08x px=[b:%04x,o:%04x,p:%04x] pvr_acc=%llu win_wr=%llu sq_tail=%u\n",
                    f, (unsigned long long)rows_frames[f],
                    (unsigned long long)(rig.dut.vram_rd_count - rds0),
                    (unsigned long long)(rig.dut.vram_cache_hits - hits0),
                    (unsigned long long)nz_frames[f], tiles_hit[f], csum_frames[f],
                    px_brick, px_ball, px_pad,
                    (unsigned long long)pvr_acc, (unsigned long long)win_wr, rig.coh()->sq_tail);
    }

    if (nz_frames[0] < 1000u || nz_frames[1] < 1000u || tiles_hit[0] < 4u ||
        csum_frames[0] == csum_frames[1]) {
        std::fprintf(stderr, "FAIL: auto-bin multi-tile check failed nz=(%llu,%llu) tiles=(%u,%u) csum=(0x%08x,0x%08x)\n",
                     (unsigned long long)nz_frames[0], (unsigned long long)nz_frames[1],
                     tiles_hit[0], tiles_hit[1], csum_frames[0], csum_frames[1]);
        return false;
    }
    std::printf("  PASS: Real Holly TA auto-binned & rendered 2 animated 320x240 frames!\n");
    return true;
}

static bool test_holly_textured_translucent_and_display_regs(CohRig &rig) {
    std::puts("[7/7] Holly 64-bit interleaved texture + translucent OPB + display regs + Holly IRQ ...");
    sh4_state_t st;
    init_sh4(&st, &rig);

    const uint32_t fb_base     = 0x00200000u;
    const uint32_t region_base = 0x00080000u;
    const uint32_t ol_base     = 0x00000000u;
    const uint32_t isp_base    = 0x00100000u;
    const uint32_t tex0_off    = 0x00180000u; // 32x32 RGB565
    const uint32_t tex1_off    = 0x00181000u; // 32x32 ARGB4444

    auto put_vram = [&](uint32_t off, uint32_t val) {
        std::memcpy(&rig.vram[off], &val, 4u);
    };
    auto put_vram_il64 = [&](uint32_t off, uint32_t val) {
        // 64-bit interleaved VRAM bank translation matching fes_holly_vram_window.sv.
        uint32_t boff = ((off & 4u) ? 0x00400000u : 0u) + ((off >> 3) << 2);
        std::memcpy(&rig.vram[boff], &val, 4u);
    };

    std::memset(&rig.vram[ol_base], 0, 0x1000u);
    std::memset(&rig.vram[fb_base], 0, 320u * 240u * 2u);

    // Upload 32x32 RGB565 checkerboard (bright blue 0x001F / yellow 0xFFE0).
    for (uint32_t y = 0; y < 32u; ++y) {
        for (uint32_t x = 0; x < 32u; x += 2u) {
            uint16_t c0 = ((x / 8u) ^ (y / 8u)) & 1u ? 0xFFE0u : 0x001Fu;
            uint16_t c1 = (((x + 1u) / 8u) ^ (y / 8u)) & 1u ? 0xFFE0u : 0x001Fu;
            uint32_t off = tex0_off + (y * 32u + x) * 2u;
            put_vram_il64(off, (uint32_t)c0 | ((uint32_t)c1 << 16));
        }
    }
    // Upload 32x32 ARGB4444 semi-transparent red (0x8F00, ~53% alpha).
    for (uint32_t i = 0; i < 512u; ++i) {
        put_vram_il64(tex1_off + i * 4u, 0x8F008F00u);
    }

    // Build 10x8 region array with BOTH opaque (list 0) and translucent (list 2) OPBs.
    // Real Holly binner (fes_holly_bin.sv) groups initial OPB heads contiguously by list.
    const uint32_t tr_ol_base = ol_base + (10u * 8u * 32u);
    for (uint32_t ty = 0; ty < 8u; ++ty) {
        for (uint32_t tx = 0; tx < 10u; ++tx) {
            uint32_t idx = ty * 10u + tx;
            uint32_t addr = region_base + idx * 20u;
            uint32_t last = (ty == 7u && tx == 9u) ? 0x80000000u : 0u;
            put_vram(addr + 0x00u, last | 0x20000000u | (ty << 8) | (tx << 2));
            put_vram(addr + 0x04u, ol_base + idx * 32u);
            put_vram(addr + 0x08u, 0x80000000u);
            put_vram(addr + 0x0Cu, tr_ol_base + idx * 32u);
            put_vram(addr + 0x10u, 0x80000000u);
        }
    }

    // Trigger direct_flush (texture cache invalidate) through fes_sh4_bridge.
    uint32_t v0 = rig.bus_read(0xA4000000u, 4u);
    rig.bus_write(0xA4000000u, v0, 4u);

    sh4_write32(&st, PVR_SOFTRESET, 0u);
    for (int i = 0; i < 8; ++i) rig.tick();
    sh4_write32(&st, PVR_TA_OL_BASE, ol_base);
    sh4_write32(&st, PVR_TA_ISP_BASE, isp_base);
    sh4_write32(&st, PVR_TA_OL_LIMIT, 0x0007FFFFu);
    sh4_write32(&st, PVR_TA_ISP_LIMIT, 0x0017FFFFu);
    sh4_write32(&st, PVR_TA_TILE_CLIP, (7u << 16) | 9u);
    sh4_write32(&st, PVR_TA_ALLOC_CTRL, 0x00000101u); // Opaque + Translucent 32B OPBs
    sh4_write32(&st, PVR_TA_NEXT_OPB_I, 0x00002000u);
    sh4_write32(&st, PVR_PARAM_BASE, isp_base);
    sh4_write32(&st, PVR_REGION_BASE, region_base);
    sh4_write32(&st, PVR_FB_W_CTRL, 0x00000001u);
    sh4_write32(&st, PVR_FB_W_LINESTR, 80u);
    sh4_write32(&st, PVR_FB_X_CLIP, (319u << 16) | 0u);
    sh4_write32(&st, PVR_FB_Y_CLIP, (239u << 16) | 0u);
    sh4_write32(&st, PVR_ISP_BACKGND_D, sh4_f32_to_u32(0.0001f));
    sh4_write32(&st, PVR_ISP_BACKGND_T, 0u);
    sh4_write32(&st, SH4_MMIO_QACR0, 0x10u);
    sh4_write32(&st, SH4_MMIO_QACR1, 0x10u);
    sh4_write32(&st, PVR_TA_LIST_INIT, 0x80000000u);
    for (int i = 0; i < 12000; ++i) rig.tick();

    auto emit_sq = [&](const uint32_t pkt[8], uint32_t slot) {
        uint32_t sq_addr = SH4_SQ_BASE + ((slot & 1u) * 32u);
        for (uint32_t w = 0; w < 8u; ++w) sh4_write32(&st, sq_addr + w * 4u, pkt[w]);
        st.r[4] = sq_addr;
        emit_u16(rig.ram, 0x1800u, op_pref(4));
        st.pc = 0x8C001800u;
        sh4_step_one(&st);
    };

    uint32_t slot = 0u;
    const uint32_t tcw0 = 0x0C000000u | (tex0_off >> 3);
    const uint32_t tcw1 = 0x14000000u | (tex1_off >> 3);
    const uint32_t op_hdr[8] = {0x8084000Au, 0xC0000000u, 0x20800012u, tcw0, 0u, 0u, 0u, 0u};
    const uint32_t op_v0[8]  = {0xE0000000u, sh4_f32_to_u32(16.0f), sh4_f32_to_u32(16.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(0.0f), sh4_f32_to_u32(0.0f), 0xFFFFFFFFu, 0u};
    const uint32_t op_v1[8]  = {0xE0000000u, sh4_f32_to_u32(80.0f), sh4_f32_to_u32(16.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(0.0f), 0xFFFFFFFFu, 0u};
    const uint32_t op_v2[8]  = {0xE0000000u, sh4_f32_to_u32(16.0f), sh4_f32_to_u32(80.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(0.0f), sh4_f32_to_u32(1.0f), 0xFFFFFFFFu, 0u};
    const uint32_t op_v3[8]  = {0xF0000000u, sh4_f32_to_u32(80.0f), sh4_f32_to_u32(80.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(1.0f), 0xFFFFFFFFu, 0u};
    const uint32_t eol[8]    = {0u, 0u, 0u, 0u, 0u, 0u, 0u, 0u};
    emit_sq(op_hdr, slot++); emit_sq(op_v0, slot++); emit_sq(op_v1, slot++);
    emit_sq(op_v2, slot++);  emit_sq(op_v3, slot++); emit_sq(eol, slot++);

    const uint32_t tr_hdr[8] = {0x8284000Au, 0xC0000000u, 0x94800012u, tcw1, 0u, 0u, 0u, 0u};
    const uint32_t tr_v0[8]  = {0xE0000000u, sh4_f32_to_u32(48.0f), sh4_f32_to_u32(48.0f), sh4_f32_to_u32(2.0f), sh4_f32_to_u32(0.0f), sh4_f32_to_u32(0.0f), 0xFFFFFFFFu, 0u};
    const uint32_t tr_v1[8]  = {0xE0000000u, sh4_f32_to_u32(96.0f), sh4_f32_to_u32(48.0f), sh4_f32_to_u32(2.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(0.0f), 0xFFFFFFFFu, 0u};
    const uint32_t tr_v2[8]  = {0xE0000000u, sh4_f32_to_u32(48.0f), sh4_f32_to_u32(96.0f), sh4_f32_to_u32(2.0f), sh4_f32_to_u32(0.0f), sh4_f32_to_u32(1.0f), 0xFFFFFFFFu, 0u};
    const uint32_t tr_v3[8]  = {0xF0000000u, sh4_f32_to_u32(96.0f), sh4_f32_to_u32(96.0f), sh4_f32_to_u32(2.0f), sh4_f32_to_u32(1.0f), sh4_f32_to_u32(1.0f), 0xFFFFFFFFu, 0u};
    emit_sq(tr_hdr, slot++); emit_sq(tr_v0, slot++); emit_sq(tr_v1, slot++);
    emit_sq(tr_v2, slot++);  emit_sq(tr_v3, slot++); emit_sq(eol, slot++);

    (void)sh4_read32(&st, PVR_ID);
    for (int i = 0; i < 40000; ++i) rig.tick();

    const uint64_t rds0  = rig.dut.vram_rd_count;
    const uint64_t done0 = rig.holly_frame_done_count;
    sh4_write32(&st, PVR_FB_W_SOF1, fb_base);
    sh4_write32(&st, PVR_STARTRENDER, 1u);

    bool saw_done = false;
    for (int i = 0; i < 1200000; ++i) {
        rig.tick();
        if (rig.holly_frame_done_count > done0) {
            saw_done = true;
            for (int j = 0; j < 256; ++j) rig.tick();
            break;
        }
    }
    if (!saw_done || rig.dut.holly_scene_fault) {
        std::fprintf(stderr, "FAIL: [7/7] STARTRENDER saw_done=%d fault=%u\n",
                     (int)saw_done, (unsigned)rig.dut.holly_scene_fault);
        return false;
    }

    uint16_t px_op_a = 0, px_op_b = 0, px_blend = 0;
    std::memcpy(&px_op_a,  &rig.vram[fb_base + (20u * 320u + 20u) * 2u], 2u);
    std::memcpy(&px_op_b,  &rig.vram[fb_base + (20u * 320u + 36u) * 2u], 2u);
    std::memcpy(&px_blend, &rig.vram[fb_base + (56u * 320u + 56u) * 2u], 2u);
    const uint64_t rds = rig.dut.vram_rd_count - rds0;
    std::printf("  tex_rds=%llu px_op=(0x%04x,0x%04x) px_blend=0x%04x\n",
                (unsigned long long)rds, px_op_a, px_op_b, px_blend);
    if (rds == 0u || px_op_a == 0u || px_op_b == 0u || px_op_a == px_op_b ||
        px_blend == 0u || px_blend == px_op_a || px_blend == px_op_b) {
        std::fprintf(stderr, "FAIL: [7/7] textured/translucent pixels unexpected\n");
        return false;
    }

    // Verify display registers 0x78..0x80 via Holly PVR display block.
    sh4_write32(&st, 0xA05F8044u, 0x00800005u);
    sh4_write32(&st, 0xA05F805Cu, (1u << 20) | (479u << 10) | 319u);
    sh4_write32(&st, 0xA05F8050u, fb_base);
    sh4_write32(&st, 0xA05F80D0u, 0u);
    for (int i = 0; i < 16; ++i) rig.tick();
    if (rig.dut.pvr_fb_read_address != fb_base ||
        rig.dut.pvr_fb_read_control != 0x00800005u ||
        rig.dut.pvr_fb_read_size != ((1u << 20) | (479u << 10) | 319u)) {
        std::fprintf(stderr, "FAIL: [7/7] display regs addr=0x%x ctrl=0x%x size=0x%x\n",
                     (unsigned)rig.dut.pvr_fb_read_address,
                     (unsigned)rig.dut.pvr_fb_read_control,
                     (unsigned)rig.dut.pvr_fb_read_size);
        return false;
    }

    // Verify holly_normal_event bit 12 (Maple DMA) latches ASIC_ISTNRM and triggers doorbell.
    sh4_write32(&st, 0xA05F6930u, 1u << 12);
    const uint32_t seq0 = rig.coh()->seq;
    rig.dut.holly_normal_event = 1u << 12;
    rig.tick();
    rig.dut.holly_normal_event = 0u;
    for (int i = 0; i < 64; ++i) rig.tick();
    const uint32_t istnrm = sh4_read32(&st, 0xA05F6900u);
    rig.wait_dma_idle();
    const uint32_t seq1 = rig.coh()->seq;
    if ((istnrm & (1u << 12)) == 0u || seq1 == seq0) {
        std::fprintf(stderr, "FAIL: [7/7] holly_normal_event istnrm=0x%08x seq=%u->%u\n",
                     istnrm, seq0, seq1);
        return false;
    }
    std::printf("  PASS: textured+translucent blend, 640x480 disp regs, and Maple IRQ doorbell OK!\n");
    return true;
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    CohRig rig;

    bool ok = true;
    ok = test_arena_grant_and_doorbell(rig) && ok;
    ok = test_tmu0_autonomous_doorbell_wake(rig) && ok;
    ok = test_coherent_sq_ring_to_holly_ta(rig) && ok;
    ok = test_appcore_lifecycle_and_counters(rig) && ok;
    ok = test_holly_startrender_to_vram_window(rig) && ok;
    ok = test_real_holly_ta_auto_bin_multitile(rig) && ok;
    ok = test_holly_textured_translucent_and_display_regs(rig) && ok;

    // [8/8] Option 1: Palette RAM, Fog Table, VA0 GPIO tie, and ISTEXT level-6 doorbell assert/deassert.
    const bool ok8 = [&]() {
        std::printf("[8/8] Palette/Fog on-chip RAM, VA0 GPIO A0/A1 tie, and ISTEXT doorbell...\n");
        sh4_state_t st;
        std::memset(&st, 0, sizeof(st));
        st.ram = rig.ram.data();
        st.ram_size = SH4_RAM_SIZE;
        st.read_cb = [](void *u, uint32_t a, uint32_t s) { return static_cast<CohRig *>(u)->bus_read(a, s); };
        st.write_cb = [](void *u, uint32_t a, uint32_t v, uint32_t s) { static_cast<CohRig *>(u)->bus_write(a, v, s); };
        st.bus_user = &rig;
        sh4_reset(&st);

        // Save VRAM sentinel at offsets 0x005F9000 / 0x005F8200 equivalents (linear 0x000000 / 0x001000).
        const uint32_t sentinel_vram_addr = 0x05000000u;
        const uint32_t sentinel_val = 0xCAFE1234u;
        rig.bus_write(0xA5000000u, sentinel_val, 4u);
        rig.bus_write(0xA05F9000u, 0x11223344u, 4u);
        rig.bus_write(0xA05F9FFCu, 0x55667788u, 4u);
        rig.bus_write(0xA05F8200u, 0x0000ABCDu, 4u);
        rig.bus_write(0xA05F83FCu, 0x00005678u, 4u);
        const uint32_t pal0 = rig.bus_read(0xA05F9000u, 4u);
        rig.bus_write(0xA05F9001u, 0xEEu, 1u);
        rig.bus_write(0xA05F9002u, 0xABCDu, 2u);
        const uint32_t pal0_masked = rig.bus_read(0xA05F9000u, 4u);
        const uint32_t palN = rig.bus_read(0xA05F9FFCu, 4u);
        const uint32_t fog0 = rig.bus_read(0xA05F8200u, 4u);
        const uint32_t fogN = rig.bus_read(0xA05F83FCu, 4u);
        const uint32_t vram_check = rig.bus_read(0xA5000000u, 4u);
        (void)sentinel_vram_addr;
        if (pal0 != 0x11223344u || pal0_masked != 0xABCDEE44u || palN != 0x55667788u ||
            (fog0 & 0xFFFFu) != 0xABCDu || (fogN & 0xFFFFu) != 0x5678u ||
            vram_check != sentinel_val) {
            std::fprintf(stderr, "FAIL: [8/8] pal=(%x,%x,%x) fog=(%x,%x) vram=%x\n",
                         pal0, pal0_masked, palN, fog0, fogN, vram_check);
            return false;
        }

        // VA0 GPIO A0/A1 tie: enable BCR2.PORTEN, then driving A0 output low pulls A1 low.
        rig.bus_write(0xFF800004u, 0x0001u, 2u);     // BCR2.PORTEN = 1
        rig.bus_write(0xFF80002Cu, 0x000A03FBu, 4u); // A0 out, A1 in+pullup
        rig.bus_write(0xFF800030u, 0x0000FFFEu, 2u); // A0 low
        for (int i = 0; i < 8; ++i) rig.tick();
        const uint32_t gpio_low = rig.bus_read(0xFF800030u, 2u);
        rig.bus_write(0xFF800030u, 0x0000FFFFu, 2u); // release A0
        for (int i = 0; i < 8; ++i) rig.tick();
        const uint32_t gpio_high = rig.bus_read(0xFF800030u, 2u);
        if ((gpio_low & 3u) != 0u || (gpio_high & 3u) != 3u) {
            std::fprintf(stderr, "FAIL: [8/8] VA0 GPIO low=0x%x high=0x%x\n", gpio_low, gpio_high);
            return false;
        }

        // ISTEXT external level-6 doorbell assert and clean deassert.
        rig.bus_write(0xA05F6930u, 0u, 4u); // clear IML6NRM
        rig.bus_write(0xA05F6934u, 1u, 4u); // enable IML6EXT bit 0 (GD-ROM)
        const uint32_t s0 = rig.coh()->seq;
        rig.dut.holly_external_level = 1u;
        for (int i = 0; i < 64; ++i) rig.tick();
        rig.wait_dma_idle();
        const uint32_t istext = rig.bus_read(0xA05F6904u, 4u);
        const uint32_t lvl_hi = rig.coh()->holly_irq_level;
        const uint32_t ev_hi  = rig.coh()->holly_irq_event;
        const uint32_t s1 = rig.coh()->seq;
        rig.dut.holly_external_level = 0u;
        for (int i = 0; i < 64; ++i) rig.tick();
        rig.wait_dma_idle();
        const uint32_t lvl_lo = rig.coh()->holly_irq_level;
        const uint32_t s2 = rig.coh()->seq;
        if ((istext & 1u) == 0u || lvl_hi != 6u || ev_hi != 0x320u || s1 == s0 || lvl_lo != 0u || s2 == s1) {
            std::fprintf(stderr, "FAIL: [8/8] ISTEXT=%x lvl=%u->%u ev=0x%x seq=%u->%u->%u\n",
                         istext, lvl_hi, lvl_lo, ev_hi, s0, s1, s2);
            return false;
        }
        std::printf("  PASS: Palette/Fog on-chip RAM, VA0 GPIO tie, ISTEXT doorbell assert/deassert OK!\n");
        return true;
    }();
    ok = ok8 && ok;

    if (rig.ace_attr_error || rig.bus_timeout_errors != 0u || rig.dut.holly_scene_fault) {
        std::fprintf(stderr, "FAIL: ace_attr_error=%d timeouts=%llu holly_fault=%u\n",
                     (int)rig.ace_attr_error, (unsigned long long)rig.bus_timeout_errors,
                     (unsigned)rig.dut.holly_scene_fault);
        ok = false;
    }

    if (ok) {
        std::printf("ALL 8/8 HYBRID DREAMCAST COHERENT ACE5-LITE HOLLY + VRAM WINDOW CO-SIM TESTS PASSED (ticks=%llu)\n",
                    (unsigned long long)rig.ticks);
        return 0;
    }
    return 1;
}
