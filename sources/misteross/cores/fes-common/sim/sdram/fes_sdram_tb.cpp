// SPDX-License-Identifier: GPL-2.0-or-later
// Drives fes_sdram_bench and checks every read against a scoreboard.
//
// Build-time defines (from scripts/sim_fes_sdram.py): BURST, ADDR_W, CS_COUNT,
// ROW_W, COL_W, BANK_W, REFI_CYCLES, CLK_KHZ; and STEPS, the steps a clock is
// cut into, with CAP_STEP, the step after clk's rising edge at which cap_clk
// rises (1 to STEPS; STEPS is with clk). step_clk has an edge every step.
// Plusargs: +expect=pass|violation|mismatch|outside  +fault=N  +fault_chip=N  +ops=N
// +window_period=P +window_len=L: refresh_allow is high L clocks in every P
// (default: always high). "outside" expects a refresh started outside them.
//
// Phases: address-bit walk (aliasing), random mixed traffic with partial byte
// enables over hot and cold addresses, sequential write/read streams (timed),
// random reads (timed), an idle stretch of several refresh intervals, stop
// under load with drain, and a final read-back of everything written.
#include "Vfes_sdram_bench.h"
#include "verilated.h"

#include <cinttypes>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <random>
#include <string>
#include <unordered_map>
#include <vector>

static Vfes_sdram_bench *top;
static uint64_t cycles = 0;
static std::unordered_map<uint64_t, uint16_t> shadow;
struct Pending { uint32_t addr; uint16_t expect[8]; uint64_t issued; };
static std::deque<Pending> pending;
static uint64_t reads_done = 0, writes_acked = 0, mismatches = 0, accepted = 0;
static uint64_t lost = 0;

static uint16_t shadow_get(uint64_t hw) {
    auto it = shadow.find(hw);
    return it == shadow.end() ? 0 : it->second;
}

static void check_read() {
    if (!top->rd_valid) return;
    if (pending.empty()) {
        std::printf("FAIL unsolicited read data at cycle %" PRIu64 "\n", cycles);
        ++mismatches;
        return;
    }
    Pending p = pending.front();
    pending.pop_front();
    ++reads_done;
    for (int beat = 0; beat < BURST; ++beat) {
        uint16_t got = (top->rd_data[beat / 2] >> (16 * (beat & 1))) & 0xffff;
        if (got != p.expect[beat]) {
            if (mismatches < 8)
                std::printf("MISMATCH addr %08x beat %d expect %04x got %04x cycle %" PRIu64 "\n",
                            p.addr, beat, p.expect[beat], got, cycles);
            ++mismatches;
        }
    }
}

#ifndef STEPS
#define STEPS 2
#endif
#ifndef CAP_STEP
#define CAP_STEP (STEPS / 2)
#endif
static_assert(STEPS >= 2 && STEPS % 2 == 0, "STEPS is even");
static_assert(CAP_STEP >= 1 && CAP_STEP <= STEPS, "CAP_STEP is a step of the clock");
static int step = 0;  // Steps since clk's last rising edge.

// One step of the grid: clk high for the first half clock after its rising
// edge, cap_clk high for the half clock from CAP_STEP.
static void advance() {
    step = step % STEPS + 1;
    top->step_clk = !top->step_clk;
    top->clk = step == STEPS || step < STEPS / 2;
    top->cap_clk = (step - CAP_STEP + STEPS) % STEPS < STEPS / 2;
    top->eval();
}

// From clk's rising edge to its falling edge, inclusive.
static void fall_half() {
    while (step % STEPS != STEPS / 2) advance();
}

// From clk's falling edge to its rising edge, inclusive.
static void rise_half() {
    while (step != STEPS) advance();
}

// One clock. The request on the inputs is taken if ready is high before the edge.
static uint64_t window_period = 0, window_len = 0;
static bool tick() {
    // refresh_allow: high for window_len clocks of every window_period.
    top->refresh_allow = window_period ? cycles % window_period < window_len : 1;
    fall_half();
    bool take = top->req_valid && top->req_ready;
    bool w = top->req_write;
    uint32_t addr = top->req_addr;
    uint16_t data[8];
    uint16_t be = top->req_be;
    for (int beat = 0; beat < BURST; ++beat)
        data[beat] = (top->req_wdata[beat / 2] >> (16 * (beat & 1))) & 0xffff;
    rise_half();
    ++cycles;
    if (take) {
        ++accepted;
        if (w) {
            for (int beat = 0; beat < BURST; ++beat) {
                uint64_t hw = uint64_t(addr) * BURST + beat;
                uint16_t v = shadow_get(hw);
                if (be & (1u << (2 * beat))) v = (v & 0xff00) | (data[beat] & 0x00ff);
                if (be & (2u << (2 * beat))) v = (v & 0x00ff) | (data[beat] & 0xff00);
                shadow[hw] = v;
            }
        } else {
            Pending p;
            p.addr = addr;
            p.issued = cycles;
            for (int beat = 0; beat < BURST; ++beat)
                p.expect[beat] = shadow_get(uint64_t(addr) * BURST + beat);
            pending.push_back(p);
        }
    }
    check_read();
    if (top->wr_ack) ++writes_acked;
    if (!pending.empty() && cycles - pending.front().issued > 2000) {
        std::printf("FAIL read lost: addr %08x\n", pending.front().addr);
        pending.pop_front();
        ++lost;
    }
    return take;
}

static void idle(uint64_t n) {
    top->req_valid = 0;
    for (uint64_t i = 0; i < n; ++i) tick();
}

static void drain() {
    top->req_valid = 0;
    uint64_t limit = cycles + 100000;
    while ((top->busy || !pending.empty()) && cycles < limit) tick();
    if (top->busy || !pending.empty()) {
        std::printf("FAIL controller did not drain\n");
        ++lost;
    }
}

static void request(bool write, uint32_t addr, const uint16_t *data, uint16_t be) {
    top->req_valid = 1;
    top->req_write = write;
    top->req_addr = addr;
    for (int i = 0; i < 4; ++i) top->req_wdata[i] = 0;
    for (int beat = 0; beat < BURST; ++beat)
        top->req_wdata[beat / 2] |= uint32_t(data ? data[beat] : 0) << (16 * (beat & 1));
    top->req_be = be;
    uint64_t limit = cycles + 100000;
    while (!tick()) {
        if (cycles > limit) {
            std::printf("FAIL request never accepted\n");
            std::exit(1);
        }
    }
    top->req_valid = 0;
}

static const uint32_t ADDR_MASK = (ADDR_W >= 32) ? 0xffffffffu : ((1u << ADDR_W) - 1);
static const uint16_t FULL_BE = uint16_t((1u << (2 * BURST)) - 1);

static uint16_t pattern(uint32_t addr, int beat, uint32_t salt) {
    uint32_t x = addr * 2654435761u + uint32_t(beat) * 40503u + salt * 97u;
    x ^= x >> 13;
    return uint16_t(x ^ (x >> 16));
}

static void write_pattern(uint32_t addr, uint32_t salt) {
    uint16_t d[8];
    for (int beat = 0; beat < BURST; ++beat) d[beat] = pattern(addr, beat, salt);
    request(true, addr, d, FULL_BE);
}

static bool write_command_pending() {
    return top->pin_cs_n != ((1u << CS_COUNT) - 1) && top->pin_ras_n &&
           !top->pin_cas_n && !top->pin_we_n && top->pin_dq_oe;
}

static bool reset_pins_safe() {
    return top->pin_cs_n == ((1u << CS_COUNT) - 1) && top->pin_ras_n &&
           top->pin_cas_n && top->pin_we_n && !top->pin_dq_oe && top->pin_dqm == 3;
}

// Reset reaches fes_sdram as a synchronous input. Asserted in either half of
// the clock with a WRITE on the pins, the chip samples that WRITE once, at its
// own edge (it was issued before reset); the next rising clk deselects the
// chips, releases DQ and masks any rest of the burst with DQM; and no further
// column command reaches the chip until the controller comes out of reset.
static bool reset_mid_write(const std::string &phase) {
#if DE25_PHY
    uint16_t data[8] = {0x5a3c, 0x96e1, 0x17b4, 0xc802, 0, 0, 0, 0};
    request(true, 0, data, FULL_BE);
    uint64_t limit = cycles + 100000;
    while (!write_command_pending() && cycles < limit) tick();
    if (!write_command_pending()) {
        std::printf("FAIL reset test never reached a pending WRITE\n");
        return false;
    }
    // tick() ends with clk high: the WRITE is on the pins and the chip
    // samples it on the next falling clk edge.
    uint32_t columns_before = top->columns;
    if (phase == "low") {
        fall_half();
        top->reset = 1;
        top->eval();
    } else {
        top->reset = 1;
        top->eval();
        fall_half();
    }
    if (top->columns != columns_before + 1) {
        std::printf("FAIL reset test the issued WRITE was not sampled once at its edge\n");
        return false;
    }
    rise_half();
    if (!reset_pins_safe()) {
        std::printf("FAIL reset test pins not safe at the first rising clk after assertion\n");
        return false;
    }
    for (int i = 0; i < 16; ++i) {
        tick();
        if (!reset_pins_safe() || top->columns != columns_before + 1) {
            std::printf("FAIL reset test a command reached the chip during reset\n");
            return false;
        }
    }
    top->reset = 0;
    uint64_t start = cycles;
    while (!top->ready && cycles < start + 50000000) tick();
    if (!top->ready) {
        std::printf("FAIL reset test controller never became ready again\n");
        return false;
    }
    std::printf("RESET PASS phase=%s pins_safe=1 columns=%u\n", phase.c_str(), top->columns);
    return true;
#else
    (void)phase;
    std::printf("FAIL reset test requested without DE25 PHY\n");
    return false;
#endif
}

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    std::string expect = "pass";
    std::string reset_test;
    int fault = 0, fault_chip = 0;
    uint64_t ops = 20000;
    for (int i = 1; i < argc; ++i) {
        if (!std::strncmp(argv[i], "+expect=", 8)) expect = argv[i] + 8;
        else if (!std::strncmp(argv[i], "+fault=", 7)) fault = std::atoi(argv[i] + 7);
        else if (!std::strncmp(argv[i], "+fault_chip=", 12)) fault_chip = std::atoi(argv[i] + 12);
        else if (!std::strncmp(argv[i], "+ops=", 5)) ops = std::strtoull(argv[i] + 5, nullptr, 10);
        else if (!std::strncmp(argv[i], "+reset_test=", 12)) reset_test = argv[i] + 12;
        else if (!std::strncmp(argv[i], "+window_period=", 15)) window_period = std::strtoull(argv[i] + 15, nullptr, 10);
        else if (!std::strncmp(argv[i], "+window_len=", 12)) window_len = std::strtoull(argv[i] + 12, nullptr, 10);
    }
    top = new Vfes_sdram_bench;
    top->fault = fault;
    top->fault_chip = fault_chip;
    top->reset = 1;
    top->stop = 0;
    top->req_valid = 0;
    for (int i = 0; i < 4; ++i) tick();
    top->reset = 0;
    uint64_t start = cycles;
    while (!top->ready && cycles < start + 50000000) tick();
    if (!top->ready) {
        std::printf("FAIL controller never became ready\n");
        return 1;
    }
    if (!reset_test.empty()) {
        bool ok = (reset_test == "high" || reset_test == "low") && reset_mid_write(reset_test);
        top->final();
        delete top;
        return ok ? 0 : 1;
    }
    uint64_t init_cycles = cycles - start;
    std::mt19937 rng(12345 + fault * 7);

    // 1. Address-bit walk: every address bit distinguishes two locations.
    write_pattern(0, 1);
    for (int bit = 0; bit < ADDR_W; ++bit) write_pattern(1u << bit, 1);
    for (int bit = -1; bit < ADDR_W; ++bit) request(false, bit < 0 ? 0 : 1u << bit, nullptr, 0);
    drain();

    // 2. Random mixed traffic. Hot addresses share rows (hits and conflicts).
    std::vector<uint32_t> hot;
    for (int i = 0; i < 64; ++i) hot.push_back(rng() & ADDR_MASK);
    for (uint64_t i = 0; i < ops; ++i) {
        uint32_t r = rng();
        uint32_t addr;
        switch (r & 3) {
        case 0: addr = hot[(r >> 2) & 63]; break;
        case 1: addr = (hot[(r >> 2) & 63] + ((r >> 8) & 7)) & ADDR_MASK; break;
        case 2: addr = hot[(r >> 2) & 63] ^ (1u << ((r >> 8) % ADDR_W)); break;
        default: addr = rng() & ADDR_MASK; break;
        }
        bool w = (r >> 12) & 1;
        if (w) {
            uint16_t d[8];
            for (int beat = 0; beat < BURST; ++beat) d[beat] = rng();
            uint16_t be = (r >> 13) & 1 ? FULL_BE : uint16_t(rng() & FULL_BE);
            request(true, addr, d, be);
        } else {
            request(false, addr, nullptr, 0);
        }
        // Occasional gaps let refresh and row closing happen between requests.
        if (((r >> 20) & 63) == 0) idle((r >> 26) * 8);
    }
    drain();

    // 3. Sequential streams, back to back.
    const uint32_t stream = 4096, base = 0x100 & ADDR_MASK;
    uint64_t t0 = cycles;
    for (uint32_t i = 0; i < stream; ++i) write_pattern((base + i) & ADDR_MASK, 3);
    drain();
    uint64_t write_cycles = cycles - t0;
    t0 = cycles;
    for (uint32_t i = 0; i < stream; ++i) request(false, (base + i) & ADDR_MASK, nullptr, 0);
    drain();
    uint64_t read_cycles = cycles - t0;
    t0 = cycles;
    for (uint32_t i = 0; i < stream; ++i) request(false, rng() & ADDR_MASK, nullptr, 0);
    drain();
    uint64_t random_cycles = cycles - t0;

    // 4. Idle across several refresh intervals.
    idle(uint64_t(REFI_CYCLES) * 12);

    // 5. Stop under load: accepted requests finish, nothing new is taken.
    for (int i = 0; i < 6; ++i) {
        top->req_valid = 1;
        top->req_write = i & 1;
        top->req_addr = (hot[i] + 1) & ADDR_MASK;
        top->req_be = FULL_BE;
        tick();
    }
    top->stop = 1;
    top->req_valid = 1;
    for (int i = 0; i < 200; ++i) {
        fall_half();
        if (top->req_ready) {
            std::printf("FAIL ready while stopped\n");
            ++lost;
        }
        tick();
    }
    top->req_valid = 0;
    drain();
    top->stop = 0;

    // 6. Read back everything the scoreboard holds.
    std::vector<uint32_t> written;
    for (auto &kv : shadow)
        if (kv.first % BURST == 0) written.push_back(uint32_t(kv.first / BURST));
    for (uint32_t addr : written) request(false, addr, nullptr, 0);
    drain();

    uint64_t violations = top->violations;
    double mhz = CLK_KHZ / 1000.0;
    double bytes = double(stream) * BURST * 2;
    std::printf("RESULT mhz=%.3f burst=%d init_cycles=%" PRIu64 " accepted=%" PRIu64
                " reads=%" PRIu64 " writes=%" PRIu64 " refreshes=%u activates=%u columns=%u"
                " violations=%" PRIu64 " mismatches=%" PRIu64 " lost=%" PRIu64 " refresh_outside=%u"
                " seq_write_mbs=%.1f seq_read_mbs=%.1f random_read_mbs=%.1f\n",
                mhz, BURST, init_cycles, accepted, reads_done, writes_acked, top->refreshes,
                top->activates, top->columns, violations, mismatches, lost, top->refresh_outside,
                bytes * mhz / write_cycles, bytes * mhz / read_cycles, bytes * mhz / random_cycles);
    bool ok;
    if (expect == "pass") ok = violations == 0 && mismatches == 0 && lost == 0 && top->refresh_outside == 0;
    else if (expect == "outside") ok = violations == 0 && mismatches == 0 && lost == 0 && top->refresh_outside > 0;
    else if (expect == "violation") ok = violations > 0;
    else if (expect == "mismatch") ok = violations == 0 && mismatches > 0;
    else ok = false;
    std::printf("%s expect=%s fault=%d\n", ok ? "PASS" : "FAIL", expect.c_str(), fault);
    top->final();
    delete top;
    return ok ? 0 : 1;
}
