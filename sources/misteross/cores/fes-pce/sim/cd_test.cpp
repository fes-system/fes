// SPDX-License-Identifier: GPL-2.0-or-later
// Host-side bus and media transaction tests. No firmware or disc files.
#include "Vpce_cd.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <initializer_list>

namespace {
Vpce_cd cd;
uint64_t cycles = 0;
uint8_t enables = 0;

#define CHECK(test) do { if (!(test)) { \
    std::fprintf(stderr, "cd_test:%d at clock %llu: %s\n", __LINE__, \
                 static_cast<unsigned long long>(cycles), #test); std::exit(1); \
} } while (false)

void tick(unsigned count = 1) {
    for (unsigned i = 0; i < count; ++i) {
        cd.clk = 0;
        cd.eval();
        cd.clk = 1;
        cd.eval();
        ++cycles;
    }
}

void write_reg(unsigned address, uint8_t data) {
    cd.sel = cd.we = 1;
    cd.addr = address;
    cd.wdata = data;
    tick();
    cd.sel = cd.we = 0;
    cd.eval();
}

uint8_t read_reg(unsigned address) {
    cd.sel = 1;
    cd.addr = address;
    cd.eval();
    const uint8_t data = cd.rdata;
    tick();
    cd.sel = 0;
    cd.eval();
    return data;
}

uint8_t phase() {
    cd.addr = 0;
    cd.eval();
    return cd.rdata & 0xf8;
}

void wait_phase(uint8_t wanted, unsigned limit = 500) {
    for (unsigned i = 0; i < limit && phase() != wanted; ++i) tick();
    CHECK(phase() == wanted);
}

void mask(uint8_t data) {
    enables = data;
    write_reg(2, data);
}

void ack() {
    CHECK(phase() & 0x40);
    write_reg(2, enables | 0x80);
    CHECK(!(phase() & 0x40));
    // Rewriting the same level is not a second transaction.
    write_reg(2, enables | 0x80);
    write_reg(2, enables);
}

void command(std::initializer_list<uint8_t> bytes) {
    CHECK(phase() == 0);
    write_reg(0, 0x81);
    for (auto byte : bytes) {
        CHECK(phase() == 0xd0);
        write_reg(1, byte);
        ack();
    }
}

void finish(uint8_t expected = 0) {
    CHECK(phase() == 0xd8);
    CHECK(read_reg(1) == expected);
    ack();
    CHECK(phase() == 0xf8);
    CHECK(read_reg(1) == 0);
    ack();
    CHECK(phase() == 0);
}

void reply(std::initializer_list<uint8_t> bytes) {
    wait_phase(0xc8);
    for (auto byte : bytes) {
        CHECK(phase() == 0xc8);
        CHECK(read_reg(1) == byte);
        CHECK(read_reg(1) == byte);
        ack();
    }
    finish();
}

void track(unsigned number, unsigned start, bool data) {
    cd.toc_we = 1;
    cd.toc_track = number;
    cd.toc_lba = start;
    cd.toc_data = data;
    tick();
    cd.toc_we = 0;
    cd.eval();
}

void registers_and_toc() {
    CHECK(!cd.bram_enable && !cd.irq && !cd.request);
    write_reg(7, 0x75);
    CHECK(!cd.bram_enable);
    write_reg(7, 0x80);
    CHECK(cd.bram_enable);
    CHECK(read_reg(0x103) == 0xff && cd.bram_enable);
    CHECK((read_reg(3) & 2) == 0 && !cd.bram_enable);
    CHECK((read_reg(3) & 2) == 2);
    CHECK(read_reg(0xc5) == 0x55 && read_reg(0xc6) == 0xaa);
    cd.usa = 1;
    CHECK(read_reg(0xc5) == 0xaa && read_reg(0xc6) == 0x55);
    cd.usa = 0;
    command({0,0,0,0,0,0}); // no media
    finish(2);
    command({3,0,0,0,18,0});
    reply({0x70,0,2,0,0,0,0,10,0,0,0,0,0x3a,0,0,0,0,0});

    track(0, 90000, false);
    track(1, 0, true);
    track(2, 9000, false);
    track(3, 15000, false);
    track(4, 20000, true);
    command({0,0,0,0,0,0});
    finish();
    command({0xde,0,0,0,0,0,0,0,0,0});
    reply({1,4});
    command({0xde,1,0,0,0,0,0,0,0,0});
    reply({0x20,0x02,0});
    command({0xde,2,1,0,0,0,0,0,0,0});
    reply({0,2,0,4});
    command({0xde,2,3,0,0,0,0,0,0,0});
    reply({3,0x22,0,0});
    command({0xde,2,0xaa,0,0,0,0,0,0,0});
    reply({0x20,2,0,4});
    command({0xde,2,5,0,0,0,0,0,0,0});
    finish(2);
    command({3,0,0,0,3,0});
    reply({0x70,0,5});
    command({3,0,0,0,3,0});
    reply({0x70,0,0});
    command({8,1,0x5f,0x8f,2,0}); // crosses lead-out
    CHECK(!cd.request);
    finish(2);
    command({8,0,0x23,0x28,1,0}); // data read on an audio track
    wait_phase(0xd8);
    CHECK(!cd.request);
    finish(2);
    command({3,0,0,0,13,0});
    reply({0x70,0,5,0,0,0,0,10,0,0,0,0,0x64});
    command({0x1f,0,0,0,0,0});
    finish(2);
}

uint8_t payload(unsigned offset) {
    return static_cast<uint8_t>(offset * 37 + (offset >> 8) * 11 + 0x17);
}

void wait_request() {
    for (int i = 0; i < 200 && !cd.request; ++i) tick();
    CHECK(cd.request);
}

void feed(unsigned lba) {
    wait_request();
    for (unsigned i = 0; i < 2048; ++i) {
        CHECK(cd.request && !cd.audio_sector && cd.sector_ready);
        CHECK(cd.lba == lba && phase() == 0x88);
        if (i % 23 == 0) {
            cd.sector_valid = 0;
            tick(7);
        }
        cd.sector_valid = 1;
        cd.sector_data = payload(i);
        tick();
    }
    CHECK(!cd.sector_ready && !cd.request && phase() == 0x88);
    cd.sector_valid = 0;
}

void read_sectors() {
    mask(0x60);
    command({8,0xe1,0x23,0x45,2,0});
    cd.ce = 0;
    feed(0x12345);
    tick();
    CHECK(phase() == 0xc8 && cd.irq);
    CHECK((read_reg(3) & 0x60) == 0x40);
    mask(0x20);
    CHECK(!cd.irq);
    mask(0x60);
    CHECK(cd.irq);
    CHECK(read_reg(1) == payload(0));
    ack();
    cd.ce = 1;
    const auto start = cycles;
    for (unsigned i = 1; i < 2048; ++i)
        CHECK(read_reg(8) == payload(i));
    CHECK(!cd.irq);
    feed(0x12346);
    wait_phase(0xc8, 290000);
    CHECK(cycles - start == 286364);
    CHECK(cd.irq);
    for (unsigned i = 0; i < 2048; ++i)
        CHECK(read_reg(8) == payload(i));
    CHECK((read_reg(3) & 0x60) == 0x20 && cd.irq);
    finish();
    CHECK(!cd.irq && !cd.request);

    command({8,0,0,0,0,0}); // 256 sectors, abort mid-sector
    wait_request();
    cd.sector_valid = 1;
    tick(43);
    write_reg(4, 2);
    cd.sector_valid = 0;
    CHECK(!cd.request && !cd.sector_ready && !cd.irq);
    write_reg(0, 0x81);
    CHECK(phase() == 0);
    write_reg(4, 0);
    command({0,0,0,0,0,0});
    finish();
}

void adpcm_latch(unsigned value, uint8_t control) {
    write_reg(8, value & 255);
    write_reg(9, value >> 8);
    write_reg(13, control);
    write_reg(13, 0);
}

void adpcm() {
    mask(0x20);
    adpcm_latch(0xff00, 3);
    command({8,0,0,4,1,0});
    write_reg(11, 2);
    feed(4);
    wait_phase(0xd8, 100000);
    CHECK((read_reg(11) & 3) == 0 && cd.irq);
    finish();
    adpcm_latch(0xff00, 12);
    read_reg(10); // dummy read
    CHECK(read_reg(12) & 0x80);
    tick(57);
    CHECK(!(read_reg(12) & 0x80));
    for (unsigned i = 0; i < 2048; ++i)
        CHECK(read_reg(10) == payload(i));

    adpcm_latch(0xffff, 3);
    write_reg(10, 0x17);
    CHECK(read_reg(12) & 4);
    tick(33);
    CHECK(!(read_reg(12) & 4));
    write_reg(10, 0xf0);
    write_reg(13, 0x80);
    write_reg(13, 0);
    adpcm_latch(0xffff, 12);
    adpcm_latch(2, 16);
    mask(0x04);
    write_reg(14, 15);
    write_reg(13, 0x60);
    CHECK(cd.irq);
    CHECK((read_reg(12) & 9) == 8);
    mask(0x08);
    CHECK(!cd.irq);
    cd.ce = 0;
    tick(4000);
    CHECK(cd.audio_l == 0 && cd.audio_r == 0);
    cd.ce = 1;
    tick(669);
    CHECK(cd.audio_l == 0);
    tick();
    CHECK(cd.audio_l == 96 && cd.audio_r == 96); // +6
    tick(671);
    CHECK(cd.audio_l == 576); // +30, new index 8
    tick(671);
    CHECK(static_cast<int16_t>(cd.audio_l) == -432); // -63
    tick(671);
    CHECK(static_cast<int16_t>(cd.audio_l) == -288); // +9
    CHECK(cd.irq && (read_reg(3) & 12) == 8);
    CHECK((read_reg(12) & 9) == 1 && !(read_reg(13) & 32));
    tick(672);
    CHECK(cd.audio_l == 0);
    write_reg(13, 0);
    CHECK(!cd.irq);
    adpcm_latch(0, 16);
    mask(4);
    write_reg(13, 0x60);
    CHECK(!cd.irq); // length zero represents 64 KiB
    write_reg(13, 0);

    // High-index predictor and output clamps at half the maximum rate.
    adpcm_latch(0, 3);
    for (int i = 0; i < 6; ++i) write_reg(10, 0x77);
    for (int i = 0; i < 6; ++i) write_reg(10, 0xff);
    adpcm_latch(0, 12);
    adpcm_latch(12, 16);
    write_reg(14, 14);
    write_reg(13, 0x60);
    tick(1342);
    CHECK(cd.audio_l == 0);
    tick(1);
    CHECK(cd.audio_l == 30 * 16);
    tick(13500);
    CHECK(cd.audio_l == 0x7ff0);
    tick(13500);
    CHECK(cd.audio_l == 0x8000);
    write_reg(13, 0);
    CHECK(cd.audio_l == 0);
}

void cdda() {
    mask(0x20);
    command({0xd8,0,2,0,0,0,0,0,0,0x80}); // cue track 2
    finish();
    CHECK(!cd.request && cd.lba == 9000);
    command({0xdd,0,0,0,0,0,0,0,0,0});
    reply({2,1,2,1,0,0,0,2,2,0});
    command({0xd9,2,0,0,0x23,0x29,0,0,0,0}); // play to exclusive LBA 9001
    finish();
    CHECK(cd.lba == 9000 && cd.request && cd.audio_sector);
    const auto start = cycles;
    const uint8_t stereo[] = {0x34, 0x12, 0xfe, 0xff};
    for (unsigned sample = 0; sample < 588; ++sample) {
        for (auto byte : stereo) {
            CHECK(cd.request && cd.audio_sector && cd.lba == 9000);
            CHECK(cd.sector_ready);
            cd.sector_valid = 1;
            cd.sector_data = byte;
            tick();
        }
        cd.sector_valid = 0;
        CHECK(!cd.sector_ready);
        for (int i = 0; i < 500 && !cd.sector_ready && !cd.irq; ++i)
            tick();
        CHECK(cd.audio_l == 0x1234 && cd.audio_r == 0xfffe);
        if (sample == 0) {
            write_reg(5, 0);
            const uint8_t select = read_reg(3) & 2;
            CHECK(read_reg(5) == (select ? 0xfe : 0x34));
            CHECK(read_reg(6) == (select ? 0xff : 0x12));
        }
    }
    CHECK(cycles - start >= 286340 && cycles - start <= 286364);
    CHECK(cd.irq && !cd.request && (read_reg(3) & 0x20));
    tick(480);
    CHECK(cd.audio_l == 0x1234 && cd.audio_r == 0xfffe);
    tick(10);
    CHECK(cd.audio_l == 0 && cd.audio_r == 0);
    command({0xd8,1,2,0x02,0x01,0,0,0,0,0x40});
    finish();
    CHECK(!cd.irq && cd.lba == 9001 && cd.request && cd.audio_sector);
    command({0xda,0,0,0,0,0,0,0,0,0});
    finish();
    CHECK(!cd.request);
    command({0xdd,0,0,0,0,0,0,0,0,0});
    reply({2,1,2,1,0,0,1,2,2,1});
    command({0xd9,3,3,0,0,0,0,0,0,0x80});
    finish();
    CHECK(cd.request);
    // Cue the last sector of the data track. The drive traverses it
    // silently, then asks for the adjacent first sector of audio.
    command({0xd8,1,0,0,0x23,0x27,0,0,0,0});
    finish();
    CHECK(cd.lba == 8999 && !cd.request);
    tick(286200);
    CHECK(!cd.request && cd.audio_l == 0);
    wait_request();
    CHECK(cd.lba == 9000 && cd.audio_sector);

    // Loop one sector with the short CD fade enabled. The first step
    // drops the sample by 1/256. Cancelling restores exact unity.
    command({0xd8,0,2,0,0,0,0,0,0,0x80});
    finish();
    command({0xd9,1,0,0,0x23,0x29,0,0,0,0});
    finish();
    write_reg(15, 12);
    for (int i = 0; i < 588; ++i) {
        for (auto byte : {0, 0x7f, 0, 0x80}) {
            CHECK(cd.sector_ready);
            cd.sector_valid = 1;
            cd.sector_data = byte;
            tick();
        }
        cd.sector_valid = 0;
        for (int j = 0; j < 500 && !cd.sector_ready; ++j) tick();
        CHECK(cd.sector_ready && !cd.irq && cd.lba == 9000);
    }
    CHECK(cd.audio_l == 0x7f00 - 127 && cd.audio_r == 0x8080);
    write_reg(15, 0);
    CHECK(cd.audio_l == 0x7f00 && cd.audio_r == 0x8000);

    command({8,0,0,1,1,0});
    wait_request();
    CHECK(cd.request && !cd.audio_sector && cd.lba == 1);
    track(0,0,false); // eject while the drive is busy
    CHECK(!cd.request && !cd.irq && phase() == 0);
}
} // namespace

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    cd.usa = 0;
    cd.reset = cd.ce = 1;
    cd.sel = cd.we = cd.sector_valid = cd.toc_we = 0;
    tick(3);
    cd.reset = 0;
    tick();
    registers_and_toc();
    read_sectors();
    adpcm();
    cdda();
    cd.final();
    std::puts("PC Engine CD passed BRAM, SCSI, TOC, READ(6), DMA, ADPCM, CD-DA and IRQ tests");
}
