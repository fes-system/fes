// SPDX-License-Identifier: GPL-2.0-or-later
// DE25 Commodore 64 standard component through its real computer slave: the
// atomic transport, the firmware front end, the mailbox and the machine.
// Execution cannot be released before a firmware image with a matching CRC is
// committed; the open diagnostic firmware is then uploaded, the synthetic D64
// is committed through the mailbox (pairs at even and odd addresses) into board SDRAM,
// and the diagnostic runs to its PASS stage: CPU, CIA timers and
// interrupts, SID, joystick and keyboard from the mailbox, and the native
// 1541 loading from the committed disk. The scanout slave and its memory
// master stay idle in the managed variant.
// argv: firmware image, D64 image.
#include "Vfes_de25_c64_standard.h"
#include "Vfes_de25_c64_standard___024root.h"
#include "verilated.h"
#include "../sim/sdram_model.h"

#include <cstdint>
#include <fstream>
#include <iostream>
#include <iterator>
#include <string>
#include <vector>

namespace {

constexpr uint64_t kSysHalfPs = 9574;    // nominal 52.224 MHz, rounded to ps
constexpr uint64_t kBusHalfPs = 5000;    // 100 MHz peripheral clock
constexpr uint64_t kPixelHalfPs = 6734;  // nominal 74.25 MHz, rounded to ps
constexpr uint32_t kGpo = 0x0c, kGpi = 0x10, kFault = 0x14;
constexpr uint32_t kInfo = 29, kBegin = 30, kData = 31, kCommit = 32;
constexpr uint32_t kErrorIndex = 2, kErrorArgument = 3, kErrorState = 4;
constexpr uint32_t kFirmwareBytes = 36864, kDiskBytes = 174848;
constexpr uint32_t kWindowGrantBase = 0x28000000u;
constexpr uint32_t kWindowGrantSpan = 0x10000000u;
constexpr uint32_t kCaptureOffset = 0x00A00000u;
constexpr uint32_t kCaptureSlotBytes = 0x00200000u;
constexpr uint32_t kCaptureTotalBytes = 3u * kCaptureSlotBytes;
constexpr uint32_t kFvi1Magic = 0x31495646u;

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "de25 c64 standard: " << message << '\n';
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

std::vector<uint8_t> read_file(const char* path) {
    std::ifstream file(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(file), {}};
}

struct Board {
    Vfes_de25_c64_standard dut;
    Vfes_de25_c64_standard___024root& root;
    uint64_t next_sys = 0, next_pixel = 0, next_bus = 0;
    bool toggle = false;
    SdramModel sdram;
    std::vector<uint32_t> capture_ddr = std::vector<uint32_t>(kCaptureTotalBytes / 4u, 0u);
    uint32_t win_cur_addr = 0;
    uint8_t win_rem = 0;
    bool win_resp_next = false;

    Board() : root(*dut.rootp) {
        dut.clk_sys = 0;
        dut.machine_clk = 0;
        dut.pixel_clk = 0;
        dut.reset_n = 0;
        dut.pixel_reset_n = 0;
        dut.scanout_reset_n = 0;
        dut.machine_reset_n = 0;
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
        dut.video_ready = 1;
        dut.stream_ready = 1;
        dut.clock_fault = 0;
        dut.computer_read = 0;
        dut.computer_write = 0;
        dut.scanout_read = 0;
        dut.scanout_write = 0;
        dut.avm_waitrequest = 0;
        dut.avm_readdatavalid = 0;
        dut.dram_dq_i = 0;
        dut.eval();
        run_clocks(8);
        dut.reset_n = 1;
        dut.pixel_reset_n = 1;
        dut.scanout_reset_n = 1;
        dut.machine_reset_n = 1;
        run_clocks(16);
        grant_window(kWindowGrantBase, 1);
    }
    // Advance to the next edge of the three unrelated clocks: 0 pixel or a
    // falling edge, 1 a machine rise, 2 a peripheral (computer slave) rise.
    int step() {
        if (next_pixel < next_sys && next_pixel < next_bus) {
            next_pixel += kPixelHalfPs;
            dut.pixel_clk = !dut.pixel_clk;
            dut.eval();
            return 0;
        }
        if (next_bus < next_sys) {
            next_bus += kBusHalfPs;
            dut.clk_sys = !dut.clk_sys;
            dut.eval();
            return dut.clk_sys ? 2 : 0;
        }
        next_sys += kSysHalfPs;
        dut.machine_clk = !dut.machine_clk;
        if (dut.machine_clk) {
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
                        uint32_t existing = capture_ddr[word_base + lane];
                        const uint32_t val = dut.win_writedata[lane];
                        uint32_t next = existing;
                        for (unsigned b = 0; b < 4; ++b) {
                            if ((mask >> (lane * 4 + b)) & 1u) {
                                const uint32_t bmask = 0xFFu << (b * 8);
                                next = (next & ~bmask) | (val & bmask);
                            }
                        }
                        capture_ddr[word_base + lane] = next;
                    }
                }
                win_cur_addr += 16u;
                --win_rem;
                if (win_rem == 0) win_resp_next = true;
            }
        }
        dut.eval();
        if (!dut.machine_clk) sdram.falling(dut, require);
        return dut.machine_clk ? 1 : 0;
    }
    void run_clocks(uint64_t clocks) {
        for (uint64_t i = 0; i < clocks;) i += step() == 1;
    }
    void run_bus(int clocks) {
        for (int i = 0; i < clocks;) i += step() == 2;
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
                require(dut.window_writeresponsevalid && dut.window_response == 0,
                        "window write refused");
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
                require(dut.window_readdatavalid && dut.window_response == 0,
                        "window read refused");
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
    void menu_control(uint32_t index, uint32_t argument) {
        ok(0x14, index, argument, "MENU_CONTROL");
    }
    void write(uint32_t address, uint32_t value) {
        dut.computer_address = address;
        dut.computer_writedata = value;
        dut.computer_byteenable = 0xf;
        dut.computer_write = 1;
        dut.eval();
        for (int i = 0; i < 16; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_bus(1);
            if (accepted) {
                dut.computer_write = 0;
                require(dut.computer_writeresponsevalid && dut.computer_response == 0,
                        "computer write refused at " + std::to_string(address) + " response " + std::to_string(dut.computer_response));
                return;
            }
        }
        fail("computer write stalled");
    }
    uint32_t read(uint32_t address) {
        dut.computer_address = address;
        dut.computer_read = 1;
        dut.eval();
        for (int i = 0; i < 80; ++i) {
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
        for (int i = 0; i < 4096; ++i) {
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
    void firmware_begin(uint32_t bytes, uint32_t crc) {
        ok(kBegin, 0, bytes & 0xffff, "firmware total");
        ok(kBegin, 1, bytes >> 16, "firmware total high");
        ok(kBegin, 2, crc & 0xffff, "firmware crc");
    }
    void firmware_data(const std::vector<uint8_t>& image) {
        for (size_t i = 0; i < image.size(); i += 2)
            ok(kData, (i / 2) & 0xff, image[i] | (image[i + 1] << 8), "firmware data");
    }
};

void upload(Board& board, unsigned unit, const std::vector<uint8_t>& disk) {
    const uint32_t disk_crc = crc32(disk);
    board.ok(6, 4 * unit + 0, disk.size() & 0xffff, "begin total");
    board.ok(6, 4 * unit + 1, disk.size() >> 16, "begin total high");
    board.ok(6, 4 * unit + 2, disk_crc & 0xffff, "crc lo");
    board.ok(6, 4 * unit + 3, disk_crc >> 16, "crc hi");
    // A 7-byte first chunk leaves every later pair at an odd address, where
    // its low byte goes to the odd lane and its high byte to the even lane.
    for (size_t offset = 0, length = 7; offset < disk.size(); offset += length,
         length = std::min<size_t>(512, disk.size() - offset)) {
        board.ok(7, 4 * unit + 0, offset & 0xffff, "chunk offset");
        board.ok(7, 4 * unit + 1, offset >> 16, "chunk offset high");
        board.ok(7, 4 * unit + 2, length, "chunk length");
        // An odd chunk's last word carries one byte and a zero high byte.
        for (size_t i = 0; i < length; i += 2) {
            const unsigned high = i + 1 < length ? disk[offset + i + 1] : 0;
            board.ok(8, i / 2, disk[offset + i] | (high << 8), "data");
        }
    }
    board.ok(9, unit, 0, "commit");
    require(board.ok(5, 8 * unit + 5, 0, "ready") == 3, "media did not become ready");
}

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    require(argc == 4, "usage: firmware disk model");
    const unsigned model = static_cast<unsigned>(std::stoul(argv[3]));
    const bool ntsc = model % 4 == 1 || model % 4 == 2;
    const std::vector<uint8_t> firmware = read_file(argv[1]);
    const std::vector<uint8_t> disk = read_file(argv[2]);
    require(firmware.size() == kFirmwareBytes, "no diagnostic firmware");
    require(disk.size() == kDiskBytes, "no diagnostic D64");
    require(model < 6, "no such model");

    Board board;
    auto& core = board.root;
    require(board.ok(1, 0, 0, "magic") == 0x4546, "identity magic");
    require(board.ok(1, 4, 0, "tag") == 4, "ABI tag");
    require(board.ok(1, 6, 0, "minor") == 1, "ABI minor");
    // video, keyboard, gamepad, audio (bits 0-3), the C64 disk (bit 6),
    // the HPS DDR window (bit 12) and the session display (bit 13), then
    // persistence and the machine model (bits 17 and 26).
    require(board.ok(1, 7, 0, "capabilities") == 0x304f, "capability word");
    require(board.ok(1, 16, 0, "high capabilities") == 0x1c02, "high capability word");
    board.refused(0x14, 1u, 3u, kErrorState, "menu control while quiesced");
    require(board.ok(1, 8, 0, "build") == 0x1100, "build identity");

    // fes.fabric.firmware-upload: exactly 36 KiB, and no release without it.
    const uint32_t bytes = kFirmwareBytes;
    require(board.ok(kInfo, 0, 0, "bytes") == (bytes & 0xffff), "firmware size");
    require(board.ok(kInfo, 1, 0, "bytes high") == (bytes >> 16), "firmware size high");
    require(board.ok(kInfo, 2, 0, "state") == 0, "firmware starts empty");
    board.refused(2, 0, 1, kErrorState, "release without firmware");
    board.refused(kData, 0, 0, kErrorState, "data without a header");
    const uint32_t crc = crc32(firmware);
    board.firmware_begin(bytes + 2, crc);
    board.refused(kBegin, 3, crc >> 16, kErrorArgument, "wrong firmware size");
    // A complete image with the wrong CRC never becomes ready.
    board.firmware_begin(bytes, crc ^ 1u);
    board.ok(kBegin, 3, crc >> 16, "firmware crc high");
    board.firmware_data(firmware);
    board.refused(kCommit, 0, 0, kErrorArgument, "commit with a wrong CRC");
    board.refused(2, 0, 1, kErrorState, "release after a failed commit");
    board.firmware_begin(bytes, crc);
    board.ok(kBegin, 3, crc >> 16, "firmware crc high");
    board.firmware_data(firmware);
    board.ok(kCommit, 0, 0, "firmware commit");
    require(board.ok(kInfo, 2, 0, "state") == 2, "firmware did not become ready");
    // Every byte reaches its region: the CPU's BASIC, KERNAL and character
    // ROM, the VIC's copy of the character ROM and the 1541's.
    for (size_t i = 0; i < firmware.size(); ++i) {
        const size_t row = i / 2;
        const bool odd = i & 1;
        if (i < 20480) {
            const uint8_t stored = odd
                ? core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__rom__DOT__cpu_odd[row]
                : core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__rom__DOT__cpu_even[row];
            require(stored == firmware[i], "CPU firmware byte " + std::to_string(i) + " differs");
        }
        if (i >= 16384 && i < 20480) {
            const size_t char_row = (i - 16384) / 2;
            const uint8_t stored = odd
                ? core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__rom__DOT__char_odd[char_row]
                : core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__rom__DOT__char_even[char_row];
            require(stored == firmware[i], "character firmware byte " + std::to_string(i) + " differs");
        }
        if (i >= 20480) {
            const size_t drive_row = (i - 20480) / 2;
            const uint8_t stored = odd
                ? core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__rom__DOT__drive_odd[drive_row]
                : core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__rom__DOT__drive_even[drive_row];
            require(stored == firmware[i], "1541 firmware byte " + std::to_string(i) + " differs");
        }
    }

    // fes.media.c64-disk 1.0: exactly one 174,848-byte D64, committed before
    // the release as the runtime does for an initial disk.
    require(board.ok(5, 0, 0, "min lo") == (kDiskBytes & 0xffff), "disk minimum");
    require(board.ok(5, 1, 0, "min hi") == (kDiskBytes >> 16), "disk minimum high");
    require(board.ok(5, 5, 0, "state") == 1, "disk starts empty");
    upload(board, 0, disk);
    require(board.ok(5, 8, 0, "tape minimum") == 21, "TAP minimum");
    require(board.ok(5, 11, 0, "tape maximum") == 256, "TAP maximum high");
    const std::vector<uint8_t> tape = {'C','6','4','-','T','A','P','E','-','R','A','W',
                                       1,0,0,0,7,0,0,0,45,65,86,0,0xee,0x33,0};
    upload(board, 1, tape);
    for (size_t i = 0; i < tape.size(); ++i)
        require(board.sdram.byte(0x1000000 + i) == tape[i], "tape SDRAM mismatch");
    require(board.ok(12, 1, 0, "disk layout") == 5, "D64 layout");
    require(board.ok(12, 0, 0, "disk flags") == 1, "fresh D64");
    board.ok(13, 0, 0, "freeze");
    require(board.ok(12, 0, 0, "disk flags") == 5, "frozen D64");
    board.ok(10, 1, 0, "tape eject");
    require(board.ok(5, 13, 0, "tape empty") == 1, "tape stuck after eject");
    for (size_t pos = 0; pos < disk.size(); pos += 512) {
        const auto count = std::min<size_t>(disk.size() - pos, 512);
        board.ok(14, 0, pos & 0xffff, "D64 snapshot low");
        board.ok(14, 1, pos >> 16, "D64 snapshot high");
        board.ok(14, 2, count, "D64 snapshot chunk");
        for (size_t i = 0; i < count; i += 2)
            require(board.ok(15, i / 2, 0, "D64 snapshot data") ==
                        (disk[pos+i] | (disk[pos+i+1] << 8)), "D64 snapshot mismatch");
    }
    board.ok(13, 0, 2, "saved");
    board.ok(13, 0, 1, "resume");
    for (size_t i = 0; i < disk.size(); ++i)
        require(board.sdram.byte(i) == disk[i], "disk SDRAM byte " + std::to_string(i) + " differs");

    // The setting commits while the machine is held; an unknown model is
    // refused and leaves the PAL C64.
    require(board.ok(27, 1, 0, "layout") == 5, "settings layout is not fes.machine.model");
    const auto choose = [&](unsigned value) {
        board.ok(24, 0, 1, "settings begin");
        for (unsigned word = 0; word < 4; ++word) board.ok(26, word, word == 0 ? value : 0, "settings word");
    };
    choose(6);
    board.refused(24, 0, 2, kErrorArgument, "an unknown model");
    require(core.fes_de25_c64_standard__DOT__core__DOT__model == 0, "the model does not start as the PAL C64");
    choose(model);
    board.ok(24, 0, 2, "settings commit");
    require(core.fes_de25_c64_standard__DOT__core__DOT__model == model, "the setting did not choose the model");

    for (int launch = 1; launch <= 2; ++launch) {
        // The diagnostic waits for port 2 fire and the A key (row 0 bit 4).
        board.ok(4, 0, 1, "pad 0");
        board.ok(3, 0, 1u << 4, "key A");
        board.ok(2, 0, 1, "release");
        board.refused(kBegin, 0, 0, kErrorState, "firmware header while running");

        const std::string label = "launch " + std::to_string(launch);
        bool sound = false;
        for (uint64_t clocks = 0;; ++clocks) {
            board.run_clocks(1);
            const uint8_t stage = core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__debug_stage;
            const uint8_t error = core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__debug_error;
            if (board.dut.audio_sample != 0) sound = true;
            if (stage != 0 && stage != 0xff && error == 1)
                fail(label + ": diagnostic failed at stage " + std::to_string(stage));
            if (stage == 0xff) break;
            if (clocks >= 60000000ull)
                fail(label + ": did not reach PASS (stage " + std::to_string(stage) + ")");
        }
        require(sound, label + ": no SID sample reached the audio output");
        board.ok(2, 0, 0, "hold");
        board.run_clocks(16);
        require(board.dut.exec_reset && core.fes_de25_c64_standard__DOT__core__DOT__machine__DOT__debug_stage == 0,
                label + ": hold did not reset the diagnostic");
        require(board.ok(kInfo, 2, 0, "state") == 2, label + ": hold dropped the firmware");
        require(board.ok(5, 5, 0, "disk state") == 3, label + ": hold dropped the disk");
    }
    // At least one committed FVI1 (INDEX8) raw capture frame in HPS DDR, with
    // the region's height and palette.
    const uint32_t height = ntsc ? 247u : 272u;
    const uint32_t blue = ntsc ? 0x00212E78u : 0x002E2C9Bu, light_blue = ntsc ? 0x005665B3u : 0x00706DEBu;
    board.ok(2, 0, 1, "capture release");
    board.run_clocks(16);
    board.ok(0x13, 0, 1, "MENU_CONFIGURE");
    board.ok(0x14, 0, 1, "MENU_CONTROL enable");
    board.run_clocks(16);
    board.menu_control(1u, 3u);
    board.menu_control(1u, 7u);
    board.menu_control(1u, 0u);
    board.ok(0x14, 0, 0, "MENU_CONTROL quiesce");
    bool captured_fvi1 = false;
    for (uint64_t clocks = 0; clocks < 25000000ull && !captured_fvi1; clocks += 50000ull) {
        board.run_clocks(50000ull);
        const uint32_t seq = board.capture_word(0, kCaptureSlotBytes - 64u);
        const uint32_t dims = board.capture_word(0, kCaptureSlotBytes - 60u);
        const uint32_t fmt_seq = board.capture_word(0, kCaptureSlotBytes - 24u);
        const uint32_t fmt_magic = board.capture_word(0, kCaptureSlotBytes - 20u);
        const uint32_t pal6 = board.capture_word(0, 0x1FF800u + 6u * 4u);
        const uint32_t pal14 = board.capture_word(0, 0x1FF800u + 14u * 4u);
        if (seq >= 1 && dims == ((height << 16) | 384u) && fmt_seq == seq && fmt_magic == kFvi1Magic &&
            pal6 == blue && pal14 == light_blue) {
            captured_fvi1 = true;
        }
    }
    require(captured_fvi1, "raw capture did not commit the model's FVI1 frame to HPS DDR");
    require(board.window_read(0x24) == 0, "window reported fault during capture");
    require(board.read(kFault) == 0, "transport fault");
    std::cout << "de25 c64 standard: two diagnostic launches and holds passed (model " << model << ")\n";
    return 0;
}
