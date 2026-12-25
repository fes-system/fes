// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell read capture bench: the capture fixture's controller
// (sim/sdram_capture/rtl/scan.sv) reading through sys/fes_sdram_capture.v,
// against a model of the board's SDRAM chip that answers when a real one
// would.
//
// Time runs in 56ths of the controller's clock. The controller's clock rises
// at tick 0 of each clock and DRAM_CLK, its inverse, at tick 28. The capture
// clock rises at tick 50, as the fixture's PLL sets it (7937 ps of 8889). The
// chip takes a command on DRAM_CLK's rising edge and drives each word of a
// read from kDelay ticks after the DRAM_CLK edge that launches it (CAS
// latency - 1 clocks after the READ, then one a clock) until kDelay ticks
// after the next: the data sheet's window moved by the board's clock-out and
// data-in delays, which the bench takes as 50 ticks (7.9 ns), the middle
// of what the build's timing analysis admits for this sample point. Outside a
// word's window the pins carry a value no word has.
//
// The model checks the controller's use of the chip: the power-up sequence
// and both mode registers, ACTIVE only on a closed bank and column commands
// only on an open one, tRCD, tRAS, tRC, tRP, tWR and tRFC in the controller's
// own clock counts (enough up to 126 MHz), a refresh often enough, and that DQ
// is never driven from both ends. The bench then requires two matching scans
// (every word written and read back as itself and as its complement) and a
// third begun.
//
// --late moves the chip's words a clock later. The run must then end in a
// mismatch: it shows the bench would notice a capture that took the wrong
// clock's word.
#include "Vcapture_bench.h"
#include <verilated.h>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <iostream>
#include <map>
#include <string>
#include <tuple>

namespace {
constexpr unsigned kCasLatency = 3, kBurst = 4;
constexpr int kTicks = 56, kDramRise = 28, kCaptureRise = 50, kCaptureFall = 22, kDelay = 50;
// Clocks at 126 MHz for the IS42VM16320G-6 (parts.toml).
constexpr int64_t kRcd = 3, kRas = 6, kRc = 8, kRp = 3, kWr = 2, kRfc = 11, kMrd = 2;
constexpr int64_t kRefreshEvery = 200 + 64;
constexpr unsigned kGroups = 64;

void check(bool ok, const std::string& message)
{
	if (!ok) {
		std::cerr << "MiSTer shell capture bench: " << message << '\n';
		std::exit(1);
	}
}

struct Drive {
	int64_t from, until;
	uint16_t word;
};

struct Chip {
	int delay_ticks;
	std::map<std::tuple<unsigned, unsigned, unsigned>, uint16_t> words;
	std::deque<Drive> driving;
	int64_t clock = 0;  // DRAM_CLK rising edges seen
	int open_row[4] = {-1, -1, -1, -1};
	int64_t opened[4] = {-100, -100, -100, -100}, closes[4] = {-100, -100, -100, -100};
	int64_t busy_until = 0, last_refresh = -1;
	bool mode_set = false, extended_set = false;
	unsigned refreshes = 0, writes = 0, reads = 0, commands = 0, precharges = 0;
	uint16_t junk = 0x1d1d;

	// One rising DRAM_CLK edge at time now: the chip samples the command pins.
	void edge(Vcapture_bench& t, int64_t now)
	{
		++clock;
		for (unsigned bank = 0; bank < 4; ++bank)
			if (open_row[bank] >= 0 && closes[bank] > opened[bank] && clock >= closes[bank]) open_row[bank] = -1;
		check(t.dram_cke, "CKE low");
		if (mode_set && extended_set)
			check(clock - last_refresh <= kRefreshEvery, "no refresh for " + std::to_string(clock - last_refresh) + " clocks");
		if (t.dram_cs_n) return;
		const unsigned code = t.dram_ras_n << 2 | t.dram_cas_n << 1 | t.dram_we_n;
		if (code == 0b111) return;
		const unsigned bank = t.dram_ba, address = t.dram_addr;
		++commands;
		check(clock >= busy_until, "a command inside tRFC or tMRD");
		switch (code) {
		case 0b011:  // ACTIVE
			check(mode_set && extended_set, "ACTIVE before both mode registers");
			check(open_row[bank] < 0, "ACTIVE on an open bank");
			check(clock - closes[bank] >= kRp, "ACTIVE before tRP");
			check(clock - opened[bank] >= kRc, "ACTIVE before tRC");
			open_row[bank] = int(address);
			opened[bank] = clock;
			break;
		case 0b100:  // WRITE
		case 0b101: {  // READ
			check(open_row[bank] >= 0, "a column command on a closed bank");
			check(clock - opened[bank] >= kRcd, "a column command before tRCD");
			const unsigned column = address & 0x3ffu;
			if (code == 0b100) {
				check(t.dram_dq__en == 0xffff, "WRITE without the controller driving DQ");
				check(t.dram_dqm == 0, "WRITE with a byte masked");
				words[std::make_tuple(bank, unsigned(open_row[bank]), column)] = t.dram_dq__out;
				++writes;
				// Auto-precharge: the row closes tWR after this word.
				if (address & 0x400) {
					check(clock + 1 + kWr - opened[bank] >= kRas, "a row closed before tRAS");
					closes[bank] = clock + 1 + kWr;
				}
			} else {
				check(address & 0x400, "READ without auto-precharge");
				check((column & 3u) == 0, "a burst that does not start on a multiple of four");
				// Word k is launched by the DRAM_CLK edge CAS latency - 1 + k clocks on.
				for (unsigned k = 0; k < kBurst; ++k) {
					const auto key = std::make_tuple(bank, unsigned(open_row[bank]), column + k);
					check(words.count(key), "a read of a word never written");
					const int64_t launch = now + int64_t(kCasLatency - 1 + k) * kTicks;
					driving.push_back({launch + delay_ticks, launch + kTicks + delay_ticks, words[key]});
				}
				++reads;
				check(clock + kBurst - opened[bank] >= kRas, "a row closed before tRAS");
				closes[bank] = clock + kBurst;
			}
			break;
		}
		case 0b010:  // PRECHARGE (the controller sends it only at power-up, to all banks)
			check(address & 0x400, "PRECHARGE of one bank");
			for (unsigned b = 0; b < 4; ++b) {
				check(open_row[b] < 0, "PRECHARGE with a row open");
				closes[b] = clock;
			}
			++precharges;
			break;
		case 0b000:  // LOAD MODE
			check(precharges == 1 && refreshes >= 2, "a mode register before precharge and two refreshes");
			if (bank == 0) {
				// CAS latency 3, sequential bursts of four, single writes.
				check(address == 0b0001000110010u, "unexpected mode register " + std::to_string(address));
				mode_set = true;
			} else {
				check(bank == 2 && address == 0, "unexpected extended mode register");
				extended_set = true;
				last_refresh = clock;
			}
			busy_until = clock + kMrd;
			break;
		case 0b001:  // REFRESH
			for (unsigned b = 0; b < 4; ++b) {
				check(open_row[b] < 0, "REFRESH with a row open");
				check(clock - closes[b] >= kRp, "REFRESH before tRP");
			}
			++refreshes;
			last_refresh = clock;
			busy_until = clock + kRfc;
			break;
		default:
			check(false, "unexpected SDRAM command " + std::to_string(code));
		}
	}

	// The pins at time now.
	void pins(Vcapture_bench& t, int64_t now)
	{
		while (!driving.empty() && driving.front().until <= now) driving.pop_front();
		const bool drive = !driving.empty() && driving.front().from <= now;
		check(!(drive && t.dram_dq__en), "DQ driven by both the chip and the controller");
		if (drive) t.dram_dq = driving.front().word;
		else {
			// Between words: never a word of the test, and never twice the same.
			junk = uint16_t(junk * 0x6255u + 0x3619u);
			t.dram_dq = junk;
		}
	}
};
}  // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	const bool late = argc > 1 && std::strcmp(argv[1], "--late") == 0;
	Vcapture_bench t;
	Chip chip;
	chip.delay_ticks = late ? kDelay + kTicks : kDelay;
	t.clk = t.clk_capture = 0;
	t.reset = 1;
	bool last_dram = false;
	int64_t now = 0;
	const int64_t limit = int64_t(kTicks) * 400000;
	for (; now < limit; ++now) {
		const int tick = int(now % kTicks);
		if (tick == 0) t.clk = 1;
		if (tick == kDramRise) t.clk = 0;
		if (tick == kCaptureRise) t.clk_capture = 1;
		if (tick == kCaptureFall) t.clk_capture = 0;
		if (now == 20 * kTicks + 1) t.reset = 0;
		chip.pins(t, now);
		t.eval();
		check(t.dram_clk == !t.clk, "DRAM_CLK is not the controller's clock inverted");
		if (t.dram_clk && !last_dram) chip.edge(t, now);
		last_dram = t.dram_clk;
		if (t.result == 2 || (t.result == 1 && t.scans >= 2 && chip.writes > 2u * kGroups * kBurst)) break;
	}
	if (late) {
		check(t.result == 2, "words a clock late were not noticed");
		std::cout << "MiSTer shell capture bench: PASS (words a clock late: mismatch noticed)\n";
		return 0;
	}
	check(t.result != 2, "read-back mismatch");
	check(t.result == 1 && t.scans >= 2, "two scans did not finish");
	check(chip.reads >= 2u * kGroups && chip.writes > 2u * kGroups * kBurst, "unexpected SDRAM traffic: " +
	      std::to_string(chip.writes) + " writes, " + std::to_string(chip.reads) + " reads");
	check(chip.words.size() == kGroups * kBurst, "unexpected number of words written");
	std::cout << "MiSTer shell capture bench: PASS (" << chip.commands << " commands, " << chip.writes << " writes, "
	          << chip.reads << " bursts of four read, " << chip.refreshes << " refreshes, two scans matched)\n";
	return 0;
}
