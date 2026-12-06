// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

// The host's side of fes.keyboard.events against a model of the core's: a
// keyboard that accepts an event while it scans, queues the ones with bytes,
// delivers them when the guest reads and drops them when the guest clears.
#include "native/keyboard_events.hpp"

#undef NDEBUG
#include <cassert>
#include <cstdint>
#include <deque>
#include <vector>

namespace {

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

struct Sent {
	std::uint8_t code;
	bool press;
	bool operator==(const Sent& other) const { return code == other.code && press == other.press; }
};

struct Core {
	bool scanning = true;
	bool fail = false;
	unsigned delivered = 0, dropped = 0, polls = 0;
	std::uint16_t extra = 0;  // bits a broken core adds to its status
	std::deque<Sent> queue;
	std::vector<Sent> offered, accepted, guest;

	std::uint16_t Counts() const
	{
		return static_cast<std::uint16_t>((delivered % 64) | (dropped % 64) << FesComputerKeyboardStatusDroppedShift);
	}
	// Usage 0x74 has no code; Pause (0x48) has no break.
	static bool Bytes(const Sent& event) { return event.code != 0x74 && !(event.code == 0x48 && !event.press); }
	Error Exchange(std::uint8_t opcode, std::uint8_t index, std::uint16_t argument, std::uint16_t* response)
	{
		if (fail) return {ErrorCode::io_failed, "no acknowledgement", "input"};
		*response = Counts() | extra;
		if (opcode == FesComputerOpcodeKeyboardStatus) {
			assert(index == 0 && argument == 0);
			++polls;
			return {};
		}
		assert(opcode == FesComputerOpcodeKeyboardEvent && argument <= 1);
		const Sent event{index, argument == FesComputerKeyboardEventPress};
		offered.push_back(event);
		if (!scanning) return {};
		accepted.push_back(event);
		*response |= FesComputerKeyboardStatusAcceptedMask;
		if (Bytes(event)) {
			*response |= FesComputerKeyboardStatusQueuedMask;
			queue.push_back(event);
		}
		return {};
	}
	void Read(unsigned count = 1)
	{
		for (; count != 0 && !queue.empty(); --count) {
			guest.push_back(queue.front());
			queue.pop_front();
			++delivered;
		}
	}
	void Clear()
	{
		dropped += static_cast<unsigned>(queue.size());
		queue.clear();
	}
};

KeyboardHidRows Rows(std::initializer_list<unsigned> usages)
{
	KeyboardHidRows rows{};
	for (unsigned usage : usages) {
		if (usage >= 0xe0) rows[8] |= static_cast<std::uint16_t>(1u << (usage - 0xe0));
		else rows[usage / 16] |= static_cast<std::uint16_t>(1u << (usage % 16));
	}
	return rows;
}

struct Fixture {
	Core core;
	KeyboardEvents keys;
	Error Service()
	{
		return keys.Service([this](std::uint8_t opcode, std::uint8_t index, std::uint16_t argument,
			std::uint16_t* response) { return core.Exchange(opcode, index, argument, response); });
	}
	Error Set(std::initializer_list<unsigned> usages)
	{
		keys.SetDesired(Rows(usages));
		return Service();
	}
};

constexpr std::uint8_t kA = 0x04, kB = 0x05, kLeftShift = 0xe1, kRightShift = 0xe5, kPause = 0x48;

void TestDifferenceOrderAndSettling()
{
	Fixture f;
	assert(!f.keys.pending());
	assert(f.Service().ok() && f.core.offered.empty() && f.core.polls == 0);
	// Modifiers are pressed before other keys, each group in code order.
	assert(f.Set({kB, kA, kLeftShift}).ok());
	assert((f.core.accepted == std::vector<Sent>{{kLeftShift, true}, {kA, true}, {kB, true}}));
	assert(f.keys.pending() && f.core.polls == 1);
	f.core.Read(2);
	assert(f.Service().ok() && f.keys.pending());
	f.core.Read();
	assert(f.Service().ok() && !f.keys.pending());
	// Nothing to send and nothing queued: no exchange at all.
	const unsigned polls = f.core.polls;
	assert(f.Service().ok() && f.core.polls == polls && f.core.offered.size() == 3);
	// Releases first, other keys' before modifiers', then presses.
	f.core.accepted.clear();
	assert(f.Set({kB, kRightShift}).ok());
	assert((f.core.accepted == std::vector<Sent>{{kA, false}, {kLeftShift, false}, {kRightShift, true}}));
}

void TestRefusedEventsWait()
{
	Fixture f;
	assert(f.Set({kA}).ok());
	f.core.Read();
	assert(f.Service().ok() && !f.keys.pending());
	f.core.scanning = false;
	// A release of a key the core accepted is offered until it is taken.
	assert(f.Set({}).ok() && f.keys.pending() && f.core.accepted.size() == 1);
	assert(f.Service().ok() && f.core.offered.size() == 3);
	// A press and release wholly inside the refusal are never accepted.
	assert(f.Set({kB}).ok() && f.Set({}).ok());
	// A key still down when the core accepts again is pressed then.
	f.keys.SetDesired(Rows({kLeftShift}));
	f.core.scanning = true;
	assert(f.Service().ok());
	assert((f.core.accepted == std::vector<Sent>{{kA, true}, {kA, false}, {kLeftShift, true}}));
}

void TestDroppedEventsAreSentAgain()
{
	Fixture f;
	assert(f.Set({kA}).ok());
	f.core.Read();                      // A's make reached the guest
	assert(f.Set({kA, kB}).ok());
	assert(f.Set({kA, kB, kPause}).ok());
	f.core.Clear();                     // B's and Pause's makes did not
	f.core.accepted.clear();
	assert(f.Service().ok());           // reads the drop: both are undone
	assert(f.core.accepted.empty() && f.keys.pending());
	assert(f.Service().ok());
	assert((f.core.accepted == std::vector<Sent>{{kB, true}, {kPause, true}}));
	f.core.Read(2);
	assert(f.Service().ok() && !f.keys.pending());
	assert((f.core.guest == std::vector<Sent>{{kA, true}, {kB, true}, {kPause, true}}));

	// A tap wholly dropped is not sent again.
	assert(f.Set({kA, kPause}).ok());   // B released, queued
	assert(f.Set({kA, kB, kPause}).ok());
	assert(f.Set({kA, kPause}).ok());
	f.core.Clear();
	f.core.accepted.clear();
	assert(f.Service().ok() && f.Service().ok());
	// The first release was dropped too, so B is still down for the guest.
	assert((f.core.accepted == std::vector<Sent>{{kB, false}}));
	f.core.Read();
	assert(f.Service().ok() && !f.keys.pending());
}

void TestEventsWithNoBytesAreNotQueued()
{
	Fixture f;
	assert(f.Set({0x74}).ok() && !f.keys.pending() && f.core.polls == 0);
	assert(f.Set({kPause}).ok() && f.keys.pending());
	f.core.Read();
	assert(f.Set({}).ok() && !f.keys.pending());
	assert((f.core.accepted == std::vector<Sent>{{0x74, true}, {0x74, false}, {kPause, true}, {kPause, false}}));
}

void TestCountsWrapAndResetOnHold()
{
	Fixture f;
	for (unsigned n = 0; n < 100; ++n) {
		assert(f.Set((n & 1) ? std::initializer_list<unsigned>{} : std::initializer_list<unsigned>{kA}).ok());
		f.core.Read();
		assert(f.Service().ok() && !f.keys.pending());
	}
	assert(f.core.delivered == 100);
	// Hold: the core's counts return to zero and nothing is down.
	assert(f.Set({kA}).ok());
	f.keys.Reset();
	f.core = Core{};
	assert(!f.keys.pending() && f.Service().ok() && f.core.offered.empty());
	assert(f.Set({kA}).ok() && f.core.accepted.size() == 1);
}

void TestInvalidStatusFails()
{
	{
		Fixture f;
		f.core.extra = 0x0080;          // a reserved bit
		assert(f.Set({kA}).code == ErrorCode::io_failed);
	}
	{
		Fixture f;
		assert(f.Set({kA}).ok());
		f.core.delivered = 2;           // more than were queued
		assert(f.Service().code == ErrorCode::io_failed);
	}
	{
		Fixture f;
		f.core.scanning = false;
		f.core.extra = FesComputerKeyboardStatusQueuedMask;  // queued but not accepted
		assert(f.Set({kA}).code == ErrorCode::io_failed);
	}
	{
		Fixture f;
		f.core.fail = true;
		assert(f.Set({kA}).code == ErrorCode::io_failed);
	}
}

}  // namespace

int main()
{
	TestDifferenceOrderAndSettling();
	TestRefusedEventsWait();
	TestDroppedEventsAreSentAgain();
	TestEventsWithNoBytesAreNotQueued();
	TestCountsWrapAndResetOnHold();
	TestInvalidStatusFails();
	return 0;
}
