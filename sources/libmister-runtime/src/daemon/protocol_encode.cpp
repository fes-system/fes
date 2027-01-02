// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "daemon/protocol.hpp"

#include <cstddef>
#include <cstdint>
#include <cstring>
#include <string>
#include <utility>

#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/pc386_machine.hpp"
#include "native/machine_model.hpp"
#include "native/pcxt_machine.hpp"

namespace mister {
namespace daemon {
namespace {

const std::size_t kMaximumResponseLineBytes = 65536;
const std::size_t kResponseTerminatorBytes = 1;
const std::size_t kMaximumResponsePayloadBytes =
	kMaximumResponseLineBytes - kResponseTerminatorBytes;

class BoundedOutput {
public:
	explicit BoundedOutput(std::size_t maximum)
		: maximum_(maximum), overflow_(false), output_() {}

	void Append(const char* value)
	{
		Append(value, std::strlen(value));
	}

	void Append(const std::string& value)
	{
		Append(value.data(), value.size());
	}

	void Append(char value) { Append(&value, 1); }
	bool ok() const { return !overflow_; }
	std::string Take() { return std::move(output_); }

private:
	void Append(const char* value, std::size_t size)
	{
		if (overflow_) return;
		if (size > maximum_ - output_.size()) {
			overflow_ = true;
			return;
		}
		output_.append(value, size);
	}

	const std::size_t maximum_;
	bool overflow_;
	std::string output_;
};

void AppendQuoted(BoundedOutput* output, const std::string& value)
{
	output->Append('"');
	static const char hex[] = "0123456789abcdef";
	for (unsigned char character : value) {
		if (!output->ok()) return;
		switch (character) {
		case '"': output->Append("\\\""); break;
		case '\\': output->Append("\\\\"); break;
		case '\b': output->Append("\\b"); break;
		case '\f': output->Append("\\f"); break;
		case '\n': output->Append("\\n"); break;
		case '\r': output->Append("\\r"); break;
		case '\t': output->Append("\\t"); break;
		default:
			if (character < 0x20) {
				output->Append("\\u00");
				output->Append(hex[(character >> 4) & 0x0f]);
				output->Append(hex[character & 0x0f]);
			} else {
				output->Append(static_cast<char>(character));
			}
		}
	}
	output->Append('"');
}

void AppendIdentity(BoundedOutput* output, const std::string& value)
{
	if (value.empty()) output->Append("null");
	else AppendQuoted(output, value);
}

void AppendContract(BoundedOutput* output, const VersionedContract& contract)
{
	output->Append("{\"id\":");
	AppendQuoted(output, contract.id);
	output->Append(",\"major\":");
	output->Append(std::to_string(contract.major));
	output->Append(",\"minor\":");
	output->Append(std::to_string(contract.minor));
	output->Append("}");
}

void AppendSupportedInterface(BoundedOutput* output,
	const SupportedInterface& interface)
{
	output->Append("{\"id\":");
	AppendQuoted(output, interface.id);
	output->Append(",\"major\":");
	output->Append(std::to_string(interface.major));
	output->Append(",\"minor\":");
	output->Append(std::to_string(interface.minor));
	output->Append("}");
}

void AppendDescriptor(BoundedOutput* output, const CoreDescriptor& descriptor)
{
	output->Append("{\"format\":");
	output->Append(std::to_string(descriptor.format));
	output->Append(",\"core\":{\"id\":");
	AppendQuoted(output, descriptor.core.id);
	output->Append(",\"name\":");
	AppendQuoted(output, descriptor.core.name);
	output->Append(",\"description\":");
	AppendQuoted(output, descriptor.core.description);
	output->Append(",\"version\":");
	AppendQuoted(output, descriptor.core.version);
	if (!descriptor.core.system.empty()) {
		output->Append(",\"system\":");
		AppendQuoted(output, descriptor.core.system);
	}
	output->Append("},\"target\":{\"platform\":");
	AppendQuoted(output, descriptor.target.platform);
	output->Append(",\"device\":");
	AppendQuoted(output, descriptor.target.device);
	output->Append(",\"programming_profile\":");
	AppendQuoted(output, descriptor.target.programming_profile);
	output->Append("},\"payload\":{\"file\":");
	AppendQuoted(output, descriptor.payload.file);
	output->Append(",\"size\":");
	output->Append(std::to_string(descriptor.payload.size));
	output->Append(",\"sha256\":");
	AppendQuoted(output, descriptor.payload.sha256);
	output->Append("}");
	if (descriptor.format == 3) {
		output->Append(",\"rom\":{\"id\":");
		AppendQuoted(output, descriptor.rom.id);
		output->Append(",\"role\":");
		AppendQuoted(output, descriptor.rom.role);
		output->Append(",\"source_size\":");
		output->Append(std::to_string(descriptor.rom.source_size));
		output->Append(",\"file\":");
		AppendQuoted(output, descriptor.rom.file);
		output->Append(",\"size\":");
		output->Append(std::to_string(descriptor.rom.size));
		output->Append(",\"sha256\":");
		AppendQuoted(output, descriptor.rom.sha256);
		output->Append("}");
	}
	if (descriptor.format == 4) {
		output->Append(",\"roms\":[");
		for (std::size_t i = 0; i < descriptor.roms.size(); ++i) {
			if (i != 0) output->Append(',');
			const auto& source = descriptor.roms[i];
			output->Append("{\"id\":");
			AppendQuoted(output, source.id);
			output->Append(",\"role\":");
			AppendQuoted(output, source.role);
			output->Append(",\"source_size\":");
			output->Append(std::to_string(source.source_size));
			output->Append(",\"source_offset\":");
			output->Append(std::to_string(source.source_offset));
			output->Append("}");
		}
		output->Append("],\"rom_map\":{\"file\":");
		AppendQuoted(output, descriptor.rom_map.file);
		output->Append(",\"size\":");
		output->Append(std::to_string(descriptor.rom_map.size));
		output->Append(",\"sha256\":");
		AppendQuoted(output, descriptor.rom_map.sha256);
		output->Append("}");
	}
	if (descriptor.format == 5) {
		const auto& s = descriptor.static_expansion;
		output->Append(",\"static_expansion\":{\"file\":");
		AppendQuoted(output, s.file);
		output->Append(",\"size\":");
		output->Append(std::to_string(s.size));
		output->Append(",\"sha256\":");
		AppendQuoted(output, s.sha256);
		output->Append(",\"control_build_id\":");
		AppendQuoted(output, s.control_build_id);
		output->Append(",\"hardware_id\":");
		output->Append(std::to_string(s.hardware_id));
		output->Append(",\"root_qdb_sha256\":");
		AppendQuoted(output, s.root_qdb_sha256);
		output->Append(",\"interface_sha256\":");
		AppendQuoted(output, s.interface_sha256);
		output->Append(",\"clock_reset_sha256\":");
		AppendQuoted(output, s.clock_reset_sha256);
		output->Append(",\"pof0_hash\":");
		AppendQuoted(output, s.pof0_hash);
		output->Append("}");
	}
	output->Append(",\"abi\":");
	AppendContract(output, descriptor.abi);
	output->Append(",\"interfaces\":[");
	for (std::size_t index = 0; index < descriptor.interfaces.size(); ++index) {
		if (index != 0) output->Append(',');
		const CoreInterface& interface = descriptor.interfaces[index];
		output->Append("{\"id\":");
		AppendQuoted(output, interface.id);
		output->Append(",\"major\":");
		output->Append(std::to_string(interface.major));
		output->Append(",\"minor\":");
		output->Append(std::to_string(interface.minor));
		output->Append(",\"required\":");
		output->Append(interface.required ? "true" : "false");
		output->Append("}");
	}
	output->Append("],\"build\":{\"id\":");
	AppendQuoted(output, descriptor.build.id);
	output->Append(",\"repository\":");
	AppendQuoted(output, descriptor.build.repository);
	output->Append(",\"revision\":");
	AppendQuoted(output, descriptor.build.revision);
	output->Append(",\"recipe_sha256\":");
	AppendQuoted(output, descriptor.build.recipe_sha256);
	output->Append(",\"toolchain\":");
	AppendQuoted(output, descriptor.build.toolchain);
	output->Append("}");
	if (descriptor.has_source) {
		const CoreSource& source = descriptor.source;
		output->Append(",\"source\":{\"license\":");
		AppendQuoted(output, source.license);
		output->Append(",\"repository\":");
		AppendQuoted(output, source.repository);
		output->Append(",\"revision\":");
		AppendQuoted(output, source.revision);
		if (!source.upstream_repository.empty()) {
			output->Append(",\"upstream_repository\":");
			AppendQuoted(output, source.upstream_repository);
			output->Append(",\"upstream_revision\":");
			AppendQuoted(output, source.upstream_revision);
		}
		output->Append(",\"notice\":");
		AppendQuoted(output, source.notice);
		output->Append("}");
	}
	if (descriptor.has_media) {
		output->Append(",\"media\":{\"slots\":[");
		for (std::size_t i = 0; i < descriptor.media.slots.size(); ++i) {
			if (i != 0) output->Append(',');
			const CoreMediaSlot& s = descriptor.media.slots[i];
			output->Append("{\"id\":");
			AppendQuoted(output, s.id);
			output->Append(",\"kind\":");
			AppendQuoted(output, s.kind);
			output->Append(",\"transport\":");
			AppendQuoted(output, s.transport);
			output->Append(",\"target_index\":");
			output->Append(std::to_string(s.target_index));
			output->Append(s.required ? ",\"required\":true" : ",\"required\":false");
			output->Append(s.hot_swap ? ",\"hot_swap\":true" : ",\"hot_swap\":false");
			output->Append(s.writable ? ",\"writable\":true" : ",\"writable\":false");
			if (!s.extensions.empty()) {
				output->Append(",\"extensions\":[");
				for (std::size_t k = 0; k < s.extensions.size(); ++k) {
					if (k != 0) output->Append(',');
					AppendQuoted(output, s.extensions[k]);
				}
				output->Append("]");
			}
			output->Append(",\"min_bytes\":");
			output->Append(std::to_string(s.min_bytes));
			output->Append(",\"max_bytes\":");
			output->Append(std::to_string(s.max_bytes));
			if (!s.format.empty()) {
				output->Append(",\"format\":");
				AppendQuoted(output, s.format);
			}
			if (!s.icon.empty()) {
				output->Append(",\"icon\":");
				AppendQuoted(output, s.icon);
			}
			output->Append("}");
		}
		output->Append("]}");
	}
	if (descriptor.has_firmware) {
		output->Append(",\"firmware\":{\"slots\":[");
		for (std::size_t i = 0; i < descriptor.firmware.slots.size(); ++i) {
			if (i != 0) output->Append(',');
			const CoreFirmwareSlot& s = descriptor.firmware.slots[i];
			output->Append("{\"id\":");
			AppendQuoted(output, s.id);
			output->Append(s.required ? ",\"required\":true" : ",\"required\":false");
			output->Append(",\"delivery\":");
			AppendQuoted(output, s.delivery);
			if (!s.when_extensions.empty()) {
				output->Append(",\"when_extensions\":[");
				for (std::size_t k = 0; k < s.when_extensions.size(); ++k) {
					if (k != 0) output->Append(',');
					AppendQuoted(output, s.when_extensions[k]);
				}
				output->Append("]");
			}
			if (s.region_keyed) output->Append(",\"region_keyed\":true");
			output->Append(",\"files\":[");
			for (std::size_t j = 0; j < s.files.size(); ++j) {
				if (j != 0) output->Append(',');
				const CoreFirmwareFile& f = s.files[j];
				output->Append("{\"role\":");
				AppendQuoted(output, f.role);
				output->Append(",\"target_index\":");
				output->Append(std::to_string(f.target_index));
				if (!f.candidates.empty()) {
					output->Append(",\"candidates\":[");
					for (std::size_t k = 0; k < f.candidates.size(); ++k) {
						if (k != 0) output->Append(',');
						AppendQuoted(output, f.candidates[k]);
					}
					output->Append("]");
				}
				output->Append(",\"sizes\":[");
				for (std::size_t k = 0; k < f.sizes.size(); ++k) {
					if (k != 0) output->Append(',');
					output->Append(std::to_string(f.sizes[k]));
				}
				output->Append("]}");
			}
			output->Append("]}");
		}
		output->Append("]}");
	}
	if (descriptor.has_cpu) {
		output->Append(",\"cpu\":{\"abi\":");
		AppendQuoted(output, descriptor.cpu.abi);
		if (descriptor.cpu.has_slots) {
			output->Append(",\"slots\":{");
			bool first_slot = true;
			auto emit_slot = [&](const char* name, bool present, const CoreCpuSlot& s) {
				if (!present) return;
				if (!first_slot) output->Append(',');
				first_slot = false;
				output->Append('"');
				output->Append(name);
				output->Append("\":{\"mode\":");
				AppendQuoted(output, s.mode);
				if (s.mode == "exclusive") {
					output->Append(",\"routine\":");
					AppendQuoted(output, s.routine);
					if (!s.scanout_role.empty()) {
						output->Append(",\"scanout_role\":");
						AppendQuoted(output, s.scanout_role);
					}
				} else if (s.mode == "pipeline") {
					output->Append(",\"routines\":[");
					for (std::size_t k = 0; k < s.routines.size(); ++k) {
						if (k != 0) output->Append(',');
						AppendQuoted(output, s.routines[k]);
					}
					output->Append("]");
					if (s.max_step_us != 0) {
						output->Append(",\"max_step_us\":");
						output->Append(std::to_string(s.max_step_us));
					}
				}
				output->Append("}");
			};
			emit_slot("perf1", descriptor.cpu.slots.has_perf1, descriptor.cpu.slots.perf1);
			emit_slot("perf0", descriptor.cpu.slots.has_perf0, descriptor.cpu.slots.perf0);
			emit_slot("eff0", descriptor.cpu.slots.has_eff0, descriptor.cpu.slots.eff0);
			output->Append("}");
		}
		if (descriptor.cpu.has_binary) {
			const auto& b = descriptor.cpu.binary;
			output->Append(",\"binary\":{\"file\":");
			AppendQuoted(output, b.file);
			output->Append(",\"size\":");
			output->Append(std::to_string(b.size));
			output->Append(",\"sha256\":");
			AppendQuoted(output, b.sha256);
			output->Append(",\"scratch_bytes\":");
			output->Append(std::to_string(b.scratch_bytes));
			output->Append(",\"shared_bytes\":");
			output->Append(std::to_string(b.shared_bytes));
			if (b.jit_bytes > 0) {
				output->Append(",\"jit_bytes\":");
				output->Append(std::to_string(b.jit_bytes));
			}
			if (!b.jit_exec_slots.empty()) {
				output->Append(",\"jit_exec_slots\":[");
				for (std::size_t k = 0; k < b.jit_exec_slots.size(); ++k) {
					if (k != 0) output->Append(',');
					AppendQuoted(output, b.jit_exec_slots[k]);
				}
				output->Append("]");
			}
			output->Append("}");
		}
		if (descriptor.cpu.has_fpga_coupling) {
			const auto& fc = descriptor.cpu.fpga_coupling;
			output->Append(",\"fpga_coupling\":{");
			bool first_fc = true;
			auto sep = [&]() {
				if (!first_fc) output->Append(',');
				first_fc = false;
			};
			if (!fc.mmio_aperture.empty()) {
				sep();
				output->Append("\"mmio_aperture\":");
				AppendQuoted(output, fc.mmio_aperture);
			}
			if (fc.burst_window) {
				sep();
				output->Append("\"burst_window\":true");
			}
			if (fc.has_hps_window_slice) {
				sep();
				output->Append("\"hps_window_slice\":{\"offset\":");
				output->Append(std::to_string(fc.hps_window_slice.offset));
				output->Append(",\"bytes\":");
				output->Append(std::to_string(fc.hps_window_slice.bytes));
				output->Append("}");
			}
			if (fc.coherent_bytes > 0) {
				sep();
				output->Append("\"coherent_bytes\":");
				output->Append(std::to_string(fc.coherent_bytes));
			}
			if (!fc.fpga_irqs.empty()) {
				sep();
				output->Append("\"fpga_irqs\":[");
				for (std::size_t k = 0; k < fc.fpga_irqs.size(); ++k) {
					if (k != 0) output->Append(',');
					output->Append("{\"line\":");
					output->Append(std::to_string(fc.fpga_irqs[k].line));
					output->Append(",\"target\":");
					AppendQuoted(output, fc.fpga_irqs[k].target);
					output->Append(",\"trigger\":");
					AppendQuoted(output, fc.fpga_irqs[k].trigger);
					output->Append(",\"mode\":");
					AppendQuoted(output, fc.fpga_irqs[k].mode);
					output->Append("}");
				}
				output->Append("]");
			}
			output->Append("}");
		}
		output->Append("}");
	}
	output->Append("}");
}

void AppendError(BoundedOutput* output, const Error& error)
{
	if (error.ok()) {
		output->Append("null");
		return;
	}
	output->Append("{\"code\":");
	AppendQuoted(output, ErrorCodeName(error.code));
	output->Append(",\"message\":");
	AppendQuoted(output, error.message);
	output->Append(",\"phase\":");
	AppendQuoted(output, error.phase.empty() ? "lifecycle" : error.phase);
	if (!error.expected.empty()) {
		output->Append(",\"expected\":");
		AppendQuoted(output, error.expected);
	}
	if (!error.observed.empty()) {
		output->Append(",\"observed\":");
		AppendQuoted(output, error.observed);
	}
	output->Append("}");
}

void AppendCapabilities(BoundedOutput* output, const Status& status)
{
	output->Append(",\"capabilities\":{\"programming_profiles\":[");
	for (std::size_t index = 0;
		index < status.capabilities.programming_profiles.size(); ++index) {
		if (index != 0) output->Append(',');
		AppendQuoted(output, status.capabilities.programming_profiles[index]);
	}
	output->Append("],\"abis\":[");
	for (std::size_t index = 0; index < status.capabilities.abis.size(); ++index) {
		if (index != 0) output->Append(',');
		const SupportedABI& abi = status.capabilities.abis[index];
		output->Append("{\"id\":");
		AppendQuoted(output, abi.id);
		output->Append(",\"major\":");
		output->Append(std::to_string(abi.major));
		output->Append(",\"minor\":");
		output->Append(std::to_string(abi.minor));
		output->Append(",\"interfaces\":[");
		for (std::size_t interface = 0; interface < abi.interfaces.size(); ++interface) {
			if (interface != 0) output->Append(',');
			AppendSupportedInterface(output, abi.interfaces[interface]);
		}
		output->Append("]}");
	}
	output->Append("],\"active_interfaces\":[");
	for (std::size_t index = 0;
		index < status.capabilities.active_interfaces.size(); ++index) {
		if (index != 0) output->Append(',');
		AppendSupportedInterface(output, status.capabilities.active_interfaces[index]);
	}
	output->Append("]");
	if (status.capabilities.rom_linking != 0) {
		output->Append(",\"rom_linking\":");
		output->Append(std::to_string(status.capabilities.rom_linking));
	}
	if (!status.capabilities.pad_actions.empty()) {
		output->Append(",\"pad_actions\":{");
		bool first = true;
		for (const auto& action : status.capabilities.pad_actions) {
			if (!first) output->Append(',');
			first = false;
			AppendQuoted(output, action.first);
			output->Append(':');
			AppendQuoted(output, action.second);
		}
		output->Append("}");
	}
	const auto& media = status.capabilities.media_stream;
	if (!media.interface.id.empty() && status.generation != 0 &&
		!status.active_package.package_id.empty()) {
		output->Append(",\"media_stream\":{\"interface\":");
		AppendSupportedInterface(output, media.interface);
		output->Append(",\"min_bytes\":");
		output->Append(std::to_string(media.min_bytes));
		output->Append(",\"max_bytes\":");
		output->Append(std::to_string(media.max_bytes));
		output->Append(",\"chunk_bytes\":");
		output->Append(std::to_string(media.chunk_bytes));
		output->Append("}");
	}
	// Present for every active fes.computer or fes.core 2.0 generation, empty without media.
	if (status.generation != 0 && !status.active_package.package_id.empty() &&
		(status.active_package.descriptor.abi.id == native::generated::FesComputerABIID ||
		 status.active_package.descriptor.abi.id == "fes.core")) {
		output->Append(",\"media_units\":[");
		for (std::size_t index = 0; index < status.capabilities.media_units.size(); ++index) {
			const MediaUnitCapability& unit = status.capabilities.media_units[index];
			if (index != 0) output->Append(',');
			output->Append("{\"unit\":");
			output->Append(std::to_string(unit.unit));
			output->Append(",\"interface\":");
			AppendSupportedInterface(output, unit.interface);
			output->Append(",\"min_bytes\":");
			output->Append(std::to_string(unit.min_bytes));
			output->Append(",\"max_bytes\":");
			output->Append(std::to_string(unit.max_bytes));
			output->Append(",\"chunk_bytes\":");
			output->Append(std::to_string(unit.chunk_bytes));
			output->Append(",\"state\":");
			AppendQuoted(output, MediaUnitStateName(unit.state));
			if (!unit.saveable) output->Append(",\"saveable\":false");
			if (unit.persistence_mode == "persistent") {
				output->Append(",\"persistence\":{\"mode\":\"persistent\",\"game_id\":");
				AppendQuoted(output, unit.game_id);
				output->Append(",\"base_media_id\":");
				AppendQuoted(output, unit.base_media_id);
				output->Append(",\"revision\":");
				AppendQuoted(output, unit.revision);
				output->Append("}");
			}
			output->Append("}");
		}
		output->Append("]");
	}
	output->Append("}");
}

void AppendActivePackage(BoundedOutput* output, const Status& status)
{
	output->Append(",\"active_package\":");
	if (status.active_package.package_id.empty()) {
		output->Append("null");
		return;
	}
	output->Append("{\"package_id\":");
	AppendQuoted(output, status.active_package.package_id);
	output->Append(",\"descriptor\":");
	AppendDescriptor(output, status.active_package.descriptor);
	const auto& link = status.active_package.rom_link;
	if (!link.rom_id.empty()) {
		output->Append(",\"rom_link\":{\"rom_id\":");
		AppendQuoted(output, link.rom_id);
		output->Append(",\"map_sha256\":");
		AppendQuoted(output, link.map_sha256);
		output->Append(",\"source_sha256\":");
		AppendQuoted(output, link.source_sha256);
		output->Append(",\"source_size\":");
		output->Append(std::to_string(link.source_size));
		output->Append(",\"programmed_sha256\":");
		AppendQuoted(output, link.programmed_sha256);
		output->Append(",\"programmed_size\":");
		output->Append(std::to_string(link.programmed_size));
		output->Append("}");
	}
	const auto& links = status.active_package.rom_links;
	if (!links.sources.empty()) {
		output->Append(",\"rom_links\":{\"sources\":[");
		for (std::size_t i = 0; i < links.sources.size(); ++i) {
			if (i != 0) output->Append(',');
			const auto& source = links.sources[i];
			output->Append("{\"id\":");
			AppendQuoted(output, source.id);
			output->Append(",\"role\":");
			AppendQuoted(output, source.role);
			output->Append(",\"source_sha256\":");
			AppendQuoted(output, source.source_sha256);
			output->Append(",\"source_size\":");
			output->Append(std::to_string(source.source_size));
			output->Append("}");
		}
		output->Append("],\"map_sha256\":");
		AppendQuoted(output, links.map_sha256);
		output->Append(",\"programmed_sha256\":");
		AppendQuoted(output, links.programmed_sha256);
		output->Append(",\"programmed_size\":");
		output->Append(std::to_string(links.programmed_size));
		output->Append("}");
	}
	const auto& static_composition = status.active_package.static_composition;
	if (!static_composition.id.empty()) {
		const auto& c = static_composition;
		output->Append(",\"composition\":{\"composition_id\":");
		AppendQuoted(output, c.id);
		output->Append(",\"package_id\":");
		AppendQuoted(output, c.package_id);
		if (!c.expansion_id.empty()) {
			output->Append(",\"expansion_id\":");
			AppendQuoted(output, c.expansion_id);
		}
		output->Append(",\"base_sha256\":");
		AppendQuoted(output, c.base_sha256);
		output->Append(",\"base_size\":");
		output->Append(std::to_string(c.base_size));
		output->Append(",\"persona_sha256\":");
		AppendQuoted(output, c.persona_sha256);
		output->Append(",\"persona_size\":");
		output->Append(std::to_string(c.persona_size));
		output->Append(",\"control_build_id\":");
		AppendQuoted(output, c.control_build_id);
		output->Append(",\"hardware_id\":");
		output->Append(std::to_string(c.hardware_id));
		output->Append("}");
	}
	const auto& composition = status.active_package.composition;
	if (!composition.id.empty() && static_composition.id.empty()) {
		output->Append(",\"composition\":{\"composition_id\":");
		AppendQuoted(output, composition.id);
		output->Append(",\"package_id\":");
		AppendQuoted(output, composition.package_id);
		if (!composition.parts.empty()) {
			output->Append(",\"layout\":");
			AppendQuoted(output, composition.layout);
			output->Append(",\"parts\":[");
			for (std::size_t i = 0; i < composition.parts.size(); ++i) {
				if (i != 0) output->Append(',');
				output->Append("{\"role\":");
				AppendQuoted(output, composition.parts[i].role);
				output->Append(",\"part_id\":");
				AppendQuoted(output, composition.parts[i].part_id);
				output->Append("}");
			}
			output->Append("]");
		} else if (composition.expansions.empty()) {
			output->Append(",\"expansion_id\":");
			AppendQuoted(output, composition.expansion_id);
		} else {
			output->Append(",\"expansions\":[");
			for (std::size_t i = 0; i < composition.expansions.size(); ++i) {
				if (i != 0) output->Append(',');
				output->Append("{\"slot\":");
				output->Append(std::to_string(composition.expansions[i].slot));
				output->Append(",\"expansion_id\":");
				AppendQuoted(output, composition.expansions[i].expansion_id);
				output->Append("}");
			}
			output->Append("]");
		}
		output->Append(",\"shell_sha256\":");
		AppendQuoted(output, composition.shell_sha256);
		output->Append(",\"payload_sha256\":");
		AppendQuoted(output, composition.payload_sha256);
		output->Append(",\"payload_size\":");
		output->Append(std::to_string(composition.payload_size));
		output->Append("}");
	}
	output->Append(",\"persistence_mode\":");
	AppendQuoted(output, status.core_data.mode);
	output->Append(",\"observed\":{\"abi\":");
	if (status.active_package.observed.abi.id.empty()) output->Append("null");
	else AppendContract(output, status.active_package.observed.abi);
	output->Append(",\"build_id\":");
	AppendIdentity(output, status.active_package.observed.build_id);
	output->Append("}}");
}

void AppendMenuDisplay(BoundedOutput* output, const MenuDisplayStatus& menu)
{
	if (!menu.available && menu.package_id.empty() && menu.error.ok()) return;
	const auto& geometry = menu.geometry;
	output->Append(",\"menu_display\":{\"available\":");
	output->Append(menu.available ? "true" : "false");
	output->Append(",\"package_id\":");
	AppendIdentity(output, menu.package_id);
	if (menu.session) {
		output->Append(",\"session\":true,\"core_generation\":");
		output->Append(std::to_string(menu.core_generation));
		output->Append(",\"focus\":");
		output->Append(menu.launcher_focus ? "\"launcher\"" : "\"machine\"");
		const auto& picture = menu.picture;
		if (picture.w != 0 && picture.h != 0) {
			output->Append(",\"picture\":[");
			output->Append(std::to_string(picture.x));
			output->Append(",");
			output->Append(std::to_string(picture.y));
			output->Append(",");
			output->Append(std::to_string(picture.w));
			output->Append(",");
			output->Append(std::to_string(picture.h));
			output->Append("]");
		}
		if (!menu.paused.empty()) {
			output->Append(",\"paused\":");
			AppendQuoted(output, menu.paused);
		}
	}
	output->Append(",\"generation\":");
	output->Append(std::to_string(menu.generation));
	output->Append(",\"width\":");
	output->Append(std::to_string(geometry.width));
	output->Append(",\"height\":");
	output->Append(std::to_string(geometry.height));
	output->Append(",\"stride\":");
	output->Append(std::to_string(geometry.stride));
	output->Append(",\"byte_count\":");
	output->Append(std::to_string(geometry.frame_bytes));
	output->Append(",\"slot_bytes\":");
	output->Append(std::to_string(geometry.slot_bytes));
	output->Append(",\"slots\":");
	output->Append(std::to_string(native::generated::FesApplicationMenuSlotCount));
	output->Append(",\"format\":\"bgrx8888\",\"displayed_sequence\":");
	output->Append(std::to_string(menu.displayed_sequence));
	if (menu.frame_mapping) output->Append(",\"frame_mapping\":true");
	// What the display and transmitter reported the last time they were read,
	// present only once a health check has measured them. A client that does
	// not know the member leaves it alone; a client that does must not accept
	// an unchanged frame while it says scanout is gone.
	if (menu.live.read) {
		const auto& live = menu.live;
		output->Append(",\"live\":{\"enabled\":");
		output->Append(live.enabled ? "true" : "false");
		output->Append(",\"faulted\":");
		output->Append(live.faulted ? "true" : "false");
		output->Append(",\"quiesced\":");
		output->Append(live.quiesced ? "true" : "false");
		// A sample of the register, for logs and diagnostics. It is not what a
		// client compares against the sequence its own present returned: this
		// was read when the check ran, the present happened afterwards, and the
		// two instants disagree by design. "scanout_frame" is the comparison.
		output->Append(",\"displayed_sequence\":");
		output->Append(std::to_string(live.displayed_sequence));
		// The runtime's own verdict on whether scanout is showing the committed
		// frame, made where both numbers are read together. "unknown" means no
		// measurement describes the frame now on the wire, which a present makes
		// true until the next check; only "mismatched" is a loss.
		output->Append(",\"scanout_frame\":\"");
		output->Append(MenuScanoutFrameName(live.scanout_frame));
		output->Append("\"");
		// The absolute hardware counter, not the per-present delta that the
		// sibling "underflows" carries, so it takes its own name.
		output->Append(",\"underflows_total\":");
		output->Append(std::to_string(live.underflows_total));
		// Not a register read but the runtime's own verdict on it: this loss gets
		// no further reactivation, either because one already ran for it and did
		// not clear it or because the bounded budget is spent. A client that
		// presents to force recovery only spends from the present path the budget
		// this policy kept, and must not read "available" as a picture either.
		output->Append(",\"recovery_abandoned\":");
		output->Append(live.recovery_abandoned ? "true" : "false");
		// The transmitter reads succeed or fail together, so they are one
		// object: a client cannot see two of the four and guess at the rest.
		if (live.link) {
			output->Append(",\"transmitter\":{\"hot_plug\":");
			output->Append(live.hot_plug ? "true" : "false");
			output->Append(",\"rx_sense\":");
			output->Append(live.rx_sense ? "true" : "false");
			output->Append(",\"pll_lock\":");
			output->Append(live.pll_lock ? "true" : "false");
			output->Append(",\"vic\":");
			output->Append(std::to_string(live.vic));
			output->Append("}");
		}
		output->Append("}");
	}
	output->Append(",\"underflows\":");
	output->Append(std::to_string(menu.underflows));
	output->Append(",\"error\":");
	AppendError(output, menu.error);
	output->Append("}");
}

void AppendMenuFrame(BoundedOutput* output, const MenuFrameReply* menu_frame)
{
	if (!menu_frame) return;
	using Kind = MenuFrameReply::Kind;
	output->Append(",\"menu_frame\":{\"generation\":");
	output->Append(std::to_string(menu_frame->generation));
	if (menu_frame->kind == Kind::granted) {
		output->Append(",\"format\":\"bgrx8888\",\"slots\":");
		output->Append(std::to_string(native::generated::FesApplicationMenuSlotCount));
		output->Append(",\"slot_bytes\":");
		output->Append(std::to_string(native::generated::FesApplicationMenuSlotBytes));
		if (menu_frame->frame_mapping) output->Append(",\"frame_mapping\":true");
		if (menu_frame->blitter) {
			output->Append(",\"blitter\":{\"minor\":");
			output->Append(std::to_string(menu_frame->blitter_minor));
			output->Append(",\"list_offset\":");
			output->Append(std::to_string(native::generated::FesApplicationMenuBlitListOffset));
			output->Append(",\"commands\":");
			output->Append(std::to_string(native::generated::FesApplicationMenuBlitCommandCount));
			output->Append(",\"command_bytes\":");
			output->Append(std::to_string(native::generated::FesApplicationMenuBlitCommandBytes));
			output->Append(",\"heap_offset\":");
			output->Append(std::to_string(native::generated::FesApplicationMenuBlitHeapOffset));
			output->Append(",\"heap_bytes\":");
			output->Append(std::to_string(native::generated::FesApplicationMenuBlitHeapBytes));
			output->Append("}");
		}
	} else {
		output->Append(",\"slot\":");
		output->Append(std::to_string(menu_frame->slot));
		if (menu_frame->kind == Kind::prepared) {
			output->Append(",\"preparation\":");
			output->Append(std::to_string(menu_frame->preparation));
		}
	}
	if (menu_frame->kind == Kind::presented) {
		output->Append(",\"displayed_sequence\":");
		output->Append(std::to_string(menu_frame->displayed_sequence));
		output->Append(",\"underflows\":");
		output->Append(std::to_string(menu_frame->underflows));
		output->Append(",\"timing\":{\"clean_us\":");
		output->Append(std::to_string(menu_frame->clean_us));
		output->Append(",\"blit_us\":");
		output->Append(std::to_string(menu_frame->blit_us));
		output->Append(",\"submit_us\":");
		output->Append(std::to_string(menu_frame->submit_us));
		output->Append(",\"scanout_wait_us\":");
		output->Append(std::to_string(menu_frame->scanout_wait_us));
		output->Append("}");
	}
	output->Append("}");
}

void AppendInspectedPackage(BoundedOutput* output, const CorePackageInspection* inspection)
{
	output->Append(",\"inspected_package\":");
	if (inspection == nullptr) {
		output->Append("null");
		return;
	}
	output->Append("{\"package_id\":");
	AppendQuoted(output, inspection->package_id);
	output->Append(",\"descriptor\":");
	AppendDescriptor(output, inspection->descriptor);
	output->Append(",\"persistence_layout\":");
	if (inspection->persistence_layout.id.empty())
		output->Append("null");
	else
		AppendContract(output, inspection->persistence_layout);
	output->Append(",\"compatible\":");
	output->Append(inspection->compatible ? "true" : "false");
	output->Append(",\"compatibility_error\":");
	AppendError(output, inspection->compatibility_error);
	output->Append("}");
}

void AppendCoreData(BoundedOutput* output, const CoreData* core_data)
{
	if (core_data == nullptr) return;
	output->Append(",\"core_data\":{\"package_id\":");
	AppendQuoted(output, core_data->package_id);
	output->Append(",\"core_id\":");
	AppendQuoted(output, core_data->core_id);
	output->Append(",\"layout\":");
	if (core_data->layout.id.empty())
		output->Append("null");
	else
		AppendContract(output, core_data->layout);
	output->Append(",\"mode\":");
	AppendQuoted(output, core_data->mode);
	output->Append(",\"revision\":");
	AppendQuoted(output, core_data->revision);
	if (core_data->game_id.empty()) {
		output->Append(",\"paddle_speed\":");
		output->Append(std::to_string(core_data->paddle_speed));
		output->Append(",\"best_rally\":");
		output->Append(std::to_string(core_data->best_rally));
	} else if (core_data->layout.id == native::generated::FesComputerInterfacePcxtMachineID) {
		// A per-game PC/XT record: its game and next-launch settings.
		const PcxtMachineSettings m = native::PcxtSettings(core_data->words);
		output->Append(",\"game_id\":");
		AppendQuoted(output, core_data->game_id);
		output->Append(",\"pcxt_machine\":{\"video_card\":" + std::to_string(m.video_card) +
			",\"mono_tint\":" + std::to_string(m.mono_tint) + "}");
	} else if (core_data->layout.id == native::generated::FesComputerInterfaceMachineModelID) {
		// A per-game record of a family core: its game and next-launch settings.
		const MachineModelSettings m = native::ModelSettings(core_data->words);
		output->Append(",\"game_id\":");
		AppendQuoted(output, core_data->game_id);
		output->Append(",\"machine_model\":{\"model\":" + std::to_string(m.model) +
			",\"memory\":" + std::to_string(m.memory) + "}");
	} else {
		// A per-game pc386 record: its game and next-launch settings.
		const Pc386MachineSettings m = native::Pc386Settings(core_data->words);
		output->Append(",\"game_id\":");
		AppendQuoted(output, core_data->game_id);
		output->Append(",\"machine\":{\"preset\":" + std::to_string(m.preset) +
			",\"frequency\":" + std::to_string(m.frequency) +
			",\"code_profile\":" + std::to_string(m.code_profile) +
			",\"turbo\":" + std::to_string(m.turbo) +
			",\"sb_base\":" + std::to_string(m.sb_base) +
			",\"sb_irq\":" + std::to_string(m.sb_irq) +
			",\"sb_dma\":" + std::to_string(m.sb_dma) +
			(m.gameport != 0 ? ",\"gameport\":" + std::to_string(m.gameport) : std::string()) + "}");
	}
	output->Append("}");
}

void AppendMediaData(BoundedOutput* output, const MediaDataInspection* media_data)
{
	if (media_data == nullptr) return;
	output->Append(",\"media_data\":{\"state\":");
	AppendQuoted(output, media_data->state);
	output->Append(",\"revision\":");
	AppendQuoted(output, media_data->revision);
	output->Append(",\"bytes\":" + std::to_string(media_data->bytes));
	output->Append(media_data->changed ? ",\"changed\":true}" : ",\"changed\":false}");
}

void AppendCpuHdmiStage(BoundedOutput* output, const char* name, const CpuHdmiStageStats& s)
{
	output->Append(",\"");
	output->Append(name);
	output->Append("\":{\"calls\":");
	output->Append(std::to_string(s.calls));
	output->Append(",\"total_ns\":");
	output->Append(std::to_string(s.total_ns));
	output->Append(",\"min_ns\":");
	output->Append(std::to_string(s.min_ns));
	output->Append(",\"max_ns\":");
	output->Append(std::to_string(s.max_ns));
	output->Append("}");
}

const char* CpuHdmiDeliveryModeName(CpuHdmiDeliveryMode mode)
{
	switch (mode) {
	case CpuHdmiDeliveryMode::frame: return "frame";
	case CpuHdmiDeliveryMode::stripe: return "stripe";
	case CpuHdmiDeliveryMode::beam: return "beam";
	}
	return "frame";
}

const char* CpuHdmiCrtModeName(CpuHdmiCrtMode crt)
{
	switch (crt) {
	case CpuHdmiCrtMode::none: return "none";
	case CpuHdmiCrtMode::scanlines: return "scanlines";
	case CpuHdmiCrtMode::grille: return "grille";
	case CpuHdmiCrtMode::shadow_mask: return "shadow_mask";
	case CpuHdmiCrtMode::crt_full: return "crt_full";
	}
	return "none";
}

void AppendCpuHdmi(BoundedOutput* output, const CpuHdmiStatus* cpu_hdmi)
{
	if (!cpu_hdmi) return;
	output->Append(",\"cpu_hdmi\":{\"state\":");
	AppendQuoted(output, cpu_hdmi->state);
	if (!cpu_hdmi->error.empty()) {
		output->Append(",\"error\":");
		AppendQuoted(output, cpu_hdmi->error);
	}
	output->Append(",\"scale\":");
	AppendQuoted(output, cpu_hdmi->scale == CpuHdmiScaleMode::nearest ? "nearest" : "bilinear");
	output->Append(",\"mode\":");
	AppendQuoted(output, CpuHdmiDeliveryModeName(cpu_hdmi->mode));
	output->Append(",\"stripes\":");
	output->Append(std::to_string(cpu_hdmi->stripes));
	output->Append(",\"crt\":");
	AppendQuoted(output, CpuHdmiCrtModeName(cpu_hdmi->crt));
	output->Append(",\"cpu\":");
	output->Append(std::to_string(cpu_hdmi->cpu));
	output->Append(",\"realtime_active\":");
	output->Append(cpu_hdmi->realtime_active ? "true" : "false");
	output->Append(",\"hardware_stripe_progress\":");
	output->Append(cpu_hdmi->hardware_stripe_progress ? "true" : "false");
	output->Append(",\"hardware_raster_beacon\":");
	output->Append(cpu_hdmi->hardware_raster_beacon ? "true" : "false");
	output->Append(",\"poll_us\":");
	output->Append(std::to_string(cpu_hdmi->poll_us));
	output->Append(",\"source_width\":");
	output->Append(std::to_string(cpu_hdmi->source_width));
	output->Append(",\"source_height\":");
	output->Append(std::to_string(cpu_hdmi->source_height));
	output->Append(",\"wall_ns\":");
	output->Append(std::to_string(cpu_hdmi->wall_ns));
	output->Append(",\"frames_presented\":");
	output->Append(std::to_string(cpu_hdmi->frames_presented));
	output->Append(",\"source_frames_observed\":");
	output->Append(std::to_string(cpu_hdmi->source_frames_observed));
	output->Append(",\"source_frames_skipped\":");
	output->Append(std::to_string(cpu_hdmi->source_frames_skipped));
	output->Append(",\"slot_races\":");
	output->Append(std::to_string(cpu_hdmi->slot_races));
	output->Append(",\"underflows\":");
	output->Append(std::to_string(cpu_hdmi->underflows));
	output->Append(",\"stripes_rendered\":");
	output->Append(std::to_string(cpu_hdmi->stripes_rendered));
	output->Append(",\"beam_waits\":");
	output->Append(std::to_string(cpu_hdmi->beam_waits));
	output->Append(",\"min_beam_margin_lines\":");
	output->Append(std::to_string(cpu_hdmi->min_beam_margin_lines));
	output->Append(",\"last_source_sequence\":");
	output->Append(std::to_string(cpu_hdmi->last_source_sequence));
	output->Append(",\"last_displayed_sequence\":");
	output->Append(std::to_string(cpu_hdmi->last_displayed_sequence));
	output->Append(",\"last_raster_v\":");
	output->Append(std::to_string(cpu_hdmi->last_raster_v));
	AppendCpuHdmiStage(output, "capture_wait", cpu_hdmi->capture_wait);
	AppendCpuHdmiStage(output, "scale_write", cpu_hdmi->scale_write);
	AppendCpuHdmiStage(output, "publish", cpu_hdmi->publish);
	AppendCpuHdmiStage(output, "scanout_wait", cpu_hdmi->scanout_wait);
	AppendCpuHdmiStage(output, "capture_to_publish", cpu_hdmi->capture_to_publish);
	AppendCpuHdmiStage(output, "capture_to_displayed", cpu_hdmi->capture_to_displayed);
	AppendCpuHdmiStage(output, "frame_interval", cpu_hdmi->frame_interval);
	AppendCpuHdmiStage(output, "stripe_wait", cpu_hdmi->stripe_wait);
	AppendCpuHdmiStage(output, "beam_wait", cpu_hdmi->beam_wait);
	AppendCpuHdmiStage(output, "stripe_to_scanout", cpu_hdmi->stripe_to_scanout);
	output->Append("}");
}

void AppendHdmiPrShell(BoundedOutput* output, const HdmiPrShellStatus* shell)
{
	if (!shell) return;
	output->Append(",\"hdmi_pr_shell\":{\"supported\":");
	output->Append(shell->supported ? "true" : "false");
	output->Append(",\"active\":");
	output->Append(shell->active ? "true" : "false");
	output->Append(",\"poisoned\":");
	output->Append(shell->poisoned ? "true" : "false");
	output->Append(",\"scanout_active\":");
	output->Append(shell->scanout_active ? "true" : "false");
	output->Append(",\"window_open\":");
	output->Append(shell->window_open ? "true" : "false");
	output->Append(",\"core_running\":");
	output->Append(shell->core_running ? "true" : "false");
	output->Append(",\"active_persona_id\":");
	output->Append(std::to_string(shell->active_persona_id));
	output->Append(",\"observed_caps\":");
	output->Append(std::to_string(shell->observed_caps));
	output->Append(",\"hot_swap_count\":");
	output->Append(std::to_string(shell->hot_swap_count));
	output->Append(",\"build_id\":");
	AppendQuoted(output, shell->build_id);
	output->Append(",\"control_build_id\":");
	AppendQuoted(output, shell->control_build_id);
	output->Append(",\"package_id\":");
	AppendQuoted(output, shell->package_id);
	output->Append(",\"signature_key_id\":");
	AppendQuoted(output, shell->signature_key_id);
	output->Append(",\"active_persona\":");
	AppendQuoted(output, shell->active_persona);
	output->Append(",\"active_core_id\":");
	AppendQuoted(output, shell->active_core_id);
	output->Append(",\"personas\":[");
	for (std::size_t i = 0; i < shell->personas.size(); ++i) {
		if (i > 0) output->Append(",");
		AppendQuoted(output, shell->personas[i]);
	}
	output->Append("]}");
}

void AppendFrameCapture(BoundedOutput* output, const FrameCaptureReply* frame)
{
	if (!frame) return;
	output->Append(",\"frame_capture\":{\"source\":");
	AppendQuoted(output, frame->source);
	output->Append(",\"capture_format\":");
	AppendQuoted(output, frame->capture_format);
	output->Append(",\"pixel_format\":\"rgb24\",\"width\":");
	output->Append(std::to_string(frame->width));
	output->Append(",\"height\":");
	output->Append(std::to_string(frame->height));
	output->Append(",\"stride\":");
	output->Append(std::to_string(frame->stride));
	output->Append(",\"byte_count\":");
	output->Append(std::to_string(frame->byte_count));
	output->Append(",\"sequence\":");
	output->Append(std::to_string(frame->sequence));
	output->Append(",\"monotonic_ns\":");
	output->Append(std::to_string(frame->monotonic_ns));
	output->Append("}");
}

void AppendCoreOptions(BoundedOutput* output, const std::vector<CoreOption>* options)
{
	if (!options) return;
	output->Append(",\"core_options\":[");
	for (const CoreOption& option : *options) {
		if (&option != options->data()) output->Append(',');
		output->Append("{\"id\":");
		output->Append(std::to_string(option.id));
		if (!option.page.empty()) {
			output->Append(",\"page\":");
			AppendQuoted(output, option.page);
		}
		output->Append(",\"label\":");
		AppendQuoted(output, option.label);
		output->Append(",\"values\":[");
		for (const std::string& value : option.values) {
			if (&value != option.values.data()) output->Append(',');
			AppendQuoted(output, value);
		}
		output->Append("],\"value\":");
		output->Append(std::to_string(option.value));
		if (option.disabled) output->Append(",\"disabled\":true");
		if (option.next_launch) output->Append(",\"next_launch\":true");
		output->Append("}");
	}
	output->Append("]");
}

void AppendDisplayEdid(BoundedOutput* output, const DisplayEdid& edid)
{
	static const char hex[] = "0123456789abcdef";
	const char* result = "reading";
	switch (edid.result) {
	case DisplayEdid::Result::reading: break;
	case DisplayEdid::Result::complete: result = "complete"; break;
	case DisplayEdid::Result::none: result = "none"; break;
	case DisplayEdid::Result::no_acknowledge: result = "no_acknowledge"; break;
	}
	output->Append(",\"display_edid\":{\"result\":");
	AppendQuoted(output, result);
	if (edid.result == DisplayEdid::Result::complete) {
		output->Append(",\"edid_hex\":\"");
		for (const std::uint8_t byte : edid.bytes) {
			output->Append(hex[byte >> 4]);
			output->Append(hex[byte & 0x0f]);
		}
		output->Append("\"");
	}
	output->Append("}");
}

bool TryEncodeProtocol2Response(bool ok, const Status& status, const std::string& version,
	const CorePackageInspection* inspection, const CoreData* core_data, const MenuFrameReply* menu_frame,
	const MediaDataInspection* media_data, const NativeCaptureStatus* capture,
	const CpuHdmiStatus* cpu_hdmi, const HdmiPrShellStatus* hdmi_pr_shell,
	const FrameCaptureReply* frame_capture, const AudioCaptureReply* audio_capture,
	const std::vector<CoreOption>* core_options, const DisplayEdid* display_edid, std::string* response)
{
	if (!status.active_package.composition.id.empty() && !status.active_package.static_composition.id.empty()) return false;
	BoundedOutput output(kMaximumResponsePayloadBytes);
	output.Append("{\"protocol\":2,\"ok\":");
	output.Append(ok ? "true" : "false");
	output.Append(",\"state\":");
	AppendQuoted(&output, StateName(status.state));
	output.Append(",\"execution\":");
	AppendQuoted(&output, ExecutionName(status.execution));
	output.Append(",\"system\":");
	AppendIdentity(&output, status.system);
	output.Append(",\"core\":");
	AppendIdentity(&output, status.core);
	output.Append(",\"error\":");
	AppendError(&output, status.error);
	output.Append(",\"version\":");
	AppendQuoted(&output, version);
	AppendCapabilities(&output, status);
	AppendActivePackage(&output, status);
	AppendMenuDisplay(&output, status.menu_display);
	AppendMenuFrame(&output, menu_frame);
	output.Append(",\"runtime_instance\":");
	if (status.runtime_instance.empty()) output.Append("null");
	else AppendQuoted(&output, status.runtime_instance);
	output.Append(",\"generation\":");
	if (status.generation == 0) output.Append("null");
	else output.Append(std::to_string(status.generation));
	AppendInspectedPackage(&output, inspection);
	AppendCoreData(&output, core_data);
	AppendMediaData(&output, media_data);
	if (capture) {
		output.Append(",\"capture_id\":");
		AppendQuoted(&output, capture->id);
		output.Append(",\"capture_state\":");
		AppendQuoted(&output, capture->state);
		if (!capture->error.empty()) {
			output.Append(",\"capture_error\":");
			AppendQuoted(&output, capture->error);
		}
	}
	AppendCpuHdmi(&output, cpu_hdmi);
	AppendHdmiPrShell(&output, hdmi_pr_shell);
	AppendFrameCapture(&output, frame_capture);
	if (audio_capture) {
		output.Append(",\"audio_capture\":{\"source\":");
		AppendQuoted(&output, audio_capture->source);
		output.Append(",\"sample_rate\":");
		output.Append(std::to_string(audio_capture->sample_rate));
		output.Append(",\"channels\":");
		output.Append(std::to_string(audio_capture->channels));
		output.Append(",\"sample_format\":\"s16le\",\"frames\":");
		output.Append(std::to_string(audio_capture->frames));
		output.Append(",\"byte_count\":");
		output.Append(std::to_string(audio_capture->byte_count));
		output.Append(",\"first_sequence\":");
		output.Append(std::to_string(audio_capture->first_sequence));
		output.Append(",\"sequence\":");
		output.Append(std::to_string(audio_capture->sequence));
		output.Append(",\"monotonic_ns\":");
		output.Append(std::to_string(audio_capture->monotonic_ns));
		output.Append("}");
	}
	AppendCoreOptions(&output, core_options);
	if (display_edid) AppendDisplayEdid(&output, *display_edid);
	output.Append("}");
	if (!output.ok()) return false;
	*response = output.Take();
	return true;
}

} // namespace

std::string EncodeDreamcastLaunch(const std::string& path, const std::string& id,
	const DreamcastLaunchFiles& files)
{
	BoundedOutput output(kMaximumResponseLineBytes);
	output.Append("{\"protocol\":2,\"operation\":\"load_dreamcast_core\"");
	output.Append(",\"package_path\":"); AppendQuoted(&output, path);
	output.Append(",\"package_id\":"); AppendQuoted(&output, id);
	output.Append(",\"bios_path\":"); AppendQuoted(&output, files.bios_path);
	output.Append(",\"gdi_path\":"); AppendQuoted(&output, files.gdi_path);
	if (!files.flash_path.empty()) {
		output.Append(",\"flash_path\":"); AppendQuoted(&output, files.flash_path);
	}
	output.Append("}");
	return output.Take();
}

std::string EncodeResponse(std::int64_t, bool ok, const Status& status,
	const std::string& version, const CorePackageInspection* inspected_package,
	const CoreData* core_data, const MenuFrameReply* menu_frame, const MediaDataInspection* media_data,
	const NativeCaptureStatus* capture, 	const CpuHdmiStatus* cpu_hdmi, const HdmiPrShellStatus* hdmi_pr_shell,
	const FrameCaptureReply* frame_capture, const AudioCaptureReply* audio_capture,
	const std::vector<CoreOption>* core_options, const DisplayEdid* display_edid)
{
	std::string response;
	if (TryEncodeProtocol2Response(ok, status, version, inspected_package, core_data, menu_frame, media_data, capture, cpu_hdmi, hdmi_pr_shell, frame_capture, audio_capture, core_options, display_edid, &response))
		return response;
	Status fallback = status;
	fallback.system.clear();
	fallback.core.clear();
	fallback.active_package = {};
	fallback.capabilities.active_interfaces.clear();
	fallback.generation = 0;
	fallback.error = {ErrorCode::io_failed,
		"response exceeds 65536 bytes", "lifecycle"};
	if (TryEncodeProtocol2Response(false, fallback, "-", nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &response))
		return response;
	return "{\"protocol\":2,\"ok\":false,\"state\":\"idle\","
		"\"execution\":\"none\",\"system\":null,\"core\":null,"
		"\"error\":{\"code\":\"io_failed\","
		"\"message\":\"response exceeds 65536 bytes\","
		"\"phase\":\"lifecycle\"},\"version\":\"-\","
		"\"capabilities\":{\"programming_profiles\":[],\"abis\":[],"
		"\"active_interfaces\":[]},\"active_package\":null,"
		"\"runtime_instance\":null,\"generation\":null,\"inspected_package\":null}";
}

} // namespace daemon
} // namespace mister
