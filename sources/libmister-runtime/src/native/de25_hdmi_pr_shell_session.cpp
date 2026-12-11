// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_hdmi_pr_shell_session.hpp"

#include "native/de25_hps_window.hpp"
#include "native/fes_gp.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/hardware.hpp"
#include "native/linux/de25_menu.hpp"

#include <functional>

namespace mister {
namespace native {
namespace {

constexpr std::uint32_t kIdlePersonaId = 0xc0030001u;

Error SessionFailure(ErrorCode code, const std::string& message, const char* phase)
{
	return {code, message, phase};
}

} // namespace

Error LinuxDe25MenuShellScanout::Bind(const std::array<std::uint32_t, 4>& build_words,
	std::uint64_t deadline)
{
	return menu_.Bind(build_words, deadline);
}

Error LinuxDe25MenuShellScanout::Activate(bool clear, bool blitter)
{
	return menu_.Activate(clear, blitter);
}

Error LinuxDe25MenuShellScanout::Configure(std::uint64_t deadline)
{
	return menu_.Configure(deadline);
}

Error LinuxDe25MenuShellScanout::Enable(std::uint64_t deadline)
{
	return menu_.Enable(deadline);
}

Error LinuxDe25MenuShellScanout::Submit(std::uint8_t slot, std::uint32_t sequence,
	std::uint64_t deadline)
{
	return menu_.Submit(slot, sequence, deadline);
}

Error LinuxDe25MenuShellScanout::PollScanout(std::uint64_t deadline, MenuDisplayInfo* info)
{
	return menu_.PollScanout(deadline, info);
}

Error LinuxDe25MenuShellScanout::Revoke()
{
	return menu_.Revoke();
}

De25HdmiPrShellSession::De25HdmiPrShellSession(Clock& clock, FpgaManager& fpga,
	De25ShellScanout& scanout, De25HpsWindow* hps_window, FesGp* gp)
	: clock_(clock), fpga_(fpga), scanout_(scanout), hps_window_(hps_window), gp_(gp) {}

Error De25HdmiPrShellSession::Start(const De25HdmiPrShellBundle& bundle,
	std::uint64_t deadline)
{
	if (poisoned_)
		return SessionFailure(ErrorCode::io_failed, "persistent HDMI+PR session is poisoned", "recovery");
	if (active_)
		return SessionFailure(ErrorCode::busy, "persistent HDMI+PR shell is already active", "admission");
	Error error = bundle.Recheck();
	if (!error.ok()) return error;
	std::array<std::uint32_t, 4> words{};
	error = bundle.ControlBuildWords(&words);
	if (!error.ok()) return error;
	const auto* idle = bundle.FindPersona("idle");
	if (!idle || idle->hardware_id != kIdlePersonaId)
		return SessionFailure(ErrorCode::invalid_request, "sealed bundle lacks idle persona 0xc0030001", "admission");

	const auto programmed = fpga_.ProgramTwoTierSlot(
		bundle.shell, idle->artifact, bundle.SelectionFor(*idle), {}, deadline);
	if (!programmed.error.ok()) {
		if (programmed.mutation_attempted) poisoned_ = true;
		return programmed.error;
	}

	scanout_bound_ = true;
	error = scanout_.Bind(words, deadline);
	if (error.ok()) error = scanout_.Activate(true, false);
	if (error.ok()) error = scanout_.Configure(deadline);
	if (error.ok()) error = scanout_.Enable(deadline);
	if (!error.ok()) {
		poisoned_ = true;
		return error;
	}

	bundle_ = &bundle;
	build_words_ = words;
	active_ = true;
	scanout_active_ = true;
	window_open_ = false;
	core_running_ = false;
	active_persona_id_ = idle->hardware_id;
	hot_swap_count_ = 0;
	return {};
}

Error De25HdmiPrShellSession::SwitchPersona(const std::string& persona_id_or_core_id,
	bool requires_hps_window, std::uint64_t deadline, std::uint16_t* observed_caps)
{
	if (observed_caps) *observed_caps = 0;
	if (poisoned_)
		return SessionFailure(ErrorCode::io_failed, "persistent HDMI+PR session is poisoned", "recovery");
	if (!active_ || !bundle_)
		return SessionFailure(ErrorCode::invalid_request, "persistent HDMI+PR shell is not active", "admission");
	const auto* target = bundle_->FindPersona(persona_id_or_core_id);
	if (!target)
		return SessionFailure(ErrorCode::invalid_request, "unknown PR persona: " + persona_id_or_core_id, "admission");
	if (target->hardware_id == kIdlePersonaId && requires_hps_window)
		return SessionFailure(ErrorCode::invalid_request, "idle persona cannot claim an HPS DDR window", "admission");
	if (requires_hps_window && !hps_window_)
		return SessionFailure(ErrorCode::unsupported_interface, "HPS DDR window is unavailable", "admission");

	Error error = bundle_->Recheck();
	if (!error.ok()) return error;

	// Step A: cleanly quiesce outgoing core and release its HPS DDR window
	// while continuous 720p HDMI scanout stays live.
	if (core_running_ && gp_) {
		std::uint16_t resp = 0;
		error = gp_->Exchange(generated::FesSimpleComputerOpcodeExecution,
			generated::FesSimpleComputerControlIndex,
			generated::FesSimpleComputerExecutionHoldReset, deadline, &resp);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		core_running_ = false;
	}
	if (hps_window_ && hps_window_->IsOpen()) {
		const auto frozen = fpga_.FreezeTwoTierSlot(deadline);
		if (!frozen.error.ok()) {
			poisoned_ = true;
			return frozen.error;
		}
		error = hps_window_->ReleaseAfterQuiesce(clock_, deadline);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		window_open_ = false;
	}

	// Step B: hot-swap the PR slot, granting the HPS DDR window (if needed)
	// while fes_pr_control is verified FROZEN before PR_RESUME.
	std::function<Error()> before_resume;
	if (requires_hps_window) {
		before_resume = [&]() -> Error { return hps_window_->Open(build_words_); };
	}
	const auto swapped = fpga_.ProgramTwoTierSlot(
		bundle_->shell, target->artifact, bundle_->SelectionFor(*target), before_resume, deadline);
	if (!swapped.error.ok()) {
		poisoned_ = true;
		return swapped.error;
	}
	window_open_ = requires_hps_window;

	// Step C: verify computer GP identity and start non-idle personas.
	if (target->hardware_id != kIdlePersonaId && gp_) {
		gp_->BeginSession();
		std::uint16_t magic0 = 0, magic1 = 0, caps = 0, resp = 0;
		error = gp_->Exchange(generated::FesSimpleComputerOpcodeIdentity,
			generated::FesSimpleComputerIdentityMagic0Index, 0, deadline, &magic0);
		if (error.ok()) {
			error = gp_->Exchange(generated::FesSimpleComputerOpcodeIdentity,
				generated::FesSimpleComputerIdentityMagic1Index, 0, deadline, &magic1);
		}
		if (error.ok() && (magic0 != generated::FesSimpleComputerIdentityMagic0 ||
			magic1 != generated::FesSimpleComputerIdentityMagic1)) {
			error = SessionFailure(ErrorCode::core_mismatch,
				"PR persona GP identity magic differs", "identity");
		}
		if (error.ok()) {
			error = gp_->Exchange(generated::FesSimpleComputerOpcodeIdentity,
				generated::FesSimpleComputerIdentityCapabilitiesIndex, 0, deadline, &caps);
		}
		if (error.ok()) {
			error = gp_->Exchange(generated::FesSimpleComputerOpcodeExecution,
				generated::FesSimpleComputerControlIndex,
				generated::FesSimpleComputerExecutionHoldReset, deadline, &resp);
		}
		if (error.ok()) {
			error = gp_->Exchange(generated::FesSimpleComputerOpcodeExecution,
				generated::FesSimpleComputerControlIndex,
				generated::FesSimpleComputerExecutionRelease, deadline, &resp);
		}
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		if (observed_caps) *observed_caps = caps;
		core_running_ = true;
	}

	active_persona_id_ = target->hardware_id;
	++hot_swap_count_;
	return {};
}

Error De25HdmiPrShellSession::StopToIdle(std::uint64_t deadline)
{
	return SwitchPersona("idle", false, deadline, nullptr);
}

Error De25HdmiPrShellSession::PollScanout(std::uint64_t deadline, MenuDisplayInfo* info)
{
	if (!active_ || !scanout_active_)
		return SessionFailure(ErrorCode::invalid_request, "persistent HDMI scanout is not active", "menu");
	return scanout_.PollScanout(deadline, info);
}

Error De25HdmiPrShellSession::SubmitScanoutFrame(std::uint8_t slot, std::uint32_t sequence,
	std::uint64_t deadline)
{
	if (poisoned_)
		return SessionFailure(ErrorCode::io_failed, "persistent HDMI+PR session is poisoned", "recovery");
	if (!active_ || !scanout_active_)
		return SessionFailure(ErrorCode::invalid_request, "persistent HDMI scanout is not active", "menu");
	return scanout_.Submit(slot, sequence, deadline);
}

Error De25HdmiPrShellSession::Shutdown(std::uint64_t deadline)
{
	if (!active_ && !poisoned_ && !scanout_bound_) return {};
	if (core_running_ && gp_) {
		std::uint16_t resp = 0;
		Error error = gp_->Exchange(generated::FesSimpleComputerOpcodeExecution,
			generated::FesSimpleComputerControlIndex,
			generated::FesSimpleComputerExecutionHoldReset, deadline, &resp);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		core_running_ = false;
	}
	if (hps_window_ && hps_window_->IsOpen()) {
		const auto frozen = fpga_.FreezeTwoTierSlot(deadline);
		if (!frozen.error.ok()) {
			poisoned_ = true;
			return frozen.error;
		}
		Error error = hps_window_->ReleaseAfterQuiesce(clock_, deadline);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		window_open_ = false;
	}
	if (fpga_.TwoTierStatus().persistent_shell_active) {
		const auto frozen = fpga_.FreezeTwoTierSlot(deadline);
		if (!frozen.error.ok()) {
			poisoned_ = true;
			return frozen.error;
		}
	}
	if (scanout_active_ || scanout_bound_) {
		Error error = scanout_.Revoke();
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		scanout_active_ = false;
		scanout_bound_ = false;
	}
	const auto released = fpga_.ReleaseConfiguration(deadline);
	if (!released.error.ok()) {
		poisoned_ = true;
		return released.error;
	}
	active_ = false;
	poisoned_ = false;
	bundle_ = nullptr;
	build_words_ = {};
	active_persona_id_ = 0;
	return {};
}

De25HdmiPrShellSessionStatus De25HdmiPrShellSession::Status() const
{
	De25HdmiPrShellSessionStatus s;
	s.active = active_;
	s.poisoned = poisoned_;
	s.scanout_active = scanout_active_;
	s.window_open = window_open_;
	s.core_running = core_running_;
	s.active_persona_id = active_persona_id_;
	s.hot_swap_count = hot_swap_count_;
	if (bundle_) s.control_build_id = bundle_->control_build_id;
	return s;
}

} // namespace native
} // namespace mister
