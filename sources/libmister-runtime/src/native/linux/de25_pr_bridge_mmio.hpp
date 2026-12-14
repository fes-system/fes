// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/linux/de25_computer_mmio.hpp"
#include "native/linux/mmio.hpp"

#include <cstdint>

namespace mister {
namespace native {

// Allowlisted resource-relative MMIO adapter for the persistent HDMI+PR
// bridge's computer Avalon-MM slave (`fes_pr_bridge_computer` at `0x10300`):
//   0x00 RW reg_gpo
//   0x04 RO reg_gpi_latched
//   0x08 RO bridge status ({window_idle, grant_valid, !pr_frozen_q})
//   0x10..0x1C RO 128-bit control_build_id
class De25PrBridgeMmio final : public Mmio {
public:
	explicit De25PrBridgeMmio(Mmio& physical) : physical_(physical) {}

	Error Read32(std::uint32_t offset, std::uint32_t* value) override
	{
		if (!value || (offset & 3u) || offset == 0x0cu || offset > 0x1cu)
			return {ErrorCode::io_failed, "outside DE25 PR bridge read registers", "transport"};
		__sync_synchronize();
		Error error = physical_.Read32(De25ComputerCpuBase + offset, value);
		__sync_synchronize();
		return error;
	}

	Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		if (offset != 0x00u)
			return {ErrorCode::io_failed, "outside DE25 PR bridge command register", "transport"};
		__sync_synchronize();
		Error error = physical_.Write32(De25ComputerCpuBase + offset, value);
		__sync_synchronize();
		return error;
	}

private:
	Mmio& physical_;
};

} // namespace native
} // namespace mister
