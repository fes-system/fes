// SPDX-License-Identifier: GPL-3.0-or-later
//
// Standalone Verilator unit bench for fes_de25_coherent_arena (ADR 0020 Phase 4).
// Verifies:
//   - ID/version CSRs ("D2CA" 0x44324341, 0x00010000)
//   - Grant validation: power-of-two 256 KiB..2 MiB, natural alignment, base_hi==0,
//     nonzero generation, 4 GiB wrap rejection, held+drained enforcement
//   - ACE5-Lite signals: ReadOnce (arsnoop=0, OSH=2, arcache=0xf, arprot=011, aruser=0x0c),
//     WriteUnique (awsnoop=0, OSH=2, awcache=0xf, awprot=011, awuser=0x0c), SMMU SID 14 NS
//   - Hardware DMA guard: FaultNoGrant, FaultOutside (offset+64 > span & unaligned),
//     zero ACE5-Lite transactions emitted on fault, FaultResponse on SLVERR
//   - Doorbell count increment and CommandClear recovery
//
#include "Vfes_de25_coherent_arena.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>

namespace {

constexpr uint32_t kId       = 0x44324341u;
constexpr uint32_t kVersion  = 0x00010000u;
constexpr uint32_t kSpan256K = 0x00040000u;
constexpr uint32_t kSpan512K = 0x00080000u;
constexpr uint32_t kSpan1M   = 0x00100000u;
constexpr uint32_t kSpan2M   = 0x00200000u;
constexpr uint32_t kBase     = 0x84000000u;

constexpr uint8_t kRegId       = 0x00;
constexpr uint8_t kRegVersion  = 0x04;
constexpr uint8_t kRegStatus   = 0x08;
constexpr uint8_t kRegCmd      = 0x0c;
constexpr uint8_t kRegGrantLo  = 0x10;
constexpr uint8_t kRegGrantHi  = 0x14;
constexpr uint8_t kRegSpan     = 0x18;
constexpr uint8_t kRegGenLo    = 0x1c;
constexpr uint8_t kRegGenHi    = 0x20;
constexpr uint8_t kRegFault    = 0x24;
constexpr uint8_t kRegDoorbell = 0x28;

constexpr uint32_t kStGranted = 1u;
constexpr uint32_t kStDrained = 2u;
constexpr uint32_t kStHeld    = 4u;
constexpr uint32_t kStFault   = 8u;

constexpr uint32_t kFltNoGrant  = 0x100u;
constexpr uint32_t kFltOutside  = 0x200u;
constexpr uint32_t kFltCommand  = 0x400u;
constexpr uint32_t kFltResponse = 0x800u;

void tick(Vfes_de25_coherent_arena* top) {
    top->clk_sys = 0;
    top->core_clk = 0;
    top->eval();
    top->clk_sys = 1;
    top->core_clk = 1;
    top->eval();
}

void ticks(Vfes_de25_coherent_arena* top, int n) {
    for (int i = 0; i < n; ++i) tick(top);
}

uint32_t csr_read(Vfes_de25_coherent_arena* top, uint8_t off) {
    top->avs_address = off;
    top->avs_read = 1;
    top->avs_write = 0;
    tick(top);
    top->avs_read = 0;
    assert(top->avs_readdatavalid == 1);
    return top->avs_readdata;
}

uint8_t csr_write(Vfes_de25_coherent_arena* top, uint8_t off, uint32_t val, uint8_t be = 0xf) {
    top->avs_address = off;
    top->avs_writedata = val;
    top->avs_byteenable = be;
    top->avs_write = 1;
    top->avs_read = 0;
    tick(top);
    top->avs_write = 0;
    assert(top->avs_writeresponsevalid == 1);
    return top->avs_response;
}

void verify_ace5lite_attrs(Vfes_de25_coherent_arena* top) {
    assert(top->m_awdomain == 2 && top->m_awsnoop == 0 && top->m_awlen == 1 && top->m_awsize == 5);
    assert(top->m_awburst == 1 && top->m_awcache == 0xf && top->m_awprot == 3 && top->m_awuser == 0x0c);
    assert(top->m_awmmusecsid == 0 && top->m_awmmusid == 14);
    assert(top->m_ardomain == 2 && top->m_arsnoop == 0 && top->m_arlen == 1 && top->m_arsize == 5);
    assert(top->m_arburst == 1 && top->m_arcache == 0xf && top->m_arprot == 3 && top->m_aruser == 0x0c);
    assert(top->m_armmusecsid == 0 && top->m_armmusid == 14);
    assert(top->m_wstrb == 0xffffffffu);
}

void clear_and_regrant(Vfes_de25_coherent_arena* top, uint32_t base, uint32_t span, uint32_t gen) {
    top->core_hold = 1;
    ticks(top, 5);
    assert(csr_write(top, kRegCmd, 2) == 0);
    ticks(top, 16);
    assert((csr_read(top, kRegStatus) & (kStGranted | kStFault)) == 0);
    assert(csr_read(top, kRegFault) == 0);
    assert(csr_write(top, kRegGrantLo, base) == 0);
    assert(csr_write(top, kRegGrantHi, 0) == 0);
    assert(csr_write(top, kRegSpan, span) == 0);
    assert(csr_write(top, kRegGenLo, gen) == 0);
    assert(csr_write(top, kRegGenHi, 0) == 0);
    assert(csr_write(top, kRegCmd, 1) == 0);
    ticks(top, 6);
    assert((csr_read(top, kRegStatus) & (kStGranted | kStFault)) == kStGranted);
    top->core_hold = 0;
    ticks(top, 2);
}

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vfes_de25_coherent_arena;
    top->reset_n = 0;
    top->core_reset_n = 0;
    top->core_hold = 1;
    top->avs_read = 0;
    top->avs_write = 0;
    top->avs_byteenable = 0xf;
    top->req_valid = 0;
    top->m_awready = 1;
    top->m_wready = 1;
    top->m_arready = 1;
    top->m_bvalid = 0;
    top->m_rvalid = 0;
    ticks(top, 6);
    top->reset_n = 1;
    top->core_reset_n = 1;
    ticks(top, 6);

    verify_ace5lite_attrs(top);
    assert(csr_read(top, kRegId) == kId);
    assert(csr_read(top, kRegVersion) == kVersion);
    assert((csr_read(top, kRegStatus) & (kStHeld | kStDrained | kStGranted | kStFault)) == (kStHeld | kStDrained));

    // 1. Access without grant -> FaultNoGrant, zero ACE5-Lite traffic emitted.
    top->core_hold = 0;
    ticks(top, 3);
    top->req_valid = 1;
    top->req_write = 0;
    top->req_offset = 0;
    tick(top);
    top->req_valid = 0;
    assert(top->rsp_valid == 1 && top->rsp_fault == 1);
    assert(top->m_arvalid == 0 && top->m_awvalid == 0);
    ticks(top, 8);
    assert(csr_read(top, kRegFault) == kFltNoGrant);

    // Clear fault while held.
    top->core_hold = 1;
    ticks(top, 5);
    assert(csr_write(top, kRegCmd, 2) == 0);
    ticks(top, 16);
    assert(csr_read(top, kRegFault) == 0);

    // 2. Reject invalid grants: non-pow2, <256K, >2M, unaligned, base_hi!=0, gen==0, 4GiB wrap.
    struct BadGrant { uint32_t lo, hi, span, gen; };
    const BadGrant bad[] = {
        {kBase, 0, 300 * 1024, 1},
        {kBase, 0, 128 * 1024, 1},
        {kBase, 0, 4 * 1024 * 1024, 1},
        {kBase + 4096, 0, kSpan256K, 1},
        {kBase, 1, kSpan256K, 1},
        {kBase, 0, kSpan256K, 0},
        {0xffff0000u, 0, kSpan256K, 1},
    };
    for (const auto& bg : bad) {
        csr_write(top, kRegGrantLo, bg.lo);
        csr_write(top, kRegGrantHi, bg.hi);
        csr_write(top, kRegSpan, bg.span);
        csr_write(top, kRegGenLo, bg.gen);
        csr_write(top, kRegGenHi, 0);
        assert(csr_write(top, kRegCmd, 1) == 2); // SLVERR
        assert((csr_read(top, kRegFault) & kFltCommand) != 0);
        assert((csr_read(top, kRegStatus) & kStGranted) == 0);
        assert(csr_write(top, kRegCmd, 2) == 0);
        ticks(top, 4);
    }

    // 3. Accept all valid power-of-two spans (256K, 512K, 1M, 2M).
    for (uint32_t sp : {kSpan512K, kSpan1M, kSpan2M, kSpan256K}) {
        clear_and_regrant(top, kBase, sp, 42);
    }
    // Reject mutating grant registers while granted.
    assert(csr_write(top, kRegGrantLo, kBase + kSpan256K) == 2);

    // 4. Valid 64-byte coherent write + doorbell.
    uint32_t tx_words[16];
    uint32_t rx_words[16] = {};
    for (int i = 0; i < 16; ++i) tx_words[i] = 0x11110000u + static_cast<uint32_t>(i);
    top->req_valid = 1;
    top->req_write = 1;
    top->req_doorbell = 1;
    top->req_offset = kSpan256K - 64;
    top->buf_rdata = tx_words[0];
    tick(top);
    top->req_valid = 0;
    bool saw_aw = false, saw_db = false;
    int beats = 0;
    for (int cyc = 0; cyc < 48 && !saw_db; ++cyc) {
        top->buf_rdata = tx_words[top->buf_addr & 15u];
        top->eval();
        if (top->m_awvalid && top->m_awready) {
            saw_aw = true;
            assert(top->m_awaddr == kBase + kSpan256K - 64);
            verify_ace5lite_attrs(top);
        }
        if (top->m_wvalid && top->m_wready) {
            if (beats == 0) assert(top->m_wlast == 0 && top->m_wdata[0] == 0x11110000u && top->m_wdata[7] == 0x11110007u);
            if (beats == 1) assert(top->m_wlast == 1 && top->m_wdata[0] == 0x11110008u && top->m_wdata[7] == 0x1111000fu);
            ++beats;
        }
        if (beats == 2 && saw_aw && !top->m_bvalid) {
            top->m_bvalid = 1;
            top->m_bresp = 0;
        } else if (top->m_bvalid && top->m_bready) {
            top->m_bvalid = 0;
        }
        tick(top);
        if (top->rsp_valid) {
            assert(top->rsp_fault == 0);
            saw_db = true;
        }
    }
    assert(saw_aw && beats == 2 && saw_db);
    top->m_bvalid = 0;
    ticks(top, 6);
    assert(csr_read(top, kRegDoorbell) == 1);

    // 5. Valid 64-byte coherent read.
    top->req_valid = 1;
    top->req_write = 0;
    top->req_doorbell = 0;
    top->req_offset = 0x40;
    tick(top);
    top->req_valid = 0;
    bool saw_ar = false, saw_rd = false;
    int rbeats = 0;
    for (int cyc = 0; cyc < 48 && !saw_rd; ++cyc) {
        if (top->m_arvalid && top->m_arready) {
            saw_ar = true;
            assert(top->m_araddr == kBase + 0x40);
            verify_ace5lite_attrs(top);
        }
        if (saw_ar && top->m_rready && rbeats < 2) {
            top->m_rvalid = 1;
            top->m_rresp = 0;
            top->m_rlast = (rbeats == 1) ? 1 : 0;
            for (int w = 0; w < 8; ++w) top->m_rdata[w] = 0xaa000000u + static_cast<uint32_t>(rbeats * 8 + w);
            ++rbeats;
        } else {
            top->m_rvalid = 0;
        }
        if (top->buf_we) {
            rx_words[top->buf_addr & 15u] = top->buf_wdata;
        }
        tick(top);
        if (top->rsp_valid) {
            assert(top->rsp_fault == 0);
            assert(rx_words[0] == 0xaa000000u && rx_words[7] == 0xaa000007u);
            assert(rx_words[8] == 0xaa000008u && rx_words[15] == 0xaa00000fu);
            saw_rd = true;
        }
    }
    assert(saw_ar && rbeats == 2 && saw_rd);

    // 6. Out-of-bounds & unaligned requests -> FaultOutside, zero ACE5-Lite transactions.
    for (uint32_t bad_off : {kSpan256K, kSpan256K - 32, 0x10u}) {
        clear_and_regrant(top, kBase, kSpan256K, 43);
        top->req_valid = 1;
        top->req_write = 1;
        top->req_offset = bad_off;
        tick(top);
        top->req_valid = 0;
        assert(top->rsp_valid == 1 && top->rsp_fault == 1);
        assert(top->m_awvalid == 0 && top->m_arvalid == 0);
        ticks(top, 8);
        assert(csr_read(top, kRegFault) == kFltOutside);
    }

    // 7. AXI SLVERR response -> FaultResponse.
    clear_and_regrant(top, kBase, kSpan256K, 44);
    top->req_valid = 1;
    top->req_write = 1;
    top->req_doorbell = 0;
    top->req_offset = 0;
    tick(top);
    top->req_valid = 0;
    bool got_fault = false;
    for (int cyc = 0; cyc < 48 && !got_fault; ++cyc) {
        if (cyc == 20) { top->m_bvalid = 1; top->m_bresp = 2; }
        tick(top);
        if (top->rsp_valid) {
            assert(top->rsp_fault == 1);
            got_fault = true;
        }
        if (top->m_bvalid && top->m_bready) top->m_bvalid = 0;
    }
    assert(got_fault);
    ticks(top, 8);
    assert(csr_read(top, kRegFault) == kFltResponse);
    top->m_bvalid = 0;

    // 8. Stale fpga2hps R-channel beats in ST_IDLE drain silently without latching fault.
    clear_and_regrant(top, kBase, kSpan256K, 45);
    top->m_rvalid = 1;
    top->m_rresp = 2;
    top->m_rlast = 1;
    for (int i = 0; i < 7; ++i) {
        tick(top);
        assert(top->m_rready == 1);
        assert(top->req_ready == 0);
        assert(top->rsp_valid == 0);
    }
    top->m_rvalid = 0;
    top->m_rresp = 0;
    top->m_rlast = 0;
    ticks(top, 2);
    assert(top->req_ready == 1);
    assert(csr_read(top, kRegFault) == 0);

    // Subsequent ReadOnce succeeds cleanly with exact payload.
    std::memset(rx_words, 0, sizeof(rx_words));
    top->req_valid = 1;
    top->req_write = 0;
    top->req_doorbell = 0;
    top->req_offset = 0x80;
    tick(top);
    top->req_valid = 0;
    saw_ar = false;
    saw_rd = false;
    rbeats = 0;
    for (int cyc = 0; cyc < 48 && !saw_rd; ++cyc) {
        if (top->m_arvalid && top->m_arready) {
            saw_ar = true;
            assert(top->m_araddr == kBase + 0x80);
            verify_ace5lite_attrs(top);
        }
        if (saw_ar && top->m_rready && rbeats < 2) {
            top->m_rvalid = 1;
            top->m_rresp = 0;
            top->m_rlast = (rbeats == 1) ? 1 : 0;
            for (int w = 0; w < 8; ++w) top->m_rdata[w] = 0x55000000u + static_cast<uint32_t>(rbeats * 8 + w);
            ++rbeats;
        } else {
            top->m_rvalid = 0;
        }
        if (top->buf_we) {
            rx_words[top->buf_addr & 15u] = top->buf_wdata;
        }
        tick(top);
        if (top->rsp_valid) {
            assert(top->rsp_fault == 0);
            for (int w = 0; w < 16; ++w) {
                assert(rx_words[w] == 0x55000000u + static_cast<uint32_t>(w));
            }
            saw_rd = true;
        }
    }
    assert(saw_ar && rbeats == 2 && saw_rd);
    assert(csr_read(top, kRegFault) == 0);

    std::printf("COHERENT_ARENA_TB PASS\n");
    delete top;
    return 0;
}
