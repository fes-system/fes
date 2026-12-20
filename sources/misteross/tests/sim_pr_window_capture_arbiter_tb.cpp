#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <random>
#include <vector>
#include "Vfes_pr_window_capture_arbiter.h"
#include "verilated.h"

namespace {

struct PendingWResp {
    uint64_t ready_cycle;
    bool owner_b;
    uint32_t tag;
};

struct PendingRResp {
    uint64_t ready_cycle;
    uint64_t data_lo;
    uint64_t data_hi;
};

struct ReqA {
    bool is_write;
    uint32_t addr;
    uint64_t lo;
    uint64_t hi;
    uint16_t be;
};

struct BurstB {
    uint32_t addr;
    uint8_t len;
    uint32_t tag;
    std::vector<uint64_t> lo;
    std::vector<uint64_t> hi;
    std::vector<uint16_t> be;
    std::vector<uint8_t> gap_before_beat;
};

void set_wdata(VlWide<4>& dst, uint64_t lo, uint64_t hi) {
    dst[0] = static_cast<uint32_t>(lo);
    dst[1] = static_cast<uint32_t>(lo >> 32);
    dst[2] = static_cast<uint32_t>(hi);
    dst[3] = static_cast<uint32_t>(hi >> 32);
}

uint64_t get_lo(const VlWide<4>& src) {
    return static_cast<uint64_t>(src[0]) | (static_cast<uint64_t>(src[1]) << 32);
}

uint64_t get_hi(const VlWide<4>& src) {
    return static_cast<uint64_t>(src[2]) | (static_cast<uint64_t>(src[3]) << 32);
}

void die(const char* msg, uint64_t cycle) {
    std::fprintf(stderr, "FAIL at cycle %llu: %s\n", static_cast<unsigned long long>(cycle), msg);
    std::exit(1);
}

struct Env {
    Vfes_pr_window_capture_arbiter dut;
    std::mt19937 rng{0xC0FFEE42u};
    uint64_t cycle = 0;

    std::deque<PendingWResp> wresp_q;
    std::deque<PendingRResp> rresp_q;
    std::deque<bool> expected_wowner_q;
    std::deque<std::pair<uint64_t, uint64_t>> expected_rdata_q;
    std::deque<bool> a_wresp_expect_q;
    std::deque<bool> b_wresp_expect_q;

    uint8_t active_b_rem = 0;
    uint32_t active_b_addr = 0;
    uint8_t active_b_len = 0;
    uint32_t seen_b_bursts = 0;
    uint32_t seen_a_writes = 0;
    uint32_t seen_a_reads = 0;
    uint32_t got_a_wresp = 0;
    uint32_t got_b_wresp = 0;
    uint32_t got_a_rresp = 0;

    void clear_inputs() {
        dut.a_hold_b = 0;
        dut.a_win_address = 0;
        dut.a_win_burstcount = 1;
        dut.a_win_read = 0;
        dut.a_win_write = 0;
        set_wdata(dut.a_win_writedata, 0, 0);
        dut.a_win_byteenable = 0;

        dut.b_win_address = 0;
        dut.b_win_burstcount = 1;
        dut.b_win_write = 0;
        set_wdata(dut.b_win_writedata, 0, 0);
        dut.b_win_byteenable = 0;

        dut.win_waitrequest = 0;
        set_wdata(dut.win_readdata, 0, 0);
        dut.win_readdatavalid = 0;
        dut.win_writeresponsevalid = 0;
    }

    void reset() {
        clear_inputs();
        dut.reset = 1;
        for (int i = 0; i < 4; ++i) {
            dut.clk = 0; dut.eval();
            dut.clk = 1; dut.eval();
            ++cycle;
        }
        dut.reset = 0;
        dut.clk = 0; dut.eval();
    }

    void step(int stall_pct, int wlat_min, int wlat_max, bool hold_wresp = false) {
        dut.win_waitrequest = (static_cast<int>(rng() % 100) < stall_pct) ? 1 : 0;

        bool send_wresp = false;
        if (!hold_wresp && !wresp_q.empty() && wresp_q.front().ready_cycle <= cycle) {
            send_wresp = true;
            dut.win_writeresponsevalid = 1;
        } else {
            dut.win_writeresponsevalid = 0;
        }

        bool send_rresp = false;
        if (!rresp_q.empty() && rresp_q.front().ready_cycle <= cycle) {
            send_rresp = true;
            dut.win_readdatavalid = 1;
            set_wdata(dut.win_readdata, rresp_q.front().data_lo, rresp_q.front().data_hi);
        } else {
            dut.win_readdatavalid = 0;
            set_wdata(dut.win_readdata, 0, 0);
        }

        dut.eval();

        // Check downstream protocol and capture accepted commands before posedge.
        if (dut.win_read && dut.win_write) die("win_read and win_write asserted simultaneously", cycle);

        // Response routing checks (combinational before edge).
        if (send_wresp) {
            if (expected_wowner_q.empty()) die("unexpected win_writeresponsevalid", cycle);
            bool expect_b = expected_wowner_q.front();
            if (dut.a_win_writeresponsevalid == dut.b_win_writeresponsevalid) {
                die("wresp not routed to exactly one port", cycle);
            }
            if (expect_b && !dut.b_win_writeresponsevalid) die("wresp routed to A instead of B", cycle);
            if (!expect_b && !dut.a_win_writeresponsevalid) die("wresp routed to B instead of A", cycle);
            if (expect_b) ++got_b_wresp; else ++got_a_wresp;
        } else if (dut.a_win_writeresponsevalid || dut.b_win_writeresponsevalid) {
            die("spurious writeresponsevalid", cycle);
        }

        if (send_rresp) {
            if (!dut.a_win_readdatavalid) die("readdatavalid dropped", cycle);
            auto exp = expected_rdata_q.front();
            if (get_lo(dut.a_win_readdata) != exp.first || get_hi(dut.a_win_readdata) != exp.second) {
                die("readdata mismatch", cycle);
            }
            ++got_a_rresp;
        } else if (dut.a_win_readdatavalid) {
            die("spurious readdatavalid", cycle);
        }

        // Downstream acceptance.
        bool a_req = dut.a_win_read || dut.a_win_write;
        bool a_acc = a_req && !dut.a_win_waitrequest;
        bool b_acc = dut.b_win_write && !dut.b_win_waitrequest;
        if (a_acc && b_acc) die("both A and B accepted on same cycle", cycle);

        if ((dut.win_read || dut.win_write) && !dut.win_waitrequest) {
            if (active_b_rem > 0) {
                if (!dut.win_write || !b_acc) die("lost Port B burst lock", cycle);
                if (dut.win_burstcount != active_b_len) die("burstcount changed mid-burst", cycle);
                if (get_lo(dut.win_writedata) != get_lo(dut.b_win_writedata) ||
                    get_hi(dut.win_writedata) != get_hi(dut.b_win_writedata)) {
                    die("Port B writedata mux mismatch", cycle);
                }
                --active_b_rem;
            } else if (b_acc) {
                if (!dut.win_write) die("B accepted without win_write", cycle);
                uint8_t eff = dut.b_win_burstcount ? dut.b_win_burstcount : 1;
                if (dut.win_burstcount != eff) die("B burstcount mismatch", cycle);
                if (dut.win_address != dut.b_win_address) die("B address mismatch", cycle);
                if (dut.win_byteenable != dut.b_win_byteenable) die("B byteenable mismatch", cycle);
                if (get_lo(dut.win_writedata) != get_lo(dut.b_win_writedata) ||
                    get_hi(dut.win_writedata) != get_hi(dut.b_win_writedata)) {
                    die("B writedata mismatch", cycle);
                }
                active_b_len = eff;
                active_b_rem = static_cast<uint8_t>(eff - 1);
                ++seen_b_bursts;
                uint64_t lat = wlat_min + (rng() % static_cast<uint32_t>(wlat_max - wlat_min + 1));
                wresp_q.push_back({cycle + lat, true, seen_b_bursts});
                expected_wowner_q.push_back(true);
            } else if (a_acc) {
                if (dut.win_address != dut.a_win_address) die("A address mismatch", cycle);
                if (dut.a_win_write) {
                    if (!dut.win_write || dut.win_byteenable != dut.a_win_byteenable) {
                        die("A write mux mismatch", cycle);
                    }
                    ++seen_a_writes;
                    uint64_t lat = wlat_min + (rng() % static_cast<uint32_t>(wlat_max - wlat_min + 1));
                    wresp_q.push_back({cycle + lat, false, seen_a_writes});
                    expected_wowner_q.push_back(false);
                } else {
                    if (!dut.win_read) die("A read mux mismatch", cycle);
                    ++seen_a_reads;
                    uint64_t lo = 0xA000000000000000ull ^ dut.a_win_address;
                    uint64_t hi = 0x5500000000000000ull ^ (static_cast<uint64_t>(seen_a_reads) << 8);
                    rresp_q.push_back({cycle + 2 + (rng() % 5), lo, hi});
                    expected_rdata_q.push_back({lo, hi});
                }
            }
        } else if (a_acc || b_acc) {
            die("port accepted when downstream stalled or idle", cycle);
        }

        if (send_wresp) {
            wresp_q.pop_front();
            expected_wowner_q.pop_front();
        }
        if (send_rresp) {
            rresp_q.pop_front();
            expected_rdata_q.pop_front();
        }

        // Advance clock.
        dut.clk = 1; dut.eval();
        dut.clk = 0; dut.eval();
        ++cycle;
    }
};

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Env env;
    env.reset();

    // Test 1: Interleaved Port A R/W and Port B 1..16-beat bursts with stalls & mid-burst bubbles.
    std::deque<ReqA> qa;
    std::deque<BurstB> qb;
    for (int i = 0; i < 120; ++i) {
        ReqA r;
        r.is_write = (env.rng() & 1) != 0;
        r.addr = (static_cast<uint32_t>(i) * 16u) & 0x0FFFFFF0u;
        r.lo = 0x1111000000000000ull | i;
        r.hi = 0x2222000000000000ull | i;
        r.be = static_cast<uint16_t>(1u << (i & 15));
        qa.push_back(r);
    }
    static const uint8_t kLens[] = {1, 2, 3, 4, 8, 16, 1, 5, 12, 16};
    for (int i = 0; i < 80; ++i) {
        BurstB b;
        b.len = kLens[i % (sizeof(kLens) / sizeof(kLens[0]))];
        b.addr = (0x00A00000u + static_cast<uint32_t>(i) * 256u) & 0x0FFFFFF0u;
        b.tag = static_cast<uint32_t>(i);
        for (int k = 0; k < b.len; ++k) {
            b.lo.push_back(0xBBBB000000000000ull | (static_cast<uint64_t>(i) << 8) | k);
            b.hi.push_back(0xCCCC000000000000ull | (static_cast<uint64_t>(i) << 8) | k);
            b.be.push_back(0xFFFFu);
            b.gap_before_beat.push_back((k > 0 && (env.rng() % 5 == 0)) ? 1 : 0);
        }
        qb.push_back(b);
    }

    size_t b_beat = 0;
    uint8_t b_gap = 0;
    while (!qa.empty() || !qb.empty()) {
        if (!qa.empty()) {
            const ReqA& r = qa.front();
            env.dut.a_win_address = r.addr;
            env.dut.a_win_burstcount = 1;
            env.dut.a_win_read = r.is_write ? 0 : 1;
            env.dut.a_win_write = r.is_write ? 1 : 0;
            set_wdata(env.dut.a_win_writedata, r.lo, r.hi);
            env.dut.a_win_byteenable = r.be;
        } else {
            env.dut.a_win_read = 0;
            env.dut.a_win_write = 0;
        }

        if (!qb.empty()) {
            BurstB& b = qb.front();
            if (b_gap == 0 && b.gap_before_beat[b_beat]) {
                b.gap_before_beat[b_beat] = 0;
                b_gap = 1;
            }
            if (b_gap > 0) {
                env.dut.b_win_write = 0;
                --b_gap;
            } else {
                env.dut.b_win_address = b.addr;
                env.dut.b_win_burstcount = b.len;
                env.dut.b_win_write = 1;
                set_wdata(env.dut.b_win_writedata, b.lo[b_beat], b.hi[b_beat]);
                env.dut.b_win_byteenable = b.be[b_beat];
            }
        } else {
            env.dut.b_win_write = 0;
        }

        env.step(30, 1, 10);

        if (!qa.empty() && !env.dut.a_win_waitrequest && (env.dut.a_win_read || env.dut.a_win_write)) {
            qa.pop_front();
        }
        if (!qb.empty() && env.dut.b_win_write && !env.dut.b_win_waitrequest) {
            ++b_beat;
            if (b_beat == qb.front().len) {
                qb.pop_front();
                b_beat = 0;
            }
        }
    }

    env.dut.a_win_read = 0;
    env.dut.a_win_write = 0;
    env.dut.b_win_write = 0;
    for (int i = 0; i < 64 && (!env.wresp_q.empty() || !env.rresp_q.empty()); ++i) {
        env.step(0, 1, 1);
    }
    if (!env.wresp_q.empty() || !env.rresp_q.empty()) die("responses did not drain in Test 1", env.cycle);
    if (env.seen_b_bursts != 80) die("wrong Port B burst count", env.cycle);
    if (env.got_a_wresp != env.seen_a_writes) die("A write response count mismatch", env.cycle);
    if (env.got_b_wresp != env.seen_b_bursts) die("B write response count mismatch", env.cycle);
    if (env.got_a_rresp != env.seen_a_reads) die("A read response count mismatch", env.cycle);

    // Test 2: Fill 32-entry wresp_fifo completely and verify 33rd write stalls until drain.
    uint32_t before_a = env.seen_a_writes;
    uint32_t before_b = env.seen_b_bursts;
    for (int i = 0; i < 32; ++i) {
        bool do_b = (i & 1) != 0;
        env.dut.a_win_read = 0;
        env.dut.a_win_write = do_b ? 0 : 1;
        env.dut.a_win_address = 0x1000u + static_cast<uint32_t>(i) * 16u;
        env.dut.a_win_byteenable = 0xFFFFu;
        env.dut.b_win_write = do_b ? 1 : 0;
        env.dut.b_win_burstcount = 1;
        env.dut.b_win_address = 0x00A00000u + static_cast<uint32_t>(i) * 16u;
        env.dut.b_win_byteenable = 0xFFFFu;
        uint32_t prev_a = env.seen_a_writes;
        uint32_t prev_b = env.seen_b_bursts;
        env.step(0, 1, 1, /*hold_wresp=*/true);
        if (do_b && env.seen_b_bursts != prev_b + 1) die("unexpected stall before FIFO full (B)", env.cycle);
        if (!do_b && env.seen_a_writes != prev_a + 1) die("unexpected stall before FIFO full (A)", env.cycle);
    }
    if (env.wresp_q.size() != 32) die("FIFO did not reach 32 entries", env.cycle);
    // Attempt 33rd write on both ports: both MUST stall while FIFO is full.
    env.dut.a_win_write = 1;
    env.dut.b_win_write = 1;
    env.dut.b_win_burstcount = 1;
    uint32_t prev_full_a = env.seen_a_writes;
    uint32_t prev_full_b = env.seen_b_bursts;
    env.step(0, 1, 1, /*hold_wresp=*/true);
    if (env.seen_a_writes != prev_full_a || env.seen_b_bursts != prev_full_b) {
        die("writes not stalled when wresp FIFO full", env.cycle);
    }
    if (env.dut.win_write) die("win_write asserted when wresp FIFO full", env.cycle);
    // Drain FIFO and verify exact alternating owner order.
    env.dut.a_win_write = 0;
    env.dut.b_win_write = 0;
    for (int i = 0; i < 36 && !env.wresp_q.empty(); ++i) {
        env.step(0, 1, 1, /*hold_wresp=*/false);
    }
    if (!env.wresp_q.empty()) die("FIFO failed to drain in Test 2", env.cycle);
    if (env.seen_a_writes - before_a != 16 || env.seen_b_bursts - before_b != 16) {
        die("Test 2 accepted wrong count", env.cycle);
    }

#ifdef TEST_A_PRIORITY
    // Test 3 (A_PRIORITY=1): Port A wins every simultaneous contention when !b_active,
    // while an active multi-beat Port B burst still finishes uninterrupted.
    uint32_t prio_a = env.seen_a_writes;
    uint32_t prio_b = env.seen_b_bursts;
    env.dut.a_win_read = 0;
    env.dut.a_win_write = 1;
    env.dut.b_win_write = 1;
    env.dut.b_win_burstcount = 4;
    for (int i = 0; i < 20; ++i) {
        env.step(0, 1, 2);
    }
    if (env.seen_a_writes - prio_a != 20 || env.seen_b_bursts - prio_b != 0) {
        die("A_PRIORITY=1 did not prioritize Port A on simultaneous contention", env.cycle);
    }
    // Start a 4-beat Port B burst while A is idle, then assert A on beats 2..4.
    env.dut.a_win_write = 0;
    env.dut.b_win_write = 1;
    env.dut.b_win_burstcount = 4;
    env.dut.b_win_address = 0x00B00000u;
    env.dut.b_win_byteenable = 0xFFFFu;
    env.step(0, 1, 2); // Beat 1 accepted, b_burst_rem = 3
    if (env.seen_b_bursts - prio_b != 1) die("Port B burst did not start when A idle", env.cycle);
    uint32_t mid_a = env.seen_a_writes;
    env.dut.a_win_write = 1;
    env.dut.a_win_address = 0x2000u;
    env.dut.a_win_byteenable = 0xFFFFu;
    for (int beat = 1; beat < 4; ++beat) {
        env.step(0, 1, 2);
        if (env.seen_a_writes != mid_a) die("Port A preempted active Port B burst", env.cycle);
    }
    // Immediately after the burst completes, Port A must win the very next cycle.
    env.step(0, 1, 2);
    if (env.seen_a_writes != mid_a + 1 || env.seen_b_bursts - prio_b != 1) {
        die("Port A did not reclaim priority after Port B burst completed", env.cycle);
    }
    env.dut.a_win_write = 0;
    env.dut.b_win_write = 0;
    for (int i = 0; i < 20 && !env.wresp_q.empty(); ++i) env.step(0, 1, 1);
    if (!env.wresp_q.empty()) die("responses did not drain in A_PRIORITY Test 3", env.cycle);
    if (env.got_a_wresp != env.seen_a_writes) die("A write response mismatch in A_PRIORITY Test 3", env.cycle);
    if (env.got_b_wresp != env.seen_b_bursts) die("B write response mismatch in A_PRIORITY Test 3", env.cycle);

    // Test 4 (a_hold_b): blocks new Port B bursts when !b_active, even with Port A idle,
    // while allowing an already-started multi-beat Port B burst to finish uninterrupted.
    uint32_t hold_b_start = env.seen_b_bursts;
    env.dut.a_win_read = 0;
    env.dut.a_win_write = 0;
    env.dut.a_hold_b = 1;
    env.dut.b_win_write = 1;
    env.dut.b_win_burstcount = 4;
    env.dut.b_win_address = 0x00C00000u;
    env.dut.b_win_byteenable = 0xFFFFu;
    for (int i = 0; i < 8; ++i) {
        env.step(0, 1, 2);
    }
    if (env.seen_b_bursts != hold_b_start) die("a_hold_b failed to block new Port B burst", env.cycle);
    // Drop a_hold_b to start a 4-beat burst, then re-assert a_hold_b mid-burst.
    env.dut.a_hold_b = 0;
    env.step(0, 1, 2); // Beat 1 accepted, b_burst_rem = 3
    if (env.seen_b_bursts != hold_b_start + 1) die("Port B burst failed to start once a_hold_b cleared", env.cycle);
    env.dut.a_hold_b = 1;
    for (int beat = 1; beat < 4; ++beat) {
        env.step(0, 1, 2);
    }
    // Now burst is complete and a_hold_b is still 1: no second burst may start.
    for (int i = 0; i < 4; ++i) {
        env.step(0, 1, 2);
    }
    if (env.seen_b_bursts != hold_b_start + 1) die("a_hold_b failed to block subsequent Port B burst", env.cycle);
    env.dut.a_hold_b = 0;
    env.dut.b_win_write = 0;
    for (int i = 0; i < 20 && !env.wresp_q.empty(); ++i) env.step(0, 1, 1);
    if (!env.wresp_q.empty()) die("responses did not drain in a_hold_b Test 4", env.cycle);
    if (env.got_b_wresp != env.seen_b_bursts) die("B write response mismatch in a_hold_b Test 4", env.cycle);
#else
    // Test 3: Fairness — continuous 1-beat A writes and B writes must alternate cleanly.
    uint32_t fair_a = env.seen_a_writes;
    uint32_t fair_b = env.seen_b_bursts;
    env.dut.a_win_read = 0;
    env.dut.a_win_write = 1;
    env.dut.b_win_write = 1;
    env.dut.b_win_burstcount = 1;
    for (int i = 0; i < 20; ++i) {
        env.step(0, 1, 2);
    }
    env.dut.a_win_write = 0;
    env.dut.b_win_write = 0;
    for (int i = 0; i < 10 && !env.wresp_q.empty(); ++i) env.step(0, 1, 1);
    if (env.seen_a_writes - fair_a != 10 || env.seen_b_bursts - fair_b != 10) {
        die("fairness test did not alternate 10/10", env.cycle);
    }
#endif

    std::printf(
        "PASS fes_pr_window_capture_arbiter: a_reads=%u a_writes=%u b_bursts=%u cycles=%llu\n",
        env.seen_a_reads, env.seen_a_writes, env.seen_b_bursts,
        static_cast<unsigned long long>(env.cycle)
    );
    return 0;
}
