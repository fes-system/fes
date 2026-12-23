// SPDX-License-Identifier: GPL-3.0-or-later
// The arcade video stand-ins: the native picture passes with its enable and
// blanking and no effect, active-low syncs come out active high, and each
// rotation upstream's screen_rotate knows reaches ASPECT beside the shape.
#include "Varcade_bench.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <vector>

namespace {

constexpr unsigned kWidth = 24, kHeight = 10, kLine = 32, kLines = 16;

void check(bool ok, const char* what)
{
	if (ok) return;
	std::fprintf(stderr, "arcade_tb: %s\n", what);
	std::exit(1);
}

uint32_t expand(uint8_t rgb)
{
	const unsigned r = rgb >> 5, g = (rgb >> 2) & 7, b = rgb & 3;
	return (r << 5 | r << 2 | r >> 1) << 16 | (g << 5 | g << 2 | g >> 1) << 8 | b * 0x55;
}

uint8_t pixel(unsigned x, unsigned y) { return uint8_t(x * 37 + y * 101 + 11); }

} // namespace

int main()
{
	Varcade_bench top;
	auto tick = [&]() {
		// clk_sys runs at about twice CLK_VIDEO.
		for (int edge = 0; edge < 4; ++edge) {
			top.clk_vid = edge >= 2;
			top.clk_sys = edge & 1;
			top.eval();
		}
	};
	struct Mode { bool none, ccw, flip; unsigned rotation; };
	const Mode modes[] = {{true, false, false, 0}, {false, false, false, 1}, {false, true, false, 2},
		{true, true, true, 3}, {false, false, true, 1}};
	for (const Mode& mode : modes) {
		top.no_rotate = mode.none;
		top.rotate_ccw = mode.ccw;
		top.flip = mode.flip;
		std::vector<uint32_t> frame;
		unsigned hs = 0, vs = 0, samples = 0;
		// Four frames settle the sync polarity; the fifth is checked.
		for (unsigned count = 0; count < 5; ++count) {
			frame.clear();
			hs = vs = samples = 0;
			for (unsigned y = 0; y < kLines; ++y)
				for (unsigned x = 0; x < kLine; ++x)
					for (unsigned phase = 0; phase < 8; ++phase) {
						top.ce_pix = phase == 0;
						top.rgb = pixel(x, y);
						top.hblank = x >= kWidth;
						top.vblank = y >= kHeight;
						top.hsync = !(x >= 26 && x < 29);
						top.vsync = !(y >= 12 && y < 14);
						tick();
						check(!top.ddram_active, "the stand-in uses DDRAM");
						if (!top.ce_pixel) continue;
						++samples;
						hs += top.vga_hs;
						vs += top.vga_vs;
						if (top.vga_de) frame.push_back(top.vga);
					}
		}
		check(samples == kLine * kLines, "one CE_PIXEL per core pixel");
		check(frame.size() == kWidth * kHeight, "the picture's size changed");
		for (unsigned y = 0; y < kHeight; ++y)
			for (unsigned x = 0; x < kWidth; ++x)
				check(frame[y * kWidth + x] == expand(pixel(x, y)), "a pixel changed");
		check(hs == 3 * kLines && vs == 2 * kLine, "the syncs are not active high");
		check(top.video_rotated == !mode.none, "video_rotated");
		check(top.aspect == (mode.rotation << 26 | 2219u << 13 | 2880u), "ASPECT's rotation or shape");
	}
	std::puts("arcade_tb: passed");
	return 0;
}
