// SPDX-License-Identifier: MIT
#pragma once

#include "Vvga_replay_top.h"
#include "pc386_ddr_model.h"

#include <fstream>
#include <stdexcept>
#include <string>

// Host-simulation bridge from the 286's two byte lanes to the existing PC
// VGA MMIO/I/O and Avalon port models. A request can stretch the CPU's Tc.
class NativeVga {
public:
    static bool IsPort(unsigned addr) { return addr >= 0x3b0 && addr <= 0x3df; }
    static bool IsMemory(unsigned addr) { return addr >= 0xa0000 && addr < 0xc0000; }

    void Start(bool memory, bool write, unsigned address, unsigned lanes, unsigned data) {
        if (pending) throw std::runtime_error("overlapping 286 VGA request");
        if (!active) {
            top.reset = 1;
            for (unsigned i = 0; i < 4; ++i) Clock();
            top.reset = 0;
            active = true;
        }
        pending = true;
        accessing_memory = memory;
        writing = write;
        issued = false;
        done = false;
        high_lane = !memory && lanes == 2;
        dword_shift = address & 2 ? 16 : 0;
        if (memory) {
            ++memory_requests;
            top.mem_address = (address - 0xa0000) / 4;
            top.mem_byteenable = lanes << (dword_shift / 8);
            top.mem_wdata = uint32_t(data) << dword_shift;
            top.mem_write = write;
        } else {
            ++port_requests;
            last_port = address;
            top.io_port = address;
            top.io_size = lanes == 3 ? 1 : 0;
            top.io_wdata = high_lane ? data >> 8 : data;
            top.io_write = write;
        }
    }

    void AdvanceGuestClock() {
        if (!active) return;
        // Separate 100 MHz VGA fabric and nominal 12 MHz guest clocks.
        fabric_phase += 25;
        while (fabric_phase >= 3) {
            fabric_phase -= 3;
            Clock();
        }
    }

    bool Ready() const { return done; }
    uint16_t Take() {
        if (!pending || !done) throw std::runtime_error("early 286 VGA completion");
        pending = done = false;
        return response;
    }

    unsigned FrameCount() const { return top.frame_count; }
    bool CapturedFrame() const { return top.frame_count && top.frame_width >= 320 && top.frame_height >= 200; }
    uint64_t port_requests = 0, memory_requests = 0;
    std::array<uint64_t,2> retrace_reads{};
    unsigned last_port = 0;

    void Capture(const std::string &path) {
        if (!CapturedFrame()) return;
        std::ofstream out(path, std::ios::binary);
        out << "P6\n" << top.frame_width << ' ' << top.frame_height << "\n255\n";
        const uint32_t base = pc386::CAPTURE_OFFSET + top.frame_buffer * pc386::CAPTURE_BYTES;
        for (unsigned y = 0; y < top.frame_height; ++y)
            for (unsigned x = 0; x < top.frame_width; ++x) {
                uint32_t rgb;
                std::memcpy(&rgb, window.at(base + y * pc386::CAPTURE_STRIDE + 4 * x), 4);
                const char pixels[] = {char(rgb >> 16), char(rgb >> 8), char(rgb)};
                out.write(pixels, 3);
            }
        if (!out) throw std::runtime_error("cannot save 286 VGA frame");
    }

private:
    void Clock() {
        pc386::PortSignals one{&top.p1_address, &top.p1_burstcount, &top.p1_read, &top.p1_write,
                               &top.p1_writedata, &top.p1_byteenable, &top.p1_waitrequest,
                               &top.p1_readdata, &top.p1_readdatavalid};
        pc386::PortSignals two{&top.p2_address, &top.p2_burstcount, &p2_read, &top.p2_write,
                               &top.p2_writedata, &p2_byteenable, &top.p2_waitrequest,
                               &p2_readdata, &p2_readdatavalid};
        top.io_valid = pending && !issued && !accessing_memory && !top.io_busy;
        top.mem_valid = pending && !issued && accessing_memory;
        top.eval();
        const bool memory_accepted = top.mem_valid && top.mem_ready;
        const bool io_accepted = top.io_valid;
        ddr1.drive(one, cycles);
        ddr2.drive(two, cycles);
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++cycles;
        issued |= memory_accepted || io_accepted;
        if (!pending || done) return;
        if (accessing_memory) {
            if ((writing && memory_accepted) || (!writing && top.mem_rvalid)) {
                response = uint16_t(top.mem_rdata >> dword_shift);
                done = true;
            }
        } else if (top.io_done) {
            response = uint16_t(top.io_rdata << (high_lane ? 8 : 0));
            if (!writing && (last_port == 0x3ba || last_port == 0x3da))
                ++retrace_reads[(top.io_rdata >> 3) & 1];
            done = true;
        }
    }

    Vvga_replay_top top;
    pc386::Window window;
    pc386::Port ddr1{window, 0x28600001, "286 VGA VRAM"};
    pc386::Port ddr2{window, 0x28600002, "286 VGA capture"};
    uint8_t p2_read = 0, p2_byteenable = 0xff, p2_readdatavalid = 0;
    uint64_t p2_readdata = 0, cycles = 0;
    unsigned fabric_phase = 0, dword_shift = 0;
    bool active = false, pending = false, issued = false, done = false;
    bool accessing_memory = false, writing = false, high_lane = false;
    uint16_t response = 0;
};
