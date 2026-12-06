// SPDX-License-Identifier: MIT
// Reuse the AT port driver, its CMOS backing record and its disk/DMA model.
#define main pc386_standard_devices_main
#include "devices_tb.cpp"
#undef main

int main(int argc, char **argv) {
    Verilated::commandArgs(argc, argv);
    Bench b;
    b.top.ems_pages = 0;
    b.top.x87_present = 1;
    b.configure_floppies(0, 0, 0);
    check("CMOS has no fitted floppy drives", b.cmos(0x10) == 0 && b.cmos(0x14) == 0x06);
    check("CMOS lists only the hard disk in boot order",
          b.cmos(0x2d) == 0 && b.cmos(0x3d) == 2 && b.cmos(0x38) == 0);
    check("CMOS exposes no EMS pages, frame or register base",
          b.cmos(0x63) == 0 && b.cmos(0x64) == 0 && b.cmos(0x65) == 0);
    for (unsigned port = 0x260; port <= 0x263; ++port) b.out(port, 0x81);
    check("EMS page ports ignore writes", b.ems_writes.empty());
    pic_init(b);
    b.out(0x21, 0xbf); // Only IRQ6 is unmasked.
    bool irq6_seen = false, image_access_seen = false;
    b.each_clock = [&] {
        irq6_seen |= bool(b.top.intr);
        image_access_seen |= b.top.fdc_read || b.top.fdc_write || b.top.fdc_busy;
    };
    b.out(0x3f2, 0);
    b.out(0x3f2, 0x1c);
    b.out(0x3f5, 0x08);
    b.run(4096);
    check("FDC ports return open bus",
          b.in(0x3f2) == 0xff && b.in(0x3f4) == 0xff && b.in(0x3f5) == 0xff && b.in(0x3f7) == 0xff);
    check("FDC commands cause no IRQ, DMA or image traffic",
          !irq6_seen && !image_access_seen && b.top.fdc_fenced &&
          b.dma_reads.empty() && b.dma_device_bytes.empty());
    check("ATA alternate status remains decoded at 3F6h",
          b.in(0x3f6) == 0x50 && b.in(0x1f7) == 0x50);
    check("Sound Blaster settings survive in CMOS",
          b.cmos(0x60) == 0x22 && b.cmos(0x61) == 7 && b.cmos(0x62) == 1);
    b.top.sound_rdata = 0x5a;
    check("Sound Blaster and AdLib port decode remains connected", b.in(0x22e) == 0x5a && b.in(0x388) == 0x5a);
    check("VGA port decode remains connected", b.in(0x3da) == 0x42);
    return failures ? 1 : 0;
}
