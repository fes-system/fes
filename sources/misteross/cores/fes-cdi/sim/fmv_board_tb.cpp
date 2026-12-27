// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_board's decode of the slot: processor cycles at random addresses
// in and around each of its parts (the extension RAM, the latches, the
// registers, the ROM, the board's RAM before and after GCR's write, and
// what nothing answers), words and bytes, reads and writes, and the level 4
// acknowledge; the board's memories answer late at random. Checks, per
// cycle: a bus error exactly where nothing answers, the memories asked
// exactly for their own cycles (as they came) and their data given back,
// a ROM write taken and dropped, the latches as written, the vector.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_fmv_board.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}
uint32_t noise = 490;
uint32_t rnd() { noise = noise * 1664525u + 1013904223u; return noise >> 8; }
int range(int lo, int hi) { return lo + int(rnd() % uint32_t(hi - lo + 1)); }
bool chance(int n) { return rnd() % uint32_t(n) == 0; }

enum Part { EXT, LATCH, REGS, ROM, RAM, NONE };
Part part_of(uint32_t a) {
    if (a >= 0xD00000 && a <= 0xDFFFFF) return EXT;
    if (a >= 0xE01000 && a <= 0xE01007) return LATCH;
    if (a >= 0xE04000 && a <= 0xE07FFF) return REGS;
    if (a >= 0xE40000 && a <= 0xE5FFFF) return ROM;
    if (a >= 0xE80000 && a <= 0xEFFFFF) return RAM;
    return NONE;
}
uint32_t pick() {
    // Each part's edges and insides, and the gaps between.
    static const uint32_t edges[] = {0xD00000, 0xDFFFFF, 0xE01000, 0xE01007, 0xE04000, 0xE07FFF, 0xE40000, 0xE5FFFF, 0xE80000, 0xEFFFFF};
    uint32_t a = chance(2) ? edges[rnd() % 10] + uint32_t(range(-2, 2)) : 0x800000 + (rnd() & 0x7FFFFF);
    if (chance(3)) a = 0xE00000 + (rnd() & 0xFFFFF);
    return a & 0xFFFFFF;
}

} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Vcdi_fmv_board top;
    auto tick = [&]() { top.clk = 1; top.eval(); top.clk = 0; top.eval(); };
    top.reset = 1; top.slot_req = 0; top.mem_ack = 0; top.rd_ack = 0; top.rd_valid = 0; top.wr_ack = 0;
    top.a_in_ready = 1; top.a_set = 0; top.a_avr = 0; top.a_current = 0; top.a_drained = 1; top.slot_dack = 0; top.slot_dtc = 0;
    top.pixel_ce = 0; top.hblank = 1; top.vblank = 1; top.vsync = 0; top.ext_video = 0; top.win_rd_ack = 0; top.win_rd_valid = 0;
    for (int k = 0; k < 3; ++k) tick();
    top.reset = 0; top.eval();
    for (int k = 0; k < 8200; ++k) tick();     // (the registers' storage clears after a reset)

    uint8_t latch[8] = {}; bool latch_known[8] = {};
    bool ram_on = false; unsigned vector = 0;
    long n[6] = {}, errs = 0, iacks = 0, bad_err = 0, bad_mem = 0, bad_data = 0, bad_vec = 0;
    for (int c = 0; c < 20000; ++c) {
        const bool iack = chance(30);
        uint32_t a = iack ? 0 : pick();
        bool we = chance(2), word = !chance(3);
        if (word) a &= ~1u;
        uint16_t wdata = uint16_t(rnd());
        // Now and then: GCR (the RAM on), or ICR (a vector).
        if (!iack && chance(200)) { a = 0xE040DA; we = true; word = true; }
        if (!iack && chance(100)) { a = 0xE040DC; we = true; word = true; wdata = uint16_t(range(0, 255) << 3); }
        const Part p = iack ? NONE : part_of(a);
        const bool mem = !iack && (p == EXT || (p == RAM && ram_on) || (p == ROM && !we));
        const bool err = !iack && (p == NONE || (p == RAM && !ram_on));
        top.slot_req = 1; top.slot_iack = iack; top.slot_we = we; top.slot_word = word; top.slot_addr = a; top.slot_wdata = wdata;
        const uint16_t mem_data = uint16_t(rnd());
        const int mem_delay = range(0, 6);
        int waited = 0, asked = 0; bool done = false; uint16_t got = 0; bool got_err = false;
        while (!done && waited < 200) {
            top.mem_ack = 0; top.mem_rdata = 0x5A5A;
            top.eval();
            if (top.mem_req) {
                ++asked;
                if (!(top.mem_addr == a && bool(top.mem_we) == we && bool(top.mem_word) == word && (!we || top.mem_wdata == wdata)) && ++bad_mem <= 5)
                    std::printf("     mem cycle at %06x not as it came\n", a);
                if (asked > mem_delay) { top.mem_ack = 1; top.mem_rdata = mem_data; top.eval(); }
            }
            if (top.slot_ack) { done = true; got = top.slot_rdata; got_err = top.slot_err; }
            tick(); ++waited;
        }
        top.slot_req = 0; top.eval(); tick();
        if (!done) { std::printf("     cycle at %06x never answered\n", a); ++bad_err; continue; }
        if (iack) { ++iacks; if ((got & 0xff) != vector && ++bad_vec <= 5) std::printf("     vector %02x, expected %02x\n", got & 0xff, vector); continue; }
        ++n[p];
        if (got_err) ++errs;
        if (got_err != err && ++bad_err <= 5) std::printf("     %06x (part %d, ram %d): error %d, expected %d\n", a, int(p), int(ram_on), int(got_err), int(err));
        if (bool(asked) != mem && ++bad_mem <= 5) std::printf("     %06x (part %d): memory asked %d, expected %d\n", a, int(p), asked, int(mem));
        if (mem && !we && got != mem_data && ++bad_data <= 5) std::printf("     %06x read %04x, memory gave %04x\n", a, got, mem_data);
        if (p == LATCH) {
            const unsigned k = a & 7;
            if (we) { latch[k] = uint8_t(wdata); latch_known[k] = true; }
            else if (latch_known[k] && got != latch[k] && ++bad_data <= 5) std::printf("     latch %u read %04x, written %02x\n", k, got, latch[k]);
        }
        if (p == REGS && we && (a & ~1u) == 0xE040DA) ram_on = true;
        if (p == REGS && we && word && a == 0xE040DC) vector = (wdata >> 3) & 0xff;
    }
    // Channel 2 reading the board's own extension RAM into the audio's queue (hC0 bit 15 clear, h200 bit 15
    // set): the word is the board's own read data, taken in the clock the board acknowledges it.
    auto simple = [&](uint32_t a, uint16_t d) {
        top.slot_req = 1; top.slot_iack = 0; top.slot_we = 1; top.slot_word = 1; top.slot_addr = a; top.slot_wdata = d;
        for (int k = 0; k < 2000; ++k) { top.mem_ack = 0; top.eval(); const bool a2 = top.slot_ack; tick(); if (a2) break; }
        top.slot_req = 0; top.eval(); tick();
    };
    simple(0xE040C0, 0x0000); simple(0xE04200, 0x8000);
    for (int k = 0; k < 400; ++k) tick();        // (what the random cycles queued goes out)
    std::vector<uint8_t> want, got;
    long dma_words = 0, bad_dma = 0;
    for (int w = 0; w < 3000; ++w) {
        int spins = 0;
        top.mem_ack = 0; top.eval();
        while (!top.slot_dreq && spins < 5000) { top.a_in_ready = chance(3); top.eval(); if (top.a_in_valid && top.a_in_ready) got.push_back(top.a_in_data); tick(); top.eval(); ++spins; }
        if (!top.slot_dreq) { ++bad_dma; break; }
        const uint32_t a = 0xD00000 + uint32_t(w) * 2;
        const uint16_t d = uint16_t(rnd());
        top.slot_req = 1; top.slot_iack = 0; top.slot_we = 0; top.slot_word = 1; top.slot_addr = a; top.slot_dack = 1;
        const int delay = range(0, 4); int asked = 0;
        for (int k = 0; k < 200; ++k) {
            top.mem_ack = 0; top.slot_dtc = 0; top.a_in_ready = chance(3); top.eval();
            if (top.mem_req && ++asked > delay) { top.mem_ack = 1; top.mem_rdata = d; top.eval(); top.slot_dtc = top.slot_ack; top.slot_ddata = top.slot_rdata; top.eval(); }
            if (top.a_in_valid && top.a_in_ready) got.push_back(top.a_in_data);
            const bool done = top.slot_ack;
            tick();
            if (done) break;
        }
        top.slot_req = 0; top.slot_dack = 0; top.slot_dtc = 0; top.mem_ack = 0;
        want.push_back(uint8_t(d >> 8)); want.push_back(uint8_t(d)); ++dma_words;
    }
    for (int k = 0; k < 200; ++k) { top.a_in_ready = 1; top.eval(); if (top.a_in_valid) got.push_back(top.a_in_data); tick(); }
    check("channel 2 from the board's own RAM: each word taken in the acknowledge's clock, in order",
          bad_dma == 0 && got == want && !top.overrun, std::to_string(got.size()) + " bytes of " + std::to_string(want.size()));
    std::printf("     %ld DMA words read from the extension RAM\n", dma_words);
    std::printf("     cycles: extension RAM %ld, latches %ld, registers %ld, ROM %ld, RAM %ld, nothing %ld; %ld bus errors, %ld acknowledges\n",
                n[EXT], n[LATCH], n[REGS], n[ROM], n[RAM], n[NONE], errs, iacks);
    check("a bus error exactly where nothing answers (and at the RAM before GCR)", bad_err == 0, std::to_string(bad_err));
    check("the memories asked for their own cycles, as they came", bad_mem == 0, std::to_string(bad_mem));
    check("the memories' data and the latches' given back", bad_data == 0, std::to_string(bad_data));
    check("the level 4 vector from ICR", bad_vec == 0, std::to_string(bad_vec));
    check("the bench covered every part", n[EXT] > 100 && n[LATCH] > 100 && n[REGS] > 100 && n[ROM] > 100 && n[RAM] > 100 && n[NONE] > 100 && iacks > 100);
    return failures ? 1 : 0;
}
