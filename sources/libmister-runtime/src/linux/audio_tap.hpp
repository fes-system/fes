// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <mutex>
#include <thread>
#include <vector>

namespace mister {

class Hardware;

// Bounded non-blocking 48 kHz stereo s16le tap. The producer never waits for
// HTTP or IPC consumers: a full ring drops the oldest chunk.
class AudioTap {
public:
	static constexpr std::uint32_t kSampleRate = 48000;
	static constexpr std::uint16_t kChannels = 2;
	static constexpr std::uint32_t kSilenceFrames = 960; // 20 ms
	static constexpr std::size_t kRingChunks = 50;       // 1 s of 20 ms chunks
	static constexpr std::uint32_t kMaxChunkFrames = 960;

	AudioTap() = default;
	~AudioTap();
	AudioTap(const AudioTap&) = delete;
	AudioTap& operator=(const AudioTap&) = delete;

	void Start(Hardware* hardware);
	void Stop();
	bool Running() const { return running_.load(); }
	Error Capture(std::uint32_t after_seq, CapturedAudioChunk* result);

	// Test-only: publish a chunk without the producer thread.
	void PublishForTest(const CapturedAudioChunk& chunk);
	// Test-only: mmap this capture-window fd when no Hardware is attached.
	void UseWindowFdForTest(int fd);
	std::uint64_t DroppedChunks() const { return dropped_.load(); }

private:
	struct Slot {
		CapturedAudioChunk chunk;
	};

	void Run();
	void Publish(CapturedAudioChunk chunk);
	bool ReadPcm1(CapturedAudioChunk* chunk);
	bool ReadCaptureFifo(CapturedAudioChunk* chunk);
	void EmitSilence();
	bool MapPcm1();
	void UnmapPcm1();

	Hardware* hardware_ = nullptr;
	std::atomic<bool> running_{false};
	std::thread thread_;
	mutable std::mutex mutex_;
	std::condition_variable cv_;
	std::vector<Slot> ring_;
	std::uint32_t next_seq_ = 1;
	std::uint32_t newest_seq_ = 0;
	std::atomic<std::uint64_t> dropped_{0};

	int window_fd_ = -1;
	int test_window_fd_ = -1;
	void* pcm1_map_ = nullptr;
	std::uint32_t pcm1_last_ = 0;
	std::uint32_t pcm_last_magic_ = 0;
	bool fifo_attached_ = false;
	std::vector<std::int16_t> fifo_accum_;
	std::uint64_t fifo_accum_start_ns_ = 0;
	std::uint64_t last_live_ns_ = 0;
};

} // namespace mister
