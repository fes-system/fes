// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mpu401.hpp"

#include <cassert>
#include <cstdint>
#include <cstring>
#include <iostream>
#include <vector>

using namespace mister::native;
using namespace mister::native::generated;

namespace {

std::uint64_t ReadU64(const std::vector<std::uint8_t>& win, std::size_t off)
{
	std::uint64_t v = 0;
	std::memcpy(&v, win.data() + off, 8);
	return v;
}

void WriteU64(std::vector<std::uint8_t>& win, std::size_t off, std::uint64_t v)
{
	std::memcpy(win.data() + off, &v, 8);
}

struct RecordingSink : public Mpu401Sink {
	std::vector<Mpu401TxEvent> events;
	bool audio_enabled = true;
	int resets = 0;
	std::uint32_t sample_counter = 0;

	void Reset() override { ++resets; events.clear(); sample_counter = 0; }
	void OnMidiTx(const Mpu401TxEvent& ev) override { events.push_back(ev); }
	bool HasAudio() const override { return audio_enabled; }
	std::size_t RenderPcm(std::int16_t* out_lr, std::size_t frame_count) override
	{
		for (std::size_t i = 0; i < frame_count; ++i) {
			out_lr[i * 2 + 0] = static_cast<std::int16_t>(sample_counter);
			out_lr[i * 2 + 1] = static_cast<std::int16_t>(-static_cast<std::int32_t>(sample_counter));
			++sample_counter;
		}
		return frame_count;
	}
};

void TestInitAndShutdown()
{
	std::vector<std::uint8_t> win(FesPc386Mpu401WindowBytes, 0xaa);
	Mpu401WindowService svc;

	assert(!svc.Init(nullptr, win.size(), 1, false));
	assert(!svc.Init(win.data(), win.size() - 1, 1, false));
	assert(!svc.Init(win.data(), win.size(), 0, false));
	assert(svc.Init(win.data(), win.size(), 7, true));

	const std::uint64_t ctl = ReadU64(win, FesPc386Mpu401HostCtlOffset);
	assert((ctl & 0xffffffffu) == FesPc386Mpu401Magic);
	assert(static_cast<std::uint16_t>(ctl >> 32) == 7);
	assert(((ctl >> 48) & FesPc386Mpu401HostCtlPcmEnableBit) != 0);
	assert(((ctl >> 48) & FesPc386Mpu401HostCtlMidiEnableBit) != 0);
	assert(ReadU64(win, FesPc386Mpu401HostTxConsumedOffset) == (7ull << 32));
	assert(ReadU64(win, FesPc386Mpu401HostRxProducedOffset) == (7ull << 32));
	assert(ReadU64(win, FesPc386Mpu401HostPcmProducedOffset) == (7ull << 32));

	svc.SetPcmEnabled(false);
	const std::uint64_t ctl2 = ReadU64(win, FesPc386Mpu401HostCtlOffset);
	assert(((ctl2 >> 48) & FesPc386Mpu401HostCtlPcmEnableBit) == 0);
	assert(((ctl2 >> 48) & FesPc386Mpu401HostCtlMidiEnableBit) != 0);

	svc.Shutdown();
	assert(ReadU64(win, FesPc386Mpu401HostCtlOffset) == 0);
}

void TestMidiTxRxWrapAndTimestamps()
{
	std::vector<std::uint8_t> win(FesPc386Mpu401WindowBytes, 0);
	Mpu401WindowService svc;
	assert(svc.Init(win.data(), win.size(), 3, false));

	// Push more than TX ring size across multiple polls to verify wrap-around.
	std::uint32_t core_prod = 0;
	std::uint32_t expected_next = 0;
	for (int round = 0; round < 5; ++round) {
		const std::uint32_t batch = 600;
		for (std::uint32_t i = 0; i < batch; ++i) {
			const std::uint32_t slot = core_prod % FesPc386Mpu401TxRingSlots;
			const std::uint64_t ts = 1000ull + core_prod * 13ull;
			const std::uint8_t byte = static_cast<std::uint8_t>(core_prod & 0xffu);
			WriteU64(win, FesPc386Mpu401TxRingOffset + slot * 8u, (ts << 8) | byte);
			++core_prod;
		}
		WriteU64(win, FesPc386Mpu401CoreTxProducedOffset,
			(1ull << 48) | (3ull << 32) | core_prod);

		std::vector<Mpu401TxEvent> got;
		while (svc.PollMidiTx(&got, 128) > 0) {}
		assert(got.size() == batch);
		for (const auto& ev : got) {
			assert(ev.byte == static_cast<std::uint8_t>(expected_next & 0xffu));
			assert(ev.timestamp_clocks == 1000ull + expected_next * 13ull);
			++expected_next;
		}
		assert(ReadU64(win, FesPc386Mpu401HostTxConsumedOffset) == ((3ull << 32) | core_prod));
	}

	// RX push respects free space and advances HostRxProduced.
	std::vector<std::uint8_t> rx(FesPc386Mpu401RxRingSlots + 10, 0x90);
	const std::size_t pushed = svc.PushMidiRx(rx.data(), rx.size());
	assert(pushed == FesPc386Mpu401RxRingSlots);
	assert(svc.PushMidiRx(rx.data(), 1) == 0);
	assert(ReadU64(win, FesPc386Mpu401HostRxProducedOffset) ==
		((3ull << 32) | FesPc386Mpu401RxRingSlots));

	// Simulate core consuming half of RX ring, then push again.
	WriteU64(win, FesPc386Mpu401CoreRxConsumedOffset, (3ull << 32) | 512u);
	assert(svc.PushMidiRx(rx.data(), 1000) == 512u);

	// Stale generation status is ignored.
	WriteU64(win, FesPc386Mpu401CoreStatusOffset, (1ull << 48) | (2ull << 32) | 99u);
	Mpu401Stats st = svc.Stats();
	assert(st.pcm_underruns == 0 && !st.tx_overflow && st.uart_mode);

	// Current generation status is decoded.
	WriteU64(win, FesPc386Mpu401CoreStatusOffset, (3ull << 48) | (3ull << 32) | 42u);
	st = svc.Stats();
	assert(st.pcm_underruns == 42u && st.tx_overflow && st.pcm_active);
	svc.Shutdown();
}

void TestPcmStepAndWrap()
{
	std::vector<std::uint8_t> win(FesPc386Mpu401WindowBytes, 0);
	Mpu401WindowService svc;
	RecordingSink sink;
	assert(svc.Init(win.data(), win.size(), 5, true));

	// Push across full ring wrap with consumer advancing.
	std::uint32_t core_pcm_consumed = 0;
	for (int iter = 0; iter < 150; ++iter) {
		svc.Step(&sink, 512);
		core_pcm_consumed += 256; // 512 frames = 256 words
		WriteU64(win, FesPc386Mpu401CorePcmConsumedOffset,
			(5ull << 32) | core_pcm_consumed);
	}
	const Mpu401Stats st = svc.Stats();
	assert(st.pcm_frames_pushed == 150u * 512u);

	// Check word packing on last written slot before core_pcm_consumed wrapped.
	const std::uint32_t last_word = (core_pcm_consumed - 1u) % FesPc386Mpu401PcmRingWords;
	const std::uint64_t packed = ReadU64(win, FesPc386Mpu401PcmRingOffset + last_word * 8u);
	const auto l0 = static_cast<std::int16_t>(packed & 0xffffu);
	const auto r0 = static_cast<std::int16_t>((packed >> 16) & 0xffffu);
	const auto l1 = static_cast<std::int16_t>((packed >> 32) & 0xffffu);
	const auto r1 = static_cast<std::int16_t>((packed >> 48) & 0xffffu);
	assert(r0 == -l0 && r1 == -l1 && l1 == static_cast<std::int16_t>(l0 + 1));

	svc.Shutdown();
}

void TestPcmLatencyBound()
{
	std::vector<std::uint8_t> win(FesPc386Mpu401WindowBytes, 0);
	Mpu401WindowService svc;
	RecordingSink sink;
	assert(svc.Init(win.data(), win.size(), 9, true));

	// Repeated Step() calls without playback advancing must stop at the target lead.
	for (int iter = 0; iter < 10; ++iter) {
		svc.Step(&sink, Mpu401WindowService::kDefaultMaxPcmFrames);
	}
	assert(svc.Stats().pcm_frames_pushed == Mpu401WindowService::kDefaultTargetPcmFrames);

	// Advance playback by 128 words (256 frames); next Step() refills only that deficit.
	WriteU64(win, FesPc386Mpu401CorePcmConsumedOffset, (9ull << 32) | 128u);
	svc.Step(&sink, Mpu401WindowService::kDefaultMaxPcmFrames);
	assert(svc.Stats().pcm_frames_pushed == Mpu401WindowService::kDefaultTargetPcmFrames + 256u);
	svc.Shutdown();
}

} // namespace

int main()
{
	TestInitAndShutdown();
	TestMidiTxRxWrapAndTimestamps();
	TestPcmStepAndWrap();
	TestPcmLatencyBound();
	std::cout << "mpu401_test PASS\n";
	return 0;
}
