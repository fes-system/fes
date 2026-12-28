// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_hdmi_pr_shell_session.hpp"

#include "native/artifacts.hpp"
#include "native/de25_core_contract.hpp"
#include "native/de25_hps_window.hpp"
#include "native/fes_gp.hpp"
#include "native/generated/de25_nano_programming.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_pc386_mpu401.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/hardware.hpp"
#include "native/linux/de25_menu.hpp"
#include "native/linux/menu_window.hpp"

#include <algorithm>
#include <array>
#include <cstring>
#include <ctime>
#include <functional>

namespace mister {
namespace native {
namespace {

constexpr std::uint32_t kIdlePersonaId = 0xc0030001u;
constexpr std::uint16_t kSupportedAbiMajor = 1u;

struct CapInterfaceSpec {
	std::uint32_t mask;
	const char* id;
	std::uint16_t major;
	std::uint16_t minor;
};

Error SessionFailure(ErrorCode code, const std::string& message, const char* phase)
{
	return {code, message, phase};
}

std::string LowerHex8(std::uint32_t value)
{
	static const char kHex[] = "0123456789abcdef";
	std::string out(8, '0');
	for (int i = 0; i < 8; ++i) {
		out[7 - static_cast<std::size_t>(i)] = kHex[value & 0xfu];
		value >>= 4;
	}
	return out;
}

std::string DecodeBuildIdWords(const std::uint16_t* words)
{
	static const char kHex[] = "0123456789abcdef";
	std::string out;
	out.reserve(32);
	for (int i = 0; i < 8; ++i) {
		const std::uint16_t word = words[i];
		for (unsigned shift : {0u, 8u}) {
			const unsigned byte = (word >> shift) & 0xffu;
			out.push_back(kHex[byte >> 4]);
			out.push_back(kHex[byte & 0x0fu]);
		}
	}
	return out;
}

std::string PersonaSystemName(const De25HdmiPrShellPersona& persona)
{
	if (persona.core_id == "fes.zx81") return "zx81";
	if (persona.core_id == "fes.pc386") return "pc386";
	if (persona.core_id == "fes.pong") return "pong";
	if (persona.core_id == "fes.riscv") return "riscv";
	if (persona.core_id == "fes.spectrum") return "spectrum";
	if (persona.core_id == "fes.c64") return "c64";
	if (persona.core_id == "fes.pcxt-dos") return "pcxt-dos";
	if (persona.core_id == "fes.atari-st") return "atari-st";
	if (persona.core_id == "fes.apple2") return "apple2";
	if (persona.core_id == "fes.pc286") return "pc286";
	if (persona.core_id == "fes.sg1000") return "sg1000";
	if (persona.core_id == "fes.coleco") return "coleco";
	if (persona.core_id == "fes.sms") return "sms";
	return persona.id;
}

bool IsUnsupportedGpOpcodeError(const Error& error)
{
	return error.message == "FES GP command rejected with response " +
		std::to_string(generated::FesComputerErrorInvalidOpcode);
}

Error ProbeFirmwareUploadBytes(FesGp& gp, std::uint64_t deadline, std::uint32_t* out_bytes)
{
	using namespace generated;
	*out_bytes = 0;
	std::uint16_t lo = 0;
	Error error = gp.Exchange(FesFirmwareUploadOpcodeInfo, FesFirmwareUploadInfoBytesLow, 0, deadline, &lo);
	if (!error.ok()) {
		if (IsUnsupportedGpOpcodeError(error)) return {};
		return {error.code, error.message, "firmware"};
	}
	std::uint16_t hi = 0;
	error = gp.Exchange(FesFirmwareUploadOpcodeInfo, FesFirmwareUploadInfoBytesHigh, 0, deadline, &hi);
	if (!error.ok()) return {error.code, error.message, "firmware"};
	const std::uint32_t bytes = static_cast<std::uint32_t>(lo) | (static_cast<std::uint32_t>(hi) << 16);
	if (bytes == 0 || bytes > FesFirmwareUploadMaxBytes) {
		return SessionFailure(ErrorCode::core_mismatch, "invalid live firmware upload endpoint", "firmware");
	}
	*out_bytes = bytes;
	return {};
}

Error PrepareFirmwareSnapshot(const std::string& path, std::uint32_t expected_bytes,
	Clock& clock, std::uint64_t deadline, ComputerMediaSnapshot* out)
{
	if (expected_bytes == 0) {
		if (!path.empty()) {
			return SessionFailure(ErrorCode::invalid_request,
				"PR persona does not accept firmware_path", "firmware");
		}
		return {};
	}
	if (path.empty()) {
		return SessionFailure(ErrorCode::invalid_request,
			"PR persona requires firmware_path", "firmware");
	}
	const Error err = out->Prepare(path, expected_bytes, expected_bytes, clock, deadline);
	if (!err.ok()) {
		return {ErrorCode::invalid_request,
			"firmware source cannot be admitted at its declared size: " + err.message, "firmware"};
	}
	return {};
}

Error SendRawFirmwareOverGp(FesGp& gp, const ComputerMediaSnapshot& image,
	Clock& clock, std::uint64_t deadline)
{
	using namespace generated;
	auto read_info = [&](std::uint32_t* bytes_out, std::uint16_t* state_out, std::uint32_t* recv_out) -> Error {
		std::uint16_t words[FesFirmwareUploadInfoReceivedHigh + 1] = {};
		for (std::uint8_t field = 0; field <= FesFirmwareUploadInfoReceivedHigh; ++field) {
			const Error err = gp.Exchange(FesFirmwareUploadOpcodeInfo, field, 0, deadline, &words[field]);
			if (!err.ok()) return {err.code, err.message, "firmware"};
		}
		*bytes_out = words[FesFirmwareUploadInfoBytesLow] |
			(static_cast<std::uint32_t>(words[FesFirmwareUploadInfoBytesHigh]) << 16);
		*state_out = words[FesFirmwareUploadInfoState];
		*recv_out = words[FesFirmwareUploadInfoReceivedLow] |
			(static_cast<std::uint32_t>(words[FesFirmwareUploadInfoReceivedHigh]) << 16);
		return {};
	};
	std::uint32_t fw_bytes = 0, received = 0;
	std::uint16_t state = 0;
	Error error = read_info(&fw_bytes, &state, &received);
	if (!error.ok()) return error;
	if (fw_bytes != image.size()) {
		return {ErrorCode::core_mismatch, "firmware size differs from the core's upload endpoint",
			"firmware", std::to_string(fw_bytes) + " bytes", std::to_string(image.size()) + " bytes"};
	}
	if (state == FesFirmwareUploadStateReady) return {};
	const std::uint16_t header[] = {
		static_cast<std::uint16_t>(image.size()),
		static_cast<std::uint16_t>(image.size() >> 16),
		static_cast<std::uint16_t>(image.crc32()),
		static_cast<std::uint16_t>(image.crc32() >> 16),
	};
	std::uint16_t resp = 0;
	for (std::uint8_t word = 0; word < 4 && error.ok(); ++word) {
		error = gp.Exchange(FesFirmwareUploadOpcodeBegin, word, header[word], deadline, &resp);
	}
	std::array<std::uint8_t, 512> bytes = {};
	for (std::uint32_t offset = 0; offset < image.size() && error.ok();) {
		const auto length = std::min<std::uint32_t>(bytes.size(), image.size() - offset);
		error = image.Read(offset, bytes.data(), length, clock, deadline);
		for (std::uint32_t byte = 0; byte < length && error.ok(); byte += 2) {
			const std::uint16_t word = static_cast<std::uint16_t>(bytes[byte] |
				(byte + 1 < length ? static_cast<std::uint16_t>(bytes[byte + 1]) << 8 : 0));
			error = gp.Exchange(FesFirmwareUploadOpcodeData,
				static_cast<std::uint8_t>((offset + byte) / 2), word, deadline, &resp);
		}
		offset += length;
	}
	if (error.ok()) {
		error = gp.Exchange(FesFirmwareUploadOpcodeCommit, 0, 0, deadline, &resp);
	}
	if (error.ok()) error = read_info(&fw_bytes, &state, &received);
	if (!error.ok()) return {error.code, error.message, "firmware"};
	if (state != FesFirmwareUploadStateReady || received != image.size()) {
		return SessionFailure(ErrorCode::io_failed, "firmware image is not ready after commit", "firmware");
	}
	return {};
}

void AppendInterfacesFromCaps(std::uint32_t caps, const CapInterfaceSpec* table,
	std::size_t count, std::vector<CoreInterface>* out)
{
	for (std::size_t i = 0; i < count; ++i) {
		if (caps & table[i].mask) {
			out->push_back({table[i].id, table[i].major, table[i].minor, true});
		}
	}
}

void AppendUniqueInterface(std::vector<CoreInterface>* out, const CoreInterface& iface)
{
	const bool exists = std::any_of(out->begin(), out->end(),
		[&](const CoreInterface& item) {
			return item.id == iface.id &&
				item.major == iface.major &&
				item.minor == iface.minor;
		});
	if (!exists) out->push_back(iface);
}

Error ZeroPc386GuestMemory(DiskWindow& disk_window)
{
	constexpr std::uint64_t kGuestRamOffset = 0x04000000u;
	constexpr std::uint64_t kGuestRamBytes = 32u << 20;
	constexpr std::uint64_t kVramOffset = 0x00800000u;
	constexpr std::uint64_t kVramBytes = 256u << 10;
	constexpr std::uint64_t kMpuCtlOffset = generated::FesPc386Mpu401WindowOffset;
	constexpr std::uint64_t kMpuCtlBytes = generated::FesPc386Mpu401ControlBytes;
	constexpr std::size_t kGrant = 4u << 20;
	const struct {
		std::uint64_t offset;
		std::uint64_t bytes;
	} kRegions[] = {
		{kGuestRamOffset, kGuestRamBytes},
		{kVramOffset, kVramBytes},
		{kMpuCtlOffset, kMpuCtlBytes},
	};
	for (const auto& region : kRegions) {
		for (std::uint64_t at = 0; at < region.bytes; at += kGrant) {
			const std::size_t span = static_cast<std::size_t>(
				std::min<std::uint64_t>(kGrant, region.bytes - at));
			Error err = disk_window.Access(region.offset + at, span,
				[span](unsigned char* window) {
					std::memset(window, 0, span);
					return Error{};
				});
			if (!err.ok()) return err;
		}
	}
	return {};
}

} // namespace

Error PrevalidateDe25PrPersonaFirmware(const De25HdmiPrShellPersona& persona,
	const std::string& firmware_path, Clock& clock, std::uint64_t deadline,
	ComputerMediaSnapshot* out_snapshot)
{
	if (persona.id == "idle" || persona.hardware_id == kIdlePersonaId) {
		if (!firmware_path.empty()) {
			return SessionFailure(ErrorCode::invalid_request,
				"idle persona cannot accept firmware_path", "admission");
		}
		return {};
	}
	const std::uint32_t required_firmware_bytes =
		(persona.core_id == "fes.spectrum") ? 16384u :
		(persona.core_id == "fes.c64") ? 36864u :
		(persona.core_id == "fes.pcxt-dos") ? 73728u :
		(persona.core_id == "fes.atari-st") ? 196608u :
		(persona.core_id == "fes.apple2") ? 16384u : 0u;
	if (required_firmware_bytes > 0) {
		if (firmware_path.empty()) {
			return SessionFailure(ErrorCode::invalid_request,
				"PR persona requires firmware_path", "firmware");
		}
		if (firmware_path[0] != '/') {
			return SessionFailure(ErrorCode::invalid_request,
				"firmware_path must be an absolute path", "firmware");
		}
		ComputerMediaSnapshot local_snapshot;
		ComputerMediaSnapshot* target_snapshot = out_snapshot ? out_snapshot : &local_snapshot;
		const Error err = target_snapshot->Prepare(
			firmware_path, required_firmware_bytes, required_firmware_bytes, clock, deadline);
		if (!err.ok()) {
			return {ErrorCode::invalid_request,
				"firmware source cannot be admitted at its declared size: " + err.message, "firmware"};
		}
		return {};
	}
	if (!firmware_path.empty()) {
		if (firmware_path[0] != '/') {
			return SessionFailure(ErrorCode::invalid_request,
				"firmware_path must be an absolute path", "firmware");
		}
		ComputerMediaSnapshot local_snapshot;
		ComputerMediaSnapshot* target_snapshot = out_snapshot ? out_snapshot : &local_snapshot;
		const Error err = target_snapshot->Prepare(
			firmware_path, 1u, generated::FesFirmwareUploadMaxBytes, clock, deadline);
		if (!err.ok()) {
			return {ErrorCode::invalid_request,
				"firmware source cannot be admitted: " + err.message, "firmware"};
		}
	}
	return {};
}

Error DiscoverDe25PrPersonaDescriptor(FesGp& gp, const De25HdmiPrShellPersona& persona,
	bool window_open, std::uint64_t deadline, CoreDescriptor* out_descriptor,
	std::uint32_t* out_caps, std::uint32_t* out_firmware_bytes)
{
	using namespace generated;
	if (!out_descriptor)
		return SessionFailure(ErrorCode::invalid_request, "missing descriptor output", "admission");
	if (out_caps) *out_caps = 0;
	if (out_firmware_bytes) *out_firmware_bytes = 0;

	gp.BeginSession();
	std::array<std::uint16_t, FesGpIdentityWordCount> words{};
	for (std::uint8_t i = 0; i < FesGpIdentityWordCount; ++i) {
		Error error = gp.Exchange(FesGpOpcodeIdentity, i, 0, deadline, &words[i]);
		if (!error.ok()) return error;
	}
	if (words[FesGpIdentityMagic0Index] != FesGpIdentityMagic0 ||
		words[FesGpIdentityMagic1Index] != FesGpIdentityMagic1) {
		return SessionFailure(ErrorCode::core_mismatch,
			"PR persona GP identity magic differs", "identity");
	}
	if (words[FesGpIdentityTransportMajorIndex] != FesGpTransportMajor ||
		words[FesGpIdentityTransportMinorIndex] != FesGpTransportMinor) {
		return SessionFailure(ErrorCode::unsupported_abi,
			"PR persona GP transport version is unsupported", "identity");
	}
	const std::uint16_t abi_tag = words[FesGpIdentityAbiTagIndex];
	const std::uint16_t abi_major = words[FesGpIdentityAbiMajorIndex];
	const std::uint16_t abi_minor = words[FesGpIdentityAbiMinorIndex];
	if (abi_major != kSupportedAbiMajor) {
		return SessionFailure(ErrorCode::unsupported_abi,
			"PR persona GP ABI major version is unsupported", "identity");
	}

	std::string abi_id;
	if (abi_tag == FesGpAbiTag) abi_id = FesGpABIID;
	else if (abi_tag == FesSimpleComputerAbiTag) abi_id = FesSimpleComputerABIID;
	else if (abi_tag == FesApplicationAbiTag) abi_id = FesApplicationABIID;
	else if (abi_tag == FesComputerAbiTag) abi_id = FesComputerABIID;
	else {
		return SessionFailure(ErrorCode::unsupported_abi,
			"unknown PR persona GP ABI tag", "identity");
	}

	const std::string observed_build_id =
		DecodeBuildIdWords(&words[FesGpIdentityBuildIDStartIndex]);
	const std::string expected_build_id =
		std::string(24, '0') + LowerHex8(persona.hardware_id);
	if (observed_build_id != expected_build_id) {
		return {ErrorCode::core_mismatch,
			"PR persona GP build ID does not match bundle persona",
			"identity", expected_build_id, observed_build_id};
	}

	std::uint32_t caps = words[FesGpIdentityCapabilitiesIndex];
	if (abi_tag == FesComputerAbiTag && abi_minor >= 1) {
		std::uint16_t caps_high = 0;
		Error error = gp.Exchange(FesGpOpcodeIdentity,
			static_cast<std::uint8_t>(FesComputerIdentityCapabilitiesHighIndex),
			0, deadline, &caps_high);
		if (!error.ok()) return error;
		caps |= static_cast<std::uint32_t>(caps_high) << 16;
	}

	const bool wants_capture = !persona.capture.empty();
	const bool requires_hps_window =
		(abi_tag == FesComputerAbiTag && (caps & FesComputerCapabilityMemoryHpsDdr)) ||
		(abi_tag == FesApplicationAbiTag && (caps & FesApplicationCapabilityMemoryHpsDdr)) ||
		(abi_tag == FesSimpleComputerAbiTag && (caps & FesSimpleComputerCapabilityMemoryHpsDdr));
	if (requires_hps_window && !window_open) {
		return SessionFailure(ErrorCode::invalid_request,
			"PR persona declares fes.memory.hps-ddr without an open HPS DDR window",
			"admission");
	}
	if (wants_capture && !window_open) {
		return SessionFailure(ErrorCode::invalid_request,
			"PR capture persona requires an open HPS DDR window",
			"admission");
	}
	if (wants_capture &&
		(abi_tag == FesComputerAbiTag || abi_tag == FesApplicationAbiTag ||
			abi_tag == FesSimpleComputerAbiTag) &&
		!requires_hps_window) {
		return SessionFailure(ErrorCode::invalid_request,
			"PR capture persona must declare fes.memory.hps-ddr",
			"admission");
	}

	CoreDescriptor desc;
	desc.format = 2;
	desc.core.id = persona.core_id;
	desc.core.name = persona.id;
	desc.core.system = PersonaSystemName(persona);
	desc.core.version = "0.1.0";
	desc.target.platform = kDe25NanoProgrammingPlatform;
	desc.target.device = kDe25NanoProgrammingDevice;
	desc.target.programming_profile = "de25-hdmi-pr-shell-v1";
	desc.payload.file = "core.rbf";
	desc.payload.size = persona.size ? persona.size : 1u;
	desc.payload.sha256 = (persona.sha256.size() == 64) ? persona.sha256 : std::string(64, '0');
	desc.abi = {abi_id, abi_major, abi_minor};
	desc.build.id = observed_build_id;
	desc.build.repository = "https://github.com/fes-system/fes";
	desc.build.revision = std::string(40, '0');
	desc.build.recipe_sha256 = std::string(64, '0');
	desc.build.toolchain = "de25-hdmi-pr-shell-v1";

	if (abi_tag == FesComputerAbiTag) {
		static const CapInterfaceSpec kComputerTable[] = {
			{FesComputerCapabilityVideoFixed720p60, FesComputerInterfaceVideoFixed720p60ID,
				FesComputerInterfaceVideoFixed720p60Major, FesComputerInterfaceVideoFixed720p60Minor},
			{FesComputerCapabilityKeyboardHid, FesComputerInterfaceKeyboardHidID,
				FesComputerInterfaceKeyboardHidMajor, FesComputerInterfaceKeyboardHidMinor},
			{FesComputerCapabilityGamepadPorts, FesComputerInterfaceGamepadPortsID,
				FesComputerInterfaceGamepadPortsMajor, FesComputerInterfaceGamepadPortsMinor},
			{FesComputerCapabilityAudioPcmS16Stereo48k, FesComputerInterfaceAudioPcmS16Stereo48kID,
				FesComputerInterfaceAudioPcmS16Stereo48kMajor, FesComputerInterfaceAudioPcmS16Stereo48kMinor},
			{FesComputerCapabilityMediaApple2Floppy, FesComputerInterfaceMediaApple2FloppyID,
				FesComputerInterfaceMediaApple2FloppyMajor, FesComputerInterfaceMediaApple2FloppyMinor},
			{FesComputerCapabilityMediaSpectrumTape, FesComputerInterfaceMediaSpectrumTapeID,
				FesComputerInterfaceMediaSpectrumTapeMajor, FesComputerInterfaceMediaSpectrumTapeMinor},
			{FesComputerCapabilityMediaC64DiskWrite, FesComputerInterfaceMediaC64DiskWriteID,
				FesComputerInterfaceMediaC64DiskWriteMajor, FesComputerInterfaceMediaC64DiskWriteMinor},
			{FesComputerCapabilityMediaC64Tape, FesComputerInterfaceMediaC64TapeID,
				FesComputerInterfaceMediaC64TapeMajor, FesComputerInterfaceMediaC64TapeMinor},
			{FesComputerCapabilityMediaC64Disk, FesComputerInterfaceMediaC64DiskID,
				FesComputerInterfaceMediaC64DiskMajor, FesComputerInterfaceMediaC64DiskMinor},
			{FesComputerCapabilityMediaAtariStFloppy, FesComputerInterfaceMediaAtariStFloppyID,
				FesComputerInterfaceMediaAtariStFloppyMajor, FesComputerInterfaceMediaAtariStFloppyMinor},
			{FesComputerCapabilityMouseRelative, FesComputerInterfaceMouseRelativeID,
				FesComputerInterfaceMouseRelativeMajor, FesComputerInterfaceMouseRelativeMinor},
			{FesComputerCapabilityMediaAtariStFloppyWrite, FesComputerInterfaceMediaAtariStFloppyWriteID,
				FesComputerInterfaceMediaAtariStFloppyWriteMajor, FesComputerInterfaceMediaAtariStFloppyWriteMinor},
			{FesComputerCapabilityMediaAtariStFloppyGeometry, FesComputerInterfaceMediaAtariStFloppyGeometryID,
				FesComputerInterfaceMediaAtariStFloppyGeometryMajor, FesComputerInterfaceMediaAtariStFloppyGeometryMinor},
			{FesComputerCapabilityMediaZx81Tape, FesComputerInterfaceMediaZx81TapeID,
				FesComputerInterfaceMediaZx81TapeMajor, FesComputerInterfaceMediaZx81TapeMinor},
			{FesComputerCapabilityMemoryHpsDdr, FesComputerInterfaceMemoryHpsDdrID,
				FesComputerInterfaceMemoryHpsDdrMajor, FesComputerInterfaceMemoryHpsDdrMinor},
			{FesComputerCapabilityVideoSessionDisplay, FesComputerInterfaceVideoSessionDisplayID,
				FesComputerInterfaceVideoSessionDisplayMajor, FesComputerInterfaceVideoSessionDisplayMinor},
			{FesComputerCapabilityMediaZx81TapeWrite, FesComputerInterfaceMediaZx81TapeWriteID,
				FesComputerInterfaceMediaZx81TapeWriteMajor, FesComputerInterfaceMediaZx81TapeWriteMinor},
			{FesComputerCapabilityMediaSpectrumDisk, FesComputerInterfaceMediaSpectrumDiskID,
				FesComputerInterfaceMediaSpectrumDiskMajor, FesComputerInterfaceMediaSpectrumDiskMinor},
			{FesComputerCapabilityMediaAtaDisk, FesComputerInterfaceMediaAtaDiskID,
				FesComputerInterfaceMediaAtaDiskMajor, FesComputerInterfaceMediaAtaDiskMinor},
			{FesComputerCapabilityPersistenceWords, FesComputerInterfacePersistenceWordsID,
				FesComputerInterfacePersistenceWordsMajor, FesComputerInterfacePersistenceWordsMinor},
			{FesComputerCapabilityRtcWallClock, FesComputerInterfaceRtcWallClockID,
				FesComputerInterfaceRtcWallClockMajor, FesComputerInterfaceRtcWallClockMinor},
			{FesComputerCapabilityPc386Machine, FesComputerInterfacePc386MachineID,
				FesComputerInterfacePc386MachineMajor, FesComputerInterfacePc386MachineMinor},
			{FesComputerCapabilityMediaPcxtFloppy, FesComputerInterfaceMediaPcxtFloppyID,
				FesComputerInterfaceMediaPcxtFloppyMajor, FesComputerInterfaceMediaPcxtFloppyMinor},
			{FesComputerCapabilityMediaPcxtFloppyWrite, FesComputerInterfaceMediaPcxtFloppyWriteID,
				FesComputerInterfaceMediaPcxtFloppyWriteMajor, FesComputerInterfaceMediaPcxtFloppyWriteMinor},
			{FesComputerCapabilityMediaPcFloppy, FesComputerInterfaceMediaPcFloppyID,
				FesComputerInterfaceMediaPcFloppyMajor, FesComputerInterfaceMediaPcFloppyMinor},
			{FesComputerCapabilityPcxtMachine, FesComputerInterfacePcxtMachineID,
				FesComputerInterfacePcxtMachineMajor, FesComputerInterfacePcxtMachineMinor},
			{FesComputerCapabilityMachineModel, FesComputerInterfaceMachineModelID,
				FesComputerInterfaceMachineModelMajor, FesComputerInterfaceMachineModelMinor},
			{FesComputerCapabilityKeyboardEvents, FesComputerInterfaceKeyboardEventsID,
				FesComputerInterfaceKeyboardEventsMajor, FesComputerInterfaceKeyboardEventsMinor},
			{FesComputerCapabilityMediaAtapiCd, FesComputerInterfaceMediaAtapiCdID,
				FesComputerInterfaceMediaAtapiCdMajor, FesComputerInterfaceMediaAtapiCdMinor},
		};
		AppendInterfacesFromCaps(caps, kComputerTable,
			sizeof(kComputerTable) / sizeof(kComputerTable[0]), &desc.interfaces);
		if (caps & FesComputerCapabilityMediaSpectrumTape) {
			desc.interfaces.push_back({"fes.media.spectrum-snapshot", 1, 0, false});
		}
		if (caps & FesComputerCapabilityMemoryHpsDdr) {
			desc.interfaces.push_back({kDe25HpsWindowInterfaceID, 1, 0, true});
		}
		if (caps & FesComputerCapabilityMediaAtaDisk) {
			desc.interfaces.push_back({kDe25AtaPagedInterfaceID, 1, 0, true});
		}
		std::uint32_t fw_bytes = 0;
		const Error fw_err = ProbeFirmwareUploadBytes(gp, deadline, &fw_bytes);
		if (!fw_err.ok()) return fw_err;
		if (fw_bytes > 0) {
			desc.interfaces.push_back({kFirmwareUploadInterfaceID,
				FesFirmwareUploadMajor, FesFirmwareUploadMinor, true});
			if (out_firmware_bytes) *out_firmware_bytes = fw_bytes;
		}
	} else if (abi_tag == FesGpAbiTag) {
		static const CapInterfaceSpec kSimpleGameTable[] = {
			{FesGpCapabilityGamepad, FesGpInterfaceGamepadID,
				FesGpInterfaceGamepadMajor, FesGpInterfaceGamepadMinor},
			{FesGpCapabilityVideoFixed720p60, FesGpInterfaceVideoFixed720p60ID,
				FesGpInterfaceVideoFixed720p60Major, FesGpInterfaceVideoFixed720p60Minor},
			{FesGpCapabilityPersistenceWords, FesGpInterfacePersistenceWordsID,
				FesGpInterfacePersistenceWordsMajor, FesGpInterfacePersistenceWordsMinor},
			{FesGpCapabilityPongProgress, FesGpInterfacePongProgressID,
				FesGpInterfacePongProgressMajor, FesGpInterfacePongProgressMinor},
		};
		AppendInterfacesFromCaps(caps, kSimpleGameTable,
			sizeof(kSimpleGameTable) / sizeof(kSimpleGameTable[0]), &desc.interfaces);
	} else if (abi_tag == FesApplicationAbiTag) {
		static const CapInterfaceSpec kApplicationTable[] = {
			{FesApplicationCapabilityGamepad, FesApplicationInterfaceGamepadID,
				FesApplicationInterfaceGamepadMajor, FesApplicationInterfaceGamepadMinor},
			{FesApplicationCapabilityVideoFixed720p60, FesApplicationInterfaceVideoFixed720p60ID,
				FesApplicationInterfaceVideoFixed720p60Major, FesApplicationInterfaceVideoFixed720p60Minor},
			{FesApplicationCapabilityMediaBlob, FesApplicationInterfaceMediaBlobID,
				FesApplicationInterfaceMediaBlobMajor, FesApplicationInterfaceMediaBlobMinor},
			{FesApplicationCapabilityMediaBlobStream, FesApplicationInterfaceMediaBlobStreamID,
				FesApplicationInterfaceMediaBlobStreamMajor, FesApplicationInterfaceMediaBlobStreamMinor},
			{FesApplicationCapabilityAudioPcmS16Stereo48k, FesApplicationInterfaceAudioPcmS16Stereo48kID,
				FesApplicationInterfaceAudioPcmS16Stereo48kMajor, FesApplicationInterfaceAudioPcmS16Stereo48kMinor},
			{FesApplicationCapabilityGamepadPorts, FesApplicationInterfaceGamepadPortsID,
				FesApplicationInterfaceGamepadPortsMajor, FesApplicationInterfaceGamepadPortsMinor},
			{FesApplicationCapabilityKeypadPorts, FesApplicationInterfaceKeypadPortsID,
				FesApplicationInterfaceKeypadPortsMajor, FesApplicationInterfaceKeypadPortsMinor},
			{FesApplicationCapabilityMemoryHpsDdr, FesApplicationInterfaceMemoryHpsDdrID,
				FesApplicationInterfaceMemoryHpsDdrMajor, FesApplicationInterfaceMemoryHpsDdrMinor},
			{FesApplicationCapabilityVideoMenuDisplay, FesApplicationInterfaceVideoMenuDisplayID,
				FesApplicationInterfaceVideoMenuDisplayMajor, FesApplicationInterfaceVideoMenuDisplayMinor},
			{FesApplicationCapabilityVideoMenuBlitter, FesApplicationInterfaceVideoMenuBlitterID,
				FesApplicationInterfaceVideoMenuBlitterMajor, FesApplicationInterfaceVideoMenuBlitterMinor},
			{FesApplicationCapabilityVideoSessionDisplay, FesApplicationInterfaceVideoSessionDisplayID,
				FesApplicationInterfaceVideoSessionDisplayMajor, FesApplicationInterfaceVideoSessionDisplayMinor},
		};
		AppendInterfacesFromCaps(caps, kApplicationTable,
			sizeof(kApplicationTable) / sizeof(kApplicationTable[0]), &desc.interfaces);
	} else {
		static const CapInterfaceSpec kSimpleComputerTable[] = {
			{FesSimpleComputerCapabilityKeyboard, FesSimpleComputerInterfaceKeyboardID,
				FesSimpleComputerInterfaceKeyboardMajor, FesSimpleComputerInterfaceKeyboardMinor},
			{FesSimpleComputerCapabilityVideoFixed720p60, FesSimpleComputerInterfaceVideoFixed720p60ID,
				FesSimpleComputerInterfaceVideoFixed720p60Major, FesSimpleComputerInterfaceVideoFixed720p60Minor},
			{FesSimpleComputerCapabilityMediaBlob, FesSimpleComputerInterfaceMediaBlobID,
				FesSimpleComputerInterfaceMediaBlobMajor, FesSimpleComputerInterfaceMediaBlobMinor},
			{FesSimpleComputerCapabilityMediaBlobStream, FesSimpleComputerInterfaceMediaBlobStreamID,
				FesSimpleComputerInterfaceMediaBlobStreamMajor, FesSimpleComputerInterfaceMediaBlobStreamMinor},
			{FesSimpleComputerCapabilityAudioPcmS16Stereo48k, FesSimpleComputerInterfaceAudioPcmS16Stereo48kID,
				FesSimpleComputerInterfaceAudioPcmS16Stereo48kMajor, FesSimpleComputerInterfaceAudioPcmS16Stereo48kMinor},
			{FesSimpleComputerCapabilityMemoryHpsDdr, FesSimpleComputerInterfaceMemoryHpsDdrID,
				FesSimpleComputerInterfaceMemoryHpsDdrMajor, FesSimpleComputerInterfaceMemoryHpsDdrMinor},
			{FesSimpleComputerCapabilityVideoSessionDisplay, FesSimpleComputerInterfaceVideoSessionDisplayID,
				FesSimpleComputerInterfaceVideoSessionDisplayMajor, FesSimpleComputerInterfaceVideoSessionDisplayMinor},
		};
		AppendInterfacesFromCaps(caps, kSimpleComputerTable,
			sizeof(kSimpleComputerTable) / sizeof(kSimpleComputerTable[0]), &desc.interfaces);
	}

	if (wants_capture && abi_tag == FesGpAbiTag) {
		AppendUniqueInterface(&desc.interfaces, {FesComputerInterfaceMemoryHpsDdrID, 1, 0, true});
	}
	if (requires_hps_window || wants_capture) {
		AppendUniqueInterface(&desc.interfaces, {kDe25HpsWindowInterfaceID, 1, 0, true});
	}
	if (wants_capture) {
		if (persona.capture == "pc386-native") {
			if (abi_tag != FesComputerAbiTag || abi_major != 1 || abi_minor != 1 ||
				!(caps & FesComputerCapabilityPc386Machine)) {
				return SessionFailure(ErrorCode::invalid_request,
					"pc386-native capture persona requires fes.computer 1.1 with fes.pc386.machine",
					"admission");
			}
			AppendUniqueInterface(&desc.interfaces, {"fes.capture.pc386-native", 1, 0, false});
		} else if (persona.capture == "de25-native") {
			AppendUniqueInterface(&desc.interfaces, {"fes.capture.de25-native", 1, 0, false});
		} else {
			return SessionFailure(ErrorCode::invalid_request,
				"unsupported PR persona capture value: " + persona.capture,
				"admission");
		}
		AppendUniqueInterface(&desc.interfaces, {"fes.fabric.de25-scanout", 1, 3, true});
		AppendUniqueInterface(&desc.interfaces,
			{FesComputerInterfaceVideoSessionDisplayID, 1, 0, true});
	}

	std::sort(desc.interfaces.begin(), desc.interfaces.end(),
		[](const CoreInterface& left, const CoreInterface& right) {
			return left.id < right.id;
		});
	*out_descriptor = std::move(desc);
	if (out_caps) *out_caps = caps;
	return {};
}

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

bool LinuxDe25MenuShellScanout::NeedsRecovery() const
{
	return menu_.CanRecoverTransientUnderflow();
}

De25HdmiPrShellSession::De25HdmiPrShellSession(Clock& clock, FpgaManager& fpga,
	De25ShellScanout& scanout, De25HpsWindow* hps_window, FesGp* gp,
	FesGpCoreDriver* gp_driver, DiskWindow* disk_window)
	: clock_(clock), fpga_(fpga), scanout_(scanout), hps_window_(hps_window),
	  gp_(gp), gp_driver_(gp_driver), disk_window_(disk_window) {}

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
	has_active_descriptor_ = false;
	active_descriptor_ = {};
	active_persona_id_ = idle->hardware_id;
	hot_swap_count_ = 0;
	scanout_recovery_count_ = 0;
	return {};
}

Error De25HdmiPrShellSession::SwitchPersona(const std::string& persona_id_or_core_id,
	bool requires_hps_window, std::uint64_t deadline, std::uint16_t* observed_caps,
	CoreDescriptor* active_descriptor, std::uint32_t* observed_caps_32,
	const std::string& firmware_path,
	const std::function<Error(FesGpCoreDriver&, const CoreDescriptor&, std::uint64_t)>& prepare_media,
	const std::function<Error()>& retire_media)
{
	if (observed_caps) *observed_caps = 0;
	if (observed_caps_32) *observed_caps_32 = 0;
	if (active_descriptor) *active_descriptor = {};
	if (poisoned_)
		return SessionFailure(ErrorCode::io_failed, "persistent HDMI+PR session is poisoned", "recovery");
	if (!active_ || !bundle_)
		return SessionFailure(ErrorCode::invalid_request, "persistent HDMI+PR shell is not active", "admission");
	const auto* target = bundle_->FindPersona(persona_id_or_core_id);
	if (!target)
		return SessionFailure(ErrorCode::invalid_request, "unknown PR persona: " + persona_id_or_core_id, "admission");
	const bool needs_window = requires_hps_window || !target->capture.empty() || bool(prepare_media);
	if (prepare_media && !gp_driver_)
		return SessionFailure(ErrorCode::unsupported_interface, "PR persona media needs a GP driver", "admission");
	if (target->hardware_id == kIdlePersonaId && needs_window)
		return SessionFailure(ErrorCode::invalid_request, "idle persona cannot claim an HPS DDR window", "admission");
	if (target->hardware_id == kIdlePersonaId && !firmware_path.empty())
		return SessionFailure(ErrorCode::invalid_request, "idle persona cannot accept firmware_path", "admission");
	if (needs_window && !hps_window_)
		return SessionFailure(ErrorCode::unsupported_interface, "HPS DDR window is unavailable", "admission");

	ComputerMediaSnapshot prevalidated_fw;
	Error error = PrevalidateDe25PrPersonaFirmware(
		*target, firmware_path, clock_, deadline, &prevalidated_fw);
	if (!error.ok()) return error;

	error = bundle_->Recheck();
	if (!error.ok()) return error;

	// Step A: cleanly quiesce outgoing core and release its HPS DDR window
	// while continuous 720p HDMI scanout stays live.
	has_active_descriptor_ = false;
	active_descriptor_ = {};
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
	}
	if (retire_media) {
		error = retire_media();
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
	}
	if (hps_window_ && hps_window_->IsOpen()) {
		error = hps_window_->ReleaseAfterQuiesce(clock_, deadline);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		window_open_ = false;
	}

	// Step A.5: if persistent scanout hit a transient underflow while the
	// previous persona was running, cleanly retire and rebind scanout now that
	// the outgoing HPS DDR window is closed (so OWNER_REAP never revokes a live
	// window). Any non-underflow fault or failed recovery still fails closed.
	if (scanout_.NeedsRecovery()) {
		error = scanout_.Revoke();
		if (error.ok()) error = scanout_.Bind(build_words_, deadline);
		if (error.ok()) error = scanout_.Activate(true, false);
		if (error.ok()) error = scanout_.Configure(deadline);
		if (error.ok()) error = scanout_.Enable(deadline);
		if (!error.ok()) {
			scanout_active_ = false;
			poisoned_ = true;
			return error;
		}
		++scanout_recovery_count_;
	}

	// Step B: hot-swap the PR slot, granting the HPS DDR window (if needed)
	// while fes_pr_control is verified FROZEN before PR_RESUME.
	std::function<Error()> before_resume;
	if (needs_window) {
		before_resume = [&]() -> Error { return hps_window_->Open(build_words_); };
	}
	const auto swapped = fpga_.ProgramTwoTierSlot(
		bundle_->shell, target->artifact, bundle_->SelectionFor(*target), before_resume, deadline);
	if (!swapped.error.ok()) {
		poisoned_ = true;
		return swapped.error;
	}
	window_open_ = needs_window;

	// Step C: verify GP identity and start non-idle personas, attaching the
	// runtime FesGpCoreDriver + machine initialization when wired.
	if (target->hardware_id != kIdlePersonaId && gp_) {
		if (gp_driver_) {
			CoreDescriptor discovered;
			std::uint32_t caps32 = 0;
			std::uint32_t fw_bytes = 0;
			error = DiscoverDe25PrPersonaDescriptor(
				*gp_, *target, window_open_, deadline, &discovered, &caps32, &fw_bytes);
			if (!error.ok()) {
				poisoned_ = true;
				return error;
			}
			ComputerMediaSnapshot fallback_fw;
			const ComputerMediaSnapshot* upload_fw = nullptr;
			if (fw_bytes > 0 && prevalidated_fw.size() == fw_bytes) {
				upload_fw = &prevalidated_fw;
			} else {
				error = PrepareFirmwareSnapshot(firmware_path, fw_bytes, clock_, deadline, &fallback_fw);
				if (!error.ok()) {
					active_persona_id_ = target->hardware_id;
					return error;
				}
				if (fw_bytes > 0) upload_fw = &fallback_fw;
			}
			CoreDescriptor gp_desc = discovered;
			const bool gp_declares_session_display =
				(discovered.abi.id == generated::FesComputerABIID &&
					(caps32 & generated::FesComputerCapabilityVideoSessionDisplay)) ||
				(discovered.abi.id == generated::FesApplicationABIID &&
					(caps32 & generated::FesApplicationCapabilityVideoSessionDisplay)) ||
				(discovered.abi.id == generated::FesSimpleComputerABIID &&
					(caps32 & generated::FesSimpleComputerCapabilityVideoSessionDisplay));
			if (!gp_declares_session_display) {
				gp_desc.interfaces.erase(
					std::remove_if(gp_desc.interfaces.begin(), gp_desc.interfaces.end(),
						[](const CoreInterface& item) {
							return item.id == generated::FesComputerInterfaceVideoSessionDisplayID;
						}),
					gp_desc.interfaces.end());
			}
			CoreDriverContext drv_ctx;
			drv_ctx.descriptor = &gp_desc;
			drv_ctx.expected_core = target->core_id;
			gp_driver_->BeginSession();
			error = gp_driver_->Identify(drv_ctx, deadline).error;
			if (error.ok()) {
				std::uint16_t resp = 0;
				error = gp_->Exchange(generated::FesSimpleComputerOpcodeExecution,
					generated::FesSimpleComputerControlIndex,
					generated::FesSimpleComputerExecutionHoldReset, deadline, &resp);
			}
			if (error.ok() && gp_driver_->Pc386MachineCapable()) {
				error = disk_window_ ? ZeroPc386GuestMemory(*disk_window_) :
					SessionFailure(ErrorCode::unsupported_interface,
						"guest memory window is unavailable", "input");
			}
			if (error.ok() && gp_driver_->WallClockCapable()) {
				std::tm local{};
				if (!clock_.LocalTime(&local)) {
					local = WallClockSyncedFloor();
				}
				error = gp_driver_->SetWallClock(local, deadline);
			}
			if (error.ok() && gp_driver_->TapeWriteCapable()) {
				// Non-resettable PR-slot mailboxes (e.g. fes_zx81_min_core) can
				// wake with media_frozen set while save_ready and save_busy are 0.
				// Resume clears that stale freeze before execution starts so later
				// tape BEGIN/EJECT commands are not blocked by E_STATE (4).
				std::uint16_t snap_flags = 0;
				const Error snap_err = gp_->Exchange(
					generated::FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &snap_flags);
				if (snap_err.ok()) {
					const std::uint16_t known =
						generated::FesComputerMediaSnapshotReadyMask |
						generated::FesComputerMediaSnapshotDirtyMask |
						generated::FesComputerMediaSnapshotFrozenMask |
						generated::FesComputerMediaSnapshotBusyMask;
					const std::uint16_t active_mask =
						generated::FesComputerMediaSnapshotReadyMask |
						generated::FesComputerMediaSnapshotBusyMask;
					if ((snap_flags & ~known) == 0 &&
						(snap_flags & active_mask) == 0 &&
						(snap_flags & generated::FesComputerMediaSnapshotFrozenMask) != 0) {
						std::uint16_t resume_resp = 0;
						error = gp_->Exchange(
							generated::FesComputerOpcodeMediaSnapshotControl, 0,
							generated::FesComputerMediaSnapshotResume, deadline, &resume_resp);
					}
				} else if (!IsUnsupportedGpOpcodeError(snap_err)) {
					error = snap_err;
				}
			}
			if (error.ok() && upload_fw) {
				error = gp_driver_->UploadFirmware(*upload_fw, clock_, deadline);
			}
			if (error.ok() && prepare_media) {
				error = prepare_media(*gp_driver_, discovered, deadline);
			}
			if (error.ok()) {
				// Release can have reached hardware even when its reply is lost.
				core_running_ = true;
				error = gp_driver_->Start(drv_ctx, deadline).error;
			}
			if (!error.ok()) {
				poisoned_ = true;
				return error;
			}
			// Keep session-display withheld from legacy non-capture personas until
			// they attach their own session menu. Capture personas bind directly to
			// the persistent shell scanout plane.
			if (target->capture.empty()) {
				discovered.interfaces.erase(
					std::remove_if(discovered.interfaces.begin(), discovered.interfaces.end(),
						[](const CoreInterface& item) {
							return item.id == generated::FesComputerInterfaceVideoSessionDisplayID;
						}),
					discovered.interfaces.end());
			}
			active_descriptor_ = std::move(discovered);
			has_active_descriptor_ = true;
			core_running_ = true;
			if (observed_caps) *observed_caps = static_cast<std::uint16_t>(caps32);
			if (observed_caps_32) *observed_caps_32 = caps32;
			if (active_descriptor) *active_descriptor = active_descriptor_;
		} else {
			gp_->BeginSession();
			std::uint16_t magic0 = 0, magic1 = 0, abi_tag = 0, caps = 0, resp = 0;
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
					generated::FesSimpleComputerIdentityAbiTagIndex, 0, deadline, &abi_tag);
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
			std::uint32_t fw_bytes = 0;
			if (error.ok()) {
				error = ProbeFirmwareUploadBytes(*gp_, deadline, &fw_bytes);
			}
			if (!error.ok()) {
				poisoned_ = true;
				return error;
			}
			ComputerMediaSnapshot fallback_fw;
			const ComputerMediaSnapshot* upload_fw = nullptr;
			if (fw_bytes > 0 && prevalidated_fw.size() == fw_bytes) {
				upload_fw = &prevalidated_fw;
			} else {
				error = PrepareFirmwareSnapshot(firmware_path, fw_bytes, clock_, deadline, &fallback_fw);
				if (!error.ok()) {
					active_persona_id_ = target->hardware_id;
					return error;
				}
				if (fw_bytes > 0) upload_fw = &fallback_fw;
			}
			if (upload_fw) {
				error = SendRawFirmwareOverGp(*gp_, *upload_fw, clock_, deadline);
			}
			const bool defers_release_for_media =
				(abi_tag == generated::FesApplicationAbiTag &&
					(caps & generated::FesApplicationCapabilityMediaBlob)) ||
				(abi_tag == generated::FesSimpleComputerAbiTag &&
					(caps & generated::FesSimpleComputerCapabilityMediaBlobStream));
			if (error.ok() && !defers_release_for_media) {
				error = gp_->Exchange(generated::FesSimpleComputerOpcodeExecution,
					generated::FesSimpleComputerControlIndex,
					generated::FesSimpleComputerExecutionRelease, deadline, &resp);
			}
			if (!error.ok()) {
				poisoned_ = true;
				return error;
			}
			if (observed_caps) *observed_caps = caps;
			if (observed_caps_32) *observed_caps_32 = caps;
			core_running_ = true;
		}
	}

	active_persona_id_ = target->hardware_id;
	++hot_swap_count_;
	return {};
}

Error De25HdmiPrShellSession::StopToIdle(std::uint64_t deadline, const std::function<Error()>& retire_media)
{
	return SwitchPersona("idle", false, deadline, nullptr, nullptr, nullptr, "", {}, retire_media);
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

Error De25HdmiPrShellSession::PlayMenuAudio(const std::int16_t* pcm48k_stereo, std::size_t frames)
{
	if (!active_ || poisoned_ || !scanout_active_ || !gp_)
		return SessionFailure(ErrorCode::unsupported_interface, "menu audio unavailable", "menu");
	return gp_->PlayMenuAudio(pcm48k_stereo, frames);
}

Error De25HdmiPrShellSession::Shutdown(std::uint64_t deadline, const std::function<Error()>& retire_media)
{
	if (!active_ && !poisoned_ && !scanout_bound_) return {};
	has_active_descriptor_ = false;
	active_descriptor_ = {};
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
	}
	if (retire_media) {
		const Error error = retire_media();
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
	}
	if (hps_window_ && hps_window_->IsOpen()) {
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
	scanout_recovery_count_ = 0;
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
	s.scanout_recovery_count = scanout_recovery_count_;
	if (bundle_) s.control_build_id = bundle_->control_build_id;
	return s;
}

bool De25HdmiPrShellSession::ActiveDescriptor(CoreDescriptor* out) const
{
	if (!has_active_descriptor_) return false;
	if (out) *out = active_descriptor_;
	return true;
}

} // namespace native
} // namespace mister
