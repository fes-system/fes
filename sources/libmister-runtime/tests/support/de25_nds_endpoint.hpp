// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once
#include "native/de25_nds_loader.hpp"
#include "native/hardware.hpp"
#include "native/sha256.hpp"
#include "native/linux/mmio.hpp"

#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <array>
#include <cassert>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <string>
#include <vector>

namespace mister_test { namespace nds {
using namespace mister;
using namespace mister::native;
using Bytes = std::vector<std::uint8_t>;

inline void Put(Bytes& b, std::size_t offset, std::uint32_t value)
{
	for (unsigned i = 0; i < 4; ++i) b.at(offset + i) = value >> (i*8);
}

inline std::uint32_t Get(const Bytes& b, std::size_t offset)
{
	std::uint32_t result = 0;
	for (unsigned i = 0; i < 4; ++i) result |= std::uint32_t(b.at(offset+i)) << (i*8);
	return result;
}

inline Bytes Guest(unsigned tail)
{
	Bytes data(1024 + tail);
	for (unsigned cpu = 0; cpu < 2; ++cpu) {
		const auto at = 0x200 + cpu*4, dest = cpu ? 0x03800000u : 0x02000000u;
		const auto field = 0x20 + cpu*16;
		Put(data, field, at);
		Put(data, field+4, dest);
		Put(data, field+8, dest);
		Put(data, field+12, 4);
		Put(data, at, 0xeafffffe); // ARM branch to itself
	}
	data.back() = 0xe3;
	return data;
}

inline std::string BackupFile(const std::string& directory, const Bytes& card)
{
	Sha256 hash;
	hash.Update(card.data(), card.size());
	return directory + "/" + Sha256Hex(hash.Final()) + ".bin";
}

inline void WriteFile(const std::string& path, const Bytes& data)
{
	std::ofstream out(path, std::ios::binary);
	out.write(reinterpret_cast<const char*>(data.data()), data.size());
	out.close();
	assert(out);
}

inline Bytes ReadFile(const std::string& path)
{
	std::ifstream in(path, std::ios::binary);
	assert(in);
	return Bytes(std::istreambuf_iterator<char>(in), {});
}

class TestClock final : public Clock {
public:
	std::uint64_t now = 100;
	bool valid = true;
	mutable std::uint64_t ns = 0;
	std::uint64_t step = 0;
	std::string expire_on_create;
	std::uint64_t NowMs() const override
	{
		return !expire_on_create.empty() && access(expire_on_create.c_str(),F_OK) == 0 ? 200 : now;
	}
	std::uint64_t MonotonicNs() const override { return ns += step; }
	bool LocalTime(std::tm* t) const override
	{
		if (!valid) return false;
		t->tm_year = 124; t->tm_mon = 1; t->tm_mday = 29; t->tm_wday = 4;
		t->tm_hour = 17; t->tm_min = 52; t->tm_sec = 45;
		return true;
	}
};

// Independent resource-relative model. Check the exact wire encodings,
// ascending card progress, reserved holes and all padded tail bytes.
class LoaderPort final : public Mmio {
public:
	explicit LoaderPort(TestClock& clock) : clock(clock) { reg[0] = 0x4e445331; reg[2] = 0x10000; }
	TestClock& clock;
	std::array<std::uint32_t,16> reg{};
	Bytes ram = Bytes(0x940000, 0xcc), card = Bytes(0x1000, 0x71);
	unsigned writes = 0, stops = 0, starts = 0, reads = 0;
	bool ready = true, grant = false, window_idle = true, bad_version = false;
	bool running = false, staging = false, fault = false, fail_stop = false, fail_run = false;
	bool ack_fault = false, block_mmio = false, corrupt = false;
	std::uint32_t fail_addr = 0, expire_addr = 0;
	std::uint32_t& cursor() { return reg[6]; }
	std::uint32_t& progress() { return reg[5]; }
	std::uint32_t bytes() const { return reg[3]; }
	bool loaded() { return staging && bytes() && progress() == bytes(); }

	void CheckAccess()
	{
		assert(!running && cursor()%4 == 0);
		const unsigned a = cursor() - 0x40000000;
		if (a >= 0x20000000) {
			assert(a-0x20000000 < bytes());
			return;
		}
		const unsigned sizes[] = {65536, 512, 8192, 262144, 524288, 1048576};
		assert(a < 0x418000 || (a >= 0x430000 && a < 0x435000) ||
			(a >= 0x800000 && a < 0x800000 + sizes[reg[4]&7]) ||
			(a >= 0x900000 && a < 0x940000));
	}

	Error Read32(std::uint32_t offset, std::uint32_t* out) override
	{
		assert(offset < 64 && !(offset&3) && !block_mmio);
		++reads;
		*out = reg[offset/4];
		if (offset == 4) *out = ready | running*2 | fault*4 | loaded()*8 | !running*16 | staging*32;
		if (offset == 8 && bad_version) *out = 0x20000;
		if (offset == 0x2c) *out = (!running) | window_idle*2 | grant*4 | running*8 | fault*16;
		if (offset == 0x1c) {
			CheckAccess();
			if (cursor() == fail_addr) return {ErrorCode::io_failed, "injected read fault", "mmio"};
			if (cursor() >= 0x60000000) {
				const unsigned at = cursor() - 0x60000000;
				*out = Get(card, at);
				for (unsigned i = 0; i < 4; ++i)
					if (at+i >= bytes()) *out |= 0xffu << (8*i);
			} else *out = Get(ram, cursor()-0x40000000);
			if (corrupt) *out ^= 1;
			cursor() += 4;
		}
		return {};
	}

	Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		assert(offset < 64 && !(offset&3) && !block_mmio);
		++writes;
		if (offset == 8) {
			switch (value) {
			case 0x4c4f4144:
				assert(ready && !running && bytes());
				staging = true; progress() = 0; break;
			case 0x52554e21:
				assert(loaded() && grant && !running);
				++starts; running = true; staging = false; progress() = 0;
				if (fail_run) return {ErrorCode::io_failed, "ambiguous RUN", "mmio"};
				break;
			case 0x53544f50:
				++stops;
				if (fail_stop) return {ErrorCode::io_failed, "failed STOP", "mmio"};
				running = staging = false;
				fault = ack_fault;
				break;
			default: assert(false);
			}
		} else if (offset == 0x1c) {
			CheckAccess();
			assert(staging);
			if (cursor() >= 0x60000000) {
				assert(cursor() == 0x60000000 + progress());
				for (unsigned i = 0; i < 4; ++i) {
					const auto b = (value >> (8*i)) & 255;
					if (progress() < bytes()) card[progress()++] = b;
					else assert(b == 255);
				}
			} else Put(ram, cursor()-0x40000000, value);
			if (cursor() == expire_addr) clock.now = 200;
			cursor() += 4;
		} else {
			assert(offset == 12 || offset == 16 || offset == 24 || offset == 32 ||
				offset == 36 || offset == 40 || offset == 48 || offset == 52);
			if (offset == 12 || offset == 16) staging = false;
			reg[offset/4] = value;
		}
		return {};
	}
};

} } // namespace mister_test::nds
