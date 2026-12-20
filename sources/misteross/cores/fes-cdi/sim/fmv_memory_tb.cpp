// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_fmv_memory: the FMV board's memories as one stream of halfword
// requests. cdi_memory's board port is a model here: taken when it is
// ready (at random), reads' words back in order after a latency at random,
// at most one a clock, from a memory whose every halfword is known. The
// board's ports ask at random: processor cycles in the extension RAM, the
// board's RAM and its ROM (bytes and words, some with the request held a
// clock past the acknowledge, as the slot may), the window's and the
// decoder's read bursts, the decoder's writes; with resets now and then.
//
// Checked: each request reaches the port as asked, at the address the map
// gives, with the byte lanes and data; each read's words go to whoever
// asked, in order, with the word the memory had; the processor's read
// gives its byte or word; the window's burst goes before the decoder's;
// and every request is answered in time.
//
// Prints PASS <name> or FAIL <name>: <detail>; exits 1 on a failure.
#include "Vcdi_fmv_memory.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <deque>
#include <map>
#include <random>
#include <string>

namespace {

int failures = 0;
void check(const std::string &name, bool ok, const std::string &detail = "") {
    if (ok) std::printf("PASS %s\n", name.c_str());
    else { std::printf("FAIL %s: %s\n", name.c_str(), detail.c_str()); ++failures; }
}

std::mt19937 rng(20261220);
unsigned pick(unsigned n) { return rng() % n; }
bool chance(unsigned n) { return pick(n) == 0; }

struct Port {                                 // cdi_memory's board port
    std::map<uint32_t, uint16_t> mem;
    struct Back { uint32_t addr; uint16_t data; uint64_t due; };
    std::deque<Back> back;
    uint16_t read(uint32_t a) {
        auto it = mem.find(a);
        return it != mem.end() ? it->second : uint16_t(a * 0x9E37u ^ a >> 7);
    }
};

struct Burst { bool on = false, acked = false; uint32_t addr = 0; unsigned len = 0, got = 0; uint64_t since = 0; };

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Vcdi_fmv_memory top;
    Port port;
    uint64_t now = 0;
    unsigned bad_route = 0, bad_data = 0, bad_addr = 0, bad_cpu = 0, bad_order = 0, slow = 0, stray = 0;
    unsigned cpu_done = 0, cpu_held = 0, win_done = 0, dec_done = 0, wr_done = 0, resets = 0;
    uint64_t worst_cpu = 0, worst_win = 0;
    std::string first;
    auto note = [&](unsigned &count, const std::string &what) {
        if (!count++ && first.empty()) first = what + " at clock " + std::to_string(now);
    };

    // The board's ports.
    struct Cpu { bool on = false, we = false, word = false, acked = false, hold = false; uint32_t addr = 0; uint16_t wdata = 0; uint64_t since = 0; } cpu;
    Burst win, dec;
    struct Write { bool on = false; uint32_t addr = 0; uint16_t data = 0; uint64_t since = 0; } wr;
    unsigned quiet = 0;                      // clocks since a reset with nothing asked
    // What each area is in the region, for the processor's cycles.
    auto region_of = [](uint32_t a) -> uint32_t {
        if ((a >> 20) == 0xD) return (a & 0xFFFFF) >> 1;
        if ((a >> 19) == 0x1D) return 0x80000 + ((a & 0x7FFFF) >> 1);
        return 0xC0000 + ((a & 0x1FFFF) >> 1);
    };

    top.clk = 0; top.reset = 1; top.eval();
    for (int k = 0; k < 4; ++k) { top.clk = 1; top.eval(); top.clk = 0; top.eval(); }
    top.reset = 0;
    constexpr uint64_t CLOCKS = 400000;
    for (now = 0; now < CLOCKS; ++now) {
        const bool resetting = now % 50000 == 49990;
        // ---- Inputs for this clock.
        top.reset = resetting;
        if (resetting) {
            ++resets;
            cpu = Cpu{}; win = Burst{}; dec = Burst{}; wr = Write{};
            quiet = 0;
        }
        if (quiet < 64) ++quiet;
        const bool may_ask = !resetting && quiet >= 64;
        if (may_ask && !cpu.on && chance(40)) {
            cpu.on = true; cpu.acked = false; cpu.since = now;
            cpu.we = chance(2); cpu.word = !chance(3);
            const unsigned area = pick(3);
            uint32_t a = area == 0 ? 0xD00000 + pick(0x100000) : area == 1 ? 0xE80000 + pick(0x80000) : 0xE40000 + pick(0x20000);
            if (cpu.word) a &= ~1u;
            if (area == 2) cpu.we = false;   // the ROM is read only (the board drops its writes itself)
            cpu.addr = a; cpu.wdata = uint16_t(rng()); cpu.hold = chance(2);
        }
        if (may_ask && !win.on && chance(30)) { win = Burst{true, false, 0x100000 + pick(0x1C0000), 1 + pick(15), 0, now}; }
        if (may_ask && !dec.on && chance(20)) { dec = Burst{true, false, 0x100000 + pick(0x1C0000), 1 + pick(15), 0, now}; }
        if (may_ask && !wr.on && chance(3)) { wr = Write{true, 0x100000 + pick(0x1C0000), uint16_t(rng()), now}; }
        top.mem_req = cpu.on && !cpu.acked;
        if (cpu.on && cpu.acked) top.mem_req = cpu.hold;   // a clock past its acknowledge, held or not
        top.mem_we = cpu.we; top.mem_word = cpu.word; top.mem_addr = cpu.addr; top.mem_wdata = cpu.wdata;
        top.win_rd_req = win.on && !win.acked; top.win_rd_addr = win.addr; top.win_rd_len = win.len;
        top.rd_req = dec.on && !dec.acked; top.rd_addr = dec.addr; top.rd_len = dec.len;
        top.wr_req = wr.on; top.wr_addr = wr.addr; top.wr_data = wr.data;
        // The port: ready at random, a word back when its time has come.
        top.brd_ready = !chance(4);
        top.brd_rvalid = 0;
        Port::Back given{};
        if (!port.back.empty() && port.back.front().due <= now) {
            given = port.back.front();
            port.back.pop_front();
            top.brd_rvalid = 1;
            top.brd_rdata = given.data;
        }
        top.eval();

        // ---- What the DUT does this clock.
        if (top.brd_rvalid) {
            const int to = (top.win_rd_valid ? 1 : 0) + (top.rd_valid ? 1 : 0);
            if (to > 1) note(bad_route, "a word to two ports");
            if (top.win_rd_valid) {
                if (!win.on || !win.acked || win.got >= win.len) { if (resets) ++stray; else note(bad_route, "a word the window did not ask for"); }
                else {
                    if (given.addr != ((win.addr + win.got) & 0x3FFFFF)) note(bad_route, "the window given another address's word");
                    if (top.win_rd_data != given.data) note(bad_data, "the window's word changed");
                    if (++win.got == win.len) { ++win_done; worst_win = std::max(worst_win, now - win.since); win.on = false; }
                }
            } else if (top.rd_valid) {
                if (!dec.on || !dec.acked || dec.got >= dec.len) { if (resets) ++stray; else note(bad_route, "a word the decoder did not ask for"); }
                else {
                    if (given.addr != ((dec.addr + dec.got) & 0x3FFFFF)) note(bad_route, "the decoder given another address's word");
                    if (top.rd_data != given.data) note(bad_data, "the decoder's word changed");
                    if (++dec.got == dec.len) { ++dec_done; dec.on = false; }
                }
            }
            // (else the processor's: checked at its acknowledge)
        }
        if (resetting && (top.brd_valid || top.mem_ack || top.rd_ack || top.win_rd_ack || top.wr_ack)) note(bad_addr, "something asked or answered in a reset");
        if (top.rd_ack && top.win_rd_req) note(bad_order, "the decoder's burst before the window's");
        if (top.wr_ack && !(top.brd_valid && top.brd_ready && top.brd_we)) note(bad_addr, "a decoder's write acknowledged but not taken");
        if (top.wr_ack) { ++wr_done; wr.on = false; }
        if (top.win_rd_ack) win.acked = true;
        if (top.rd_ack) dec.acked = true;
        if (top.brd_valid && top.brd_ready) {
            const uint32_t a = top.brd_addr;
            if (top.brd_we) {
                uint16_t v = port.read(a);
                if (top.brd_be & 2) v = uint16_t((v & 0x00FF) | (top.brd_wdata & 0xFF00));
                if (top.brd_be & 1) v = uint16_t((v & 0xFF00) | (top.brd_wdata & 0x00FF));
                port.mem[a] = v;
                if (top.wr_ack) {
                    if (a != (wr.addr & 0x3FFFFF) || top.brd_wdata != wr.data || top.brd_be != 3) note(bad_addr, "a decoder's write not as asked");
                } else {
                    // The processor's write.
                    const uint32_t want = region_of(cpu.addr);
                    const unsigned be = cpu.word ? 3 : cpu.addr & 1 ? 1 : 2;
                    const uint16_t wd = cpu.word ? cpu.wdata : uint16_t((cpu.wdata & 0xFF) * 0x0101);
                    if (!cpu.on || cpu.acked || !cpu.we || a != want || top.brd_be != be || (top.brd_wdata & (be == 3 ? 0xFFFF : be == 2 ? 0xFF00 : 0x00FF)) != (wd & (be == 3 ? 0xFFFF : be == 2 ? 0xFF00 : 0x00FF)))
                        note(bad_cpu, "a processor's write not as asked");
                }
            } else {
                port.back.push_back({a, port.read(a), now + 2 + pick(24)});
                if (top.brd_be != 3) note(bad_addr, "a read with lanes off");
                if (cpu.on && !cpu.acked && !win.on && !dec.on) {
                    // Only the processor can be asking: its address.
                    if (a != region_of(cpu.addr)) note(bad_cpu, "a processor's read at another address");
                }
            }
        }
        if (top.mem_ack) {
            if (!cpu.on || cpu.acked) note(bad_cpu, "an acknowledge no cycle asked for");
            else {
                if (!cpu.we) {
                    const uint16_t w = port.read(region_of(cpu.addr));
                    const uint16_t want = cpu.word ? w : uint16_t(cpu.addr & 1 ? w & 0xFF : w >> 8);
                    if (top.mem_rdata != want) note(bad_cpu, "a processor's read gave another word");
                }
                cpu.acked = true;
                ++cpu_done;
                worst_cpu = std::max(worst_cpu, now - cpu.since);
                if (cpu.hold) ++cpu_held;
            }
        } else if (cpu.on && cpu.acked) cpu.on = false;     // the clock past its acknowledge
        if (cpu.on && !cpu.acked && now - cpu.since > 400) note(slow, "a processor's cycle not answered");
        if (win.on && now - win.since > 2000) note(slow, "a window's burst not answered");
        if (dec.on && now - dec.since > 20000) note(slow, "a decoder's burst not answered");
        if (wr.on && now - wr.since > 20000) note(slow, "a decoder's write not taken");

        top.clk = 1; top.eval(); top.clk = 0; top.eval();
    }
    std::printf("     %u processor cycles (%u held past the acknowledge), %u window bursts, %u decoder bursts, %u writes, %u resets, %u words after a reset; slowest processor cycle %llu clocks, window burst %llu\n",
                cpu_done, cpu_held, win_done, dec_done, wr_done, resets, stray, (unsigned long long)worst_cpu, (unsigned long long)worst_win);
    if (!first.empty()) std::printf("     first: %s\n", first.c_str());
    check("enough of each kind", cpu_done > 2000 && cpu_held > 500 && win_done > 2000 && dec_done > 2000 && wr_done > 10000 && resets >= 7,
          "too few");
    check("every word went to whoever asked, from the address asked", bad_route == 0, std::to_string(bad_route));
    check("every word as the memory gave it", bad_data == 0, std::to_string(bad_data));
    check("every decoder write and read as asked", bad_addr == 0, std::to_string(bad_addr));
    check("every processor cycle at its address, with its lanes, data and word", bad_cpu == 0, std::to_string(bad_cpu));
    check("the window's burst never after the decoder's", bad_order == 0, std::to_string(bad_order));
    check("everything answered in time", slow == 0, std::to_string(slow));
    std::printf(failures ? "fmv_memory: %d failures\n" : "fmv_memory: PASS\n", failures);
    return failures ? 1 : 0;
}
