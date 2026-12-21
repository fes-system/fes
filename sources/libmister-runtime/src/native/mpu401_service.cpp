// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mpu401_service.hpp"

#include <chrono>
#include <utility>

namespace mister {
namespace native {

Mpu401Service::~Mpu401Service()
{
	Stop();
}

Error Mpu401Service::Start(DiskWindow* disk_window, std::unique_ptr<Mpu401Sink> sink)
{
	Stop();
	if (!disk_window) {
		return {ErrorCode::unsupported_interface, "MPU-401 requires a disk window", "input"};
	}
	void* mapped = nullptr;
	int grant_fd = -1;
	const Error open_err = disk_window->OpenPersistentNc(
		generated::FesPc386Mpu401WindowOffset,
		generated::FesPc386Mpu401WindowBytes,
		&grant_fd,
		&mapped);
	if (!open_err.ok()) {
		return open_err;
	}

	std::lock_guard<std::mutex> lock(mutex_);
	disk_window_ = disk_window;
	grant_fd_ = grant_fd;
	mapped_ = mapped;
	mapped_bytes_ = generated::FesPc386Mpu401WindowBytes;
	stop_requested_ = false;
	sink_ = sink ? std::move(sink) : std::unique_ptr<Mpu401Sink>(new NullMpu401Sink);
	sink_->Reset();
	const std::uint16_t gen = next_gen_;
	next_gen_ = static_cast<std::uint16_t>(next_gen_ + 1u);
	if (next_gen_ == 0u) next_gen_ = 1u;
	if (!service_.Init(static_cast<std::uint8_t*>(mapped_), mapped_bytes_, gen, sink_->HasAudio())) {
		(void)disk_window_->ClosePersistent(grant_fd_, mapped_, mapped_bytes_);
		grant_fd_ = -1;
		mapped_ = nullptr;
		mapped_bytes_ = 0;
		disk_window_ = nullptr;
		sink_.reset();
		return {ErrorCode::invalid_request, "failed to initialize MPU-401 shared window", "input"};
	}
	cached_stats_ = {};
	running_ = true;
	worker_ = std::thread(&Mpu401Service::WorkerMain, this);
	return {};
}

void Mpu401Service::Stop()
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
		service_.Shutdown();
		sink_.reset();
		grant_fd_ = -1;
		mapped_ = nullptr;
		mapped_bytes_ = 0;
		disk_window_ = nullptr;
	}
	if (window && grant_fd >= 0) {
		(void)window->ClosePersistent(grant_fd, mapped, mapped_bytes);
	}
}

bool Mpu401Service::Running() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return running_;
}

Mpu401Stats Mpu401Service::Stats() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return cached_stats_;
}

void Mpu401Service::WorkerMain()
{
	const auto tick = std::chrono::milliseconds(1);
	while (true) {
		std::unique_lock<std::mutex> lock(mutex_);
		if (stop_requested_) {
			return;
		}
		service_.Step(sink_.get());
		cached_stats_ = service_.Stats();
		cv_.wait_for(lock, tick, [this] { return stop_requested_; });
	}
}

} // namespace native
} // namespace mister
