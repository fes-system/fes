// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/de25_nano_programming.hpp"
#include "native/features.hpp"
#include <array>
#include <string>
namespace mister { namespace native {
// Register word zero is the least significant word of the selected BUILD_ID.
inline Error De25BuildWords(const std::string& text, std::array<std::uint32_t,4>* words)
{
	if (!words || text.size() != 32)
		return {ErrorCode::core_mismatch, "DE25 requires a selected 128-bit build identity", "compatibility"};
	std::array<std::uint32_t,4> value{};
	bool nonzero = false;
	for (std::size_t i = 0; i < text.size(); ++i) {
		const char c = text[i];
		const unsigned digit = c >= '0' && c <= '9' ? c - '0' :
			c >= 'a' && c <= 'f' ? c - 'a' + 10 : c >= 'A' && c <= 'F' ? c - 'A' + 10 : 16;
		if (digit == 16)
			return {ErrorCode::core_mismatch, "DE25 build identity is not hexadecimal", "compatibility"};
		value[3 - i / 8] = (value[3 - i / 8] << 4) | digit;
		nonzero = nonzero || digit;
	}
	if (!nonzero)
		return {ErrorCode::core_mismatch, "DE25 build identity must be nonzero", "compatibility"};
	*words = value;
	return {};
}
inline Error CheckDe25AllocatedApplication(const CoreDescriptor& descriptor, bool dreamcast)
{
	using namespace generated;
	if (descriptor.target.platform != kDe25NanoProgrammingPlatform ||
		descriptor.target.device != kDe25NanoProgrammingDevice ||
		descriptor.target.programming_profile != (dreamcast ? "de25-linux-dreamcast-v1" : "de25-linux-menu-v1"))
		return {ErrorCode::unsupported_target, "DE25 allocated application target/profile differs", "compatibility"};
	if (descriptor.format != 2 || descriptor.core.id != (dreamcast ? "fes.dreamcast" : "fes.menu") ||
		descriptor.core.system != (dreamcast ? "dc" : "") ||
		descriptor.abi.id != FesApplicationABIID || descriptor.abi.major != 1 ||
		descriptor.abi.minor != 0 || descriptor.interfaces.size() != 3u)
		return {ErrorCode::unsupported_abi, "DE25 package requires the allocated scanout application contract", "compatibility"};
	std::array<std::uint32_t,4> words{};
	Error error = De25BuildWords(descriptor.build.id, &words);
	if (!error.ok()) return error;
	unsigned seen = 0;
	for (const auto& interface : descriptor.interfaces) {
		const unsigned bit = interface.id == FesApplicationInterfaceVideoFixed720p60ID ? 1 :
			!dreamcast && interface.id == FesApplicationInterfaceVideoMenuDisplayID ? 2 :
			interface.id == "fes.fabric.de25-scanout" ? 4 :
			dreamcast && interface.id == FesApplicationInterfaceGamepadPortsID ? 8 : 0;
		if (!bit || (seen & bit) || !interface.required || interface.major != 1 ||
			interface.minor != (bit == 4 ? 3u : 0u))
			return {ErrorCode::unsupported_interface, "DE25 allocated display interfaces do not match the selected profile", "compatibility"};
		seen |= bit;
	}
	return {};
}
inline Error CheckDe25MenuContract(const CoreDescriptor& descriptor)
{ return CheckDe25AllocatedApplication(descriptor, false); }
inline Error CheckDe25DreamcastContract(const CoreDescriptor& descriptor)
{ return CheckDe25AllocatedApplication(descriptor, true); }
// fes.fabric.firmware-upload 1.0 is a manifest-only required interface: it
// grants no capability bit, and its opcodes are sent only to a package that
// declares it.
constexpr const char* kFirmwareUploadInterfaceID = "fes.fabric.firmware-upload";
// fes.fabric.de25-ata-paged 1.0 is a manifest-only required interface on DE25
// pc386 cores: sectors are served on demand over an 8 KiB shared region at the
// top of the HPS DDR window instead of copying the full disk image into DDR,
// supporting up to 2 GiB disks and BIOS CMOS 39h geometry translation.
constexpr const char* kDe25AtaPagedInterfaceID = "fes.fabric.de25-ata-paged";
struct De25StandardInterface {
	const char* id;
	std::uint16_t major, minor;
	bool required = true;
};
// One machine the standard shell runs. Every listed interface is declared at
// exactly this version, beside the shell's own, and required unless the entry
// says otherwise (a disk controller and the Spectrum snapshot
// formats are optional, as on DE10). A machine that lists the firmware
// upload interface is format 3 and takes any declared image size up to the
// endpoint's limit; a machine without one is format 2.
struct De25StandardCore {
	const char* id;
	std::array<De25StandardInterface, 9> interfaces;
	// The static profile adds the optional expansion bus to this machine.
	const char* static_bus;
	// The lowest fes.computer minor that has its interfaces: 1 where one of
	// them is a 1.1 interface. A package may declare any supported minor
	// from there up, so a compatible minor rebuild needs no runtime change.
	std::uint16_t min_abi_minor;
	// Whether the machine declares the shell's gamepad ports.
	bool gamepad = true;
	// Whether its memory is a window in HPS DDR (fes.fabric.de25-hps-window).
	// Such a machine runs only where the runtime has a window backend, so
	// its interfaces are advertised only there.
	bool hps_window = false;
	// Whether its keyboard is fes.keyboard.events in place of the shell's
	// fes.keyboard.hid.
	bool key_events = false;
};
// The shell every standard machine shares: its video, input and audio, and
// the session plane on the allocated scanout.
constexpr std::array<De25StandardInterface, 7> kDe25StandardShell = {{
	{generated::FesComputerInterfaceVideoFixed720p60ID, 1, 0},
	{generated::FesComputerInterfaceKeyboardHidID, 1, 0},
	{generated::FesComputerInterfaceGamepadPortsID, 1, 0},
	{generated::FesComputerInterfaceAudioPcmS16Stereo48kID, 1, 0},
	{generated::FesComputerInterfaceVideoSessionDisplayID, 1, 0},
	{"fes.fabric.video.display-plane", 1, 0},
	{"fes.fabric.de25-scanout", 1, 3},
}};
constexpr std::array<De25StandardCore, 13> kDe25StandardCores = {{
	// The ZX81 family runs the open ROM linked into its bitstream. Only the
	// ZX81 has the static expansion profile; the ZX80 has no ZX81 SAVE path.
	{"fes.zx81",
		{{{generated::FesComputerInterfaceMediaZx81TapeID, 1, 0},
		  {generated::FesComputerInterfaceMediaZx81TapeWriteID, 1, 0}}},
		"fes.expansion.zx81-bus", 0},
	{"fes.zx80",
		{{{generated::FesComputerInterfaceMediaZx81TapeID, 1, 0}}},
		nullptr, 0},
	{"fes.ts1000",
		{{{generated::FesComputerInterfaceMediaZx81TapeID, 1, 0},
		  {generated::FesComputerInterfaceMediaZx81TapeWriteID, 1, 0}}},
		nullptr, 0},
	{"fes.ts1500",
		{{{generated::FesComputerInterfaceMediaZx81TapeID, 1, 0},
		  {generated::FesComputerInterfaceMediaZx81TapeWriteID, 1, 0}}},
		nullptr, 0},
	{"fes.spectrum",
		{{{generated::FesComputerInterfaceMediaSpectrumTapeID,
			generated::FesComputerInterfaceMediaSpectrumTapeMajor,
			generated::FesComputerInterfaceMediaSpectrumTapeMinor},
		  {"fes.media.spectrum-snapshot", 1, 0, false},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 0},
	{"fes.spectrum128",
		{{{generated::FesComputerInterfaceMediaSpectrumTapeID,
			generated::FesComputerInterfaceMediaSpectrumTapeMajor,
			generated::FesComputerInterfaceMediaSpectrumTapeMinor},
		  {"fes.media.spectrum-snapshot", 1, 0, false},
		  {"fes.media.spectrum-snapshot-128", 1, 0, false},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 0},
	{"fes.spectrum-plus3",
		{{{generated::FesComputerInterfaceMediaSpectrumTapeID,
			generated::FesComputerInterfaceMediaSpectrumTapeMajor,
			generated::FesComputerInterfaceMediaSpectrumTapeMinor},
		  {"fes.media.spectrum-snapshot", 1, 0, false},
		  {"fes.media.spectrum-snapshot-128", 1, 0, false},
		  {"fes.media.spectrum-snapshot-plus3", 1, 0, false},
		  {generated::FesComputerInterfaceMediaSpectrumDiskID,
			generated::FesComputerInterfaceMediaSpectrumDiskMajor,
			generated::FesComputerInterfaceMediaSpectrumDiskMinor},
		  {"fes.media.spectrum-disk-plus3", 1, 0, false},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 0},
	{"fes.pentagon",
		{{{generated::FesComputerInterfaceMediaSpectrumTapeID,
			generated::FesComputerInterfaceMediaSpectrumTapeMajor,
			generated::FesComputerInterfaceMediaSpectrumTapeMinor},
		  {"fes.media.spectrum-snapshot", 1, 0, false},
		  {"fes.media.spectrum-snapshot-128", 1, 0, false},
		  {generated::FesComputerInterfaceMediaSpectrumDiskID,
			generated::FesComputerInterfaceMediaSpectrumDiskMajor,
			generated::FesComputerInterfaceMediaSpectrumDiskMinor},
		  {"fes.media.spectrum-disk-trdos", 1, 0, false},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 0},
	{"fes.atari-st",
		{{{generated::FesComputerInterfaceMouseRelativeID, 1, 0},
		  {generated::FesComputerInterfaceMediaAtariStFloppyID, 1, 0},
		  {generated::FesComputerInterfaceMediaAtariStFloppyWriteID, 1, 0},
		  {generated::FesComputerInterfaceMediaAtariStFloppyGeometryID, 1, 0},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 0},
	// The PAL C64: BASIC, KERNAL, character and 1541 ROMs as one image; its
	// read-only D64 holds nothing to save.
	{"fes.c64",
		{{{generated::FesComputerInterfaceMediaC64DiskID, 1, 0},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 0},
	// The PC/XT: its floppy, write extension and per-game settings are fes.computer 1.1
	// interfaces. Its image is the 64 KiB system ROM window, 4 KiB CGA font, and 4 KiB MDA font.
	{"fes.pcxt-dos",
		{{{generated::FesComputerInterfaceMediaPcxtFloppyID, 1, 0},
		  {generated::FesComputerInterfaceMediaPcxtFloppyWriteID, 1, 0},
		  {generated::FesComputerInterfacePersistenceWordsID, 1, 0},
		  {generated::FesComputerInterfacePcxtMachineID, 1, 0},
		  {kFirmwareUploadInterfaceID, 1, 0}}},
		nullptr, 1},
	// Board SDRAM smoke only; LPDDR banks are not tested by this package.
	{"fes.ramtest", {{}}, nullptr, 0},
	// The DE10 package's pc386 (fes.computer 1.1): a mouse and no gamepad,
	// all memory in a window in HPS DDR, its BIOS linked in the netlist.
	{"fes.pc386",
		{{{generated::FesComputerInterfaceMouseRelativeID, 1, 0},
		  {generated::FesComputerInterfaceMemoryHpsDdrID, 1, 0},
		  {generated::FesComputerInterfaceMediaAtaDiskID, 1, 0},
		  {generated::FesComputerInterfacePersistenceWordsID, 1, 0},
		  {generated::FesComputerInterfaceRtcWallClockID, 1, 0},
		  {generated::FesComputerInterfacePc386MachineID, 1, 0},
		  {generated::FesComputerInterfaceKeyboardEventsID, 1, 0},
		  {"fes.fabric.de25-hps-window", 1, 0},
		  {kDe25AtaPagedInterfaceID, 1, 0}}},
		nullptr, 1, false, true, true},
}};
inline const De25StandardCore* FindDe25StandardCore(const std::string& id)
{
	for (const auto& core : kDe25StandardCores)
		if (id == core.id) return &core;
	return nullptr;
}
// Whether a package's firmware arrives by launch-time upload.
inline bool DeclaresFirmwareUpload(const CoreDescriptor& descriptor)
{
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == kFirmwareUploadInterfaceID) return true;
	return false;
}
// Whether a package serves its ATA hard drive on demand over the DE25 window.
inline bool DeclaresDe25AtaPaged(const CoreDescriptor& descriptor)
{
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == kDe25AtaPagedInterfaceID && interface.required &&
			interface.major == 1 && interface.minor == 0)
			return true;
	return false;
}
// A standard machine uses the shared computer ABI and a kernel-owned session
// allocation. Its profile never grants the Cyclone V reserved DDR window. A
// machine with firmware is format 3: the payload is the unmodified bitstream
// and the sealed ROM requirement names the image its upload endpoint takes.
inline Error CheckDe25StandardComputerContract(const CoreDescriptor& descriptor)
{
	using namespace generated;
	const bool static_profile = descriptor.target.programming_profile == "de25-linux-static-computer-v1";
	if (descriptor.target.platform != kDe25NanoProgrammingPlatform ||
		descriptor.target.device != kDe25NanoProgrammingDevice ||
		(descriptor.target.programming_profile != "de25-linux-computer-v1" &&
		 !(static_profile && De25StaticEnabled())))
		return {ErrorCode::unsupported_target, "DE25 standard computer target/profile differs", "compatibility"};
	const De25StandardCore* const core = FindDe25StandardCore(descriptor.core.id);
	bool firmware = false;
	if (core)
		for (const auto& interface : core->interfaces)
			firmware = firmware || (interface.id && std::string(interface.id) == kFirmwareUploadInterfaceID);
	if (!core || (static_profile && !core->static_bus) ||
		descriptor.format != (static_profile ? 5u : firmware ? 3u : 2u) ||
		!descriptor.core.system.empty() || descriptor.abi.id != FesComputerABIID ||
		descriptor.abi.major != 1 || descriptor.abi.minor < core->min_abi_minor ||
		descriptor.abi.minor > FesComputerABIMinor)
		return {ErrorCode::unsupported_abi, "DE25 standard profile requires a registered computer contract", "compatibility"};
	if (firmware && (descriptor.rom.role != "firmware" || descriptor.rom.source_size > FesFirmwareUploadMaxBytes))
		return {ErrorCode::unsupported_abi, "DE25 machine firmware differs from its upload endpoint", "compatibility"};
	std::array<std::uint32_t,4> words{};
	Error error = De25BuildWords(descriptor.build.id, &words);
	if (!error.ok()) return error;
	const auto in_shell = [core](const De25StandardInterface& candidate) {
		return (core->gamepad || std::string(candidate.id) != FesComputerInterfaceGamepadPortsID) &&
			(!core->key_events || std::string(candidate.id) != FesComputerInterfaceKeyboardHidID);
	};
	std::size_t expected = 0;
	for (const auto& interface : kDe25StandardShell) if (in_shell(interface)) ++expected;
	for (const auto& interface : core->interfaces) if (interface.id) ++expected;
	if (static_profile) ++expected;
	// Native recording is a runtime-negotiated add-on for the standard
	// pc386. It is not part of the shell or the retained media contract.
	constexpr char capture[] = "fes.capture.pc386-native";
	const bool allow_capture = !static_profile && descriptor.core.id == "fes.pc386";
	if (allow_capture)
		for (const auto& interface : descriptor.interfaces)
			if (interface.id == capture) { ++expected; break; }
	const auto differ = [] {
		return Error{ErrorCode::unsupported_interface, "DE25 standard computer interfaces differ", "compatibility"};
	};
	if (descriptor.interfaces.size() != expected) return differ();
	// An exact count of registered declarations, none repeated, is the exact set.
	for (const auto& interface : descriptor.interfaces) {
		if (allow_capture && interface.id == capture) {
			if (interface.required || interface.major != 1 || interface.minor != 0) return differ();
			continue;
		}
		if (static_profile && interface.id == core->static_bus) {
			if (interface.required || interface.major != 2 || interface.minor != 0) return differ();
			continue;
		}
		const De25StandardInterface* registered = nullptr;
		for (const auto& candidate : kDe25StandardShell)
			if (in_shell(candidate) && interface.id == candidate.id) registered = &candidate;
		for (const auto& candidate : core->interfaces)
			if (candidate.id && interface.id == candidate.id) registered = &candidate;
		if (!registered || interface.required != registered->required || interface.major != registered->major ||
			interface.minor != registered->minor) return differ();
	}
	for (std::size_t i = 0; i < descriptor.interfaces.size(); ++i)
		for (std::size_t j = 0; j < i; ++j)
			if (descriptor.interfaces[i].id == descriptor.interfaces[j].id) return differ();
	return {};
}
// The selected BRAM driver implements this exact contract. This is shared by
// package preflight and live identity admission, not a programming profile table.
inline Error CheckDe25ComputerContract(const CoreDescriptor& descriptor)
{
	using namespace generated;
	if (descriptor.format != 2 || descriptor.core.id.empty() || !descriptor.core.system.empty() ||
		descriptor.abi.id != FesComputerABIID || descriptor.abi.major != 1 ||
		descriptor.abi.minor != 0 || descriptor.interfaces.size() != 3)
		return {ErrorCode::unsupported_abi, "DE25 driver requires the exact BRAM computer contract", "compatibility"};
	std::array<std::uint32_t,4> words{};
	Error error = De25BuildWords(descriptor.build.id, &words);
	if (!error.ok()) return error;
	unsigned seen = 0;
	for (const auto& interface : descriptor.interfaces) {
		const unsigned bit = interface.id == FesComputerInterfaceVideoFixed720p60ID ? 1 :
			interface.id == FesComputerInterfaceKeyboardHidID ? 2 :
			interface.id == FesComputerInterfaceMediaZx81TapeID ? 4 : 0;
		if (!bit || (seen & bit) || !interface.required || interface.major != 1 || interface.minor != 0)
			return {ErrorCode::unsupported_interface, "DE25 descriptor declares an unsupported interface", "compatibility"};
		seen |= bit;
	}
	return {};
}
} }
