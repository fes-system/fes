// SPDX-License-Identifier: GPL-3.0-or-later
// The CD path as the CDI 490's system ROM drives it: packets to the drive
// stand-in through the slave's channel D, the table of contents and sectors
// arriving in the MCD221's buffers with their flags and interrupt, and a
// sector taken out by DMA. The disc is this bench's own. Its audio sectors
// played through the ADPCM buffers, against the decoder restated here from
// Philips' US patent 5,483,619 with the core's CHOICEs.
//
// Prints PASS <name> or FAIL <name>: <detail> per check; exits 1 on a failure.
#include "Vcdi_cd_top.h"
#include "verilated.h"

#include <algorithm>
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

constexpr unsigned IER = 0x2584, ISR = 0x2586, TACS = 0x2588, BMAN = 0x2594, CCR = 0x2596, APCR = 0x25a6, ASTAT = 0x25aa, DMACTL = 0x25c2, IDR = 0x25c4,
                   ASHDW = 0x259a, APOS = 0x25b4, TCM1 = 0x258c, ACM2 = 0x2590, FILE_NO = 0x2592;
constexpr unsigned DATA0 = 0x1200, Q0 = 0x1b24, DATA1 = 0x1bc2, Q1 = 0x24e6;
constexpr unsigned FRAME = 12000;

uint8_t bcd(unsigned v) { return uint8_t(v / 10 << 4 | v % 10); }
uint32_t mix(uint32_t v) {
    v ^= v >> 16; v *= 0x7feb352d; v ^= v >> 15; v *= 0x846ca68b; return v ^ v >> 16;
}

// The disc's sound: from frame 300, regions of 140 frames, each with an
// audio sector of channel 3 every `period` frames from its second frame,
// all of one coding, and data sectors of channel 0 between. The last two
// are 8-bit sound (level A), stereo and mono, each sector as long as it
// plays.
struct Region { unsigned period; uint8_t coding; };
constexpr Region REGIONS[] = {{4, 0x01}, {6, 0x01}, {8, 0x00}, {8, 0x05}, {16, 0x04}, {2, 0x11}, {4, 0x10}};
constexpr unsigned NREGIONS = sizeof REGIONS / sizeof REGIONS[0];
constexpr unsigned AUDIO_START = 300, REGION = 140, CHANNEL = 3;
// Frames 200-212, for selection: file, channel, submode, coding.
constexpr unsigned SELECT = 200;
constexpr uint8_t SUBHEADS[][4] = {
    {1, 2, 0x48, 0},                           // selected
    {1, 9, 0x49, 0},                           // a record's end on a channel not selected
    {1, 9, 0x49, 0},                           // and again
    {1, 9, 0x58, 0},                           // a trigger there
    {1, 9, 0xc8, 0},                           // an end of file there
    {2, 2, 0xd9, 0},                           // another file's, with every mark
    {1, 40, 0x48, 0},                          // a channel there is no bit for
    {1, 9, 0x64, 0},                           // sound on a channel not selected, though TACS has it
    {1, 17, 0x49, 0},                          // selected, by ACM2
    {1, 1, 0x48, 0},                           // ACM2's bit is not channel 1's
    {1, 2, 0x59, 0},                           // selected
    {1, 9, 0x49, 0}, {1, 9, 0x49, 0}};
constexpr unsigned NSELECT = sizeof SUBHEADS / sizeof SUBHEADS[0];
unsigned region_start(unsigned r) { return AUDIO_START + REGION * r; }
// The region frame n is in, -1 if none, and whether it is an audio sector.
int region(unsigned n) {
    return n >= AUDIO_START && n < AUDIO_START + REGION * NREGIONS ? int((n - AUDIO_START) / REGION) : -1;
}
bool audio(unsigned n) {
    const int r = region(n);
    return r >= 0 && (n - region_start(unsigned(r))) % REGIONS[r].period == 1;
}
// The k-th audio sector of region r.
unsigned audio_frame(unsigned r, unsigned k) { return region_start(r) + 1 + k * REGIONS[r].period; }

// Byte i of the disc's frame n (from 00:02:00): sync, header, then a pattern,
// or a subheader and sound groups in the sound regions.
uint8_t disc_byte(unsigned n, unsigned i) {
    const unsigned abs = n + 150;
    if (i < 12) return i == 0 || i == 11 ? 0x00 : 0xff;
    if (i == 12) return bcd(abs / 4500);
    if (i == 13) return bcd(abs / 75 % 60);
    if (i == 14) return bcd(abs % 75);
    if (i == 15) return 0x02;
    if (n >= SELECT && n < SELECT + NSELECT && i < 24) return SUBHEADS[n - SELECT][(i - 16) % 4];
    const int r = region(n);
    if (r >= 0 && i < 24) {
        const unsigned j = (i - 16) % 4;
        const bool a = audio(n);
        return j == 0 ? 0x01 : j == 1 ? (a ? CHANNEL : 0) : j == 2 ? (a ? 0x64 : 0x08) : (a ? REGIONS[r].coding : 0);
    }
    if (r >= 0 && audio(n) && i < 24 + 18 * 128) {
        const unsigned g = (i - 24) / 128, b = (i - 24) % 128;
        // A sound parameter: bytes 4-7 and 12-15 repeat 0-3 and 8-11; at
        // 8 bits, 4-15 repeat 0-3, and the range is 0 to 8.
        if (b < 16 && REGIONS[r].coding & 0x10)
            return uint8_t(mix(n << 12 | g << 4 | (b & 3)) % 9 | (mix(n << 12 | g << 4 | (b & 3) | 1 << 11) & 0xf0));
        if (b < 16) return uint8_t(mix(n << 12 | g << 4 | (b & 11)) % 16 | (mix(n << 12 | g << 4 | (b & 11) | 1 << 11) & 0xf0));
        return uint8_t(mix(n << 12 | i << 1 | 1 << 31));
    }
    return uint8_t(n * 7 + i * 3 + (i >> 8));
}

// The decoder, restated: a word scaled by 2^(12-R), 2^(8-R) at 8 bits (the
// Green Book's section IV.5.3), plus the prediction
// K0 * s1 + K1 * s2 from the last two sums, the sums kept in 64ths of a
// sample step and limited to a sample's range, a sample the sum rounded to
// the nearest (halves up) and limited.
struct Decoder {
    int64_t s1[2] = {0, 0}, s2[2] = {0, 0};
    // `word` is in the top bits of 16.
    int16_t one(unsigned c, uint16_t word, unsigned range, unsigned filter) {
        static const int K0[4] = {0, 60, 115, 98}, K1[4] = {0, 0, -52, -55};
        const int64_t step = int16_t(word) >> range;
        const int64_t prediction = K0[filter] * s1[c] + K1[filter] * s2[c];
        int64_t sum = step * 64 + (prediction >= 0 ? prediction / 64 : -((-prediction + 63) / 64));
        sum = std::clamp<int64_t>(sum, -32768 * 64, 32767 * 64);
        s2[c] = s1[c];
        s1[c] = sum;
        return int16_t(std::min<int64_t>((sum + 32) >> 6, 32767));
    }
    // A sector's samples, as the core gives them: L << 16 | R, an 18.9 kHz one twice.
    std::vector<uint32_t> sector(unsigned n) {
        const uint8_t coding = disc_byte(n, 19);
        const bool stereo = coding & 1, slow = coding & 4, eight = coding & 0x10;
        const unsigned units = eight ? 4 : 8;
        std::vector<uint32_t> out;
        for (unsigned g = 0; g < 18; ++g) {
            auto at = [&](unsigned b) { return disc_byte(n, 24 + 128 * g + b); };
            // Level A, section IV.3.5: unit u's parameter is byte u, its
            // sample s the whole byte 16 + u + 4s.
            auto play = [&](unsigned u, unsigned s, unsigned c) {
                if (eight) {
                    const uint8_t p = at(u), d = at(16 + u + 4 * s);
                    return one(c, uint16_t(d << 8), p & 15, p >> 4 & 3);
                }
                const uint8_t p = at(u < 4 ? u : u + 4), d = at(16 + 4 * s + u / 2);
                return one(c, uint16_t((u & 1 ? d >> 4 : d & 15) << 12), p & 15, p >> 4 & 3);
            };
            auto give = [&](int16_t l, int16_t r) {
                for (int t = slow ? 2 : 1; t; --t) out.push_back(uint32_t(uint16_t(l)) << 16 | uint16_t(r));
            };
            if (stereo)
                for (unsigned u = 0; u < units; u += 2)
                    for (unsigned s = 0; s < 28; ++s) {
                        const int16_t l = play(u, s, 0);
                        give(l, play(u + 1, s, 1));
                    }
            else
                for (unsigned u = 0; u < units; ++u)
                    for (unsigned s = 0; s < 28; ++s) {
                        const int16_t v = play(u, s, 0);
                        give(v, v);
                    }
        }
        return out;
    }
};

struct Part {
    Vcdi_cd_top top;
    uint64_t clocks = 0;
    int feed = -1;
    unsigned feed_frame = 0, asked = 0;
    unsigned late = 0, wait = 0;               // clocks the next frame asked for is kept back; those left of it
    std::vector<uint32_t> sound;               // every sample the core gave, L << 16 | R
    void clock() {
        top.media_valid = 0;
        if (feed >= 0 && wait) --wait;
        else if (feed >= 0) {
            top.media_valid = 1;
            top.media_data = disc_byte(feed_frame, unsigned(feed));
            if (++feed == 2352) feed = -1;
        }
        top.eval();
        if (top.media_req) { feed = 0; feed_frame = top.media_frame; ++asked; wait = late; late = 0; }
        if (top.audio_ce) sound.push_back(uint32_t(uint16_t(top.audio_left)) << 16 | uint16_t(top.audio_right));
        top.clk = 1;
        top.eval();
        top.clk = 0;
        top.eval();
        ++clocks;
    }
    Part(bool disc = true, unsigned frames = 1400) {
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
    part.write(APCR, 0x0020);
    equal("audio: and at once without bit 7", part.top.c_irq, 1);
    part.read(ISR);
    part.write(IER, 0x0000);
    equal("drive: status with a disc in and the tray shut", part.ask(0xb0000000), 0xb0000205);
    equal("drive: the disc's start", part.ask(0xb1000000), 0xb1000200);
    equal("drive: one disc in a tray", part.ask(0xb2000000), 0xb2100100);
    equal("drive: opening the tray reports it, unasked", part.ask(0xa6000000), 0xb0000001);
    equal("drive: it is open", part.top.tray_open, 1);
    part.start(0xe1000216);
    equal("drive: no reading with the tray open", part.ask(0xb0000000), 0xb0000001);
    equal("drive: closing it", part.ask(0xa7000000), 0xb0000205);
    equal("drive: the tray's moves are reported once each", uint64_t(part.ask(0xa6000000)) << 4 | (part.packet() != 0), 0xb00000010);
    equal("drive: a disc taken out with the tray open is not reported", (part.top.disc_present = 0, part.packet()), 0);
    part.top.disc_present = 1;
    equal("drive: closed again", uint64_t(part.ask(0xa7000000)) << 4 | (part.packet() != 0), 0xb00002050);
    Part empty(false);
    equal("drive: status with no disc", empty.ask(0xb0000000), 0xb0000000);
    equal("drive: no disc at reset, no report", empty.packet(), 0);
    empty.top.disc_present = 1;
    equal("drive: a disc put in with the tray shut is reported, unasked", empty.packet(), 0xb0000205);
    empty.top.disc_present = 0;
    equal("drive: and one taken out", empty.packet(), 0xb0000000);
    Part loaded;
    equal("drive: a disc there at reset is not reported", loaded.packet(), 0);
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

// A sound buffer sent to the chip while a frame comes in: the drive's words
// and the DMA's want the chip's memory in the same clocks, and both are kept.
void sending_while_reading() {
    for (unsigned at = 0; at < 2; ++at) {      // the DMA's words on either of the drive's clocks
        Part part;
        part.write(IER, 0x0005);
        part.start(0xe1000216);
        part.interrupt(6 * FRAME);
        part.read(ISR);
        part.write(BMAN, 0x003c);
        while (part.feed < int(100 + at)) part.clock();
        part.dma(0x0000, 1152, false, 0x4000);
        unsigned lost = 0;
        for (unsigned n = 0; n < 1152; ++n) lost += part.read(2 * n) != 0x4000 + n;
        equal("DMA into the chip during a frame: words lost", lost, 0);
        equal("DMA into the chip during a frame: the frame comes", part.interrupt(FRAME), 1);
        lost = 0;
        for (unsigned i = 0; i < 2340; i += 2) lost += part.read(DATA1 + i) != (disc_byte(17, 12 + i) << 8 | disc_byte(17, 13 + i));
        equal("DMA into the chip during a frame: the sector's words lost", lost, 0);
    }
}

// A frame that comes late, up to any part of a frame time: the next is still
// a whole frame time behind it, as on a disc, so the host has the time it
// always has to empty a buffer. No frame is lost, and a frame that is only a
// little late leaves the drive's time as it was.
void late_frames() {
    Part part;
    part.write(IER, 0x0001);
    part.start(0xe1000216);
    part.packet(4 * FRAME);
    part.interrupt(2 * FRAME);
    part.read(ISR);
    unsigned frame = 16;
    for (const unsigned percent : {2u, 50u, 90u, 97u, 103u, 150u, 195u, 720u}) {
        const std::string name = "a frame " + std::to_string(percent) + "% of a frame time late: ";
        const uint64_t before = part.clocks;
        part.late = percent * FRAME / 100;
        part.interrupt(9 * FRAME);
        const uint64_t came = part.clocks;
        part.read(ISR);
        part.interrupt(2 * FRAME);
        const uint64_t next = part.clocks - came;
        part.read(ISR);
        equal(name + "the next is a frame time behind it", next >= FRAME - FRAME / 16 && next <= FRAME + FRAME / 16, 1);
        if (percent == 2) equal(name + "and the drive's time is as it was", part.clocks - before, 2 * FRAME);
        frame += 2;
        const unsigned data = frame & 1 ? DATA1 : DATA0;
        const unsigned second = 2 + frame / 75, f = frame % 75;
        equal(name + "none is lost", uint32_t(part.read(data)) << 16 | part.read(data + 2),
              (second / 10 << 4 | second % 10) << 16 | (f / 10 << 4 | f % 10) << 8 | 2);
    }
}

// Selection by file and channel, as the ROM plays a file: the registers,
// the start, and CCR h0008 once the drive is there.
// A seek given while a frame asked for before it still waits on storage, for
// longer than the seek takes: the arrival waits for that frame, and the first
// frame read is the one the seek names.
void seek_past_a_late_frame() {
    Part part;
    part.late = 6 * FRAME;
    part.start(0xe1000216);
    equal("late seek: the first place is arrived at", part.packet(4 * FRAME), 0xb000020e);
    for (unsigned n = 0; n < 2 * FRAME && part.asked == 0; ++n) part.clock();
    equal("late seek: a frame is asked for there", uint64_t(part.asked) << 32 | part.feed_frame, 1ull << 32 | 16);
    part.start(0xe1000300);
    equal("late seek: the seek arrives", part.packet(12 * FRAME), 0xb000020e);
    equal("late seek: after the frame before it is all in, and before another is asked for", uint64_t(part.feed + 1) << 32 | part.asked, 1);
    for (unsigned n = 0; n < 2 * FRAME && part.asked == 1; ++n) part.clock();
    equal("late seek: the frame read is the one named", part.feed_frame, 75);
    for (unsigned n = 0; n < 2 * FRAME && part.asked == 2; ++n) part.clock();
    equal("late seek: and then the next", part.feed_frame, 76);
}

void selection() {
    Part part;
    part.write(IER, 0x060b);                   // the ROM's for a play: not Q's
    part.write(FILE_NO, 0x0001);
    part.write(TACS, 1 << 9);
    part.write(TCM1, 1 << 2);
    part.write(ACM2, 1 << 1);
    part.start(0xe1000450);                    // 00:04:50, frame 200
    auto next = [&](unsigned limit = 2 * FRAME) {
        if (!part.interrupt(limit)) return 0u;
        const unsigned isr = part.read(ISR), bman = part.read(BMAN);
        unsigned from = 0;
        if (bman & 0x0c) from = part.read((bman & 4 ? DATA0 : DATA1) + 2) >> 8;
        part.write(BMAN, 0x003c);
        return (isr & ~4u) << 16 | (bman & 0x0c) << 8 | from;
    };
    equal("selection: off until asked for, sector 200 comes", next(8 * FRAME) & 0xf00ff, 0x10050);
    equal("selection: and 201, on a channel the mask does not have", next() & 0xf00ff, 0x10051);
    part.write(CCR, 0x0008);
    equal("selection: the sector after CCR h0008 comes, whatever its channel", next() & 0xf00ff, 0x10052);
    equal("selection: a trigger on another channel, ISR bit 9 and no sector", next(), 0x02000000);
    equal("selection: an end of file there, ISR bit 10 and no sector", next(), 0x04000000);
    const uint64_t from = part.clocks;
    const unsigned given = next(6 * FRAME);
    equal("selection: nothing of another file, of channel 40 or of unselected sound; ACM2 has channel 17",
          given & 0x0fff00ff, 0x00010058);
    equal("selection: which is four frames on", (part.clocks - from + FRAME / 2) / FRAME, 4);
    equal("selection: and no sound was kept", part.read(BMAN) & 3, 0);
    const unsigned after = next(3 * FRAME);
    equal("selection: channel 1 is not channel 17, the next is 210", after & 0x0fff00ff, 0x00010060);
    equal("selection: in the other buffer", (given ^ after) & 0x0c00, 0x0c00);
    equal("selection: a record's end on another channel says nothing", part.interrupt(2 * FRAME), 0);
    equal("selection: its Q is given", part.read(ISR) & 4, 4);
    part.write(BMAN, 0x003c);
    part.start(0xe1000450);
    next(8 * FRAME);
    equal("selection: a new start turns it off", next() & 0xf00ff, 0x10051);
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

// Where each of these sectors' samples is in what the core gave, in order
// from `from`: the samples between one sector's and the next's, or -1 for a
// sector not found whole and exact. All between must be silence.
std::vector<long> find(const std::vector<uint32_t> &sound, size_t from, const std::vector<unsigned> &frames, bool &silent) {
    Decoder decoder;
    std::vector<long> gaps;
    silent = true;
    size_t at = from;
    bool first = true;
    for (unsigned n : frames) {
        const std::vector<uint32_t> want = decoder.sector(n);
        auto it = std::search(sound.begin() + long(at), sound.end(), want.begin(), want.end());
        if (it == sound.end()) { gaps.push_back(-1); continue; }
        const size_t found = size_t(it - sound.begin());
        if (!first) gaps.push_back(long(found - at));
        for (size_t k = at; !first && k < found; ++k) silent = silent && sound[k] == 0;
        first = false;
        at = found + want.size();
    }
    return gaps;
}

// Frames by frame until both ADPCM buffers hold a sector.
void until_full(Part &part, unsigned limit) {
    for (unsigned n = 0; n < limit && (part.read(BMAN) & 3) != 3; ++n)
        for (unsigned k = 0; k < 100; ++k) part.clock();
}

void sound() {
    // Region 0: stereo at 37.8 kHz, a sector every 4 frames, as long as it
    // plays, started with one sector in.
    {
        Part part;
        part.write(IER, 0x0005);
        part.write(TACS, 1 << CHANNEL);
        const unsigned at = region_start(0) + 150;
        part.start(0xe1000000 | bcd(at / 4500) << 16 | bcd(at / 75 % 60) << 8 | bcd(at % 75));
        part.packet(200);
        part.packet(4 * FRAME);
        uint16_t isr[2];
        uint32_t sub = 0;
        for (unsigned f = 0; f < 2; ++f) {
            part.interrupt(2 * FRAME);
            isr[f] = part.read(ISR);
            if (f) sub = uint32_t(part.read(DATA1 + 4)) << 16 | part.read(DATA1 + 6);
            part.write(BMAN, 0x003c);
        }
        equal("sound: a data sector, then an audio one of TACS: the host has both", uint32_t(isr[0]) << 16 | isr[1], 0x00050005);
        equal("sound: the audio sector's subheader in the data buffer", sub, 0x01036401);
        equal("sound: the audio sector is in ADPCM buffer 0", part.read(BMAN) & 3, 1);
        const size_t from = part.sound.size();
        part.write(APCR, 0x0142);
        bool second = false;
        for (unsigned n = 0; n < 6 * FRAME / 100 && !second; ++n) {
            second = part.read(BMAN) & 2;
            for (unsigned k = 0; k < 100; ++k) part.clock();
        }
        equal("sound: the next one in buffer 1", second, 1);
        for (unsigned n = 0; n < 6 * 4 * FRAME + 2 * FRAME; ++n) part.clock();
        std::vector<unsigned> frames;
        for (unsigned k = 0; k < 6; ++k) frames.push_back(audio_frame(0, k));
        bool silent;
        const std::vector<long> gaps = find(part.sound, from, frames, silent);
        equal("sound: stereo, 37.8 kHz: six sectors exact, one after another",
              std::count(gaps.begin(), gaps.end(), 0) == 5 && gaps.size() == 5, 1);
        part.write(APCR, 0x0200);
        equal("sound: stopping empties the ADPCM buffers", part.read(BMAN) & 3, 0);
        const size_t stopped = part.sound.size();
        for (unsigned n = 0; n < FRAME; ++n) part.clock();
        bool quiet = part.sound.size() > stopped + 400;
        for (size_t k = stopped + 2; k < part.sound.size(); ++k) quiet = quiet && part.sound[k] == 0;
        equal("sound: and silence", quiet, 1);
    }
    // The other regions, each started with one sector in, but region 1: a
    // sector each 6 frames, longer than it plays, and play started a period
    // after both buffers are full, so the third sector finds no room and is
    // dropped.
    const char *names[] = {"", "stereo, 37.8 kHz, a sector dropped", "mono, 37.8 kHz", "stereo, 18.9 kHz", "mono, 18.9 kHz",
                           "8-bit stereo, 37.8 kHz", "8-bit mono, 37.8 kHz"};
    for (unsigned r = 1; r < NREGIONS; ++r) {
        Part part;
        part.write(TACS, 1 << CHANNEL);
        const unsigned at = region_start(r) + 150, period = REGIONS[r].period;
        part.start(0xe1000000 | bcd(at / 4500) << 16 | bcd(at / 75 % 60) << 8 | bcd(at % 75));
        part.packet(200);
        part.packet(4 * FRAME);
        if (r == 1) {
            until_full(part, 2 * period * FRAME / 100 + 100);
            for (unsigned n = 0; n < period * FRAME + FRAME / 2; ++n) part.clock();
        } else
            for (unsigned n = 0; n < 2 * period * FRAME / 100 && !(part.read(BMAN) & 1); ++n)
                for (unsigned k = 0; k < 100; ++k) part.clock();
        const size_t from = part.sound.size();
        part.write(APCR, 0x0142);
        for (unsigned n = 0; n < 5 * period * FRAME + 2 * FRAME; ++n) part.clock();
        std::vector<unsigned> frames;
        for (unsigned k = 0; k < 5; ++k) if (r != 1 || k != 2) frames.push_back(audio_frame(r, k));
        bool silent;
        const std::vector<long> gaps = find(part.sound, from, frames, silent);
        bool whole = gaps.size() == frames.size() - 1 && gaps.front() == 0;
        for (long g : gaps) whole = whole && g >= 0;
        equal(std::string("sound: ") + names[r] + ": the sectors exact, in order, the first two together", whole, 1);
        equal(std::string("sound: ") + names[r] + ": silence between", silent, 1);
    }
    // Play started before the first sector is in, as Flashback starts its
    // sound: each sector then ends as the one before it runs out, and the
    // sound goes from one to the next with nothing between.
    names[0] = "stereo, 37.8 kHz";
    for (unsigned r = 0; r < NREGIONS; ++r) if (r != 1) {
        Part part;
        part.write(TACS, 1 << CHANNEL);
        part.write(APCR, 0x0142);
        const unsigned at = region_start(r) + 150;
        part.start(0xe1000000 | bcd(at / 4500) << 16 | bcd(at / 75 % 60) << 8 | bcd(at % 75));
        part.packet(200);
        part.packet(4 * FRAME);
        for (unsigned n = 0; n < (4 * REGIONS[r].period + 3) * FRAME; ++n) part.clock();
        std::vector<unsigned> frames;
        for (unsigned k = 0; k < 4; ++k) frames.push_back(audio_frame(r, k));
        bool silent;
        const std::vector<long> gaps = find(part.sound, 0, frames, silent);
        equal(std::string("sound: ") + names[r] + ", waited for: no gap between sectors",
              std::count(gaps.begin(), gaps.end(), 0) == 3 && gaps.size() == 3, 1);
    }
}

// Sound the host puts in the ADPCM buffers, as ciapdriv plays a sound map:
// a sector's 2304 sound bytes written into a buffer, A_SHDW set from its
// coding byte, BMAN's bit set, play started with buffer 0, and a buffer
// refilled on each interrupt that says one has been played. Three formats,
// so each buffer must keep its own.
void from_memory() {
    Part part(false);
    auto shadow = [](uint8_t c) { return uint16_t((c & 1) << 11 | (c & 4) << 10 | (c & 0x10) << 9 | (c & 0x40) >> 3); };
    auto fill = [&](unsigned b, unsigned n) {
        for (unsigned w = 0; w < 1152; ++w)
            part.write(b * 0x900 + 2 * w, uint16_t(disc_byte(n, 24 + 2 * w) << 8 | disc_byte(n, 25 + 2 * w)));
        part.write(ASHDW, shadow(disc_byte(n, 19)));
        part.write(BMAN, uint16_t(1 << b));
    };
    const unsigned a = audio_frame(3, 0), b = audio_frame(2, 0), c = audio_frame(6, 0);
    part.write(IER, 0x0002);
    fill(0, a);
    fill(1, b);
    const size_t from = part.sound.size();
    part.write(APCR, 0x0140);
    // Where the player is, as ciapdriv reads it: a byte of the buffers, and
    // from it the buffer to fill next and how many groups are done.
    const auto place = [&] { return unsigned(part.read(APOS)) * 2; };
    const unsigned start = place();
    unsigned last = start; bool forward = true;
    for (unsigned n = 0; n < 40; ++n) {
        for (unsigned k = 0; k < FRAME / 8; ++k) part.clock();
        const unsigned at = place();
        forward = forward && at >= last && at < 0x900;
        last = at;
    }
    const bool first = part.interrupt(20 * FRAME);
    const unsigned in_second = place();
    const uint16_t isr0 = part.read(ISR), bman0 = part.read(BMAN) & 3;
    fill(0, c);
    const bool second = part.interrupt(20 * FRAME);
    const unsigned in_third = place();
    const uint16_t isr1 = part.read(ISR), bman1 = part.read(BMAN) & 3;
    const bool third = part.interrupt(20 * FRAME);
    part.read(ISR);
    equal("sound from memory: an interrupt as each buffer is played", first && second && third, 1);
    equal("sound from memory: the position starts in buffer 0 and goes forward through it",
          start < 0x80 && forward && last > start, 1);
    equal("sound from memory: at each interrupt the position is at the start of the buffer now played",
          uint64_t(in_second / 0x80) << 16 | in_third / 0x80, uint64_t(0x900 / 0x80) << 16);
    equal("sound from memory: ISR bit 1, and BMAN shows which buffer is empty",
          uint64_t(isr0 & 2) << 24 | uint64_t(bman0) << 16 | uint64_t(isr1 & 2) << 8 | bman1, 0x02020201);
    for (unsigned n = 0; n < FRAME; ++n) part.clock();
    bool silent;
    const std::vector<long> gaps = find(part.sound, from, {a, b, c}, silent);
    equal("sound from memory: stereo 18.9 kHz, mono 37.8 kHz, 8-bit mono, each exact, one after another",
          gaps.size() == 2 && gaps[0] == 0 && gaps[1] == 0, 1);
    // The sound's end, asked for as ciapdriv asks once a sound map's last
    // buffer is filled: not before that buffer is played, and not at all
    // when more sound is queued first.
    part.write(APCR, 0x0200);
    part.write(IER, 0x000a);
    fill(0, a);
    fill(1, b);
    const size_t again = part.sound.size();
    part.write(APCR, 0x0140);
    part.interrupt(20 * FRAME);
    equal("sound's end: a buffer still to play", uint32_t(part.read(ISR)) << 16 | (part.read(BMAN) & 3), 0x00020002);
    part.write(APCR, 0x00a0);
    equal("sound's end: asked for, not given yet", part.interrupt(2 * FRAME), 0);
    part.write(APCR, 0x0040);
    fill(0, c);
    part.interrupt(20 * FRAME);
    equal("sound's end: taken back, only the buffer's end is told", part.read(ISR), 0x0002);
    part.write(APCR, 0x00a0);
    equal("sound's end: asked for again, not given yet", part.interrupt(FRAME), 0);
    part.interrupt(20 * FRAME);
    part.clock();
    equal("sound's end: given when the last buffer is played", uint32_t(part.read(ISR)) << 16 | (part.read(BMAN) & 3), 0x000a0000);
    equal("sound's end: given once", part.interrupt(FRAME), 0);
    const std::vector<long> whole = find(part.sound, again, {a, b, c}, silent);
    equal("sound's end: and no sound is lost by the asking", whole.size() == 2 && whole[0] == 0 && whole[1] == 0, 1);
    fill(0, a);
    part.write(APCR, 0x0140);
    part.write(APCR, 0x00a0);
    equal("sound's end: with the sound going on, not given", part.interrupt(FRAME), 0);
    part.write(APCR, 0x0200);
    for (unsigned n = 0; n < 4; ++n) part.clock();
    equal("sound's end: stopped, there is no more to wait for", part.read(ISR), 0x0008);
}

}  // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    status();
    reading();
    sending_while_reading();
    late_frames();
    seek_past_a_late_frame();
    selection();
    contents();
    sound();
    from_memory();
    if (failures) {
        std::printf("cdi_cd: %d failures\n", failures);
        return 1;
    }
    std::printf("cdi_cd: PASS\n");
    return 0;
}
