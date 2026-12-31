// SPDX-License-Identifier: GPL-2.0-or-later
// Drive the packaged Qsys component through its real Avalon-MM registers.
// Compare both external outputs with the independent standalone render.
#include "board_memory.hpp"
#include <iostream>
#include "../stream.hpp"
// BL8 sequential access on the low 4 MiB of chip zero. Sample commands on
// DRAM_CLK rising edges. Drive each CAS3 word for the following capture.
struct TextureRam {
    Bytes bytes = Bytes(4<<20, 0xc9);
    unsigned rows[4]{}, cycle = 0, write = 0, left = 0;
    unsigned reads = 0, writes = 0;
    bool configured = false, overlap = false;
    std::deque<std::pair<unsigned,unsigned>> pending;
    void sample(Dut& d, bool scanning) {
        ++cycle;
        unsigned bank = d.sdram_ba, a = d.sdram_addr;
        unsigned cmd = (d.sdram_ras_n<<2) | (d.sdram_cas_n<<1) | d.sdram_we_n;
        if (d.sdram_cke && !(d.sdram_cs_n & 1)) {
            if (!cmd && !bank) {
                check((a & 0x23f)==0x33, "expected CAS3 sequential BL8");
                configured = true;
            }
            if (cmd==3) rows[bank] = a;
            if (cmd==4 || cmd==5) {
                unsigned base = ((rows[bank]*4+bank)*1024+(a&1023))*2;
                check(configured && !(base&15) && base<bytes.size(), "invalid texture burst");
                if (cmd==5) {
                    overlap |= scanning;
                    ++reads;
                    for (unsigned i=0;i<8;i++) pending.emplace_back(cycle+3+i,base+2*i);
                } else {
                    ++writes;
                    write = base;
                    left = 8;
                }
            }
        }
        check(bool(left)==bool(d.sdram_dq_oe), "SDRAM write enable");
        if (left) {
            for (unsigned i=0;i<2;i++)
                if (!(d.sdram_dqm&(1<<i))) bytes[write+i] = d.sdram_dq_o>>(8*i);
            write+=2;
            --left;
        }
        d.sdram_dq_i = 0xdead;
        if (!pending.empty() && pending.front().first==cycle) {
            auto pos = pending.front().second;
            check(!d.sdram_dq_oe, "DQ collision");
            d.sdram_dq_i = bytes[pos] | (bytes[pos+1]<<8);
            pending.pop_front();
        }
    }
};


struct Display {
    unsigned h = 0, v = 0, frames = 0, lines = 0;
    bool last_vs = false, aligned = false, checking = false, fifty = false;
    bool amber = false, red = false;
    unsigned skipped = 0;

    void sample(const Dut& d, const Lpddr& ram, const Frame& frame) {
        if (last_vs && !d.video_vs) {
            aligned = true;
            h = 0;
            v = 730;
        }
        last_vs = d.video_vs;
        if (!aligned) return;
        if (!v && !h) checking = ram.bursts > skipped && !ram.stop_r;
        if (d.video_de && h >= 160 && h < 1120 && v < 720) {
            amber |= d.video_rgb == 0x904000;
            red |= d.video_rgb == 0x900000;
        }
        if (checking) {
            const unsigned hs = fifty ? 1720 : 1390;
            check(bool(d.video_de) == (h < 1280 && v < 720) &&
                  bool(d.video_hs) == (h >= hs && h < hs + 40) &&
                  bool(d.video_vs) == (v >= 725 && v < 730), "HDMI DE or sync timing");
            bool active = h >= 160 && h < 1120 && v < 720;
            uint32_t expected = active ? frame.colour(2*(h-160)/3, 2*v/3) : 0;
            frame.compare("HDMI", h, v, d.video_rgb, expected);
            if (h == 1279 && v < 720) ++lines;
            if (h == 0 && v == 725) {
                check(lines == 720, "incomplete display frame");
                ++frames;
                lines = 0;
                checking = false;
            }
        }
        if (++h == (fifty ? 1980u : 1650u)) {
            h = 0;
            v = (v+1)%750;
        }
    }
};

enum class Port { Core, Window, Scanout };
struct Board {
    Dut d;
    Lpddr ram;
    Window capture;
    Display display;
    TextureRam texture;
    Frame frame;
    const Frame* other = nullptr;
    const Frame& visible() const { return other && !ram.first ? *other : frame; }
    unsigned machine_phase = 0, pixel_phase = 0;
    bool toggle = false;
    explicit Board(const std::string& path) : frame(path) {}

    // One half-cycle of clk_sys. Preserve the 62.666...:74.25 clock ratio
    // including coincident edges. Drive bus responses on falling edges.
    void tick() {
        bool m = (machine_phase += 2256) >= 3600;
        bool p = (pixel_phase += 2673) >= 3600;
        if (m) {
            machine_phase -= 3600;
            if (d.machine_clk) {
                ram.drive(d);
                capture.drive(d, ram);
            } else if (d.machine_reset_n) {
                ram.sample(d);
                capture.sample(d, ram.cycle, visible());
            }
            d.machine_clk ^= 1;
        }
        if (p) {
            pixel_phase -= 3600;
            d.pixel_clk ^= 1;
        }
        d.clk_sys ^= 1;
        d.fpga_ddr_refclk = d.clk_sys;
        d.eval();
        if (d.sdram_clk && d.machine_reset_n) texture.sample(d, ram.bursts%2400);
        if (p && d.pixel_clk && d.pixel_reset_n) display.sample(d, ram, visible());
    }
    void step(unsigned n) { while (n--) tick(); }

    template<class Predicate>
    void until(Predicate condition, std::string reason, unsigned limit = 18000000) {
        while (!condition() && limit) { tick(); --limit; }
        check(condition(), reason + " after " + std::to_string(ram.cycle) + " cycles, " +
              std::to_string(ram.rendered) + " write beats, " + std::to_string(ram.bursts) + " display AR, " +
              std::to_string(capture.frames) + " FV56, " + std::to_string(display.frames) + " HDMI");
    }

    uint32_t access(Port port, unsigned address, bool write = false, uint32_t data = 0) {
        while (d.clk_sys) tick();
#define MMIO(field) (port == Port::Core ? d.computer_##field : \
                    (port == Port::Window ? d.window_##field : d.scanout_##field))
        MMIO(address) = address;
        MMIO(byteenable) = 15;
        MMIO(writedata) = data;
        MMIO(write) = write;
        MMIO(read) = !write;
        d.eval();
        bool accepted = false;
        for (unsigned i = 0; i < 80; ++i) {
            accepted |= !MMIO(waitrequest);
            tick();
            bool valid = write ? MMIO(writeresponsevalid) : MMIO(readdatavalid);
            uint32_t result = MMIO(readdata);
            if (valid) check(accepted && !MMIO(response), "MMIO request rejected");
            tick();
            if (accepted) MMIO(write) = MMIO(read) = 0;
            if (valid) return result;
        }
#undef MMIO
        throw std::runtime_error("MMIO timed out");
    }

    uint16_t command(unsigned op, unsigned index = 0, uint16_t arg = 0, unsigned error = 0) {
        toggle = !toggle;
        access(Port::Core, 12, true, (uint32_t(toggle)<<31) | (op<<24) | (index<<16) | arg);
        for (int i = 0; i < 300; ++i) {
            step(6);
            uint32_t reply = access(Port::Core, 16);
            check((reply>>24) == 0xf5, "lost mailbox signature");
            if (((reply>>23)&1) != toggle) continue;
            uint16_t value = uint16_t(reply);
            check(bool(reply & 0x400000) == bool(error) && (!error || value == error),
                  "mailbox op " + std::to_string(op) + " index " + std::to_string(index) +
                  " returned " + std::to_string(value));
            return value;
        }
        throw std::runtime_error("mailbox command timed out");
    }

    void reset(bool fifty = false) {
        d.reset_n = d.pixel_reset_n = d.machine_reset_n = d.scanout_reset_n = 0;
        d.video_ready = d.stream_ready = 1;
        d.fpga_ddr_controller_ready = d.fpga_ddr_calibrated = 0;
        step(160);
        d.reset_n = d.pixel_reset_n = d.machine_reset_n = d.scanout_reset_n = 1;
        step(350);
        check(access(Port::Core, 0) == 0x44325a58 && access(Port::Window, 0) == 0x44325748,
              "transport/window identity");
        check(d.exec_reset && access(Port::Window, 8) == 6, "not held and drained");
        check(command(1) == 0x4546 && command(3) == 1280 && command(3, 1) == 720 &&
              command(0x12) == 1280 && command(0x20, 5) == 1, "identity, overlay or media");
        access(Port::Window, 16, true, Window::grant);
        access(Port::Window, 20, true, 0);
        access(Port::Window, 24, true, 0x10000000);
        access(Port::Window, 28, true, 7);
        access(Port::Window, 32, true, 0);
        access(Port::Window, 12, true, 1);
        step(160);
        check(access(Port::Window, 8) == 7, "grant failed");
        if (fifty) access(Port::Scanout, 12, true, 32);
        display.fifty = fifty;
    }

    void upload(const Bytes& data) {
        uint32_t crc = 0xffffffffu;
        for (uint8_t b : data) {
            crc ^= b;
            for (int i = 0; i < 8; ++i)
                crc = (crc >> 1) ^ ((crc & 1) ? 0xedb88320u : 0u);
        }
        crc = ~crc;
        command(0x21, 0, data.size());
        command(0x21, 1, data.size() >> 16);
        command(0x21, 2, crc);
        command(0x21, 3, crc >> 16);
        for (unsigned pos = 0; pos < data.size(); pos += 512) {
            unsigned n = std::min<unsigned>(512, data.size() - pos);
            command(0x22, 0, pos);
            command(0x22, 1, pos >> 16);
            command(0x22, 2, n);
            for (unsigned i = 0; i < n; i += 2)
                command(0x23, i/2, data[pos+i] | (i+1 < n ? data[pos+i+1] << 8 : 0));
        }
        command(0x24);
        check(command(0x20, 5) == 3, "unit 0 not ready");
    }

    void start() {
        command(2, 0, 1);
        step(200);
        check(!d.exec_reset, "execution did not start");
        command(0x21, 0, 8, 4); // live ROM change must fail
        d.fpga_ddr_controller_ready = 1;
        step(1000);
        check(ram.idle() && !ram.rendered && !ram.bursts, "access before LPDDR4 calibration");
        d.fpga_ddr_calibrated = 1;
    }
    void finish() {
        until([&]{return display.frames && capture.frames;}, "no complete frame");
        check(ram.bursts == 2400 && ram.rendered && !d.display_faulted, "wrong scan length or display fault");
        command(2, 0, 0);
        until([&]{return access(Port::Window, 8) == 7;}, "window did not drain", 1000);
        access(Port::Window, 12, true, 2);
        step(128);
        check(access(Port::Window, 8) == 6 && ram.idle(), "unclean window release");
        std::cout << "PASS board " << (display.fifty ? 50 : 60) << " Hz, " << ram.rendered
                  << " writes, " << ram.bursts << " scan bursts, 307200 raw and 921600 HDMI pixels\n";
    }
};

static void interrupted(const std::string& image) {
    Board board(image);
    auto& ram = board.ram;
    board.reset();
    ram.stop_aw = true;
    board.start();
    board.until([&]{return ram.aw_held && ram.w;}, "no split write", 50000);
    // Hold AW until the first eight W beats and a full 16-beat ring
    // have been accepted. Restart must drain exactly that prefix.
    board.step(200);
    check(ram.pending.size() == 8, "expected full clear burst");
    board.command(4, 0, 0x10);  // A restarts the fixed scene
    board.step(200);
    check(ram.aw_held && ram.w && board.d.audio_sample, "restart abandoned AW");
    ram.stop_aw = false;
    board.until([&]{return ram.idle();}, "write did not drain", 10000);
    board.step(200);
    check(ram.rendered == 24, "restart lost or added buffered writes");
    ram.stop_ar = true;
    board.command(4);
    board.until([&]{return ram.ar_held;}, "no stalled scanout AR");
    board.command(4, 0, 0x10);
    ram.stop_ar = false;
    board.until([&]{return ram.idle() && ram.bursts;}, "read did not drain", 1000);
    check(ram.returned == 8 && !board.capture.frames, "partial burst or spurious frame");
    ram.bursts = 0;
    ram.stop_r = true;
    board.command(4);
    board.until([&]{return board.display.amber;}, "no underrun indication");
    check(!board.capture.frames, "underrun published a partial frame");
    ram.stop_r = false;
    board.until([&]{return ram.idle() && ram.bursts == 5;}, "stalled row did not drain", 5000);
    ram.bursts = 0;
    board.finish();
}

static void failure(const std::string& image, const std::string& mode) {
    Board board(image);
    board.reset();
    auto& ram = board.ram;
    if (mode == "partial") board.upload(Bytes(11, 0));
    if (mode == "padding") board.upload(Bytes{0x20,1,0,1,0,0,0,0});
    ram.bad_b = mode == "write-error";
    ram.bad_r = mode == "read-error";
    ram.short_r = mode == "short-read";
    board.start();
    board.display.skipped = ~0u;
    board.until([&]{return board.display.red;}, "no fault indication");
    check(!board.capture.frames && ram.idle(), "fault published a frame or failed to drain");
    if (ram.bad_r || ram.short_r)
        check(ram.bursts == 1 && ram.returned == (ram.short_r ? 1u : 8u), "bad R fault handling");
    else if (!ram.bad_b) check(!ram.rendered && !ram.bursts, "malformed ROM ran");
    else check(ram.rendered && !ram.bursts, "scanout after B error");
    std::cout << "PASS board " << mode << '\n';
}

// Drive the peripheral slave through its full request and reply crossing.
struct FeedBus {
    Board& b;
    bool access(unsigned offset, bool write, uint32_t& word, unsigned mask = 15) {
        auto& d = b.d;
        b.step(19);
        while (d.clk_sys) b.tick();
        d.feed_address = offset;
        d.feed_read = !write;
        d.feed_write = write;
        d.feed_byteenable = mask;
        d.feed_writedata = word;
        d.eval();
        check(!d.feed_waitrequest, "feed stalled");
        b.tick();
        d.feed_read = d.feed_write = 0;
        d.eval();
        check(d.feed_waitrequest, "second access allowed while response pending");
        b.until([&]{return write ? d.feed_writeresponsevalid : d.feed_readdatavalid;},
                "missing feed response", 80);
        check(!d.feed_waitrequest, "access remained blocked");
        bool ok = d.feed_response == 0;
        if (!write) {
            word = d.feed_readdata;
            check(ok || !word, "failed read leaked register data");
        }
        return ok;
    }
    bool read(unsigned offset, uint32_t& word) { return access(offset, false, word); }
    bool write(unsigned offset, uint32_t word) { return access(offset, true, word); }
    uint32_t get(unsigned offset) {
        uint32_t value = 0;
        check(read(offset, value), "read rejected");
        return value;
    }
};

static void dma_faults(const std::string& path) {
    for (auto mode : {"zero", "size", "bad", "abort", "bus", "pair", "unsafe"}) {
        Board b(path);
        b.reset();
        b.start();
        b.until([&]{return b.ram.bursts>50;}, "no scanout");
        FeedBus bus{b};
        auto& w = b.capture;
        w.commands.resize(1024);
        std::string fault = mode;
        if (fault == "zero" || fault == "size") {
            check(!bus.write(20, fault == "zero" ? 0 : 0x800001), "bad count accepted");
        } else {
            if (fault == "bad") w.commands[3] = 1;
            if (fault == "unsafe") w.commands[0] = 0x80;
            w.stall = fault == "abort";
            w.corrupt = fault == "bus";
            check(bus.write(20, 128), "launch failed");
            if (fault == "pair") check(!bus.write(8, 0x120), "paired write during DMA");
            if (fault == "abort") {
                b.until([&]{return w.blocked;}, "no stalled read", 1000);
                b.command(2, 0, 0);
                b.step(600);
                check(!(b.access(Port::Window, 8)&2), "reported drained with stalled DMA");
                w.stall = false;
                b.until([&]{return w.pending;}, "read not accepted", 500);
                check(!(b.access(Port::Window, 8)&2), "reported drained with outstanding DMA");
                b.until([&]{return b.access(Port::Window, 8)==7;}, "hold drain", 1000);
                check(w.beats == 32 && !bus.get(20), "lost or published aborted read");
                continue;
            }
        }
        b.step(1000);
        check((bus.get(16)&8) && !w.pending && !bus.get(20) && !bus.get(24) &&
              w.offers <= 1, "failed to stop faulty DMA");
    }
    std::cout << "PASS DMA range, protocol, response and hold faults\n";
}

static void dma_stream(Board& b, FeedBus& bus, Bytes stream, unsigned first) {
    // Prepend one NOP to force an odd tail and an unaligned swap.
    stream.insert(stream.begin(), {0x20,1,0,0,0,0,0,0});
    auto& w = b.capture;
    w.commands = stream;
    unsigned total = stream.size()/8;
    check((bus.get(16)&512) && bus.write(20,total), "DMA unavailable");
    check((bus.get(16)&0x60f)==0x403, "doorbell state");
    unsigned frame=0;
    for (unsigned poll=0; poll<1800 && frame<4; ++poll) {
        b.step(10000);
        unsigned seq = bus.get(4);
        check((bus.get(16)&0x60f)==0x403, "DMA failed");
        if (seq==frame) continue;
        check(seq==++frame && bus.get(8)==0x31504617, "skipped swap");
        uint32_t counters[23], partition = 0;
        for (auto& value : counters) value = bus.get(12);
        for (int j=1; j<=13; ++j) partition += counters[j];
        unsigned count = 1 + (frame/2)*((total-1)/2) + (frame%2)*first;
        check(partition == counters[0] && counters[0] && counters[21]==count &&
              counters[22]==seq && !bus.get(12) && bus.get(4)==seq, "DMA swap snapshot");
    }
    check(frame==4 && !(bus.get(16)&16) && bus.get(20)==total && bus.get(24)==total &&
          2*w.beats==total+1 && w.overlap, "DMA delivery or shared access");
    b.until([&]{return b.display.frames>=5 && w.frames>=5;}, "missing DMA frames");
    check(!b.display.amber && !b.display.red &&
          b.ram.surfaces==std::vector<unsigned>({614400,0,614400,0,614400}), "DMA swap sequence");
    check(!bus.write(20,1), "second DMA on used session");
    std::cout << "PASS DMA " << total << " records in " << w.offers << " bursts and 4 swaps\n";
}

// Author a protected-mode program, independent of the private game input.
// The HPS command stream contains only the initial clear. The CPU performs
// split writeback and polls the timer and card. Queue enough swaps to
// exhaust all eight credits, then send another long clear to stall the
// producer. Every marker must still accompany its own frame.
static void application(Board& b, FeedBus& bus, const Bytes& clear, const Bytes& triangle) {
    auto& w = b.capture;
    w.commands = clear;
    w.application.resize((32<<20)+128);
    w.ring.resize(2<<20);
    auto put = [&](unsigned pos, uint32_t v) {
        for (int i=0; i<4; ++i) w.application.at(pos+i) = uint8_t(v >> (8*i));
    };
    constexpr unsigned entry = 0x10001e;
    unsigned cursor = 128+entry;
    auto byte = [&](uint8_t v) {w.application.at(cursor++) = v;};
    auto imm = [&](uint32_t v) {put(cursor,v); cursor += 4;};
    auto expect = [&](uint32_t value) {
        byte(0x3d); imm(value); // cmp eax, imm
        byte(0x74); byte(2); byte(0x0f); byte(0x0b); // je over ud2
    };
    // A compute-heavy first frame opens the spill path. Keep the
    // later loops short enough for the eight-frame window to expire.
    byte(0xb9); imm(700000);             // mov ecx,700000
    byte(0x49); byte(0x75); byte(0xfd); // dec ecx / jnz
    // Read ahead to the last byte of guest memory. The two
    // test values occupy separate 32-byte lines in the same HPS burst.
    put(128+(32<<20)-36,0xdeadbeef);
    put(128+(32<<20)-4,0xaedcbeef);
    byte(0xa1); imm((32<<20)-36); expect(0xdeadbeef);
    byte(0xa1); imm((32<<20)-4); expect(0xaedcbeef);
    byte(0xb8); imm(0xfafababe);
    byte(0xa3); imm(0x8001e);
    for (unsigned addr : {0xa1020,0xa1000,0xc2020,0xc2000,0x8001e}) {byte(0xa1); imm(addr);}
    expect(0xfafababe);
    byte(0xd9); byte(0xe8); // fld1
    byte(0xd8); byte(0xc0); // fadd st, st
    byte(0xd9); byte(0x1d); imm(0x80040); // fstp
    byte(0xa1); imm(0x80040); expect(0x40000000);
    byte(0xa1); imm(0xd0000000); // BAR status
    struct Sample {uint32_t a=0, b=0, count=0, pc=0;};
    constexpr unsigned draws=11;
    Sample reference[draws+1];
    for (unsigned frame=1; frame<=draws; ++frame) {
        byte(0xa1); imm(0x30004); expect(100+2*frame);
        auto& ref = reference[frame];
        ref.count = reference[frame-1].count;
        const Bytes& commands = frame%2==0 ? clear : triangle;
        for (unsigned off=0; off<commands.size();) {
            uint32_t addr = le32(&commands[off]), data = le32(&commands[off+4]);
            unsigned repeat = 1;
            off += 8;
            while (off<commands.size() && addr==le32(&commands[off]) && data==le32(&commands[off+4])) {
                ++repeat;
                off += 8;
            }
            if (repeat>1) repeat += 4096;
            for (unsigned k=0; k<repeat; ++k) {
                ref.a = ((ref.a<<5)|(ref.a>>27)) ^ data ^ addr;
                ref.b = ((ref.b<<11)|(ref.b>>21)) + (data ^ ((addr<<16)|(addr>>16)));
                ++ref.count;
            }
            byte(0xb9); imm(repeat); // ecx
            byte(0xbf); imm(0xd0000000+addr); // edi
            byte(0xb8); imm(data); // eax
            ref.pc = cursor-128;
            byte(0x89); byte(0x07); // mov [edi],eax
            byte(0x49); byte(0x75); byte(0xfb); // dec ecx / jne
        }
    }
    byte(0x0f); byte(0x0b); // must stop on the last swap
    put(0,0x32335846); put(4,entry); put(8,0x202); put(12,0x30);
    put(32,0x180000); put(48,0x037f); put(52,entry); put(56,cursor-128);
    put(60,0x30004); put(64,100); put(68,draws); put(72,1);
    unsigned setup = clear.size()/8;
    check((bus.get(16)&0xa00)==0xa00 && bus.write(20,0x80000000u|setup), "guest unavailable");
    unsigned frame=0;
    for (unsigned poll=0; poll<5000 && frame<draws+1; ++poll) {
        b.step(10000);
        unsigned state=bus.get(16);
        if (state&0x8000)
            throw std::runtime_error("guest trap "+std::to_string(bus.get(20))+" pc "+std::to_string(bus.get(24)));
        check((state&0x160f)==0x1403, "guest launch or memory error");
        unsigned seq=bus.get(4);
        if (seq==frame) continue;
        check(seq==++frame && bus.get(8)==0x32504623, "missing guest sample");
        uint32_t c[35];
        for (auto& v : c) v=bus.get(12);
        const auto& ref = reference[frame-1];
        check(c[21]==setup+ref.count && c[22]==seq && c[23]==seq-1 &&
              c[31]==ref.count && c[32]==ref.a && c[33]==ref.b && c[34]==ref.pc &&
              !bus.get(12) && bus.get(4)==seq, "guest snapshot mismatch");
        if (frame==draws+1) check(c[24]>c[25] && c[25]>30000 && c[26]>100 && c[27]>10 &&
                            c[29]>100 && c[30]>0, "guest execution counters");
    }
    unsigned n=setup+reference[draws].count;
    check(frame==draws+1 && (bus.get(16)&0x4010)==0x4000 && bus.get(20)==n && bus.get(24)==n &&
          w.guestReads>10 && w.guestWrites>=2 && w.spills>0 && w.refills==w.spills, "guest memory or final drain");
    b.until([&]{return b.display.frames>=draws+2 && w.frames>=draws+2;}, "missing guest frames");
    check(!b.display.amber && !b.display.red, "guest display failed");
    b.command(2,0,0);
    b.until([&]{return b.access(Port::Window,8)==7;}, "guest did not release its window",1000);
    std::cout << "PASS IA-32 application " << reference[draws].count << " writes, " << w.spills << " spill blocks, " << draws << " swaps, "
              << w.guestReads << " reads, " << w.guestWrites << " writebacks\n";
}

static void live(const std::string& path, bool fifty, const std::string& mode) {
    auto dir = path.substr(0, path.find_last_of('/')+1);
    auto clear = load_file(dir+"clear.sst"), triangle = load_file(dir+"triangle.sst");
    if (fifty) clear=load_file(dir+"tile.sst");
    Board b(path);
    Frame second(dir+(fifty?"tile.ppm":"clear.ppm"));
    b.other = &second;
    b.reset(fifty);
    FeedBus bus{b};
    check(bus.get(0)==sst1::identity && bus.get(4)==0, "feed active in reset");
    uint32_t rejected = ~0u;
    check(!bus.access(0, false, rejected, 1) && !rejected, "partial read exposed identity");
    b.start();
    b.until([&]{return b.ram.bursts>50;}, "no scanout");
    check(bus.get(4)==2048, "wrong initial credit");
    if (mode=="application") return application(b,bus,clear,triangle);
    Bytes stream;
    for (int n=0; n<2; ++n) {
        stream.insert(stream.end(),clear.begin(),clear.end());
        stream.insert(stream.end(),triangle.begin(),triangle.end());
    }
    if (mode=="dma") return dma_stream(b,bus,stream,clear.size()/8);
    sst1::Producer<FeedBus> feeder(bus);
    size_t i=0, full=0, pauses=0;
    while (i<stream.size()) {
        size_t sent;
        check(feeder.post(stream.data()+i,stream.size()-i,sent), "live upload failed");
        if (!i) check(sent==std::min<size_t>(16384,stream.size()), "wrong prefill");
        if (!sent) ++full;
        i+=sent;
        if (!sent || i==16384) {
            b.step(50000); // 250 us interruption
            check(++pauses<600,"producer stuck");
        }
    }
    bool idle=false;
    for (int n=0;n<800 && !idle;++n) {
        b.step(25000);
        check(feeder.drained(idle),"producer fault");
    }
    check(idle && (fifty ? b.texture.overlap && b.texture.writes && b.texture.reads : full!=0) && bus.get(4)==2048 && bus.get(24)==stream.size()/8, "bad delivery count");
    check(bus.get(8)==0x31504617, "missing performance snapshot");
    uint32_t counters[23], partition = 0;
    for (auto& value : counters) value = bus.get(12);
    for (int j=1; j<=13; ++j) partition += counters[j];
    check(partition == counters[0] && counters[0] && counters[17] && counters[21]==stream.size()/8 &&
          counters[22]==4 && !bus.get(12), "inconsistent performance snapshot");
    b.until([&]{return b.display.frames>=5 && b.capture.frames>=5;}, "missing live frames");
    check(!b.display.amber && !b.display.red && b.ram.overlap &&
          b.ram.surfaces==std::vector<unsigned>({614400,0,614400,0,614400}), "live swap sequence");
    if (fifty) {
        b.until([&]{return b.ram.bursts>5*2400+200;}, "no active row");
        auto post = [&](unsigned a, unsigned v) {
            check(bus.write(8,a) && bus.write(12,v), "front write rejected");
        };
        check(bus.get(16)&64, "missing front interlock capability");
        unsigned before = b.ram.rendered;
        post(0x110,0x201);
        post(0x118,640);
        post(0x11c,480);
        post(0x148,0);
        post(0x524,0);
        check(bus.get(16)&256, "missing front triangle support");
        post(0x104,2);
        post(0x148,0xff0000);
        post(8,0); post(12,0); post(16,32); post(20,0); post(24,0); post(28,32);
        post(0x480,0);
        post(0x114,0);
        post(0x432100,0x07e0f800);
        b.until([&]{return b.display.frames==6 && b.capture.frames==6;}, "torn front frame");
        check(b.ram.rendered==before, "front write during active scanout");
        b.display.skipped=6*2400;
        std::fill(b.frame.rgb.begin(),b.frame.rgb.end(),0);
        b.frame.rgb[0]=255;
        b.frame.rgb[3*(100*640+128)]=255;
        b.frame.rgb[3*(100*640+129)+1]=255;
        b.until([&]{return b.display.frames==7 && b.capture.frames==7;}, "front never resumed");
        check(!b.display.amber && !b.display.red && b.ram.rendered==before+19202 &&
              b.ram.first==614400 && !(bus.get(16)&16), "front clear or LFB drain");
        check(bus.get(16)&128, "missing packed depth capability");
        post(0x214,0xd8);
        post(0x114,0x8f);
        post(0x52be3c,0x1234abcd);
        post(0x214,0xa8);
        b.until([&]{return b.ram.rendered==before+19203 && !(bus.get(16)&16);}, "depth probe drain");
        constexpr unsigned at = 1228800 + 2*(599*832+798);
        check(b.ram.bytes.at(at)==0xcd && b.ram.bytes.at(at+1)==0xab &&
              b.ram.bytes.at(at+2)==0x34 && b.ram.bytes.at(at+3)==0x12, "depth AXI address or lanes");
        check(bus.write(8,0x528) && !bus.write(12,0), "aliased immediate swap");
    } else {
        check(bus.write(8,0x128) && !bus.write(12,0), "immediate swap");
    }
    check((bus.get(16)&8) && !bus.get(4), "missing protocol error");
    check(!feeder.drained(idle),"sticky fault not detected");
    b.command(4,0,16);
    b.step(100);
    check(!bus.get(20) && !bus.get(24) && !bus.get(4) && !(bus.get(16)&15),"hold did not clear stream");
    std::cout << "PASS live " << (fifty?50:60) << " Hz: " << i/8
              << " writes, " << full << " full polls, initial five native and HDMI frames\n";
}

int main(int argc, char** argv) try {
    check(argc == 3 || argc == 4, "usage: board FRAME.ppm [built-in|faults|FILE.sst] [50|60]");
    if (argc == 4) check(std::string(argv[3]) == "50" || std::string(argv[3]) == "60", "bad video rate");
    std::string image = argv[1], mode = argv[2];
    if (mode == "live" || mode == "dma" || mode == "application") {
        live(image, argc == 4 && std::string(argv[3]) == "50", mode);
    } else if (mode == "faults") {
        dma_faults(image);
        interrupted(image);
        for (auto test : {"partial", "padding", "write-error", "read-error", "short-read"})
            failure(image, test);
    } else {
        Board board(image);
        board.reset(argc == 4 && std::string(argv[3]) == "50");
        if (mode != "built-in") board.upload(load_file(mode));
        board.start();
        board.finish();
    }
    return 0;
} catch (const std::exception& e) {
    std::cerr << "SST-1 board: " << e.what() << '\n';
    return 1;
}
