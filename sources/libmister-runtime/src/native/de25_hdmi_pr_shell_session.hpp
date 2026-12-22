// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/menu_display.hpp"

#include <array>
#include <cstdint>
#include <functional>
#include <string>

namespace mister {
namespace native {

class Clock;
class ComputerMediaSnapshot;
class De25HpsWindow;
class DiskWindow;
class FesGp;
class FesGpCoreDriver;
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
	virtual bool NeedsRecovery() const { return false; }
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
	bool NeedsRecovery() const override;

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
	std::uint64_t scanout_recovery_count = 0;
	std::string control_build_id;
};

// Reads the active PR persona's FES GP identity words over `gp` and
// synthesizes a runtime CoreDescriptor describing its ABI, build ID, and
// required live interfaces. Fails closed if the observed build ID mismatches
// `persona.hardware_id` or if `fes.memory.hps-ddr` is set without an open window.
Error DiscoverDe25PrPersonaDescriptor(FesGp& gp, const De25HdmiPrShellPersona& persona,
	bool window_open, std::uint64_t deadline, CoreDescriptor* out_descriptor,
	std::uint32_t* out_caps = nullptr, std::uint32_t* out_firmware_bytes = nullptr);

Error PrevalidateDe25PrPersonaFirmware(const De25HdmiPrShellPersona& persona,
	const std::string& firmware_path, Clock& clock, std::uint64_t deadline,
	ComputerMediaSnapshot* out_snapshot = nullptr);

// Coordinates the two-tier persistent HDMI+PR shell lifecycle:
//   - Start(): loads shell + idle once and brings up persistent 720p scanout
//   - SwitchPersona(): quiesces running core, freezes slot & releases HPS DDR
//     window (preserving continuous HDMI scanout), hot-swaps persona, grants
//     HPS window while still frozen when requested, resumes slot, discovers
//     the live persona descriptor, runs FesGpCoreDriver::Identify + guest-memory
//     clear / wall-clock setup (when applicable), and starts the persona
//   - StopToIdle(): returns slot to idle (0xc0030001) with continuous HDMI alive
//   - Shutdown(): tears down Tier-1 cleanly (stop core, release window, freeze
//     slot, revoke scanout, release FPGA overlay) for Tier-2 full-FPGA fallback
class De25HdmiPrShellSession final {
public:
	De25HdmiPrShellSession(Clock& clock, FpgaManager& fpga, De25ShellScanout& scanout,
		De25HpsWindow* hps_window = nullptr, FesGp* gp = nullptr,
		FesGpCoreDriver* gp_driver = nullptr, DiskWindow* disk_window = nullptr);

	Error Start(const De25HdmiPrShellBundle& bundle, std::uint64_t deadline);
	Error SwitchPersona(const std::string& persona_id_or_core_id,
		bool requires_hps_window, std::uint64_t deadline,
		std::uint16_t* observed_caps = nullptr,
		CoreDescriptor* active_descriptor = nullptr,
		std::uint32_t* observed_caps_32 = nullptr,
		const std::string& firmware_path = "",
		const std::function<Error(FesGpCoreDriver&, const CoreDescriptor&, std::uint64_t)>& prepare_media = {},
		const std::function<Error()>& retire_media = {});
	Error StopToIdle(std::uint64_t deadline, const std::function<Error()>& retire_media = {});
	Error PollScanout(std::uint64_t deadline, MenuDisplayInfo* info);
	Error SubmitScanoutFrame(std::uint8_t slot, std::uint32_t sequence,
		std::uint64_t deadline);
	Error PlayMenuAudio(const std::int16_t* pcm48k_stereo, std::size_t frames);
	Error Shutdown(std::uint64_t deadline, const std::function<Error()>& retire_media = {});
	De25HdmiPrShellSessionStatus Status() const;
	bool ActiveDescriptor(CoreDescriptor* out) const;

private:
	Clock& clock_;
	FpgaManager& fpga_;
	De25ShellScanout& scanout_;
	De25HpsWindow* hps_window_ = nullptr;
	FesGp* gp_ = nullptr;
	FesGpCoreDriver* gp_driver_ = nullptr;
	DiskWindow* disk_window_ = nullptr;
	const De25HdmiPrShellBundle* bundle_ = nullptr;
	std::array<std::uint32_t, 4> build_words_{};
	bool active_ = false;
	bool poisoned_ = false;
	bool scanout_bound_ = false;
	bool scanout_active_ = false;
	bool window_open_ = false;
	bool core_running_ = false;
	bool has_active_descriptor_ = false;
	CoreDescriptor active_descriptor_;
	std::uint32_t active_persona_id_ = 0;
	std::uint64_t hot_swap_count_ = 0;
	std::uint64_t scanout_recovery_count_ = 0;
};

} // namespace native
} // namespace mister
