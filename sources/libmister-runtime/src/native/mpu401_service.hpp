// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/linux/menu_window.hpp"
#include "native/mpu401.hpp"

#include <condition_variable>
#include <cstdint>
#include <memory>
#include <mutex>
#include <thread>

namespace mister {
namespace native {

// Runs Mpu401WindowService over the persistent non-cacheable RW window grant
// [0x02500000, 0x02580000) on a dedicated worker thread (~1 ms tick).
class Mpu401Service {
public:
	Mpu401Service() = default;
	~Mpu401Service();
	Mpu401Service(const Mpu401Service&) = delete;
	Mpu401Service& operator=(const Mpu401Service&) = delete;

	// Opens the persistent RW-NC window [0x02500000, 0x02580000), initializes the
	// control page with a non-zero generation, and starts the worker thread.
	// If sink is nullptr, a NullMpu401Sink is used (MIDI TX drained, pcm_enable=0).
	Error Start(DiskWindow* disk_window, std::unique_ptr<Mpu401Sink> sink = nullptr);
	void Stop();

	bool Running() const;
	Mpu401Stats Stats() const;

private:
	void WorkerMain();

	mutable std::mutex mutex_;
	std::condition_variable cv_;
	DiskWindow* disk_window_ = nullptr;
	int grant_fd_ = -1;
	void* mapped_ = nullptr;
	std::size_t mapped_bytes_ = 0;
	bool running_ = false;
	bool stop_requested_ = false;
	std::uint16_t next_gen_ = 1;
	std::unique_ptr<Mpu401Sink> sink_;
	Mpu401WindowService service_;
	Mpu401Stats cached_stats_;
	std::thread worker_;
};

} // namespace native
} // namespace mister
