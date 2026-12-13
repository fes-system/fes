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

    std::cout << "PASS: clock_unit_top (cascade, HVIO AVL DPS, C-div mod, native DPS, freq meter)\n";
    return 0;
}
