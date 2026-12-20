// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mpu401.hpp"

#include <algorithm>
#include <atomic>
#include <cstring>

namespace mister {
namespace native {

namespace {

inline std::uint64_t PackHostCtl(std::uint16_t gen, bool pcm_enable, bool midi_enable)
{
	std::uint64_t v = static_cast<std::uint64_t>(generated::FesPc386Mpu401Magic);
	v |= static_cast<std::uint64_t>(gen) << 32;
	if (pcm_enable) {
		v |= static_cast<std::uint64_t>(generated::FesPc386Mpu401HostCtlPcmEnableBit) << 48;
	}
	if (midi_enable) {
		v |= static_cast<std::uint64_t>(generated::FesPc386Mpu401HostCtlMidiEnableBit) << 48;
	}
	return v;
}

inline std::uint64_t PackGenCursor(std::uint16_t gen, std::uint32_t cursor)
{
	return static_cast<std::uint64_t>(cursor) | (static_cast<std::uint64_t>(gen) << 32);
}

inline std::uint64_t PackStereoWord(std::int16_t l0, std::int16_t r0,
	std::int16_t l1, std::int16_t r1)
{
	return static_cast<std::uint64_t>(static_cast<std::uint16_t>(l0)) |
		(static_cast<std::uint64_t>(static_cast<std::uint16_t>(r0)) << 16) |
		(static_cast<std::uint64_t>(static_cast<std::uint16_t>(l1)) << 32) |
		(static_cast<std::uint64_t>(static_cast<std::uint16_t>(r1)) << 48);
}

inline void DmaReadBarrier()
{
#if defined(__arm__) || defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_acquire);
#endif
}

inline void DmaWriteBarrier()
{
#if defined(__arm__) || defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_release);
#endif
}

} // namespace

std::uint64_t Mpu401WindowService::ReadWord64(std::size_t byte_offset) const
{
	const auto* ptr = reinterpret_cast<const volatile std::uint64_t*>(base_ + byte_offset);
	const std::uint64_t val = *ptr;
	DmaReadBarrier();
	return val;
}

void Mpu401WindowService::WriteWord64(std::size_t byte_offset, std::uint64_t value)
{
	DmaWriteBarrier();
	auto* ptr = reinterpret_cast<volatile std::uint64_t*>(base_ + byte_offset);
	*ptr = value;
}

void Mpu401WindowService::WriteHostCtl()
{
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostCtlOffset,
		PackHostCtl(gen_, pcm_enable_, active_));
}

bool Mpu401WindowService::Init(std::uint8_t* window_base, std::size_t window_bytes,
	std::uint16_t gen, bool pcm_enable)
{
	if (!window_base || window_bytes < kRequiredRegionBytes || gen == 0u) {
		return false;
	}
	base_ = window_base;
	bytes_ = window_bytes;
	gen_ = gen;
	pcm_enable_ = pcm_enable;
	active_ = true;

	tx_consumed_ = 0;
	rx_produced_ = 0;
	pcm_produced_words_ = 0;
	total_tx_bytes_ = 0;
	total_rx_bytes_ = 0;
	total_pcm_frames_ = 0;
	cached_core_rx_consumed_ = 0;
	cached_core_pcm_consumed_ = 0;
	cached_pcm_underruns_ = 0;
	cached_tx_overflow_ = false;
	cached_pcm_active_ = false;
	cached_uart_mode_ = false;

	// Clear control page before publishing HostCtl so FPGA never observes stale cursors.
	std::memset(base_ + generated::FesPc386Mpu401ControlOffset, 0,
		generated::FesPc386Mpu401ControlBytes);
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostTxConsumedOffset,
		PackGenCursor(gen_, 0));
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostRxProducedOffset,
		PackGenCursor(gen_, 0));
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostPcmProducedOffset,
		PackGenCursor(gen_, 0));
	WriteHostCtl();
	return true;
}

void Mpu401WindowService::Shutdown()
{
	if (base_ && active_) {
		active_ = false;
		pcm_enable_ = false;
		WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostCtlOffset, 0);
	}
	base_ = nullptr;
	bytes_ = 0;
}

void Mpu401WindowService::SetPcmEnabled(bool enabled)
{
	if (!base_ || !active_ || pcm_enable_ == enabled) {
		return;
	}
	pcm_enable_ = enabled;
	WriteHostCtl();
}

void Mpu401WindowService::RefreshCoreStatus() const
{
	if (!base_ || !active_) {
		return;
	}
	const std::uint64_t txp = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CoreTxProducedOffset);
	if (static_cast<std::uint16_t>(txp >> 32) == gen_) {
		cached_uart_mode_ = ((txp >> 48) & generated::FesPc386Mpu401CoreTxProducedUartModeBit) != 0;
	}

	const std::uint64_t rxc = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CoreRxConsumedOffset);
	if (static_cast<std::uint16_t>(rxc >> 32) == gen_) {
		cached_core_rx_consumed_ = static_cast<std::uint32_t>(rxc & 0xffffffffu);
	}

	const std::uint64_t pcmc = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CorePcmConsumedOffset);
	if (static_cast<std::uint16_t>(pcmc >> 32) == gen_) {
		cached_core_pcm_consumed_ = static_cast<std::uint32_t>(pcmc & 0xffffffffu);
	}

	const std::uint64_t stat = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CoreStatusOffset);
	if (static_cast<std::uint16_t>(stat >> 32) == gen_) {
		cached_pcm_underruns_ = static_cast<std::uint32_t>(stat & 0xffffffffu);
		cached_tx_overflow_ = ((stat >> 48) & generated::FesPc386Mpu401CoreStatusTxOverflowBit) != 0;
		cached_pcm_active_ = ((stat >> 48) & generated::FesPc386Mpu401CoreStatusPcmActiveBit) != 0;
	}
}

std::size_t Mpu401WindowService::PollMidiTx(std::vector<Mpu401TxEvent>* out, std::size_t max_events)
{
	if (!base_ || !active_ || max_events == 0) {
		return 0;
	}
	const std::uint64_t txp = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CoreTxProducedOffset);
	if (static_cast<std::uint16_t>(txp >> 32) != gen_) {
		return 0;
	}
	cached_uart_mode_ = ((txp >> 48) & generated::FesPc386Mpu401CoreTxProducedUartModeBit) != 0;
	const std::uint32_t core_prod = static_cast<std::uint32_t>(txp & 0xffffffffu);
	std::uint32_t avail = core_prod - tx_consumed_;
	if (avail == 0) {
		return 0;
	}
	if (avail > generated::FesPc386Mpu401TxRingSlots) {
		avail = generated::FesPc386Mpu401TxRingSlots;
	}
	const std::size_t take = std::min<std::size_t>(avail, max_events);
	for (std::size_t i = 0; i < take; ++i) {
		const std::uint32_t slot = tx_consumed_ % generated::FesPc386Mpu401TxRingSlots;
		const std::uint64_t word = ReadWord64(generated::FesPc386Mpu401TxRingOffset + slot * 8u);
		if (out) {
			Mpu401TxEvent ev;
			ev.byte = static_cast<std::uint8_t>(word & 0xffu);
			ev.timestamp_clocks = word >> 8;
			out->push_back(ev);
		}
		++tx_consumed_;
	}
	total_tx_bytes_ += take;
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostTxConsumedOffset,
		PackGenCursor(gen_, tx_consumed_));
	return take;
}

std::size_t Mpu401WindowService::PushMidiRx(const std::uint8_t* data, std::size_t count)
{
	if (!base_ || !active_ || !data || count == 0) {
		return 0;
	}
	const std::uint64_t rxc = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CoreRxConsumedOffset);
	if (static_cast<std::uint16_t>(rxc >> 32) == gen_) {
		cached_core_rx_consumed_ = static_cast<std::uint32_t>(rxc & 0xffffffffu);
	}
	const std::uint32_t used = rx_produced_ - cached_core_rx_consumed_;
	if (used >= generated::FesPc386Mpu401RxRingSlots) {
		return 0;
	}
	const std::size_t free_slots = generated::FesPc386Mpu401RxRingSlots - used;
	const std::size_t put = std::min(count, free_slots);
	for (std::size_t i = 0; i < put; ++i) {
		const std::uint32_t slot = rx_produced_ % generated::FesPc386Mpu401RxRingSlots;
		WriteWord64(generated::FesPc386Mpu401RxRingOffset + slot * 8u,
			static_cast<std::uint64_t>(data[i]));
		++rx_produced_;
	}
	total_rx_bytes_ += put;
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostRxProducedOffset,
		PackGenCursor(gen_, rx_produced_));
	return put;
}

std::uint32_t Mpu401WindowService::PcmUsedWords() const
{
	const std::uint64_t pcmc = ReadWord64(
		generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401CorePcmConsumedOffset);
	if (static_cast<std::uint16_t>(pcmc >> 32) == gen_) {
		cached_core_pcm_consumed_ = static_cast<std::uint32_t>(pcmc & 0xffffffffu);
	}
	const std::uint32_t used_words = pcm_produced_words_ - cached_core_pcm_consumed_;
	if (used_words >= generated::FesPc386Mpu401PcmRingWords) {
		return generated::FesPc386Mpu401PcmRingWords;
	}
	return used_words;
}

std::size_t Mpu401WindowService::PcmFreeFrames() const
{
	if (!base_ || !active_) {
		return 0;
	}
	const std::uint32_t used_words = PcmUsedWords();
	return static_cast<std::size_t>(generated::FesPc386Mpu401PcmRingWords - used_words) * kFramesPerWord;
}

std::size_t Mpu401WindowService::PushPcmFrames(const std::int16_t* lr_frames, std::size_t frame_count)
{
	if (!base_ || !active_ || !lr_frames || frame_count < kFramesPerWord) {
		return 0;
	}
	const std::size_t free_frames = PcmFreeFrames();
	const std::size_t words_to_write = std::min(frame_count, free_frames) / kFramesPerWord;
	if (words_to_write == 0) {
		return 0;
	}
	for (std::size_t w = 0; w < words_to_write; ++w) {
		const std::size_t base_idx = w * 4u;
		const std::uint64_t packed = PackStereoWord(
			lr_frames[base_idx + 0], lr_frames[base_idx + 1],
			lr_frames[base_idx + 2], lr_frames[base_idx + 3]);
		const std::uint32_t slot = pcm_produced_words_ % generated::FesPc386Mpu401PcmRingWords;
		WriteWord64(generated::FesPc386Mpu401PcmRingOffset + slot * 8u, packed);
		++pcm_produced_words_;
	}
	const std::size_t pushed_frames = words_to_write * kFramesPerWord;
	total_pcm_frames_ += pushed_frames;
	WriteWord64(generated::FesPc386Mpu401ControlOffset + generated::FesPc386Mpu401HostPcmProducedOffset,
		PackGenCursor(gen_, pcm_produced_words_));
	return pushed_frames;
}

void Mpu401WindowService::Step(Mpu401Sink* sink, std::size_t max_pcm_frames,
	std::size_t target_pcm_frames)
{
	if (!base_ || !active_) {
		return;
	}
	scratch_tx_.clear();
	PollMidiTx(&scratch_tx_, 256);
	if (sink) {
		for (std::size_t i = 0; i < scratch_tx_.size(); ++i) {
			sink->OnMidiTx(scratch_tx_[i]);
		}
		if (pcm_enable_ && sink->HasAudio() && max_pcm_frames >= kFramesPerWord) {
			const std::size_t ring_frames =
				static_cast<std::size_t>(generated::FesPc386Mpu401PcmRingWords) * kFramesPerWord;
			const std::size_t used_words = PcmUsedWords();
			const std::size_t queued_frames = used_words * kFramesPerWord;
			const std::size_t free_frames = ring_frames - queued_frames;
			const std::size_t clamped_target = std::min(target_pcm_frames, ring_frames);
			const std::size_t target_room =
				queued_frames < clamped_target ? (clamped_target - queued_frames) : 0;
			const std::size_t want =
				(std::min(std::min(free_frames, target_room), max_pcm_frames) / kFramesPerWord) *
				kFramesPerWord;
			if (want >= kFramesPerWord) {
				scratch_pcm_.resize(want * 2u);
				const std::size_t rendered = sink->RenderPcm(scratch_pcm_.data(), want);
				if (rendered >= kFramesPerWord) {
					PushPcmFrames(scratch_pcm_.data(), rendered);
				}
			}
		}
	}
	RefreshCoreStatus();
}

Mpu401Stats Mpu401WindowService::Stats() const
{
	RefreshCoreStatus();
	Mpu401Stats st;
	st.tx_bytes = total_tx_bytes_;
	st.rx_bytes = total_rx_bytes_;
	st.pcm_frames_pushed = total_pcm_frames_;
	st.pcm_underruns = cached_pcm_underruns_;
	st.tx_overflow = cached_tx_overflow_;
	st.pcm_active = cached_pcm_active_;
	st.uart_mode = cached_uart_mode_;
	return st;
}

} // namespace native
} // namespace mister
