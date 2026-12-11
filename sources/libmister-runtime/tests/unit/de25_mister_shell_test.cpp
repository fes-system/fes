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
		case FesMisterShellVersionOffset: *value = FesMisterShellVersion; break;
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
		default: return {mister::ErrorCode::io_failed, "unexpected read"};
		}
		return {};
	}
	mister::Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		if (offset == FesMisterShellControlOffset) { run = value & 1; return {}; }
		if (offset == FesMisterShellFaultOffset) { fault &= ~value; return {}; }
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
		}
		gpi = (strobe ? FesMisterShellGpAckMask : 0) | dout;
	}
	std::uint32_t id = FesMisterShellIdentity, gpo = 0x80000000u, gpi = 0, gpi_before = 0;
	std::uint32_t run = 0, fault = 0;
	int busy = 0, stale = 0, count = -1;
	std::uint16_t command = 0, status_word = 0xffff, joystick = 0xffff;
	bool dropped = false, video_ready = true;
	std::string config = "Template;;O1,Aspect ratio,4:3,16:9;";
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

	assert(driver.SetButtons(context, 0x0011, 100).error.ok());
	assert(fake.joystick == 0x0011);
	const CoreDriverResult started = driver.Start(context, 100);
	assert(started.error.ok() && started.execution_may_have_run);
	assert(fake.run == 1 && fake.status_word == 0);
	assert(driver.WaitVideoReady(100).ok());
	assert(driver.Quiesce(context, 100).error.ok());
	assert(fake.run == 0);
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

void TestAMissingMagicTimesOut()
{
	FakeShell fake;
	fake.gpi = 0;
	FixedClock clock;
	De25MisterShellSpi shell(fake, clock);
	assert(shell.Identify(100).ok());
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

} // namespace

int main()
{
	TestIdentifyReadsTheConfigurationStringAndHoldsReset();
	TestAnotherImageIsRefusedBeforeAnyWrite();
	TestAMissingMagicTimesOut();
	TestConfigurationStringStopsAtItsFirstZero();
	puts("de25_mister_shell_test: PASS");
	return 0;
}
