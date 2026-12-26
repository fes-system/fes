// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/atapi_cd_service.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_pc386_atapi_cd.hpp"

#include <atomic>
#include <cassert>
#include <chrono>
#include <cstring>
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
	int unmaps = 0;
	int revokes = 0;
	int closes = 0;

	explicit FakeWindowOperations(std::size_t size) : memory(size, 0) {}

	Error Grant(std::uint64_t, std::uint64_t bytes, int* fd) override
	{
		++grants;
		if (bytes > memory.size()) return {ErrorCode::io_failed, "out of range"};
		*fd = 99;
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

	Error Clean(int, std::uint64_t, std::uint32_t, std::uint32_t, std::uint32_t) override
	{
		return {};
	}

	Error Revoke(int) override
	{
		++revokes;
		return {};
	}

	Error Duplicate(int fd, int* copy) override
	{
		*copy = fd;
		return {};
	}

	void Close(int) override { ++closes; }
};

std::uint64_t ReadLe64(const std::uint8_t* base, std::size_t off)
{
	std::uint64_t v = 0;
	std::memcpy(&v, base + off, sizeof(v));
	return v;
}

void WriteLe64(std::uint8_t* base, std::size_t off, std::uint64_t v)
{
	std::memcpy(base + off, &v, sizeof(v));
}

void SendPacket(std::uint8_t* base, std::uint32_t seq, const std::uint8_t cdb[12], std::uint16_t bcl = 2048)
{
	std::uint64_t lo = 0, hi = 0;
	for (int i = 0; i < 8; ++i) lo |= static_cast<std::uint64_t>(cdb[i]) << (i * 8);
	for (int i = 0; i < 4; ++i) hi |= static_cast<std::uint64_t>(cdb[8 + i]) << (i * 8);
	WriteLe64(base, FesPc386AtapiCdRequestOffset + 8, lo);
	WriteLe64(base, FesPc386AtapiCdRequestOffset + 16, hi);
	std::atomic_thread_fence(std::memory_order_release);
	const std::uint64_t w0 = static_cast<std::uint64_t>(seq) |
		(static_cast<std::uint64_t>(bcl) << 32);
	WriteLe64(base, FesPc386AtapiCdRequestOffset, w0);
}

bool WaitFinal(const std::uint8_t* base, std::uint32_t seq, std::uint64_t* final_w0)
{
	for (int i = 0; i < 2000; ++i) {
		const std::uint64_t w0 = ReadLe64(base, FesPc386AtapiCdFinalOffset);
		if (static_cast<std::uint32_t>(w0) == seq) {
			if (final_w0) *final_w0 = w0;
			return true;
		}
		std::this_thread::sleep_for(std::chrono::microseconds(200));
	}
	return false;
}

std::vector<std::uint8_t> MakeIso(std::uint32_t sectors, std::uint8_t tag)
{
	std::vector<std::uint8_t> iso(std::size_t(sectors) * 2048u, 0);
	for (std::uint32_t lba = 0; lba < sectors; ++lba) {
		iso[std::size_t(lba) * 2048u] = tag;
		iso[std::size_t(lba) * 2048u + 1] = static_cast<std::uint8_t>(lba & 0xffu);
	}
	return iso;
}

void TestServiceLifecycleAndGuestLock()
{
	FakeWindowOperations ops(FesComputerAtapiCdWindowBytes);
	DiskWindow window(ops);
	AtapiCdService service;

	auto disc1 = AtapiCdDisc::FromIsoBytes(MakeIso(4, 0x11));
	const Error start_err = service.Start(&window, std::move(disc1));
	assert(start_err.ok());
	assert(ops.rw_nc_grants == 1);
	assert(ops.grants == 1);
	assert(service.Running());
	assert(service.HasDisc());
	assert(!service.IsLocked());

	std::uint8_t* const ctrl = ops.memory.data();
	const std::uint64_t host0 = ReadLe64(ctrl, FesPc386AtapiCdHostStatusOffset);
	assert(static_cast<std::uint32_t>(host0) == FesPc386AtapiCdMagic);
	assert(((host0 >> 32) & FesPc386AtapiCdMediaPresentBit) != 0);

	// 1. First command after initial disc insertion reports UNIT ATTENTION (06/28/00).
	std::uint8_t init_tur_cdb[12] = {};
	SendPacket(ctrl, 1, init_tur_cdb);
	std::uint64_t fw0 = 0;
	assert(WaitFinal(ctrl, 1, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusCheck);
	assert(((fw0 >> 40) & 0x0fu) == 0x06);

	// 2. Test READ(10) on LBA 2.
	std::uint8_t read_cdb[12] = {0x28, 0, 0, 0, 0, 2, 0, 0, 1, 0, 0, 0};
	SendPacket(ctrl, 2, read_cdb);
	assert(WaitFinal(ctrl, 2, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusGood);
	const std::uint8_t* ring = ctrl + (FesPc386AtapiCdRingOffset - FesPc386AtapiCdControlOffset);
	assert(ring[0] == 0x11 && ring[1] == 0x02);

	// 3. Guest locks medium via PREVENT/ALLOW MEDIUM REMOVAL (1Eh, byte 4 bit 0 = 1).
	std::uint8_t lock_cdb[12] = {0x1e, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0};
	SendPacket(ctrl, 3, lock_cdb);
	assert(WaitFinal(ctrl, 3, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusGood);
	// Poll cache updates synchronously via EjectDisc failure check.
	const Error lock_eject = service.EjectDisc(false);
	assert(lock_eject.code == ErrorCode::busy);
	assert(service.IsLocked());
	const Error lock_swap = service.InsertDisc(AtapiCdDisc::FromIsoBytes(MakeIso(2, 0x22)), false);
	assert(lock_swap.code == ErrorCode::busy);

	// 4. Guest unlocks medium -> Eject and Insert succeed cleanly.
	std::uint8_t unlock_cdb[12] = {0x1e, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0};
	SendPacket(ctrl, 4, unlock_cdb);
	assert(WaitFinal(ctrl, 4, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusGood);

	assert(service.EjectDisc(false).ok());
	assert(!service.HasDisc());
	assert(service.InsertDisc(AtapiCdDisc::FromIsoBytes(MakeIso(2, 0x33)), false).ok());
	assert(service.HasDisc());

	// 5. First command after hot-insert reports UNIT ATTENTION (06/28/00), then READ(10) reads new disc.
	std::uint8_t tur_cdb[12] = {};
	SendPacket(ctrl, 5, tur_cdb);
	assert(WaitFinal(ctrl, 5, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusCheck);
	assert(((fw0 >> 40) & 0x0fu) == 0x06);

	std::uint8_t read0_cdb[12] = {0x28, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0};
	SendPacket(ctrl, 6, read0_cdb);
	assert(WaitFinal(ctrl, 6, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusGood);
	const std::uint64_t cons_w = static_cast<std::uint64_t>(6) << 32 | 2048u;
	WriteLe64(ctrl, FesPc386AtapiCdConsumedOffset, cons_w);
	(void)cons_w;

	assert(service.Stats().command_count >= 6);
	service.Stop();
	assert(!service.Running());
	assert(ops.unmaps == 1);
	assert(ops.revokes == 1);
	assert(ops.closes == 1);
}

void TestServiceCddaStopBeforeEject()
{
	FakeWindowOperations ops(FesComputerAtapiCdWindowBytes);
	DiskWindow window(ops);
	AtapiCdService service;

	std::vector<std::uint8_t> audio(20u * 2352u, 0x55);
	AtapiCdTrack atr;
	atr.number = 1; atr.control = 0x10; atr.sector_size = 2352; atr.is_audio = true;
	atr.start_lba = 0; atr.end_lba = 20;
	assert(service.Start(&window, AtapiCdDisc::FromMemoryFiles({audio}, {atr}, 20)).ok());

	std::uint8_t* const ctrl = ops.memory.data();
	std::uint8_t tur[12] = {};
	SendPacket(ctrl, 1, tur);
	std::uint64_t fw0 = 0;
	assert(WaitFinal(ctrl, 1, &fw0));

	std::uint8_t play10[12] = {0x45, 0, 0, 0, 0, 0, 0, 0, 10, 0};
	SendPacket(ctrl, 2, play10);
	assert(WaitFinal(ctrl, 2, &fw0));
	assert(((fw0 >> 32) & 0xffu) == FesPc386AtapiCdStatusGood);

	// Wait until worker publishes CddaCtl PlayBit=1.
	std::uint16_t gen = 0;
	for (int i = 0; i < 1000; ++i) {
		const std::uint64_t ctl = ReadLe64(ctrl, FesPc386AtapiCdCddaCtlOffset);
		if (ctl & FesPc386AtapiCdCddaCtlPlayBit) {
			gen = static_cast<std::uint16_t>((ctl >> 32) & 0xffffu);
			break;
		}
		std::this_thread::sleep_for(std::chrono::microseconds(200));
	}
	assert(gen == 1);

	// Simulated RTL watcher models pc386_cdda's startup ack + STOP handshake:
	// while !play_active it only adopts a PlayBit=1 generation (publishing IdleBit=0),
	// and only acknowledges PlayBit=0 -> IdleBit=1 once active.
	std::atomic<bool> stop_watcher{false};
	std::thread rtl([&]() {
		bool play_active = false;
		std::uint16_t active_gen = 0;
		while (!stop_watcher.load()) {
			const std::uint64_t ctl = ReadLe64(ctrl, FesPc386AtapiCdCddaCtlOffset);
			const bool play = (ctl & FesPc386AtapiCdCddaCtlPlayBit) != 0;
			const std::uint16_t g = static_cast<std::uint16_t>((ctl >> 32) & 0xffffu);
			if (!play_active && play && g != 0 && g != active_gen) {
				active_gen = g;
				play_active = true;
				WriteLe64(ctrl, FesPc386AtapiCdCddaStatusOffset, std::uint64_t(g) << 32);
			} else if (play_active && !play && g == active_gen) {
				play_active = false;
				WriteLe64(ctrl, FesPc386AtapiCdCddaStatusOffset,
					(std::uint64_t(g) << 32) | (std::uint64_t(FesPc386AtapiCdCddaStatusIdleBit) << 48));
			}
			std::this_thread::sleep_for(std::chrono::microseconds(100));
		}
	});

	assert(service.EjectDisc(false).ok());
	assert(!service.HasDisc());
	stop_watcher.store(true);
	rtl.join();
	service.Stop();
}

void TestDelayLog()
{
	using Clock = AtapiCdDelayLog::Clock;
	const auto at = [](unsigned ms) { return Clock::time_point(std::chrono::milliseconds(ms)); };
	AtapiCdDelayLog log(100);
	AtapiCdDelayLog::Delay delay;

	log.Note(99, 0xbe, 1);
	assert(!log.Take(at(0), false, &delay));

	log.Note(300, 0xbe, 2);
	log.Note(200, 0x28, 1);
	assert(log.Take(at(0), false, &delay));
	assert(delay.us == 300 && delay.count == 2 && delay.opcode == 0xbe && delay.lba == 2);
	assert(!log.Take(at(0), true, &delay));

	// The next report waits for the interval, unless the worker is ending.
	log.Note(150, 0x28, 1);
	assert(!log.Take(at(4999), false, &delay));
	assert(log.Take(at(5000), false, &delay));
	assert(delay.us == 150 && delay.count == 1 && delay.opcode == 0x28 && delay.lba == 1);
	log.Note(120, 0xbe, 2);
	assert(log.Take(at(5001), true, &delay));
	assert(delay.us == 120);
}

} // namespace

int main()
{
	TestDelayLog();
	TestServiceLifecycleAndGuestLock();
	TestServiceCddaStopBeforeEject();
	return 0;
}
