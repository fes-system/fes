// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/menu_display.hpp"

#include <array>
#include <cstdint>
#include <string>

namespace mister {
namespace native {

class Clock;
class De25HpsWindow;
class FesGp;
class FpgaManager;
class LinuxDe25Menu;

// Thin scanout adapter interface implemented in production by LinuxDe25MenuShellScanout
// and in unit tests by a deterministic stub. Keep raw ioctl/mmap ownership out of
// De25HdmiPrShellSession.
class De25ShellScanout {
public:
	virtual ~De25ShellScanout() {}
	virtual Error Bind(const std::array<std::uint32_t, 4>& build_words,
		std::uint64_t deadline) = 0;
	virtual Error Activate(bool clear, bool blitter) = 0;
	virtual Error Configure(std::uint64_t deadline) = 0;
	virtual Error Enable(std::uint64_t deadline) = 0;
	virtual Error Submit(std::uint8_t slot, std::uint32_t sequence,
		std::uint64_t deadline) = 0;
	virtual Error PollScanout(std::uint64_t deadline, MenuDisplayInfo* info) = 0;
	virtual Error Revoke() = 0;
};

class LinuxDe25MenuShellScanout final : public De25ShellScanout {
public:
	explicit LinuxDe25MenuShellScanout(LinuxDe25Menu& menu) : menu_(menu) {}
	Error Bind(const std::array<std::uint32_t, 4>& build_words,
		std::uint64_t deadline) override;
	Error Activate(bool clear, bool blitter) override;
	Error Configure(std::uint64_t deadline) override;
	Error Enable(std::uint64_t deadline) override;
	Error Submit(std::uint8_t slot, std::uint32_t sequence,
		std::uint64_t deadline) override;
	Error PollScanout(std::uint64_t deadline, MenuDisplayInfo* info) override;
	Error Revoke() override;

private:
	LinuxDe25Menu& menu_;
};

struct De25HdmiPrShellSessionStatus {
	bool active = false;
	bool poisoned = false;
	bool scanout_active = false;
	bool window_open = false;
	bool core_running = false;
	std::uint32_t active_persona_id = 0;
	std::uint64_t hot_swap_count = 0;
	std::string control_build_id;
};

// Coordinates the two-tier persistent HDMI+PR shell lifecycle:
//   - Start(): loads shell + idle once and brings up persistent 720p scanout
//   - SwitchPersona(): quiesces running core, freezes slot & releases HPS DDR
//     window (preserving continuous HDMI scanout), hot-swaps persona, grants
//     HPS window while still frozen when requested, resumes slot, and brings up
//     core GP mailbox identity/execution
//   - StopToIdle(): returns slot to idle (0xc0030001) with continuous HDMI alive
//   - Shutdown(): tears down Tier-1 cleanly (stop core, release window, freeze
//     slot, revoke scanout, release FPGA overlay) for Tier-2 full-FPGA fallback
class De25HdmiPrShellSession final {
public:
	De25HdmiPrShellSession(Clock& clock, FpgaManager& fpga, De25ShellScanout& scanout,
		De25HpsWindow* hps_window = nullptr, FesGp* gp = nullptr);

	Error Start(const De25HdmiPrShellBundle& bundle, std::uint64_t deadline);
	Error SwitchPersona(const std::string& persona_id_or_core_id,
		bool requires_hps_window, std::uint64_t deadline,
		std::uint16_t* observed_caps = nullptr);
	Error StopToIdle(std::uint64_t deadline);
	Error PollScanout(std::uint64_t deadline, MenuDisplayInfo* info);
	Error SubmitScanoutFrame(std::uint8_t slot, std::uint32_t sequence,
		std::uint64_t deadline);
	Error Shutdown(std::uint64_t deadline);
	De25HdmiPrShellSessionStatus Status() const;

private:
	Clock& clock_;
	FpgaManager& fpga_;
	De25ShellScanout& scanout_;
	De25HpsWindow* hps_window_ = nullptr;
	FesGp* gp_ = nullptr;
	const De25HdmiPrShellBundle* bundle_ = nullptr;
	std::array<std::uint32_t, 4> build_words_{};
	bool active_ = false;
	bool poisoned_ = false;
	bool scanout_bound_ = false;
	bool scanout_active_ = false;
	bool window_open_ = false;
	bool core_running_ = false;
	std::uint32_t active_persona_id_ = 0;
	std::uint64_t hot_swap_count_ = 0;
};

} // namespace native
} // namespace mister
