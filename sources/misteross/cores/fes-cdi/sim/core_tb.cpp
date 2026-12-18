// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_core on the DE25's board SDRAM (cdi_core_bench): the ROM is loaded
// through the core's load port, and this bench's own program runs from it.
// It reads and writes both DRAM banks by word and by byte, reads the ROM,
// fills a bitmap and shows it in both planes while it keeps the DRAM busy,
// then runs code that changes ROM and DRAM rows at every step; what it read it
// writes to h2000-h20FF, which the bench watches on the processor's bus.
//
// Clocks: the SDRAM controller's mem_clk at 90 MHz, cut into STEPS steps
// for the PHY's capture clock, and the machine's clk at a third of it with
// its rising edges on mem_clk's.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_core_bench.h"
#include "verilated.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <map>
#include <string>
#include <vector>

#ifndef STEPS
#define STEPS 8
#endif
#ifndef CAP_STEP
#define CAP_STEP (STEPS / 2)
#endif
static_assert(STEPS >= 2 && STEPS % 2 == 0, "STEPS is even");

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr uint32_t ROM = 0x400000, ENTRY = 0x400400, DCR1 = 0x4ffff2;
constexpr unsigned RATIO = 3;              // mem_clk clocks a machine clock

using Words = std::vector<uint16_t>;
Words operator+(Words a, const Words &b) {
    a.insert(a.end(), b.begin(), b.end());
    return a;
}
Words address(uint32_t a) { return {uint16_t(a >> 16), uint16_t(a)}; }
Words word_to(uint16_t value, uint32_t to) { return Words{0x33fc, value} + address(to); }     // MOVE.W #v,to
Words byte_to(uint8_t value, uint32_t to) { return Words{0x13fc, value} + address(to); }      // MOVE.B #v,to
Words long_to(uint32_t value, uint32_t to) { return Words{0x23fc} + address(value) + address(to); }
Words copy_byte(uint32_t from, uint32_t to) { return Words{0x13f9} + address(from) + address(to); }
Words copy_word(uint32_t from, uint32_t to) { return Words{0x33f9} + address(from) + address(to); }
Words count(uint32_t at) { return Words{0x5279} + address(at); }                              // ADDQ.W #1,at
const Words STOP = {0x4e72, 0x2700};

struct Core {
    Vcdi_core_bench top;
    uint64_t steps = 0, clocks = 0;        // machine clocks
    std::map<uint32_t, uint16_t> wrote;    // the program's writes to h2000-h20FF, by address
    std::map<uint32_t, uint64_t> wrote_at; // and the clock of each
    uint64_t de_clock = 0, stop_clock = 0, waits = 0, rom_waits = 0, ready_clock = 0;
    unsigned shown = 0, other = 0;          // active pixels plane A's red, and not
    std::vector<uint8_t> image;            // the ROM loaded
    unsigned rom_reads = 0, rom_wrong = 0; // ROM reads answered, and with a word not the ROM's
    unsigned latest = 0;                   // the latest clock of a channel slot its words were all in by
    bool slot_counted = false;
    int field = -1;                        // vertical blanks begun since DE; pixels counted from the first
    bool was_vblank = false;
    // A board in the digital-video slot, when `board` is set.
    bool board = false, answering = false, iacked = false, dreq_again = false;
    std::vector<uint16_t> board_writes, board_dma;
    std::map<uint32_t, uint16_t> board_mem;   // its memory at hE80000, words
    unsigned iack_level = 0;

    Core() {
        top.pal = 1;
        top.pointer_offscreen = 3;
    }
    // One step of mem_clk's grid.
    void step() {
        const unsigned s = unsigned(steps % STEPS), mem_cycle = unsigned(steps / STEPS);
        top.mem_clk = s < STEPS / 2;
        top.cap_clk = (s + STEPS - CAP_STEP % STEPS) % STEPS < STEPS / 2;
        top.step_clk = steps & 1;
        top.clk = (mem_cycle % RATIO) * STEPS + s < RATIO * STEPS / 2;
        top.eval();
        ++steps;
    }
    // One machine clock, from just after its rising edge to just after the next.
    void clock() {
        const uint64_t end = (steps / (RATIO * STEPS) + 1) * RATIO * STEPS + 1;
        // Watch the processor's bus once the machine's outputs have settled.
        bool seen = false;
        while (steps < end) {
            step();
            if (!seen && steps % (RATIO * STEPS) == STEPS) {
                seen = true;
                observe();
                if (board) slot();
            }
        }
        ++clocks;
    }
    void observe() {
        if (top.bus_req && top.bus_rom && top.bus_done) {
            const uint32_t a = top.rom_addr % image.size();
            const unsigned want = top.bus_word ? unsigned(image[a & ~1u] << 8 | image[a | 1u]) : image[a];
            ++rom_reads;
            rom_wrong += (top.bus_word ? top.bus_rdata : top.bus_rdata & 0xff) != want;
        }
        if (top.bus_req && top.bus_we && top.bus_done) {
            if (top.bus_addr >= 0x2000 && top.bus_addr < 0x2100) {
                if (top.bus_word) wrote[top.bus_addr] = top.bus_wdata;
                else wrote[top.bus_addr] = top.bus_wdata & 0xff;
                wrote_at[top.bus_addr] = clocks;
            }
            if (top.bus_addr == DCR1 && (top.bus_wdata & 0x8000) && !de_clock) {
                de_clock = clocks;
                field = 0;
            }
        }
        waits += top.ram_wait;
        rom_waits += top.rom_wait;
        if (top.channel_slot && top.slot_clock == 0) slot_counted = false;
        if (top.channel_slot && top.slot_words_in && !slot_counted) {
            slot_counted = true;
            latest = std::max(latest, unsigned(top.slot_clock));
        }
        if (top.mem_ready && !ready_clock) ready_clock = clocks;
        // The field on the screen when DE is written keeps the backdrop it
        // had; the ICA sets it in the next vertical blank.
        if (field >= 0 && top.vblank && !was_vblank) ++field;
        was_vblank = top.vblank;
        if (field >= 1 && top.pixel_ce && !top.hblank && !top.vblank)
            ++(top.red == 0xf8 && top.green == 0 && top.blue == 0 ? shown : other);
    }
    // The bench's board: h1A2B3C4D at hE40000, its register at hE04000
    // written, IN4 raised by a write of h1357 there until its acknowledge
    // (vector h60), words of memory at hE80000-hEFFFFF, DMA operands taken
    // (four, then four more once its register is written h2468), and the
    // rest of the slot an error.
    void slot() {
        top.dv_ack = top.dv_err = 0;
        if (answering) { answering = false; return; }   // the edge just past took the answer
        if (top.dv_dack && top.dv_dtc) operand();
        if (!top.dv_req) return;
        answering = true;
        top.dv_ack = 1;
        top.dv_rdata = 0xffff;
        if (top.dv_iack) {
            iack_level = (top.dv_addr >> 1) & 7;
            top.dv_rdata = 0x0060;
            top.dv_irq = 0;
            iacked = true;
        } else if ((top.dv_addr & ~1u) == 0xe40000 && !top.dv_we) {
            top.dv_rdata = top.dv_word ? 0x1a2b : top.dv_addr & 1 ? 0x2b : 0x1a;
        } else if (top.dv_addr >= 0xe80000 && top.dv_addr <= 0xefffff && top.dv_word) {
            if (top.dv_we) board_mem[top.dv_addr] = top.dv_wdata;
            else top.dv_rdata = board_mem.count(top.dv_addr) ? board_mem[top.dv_addr] : 0;
        } else if (top.dv_addr == 0xe04000 && top.dv_we && top.dv_word) {
            board_writes.push_back(top.dv_wdata);
            if (top.dv_wdata == 0x1357) top.dv_irq = 1;
            if (top.dv_wdata == 0x2468) { dreq_again = true; top.dv_dreq = 1; }
        } else {
            top.dv_err = 1;
        }
        // When channel 2 reads the board's own memory, DTC is up from the
        // board's acknowledge to the edge: the operand is the board's own word.
        top.eval();
        if (top.dv_dack && top.dv_dtc) operand();
    }
    void operand() {
        board_dma.push_back(top.dv_ddata);
        top.dv_dreq = board_dma.size() < 4 || (dreq_again && board_dma.size() < 8);
    }
    bool load(const std::vector<uint8_t> &rom) {
        image = rom;
        top.reset = top.mem_reset = 1;
        clock();
        top.mem_reset = 0;
        uint64_t limit = clocks + 100000 + 4 * rom.size();
        for (uint32_t hw = 0; hw < rom.size() / 2;) {
            if (clocks > limit) return false;
            top.load_valid = 1;
            top.load_addr = hw;
            top.load_data = uint16_t(rom[2 * hw] << 8 | rom[2 * hw + 1]);
            const bool taken = top.load_ready;
            clock();
            if (taken) ++hw;
        }
        top.load_valid = 0;
        return true;
    }
    bool run_to_stop(uint64_t limit) {
        top.reset = 0;
        for (uint64_t n = 0; n < limit && !top.stopped; ++n) clock();
        stop_clock = clocks;
        return top.stopped;
    }
};

void boot() {
    Core m;
    std::vector<uint8_t> rom(0x10000, 0xff);
    auto put = [&](uint32_t at, const Words &words) {
        for (uint16_t w : words) {
            rom[at - ROM] = uint8_t(w >> 8);
            rom[at - ROM + 1] = uint8_t(w);
            at += 2;
        }
    };
    constexpr unsigned LOOPS = 3000, STRESS = 500;
    constexpr uint32_t BLOCK = ROM + 0x1000;
    // Channel 1's ICA: CLUT8 in both planes, plane A in front and never
    // transparent, CLUT entry 1 red, and each plane's start; channel 2's
    // loads plane B's start.
    // Plane B is in plane A's SDRAM bank in another row, so that each
    // channel's burst changes row, as two planes of a disc's often do.
    constexpr uint32_t PLANE_A = 0x010000, PLANE_B = 0x210000;
    Words ica;
    uint32_t at = 0x400;
    for (uint32_t instr : {0x78000000u, 0xc0000303u, 0xc1800108u, 0xc2000000u, 0xc3000000u, 0x80101010u, 0x81fc0000u,
                           0xc4101010u, 0xc7000000u, 0xd800000cu, 0xdb00003fu, 0xcd00200au, 0xce000000u, 0xcf008001u,
                           0xcf01ffffu, 0x10000000u, 0x50000000u | PLANE_A}) {
        ica = ica + long_to(instr, at);
        at += 4;
    }
    const Words loop_body = copy_word(0x000100, 0x000300) + count(0x000302);
    put(ROM, address(0x00008000) + address(ENTRY));
    const Words main = word_to(0x1234, 0x000100) + word_to(0x5678, 0x040100) +
               word_to(0x9abc, 0x200100) + word_to(0xdef0, 0x240100) +
               copy_word(0x000100, 0x002000) + copy_word(0x040100, 0x002002) +
               copy_word(0x200100, 0x002004) + copy_word(0x240100, 0x002006) +
               word_to(0x5500, 0x000200) + byte_to(0xa7, 0x000201) + byte_to(0x3c, 0x040200) +
               copy_word(0x000200, 0x002008) + copy_byte(0x040200, 0x00200a) + copy_byte(0x000201, 0x00200b) +
               copy_word(ROM + 4, 0x00200c) + copy_byte(ROM + 6, 0x00200e) + copy_byte(ROM + 7, 0x00200f) +
               // Plane A filled with CLUT8 index 1, a line of 384 bytes for each of 280 lines.
               Words{0x41f9} + address(PLANE_A) + Words{0x223c} + address(0x01010101) +    // LEA A,A0; MOVE.L #,D1
               Words{0x303c, uint16_t(384 * 280 / 4 - 1), 0x20c1, 0x51c8, 0xfffc} +         // MOVE.W #n,D0; MOVE.L D1,(A0)+; DBF
               ica + long_to(0x50000000 | PLANE_B, 0x200400) +
               // The display on, both planes, then the DRAM kept busy.
               word_to(0x0200, 0x4fffe2) + word_to(0xc200, DCR1) +
               word_to(0x0000, 0x000302) + Words{0x303c, uint16_t(LOOPS - 1)} +    // MOVE.W #n,D0
               loop_body + Words{0x51c8, uint16_t(-2 * int(loop_body.size()) - 2)} +   // DBF D0,loop
               copy_word(0x000302, 0x002010) + copy_word(0x000300, 0x002012) +
               // Then a chain of eight blocks 8K bytes apart in the ROM, so
               // that each is a new row in one SDRAM bank, each reading a
               // word 2K bytes on in plane A, a new DRAM row; their sum kept.
               Words{0x4243, 0x303c, uint16_t(STRESS - 1), 0x4ef9} + address(BLOCK);    // CLR.W D3; MOVE.W #n,D0; JMP block 0
    const uint32_t done = ENTRY + 2 * uint32_t(main.size());
    put(ENTRY, main + Words{0x33c3} + address(0x002014) + STOP);                       // MOVE.W D3,$2014
    for (uint32_t k = 0; k < 8; ++k) {
        const Words read = Words{0x3410, 0xd642, 0xd0fc, 0x0802};                       // MOVE.W (A0),D2; ADD.W D2,D3; ADDA.W #$802,A0
        const uint32_t at = BLOCK + 0x2000 * k;
        if (k == 0) put(at, Words{0x41f9} + address(PLANE_A) + read + Words{0x4ef9} + address(at + 0x2000));
        else if (k < 7) put(at, read + Words{0x4ef9} + address(at + 0x2000));
        else put(at, read + Words{0x51c8, 0x0008, 0x4ef9} + address(done) + Words{0x4ef9} + address(BLOCK));   // DBF D0,again; JMP done; again: JMP block 0
    }
    equal("load: the ROM went in", m.load(rom), 1);
    equal("load: the controller was ready", m.top.mem_ready, 1);
    equal("boot: the program ran to its STOP", m.run_to_stop(3000000), 1);
    equal("DRAM: bank 1, lower half", m.wrote[0x2000], 0x1234);
    equal("DRAM: bank 2, lower half", m.wrote[0x2002], 0x5678);
    equal("DRAM: bank 1, upper half", m.wrote[0x2004], 0x9abc);
    equal("DRAM: bank 2, upper half", m.wrote[0x2006], 0xdef0);
    equal("DRAM: a byte written into a word", m.wrote[0x2008], 0x55a7);
    equal("DRAM: bytes read back, even and odd", uint32_t(m.wrote[0x200a]) << 8 | m.wrote[0x200b], 0x3ca7);
    equal("ROM: a word", m.wrote[0x200c], uint16_t(ENTRY >> 16));
    equal("ROM: bytes, even and odd", uint32_t(m.wrote[0x200e]) << 8 | m.wrote[0x200f], ENTRY & 0xffff);
    equal("DRAM busy through the display: every count kept", m.wrote[0x2010], LOOPS);
    equal("DRAM busy through the display: the copies right", m.wrote[0x2012], 0x1234);
    equal("ROM and DRAM changing rows through the display: the sum of the words read", m.wrote[0x2014], (8 * STRESS * 0x0101) & 0xffff);
    for (unsigned n = 0; n < 2 * 312 * 1920; ++n) m.clock();
    std::printf("     %llu clocks from DE to STOP, processor waited %llu clocks for the DRAM and %llu for the ROM, %u refreshes in %llu clocks, pixels %u red %u other\n",
                (unsigned long long)(m.stop_clock - m.de_clock), (unsigned long long)m.waits, (unsigned long long)m.rom_waits, m.top.refreshes,
                (unsigned long long)m.clocks, m.shown, m.other);
    equal("picture: plane A's red, and nothing else", m.shown > 300000 && m.other == 0, 1);
    equal("no channel slot's words were late", m.top.ram_late, 0);
    equal("every ROM read was answered with the ROM's word", m.rom_reads > 10000 && m.rom_wrong == 0, 1);
    // They are due on the slot's 10th clock; a clock to spare.
    std::printf("     the latest channel slot had its words in on its clock %u\n", m.latest);
    equal("every channel slot's words were in by its 9th clock", m.latest <= 9, 1);
    equal("the queue never overran", m.top.queue_full, 0);
    equal("the SDRAM saw no timing violation", m.top.violations, 0);
    equal("refresh started only in the MCD212's windows", m.top.refresh_outside, 0);
    equal("and the windows were open often enough that none had to start outside them", m.top.refresh_forced, 0);
    // tREFI is 7.8 us, 234 machine clocks, owed from when the controller is
    // ready; it may be 8 behind.
    equal("refresh kept up", (m.top.refreshes + 9) * 234 >= m.clocks - m.ready_clock, 1);
}

// The digital-video slot, with a board in it and empty.
void slot(bool fitted) {
    Core m;
    m.board = fitted;
    m.top.dv_fitted = fitted;
    m.top.dv_dreq = fitted;
    std::vector<uint8_t> rom(0x10000, 0xff);
    auto put = [&](uint32_t at, const Words &words) {
        for (uint16_t w : words) {
            rom[at - ROM] = uint8_t(w >> 8);
            rom[at - ROM + 1] = uint8_t(w);
            at += 2;
        }
    };
    constexpr uint32_t BUS_ERROR = ROM + 0x800, LEVEL4 = ROM + 0x900, DMA1 = 0x80004000, DMA2 = 0x80004040, DMACTL = 0x3025c2;
    put(ROM, address(0x00008000) + address(ENTRY));
    // The bus error stops; the interrupt marks that it ran.
    put(BUS_ERROR, word_to(0xbbbb, 0x002006) + STOP);
    put(LEVEL4, word_to(0x4444, 0x002004) + Words{0x4e73});                    // RTE
    const Words dma_wait = Words{0x0839, 0x0007} + address(DMA2) + Words{0x67f6};  // BTST #7,CSR; BEQ.S back
    const Words dma1_wait = Words{0x0839, 0x0007} + address(DMA1) + Words{0x67f6};
    // Fitted only: channel 2 from the board's own memory, and channel 1 from
    // the MCD221's RAM (as a CD sector comes) into the board's memory.
    const Words board_dma = !fitted ? Words{} :
        word_to(0x5151, 0xe80010) + word_to(0x6262, 0xe80012) + word_to(0x7373, 0xe80014) + word_to(0x8484, 0xe80016) +
        word_to(0x2468, 0xe04000) +
        byte_to(0xff, DMA2) + long_to(0xe80010, DMA2 + 0x0c) + word_to(4, DMA2 + 0x0a) +
        byte_to(0x04, DMA2 + 6) + byte_to(0x12, DMA2 + 5) + byte_to(0x30, DMA2 + 4) + byte_to(0x80, DMA2 + 7) +
        dma_wait +
        word_to(0x9a01, 0x300100) + word_to(0x9a02, 0x300102) + word_to(0x9a03, 0x300104) + word_to(0x9a04, 0x300106) +
        byte_to(0xff, DMA1) + long_to(0xe80100, DMA1 + 0x0c) + word_to(4, DMA1 + 0x0a) +
        byte_to(0x04, DMA1 + 6) + byte_to(0x92, DMA1 + 5) + byte_to(0x30, DMA1 + 4) + byte_to(0x80, DMA1 + 7) +
        word_to(0x6000 | 0x100 >> 1, DMACTL) +
        dma1_wait + word_to(0x6666, 0x00200c);
    // The MCD212's watchdog on (CSR1W bit 0), as the system ROM has it: it
    // ends a cycle nothing answers, which is how an empty slot answers.
    put(ENTRY, word_to(0x0001, 0x4ffff0) + long_to(BUS_ERROR, 0x000008) + long_to(LEVEL4, 0x60 * 4) +
               copy_word(0xe40000, 0x002000) + copy_byte(0xe40001, 0x002002) +
               word_to(0x1357, 0xe04000) + Words{0x46fc, 0x2000} +                    // MOVE #$2000,SR: the level 4 taken
               Words{0x4e71, 0x4e71, 0x4e71, 0x4e71} +
               word_to(0x1111, 0x003000) + word_to(0x2222, 0x003002) + word_to(0x3333, 0x003004) + word_to(0x4444, 0x003006) +
               // DMA channel 2, as the FMV drivers set it: memory to the device, words, REQ held.
               byte_to(0xff, DMA2) + long_to(0x003000, DMA2 + 0x0c) + word_to(4, DMA2 + 0x0a) +
               byte_to(0x04, DMA2 + 6) + byte_to(0x12, DMA2 + 5) + byte_to(0x30, DMA2 + 4) + byte_to(0x80, DMA2 + 7) +
               dma_wait + word_to(0x5555, 0x002008) + board_dma +
               copy_word(0xe08000, 0x00200a) + STOP);
    equal("slot: the ROM went in", m.load(rom), 1);
    equal("slot: the program ran to a STOP", m.run_to_stop(400000), 1);
    if (fitted) {
        equal("slot: a word read from the board", m.wrote[0x2000], 0x1a2b);
        equal("slot: an odd byte read from the board", m.wrote[0x2002], 0x2b);
        equal("slot: the board took the words written", m.board_writes == std::vector<uint16_t>{0x1357, 0x2468}, 1);
        equal("slot: IN4 was acknowledged at level 4", m.iacked && m.iack_level == 4, 1);
        equal("slot: the board's vector ran", m.wrote[0x2004], 0x4444);
        equal("slot: DMA channel 2 gave the board the four words, in order",
              m.board_dma.size() >= 4 && std::vector<uint16_t>(m.board_dma.begin(), m.board_dma.begin() + 4) == std::vector<uint16_t>{0x1111, 0x2222, 0x3333, 0x4444}, 1);
        equal("slot: the program went on past the DMA", m.wrote[0x2008], 0x5555);
        equal("slot: channel 2 from the board's own memory gave it those words, in order",
              m.board_dma.size() == 8 && std::vector<uint16_t>(m.board_dma.begin() + 4, m.board_dma.end()) == std::vector<uint16_t>{0x5151, 0x6262, 0x7373, 0x8484}, 1);
        equal("slot: channel 1 ran to its end", m.wrote[0x200c], 0x6666);
        equal("slot: channel 1 put the MCD221's words in the board's memory, in order",
              m.board_mem[0xe80100] == 0x9a01 && m.board_mem[0xe80102] == 0x9a02 && m.board_mem[0xe80104] == 0x9a03 && m.board_mem[0xe80106] == 0x9a04, 1);
        equal("slot: an address the board refuses ends in a bus error", m.wrote[0x2006], 0xbbbb);
        std::printf("     refused address to its handler: %llu clocks\n", (unsigned long long)(m.wrote_at[0x2006] - m.wrote_at[0x200c]));
        // The board's error, not the watchdog's, which waits out a whole
        // line (1920 clocks) and more; the 68070's bus error frame takes
        // some 250.
        equal("slot: and that error was the board's, not the watchdog's", m.wrote_at[0x2006] - m.wrote_at[0x200c] < 1000, 1);
        equal("slot: and nothing was read from it", m.wrote.count(0x200a), 0);
    } else {
        equal("empty slot: its first address ends in a bus error", m.wrote[0x2006], 0xbbbb);
        equal("empty slot: and nothing was read", m.wrote.count(0x2000), 0);
    }
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    boot();
    slot(true);
    slot(false);
    std::printf(failures ? "cdi_core: %d failures\n" : "cdi_core: PASS\n", failures);
    return failures ? 1 : 0;
}
