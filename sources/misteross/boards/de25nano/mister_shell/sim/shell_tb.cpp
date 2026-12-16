// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.1 bench: an upstream MiSTer emu (Template_MiSTer)
// behind fes_de25_mister_shell. The host side is driven the way the runtime
// drives it: the core magic, then Main-style user-I/O words over GPO/GPI with
// the strobe/ack handshake, polling GPO_BUSY before every GPO write. Checks:
// the transport identity, the magic, CONF_STR read back over UIO 0x14, a
// status write over UIO 0x1E reaching the core, the 0x42 frame counter, and a
// 720p picture of the measured native size, centred, in the right colour.
#include "Vfes_de25_mister_shell.h"
#include <verilated.h>
#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <string>
#include <vector>

namespace {
constexpr uint32_t kId = 0x00, kVersion = 0x04, kControl = 0x08, kGpo = 0x0c, kGpi = 0x10,
                   kStatus = 0x14, kFault = 0x20, kPicture = 0x24;
constexpr uint32_t kStrobe = 1u << 17, kUserSelect = 1u << 20, kFileSelect = 1u << 18,
                   kCoreIdStrobe = 1u << 31;

void check(bool ok, const std::string& message)
{
	if (!ok) {
		std::cerr << "MiSTer shell bench: " << message << '\n';
		std::exit(1);
	}
}

struct Bench {
	Vfes_de25_mister_shell t;
	// Edge times in picoseconds: 100 MHz system, 50 MHz CLK_50M, 74.25 MHz pixel.
	uint64_t now = 0, next_sys = 5000, next_machine = 10000, next_pixel = 6734;
	uint64_t sys_edges = 0;
	// Output-frame observation.
	unsigned h = 0, v = 0;
	bool last_vs = false, last_hs = false;
	uint64_t frames = 0;
	unsigned min_x = 9999, max_x = 0, min_y = 9999, max_y = 0;
	uint64_t lit = 0, wrong_colour = 0, de_count = 0, frame_de = 0;

	Bench()
	{
		t.clk_sys = t.machine_clk = t.pixel_clk = 0;
		t.reset_n = 0;
		t.pixel_reset_n = 0;
		t.scanout_reset_n = 0;
		t.video_ready = 0;
		t.stream_ready = 0;
		t.clock_fault = 0;
		t.computer_read = t.computer_write = 0;
		t.computer_byteenable = 0xf;
		t.scanout_read = t.scanout_write = 0;
		t.avm_waitrequest = 0;
		t.avm_readdatavalid = 0;
		t.eval();
		for (int i = 0; i < 40; ++i) sys_cycle();
		t.reset_n = 1;
		t.pixel_reset_n = 1;
		t.scanout_reset_n = 1;
		t.video_ready = 1;
		t.stream_ready = 1;
		for (int i = 0; i < 40; ++i) sys_cycle();
	}

	void observe()
	{
		// Rising pixel edge just happened: sample the registered outputs.
		if (t.video_de) {
			++frame_de;
			const unsigned rgb = t.video_rgb;
			if (rgb) {
				++lit;
				if (h < min_x) min_x = h;
				if (h > max_x) max_x = h;
				if (v < min_y) min_y = v;
				if (v > max_y) max_y = v;
				if ((rgb & 0x00ffff) != 0) ++wrong_colour;  // red only
			}
			++h;
		}
		if (t.video_hs && !last_hs) {
			if (h) ++v;
			h = 0;
		}
		if (t.video_vs && !last_vs) {
			++frames;
			de_count = frame_de;
			frame_de = 0;
			v = 0;
			h = 0;
		}
		last_hs = t.video_hs;
		last_vs = t.video_vs;
	}

	void reset_observation()
	{
		min_x = min_y = 9999;
		max_x = max_y = 0;
		lit = wrong_colour = 0;
	}

	// Advance to the next clock edge of any clock.
	void step()
	{
		uint64_t next = std::min(next_sys, std::min(next_machine, next_pixel));
		now = next;
		if (next == next_sys) {
			t.clk_sys = !t.clk_sys;
			next_sys += 5000;
			if (t.clk_sys) ++sys_edges;
		}
		if (next == next_machine) {
			t.machine_clk = !t.machine_clk;
			next_machine += 10000;
		}
		bool pixel_rise = false;
		if (next == next_pixel) {
			t.pixel_clk = !t.pixel_clk;
			next_pixel += 6734;
			pixel_rise = t.pixel_clk;
		}
		t.eval();
		if (pixel_rise) observe();
	}

	// Run until the next rising system edge has been evaluated.
	void sys_cycle()
	{
		const uint64_t start = sys_edges;
		while (sys_edges == start) step();
		// Leave the inputs to change while clk_sys is high.
	}

	void write(uint32_t address, uint32_t data)
	{
		t.computer_address = address;
		t.computer_writedata = data;
		t.computer_write = 1;
		sys_cycle();
		t.computer_write = 0;
		sys_cycle();
	}

	uint32_t read(uint32_t address)
	{
		t.computer_address = address;
		t.computer_read = 1;
		sys_cycle();
		t.computer_read = 0;
		check(t.computer_readdatavalid, "read did not complete in one clock");
		return t.computer_readdata;
	}

	void gpo(uint32_t value)
	{
		for (int i = 0; read(kStatus) & 1; ++i) check(i < 1000, "GPO_BUSY never cleared");
		write(kGpo, value);
	}

	uint32_t await_ack(bool high)
	{
		for (int i = 0; i < 100000; ++i) {
			const uint32_t observed = read(kGpi);
			if (bool(observed & kStrobe) == high) return observed;
		}
		check(false, "core never acknowledged a strobe");
		return 0;
	}

	// LinuxSpi::ExchangeWords, unbatched.
	std::vector<uint16_t> exchange(uint32_t select, const std::vector<uint16_t>& words)
	{
		const uint32_t original = read(kGpo);
		const uint32_t owned = kStrobe | kFileSelect | kUserSelect;
		const uint32_t selected = (original & ~(owned | 0xffffu)) | select;
		gpo(selected);
		std::vector<uint16_t> response;
		for (uint16_t word : words) {
			gpo(selected | word);
			gpo(selected | word | kStrobe);
			response.push_back(uint16_t(await_ack(true)));
			gpo(selected | word);
			await_ack(false);
		}
		gpo(original & ~owned);
		return response;
	}

	void run_frames(uint64_t count)
	{
		const uint64_t target = frames + count;
		while (frames < target) step();
	}
};
} // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	Bench b;
	check(b.read(kId) == 0x44324d53, "wrong transport identity");
	check(b.read(kVersion) == 0x00010001, "wrong fes.mister-shell version");

	// Release the core, then read the core magic as Main's first handshake does.
	b.write(kControl, 1);
	for (int i = 0; i < 2000; ++i) b.sys_cycle();
	const uint32_t original = b.read(kGpo);
	b.gpo(original & ~kCoreIdStrobe);
	for (int i = 0; i < 200; ++i) b.sys_cycle();
	check(b.read(kGpi) == 0x5ca623a4, "core magic missing while gp_out[31] is low");
	b.gpo((original & ~kCoreIdStrobe) | kCoreIdStrobe);
	for (int i = 0; i < 200; ++i) b.sys_cycle();
	check(((b.read(kGpi) >> 18) & 3) == 1, "io_ver is not 1");

	// CONF_STR over UIO 0x14: word n (n >= 1) returns byte n-1.
	const std::string expected = "Template;;-;O[122:121],Aspect ratio,Original,Full Screen,[ARC1],[ARC2];";
	std::vector<uint16_t> request(expected.size() + 1, 0);
	request[0] = 0x14;
	const auto reply = b.exchange(kUserSelect, request);
	std::string conf;
	for (size_t i = 1; i < reply.size(); ++i) conf.push_back(char(reply[i] & 0xff));
	check(conf == expected, "CONF_STR read back as '" + conf + "'");

	// sys_top's own reply: 0x42 reports a running frame counter.
	const auto frame0 = b.exchange(kUserSelect, {0x42});
	check(frame0.at(0) & 0x100, "UIO 0x42 has no frame-valid bit");

	// Status over UIO 0x1E: noise colour Red is status[4:3] = 1.
	b.exchange(kUserSelect, {0x1e, 1u << 3, 0, 0, 0, 0, 0, 0, 0});
	check(b.read(kFault) == 0, "a transport fault was recorded");

	// Let the scaler take the geometry, then watch two whole frames.
	b.run_frames(4);
	const uint32_t picture = b.read(kPicture);
	const unsigned width = (picture >> 16) & 0xfff, height = picture & 0xfff;
	std::cout << "native picture " << width << "x" << height << '\n';
	check(b.read(kStatus) & 8, "PICTURE_VALID not set");
	check(height == 240 && width >= 520 && width <= 540, "unexpected native size");
	b.reset_observation();
	b.run_frames(2);
	std::cout << "output picture x " << b.min_x << ".." << b.max_x << " y " << b.min_y << ".." << b.max_y
		  << ", " << b.lit << " lit pixels, " << b.de_count << " active per frame\n";
	check(b.de_count == 1280u * 720u, "720p raster does not have 1280x720 active pixels");
	check(b.min_y <= 2 && b.max_y >= 717, "picture does not fill the 720 lines (3x 240)");
	check(b.min_x >= 155 && b.max_x <= 1124, "picture is not a centred 4:3 (960 wide)");
	check(b.min_x <= 170 && b.max_x >= 1110, "picture is narrower than 960");
	check(b.wrong_colour == 0, "status write did not select red noise");
	check(b.lit > 960u * 720u / 4, "too few lit pixels for the noise picture");

	// Template's "Full Screen" (status[122:121] = 1) is VIDEO_ARX = VIDEO_ARY = 0,
	// upstream's full-screen ratio: the picture fills the 1280 columns.
	b.exchange(kUserSelect, {0x1e, 1u << 3, 0, 0, 0, 0, 0, 0, 1u << 9});
	b.run_frames(4);
	b.reset_observation();
	b.run_frames(2);
	std::cout << "full screen x " << b.min_x << ".." << b.max_x << " y " << b.min_y << ".." << b.max_y << '\n';
	check(b.min_x <= 2 && b.max_x >= 1277, "full screen picture does not fill the 1280 columns");
	check(b.min_y <= 2 && b.max_y >= 717, "full screen picture does not fill the 720 lines");
	check(b.wrong_colour == 0, "full screen lost the red noise");

	const auto frame1 = b.exchange(kUserSelect, {0x42});
	check((frame1.at(0) & 0xff) != (frame0.at(0) & 0xff), "UIO 0x42 frame counter did not move");
	std::cout << "fes.mister-shell bench: PASS\n";
	return 0;
}
