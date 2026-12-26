// SPDX-License-Identifier: GPL-3.0-or-later
// cdi_slave as the CDI 490's system ROM uses it: queries and their replies,
// pointer packets in Philips' absolute and relative coordinate formats, and the CD drive's
// channel passed through.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_slave.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>
#include <vector>

namespace {

int failures = 0;

void equal(const std::string &name, uint32_t got, uint32_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %08x, want %08x\n", name.c_str(), got, want);
        ++failures;
    }
}

constexpr unsigned WRITE = 0, READ = 4, STATUS = 8, ISR = 12, IMR = 13, MODE = 14;
constexpr unsigned RRDY = 0x40, TFULL = 0x02, TEMTY = 0x01;
constexpr unsigned REST = 1u << 20;        // clocks between a port's packets

struct Part {
    Vcdi_slave top;
    uint64_t clocks = 0;
    void clock() {
        top.eval();
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++clocks;
    }
    Part() {
        top.pal = 1;
        top.pointer_offscreen = 3;
        top.reset = 1;
        clock();
        top.reset = 0;
        write(MODE, 0x8f);                 // as the ROM's first access does
    }
    uint8_t access(unsigned rs, bool we, uint8_t data = 0) {
        top.cs = 1;
        top.we = we;
        top.rs = rs;
        top.wdata = data;
        unsigned waited = 0;
        do { clock(); ++waited; } while (!top.ack && waited < 8);
        if (!top.ack) { std::printf("FAIL no acknowledge at register %u\n", rs); ++failures; }
        const uint8_t got = top.rdata;
        top.cs = 0;
        top.we = 0;
        clock();
        return got;
    }
    uint8_t read(unsigned rs) { return access(rs, false); }
    void write(unsigned rs, uint8_t data) { access(rs, true, data); }
    uint32_t four(unsigned ch) {           // a packet, read back to back as the ROM does
        uint32_t got = 0;
        for (int n = 0; n < 4; ++n) got = got << 8 | read(READ + ch);
        return got;
    }
    bool wait_irq(unsigned limit) {
        for (unsigned n = 0; n < limit && !top.irq; ++n) clock();
        return top.irq;
    }
    void point(unsigned port, unsigned x, unsigned y, unsigned buttons, bool off) {
        top.pointer_x = (top.pointer_x & ~(0xffffu << 16 * port)) | x << 16 * port;
        top.pointer_y = (top.pointer_y & ~(0xffffu << 16 * port)) | y << 16 * port;
        top.pointer_buttons = (top.pointer_buttons & ~(3u << 2 * port)) | buttons << 2 * port;
        top.pointer_offscreen = (top.pointer_offscreen & ~(1u << port)) | unsigned(off) << port;
    }
    void move(unsigned port, int dx, int dy) {
        top.pointer_dx = uint32_t(uint16_t(dx)) << 16 * port;
        top.pointer_dy = uint32_t(uint16_t(dy)) << 16 * port;
        top.pointer_move = 1u << port;
        clock();
        top.pointer_move = 0;
    }
};

// The ROM's own arithmetic on an absolute packet, to say where it would put the pointer.
struct Seen { unsigned x, y, buttons; };
Seen as_the_rom(uint32_t packet) {
    const unsigned b0 = packet >> 24, b1 = packet >> 16 & 0xff, b2 = packet >> 8 & 0xff, b3 = packet & 0xff;
    const unsigned x = (b0 & 0xf) << 6 | (b2 & 0x3f), y = (b1 & 0xf) << 6 | (b3 & 0x3f);
    return {x * 0x2ff / 0x3ff, y * 0x22f / 0x3ff, (b0 >> 5 & 1) | (b0 >> 4 & 1) << 1 | (b1 >> 5 & 1) << 15};
}

void queries() {
    Part part;
    equal("reset: nothing for the host, no interrupt", (part.read(ISR) & 0xaa) | part.top.irq, 0);
    part.write(WRITE + 2, 0xf6);
    for (int n = 0; n < 8; ++n) part.clock();
    equal("query: without the mask the reply waits and does not interrupt", part.top.irq, 0);
    equal("query hF6 at 50 Hz: hA5, the query, 2, 0", part.four(2), 0xa5f60200);
    equal("query: the channel is empty after four bytes", part.read(ISR) & 0x20, 0);
    part.top.pal = 0;
    part.write(IMR, 0x20);
    part.write(WRITE + 2, 0xf6);
    equal("query: with the mask the reply interrupts", part.wait_irq(16), 1);
    equal("query hF6 at 60 Hz: the value is 1", part.four(2), 0xa5f60100);
    equal("query: the interrupt goes when the reply is read", part.top.irq, 0);
    part.write(WRITE + 2, 0xf0);
    part.wait_irq(16);
    equal("query hF0: the release number, 5.0", part.four(2), 0xa5f05000);

    // The ROM's driver reads three bytes; its handler then drops the fourth.
    part.write(WRITE + 2, 0xf1);
    part.wait_irq(16);
    for (int n = 0; n < 3; ++n) part.read(READ + 2);
    equal("reply: after three bytes the fourth still interrupts", part.top.irq, 1);
    part.write(WRITE + 2, 0xf4);
    for (int n = 0; n < 16; ++n) part.clock();
    equal("reply: the next waits for it", part.read(READ + 2), 0x00);
    part.wait_irq(16);
    equal("reply: and then comes whole", part.four(2), 0xa5f40000);

    part.write(WRITE + 2, 0x8f);
    part.write(WRITE + 2, 0x91);
    for (int n = 0; n < 16; ++n) part.clock();
    equal("a command that is no query is taken and not answered",
          (part.read(STATUS + 2) & (TFULL | TEMTY)) == TEMTY && !(part.read(ISR) & 0x20), 1);

    // Boot's bytes on A and B, each after one look at TFULL, with no timeout.
    bool never_full = true;
    for (int n = 0; n < 9; ++n) {
        never_full = never_full && !(part.read(STATUS + 0) & TFULL);
        part.write(WRITE + 0, uint8_t(0x80 + n));
        never_full = never_full && !(part.read(STATUS + 1) & TFULL);
        part.write(WRITE + 1, uint8_t(n));
    }
    equal("channels A and B: every byte is taken at once", never_full, 1);

    // FCLR drops a reply that is waiting.
    for (int n = 0; n < 3; ++n) part.read(READ + 2);
    part.write(WRITE + 2, 0xf6);
    part.write(MODE, 0xcf);
    part.write(MODE, 0x8f);
    for (int n = 0; n < 16; ++n) part.clock();
    equal("FCLR: nothing is left to send", part.read(ISR) & 0x20, 0);
}

void pointers() {
    Part part;
    part.point(0, 0x8000, 0x4000, 0, false);
    for (unsigned n = 0; n < 64; ++n) part.clock();
    equal("pointer: nothing is sent to a host that has not set the mask", part.read(ISR) & 0x0a, 0);
    part.write(IMR, 0x08);
    equal("pointer: the first packet comes when the driver sets its mask", part.wait_irq(16), 1);
    equal("pointer: and is channel B's, the ROM's `ptr`", part.read(ISR) & 0x0a, 0x08);
    uint32_t packet = part.four(1);
    equal("pointer: an absolute packet, pen down, X h200 and Y h100", packet, 0x48240080);
    Seen seen = as_the_rom(packet);
    equal("pointer: where the ROM's arithmetic puts it", seen.x << 16 | seen.y, (0x200u * 0x2ff / 0x3ff) << 16 | (0x100 * 0x22f / 0x3ff));
    equal("pointer: the interrupt goes with the packet", part.top.irq, 0);

    // A move inside the rest is not sent until the rest is over, and then as it is now.
    const uint64_t from = part.clocks;
    part.point(0, 0xffff, 0xffff, 1, false);
    for (unsigned n = 0; n < 1000; ++n) part.clock();
    part.point(0, 0xffc0, 0x0000, 2, false);
    equal("pointer: the next packet waits", part.top.irq, 0);
    part.wait_irq(REST + 64);
    equal("pointer: about 2^20 clocks", part.clocks - from > REST - 64 && part.clocks - from < REST + 64, 1);
    packet = part.four(1);
    seen = as_the_rom(packet);
    equal("pointer: the right edge, the top, the secondary button", packet, 0x5f203f80);
    equal("pointer: as the ROM reads it", seen.x << 16 | seen.y, 0x2ffu << 16);
    equal("pointer: its buttons there, with the pen's bit", seen.buttons, 0x8002);

    for (unsigned n = 0; n < REST + 64; ++n) part.clock();
    equal("pointer: nothing while nothing changes", part.top.irq, 0);
    part.point(0, 0x1234, 0x5678, 2, true);
    part.wait_irq(64);
    packet = part.four(1);
    equal("pointer: off the picture: pen up, the last position", packet, 0x5f003f80);
    for (unsigned n = 0; n < REST + 64; ++n) part.clock();
    part.point(0, 0x4321, 0x8765, 2, true);
    for (unsigned n = 0; n < 64; ++n) part.clock();
    equal("pointer: a move off the picture is not sent", part.top.irq, 0);
    part.point(0, 0x4321, 0x8765, 3, true);
    part.wait_irq(64);
    equal("pointer: a button off the picture is", part.four(1), 0x7f003f80);

    // The second port is channel A and independent of the first.
    part.write(IMR, 0x0a);
    for (unsigned n = 0; n < 64; ++n) part.clock();
    equal("pointer: a port off the picture since reset sends nothing", part.read(ISR) & 0x0a, 0);
    part.point(1, 0x0040, 0xffff, 1, false);
    part.wait_irq(64);
    equal("pointer: port 2 is channel A", part.read(ISR) & 0x0a, 0x02);
    equal("pointer: port 2's own state", part.four(0), 0x602f01bf);
    equal("pointer: port 1 said nothing meanwhile", part.read(ISR) & 0x08, 0);

    // A reply and both pointers due at once: each comes whole on its own channel.
    part.write(IMR, 0x2a);
    for (unsigned n = 0; n < REST; ++n) part.clock();
    part.point(0, 0, 0, 0, false);
    part.point(1, 0, 0, 0, false);
    part.write(WRITE + 2, 0xf6);
    for (unsigned n = 0; n < 32; ++n) part.clock();
    equal("together: all three have a packet", part.read(ISR) & 0x2a, 0x2a);
    equal("together: the reply", part.four(2), 0xa5f60200);
    equal("together: port 1", part.four(1), 0x40200080);
    equal("together: port 2", part.four(0), 0x40200080);
}

// The ROM's own arithmetic on a relative packet (bit 7 of the fourth byte clear).
struct Moved { int x, y; unsigned buttons; bool relative; };
Moved as_the_rom_moves(uint32_t packet) {
    const unsigned b0 = packet >> 24, b1 = packet >> 16 & 0xff, b2 = packet >> 8 & 0xff;
    return {int8_t((b0 & 3) << 6 | (b1 & 0x3f)), int8_t((b0 & 0xc) << 4 | (b2 & 0x3f)), (b0 >> 5 & 1) | (b0 >> 4 & 1) << 1,
            (b0 & 0xc0) == 0x40 && !(packet & 0x80)};
}

void relative() {
    constexpr unsigned REL = 750000;       // clocks between a relative device's packets
    for (unsigned port = 0; port < 2; ++port) {
        const std::string p = port ? "relative, port 2: " : "relative, port 1: ";
        const unsigned ch = !port, mask = port ? 0x02 : 0x08;
        Part part;
        part.top.pointer_relative = 3;
        part.move(port, 50, 50);
        part.write(IMR, uint8_t(mask));
        for (unsigned n = 0; n < 64; ++n) part.clock();
        equal(p + "a movement before the host listens is lost", part.top.irq, 0);
        part.move(port, -3, 100);
        equal(p + "a movement is sent", part.wait_irq(16), 1);
        const uint64_t from = part.clocks;
        const uint32_t packet = part.four(ch);
        equal(p + "its packet, -3 across and 100 down", packet, 0x473d2400);
        Moved got = as_the_rom_moves(packet);
        equal(p + "as the ROM reads it", got.relative && got.x == -3 && got.y == 100 && got.buttons == 0, 1);

        // Movements in the rest are added up, and one too long for a packet goes on in the next.
        for (int n = 0; n < 5; ++n) part.move(port, 60, -40);
        for (unsigned n = 0; n < 1000; ++n) part.clock();
        equal(p + "the next packet waits", part.top.irq, 0);
        int x = 0, y = 0;
        unsigned packets = 0;
        uint64_t second = 0;
        while (part.wait_irq(REL + 64)) {
            if (!packets++) second = part.clocks;
            got = as_the_rom_moves(part.four(ch));
            x += got.x;
            y += got.y;
        }
        equal(p + "40 packets a second", second - from > REL - 64 && second - from < REL + 64, 1);
        equal(p + "300 across in three packets, nothing lost", packets == 3 && x == 300 && y == -200, 1);

        // A click shorter than the rest: the press and then the release.
        part.move(port, 1, 0);
        part.wait_irq(16);
        part.four(ch);
        part.top.pointer_buttons = 1u << 2 * port;
        for (unsigned n = 0; n < 1000; ++n) part.clock();
        part.top.pointer_buttons = 0;
        part.wait_irq(REL + 64);
        got = as_the_rom_moves(part.four(ch));
        equal(p + "a click within the rest is sent, still", got.buttons == 1 && got.x == 0 && got.y == 0, 1);
        part.wait_irq(REL + 64);
        equal(p + "and its release after it", part.four(ch), 0x40000000);
        for (unsigned n = 0; n < REL + 64; ++n) part.clock();
        equal(p + "nothing while nothing changes", part.top.irq, 0);

        // Held for several packets' time: one packet for the press, one for the release.
        part.top.pointer_buttons = 2u << 2 * port;
        part.wait_irq(16);
        equal(p + "button 2", part.four(ch), 0x50000000);
        equal(p + "held, it is sent once", part.wait_irq(2 * REL), 0);
        part.top.pointer_buttons = 0;
        part.wait_irq(16);
        equal(p + "and its release", part.four(ch), 0x40000000);
    }
}

void drive() {
    Part part;
    part.write(IMR, 0x80);
    for (uint8_t byte : {0xb0, 0x00, 0x00, 0x01}) {
        part.top.drive_wdata = byte;
        part.top.drive_send = 1;
        part.clock();
    }
    part.top.drive_send = 0;
    part.clock();
    equal("drive: its packet interrupts the host on channel D", part.top.irq && (part.read(ISR) & 0x80), 1);
    equal("drive: and is read there", part.four(3), 0xb0000001);
    equal("drive: the slave sees it read", part.top.drive_sent, 1);
    part.write(WRITE + 3, 0xc1);
    part.top.eval();
    equal("drive: the host's byte waits for it", part.top.drive_ready && part.top.drive_rdata == 0xc1, 1);
    part.top.drive_take = 1;
    part.clock();
    part.top.drive_take = 0;
    part.clock();
    equal("drive: until it takes it", part.top.drive_ready, 0);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    queries();
    pointers();
    relative();
    drive();
    if (failures) {
        std::printf("cdi_slave: %d failures\n", failures);
        return 1;
    }
    std::printf("cdi_slave: PASS\n");
    return 0;
}
