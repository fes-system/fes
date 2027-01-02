// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_core_contract.hpp"
#include "native/de25_mister_shell.hpp"
#include "native/mister_arcade.hpp"
#include "native/mister_n64.hpp"
#include "native/mister_neogeo.hpp"
#include "native/sha256.hpp"

#include <assert.h>
#include <functional>
#include <stdio.h>
#include <stdlib.h>
#include <thread>
#include <unistd.h>
#include <utility>

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>

namespace {
using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

class FixedClock final : public Clock {
public:
	std::uint64_t NowMs() const override { return now; }
	std::uint64_t now = 1;
};

// The shell's registers with a Template-shaped hps_io behind them: the core
// magic while gp_out[31] is low, otherwise io_ack follows the strobe and a
// user-I/O 0x14 command returns the configuration string a byte per word.
// From 1.6 a committed file burst bank lands in the open file command at
// once, as though the shell had strobed every word.
class FakeShell final : public Mmio {
public:
	mister::Error Read32(std::uint32_t offset, std::uint32_t* value) override
	{
		reads.push_back(offset);
		switch (offset) {
		case FesMisterShellIdOffset: *value = id; break;
		case FesMisterShellVersionOffset: *value = version; break;
		case FesMisterShellControlOffset: *value = run; break;
		case FesMisterShellGpoOffset: *value = gpo; break;
		case FesMisterShellGpiOffset:
			if (during_read) std::exchange(during_read, nullptr)();
			// The first reads after a write still show the last word.
			if (stale) { --stale; *value = gpi_before; } else *value = gpi;
			break;
		case FesMisterShellStatusOffset:
			*value = (busy ? (--busy, FesMisterShellStatusGpoBusy) : 0) | (video_ready ? FesMisterShellStatusVideoReady : 0) |
				(Burst() ? FesMisterShellStatusFileReady : 0) | (file_busy ? FesMisterShellStatusFileBusy : 0) |
				(two_chips ? FesMisterShellStatusSdramTwoChips : 0);
			break;
		case FesMisterShellFaultOffset: *value = fault; break;
		case FesMisterShellUartOffset:
			// Reading with VALID set takes the byte and clears OVERFLOW.
			*value = uart.empty() ? 0 : FesMisterShellUartValid | std::uint8_t(uart[0]);
			if (uart_overflow) *value |= FesMisterShellUartOverflow;
			if (!uart.empty()) { uart.erase(0, 1); uart_overflow = false; }
			break;
		case FesMisterShellAspectOffset: *value = aspect; break;
		case FesMisterShellAudioCapCsrOffset: {
			const std::uint32_t level = std::uint32_t(audio_fifo.size());
			*value = audio_cap_magic << 16 | (audio_fifo.empty() ? (1u << 12) : 0u) |
				(audio_overflow ? FesMisterShellAudioCapOverflow : 0u) | (level & FesMisterShellAudioCapLevelMask);
			break;
		}
		case FesMisterShellAudioCapPopOffset:
			if (audio_fifo.empty()) { *value = 0; }
			else { *value = audio_fifo.front(); audio_fifo.erase(audio_fifo.begin()); }
			break;
		case FesMisterShellReplyOffset:
			// The reply completes display_latency reads after the command.
			if (display_busy && !--display_busy && !display_hang) {
				reply_toggle = !reply_toggle;
				reply = displays.back() >> 24 == 0x7f ? FesMisterShellReplyError : (displays.back() & 0xffffu) ^ 0x5a5au;
			}
			*value = (display_busy || display_hang ? FesMisterShellReplyBusy : 0) |
				(reply_toggle ? FesMisterShellReplyToggle : 0) | reply | extra_reply_bits;
			break;
		default: return {mister::ErrorCode::io_failed, "unexpected read"};
		}
		return {};
	}
	mister::Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		if (offset == FesMisterShellControlOffset) {
			if (!ignore_run_write) run = value & 1;
			run_changes.push_back(run);
			return {};
		}
		if (offset == FesMisterShellFaultOffset) { fault &= ~value; return {}; }
		if (offset == FesMisterShellAudioCapCsrOffset) {
			if (value & FesMisterShellAudioCapClear) { audio_fifo.clear(); audio_overflow = false; ++audio_clears; }
			return {};
		}
		if (Burst() && offset == FesMisterShellFileDataOffset) {
			if (bank.size() == FesMisterShellFileBankWords) { fault |= FesMisterShellFaultFile; return {}; }
			bank.push_back(std::uint16_t(value));
			bank.push_back(std::uint16_t(value >> 16));
			return {};
		}
		if (Burst() && offset == FesMisterShellFileCommitOffset) {
			// The words drain only into a 0x54 command with the strobe low,
			// or from 1.11 into a sector's 0x17.
			if (Sector() && !(gpo & FesMisterShellGpStrobeMask) && value && value <= bank.size()) {
				for (std::uint32_t i = 0; i < value; ++i) { ++count; sector_words.push_back(bank[i]); }
				if (requested_blocks && sector_words.size() == requested_blocks * 256) {
					reading = -1;
					received.store(true);
				}
				bank.clear();
				++commits;
				return {};
			}
			const bool open = (gpo & FesMisterShellGpFileSelectMask) && !(gpo & FesMisterShellGpStrobeMask) &&
				count >= 0 && !files.empty() && files.back()[0] == 0x54;
			if (open && file_index == 64) {
				cartridge_while_running |= run != 0;
				if (fail_cartridge && cartridge_words == fail_at_word)
					return {mister::ErrorCode::io_failed, "32X cartridge transfer failure"};
				cartridge_words += value;
			}
			if (open && file_index == 6) {
				expansion_while_running |= run != 0;
				if (fail_expansion) return {mister::ErrorCode::io_failed, "32X file transfer failure"};
			}
			if (!open || value == 0 || value > bank.size()) { fault |= FesMisterShellFaultFile; return {}; }
			files.back().insert(files.back().end(), bank.begin(), bank.begin() + value);
			count += int(value);
			bank.clear();
			++commits;
			return {};
		}
		if (offset == FesMisterShellDisplayOffset) {
			if (display_busy) { fault |= FesMisterShellFaultDisplayBusy; return {}; }
			displays.push_back(value);
			display_busy = display_latency;
			return {};
		}
		if (offset != FesMisterShellGpoOffset) return {mister::ErrorCode::io_failed, "unexpected write"};
		// The shell drops a write while the last word is in flight.
		if (busy) { dropped = true; return {}; }
		busy = 2; stale = 1; gpi_before = gpi;
		Step(gpo, value);
		gpo = value;
		return {};
	}
	bool Burst() const { return (version & 0xffffu) >= 6; }
	bool Sector() const
	{
		return (version & 0xffffu) >= 11 && (gpo & FesMisterShellGpUserSelectMask) && count >= 0 &&
			(command & 0xffu) == 0x17;
	}
	void Step(std::uint32_t old, std::uint32_t now)
	{
		if (deaf) return;
		if (!(now & FesMisterShellGpCoreIdStrobeMask)) { gpi = FesMisterShellCoreMagic; return; }
		const std::uint32_t base = (FesMisterShellGpVersion << FesMisterShellGpVersionShift) |
			(wide ? FesMisterShellGpWideMask : 0);
		const bool io = now & FesMisterShellGpUserSelectMask;
		const bool file = now & FesMisterShellGpFileSelectMask;
		const bool strobe = now & FesMisterShellGpStrobeMask;
		if (now & FesMisterShellGpOsdSelectMask) {
			if ((now & ~old) & FesMisterShellGpStrobeMask) {
				const bool open = (now & 0xffu) == 0x41;
				// hiscore.v's copy, on the rising edge alone.
				if (open && !osd) nvram = game_ram;
				osd = open;
				++osd_commands;
			}
			gpi = base | (strobe ? FesMisterShellGpAckMask : 0);
			return;
		}
		if (!io && !file) { count = -1; gpi = base; return; }
		std::uint16_t dout = gpi & 0xffffu;
		if (strobe && !(old & FesMisterShellGpStrobeMask) && file) {
			const std::uint16_t word = now & 0xffffu;
			if (++count == 0) files.push_back({word}); else files.back().push_back(word);
			dout = 0;
			const auto& command = files.back();
			// The selected index persists across all 0x54 commands in a file.
			if (count == 1 && command[0] == 0x55) file_index = word;
			if (command == std::vector<std::uint16_t>{0x53, 0xaa}) { uploading = true; upload_at = 0; }
			if (command == std::vector<std::uint16_t>{0x53, 0}) uploading = false;
			if (uploading && command[0] == 0x54 && count >= 1)
				for (int byte = 0; byte < (wide ? 2 : 1); ++byte, ++upload_at)
					dout |= std::uint16_t((upload_at < nvram.size() ? nvram[upload_at] : 0) << (8 * byte));
		} else if (strobe && !(old & FesMisterShellGpStrobeMask)) {
			const std::uint16_t word = now & 0xffffu;
			if (++count == 0) { command = word & 0xff; ack_slot = word >> 8; dout = sd_core && word == 0x16 ? SdStatus() : 0; }
			else if (command == 0x14) dout = count <= int(config.size()) ? std::uint8_t(config[count - 1]) : 0;
			else if (command == 0x2e) dout = count == 1 ? osd_mask : 0;
			else if (command == 0x17 && !sd_core) { sector_words.push_back(word); dout = 0; }
			else if (sd_core) dout = Sd(word);
			else dout = 0;
			if (command == 0x34 && count >= 0 && count < 5) {
				if (count == 1) cd_fifo_query = word == 1;
				dout = count == 2 && cd_fifo_query ? cd_fifo_ready : cd_request[count];
			}
			if (command == 0x35 && count >= 1) cd_reply.push_back(word);
			if (command == 0x1e && count >= 1 && count <= 8) status[count - 1] = word;
			if (command == 0x1e && count == 1) { status_word = word; status_words.push_back(word); }
			if (command == 0x05) { if (count == 0) keys.push_back({}); else keys.back().push_back(std::uint8_t(word)); }
			if (command == 0x22 || command == 0x24) times.push_back(word);
			if (command == 0x02 && count == 1) joystick = word;
			if (command == 0x31 && count == 1) { memsz = word; memsz_in_reset = status_word & 1; }
			if (command == 0x02 && count == 2) joystick_high = word;
			if (command == 0x03 && count == 1) second = word;
			if (command == 0x03 && count == 2) second_high = word;
			if ((command == 0x1a || command == 0x3d) && count == 1) sticks.push_back({command, word, 0xffff});
			if ((command == 0x1a || command == 0x3d) && count == 2) sticks.back()[2] = word;
		}
		gpi = base | (strobe ? FesMisterShellGpAckMask : 0) | dout;
	}
	// A core with battery RAM behind SD slot 0, shaped like the NES and SNES
	// ports: a save mounted during the download is read back once it ends, and
	// a rising save bit writes every sector. ram is the core's battery RAM.
	std::uint16_t Sd(std::uint16_t word)
	{
		const std::size_t sectors = ram.size() / 512;
		if (command == 0x1d && count == 1) mount_size = word;
		if (command == 0x1d && count == 2) mount_size |= std::uint32_t(word) << 16;
		if (command == 0x1c && count == 1) {
			mounted = word;
			mounted_in_reset = status_word & 1;
			mounted_in_download = files.size() >= 2 && files.back()[0] == 0x54;
			reading = mount_size ? first_lba : -1;
		}
		if (command == 0x1e && count == save_word) {
			const bool save = word & save_bit;
			if (save && !save_level && sector < 0 && reading < 0 && saves) writing = 0;
			save_level = save;
		}
		if (command == 0x16) {
			if (count == 1) return 0;
			sector = reading >= 0 ? reading : writing;
			if (count == 2 && writing >= 0 && writing == wrong_sector) return std::uint16_t(writing + 1);
			return count == 2 ? std::uint16_t(sector < 0 ? 0 : sector) : 0;
		}
		const std::size_t at = std::size_t(sector) * 512 + std::size_t(count - 1) * (wide ? 2 : 1);
		if ((command == 0x17 || command == 0x18) && ack_slot == drive && sector >= 0 && at < ram.size()) {
			if (command == 0x17) {
				ram[at] = std::uint8_t(word);
				if (wide) ram[at + 1] = std::uint8_t(word >> 8);
			}
			const std::uint16_t out = std::uint16_t(ram[at] | (wide ? ram[at + 1] << 8 : 0));
			if (at + (wide ? 2 : 1) == std::size_t(sector + 1) * 512) {
				int& active = reading >= 0 ? reading : writing;
				if (std::size_t(++active) == sectors) active = stuck && reading >= 0 ? 0 : -1;
				sector = -1;
			}
			return command == 0x18 ? out : 0;
		}
		return 0;
	}
	// A single burst read on mount when requested_blocks is nonzero.
	unsigned requested_blocks = 0;
	int first_lba = 0;
	bool mounted_in_reset = false;
	std::atomic<bool> received{false};
	// UIO_GET_SDSTAT's first reply: valid, 512-byte blocks, one block by default.
	std::uint16_t SdStatus() const
	{
		const unsigned extra = requested_blocks ? requested_blocks - 1 : 0;
		return std::uint16_t(0x8000 | extra << 9 | 2 << 6 | drive << 2 | (reading >= 0 ? 1 : writing >= 0 ? 2 : 0));
	}
	// An arcade core with hiscore.v: its table in game RAM, and the copy the
	// host reads.
	std::vector<std::uint8_t> game_ram, nvram;
	std::size_t upload_at = 0;
	bool osd = false, uploading = false;
	int osd_commands = 0;
	bool sd_core = false, saves = true, save_level = false, mounted_in_download = false;
	// The core reads its save over and over, and never gets to the game.
	bool stuck = false;
	std::vector<std::uint8_t> ram;
	std::uint16_t save_bit = 0, mounted = 0;
	int save_word = 1, wrong_sector = -1;
	std::uint32_t mount_size = 0;
	int reading = -1, writing = -1, sector = -1;
	std::vector<std::uint16_t> sector_words;
	// The slot the core's requests are for, and the one the host acknowledged.
	int drive = 0, ack_slot = 0;
	std::vector<std::uint16_t> times;
	// Each UIO_KEYBOARD command's bytes.
	std::vector<std::vector<std::uint8_t>> keys;
	std::uint32_t id = FesMisterShellIdentity, gpo = 0x80000000u, gpi = 0, gpi_before = 0;
	std::uint32_t run = 0, fault = 0;
	std::vector<std::uint32_t> run_changes;
	bool expansion_while_running = false, ignore_run_write = false;
	bool cartridge_while_running = false, fail_cartridge = false;
	std::uint16_t file_index = 0;
	std::size_t cartridge_words = 0, fail_at_word = 0;
	int busy = 0, stale = 0, count = -1;
	std::uint16_t command = 0, status_word = 0xffff, joystick = 0xffff, joystick_high = 0xffff;
	std::uint16_t second = 0xffff, second_high = 0xffff;
	// UIO_ASTICK and UIO_ASTICK_2 as sent: the command, the port and the word.
	std::vector<std::array<std::uint16_t, 3>> sticks;
	std::vector<std::uint16_t> status_words;
	std::array<std::uint16_t, 8> status{};
	bool dropped = false, video_ready = true, fail_expansion = false;
	std::vector<std::uint32_t> displays;
	int display_busy = 0, display_latency = 2;
	bool reply_toggle = false, display_hang = false;
	std::uint32_t aspect = 4u << 16 | 3u;
	std::uint32_t reply = 0, extra_reply_bits = 0, version = FesMisterShellVersion;
	std::string config = "Template;;O1,Aspect ratio,4:3,16:9;";
	std::string uart;
	bool uart_overflow = false;
	std::uint32_t audio_cap_magic = FesMisterShellAudioCapMagic;
	std::vector<std::uint32_t> audio_fifo;
	unsigned audio_clears = 0;
	bool audio_overflow = false;
	std::function<void()> during_read; // run once, inside the next GPI read
	bool wide = false;
	std::uint16_t osd_mask = 0;
	std::array<std::uint16_t, 5> cd_request{};
	std::vector<std::uint16_t> cd_reply;
	bool cd_fifo_query = false, cd_fifo_ready = false;
	// Each file I/O command as the core received it, command word first.
	std::vector<std::vector<std::uint16_t>> files;
	std::vector<std::uint32_t> reads;
	std::vector<std::uint16_t> bank;
	int commits = 0;
	bool file_busy = false;
	// The core takes each word and answers none.
	bool deaf = false;
	// 1.7: STATUS SDRAM_TWO_CHIPS, and the last UIO_SET_MEMSZ word.
	bool two_chips = false, memsz_in_reset = false;
	std::uint16_t memsz = 0;
};

CoreDescriptor Descriptor()
{
	CoreDescriptor descriptor;
	descriptor.abi.id = FesMisterShellABIID;
	descriptor.core.id = "mister.template";
	return descriptor;
}

void TestIdentifyReadsTheConfigurationStringAndHoldsReset()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	fake.run = 1;
	const CoreDriverResult identified = driver.Identify(context, 100);
	assert(identified.error.ok());
	assert(identified.safe_to_quiesce);
	assert(identified.observed_core == "mister.template");
	assert(driver.config() == fake.config);
	assert(MisterCoreName(driver.config()) == "Template");
	assert(fake.run == 0);
	assert(fake.status_word == 1);
	assert(!fake.dropped);
	// Deselected, with the core-ID strobe high again.
	assert((fake.gpo & FesMisterShellGpUserSelectMask) == 0);
	assert(fake.gpo & FesMisterShellGpCoreIdStrobeMask);

	// Template names no buttons: only the directions reach it.
	assert(driver.SetButtons(context, kMisterShellPadUp | kMisterShellPadA, 100).error.ok());
	assert(fake.joystick == 0x0008 && fake.joystick_high == 0);
	const CoreDriverResult started = driver.Start(context, 100);
	assert(started.error.ok() && started.execution_may_have_run);
	assert(fake.run == 1 && fake.status_word == 0);
	assert(driver.WaitVideoReady(100).ok());
	assert(driver.Quiesce(context, 100).error.ok());
	assert(fake.run == 0);
}

// NES names its J1 buttons and, in jn, the pad button behind each:
// A, B, Select, Start, then L on FDS and R on the Zapper.
void TestThePadReachesTheCoresJoystickThroughItsJnLine()
{
	const std::string nes = "NES;;J1,A,B,Select,Start,FDS,Mic,Zapper/Vaus Btn,PP/Mat 1;jn,A,B,Select,Start,L,,R|P;"
		"jp,B,Y,Select,Start,L,,R|P;V,v1;";
	auto joystick = [](const std::string& config, std::uint16_t pad) {
		std::uint32_t bits = 0;
		for (const auto& entry : MisterJoystickMap(config)) if (pad & entry.first) bits |= entry.second;
		return bits;
	};
	assert(joystick(nes, kMisterShellPadRight) == 0x1 && joystick(nes, kMisterShellPadLeft) == 0x2);
	assert(joystick(nes, kMisterShellPadDown) == 0x4 && joystick(nes, kMisterShellPadUp) == 0x8);
	assert(joystick(nes, kMisterShellPadA) == 0x10 && joystick(nes, kMisterShellPadB) == 0x20);
	assert(joystick(nes, kMisterShellPadSelect) == 0x40 && joystick(nes, kMisterShellPadStart) == 0x80);
	assert(joystick(nes, kMisterShellPadL) == 0x100 && joystick(nes, kMisterShellPadR) == 0x400);
	assert(joystick(nes, kMisterShellPadX | kMisterShellPadY) == 0);
	// Without jn the J1 names are matched; unknown names take no pad button.
	assert(joystick("SMS;;J1,Fire 1,Fire 2,Pause;", kMisterShellPadA | kMisterShellPadStart) == 0);
	assert(joystick("GB;;J1,A,B,Select,Start;", kMisterShellPadStart | kMisterShellPadB) == 0xa0);
	assert(joystick("X;;J,a,b;", kMisterShellPadB) == 0x20);
	// A "-" button keeps its bit and takes no jn entry; C is the third button.
	const std::string gaps = "GAPS;;J1,Fire,-,-,Start,Coin;jn,A,Start,C;";
	assert(joystick(gaps, kMisterShellPadA) == 0x10 && joystick(gaps, kMisterShellPadStart) == 0x80);
	assert(joystick(gaps, kMisterShellPadX) == 0x100);
	// jn entries past the core's buttons drive nothing.
	assert(joystick("X;;J1,Fire;jn,A,B;", kMisterShellPadB) == 0);
	// The SNES core's own list: notes in brackets, and LT and RT for L and R.
	const std::string snes = "SNES;;J1,A(SS Fire),B(SS Cursor),X(SS TurboSw),Y(SS Pause),LT(SS Cursor),RT(SS Fire),Select,Start;V,v1";
	const std::uint16_t snes_pad[] = {kMisterShellPadA, kMisterShellPadB, kMisterShellPadX, kMisterShellPadY,
		kMisterShellPadL, kMisterShellPadR, kMisterShellPadSelect, kMisterShellPadStart};
	for (unsigned button = 0; button < 8; ++button) assert(joystick(snes, snes_pad[button]) == 0x10u << button);

	FakeShell fake;
	fake.config = nes;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Identify(context, 100).error.ok());
	assert(driver.SetButtons(context, kMisterShellPadStart | kMisterShellPadR, 100).error.ok());
	assert(fake.joystick == 0x0480 && fake.joystick_high == 0);
	assert(fake.second == 0xffff);
	// The second port is the core's joystick 1, with the same buttons.
	assert(driver.SetController(1, kMisterShellPadA | kMisterShellPadL, 0, 100).ok());
	assert(fake.second == 0x0110 && fake.second_high == 0 && fake.joystick == 0x0480);
	// Opposite directions cancel.
	assert(driver.SetController(1, kMisterShellPadLeft | kMisterShellPadRight | kMisterShellPadUp, 0, 100).ok());
	assert(fake.second == 0x0008);
	assert(driver.SetController(2, 0, 0, 100).code == ErrorCode::invalid_request);
	assert(driver.SetController(0, 0x1000, 0, 100).code == ErrorCode::invalid_request);
	assert(driver.SetController(0, 0, 1, 100).code == ErrorCode::invalid_request);
	assert(driver.NeutralizeButtons(context, 100).error.ok());
	assert(fake.joystick == 0 && fake.joystick_high == 0 && fake.second == 0 && fake.second_high == 0);
}

void TestTheN64StickIsStretchedOntoItsOctagon()
{
	auto stick = [](int x, int y) {
		std::int8_t out_x = 99, out_y = 99;
		mister::native::MisterN64Stick(std::int16_t(x), std::int16_t(y), &out_x, &out_y);
		return std::pair<int, int>(out_x, out_y);
	};
	assert(stick(0, 0) == std::make_pair(0, 0));
	// 85 steps along an axis, and in proportion below full tilt.
	assert(stick(32767, 0) == std::make_pair(85, 0) && stick(0, -32767) == std::make_pair(0, -85));
	assert(stick(-32767, 0) == std::make_pair(-85, 0) && stick(8192, 0) == std::make_pair(21, 0));
	// 69 on each axis along a diagonal, from a round stick and from a square one.
	assert(stick(23170, 23170) == std::make_pair(69, 69) && stick(32767, 32767) == std::make_pair(69, 69));
	assert(stick(-23170, 23170) == std::make_pair(-69, 69) && stick(32767, -32767) == std::make_pair(69, -69));
	// Between the two the edge is a straight line: from (85, 0) to (69, 69).
	const auto between = stick(30274, 12540);
	assert(between.first == 78 && between.second == 32);
}

void TestAPadWithSticksReachesACoreThatDeclaresThem()
{
	// The N64 port's own line: Z on either trigger or Select, the C buttons on
	// the second stick, C Down and C Left on B and Y as well.
	const std::string n64 = "N64;;J1,A,B,Start,L,R,Z,C Up,C Right,C Down,C Left,Softreset;"
		"jn,A,X,Start,L,R,L2/R2/Select,RS Up,RS Right,RS Down/B,RS Left/Y;V,v1;";
	auto joystick = [&](std::uint32_t pad) {
		std::uint32_t bits = 0;
		for (const auto& entry : MisterJoystickMap(n64)) if (pad & entry.first) bits |= entry.second;
		return bits;
	};
	assert(joystick(kMisterShellPadA) == 1u << 4 && joystick(kMisterShellPadX) == 1u << 5);
	assert(joystick(kMisterShellPadStart) == 1u << 6 && joystick(kMisterShellPadL) == 1u << 7);
	assert(joystick(kMisterShellPadL2) == 1u << 9 && joystick(kMisterShellPadSelect) == 1u << 9);
	assert(joystick(kMisterShellPadRightStickUp) == 1u << 10 && joystick(kMisterShellPadRightStickRight) == 1u << 11);
	assert(joystick(kMisterShellPadRightStickDown) == 1u << 12 && joystick(kMisterShellPadB) == 1u << 12);
	assert(joystick(kMisterShellPadRightStickLeft) == 1u << 13 && joystick(kMisterShellPadY) == 1u << 13);
	assert(joystick(kMisterShellPadR2) == 1u << 9 && joystick(kMisterShellPadL3 | kMisterShellPadR3) == 0);

	FakeShell fake;
	fake.config = n64;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	// A core that does not declare the sticks takes no snapshot with them.
	assert(driver.Identify(context, 100).error.ok());
	assert(driver.SetAnalogController(0, 0, {}, 100).code == ErrorCode::unsupported_interface);
	assert(driver.SetController(0, kMisterShellPadA, 0, 100).ok() && fake.sticks.empty());
	CoreInterface analog;
	analog.id = kGamepadAnalogInterfaceID;
	analog.major = 1;
	descriptor.interfaces.push_back(analog);
	assert(driver.Identify(context, 100).error.ok());
	// Full right on the left stick, the right stick pushed up, A and L2 held.
	assert(driver.SetAnalogController(0, kMisterShellPadA | kMisterShellPadL2, {32767, 0, 0, -32767}, 100).ok());
	assert(fake.joystick == (1u << 4 | 1u << 9 | 1u << 10) && fake.joystick_high == 0);
	using Sent = std::vector<std::array<std::uint16_t, 3>>;
	assert((fake.sticks == Sent{{0x1a, 0, 0x0055}, {0x3d, 0, 0x8100}}));
	// A stick that has not moved is not sent again.
	assert(driver.SetAnalogController(0, 0, {32767, 0, 0, -32767}, 100).ok());
	assert(fake.joystick == 1u << 10 && fake.sticks.size() == 2);
	// Down and right on a round stick is the octagon's corner; under half way
	// the right stick presses nothing.
	assert(driver.SetAnalogController(0, 0, {23170, 23170, 16000, 16382}, 100).ok());
	assert(fake.joystick == 0);
	assert((fake.sticks == Sent{{0x1a, 0, 0x0055}, {0x3d, 0, 0x8100}, {0x1a, 0, 0x4545}, {0x3d, 0, 0x3f3e}}));
	assert(driver.SetAnalogController(1, 0, {0, 0, 16384, 16384}, 100).ok());
	assert(fake.second == (1u << 11 | 1u << 12) && fake.sticks.size() == 6);
	assert(driver.SetAnalogController(2, 0, {}, 100).code == ErrorCode::invalid_request);
	assert(driver.SetAnalogController(0, 0, {-32768, 0, 0, 0}, 100).code == ErrorCode::invalid_request);
	// A snapshot without sticks, as Stop sends, puts them at rest.
	fake.sticks.clear();
	assert(driver.NeutralizeButtons(context, 100).error.ok());
	assert((fake.sticks == Sent{{0x1a, 0, 0}, {0x3d, 0, 0}, {0x3d, 1, 0}}));
	assert(fake.joystick == 0 && fake.second == 0);

	// Another core's sticks go through as they are, 127 at full tilt.
	FakeShell plain;
	plain.config = "PLAIN;;J1,A,B;V,v1;";
	De25MisterShellSpi plain_shell(plain, clock);
	De25MisterShellCoreDriver plain_driver(plain_shell);
	assert(plain_driver.Identify(context, 100).error.ok());
	assert(plain_driver.SetAnalogController(0, 0, {32767, -32767, -16384, 8192}, 100).ok());
	assert((plain.sticks == Sent{{0x1a, 0, 0x817f}, {0x3d, 0, 0x1fc1}}));
}

KeyboardHidRows Keys(std::initializer_list<unsigned> usages)
{
	KeyboardHidRows rows{};
	for (const unsigned usage : usages) {
		if (usage >= 0xe0) rows[8] |= std::uint16_t(1u << (usage - 0xe0));
		else rows[usage / 16] |= std::uint16_t(1u << usage % 16);
	}
	return rows;
}

// Set 2 bytes as Main_MiSTer's send_keycode sends them.
void TestAKeyIsItsPs2Bytes()
{
	using Bytes = std::vector<std::uint8_t>;
	assert(MisterPs2Bytes(0x04, true) == Bytes({0x1c}) && MisterPs2Bytes(0x04, false) == Bytes({0xf0, 0x1c}));
	assert(MisterPs2Bytes(0x1d, true) == Bytes({0x1a}) && MisterPs2Bytes(0x27, true) == Bytes({0x45}));
	assert(MisterPs2Bytes(0x40, true) == Bytes({0x83}) && MisterPs2Bytes(0x45, true) == Bytes({0x07}));
	assert(MisterPs2Bytes(0x52, true) == Bytes({0xe0, 0x75}) && MisterPs2Bytes(0x52, false) == Bytes({0xe0, 0xf0, 0x75}));
	assert(MisterPs2Bytes(0x58, true) == Bytes({0xe0, 0x5a}) && MisterPs2Bytes(0x62, true) == Bytes({0x70}));
	assert(MisterPs2Bytes(0x64, true) == Bytes({0x61}) && MisterPs2Bytes(0x65, true) == Bytes({0xe0, 0x2f}));
	assert(MisterPs2Bytes(0xe1, true) == Bytes({0x12}) && MisterPs2Bytes(0xe4, false) == Bytes({0xe0, 0xf0, 0x14}));
	assert(MisterPs2Bytes(0xe7, true) == Bytes({0xe0, 0x27}));
	assert(MisterPs2Bytes(0x46, true) == Bytes({0xe0, 0x12, 0xe0, 0x7c}));
	assert(MisterPs2Bytes(0x46, false) == Bytes({0xe0, 0xf0, 0x7c, 0xe0, 0xf0, 0x12}));
	assert(MisterPs2Bytes(0x48, true) == Bytes({0xe1, 0x14, 0x77, 0xe1, 0xf0, 0x14, 0xf0, 0x77}));
	assert(MisterPs2Bytes(0x48, false).empty());
	for (const unsigned none : {0x00u, 0x03u, 0x66u, 0xdfu, 0xe8u, 0xffu}) assert(MisterPs2Bytes(std::uint8_t(none), true).empty());
}

void TestKeysReachTheCoreAsPs2Events()
{
	using Bytes = std::vector<std::uint8_t>;
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	bool pending = true;
	assert(!driver.SetKeyboardHid(Keys({0x04}), 100).ok());
	assert(driver.ServiceKeyboard(100, &pending).ok() && !pending && fake.keys.empty());
	assert(driver.Identify(context, 100).error.ok());
	const auto set = [&](const KeyboardHidRows& rows) {
		assert(driver.SetKeyboardHid(rows, clock.now + 100).ok());
		assert(driver.ServiceKeyboard(clock.now + 100, &pending).ok());
	};
	// Shift goes down before the letter and comes up after it.
	set(Keys({0xe1, 0x04}));
	assert(!pending && fake.keys == std::vector<Bytes>({{0x12}, {0x1c}}));
	set(Keys({0xe1, 0x04}));
	assert(fake.keys.size() == 2);
	set({});
	assert(!pending && fake.keys.size() == 4 && fake.keys[2] == Bytes({0xf0, 0x1c}) && fake.keys[3] == Bytes({0xf0, 0x12}));
	// A key with no PS/2 code is taken and sends nothing.
	set(Keys({0x67}));
	assert(!pending && fake.keys.size() == 4);

	// Twelve arrow and editing keys let go at once are 36 bytes: more than
	// the FIFO holds, so the last wait until it has drained.
	const KeyboardHidRows many = Keys({0x49, 0x4a, 0x4b, 0x4c, 0x4d, 0x4e, 0x4f, 0x50, 0x51, 0x52, 0x54, 0x58});
	clock.now += 100;
	set(many);
	assert(!pending && fake.keys.size() == 16);
	clock.now += 100;
	set({});
	assert(pending && fake.keys.size() == 26);
	assert(driver.ServiceKeyboard(clock.now + 100, &pending).ok() && pending && fake.keys.size() == 26);
	clock.now += 12;
	assert(driver.ServiceKeyboard(clock.now + 100, &pending).ok() && !pending && fake.keys.size() == 28);

	// The next core starts with no key down.
	set(Keys({0x05}));
	fake.keys.clear();
	assert(driver.Identify(context, clock.now + 100).error.ok());
	set({});
	assert(fake.keys.empty());
	assert(!fake.dropped);
}

void TestAnotherImageIsRefusedBeforeAnyWrite()
{
	FakeShell fake;
	fake.id = 0x12345678u;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	const CoreDriverResult identified = driver.Identify(context, 100);
	assert(identified.error.code == mister::ErrorCode::core_mismatch);
	assert(!identified.mutation_attempted && !identified.safe_to_quiesce);
	assert(fake.gpo == 0x80000000u);
	assert(!driver.Quiesce(context, 100).error.ok());
}

// A 1.0 image runs a package built against 1.0 under a newer runtime, and
// never a package that declares a minor the image lacks.
void TestTheImageOffersTheDeclaredMinor()
{
	FakeShell fake;
	fake.version = FesMisterShellABIMajor << 16;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	assert(shell.Identify(0, 100).ok());
	assert(shell.Identify(1, 100).code == mister::ErrorCode::core_mismatch);
	fake.version = (FesMisterShellABIMajor + 1u) << 16 | 1u;
	assert(shell.Identify(0, 100).code == mister::ErrorCode::core_mismatch);
}

void TestAMissingMagicTimesOut()
{
	FakeShell fake;
	fake.gpi = 0;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	assert(shell.Identify(FesMisterShellABIMinor, 100).ok());
	// Every GPI read moves the clock on; the core never answers with magic.
	struct Silent final : Mmio {
		Silent(FakeShell& shell, FixedClock& clock) : shell(shell), clock(clock) {}
		mister::Error Read32(std::uint32_t offset, std::uint32_t* value) override
		{
			mister::Error error = shell.Read32(offset, value);
			if (offset == FesMisterShellGpiOffset) { *value = 0; clock.now += 10; }
			return error;
		}
		mister::Error Write32(std::uint32_t offset, std::uint32_t value) override
		{ return shell.Write32(offset, value); }
		FakeShell& shell; FixedClock& clock;
	} silent(fake, clock);
	De25MisterShellSpi quiet(silent, clock);
	assert(quiet.SynchronizeCore(50).code == mister::ErrorCode::core_mismatch);
}

void TestAStalledWaitNamesWhatItWaitedFor()
{
	struct Advancing final : Clock {
		std::uint64_t NowMs() const override { return now += 10; }
		mutable std::uint64_t now = 0;
	};
	const auto stalled = [](FakeShell& fake, const std::string& message) {
		Advancing clock;
		De25MisterShellSpi shell(fake, clock);
		assert(shell.Identify(0, 1000).ok() && shell.SynchronizeCore(1000).ok());
		if (message.find("GPO") != std::string::npos) fake.busy = 1000; else fake.deaf = true;
		const mister::Error error = shell.Exchange(kUserIoTarget, {0x14}, nullptr, clock.now + 200);
		assert(error.code == mister::ErrorCode::io_failed && error.phase == "transport");
		assert(error.message == message);
	};
	// The core's clock has stopped: the last word stays in flight.
	FakeShell stopped;
	stalled(stopped, "deadline exceeded: the core has not taken the last GPO word, GPO 0x80000000");
	// The core runs, but its acknowledge never follows the strobe.
	FakeShell deaf;
	stalled(deaf, "deadline exceeded: the core has not acknowledged a word, GPI 0x00040000");
}

void TestConfigurationStringStopsAtItsFirstZero()
{
	assert(MisterConfigString({0, 'A', ';', 0, 'B'}) == "A;");
	assert(MisterCoreName("NES;;F,NES") == "NES");
	assert(MisterCoreName("").empty());
}

// The core's UART_TXD lines (1.2): each ends at a newline, carriage returns
// dropped, and a step leaves a line it has not finished for the next one.
void TestTheConsoleReturnsTheCoresFinishedLines()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	std::vector<ConsoleLine> lines;
	fake.uart = "early";
	assert(driver.ServiceConsole(100, &lines).ok() && lines.empty() && fake.uart == "early");
	assert(driver.Identify(context, 100).error.ok());
	fake.uart = "pass 1 ok\r\npass 2 \x01";
	assert(driver.ServiceConsole(100, &lines).ok() && fake.uart.empty());
	assert(lines.size() == 1 && lines[0].text == "pass 1 ok" && !lines[0].overflow);
	fake.uart = "ok\n";
	assert(driver.ServiceConsole(100, &lines).ok());
	assert(lines.size() == 2 && lines[1].text == "pass 2 ?ok");
	// A long line is cut into pieces.
	fake.uart = std::string(400, 'x');
	assert(driver.ServiceConsole(100, &lines).ok() && lines.size() == 3 && lines[2].text.size() == 160);
	assert(driver.ServiceConsole(100, &lines).ok() && lines.size() == 4 && fake.uart.empty());
}

// The FIFO keeps a fragment and drops what the core sends next. The fragment
// is the overflowed line; the later bytes do not join it into an intact one.
void TestOverflowCutsTheBufferedFragment()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Identify(context, 100).error.ok());
	std::vector<ConsoleLine> lines;
	fake.uart = "fr";
	assert(driver.ServiceConsole(100, &lines).ok() && lines.empty());
	fake.uart = "ag";
	fake.uart_overflow = true;
	assert(driver.ServiceConsole(100, &lines).ok());
	assert(lines.size() == 1 && lines[0].text == "frag" && lines[0].overflow);
	fake.uart = "ment\nclean\n";
	assert(driver.ServiceConsole(100, &lines).ok());
	assert(lines.size() == 2 && lines[1].text == "clean" && !lines[1].overflow);
	for (const ConsoleLine& line : lines) assert(line.text != "fragment" && !(line.overflow && line.text.empty()));
}

// The warning belongs on the line the loss cut. A finished line ahead of the
// retained bytes, and a step with nothing open, stay unflagged.
void TestOverflowIsNotAnEmptyOrUnrelatedLine()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Identify(context, 100).error.ok());
	std::vector<ConsoleLine> lines;
	fake.uart = "unrelated";
	assert(driver.ServiceConsole(100, &lines).ok() && lines.empty());
	fake.uart = "\nkept\n";
	fake.uart_overflow = true;
	assert(driver.ServiceConsole(100, &lines).ok());
	assert(lines.size() == 2 && lines[0].text == "unrelated" && !lines[0].overflow);
	assert(lines[1].text == "kept" && !lines[1].overflow);
	fake.uart = "glued\nclean\n";
	assert(driver.ServiceConsole(100, &lines).ok());
	assert(lines.size() == 3 && lines[2].text == "clean" && !lines[2].overflow);
	for (const ConsoleLine& line : lines) assert(line.text != "glued" && !(line.overflow && line.text.empty()));

	FakeShell bare;
	FixedClock bare_clock;
	De25MisterShellSpi bare_shell(bare, bare_clock);
	De25MisterShellCoreDriver bare_driver(bare_shell);
	assert(bare_driver.Identify(context, 100).error.ok());
	std::vector<ConsoleLine> bare_lines;
	bare.uart = "tail\n";
	bare.uart_overflow = true;
	assert(bare_driver.ServiceConsole(100, &bare_lines).ok());
	assert(bare_lines.size() == 1 && bare_lines[0].text == "tail" && !bare_lines[0].overflow);
}

// An image older than 1.2 has no UART register: the console reads nothing.
void TestAnOlderImageHasNoConsole()
{
	FakeShell fake;
	fake.version = FesMisterShellABIMajor << 16 | 1u;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	assert(shell.Identify(1, 100).ok());
	fake.uart = "x\n";
	std::string bytes;
	bool overflow = true;
	fake.reads.clear();
	assert(shell.ReadUart(256, &bytes, &overflow).ok() && bytes.empty() && !overflow && fake.reads.empty());
}

} // namespace

// The session display's commands go through DISPLAY and complete on REPLY's toggle.
void TestDisplayChannelExchangesOneCommandAtATime()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellDisplay display(fake, clock);
	std::uint16_t response = 0;
	assert(display.Exchange(0x21, 3, 0x1234, 100, &response).ok());
	assert(fake.displays == std::vector<std::uint32_t>({0x21031234u}) && response == (0x1234 ^ 0x5a5a));
	assert(display.Exchange(0x21, 4, 1, 100, &response).ok() && response == (1 ^ 0x5a5a));
	// A rejected command answers with the error bit and leaves the channel usable.
	assert(display.Exchange(0x7f, 0, 0, 100, &response).code == mister::ErrorCode::io_failed && !display.Poisoned());
	assert(display.Exchange(0x80, 0, 0, 100, &response).code == mister::ErrorCode::io_failed);
	assert(fake.displays.size() == 3);
	fake.extra_reply_bits = 0x00020000u;
	assert(!display.Exchange(0x21, 0, 0, 100, &response).ok() && fake.displays.size() == 3);
	fake.extra_reply_bits = 0;
}

void TestAnAmbiguousDisplayCommandPoisonsUntilTheShellIsIdle()
{
	struct Advancing final : Clock {
		std::uint64_t NowMs() const override { return now += 10; }
		mutable std::uint64_t now = 0;
	} clock;
	FakeShell fake;
	De25MisterShellDisplay display(fake, clock);
	const CoreDescriptor descriptor = Descriptor();
	std::uint16_t response = 0;
	// The deadline arrives while the command is still in flight.
	fake.display_latency = 1000;
	assert(!display.Exchange(0x21, 0, 0, 50, &response).ok() && display.Poisoned());
	assert(!display.Exchange(0x21, 0, 0, clock.now + 1000, &response).ok() && fake.displays.size() == 1);
	assert(!display.Recover(descriptor, clock.now + 30).ok() && display.Poisoned());
	// Once the shell is idle again the channel resumes, the reply toggle resampled.
	fake.display_busy = 0;
	assert(display.Recover(descriptor, clock.now + 1000).ok() && !display.Poisoned());
	fake.display_latency = 2;
	assert(display.Exchange(0x21, 1, 2, clock.now + 1000, &response).ok() && response == (2 ^ 0x5a5a));
	// Another image is not recovered into.
	fake.display_latency = 1000;
	assert(!display.Exchange(0x21, 0, 0, clock.now + 30, &response).ok() && display.Poisoned());
	fake.display_busy = 0;
	fake.id = 0;
	assert(display.Recover(descriptor, clock.now + 1000).code == mister::ErrorCode::core_mismatch && display.Poisoned());
	// A newly programmed shell starts unpoisoned.
	display.BeginSession();
	assert(!display.Poisoned());
}

// Main_MiSTer's slot for the first file entry: its digit, else its place
// among the first page's visible entries, counted from one.
void TestTheFirstFileEntryIsWhereMainSendsAFile()
{
	MisterFileEntry entry;
	assert(MisterFirstFileEntry("NES;SS3E000000:200000,UART31250,MIDI;FS,NESFDSNSF;H1F2,BIN,Load FDS BIOS;-;", 0, &entry));
	assert(entry.slot == 1 && (entry.extensions == std::vector<std::string>{"NES", "FDS", "NSF"}));
	// Hidden entries and other pages' entries are not counted; separators
	// never are.
	assert(MisterFirstFileEntry("Core;;-;H3O1,A,B;P1,Audio;P1O2,C,D;O3,E,F;F,BINROM,Load;", 1u << 3, &entry));
	assert(entry.slot == 3 && (entry.extensions == std::vector<std::string>{"BIN", "ROM"}));
	// A file entry on another page counts there (Template_MiSTer's d0P1F1).
	assert(MisterFirstFileEntry("Template;;-;O[2],TV Mode,NTSC,PAL;P1,Test Page 1;P1-;P1O[5],Opt,Off,On;d0P1F1,BIN;", 0, &entry));
	assert(entry.slot == 1 && entry.extensions[0] == "BIN");
	assert(MisterFirstFileEntry("Core;;O1,A,B;P2,Media;P2O2,C,D;P2F,ROM;", 0, &entry));
	assert(entry.slot == 2 && entry.extensions[0] == "ROM");
	// A visible h<n> entry counts.
	assert(MisterFirstFileEntry("Core;;h3O1,A,B;FC,GB;", 1u << 3, &entry));
	assert(entry.slot == 2 && entry.extensions[0] == "GB");
	// An entry hidden by the mask is not the first file entry.
	assert(MisterFirstFileEntry("Core;;H2F,ROM;F3,BIN;", 1u << 2, &entry));
	assert(entry.slot == 3 && entry.extensions[0] == "BIN");
	assert(!MisterFirstFileEntry("Template;;O1,Aspect ratio,4:3,16:9;", 0, &entry));
	// A wildcard extension names no file type to send.
	assert(!MisterFirstFileEntry("Core;;F,*;", 0, &entry));
	// The file's extension picks its place in the list, on three letters.
	assert(MisterFirstFileEntry("SNES;;FS1,SFCSMCBINBS ;", 0, &entry));
	assert((entry.extensions == std::vector<std::string>{"SFC", "SMC", "BIN", "BS"}));
	assert(MisterExtensionIndex(entry, "sfc") == 0 && MisterExtensionIndex(entry, "smc") == 1);
	assert(MisterExtensionIndex(entry, "bs") == 3 && MisterExtensionIndex(entry, "binary") == 2);
	assert(MisterExtensionIndex(entry, "") == 0 && MisterExtensionIndex(entry, "zip") == 0);
}

void IdentifyAndStart(De25MisterShellCoreDriver& driver, const CoreDescriptor& descriptor)
{
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Identify(context, 100).error.ok());
	assert(driver.Start(context, 100).error.ok());
}

void TestAFileGoesToTheFirstEntryAsMainSendsIt()
{
	FakeShell fake;
	fake.config = "NES;SS3E000000:200000;-;FS,NESFDSNSF;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	const std::vector<std::uint8_t> bytes{0x4e, 0x45, 0x53, 0x1a, 0x01};
	assert(driver.LoadMedia(bytes, 100).ok());
	assert(fake.files.size() == 5);
	assert((fake.files[0] == std::vector<std::uint16_t>{0x55, 1}));
	assert((fake.files[1] == std::vector<std::uint16_t>{0x56, 0x2e4e, 0x4553}));
	assert((fake.files[2] == std::vector<std::uint16_t>{0x53, 0xff}));
	assert((fake.files[3] == std::vector<std::uint16_t>{0x54, 0x4e, 0x45, 0x53, 0x1a, 0x01}));
	assert((fake.files[4] == std::vector<std::uint16_t>{0x53, 0}));
	assert((fake.gpo & FesMisterShellGpFileSelectMask) == 0);
	assert(!fake.dropped);

	// A named file goes as its own type, and an unknown one as the first.
	fake.files.clear();
	driver.NameMedia("fds");
	assert(driver.LoadMedia(bytes, 100).ok());
	assert((fake.files[0] == std::vector<std::uint16_t>{0x55, 1 << 6 | 1}));
	assert((fake.files[1] == std::vector<std::uint16_t>{0x56, 0x2e46, 0x4453}));
	fake.files.clear();
	driver.NameMedia("bin");
	assert(driver.LoadMedia(bytes, 100).ok());
	assert((fake.files[0] == std::vector<std::uint16_t>{0x55, 1}));
	assert((fake.files[1] == std::vector<std::uint16_t>{0x56, 0x2e4e, 0x4553}));
}

// From 1.6 the data words of a file go through the shell's burst, a bank at
// a time behind one 0x54 strobe; an older image takes them a word a strobe.
// The core receives the same command either way.
void TestFileDataBurstsFromShellOneSix()
{
	std::vector<std::uint8_t> bytes(2500);
	for (std::size_t i = 0; i < bytes.size(); ++i) bytes[i] = std::uint8_t(i * 7 + 3);
	std::vector<std::vector<std::uint16_t>> received[2];
	for (int burst = 0; burst < 2; ++burst) {
		FakeShell fake;
		fake.config = "NES;SS3E000000:200000;-;FS,NESFDSNSF;";
		if (!burst) fake.version = FesMisterShellABIMajor << 16 | 5u;
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		IdentifyAndStart(driver, descriptor);
		assert(driver.LoadMedia(bytes, 100).ok());
		// 2500 one-byte words: two whole banks and one of 452.
		assert(fake.commits == (burst ? 3 : 0));
		assert(fake.fault == 0 && !fake.dropped);
		assert((fake.gpo & FesMisterShellGpFileSelectMask) == 0);
		received[burst] = fake.files;
	}
	assert(received[0] == received[1]);
	assert(received[1].size() == 5 && received[1][3].size() == 2501 && received[1][3][2500] == bytes.back());

	// A bank still pending (a burst whose transfer failed) stops further I/O.
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	fake.file_busy = true;
	const auto writes = fake.files.size();
	assert(shell.Exchange(kFileIoTarget, {0x53, 0}, nullptr, 100).code == mister::ErrorCode::io_failed);
	assert(fake.files.size() == writes);
}

// From 1.11 a sector's words can go through the burst as well, behind the
// 0x17 strobe; an older image takes them a word a strobe.
void TestSectorDataBurstsFromShellOneEleven()
{
	std::vector<std::uint16_t> request{0x117};
	for (unsigned i = 0; i < 1176; ++i) request.push_back(std::uint16_t(i * 5 + 1));
	for (const std::uint32_t minor : {10u, 11u}) {
		FakeShell fake;
		fake.version = FesMisterShellABIMajor << 16 | minor;
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		assert(shell.Identify(0, 100).ok() && shell.SynchronizeCore(100).ok());
		assert(shell.WriteSectorBurst(request, 100).ok());
		// 1176 words: a whole bank and one of 152.
		assert(fake.commits == (minor == 11 ? 2 : 0));
		assert(fake.command == 0x17 && fake.ack_slot == 1 && std::equal(request.begin() + 1, request.end(),
			fake.sector_words.begin(), fake.sector_words.end()));
		assert(fake.fault == 0 && !fake.dropped && (fake.gpo & FesMisterShellGpUserSelectMask) == 0);
		// Every other user command stays on GP.
		assert(shell.Exchange(kUserIoTarget, {0x117, 1, 2}, nullptr, 100).ok());
		assert(fake.commits == (minor == 11 ? 2 : 0));
	}
}

void TestAWideCoreTakesWordsLowByteFirst()
{
	FakeShell fake;
	fake.wide = true;
	fake.osd_mask = 1u << 1;
	fake.config = "Core;;H1F1,ROM;F2,BIN;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	assert(driver.LoadMedia({1, 2, 3}, 100).ok());
	assert((fake.files[0] == std::vector<std::uint16_t>{0x55, 2}));
	assert((fake.files[1] == std::vector<std::uint16_t>{0x56, 0x2e42, 0x494e}));
	assert((fake.files[3] == std::vector<std::uint16_t>{0x54, 0x0201, 0x0003}));
}

void TestACoreWithoutAFileEntryRefusesMedia()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	assert(driver.LoadMedia({1}, 100).code == mister::ErrorCode::core_mismatch);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	assert(driver.LoadMedia({1}, 100).code == mister::ErrorCode::unsupported_interface);
	assert(driver.LoadMedia({}, 100).code == mister::ErrorCode::invalid_request);
	assert(fake.files.empty());
}

std::vector<std::uint8_t> SnesRom(std::size_t size, std::uint32_t header, std::uint8_t mapper, std::uint8_t type,
	std::uint8_t ram, std::uint8_t region)
{
	std::vector<std::uint8_t> rom(size);
	for (std::size_t i = 0; i < size; ++i) rom[i] = std::uint8_t(i >> 15);
	rom[header + 0x15] = mapper;
	rom[header + 0x16] = type;
	rom[header + 0x17] = 0x0a;
	rom[header + 0x18] = ram;
	rom[header + 0x19] = region;
	rom[header + 0x1a] = 0x01;
	rom[header + 0x1c] = 0x34; rom[header + 0x1d] = 0x12;
	rom[header + 0x1e] = 0xcb; rom[header + 0x1f] = 0xed;
	rom[header + 0x3c] = 0x00; rom[header + 0x3d] = 0x80;
	rom[header & ~0x7fffu] = 0x78;  // sei at the reset vector
	return rom;
}

std::uint32_t Le32(const std::vector<std::uint8_t>& bytes, std::size_t at)
{
	return bytes[at] | bytes[at + 1] << 8 | bytes[at + 2] << 16 | std::uint32_t(bytes[at + 3]) << 24;
}

void TestTheSnesImageIsMainsBlockThenTheRomMirroredToAPowerOfTwo()
{
	// 96 KiB LoROM with 8 KiB of RAM, behind a copier's 512 bytes.
	std::vector<std::uint8_t> file(512, 0xee);
	const auto rom = SnesRom(0x18000, 0x7fc0, 0x20, 0x02, 0x03, 0x01);
	file.insert(file.end(), rom.begin(), rom.end());
	const auto image = mister::native::MisterSnesImage(file);
	assert(image.size() == 512 + 0x20000);
	assert(image[0] == 0x37 && image[1] == 0 && image[2] == 0 && image[3] == 0);
	assert(Le32(image, 4) == 0x7fc0 && Le32(image, 8) == 0x18000);
	assert(std::equal(rom.begin(), rom.end(), image.begin() + 512));
	// Past the ROM, Main repeats its last part: 0x18000 on reads 0x10000.
	assert(std::equal(rom.begin() + 0x10000, rom.end(), image.begin() + 512 + 0x18000));
}

void TestTheSnesBlockNamesTheMapAndChip()
{
	// HiROM SA-1, PAL.
	auto image = mister::native::MisterSnesImage(SnesRom(0x10000, 0xffc0, 0x23, 0x34, 0x03, 0x02));
	assert(image[1] == 0x61 && image[3] == 1 && Le32(image, 4) == 0xffc0 && image.size() == 512 + 0x10000);
	// LoROM DSP1.
	image = mister::native::MisterSnesImage(SnesRom(0x8000, 0x7fc0, 0x20, 0x03, 0x00, 0x01));
	assert(image[1] == 0x84 && image[3] == 0);
	// No plausible header: only the size.
	image = mister::native::MisterSnesImage(std::vector<std::uint8_t>(0x8000, 0));
	assert(image[0] == 0 && image[1] == 0 && Le32(image, 4) == 0 && Le32(image, 8) == 0x8000);
}

void TestTheSnesCoreLoadsMainsImage()
{
	FakeShell fake;
	fake.wide = true;
	fake.osd_mask = 1u << 1;
	fake.config = "SNES;UART31250,MIDI;FS,SFCSMCBIN;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	const auto rom = SnesRom(0x8000, 0x7fc0, 0x20, 0x02, 0x00, 0x01);
	assert(driver.LoadMedia(rom, 100).ok());
	const auto image = mister::native::MisterSnesImage(rom);
	std::vector<std::uint8_t> sent;
	for (const auto& words : fake.files)
		if (words.size() > 1 && words[0] == 0x54)
			for (std::size_t i = 1; i < words.size(); ++i) {
				sent.push_back(std::uint8_t(words[i]));
				sent.push_back(std::uint8_t(words[i] >> 8));
			}
	assert(sent == image);
}

// A cartridge image with an ID and revision, as a .z64 has it.
std::vector<std::uint8_t> N64Rom(const char* id, std::uint8_t revision = 0)
{
	std::vector<std::uint8_t> rom(8192);
	for (std::size_t i = 0; i < rom.size(); ++i) rom[i] = std::uint8_t(i * 7 + (i >> 8));
	const std::uint8_t head[] = {0x80, 0x37, 0x12, 0x40};
	std::copy(head, head + 4, rom.begin());
	std::fill(rom.begin() + 0x34, rom.begin() + 0x3b, 0);
	std::copy(id, id + 4, rom.begin() + 0x3b);
	rom[0x3f] = revision;
	return rom;
}

void TestAnN64RomIsPutInCartridgeOrder()
{
	const auto z64 = N64Rom("NSME");
	auto v64 = z64, n64 = z64;
	for (std::size_t i = 0; i < z64.size(); ++i) {
		v64[i] = z64[i ^ 1];
		n64[i] = z64[i ^ 3];
	}
	MisterN64Game game;
	for (auto rom : {z64, v64, n64}) {
		assert(MisterN64Prepare(&rom, &game).ok());
		assert(rom == z64);
	}
	auto other = z64;
	other[0] = 0x12;
	assert(!MisterN64Prepare(&other, &game).ok());
	std::vector<std::uint8_t> cut(z64.begin(), z64.begin() + 4095);
	assert(!MisterN64Prepare(&cut, &game).ok());
}

void TestAnN64GamesSettingsComeFromTheDatabaseThenTheRom()
{
	MisterN64Game game;
	// Super Mario 64 by its cartridge ID: a 4 Kbit EEPROM. The
	// later release (revision 3) is an earlier line, with a Rumble Pak.
	auto rom = N64Rom("NSME");
	assert(MisterN64Prepare(&rom, &game).ok());
	assert(game.known && game.save == 1 && !game.rumble_pak && !game.controller_pak && !game.pal);
	assert(MisterN64SaveBytes(game) == 512);
	rom = N64Rom("NSMJ", 0x03);
	assert(MisterN64Prepare(&rom, &game).ok() && game.rumble_pak);
	// A European one: the region is the ID's last letter, and the boot code
	// here is no known one, so the chip is the usual one of that region.
	rom = N64Rom("NSMP");
	assert(MisterN64Prepare(&rom, &game).ok() && game.known && game.pal && game.cic == 2);
	// Homebrew's own header: SRAM (3) and a clock, paks in ports 1 and 2.
	rom = N64Rom("NED?", 0x31);
	rom[0x34] = 1;
	rom[0x35] = 2;
	assert(MisterN64Prepare(&rom, &game).ok());
	assert(!game.known && game.save == 3 && game.clock && game.rumble_pak && game.controller_pak && game.cic == 1);
	assert(MisterN64SaveBytes(game) == (32u << 10) + (128u << 10));
	// Nothing known: no save.
	rom = N64Rom("????");
	assert(MisterN64Prepare(&rom, &game).ok() && !game.known && game.save == 0 && MisterN64SaveBytes(game) == 0);
}

void TestANewN64SaveHasFormattedPaks()
{
	MisterN64Game game;
	game.save = 5;
	game.controller_pak = true;
	const auto image = MisterN64BlankSave(game);
	assert(image.size() == (256u << 10) && image[0] == 0xff && image[(128u << 10) - 1] == 0xff);
	for (std::size_t pak = 128u << 10; pak < image.size(); pak += 32u << 10) {
		// The core's words are byte-reversed.
		const auto at = [&](std::size_t i) { return image[pak + (i ^ 3)]; };
		for (const std::size_t block : {0x20u, 0x60u, 0x80u, 0xc0u}) {
			unsigned sum = 0;
			for (std::size_t i = 0; i < 28; i += 2) sum += unsigned(at(block + i)) << 8 | at(block + i + 1);
			assert((unsigned(at(block + 28)) << 8 | at(block + 29)) == (sum & 0xffff));
			assert((unsigned(at(block + 30)) << 8 | at(block + 31)) == ((0xfff2 - sum) & 0xffff));
		}
		unsigned free = 0, check = 0;
		for (std::size_t i = 2; i < 256; ++i) check += at(0x100 + i);
		for (std::size_t i = 0; i < 128; ++i) free += at(0x100 + 2 * i + 1) == 3 && i;
		assert(free == 123 && at(0x101) == (check & 0xff));
		for (std::size_t i = 0; i < 256; ++i) assert(at(0x100 + i) == at(0x200 + i));
	}
}

constexpr const char* kN64Config = "N64;SS3E000000:200000;FS1,N64z64n64v64;-;R[40],Reload Backup RAM;R[41],Save Backup RAM;"
	"P1,Video & Audio;P1O[8:7],Stereo Mix,None,25%,50%,100%;P2,System settings;P2O[68:65],CIC,6101,6102;"
	"P3,Debug settings;P3O[93],Instr Cache,On,Off;J1,A,B,Start,L,R,Z,C Up,C Right,C Down,C Left,Softreset;"
	"jn,A,B,Start,L,R,Select,-,-,X,Y;";

void TestTheN64CoreGetsItsGamesSettingsBeforeTheRom()
{
	FakeShell fake;
	fake.wide = true;
	fake.config = kN64Config;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	const auto rom = N64Rom("NSME");
	auto swapped = rom;
	for (std::size_t i = 0; i < rom.size(); ++i) swapped[i] = rom[i ^ 1];
	assert(driver.KeepsSave(swapped));
	assert(!driver.KeepsSave(N64Rom("????")));
	assert(driver.LoadMedia(swapped, 100).ok());
	std::vector<std::uint8_t> sent;
	for (const auto& words : fake.files)
		if (words.size() > 1 && words[0] == 0x54)
			for (std::size_t i = 1; i < words.size(); ++i) {
				sent.push_back(std::uint8_t(words[i]));
				sent.push_back(std::uint8_t(words[i] >> 8));
			}
	assert(sent == rom);
	// Bits 64-79: CIC 1 (6102) and a 4 Kbit EEPROM. Pad 1 has no pak.
	const auto& status = fake.status;
	assert(status[4] == (1u << 1 | 1u << 11) && status[5] == 0 && status[3] == 0);
	// The port's jn line puts Z on Select, C Down on X and C Left on Y.
	const std::pair<std::uint16_t, std::uint16_t> pads[] = {{kMisterShellPadA, 1u << 4}, {kMisterShellPadB, 1u << 5},
		{kMisterShellPadStart, 1u << 6}, {kMisterShellPadL, 1u << 7}, {kMisterShellPadR, 1u << 8},
		{kMisterShellPadSelect, 1u << 9}, {kMisterShellPadX, 1u << 12}, {kMisterShellPadY, 1u << 13}};
	for (const auto& pad : pads) {
		std::uint32_t bits = 0;
		for (const auto& entry : MisterJoystickMap(kN64Config)) if (entry.first & pad.first) bits |= entry.second;
		assert(bits == pad.second);
	}
	// The loader decides the boot chip, so FES does not offer it, nor the debug page.
	const auto options = MisterOptions(kN64Config, 0, false);
	assert(options.size() == 1 && options[0].label == "Stereo Mix");
}

void PutLe32(std::vector<std::uint8_t>* bytes, std::size_t at, std::uint32_t value)
{
	for (int i = 0; i < 4; ++i) (*bytes)[at + i] = std::uint8_t(value >> (8 * i));
}

// A FESBOOT1 stream: one boot ROM of 0x5000 bytes for index 0, then a GBA file.
std::vector<std::uint8_t> BootStream(const std::vector<std::uint8_t>& bios, const std::vector<std::uint8_t>& rom)
{
	std::vector<std::uint8_t> stream{'F', 'E', 'S', 'B', 'O', 'O', 'T', '1'};
	stream.resize(20, 0);
	PutLe32(&stream, 8, 1);
	PutLe32(&stream, 12, 0);
	PutLe32(&stream, 16, std::uint32_t(bios.size()));
	stream.insert(stream.end(), bios.begin(), bios.end());
	stream.insert(stream.end(), rom.begin(), rom.end());
	return stream;
}

void TestTheBootPlanReadsTheUsersBootRoms()
{
	using mister::native::MisterBootLoad;
	using mister::native::MisterBootPlan;
	MisterBootLoad load;
	// A file alone keeps the core's built-in firmware.
	assert(MisterBootPlan(std::vector<std::uint8_t>(64, 0x11), &load).ok());
	assert(load.roms.empty() && load.file_offset == 0);
	auto stream = BootStream(std::vector<std::uint8_t>(0x5000, 0xb1), std::vector<std::uint8_t>(0x100, 0x22));
	assert(MisterBootPlan(stream, &load).ok());
	assert(load.roms.size() == 1 && load.roms[0].index == 0 && load.roms[0].offset == 20 &&
		load.roms[0].size == 0x5000 && load.file_offset == 20 + 0x5000);
	// No file after the ROMs, a ROM past the end, no ROMs, or an index above 255.
	assert(!MisterBootPlan(BootStream(std::vector<std::uint8_t>(16, 1), {}), &load).ok());
	auto cut = stream;
	PutLe32(&cut, 16, 0x6000);
	cut.resize(20 + 0x5000);
	assert(!MisterBootPlan(cut, &load).ok());
	auto none = stream;
	PutLe32(&none, 8, 0);
	assert(!MisterBootPlan(none, &load).ok());
	auto wide = stream;
	PutLe32(&wide, 12, 0x100);
	assert(!MisterBootPlan(wide, &load).ok());
}

void TestABootRomGoesBeforeTheFile()
{
	FakeShell fake;
	fake.wide = true;
	fake.osd_mask = 1u << 1;
	fake.config = "GBA;SS3E000000:80000;FS,GBA,Load,300C0000;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	std::vector<std::uint8_t> bios(0x4000), rom(0x2000);
	for (std::size_t i = 0; i < bios.size(); ++i) bios[i] = std::uint8_t(i * 7);
	for (std::size_t i = 0; i < rom.size(); ++i) rom[i] = std::uint8_t(i * 13 + 5);
	fake.files.clear();
	assert(driver.LoadMedia(BootStream(bios, rom), 100).ok());
	// Index 0 and the BIOS in one download, then the file's own index and bytes.
	std::vector<std::vector<std::uint8_t>> downloads;
	std::vector<std::uint16_t> indexes;
	for (const auto& words : fake.files) {
		if (words.size() == 2 && words[0] == 0x55) indexes.push_back(words[1]);
		if (words.size() == 2 && words[0] == 0x53 && words[1] == 0xff) downloads.emplace_back();
		if (words.size() > 1 && words[0] == 0x54)
			for (std::size_t i = 1; i < words.size(); ++i) {
				downloads.back().push_back(std::uint8_t(words[i]));
				downloads.back().push_back(std::uint8_t(words[i] >> 8));
			}
	}
	assert(indexes.size() == 2 && indexes[0] == 0 && indexes[1] == 1);
	assert(downloads.size() == 2 && downloads[0] == bios && downloads[1] == rom);
}

// An FESNEO1 container: header, the three system ROMs filled 0xa0, 0xb0 and
// 0xc0, then a .neo whose sections count up from 0x10, 0x20 and so on.
std::vector<std::uint8_t> NeoGeoContainer(std::uint32_t flags, std::uint32_t ngh, std::uint32_t psize,
	std::uint32_t ssize, std::uint32_t msize, std::uint32_t v1size, std::uint32_t v2size, std::uint32_t csize)
{
	std::vector<std::uint8_t> neo(4096 + psize + ssize + msize + v1size + v2size + csize, 0);
	neo[0] = 'N'; neo[1] = 'E'; neo[2] = 'O'; neo[3] = 1;
	const std::uint32_t sizes[] = {psize, ssize, msize, v1size, v2size, csize};
	std::size_t at = 4096;
	for (int s = 0; s < 6; ++s) {
		PutLe32(&neo, 4 + 4 * s, sizes[s]);
		for (std::uint32_t i = 0; i < sizes[s]; ++i) neo[at + i] = std::uint8_t(0x10 * (s + 1) + i);
		at += sizes[s];
	}
	PutLe32(&neo, 40, ngh);
	std::vector<std::uint8_t> container(32, 0);
	std::memcpy(container.data(), kMisterNeoGeoMagic, 8);
	PutLe32(&container, 8, flags);
	PutLe32(&container, 12, kMisterNeoGeoSystemBytes);
	PutLe32(&container, 16, kMisterNeoGeoLoBytes);
	PutLe32(&container, 20, kMisterNeoGeoSfixBytes);
	PutLe32(&container, 24, std::uint32_t(neo.size()));
	container.insert(container.end(), kMisterNeoGeoSystemBytes, 0xa0);
	container.insert(container.end(), kMisterNeoGeoLoBytes, 0xb0);
	container.insert(container.end(), kMisterNeoGeoSfixBytes, 0xc0);
	container.insert(container.end(), neo.begin(), neo.end());
	return container;
}

void TestTheNeoGeoPlanIsMainsOrderWithItsQuirks()
{
	// King of Fighters 94's NGH sets the ROM and P ROM waits.
	const auto container = NeoGeoContainer(kMisterNeoGeoMvs, 0x055, 0x300, 0x80, 0x80, 0x100, 0x80, 0x200);
	MisterNeoGeoLoad load;
	assert(MisterNeoGeoPlan(container, kMisterNeoGeoSdramChipBytes, &load).ok());
	assert(load.mvs);
	// An ADPCM-B ROM is present, so the ADPCM-A ROM is not played as PCM.
	assert(load.config == (1u << 28 | 1u << 29));
	const std::uint8_t order[] = {4, 8, 9, 16, 48, 15, 0, 2, 1};
	assert(load.sections.size() == sizeof order);
	for (std::size_t i = 0; i < sizeof order; ++i) assert(load.sections[i].index == order[i]);
	// P is padded to whole MiB; the system ROMs follow the header.
	assert(load.sections[0].size == 0x300 && load.sections[0].padded == 1u << 20);
	assert(load.sections[6].offset == 32 && load.sections[6].size == kMisterNeoGeoSystemBytes);
	assert(load.sections[8].kind == MisterNeoGeoKind::bytes);
	// Blue's Journey's V ROMs are not mirrored: each fills 16 MiB with 0x08,
	// and with no ADPCM-B ROM the core plays the ADPCM-A ROM as PCM.
	const auto blue = NeoGeoContainer(0, 0x022, 0x100, 0, 0, 0x100, 0, 0x80);
	assert(MisterNeoGeoPlan(blue, kMisterNeoGeoSdramChipBytes, &load).ok());
	assert(!load.mvs && load.config == 1u << 23);
	assert(load.sections[1].index == 16 && load.sections[1].padded == 16u << 20 && load.sections[1].fill == 0x08);
}

void TestANeoGeoContainerIsCheckedBeforeAnyDownload()
{
	MisterNeoGeoLoad load;
	auto container = NeoGeoContainer(0, 0, 0x100, 0, 0, 0, 0, 0x80);
	container[0] = 'X';
	assert(!MisterNeoGeoPlan(container, kMisterNeoGeoSdramChipBytes, &load).ok());
	container = NeoGeoContainer(0, 0, 0x100, 0, 0, 0, 0, 0x80);
	container.pop_back();
	assert(!MisterNeoGeoPlan(container, kMisterNeoGeoSdramChipBytes, &load).ok());
	// Sprites past one 64 MiB SDRAM chip: P ends at 3 MiB, so 61 MiB fit.
	std::vector<std::uint8_t> big = NeoGeoContainer(0, 0, 0x100, 0, 0, 0, 0, 0x80);
	const std::size_t neo_at = 32 + kMisterNeoGeoSystemBytes + kMisterNeoGeoLoBytes + kMisterNeoGeoSfixBytes;
	PutLe32(&big, neo_at + 24, (61u << 20) + 2);
	const mister::Error refused = MisterNeoGeoPlan(big, kMisterNeoGeoSdramChipBytes, &load);
	assert(!refused.ok() && refused.message.find("64 MiB") != std::string::npos);
	// Two chips (1.7) give it 128 MiB: the size check passes, and the
	// container's missing sprite bytes are what refuse it.
	const mister::Error two = MisterNeoGeoPlan(big, 2 * kMisterNeoGeoSdramChipBytes, &load);
	assert(!two.ok() && two.message.find("shorter") != std::string::npos);
	PutLe32(&big, neo_at + 24, (125u << 20) + 2);
	const mister::Error over = MisterNeoGeoPlan(big, 2 * kMisterNeoGeoSdramChipBytes, &load);
	assert(!over.ok() && over.message.find("128 MiB") != std::string::npos);
}

// A bound container is read whole from the staged file, past the stream
// snapshot's 32 MiB, and must still be the library media it names.
void TestABoundN64StreamPastTheSnapshotIsReadWhole()
{
	// The stream snapshot stops at 32 MiB; a 64 MiB cartridge with its boot
	// ROMs is the largest bound stream.
	assert(kMisterN64MaximumBytes > (32u << 20));
	char name[] = "/tmp/n64-bound-XXXXXX";
	const int fd = mkstemp(name);
	assert(fd >= 0);
	std::vector<std::uint8_t> bytes((33u << 20) + 2004);
	for (std::size_t i = 0; i < bytes.size(); ++i) bytes[i] = std::uint8_t(i * 29 + (i >> 11));
	assert(write(fd, bytes.data(), bytes.size()) == static_cast<ssize_t>(bytes.size()));
	close(fd);
	FixedClock clock;
	std::vector<std::uint8_t> stream;
	assert(ReadBoundMisterMedia(name, bytes.size(), kMisterN64MaximumBytes, clock, 2, &stream).ok());
	assert(stream == bytes);
	assert(!ReadBoundMisterMedia(name, bytes.size() - 1, kMisterN64MaximumBytes, clock, 2, &stream).ok());
	assert(!ReadBoundMisterMedia(name, bytes.size(), kMisterN64MaximumBytes, clock, 1, &stream).ok());
	assert(!ReadBoundMisterMedia(name, kMisterN64MaximumBytes + 1, kMisterN64MaximumBytes, clock, 2, &stream).ok());
	assert(!ReadBoundMisterMedia("relative", bytes.size(), kMisterN64MaximumBytes, clock, 2, &stream).ok());
	unlink(name);
}

void TestABoundNeoGeoContainerIsReadWholeAndChecked()
{
	char name[] = "/tmp/neogeo-bound-XXXXXX";
	const int fd = mkstemp(name);
	assert(fd >= 0);
	std::vector<std::uint8_t> bytes((33u << 20) + 7);
	for (std::size_t i = 0; i < bytes.size(); ++i) bytes[i] = std::uint8_t(i * 31 + (i >> 13));
	assert(write(fd, bytes.data(), bytes.size()) == static_cast<ssize_t>(bytes.size()));
	close(fd);
	Sha256 hash;
	hash.Update(bytes.data(), bytes.size());
	const std::string digest = Sha256Hex(hash.Final());
	FixedClock clock;
	std::vector<std::uint8_t> container;
	assert(MisterNeoGeoReadBound(name, bytes.size(), digest, clock, 2, &container).ok());
	assert(container == bytes);
	std::string other = digest;
	other[0] = other[0] == '0' ? '1' : '0';
	assert(MisterNeoGeoReadBound(name, bytes.size(), other, clock, 2, &container).phase == "media_data");
	assert(!MisterNeoGeoReadBound(name, bytes.size() - 1, digest, clock, 2, &container).ok());
	assert(!MisterNeoGeoReadBound(name, bytes.size(), digest, clock, 1, &container).ok());
	assert(!MisterNeoGeoReadBound(name, kMisterNeoGeoMaximumBytes + 1, digest, clock, 2, &container).ok());
	unlink(name);
}

void TestTheNeoGeoReordersAreMains()
{
	MisterNeoGeoSection fix{8, MisterNeoGeoKind::fix, 0, 128, 128, 0};
	std::vector<std::uint8_t> bytes(128);
	for (std::size_t i = 0; i < bytes.size(); ++i) bytes[i] = std::uint8_t(i);
	std::vector<std::uint16_t> words;
	// fix_convert: a tile line is [(10 18) (00 08)].
	MisterNeoGeoWords(bytes, fix, 0, 128, &words);
	assert(words[0] == (0x18 << 8 | 0x10) && words[1] == (0x08 << 8 | 0x00));
	// spr_bswap, then spr_convert_dbl: output words 0-3 are input words 0x21,
	// 0x20, 0x01 and 0x00 of the swapped data, whose word 0 holds bytes 0, 2.
	MisterNeoGeoSection sprite{15, MisterNeoGeoKind::sprite, 0, 256, 256, 0};
	std::vector<std::uint8_t> big(256);
	for (std::size_t i = 0; i < big.size(); ++i) big[i] = std::uint8_t(i);
	MisterNeoGeoWords(big, sprite, 0, 256, &words);
	const auto swapped = [&](std::size_t word) {
		// Word w of the swapped data: bytes 2w and 2w+1 after bytes 1 and 2
		// of each 32-bit word trade places.
		auto byte = [&](std::size_t b) { return big[(b & 3) == 1 ? b + 1 : (b & 3) == 2 ? b - 1 : b]; };
		return std::uint16_t(byte(2 * word) | byte(2 * word + 1) << 8);
	};
	assert(words[0] == swapped(0x21) && words[1] == swapped(0x20));
	assert(words[2] == swapped(0x01) && words[3] == swapped(0x00));
	// The LO ROM goes a byte a word; padding takes the section's fill.
	MisterNeoGeoSection lo{1, MisterNeoGeoKind::bytes, 0, 2, 4, 0x08};
	MisterNeoGeoWords(bytes, lo, 0, 4, &words);
	assert((words == std::vector<std::uint16_t>{0x00, 0x01, 0x08, 0x08}));
}

void TestTheNeoGeoCoreLoadsInResetAndRuns()
{
	FakeShell fake;
	fake.wide = true;
	fake.config = "NEOGEO;;F1,NEO;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	const auto container = NeoGeoContainer(kMisterNeoGeoMvs, 0x055, 0x100, 0x80, 0x80, 0x80, 0, 0x80);
	assert(driver.LoadMedia(container, 100).ok());
	// Downloads by index, in order, with their data words.
	std::vector<std::pair<std::uint16_t, std::vector<std::uint16_t>>> downloads;
	for (const auto& words : fake.files) {
		if (words.size() == 2 && words[0] == 0x55) downloads.push_back({words[1], {}});
		else if (!words.empty() && words[0] == 0x54)
			downloads.back().second.insert(downloads.back().second.end(), words.begin() + 1, words.end());
	}
	const std::uint16_t order[] = {10, 4, 8, 9, 16, 15, 0, 2, 1, 10};
	assert(downloads.size() == sizeof order / sizeof order[0]);
	for (std::size_t i = 0; i < downloads.size(); ++i) assert(downloads[i].first == order[i]);
	assert((downloads[0].second == std::vector<std::uint16_t>{0x8000, 0, 0, 0, 0}));
	assert(downloads[1].second.size() == (1u << 20) / 2 && downloads[1].second[0] == (0x11 << 8 | 0x10));
	assert(downloads[6].second.size() == kMisterNeoGeoSystemBytes / 2 && downloads[6].second[0] == 0xa0a0);
	assert(downloads[8].second.size() == kMisterNeoGeoLoBytes && downloads[8].second[0] == 0xb0);
	assert((downloads[9].second == std::vector<std::uint16_t>{0x8000, 0, (1u << 12 | 1u << 13 | 1u << 7), 0, 0}));
	// The core runs as an MVS once its load is whole.
	assert(fake.status_word == 0x2);
	// A one-chip image sends no memory size.
	assert(fake.memsz == 0);
}

// fes.mister-shell 1.7: an image built with both SDRAM chips says so in
// STATUS; the core is told it has a 128 MB module while held in reset.
void TestATwoChipImageGivesTheNeoGeoCore128MB()
{
	for (const bool two : {false, true}) {
		FakeShell fake;
		fake.wide = true;
		fake.two_chips = two;
		fake.config = "NEOGEO;;F1,NEO;";
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		IdentifyAndStart(driver, descriptor);
		unsigned chips = 0;
		assert(shell.SdramChips(&chips).ok() && chips == (two ? 2u : 1u));
		const auto container = NeoGeoContainer(0, 0x055, 0x100, 0x80, 0x80, 0x80, 0, 0x80);
		assert(driver.LoadMedia(container, 100).ok());
		assert(fake.memsz == (two ? 0x8003 : 0));
		assert(!two || fake.memsz_in_reset);
	}
	// An image older than 1.7 has no such bit: one chip.
	FakeShell old;
	old.version = 0x00010006;
	old.two_chips = true;
	FixedClock clock;
	De25MisterShellSpi shell(old, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	unsigned chips = 0;
	assert(shell.SdramChips(&chips).ok() && chips == 1);
}

// An FESMRA1 stream of the given downloads.
std::vector<std::uint8_t> ArcadeStream(const std::string& names, const std::string& defaults,
	const std::vector<std::pair<std::uint32_t, std::vector<std::uint8_t>>>& downloads)
{
	std::vector<std::uint8_t> stream(kMisterArcadeHeaderBytes + 8 * downloads.size(), 0);
	std::memcpy(stream.data(), kMisterArcadeMagic, 8);
	PutLe32(&stream, 8, std::uint32_t(downloads.size()));
	PutLe32(&stream, 12, std::uint32_t(names.size()));
	PutLe32(&stream, 16, std::uint32_t(defaults.size()));
	stream.insert(stream.end(), names.begin(), names.end());
	stream.insert(stream.end(), defaults.begin(), defaults.end());
	for (std::size_t i = 0; i < downloads.size(); ++i) {
		PutLe32(&stream, kMisterArcadeHeaderBytes + 8 * i, downloads[i].first);
		PutLe32(&stream, kMisterArcadeHeaderBytes + 8 * i + 4, std::uint32_t(downloads[i].second.size()));
		stream.insert(stream.end(), downloads[i].second.begin(), downloads[i].second.end());
	}
	return stream;
}

void TestAnArcadeCoreLoadsItsMraInResetAndRuns()
{
	FakeShell fake;
	// An arcade core names no file entry, and its own buttons.
	fake.config = "A.PACMAN;;J1,Fire,Start 1P,Start 2P,Coin;jn,A,Start,Select,R;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	fake.status_words.clear();
	const auto stream = ArcadeStream("Jump,-,Start,Coin", "B,Start,R",
		{{1, {5}}, {0, {1, 2, 3}}, {254, {0xc9, 0xff, 0, 0, 0, 0, 0, 0}}});
	assert(driver.LoadMedia(stream, 100).ok());
	assert((fake.files == std::vector<std::vector<std::uint16_t>>{
		{0x55, 1}, {0x53, 0xff}, {0x54, 5}, {0x53, 0},
		{0x55, 0}, {0x53, 0xff}, {0x54, 1, 2, 3}, {0x53, 0},
		{0x55, 254}, {0x53, 0xff}, {0x54, 0xc9, 0xff, 0, 0, 0, 0, 0, 0}, {0x53, 0}}));
	// Reset is held from before the first download until after the last.
	assert((fake.status_words == std::vector<std::uint16_t>{1, 0}));
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.SetButtons(context, kMisterShellPadB | kMisterShellPadStart | kMisterShellPadR, 100).error.ok());
	assert(fake.joystick == (0x10 | 0x40 | 0x80));
}

void TestCps15SettingsAndTwoButtons()
{
	FakeShell fake;
	fake.config = "JTCPS15;;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	CoreDescriptor descriptor = Descriptor();
	descriptor.core.id = kMisterCps15CoreId;
	IdentifyAndStart(driver, descriptor);
	fake.status_words.clear();

	// JTFRAME leaves four unused slots between the game buttons and Start.
	auto stream = ArcadeStream("Attack,Jump,-,-,-,-,Start,Coin,Core credits,Test,Service",
		"A,B,Start,Select,L2,R2,L3", {{0, {1, 2}}, {2, std::vector<std::uint8_t>(128, 7)}, {1, {3, 4}}});
	PutLe32(&stream, 20, 2);
	PutLe32(&stream, 24, 128);
	std::vector<std::uint8_t> saved(128, 9);
	assert(driver.KeepsSave(stream) && driver.LoadCartridge(stream, &saved, 100).ok());
	assert((fake.status_words == std::vector<std::uint16_t>{1, 0}));
	// The saved EEPROM follows the MRA defaults and mod, both in reset.
	assert(fake.files.size() == 16);
	assert((fake.files[4] == std::vector<std::uint16_t>{0x55, 2}));
	assert(fake.files[6].size() == 129 && fake.files[6].back() == 7);
	assert((fake.files[12] == std::vector<std::uint16_t>{0x55, 2}));
	assert(fake.files[14].size() == 129 && fake.files[14].back() == 9);
	assert(driver.SetController(0, kMisterShellPadA | kMisterShellPadX, 0, 100).ok() && fake.joystick == 0x10);
	assert(driver.SetController(0, kMisterShellPadB | kMisterShellPadStart, 0, 100).ok() && fake.joystick == 0x420);
	assert(driver.SetController(1, kMisterShellPadSelect, 0, 100).ok() && fake.second == 0x800);
}

void TestAnArcadePauseNamesTheButtonThatEndsIt()
{
	FakeShell fake;
	fake.config = "A.ARKANOID;;J1,Fire,Fast,Start P1,Coin,Start P2,Pause;jn,A,B,Start,Select,R,L;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	auto pads = [&](std::uint16_t first, std::uint16_t second) {
		assert(driver.SetController(0, first, 0, 100).ok() && driver.SetController(1, second, 0, 100).ok());
		return driver.PausedButton();
	};
	// A console core's Pause need not be a toggle: only an arcade game reports one.
	assert(pads(kMisterShellPadL, 0).empty() && pads(0, 0).empty());
	assert(driver.LoadMedia(ArcadeStream("", "", {{0, {1}}}), 100).ok());
	assert(pads(0, 0).empty() && pads(kMisterShellPadA, 0).empty());
	assert(pads(kMisterShellPadL, 0) == "l" && pads(kMisterShellPadL | kMisterShellPadA, 0) == "l");
	assert(pads(0, 0) == "l");
	// Either pad ends it. A second pad's press during the first's is not another.
	assert(pads(0, kMisterShellPadL).empty() && pads(kMisterShellPadL, kMisterShellPadL).empty());
	assert(pads(0, 0).empty() && pads(kMisterShellPadL, 0) == "l");
	// Holding the core in reset ends the pause.
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Quiesce(context, 100).error.ok() && driver.PausedButton().empty());

	const std::string config = "X;;J1,Fire,Pause;jn,A,L;";
	auto pause = [&](const std::string& names, const std::string& defaults) {
		return MisterPauseButton(config, names, MisterJoystickMap(config, names, defaults));
	};
	using Entry = std::pair<std::uint32_t, std::uint32_t>;
	assert(pause("", "") == Entry(kMisterShellPadL, 0x20));
	assert(pause("Jump,-,Coin, PAUSE", "A,Select,X") == Entry(kMisterShellPadX, 0x80));
	// No Pause button, one without a control, and one off the twelve buttons.
	assert(pause("Jump,Coin", "A,B") == Entry() && pause("Jump,Pause", "A") == Entry());
	assert(pause("Jump,Pause", "A,L2") == Entry());
}

void TestCps2ByteBurstsAndSixButtons()
{
	FakeShell fake;
	fake.config = "JTCPS2;;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	CoreDescriptor descriptor = Descriptor();
	descriptor.core.id = kMisterCps2CoreId;
	IdentifyAndStart(driver, descriptor);
	fake.status_words.clear();

	// A synthetic 44 MiB set with a partial last bank, then EEPROM and mod.
	constexpr std::size_t rom_size = 0x2c42040;
	auto stream = ArcadeStream("P1,P2,P3,K1,K2,K3,Start,Coin", "A,B,X,Y,L,R,Start,Select",
		{{0, std::vector<std::uint8_t>(rom_size)}, {2, std::vector<std::uint8_t>(128, 7)}, {1, {8, 9}}});
	PutLe32(&stream, 20, 2);
	PutLe32(&stream, 24, 128);
	MisterArcadeLoad load;
	assert(MisterArcadePlan(stream, &load).ok() && driver.KeepsSave(stream));
	const auto rom = stream.begin() + load.downloads.front().offset;
	for (std::size_t i = 0; i < rom_size; ++i) rom[i] = std::uint8_t(i ^ (i >> 20));
	assert(driver.LoadMedia(stream, clock.NowMs() + NativeTimeouts{}.media_io_ms).ok());
	assert((fake.status_words == std::vector<std::uint16_t>{1, 0}));
	assert(fake.commits > 44000 && !fake.fault && !fake.dropped);
	assert((fake.files[0] == std::vector<std::uint16_t>{0x55, 0}));
	std::size_t command = 2, bytes = 0;
	while (fake.files.at(command)[0] == 0x54) {
		const auto& words = fake.files[command++];
		assert(bytes + words.size() - 1 <= rom_size);
		assert(std::equal(words.begin() + 1, words.end(), rom + bytes));
		bytes += words.size() - 1;
	}
	assert(bytes == rom_size && fake.files.size() == command + 9);
	assert((fake.files[command + 1] == std::vector<std::uint16_t>{0x55, 2}));
	assert(fake.files[command + 3].size() == 129);
	assert((fake.files[command + 5] == std::vector<std::uint16_t>{0x55, 1}));
	assert((fake.files[command + 7] == std::vector<std::uint16_t>{0x54, 8, 9}));
	assert(driver.SetController(0, kMisterShellPadA | kMisterShellPadB | kMisterShellPadX | kMisterShellPadY |
		kMisterShellPadL | kMisterShellPadR, 0, 100).ok() && fake.joystick == 0x3f0);
	assert(driver.SetController(1, kMisterShellPadStart | kMisterShellPadSelect, 0, 100).ok() && fake.second == 0xc00);
}

void TestAnArcadeStreamIsCheckedBeforeAnyDownload()
{
	MisterArcadeLoad load;
	const auto good = ArcadeStream("Fire", "A", {{0, {1, 2}}});
	assert(MisterArcadePlan(good, &load).ok());
	assert(load.button_names == "Fire" && load.button_defaults == "A");
	assert(load.downloads.size() == 1 && load.downloads[0].offset == good.size() - 2 && load.downloads[0].size == 2);
	// A game without ROMs still sends its switches, or nothing.
	assert(MisterArcadePlan(ArcadeStream("", "", {}), &load).ok() && load.downloads.empty());
	for (std::size_t size = 0; size < good.size(); ++size)
		assert(!MisterArcadePlan({good.begin(), good.begin() + std::ptrdiff_t(size)}, &load).ok());
	auto bad = good;
	bad.push_back(0);
	assert(!MisterArcadePlan(bad, &load).ok());
	for (const std::size_t word : {8u, 12u, 16u, 20u, 28u, 36u}) {
		bad = good;
		PutLe32(&bad, word, 0xffffffffu);
		assert(!MisterArcadePlan(bad, &load).ok());
	}
	for (std::uint8_t turn = 0; turn <= 5; ++turn) {
		auto turned = good;
		PutLe32(&turned, 28, turn);
		assert(MisterArcadePlan(turned, &load).ok() == (turn <= 4) && load.turn == (turn <= 4 ? turn : 4));
	}
	assert(!MisterArcadePlan(ArcadeStream("", "", {{256, {1}}}), &load).ok());
	assert(!MisterArcadePlan(ArcadeStream("", "", {{0, {}}}), &load).ok());
}

// One data track and optionally a CDDA track, the BIOS, then ten raw sectors.
std::unique_ptr<RawCdFile> DataDisc(std::vector<std::uint8_t>* bios, const char* magic, std::size_t bios_bytes,
	bool audio = false)
{
	std::vector<std::uint8_t> file(magic, magic + 8);
	const auto put = [&](std::uint32_t value) {
		for (int i = 0; i < 4; ++i) file.push_back(std::uint8_t(value >> (8 * i)));
	};
	for (const auto value : {audio ? 2u : 1u, 10u, 0u, 0u, 1u}) put(value);
	if (audio) for (const auto value : {4u, 4u, 0u}) put(value);
	file.resize(file.size() + bios_bytes + 10 * kRawSectorBytes, 0x5a);
	char path[] = "/tmp/de25_mister_disc_XXXXXX";
	const int fd = mkstemp(path);
	assert(fd >= 0 && write(fd, file.data(), file.size()) == ssize_t(file.size()));
	close(fd);
	Sha256 hash;
	hash.Update(file.data(), file.size());
	FixedClock clock;
	std::unique_ptr<RawCdFile> disc;
	assert(RawCdFile::Open(magic, bios_bytes, path, file.size(), Sha256Hex(hash.Final()),
		clock, 100, bios, &disc).ok());
	unlink(path);
	return disc;
}

void TestMegaCdDriveOverShell()
{
	FakeShell fake;
	fake.wide = true;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	assert(shell.Identify(6, 100).ok() && shell.SynchronizeCore(100).ok());
	std::vector<std::uint8_t> bios;
	MisterMegaCd drive(shell, DataDisc(&bios, "FESMCD1", kMegaCdBiosBytes, true));
	// PLAY at 00:02:00. An unchanged request counter issues only one reply.
	fake.cd_request = {1, 0, 3, 0x0020, 0};
	for (unsigned tick = 0; tick != 17; ++tick) assert(drive.Poll(tick * 14, 100).ok());
	assert((fake.cd_reply == std::vector<std::uint16_t>{0x00f2, 0, 0x01e0}));
	// Four data sectors, then the audio FIFO blocks the first CDDA transfer.
	assert(fake.files.size() == 16 && fake.cd_fifo_query && fake.commits);
	for (unsigned i = 0; i != 4; ++i) {
		const auto& sector = fake.files[4 * i + 2];
		assert((fake.files[4 * i] == std::vector<std::uint16_t>{0x55, 2}));
		assert(sector.size() == 1 + kRawSectorBytes / 2 && sector.front() == 0x54);
		assert(sector[7] == 0x0200 && sector[8] == 0x0100 + i && sector[9] == 0x5a5a);
	}
	fake.cd_fifo_ready = true;
	assert(drive.Poll(17 * 14, 100).ok());
	assert(fake.files.size() == 20 && (fake.files[16] == std::vector<std::uint16_t>{0x55, 4}));
	assert(fake.files[18].size() == 1 + kRawSectorBytes && fake.files[18].back() == 0x5a5a);
	assert(drive.Poll(18 * 14, 100).ok());
	assert(fake.files.size() == 24 && fake.files[22].size() == 1 + kRawSectorBytes / 2);
}

void TestMegaCdMountAndSave()
{
	for (int bad_sector : {-1, 15}) {
		FakeShell fake;
		fake.wide = fake.sd_core = true;
		fake.config = "MegaCD;;S0,CUECHD,Insert Disk;O67,Region,Auto,JP,US,EU;";
		fake.save_word = 2;
		fake.save_bit = 1u << 1;
		fake.wrong_sector = bad_sector;
		fake.ram.resize(kMegaCdBackupBytes);
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		IdentifyAndStart(driver, descriptor);
		std::vector<std::uint8_t> bios, ram(kMegaCdBackupBytes);
		for (std::size_t i = 0; i < ram.size(); ++i) ram[i] = std::uint8_t(i ^ (i >> 8));
		auto disc = DataDisc(&bios, "FESMCD1", kMegaCdBiosBytes);
		bios[0] = 0x12;
		bios[1] = 0x34;
		assert(driver.LoadMegaCd(bios, std::move(disc), ram, 100).ok());
		assert((fake.run_changes == std::vector<std::uint32_t>{0, 1}));
		assert(driver.SetOption(6, 2, 100).ok());
		std::vector<CoreOption> options;
		assert(driver.Options(&options, 100).ok());
		assert(options.size() == 1 && options.front().next_launch && options.front().value == 2);
		std::vector<std::uint8_t> saved{0xcc};
		auto result = driver.ReadBackup(&saved, 100);
		if (bad_sector < 0) {
			assert(result.ok() && saved == ram);
		} else {
			assert(!result.ok() && saved == std::vector<std::uint8_t>{0xcc});
		}
		CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Quiesce(context, 100).error.ok());
		assert(fake.ram == ram && fake.mounted == 1 && fake.mount_size == ram.size());
		assert((fake.status[1] & fake.save_bit) == 0 && !(fake.status[0] & (3 << 6)));
		assert(fake.files.front() == std::vector<std::uint16_t>({0x55, 0}));
		assert(fake.files[3][0] == 0x54 && fake.files[3][1] == 0x3412);
		std::size_t sent = 0;
		for (const auto& words : fake.files)
			if (words[0] == 0x54) sent += 2 * (words.size() - 1);
		assert(sent == bios.size());
		const auto end = fake.files.end();
		assert((end[-3] == std::vector<std::uint16_t>{0x55, 5}));
		assert((end[-2] == std::vector<std::uint16_t>{0x53, 0xff}));
		assert((end[-1] == std::vector<std::uint16_t>{0x53, 0}));
		assert(!driver.ReadBackup(&saved, 100).ok());
	}
}

void TestMegaCd32XBoot()
{
	CoreDescriptor descriptor = Descriptor();
	descriptor.core.id = kMisterMegaCdCoreId;
	descriptor.target.programming_profile = "de25-mister-shell-v1";
	descriptor.abi.minor = 6;
	descriptor.format = 6;
	descriptor.abi.major = 1;
	assert(!MisterMegaCdBoot(descriptor));
	descriptor.has_firmware = true;
	CoreFirmwareSlot slot;
	slot.id = "sega32x";
	slot.delivery = "mister-ioctl";
	slot.when_extensions = {".cue", ".chd"};
	slot.files = {{"master", 6, {"32x_m_bios.bin"}, {2048}}, {"slave", 6, {"32x_s_bios.bin"}, {1024}}};
	descriptor.firmware.slots.push_back(slot);
	const auto* boot = MisterMegaCdBoot(descriptor);
	assert(boot && boot->payload_bytes == 3072);
	auto wrong = descriptor;
	wrong.firmware.slots.front().files[1].target_index = 5;
	assert(!MisterMegaCdBoot(wrong));
	wrong = descriptor;
	wrong.target.programming_profile = "mister-megacd-v1";
	assert(!MisterMegaCdBoot(wrong));
	assert(!Mister32XCartridge(descriptor));
	slot.id = "sega32xcart";
	slot.required = true;
	slot.when_extensions = {".32x"};
	slot.files.push_back({"vector", 6, {"32x_g_bios.bin"}, {256}});
	descriptor.firmware.slots.push_back(slot);
	assert(Mister32XCartridge(descriptor) && MisterMegaCdBoot(descriptor) == boot);
	wrong = descriptor;
	wrong.firmware.slots.back().files[2].sizes[0] = 512;
	assert(!MisterMegaCdBoot(wrong) && !Mister32XCartridge(wrong));
	wrong = descriptor;
	wrong.firmware.slots.back().required = false;
	assert(!Mister32XCartridge(wrong));
	wrong = descriptor;
	wrong.firmware.slots.back().when_extensions = {".cue"};
	assert(!Mister32XCartridge(wrong));

	// Keep the same digest, BIOS, sector zero and save slot whether or not
	// firmware is supplied. Include two tracks to catch shifted table offsets.
	using Bytes = std::vector<std::uint8_t>;
	Bytes cd{'F','E','S','M','C','D','1',0};
	cd.resize(40);
	cd[8] = 2;
	cd[12] = 10;
	cd[24] = 1;
	cd[28] = cd[32] = 4;
	cd.resize(40 + kMegaCdBiosBytes, 0x5a);
	cd.resize(cd.size() + 10 * kRawSectorBytes, 0x81);
	Sha256 hash;
	hash.Update(cd.data(), cd.size());
	const auto digest = Sha256Hex(hash.Final());
	Bytes stream{'F','E','S','B','O','O','T','1', 2,0,0,0, 6,0,0,0, 0,8,0,0, 6,0,0,0, 0,4,0,0};
	for (unsigned i = 0; i != 3072; ++i) stream.push_back(std::uint8_t((i >> 8) ^ i));
	stream.insert(stream.end(), cd.begin(), cd.end());
	FixedClock clock;
	Bytes bios;
	auto open = [&](const Bytes& data, const RawCdBoot* declared) {
		char path[] = "/tmp/de25_megacd_XXXXXX";
		const int fd = mkstemp(path);
		assert(fd >= 0 && write(fd, data.data(), data.size()) == ssize_t(data.size()));
		close(fd);
		std::unique_ptr<RawCdFile> media;
		const auto result = RawCdFile::Open("FESMCD1", kMegaCdBiosBytes, path, data.size(), digest,
			clock, 100, &bios, &media, declared);
		unlink(path);
		assert(!media || result.ok());
		return media;
	};
	assert(!open(stream, nullptr));
	assert(open(cd, boot)->boot().empty());
	for (auto offset : {0, 8, 12, 16, 20, 24, 3100, 3140, int(stream.size()) - 1}) {
		auto broken = stream;
		broken[offset] ^= 1;
		assert(!open(broken, boot));
	}
	assert(!open(Bytes(stream.begin(), stream.begin() + 3099), boot));
	{
		FakeShell fake;
		fake.wide = fake.sd_core = true;
		fake.config = "MegaCD;;S0,CUECHD,Insert Disk;";
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		IdentifyAndStart(driver, descriptor);
		fake.ignore_run_write = true;
		Bytes ram(kMegaCdBackupBytes);
		auto media = open(stream, boot);
		assert(media && !driver.LoadMegaCd(bios, std::move(media), ram, 100).ok());
		assert(fake.run && (fake.status_word & 1) && fake.files.empty() && !fake.mounted);
	}
	for (bool fail : {false, true}) {
		auto media = open(stream, boot);
		assert(media && media->tracks().size() == 2 && media->tracks()[1].start == 4);
		assert(bios == Bytes(kMegaCdBiosBytes, 0x5a));
		std::uint8_t first = 0;
		assert(media->Read(0, &first, 1) && first == 0x81);
		FakeShell fake;
		fake.wide = fake.sd_core = true;
		fake.config = "MegaCD;;S0,CUECHD,Insert Disk;";
		fake.ram.resize(kMegaCdBackupBytes);
		fake.fail_expansion = fail;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		IdentifyAndStart(driver, descriptor);
		Bytes ram(kMegaCdBackupBytes, 0x42);
		const auto result = driver.LoadMegaCd(bios, std::move(media), ram, 100);
		assert(fake.ram == ram && fake.mounted == 1);
		assert(!fake.expansion_while_running);
		if (fail) {
			assert((fake.run_changes == std::vector<std::uint32_t>{0, 1, 0}));
			assert(!result.ok() && (fake.status_word & 1));
			assert(!driver.LoadMegaCd(bios, open(stream, boot), ram, 100).ok());
			assert(fake.status_word & 1);
			continue;
		}
		assert(result.ok() && !(fake.status_word & 1));
		assert((fake.run_changes == std::vector<std::uint32_t>{0, 1, 0, 1}));
		CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Quiesce(context, 100).error.ok());
		const auto end = fake.files.end();
		assert((end[-7] == std::vector<std::uint16_t>{0x55, 5}));
		assert((end[-4] == std::vector<std::uint16_t>{0x55, 6}));
		assert((end[-3] == std::vector<std::uint16_t>{0x53, 0xff}));
		assert(end[-2].size() == 1537 && end[-2][0] == 0x54);
		for (unsigned i = 0; i < 3072; i += 2)
			assert(end[-2][1 + i / 2] == (stream[28 + i] | (stream[29 + i] << 8)));
		assert((end[-1] == std::vector<std::uint16_t>{0x53, 0}));
	}
}

void TestMegaCd32XCartridge()
{
	using Bytes = std::vector<std::uint8_t>;
	const std::size_t offset = 36 + kSega32XBootBytes;
	Bytes stream{'F','E','S','B','O','O','T','1'};
	stream.resize(offset + 4096);
	PutLe32(&stream, 8, 3);
	for (unsigned i = 0; i < 3; ++i) {
		PutLe32(&stream, 12 + i * 8, 6);
		PutLe32(&stream, 16 + i * 8, i == 0 ? 2048 : (i == 1 ? 1024 : 256));
	}
	for (std::size_t i = 36; i < stream.size(); ++i) stream[i] = std::uint8_t(i * 19 + (i >> 5));
	std::copy_n("SEGA 32X", 8, stream.begin() + offset + 256);
	Sha256 hash;
	hash.Update(stream.data() + offset, stream.size() - offset);
	const auto digest = Sha256Hex(hash.Final());
	CoreDescriptor descriptor = Descriptor();
	descriptor.core.id = kMisterMegaCdCoreId;
	descriptor.abi.minor = 6;
	enum { success, fail_hold, fail_cart, fail_boot, fail_last, maximum };
	for (int mode = success; mode <= maximum; ++mode) {
		FixedClock clock;
		FakeShell fake;
		fake.wide = true;
		fake.config = "MegaCD;;S0,CUECHD,Insert Disk;";
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		IdentifyAndStart(driver, descriptor);
		auto invalid = [&](const Bytes& data, const std::string& id) {
			assert(!driver.Load32XCartridge(data, id, 100).ok());
			assert(fake.files.empty() && fake.run && !(fake.status_word & 1));
		};
		invalid(stream, std::string(64, '0'));
		invalid(Bytes(stream.begin() + offset, stream.end()), digest);
		invalid(Bytes(stream.begin(), stream.begin() + offset), digest);
		for (auto i : {8u, 12u, 16u, 20u, 24u, 28u, 32u}) {
			auto bad = stream;
			bad[i] ^= 1;
			invalid(bad, digest);
		}
		for (auto size : {1022u, 1025u, 4096u, (4u << 20) + 2u}) {
			auto bad = stream;
			bad.resize(offset + size);
			if (size == 4096) bad[offset + 256] ^= 1;
			Sha256 changed;
			changed.Update(bad.data() + offset, size);
			invalid(bad, Sha256Hex(changed.Final()));
		}
		// A full cartridge needs four FileIO data commands under one download.
		// Distinct page data makes an offset reset at a command boundary visible.
		auto image = stream;
		if (mode == maximum || mode == fail_last) {
			image.resize(offset + (4u << 20));
			for (std::size_t i = 4096; i < (4u << 20); ++i)
				image[offset + i] = std::uint8_t(i + (i >> 9) + (i >> 20));
		}
		Sha256 payload;
		payload.Update(image.data() + offset, image.size() - offset);
		const auto id = Sha256Hex(payload.Final());
		fake.ignore_run_write = mode == fail_hold;
		fake.fail_cartridge = mode == fail_cart || mode == fail_last;
		if (mode == fail_last) fake.fail_at_word = (image.size() - offset) / 2 - FesMisterShellFileBankWords;
		fake.fail_expansion = mode == fail_boot;
		const bool ok = mode == success || mode == maximum;
		assert(driver.Load32XCartridge(image, id, 100).ok() == ok);
		assert(!fake.expansion_while_running && !fake.cartridge_while_running);
		assert(!fake.mounted);
		const auto before = fake.files;
		assert(!driver.Load32XCartridge(image, id, 100).ok() && fake.files == before);
		if (!ok) {
			assert(fake.status_word & 1);
			if (mode == fail_hold) assert(fake.files.empty());
			else assert(!fake.run);
			if (mode == fail_cart) assert(fake.files.size() == 4);
			if (mode == fail_last) assert(fake.files.size() == 7 && fake.cartridge_words == fake.fail_at_word);
			continue;
		}
		assert(!(fake.status_word & 1));
		assert((fake.run_changes == std::vector<std::uint32_t>{0, 1, 0, 1}));
		assert(fake.files.size() == (mode == maximum ? 11 : 8));
		assert(fake.cartridge_words == (image.size() - offset) / 2);
		std::size_t command = 0;
		auto download = [&](std::uint16_t index, std::size_t start, std::size_t size) {
			assert((fake.files.at(command++) == std::vector<std::uint16_t>{0x55, index}));
			assert((fake.files.at(command++) == std::vector<std::uint16_t>{0x53, 0xff}));
			for (std::size_t base = 0; base < size; base += 1u << 20) {
				const auto& words = fake.files.at(command++);
				const auto length = std::min<std::size_t>(size - base, 1u << 20);
				assert(words.size() == length / 2 + 1 && words[0] == 0x54);
				for (std::size_t i = 0; i < length; i += 2) {
					const auto p = start + base + i;
					assert(words[1 + i/2] == (image[p] | (image[p+1] << 8)));
				}
			}
			assert((fake.files.at(command++) == std::vector<std::uint16_t>{0x53, 0}));
		};
		download(64, offset, image.size() - offset);
		download(6, 36, kSega32XBootBytes);
		assert(command == fake.files.size());
	}
}

void TestMegaCdRequiresWideMegaCdCore()
{
	for (int which = 0; which < 3; ++which) {
		FakeShell fake;
		fake.wide = which != 0;
		fake.config = which == 1 ? "PSX;;" : "MegaCD;;";
		if (which == 2) fake.version = (1u << 16) | 5;
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		IdentifyAndStart(driver, descriptor);
		std::vector<std::uint8_t> bios, ram(kMegaCdBackupBytes);
		auto disc = DataDisc(&bios, "FESMCD1", kMegaCdBiosBytes);
		assert(driver.LoadMegaCd(bios, std::move(disc), ram, 100).code == mister::ErrorCode::unsupported_interface);
		assert(fake.files.empty());
	}
}

void TestPceDisc()
{
	using Bytes = std::vector<std::uint8_t>;
	FixedClock clock;
	const Bytes bios(kPceCdBiosBytes, 0x49);
	Bytes iso(4096, 0x5a);
	std::copy_n("FESBOOT1", 8, iso.begin()); // The data itself stays opaque.
	const Bytes cooked = BootStream(bios, iso);
	Bytes raw{'F','E','S','P','C','D','2',0};
	raw.resize(40);
	raw[8] = 2;
	raw[12] = 5;
	raw[20] = 1; // Track 1, audio, begins after one sector of pregap.
	raw[28] = 3;
	raw[32] = 4;
	raw[36] = 1; // Track 2, data, begins at LBA 4.
	raw.insert(raw.end(), bios.begin(), bios.end());
	const auto payload = raw.size();
	raw.resize(payload + 5 * kRawSectorBytes, 0xcc);
	const auto audio = payload + kRawSectorBytes;
	for (unsigned i = 0; i < kRawSectorBytes; ++i) raw[audio + i] = std::uint8_t(7 * i + 1);
	const auto user = payload + 4 * kRawSectorBytes + 16;
	std::fill_n(raw.begin() + user, kPceCdSectorBytes, 0xe9);

	const auto digest = [](const Bytes& data) {
		Sha256 hash;
		hash.Update(data.data(), data.size());
		return Sha256Hex(hash.Final());
	};
	const auto iso_id = digest(iso);
	const auto raw_id = digest(raw);
	Bytes card;
	auto open = [&](const Bytes& bytes, const std::string& id, bool mixed, bool truncate = false) {
		char path[] = "/tmp/de25_pce_XXXXXX";
		const int fd = mkstemp(path);
		assert(fd >= 0 && write(fd, bytes.data(), bytes.size()) == ssize_t(bytes.size()));
		std::unique_ptr<MisterPceDisc> disc;
		auto result = MisterPceDisc::Open(path, bytes.size(), id, mixed, clock, 100, &card, &disc);
		assert(result.ok() == bool(disc));
		if (truncate) assert(ftruncate(fd, 0) == 0);
		close(fd);
		assert(unlink(path) == 0); // As on the kit after staging.
		if (disc) assert(card == bios);
		return disc;
	};
	assert(!open(cooked, digest(cooked), false)); // The card is outside the ISO digest.
	assert(!open(raw, iso_id, true));
	assert(!open(raw, raw_id, false));
	assert(!open(cooked, iso_id, true));
	for (unsigned at : {0, 8, 12, 16, 20 + int(kPceCdBiosBytes)}) {
		auto broken = cooked;
		broken[at] ^= 1;
		assert(!open(broken, iso_id, false));
	}
	assert(!open(BootStream(bios, {}), digest({}), false));
	assert(!open(BootStream(bios, {1}), digest({1}), false));
	Bytes bad = raw;
	bad[36] = 0;
	assert(!open(bad, digest(bad), true)); // No data track.
	clock.now = 100;
	assert(!open(raw, raw_id, true) && !open(cooked, iso_id, false));
	clock.now = 1;
	Bytes block(512);
	assert(!open(cooked, iso_id, false, true)->ReadSd(0, 0, 512, &block).ok());
	assert(!open(raw, raw_id, true, true)->ReadSd(0, 9, 512, &block).ok());

	// PRE on track 1 and a second index. Carry both pregaps as INDEX 00.
	Bytes over_capacity = raw;
	over_capacity[9] = 29;
	assert(!open(over_capacity, digest(over_capacity), true));
	Bytes positions = raw;
	positions[9] = 2;
	positions.insert(positions.begin() + 40, 16, 0);
	PutLe32(&positions, 40, 0x10101);
	PutLe32(&positions, 44, 1);
	PutLe32(&positions, 48, 0x10102);
	PutLe32(&positions, 52, 2);
	auto indexed = open(positions, digest(positions), true);
	Bytes directory(512);
	assert(indexed && indexed->ReadSd(0, 0, 512, &directory).ok());
	Bytes expected(512);
	PutLe32(&expected, 0, 0x02000005);
	PutLe32(&expected, 4, 0x03000001);
	PutLe32(&expected, 8, 0x81000004);
	PutLe32(&expected, 400, 0x80000000);
	PutLe32(&expected, 404, 0x81000001);
	PutLe32(&expected, 408, 0x82000002);
	PutLe32(&expected, 412, 3);
	assert(directory == expected);
	assert(indexed->ReadSd(0, 9, 512, &block).ok() && block[0] == 1);
	for (auto field : {9, 40, 41, 44, 48, 49, 50, 52}) {
		auto broken = positions;
		broken[field] = 0xff;
		assert(!open(broken, digest(broken), true));
	}
	auto disc = open(raw, raw_id, true);
	assert(disc && disc->size() == 512 + 5 * 4096);
	Bytes toc(512, 0);
	PutLe32(&toc, 0, 0x02000005);
	PutLe32(&toc, 4, 1);
	PutLe32(&toc, 8, 0x80000004);
	assert(disc->ReadSd(0, 0, 512, &block).ok() && block == toc);
	assert(!disc->ReadSd(0, 41, 512, &block).ok());
	assert(!disc->ReadSd(0, UINT32_MAX, 512, &block).ok());
	assert(!disc->ReadSd(1, 0, 512, &block).ok());
	assert(!disc->ReadSd(0, 0, 256, &block).ok());
	assert(!disc->WriteSd(0, 1, 512, block).ok());
	Bytes burst(2560, 0xcc);
	assert(disc->ReadSd(0, 1, 512, &burst).ok() && burst == Bytes(2560, 0));
	assert(disc->ReadSd(0, 25, 512, &burst).ok() && burst == Bytes(2560, 0));
	assert(!disc->ReadSd(0, 8, 512, &burst).ok());
	Bytes data(kPceCdSectorBytes, 0xe9);
	assert(disc->ReadSd(0, 33, 512, &burst).ok());
	auto padded = data;
	padded.resize(2560);
	assert(burst == padded); // Audio prefetch onto a data track cannot expose raw ECC bytes.
	Bytes pcm(raw.begin() + audio, raw.begin() + audio + kRawSectorBytes);
	pcm.resize(2560);

	const char* legacy = "PCE;;F0,PCE,Card;F1,SGX,SuperGrafx;S0,ISO,Data disc;";
	const char* both = "PCE;;F0,PCE,Card;F1,SGX,SuperGrafx;S0,ISOPCD,Disc;";
	const auto mount = [&](const char* config, bool mixed, int lba, const Bytes& expected) {
		FakeShell fake;
		fake.wide = fake.sd_core = true;
		fake.config = config;
		fake.first_lba = lba;
		fake.requested_blocks = expected.size() / 512;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		IdentifyAndStart(driver, descriptor);
		auto media = mixed ? open(raw, raw_id, true) : open(cooked, iso_id, false);
		const auto size = media->size();
		auto err = driver.LoadPceDisc(card, std::move(media), 100);
		if (expected.empty()) {
			assert(err.code == mister::ErrorCode::unsupported_interface);
			assert(fake.files.empty() && !fake.mounted);
			return;
		}
		assert(err.ok());
		for (int i = 0; i < 2000 && !fake.received.load(); ++i)
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		Bytes saved;
		assert(!driver.ReadBackup(&saved, 100).ok());
		assert(fake.received.load() && fake.sector_words == MisterIoWords(expected.data(), expected.size(), true));
		assert(fake.mounted == 0x81 && fake.mount_size == size && fake.mounted_in_reset && !fake.mounted_in_download);
		assert(fake.status_word == 0 && fake.files.size() == 4);
		assert(fake.files[0] == std::vector<std::uint16_t>({0x55, 0}));
		assert(fake.files[2].size() == 1 + kPceCdBiosBytes / 2 && fake.files[2][1] == 0x4949);
		driver.NameMedia("pce");
		assert(driver.LoadMedia({1, 2, 3, 4}, 100).ok());
		assert(fake.run_changes == std::vector<std::uint32_t>({0, 1, 0, 1}));
		CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Quiesce(context, 100).error.ok());
	};
	mount(legacy, true, 0, {});
	mount("PCE;;F0,PCE;S1,ISOPCD;", true, 0, {});
	mount("PCE;;F1,PCE;S0,ISOPCD;", true, 0, {});
	mount("Other;;F0,PCE;S0,ISOPCD;", true, 0, {});
	mount(legacy, false, 0, Bytes(iso.begin(), iso.begin() + 512));
	mount(both, false, 4, Bytes(iso.begin() + 2048, iso.end()));
	mount(both, true, 0, toc);
	mount(both, true, 9, pcm);
	mount(both, true, 33, data);
}

void TestThePsxCoreMountsItsDiscAndSavesItsCard()
{
	FakeShell fake;
	fake.wide = true;
	fake.config = "PSX;SS3E000000:400000;H7S1,CUECHD,Load CD;F1,EXE,Load Exe;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	std::vector<std::uint8_t> bios;
	auto card = MisterPsxBlankMemcard();
	card[5000] = 0x77;
	assert(driver.LoadPsxDisc(bios, DataDisc(&bios, kPsxDiscMagic, kPsxBiosBytes), card, 100).ok());
	std::vector<std::uint8_t> saved;
	// Main's "Save Memory Cards" is a status bit 13 pulse; the card follows.
	assert(driver.ReadBackup(&saved, 100).ok());
	assert(saved == card);
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Quiesce(context, 100).error.ok());
	const std::vector<std::uint16_t> pulse{1u << 13, 0};
	assert(std::search(fake.status_words.begin(), fake.status_words.end(), pulse.begin(), pulse.end()) !=
		fake.status_words.end());
	bool bios_sent = false, track_info_sent = false;
	for (const auto& words : fake.files) {
		if (words == std::vector<std::uint16_t>{0x55, 0xc0}) bios_sent = true;
		if (words == std::vector<std::uint16_t>{0x55, 251}) track_info_sent = true;
	}
	assert(bios_sent && track_info_sent);
	// Once held, the disc is gone and so is its card.
	assert(!driver.ReadBackup(&saved, 100).ok());
}

void TestOnlyThePsxCoreTakesAPsxDisc()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	std::vector<std::uint8_t> bios;
	assert(driver.LoadPsxDisc(bios, DataDisc(&bios, kPsxDiscMagic, kPsxBiosBytes), MisterPsxBlankMemcard(), 100).code ==
		mister::ErrorCode::unsupported_interface);
	assert(fake.files.empty());
}

void TestTheCoresPictureShapeIsRead()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	std::uint16_t arx = 0, ary = 0;
	std::uint8_t rotation = 3;
	IdentifyAndStart(driver, descriptor);
	assert(driver.PictureShape(&arx, &ary, &rotation).ok() && arx == 4 && ary == 3 && rotation == 0);
	fake.aspect = 0x13acu << 16 | 0x12d0u;
	assert(driver.PictureShape(&arx, &ary, &rotation).ok() && arx == 0x13ac && ary == 0x12d0 && rotation == 0);
	fake.aspect = 2u << 29 | 2219u << 16 | 2880u;
	assert(driver.PictureShape(&arx, &ary, &rotation).ok() && arx == 2219 && ary == 2880 && rotation == 2);
	// An image from before 1.8 has no such register.
	fake.version = 0x00010007;
	driver.BeginSession();
	IdentifyAndStart(driver, descriptor);
	assert(driver.PictureShape(&arx, &ary, &rotation).code == mister::ErrorCode::unsupported_interface);
}

// An arcade game's turn replaces the core's until the next game or session.
void TestAnArcadeGameTurnsThePicture()
{
	FakeShell fake;
	fake.config = "A.TAITO;;J1,Fire;jn,A;";
	fake.aspect = 1u << 29 | 896u << 16 | 1024u;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	const auto rotation = [&] {
		std::uint16_t arx = 0, ary = 0;
		std::uint8_t value = 9;
		assert(driver.PictureShape(&arx, &ary, &value).ok() && arx == 896 && ary == 1024);
		return value;
	};
	const auto launch = [&](std::uint8_t turn) {
		auto stream = ArcadeStream("Shot,-,Bomb", "X,A", {{0, {1, 2}}});
		PutLe32(&stream, 28, turn);
		assert(driver.LoadMedia(stream, 100).ok());
	};
	assert(rotation() == 1);
	assert((driver.GamepadActions() == PadActions{{"a", "fire"}}));
 for (const std::uint8_t turn : {1, 2, 3, 4}) {
		launch(turn);
		assert((driver.GamepadActions() == PadActions{{"x", "shot"}, {"a", "bomb"}}));
  assert(rotation() == turn - 1);
	}
	launch(0);
	assert(rotation() == 1);
	launch(4);
	driver.BeginSession();
	IdentifyAndStart(driver, descriptor);
	assert(rotation() == 1);
}

// Every reading of the clock is a millisecond later, so waits end.
class SteppingClock final : public Clock {
public:
	// A millisecond passes every calls_per_ms reads of the clock.
	std::uint64_t NowMs() const override { return now += ++calls % calls_per_ms == 0; }
	bool WallTime(std::time_t* seconds, std::tm* local) const override
	{
		if (!wall) return false;
		*seconds = wall;
		*local = {};
		local->tm_year = 126; local->tm_mon = 11; local->tm_mday = 21; local->tm_wday = 1;
		local->tm_hour = 23; local->tm_min = 45; local->tm_sec = 6;
		return true;
	}
	mutable std::atomic<std::uint64_t> now{1}, calls{0};
	std::uint64_t calls_per_ms = 1;
	std::time_t wall = 0;
};

void TestAnArcadeGameKeepsItsHighScores()
{
	for (const bool wide : {false, true}) {
		FakeShell fake;
		fake.wide = wide;
		fake.config = "A.PACMAN;;J1,Fire;";
		SteppingClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		CoreDriverContext context;
		context.descriptor = &descriptor;
		const auto start = [&] {
			assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
		};
		start();
		auto stream = ArcadeStream("", "", {{0, {1, 2}}});
		assert(!driver.KeepsSave(stream));
		PutLe32(&stream, 20, 4);
		PutLe32(&stream, 24, 5);
		assert(driver.KeepsSave(stream));

		// A first launch sends nothing, and an early Stop reads nothing: the
		// game's RAM test may still be running.
		std::vector<std::uint8_t> save, saved{9};
		assert(driver.LoadCartridge(stream, &save, ~0ull).ok());
		assert(fake.files.size() == 4 && fake.status_word == 0);
		fake.game_ram = {0xaa, 0xaa, 0xaa, 0xaa, 0xaa};
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved.empty() && fake.osd_commands == 0);
		clock.now += 10000;
		// A blank table is no score.
		fake.game_ram.assign(5, 0);
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved.empty() && fake.osd_commands == 2);
		const std::vector<std::uint8_t> scores{0, 0x20, 0x45, 0, 7};
		fake.game_ram = scores;
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == scores);
		assert(!fake.osd && !fake.uploading && fake.osd_commands == 4);
		// A later blank reply gives those, not what the launch had.
		fake.game_ram.assign(5, 0);
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == scores && fake.osd_commands == 6);

		// The next launch sends them back in reset, after the game's files.
		save = scores;
		fake.files.clear();
		fake.status_words.clear();
		fake.game_ram.clear();
		assert(driver.LoadCartridge(stream, &save, ~0ull).ok());
		const std::vector<std::uint16_t> sent = wide ? std::vector<std::uint16_t>{0x54, 0x2000, 0x45, 7}
			: std::vector<std::uint16_t>{0x54, 0, 0x20, 0x45, 0, 7};
		assert(fake.files.size() == 8 && (fake.files[4] == std::vector<std::uint16_t>{0x55, 4}) && fake.files[6] == sent);
		assert((fake.status_words == std::vector<std::uint16_t>{1, 0}));
		// A core with nothing to give keeps the old scores, even at once.
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == scores && fake.osd_commands == 8);

		// Without a place to keep them, or once held, there is nothing to read.
		assert(driver.LoadMedia(stream, ~0ull).ok());
		assert(!driver.ReadBackup(&saved, ~0ull).ok());
		assert(driver.LoadCartridge(stream, &save, ~0ull).ok());
		assert(driver.Quiesce(context, ~0ull).error.ok());
		assert(!driver.ReadBackup(&saved, ~0ull).ok());

		PutLe32(&stream, 24, (1u << 20) + 1);
		assert(!driver.KeepsSave(stream));
		PutLe32(&stream, 24, 5);
		// An older image cannot open the menu, so the core copies no scores.
		fake.version = 0x0001000b;
		driver.BeginSession();
		start();
		assert(!driver.KeepsSave(stream));
		assert(!shell.SetOsd(true, ~0ull).ok());
	}
}

constexpr const char* kNesConfig = "NES;SS3E000000:200000;FS,NESFDSNSF;H5D0R6,Load Backup RAM;H5D0R7,Save Backup RAM;";
constexpr const char* kSnesConfig = "SNES;UART31250,MIDI;FS1,SFCSMCBINBS ;D0RC,Load Backup RAM;D0RD,Save Backup RAM;";

void TestTheSaveEntryIsTheCoresOwnMenuTrigger()
{
	MisterSaveEntry entry;
	// NES hides the entry while Autosave is on, which does not disable it.
	assert(MisterSaveTrigger(kNesConfig, 1u << 5, &entry) && entry.status_bit == 7 && !entry.disabled && !entry.hidden);
	assert(MisterSaveTrigger(kNesConfig, 1u, &entry) && entry.disabled);
	assert(MisterSaveTrigger(kSnesConfig, 0, &entry) && entry.status_bit == 13 && !entry.disabled);
	assert(MisterSaveTrigger("GBA;;FS,GBA;D0R[13],Save Backup RAM;", 0, &entry) && entry.status_bit == 13);
	assert(MisterSaveTrigger("X;;d0R[42],Save Backup RAM;", 1, &entry) && entry.status_bit == 42 && !entry.disabled);
	assert(MisterSaveTrigger("X;;h1P2T[13],Save Backup RAM;", 0, &entry) && entry.hidden && !entry.disabled);
	assert(MisterSaveTrigger("X;;P1rA,Save Backup RAM;", 0, &entry) && entry.status_bit == 42);
	for (const char* config : {"X;;RC,Load Backup RAM;", "X;;O7,Save Backup RAM;", "X;;R[1x],Save Backup RAM;",
		"X;;R[200],Save Backup RAM;", "X;;R0,Save Backup RAM;", "X;;R,Save Backup RAM;", "X;;"})
		assert(!MisterSaveTrigger(config, 0, &entry));
}

void TestACartridgeSaveIsMountedInTheDownloadAndWrittenBack()
{
	for (const bool wide : {false, true}) {
		FakeShell fake;
		fake.wide = wide;
		fake.config = wide ? kSnesConfig : kNesConfig;
		fake.sd_core = true;
		fake.save_bit = wide ? 1u << 13 : 1u << 7;
		fake.ram.assign(8192, 0);
		SteppingClock clock;
		clock.wall = 1798000000;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
		std::vector<std::uint8_t> rom(1024, 0x11);
		std::memcpy(rom.data(), "NES\x1a\x01\x01\x12", 7);
		assert(driver.KeepsSave(rom));

		// A new game mounts a writable image. The NES core gets it blank over
		// the last game's battery RAM; the SNES core clears its own.
		if (!wide) fake.ram.assign(8192, 0x5a);
		std::vector<std::uint8_t> save, saved;
		assert(driver.LoadCartridge(rom, &save, ~0ull).ok());
		assert(driver.ReadBackup(&saved, ~0ull).ok());
		assert(saved == fake.ram && fake.mounted == 1 && fake.mounted_in_download && fake.mount_size == (wide ? 0u : 32768u));
		assert(saved == std::vector<std::uint8_t>(8192, wide ? 0 : 0xff));
		// Main's calendar and seconds went ahead of the game.
		assert((fake.times == std::vector<std::uint16_t>{0x22, 0x4506, 0x2123, 0x2612, 0x4001,
			0x24, std::uint16_t(1798000000), std::uint16_t(1798000000u >> 16)}));
		for (std::size_t i = 0; i < 4096; ++i) fake.ram[i] = std::uint8_t(i * 3 + 1);
		const auto played = fake.ram;
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == played);
		assert(driver.Quiesce(context, ~0ull).error.ok());
		assert(!driver.ReadBackup(&saved, ~0ull).ok());

		// The next launch gives the core that save before it may write one.
		fake.ram.assign(8192, 0);
		fake.files.clear();
		driver.BeginSession();
		assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
		save = played;
		assert(driver.LoadCartridge(rom, &save, ~0ull).ok());
		assert(driver.ReadBackup(&saved, ~0ull).ok());
		assert(fake.mount_size == 8192 && fake.ram == played && saved == played);

		// Without battery RAM in use the core greys its entry out: no write.
		fake.osd_mask = 1;
		fake.ram.assign(8192, 0x77);
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == played);
		// A core that offers the entry and writes nothing has not saved.
		fake.osd_mask = 0;
		fake.saves = false;
		assert(driver.ReadBackup(&saved, ~0ull).code == mister::ErrorCode::save_failed);
		assert(driver.Quiesce(context, ~0ull).error.ok());
	}
}

void TestACoreStuckReadingItsSaveCanStillBeStopped()
{
	for (const bool wide : {false, true}) {
		FakeShell fake;
		fake.wide = wide;
		fake.config = wide ? kSnesConfig : kNesConfig;
		fake.sd_core = true;
		fake.save_bit = wide ? 1u << 13 : 1u << 7;
		fake.ram.assign(8192, 0);
		fake.stuck = true;
		SteppingClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
		std::vector<std::uint8_t> rom(1024, 0x11), saved;
		std::memcpy(rom.data(), "NES\x1a\x01\x01\x12", 7);
		std::vector<std::uint8_t> last(8192);
		for (std::size_t i = 0; i < last.size(); ++i) last[i] = std::uint8_t(i * 5 + 3);
		auto save = last;
		assert(driver.LoadCartridge(rom, &save, ~0ull).ok());
		// The game never ran, so the last save is all there is, at every Stop.
		for (int stop = 0; stop < 2; ++stop)
			assert(driver.ReadBackup(&saved, clock.now + 20000000).ok() && saved == last && fake.reading >= 0);
		assert(driver.Quiesce(context, ~0ull).error.ok());

		// The next game's core is judged on its own load.
		fake.stuck = false;
		fake.reading = fake.sector = -1;
		fake.ram.assign(8192, 0);
		fake.files.clear();
		driver.BeginSession();
		assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
		assert(driver.LoadCartridge(rom, &save, ~0ull).ok());
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == last && fake.ram == last);
		for (std::size_t i = 0; i < 4096; ++i) fake.ram[i] = std::uint8_t(i * 7 + 1);
		const auto played = fake.ram;
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == played);
		// A core that ran the game has a save to lose: one that then reads
		// without an end still fails the save.
		fake.stuck = true;
		fake.reading = 0;
		assert(!driver.ReadBackup(&saved, clock.now + 100000).ok());
		assert(driver.Quiesce(context, ~0ull).error.ok());
	}
}

void TestADriveTakesTheTypesItsEntryLists()
{
	// CoCo 2, Spectrum and Apple II shapes: a file entry, then drives.
	const char* coco = "COCO2;;F1,CCCROM,Load;S0,DSK,Drive 0;S1,DSKJVC,Drive 1;";
	MisterMountEntry entry;
	assert(MisterMountFor(coco, 0, "dsk", &entry) && entry.slot == 0);
	assert(MisterMountFor(coco, 0, "JVC", &entry) && entry.slot == 1 && entry.extensions.size() == 2);
	assert(!MisterMountFor(coco, 0, "ccc", &entry) && !MisterMountFor(coco, 0, "", &entry));
	assert(MisterMountFor("X;;-;h1P1SC2,ST ,Floppy;S,VHD;", 1u << 1, "st", &entry) && entry.slot == 2);
	assert(!MisterMountFor("X;;-;h1P1SC2,ST ,Floppy;S,VHD;", 0, "st", &entry));
	assert(MisterMountFor("X;;S,VHD;", 0, "vhd", &entry) && entry.slot == 0);
	// A tape goes to the file entry that loads it, though a drive takes one too.
	const char* svi = "SVI328;;-;F1,BINROM,Cartridge;H1F2,CAS,Tape;S2,CAS,Tape save;-;H2S0,DSK,Disk A;F0,ROM;";
	MisterFileEntry file;
	assert(MisterFirstFileEntry(svi, 0, &file, "cas") && file.slot == 2);
	assert(MisterFirstFileEntry(svi, 0, &file, "ROM") && file.slot == 1 && file.extensions.size() == 2);
	assert(MisterFirstFileEntry(svi, 0, &file, "dsk") && file.slot == 1);
	assert(MisterFirstFileEntry(svi, 1u << 1, &file, "cas") && file.slot == 1);
	assert(MisterFirstFileEntry(svi, 0, &file) && file.slot == 1);
	// The options field is not a drive, nor is a slot the mount command cannot name.
	assert(!MisterMountFor("NES;SS3E000000:200000;FS,NES;", 0, "nes", &entry));
	assert(!MisterMountFor("X;;S7,DSK;", 0, "dsk", &entry));
}

void TestALaunchedDiskIsMountedOnItsDrive()
{
	for (const bool wide : {false, true}) {
		FakeShell fake;
		fake.wide = wide;
		fake.config = "Acorn;;F1,ROM;S0,VHD;S2,SSDDSD,Drive 0;";
		fake.sd_core = true;
		fake.drive = 2;
		// The worker has a second for four requests; each word reads the clock.
		SteppingClock clock;
		clock.calls_per_ms = 100;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		const CoreDescriptor descriptor = Descriptor();
		CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
		std::vector<std::uint8_t> disk(4096), saved;
		for (std::size_t i = 0; i < disk.size(); ++i) disk[i] = std::uint8_t(i * 7 + i / 512);
		const auto load = [&](const std::vector<std::uint8_t>& file, std::vector<std::uint8_t>* save) {
			fake.ram.assign(disk.size(), 0);
			fake.files.clear();
			assert(save ? driver.LoadCartridge(file, save, ~0ull).ok() : driver.LoadMedia(file, ~0ull).ok());
			assert(fake.files.empty() && fake.mount_size == disk.size());
		};
		const auto read = [&](const std::vector<std::uint8_t>& expected) {
			for (int i = 0; i < 2000 && fake.reading >= 0; ++i) std::this_thread::sleep_for(std::chrono::milliseconds(1));
			assert(fake.ram == expected);
		};
		// With nowhere to keep its writes the disk is read-only.
		driver.NameMedia("dsd");
		load(disk, nullptr);
		assert(fake.mounted == (0x80 | 1u << 2));
		read(disk);
		assert(!driver.ReadBackup(&saved, ~0ull).ok());

		// A library game keeps them as its save, which starts empty.
		assert(driver.KeepsSave(disk));
		std::vector<std::uint8_t> save;
		load(disk, &save);
		assert(fake.mounted == 1u << 2);
		read(disk);
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved.empty());
		auto played = disk;
		for (std::size_t i = 512; i < 1024; ++i) played[i] ^= 0xff;
		fake.ram = played;
		fake.writing = 0;
		for (int i = 0; i < 2000 && fake.writing >= 0; ++i) std::this_thread::sleep_for(std::chrono::milliseconds(1));
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == played);

		// The next launch mounts that save in place of the user's file, and
		// one that is not the disk's size is refused.
		save = played;
		load(disk, &save);
		read(played);
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == played);
		save.resize(512);
		assert(driver.LoadCartridge(disk, &save, ~0ull).code == mister::ErrorCode::invalid_request);
		// The disk that was in the drive is still there, with its save.
		read(played);
		assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == played);

		// Boot ROMs still go first; the disk is what follows them.
		std::vector<std::uint8_t> stream{'F', 'E', 'S', 'B', 'O', 'O', 'T', '1', 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0xaa, 0xbb};
		stream.insert(stream.end(), disk.begin(), disk.end());
		fake.ram.assign(disk.size(), 0);
		assert(driver.LoadMedia(stream, ~0ull).ok());
		assert(fake.files.size() == 4 && fake.mount_size == disk.size());
		read(disk);
		// Larger than a save may be: no writes kept.
		assert(!driver.KeepsSave(std::vector<std::uint8_t>((1u << 20) + 512)));
		// A file entry's own type is still sent.
		fake.files.clear();
		driver.NameMedia("rom");
		assert(driver.LoadMedia(disk, ~0ull).ok() && !fake.files.empty());
		assert(driver.Quiesce(context, ~0ull).error.ok());
	}
	// A type Main_MiSTer converts is refused, not mounted as it is.
	FakeShell fake;
	fake.config = "C64;;S0,D64G64,Drive 8;";
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	IdentifyAndStart(driver, descriptor);
	driver.NameMedia("d64");
	assert(driver.LoadMedia({1}, 100).code == mister::ErrorCode::unsupported_interface && fake.mounted == 0);
}

void TestADiskImageStaysItsSize()
{
	MisterDiskImage disk(1, std::vector<std::uint8_t>(700, 5), false);
	std::vector<std::uint8_t> block(512, 0);
	disk.ReadSd(1, 1, 512, &block);
	assert(block[187] == 5 && block[188] == 0);
	assert(disk.WriteSd(1, 1, 512, std::vector<std::uint8_t>(512, 9)).ok());
	assert(disk.WriteSd(1, 9, 512, std::vector<std::uint8_t>(512, 9)).ok());
	assert(disk.WriteSd(0, 0, 512, std::vector<std::uint8_t>(512, 9)).ok());
	assert(disk.image().size() == 700 && disk.image()[511] == 5 && disk.image()[699] == 9 && disk.writes() == 1);
	MisterDiskImage locked(0, {1, 2}, true);
	assert(locked.WriteSd(0, 0, 512, block).ok() && locked.image()[0] == 1 && locked.writes() == 0);
}

void TestOnlyAFileWithBatteryRamKeepsASave()
{
	FakeShell fake;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	std::vector<std::uint8_t> rom(1024, 0);
	std::memcpy(rom.data(), "NES\x1a", 4);
	assert(!driver.KeepsSave(rom));
	fake.config = kNesConfig;
	IdentifyAndStart(driver, descriptor);
	assert(!driver.KeepsSave(rom));
	rom[6] = 0x02;
	assert(driver.KeepsSave(rom));
	rom[6] = 0; rom[7] = 0x01;
	assert(driver.KeepsSave(rom));
	assert(!driver.KeepsSave({'N', 'E', 'S', 0x1a}));
	// A Famicom disk is its own save; an NSF has none.
	rom[7] = 0;
	driver.NameMedia("fds");
	assert(driver.KeepsSave(rom));
	driver.NameMedia("nsf");
	assert(!driver.KeepsSave(rom));
	driver.NameMedia("nes");
	assert(!driver.KeepsSave(rom));
	rom[6] = 0x02;
	// A file entry that opens no save, or a core that cannot write one back.
	for (const char* config : {"SNES;;F1,SFC;D0RD,Save Backup RAM;", "SNES;;FS1,SFC;"}) {
		fake.config = config;
		driver.BeginSession();
		IdentifyAndStart(driver, descriptor);
		assert(!driver.KeepsSave(rom));
	}
}

void TestANewGameGetsABlankSaveOfItsHardware()
{
	std::vector<std::uint8_t> nes(1024, 0);
	std::memcpy(nes.data(), "NES\x1a\x01\x01\x12", 7);
	assert(MisterBlankSaveBytes("NES", nes) == 32768 && MisterBlankSaveBytes("SNES", nes) == 0);
	// UNROM 512 (30) and GTROM (111) save into the program ROM.
	nes[6] = 0xe2; nes[7] = 0x10;
	assert(MisterBlankSaveBytes("NES", nes) == 0);
	nes[6] = 0xf2; nes[7] = 0x60;
	assert(MisterBlankSaveBytes("NES", nes) == 0);
	assert(MisterBlankSaveBytes("NES", std::vector<std::uint8_t>(1024, 0)) == 0);
	const auto gba = [](const std::string& text) {
		std::vector<std::uint8_t> game(1024, 0);
		std::copy(text.begin(), text.end(), game.begin() + 512);
		return MisterBlankSaveBytes("GBA", game);
	};
	assert(gba("") == 0 && gba("EEPROM_V122") == 8192 && gba("SRAM_V113") == 32768 && gba("SRAM_F_V100") == 32768);
	assert(gba("FLASH_V124") == 65536 && gba("FLASH512_V130") == 65536 && gba("FLASH1M_V102") == 131072);
	// Two kinds leave the choice to the core.
	assert(gba("EEPROM_V122 SRAM_V113") == 0);
}

void TestTheSaveImageGrowsToWhatTheCoreWrites()
{
	MisterSaveImage save({1, 2, 3});
	std::vector<std::uint8_t> block(512, 0);
	save.ReadSd(0, 0, 512, &block);
	assert(block[2] == 3 && block[3] == 0xff && block[511] == 0xff && save.read_bytes() == 512);
	std::fill(block.begin(), block.end(), 9);
	assert(save.WriteSd(0, 2, 512, block).ok());
	assert(save.image().size() == 1536 && save.image()[1023] == 0xff && save.image()[1024] == 9 && save.writes() == 1);
	// Another slot has nothing mounted: zeros, and its writes go nowhere.
	std::fill(block.begin(), block.end(), 0);
	save.ReadSd(1, 0, 512, &block);
	assert(block[0] == 0 && save.read_bytes() == 512);
	assert(save.WriteSd(1, 0, 512, block).ok() && save.writes() == 1);
	assert(save.WriteSd(0, 2048, 512, block).code == mister::ErrorCode::save_failed);
}

void TestTheCoresMenuSettingsAreReadAndSet()
{
	const char* config = "NES;SS3E000000:200000;FS,NESFDSNSF;-;O[72:70],System Type,Auto,NTSC,PAL,Dendy,Vs.;"
		"oI,Autosave,On,Off;P1,Audio & Video;P1-;P1oFH,Palette,Kitrinx,Smooth,Wavebeam;H1P1OP,Extra Sprites,Off,On;"
		"h1P1OP,More Sprites,No,Yes;D2OUV,Audio Enable,Both,Internal,Cart Expansion,None,Extra;O0,Reset,Off,On;"
		"O[200],Bad,Off,On;OA,One,Only;P2oJK,SNAC,Off,Controllers;R0,Reset;V,v1";
	const auto options = MisterOptions(config, 0, true);
	assert(options.size() == 4);
	assert(options[0].low == 70 && options[0].width == 3 && options[0].label == "System Type" &&
		options[0].page.empty() && options[0].values.size() == 5 && options[0].values[4] == "Vs.");
	// o names the upper 32 bits, on the page its P entry titled.
	assert(options[1].low == 47 && options[1].width == 3 && options[1].page == "Audio & Video");
	// Of two entries on one bit, the one the core shows.
	assert(options[2].low == 25 && options[2].label == "Extra Sprites");
	assert(MisterOptions(config, 2, true)[2].label != "Extra Sprites");
	// No more values than the bits can hold, and greyed when the core says so.
	assert(options[3].low == 30 && options[3].values.size() == 4 && !options[3].disabled);
	assert(MisterOptions(config, 4, true)[3].disabled);
	// The Neo Geo's loader sets its system; another core's is the user's choice.
	assert(MisterOptions("NEOGEO;;O1,System Type,Console(AES),Arcade(MVS);OM,BIOS,UniBIOS,Original;O3,Video Mode,NTSC,PAL;", 0, true).size() == 1);
	// An image that reports the picture's shape follows the setting, without the
	// shapes only a MiSTer.ini names.
	const char* shape = "SNES;;P1o01,Aspect Ratio,Original,Full Screen,[ARC1],[ARC2];";
	assert(MisterOptions(shape, 0, true).at(0).values == (std::vector<std::string>{"Original", "Full Screen"}));
	assert(MisterOptions(shape, 0, false).empty());

	FakeShell fake;
	fake.config = config;
	SteppingClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	std::vector<CoreOption> states;
	assert(!driver.Options(&states, ~0ull).ok() && !driver.SetOption(70, 1, ~0ull).ok());
	assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
	assert(driver.Options(&states, ~0ull).ok() && states.size() == 4 && states[0].value == 0);
	assert(states[1].id == 47 && states[1].page == "Audio & Video" && states[1].label == "Palette" && states[1].values.size() == 3);
	assert(driver.SetOption(70, 4, ~0ull).ok() && driver.SetOption(47, 2, ~0ull).ok());
	assert(fake.status[4] == (4u << 6) && fake.status[3] == 1 && fake.status[0] == 0);
	assert(driver.Options(&states, ~0ull).ok() && states[0].value == 4 && states[1].value == 2);
	assert(driver.SetOption(70, 1, ~0ull).ok() && fake.status[4] == (1u << 6) && fake.status[3] == 1);
	// A value or setting the menu does not offer changes nothing.
	assert(!driver.SetOption(70, 5, ~0ull).ok() && !driver.SetOption(71, 1, ~0ull).ok() && !driver.SetOption(0, 1, ~0ull).ok());
	assert(fake.status[4] == (1u << 6));
	// Nor does one the core greys out, until it is offered again.
	const auto greyed = fake.status[1];
	fake.osd_mask = 4;
	assert(driver.Options(&states, ~0ull).ok() && states[3].disabled && !driver.SetOption(30, 1, ~0ull).ok());
	assert(fake.status[1] == greyed);
	fake.osd_mask = 0;
	assert(driver.SetOption(30, 1, ~0ull).ok() && fake.status[1] == (greyed | 1u << 14));
	// A game keeps its region: that setting retunes the memory clock under it.
	assert(driver.Options(&states, ~0ull).ok() && !states[0].next_launch);
	assert(driver.LoadMedia({1, 2, 3}, ~0ull).ok());
	const auto running = fake.status[4];
	assert(driver.SetOption(70, 2, ~0ull).ok() && fake.status[4] == running);
	assert(driver.Options(&states, ~0ull).ok() && states[0].value == 2 && states[0].next_launch && !states[1].next_launch);
	// Another choice still reaches the core, without the one that waits.
	assert(driver.SetOption(47, 1, ~0ull).ok() && fake.status[2] == (1u << 15) && fake.status[4] == running);
	// The next session starts from the core's defaults.
	driver.BeginSession();
	assert(driver.Identify(context, ~0ull).error.ok());
	assert(driver.Options(&states, ~0ull).ok() && states[0].value == 0 && !states[0].next_launch && fake.status[4] == 0);
	// The driver offers the aspect ratio by the image's version.
	fake.config = "GBA;;O[33:32],Aspect ratio,Original,Full Screen,[ARC1],[ARC2];";
	for (const std::uint32_t minor : {7u, 8u}) {
		fake.version = 0x00010000u | minor;
		driver.BeginSession();
		assert(driver.Identify(context, ~0ull).error.ok());
		assert(driver.Options(&states, ~0ull).ok() && states.size() == (minor == 8 ? 1u : 0u));
		assert(driver.SetOption(32, 1, ~0ull).ok() == (minor == 8) && fake.status[2] == (minor == 8 ? 1u : 0u));
		assert(!driver.SetOption(32, 2, ~0ull).ok());
	}
	for (const char* retunes : {"NES;;OAB,System Type,Auto,NTSC,PAL;", "SNES;;OEF,Video Region,Auto,NTSC,PAL;", "NEOGEO;;O3,Video Mode,NTSC,PAL;",
		"MegaDrive;;O[7:6],Region,JP,US,EU;", "MegaDrive;;O[9:8],Auto Region,Header,File Ext,Disabled;",
		"MegaDrive;;O[28:27],Priority,US>EU>JP,EU>US>JP,US>JP>EU,JP>US>EU;"})
		assert(MisterOptions(retunes, 0, true).at(0).retunes);
	// The PSX retunes only its video clock.
	assert(!MisterOptions("PSX;;O[40:39],System Type,Auto,NTSC-U,NTSC-J,PAL;", 0, true).at(0).retunes);
}

void TestAnN64GameThatSavedNothingStillStops()
{
	// The core writes its save only once the game has changed it. A game
	// stopped before that keeps the save it was given, and the stop succeeds.
	FakeShell fake;
	fake.wide = true;
	fake.config = kN64Config;
	fake.sd_core = true;
	fake.saves = false;
	fake.ram.assign(512, 0);
	SteppingClock clock;
	De25MisterShellSpi shell(fake, clock);
	De25MisterShellCoreDriver driver(shell);
	const CoreDescriptor descriptor = Descriptor();
	CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Identify(context, ~0ull).error.ok() && driver.Start(context, ~0ull).error.ok());
	std::vector<std::uint8_t> save, saved;
	assert(driver.LoadCartridge(N64Rom("NSME"), &save, ~0ull).ok());
	assert(save.size() == 512 && fake.mounted == 1 && fake.mount_size == 512);
	assert(driver.ReadBackup(&saved, ~0ull).ok() && saved == save);
	assert(driver.Quiesce(context, ~0ull).error.ok());
}

void TestStereoAudioCaptureFifoFromShellOneTen()
{
	// An older shell must never have these offsets touched: they fault before
	// 1.10.
	for (const std::uint16_t minor : {std::uint16_t(7), std::uint16_t(8), std::uint16_t(9)}) {
		FakeShell fake;
		fake.version = 0x00010000u | minor;
		fake.audio_fifo = {0x12345678u};
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		CoreDescriptor d = Descriptor();
		d.abi.minor = minor;
		CoreDriverContext ctx;
		ctx.descriptor = &d;
		driver.BeginSession();
		assert(driver.Identify(ctx, 1000).error.ok());
		assert(driver.Start(ctx, 1000).error.ok());
		fake.reads.clear();
		std::int16_t buf[8]{};
		std::size_t got = 99;
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, true) == Hardware::AudioCaptureFifoRead::unavailable);
		assert(got == 0 && fake.audio_clears == 0);
		assert(std::find(fake.reads.begin(), fake.reads.end(), FesMisterShellAudioCapCsrOffset) == fake.reads.end());
		assert(std::find(fake.reads.begin(), fake.reads.end(), FesMisterShellAudioCapPopOffset) == fake.reads.end());
	}
	// 1.10 shell gates capture on active Start()..Quiesce() and preserves distinct stereo L/R.
	{
		FakeShell fake;
		fake.version = FesMisterShellVersion;
		fake.audio_fifo = {0x12345678u, 0x80017fffu};
		FixedClock clock;
		De25MisterShellSpi shell(fake, clock);
		De25MisterShellCoreDriver driver(shell);
		CoreDescriptor d = Descriptor();
		d.abi.minor = 10;
		CoreDriverContext ctx;
		ctx.descriptor = &d;
		std::int16_t buf[8]{};
		std::size_t got = 0;
		driver.BeginSession();
		assert(driver.Identify(ctx, 1000).error.ok());
		// Before Start(): unavailable.
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::unavailable);
		assert(driver.Start(ctx, 1000).error.ok());
		// Active stereo drain.
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::ok);
		assert(got == 2);
		assert(buf[0] == 0x1234 && buf[1] == 0x5678);
		assert(buf[2] == static_cast<std::int16_t>(0x8001) && buf[3] == 0x7fff);
		// clear_first clears FIFO before draining.
		fake.audio_fifo = {0x11112222u};
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, true) == Hardware::AudioCaptureFifoRead::ok);
		assert(got == 0 && fake.audio_clears == 1);
		// A filled FIFO gives the frames it kept, then restarts.
		fake.audio_fifo = {0x00010002u, 0x00030004u, 0x00050006u};
		fake.audio_overflow = true;
		assert(driver.ReadAudioCaptureFifo(buf, 2, &got, false) == Hardware::AudioCaptureFifoRead::ok);
		assert(got == 2 && fake.audio_clears == 1);
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::overflowed);
		assert(got == 1 && buf[0] == 5 && buf[1] == 6 && fake.audio_clears == 2);
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::ok && got == 0);
		// A command to the core, however long, does not keep the reader out.
		bool read_during = false;
		fake.during_read = [&] {
			std::thread([&] {
				fake.audio_fifo = {0x00070008u};
				read_during = driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::ok && got == 1;
			}).join();
		};
		assert(driver.SetButtons(ctx, 1, 1000).error.ok());
		assert(read_during);
		// Magic mismatch fails cleanly.
		fake.audio_cap_magic = 0xdead;
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::unavailable);
		fake.audio_cap_magic = FesMisterShellAudioCapMagic;
		// After Quiesce(): unavailable.
		assert(driver.Quiesce(ctx, 1000).error.ok());
		assert(driver.ReadAudioCaptureFifo(buf, 4, &got, false) == Hardware::AudioCaptureFifoRead::unavailable);
	}
}

int main()
{
	TestTheCoresPictureShapeIsRead();
	TestAnArcadeGameTurnsThePicture();
	TestAnArcadeGameKeepsItsHighScores();
	TestStereoAudioCaptureFifoFromShellOneTen();
	TestTheCoresMenuSettingsAreReadAndSet();
	TestTheSaveEntryIsTheCoresOwnMenuTrigger();
	TestACartridgeSaveIsMountedInTheDownloadAndWrittenBack();
	TestACoreStuckReadingItsSaveCanStillBeStopped();
	TestOnlyAFileWithBatteryRamKeepsASave();
	TestADriveTakesTheTypesItsEntryLists();
	TestALaunchedDiskIsMountedOnItsDrive();
	TestADiskImageStaysItsSize();
	TestANewGameGetsABlankSaveOfItsHardware();
	TestTheSaveImageGrowsToWhatTheCoreWrites();
	TestIdentifyReadsTheConfigurationStringAndHoldsReset();
	TestThePadReachesTheCoresJoystickThroughItsJnLine();
	TestTheN64StickIsStretchedOntoItsOctagon();
	TestAPadWithSticksReachesACoreThatDeclaresThem();
	TestAKeyIsItsPs2Bytes();
	TestKeysReachTheCoreAsPs2Events();
	TestAnotherImageIsRefusedBeforeAnyWrite();
	TestTheImageOffersTheDeclaredMinor();
	TestAMissingMagicTimesOut();
	TestAStalledWaitNamesWhatItWaitedFor();
	TestConfigurationStringStopsAtItsFirstZero();
	TestTheConsoleReturnsTheCoresFinishedLines();
	TestOverflowCutsTheBufferedFragment();
	TestOverflowIsNotAnEmptyOrUnrelatedLine();
	TestAnOlderImageHasNoConsole();
	TestDisplayChannelExchangesOneCommandAtATime();
	TestAnAmbiguousDisplayCommandPoisonsUntilTheShellIsIdle();
	TestTheFirstFileEntryIsWhereMainSendsAFile();
	TestAFileGoesToTheFirstEntryAsMainSendsIt();
	TestFileDataBurstsFromShellOneSix();
	TestSectorDataBurstsFromShellOneEleven();
	TestAWideCoreTakesWordsLowByteFirst();
	TestACoreWithoutAFileEntryRefusesMedia();
	TestTheSnesImageIsMainsBlockThenTheRomMirroredToAPowerOfTwo();
	TestTheSnesBlockNamesTheMapAndChip();
	TestTheSnesCoreLoadsMainsImage();
	TestAnN64RomIsPutInCartridgeOrder();
	TestAnN64GamesSettingsComeFromTheDatabaseThenTheRom();
	TestANewN64SaveHasFormattedPaks();
	TestTheN64CoreGetsItsGamesSettingsBeforeTheRom();
	TestTheBootPlanReadsTheUsersBootRoms();
	TestABootRomGoesBeforeTheFile();
	TestTheNeoGeoPlanIsMainsOrderWithItsQuirks();
	TestANeoGeoContainerIsCheckedBeforeAnyDownload();
	TestTheNeoGeoReordersAreMains();
	TestABoundN64StreamPastTheSnapshotIsReadWhole();
	TestAnN64GameThatSavedNothingStillStops();
	TestABoundNeoGeoContainerIsReadWholeAndChecked();
	TestTheNeoGeoCoreLoadsInResetAndRuns();
	TestATwoChipImageGivesTheNeoGeoCore128MB();
	TestAnArcadeCoreLoadsItsMraInResetAndRuns();
	TestCps15SettingsAndTwoButtons();
	TestAnArcadePauseNamesTheButtonThatEndsIt();
	TestCps2ByteBurstsAndSixButtons();
	TestAnArcadeStreamIsCheckedBeforeAnyDownload();
	TestMegaCdDriveOverShell();
	TestMegaCdMountAndSave();
	TestMegaCd32XBoot();
	TestMegaCd32XCartridge();
	TestMegaCdRequiresWideMegaCdCore();
	TestPceDisc();
	TestThePsxCoreMountsItsDiscAndSavesItsCard();
	TestOnlyThePsxCoreTakesAPsxDisc();
	puts("de25_mister_shell_test: PASS");
	return 0;
}
