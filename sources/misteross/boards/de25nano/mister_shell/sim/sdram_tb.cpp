// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2 SDRAM bench: the shell with sim/sdram_probe as its
// core, and a model of the board's first SDRAM chip on the DRAM pins. The
// host releases RUN; the probe writes words across banks, rows and columns,
// rewrites one with its upper byte masked, and reads them back; then it
// retunes its PLL through pll_cfg and does it all again, and prints its
// verdict on UART_TXD, which the host reads from the UART register.
//
// The model checks what the shell is responsible for: the pins carry the
// core's commands, addresses and masks, DQ passes both ways through the one
// inout and is never driven by both ends, the second chip stays deselected,
// and DRAM_CLK is CLK_50M inverted (the probe's clock is the bench PLL's
// pass-through of it). It answers a READ with zero delay: tAC, tOH and the
// board's flight times are the pins' STA constraints, not the bench's.
#include "Vfes_de25_mister_shell.h"
#include "Vfes_de25_mister_shell___024root.h"
#include <verilated.h>
#include <cstdint>
#include <cstdlib>
#include <iostream>
#include <map>
#include <string>
#include <tuple>

namespace {
constexpr uint32_t kControl = 0x08, kDisplay = 0x18, kReply = 0x1c, kUart = 0x28;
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
	bool track_video = false, prev_hs = false, saw_hs_rise = false, raster_locked = false;
	uint64_t hs_rise_edge = 0, hs_periods = 0, hs_high = 0, aligned_checks = 0;

	Bench()
	{
		t.clk_sys = t.machine_clk = t.pixel_clk = 0;
		t.reset_n = t.pixel_reset_n = t.scanout_reset_n = 0;
		t.computer_read = t.computer_write = 0;
		t.computer_byteenable = 0xf;
		t.scanout_read = t.scanout_write = 0;
		t.avm_waitrequest = 0;
		t.avm_readdatavalid = 0;
		t.video_ready = t.stream_ready = 0;
		t.clock_fault = 0;
		t.eval();
		for (int i = 0; i < 40; ++i) sys_cycle();
		t.reset_n = t.pixel_reset_n = t.scanout_reset_n = 1;
		t.video_ready = t.stream_ready = 1;
		for (int i = 0; i < 40; ++i) sys_cycle();
	}

	void observe_pixel()
	{
		if (!track_video) return;
		auto& root = *t.rootp;
		const bool aligned = root.fes_de25_mister_shell__DOT__raster_aligned;
		if (aligned) {
			raster_locked = true;
			check(root.fes_de25_mister_shell__DOT__picture_vs == root.fes_de25_mister_shell__DOT__display__DOT__video_vs &&
			      root.fes_de25_mister_shell__DOT__picture_hs == root.fes_de25_mister_shell__DOT__display__DOT__video_hs,
			      "scaler VS/HS diverged from min_scanout after raster_aligned");
			++aligned_checks;
		}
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
	check((reply & 0xffffu) == 1280u, "unexpected display picture width: " + std::to_string(reply & 0xffffu));

	// Observe at least two full 720p60 frames on pixel_clk to verify raster alignment and HS continuity.
	b.track_video = true;
	const uint64_t target_pixels = b.pixel_edges + 1650ull * 750ull * 2ull + 2000ull;
	while (b.pixel_edges < target_pixels) b.step();
	check(b.raster_locked && b.aligned_checks >= 1650ull * 750ull, "scaler never locked to min_scanout raster");
	check(b.hs_periods >= 1500ull, "too few continuous HS periods observed");
	std::cout << "MiSTer shell SDRAM bench: PASS (" << b.chip.commands << " commands, " << b.chip.writes
	          << " writes, " << b.chip.reads << " reads, masked byte kept, two passes around a PLL retune, "
	          << "UART OK, display + " << b.hs_periods << " continuous 1650-px HS lines)\n";
	return 0;
}
