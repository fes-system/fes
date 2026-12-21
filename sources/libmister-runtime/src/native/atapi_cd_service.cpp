// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/atapi_cd_service.hpp"
#include "native/generated/fes_computer.hpp"

#include <chrono>
#include <utility>

namespace mister {
namespace native {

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
			continue;
		}

		const auto t0 = std::chrono::steady_clock::now();
		const bool progressed = service_.Poll(region, region_bytes);
		const std::uint32_t seq_after = service_.last_seq();
		const bool new_cmd = seq_after != last_seen_seq;
		last_seen_seq = seq_after;

		const bool has_disc_now = service_.device().has_disc();
		const bool locked_now = service_.device().locked();
		if (new_cmd || has_disc_now != has_disc_cached_ || locked_now != locked_cached_) {
			const auto dt_us = static_cast<std::uint64_t>(
				std::chrono::duration_cast<std::chrono::microseconds>(
					std::chrono::steady_clock::now() - t0).count());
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
		std::unique_lock<std::mutex> lock(mutex_);
		if (!stop_requested_ && pending_op_ == ControlOp::none) {
			cv_.wait_for(lock, std::chrono::microseconds(500), [this]() {
				return stop_requested_ || pending_op_ != ControlOp::none;
			});
		}
	}
}

} // namespace native
} // namespace mister
