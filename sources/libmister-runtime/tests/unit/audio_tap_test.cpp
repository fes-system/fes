// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/audio_tap.hpp"

#include <cassert>
#include <chrono>
#include <cstdio>
#include <string>
#include <thread>

int main()
{
	mister::AudioTap tap;
	tap.Start(nullptr);

	mister::CapturedAudioChunk first;
	assert(tap.Capture(0, &first).ok());
	assert(first.sample_rate == 48000);
	assert(first.channels == 2);
	assert(first.frames > 0);
	assert(first.pcm.size() == static_cast<std::size_t>(first.frames) * 4u);
	assert(first.sequence != 0);
	assert(first.monotonic_ns != 0);
	assert(first.source == "silence");

	mister::CapturedAudioChunk second;
	assert(tap.Capture(first.sequence, &second).ok());
	assert(second.sequence != first.sequence);
	assert(second.monotonic_ns >= first.monotonic_ns);

	// Slow subscriber: publish more chunks than the ring holds. Capture must
	// still return promptly with a newer chunk rather than blocking forever.
	mister::AudioTap drop;
	for (std::uint32_t i = 0; i < mister::AudioTap::kRingChunks + 8; ++i) {
		mister::CapturedAudioChunk chunk;
		chunk.source = "silence";
		chunk.frames = 4;
		chunk.pcm.assign(16, static_cast<char>(i + 1));
		chunk.monotonic_ns = 1000 + i;
		drop.PublishForTest(chunk);
	}
	assert(drop.DroppedChunks() >= 1);
	mister::CapturedAudioChunk skipped;
	const auto started = std::chrono::steady_clock::now();
	assert(drop.Capture(1, &skipped).ok());
	const auto elapsed = std::chrono::steady_clock::now() - started;
	assert(elapsed < std::chrono::milliseconds(50));
	assert(skipped.sequence > 1);
	assert(!skipped.pcm.empty());

	tap.Stop();
	drop.Stop();
	std::puts("audio_tap_test: all checks passed");
	return 0;
}
