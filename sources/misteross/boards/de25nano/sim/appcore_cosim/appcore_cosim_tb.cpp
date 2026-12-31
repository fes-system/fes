// SPDX-License-Identifier: GPL-3.0-or-later
//
// Verilator co-simulation testbench binding fes_appcore_mmio_page.v to
// hybrid_demo.c through fes_appcore.h + fes_appcore_cosim.h.
//
#include "Vfes_appcore_mmio_page.h"
#include "fes_appcore_cosim.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>

extern "C" {
extern const fes_appcore_export_t _fes_appcore_exp_g_demo_vtable;
}

namespace {

void tick(Vfes_appcore_mmio_page* top) {
    top->clk = 0;
    top->eval();
    top->clk = 1;
    top->eval();
}

uint32_t mmio_read(Vfes_appcore_mmio_page* top, uint16_t word) {
    top->addr_word = word;
    top->rd_en = 1;
    top->wr_en = 0;
    top->eval();
    const uint32_t val = top->rd_data;
    tick(top);
    top->rd_en = 0;
    return val;
}

void mmio_write(Vfes_appcore_mmio_page* top, uint16_t word, uint32_t val) {
    top->addr_word = word;
    top->wr_data = val;
    top->wr_en = 1;
    top->rd_en = 0;
    tick(top);
    top->wr_en = 0;
}

void sync_regs_to_rtl(Vfes_appcore_mmio_page* top, const uint32_t* shadow, bool write_irq) {
    for (uint16_t w = 4; w <= 7; ++w) {
        mmio_write(top, w, shadow[w]);
    }
    if (write_irq) {
        mmio_write(top, 9, shadow[9]);
    }
}

void sync_rtl_to_shadow(Vfes_appcore_mmio_page* top, uint32_t* shadow) {
    shadow[0] = mmio_read(top, 0);
    shadow[1] = mmio_read(top, 1);
    shadow[2] = mmio_read(top, 2);
    shadow[3] = mmio_read(top, 3);
    shadow[8] = mmio_read(top, 8);
    shadow[9] = mmio_read(top, 9);
}

int media_cb(void*, const fes_media_req_t* req, uint8_t* shared_mem, fes_media_resp_t* resp) {
    assert(req->op == FES_MEDIA_OP_READ);
    assert(req->lba_or_offset == 128u);
    std::memset(shared_mem + req->shared_buf_offset, 0xA5, req->len);
    resp->tag = req->tag;
    resp->status = 0;
    resp->bytes_transferred = req->len;
    return 0;
}

void log_cb(void* user, const char* ptr, uint32_t len) {
    auto* out = static_cast<std::string*>(user);
    out->assign(ptr, len);
}

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vfes_appcore_mmio_page;

    // Reset RTL.
    top->rst_n = 0;
    top->rd_en = 0;
    top->wr_en = 0;
    for (int i = 0; i < 4; ++i) tick(top);
    top->rst_n = 1;
    for (int i = 0; i < 4; ++i) tick(top);

    uint32_t mmio_shadow[16] = {};
    uint32_t scratch[64] = {};
    uint32_t shared[256] = {};
    uint32_t hps_win[16] = {0x12340001u, 0x00005678u, 100u, 23u, 0u};
    const uint32_t want_accum = (hps_win[0] ^ hps_win[1]) + hps_win[2] + hps_win[3];

    std::string last_log;
    fes_cosim_session_t sess;
    fes_cosim_init_session(&sess, _fes_appcore_exp_g_demo_vtable.vtable,
        1u, 24000000ull, scratch, sizeof(scratch), shared, sizeof(shared),
        hps_win, sizeof(hps_win), mmio_shadow, 0x10000u);
    sess.media_cb = media_cb;
    sess.log_cb = log_cb;
    sess.user = &last_log;

    // Exercise Phase 3 co-sim JIT and presenter configuration helpers.
    uint8_t jit_buf[4096] = {};
    uint32_t scanout0[4] = {};
    uint32_t scanout1[4] = {};
    uint32_t cap0[4] = {0x00112233u};
    uint32_t beacon = 0x00000042u;
    fes_cosim_configure_jit(&sess, jit_buf, jit_buf, sizeof(jit_buf));
    fes_cosim_configure_presenter(&sess, scanout0, scanout1, cap0, nullptr, nullptr, &beacon);
    assert(sess.ctx.jit_bytes == sizeof(jit_buf) && sess.ctx.jit_rw == jit_buf && sess.ctx.jit_rx == jit_buf);
    assert(sess.ctx.scanout_slots[0] == scanout0 && sess.ctx.scanout_slots[1] == scanout1);
    assert(sess.ctx.capture_slots[0] == cap0 && sess.ctx.raster_beacon == &beacon);
    assert(sess.ctx.host->scanout_present(0u, 0u) == 0 && sess.present_count == 1u);

    // Init against real RTL state.
    sync_rtl_to_shadow(top, mmio_shadow);
    assert(fes_cosim_start(&sess) == 0);
    assert(last_log == "INIT_OK");
    sync_regs_to_rtl(top, mmio_shadow, true);

    // Step 0: writes regs from hps_win, submits MediaRing request.
    sync_rtl_to_shadow(top, mmio_shadow);
    assert(fes_cosim_step(&sess, 1000ull) == FES_STEP_DID_WORK);
    const uint32_t cyc0 = shared[3];
    sync_regs_to_rtl(top, mmio_shadow, false);

    // Service MediaRing request.
    assert(sess.media_ring.req_head == 1u);
    fes_media_req_t req = sess.media_ring.reqs[0];
    sess.media_ring.req_tail = 1u;
    fes_media_resp_t resp{};
    assert(media_cb(nullptr, &req, reinterpret_cast<uint8_t*>(shared), &resp) == 0);
    sess.media_ring.resps[0] = resp;
    sess.media_ring.resp_head = 1u;

    // Advance FPGA clock cycles so cycle counter visibly progresses.
    for (int i = 0; i < 10; ++i) tick(top);

    // Step 1: polls MediaRing completion, reads RTL accumulator, pulses FPGA IRQ.
    sync_rtl_to_shadow(top, mmio_shadow);
    assert(fes_cosim_step(&sess, 2000ull) == FES_STEP_DID_WORK);
    const uint32_t cyc1 = shared[3];
    assert(cyc1 > cyc0);
    assert(hps_win[4] == want_accum);
    assert(shared[1] == 64u);
    sync_regs_to_rtl(top, mmio_shadow, true);

    // Verify RTL asserted irq_out and invoke on_irq() to W1C acknowledge.
    top->eval();
    assert(top->irq_out == 1);
    sync_rtl_to_shadow(top, mmio_shadow);
    _fes_appcore_exp_g_demo_vtable.vtable->on_irq(&sess.ctx, 5u);
    sync_regs_to_rtl(top, mmio_shadow, true);
    top->eval();
    assert(top->irq_out == 0);
    assert(shared[0] == 1u);

    // Quiesce.
    sync_rtl_to_shadow(top, mmio_shadow);
    _fes_appcore_exp_g_demo_vtable.vtable->quiesce(&sess.ctx);
    sync_regs_to_rtl(top, mmio_shadow, true);

    std::printf("APPCORE_COSIM PASS magic=0x%08x accum=0x%08x cyc_delta=%u media=%u irqs=%u\n",
        mmio_shadow[0], hps_win[4], cyc1 - cyc0, shared[1], shared[0]);
    delete top;
    return 0;
}
