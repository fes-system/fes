// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vpce_iso.h"
#include <cstdio>
#include <stdexcept>

int main() {
    Vpce_iso d;
    auto check = [](bool ok) {
        if (!ok) throw std::runtime_error("ISO bridge handshake or data mismatch");
    };
    auto tick = [&]() {
        d.clk = 1; d.eval();
        d.clk = 0; d.eval();
    };
    d.clk = d.request = d.sd_ack = d.sd_wr = d.audio_sector = 0;
    d.sector_ready = d.sd_addr = d.sd_data = d.lba = 0;
    d.sectors = 30;
    d.hard_reset = d.reset = 1; d.eval(); tick(); d.hard_reset = d.reset = 0; d.eval();
    check(d.toc_we && !d.toc_track && d.toc_lba == 30);
    tick();
    check(d.toc_we && d.toc_track == 1 && !d.toc_lba);
    tick();
    d.request = 1; d.lba = 30;
    tick(); check(!d.sd_rd);
    d.lba = 3; d.audio_sector = 1;
    tick(); check(!d.sd_rd);
    d.audio_sector = 0;
    tick(); tick(); check(d.sd_rd);
    d.sd_ack = 1; tick();
    d.request = 0; tick();
    d.sd_ack = 0; tick(); check(!d.sector_valid);
    // Cancel with an ACK still outstanding, with and without a soft reset.
    for (int reset = 0; reset < 2; ++reset) {
        d.request = 1; d.lba = 4;
        tick(); tick(); check(d.sd_rd && d.sd_lba == 16);
        d.reset = reset; d.request = 0; tick();
        d.reset = 0; d.request = 1; d.lba = 7;
        for (int i = 0; i < 10; ++i) {
            tick(); check(d.sd_rd && d.sd_lba == 16 && !d.sector_valid);
        }
        d.sd_ack = d.sd_wr = 1; d.sd_data = 0xdead; tick();
        check(!d.sd_rd && !d.sector_valid && d.sd_lba == 16);
        d.sd_ack = d.sd_wr = d.request = 0; tick();
    }
    d.request = 1; d.lba = 7; tick(); tick();
    // Incomplete blocks must be retried before the first byte is visible.
    for (int bad = 0; bad < 2; ++bad) {
        check(d.sd_rd && d.sd_lba == 28);
        d.sd_ack = d.sd_wr = 1;
        for (int i = 0; i < (bad ? 256 : 1); ++i) {
            d.sd_addr = i == 30 ? 29 : i; tick();
        }
        d.sd_wr = d.sd_ack = 0; tick();
        check(!d.sector_valid); tick();
    }
    for (int b = 0; b < 4; ++b) {
        if (b) tick();
        check(d.sd_rd && d.sd_lba == 28u + b);
        d.sd_ack = 1; tick();
        check(!d.sd_rd);
        d.sd_wr = 1;
        for (int i = 0; i < 256; ++i) {
            d.sd_addr = i; d.sd_data = ((i ^ b) << 8) | i; tick();
        }
        d.sd_wr = d.sd_ack = 0; tick();
        for (int i = 0; i < 512; ++i) {
            d.sector_ready = 0;
            if (!(i % 7)) tick();
            check(d.sector_valid && d.sector_data == ((i/2) ^ ((i&1) ? b : 0)));
            d.sector_ready = 1; tick();
        }
    }
    d.request = 0; tick();
    check(!d.sector_valid && !d.sd_rd);
    std::puts("ISO bridge: TOC, bounds, cancel, backpressure and four host blocks passed");
}
