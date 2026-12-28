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
// The disc. The runtime's CD service (libmister-runtime's
// AtapiCdWindowService, linked in) runs on the window's CD page with a
// made-up disc. The capability word declares the CD drive (bit 25) alone;
// unit 3 answers DiskInfo, Prepare and Commit, and every other unit is one
// with no disk interface. The player's disc client finds the disc (its
// length and lead-out) through the window, the capture writing beside it, and
// again after a hold. The window's memory answers reads 20..60 machine clocks
// late and write bursts 400..600 late, with waitrequest now and then. The
// capture's steady writes leave only a few bursts unanswered at that, so a
// last phase answers writes after 30000 clocks: the window master then
// leaves no more than 12 write bursts unanswered, and does reach 12.
//
// The sound. The bench puts a known pair of ramps on the player's output;
// the PCM1 ring in the window must hold their average, a sample every 625
// machine clocks with none missing, and the runtime's own reader (AudioTap,
// linked in) must return the newest block from it.
//
// Clocks: the SDRAM controller's 90 MHz cut into STEPS steps, the read
// capture clock on step CAP_STEP, the machine's 30 MHz with its rising edges
// on the 90's; the peripheral 100 MHz and the pixel 74.25 MHz unrelated.
#include "Vcdi_standard_bench.h"
#include "linux/audio_tap.hpp"
#include "linux/cpu_hdmi.hpp"
#include "native/atapi_cd.hpp"
#include "verilated.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstring>
#include <deque>
#include <iostream>
#include <memory>
#include <random>
#include <string>
#include <vector>

#include <sys/mman.h>
#include <unistd.h>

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
// The row pitch the kit's CPU-HDMI reader uses for FVC1 (800 pixels), not
// the 768 the picture fills: a capture at its own width shears on HDMI.
constexpr uint32_t kLineBytes = mister::CpuHdmiScaler::kCaptureStrideWords * 4u;
constexpr uint32_t kRomBytes = 655360;     // the system ROM and the FMV board's
// The colour shown: CLUT entry 1 is red f8, green 40, blue 10; at plane A's
// weight 63 the mix gives ((v - 16) * 63 >> 6) + 16 of each, f4, 3f, 10
// (cdi_mcd212_picture); as BGRX.
constexpr uint32_t kPixel = 0x00f43f10u;
// The CD page and ring (fes.fabric.pc386-atapi-cd) in the window.
constexpr uint32_t kCdOffset = 0x02000000u;
constexpr uint32_t kCdBytes = 0x00500000u;
// The sound's record: 64 slots of 1024 bytes, then the head.
constexpr uint32_t kPcmOffset = 0x01005000u, kPcmSlots = 64, kPcmSlotBytes = 1024, kPcmSamples = 256;
constexpr uint32_t kPcmHead = kPcmSlots * kPcmSlotBytes, kPcmBytes = kPcmHead + 4096;
constexpr uint32_t kPcmMagic = 0x314d4350u, kPcmClocks = 625;
constexpr uint32_t kDiscFrames = 3000;
constexpr uint32_t kOpDiskInfo = 0x10, kOpDiskControl = 0x11, kOpDiskCommit = 0x16, kOpDiskDirty = 0x17;
constexpr uint32_t kErrorIndex = 2, kErrorArgument = 3;
constexpr uint32_t kMediaEmpty = 1, kMediaReady = 3;   // a unit with no disk interface reads 0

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

std::unique_ptr<mister::native::AtapiCdDisc> make_disc(uint32_t frames) {
    using namespace mister::native;
    std::vector<uint8_t> data(size_t(frames) * 2352);
    for (uint32_t lba = 0; lba < frames; ++lba) {
        uint8_t* sector = &data[size_t(lba) * 2352];
        std::memset(sector + 1, 0xff, 10);
        sector[15] = 2;
    }
    AtapiCdTrack t;
    t.number = 1;
    t.control = 0x14;
    t.sector_size = 2352;
    t.user_offset = 24;
    t.start_lba = 0;
    t.end_lba = frames;
    std::vector<std::vector<uint8_t>> files;
    files.push_back(std::move(data));
    return AtapiCdDisc::FromMemoryFiles(std::move(files), {t}, frames);
}

uint32_t bcd(uint32_t v) { return (v / 10) << 4 | (v % 10); }
uint32_t leadout(uint32_t frames) {
    const uint32_t t = frames + 150;
    return bcd(t / 4500) << 16 | bcd(t / 75 % 60) << 8 | bcd(t % 75);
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
    std::vector<uint8_t> cd = std::vector<uint8_t>(kCdBytes, 0);
    std::vector<uint8_t> pcm = std::vector<uint8_t>(kPcmBytes, 0);
    mister::native::AtapiCdWindowService service;
    bool serving = false;
    std::mt19937 rng{25};
    struct Read { uint32_t address; unsigned beats; uint64_t due; };
    std::deque<Read> reads;
    std::deque<uint64_t> responses;    // when each write burst is answered
    uint32_t win_cur_addr = 0;
    unsigned win_rem = 0, owed = 0, max_owed = 0, cd_reads = 0;
    uint64_t write_beats = 0;
    bool slow = false;   // write bursts answered after more than a captured line's time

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
    int pick(int lo, int hi) { return lo + int(rng() % uint32_t(hi - lo + 1)); }
    // The window's memory, as the machine clock rises: the beat it answers
    // now, and the command or write beat it takes (waitrequest as the
    // master saw it through the last clock).
    void window() {
        dut.win_writeresponsevalid = 0;
        if (!responses.empty() && responses.front() <= machine_clocks) {
            responses.pop_front();
            dut.win_writeresponsevalid = 1;
            --owed;
        }
        dut.win_readdatavalid = 0;
        if (!reads.empty() && reads.front().due <= machine_clocks) {
            Read& r = reads.front();
            const uint32_t offset = r.address - kWindowGrantBase;
            for (unsigned lane = 0; lane < 4; ++lane) {
                uint32_t v = 0;
                if (offset >= kCdOffset && offset + 16u <= kCdOffset + kCdBytes)
                    std::memcpy(&v, &cd[offset - kCdOffset + lane * 4u], 4);
                dut.win_readdata[lane] = v;
            }
            dut.win_readdatavalid = 1;
            r.address += 16u;
            if (--r.beats == 0) reads.pop_front();
        }
        if (dut.win_waitrequest) return;
        if (dut.win_read) {
            reads.push_back({dut.win_address, dut.win_burstcount, machine_clocks + uint64_t(pick(20, 60))});
            const uint32_t offset = dut.win_address - kWindowGrantBase;
            if (offset >= kCdOffset && offset < kCdOffset + kCdBytes) ++cd_reads;
        }
        if (!dut.win_write) return;
        if (win_rem == 0) {
            win_cur_addr = dut.win_address;
            win_rem = dut.win_burstcount;
            max_owed = std::max(max_owed, ++owed);
        }
        const uint32_t offset = win_cur_addr - kWindowGrantBase;
        const uint32_t mask = dut.win_byteenable;
        for (unsigned lane = 0; lane < 4; ++lane) {
            const uint32_t val = dut.win_writedata[lane];
            for (unsigned b = 0; b < 4; ++b) {
                if (!((mask >> (lane * 4 + b)) & 1u)) continue;
                const uint8_t byte = uint8_t(val >> (b * 8));
                const uint32_t at = offset + lane * 4u + b;
                if (at >= kCaptureOffset && at < kCaptureOffset + kCaptureTotalBytes) {
                    uint32_t& word = capture_ddr[(at - kCaptureOffset) / 4u];
                    word = (word & ~(0xffu << (at % 4 * 8))) | (uint32_t(byte) << (at % 4 * 8));
                } else if (at >= kCdOffset && at < kCdOffset + kCdBytes) {
                    cd[at - kCdOffset] = byte;
                } else if (at >= kPcmOffset && at < kPcmOffset + kPcmBytes) {
                    pcm[at - kPcmOffset] = byte;
                } else {
                    fail("a write outside the capture, the CD page and the sound's record");
                }
            }
        }
        win_cur_addr += 16u;
        ++write_beats;
        if (--win_rem == 0) responses.push_back(machine_clocks + uint64_t(slow ? pick(30000, 30400) : pick(400, 600)));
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
        if (rise) {
            ++machine_clocks;
            // waitrequest for the next clock, one in eight.
            dut.win_waitrequest = pick(0, 7) == 0;
            dut.eval();
            if (serving && machine_clocks % 15000 == 0) service.Poll(cd.data(), cd.size());
        }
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
        std::cerr << "window fault " << std::hex << window_read(0x24) << " status " << window_read(0x08) << std::dec
                  << ", write beats " << write_beats << ", owed " << owed << " (at most " << max_owed
                  << "), CD reads " << cd_reads << ", writes_owed " << unsigned(dut.writes_owed) << '\n';
        fail(std::string("no new FVC1 frame ") + what);
    }
    uint32_t pcm_word(uint32_t at) const {
        uint32_t v;
        std::memcpy(&v, &pcm[at], 4);
        return v;
    }
    // What the ramps average to at a machine clock.
    static int16_t ramp(uint64_t clock) {
        const int tone = int(clock & 0x7fff);
        return int16_t((16384 - tone + (tone >> 2) - 12000) >> 1);
    }
    // Run until `blocks` more are in the ring, then check each of them: its
    // place, its samples against the ramps, and that it follows the last.
    void sound(uint32_t blocks, const char* what) {
        const uint32_t before = pcm_word(kPcmHead);
        const uint32_t last = before + blocks;
        for (uint64_t clocks = 0; pcm_word(kPcmHead) < last && clocks < (blocks + 2) * 170000ull; clocks += 5000)
            run_clocks(5000);
        const uint32_t newest = pcm_word(kPcmHead);
        require(newest >= last && pcm_word(kPcmHead + 4) == kPcmMagic, std::string(what) + ": the sound's record stopped");
        uint64_t previous = 0;
        for (uint32_t sequence = before + 1; sequence <= last; ++sequence) {
            const uint32_t at = ((sequence - 1) % kPcmSlots) * kPcmSlotBytes;
            require(pcm_word(at) == sequence && pcm_word(at + 4) == kPcmMagic && pcm_word(at + 20) == 48000,
                    std::string(what) + ": a block's header");
            require(pcm_word(at + 16) == 0, std::string(what) + ": blocks were dropped");
            const uint64_t first = pcm_word(at + 8) | uint64_t(pcm_word(at + 12)) << 32;
            require(!previous || first == previous + kPcmSamples * kPcmClocks, std::string(what) + ": a gap between blocks");
            previous = first;
            for (uint32_t i = 0; i < kPcmSamples; ++i) {
                int16_t got;
                std::memcpy(&got, &pcm[at + 64 + i * 2], 2);
                // The sample is registered on the clock before the block's stamp.
                if (got != ramp(first - 1 + uint64_t(i) * kPcmClocks))
                    fail(std::string(what) + ": block " + std::to_string(sequence) + " sample " + std::to_string(i) +
                         " is " + std::to_string(got) + ", not " + std::to_string(ramp(first - 1 + uint64_t(i) * kPcmClocks)));
            }
        }
        std::cout << what << ": sound blocks " << before + 1 << ".." << last << " exact\n";
    }
    // The newest block through the runtime's own reader.
    void tap() {
        const int fd = memfd_create("cdi-window", 0);
        require(fd >= 0 && ftruncate(fd, kPcmOffset + kPcmBytes) == 0 &&
                pwrite(fd, pcm.data(), pcm.size(), kPcmOffset) == ssize_t(pcm.size()), "the reader's window");
        mister::AudioTap reader;
        reader.UseWindowFdForTest(fd);
        reader.Start(nullptr);
        mister::CapturedAudioChunk chunk;
        for (int i = 0; i < 50 && chunk.source != "pcm1"; ++i) (void)reader.Capture(0, &chunk);
        reader.Stop();
        close(fd);
        require(chunk.source == "pcm1" && chunk.frames == kPcmSamples && chunk.pcm.size() == kPcmSamples * 4u,
                "the runtime's reader found no sound in the record");
        const uint32_t at = ((pcm_word(kPcmHead) - 1) % kPcmSlots) * kPcmSlotBytes + 64;
        for (uint32_t i = 0; i < kPcmSamples; ++i)
            require(std::memcmp(&chunk.pcm[i * 4], &pcm[at + i * 2], 2) == 0 &&
                    std::memcmp(&chunk.pcm[i * 4 + 2], &pcm[at + i * 2], 2) == 0, "the runtime's reader changed the sound");
        std::cout << "the runtime's reader returns the newest sound block\n";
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
            std::cout << what << ": frame " << seq << " " << (dims & 0x3ff) << "x" << ((dims >> 16) & 0x3ff) << ", "
                      << wrong << " pixels not the colour (pixel 0 " << std::hex << capture_word(slot, 0)
                      << std::dec << ") at machine clock " << machine_clocks << '\n';
            if ((dims & 0x3ff) == 768u && ((dims >> 16) & 0x3ff) == 280u && wrong == 0) return;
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
    // Fixed 720p (bit 0), the HID keyboard (bit 1), the gamepad ports (bit 2),
    // audio (bit 3), the mouse (bit 8), HPS DDR (bit 12) and the session
    // display (bit 13), and nothing else: the producer declares exactly these.
    require(capabilities == 0x310f, "capability word");
    // The CD drive (bit 25) and no ATA disk (bit 16) beside it.
    const uint16_t high = board.ok(1, 16, 0, "capabilities high");
    std::cout << "capabilities high " << std::hex << high << std::dec << '\n';
    require(high == 0x0200, "the CD drive alone in the high capability word");
    // A high capability needs ABI 1.1, which identity proves against the package.
    require(board.ok(1, 6, 0, "ABI minor") == 1, "ABI minor 1 for the high capability word");

    // The runtime's CD service, a disc in its drive; unit 3 made ready as
    // the runtime does it (Prepare, the disc, Commit).
    board.service.Init(board.cd.data(), board.cd.size());
    board.serving = true;
    require(board.ok(kOpDiskInfo, 3 * 8 + 5, 0, "CD state") == kMediaEmpty, "the CD unit starts empty");
    board.ok(kOpDiskControl, 3, 0, "CD prepare");
    board.service.device().InsertDisc(make_disc(kDiscFrames));
    board.ok(kOpDiskControl, 3, 1, "CD commit");
    require(board.ok(kOpDiskInfo, 3 * 8 + 5, 0, "CD state") == kMediaReady, "the CD unit is ready");
    // Every other unit has no disk interface.
    require(board.ok(kOpDiskInfo, 0 * 8 + 5, 0, "unit 0 state") == 0, "unit 0 reads 0");
    require(board.ok(kOpDiskInfo, 7 * 8 + 2, 0, "unit 7 maximum") == 0, "unit 7 reads 0");
    board.refused(kOpDiskInfo, 8 * 8, 0, kErrorIndex, "DiskInfo of unit 8");
    board.refused(kOpDiskInfo, 0, 1, kErrorArgument, "DiskInfo with an argument");
    board.refused(kOpDiskControl, 0, 0, kErrorIndex, "Prepare of unit 0");
    board.refused(kOpDiskCommit, 0, 0, kErrorIndex, "DiskCommit of unit 0");
    board.refused(kOpDiskDirty, 0, 0, kErrorState, "DiskDirty with no disk");
    board.refused(kOpDiskDirty, 128, 0, kErrorIndex, "DiskDirty past its words");
    board.refused(kOpDiskDirty, 0, 1, kErrorArgument, "DiskDirty with an argument");
    std::cout << "CD unit and the units without a disk answered\n";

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
    // The disc client has found the disc through the window.
    for (int i = 0; i < 100 && !board.dut.disc_present; ++i) board.run_clocks(20000);
    std::cout << "disc: present " << int(board.dut.disc_present) << ", " << board.dut.disc_frames
              << " frames, lead-out " << std::hex << board.dut.disc_leadout << std::dec << ", "
              << board.cd_reads << " CD reads, at machine clock " << board.machine_clocks << '\n';
    require(board.dut.disc_present && board.dut.disc_frames == kDiscFrames &&
            board.dut.disc_leadout == leadout(kDiscFrames), "the player did not find the disc");

    // A mouse report and both pads, through the mailbox to the player's pointing devices.
    board.ok(0x0b, 1, (uint8_t(-7) << 8) | 100, "mouse report");
    board.run_clocks(100);
    require(board.dut.moved_x == 100 && board.dut.moved_y == uint16_t(-7) && board.dut.pointer_buttons == 1,
            "the mouse report did not reach the first pointing device");
    board.ok(0x0b, 0, 0, "mouse release");
    board.ok(4, 0, 0x08, "pad 1 right");
    board.ok(4, 1, 0x21, "pad 2 up and B");
    board.run_clocks(100);
    require(board.dut.moved_x == 101 && board.dut.moved_y == (uint32_t(uint16_t(-1)) << 16 | uint16_t(-7)) &&
            board.dut.pointer_buttons == 8, "the pads did not reach their pointing devices");
    board.ok(4, 0, 0, "pad 1 release");
    board.ok(4, 1, 0, "pad 2 release");
    std::cout << "the mouse and both pads reach the player's pointing devices\n";
    board.sound(3, "first run");
    board.tap();

    // A hold keeps the ROM in SDRAM and its refresh; the player starts again.
    // A hold resets the capture writer, which starts its frames again from
    // sequence 1; the window's old frames are cleared here so only new ones count.
    board.ok(2, 0, 0, "hold");
    std::fill(board.capture_ddr.begin(), board.capture_ddr.end(), 0u);
    std::fill(board.pcm.begin(), board.pcm.end(), uint8_t(0));
    require(board.ok(kInfo, 2, 0, "state") == 2, "a hold dropped the ROM");
    board.run_clocks(200000);
    board.ok(2, 0, 1, "second release");
    board.colour("second run", true);
    board.sound(2, "second run");
    for (int i = 0; i < 100 && !board.dut.disc_present; ++i) board.run_clocks(20000);
    require(board.dut.disc_present && board.dut.disc_frames == kDiscFrames, "the disc was not found after the hold");
    std::cout << "disc found again after the hold; at most " << board.max_owed
              << " write bursts unanswered\n";
    require(board.max_owed <= 12, "more than 12 write bursts left unanswered");
    board.slow = true;
    board.max_owed = 0;
    board.run_clocks(400000);
    board.slow = false;
    board.run_clocks(10000);
    std::cout << "write bursts answered after 30000 clocks: at most " << board.max_owed << " unanswered\n";
    require(board.max_owed == 12, "the window master did not hold its write bursts to 12");
    // The held writes held nothing else up: the capture is still exact and
    // the disc's status is still read.
    const unsigned reads_before = board.cd_reads;
    board.colour("after the slow writes");
    std::cout << "CD reads after the slow writes: " << board.cd_reads - reads_before << '\n';
    require(board.cd_reads > reads_before && board.dut.disc_present, "the disc was not read after the slow writes");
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
