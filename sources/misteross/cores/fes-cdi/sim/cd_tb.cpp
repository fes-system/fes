// SPDX-License-Identifier: GPL-3.0-or-later
// The CD path as the CDI 490's system ROM drives it: packets to the drive
// stand-in through the slave's channel D, the table of contents and sectors
// arriving in the MCD221's buffers with their flags and interrupt, and a
// sector taken out by DMA. The disc is this bench's own.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_cd_top.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <string>
#include <vector>

namespace {

int failures = 0;

void equal(const std::string &name, uint64_t got, uint64_t want) {
    if (got == want) std::printf("PASS %s\n", name.c_str());
    else {
        std::printf("FAIL %s: got %llx, want %llx\n", name.c_str(), (unsigned long long)got, (unsigned long long)want);
        ++failures;
    }
}

constexpr unsigned IER = 0x2584, ISR = 0x2586, BMAN = 0x2594, CCR = 0x2596, APCR = 0x25a6, ASTAT = 0x25aa, DMACTL = 0x25c2, IDR = 0x25c4;
constexpr unsigned DATA0 = 0x1200, Q0 = 0x1b24, DATA1 = 0x1bc2, Q1 = 0x24e6;
constexpr unsigned FRAME = 6000;

uint8_t bcd(unsigned v) { return uint8_t(v / 10 << 4 | v % 10); }
// Byte i of the disc's frame n (from 00:02:00): sync, header, then a pattern.
uint8_t disc_byte(unsigned n, unsigned i) {
    const unsigned abs = n + 150;
    if (i < 12) return i == 0 || i == 11 ? 0x00 : 0xff;
    if (i == 12) return bcd(abs / 4500);
    if (i == 13) return bcd(abs / 75 % 60);
    if (i == 14) return bcd(abs % 75);
    if (i == 15) return 0x02;
    return uint8_t(n * 7 + i * 3 + (i >> 8));
}

struct Part {
    Vcdi_cd_top top;
    uint64_t clocks = 0;
    int feed = -1;
    unsigned feed_frame = 0, asked = 0;
    void clock() {
        top.media_valid = 0;
        if (feed >= 0) {
            top.media_valid = 1;
            top.media_data = disc_byte(feed_frame, unsigned(feed));
            if (++feed == 2352) feed = -1;
        }
        top.eval();
        if (top.media_req) { feed = 0; feed_frame = top.media_frame; ++asked; }
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++clocks;
    }
    Part(bool disc = true, unsigned frames = 1000) {
        top.disc_present = disc;
        top.disc_frames = frames;
        top.disc_leadout = 0x001525;
        top.reset = 1;
        clock();
        top.reset = 0;
        slave_write(14, 0x8f);
        slave_write(13, 0x80);
    }
    uint8_t slave(unsigned rs, bool we, uint8_t data) {
        top.s_cs = 1; top.s_we = we; top.s_rs = rs; top.s_wdata = data;
        do clock(); while (!top.s_ack);
        const uint8_t got = top.s_rdata;
        top.s_cs = top.s_we = 0;
        clock();
        return got;
    }
    void slave_write(unsigned rs, uint8_t data) { slave(rs, true, data); }
    uint16_t ciap(unsigned at, bool we, uint16_t data = 0) {
        top.c_cs = 1; top.c_we = we; top.c_addr = at >> 1; top.c_wdata = data;
        do clock(); while (!top.c_ack);
        const uint16_t got = top.c_rdata;
        top.c_cs = top.c_we = 0;
        clock();
        return got;
    }
    uint16_t read(unsigned at) { return ciap(at, false); }
    void write(unsigned at, uint16_t data) { ciap(at, true, data); }
    void send(uint32_t packet) {
        for (int n = 3; n >= 0; --n) slave_write(3, uint8_t(packet >> 8 * n));
    }
    // The next packet from the drive, 0 if none comes within the limit.
    uint32_t packet(unsigned limit = 200) {
        for (unsigned n = 0; n < limit && !top.s_irq; ++n) clock();
        if (!top.s_irq) return 0;
        for (int n = 0; n < 8; ++n) clock();
        uint32_t got = 0;
        for (int n = 0; n < 4; ++n) got = got << 8 | slave(7, false, 0);
        return got;
    }
    uint32_t ask(uint32_t command) { send(command); return packet(); }
    bool interrupt(unsigned limit) {
        for (unsigned n = 0; n < limit && !top.c_irq; ++n) clock();
        return top.c_irq;
    }
    void start(uint32_t command) {             // as the ROM starts a read or a TOC read
        write(CCR, 0x0100); write(CCR, 0x7000); write(CCR, 0x00c4);
        send(command);
    }
    // Words by DMA, as the 68070's channel 1 would take or give them.
    std::vector<uint16_t> dma(unsigned at, unsigned words, bool out, uint16_t give = 0) {
        std::vector<uint16_t> got;
        write(DMACTL, uint16_t(0x4000 | (out ? 0x2000 : 0) | at >> 1));
        for (unsigned n = 0; n < words && top.dma_req; ++n) {
            top.dma_ack = 1;
            top.dma_rdata = uint16_t(give + n);
            clock();
            top.dma_dtc = 1;
            top.dma_done = n == words - 1;
            top.eval();
            got.push_back(top.dma_wdata);
            clock();
            top.dma_ack = top.dma_dtc = top.dma_done = 0;
            clock();
        }
        return got;
    }
};

void status() {
    Part part;
    equal("MCD221: the identification register", part.read(IDR), 0xcd02);
    equal("audio: ASTAT at reset", part.read(ASTAT), 0x0400);
    part.write(IER, 0x0008);
    part.write(APCR, 0x0142);
    equal("audio: a start command does not interrupt", part.top.c_irq, 0);
    part.write(APCR, 0x00a0);
    equal("audio: asked for its interrupt, the audio processor gives it", part.top.c_irq, 1);
    equal("audio: ISR bit 3, with ASTAT bit 7", uint32_t(part.read(ISR)) << 16 | part.read(ASTAT), 0x00080480);
    part.write(IER, 0x0000);
    equal("drive: status with a disc in and the tray shut", part.ask(0xb0000000), 0xb0000205);
    equal("drive: the disc's start", part.ask(0xb1000000), 0xb1000200);
    equal("drive: one disc in a tray", part.ask(0xb2000000), 0xb2100100);
    equal("drive: opening the tray reports it, unasked", part.ask(0xa6000000), 0xb0000001);
    equal("drive: it is open", part.top.tray_open, 1);
    part.start(0xe1000216);
    equal("drive: no reading with the tray open", part.ask(0xb0000000), 0xb0000001);
    equal("drive: closing it", part.ask(0xa7000000), 0xb0000205);
    Part empty(false);
    equal("drive: status with no disc", empty.ask(0xb0000000), 0xb0000000);
}

void reading() {
    Part part;
    part.write(IER, 0x0005);
    part.start(0xe1000216);                    // 00:02:16, the disc label's frame
    equal("read: status while going there", part.ask(0xb0000000), 0xb000020f);
    equal("read: no frame yet", part.top.c_irq | part.read(BMAN), 0);
    equal("read: arriving is reported, unasked", part.packet(4 * FRAME), 0xb000020e);
    equal("read: the next status is the plain one", part.ask(0xb0000000), 0xb0000205);
    equal("read: a frame interrupts", part.interrupt(2 * FRAME), 1);
    const uint64_t first = part.clocks;
    equal("read: ISR has the sector's bit and the Q bit", part.read(ISR), 0x0005);
    equal("read: reading ISR clears it and the interrupt", part.read(ISR) | part.top.c_irq, 0);
    equal("read: BMAN flags data buffer 0 and Q buffer 0", part.read(BMAN), 0x0014);
    equal("read: the buffer starts at the header, the sync gone", uint32_t(part.read(DATA0)) << 16 | part.read(DATA0 + 2), 0x00021602);
    bool same = true;
    for (unsigned i = 4; i < 2340; i += 2)
        same = same && part.read(DATA0 + i) == (disc_byte(16, 12 + i) << 8 | disc_byte(16, 13 + i));
    equal("read: all 2340 bytes of the sector", same, 1);
    equal("read: Q, control and track and index", uint32_t(part.read(Q0)) << 8 | part.read(Q0 + 2) >> 8, 0x410101);
    equal("read: Q, the time in the track", uint32_t(part.read(Q0 + 2) & 0xff) << 16 | part.read(Q0 + 4), 0x000016);
    equal("read: Q, the time on the disc", uint32_t(part.read(Q0 + 6)) << 16 | part.read(Q0 + 8), 0x00000216);

    // The ROM's transfer of a form 1 sector's 2048 bytes: DMACTL h6906, 1024 words.
    const std::vector<uint16_t> got = part.dma(DATA0 + 12, 1024, true);
    same = got.size() == 1024;
    for (unsigned n = 0; same && n < 1024; ++n) same = got[n] == (disc_byte(16, 24 + 2 * n) << 8 | disc_byte(16, 25 + 2 * n));
    equal("DMA: 1024 words from the data buffer, in order", same, 1);
    equal("DMA: the request ends with DONE", part.top.dma_req, 0);
    part.write(BMAN, 0x000c);
    equal("BMAN: a written one clears a data flag, as the ROM does after a sector", part.read(BMAN), 0x0010);
    part.write(BMAN, 0x0030);

    equal("read: the next frame comes", part.interrupt(2 * FRAME), 1);
    equal("read: a frame time after the first", part.clocks - first, FRAME);
    equal("read: in the other buffers", part.read(BMAN), 0x0028);
    equal("read: and is the next sector", uint32_t(part.read(DATA1)) << 16 | part.read(DATA1 + 2), 0x00021702);
    equal("read: with its own Q", uint32_t(part.read(Q1 + 6)) << 16 | part.read(Q1 + 8), 0x00000217);
    part.read(ISR);
    part.write(BMAN, 0x003c);

    // A new place to go to, sent while a frame is on its way out and as one ends.
    for (unsigned at = 0; at < 2; ++at) {
        part.interrupt(2 * FRAME);
        part.read(ISR);
        part.write(BMAN, 0x003c);
        while (part.feed != (at ? 2351 : 1000)) part.clock();
        part.send(0xe1000400 + at);
        part.packet(200);
        equal("seek during a frame: arriving", part.packet(5 * FRAME), 0xb000020e);
        part.read(ISR);
        part.write(BMAN, 0x003c);
        part.interrupt(2 * FRAME);
        const unsigned data = part.read(BMAN) & 4 ? DATA0 : DATA1;
        equal("seek during a frame: the first sector is the one asked for", uint32_t(part.read(data)) << 16 | part.read(data + 2), 0x00040002 + (at << 8));
        part.read(ISR);
        part.write(BMAN, 0x003c);
    }

    // Hold and go on.
    part.send(0xc3000000);
    equal("hold: no frames", part.interrupt(3 * FRAME), 0);
    part.send(0xc1000000);
    equal("go on: frames again", part.interrupt(2 * FRAME), 1);
    part.read(ISR);

    // Decoding off: the drive goes on, the chip takes nothing.
    part.write(CCR, 0x0100);
    part.write(BMAN, 0x003c);
    const unsigned asked = part.asked;
    equal("CCR h0100: no more interrupts", part.interrupt(3 * FRAME), 0);
    equal("CCR h0100: no flags, though the drive went on", part.read(BMAN) == 0 && part.asked > asked, 1);
    part.send(0xc2000000);
    for (unsigned n = 0; n < 2 * FRAME; ++n) part.clock();
    const unsigned stopped = part.asked;
    for (unsigned n = 0; n < 3 * FRAME; ++n) part.clock();
    equal("stop: the drive asks for no more frames", part.asked, stopped);

    // Memory to chip, as the ROM fills an ADPCM buffer; the words are held.
    part.dma(0x0000, 4, false, 0x1230);
    equal("DMA: words into the chip", uint32_t(part.read(0x0000)) << 16 | part.read(0x0006), 0x12301233);
    part.write(0x26a0, 0xbeef);
    equal("a downloaded word is held", part.read(0x26a0), 0xbeef);
}

void contents() {
    Part part(true, 18);
    part.write(IER, 0x0004);
    part.start(0xc0000000);
    equal("TOC: status while going to the lead-in", part.ask(0xb0000000), 0xb000020f);
    equal("TOC: arriving", part.packet(4 * FRAME), 0xb000020e);
    uint32_t points[4];
    bool q_only = true;
    for (int n = 0; n < 4; ++n) {
        part.interrupt(2 * FRAME);
        q_only = q_only && part.read(ISR) == 0x0004;
        const unsigned q = part.read(BMAN) & 0x10 ? Q0 : Q1;
        q_only = q_only && (part.read(BMAN) & 0x0c) == 0 && part.read(q) == 0x4100;
        points[n] = uint32_t(part.read(q + 2) >> 8) << 24 | uint32_t(part.read(q + 6) & 0xff) << 16 | part.read(q + 8);
        part.write(BMAN, 0x0030);
    }
    equal("TOC: Q frames alone, track 0", q_only, 1);
    equal("TOC: point A0, first track 1, a CD-i disc", points[0], 0xa0011000);
    equal("TOC: point A1, last track 1", points[1], 0xa1010000);
    equal("TOC: point A2, the lead-out", points[2], 0xa2001525);
    equal("TOC: point 01, the track's start", points[3], 0x01000200);
    equal("TOC: no frame was asked of the disc", part.asked, 0);

    // The last frame of an 18-frame track, then past its end.
    part.write(CCR, 0x0100);
    part.write(IER, 0x0005);
    part.start(0xe1000217);
    part.packet(200);
    part.packet(4 * FRAME);
    part.interrupt(2 * FRAME);
    equal("end: the last sector", (part.read(ISR) << 16 | part.read(DATA0)) & 0xfffff, 0x50002);
    part.write(BMAN, 0x003c);
    part.interrupt(2 * FRAME);
    equal("end: past it, Q alone", part.read(ISR), 0x0004);
    equal("end: with the lead-out's track number", part.read(Q1) << 8 | part.read(Q1 + 2) >> 8, 0x41aa01);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    status();
    reading();
    contents();
    if (failures) {
        std::printf("cdi_cd: %d failures\n", failures);
        return 1;
    }
    std::printf("cdi_cd: PASS\n");
    return 0;
}
