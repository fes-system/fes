// SPDX-License-Identifier: GPL-3.0-or-later
// Bench for the shell's file path (sim.py --file): the host sends files to
// the shell's hps_io both ways a runtime can, word by word over GP (every
// minor) and through the 1.6 file burst, and every word must reach ioctl_*
// in order at the addresses hps_io counts, whatever the core's ioctl_wait
// does. The core's clock is unrelated to the transport's and is run both
// faster and much slower than it. The burst's refusals (a FILE_DATA or
// FILE_COMMIT without a free bank, a commit of no words or of more than were
// written) must set FAULT bit 4 and change nothing, and a refused GP write
// must not be needed: the host never writes GPO while FILE_BUSY is set.
// From 1.11 a sector (UIO_SECTOR_RD) goes both ways too, and every word must
// reach sd_buff_* in order, with sd_ack held from the command to the end.
// From 1.12 the OSD target's 0x41 and 0x40 set and clear OSD_STATUS.
// The runtime's keyboard commands take the GP path to the user target: each
// must be one ps2_key change, and its bytes must leave on the PS/2 lines in
// order, up to the 31 the runtime lets wait in hps_io's FIFO.
// Its mount and sector commands must reach the slot they name, and a core's
// sector requests on it must be served whole in both directions.
#include "Vfile_bench.h"
#include "verilated.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <random>
#include <string>
#include <vector>

namespace {
constexpr uint32_t kGpo = 0x0c, kGpi = 0x10, kStatus = 0x14, kFault = 0x20, kVersion = 0x04,
                   kFileData = 0x2c, kFileCommit = 0x30;
constexpr uint32_t kStrobe = 1u << 17, kFileSelect = 1u << 18, kOsdSelect = 1u << 19, kUserSelect = 1u << 20;
constexpr uint32_t kStatusGpoBusy = 1, kStatusFault = 0x10, kStatusFileReady = 0x20, kStatusFileBusy = 0x40;
constexpr uint32_t kBankWords = 1024;

std::mt19937 rng(0x6e656f);
uint32_t rnd(uint32_t n) { return std::uniform_int_distribution<uint32_t>(0, n - 1)(rng); }

void check(bool ok, const std::string& message)
{
	if (!ok) {
		std::fprintf(stderr, "file bench: %s\n", message.c_str());
		std::exit(1);
	}
}

struct Bench {
	Vfile_bench t;
	uint64_t next_sys = 5000, next_core = 0, core_half = 0;
	uint64_t sys_edges = 0, core_edges = 0;
	// The core's ioctl_wait: off, or held for a run of core clocks.
	int wait_run = 0, wait_percent = 0;
	struct Write { uint32_t addr; uint16_t data; };
	std::vector<Write> writes, sector;
	uint16_t index = 0xffff;
	// The PS/2 line: one frame of 11 bits, each taken on a falling clock.
	std::vector<uint8_t> ps2;
	uint32_t ps2_frame = 0;
	int ps2_bits = 0;
	bool ps2_clk = true, ps2_on = false;
	uint64_t ps2_worst = 0, ps2_last = 0;
	// The core's side of SD slot 2: its sector buffer, read a clock late as
	// block RAM is, and each mount it was told of.
	struct Mounted { uint8_t slots; bool read_only; uint64_t size; };
	std::vector<Mounted> mounted;
	std::vector<uint16_t> sd_buffer = std::vector<uint16_t>(16384);
	uint16_t sd_address = 0;
	uint8_t img_last = 0, sd_acked = 0;

	explicit Bench(uint64_t core_period_ps)
	{
		core_half = core_period_ps / 2;
		next_core = core_half;
		t.clk_sys = t.core_clk = 0;
		t.reset_n = 0;
		t.read = t.write = 0;
		t.byteenable = 0xf;
		t.ioctl_wait = 0;
		t.sd_rd = 0;
		t.sd_lba = 0;
		t.eval();
		for (int i = 0; i < 20; ++i) sys_cycle();
		t.reset_n = 1;
		for (int i = 0; i < 20; ++i) sys_cycle();
		// Main raises gp_out[31] after reading the core magic; gp_in is the
		// core's word from then on.
		write(kGpo, 1u << 31);
		for (int i = 0; i < 200; ++i) sys_cycle();
	}

	void step()
	{
		const uint64_t next = std::min(next_sys, next_core);
		if (next == next_core) {
			t.core_clk = !t.core_clk;
			next_core += core_half;
			if (t.core_clk) {
				++core_edges;
				t.eval();
				if (t.ioctl_wr && t.ioctl_download) {
					writes.push_back({t.ioctl_addr, t.ioctl_dout});
					index = t.ioctl_index;
				}
				if (t.sd_buff_wr) {
					check(t.sd_ack, "a sector word without sd_ack");
					sector.push_back({t.sd_buff_addr, t.sd_buff_dout});
				}
				ps2_sample();
				sd_sample();
				// Change ioctl_wait after the edge, as a core's own register would.
				if (wait_run > 0) --wait_run;
				else if (wait_percent && rnd(100) < uint32_t(wait_percent)) wait_run = 1 + (rnd(8) ? rnd(4) : rnd(200));
				t.ioctl_wait = wait_run > 0;
			}
		}
		if (next == next_sys) {
			t.clk_sys = !t.clk_sys;
			next_sys += 5000;
			if (t.clk_sys) ++sys_edges;
		}
		t.eval();
	}

	void sd_sample()
	{
		if (t.img_mounted && !img_last) mounted.push_back({t.img_mounted, bool(t.img_readonly), t.img_size});
		img_last = t.img_mounted;
		// A core drops its request once it is acknowledged.
		if (t.sd_ack) {
			sd_acked |= t.sd_ack;
			if (t.sd_ack & 4) t.sd_rd = t.sd_wr = 0;
		}
		if (t.sd_buff_wr) sd_buffer[t.sd_buff_addr] = t.sd_buff_dout;
		t.sd_buff_din = sd_buffer[sd_address];
		sd_address = t.sd_buff_addr;
	}

	// MisterSdMount and MisterSdServe's commands on slot 2.
	void disk(bool wide)
	{
		constexpr uint64_t kSize = 0x123456789aull;
		for (const bool read_only : {true, false}) {
			mounted.clear();
			exchange(kUserSelect, {0x1d, uint16_t(kSize), uint16_t(kSize >> 16), uint16_t(kSize >> 32), 0});
			exchange(kUserSelect, {0x1c, uint16_t(4 | (read_only ? 0x80 : 0))});
			for (int i = 0; i < 100; ++i) sys_cycle();
			check(mounted.size() == 1 && mounted[0].slots == 4 && mounted[0].read_only == read_only &&
				mounted[0].size == kSize, "the mount did not reach slot 2 as sent");
		}
		check(!(exchange(kUserSelect, {0x16, 0, 0, 0})[0] & 3), "a request without one");
		for (const bool write : {false, true}) {
			for (const unsigned blocks : {1u, 32u}) {
				const uint32_t lba = rnd(0x7fffffff);
				const size_t words = blocks * (wide ? 256 : 512);
				std::vector<uint16_t> data(words);
				for (auto& word : data) word = uint16_t(rnd(wide ? 0x10000 : 0x100));
				std::fill(sd_buffer.begin(), sd_buffer.end(), 0);
				if (write) std::copy(data.begin(), data.end(), sd_buffer.begin());
				t.sd_lba = lba;
				t.sd_blk_cnt = blocks - 1;
				(write ? t.sd_wr : t.sd_rd) = 1;
				for (int i = 0; i < 100; ++i) sys_cycle();
				const std::vector<uint16_t> status = exchange(kUserSelect, {0x16, 0, 0, 0});
				check(status[0] == (0x8000 | (blocks - 1) << 9 | 2 << 6 | 2 << 2 | (write ? 2 : 1)),
					"the SD status is " + std::to_string(status[0]));
				check((status[2] | uint32_t(status[3]) << 16) == lba, "the SD block address is wrong");
				std::vector<uint16_t> request{uint16_t(write ? 0x218 : 0x217)};
				if (write) request.resize(1 + words); else request.insert(request.end(), data.begin(), data.end());
				sd_acked = 0;
				const std::vector<uint16_t> reply = exchange(kUserSelect, request);
				for (int i = 0; i < 100; ++i) sys_cycle();
				check(sd_acked == 4 && !t.sd_ack, "the sector was not acknowledged on slot 2 alone");
				if (write) check(std::equal(data.begin(), data.end(), reply.begin() + 1), "a written sector arrived wrong");
				else check(std::equal(data.begin(), data.end(), sd_buffer.begin()), "a read sector arrived wrong");
				check(!(exchange(kUserSelect, {0x16, 0, 0, 0})[0] & 3), "the request outlived its sectors");
			}
		}
		std::printf("  slot 2 mounted, 1 and 32 blocks read and written\n");
	}

	void ps2_sample()
	{
		if (ps2_on && ps2_clk && !t.ps2_kbd_clk) {
			ps2_frame |= uint32_t(t.ps2_kbd_data) << ps2_bits;
			if (++ps2_bits == 11) {
				const uint8_t byte = uint8_t(ps2_frame >> 1);
				check(!(ps2_frame & 1) && (ps2_frame >> 10 & 1), "PS/2 start or stop bit");
				check((__builtin_popcount(byte) + (ps2_frame >> 9 & 1)) % 2 == 1, "PS/2 parity");
				if (!ps2.empty()) ps2_worst = std::max(ps2_worst, core_edges - ps2_last);
				ps2_last = core_edges;
				ps2.push_back(byte);
				ps2_frame = 0;
				ps2_bits = 0;
			}
		}
		ps2_clk = t.ps2_kbd_clk;
	}

	// The commands MisterKeyboard sends, and what a core sees of each:
	// ps2_key is {toggle, pressed, extended, code}.
	void keys()
	{
		struct Key { std::vector<uint16_t> bytes; uint16_t key; };
		const std::vector<Key> events = {
			{{0x1c}, 0x21c}, {{0xf0, 0x1c}, 0x01c},                                              // A
			{{0xe0, 0x75}, 0x375}, {{0xe0, 0xf0, 0x75}, 0x175},                                  // Up
			{{0x12}, 0x212}, {{0xe0, 0x14}, 0x314}, {{0xe0, 0xf0, 0x14}, 0x114}, {{0xf0, 0x12}, 0x012},  // Shift, right Ctrl
			{{0xe0, 0x12, 0xe0, 0x7c}, 0x37c}, {{0xe0, 0xf0, 0x7c, 0xe0, 0xf0, 0x12}, 0x17c},    // Print Screen
			{{0xe1, 0x14, 0x77, 0xe1, 0xf0, 0x14, 0xf0, 0x77}, 0x377},                           // Pause
		};
		check(t.ps2_kbd_clk, "the PS/2 clock does not idle high");
		ps2_on = true;
		std::vector<uint8_t> sent;
		const auto drain = [&] {
			for (int i = 0; i < 4000000 && ps2.size() < sent.size(); ++i) sys_cycle();
		};
		uint16_t toggle = t.ps2_key & 0x400;
		for (const Key& event : events) {
			std::vector<uint16_t> words{0x05};
			for (uint16_t byte : event.bytes) {
				words.push_back(byte);
				sent.push_back(uint8_t(byte));
			}
			exchange(kUserSelect, words);
			for (int i = 0; i < 100; ++i) sys_cycle();
			toggle ^= 0x400;
			check(t.ps2_key == (toggle | event.key), "ps2_key is " + std::to_string(t.ps2_key) + ", not " +
				std::to_string(toggle | event.key));
			drain();
		}
		// A full FIFO at once.
		std::vector<uint16_t> full{0x05};
		for (int i = 0; i < 31; ++i) {
			full.push_back(uint16_t(0x40 + i));
			sent.push_back(uint8_t(0x40 + i));
		}
		exchange(kUserSelect, full);
		drain();
		check(ps2 == sent, "the PS/2 line sent " + std::to_string(ps2.size()) + " of " + std::to_string(sent.size()) + " bytes");
		// PS2DIV is 20: a PS/2 clock is 42 core clocks. The runtime allows a
		// byte 2 ms, 20 clocks at the slowest rate a keyboard may run.
		const uint64_t clocks = ps2_worst / 42;
		check(clocks <= 20, "a PS/2 byte took " + std::to_string(clocks) + " clocks");
		std::printf("  %zu key commands, %zu PS/2 bytes, at most %llu PS/2 clocks a byte\n", events.size(), ps2.size(),
			(unsigned long long)clocks);
	}

	void sys_cycle()
	{
		const uint64_t start = sys_edges;
		while (sys_edges == start) step();
	}

	void write(uint32_t address, uint32_t data)
	{
		t.address = address;
		t.writedata = data;
		t.byteenable = 0xf;
		t.write = 1;
		sys_cycle();
		t.write = 0;
		sys_cycle();
	}

	uint32_t read(uint32_t address)
	{
		t.address = address;
		t.read = 1;
		sys_cycle();
		t.read = 0;
		check(t.readdatavalid, "read did not complete in one clock");
		return t.readdata;
	}

	void gpo(uint32_t value)
	{
		for (int i = 0;; ++i) {
			const uint32_t status = read(kStatus);
			check(!(status & kStatusFileBusy), "GPO written while FILE_BUSY");
			if (!(status & kStatusGpoBusy)) break;
			check(i < 100000, "GPO_BUSY never cleared");
		}
		write(kGpo, value);
	}

	uint16_t await_ack(bool high)
	{
		for (int i = 0; i < 1000000; ++i) {
			const uint32_t gpi = read(kGpi);
			if (bool(gpi & kStrobe) == high) return uint16_t(gpi);
		}
		check(false, "core never acknowledged a strobe");
		return 0;
	}

	uint16_t strobe(uint32_t selected, uint16_t word)
	{
		gpo(selected | word);
		gpo(selected | word | kStrobe);
		const uint16_t reply = await_ack(true);
		gpo(selected | word);
		await_ack(false);
		return reply;
	}

	// LinuxSpi::ExchangeWords, unbatched: one GP handshake a word.
	std::vector<uint16_t> exchange(uint32_t select, const std::vector<uint16_t>& words)
	{
		std::vector<uint16_t> replies;
		const uint32_t original = read(kGpo);
		const uint32_t owned = kStrobe | kFileSelect | kUserSelect;
		const uint32_t selected = (original & ~(owned | 0xffffu)) | select;
		gpo(selected);
		for (uint16_t word : words) replies.push_back(strobe(selected, word));
		gpo(original & ~owned);
		return replies;
	}

	// The burst: the command over GP, then the data in banks. The file target
	// takes 0x54 (1.6) and the user target a sector's 0x17 (1.11).
	void burst(uint32_t select, uint16_t command, const std::vector<uint16_t>& words, uint64_t* mmio)
	{
		const uint32_t original = read(kGpo);
		const uint32_t owned = kStrobe | kFileSelect | kUserSelect;
		const uint32_t selected = (original & ~(owned | 0xffffu)) | select;
		gpo(selected);
		strobe(selected, command);
		for (size_t at = 0; at < words.size();) {
			const size_t count = std::min<size_t>(words.size() - at, 1 + rnd(kBankWords));
			for (int i = 0; !(read(kStatus) & kStatusFileReady); ++i) {
				++*mmio;
				check(i < 1000000, "FILE_READY never set");
			}
			++*mmio;
			for (size_t i = 0; i < count; i += 2) {
				const uint32_t low = words[at + i];
				const uint32_t high = i + 1 < count ? words[at + i + 1] : 0;
				write(kFileData, low | high << 16);
				++*mmio;
			}
			write(kFileCommit, uint32_t(count));
			++*mmio;
			at += count;
		}
		for (int i = 0; read(kStatus) & kStatusFileBusy; ++i) {
			++*mmio;
			check(i < 10000000, "FILE_BUSY never cleared");
		}
		gpo(original & ~owned);
	}

	// One whole upstream download (user_io_file_tx's framing) of words.
	void send(bool use_burst, uint16_t file_index, const std::vector<uint16_t>& words, bool wide)
	{
		writes.clear();
		exchange(kFileSelect, {0x55, file_index});
		exchange(kFileSelect, {0x53, 0xff});
		uint64_t mmio = 0;
		const uint64_t start = core_edges;
		if (use_burst) {
			burst(kFileSelect, 0x54, words, &mmio);
		} else {
			std::vector<uint16_t> request{0x54};
			request.insert(request.end(), words.begin(), words.end());
			exchange(kFileSelect, request);
		}
		const uint64_t cycles = core_edges - start;
		exchange(kFileSelect, {0x53, 0});
		check(read(kFault) == 0, "a transport fault was recorded");
		check(writes.size() == words.size(), "ioctl took " + std::to_string(writes.size()) + " of " +
			std::to_string(words.size()) + " words");
		const uint16_t mask = wide ? 0xffff : 0x00ff;
		for (size_t i = 0; i < words.size(); ++i) {
			check(writes[i].data == (words[i] & mask), "word " + std::to_string(i) + " arrived wrong");
			check(writes[i].addr == uint32_t(i) * (wide ? 2 : 1), "word " + std::to_string(i) + " at the wrong address");
		}
		check(index == file_index, "ioctl_index is not the file's");
		if (use_burst)
			std::printf("  %zu words by burst: %.1f core clocks a word, %.2f MMIO accesses a word\n",
				words.size(), double(cycles) / words.size(), double(mmio) / words.size());
	}

	// One sector to SD slot 2, as MisterSdServe answers the core's request.
	void send_sector(bool use_burst, uint32_t lba, const std::vector<uint16_t>& words, bool wide)
	{
		sector.clear();
		t.sd_lba = lba;
		t.sd_blk_cnt = 0;
		t.sd_rd = 1;
		// One GET_SDSTAT names the slot whose turn it is; slot 2 is the only one asking.
		const uint32_t original = read(kGpo);
		const uint32_t owned = kStrobe | kFileSelect | kUserSelect;
		const uint32_t selected = (original & ~(owned | 0xffffu)) | kUserSelect;
		gpo(selected);
		uint16_t reply[4];
		for (int i = 0; i < 4; ++i) {
			gpo(selected | (i ? 0 : 0x16) | kStrobe);
			await_ack(true);
			reply[i] = uint16_t(read(kGpi));
			gpo(selected);
			await_ack(false);
		}
		gpo(original & ~owned);
		check((reply[0] & 0x803f) == (0x8000 | 2 << 2 | 1), "the core's sector request is not slot 2's");
		check((reply[2] | uint32_t(reply[3]) << 16) == lba, "the core's sector number is wrong");
		uint64_t mmio = 0;
		const uint64_t start = core_edges;
		if (use_burst) {
			burst(kUserSelect, 0x17 | 2 << 8, words, &mmio);
		} else {
			std::vector<uint16_t> request{0x17 | 2 << 8};
			request.insert(request.end(), words.begin(), words.end());
			exchange(kUserSelect, request);
		}
		const uint64_t cycles = core_edges - start;
		for (int i = 0; i < 200; ++i) sys_cycle();
		check(!t.sd_ack && !t.sd_rd, "sd_ack did not frame the sector");
		check(read(kFault) == 0, "a transport fault was recorded");
		check(sector.size() == words.size(), "the sector buffer took " + std::to_string(sector.size()) + " of " +
			std::to_string(words.size()) + " words");
		for (size_t i = 0; i < words.size(); ++i)
			check(sector[i].data == (words[i] & (wide ? 0xffff : 0xff)) && sector[i].addr == i,
				"sector word " + std::to_string(i) + " arrived wrong");
		std::printf("  %zu sector words by %s: %.1f core clocks a word\n", words.size(),
			use_burst ? "burst" : "GP", double(cycles) / words.size());
	}

	// Only a command word 0x4x on the OSD target moves OSD_STATUS.
	void osd()
	{
		const auto send = [&](uint32_t select, const std::vector<uint16_t>& words, bool on) {
			const uint32_t original = read(kGpo);
			const uint32_t selected = (original & ~(kStrobe | kFileSelect | kUserSelect | kOsdSelect | 0xffffu)) | select;
			gpo(selected);
			for (uint16_t word : words) strobe(selected, word);
			gpo(original & ~(kStrobe | select));
			for (int i = 0; i < 50; ++i) sys_cycle();
			check(bool(t.osd_status) == on, "OSD_STATUS is wrong after command " + std::to_string(words[0]));
		};
		check(!t.osd_status, "OSD_STATUS is set before any command");
		send(kUserSelect, {0x41}, false);
		send(kFileSelect, {0x41}, false);
		send(kOsdSelect, {0x20, 0x41}, false);
		send(kOsdSelect, {0x45}, false);
		send(kOsdSelect, {0x41}, true);
		send(kOsdSelect, {0x20, 0x40}, true);
		send(kUserSelect, {0x40}, true);
		send(kOsdSelect, {0x40}, false);
		check(writes.empty() && read(kFault) == 0, "an OSD command reached the file port or recorded a fault");
	}

	void refusals()
	{
		// No transfer is selected: a bank may still be filled and committed,
		// and it waits; the second bank fills, then nothing more fits.
		check((read(kStatus) & (kStatusFileReady | kStatusFileBusy)) == kStatusFileReady, "burst idle state");
		write(kFileCommit, 1);
		check(read(kFault) == 0x10, "a commit of no written words was accepted");
		write(kFault, 0x10);
		write(kFileData, 0x00020001);
		write(kFileCommit, 0);
		check(read(kFault) == 0x10, "a commit of zero words was accepted");
		write(kFault, 0x10);
		write(kFileCommit, 3);
		check(read(kFault) == 0x10, "a commit past the written words was accepted");
		write(kFault, 0x10);
		check(read(kFault) == 0 && !(read(kStatus) & kStatusFault), "FAULT bit 4 did not clear");
		// The bank keeps its one pair; fill it, commit it and the next bank.
		for (uint32_t i = 1; i < kBankWords / 2; ++i) write(kFileData, 0);
		write(kFileData, 0);
		check(read(kFault) == 0x10, "a write past a full bank was accepted");
		write(kFault, 0x10);
		write(kFileCommit, kBankWords);
		check((read(kStatus) & (kStatusFileReady | kStatusFileBusy)) == (kStatusFileReady | kStatusFileBusy),
			"after one commit the second bank is free and the first is pending");
		write(kFileData, 0);
		write(kFileCommit, 2);
		check((read(kStatus) & (kStatusFileReady | kStatusFileBusy)) == kStatusFileBusy,
			"with both banks committed none is free");
		write(kFileData, 0);
		write(kFileCommit, 2);
		check(read(kFault) == 0x10, "data or a commit into a pending bank was accepted");
		write(kFault, 0x10);
		// Selecting the file target with the strobe low drains both banks.
		const uint32_t original = read(kGpo);
		write(kGpo, (original & ~0xffffu) | kFileSelect);
		for (int i = 0; read(kStatus) & kStatusFileBusy; ++i) check(i < 1000000, "the banks never drained");
		write(kGpo, original & ~(kFileSelect | kStrobe));
		check(read(kFault) == 0, "draining recorded a fault");
	}
};

void run(uint64_t core_period_ps, bool wide)
{
	std::printf("core clock %.2f MHz, %s\n", 1e6 / core_period_ps, wide ? "WIDE" : "8-bit");
	Bench b(core_period_ps);
	const uint32_t version = b.read(kVersion);
	check(version >> 16 == 1 && (version & 0xffff) >= 12, "the shell is older than the OSD target");
	b.refusals();
	b.osd();
	b.keys();
	b.disk(wide);
	for (int wait : {0, 30}) {
		b.wait_percent = wait;
		for (size_t size : {size_t(1), size_t(2), size_t(1023), size_t(1024), size_t(1025), size_t(5000)}) {
			std::vector<uint16_t> words(size);
			for (auto& w : words) w = uint16_t(rnd(0x10000));
			b.send(false, uint16_t(rnd(64)), words, wide);
			b.send(true, uint16_t(rnd(64)), words, wide);
		}
	}
	std::vector<uint16_t> big(40000);
	for (auto& w : big) w = uint16_t(rnd(0x10000));
	b.wait_percent = 5;
	b.send(true, 7, big, wide);
	// A raw CD sector, then a file again: neither leaves the other a stale word.
	for (int i = 0; i < 4; ++i) {
		std::vector<uint16_t> words(wide ? 1176 : 2352);
		for (auto& w : words) w = uint16_t(rnd(0x10000));
		b.send_sector(i & 1, rnd(1u << 20), words, wide);
	}
	b.send(true, 7, {1, 2, 3}, wide);
}
} // namespace

int main(int argc, char** argv)
{
	Verilated::commandArgs(argc, argv);
	// sim.py builds the bench twice, with WIDE=1 and WIDE=0, and says which.
	const bool wide = !(argc > 1 && std::string(argv[1]) == "--narrow");
	run(10417, wide);   // 96 MHz, faster than the transport
	run(46560, wide);   // 21.48 MHz
	run(7000, wide);    // 142.9 MHz
	std::printf("fes.mister-shell file bench (%s): PASS\n", wide ? "WIDE" : "8-bit");
	return 0;
}
