#include "Vraw_capture_dyn_rgb565_top.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

namespace {

constexpr uint32_t kCaptureBase = 0x000A0000u;
constexpr uint32_t kSlotWords = 0x00020000u;
constexpr uint32_t kWindowBytes = 0x01000000u;
constexpr uint32_t kWindowWords = kWindowBytes / 16u;
constexpr uint32_t kStrideWords = 100u;
constexpr uint32_t kMagicFv56 = 0x36355646u;
constexpr uint32_t kMagicRast = 0x52415354u;

struct BurstState {
    bool active = false;
    uint32_t addr = 0;
    uint32_t rem = 0;
};

struct Harness {
    Vraw_capture_dyn_rgb565_top dut;
    std::vector<uint8_t> ddr;
    BurstState burst;
    bool next_wr_resp = false;
    uint64_t cycle = 0;
    bool blocked = false;

    Harness() : ddr(kWindowBytes, 0xAAu) {
        dut.clk = 0;
        dut.reset_n = 0;
        dut.hold = 0;
        dut.grant_valid = 1;
        dut.fault_clear = 0;
        dut.grant_base = 0x20000000u;
        dut.line_we = 0;
        dut.line_y = 0;
        dut.line_beat = 0;
        for (int i = 0; i < 4; ++i) dut.line_data[i] = 0;
        dut.frame_done = 0;
        dut.frame_width = 0;
        dut.frame_height = 0;
        dut.frame_beats = 0;
        dut.frame_meta = 0;
        for (int i = 0; i < 4; ++i) dut.pal_data[i] = 0;
        dut.beacon_valid = 0;
        dut.beacon_word = 0;
        dut.clocks = 0;
        dut.win_waitrequest = 0;
        dut.win_writeresponsevalid = 0;
    }

    uint32_t read_u32(uint32_t qword_idx, uint32_t subword) const {
        const uint32_t off = qword_idx * 16u + subword * 4u;
        if (off + 4u > ddr.size()) return 0;
        uint32_t v = 0;
        std::memcpy(&v, ddr.data() + off, 4u);
        return v;
    }

    void write_beat(uint32_t qword_idx) {
        if (qword_idx >= kWindowWords) {
            std::fprintf(stderr, "DDR out of bounds write qword=0x%x\n", qword_idx);
            std::exit(1);
        }
        const uint32_t mask = dut.win_byteenable & 0xFFFFu;
        const uint8_t *src = reinterpret_cast<const uint8_t *>(&dut.win_writedata[0]);
        uint8_t *dst = ddr.data() + qword_idx * 16u;
        for (uint32_t b = 0; b < 16u; ++b) {
            if (mask & (1u << b)) dst[b] = src[b];
        }
    }

    void tick() {
        dut.clocks = cycle + 1u;
        // Inject deterministic Avalon-MM waitrequest backpressure periodically.
        dut.win_waitrequest = blocked || (cycle % 7u == 3u);
        dut.win_writeresponsevalid = next_wr_resp ? 1 : 0;
        next_wr_resp = false;

        dut.eval();

        if (dut.fault_no_grant || dut.fault_outside) {
            std::fprintf(stderr, "Unexpected guard fault at cycle %llu\n",
                         static_cast<unsigned long long>(cycle));
            std::exit(1);
        }

        if (dut.win_write && !dut.win_waitrequest) {
            uint32_t byte_addr = dut.win_address;
            if (byte_addr < dut.grant_base || (byte_addr & 0xFu) != 0u) {
                std::fprintf(stderr, "Bad win_address 0x%08x\n", byte_addr);
                std::exit(1);
            }
            uint32_t qword_idx = (byte_addr - dut.grant_base) >> 4;
            if (!burst.active) {
                if (dut.win_burstcount == 0) {
                    std::fprintf(stderr, "Zero burstcount\n");
                    std::exit(1);
                }
                burst.active = true;
                burst.addr = qword_idx;
                burst.rem = dut.win_burstcount;
            }
            if (((burst.addr >> 8) != ((burst.addr + burst.rem - 1u) >> 8))) {
                std::fprintf(stderr, "Burst crosses 256-word page boundary: addr=0x%x rem=%u\n",
                             burst.addr, burst.rem);
                std::exit(1);
            }
            write_beat(burst.addr);
            burst.addr += 1u;
            burst.rem -= 1u;
            if (burst.rem == 0u) {
                burst.active = false;
                next_wr_resp = true;
            }
        }

        dut.clk = 1;
        dut.eval();
        dut.clk = 0;
        dut.eval();
        ++cycle;
    }

    void stall_beacons(unsigned count) {
        blocked = true;
        for (unsigned i = 0; i < count; ++i) {
            dut.beacon_valid = 1;
            dut.beacon_word = 0x00420400u + i * 16;
            tick();
            dut.beacon_valid = 0;
            for (int c = 0; c < 8; ++c) tick();
        }
    }

    void release() {
        blocked = false;
        for (int c = 0; c < 400; ++c) tick();
    }

    enum End { Separate, WithLastBeat, StallSignature, WithNextStart };

    void send_frame(uint32_t width, uint32_t height, uint32_t beats, uint32_t meta,
                    uint32_t tag, uint32_t rows_to_send, int row_idle = 32, End end = Separate) {
        dut.frame_width = width;
        dut.frame_height = height;
        dut.frame_beats = beats;
        dut.frame_meta = meta;
        for (uint32_t y = 0; y < rows_to_send; ++y) {
            for (uint32_t b = 0; b < beats; ++b) {
                dut.line_we = 1;
                dut.frame_done = end == WithLastBeat && y + 1 == rows_to_send && b + 1 == beats;
                dut.line_y = y;
                dut.line_beat = b;
                for (int w = 0; w < 4; ++w) {
                    dut.line_data[w] = (tag << 24) ^ (y << 12) ^ (b << 4) ^ uint32_t(w);
                }
                tick();
                dut.line_we = 0;
                dut.frame_done = 0;
                // Spread pixels slightly across cycles when not testing overrun.
                if (row_idle > 0 && (b & 3u) == 3u) tick();
            }
            // Drain pause between scanlines so 2-entry ping-pong queue never drops.
            for (int idle = 0; idle < row_idle; ++idle) tick();
        }
        if (end == StallSignature) {
            // Complete all rows, then fill both guard entries. The EOF
            // signature stalls before its commit payload has been latched.
            for (int c = 0; c < 200; ++c) tick();
            stall_beacons(2);
        } else if (end == WithNextStart) {
            dut.line_we = 1;
            dut.line_y = dut.line_beat = 0;
            dut.frame_width = 8;
            dut.frame_height = dut.frame_beats = 1;
            dut.line_data[0] = 0xDEADBEEFu;
        }
        dut.frame_done = end != WithLastBeat;
        tick();
        dut.line_we = 0;
        dut.frame_done = 0;
        for (int settle = 0; settle < 400; ++settle) {
            tick();
            if (settle > 20 && dut.window_idle) break;
        }
        for (int settle = 0; settle < 32; ++settle) tick();
    }

    void check_slot(uint32_t slot, uint32_t exp_seq, uint32_t exp_w, uint32_t exp_h,
                    uint32_t beats, uint32_t tag) const {
        const uint32_t base = kCaptureBase + slot * kSlotWords;
        const uint32_t seq_hdr = read_u32(base + 0x1FFFCu, 0);
        const uint32_t geom_hdr = read_u32(base + 0x1FFFCu, 1);
        const uint32_t magic = read_u32(base + 0x1FFFEu, 3);
        const uint32_t magic_seq = read_u32(base + 0x1FFFEu, 2);
        const uint32_t prog_hi = read_u32(base + 0x1FFFDu, 3);
        const uint32_t prog_lo = read_u32(base + 0x1FFFDu, 2);
        if (seq_hdr != exp_seq || magic_seq != exp_seq || magic != kMagicFv56) {
            std::fprintf(stderr, "Slot %u header mismatch: seq=%u/%u magic=0x%08x\n",
                         slot, seq_hdr, magic_seq, magic);
            std::exit(1);
        }
        const uint32_t w = geom_hdr & 0xFFFFu;
        const uint32_t h = (geom_hdr >> 16) & 0xFFFFu;
        if (w != exp_w || h != exp_h) {
            std::fprintf(stderr, "Slot %u geom mismatch: %ux%u expected %ux%u\n", slot, w, h, exp_w, exp_h);
            std::exit(1);
        }
        const uint32_t exp_prog_hi = (1u << 31) | (1u << 30) | (exp_h << 20) | (exp_w << 10) | exp_h;
        if (prog_hi != exp_prog_hi || prog_lo != exp_seq) {
            std::fprintf(stderr, "Slot %u progress mismatch: hi=0x%08x (exp 0x%08x) lo=%u\n",
                         slot, prog_hi, exp_prog_hi, prog_lo);
            std::exit(1);
        }
        for (uint32_t y = 0; y < exp_h; ++y) {
            for (uint32_t b = 0; b < beats; ++b) {
                for (uint32_t sub = 0; sub < 4u; ++sub) {
                    const uint32_t got = read_u32(base + y * kStrideWords + b, sub);
                    const uint32_t exp = (tag << 24) ^ (y << 12) ^ (b << 4) ^ sub;
                    if (got != exp) {
                        std::fprintf(stderr, "Pixel mismatch slot=%u y=%u b=%u sub=%u got=0x%08x exp=0x%08x\n",
                                     slot, y, b, sub, got, exp);
                        std::exit(1);
                    }
                }
            }
        }
    }
};

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Harness h;
    for (int i = 0; i < 6; ++i) h.tick();
    h.dut.reset_n = 1;
    for (int i = 0; i < 64; ++i) h.tick();

    // Frame 1: Atari ST Low-res PAL 416x276 (52 beats, slot 0, seq=1).
    h.send_frame(416u, 276u, 52u, 0u, 0x11u, 276u);
    h.check_slot(0u, 1u, 416u, 276u, 52u, 0x11u);

    // Frame 2: Atari ST Medium-res 640x200 (80 beats, slot 1, seq=2).
    h.send_frame(640u, 200u, 80u, 1u, 0x22u, 200u);
    h.check_slot(1u, 2u, 640u, 200u, 80u, 0x22u);

    // Frame 3: Aborted mid-frame via zero-gap bank overrun (slot 2 -> cleared, seq=3).
    // Give row 0..1 enough time for SOF header writes to dirty slot 2 before row 2 collides.
    h.send_frame(640u, 400u, 80u, 2u, 0x33u, 10u, 0);
    const uint32_t abort_base = kCaptureBase + 2u * kSlotWords;
    if (h.read_u32(abort_base + 0x1FFFDu, 3) != 0u ||
        h.read_u32(abort_base + 0x1FFFDu, 2) != 0u ||
        h.read_u32(abort_base + 0x1FFFEu, 3) != 0u ||
        h.read_u32(abort_base + 0x1FFFEu, 2) != 0u) {
        std::fprintf(stderr, "Aborted slot 2 was not invalidated: fffd=(0x%08x,0x%08x) fffe=(0x%08x,0x%08x)\n",
                     h.read_u32(abort_base + 0x1FFFDu, 3), h.read_u32(abort_base + 0x1FFFDu, 2),
                     h.read_u32(abort_base + 0x1FFFEu, 3), h.read_u32(abort_base + 0x1FFFEu, 2));
        return 1;
    }

    // Frame 4: Full High-res 640x400 (80 beats, slot 0 reused, seq=4).
    h.dut.beacon_valid = 1;
    h.dut.beacon_word = 0x004202D5u;
    h.tick();
    h.dut.beacon_valid = 0;
    h.send_frame(640u, 400u, 80u, 2u, 0x44u, 400u);
    h.check_slot(0u, 4u, 640u, 400u, 80u, 0x44u);

    if (h.read_u32(kCaptureBase + 0x1FFFEu, 1) != kMagicRast ||
        h.read_u32(kCaptureBase + 0x1FFFEu, 0) != 0x004202D5u) {
        std::fprintf(stderr, "Raster beacon mismatch\n");
        return 1;
    }

    // A blocked raster beacon can keep the writer busy until both
    // line banks overrun, before the next slot has been invalidated.
    // Fill the two command buffers and leave the third beacon pending.
    h.stall_beacons(3);
    h.send_frame(512u, 192u, 64u, 0u, 0x55u, 192u);
    h.release();
    // Sequence 2 must still describe the entire old image in slot 1.
    h.check_slot(1u, 2u, 640u, 200u, 80u, 0x22u);
    h.send_frame(512u, 192u, 64u, 0u, 0x66u, 192u);
    h.check_slot(1u, 6u, 512u, 192u, 64u, 0x66u);

    // Drop a shorter incoming frame while the previous signature stalls.
    // Neither its SOF nor its EOF may change the outstanding descriptor.
    const auto stamp = h.cycle + 1;
    h.send_frame(512u, 192u, 64u, 0u, 0x77u, 192u, 32, Harness::StallSignature);
    h.send_frame(320u, 2u, 40u, 0u, 0x88u, 2u);
    h.release();
    h.check_slot(2u, 7u, 512u, 192u, 64u, 0x77u);
    if (h.read_u32(abort_base + 0x1FFFCu, 2) != stamp) {
        std::fprintf(stderr, "Stalled EOF timestamp changed\n");
        return 1;
    }

    // EOF on the rejected beat of a one-beat-wide third row must
    // invalidate this slot. Retry with enough spacing for all three.
    h.send_frame(8u, 3u, 1u, 0u, 0x99u, 3u, 0, Harness::WithLastBeat);
    if (h.read_u32(kCaptureBase + 0x1FFFCu, 0) != 0u) {
        std::fprintf(stderr, "Rejected final beat published a partial frame\n");
        return 1;
    }
    h.send_frame(8u, 3u, 1u, 0u, 0xaau, 3u, 32, Harness::WithLastBeat);
    h.check_slot(1u, 9u, 8u, 3u, 1u, 0xaau);

    // If EOF and the next SOF coincide, preserve the open frame.
    // Once idle, a complete single-beat frame on one edge is valid.
    h.send_frame(16u, 2u, 2u, 0u, 0xbbu, 2u, 32, Harness::WithNextStart);
    h.check_slot(2u, 10u, 16u, 2u, 2u, 0xbbu);
    h.send_frame(8u, 1u, 1u, 0u, 0xccu, 1u, 32, Harness::WithLastBeat);
    h.check_slot(0u, 11u, 8u, 1u, 1u, 0xccu);

    std::printf("PASS: raw_capture_dyn_rgb565_tb verified 416x276, 640x200, abort, 640x400, beacon, "
                "512x192 retry, stalled signature and coincident EOF\n");
    return 0;
}
