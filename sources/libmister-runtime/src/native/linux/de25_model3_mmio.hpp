// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/generated/fes_de25_model3_loader.hpp"
#include "native/linux/mmio.hpp"

namespace mister { namespace native {

constexpr std::uint32_t De25Model3LoaderCpuBase =
	0x20000000u + generated::FesDe25Model3LoaderPeripheralOffset;

// Resource-relative wrapper around the 64-byte m3_hps_loader_bridge window at
// pb_cpu_0 offset 0x10440 (HPS physical 0x2001_0440).
class De25Model3Mmio final : public Mmio {
public:
	explicit De25Model3Mmio(Mmio& physical) : physical_(physical) {}

	Error Read32(std::uint32_t offset, std::uint32_t* value) override
	{
		if (!value || (offset & 3u) || offset >= generated::FesDe25Model3LoaderSpan)
			return {ErrorCode::io_failed, "outside DE25 Model 3 loader bridge", "transport"};
		return physical_.Read32(De25Model3LoaderCpuBase + offset, value);
	}

	Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		if ((offset & 3u) || offset >= generated::FesDe25Model3LoaderSpan)
			return {ErrorCode::io_failed, "outside DE25 Model 3 loader bridge", "transport"};
		return physical_.Write32(De25Model3LoaderCpuBase + offset, value);
	}

private:
	Mmio& physical_;
};

} } // namespace mister::native
