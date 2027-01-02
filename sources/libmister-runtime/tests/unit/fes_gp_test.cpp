// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "fake_mmio.hpp"
#include "fes_computer_endpoint.hpp"
#include "native/core_package.hpp"
#include "native/fes_gp.hpp"
#include "native/generated/de10_nano.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/linux/de25_computer_mmio.hpp"
#include "de25_standard_descriptor.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "de25_computer_endpoint.hpp"
#include "native/hardware.hpp"
#include "native/artifacts.hpp"

#include <assert.h>
#include <stdio.h>
#include <unistd.h>
#include <stdlib.h>

#include <cstdint>
#include <fstream>
#include <initializer_list>
#include <map>
#include <regex>
#include <string>
#include <vector>

namespace {

using namespace mister::native::generated;

class TickClock final : public mister::native::Clock {
public:
	explicit TickClock(std::uint64_t now = 0) : now_(now) {}
	std::uint64_t NowMs() const override { return now_++; }
	mutable std::uint64_t now_;
};

class ScriptClock final : public mister::native::Clock {
public:
	explicit ScriptClock(std::vector<std::uint64_t> values) : values_(std::move(values))
	{
		assert(!values_.empty());
	}
	std::uint64_t NowMs() const override
	{
		const std::size_t selected = std::min(index_, values_.size() - 1);
		++index_;
		return values_[selected];
	}
	mutable std::size_t index_ = 0;
	std::vector<std::uint64_t> values_;
};

// Each millisecond value is returned `copies` times, then time advances by 1.
// copies > 1 is the production SteadyClock shape: back-to-back samples often
// share one truncated millisecond.
class PlateauClock final : public mister::native::Clock {
public:
	explicit PlateauClock(int copies, std::uint64_t start = 1000)
		: copies_(copies), left_(copies), now_(start)
	{
		assert(copies_ > 0);
	}
	std::uint64_t NowMs() const override
	{
		const std::uint64_t sample = now_;
		if (--left_ <= 0) {
			left_ = copies_;
			++now_;
		}
		return sample;
	}
	int copies_;
	mutable int left_;
	mutable std::uint64_t now_;
};

// Advances once per sample until `ceiling`, then stays there.
class CeilingClock final : public mister::native::Clock {
public:
	explicit CeilingClock(std::uint64_t ceiling) : ceiling_(ceiling) {}
	std::uint64_t NowMs() const override
	{
		const std::uint64_t sample = now_;
		if (now_ < ceiling_) ++now_;
		return sample;
	}
	std::uint64_t ceiling_;
	mutable std::uint64_t now_ = 0;
};

struct GoldenExchange {
	std::string name;
	std::uint32_t settled;
	std::uint32_t toggled;
	std::uint32_t gpi;
	std::uint16_t data;
};

std::string ReadFile(const char* path)
{
	std::ifstream input(path, std::ios::binary);
	assert(input.good());
	return std::string(std::istreambuf_iterator<char>(input),
		std::istreambuf_iterator<char>());
}

std::vector<GoldenExchange> ReadGolden(std::string* build_id)
{
	const std::string source = ReadFile("tests/fixtures/fes-gp-v1/exchanges.json");
	std::smatch match;
	assert(std::regex_search(source, match,
		std::regex("\\\"initial_request_toggle\\\"[[:space:]]*:[[:space:]]*false")));
	assert(std::regex_search(source, match,
		std::regex("\\\"build_id\\\"[[:space:]]*:[[:space:]]*\\\"([0-9a-f]{32})\\\"")));
	*build_id = match[1].str();
	const std::regex row(
		"\\{\\\"name\\\":\\\"([^\\\"]+)\\\",\\\"gpo\\\":\\[([0-9]+),([0-9]+)\\],"
		"\\\"gpi\\\":([0-9]+),\\\"data\\\":([0-9]+)\\}");
	std::vector<GoldenExchange> result;
	for (std::sregex_iterator it(source.begin(), source.end(), row), end;
		it != end; ++it) {
		result.push_back({(*it)[1].str(),
			static_cast<std::uint32_t>(std::stoul((*it)[2].str())),
			static_cast<std::uint32_t>(std::stoul((*it)[3].str())),
			static_cast<std::uint32_t>(std::stoul((*it)[4].str())),
			static_cast<std::uint16_t>(std::stoul((*it)[5].str()))});
	}
	assert(result.size() == 22);
	return result;
}

void PushCompleted(mister_test::FakeMmio* mmio, bool toggle,
	std::uint16_t response, bool failed = false)
{
	const std::uint32_t final = FesGpSignature |
		(toggle ? FesGpAckMask : 0u) |
		(failed ? FesGpErrorMask : 0u) | response;
	const std::uint32_t stale = (final & ~FesGpAckMask) |
		(toggle ? 0u : FesGpAckMask);
	mmio->PushRead(kSpiGpiAddress, stale);
	mmio->PushRead(kSpiGpiAddress, final);
	mmio->PushRead(kSpiGpiAddress, final);
	mmio->PushRead(kSpiGpiAddress, final);
}

mister::native::CoreDescriptor Descriptor(const std::string& build_id)
{
	mister::native::CoreDescriptor descriptor;
	descriptor.core.id = "fes.pong";
	descriptor.abi = {FesGpABIID, FesGpABIMajor, FesGpABIMinor};
	descriptor.interfaces.push_back({FesGpInterfaceGamepadID,
		FesGpInterfaceGamepadMajor, FesGpInterfaceGamepadMinor, true});
	descriptor.interfaces.push_back({FesGpInterfaceVideoFixed720p60ID,
		FesGpInterfaceVideoFixed720p60Major,
		FesGpInterfaceVideoFixed720p60Minor, true});
	descriptor.build.id = build_id;
	return descriptor;
}

std::vector<std::uint16_t> IdentityWords(const std::string& build_id)
{
	std::vector<std::uint16_t> words(FesGpIdentityWordCount);
	words[FesGpIdentityMagic0Index] = static_cast<std::uint16_t>(FesGpIdentityMagic0);
	words[FesGpIdentityMagic1Index] = static_cast<std::uint16_t>(FesGpIdentityMagic1);
	words[FesGpIdentityTransportMajorIndex] =
		static_cast<std::uint16_t>(FesGpTransportMajor);
	words[FesGpIdentityTransportMinorIndex] =
		static_cast<std::uint16_t>(FesGpTransportMinor);
	words[FesGpIdentityAbiTagIndex] = static_cast<std::uint16_t>(FesGpAbiTag);
	words[FesGpIdentityAbiMajorIndex] = static_cast<std::uint16_t>(FesGpAbiMajor);
	words[FesGpIdentityAbiMinorIndex] = static_cast<std::uint16_t>(FesGpAbiMinor);
	words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
		FesGpCapabilityGamepad | FesGpCapabilityVideoFixed720p60);
	std::size_t word = FesGpIdentityBuildIDStartIndex;
	for (std::size_t offset = 0; offset < build_id.size(); offset += 4) {
		const unsigned first = static_cast<unsigned>(std::stoul(
			build_id.substr(offset, 2), nullptr, 16));
		const unsigned second = static_cast<unsigned>(std::stoul(
			build_id.substr(offset + 2, 2), nullptr, 16));
		assert(word < words.size());
		words[word++] = static_cast<std::uint16_t>(first | (second << 8));
	}
	assert(word == FesGpIdentityWordCount);
	return words;
}

void ScriptIdentity(mister_test::FakeMmio* mmio,
	const std::vector<std::uint16_t>& words)
{
	bool toggle = false;
	for (std::uint16_t word : words) {
		toggle = !toggle;
		PushCompleted(mmio, toggle, word);
	}
}

void TestReplaysSharedGoldenExchangeSequence()
{
	std::string build_id;
	const std::vector<GoldenExchange> golden = ReadGolden(&build_id);
	assert(build_id == "00112233445566778899aabbccddeeff");
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	for (const GoldenExchange& exchange : golden) {
		const bool toggle = (exchange.gpi & FesGpAckMask) != 0;
		const std::uint32_t stale = (exchange.gpi & ~FesGpAckMask) |
			(toggle ? 0u : FesGpAckMask);
		mmio.PushRead(kSpiGpiAddress, stale);
		mmio.PushRead(kSpiGpiAddress, exchange.gpi);
		mmio.PushRead(kSpiGpiAddress, exchange.gpi);
		mmio.PushRead(kSpiGpiAddress, exchange.gpi);
		const std::uint8_t opcode = static_cast<std::uint8_t>(
			(exchange.toggled & FesGpOpcodeMask) >> 24);
		const std::uint8_t index = static_cast<std::uint8_t>(
			(exchange.toggled & FesGpIndexMask) >> 16);
		const std::uint16_t argument = static_cast<std::uint16_t>(
			exchange.toggled & FesGpArgumentMask);
		std::uint16_t response = 0xffff;
		const mister::Error error = gp.Exchange(opcode, index, argument,
			10000, &response);
		assert(error.ok() == ((exchange.gpi & FesGpErrorMask) == 0));
		assert(response == exchange.data);
	}
	assert(mmio.writes.size() == golden.size() * 2);
	for (std::size_t index = 0; index < golden.size(); ++index) {
		assert(mmio.writes[index * 2].offset == kFpgaGpoAddress);
		assert(mmio.writes[index * 2].value == golden[index].settled);
		assert(mmio.writes[index * 2 + 1].offset == kFpgaGpoAddress);
		assert(mmio.writes[index * 2 + 1].value == golden[index].toggled);
	}
}

void TestApplicationReplaysSharedWireFixturesThroughDriver()
{
	// Whitespace is irrelevant to this numeric fixture. Keep the same row codec
	// as the existing game fixture, with independent toggle state per scenario.
	const auto source = std::regex_replace(ReadFile(
		"tests/fixtures/fes-application-v1/exchanges.json"), std::regex("[[:space:]]"), "");
	const std::regex row(
		"\\{\"name\":\"([^\"]+)\",\"gpo\":\\[([0-9]+),([0-9]+)\\],"
		"\"gpi\":([0-9]+),\"data\":([0-9]+)\\}");
	std::vector<std::vector<GoldenExchange>> scenarios;
	for (std::sregex_iterator it(source.begin(), source.end(), row), end; it != end; ++it) {
		const auto name = (*it)[1].str();
		if (name == "identity-word-zero") scenarios.push_back({});
		assert(!scenarios.empty());
		scenarios.back().push_back({name,
			static_cast<std::uint32_t>(std::stoul((*it)[2].str())),
			static_cast<std::uint32_t>(std::stoul((*it)[3].str())),
			static_cast<std::uint32_t>(std::stoul((*it)[4].str())),
			static_cast<std::uint16_t>(std::stoul((*it)[5].str()))});
	}
	assert(scenarios.size() == 2 && scenarios[0].size() == 22 && scenarios[1].size() == 40);
	for (unsigned scenario = 0; scenario < scenarios.size(); ++scenario) {
		const auto& golden = scenarios[scenario];
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		auto descriptor = Descriptor("00112233445566778899aabbccddeeff");
		descriptor.abi = {FesApplicationABIID, 1, 0};
		descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true}};
		if (scenario == 1) {
			descriptor.interfaces.push_back({FesApplicationInterfaceGamepadID, 1, 0, true});
			descriptor.interfaces.push_back({FesApplicationInterfaceMediaBlobID, 1, 0, true});
		}
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		for (const auto& exchange : golden) {
			const bool toggle = (exchange.gpi & FesGpAckMask) != 0;
			mmio.PushRead(kSpiGpiAddress, (exchange.gpi & ~FesGpAckMask) |
				(toggle ? 0u : FesGpAckMask));
			mmio.PushRead(kSpiGpiAddress, exchange.gpi);
			mmio.PushRead(kSpiGpiAddress, exchange.gpi);
			mmio.PushRead(kSpiGpiAddress, exchange.gpi);
		}
		assert(driver.Identify(context, 1000000).error.ok());
		for (std::size_t i = FesGpIdentityWordCount; i < golden.size(); ++i) {
			const auto& exchange = golden[i];
			const auto opcode = static_cast<std::uint8_t>((exchange.toggled & FesGpOpcodeMask) >> 24);
			const auto index = static_cast<std::uint8_t>((exchange.toggled & FesGpIndexMask) >> 16);
			const auto argument = static_cast<std::uint16_t>(exchange.toggled & FesGpArgumentMask);
			if (opcode == FesApplicationOpcodeButtons && !(exchange.gpi & FesGpErrorMask)) {
				// Exercise driver acknowledgement semantics, not just transport.
				assert(driver.SetButtons(context, argument, 1000000).error.ok());
				assert(exchange.data == 0);
			} else {
				std::uint16_t response = 0xffff;
				const auto error = gp.Exchange(opcode, index, argument, 1000000, &response);
				assert(error.ok() == ((exchange.gpi & FesGpErrorMask) == 0));
				assert(response == exchange.data);
			}
		}
		assert(mmio.writes.size() == golden.size() * 2);
		for (std::size_t i = 0; i < golden.size(); ++i) {
			assert(mmio.writes[i * 2].offset == kFpgaGpoAddress);
			assert(mmio.writes[i * 2].value == golden[i].settled);
			assert(mmio.writes[i * 2 + 1].offset == kFpgaGpoAddress);
			assert(mmio.writes[i * 2 + 1].value == golden[i].toggled);
		}
	}
}

void TestExchangeRejectsMalformedAndUnstableResponsesWithoutRetry()
{
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		std::uint16_t response = 0;
		const std::uint32_t opcode_unit = FesGpOpcodeMask & (~FesGpOpcodeMask + 1u);
		const std::uint32_t invalid_opcode = FesGpOpcodeMask / opcode_unit + 1u;
		assert(invalid_opcode <= 0xffu);
		assert(gp.Exchange(static_cast<std::uint8_t>(invalid_opcode), 0, 0, 1000,
			&response).code ==
			mister::ErrorCode::io_failed);
		assert(mmio.writes.empty());
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mmio.PushRead(kSpiGpiAddress, 0u);
		std::uint16_t response = 0;
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).code ==
			mister::ErrorCode::io_failed);
		assert(mmio.writes.size() == 2);
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		const std::uint32_t first = FesGpSignature | FesGpAckMask | 1u;
		mmio.PushRead(kSpiGpiAddress, first);
		mmio.PushRead(kSpiGpiAddress, first + 1u);
		std::uint16_t response = 0;
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).code ==
			mister::ErrorCode::io_failed);
		assert(mmio.writes.size() == 2);
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mmio.values[kSpiGpiAddress] = FesGpSignature;
		std::uint16_t response = 0;
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).code ==
			mister::ErrorCode::io_failed);
		assert(mmio.writes.size() == 2);
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).code ==
			mister::ErrorCode::io_failed);
		assert(mmio.writes.size() == 2);
		gp.BeginSession();
		PushCompleted(&mmio, true, 0x4546u);
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).ok());
		assert(response == 0x4546u);
		assert(mmio.writes.size() == 4);
	}
}

void TestAcknowledgedResponseSettlesWithoutCommandReplay()
{
	// Snapshot reads advance their ordinal and mouse requests consume motion:
	// neither may be issued again while a response settles.
	for (const std::uint8_t opcode : {FesComputerOpcodeMediaSnapshotData,
		FesComputerOpcodeMouseRelative, FesComputerOpcodeMediaBegin}) {
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		const std::uint32_t prefix = FesGpSignature | FesGpAckMask;
		for (std::uint16_t data : {0x0000, 0x0011, 0xa511, 0xa55a, 0xa55a})
			mmio.PushRead(kSpiGpiAddress, prefix | data);
		std::uint16_t response = 0;
		assert(gp.Exchange(opcode, 0, 0, 1000, &response).ok());
		assert(response == 0xa55a && !gp.Poisoned());
		assert(mmio.writes.size() == 2 && mmio.reads.size() == 5);
		assert((mmio.writes[0].value ^ mmio.writes[1].value) == FesGpRequestMask);
	}
	{
		// Only the complete settled word determines command rejection.
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		const std::uint32_t prefix = FesGpSignature | FesGpAckMask;
		mmio.PushRead(kSpiGpiAddress, prefix);
		mmio.PushRead(kSpiGpiAddress, prefix | FesGpErrorMask);
		mmio.PushRead(kSpiGpiAddress, prefix | FesGpErrorMask | 4);
		mmio.PushRead(kSpiGpiAddress, prefix | FesGpErrorMask | 4);
		std::uint16_t response = 0;
		const auto error = gp.Exchange(FesComputerOpcodeMediaBegin, 0, 0, 1000, &response);
		assert(error.message == "FES GP command rejected with response 4");
		assert(response == 4 && !gp.Poisoned() && mmio.writes.size() == 2);
	}
}

void TestResponseSettlingRemainsFailClosed()
{
	const std::uint32_t prefix = FesGpSignature | FesGpAckMask;
	for (const std::uint32_t invalid : {FesGpSignature, prefix ^ 0x01000000u,
		prefix | 0x00010000u}) {
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mmio.PushRead(kSpiGpiAddress, prefix);
		mmio.PushRead(kSpiGpiAddress, invalid);
		mmio.PushRead(kSpiGpiAddress, prefix);
		std::uint16_t response = 0xdead;
		assert(!gp.Exchange(FesComputerOpcodeMouseRelative, 0, 0, 1000, &response).ok());
		assert(gp.Poisoned() && response == 0xdead && mmio.reads.size() == 2);
		assert(!gp.Exchange(FesComputerOpcodeMouseRelative, 0, 0, 1000, &response).ok());
		assert(mmio.writes.size() == 2);
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		for (unsigned i = 0; i < 200; ++i)
			mmio.PushRead(kSpiGpiAddress, prefix | (i & 1));
		std::uint16_t response = 0xdead;
		const auto error = gp.Exchange(FesComputerOpcodeMediaSnapshotData, 0, 0, 25, &response);
		assert(error.message == "FES GP response stability deadline exceeded");
		assert(gp.Poisoned() && response == 0xdead && mmio.writes.size() == 2);
		assert(mmio.reads.size() > 3 && !mmio.scripted_reads[kSpiGpiAddress].empty());
	}
	{
		// A runtime clock that stops cannot extend unstable sampling forever.
		class AlternatingMmio final : public mister::native::Mmio {
		public:
			mister::Error Read32(std::uint32_t, std::uint32_t* output) override
			{
				*output = FesGpSignature | FesGpAckMask | (++reads & 1u);
				return {};
			}
			mister::Error Write32(std::uint32_t, std::uint32_t) override
			{
				++writes;
				return {};
			}
			unsigned reads = 0, writes = 0;
		} mmio;
		ScriptClock clock({0});
		mister::native::FesGp gp(mmio, clock);
		std::uint16_t response = 0xdead;
		const auto error = gp.Exchange(FesComputerOpcodeMediaSnapshotData, 0, 0, 1, &response);
		assert(error.message == "FES GP response stability deadline exceeded");
		assert(gp.Poisoned() && response == 0xdead && mmio.writes == 2 && mmio.reads > 3);
	}
	{
		// The deadline at the second equal read still forbids accepting it.
		mister_test::FakeMmio mmio;
		ScriptClock clock({0, 0, 0, 0, 0, 0, 10});
		mister::native::FesGp gp(mmio, clock);
		mmio.values[kSpiGpiAddress] = prefix | 0x1234;
		std::uint16_t response = 0xdead;
		const auto error = gp.Exchange(FesComputerOpcodeMediaSnapshotData, 0, 0, 10, &response);
		assert(error.message == "FES GP response stability deadline exceeded");
		assert(gp.Poisoned() && response == 0xdead && mmio.reads.size() == 3);
		assert(mmio.writes.size() == 2);
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mmio.PushRead(kSpiGpiAddress, prefix);
		mmio.PushReadError(kSpiGpiAddress, {});
		mmio.PushReadError(kSpiGpiAddress, {mister::ErrorCode::io_failed, "injected MMIO failure"});
		std::uint16_t response = 0xdead;
		const auto error = gp.Exchange(FesComputerOpcodeMediaSnapshotData, 0, 0, 1000, &response);
		assert(error.message == "injected MMIO failure");
		assert(gp.Poisoned() && response == 0xdead && mmio.writes.size() == 2);
	}
	{
		// Re-alignment uses the same sampler and performs no writes.
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mmio.values[kSpiGpiAddress] = 0;
		std::uint16_t response = 0;
		assert(!gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).ok());
		for (std::uint32_t data : {1, 2, 3, 3})
			mmio.PushRead(kSpiGpiAddress, prefix | data);
		assert(gp.Realign(1000).ok() && !gp.Poisoned());
		assert(mmio.writes.size() == 2);
		PushCompleted(&mmio, false, 0x4546);
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 1000, &response).ok());
		assert(response == 0x4546 && mmio.writes.size() == 4);
	}
}

void TestExchangeAndIdentityUseExactDeadlineBoundaries()
{
	{
		mister_test::FakeMmio mmio;
		TickClock clock(50);
		mister::native::FesGp gp(mmio, clock);
		mmio.values[kSpiGpiAddress] = FesGpSignature;
		std::uint16_t response = 0;
		const auto error = gp.Exchange(FesGpOpcodeIdentity, 7, 0x1234, 1000, &response);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message.find("opcode=" + std::to_string(FesGpOpcodeIdentity) +
			" index=7 request=1") != std::string::npos);
		assert(error.message.find("ack=0") != std::string::npos);
		assert(error.message.find("4660") == std::string::npos);
		assert(clock.now_ == 151);
		assert(mmio.reads.size() == 99);
		assert(mmio.writes.size() == 2);
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock(50);
		mister::native::FesGp gp(mmio, clock);
		mmio.values[kSpiGpiAddress] = FesGpSignature;
		std::uint16_t response = 0;
		assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 75, &response).code ==
			mister::ErrorCode::io_failed);
		assert(clock.now_ == 76);
		assert(mmio.reads.size() == 24);
		assert(mmio.writes.size() == 2);
	}
	{
		mister_test::FakeMmio mmio;
		ScriptClock clock({0, 1999, 1999, 2000});
		mister::native::FesGp gp(mmio, clock);
		mmio.values[kSpiGpiAddress] = FesGpSignature;
		const mister::Error error = gp.Identify(
			Descriptor("00112233445566778899aabbccddeeff"), 10000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.phase == "transport");
		assert(clock.index_ == 4);
		assert(mmio.reads.size() == 1);
		assert(mmio.writes.size() == 2);
	}
}

void TestIdentifyReadsAllWordsThenRejectsEveryIdentityOrBuildMismatch()
{
	const std::string build_id = "00112233445566778899aabbccddeeff";
	const mister::native::CoreDescriptor descriptor = Descriptor(build_id);
	const std::vector<std::uint16_t> expected = IdentityWords(build_id);
	for (std::size_t changed = 0; changed < expected.size(); ++changed) {
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		std::vector<std::uint16_t> words = expected;
		words[changed] ^= 1u;
		ScriptIdentity(&mmio, words);
		bool safe_to_quiesce = true;
		const mister::Error error = gp.Identify(descriptor, 10000,
			&safe_to_quiesce);
		assert(error.code == mister::ErrorCode::core_mismatch);
		assert(error.phase == "identity");
		assert(!error.expected.empty() && !error.observed.empty());
		assert(safe_to_quiesce ==
			(changed > FesGpIdentityCapabilitiesIndex));
		assert(mmio.writes.size() == FesGpIdentityWordCount * 2);
	}

	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	std::vector<std::uint16_t> words = expected;
	words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
		words[FesGpIdentityCapabilitiesIndex] | 0x8000u);
	ScriptIdentity(&mmio, words);
	bool safe_to_quiesce = false;
	assert(gp.Identify(descriptor, 10000, &safe_to_quiesce).ok());
	assert(safe_to_quiesce);
}

void TestCoreDriverExposesOnlyVerifiedFesGpSessionsForCleanup()
{
	const std::string build_id = "00112233445566778899aabbccddeeff";
	const mister::native::CoreDescriptor descriptor = Descriptor(build_id);
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		std::vector<std::uint16_t> words = IdentityWords(build_id);
		words[FesGpIdentityMagic0Index] ^= 1u;
		ScriptIdentity(&mmio, words);
		const mister::native::CoreDriverResult result =
			driver.Identify(context, 10000);
		assert(result.error.code == mister::ErrorCode::core_mismatch);
		assert(!result.safe_to_quiesce);
	}
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		std::vector<std::uint16_t> words = IdentityWords(build_id);
		words[FesGpIdentityBuildIDStartIndex] ^= 1u;
		ScriptIdentity(&mmio, words);
		const mister::native::CoreDriverResult result =
			driver.Identify(context, 10000);
		assert(result.error.code == mister::ErrorCode::core_mismatch);
		assert(result.safe_to_quiesce);
	}
}

void TestIdentifyAcceptsSimpleComputerTagAndCapabilities()
{
	const std::string build_id = "00112233445566778899aabbccddeeff";
	mister::native::CoreDescriptor descriptor;
	descriptor.core.id = "fes.zx81";
	descriptor.abi = {FesSimpleComputerABIID, FesSimpleComputerABIMajor,
		FesSimpleComputerABIMinor};
	descriptor.interfaces = {
		{FesSimpleComputerInterfaceKeyboardID,
			FesSimpleComputerInterfaceKeyboardMajor,
			FesSimpleComputerInterfaceKeyboardMinor, true},
		{FesSimpleComputerInterfaceVideoFixed720p60ID,
			FesSimpleComputerInterfaceVideoFixed720p60Major,
			FesSimpleComputerInterfaceVideoFixed720p60Minor, true},
		{FesSimpleComputerInterfaceMediaBlobID,
			FesSimpleComputerInterfaceMediaBlobMajor,
			FesSimpleComputerInterfaceMediaBlobMinor, true},
	};
	descriptor.build.id = build_id;
	std::vector<std::uint16_t> words = IdentityWords(build_id);
	words[FesGpIdentityAbiTagIndex] =
		static_cast<std::uint16_t>(FesSimpleComputerAbiTag);
	words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
		FesSimpleComputerCapabilityKeyboard |
		FesSimpleComputerCapabilityVideoFixed720p60 |
		FesSimpleComputerCapabilityMediaBlob);
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	ScriptIdentity(&mmio, words);
	const mister::native::CoreDriverResult result = driver.Identify(context, 10000);
	assert(result.error.ok());
	assert(result.observed_core == "fes.zx81");
	assert(result.safe_to_quiesce);
}

void TestComputerKeyboardMatrixAndMediaBlob()
{
	const std::string build_id = "00112233445566778899aabbccddeeff";
	mister::native::CoreDescriptor descriptor;
	descriptor.core.id = "fes.zx81";
	descriptor.abi = {FesSimpleComputerABIID, FesSimpleComputerABIMajor,
		FesSimpleComputerABIMinor};
	descriptor.interfaces = {
		{FesSimpleComputerInterfaceKeyboardID,
			FesSimpleComputerInterfaceKeyboardMajor,
			FesSimpleComputerInterfaceKeyboardMinor, true},
		{FesSimpleComputerInterfaceVideoFixed720p60ID,
			FesSimpleComputerInterfaceVideoFixed720p60Major,
			FesSimpleComputerInterfaceVideoFixed720p60Minor, true},
		{FesSimpleComputerInterfaceMediaBlobID,
			FesSimpleComputerInterfaceMediaBlobMajor,
			FesSimpleComputerInterfaceMediaBlobMinor, true},
	};
	descriptor.build.id = build_id;
	std::vector<std::uint16_t> words = IdentityWords(build_id);
	words[FesGpIdentityAbiTagIndex] =
		static_cast<std::uint16_t>(FesSimpleComputerAbiTag);
	words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
		FesSimpleComputerCapabilityKeyboard |
		FesSimpleComputerCapabilityVideoFixed720p60 |
		FesSimpleComputerCapabilityMediaBlob);
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	ScriptIdentity(&mmio, words);
	assert(driver.Identify(context, 10000).error.ok());
	bool toggle = true;
	for (int i = 0; i < 8; ++i) {
		PushCompleted(&mmio, toggle, 0);
		toggle = !toggle;
	}
	assert(driver.SetKeyboardMatrix(0xffffffffffull, 10000).ok());
	const std::uint64_t j_key = 0xffffffffffull & ~(1ull << (6 * 5 + 3));
	for (int i = 0; i < 8; ++i) {
		PushCompleted(&mmio, toggle, 0);
		toggle = !toggle;
	}
	assert(driver.SetKeyboardMatrix(j_key, 10000).ok());
	const std::size_t media_start = mmio.writes.size();
	for (int i = 0; i < 6; ++i) {
		PushCompleted(&mmio, toggle, 0);
		toggle = !toggle;
	}
	assert(driver.LoadMedia(std::vector<std::uint8_t>{1, 2, 3}, 10000).ok());
	// Hold reset, begin, little-endian pair, odd tail, commit, release.
	const std::uint32_t expected[] = {
		0x02000000, 0x04000003, 0x05000201, 0x05010003, 0x06000000, 0x02000001};
	assert(mmio.writes.size() == media_start + 12);
	for (std::size_t i = 0; i < 6; ++i)
		assert((mmio.writes[media_start + i * 2].value & 0x7fffffff) == expected[i]);
	const std::size_t before_invalid = mmio.writes.size();
	assert(driver.LoadMedia({}, 10000).code == mister::ErrorCode::invalid_request);
	assert(driver.LoadMedia(std::vector<std::uint8_t>(16385), 10000).code ==
		mister::ErrorCode::invalid_request);
	assert(mmio.writes.size() == before_invalid);
	// A rejected commit must leave execution held, never boot partial media.
	for (int i = 0; i < 4; ++i) {
		PushCompleted(&mmio, toggle, i == 3 ? 1 : 0);
		toggle = !toggle;
	}
	assert(driver.LoadMedia(std::vector<std::uint8_t>{4, 5}, 10000).code ==
		mister::ErrorCode::io_failed);
	assert(mmio.writes.size() == before_invalid + 8);
	assert((mmio.writes.back().value & 0x7fffffff) == 0x06000000);
	// A failed commit leaves reset held, but a retry starts with a fresh hold
	// and may publish the media once the commit succeeds.
	const std::size_t retry_start = mmio.writes.size();
	for (int i = 0; i < 5; ++i) {
		PushCompleted(&mmio, toggle, 0);
		toggle = !toggle;
	}
	assert(driver.LoadMedia(std::vector<std::uint8_t>{4, 5}, 10000).ok());
	const std::uint32_t retry_expected[] = {
		0x02000000, 0x04000002, 0x05000504, 0x06000000, 0x02000001};
	assert(mmio.writes.size() == retry_start + 10);
	for (std::size_t i = 0; i < 5; ++i)
		assert((mmio.writes[retry_start + i * 2].value & 0x7fffffff) ==
			retry_expected[i]);

	// Rejected data must not commit or release reset.  The next successful
	// transfer's hold is the observable recovery contract.
	const std::size_t reject_start = mmio.writes.size();
	for (int i = 0; i < 3; ++i) {
		PushCompleted(&mmio, toggle, i == 2 ? 1 : 0);
		toggle = !toggle;
	}
	assert(driver.LoadMedia(std::vector<std::uint8_t>{6, 7}, 10000).code ==
		mister::ErrorCode::io_failed);
	assert(mmio.writes.size() == reject_start + 6);
	assert((mmio.writes[reject_start].value & 0x7fffffff) == 0x02000000);
	assert((mmio.writes[reject_start + 2].value & 0x7fffffff) == 0x04000002);
	assert((mmio.writes[reject_start + 4].value & 0x7fffffff) == 0x05000706);

	// Even-length media has no tail exchange and still commits/releases.
	const std::size_t even_start = mmio.writes.size();
	for (int i = 0; i < 6; ++i) {
		PushCompleted(&mmio, toggle, 0);
		toggle = !toggle;
	}
	assert(driver.LoadMedia(std::vector<std::uint8_t>{0x10, 0x11, 0x12, 0x13},
		10000).ok());
	const std::uint32_t even_expected[] = {
		0x02000000, 0x04000004, 0x05001110, 0x05001312, 0x06000000,
		0x02000001};
	assert(mmio.writes.size() == even_start + 12);
	for (std::size_t i = 0; i < 6; ++i)
		assert((mmio.writes[even_start + i * 2].value & 0x7fffffff) ==
			even_expected[i]);
	assert(driver.SetKeyboardMatrix(1ull << 40, 10000).code ==
		mister::ErrorCode::invalid_request);
}

void TestMidSessionMediaLeavesExecutionReleasedAndRejectsBusy()
{
	mister::native::CoreDescriptor descriptor;
	descriptor.core.id = "fes.zx81";
	descriptor.abi = {FesSimpleComputerABIID, FesSimpleComputerABIMajor,
		FesSimpleComputerABIMinor};
	descriptor.interfaces = {
		{FesSimpleComputerInterfaceKeyboardID,
			FesSimpleComputerInterfaceKeyboardMajor,
			FesSimpleComputerInterfaceKeyboardMinor, true},
		{FesSimpleComputerInterfaceVideoFixed720p60ID,
			FesSimpleComputerInterfaceVideoFixed720p60Major,
			FesSimpleComputerInterfaceVideoFixed720p60Minor, true},
		{FesSimpleComputerInterfaceMediaBlobID,
			FesSimpleComputerInterfaceMediaBlobMajor,
			FesSimpleComputerInterfaceMediaBlobMinor, true},
	};
	const std::string build_id(32, 'a');
	descriptor.build.id = build_id;
	std::vector<std::uint16_t> words = IdentityWords(build_id);
	words[FesGpIdentityAbiTagIndex] =
		static_cast<std::uint16_t>(FesSimpleComputerAbiTag);
	words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
		FesSimpleComputerCapabilityKeyboard |
		FesSimpleComputerCapabilityVideoFixed720p60 |
		FesSimpleComputerCapabilityMediaBlob);

	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	ScriptIdentity(&mmio, words);
	assert(driver.Identify(context, 10000).error.ok());

	bool toggle = false;
	auto reply = [&](std::uint16_t response = 0, bool failed = false) {
		toggle = !toggle;
		PushCompleted(&mmio, toggle, response, failed);
	};

	// Launch bind still holds reset then releases.
	const std::size_t launch_start = mmio.writes.size();
	for (int i = 0; i < 5; ++i) reply();
	assert(driver.LoadMedia(std::vector<std::uint8_t>{0x10, 0x11}, 10000).ok());
	assert((mmio.writes[launch_start].value & 0x7fffffff) == 0x02000000);
	assert((mmio.writes[launch_start + 8].value & 0x7fffffff) == 0x02000001);

	// Mid-session replace must not issue hold/release.
	const std::size_t live_start = mmio.writes.size();
	for (int i = 0; i < 4; ++i) reply();
	assert(driver.LoadMediaLive(std::vector<std::uint8_t>{0x20, 0x21, 0x22}, 10000).ok());
	const std::uint32_t live_expected[] = {
		0x04000003, 0x05002120, 0x05010022, 0x06000000};
	assert(mmio.writes.size() == live_start + 8);
	for (std::size_t i = 0; i < 4; ++i)
		assert((mmio.writes[live_start + i * 2].value & 0x7fffffff) == live_expected[i]);
	for (std::size_t i = 0; i < 8; i += 2) {
		const std::uint32_t opcode =
			(mmio.writes[live_start + i].value & 0x7fffffff) >> 24;
		assert(opcode != FesSimpleComputerOpcodeExecution);
	}

	// Busy while LOAD copying surfaces as retryable busy, not soft-reboot.
	const std::size_t busy_start = mmio.writes.size();
	reply(static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidState), true);
	assert(driver.LoadMediaLive(std::vector<std::uint8_t>{0x30}, 10000).code ==
		mister::ErrorCode::busy);
	assert(mmio.writes.size() == busy_start + 2);
	assert((mmio.writes[busy_start].value & 0x7fffffff) == 0x04000001);

	const std::size_t clear_start = mmio.writes.size();
	reply();
	assert(driver.ClearMedia(10000).ok());
	assert(mmio.writes.size() == clear_start + 2);
	assert((mmio.writes[clear_start].value & 0x7fffffff) == 0x04010000);

	reply(static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidState), true);
	assert(driver.ClearMedia(10000).code == mister::ErrorCode::busy);
}

void TestCoreDriverRoutesGeneratedControlsAndChecksResponses()
{
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	mister::native::CoreDriverContext context;
	driver.BeginSession();
	PushCompleted(&mmio, true, FesGpButtonUp);
	assert(driver.SetButtons(context, FesGpButtonUp, 1000).error.ok());
	PushCompleted(&mmio, false, 0);
	assert(driver.Start(context, 1000).error.ok());
	PushCompleted(&mmio, true, 0);
	assert(driver.Quiesce(context, 1000).error.ok());
	assert(mmio.writes.size() == 6);
	assert(driver.SetButtons(context,
		static_cast<std::uint16_t>(FesGpButtonMask + 1u), 1000).error.code ==
		mister::ErrorCode::invalid_request);
	assert(mmio.writes.size() == 6);

	mister_test::FakeMmio rejected_mmio;
	TickClock rejected_clock;
	mister::native::FesGp rejected_gp(rejected_mmio, rejected_clock);
	mister::native::FesGpCoreDriver rejected(rejected_gp);
	PushCompleted(&rejected_mmio, true,
		static_cast<std::uint16_t>(FesGpButtonUp | FesGpButtonDown));
	assert(rejected.SetButtons(context, FesGpButtonUp, 1000).error.code ==
		mister::ErrorCode::io_failed);
}

void TestPersistenceTransfersAndPoisonedSnapshot()
{
	const std::string build = "00112233445566778899aabbccddeeff";
	auto descriptor = Descriptor(build);
	descriptor.interfaces.push_back({FesGpInterfacePersistenceWordsID, 1, 0, true});
	descriptor.interfaces.push_back({FesGpInterfacePongProgressID, 1, 0, true});
	auto words = IdentityWords(build);
	words[FesGpIdentityCapabilitiesIndex] |= 12;
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	ScriptIdentity(&mmio, words);
	bool toggle = false;
	for (auto v : {2, 1, 1, 0}) {
		toggle = !toggle;
		PushCompleted(&mmio, toggle, v);
	}
	assert(driver.Identify(context, 10000).error.ok());
	for (unsigned i = 0; i < 4; ++i) {
		toggle = !toggle;
		PushCompleted(&mmio, toggle, 0);
	}
	assert(driver.RestoreData(context, {2, 17}, 10000).ok());
	toggle = !toggle;
	PushCompleted(&mmio, toggle, 0);
	assert(driver.Start(context, 10000).error.ok());
	for (auto v : {0, 2, 17}) {
		toggle = !toggle;
		PushCompleted(&mmio, toggle, v);
	}
	std::vector<std::uint16_t> snapshot;
	assert(driver.CaptureData(context, 10000, &snapshot).ok());
	assert(snapshot == std::vector<std::uint16_t>({2, 17}));
	toggle = !toggle;
	PushCompleted(&mmio, toggle, 0);
	assert(driver.ResumeData(context, 10000).ok());
	assert(!driver.RestoreData(context, {1, 0}, 10000).ok());
	// Successful freeze plus an ambiguous read cannot expose partial bytes or resume.
	toggle = !toggle;
	PushCompleted(&mmio, toggle, 0);
	snapshot.clear();
	assert(!driver.CaptureData(context, clock.now_ + 15, &snapshot).ok());
	assert(snapshot.empty());
	const auto before = mmio.writes.size();
	assert(!driver.ResumeData(context, 10000).ok());
	assert(mmio.writes.size() == before);
}

void TestSharedPersistenceWireFixtures()
{
	const auto source = ReadFile("tests/fixtures/core-persistence-v1/exchanges.json");
	const std::regex rows(R"rx(\{[^{}]*"opcode"[^{}]*\})rx");
	const std::regex request(R"rx("gpo"\s*:\s*\[\s*([0-9]+),\s*([0-9]+)\s*\])rx");
	const std::regex response(R"rx("gpi"\s*:\s*([0-9]+))rx");
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	unsigned count = 0;
	for (std::sregex_iterator row(source.begin(), source.end(), rows), end; row != end; ++row) {
		std::string text = row->str();
		std::smatch q, r;
		assert(std::regex_search(text, q, request));
		assert(std::regex_search(text, r, response));
		auto settled = static_cast<std::uint32_t>(std::stoul(q[1]));
		auto toggled = static_cast<std::uint32_t>(std::stoul(q[2]));
		auto gpi = static_cast<std::uint32_t>(std::stoul(r[1]));
		PushCompleted(&mmio, (gpi & FesGpAckMask) != 0, static_cast<std::uint16_t>(gpi),
			(gpi & FesGpErrorMask) != 0);
		std::uint16_t value = 0;
		auto error = gp.Exchange(static_cast<std::uint8_t>((toggled & FesGpOpcodeMask) >> 24),
			static_cast<std::uint8_t>((toggled & FesGpIndexMask) >> 16),
			static_cast<std::uint16_t>(toggled), 100000, &value);
		assert(error.ok() == ((gpi & FesGpErrorMask) == 0));
		assert(value == static_cast<std::uint16_t>(gpi));
		assert(
			mmio.writes[2 * count].value == settled && mmio.writes[2 * count + 1].value == toggled);
		++count;
	}
	assert(count > 40);
}
void TestPersistenceIdentityInfoAndPartialRestoreRejection()
{
	const std::string build = "00112233445566778899aabbccddeeff";
	auto descriptor = Descriptor(build);
	descriptor.interfaces.push_back({FesGpInterfacePersistenceWordsID, 1, 0, true});
	descriptor.interfaces.push_back({FesGpInterfacePongProgressID, 1, 0, true});
	auto words = IdentityWords(build);
	words[FesGpIdentityCapabilitiesIndex] |= 12;
	for (unsigned mismatch = 0; mismatch < 6; ++mismatch) {
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(!driver.RestoreData(context, {1, 0}, 10000).ok() && mmio.writes.empty());
		auto live = words;
		if (mismatch >= 4)
			live[FesGpIdentityCapabilitiesIndex] ^= mismatch == 4 ? 4 : 8;
		ScriptIdentity(&mmio, live);
		bool toggle = false;
		unsigned index = 0;
		if (mismatch < 4)
			for (auto value : {2, 1, 1, 0}) {
				toggle = !toggle;
				PushCompleted(&mmio, toggle,
					static_cast<std::uint16_t>(value + (index++ == mismatch ? 1 : 0)));
			}
		assert(!driver.Identify(context, 10000).error.ok());
		auto before = mmio.writes.size();
		assert(!driver.RestoreData(context, {1, 0}, 10000).ok());
		assert(mmio.writes.size() == before);
	}
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	ScriptIdentity(&mmio, words);
	bool toggle = false;
	for (auto v : {2, 1, 1, 0}) {
		toggle = !toggle;
		PushCompleted(&mmio, toggle, v);
	}
	assert(driver.Identify(context, 10000).error.ok());
	PushCompleted(&mmio, true, 0);
	PushCompleted(&mmio, false, 0);
	PushCompleted(&mmio, true, FesGpErrorInvalidState, true);
	assert(!driver.RestoreData(context, {2, 17}, 10000).ok());
	assert(mmio.writes.size() == 46); // no commit after rejected second write
}

void TestSharedStreamWireFixtures()
{
	const auto source = ReadFile("tests/fixtures/fes-media-stream-v1/exchanges.json");
	const std::regex scenarios(R"rx("initial_request_toggle"\s*:\s*false)rx");
	const std::regex rows(R"rx(\{[^{}]*"opcode"[^{}]*\})rx");
	const std::regex request(R"rx("gpo"\s*:\s*\[\s*([0-9]+),\s*([0-9]+)\s*\])rx");
	const std::regex response(R"rx("gpi"\s*:\s*([0-9]+))rx");
	std::vector<std::size_t> starts;
	for (std::sregex_iterator it(source.begin(), source.end(), scenarios), end; it != end; ++it)
		starts.push_back(static_cast<std::size_t>(it->position()));
	assert(starts.size() == 7);
	starts.push_back(source.size());
	unsigned count = 0;
	for (std::size_t scenario = 0; scenario + 1 < starts.size(); ++scenario) {
		const auto text = source.substr(starts[scenario], starts[scenario + 1] - starts[scenario]);
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		for (std::sregex_iterator row(text.begin(), text.end(), rows), end; row != end; ++row) {
			const auto exchange = row->str();
			std::smatch q, r;
			assert(std::regex_search(exchange, q, request));
			assert(std::regex_search(exchange, r, response));
			const auto settled = static_cast<std::uint32_t>(std::stoul(q[1]));
			const auto toggled = static_cast<std::uint32_t>(std::stoul(q[2]));
			const auto gpi = static_cast<std::uint32_t>(std::stoul(r[1]));
			PushCompleted(&mmio, (gpi & FesGpAckMask) != 0,
				static_cast<std::uint16_t>(gpi), (gpi & FesGpErrorMask) != 0);
			const auto before = mmio.writes.size();
			std::uint16_t result = 0;
			const auto error = gp.Exchange(static_cast<std::uint8_t>((toggled >> 24) & 0x7f),
				static_cast<std::uint8_t>(toggled >> 16), static_cast<std::uint16_t>(toggled),
				100000, &result);
			assert(error.ok() == ((gpi & FesGpErrorMask) == 0));
			assert(result == static_cast<std::uint16_t>(gpi));
			assert(mmio.writes[before].value == settled);
			assert(mmio.writes[before + 1].value == toggled);
			++count;
		}
	}
	assert(count == 92);
}

struct StreamFixture {
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp{mmio, clock};
	mister::native::FesGpCoreDriver driver{gp};
	mister::native::CoreDescriptor descriptor = Descriptor("00112233445566778899aabbccddeeff");
	mister::native::CoreDriverContext context;
	bool toggle = false;
	StreamFixture()
	{
		descriptor.abi = {FesSimpleComputerABIID, 1, 0};
		descriptor.interfaces = {{FesSimpleComputerInterfaceKeyboardID, 1, 0, true},
			{FesSimpleComputerInterfaceVideoFixed720p60ID, 1, 0, true},
			{FesSimpleComputerInterfaceMediaBlobID, 1, 0, true},
			{FesSimpleComputerInterfaceMediaBlobStreamID, 1, 0, true}};
		context.descriptor = &descriptor;
	}
	void Reply(std::uint16_t value = 0, bool failed = false)
	{
		toggle = !toggle;
		PushCompleted(&mmio, toggle, value, failed);
	}
	mister::Error Identify(std::uint32_t minimum = 1, std::uint32_t maximum = 32768,
		std::uint16_t chunk = 512, std::uint16_t caps = 15)
	{
		auto words = IdentityWords(descriptor.build.id);
		words[FesGpIdentityAbiTagIndex] = descriptor.abi.id == FesApplicationABIID ?
			FesApplicationAbiTag : FesSimpleComputerAbiTag;
		words[FesGpIdentityCapabilitiesIndex] = caps;
		for (auto word : words) Reply(word);
		bool declared = false;
		for (const auto& interface : descriptor.interfaces)
			if (interface.id == FesSimpleComputerInterfaceMediaBlobStreamID &&
				interface.major == 1 && interface.minor == 0) declared = true;
		if (declared && (caps & FesSimpleComputerCapabilityMediaBlobStream))
			for (auto word : {static_cast<std::uint16_t>(minimum),
				static_cast<std::uint16_t>(minimum >> 16), static_cast<std::uint16_t>(maximum),
				static_cast<std::uint16_t>(maximum >> 16), chunk}) Reply(word);
		return driver.Identify(context, 1000000).error;
	}
};

struct StreamFile {
	std::string path;
	StreamFile(std::uint32_t size)
	{
		char pattern[] = "/tmp/libmister-stream-test-XXXXXX";
		const int fd = mkstemp(pattern);
		assert(fd >= 0);
		path = pattern;
		std::array<std::uint8_t, 512> data;
		for (std::size_t i = 0; i < data.size(); ++i) data[i] = static_cast<std::uint8_t>(i + 1);
		for (std::uint32_t n = 0; n < size;) {
			const auto length = std::min<std::uint32_t>(data.size(), size - n);
			assert(write(fd, data.data(), length) == static_cast<ssize_t>(length));
			n += length;
		}
		assert(close(fd) == 0);
	}
	~StreamFile() { assert(unlink(path.c_str()) == 0); }
};

void TestStreamIdentityRequiresObservedCapacityAndDeclaration()
{
	for (auto maximum : {0u, 32767u, 33554433u, 0xffffffffu}) {
		StreamFixture f;
		assert(!f.Identify(1, maximum).ok());
		mister::native::MediaStreamInfo info;
		assert(!f.driver.StreamInfo(&info).ok());
	}
	for (auto chunk : {0u, 511u, 513u}) {
		StreamFixture f;
		assert(!f.Identify(1, 32768, chunk).ok());
	}
	StreamFixture minimum;
	assert(!minimum.Identify(2).ok());
	StreamFixture missing;
	assert(!missing.Identify(1, 32768, 512, 7).ok());
	StreamFixture undeclared;
	undeclared.descriptor.interfaces.pop_back();
	assert(undeclared.Identify(1, 32768, 512, 7).ok());
	assert(undeclared.driver.observed_capabilities() == 7);
	assert(undeclared.mmio.writes.size() == 32); // identity only; no Info commands
	mister::native::MediaStreamInfo info;
	assert(!undeclared.driver.StreamInfo(&info).ok());
	StreamFixture optional;
	optional.descriptor.interfaces.back().required = false;
	assert(optional.Identify(1, 32768, 512, 7).ok());
	assert(!optional.driver.StreamInfo(&info).ok());
	assert(optional.mmio.writes.size() == 32);
	StreamFixture unknown;
	unknown.descriptor.interfaces.back().required = false;
	unknown.descriptor.interfaces.back().major = 2;
	assert(unknown.Identify(1, 32768, 512, 7).ok());
	assert(unknown.mmio.writes.size() == 32);
	assert(!unknown.driver.StreamInfo(&info).ok());
	StreamFixture valid;
	assert(valid.Identify(1, 33554432).ok());
	assert(valid.driver.StreamInfo(&info).ok());
	assert(info.maximum == 33554432 && info.minimum == 1 && info.chunk_bytes == 512);
	valid.driver.BeginSession();
	assert(valid.driver.observed_capabilities() == 0);
	assert(!valid.driver.StreamInfo(&info).ok());
}

void TestStreamStartKeepsResetAndLegacyStillReleases()
{
	// Only the verified declaration + observed capability changes startup.
	for (unsigned mode = 0; mode < 5; ++mode) {
		StreamFixture f;
		if (mode == 1 || mode == 2) f.descriptor.interfaces.pop_back();
		if (mode == 3) f.descriptor.interfaces.back().required = false;
		if (mode == 4) {
			f.descriptor.interfaces.back().required = false;
			f.descriptor.interfaces.back().major = 2;
		}
		assert(f.Identify(1, 32768, 512, mode == 0 ? 15 : 7).ok());
		const auto before = f.mmio.writes.size();
		for (unsigned i = 0; i < 9; ++i) f.Reply();
		assert(f.driver.Start(f.context, 1000000).error.ok());
		assert(f.mmio.writes.size() == before + 18);
		for (unsigned row = 0; row < 8; ++row)
			assert((f.mmio.writes[before + row * 2 + 1].value & ~FesGpRequestMask) ==
				((FesSimpleComputerOpcodeKeyboard << 24) | (row << 16) | 0x1f));
		assert((f.mmio.writes.back().value & ~FesGpRequestMask) ==
			((FesSimpleComputerOpcodeExecution << 24) | (mode == 0 ? 0u : 1u)));
	}
	// Each neutral row and the final hold can fail; no later command or release follows.
	for (unsigned failure = 0; failure < 9; ++failure) {
		StreamFixture f;
		assert(f.Identify().ok());
		const auto before = f.mmio.writes.size();
		for (unsigned i = 0; i < failure; ++i) f.Reply();
		f.Reply(FesSimpleComputerErrorInvalidState, true);
		const auto result = f.driver.Start(f.context, 1000000);
		assert(result.error.code == mister::ErrorCode::io_failed && result.mutation_attempted);
		assert(result.error.phase == (failure < 8 ? "input" : "quiesce"));
		assert(f.mmio.writes.size() == before + (failure + 1) * 2);
		for (auto i = before; i < f.mmio.writes.size(); ++i)
			assert((f.mmio.writes[i].value & ~FesGpRequestMask) != 0x02000001u);
	}
}

void TestApplicationStartsWithoutKeyboardAndGatesUndeclaredInterfaces()
{
	for (unsigned mode = 0; mode < 4; ++mode) {
		StreamFixture f;
		f.descriptor.abi = {FesApplicationABIID, 1, 0};
		f.descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true}};
		if (mode >= 1)
			f.descriptor.interfaces.push_back({FesApplicationInterfaceGamepadID, 1, 0, true});
		if (mode >= 2)
			f.descriptor.interfaces.push_back({FesApplicationInterfaceMediaBlobID, 1, 0, true});
		if (mode == 3)
			f.descriptor.interfaces.push_back({FesApplicationInterfaceMediaBlobStreamID, 1, 0, true});
		const unsigned caps = mode == 0 ? 2 : mode == 1 ? 3 : mode == 2 ? 7 : 15;
		assert(f.Identify(1, 32768, 512, caps).ok());
		const auto before = f.mmio.writes.size();
		f.Reply();
		assert(f.driver.Start(f.context, 1000000).error.ok());
		assert(f.mmio.writes.size() == before + 2); // no keyboard commands
		assert((f.mmio.writes.back().value & ~FesGpRequestMask) ==
			((FesApplicationOpcodeExecution << 24) | (mode >= 2 ? 0u : 1u)));
		const auto after = f.mmio.writes.size();
		assert(f.driver.SetKeyboardMatrix(0, 1000000).code == mister::ErrorCode::unsupported_interface);
		assert(f.mmio.writes.size() == after);
		if (mode == 0) {
			assert(f.driver.SetButtons(f.context, 0, 1000000).error.code ==
				mister::ErrorCode::unsupported_interface);
			assert(f.driver.LoadMedia({1}, 1000000).code == mister::ErrorCode::unsupported_interface);
			assert(f.mmio.writes.size() == after);
		} else {
			f.Reply();
			assert(f.driver.SetButtons(f.context, FesGpButtonUp, 1000000).error.ok());
		}
		if (mode == 2) {
			const auto media_start = f.mmio.writes.size();
			for (unsigned i = 0; i < 6; ++i) f.Reply();
			assert(f.driver.LoadMedia({0x12, 0x34, 0x56}, 1000000).ok());
			const std::uint32_t expected[] = {0x02000000, 0x04000003, 0x05003412,
				0x05010056, 0x06000000, 0x02000001};
			assert(f.mmio.writes.size() == media_start + 12);
			for (unsigned i = 0; i < 6; ++i)
				assert((f.mmio.writes[media_start + 2 * i + 1].value & ~FesGpRequestMask) == expected[i]);
		}
		if (mode >= 1) {
			f.Reply(FesGpButtonUp);
			assert(f.driver.SetButtons(f.context, FesGpButtonUp, 1000000).error.code ==
				mister::ErrorCode::io_failed);
		}
	}
	StreamFixture missing;
	missing.descriptor.abi = {FesApplicationABIID, 1, 0};
	missing.descriptor.interfaces = {{FesApplicationInterfaceGamepadID, 1, 0, true}};
	assert(missing.Identify(1, 32768, 512, 2).code == mister::ErrorCode::core_mismatch);
	for (const unsigned extra : {1u, 4u, 8u, 16u, 256u}) {
		StreamFixture f;
		f.descriptor.abi = {FesApplicationABIID, 1, 0};
		f.descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true},
			{FesApplicationInterfaceGamepadID, 2, 0, false}};
		assert(f.Identify(1, 32768, 512, 2 | extra).code == mister::ErrorCode::core_mismatch);
	}
}

void TestApplicationAudioRequiresExactLiveCapability()
{
	for (const bool present : {false, true}) {
		StreamFixture f;
		f.descriptor.abi = {FesApplicationABIID, 1, 0};
		f.descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true},
			{FesApplicationInterfaceAudioPcmS16Stereo48kID, 1, 0, true}};
		const auto error = f.Identify(1, 32768, 512, present ? 18 : 2);
		assert(present ? error.ok() : error.code == mister::ErrorCode::core_mismatch);
		if (present) {
			f.Reply(0);
			assert(f.driver.Start(f.context, 1000000).error.ok());
			f.Reply(0);
			assert(f.driver.Quiesce(f.context, 1000000).error.ok());
		}
	}
}

void TestSimpleComputerAudioRequiresExactLiveCapability()
{
	for (const bool declared : {false, true}) {
	for (const bool live : {false, true}) {
		StreamFixture f;
		f.descriptor.interfaces.push_back(
			{FesSimpleComputerInterfaceAudioPcmS16Stereo48kID, 1, 0, true});
		if (!declared) f.descriptor.interfaces.pop_back();
		const auto error = f.Identify(1, 32768, 512,
			static_cast<std::uint16_t>(15 | (live ? FesSimpleComputerCapabilityAudioPcmS16Stereo48k : 0)));
		assert(error.ok() == (declared == live));
		if (!error.ok()) assert(error.code == mister::ErrorCode::core_mismatch);
	}
	}
}

void TestSimpleComputerDisplayRequiresExactLiveCapability()
{
 for(const auto& contract:std::vector<std::pair<const char*,std::uint16_t>>{
  {FesSimpleComputerInterfaceMemoryHpsDdrID,FesSimpleComputerCapabilityMemoryHpsDdr},
  {FesSimpleComputerInterfaceVideoSessionDisplayID,FesSimpleComputerCapabilityVideoSessionDisplay}})
  for(bool declared:{false,true})for(bool live:{false,true}) {
   StreamFixture f;
   if(declared)f.descriptor.interfaces.push_back({contract.first,1,0,true});
   const auto result=f.Identify(1,32768,512,15|(live?contract.second:0));
   assert(result.ok()==(declared==live));
   if(!result.ok())assert(result.code==mister::ErrorCode::core_mismatch);
  }
 for(bool drained:{false,true}) {
  StreamFixture f;
  f.descriptor.interfaces.pop_back(); // no stream discovery/release gate
  f.descriptor.interfaces.push_back({FesSimpleComputerInterfaceMemoryHpsDdrID,1,0,true});
  f.descriptor.interfaces.push_back({FesSimpleComputerInterfaceVideoSessionDisplayID,1,0,true});
  assert(f.Identify(1,32768,512,775).ok());
  const auto before=f.mmio.writes.size();
  f.Reply();f.Reply(drained?25:7);if(drained)f.Reply();
  const auto result=f.driver.Quiesce(f.context,1000000);
  assert(result.error.ok()==drained);
  assert(((f.mmio.writes[before+1].value>>24)&127)==FesSimpleComputerOpcodeMenuControl);
  assert(((f.mmio.writes[before+3].value>>24)&127)==FesSimpleComputerOpcodeMenuInfo);
  assert(f.mmio.writes.size()==before+(drained?6:4));
  if(drained)assert((f.mmio.writes.back().value&~FesGpRequestMask)==0x02000000);
 }
}

void TestApplicationMenuRequiresExactLiveCapability()
{
 for(const bool declared : {false,true}) for(const bool live : {false,true}) {
  StreamFixture f;
  f.descriptor.abi={FesApplicationABIID,1,0};
  f.descriptor.interfaces={{FesApplicationInterfaceVideoFixed720p60ID,1,0,true},{FesApplicationInterfaceMemoryHpsDdrID,1,0,true}};
  if(declared)f.descriptor.interfaces.push_back({FesApplicationInterfaceVideoMenuDisplayID,1,0,true});
  auto error=f.Identify(1,32768,512,258|(live?512:0));
  assert(error.ok()==(declared==live));
  if(!error.ok())assert(error.code==mister::ErrorCode::core_mismatch);
 }
 // The blitter bit is registered: declared and live must agree as well.
 for(const bool declared : {false,true}) for(const bool live : {false,true}) {
  StreamFixture f;
  f.descriptor.abi={FesApplicationABIID,1,0};
  f.descriptor.interfaces={{FesApplicationInterfaceVideoFixed720p60ID,1,0,true},{FesApplicationInterfaceMemoryHpsDdrID,1,0,true},{FesApplicationInterfaceVideoMenuDisplayID,1,0,true}};
  if(declared)f.descriptor.interfaces.push_back({FesApplicationInterfaceVideoMenuBlitterID,1,0,true});
  auto error=f.Identify(1,32768,512,770|(live?1024:0));
  assert(error.ok()==(declared==live));
  if(!error.ok())assert(error.code==mister::ErrorCode::core_mismatch);
 }
 // A running machine's session plane is bit 11, never the menu's bit 9.
 for(const bool declared : {false,true}) for(const bool live : {false,true}) {
  StreamFixture f;
  f.descriptor.abi={FesApplicationABIID,1,0};
  f.descriptor.interfaces={{FesApplicationInterfaceVideoFixed720p60ID,1,0,true},{FesApplicationInterfaceMemoryHpsDdrID,1,0,true}};
  if(declared)f.descriptor.interfaces.push_back({FesApplicationInterfaceVideoSessionDisplayID,1,0,true});
  auto error=f.Identify(1,32768,512,258|(live?2048:0));
  assert(error.ok()==(declared==live));
  if(!error.ok())assert(error.code==mister::ErrorCode::core_mismatch);
 }
}

void TestMenuQuiesceDrainsBeforeExecutionHold()
{
 for(bool drained : {false,true}) {
  StreamFixture f;
  f.descriptor.abi={FesApplicationABIID,1,0};
  f.descriptor.interfaces={{FesApplicationInterfaceVideoFixed720p60ID,1,0,true},{FesApplicationInterfaceMemoryHpsDdrID,1,0,true},{FesApplicationInterfaceVideoMenuDisplayID,1,0,true}};
  assert(f.Identify(1,32768,512,770).ok());
  const auto before=f.mmio.writes.size();
  f.Reply();f.Reply(drained?9:7);if(drained)f.Reply();
  const auto result=f.driver.Quiesce(f.context,1000000);
  assert(result.error.ok()==drained);
  const auto first=f.mmio.writes[before+1].value;
  assert(((first>>24)&127)==20&&(first&65535)==0);
  const auto second=f.mmio.writes[before+3].value;
  assert(((second>>24)&127)==18&&((second>>16)&255)==9);
  assert(f.mmio.writes.size()==before+(drained?6:4));
  if(drained){const auto last=f.mmio.writes.back().value;assert(((last>>24)&127)==2&&(last&65535)==0);}
 }
}

// A session plane's quiesce drains the plane the same way. A plane fault is
// sticky and never stops the machine, so it does not block the hold.
void TestApplicationSessionPlaneQuiesceToleratesAFault()
{
 for(bool faulted : {false,true}) {
  StreamFixture f;
  f.descriptor.abi={FesApplicationABIID,1,0};
  f.descriptor.interfaces={{FesApplicationInterfaceVideoFixed720p60ID,1,0,true},{FesApplicationInterfaceMemoryHpsDdrID,1,0,true},{FesApplicationInterfaceVideoSessionDisplayID,1,0,true}};
  assert(f.Identify(1,32768,512,258|2048).ok());
  const auto before=f.mmio.writes.size();
  f.Reply();f.Reply(std::uint16_t(9|(faulted?FesApplicationMenuStateFaulted:0)));f.Reply();
  const auto result=f.driver.Quiesce(f.context,1000000);
  assert(result.error.ok());
  const auto first=f.mmio.writes[before+1].value;
  assert(((first>>24)&127)==20&&(first&65535)==0);
  assert(f.mmio.writes.size()==before+6);
 }
}

void TestApplicationHpsDdrRequiresExactLiveCapability()
{
	static_assert(FesApplicationCapabilityMemoryHpsDdr == 0x100u,
		"fes.memory.hps-ddr is capability bit 8");
	for (const bool declared : {false, true}) {
		for (const bool live : {false, true}) {
			StreamFixture f;
			f.descriptor.abi = {FesApplicationABIID, 1, 0};
			f.descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true}};
			if (declared)
				f.descriptor.interfaces.push_back({FesApplicationInterfaceMemoryHpsDdrID, 1, 0, true});
			const std::uint16_t caps = FesApplicationCapabilityVideoFixed720p60 |
				(live ? FesApplicationCapabilityMemoryHpsDdr : 0u);
			const auto error = f.Identify(1, 32768, 512, caps);
			if (declared == live) {
				assert(error.ok());
				continue;
			}
			// A live bit without a declaration, or a declaration without the live
			// bit, is a different core: never release its ports.
			assert(error.code == mister::ErrorCode::core_mismatch);
			assert(error.expected == (declared ? "capabilities=258" : "capabilities=2"));
			assert(error.observed == (live ? "capabilities=258" : "capabilities=2"));
		}
	}
}

void TestStreamTransferBoundariesAndCRC()
{
	for (unsigned mode = 0; mode < 3; ++mode) {
	for (auto size : {1u, 3u, 511u, 512u, 513u, 16385u, 32768u}) {
		StreamFixture f;
		if (mode != 0) {
			f.descriptor.abi = {FesApplicationABIID, 1, 0};
			f.descriptor.interfaces.push_back({mode == 1 ? FesApplicationInterfaceGamepadID :
				FesApplicationInterfaceGamepadPortsID, 1, 0, true});
			if (mode == 2)
				f.descriptor.interfaces.push_back({FesApplicationInterfaceKeypadPortsID, 1, 0, true});
			f.descriptor.interfaces.push_back({FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true});
		}
		assert(f.Identify(1, 32768, 512, mode == 2 ? 110 : 15).ok());
		StreamFile file(size);
		mister::native::ComputerMediaSnapshot snapshot;
		assert(snapshot.Prepare(file.path, 1, 32768, f.clock, 1000000).ok());
		const auto start = f.mmio.writes.size();
		f.Reply(); // hold reset
		if (mode == 2) for (unsigned i = 0; i < 4; ++i) f.Reply();
		for (unsigned i = 0; i < 4; ++i) f.Reply();
		for (unsigned offset = 0; offset < size; offset += 512) {
			for (unsigned i = 0; i < 3; ++i) f.Reply();
			for (unsigned i = 0; i < (std::min(512u, size - offset) + 1) / 2; ++i) f.Reply();
		}
		f.Reply(); // commit
		f.Reply(); // release only after commit
		assert(f.driver.LoadMediaStream(snapshot, f.clock, 1000000).ok());
		std::size_t cursor = start;
		auto expect = [&](unsigned op, unsigned index, unsigned argument) {
			const auto word = f.mmio.writes[cursor + 1].value & ~FesGpRequestMask;
			assert(word == ((op << 24) | (index << 16) | argument));
			cursor += 2;
		};
		expect(2, 0, 0);
		if (mode == 2) for (unsigned port = 0; port < 2; ++port) {
			expect(13, port, 0);
			expect(14, port, 0);
		}
		expect(8, 0, size & 65535);
		expect(8, 1, size >> 16);
		expect(8, 2, snapshot.crc32() & 65535);
		expect(8, 3, snapshot.crc32() >> 16);
		if (size == 3) assert(snapshot.crc32() == 0x55bc801d);
		for (unsigned offset = 0; offset < size; offset += 512) {
			const auto length = std::min(512u, size - offset);
			expect(9, 0, offset & 65535);
			expect(9, 1, offset >> 16);
			expect(9, 2, length);
			for (unsigned byte = 0; byte < length; byte += 2)
				expect(10, byte / 2, ((byte + 1) & 255) |
					(byte + 1 < length ? ((byte + 2) & 255) << 8 : 0));
		}
		expect(11, 0, 0);
		expect(2, 0, 1);
		assert(cursor == f.mmio.writes.size());
	}
	}
	StreamFixture f;
	assert(f.Identify().ok());
	StreamFile file(32769);
	mister::native::ComputerMediaSnapshot snapshot;
	assert(snapshot.Prepare(file.path, 1, 33554432, f.clock, 1000000).ok());
	const auto before = f.mmio.writes.size();
	assert(!f.driver.LoadMediaStream(snapshot, f.clock, 1000000).ok());
	assert(f.mmio.writes.size() == before);
}

void TestStreamFailureAbortAndAmbiguousSession()
{
	{
		StreamFixture f;
		assert(f.Identify().ok());
		StreamFile file(3);
		mister::native::ComputerMediaSnapshot snapshot;
		assert(snapshot.Prepare(file.path, 1, 32768, f.clock, 1000000).ok());
		for (unsigned i = 0; i < 5; ++i) f.Reply(); // hold + Begin
		const auto before = f.mmio.writes.size();
		ScriptClock expired({1000000});
		const auto error = f.driver.LoadMediaStream(snapshot, expired, 1000000);
		assert(!error.ok() && error.message == "media snapshot read deadline exceeded");
		assert(f.mmio.writes.size() == before + 10); // no Chunk/Data/Commit/Release
		f.Reply();
		assert(f.driver.AbortMediaStream(1000000).ok());
	}
	// Hold, all Begin/Chunk/data words, commit and release are independent failure points.
	for (unsigned failure = 1; failure < 12; ++failure) {
		StreamFixture f;
		assert(f.Identify().ok());
		StreamFile file(3);
		mister::native::ComputerMediaSnapshot snapshot;
		assert(snapshot.Prepare(file.path, 1, 32768, f.clock, 1000000).ok());
		const auto before = f.mmio.writes.size();
		for (unsigned i = 0; i < failure; ++i) f.Reply();
		f.Reply(4, true);
		assert(!f.driver.LoadMediaStream(snapshot, f.clock, 1000000).ok());
		assert(f.mmio.writes.size() == before + 2 * (failure + 1));
		const auto stopped = f.mmio.writes.size();
		assert(!f.driver.LoadMediaStream(snapshot, f.clock, 1000000).ok());
		assert(!f.driver.LoadMedia({1}, 1000000).ok());
		assert(!f.driver.Start({}, 1000000).error.ok());
		assert(f.mmio.writes.size() == stopped);
		f.Reply();
		assert(f.driver.AbortMediaStream(1000000).ok());
		assert(f.driver.AbortMediaStream(1000000).ok());
		assert(f.mmio.writes.size() == stopped + 2);
	}
	StreamFixture f;
	assert(f.Identify().ok());
	StreamFile file(3);
	mister::native::ComputerMediaSnapshot snapshot;
	assert(snapshot.Prepare(file.path, 1, 32768, f.clock, 1000000).ok());
	f.Reply(); // hold; missing Begin ACK poisons the session
	assert(!f.driver.LoadMediaStream(snapshot, f.clock, 1000000).ok());
	const auto before = f.mmio.writes.size();
	assert(!f.driver.AbortMediaStream(1000000).ok());
	assert(!f.driver.LoadMediaStream(snapshot, f.clock, 1000000).ok());
	assert(f.mmio.writes.size() == before);
}

void TestControllerPortsValidateAndNeutralize()
{
	for (const unsigned live : {2u, 34u, 66u, 98u}) {
		StreamFixture f;
		f.descriptor.abi = {FesApplicationABIID, 1, 0};
		f.descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true},
			{FesApplicationInterfaceGamepadPortsID, 1, 0, true}};
		const auto error = f.Identify(1, 32768, 512, live);
		assert(live == 34 ? error.ok() : error.code == mister::ErrorCode::core_mismatch);
	}
	for (bool keypad : {false, true}) {
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		const std::string build(32, '0');
		auto descriptor = Descriptor(build);
		descriptor.abi = {FesApplicationABIID, 1, 0};
		descriptor.interfaces[0].id = FesApplicationInterfaceGamepadPortsID;
		if (keypad) descriptor.interfaces.push_back({FesApplicationInterfaceKeypadPortsID, 1, 0, true});
		auto words = IdentityWords(build);
		words[FesGpIdentityAbiTagIndex] = FesApplicationAbiTag;
		words[FesGpIdentityCapabilitiesIndex] = 2 | 32 | (keypad ? 64 : 0);
		ScriptIdentity(&mmio, words);
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Identify(context, 10000).error.ok());
		const auto before = mmio.writes.size();
		assert(!driver.SetController(2, 0, 0, 10000).ok());
		assert(!driver.SetController(0, 256, 0, 10000).ok());
		assert(!driver.SetController(0, 0, 4096, 10000).ok());
		if (!keypad) assert(!driver.SetController(0, 1, 1, 10000).ok());
		assert(mmio.writes.size() == before);
		bool toggle = false;
		auto reply = [&] { toggle = !toggle; PushCompleted(&mmio, toggle, 0); };
		for (unsigned port = 0; port < 2; ++port) {
			reply(); if (keypad) reply();
			const auto offset = mmio.writes.size();
			assert(driver.SetController(port, 0xa5, keypad ? 0x801 : 0, 10000).ok());
			assert((mmio.writes[offset].value & ~FesGpRequestMask) == (13u << 24 | port << 16 | 0xa5));
			if (keypad) assert((mmio.writes[offset + 2].value & ~FesGpRequestMask) == (14u << 24 | port << 16 | 0x801));
		}
		// Start neutralizes both ports before release; Quiesce holds first and
		// explicitly clears both ports before the next core can be programmed.
		auto check_word = [&](std::size_t offset, unsigned opcode, unsigned port, unsigned value) {
			assert((mmio.writes[offset].value & ~FesGpRequestMask) ==
				((opcode << 24) | (port << 16) | value));
		};
		const auto start_offset = mmio.writes.size();
		for (unsigned i = 0; i < (keypad ? 5u : 3u); ++i) reply();
		assert(driver.Start(context, 10000).error.ok());
		std::size_t cursor = start_offset;
		for (unsigned port = 0; port < 2; ++port) {
			check_word(cursor, 13, port, 0); cursor += 2;
			if (keypad) { check_word(cursor, 14, port, 0); cursor += 2; }
		}
		check_word(cursor, 2, 0, 1); cursor += 2;
		assert(cursor == mmio.writes.size());
		for (unsigned i = 0; i < (keypad ? 5u : 3u); ++i) reply();
		assert(driver.Quiesce(context, 10000).error.ok());
		check_word(cursor, 2, 0, 0); cursor += 2;
		for (unsigned port = 0; port < 2; ++port) {
			check_word(cursor, 13, port, 0); cursor += 2;
			if (keypad) { check_word(cursor, 14, port, 0); cursor += 2; }
		}
		assert(cursor == mmio.writes.size());
	}
}

void TestControllerPartialDeliveryNeverRetries()
{
	for (const bool timeout : {false, true}) {
		StreamFixture f;
		f.descriptor.abi = {FesApplicationABIID, 1, 0};
		f.descriptor.interfaces = {{FesApplicationInterfaceVideoFixed720p60ID, 1, 0, true},
			{FesApplicationInterfaceGamepadPortsID, 1, 0, true},
			{FesApplicationInterfaceKeypadPortsID, 1, 0, true}};
		assert(f.Identify(1, 32768, 512, 98).ok());
		f.Reply(); // digital command completes
		if (!timeout) f.Reply(1); // keypad acknowledgement must be zero
		const auto before = f.mmio.writes.size();
		assert(f.driver.SetController(1, 16, 2048, 1000000).code == mister::ErrorCode::io_failed);
		assert(f.mmio.writes.size() == before + 4); // exactly one of each command
		if (timeout) {
			assert(!f.driver.SetController(1, 16, 2048, 1000000).ok());
			assert(!f.driver.Quiesce(f.context, 1000000).error.ok());
			assert(f.mmio.writes.size() == before + 4); // poisoned mailbox never replays
		} else {
			// A malformed semantic response has stable transport; lifecycle can
			// still hold and neutralize safely, without replaying the snapshot.
			for (unsigned i = 0; i < 5; ++i) f.Reply();
			assert(f.driver.Quiesce(f.context, 1000000).error.ok());
			assert(f.mmio.writes.size() == before + 14);
		}
	}
}

mister::native::CoreDescriptor ComputerMediaDescriptor(const std::string& build_id)
{
	mister::native::CoreDescriptor descriptor;
	descriptor.core.id = "fes.zx81";
	descriptor.abi = {FesSimpleComputerABIID, FesSimpleComputerABIMajor,
		FesSimpleComputerABIMinor};
	descriptor.interfaces = {
		{FesSimpleComputerInterfaceKeyboardID,
			FesSimpleComputerInterfaceKeyboardMajor,
			FesSimpleComputerInterfaceKeyboardMinor, true},
		{FesSimpleComputerInterfaceVideoFixed720p60ID,
			FesSimpleComputerInterfaceVideoFixed720p60Major,
			FesSimpleComputerInterfaceVideoFixed720p60Minor, true},
		{FesSimpleComputerInterfaceMediaBlobID,
			FesSimpleComputerInterfaceMediaBlobMajor,
			FesSimpleComputerInterfaceMediaBlobMinor, true},
	};
	descriptor.build.id = build_id;
	return descriptor;
}

std::vector<std::uint16_t> ComputerIdentityWords(const std::string& build_id)
{
	std::vector<std::uint16_t> words = IdentityWords(build_id);
	words[FesGpIdentityAbiTagIndex] =
		static_cast<std::uint16_t>(FesSimpleComputerAbiTag);
	words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
		FesSimpleComputerCapabilityKeyboard |
		FesSimpleComputerCapabilityVideoFixed720p60 |
		FesSimpleComputerCapabilityMediaBlob);
	return words;
}

struct ComputerClearFixture {
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp;
	mister::native::FesGpCoreDriver driver;
	mister::native::CoreDescriptor descriptor;
	mister::native::CoreDriverContext context;
	std::vector<std::uint16_t> words;

	ComputerClearFixture()
		: gp(mmio, clock), driver(gp)
	{
		const std::string build_id(32, 'a');
		descriptor = ComputerMediaDescriptor(build_id);
		words = ComputerIdentityWords(build_id);
		context.descriptor = &descriptor;
		ScriptIdentity(&mmio, words);
		assert(driver.Identify(context, 100000).error.ok());
		bool toggle = false;
		for (int i = 0; i < 5; ++i) {
			toggle = !toggle;
			PushCompleted(&mmio, toggle, 0);
		}
		assert(driver.LoadMedia(std::vector<std::uint8_t>{0x10, 0x11}, 100000).ok());
	}
};

void TestClearMediaDistinguishesBusyFromUnavailable()
{
	{
		ComputerClearFixture f;
		f.mmio.PushReadError(kSpiGpiAddress,
			{mister::ErrorCode::io_failed, "MMIO read failed"});
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message == "MMIO read failed");
		assert(error.phase == "input");
	}
	{
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		// The direct eject index was sent, but its response becomes ambiguous.
		// Preserve that outcome instead of reporting a definite no-op busy.
		f.mmio.PushReadError(kSpiGpiAddress,
			{mister::ErrorCode::io_failed, "FES GP exchange state is ambiguous"});
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message == "FES GP exchange state is ambiguous");
		assert(error.phase == "input");
		assert(f.mmio.writes.size() == start + 2);
	}
	{
		ComputerClearFixture f;
		// A completed exchange whose payload is not the clear ACK is not a
		// transport glitch. It stays io_failed so the host does not retry it
		// as loader contention.
		PushCompleted(&f.mmio, false, 1);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message == "FES computer media clear failed");
		assert(error.phase == "input");
	}
	{
		ComputerClearFixture f;
		assert(f.driver.SetKeyboardMatrix(1, 100000).code ==
			mister::ErrorCode::io_failed);
		assert(f.gp.Poisoned());
		f.mmio.PushRead(kSpiGpiAddress, FesGpSignature);
		f.mmio.PushRead(kSpiGpiAddress, FesGpSignature);
		f.mmio.PushRead(kSpiGpiAddress, FesGpSignature);
		ScriptIdentity(&f.mmio, f.words);
		PushCompleted(&f.mmio, true, 0);
		const auto recovered = f.driver.ClearMedia(100000);
		assert(recovered.ok());
		assert(!f.gp.Poisoned());
		assert((f.mmio.writes.back().value & 0x7fffffff) == 0x04010000);
	}
	{
		// HIL ffecd661: clear_media io_failed "FES GP command rejected with
		// response 2". That word is invalid index. A core sealed before
		// MediaEjectIndex rejects index 1 before media_busy, so the legacy
		// control-index begin is the eject that can succeed.
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&f.mmio, true, 0);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.ok());
		assert(f.mmio.writes.size() == start + 4);
		assert((f.mmio.writes[start].value & 0x7fffffff) == 0x04010000);
		assert((f.mmio.writes[start + 2].value & 0x7fffffff) == 0x04000000);
	}
	{
		// A legacy core rejects MediaEjectIndex with invalid-index, then its
		// control-index eject is sent once. An unusable response on that
		// fallback is uncertain too.
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message.find("invalid FES GP response signature") != std::string::npos);
		assert(error.phase == "input");
		assert(f.mmio.writes.size() == start + 4);
		assert((f.mmio.writes[start].value & 0x7fffffff) == 0x04010000);
		assert((f.mmio.writes[start + 2].value & 0x7fffffff) == 0x04000000);
	}
	{
		// Same core, loader still copying: legacy eject returns invalid state
		// (response 4) and must be retryable busy, not unavailable.
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&f.mmio, true,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidState), true);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::busy);
		assert(error.message == "tape loader is busy");
		assert(error.phase == "input");
		assert(f.mmio.writes.size() == start + 4);
	}
	{
		// Invalid argument on the eject index is not a missing-index core.
		// Do not send the legacy begin; that shape is a different command.
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message == "FES GP command rejected with response 3");
		assert(error.phase == "input");
		assert(f.mmio.writes.size() == start + 2);
	}
	{
		// HIL 6a5bc10d idle loader: eject index returns 2, then control-index
		// begin with argument 0 returns 3. That sealed mailbox has no
		// media_busy sample. The runtime clock advances through the longest
		// $0347 copy, then control-index begin of MediaMinBytes drops
		// readiness. Do not commit.
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&f.mmio, true,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		PushCompleted(&f.mmio, false, 0);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.ok());
		assert(f.mmio.writes.size() == start + 6);
		assert((f.mmio.writes[start].value & 0x7fffffff) == 0x04010000);
		assert((f.mmio.writes[start + 2].value & 0x7fffffff) == 0x04000000);
		assert((f.mmio.writes[start + 4].value & 0x7fffffff) ==
			(0x04000000u | static_cast<std::uint32_t>(FesSimpleComputerMediaMinBytes)));
	}
	{
		// Production SteadyClock truncates to whole milliseconds, so the
		// sample after argument 0 repeats. That repeat is not a stall: the
		// clock still advances through the copy bound and the minimum begin
		// is issued. This is the idle-after-LOAD clear.
		mister_test::FakeMmio mmio;
		PlateauClock clock(2);
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		const std::string build_id(32, 'b');
		auto descriptor = ComputerMediaDescriptor(build_id);
		const auto words = ComputerIdentityWords(build_id);
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		ScriptIdentity(&mmio, words);
		assert(driver.Identify(context, 100000).error.ok());
		bool toggle = false;
		for (int i = 0; i < 5; ++i) {
			toggle = !toggle;
			PushCompleted(&mmio, toggle, 0);
		}
		assert(driver.LoadMedia(std::vector<std::uint8_t>{0x10, 0x11}, 100000).ok());
		const std::size_t start = mmio.writes.size();
		PushCompleted(&mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&mmio, true,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		PushCompleted(&mmio, false, 0);
		const auto error = driver.ClearMedia(100000);
		assert(error.ok());
		assert(mmio.writes.size() == start + 6);
		assert((mmio.writes[start].value & 0x7fffffff) == 0x04010000);
		assert((mmio.writes[start + 2].value & 0x7fffffff) == 0x04000000);
		assert((mmio.writes[start + 4].value & 0x7fffffff) ==
			(0x04000000u | static_cast<std::uint32_t>(FesSimpleComputerMediaMinBytes)));
	}
	{
		// Repeated millisecond readings must not fail the wait on the first
		// pair. A later sample that reaches the target completes it.
		mister_test::FakeMmio mmio;
		ScriptClock clock(std::vector<std::uint64_t>{10, 10, 10, 18});
		mister::native::FesGp gp(mmio, clock);
		assert(gp.WaitUntilMs(18, 100000).ok());
	}
	{
		// Part of the bound, then a flat clock, has not shown the copy
		// finished. The caller must not treat that as idle.
		mister_test::FakeMmio mmio;
		CeilingClock clock(4);
		mister::native::FesGp gp(mmio, clock);
		const auto error = gp.WaitUntilMs(10, 100000);
		assert(!error.ok());
		assert(mmio.writes.empty());
	}
	{
		// Same sealed path, but the runtime clock does not advance, so the
		// longest $0347 copy cannot be shown to have finished. Do not issue
		// the minimum begin: on this mailbox that command clears media_ready
		// and media_size even while LOAD is copying.
		mister_test::FakeMmio mmio;
		ScriptClock clock(std::vector<std::uint64_t>{1000});
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		const std::string build_id(32, 'a');
		auto descriptor = ComputerMediaDescriptor(build_id);
		const auto words = ComputerIdentityWords(build_id);
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		ScriptIdentity(&mmio, words);
		assert(driver.Identify(context, 100000).error.ok());
		bool toggle = false;
		for (int i = 0; i < 5; ++i) {
			toggle = !toggle;
			PushCompleted(&mmio, toggle, 0);
		}
		assert(driver.LoadMedia(std::vector<std::uint8_t>{0x10, 0x11}, 100000).ok());
		const std::size_t start = mmio.writes.size();
		PushCompleted(&mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&mmio, true,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		const auto error = driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::busy);
		assert(error.message == "tape loader is busy");
		assert(error.phase == "input");
		assert(mmio.writes.size() == start + 4);
		assert((mmio.writes[start].value & 0x7fffffff) == 0x04010000);
		assert((mmio.writes[start + 2].value & 0x7fffffff) == 0x04000000);
	}
	{
		// After the copy bound has elapsed, a minimum begin the core rejects
		// as invalid state is still retryable busy, not unavailable.
		ComputerClearFixture f;
		const std::size_t start = f.mmio.writes.size();
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&f.mmio, true,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidState), true);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::busy);
		assert(error.message == "tape loader is busy");
		assert(error.phase == "input");
		assert(f.mmio.writes.size() == start + 6);
	}
	{
		// Response 3 on the minimum begin is still invalid argument, not
		// busy. Stop there; do not invent another eject shape.
		ComputerClearFixture f;
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidIndex), true);
		PushCompleted(&f.mmio, true,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		PushCompleted(&f.mmio, false,
			static_cast<std::uint16_t>(FesSimpleComputerErrorInvalidArgument), true);
		const auto error = f.driver.ClearMedia(100000);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.phase == "input");
		assert(error.message.find("sealed media begin") != std::string::npos);
		assert(error.message.find("response 3") != std::string::npos);
		assert(error.message.find("tape loader") == std::string::npos);
	}
}

// ---- fes.computer 1.0 ----------------------------------------------------

struct ComputerExchange {
	std::string name;
	unsigned opcode, index, argument, error, data;
	std::uint32_t settled, toggled, gpi;
};

struct ComputerScenario {
	std::uint16_t capabilities = 0;
	std::map<unsigned, std::pair<std::uint32_t, std::uint32_t>> units;
	std::vector<ComputerExchange> exchanges;
	bool final_held = true;
 unsigned final_mouse_buttons = 0;
 std::int32_t final_mouse_x = 0, final_mouse_y = 0;
	std::vector<std::uint16_t> final_rows, final_ports;
	std::map<unsigned, std::pair<unsigned, std::uint32_t>> final_units;
	const ComputerExchange& Named(const std::string& name) const
	{
		for (const auto& exchange : exchanges)
			if (exchange.name == name) return exchange;
		fprintf(stderr, "missing fixture exchange %s\n", name.c_str());
		abort();
	}
};

std::vector<std::uint16_t> NumberList(const std::string& text)
{
	std::vector<std::uint16_t> values;
	std::size_t start = 0;
	while (start < text.size()) {
		const auto end = text.find(',', start);
		values.push_back(static_cast<std::uint16_t>(std::stoul(text.substr(start, end - start))));
		if (end == std::string::npos) break;
		start = end + 1;
	}
	return values;
}

// The shared golden file is sorted-key JSON; whitespace is not significant.
std::vector<ComputerScenario> ReadComputerScenarios()
{
	const auto source = std::regex_replace(ReadFile(
		"tests/fixtures/fes-computer-v1/exchanges.json"), std::regex("[[:space:]]"), "");
	assert(source.find("\"abi\":{\"id\":\"fes.computer\",\"major\":1,\"minor\":0,\"tag\":4}") !=
		std::string::npos);
	std::vector<std::size_t> starts;
	for (auto at = source.find("{\"build_id\":"); at != std::string::npos;
		at = source.find("{\"build_id\":", at + 1))
		starts.push_back(at);
	assert(starts.size() == 3);
	starts.push_back(source.size());
	const std::regex row("\\{\"argument\":([0-9]+),\"data\":([0-9]+),\"error\":([0-9]+),"
		"\"gpi\":([0-9]+),\"gpo\":\\[([0-9]+),([0-9]+)\\],\"index\":([0-9]+),"
		"\"name\":\"([^\"]+)\",\"opcode\":([0-9]+)\\}");
	const std::regex unit("\\{\"max\":([0-9]+),\"min\":([0-9]+),\"unit\":([0-9]+)\\}");
	const std::regex final_state("\"final\":\\{\"controller_ports\":\\[([0-9,]+)\\],"
		"\"held\":([a-z]+),\"keyboard_rows\":\\[([0-9,]+)\\],"
		"\"mouse_buttons\":[0-9]+,\"mouse_motion\":\\[-?[0-9]+,-?[0-9]+\\],"
		"\"unit_sha_crc32\":\\{([^}]*)\\},\"unit_states\":\\{([^}]*)\\}\\}");
	const std::regex keyed("\"([0-9]+)\":([0-9]+)");
	std::vector<ComputerScenario> result;
	for (std::size_t index = 0; index + 1 < starts.size(); ++index) {
		const auto text = source.substr(starts[index], starts[index + 1] - starts[index]);
		ComputerScenario scenario;
		std::smatch match;
		assert(std::regex_search(text, match, std::regex("\"capabilities\":([0-9]+)")));
		scenario.capabilities = static_cast<std::uint16_t>(std::stoul(match[1]));
		assert(text.find("\"initial_request_toggle\":false") != std::string::npos);
		for (std::sregex_iterator it(text.begin(), text.end(), row), end; it != end; ++it) {
			const auto& m = *it;
			scenario.exchanges.push_back({m[8].str(),
				static_cast<unsigned>(std::stoul(m[9])), static_cast<unsigned>(std::stoul(m[7])),
				static_cast<unsigned>(std::stoul(m[1])), static_cast<unsigned>(std::stoul(m[3])),
				static_cast<unsigned>(std::stoul(m[2])),
				static_cast<std::uint32_t>(std::stoul(m[5])), static_cast<std::uint32_t>(std::stoul(m[6])),
				static_cast<std::uint32_t>(std::stoul(m[4]))});
		}
		for (std::sregex_iterator it(text.begin(), text.end(), unit), end; it != end; ++it)
			scenario.units[static_cast<unsigned>(std::stoul((*it)[3]))] = {
				static_cast<std::uint32_t>(std::stoul((*it)[2])),
				static_cast<std::uint32_t>(std::stoul((*it)[1]))};
		assert(std::regex_search(text, match, final_state));
		scenario.final_ports = NumberList(match[1]);
		assert(match[2] == "true" || match[2] == "false");
		scenario.final_held = match[2] == "true";
		scenario.final_rows = NumberList(match[3]);
		const std::string crcs = match[4], states = match[5];
		for (std::sregex_iterator it(states.begin(), states.end(), keyed), end; it != end; ++it)
			scenario.final_units[static_cast<unsigned>(std::stoul((*it)[1]))].first =
				static_cast<unsigned>(std::stoul((*it)[2]));
		for (std::sregex_iterator it(crcs.begin(), crcs.end(), keyed), end; it != end; ++it)
			scenario.final_units[static_cast<unsigned>(std::stoul((*it)[1]))].second =
				static_cast<std::uint32_t>(std::stoul((*it)[2]));
		assert(std::regex_search(text, match, std::regex("\"mouse_buttons\":([0-9]+),\"mouse_motion\":\\[(-?[0-9]+),(-?[0-9]+)\\]")));
        scenario.final_mouse_buttons = std::stoul(match[1]);
        scenario.final_mouse_x = std::stol(match[2]);
        scenario.final_mouse_y = std::stol(match[3]);
        result.push_back(std::move(scenario));
	}
	assert(result[0].exchanges.size() == 34 && result[1].exchanges.size() == 624);
	assert(result[0].capabilities == 15 && result[1].capabilities == 17);
	assert(result[1].units.size() == 1 && result[1].units.at(0).first == 1 &&
		result[1].units.at(0).second == 1030);
	return result;
}

std::string ComputerPayload(std::size_t size)
{
	std::string bytes(size, '\0');
	for (std::size_t i = 0; i < size; ++i)
		bytes[i] = static_cast<char>((7 * i + (i >> 8)) & 0xff);
	return bytes;
}

struct ComputerMediaFile {
	std::string path;
	explicit ComputerMediaFile(const std::string& bytes)
	{
		char pattern[] = "/tmp/libmister-computer-media-XXXXXX";
		const int fd = mkstemp(pattern);
		assert(fd >= 0);
		path = pattern;
		assert(write(fd, bytes.data(), bytes.size()) == static_cast<ssize_t>(bytes.size()));
		assert(close(fd) == 0);
	}
	~ComputerMediaFile() { assert(unlink(path.c_str()) == 0); }
};

mister::native::CoreDescriptor ComputerDescriptor(std::initializer_list<const char*> required)
{
	auto descriptor = Descriptor("00112233445566778899aabbccddeeff");
	descriptor.core.id = "fes.apple2";
	descriptor.abi = {FesComputerABIID, 1, 0};
	descriptor.interfaces.clear();
	for (const char* id : required) descriptor.interfaces.push_back({id, 1, 0, true});
	// Manifest-only and unknown optional declarations grant no capability bit.
	descriptor.interfaces.push_back({"fes.expansion.apple2-bus", 1, 0, false});
	descriptor.interfaces.push_back({"vendor.optional", 3, 1, false});
	return descriptor;
}

constexpr std::uint64_t kComputerDeadline = 1000000000ull;

struct ComputerFixture {
	ComputerFixture(std::uint32_t capabilities,
		std::map<unsigned, std::pair<std::uint32_t, std::uint32_t>> units,
		mister::native::CoreDescriptor declared)
		: endpoint(capabilities, std::move(units), "00112233445566778899aabbccddeeff",
			static_cast<std::uint16_t>(declared.abi.minor)), gp(endpoint, clock), driver(gp),
		  descriptor(std::move(declared))
	{
		context.descriptor = &descriptor;
	}
	mister::Error Insert(const std::string& bytes, unsigned unit = 0,
		std::uint32_t maximum = 1030, std::uint64_t budget = 10000)
	{
		ComputerMediaFile file(bytes);
		mister::native::ComputerMediaSnapshot snapshot;
		assert(snapshot.Prepare(file.path, 1, maximum, clock, kComputerDeadline).ok());
		return driver.InsertMedia(static_cast<std::uint8_t>(unit), snapshot, clock,
			kComputerDeadline, budget);
	}
	std::vector<mister_test::ComputerEndpoint::Request> Since(std::size_t start) const
	{
		return {endpoint.requests.begin() + static_cast<std::ptrdiff_t>(start), endpoint.requests.end()};
	}
	mister_test::ComputerEndpoint endpoint;
	TickClock clock;
	mister::native::FesGp gp;
	mister::native::FesGpCoreDriver driver;
	mister::native::CoreDescriptor descriptor;
	mister::native::CoreDriverContext context;
};

bool SameRequest(const mister_test::ComputerEndpoint::Request& request,
	const ComputerExchange& exchange)
{
	return request.opcode == exchange.opcode && request.index == exchange.index &&
		request.argument == exchange.argument;
}

void ExpectRequests(const std::vector<mister_test::ComputerEndpoint::Request>& observed,
	const ComputerScenario& scenario, const std::vector<std::string>& names)
{
	assert(observed.size() == names.size());
	for (std::size_t i = 0; i < names.size(); ++i)
		assert(SameRequest(observed[i], scenario.Named(names[i])));
}

void ExpectFinalState(const mister_test::ComputerEndpoint& endpoint,
	const ComputerScenario& scenario)
{
	assert(endpoint.held == scenario.final_held);
	assert(endpoint.rows == scenario.final_rows);
	assert(endpoint.ports == scenario.final_ports);
 assert(endpoint.mouse_buttons == scenario.final_mouse_buttons);
 assert(endpoint.mouse_x == scenario.final_mouse_x && endpoint.mouse_y == scenario.final_mouse_y);
	for (const auto& unit : scenario.final_units) {
		assert(endpoint.unit(unit.first).state == unit.second.first);
		assert(endpoint.UnitCrc(unit.first) == unit.second.second);
	}
}

void TestComputerKeyboardOrderedSnapshots()
{
	// A row can settle on the FPGA for milliseconds before the next GP
	// transaction. Exercise both ABI minors and inspect every intermediate
	// state, including a same-row swap and a failed modifier exchange.
	for (unsigned minor : {0u, 1u}) {
		auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
			FesComputerInterfaceKeyboardHidID});
		descriptor.abi.minor = static_cast<std::uint16_t>(minor);
		ComputerFixture f(FesComputerCapabilityVideoFixed720p60 |
			FesComputerCapabilityKeyboardHid, {}, std::move(descriptor));
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		using RowWrite = std::pair<unsigned, unsigned>;
		auto change = [&](const mister::KeyboardHidRows& target,
			const std::vector<RowWrite>& expected) {
			const auto start = f.endpoint.requests.size();
			auto before = f.endpoint.rows;
			std::vector<std::vector<std::uint16_t>> observed;
			std::vector<std::uint64_t> times;
			f.endpoint.reject_request = [&](const mister_test::ComputerEndpoint::Request& request) {
				if (request.opcode == FesComputerOpcodeKeyboardHid) {
					observed.push_back(f.endpoint.rows);
					times.push_back(f.clock.now_);
					f.clock.now_ += 3; // greater than the core's debounce interval
				}
				return 0u;
			};
			assert(f.driver.SetKeyboardHid(target, kComputerDeadline).ok());
			f.endpoint.reject_request = {};
			const auto written = f.Since(start);
			assert(written.size() == expected.size() && observed.size() == expected.size());
			for (std::size_t i = 0; i < expected.size(); ++i) {
				assert(written[i].opcode == FesComputerOpcodeKeyboardHid &&
					written[i].index == expected[i].first && written[i].argument == expected[i].second);
				assert(observed[i] == before);
				before[expected[i].first] = static_cast<std::uint16_t>(expected[i].second);
				if (i) assert(times[i] >= times[i - 1] + 3);
			}
			assert(f.endpoint.rows == before);
		};

		mister::KeyboardHidRows target{};
		target[0] = 0x0010; target[8] = 0x0002; // Shift+A
		std::vector<RowWrite> initial;
		for (unsigned row = 0; row < 9; ++row) initial.emplace_back(row, 0);
		initial.emplace_back(8, 2); initial.emplace_back(0, 0x10);
		change(target, initial); // unknown state: neutralize first
		change(target, {});      // known identical snapshot is a no-op

		target[0] = 0x0020; target[8] = 0; // Shift+A -> B
		change(target, {{0, 0}, {8, 0}, {0, 0x20}});
		target[0] = 0x00c0; // B -> C+D in the same row
		change(target, {{0, 0}, {0, 0xc0}});
		target[0] = 0x0040; target[8] = 0x0003; // release D; press Ctrl+Shift
		change(target, {{0, 0x40}, {8, 3}});
		target[0] = 0x0080; target[8] = 0x0024; // C+Ctrl+Shift -> D+Alt+right Shift
		change(target, {{0, 0}, {8, 0}, {8, 0x24}, {0, 0x80}});

		bool reject = true;
		f.endpoint.reject_request = [&](const mister_test::ComputerEndpoint::Request& request) {
			if (reject && request.opcode == FesComputerOpcodeKeyboardHid && request.index == 8) {
				reject = false; return unsigned(FesComputerErrorInvalidState);
			}
			return 0u;
		};
		target[0] = 0x0020; target[8] = 0;
		assert(f.driver.SetKeyboardHid(target, kComputerDeadline).code == mister::ErrorCode::io_failed);
		f.endpoint.reject_request = {};
		std::vector<RowWrite> retry;
		for (unsigned row = 0; row < 9; ++row) retry.emplace_back(row, 0);
		retry.emplace_back(0, 0x20);
		change(target, retry); // failure made the cache unknown again
		change(target, {});

		// The core may accept a row even when the transport loses its reply.
		// The GP becomes poisoned, and a retry must not replay that edge.
		f.endpoint.fail_after_request = [](const mister_test::ComputerEndpoint::Request& request) {
			return request.opcode == FesComputerOpcodeKeyboardHid && request.index == 8;
		};
		target[8] = 2;
		assert(f.driver.SetKeyboardHid(target, kComputerDeadline).code == mister::ErrorCode::io_failed);
		assert(f.gp.Poisoned() && f.endpoint.rows[8] == 2);
		f.endpoint.fail_after_request = {};
		const auto before_retry = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(target, kComputerDeadline).code == mister::ErrorCode::io_failed);
		assert(f.endpoint.requests.size() == before_retry);
	}
}

void TestComputerReplaysSharedWireFixturesThroughDriver()
{
	const auto scenarios = ReadComputerScenarios();
	for (const auto& scenario : scenarios) {
		// Transport replay: exact GPO words, toggle, error flag and response.
		{
			mister_test::FakeMmio mmio;
			TickClock clock;
			mister::native::FesGp gp(mmio, clock);
			for (const auto& exchange : scenario.exchanges) {
				assert(exchange.gpi == (FesComputerSignature |
					((exchange.toggled & FesComputerRequestMask) ? FesComputerAckMask : 0u) |
					(exchange.error ? FesComputerErrorMask : 0u) | exchange.data));
				PushCompleted(&mmio, (exchange.gpi & FesGpAckMask) != 0,
					static_cast<std::uint16_t>(exchange.data), exchange.error != 0);
				const auto before = mmio.writes.size();
				std::uint16_t response = 0xffff;
				const auto error = gp.Exchange(static_cast<std::uint8_t>(exchange.opcode),
					static_cast<std::uint8_t>(exchange.index),
					static_cast<std::uint16_t>(exchange.argument), kComputerDeadline, &response);
				assert(error.ok() == (exchange.error == 0));
				assert(response == exchange.data);
				assert(mmio.writes[before].value == exchange.settled);
				assert(mmio.writes[before + 1].value == exchange.toggled);
			}
		}
		// The test endpoint reproduces every golden response and final state.
		{
			mister_test::ComputerEndpoint endpoint(scenario.capabilities, scenario.units);
			TickClock clock;
			mister::native::FesGp gp(endpoint, clock);
			for (const auto& exchange : scenario.exchanges) {
				std::uint16_t response = 0xffff;
				const auto error = gp.Exchange(static_cast<std::uint8_t>(exchange.opcode),
					static_cast<std::uint8_t>(exchange.index),
					static_cast<std::uint16_t>(exchange.argument), kComputerDeadline, &response);
				assert(error.ok() == (exchange.error == 0) && response == exchange.data);
				assert(endpoint.writes[endpoint.writes.size() - 2] == exchange.settled);
				assert(endpoint.writes.back() == exchange.toggled);
			}
			ExpectFinalState(endpoint, scenario);
		}
	}

	// Driver replay, keyboard and controllers: identity, HID row deltas,
	// controller ports, release and hold against the reference endpoint.
	const auto& input = scenarios[0];
	{
		ComputerFixture f(input.capabilities, input.units, ComputerDescriptor({
			FesComputerInterfaceVideoFixed720p60ID, FesComputerInterfaceKeyboardHidID,
			FesComputerInterfaceGamepadPortsID, FesComputerInterfaceAudioPcmS16Stereo48kID}));
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.home_computer() && f.driver.observed_capabilities() == 15);
		assert(f.driver.media_units().empty());
		for (unsigned word = 0; word < 16; ++word)
			assert(SameRequest(f.endpoint.requests[word], input.exchanges[word]));
		mister::KeyboardHidRows rows{};
		rows[0] = 0x0010; // usage 0x04 'A'
		rows[8] = 0x0002; // left shift
		auto start = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(rows, kComputerDeadline).ok());
		auto written = f.Since(start);
		assert(written.size() == 11); // unknown state: neutralize all, then shift and A
		for (unsigned row = 0; row < 9; ++row)
			assert(written[row].opcode == FesComputerOpcodeKeyboardHid && written[row].index == row &&
				written[row].argument == 0);
		assert(SameRequest(written[9], input.Named("keyboard-left-shift")));
		assert(SameRequest(written[10], input.Named("keyboard-a-held")));
		start = f.endpoint.requests.size();
		assert(f.driver.SetController(0, 0x11, 0, kComputerDeadline).ok());
		assert(f.driver.SetController(1, 0x28, 0, kComputerDeadline).ok());
		ExpectRequests(f.Since(start), input, {"controller-port0", "controller-port1"});
		start = f.endpoint.requests.size();
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		ExpectRequests(f.Since(start), input, {"release"}); // no media gate or neutral writes
		assert(!f.endpoint.held);
		rows[2] = 0x0100; // Return
		start = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(rows, kComputerDeadline).ok());
		assert(f.Since(start).size() == 12); // neutralize all, then shift, A and Return
		assert(SameRequest(f.Since(start)[11], input.Named("keyboard-return-while-running")));
		start = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(rows, kComputerDeadline).ok());
		assert(f.Since(start).empty());
		rows[0] = 0;
		rows[8] = 0;
		assert(f.driver.SetKeyboardHid(rows, kComputerDeadline).ok());
		written = f.Since(start);
		assert(written.size() == 2 && written[0].index == 0 && written[1].index == 8);
		assert(f.endpoint.rows == std::vector<std::uint16_t>({0, 0, 0x100, 0, 0, 0, 0, 0, 0}));
		// Hold neutralizes keys and ports in the core; the host treats them as neutral.
		start = f.endpoint.requests.size();
		assert(f.driver.Quiesce(f.context, kComputerDeadline).error.ok());
		ExpectRequests(f.Since(start), input, {"hold-neutralises-input"});
		assert(f.endpoint.rows == std::vector<std::uint16_t>(9, 0));
		assert(f.endpoint.ports == std::vector<std::uint16_t>({0, 0}));
		start = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(mister::KeyboardHidRows{}, kComputerDeadline).ok());
		assert(f.Since(start).empty());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		ExpectRequests(f.Since(start), input, {"release-again"});
		mister::KeyboardHidRows escape{};
		escape[2] = 0x0200;
		start = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(escape, kComputerDeadline).ok());
		assert(f.Since(start).size() == 10);
		assert(SameRequest(f.Since(start)[9], input.Named("keyboard-escape")));
		ExpectFinalState(f.endpoint, input);
		// Media requests are rejected by the driver before any exchange.
		start = f.endpoint.requests.size();
		assert(f.Insert("x").code == mister::ErrorCode::unsupported_interface);
		assert(f.driver.EjectMedia(0, kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
		assert(f.Since(start).empty());
	}

	// Driver replay, live media on the synthetic 1..1030-byte unit 0.
	const auto& media = scenarios[1];
	{
		ComputerFixture f(media.capabilities, media.units, ComputerDescriptor({
			FesComputerInterfaceVideoFixed720p60ID, FesComputerInterfaceMediaApple2FloppyID}));
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		ExpectRequests(f.Since(16), media, {"info-unit0-field0", "info-unit0-field1",
			"info-unit0-field2", "info-unit0-field3", "info-unit0-field4", "info-unit0-field5"});
		assert(f.driver.media_units().size() == 1);
		const auto discovered = f.driver.media_units()[0];
		assert(discovered.unit == 0 && discovered.interface.id == "fes.media.apple2-floppy");
		assert(discovered.min_bytes == 1 && discovered.max_bytes == 1030 &&
			discovered.chunk_bytes == 512 && discovered.state == mister::MediaUnitState::empty);
		auto start = f.endpoint.requests.size();
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		ExpectRequests(f.Since(start), media, {"release-without-media"});
		const std::vector<std::string> info = {"info-unit0-field0", "info-unit0-field1",
			"info-unit0-field2", "info-unit0-field3", "info-unit0-field4", "info-unit0-field5"};
		std::vector<std::string> names = info;
		for (const auto* word : {"begin-0", "begin-1", "begin-2", "begin-3"}) names.push_back(word);
		for (unsigned chunk = 0; chunk < 3; ++chunk) {
			for (unsigned word = 0; word < 3; ++word)
				names.push_back("chunk" + std::to_string(chunk) + "-" + std::to_string(word));
			for (unsigned ordinal = 0; ordinal < (chunk < 2 ? 256u : 3u); ++ordinal) {
				char name[32];
				snprintf(name, sizeof(name), "chunk%u-data-%03u", chunk, ordinal);
				names.push_back(name);
			}
		}
		names.push_back("commit");
		names.push_back("info-state-ready");
		start = f.endpoint.requests.size();
		assert(f.Insert(ComputerPayload(1030)).ok());
		ExpectRequests(f.Since(start), media, names);
		assert(f.endpoint.unit(0).state == 3 && f.endpoint.UnitCrc(0) == 3897200365u);
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::ready);
		assert(!f.endpoint.held);
		start = f.endpoint.requests.size();
		assert(f.driver.EjectMedia(0, kComputerDeadline).ok());
		ExpectRequests(f.Since(start), media, {"eject", "info-state-empty"});
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
		names = info;
		for (const auto* word : {"odd-begin-0", "odd-begin-1", "odd-begin-2", "odd-begin-3",
			"odd-chunk-0", "odd-chunk-1", "odd-chunk-2", "odd-data-000", "odd-data-001",
			"odd-commit", "odd-state-ready"})
			names.push_back(word);
		start = f.endpoint.requests.size();
		assert(f.Insert(ComputerPayload(3)).ok());
		ExpectRequests(f.Since(start), media, names);
		ExpectFinalState(f.endpoint, media);
		for (const auto& request : f.endpoint.requests)
			assert(request.opcode != FesComputerOpcodeExecution || request.argument == 1);
		// No keyboard or controller interface was declared.
		start = f.endpoint.requests.size();
		assert(f.driver.SetKeyboardHid(mister::KeyboardHidRows{}, kComputerDeadline).code ==
			mister::ErrorCode::unsupported_interface);
		assert(f.driver.SetController(0, 0, 0, kComputerDeadline).code ==
			mister::ErrorCode::unsupported_interface);
		assert(f.Since(start).empty());
	}
}

std::vector<std::uint16_t> ComputerWords(std::uint16_t capabilities)
{
	auto words = IdentityWords("00112233445566778899aabbccddeeff");
	words[FesGpIdentityAbiTagIndex] = FesComputerAbiTag;
	words[FesGpIdentityAbiMajorIndex] = FesComputerAbiMajor;
	words[FesGpIdentityAbiMinorIndex] = 0;
	words[FesGpIdentityCapabilitiesIndex] = capabilities;
	return words;
}

void TestComputerIdentityCapabilitiesAndDiscovery()
{
	const auto full = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceGamepadPortsID,
		FesComputerInterfaceAudioPcmS16Stereo48kID, FesComputerInterfaceMediaApple2FloppyID});
	// Registered live bits must equal the declared set. Bit 5 is the Spectrum
	// tape, bit 6 the C64 disk and bit 15 the Spectrum disk. This Apple II
	// shell declares none of them, so a live word with any of them set does
	// not match.
	const unsigned registered = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaApple2Floppy |
		FesComputerCapabilityMediaSpectrumTape | FesComputerCapabilityMediaC64Disk |
		FesComputerCapabilityMediaAtariStFloppy | FesComputerCapabilityMediaSpectrumDisk;
	for (const unsigned live : {31u, 15u, 23u, 30u, 63u, 0x801fu, 31u | 64u, 31u | 128u}) {
		ComputerFixture f(static_cast<std::uint16_t>(live), {{0, {143360, 143360}}}, full);
		const auto result = f.driver.Identify(f.context, kComputerDeadline);
		const bool expected = (live & registered) == 31u;
		assert(result.error.ok() == expected);
		if (!expected) {
			assert(result.error.code == mister::ErrorCode::core_mismatch);
			assert(result.error.phase == "identity");
			assert(!f.driver.home_computer() && f.driver.media_units().empty());
		} else {
			assert(f.driver.media_units().size() == 1 &&
				f.driver.media_units()[0].min_bytes == 143360 &&
				f.driver.media_units()[0].max_bytes == 143360);
		}
	}
	const auto c64 = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceGamepadPortsID,
		FesComputerInterfaceAudioPcmS16Stereo48kID, FesComputerInterfaceMediaC64DiskID});
	{
		const auto c64_live = static_cast<std::uint16_t>(
			FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
			FesComputerCapabilityGamepadPorts | FesComputerCapabilityAudioPcmS16Stereo48k |
			FesComputerCapabilityMediaC64Disk);
		ComputerFixture f(c64_live, {{0, {FesComputerC64DiskBytes, FesComputerC64DiskBytes}}}, c64);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.media_units().size() == 1 &&
			f.driver.media_units()[0].min_bytes == FesComputerC64DiskBytes &&
			f.driver.media_units()[0].max_bytes == FesComputerC64DiskBytes);
	}
	{
		ComputerFixture f(31u, {{0, {FesComputerC64DiskBytes, FesComputerC64DiskBytes}}}, c64);
		const auto result = f.driver.Identify(f.context, kComputerDeadline);
		assert(!result.error.ok() && result.error.code == mister::ErrorCode::core_mismatch);
	}
	// The Spectrum tape is fes.media.spectrum-tape 2.0: its bit and unit 0 come
	// from the 2.0 declaration, and a 1.0 declaration grants neither.
	auto spectrum = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceGamepadPortsID,
		FesComputerInterfaceAudioPcmS16Stereo48kID, FesComputerInterfaceMediaSpectrumTapeID});
	spectrum.interfaces[4].major = FesComputerInterfaceMediaSpectrumTapeMajor;
	const auto spectrum_live = static_cast<std::uint16_t>(
		FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityGamepadPorts | FesComputerCapabilityAudioPcmS16Stereo48k |
		FesComputerCapabilityMediaSpectrumTape);
	const std::map<unsigned, std::pair<std::uint32_t, std::uint32_t>> spectrum_units = {
		{0, {FesComputerSpectrumTapeMinBytes, FesComputerSpectrumTapeMaxBytes}}};
	{
		ComputerFixture f(spectrum_live, spectrum_units, spectrum);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.media_units().size() == 1);
		const auto& unit = f.driver.media_units()[0];
		assert(unit.interface.id == FesComputerInterfaceMediaSpectrumTapeID &&
			unit.interface.major == 2 && unit.interface.minor == 0);
		assert(unit.min_bytes == FesComputerSpectrumTapeMinBytes &&
			unit.max_bytes == FesComputerSpectrumTapeMaxBytes);
	}
	// The Pentagon's disk sits on unit 1 beside the tape, and an insert
	// addresses it in every Begin, Chunk and Commit.
	{
		auto pentagon = spectrum;
		pentagon.interfaces.push_back({FesComputerInterfaceMediaSpectrumDiskID,
			FesComputerInterfaceMediaSpectrumDiskMajor, FesComputerInterfaceMediaSpectrumDiskMinor, true});
		auto units = spectrum_units;
		units[1] = {FesComputerSpectrumDiskMinBytes, FesComputerSpectrumDiskMaxBytes};
		ComputerFixture f(static_cast<std::uint16_t>(spectrum_live | FesComputerCapabilityMediaSpectrumDisk),
			units, pentagon);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.media_units().size() == 2);
		const auto& tape = f.driver.media_units()[0];
		const auto& disk = f.driver.media_units()[1];
		assert(tape.unit == 0 && tape.interface.id == FesComputerInterfaceMediaSpectrumTapeID);
		assert(disk.unit == 1 && disk.interface.id == FesComputerInterfaceMediaSpectrumDiskID &&
			disk.min_bytes == FesComputerSpectrumDiskMinBytes &&
			disk.max_bytes == FesComputerSpectrumDiskMaxBytes);
		const std::size_t start = f.endpoint.requests.size();
		const std::string image(FesComputerSpectrumDiskMinBytes, '\x5a');
		assert(f.Insert(image, 1, FesComputerSpectrumDiskMaxBytes).ok());
		assert(f.endpoint.unit(1).state == 3 && f.endpoint.unit(1).data.size() == image.size());
		assert(f.endpoint.unit(0).state == 1);
		for (const auto& request : f.Since(start)) {
			if (request.opcode == FesComputerOpcodeMediaBegin || request.opcode == FesComputerOpcodeMediaChunk)
				assert(request.index / FesComputerMediaHeaderStride == 1);
			if (request.opcode == FesComputerOpcodeMediaCommit) assert(request.index == 1);
		}
	}
	{
		auto tape_v1 = spectrum;
		tape_v1.interfaces[4].major = 1;
		ComputerFixture f(spectrum_live, spectrum_units, tape_v1);
		const auto result = f.driver.Identify(f.context, kComputerDeadline);
		assert(!result.error.ok() && result.error.code == mister::ErrorCode::core_mismatch);
		assert(f.driver.media_units().empty());
	}
	// Another ABI tag is a different contract.
	{
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		auto words = ComputerWords(1);
		words[FesGpIdentityAbiTagIndex] = FesApplicationAbiTag;
		ScriptIdentity(&mmio, words);
		auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID});
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		assert(driver.Identify(context, kComputerDeadline).error.code == mister::ErrorCode::core_mismatch);
	}
	// Discovery requires every declared unit to be present, empty and well formed.
	struct InfoCase {
		std::uint32_t minimum, maximum;
		std::uint16_t chunk, state;
		bool valid;
	};
	for (const auto& info : {InfoCase{143360, 143360, 512, 1, true},
			InfoCase{1, 33554432, 512, 1, true}, InfoCase{0, 0, 0, 0, false},
			InfoCase{143360, 143360, 512, 2, false}, InfoCase{143360, 143360, 512, 3, false},
			InfoCase{143360, 143360, 256, 1, false}, InfoCase{0, 143360, 512, 1, false},
			InfoCase{2, 1, 512, 1, false}, InfoCase{1, 33554433, 512, 1, false}}) {
		mister_test::FakeMmio mmio;
		TickClock clock;
		mister::native::FesGp gp(mmio, clock);
		mister::native::FesGpCoreDriver driver(gp);
		auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
			FesComputerInterfaceMediaApple2FloppyID});
		mister::native::CoreDriverContext context;
		context.descriptor = &descriptor;
		auto words = ComputerWords(17);
		for (auto value : {static_cast<std::uint16_t>(info.minimum),
				static_cast<std::uint16_t>(info.minimum >> 16), static_cast<std::uint16_t>(info.maximum),
				static_cast<std::uint16_t>(info.maximum >> 16), info.chunk, info.state})
			words.push_back(value);
		ScriptIdentity(&mmio, words);
		const auto result = driver.Identify(context, kComputerDeadline);
		assert(result.error.ok() == info.valid);
		assert(mmio.writes.size() == 44);
		for (unsigned field = 0; field < 6; ++field)
			assert((mmio.writes[33 + 2 * field].value & ~FesGpRequestMask) ==
				((FesComputerOpcodeMediaInfo << 24) | (field << 16)));
		if (!info.valid) {
			assert(result.error.code == mister::ErrorCode::core_mismatch);
			assert(driver.media_units().empty());
		}
	}
}

void TestZx81SaveStaysDirtyUntilAcknowledged()
{
	const auto capabilities = static_cast<std::uint16_t>(
		FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityMediaZx81Tape |
		FesComputerCapabilityMediaZx81TapeWrite);
	const auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceMediaZx81TapeID, FesComputerInterfaceMediaZx81TapeWriteID});
	ComputerFixture f(capabilities, {{0, {1, FesComputerZx81TapeMaxBytes}}}, descriptor);
	f.endpoint.SetZx81Snapshot({0x00, 0x0a, 0x76});
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.TapeWriteCapable());
	std::vector<unsigned char> bytes;
	assert(f.driver.CaptureZx81Tape(f.clock, kComputerDeadline, &bytes).ok());
	assert(bytes == std::vector<unsigned char>({0x00, 0x0a, 0x76}));
	assert(f.endpoint.dirty && f.endpoint.frozen);
	assert(f.driver.EnsureZx81TapeSaved(kComputerDeadline).code == mister::ErrorCode::save_failed);
	assert(f.endpoint.dirty && f.endpoint.frozen);
	assert(f.driver.AcknowledgeZx81Tape(kComputerDeadline).ok());
	assert(!f.endpoint.dirty && f.endpoint.frozen && f.endpoint.saved);
	assert(f.driver.EnsureZx81TapeSaved(kComputerDeadline).ok());

	ComputerFixture empty(capabilities, {{0, {1, FesComputerZx81TapeMaxBytes}}}, descriptor);
	empty.endpoint.SetZx81Snapshot({}, false);
	assert(empty.driver.Identify(empty.context, kComputerDeadline).error.ok());
	bytes = {0xff};
	assert(empty.driver.CaptureZx81Tape(empty.clock, kComputerDeadline, &bytes).ok());
	assert(bytes.empty() && !empty.endpoint.frozen);

	ComputerFixture clean(capabilities, {{0, {1, FesComputerZx81TapeMaxBytes}}}, descriptor);
	assert(clean.driver.Identify(clean.context, kComputerDeadline).error.ok());
	bytes = {0xff};
	assert(clean.driver.CaptureZx81Tape(clean.clock, kComputerDeadline, &bytes).ok());
	assert(bytes.empty() && !clean.endpoint.frozen);
	assert(clean.driver.EnsureZx81TapeSaved(kComputerDeadline).ok());
	assert(!clean.endpoint.frozen);

	// Stale PR-slot dirty/frozen wake-up bits (or overflowed SAVE) with
	// save_ready=0 and save_busy=0 must not issue Freeze / hit E_STATE (4).
	for (const auto& state : std::vector<std::pair<bool, bool>>{
		{true, false}, {false, true}, {true, true}}) {
		ComputerFixture stale(capabilities, {{0, {1, FesComputerZx81TapeMaxBytes}}}, descriptor);
		stale.endpoint.save_ready = false;
		stale.endpoint.write_busy = false;
		stale.endpoint.dirty = state.first;
		stale.endpoint.frozen = state.second;
		assert(stale.driver.Identify(stale.context, kComputerDeadline).error.ok());
		const std::size_t before = stale.endpoint.requests.size();
		bytes = {0xff};
		assert(stale.driver.CaptureZx81Tape(stale.clock, kComputerDeadline, &bytes).ok());
		assert(bytes.empty());
		assert(stale.driver.EnsureZx81TapeSaved(kComputerDeadline).ok());
		for (std::size_t i = before; i < stale.endpoint.requests.size(); ++i) {
			assert(stale.endpoint.requests[i].opcode != FesComputerOpcodeMediaSnapshotControl);
		}
	}

	// An in-flight SAVE (save_ready=0, save_busy=1) must still fail closed.
	ComputerFixture busy(capabilities, {{0, {1, FesComputerZx81TapeMaxBytes}}}, descriptor);
	busy.endpoint.save_ready = false;
	busy.endpoint.write_busy = true;
	assert(busy.driver.Identify(busy.context, kComputerDeadline).error.ok());
	assert(!busy.driver.CaptureZx81Tape(busy.clock, kComputerDeadline, &bytes).ok());
	assert(!busy.driver.EnsureZx81TapeSaved(kComputerDeadline).ok());
}

using mister_test::AtomicComputerBridge;

void TestRetainedZx81SaveGuardDoesNotRequireEmptyMedia()
{
    for(unsigned mode=0;mode<8;++mode) {
        AtomicComputerBridge bridge;
        mister::native::De25ComputerMmio registers(bridge);
        TickClock clock;
        mister::native::FesGp gp(registers,clock,mister::native::FesGpTransport::de25_computer);
        mister::native::FesGpCoreDriver driver(gp);
        auto descriptor=ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
            FesComputerInterfaceKeyboardHidID,FesComputerInterfaceMediaZx81TapeID,
            FesComputerInterfaceMediaZx81TapeWriteID});
        descriptor.core.id="fes.zx81";
        mister::native::CoreDriverContext context;context.descriptor=&descriptor;
        assert(driver.Identify(context,kComputerDeadline).error.ok());
        assert(driver.Start(context,kComputerDeadline).error.ok());
        ComputerMediaFile tape(std::string("\x00\x0a\x76",3));
        mister::native::ComputerMediaSnapshot media;
        assert(media.Prepare(tape.path,1,FesComputerZx81TapeMaxBytes,clock,kComputerDeadline).ok());
        assert(driver.InsertMedia(0,media,clock,kComputerDeadline,10000).ok());
        const auto retained=bridge.endpoint.unit(0).data;
        if(mode==1)bridge.endpoint.SetZx81Snapshot({0x00,0x0a,0x76});
        if(mode==2)bridge.held=FesGpRequestMask;
        if(mode==3)descriptor.build.id[0]='f';
        if(mode==4)bridge.endpoint.SetZx81Snapshot({0x00,0x0a,0x76},false);
        if(mode==5)descriptor.interfaces.push_back({"fes.media.unknown",1,0,true}); // media it cannot check
        if(mode==6)descriptor.interfaces.erase(descriptor.interfaces.begin()+2);    // tape write without its tape
        mister::native::FesGp fresh_gp(registers,clock,mister::native::FesGpTransport::de25_computer);
        mister::native::FesGpCoreDriver fresh(fresh_gp);
        const auto start=bridge.endpoint.requests.size();
        fresh.BeginSession();
        const auto error=fresh.EnsureRetainedComputerSaved(descriptor,mode==7?0:kComputerDeadline);
        if(mode==0||mode==4)assert(error.ok());else assert(!error.ok());
        if(mode==1)assert(error.code==mister::ErrorCode::save_failed&&bridge.endpoint.dirty&&bridge.endpoint.frozen);
        assert(!bridge.endpoint.held&&bridge.endpoint.unit(0).state==FesComputerMediaStateReady&&bridge.endpoint.unit(0).data==retained);
        assert(!fresh.home_computer()&&!fresh.TapeWriteCapable()&&fresh.media_units().empty());
        for(std::size_t n=start;n<bridge.endpoint.requests.size();++n) {
            const auto& r=bridge.endpoint.requests[n];
            assert(r.opcode==FesComputerOpcodeIdentity||r.opcode==FesComputerOpcodeMediaSnapshotInfo||
                (r.opcode==FesComputerOpcodeMediaSnapshotControl&&r.argument==FesComputerMediaSnapshotFreeze));
        }
    }
}

void TestStandardZx81DriverThroughAtomicDe25Transport()
{
	AtomicComputerBridge bridge;
	mister::native::De25ComputerMmio registers(bridge);
	TickClock clock;
	mister::native::FesGp gp(registers, clock, mister::native::FesGpTransport::de25_computer);
	mister::native::FesGpCoreDriver driver(gp);
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceMediaZx81TapeID,
		FesComputerInterfaceMediaZx81TapeWriteID});
	descriptor.core.id = "fes.zx81";
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	assert(driver.Identify(context, kComputerDeadline).error.ok());
	assert(driver.TapeWriteCapable());
	assert(driver.Start(context, kComputerDeadline).error.ok() && !bridge.endpoint.held);
	mister::KeyboardHidRows rows{};
	rows[0] = 0x10; // HID usage 0x04, A; low four bits are reserved.
	assert(driver.SetKeyboardHid(rows, kComputerDeadline).ok());
	assert(bridge.endpoint.rows[0] == 0x10);
	ComputerMediaFile tape(std::string("\x00\x0a\x76", 3));
	mister::native::ComputerMediaSnapshot media;
	assert(media.Prepare(tape.path, 1, FesComputerZx81TapeMaxBytes, clock, kComputerDeadline).ok());
	assert(driver.InsertMedia(0, media, clock, kComputerDeadline, 10000).ok());
	assert(!bridge.endpoint.held && bridge.endpoint.unit(0).state == FesComputerMediaStateReady);
	assert(driver.EjectMedia(0, kComputerDeadline).ok() && !bridge.endpoint.held);
	bridge.endpoint.SetZx81Snapshot({0x00, 0x0a, 0x76});
	std::vector<unsigned char> saved;
	assert(driver.CaptureZx81Tape(clock, kComputerDeadline, &saved).ok());
	assert(saved == std::vector<unsigned char>({0x00, 0x0a, 0x76}));
	assert(driver.EnsureZx81TapeSaved(kComputerDeadline).code == mister::ErrorCode::save_failed);
	assert(driver.AcknowledgeZx81Tape(kComputerDeadline).ok());
	assert(driver.EnsureZx81TapeSaved(kComputerDeadline).ok());
	assert(bridge.writes == bridge.endpoint.requests.size());
}

void TestStandardDe25ReadinessChecksHealthWithoutCommands() {
 for(unsigned failure=0;failure<7;++failure) {
  AtomicComputerBridge bridge;
  if(failure==1)bridge.id^=1;
  if(failure==2)bridge.status|=FesDe25ComputerStatusBusy;
  if(failure==3)bridge.fault=FesDe25ComputerFaultReset;
  if(failure==4)bridge.video=8;
  if(failure==5)bridge.video=0;
  if(failure==6)bridge.version^=1;
  mister::native::De25ComputerMmio registers(bridge);TickClock clock;
  mister::native::FesGp gp(registers,clock,mister::native::FesGpTransport::de25_computer);
  const auto e=gp.WaitVideoReady(100);
  assert(e.ok()==(failure==0)&&bridge.writes==0);
  assert(gp.Poisoned()==(failure!=0));
 }
 AtomicComputerBridge bridge;mister::native::De25ComputerMmio registers(bridge);TickClock clock;
 mister::native::FesGp gp(registers,clock,mister::native::FesGpTransport::de25_computer);
 mister::native::FesGpCoreDriver driver(gp);
 auto d=mister_test::De25StandardDescriptor();d.build.id="00112233445566778899aabbccddeeff";
 // Keep this independent core model's four operational capabilities. Profile
 // admission is exercised above the driver by core_package_test.
 d.interfaces=ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
  FesComputerInterfaceKeyboardHidID,FesComputerInterfaceMediaZx81TapeID,
  FesComputerInterfaceMediaZx81TapeWriteID}).interfaces;
 mister::native::CoreDriverContext context;context.descriptor=&d;
 assert(!driver.OwnsAudio()&&!driver.WaitVideoReady(100).ok());
 assert(driver.Identify(context,kComputerDeadline).error.ok());
 const auto writes=bridge.writes;
 assert(driver.WaitVideoReady(kComputerDeadline).ok()&&bridge.writes==writes);
 driver.BeginSession();assert(!driver.WaitVideoReady(kComputerDeadline).ok());
}

void TestAtomicDe25TransportFailsClosed()
{
	for (unsigned failure = 0; failure < 12; ++failure) {
		AtomicComputerBridge bridge;
		if (failure == 0) bridge.id ^= 1;
		if (failure == 1) bridge.version ^= 1;
		if (failure == 2) bridge.status = FesDe25ComputerStatusBusy | FesDe25ComputerStatusReady;
		if (failure == 3) bridge.status = 0;
		if (failure == 4) bridge.status |= 8;
		if (failure == 5) bridge.fault = FesDe25ComputerFaultReset;
		if (failure == 6) bridge.held = FesGpRequestMask;
		if (failure == 7) bridge.changed_word = true;
		if (failure == 8) bridge.post_fault = true;
		if (failure == 9) bridge.post_busy = true;
		if (failure == 10) bridge.write_error = true;
		if (failure == 11) bridge.endpoint.lose_request = [](const mister_test::ComputerEndpoint::Request&) { return true; };
		mister::native::De25ComputerMmio registers(bridge);
		TickClock clock;
		mister::native::FesGp gp(registers, clock, mister::native::FesGpTransport::de25_computer);
		std::uint16_t reply = 0;
		assert(!gp.Exchange(FesGpOpcodeIdentity, 0, 0, 10000, &reply).ok());
		assert(gp.Poisoned() && bridge.writes == (failure < 7 ? 0u : 1u));
		const auto writes = bridge.writes;
		assert(!gp.Exchange(FesGpOpcodeIdentity, 0, 0, 10000, &reply).ok());
		assert(!gp.Realign(10000).ok());
		gp.BeginSession();
		assert(gp.Poisoned());
		assert(!gp.Exchange(FesGpOpcodeIdentity, 0, 0, 10000, &reply).ok());
		assert(bridge.writes == writes);
	}
	// A known acknowledged rejection leaves transport usable, without replay.
	AtomicComputerBridge bridge;
	mister::native::De25ComputerMmio registers(bridge);
	TickClock clock;
	mister::native::FesGp gp(registers, clock, mister::native::FesGpTransport::de25_computer);
	std::uint16_t reply = 0;
	assert(!gp.Exchange(127, 0, 0, 10000, &reply).ok() && !gp.Poisoned());
	assert(gp.Exchange(FesGpOpcodeIdentity, 0, 0, 10000, &reply).ok());
	assert(reply == FesGpIdentityMagic0 && bridge.writes == 2);
}

void TestAtariStFloppyDiscoveryAndLiveInsert()
{
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceMediaAtariStFloppyID});
	descriptor.core.id = "fes.atari-st";
	descriptor.interfaces[3].id = "fes.expansion.atari-st-bus";
	const unsigned live = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityMediaAtariStFloppy;
	for (const auto& limits : {std::make_pair(737280u, 737280u), std::make_pair(1u, 737280u),
		std::make_pair(737279u, 737279u), std::make_pair(737281u, 737281u)}) {
		ComputerFixture f(live, {{0, limits}}, descriptor);
		const auto identified = f.driver.Identify(f.context, kComputerDeadline);
		assert(identified.error.ok() == (limits.first == 737280 && limits.second == 737280));
		if (!identified.error.ok()) {
			assert(identified.error.code == mister::ErrorCode::core_mismatch);
			assert(f.driver.media_units().empty());
		}
	}
	ComputerFixture f(live, {{0, {737280, 737280}}}, descriptor);
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	assert(!f.endpoint.held);
	const auto image = ComputerPayload(FesComputerAtariStFloppyBytes);
	const auto begin = f.endpoint.requests.size();
	assert(f.Insert(image, 0, FesComputerAtariStFloppyBytes, 10000000).ok());
	assert(!f.endpoint.held && f.endpoint.unit(0).state == FesComputerMediaStateReady);
	assert(f.endpoint.unit(0).data == std::vector<std::uint8_t>(image.begin(), image.end()));
	assert(f.driver.media_units()[0].interface.id == FesComputerInterfaceMediaAtariStFloppyID);
	assert(f.driver.media_units()[0].state == mister::MediaUnitState::ready);
	for (const auto& request : f.Since(begin)) assert(request.opcode != FesComputerOpcodeExecution);
	const auto before = f.endpoint.requests.size();
	assert(f.Insert(image.substr(1), 0, FesComputerAtariStFloppyBytes, 10000000).code ==
		mister::ErrorCode::invalid_request);
	for (const auto& request : f.Since(before)) assert(request.opcode != FesComputerOpcodeExecution);
	assert(!f.endpoint.held);
	// Recheck the exact contract before beginning a transfer if live limits drift.
	auto& unit = f.endpoint.unit(0);
	unit.minimum = 1;
	const auto changed = f.endpoint.requests.size();
	assert(f.Insert(image, 0, FesComputerAtariStFloppyBytes, 10000000).code ==
		mister::ErrorCode::core_mismatch);
	for (const auto& request : f.Since(changed)) {
		assert(request.opcode != FesComputerOpcodeMediaBegin);
		assert(request.opcode != FesComputerOpcodeExecution);
	}
	unit.minimum = FesComputerAtariStFloppyBytes;
	assert(f.driver.EjectMedia(0, kComputerDeadline).ok());
	assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
}

void TestPcxtFloppyDiscoveryAndLiveInsert()
{
	// The PC/XT bit must remain distinct from pc386 ATA in identity word 16.
	assert(FesComputerCapabilityMediaPcxtFloppy == (1u << 20));
	assert(FesComputerCapabilityMediaAtaDisk == (1u << 16));
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceMediaPcxtFloppyID});
	descriptor.core.id = "fes.pcxt-dos";
	descriptor.abi.minor = FesComputerExtendedAbiMinor;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityMediaPcxtFloppy;
	for (const auto wrong : {FesComputerCapabilityVideoFixed720p60,
		caps | FesComputerCapabilityMediaAtaDisk, caps | 0x20000u,
		caps | FesComputerCapabilityKeyboardHid}) {
		ComputerFixture f(wrong, {{0, {FesComputerPcxtFloppyBytes, FesComputerPcxtFloppyBytes}}}, descriptor);
		const auto result = f.driver.Identify(f.context, kComputerDeadline);
		assert(result.error.code == mister::ErrorCode::core_mismatch && !result.safe_to_quiesce);
		assert(f.driver.media_units().empty());
	}
	for (const auto& limits : {std::make_pair(FesComputerPcxtFloppyBytes - 1, FesComputerPcxtFloppyBytes),
		std::make_pair(FesComputerPcxtFloppyBytes, FesComputerPcxtFloppyBytes + 1)}) {
		ComputerFixture f(caps, {{0, limits}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.code == mister::ErrorCode::core_mismatch);
		assert(f.driver.media_units().empty());
	}
	ComputerFixture f(caps, {{0, {FesComputerPcxtFloppyBytes, FesComputerPcxtFloppyBytes}}}, descriptor);
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.observed_capabilities() == caps);
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	const auto image = ComputerPayload(FesComputerPcxtFloppyBytes);
	const auto begin = f.endpoint.requests.size();
	assert(f.Insert(image, 0, FesComputerPcxtFloppyBytes, 10000000).ok());
	assert(!f.endpoint.held && f.endpoint.unit(0).state == FesComputerMediaStateReady);
	assert(f.endpoint.unit(0).data == std::vector<std::uint8_t>(image.begin(), image.end()));
	assert(f.driver.media_units()[0].interface.id == FesComputerInterfaceMediaPcxtFloppyID);
	for (const auto& request : f.Since(begin)) assert(request.opcode != FesComputerOpcodeExecution);
	assert(f.Insert(image.substr(1), 0, FesComputerPcxtFloppyBytes, 10000000).code ==
		mister::ErrorCode::invalid_request);
	auto& unit = f.endpoint.unit(0);
	unit.minimum = 1;
	const auto changed = f.endpoint.requests.size();
	assert(f.Insert(image, 0, FesComputerPcxtFloppyBytes, 10000000).code == mister::ErrorCode::core_mismatch);
	for (const auto& request : f.Since(changed)) assert(request.opcode != FesComputerOpcodeMediaBegin);
	unit.minimum = FesComputerPcxtFloppyBytes;
	const auto failed = f.endpoint.requests.size();
	f.endpoint.corrupt_next_data = true;
	assert(!f.Insert(image, 0, FesComputerPcxtFloppyBytes, 10000000).ok());
	assert(!f.endpoint.held && f.endpoint.unit(0).state == FesComputerMediaStateEmpty);
	assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
	for (const auto& request : f.Since(failed)) assert(request.opcode != FesComputerOpcodeExecution);
	assert(f.Insert(image, 0, FesComputerPcxtFloppyBytes, 10000000).ok());
	assert(f.driver.EjectMedia(0, kComputerDeadline).ok());
	assert(!f.endpoint.held && f.driver.media_units()[0].state == mister::MediaUnitState::empty);
}

void TestAtariStGeometryOptInTransferAndCapture()
{
    const auto descriptor=ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,FesComputerInterfaceMediaAtariStFloppyID,FesComputerInterfaceMediaAtariStFloppyWriteID,FesComputerInterfaceMediaAtariStFloppyGeometryID});
    const auto caps=FesComputerCapabilityVideoFixed720p60|FesComputerCapabilityMediaAtariStFloppy|FesComputerCapabilityMediaAtariStFloppyWrite|FesComputerCapabilityMediaAtariStFloppyGeometry;
    for(const auto& limits:{std::make_pair(368640u,839680u),std::make_pair(737280u,737280u)}) {
        ComputerFixture probe(caps,{{0,limits}},descriptor);
        assert(probe.driver.Identify(probe.context,kComputerDeadline).error.ok()==(limits.first==368640));
    }
    ComputerFixture f(caps,{{0,{368640,839680}}},descriptor);
    assert(f.driver.Identify(f.context,kComputerDeadline).error.ok());
    assert(f.driver.Start(f.context,kComputerDeadline).error.ok());
    for(unsigned size:{368640u,409600u,839680u,737280u}) {
        const std::string image(size,'x');
        assert(f.Insert(image,0,size,10000000).ok());
        std::vector<unsigned char> captured;
        assert(f.driver.CaptureMedia(0,f.clock,kComputerDeadline,&captured).ok());
        assert(std::string(captured.begin(),captured.end())==image);
        assert(f.driver.MarkMediaSaved(0,kComputerDeadline).ok());
        assert(f.driver.ResumeMedia(0,kComputerDeadline).ok());
    }
    const auto before=f.endpoint.requests.size();
    assert(f.Insert(std::string(400000,'x'),0,400000,10000000).code==mister::ErrorCode::invalid_request);
    for(const auto& request:f.Since(before)) assert(request.opcode!=FesComputerOpcodeMediaBegin);
    // A geometry declaration and capability must both be present.
    ComputerFixture old(caps&~FesComputerCapabilityMediaAtariStFloppyGeometry,{{0,{368640,839680}}},descriptor);
    assert(!old.driver.Identify(old.context,kComputerDeadline).error.ok());
}

void TestComputerInputValidationAndPartialRows()
{
	ComputerFixture f(7, {}, ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceGamepadPortsID}));
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	const auto start = f.endpoint.requests.size();
	mister::KeyboardHidRows reserved{};
	reserved[0] = 0x0001;
	mister::KeyboardHidRows modifier{};
	modifier[8] = 0x0100;
	assert(f.driver.SetKeyboardHid(reserved, kComputerDeadline).code == mister::ErrorCode::invalid_request);
	assert(f.driver.SetKeyboardHid(modifier, kComputerDeadline).code == mister::ErrorCode::invalid_request);
	assert(f.driver.SetController(2, 0, 0, kComputerDeadline).code == mister::ErrorCode::invalid_request);
	assert(f.driver.SetController(0, 0x100, 0, kComputerDeadline).code == mister::ErrorCode::invalid_request);
	assert(f.driver.SetController(0, 1, 1, kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
	// Opcode 3 is KeyboardHid here: the game button path and simple-computer
	// keyboard/media paths never reach this endpoint.
	assert(f.driver.SetButtons(f.context, 1, kComputerDeadline).error.code ==
		mister::ErrorCode::unsupported_interface);
	assert(f.driver.SetKeyboardMatrix(0, kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
	assert(f.driver.LoadMedia({1}, kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
	assert(f.driver.ClearMedia(kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
	assert(f.Since(start).empty());
	// A rejected row leaves the core's rows uncertain: the next snapshot writes all nine.
	mister_test::FakeMmio mmio;
	TickClock clock;
	mister::native::FesGp gp(mmio, clock);
	mister::native::FesGpCoreDriver driver(gp);
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID});
	mister::native::CoreDriverContext context;
	context.descriptor = &descriptor;
	ScriptIdentity(&mmio, ComputerWords(3));
	assert(driver.Identify(context, kComputerDeadline).error.ok());
	bool toggle = false;
	auto reply = [&](std::uint16_t value = 0, bool failed = false) {
		toggle = !toggle;
		PushCompleted(&mmio, toggle, value, failed);
	};
	reply(); // release
	assert(driver.Start(context, kComputerDeadline).error.ok());
	for (unsigned i = 0; i < 9; ++i) reply();
	mister::KeyboardHidRows rows{};
	assert(driver.SetKeyboardHid(rows, kComputerDeadline).ok());
	rows[3] = 0x0004;
	rows[5] = 0x0100;
	reply(); // row 3
	reply(FesComputerErrorInvalidArgument, true); // row 5 rejected
	auto before = mmio.writes.size();
	const auto error = driver.SetKeyboardHid(rows, kComputerDeadline);
	assert(error.code == mister::ErrorCode::io_failed && error.phase == "input");
	assert(mmio.writes.size() == before + 4);
	for (unsigned i = 0; i < 11; ++i) reply();
	before = mmio.writes.size();
	assert(driver.SetKeyboardHid(rows, kComputerDeadline).ok());
	assert(mmio.writes.size() == before + 22);
	reply(1); // nonzero acknowledgement is not success
	rows[3] = 0;
	assert(driver.SetKeyboardHid(rows, kComputerDeadline).code == mister::ErrorCode::io_failed);
}

void TestComputerMediaFailuresEjectOnceAndStayReleased()
{
	const auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceMediaApple2FloppyID});
	auto no_execution = [](const std::vector<mister_test::ComputerEndpoint::Request>& requests) {
		for (const auto& request : requests)
			assert(request.opcode != FesComputerOpcodeExecution);
	};
	// CRC mismatch at Commit: one eject, unit empty, retry succeeds.
	{
		ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		f.endpoint.corrupt_next_data = true;
		const auto start = f.endpoint.requests.size();
		const auto error = f.Insert(ComputerPayload(1030));
		assert(error.code == mister::ErrorCode::io_failed && error.phase == "input");
		assert(error.message == "FES GP command rejected with response 3");
		const auto sent = f.Since(start);
		assert(sent.size() == 6 + 4 + 2 * (3 + 256) + 3 + 3 + 1 + 1);
		assert(sent[sent.size() - 2].opcode == FesComputerOpcodeMediaCommit);
		assert(sent.back().opcode == FesComputerOpcodeMediaEject && sent.back().index == 0);
		no_execution(sent);
		assert(f.endpoint.unit(0).state == 1 && !f.endpoint.held);
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
		assert(f.Insert(ComputerPayload(1030)).ok());
		assert(f.endpoint.unit(0).state == 3);
	}
	// A header left from an earlier failure rejects Begin; explicit eject clears it.
	{
		ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		std::uint16_t response = 0;
		assert(f.gp.Exchange(FesComputerOpcodeMediaBegin, 0, 7, kComputerDeadline, &response).ok());
		const auto start = f.endpoint.requests.size();
		const auto error = f.Insert(ComputerPayload(3));
		assert(error.message == "FES GP command rejected with response 2");
		const auto sent = f.Since(start);
		assert(sent.size() == 6 + 1 && sent.back().opcode == FesComputerOpcodeMediaBegin);
		assert(f.endpoint.unit(0).state == 2);
		assert(f.driver.EjectMedia(0, kComputerDeadline).ok());
		assert(f.Insert(ComputerPayload(3)).ok());
	}
	// An ambiguous first Begin still needs cleanup, whether it was applied or lost.
	for (bool applied : {false, true}) {
		ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		assert(f.Insert(ComputerPayload(3)).ok());
		unsigned begins = 0;
		auto fail_begin = [&](const mister_test::ComputerEndpoint::Request& request) {
			if (request.opcode != FesComputerOpcodeMediaBegin || request.index != 0) return false;
			++begins;
			return true;
		};
		if (applied) f.endpoint.fail_after_request = fail_begin;
		else f.endpoint.lose_request = fail_begin;
		const auto start = f.endpoint.requests.size();
		assert(f.Insert(ComputerPayload(1030)).code == mister::ErrorCode::io_failed);
		assert(begins == 1);
		const auto sent = f.Since(start);
		unsigned ejected = 0;
		for (const auto& request : sent) ejected += request.opcode == FesComputerOpcodeMediaEject;
		assert(ejected == 1 && sent.back().opcode == FesComputerOpcodeMediaEject);
		assert(!f.gp.Poisoned() && f.endpoint.unit(0).state == 1);
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
	}
	// A lost request is ambiguous: realign, re-identify, eject once. Nothing is replayed.
	{
		ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		bool dropped = false;
		f.endpoint.lose_request = [&](const mister_test::ComputerEndpoint::Request& request) {
			if (dropped || request.opcode != FesComputerOpcodeMediaData || request.index != 5) return false;
			dropped = true;
			return true;
		};
		const auto start = f.endpoint.requests.size();
		const auto error = f.Insert(ComputerPayload(1030));
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message.find("deadline exceeded") != std::string::npos);
		assert(error.message.find("media eject failed") == std::string::npos);
		const auto sent = f.Since(start);
		assert(sent.size() == 6 + 4 + 3 + 5 + 16 + 1);
		for (unsigned word = 0; word < 16; ++word)
			assert(sent[18 + word].opcode == FesComputerOpcodeIdentity && sent[18 + word].index == word);
		assert(sent.back().opcode == FesComputerOpcodeMediaEject);
		no_execution(sent);
		assert(!f.gp.Poisoned() && f.endpoint.unit(0).state == 1);
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
		assert(f.Insert(ComputerPayload(1030)).ok());
	}
	// Failed cleanup is reported with the primary error; the unit is not known ready.
	{
		ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		bool failing = false;
		f.endpoint.lose_request = [&](const mister_test::ComputerEndpoint::Request& request) {
			if (request.opcode == FesComputerOpcodeMediaData && request.index == 5) failing = true;
			return failing;
		};
		const auto error = f.Insert(ComputerPayload(1030));
		assert(error.code == mister::ErrorCode::io_failed);
		assert(error.message.find("; media eject failed: ") != std::string::npos);
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::loading);
		assert(f.gp.Poisoned() && f.endpoint.unit(0).state == 2);
		// Explicit eject is the recovery: realign, re-identify, eject, confirm empty.
		f.endpoint.lose_request = nullptr;
		const auto start = f.endpoint.requests.size();
		assert(f.driver.EjectMedia(0, kComputerDeadline).ok());
		const auto sent = f.Since(start);
		assert(sent.size() == 16 + 2);
		assert(sent[16].opcode == FesComputerOpcodeMediaEject && sent[17].opcode == FesComputerOpcodeMediaInfo);
		assert(f.endpoint.unit(0).state == 1);
		assert(f.driver.media_units()[0].state == mister::MediaUnitState::empty);
	}
	// A failed live-limit preflight leaves the current disk unchanged.
	{
		ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
		assert(f.Insert(ComputerPayload(3)).ok());
		const auto start = f.endpoint.requests.size();
		const auto error = f.Insert(ComputerPayload(1031), 0, 2000);
		assert(error.code == mister::ErrorCode::invalid_request);
		const auto sent = f.Since(start);
		assert(sent.size() == 6 && sent.back().opcode == FesComputerOpcodeMediaInfo);
		assert(f.endpoint.unit(0).state == 3);
		assert(std::string(f.endpoint.unit(0).data.begin(), f.endpoint.unit(0).data.end()) == ComputerPayload(3));
		// Undeclared units never reach the mailbox.
		const auto before = f.endpoint.requests.size();
		assert(f.Insert(ComputerPayload(3), 1).code == mister::ErrorCode::unsupported_interface);
		assert(f.driver.EjectMedia(1, kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
		assert(f.endpoint.requests.size() == before);
	}
}

void TestComputerEjectSeparatesBusyRejectionFromPostEjectReadFailure()
{
	const auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceMediaApple2FloppyID});
	ComputerFixture f(17, {{0, {1, 1030}}}, descriptor);
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	assert(f.Insert(ComputerPayload(1030)).ok());

	// Invalid state on MediaEject is the known completed no-change result.
	f.endpoint.write_busy = true;
	const auto busy = f.driver.EjectMedia(0, kComputerDeadline);
	assert(busy.code == mister::ErrorCode::busy && busy.phase == "input");
	assert(f.endpoint.unit(0).state == FesComputerMediaStateReady);
	f.endpoint.write_busy = false;

	// The same numeric code from the state read happens after the eject took
	// effect, so it must stay an uncertain io_failed result.
	f.endpoint.reject_request = [](const mister_test::ComputerEndpoint::Request& request) {
		return request.opcode == FesComputerOpcodeMediaInfo && request.index ==
			FesComputerMediaInfoStateField ? FesSimpleComputerErrorInvalidState : 0;
	};
	const auto rejected_state = f.driver.EjectMedia(0, kComputerDeadline);
	assert(rejected_state.code == mister::ErrorCode::io_failed &&
		rejected_state.message == "FES GP command rejected with response 4" &&
		rejected_state.phase == "input");
	assert(f.endpoint.unit(0).state == FesComputerMediaStateEmpty);
}

void TestMediaSnapshotFrozenCaptureAndRecovery()
{
 const auto descriptor=ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,FesComputerInterfaceMediaAtariStFloppyID,FesComputerInterfaceMediaAtariStFloppyWriteID});
 ComputerFixture f(FesComputerCapabilityVideoFixed720p60|FesComputerCapabilityMediaAtariStFloppy|FesComputerCapabilityMediaAtariStFloppyWrite,{{0,{737280,737280}}},descriptor);
 assert(f.driver.Identify(f.context,kComputerDeadline).error.ok());
 assert(f.driver.Start(f.context,kComputerDeadline).error.ok());
 auto& u=f.endpoint.unit(0);u.state=3;u.data.resize(737280);for(unsigned i=0;i<u.data.size();++i)u.data[i]=static_cast<unsigned char>(i*7+(i>>8));
 f.endpoint.dirty=true;f.endpoint.epoch=19;
 std::vector<unsigned char> captured;
 assert(f.driver.CaptureMedia(0,f.clock,kComputerDeadline,&captured).ok());
 assert(captured==u.data&&f.endpoint.frozen&&!f.endpoint.held&&f.endpoint.dirty);
 for(const auto&r:f.endpoint.requests)assert(r.opcode!=FesComputerOpcodeExecution||r.argument==1);
 assert(!f.driver.EjectMedia(0,kComputerDeadline).ok());
 assert(f.driver.MarkMediaSaved(0,kComputerDeadline).ok());assert(f.endpoint.frozen&&!f.endpoint.dirty);
 assert(f.driver.EjectMedia(0,kComputerDeadline).ok());assert(!f.endpoint.frozen&&u.state==1);
 assert(f.driver.ResumeMedia(0,kComputerDeadline).ok());assert(f.driver.ResumeMedia(0,kComputerDeadline).ok());
 u.state=3;unsigned attempts=0;f.endpoint.lose_request=[&](const mister_test::ComputerEndpoint::Request&r){if(r.opcode==FesComputerOpcodeMediaSnapshotData){++attempts;return true;}return false;};
 assert(!f.driver.CaptureMedia(0,f.clock,f.clock.NowMs()+100,&captured).ok());assert(captured.empty()&&f.endpoint.frozen&&attempts==1);
 f.endpoint.lose_request={};assert(f.driver.ResumeMedia(0,kComputerDeadline).ok());assert(!f.endpoint.frozen);
 unsigned saved_attempts=0;f.endpoint.frozen=true;
 f.endpoint.fail_after_request=[&](const mister_test::ComputerEndpoint::Request&r){if(r.opcode==FesComputerOpcodeMediaSnapshotControl&&r.argument==FesComputerMediaSnapshotSaved){++saved_attempts;return true;}return false;};
 assert(!f.driver.MarkMediaSaved(0,kComputerDeadline).ok());
 assert(saved_attempts==1&&f.endpoint.frozen&&f.endpoint.saved);
 f.endpoint.fail_after_request={};assert(f.driver.ResumeMedia(0,kComputerDeadline).ok());assert(!f.endpoint.frozen&&!f.endpoint.saved);
}

void TestC64MediaLimitsAndPulses()
{
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceMediaC64DiskID, FesComputerInterfaceMediaC64TapeID,
		FesComputerInterfaceMediaC64DiskWriteID, FesComputerInterfaceMemoryHpsDdrID});
	descriptor.abi.minor = 1;
	auto caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMediaC64Disk |
		FesComputerCapabilityMediaC64Tape | FesComputerCapabilityMediaC64DiskWrite | FesComputerCapabilityMemoryHpsDdr;
	const auto disk = std::make_pair(FesComputerC64DiskBytes, FesComputerC64DiskBytes);
	const auto tape = std::make_pair(FesComputerC64TapeMinBytes, FesComputerC64TapeMaxBytes);
	for (int wrong = 0; wrong < 3; ++wrong) {
		ComputerFixture f(wrong == 0 ? caps ^ FesComputerCapabilityMediaC64DiskWrite : caps,
			{{0, disk}, {1, tape}}, descriptor);
		if (wrong != 0) ++f.endpoint.unit(wrong - 1).maximum;
		assert(f.driver.Identify(f.context, kComputerDeadline).error.code == mister::ErrorCode::core_mismatch);
	}
	ComputerFixture f(caps, {{0, disk}, {1, tape}}, descriptor);
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	assert(f.driver.MediaWriteCapable(0) && !f.driver.MediaWriteCapable(1));
	std::string tap("C64-TAPE-RAW\1\0\0\0\3\20\0\0", 20);
	tap += std::string(4095, 42) + std::string("\0\0\5\0", 4);
	assert(f.Insert(tap, 1, tap.size()).ok());
	auto original = f.endpoint.unit(1).data;
	for (unsigned at : {0, 12, 13, 14, 15, 16, 4117}) {
		auto bad = tap;
		bad[at] = at == 4117 ? 0 : 7;
		assert(f.Insert(bad, 1, bad.size()).code == mister::ErrorCode::invalid_request);
		assert(f.endpoint.unit(1).state == 3 && f.endpoint.unit(1).data == original);
	}
	assert(f.Insert(std::string("C64-TAPE-RAW\0\0\0\0\1\0\0\0\0", 21), 1).ok());
}

void TestPcxtMediaSnapshot()
{
 auto descriptor=ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,FesComputerInterfaceMediaPcxtFloppyID,FesComputerInterfaceMediaPcxtFloppyWriteID});
 descriptor.abi.minor=1;
 ComputerFixture f(FesComputerCapabilityVideoFixed720p60|FesComputerCapabilityMediaPcxtFloppy|FesComputerCapabilityMediaPcxtFloppyWrite,{{0,{368640,368640}}},descriptor);
 assert(f.driver.Identify(f.context,kComputerDeadline).error.ok());
 assert(f.driver.Start(f.context,kComputerDeadline).error.ok());
 auto& u=f.endpoint.unit(0);u.state=3;u.data.resize(368640);for(unsigned i=0;i<u.data.size();++i)u.data[i]=static_cast<unsigned char>(i*7+(i>>8));
 f.endpoint.dirty=true;f.endpoint.epoch=19;
 std::vector<unsigned char> captured;
 assert(f.driver.CaptureMedia(0,f.clock,kComputerDeadline,&captured).ok());
 assert(captured==u.data&&f.endpoint.frozen&&f.endpoint.dirty);
 assert(f.driver.MarkMediaSaved(0,kComputerDeadline).ok());
 assert(f.endpoint.frozen&&!f.endpoint.dirty);
 assert(f.driver.ResumeMedia(0,kComputerDeadline).ok());
}

void TestMouseRelativeSplittingAndUncertainDelivery()
{
	const auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID, FesComputerInterfaceMouseRelativeID});
	ComputerFixture f(FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMouseRelative, {}, descriptor);
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	const auto before = f.endpoint.requests.size();
	assert(f.driver.SendMouseRelative(32767, -32768, 3, kComputerDeadline).ok());
	assert(f.endpoint.requests.size() - before == 259);
	assert(f.endpoint.mouse_x == 32767 && f.endpoint.mouse_y == -32768 && f.endpoint.mouse_buttons == 3);
	assert(f.driver.SendMouseRelative(0, 0, 0, kComputerDeadline).ok());
	assert(f.endpoint.mouse_buttons == 0);
	const auto valid = f.endpoint.requests.size();
	assert(f.driver.SendMouseRelative(1, 1, 4, kComputerDeadline).code == mister::ErrorCode::invalid_request);
	assert(f.endpoint.requests.size() == valid);
	unsigned attempts = 0;
	f.endpoint.lose_request = [&](const mister_test::ComputerEndpoint::Request& r) {
		if (r.opcode == FesComputerOpcodeMouseRelative) { ++attempts; return true; }
		return false;
	};
	assert(!f.driver.SendMouseRelative(300, 200, 1, f.clock.NowMs() + 10).ok());
	assert(attempts == 1);
    ComputerFixture applied(FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityMouseRelative, {}, descriptor);
    assert(applied.driver.Identify(applied.context,kComputerDeadline).error.ok());
    assert(applied.driver.Start(applied.context,kComputerDeadline).error.ok());
    unsigned accepted = 0;
    applied.endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& r) {
        if (r.opcode == FesComputerOpcodeMouseRelative) { ++accepted; return true; }
        return false;
    };
    assert(!applied.driver.SendMouseRelative(300,200,1,kComputerDeadline).ok());
    assert(accepted == 1 && applied.endpoint.mouse_x == 127 && applied.endpoint.mouse_y == 127);
	ComputerFixture legacy(FesComputerCapabilityVideoFixed720p60, {}, ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID}));
	assert(legacy.driver.Identify(legacy.context, kComputerDeadline).error.ok());
	const auto untouched = legacy.endpoint.requests.size();
	assert(legacy.driver.SendMouseRelative(1,1,0,kComputerDeadline).code == mister::ErrorCode::unsupported_interface);
	assert(legacy.endpoint.requests.size() == untouched);
}

} // namespace

// The shared 1.1 golden file (exchanges-1.1.json): scenarios, their guest
// machine events, and the final record words and wall clock.
struct Computer11Event {
	std::size_t before;
	std::string kind;
	unsigned first, second;
};
struct Computer11Scenario {
	std::string name;
	std::uint32_t capabilities = 0;
	unsigned abi_minor = 0;
	std::vector<ComputerExchange> exchanges;
	std::vector<Computer11Event> events;
	std::vector<std::uint16_t> final_words;
	std::vector<unsigned> final_clock;
	std::size_t floppy_bytes[2] = {0, 0};
	std::vector<unsigned> final_floppies;  // per drive: epoch, flags, state
};

std::vector<Computer11Scenario> ReadComputer11Scenarios()
{
	const auto source = std::regex_replace(ReadFile(
		"tests/fixtures/fes-computer-v1/exchanges-1.1.json"), std::regex("[[:space:]]"), "");
	assert(source.find("\"abi\":{\"id\":\"fes.computer\",\"major\":1,\"minor\":1,\"tag\":4}") !=
		std::string::npos);
	std::vector<std::size_t> starts;
	for (auto at = source.find("{\"abi_minor\":"); at != std::string::npos;
		at = source.find("{\"abi_minor\":", at + 1))
		starts.push_back(at);
	assert(starts.size() == 8);
	starts.push_back(source.size());
	const std::regex row("\\{\"argument\":([0-9]+),\"data\":([0-9]+),\"error\":([0-9]+),"
		"\"gpi\":([0-9]+),\"gpo\":\\[([0-9]+),([0-9]+)\\],\"index\":([0-9]+),"
		"\"name\":\"([^\"]+)\",\"opcode\":([0-9]+)\\}");
	const std::regex cmos("\\{\"before\":([0-9]+),\"byte\":([0-9]+),\"kind\":\"cmos-write\",\"value\":([0-9]+)\\}");
	const std::regex sector("\\{\"before\":([0-9]+),\"kind\":\"(sector-write(-begin)?)\",\"sector\":([0-9]+)\\}");
	const std::regex complete("\\{\"before\":([0-9]+),\"kind\":\"sector-write-complete\"\\}");
	const std::regex floppy("\\{\"before\":([0-9]+),\"kind\":\"floppy-write\",\"unit\":([0-9]+)\\}");
	std::vector<Computer11Scenario> result;
	for (std::size_t index = 0; index + 1 < starts.size(); ++index) {
		const auto text = source.substr(starts[index], starts[index + 1] - starts[index]);
		Computer11Scenario scenario;
		std::smatch match;
		assert(std::regex_search(text, match, std::regex("^\\{\"abi_minor\":([01]),")));
		scenario.abi_minor = static_cast<unsigned>(std::stoul(match[1]));
		assert(std::regex_search(text, match, std::regex("\"capabilities\":([0-9]+)")));
		scenario.capabilities = static_cast<std::uint32_t>(std::stoul(match[1]));
		assert(std::regex_search(text, match, std::regex("\\],\"name\":\"([^\"]+)\",\"units\"")));
		scenario.name = match[1];
		for (std::sregex_iterator it(text.begin(), text.end(), row), end; it != end; ++it) {
			const auto& m = *it;
			scenario.exchanges.push_back({m[8].str(),
				static_cast<unsigned>(std::stoul(m[9])), static_cast<unsigned>(std::stoul(m[7])),
				static_cast<unsigned>(std::stoul(m[1])), static_cast<unsigned>(std::stoul(m[3])),
				static_cast<unsigned>(std::stoul(m[2])),
				static_cast<std::uint32_t>(std::stoul(m[5])), static_cast<std::uint32_t>(std::stoul(m[6])),
				static_cast<std::uint32_t>(std::stoul(m[4]))});
		}
		for (std::sregex_iterator it(text.begin(), text.end(), cmos), end; it != end; ++it)
			scenario.events.push_back({std::stoul((*it)[1]), "cmos-write",
				static_cast<unsigned>(std::stoul((*it)[2])), static_cast<unsigned>(std::stoul((*it)[3]))});
		for (std::sregex_iterator it(text.begin(), text.end(), sector), end; it != end; ++it)
			scenario.events.push_back({std::stoul((*it)[1]), (*it)[2].str(),
				static_cast<unsigned>(std::stoul((*it)[4])), 0});
		for (std::sregex_iterator it(text.begin(), text.end(), complete), end; it != end; ++it)
			scenario.events.push_back({std::stoul((*it)[1]), "sector-write-complete", 0, 0});
		for (std::sregex_iterator it(text.begin(), text.end(), floppy), end; it != end; ++it)
			scenario.events.push_back({std::stoul((*it)[1]), "floppy-write",
				static_cast<unsigned>(std::stoul((*it)[2])), 0});
		// Floppy windows: the same pattern, at each drive's size.
		for (unsigned unit = 1; unit <= 2; ++unit)
			if (std::regex_search(text, match, std::regex("\"floppy_windows\":\\{.*\"" + std::to_string(unit) +
				"\":\\{\"bytes\":([0-9]+)")))
				scenario.floppy_bytes[unit - 1] = static_cast<std::size_t>(std::stoul(match[1]));
		if (std::regex_search(text, match, std::regex("\"floppies\":\\{\"1\":\\{\"epoch\":([0-9]+),"
			"\"flags\":([0-9]+),\"geometry\":\\[[0-9,]*\\],\"state\":([0-9]+),.*\"2\":\\{\"epoch\":([0-9]+),"
			"\"flags\":([0-9]+),\"geometry\":\\[[0-9,]*\\],\"state\":([0-9]+)")))
			for (unsigned k = 0; k < 6; ++k) scenario.final_floppies.push_back(static_cast<unsigned>(std::stoul(match[k + 1])));
		std::stable_sort(scenario.events.begin(), scenario.events.end(),
			[](const Computer11Event& a, const Computer11Event& b) { return a.before < b.before; });
		assert(std::regex_search(text, match, std::regex("\"persistent_words\":\\[([0-9,]+)\\]")));
		scenario.final_words = NumberList(match[1]);
		assert(std::regex_search(text, match, std::regex("\"wall_clock\":\\[([0-9,]*)\\]")));
		for (auto value : NumberList(match[1])) scenario.final_clock.push_back(value);
		result.push_back(std::move(scenario));
	}
	assert(result[0].name == "minor-0-endpoint" && result[0].abi_minor == 0);
	assert(result[1].name == "pc386-persistence-and-wall-clock" && result[1].abi_minor == 1);
	assert(result[2].name == "pcxt-persistence" && result[2].abi_minor == 1);
	assert(result[3].name == "machine-model-persistence" && result[3].abi_minor == 1);
	assert(result[4].name == "pc386-ata-disk");
	assert(result[5].name == "pc386-pc-floppy" && result[5].final_floppies.size() == 6 &&
		result[5].floppy_bytes[0] == 737280 && result[5].floppy_bytes[1] == 368640);
	assert(result[6].name == "persistence-without-layout" && result[7].name == "layout-without-persistence");
	return result;
}

void TestComputer11ReplaysSharedFixtureThroughEndpoint()
{
	// The disk scenario's synthetic window: 2 MiB of (offset * 7 + (offset >> 11)).
	std::vector<std::uint8_t> window(2u << 20);
	for (std::size_t offset = 0; offset < window.size(); ++offset)
		window[offset] = static_cast<std::uint8_t>(offset * 7 + (offset >> 11));
	for (const auto& scenario : ReadComputer11Scenarios()) {
		mister_test::ComputerEndpoint endpoint(scenario.capabilities, {});
		endpoint.abi_minor = scenario.abi_minor;
		auto image = window;
		endpoint.window = &image;
		std::vector<std::uint8_t> floppy_images[2];
		for (unsigned k = 0; k < 2; ++k) {
			floppy_images[k].resize(scenario.floppy_bytes[k]);
			for (std::size_t offset = 0; offset < scenario.floppy_bytes[k]; ++offset)
				floppy_images[k][offset] = static_cast<std::uint8_t>(offset * 7 + (offset >> 11));
			endpoint.floppies[k].region = &floppy_images[k];
		}
		std::size_t next = 0;
		for (std::size_t n = 0; n < scenario.exchanges.size(); ++n) {
			for (; next < scenario.events.size() && scenario.events[next].before == n; ++next) {
				const auto& kind = scenario.events[next].kind;
				if (kind == "sector-write") { endpoint.GuestSectorWrite(scenario.events[next].first); continue; }
				if (kind == "sector-write-begin") { endpoint.GuestSectorWriteBegin(scenario.events[next].first); continue; }
				if (kind == "sector-write-complete") { endpoint.GuestSectorWriteComplete(); continue; }
				if (kind == "floppy-write") { endpoint.GuestFloppyWrite(scenario.events[next].first); continue; }
				endpoint.GuestCmosWrite(scenario.events[next].first,
					static_cast<std::uint8_t>(scenario.events[next].second));
			}
			const auto& x = scenario.exchanges[n];
			const auto result = endpoint.Handle(x.opcode, x.index, x.argument);
			if (result.first != x.error || (result.first ? result.first : result.second) != x.data) {
				fprintf(stderr, "%s: %s\n", scenario.name.c_str(), x.name.c_str());
				abort();
			}
		}
		assert(next == scenario.events.size());
		assert(endpoint.machine_words == scenario.final_words);
		assert(endpoint.clock == scenario.final_clock);
		for (unsigned k = 0; k < 2 && !scenario.final_floppies.empty(); ++k) {
			const auto& f = endpoint.floppies[k];
			const unsigned flags = (f.dirty ? 1 : 0) | (f.frozen ? 2 : 0) | (f.failed ? 8 : 0);
			assert(f.epoch == scenario.final_floppies[k * 3] && flags == scenario.final_floppies[k * 3 + 1] &&
				f.state == scenario.final_floppies[k * 3 + 2]);
		}
	}
}

mister::native::CoreDescriptor Pc386Descriptor()
{
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceAudioPcmS16Stereo48kID,
		FesComputerInterfaceMouseRelativeID, FesComputerInterfacePersistenceWordsID,
		FesComputerInterfacePc386MachineID, FesComputerInterfaceRtcWallClockID});
	descriptor.core.id = "fes.pc386";
	descriptor.abi.minor = 1;
	descriptor.interfaces.pop_back();  // no Apple II bus
	return descriptor;
}

std::tm LocalTime(int year, int month, int day, int hour, int minute, int second, int weekday)
{
	std::tm time {};
	time.tm_year = year - 1900;
	time.tm_mon = month - 1;
	time.tm_mday = day;
	time.tm_hour = hour;
	time.tm_min = minute;
	time.tm_sec = second;
	time.tm_wday = weekday;
	return time;
}

void TestPc386IdentityPersistenceAndWallClock()
{
	const std::uint32_t live = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock;
	{
		// A 1.1 identity reads word 16 and checks it like word 7.
		ComputerFixture f(live, {}, Pc386Descriptor());
		f.endpoint.abi_minor = 1;
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.observed_capabilities() == live && f.driver.WallClockCapable());
		std::size_t identity = 0;
		for (const auto& request : f.endpoint.requests)
			if (request.opcode == FesComputerOpcodeIdentity) assert(request.index == identity++);
		assert(identity == 17);
	}
	for (const std::uint32_t wrong : {live & ~FesComputerCapabilityRtcWallClock,
		live | FesComputerCapabilityMediaAtaDisk}) {
		ComputerFixture f(wrong, {}, Pc386Descriptor());
		f.endpoint.abi_minor = 1;
		const auto result = f.driver.Identify(f.context, kComputerDeadline);
		assert(result.error.code == mister::ErrorCode::core_mismatch);
	}
	{
		// A 1.0 endpoint rejects word 16, so it never identifies as 1.1.
		ComputerFixture f(live, {}, Pc386Descriptor());
		f.endpoint.abi_minor = 0;
		assert(!f.driver.Identify(f.context, kComputerDeadline).error.ok());
	}
	ComputerFixture f(live, {}, Pc386Descriptor());
	f.endpoint.abi_minor = 1;
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	std::vector<std::uint16_t> record(72, 0);
	record[0] = 3;
	record[2] = 1;
	record[4] = 0x240;
	record[5] = 5;
	record[6] = 1;
	for (unsigned word = 8; word < 72; ++word) record[word] = static_cast<std::uint16_t>(word * 0x0101);
	auto invalid = record;
	invalid[5] = 9;
	std::size_t start = f.endpoint.requests.size();
	assert(!f.driver.RestoreData(f.context, invalid, kComputerDeadline).ok());
	assert(f.Since(start).empty());
	assert(f.driver.RestoreData(f.context, record, kComputerDeadline).ok());
	assert(f.endpoint.machine_words == record);
	// Opcodes 24..27: Begin, 72 writes, Commit.
	const auto restore = f.Since(start);
	assert(restore.size() == 74 && restore.front().opcode == FesComputerOpcodeDataControl &&
		restore.back().opcode == FesComputerOpcodeDataControl &&
		restore[1].opcode == FesComputerOpcodeDataWrite);
	assert(f.driver.SetWallClock(LocalTime(2026, 10, 28, 14, 5, 37, 3), kComputerDeadline).ok());
	assert(f.endpoint.clock == std::vector<unsigned>({2026, 10, 28, 14, 5, 37, 4}));
	// A leap second holds at 59; an unsynced kit time, before 2026, starts the
	// clock at the floor, noon on 2026-01-01, a Thursday.
	assert(f.driver.SetWallClock(LocalTime(2026, 12, 31, 23, 59, 60, 4), kComputerDeadline).ok());
	assert(f.endpoint.clock == std::vector<unsigned>({2026, 12, 31, 23, 59, 59, 5}));
	for (const auto& unsynced : {LocalTime(1970, 1, 1, 0, 0, 5, 4), LocalTime(2025, 12, 31, 23, 59, 59, 3)}) {
		assert(!mister::native::WallClockSynced(unsynced));
		assert(f.driver.SetWallClock(unsynced, kComputerDeadline).ok());
		assert(f.endpoint.clock == std::vector<unsigned>({2026, 1, 1, 12, 0, 0, 5}));
	}
	assert(mister::native::WallClockSynced(LocalTime(2026, 1, 1, 0, 0, 0, 4)));
	assert(f.driver.Pc386MachineCapable());
	const auto out_of_range = f.driver.SetWallClock(LocalTime(2100, 1, 1, 0, 0, 0, 5), kComputerDeadline);
	assert(out_of_range.code == mister::ErrorCode::invalid_request && out_of_range.phase == "transport");
	for (const bool timeout : {false, true}) {
		ComputerFixture failed(live, {}, Pc386Descriptor());
		failed.endpoint.abi_minor = 1;
		assert(failed.driver.Identify(failed.context, kComputerDeadline).error.ok());
		if (timeout) {
			failed.endpoint.fail_after_request = [](const mister_test::ComputerEndpoint::Request& request) {
				return request.opcode == FesComputerOpcodeWallClock && request.index == 1;
			};
		} else {
			failed.endpoint.reject_request = [](const mister_test::ComputerEndpoint::Request& request) {
				return request.opcode == FesComputerOpcodeWallClock && request.index == 1 ?
					FesSimpleComputerErrorInvalidState : 0;
			};
		}
		const auto error = failed.driver.SetWallClock(LocalTime(2026, 10, 28, 14, 5, 37, 3),
			kComputerDeadline);
		assert(error.code == mister::ErrorCode::io_failed && error.phase == "transport");
	}
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	start = f.endpoint.requests.size();
	assert(!f.driver.SetWallClock(LocalTime(2026, 10, 28, 14, 5, 37, 3), kComputerDeadline).ok());
	assert(f.Since(start).empty());
	f.endpoint.GuestCmosWrite(0x40, 0x5a);
	std::vector<std::uint16_t> captured;
	assert(f.driver.CaptureData(f.context, kComputerDeadline, &captured).ok());
	auto expected = record;
	expected[8 + 0x20] = static_cast<std::uint16_t>((expected[8 + 0x20] & 0xff00) | 0x5a);
	assert(captured == expected);
	assert(f.driver.ResumeData(f.context, kComputerDeadline).ok());
	assert(f.endpoint.data_snapshot.empty());
}

void TestPcxtMachineIdentityAndPersistence()
{
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceAudioPcmS16Stereo48kID,
		FesComputerInterfacePersistenceWordsID, FesComputerInterfacePcxtMachineID});
	descriptor.core.id = "fes.pcxt-dos";
	descriptor.abi.minor = 1;
	descriptor.interfaces.pop_back();
	const std::uint32_t live = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityPersistenceWords |
		FesComputerCapabilityPcxtMachine;
	ComputerFixture f(live, {}, descriptor);
	f.endpoint.abi_minor = 1;
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.observed_capabilities() == live);
	assert(!f.driver.Pc386MachineCapable());
	std::vector<std::uint16_t> invalid = {3, 0, 0, 0};
	assert(!f.driver.RestoreData(f.context, invalid, kComputerDeadline).ok());
	std::vector<std::uint16_t> record = {2, 2, 0, 0};
	assert(f.driver.RestoreData(f.context, record, kComputerDeadline).ok());
	assert(f.endpoint.machine_words == record);
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	std::vector<std::uint16_t> captured;
	assert(f.driver.CaptureData(f.context, kComputerDeadline, &captured).ok());
	assert(captured == record);
	assert(f.driver.ResumeData(f.context, kComputerDeadline).ok());
}

void TestMachineModelIdentityAndPersistence()
{
	auto descriptor = ComputerDescriptor({FesComputerInterfaceVideoFixed720p60ID,
		FesComputerInterfaceKeyboardHidID, FesComputerInterfaceAudioPcmS16Stereo48kID,
		FesComputerInterfacePersistenceWordsID, FesComputerInterfaceMachineModelID});
	descriptor.core.id = "fes.zx81";
	descriptor.abi.minor = 1;
	descriptor.interfaces.pop_back();
	const std::uint32_t live = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityPersistenceWords |
		FesComputerCapabilityMachineModel;
	ComputerFixture f(live, {}, descriptor);
	f.endpoint.abi_minor = 1;
	f.endpoint.model_max = 3;
	f.endpoint.memory_max = 1;
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
	assert(f.driver.observed_capabilities() == live);
	// Not a legal record at all, then one this core has no such model for.
	assert(!f.driver.RestoreData(f.context, {0, 0, 1, 0}, kComputerDeadline).ok());
	assert(!f.driver.RestoreData(f.context, {4, 0, 0, 0}, kComputerDeadline).ok());
	assert(f.endpoint.machine_words == std::vector<std::uint16_t>(4, 0));
	const std::vector<std::uint16_t> record = {3, 1, 0, 0};
	assert(f.driver.RestoreData(f.context, record, kComputerDeadline).ok());
	assert(f.endpoint.machine_words == record);
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	std::vector<std::uint16_t> captured;
	assert(f.driver.CaptureData(f.context, kComputerDeadline, &captured).ok());
	assert(captured == record);
	assert(f.driver.ResumeData(f.context, kComputerDeadline).ok());
}

void TestPc386AtaDiskCommitPollAndDirtyMap()
{
	auto descriptor = Pc386Descriptor();
	descriptor.interfaces.push_back({FesComputerInterfaceMediaAtaDiskID, 1, 0, true});
	const std::uint32_t live = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock | FesComputerCapabilityMediaAtaDisk;
	ComputerFixture f(live, {}, descriptor);
	f.endpoint.abi_minor = 1;
	std::vector<std::uint8_t> window(2u << 20);
	for (std::size_t offset = 0; offset < window.size(); ++offset)
		window[offset] = static_cast<std::uint8_t>(offset * 13 + (offset >> 9));
	f.endpoint.window = &window;
	f.endpoint.verify_reads = 3;
	assert(f.driver.Identify(f.context, kComputerDeadline).error.ok() && f.driver.AtaDiskCapable());
	mister::native::FesGpCoreDriver::AtaDiskInfo info;
	assert(f.driver.ReadAtaDiskInfo(kComputerDeadline, &info).ok());
	assert(info.state == 1 && info.minimum == (1u << 20) && info.maximum == (128u << 20) && info.chunk_sectors == 128);
	std::uint32_t crc = 0xffffffffu;
	for (auto byte : window) {
		crc ^= byte;
		for (unsigned bit = 0; bit < 8; ++bit) crc = (crc >> 1) ^ ((crc & 1u) ? 0xedb88320u : 0u);
	}
	crc ^= 0xffffffffu;
	assert(f.driver.AtaDiskControl(FesComputerDiskControlPrepare, kComputerDeadline).ok());
	// A wrong CRC ends the poll with the unit loading. It is input, not
	// identity: the staged file can be right while the window is wrong.
	const mister::Error crc_error = f.driver.CommitAtaDisk(4096, 4, 16, 63, crc ^ 1, kComputerDeadline);
	assert(crc_error.code == mister::ErrorCode::corrupt_data && crc_error.phase == "input");
	assert(f.endpoint.disk_state == 2 && f.endpoint.disk_error);
	assert(f.driver.AtaDiskControl(FesComputerDiskControlPrepare, kComputerDeadline).ok());
	f.endpoint.after_disk_commit = [&] {
		f.endpoint.disk_error = false;
		f.endpoint.disk_state = 1;
	};
	assert(f.driver.CommitAtaDisk(4096, 4, 16, 63, crc ^ 1, kComputerDeadline).code ==
		mister::ErrorCode::io_failed);
	assert(!f.endpoint.disk_error && f.endpoint.disk_state == 1);
	f.endpoint.after_disk_commit = {};
	assert(f.driver.AtaDiskControl(FesComputerDiskControlPrepare, kComputerDeadline).ok());
	const std::size_t start = f.endpoint.requests.size();
	assert(f.driver.CommitAtaDisk(4096, 4, 16, 63, crc, kComputerDeadline).ok());
	assert(f.endpoint.disk_state == 3 && f.endpoint.disk_geometry == std::vector<unsigned>({4096, 4, 16, 63}));
	// Eight words, Commit, three state reads of verifying and the ready one.
	const auto commit = f.Since(start);
	assert(commit.size() == 8 + 1 + 4 && commit[8].opcode == FesComputerOpcodeDiskControl);
	for (std::size_t at = 9; at < commit.size(); ++at)
		assert(commit[at].opcode == FesComputerOpcodeDiskInfo && commit[at].index == 5);
	assert(f.driver.Start(f.context, kComputerDeadline).error.ok());
	for (std::uint32_t sector : {0u, 300u, 4095u, 129u}) f.endpoint.GuestSectorWrite(sector, 0x5a);
	std::vector<std::uint32_t> dirty;
	assert(!f.driver.ReadAtaDirty(kComputerDeadline, &dirty).ok());
	assert(f.driver.AtaDiskControl(FesComputerDiskControlFreeze, kComputerDeadline).ok());
	assert(f.driver.ReadAtaDirty(kComputerDeadline, &dirty).ok());
	assert(dirty == std::vector<std::uint32_t>({0, 1, 2, 31}));
	assert(f.driver.AtaDiskControl(FesComputerDiskControlSaved, kComputerDeadline).ok());
	assert(f.driver.ReadAtaDirty(kComputerDeadline, &dirty).ok() && dirty.empty());
	{
		auto cd_desc = descriptor;
		cd_desc.interfaces.push_back({FesComputerInterfaceMediaAtapiCdID, 1, 0, true});
		ComputerFixture cd(live | FesComputerCapabilityMediaAtapiCd, {}, cd_desc);
		cd.endpoint.abi_minor = 1;
		assert(cd.driver.Identify(cd.context, kComputerDeadline).error.ok());
		assert(cd.driver.AtapiCdCapable());
		mister::native::FesGpCoreDriver::AtaDiskInfo cd_info;
		assert(cd.driver.ReadAtapiCdInfo(kComputerDeadline, &cd_info).ok());
		assert(cd_info.state == FesComputerMediaStateEmpty);
		assert(cd.driver.AtapiCdControl(FesComputerDiskControlPrepare, kComputerDeadline).ok());
		assert(cd.driver.AtapiCdControl(FesComputerDiskControlCommit, kComputerDeadline).ok());
		assert(cd.driver.ReadAtapiCdInfo(kComputerDeadline, &cd_info).ok());
		assert(cd_info.state == FesComputerMediaStateReady && cd_info.epoch == 1);
		assert(cd.driver.AtapiCdControl(FesComputerDiskControlEject, kComputerDeadline).ok());
		assert(cd.driver.ReadAtapiCdInfo(kComputerDeadline, &cd_info).ok());
		assert(cd_info.state == FesComputerMediaStateEmpty && cd_info.epoch == 2);
	}
}

// The DE25 standard shell's firmware machines on the real DE25 register
// transport, against the port of fes_firmware_upload.v.
constexpr std::uint32_t kSpectrumCapabilities = 0x202f, kAtariStCapabilities = 0x278f, kC64Capabilities = 0x204f;
const std::pair<std::uint32_t, std::uint32_t> kSpectrumTapeLimits = {
	FesComputerSpectrumTapeMinBytes, FesComputerSpectrumTapeMaxBytes};
const std::pair<std::uint32_t, std::uint32_t> kAtariStFloppyLimits = {
	FesComputerAtariStFloppyGeometryMinBytes, FesComputerAtariStFloppyGeometryMaxBytes};
const std::pair<std::uint32_t, std::uint32_t> kC64DiskLimits = {FesComputerC64DiskBytes, FesComputerC64DiskBytes};

std::string FirmwareImage(std::size_t bytes)
{
	std::string image(bytes, '\0');
	for (std::size_t i = 0; i < bytes; ++i) image[i] = static_cast<char>((i * 31 + 7) ^ (i >> 8));
	return image;
}

struct FirmwareFixture {
	AtomicComputerBridge bridge;
	mister::native::De25ComputerMmio registers;
	TickClock clock;
	mister::native::FesGp gp;
	mister::native::FesGpCoreDriver driver;
	mister::native::CoreDescriptor descriptor;
	mister::native::CoreDriverContext context;
	FirmwareFixture(std::uint32_t capabilities, std::pair<std::uint32_t, std::uint32_t> unit,
		mister::native::CoreDescriptor declared, std::uint32_t endpoint_bytes)
		: bridge(capabilities, "00112233445566778899aabbccddeeff", unit), registers(bridge),
		  gp(registers, clock, mister::native::FesGpTransport::de25_computer), driver(gp),
		  descriptor(std::move(declared))
	{
		descriptor.build.id = "00112233445566778899aabbccddeeff";
		bridge.endpoint.firmware_bytes = endpoint_bytes;
		context.descriptor = &descriptor;
	}
	mister::Error Upload(mister::native::FesGpCoreDriver& target, const std::string& image,
		bool* uploaded = nullptr)
	{
		ComputerMediaFile file(image);
		mister::native::ComputerMediaSnapshot snapshot;
		assert(snapshot.Prepare(file.path, static_cast<std::uint32_t>(image.size()),
			static_cast<std::uint32_t>(image.size()), clock, kComputerDeadline).ok());
		return target.UploadFirmware(snapshot, clock, kComputerDeadline, uploaded);
	}
	unsigned Count(std::size_t from, unsigned opcode) const
	{
		unsigned count = 0;
		for (std::size_t i = from; i < bridge.endpoint.requests.size(); ++i)
			if (bridge.endpoint.requests[i].opcode == opcode) ++count;
		return count;
	}
	// The raw release a host could send without the driver.
	bool RawReleaseRejected()
	{
		std::uint16_t response = 0;
		const auto error = gp.Exchange(FesComputerOpcodeExecution, 0, FesComputerExecutionRelease,
			kComputerDeadline, &response);
		return !error.ok() && bridge.endpoint.held;
	}
};

void TestFirmwareUploadPrecedesReleaseOnDe25Machines()
{
	struct Machine {
		std::uint32_t capabilities;
		std::pair<std::uint32_t, std::uint32_t> unit;
		mister::native::CoreDescriptor descriptor;
		std::uint32_t bytes;
	};
	const Machine machines[] = {
		{kSpectrumCapabilities, kSpectrumTapeLimits, mister_test::De25SpectrumDescriptor(16384), 16384},
		{kSpectrumCapabilities, kSpectrumTapeLimits, mister_test::De25SpectrumDescriptor(32768), 32768},
		{kAtariStCapabilities, kAtariStFloppyLimits, mister_test::De25AtariStDescriptor(), 196608},
		{kC64Capabilities, kC64DiskLimits, mister_test::De25C64Descriptor(), 36864},
	};
	for (const auto& machine : machines) {
		FirmwareFixture f(machine.capabilities, machine.unit, machine.descriptor, machine.bytes);
		const std::string image = FirmwareImage(machine.bytes);
		assert(f.driver.Identify(f.context, kComputerDeadline).error.ok());
		assert(f.driver.FirmwareUploadDeclared() && f.driver.OwnsAudio());
		// Release before upload: the driver names the missing step without a
		// request, and the endpoint itself refuses a raw release.
		auto before = f.bridge.endpoint.requests.size();
		const auto early = f.driver.Start(f.context, kComputerDeadline);
		assert(early.error.code == mister::ErrorCode::invalid_request && early.error.phase == "firmware" &&
			!early.mutation_attempted && f.bridge.endpoint.requests.size() == before);
		assert(f.RawReleaseRejected());
		before = f.bridge.endpoint.requests.size();
		bool uploaded = false;
		assert(f.Upload(f.driver, image, &uploaded).ok() && uploaded);
		assert(f.bridge.endpoint.firmware_state == FesFirmwareUploadStateReady && f.bridge.endpoint.held);
		assert(std::string(f.bridge.endpoint.firmware.begin(), f.bridge.endpoint.firmware.end()) == image);
		// Info, the four header words, every byte pair once, Commit, Info.
		assert(f.Count(before, FesFirmwareUploadOpcodeInfo) == 10 &&
			f.Count(before, FesFirmwareUploadOpcodeBegin) == 4 &&
			f.Count(before, FesFirmwareUploadOpcodeData) == machine.bytes / 2 &&
			f.Count(before, FesFirmwareUploadOpcodeCommit) == 1 &&
			f.bridge.endpoint.requests.size() - before == 15 + machine.bytes / 2);
		assert(f.bridge.endpoint.requests[before].opcode == FesFirmwareUploadOpcodeInfo &&
			f.bridge.endpoint.requests[before + 5].opcode == FesFirmwareUploadOpcodeBegin);
		// A second driver session over the loaded core reads Info and skips.
		mister::native::FesGp second_gp(f.registers, f.clock, mister::native::FesGpTransport::de25_computer);
		mister::native::FesGpCoreDriver second(second_gp);
		second.BeginSession();
		assert(second.Identify(f.context, kComputerDeadline).error.ok());
		before = f.bridge.endpoint.requests.size();
		uploaded = true;
		assert(f.Upload(second, image, &uploaded).ok() && !uploaded);
		assert(f.bridge.endpoint.requests.size() - before == 5 &&
			f.Count(before, FesFirmwareUploadOpcodeInfo) == 5);
		assert(second.Start(f.context, kComputerDeadline).error.ok() && !f.bridge.endpoint.held);
		// Begin is valid only while held: a running machine's ROM never changes.
		before = f.bridge.endpoint.requests.size();
		assert(f.Upload(second, image).code == mister::ErrorCode::busy &&
			f.bridge.endpoint.requests.size() == before);
	}
}

void TestFirmwareUploadRefusals()
{
	const std::string image = FirmwareImage(16384);
	auto fixture = [](std::uint32_t endpoint_bytes = 16384,
		mister::native::CoreDescriptor declared = mister_test::De25SpectrumDescriptor(16384)) {
		return std::unique_ptr<FirmwareFixture>(new FirmwareFixture(kSpectrumCapabilities,
			kSpectrumTapeLimits, std::move(declared), endpoint_bytes));
	};
	auto stays_held = [](FirmwareFixture& f) {
		assert(!f.driver.Start(f.context, kComputerDeadline).error.ok());
		assert(f.RawReleaseRejected());
		assert(f.bridge.endpoint.firmware_state != FesFirmwareUploadStateReady);
	};
	{
		// Wrong size: the endpoint names another image. Nothing is begun.
		auto f = fixture(32768);
		assert(f->driver.Identify(f->context, kComputerDeadline).error.ok());
		const auto before = f->bridge.endpoint.requests.size();
		const auto error = f->Upload(f->driver, image);
		assert(error.code == mister::ErrorCode::core_mismatch && error.phase == "firmware");
		assert(f->Count(before, FesFirmwareUploadOpcodeBegin) == 0 &&
			f->bridge.endpoint.firmware_state == FesFirmwareUploadStateEmpty);
		stays_held(*f);
	}
	{
		// The package does not declare the interface: its opcodes are never sent.
		auto declared = mister_test::De25SpectrumDescriptor(16384);
		declared.interfaces.pop_back();
		auto f = fixture(0, declared);
		assert(f->driver.Identify(f->context, kComputerDeadline).error.ok());
		const auto before = f->bridge.endpoint.requests.size();
		assert(!f->driver.FirmwareUploadDeclared());
		assert(f->Upload(f->driver, image).code == mister::ErrorCode::unsupported_interface &&
			f->bridge.endpoint.requests.size() == before);
	}
	{
		// Declared, but the endpoint lacks it: Info answers invalid opcode.
		auto f = fixture(0);
		assert(f->driver.Identify(f->context, kComputerDeadline).error.ok());
		const auto before = f->bridge.endpoint.requests.size();
		assert(!f->Upload(f->driver, image).ok() &&
			f->bridge.endpoint.requests.size() - before == 1);
		assert(!f->driver.Start(f->context, kComputerDeadline).error.ok() && f->bridge.endpoint.held);
	}
	{
		// A CRC mismatch at Commit leaves the image loading, never ready.
		auto f = fixture();
		assert(f->driver.Identify(f->context, kComputerDeadline).error.ok());
		f->bridge.endpoint.reject_request = [&](const mister_test::ComputerEndpoint::Request& request) {
			if (request.opcode == FesFirmwareUploadOpcodeCommit) f->bridge.endpoint.firmware_expected_crc ^= 1;
			return 0u;
		};
		assert(!f->Upload(f->driver, image).ok());
		f->bridge.endpoint.reject_request = nullptr;
		assert(f->bridge.endpoint.firmware_state == FesFirmwareUploadStateLoading);
		stays_held(*f);
	}
	{
		// A rejected data word ends the transfer; it is not replayed.
		auto f = fixture();
		assert(f->driver.Identify(f->context, kComputerDeadline).error.ok());
		unsigned data = 0;
		f->bridge.endpoint.reject_request = [&](const mister_test::ComputerEndpoint::Request& request) {
			return request.opcode == FesFirmwareUploadOpcodeData && ++data == 300 ? 4u : 0u;
		};
		const auto before = f->bridge.endpoint.requests.size();
		assert(!f->Upload(f->driver, image).ok());
		f->bridge.endpoint.reject_request = nullptr;
		assert(f->Count(before, FesFirmwareUploadOpcodeData) == 300 &&
			f->Count(before, FesFirmwareUploadOpcodeCommit) == 0);
		stays_held(*f);
		// A fresh Begin from word 0 recovers the same held core.
		bool uploaded = false;
		assert(f->Upload(f->driver, image, &uploaded).ok() && uploaded);
		assert(f->driver.Start(f->context, kComputerDeadline).error.ok() && !f->bridge.endpoint.held);
	}
}

// Recovery of a lost process: each standard machine proves its live identity,
// and one with a writable medium must hold nothing unsaved.
void TestRetainedStandardMachineGuards()
{
	for (unsigned mode = 0; mode < 6; ++mode) {
		const bool st = mode >= 2;
		auto descriptor = st ? mister_test::De25AtariStDescriptor() : mister_test::De25SpectrumDescriptor();
		FirmwareFixture f(st ? kAtariStCapabilities : kSpectrumCapabilities,
			st ? kAtariStFloppyLimits : kSpectrumTapeLimits, descriptor, st ? 196608 : 16384);
		if (mode == 1) f.descriptor.build.id[0] = 'f';
		if (mode >= 3) {
			// A loaded floppy; mode 4 has guest writes the lost session never stored.
			f.bridge.endpoint.unit(0).state = FesComputerMediaStateReady;
			f.bridge.endpoint.unit(0).data.assign(FesComputerAtariStFloppyBytes, 0);
			f.bridge.endpoint.dirty = mode == 4;
		}
		// Mode 5 keeps the floppy write and geometry but drops the floppy they extend.
		if (mode == 5) f.descriptor.interfaces.erase(f.descriptor.interfaces.begin() + 8);
		f.driver.BeginSession();
		const auto error = f.driver.EnsureRetainedComputerSaved(f.descriptor, kComputerDeadline);
		assert(error.ok() == (mode == 0 || mode == 2 || mode == 3));
		if (mode == 4) assert(error.code == mister::ErrorCode::save_failed && f.bridge.endpoint.dirty);
		if (mode == 5) assert(error.code == mister::ErrorCode::unsupported_interface &&
			f.bridge.endpoint.requests.empty());
		// Abandonment adopts nothing and sends no firmware or media mutation.
		assert(!f.driver.home_computer() && f.driver.media_units().empty());
		for (const auto& request : f.bridge.endpoint.requests)
			assert(request.opcode == FesComputerOpcodeIdentity ||
				(st && (request.opcode == FesComputerOpcodeMediaSnapshotInfo ||
					(request.opcode == FesComputerOpcodeMediaSnapshotControl &&
					 request.argument == FesComputerMediaSnapshotFreeze))));
	}
	// The Spectrum's optional snapshot formats are part of its registered
	// contract as declared: optional, as the package declares them.
	for (unsigned mode = 0; mode < 2; ++mode) {
		FirmwareFixture f(kSpectrumCapabilities, kSpectrumTapeLimits,
			mister_test::De25SpectrumDescriptor(), 16384);
		assert(f.descriptor.interfaces[8].id == "fes.media.spectrum-snapshot" && !f.descriptor.interfaces[8].required);
		if (mode == 1) f.descriptor.interfaces[8].required = true;
		f.driver.BeginSession();
		const auto error = f.driver.EnsureRetainedComputerSaved(f.descriptor, kComputerDeadline);
		assert(error.ok() == (mode == 0));
		if (mode == 1) assert(error.code == mister::ErrorCode::unsupported_interface &&
			f.bridge.endpoint.requests.empty());
	}
	// A retained pc386 keeps its ATA disk in its window in HPS DDR; nothing
	// here can tell whether the lost session stored it, so it is refused
	// before any request, whatever its live state.
	FirmwareFixture pc386(kSpectrumCapabilities, kSpectrumTapeLimits, mister_test::De25Pc386Descriptor(), 0);
	pc386.driver.BeginSession();
	const auto refused = pc386.driver.EnsureRetainedComputerSaved(pc386.descriptor, kComputerDeadline);
	assert(refused.code == mister::ErrorCode::save_failed && refused.phase == "save");
	assert(pc386.bridge.endpoint.requests.empty());
	// A capture-only window core (Spectrum on fes.capture.de25-native) has no
	// writable guest disk in HPS DDR, so retained recovery still succeeds.
	FirmwareFixture spec_cap(kSpectrumCapabilities | 0x1000u, kSpectrumTapeLimits,
		mister_test::De25SpectrumCaptureDescriptor(), 16384);
	spec_cap.driver.BeginSession();
	assert(spec_cap.driver.EnsureRetainedComputerSaved(spec_cap.descriptor, kComputerDeadline).ok());
}

struct FakeCoreV2Mmio final : mister::native::Mmio {
	std::uint64_t caps = 0;
	std::string build_id = "0123456789abcdef0011223344556677";
	bool toggle = false;
	std::uint32_t gpi = mister::native::generated::FesCoreSignature;
	std::array<std::uint16_t, 8> video = {320, 240, 4, 3, 0, 60000, 0, 1};
	std::uint32_t wall_clock_writes = 0;
	std::uint32_t last_wall_clock_op = 0;
	bool exec_held = true;
	struct Unit {
		bool present = false, rom_load = false, hot_swap = false, writable = false;
		std::uint16_t state = 1, epoch = 0;
		std::uint32_t min = 4, max = 64;
		std::uint32_t total = 0, received = 0;
		bool active = false;
	} units[8]{};
	mister::Error Read32(std::uint32_t, std::uint32_t* value) override { *value = gpi; return {}; }
	mister::Error Write32(std::uint32_t, std::uint32_t word) override {
		const bool next = (word & mister::native::generated::FesCoreRequestMask) != 0;
		if (next == toggle) return {};
		toggle = next;
		const std::uint32_t op = (word >> 24) & 0x7fu;
		const std::uint32_t idx = (word >> 16) & 0xffu;
		std::uint16_t resp = 0;
		bool err = false;
		using namespace mister::native::generated;
		if (op == FesCoreOpcodeIdentity) {
			if (idx == 0) resp = FesCoreIdentityMagic0;
			else if (idx == 1) resp = FesCoreIdentityMagic1;
			else if (idx == 2) resp = FesCoreTransportMajor;
			else if (idx == 3) resp = FesCoreTransportMinor;
			else if (idx == 4) resp = FesCoreAbiTag;
			else if (idx == 5) resp = FesCoreAbiMajor;
			else if (idx == 6) resp = FesCoreAbiMinor;
			else if (idx == 7) resp = 4;
			else if (idx >= 8 && idx < 16) {
				const std::size_t off = (idx - 8) * 4;
				const auto hex = [&](char c) -> std::uint16_t { return c <= '9' ? c - '0' : c - 'a' + 10; };
				const std::uint16_t b0 = (hex(build_id[off]) << 4) | hex(build_id[off + 1]);
				const std::uint16_t b1 = (hex(build_id[off + 2]) << 4) | hex(build_id[off + 3]);
				resp = b0 | (b1 << 8);
			} else if (idx >= 16 && idx < 20) {
				resp = static_cast<std::uint16_t>((caps >> ((idx - 16) * 16)) & 0xffffu);
			} else { err = true; resp = FesCoreErrorInvalidIndex; }
		} else if (op == FesCoreOpcodeExecution && idx == 0) {
			const std::uint16_t arg = static_cast<std::uint16_t>(word & 0xffffu);
			if (arg > 1) { err = true; resp = FesCoreErrorInvalidArgument; }
			else exec_held = (arg == 0);
		} else if (op == FesCoreOpcodeVideoInfo && idx < 8) {
			resp = video[idx];
		} else if (op == FesCoreOpcodeMediaInfo && idx < 64) {
			const auto& u = units[idx / 8];
			const std::uint32_t f = idx % 8;
			const std::uint16_t flags = (u.rom_load ? FesCoreMediaFlagRomLoadOnlyMask : 0) |
				(u.hot_swap ? FesCoreMediaFlagHotSwapMask : 0) |
				(u.writable ? FesCoreMediaFlagWritableMask : 0);
			if (!u.present) resp = 0;
			else if (f == 0) resp = u.min & 0xffffu;
			else if (f == 1) resp = u.min >> 16;
			else if (f == 2) resp = u.max & 0xffffu;
			else if (f == 3) resp = u.max >> 16;
			else if (f == 4) resp = 512;
			else if (f == 5) resp = u.state;
			else if (f == 6) resp = flags;
			else if (f == 7) resp = u.epoch;
		} else if (op == FesCoreOpcodeMediaBegin && idx < 32) {
			auto& u = units[idx / 4];
			const std::uint32_t w = idx % 4;
			const std::uint16_t arg = static_cast<std::uint16_t>(word & 0xffffu);
			if (!u.present) { err = true; resp = FesCoreErrorInvalidIndex; }
			else if (u.rom_load && !exec_held) { err = true; resp = FesCoreErrorInvalidState; }
			else if (w == 0) { u.total = arg; }
			else if (w == 1) { u.total |= std::uint32_t(arg) << 16; }
			else if (w == 3) { u.active = true; u.received = 0; u.state = FesCoreMediaStateLoading; }
		} else if (op == FesCoreOpcodeMediaChunk && idx < 32) {
			auto& u = units[idx / 4];
			if (!u.present) { err = true; resp = FesCoreErrorInvalidIndex; }
			else if (u.rom_load && !exec_held) { err = true; resp = FesCoreErrorInvalidState; }
		} else if (op == FesCoreOpcodeMediaData) {
			int k = -1;
			for (int i = 0; i < 8; ++i) if (units[i].active) { k = i; break; }
			if (k < 0) { err = true; resp = FesCoreErrorInvalidState; }
			else if (units[k].rom_load && !exec_held) { err = true; resp = FesCoreErrorInvalidState; }
			else units[k].received = std::min(units[k].total, units[k].received + 2u);
		} else if (op == FesCoreOpcodeMediaCommit && idx < 8) {
			auto& u = units[idx];
			if (!u.present) { err = true; resp = FesCoreErrorInvalidIndex; }
			else if (u.rom_load && !exec_held) { err = true; resp = FesCoreErrorInvalidState; }
			else if (!u.active || u.received != u.total) { err = true; resp = FesCoreErrorInvalidState; }
			else { u.active = false; u.state = FesCoreMediaStateReady; ++u.epoch; }
		} else if (op == FesCoreOpcodeMediaEject && idx < 8) {
			auto& u = units[idx];
			if (!u.present) { err = true; resp = FesCoreErrorInvalidIndex; }
			else if (u.rom_load && !exec_held) { err = true; resp = FesCoreErrorInvalidState; }
			else { u.active = false; u.state = FesCoreMediaStateEmpty; ++u.epoch; }
		} else if (op == FesCoreOpcodeWallClock && idx < FesCoreWallClockWordCount) {
			last_wall_clock_op = op;
			++wall_clock_writes;
		} else {
			err = true;
			resp = FesCoreErrorInvalidOpcode;
		}
		gpi = FesCoreSignature | (toggle ? FesCoreAckMask : 0u) | (err ? FesCoreErrorMask : 0u) | resp;
		return {};
	}
};

void TestFesCoreV2IdentifyAndCartridgePlusDisk()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	FakeCoreV2Mmio mmio;
	mmio.caps = FesCoreCapabilityVideoScanout | FesCoreCapabilityInputGamepad |
		FesCoreCapabilityStorageRomLoad | FesCoreCapabilityStorageRemovable |
		FesCoreCapabilityRtcWallClock;
	mmio.units[0] = {true, true, false, false, FesCoreMediaStateEmpty, 0, 4, 64};
	mmio.units[1] = {true, false, true, true, FesCoreMediaStateEmpty, 0, 4, 64};
	TickClock clock;
	FesGp gp(mmio, clock);
	FesGpCoreDriver driver(gp);
	CoreDescriptor desc;
	desc.format = 6;
	desc.core.id = "fes.pilot";
	desc.build.id = mmio.build_id;
	desc.abi = {FesCoreABIID, FesCoreABIMajor, FesCoreABIMinor};
	desc.interfaces = {
		{FesCoreInterfaceVideoScanoutID, 1, 0, true},
		{FesCoreInterfaceInputGamepadID, 1, 0, true},
		{FesCoreInterfaceStorageRomLoadID, 1, 0, true},
		{FesCoreInterfaceStorageRemovableID, 1, 0, true},
		{FesCoreInterfaceRtcWallClockID, 1, 0, true},
	};
	desc.has_media = true;
	mister::CoreMediaSlot c, d;
	c.id = "cart"; c.kind = "cartridge"; c.transport = "rom-load"; c.target_index = 0; c.required = true;
	d.id = "disk"; d.kind = "disk"; d.transport = "removable"; d.target_index = 1; d.hot_swap = true; d.writable = true;
	desc.media.slots = {c, d};
	CoreDriverContext ctx;
	ctx.descriptor = &desc;
	ctx.expected_core = desc.core.id;
	driver.BeginSession();
	CoreDriverResult res = driver.Identify(ctx, 1000);
	assert(res.error.ok());
	assert(driver.fes_core());
	assert(driver.observed_capabilities64() == mmio.caps);
	assert(driver.media_units().size() == 2);
	assert(driver.media_units()[0].unit == 0 && driver.media_units()[0].interface.id == FesCoreInterfaceStorageRomLoadID);
	assert(driver.media_units()[1].unit == 1 && driver.media_units()[1].interface.id == FesCoreInterfaceStorageRemovableID && driver.media_units()[1].saveable);
	// Wall clock uses FesCoreOpcodeWallClock (0x3c), never fes.computer 0x1c.
	std::tm when{};
	when.tm_year = 2026 - 1900; when.tm_mon = 11; when.tm_mday = 24;
	when.tm_hour = 12; when.tm_min = 30; when.tm_sec = 0; when.tm_wday = 4;
	assert(driver.SetWallClock(when, 1000).ok());
	assert(mmio.wall_clock_writes == FesCoreWallClockWordCount && mmio.last_wall_clock_op == FesCoreOpcodeWallClock);
	// Legacy SetButtons (opcode 3) must be rejected because opcode 3 is VideoInfo.
	assert(driver.SetButtons(ctx, 1, 1000).error.code == mister::ErrorCode::unsupported_interface);
	// Upload unit-0 cartridge while held, release execution, reject live unit-0 swap/eject, hot-swap unit-1.
	mister::native::ComputerMediaSnapshot cart;
	assert(cart.PrepareBytes(std::vector<unsigned char>(16, 0x41), clock, 2000).ok());
	assert(driver.InsertMedia(0, cart, clock, 2000, 1000).ok());
	assert(mmio.units[0].state == FesCoreMediaStateReady && mmio.units[0].epoch == 1);
	assert(driver.Start(ctx, 2000).error.ok());
	assert(!mmio.exec_held);
	const mister::Error live_insert = driver.InsertMedia(0, cart, clock, 2000, 1000);
	assert(!live_insert.ok() && mmio.units[0].state == FesCoreMediaStateReady);
	const mister::Error live_eject = driver.EjectMedia(0, 2000);
	assert(live_eject.code == mister::ErrorCode::busy && mmio.units[0].state == FesCoreMediaStateReady);
	mister::native::ComputerMediaSnapshot disk;
	assert(disk.PrepareBytes(std::vector<unsigned char>(24, 0x42), clock, 2000).ok());
	assert(driver.InsertMedia(1, disk, clock, 2000, 1000).ok());
	assert(mmio.units[1].state == FesCoreMediaStateReady && mmio.units[1].epoch == 1);
	assert(driver.EjectMedia(1, 2000).ok());
	assert(mmio.units[1].state == FesCoreMediaStateEmpty && mmio.units[1].epoch == 2);
	// Capability mismatch rejected.
	mmio.caps |= FesCoreCapabilityInputPointer;
	driver.BeginSession();
	assert(!driver.Identify(ctx, 1000).error.ok());
}

struct FakeFesCorePrimitivesMmio final : mister::native::Mmio {
	std::uint64_t caps = 0;
	std::string build_id = "0123456789abcdef0011223344556677";
	bool toggle = false;
	std::uint32_t gpi = mister::native::generated::FesCoreSignature;
	bool exec_held = true;
	std::uint16_t kbd_mode = 3;
	std::uint16_t analog[16]{};
	std::uint16_t keypad[4]{};
	std::uint16_t kbd_rows[9]{};
	std::uint32_t kbd_events = 0;
	std::uint8_t last_kbd_usage = 0;
	std::uint16_t last_kbd_press = 0;
	std::uint16_t ptr_rel_count = 0;
	std::uint8_t last_ptr_rel_idx = 0;
	std::uint16_t ptr_abs_x[2]{};
	std::uint16_t ptr_abs_y[2]{};
	std::uint8_t last_ptr_abs_btn = 0;
	std::uint32_t ptr_abs_commits = 0;
	std::vector<unsigned char> snap_bytes;
	std::uint16_t snap_flags = 0x0003;  // ready | dirty
	std::uint16_t snap_epoch = 7;
	std::uint32_t snap_offset = 0, snap_len = 0;
	std::uint16_t snap_saved = 0, snap_resumed = 0;
	std::uint16_t block_state = 1;  // empty
	std::uint16_t block_commit_words[8]{};
	std::uint16_t block_dirty_word0 = 0x0005;  // chunks 0 and 2
	std::uint16_t block_control_last = 0;
	std::vector<std::uint16_t> persist_words = {0x1111, 0x2222, 0x3333};
	std::uint16_t persist_tag = 0x5432;
	std::uint16_t overlay_quiesced = 1;
	std::uint16_t wall_clock[4]{};

	mister::Error Read32(std::uint32_t, std::uint32_t* value) override { *value = gpi; return {}; }
	mister::Error Write32(std::uint32_t, std::uint32_t word) override {
		using namespace mister::native::generated;
		const bool next = (word & FesCoreRequestMask) != 0;
		if (next == toggle) return {};
		toggle = next;
		const std::uint32_t op = (word >> 24) & 0x7fu;
		const std::uint32_t idx = (word >> 16) & 0xffu;
		const std::uint16_t arg = static_cast<std::uint16_t>(word & 0xffffu);
		std::uint16_t resp = 0;
		bool err = false;
		if (op == FesCoreOpcodeIdentity) {
			if (idx == 0) resp = FesCoreIdentityMagic0;
			else if (idx == 1) resp = FesCoreIdentityMagic1;
			else if (idx == 2) resp = FesCoreTransportMajor;
			else if (idx == 3) resp = FesCoreTransportMinor;
			else if (idx == 4) resp = FesCoreAbiTag;
			else if (idx == 5) resp = FesCoreAbiMajor;
			else if (idx == 6) resp = FesCoreAbiMinor;
			else if (idx == 7) resp = 4;
			else if (idx >= 8 && idx < 16) {
				const std::size_t off = (idx - 8) * 4;
				const auto hex = [&](char c) -> std::uint16_t { return c <= '9' ? c - '0' : c - 'a' + 10; };
				resp = static_cast<std::uint16_t>(((hex(build_id[off]) << 4) | hex(build_id[off + 1])) |
					(((hex(build_id[off + 2]) << 4) | hex(build_id[off + 3])) << 8));
			} else if (idx >= 16 && idx < 20) {
				resp = static_cast<std::uint16_t>((caps >> ((idx - 16) * 16)) & 0xffffu);
			} else { err = true; resp = FesCoreErrorInvalidIndex; }
		} else if (op == FesCoreOpcodeExecution && idx == 0) {
			exec_held = (arg == 0);
		} else if (op == FesCoreOpcodeVideoInfo && idx < 8) {
			const std::uint16_t v[8] = {640, 480, 4, 3, 0, 60000, 0, 1};
			resp = v[idx];
		} else if (op == FesCoreOpcodeGamepadButtons && idx < 4) {
			resp = 0;
		} else if (op == FesCoreOpcodeGamepadAnalog && idx < 16) {
			analog[idx] = arg;
		} else if (op == FesCoreOpcodeKeypadState && idx < 4) {
			keypad[idx] = arg;
		} else if (op == FesCoreOpcodeKeyboardHid && idx < 9) {
			kbd_rows[idx] = arg;
		} else if (op == FesCoreOpcodeKeyboardEvent) {
			++kbd_events;
			last_kbd_usage = static_cast<std::uint8_t>(idx);
			last_kbd_press = arg;
			resp = FesCoreKeyboardStatusAcceptedMask;
		} else if (op == FesCoreOpcodeKeyboardStatus) {
			if (idx == FesCoreKeyboardStatusModeIndex) resp = kbd_mode;
			else if (idx == FesCoreKeyboardStatusQueueIndex) resp = 0;
			else { err = true; resp = FesCoreErrorInvalidIndex; }
		} else if (op == FesCoreOpcodePointerRelative) {
			++ptr_rel_count;
			last_ptr_rel_idx = static_cast<std::uint8_t>(idx);
		} else if (op == FesCoreOpcodePointerAbsolute && idx < 8) {
			const std::uint32_t port = idx / 4u, field = idx % 4u;
			if (field == 0) ptr_abs_x[port] = arg;
			else if (field == 1) ptr_abs_y[port] = arg;
			else if (field == 2) { last_ptr_abs_btn = static_cast<std::uint8_t>(arg); ++ptr_abs_commits; }
			else { err = true; resp = FesCoreErrorInvalidIndex; }
		} else if (op == FesCoreOpcodeOverlayControl && idx == 0 && arg == FesCoreOverlayControlQuiesce) {
			overlay_quiesced = 1;
		} else if (op == FesCoreOpcodeOverlayInfo && idx == FesCoreOverlayInfoStateIndex) {
			resp = overlay_quiesced ? FesCoreOverlayStateQuiesced : FesCoreOverlayStateEnabled;
		} else if (op == FesCoreOpcodeMediaInfo && idx < 64) {
			const std::uint32_t unit = idx / 8u, f = idx % 8u;
			if (unit == 1) {
				const std::uint16_t vals[8] = {4, 0, 1024, 0, 512, FesCoreMediaStateEmpty,
					static_cast<std::uint16_t>(FesCoreMediaFlagHotSwapMask | FesCoreMediaFlagWritableMask), snap_epoch};
				resp = vals[f];
			} else resp = 0;
		} else if (op == FesCoreOpcodeMediaSnapshotControl && idx == 1) {
			if (arg == FesCoreMediaSnapshotFreeze) snap_flags |= FesComputerMediaSnapshotFrozenMask;
			else if (arg == FesCoreMediaSnapshotResume) { snap_flags &= ~FesComputerMediaSnapshotFrozenMask; ++snap_resumed; }
			else if (arg == FesCoreMediaSnapshotSaved) { snap_flags &= ~FesComputerMediaSnapshotDirtyMask; ++snap_saved; }
		} else if (op == FesCoreOpcodeMediaSnapshotInfo && idx < 16 && idx / 8u == 1) {
			const std::uint32_t sz = static_cast<std::uint32_t>(snap_bytes.size());
			const std::uint16_t vals[8] = {snap_flags, 0x0001, 1, 0, static_cast<std::uint16_t>(sz),
				static_cast<std::uint16_t>(sz >> 16), FesCoreMediaChunkMaxBytes, snap_epoch};
			resp = vals[idx % 8u];
		} else if (op == FesCoreOpcodeMediaSnapshotChunk && idx < 8 && idx / 4u == 1) {
			const std::uint32_t w = idx % 4u;
			if (w == 0) snap_offset = arg;
			else if (w == 1) snap_offset |= std::uint32_t(arg) << 16;
			else if (w == 2) snap_len = arg;
		} else if (op == FesCoreOpcodeMediaSnapshotData) {
			const std::uint32_t off = snap_offset + idx * 2u;
			const std::uint32_t rem = snap_len > idx * 2u ? snap_len - idx * 2u : 0;
			if (rem == 1) resp = snap_bytes[off];
			else resp = static_cast<std::uint16_t>(snap_bytes[off] | (snap_bytes[off + 1] << 8));
		} else if (op == FesCoreOpcodeBlockInfo && idx < 64 && idx / 8u == 0) {
			const std::uint16_t vals[8] = {2048, 0, 0, 1, 128, block_state, 0, 1};
			resp = vals[idx % 8u];
		} else if (op == FesCoreOpcodeBlockCommit && idx < 8) {
			block_commit_words[idx] = arg;
		} else if (op == FesCoreOpcodeBlockControl && idx == 0) {
			block_control_last = arg;
			if (arg == FesCoreBlockControlCommit) block_state = FesCoreMediaStateReady;
		} else if (op == FesCoreOpcodeBlockDirty && idx < FesCoreBlockDirtyWordCount) {
			resp = idx == 0 ? block_dirty_word0 : 0;
		} else if (op == FesCoreOpcodePersistInfo && idx < 4) {
			const std::uint16_t vals[4] = {static_cast<std::uint16_t>(persist_words.size()), persist_tag, 1, 0};
			resp = vals[idx];
		} else if (op == FesCoreOpcodePersistControl && idx == 0) {
			resp = 0;
		} else if (op == FesCoreOpcodePersistRead && idx < persist_words.size()) {
			resp = persist_words[idx];
		} else if (op == FesCoreOpcodePersistWrite && idx < persist_words.size()) {
			persist_words[idx] = arg;
		} else if (op == FesCoreOpcodeWallClock && idx < FesCoreWallClockWordCount) {
			wall_clock[idx] = arg;
		} else {
			err = true;
			resp = FesCoreErrorInvalidOpcode;
		}
		gpi = FesCoreSignature | (toggle ? FesCoreAckMask : 0u) | (err ? FesCoreErrorMask : 0u) | resp;
		return {};
	}
};

void TestFesCorePrimitives()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	FakeFesCorePrimitivesMmio mmio;
	mmio.caps = FesCoreCapabilityVideoScanout | FesCoreCapabilityVideoOverlay |
		FesCoreCapabilityVideoBlitter | FesCoreCapabilityMemoryHpsDdr |
		FesCoreCapabilityAudioPcmS16Stereo48k | FesCoreCapabilityAudioHostPcm |
		FesCoreCapabilityInputGamepad | FesCoreCapabilityInputKeypad |
		FesCoreCapabilityInputKeyboard | FesCoreCapabilityInputPointer |
		FesCoreCapabilityStorageRemovable | FesCoreCapabilityStorageBlock |
		FesCoreCapabilityPersistState | FesCoreCapabilityRtcWallClock;
	mmio.snap_bytes.resize(515);
	for (std::size_t i = 0; i < mmio.snap_bytes.size(); ++i)
		mmio.snap_bytes[i] = static_cast<unsigned char>((i * 7u + 3u) & 0xffu);
	TickClock clock;
	FesGp gp(mmio, clock);
	FesGpCoreDriver driver(gp);
	CoreDescriptor desc;
	desc.format = 6;
	desc.core.id = "fes.primitives";
	desc.build.id = mmio.build_id;
	desc.abi = {FesCoreABIID, FesCoreABIMajor, FesCoreABIMinor};
	desc.interfaces = {
		{FesCoreInterfaceVideoScanoutID, 1, 0, true},
		{FesCoreInterfaceVideoOverlayID, 1, 0, true},
		{FesCoreInterfaceVideoBlitterID, 1, 0, true},
		{FesCoreInterfaceMemoryHpsDdrID, 1, 0, true},
		{FesCoreInterfaceAudioPcmS16Stereo48kID, 1, 0, true},
		{FesCoreInterfaceAudioHostPcmID, 1, 0, true},
		{FesCoreInterfaceInputGamepadID, 1, 0, true},
		{FesCoreInterfaceInputKeypadID, 1, 0, true},
		{FesCoreInterfaceInputKeyboardID, 1, 0, true},
		{FesCoreInterfaceInputPointerID, 1, 0, true},
		{FesCoreInterfaceStorageRemovableID, 1, 0, true},
		{FesCoreInterfaceStorageBlockID, 1, 0, true},
		{FesCoreInterfacePersistStateID, 1, 0, true},
		{FesCoreInterfaceRtcWallClockID, 1, 0, true},
	};
	desc.has_media = true;
	mister::CoreMediaSlot blk, rem;
	blk.id = "hdd"; blk.kind = "disk"; blk.transport = "block"; blk.target_index = 0;
	rem.id = "fdd"; rem.kind = "disk"; rem.transport = "removable"; rem.target_index = 1; rem.hot_swap = true; rem.writable = true;
	desc.media.slots = {blk, rem};
	CoreDriverContext ctx;
	ctx.descriptor = &desc;
	ctx.expected_core = desc.core.id;

	// Mode 3 advertises both -> prefers HID rows.
	mmio.kbd_mode = 3;
	driver.BeginSession();
	assert(driver.Identify(ctx, 2000).error.ok());
	assert(driver.OverlayCapable() && driver.BlitterCapable() && driver.HostAudioCapable());
	assert(driver.BlockCapable() && driver.PersistCapable() && driver.KeyboardMode() == 3);
	assert(driver.persist_layout().word_count == 3 && driver.persist_layout().tag == 0x5432);
	mister::KeyboardHidRows rows{};
	rows[0] = 0x0010u;  // usage 4 ('a')
	assert(driver.SetKeyboardHid(rows, 2000).ok());
	assert(mmio.kbd_rows[0] == 0x0010u && mmio.kbd_events == 0);

	// Gamepad analog + keypad + pointer relative (port 1) + pointer absolute (port 1).
	assert(driver.SetGamepadAnalog(2, 3, -1234, 2000).ok());
	assert(mmio.analog[11] == static_cast<std::uint16_t>(-1234));
	assert(driver.SetController(1, 0x0010u, 0x0a55u, 2000).ok());
	assert(mmio.keypad[1] == 0x0a55u);
	assert(driver.SendPointerRelative(1, 200, -10, 0x03u, 2000).ok());
	assert(mmio.ptr_rel_count == 2 && mmio.last_ptr_rel_idx == ((1u << FesCorePointerPortShift) | 0x03u));
	assert(driver.SendPointerAbsolute(1, 1024, 512, 0x05u, 2000).ok());
	assert(mmio.ptr_abs_x[1] == 1024 && mmio.ptr_abs_y[1] == 512 && mmio.last_ptr_abs_btn == 5 && mmio.ptr_abs_commits == 1);

	// Writable removable media snapshot (odd length 515 bytes).
	assert(driver.MediaWriteCapable(1));
	assert(!driver.MediaWriteCapable(0));
	std::vector<unsigned char> captured;
	assert(driver.CaptureMedia(1, clock, 100000, &captured).ok());
	assert(captured == mmio.snap_bytes);
	assert(driver.MarkMediaSaved(1, 100000).ok() && mmio.snap_saved == 1);
	assert(driver.ResumeMedia(1, 100000).ok() && mmio.snap_resumed == 1);

	// Block storage: commit, control, dirty bitmap.
	assert(driver.CommitBlock(0, 4096, 16, 16, 16, 0x12345678u, 0, 100000).ok());
	assert(mmio.block_state == FesCoreMediaStateReady && mmio.block_control_last == FesCoreBlockControlCommit);
	std::vector<std::uint32_t> dirty;
	assert(driver.ReadBlockDirty(0, 100000, &dirty).ok());
	assert(dirty.size() == 2 && dirty[0] == 0 && dirty[1] == 2);

	// Persist state: restore while held, release, capture, resume.
	assert(driver.RestoreData(ctx, {0xaaaa, 0xbbbb, 0xcccc}, 100000).ok());
	assert(mmio.persist_words[0] == 0xaaaa && mmio.persist_words[2] == 0xcccc);
	assert(driver.Start(ctx, 100000).error.ok());
	std::vector<std::uint16_t> snap_words;
	assert(driver.CaptureData(ctx, 100000, &snap_words).ok());
	assert(snap_words.size() == 3 && snap_words[1] == 0xbbbb);
	assert(driver.ResumeData(ctx, 100000).ok());

	// Mode 2 (event-queue only): uses FesCoreOpcodeKeyboardEvent + ServiceKeyboard.
	mmio.kbd_mode = 2;
	mmio.block_state = FesCoreMediaStateEmpty;
	driver.BeginSession();
	assert(driver.Identify(ctx, 100000).error.ok());
	assert(driver.Start(ctx, 100000).error.ok());
	assert(driver.SetKeyboardHid(rows, 100000).ok());
	bool pending = true;
	assert(driver.ServiceKeyboard(100000, &pending).ok());
	assert(!pending && mmio.kbd_events == 1 && mmio.last_kbd_usage == 4 && mmio.last_kbd_press == 1);

	// Quiesce with overlay issues OverlayControl(Quiesce) and holds execution.
	assert(driver.Quiesce(ctx, 100000).error.ok());
	assert(mmio.exec_held && mmio.overlay_quiesced == 1);
}

int main()
{
    TestRetainedZx81SaveGuardDoesNotRequireEmptyMedia();
	TestFirmwareUploadPrecedesReleaseOnDe25Machines();
	TestFirmwareUploadRefusals();
	TestRetainedStandardMachineGuards();
	TestStandardZx81DriverThroughAtomicDe25Transport();
	TestAtomicDe25TransportFailsClosed();
 TestStandardDe25ReadinessChecksHealthWithoutCommands();
 TestMediaSnapshotFrozenCaptureAndRecovery();
	TestC64MediaLimitsAndPulses();
 TestPcxtMediaSnapshot();
 TestMouseRelativeSplittingAndUncertainDelivery();
 TestAtariStFloppyDiscoveryAndLiveInsert();
	TestPcxtFloppyDiscoveryAndLiveInsert();
 TestAtariStGeometryOptInTransferAndCapture();
 TestSimpleComputerDisplayRequiresExactLiveCapability();
	TestControllerPortsValidateAndNeutralize();
	TestControllerPartialDeliveryNeverRetries();
	TestApplicationReplaysSharedWireFixturesThroughDriver();
	TestApplicationStartsWithoutKeyboardAndGatesUndeclaredInterfaces();
	TestApplicationAudioRequiresExactLiveCapability();
	TestSimpleComputerAudioRequiresExactLiveCapability();
	TestApplicationHpsDdrRequiresExactLiveCapability();
	TestApplicationMenuRequiresExactLiveCapability();
	TestMenuQuiesceDrainsBeforeExecutionHold();
	TestApplicationSessionPlaneQuiesceToleratesAFault();
	TestSharedStreamWireFixtures();
	TestStreamIdentityRequiresObservedCapacityAndDeclaration();
	TestStreamTransferBoundariesAndCRC();
	TestStreamStartKeepsResetAndLegacyStillReleases();
	TestStreamFailureAbortAndAmbiguousSession();
	TestPersistenceTransfersAndPoisonedSnapshot();
	TestSharedPersistenceWireFixtures();
	TestPersistenceIdentityInfoAndPartialRestoreRejection();
	TestReplaysSharedGoldenExchangeSequence();
	TestExchangeRejectsMalformedAndUnstableResponsesWithoutRetry();
	TestAcknowledgedResponseSettlesWithoutCommandReplay();
	TestResponseSettlingRemainsFailClosed();
	TestExchangeAndIdentityUseExactDeadlineBoundaries();
	TestIdentifyReadsAllWordsThenRejectsEveryIdentityOrBuildMismatch();
	TestIdentifyAcceptsSimpleComputerTagAndCapabilities();
	TestComputerKeyboardMatrixAndMediaBlob();
	TestMidSessionMediaLeavesExecutionReleasedAndRejectsBusy();
	TestClearMediaDistinguishesBusyFromUnavailable();
	TestCoreDriverExposesOnlyVerifiedFesGpSessionsForCleanup();
	TestCoreDriverRoutesGeneratedControlsAndChecksResponses();
	TestComputerReplaysSharedWireFixturesThroughDriver();
	TestComputerKeyboardOrderedSnapshots();
	TestComputer11ReplaysSharedFixtureThroughEndpoint();
	TestPc386IdentityPersistenceAndWallClock();
	TestPcxtMachineIdentityAndPersistence();
	TestMachineModelIdentityAndPersistence();
	TestPc386AtaDiskCommitPollAndDirtyMap();
	TestComputerIdentityCapabilitiesAndDiscovery();
	TestZx81SaveStaysDirtyUntilAcknowledged();
	TestComputerInputValidationAndPartialRows();
	TestComputerMediaFailuresEjectOnceAndStayReleased();
	TestComputerEjectSeparatesBusyRejectionFromPostEjectReadFailure();
	TestFesCoreV2IdentifyAndCartridgePlusDisk();
	TestFesCorePrimitives();
	puts("fes_gp_test: all groups passed");
	return 0;
}
