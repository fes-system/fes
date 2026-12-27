// SPDX-License-Identifier: MIT
#include "Vc64_gcr_write.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <vector>

using Bytes = std::vector<uint8_t>;
void require(bool ok, const char* message) {
    if (!ok) throw std::runtime_error(message);
}

// Encode independently of the RTL and the drive firmware.
Bytes field(const Bytes& data, bool wrong_checksum = false) {
    const unsigned gcr[] = {10,11,18,19,14,15,22,23,9,25,26,27,13,29,30,21};
    Bytes plain{7}, wire(5, 0xff);
    uint8_t checksum = wrong_checksum;
    for (auto byte : data) {
        plain.push_back(byte);
        checksum ^= byte;
    }
    plain.insert(plain.end(), {checksum, 0, 0});
    unsigned bits = 0, count = 0;
    for (auto byte : plain) {
        bits = bits << 10 | gcr[byte >> 4] << 5 | gcr[byte & 15];
        count += 10;
        while (count >= 8) {
            count -= 8;
            wire.push_back(bits >> count);
        }
    }
    wire.push_back(0x55);
    return wire;
}

struct Bench {
    Vc64_gcr_write dut;
    Bytes data;
    unsigned clocks = 0;
    explicit Bench(unsigned density) {
        dut.reset = dut.ref_ce = dut.reading = dut.mounted = dut.motor = 1;
        dut.cache_ready = dut.ready_enable = 1;
        dut.frozen = dut.accepted = 0;
        dut.write_block = 682;
        dut.pa_ddr = 255;
        dut.track_zone = dut.density = density;
        for (unsigned i = 0; i < 256; ++i) data.push_back(i * 83 + density);
        tick();
        dut.reset = 0;
    }
    void tick() {
        dut.clk = 0; dut.eval();
        dut.clk = 1; dut.eval();
        ++clocks;
    }
    void splice(Bytes wire, bool freeze = false, bool step = false) {
        dut.reading = 0;
        for (unsigned i = 0; i < wire.size(); ++i) {
            dut.pa = wire[i];
            unsigned start = clocks;
            do {
                tick();
                require(!dut.request && !dut.changed, "unvalidated byte escaped");
                require(clocks - start <= 512, "no SO edge");
            } while (dut.ready_n);
            require(clocks == (512 - 32 * dut.density) * (i+1) + 1, "wrong density rate");
            if (i == 9) {
                if (freeze) dut.frozen = 1;
                if (step) dut.cache_ready = 0;
            }
            // The head has moved on by the time the data is written.
            dut.write_block = 1023;
            do { tick(); } while (!dut.ready_n);
        }
        dut.reading = 1;
        tick();
    }
    void expect(bool valid) {
        unsigned count = 0, changes = 0;
        for (unsigned n = 0; n < 4096; ++n) {
            // Alternating SDRAM wait states, including reset during a store.
            dut.accepted = n % 7 == 4;
            dut.reset = n > 20 && n < 100;
            dut.eval();
            if (dut.request) {
                require(dut.busy && dut.flushing && !dut.writable, "unprotected commit");
                require(valid && count < data.size(), "unexpected commit");
                require(dut.address == 682 * 256 + count, "wrong block or byte");
                require(dut.data == data[count], "corrupt data");
                count += dut.accepted;
            }
            if (dut.changed) {
                require(count == 256 && dut.request && dut.accepted, "early dirty signal");
                ++changes;
            }
            tick();
        }
        require(!dut.busy && !dut.flushing && changes == unsigned(valid), "commit did not drain");
        require(count == (valid ? 256 : 0), "partial sector");
    }
};

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    for (unsigned zone = 0; zone < 4; ++zone) {
        Bench b(zone);
        b.splice(field(b.data), zone == 1);
        b.expect(true);
    }
    for (unsigned test = 0; test < 11; ++test) {
        Bench b(3);
        auto bytes = field(b.data, test == 0);
        switch (test) {
            case 1: bytes[51] = 0; break; // illegal GCR
            case 2: bytes.resize(329); break;
            case 3: b.dut.frozen = 1; break;
            case 4: b.dut.mounted = 0; break;
            case 5: b.dut.write_block = 683; break;
            case 6: b.dut.track_zone = 0; break;
            case 7: b.dut.pa_ddr = 127; break;
            case 8: bytes[329] ^= 1; break; // bad padding
            case 9: bytes.erase(bytes.begin(), bytes.begin()+4); break;
        }
        b.splice(bytes, false, test == 10);
        b.expect(false);
    }
    std::puts("PASS 1541 write timing, GCR, protection, atomic commit and interrupted fields");
}
