// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_mister_shell.hpp"

#include <assert.h>
#include <stdio.h>

#include <cstdint>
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
			// The first reads after a write still show the last word.
			if (stale) { --stale; *value = gpi_before; } else *value = gpi;
			break;
		case FesMisterShellStatusOffset:
			*value = (busy ? (--busy, FesMisterShellStatusGpoBusy) : 0) | (video_ready ? FesMisterShellStatusVideoReady : 0);
			break;
		case FesMisterShellFaultOffset: *value = fault; break;
		case FesMisterShellUartOffset:
			// Reading with VALID set takes the byte and clears OVERFLOW.
			*value = uart.empty() ? 0 : FesMisterShellUartValid | std::uint8_t(uart[0]);
			if (uart_overflow) *value |= FesMisterShellUartOverflow;
			if (!uart.empty()) { uart.erase(0, 1); uart_overflow = false; }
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
		if (offset == FesMisterShellControlOffset) { run = value & 1; return {}; }
		if (offset == FesMisterShellFaultOffset) { fault &= ~value; return {}; }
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
	void Step(std::uint32_t old, std::uint32_t now)
	{
		if (!(now & FesMisterShellGpCoreIdStrobeMask)) { gpi = FesMisterShellCoreMagic; return; }
		const bool io = now & FesMisterShellGpUserSelectMask;
		const bool strobe = now & FesMisterShellGpStrobeMask;
		if (!io) { count = -1; gpi = 0; return; }
		std::uint16_t dout = gpi & 0xffffu;
		if (strobe && !(old & FesMisterShellGpStrobeMask)) {
			const std::uint16_t word = now & 0xffffu;
			if (++count == 0) { command = word; dout = 0; }
			else if (command == 0x14) dout = count <= int(config.size()) ? std::uint8_t(config[count - 1]) : 0;
			else dout = 0;
			if (command == 0x1e && count == 1) status_word = word;
			if (command == 0x02 && count == 1) joystick = word;
			if (command == 0x02 && count == 2) joystick_high = word;
		}
		gpi = (strobe ? FesMisterShellGpAckMask : 0) | dout;
	}
	std::uint32_t id = FesMisterShellIdentity, gpo = 0x80000000u, gpi = 0, gpi_before = 0;
	std::uint32_t run = 0, fault = 0;
	int busy = 0, stale = 0, count = -1;
	std::uint16_t command = 0, status_word = 0xffff, joystick = 0xffff, joystick_high = 0xffff;
	bool dropped = false, video_ready = true;
	std::vector<std::uint32_t> displays;
	int display_busy = 0, display_latency = 2;
	bool reply_toggle = false, display_hang = false;
	std::uint32_t reply = 0, extra_reply_bits = 0, version = FesMisterShellVersion;
	std::string config = "Template;;O1,Aspect ratio,4:3,16:9;";
	std::string uart;
	bool uart_overflow = false;
	std::vector<std::uint32_t> reads;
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
	assert(driver.NeutralizeButtons(context, 100).error.ok());
	assert(fake.joystick == 0 && fake.joystick_high == 0);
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

int main()
{
	TestIdentifyReadsTheConfigurationStringAndHoldsReset();
	TestThePadReachesTheCoresJoystickThroughItsJnLine();
	TestAnotherImageIsRefusedBeforeAnyWrite();
	TestTheImageOffersTheDeclaredMinor();
	TestAMissingMagicTimesOut();
	TestConfigurationStringStopsAtItsFirstZero();
	TestTheConsoleReturnsTheCoresFinishedLines();
	TestOverflowCutsTheBufferedFragment();
	TestOverflowIsNotAnEmptyOrUnrelatedLine();
	TestAnOlderImageHasNoConsole();
	TestDisplayChannelExchangesOneCommandAtATime();
	TestAnAmbiguousDisplayCommandPoisonsUntilTheShellIsIdle();
	puts("de25_mister_shell_test: PASS");
	return 0;
}
