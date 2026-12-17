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
    // The DE25 board's drives: A: 1.44M and B: 1.2M, booting from A: then C:.
    b.configure_floppies(4, 2, 1);
    check("CMOS has the board's two floppy drives", b.cmos(0x10) == 0x42 && b.cmos(0x14) == 0x47,
          hex(b.cmos(0x10)) + " " + hex(b.cmos(0x14)));
    check("CMOS boots from A: then the hard disk",
          b.cmos(0x2d) == 0x20 && b.cmos(0x3d) == 0x21 && b.cmos(0x38) == 0x30);
    check("CMOS exposes no EMS pages, frame or register base",
          b.cmos(0x63) == 0 && b.cmos(0x64) == 0 && b.cmos(0x65) == 0);
    for (unsigned port = 0x260; port <= 0x263; ++port) b.out(port, 0x81);
    check("EMS page ports ignore writes", b.ems_writes.empty());
    b.out(0x3f2, 0);
    b.out(0x3f2, 0x0c);
    b.run(4096);
    check("the floppy controller answers at 3F4h", (b.in(0x3f4) & 0xc0) == 0x80);
    check("ATA alternate status remains decoded at 3F6h",
          b.in(0x3f6) == 0x50 && b.in(0x1f7) == 0x50);
    check("Sound Blaster settings survive in CMOS",
          b.cmos(0x60) == 0x22 && b.cmos(0x61) == 7 && b.cmos(0x62) == 1);
    b.top.sound_rdata = 0x5a;
    check("Sound Blaster and AdLib port decode remains connected", b.in(0x22e) == 0x5a && b.in(0x388) == 0x5a);
    check("VGA port decode remains connected", b.in(0x3da) == 0x42);
    check("no CD-ROM on the secondary IDE channel", b.in(0x177) == 0xff && b.in(0x376) == 0xff);
    return failures ? 1 : 0;
}
