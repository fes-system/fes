// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/audio_tap.hpp"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstring>
#include <ctime>
#include <iterator>
#include <thread>

#if defined(__linux__)
#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>
#endif

namespace mister {
namespace {

constexpr std::uint32_t kPcm1Slots = 64;
constexpr std::uint32_t kPcm1SlotBytes = 1024;
constexpr std::uint32_t kPcm1Samples = 256;
constexpr std::uint32_t kPcm2Frames = 128;
constexpr std::uint32_t kPcm1Head = kPcm1Slots * kPcm1SlotBytes;
constexpr std::size_t kPcm1ViewBytes = kPcm1Head + 4096;
constexpr std::uint64_t kPcm1WindowOffset = 0x01005000ull;
constexpr std::uint32_t kPcm1Magic = 0x314d4350u; // PCM1
constexpr std::uint32_t kPcm2Magic = 0x324d4350u; // PCM2
constexpr std::size_t kFifoFrames = 2048; // the whole capture FIFO
constexpr std::uint64_t kLiveHoldNs = 80000000ull; // 80 ms

std::uint64_t MonoNs()
{
#if defined(__linux__)
	struct timespec ts {};
	if (clock_gettime(CLOCK_MONOTONIC, &ts) == 0) {
		return static_cast<std::uint64_t>(ts.tv_sec) * 1000000000ull +
			static_cast<std::uint64_t>(ts.tv_nsec);
	}
#endif
	return static_cast<std::uint64_t>(
		std::chrono::duration_cast<std::chrono::nanoseconds>(
			std::chrono::steady_clock::now().time_since_epoch()).count());
}

std::uint32_t LoadU32(const volatile std::uint32_t* p)
{
	return *p;
}

#if defined(__linux__)
void WindowFence()
{
#if defined(__arm__) || defined(__aarch64__)
	__asm__ volatile("dmb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_seq_cst);
#endif
}

// IEEE CRC-32 of the 256 mono PCM1 samples, matching the FPGA publisher
// and scripts/pc386_native_capture_reader.c.
std::uint32_t Pcm1Crc32(const std::uint32_t* words, std::size_t count)
{
	std::uint32_t crc = 0xffffffffu;
	for (std::size_t i = 0; i < count; ++i) {
		std::uint32_t word = words[i];
		for (int byte = 0; byte < 4; ++byte) {
			crc ^= word & 0xffu;
			for (int bit = 0; bit < 8; ++bit)
				crc = (crc >> 1) ^ ((crc & 1u) ? 0xedb88320u : 0u);
			word >>= 8;
		}
	}
	return ~crc;
}
#endif

} // namespace

AudioTap::~AudioTap()
{
	Stop();
}

void AudioTap::Start(Hardware* hardware)
{
	Stop();
	hardware_ = hardware;
	{
		std::lock_guard<std::mutex> lock(mutex_);
		ring_.clear();
		ring_frames_ = 0;
		// Numbers continue across restarts, with a gap, so a reader's
		// after_seq from the previous run cannot match a new block.
		lost_samples_ = next_seq_ != 1;
		dropped_ = 0;
		pcm1_last_ = 0;
		pcm_last_magic_ = 0;
		fifo_attached_ = false;
		fifo_gap_ = false;
		fifo_accum_.clear();
		fifo_accum_start_ns_ = 0;
		last_live_ns_ = 0;
	}
	running_ = true;
	thread_ = std::thread(&AudioTap::Run, this);
}

void AudioTap::Stop()
{
	running_ = false;
	cv_.notify_all();
	if (thread_.joinable()) thread_.join();
	UnmapPcm1();
	fifo_attached_ = false;
	fifo_gap_ = false;
	fifo_accum_.clear();
	fifo_accum_start_ns_ = 0;
	hardware_ = nullptr;
}

void AudioTap::Publish(CapturedAudioChunk chunk)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (lost_samples_) ++next_seq_;
	lost_samples_ = false;
	if (next_seq_ == 0) next_seq_ = 1;
	chunk.first_sequence = chunk.sequence = next_seq_++;
	if (chunk.monotonic_ns == 0) chunk.monotonic_ns = MonoNs();
	chunk.sample_rate = kSampleRate;
	chunk.channels = kChannels;
	ring_frames_ += chunk.frames;
	ring_.push_back(std::move(chunk));
	while (ring_frames_ > kRingFrames) {
		ring_frames_ -= ring_.front().frames;
		ring_.pop_front();
		dropped_.fetch_add(1);
	}
	cv_.notify_all();
}

void AudioTap::PublishForTest(const CapturedAudioChunk& chunk)
{
	Publish(chunk);
}

void AudioTap::UseWindowFdForTest(int fd)
{
	test_window_fd_ = fd;
}

Error AudioTap::Capture(std::uint32_t after_seq, CapturedAudioChunk* result)
{
	if (!result) return {ErrorCode::invalid_request, "missing audio capture output", "capture"};
	*result = {};
	std::unique_lock<std::mutex> lock(mutex_);
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(100);
	while (running_ && (ring_.empty() || ring_.back().sequence == after_seq)) {
		if (cv_.wait_until(lock, deadline) == std::cv_status::timeout) break;
	}
	if (ring_.empty())
		return {ErrorCode::io_failed, "audio tap produced no chunk", "capture"};
	if (ring_.back().sequence == after_seq)
		return {ErrorCode::io_failed, "audio tap produced no new chunk", "capture"};
	auto block = std::prev(ring_.end());
	if (after_seq != 0) {
		// The serial comparison survives sequence wrap. An after_seq the tap has
		// not reached is from before a daemon restart: resume at the oldest.
		block = std::find_if(ring_.begin(), ring_.end(), [&](const CapturedAudioChunk& entry) {
			return static_cast<std::int32_t>(entry.sequence - after_seq) > 0;
		});
		if (block == ring_.end()) block = ring_.begin();
	}
	*result = *block;
	while (++block != ring_.end() && block->sequence == result->sequence + 1 &&
		block->source == result->source) {
		result->pcm += block->pcm;
		result->frames += block->frames;
		result->sequence = block->sequence;
	}
	if (result->pcm.empty() || result->frames == 0)
		return {ErrorCode::io_failed, "audio tap chunk empty", "capture"};
	return {};
}

bool AudioTap::MapPcm1()
{
#if defined(__linux__)
	if (pcm1_map_) return true;
	int fd = -1;
	if (hardware_) {
		const Error opened = hardware_->DuplicateNativeCaptureWindow(&fd);
		if (!opened.ok() || fd < 0) {
			if (fd >= 0) close(fd);
			return false;
		}
	} else if (test_window_fd_ >= 0) {
		fd = fcntl(test_window_fd_, F_DUPFD_CLOEXEC, 0);
		if (fd < 0) return false;
	} else {
		return false;
	}
	void* map = mmap(nullptr, kPcm1ViewBytes, PROT_READ, MAP_SHARED, fd,
		static_cast<off_t>(kPcm1WindowOffset));
	if (map == MAP_FAILED) {
		close(fd);
		return false;
	}
	window_fd_ = fd;
	pcm1_map_ = map;
	return true;
#else
	return false;
#endif
}

void AudioTap::UnmapPcm1()
{
#if defined(__linux__)
	if (pcm1_map_) {
		munmap(pcm1_map_, kPcm1ViewBytes);
		pcm1_map_ = nullptr;
	}
	if (window_fd_ >= 0) {
		close(window_fd_);
		window_fd_ = -1;
	}
#endif
}

bool AudioTap::ReadPcm1(CapturedAudioChunk* chunk)
{
#if defined(__linux__)
	if (!pcm1_map_ && !MapPcm1()) return false;
	if (!pcm1_map_) return false;
	auto next_seq = [](std::uint32_t s) { return s == 0xffffffffu ? 1u : s + 1u; };
	auto* words = static_cast<volatile std::uint32_t*>(pcm1_map_);
	const volatile std::uint32_t* head = words + kPcm1Head / 4;
	const std::uint32_t newest = LoadU32(head);
	const std::uint32_t magic = LoadU32(head + 1);
	if (newest == 0 || (magic != kPcm1Magic && magic != kPcm2Magic)) return false;
	if (magic != pcm_last_magic_) {
		if (pcm_last_magic_ != 0) lost_samples_ = true;
		pcm1_last_ = 0;
	}
	if (pcm1_last_ == newest) return false;
	std::uint32_t expected_next = newest;
	std::uint32_t candidate = newest;
	std::uint32_t steps = 1;
	if (pcm1_last_ != 0) {
		const std::uint32_t dist = newest >= pcm1_last_ ? newest - pcm1_last_ :
			(0xffffffffu - pcm1_last_) + newest;
		if (dist > kPcm1Slots) {
			lost_samples_ = true;
		} else {
			expected_next = next_seq(pcm1_last_);
			candidate = expected_next;
			steps = dist;
		}
	}
	for (std::uint32_t step = 0; step < steps; ++step, candidate = next_seq(candidate)) {
		const volatile std::uint32_t* slot =
			words + ((candidate - 1u) % kPcm1Slots) * (kPcm1SlotBytes / 4);
		if (LoadU32(slot) != candidate) continue;
		WindowFence();
		if (LoadU32(slot + 1) != magic || LoadU32(slot + 5) != kSampleRate)
			continue;
		if (magic == kPcm2Magic && LoadU32(slot + 7) != kChannels)
			continue;
		const std::uint32_t crc = LoadU32(slot + 6);
		std::uint32_t pcm[kPcm1Samples / 2];
		for (std::uint32_t i = 0; i < kPcm1Samples / 2; ++i)
			pcm[i] = LoadU32(slot + 16 + i);
		WindowFence();
		if (LoadU32(slot) != candidate || Pcm1Crc32(pcm, kPcm1Samples / 2) != crc)
			continue;
		if (candidate != expected_next) lost_samples_ = true;
		pcm1_last_ = candidate;
		pcm_last_magic_ = magic;
		if (magic == kPcm2Magic) {
			chunk->source = "pcm2";
			chunk->frames = kPcm2Frames;
			chunk->pcm.assign(reinterpret_cast<const char*>(pcm), sizeof(pcm));
		} else {
			std::int16_t stereo[kPcm1Samples * 2];
			const auto* samples = reinterpret_cast<const std::int16_t*>(pcm);
			for (std::uint32_t i = 0; i < kPcm1Samples; ++i) {
				const std::int16_t s = samples[i];
				stereo[i * 2] = s;
				stereo[i * 2 + 1] = s;
			}
			chunk->source = "pcm1";
			chunk->frames = kPcm1Samples;
			chunk->pcm.assign(reinterpret_cast<const char*>(stereo), sizeof(stereo));
		}
		chunk->monotonic_ns = MonoNs();
		last_live_ns_ = chunk->monotonic_ns;
		return true;
	}
	return false;
#else
	(void)chunk;
	return false;
#endif
}

bool AudioTap::ReadCaptureFifo(CapturedAudioChunk* chunk)
{
	if (!hardware_) return false;
	if (fifo_gap_ && fifo_accum_.empty()) {
		// Everything from before the loss is published, so the next block has the gap.
		lost_samples_ = true;
		fifo_gap_ = false;
	}
	const std::uint64_t now = MonoNs();
	if (!fifo_gap_) {
		std::int16_t scratch[kFifoFrames * kChannels];
		std::size_t got = 0;
		const auto status = hardware_->ReadAudioCaptureFifo(scratch, kFifoFrames, &got, !fifo_attached_);
		if (status == Hardware::AudioCaptureFifoRead::busy) return false;
		if (status == Hardware::AudioCaptureFifoRead::unavailable) {
			// Reattaching clears the FIFO, so its samples until then are lost.
			if (fifo_attached_) lost_samples_ = true;
			fifo_attached_ = false;
			fifo_accum_.clear();
			fifo_accum_start_ns_ = 0;
			return false;
		}
		// Attaching empties the FIFO. Wait for its samples: a silence block first
		// would name the whole stream's source.
		if (!fifo_attached_) last_live_ns_ = now;
		fifo_attached_ = true;
		fifo_gap_ = status == Hardware::AudioCaptureFifoRead::overflowed;
		if (got > 0) {
			last_live_ns_ = now;
			if (fifo_accum_.empty()) fifo_accum_start_ns_ = now;
			fifo_accum_.insert(fifo_accum_.end(), scratch, scratch + got * kChannels);
		} else if (!fifo_accum_.empty()) {
			last_live_ns_ = now;
		}
	}
	const std::size_t accum_frames = fifo_accum_.size() / kChannels;
	const bool flush_partial = accum_frames > 0 && (fifo_gap_ ||
		(fifo_accum_start_ns_ != 0 && now - fifo_accum_start_ns_ >= 20000000ull));
	if (accum_frames >= kSilenceFrames || flush_partial) {
		const std::size_t take_frames = accum_frames >= kSilenceFrames ? kSilenceFrames : accum_frames;
		const std::size_t take_samples = take_frames * kChannels;
		chunk->source = "fpga_fifo";
		chunk->frames = static_cast<std::uint32_t>(take_frames);
		chunk->pcm.assign(reinterpret_cast<const char*>(fifo_accum_.data()),
			take_samples * sizeof(std::int16_t));
		chunk->monotonic_ns = now;
		fifo_accum_.erase(fifo_accum_.begin(),
			fifo_accum_.begin() + static_cast<std::ptrdiff_t>(take_samples));
		fifo_accum_start_ns_ = fifo_accum_.empty() ? 0 : now;
		return true;
	}
	return false;
}

void AudioTap::EmitSilence()
{
	CapturedAudioChunk chunk;
	chunk.source = "silence";
	chunk.frames = kSilenceFrames;
	chunk.pcm.assign(static_cast<std::size_t>(kSilenceFrames) * kChannels * 2u, '\0');
	chunk.monotonic_ns = MonoNs();
	Publish(std::move(chunk));
}

void AudioTap::Run()
{
	auto next_silence = std::chrono::steady_clock::now();
	while (running_) {
		CapturedAudioChunk live;
		if (ReadPcm1(&live)) {
			if (!fifo_accum_.empty() || fifo_gap_) lost_samples_ = true;
			fifo_gap_ = false;
			fifo_accum_.clear();
			fifo_accum_start_ns_ = 0;
			Publish(std::move(live));
			continue;
		}
		if (ReadCaptureFifo(&live)) {
			Publish(std::move(live));
			continue;
		}
		const std::uint64_t now = MonoNs();
		const bool live_recent = last_live_ns_ != 0 && now - last_live_ns_ < kLiveHoldNs;
		if (live_recent) {
			std::this_thread::sleep_for(std::chrono::milliseconds(2));
			continue;
		}
		const auto tick = std::chrono::steady_clock::now();
		if (tick >= next_silence) {
			EmitSilence();
			// Pace from the previous deadline: pacing from now would lose the
			// polling delay on every block.
			next_silence += std::chrono::milliseconds(20);
			if (next_silence < tick) next_silence = tick + std::chrono::milliseconds(20);
		} else {
			std::this_thread::sleep_for(std::chrono::milliseconds(2));
		}
	}
}

} // namespace mister
