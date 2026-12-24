// SPDX-License-Identifier: GPL-2.0-or-later
// DE25 ZX Spectrum standard component through its real computer slave: the
// atomic transport, the firmware front end, the mailbox, the machine and the
// board SDRAM controller against a logical SDR SDRAM model. Execution cannot
// be released before a firmware image with a matching CRC is committed; the
// open diagnostic firmware is then uploaded, a PZX tape committed in two
// chunks lands in SDRAM (a byte pair straddling a halfword), the firmware's
// loader plays it back from SDRAM, and HID and controller state reach the
// keyboard matrix. The fes.machine.model setting chooses the model, which
// runs its own pages of the image. On the +2A/+3 and the Pentagon a disk image committed to media unit 1 lands 16 MiB
// up without touching the tape, and the drive's header fetch reads it back
// through the store's fetch port. The scanout slave and its memory master
// stay idle.
// argv: firmware image, PZX tape, model (0 48K, 1 128K, 2 +3, 3 Pentagon).
#include "Vfes_de25_spectrum_standard.h"
#include "Vfes_de25_spectrum_standard___024root.h"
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
constexpr uint32_t kWindowGrantBase = 0x40000000;
constexpr uint32_t kWindowGrantSpan = 0x10000000;
constexpr uint32_t kCaptureOffset = 0x00A00000;
constexpr uint32_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr uint32_t kCaptureTotalBytes = 3u * kCaptureSlotBytes;
constexpr uint32_t kFvi1Magic = 0x31495646u;
constexpr uint32_t kPcm2Offset = 0x01005000u;
constexpr uint32_t kPcm2SlotBytes = 1024u;
constexpr uint32_t kPcm2Slots = 64u;
constexpr uint32_t kPcm2HeadOffset = kPcm2Slots * kPcm2SlotBytes;
constexpr uint32_t kPcm2TotalBytes = kPcm2HeadOffset + 4096u;
constexpr uint32_t kPcm2Magic = 0x324d4350u;
constexpr uint32_t kErrorIndex = 2, kErrorArgument = 3, kErrorState = 4;
#ifndef SPECTRUM_BUILD_0
#define SPECTRUM_BUILD_0 0xccddeeffu
#define SPECTRUM_BUILD_1 0x8899aabbu
#define SPECTRUM_BUILD_2 0x44556677u
#define SPECTRUM_BUILD_3 0x00112233u
#endif

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "de25 spectrum standard: " << message << '\n';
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
    Vfes_de25_spectrum_standard dut;
    Vfes_de25_spectrum_standard___024root& root;
    uint64_t next_sys = 0, next_pixel = 0, next_bus = 0;
    bool toggle = false;
    SdramModel sdram;
    bool machine_clock_stopped = false;
    std::vector<uint32_t> capture_ddr = std::vector<uint32_t>(kCaptureTotalBytes / 4u, 0);
    std::vector<uint32_t> pcm2_ddr = std::vector<uint32_t>(kPcm2TotalBytes / 4u, 0);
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
        if (machine_clock_stopped) return 0;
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
                } else if (offset >= kPcm2Offset && offset + 16u <= kPcm2Offset + kPcm2TotalBytes) {
                    const uint32_t word_base = (offset - kPcm2Offset) / 4u;
                    const uint32_t mask = dut.win_byteenable;
                    for (unsigned lane = 0; lane < 4; ++lane) {
                        uint32_t next = pcm2_ddr[word_base + lane];
                        const uint32_t val = dut.win_writedata[lane];
                        for (unsigned b = 0; b < 4; ++b) {
                            if ((mask >> (lane * 4 + b)) & 1u) {
                                const uint32_t bmask = 0xFFu << (b * 8);
                                next = (next & ~bmask) | (val & bmask);
                            }
                        }
                        pcm2_ddr[word_base + lane] = next;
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
    void run_clocks(int clocks) {
        for (int i = 0; i < clocks;) i += step() == 1;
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
                        "computer write refused");
                return;
            }
        }
        fail("computer write stalled");
    }
    uint32_t read(uint32_t address, bool expect_fault = false) {
        dut.computer_address = address;
        dut.computer_read = 1;
        dut.eval();
        for (int i = 0; i < 80; ++i) {
            const bool accepted = !dut.computer_waitrequest;
            run_bus(1);
            if (accepted) {
                dut.computer_read = 0;
                require(dut.computer_readdatavalid && dut.computer_response == (expect_fault ? 2 : 0),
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

}  // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    require(argc == 4, "usage: firmware tape model");
    const unsigned model = static_cast<unsigned>(std::stoul(argv[3]));
    const bool beta = model == 3, upd765 = model == 2;
    const std::vector<uint8_t> firmware = read_file(argv[1]);
    const std::vector<uint8_t> tape = read_file(argv[2]);
    require(firmware.size() == 163840, "no diagnostic firmware");
    require(model < 4, "no such model");
    require(tape.size() > 16 && tape.size() <= 512, "no diagnostic tape");

    Board board;
    auto& core = board.root;
    require(board.ok(1, 0, 0, "magic") == 0x4546, "identity magic");
    require(board.ok(1, 4, 0, "tag") == 4, "ABI tag");
    require(board.ok(1, 6, 0, "minor") == 1, "ABI minor");
    // video, keyboard, gamepad, audio, spectrum tape (bits 0-3 and 5), the
    // HPS DDR window (bit 12), the session display (bit 13) and the spectrum
    // disk (bit 15), then persistence and the machine model (bits 17 and 26).
    require(board.ok(1, 7, 0, "capabilities") == 0xb02f, "capability word");
    require(board.ok(1, 16, 0, "high capabilities") == 0x0402, "high capability word");
    constexpr uint16_t first_build_word = (SPECTRUM_BUILD_3 >> 24) |
                                          ((SPECTRUM_BUILD_3 >> 8) & 0xff00);
    require(board.ok(1, 8, 0, "build") == first_build_word, "build identity");

    // fes.fabric.firmware-upload: exactly every model's ROMs, and no release
    // without it.
    const uint32_t bytes = static_cast<uint32_t>(firmware.size());
    require(board.ok(kInfo, 0, 0, "bytes") == (bytes & 0xffff), "firmware size");
    require(board.ok(kInfo, 1, 0, "bytes high") == (bytes >> 16), "firmware size high");
    require(board.ok(kInfo, 2, 0, "state") == 0, "firmware starts empty");
    board.refused(kInfo, 5, 0, kErrorIndex, "firmware info index");
    board.refused(2, 0, 1, kErrorState, "release without firmware");
    board.refused(kData, 0, 0, kErrorState, "data without a header");
    board.refused(kBegin, 1, 0, kErrorIndex, "header out of order");
    const uint32_t crc = crc32(firmware);
    board.firmware_begin(bytes + 2, crc);
    board.refused(kBegin, 3, crc >> 16, kErrorArgument, "wrong firmware size");
    // A complete image with the wrong CRC never becomes ready.
    board.firmware_begin(bytes, crc ^ 1u);
    board.ok(kBegin, 3, crc >> 16, "firmware crc high");
    require(board.ok(kInfo, 2, 0, "state") == 1, "firmware is loading");
    board.refused(kCommit, 0, 0, kErrorState, "commit before the image");
    board.refused(kData, 1, 0, kErrorIndex, "data out of order");
    board.firmware_data(firmware);
    board.refused(kData, 0, 0, kErrorState, "data past the image");
    require(board.ok(kInfo, 3, 0, "received") == (bytes & 0xffff), "received count");
    board.refused(kCommit, 0, 0, kErrorArgument, "commit with a wrong CRC");
    board.refused(2, 0, 1, kErrorState, "release after a failed commit");
    board.firmware_begin(bytes, crc);
    board.ok(kBegin, 3, crc >> 16, "firmware crc high");
    board.firmware_data(firmware);
    board.ok(kCommit, 0, 0, "firmware commit");
    require(board.ok(kInfo, 2, 0, "state") == 2, "firmware did not become ready");
    for (size_t i = 0; i < firmware.size(); ++i) {
        const uint8_t stored = (i & 1)
            ? core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__rom__DOT__odd[i / 2]
            : core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__rom__DOT__even[i / 2];
        require(stored == firmware[i], "firmware byte " + std::to_string(i) + " differs");
    }

    // fes.media.spectrum-tape 2.0: a PZX image of 10 bytes to 16 MiB.
    require(board.ok(5, 0, 0, "min lo") == 10, "tape minimum");
    require(board.ok(5, 3, 0, "max hi") == 0x100, "tape maximum high");
    require(board.ok(5, 5, 0, "state") == 1, "tape starts empty");
    // The setting commits while the machine is held; an unknown model is
    // refused and leaves the 48K.
    require(board.ok(27, 1, 0, "layout") == 5, "settings layout is not fes.machine.model");
    const auto choose = [&](unsigned value) {
        board.ok(24, 0, 1, "settings begin");
        for (unsigned word = 0; word < 4; ++word) board.ok(26, word, word == 0 ? value : 0, "settings word");
    };
    choose(4);
    board.refused(24, 0, 2, kErrorArgument, "an unknown model");
    require(core.fes_de25_spectrum_standard__DOT__core__DOT__model == 0, "the model does not start as the 48K");
    choose(model);
    board.ok(24, 0, 2, "settings commit");
    require(core.fes_de25_spectrum_standard__DOT__core__DOT__model == model, "the setting did not choose the model");
    board.ok(2, 0, 1, "release");
    board.refused(kBegin, 0, 0, kErrorState, "firmware header while running");

    const uint32_t tape_crc = crc32(tape);
    board.ok(6, 0, tape.size(), "begin total");
    board.ok(6, 1, 0, "begin total high");
    board.ok(6, 2, tape_crc & 0xffff, "crc lo");
    board.ok(6, 3, tape_crc >> 16, "crc hi");
    // A 7-byte chunk leaves the next one at an odd offset, so its pair at
    // bytes 7 and 8 straddles two SDRAM halfwords.
    for (const auto [offset, length] : {std::pair<size_t, size_t>{0, 7}, {7, tape.size() - 7}}) {
        board.ok(7, 0, offset, "chunk offset");
        board.ok(7, 1, 0, "chunk offset high");
        board.ok(7, 2, length, "chunk length");
        for (size_t i = 0; i < length; i += 2) {
            const unsigned low = tape[offset + i];
            const unsigned high = i + 1 < length ? tape[offset + i + 1] : 0;
            board.ok(8, i / 2, low | (high << 8), "data");
        }
    }
    board.ok(9, 0, 0, "commit");
    require(board.ok(5, 5, 0, "ready") == 3, "tape did not become ready");
    for (size_t i = 0; i < tape.size(); ++i)
        require(board.sdram.byte(i) == tape[i], "SDRAM byte " + std::to_string(i) + " differs");

    // The diagnostic's loader starts the deck, which streams the image back
    // from SDRAM: three successive pilot edges 1200 T apart, then the four
    // bytes the loader decodes into $8100.
    int matched = 0;
    bool seen_edge = false, last_ear = false, last_tick = false;
    uint32_t since = 0;
    for (uint64_t clocks = 0; matched < 3; ++clocks) {
        board.run_clocks(1);
        const bool tick = core.fes_de25_spectrum_standard__DOT__core__DOT__tick;
        if (tick && !last_tick && seen_edge) ++since;
        last_tick = tick;
        const bool ear = core.fes_de25_spectrum_standard__DOT__core__DOT__ear;
        if (ear != last_ear) {
            matched = seen_edge && since == 1200 ? matched + 1 : seen_edge ? 0 : matched;
            seen_edge = true;
            since = 0;
            last_ear = ear;
        }
        require(clocks < 8000000, "no tape pilot from SDRAM (" + std::to_string(matched) + " edges)");
    }
    const uint8_t loaded[4] = {0xa5, 0x3c, 0x81, 0x7e};
    auto ram = [&](unsigned offset) {
        return core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__ram__DOT__bank__BRA__2__KET____DOT__mem[offset];
    };
    for (uint64_t clocks = 0;; ++clocks) {
        bool done = true;
        for (unsigned i = 0; i < 4; ++i) done &= ram(0x100 + i) == loaded[i];
        if (done) break;
        require(clocks < 20000000, "the loader did not decode the tape from SDRAM");
        board.run_clocks(1);
    }

    // fes.media.spectrum-disk 1.0, media unit 1: 8 KiB to 2,834,432 bytes.
    // The image is an 8 KiB header-only raw track disk: byte 8 is 14, which
    // the drive reads as 16 KiB slots, and byte 7 has no launch flag, so the
    // machine is not reset. Byte 8 of the tape is something else.
    require(board.ok(5, 8, 0, "disk min lo") == 0x2000, "disk minimum");
    require(board.ok(5, 11, 0, "disk max hi") == 0x2b, "disk maximum high");
    require(board.ok(5, 13, 0, "disk state") == 1, "disk starts empty");
    std::vector<uint8_t> disk(8192);
    for (size_t i = 0; i < disk.size(); ++i) disk[i] = static_cast<uint8_t>(i * 37 + (i >> 8));
    disk[7] = 0;
    disk[8] = 14;
    require(tape.size() > 8 && tape[8] != 14, "the tape's byte 8 must differ from the disk's");
    const auto big_slots = [&] {
        return core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__beta__DOT__drives__DOT__big_slots ||
               core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__upd765__DOT__drives__DOT__big_slots;
    };
    require(!big_slots(), "a drive read a header before a disk was committed");
    const uint32_t disk_crc = crc32(disk);
    board.ok(6, 4, disk.size() & 0xffff, "disk begin total");
    board.ok(6, 5, disk.size() >> 16, "disk begin total high");
    board.ok(6, 6, disk_crc & 0xffff, "disk crc lo");
    board.ok(6, 7, disk_crc >> 16, "disk crc hi");
    for (size_t offset = 0; offset < disk.size(); offset += 512) {
        board.ok(7, 4, offset & 0xffff, "disk chunk offset");
        board.ok(7, 5, offset >> 16, "disk chunk offset high");
        board.ok(7, 6, 512, "disk chunk length");
        for (size_t i = 0; i < 512; i += 2)
            board.ok(8, i / 2, disk[offset + i] | (disk[offset + i + 1] << 8), "disk data");
    }
    board.ok(9, 1, 0, "disk commit");
    require(board.ok(5, 13, 0, "disk ready") == 3, "disk did not become ready");
    require(board.ok(5, 5, 0, "tape still ready") == 3, "the disk transfer dropped the tape");
    for (size_t i = 0; i < disk.size(); ++i)
        require(board.sdram.byte(0x1000000 + i) == disk[i], "disk SDRAM byte " + std::to_string(i) + " differs");
    for (size_t i = 0; i < tape.size(); ++i)
        require(board.sdram.byte(i) == tape[i], "the disk overwrote tape byte " + std::to_string(i));
    // Only the selected model's drive reads the disk.
    for (uint64_t clocks = 0; clocks < 200000 && !big_slots(); ++clocks) board.run_clocks(1);
    require(core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__beta__DOT__drives__DOT__big_slots == beta,
            "the Beta 128 drive read the wrong machine's disk header");
    require(core.fes_de25_spectrum_standard__DOT__core__DOT__machine__DOT__upd765__DOT__drives__DOT__big_slots == upd765,
            "the uPD765A drive read the wrong machine's disk header");

    // HID usage 0x04 ('A') is bit 4 of keyboard row 0.
    board.ok(3, 0, 1u << 4, "key A");
    board.run_clocks(60000);
    const uint64_t matrix = core.fes_de25_spectrum_standard__DOT__core__DOT__matrix;
    require((matrix & 0xffffffffffULL) == (0xffffffffffULL & ~(1ULL << 5)),
            "HID A did not land on the Spectrum A key");
    board.ok(3, 0, 0, "keys up");
    // Port 1 Up/Fire: Sinclair joystick 1 is keys 9 and 0.
    board.ok(4, 1, 0x11, "pad 1");
    board.run_clocks(60000);
    const uint64_t joystick = core.fes_de25_spectrum_standard__DOT__core__DOT__matrix;
    require((joystick & 0xffffffffffULL) == (0xffffffffffULL & ~(1ULL << 21) & ~(1ULL << 20)),
            "Sinclair joystick 1 did not press 9 and 0");

    // The committed firmware survives a hold: a relaunch needs no new upload.
    board.ok(2, 0, 0, "hold");
    require(board.ok(kInfo, 2, 0, "state") == 2, "a hold dropped the firmware");
    board.ok(2, 0, 1, "second release");
    // Verify at least 1 committed FVI1 (320x240 INDEX8) raw capture frame in HPS DDR.
    bool captured_fvi1 = false;
    for (uint64_t clocks = 0; clocks < 2000000 && !captured_fvi1; clocks += 5000) {
        board.run_clocks(5000);
        const uint32_t seq = board.capture_word(0, kCaptureSlotBytes - 64u);
        const uint32_t dims = board.capture_word(0, kCaptureSlotBytes - 60u);
        const uint32_t fmt_seq = board.capture_word(0, kCaptureSlotBytes - 24u);
        const uint32_t fmt_magic = board.capture_word(0, kCaptureSlotBytes - 20u);
        const uint32_t pal0 = board.capture_word(0, 0x1FF800u);
        const uint32_t pal7 = board.capture_word(0, 0x1FF800u + 7u * 4u);
        if (seq >= 1 && dims == ((240u << 16) | 320u) && fmt_seq == seq && fmt_magic == kFvi1Magic &&
            pal0 == 0x00000000u && pal7 == 0x00CDCDCDu) {
            captured_fvi1 = true;
        }
    }
    require(captured_fvi1, "raw capture did not commit a valid 320x240 FVI1 frame to HPS DDR");
    // Verify at least 1 committed PCM2 stereo audio block with valid IEEE CRC-32.
    const auto crc32_words = [](const uint32_t* words, size_t count) -> uint32_t {
        uint32_t c = 0xffffffffu;
        for (size_t i = 0; i < count; ++i) {
            uint32_t w = words[i];
            for (int b = 0; b < 4; ++b) {
                c ^= w & 0xffu;
                for (int bit = 0; bit < 8; ++bit) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : c >> 1;
                w >>= 8;
            }
        }
        return c ^ 0xffffffffu;
    };
    const uint32_t pcm_head_seq = board.pcm2_ddr[kPcm2HeadOffset / 4u];
    const uint32_t pcm_head_magic = board.pcm2_ddr[kPcm2HeadOffset / 4u + 1u];
    require(pcm_head_seq >= 1u && pcm_head_magic == kPcm2Magic,
            "PCM2 audio capture did not commit a block to HPS DDR");
    const uint32_t pcm_slot = ((pcm_head_seq - 1u) % kPcm2Slots) * (kPcm2SlotBytes / 4u);
    require(board.pcm2_ddr[pcm_slot] == pcm_head_seq &&
            board.pcm2_ddr[pcm_slot + 1u] == kPcm2Magic &&
            board.pcm2_ddr[pcm_slot + 5u] == 48000u &&
            board.pcm2_ddr[pcm_slot + 7u] == 2u,
            "PCM2 slot header mismatch");
    require(board.pcm2_ddr[pcm_slot + 6u] == crc32_words(&board.pcm2_ddr[pcm_slot + 16u], 128u),
            "PCM2 slot IEEE CRC-32 mismatch");
    require(board.window_read(0x24) == 0, "window reported fault during capture");
    require(board.read(kFault) == 0, "transport fault");
    std::cout << "de25 spectrum standard: ok (model " << model << ")\n";
    return 0;
}
