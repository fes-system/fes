// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/linux/spi.hpp"

#include <chrono>

namespace mister {
namespace native {
namespace {

Error Deadline()
{
	return {ErrorCode::io_failed, "deadline exceeded"};
}

} // namespace

LinuxSpi::LinuxSpi(Mmio& mmio, Clock& clock) : mmio_(mmio), clock_(clock) {}

Error LinuxSpi::SynchronizeCore(std::uint64_t deadline)
{
	if (clock_.NowMs() >= deadline) return Deadline();
	std::uint32_t original = 0;
	Error error = mmio_.Read32(kSpiGpoAddress, &original);
	if (!error.ok()) return error;
	if (clock_.NowMs() >= deadline) return Deadline();
	const std::uint32_t strobe_low = original & ~kSpiCoreIdStrobeMask;
	error = mmio_.Write32(kSpiGpoAddress, strobe_low);
	if (!error.ok()) return error;
	if (clock_.NowMs() >= deadline) return Deadline();
	std::uint32_t magic = 0;
	error = mmio_.Read32(kSpiGpiAddress, &magic);
	if (!error.ok()) return error;
	if (clock_.NowMs() >= deadline) return Deadline();
	if (magic != 0x5ca623a4u)
		return {ErrorCode::core_mismatch, "expected MiSTer single-SDRAM core signature"};
	return mmio_.Write32(kSpiGpoAddress,
		strobe_low | kSpiCoreIdStrobeMask);
}

Error LinuxSpi::Exchange(std::uint8_t target,
	const std::vector<std::uint16_t>& request,
	std::vector<std::uint16_t>* output, std::uint64_t deadline)
{
	return ExchangeWords(target, request, output, deadline, false);
}

Error LinuxSpi::WriteFileBurst(const std::vector<std::uint16_t>& request, std::uint64_t deadline)
{
	return ExchangeWords(kFileIoTarget, request, nullptr, deadline, true);
}

Error LinuxSpi::WriteFilePaced(const std::vector<std::uint16_t>& request, std::uint64_t deadline)
{
	return ExchangeWords(kFileIoTarget, request, nullptr, deadline, false, true);
}

Error LinuxSpi::ExchangeWords(std::uint8_t target,
	const std::vector<std::uint16_t>& request, std::vector<std::uint16_t>* output,
	std::uint64_t deadline, bool burst, bool paced)
{
	if (request.empty()) return {ErrorCode::io_failed, "empty SPI request"};
	std::uint32_t select = 0;
	if (target == kFileIoTarget) select = kSpiFileSelectMask;
	else if (target == kUserIoTarget) select = kSpiUserSelectMask;
	else return {ErrorCode::unsupported_protocol, "unknown SPI target"};
	if (clock_.NowMs() >= deadline) return Deadline();
	std::uint32_t original = 0;
	Error error = mmio_.Read32(kSpiGpoAddress, &original);
	if (!error.ok()) return error;
	volatile std::uint32_t* gpo = nullptr;
	const volatile std::uint32_t* gpi = nullptr;
	if (burst) {
		error = mmio_.SpiRegisters(kSpiGpoAddress, kSpiGpiAddress, &gpo, &gpi);
		if (!error.ok()) return error;
	}
	auto write = [&](std::uint32_t value) -> Error {
		if (!gpo) return mmio_.Write32(kSpiGpoAddress, value);
		// Both strobes target the same Device register, and each edge
		// is followed by a read that observes its FPGA acknowledgement.
		*gpo = value;
		return {};
	};
	auto read = [&](std::uint32_t* value) -> Error {
		if (!gpi) return mmio_.Read32(kSpiGpiAddress, value);
		*value = *gpi;
		return {};
	};
	const std::uint32_t owned = kSpiStrobeMask | kSpiFileSelectMask |
		kSpiUserSelectMask;
	const std::uint32_t data_mask = 0x0000ffffu;
	const std::uint32_t selected = (original & ~(owned | data_mask)) | select;
	error = write(selected);
	if (!error.ok()) return error;
	std::vector<std::uint16_t> response;
	if (output) response.reserve(request.size());
	auto await_ack = [&](bool high, std::uint32_t* observed) -> Error {
		// In the burst path the first read often has the new ACK already.
		// Every retry still checks the clock, so a held ACK has its
		// original deadline.
		if (!burst && clock_.NowMs() >= deadline) return Deadline();
		for (;;) {
			Error result = read(observed);
			if (!result.ok() || bool(*observed & kSpiStrobeMask) == high) return result;
			if (clock_.NowMs() >= deadline) return Deadline();
		}
	};
	for (std::size_t index = 0; index < request.size(); ++index) {
		// Limit deadline-check amortization to 16 consecutive words.
		if ((!burst || (index & 15u) == 0) && clock_.NowMs() >= deadline) {
			error = Deadline();
			break;
		}
		const std::uint32_t low = selected | request[index];
		if (!gpo || index == 0) error = write(low);
		if (!error.ok()) break;
		error = write(low | kSpiStrobeMask);
		if (!error.ok()) break;
		std::uint32_t observed = 0;
		error = await_ack(true, &observed);
		if (!error.ok()) break;
		if (output) response.push_back(static_cast<std::uint16_t>(observed));
		// Stage the next word on the falling edge. This removes one
		// Device write per word while still observing both ACK edges.
		const auto following = gpo && index + 1 < request.size() ?
			selected | request[index + 1] : low;
		error = write(following);
		if (!error.ok()) break;
		error = await_ack(false, &observed);
		if (!error.ok()) break;
		if (paced) {
			const auto low_until = std::chrono::steady_clock::now() +
				std::chrono::nanoseconds(500);
			while (std::chrono::steady_clock::now() < low_until) {}
		}
	}
	if (burst && error.ok() && clock_.NowMs() >= deadline) error = Deadline();
	const Error deselect = write(original & ~owned);
	if (error.ok() && !deselect.ok()) error = deselect;
	if (!error.ok()) return error;
	if (output != nullptr) *output = std::move(response);
	return {};
}

} // namespace native
} // namespace mister
