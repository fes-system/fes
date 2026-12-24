#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <memory>
#include <verilated.h>
#include "Vclock_unit_top.h"

namespace {

void require(bool cond, const char *msg) {
    if (!cond) {
        std::cerr << "FAIL: " << msg << "\n";
        std::exit(1);
    }
}

struct SimEnv {
    std::unique_ptr<VerilatedContext> ctx;
    std::unique_ptr<Vclock_unit_top> top;
    uint64_t time_ps = 0;
    bool ref_clk = false;
    bool meas_clk = false;
    bool meas_enabled = true;
    uint64_t next_ref_edge_ps = 5000;        // 100 MHz -> half-period 5000 ps
    uint64_t meas_half_period_ps = 40690;    // ~12.288031 MHz (12288/100M * 10000 = 1228.8 -> ~1229)
    double meas_next_edge_ps = 40690.104167; // exact 12.288000 MHz half period
    double meas_target_half_ps = 40690.104167;

    SimEnv() : ctx(std::make_unique<VerilatedContext>()),
               top(std::make_unique<Vclock_unit_top>(ctx.get())) {
        top->ref_clk = 0;
        top->meas_clk = 0;
        top->rst_n = 0;
        top->pll1_locked = 0;
        top->pll2_locked = 0;
        top->hvio_enable = 0;
        top->hvio_updn = 0;
        top->hvio_step_num = 5;
        top->hvio_step_den = 332;
        top->native_enable = 0;
        top->native_updn = 0;
        top->native_step_num = 0;
        top->native_step_den = 1;
        top->cdiv_enable = 0;
        top->cdiv_mod_num = 84;
        top->cdiv_mod_den = 10625;
        top->reconf_reset = 1;
        top->reconf_read = 0;
        top->reconf_write = 0;
        top->reconf_address = 0;
        top->reconf_writedata = 0;
        top->reconf_lose_at = 0;
        top->reconf2_unlock = 0;
        top->reconf2_lose_at = 0;
        top->eval();
    }

    // Advance one full ref_clk cycle while stepping asynchronous meas_clk accurately.
    void step_ref_cycle() {
        for (int sub = 0; sub < 2; ++sub) {
            const uint64_t edge_ps = time_ps + 5000;
            while (meas_enabled && meas_next_edge_ps <= static_cast<double>(edge_ps)) {
                meas_clk = !meas_clk;
                top->meas_clk = meas_clk ? 1 : 0;
                top->eval();
                meas_next_edge_ps += meas_target_half_ps;
            }
            time_ps = edge_ps;
            ref_clk = !ref_clk;
            top->ref_clk = ref_clk ? 1 : 0;
            top->eval();
        }
        if (!meas_enabled)
            meas_next_edge_ps = static_cast<double>(time_ps) + meas_target_half_ps;
    }
};

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    SimEnv sim;

    // 1. Reset sequence & Cascade lock sequencing
    for (int i = 0; i < 6; ++i) sim.step_ref_cycle();
    require(sim.top->pll1_rst == 1, "pll1_rst should stay asserted in reset");
    require(sim.top->pll2_permit_cal == 0, "permit_cal must stay low in reset");
    require(sim.top->pll2_rst == 1, "pll2_rst must stay asserted in reset");

    sim.top->rst_n = 1;
    for (int i = 0; i < 12; ++i) sim.step_ref_cycle();
    require(sim.top->pll1_rst == 0, "pll1_rst should release after reset");
    require(sim.top->pll2_permit_cal == 0, "permit_cal must wait for pll1_locked");
    require(sim.top->cascade_locked == 0, "cascade_locked must wait for both PLLs");

    // Lock PLL1 -> wait for permit_cal -> wait for pll2_rst release -> lock PLL2
    sim.top->pll1_locked = 1;
    for (int i = 0; i < 15; ++i) sim.step_ref_cycle();
    require(sim.top->pll2_permit_cal == 1, "permit_cal should assert after PLL1 settles");
    require(sim.top->pll2_rst == 0, "pll2_rst should release after CAL_SETTLE_CYCLES");
    require(sim.top->cascade_locked == 0, "cascade_locked still waits for PLL2");

    sim.top->pll2_locked = 1;
    for (int i = 0; i < 12; ++i) sim.step_ref_cycle();
    require(sim.top->cascade_locked == 1, "cascade_locked should assert once PLL2 settles");

    // Wait for HVIO init (0x10 write + 0x68 read into shadow)
    for (int i = 0; i < 60; ++i) sim.step_ref_cycle();
    require(sim.top->hvio_init_done == 1, "HVIO AVL init should finish cleanly");
    require(sim.top->hvio_protocol_error == 0, "HVIO AVL init had protocol error");
    require((sim.top->hvio_shadow & 0xFFFFFFFFu) == 0x94C00C2Au,
            "HVIO shadow_word should match initial C3 register");

    // 2. Test HVIO DPS -5/332 pull over 332 * 20 = 6640 cycles -> exact 100 steps
    const uint32_t expected_nonphase_mask = 0xFFC007FFu;
    const uint32_t orig_nonphase = sim.top->hvio_shadow & expected_nonphase_mask;
    sim.top->hvio_updn = 0;
    sim.top->hvio_step_num = 5;
    sim.top->hvio_step_den = 332;
    sim.top->hvio_enable = 1;
    for (int i = 0; i < 332 * 20 + 25; ++i) {
        sim.step_ref_cycle();
        require(sim.top->hvio_protocol_error == 0, "HVIO AVL write failed protocol check");
        require(sim.top->hvio_overrun == 0, "HVIO AVL 5/332 must have zero overrun");
        require((sim.top->hvio_shadow & expected_nonphase_mask) == orig_nonphase,
                "HVIO read-modify-write corrupted non-phase bits");
    }
    sim.top->hvio_enable = 0;
    for (int i = 0; i < 30; ++i) sim.step_ref_cycle();
    // Expect ~100 steps: 100 = 12 * 8 + 4 -> counter_preset = 1 + 12 = 13, phase_mux = 4
    if (sim.top->hvio_step_count != 100 || sim.top->hvio_write_count != 100 ||
        sim.top->hvio_phase_mux != 4 || sim.top->hvio_counter_preset != 13) {
        std::cerr << "DEBUG HVIO state: step_count=" << sim.top->hvio_step_count
                  << " write_count=" << sim.top->hvio_write_count
                  << " phase_mux=" << unsigned(sim.top->hvio_phase_mux)
                  << " counter_preset=" << unsigned(sim.top->hvio_counter_preset)
                  << " err=" << unsigned(sim.top->hvio_protocol_error)
                  << " code=" << unsigned(sim.top->hvio_error_code) << "\n";
    }
    require(sim.top->hvio_step_count == 100, "Expected exact 100 Bresenham steps in 20*332 cycles");
    require(sim.top->hvio_write_count == 100, "Expected 100 completed HVIO writes");
    require(sim.top->hvio_phase_mux == 4, "Expected wrapped phase_mux == 4 after 100 delay steps");
    require(sim.top->hvio_counter_preset == 13, "Expected counter_preset == 13 after 100 delay steps");

    // 3. Test reverse (advance, updn=1) back by 100 steps -> returns to (preset=1, mux=0)
    sim.top->hvio_updn = 1;
    sim.top->hvio_enable = 1;
    for (int i = 0; i < 332 * 20; ++i) {
        sim.step_ref_cycle();
        require(sim.top->hvio_protocol_error == 0, "HVIO AVL reverse step failed protocol check");
    }
    sim.top->hvio_enable = 0;
    for (int i = 0; i < 30; ++i) sim.step_ref_cycle();
    require(sim.top->hvio_step_count == 200, "Expected 200 total HVIO steps");
    require(sim.top->hvio_phase_mux == 0, "Expected phase_mux back to 0 after symmetric reverse");
    require(sim.top->hvio_counter_preset == 1, "Expected counter_preset back to 1 after symmetric reverse");

    // 4. Test Native DPS PHY (+ and -)
    sim.top->native_updn = 0; // delay -> POSITIVE_SHIFT_LOWERS_FREQ -> dps_up_dn=1
    sim.top->native_step_num = 1;
    sim.top->native_step_den = 32;
    sim.top->native_enable = 1;
    for (int i = 0; i < 32 * 10; ++i) sim.step_ref_cycle();
    sim.top->native_enable = 0;
    for (int i = 0; i < 20; ++i) sim.step_ref_cycle();
    require(sim.top->native_overrun == 0, "Native DPS should have zero overrun at 1/32");
    require(sim.top->native_shift_events == 10 && sim.top->native_net_steps == 10,
            "Native DPS expected +10 positive phase steps");

    sim.top->native_updn = 1;
    sim.top->native_enable = 1;
    for (int i = 0; i < 32 * 4; ++i) sim.step_ref_cycle();
    sim.top->native_enable = 0;
    for (int i = 0; i < 20; ++i) sim.step_ref_cycle();
    require(sim.top->native_net_steps == 6, "Native DPS expected +6 net steps after -4 advance steps");

    // 5. Intentional overrun negative control (1/4 rate faster than 15-cycle HVIO write)
    sim.top->hvio_step_num = 1;
    sim.top->hvio_step_den = 4;
    sim.top->hvio_enable = 1;
    for (int i = 0; i < 64; ++i) sim.step_ref_cycle();
    sim.top->hvio_enable = 0;
    require(sim.top->hvio_overrun == 1, "Expected overrun to assert when step rate exceeds HVIO throughput");
    require(sim.top->hvio_protocol_error == 0, "Overrun must not violate AVL framing");

    // 6. Test fes_clock_measure across 2 windows at 12.288 MHz vs 100 MHz (GATE_CYCLES=10000 -> ~1229 counts)
    int samples_seen = 0;
    uint32_t last_freq = 0;
    for (int i = 0; i < 35000 && samples_seen < 2; ++i) {
        sim.step_ref_cycle();
        if (sim.top->meas_sample_valid) {
            ++samples_seen;
            last_freq = sim.top->meas_freq_count;
            require(sim.top->meas_alive == 1, "Expected meas_alive=1 on active 12.288 MHz clock");
            require(last_freq >= 1227 && last_freq <= 1230,
                    "Expected 12.288 MHz count in [1227, 1230] over 10000 100MHz cycles");
        }
    }
    require(samples_seen >= 2, "Expected >=2 valid measurement windows");

    // 7. Test dead-clock watchdog on fes_clock_measure + cascade lock-loss negative control
    sim.meas_enabled = false;
    bool dead_seen = false;
    for (int i = 0; i < 25000; ++i) {
        sim.step_ref_cycle();
        if (sim.top->meas_sample_valid && sim.top->meas_alive == 0 && sim.top->meas_freq_count == 0) {
            dead_seen = true;
            break;
        }
    }
    require(dead_seen, "Expected fes_clock_measure watchdog to report meas_alive=0 when clock stops");

    sim.top->pll1_locked = 0;
    for (int i = 0; i < 8; ++i) sim.step_ref_cycle();
    require(sim.top->cascade_locked == 0, "cascade_locked must drop on pll1_locked loss");
    require(sim.top->pll2_rst == 1 && sim.top->pll2_permit_cal == 0,
            "pll2_rst=1 and permit_cal=0 must re-assert on upstream lock loss");
    require(sim.top->lock_loss_count == 1, "Expected lock_loss_count == 1");

    // 8. Test HVIO C-divider modulator (SLOT_CYCLES=21, 84/10625) before lock loss resets it
    SimEnv cdiv_sim;
    cdiv_sim.top->rst_n = 1;
    cdiv_sim.top->pll1_locked = 1;
    for (int i = 0; i < 60; ++i) cdiv_sim.step_ref_cycle();
    require(cdiv_sim.top->cdiv_init_done == 1, "CDIV HVIO init should finish cleanly");
    require(cdiv_sim.top->cdiv_shadow == 0x94C00C2Au, "CDIV initial shadow mismatch");

    cdiv_sim.top->cdiv_enable = 1;
    uint32_t hi_edges = 0;
    uint32_t prev_shadow = cdiv_sim.top->cdiv_shadow;
    for (int i = 0; i < 10625 * 21; ++i) {
        cdiv_sim.step_ref_cycle();
        require(cdiv_sim.top->cdiv_protocol_error == 0, "CDIV HVIO protocol error");
        require(cdiv_sim.top->cdiv_overrun == 0, "CDIV HVIO 21-cycle slot must have zero overrun");
        const uint32_t cur = cdiv_sim.top->cdiv_shadow;
        require(cur == 0x94C00C2Au || cur == 0x95400C2Au, "CDIV corrupted non-low_count C3 bits");
        if (cur == 0x95400C2Au && prev_shadow == 0x94C00C2Au) ++hi_edges;
        prev_shadow = cur;
    }
    cdiv_sim.top->cdiv_enable = 0;
    for (int i = 0; i < 40; ++i) cdiv_sim.step_ref_cycle();
    require(hi_edges == 84, "CDIV expected exact 84 C3=84 pulses over 10625 slots");
    require(cdiv_sim.top->cdiv_step_count == 168 && cdiv_sim.top->cdiv_write_count == 168,
            "CDIV expected 168 total transitions (84 up + 84 down including disable restore)");
    require(cdiv_sim.top->cdiv_shadow == 0x94C00C2Au, "CDIV must restore C3=83 shadow on disable");

    // 9. Test fes_pll_reconfig_hvio (C-only waitrequest, N/M/C polling + recal, K-profile LUT, unmapped K)
    SimEnv rsim;
    auto mgmt_write = [&](uint8_t addr, uint32_t data, int max_wait = 1000) {
        rsim.top->reconf_address = addr;
        rsim.top->reconf_writedata = data;
        rsim.top->reconf_write = 1;
        rsim.top->eval();
        int waited = 0;
        while (rsim.top->reconf_waitrequest && waited < max_wait) {
            rsim.step_ref_cycle();
            ++waited;
            require(rsim.top->reconf_protocol_error == 0, "HVIO protocol error while waiting on mgmt_waitrequest");
        }
        require(!rsim.top->reconf_waitrequest, "mgmt_waitrequest timed out");
        rsim.step_ref_cycle();
        rsim.top->reconf_write = 0;
        rsim.top->eval();
    };
    auto mgmt_read = [&](uint8_t addr) -> uint32_t {
        rsim.top->reconf_address = addr;
        rsim.top->reconf_read = 1;
        rsim.top->eval();
        uint32_t val = rsim.top->reconf_readdata;
        rsim.step_ref_cycle();
        rsim.top->reconf_read = 0;
        rsim.top->eval();
        return val;
    };

    rsim.top->rst_n = 1;
    rsim.top->reconf_reset = 0;
    rsim.top->pll1_locked = 1;
    // The model's interface reads all ones for 300 cycles after lock, as the DE25's
    // does: the bridge must retry, not take those words as the PLL's.
    for (int i = 0; i < 250; ++i) {
        rsim.step_ref_cycle();
        require(!rsim.top->reconf_init_done, "reconfig bridge init must wait for the interface to read real words");
    }
    for (int i = 0; i < 2000 && !rsim.top->reconf_init_done; ++i) rsim.step_ref_cycle();
    require(rsim.top->reconf_init_done == 1, "reconfig bridge init must complete after lock");
    if (rsim.top->reconf_protocol_error) std::cerr << "init error code " << unsigned(rsim.top->reconf_error_code) << "\n";
    require(rsim.top->reconf_protocol_error == 0, "reconfig bridge init triggered protocol error");
    require(rsim.top->reconf_c0_reg == 0x94C00C2Au, "initial C0 shadow mismatch");

    // 9a. Glitch-free C0-only update in waitrequest mode (mode=0), including bypass bit [8]
    mgmt_write(0x00, 0);
    // C0 = 15 -> odd=1, bypass=0, high=8, low=7 -> {1,0,8,7} = 0x20807
    mgmt_write(0x05, (0u << 18) | (1u << 17) | (0u << 16) | (8u << 8) | 7u);
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_protocol_error == 0, "C-only update triggered protocol error");
    require(rsim.top->reconf_reset_count == 0 && rsim.top->reconf_recal_count == 0,
            "C-only update must skip reset and recalibration");
    require(rsim.top->reconf_c0_reg == 0x83C00C08u,
            "C0 update must set odd/low/high and preserve reserved [22:9]");
    // Switch C0 to divide-by-1 (bypass=1 -> bit[8]=1) and back to C0=15 (bypass=0 -> bit[8]=0)
    mgmt_write(0x05, (0u << 18) | (0u << 17) | (1u << 16) | (1u << 8) | 1u);
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_protocol_error == 0 && rsim.top->reconf_reset_count == 0 && rsim.top->reconf_recal_count == 0,
            "C0 bypass=1 update must stay glitch-free without reset or recalibration");
    require(rsim.top->reconf_c0_reg == 0x00C00D01u,
            "C0 divide-by-1 update must set HVIO bypass bit[8] and preserve [22:9]");
    mgmt_write(0x05, (0u << 18) | (1u << 17) | (0u << 16) | (8u << 8) | 7u);
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_c0_reg == 0x83C00C08u,
            "C0 update back from bypass=1 must clear HVIO bypass bit[8]");

    // 9b. Full N+M+C update in polling mode (mode=1) with recalibration & status=0->1
    mgmt_write(0x00, 1);
    // N = 3 -> odd=1, bypass=0, high=2, low=1; M = 40 -> odd=0, bypass=0, high=20, low=20
    mgmt_write(0x03, (1u << 17) | (2u << 8) | 1u);
    mgmt_write(0x04, (20u << 8) | 20u);
    mgmt_write(0x05, (1u << 18) | (10u << 8) | 10u); // C1=20
    mgmt_write(0x02, 0);
    require(mgmt_read(0x01) == 0, "Polling mode status must read 0 while recalibrating");
    bool done_poll = false;
    for (int i = 0; i < 600; ++i) {
        rsim.step_ref_cycle();
        require(rsim.top->reconf_protocol_error == 0, "Polling reconfig triggered protocol error");
        if (mgmt_read(0x01) == 1) {
            done_poll = true;
            break;
        }
    }
    require(done_poll, "Polling mode status did not return to 1");
    require(rsim.top->reconf_reset_count == 1 && rsim.top->reconf_recal_count == 1,
            "N+M reconfig must assert 1 reset and 1 recalibration");
    require(rsim.top->reconf_sim_locked == 1 && rsim.top->reconf_lock_timeout == 0,
            "PLL must relock cleanly after recalibration");
    require((rsim.top->reconf_recal_en_reg & 0x4000u) == 0u, "0x48[14] permit_cal must be withdrawn after the relock");
    // One 0x40 word: M total 40 at [28:20], N 3 (odd, high 2, low 1) at [17:0],
    // reserved [30:29] and [19:18] kept.
    require(rsim.top->reconf_mn_reg == 0x228A0202u, "N/M word update/shadow preserve mismatch");
    require(rsim.top->reconf_c1_reg == 0x05400C0Au, "C1 register update/shadow preserve mismatch");

    // 9c. K-profile LUT switch (Profile 0 -> Profile 1) in waitrequest mode
    mgmt_write(0x00, 0);
    mgmt_write(0x07, 2537933971u);
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_unmapped_k == 0 && rsim.top->reconf_active_profile == 0,
            "Profile 0 (NTSC K) should match index 0");
    require(rsim.top->reconf_cdiv_enable == 1 && rsim.top->reconf_cdiv_num == 12 && rsim.top->reconf_cdiv_den == 100,
            "Profile 0 cdiv metadata mismatch");
    require(rsim.top->reconf_reset_count == 2 && rsim.top->reconf_recal_count == 2,
            "Returning N/M from (3,40) back to (2,21) must recalibrate");
    require(rsim.top->reconf_mn_reg == 0x21580201u, "Profile 0 failed to restore N=2, M=21");
    require(rsim.top->reconf_c2_reg == 0x0A400C14u, "Profile 0 C2=40 mismatch");

    mgmt_write(0x07, 2201376898u);
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_unmapped_k == 0 && rsim.top->reconf_active_profile == 1,
            "Profile 1 (PAL K) should match index 1");
    require(rsim.top->reconf_cdiv_enable == 0 && rsim.top->reconf_reset_count == 3,
            "Profile 1 should disable cdiv and recalibrate N/M");
    require(rsim.top->reconf_c0_reg == 0x84400C09u && rsim.top->reconf_c2_reg == 0x11400C22u,
            "Profile 1 C0=17 / C2=68 mismatch");

    // 9d. Negative control: unmapped K fails cleanly without protocol error or modifying PLL
    const uint32_t saved_mn = rsim.top->reconf_mn_reg;
    mgmt_write(0x07, 0xDEADBEEFu);
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_unmapped_k == 1, "Unmapped K should flag unmapped_k");
    require(rsim.top->reconf_mn_reg == saved_mn && rsim.top->reconf_protocol_error == 0,
            "Unmapped K must not alter PLL or cause protocol error");

    // 9e. N and M are compared by divide value, not by raw word: the same value
    // in another encoding (high/low split, or a bypassed divide-by-1) must not
    // reset or recalibrate the PLL.
    const uint32_t resets_before = rsim.top->reconf_reset_count;
    const uint32_t mn_before = rsim.top->reconf_mn_reg;
    mgmt_write(0x00, 0);
    mgmt_write(0x03, (1u << 17) | (2u << 8) | 3u);   // N = 5 as high=2 low=3 (PLL holds high=3 low=2)
    mgmt_write(0x04, (17u << 8) | 15u);              // M = 32 as high=17 low=15
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_protocol_error == 0, "Same-value N/M update triggered protocol error");
    require(rsim.top->reconf_reset_count == resets_before && rsim.top->reconf_recal_count == resets_before,
            "Same-value N/M in another encoding must not reset or recalibrate");
    require(rsim.top->reconf_mn_reg == mn_before,
            "Same-value N/M must leave the PLL words untouched");
    mgmt_write(0x03, (1u << 16) | (1u << 8) | 1u);   // N = 1, bypassed
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_reset_count == resets_before + 1, "N 5 -> 1 must recalibrate once");
    require((rsim.top->reconf_mn_reg & 0x100u) != 0u, "N = 1 must set the HVIO bypass bit [8]");
    require(((rsim.top->reconf_mn_reg >> 20) & 0x1FFu) == ((mn_before >> 20) & 0x1FFu),
            "An N-only change must keep M's total in the shared word");
    mgmt_write(0x03, (1u << 16));                    // N = 1, bypassed, with high=low=0
    mgmt_write(0x02, 0);
    require(rsim.top->reconf_reset_count == resets_before + 1,
            "A bypassed N = 1 in another encoding must not recalibrate");

    // 10. Test fes_pll_reconfig_hvio with RECAL_ON_INIT=1 (stage1 cascade startup & ref_ready drop recovery)
    SimEnv r2sim;
    auto mgmt2_write = [&](uint8_t addr, uint32_t data, int max_wait = 1000) {
        r2sim.top->reconf2_address = addr;
        r2sim.top->reconf2_writedata = data;
        r2sim.top->reconf2_write = 1;
        r2sim.top->eval();
        int waited = 0;
        while (r2sim.top->reconf2_waitrequest && waited < max_wait) {
            r2sim.step_ref_cycle();
            ++waited;
            require(r2sim.top->reconf2_protocol_error == 0, "RECAL_ON_INIT protocol error while waiting");
        }
        require(!r2sim.top->reconf2_waitrequest, "reconf2 mgmt_waitrequest timed out");
        r2sim.step_ref_cycle();
        r2sim.top->reconf2_write = 0;
        r2sim.top->eval();
    };

    r2sim.top->rst_n = 1;
    r2sim.top->reconf2_reset = 0;
    r2sim.top->reconf2_read = 0;
    r2sim.top->reconf2_write = 0;
    r2sim.top->reconf2_ref_ready = 0;
    for (int i = 0; i < 100; ++i) {
        r2sim.step_ref_cycle();
        require(!r2sim.top->reconf2_init_done && r2sim.top->reconf2_reset_count == 0 && r2sim.top->reconf2_recal_count == 0,
                "RECAL_ON_INIT must hold off init and recalibration while ref_ready=0");
    }

    r2sim.top->reconf2_ref_ready = 1;
    for (int i = 0; i < 3000 && !r2sim.top->reconf2_init_done; ++i) {
        r2sim.step_ref_cycle();
        if (r2sim.top->reconf2_protocol_error) {
            std::cerr << "r2sim error code=" << unsigned(r2sim.top->reconf2_error_code) << " at cycle " << i << "\n";
        }
        require(r2sim.top->reconf2_protocol_error == 0, "RECAL_ON_INIT startup triggered protocol error");
    }
    require(r2sim.top->reconf2_init_done == 1, "RECAL_ON_INIT startup did not reach init_done");
    require(r2sim.top->reconf2_reset_count == 1 && r2sim.top->reconf2_recal_count == 1,
            "RECAL_ON_INIT startup must assert 1 full reset and 1 recalibration");
    require(r2sim.top->reconf2_sim_locked == 1 && r2sim.top->reconf2_lock_timeout == 0,
            "RECAL_ON_INIT PLL must lock cleanly after startup recalibration");
    require((r2sim.top->reconf2_recal_en_reg & 0x4000u) == 0u,
            "RECAL_ON_INIT must withdraw 0x48[14] permit_cal after startup relock");
    require(r2sim.top->reconf2_c0_reg == 0x94C00C2Au, "RECAL_ON_INIT initial C0 shadow mismatch");

    // 10c. Subsequent PAL K-profile retune still works after startup recalibration
    mgmt2_write(0x00, 0);
    mgmt2_write(0x07, 2201376898u);
    mgmt2_write(0x02, 0);
    require(r2sim.top->reconf2_protocol_error == 0 && r2sim.top->reconf2_active_profile == 1,
            "RECAL_ON_INIT PAL retune failed");
    require(r2sim.top->reconf2_reset_count == 2 && r2sim.top->reconf2_recal_count == 2,
            "RECAL_ON_INIT PAL retune must reset and recalibrate once");
    require(r2sim.top->reconf2_c0_reg == 0x84400C09u && r2sim.top->reconf2_c2_reg == 0x11400C22u,
            "RECAL_ON_INIT PAL C0/C2 mismatch");

    // 10d. Dropping and restoring ref_ready re-triggers startup recalibration cleanly
    r2sim.top->reconf2_ref_ready = 0;
    for (int i = 0; i < 20; ++i) r2sim.step_ref_cycle();
    require(r2sim.top->reconf2_init_done == 0, "RECAL_ON_INIT must drop init_done when ref_ready drops");
    r2sim.top->reconf2_ref_ready = 1;
    for (int i = 0; i < 2000 && !r2sim.top->reconf2_init_done; ++i) {
        r2sim.step_ref_cycle();
        require(r2sim.top->reconf2_protocol_error == 0, "RECAL_ON_INIT recovery triggered protocol error");
    }
    require(r2sim.top->reconf2_init_done == 1 && r2sim.top->reconf2_sim_locked == 1,
            "RECAL_ON_INIT recovery did not reach init_done + locked");
    require(r2sim.top->reconf2_reset_count == 3 && r2sim.top->reconf2_recal_count == 3,
            "RECAL_ON_INIT recovery must reset and recalibrate once");

    // 10e. A PLL that finds its lock again by itself is left alone
    r2sim.top->reconf2_unlock = 1;
    for (int i = 0; i < 400; ++i) r2sim.step_ref_cycle();
    r2sim.top->reconf2_unlock = 0;
    for (int i = 0; i < 1000; ++i) {
        r2sim.step_ref_cycle();
        require(r2sim.top->reconf2_init_done == 1 && r2sim.top->reconf2_recal_count == 3,
                "A lock lost for less than LOCK_TIMEOUT_CYCLES must not recalibrate");
    }

    // 10f. One that does not is recalibrated, again and again until it locks
    r2sim.top->reconf2_unlock = 1;
    for (int i = 0; i < 4000 && r2sim.top->reconf2_recal_count < 6; ++i) {
        r2sim.step_ref_cycle();
        require(r2sim.top->reconf2_recal_count == 3 || !r2sim.top->reconf2_init_done,
                "init_done must stay low until the PLL has its lock again");
    }
    require(r2sim.top->reconf2_recal_count == 6 && r2sim.top->reconf2_lock_timeout == 1,
            "A lost lock must be recalibrated until it is back");
    r2sim.top->reconf2_unlock = 0;
    for (int i = 0; i < 1000 && !r2sim.top->reconf2_init_done; ++i) r2sim.step_ref_cycle();
    require(r2sim.top->reconf2_init_done == 1 && r2sim.top->reconf2_sim_locked == 1 &&
            r2sim.top->reconf2_lock_timeout == 0, "The recalibration that locks must end the attempts");
    require(r2sim.top->reconf2_protocol_error == 0, "Recalibrating a lost lock triggered protocol error");
    require((r2sim.top->reconf2_recal_en_reg & 0x4000u) == 0u, "permit_cal must be withdrawn after the lock is back");
    require(r2sim.top->reconf2_c0_reg == 0x84400C09u && r2sim.top->reconf2_c2_reg == 0x11400C22u,
            "Recalibrating a lost lock must keep the retuned counters");

    // 10g. Whichever write of the start gets lost, the PLL ends up locked
    const char *start_writes[] = {"enable", "status clear", "reset", "end of reset", "permit", "request"};
    for (unsigned lost = 1; lost <= 6; ++lost) {
        SimEnv lsim;
        lsim.top->reconf2_lose_at = lost;
        lsim.top->rst_n = 1;
        lsim.top->reconf2_reset = 0;
        lsim.top->reconf2_ref_ready = 1;
        for (int i = 0; i < 4000 && !lsim.top->reconf2_init_done; ++i) lsim.step_ref_cycle();
        const bool ok = lsim.top->reconf2_init_done && lsim.top->reconf2_sim_locked &&
                        !lsim.top->reconf2_lock_timeout && !lsim.top->reconf2_protocol_error &&
                        (lsim.top->reconf2_recal_en_reg & 0x4000u) == 0u;
        if (!ok) std::cerr << "lost write: " << start_writes[lost - 1] << "\n";
        require(ok, "A start that loses a write must be repeated until the PLL locks");
    }

    // 10h. A retune's recalibration as well, and the core's start write waits for the lock
    for (unsigned lost = 1; lost <= 4; ++lost) {
        SimEnv lsim;
        auto lwrite = [&](uint8_t addr, uint32_t data) {
            lsim.top->reconf_address = addr;
            lsim.top->reconf_writedata = data;
            lsim.top->reconf_write = 1;
            lsim.top->eval();
            for (int i = 0; i < 4000 && lsim.top->reconf_waitrequest; ++i) lsim.step_ref_cycle();
            require(!lsim.top->reconf_waitrequest, "A retune that loses a write must still end");
            lsim.step_ref_cycle();
            lsim.top->reconf_write = 0;
            lsim.top->eval();
        };
        lsim.top->rst_n = 1;
        lsim.top->reconf_reset = 0;
        lsim.top->pll1_locked = 1;
        for (int i = 0; i < 2000 && !lsim.top->reconf_init_done; ++i) lsim.step_ref_cycle();
        // The PAL profile writes the status clear, N/M and three counters, then
        // the reset, its end, the permit and the request.
        lsim.top->reconf_lose_at = lsim.top->reconf_writes_seen + 5 + lost;
        lwrite(0x07, 2201376898u);
        lwrite(0x02, 0);
        const bool ok = lsim.top->reconf_sim_locked && !lsim.top->reconf_lock_timeout &&
                        !lsim.top->reconf_protocol_error && lsim.top->reconf_recal_count == 1 &&
                        lsim.top->reconf_c0_reg == 0x84400C09u && lsim.top->reconf_c2_reg == 0x11400C22u;
        if (!ok) std::cerr << "lost write of the retune: " << start_writes[1 + lost] << "\n";
        require(ok, "A retune that loses a write must recalibrate until the PLL locks");
    }

    std::cout << "PASS: clock_unit_top (cascade, HVIO AVL DPS, C-div mod, reconfig bridge, native DPS, freq meter)\n";
    return 0;
}
