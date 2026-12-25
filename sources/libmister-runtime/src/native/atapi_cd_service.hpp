// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/atapi_cd.hpp"
#include "native/linux/menu_window.hpp"

#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <memory>
#include <mutex>
#include <thread>

namespace mister {
namespace native {

struct AtapiCdServiceStats {
	std::uint64_t command_count = 0;
	std::uint64_t max_latency_us = 0;
	std::uint64_t total_latency_us = 0;
};

// Collects delays that can starve a core of disc data, for a diagnostic event.
// The diagnostic sink rewrites its file on the calling thread, so the worker
// only notes a delay when it happens and reports it later, when it is idle.
class AtapiCdDelayLog {
public:
	using Clock = std::chrono::steady_clock;

	struct Delay {
		std::uint64_t us = 0; // The longest one.
		std::uint32_t count = 0; // How many since the last report.
		std::uint8_t opcode = 0; // The command being served; 0 for read-ahead.
		std::uint32_t lba = 0;
	};

	// A core streaming at single speed can hold as little as 213 ms of disc data.
	static constexpr std::uint64_t kSlowPollUs = 100000;
	static constexpr std::uint64_t kSlowReadAheadUs = 100000;
	static constexpr std::uint64_t kLateWorkerUs = 50000;
	static constexpr std::uint64_t kReportIntervalUs = 5000000;

	explicit AtapiCdDelayLog(std::uint64_t threshold_us) : threshold_us_(threshold_us) {}
	void Note(std::uint64_t us, std::uint8_t opcode, std::uint32_t lba);
	// Moves the pending delay to out if one is due, or if final and any is pending.
	bool Take(Clock::time_point now, bool final, Delay* out);

private:
	const std::uint64_t threshold_us_;
	Delay pending_;
	bool reported_ = false;
	Clock::time_point last_report_{};
};

// Runs AtapiCdWindowService over the persistent non-cacheable RW window grant
// on a dedicated worker thread, serializing disc swaps and ejects with Poll().
class AtapiCdService {
public:
	AtapiCdService() = default;
	~AtapiCdService();
	AtapiCdService(const AtapiCdService&) = delete;
	AtapiCdService& operator=(const AtapiCdService&) = delete;

	// Opens the persistent RW-NC window [0x02000000, 0x02500000), initializes the
	// control page with the initial disc (or empty tray if nullptr), and starts
	// the worker thread.
	Error Start(DiskWindow* disk_window, std::unique_ptr<AtapiCdDisc> initial_disc);
	void Stop();

	// Inserts a disc (replacing any current disc if force or unlocked). Returns
	// ErrorCode::busy if the guest locked the medium and !force.
	Error InsertDisc(std::unique_ptr<AtapiCdDisc> disc, bool force = false);
	// Ejects the current disc. Returns ErrorCode::busy if guest-locked and !force.
	Error EjectDisc(bool force = false);

	bool Running() const;
	bool HasDisc() const;
	bool IsLocked() const;
	AtapiCdServiceStats Stats() const;

private:
	enum class ControlOp {
		none,
		insert,
		eject,
	};

	void WorkerMain();

	mutable std::mutex mutex_;
	std::condition_variable cv_;
	std::condition_variable op_done_cv_;
	DiskWindow* disk_window_ = nullptr;
	int grant_fd_ = -1;
	void* mapped_ = nullptr;
	std::size_t mapped_bytes_ = 0;
	bool running_ = false;
	bool stop_requested_ = false;
	bool has_disc_cached_ = false;
	bool locked_cached_ = false;
	ControlOp pending_op_ = ControlOp::none;
	std::unique_ptr<AtapiCdDisc> pending_disc_;
	bool pending_force_ = false;
	Error pending_error_;
	AtapiCdWindowService service_;
	AtapiCdServiceStats stats_;
	std::thread worker_;
};

} // namespace native
} // namespace mister
