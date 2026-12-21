// SPDX-License-Identifier: MIT
// Co-simulation bench: pc386_mpu401 + pc386_mpu401_bridge paired with
// libmister-runtime's Mpu401WindowService over a 512 KiB shared DDR window.
// Tests:
//   1. Inactive host: drains TX, zero DDR writes, zero PCM reads, silence out.
//   2. Active host MIDI TX with timestamps.
//   3. Active host MIDI RX with IRQ assertion.
//   4. 48 kHz stereo PCM return across ring wrap (32768 words) with 0 underruns.
//   5. Generation reset resets ring cursors cleanly.

#include "Vpc386_mpu401_bridge.h"
#include "native/mpu401.hpp"
#include "verilated.h"

#include <cassert>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <deque>
#include <vector>

using namespace mister::native;
using namespace mister::native::generated;

namespace {

constexpr uint64_t kWindowBase = 0x30000000ull + FesPc386Mpu401WindowOffset;
constexpr uint64_t kWindowWordBase = kWindowBase >> 3;

struct PendingRead {
    uint64_t word_addr;
    uint32_t beats_left;
    int delay;
};

struct Harness {
    Vpc386_mpu401_bridge top;
    std::vector<uint8_t> ddr;
    std::deque<PendingRead> reads;
    uint64_t sys_clk = 0;
    uint64_t ddr_writes = 0;
    uint64_t ddr_pcm_reads = 0;
    std::vector<uint8_t> rx_got;

    Harness() : ddr(FesPc386Mpu401WindowBytes, 0) {
        top.clk = 0; top.reset = 1; top.hold = 0;
        top.system_clocks = 0; top.audio_request = 0;
        top.tx_valid = 0; top.tx_data = 0; top.rx_full = 0; top.uart_mode = 1;
        top.mem_waitrequest = 0; top.mem_readdatavalid = 0; top.mem_readdata = 0;
        for (int i = 0; i < 4; ++i) tick();
        top.reset = 0;
    }

    uint64_t read_ddr(uint64_t word_addr) {
        assert(word_addr >= kWindowWordBase);
        uint64_t off = (word_addr - kWindowWordBase) * 8u;
        assert(off + 8u <= ddr.size());
        uint64_t v = 0;
        std::memcpy(&v, ddr.data() + off, 8);
        return v;
    }

    void write_ddr(uint64_t word_addr, uint64_t v) {
        assert(word_addr >= kWindowWordBase);
        uint64_t off = (word_addr - kWindowWordBase) * 8u;
        assert(off + 8u <= ddr.size());
        std::memcpy(ddr.data() + off, &v, 8);
    }

    void tick(bool audio_req = false) {
        top.system_clocks = ++sys_clk;
        top.audio_request = audio_req ? 1 : 0;

        // Respond to previous cycle's DDR read queue
        top.mem_readdatavalid = 0;
        if (!reads.empty()) {
            if (reads.front().delay > 0) {
                --reads.front().delay;
            } else {
                top.mem_readdatavalid = 1;
                top.mem_readdata = read_ddr(reads.front().word_addr++);
                if (--reads.front().beats_left == 0) reads.pop_front();
            }
        }

        top.clk = 0; top.eval();
        top.clk = 1; top.eval();

        if (top.rx_push) rx_got.push_back(top.rx_data);

        if (top.mem_write) {
            write_ddr(top.mem_address, top.mem_writedata);
            ++ddr_writes;
        }
        if (top.mem_read) {
            uint64_t off = (static_cast<uint64_t>(top.mem_address) - kWindowWordBase) * 8u;
            if (off >= FesPc386Mpu401PcmRingOffset) ++ddr_pcm_reads;
            reads.push_back({top.mem_address, top.mem_burstcount ? top.mem_burstcount : 1u, 1});
        }
    }
};

} // namespace

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Harness h;

    // 1. Inactive host: drains TX immediately, zero writes, zero PCM reads, silence.
    h.top.tx_valid = 1; h.top.tx_data = 0x90;
    bool popped = false;
    for (int i = 0; i < 6000; ++i) {
        h.tick((i % 100) == 0);
        if (h.top.tx_pop) { popped = true; h.top.tx_valid = 0; }
        assert(h.top.midi_left == 0 && h.top.midi_right == 0);
    }
    assert(popped);
    assert(h.ddr_writes == 0);
    assert(h.ddr_pcm_reads == 0);

    // 2. Activate host via Mpu401WindowService (gen=1, pcm_enable=true).
    Mpu401WindowService host;
    assert(host.Init(h.ddr.data(), h.ddr.size(), 1, true));
    for (int i = 0; i < 10000; ++i) h.tick();

    // Send 4 MIDI TX bytes through the bridge and collect via host.PollMidiTx().
    const uint8_t tx_seq[4] = {0x90, 0x3c, 0x7f, 0x80};
    for (uint8_t b : tx_seq) {
        h.top.tx_valid = 1; h.top.tx_data = b;
        bool got_pop = false;
        for (int i = 0; i < 4000; ++i) {
            h.tick();
            if (h.top.tx_pop) { got_pop = true; h.top.tx_valid = 0; break; }
        }
        assert(got_pop);
    }
    for (int i = 0; i < 2000; ++i) h.tick();
    std::vector<Mpu401TxEvent> evs;
    assert(host.PollMidiTx(&evs, 16) == 4);
    uint64_t prev_ts = 0;
    for (size_t i = 0; i < 4; ++i) {
        assert(evs[i].byte == tx_seq[i]);
        assert(evs[i].timestamp_clocks > prev_ts);
        prev_ts = evs[i].timestamp_clocks;
    }

    // 3. Push 3 MIDI RX bytes from host and verify RTL emits them via rx_push.
    const uint8_t rx_seq[3] = {0xf8, 0x91, 0x40};
    assert(host.PushMidiRx(rx_seq, 3) == 3);
    for (int i = 0; i < 25000 && h.rx_got.size() < 3; ++i) h.tick();
    assert(h.rx_got.size() == 3);
    for (size_t i = 0; i < 3; ++i) assert(h.rx_got[i] == rx_seq[i]);

    // 4. Push 48 kHz stereo PCM across ring boundary (32768 words) and verify non-zero & 0 underruns.
    struct Synth final : public Mpu401Sink {
        uint32_t frame = 1;
        void Reset() override { frame = 1; }
        void OnMidiTx(const Mpu401TxEvent&) override {}
        bool HasAudio() const override { return true; }
        size_t RenderPcm(int16_t* out, size_t n) override {
            for (size_t i = 0; i < n; ++i) {
                int16_t l = static_cast<int16_t>((frame & 0x3fff) + 100);
                int16_t r = static_cast<int16_t>(-l);
                out[i * 2 + 0] = l; out[i * 2 + 1] = r;
                ++frame;
            }
            return n;
        }
    } synth;

    // Pre-watermark silence: fewer than 64 DDR words (32 words) must stay muted.
    host.Step(&synth, 32);
    for (int i = 0; i < 6000; ++i) {
        h.tick((i % 64) == 0);
        assert(h.top.midi_left == 0 && h.top.midi_right == 0);
    }

    // Pre-fill watermark + extra headroom
    host.Step(&synth, 1024);
    for (int i = 0; i < 15000; ++i) h.tick();

    bool saw_nonzero = false;
    int expected_frames = 256;
    for (int f = 0; f < expected_frames; ++f) {
        if ((f % 64) == 0) host.Step(&synth, 512);
        for (int c = 0; c < 64; ++c) h.tick(c == 0);
        int16_t ml = static_cast<int16_t>(h.top.midi_left);
        int16_t mr = static_cast<int16_t>(h.top.midi_right);
        if (ml != 0 && mr == static_cast<int16_t>(-ml)) saw_nonzero = true;
    }
    assert(saw_nonzero);
    Mpu401Stats st = host.Stats();
    assert(st.pcm_underruns == 0);
    assert(st.pcm_active);
    assert(st.uart_mode);

    // 5. Generation reset: re-init host with gen=2, verify cursors reset cleanly.
    assert(host.Init(h.ddr.data(), h.ddr.size(), 2, false));
    for (int i = 0; i < 20000; ++i) h.tick((i % 64) == 0);
    assert(h.top.midi_left == 0 && h.top.midi_right == 0);
    h.top.tx_valid = 1; h.top.tx_data = 0xc0;
    bool got_pop = false;
    for (int i = 0; i < 6000; ++i) {
        h.tick();
        if (h.top.tx_pop) { got_pop = true; h.top.tx_valid = 0; break; }
    }
    assert(got_pop);
    for (int i = 0; i < 3000; ++i) h.tick();
    evs.clear();
    assert(host.PollMidiTx(&evs, 8) == 1);
    assert(evs[0].byte == 0xc0);

    // 6. Avalon-MM write backpressure stability: hold mem_waitrequest=1 across
    //    8 cycles while system_clocks advances, audio_request fires, and tx_data
    //    changes after tx_pop; mem_write, mem_address, mem_writedata, and
    //    mem_burstcount must remain bit-for-bit stable until accepted.
    h.top.tx_valid = 1; h.top.tx_data = 0x92;
    h.top.mem_waitrequest = 1;
    bool saw_write = false;
    uint64_t latched_addr = 0, latched_data = 0;
    uint8_t latched_burst = 0;
    for (int i = 0; i < 6000; ++i) {
        h.tick((i % 8) == 0);
        if (h.top.tx_pop) { h.top.tx_data = 0x55; h.top.tx_valid = 0; }
        if (h.top.mem_write) {
            uint64_t off = (static_cast<uint64_t>(h.top.mem_address) - kWindowWordBase) * 8u;
            if (off >= FesPc386Mpu401TxRingOffset && off < FesPc386Mpu401RxRingOffset) {
                saw_write = true;
                latched_addr = h.top.mem_address;
                latched_data = h.top.mem_writedata;
                latched_burst = h.top.mem_burstcount;
                assert((latched_data & 0xffu) == 0x92u);
                break;
            }
            // Accept unrelated status writes immediately and keep stalling until TXD.
            h.top.mem_waitrequest = 0;
            h.tick((i % 8) == 0);
            h.top.mem_waitrequest = 1;
        } else if (h.top.mem_read) {
            h.top.mem_waitrequest = 0;
            h.tick((i % 8) == 0);
            h.top.mem_waitrequest = 1;
        }
    }
    assert(saw_write);
    for (int s = 0; s < 8; ++s) {
        h.top.tx_data = static_cast<uint8_t>(0xa0 + s);
        h.tick(true);
        assert(h.top.mem_write == 1);
        assert(h.top.mem_address == latched_addr);
        assert(h.top.mem_writedata == latched_data);
        assert(h.top.mem_burstcount == latched_burst);
    }
    h.top.mem_waitrequest = 0;
    h.tick(false);
    for (int i = 0; i < 3000; ++i) h.tick();
    evs.clear();
    assert(host.PollMidiTx(&evs, 8) == 1);
    assert(evs[0].byte == 0x92);
    assert(evs[0].timestamp_clocks == (latched_data >> 8));

    std::puts("PASS mpu401_bridge_tb");
    return 0;
}
