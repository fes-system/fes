// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.11 SDRAM bench: the shell with sim/sdram_probe as its
// core, and a model of the board's first SDRAM chip on the DRAM pins. The
// host releases RUN; the probe writes words across banks, rows and columns,
// rewrites one with its upper byte masked, and reads them back; then it
// retunes its PLL through pll_cfg and does it all again, and prints its
// verdict on UART_TXD, which the host reads from the UART register.
//
// The model checks what the shell is responsible for: the pins carry the
// core's commands, addresses and masks, DQ passes both ways through the one
// inout and is never driven by both ends, the second chip stays deselected
// in a one-chip build and takes the inverse of the core's nCS in a two-chip
// one (FES_SDRAM_CHIPS, the build's SDRAM_CHIPS; STATUS bit 7 says which),
// and DRAM_CLK is CLK_50M inverted (the probe's clock is the bench PLL's
// pass-through of it). It answers a READ with zero delay: tAC, tOH and the
// board's flight times are the pins' STA constraints, not the bench's.
#include "Vfes_de25_mister_shell.h"
#include "Vfes_de25_mister_shell___024root.h"
#include <verilated.h>
#include <cstdint>
#include <cstdlib>
#include <iostream>
#ifndef FES_SDRAM_CHIPS
#define FES_SDRAM_CHIPS 1
#endif
#include <map>
#include <set>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

namespace {
constexpr uint32_t kControl = 0x08, kStatus = 0x14, kDisplay = 0x18, kReply = 0x1c, kFault = 0x20,
                   kPicture = 0x24, kUart = 0x28, kAudioCapCsr = 0x38, kAudioCapPop = 0x3c;
constexpr uint32_t kWindowGrantBase = 0x80000000u, kWindowGrantSpan = 0x10000000u;
constexpr uint32_t kCaptureOffset = 0x00A00000u;
constexpr uint32_t kCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr uint32_t kCaptureTotalBytes = 3u * kCaptureSlotBytes;
constexpr uint32_t kCaptureStrideWords = 400u;
constexpr uint32_t kFv56Magic = 0x36355646u;
constexpr uint32_t kRastMagic = 0x52415354u;
constexpr unsigned kCasLatency = 2;

void check(bool ok, const std::string& message)
{
	if (!ok) {
		std::cerr << "MiSTer shell SDRAM bench: " << message << '\n';
		std::exit(1);
	}
}

struct Chip {
	std::map<std::tuple<unsigned, unsigned, unsigned>, uint16_t> words;
	int open_row[4] = {-1, -1, -1, -1};
	bool mode_set = false;
	unsigned commands = 0, writes = 0, reads = 0;
	// A read word in flight: further DRAM_CLK edges until it is driven, then until released.
	int lead = -1, held = 0;
	uint16_t pending = 0, driving = 0;
	bool drive = false;

	// One rising DRAM_CLK edge: the chip samples the command pins.
	void edge(Vfes_de25_mister_shell& t)
	{
		if (drive && --held == 0) drive = false;
		if (lead >= 0 && lead-- == 0) {
			drive = true;
			driving = pending;
			held = 1;
		}
		if (FES_SDRAM_CHIPS == 2)
			check(((t.dram_cs_n >> 1) & 1) == !(t.dram_cs_n & 1), "DRAM_CS_n[1] is not the core's nCS inverted");
		else
			check((t.dram_cs_n & 2) != 0, "the second SDRAM chip was selected");
		if (t.dram_cs_n & 1) return;
		const unsigned code = t.dram_ras_n << 2 | t.dram_cas_n << 1 | t.dram_we_n;
		const unsigned bank = t.dram_ba, address = t.dram_addr;
		++commands;
		switch (code) {
		case 0b011:  // ACTIVE
			check(mode_set, "ACTIVE before LOAD MODE");
			check(open_row[bank] < 0, "ACTIVE on an open bank");
			open_row[bank] = int(address);
			break;
		case 0b100:  // WRITE
		case 0b101: {  // READ
			check(open_row[bank] >= 0, "column command on a closed bank");
			const auto key = std::make_tuple(bank, unsigned(open_row[bank]), address & 0x3ffu);
			if (code == 0b100) {
				check(t.dram_dq__en == 0xffff, "WRITE without the core driving DQ");
				const uint16_t data = t.dram_dq__out, keep = (t.dram_dqm & 1 ? 0x00ff : 0) | (t.dram_dqm & 2 ? 0xff00 : 0);
				words[key] = (words.count(key) ? words[key] & keep : 0) | (data & ~keep);
				++writes;
			} else {
				pending = words.count(key) ? words[key] : 0xdead;
				// Driven from the edge CAS latency - 1 after this one, until the next.
				lead = int(kCasLatency) - 2;
				++reads;
			}
			if (address & 0x400) open_row[bank] = -1;  // auto-precharge
			break;
		}
		case 0b010:  // PRECHARGE
			if (address & 0x400) for (int& row : open_row) row = -1;
			else open_row[bank] = -1;
			break;
		case 0b000:  // LOAD MODE: CAS latency 2, burst 1, single writes
			check(((address >> 4) & 7) == kCasLatency && (address & 7) == 0, "unexpected mode register");
			mode_set = true;
			break;
		case 0b001:  // REFRESH
			break;
		default:
			check(false, "unexpected SDRAM command " + std::to_string(code));
		}
	}

	void pins(Vfes_de25_mister_shell& t)
	{
		check(!(drive && t.dram_dq__en), "DQ driven by both the chip and the core");
		t.dram_dq = drive ? driving : 0;
	}
};

struct Bench {
	Vfes_de25_mister_shell t;
	Chip chip;
	uint64_t next_sys = 5000, next_machine = 10000, next_pixel = 6734, sys_edges = 0, pixel_edges = 0;
	bool last_dram_clk = false;
	bool track_video = false, prev_hs = false, saw_hs_rise = false;
	uint64_t hs_rise_edge = 0, hs_periods = 0, hs_high = 0;

	std::vector<uint32_t> capture_ddr = std::vector<uint32_t>(kCaptureTotalBytes / 4u, 0u);
	uint32_t win_cur_addr = 0;
	uint32_t win_rem = 0;
	bool win_resp_next = false;

	Bench()
	{
		t.clk_sys = t.machine_clk = t.pixel_clk = 0;
		t.reset_n = t.pixel_reset_n = t.scanout_reset_n = t.machine_reset_n = 0;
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
		t.video_ready = t.stream_ready = 0;
		t.clock_fault = 0;
		t.eval();
		for (int i = 0; i < 40; ++i) sys_cycle();
		t.reset_n = t.pixel_reset_n = t.scanout_reset_n = t.machine_reset_n = 1;
		t.video_ready = t.stream_ready = 1;
		for (int i = 0; i < 40; ++i) sys_cycle();
		grant_window(kWindowGrantBase, 1u);
	}

	void observe_pixel()
	{
		if (!track_video) return;
		const bool hs = t.video_hs;
		if (hs && !prev_hs) {
			if (saw_hs_rise) {
				check(pixel_edges - hs_rise_edge == 1650,
				      "unexpected video_hs period: " + std::to_string(pixel_edges - hs_rise_edge));
				++hs_periods;
			}
			hs_rise_edge = pixel_edges;
			saw_hs_rise = true;
			hs_high = 1;
		} else if (hs) {
			++hs_high;
		} else if (prev_hs && saw_hs_rise) {
			check(hs_high == 40, "unexpected video_hs width: " + std::to_string(hs_high));
		}
		prev_hs = hs;
	}

	void step()
	{
		const uint64_t next = std::min(next_sys, std::min(next_machine, next_pixel));
		if (next == next_sys) {
			t.clk_sys = !t.clk_sys;
			next_sys += 5000;
			if (t.clk_sys) ++sys_edges;
		}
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
		}
		bool pixel_rise = false;
		if (next == next_pixel) {
			t.pixel_clk = !t.pixel_clk;
			next_pixel += 6734;
			pixel_rise = t.pixel_clk;
			if (pixel_rise) ++pixel_edges;
		}
		t.eval();
		if (pixel_rise) observe_pixel();
		check(t.dram_clk == !t.machine_clk || !chip.mode_set, "DRAM_CLK is not CLK_50M inverted");
		if (t.dram_clk && !last_dram_clk) chip.edge(t);
		last_dram_clk = t.dram_clk;
		chip.pins(t);
		t.eval();
	}

	void sys_cycle()
	{
		const uint64_t start = sys_edges;
		while (sys_edges == start) step();
	}

	uint32_t read(uint32_t address)
	{
		t.computer_address = address;
		t.computer_read = 1;
		sys_cycle();
		t.computer_read = 0;
		check(t.computer_readdatavalid, "read did not complete in one clock");
		const uint32_t value = t.computer_readdata;
		sys_cycle();
		return value;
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
};
} // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	Bench b;
	check(b.t.dram_dq__en == 0, "the core drove DQ while held in reset");
	b.write(kControl, 1);
	auto& root = *b.t.rootp;
	// Two passes: the probe retunes its PLL through pll_cfg after the first,
	// then restarts.
	auto& status = root.fes_de25_mister_shell__DOT__emu__DOT__probe__DOT__status;
	auto finish = [&](const char* pass) {
		for (int i = 0; i < 200000 && status == 0; ++i) b.sys_cycle();
		check(status != 0, std::string("the probe never finished its ") + pass + " pass");
		check(status == 1, std::string(pass) + " pass: read-back mismatch at word " +
		      std::to_string(root.fes_de25_mister_shell__DOT__emu__DOT__probe__DOT__failed_index));
	};
	finish("first");
	for (int i = 0; i < 2000 && status != 0; ++i) b.sys_cycle();
	check(root.fes_de25_mister_shell__DOT__emu__DOT__retuned && status == 0,
	      "the probe did not retune its PLL and start again");
	finish("second");
	// The second pass's rate: the bench's stand-in pll passes CLK_50M through.
	auto& emu_rate_done = root.fes_de25_mister_shell__DOT__emu__DOT__rate_done;
	for (int i = 0; i < 20000 && !emu_rate_done; ++i) b.sys_cycle();
	check(emu_rate_done && root.fes_de25_mister_shell__DOT__emu__DOT__rate0_ok,
	      "the probe did not measure both passes' clock rates (rate " +
	      std::to_string(root.fes_de25_mister_shell__DOT__emu__DOT__rate) + ")");
	const int rate = root.fes_de25_mister_shell__DOT__emu__DOT__rate;
	check(rate >= 4995 && rate <= 5005, "second pass rate " + std::to_string(rate) + ", not 5000");
	check(b.chip.writes == 34 && b.chip.reads == 32, "unexpected SDRAM traffic: " + std::to_string(b.chip.writes) +
	      " writes, " + std::to_string(b.chip.reads) + " reads");
	// The probe prints its verdict on UART_TXD once the second pass is done;
	// the host reads it from the UART register a byte at a time (1.2).
	std::string text;
	for (int i = 0; i < 4000000 && text.find('\n') == std::string::npos; ++i) {
		if (i % 1000) { b.sys_cycle(); continue; }
		const uint32_t word = b.read(kUart);
		check(!(word & 0x40000000u), "the shell's UART FIFO overflowed");
		if (word & 0x80000000u) text.push_back(char(word & 0xffu));
	}
	check(text == "SDRAM probe: match\n", "the probe printed \"" + text + "\"");
	check(!(b.read(kUart) & 0x80000000u), "the UART FIFO held more than the probe sent");
	// AUDIO_L and AUDIO_R stay apart, blended as each AUDIO_MIX setting asks.
	// The probe holds both levels and steps the setting, 0 to 3 and round. The
	// low-pass filter smooths each step over some 60 us, and the DC blocker takes
	// the levels out slowly, so levels are compared once the filter has settled:
	// each step moves both channels by the difference between the two blends.
	const std::pair<int, int> blends[] = {{16384, -4096}, {13824, -1536}, {11264, 1024}, {6144, 6144}};
	constexpr int kMoving = 500;     // well past the blocker's own drift
	constexpr int kSettled = 7000;   // 70 us of clk_sys; the probe holds a setting for 100 us
	constexpr int kTolerance = 250;  // the blocker's drift and the filter's last 1 %
	// Nothing plays until 84 ms after the probe's first level.
	for (int i = 0; i < 16000000 && !b.t.audio_left; ++i) b.sys_cycle();
	check(b.t.audio_left, "the probe's sound never started");
	int mix = -1, steps = 0;
	auto heard = [&] { return std::pair<int, int>(int16_t(b.t.audio_left), int16_t(b.t.audio_right)); };
	auto last = heard();
	for (int i = 0; i < 400000 && steps < 8; ++i) {
		b.sys_cycle();
		const auto now = heard();
		if (std::abs(now.first - last.first) <= kMoving && std::abs(now.second - last.second) <= kMoving) continue;
		for (int wait = 0; wait < kSettled; ++wait) b.sys_cycle();
		const auto level = heard();
		const std::pair<int, int> moved(level.first - last.first, level.second - last.second);
		last = level;
		// Only the step from 3 to 0 raises the left channel; count from there.
		if (mix < 0 && moved.first < kMoving) continue;
		const int from = mix < 0 ? 3 : mix, to = (from + 1) % 4;
		check(std::abs(moved.first - (blends[to].first - blends[from].first)) <= kTolerance &&
			std::abs(moved.second - (blends[to].second - blends[from].second)) <= kTolerance,
			"AUDIO_MIX " + std::to_string(from) + " to " + std::to_string(to) + " moved the audio pair by " +
			std::to_string(moved.first) + ", " + std::to_string(moved.second));
		mix = to;
		++steps;
	}
	check(steps == 8, "not every AUDIO_MIX setting was heard");
	// Verify the 1.10 0x4143 stereo audio capture FIFO on 0x38 / 0x3c.
	// The FIFO must hold pairs the shell played: note each one from here on.
	auto playing = [&] { return std::pair<int, int>(int16_t(b.t.audio_left), int16_t(b.t.audio_right)); };
	std::set<std::pair<int, int>> played{playing()};
	const uint32_t cap_csr0 = b.read(kAudioCapCsr);
	check((cap_csr0 >> 16) == 0x4143u, "AUDIO_CAP_CSR magic mismatch: " + std::to_string(cap_csr0));
	b.write(kAudioCapCsr, 1u);
	const uint32_t cap_after_clear = b.read(kAudioCapCsr);
	check((cap_after_clear >> 16) == 0x4143u, "AUDIO_CAP_CSR magic changed after clear");
	check((cap_after_clear & 0xfffu) == 0u && ((cap_after_clear >> 12) & 1u) == 1u &&
	      ((cap_after_clear >> 14) & 1u) == 0u, "AUDIO_CAP_CSR did not clear cleanly");
	// Empty pop returns 0 without faulting.
	check(b.read(kAudioCapPop) == 0u, "empty AUDIO_CAP_POP did not return 0");
	// Run long enough for several exact 48 kHz frames (2083.33 clk_sys edges each).
	for (int i = 0; i < 12000; ++i) {
		b.sys_cycle();
		played.insert(playing());
	}
	const uint32_t cap_csr1 = b.read(kAudioCapCsr);
	const uint32_t cap_level = cap_csr1 & 0xfffu;
	check(cap_level >= 4u, "AUDIO_CAP_CSR did not accumulate 48 kHz stereo frames: level=" + std::to_string(cap_level));
	bool saw_distinct_stereo = false;
	for (uint32_t i = 0; i < cap_level; ++i) {
		const uint32_t packed = b.read(kAudioCapPop);
		const int16_t l = int16_t(packed >> 16);
		const int16_t r = int16_t(packed & 0xffffu);
		check(played.count({l, r}) != 0, "unexpected captured stereo pair " + std::to_string(l) + ", " + std::to_string(r));
		if (l != r) saw_distinct_stereo = true;
	}
	check(saw_distinct_stereo, "0x4143 capture FIFO never delivered distinct L/R stereo samples");
	check(b.read(kFault) == 0u, "AUDIO_CAP_CSR/POP set FAULT bits");
	// Query session display info (MENU_INFO=0x12, PICTURE_WIDTH=0x10) through fes_de25_min_session_display.
	const uint32_t prev_reply = b.read(kReply);
	check(!(prev_reply & 0x80000000u), "display was unexpectedly busy before query");
	b.write(kDisplay, (0x12u << 24) | (0x10u << 16));
	uint32_t reply = prev_reply;
	for (int i = 0; i < 200; ++i) {
		reply = b.read(kReply);
		if (!(reply & 0x80000000u) && ((reply ^ prev_reply) & (1u << 30))) break;
	}
	check(!(reply & 0x80000000u) && ((reply ^ prev_reply) & (1u << 30)), "display reply never arrived");
	check(!(reply & (1u << 16)), "display query returned error");
	check((reply & 0xffffu) == 960u, "unexpected display picture width: " + std::to_string(reply & 0xffffu));

	// Observe at least two full 720p60 frames on pixel_clk to verify HS continuity
	// while SdramProbe outputs 320x240 FV56 frames into HPS DDR.
	b.track_video = true;
	const uint64_t target_pixels = b.pixel_edges + 1650ull * 750ull * 2ull + 2000ull;
	while (b.pixel_edges < target_pixels) b.step();
	check(b.hs_periods >= 1500ull, "too few continuous HS periods observed");
	check(b.read(kStatus) & 8u, "PICTURE_VALID not set during FV56 capture");
	check(((b.read(kStatus) >> 7) & 1) == (FES_SDRAM_CHIPS == 2), "STATUS SDRAM_TWO_CHIPS differs from the build");
	const uint32_t picture = b.read(kPicture);
	const unsigned cap_w = (picture >> 16) & 0xfffu, cap_h = picture & 0xfffu;
	check(cap_w == 320u && cap_h == 240u, "unexpected SdramProbe capture size: " +
	      std::to_string(cap_w) + "x" + std::to_string(cap_h));
	bool found_fv56 = false;
	uint64_t green_lit = 0;
	for (int attempt = 0; attempt < 4 && !found_fv56; ++attempt) {
		for (unsigned slot = 0; slot < 3 && !found_fv56; ++slot) {
			const uint32_t seq = b.capture_word(slot, kCaptureSlotBytes - 64u);
			const uint32_t dims = b.capture_word(slot, kCaptureSlotBytes - 60u);
			const uint32_t fmt_seq = b.capture_word(slot, kCaptureSlotBytes - 24u);
			const uint32_t fmt_magic = b.capture_word(slot, kCaptureSlotBytes - 20u);
			const uint32_t rast = b.capture_word(0, kCaptureSlotBytes - 28u);
			if (seq >= 2u && dims == ((240u << 16) | 320u) && fmt_seq == seq &&
			    fmt_magic == kFv56Magic && rast == kRastMagic) {
				found_fv56 = true;
				for (unsigned y = 0; y < 240u; ++y) {
					const uint32_t row_base = (slot * kCaptureSlotBytes / 4u) + y * kCaptureStrideWords;
					for (unsigned x = 0; x < 320u; ++x) {
						const uint32_t w = b.capture_ddr[row_base + (x >> 1)];
						const uint16_t px = uint16_t((x & 1u) ? (w >> 16) : (w & 0xffffu));
						if (px) ++green_lit;
					}
				}
			}
		}
		if (!found_fv56) {
			const uint64_t more = b.pixel_edges + 1650ull * 750ull;
			while (b.pixel_edges < more) b.step();
		}
	}
	check(found_fv56, "SdramProbe FV56 capture slot + RAST beacon did not commit");
	check(green_lit > 320u * 240u / 2u, "too few lit pixels in SdramProbe FV56 frame");
	check(b.window_read(0x24) == 0u, "window reported fault during FV56 capture");

	// Verify MENU_CONTROL(index=1) crop lifecycle while capture is running.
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

	// Quiesce via CONTROL.RUN=0 and verify window drains cleanly without faults.
	b.write(kControl, 0);
	bool drained = false;
	for (int i = 0; i < 2048; ++i) {
		if ((b.window_read(0x08) & 0x06u) == 0x06u) { drained = true; break; }
		b.sys_cycle();
	}
	check(drained, "window did not report held+drained after RUN=0");
	check(b.window_read(0x24) == 0u, "window reported fault on shutdown");

	std::cout << "MiSTer shell SDRAM bench: PASS (" << b.chip.commands << " commands, " << b.chip.writes
	          << " writes, " << b.chip.reads << " reads, masked byte kept, two passes around a PLL retune, "
	          << "UART OK, FV56 capture lit=" << green_lit << ", MENU_CONTROL(1) OK, drain OK, display + "
	          << b.hs_periods << " continuous 1650-px HS lines)\n";
	return 0;
}
