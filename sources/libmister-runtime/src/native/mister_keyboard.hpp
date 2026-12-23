// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/keyboard_events.hpp"
#include "native/linux/spi.hpp"

#include <bitset>
#include <cstdint>
#include <vector>

namespace mister { namespace native {

// The PS/2 set 2 bytes Main_MiSTer sends for a key (input.cpp's ev2ps2 and
// user_io.cpp's send_keycode), by its USB HID usage. Empty for a key PS/2 has
// no code for, and for the release of Pause, which has none.
std::vector<std::uint8_t> MisterPs2Bytes(std::uint8_t usage, bool press);

// A core's PS/2 keyboard: fes.keyboard.hid rows in, one UIO_KEYBOARD command
// per key event out. hps_io gives the core each command as one ps2_key change,
// and a core with PS2DIV its bytes through a 32-byte FIFO that drops what does
// not fit. The caller serializes its use, as it does the shell's.
class MisterKeyboard {
public:
	// A new image: no key is down and nothing is in the FIFO.
	void Reset();
	void SetDesired(const KeyboardHidRows& rows) { desired_ = KeyboardUsages(rows); }
	// Events are left that did not fit the FIFO yet.
	bool pending() const { return desired_ != sent_; }
	Error Service(Spi&, std::uint64_t now_ms, std::uint64_t deadline);
private:
	std::bitset<256> desired_, sent_;
	// The most the FIFO can still hold, and when that was worked out.
	std::size_t fifo_bytes_ = 0;
	std::uint64_t fifo_ms_ = 0;
};

} } // namespace mister::native
