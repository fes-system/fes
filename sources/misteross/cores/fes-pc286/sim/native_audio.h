// SPDX-License-Identifier: MIT
#pragma once

#include "Vnative_at_audio.h"

#include <fstream>
#include <stdexcept>

class NativeAudio {
public:
    static bool IsPort(unsigned addr) {
        return (addr >= 0x40 && addr <= 0x43) || addr == 0x60 || addr == 0x61 || addr == 0x64 ||
               (addr & ~1u) == 0x20 || (addr & ~1u) == 0xa0;
    }

    void StartAck() {
        if (!active || pending || top.inta_strobe) throw std::runtime_error("invalid 286 INTA request");
        top.inta_strobe = 1;
    }
    void EndAck(bool vector) {
        if (!top.inta_strobe) throw std::runtime_error("286 INTA completion without request");
        if (vector) {
            ++interrupts;
            last_vector = Vector();
            if (last_vector == 0x0f) ++spurious;
        }
        top.inta_strobe = 0;
    }
    bool Intr() const { return active && top.intr; }
    bool A20Enabled() const { return !active || top.a20; }
    uint8_t Vector() const { return top.vector_data; }

    void Start(bool write, unsigned address, unsigned lanes, unsigned data, unsigned tick) {
        if (pending) throw std::runtime_error("overlapping 286 PIT/speaker request");
        if (!active) {
            top.reset = 1;
            for (unsigned i = 0; i < 4; ++i) Clock(tick);
            top.reset = 0;
            active = true;
            fabric_phase = (uint64_t(tick) * 25) % 3;
            fabric_cycles = uint64_t(tick) * 25 / 3;
        }
        pending = true;
        issued = done = false;
        high_lane = lanes == 2;
        top.io_port = address;
        top.io_size = lanes == 3 ? 1 : 0;
        top.io_wdata = high_lane ? data >> 8 : data;
        top.io_write = write;
        ++requests;
    }

    void AdvanceGuestClock(unsigned tick) {
        if (!active) return;
        fabric_phase += 25;
        while (fabric_phase >= 3) {
            fabric_phase -= 3;
            Clock(tick);
        }
    }

    bool Ready() const { return done; }
    uint16_t Take() {
        if (!pending || !done) throw std::runtime_error("early 286 PIT/speaker completion");
        pending = done = false;
        return response;
    }

    void StartTrace(const char *path) {
        trace.open(path);
        if (!trace) throw std::runtime_error("cannot open 286 speaker trace");
        trace << "guest_tick,fabric_clock,event,value\n";
        FlushTrace();
    }

    void FlushTrace() {
        if (!trace.is_open()) return;
        trace.flush();
        if (!trace) throw std::runtime_error("cannot save 286 speaker trace");
    }

    uint64_t requests = 0, port_reads = 0, port_writes = 0, speaker_edges = 0, interrupts = 0;
    unsigned pit_count_writes = 0, pit_control_writes = 0;
    unsigned last_vector = 0;
    uint64_t spurious = 0;

private:
    void Record(unsigned tick, uint64_t fabric_clock, const char *event, unsigned value) {
        if (trace.is_open()) trace << tick << ',' << fabric_clock << ',' << event << ',' << value << '\n';
    }

    void Clock(unsigned tick) {
        top.io_valid = pending && !issued && !top.io_busy;
        top.eval();
        if (!top.reset) {
            // Timestamp bus accesses at the edge that samples them, alongside
            // any speaker transition caused by that same edge.
            if (top.access_port_b) {
                Record(tick, fabric_cycles + 1, top.write_port_b ? "port61_write" : "port61_read", top.port_b_data);
                ++(top.write_port_b ? port_writes : port_reads);
            } else if (top.write_pit_count) {
                Record(tick, fabric_cycles + 1, "pit42_write", top.pit_wdata);
                ++pit_count_writes;
            } else if (top.write_pit_control) {
                Record(tick, fabric_cycles + 1, "pit43_write", top.pit_wdata);
                ++pit_control_writes;
            }
        }
        issued |= top.io_valid;
        const auto speaker_before = top.speaker;
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++fabric_cycles;
        if (!top.reset && top.speaker != speaker_before) {
            Record(tick, fabric_cycles, "speaker", top.speaker);
            ++speaker_edges;
        }
        if (pending && top.io_done) {
            response = uint16_t(top.io_rdata << (high_lane ? 8 : 0));
            done = true;
        }
    }

    Vnative_at_audio top;
    unsigned fabric_phase = 0;
    uint64_t fabric_cycles = 0;
    bool active = false, pending = false, issued = false, done = false, high_lane = false;
    uint16_t response = 0;
    std::ofstream trace;
};
