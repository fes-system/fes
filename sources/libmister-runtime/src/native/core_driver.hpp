// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/platform.hpp"
#include "native/features.hpp"

#include <cstdint>
#include <functional>
#include <string>

namespace mister {
namespace native {

class ComputerMediaSnapshot;
class Clock;
class Mmio;
enum class ProgrammingProfile {
	fes_gp_v1,
	megadrive_mister,
	sms_mister,
	gameboy_mister,
	snes_mister,
	nes_mister,
	pce_mister,
	megacd_mister,
	gba_mister,
	development_contained_v1,
	// Selected by the DE25-only shared programming-profile row.
	de25_hps_first_v1,
	de25_linux_menu_v1,
	de25_linux_dreamcast_v1,
	de25_linux_computer_v1,
	de25_linux_static_computer_v1,
	de25_mister_shell_v1,
	de25_core,
};

struct CoreDriverContext {
	const CoreDescriptor* descriptor = nullptr;
	std::string expected_core;
	std::uint64_t generation = 0;
	std::function<void(std::uint64_t, Error)> report_fault;
};

struct CoreDriverResult {
	Error error;
	bool mutation_attempted = false;
	std::string observed_core;
	// Identify may authorize one bounded cleanup command only after the
	// destination protocol and ABI have been verified.
	bool safe_to_quiesce = false;
	// A failed Start can be a completed rejection or an ambiguous release. Only
	// the latter may have let the guest run and require fault-save capture.
	bool execution_may_have_run = false;
};

class CoreDriver {
public:
	virtual ~CoreDriver() {}
	virtual PadActions GamepadActions() const { return {}; }
	virtual void BeginSession() {}
 // True only after a selected identity proves the FPGA-owned fixed PCM path.
 virtual bool OwnsAudio() const {return false;}
	// Images that own their HDMI transmitter expose observed readiness through
	// their selected driver. This does not run a Linux transmitter recipe.
	virtual Error WaitVideoReady(std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "selected video readiness unavailable", "video"}; }
	virtual Error CaptureData(const CoreDriverContext&, std::uint64_t, std::vector<std::uint16_t>*)
	{
		return {ErrorCode::unsupported_interface, "persistence unavailable"};
	}
	virtual Error RestoreData(
		const CoreDriverContext&, const std::vector<std::uint16_t>&, std::uint64_t)
	{
		return {ErrorCode::unsupported_interface, "persistence unavailable"};
	}
	virtual Error ResumeData(const CoreDriverContext&, std::uint64_t)
	{
		return {ErrorCode::unsupported_interface, "persistence unavailable"};
	}
	// Optional computer controls belong to the selected driver. Drivers that
	// do not implement them reject before any hardware access.
	virtual Error SetKeyboardHid(const KeyboardHidRows&, std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "keyboard HID unavailable", "input"}; }
	// One later step of a keyboard that needs them (fes.keyboard.events);
	// *pending says whether another is needed.
	virtual Error ServiceKeyboard(std::uint64_t, bool* pending)
	{ *pending = false; return {}; }
	// One step of the core's console, for a driver that has one: the lines
	// the core has finished since the last step.
	virtual Error ServiceConsole(std::uint64_t, std::vector<ConsoleLine>*) { return {}; }
	virtual Error LoadMedia(const std::vector<std::uint8_t>&, std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "computer media unavailable", "request"}; }
	// The extension of the file the next load sends (MediaDataQuery), empty
	// when it is not known.
	virtual void NameMedia(const std::string&) {}
	// Whether the core keeps a battery save for this file.
	virtual bool KeepsSave(const std::vector<std::uint8_t>&) { return false; }
	// Whether the core can take this file, and its save when it has one. The
	// game that is running goes on.
	virtual Error AdmitMedia(const std::vector<std::uint8_t>&, const std::vector<std::uint8_t>*, std::uint64_t)
	{ return {}; }
	virtual Error LoadCartridge(const std::vector<std::uint8_t>&, std::vector<std::uint8_t>*, std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "cartridge backup unavailable", "media_data"}; }
	virtual Error ReadBackup(std::vector<std::uint8_t>*, std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "cartridge backup unavailable", "media_data"}; }
	virtual Error LoadMediaLive(const std::vector<std::uint8_t>&, std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "live computer media unavailable", "request"}; }
	virtual Error ClearMedia(std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "computer media unavailable", "request"}; }
	virtual const std::vector<MediaUnitCapability>& media_units() const
	{ static const std::vector<MediaUnitCapability> empty; return empty; }
	virtual Error InsertMedia(std::uint8_t, const ComputerMediaSnapshot&, Clock&,
		std::uint64_t, std::uint32_t)
	{ return {ErrorCode::unsupported_interface, "computer media unit unavailable", "request"}; }
	virtual Error EjectMedia(std::uint8_t, std::uint64_t)
	{ return {ErrorCode::unsupported_interface, "computer media unit unavailable", "request"}; }
	virtual CoreDriverResult Quiesce(const CoreDriverContext&,
		std::uint64_t absolute_deadline_ms) = 0;
	virtual CoreDriverResult Identify(const CoreDriverContext&,
		std::uint64_t absolute_deadline_ms) = 0;
	virtual CoreDriverResult NeutralizeButtons(const CoreDriverContext&,
		std::uint64_t absolute_deadline_ms) = 0;
	virtual CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t,
		std::uint64_t absolute_deadline_ms) = 0;
	virtual CoreDriverResult Start(const CoreDriverContext&,
		std::uint64_t absolute_deadline_ms) = 0;
};

class ContainedCoreDriver final : public CoreDriver {
public:
	CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t,
		std::uint64_t) override;
	CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
};

class CoreDriverRegistry {
public:
	CoreDriverRegistry(CoreDriver* fes_gp,
		CoreDriver& contained, CoreDriver* de25 = nullptr,
		NativePlatform platform = NativePlatform::de10_nano,
		CoreDriver* de25_menu = nullptr, CoreDriver* megadrive = nullptr, CoreDriver* sms = nullptr, CoreDriver* gameboy = nullptr, CoreDriver* snes = nullptr, CoreDriver* nes = nullptr, CoreDriver* pce = nullptr, CoreDriver* megacd = nullptr, CoreDriver* gba = nullptr, CoreDriver* dreamcast = nullptr, CoreDriver* mister_shell = nullptr);
	Error Resolve(const CoreDescriptor&, ProgrammingProfile*, CoreDriver**) const;
	CoreDriver* Resolve(ProgrammingProfile) const;

private:
	NativePlatform platform_;
	CoreDriver* de25_;
	CoreDriver* de25_menu_;
	CoreDriver* dreamcast_;
	CoreDriver* mister_shell_;
	CoreDriver* megadrive_;
	CoreDriver* sms_;
	CoreDriver* gameboy_;
	CoreDriver* snes_;
	CoreDriver* nes_;
	CoreDriver* pce_;
	CoreDriver* megacd_;
	CoreDriver* gba_;
	CoreDriver* fes_gp_;
	CoreDriver& contained_;
};

inline bool IsMisterCartridgeProfile(ProgrammingProfile profile)
{
	return profile == ProgrammingProfile::megadrive_mister ||
		profile == ProgrammingProfile::sms_mister || profile == ProgrammingProfile::gameboy_mister ||
		profile == ProgrammingProfile::snes_mister || profile == ProgrammingProfile::nes_mister ||
		profile == ProgrammingProfile::pce_mister || profile == ProgrammingProfile::megacd_mister ||
		profile == ProgrammingProfile::gba_mister;
}

Error ParseProgrammingProfile(const std::string&, ProgrammingProfile*);

} // namespace native
} // namespace mister
