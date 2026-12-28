// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>

namespace mister { namespace native {

class Clock;
class Mmio;

// The caller selects trusted local files and an existing per-game directory.
// Omit both data_root and game_id for volatile media.
struct NdsFiles {
	std::string firmware, bios7, bios9, data_root, game_id;
};

struct NdsControls {
	std::uint16_t keys = 0, touch_x = 0, touch_y = 0; // Active high, calibrated ADC coordinates.
	bool pen_down = false, lid_closed = false, pause = false;
	std::int16_t mic_sample = 0;
};

// Admit before programming. Keep the card immutable through LoadImage.
// Open inspects save metadata without claiming the prior guest's directory.
// LoadImage obtains exclusive ownership and reads the latest backup after
// that guest's StopAndSave. The image may be closed once LoadImage returns.
class De25NdsImage final {
public:
	De25NdsImage();
	~De25NdsImage();
	Error Open(const std::string& card, std::size_t save_bytes, const NdsFiles& files = {});
	void Close();

private:
	friend class De25NdsLoader;
	struct Data;
	std::unique_ptr<Data> data_;
};

// Resource-relative MMIO. The caller owns GP execution hold and the window.
// Keep this object and the mapping alive while active(), including on errors.
class De25NdsLoader final {
public:
	De25NdsLoader(Mmio&, Clock&);
	~De25NdsLoader();

	// Stage while held. Release GP and synchronize the window grant before RUN.
	Error LoadImage(const De25NdsImage&, std::uint64_t deadline_ms);
	Error StartGuest(std::uint64_t deadline_ms);
	// Native lower LCD pixels. This updates only the pen register.
	Error SetTouch(unsigned x, unsigned y, bool down, std::uint64_t deadline_ms);
	// Each Protocol 2 pad replaces its own snapshot. Both drive one handheld.
	Error ApplyController(std::uint8_t port, std::uint16_t buttons, std::uint64_t deadline_ms);
	// The diagnostic controls contribute their own keys, lid and pause.
	Error ApplyControls(const NdsControls&, std::uint64_t deadline_ms);

	// Retry until success before clearing the grant or programming another core.
	Error StopAndSave(std::uint64_t deadline_ms);
	bool active() const;

private:
	struct Session;
	Mmio& mmio_;
	Clock& clock_;
	mutable std::mutex mutex_;
	std::unique_ptr<Session> session_;
};

} } // namespace mister::native
