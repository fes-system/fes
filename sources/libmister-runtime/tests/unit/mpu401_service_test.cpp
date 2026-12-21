// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mpu401_service.hpp"

#include <atomic>
#include <cassert>
#include <chrono>
#include <cstring>
#include <iostream>
#include <thread>
#include <vector>

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

namespace {

class FakeWindowOperations final : public MenuWindowOperations {
public:
	std::vector<std::uint8_t> memory;
	int grants = 0;
	int rw_nc_grants = 0;
	std::uint64_t last_offset = 0;
	std::uint64_t last_bytes = 0;
	int unmaps = 0;
	int revokes = 0;
	int closes = 0;

	explicit FakeWindowOperations(std::size_t size) : memory(size, 0) {}

	Error Grant(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		++grants;
		last_offset = offset;
		last_bytes = bytes;
		if (bytes > memory.size()) return {ErrorCode::io_failed, "out of range"};
		*fd = 77;
		return {};
	}

	Error GrantReadWriteNc(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		++rw_nc_grants;
		return Grant(offset, bytes, fd);
	}

	Error Map(int, std::size_t bytes, void** mapping) override
	{
		if (bytes > memory.size()) return {ErrorCode::io_failed, "out of range"};
		*mapping = memory.data();
		return {};
	}

	void Unmap(void*, std::size_t) override { ++unmaps; }
	Error Clean(int, std::uint64_t, std::uint32_t, std::uint32_t, std::uint32_t) override { return {}; }
	Error Revoke(int) override { ++revokes; return {}; }
	Error Duplicate(int fd, int* copy) override { *copy = fd; return {}; }
	void Close(int) override { ++closes; }
};

struct CountingSink final : public Mpu401Sink {
	std::atomic<int> rx_events{0};
	std::atomic<int> pcm_calls{0};
	std::uint8_t last_byte = 0;
	std::uint64_t last_ts = 0;

	void Reset() override {}
	void OnMidiTx(const Mpu401TxEvent& ev) override
	{
		last_byte = ev.byte;
		last_ts = ev.timestamp_clocks;
		rx_events.fetch_add(1);
	}
	bool HasAudio() const override { return true; }
	std::size_t RenderPcm(std::int16_t* out_lr, std::size_t frame_count) override
	{
		std::memset(out_lr, 0, frame_count * 2u * sizeof(std::int16_t));
		pcm_calls.fetch_add(1);
		return frame_count;
	}
};

std::uint64_t ReadLe64(const std::uint8_t* base, std::size_t off)
{
	std::uint64_t v = 0;
	std::memcpy(&v, base + off, 8);
	return v;
}

void WriteLe64(std::uint8_t* base, std::size_t off, std::uint64_t v)
{
	std::memcpy(base + off, &v, 8);
}

} // namespace

int main()
{
	FakeWindowOperations ops(FesPc386Mpu401WindowBytes);
	DiskWindow win(ops);
	Mpu401Service service;

	auto sink = std::unique_ptr<CountingSink>(new CountingSink);
	CountingSink* sink_ptr = sink.get();

	assert(!service.Start(nullptr).ok());
	assert(service.Start(&win, std::move(sink)).ok());
	assert(service.Running());
	assert(ops.rw_nc_grants == 1);
	assert(ops.last_offset == FesPc386Mpu401WindowOffset);
	assert(ops.last_bytes == FesPc386Mpu401WindowBytes);

	const std::uint64_t ctl = ReadLe64(ops.memory.data(), FesPc386Mpu401HostCtlOffset);
	assert((ctl & 0xffffffffu) == FesPc386Mpu401Magic);
	const auto gen = static_cast<std::uint16_t>(ctl >> 32);
	assert(gen != 0);
	assert(((ctl >> 48) & FesPc386Mpu401HostCtlMidiEnableBit) != 0);
	assert(((ctl >> 48) & FesPc386Mpu401HostCtlPcmEnableBit) != 0);

	// Publish one MIDI TX byte into the ring and wait for worker thread to consume it.
	WriteLe64(ops.memory.data(), FesPc386Mpu401TxRingOffset, (0x1234ull << 8) | 0x90ull);
	WriteLe64(ops.memory.data(), FesPc386Mpu401CoreTxProducedOffset,
		(1ull << 48) | (static_cast<std::uint64_t>(gen) << 32) | 1ull);

	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
	while (sink_ptr->rx_events.load() < 1 && std::chrono::steady_clock::now() < deadline) {
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
	assert(sink_ptr->rx_events.load() == 1);
	assert(sink_ptr->pcm_calls.load() >= 1);

	service.Stop();
	assert(!service.Running());
	assert(ReadLe64(ops.memory.data(), FesPc386Mpu401HostCtlOffset) == 0);
	assert(ops.unmaps == 1 && ops.revokes == 1 && ops.closes == 1);

	// Restart increments generation cleanly and works with nullptr sink (NullMpu401Sink).
	assert(service.Start(&win, nullptr).ok());
	const std::uint64_t ctl2 = ReadLe64(ops.memory.data(), FesPc386Mpu401HostCtlOffset);
	assert(static_cast<std::uint16_t>(ctl2 >> 32) == static_cast<std::uint16_t>(gen + 1));
	assert(((ctl2 >> 48) & FesPc386Mpu401HostCtlPcmEnableBit) == 0);
	service.Stop();
	assert(ReadLe64(ops.memory.data(), FesPc386Mpu401HostCtlOffset) == 0);

	std::cout << "mpu401_service_test PASS\n";
	return 0;
}
