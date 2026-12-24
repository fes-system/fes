// SPDX-License-Identifier: GPL-2.0-or-later
// DE25 Option 2 ZX81 standard component simulation: atomic transport discovery,
// HPS DDR window grant/faults, MENU_CONTROL index=1 cpu-hdmi toggles, real
// openrom boot into FVI1 (328x270) raw capture + RAST beacon.
#include "Vfes_de25_zx81_min_standard.h"
#include "Vfes_de25_zx81_min_standard___024root.h"
#include "fes_computer.hpp"
#include "verilated.h"

#include <algorithm>
#include <cstdint>
#include <iostream>
#include <string>
#include <vector>

namespace {

namespace regs = mister::native::generated;

constexpr uint64_t kBusHalfPs = 5000;    // 100 MHz clk_sys
constexpr uint64_t kPixelHalfPs = 6734;  // ~74.25 MHz pixel_clk
constexpr uint32_t kGpo = 0x0c, kGpi = 0x10, kFault = 0x14;
constexpr uint32_t kWindowGrantBase = 0x80000000u;
constexpr uint32_t kWindowGrantSpan = 0x10000000u;
constexpr uint32_t kCaptureOffset = 0x00A00000u;
constexpr uint32_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr uint32_t kCaptureTotalBytes = 3u * kCaptureSlotBytes;
constexpr uint32_t kCaptureStrideBytes = 800u;
constexpr uint32_t kFvi1Magic = 0x31495646u;
constexpr uint32_t kRastMagic = 0x52415354u;

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "de25 zx81 min standard: " << message << '\n';
    std::exit(EXIT_FAILURE);
}

void require(bool condition, const std::string& message) {
    if (!condition) fail(message);
}

struct Board {
    Vfes_de25_zx81_min_standard dut;
    Vfes_de25_zx81_min_standard___024root& root;
    uint64_t next_bus = 0, next_pixel = 0, sys_clocks = 0;
    bool toggle = false;
    std::vector<uint32_t> capture_ddr = std::vector<uint32_t>(kCaptureTotalBytes / 4u, 0);
    uint32_t win_cur_addr = 0;
    uint8_t win_rem = 0;
    bool win_resp_next = false;

    Board() : root(*dut.rootp) {
        dut.clk_sys = 0;
        dut.pixel_clk = 0;
        dut.reset_n = 0;
        dut.scanout_reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.video_ready = 1;
        dut.stream_ready = 1;
        dut.clock_fault = 0;
        dut.computer_address = 0;
        dut.computer_read = 0;
        dut.computer_write = 0;
        dut.computer_byteenable = 0;
        dut.computer_writedata = 0;
        dut.scanout_address = 0;
        dut.scanout_read = 0;
        dut.scanout_write = 0;
        dut.scanout_byteenable = 0;
        dut.scanout_writedata = 0;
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
        dut.avm_readdata = {};
        dut.avm_readdatavalid = 0;
        dut.avm_response = 0;
        dut.peek_addr = 0;
        dut.eval();
        run_sys(8);
        dut.reset_n = 1;
        dut.scanout_reset_n = 1;
        dut.pixel_reset_n = 1;
        run_sys(32);
        grant_window(kWindowGrantBase, 1);
    }

    int step() {
        if (next_pixel < next_bus) {
            next_pixel += kPixelHalfPs;
            dut.pixel_clk = !dut.pixel_clk;
            dut.eval();
            return 0;
        }
        next_bus += kBusHalfPs;
        dut.clk_sys = !dut.clk_sys;
        if (dut.clk_sys) {
            ++sys_clocks;
            dut.win_writeresponsevalid = win_resp_next ? 1 : 0;
            win_resp_next = false;
            if (dut.win_write && !dut.win_waitrequest) {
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
        }
        dut.eval();
        return dut.clk_sys ? 1 : 0;
    }

    void run_sys(uint64_t clocks) {
        for (uint64_t i = 0; i < clocks;) i += step() == 1;
    }

    uint32_t capture_word(unsigned slot, uint32_t byte_offset) const {
        return capture_ddr[(slot * kCaptureSlotBytes + byte_offset) / 4u];
    }

    void window_write(uint32_t address, uint32_t value) {
        dut.window_address = address;
        dut.window_writedata = value;
        dut.window_byteenable = 0xf;
        dut.window_write = 1;
        dut.eval();
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.window_waitrequest;
            run_sys(1);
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
            run_sys(1);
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
            run_sys(2);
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
        run_sys(16);
    }

    void write(uint32_t address, uint32_t value) {
        dut.computer_address = address;
        dut.computer_writedata = value;
        dut.computer_byteenable = 0xf;
        dut.computer_write = 1;
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_sys(1);
            if (accepted) {
                dut.computer_write = 0;
                require(dut.computer_writeresponsevalid && dut.computer_response == 0, "computer write refused");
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
            run_sys(1);
            if (accepted) {
                dut.computer_read = 0;
                require(dut.computer_readdatavalid && dut.computer_response == 0, "computer read refused");
                return dut.computer_readdata;
            }
        }
        fail("computer read stalled");
    }

    uint32_t request(uint32_t opcode, uint32_t index, uint32_t argument) {
        toggle = !toggle;
        write(kGpo, (opcode << 24) | (index << 16) | argument | (toggle ? 0x80000000u : 0));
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
};

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Board board;

    // Wait for transport_ready.
    for (int i = 0; i < 64 && !board.root.fes_de25_zx81_min_standard__DOT__transport_ready; ++i)
        board.run_sys(1);
    require(board.root.fes_de25_zx81_min_standard__DOT__transport_ready, "transport never became ready");

    // Verify magic, BUILD_ID, and fes.computer 1.1 capabilities (including HPS DDR window).
    require(board.ok(regs::FesComputerOpcodeIdentity, regs::FesComputerIdentityMagic0Index, 0, "magic0") ==
                regs::FesComputerIdentityMagic0,
            "unexpected identity magic0");
    require(board.ok(regs::FesComputerOpcodeIdentity, regs::FesComputerIdentityBuildIDStartIndex, 0, "id0") == 0x1100u,
            "unexpected BUILD_ID word 0");
    require(board.ok(regs::FesComputerOpcodeIdentity, regs::FesComputerIdentityBuildIDStartIndex + 1u, 0, "id1") == 0x3322u,
            "unexpected BUILD_ID word 1");
    const uint16_t caps = board.ok(
        regs::FesComputerOpcodeIdentity, regs::FesComputerIdentityCapabilitiesIndex, 0, "capabilities");
    const uint16_t expected_caps =
        regs::FesComputerCapabilityVideoFixed720p60 |
        regs::FesComputerCapabilityKeyboardHid |
        regs::FesComputerCapabilityGamepadPorts |
        regs::FesComputerCapabilityAudioPcmS16Stereo48k |
        regs::FesComputerCapabilityMediaZx81Tape |
        regs::FesComputerCapabilityMemoryHpsDdr |
        regs::FesComputerCapabilityVideoSessionDisplay |
        regs::FesComputerCapabilityMediaZx81TapeWrite |
        regs::FesComputerCapabilityPersistenceWords |
        regs::FesComputerCapabilityMachineModel;
    require((caps & expected_caps) == expected_caps, "missing ZX81/HPS window capability bit");

    // Release execution & exercise MENU_CONTROL index=1 (CPU-HDMI take-over + crop_960).
    board.ok(0x02, 0, 1, "release");
    board.ok(0x13, 0, 1, "display configure");
    board.ok(0x14, 0, 1, "display enable");
    require(board.ok(0x14, 1, 1, "cpu-hdmi on") == 1u, "cpu-hdmi arg 1 failed");
    require(!board.root.fes_de25_zx81_min_standard__DOT__crop_960_sys, "crop_960 unexpectedly set for arg=1");
    require(board.ok(0x14, 1, 3, "cpu-hdmi crop") == 3u, "cpu-hdmi arg 3 failed");
    board.run_sys(4);
    require(board.root.fes_de25_zx81_min_standard__DOT__crop_960_sys, "crop_960 did not assert for arg=3");
    require(board.ok(0x14, 1, 0, "cpu-hdmi off") == 0u, "cpu-hdmi arg 0 failed");
    board.refused(0x14, 1, 2, 3, "invalid cpu-hdmi argument 2");

    // Boot openrom into FVI1 (328x270) raw-frame capture.
    bool captured_fvi1 = false;
    for (uint64_t clocks = 0; clocks < 16000000 && !captured_fvi1; clocks += 200000) {
        board.run_sys(200000);
        for (unsigned slot = 0; slot < 3 && !captured_fvi1; ++slot) {
            const uint32_t seq = board.capture_word(slot, kCaptureSlotBytes - 64u);
            const uint32_t dims = board.capture_word(slot, kCaptureSlotBytes - 60u);
            const uint32_t fmt_seq = board.capture_word(slot, kCaptureSlotBytes - 24u);
            const uint32_t fmt_magic = board.capture_word(slot, kCaptureSlotBytes - 20u);
            const uint32_t pal0 = board.capture_word(slot, 0x1FF800u);
            const uint32_t pal1 = board.capture_word(slot, 0x1FF804u);
            const uint32_t rast = board.capture_word(0, kCaptureSlotBytes - 28u);
            if (seq >= 1 && dims == ((270u << 16) | 328u) && fmt_seq == seq && fmt_magic == kFvi1Magic &&
                pal0 == 0x00FFFFFFu && pal1 == 0x00000000u && rast == kRastMagic) {
                bool saw_ink = false, saw_paper = false;
                for (unsigned y = 0; y < 270; ++y) {
                    for (unsigned x = 0; x < 328u / 4u; ++x) {
                        const uint32_t w = board.capture_word(slot, y * kCaptureStrideBytes + x * 4u);
                        for (unsigned b = 0; b < 4; ++b) {
                            const uint8_t px = (w >> (b * 8)) & 0xffu;
                            require(px <= 1u, "pixel index out of monochrome [0,1] range");
                            if (px == 0u) saw_paper = true;
                            if (px == 1u) saw_ink = true;
                        }
                    }
                }
                if (saw_ink && saw_paper) captured_fvi1 = true;
            }
        }
    }
    require(captured_fvi1, "ZX81 openrom did not emit a complete 328x270 FVI1 frame with visible ink + RAST");
    require(board.window_read(0x24) == 0, "window reported fault");
    require(board.read(kFault) == 0, "transport reported fault");

    std::cout << "de25 zx81 min standard: ok (328x270 FVI1 openrom K-cursor + RAST at "
              << board.sys_clocks << " clk_sys clocks)\n";
    return 0;
}
