// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "native/artifacts.hpp"
#include "native/platform.hpp"
#include "native/generated/fes_computer.hpp"

#include <cstdint>
#include <string>
#include <vector>

namespace mister {
namespace native {

using CoreMetadata = mister::CoreMetadata;
using CoreTarget = mister::CoreTarget;
using CorePayload = mister::CorePayload;
using VersionedContract = mister::VersionedContract;
using CoreInterface = mister::CoreInterface;
using CoreBuild = mister::CoreBuild;
using CoreDescriptor = mister::CoreDescriptor;

// Manifest-only optional slot bus of fes.computer 1.0 shells. It grants no
// capability bit; multi-slot composition admission is its only consumer.
constexpr const char* kApple2ExpansionBusID = "fes.expansion.apple2-bus";
constexpr const char* kApple2ExpansionMapID = "fes.apple2-bus.slots/1";
constexpr const char* kC64ExpansionBusID = "fes.expansion.c64-bus";
constexpr const char* kC64ExpansionMapID = "fes.c64-bus.sockets/1";
constexpr const char* kAtariStExpansionBusID = "fes.expansion.atari-st-bus";
constexpr const char* kAtariStExpansionMapID = "fes.atari-st-bus.socket/1";
constexpr const char* kSpectrumExpansionBusID = "fes.expansion.spectrum-bus";
constexpr const char* kSpectrumExpansionMapID = "fes.spectrum-bus.sockets/2";
// The shared plane behind fes.video.session-display 1.0 (FesDisplayPlaneMajor
// and Minor). A session-display package declares it required, so software
// without the premultiplied plane refuses the package before programming. It
// grants no capability bit.
constexpr const char* kDisplayPlaneInterfaceID = "fes.fabric.video.display-plane";

struct OpenedCorePackage {
	CoreDescriptor descriptor;
	std::string manifest_bytes;
	Artifact payload;
	Artifact rom_map;
	Artifact persona;
	std::string package_id;
};

Error OpenCorePackage(const std::string& directory,
	const std::string& expected_id, OpenedCorePackage* result);
Error OpenCorePackage(const std::vector<std::string>& trusted_roots,
	const std::string& directory, const std::string& expected_id,
	OpenedCorePackage* result);
// Hash a retained regular artifact after checking its current size.
Error HashOpenedArtifact(const Artifact&, std::string* digest);
Error RecheckCorePackage(const OpenedCorePackage& package);
// A DE25 format-3 package whose firmware is uploaded at launch seals a
// five-key `gp-firmware-upload-v1` map: no destinations, only the device, the
// unmodified payload's digest and the source size its manifest declares.
constexpr const char* kFirmwareUploadMapEncoding = "gp-firmware-upload-v1";
Error CheckFirmwareUploadMap(const OpenedCorePackage& package);
Error CheckCoreCompatibility(const CoreDescriptor& descriptor,
	NativePlatform platform = NativePlatform::de10_nano);
// Whether a fes.computer interface declaration is at the version this runtime
// implements: 1.0, except fes.media.spectrum-tape, whose PZX deck is 2.0.
inline bool ComputerInterfaceCurrent(const CoreInterface& interface)
{
	if (interface.id == generated::FesComputerInterfaceMediaSpectrumTapeID)
		return interface.major == generated::FesComputerInterfaceMediaSpectrumTapeMajor &&
			interface.minor == generated::FesComputerInterfaceMediaSpectrumTapeMinor;
	return interface.major == 1 && interface.minor == 0;
}
// A Coleco shell is one that declares the Coleco CPU bus, whatever its core
// id. Format 2 is the ROM-less shell. Format 4 links the BIOS and cartridge.
inline bool ColecoVideoShell(const CoreDescriptor& descriptor)
{
	bool bus = false;
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == "fes.expansion.coleco-bus") bus = true;
	if (!bus) return false;
	if (descriptor.format == 2) return true;
	// The linked shell carries the BIOS and one 16 KiB cartridge.
	return descriptor.format == 4 && descriptor.roms.size() == 2 &&
		descriptor.roms[0].role == "firmware" && descriptor.roms[0].source_size == 8192 &&
		descriptor.roms[1].role == "cartridge" && descriptor.roms[1].source_size == 16384;
}
Error CorePersistenceLayout(const CoreDescriptor&, VersionedContract*);

} // namespace native
} // namespace mister
