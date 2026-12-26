// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/generated/fes_computer.hpp"

#include <bitset>
#include <cstdint>
#include <deque>
#include <functional>

namespace mister {
namespace native {

struct KeyboardEvent {
	std::uint8_t code;
	bool press;
};

// fes.keyboard.hid's rows as the usages that are down.
inline std::bitset<256> KeyboardUsages(const KeyboardHidRows& rows)
{
	using namespace generated;
	std::bitset<256> usages;
	for (unsigned row = 0; row < FesComputerKeyboardUsageRows; ++row)
		for (unsigned bit = 0; bit < 16; ++bit)
			if (rows[row] >> bit & 1u) usages.set(row * 16 + bit);
	for (unsigned bit = 0; bit < 8; ++bit)
		if (rows[FesComputerKeyboardModifierRow] >> bit & 1u)
			usages.set(FesComputerKeyboardModifierFirstUsage + bit);
	return usages;
}

// The next event that takes reported to desired: other keys' releases,
// modifiers' releases, modifiers' presses, other keys' presses, each in code
// order.
inline bool NextKeyboardEvent(const std::bitset<256>& desired, const std::bitset<256>& reported, KeyboardEvent* event)
{
	if (desired == reported) return false;
	const auto modifier = [](unsigned code) {
		return code >= generated::FesComputerKeyboardModifierFirstUsage &&
			code < generated::FesComputerKeyboardModifierFirstUsage + 8u;
	};
	for (unsigned pass = 0; pass < 4; ++pass) {
		const bool press = pass >= 2;
		for (unsigned code = 0; code < 256; ++code) {
			if (modifier(code) != (pass == 1 || pass == 2)) continue;
			if (desired[code] == press && reported[code] != press) {
				*event = {static_cast<std::uint8_t>(code), press};
				return true;
			}
		}
	}
	return false;
}

// The host's side of fes.keyboard.events (mister-packages docs/computer-io.md,
// "Key events"): the keys that are down, the keys the core has accepted as
// down, and the queued events it has not yet counted delivered or dropped.
// The caller serializes its use, as it does the mailbox's.
class KeyboardEvents {
public:
	// One mailbox request; a rejection by the core is an error.
	using Exchange = std::function<Error(std::uint8_t opcode, std::uint8_t index,
		std::uint16_t argument, std::uint16_t* response)>;

	// Execution Hold or a new session: no key is down anywhere, nothing is
	// queued, and the core's counts are zero.
	void Reset()
	{
		desired_.reset();
		reported_.reset();
		unsettled_.clear();
		delivered_ = dropped_ = 0;
	}
	// fes.keyboard.hid's rows as the keys that are down.
	void SetDesired(const KeyboardHidRows& rows) { desired_ = KeyboardUsages(rows); }
	// A later Service is needed: the core refused part of the difference, or
	// queued events are neither delivered nor dropped yet.
	bool pending() const { return desired_ != reported_ || !unsettled_.empty(); }
	// Sends the difference until the core refuses an event, then reads the
	// counts if events are still queued.
	Error Service(const Exchange& exchange,
		std::uint8_t event_opcode = generated::FesComputerOpcodeKeyboardEvent,
		std::uint8_t status_opcode = generated::FesComputerOpcodeKeyboardStatus)
	{
		using namespace generated;
		KeyboardEvent event{};
		// A bound on one call: a difference the core keeps dropping is
		// taken up again by the next.
		for (unsigned sent = 0; sent < kMaxQueued && NextKeyboardEvent(desired_, reported_, &event); ++sent) {
			std::uint16_t status = 0;
			Error error = exchange(event_opcode, event.code,
				event.press ? FesComputerKeyboardEventPress : FesComputerKeyboardEventRelease, &status);
			if (!error.ok()) return error;
			const bool accepted = (status & FesComputerKeyboardStatusAcceptedMask) != 0;
			const bool queued = (status & FesComputerKeyboardStatusQueuedMask) != 0;
			if (queued && !accepted) return Invalid();
			error = Counts(status & static_cast<std::uint16_t>(
				~(FesComputerKeyboardStatusAcceptedMask | FesComputerKeyboardStatusQueuedMask)));
			if (!error.ok()) return error;
			if (!accepted) return {};
			reported_.set(event.code, event.press);
			if (!queued) continue;
			if (unsettled_.size() == kMaxQueued) return Invalid();
			unsettled_.push_back(event);
		}
		if (unsettled_.empty()) return {};
		std::uint16_t status = 0;
		Error error = exchange(status_opcode, 0, 0, &status);
		return error.ok() ? Counts(status) : error;
	}

private:
	static constexpr unsigned kMaxQueued = 32;
	static Error Invalid() { return {ErrorCode::io_failed, "invalid keyboard event status", "input"}; }
	// A rise in delivered settles the oldest queued events; a rise in dropped
	// removes the newest and undoes each in the reported set.
	Error Counts(std::uint16_t status)
	{
		using namespace generated;
		if ((status & ~(FesComputerKeyboardStatusDeliveredMask | FesComputerKeyboardStatusDroppedMask)) != 0)
			return Invalid();
		const unsigned delivered = status & FesComputerKeyboardStatusDeliveredMask;
		const unsigned dropped = (status & FesComputerKeyboardStatusDroppedMask) >> FesComputerKeyboardStatusDroppedShift;
		const unsigned modulus = FesComputerKeyboardStatusCountModulus;
		unsigned done = (delivered + modulus - delivered_) % modulus;
		unsigned lost = (dropped + modulus - dropped_) % modulus;
		if (done + lost > unsettled_.size()) return Invalid();
		delivered_ = delivered;
		dropped_ = dropped;
		for (; done != 0; --done) unsettled_.pop_front();
		for (; lost != 0; --lost) {
			reported_.set(unsettled_.back().code, !unsettled_.back().press);
			unsettled_.pop_back();
		}
		return {};
	}

	std::bitset<256> desired_, reported_;
	std::deque<KeyboardEvent> unsettled_;
	unsigned delivered_ = 0, dropped_ = 0;
};

}  // namespace native
}  // namespace mister
