// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_mcd212 on its own: the bench is the bus master and the memories. The
// expected values are the MCD212 data sheet's tables 3-1, 3-2, 4-1, 5-5,
// 5-6 and 9-2 to 9-7.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_mcd212.h"
#include "verilated.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <initializer_list>
#include <deque>
#include <map>
#include <string>
#include <vector>

namespace {

int failures = 0;
// Every bench's channel bursts: ones that cross a DRAM row (table 4-2), and
// ones cut short at a row's end.
unsigned row_crossings = 0, row_ends = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr uint32_t CSR1 = 0x4ffff0, CSR2 = 0x4fffe0, DCR1 = 0x4ffff2, DCR2 = 0x4fffe2;
enum Target { NONE, RAM, ROM, IO, REGISTER, ERROR };

struct Result {
    Target target = NONE;
    unsigned clocks = 0;                   // the clock of the request in which it was answered, from 1
    unsigned bank = 0;
    uint32_t addr = 0;                     // as given to the memory selected
    uint16_t data = 0;
};

struct Fetched {
    uint32_t instr;
    unsigned line;
    bool dca;
    uint64_t clock;
};

struct Part {
    Vcdi_mcd212 top;
    uint64_t clocks = 0;
    // With `keep`, the DRAM holds the words written to it and reads zero
    // elsewhere; without, a read gives a value made from its address.
    bool keep = false;
    // A read's words come one a clock, the first 1 + `slow` clocks after the
    // request is taken.
    unsigned slow = 0, slow_burst = 0;     // slow_burst: more for a request of more than one word
    bool td = false;                       // CSR1W's TD as last written
    struct Due { uint64_t at; uint32_t key; };
    std::deque<Due> due;
    std::map<uint32_t, uint16_t> mem;      // by bank and address in it
    std::vector<Fetched> log[2];           // what each controller carried out
    // The picture as it comes out: a row for each line's unblanked pixels,
    // one entry a pixel_ce, and the last whole field of them.
    using Row = std::vector<uint32_t>;
    Row row;
    std::vector<Row> rows, picture;
    unsigned fields_out = 0, hsync_clocks = 0, vsync_clocks = 0, hsync_last = 0, vsync_last = 0;
    bool hblank_was = true, vsync_was = false, hsync_was = false;
    uint64_t ext_blanked = 0;              // clocks with VSD high in the blanking
    uint64_t cpu_done = 0;
    uint64_t waits = 0;                    // clocks the processor waited for a late word
    // With refresh_clocks, the memory refreshes for that many clocks at
    // every chance ram_refresh gives it; a request taken meanwhile waits.
    unsigned refresh_clocks = 0;
    uint64_t refresh_until = 0, refreshes = 0, window_gap = 0, window_since = 0;

    // With rom_hold, the ROM's word is ready only from the cycle's
    // rom_hold-th clock.
    unsigned rom_hold = 0, rom_held = 0;
    uint64_t rom_waits = 0;
    Part() {
        top.bank1 = top.bank2 = 1;
        top.cs = 1;
    }
    void serve() {
        top.ram_ack = top.io_ack = 0;
        top.eval();
        top.ram_ack = top.ram_req;
        top.io_ack = top.io_cs;
        top.ram_rvalid = !due.empty() && due.front().at <= clocks;
        if (top.ram_rvalid) top.ram_rdata = word(due.front().key);
        top.rom_rdata = uint16_t(0xb000 | (top.rom_addr & 0xfff));
        top.rom_ready = !top.rom_cs || rom_held >= rom_hold;
        top.io_rdata = 0xc000;
        top.eval();
    }
    uint16_t word(uint32_t key) const {
        const auto held = mem.find(key);
        return held != mem.end() ? held->second : keep ? 0 : uint16_t(0xa000 | (key & 0xfff));
    }
    void clock() {
        serve();
        if (top.ram_rvalid) due.pop_front();
        if (top.ram_req && top.ram_ack) {
            const uint32_t key = uint32_t(top.ram_bank) << 24 | (top.ram_addr & ~1u);
            if (top.ram_we) {
                if (keep && top.ram_word) mem[key] = top.wdata;
            } else {
                const unsigned words = td ? 1024 : 512, column = (top.ram_addr >> 1) % words;
                if (column + top.ram_count > words) ++row_crossings;
                if (top.ram_count < 4 && column + top.ram_count == words) ++row_ends;
                const unsigned later = slow + (top.ram_count > 1 ? slow_burst : 0);
                const uint64_t first = std::max<uint64_t>({clocks + 1 + later, refresh_until + 1 + later,
                                                           due.empty() ? 0 : due.back().at + 1});
                for (unsigned k = 0; k < top.ram_count; ++k) due.push_back({first + k, key + 2 * k});
            }
        }
        if (top.ram_refresh) window_since = 0;
        else window_gap = std::max(window_gap, ++window_since);
        if (refresh_clocks && top.ram_refresh && !top.ram_req && clocks >= refresh_until) {
            refresh_until = clocks + 1 + refresh_clocks;
            ++refreshes;
        }
        rom_waits += top.rom_wait;
        const bool in_rom = top.rom_cs && !top.ack;
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        rom_held = in_rom ? rom_held + 1 : 0;
        ++clocks;
        waits += top.ram_wait;
        if (top.instr1_valid) log[0].push_back({top.instr1, top.line, bool(top.instr1_dca), clocks});
        if (top.instr2_valid) log[1].push_back({top.instr2, top.line, bool(top.instr2_dca), clocks});
        // Bit 24: VSD (ext_video) with the pixel.
        if (top.pixel_ce && !top.hblank && !top.vblank)
            row.push_back(uint32_t(top.ext_video) << 24 | uint32_t(top.red) << 16 | uint32_t(top.green) << 8 | top.blue);
        ext_blanked += top.ext_video && (top.hblank || top.vblank);
        if (top.hblank && !hblank_was && !row.empty()) { rows.push_back(row); row.clear(); }
        hblank_was = top.hblank;
        if (top.vsync && !vsync_was) { picture = rows; rows.clear(); ++fields_out; vsync_last = vsync_clocks; vsync_clocks = 0; }
        vsync_was = top.vsync;
        vsync_clocks += top.vsync;
        if (top.hsync && !hsync_was) { hsync_last = hsync_clocks; hsync_clocks = 0; }
        hsync_was = top.hsync;
        hsync_clocks += top.hsync;
    }
    void clock(unsigned n) { while (n--) clock(); }
    void reset() {
        td = false;
        top.reset = 1;
        clock();
        clock();
        top.reset = 0;
    }
    // One bus cycle. The part alone decides when it is answered: the ROM
    // by its count, the DRAM at the end of its system slot.
    Result access(uint32_t addr, bool we, bool word, uint16_t wdata = 0, unsigned limit = 6000) {
        Result r;
        if (we && addr == CSR1) td = wdata & 0x0020;
        top.req = 1;
        top.addr = addr;
        top.we = we;
        top.word = word;
        top.wdata = wdata;
        // A DRAM write is asked for on the first clock of its system slot
        // and answered on the fifth; a read is asked for as soon as the port
        // is free, as one word with the processor's size.
        struct Asked { bool req; unsigned bank; uint32_t addr; };
        std::vector<Asked> asked;
        Asked read{false, 0, 0};
        for (unsigned n = 1; n <= limit; ++n) {
            serve();
            asked.push_back({bool(top.ram_req), top.ram_bank, top.ram_addr});
            if (!we && !read.req && top.ram_req && top.ram_count == 1 && !top.ram_we && bool(top.ram_word) == word)
                read = {true, top.ram_bank, top.ram_addr};
            if (top.ack) {
                const Asked a = !we ? read : n > 4 ? asked[n - 5] : Asked{false, 0, 0};
                r.clocks = n;
                r.target = top.err ? ERROR : a.req ? RAM : top.rom_cs ? ROM : top.io_cs ? IO : REGISTER;
                r.bank = a.bank;
                r.addr = a.req ? a.addr : top.rom_addr;
                r.data = top.rdata;
                clock();
                break;
            }
            clock();
        }
        top.req = 0;
        clock();
        return r;
    }
    void write(uint32_t addr, uint16_t value) { access(addr, true, true, value); }
    uint8_t status(uint32_t addr) { return uint8_t(access(addr + 1, false, false).data); }
    void end_swap() { for (int n = 0; n < 4; ++n) access(2 * n, false, true); }
    void put(uint32_t addr, uint32_t instr) {
        write(addr, uint16_t(instr >> 16));
        write(addr + 2, uint16_t(instr));
    }
    void put(uint32_t addr, std::initializer_list<uint32_t> program) {
        for (uint32_t instr : program) { put(addr, instr); addr += 4; }
    }
    void bytes(uint32_t addr, std::initializer_list<uint8_t> values) {
        for (auto it = values.begin(); it != values.end(); addr += 2) {
            const uint8_t high = *it++;
            write(addr, uint16_t(high << 8 | (it != values.end() ? *it++ : 0)));
        }
    }
    // The picture of a whole field that started after this call: the
    // registers an ICA loads have reached it.
    const std::vector<Row> &shown() {
        const unsigned from = fields_out;
        while (fields_out < from + 3) clock();
        return picture;
    }
    uint32_t pixel(unsigned line, unsigned x) const {
        return line < picture.size() && x < picture[line].size() ? picture[line][x] & 0xffffff : 0xffffffffu;
    }
    // VSD at a pixel, 2 where there is no such pixel.
    unsigned ext(unsigned line, unsigned x) const {
        return line < picture.size() && x < picture[line].size() ? picture[line][x] >> 24 : 2;
    }
    // To the clock after a field has started.
    void to_field() {
        do clock(); while (!(top.line_start && top.line == 0));
    }
};

void swap_and_decode() {
    Part part;
    part.reset();
    equal("swap: a byte access goes to the ROM and is not counted", part.access(1, false, false).target, ROM);
    bool rom = true;
    for (uint32_t n = 0; n < 4; ++n) {
        const Result r = part.access(2 * n, false, true);
        rom = rom && r.target == ROM && r.addr == 2 * n && r.data == (0xb000 | 2 * n);
    }
    equal("swap: the first four word accesses go to the ROM at their own offset", rom, 1);
    const Result fifth = part.access(0, false, true);
    equal("swap: the fifth goes to the DRAM", fifth.target == RAM && fifth.bank == 0 && fifth.addr == 0, 1);

    equal("decode: h400000 is ROM", part.access(0x400000, false, true).target, ROM);
    const Result top_rom = part.access(0x4ffbfe, false, true);
    equal("decode: h4FFBFE is the last ROM word", top_rom.target == ROM && top_rom.addr == 0xffbfe, 1);
    equal("decode: a write to the ROM area selects it too", part.access(0x400000, true, true).target, ROM);
    equal("decode: h4FFC00 is system I/O", part.access(0x4ffc00, false, true).target, IO);
    equal("decode: h4FFFDE is system I/O", part.access(0x4fffde, false, true).target, IO);
    equal("decode: h4FFFE0 is a register", part.access(0x4fffe0, false, true).target, REGISTER);
    equal("decode: h4FFFFE is a register", part.access(0x4ffffe, false, true).target, REGISTER);
    equal("decode: nothing at h500000", part.access(0x500000, false, true).target, NONE);
    part.top.cs = 0;
    equal("decode: nothing without CS", part.access(0x000000, false, true).target, NONE);
}

void rom_delay() {
    Part part;
    part.reset();
    equal("rom delay: 12 clocks after reset", part.access(0, false, true).clocks, 12);
    part.end_swap();
    const unsigned want[4] = {4, 6, 8, 10};
    for (unsigned code = 0; code < 4; ++code) {
        part.write(CSR1, uint16_t(0x0008 | code << 8));
        equal("rom delay: DD1,DD2 = " + std::to_string(code), part.access(0x400000, false, true).clocks, want[code]);
    }
    part.write(CSR1, 0x0300);
    equal("rom delay: DD clear gives 12 whatever DD1 and DD2", part.access(0x400000, false, true).clocks, 12);
    part.rom_hold = 5;
    equal("rom delay: a word ready before the count is answered at the count", part.access(0x400000, false, true).clocks, 12);
    part.rom_hold = 15;
    part.rom_waits = 0;
    const Result held = part.access(0x400000, false, true);
    equal("rom delay: a word ready late is answered the clock it is ready", held.clocks, 16);
    equal("rom delay: with rom_wait up meanwhile", part.rom_waits, 4);
    equal("rom delay: and the word right", held.data, 0xb000);
    equal("rom delay: a write does not wait for it", part.access(0x400000, true, true).clocks, 12);
    part.rom_hold = 0;
    equal("the registers answer at once", part.access(CSR1, false, true).clocks, 1);
    equal("the DRAM running free: a system slot decided at once, answered on its fifth clock",
          part.access(0x000000, false, true).clocks, 6);
}

void dram_banks() {
    Part part;
    part.reset();
    part.end_swap();
    struct Case { uint32_t addr; int bank; uint32_t within; };
    const Case small[] = {{0x000000, 0, 0x00000}, {0x03fffe, 0, 0x3fffe}, {0x040000, 1, 0x00000}, {0x200000, 0, 0x40000},
                          {0x240000, 1, 0x40000}, {0x27fffe, 1, 0x7fffe}, {0x080000, -1, 0}, {0x100000, -1, 0},
                          {0x280000, -1, 0}, {0x3c0000, -1, 0}};
    bool right = true;
    for (const Case &c : small) {
        part.top.ram_addr = 0;
        const Result r = part.access(c.addr, false, true, 0, 40);
        right = right && (c.bank < 0 ? r.target == NONE : r.target == RAM && int(r.bank) == c.bank && r.addr == c.within);
    }
    equal("dram: table 4-1 for TD = 0", right, 1);
    part.write(CSR1, 0x0020);
    const Case large[] = {{0x000000, 0, 0x000000}, {0x0ffffe, 0, 0x0ffffe}, {0x100000, 1, 0x000000}, {0x1ffffe, 1, 0x0ffffe},
                          {0x200000, 0, 0x100000}, {0x2c0000, 0, 0x1c0000}, {0x300000, 1, 0x100000}, {0x3ffffe, 1, 0x1ffffe}};
    right = true;
    for (const Case &c : large) {
        const Result r = part.access(c.addr, false, true, 0, 40);
        right = right && r.target == RAM && int(r.bank) == c.bank && r.addr == c.within;
    }
    equal("dram: table 4-1 for TD = 1", right, 1);
    part.top.bank2 = 0;
    equal("dram: a bank that is not fitted is not acknowledged",
          part.access(0x100000, false, true, 0, 40).target == NONE && part.access(0x000000, false, true).target == RAM, 1);
}

// Clocks from one rise of DA to the next, and for how many of them DA was up.
void measure(Part &part, uint64_t &period, uint64_t &high) {
    auto to = [&](bool level) { while (bool(part.top.da) != level) part.clock(); };
    to(false);
    to(true);
    const uint64_t rise = part.clocks;
    to(false);
    high = part.clocks - rise;
    to(true);
    period = part.clocks - rise;
}

void lines_and_fields() {
    struct Mode { const char *name; uint16_t dcr; uint16_t csr; unsigned cycles, lines, active; };
    const Mode modes[] = {
        {"28 MHz, 50 Hz", 0x0000, 0x0000, 112, 312, 280},
        {"28 MHz, 50 Hz, ST", 0x0000, 0x0002, 112, 312, 240},
        {"30 MHz, 50 Hz", 0x4000, 0x0000, 120, 312, 280},
        {"30 MHz, 60 Hz", 0x6000, 0x0000, 120, 262, 240},
    };
    for (const Mode &m : modes) {
        Part part;
        part.reset();
        part.end_swap();
        part.write(DCR1, m.dcr);
        part.write(CSR1, m.csr);
        uint64_t period, high;
        measure(part, period, high);
        measure(part, period, high);
        const uint64_t line = 16 * m.cycles;
        equal(std::string("timing, ") + m.name + ": lines in a field", uint32_t(period / line), m.lines);
        equal(std::string("timing, ") + m.name + ": whole lines", uint32_t(period % line), 0);
        equal(std::string("timing, ") + m.name + ": lines with DA up", uint32_t(high / line), m.active);
    }
    Part part;
    part.reset();
    part.end_swap();
    equal("status: DA and PA are bits 7 and 5 of CSR1R", part.status(CSR1) & 0x5f, 0x00);
    equal("status: PA is one without interlace", part.status(CSR1) & 0x20, 0x20);
    while (!part.top.da) part.clock();
    equal("status: DA reads one in the active lines, with PA", part.status(CSR1), 0xa0);
    equal("timing: DA rises 26 lines after the field starts", part.top.line, 26);
    part.write(DCR1, 0x1000);              // interlace
    // Three rises of DA in a row: two fields, one after the other.
    uint64_t rise[3];
    unsigned parity[3];
    for (int n = 0; n < 3; ++n) {
        while (part.top.da) part.clock();
        while (!part.top.da) part.clock();
        rise[n] = part.clocks;
        parity[n] = part.top.pa;
    }
    const uint64_t period = rise[1] - rise[0], other = rise[2] - rise[1];
    equal("interlace: PA changes each field", parity[0] != parity[1] && parity[1] != parity[2], 1);
    equal("interlace: two fields are 625 lines", uint32_t((period + other) / (16 * 112)), 625);
}

void watchdog() {
    Part part;
    part.reset();
    part.end_swap();
    equal("watchdog: off, an absent address is never answered", part.access(0x500000, false, true, 0, 3 * 1792).target, NONE);
    part.access(CSR1 + 1, true, false, 0x01);  // a byte write to the low half
    equal("watchdog: BE is clear before", part.status(CSR2), 0x00);
    const Result r = part.access(0x500000, false, true);
    equal("watchdog: on, the cycle ends in a bus error", r.target, ERROR);
    equal("watchdog: after one whole line and within two", r.clocks > 1792 && r.clocks <= 2 * 1792 + 1, 1);
    equal("watchdog: BE is set in CSR2R", part.status(CSR2), 0x01);
    equal("watchdog: reading CSR2R cleared it", part.status(CSR2), 0x00);
    equal("watchdog: a cycle that is answered is left alone", part.access(0x000000, false, true).target, RAM);
}

void interrupt() {
    Part part;
    part.reset();
    part.end_swap();
    part.keep = true;
    equal("interrupt: INT is inactive after reset", part.top.irq, 0);
    part.write(DCR1, 0x8200);              // DE and IC1
    part.write(DCR2, 0x0200);              // IC2
    // An interrupt instruction at the head of the channel's ICA for one field.
    auto raise = [&](bool first) {
        const uint32_t at = first ? 0x000400 : 0x200400;
        part.put(at, 0x60000000);
        part.to_field();
        part.clock(400);
        part.put(at, 0x00000000);
    };
    raise(true);
    equal("interrupt: IT1 asserts INT", part.top.irq, 1);
    equal("interrupt: IT1 is bit 2 of CSR2R", part.status(CSR2), 0x04);
    equal("interrupt: reading CSR2R releases INT", part.top.irq == 0 && part.status(CSR2) == 0, 1);
    raise(false);
    equal("interrupt: IT2 asserts INT and is bit 1", part.top.irq == 1 && part.status(CSR2) == 0x02, 1);
    part.access(CSR1 + 1, true, false, 0xff);  // the low half alone: DI1 stays clear
    raise(true);
    equal("interrupt: a byte write leaves the other half", part.top.irq, 1);
    part.status(CSR2);
    part.access(CSR1 + 1, true, false, 0x00);
    part.access(CSR1, true, false, 0x80);      // DI1, by a byte write to the high half
    raise(true);
    equal("interrupt: DI1 keeps IT1 from INT", part.top.irq, 0);
    raise(false);
    equal("interrupt: IT2 still reaches INT", part.top.irq, 1);
    part.write(CSR2, 0x8000);              // DI2
    equal("interrupt: DI2 keeps IT2 from INT", part.top.irq, 0);
    equal("interrupt: the bits are set all the same", part.status(CSR2), 0x06);
}

// The ICA and DCA controllers, section 5.4.
void control() {
    constexpr uint32_t STOP = 0, INTERRUPT = 0x60000000;
    {
        Part part;
        part.keep = true;
        part.reset();
        part.end_swap();
        // A NOP, the DCP, the display parameters, one for the decoder, then a
        // jump to a block that ends in "reload VSR and stop".
        part.put(0x400, {0x10000000, 0x20051000, 0x7800001f, 0x80123456, 0x40002000});
        part.put(0x2000, {0xc0001313, 0x50123456, INTERRUPT});
        part.write(DCR1, 0x8200);
        part.to_field();
        part.clock(400);
        const std::vector<uint32_t> want = {0x10000000, 0x20051000, 0x7800001f, 0x80123456, 0x40002000, 0xc0001313, 0x50123456};
        bool same = part.log[0].size() == want.size();
        for (size_t n = 0; same && n < want.size(); ++n) same = part.log[0][n].instr == want[n] && !part.log[0][n].dca;
        equal("ICA: the instructions in order, through the jump, to the stop", same, 1);
        equal("ICA: reload DCP", part.top.dcp1 << 8 | (part.top.ddr1 & 0x3f), 0x100005);
        equal("ICA: reload VSR and stop", part.top.vsr1 << 8 | (part.top.dcr1 & 0x3f), 0x345612);
        equal("ICA: the display parameters", (part.top.dcr1 & 0x0800) | (part.top.ddr1 & 0x0f00), 0x0f00 | 0x0800);
        equal("ICA: DE and IC1 are as they were", part.top.dcr1 & 0xf300, 0x8200);
        equal("ICA: nothing after the stop was carried out", part.status(CSR2) & 0x04, 0);
        equal("ICA: channel 2 fetched nothing with IC2 clear", part.log[1].size(), 0);

        // The DCA: line 0 has a "reload DCP" that does nothing and a VSR, line
        // 1 moves the pointer, line 2 interrupts, line 3 is longer than eight,
        // line 4 ends in "reload VSR and stop".
        part.put(0x400, 0x30001000);
        part.put(0x1000, {0x10000001, 0x20002000, 0x40014444, 0xd8abcdef, STOP, INTERRUPT});
        part.put(0x1040, 0x30003000);
        part.put(0x3000, {INTERRUPT, STOP});
        part.put(0x3040, {0x100000a0, 0x100000a1, 0x100000a2, 0x100000a3, 0x100000a4, 0x100000a5, 0x100000a6, 0x100000a7, INTERRUPT});
        part.put(0x3080, {0x50025555, INTERRUPT});
        part.write(DCR1, 0x8300);
        part.to_field();
        part.log[0].clear();
        part.to_field();
        std::vector<uint32_t> lines = {0x30001000, 0x10000001, 0x20002000, 0x40014444, 0xd8abcdef, STOP, 0x30003000, INTERRUPT, STOP,
                                       0x100000a0, 0x100000a1, 0x100000a2, 0x100000a3, 0x100000a4, 0x100000a5, 0x100000a6, 0x100000a7,
                                       0x50025555};
        const std::vector<Fetched> &got = part.log[0];
        same = got.size() == lines.size() + 275;
        for (size_t n = 0; same && n < got.size(); ++n) same = got[n].instr == (n < lines.size() ? lines[n] : STOP) && got[n].dca == (n > 0);
        equal("DCA: every line's instructions, eight at most, and a stop on each of the other 275", same, 1);
        equal("DCA: the first line's are fetched as the first active line ends", got.size() > 6 ? got[1].line : 0, 27);
        equal("DCA: the next line's a line later", got.size() > 6 ? got[6].line : 0, 28);
        equal("DCA: reload DCP does nothing, reload DCP and stop moves the pointer", part.top.dcp1, 0x3000);
        equal("DCA: the last VSR loaded", part.top.vsr1 << 8 | (part.top.dcr1 & 0x3f), 0x555502);
        equal("DCA: the interrupt", part.status(CSR2) & 0x04, 0x04);

        part.write(DCR1, 0xc300);          // CF: sixteen a line
        part.to_field();
        part.log[0].clear();
        part.to_field();
        unsigned interrupts = 0;
        for (const Fetched &f : part.log[0]) interrupts += f.instr == INTERRUPT;
        equal("DCA: with CF the ninth instruction of a line is carried out", interrupts, 2);
        equal("DCA: the ICA set the pointer again for the field", part.log[0].size() > 1 ? part.log[0][1].instr : 0, 0x10000001);
    }
    {
        // Interlace: the even field's ICA starts at h404. Both channels.
        Part part;
        part.keep = true;
        part.reset();
        part.end_swap();
        part.put(0x000400, {0x40005000, 0x40006000});
        part.put(0x005000, {0x100000aa, STOP});
        part.put(0x006000, {0x100000bb, STOP});
        part.put(0x200400, {0x40205000, 0x40206000});
        part.put(0x205000, {0x100000cc, STOP});
        part.put(0x206000, {0x100000dd, STOP});
        part.write(DCR2, 0x0200);
        part.write(DCR1, 0x9200);          // DE, SM, IC1
        bool right = true;
        for (int n = 0; n < 2; ++n) {
            part.to_field();
            const bool odd = part.top.pa;
            part.log[0].clear();
            part.log[1].clear();
            part.clock(400);
            right = right && part.log[0].size() == 3 && part.log[0][1].instr == (odd ? 0x100000aau : 0x100000bbu) &&
                    part.log[1].size() == 3 && part.log[1][1].instr == (odd ? 0x100000ccu : 0x100000ddu);
        }
        equal("ICA: h400 in the odd field and h404 in the even, on both channels at once", right, 1);
    }
    {
        // Channel 2 alone: its ICA sets the pointer and its DCA loads its registers.
        Part part;
        part.keep = true;
        part.reset();
        part.end_swap();
        part.put(0x200400, 0x30201000);
        part.put(0x201000, {0x40212345, 0x78000012, STOP});
        part.write(DCR2, 0x0300);
        part.write(DCR1, 0x8000);
        part.to_field();
        part.log[1].clear();
        part.to_field();
        equal("channel 2: its DCA ran and channel 1 fetched nothing",
              part.log[0].empty() && part.log[1].size() > 2 && part.log[1][1].dca && part.log[1][1].instr == 0x40212345, 1);
        equal("channel 2: reload DCP", part.top.dcp2 << 8 | (part.top.ddr2 & 0x3f), 0x100020);
        equal("channel 2: reload VSR", part.top.vsr2 << 8 | (part.top.dcr2 & 0x3f), 0x234521);
        equal("channel 2: the display parameters", (part.top.dcr2 & 0x0800) | (part.top.ddr2 & 0x0f00), 0x0800 | 0x0200);
        equal("channel 2: channel 1's registers are untouched", part.top.vsr1 | part.top.dcp1 | (part.top.ddr1 & 0x0f3f) | (part.top.dcr1 & 0x083f), 0);
    }
    for (unsigned slow : {0u, 3u}) {
        // An ICA that never stops, with the processor using the DRAM all the
        // while; then the same with a DRAM that takes four clocks.
        Part part;
        part.keep = true;
        part.slow = slow;
        part.reset();
        part.end_swap();
        part.put(0x400, 0x40000400);
        part.write(DCR1, 0x8200);
        part.to_field();
        bool held = true;
        for (uint32_t n = 0; n < 300; ++n) {
            part.write(0x8000 + 2 * n, uint16_t(0x1234 + n));
            held = held && part.access(0x8000 + 2 * n, false, true).data == uint16_t(0x1234 + n);
        }
        const size_t during = part.log[0].size();
        const std::string name = slow ? "sharing, slow DRAM" : "sharing";
        equal(name + ": the processor's reads and writes are right during the ICA", held, 1);
        equal(name + ": and the ICA went on meanwhile", during > 100, 1);
        while (part.top.line != 40) part.clock();
        bool all = true;
        unsigned last = 0;
        for (const Fetched &f : part.log[0]) {
            all = all && f.instr == 0x40000400;
            if (f.line > last) last = f.line;
        }
        equal(name + ": every instruction fetched was the one in memory", all, 1);
        equal(name + ": the ICA ends a line before the active lines", last, 25);
    }
    // CSR2R read around the clock the interrupt instruction is carried out:
    // the bit is seen by that read or by the next, never lost.
    bool never_lost = true;
    unsigned before = 0, after = 0;
    for (unsigned delay = 0; delay < 64; delay += 2) {
        Part part;
        part.keep = true;
        part.reset();
        part.end_swap();
        part.put(0x400, INTERRUPT);
        part.write(DCR1, 0x8200);
        part.to_field();
        part.clock(delay);
        const uint8_t first = part.status(CSR2) & 0x04;
        part.clock(300);
        const uint8_t second = part.status(CSR2) & 0x04;
        never_lost = never_lost && (first ^ second) == 0x04;
        (first ? after : before) += 1;
    }
    equal("interrupt: a status read as the instruction is carried out loses nothing", never_lost, 1);
    equal("interrupt: the reads fell on both sides of it", before > 0 && after > 0, 1);
}

// The picture, sections 5.4, 7 and 8, through the ICA as a program would set it.
// The controllers carry out each instruction on the same clock whatever
// the DRAM's latency, so long as it meets the slots.
void slot_timing() {
    std::vector<uint64_t> seen[2];
    const unsigned slows[2][2] = {{0, 0}, {2, 3}};      // {slow, slow_burst}
    for (int k = 0; k < 2; ++k) {
        Part part;
        part.keep = true;
        part.slow = slows[k][0];
        part.slow_burst = slows[k][1];
        part.reset();
        part.end_swap();
        part.put(0x400, {0x10000000, 0x30001000});
        part.put(0x1000, {0x10000001, 0x20002000, 0x40014444, 0xd8abcdef, 0x10000002, 0x10000003, 0x10000004, 0x60000000});
        part.put(0x1040, {0x10000005, 0x10000006, 0x10000007, 0x10000008, 0x10000009, 0x1000000a, 0x1000000b, 0x30001000});
        part.write(DCR1, 0x8300);
        part.to_field();
        part.to_field();
        for (const auto &f : part.log[0]) seen[k].push_back(f.clock << 1 | 0);
        for (const auto &f : part.log[1]) seen[k].push_back(f.clock << 1 | 1);
    }
    equal("slots: the controllers' instructions are carried out on the same clocks with a slower DRAM",
          seen[0] == seen[1] && seen[0].size() > 100, 1);
}

void picture() {
    constexpr uint32_t A = 0x010000, B = 0x210000;     // the two bitmaps
    constexpr uint32_t RED = 0xf80000, GREEN = 0x00f800, BLUE = 0x0000f8, BACKDROP = 0xff1010, BLACK = 0x101010;
    Part part;
    part.keep = true;
    part.reset();
    part.end_swap();
    // Plane A: red, green, two of the key colour, CLUT8's h81, then the line's last pixel; yellow starts the next line.
    part.bytes(A, {1, 2, 0, 0, 0x81});
    part.bytes(A + 382, {0, 1, 3});
    // Plane B: blue under the first and third, its key colour under the second and fourth.
    part.bytes(B, {5, 0, 5, 0, 5});
    part.bytes(0x018000, {2});
    part.bytes(0x018000 + 384, {1});
    part.put(0x200400, {0xc3000002, 0x80202020, 0x81fcfcfc, 0x850000fc, 0xc6202020, 0xdc00003f, 0x50210000});
    // Channel 1's ICA, with the registers a check changes.
    struct Setup {
        uint32_t display = 0, method = 0x0303, transparency = 0x800101, order = 0, mask = 0, weight = 0x3f, cursor = 0, dcp = 0x10000000;
    };
    auto set = [&](const Setup &s) -> const std::vector<Part::Row> & {
        part.put(0x400, {0x78000000 | s.display, 0xc0000000 | s.method, 0xc1000000 | s.transparency, 0xc2000000 | s.order, 0xc3000000,
                         0x80101010, 0x81fc0000, 0x8200fc00, 0x83fcfc00, 0xc4101010, 0xc7000000 | s.mask,
                         0xd800000c, 0xdb000000 | s.weight, 0xcd00200a, 0xce000000 | s.cursor,
                         0xcf008001, 0xcf01ffff, s.dcp, 0x50010000});
        return part.shown();
    };
    part.write(DCR2, 0x0200);
    part.write(DCR1, 0xc200);              // DE, CF, IC1: 384 pixels, 280 lines at 50 Hz
    const auto &first = set({});
    equal("picture: 280 lines", first.size(), 280);
    equal("picture: 768 double-resolution pixels a line", first.empty() ? 0 : first[0].size(), 768);
    equal("picture: each pixel is two of them", part.pixel(0, 0) == part.pixel(0, 1) && part.pixel(0, 1) != part.pixel(0, 2), 1);
    equal("overlay: plane A's pixel through the CLUT and its weight", part.pixel(0, 0), RED);
    equal("overlay: the next", part.pixel(0, 2), GREEN);
    equal("overlay: plane B where A has the key colour", part.pixel(0, 4), BLUE);
    equal("overlay: the backdrop where both have theirs", part.pixel(0, 6), BACKDROP);
    equal("bitmap: the line's last pixel", part.pixel(0, 766), RED);
    equal("bitmap: the next line follows on", part.pixel(1, 0), 0xf8f800);
    equal("sync: HSYNC is 9 cycles", part.hsync_last, 9 * 16);
    equal("sync: VSYNC is two and a half lines", part.vsync_last, 5 * 120 * 16 / 2);

    Setup s;
    s.transparency = 0x000101;             // mixing
    s.weight = 0x20;
    part.put(0x200400 + 20, 0xdc000010);
    set(s);
    equal("mix: both planes by their weights, about black", part.pixel(0, 0), 130u << 16 | 4u << 8 | 67u);
    equal("mix: a transparent plane is black", part.pixel(0, 4), 12u << 16 | 12u << 8 | 75u);
    equal("mix: the backdrop where both are", part.pixel(0, 6), BACKDROP);
    part.put(0x200400 + 20, 0xdc00003f);

    s = {};
    s.order = 1;
    set(s);
    equal("overlay: plane B in front", part.pixel(0, 0), BLUE);
    equal("overlay: plane A behind it where B has its key colour", part.pixel(0, 2), GREEN);

    s = {};
    s.transparency = 0x800108;             // plane A is never transparent
    set(s);
    equal("transparency: never", part.pixel(0, 4), BLACK);
    s.transparency = 0x800109;             // transparent where the colour key is false
    set(s);
    equal("transparency: colour key false", part.pixel(0, 0) == BLUE && part.pixel(0, 6) == BLACK, 1);
    s.transparency = 0x800100;
    set(s);
    equal("transparency: always", part.pixel(0, 0), BLUE);
    s = {};
    s.mask = 0xfcfcfc;                     // every bit masked: any colour is the key
    set(s);
    equal("transparency: the mask colour", part.pixel(0, 0), BLUE);

    s = {};
    s.method = 0x0301;
    set(s);
    equal("CLUT8: all eight bits index the CLUT", part.pixel(0, 8), 0xf8f8f8);
    s.method = 0x0303;
    set(s);
    equal("CLUT7: seven do", part.pixel(0, 8), RED);
    s.method = 0x030b;                     // CLUT4 with CM clear
    set(s);
    equal("CLUT4 with CM clear is a transparent plane", part.pixel(0, 0), BLUE);

    // DYUV: two lines of each plane against section 7.1 restated, through a weight of 63.
    {
        constexpr uint32_t DA = 0x014000, DB = 0x220000;
        uint8_t data[2][768];
        uint32_t seed = 12345;
        for (int plane = 0; plane < 2; ++plane)
            for (unsigned n = 0; n < 768; ++n) {
                seed = seed * 1103515245u + 12345u;
                // Mostly small steps, so that some pixels are inside the limits and some outside.
                data[plane][n] = uint8_t((seed >> 16) & ((seed >> 28) < 12 ? 0x33 : 0xff));
                if (n & 1) part.bytes((plane ? DB : DA) + n - 1, {data[plane][n - 1], data[plane][n]});
            }
        auto model = [&](int plane, uint32_t start, unsigned line, unsigned x) {
            static const int Q[16] = {0, 1, 4, 9, 16, 27, 44, 79, 128, 177, 212, 229, 240, 247, 252, 255};
            const uint8_t *row = data[plane] + 384 * line;
            int y = start >> 16 & 0xff, u = start >> 8 & 0xff, v = start & 0xff, py = 0, pu = 0, pv = 0;
            for (unsigned pair = 0; pair <= x / 2; ++pair) {
                u = (u + Q[row[2 * pair] >> 4]) & 0xff;
                v = (v + Q[row[2 * pair + 1] >> 4]) & 0xff;
                y = (y + Q[row[2 * pair] & 15]) & 0xff;
                py = y; pu = u; pv = v;
                y = (y + Q[row[2 * pair + 1] & 15]) & 0xff;
            }
            if (x & 1) {
                py = y;
                if (x != 383) {
                    pu = (u + ((u + Q[row[x + 1] >> 4]) & 0xff)) >> 1;
                    pv = (v + ((v + Q[row[x + 2] >> 4]) & 0xff)) >> 1;
                }
            }
            auto out = [](int value) {
                const int limited = value < 0 ? 0 : value > 255 ? 255 : value;
                const int level = (((limited & ~1) - 16) * 63 >> 6) + 16;      // seven bits, then the weight
                return uint32_t(level < 0 ? 0 : level);
            };
            return out((py * 256 + 351 * (pv - 128)) >> 8) << 16 |
                   out((py * 256 - 86 * (pu - 128) - 179 * (pv - 128)) >> 8) << 8 | out((py * 256 + 444 * (pu - 128)) >> 8);
        };
        auto whole = [&](int plane, uint32_t start) {
            unsigned wrong = 0, limited = 0;
            for (unsigned line = 0; line < 2; ++line)
                for (unsigned x = 0; x < 384; ++x) {
                    const uint32_t want = model(plane, start, line, x);
                    wrong += (part.pixel(line, 2 * x) != want) + (part.pixel(line, 2 * x + 1) != want);
                    limited += (want >> 16) == 0 || (want >> 16) >= 250 || (want & 0xff) == 0 || (want & 0xff) >= 250;
                }
            return wrong ? wrong : limited > 20 && limited < 700 ? 0 : 1000 + limited;
        };
        s = {};
        s.method = 0x0305;                 // plane A in DYUV, never transparent
        s.transparency = 0x800108;
        set(s);
        part.put(0x400 + 4 * 17, {0xca408080, 0x50014000});    // in place of the ICA's last two
        part.shown();
        equal("DYUV: two lines of plane A, every pixel", whole(0, 0x408080), 0);
        equal("DYUV: the colour key is false for its pixels", part.pixel(0, 0) != BLUE && part.pixel(0, 0) != BLACK, 1);
        part.put(0x400 + 4 * 17, {0xcaa06090, 0x50014000});
        part.shown();
        equal("DYUV: from another start value", whole(0, 0xa06090), 0);

        s = {};
        s.method = 0x0503;                 // plane B in DYUV, plane A always transparent
        s.transparency = 0x800800;
        part.put(0x200400, {0xc3000002, 0x80202020, 0x81fcfcfc, 0x850000fc, 0xc6202020, 0xdc00003f, 0xcb808080, 0x50220000});
        set(s);
        equal("DYUV: two lines of plane B, every pixel", whole(1, 0x808080), 0);
        part.put(0x200400, {0xc3000002, 0x80202020, 0x81fcfcfc, 0x850000fc, 0xc6202020, 0xdc00003f, 0x50210000});
    }

    // Run-length files: lists of single pixels and runs against section 6.2.1 restated.
    {
        constexpr uint32_t RA = 0x016000, RB = 0x224000, RC = 0x017000;
        static const uint32_t SHADE_A[4] = {BLACK, RED, GREEN, 0xf8f800}, SHADE_B[8] = {0x1f1f1f, 0xf8f8f8, 0, 0, 0, BLUE, 0, 0};
        uint32_t seed = 777;
        auto random = [&](unsigned below) { seed = seed * 1103515245u + 12345u; return (seed >> 16) % below; };
        // A list for `lines` lines after one byte of filler, so that the first starts on a word's second byte.
        auto lists = [&](unsigned lines, const uint8_t *colours, unsigned count, bool singles) {
            std::vector<uint8_t> list{0x55};
            for (unsigned line = 0; line < lines; ++line) {
                const unsigned stop = singles ? 382 : line == 2 ? 384 : 40 + random(340);
                unsigned x = 0;
                while (x < stop) {
                    const uint8_t colour = colours[random(count)];
                    if (singles || random(3) == 0) { list.push_back(colour); ++x; continue; }
                    // Line 2 has no count of zero: its last run goes past the width.
                    const unsigned n = line == 2 && x > 300 ? 255 : 2 + random(random(4) ? 12 : 254);
                    list.push_back(0x80 | colour);
                    list.push_back(uint8_t(n));
                    x += n;
                }
                if (x < 384) { list.push_back(0x80 | colours[random(count)]); list.push_back(0); }
            }
            list.push_back(0x55);
            list.push_back(0x55);
            return list;
        };
        auto store = [&](uint32_t addr, const std::vector<uint8_t> &list) {
            for (size_t n = 0; n + 1 < list.size(); n += 2) part.bytes(addr + uint32_t(n), {list[n], list[n + 1]});
        };
        // The pixels of the lines from `at`, and where each line starts.
        auto decode = [](const std::vector<uint8_t> &list, size_t at, unsigned lines, std::vector<size_t> *starts = nullptr) {
            std::vector<uint8_t> out;
            for (unsigned line = 0; line < lines; ++line) {
                if (starts) starts->push_back(at);
                unsigned x = 0;
                while (x < 384) {
                    const uint8_t b = list[at++];
                    unsigned n = 1;
                    if (b & 0x80) { n = list[at++]; if (n == 0) n = 384; }
                    for (; n && x < 384; --n, ++x) out.push_back(b & 0x7f);
                }
            }
            return out;
        };
        auto wrong = [&](const std::vector<uint8_t> &want, const uint32_t *shade, unsigned first_line = 0) {
            unsigned n = 0;
            for (size_t i = 0; i < 2 * want.size(); ++i) n += part.pixel(first_line + unsigned(i / 768), unsigned(i % 768)) != shade[want[i / 2]];
            return n;
        };
        static const uint8_t in_a[4] = {0, 1, 2, 3}, in_b[3] = {0, 1, 5};
        const auto list_a = lists(6, in_a, 4, false);
        std::vector<size_t> starts;
        const auto want_a = decode(list_a, 1, 6, &starts);
        bool odd = false, even = false;
        for (size_t at : starts) (at & 1 ? odd : even) = true;
        equal("run-length: the lists have lines starting on both bytes of a word", odd && even, 1);
        store(RA, list_a);
        s = {};
        s.display = 2;
        s.transparency = 0x800108;         // plane A is never transparent
        set(s);
        part.put(0x400 + 4 * 18, 0x50000001 | RA);
        part.shown();
        equal("run-length: six lines of plane A, each after the one before, every pixel", wrong(want_a, SHADE_A), 0);

        // A reload in the second line's DCA: the third line's list, on a word's second byte too.
        const auto list_c = lists(2, in_a, 4, false);
        const auto want_c = decode(list_c, 1, 2);
        store(RC, list_c);
        s.dcp = 0x20003000;
        part.put(0x3040, 0x40000001 | RC);
        part.write(DCR1, 0xc300);
        set(s);
        part.put(0x400 + 4 * 18, 0x50000001 | RA);
        part.shown();
        equal("run-length: a reload in a line's DCA is the following line's list, and the next follows that",
              wrong(std::vector<uint8_t>(want_a.begin(), want_a.begin() + 768), SHADE_A) + wrong(want_c, SHADE_A, 2), 0);
        part.put(0x3040, 0x10000000);
        part.write(DCR1, 0xc200);

        // Plane B in runs under plane A's bitmap, then both in single pixels: the most bytes a line can have.
        const auto list_b = lists(3, in_b, 3, false);
        const auto want_b = decode(list_b, 1, 3);
        store(RB, list_b);
        part.put(0x200400, {0xc3000002, 0x80202020, 0x81fcfcfc, 0x850000fc, 0xc6202020, 0xdc00003f, 0x78000002, 0x50000001 | RB});
        s = {};
        s.transparency = 0x800800;         // plane A always transparent, plane B never
        set(s);
        equal("run-length: three lines of plane B, every pixel", wrong(want_b, SHADE_B), 0);
        s.transparency = 0x800801;         // plane A where its colour key is false
        set(s);
        equal("run-length: plane B's list under plane A's bitmap",
              part.pixel(0, 0) == RED && part.pixel(0, 2) == GREEN && part.pixel(0, 4) == SHADE_B[want_b[2]] &&
              part.pixel(0, 766) == RED && part.pixel(1, 0) == 0xf8f800 && part.pixel(1, 2) == SHADE_B[want_b[385]], 1);
        const auto ones_a = lists(2, in_a, 4, true), ones_b = lists(2, in_b, 3, true);
        store(RC, ones_a);
        store(RB, ones_b);
        const auto want_1a = decode(ones_a, 1, 2), want_1b = decode(ones_b, 1, 2);
        s.display = 2;
        s.transparency = 0x800800;
        set(s);
        part.put(0x400 + 4 * 18, 0x50000001 | RC);
        part.shown();
        equal("run-length: lines of single pixels on both planes are read in time, plane B's", wrong(want_1b, SHADE_B), 0);
        part.put(0x400 + 4 * 2, 0xc1800108);
        part.shown();
        equal("run-length: and plane A's", wrong(want_1a, SHADE_A), 0);
        part.slow = 1;
        {
            const unsigned start = part.fields_out;
            unsigned n = 0;
            while (part.fields_out < start + 3) part.write(0x8000 + 2 * (n++ & 0xff), 0);
        }
        equal("run-length: and with a DRAM a clock slow and the processor in it", wrong(want_1a, SHADE_A), 0);
        part.slow = 0;
        s = {};
        s.display = 3;
        s.transparency = 0x800108;
        set(s);
        equal("a mosaic file, not written, is a transparent plane", part.pixel(0, 0), BLUE);
        part.put(0x200400, {0xc3000002, 0x80202020, 0x81fcfcfc, 0x850000fc, 0xc6202020, 0xdc00003f, 0x78000000, 0x50210000});
    }

    // The cursor at double-resolution X 10, line 2: h8001 then hFFFF.
    s = {};
    s.cursor = 0x80000f;
    set(s);
    bool edges = part.pixel(2, 10) == 0xffffff && part.pixel(2, 11) == 0xffffff && part.pixel(2, 12) != 0xffffff &&
                 part.pixel(2, 9) != 0xffffff && part.pixel(2, 40) == 0xffffff && part.pixel(2, 41) == 0xffffff &&
                 part.pixel(2, 42) != 0xffffff && part.pixel(1, 10) != 0xffffff && part.pixel(4, 10) != 0xffffff;
    for (unsigned x = 10; x < 42; ++x) edges = edges && part.pixel(3, x) == 0xffffff;
    equal("cursor: its pattern at its place, a normal pixel a dot", edges, 1);
    s.cursor = 0x80800a;                   // CUW, green
    set(s);
    equal("cursor: a double-resolution pixel a dot, in its colour",
          part.pixel(2, 10) == 0x10ff10 && part.pixel(2, 11) != 0x10ff10 && part.pixel(2, 25) == 0x10ff10 && part.pixel(3, 25) == 0x10ff10 &&
          part.pixel(3, 26) != 0x10ff10, 1);
    s.cursor = 0x89000f;                   // on for 12 fields, off for 12
    set(s);
    unsigned lit = 0;
    for (int n = 0; n < 48; ++n) {
        const unsigned from = part.fields_out;
        while (part.fields_out == from) part.clock();
        lit += part.pixel(2, 10) == 0xffffff;
    }
    equal("cursor: it blinks, 12 fields on and 12 off", lit, 24);

    // External video (section 8.2): VSD where the backdrop is shown, with EV set.
    s = {};
    set(s);
    equal("external video: no VSD with EV clear", part.ext(0, 6) == 0 && part.ext(0, 0) == 0, 1);
    s.method = 0x040303;                   // EV
    s.cursor = 0x80000f;
    set(s);
    part.ext_blanked = 0;
    part.shown();
    equal("external video: VSD where the backdrop is shown", part.ext(0, 6), 1);
    equal("external video: the pixel keeps the backdrop's colour", part.pixel(0, 6), BACKDROP);
    equal("external video: no VSD under plane A's pixel", part.ext(0, 0), 0);
    equal("external video: no VSD under plane B's pixel", part.ext(0, 4), 0);
    equal("external video: no VSD under the cursor", part.ext(3, 20) == 0 && part.pixel(3, 20) == 0xffffff, 1);
    equal("external video: no VSD in the blanking", part.ext_blanked, 0);
    s.transparency = 0x000101;             // mixing: a mixed pixel is not the backdrop
    set(s);
    equal("external video: VSD with mixing, where both planes are transparent", part.ext(0, 6) == 1 && part.ext(0, 0) == 0, 1);

    // The second line's DCA reloads the video start: it is the third line's; the fourth follows it.
    s = {};
    s.dcp = 0x20003000;
    part.put(0x3040, 0x40018000);
    part.write(DCR1, 0xc300);
    set(s);
    equal("DCA: a line's reload VSR is the following line's start", part.pixel(1, 0) == 0xf8f800 && part.pixel(2, 0) == GREEN, 1);
    equal("DCA: and the next line follows on from it", part.pixel(3, 0), RED);
    part.put(0x3044, 0xc0000300);
    set(s);
    equal("DCA: a line's coding method is the following line's too", part.pixel(1, 0) == 0xf8f800 && part.pixel(2, 0) == BACKDROP, 1);
    part.put(0x3044, 0x10000000);
    part.write(DCR1, 0xc200);

    // The processor in the DRAM throughout a field.
    s = {};
    set(s);
    const unsigned from = part.fields_out;
    unsigned done = 0;
    bool held = true;
    while (part.fields_out < from + 3) {
        part.write(0x8000 + 2 * (done & 0xff), uint16_t(done));
        held = held && part.access(0x8000 + 2 * (done & 0xff), false, true).data == uint16_t(done);
        ++done;
    }
    equal("sharing: the picture is whole with the processor in the DRAM", part.pixel(0, 0) == RED && part.pixel(0, 766) == RED &&
          part.pixel(1, 0) == 0xf8f800 && part.picture.size() == 280, 1);
    equal("sharing: and the processor's reads and writes are right", held, 1);
    equal("sharing: it had a cycle in every 16 clocks or better", done * 2 > 3 * 312 * 1920 / 16, 1);
    // While a line is read, an access asked for at any clock is answered at
    // the end of a system slot: always at the same place in 16 clocks.
    {
        std::vector<unsigned> phases;
        for (unsigned delay = 0; delay < 32; ++delay) {
            while (!(part.top.line_start && part.top.da)) part.clock();
            part.clock(300 + delay);
            part.access(0x8000, false, true);
            phases.push_back(unsigned(part.clocks % 16));    // two clocks after the answer
        }
        equal("sharing: in a line's reading, every access answered at a system slot's end",
              std::all_of(phases.begin(), phases.end(), [&](unsigned p) { return p == phases[0]; }), 1);
    }
    equal("sharing: no slot was missed", part.top.ram_late, 0);

    // A DRAM that answers within its slots makes no difference at all, with
    // the processor still in it: a channel slot's four words by its tenth
    // clock. A read for the processor that is late makes it wait, but the
    // picture keeps its times: the slot ends on time and the processor is
    // answered when the word comes.
    const auto quick = part.picture;
    for (unsigned slow : {1u, 2u, 4u, 5u}) {
        part.slow = slow;
        const unsigned start = part.fields_out;
        const uint64_t waited = part.waits;
        unsigned n = 0;
        bool right = true;
        while (part.fields_out < start + 3) {
            part.write(0x8000 + 2 * (n & 0xff), uint16_t(n));
            right = right && part.access(0x8000 + 2 * (n & 0xff), false, true).data == uint16_t(n);
            ++n;
        }
        const std::string name = "DRAM " + std::to_string(slow) + " clocks slower";
        equal(name + ": the picture is the same, with the processor in it", part.picture == quick, 1);
        equal(name + ": and no slot was missed", part.top.ram_late, 0);
        equal(name + ": the processor reads what it wrote", right, 1);
        if (slow >= 4) equal(name + ": the processor waited for some words", part.waits > waited, 1);
        else equal(name + ": the processor never waited", part.waits == waited, 1);
    }
    // With the DRAM three clocks slow, a read asked for in a line's reading
    // goes to the memory once the port is free: one asked for after the
    // channel slot's words are back, or held from the clocks before a
    // channel slot until they are, is still answered at its system slot's
    // end, the place a fast DRAM gives. Asked for at its slot, 1 of 16 is.
    {
        part.slow = 0;
        while (!(part.top.line_start && part.top.da)) part.clock();
        part.clock(300);
        part.access(0x8000, false, true);
        const unsigned place = unsigned(part.clocks % 16);
        part.slow = 3;
        unsigned in_place = 0;
        for (unsigned delay = 0; delay < 16; ++delay) {
            while (!(part.top.line_start && part.top.da)) part.clock();
            part.clock(300 + delay);
            part.access(0x8000, false, true);
            in_place += part.clocks % 16 == place;
        }
        std::printf("     DRAM 3 clocks slow: %u of 16 reads answered at their slot's end\n", in_place);
        equal("DRAM 3 clocks slow: a read asked for early is answered at its slot's end", in_place >= 12, 1);
    }
    // A memory that refreshes for 4 clocks, two clocks slow, whenever
    // ram_refresh lets it: the picture keeps its times, and the window
    // opens often enough for an SDRAM's refresh every 7.8 us (234 clocks).
    part.slow = 2;
    part.refresh_clocks = 4;
    part.window_gap = part.window_since = 0;
    {
        const unsigned start = part.fields_out;
        const uint64_t refreshed = part.refreshes;
        unsigned n = 0;
        bool right = true;
        while (part.fields_out < start + 3) {
            part.write(0x8000 + 2 * (n & 0xff), uint16_t(n));
            right = right && part.access(0x8000 + 2 * (n & 0xff), false, true).data == uint16_t(n);
            ++n;
        }
        equal("refresh in ram_refresh's windows: the picture is the same", part.picture == quick, 1);
        equal("refresh in ram_refresh's windows: no slot was missed", part.top.ram_late, 0);
        equal("refresh in ram_refresh's windows: the processor reads what it wrote", right, 1);
        equal("refresh in ram_refresh's windows: it refreshed often", part.refreshes - refreshed > 3 * 312 * 1920 / 234, 1);
        std::printf("     longest without a refresh window: %llu clocks\n", (unsigned long long)part.window_gap);
        equal("refresh in ram_refresh's windows: one at least every 234 clocks", part.window_gap < 234, 1);
    }
    part.refresh_clocks = 0;
    part.slow = 0;
    for (unsigned burst : {5u, 6u}) {
        part.slow_burst = burst;
        const unsigned start = part.fields_out;
        while (part.fields_out < start + 2) part.clock();
        if (burst == 5) {
            equal("DRAM bursts 5 clocks slower, their last word on a channel slot's tenth clock: the same picture",
                  part.picture == quick, 1);
            equal("DRAM bursts 5 clocks slower: no slot was missed", part.top.ram_late, 0);
        } else equal("DRAM bursts 6 clocks slower: a channel slot missed, flagged", part.top.ram_late, 1);
    }
    part.slow_burst = 0;
    {
        // Running free, a read whose word is a clock late is answered a
        // clock late; a channel slot is not missed.
        Part late;
        late.reset();
        late.end_swap();
        const unsigned on_time = late.access(0x8000, false, true).clocks;
        late.slow = 3;
        const Result r = late.access(0x8000, false, true);
        equal("DRAM a clock late for a system slot: the processor is answered a clock later",
              r.clocks == on_time + 1 && r.target == RAM, 1);
        equal("DRAM a clock late for a system slot: it waited one clock", late.waits, 1);
        equal("DRAM a clock late for a system slot: no channel slot missed", late.top.ram_late, 0);
    }

    // 60 Hz at 28 MHz: 360 pixels, 240 lines, a bitmap 360 bytes wide.
    part.bytes(A + 360, {2});
    part.write(DCR1, 0xa200);              // DE, FD, IC1
    const auto &ntsc = part.shown();
    equal("60 Hz, 28 MHz: 240 lines of 720", ntsc.size() == 240 && ntsc[0].size() == 720, 1);
    equal("60 Hz, 28 MHz: the bitmap is 360 bytes wide", part.pixel(1, 0), GREEN);
    equal("60 Hz, 28 MHz: HSYNC is 8 cycles and VSYNC three lines", part.hsync_last == 8 * 16 && part.vsync_last == 3 * 112 * 16, 1);

    // Table 5-37, the bitmap's width by CF and ST, and table 5-2, the line's:
    // the second line's first byte is one width on from the first's.
    part.bytes(A + 360, {2});
    part.bytes(A + 384, {1});
    const struct { const char *name; uint16_t dcr, csr; unsigned bitmap, line; } widths[] = {
        {"28 MHz", 0x8200, 0x0000, 360, 720}, {"28 MHz, ST", 0x8200, 0x0002, 384, 720},
        {"30 MHz", 0xc200, 0x0000, 384, 768}, {"30 MHz, ST", 0xc200, 0x0002, 360, 720}};
    for (const auto &m : widths) {
        part.write(CSR1, m.csr);
        part.write(DCR1, m.dcr);
        const auto &shown = part.shown();
        equal(std::string(m.name) + ": a line of " + std::to_string(m.line), shown[0].size(), m.line);
        equal(std::string(m.name) + ": the bitmap is " + std::to_string(m.bitmap) + " bytes wide", part.pixel(1, 0), m.bitmap == 360 ? GREEN : RED);
    }
}

// Region control, section 8.1 and tables 5-31 and 5-32, against the rules
// restated here: plane A red or its key colour and plane B blue or its key
// colour, pixel by pixel, on two lines; register sets random but for a first
// one aimed at the edges of the line (0-3 from channel 1, 4-7 from channel
// 2); each plane under every transparency code that looks at a region flag,
// the other plane never or always transparent; and the two planes mixed.
void regions() {
    constexpr uint32_t A = 0x010000, B = 0x210000;
    Part part;
    part.keep = true;
    part.reset();
    part.end_swap();
    uint32_t seed = 777;
    auto rnd = [&](unsigned n) { seed = seed * 1103515245u + 12345u; return (seed >> 8) % n; };
    bool key_a[768], key_b[768];
    for (unsigned n = 0; n < 768; n += 2) {
        for (unsigned k = n; k < n + 2; ++k) { key_a[k] = rnd(5) == 0; key_b[k] = rnd(5) == 0; }
        part.write(A + n, uint16_t((key_a[n] ? 0 : 1) << 8 | (key_a[n + 1] ? 0 : 1)));
        part.write(B + n, uint16_t((key_b[n] ? 0 : 5) << 8 | (key_b[n + 1] ? 0 : 5)));
    }
    part.write(DCR2, 0x0200);
    part.write(DCR1, 0xc200);
    struct Reg { unsigned op, rf, wf, x; };
    struct State { bool f[2]; int wa, wb; };
    unsigned carried[2] = {0, 0};
    for (unsigned trial = 0; trial < 10; ++trial) {
        const bool nr = trial & 1;
        Reg reg[8];
        if (trial < 2) {
            // The line's edges: places 0, 1 and 2, the last pixel's 766 and 767, past the line, and the end.
            const Reg edge[8] = {{9, 0, 0, 0}, {0xd, 1, 9, 1}, {8, 0, 0, 2}, {0xf, 1, 40, 766},
                                 {9, 1, 0, 0}, {0xe, 0, 7, 767}, {9, 0, 0, 768}, {0, 0, 0, 1023}};
            for (int r = 0; r < 8; ++r) reg[r] = edge[r];
        } else if (trial < 4) {
            // Ends in the middle of a run, with registers after them that would act; and with NR set
            // a first register at 1023, which no pixel reaches.
            const Reg ends[2][8] = {{{9, 0, 0, 10}, {0, 0, 0, 20}, {8, 0, 0, 30}, {0xd, 1, 5, 40},
                                     {9, 1, 0, 50}, {8, 1, 0, 60}, {9, 0, 0, 70}, {0, 0, 0, 80}},
                                    {{9, 0, 0, 1023}, {8, 0, 0, 5}, {0xd, 0, 9, 9}, {0, 0, 0, 0},
                                     {9, 0, 0, 8}, {0, 0, 0, 60}, {8, 0, 0, 100}, {0xf, 0, 30, 120}}};
            for (int r = 0; r < 8; ++r) reg[r] = ends[trial - 2][r];
        } else {
            unsigned x = rnd(40);
            for (int r = 0; r < 8; ++r) {
                if (nr && r == 4) x = rnd(60);
                // Mostly ascending, sometimes the same place or one already passed.
                const unsigned k = rnd(20);
                x = k == 0 ? x : k == 1 && x > 20 ? x - 20 : x + 1 + rnd(90);
                if (x > 1023) x = 1023;
                static const unsigned OPS[] = {0x8, 0x9, 0x9, 0x8, 0xc, 0xd, 0xe, 0xf, 0x4, 0x6, 0x9, 0x8,
                                               0x1, 0x2, 0x3, 0x5, 0x7, 0xa, 0xb, 0x0};
                reg[r] = {OPS[rnd(trial < 7 ? 12 : 20)], rnd(2), rnd(64), x};
            }
        }
        const int wa0 = int(rnd(64)), wb0 = int(rnd(64));
        auto word = [&](int r) { return uint32_t(0xd0 + r) << 24 | reg[r].op << 20 | reg[r].rf << 16 | reg[r].wf << 10 | reg[r].x; };
        // The restatement: the state each pixel of each line is shown with.
        std::vector<std::vector<State>> want(2, std::vector<State>(768));
        int wa = wa0, wb = wb0;
        for (unsigned line = 0; line < 2; ++line) {
            bool f[2] = {false, false};
            int next[2] = {0, 4};
            bool ended[2] = {false, !nr};
            auto at = [&](unsigned place) {
                for (int run = 0; run < 2; ++run) {
                    if (ended[run]) continue;
                    const Reg &g = reg[next[run]];
                    if (g.x != place) continue;
                    if (g.op == 0) { ended[run] = true; continue; }
                    bool did = false;
                    switch (g.op) {   // table 5-32; the rest are N.U.
                    case 0x4: wa = int(g.wf); did = true; break;
                    case 0x6: wb = int(g.wf); did = true; break;
                    case 0x8: case 0x9: f[nr ? run : g.rf] = g.op == 0x9; did = true; break;
                    case 0xc: case 0xd: f[nr ? run : g.rf] = g.op == 0xd; wa = int(g.wf); did = true; break;
                    case 0xe: case 0xf: f[nr ? run : g.rf] = g.op == 0xf; wb = int(g.wf); did = true; break;
                    default: break;
                    }
                    carried[nr] += did;
                    if (++next[run] == (nr && run == 0 ? 4 : 8)) ended[run] = true;
                }
            };
            for (unsigned place = 0; place < 768; ++place) {
                at(place);
                want[line][place] = {{f[0], f[1]}, wa, wb};
            }
        }
        auto level = [](int ea, int wa, int eb, int wb) {
            const int v = ((ea * wa + eb * wb) >> 6) + 16;
            return uint32_t(v < 0 ? 0 : v > 255 ? 255 : v);
        };
        auto transparent = [](unsigned code, bool key, const bool *f) {   // table 5-19
            bool t;
            switch (code & 7) {
            case 0: t = true; break;
            case 1: t = key; break;
            case 3: t = f[0]; break;
            case 4: t = f[1]; break;
            case 5: t = f[0] || key; break;
            case 6: t = f[1] || key; break;
            default: t = false; break;
            }
            return code & 8 ? !t : t;
        };
        // Each look: overlay, then TA and TB.
        struct Look { bool overlay; unsigned ta, tb; };
        std::vector<Look> looks;
        static const unsigned CODES[] = {3, 4, 5, 6, 11, 12, 13, 14};
        for (unsigned c : CODES) looks.push_back({true, c, 0});     // plane A by the code, B under it alone
        for (unsigned c : CODES) looks.push_back({true, 0, c});     // plane B by the code, A always transparent
        looks.push_back({false, 8, 8});                             // both mixed, by the weights
        for (const Look &l : looks) {
            part.put(0x200400, {0xc3000002, 0x80202020, 0x81fcfcfc, 0x850000fc, 0xc6202020, 0xdc000000 | uint32_t(wb0),
                                word(4), word(5), word(6), word(7), 0x50210000});
            part.put(0x400, {0x78000000, 0xc0000303 | uint32_t(nr) << 19,
                             0xc1000000 | uint32_t(l.overlay) << 23 | l.tb << 8 | l.ta, 0xc2000000, 0xc3000000,
                             0x80101010, 0x81fc0000, 0x8200fc00, 0x83fcfc00, 0xc4101010, 0xc7000000,
                             0xd800000c, 0xdb000000 | uint32_t(wa0), 0xcd00200a, 0xce000000, word(0), word(1), word(2), word(3),
                             0xcf008001, 0xcf01ffff, 0x10000000, 0x50010000});
            part.shown();
            unsigned wrong = 0, first = 0;
            for (unsigned line = 0; line < 2; ++line)
                for (unsigned px = 0; px < 768; ++px) {
                    const State &w = want[line][px];
                    const bool ka = key_a[384 * line + px / 2], kb = key_b[384 * line + px / 2];
                    const bool there_a = !transparent(l.ta, ka, w.f), there_b = !transparent(l.tb, kb, w.f);
                    const bool show_a = there_a, show_b = there_b && !(l.overlay && there_a);
                    const int ar = ka ? 16 : 252, ag = ka ? 16 : 0, ab = ka ? 16 : 0;   // CLUT 0 is A's key colour
                    const int br = kb ? 32 : 0, bg = kb ? 32 : 0, bb = kb ? 32 : 252;   // and B's
                    auto e = [](bool shown, int c) { return shown ? c - 16 : 0; };
                    const uint32_t expect = !show_a && !show_b ? 0xff1010 :
                        level(e(show_a, ar), w.wa, e(show_b, br), w.wb) << 16 | level(e(show_a, ag), w.wa, e(show_b, bg), w.wb) << 8 |
                        level(e(show_a, ab), w.wa, e(show_b, bb), w.wb);
                    if (part.pixel(line, px) != expect && !wrong++) first = line << 16 | px;
                }
            if (wrong) std::printf("  trial %u TA %u TB %u: first wrong pixel line %u x %u\n", trial, l.ta, l.tb, first >> 16, first & 0xffff);
            char name[96];
            std::snprintf(name, sizeof name, "regions, NR %d, set %u: %s TA %u TB %u in every pixel", nr, trial,
                          l.overlay ? "overlay" : "mix", l.ta, l.tb);
            equal(name, wrong, 0);
        }
    }
    equal("regions: operations carried out with NR clear", carried[0] > 20, 1);
    equal("regions: and with NR set", carried[1] > 20, 1);
}

// Double resolution, sections 5.2, 6.2.2 and 7.2, against the rules
// restated here: CLUT4 bitmaps and run-length files of pixel pairs on each
// plane, alone, over and under the other plane at normal resolution in
// CLUT7 or DYUV, and mixed; every CLUT entry a colour of its own, so that a
// wrong bank or a wrong nibble shows.
void doubles() {
    constexpr uint32_t A = 0x010000, B = 0x210000, RA = 0x016001, RB = 0x224001, DA = 0x014000, DB = 0x220000;
    constexpr uint32_t BACKDROP = 0xff1010;
    Part part;
    part.keep = true;
    part.reset();
    part.end_swap();
    auto colour = [](unsigned e) {   // six bits each
        return uint32_t(e & 63) << 12 | uint32_t((e >> 6) * 16 + 5) << 6 | ((e * 29 + 7) & 63);
    };
    auto load = [&](unsigned e) { return uint32_t(0x80 | (e & 63)) << 24 | (colour(e) >> 12) << 18 | (colour(e) >> 6 & 63) << 10 | (colour(e) & 63) << 2; };
    {
        std::vector<uint32_t> program;
        for (unsigned bank = 0; bank < 4; ++bank) {
            program.push_back(0xc3000000 | bank);
            for (unsigned e = 0; e < 64; ++e) program.push_back(load(64 * bank + e));
        }
        program.push_back(0x10000000);
        program.push_back(0x50010000);
        uint32_t at = 0x400;
        for (uint32_t instr : program) { part.put(at, instr); at += 4; }
        part.put(0x200400, {0x10000000, 0x50210000});
        part.write(DCR2, 0x0200);
        part.write(DCR1, 0xc200);
        part.shown();
    }
    const unsigned KEY_A = 3, KEY_B = 128 + 5;      // CLUT4 colours 3 of plane A and 5 of plane B
    // Two lines of bitmap bytes for each plane, and DYUV for plane A.
    uint32_t seed = 4242;
    auto rnd = [&](unsigned n) { seed = seed * 1103515245u + 12345u; return (seed >> 8) % n; };
    uint8_t bytes_a[768], bytes_b[768];
    for (unsigned n = 0; n < 768; n += 2) {
        for (unsigned k = n; k < n + 2; ++k) { bytes_a[k] = uint8_t(rnd(256)); bytes_b[k] = uint8_t(rnd(256)); }
        part.write(A + n, uint16_t(bytes_a[n] << 8 | bytes_a[n + 1]));
        part.write(B + n, uint16_t(bytes_b[n] << 8 | bytes_b[n + 1]));
        part.write(DA + n, uint16_t(rnd(65536) & 0x3333));
        part.write(DB + n, uint16_t(rnd(65536) & 0x3333));
    }
    // Lists of pixel pairs, section 6.2.2: three lines each, bit 3 of each byte either way; the
    // second line's last run is cut at the width, the others end in a count of zero.
    auto pairs = [&](uint32_t addr, std::vector<std::vector<uint8_t>> &want) {
        std::vector<uint8_t> list;
        want.assign(3, {});
        for (unsigned line = 0; line < 3; ++line) {
            const unsigned stop = line == 1 ? 384 : 60 + rnd(300);
            unsigned x = 0;
            auto pair = [&] { return uint8_t(rnd(8) << 4 | rnd(2) << 3 | rnd(8)); };
            auto put = [&](uint8_t b, unsigned n) {
                for (; n && x < 384; --n, ++x) { want[line].push_back(b >> 4 & 7); want[line].push_back(b & 7); }
            };
            while (x < stop) {
                const uint8_t b = pair();
                if (rnd(3) == 0) { list.push_back(b); put(b, 1); continue; }
                const unsigned n = line == 1 && x > 300 ? 200 : 2 + rnd(rnd(4) ? 12 : 120);
                list.push_back(0x80 | b);
                list.push_back(uint8_t(n));
                put(b, n);
            }
            if (x < 384) { const uint8_t b = pair(); list.push_back(0x80 | b); list.push_back(0); put(b, 384); }
        }
        list.push_back(0x55);
        if (!(list.size() & 1)) list.push_back(0x55);
        part.bytes(addr - 1, {0x55, list[0]});
        for (size_t n = 1; n + 1 < list.size(); n += 2) part.bytes(addr + uint32_t(n), {list[n], list[n + 1]});
    };
    std::vector<std::vector<uint8_t>> runs_a, runs_b;
    pairs(RA, runs_a);
    pairs(RB, runs_b);

    // What a plane shows at a double-resolution pixel: a CLUT entry, or -1 for DYUV.
    enum Kind { OFF, CLUT7, CLUT4, PAIRS, DYUV };
    auto entry = [&](Kind kind, bool b, unsigned line, unsigned px) -> int {
        const uint8_t byte = (b ? bytes_b : bytes_a)[384 * line + px / 2];
        switch (kind) {
        case CLUT7: return (b ? 128 : 0) + (byte & 127);
        case CLUT4: return (b ? 128 : 0) + (px & 1 ? byte & 15 : byte >> 4);
        case PAIRS: return (b ? 128 : 0) + (b ? runs_b : runs_a)[line][px];
        default: return -1;
        }
    };
    struct Look {
        const char *name;
        Kind a, b;
        unsigned ta, tb;                   // table 5-19: 0 always, 1 the key, 8 never transparent
        bool overlay, b_front;
        unsigned wa, wb, lines;
    };
    const Look looks[] = {
        {"CLUT4 plane A alone", CLUT4, CLUT7, 8, 0, true, false, 63, 63, 2},
        {"CLUT4 plane B alone", CLUT7, CLUT4, 0, 8, true, false, 63, 63, 2},
        {"CLUT4 plane A over CLUT7 plane B where its key is false", CLUT4, CLUT7, 1, 8, true, false, 63, 63, 2},
        {"CLUT7 plane A under CLUT4 plane B in front", CLUT7, CLUT4, 8, 1, true, true, 63, 63, 2},
        {"CLUT4 plane A over CLUT4 plane B", CLUT4, CLUT4, 1, 1, true, false, 63, 63, 2},
        {"CLUT4 planes mixed", CLUT4, CLUT4, 1, 1, false, false, 40, 23, 2},
        {"CLUT7 plane A and CLUT4 plane B mixed", CLUT7, CLUT4, 8, 1, false, false, 21, 50, 2},
        {"CLUT4 plane B in front of DYUV plane A", DYUV, CLUT4, 8, 1, true, true, 63, 63, 2},
        {"DYUV plane A over CLUT4 plane B", DYUV, CLUT4, 1, 8, true, false, 63, 63, 2},
        {"CLUT4 plane A over DYUV plane B", CLUT4, DYUV, 1, 8, true, false, 63, 63, 2},
        {"DYUV plane B in front of CLUT4 plane A", CLUT4, DYUV, 8, 1, true, true, 63, 63, 2},
        {"pairs on plane A alone", PAIRS, CLUT7, 8, 0, true, false, 63, 63, 3},
        {"pairs on plane B alone", CLUT7, PAIRS, 0, 8, true, false, 63, 63, 3},
        {"pairs on plane A over CLUT4 plane B", PAIRS, CLUT4, 1, 8, true, false, 63, 63, 2},
    };
    auto code = [](Kind k) { return k == CLUT7 ? 3u : k == DYUV ? 5u : 11u; };
    auto show = [&](const Look &l) {
        const bool cm1 = l.a == CLUT4 || l.a == PAIRS, cm2 = l.b == CLUT4 || l.b == PAIRS;
        const uint32_t at_a = l.a == PAIRS ? RA : l.a == DYUV ? DA : A, at_b = l.b == PAIRS ? RB : l.b == DYUV ? DB : B;
        part.write(DCR2, cm2 ? 0x0a00 : 0x0200);
        part.write(DCR1, cm1 ? 0xca00 : 0xc200);
        // Plane B says four bits a pixel the Green Book's way (BP, bits 9-8, with bit 10), plane A table 5-12's (CM, bit 4).
        part.put(0x200400, {0x78000000u | (cm2 ? 0x500u : 0x400u) | (l.b == PAIRS ? 2u : 0u), 0xc6000000 | load(KEY_B) & 0xffffff, 0xc9000000,
                            0xdc000000 | l.wb, 0xcb806040, 0x10000000, 0x50000000 | at_b});
        part.put(0x400, {0x78000000u | (cm1 ? 0x10u : 0u) | (l.a == PAIRS ? 2u : 0u), 0xc0000000 | code(l.b) << 8 | code(l.a),
                         0xc1000000 | uint32_t(l.overlay) << 23 | l.tb << 8 | l.ta, 0xc2000000 | uint32_t(l.b_front),
                         0xc4000000 | load(KEY_A) & 0xffffff, 0xc7000000, 0xd800000c, 0xdb000000 | l.wa, 0xce000000,
                         0xca408080, 0x10000000, 0x50000000 | at_a});
        return part.shown();
    };
    // DYUV plane A by itself, for the looks with it: section 7.1 is checked in picture().
    const Look alone = {"", DYUV, CLUT7, 8, 0, true, false, 63, 63, 2};
    show(alone);
    const std::vector<Part::Row> dyuv(part.picture.begin(), part.picture.begin() + 2);
    const Look alone_b = {"", CLUT7, DYUV, 0, 8, true, false, 63, 63, 2};
    show(alone_b);
    const std::vector<Part::Row> dyuv_b(part.picture.begin(), part.picture.begin() + 2);
    auto level = [](int ea, int wa, int eb, int wb) {
        const int v = ((ea * wa + eb * wb) >> 6) + 16;
        return uint32_t(v < 0 ? 0 : v > 255 ? 255 : v);
    };
    for (const Look &l : looks) {
        show(l);
        unsigned wrong = 0, first = 0, keyed = 0;
        for (unsigned line = 0; line < l.lines; ++line)
            for (unsigned px = 0; px < 768; ++px) {
                const int ea = entry(l.a, false, line, px), eb = entry(l.b, true, line, px);
                const bool ka = ea == int(KEY_A), kb = eb == int(KEY_B);
                keyed += ka || kb;
                const bool there_a = l.ta == 8 || (l.ta == 1 && !ka), there_b = l.tb == 8 || (l.tb == 1 && !kb);
                const bool show_a = there_a && !(l.overlay && l.b_front && there_b);
                const bool show_b = there_b && !(l.overlay && !l.b_front && there_a);
                uint32_t want;
                if (!show_a && !show_b) want = BACKDROP;
                else if (show_a && ea < 0) want = dyuv[line][px];
                else if (show_b && !show_a && eb < 0) want = dyuv_b[line][px];
                else {
                    const uint32_t ca = show_a ? colour(ea) : 0, cb = show_b ? colour(eb) : 0;
                    want = 0;
                    for (int c = 2; c >= 0; --c) {
                        const int va = int(ca >> (6 * c) & 63) << 2, vb = int(cb >> (6 * c) & 63) << 2;
                        want = want << 8 | level(show_a ? va - 16 : 0, int(l.wa), show_b ? vb - 16 : 0, int(l.wb));
                    }
                }
                if (part.pixel(line, px) != want && !wrong++) { first = line << 16 | px; std::printf("    got %06x want %06x ea %d eb %d\n", part.pixel(line, px), want, ea, eb); }
            }
        if (wrong) std::printf("  %s: %u wrong, the first line %u x %u\n", l.name, wrong, first >> 16, first & 0xffff);
        equal(std::string("double resolution: ") + l.name + ", every pixel", wrong, 0);
        if (l.ta == 1 || l.tb == 1) equal(std::string("double resolution: ") + l.name + " has key pixels", keyed > 20, 1);
    }
    bool both = false;
    for (unsigned px = 0; px < 768; px += 2) both = both || (bytes_a[px / 2] >> 4) != (bytes_a[px / 2] & 15);
    equal("double resolution: the two pixels of a byte differ somewhere", both, 1);

    // The CM bit, which the ICA's load display parameters instruction sets, and the coding
    // method disagreeing: a transparent plane, the other plane showing.
    for (int n = 0; n < 4; ++n) {
        const bool cm2 = n & 1, runs = n & 2;
        part.write(DCR1, 0xc200);
        part.write(DCR2, cm2 ? 0x0a00 : 0x0200);
        part.put(0x200400, {0x78000000u | (cm2 ? 0x10u : 0u) | (runs ? 2u : 0u), 0xdc00003f, 0x10000000, 0x50000000 | (runs ? RB : B)});
        part.put(0x400, {0x78000000, 0xc0000003 | (cm2 ? 3u : 11u) << 8, 0xc1800808, 0xc2000001,
                         0xdb00003f, 0x10000000, 0x50000000 | A});
        part.shown();
        const int ea = entry(CLUT7, false, 0, 0);
        uint32_t want = 0;
        for (int c = 2; c >= 0; --c) want = want << 8 | level((int(colour(ea) >> (6 * c) & 63) << 2) - 16, 63, 0, 0);
        char name[96];
        std::snprintf(name, sizeof name, "double resolution: plane B with CM %s and %s in a %s file is transparent",
                      cm2 ? "set" : "clear", cm2 ? "CLUT7" : "CLUT4", runs ? "run-length" : "bitmap");
        equal(name, part.pixel(0, 0) == want && part.pixel(0, 1) == want, 1);
    }
    for (int n = 0; n < 4; ++n) {
        const bool cm1 = n & 1, runs = n & 2;
        part.write(DCR1, cm1 ? 0xca00 : 0xc200);
        part.write(DCR2, 0x0200);
        part.put(0x200400, {0x78000000, 0xdc00003f, 0x10000000, 0x50000000 | B});
        part.put(0x400, {0x78000000u | (cm1 ? 0x10u : 0u) | (runs ? 2u : 0u), 0xc0000300 | (cm1 ? 3u : 11u), 0xc1800808, 0xc2000000,
                         0xdb00003f, 0x10000000, 0x50000000 | (runs ? RA : A)});
        part.shown();
        const int eb = entry(CLUT7, true, 0, 0);
        uint32_t want = 0;
        for (int c = 2; c >= 0; --c) want = want << 8 | level((int(colour(eb) >> (6 * c) & 63) << 2) - 16, 63, 0, 0);
        char name[96];
        std::snprintf(name, sizeof name, "double resolution: CM %s with %s in a %s file is a transparent plane",
                      cm1 ? "set" : "clear", cm1 ? "CLUT7" : "CLUT4", runs ? "run-length" : "bitmap");
        equal(name, part.pixel(0, 0) == want && part.pixel(0, 1) == want, 1);
    }

    // Both planes in CLUT4 with a DRAM a clock slow and the processor in it.
    show(looks[4]);
    part.slow = 1;
    {
        const unsigned start = part.fields_out;
        unsigned n = 0;
        while (part.fields_out < start + 3) part.write(0x8000 + 2 * (n++ & 0xff), 0);
    }
    part.slow = 0;
    const std::vector<Part::Row> slow_rows(part.picture.begin(), part.picture.begin() + 2);
    show(looks[4]);
    const std::vector<Part::Row> fast(part.picture.begin(), part.picture.begin() + 2);
    unsigned wrong = 0;
    for (unsigned line = 0; line < 2; ++line)
        for (unsigned px = 0; px < 768; ++px) wrong += slow_rows[line][px] != fast[line][px];
    equal("double resolution: both planes in CLUT4 are read in time with a DRAM a clock slow", wrong, 0);
}


// RGB555, section 7.3 and figure 7-4, against the rules restated here: two
// lines of random pixels, each a byte from channel 1 (T, red and green's top)
// and a byte from channel 2, shown on plane B with plane A hidden, under the
// transparency codes that can see them, region control, and mixing.
void direct() {
    constexpr uint32_t A = 0x010000, B = 0x210000, RA = 0x016001, RB = 0x224001;
    constexpr uint32_t BACKDROP = 0xff1010;
    Part part;
    part.keep = true;
    part.reset();
    part.end_swap();
    uint32_t seed = 9090;
    auto rnd = [&](unsigned n) { seed = seed * 1103515245u + 12345u; return (seed >> 8) % n; };
    uint16_t pixels[768];
    for (unsigned n = 0; n < 768; n += 2) {
        for (unsigned k = n; k < n + 2; ++k) pixels[k] = uint16_t(rnd(65536));
        part.write(A + n, uint16_t((pixels[n] & 0xff00) | pixels[n + 1] >> 8));
        part.write(B + n, uint16_t((pixels[n] & 0xff) << 8 | (pixels[n + 1] & 0xff)));
    }
    // Plane A's CLUT and key, so that a plane A shown would show.
    part.put(0x200400, {0x10000000, 0x50210000});
    part.write(DCR2, 0x0200);
    part.write(DCR1, 0xc200);
    struct Look {
        const char *name;
        unsigned method_a, ta, tb;
        bool overlay;
        unsigned wb;
        bool region;
    };
    const Look looks[] = {
        {"never transparent, plane A in CLUT7 hidden", 3, 8, 8, true, 63, false},
        {"plane A's method CLUT8's code: still RGB555", 1, 8, 8, true, 63, false},
        {"transparent where T is set", 0, 0, 2, true, 63, false},
        {"transparent where T is clear", 0, 0, 10, true, 63, false},
        {"the colour key, every colour masked, is false", 3, 0, 1, true, 63, false},
        {"transparent in region 0", 0, 0, 3, true, 63, true},
        {"mixed with a weight", 3, 8, 8, false, 40, false},
    };
    auto level = [](int e, int w) {
        const int v = ((e * w) >> 6) + 16;
        return uint32_t(v < 0 ? 0 : v > 255 ? 255 : v);
    };
    for (const Look &l : looks) {
        part.put(0x200400, {0x78000000, 0xc6202020, 0xc9fcfcfc, 0xdc000000 | l.wb, 0x10000000, 0x50000000 | B});
        part.put(0x400, {0x78000000, 0xc0000100 | l.method_a, 0xc1000000 | uint32_t(l.overlay) << 23 | l.tb << 8 | l.ta,
                         0xc2000000, 0xc3000000, 0x80fc0000, 0x81fc0000, 0x82fc0000, 0x83fc0000, 0xc4fc0000, 0xc7fcfcfc,
                         0xd800000c, 0xdb00003f, 0xce000000,
                         l.region ? 0xd090012c : 0xd0000000, 0xd18001f4, 0xd2000000, 0x10000000, 0x50000000 | A});
        part.shown();
        unsigned wrong = 0, first = 0, hidden = 0;
        for (unsigned line = 0; line < 2; ++line)
            for (unsigned px = 0; px < 768; ++px) {
                const uint16_t p = pixels[384 * line + px / 2];
                const bool t = p & 0x8000, rf0 = l.region && px >= 300 && px < 500;
                bool transparent = l.tb == 2 ? t : l.tb == 10 ? !t : l.tb == 3 ? rf0 : false;
                hidden += transparent;
                const int r = (p >> 10 & 31) << 3, g = (p >> 5 & 31) << 3, b = (p & 31) << 3;
                const uint32_t want = transparent ? BACKDROP :
                    level(r - 16, int(l.wb)) << 16 | level(g - 16, int(l.wb)) << 8 | level(b - 16, int(l.wb));
                if (part.pixel(line, px) != want && !wrong++) {
                    first = line << 16 | px;
                    std::printf("    got %06x want %06x\n", part.pixel(line, px), want);
                }
            }
        if (wrong) std::printf("  %s: %u wrong, the first line %u x %u\n", l.name, wrong, first >> 16, first & 0xffff);
        equal(std::string("RGB555: ") + l.name + ", every pixel", wrong, 0);
        if (l.tb != 8 && l.tb != 1) equal(std::string("RGB555: ") + l.name + " has pixels both ways", hidden > 50 && hidden < 1400, 1);
    }

    // T is false for a CLUT pixel, though its byte's top bit is set, and plane B's though channel 1's
    // is: code 2 never transparent, 10 always. Plane A is read, and always transparent, for plane B's.
    for (int n = 0; n < 4; ++n) {
        const bool b = n & 1, inverse = n & 2;
        const unsigned code = inverse ? 10 : 2;
        part.put(0x200400, {0x78000000, 0xdc00003f, 0x10000000, 0x50000000 | B});
        part.put(0x400, {0x78000000, 0xc0000000 | (b ? 0x303u : 0x3u), 0xc1800000 | (b ? code << 8 : code), 0xc2000000,
                         0xd800000c, 0xdb00003f, 0xd0000000, 0x10000000, 0x50000000 | A});
        part.shown();
        unsigned backdrop = 0, top = 0;
        for (unsigned line = 0; line < 2; ++line)
            for (unsigned px = 0; px < 768; ++px) {
                backdrop += part.pixel(line, px) == BACKDROP;
                top += (b ? pixels[384 * line + px / 2] & 0x80 : pixels[384 * line + px / 2] & 0x8000) != 0;
            }
        char name[96];
        std::snprintf(name, sizeof name, "RGB555: code %u on a CLUT7 plane %c sees no transparency bit", code, b ? 'B' : 'A');
        equal(name, backdrop == (inverse ? 1536u : 0u) && top > 300 && top < 1236, 1);
    }

    // Both CM bits clear and bitmaps on both channels, or plane B is transparent.
    for (int n = 0; n < 4; ++n) {
        const bool cm = n < 2, ch2 = n & 1;
        part.write(DCR1, cm && !ch2 ? 0xca00 : 0xc200);
        part.write(DCR2, cm && ch2 ? 0x0a00 : 0x0200);
        part.put(0x200400, {0x78000000u | (cm && ch2 ? 0x10u : 0u) | (!cm && ch2 ? 2u : 0u), 0xdc00003f, 0x10000000,
                            0x50000000 | (!cm && ch2 ? RB : B)});
        part.put(0x400, {0x78000000u | (cm && !ch2 ? 0x10u : 0u) | (!cm && !ch2 ? 2u : 0u), 0xc0000100, 0xc1800800, 0xc2000000,
                         0xd800000c, 0xd0000000, 0x10000000, 0x50000000 | (!cm && !ch2 ? RA : A)});
        part.shown();
        char name[96];
        std::snprintf(name, sizeof name, "RGB555: %s on channel %d is a transparent plane", cm ? "CM set" : "a run-length file", ch2 ? 2 : 1);
        equal(name, part.pixel(0, 0) == BACKDROP && part.pixel(1, 767) == BACKDROP, 1);
    }

    // With a DRAM a clock slow and the processor in it.
    part.write(DCR1, 0xc200);
    part.write(DCR2, 0x0200);
    part.put(0x200400, {0x78000000, 0xdc00003f, 0x10000000, 0x50000000 | B});
    part.put(0x400, {0x78000000, 0xc0000100, 0xc1800800, 0xc2000000, 0xd800000c, 0xd0000000, 0x10000000, 0x50000000 | A});
    part.shown();
    const std::vector<Part::Row> fast(part.picture.begin(), part.picture.begin() + 2);
    part.slow = 1;
    {
        const unsigned start = part.fields_out;
        unsigned n = 0;
        while (part.fields_out < start + 3) part.write(0x8000 + 2 * (n++ & 0xff), 0);
    }
    part.slow = 0;
    unsigned wrong = 0;
    for (unsigned line = 0; line < 2; ++line)
        for (unsigned px = 0; px < 768; ++px) wrong += part.picture[line][px] != fast[line][px];
    equal("RGB555: read in time with a DRAM a clock slow", wrong, 0);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    swap_and_decode();
    rom_delay();
    dram_banks();
    lines_and_fields();
    watchdog();
    interrupt();
    control();
    slot_timing();
    picture();
    regions();
    doubles();
    direct();
    equal("DRAM rows: no burst crosses one", row_crossings, 0);
    equal("DRAM rows: bursts were cut at a row's end", row_ends > 0, 1);
    std::printf(failures ? "cdi_mcd212: %d failures\n" : "cdi_mcd212: PASS\n", failures);
    return failures ? 1 : 0;
}
