// SPDX-License-Identifier: GPL-3.0-or-later
// DE25 CD-i component through its real computer slave: the atomic transport,
// the GP crossing, the firmware front end, the mailbox, the player and the
// board SDRAM controller against two timing-checking SDRAM chip models
// (cdi_standard_bench). Execution cannot be released before the ROM is
// committed. This bench's own 640 KiB image (its 512 KiB system ROM, then
// an FMV board ROM of hFF bytes) is then uploaded into SDRAM and run: it
// fills a plane with one colour, shows it and stops. The FVC1 frames
// the capture writes into the HPS window must be that colour at every pixel,
// in BGRX order. A hold keeps the ROM, the SDRAM keeps its refresh through
// it, and the player starts again from the same ROM.
//
// Clocks: the SDRAM controller's 90 MHz cut into STEPS steps, the read
// capture clock on step CAP_STEP, the machine's 30 MHz with its rising edges
// on the 90's; the peripheral 100 MHz and the pixel 74.25 MHz unrelated.
#include "Vcdi_standard_bench.h"
#include "verilated.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <iostream>
#include <string>
#include <vector>

#ifndef STEPS
#define STEPS 8
#endif
#ifndef CAP_STEP
#define CAP_STEP (STEPS / 2)
#endif

namespace {

// Time in eighths of a picosecond: a memory clock of 11111 ps is 88888.
constexpr uint64_t kStep = 11111 * 8 / STEPS;
constexpr uint64_t kBusHalf = 5000 * 8;     // 100 MHz peripheral clock
constexpr uint64_t kPixelHalf = 6734 * 8;   // nominal 74.25 MHz
constexpr unsigned kRatio = 3;              // memory clocks to a machine clock
constexpr uint32_t kGpo = 0x0c, kGpi = 0x10, kFault = 0x14;
constexpr uint32_t kInfo = 29, kBegin = 30, kData = 31, kCommit = 32;
constexpr uint32_t kErrorState = 4;
constexpr uint32_t kWindowGrantBase = 0x80000000u;
constexpr uint32_t kWindowGrantSpan = 0x10000000u;
constexpr uint32_t kCaptureOffset = 0x00A00000u;
constexpr uint32_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr uint32_t kCaptureTotalBytes = 3u * kCaptureSlotBytes;
constexpr uint32_t kFvc1Magic = 0x31435646u;
constexpr uint32_t kLineBytes = 192u * 16u;
constexpr uint32_t kRomBytes = 655360;     // the system ROM and the FMV board's
// The colour shown: CLUT entry 1 is red f8, green 40, blue 10; at plane A's
// weight 63 the mix gives ((v - 16) * 63 >> 6) + 16 of each, f4, 3f, 10
// (cdi_mcd212_picture); as BGRX.
constexpr uint32_t kPixel = 0x00f43f10u;

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "de25 cd-i standard: " << message << '\n';
    std::exit(EXIT_FAILURE);
}

void require(bool condition, const std::string& message) {
    if (!condition) fail(message);
}

uint32_t crc32(const std::vector<uint8_t>& bytes) {
    uint32_t c = 0xffffffffu;
    for (uint8_t byte : bytes) {
        c ^= byte;
        for (int bit = 0; bit < 8; ++bit) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : c >> 1;
    }
    return c ^ 0xffffffffu;
}

using Words = std::vector<uint16_t>;
Words operator+(Words a, const Words& b) {
    a.insert(a.end(), b.begin(), b.end());
    return a;
}
Words address(uint32_t a) { return {uint16_t(a >> 16), uint16_t(a)}; }
Words word_to(uint16_t value, uint32_t to) { return Words{0x33fc, value} + address(to); }     // MOVE.W #v,to
Words long_to(uint32_t value, uint32_t to) { return Words{0x23fc} + address(value) + address(to); }

// The ROM: reset vectors, then a program that fills plane A with CLUT8 index
// 1, sets channel 1's ICA (CLUT entry 1 the colour) and channel 2's, turns
// the display on and stops.
std::vector<uint8_t> program() {
    constexpr uint32_t ROM = 0x400000, ENTRY = 0x400400;
    constexpr uint32_t PLANE_A = 0x010000, PLANE_B = 0x210000, DCR1 = 0x4ffff2;
    std::vector<uint8_t> rom(kRomBytes, 0xff);
    auto put = [&](uint32_t at, const Words& words) {
        for (uint16_t w : words) {
            rom[at - ROM] = uint8_t(w >> 8);
            rom[at - ROM + 1] = uint8_t(w);
            at += 2;
        }
    };
    Words ica;
    uint32_t at = 0x400;
    for (uint32_t instr : {0x78000000u, 0xc0000303u, 0xc1800108u, 0xc2000000u, 0xc3000000u, 0x80101010u, 0x81f84010u,
                           0xc4101010u, 0xc7000000u, 0xd800000cu, 0xdb00003fu, 0xcd00200au, 0xce000000u, 0xcf008001u,
                           0xcf01ffffu, 0x10000000u, 0x50000000u | PLANE_A}) {
        ica = ica + long_to(instr, at);
        at += 4;
    }
    put(ROM, address(0x00008000) + address(ENTRY));
    put(ENTRY, Words{0x41f9} + address(PLANE_A) + Words{0x223c} + address(0x01010101) +   // LEA A,A0; MOVE.L #,D1
               Words{0x303c, uint16_t(384 * 280 / 4 - 1), 0x20c1, 0x51c8, 0xfffc} +        // MOVE.W #n,D0; MOVE.L D1,(A0)+; DBF
               ica + long_to(0x50000000 | PLANE_B, 0x200400) +
               word_to(0x0200, 0x4fffe2) + word_to(0xc200, DCR1) + Words{0x4e72, 0x2700});  // display on; STOP
    return rom;
}

struct Board {
    Vcdi_standard_bench dut;
    uint64_t now = 0, next_grid = 0, next_bus = kBusHalf / 2, next_pixel = kPixelHalf / 3;
    uint64_t grid = 0, machine_clocks = 0;
    bool toggle = false;
    std::vector<uint32_t> capture_ddr = std::vector<uint32_t>(kCaptureTotalBytes / 4u, 0);
    uint32_t win_cur_addr = 0;
    uint8_t win_rem = 0;
    bool win_resp_next = false;

    Board() {
        dut.reset_n = 0;
        dut.scanout_reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.machine_reset_n = 0;
        dut.video_ready = 1;
        dut.stream_ready = 1;
        dut.clock_fault = 0;
        dut.computer_read = 0;
        dut.computer_write = 0;
        dut.scanout_read = 0;
        dut.scanout_write = 0;
        dut.window_address = 0;
        dut.window_read = 0;
        dut.window_write = 0;
        dut.window_byteenable = 0;
        dut.window_writedata = 0;
        dut.win_waitrequest = 0;
        dut.win_readdata = {};
        dut.win_readdatavalid = 0;
        dut.win_writeresponsevalid = 0;
        dut.win_response = 0;
        dut.avm_waitrequest = 0;
        dut.avm_readdatavalid = 0;
        dut.eval();
        run_clocks(8);
        dut.reset_n = 1;
        dut.scanout_reset_n = 1;
        dut.pixel_reset_n = 1;
        dut.machine_reset_n = 1;
        run_clocks(16);
        grant_window(kWindowGrantBase, 1);
    }
    // The capture window master, seen as the machine clock rises.
    void window() {
        dut.win_writeresponsevalid = win_resp_next ? 1 : 0;
        win_resp_next = false;
        if (!dut.win_write || dut.win_waitrequest) return;
        if (win_rem == 0) {
            win_cur_addr = dut.win_address;
            win_rem = dut.win_burstcount;
        }
        const uint32_t offset = win_cur_addr - kWindowGrantBase;
        if (offset >= kCaptureOffset && offset + 16u <= kCaptureOffset + kCaptureTotalBytes) {
            const uint32_t word_base = (offset - kCaptureOffset) / 4u;
            const uint32_t mask = dut.win_byteenable;
            for (unsigned lane = 0; lane < 4; ++lane) {
                uint32_t next_word = capture_ddr[word_base + lane];
                const uint32_t val = dut.win_writedata[lane];
                for (unsigned b = 0; b < 4; ++b) {
                    if ((mask >> (lane * 4 + b)) & 1u) {
                        const uint32_t bmask = 0xFFu << (b * 8);
                        next_word = (next_word & ~bmask) | (val & bmask);
                    }
                }
                capture_ddr[word_base + lane] = next_word;
            }
        }
        win_cur_addr += 16u;
        --win_rem;
        if (win_rem == 0) win_resp_next = true;
    }
    // Advance to the next edge of any clock: 1 a machine rise, 2 a peripheral
    // rise, 0 anything else.
    int step() {
        if (next_pixel <= next_grid && next_pixel <= next_bus) {
            next_pixel += kPixelHalf;
            dut.pixel_clk = !dut.pixel_clk;
            dut.eval();
            return 0;
        }
        if (next_bus <= next_grid) {
            next_bus += kBusHalf;
            dut.clk_sys = !dut.clk_sys;
            dut.eval();
            return dut.clk_sys ? 2 : 0;
        }
        next_grid += kStep;
        const unsigned s = unsigned(grid % STEPS), mem_cycle = unsigned(grid / STEPS);
        const bool machine = (mem_cycle % kRatio) * STEPS + s < kRatio * STEPS / 2;
        const bool rise = machine && !dut.machine_clk;
        if (rise) window();
        dut.mem_clk = s < STEPS / 2;
        dut.cap_clk = (s + STEPS - CAP_STEP % STEPS) % STEPS < STEPS / 2;
        dut.step_clk = grid & 1;
        dut.machine_clk = machine;
        dut.eval();
        ++grid;
        if (rise) ++machine_clocks;
        return rise ? 1 : 0;
    }
    void run_clocks(uint64_t clocks) {
        for (uint64_t i = 0; i < clocks;) i += step() == 1;
    }
    void run_bus(int clocks) {
        for (int i = 0; i < clocks;) i += step() == 2;
    }
    void write(uint32_t address, uint32_t value) {
        dut.computer_address = address;
        dut.computer_writedata = value;
        dut.computer_byteenable = 0xf;
        dut.computer_write = 1;
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_bus(1);
            if (accepted) {
                dut.computer_write = 0;
                require(dut.computer_writeresponsevalid && dut.computer_response == 0,
                        "computer write refused");
                return;
            }
        }
        fail("computer write stalled");
    }
    uint32_t read(uint32_t address) {
        dut.computer_address = address;
        dut.computer_read = 1;
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_bus(1);
            if (accepted) {
                dut.computer_read = 0;
                require(dut.computer_readdatavalid && dut.computer_response == 0,
                        "computer read refused");
                return dut.computer_readdata;
            }
        }
        fail("computer read stalled");
    }
    // One atomic GPO submission with a new toggle, then the matching ACK.
    uint32_t request(uint32_t opcode, uint32_t index, uint32_t argument) {
        toggle = !toggle;
        write(kGpo, (opcode << 24) | (index << 16) | argument | (toggle ? 0x80000000u : 0));
        // A ROM pair is held while the SDRAM initializes or is busy.
        for (int i = 0; i < 65536; ++i) {
            const uint32_t word = read(kGpi);
            if ((word >> 24) == 0xf5 && ((word >> 23) & 1u) == static_cast<uint32_t>(toggle))
                return word;
        }
        fail("mailbox did not acknowledge");
    }
    uint16_t ok(uint32_t opcode, uint32_t index, uint32_t argument, const char* what) {
        const uint32_t word = request(opcode, index, argument);
        if (word & 0x400000u)
            fail(std::string(what) + " rejected with error " + std::to_string(word & 0xffff));
        return static_cast<uint16_t>(word);
    }
    void refused(uint32_t opcode, uint32_t index, uint32_t argument, uint32_t error, const char* what) {
        const uint32_t word = request(opcode, index, argument);
        require((word & 0x400000u) && (word & 0xffff) == error, std::string(what) + " was not refused");
    }
    void window_write(uint32_t address, uint32_t value) {
        dut.window_address = address;
        dut.window_writedata = value;
        dut.window_byteenable = 0xf;
        dut.window_write = 1;
        dut.eval();
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.window_waitrequest;
            run_bus(1);
            if (accepted) {
                dut.window_write = 0;
                require(dut.window_writeresponsevalid && dut.window_response == 0, "window write refused");
                return;
            }
        }
        fail("window write stalled");
    }
    uint32_t window_read(uint32_t address) {
        dut.window_address = address;
        dut.window_read = 1;
        dut.eval();
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.window_waitrequest;
            run_bus(1);
            if (accepted) {
                dut.window_read = 0;
                require(dut.window_readdatavalid && dut.window_response == 0, "window read refused");
                return dut.window_readdata;
            }
        }
        fail("window read stalled");
    }
    void grant_window(uint32_t base, uint32_t generation) {
        bool ready = false;
        for (int i = 0; i < 128; ++i) {
            if ((window_read(0x08) & 0x06u) == 0x06u) { ready = true; break; }
            run_bus(2);
        }
        require(ready, "window never reported held+drained before grant");
        window_write(0x10, base);
        window_write(0x14, 0);
        window_write(0x18, kWindowGrantSpan);
        window_write(0x1c, generation);
        window_write(0x20, 0);
        window_write(0x0c, 1);
        require((window_read(0x08) & 0x09u) == 0x01u, "window grant failed");
        require(window_read(0x24) == 0, "window reported fault on initial grant");
        run_clocks(16);
    }
    uint32_t capture_word(unsigned slot, uint32_t byte_offset) const {
        return capture_ddr[(slot * kCaptureSlotBytes + byte_offset) / 4u];
    }
    // The newest committed FVC1 frame's slot and sequence, or -1.
    int newest(uint32_t* sequence) const {
        int slot = -1;
        for (unsigned s = 0; s < 3; ++s) {
            const uint32_t seq = capture_word(s, kCaptureSlotBytes - 64u);
            if (seq >= 1 && capture_word(s, kCaptureSlotBytes - 24u) == seq &&
                capture_word(s, kCaptureSlotBytes - 20u) == kFvc1Magic && (slot < 0 || seq > *sequence)) {
                slot = int(s);
                *sequence = seq;
            }
        }
        return slot;
    }
    // Run until a frame newer than `after` is committed; its slot.
    unsigned frame_after(uint32_t after, uint64_t limit, const char* what) {
        for (uint64_t clocks = 0; clocks < limit; clocks += 20000) {
            run_clocks(20000);
            uint32_t seq = 0;
            const int slot = newest(&seq);
            if (slot >= 0 && seq > after) return unsigned(slot);
        }
        fail(std::string("no new FVC1 frame ") + what);
    }
    // Frames until one is 768x280 and the colour at every pixel; the
    // program shows it within a few fields of its start.
    void colour(const char* what, bool fresh = false) {
        uint32_t seq = 0;
        if (!fresh) newest(&seq);
        for (int frames = 0; frames < 6; ++frames) {
            const unsigned slot = frame_after(seq, 2000000, what);
            newest(&seq);
            const uint32_t dims = capture_word(slot, kCaptureSlotBytes - 60u);
            unsigned wrong = 0;
            for (uint32_t y = 0; y < 280; ++y)
                for (uint32_t x = 0; x < 768; ++x)
                    wrong += capture_word(slot, y * kLineBytes + x * 4u) != kPixel;
            std::cout << what << ": frame " << seq << " " << (dims & 0xffff) << "x" << (dims >> 16) << ", "
                      << wrong << " pixels not the colour (pixel 0 " << std::hex << capture_word(slot, 0)
                      << std::dec << ") at machine clock " << machine_clocks << '\n';
            if (dims == ((280u << 16) | 768u) && wrong == 0) return;
        }
        fail(std::string(what) + ": no frame of the colour shown");
    }
};

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    const std::vector<uint8_t> rom = program();
    Board board;
    require(board.ok(1, 0, 0, "magic") == 0x4546, "identity magic");
    const uint16_t capabilities = board.ok(1, 7, 0, "capabilities");
    std::cout << "capabilities " << std::hex << capabilities << std::dec << '\n';
    // Audio (bit 3), the HPS DDR window (bit 12) and the session display (bit 13).
    require((capabilities & 0x3008) == 0x3008, "capability word");

    require(board.ok(kInfo, 0, 0, "bytes") == 0, "ROM size");
    require(board.ok(kInfo, 1, 0, "bytes high") == kRomBytes >> 16, "ROM size high");
    require(board.ok(kInfo, 2, 0, "state") == 0, "the ROM starts empty");
    board.refused(2, 0, 1, kErrorState, "release without a ROM");
    const uint32_t crc = crc32(rom);
    board.ok(kBegin, 0, 0, "ROM total");
    board.ok(kBegin, 1, kRomBytes >> 16, "ROM total high");
    board.ok(kBegin, 2, crc & 0xffff, "ROM crc");
    board.ok(kBegin, 3, crc >> 16, "ROM crc high");
    for (size_t i = 0; i < rom.size(); i += 2)
        board.ok(kData, (i / 2) & 0xff, rom[i] | (rom[i + 1] << 8), "ROM data");
    board.ok(kCommit, 0, 0, "ROM commit");
    require(board.ok(kInfo, 2, 0, "state") == 2, "the ROM did not become ready");
    std::cout << "ROM uploaded at machine clock " << board.machine_clocks << '\n';

    board.ok(2, 0, 1, "release");
    board.ok(0x13, 0, 1, "display configure");
    board.ok(0x14, 0, 1, "display enable");
    board.run_clocks(32);
    // The session display is the menu's; the capture goes on without it, and
    // a hold needs it quiesced.
    board.ok(0x14, 0, 0, "display quiesce");
    board.colour("first run");

    // A hold keeps the ROM in SDRAM and its refresh; the player starts again.
    // A hold resets the capture writer, which starts its frames again from
    // sequence 1; the window's old frames are cleared here so only new ones count.
    board.ok(2, 0, 0, "hold");
    std::fill(board.capture_ddr.begin(), board.capture_ddr.end(), 0u);
    require(board.ok(kInfo, 2, 0, "state") == 2, "a hold dropped the ROM");
    board.run_clocks(200000);
    board.ok(2, 0, 1, "second release");
    board.colour("second run", true);
    require(board.window_read(0x24) == 0, "window reported fault during capture");
    require(board.read(kFault) == 0, "transport fault");
    std::cout << "SDRAM: " << board.dut.refreshes << " refreshes in " << board.machine_clocks
              << " machine clocks, " << board.dut.violations << " violations\n";
    require(board.dut.violations == 0, "the SDRAM saw a timing violation");
    // tREFI is 7.8 us, 234 machine clocks; the controller may be 8 behind.
    require((uint64_t(board.dut.refreshes) + 9) * 234 >= board.machine_clocks - 4000, "refresh fell behind");
    std::cout << "de25 cd-i standard: ok\n";
    return 0;
}
