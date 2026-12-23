// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/audio_tap.hpp"

#include <algorithm>
#include <cassert>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>
#include <thread>
#include <vector>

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

// Collects captures the way a stream client does: every payload is appended,
// and a payload is contiguous when its first block follows the last one read.
struct StreamReader {
	std::uint32_t after = 0;
	std::uint32_t gaps = 0;
	std::vector<std::int16_t> left;

	void Append(const mister::CapturedAudioChunk& chunk)
	{
		assert(chunk.pcm.size() == static_cast<std::size_t>(chunk.frames) * 4u);
		assert(chunk.frames <= mister::AudioTap::kRingFrames);
		if (after != 0 && chunk.first_sequence != after + 1) ++gaps;
		after = chunk.sequence;
		const auto* stereo = reinterpret_cast<const std::int16_t*>(chunk.pcm.data());
		for (std::uint32_t i = 0; i < chunk.frames; ++i) left.push_back(stereo[i * 2]);
	}
};

mister::CapturedAudioChunk RampBlock(const char* source, std::uint32_t frames, std::uint32_t first)
{
	mister::CapturedAudioChunk chunk;
	chunk.source = source;
	chunk.frames = frames;
	chunk.monotonic_ns = 1 + first;
	std::vector<std::int16_t> stereo(frames * 2u);
	for (std::uint32_t i = 0; i < frames; ++i)
		stereo[i * 2] = stereo[i * 2 + 1] = static_cast<std::int16_t>(first + i);
	chunk.pcm.assign(reinterpret_cast<const char*>(stereo.data()), stereo.size() * 2u);
	return chunk;
}

void AssertRamp(const std::vector<std::int16_t>& left)
{
	for (std::size_t i = 1; i < left.size(); ++i)
		assert(left[i] == static_cast<std::int16_t>(left[0] + static_cast<std::int64_t>(i)));
}

// Three seconds of ramp in 5.33 ms or 20 ms blocks, read once per 20 ms.
void TestSlowReader(const char* source, std::uint32_t block_frames)
{
	mister::AudioTap tap;
	StreamReader reader;
	constexpr std::uint32_t kReadFrames = 960;
	constexpr std::uint32_t kTotalFrames = 3 * 48000;
	std::uint32_t published = 0;
	for (std::uint32_t now = kReadFrames; now <= kTotalFrames; now += kReadFrames) {
		for (; published + block_frames <= now; published += block_frames)
			tap.PublishForTest(RampBlock(source, block_frames, published));
		mister::CapturedAudioChunk chunk;
		assert(tap.Capture(reader.after, &chunk).ok());
		assert(chunk.source == source);
		reader.Append(chunk);
	}
	assert(reader.gaps == 0 && tap.DroppedChunks() > 0);
	// The first capture starts live, at the newest block.
	const std::uint32_t skipped = (kReadFrames / block_frames - 1) * block_frames;
	assert(reader.left.size() == published - skipped);
	assert(reader.left.front() == static_cast<std::int16_t>(skipped));
	AssertRamp(reader.left);
}

void TestCaptureBatches()
{
	mister::AudioTap tap;
	for (std::uint32_t i = 0; i < 4; ++i) tap.PublishForTest(RampBlock("silence", 960, i * 960));
	for (std::uint32_t i = 0; i < 3; ++i) tap.PublishForTest(RampBlock("pcm1", 256, i * 256));

	// One capture never mixes sources; its timestamp is its first block's.
	mister::CapturedAudioChunk chunk;
	assert(tap.Capture(1, &chunk).ok());
	assert(chunk.source == "silence" && chunk.first_sequence == 2 && chunk.sequence == 4);
	assert(chunk.frames == 3 * 960 && chunk.monotonic_ns == 961);
	assert(tap.Capture(chunk.sequence, &chunk).ok());
	assert(chunk.source == "pcm1" && chunk.first_sequence == 5 && chunk.sequence == 7);
	assert(chunk.frames == 3 * 256 && chunk.monotonic_ns == 1);

	// Nothing new is an error, not a repeat.
	assert(!tap.Capture(chunk.sequence, &chunk).ok());

	// A reader more than a second behind sees the gap, then a full second.
	for (std::uint32_t i = 0; i < 400; ++i) tap.PublishForTest(RampBlock("pcm1", 256, i * 256));
	assert(tap.Capture(7, &chunk).ok());
	assert(chunk.first_sequence > 8 && chunk.sequence == 407);
	assert(chunk.frames <= 48000 && chunk.frames > 48000 - 256);

	// A restarted tap does not reuse sequence numbers.
	tap.Start(nullptr);
	mister::CapturedAudioChunk restarted;
	assert(tap.Capture(407, &restarted).ok());
	assert(restarted.first_sequence > 408);
	tap.Stop();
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

bool WaitForSource(mister::AudioTap* tap, const char* source, mister::CapturedAudioChunk* out);

void WritePcm2Slot(int fd, std::uint32_t seq, bool valid_crc, std::uint32_t channels = 2,
	std::int16_t base_l = 1000, std::int16_t base_r = -2000)
{
	void* map = mmap(nullptr, kPcm1ViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd,
		static_cast<off_t>(kPcm1WindowOffset));
	assert(map != MAP_FAILED);
	auto* words = static_cast<std::uint32_t*>(map);
	std::uint32_t* slot = words + ((seq - 1u) % kPcm1Slots) * (kPcm1SlotBytes / 4);
	__atomic_store_n(slot, 0u, __ATOMIC_SEQ_CST);
	std::int16_t* samples = reinterpret_cast<std::int16_t*>(slot + 16);
	for (std::uint32_t i = 0; i < kPcm2Frames; ++i) {
		samples[i * 2] = static_cast<std::int16_t>(base_l + static_cast<std::int32_t>(i));
		samples[i * 2 + 1] = static_cast<std::int16_t>(base_r - static_cast<std::int32_t>(i));
	}
	slot[1] = kPcm2Magic;
	slot[5] = 48000;
	slot[6] = valid_crc ? Pcm1Crc32(slot + 16, kPcm1Samples / 2) : 0xdeadbeefu;
	slot[7] = channels;
	__atomic_store_n(slot, seq, __ATOMIC_SEQ_CST);
	std::uint32_t* head = words + kPcm1Head / 4;
	head[1] = kPcm2Magic;
	__atomic_store_n(head, seq, __ATOMIC_SEQ_CST);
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

class Pcm1Writer {
public:
	explicit Pcm1Writer(int fd)
	{
		void* map = mmap(nullptr, kPcm1ViewBytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd,
			static_cast<off_t>(kPcm1WindowOffset));
		assert(map != MAP_FAILED);
		words_ = static_cast<std::uint32_t*>(map);
	}
	~Pcm1Writer() { munmap(words_, kPcm1ViewBytes); }

	// Publishes ramp block `sequence` (from 1) as the FPGA does: payload, slot
	// header, then head.
	void Write(std::uint32_t sequence)
	{
		std::uint32_t* slot = words_ + ((sequence - 1) % kPcm1Slots) * (kPcm1SlotBytes / 4);
		__atomic_store_n(slot, 0u, __ATOMIC_SEQ_CST);
		auto* samples = reinterpret_cast<std::int16_t*>(slot + 16);
		for (std::uint32_t i = 0; i < kPcm1Samples; ++i)
			samples[i] = static_cast<std::int16_t>((sequence - 1) * kPcm1Samples + i);
		slot[1] = kPcm1Magic;
		slot[5] = 48000;
		slot[6] = Pcm1Crc32(slot + 16, kPcm1Samples / 2);
		__atomic_store_n(slot, sequence, __ATOMIC_SEQ_CST);
		words_[kPcm1Head / 4 + 1] = kPcm1Magic;
		__atomic_store_n(words_ + kPcm1Head / 4, sequence, __ATOMIC_SEQ_CST);
	}

private:
	std::uint32_t* words_ = nullptr;
};

// The kit's rates through the real PCM1 reader: one block every 5.33 ms, one
// request every 20 ms.
void TestPcm1SlowReader()
{
	const int fd = memfd_create("audio-tap-pcm1-ramp", MFD_CLOEXEC);
	assert(fd >= 0);
	assert(ftruncate(fd, static_cast<off_t>(kPcm1WindowOffset + kPcm1ViewBytes)) == 0);
	Pcm1Writer writer(fd);
	writer.Write(1);
	mister::AudioTap tap;
	tap.UseWindowFdForTest(fd);
	tap.Start(nullptr);
	StreamReader reader;
	mister::CapturedAudioChunk chunk;
	assert(WaitForSource(&tap, "pcm1", &chunk));
	reader.Append(chunk);
	constexpr std::uint32_t kBlocks = 300;
	std::thread producer([&] {
		auto next = std::chrono::steady_clock::now();
		for (std::uint32_t sequence = 2; sequence <= kBlocks; ++sequence) {
			next += std::chrono::microseconds(5333);
			std::this_thread::sleep_until(next);
			writer.Write(sequence);
		}
	});
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
	while (reader.left.size() < kBlocks * kPcm1Samples) {
		assert(std::chrono::steady_clock::now() < deadline);
		std::this_thread::sleep_for(std::chrono::milliseconds(20));
		if (tap.Capture(reader.after, &chunk).ok() && chunk.source == "pcm1") reader.Append(chunk);
	}
	producer.join();
	assert(reader.gaps == 0 && reader.left.size() == kBlocks * kPcm1Samples);
	assert(reader.left.front() == 0);
	AssertRamp(reader.left);

	// The FPGA laps the 64-slot ring: the lost blocks show as a gap.
	for (std::uint32_t sequence = kBlocks + 1; sequence <= kBlocks + 100; ++sequence)
		if (sequence > kBlocks + 36) writer.Write(sequence);
	const std::uint32_t before = reader.after;
	while (reader.gaps == 0) {
		assert(std::chrono::steady_clock::now() < deadline);
		if (tap.Capture(reader.after, &chunk).ok()) reader.Append(chunk);
	}
	assert(reader.after > before);
	tap.Stop();
	close(fd);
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

	assert(second.first_sequence == first.sequence + 1);

	tap.Stop();

	TestSlowReader("pcm1", 256);
	TestSlowReader("fpga_fifo", 960);
	TestSlowReader("silence", 960);
	TestCaptureBatches();

#if defined(__linux__)
	TestPcm1SlowReader();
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
	{
		// Producer drops PCM2 sequence 2 under DDR backpressure and publishes sequence 3.
		// Reader must promptly recover to sequence 3 and mark the gap in first_sequence.
		const int fd = MakePcm2Window(true);
		mister::AudioTap gap;
		gap.UseWindowFdForTest(fd);
		gap.Start(nullptr);
		mister::CapturedAudioChunk c1;
		assert(WaitForSource(&gap, "pcm2", &c1));
		const auto start = std::chrono::steady_clock::now();
		WritePcm2Slot(fd, 3, true, 2, 3000, -4000);
		mister::CapturedAudioChunk c3;
		const auto deadline = start + std::chrono::milliseconds(60);
		bool got_c3 = false;
		std::uint32_t after = c1.sequence;
		while (std::chrono::steady_clock::now() < deadline && !got_c3) {
			if (gap.Capture(after, &c3).ok() && c3.source == "pcm2") {
				got_c3 = true;
			}
		}
		assert(got_c3);
		assert(c3.first_sequence > c1.sequence + 1);
		assert(c3.frames == kPcm2Frames);
		const auto* stereo = reinterpret_cast<const std::int16_t*>(c3.pcm.data());
		assert(stereo[0] == 3000 && stereo[1] == -4000);
		assert(stereo[(kPcm2Frames - 1) * 2] == static_cast<std::int16_t>(3000 + kPcm2Frames - 1));
		assert(stereo[(kPcm2Frames - 1) * 2 + 1] == static_cast<std::int16_t>(-4000 - static_cast<std::int32_t>(kPcm2Frames - 1)));
		gap.Stop();
		close(fd);
	}
#endif

	std::puts("audio_tap_test: all checks passed");
	return 0;
}
