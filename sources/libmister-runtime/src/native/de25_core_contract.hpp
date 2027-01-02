// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include "native/ata_disk.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/de25_nano_programming.hpp"
#include "native/generated/fes_mister_shell.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_simple_computer.hpp"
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
inline bool HasDe25DreamcastWindow(const CoreDescriptor& descriptor)
{
	if (descriptor.target.programming_profile != "de25-linux-dreamcast-v1") return false;
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == "fes.fabric.de25-hps-window" && interface.required &&
			interface.major == 1 && interface.minor == 0) return true;
	return false;
}
inline Error CheckDe25AllocatedApplication(const CoreDescriptor& descriptor, bool dreamcast)
{
	using namespace generated;
	const bool window = dreamcast && HasDe25DreamcastWindow(descriptor);
	if (descriptor.target.platform != kDe25NanoProgrammingPlatform ||
		descriptor.target.device != kDe25NanoProgrammingDevice ||
		descriptor.target.programming_profile != (dreamcast ? "de25-linux-dreamcast-v1" : "de25-linux-menu-v1"))
		return {ErrorCode::unsupported_target, "DE25 allocated application target/profile differs", "compatibility"};
	if (descriptor.format != 2 || descriptor.core.id != (dreamcast ? "fes.dreamcast" : "fes.menu") ||
		descriptor.core.system != (dreamcast ? "dc" : "") ||
		descriptor.abi.id != FesApplicationABIID || descriptor.abi.major != 1 ||
		descriptor.abi.minor != 0 || descriptor.interfaces.size() != (window ? 7u : 3u))
		return {ErrorCode::unsupported_abi, "DE25 package requires the allocated scanout application contract", "compatibility"};
	std::array<std::uint32_t,4> words{};
	Error error = De25BuildWords(descriptor.build.id, &words);
	if (!error.ok()) return error;
	unsigned seen = 0;
	for (const auto& interface : descriptor.interfaces) {
		const unsigned bit = interface.id == FesApplicationInterfaceVideoFixed720p60ID ? 1 :
			!dreamcast && interface.id == FesApplicationInterfaceVideoMenuDisplayID ? 2 :
			interface.id == "fes.fabric.de25-scanout" ? 4 :
			dreamcast && interface.id == FesApplicationInterfaceGamepadPortsID ? 8 :
			window && interface.id == FesApplicationInterfaceMemoryHpsDdrID ? 16 :
			window && interface.id == "fes.fabric.de25-hps-window" ? 32 :
			window && interface.id == "fes.capture.de25-native" ? 64 :
			window && interface.id == FesApplicationInterfaceVideoSessionDisplayID ? 128 : 0;
		if (!bit || (seen & bit) || interface.required != (bit != 64) || interface.major != 1 ||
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
// The shell every standard machine shares: its video, input and audio, and
// the session plane on the allocated scanout. A machine may leave out the
// gamepad ports, and declares fes.keyboard.events in place of the HID
// keyboard when its keyboard takes key events.
constexpr std::array<De25StandardInterface, 7> kDe25StandardShell = {{
	{generated::FesComputerInterfaceVideoFixed720p60ID, 1, 0},
	{generated::FesComputerInterfaceKeyboardHidID, 1, 0},
	{generated::FesComputerInterfaceGamepadPortsID, 1, 0},
	{generated::FesComputerInterfaceAudioPcmS16Stereo48kID, 1, 0},
	{generated::FesComputerInterfaceVideoSessionDisplayID, 1, 0},
	{"fes.fabric.video.display-plane", 1, 0},
	{"fes.fabric.de25-scanout", 1, 3},
}};
// One machine interface the standard shell serves. A package may declare any
// of these, at exactly this version, beside the shell's own: which machine it
// is comes from what it declares, not from its core id, so a new machine
// built from these needs no runtime change.
struct De25MachineInterface {
	De25StandardInterface contract;
	// The lowest fes.computer minor that has it: capability bits 16..31 are
	// identity word 16, which only 1.1 has.
	std::uint16_t abi_minor;
	// Interfaces it needs, which must be declared too.
	std::array<const char*, 2> extends;
	// Served from a window in HPS DDR, so advertised only where the runtime
	// has a window backend.
	bool window;
};
constexpr const char* kDe25HpsWindowInterfaceID = "fes.fabric.de25-hps-window";
constexpr const char* kDe25CoherentArenaInterfaceID = "fes.fabric.de25-coherent-arena";
constexpr const char* kDe25SpectrumDiskPlus3InterfaceID = "fes.media.spectrum-disk-plus3";
constexpr const char* kDe25SpectrumDiskTrdosInterfaceID = "fes.media.spectrum-disk-trdos";
// The fes.media.pc-floppy drives hold Amiga disks (ADF images) and no PC ones.
constexpr const char* kDe25PcFloppyAdfInterfaceID = "fes.media.pc-floppy-adf";
// Those drives also take images of raw tracks. Optional,
// so a runtime that does not know it still serves the core its ADF images.
constexpr const char* kDe25PcFloppyTracksInterfaceID = "fes.media.pc-floppy-tracks";
// The Atari ST's drive takes them too. Optional for the same reason.
constexpr const char* kDe25AtariStFloppyTracksInterfaceID = "fes.media.atari-st-floppy-tracks";
// The fes.fabric.de25-ata-paged drive also takes images past 2 GiB: up to
// FesDe25AtaPagedLargeMaxSectors sectors and FesDe25AtaPagedLargeMaxCylinders
// cylinders. Optional, so a runtime that does not know it still serves the
// core up to 2 GiB.
constexpr const char* kDe25AtaPagedLargeInterfaceID = "fes.fabric.de25-ata-paged-large";
// The machine's save memory, kept per library game and disc over the window.
constexpr const char* kDe25SaveMemoryInterfaceID = "fes.fabric.de25-save-memory";
// Sega Model 3 Step 1.0 host loader bridge (m3_hps_loader_bridge / m3_de25_loader).
constexpr const char* kDe25Model3LoaderInterfaceID = "fes.fabric.de25-model3-loader";
constexpr const char* kDe25NdsLoaderInterfaceID = "fes.fabric.de25-nds-loader";
constexpr std::array<De25MachineInterface, 37> kDe25MachineInterfaces = {{
	// The ZX81 family's cassette and its SAVE path.
	{{generated::FesComputerInterfaceMediaZx81TapeID, 1, 0}, 0, {}, false},
	{{generated::FesComputerInterfaceMediaZx81TapeWriteID, 1, 0}, 0,
		{generated::FesComputerInterfaceMediaZx81TapeID}, false},
	// The Spectrum family's cassette, the snapshot formats it restores
	// (optional, as on DE10), and the disk unit with its controller.
	{{generated::FesComputerInterfaceMediaSpectrumTapeID,
		generated::FesComputerInterfaceMediaSpectrumTapeMajor,
		generated::FesComputerInterfaceMediaSpectrumTapeMinor}, 0, {}, false},
	{{"fes.media.spectrum-snapshot", 1, 0, false}, 0, {generated::FesComputerInterfaceMediaSpectrumTapeID}, false},
	{{"fes.media.spectrum-snapshot-128", 1, 0, false}, 0, {"fes.media.spectrum-snapshot"}, false},
	{{"fes.media.spectrum-snapshot-plus3", 1, 0, false}, 0, {"fes.media.spectrum-snapshot-128"}, false},
	{{generated::FesComputerInterfaceMediaSpectrumDiskID,
		generated::FesComputerInterfaceMediaSpectrumDiskMajor,
		generated::FesComputerInterfaceMediaSpectrumDiskMinor}, 0, {}, false},
	{{kDe25SpectrumDiskPlus3InterfaceID, 1, 0, false}, 0, {generated::FesComputerInterfaceMediaSpectrumDiskID}, false},
	{{kDe25SpectrumDiskTrdosInterfaceID, 1, 0, false}, 0, {generated::FesComputerInterfaceMediaSpectrumDiskID}, false},
	// A machine whose firmware image arrives by launch-time upload.
	{{kFirmwareUploadInterfaceID, 1, 0}, 0, {}, false},
	{{generated::FesComputerInterfaceMouseRelativeID, 1, 0}, 0, {}, false},
	{{generated::FesComputerInterfaceMediaAtariStFloppyID, 1, 0}, 0, {}, false},
	{{generated::FesComputerInterfaceMediaAtariStFloppyWriteID, 1, 0}, 0,
		{generated::FesComputerInterfaceMediaAtariStFloppyID}, false},
	{{generated::FesComputerInterfaceMediaAtariStFloppyGeometryID, 1, 0}, 0,
		{generated::FesComputerInterfaceMediaAtariStFloppyID}, false},
	{{kDe25AtariStFloppyTracksInterfaceID, 1, 0, false}, 0,
		{generated::FesComputerInterfaceMediaAtariStFloppyGeometryID}, false},
	// A C64 can add D64 snapshots and an independent playback unit.
	{{generated::FesComputerInterfaceMediaC64DiskID, 1, 0}, 0, {}, false},
	{{generated::FesComputerInterfaceMediaC64DiskWriteID, 1, 0}, 1,
		{generated::FesComputerInterfaceMediaC64DiskID}, false},
	{{generated::FesComputerInterfaceMediaC64TapeID, 1, 0}, 1,
		{generated::FesComputerInterfaceMediaC64DiskID}, false},
	{{generated::FesComputerInterfaceMediaPcxtFloppyID, 1, 0}, 1, {}, false},
	{{generated::FesComputerInterfaceMediaPcxtFloppyWriteID, 1, 0}, 1,
		{generated::FesComputerInterfaceMediaPcxtFloppyID}, false},
	{{generated::FesComputerInterfacePersistenceWordsID, 1, 0}, 1, {}, false},
	{{generated::FesComputerInterfacePcxtMachineID, 1, 0}, 1, {}, false},
	{{generated::FesComputerInterfaceMachineModelID, 1, 0}, 1, {}, false},
	// A machine whose memory is a window in HPS DDR, with its ATA drive
	// always served on demand over that window.
	{{generated::FesComputerInterfaceMemoryHpsDdrID, 1, 0}, 0, {kDe25HpsWindowInterfaceID}, true},
	{{kDe25HpsWindowInterfaceID, 1, 0}, 0, {generated::FesComputerInterfaceMemoryHpsDdrID}, true},
	{{generated::FesComputerInterfaceMediaAtaDiskID, 1, 0}, 1, {kDe25AtaPagedInterfaceID}, true},
	{{kDe25AtaPagedInterfaceID, 1, 0}, 0,
		{generated::FesComputerInterfaceMediaAtaDiskID, kDe25HpsWindowInterfaceID}, true},
	{{kDe25AtaPagedLargeInterfaceID, 1, 0, false}, 0, {kDe25AtaPagedInterfaceID}, true},
	{{generated::FesComputerInterfaceRtcWallClockID, 1, 0}, 1, {}, true},
	{{generated::FesComputerInterfacePc386MachineID, 1, 0}, 1, {}, true},
	{{generated::FesComputerInterfaceMediaPcFloppyID, 1, 0}, 1, {kDe25HpsWindowInterfaceID}, true},
	{{kDe25PcFloppyAdfInterfaceID, 1, 0}, 1, {generated::FesComputerInterfaceMediaPcFloppyID}, true},
	{{kDe25PcFloppyTracksInterfaceID, 1, 0, false}, 1, {kDe25PcFloppyAdfInterfaceID}, true},
	// The ATAPI CD-ROM on unit 3, served over the same window as the floppies.
	{{generated::FesComputerInterfaceMediaAtapiCdID, 1, 0}, 1, {kDe25HpsWindowInterfaceID}, true},
	// A record is bound to the disc in the drive at launch.
	{{kDe25SaveMemoryInterfaceID, 1, 0}, 1, {generated::FesComputerInterfaceMediaAtapiCdID}, true},
	{{kDe25NdsLoaderInterfaceID, 1, 0}, 0,
		{generated::FesComputerInterfaceMemoryHpsDdrID, kDe25HpsWindowInterfaceID}, true},
	// Sega Model 3 Step 1.0 loader bridge and control registers.
	{{kDe25Model3LoaderInterfaceID, 1, 0}, 0,
		{generated::FesComputerInterfaceMemoryHpsDdrID, kDe25HpsWindowInterfaceID}, true},
}};
// Not machine interfaces: the static profile's optional expansion bus, and
// runtime-negotiated capture interfaces a DE25 machine may add.
constexpr const char* kDe25StaticBusInterfaceID = "fes.expansion.zx81-bus";
constexpr const char* kDe25NativeCaptureInterfaceID = "fes.capture.pc386-native";
constexpr const char* kDe25RawCaptureInterfaceID = "fes.capture.de25-native";
inline const De25MachineInterface* FindDe25MachineInterface(const std::string& id)
{
	for (const auto& entry : kDe25MachineInterfaces)
		if (id == entry.contract.id) return &entry;
	return nullptr;
}
inline bool De25Declares(const CoreDescriptor& descriptor, const char* id)
{
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == id) return true;
	return false;
}
// Whether a package's firmware arrives by launch-time upload.
inline bool DeclaresFirmwareUpload(const CoreDescriptor& descriptor)
{
	return De25Declares(descriptor, kFirmwareUploadInterfaceID);
}
// Whether a package's memory is a window in HPS DDR.
inline bool DeclaresDe25HpsWindow(const CoreDescriptor& descriptor)
{
	return De25Declares(descriptor, kDe25HpsWindowInterfaceID);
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
// The largest hard disk image a package takes.
inline std::uint64_t De25AtaDiskMaxBytes(const CoreDescriptor& descriptor)
{
	if (!DeclaresDe25AtaPaged(descriptor)) return generated::FesComputerAtaDiskMaxBytes;
	return De25Declares(descriptor, kDe25AtaPagedLargeInterfaceID) ?
		kAtaDiskLargeMaxBytes : generated::FesDe25AtaPagedMaxBytes;
}
inline bool DeclaresDe25NdsLoader(const CoreDescriptor& descriptor)
{
	if (descriptor.core.id.empty() || descriptor.target.platform != generated::kDe25NanoProgrammingPlatform ||
		descriptor.target.programming_profile != "de25-linux-computer-v1") return false;
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == kDe25NdsLoaderInterfaceID && interface.required &&
			interface.major == 1 && interface.minor == 0) return true;
	return false;
}
// Whether a package uses the DE25 Model 3 host loader bridge.
inline bool DeclaresDe25Model3Loader(const CoreDescriptor& descriptor)
{
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == kDe25Model3LoaderInterfaceID && interface.required &&
			interface.major == 1 && interface.minor == 0)
			return true;
	return false;
}
// Each declared interface at its registered version, with the interfaces it
// needs; an unknown optional interface is ignored, as on DE10. Sets the
// lowest fes.computer minor the declared interfaces need.
inline Error CheckDe25DeclaredInterfaces(const CoreDescriptor& descriptor, std::uint16_t* needed_minor)
{
	using namespace generated;
	const bool static_profile = descriptor.target.programming_profile == "de25-linux-static-computer-v1";
	const auto differ = [] {
		return Error{ErrorCode::unsupported_interface, "DE25 standard computer interfaces differ", "compatibility"};
	};
	for (std::size_t i = 0; i < descriptor.interfaces.size(); ++i)
		for (std::size_t j = 0; j < i; ++j)
			if (descriptor.interfaces[i].id == descriptor.interfaces[j].id) return differ();
	const bool key_events = De25Declares(descriptor, FesComputerInterfaceKeyboardEventsID);
	// The NDS loader owns the dedicated game-card and backup ports.
	// Only the standard GP shell and its window are present alongside it.
	const bool nds = DeclaresDe25NdsLoader(descriptor);
	if (De25Declares(descriptor, kDe25NdsLoaderInterfaceID) != nds)
		return differ();
	// CPU HDMI needs the optional native capture declaration to present
	// both DS panels and locate the pen. The DS has no direct video path.
	if (nds && (key_events || !De25Declares(descriptor, kDe25RawCaptureInterfaceID))) return differ();
	std::uint16_t abi_minor = key_events ? 1 : 0;
	bool static_bus = false;
	for (const auto& interface : descriptor.interfaces) {
		const auto matches = [&interface](const De25StandardInterface& contract) {
			return interface.required == contract.required && interface.major == contract.major &&
				interface.minor == contract.minor;
		};
		if (interface.id == FesComputerInterfaceKeyboardEventsID) {
			if (!matches({FesComputerInterfaceKeyboardEventsID, 1, 0})) return differ();
			continue;
		}
		if (interface.id == kDe25StaticBusInterfaceID) {
			if (!static_profile || !matches({kDe25StaticBusInterfaceID, 2, 0, false})) return differ();
			static_bus = true;
			continue;
		}
		if (interface.id == kDe25NativeCaptureInterfaceID) {
			if (static_profile || !matches({kDe25NativeCaptureInterfaceID, 1, 0, false}) ||
				!De25Declares(descriptor, FesComputerInterfacePc386MachineID)) return differ();
			continue;
		}
		if (interface.id == kDe25RawCaptureInterfaceID) {
			if (static_profile || !matches({kDe25RawCaptureInterfaceID, 1, 0, false}) ||
				!DeclaresDe25HpsWindow(descriptor)) return differ();
			continue;
		}
		const De25StandardInterface* shell = nullptr;
		for (const auto& candidate : kDe25StandardShell)
			if (interface.id == candidate.id) shell = &candidate;
		if (shell) {
			if (!matches(*shell) || (key_events && interface.id == FesComputerInterfaceKeyboardHidID))
				return differ();
			continue;
		}
		const De25MachineInterface* const machine = FindDe25MachineInterface(interface.id);
		if (!machine) {
			if (interface.required) return differ();
			continue;
		}
		if (nds && interface.id != kDe25NdsLoaderInterfaceID && interface.id != kDe25HpsWindowInterfaceID &&
			interface.id != FesComputerInterfaceMemoryHpsDdrID) return differ();
		if (!matches(machine->contract)) return differ();
		for (const char* needed : machine->extends)
			if (needed && !De25Declares(descriptor, needed)) return differ();
		if (machine->abi_minor > abi_minor) abi_minor = machine->abi_minor;
	}
	// What the shared driver refuses at identity is refused here, before
	// programming: one medium per unit, and persistence words exactly when one
	// machine layout names them.
	struct MediaUnit { const char* id; std::uint32_t unit; };
	const MediaUnit units[] = {
		{FesComputerInterfaceMediaSpectrumTapeID, FesComputerSpectrumTapeUnit},
		{FesComputerInterfaceMediaSpectrumDiskID, FesComputerSpectrumDiskUnit},
		{FesComputerInterfaceMediaZx81TapeID, FesComputerZx81TapeUnit},
		{FesComputerInterfaceMediaC64DiskID, FesComputerC64DiskUnit},
		{FesComputerInterfaceMediaC64TapeID, FesComputerC64TapeUnit},
		{FesComputerInterfaceMediaPcxtFloppyID, FesComputerPcxtFloppyUnit},
		{FesComputerInterfaceMediaAtariStFloppyID, FesComputerAtariStFloppyUnit},
	};
	for (std::size_t i = 0; i < sizeof(units) / sizeof(units[0]); ++i)
		for (std::size_t j = 0; j < i; ++j)
			if (units[i].unit == units[j].unit && De25Declares(descriptor, units[i].id) &&
				De25Declares(descriptor, units[j].id)) return differ();
	const int layouts = De25Declares(descriptor, FesComputerInterfacePcxtMachineID) +
		De25Declares(descriptor, FesComputerInterfacePc386MachineID) +
		De25Declares(descriptor, FesComputerInterfaceMachineModelID);
	if (layouts > 1 || De25Declares(descriptor, FesComputerInterfacePersistenceWordsID) != (layouts == 1))
		return differ();
	if (static_profile && !static_bus) return differ();
	*needed_minor = abi_minor;
	return {};
}
// A standard machine uses the shared computer ABI and a kernel-owned session
// allocation. Its profile never grants the Cyclone V reserved DDR window. A
// machine with firmware is format 3: the payload is the unmodified bitstream
// and the sealed ROM requirement names the image its upload endpoint takes.
// The machine is whatever the shell and machine interfaces it declares make
// it; an unknown optional interface is ignored, as on DE10.
inline Error CheckDe25StandardComputerContract(const CoreDescriptor& descriptor)
{
	using namespace generated;
	const bool static_profile = descriptor.target.programming_profile == "de25-linux-static-computer-v1";
	if (descriptor.target.platform != kDe25NanoProgrammingPlatform ||
		descriptor.target.device != kDe25NanoProgrammingDevice ||
		(descriptor.target.programming_profile != "de25-linux-computer-v1" &&
		 !(static_profile && De25StaticEnabled())))
		return {ErrorCode::unsupported_target, "DE25 standard computer target/profile differs", "compatibility"};
	std::uint16_t abi_minor = 0;
	const Error declared = CheckDe25DeclaredInterfaces(descriptor, &abi_minor);
	if (!declared.ok()) return declared;
	const auto differ = [] {
		return Error{ErrorCode::unsupported_interface, "DE25 standard computer interfaces differ", "compatibility"};
	};
	const bool key_events = De25Declares(descriptor, FesComputerInterfaceKeyboardEventsID);
	// Every shell interface but the gamepad ports, with one keyboard.
	for (const auto& candidate : kDe25StandardShell) {
		if (std::string(candidate.id) == FesComputerInterfaceGamepadPortsID) continue;
		if (key_events && std::string(candidate.id) == FesComputerInterfaceKeyboardHidID) continue;
		if (!De25Declares(descriptor, candidate.id)) return differ();
	}
	// A disk unit needs a controller that names its image format. Two belong
	// only to a machine whose model setting chooses between them. The static
	// profile's bus is the ZX81 cassette machine's.
	const bool plus3 = De25Declares(descriptor, kDe25SpectrumDiskPlus3InterfaceID);
	const bool trdos = De25Declares(descriptor, kDe25SpectrumDiskTrdosInterfaceID);
	if (De25Declares(descriptor, FesComputerInterfaceMediaSpectrumDiskID) && !plus3 && !trdos) return differ();
	if (plus3 && trdos && !De25Declares(descriptor, FesComputerInterfaceMachineModelID)) return differ();
	if (static_profile && !De25Declares(descriptor, FesComputerInterfaceMediaZx81TapeID)) return differ();
	const bool firmware = DeclaresFirmwareUpload(descriptor);
	const bool format_ok = static_profile ? descriptor.format == 5u :
		firmware ? descriptor.format == 3u :
		(descriptor.format == 2u || descriptor.format == 6u);
	if (!format_ok || descriptor.core.id.empty() ||
		!descriptor.core.system.empty() || descriptor.abi.id != FesComputerABIID ||
		descriptor.abi.major != 1 || descriptor.abi.minor < abi_minor ||
		descriptor.abi.minor > FesComputerABIMinor)
		return {ErrorCode::unsupported_abi, "DE25 standard profile requires a supported computer contract", "compatibility"};
	if (firmware && (descriptor.rom.role != "firmware" || descriptor.rom.source_size > FesFirmwareUploadMaxBytes))
		return {ErrorCode::unsupported_abi, "DE25 machine firmware differs from its upload endpoint", "compatibility"};
	std::array<std::uint32_t,4> words{};
	return De25BuildWords(descriptor.build.id, &words);
}
// A MiSTer core behind fes.mister-shell 1.x declares the shell's interfaces,
// all required, and a mister.<name> identity. fes.gamepad is the core's
// joysticks 0 and 1, which the shell driver maps from its jn line. From 1.3
// upward the shell owns an HPS DDR capture window (`fes.fabric.de25-hps-window`,
// `fes.memory.hps-ddr`, and optional `fes.capture.de25-native`). A core that
// loads files also declares the media blob and its stream, both required, and
// one that reads hps_io's PS/2 keyboard declares fes.keyboard.hid, required.
// An arcade core that leaves its picture's turn to the game's MRA declares
// kArcadeRotationInterfaceID, required.
constexpr const char* kArcadeRotationInterfaceID = "fes.arcade.rotation";
// A core that reads hps_io's analog sticks, or names a pad's L2, R2, L3, R3 or
// right stick in its jn line, declares kGamepadAnalogInterfaceID, required:
// its pads then arrive as snapshots with sticks.
constexpr const char* kGamepadAnalogInterfaceID = "fes.gamepad.analog";
inline Error CheckDe25MisterShellContract(const CoreDescriptor& descriptor)
{
	using namespace generated;
	static const struct { const char* id; std::uint16_t major, minor; } shell[] = {
		{"fes.audio.pcm-s16-stereo-48k", 1, 0}, {"fes.fabric.de25-scanout", 1, 3},
		{"fes.fabric.video.display-plane", 1, 0}, {"fes.gamepad", 1, 0}, {"fes.video.fixed-720p60", 1, 0},
		{"fes.video.session-display", 1, 0}};
	static const struct { const char* id; std::uint16_t major, minor; } window_ifaces[] = {
		{"fes.fabric.de25-hps-window", 1, 0}, {"fes.memory.hps-ddr", 1, 0}};
	static const struct { const char* id; std::uint16_t major, minor; } media[] = {
		{FesSimpleComputerInterfaceMediaBlobID, 1, 0}, {FesSimpleComputerInterfaceMediaBlobStreamID, 1, 0}};
	if (descriptor.target.platform != kDe25NanoProgrammingPlatform ||
		descriptor.target.device != kDe25NanoProgrammingDevice ||
		descriptor.target.programming_profile != "de25-mister-shell-v1")
		return {ErrorCode::unsupported_target, "DE25 MiSTer shell target/profile differs", "compatibility"};
	if ((descriptor.format != 2 && descriptor.format != 6) || descriptor.core.id.compare(0, 7, "mister.") != 0 ||
		descriptor.core.id.size() == 7 || !descriptor.core.system.empty() ||
		descriptor.abi.id != FesMisterShellABIID || descriptor.abi.major != FesMisterShellABIMajor ||
		descriptor.abi.minor > FesMisterShellABIMinor)
		return {ErrorCode::unsupported_abi, "DE25 MiSTer shell profile requires the fes.mister-shell contract", "compatibility"};
	auto declares = [&](const char* id, std::uint16_t major, std::uint16_t minor, bool required = true) {
		for (const auto& interface : descriptor.interfaces)
			if (interface.id == id && interface.required == required &&
				interface.major == major && interface.minor == minor)
				return true;
		return false;
	};
	const std::size_t files = declares(media[0].id, 1, 0) ? sizeof media / sizeof media[0] : 0;
	const std::size_t window = descriptor.abi.minor >= 3 ? sizeof window_ifaces / sizeof window_ifaces[0] : 0;
	const std::size_t capture = (descriptor.abi.minor >= 3 && declares(kDe25RawCaptureInterfaceID, 1, 0, false)) ? 1 : 0;
	const std::size_t keyboard = declares(FesComputerInterfaceKeyboardHidID, 1, 0) ? 1 : 0;
	const std::size_t turn = declares(kArcadeRotationInterfaceID, 1, 0) ? 1 : 0;
	const std::size_t sticks = declares(kGamepadAnalogInterfaceID, 1, 0) ? 1 : 0;
	if (descriptor.interfaces.size() !=
		sizeof shell / sizeof shell[0] + files + window + capture + keyboard + turn + sticks)
		return {ErrorCode::unsupported_interface, "DE25 MiSTer shell interfaces differ", "compatibility"};
	for (const auto& expected : shell)
		if (!declares(expected.id, expected.major, expected.minor))
			return {ErrorCode::unsupported_interface, "DE25 MiSTer shell interfaces differ", "compatibility"};
	if (descriptor.abi.minor >= 3)
		for (const auto& expected : window_ifaces)
			if (!declares(expected.id, expected.major, expected.minor))
				return {ErrorCode::unsupported_interface, "DE25 MiSTer shell interfaces differ", "compatibility"};
	for (std::size_t index = 0; index < files; ++index)
		if (!declares(media[index].id, media[index].major, media[index].minor))
			return {ErrorCode::unsupported_interface, "DE25 MiSTer shell interfaces differ", "compatibility"};
	std::array<std::uint32_t,4> words{};
	return De25BuildWords(descriptor.build.id, &words);
}
// The selected BRAM driver implements this exact contract. This is shared by
// package preflight and live identity admission, not a programming profile table.
inline Error CheckDe25ComputerContract(const CoreDescriptor& descriptor)
{
	using namespace generated;
	if ((descriptor.format != 2 && descriptor.format != 6) || descriptor.core.id.empty() || !descriptor.core.system.empty() ||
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
// Shared Format 6 slot-vs-storage cross-check for fes.core 2.0.
inline Error CheckCoreV2Slots(const CoreDescriptor& descriptor, bool has_rom_load,
	bool has_removable, bool has_block)
{
	std::uint64_t media_units = 0;
	std::uint64_t fw_rom_load_units = 0;
	if (descriptor.has_media) {
		for (const auto& slot : descriptor.media.slots) {
			if (slot.transport == "rom-load" && !has_rom_load)
				return {ErrorCode::unsupported_interface, "media slot rom-load requires fes.storage.rom-load", "compatibility"};
			if (slot.transport == "removable" && !has_removable)
				return {ErrorCode::unsupported_interface, "media slot removable requires fes.storage.removable", "compatibility"};
			if (slot.transport == "block" && !has_block)
				return {ErrorCode::unsupported_interface, "media slot block requires fes.storage.block", "compatibility"};
			if (slot.target_index < 64) {
				const std::uint64_t bit = std::uint64_t(1) << slot.target_index;
				if ((media_units & bit) != 0)
					return {ErrorCode::invalid_request, "duplicate fes.core media slot target_index", "compatibility"};
				media_units |= bit;
			}
		}
	}
	if (descriptor.has_firmware) {
		for (const auto& slot : descriptor.firmware.slots) {
			if (slot.delivery != "rom-load") continue;
			if (!has_rom_load)
				return {ErrorCode::unsupported_interface, "firmware slot rom-load requires fes.storage.rom-load", "compatibility"};
			for (const auto& file : slot.files) {
				if (file.target_index < 64) {
					const std::uint64_t bit = std::uint64_t(1) << file.target_index;
					if ((media_units & bit) != 0 || (fw_rom_load_units & bit) != 0)
						return {ErrorCode::invalid_request, "firmware rom-load target_index collides with media slot", "compatibility"};
					fw_rom_load_units |= bit;
				}
			}
		}
	}
	return {};
}
// Unified native core ABI (fes.core 2.0) on DE25 profile.
inline Error CheckDe25CoreV2Contract(const CoreDescriptor& descriptor)
{
	using namespace generated;
	if (descriptor.target.platform != kDe25NanoProgrammingPlatform ||
		descriptor.target.device != kDe25NanoProgrammingDevice ||
		descriptor.target.programming_profile != "de25-core-v2")
		return {ErrorCode::unsupported_target, "DE25 fes.core 2.0 target/profile differs", "compatibility"};
	if ((descriptor.format != 2 && descriptor.format != 6) || descriptor.core.id.empty() ||
		!descriptor.core.system.empty() || descriptor.abi.id != FesCoreABIID ||
		descriptor.abi.major != FesCoreABIMajor || descriptor.abi.minor > FesCoreABIMinor)
		return {ErrorCode::unsupported_abi, "DE25 fes.core 2.0 requires format 2 or 6 and fes.core 2.0 ABI", "compatibility"};
	auto has = [&](const char* id, std::uint16_t major, std::uint16_t minor, bool required = true) {
		for (const auto& interface : descriptor.interfaces)
			if (interface.id == id && interface.required == required &&
				interface.major == major && interface.minor == minor)
				return true;
		return false;
	};
	bool scanout = false, overlay = false, blitter = false, hps_ddr = false;
	bool audio = false, host_pcm = false;
	bool rom_load = false, removable = false, block = false;
	bool display_plane = false, de25_scanout = false, hps_window = false;
	for (std::size_t i = 0; i < descriptor.interfaces.size(); ++i)
		for (std::size_t j = 0; j < i; ++j)
			if (descriptor.interfaces[i].id == descriptor.interfaces[j].id)
				return {ErrorCode::unsupported_interface, "duplicate fes.core 2.0 interface", "compatibility"};
	for (const auto& iface : descriptor.interfaces) {
		const bool exact10 = iface.major == 1 && iface.minor == 0;
		if (iface.id == FesCoreInterfaceVideoScanoutID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.video.scanout must be required 1.0", "compatibility"};
			scanout = true;
		} else if (iface.id == FesCoreInterfaceVideoOverlayID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.video.overlay must be required 1.0", "compatibility"};
			overlay = true;
		} else if (iface.id == FesCoreInterfaceVideoBlitterID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.video.blitter must be required 1.0", "compatibility"};
			blitter = true;
		} else if (iface.id == FesCoreInterfaceMemoryHpsDdrID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.memory.hps-ddr must be required 1.0", "compatibility"};
			hps_ddr = true;
		} else if (iface.id == FesCoreInterfaceAudioPcmS16Stereo48kID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.audio.pcm-s16-stereo-48k must be required 1.0", "compatibility"};
			audio = true;
		} else if (iface.id == FesCoreInterfaceAudioHostPcmID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.audio.host-pcm must be required 1.0", "compatibility"};
			host_pcm = true;
		} else if (iface.id == FesCoreInterfaceInputGamepadID ||
			iface.id == FesCoreInterfaceInputKeypadID ||
			iface.id == FesCoreInterfaceInputKeyboardID ||
			iface.id == FesCoreInterfaceInputPointerID ||
			iface.id == FesCoreInterfacePersistStateID ||
			iface.id == FesCoreInterfaceRtcWallClockID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.core 2.0 operational interface must be required 1.0", "compatibility"};
		} else if (iface.id == FesCoreInterfaceStorageRomLoadID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.storage.rom-load must be required 1.0", "compatibility"};
			rom_load = true;
		} else if (iface.id == FesCoreInterfaceStorageRemovableID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.storage.removable must be required 1.0", "compatibility"};
			removable = true;
		} else if (iface.id == FesCoreInterfaceStorageBlockID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "fes.storage.block must be required 1.0", "compatibility"};
			block = true;
		} else if (iface.id == "fes.fabric.video.display-plane") {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "display-plane must be required 1.0", "compatibility"};
			display_plane = true;
		} else if (iface.id == "fes.fabric.de25-scanout") {
			if (!iface.required || iface.major != 1 || iface.minor != 3) return {ErrorCode::unsupported_interface, "de25-scanout must be required 1.3", "compatibility"};
			de25_scanout = true;
		} else if (iface.id == kDe25HpsWindowInterfaceID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "de25-hps-window must be required 1.0", "compatibility"};
			hps_window = true;
		} else if (iface.id == kDe25CoherentArenaInterfaceID) {
			if (!iface.required || !exact10) return {ErrorCode::unsupported_interface, "de25-coherent-arena must be required 1.0", "compatibility"};
		} else if (iface.id == kDe25RawCaptureInterfaceID) {
			if (iface.required || !exact10) return {ErrorCode::unsupported_interface, "de25-native capture must be optional 1.0", "compatibility"};
		} else if (iface.required) {
			return {ErrorCode::unsupported_interface, "required fes.core 2.0 interface is unsupported", "compatibility"};
		}
	}
	if (!scanout)
		return {ErrorCode::unsupported_interface, "fes.core 2.0 requires fes.video.scanout", "compatibility"};
	if (overlay && (!display_plane || !de25_scanout))
		return {ErrorCode::unsupported_interface, "fes.video.overlay requires display-plane 1.0 and de25-scanout 1.3", "compatibility"};
	if (blitter && !overlay)
		return {ErrorCode::unsupported_interface, "fes.video.blitter requires fes.video.overlay", "compatibility"};
	if (host_pcm && !audio)
		return {ErrorCode::unsupported_interface, "fes.audio.host-pcm requires fes.audio.pcm-s16-stereo-48k", "compatibility"};
	if (hps_ddr != hps_window)
		return {ErrorCode::unsupported_interface, "fes.memory.hps-ddr and fes.fabric.de25-hps-window must be declared together", "compatibility"};
	if (block && !hps_ddr)
		return {ErrorCode::unsupported_interface, "fes.storage.block requires fes.memory.hps-ddr", "compatibility"};
	if (has(kDe25RawCaptureInterfaceID, 1, 0, false) && !hps_window)
		return {ErrorCode::unsupported_interface, "de25-native capture requires fes.fabric.de25-hps-window", "compatibility"};
	Error slots = CheckCoreV2Slots(descriptor, rom_load, removable, block);
	if (!slots.ok()) return slots;
	std::array<std::uint32_t,4> words{};
	return De25BuildWords(descriptor.build.id, &words);
}
} }
