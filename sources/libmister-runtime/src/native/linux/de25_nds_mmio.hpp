// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/generated/fes_de25_nds_loader.hpp"
#include "native/linux/mmio.hpp"

namespace mister { namespace native {

constexpr std::uint32_t De25NdsLoaderCpuBase =
	0x20000000u + generated::FesDe25NdsLoaderPeripheralOffset;

// The DS port is addressed relative to the peripheral subsystem.
class De25NdsMmio final : public Mmio {
public:
	explicit De25NdsMmio(Mmio& physical) : physical_(physical) {}

	Error Read32(std::uint32_t offset, std::uint32_t* value) override
	{
		if (!value || (offset & 3u) || offset >= generated::FesDe25NdsLoaderSpan)
			return {ErrorCode::io_failed, "outside DE25 DS loader bridge", "transport"};
		return physical_.Read32(De25NdsLoaderCpuBase + offset, value);
	}

	Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		if ((offset & 3u) || offset >= generated::FesDe25NdsLoaderSpan)
			return {ErrorCode::io_failed, "outside DE25 DS loader bridge", "transport"};
		return physical_.Write32(De25NdsLoaderCpuBase + offset, value);
	}

private:
	Mmio& physical_;
};

} } // namespace mister::native
