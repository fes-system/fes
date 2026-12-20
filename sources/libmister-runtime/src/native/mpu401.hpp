// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "native/generated/fes_pc386_mpu401.hpp"

#include <cstddef>
#include <cstdint>
#include <vector>

namespace mister {
namespace native {

struct Mpu401TxEvent {
	std::uint8_t byte = 0;
	std::uint64_t timestamp_clocks = 0;
};

struct Mpu401Stats {
	std::uint64_t tx_bytes = 0;
	std::uint64_t rx_bytes = 0;
	std::uint64_t pcm_frames_pushed = 0;
	std::uint32_t pcm_underruns = 0;
	bool tx_overflow = false;
	bool pcm_active = false;
	bool uart_mode = false;
};

// Sink interface driven by Mpu401WindowService::Step().
// PR 2 plugs a TinySoundFont GM synthesizer into this interface.
class Mpu401Sink {
public:
	virtual ~Mpu401Sink() = default;
	virtual void Reset() = 0;
	virtual void OnMidiTx(const Mpu401TxEvent& event) = 0;
	// Render up to frame_count interleaved stereo int16 frames (L, R) at 48 kHz.
	// Returns the number of frames written into out_lr.
	virtual std::size_t RenderPcm(std::int16_t* out_lr, std::size_t frame_count) = 0;
	// Optional: true if this sink produces audio (enables HostCtl pcm_enable bit).
	virtual bool HasAudio() const { return false; }
};

class NullMpu401Sink : public Mpu401Sink {
public:
	void Reset() override {}
	void OnMidiTx(const Mpu401TxEvent&) override {}
	std::size_t RenderPcm(std::int16_t*, std::size_t) override { return 0; }
	bool HasAudio() const override { return false; }
};

// Pure transport over the 512 KiB MPU-401 shared window [0x02500000, 0x02580000).
// Safe for unit tests and Verilator co-simulation over plain RAM buffers.
class Mpu401WindowService {
public:
	static constexpr std::size_t kRequiredRegionBytes = generated::FesPc386Mpu401WindowBytes;
	static constexpr std::size_t kFramesPerWord = 2u;
	// Keep ~21 ms of rendered audio queued ahead of the FPGA playback cursor
	// (8x the 64-word start watermark) so MIDI note changes stay responsive.
	static constexpr std::size_t kDefaultTargetPcmFrames = 1024u;
	static constexpr std::size_t kDefaultMaxPcmFrames = 512u;

	Mpu401WindowService() = default;

	bool Init(std::uint8_t* window_base, std::size_t window_bytes, std::uint16_t gen,
		bool pcm_enable);
	void Shutdown();

	bool initialized() const { return base_ != nullptr && active_; }
	std::uint16_t generation() const { return gen_; }
	bool pcm_enabled() const { return pcm_enable_; }

	void SetPcmEnabled(bool enabled);

	// Reads newly published MIDI TX bytes from TxRing and advances HostTxConsumed.
	std::size_t PollMidiTx(std::vector<Mpu401TxEvent>* out, std::size_t max_events = 256);

	// Pushes MIDI RX bytes into RxRing (returns number accepted before ring full).
	std::size_t PushMidiRx(const std::uint8_t* data, std::size_t count);

	// Number of free stereo 48 kHz frames currently available in PcmRing.
	std::size_t PcmFreeFrames() const;

	// Pushes interleaved stereo int16 frames (L, R) into PcmRing (even count rounded
	// down to 64-bit word pairs). Returns number of frames actually pushed.
	std::size_t PushPcmFrames(const std::int16_t* lr_frames, std::size_t frame_count);

	// Polls TX events into sink, refreshes core status, and tops up PCM ring up to
	// target_pcm_frames queued ahead of playback if pcm_enable && sink->HasAudio().
	void Step(Mpu401Sink* sink, std::size_t max_pcm_frames = kDefaultMaxPcmFrames,
		std::size_t target_pcm_frames = kDefaultTargetPcmFrames);

	Mpu401Stats Stats() const;

private:
	std::uint64_t ReadWord64(std::size_t byte_offset) const;
	void WriteWord64(std::size_t byte_offset, std::uint64_t value);
	void WriteHostCtl();
	void RefreshCoreStatus() const;
	std::uint32_t PcmUsedWords() const;

	std::uint8_t* base_ = nullptr;
	std::size_t bytes_ = 0;
	bool active_ = false;
	bool pcm_enable_ = false;
	std::uint16_t gen_ = 0;

	std::uint32_t tx_consumed_ = 0;
	std::uint32_t rx_produced_ = 0;
	std::uint32_t pcm_produced_words_ = 0;

	std::uint64_t total_tx_bytes_ = 0;
	std::uint64_t total_rx_bytes_ = 0;
	std::uint64_t total_pcm_frames_ = 0;

	mutable std::uint32_t cached_core_rx_consumed_ = 0;
	mutable std::uint32_t cached_core_pcm_consumed_ = 0;
	mutable std::uint32_t cached_pcm_underruns_ = 0;
	mutable bool cached_tx_overflow_ = false;
	mutable bool cached_pcm_active_ = false;
	mutable bool cached_uart_mode_ = false;

	std::vector<Mpu401TxEvent> scratch_tx_;
	std::vector<std::int16_t> scratch_pcm_;
};

} // namespace native
} // namespace mister
