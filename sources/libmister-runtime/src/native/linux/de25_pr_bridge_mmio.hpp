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
//   0x08 RO bridge status ({window_idle, grant_valid, !pr_frozen_q}); W1S bit 0 clears MENU audio FIFO
//   0x0c RW MENU audio FIFO CSR (read magic 0x4d41 + status/level) / packed {L, R} PCM push
//   0x10..0x1C RO 128-bit control_build_id
//   0x28 RW audio capture FIFO CSR (read magic 0x4143 + overflow/full/empty/level); W1S bit 0 clears FIFO
//   0x2c RO audio capture FIFO pop ({L[15:0], R[15:0]}; 0 when empty)
class De25PrBridgeMmio final : public Mmio {
public:
	explicit De25PrBridgeMmio(Mmio& physical) : physical_(physical) {}

	Error Read32(std::uint32_t offset, std::uint32_t* value) override
	{
		const bool allowed = (offset & 3u) == 0u &&
			(offset <= 0x1cu || offset == 0x28u || offset == 0x2cu);
		if (!value || !allowed)
			return {ErrorCode::io_failed, "outside DE25 PR bridge read registers", "transport"};
		__sync_synchronize();
		Error error = physical_.Read32(De25ComputerCpuBase + offset, value);
		__sync_synchronize();
		return error;
	}

	Error Write32(std::uint32_t offset, std::uint32_t value) override
	{
		const bool allowed = offset == 0x00u ||
			(offset == 0x08u && value == 0x01u) ||
			offset == 0x0cu ||
			(offset == 0x28u && value == 0x01u);
		if (!allowed)
			return {ErrorCode::io_failed, "outside DE25 PR bridge write registers", "transport"};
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
