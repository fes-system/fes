#include "Vfes_dreamcast_pvr_display.h"

#include <cassert>
#include <cstdint>

// Replay the BIOS scan registers and read SPG_STATUS through its registered
// bus port. A polling CPU must see the sync pulse assert and then clear.
int main() {
    Vfes_dreamcast_pvr_display display;
    const auto tick = [&] {
        display.clk = 0;
        display.eval();
        display.clk = 1;
        display.eval();
    };
    const auto write = [&](unsigned offset, uint32_t value) {
        display.reg_address = (0x005f8000 + offset) >> 2;
        display.reg_wdata = value;
        display.reg_wstrb = 15;
        display.reg_valid = 1;
        tick();
        assert(display.fb_read_write == 0);
        display.reg_valid = 0;
        tick();
        assert(display.fb_read_write == (offset == 0x044 ? 1 : offset == 0x05c ? 2 : 0));
        if (offset == 0x044) assert(display.fb_read_control == value);
        if (offset == 0x05c) assert(display.fb_read_size == (value & 0x3fffffff));
    };
    const auto write_soft_reset = [&](unsigned previous, unsigned value) {
        display.reg_address = 0x005f8008 >> 2;
        display.reg_wdata = value;
        display.reg_wstrb = 15;
        display.reg_valid = 1;
        tick();
        assert(display.soft_reset == previous);

        // The pending write takes effect on this edge. The simultaneous
        // read still sees the previous value.
        display.reg_wstrb = 0;
        tick();
        assert(display.soft_reset == value);
        assert(display.reg_rvalid && display.reg_rdata == previous);
        tick();
        assert(display.reg_rvalid && display.reg_rdata == value);
        display.reg_valid = 0;
    };

    display.reset = 1;
    display.reference_tick = 1;
    tick();
    assert(display.soft_reset == 7);
    display.reset = 0;
    write_soft_reset(7, 0);
    write_soft_reset(0, 1);
    write_soft_reset(1, 0);
    write(0x044, 0);
    write(0x05c, 0xd413b93f);
    write(0x0d0, 0x00000150);
    write(0x0d8, 0x020c0359);
    write(0x0d4, 0x007e0345);
    write(0x0dc, 0x00240204);
    write(0x0e0, 0x07d6c63f);
    write(0x044, 5); // Framebuffer enabled, divided pixel clock.

    display.reg_address = 0x005f810c >> 2;
    display.reg_wstrb = 0;
    display.reg_valid = 1;
    unsigned rising = 0, falling = 0;
    bool previous_sync = false;
    for (unsigned step = 0; step < 2 * 858 * 525; ++step) {
        const unsigned line = display.raster_y;
        const bool sync = line < 6;
        const bool horizontal_sync = display.raster_x < 64; // SPG_WIDTH.hswidth = 0x3f
        const bool blank = display.hblank || display.vblank;
        tick();
        assert(display.reg_rvalid && (display.reg_rdata & 1023) == line);
        assert(bool(display.reg_rdata & (1 << 11)) == blank);
        assert(bool(display.reg_rdata & (1 << 12)) == horizontal_sync);
        assert(bool(display.reg_rdata & (1 << 13)) == sync);
        if (step) {
            rising += sync && !previous_sync;
            falling += !sync && previous_sync;
        }
        previous_sync = sync;
    }
    assert(rising && falling);

    // Keep bus transactions independent of the reference enable. Use
    // eight pixels per line and an odd number of interlaced half-lines.
    display.reference_tick = 0;
    display.reg_valid = 0;
    const auto read = [&](unsigned offset) {
        display.reg_address = (0x005f8000 + offset) >> 2;
        display.reg_wstrb = 0;
        display.reg_valid = 1;
        tick();
        assert(display.reg_rvalid);
        display.reg_valid = 0;
        return display.reg_rdata;
    };
    const auto advance = [&](unsigned pixels) {
        display.reference_tick = 1;
        while (pixels--) tick();
        display.reference_tick = 0;
    };
    const auto current = [&](unsigned field, uint32_t base) {
        assert(display.field_number == field);
        assert(display.fb_read_address == base);
        assert(read(0x114) == base);
    };
    write(0x008, 2);
    write(0x044, 0x00800005);
    write(0x050, 0x0016a000);
    write(0x054, 0x0016a500);
    write(0x0cc, 0x00010002);
    write(0x0d0, 0);
    write(0x0d8, 0x00030007);
    write(0x008, 0);
    current(0, 0x0016a000);

    advance(8);
    assert(display.irq_vblank_out);
    advance(8);
    assert(display.irq_vblank_in);
    write(0x050, 0x0056a003);
    assert(read(0x050) == 0x0056a000);
    current(0, 0x0016a000);
    advance(15);
    current(0, 0x0016a000);
    advance(1);
    current(0, 0x0056a000);

    write(0x0d0, 0x150);
    write(0x0d8, 0x00040007);
    advance(12);
    write(0x050, 0x0016a000);
    write(0x054, 0x0056a500);
    assert(read(0x054) == 0x0056a500);
    current(0, 0x0056a000);
    advance(8);
    assert(display.raster_x == 4 && display.raster_y == 0);
    current(1, 0x0056a500);
    write(0x054, 0x0016a500);
    advance(19);
    current(1, 0x0056a500);
    advance(1);
    assert(display.raster_x == 0 && display.raster_y == 0);
    current(0, 0x0016a000);
    advance(20);
    current(1, 0x0016a500);

    // Force field 2 even with the progressive counter.
    write(0x0d0, 0x20);
    advance(40);
    current(1, 0x0016a500);
    write(0x054, 0x0056a500);
    current(1, 0x0016a500);
    advance(40);
    current(1, 0x0056a500);

    // Check both ends of the encoded width range with the full pixel clock.
    write(0x0d0, 0);
    write(0x0d8, 0x000300ff);
    write(0x0e8, 1); // Active-high horizontal sync.
    const auto check_horizontal = [&](unsigned clocks) {
        write(0x0e0, (1 << 8) | (clocks - 1));
        for (unsigned x = 0; x < 256; ++x) {
            assert(display.raster_x == x && display.hsync == (x < clocks));
            assert(bool(read(0x10c) & (1 << 12)) == (x < clocks));
            advance(1);
        }
    };
    check_horizontal(1);
    check_horizontal(128);
    display.reset = 1;
    tick();
    assert(display.fb_read_address == 0 && !display.field_number);
}
