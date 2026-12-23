// SPDX-License-Identifier: MIT
// Host-side test of the native DE10 system with the FES DDR port models.
#include "Vpc286_system_tb.h"
#include "at_keys.h"
#include "private_run.h"
#include "pc386_ddr_model.h"

#include <algorithm>
#include <charconv>
#include <cinttypes>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <stdexcept>
#include <string>

namespace {
constexpr uint32_t IMAGE = 0x08000000;
enum : uint8_t {
    EXECUTION = 2, KEY_EVENT = 33, DISK_INFO = 16, DISK_CONTROL = 17, DISK_COMMIT = 22,
    DISK_DIRTY = 23
};
enum : uint16_t { PREPARE = 0, COMMIT = 1, READY = 3, VERIFYING = 4, FREEZE = 3, SAVED = 5 };

void require(bool ok, const char *why) {
    if (!ok) throw std::runtime_error(why);
}

struct Port0Signals {
    IData &ddr_address;
    CData &ddr_burstcount, &ddr_read, &ddr_write;
    VlWide<4> &ddr_writedata;
    SData &ddr_byteenable;
    CData &ddr_waitrequest;
    VlWide<4> &ddr_readdata;
    CData &ddr_readdatavalid;
};

// The window as pc386::Port0 reads and writes it: every offset is memory.
struct Port0Memory {
    pc386::Window &window;
    uint8_t *at(uint32_t offset, bool) { return window.at(offset); }
};

pc386::PortSignals port1(Vpc286_system_tb &top) {
    return {&top.p1_address, &top.p1_burstcount, &top.p1_read, &top.p1_write, &top.p1_writedata,
            &top.p1_byteenable, &top.p1_waitrequest, &top.p1_readdata, &top.p1_readdatavalid};
}
pc386::PortSignals port2(Vpc286_system_tb &top) {
    return {&top.p2_address, &top.p2_burstcount, &top.p2_read, &top.p2_write, &top.p2_writedata,
            &top.p2_byteenable, &top.p2_waitrequest, &top.p2_readdata, &top.p2_readdatavalid};
}

uint32_t crc32(const uint8_t *bytes, size_t length) {
    uint32_t c = 0xffffffffu;
    for (size_t n = 0; n < length; ++n) {
        c ^= bytes[n];
        for (int i = 0; i < 8; ++i) c = (c & 1) ? (c >> 1) ^ 0xedb88320u : c >> 1;
    }
    return c ^ 0xffffffffu;
}

class System {
    Vpc286_system_tb top;
    pc386::Window window;
    Port0Memory memory{window};
    Port0Signals p0{top.p0_address, top.p0_burstcount, top.p0_read, top.p0_write, top.p0_writedata,
                    top.p0_byteenable, top.p0_waitrequest, top.p0_readdata, top.p0_readdatavalid};
    pc386::Port0<Port0Memory> ddr0{memory, 0x28600000, "RAM"};
    pc386::Port ddr1{window, 0x28600001, "VGA"};
    pc386::Port ddr2{window, 0x28600002, "display and disk"};
    bool held = true, hold_next = true, toggle = false, audio = false;
    uint64_t cycles = 0, next_key = 0, ticks = 0;
    unsigned pixel = 0, stage = 0;
    bool guest = false;
    unsigned resets = 0, fdc_bytes = 0, ata_commands = 0, key_bytes = 0;
    uint64_t protected_ticks = 0;
    unsigned bright_pixels = 0;
    AtKeys keys;
    bool prompt() {
        for (unsigned row = 0; row < 25; ++row) {
            std::string text;
            for (unsigned col = 0; col < 4; ++col)
                text += char(pc386::vram_byte(window, 2 * (row * 80 + col), 0));
            if (text == "C:\\>") return true;
        }
        return false;
    }

    void clock() {
        top.p0_reset = top.p1_reset = top.p2_reset = held;
        if (held) {
            ddr0.hold(p0);
            ddr1.hold(port1(top));
            ddr2.hold(port2(top));
        } else {
            ddr0.drive(p0, cycles);
            ddr1.drive(port1(top), cycles);
            ddr2.drive(port2(top), cycles);
        }
        top.clk = 1;
        top.eval();
        held = hold_next;
        hold_next = top.ddr_hold;
        top.clk = 0;
        top.eval();
        // 74.25 MHz pixels and 100 MHz fabric.
        pixel += 297;
        while (pixel >= 200) {
            top.pixel_clk = !top.pixel_clk;
            top.eval();
            if (top.pixel_clk && stage == 4 && (top.video & (1u << 24)) &&
                (top.video & 0x00f0f0f0) == 0x00f0f0f0) ++bright_pixels;
            pixel -= 200;
        }
        if (guest && top.cpu_tick) {
            ++ticks;
            protected_ticks += top.pm;
            if (top.shutting_down) ++resets;
        }
        if (guest && top.isa_access) {
            if (top.isa_port == 0x60 && !top.isa_write) ++key_bytes;
            if (top.isa_port == 0x3f5) ++fdc_bytes;
            if (top.isa_port == 0x1f7 && top.isa_write && top.pm) ++ata_commands;
        }
        if (top.unsupported) {
            std::fprintf(stderr, "Stopped %04x:%04x PE=%u at %" PRIu64 "\n", top.cs, top.ip, top.pm, ticks);
            throw std::runtime_error("unsupported opcode");
        }
        if (++cycles % 25000000 == 0) {
            std::printf("PC286 system clock=%" PRIu64 " stage=%u CS:IP=%04x:%04x frames=%u\n",
                        cycles, stage, top.cs, top.ip, top.frames);
            if (guest)
                std::printf("ticks=%" PRIu64 " protected=%" PRIu64 " resets=%u mode=%ux%u "
                            "keyboard_reads=%u floppy_bytes=%u protected_ata_commands=%u\n",
                            ticks, protected_ticks, resets, top.width, top.height,
                            key_bytes, fdc_bytes, ata_commands);
            std::fflush(stdout);
        }
        if (!guest || !ticks) require(cycles < 800000000, "system timeout");
        if (guest) return;
        if (!top.exec_reset && top.sample) audio = true;
        if (!stage && (cycles & 65535) == 0 && prompt()) {
            std::puts("PC286 FreeDOS prompt visible in VGA text memory");
            keys.Queue("atvga\r");
            stage = 1;
        }
        if (!top.debug_valid) return;
        uint8_t c = top.debug_byte;
        if (stage == 1 && c == 0xa4) {
            keys.QueueVideoShortcuts();
            stage = 2;
        } else if (stage == 2 && c == 0xa6) {
            keys.QueueAltHandoff();
            stage = 3;
        } else if (stage == 3 && c == 0xa5) stage = 4;
        require(c != 0xee, "ATVGA reported failure");
    }

    uint16_t exchange(uint8_t opcode, uint8_t index, uint16_t data) {
        uint32_t request = uint32_t(opcode) << 24 | uint32_t(index) << 16 | data;
        top.gpo = uint32_t(toggle) << 31 | request;
        for (int i = 0; i < 4; ++i) clock();
        toggle = !toggle;
        top.gpo = uint32_t(toggle) << 31 | request;
        for (int i = 0; i < 100000; ++i) {
            clock();
            require((top.gpi >> 24) == 0xf5, "GP signature");
            if (bool((top.gpi >> 23) & 1) == toggle) {
                if ((top.gpi >> 22) & 1)
                    throw std::runtime_error("GP error " + std::to_string(top.gpi & 0xffff) +
                                             " on opcode " + std::to_string(opcode));
                return uint16_t(top.gpi);
            }
        }
        throw std::runtime_error("GP timeout");
    }

    void disk(const char *file) {
        constexpr uint32_t sectors = 260 * 16 * 63;
        std::vector<uint8_t> bytes(sectors * 512);
        std::ifstream image(file, std::ios::binary);
        image.read(reinterpret_cast<char *>(bytes.data()), bytes.size());
        require(image && image.peek() == EOF, "expected a 260/16/63 disk image");
        exchange(DISK_CONTROL, 0, PREPARE);
        constexpr size_t chunk = 1 << 20;
        for (size_t i = 0; i < bytes.size(); i += chunk)
            std::copy_n(bytes.data() + i, std::min(chunk, bytes.size() - i), window.at(IMAGE + i));
        uint32_t crc = crc32(bytes.data(), bytes.size());
        const uint16_t words[] = {uint16_t(sectors), uint16_t(sectors >> 16), 260, 16, 63,
                                  uint16_t(crc), uint16_t(crc >> 16), 0};
        for (unsigned i = 0; i < 8; ++i) exchange(DISK_COMMIT, i, words[i]);
        exchange(DISK_CONTROL, 0, COMMIT);
        uint16_t state;
        do {
            for (int i = 0; i < 4096; ++i) clock();
            state = exchange(DISK_INFO, 5, 0);
        } while (state == VERIFYING);
        require(state == READY && top.exec_reset, "ATA verification");
        std::printf("PC286 system CRC verified at clock %" PRIu64 "\n", cycles);
        std::fflush(stdout);
    }

    void capture(const std::string &name) {
        require(top.buffer_index < 3 && top.width && top.width <= 800 &&
                top.height && top.height <= 640, "invalid VGA dimensions");
        std::ofstream out(name, std::ios::binary);
        out << "P6\n" << top.width << " " << top.height << "\n255\n";
        const auto base = pc386::CAPTURE_OFFSET + top.buffer_index * pc386::CAPTURE_BYTES;
        for (unsigned y = 0; y < top.height; ++y)
            for (unsigned x = 0; x < top.width; ++x) {
                uint32_t rgb;
                std::memcpy(&rgb, window.at(base + y * pc386::CAPTURE_STRIDE + 4 * x), 4);
                const char pixels[] = {char(rgb >> 16), char(rgb >> 8), char(rgb)};
                out.write(pixels, 3);
            }
        out.close();
        require(bool(out), "capture failed");
    }

    void send_key() {
        if (keys.Valid() && cycles >= next_key) {
            if (exchange(KEY_EVENT, keys.Code(), keys.Press()) & 0x8000) keys.Accepted();
            // OS/2 disables the keyboard while handling a scan code. Space
            // private guest events by 18 ms at 100 MHz to allow re-enable.
            next_key = cycles + (guest ? 1'800'000 : 200'000);
        }
    }

    // Private runs use the same mailbox and DDR model as the assertion-based
    // test. No host disk writes. Keep captures separate from the input image.
    void observe(const std::string &dir, uint64_t budget) {
        PrivateRun input;
        input.Open("PC286_AT_INBOX", "PC286_AT_SAVE");
        require(!input.Saving(), "system captures do not export disks");
        require(std::filesystem::create_directory(dir), "capture directory already exists");
        std::ofstream owner(dir + "/OWNER");
        owner << "owner: pc286_system_tb / FES PC286\n"
              << "purpose: private VGA frame captures\n"
              << "when: guest inspection complete\n";
        owner.close();
        require(bool(owner), "cannot mark capture directory");
        uint64_t next = 10000000;
        const uint64_t start = cycles;
        while (ticks < budget && !input.Stopping()) {
            require((cycles - start) / 10 <= budget, "guest clock stopped");
            clock();
            if ((cycles & 65535) == 0 && !keys.Valid())
                input.Poll([&](uint16_t usage) {
                    keys.QueueUsage(usage);
                    return true;
                });
            send_key();
            if (ticks >= next) {
                if (top.frames) capture(dir + "/" + std::to_string(next) + ".ppm");
                next += 10000000;
            }
        }
        require(keys.Finished() && protected_ticks && top.frames, "incomplete guest run");
        capture(dir + "/final.ppm");
        std::puts("PC286 diagnostic ended. Inspect captured frames for guest progress.");
    }

public:
    void run(const char *file, const char *dir, uint64_t budget) {
        guest = dir != nullptr;
        top.gpo = top.clk = top.pixel_clk = top.pixel_locked = 0;
        for (unsigned i = 0; i < 4; ++i) top.build_id[i] = 0x12345670 + i;
        for (int i = 0; i < 32; ++i) clock();
        top.pixel_locked = 1;
        require(exchange(1, 6, 0) == 1 && exchange(1, 7, 0) == 0x3009 &&
                exchange(1, 16, 0) == 0x0101, "wrong computer ABI or capabilities");
        for (unsigned i = 0; i < 4; ++i)
            require(exchange(1, 8 + 2*i, 0) == 0x3412 &&
                    exchange(1, 9 + 2*i, 0) == 0x7356 - 256*i, "build ID mismatch");
        disk(file);
        for (unsigned off : {0x4000000, 0x43fffff, 0x800000, 0x9fffff}) *window.at(off) = 0xbd;
        exchange(EXECUTION, 0, 1);
        for (int i = 0; i < 1000000; ++i) clock();
        for (unsigned off : {0x43fffff, 0x9fffff})
            require(window.byte(off) == 0, "guest memory retained across launch");
        if (guest) {
            observe(dir, budget);
            return;
        }
        while (stage != 4 || !keys.Finished()) {
            clock();
            send_key();
        }
        // ATVGA leaves a white mode 13h field with five coloured pixels.
        // Allow capture and presentation to publish it, then require a
        // full frame of active pixels from the actual display plane.
        unsigned frames = top.frames;
        while (top.frames - frames < 4) clock();
        bright_pixels = 0;
        for (int i = 0; i < 1666667; ++i) clock();
        std::printf("PC286 system bright active pixels %u\n", bright_pixels);
        require(bright_pixels > 650000 && bright_pixels <= 960 * 720 + 1, "missing 960x720 picture");
        require(audio, "no speaker PCM");
        exchange(DISK_CONTROL, 0, FREEZE);
        require(exchange(DISK_DIRTY, 0, 0) == 1, "ATA dirty map");
        for (unsigned i = 0; i < 512; ++i) {
            unsigned off = IMAGE + 61 * 512 + 2 * i;
            unsigned word = window.byte(off) | (unsigned(window.byte(off + 1)) << 8);
            require(word == 0xa500 + i, "ATA sector data");
        }
        exchange(DISK_CONTROL, 0, SAVED);
        require(exchange(DISK_DIRTY, 0, 0) == 0, "dirty map after save");
        exchange(EXECUTION, 0, 0);
        for (int i = 0; i < 5000; ++i) clock();
        require(top.exec_reset && held && !top.sample, "DDR or audio still running after hold");
        std::puts("PC286 DE10 system simulation PASS: FreeDOS, keyboard, video, audio, disk and hold");
    }
};
} // namespace

int main(int argc, char **argv) {
    try {
        require(argc == 2 || argc == 4, "expected disk [capture-directory ticks]");
        uint64_t budget = 0;
        if (argc == 4) {
            const char *end = argv[3] + std::strlen(argv[3]);
            auto parsed = std::from_chars(argv[3], end, budget);
            require(parsed.ec == std::errc{} && parsed.ptr == end && budget, "invalid CPU tick budget");
        }
        System system;
        system.run(argv[1], argc == 4 ? argv[2] : nullptr, budget);
        return 0;
    } catch (const std::exception &error) {
        std::fprintf(stderr, "PC286 system FAIL: %s\n", error.what());
        return 1;
    }
}
