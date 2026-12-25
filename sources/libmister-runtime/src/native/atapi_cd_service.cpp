// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/atapi_cd_service.hpp"
#include "native/diagnostic.hpp"
#include "native/generated/fes_computer.hpp"

#include <chrono>
#include <utility>

namespace mister {
namespace native {

constexpr std::uint64_t AtapiCdDelayLog::kSlowPollUs;
constexpr std::uint64_t AtapiCdDelayLog::kSlowReadAheadUs;
constexpr std::uint64_t AtapiCdDelayLog::kLateWorkerUs;
constexpr std::uint64_t AtapiCdDelayLog::kReportIntervalUs;

void AtapiCdDelayLog::Note(std::uint64_t us, std::uint8_t opcode, std::uint32_t lba)
{
	if (us < threshold_us_) return;
	++pending_.count;
	if (us > pending_.us) {
		pending_.us = us;
		pending_.opcode = opcode;
		pending_.lba = lba;
	}
}

bool AtapiCdDelayLog::Take(Clock::time_point now, bool final, Delay* out)
{
	if (pending_.count == 0) return false;
	if (!final && reported_ &&
		now - last_report_ < std::chrono::microseconds(kReportIntervalUs)) return false;
	*out = pending_;
	pending_ = Delay();
	reported_ = true;
	last_report_ = now;
	return true;
}

namespace {

std::uint64_t MicrosecondsBetween(AtapiCdDelayLog::Clock::time_point from,
	AtapiCdDelayLog::Clock::time_point to)
{
	return static_cast<std::uint64_t>(
		std::chrono::duration_cast<std::chrono::microseconds>(to - from).count());
}

void NoteCommandDelay(AtapiCdDelayLog* log, std::uint64_t us, const std::uint8_t* cdb)
{
	log->Note(us, cdb[0], (std::uint32_t(cdb[2]) << 24) | (std::uint32_t(cdb[3]) << 16) |
		(std::uint32_t(cdb[4]) << 8) | cdb[5]);
}

// Returns whether it emitted an event.
bool ReportDelays(const char* kind, AtapiCdDelayLog* log, bool final)
{
	AtapiCdDelayLog::Delay delay;
	if (!log->Take(AtapiCdDelayLog::Clock::now(), final, &delay)) return false;
	EmitDiagnostic(kDiagnosticLayerRuntime, kind, "warning",
		{DiagnosticInt("max_us", static_cast<std::int64_t>(delay.us)),
			DiagnosticInt("count", delay.count),
			DiagnosticInt("opcode", delay.opcode),
			DiagnosticInt("lba", delay.lba)});
	return true;
}

} // namespace

AtapiCdService::~AtapiCdService()
{
	Stop();
}

Error AtapiCdService::Start(DiskWindow* disk_window, std::unique_ptr<AtapiCdDisc> initial_disc)
{
	Stop();
	if (!disk_window) {
		return {ErrorCode::unsupported_interface, "ATAPI CD requires a disk window", "input"};
	}
	void* mapped = nullptr;
	int grant_fd = -1;
	const Error open_err = disk_window->OpenPersistentNc(
		generated::FesComputerAtapiCdWindowOffset,
		generated::FesComputerAtapiCdWindowBytes,
		&grant_fd,
		&mapped);
	if (!open_err.ok()) {
		return open_err;
	}

	{
		std::lock_guard<std::mutex> lock(mutex_);
		disk_window_ = disk_window;
		grant_fd_ = grant_fd;
		mapped_ = mapped;
		mapped_bytes_ = generated::FesComputerAtapiCdWindowBytes;
		stop_requested_ = false;
		pending_op_ = ControlOp::none;
		pending_disc_.reset();
		pending_force_ = false;
		pending_error_ = {};
		stats_ = {};
		service_.device().EjectDisc();
		if (initial_disc) {
			service_.device().InsertDisc(std::move(initial_disc));
		}
		service_.Init(static_cast<std::uint8_t*>(mapped_), mapped_bytes_);
		has_disc_cached_ = service_.device().has_disc();
		locked_cached_ = service_.device().locked();
		running_ = true;
		worker_ = std::thread(&AtapiCdService::WorkerMain, this);
	}
	return {};
}

void AtapiCdService::Stop()
{
	DiskWindow* window = nullptr;
	int grant_fd = -1;
	void* mapped = nullptr;
	std::size_t mapped_bytes = 0;
	std::thread thread;
	{
		std::lock_guard<std::mutex> lock(mutex_);
		if (!running_ && !worker_.joinable() && !disk_window_) {
			return;
		}
		stop_requested_ = true;
		cv_.notify_all();
		op_done_cv_.notify_all();
		thread = std::move(worker_);
		window = disk_window_;
		grant_fd = grant_fd_;
		mapped = mapped_;
		mapped_bytes = mapped_bytes_;
		running_ = false;
	}
	if (thread.joinable()) {
		thread.join();
	}
	{
		std::lock_guard<std::mutex> lock(mutex_);
		service_.device().EjectDisc();
		has_disc_cached_ = false;
		locked_cached_ = false;
		grant_fd_ = -1;
		mapped_ = nullptr;
		mapped_bytes_ = 0;
		disk_window_ = nullptr;
	}
	if (window && grant_fd >= 0) {
		(void)window->ClosePersistent(grant_fd, mapped, mapped_bytes);
	}
}

Error AtapiCdService::InsertDisc(std::unique_ptr<AtapiCdDisc> disc, bool force)
{
	if (!disc) {
		return {ErrorCode::invalid_request, "missing ATAPI CD disc image", "request"};
	}
	std::unique_lock<std::mutex> lock(mutex_);
	if (!running_) {
		return {ErrorCode::unsupported_interface, "ATAPI CD service is inactive", "request"};
	}
	while (pending_op_ != ControlOp::none && running_ && !stop_requested_) {
		op_done_cv_.wait(lock);
	}
	if (!running_ || stop_requested_) {
		return {ErrorCode::unsupported_interface, "ATAPI CD service stopped", "request"};
	}
	pending_disc_ = std::move(disc);
	pending_force_ = force;
	pending_error_ = {};
	pending_op_ = ControlOp::insert;
	cv_.notify_all();
	while (pending_op_ != ControlOp::none && !stop_requested_) {
		op_done_cv_.wait(lock);
	}
	return pending_error_;
}

Error AtapiCdService::EjectDisc(bool force)
{
	std::unique_lock<std::mutex> lock(mutex_);
	if (!running_) {
		return {ErrorCode::unsupported_interface, "ATAPI CD service is inactive", "request"};
	}
	while (pending_op_ != ControlOp::none && running_ && !stop_requested_) {
		op_done_cv_.wait(lock);
	}
	if (!running_ || stop_requested_) {
		return {ErrorCode::unsupported_interface, "ATAPI CD service stopped", "request"};
	}
	pending_disc_.reset();
	pending_force_ = force;
	pending_error_ = {};
	pending_op_ = ControlOp::eject;
	cv_.notify_all();
	while (pending_op_ != ControlOp::none && !stop_requested_) {
		op_done_cv_.wait(lock);
	}
	return pending_error_;
}

bool AtapiCdService::Running() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return running_;
}

bool AtapiCdService::HasDisc() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return has_disc_cached_;
}

bool AtapiCdService::IsLocked() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return locked_cached_;
}

AtapiCdServiceStats AtapiCdService::Stats() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return stats_;
}

void AtapiCdService::WorkerMain()
{
	std::uint32_t last_seen_seq = service_.last_seq();
	std::uint64_t idle_spins = 0;
	AtapiCdDelayLog slow_polls(AtapiCdDelayLog::kSlowPollUs);
	AtapiCdDelayLog slow_read_ahead(AtapiCdDelayLog::kSlowReadAheadUs);
	AtapiCdDelayLog late_worker(AtapiCdDelayLog::kLateWorkerUs);
	AtapiCdDelayLog::Clock::time_point last_poll = AtapiCdDelayLog::Clock::now();
	const auto collect_read_ahead = [&]() {
		const AtapiCdDisc* const disc = service_.device().disc();
		if (!disc) return;
		std::uint32_t lba = 0;
		const std::uint64_t us = disc->TakeSlowestReadAhead(&lba);
		slow_read_ahead.Note(us, 0, lba);
	};
	const auto report = [&](bool final) {
		bool emitted = ReportDelays("atapi_cd.slow_poll", &slow_polls, final);
		emitted |= ReportDelays("atapi_cd.slow_read_ahead", &slow_read_ahead, final);
		emitted |= ReportDelays("atapi_cd.late_worker", &late_worker, final);
		return emitted;
	};

	for (;;) {
		ControlOp op = ControlOp::none;
		std::unique_ptr<AtapiCdDisc> new_disc;
		bool force = false;
		std::uint8_t* region = nullptr;
		std::size_t region_bytes = 0;

		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (stop_requested_) {
				if (pending_op_ != ControlOp::none) {
					pending_op_ = ControlOp::none;
					pending_disc_.reset();
					pending_error_ = {ErrorCode::unsupported_interface, "ATAPI CD service stopped", "request"};
					op_done_cv_.notify_all();
				}
				break;
			}
			op = pending_op_;
			if (op != ControlOp::none) {
				new_disc = std::move(pending_disc_);
				force = pending_force_;
			}
			region = static_cast<std::uint8_t*>(mapped_);
			region_bytes = mapped_bytes_;
		}

		if (op != ControlOp::none) {
			collect_read_ahead(); // The disc may be about to go.
			Error op_err;
			if (!force && service_.device().locked()) {
				op_err = {ErrorCode::busy, "ATAPI CD tray is locked by the guest OS", "request"};
			} else if (!service_.StopAudioAndWaitIdle(region, region_bytes, 100)) {
				op_err = {ErrorCode::io_failed, "ATAPI CD-DA player did not quiesce before media change", "recovery"};
			} else if (op == ControlOp::insert) {
				service_.device().InsertDisc(std::move(new_disc));
				service_.UpdateHostStatus(region, region_bytes);
			} else if (op == ControlOp::eject) {
				service_.device().EjectDisc();
				service_.UpdateHostStatus(region, region_bytes);
			}
			{
				std::lock_guard<std::mutex> lock(mutex_);
				has_disc_cached_ = service_.device().has_disc();
				locked_cached_ = service_.device().locked();
				pending_error_ = op_err;
				pending_op_ = ControlOp::none;
				op_done_cv_.notify_all();
			}
			idle_spins = 0;
			last_poll = AtapiCdDelayLog::Clock::now();
			continue;
		}

		const auto t0 = AtapiCdDelayLog::Clock::now();
		NoteCommandDelay(&late_worker, MicrosecondsBetween(last_poll, t0), service_.last_cdb());
		const bool progressed = service_.Poll(region, region_bytes);
		last_poll = AtapiCdDelayLog::Clock::now();
		const std::uint64_t dt_us = MicrosecondsBetween(t0, last_poll);
		NoteCommandDelay(&slow_polls, dt_us, service_.last_cdb());
		const std::uint32_t seq_after = service_.last_seq();
		const bool new_cmd = seq_after != last_seen_seq;
		last_seen_seq = seq_after;

		const bool has_disc_now = service_.device().has_disc();
		const bool locked_now = service_.device().locked();
		if (new_cmd || has_disc_now != has_disc_cached_ || locked_now != locked_cached_) {
			std::lock_guard<std::mutex> lock(mutex_);
			has_disc_cached_ = has_disc_now;
			locked_cached_ = locked_now;
			if (new_cmd) {
				stats_.command_count++;
				stats_.total_latency_us += dt_us;
				if (dt_us > stats_.max_latency_us) {
					stats_.max_latency_us = dt_us;
				}
			}
		}

		if (progressed || service_.command_active()) {
			idle_spins = 0;
			continue;
		}

		// Brief spin before parking so multi-chunk PIO transfers stay responsive,
		// then sleep up to 500 us when the ATAPI link is idle.
		if (idle_spins < 64) {
			++idle_spins;
			std::this_thread::yield();
			continue;
		}
		// Checked on every idle pass: a read-ahead may finish, or a report come due,
		// while the core asks for nothing. Emitting is not the worker being late.
		collect_read_ahead();
		if (report(false)) last_poll = AtapiCdDelayLog::Clock::now();
		std::unique_lock<std::mutex> lock(mutex_);
		if (!stop_requested_ && pending_op_ == ControlOp::none) {
			cv_.wait_for(lock, std::chrono::microseconds(500), [this]() {
				return stop_requested_ || pending_op_ != ControlOp::none;
			});
		}
	}
	collect_read_ahead();
	report(true);
}

} // namespace native
} // namespace mister
