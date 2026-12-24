// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "native/generated/de10_nano.hpp"
#include "native/hardware.hpp"
#include "native/linux/mmio.hpp"

#include <cstdint>
#include <vector>

namespace mister {
namespace native {

constexpr std::uint8_t kFileIoTarget = 0;
constexpr std::uint8_t kUserIoTarget = 1;
// The menu target (osd.v); only the DE25 MiSTer shell takes it, from 1.12.
constexpr std::uint8_t kOsdTarget = 2;
using generated::kSpiGpoAddress;
using generated::kSpiGpiAddress;
using generated::kSpiCoreIdStrobeMask;
using generated::kSpiStrobeMask;
using generated::kSpiFileSelectMask;
using generated::kSpiUserSelectMask;

class Spi {
public:
	virtual ~Spi() {}
	// Toggle the FPGA core-ID strobe and sample GPI after programming. Main
	// performs this edge before its first user-I/O transaction.
	virtual Error SynchronizeCore(std::uint64_t absolute_deadline_ms) = 0;
	virtual Error Exchange(std::uint8_t target,
		const std::vector<std::uint16_t>& request,
		std::vector<std::uint16_t>* response,
		std::uint64_t absolute_deadline_ms) = 0;
	// WRITE-only file data can use the consecutive-ack fast path.
	virtual Error WriteFileBurst(const std::vector<std::uint16_t>& request,
		std::uint64_t deadline)
	{
		return Exchange(kFileIoTarget, request, nullptr, deadline);
	}
	// One UIO_SECTOR_RD to a core whose sector buffer takes a word on every
	// strobe: an SD slot has no wait of its own to hold them back.
	virtual Error WriteSectorBurst(const std::vector<std::uint16_t>& request,
		std::uint64_t deadline)
	{
		return Exchange(kUserIoTarget, request, nullptr, deadline);
	}
	// Some stock cores stretch the received file strobe inside their
	// own clock domain and need time to see it fall between words.
	virtual Error WriteFilePaced(const std::vector<std::uint16_t>& request,
		std::uint64_t deadline)
	{
		return Exchange(kFileIoTarget, request, nullptr, deadline);
	}
};

class LinuxSpi final : public Spi {
public:
	LinuxSpi(Mmio&, Clock&);
	Error SynchronizeCore(std::uint64_t) override;
	Error Exchange(std::uint8_t, const std::vector<std::uint16_t>&,
		std::vector<std::uint16_t>*, std::uint64_t) override;
	Error WriteFileBurst(const std::vector<std::uint16_t>&, std::uint64_t) override;

Error WriteFilePaced(const std::vector<std::uint16_t>&, std::uint64_t) override;

private:
	Error ExchangeWords(std::uint8_t, const std::vector<std::uint16_t>&,
		std::vector<std::uint16_t>*, std::uint64_t, bool burst, bool paced = false);
	Mmio& mmio_;
	Clock& clock_;
};

} // namespace native
} // namespace mister
