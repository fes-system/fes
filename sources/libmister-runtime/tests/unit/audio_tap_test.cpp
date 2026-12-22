// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/audio_tap.hpp"

#include <cassert>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>
#include <thread>

#if defined(__linux__)
#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>
#endif

namespace {

constexpr std::uint32_t kPcm1Slots = 64;
constexpr std::uint32_t kPcm1SlotBytes = 1024;
constexpr std::uint32_t kPcm1Samples = 256;
constexpr std::uint32_t kPcm2Frames = 128;
constexpr std::uint32_t kPcm1Head = kPcm1Slots * kPcm1SlotBytes;
constexpr std::size_t kPcm1ViewBytes = kPcm1Head + 4096;
constexpr std::uint64_t kPcm1WindowOffset = 0x01005000ull;
constexpr std::uint32_t kPcm1Magic = 0x314d4350u;
constexpr std::uint32_t kPcm2Magic = 0x324d4350u;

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

#if defined(__linux__)
int MakePcm1Window(bool valid_crc)
{
	const int fd = memfd_create("audio-tap-pcm1", MFD_CLOEXEC);
	assert(fd >= 0);
	const off_t bytes = static_cast<off_t>(kPcm1WindowOffset + kPcm1ViewBytes);
	assert(ftruncate(fd, bytes) == 0);
	void* map = mmap(nullptr, kPcm1ViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd,
		static_cast<off_t>(kPcm1WindowOffset));
	assert(map != MAP_FAILED);
	auto* words = static_cast<std::uint32_t*>(map);
	std::uint32_t* slot = words;
	std::int16_t* samples = reinterpret_cast<std::int16_t*>(slot + 16);
	for (std::uint32_t i = 0; i < kPcm1Samples; ++i)
		samples[i] = static_cast<std::int16_t>(1000 + i);
	slot[0] = 1;
	slot[1] = kPcm1Magic;
	slot[5] = 48000;
	slot[6] = valid_crc ? Pcm1Crc32(slot + 16, kPcm1Samples / 2) : 0xdeadbeefu;
	std::uint32_t* head = words + kPcm1Head / 4;
	head[0] = 1;
	head[1] = kPcm1Magic;
	assert(munmap(map, kPcm1ViewBytes) == 0);
	return fd;
}

void WritePcm2Slot(int fd, std::uint32_t seq, bool valid_crc, std::uint32_t channels = 2)
{
	void* map = mmap(nullptr, kPcm1ViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd,
		static_cast<off_t>(kPcm1WindowOffset));
	assert(map != MAP_FAILED);
	auto* words = static_cast<std::uint32_t*>(map);
	std::uint32_t* slot = words + ((seq - 1u) % kPcm1Slots) * (kPcm1SlotBytes / 4);
	std::int16_t* samples = reinterpret_cast<std::int16_t*>(slot + 16);
	for (std::uint32_t i = 0; i < kPcm2Frames; ++i) {
		samples[i * 2] = static_cast<std::int16_t>(1000 + i);
		samples[i * 2 + 1] = static_cast<std::int16_t>(-2000 - static_cast<std::int32_t>(i));
	}
	slot[0] = seq;
	slot[1] = kPcm2Magic;
	slot[5] = 48000;
	slot[6] = valid_crc ? Pcm1Crc32(slot + 16, kPcm1Samples / 2) : 0xdeadbeefu;
	slot[7] = channels;
	std::uint32_t* head = words + kPcm1Head / 4;
	head[0] = seq;
	head[1] = kPcm2Magic;
	assert(munmap(map, kPcm1ViewBytes) == 0);
}

int MakePcm2Window(bool valid_crc, std::uint32_t channels = 2)
{
	const int fd = memfd_create("audio-tap-pcm2", MFD_CLOEXEC);
	assert(fd >= 0);
	const off_t bytes = static_cast<off_t>(kPcm1WindowOffset + kPcm1ViewBytes);
	assert(ftruncate(fd, bytes) == 0);
	WritePcm2Slot(fd, 1, valid_crc, channels);
	return fd;
}

bool WaitForSource(mister::AudioTap* tap, const char* source, mister::CapturedAudioChunk* out)
{
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(500);
	std::uint32_t after = 0;
	while (std::chrono::steady_clock::now() < deadline) {
		mister::CapturedAudioChunk chunk;
		if (tap->Capture(after, &chunk).ok()) {
			after = chunk.sequence;
			if (chunk.source == source) {
				*out = chunk;
				return true;
			}
		}
	}
	return false;
}
#endif

} // namespace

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

#if defined(__linux__)
	{
		const int fd = MakePcm1Window(true);
		mister::AudioTap live;
		live.UseWindowFdForTest(fd);
		live.Start(nullptr);
		mister::CapturedAudioChunk chunk;
		assert(WaitForSource(&live, "pcm1", &chunk));
		assert(chunk.frames == kPcm1Samples);
		assert(chunk.pcm.size() == kPcm1Samples * 4u);
		const auto* stereo = reinterpret_cast<const std::int16_t*>(chunk.pcm.data());
		assert(stereo[0] == 1000 && stereo[1] == 1000);
		assert(stereo[2] == 1001 && stereo[3] == 1001);
		live.Stop();
		close(fd);
	}
	{
		const int fd = MakePcm1Window(false);
		mister::AudioTap bad;
		bad.UseWindowFdForTest(fd);
		bad.Start(nullptr);
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(200);
		std::uint32_t after = 0;
		bool saw_silence = false;
		while (std::chrono::steady_clock::now() < deadline) {
			mister::CapturedAudioChunk chunk;
			if (!bad.Capture(after, &chunk).ok()) continue;
			after = chunk.sequence;
			assert(chunk.source != "pcm1");
			if (chunk.source == "silence") saw_silence = true;
		}
		assert(saw_silence);
		bad.Stop();
		close(fd);
	}
	{
		const int fd = MakePcm2Window(true);
		mister::AudioTap live;
		live.UseWindowFdForTest(fd);
		live.Start(nullptr);
		mister::CapturedAudioChunk chunk;
		assert(WaitForSource(&live, "pcm2", &chunk));
		assert(chunk.frames == kPcm2Frames);
		assert(chunk.pcm.size() == kPcm2Frames * 4u);
		const auto* stereo = reinterpret_cast<const std::int16_t*>(chunk.pcm.data());
		for (std::uint32_t i = 0; i < kPcm2Frames; ++i) {
			assert(stereo[i * 2] == static_cast<std::int16_t>(1000 + i));
			assert(stereo[i * 2 + 1] == static_cast<std::int16_t>(-2000 - static_cast<std::int32_t>(i)));
		}
		live.Stop();
		close(fd);
	}
	for (int bad_case = 0; bad_case < 2; ++bad_case) {
		const int fd = bad_case == 0 ? MakePcm2Window(false, 2) : MakePcm2Window(true, 1);
		mister::AudioTap bad;
		bad.UseWindowFdForTest(fd);
		bad.Start(nullptr);
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(200);
		std::uint32_t after = 0;
		bool saw_silence = false;
		while (std::chrono::steady_clock::now() < deadline) {
			mister::CapturedAudioChunk chunk;
			if (!bad.Capture(after, &chunk).ok()) continue;
			after = chunk.sequence;
			assert(chunk.source != "pcm2");
			if (chunk.source == "silence") saw_silence = true;
		}
		assert(saw_silence);
		bad.Stop();
		close(fd);
	}
	{
		const int fd = MakePcm1Window(true);
		mister::AudioTap sw;
		sw.UseWindowFdForTest(fd);
		sw.Start(nullptr);
		mister::CapturedAudioChunk c1;
		assert(WaitForSource(&sw, "pcm1", &c1));
		// Switch magic from PCM1 to PCM2 keeping sequence == 1.
		WritePcm2Slot(fd, 1, true, 2);
		mister::CapturedAudioChunk c2;
		assert(WaitForSource(&sw, "pcm2", &c2));
		assert(c2.frames == kPcm2Frames);
		assert(c2.pcm.size() == kPcm2Frames * 4u);
		const auto* stereo = reinterpret_cast<const std::int16_t*>(c2.pcm.data());
		assert(stereo[0] == 1000 && stereo[1] == -2000);
		assert(stereo[(kPcm2Frames - 1) * 2] == static_cast<std::int16_t>(1000 + kPcm2Frames - 1));
		assert(stereo[(kPcm2Frames - 1) * 2 + 1] == static_cast<std::int16_t>(-2000 - static_cast<std::int32_t>(kPcm2Frames - 1)));
		sw.Stop();
		close(fd);
	}
#endif

	std::puts("audio_tap_test: all checks passed");
	return 0;
}
