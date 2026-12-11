// SPDX-License-Identifier: MIT
// Full fabric simulation. Only memory backing, keyboard events and
// observation live on the host. The guest boots through the AT controller.
#include "Vnative_board.h"
#include "at_keys.h"
#include "pc386_ddr_model.h"

#include <charconv>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <iostream>
#include <iterator>
#include <string_view>
#include <vector>

namespace {

void Check(bool ok, const char *why) {
    if (!ok) throw std::runtime_error(why);
}

void Load(const std::string &path, uint8_t *out, unsigned size) {
    std::ifstream in(path, std::ios::binary);
    in.read(reinterpret_cast<char *>(out), size);
    if (!in || in.peek() != EOF) throw std::runtime_error("missing or wrong size: " + path);
}

class Board {
    Vnative_board top;
    pc386::Window video;
    pc386::Port vram{video, 0x28600001, "286 VGA VRAM"};
    pc386::Port capture{video, 0x28600002, "286 VGA capture"};
    uint8_t p2_read = 0, p2_byteenable = 0xff, p2_readdatavalid = 0;
    uint64_t p2_readdata = 0;
    std::vector<uint8_t> ram = std::vector<uint8_t>(4 << 20);
    std::ifstream disk;
    std::ofstream trace;
    std::string console, frame_path;
    AtKeys keys;
    bool game;
    uint64_t cycles = 0, ticks = 0, launch = 0;
    unsigned disk_beats = 0, vga_beats = 0, keyboard_reads = 0, edges = 0;
    unsigned stage = 0, hma_writes = 0, xms_writes = 0;
    unsigned painted_frame = 0, frames = 0;
    bool painted = false;
    unsigned port_reads = 0, port_writes = 0;

    void Trace(const char *event, unsigned value) {
        trace << ticks << ',' << cycles + 1 << ',' << event << ',' << value << '\n';
    }

    bool Frame(bool verify) {
        const unsigned width = top.frame_width, height = top.frame_height;
        Check(frames && width == 320 && height == 400 && top.frame_buffer < 3,
              "no completed mode 13h frame");
        bool nonuniform = false;
        uint32_t first_pixel = 0;
        std::ofstream out(frame_path, std::ios::binary);
        out << "P6\n" << width << ' ' << height << "\n255\n";
        const uint32_t base = pc386::CAPTURE_OFFSET + top.frame_buffer * pc386::CAPTURE_BYTES;
        // Mode 13h is captured with doubled scan lines. The COM writes
        // five different palette indices across a dword boundary.
        constexpr uint32_t first[] = {0x00aa00, 0x0000aa, 0x00aaaa, 0xaa00aa, 0xaa0000};
        for (unsigned y = 0; y < height; ++y)
            for (unsigned x = 0; x < width; ++x) {
                uint32_t rgb;
                std::memcpy(&rgb, video.at(base + y * pc386::CAPTURE_STRIDE + 4 * x), 4);
                const char pixels[] = {char(rgb >> 16), char(rgb >> 8), char(rgb)};
                if (x == 0 && y == 0) first_pixel = rgb;
                nonuniform |= ((rgb ^ first_pixel) & 0xffffff) != 0;
                if (verify) {
                    const uint32_t expected = y < 2 && x < std::size(first) ? first[x] : 0xffffff;
                    Check((rgb & 0xffffff) == expected, "mode 13h pixel mismatch");
                }
                out.write(pixels, 3);
            }
        out.close();
        Check(bool(out), "could not capture VGA frame");
        return nonuniform;
    }

    void Console(uint8_t value) {
        if (!game && stage == 2 && value == 0xa4) {
            keys.QueueUsage(0x3d); // F4
            keys.QueueUsage(0x4f); // Right
            stage = 3;
            return;
        }
        if (!game && stage == 3 && value == 0xa5) {
            painted = true;
            painted_frame = frames;
            return;
        }
        console += char(value);
        std::cout << char(value) << std::flush;
        const auto ends = [&](std::string_view suffix) {
            return console.size() >= suffix.size() &&
                   console.compare(console.size() - suffix.size(), suffix.size(), suffix) == 0;
        };
        if (stage == 0 && ends("C:\\>")) {
            Check(disk_beats > 64 * 86, "no ATA boot transfer");
            if (game) {
                keys.Queue("cd \\ultima6\r");
                stage = 1;
            } else {
                keys.Queue("atvga\r");
                stage = 2;
                launch = ticks;
            }
        } else if (stage == 1 && ends("C:\\ULTIMA6>")) {
            keys.Queue("game.exe\r");
            stage = 2;
            launch = ticks;
        }
    }

    void Memory() {
        if (!top.ram_valid) return;
        unsigned addr = top.mem_address & ~1u;
        if (addr >= 0xff0000) addr &= 0xfffff;
        if (addr >= ram.size()) {
            top.ram_rdata = 0xffff;
            return;
        }
        if (top.mem_write && (addr < 0xa0000 || addr >= 0x100000)) {
            if (addr >= 0x110000) ++xms_writes;
            else if (addr >= 0x100000) ++hma_writes;
            if (top.mem_lanes & 1) ram[addr] = uint8_t(top.mem_wdata);
            if (top.mem_lanes & 2) ram[addr + 1] = uint8_t(top.mem_wdata >> 8);
        }
        top.ram_rdata = ram[addr] | (unsigned(ram[addr + 1]) << 8);
    }

    void Clock() {
        pc386::PortSignals one{&top.p1_address, &top.p1_burstcount, &top.p1_read, &top.p1_write,
                               &top.p1_writedata, &top.p1_byteenable, &top.p1_waitrequest,
                               &top.p1_readdata, &top.p1_readdatavalid};
        pc386::PortSignals two{&top.p2_address, &top.p2_burstcount, &p2_read, &top.p2_write,
                               &top.p2_writedata, &p2_byteenable, &top.p2_waitrequest,
                               &p2_readdata, &p2_readdatavalid};
        top.key_event_valid = keys.Valid();
        top.key_event_code = keys.Code();
        top.key_event_press = keys.Press();
        top.clk = 0;
        top.eval();
        const bool reading = top.disk_valid;
        const auto beat = top.disk_address;
        const bool tick = top.cpu_tick;
        const bool before = top.speaker;
        if (!top.reset) {
            Check(!reading || !top.disk_write, "unexpected ATA write");
            Memory();
            if (top.key_event_valid && top.key_event_accept) {
                if (game && launch && top.key_event_press)
                    std::cout << "PC286 AT: launched+" << ticks - launch << " HID=" << std::hex
                              << unsigned(top.key_event_code) << std::dec << std::endl;
                keys.Accepted();
            }
            if (top.debug_valid) Console(top.debug_byte);
            if (top.vga_access) ++vga_beats;
            if (top.port_access) {
                if (top.port == 0x61) {
                    Trace(top.port_write ? "port61_write" : "port61_read", top.port_data);
                    ++(top.port_write ? port_writes : port_reads);
                }
                if (top.port_write && top.port == 0x42) Trace("pit42_write", top.port_data);
                if (top.port_write && top.port == 0x43) Trace("pit43_write", top.port_data);
                if (!top.port_write && top.port == 0x60) ++keyboard_reads;
            }
            vram.drive(one, cycles);
            capture.drive(two, cycles);
        }
        top.clk = 1;
        top.eval();
        if (!top.reset && before != top.speaker) {
            ++edges;
            Trace("speaker", top.speaker);
        }
        // Unprogrammed CRTC totals can generate thousands of short rasters
        // before the mode set. Count published mode 13h frames only.
        if (top.frame_done && launch && ram[0x449] == 0x13 &&
            top.frame_width == 320 && top.frame_height == 400) ++frames;
        top.disk_rvalid = reading;
        if (reading) {
            Check(beat < 262080u * 64, "disk address out of range");
            disk.seekg(8ull * beat);
            char bytes[8];
            disk.read(bytes, 8);
            Check(bool(disk), "short disk read");
            uint64_t data = 0;
            for (unsigned i = 0; i < 8; ++i) data |= uint64_t(uint8_t(bytes[i])) << (8 * i);
            top.disk_rdata = data;
            ++disk_beats;
        }
        ++cycles;
        if (tick) {
            ++ticks;
            if (game && launch) keys.Poll(ticks - launch);
        }
    }

    void Report() {
        std::cout << "\nPC286 AT: tick=" << ticks << " launched+" << (launch ? ticks - launch : 0)
                  << " PC=" << std::hex << top.cs << ':' << top.ip << " mode=" << unsigned(ram[0x449])
                  << std::dec << " disk beats=" << disk_beats << " keyboard=" << keyboard_reads
                  << " HMA writes=" << hma_writes << " XMS writes=" << xms_writes
                  << " VGA=" << vga_beats << " frames=" << frames << " edges=" << edges
                  << " underflows=" << top.scanout_underflows << " drops=" << top.capture_drops << std::endl;
        trace.flush();
        Check(bool(trace), "speaker trace write failed");
    }

public:
    Board(const std::string &dir, const char *image, const char *script, uint64_t budget)
        : disk(image, std::ios::binary), game(script != nullptr) {
        Check(bool(disk) && disk.seekg(0, std::ios::end).tellg() == 262080 * 512, "expected a 260x16x63 disk");
        Load(dir + "/bios.bin", ram.data() + 0xf0000, 0x10000);
        Load(dir + "/vgabios.bin", ram.data() + 0xc0000, 0x8000);
        if (script) keys.ReadScript(script, budget);
        // Keep the frame and trace for each run together. Never truncate a
        // previous capture or the supplied disk, even through a file alias.
        std::string pattern = dir + "/capture.XXXXXX";
        Check(mkdtemp(pattern.data()) != nullptr, "cannot create capture directory");
        std::cout << "PC286 AT capture directory " << pattern << std::endl;
        frame_path = pattern + "/last-frame.ppm";
        trace.open(pattern + "/speaker.csv");
        Check(bool(trace), "cannot open trace");
        trace << "guest_tick,fabric_clock,event,value\n";
    }

    void Run(uint64_t budget) {
        top.reset = 1;
        for (unsigned i = 0; i < 8; ++i) Clock();
        top.reset = 0;
        for (;;) {
            Clock();
            if (top.unsupported || (top.halted && !(top.flags & 0x200))) {
                Report();
                throw std::runtime_error("CPU stopped");
            }
            if (cycles % 25'000'000 == 0) {
                Report();
                if (frames && ram[0x449] == 0x13) Frame(false);
                if (game && frames && ram[0x449] == 3)
                    throw std::runtime_error("program returned to text mode");
            }
            if (!launch) {
                Check(ticks < 60'000'000, "no DOS launch before timeout");
            } else if (painted && frames - painted_frame >= 3) {
                Report();
                Frame(true);
                Check(hma_writes == 4 && xms_writes == 2, "wrong HMA or XMS write count");
                Check(vga_beats > 32000 && keyboard_reads == 18 && keys.Finished() &&
                      !top.capture_drops && !top.scanout_underflows, "incomplete VGA or keyboard traffic");
                Check(edges > 4 && !top.speaker && port_reads == 2 && port_writes == 2,
                      "expected two speaker gate updates and PIT2 output");
                std::cout << "PC286 AT VGA PASS: HMA, INT 15h move, mode 13h pixels, odd word, PIT2, F4 and Right\n";
                break;
            } else if (ticks - launch >= budget) {
                Report();
                Check(game, "ATVGA did not report success before timeout");
                Check(keys.Finished(), "keyboard script still pending at timeout");
                Check(ram[0x449] == 0x13 && Frame(false), "no visible mode 13h output at timeout");
                Check(!top.capture_drops && !top.scanout_underflows, "VGA capture error");
                std::cout << "PC286 private game probe ended at the requested clock budget\n";
                break;
            }
        }
        top.final();
    }
};
}

int main(int argc, char **argv) {
    try {
        Check(argc == 3 || argc == 5, "usage: Vnative_board build-directory disk [clocks key-script]");
        uint64_t budget = 32'000'000;
        if (argc == 5) {
            const char *end = argv[3] + std::strlen(argv[3]);
            auto parsed = std::from_chars(argv[3], end, budget);
            Check(parsed.ec == std::errc{} && parsed.ptr == end && budget, "invalid game clock budget");
        }
        Board board(argv[1], argv[2], argc == 5 ? argv[4] : nullptr, budget);
        board.Run(budget);
        return 0;
    } catch (const std::exception &error) {
        std::cerr << "PC286 AT: " << error.what() << '\n';
        return 1;
    }
}
