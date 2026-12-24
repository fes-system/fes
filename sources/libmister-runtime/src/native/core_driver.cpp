// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/core_driver.hpp"

#include "native/core_package.hpp"
#include "native/generated/de10_nano.hpp"
#include "native/hardware.hpp"
#include "native/linux/mmio.hpp"

#include <utility>

namespace mister {
namespace native {
CoreDriverResult ContainedCoreDriver::Quiesce(const CoreDriverContext&,
	std::uint64_t) { return {}; }
CoreDriverResult ContainedCoreDriver::Identify(const CoreDriverContext&,
	std::uint64_t) { return {}; }
CoreDriverResult ContainedCoreDriver::NeutralizeButtons(const CoreDriverContext&,
	std::uint64_t) { return {}; }
CoreDriverResult ContainedCoreDriver::SetButtons(const CoreDriverContext&,
	std::uint16_t, std::uint64_t) { return {}; }
CoreDriverResult ContainedCoreDriver::Start(const CoreDriverContext&,
	std::uint64_t) { return {}; }

CoreDriverRegistry::CoreDriverRegistry(CoreDriver* fes_gp, CoreDriver& contained,
	CoreDriver* de25, NativePlatform platform, CoreDriver* de25_menu, CoreDriver* megadrive, CoreDriver* sms, CoreDriver* gameboy, CoreDriver* snes, CoreDriver* nes, CoreDriver* pce, CoreDriver* megacd, CoreDriver* gba, CoreDriver* dreamcast, CoreDriver* mister_shell)
	: platform_(platform), de25_(de25), de25_menu_(de25_menu), dreamcast_(dreamcast), mister_shell_(mister_shell), megadrive_(megadrive), sms_(sms), gameboy_(gameboy), snes_(snes), nes_(nes), pce_(pce), megacd_(megacd), gba_(gba), fes_gp_(fes_gp), contained_(contained) {}

CoreDriver* CoreDriverRegistry::Resolve(ProgrammingProfile profile) const
{
	if (platform_ == NativePlatform::de25_nano) {
		if (profile == ProgrammingProfile::de25_hps_first_v1) return de25_;
		if (profile == ProgrammingProfile::de25_linux_dreamcast_v1) return dreamcast_;
		if (profile == ProgrammingProfile::de25_linux_menu_v1) return de25_menu_;
		if (profile == ProgrammingProfile::de25_linux_computer_v1) return fes_gp_;
		if (profile == ProgrammingProfile::de25_core_v2) return fes_gp_;
		if (profile == ProgrammingProfile::de25_mister_shell_v1) return mister_shell_;
		if (profile == ProgrammingProfile::de25_linux_static_computer_v1 && De25StaticEnabled()) return fes_gp_;
		return nullptr;
	}
	if (platform_ != NativePlatform::de10_nano) return nullptr;
	if (profile == ProgrammingProfile::megadrive_mister) return megadrive_;
	if (profile == ProgrammingProfile::sms_mister) return sms_;
	if (profile == ProgrammingProfile::gameboy_mister) return gameboy_;
	if (profile == ProgrammingProfile::snes_mister) return snes_;
	if (profile == ProgrammingProfile::nes_mister) return nes_;
	if (profile == ProgrammingProfile::pce_mister) return pce_;
	if (profile == ProgrammingProfile::megacd_mister) return megacd_;
	if (profile == ProgrammingProfile::gba_mister) return gba_;
	if (profile == ProgrammingProfile::fes_gp_v1) return fes_gp_;
	if (profile == ProgrammingProfile::development_contained_v1)
		return &contained_;
	return nullptr;
}

Error CoreDriverRegistry::Resolve(const CoreDescriptor& descriptor,
	ProgrammingProfile* profile, CoreDriver** driver) const
{
	if (profile == nullptr || driver == nullptr)
		return {ErrorCode::invalid_request, "missing core-driver registry output"};
	*driver = nullptr;
	Error error = CheckCoreCompatibility(descriptor, platform_);
	if (!error.ok()) return error;
	error = ParseProgrammingProfile(descriptor.target.programming_profile,
		profile);
	if (!error.ok()) return error;
	*driver = Resolve(*profile);
	if (*driver == nullptr)
		return {ErrorCode::unsupported_abi,
			"registered core driver is unavailable", "compatibility"};
	return {};
}

Error ParseProgrammingProfile(const std::string& value,
	ProgrammingProfile* output)
{
	if (output == nullptr)
		return {ErrorCode::invalid_request, "missing programming-profile output"};
	if (value == "fes-gp-v1") *output = ProgrammingProfile::fes_gp_v1;
	else if (value == "mister-megadrive-v1") *output = ProgrammingProfile::megadrive_mister;
	else if (value == "mister-sms-v1") *output = ProgrammingProfile::sms_mister;
	else if (value == "mister-gameboy-v1") *output = ProgrammingProfile::gameboy_mister;
	else if (value == "mister-snes-v1") *output = ProgrammingProfile::snes_mister;
	else if (value == "mister-nes-v1") *output = ProgrammingProfile::nes_mister;
	else if (value == "mister-pce-v1") *output = ProgrammingProfile::pce_mister;
	else if (value == "mister-megacd-v1") *output = ProgrammingProfile::megacd_mister;
	else if (value == "mister-gba-v1") *output = ProgrammingProfile::gba_mister;
	else if (value == "development-contained-v1")
		*output = ProgrammingProfile::development_contained_v1;
	else if (value == "de25-hps-first-v1") *output = ProgrammingProfile::de25_hps_first_v1;
	else if (value == "de25-linux-dreamcast-v1") *output = ProgrammingProfile::de25_linux_dreamcast_v1;
	else if (value == "de25-linux-menu-v1") *output = ProgrammingProfile::de25_linux_menu_v1;
	else if (value == "de25-linux-computer-v1") *output = ProgrammingProfile::de25_linux_computer_v1;
	else if (value == "de25-core-v2") *output = ProgrammingProfile::de25_core_v2;
	else if (value == "de25-mister-shell-v1") *output = ProgrammingProfile::de25_mister_shell_v1;
	else if (value == "de25-linux-static-computer-v1" && De25StaticEnabled())
		*output = ProgrammingProfile::de25_linux_static_computer_v1;
	else return {ErrorCode::unsupported_programming_profile,
		"unsupported programming profile", "compatibility"};
	return {};
}

} // namespace native
} // namespace mister
