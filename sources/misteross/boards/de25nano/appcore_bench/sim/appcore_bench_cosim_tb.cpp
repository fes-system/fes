// SPDX-License-Identifier: GPL-3.0-or-later
//
// Verilator co-simulation testbench driving fes.appcore-bench's bench_coherent
// routine (1024 Tier B coherent XOR + doorbell round-trips) against
// appcore_cosim_top (fes_appcore_mmio_page + fes_de25_coherent_arena).
//
#include "Vappcore_cosim_top.h"
#include "fes_appcore.h"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>

extern "C" {
extern const fes_appcore_export_t _fes_appcore_exp_g_coherent_vt;
extern const fes_appcore_export_t _fes_appcore_exp_g_io_step_vt;
extern const fes_appcore_export_t _fes_appcore_exp_g_presenter_vt;
void fes_cosim_on_coherent_wait(void);
}

namespace {

constexpr uint32_t kCoherentBase  = 0x84000000u;
constexpr uint32_t kCoherentBytes = 256u * 1024u;

struct CosimEnv {
    Vappcore_cosim_top* top = nullptr;
    uint8_t* coherent_buf = nullptr;
    uint32_t* mmio_shadow = nullptr;
    bool     aw_active = false;
    uint32_t aw_addr = 0;
    uint32_t wr_beats = 0;
    bool     ar_active = false;
    uint32_t ar_addr = 0;
    uint32_t rd_beats = 0;
    uint64_t ace_reads = 0;
    uint64_t ace_writes = 0;
    uint32_t last_cmd_seq = 0;
    bool     saw_pass = false;
    std::string last_log;
};

static CosimEnv* g_env = nullptr;

void tick(CosimEnv* env) {
    auto* top = env->top;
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

    if (aw_hs) {
        assert(top->m_awmmusecsid == 0 && top->m_awmmusid == 14);
        assert(top->m_awdomain == 2 && top->m_awsnoop == 0 && top->m_awcache == 0xf && top->m_awprot == 3 && top->m_awuser == 0x0c);
        assert(aw_addr_s >= kCoherentBase && aw_addr_s + 64u <= kCoherentBase + kCoherentBytes);
        env->aw_active = true;
        env->aw_addr = aw_addr_s;
        env->wr_beats = 0;
    }
    if (b_hs) top->m_bvalid = 0;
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

void host_log(const char* ptr, uint32_t len) {
    if (!g_env || !ptr) return;
    g_env->last_log.assign(ptr, len);
    std::fwrite(ptr, 1, len, stdout);
    std::fputc('\n', stdout);
    std::fflush(stdout);
    if (g_env->last_log.find("APPCORE_BENCH PASS rounds=1024 coh_xor_ok=1024") != std::string::npos) {
        g_env->saw_pass = true;
    }
}

int host_present(uint32_t slot, uint32_t crop) {
    (void)slot;
    (void)crop;
    return 0;
}

} // namespace

extern "C" void fes_cosim_on_coherent_wait(void) {
    CosimEnv* env = g_env;
    assert(env != nullptr);
    if (env->mmio_shadow[16] != 0 && (mmio_read(env, 17) & 1u) == 0u) {
        mmio_write(env, 18, env->mmio_shadow[18]);
        mmio_write(env, 19, env->mmio_shadow[19]);
        mmio_write(env, 20, env->mmio_shadow[20]);
        mmio_write(env, 16, env->mmio_shadow[16]);
        env->mmio_shadow[16] = 0;
        env->mmio_shadow[2] = mmio_read(env, 2);
        env->mmio_shadow[3] = mmio_read(env, 3);
    }
    tick(env);
    env->mmio_shadow[17] = mmio_read(env, 17);
}

int main() {
    Vappcore_cosim_top top;
    alignas(64) uint8_t coherent_buf[kCoherentBytes]{};
    alignas(64) uint8_t shared_buf[65536]{};
    alignas(64) uint8_t scratch_buf[65536]{};
    alignas(64) uint32_t mmio_shadow[256]{};
    alignas(64) uint32_t scanout_slots[2][1280 * 720]{};
    volatile uint32_t stop_req = 0;

    CosimEnv env;
    env.top = &top;
    env.coherent_buf = coherent_buf;
    env.mmio_shadow = mmio_shadow;
    g_env = &env;

    top.rst_n = 0;
    top.rd_en = 0;
    top.wr_en = 0;
    top.avs_read = 0;
    top.avs_write = 0;
    top.avs_byteenable = 0xf;
    top.core_hold = 1;
    top.m_awready = 1;
    top.m_wready = 1;
    top.m_arready = 1;
    top.m_bvalid = 0;
    top.m_rvalid = 0;
    top.clk = 0;
    top.eval();
    ticks(&env, 6);
    top.rst_n = 1;
    ticks(&env, 6);

    // Grant coherent arena matching fes_de25_coherent_arena CSR offsets.
    assert(coh_csr_write(&env, 0x10, kCoherentBase) == 0);
    assert(coh_csr_write(&env, 0x14, 0) == 0);
    assert(coh_csr_write(&env, 0x18, kCoherentBytes) == 0);
    assert(coh_csr_write(&env, 0x1c, 1) == 0);
    assert(coh_csr_write(&env, 0x20, 0) == 0);
    assert(coh_csr_write(&env, 0x0c, 1) == 0);
    ticks(&env, 6);
    top.core_hold = 0;
    ticks(&env, 2);

    mmio_shadow[0] = mmio_read(&env, 0);
    mmio_shadow[1] = mmio_read(&env, 1);
    assert(mmio_shadow[0] == 0x46415031u && mmio_shadow[1] == 1u);

    fes_host_api_v1_t host{};
    host.struct_size = sizeof(host);
    host.version = FES_APPCORE_ABI_VERSION;
    host.log_utf8 = host_log;
    host.scanout_present = host_present;

    fes_routine_ctx_t ctx{};
    ctx.abi_version = FES_APPCORE_ABI_VERSION;
    ctx.slot_id = FES_SLOT_PERF0;
    ctx.stop_req = &stop_req;
    ctx.cntfrq_hz = 100000000ULL;
    ctx.scratch_mem = scratch_buf;
    ctx.scratch_bytes = sizeof(scratch_buf);
    ctx.shared_mem = shared_buf;
    ctx.shared_bytes = sizeof(shared_buf);
    ctx.coherent_mem = coherent_buf;
    ctx.coherent_bytes = sizeof(coherent_buf);
    ctx.mmio_core = mmio_shadow;
    ctx.mmio_core_bytes = sizeof(mmio_shadow);
    ctx.scanout_slots[0] = scanout_slots[0];
    ctx.scanout_slots[1] = scanout_slots[1];
    ctx.host = &host;

    assert(_fes_appcore_exp_g_io_step_vt.vtable->init(&ctx) == 0);
    assert(_fes_appcore_exp_g_io_step_vt.vtable->step(&ctx, 0) == 1000u);
    assert(_fes_appcore_exp_g_coherent_vt.vtable->init(&ctx) == 0);
    _fes_appcore_exp_g_coherent_vt.vtable->run(&ctx);
    assert(env.saw_pass);
    ticks(&env, 8);
    std::printf("APPCORE_BENCH_COSIM ace_reads=%llu ace_writes=%llu\n",
                (unsigned long long)env.ace_reads, (unsigned long long)env.ace_writes);
    std::fflush(stdout);
    assert(env.ace_reads == 1024u && env.ace_writes == 1024u);

    ctx.slot_id = FES_SLOT_PERF1;
    _fes_appcore_exp_g_presenter_vt.vtable->run(&ctx);
    // Verify green PASS banner at (0,0) and lossless row-719 telemetry footer.
    assert(scanout_slots[0][0] == 0xFF1F9D55u);
    auto decode_word = [&](int k) -> uint32_t {
        const uint32_t p0 = scanout_slots[0][719u * 1280u + k * 2];
        const uint32_t p1 = scanout_slots[0][719u * 1280u + k * 2 + 1];
        return (((p0 >> 16) & 0xFFu) << 24) | (((p0 >> 8) & 0xFFu) << 16) |
               (((p1 >> 16) & 0xFFu) << 8)  | (p1 & 0xFFu);
    };
    assert(decode_word(0) == 0x41424348u); // BENCH_STATE_MAGIC "ABCH"
    assert(decode_word(1) == 2u);          // status == PASS
    assert(decode_word(2) == 1024u);       // rounds_done
    assert(decode_word(3) == 1024u);       // coh_xor_ok
    assert(decode_word(4) == 1u);          // jit_ok
    assert(decode_word(5) >= 1u);          // eff0_steps
    assert(decode_word(6) > 0u);           // min_ns
    assert(decode_word(9) >= decode_word(6)); // max_ns >= min_ns
    assert(decode_word(10) == 1u);         // pres_frames
    return 0;
}
