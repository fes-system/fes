// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "daemon/protocol_internal.hpp"
#include "native/pc386_serial.hpp"
#include "native/pc386_net.hpp"

#include <utility>

#include "native/ata_disk.hpp"
#include "native/atari_st_geometry.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/media_data.hpp"

namespace mister {
namespace daemon {
namespace detail {
namespace {

Error ParseLibraryInitialMedia(const json::Value& initial, Request* parsed)
{
	if (initial.type != json::Type::object)
		return Invalid("initial_media requires a core load and object");
	Error error;
	const char* keys[] = {"path", "size", "unit", "data_root", "game_id", "base_media_id"};
	if (!HasOnly(initial, keys, 6, &error)) return error;
	const std::string *path = nullptr, *media_root = nullptr, *game = nullptr, *base = nullptr;
	if (!StringMember(initial, "path", &path, &error) ||
		!StringMember(initial, "data_root", &media_root, &error) ||
		!StringMember(initial, "game_id", &game, &error) ||
		!StringMember(initial, "base_media_id", &base, &error))
		return error;
	if (!Path(*path) || !Path(*media_root) || !PackageID(*base) ||
		!native::ValidLibraryGameID(*game) ||
		!BoundedInteger(Find(initial, "unit"), 0, 0) ||
		!BoundedInteger(Find(initial, "size"),
			native::generated::FesComputerPcxtFloppyBytes,
			native::generated::FesComputerPcxtFloppyBytes))
		return Invalid("invalid initial PC/XT disk");
	parsed->has_initial_media = true;
	parsed->initial_media.path = *path;
	parsed->initial_media.data_root = *media_root;
	parsed->initial_media.size = native::generated::FesComputerPcxtFloppyBytes;
	parsed->initial_media.binding = {*game, *base, 0};
	return {};
}

Error ParseLibraryFloppies(const json::Value& root, const json::Value& floppies, Request* parsed)
{
	// pc386's launch disks: at most one each for A: (unit 1) and
	// B: (unit 2), each a loaded image and media-data root, bound
	// to the request's game as the ATA disk is.
	Error error;
	const auto* launch_game = Find(root, "game_id");
	if (floppies.type != json::Type::array || floppies.array.empty() ||
		floppies.array.size() > 2 || !launch_game || launch_game->type != json::Type::string)
		return Invalid("floppies must list one or two launch disks of the request's game");
	for (const auto& floppy : floppies.array) {
		const char* keys[] = {"unit", "path", "size", "data_root", "base_media_id", "write_protected"};
		if (floppy.type != json::Type::object || !HasOnly(floppy, keys, 6, &error))
			return Invalid("invalid launch floppy");
		const std::string *path = nullptr, *media_root = nullptr, *base = nullptr;
		const std::string* game = &launch_game->string_value;
		if (!StringMember(floppy, "path", &path, &error) ||
			!StringMember(floppy, "data_root", &media_root, &error) ||
			!StringMember(floppy, "base_media_id", &base, &error))
			return error;
		const auto* unit = Find(floppy, "unit");
		const auto* size = Find(floppy, "size");
		if (!Path(*path) || !Path(*media_root) || !PackageID(*base) ||
			!native::ValidLibraryGameID(*game) ||
			!BoundedInteger(unit, native::generated::FesComputerPcFloppyUnitA,
				native::generated::FesComputerPcFloppyUnitB) ||
			!BoundedInteger(size, 0, native::generated::FesComputerMediaMaxBytes) ||
			!native::PcFloppySizeAdmitted(static_cast<std::size_t>(size->integer_value)))
			return Invalid("invalid launch floppy path, identity or size");
		InitialComputerMedia media;
		media.path = *path;
		media.data_root = *media_root;
		media.size = static_cast<std::uint32_t>(size->integer_value);
		media.binding = {*game, *base, static_cast<std::uint8_t>(unit->integer_value)};
		if (const auto* protect = Find(floppy, "write_protected")) {
			if (protect->type != json::Type::boolean)
				return Invalid("write_protected must be boolean");
			media.binding.write_protected = protect->boolean_value;
		}
		for (const auto& other : parsed->floppies)
			if (other.binding.unit == media.binding.unit)
				return Invalid("one launch disk per drive");
		parsed->floppies.push_back(std::move(media));
	}
	return {};
}

Error ParseLibraryCdImage(const json::Value& cd, Request* parsed)
{
	Error error;
	const char* keys[] = {"path", "size", "base_media_id", "data_root"};
	if (cd.type != json::Type::object || !HasOnly(cd, keys, 4, &error))
		return Invalid("invalid launch CD image");
	const std::string *path = nullptr, *base = nullptr, *media_root = nullptr;
	if (!StringMember(cd, "path", &path, &error) ||
		!StringMember(cd, "base_media_id", &base, &error))
		return error;
	const auto* size = Find(cd, "size");
	if (!Path(*path) || !PackageID(*base) ||
		!BoundedInteger(size, native::generated::FesComputerAtapiCdMinBytes,
			native::generated::FesComputerAtapiCdMaxBytes))
		return Invalid("invalid launch CD image path, digest or size");
	if (Find(cd, "data_root")) {
		if (!StringMember(cd, "data_root", &media_root, &error)) return error;
		if (!Path(*media_root)) return Invalid("invalid launch CD save root");
		parsed->cd_image.data_root = *media_root;
	}
	parsed->cd_image.path = *path;
	parsed->cd_image.base_media_id = *base;
	parsed->cd_image.size = static_cast<std::uint64_t>(size->integer_value);
	parsed->has_cd_image = true;
	return {};
}

Error ParseLibraryMidi(const json::Value& midi, Request* parsed)
{
	Error error;
	const char* keys[] = {"enabled", "soundfont_path"};
	if (midi.type != json::Type::object || !HasOnly(midi, keys, 2, &error))
		return Invalid("invalid MIDI configuration");
	Pc386MidiConfig cfg;
	if (const auto* enabled = Find(midi, "enabled")) {
		if (enabled->type != json::Type::boolean)
			return Invalid("midi.enabled must be boolean");
		cfg.enabled = enabled->boolean_value;
	}
	if (const auto* sf = Find(midi, "soundfont_path")) {
		if (sf->type != json::Type::string)
			return Invalid("midi.soundfont_path must be string");
		if (!sf->string_value.empty() && !Path(sf->string_value))
			return Invalid("invalid midi.soundfont_path");
		cfg.soundfont_path = sf->string_value;
	}
	parsed->midi = std::move(cfg);
	parsed->has_midi = true;
	return {};
}

Error ParseLibrarySerial(const json::Value& serial, Request* parsed)
{
	Error error;
	const char* keys[] = {"mode", "remote", "listen_port", "turbo_baud"};
	if (serial.type != json::Type::object || !HasOnly(serial, keys, 4, &error))
		return Invalid("invalid serial configuration");
	Pc386SerialConfig cfg;
	const std::string* mode = nullptr;
	if (!StringMember(serial, "mode", &mode, &error))
		return Invalid("serial.mode must be string");
	cfg.mode = *mode;
	if (const auto* remote = Find(serial, "remote")) {
		if (remote->type != json::Type::string)
			return Invalid("serial.remote must be string");
		cfg.remote = remote->string_value;
	}
	if (const auto* listen_port = Find(serial, "listen_port")) {
		if (!BoundedInteger(listen_port, 0, 65535))
			return Invalid("serial.listen_port must be 0..65535");
		cfg.listen_port = static_cast<std::uint16_t>(listen_port->integer_value);
	}
	if (const auto* turbo = Find(serial, "turbo_baud")) {
		if (turbo->type != json::Type::boolean)
			return Invalid("serial.turbo_baud must be boolean");
		cfg.turbo_baud = turbo->boolean_value;
	}
	std::string validation_error;
	if (!native::ValidatePc386SerialConfig(cfg, &validation_error))
		return Invalid(validation_error);
	parsed->serial = std::move(cfg);
	parsed->has_serial = true;
	return {};
}

Error ParseLibraryNet(const json::Value& net, Request* parsed)
{
	Error error;
	const char* keys[] = {"mode", "remote", "listen_port", "mac"};
	if (net.type != json::Type::object || !HasOnly(net, keys, 4, &error))
		return Invalid("invalid net configuration");
	Pc386NetConfig cfg;
	const std::string* mode = nullptr;
	if (!StringMember(net, "mode", &mode, &error))
		return error;
	cfg.mode = *mode;
	if (const auto* remote = Find(net, "remote")) {
		if (remote->type != json::Type::string)
			return Invalid("net.remote must be string");
		cfg.remote = remote->string_value;
	}
	if (const auto* port = Find(net, "listen_port")) {
		if (!BoundedInteger(port, 0, 65535))
			return Invalid("net.listen_port must be 0..65535");
		cfg.listen_port = static_cast<std::uint16_t>(port->integer_value);
	}
	if (const auto* mac = Find(net, "mac")) {
		if (mac->type != json::Type::string)
			return Invalid("net.mac must be string");
		cfg.mac = mac->string_value;
	}
	std::string err;
	if (!native::ValidatePc386NetConfig(cfg, &err))
		return Invalid(err);
	parsed->net = std::move(cfg);
	parsed->has_net = true;
	return {};
}

Error ParseLibraryAtaDisk(const json::Value& root, const json::Value& disk, Request* parsed)
{
	// The prepared base image of a fes.media.ata-disk package and its
	// game's chunk-delta root; it binds to the request's game_id.
	// DE25 paged ATA packages accept up to 2 GiB, or 128 GiB less a sector
	// with fes.fabric.de25-ata-paged-large, and optional BIOS
	// CMOS 39h translation (0=none, 1=lba, 2=large, 3=rechs);
	// PrepareAtaDisk enforces the active package's exact limit.
	Error error;
	const char* keys[] = {"path", "size", "base_media_id", "data_root", "cylinders", "heads",
		"sectors_per_track", "translation"};
	if (disk.type != json::Type::object || !HasOnly(disk, keys, 8, &error))
		return Invalid("invalid ATA disk");
	const std::string *path = nullptr, *base = nullptr, *media_root = nullptr;
	if (!StringMember(disk, "path", &path, &error) ||
		!StringMember(disk, "base_media_id", &base, &error) ||
		!StringMember(disk, "data_root", &media_root, &error))
		return error;
	const auto* size = Find(disk, "size");
	const auto* cylinders = Find(disk, "cylinders");
	const auto* heads = Find(disk, "heads");
	const auto* sectors = Find(disk, "sectors_per_track");
	std::uint8_t translation = 0;
	if (const auto* trans = Find(disk, "translation")) {
		if (!BoundedInteger(trans, 0, native::generated::FesDe25AtaPagedTranslationRechs))
			return Invalid("invalid ATA disk paths, identity or geometry");
		translation = static_cast<std::uint8_t>(trans->integer_value);
	}
	if (!Path(*path) || !Path(*media_root) || !PackageID(*base) || !Find(root, "game_id") ||
		!BoundedInteger(size, 0, native::kAtaDiskLargeMaxBytes) ||
		!BoundedInteger(cylinders, 0, 0xffff) || !BoundedInteger(heads, 0, 0xffff) ||
		!BoundedInteger(sectors, 0, 0xffff) ||
		!native::ValidAtaDiskGeometry(static_cast<std::uint64_t>(size->integer_value),
			static_cast<std::uint32_t>(cylinders->integer_value),
			static_cast<std::uint32_t>(heads->integer_value),
			static_cast<std::uint32_t>(sectors->integer_value),
			native::kAtaDiskLargeMaxBytes, translation))
		return Invalid("invalid ATA disk paths, identity or geometry");
	parsed->has_ata_disk = true;
	parsed->ata_disk = {*path, static_cast<std::uint64_t>(size->integer_value), *base, *media_root,
		static_cast<std::uint16_t>(cylinders->integer_value),
		static_cast<std::uint16_t>(heads->integer_value),
		static_cast<std::uint16_t>(sectors->integer_value), translation};
	return {};
}

Error ParseCoreSettingsUpdate(const json::Value& root, bool machine, bool pcxt_machine,
	bool machine_model, Request* parsed)
{
	Error error;
	const std::string* revision = nullptr;
	if (!StringMember(root, "expected_revision", &revision, &error))
		return error;
	if (*revision != "absent" && !PackageID(*revision))
		return Invalid("invalid settings revision");
	if (machine) {
		const auto* settings = Find(root, "machine");
		const char* const keys[] = {"preset", "frequency", "code_profile", "turbo",
			"sb_base", "sb_irq", "sb_dma", "gameport"};
		if (settings->type != json::Type::object || !HasOnly(*settings, keys, 8, &error))
			return Invalid("invalid pc386 machine settings");
		std::uint16_t* destinations[] = {&parsed->settings.machine.preset,
			&parsed->settings.machine.frequency, &parsed->settings.machine.code_profile,
			&parsed->settings.machine.turbo, &parsed->settings.machine.sb_base,
			&parsed->settings.machine.sb_irq, &parsed->settings.machine.sb_dma};
		for (unsigned i = 0; i < 7; ++i) {
			const auto* value = Find(*settings, keys[i]);
			if (!BoundedInteger(value, 0, 0xffff))
				return Invalid("invalid pc386 machine settings");
			*destinations[i] = static_cast<std::uint16_t>(value->integer_value);
		}
		const auto* gameport = Find(*settings, "gameport");
		if (gameport != nullptr) {
			if (!BoundedInteger(gameport, 0, 0xffff))
				return Invalid("invalid pc386 machine settings");
			parsed->settings.machine.gameport = static_cast<std::uint16_t>(gameport->integer_value);
		}
		parsed->settings.pc386 = true;
	} else if (pcxt_machine) {
		const auto* settings = Find(root, "pcxt_machine");
		const char* const keys[] = {"video_card", "mono_tint"};
		if (settings->type != json::Type::object || !HasOnly(*settings, keys, 2, &error))
			return Invalid("invalid pcxt machine settings");
		const auto* card = Find(*settings, "video_card");
		const auto* tint = Find(*settings, "mono_tint");
		if (!BoundedInteger(card, 0, native::generated::FesComputerPcxtVideoCardMax) ||
			!BoundedInteger(tint, 0, native::generated::FesComputerPcxtMonoTintMax))
			return Invalid("invalid pcxt machine settings");
		parsed->settings.pcxt_machine.video_card = static_cast<std::uint16_t>(card->integer_value);
		parsed->settings.pcxt_machine.mono_tint = static_cast<std::uint16_t>(tint->integer_value);
		parsed->settings.pcxt = true;
	} else if (machine_model) {
		const auto* settings = Find(root, "machine_model");
		const char* const keys[] = {"model", "memory"};
		if (settings->type != json::Type::object || !HasOnly(*settings, keys, 2, &error))
			return Invalid("invalid machine model settings");
		const auto* model = Find(*settings, "model");
		const auto* memory = Find(*settings, "memory");
		if (!BoundedInteger(model, 0, native::generated::FesComputerMachineModelModelMax) ||
			!BoundedInteger(memory, 0, native::generated::FesComputerMachineModelMemoryMax))
			return Invalid("invalid machine model settings");
		parsed->settings.machine_model.model = static_cast<std::uint16_t>(model->integer_value);
		parsed->settings.machine_model.memory = static_cast<std::uint16_t>(memory->integer_value);
		parsed->settings.model = true;
	} else {
		const auto* speed = Find(root, "paddle_speed");
		if (!BoundedInteger(speed, 0, 2))
			return Invalid("invalid settings revision or paddle speed");
		parsed->settings.paddle_speed = static_cast<std::uint16_t>(speed->integer_value);
	}
	parsed->operation = Operation::update_core_settings;
	parsed->expected_revision = *revision;
	return {};
}

Error ParseSingleExpansionPathsAndTuple(const json::Value& root, const std::string& package_id,
	CoreCompositionRequest* result)
{
	Error error;
	const std::string *expansion = nullptr, *payload = nullptr;
	if (!StringMember(root, "expansion_path", &expansion, &error) ||
		!StringMember(root, "payload_path", &payload, &error) ||
		!Path(*expansion) || !Path(*payload))
		return Invalid("invalid initialized composition paths");
	error = ReadSingleCompositionTuple(root, package_id, result);
	if (!error.ok()) return error;
	result->expansion_path = *expansion;
	result->payload_path = *payload;
	return {};
}

} // namespace

Error ParseAtaDisk(const json::Value& root, const json::Value& disk, Request* parsed)
{
	return ParseLibraryAtaDisk(root, disk, parsed);
}

Error ParsePartsCoreRequest(const json::Value& root, const std::string& operation, Request* parsed)
{
	Error error;
	const bool library = operation == "load_parts_library_core";
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
		"parts", "payload_path", "composition", "data_root"};
	if (!HasOnly(root, fields, library ? 8 : 7, &error)) return error;
	if (library) {
		const std::string* data_root = nullptr;
		if (!StringMember(root, "data_root", &data_root, &error)) return error;
		if (!Path(*data_root)) return Invalid("invalid library parts core-data root");
		parsed->data_root = *data_root;
	}
	const std::string *path = nullptr, *id = nullptr, *payload = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "payload_path", &payload, &error))
		return error;
	if (!Path(*path) || !Path(*payload) || !PackageID(*id))
		return Invalid("invalid developer parts paths or package identity");
	error = ReadPartsComposition(root, *id, &parsed->composition_request);
	if (!error.ok()) return error;
	parsed->composition_request.payload_path = *payload;
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->operation = library ? Operation::load_parts_library_core :
		operation == "load_parts_core" ?
		Operation::load_parts_core : Operation::inspect_parts_core;
	return {};
}

Error ParseComposedCoreRequest(const json::Value& root, const std::string&, Request* parsed)
{
	Error error;
	if (Find(root, "composition") && Find(*Find(root, "composition"), "base_sha256")) {
		const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
			"expansion_path", "composition"};
		if (!HasOnly(root, fields, 6, &error)) return error;
		const std::string *path = nullptr, *id = nullptr;
		if (!StringMember(root, "package_path", &path, &error) ||
			!StringMember(root, "package_id", &id, &error))
			return error;
		if (!Path(*path) || !PackageID(*id)) return Invalid("invalid static composition package");
		error = ReadStaticComposition(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_composed_core;
		parsed->package_path = *path;
		parsed->package_id = *id;
		return {};
	}
	if (Find(root, "expansions") != nullptr) {
		const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
			"expansions", "payload_path", "composition"};
		if (!HasOnly(root, fields, 7, &error)) return error;
		const std::string *path = nullptr, *id = nullptr;
		if (!StringMember(root, "package_path", &path, &error) ||
			!StringMember(root, "package_id", &id, &error))
			return error;
		if (!Path(*path) || !PackageID(*id))
			return Invalid("invalid composition paths or package identity");
		error = ReadSlotComposition(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_composed_core;
		parsed->package_path = *path;
		parsed->package_id = *id;
		return {};
	}
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
		"expansion_path", "payload_path", "composition"};
	if (!HasOnly(root, fields, 7, &error)) return error;
	const std::string *path = nullptr, *id = nullptr, *expansion = nullptr, *payload = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "expansion_path", &expansion, &error) ||
		!StringMember(root, "payload_path", &payload, &error))
		return error;
	if (!Path(*path) || !Path(*expansion) || !Path(*payload) || !PackageID(*id))
		return Invalid("invalid composition paths or package identity");
	error = ReadSingleCompositionTuple(root, *id, &parsed->composition_request);
	if (!error.ok()) return error;
	parsed->operation = Operation::load_composed_core;
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->composition_request.expansion_path = *expansion;
	parsed->composition_request.payload_path = *payload;
	return {};
}

Error ParseRomCoreRequest(const json::Value& root, const std::string& operation, Request* parsed)
{
	Error error;
	const bool library = operation == "load_rom_library_core";
	const bool composed = operation == "load_rom_composed_core";
	const bool two_sources = Find(root, "rom_links") != nullptr;
	const bool slots = Find(root, "expansions") != nullptr;
	const bool parts = Find(root, "parts") != nullptr;
	// A single linked ROM and indexed cards can share a library game's
	// model settings. Neither field may be supplied on its own.
	const bool slot_game = composed && slots && !parts && !two_sources &&
		(Find(root, "game_id") || Find(root, "data_root"));
	// A launch-time upload names the ROM source in place of a linked
	// bitstream: one source, no composition.
	const bool upload = Find(root, "firmware_path") != nullptr;
	if (upload && (two_sources || composed))
		return Invalid("firmware_path requires a single-ROM plain or library load");
	const char* const programmed_key = upload ? "firmware_path" : "programmed_path";
	const char* plain[] = {"protocol", "operation", "package_path", "package_id",
		programmed_key, two_sources ? "rom_links" : "rom_link", "initial_media"};
	const char* with_root[] = {"protocol", "operation", "package_path", "package_id",
		"data_root", programmed_key, two_sources ? "rom_links" : "rom_link",
		"initial_media", "game_id", "ata_disk", "floppies", "cd_image"};
	const char* with_cart[] = {"protocol", "operation", "package_path", "package_id",
		parts ? "parts" : slots ? "expansions" : "expansion_path",
		"payload_path", "composition", "programmed_path",
		two_sources ? "rom_links" : "rom_link", "initial_media", "data_root", "game_id"};
	const char* const* fields = plain;
	unsigned count = 7;
	// Only an uploaded ROM leaves room for the disks of a library game.
	if (library) { fields = with_root; count = upload ? 12 : 9; }
	if (composed) { fields = with_cart; count = slot_game ? 12 : 10; }
	if (!HasOnly(root, fields, count, &error)) return error;
	const auto* disk = Find(root, "ata_disk");
	const auto* floppies = Find(root, "floppies");
	const auto* cd = Find(root, "cd_image");
	if ((disk || floppies || cd) && Find(root, "initial_media"))
		return Invalid("a firmware load cannot combine initial_media with ata_disk, floppies or cd_image");
	if (disk) {
		error = ParseLibraryAtaDisk(root, *disk, parsed);
		if (!error.ok()) return error;
	}
	if (floppies) {
		error = ParseLibraryFloppies(root, *floppies, parsed);
		if (!error.ok()) return error;
	}
	if (cd) {
		error = ParseLibraryCdImage(*cd, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* initial = Find(root, "initial_media")) {
		if (two_sources || initial->type != json::Type::object)
			return Invalid("initial_media requires a single-ROM load and object");
		const char* keys[] = {"path", "size", "unit", "data_root", "game_id", "base_media_id"};
		if (!HasOnly(*initial, keys, 6, &error)) return error;
		const std::string *path = nullptr, *data_root = nullptr, *game = nullptr, *base = nullptr;
		if (!StringMember(*initial, "path", &path, &error) ||
			!StringMember(*initial, "data_root", &data_root, &error) ||
			!StringMember(*initial, "game_id", &game, &error) ||
			!StringMember(*initial, "base_media_id", &base, &error))
			return error;
		const auto* initial_size = Find(*initial, "size");
		const bool fixed_size = initial_size && initial_size->type == json::Type::integer &&
			(initial_size->integer_value == native::generated::FesComputerPcxtFloppyBytes ||
			 initial_size->integer_value == native::generated::FesComputerC64DiskBytes);
		const bool st_size = BoundedInteger(initial_size,
			native::generated::FesComputerAtariStFloppyGeometryMinBytes,
			native::generated::FesComputerAtariStFloppyGeometryMaxBytes) &&
			native::InferAtariStGeometry(static_cast<std::uint32_t>(initial_size->integer_value));
		if (!Path(*path) || !Path(*data_root) || !PackageID(*base) || game->empty() || game->size() > 256 ||
			!BoundedInteger(Find(*initial, "unit"), 0, 0) ||
			(!fixed_size && !st_size))
			return Invalid("invalid initial disk paths, identity or geometry");
		if (!IsValidGameSlug(*game))
			return Invalid("invalid initial disk game identity");
		parsed->has_initial_media = true;
		parsed->initial_media.path = *path;
		parsed->initial_media.data_root = *data_root;
		parsed->initial_media.size = static_cast<std::uint32_t>(initial_size->integer_value);
		parsed->initial_media.binding = {*game, *base, 0};
	}
	const std::string *path = nullptr, *id = nullptr, *programmed = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, programmed_key, &programmed, &error))
		return error;
	if (!Path(*path) || !Path(*programmed) || !PackageID(*id))
		return Invalid("invalid ROM load paths or identity");
	parsed->package_path = *path;
	parsed->package_id = *id;
	(upload ? parsed->firmware_path : parsed->programmed_path) = *programmed;
	const auto* link = Find(root, two_sources ? "rom_links" : "rom_link");
	if (two_sources) {
		error = ReadROMLinks(*link, &parsed->rom_links);
		if (!error.ok()) return error;
	} else {
		if (!link || link->type != json::Type::object)
			return Invalid("rom_link must be an object");
		const char* keys[] = {"rom_id", "map_sha256", "source_sha256",
			"programmed_sha256", "source_size", "programmed_size"};
		if (!HasOnly(*link, keys, 6, &error)) return error;
		std::string* destinations[] = {&parsed->rom_link.rom_id, &parsed->rom_link.map_sha256,
			&parsed->rom_link.source_sha256, &parsed->rom_link.programmed_sha256};
		for (unsigned i = 0; i < 4; ++i) {
			const std::string* value = nullptr;
			if (!StringMember(*link, keys[i], &value, &error)) return error;
			if (i ? !PackageID(*value) : (value->empty() || value->find('\0') != std::string::npos))
				return Invalid("invalid ROM link identity");
			*destinations[i] = *value;
		}
		std::uint64_t* sizes[] = {&parsed->rom_link.source_size, &parsed->rom_link.programmed_size};
		for (unsigned i = 0; i < 2; ++i) {
			const auto* value = Find(*link, keys[i + 4]);
			if (!value || value->type != json::Type::integer || value->integer_value <= 0)
				return Invalid("invalid ROM link size");
			*sizes[i] = static_cast<std::uint64_t>(value->integer_value);
		}
	}
	parsed->operation = Operation::load_rom_core;
	if (library || slot_game) {
		const std::string* root_path = nullptr;
		if (!StringMember(root, "data_root", &root_path, &error) || !Path(*root_path))
			return Invalid("invalid initialized core data root");
		if (const auto* game = Find(root, "game_id")) {
			if (two_sources || game->type != json::Type::string || !native::ValidLibraryGameID(game->string_value))
				return Invalid("invalid core-data game identity");
			parsed->game_id = game->string_value;
		} else if (slot_game) {
			return Invalid("slotted core data requires a game identity");
		}
		if (parsed->has_initial_media && !parsed->game_id.empty() &&
			parsed->initial_media.binding.game_id != parsed->game_id)
			return Invalid("initial_media game_id must match request game_id");
		parsed->data_root = *root_path;
		parsed->operation = Operation::load_rom_library_core;
	}
	if (composed && parts) {
		error = ReadPartsComposition(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_rom_composed_core;
	} else if (composed && slots) {
		error = ReadSlotComposition(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_rom_composed_core;
	} else if (composed) {
		error = ParseSingleExpansionPathsAndTuple(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_rom_composed_core;
	}
	return {};
}

Error ParseInitializedCoreRequest(const json::Value& root, const std::string& operation,
	Request* parsed)
{
	Error error;
	const bool library = operation == "load_initialized_library_core";
	const bool composed = operation == "load_initialized_composed_core";
	const bool slots = Find(root, "expansions") != nullptr;
	const char* plain[] = {"protocol", "operation", "package_path", "package_id",
		"programmed_path", "programmed_sha256"};
	const char* with_root[] = {"protocol", "operation", "package_path", "package_id",
		"data_root", "programmed_path", "programmed_sha256"};
	const char* with_cart[] = {"protocol", "operation", "package_path", "package_id",
		slots ? "expansions" : "expansion_path", "payload_path", "composition",
		"programmed_path", "programmed_sha256"};
	const char* const* fields = plain;
	unsigned count = 6;
	if (library) { fields = with_root; count = 7; }
	if (composed) { fields = with_cart; count = 9; }
	if (!HasOnly(root, fields, count, &error)) return error;
	const std::string *path = nullptr, *id = nullptr, *programmed = nullptr, *digest = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "programmed_path", &programmed, &error) ||
		!StringMember(root, "programmed_sha256", &digest, &error))
		return error;
	if (!Path(*path) || !Path(*programmed) || !PackageID(*id) || !PackageID(*digest))
		return Invalid("invalid initialized core paths or digest");
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->programmed_path = *programmed;
	parsed->programmed_sha256 = *digest;
	parsed->operation = Operation::load_initialized_core;
	if (library) {
		const std::string* root_path = nullptr;
		if (!StringMember(root, "data_root", &root_path, &error) || !Path(*root_path))
			return Invalid("invalid initialized core data root");
		parsed->data_root = *root_path;
		parsed->operation = Operation::load_initialized_library_core;
	}
	if (composed && slots) {
		error = ReadSlotComposition(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_initialized_composed_core;
	} else if (composed) {
		error = ParseSingleExpansionPathsAndTuple(root, *id, &parsed->composition_request);
		if (!error.ok()) return error;
		parsed->operation = Operation::load_initialized_composed_core;
	}
	return {};
}

Error ParseInspectOrLoadCoreRequest(const json::Value& root, const std::string& operation,
	Request* parsed)
{
	Error error;
	const char* const fields[] = {
		"protocol", "operation", "package_path", "package_id", "initial_media"};
	if (!HasOnly(root, fields, 5, &error)) return error;
	if (const auto* initial = Find(root, "initial_media")) {
		if (operation != "load_core" || initial->type != json::Type::object)
			return Invalid("initial_media requires a core load and object");
		if (Find(*initial, "data_root") == nullptr) {
			const char* keys[] = {"path", "size", "unit", "base_media_id"};
			if (!HasOnly(*initial, keys, 4, &error)) return error;
			const std::string *path = nullptr, *base = nullptr;
			if (!StringMember(*initial, "path", &path, &error) ||
				!StringMember(*initial, "base_media_id", &base, &error))
				return error;
			const auto* size = Find(*initial, "size");
			if (!Path(*path) || !PackageID(*base) ||
				!BoundedInteger(Find(*initial, "unit"), 0, 0) ||
				!BoundedInteger(size,
					native::generated::FesCoreMediaMinBytes,
					native::generated::FesCoreMediaMaxBytes))
				return Invalid("invalid initial read-only media");
			parsed->has_initial_media = true;
			parsed->initial_media.path = *path;
			parsed->initial_media.size = static_cast<std::uint32_t>(size->integer_value);
			parsed->initial_media.binding = {"", *base, 0};
		} else {
			const char* keys[] = {"path", "size", "unit", "data_root", "game_id", "base_media_id"};
			if (!HasOnly(*initial, keys, 6, &error)) return error;
			const std::string *path = nullptr, *data_root = nullptr, *game = nullptr, *base = nullptr;
			if (!StringMember(*initial, "path", &path, &error) ||
				!StringMember(*initial, "data_root", &data_root, &error) ||
				!StringMember(*initial, "game_id", &game, &error) ||
				!StringMember(*initial, "base_media_id", &base, &error))
				return error;
			if (!Path(*path) || !Path(*data_root) || !PackageID(*base) ||
				game->empty() || game->size() > 256 ||
				!BoundedInteger(Find(*initial, "unit"), 0, 0) ||
				!BoundedInteger(Find(*initial, "size"),
					native::generated::FesComputerPcxtFloppyBytes,
					native::generated::FesComputerPcxtFloppyBytes))
				return Invalid("invalid initial PC/XT disk");
			if (!IsValidGameSlug(*game))
				return Invalid("invalid initial disk game identity");
			parsed->has_initial_media = true;
			parsed->initial_media.path = *path;
			parsed->initial_media.data_root = *data_root;
			parsed->initial_media.size = native::generated::FesComputerPcxtFloppyBytes;
			parsed->initial_media.binding = {*game, *base, 0};
		}
	}
	const std::string* package_path = nullptr;
	const std::string* package_id = nullptr;
	if (!StringMember(root, "package_path", &package_path, &error) ||
		!StringMember(root, "package_id", &package_id, &error))
		return error;
	if (!Path(*package_path))
		return Invalid("package_path must be an absolute path of at most 4095 bytes");
	if (!PackageID(*package_id))
		return Invalid("package_id must be exactly 64 lowercase hexadecimal characters");
	parsed->operation = operation == "inspect_core" ?
		Operation::inspect_core : Operation::load_core;
	parsed->package_path = *package_path;
	parsed->package_id = *package_id;
	return {};
}

Error ParseLibraryCoreOrDataRequest(const json::Value& root, const std::string& operation,
	Request* parsed)
{
	Error error;
	const bool update = operation == "update_core_settings";
	// game_id keys a fes.computer package's per-game record; a machine
	// record's update carries its settings instead of Pong's paddle speed.
	const bool machine = Find(root, "machine") != nullptr;
	const bool pcxt_machine = Find(root, "pcxt_machine") != nullptr;
	const bool machine_model = Find(root, "machine_model") != nullptr;
	if (update && machine + pcxt_machine + machine_model > 1)
		return Invalid("settings update carries one machine layout");
	const bool load = operation == "load_library_core";
	if (load && Find(root, "initial_media") && (Find(root, "ata_disk") || Find(root, "floppies") || Find(root, "cd_image") || Find(root, "midi") || Find(root, "serial") || Find(root, "net")))
		return Invalid("library load cannot combine initial_media with ata_disk, floppies, cd_image, midi, serial or net");
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
		"data_root", "game_id", update ? "expected_revision" : "ata_disk",
		machine_model ? "machine_model" : pcxt_machine ? "pcxt_machine" : machine ? "machine" : "paddle_speed"};
	const char* const load_fields[] = {"protocol", "operation", "package_path", "package_id",
		"data_root", "game_id", "ata_disk", "floppies", "cd_image", "midi", "serial", "net", "initial_media"};
	if (!(load ? HasOnly(root, load_fields, 13, &error) : HasOnly(root, fields, update ? 8 : 6, &error)))
		return error;
	if (const auto* initial = Find(root, "initial_media")) {
		error = ParseLibraryInitialMedia(*initial, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* floppies = Find(root, "floppies")) {
		error = ParseLibraryFloppies(root, *floppies, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* cd = Find(root, "cd_image")) {
		error = ParseLibraryCdImage(*cd, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* midi = Find(root, "midi")) {
		error = ParseLibraryMidi(*midi, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* serial = Find(root, "serial")) {
		error = ParseLibrarySerial(*serial, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* net = Find(root, "net")) {
		error = ParseLibraryNet(*net, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* disk = Find(root, "ata_disk")) {
		error = ParseLibraryAtaDisk(root, *disk, parsed);
		if (!error.ok()) return error;
	}
	if (const auto* game = Find(root, "game_id")) {
		if (game->type != json::Type::string || !native::ValidLibraryGameID(game->string_value))
			return Invalid("invalid core-data game identity");
		parsed->game_id = game->string_value;
	}
	if (parsed->has_initial_media &&
		(parsed->has_net || parsed->game_id.empty() || parsed->initial_media.binding.game_id != parsed->game_id))
		return Invalid("initial_media game_id must match request game_id");
	const std::string *path = nullptr, *id = nullptr, *data_root = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "data_root", &data_root, &error))
		return error;
	if (!Path(*path) || !Path(*data_root) || !PackageID(*id))
		return Invalid("invalid core-data package or root");
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->data_root = *data_root;
	parsed->operation = operation == "load_library_core"
		? Operation::load_library_core
		: Operation::inspect_core_data;
	if (update) return ParseCoreSettingsUpdate(root, machine, pcxt_machine, machine_model, parsed);
	return {};
}

Error ParseDevelopmentRbfRequest(const json::Value& root, const std::string&, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "rbf", "programming_profile"};
	if (!HasOnly(root, fields, 4, &error)) return error;
	const std::string* rbf = nullptr;
	const std::string* profile = nullptr;
	if (!StringMember(root, "rbf", &rbf, &error) ||
		!StringMember(root, "programming_profile", &profile, &error))
		return error;
	if (!Path(*rbf))
		return Invalid("rbf must be an absolute path of at most 4095 bytes");
	if (*profile != "development-contained-v1")
		return Invalid("diagnostic programming_profile must be development-contained-v1");
	parsed->operation = Operation::load_development_rbf;
	parsed->rbf = *rbf;
	parsed->programming_profile = *profile;
	return {};
}

} // namespace detail
} // namespace daemon
} // namespace mister
