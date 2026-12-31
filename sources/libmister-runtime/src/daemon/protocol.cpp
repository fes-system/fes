// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mister_pce_cd.hpp"
#include "daemon/protocol_internal.hpp"

#include "native/atari_st_geometry.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/media_data.hpp"

namespace mister {
namespace daemon {
namespace {

using detail::BoundedInteger;
using detail::Find;
using detail::Generation;
using detail::HasOnly;
using detail::HexID32;
using detail::Invalid;
using detail::IsValidGameSlug;
using detail::PackageID;
using detail::Path;
using detail::ReadMenuList;
using detail::ReadMenuRects;
using detail::ReadMenuSpans;
using detail::StringMember;

Error ParseDreamcastLoad(const json::Value& root, Request* parsed)
{
	Error error;
	if (Find(root, "image_path")) {
		const char* const keys[] = {"protocol", "operation", "package_path", "package_id", "image_path"};
		const std::string *path = nullptr, *id = nullptr, *image = nullptr;
		if (!HasOnly(root, keys, 5, &error) ||
			!StringMember(root, "package_path", &path, &error) ||
			!StringMember(root, "package_id", &id, &error) ||
			!StringMember(root, "image_path", &image, &error))
			return error;
		if (!Path(*path) || !PackageID(*id) || !Path(*image))
			return Invalid("invalid staged Dreamcast launch request");
		parsed->operation = Operation::load_dreamcast_core;
		parsed->package_path = *path;
		parsed->package_id = *id;
		parsed->dreamcast = {"", "", "", *image};
		return {};
	}
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
		"bios_path", "gdi_path", "flash_path"};
	if (!HasOnly(root, fields, 7, &error)) return error;
	const std::string *path = nullptr, *id = nullptr, *bios = nullptr, *gdi = nullptr, *flash = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "bios_path", &bios, &error) ||
		!StringMember(root, "gdi_path", &gdi, &error) ||
		(Find(root, "flash_path") && !StringMember(root, "flash_path", &flash, &error)))
		return error;
	const DreamcastLaunchFiles files{*bios, *gdi, flash ? *flash : ""};
	if (!Path(*path) || !PackageID(*id) || !Path(*bios) ||
		(!files.no_disc() && !Path(*gdi)) || (flash && !Path(*flash)))
		return Invalid("invalid local Dreamcast launch request");
	parsed->operation = Operation::load_dreamcast_core;
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->dreamcast = files;
	return {};
}

Error ParseNdsLoad(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
		"image_path", "save_bytes", "firmware_path", "bios7_path", "bios9_path", "data_root", "game_id"};
	if (!HasOnly(root, fields, sizeof(fields)/sizeof(fields[0]), &error)) return error;
	const std::string *path = nullptr, *id = nullptr, *image = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "image_path", &image, &error)) return error;
	const auto* bytes = Find(root, "save_bytes");
	if (!Path(*path) || !PackageID(*id) || !Path(*image) || !BoundedInteger(bytes, 512, 1048576) ||
		!NdsLaunchFiles::ValidSaveBytes(static_cast<std::uint32_t>(bytes->integer_value)))
		return Invalid("invalid DS launch request");
	NdsLaunchFiles files;
	files.image_path = *image;
	files.save_bytes = static_cast<std::uint32_t>(bytes->integer_value);
	const auto optional_path = [&](const char* name, std::string& out) {
		if (!Find(root, name)) return true;
		const std::string* value = nullptr;
		if (!StringMember(root, name, &value, &error) || !Path(*value)) return false;
		out = *value;
		return true;
	};
	if (!optional_path("bios7_path", files.bios7_path) || !optional_path("bios9_path", files.bios9_path) ||
		files.bios7_path.empty() != files.bios9_path.empty() ||
		!optional_path("firmware_path", files.firmware_path) || !optional_path("data_root", files.data_root))
		return Invalid("invalid DS system files or data root");
	if (Find(root, "game_id") || !files.data_root.empty()) {
		const std::string* game = nullptr;
		if (files.data_root.empty() || !StringMember(root, "game_id", &game, &error) ||
			!native::ValidLibraryGameID(*game)) return Invalid("DS backup needs data_root and game_id");
		files.game_id = *game;
	}
	parsed->operation = Operation::load_nds_core;
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->nds = std::move(files);
	return {};
}

Error ParseModel3Load(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id",
		"image_path", "data_root", "game_id"};
	if (!HasOnly(root, fields, 7, &error)) return error;
	const std::string *path = nullptr, *id = nullptr, *image = nullptr;
	const std::string *data_root = nullptr, *game_id = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error) ||
		!StringMember(root, "image_path", &image, &error) ||
		(Find(root, "data_root") && !StringMember(root, "data_root", &data_root, &error)) ||
		(Find(root, "game_id") && !StringMember(root, "game_id", &game_id, &error)))
		return error;
	if (!Path(*path) || !PackageID(*id) || !Path(*image))
		return Invalid("invalid Model 3 launch request");
	if (data_root && !data_root->empty() && !Path(*data_root))
		return Invalid("invalid Model 3 data_root");
	if (game_id && !game_id->empty() && !native::ValidLibraryGameID(*game_id))
		return Invalid("invalid Model 3 game_id");
	parsed->operation = Operation::load_model3_core;
	parsed->package_path = *path;
	parsed->package_id = *id;
	parsed->model3 = {*image, data_root ? *data_root : "", game_id ? *game_id : ""};
	return {};
}

Error ParseConfigureMenu(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "package_path", "package_id"};
	if (!HasOnly(root, fields, 4, &error)) return error;
	const std::string *path = nullptr, *id = nullptr;
	if (!StringMember(root, "package_path", &path, &error) ||
		!StringMember(root, "package_id", &id, &error))
		return error;
	if (!Path(*path) || !PackageID(*id)) return Invalid("invalid menu package request");
	parsed->operation = Operation::configure_menu;
	parsed->package_path = *path;
	parsed->package_id = *id;
	return {};
}

Error ParseDisplayRefresh(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "refresh_hz"};
	if (!HasOnly(root, fields, 3, &error)) return error;
	std::uint64_t hz = 0;
	if (!Generation(Find(root, "refresh_hz"), &hz) || (hz != 50 && hz != 60))
		return Invalid("display_refresh refresh_hz must be 50 or 60");
	parsed->refresh_hz = static_cast<std::uint32_t>(hz);
	parsed->operation = Operation::display_refresh;
	return {};
}
Error ParseDisplayEdid(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation"};
	if (!HasOnly(root, fields, 2, &error)) return error;
	parsed->operation = Operation::display_edid;
	return {};
}
Error ParseSessionDisplay(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "expected_package_id",
		"expected_generation", "visible", "focus"};
	if (!HasOnly(root, fields, 6, &error)) return error;
	const std::string *id = nullptr, *focus = nullptr;
	const auto* visible = Find(root, "visible");
	if (!StringMember(root, "expected_package_id", &id, &error) ||
		!StringMember(root, "focus", &focus, &error))
		return error;
	// A closed plane always leaves input with the machine.
	if (!PackageID(*id) || !Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		!visible || visible->type != json::Type::boolean || (*focus != "machine" && *focus != "launcher") ||
		(*focus == "launcher" && !visible->boolean_value))
		return Invalid("invalid session display binding, visibility or focus");
	parsed->operation = Operation::session_display;
	parsed->expected_package_id = *id;
	parsed->visible = visible->boolean_value;
	parsed->launcher_focus = *focus == "launcher";
	return {};
}

Error ParseMenuFrameRequest(const json::Value& root, const std::string& operation, Request* parsed)
{
	Error error;
	const bool grant = operation == "menu_frame_grant";
	const char* const fields[] = {"protocol", "operation", "expected_generation", "frame_mapping"};
	if (!HasOnly(root, fields, grant ? 4 : 3, &error)) return error;
	if (const auto* mapping = Find(root, "frame_mapping")) {
		if (mapping->type != json::Type::boolean) return Invalid("frame_mapping must be boolean");
		parsed->frame_mapping = mapping->boolean_value;
	}
	if (!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
		return Invalid("menu frame needs a nonzero generation");
	parsed->operation = grant ? Operation::menu_frame_grant : Operation::menu_frame_begin;
	return {};
}

Error ParseMenuFrameCommit(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "generation", "slot",
		"written", "list", "uploaded"};
	if (!HasOnly(root, fields, 7, &error)) return error;
	const auto* slot = Find(root, "slot");
	if (!Generation(Find(root, "generation"), &parsed->expected_generation) ||
		!BoundedInteger(slot, 0, native::generated::FesApplicationMenuSlotCount - 1))
		return Invalid("menu commit needs a nonzero generation and a slot");
	parsed->menu_slot = static_cast<std::uint8_t>(slot->integer_value);
	const auto* written = Find(root, "written");
	const auto* list = Find(root, "list");
	const auto* uploaded = Find(root, "uploaded");
	// The blitter draws a list frame's slot, so it has no CPU-written regions.
	if (list && written) return Invalid("menu commit names written regions or a list, not both");
	if (uploaded && !list) return Invalid("menu uploads need a list");
	if (written) {
		error = ReadMenuRects(*written, &parsed->menu_draw.written);
		if (!error.ok()) return error;
	}
	if (list) {
		error = ReadMenuList(*list, &parsed->menu_draw);
		if (!error.ok()) return error;
	}
	if (uploaded) {
		error = ReadMenuSpans(*uploaded, &parsed->menu_draw.uploaded);
		if (!error.ok()) return error;
	}
	parsed->operation = Operation::menu_frame_commit;
	return {};
}

int MenuAudioBase64Value(unsigned char c)
{
	if (c >= 'A' && c <= 'Z') return static_cast<int>(c - 'A');
	if (c >= 'a' && c <= 'z') return static_cast<int>(c - 'a' + 26);
	if (c >= '0' && c <= '9') return static_cast<int>(c - '0' + 52);
	if (c == '+') return 62;
	if (c == '/') return 63;
	return -1;
}

bool DecodeMenuAudioBase64(const std::string& input, std::vector<std::uint8_t>* out)
{
	if (!out || input.empty() || (input.size() % 4u) != 0u) return false;
	out->clear();
	out->reserve((input.size() / 4u) * 3u);
	for (std::size_t i = 0; i < input.size(); i += 4u) {
		const unsigned char c0 = static_cast<unsigned char>(input[i]);
		const unsigned char c1 = static_cast<unsigned char>(input[i + 1u]);
		const unsigned char c2 = static_cast<unsigned char>(input[i + 2u]);
		const unsigned char c3 = static_cast<unsigned char>(input[i + 3u]);
		const int a = MenuAudioBase64Value(c0);
		const int b = MenuAudioBase64Value(c1);
		if (a < 0 || b < 0) return false;
		const bool pad2 = (c2 == '=');
		const bool pad3 = (c3 == '=');
		if (pad2 && !pad3) return false;
		if ((pad2 || pad3) && (i + 4u) != input.size()) return false;
		const int c = pad2 ? 0 : MenuAudioBase64Value(c2);
		const int d = pad3 ? 0 : MenuAudioBase64Value(c3);
		if (c < 0 || d < 0) return false;
		const std::uint32_t triple = (static_cast<std::uint32_t>(a) << 18) |
			(static_cast<std::uint32_t>(b) << 12) |
			(static_cast<std::uint32_t>(c) << 6) |
			static_cast<std::uint32_t>(d);
		out->push_back(static_cast<std::uint8_t>((triple >> 16) & 0xffu));
		if (!pad2) out->push_back(static_cast<std::uint8_t>((triple >> 8) & 0xffu));
		if (!pad3) out->push_back(static_cast<std::uint8_t>(triple & 0xffu));
	}
	return true;
}

Error ParseMenuAudio(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "pcm_b64"};
	if (!HasOnly(root, fields, 3, &error)) return error;
	const std::string* b64 = nullptr;
	if (!StringMember(root, "pcm_b64", &b64, &error)) return error;
	std::vector<std::uint8_t> bytes;
	if (!DecodeMenuAudioBase64(*b64, &bytes))
		return Invalid("menu_audio pcm_b64 is not valid base64");
	if (bytes.size() < 4u || bytes.size() > 8192u || (bytes.size() % 4u) != 0u)
		return Invalid("menu_audio pcm_b64 must contain 1..2048 stereo 16-bit frames");
	parsed->menu_audio_pcm.clear();
	parsed->menu_audio_pcm.reserve(bytes.size() / 2u);
	for (std::size_t i = 0; i < bytes.size(); i += 2u) {
		const std::uint16_t raw = static_cast<std::uint16_t>(bytes[i]) |
			(static_cast<std::uint16_t>(bytes[i + 1u]) << 8);
		parsed->menu_audio_pcm.push_back(static_cast<std::int16_t>(raw));
	}
	parsed->operation = Operation::menu_audio;
	return {};
}

Error ParseSimpleLifecycle(const json::Value& root, const std::string& operation, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation"};
	if (!HasOnly(root, fields, 2, &error)) return error;
	parsed->operation = Operation::status;
	if (operation == "sst1_status") parsed->operation = Operation::sst1_status;
	if (operation == "stop") parsed->operation = Operation::stop;
	if (operation == "stop_dreamcast") parsed->operation = Operation::stop_dreamcast;
	if (operation == "recover_idle") parsed->operation = Operation::recover_idle;
	return {};
}

Error ParseSetController(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "package_id",
		"expected_generation", "port", "buttons", "keypad", "axes"};
	if (!HasOnly(root, fields, 8, &error)) return error;
	const std::string* package = nullptr;
	if (!StringMember(root, "package_id", &package, &error)) return error;
	const auto* generation = Find(root, "expected_generation");
	const auto* port = Find(root, "port");
	const auto* buttons = Find(root, "buttons");
	const auto* keypad = Find(root, "keypad");
	// axes makes it a snapshot with sticks: four values, buttons up to bit 15.
	const auto* axes = Find(root, "axes");
	using namespace native::generated;
	if (!PackageID(*package) || !generation || generation->type != json::Type::integer ||
		generation->integer_value <= 0 || !port || port->type != json::Type::integer ||
		port->integer_value < 0 || port->integer_value >= FesApplicationControllerPortCount ||
		!buttons || buttons->type != json::Type::integer || buttons->integer_value < 0 ||
		buttons->integer_value > (axes ? kControllerAnalogButtonMask : kControllerButtonMask) ||
		!keypad || keypad->type != json::Type::integer || keypad->integer_value < 0 ||
		keypad->integer_value > (axes ? 0 : FesApplicationControllerKeypadMask))
		return Invalid("invalid controller snapshot");
	if (axes) {
		if (axes->type != json::Type::array || axes->array.size() != kControllerAxisCount)
			return Invalid("invalid controller snapshot");
		for (std::size_t axis = 0; axis < kControllerAxisCount; ++axis) {
			const auto& value = axes->array[axis];
			if (value.type != json::Type::integer || value.integer_value < -kControllerAxisMaximum ||
				value.integer_value > kControllerAxisMaximum)
				return Invalid("invalid controller snapshot");
			parsed->controller_axes[axis] = static_cast<std::int16_t>(value.integer_value);
		}
		parsed->controller_analog = true;
	}
	parsed->operation = Operation::set_controller;
	parsed->package_id = *package;
	parsed->expected_generation = static_cast<std::uint64_t>(generation->integer_value);
	parsed->controller_port = static_cast<std::uint8_t>(port->integer_value);
	parsed->controller_buttons = static_cast<std::uint16_t>(buttons->integer_value);
	parsed->controller_keypad = static_cast<std::uint16_t>(keypad->integer_value);
	return {};
}

Error ParseSetKeyboard(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "runtime_instance",
		"package_id", "expected_generation", "matrix"};
	if (!HasOnly(root, fields, 6, &error)) return error;
	const std::string* package = nullptr;
	const std::string* instance = nullptr;
	if (!StringMember(root, "package_id", &package, &error)) return error;
	if (!StringMember(root, "runtime_instance", &instance, &error)) return error;
	const json::Value* matrix = Find(root, "matrix");
	if (!HexID32(*instance) ||
		(!package->empty() && !PackageID(*package)) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		matrix == nullptr || matrix->type != json::Type::integer ||
		matrix->integer_value < 0 ||
		static_cast<std::uint64_t>(matrix->integer_value) > 0xffffffffffull)
		return Invalid("keyboard matrix must be a 40-bit integer");
	parsed->operation = Operation::set_keyboard;
	parsed->runtime_instance = *instance;
	parsed->package_id = *package;
	parsed->keyboard_matrix = static_cast<std::uint64_t>(matrix->integer_value);
	return {};
}

Error ParseLoadMediaStream(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "path",
		"expected_package_id", "expected_generation", "size",
		"game_id", "base_media_id", "data_root", "extension"};
	if (!HasOnly(root, fields, 10, &error)) return error;
	if (Find(root, "extension")) {
		const std::string* extension = nullptr;
		if (!StringMember(root, "extension", &extension, &error)) return error;
		if (!native::ValidMediaExtension(*extension)) return Invalid("invalid media file extension");
		parsed->media_query.extension = *extension;
	}
	if (Find(root, "game_id") || Find(root, "base_media_id") || Find(root, "data_root")) {
		const std::string *game = nullptr, *base = nullptr, *directory = nullptr;
		if (!StringMember(root, "game_id", &game, &error) ||
			!StringMember(root, "base_media_id", &base, &error) ||
			!StringMember(root, "data_root", &directory, &error))
			return error;
		if (!native::ValidLibraryGameID(*game) || !PackageID(*base) || !Path(*directory))
			return Invalid("invalid library cartridge binding");
		parsed->media_query.game_id = *game;
		parsed->media_query.base_media_id = *base;
		parsed->media_query.data_root = *directory;
	}
	const std::string* path = nullptr;
	const std::string* package = nullptr;
	if (!StringMember(root, "path", &path, &error) ||
		!StringMember(root, "expected_package_id", &package, &error))
		return error;
	const auto* size = Find(root, "size");
	if (!Path(*path) || !PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		!size || size->type != json::Type::integer ||
		size->integer_value < native::generated::FesSimpleComputerMediaStreamMinBytes ||
		size->integer_value > (parsed->media_query.game_id.empty() ? native::generated::FesSimpleComputerMediaStreamMaxBytes : native::kPceCdMaximumBytes))
		return Invalid("invalid media stream path, binding or size");
	parsed->operation = Operation::load_media_stream;
	parsed->media_path = *path;
	parsed->expected_package_id = *package;
	parsed->media_size = static_cast<std::uint32_t>(size->integer_value);
	return {};
}

Error ParseNdsTouch(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "runtime_instance", "package_id",
		"expected_generation", "x", "y", "down"};
	if (!HasOnly(root, fields, sizeof(fields)/sizeof(fields[0]), &error)) return error;
	const std::string *instance = nullptr, *package = nullptr;
	if (!StringMember(root, "runtime_instance", &instance, &error) ||
		!StringMember(root, "package_id", &package, &error)) return error;
	const auto* x = Find(root, "x");
	const auto* y = Find(root, "y");
	const auto* down = Find(root, "down");
	if (!HexID32(*instance) || !PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		!BoundedInteger(x, 0, 1279) || !BoundedInteger(y, 0, 719) ||
		!down || down->type != json::Type::boolean)
		return Invalid("invalid DS stylus report");
	parsed->operation = Operation::set_nds_touch;
	parsed->runtime_instance = *instance;
	parsed->package_id = *package;
	parsed->nds_x = static_cast<unsigned>(x->integer_value);
	parsed->nds_y = static_cast<unsigned>(y->integer_value);
	parsed->nds_down = down->boolean_value;
	return {};
}

Error ParseSendMouseRelative(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "package_id",
		"expected_generation", "dx", "dy", "buttons"};
	if (!HasOnly(root, fields, 7, &error)) return error;
	const std::string* package = nullptr;
	if (!StringMember(root, "package_id", &package, &error)) return error;
	const auto* dx = Find(root, "dx");
	const auto* dy = Find(root, "dy");
	const auto* buttons = Find(root, "buttons");
	if (!PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		!BoundedInteger(dx, -32768, 32767) || !BoundedInteger(dy, -32768, 32767) ||
		!BoundedInteger(buttons, 0, 3))
		return Invalid("invalid relative mouse report");
	parsed->operation = Operation::send_mouse_relative;
	parsed->package_id = *package;
	parsed->mouse_dx = static_cast<std::int16_t>(dx->integer_value);
	parsed->mouse_dy = static_cast<std::int16_t>(dy->integer_value);
	parsed->mouse_buttons = static_cast<std::uint8_t>(buttons->integer_value);
	return {};
}

Error ParseSetKeyboardHid(const json::Value& root, Request* parsed)
{
	using namespace native::generated;
	Error error;
	const char* const fields[] = {"protocol", "operation", "runtime_instance", "package_id",
		"expected_generation", "rows"};
	if (!HasOnly(root, fields, 6, &error)) return error;
	const std::string* package = nullptr;
	const std::string* instance = nullptr;
	if (!StringMember(root, "package_id", &package, &error)) return error;
	if (!StringMember(root, "runtime_instance", &instance, &error)) return error;
	const auto* rows = Find(root, "rows");
	if (!HexID32(*instance) ||
		!PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		rows == nullptr || rows->type != json::Type::array ||
		rows->array.size() != FesComputerKeyboardRowCount)
		return Invalid("invalid keyboard HID snapshot");
	for (std::size_t row = 0; row < rows->array.size(); ++row) {
		if (!BoundedInteger(&rows->array[row], 0, FesComputerKeyboardRowMask))
			return Invalid("invalid keyboard HID snapshot");
		parsed->keyboard_rows[row] = static_cast<std::uint16_t>(rows->array[row].integer_value);
	}
	if ((parsed->keyboard_rows[0] & FesComputerKeyboardReservedRow0Mask) != 0 ||
		(parsed->keyboard_rows[FesComputerKeyboardModifierRow] &
			~FesComputerKeyboardModifierMask) != 0)
		return Invalid("invalid keyboard HID snapshot");
	parsed->operation = Operation::set_keyboard_hid;
	parsed->runtime_instance = *instance;
	parsed->package_id = *package;
	return {};
}

Error ParseZx81TapeOperation(const json::Value& root, bool capture, Request* parsed)
{
	Error error;
	const char* const ack_fields[] = {"protocol", "operation",
		"expected_package_id", "expected_generation"};
	const char* const capture_fields[] = {"protocol", "operation", "path",
		"expected_package_id", "expected_generation"};
	if (!(capture ? HasOnly(root, capture_fields, 5, &error)
				  : HasOnly(root, ack_fields, 4, &error)))
		return error;
	if (capture) {
		const std::string* path = nullptr;
		if (!StringMember(root, "path", &path, &error)) return error;
		const std::string* package = nullptr;
		if (!StringMember(root, "expected_package_id", &package, &error)) return error;
		if (!Path(*path) || !PackageID(*package) ||
			!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
			return Invalid("invalid ZX81 tape capture");
		parsed->operation = Operation::capture_zx81_tape;
		parsed->media_path = *path;
		parsed->expected_package_id = *package;
		return {};
	}
	const std::string* package = nullptr;
	if (!StringMember(root, "expected_package_id", &package, &error)) return error;
	if (!PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
		return Invalid("invalid ZX81 tape acknowledgement");
	parsed->operation = Operation::acknowledge_zx81_tape;
	parsed->expected_package_id = *package;
	return {};
}

Error ParseMediaUnitOperation(const json::Value& root, const std::string& operation, Request* parsed)
{
	using namespace native::generated;
	Error error;
	const bool library = operation == "insert_library_media";
	const bool save = operation == "save_media";
	const bool insert = operation == "insert_media" || library;
	const char* const insert_fields[] = {"protocol", "operation", "path",
		"expected_package_id", "expected_generation", "unit", "size"};
	const char* const eject_fields[] = {"protocol", "operation",
		"expected_package_id", "expected_generation", "unit"};
	const char* const library_fields[] = {"protocol", "operation", "path", "expected_package_id",
		"expected_generation", "unit", "size", "data_root", "game_id", "base_media_id", "write_protected"};
	if (!(library ? HasOnly(root, library_fields, 11, &error)
				  : insert ? HasOnly(root, insert_fields, 7, &error)
						   : HasOnly(root, eject_fields, 5, &error)))
		return error;
	const std::string* package = nullptr;
	if (!StringMember(root, "expected_package_id", &package, &error)) return error;
	const auto* unit = Find(root, "unit");
	if (!PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		!BoundedInteger(unit, 0, FesComputerMediaUnitCount - 1))
		return Invalid("invalid media unit binding");
	if (insert) {
		const std::string* path = nullptr;
		if (!StringMember(root, "path", &path, &error)) return error;
		const auto* size = Find(root, "size");
		const std::int64_t min_bytes = unit->integer_value == FesComputerAtapiCdUnit
			? FesComputerAtapiCdMinBytes : FesComputerMediaMinBytes;
		const std::int64_t max_bytes = unit->integer_value == FesComputerAtapiCdUnit
			? FesComputerAtapiCdMaxBytes : FesComputerMediaMaxBytes;
		if (!Path(*path) ||
			!BoundedInteger(size, min_bytes, max_bytes))
			return Invalid("invalid media unit path or size");
		parsed->media_path = *path;
		parsed->media_size = static_cast<std::uint32_t>(size->integer_value);
	}
	if (library) {
		const std::string *root_path = nullptr, *game = nullptr, *base = nullptr;
		if (!StringMember(root, "data_root", &root_path, &error) ||
			!StringMember(root, "game_id", &game, &error) ||
			!StringMember(root, "base_media_id", &base, &error))
			return error;
		if (!Path(*root_path) || !PackageID(*base) || game->empty() || game->size() > 256)
			return Invalid("invalid library media identity");
		// Unit 0 is the C64, PC/XT or Atari ST drive; units 1 and 2 are
		// pc386's A: and B: (fes.media.pc-floppy).
		const bool pc_floppy = unit->integer_value == FesComputerPcFloppyUnitA ||
			unit->integer_value == FesComputerPcFloppyUnitB;
		if (!IsValidGameSlug(*game))
			return Invalid("invalid library game identity");
		if (pc_floppy ? !native::PcFloppySizeAdmitted(parsed->media_size)
					  : unit->integer_value != 0 ||
						(parsed->media_size != native::generated::FesComputerC64DiskBytes &&
							parsed->media_size != native::generated::FesComputerPcxtFloppyBytes &&
							!native::InferAtariStGeometry(parsed->media_size)))
			return Invalid("invalid library disk geometry or identity");
		if (const auto* protect = Find(root, "write_protected")) {
			if (!pc_floppy) return Invalid("write_protected is for pc386 floppy drives");
			if (protect->type != json::Type::boolean) return Invalid("write_protected must be boolean");
			parsed->media_binding.write_protected = protect->boolean_value;
		}
		parsed->data_root = *root_path;
		parsed->media_binding.game_id = *game;
		parsed->media_binding.base_media_id = *base;
		parsed->media_binding.unit = static_cast<std::uint8_t>(unit->integer_value);
	}
	parsed->operation = library ? Operation::insert_library_media
		: save ? Operation::save_media
		: insert ? Operation::insert_media : Operation::eject_media;
	parsed->expected_package_id = *package;
	parsed->media_unit = static_cast<std::uint8_t>(unit->integer_value);
	return {};
}

Error ParseCoreOptions(const json::Value& root, bool set, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "expected_package_id",
		"expected_generation", "id", "value"};
	if (!HasOnly(root, fields, set ? 6 : 4, &error)) return error;
	const std::string* package = nullptr;
	if (!StringMember(root, "expected_package_id", &package, &error)) return error;
	if (!PackageID(*package) || !Generation(Find(root, "expected_generation"), &parsed->expected_generation) ||
		parsed->expected_generation == 0)
		return Invalid("invalid core settings binding");
	if (set) {
		const auto* id = Find(root, "id");
		const auto* value = Find(root, "value");
		if (!BoundedInteger(id, 1, 127) || !BoundedInteger(value, 0, 255))
			return Invalid("invalid core setting");
		parsed->core_option.id = static_cast<unsigned>(id->integer_value);
		parsed->core_option.value = static_cast<unsigned>(value->integer_value);
	}
	parsed->operation = set ? Operation::set_core_option : Operation::core_options;
	parsed->expected_package_id = *package;
	return {};
}

Error ParseMediaDataOperation(const json::Value& root, const std::string& operation, Request* parsed)
{
	// A saved media record named by its identity, with no package:
	// the namespace a library launch of that game and disk binds.
	// export_media_data also names the new file the image is written to.
	Error error;
	const bool exporting = operation == "export_media_data";
	const bool discard = operation == "discard_media_data" || exporting;
	const char* const fields[] = {"protocol", "operation", "data_root", "core_id", "game_id",
		"base_media_id", "unit", "expected_revision", "path"};
	if (!HasOnly(root, fields, exporting ? 9 : discard ? 8 : 7, &error)) return error;
	const std::string *root_path = nullptr, *core = nullptr, *game = nullptr, *base = nullptr;
	if (!StringMember(root, "data_root", &root_path, &error) ||
		!StringMember(root, "core_id", &core, &error) ||
		!StringMember(root, "game_id", &game, &error) ||
		!StringMember(root, "base_media_id", &base, &error))
		return error;
	// The store's own identity rules, kept here so parsing does not
	// link the store.
	bool core_ok = !core->empty() && core->size() <= 96 && core->front() >= 'a' && core->front() <= 'z';
	for (char c : *core)
		core_ok = core_ok && ((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-');
	if (!Path(*root_path) || !BoundedInteger(Find(root, "unit"), 0, 0) || !core_ok ||
		!native::ValidLibraryGameID(*game) || !PackageID(*base))
		return Invalid("invalid media-data identity");
	if (discard) {
		const std::string* revision = nullptr;
		if (!StringMember(root, "expected_revision", &revision, &error)) return error;
		if (!PackageID(*revision))
			return Invalid("expected_revision must be exactly 64 lowercase hexadecimal characters");
		parsed->expected_revision = *revision;
	}
	parsed->media_query.data_root = *root_path;
	parsed->media_query.core_id = *core;
	parsed->media_query.game_id = *game;
	parsed->media_query.base_media_id = *base;
	if (exporting) {
		const std::string* path = nullptr;
		if (!StringMember(root, "path", &path, &error)) return error;
		if (!Path(*path))
			return Invalid("path must be an absolute path of at most 4095 bytes");
		parsed->media_path = *path;
	}
	parsed->operation = exporting ? Operation::export_media_data
		: discard ? Operation::discard_media_data : Operation::inspect_media_data;
	return {};
}

Error ParseLoadMedia(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields_path[] = {"protocol", "operation", "path"};
	const char* const fields_bound[] = {"protocol", "operation", "path",
		"expected_package_id", "expected_generation"};
	const bool bound = Find(root, "expected_package_id") != nullptr ||
		Find(root, "expected_generation") != nullptr;
	if (!(bound ? HasOnly(root, fields_bound, 5, &error)
				: HasOnly(root, fields_path, 3, &error)))
		return error;
	const std::string* path = nullptr;
	if (!StringMember(root, "path", &path, &error)) return error;
	if (!Path(*path))
		return Invalid("path must be an absolute path of at most 4095 bytes");
	parsed->operation = Operation::load_media;
	parsed->media_path = *path;
	if (bound) {
		const std::string* package = nullptr;
		if (!StringMember(root, "expected_package_id", &package, &error))
			return error;
		if (!PackageID(*package) ||
			!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
			return Invalid("invalid media package or generation");
		parsed->expected_package_id = *package;
	}
	return {};
}

Error ParseReplaceLiveMedia(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {"protocol", "operation", "path",
		"expected_package_id", "expected_generation"};
	if (!HasOnly(root, fields, 5, &error)) return error;
	const std::string* path = nullptr;
	const std::string* package = nullptr;
	if (!StringMember(root, "path", &path, &error) ||
		!StringMember(root, "expected_package_id", &package, &error))
		return error;
	if (!Path(*path) || !PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
		return Invalid("invalid live media path, binding or generation");
	parsed->operation = Operation::replace_live_media;
	parsed->media_path = *path;
	parsed->expected_package_id = *package;
	return {};
}

Error ParseClearMedia(const json::Value& root, Request* parsed)
{
	Error error;
	const char* const fields[] = {
		"protocol", "operation", "expected_package_id", "expected_generation"};
	if (!HasOnly(root, fields, 4, &error)) return error;
	const std::string* package = nullptr;
	if (!StringMember(root, "expected_package_id", &package, &error))
		return error;
	if (!PackageID(*package) ||
		!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
		return Invalid("invalid clear media binding or generation");
	parsed->operation = Operation::clear_media;
	parsed->expected_package_id = *package;
	return {};
}

Error ParseNativeCapture(const json::Value& root, NativeCaptureAction action, Request* parsed)
{
	const bool start = action == NativeCaptureAction::start;
	const char* const fields[] = {"protocol", "operation", "capture_id", "package_id", "core_generation", "runtime_instance",
		"address", "port", "ticket"};
	Error error;
	const std::string *id, *package, *instance;
	auto& capture = parsed->capture;
	if (!HasOnly(root, fields, start ? 9 : 6, &error) ||
		!StringMember(root, "capture_id", &id, &error) || !StringMember(root, "package_id", &package, &error) ||
		!StringMember(root, "runtime_instance", &instance, &error))
		return error;
	if (!HexID32(*instance) || !PackageID(*id) || !PackageID(*package) ||
		!Generation(Find(root, "core_generation"), &capture.generation))
		return Invalid("invalid native capture binding");
	if (start) {
		const std::string *address, *ticket;
		if (!StringMember(root, "address", &address, &error) || !StringMember(root, "ticket", &ticket, &error))
			return error;
		const auto* port = Find(root, "port");
		if (!PackageID(*ticket) || !port || port->type != json::Type::integer ||
			port->integer_value < 1 || port->integer_value > 65535)
			return Invalid("invalid native capture endpoint");
		capture.address = *address;
		capture.ticket = *ticket;
		capture.port = static_cast<std::uint16_t>(port->integer_value);
	}
	capture.instance = *instance;
	capture.id = *id;
	capture.package_id = *package;
	capture.action = action;
	parsed->operation = Operation::native_capture;
	return {};
}

Error ParseCpuHdmi(const json::Value& root, CpuHdmiAction action, Request* parsed)
{
	const bool start = action == CpuHdmiAction::start;
	const char* const fields[] = {"protocol", "operation", "scale", "mode", "stripes", "crt", "cpu", "realtime", "poll_us"};
	Error error;
	if (!HasOnly(root, fields, start ? 9 : 2, &error)) return error;
	auto& req = parsed->cpu_hdmi;
	req.action = action;
	if (start) {
		if (const auto* scale = Find(root, "scale")) {
			if (scale->type != json::Type::string)
				return Invalid("cpu_hdmi scale must be a string");
			if (scale->string_value == "nearest") req.scale = CpuHdmiScaleMode::nearest;
			else if (scale->string_value == "bilinear") req.scale = CpuHdmiScaleMode::bilinear;
			else return Invalid("cpu_hdmi scale must be nearest or bilinear");
		}
		if (const auto* mode = Find(root, "mode")) {
			if (mode->type != json::Type::string)
				return Invalid("cpu_hdmi mode must be a string");
			if (mode->string_value == "frame") req.mode = CpuHdmiDeliveryMode::frame;
			else if (mode->string_value == "stripe") req.mode = CpuHdmiDeliveryMode::stripe;
			else if (mode->string_value == "beam") req.mode = CpuHdmiDeliveryMode::beam;
			else return Invalid("cpu_hdmi mode must be frame, stripe, or beam");
		}
		if (const auto* stripes = Find(root, "stripes")) {
			if (stripes->type != json::Type::integer || stripes->integer_value < 1 || stripes->integer_value > 16)
				return Invalid("cpu_hdmi stripes must be an integer in 1..16");
			req.stripes = static_cast<std::uint32_t>(stripes->integer_value);
		}
		if (const auto* crt = Find(root, "crt")) {
			if (crt->type != json::Type::string)
				return Invalid("cpu_hdmi crt must be a string");
			if (crt->string_value == "none") req.crt = CpuHdmiCrtMode::none;
			else if (crt->string_value == "scanlines") req.crt = CpuHdmiCrtMode::scanlines;
			else if (crt->string_value == "grille") req.crt = CpuHdmiCrtMode::grille;
			else if (crt->string_value == "shadow_mask") req.crt = CpuHdmiCrtMode::shadow_mask;
			else if (crt->string_value == "crt_full") req.crt = CpuHdmiCrtMode::crt_full;
			else return Invalid("cpu_hdmi crt must be none, scanlines, grille, shadow_mask, or crt_full");
		}
		if (const auto* cpu = Find(root, "cpu")) {
			if (cpu->type != json::Type::integer || cpu->integer_value < 0 || cpu->integer_value > 63)
				return Invalid("cpu_hdmi cpu must be an integer in 0..63");
			req.cpu = static_cast<int>(cpu->integer_value);
		}
		if (const auto* realtime = Find(root, "realtime")) {
			if (realtime->type != json::Type::boolean)
				return Invalid("cpu_hdmi realtime must be a boolean");
			req.realtime = realtime->boolean_value;
		}
		if (const auto* poll_us = Find(root, "poll_us")) {
			if (poll_us->type != json::Type::integer || poll_us->integer_value < 10 || poll_us->integer_value > 5000)
				return Invalid("cpu_hdmi poll_us must be an integer in 10..5000");
			req.poll_us = static_cast<std::uint32_t>(poll_us->integer_value);
		}
	}
	parsed->operation = Operation::cpu_hdmi;
	return {};
}

Error ParseHdmiPrShell(const json::Value& root, HdmiPrShellAction action, Request* parsed)
{
	Error error;
	auto& req = parsed->hdmi_pr_shell;
	req.action = action;
	if (action == HdmiPrShellAction::start) {
		const char* const fields[] = {"protocol", "operation", "bundle_path", "package_id"};
		if (!HasOnly(root, fields, 4, &error)) return error;
		const std::string *bundle = nullptr, *pkg_id = nullptr;
		if (Find(root, "bundle_path")) {
			if (!StringMember(root, "bundle_path", &bundle, &error)) return error;
			if (!Path(*bundle)) return Invalid("hdmi_pr_shell_start requires a valid bundle_path");
			req.bundle_path = *bundle;
		}
		if (Find(root, "package_id")) {
			if (!StringMember(root, "package_id", &pkg_id, &error)) return error;
			if (!PackageID(*pkg_id)) return Invalid("hdmi_pr_shell_start requires a valid package_id");
			req.package_id = *pkg_id;
		}
		if (req.bundle_path.empty() && req.package_id.empty())
			return Invalid("hdmi_pr_shell_start requires bundle_path or package_id");
	} else if (action == HdmiPrShellAction::switch_persona) {
		const char* const fields[] = {"protocol", "operation", "persona", "firmware_path", "requires_hps_window", "game_id", "ata_disk"};
		const std::string* persona = nullptr;
		const std::string* firmware = nullptr;
		if (!HasOnly(root, fields, 7, &error) || !StringMember(root, "persona", &persona, &error))
			return error;
		if (persona->empty() || persona->size() > 128)
			return Invalid("hdmi_pr_shell_switch requires a non-empty persona");
		for (const unsigned char ch : *persona) {
			const bool ok = (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
				(ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-';
			if (!ok) return Invalid("hdmi_pr_shell_switch persona contains invalid characters");
		}
		if (Find(root, "firmware_path")) {
			if (!StringMember(root, "firmware_path", &firmware, &error)) return error;
			if (!Path(*firmware)) return Invalid("hdmi_pr_shell_switch requires a valid firmware_path");
			req.firmware_path = *firmware;
		}
		if (const auto* window = Find(root, "requires_hps_window")) {
			if (window->type != json::Type::boolean)
				return Invalid("hdmi_pr_shell requires_hps_window must be boolean");
			req.requires_hps_window = window->boolean_value;
		}
		const auto* disk = Find(root, "ata_disk");
		const auto* game = Find(root, "game_id");
		if ((disk != nullptr) != (game != nullptr))
			return Invalid("hdmi_pr_shell_switch requires both game_id and ata_disk");
		if (disk) {
			if (game->type != json::Type::string || !native::ValidLibraryGameID(game->string_value))
				return Invalid("invalid hard-disk game identity");
			error = detail::ParseAtaDisk(root, *disk, parsed);
			if (!error.ok()) return error;
			req.game_id = game->string_value;
			req.has_ata_disk = true;
			req.ata_disk = parsed->ata_disk;
		}
		req.persona = *persona;
	} else {
		const char* const fields[] = {"protocol", "operation"};
		if (!HasOnly(root, fields, 2, &error)) return error;
	}
	parsed->operation = Operation::hdmi_pr_shell;
	return {};
}

Error ParseProtocol2Operation(const json::Value& root, const std::string& operation, Request* parsed)
{
	if (operation == "capture_audio") {
		const char* const fields[] = {"protocol", "operation", "after_seq"};
		Error e;
		if (!HasOnly(root, fields, 3, &e)) return e;
		parsed->audio_after_seq = 0;
		if (const json::Value* after = Find(root, "after_seq")) {
			if (after->type == json::Type::unsigned_integer && after->unsigned_value <= 0xffffffffull)
				parsed->audio_after_seq = static_cast<std::uint32_t>(after->unsigned_value);
			else if (after->type == json::Type::integer && after->integer_value >= 0 &&
				after->integer_value <= 0xffffffffll)
				parsed->audio_after_seq = static_cast<std::uint32_t>(after->integer_value);
			else
				return Invalid("capture_audio after_seq must be a uint32");
		}
		parsed->operation = Operation::capture_audio;
		return {};
	}
	if (operation == "capture_frame") {
		const char* const fields[] = {"protocol", "operation", "source"};
		Error e;
		if (!HasOnly(root, fields, 3, &e)) return e;
		parsed->capture_source = FrameCaptureSource::auto_select;
		if (const json::Value* source = Find(root, "source")) {
			if (source->type != json::Type::string)
				return Invalid("capture_frame source must be auto, raw, or display");
			if (source->string_value == "auto") parsed->capture_source = FrameCaptureSource::auto_select;
			else if (source->string_value == "raw") parsed->capture_source = FrameCaptureSource::raw;
			else if (source->string_value == "display") parsed->capture_source = FrameCaptureSource::display;
			else return Invalid("capture_frame source must be auto, raw, or display");
		}
		parsed->operation = Operation::capture_frame;
		return {};
	}
	if (operation == "dreamcast_framebuffer" || operation == "sst1_stage") {
		const char* const fields[] = {"protocol", "operation", "runtime_instance", "package_id", "expected_generation"};
		const std::string *instance, *package;
		Error e;
		if (!HasOnly(root, fields, 5, &e) || !StringMember(root, "runtime_instance", &instance, &e) ||
			!StringMember(root, "package_id", &package, &e)) return e;
		if (!HexID32(*instance) || !PackageID(*package) ||
			!Generation(Find(root, "expected_generation"), &parsed->expected_generation))
			return Invalid(operation == "sst1_stage" ? "SST-1 needs the active runtime, package and generation" :
				"Dreamcast framebuffer needs the active runtime, package and generation");
		parsed->operation = operation == "sst1_stage" ? Operation::sst1_stage : Operation::dreamcast_framebuffer;
		parsed->runtime_instance = *instance;
		parsed->package_id = *package;
		return {};
	}
	if (operation == "native_capture_start") return ParseNativeCapture(root, NativeCaptureAction::start, parsed);
	if (operation == "native_capture_status") return ParseNativeCapture(root, NativeCaptureAction::status, parsed);
	if (operation == "native_capture_stop") return ParseNativeCapture(root, NativeCaptureAction::stop, parsed);
	if (operation == "native_capture_abort") return ParseNativeCapture(root, NativeCaptureAction::abort, parsed);
	if (operation == "cpu_hdmi_start") return ParseCpuHdmi(root, CpuHdmiAction::start, parsed);
	if (operation == "cpu_hdmi_status") return ParseCpuHdmi(root, CpuHdmiAction::status, parsed);
	if (operation == "cpu_hdmi_stop") return ParseCpuHdmi(root, CpuHdmiAction::stop, parsed);
	if (operation == "hdmi_pr_shell_status") return ParseHdmiPrShell(root, HdmiPrShellAction::status, parsed);
	if (operation == "hdmi_pr_shell_start") return ParseHdmiPrShell(root, HdmiPrShellAction::start, parsed);
	if (operation == "hdmi_pr_shell_switch") return ParseHdmiPrShell(root, HdmiPrShellAction::switch_persona, parsed);
	if (operation == "hdmi_pr_shell_stop_to_idle") return ParseHdmiPrShell(root, HdmiPrShellAction::stop_to_idle, parsed);
	if (operation == "hdmi_pr_shell_shutdown") return ParseHdmiPrShell(root, HdmiPrShellAction::shutdown, parsed);
	if (operation == "configure_menu")
		return ParseConfigureMenu(root, parsed);
	if (operation == "session_display")
		return ParseSessionDisplay(root, parsed);
	if (operation == "menu_frame_grant" || operation == "menu_frame_begin")
		return ParseMenuFrameRequest(root, operation, parsed);
	if (operation == "menu_frame_commit")
		return ParseMenuFrameCommit(root, parsed);
	if (operation == "display_refresh")
		return ParseDisplayRefresh(root, parsed);
	if (operation == "display_edid")
		return ParseDisplayEdid(root, parsed);
	if (operation == "menu_audio")
		return ParseMenuAudio(root, parsed);
	if (operation == "status" || operation == "sst1_status" || operation == "stop" || operation == "stop_dreamcast" || operation == "recover_idle")
		return ParseSimpleLifecycle(root, operation, parsed);
	if (operation == "load_parts_core" || operation == "load_parts_library_core" ||
		operation == "inspect_parts_core")
		return detail::ParsePartsCoreRequest(root, operation, parsed);
	if (operation == "load_composed_core")
		return detail::ParseComposedCoreRequest(root, operation, parsed);
	if (operation == "load_rom_core" || operation == "load_rom_library_core" ||
		operation == "load_rom_composed_core")
		return detail::ParseRomCoreRequest(root, operation, parsed);
	if (operation == "load_initialized_core" || operation == "load_initialized_library_core" ||
		operation == "load_initialized_composed_core")
		return detail::ParseInitializedCoreRequest(root, operation, parsed);
	if (operation == "load_dreamcast_core") return ParseDreamcastLoad(root, parsed);
	if (operation == "load_nds_core") return ParseNdsLoad(root, parsed);
	if (operation == "load_model3_core") return ParseModel3Load(root, parsed);
	if (operation == "inspect_core" || operation == "load_core")
		return detail::ParseInspectOrLoadCoreRequest(root, operation, parsed);
	if (operation == "load_library_core" || operation == "inspect_core_data" ||
		operation == "update_core_settings")
		return detail::ParseLibraryCoreOrDataRequest(root, operation, parsed);
	if (operation == "set_controller")
		return ParseSetController(root, parsed);
	if (operation == "set_keyboard")
		return ParseSetKeyboard(root, parsed);
	if (operation == "load_media_stream")
		return ParseLoadMediaStream(root, parsed);
	if (operation == "set_nds_touch") return ParseNdsTouch(root, parsed);
	if (operation == "send_mouse_relative")
		return ParseSendMouseRelative(root, parsed);
	if (operation == "set_keyboard_hid")
		return ParseSetKeyboardHid(root, parsed);
	if (operation == "acknowledge_zx81_tape" || operation == "capture_zx81_tape")
		return ParseZx81TapeOperation(root, operation == "capture_zx81_tape", parsed);
	if (operation == "core_options" || operation == "set_core_option")
		return ParseCoreOptions(root, operation == "set_core_option", parsed);
	if (operation == "insert_media" || operation == "eject_media" ||
		operation == "insert_library_media" || operation == "save_media")
		return ParseMediaUnitOperation(root, operation, parsed);
	if (operation == "inspect_media_data" || operation == "discard_media_data" ||
		operation == "export_media_data")
		return ParseMediaDataOperation(root, operation, parsed);
	if (operation == "load_media")
		return ParseLoadMedia(root, parsed);
	if (operation == "replace_live_media")
		return ParseReplaceLiveMedia(root, parsed);
	if (operation == "clear_media")
		return ParseClearMedia(root, parsed);
	if (operation == "load_development_rbf")
		return detail::ParseDevelopmentRbfRequest(root, operation, parsed);
	return Invalid("unknown operation");
}

} // namespace

Error ParseRequest(const std::string& line, Request* request)
{
	if (request == nullptr) return Invalid("missing output request");
	json::Value root;
	std::string message;
	if (!json::Parse(line, &root, &message)) return Invalid(message);
	if (root.type != json::Type::object) return Invalid("request must be an object");

	const json::Value* protocol = Find(root, "protocol");
	if (protocol == nullptr) return Invalid("request requires protocol");
	if (protocol->type != json::Type::integer) return Invalid("protocol must be an integer");
	request->protocol = protocol->integer_value;
	const json::Value* operation = Find(root, "operation");
	if (operation == nullptr || operation->type != json::Type::string)
		return Invalid("request requires operation");

	Request parsed;
	parsed.protocol = protocol->integer_value;
	if (parsed.protocol != 2)
		return {ErrorCode::unsupported_protocol, "only protocol 2 is supported", "request"};
	Error error = ParseProtocol2Operation(root, operation->string_value, &parsed);
	if (!error.ok()) return error;
	*request = parsed;
	return {};
}

} // namespace daemon
} // namespace mister
