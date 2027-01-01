// Pin-level driver and a deliberately hostile, finite-latency memory sink.
#pragma once
#include "axi.hpp"
#include <fstream>
#include <functional>
#include <sstream>

inline std::string hexword(uint32_t value) {
    std::ostringstream s;
    s << "0x" << std::hex << value;
    return s.str();
}

struct Bench {
    Vfes_sst1_tb dut;
    Axi ram;
    size_t accepted = 0, issued = 0, early_setup = 0;
    uint64_t cycles = 0, last_check = 0, window_start = 0;
    unsigned triangles = 0, fills = 0, uploads = 0;
    std::function<void()> before_swap;
    unsigned swaps = 0;
    unsigned z_ahead = 0, z_early = 0;
    unsigned high_water = 0, host_stalls = 0;
    uint32_t rng = 0x6353a0c1;
    bool offering = false;

    explicit Bench(bool fifo_only = false, unsigned rom_length = 0) {
        dut.fifo_only = fifo_only;
        dut.rom_length = rom_length;
        reset();
    }

    void reset() {
        dut.reset = 1;
        dut.host_valid = 1;
        dut.host_addr = dut.host_data = 0;
        dut.vblank = 0;
        ram.reset();
        dut.memory_ready = dut.sink_ready = 1;
        ram.drive(dut, cycles, true, 7);
        dut.clk = 0;
        dut.eval();
        check(!dut.mem_valid && !dut.host_ready && !dut.awvalid && !dut.wvalid && !dut.arvalid &&
              !dut.rom_valid && !dut.rom_done,
              "transaction escaped during reset");
        dut.clk = 1;
        dut.eval();
        check(!dut.host_ready && !dut.occupancy && !dut.mem_valid && !dut.fault &&
              dut.status == 0x0ffff07f, "bad reset state");
        dut.reset = 0;
        cycles = 0;
        last_check = window_start = 0;
        accepted = issued = early_setup = 0;
        offering = false;
    }

    bool busy() const { return (dut.status & 0x200) || dut.occupancy; }
    unsigned front() const { return (dut.status >> 10) & 3; }
    unsigned pending() const { return (dut.status >> 28) & 7; }

    // The host keeps the current transaction stable until accepted. Check
    // the dequeue against the source stream, independently of memory data.
    void tick(const Stream& stream, bool blank, bool ready, bool sink, unsigned latency,
              bool offer = true) {
        // The large BAR recording spans several billion clocks. Keep the
        // original watchdog on every verified segment, with no reset of
        // the card state, pointers, memory, or random backpressure.
        if (++cycles - last_check > 100'000'000 || cycles - window_start > 1'500'000'000 ||
            cycles > 15'000'000'000ull) throw std::runtime_error("replay timeout");
        dut.clk = 0;
        dut.host_valid = !dut.rom_length && accepted < stream.size() && (offering || offer);
        if (dut.host_valid) {
            dut.host_addr = stream[accepted].addr;
            dut.host_halves = stream[accepted].halves;
            dut.host_data = stream[accepted].data;
        }
        dut.vblank = blank;
        ram.drive(dut, cycles, ready, latency ? (rng >> 8) : 7);
        dut.sink_ready = sink;
        dut.eval();

        z_ahead += dut.z_ahead;
        z_early += dut.z_early;
        if (dut.occupancy != accepted - issued || dut.occupancy > 64)
            throw std::runtime_error("wrong queue occupancy");
        high_water = std::max<unsigned>(high_water, dut.occupancy);
        if (!dut.fifo_only && ((dut.status & 63) != std::min(63u, 64u - dut.occupancy) ||
                               bool(dut.status & 64) == blank))
            throw std::runtime_error("bad FIFO or vertical retrace status");
        if (dut.issued) {
            if (issued >= accepted || dut.issued_addr != stream[issued].addr ||
                dut.issued_halves != stream[issued].halves || dut.issued_data != stream[issued].data)
                throw std::runtime_error("out of order or corrupt write " + std::to_string(issued));
            if (!dut.fifo_only) {
                uint32_t a = dut.issued_addr, chips = (a >> 10) & 15;
                if (a >> 21 == 4) ++uploads;
                else if (!ram.idle() || dut.mem_valid) {
                    const unsigned reg = a & 1023;
                    check(dut.parameters_free && dut.memory_ready && !dut.mem_fault &&
                          a < 0x400000 && !(a & 3) &&
                          ((reg >= 8 && reg < 0x80) || (reg >= 0x88 && reg < 0x100)),
                          "issued before memory drain");
                    ++early_setup;
                }
                // Long stretches of CPU video writes precede the first swap.
                // Check the completed prefix without injecting any commands.
                if ((a >> 22) == 1 && before_swap && issued && !(issued & ((1u << 20) - 1))) {
                    check(ram.idle() && !dut.mem_valid, "LFB checkpoint before drain");
                    before_swap();
                    last_check = cycles;
                }
                if (a < 0x400000 && (!chips || (chips & 1))) {
                    if (before_swap && cycles-last_check >= 40'000'000 &&
                        ((a&1023)==0x80 || (a&1023)==0x100)) {
                        check(ram.idle() && !dut.mem_valid,"mid-frame checkpoint before drain");
                        before_swap();
                        last_check = cycles;
                    }
                    triangles += (a & 1023) == 0x80 || (a & 1023) == 0x100;
                    fills += (a & 1023) == 0x124;
                    if ((a & 1023) == 0x128 && before_swap) {
                        before_swap();
                        last_check = cycles;
                        ++swaps;
                        if (stream.size() > 12u*1024*1024 && swaps%8 == 0) window_start=cycles;
                    }
                }
            }
            ++issued;
        }
        if (dut.rom_length) {
            if (dut.rom_valid != (accepted < stream.size() && cycles > 1) ||
                (dut.rom_valid && (dut.rom_addr != stream.at(accepted).addr ||
                                   dut.rom_data != stream.at(accepted).data)))
                throw std::runtime_error("ROM lost or changed write " + std::to_string(accepted));
            if (dut.rom_done && (issued < stream.size() || busy() || !ram.idle()))
                throw std::runtime_error("ROM completed before drain");
        }
        bool valid = dut.rom_length ? dut.rom_valid : dut.host_valid;
        if (valid) {
            if (dut.host_ready) ++accepted;
            else ++host_stalls;
        }
        offering = valid && !dut.host_ready;
        ram.observe(dut, cycles, latency);
        dut.clk = 1;
        dut.eval();
    }

    void run(const Stream& stream, bool stress = true) {
        while (!dut.fault && !dut.mem_fault && (issued < stream.size() || busy() || !ram.idle())) {
            rng = rng * 1664525u + 1013904223u;
            // Occasional long stalls in addition to independent short ones.
            bool ready = !stress || ((rng >> 30) && cycles % 521 >= 35);
            bool sink = !stress || ((rng >> 31) && cycles % 257 >= 91);
            tick(stream, cycles % 8192 < 16, ready, sink, stress ? 1 + ((rng >> 16) & 7) : 0,
                 !stress || (rng & 0x7000));
        }
        if (dut.mem_fault) return;
        if (dut.fault) {
            check(issued && dut.fault_addr == stream[issued-1].addr && !dut.host_ready, "bad fault");
            return;
        }
        check(accepted == stream.size() && issued == accepted && !dut.mem_valid && !pending() &&
              !ram.held && ram.idle(), "early completion");
        if (dut.rom_length) check(dut.rom_done && !dut.rom_valid, "ROM did not finish");
    }

    void require_success(const Stream& stream) const {
        check(!dut.mem_fault, "AXI response error");
        if (!dut.fault) return;
        const auto& w = stream.at(issued-1);
        throw std::runtime_error("unsupported write at record " + std::to_string(w.record) +
                                 ", write " + std::to_string(issued-1) + ", addr=" +
                                 hexword(w.addr) + ", data=" + hexword(w.data));
    }

    void image(const std::string& path, unsigned buffer) const {
        std::ofstream out(path, std::ios::binary);
        out << "P6\n" << width << " " << height << "\n255\n";
        for (unsigned i = 0; i < surface; ++i) {
            auto c = ram.fb[buffer * surface + i];
            unsigned r = c >> 11, g = (c >> 5) & 63, b = c & 31;
            out.put((r << 3) | (r >> 2));
            out.put((g << 2) | (g >> 4));
            out.put((b << 3) | (b >> 2));
        }
        out.close();
        check(out.good(), "could not write image " + path);
    }
};

void replay_bar(const Stream& stream, Bench& b, bool stress);
void verify_pixels(const Stream& stream, const Bench& b);
