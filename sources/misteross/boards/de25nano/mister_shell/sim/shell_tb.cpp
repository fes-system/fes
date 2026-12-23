// SPDX-License-Identifier: GPL-2.0-or-later
// fes.mister-shell 1.6 bench: an upstream MiSTer emu (Template_MiSTer)
// behind fes_de25_mister_shell. The host side grants the HPS DDR capture window
// through window_*, releases RUN, verifies the core magic, CONF_STR over UIO 0x14,
// UIO 0x1E red-noise selection, raw FV56 (RGB565) frames + RAST beacons written
// through win_* into HPS DDR, MENU_CONTROL(1, ...) crop toggle, UIO 0x42 frame
// counter advance, and clean window quiesce on RUN=0.
#include "Vfes_de25_mister_shell.h"
#include "Vfes_de25_mister_shell___024root.h"
#include <verilated.h>
#include <algorithm>
#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <string>
#include <vector>

namespace {
constexpr uint32_t kId = 0x00, kVersion = 0x04, kControl = 0x08, kGpo = 0x0c, kGpi = 0x10,
                   kStatus = 0x14, kDisplay = 0x18, kReply = 0x1c, kFault = 0x20, kPicture = 0x24, kAspect = 0x34,
                   kAudioCapCsr = 0x38, kAudioCapPop = 0x3c;
constexpr uint32_t kStrobe = 1u << 17, kUserSelect = 1u << 20, kFileSelect = 1u << 18,
                   kCoreIdStrobe = 1u << 31;
constexpr uint32_t kWindowGrantBase = 0x80000000u;
constexpr uint32_t kWindowGrantSpan = 0x10000000u;
constexpr uint32_t kCaptureOffset = 0x00A00000u;
constexpr uint32_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr uint32_t kCaptureTotalBytes = 3u * kCaptureSlotBytes;
constexpr uint32_t kCaptureStrideWords = 400u;
constexpr uint32_t kFv56Magic = 0x36355646u;
constexpr uint32_t kRastMagic = 0x52415354u;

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
	uint64_t next_sys = 5000, next_machine = 10000, next_pixel = 6734;
	uint64_t sys_edges = 0, machine_edges = 0;
	uint64_t frames = 0;
	bool last_vs = false;

	// Simulated HPS DDR capture window backing store (6 MiB = 3 x 2 MiB slots).
	std::vector<uint32_t> capture_ddr = std::vector<uint32_t>(kCaptureTotalBytes / 4u, 0u);
	uint32_t win_cur_addr = 0;
	uint32_t win_rem = 0;
	bool win_resp_next = false;

	Bench()
	{
		t.clk_sys = t.machine_clk = t.pixel_clk = 0;
		t.reset_n = t.pixel_reset_n = t.scanout_reset_n = t.machine_reset_n = 0;
		t.video_ready = t.stream_ready = 0;
		t.clock_fault = 0;
		t.computer_read = t.computer_write = 0;
		t.computer_byteenable = 0xf;
		t.scanout_read = t.scanout_write = 0;
		t.scanout_byteenable = 0xf;
		t.avm_waitrequest = 0;
		t.avm_readdatavalid = 0;
		t.window_read = t.window_write = 0;
		t.window_byteenable = 0xf;
		t.win_waitrequest = 0;
		t.win_readdatavalid = 0;
		t.win_writeresponsevalid = 0;
		t.win_response = 0;
		t.eval();
		for (int i = 0; i < 40; ++i) sys_cycle();
		t.reset_n = t.pixel_reset_n = t.scanout_reset_n = t.machine_reset_n = 1;
		t.video_ready = t.stream_ready = 1;
		for (int i = 0; i < 40; ++i) sys_cycle();
		grant_window(kWindowGrantBase, 1u);
	}

	// Advance to the next clock edge of any clock.
	void step()
	{
		const uint64_t next = std::min(next_sys, std::min(next_machine, next_pixel));
		if (next == next_machine) {
			if (!t.machine_clk) {
				t.win_writeresponsevalid = win_resp_next ? 1 : 0;
				win_resp_next = false;
				if (t.win_write && !t.win_waitrequest) {
					if (win_rem == 0) {
						win_cur_addr = t.win_address;
						win_rem = t.win_burstcount;
					}
					const uint32_t offset = win_cur_addr - kWindowGrantBase;
					check(offset >= kCaptureOffset && offset + 16u <= kCaptureOffset + kCaptureTotalBytes,
					      "win_write escaped capture window: offset=" + std::to_string(offset));
					const uint32_t word_base = (offset - kCaptureOffset) / 4u;
					const uint32_t mask = t.win_byteenable;
					for (unsigned lane = 0; lane < 4; ++lane) {
						uint32_t next_word = capture_ddr[word_base + lane];
						const uint32_t val = t.win_writedata[lane];
						for (unsigned b = 0; b < 4; ++b) {
							if ((mask >> (lane * 4 + b)) & 1u) {
								const uint32_t bmask = 0xFFu << (b * 8);
								next_word = (next_word & ~bmask) | (val & bmask);
							}
						}
						capture_ddr[word_base + lane] = next_word;
					}
					win_cur_addr += 16u;
					--win_rem;
					if (win_rem == 0) win_resp_next = true;
				}
			}
			t.machine_clk = !t.machine_clk;
			next_machine += 10000;
			if (t.machine_clk) ++machine_edges;
		}
		if (next == next_sys) {
			t.clk_sys = !t.clk_sys;
			next_sys += 5000;
			if (t.clk_sys) ++sys_edges;
		}
		bool pixel_rise = false;
		if (next == next_pixel) {
			t.pixel_clk = !t.pixel_clk;
			next_pixel += 6734;
			pixel_rise = t.pixel_clk;
		}
		t.eval();
		if (pixel_rise) {
			if (t.video_vs && !last_vs) ++frames;
			last_vs = t.video_vs;
		}
	}

	// Run until the next rising system edge has been evaluated.
	void sys_cycle()
	{
		const uint64_t start = sys_edges;
		while (sys_edges == start) step();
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

	void window_write(uint32_t address, uint32_t value)
	{
		t.window_address = address;
		t.window_writedata = value;
		t.window_byteenable = 0xf;
		t.window_write = 1;
		t.eval();
		for (int i = 0; i < 16; ++i) {
			const bool accepted = !t.window_waitrequest;
			sys_cycle();
			if (accepted) {
				t.window_write = 0;
				check(t.window_writeresponsevalid && t.window_response == 0, "window write refused");
				return;
			}
		}
		check(false, "window write stalled");
	}

	uint32_t window_read(uint32_t address)
	{
		t.window_address = address;
		t.window_read = 1;
		t.eval();
		for (int i = 0; i < 16; ++i) {
			const bool accepted = !t.window_waitrequest;
			sys_cycle();
			if (accepted) {
				t.window_read = 0;
				check(t.window_readdatavalid && t.window_response == 0, "window read refused");
				return t.window_readdata;
			}
		}
		check(false, "window read stalled");
		return 0;
	}

	void grant_window(uint32_t base, uint32_t generation)
	{
		bool ready = false;
		for (int i = 0; i < 128; ++i) {
			if ((window_read(0x08) & 0x06u) == 0x06u) { ready = true; break; }
			sys_cycle();
		}
		check(ready, "window never reported held+drained before grant");
		window_write(0x10, base);
		window_write(0x14, 0);
		window_write(0x18, kWindowGrantSpan);
		window_write(0x1c, generation);
		window_write(0x20, 0);
		window_write(0x0c, 1);
		check((window_read(0x08) & 0x09u) == 0x01u, "window grant failed");
		check(window_read(0x24) == 0, "window reported fault on initial grant");
		for (int i = 0; i < 16; ++i) sys_cycle();
	}

	uint32_t display_exchange(uint8_t opcode, uint8_t index, uint16_t arg, bool* error_out = nullptr)
	{
		const uint32_t prev_reply = read(kReply);
		check(!(prev_reply & 0x80000000u), "display busy before command");
		write(kDisplay, (uint32_t(opcode) << 24) | (uint32_t(index) << 16) | arg);
		uint32_t reply = prev_reply;
		for (int i = 0; i < 200; ++i) {
			reply = read(kReply);
			if (!(reply & 0x80000000u) && ((reply ^ prev_reply) & (1u << 30))) break;
			sys_cycle();
		}
		check(!(reply & 0x80000000u) && ((reply ^ prev_reply) & (1u << 30)), "display reply never arrived");
		if (error_out) *error_out = bool(reply & (1u << 16));
		else check(!(reply & (1u << 16)), "display command rejected");
		return reply & 0xffffu;
	}

	uint32_t capture_word(unsigned slot, uint32_t byte_offset) const
	{
		return capture_ddr[(slot * kCaptureSlotBytes + byte_offset) / 4u];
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
	check(b.read(kVersion) == 0x0001000d, "wrong fes.mister-shell version");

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

	// Let capture measure the native geometry and commit complete FV56 frames to HPS DDR.
	b.run_frames(5);
	const uint32_t picture = b.read(kPicture);
	const unsigned width = (picture >> 16) & 0xfff, height = picture & 0xfff;
	std::cout << "native picture " << width << "x" << height << '\n';
	check(b.read(kStatus) & 8, "PICTURE_VALID not set");
	check(height == 240 && width >= 520 && width <= 540, "unexpected native size");

	bool found_fv56 = false;
	uint64_t lit = 0, wrong_colour = 0;
	for (int attempt = 0; attempt < 8 && !found_fv56; ++attempt) {
		for (unsigned slot = 0; slot < 3 && !found_fv56; ++slot) {
			const uint32_t seq = b.capture_word(slot, kCaptureSlotBytes - 64u);
			const uint32_t dims = b.capture_word(slot, kCaptureSlotBytes - 60u);
			const uint32_t fmt_seq = b.capture_word(slot, kCaptureSlotBytes - 24u);
			const uint32_t fmt_magic = b.capture_word(slot, kCaptureSlotBytes - 20u);
			const uint32_t rast = b.capture_word(0, kCaptureSlotBytes - 28u);
			if (seq >= 2 && dims == ((height << 16) | width) && fmt_seq == seq &&
			    fmt_magic == kFv56Magic && rast == kRastMagic) {
				found_fv56 = true;
				lit = 0;
				wrong_colour = 0;
				for (unsigned y = 0; y < height; ++y) {
					const uint32_t row_base = (slot * kCaptureSlotBytes / 4u) + y * kCaptureStrideWords;
					for (unsigned x = 0; x < width; ++x) {
						const uint32_t w = b.capture_ddr[row_base + (x >> 1)];
						const uint16_t px = uint16_t((x & 1u) ? (w >> 16) : (w & 0xffffu));
						if (px) {
							++lit;
							if ((px & 0x07FFu) != 0) ++wrong_colour;
						}
					}
				}
			}
		}
		if (!found_fv56) b.run_frames(1);
	}
	std::cout << "FV56 capture lit=" << lit << " wrong_colour=" << wrong_colour << '\n';
	check(found_fv56, "FV56 capture slot + RAST beacon did not commit cleanly");
	check(wrong_colour == 0, "status write did not select red noise in FV56 pixels");
	check(lit > uint64_t(width) * height / 4, "too few lit pixels captured in FV56");
	check(b.window_read(0x24) == 0, "window reported fault during capture");

	// Verify MENU_CONTROL(index=1) CPU-HDMI crop control lifecycle.
	auto& root = *b.t.rootp;
	bool err = false;
	b.display_exchange(0x14, 1, 1, &err);
	check(err, "cpu-hdmi accepted while display is quiesced");
	b.display_exchange(0x13, 0, 1);  // MENU_CONFIGURE layout 1
	b.display_exchange(0x14, 0, 1);  // MENU_CONTROL enable
	for (int i = 0; i < 8; ++i) b.sys_cycle();
	b.display_exchange(0x14, 1, 9, &err);
	check(err, "cpu-hdmi accepted invalid argument");
	b.display_exchange(0x14, 1, 7);  // enable + suppress + crop_960
	for (int i = 0; i < 8; ++i) b.sys_cycle();
	check(root.fes_de25_mister_shell__DOT__crop_960_sys == 1, "crop_960_sys did not assert");
	b.display_exchange(0x14, 1, 0);
	for (int i = 0; i < 8; ++i) b.sys_cycle();
	check(root.fes_de25_mister_shell__DOT__crop_960_sys == 0, "crop_960_sys did not clear");

	// ASPECT (1.8) follows the core's VIDEO_ARX:VIDEO_ARY as its Aspect ratio
	// option (status[122:121]) changes: 4:3, then 0:0 (full screen), then 1:0.
	const uint32_t shapes[] = {4u << 16 | 3u, 0u, 1u << 16};
	for (unsigned option = 0; option < 3; ++option) {
		b.exchange(kUserSelect, {0x1e, 1u << 3, 0, 0, 0, 0, 0, 0, uint16_t(option << 9)});
		for (int i = 0; i < 400; ++i) b.sys_cycle();
		const uint32_t shape = b.read(kAspect);
		check(shape == shapes[option], "ASPECT is " + std::to_string(shape) + " at option " + std::to_string(option));
		// The capture FIFO (1.10) beside it: neither register answers for the
		// other, and popping or clearing leaves the shape alone.
		check(b.read(kAudioCapCsr) >> 16 == 0x4143u, "AUDIO_CAP_CSR has no magic");
		b.read(kAudioCapPop);
		b.write(kAudioCapCsr, 1);
		check((b.read(kAudioCapCsr) & 0xfffu) <= 1u, "AUDIO_CAP_CSR did not clear");
		check(b.read(kAspect) == shapes[option], "the capture registers changed ASPECT");
	}

	const auto frame1 = b.exchange(kUserSelect, {0x42});
	check((frame1.at(0) & 0xff) != (frame0.at(0) & 0xff), "UIO 0x42 frame counter did not move");

	// Quiesce via CONTROL.RUN=0 and verify the HPS window drains cleanly without faults.
	b.write(kControl, 0);
	bool drained = false;
	for (int i = 0; i < 2048; ++i) {
		if ((b.window_read(0x08) & 0x06u) == 0x06u) { drained = true; break; }
		b.sys_cycle();
	}
	check(drained, "window did not report held+drained after RUN=0");
	check(b.window_read(0x24) == 0, "window reported fault on shutdown");

	std::cout << "fes.mister-shell bench: PASS\n";
	return 0;
}
