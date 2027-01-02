#include "Vfes_dreamcast_frame_export_tb.h"

#include <algorithm>
#include <array>
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <vector>

namespace {
constexpr unsigned kWordsPerSlot = (2u << 20) / 4;
constexpr unsigned kFirstBeat = 0x20a0000;
constexpr unsigned kPcmBeat = 0x2100500;
constexpr unsigned kHead = 0x10000 / 4;
constexpr unsigned kPCM2 = 0x324d4350;
constexpr unsigned kCommitWord = kWordsPerSlot - 16;
constexpr unsigned kMagic565 = 0x36355646;
constexpr unsigned kMagic24 = 0x34325646;
constexpr unsigned kMagic32 = 0x31435646;
constexpr unsigned kGuestAddress = 0x1000000;

std::uint32_t pattern(unsigned address)
{
    return (address * 0x134579bu) ^ 0x004292c5u;
}

struct Bus {
    Vfes_dreamcast_frame_export_tb dut;
    std::vector<std::uint32_t> slots = std::vector<std::uint32_t>(3u * kWordsPerSlot, 0xfacebad0u);
    std::vector<std::uint32_t> pcm = std::vector<std::uint32_t>(kHead + 4, 0xfacebad0u);
    bool block_write = false;
    unsigned cycle = 0;
    unsigned reads = 0;
    unsigned video_beats = 0;
    unsigned guest_replies = 0;
    unsigned guest_accepts = 0;
    unsigned writes = 0;
    std::vector<std::uint32_t> before_frame;
    unsigned starts = 0;
    unsigned faults = 0;
    unsigned drops = 0;
    bool bad_read = false;
    bool bad_write = false;
    bool block_read_address = false;

    unsigned read_latency = 0;
    unsigned write_latency = 0;
    unsigned read_delay = 0;
    unsigned read_count = 0;
    unsigned read_address = 0;
    unsigned write_count = 0;
    unsigned write_address = 0;
    unsigned write_length = 0;
    unsigned response_delay = 0;
    bool response_fault = false;
    bool stalled = false;
    unsigned stalled_address = 0;
    unsigned stalled_count = 0;
    unsigned stalled_enable = 0;
    std::array<std::uint32_t, 4> stalled_data{};

    void Tick()
    {
        dut.clk = 0;
        dut.axi_ready = !block_read_address && !read_count && cycle % 7 != 2;
        dut.axi_response_valid = read_count && !read_delay && cycle % 9 != 4;
        dut.axi_response = bad_read && read_address != kGuestAddress && dut.axi_response_valid ? 2 : 0;
        dut.axi_last = read_count == 1;
        const unsigned linear = (read_address & 0x7fffff) >> 1;
        for (unsigned lane = 0; lane < 8; ++lane)
            dut.axi_data[lane] = pattern(linear + (lane / 2) * 4 + (lane & 1u) * 0x400000);
        dut.avm_waitrequest = block_write || cycle % 5 == 2 || response_delay;
        dut.write_response_valid = response_delay == 1;
        dut.write_response_error = dut.write_response_valid && response_fault;
        dut.guest_response_ready = cycle % 11 != 0;
        dut.eval();

        if (stalled && !dut.reset) {
            assert(dut.avm_write && dut.avm_address == stalled_address);
            assert(dut.avm_burstcount == stalled_count && dut.avm_byteenable == stalled_enable);
            for (unsigned lane = 0; lane < 4; ++lane)
                assert(dut.avm_writedata[lane] == stalled_data[lane]);
        }
        stalled = dut.avm_write && dut.avm_waitrequest;
        if (stalled) {
            stalled_address = dut.avm_address;
            stalled_count = dut.avm_burstcount;
            stalled_enable = dut.avm_byteenable;
            for (unsigned lane = 0; lane < 4; ++lane)
                stalled_data[lane] = dut.avm_writedata[lane];
        }

        if (read_delay) --read_delay;
        if (response_delay && !--response_delay) response_fault = false;
        if (dut.avm_write && !dut.avm_waitrequest) {
            if (!write_count) {
                write_address = dut.avm_address;
                write_length = write_count = dut.avm_burstcount;
                assert(write_count >= 1 && write_count <= 8);
                assert((write_address & 255) + write_count <= 256);
            }
            assert(dut.avm_burstcount == write_length && dut.avm_address == write_address);
            if (write_address >= kPcmBeat) {
                const unsigned word = (write_address - kPcmBeat) * 4;
                assert(write_length == 1 && word <= kHead);
                const bool commit = word < kHead && word % 256 == 0 && dut.avm_writedata[0];
                assert(dut.avm_byteenable == (commit ? 0x00ff : 0xffff));
                assert(!response_delay);
                if (!bad_write) {
                    if (word == kHead && dut.avm_writedata[0]) {
                        const unsigned current = dut.avm_writedata[0];
                        assert(pcm[((current - 1) % 64) * 256] == current);
                    } else if (word % 256) assert(pcm[word & ~255u] == 0);
                    for (unsigned lane = 0; lane < 4; ++lane)
                        if (!commit || lane < 2) pcm[word + lane] = dut.avm_writedata[lane];
                }
            } else {
                const unsigned beat = write_address - kFirstBeat + write_length - write_count;
                const unsigned word = beat * 4;
                assert(word + 4 <= slots.size());
                const unsigned position = word % kWordsPerSlot;
                const unsigned slot_start = word - position;
                if (position < kCommitWord || position == kCommitWord + 4)
                    assert(slots[slot_start + kCommitWord] == 0 || !dut.fb_enable);
                if (!bad_write)
                    for (unsigned lane = 0; lane < 4; ++lane) {
                        const unsigned enable = (dut.avm_byteenable >> (4 * lane)) & 15;
                        assert(enable == 0 || enable == 15);
                        if (enable) slots[word + lane] = dut.avm_writedata[lane];
                    }
                ++writes;
            }
            if (!--write_count) {
                response_fault = bad_write;
                bad_write = false;
                response_delay = write_latency + 3 + cycle % 3;
            }
        }
        if (dut.axi_valid && dut.axi_ready) {
            assert(read_count == 0);
            read_count = dut.axi_length + 1;
            read_delay = read_latency;
            read_address = dut.axi_address;
            assert(read_count <= 8 && (read_address & 4095) + 32 * read_count <= 4096);
            ++reads;
        }
        if (dut.axi_response_ready && dut.axi_response_valid) {
            assert(read_count);
            --read_count;
            if (dut.guest_response_valid) {
                assert(read_address == kGuestAddress);
                ++guest_replies;
            } else ++video_beats;
            if (dut.axi_response) bad_read = false;
            read_address += 32;
        }
        if (dut.scanout_latch) ++starts;
        if (dut.capture_drop) ++drops;
        if (dut.capture_fault) ++faults;
        const bool accepted = dut.guest_valid && dut.guest_ready;
        dut.clk = 1;
        dut.eval();
        if (accepted) {
            ++guest_accepts;
            dut.guest_valid = 0;
        }
        assert(guest_replies <= guest_accepts);
        ++cycle;
    }

    void Idle()
    {
        for (unsigned i = 0; i < 1650000; ++i) {
            if (!dut.capture_busy && !dut.capture_fault && !read_count && !response_delay &&
                !write_count && !dut.guest_valid && guest_accepts == guest_replies)
                return;
            Tick();
        }
        assert(false && "capture exceeded one 60 Hz field at 100 MHz");
    }

    void AwaitClear()
    {
        for (unsigned i = 0; i < 100 && (pcm[kHead] || response_delay); ++i) Tick();
        assert(!pcm[kHead] && !pcm[kHead + 1] && !response_delay);
    }

    void Reset()
    {
        dut.reset = 1;
        dut.hold = 1;
        dut.grant_valid = 0;
        dut.fb_enable = 0;
        dut.field_number = 0;
        Tick();
        Tick();
        dut.reset = 0;
        for (unsigned i = 0; i < 10; ++i) Tick();
        assert(writes == 0 && !dut.fault_port);
        dut.hold = 0;
        Tick();
        assert(dut.window_idle && dut.fault_no_grant && writes == 0);
        dut.grant_valid = 1;
        dut.grant_base = 0x20000001;
        Tick();
        assert(dut.window_idle && dut.fault_outside && writes == 0);
        dut.grant_base = 0xf0001000;
        Tick();
        assert(dut.window_idle && !dut.avm_write && writes == 0);
        dut.grant_base = 0x20000000;
        dut.fault_clear = 1;
        Tick();
        dut.fault_clear = 0;
        Idle();
        assert(!dut.fault_port);
        assert(writes == 12);
        AwaitClear();
        for (unsigned slot = 0; slot < 3; ++slot)
            for (unsigned i = 0; i < 16; ++i)
                assert(slots[slot * kWordsPerSlot + kCommitWord + i] == 0);
    }

    void Start(unsigned depth, unsigned height, bool woven, unsigned base, bool allow_239 = false, unsigned width = 640)
    {
        const unsigned words = width / 4 * std::max(2u, depth + 1);
        dut.fb_depth = depth;
        dut.fb_size = ((woven ? words + 1 : 1) << 20) | ((height - 1) << 10) | (words - 1);
        dut.fb_address = base;
        dut.fb_enable = 1;
        dut.scanout_239_enable = allow_239;
        dut.frame_start = 1;
        Tick();
        dut.frame_start = 0;
    }

    void Check(unsigned slot, unsigned sequence, unsigned depth, unsigned height, bool woven, unsigned base, unsigned width = 640, int interlaced = -1) const
    {
        const unsigned rows = height == 480 ? 480 : 240;
        const unsigned stride = 200 * std::max(2u, depth + 1);
        const unsigned words = width / 4 * std::max(2u, depth + 1);
        const unsigned start = slot * kWordsPerSlot;
        const auto* trailer = slots.data() + start + kCommitWord;
        assert(trailer[0] == sequence);
        assert((trailer[1] & 0x3ffu) == width && ((trailer[1] >> 16) & 0x3ffu) == rows);
        if (rows == 480) assert((trailer[1] & 0xc00u) == 0);
        if (woven) assert((trailer[1] & 0x400u) != 0);
        if (interlaced == 0) assert((trailer[1] & 0xc00u) == 0);
        if (interlaced == 1) assert((trailer[1] & 0x400u) != 0);
        assert(trailer[4] == (depth <= 1 ? kMagic565 : depth == 2 ? kMagic24 : kMagic32));
        assert(std::all_of(trailer + 6, trailer + 16, [](auto v) { return v == 0; }));
        for (unsigned y = 0; y < rows; ++y) {
            for (unsigned word = 0; word < words; ++word) {
                auto expected = y < height ? pattern(base + 4 * ((y + (height == 254 ? 7 : 0)) * words * (woven ? 2 : 1) + word)) : 0;
                if (depth == 0) {
                    // Expand both XRGB1555 pixels independently to the FV56 layout.
                    expected = ((expected & 0x7fe07fe0u) << 1) |
                               ((expected & 0x02000200u) >> 4) | (expected & 0x001f001fu);
                }
                const auto actual = slots[start + y * stride + word];
                if (actual != expected)
                    std::fprintf(stderr, "slot=%u row=%u word=%u got=%08x expected=%08x\n",
                        slot, y, word, actual, expected);
                assert(actual == expected);
            }
            for (unsigned word = words; word < stride; ++word)
                assert(slots[start + y * stride + word] == before_frame[start + y * stride + word]);
        }
    }
};

void TestPCM()
{
    Bus bus;
    auto& d = bus.dut;
    bus.Reset();
    auto tick = [&](unsigned pair, unsigned period) {
        d.monitor_pcm = pair;
        d.monitor_tick = 1;
        bus.Tick();
        d.monitor_tick = 0;
        for (unsigned i = 1; i < period; ++i) bus.Tick();
    };
    auto block = [&](unsigned seq, unsigned drops, unsigned period) {
        const unsigned base = ((seq - 1) % 64) * 256;
        const unsigned previous = bus.pcm[kHead];
        unsigned crc = ~0u;
        for (unsigned i = 0; i < 128; ++i) {
            assert(bus.pcm[kHead] == previous);
            // Distinct signed left (low) and right (high) samples.
            const unsigned pair = ((0x8000 + i) << 16) | (seq * 128 + i);
            tick(pair, period);
            crc ^= pair;
            for (unsigned n = 0; n < 32; ++n)
                crc = (crc >> 1) ^ ((crc & 1) ? 0xedb88320u : 0u);
            if (i != 127) assert(bus.pcm[base] == 0);
        }
        assert(bus.pcm[kHead] == seq && bus.pcm[kHead + 1] == kPCM2);
        assert(bus.pcm[base] == seq && bus.pcm[base + 1] == kPCM2);
        assert(bus.pcm[base + 2] && bus.pcm[base + 3] == 0);
        assert(bus.pcm[base + 4] == drops && bus.pcm[base + 5] == 48000);
        assert(bus.pcm[base + 6] == ~crc && bus.pcm[base + 7] == 2);
        for (unsigned i = 0; i < 128; ++i) {
            const unsigned pair = bus.pcm[base + 16 + i];
            assert((pair & 0xffff) == seq * 128 + i && (pair >> 16) == 0x8000 + i);
        }
    };

    bus.before_frame = bus.slots;
    bus.Start(1, 240, false, 0);
    block(1, 0, 2083);
    bus.Idle();
    bus.Check(0, 1, 1, 240, false, 0);
    // Wrap the 64-slot ring with no reader.
    for (unsigned seq = 2; seq <= 65; ++seq) block(seq, 0, 96);

    // A replacement tick while the write is stalled cannot change its
    // payload. Discard the partial block even after the response succeeds.
    for (unsigned i = 0; i < 3; ++i) tick(i, 96);
    bus.block_write = true;
    tick(3, 96);
    assert(bus.stalled);
    tick(4, 96);
    bus.block_write = false;
    for (unsigned i = 0; i < 30; ++i) bus.Tick();
    assert(bus.pcm[kHead] == 65);
    block(67, 1, 96);

    bus.bad_write = true;
    tick(0, 96);
    assert(bus.faults == 1 && bus.pcm[kHead] == 67);
    block(69, 2, 96);

    // A very late invalidate leaves no time to fold the first
    // pair before the next tick. Never publish that partial CRC.
    bus.block_write = true;
    tick(0xaaaaaaaa, 80);
    assert(bus.stalled);
    bus.block_write = false;
    for (unsigned i = 0; i < 16; ++i) bus.Tick();
    assert(!bus.response_delay && !bus.stalled);
    tick(0xbbbbbbbb, 96);
    block(71, 3, 96);

    // Hold while waiting on a response. Regrant must clear the prior
    // publication and restart at sequence 1 with no stale samples.
    bus.write_latency = 80;
    tick(0xddddaaaa, 12);
    assert(bus.response_delay);
    d.hold = 1;
    while (bus.response_delay) {
        assert(!d.window_idle);
        bus.Tick();
    }
    assert(d.window_idle);
    d.grant_valid = 0;
    tick(0xaaaaaaaa, 96);
    d.grant_valid = 1;
    d.hold = 0;
    bus.write_latency = 0;
    bus.Idle();
    bus.AwaitClear();
    block(1, 0, 96);
    assert(!d.fault_port);
    // Fail an audio write while the first video read waits. A later
    // renderer collision must still cancel that woven field.
    bus.block_read_address = true;
    d.scaler = 0x401;
    bus.Start(1, 239, true, 0x200000, true);
    for (unsigned n = 0; !d.axi_valid && n < 1000; ++n) bus.Tick();
    assert(d.axi_valid && d.capture_busy);
    bus.bad_write = true;
    tick(0x56781234, 96);
    assert(bus.faults == 2 && bus.pcm[kHead] == 1 && d.capture_busy);
    d.start_render = 1;
    bus.Tick();
    d.start_render = 0;
    d.address = 0x200000 >> 2;
    d.writing = d.writer = d.linear = 1;
    bus.Tick();
    d.writing = d.writer = 0;
    bus.block_read_address = false;
    d.frame_done = 1;
    bus.Tick();
    d.frame_done = 0;
    bus.Idle();
    assert(bus.slots[kCommitWord] == 0);

    // Reuse the unpublished video slot for a narrow frame. The audio
    // ring must report a gap and a valid block with its own sequence.
    bus.before_frame = bus.slots;
    bus.Start(2, 240, false, 0x600000, false, 320);
    block(3, 1, 2083);
    bus.Idle();
    bus.Check(0, 1, 2, 240, false, 0x600000, 320);
    assert(bus.faults == 2);
    std::puts("PASS PCM2 loss during a woven collision and recovery with 320x240 video");
    std::puts("PASS PCM2 stereo, CRC, concurrent video, ring wrap, dropped samples, write faults and regrant");
}

// Exercise both bank orders with a real HPS slot consumer. An untouched
// partner may be held. A new picture, geometry or write must be visible.
void TestFields(bool odd)
{
    Bus bus;
    auto& d = bus.dut;
    bus.Reset();
    const unsigned target = odd ? 0x600000 : 0x200000;
    const unsigned partner = target ^ 0x400000;
    d.scaler = 0x20800 | (unsigned(odd) << 18);
    const auto request = [&](unsigned base) {
        d.field_number = base == target ? odd : !odd;
        bus.before_frame = bus.slots;
        bus.Start(2, 238, false, base);
    };
    const auto check = [&](unsigned base, unsigned number) {
        bus.Idle();
        assert(bus.starts == number && bus.faults == 0);
        bus.Check((number - 1) % 3, number, 2, 238, false, base);
    };
    const auto draw = [&] {
        d.start_render = 1;
        bus.Tick();
        d.start_render = 0;
        d.address = target >> 2;
        d.writing = d.writer = d.linear = 1;
        bus.Tick();
        d.writing = d.writer = 0;
    };
    const auto finish = [&] {
        d.frame_done = 1;
        bus.Tick();
        d.frame_done = 0;
        bus.Tick();
    };

    request(partner);
    check(partner, 1);
    draw();
    request(target);
    const unsigned reads = bus.reads;
    for (unsigned i = 0; i != 16; ++i) bus.Tick();
    assert(bus.starts == 1 && bus.reads == reads);
    finish();
    check(target, 2);
    request(partner);
    bus.Tick();
    assert(bus.starts == 2 && !d.capture_busy && bus.before_frame == bus.slots);

    // Repeated same parity. Dirty the other bank through the interleaved
    // aperture. The next sample of that page must not be suppressed.
    draw();
    finish();
    request(target);
    check(target, 3);
    d.linear = 0;
    d.address = ((partner & 0x3fffff) >> 1) | (partner >> 22);
    d.writing = 1;
    bus.Tick();
    d.writing = 0;
    request(partner);
    check(partner, 4);

    // A held request expires at vblank. Finishing later must not retry it.
    draw();
    request(target);
    d.vblank = 1;
    bus.Tick();
    d.vblank = 0;
    finish();
    assert(bus.starts == 4 && !d.capture_busy);
    request(target);
    check(target, 5);
}

// Woven 480i must not leave later progressive 240p captures marked interlaced.
void TestWovenThenProgressive240p()
{
    Bus bus;
    bus.Reset();
    bus.dut.field_number = 0;
    bus.before_frame = bus.slots;
    bus.Start(1, 240, true, 0x200000);
    bus.Idle();
    bus.Check(0, 1, 1, 240, true, 0x200000, 640, 1);

    bus.dut.field_number = 0;
    for (unsigned i = 0; i < 3; ++i) {
        bus.before_frame = bus.slots;
        bus.Start(1, 240, false, 0x200000);
        bus.Idle();
        bus.Check((i + 1) % 3, i + 2, 1, 240, false, 0x200000, 640, i == 2 ? 0 : -1);
    }
    bus.Check(0, 4, 1, 240, false, 0x200000, 640, 0);
}

// Charge 'N Blast alternates two 640x480 RGB565 pages. Either field can
// select the page being drawn. Only the completed page may reach the host.
void TestWovenPage(bool odd)
{
    Bus bus;
    auto& d = bus.dut;
    bus.Reset();
    const unsigned target = odd ? 0x600000 : 0x200000;
    const unsigned other = target ^ 0x400000;
    const unsigned offset = odd ? 0x500 : 0;
    d.scaler = 0x401;
    d.field_number = odd;
    const auto request = [&](unsigned page) {
        bus.before_frame = bus.slots;
        bus.Start(1, 239, true, page + offset, true);
        assert(d.fb_size == 0x1413b93f);
    };
    const auto writeRow = [&](unsigned page) {
        d.address = (page + 352 * 2) >> 2;
        d.writing = d.writer = d.linear = 1;
        bus.Tick();
        d.writing = d.writer = 0;
    };
    const auto finish = [&] {
        d.frame_done = 1;
        bus.Tick();
        d.frame_done = 0;
        bus.Tick();
    };

    // The writer is between tile columns. Do not copy a partial page or
    // block the opposite bank even though its low address bits match.
    d.start_render = 1;
    bus.Tick();
    d.start_render = 0;
    writeRow(target);
    request(target);
    bus.Idle();
    assert(bus.starts == 0 && bus.reads == 0 && bus.before_frame == bus.slots);
    request(other);
    bus.Idle();
    bus.Check(0, 1, 1, 239, true, other + offset);
    finish();
    request(target);
    bus.Idle();
    bus.Check(1, 2, 1, 239, true, target + offset);

    // A render can begin after acquisition. Even if the guest has since
    // switched FB_R_SOF, the original source must stay coherent.
    request(target);
    for (unsigned n = 0; !bus.read_count && n < 1000; ++n) bus.Tick();
    assert(bus.read_count);
    d.fb_address = other + offset;
    d.start_render = 1;
    bus.Tick();
    d.start_render = 0;
    writeRow(target);
    finish();
    bus.Idle();
    assert(bus.slots[2 * kWordsPerSlot + kCommitWord] == 0 && !bus.faults);
    request(target);
    writeRow(other);
    bus.Idle();
    bus.Check(2, 3, 1, 239, true, target + offset);
    finish();

    // The source is still selected when rendering ends. Retry once in
    // this field, then refuse the same retry if SOF or vblank changed.
    writeRow(target);
    request(target);
    assert(!d.capture_busy);
    finish();
    bus.Idle();
    bus.Check(0, 4, 1, 239, true, target + offset);
    // Expiring a slow copy of the other page must not forget a render
    // in progress. There may be no intervening row write before retry.
    request(other);
    writeRow(target);
    assert(d.capture_busy);
    request(target);
    bus.Idle();
    request(target);
    assert(!d.capture_busy);
    finish();
    bus.Idle();
    bus.Check(1, 5, 1, 239, true, target + offset);

    for (bool blank : {false, true}) {
        writeRow(target);
        request(target);
        if (blank) d.vblank = 1;
        else d.fb_address = target + (offset ^ 0x500);
        finish();
        d.vblank = 0;
        bus.Tick();
        assert(!d.capture_busy && bus.before_frame == bus.slots);
    }
}
}
int main()
{
    TestWovenPage(false);
    TestWovenPage(true);
    std::puts("PASS woven RGB565 page conflicts before and during capture");
    TestPCM();
    TestFields(false);
    TestFields(true);
    std::puts("PASS complete Type B fields, alternating banks, interleaved writes and expiry");
    TestWovenThenProgressive240p();
    std::puts("PASS woven 480i returns to progressive 240p");
    Bus bus;
    bus.Reset();
    // A guest address may be queued before the last video reply. Hold
    // valid until acceptance and let Idle drain outstanding responses.
    struct Scene { unsigned depth, height, base; bool woven, allow239; unsigned width = 640; };
    const Scene scenes[] = {
        // Contiguous 320x240 rows. Gunbird 2 uses RGB555 and KOF '99
        // Evolution uses BGR888. Include the last legal base in each format.
        {0, 240, 0x00200000, false, false, 320},
        {0, 240, 0x00600000, false, false, 320},
        {1, 240, 0x007da800, false, false, 320},
        {2, 240, 0x00200000, false, false, 320},
        {2, 240, 0x00600000, false, false, 320},
        {2, 240, 0x007c7c00, false, false, 320},
        // Ready 2 Rumble Boxing uses FB_R_SIZE 0x0f13b8ef.
        {2, 239, 0x00600000, true, true, 320},
        {2, 239, 0x006003c0, true, true, 320},
        {2, 239, 0x00790340, true, true, 320}, // Final byte in VRAM.
        // 3rd Strike alternates pages and interleaved RGB565 fields.
        {1, 227, 0x00200000, true, false},
        // PAL Virtua Tennis and Namco Museum, both fields and the VRAM limit.
        {1, 254, 0x00118000, true, false},
        {1, 254, 0x00118500, true, false},
        {1, 254, 0x00518000, true, false},
        {1, 254, 0x00160000, true, false},
        {1, 254, 0x00560500, true, false},
        {1, 254, 0x00761900, true, false},
        {1, 227, 0x00200500, true, false},
        {1, 227, 0x00600000, true, false},
        {1, 231, 0x00200000, true, false},
        {1, 231, 0x00200500, true, false},
        {1, 231, 0x00600500, true, false},
        {0, 239, 0x00600000, true, true},
        {1, 237, 0x00600000, true, false},
        {1, 237, 0x00600500, true, false},
        {0, 240, 0x00600000, true, false},
        {0, 480, 0x00001000, false, false},
        {0, 238, 0x00600500, true, false},
        {1, 480, 0x003fff90, false, false}, // A row crosses the 4 MiB split.
        {2, 238, 0x004001b0, true, false},
        {3, 240, 0x00001010, true, false},
        {2, 480, 0x00008ff0, false, false},
        {1, 239, 0x00400250, true, true},
        {3, 480, 0x00001400, false, false}
    };
    for (unsigned i = 0; i < std::size(scenes); ++i) {
        const Scene& scene = scenes[i];
        bus.before_frame = bus.slots;
        const unsigned start = bus.cycle;
        const unsigned video_start = bus.video_beats;
        bus.Start(scene.depth, scene.height, scene.woven, scene.base, scene.allow239, scene.width);
        bus.dut.fb_depth = scene.depth == 0 ? 1 : 0; // The active capture owns the latched format.
        while (bus.dut.capture_busy && bus.cycle - start < 1650000) {
            bus.dut.guest_address = kGuestAddress;
            bus.dut.guest_valid = bus.dut.guest_valid || bus.read_count || bus.cycle % 3 == 0;
            bus.Tick();
        }
        bus.Idle();
        assert(bus.cycle - start < 1650000);
        // A 32-byte AXI beat supplies 16 bytes from the selected VRAM bank.
        // Padded rows must not issue reads.
        assert(bus.video_beats - video_start == (scene.height == 254 ? 240u : scene.height) * (scene.width / 16) * std::max(2u, scene.depth + 1));
        bus.Check(i % 3, i + 1, scene.depth, scene.height, scene.woven, scene.base, scene.width);
        std::printf("PASS format=%u width=%u rows=%u woven=%u cycles=%u guest_replies=%u\n",
            scene.depth, scene.width, scene.height, scene.woven, bus.cycle - start, bus.guest_replies);
    }
    assert(bus.starts == std::size(scenes) && bus.faults == 0 && bus.guest_replies > 1000);

    const unsigned before = bus.writes;
    bus.Start(0, 240, false, 0x7da810, false, 320);
    bus.Start(2, 240, false, 0x7c7c10, false, 320);
    bus.Start(0, 240, true, 0, false, 320);
    bus.Start(1, 239, false, 0, true, 320);
    bus.Start(3, 240, false, 0, false, 320);
    bus.Start(2, 239, true, 0, false, 320);
    bus.Start(2, 239, false, 0, true, 320);
    bus.Start(2, 240, true, 0, true, 320);
    bus.Start(2, 239, true, 0x790350, true, 320);
    bus.Start(1, 254, true, 0x761910);
    bus.Start(1, 254, true, 4);
    bus.Start(1, 254, false, 0);
    bus.Start(0, 254, true, 0);
    bus.Start(1, 254, true, 0, false, 320);
    bus.Start(1, 253, true, 0);
    bus.Start(1, 255, true, 0);
    bus.Start(1, 230, true, 0, false);
    bus.Start(1, 232, true, 0, false);
    bus.Start(1, 231, false, 0, false);
    bus.Start(0, 231, true, 0, false);
    bus.Start(1, 236, true, 0, false);
    bus.Start(1, 239, false, 0, false);
    bus.Start(2, 480, false, 4, false);
    bus.Start(3, 480, false, 0x7ff000, false);
    assert(bus.writes == before && bus.drops == 24);

    const unsigned target = kCommitWord;  // Next capture wraps back to slot 0.
    bus.bad_read = true;
    bus.Start(2, 480, false, 0);
    bus.Idle();
    assert(bus.slots[target] == 0 && bus.faults == 1);

    bus.bad_write = true; // Rejected invalidation must never expose pixels.
    bus.Start(2, 480, false, 0);
    bus.Idle();
    assert(bus.slots[target] == 0 && bus.faults == 2);

    bus.Start(2, 480, false, 0);
    for (unsigned i = 0; i < 50; ++i) bus.Tick();
    bus.Start(1, 480, false, 0);
    bus.Idle();
    assert(bus.slots[target] == 0 && bus.drops == 25);
    bus.before_frame = bus.slots;
    bus.Start(2, 480, false, 0);
    bus.Idle();
    bus.Check(0, std::size(scenes) + 1, 2, 480, false, 0);
    std::puts("PASS three-slot wrap, reuse, invalid geometry, source and destination faults, expired field, and recovery");

    bus.Start(3, 480, false, 0);
    for (unsigned i = 0; i < 40000 && bus.write_count < 2; ++i) bus.Tick();
    assert(bus.write_count >= 2);  // Hold in the middle of a real pixel burst.
    bus.dut.hold = 1;
    const auto held_burst_remaining = bus.write_count;
    const auto writes_at_hold = bus.writes;
    for (unsigned i = 0; i < 400 && !bus.dut.window_idle; ++i) {
        bus.Tick();
        if (bus.response_delay) assert(!bus.dut.window_idle);
    }
    assert(bus.writes == writes_at_hold + held_burst_remaining);
    assert(bus.dut.window_idle && !bus.dut.fault_port);
    assert(bus.slots[kWordsPerSlot + kCommitWord] == 0);
    bus.dut.grant_valid = 0;
    const auto writes_held = bus.writes;
    for (unsigned i = 0; i < 50; ++i) bus.Tick();
    assert(bus.writes == writes_held);
    bus.dut.grant_valid = 1;
    bus.dut.hold = 0;
    bus.Idle();
    bus.before_frame = bus.slots;
    bus.Start(1, 240, false, 0);
    bus.Idle();
    bus.Check(0, 1, 1, 240, false, 0);
    std::puts("PASS invalid grants, fixed-slot rebasing, exact burst drain, and regrant");

    bus.read_latency = 24;
    bus.write_latency = 32;
    bus.before_frame = bus.slots;
    const unsigned start = bus.cycle;
    bus.Start(3, 480, false, 0x004001b0);
    while (bus.dut.capture_busy && bus.cycle - start < 1650000) {
        bus.dut.guest_valid = 1;
        bus.Tick();
    }
    bus.Idle();
    assert(bus.cycle - start < 1650000);
    bus.Check(1, 2, 3, 480, false, 0x004001b0);
    std::printf("PASS XRGB8888 under continuous guest reads with 24/32-cycle response delays, cycles=%u\n",
        bus.cycle - start);

    // Delay the first pixel write response until the next source read is
    // either in flight or complete. No second write can use an unconfirmed
    // slot, and hold must keep the original grant until the response.
    enum Event { Success, WriteError, Expiry, Hold };
    for (unsigned latency : {0u, 90u}) {
        for (auto event : {Success, WriteError, Expiry, Hold}) {
            Bus overlap;
            overlap.Reset();
            overlap.before_frame = overlap.slots;
            const auto writes = overlap.writes;
            overlap.Start(2, 240, false, 0x00200000);
            // One invalidation followed by the eight beats of the first group.
            for (int i = 0; i < 128 && overlap.writes < writes + 9; ++i) overlap.Tick();
            assert(overlap.writes == writes + 9 && overlap.response_delay && !overlap.write_count);
            const auto reads = overlap.reads;
            overlap.response_delay = 48;
            overlap.response_fault = event == WriteError;
            overlap.read_latency = latency;
            for (unsigned i = 0; i < 48; ++i) {
                if (i == 32) {
                    assert(overlap.reads == reads + 1);
                    assert(overlap.read_count == (latency ? 8u : 0u));
                    overlap.dut.hold = event == Hold;
                    overlap.dut.frame_start = event == Expiry;
                }
                assert(overlap.dut.capture_busy && !overlap.dut.window_idle && !overlap.dut.avm_write);
                overlap.Tick();
                overlap.dut.frame_start = 0;
                assert(overlap.writes == writes + 9 && !overlap.slots[kCommitWord]);
            }
            assert(overlap.dut.window_idle == (event == Hold));
            overlap.dut.hold = 0;
            overlap.read_latency = 0;
            overlap.Idle();
            assert(overlap.faults == (event == WriteError));
            assert(overlap.drops == (event == Expiry));
            if (event == Success) {
                overlap.Check(0, 1, 2, 240, false, 0x00200000);
            } else {
                assert(!overlap.slots[kCommitWord]);
                overlap.before_frame = overlap.slots;
                overlap.Start(2, 240, false, 0x00600000);
                overlap.Idle();
                overlap.Check(0, 1, 2, 240, false, 0x00600000);
            }
        }
    }
    std::puts("PASS overlapped pixel reads, response faults, expiry and grant drain");

    for (bool accepted : {false, true}) {
        Bus rapid;
        rapid.Reset();
        rapid.read_latency = 512;
        rapid.block_read_address = !accepted;
        rapid.Start(1, 240, false, 0x00002000);
        for (unsigned i = 0; i < 1000 && !(accepted ? rapid.read_count : rapid.dut.axi_valid); ++i)
            rapid.Tick();
        assert(accepted ? rapid.read_count == 8 : rapid.dut.axi_valid && rapid.read_count == 0);

        rapid.dut.hold = 1;
        rapid.Tick();
        assert(rapid.dut.window_idle);
        rapid.dut.hold = 0;
        for (unsigned i = 0; i < 180 && rapid.dut.capture_busy; ++i)
            rapid.Tick();
        assert(!rapid.dut.capture_busy);
        assert(accepted ? rapid.read_count == 8 : rapid.dut.axi_valid && rapid.read_count == 0);

        rapid.before_frame = rapid.slots;
        rapid.Start(1, 240, false, 0x00404000);
        rapid.block_read_address = false;
        for (unsigned i = 0; i < 15 && !rapid.read_count; ++i)
            rapid.Tick();
        assert(rapid.read_count == 8 && rapid.read_address == 0x00004000);
        rapid.read_latency = 0;
        rapid.Idle();
        assert(rapid.faults == 0);
        rapid.Check(0, 1, 1, 240, false, 0x00404000);
        std::printf("PASS rapid resume with the previous source address %s\n",
            accepted ? "accepted" : "stalled");
    }
}
