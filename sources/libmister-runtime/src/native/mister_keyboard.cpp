// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_keyboard.hpp"

#include <algorithm>

namespace mister { namespace native {
namespace {
constexpr std::uint16_t kUioKeyboard = 0x05;
// hps_io's ps2_device holds 32 bytes and reads as empty when all are used.
constexpr std::size_t kFifoBytes = 31;
// A byte takes 11 clocks and a gap of up to 4, at 10 kHz or more.
constexpr std::uint64_t kByteMs = 2;

constexpr std::uint16_t kExtended = 0x100;
constexpr std::uint8_t kPrintScreen = 0x46, kPause = 0x48;
// Main_MiSTer's ev2ps2 by Keyboard/Keypad usage, 0x04 to 0x65.
constexpr std::uint8_t kFirstUsage = 0x04;
constexpr std::uint16_t kSet2[] = {
	0x1c, 0x32, 0x21, 0x23, 0x24, 0x2b, 0x34, 0x33, 0x43, 0x3b, 0x42, 0x4b, 0x3a,  // A-M
	0x31, 0x44, 0x4d, 0x15, 0x2d, 0x1b, 0x2c, 0x3c, 0x2a, 0x1d, 0x22, 0x35, 0x1a,  // N-Z
	0x16, 0x1e, 0x26, 0x25, 0x2e, 0x36, 0x3d, 0x3e, 0x46, 0x45,                    // 1-9, 0
	0x5a, 0x76, 0x66, 0x0d, 0x29,                                                  // Enter, Esc, Backspace, Tab, Space
	0x4e, 0x55, 0x54, 0x5b, 0x5d, 0x5d, 0x4c, 0x52, 0x0e, 0x41, 0x49, 0x4a,        // - = [ ] \ non-US # ; ' ` , . /
	0x58,                                                                          // Caps Lock
	0x05, 0x06, 0x04, 0x0c, 0x03, 0x0b, 0x83, 0x0a, 0x01, 0x09, 0x78, 0x07,        // F1-F12
	0, 0x7e, 0,                                                                    // Print Screen, Scroll Lock, Pause
	kExtended | 0x70, kExtended | 0x6c, kExtended | 0x7d,                          // Insert, Home, Page Up
	kExtended | 0x71, kExtended | 0x69, kExtended | 0x7a,                          // Delete, End, Page Down
	kExtended | 0x74, kExtended | 0x6b, kExtended | 0x72, kExtended | 0x75,        // Right, Left, Down, Up
	0x77, kExtended | 0x4a, 0x7c, 0x7b, 0x79, kExtended | 0x5a,                    // Num Lock, keypad / * - + Enter
	0x69, 0x72, 0x7a, 0x6b, 0x73, 0x74, 0x6c, 0x75, 0x7d, 0x70, 0x71,              // keypad 1-9, 0, .
	0x61, kExtended | 0x2f,                                                        // non-US \, Application
};
static_assert(sizeof kSet2 / sizeof kSet2[0] == 0x65 - kFirstUsage + 1, "one code per usage");
constexpr std::uint8_t kFirstModifier = 0xe0;
constexpr std::uint16_t kModifiers[8] = {0x14, 0x12, 0x11, kExtended | 0x1f,
	kExtended | 0x14, 0x59, kExtended | 0x11, kExtended | 0x27};
} // namespace

std::vector<std::uint8_t> MisterPs2Bytes(std::uint8_t usage, bool press)
{
	if (usage == kPause)
		return press ? std::vector<std::uint8_t>{0xe1, 0x14, 0x77, 0xe1, 0xf0, 0x14, 0xf0, 0x77} : std::vector<std::uint8_t>{};
	if (usage == kPrintScreen)
		return press ? std::vector<std::uint8_t>{0xe0, 0x12, 0xe0, 0x7c} :
			std::vector<std::uint8_t>{0xe0, 0xf0, 0x7c, 0xe0, 0xf0, 0x12};
	std::uint16_t code = 0;
	if (usage >= kFirstUsage && usage - kFirstUsage < int(sizeof kSet2 / sizeof kSet2[0])) code = kSet2[usage - kFirstUsage];
	else if (usage >= kFirstModifier && usage < kFirstModifier + 8) code = kModifiers[usage - kFirstModifier];
	std::vector<std::uint8_t> bytes;
	if (!code) return bytes;
	if (code & kExtended) bytes.push_back(0xe0);
	if (!press) bytes.push_back(0xf0);
	bytes.push_back(std::uint8_t(code));
	return bytes;
}

void MisterKeyboard::Reset()
{
	desired_.reset();
	sent_.reset();
	fifo_bytes_ = 0;
}

Error MisterKeyboard::Service(Spi& spi, std::uint64_t now_ms, std::uint64_t deadline)
{
	const std::uint64_t drained = (now_ms - fifo_ms_) / kByteMs;
	fifo_bytes_ -= std::size_t(std::min<std::uint64_t>(drained, fifo_bytes_));
	fifo_ms_ = fifo_bytes_ ? fifo_ms_ + drained * kByteMs : now_ms;
	KeyboardEvent event{};
	while (NextKeyboardEvent(desired_, sent_, &event)) {
		const std::vector<std::uint8_t> bytes = MisterPs2Bytes(event.code, event.press);
		if (fifo_bytes_ + bytes.size() > kFifoBytes) return {};
		if (!bytes.empty()) {
			std::vector<std::uint16_t> words{kUioKeyboard};
			words.insert(words.end(), bytes.begin(), bytes.end());
			const Error error = spi.Exchange(kUserIoTarget, words, nullptr, deadline);
			if (!error.ok()) return error;
		}
		fifo_bytes_ += bytes.size();
		sent_.set(event.code, event.press);
	}
	return {};
}

} } // namespace mister::native
