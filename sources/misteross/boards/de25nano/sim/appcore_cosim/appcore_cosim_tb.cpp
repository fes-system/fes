// SPDX-License-Identifier: GPL-3.0-or-later
//
// Verilator co-simulation testbench binding appcore_cosim_top (Tier A MMIO page
// + Tier B coherent arena ACE5-Lite DMA guard) to hybrid_demo.c through
// fes_appcore.h + fes_appcore_cosim.h.
//
#include "Vappcore_cosim_top.h"
#include "fes_appcore_cosim.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>

extern "C" {
extern const fes_appcore_export_t _fes_appcore_exp_g_demo_vtable;
void fes_cosim_on_coherent_wait(void) {
    fes_cosim_dispatch_coherent_wait();
}
}

namespace {

constexpr uint32_t kCoherentBase  = 0x84000000u;
constexpr uint32_t kCoherentBytes = 256u * 1024u;

struct CosimEnv {
    Vappcore_cosim_top* top = nullptr;
    uint8_t* coherent_buf = nullptr;
    uint32_t* mmio_shadow = nullptr;
    // Simulated ACE5-Lite responder state
    bool     aw_active = false;
    uint32_t aw_addr = 0;
    uint32_t wr_beats = 0;
    bool     ar_active = false;
    uint32_t ar_addr = 0;
    uint32_t rd_beats = 0;
    uint64_t ace_reads = 0;
    uint64_t ace_writes = 0;
};

void tick(CosimEnv* env) {
    auto* top = env->top;
    // Sample handshakes and payload visible at the upcoming rising edge.
    const bool aw_hs = top->m_awvalid && top->m_awready;
    const uint32_t aw_addr_s = top->m_awaddr;
    const bool w_hs  = top->m_wvalid && top->m_wready;
    const bool w_last = top->m_wlast != 0;
    uint32_t wdata_s[8];
    std::memcpy(wdata_s, top->m_wdata.data(), 32u);
    const bool b_hs  = top->m_bvalid && top->m_bready;
    const bool ar_hs = top->m_arvalid && top->m_arready;
    const uint32_t ar_addr_s = top->m_araddr;
    const bool r_hs  = top->m_rvalid && top->m_rready;

    top->clk = 0;
    top->eval();
    top->clk = 1;
    top->eval();

    // Update responder outputs after the rising edge.
    if (aw_hs) {
        assert(top->m_awmmusecsid == 0 && top->m_awmmusid == 14);
        assert(top->m_awdomain == 2 && top->m_awsnoop == 0 && top->m_awcache == 0xf && top->m_awprot == 3 && top->m_awuser == 0x0c);
        assert(aw_addr_s >= kCoherentBase && aw_addr_s + 64u <= kCoherentBase + kCoherentBytes);
        env->aw_active = true;
        env->aw_addr = aw_addr_s;
        env->wr_beats = 0;
    }
    if (b_hs) {
        top->m_bvalid = 0;
    }
    if (w_hs && env->aw_active) {
        const uint32_t off = (env->aw_addr - kCoherentBase) + env->wr_beats * 32u;
        assert(off + 32u <= kCoherentBytes);
        std::memcpy(env->coherent_buf + off, wdata_s, 32u);
        env->wr_beats++;
        if (w_last) {
            assert(env->wr_beats == 2u);
            top->m_bvalid = 1;
            top->m_bresp = 0;
            env->aw_active = false;
            env->ace_writes++;
        }
    }
    if (ar_hs) {
        assert(top->m_armmusecsid == 0 && top->m_armmusid == 14);
        assert(top->m_ardomain == 2 && top->m_arsnoop == 0 && top->m_arcache == 0xf && top->m_arprot == 3 && top->m_aruser == 0x0c);
        assert(ar_addr_s >= kCoherentBase && ar_addr_s + 64u <= kCoherentBase + kCoherentBytes);
        env->ar_active = true;
        env->ar_addr = ar_addr_s;
        env->rd_beats = 0;
        env->ace_reads++;
    }
    if (r_hs && env->rd_beats == 2u) {
        top->m_rvalid = 0;
        env->ar_active = false;
    } else if (env->ar_active && (!top->m_rvalid || r_hs)) {
        const uint32_t off = (env->ar_addr - kCoherentBase) + env->rd_beats * 32u;
        assert(off + 32u <= kCoherentBytes);
        std::memcpy(top->m_rdata.data(), env->coherent_buf + off, 32u);
        top->m_rvalid = 1;
        top->m_rresp = 0;
        top->m_rlast = (env->rd_beats == 1u) ? 1 : 0;
        env->rd_beats++;
    }
}

void ticks(CosimEnv* env, int n) {
    for (int i = 0; i < n; ++i) tick(env);
}

uint32_t mmio_read(CosimEnv* env, uint16_t word) {
    env->top->addr_word = word;
    env->top->rd_en = 1;
    env->top->wr_en = 0;
    env->top->eval();
    const uint32_t val = env->top->rd_data;
    tick(env);
    env->top->rd_en = 0;
    return val;
}

void mmio_write(CosimEnv* env, uint16_t word, uint32_t val) {
    env->top->addr_word = word;
    env->top->wr_data = val;
    env->top->wr_en = 1;
    env->top->rd_en = 0;
    tick(env);
    env->top->wr_en = 0;
}

uint32_t coh_csr_read(CosimEnv* env, uint8_t off) {
    env->top->avs_address = off;
    env->top->avs_read = 1;
    env->top->avs_write = 0;
    tick(env);
    env->top->avs_read = 0;
    assert(env->top->avs_readdatavalid == 1);
    return env->top->avs_readdata;
}

uint8_t coh_csr_write(CosimEnv* env, uint8_t off, uint32_t val) {
    env->top->avs_address = off;
    env->top->avs_writedata = val;
    env->top->avs_byteenable = 0xf;
    env->top->avs_write = 1;
    env->top->avs_read = 0;
    tick(env);
    env->top->avs_write = 0;
    assert(env->top->avs_writeresponsevalid == 1);
    return env->top->avs_response;
}

void flush_mmio_writes_from_shadow(CosimEnv* env, bool write_irq) {
    // Wait hook flushes pending MMIO commands written directly to mmio_shadow by hybrid_demo.c.
    for (uint16_t w = 18; w <= 20; ++w) {
        if (env->mmio_shadow[w] != 0) mmio_write(env, w, env->mmio_shadow[w]);
    }
    if (env->mmio_shadow[16] != 0) {
        mmio_write(env, 18, env->mmio_shadow[18]);
        mmio_write(env, 16, env->mmio_shadow[16]);
        env->mmio_shadow[16] = 0;
    }
    for (uint16_t w = 4; w <= 7; ++w) {
        mmio_write(env, w, env->mmio_shadow[w]);
    }
    if (write_irq) {
        mmio_write(env, 9, env->mmio_shadow[9]);
    }
}

void sync_rtl_to_shadow(CosimEnv* env) {
    env->mmio_shadow[0] = mmio_read(env, 0);
    env->mmio_shadow[1] = mmio_read(env, 1);
    env->mmio_shadow[2] = mmio_read(env, 2);
    env->mmio_shadow[3] = mmio_read(env, 3);
    env->mmio_shadow[8] = mmio_read(env, 8);
    env->mmio_shadow[9] = mmio_read(env, 9);
}

void coherent_wait_cb(void* user) {
    auto* env = static_cast<CosimEnv*>(user);
    static uint32_t wait_iters = 0;
    if (++wait_iters > 200u) {
        std::fprintf(stderr, "COH_WAIT timeout coh_buf0=0x%08x db_magic=0x%08x ace_rd=%llu ace_wr=%llu\n",
            *reinterpret_cast<uint32_t*>(env->coherent_buf),
            *reinterpret_cast<uint32_t*>(env->coherent_buf + 64 + 60),
            static_cast<unsigned long long>(env->ace_reads),
            static_cast<unsigned long long>(env->ace_writes));
        std::abort();
    }
    // Forward any pending COH_CMD written to shadow once MMIO engine is idle, and advance RTL clock.
    if (env->mmio_shadow[16] != 0 && (mmio_read(env, 17) & 1u) == 0u) {
        mmio_write(env, 18, env->mmio_shadow[18]);
        mmio_write(env, 19, env->mmio_shadow[19]);
        mmio_write(env, 20, env->mmio_shadow[20]);
        mmio_write(env, 16, env->mmio_shadow[16]);
        env->mmio_shadow[16] = 0;
    }
    tick(env);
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

std::string g_last_log;
void log_cb(void*, const char* ptr, uint32_t len) {
    g_last_log.assign(ptr, len);
}

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vappcore_cosim_top;
    uint32_t mmio_shadow[64] = {};
    uint32_t scratch[64] = {};
    uint32_t shared[256] = {};
    uint32_t hps_win[16] = {0x12340001u, 0x00005678u, 100u, 23u, 0u};
    alignas(64) uint8_t coherent_buf[kCoherentBytes] = {};
    const uint32_t want_accum = (hps_win[0] ^ hps_win[1]) + hps_win[2] + hps_win[3];

    CosimEnv env;
    env.top = top;
    env.coherent_buf = coherent_buf;
    env.mmio_shadow = mmio_shadow;

    top->rst_n = 0;
    top->rd_en = 0;
    top->wr_en = 0;
    top->avs_read = 0;
    top->avs_write = 0;
    top->avs_byteenable = 0xf;
    top->core_hold = 1;
    top->m_awready = 1;
    top->m_wready = 1;
    top->m_arready = 1;
    top->m_bvalid = 0;
    top->m_rvalid = 0;
    ticks(&env, 6);
    top->rst_n = 1;
    ticks(&env, 6);

    // Grant 256 KiB coherent arena.
    assert(coh_csr_read(&env, 0x00) == 0x44324341u);
    assert(coh_csr_write(&env, 0x10, kCoherentBase) == 0);
    assert(coh_csr_write(&env, 0x14, 0) == 0);
    assert(coh_csr_write(&env, 0x18, kCoherentBytes) == 0);
    assert(coh_csr_write(&env, 0x1c, 1) == 0);
    assert(coh_csr_write(&env, 0x20, 0) == 0);
    assert(coh_csr_write(&env, 0x0c, 1) == 0);
    ticks(&env, 6);
    assert((coh_csr_read(&env, 0x08) & 1u) == 1u);
    top->core_hold = 0;
    ticks(&env, 2);

    fes_cosim_session_t sess;
    fes_cosim_init_session(&sess, _fes_appcore_exp_g_demo_vtable.vtable,
        1u, 24000000ull, scratch, sizeof(scratch), shared, sizeof(shared),
        hps_win, sizeof(hps_win), mmio_shadow, 0x10000u);
    sess.media_cb = media_cb;
    sess.log_cb = log_cb;
    sess.coherent_wait_cb = coherent_wait_cb;
    sess.user = &env;

    // Exercise Phase 3 + Phase 4 co-sim configuration helpers.
    uint8_t jit_buf[4096] = {};
    uint32_t scanout0[4] = {};
    uint32_t scanout1[4] = {};
    uint32_t cap0[4] = {0x00112233u};
    uint32_t beacon = 0x00000042u;
    fes_cosim_configure_jit(&sess, jit_buf, jit_buf, sizeof(jit_buf));
    fes_cosim_configure_presenter(&sess, scanout0, scanout1, cap0, nullptr, nullptr, &beacon);
    fes_cosim_configure_coherent(&sess, coherent_buf, sizeof(coherent_buf));
    assert(sess.ctx.coherent_mem == coherent_buf && sess.ctx.coherent_bytes == sizeof(coherent_buf));

    // Init.
    sync_rtl_to_shadow(&env);
    assert(fes_cosim_start(&sess) == 0);
    assert(g_last_log == "INIT_OK");
    flush_mmio_writes_from_shadow(&env, true);

    // Step 0: Tier A mailbox + MediaRing submit.
    sync_rtl_to_shadow(&env);
    assert(fes_cosim_step(&sess, 1000ull) == FES_STEP_DID_WORK);
    const uint32_t cyc0 = shared[3];
    flush_mmio_writes_from_shadow(&env, false);

    assert(fes_cosim_service_media(&sess) == 1u);
    ticks(&env, 10);

    // Step 1: polls MediaRing completion, reads RTL accumulator, pulses FPGA IRQ.
    sync_rtl_to_shadow(&env);
    assert(fes_cosim_step(&sess, 2000ull) == FES_STEP_DID_WORK);
    const uint32_t cyc1 = shared[3];
    assert(cyc1 > cyc0);
    assert(hps_win[4] == want_accum);
    assert(shared[1] == 64u);
    flush_mmio_writes_from_shadow(&env, true);

    top->eval();
    assert(top->irq_out == 1);
    sync_rtl_to_shadow(&env);
    fes_cosim_deliver_irq(&sess, 5u);
    flush_mmio_writes_from_shadow(&env, true);
    top->eval();
    assert(top->irq_out == 0);
    assert(shared[0] == 1u);

    // Step 2: Tier B coherent arena XOR transform + delayed doorbell WFE wakeup.
    sync_rtl_to_shadow(&env);
    assert(fes_cosim_step(&sess, 3000ull) == FES_STEP_DID_WORK);
    assert(shared[4] == 1u);
    assert(env.ace_reads >= 1u && env.ace_writes >= 2u);
    ticks(&env, 6);
    assert(coh_csr_read(&env, 0x28) == 1u); // doorbell_count == 1
    const uint32_t issue_cyc = mmio_read(&env, 21);
    assert(issue_cyc > 0u);

    // Step 3: Verify out-of-bounds offset triggers FaultOutside with zero downstream writes.
    const uint64_t writes_before = env.ace_writes;
    mmio_write(&env, 18, kCoherentBytes);
    mmio_write(&env, 19, 0u);
    mmio_write(&env, 20, 0xdeadbeefu);
    mmio_write(&env, 16, 3u);
    ticks(&env, 16);
    assert((mmio_read(&env, 17) & 0x4u) != 0u); // coh_last_fault
    assert(env.ace_writes == writes_before);
    assert(coh_csr_read(&env, 0x24) == 0x200u); // FaultOutside

    // Recover via CommandClear while held.
    top->core_hold = 1;
    ticks(&env, 6);
    assert(coh_csr_write(&env, 0x0c, 2u) == 0);
    ticks(&env, 16);
    assert(coh_csr_read(&env, 0x24) == 0u);

    // Quiesce.
    sync_rtl_to_shadow(&env);
    _fes_appcore_exp_g_demo_vtable.vtable->quiesce(&sess.ctx);
    flush_mmio_writes_from_shadow(&env, true);

    std::printf("APPCORE_COSIM PASS magic=0x%08x accum=0x%08x cyc_delta=%u media=%u irqs=%u coh_rd=%llu coh_wr=%llu db=%u waits=%llu\n",
        mmio_shadow[0], hps_win[4], cyc1 - cyc0, shared[1], shared[0],
        static_cast<unsigned long long>(env.ace_reads),
        static_cast<unsigned long long>(env.ace_writes),
        1u,
        static_cast<unsigned long long>(sess.coherent_wait_count));
    delete top;
    return 0;
}
