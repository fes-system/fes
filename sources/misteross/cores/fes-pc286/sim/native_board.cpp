// SPDX-License-Identifier: MIT
// Full fabric simulation. Only memory backing, keyboard events and
// observation live on the host. The guest boots through the AT controller.
#include "Vnative_board.h"
#include "at_keys.h"
#include "private_run.h"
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
    // Guest writes are confined to this private copy of the input disk.
    std::vector<uint8_t> disk = std::vector<uint8_t>(262080u * 512);
    unsigned disk_writes = 0, write_words = 0;
    bool disk_service = false, between_sectors = false;
    std::ofstream trace;
    std::string console, frame_path;
    AtKeys keys;
    PrivateRun run;
    std::string program = "game.exe";
    bool game, fes_bios, screen_bios;
    std::vector<uint8_t> post_codes;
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

    void DosPrompt() {
        Check(disk_beats > 64 * 86, "no ATA boot transfer");
        if (fes_bios) {
            Check(post_codes == std::vector<uint8_t>{0x10, 0x20, 0x30, 0x7c},
                  "FES AT/286 POST and boot checkpoints are incomplete");
            std::cout << "\nFES AT/286 POST and DOS boot passed\n";
        }
        if (game) {
            keys.Queue("cd \\ultima6\r");
            stage = 1;
        } else {
            keys.Queue("atvga\r");
            stage = 2;
            launch = ticks;
        }
    }

    bool VgaDosPrompt() {
        // VGA monochrome/color odd-even addressing stores characters in
        // plane zero at twice the cell index. FreeCOM uses page zero.
        const unsigned row = ram[0x451];
        constexpr std::string_view prompt = "C:\\>";
        if (ram[0x449] != 3 || ram[0x462] != 0 || row >= 25 || ram[0x450] != prompt.size())
            return false;
        for (unsigned col = 0; col < prompt.size(); ++col)
            if (pc386::vram_byte(video, 2 * (80 * row + col), 0) != prompt[col]) return false;
        return true;
    }

    void Console(uint8_t value) {
        if (!game && stage == 2 && value == 0xa4) {
            keys.QueueVideoShortcuts();
            stage = 3;
            return;
        }
        if (!game && stage == 3 && value == 0xa6) {
            keys.QueueAltHandoff();
            stage = 4;
            return;
        }
        if (!game && stage == 4 && value == 0xa5) {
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
        if (!screen_bios && stage == 0 && ends("C:\\>")) {
            DosPrompt();
        } else if (stage == 1 && ends("C:\\ULTIMA6>")) {
            keys.Queue(program + "\r");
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

    void DiskBeat(unsigned beat, bool writing, uint64_t data) {
        Check(beat < disk.size() / 8, "disk address out of range");
        auto bytes = disk.data() + 8 * beat;
        if (writing) {
            if (!game) {
                Check(disk_writes < 128 && beat == 61 * 64 + disk_writes, "unexpected ATA store address");
                for (unsigned i = 0; i < 4; ++i)
                    Check(uint16_t(data >> (16 * i)) == 0xa500 + 4 * disk_writes + i,
                          "wrong ATA store data");
            }
            for (unsigned i = 0; i < 8; ++i) bytes[i] = uint8_t(data >> (8 * i));
            ++disk_writes;
        } else {
            uint64_t value = 0;
            for (unsigned i = 0; i < 8; ++i) value |= uint64_t(bytes[i]) << (8 * i);
            top.disk_rdata = value;
            ++disk_beats;
        }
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
        const bool accessing = !top.reset && top.disk_valid;
        const bool writing = top.disk_write;
        const auto data = top.disk_wdata;
        const auto beat = top.disk_address;
        const bool tick = top.cpu_tick;
        const bool before = top.speaker;
        if (!top.reset) {
            Memory();
            // The test BIOS issues one ATA command per sector with IF clear.
            // Between commands the device can be idle inside an INT 13h.
            if (top.cs != 0xf000) disk_service = false;
            else if (top.ip == 0x200) disk_service = true;
            if (!game && disk_service && top.disk_idle && disk_writes == 64)
                between_sectors = true;
            if (top.key_event_valid && top.key_event_accept) {
                if (game && launch && top.key_event_press)
                    std::cout << "PC286 AT: launched+" << ticks - launch << " HID=" << std::hex
                              << unsigned(top.key_event_code) << std::dec << std::endl;
                keys.Accepted();
            }
            if (top.debug_valid) Console(top.debug_byte);
            if (top.vga_access) ++vga_beats;
            if (top.port_access) {
                if (top.port_write && top.isa_port == 0x1f0) ++write_words;
                if (fes_bios && top.port_write && top.isa_port == 0x80) {
                    post_codes.push_back(top.port_data);
                    Trace("post80_write", top.port_data);
                    if (top.port_data == 0x30) {
                        constexpr std::string_view title = "FES AT/286 BIOS 1.00";
                        Check(ram[0x449] == 3, "FES AT/286 POST did not select VGA text");
                        for (unsigned col = 0; col < title.size(); ++col)
                            Check(pc386::vram_byte(video, col * 2, 0) == title[col],
                                  "FES AT/286 POST banner missing from VGA memory");
                    }
                }
                if (top.isa_port == 0x61) {
                    Trace(top.port_write ? "port61_write" : "port61_read", top.port_data);
                    ++(top.port_write ? port_writes : port_reads);
                }
                if (top.port_write && top.isa_port == 0x42) Trace("pit42_write", top.port_data);
                if (top.port_write && top.isa_port == 0x43) Trace("pit43_write", top.port_data);
                if (!top.port_write && top.isa_port == 0x60) ++keyboard_reads;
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
        top.disk_rvalid = accessing && !writing;
        if (accessing) DiskBeat(beat, writing, data);
        ++cycles;
        if (tick) {
            ++ticks;
            if (game && launch) {
                keys.Poll(ticks - launch);
                if ((ticks - launch) % 12'000 == 0 && !keys.Valid()) {
                    run.Poll([&](uint16_t key) {
                        keys.QueueUsage(key);
                        return true;
                    });
                }
            }
        }
    }

    void Report() {
        std::cout << "\nPC286 AT: tick=" << ticks << " launched+" << (launch ? ticks - launch : 0)
                  << " PC=" << std::hex << top.cs << ':' << top.ip << " mode=" << unsigned(ram[0x449])
                  << std::dec << " disk beats=" << disk_beats << " stores=" << disk_writes
                  << " keyboard=" << keyboard_reads
                  << " HMA writes=" << hma_writes << " XMS writes=" << xms_writes
                  << " VGA=" << vga_beats << " frames=" << frames << " edges=" << edges
                  << " underflows=" << top.scanout_underflows << " drops=" << top.capture_drops << std::endl;
        trace.flush();
        Check(bool(trace), "speaker trace write failed");
    }

public:
    Board(const std::string &dir, const char *image, const char *script, uint64_t budget,
          bool fes_bios, bool screen_bios)
        : game(script != nullptr), fes_bios(fes_bios), screen_bios(screen_bios) {
        Load(image, disk.data(), disk.size());
        Load(dir + "/bios.bin", ram.data() + 0xf0000, 0x10000);
        Load(dir + "/vgabios.bin", ram.data() + 0xc0000, 0x8000);
        if (game) {
            if (const char *name = std::getenv("PC286_AT_PROGRAM"); name && *name) program = name;
            Check(program == "game.exe" || program == "ultima6.exe", "expected game.exe or ultima6.exe");
            keys.ReadScript(script, budget);
            run.Open("PC286_AT_INBOX", "PC286_AT_SAVE");
        }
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
            if (screen_bios && stage == 0 && cycles % 2048 == 0 && VgaDosPrompt()) DosPrompt();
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
                Check(top.disk_idle && !disk_service && between_sectors && disk_writes == 128 && write_words == 512,
                      "expected a complete two-sector BIOS write");
                Check(hma_writes == 6 && xms_writes == 2, "wrong HMA or XMS write count");
                Check(vga_beats > 32000 && keyboard_reads == 42 && keys.Finished() &&
                      !top.capture_drops && !top.scanout_underflows, "incomplete VGA or keyboard traffic");
                Check(edges > 4 && !top.speaker && port_reads == 2 && port_writes == 2,
                      "expected two speaker gate updates and PIT2 output");
                std::cout << "PC286 AT VGA PASS: ATA write/readback, HMA, INT 15h move, mode 13h pixels, odd word, PIT2, F4, Right and modifier keys\n";
                break;
            } else if (run.Stopping() && !disk_service && top.disk_idle) {
                Report();
                Check(keys.Finished(), "stop with pending keyboard script");
                Check(disk_writes % 64 == 0 && write_words == 4 * disk_writes, "unfinished ATA store");
                if (frames && ram[0x449] == 0x13) Frame(false);
                if (run.Saving() && disk_writes) {
                    run.Export(disk);
                    std::cout << "PC286 AT saved a new image after " << disk_writes / 64 << " sectors\n";
                }
                std::cout << "PC286 AT stopped by operator\n";
                break;
            } else if (ticks - launch >= budget) {
                Report();
                Check(game, "ATVGA did not report success before timeout");
                Check(!run.Saving() && !run.Stopping(), "timeout before an orderly stop and disk export");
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
        const bool fes_bios = argc == 4 && std::string_view(argv[3]) == "--fes-bios";
        const bool screen_bios = fes_bios ||
            (argc == 4 && std::string_view(argv[3]) == "--board-bios");
        Check(argc == 3 || argc == 5 || screen_bios,
              "usage: Vnative_board build-directory disk [--fes-bios | --board-bios | clocks key-script]");
        uint64_t budget = 32'000'000;
        if (argc == 5) {
            const char *end = argv[3] + std::strlen(argv[3]);
            auto parsed = std::from_chars(argv[3], end, budget);
            Check(parsed.ec == std::errc{} && parsed.ptr == end && budget, "invalid game clock budget");
        }
        Board board(argv[1], argv[2], argc == 5 ? argv[4] : nullptr, budget, fes_bios, screen_bios);
        board.Run(budget);
        return 0;
    } catch (const std::exception &error) {
        std::cerr << "PC286 AT: " << error.what() << '\n';
        return 1;
    }
}
