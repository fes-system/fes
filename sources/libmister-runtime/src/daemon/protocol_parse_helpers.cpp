// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "daemon/protocol_internal.hpp"

#include <algorithm>
#include <utility>

#include "native/generated/fes_application.hpp"

namespace mister {
namespace daemon {
namespace detail {

Error Invalid(const std::string& message)
{
	return {ErrorCode::invalid_request, message, "request"};
}

const json::Value* Find(const json::Value& object, const char* name)
{
	for (const auto& member : object.object) {
		if (member.first == name) return &member.second;
	}
	return nullptr;
}

bool HasOnly(const json::Value& object, const char* const* names, std::size_t count,
		Error* error)
{
	for (const auto& member : object.object) {
		bool known = false;
		for (std::size_t index = 0; index < count; ++index) {
			if (member.first == names[index]) {
				known = true;
				break;
			}
		}
		if (!known) {
			*error = Invalid("request contains an unknown field");
			return false;
		}
	}
	return true;
}

bool Path(const std::string& value)
{
	return !value.empty() && value.size() <= 4095 && value[0] == '/' &&
		value.find('\0') == std::string::npos;
}

bool PackageID(const std::string& value)
{
	if (value.size() != 64) return false;
	for (unsigned char character : value)
		if (!((character >= '0' && character <= '9') ||
			(character >= 'a' && character <= 'f'))) return false;
	return true;
}

bool HexID32(const std::string& value)
{
	return value.size() == 32 && value != std::string(32, '0') &&
		std::all_of(value.begin(), value.end(), [](char c) {
			return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f');
		});
}

bool IsValidGameSlug(const std::string& value)
{
	if (value.empty() || value.size() > 256) return false;
	bool hyphen = true;
	for (char c : value) {
		if (!((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') ||
			(c == '-' && hyphen)) {
			return false;
		}
		hyphen = c == '-';
	}
	return !hyphen;
}

bool StringMember(const json::Value& object, const char* name, const std::string** value,
		Error* error)
{
	const json::Value* member = Find(object, name);
	if (member == nullptr || member->type != json::Type::string) {
		*error = Invalid(std::string("request requires string field: ") + name);
		return false;
	}
	*value = &member->string_value;
	return true;
}

Error ReadROMLinks(const json::Value& value, CoreROMLinks* result)
{
	if (value.type != json::Type::object) return Invalid("rom_links must be an object");
	Error error;
	const char* fields[] = {"sources", "map_sha256", "programmed_sha256", "programmed_size"};
	if (!HasOnly(value, fields, 4, &error)) return error;
	const auto* sources = Find(value, "sources");
	if (!sources || sources->type != json::Type::array || sources->array.size() != 2)
		return Invalid("rom_links requires two sources");
	CoreROMLinks parsed;
	for (std::size_t index = 0; index < 2; ++index) {
		const auto& source = sources->array[index];
		if (source.type != json::Type::object) return Invalid("ROM source must be an object");
		const char* source_fields[] = {"id", "role", "source_sha256", "source_size"};
		if (!HasOnly(source, source_fields, 4, &error)) return error;
		CoreROMSource row;
		const std::string *id = nullptr, *role = nullptr, *digest = nullptr;
		if (!StringMember(source, "id", &id, &error) ||
			!StringMember(source, "role", &role, &error) ||
			!StringMember(source, "source_sha256", &digest, &error)) return error;
		const auto* size = Find(source, "source_size");
		if (id->empty() || id->size() > 96 || id->find('\0') != std::string::npos ||
			*role != (index == 0 ? "firmware" : "cartridge") || !PackageID(*digest) ||
			!size || size->type != json::Type::integer || size->integer_value < 1024 ||
			size->integer_value > 262144 || size->integer_value % 1024 != 0)
			return Invalid("invalid ROM source identity");
		row.id = *id;
		row.role = *role;
		row.source_sha256 = *digest;
		row.source_size = static_cast<std::uint64_t>(size->integer_value);
		parsed.sources.push_back(std::move(row));
	}
	if (parsed.sources[0].id == parsed.sources[1].id ||
		parsed.sources[0].source_size + parsed.sources[1].source_size > 262144)
		return Invalid("duplicate ROM source or total over 256 KiB");
	const std::string *map = nullptr, *programmed = nullptr;
	if (!StringMember(value, "map_sha256", &map, &error) ||
		!StringMember(value, "programmed_sha256", &programmed, &error)) return error;
	const auto* size = Find(value, "programmed_size");
	if (!PackageID(*map) || !PackageID(*programmed) || !size ||
		size->type != json::Type::integer || size->integer_value < 1 ||
		size->integer_value > 33554432) return Invalid("invalid ROM programmed identity");
	parsed.map_sha256 = *map;
	parsed.programmed_sha256 = *programmed;
	parsed.programmed_size = static_cast<std::uint64_t>(size->integer_value);
	*result = std::move(parsed);
	return {};
}

bool Generation(const json::Value* value, std::uint64_t* output)
{
	if (value != nullptr && value->type == json::Type::integer && value->integer_value > 0) {
		*output = static_cast<std::uint64_t>(value->integer_value);
		return true;
	}
	if (value != nullptr && value->type == json::Type::unsigned_integer) {
		*output = value->unsigned_value;
		return true;
	}
	return false;
}

bool BoundedInteger(const json::Value* value, std::int64_t minimum, std::int64_t maximum)
{
	return value != nullptr && value->type == json::Type::integer &&
		value->integer_value >= minimum && value->integer_value <= maximum;
}

// [[x,y,w,h],...]: 1..16 regions inside the frame.
Error ReadMenuRects(const json::Value& value, std::vector<MenuRect>* output)
{
	if (value.type != json::Type::array || value.array.empty() ||
		value.array.size() > kMenuWrittenMaxRects)
		return Invalid("menu written regions are 1 to 16 rects");
	const std::int64_t width = native::generated::FesApplicationMenuWidth;
	const std::int64_t height = native::generated::FesApplicationMenuHeight;
	std::vector<MenuRect> rects;
	for (const auto& rect : value.array) {
		if (rect.type != json::Type::array || rect.array.size() != 4)
			return Invalid("menu rect is [x,y,w,h]");
		std::int64_t v[4];
		for (int i = 0; i < 4; ++i) {
			if (rect.array[i].type != json::Type::integer)
				return Invalid("menu rect is [x,y,w,h]");
			v[i] = rect.array[i].integer_value;
		}
		if (v[0] < 0 || v[1] < 0 || v[2] < 1 || v[3] < 1 ||
			v[0] + v[2] > width || v[1] + v[3] > height)
			return Invalid("menu rect is outside the frame");
		rects.push_back({static_cast<std::uint16_t>(v[0]), static_cast<std::uint16_t>(v[1]),
			static_cast<std::uint16_t>(v[2]), static_cast<std::uint16_t>(v[3])});
	}
	*output = std::move(rects);
	return {};
}

// {"first":f,"count":n}: n commands from f, inside the list region.
Error ReadMenuList(const json::Value& value, MenuDraw* output)
{
	const char* const fields[] = {"first", "count"};
	Error error;
	if (value.type != json::Type::object || !HasOnly(value, fields, 2, &error))
		return Invalid("menu list is {first,count}");
	const std::int64_t commands = native::generated::FesApplicationMenuBlitCommandCount;
	const auto* first = Find(value, "first");
	const auto* count = Find(value, "count");
	if (!BoundedInteger(first, 0, commands - 1) ||
		!BoundedInteger(count, 1, commands - first->integer_value))
		return Invalid("menu list is outside the list region");
	output->blit = true;
	output->first = static_cast<std::uint32_t>(first->integer_value);
	output->count = static_cast<std::uint32_t>(count->integer_value);
	return {};
}

// [[offset,bytes],...]: 1..16 window byte ranges inside the texture heap.
Error ReadMenuSpans(const json::Value& value, std::vector<MenuSpan>* output)
{
	if (value.type != json::Type::array || value.array.empty() ||
		value.array.size() > kMenuUploadedMaxSpans)
		return Invalid("menu uploads are 1 to 16 spans");
	const std::int64_t heap = native::generated::FesApplicationMenuBlitHeapOffset;
	const std::int64_t end = heap + native::generated::FesApplicationMenuBlitHeapBytes;
	std::vector<MenuSpan> spans;
	for (const auto& span : value.array) {
		if (span.type != json::Type::array || span.array.size() != 2 ||
			span.array[0].type != json::Type::integer ||
			span.array[1].type != json::Type::integer)
			return Invalid("menu upload is [offset,bytes]");
		const std::int64_t offset = span.array[0].integer_value;
		const std::int64_t bytes = span.array[1].integer_value;
		if (offset < heap || offset >= end || bytes < 1 || bytes > end - offset)
			return Invalid("menu upload is outside the texture heap");
		spans.push_back({static_cast<std::uint32_t>(offset), static_cast<std::uint32_t>(bytes)});
	}
	*output = std::move(spans);
	return {};
}

// Static selections use the existing composed-core operation with a distinct
// two-image tuple. No linked payload path or live reconfiguration is accepted.
Error ReadStaticComposition(const json::Value& root, const std::string& package_id,
	CoreCompositionRequest* result)
{
	Error error;
	const auto* tuple = Find(root, "composition");
	const char* const fields[] = {"composition_id", "package_id", "base_sha256", "base_size",
		"persona_sha256", "persona_size", "control_build_id", "hardware_id", "expansion_id"};
	if (!tuple || tuple->type != json::Type::object || !HasOnly(*tuple, fields, 9, &error))
		return Invalid("invalid static composition tuple");
	auto& selected = result->static_selection;
	auto& c = selected.composition;
	std::string* strings[] = {&c.id, &c.package_id, &c.base_sha256, &c.persona_sha256, &c.control_build_id};
	const char* keys[] = {"composition_id", "package_id", "base_sha256", "persona_sha256", "control_build_id"};
	for (unsigned i = 0; i < 5; ++i) {
		const std::string* value = nullptr;
		if (!StringMember(*tuple, keys[i], &value, &error)) return error;
		if (i == 4 ? (value->size() != 32 || !PackageID(*value + *value) || *value == std::string(32, '0')) : !PackageID(*value))
			return Invalid("invalid static composition identity");
		*strings[i] = *value;
	}
	const auto* base_size = Find(*tuple, "base_size");
	const auto* persona_size = Find(*tuple, "persona_size");
	const auto* hardware_id = Find(*tuple, "hardware_id");
	if (!BoundedInteger(base_size, 1, 32 * 1024 * 1024) ||
		!BoundedInteger(persona_size, 1, 32 * 1024 * 1024) ||
		!BoundedInteger(hardware_id, 0, 0xffffffffLL) ||
		(hardware_id->integer_value != 0xc001a001LL && hardware_id->integer_value != 0xc002b002LL) ||
		c.package_id != package_id)
		return Invalid("invalid static composition size, persona or package binding");
	c.base_size = base_size->integer_value;
	c.persona_size = persona_size->integer_value;
	c.hardware_id = static_cast<std::uint32_t>(hardware_id->integer_value);
	const auto* expansion = Find(*tuple, "expansion_id");
	const auto* path = Find(root, "expansion_path");
	if ((expansion != nullptr) != (path != nullptr))
		return Invalid("static expansion identity and path must occur together");
	if (expansion) {
		if (expansion->type != json::Type::string || !PackageID(expansion->string_value) ||
			path->type != json::Type::string || !Path(path->string_value))
			return Invalid("invalid selected static expansion");
		c.expansion_id = expansion->string_value;
		selected.expansion_path = path->string_value;
	} else if (c.hardware_id != 0xc001a001u) {
		return Invalid("default static selection must be the empty persona");
	}
	result->has_static_selection = true;
	return {};
}

// Closed video/CPU role list, shared by parts inspection and ROM activation.
Error ReadPartsComposition(const json::Value& root, const std::string& package_id,
	CoreCompositionRequest* result)
{
	Error error;
	const std::string* payload = nullptr;
	if (!StringMember(root, "payload_path", &payload, &error) || !Path(*payload)) {
		return Invalid("invalid parts payload path");
	}
	const auto* parts = Find(root, "parts");
	const auto* tuple = Find(root, "composition");
	if (!parts || parts->type != json::Type::array || parts->array.empty() ||
		parts->array.size() > 2 || !tuple || tuple->type != json::Type::object)
		return Invalid("parts need a bounded role list and composition");
	const char* const tuple_fields[] = {"composition_id", "package_id", "layout",
		"parts", "shell_sha256", "payload_sha256", "payload_size"};
	if (!HasOnly(*tuple, tuple_fields, 7, &error)) return error;
	auto& composition = result->composition;
	const char* const hashes[] = {"composition_id", "package_id", "shell_sha256", "payload_sha256"};
	std::string* outputs[] = {&composition.id, &composition.package_id,
		&composition.shell_sha256, &composition.payload_sha256};
	for (unsigned i = 0; i < 4; ++i) {
		const std::string* value = nullptr;
		if (!StringMember(*tuple, hashes[i], &value, &error)) return error;
		if (!PackageID(*value)) return Invalid("parts identities must be lowercase SHA-256");
		*outputs[i] = *value;
	}
	const std::string* layout = nullptr;
	if (!StringMember(*tuple, "layout", &layout, &error)) return error;
	composition.layout = *layout;
	const auto* selections = Find(*tuple, "parts");
	const auto* size = Find(*tuple, "payload_size");
	if ((composition.layout != "fes.coleco-video.parts/1" &&
		 composition.layout != "fes.coleco-native-video.parts/1" &&
		 composition.layout != "fes.atari-st-video.parts/1") || composition.package_id != package_id ||
		!BoundedInteger(size, 40408, 32 * 1024 * 1024) || !selections ||
		selections->type != json::Type::array || selections->array.size() != parts->array.size())
		return Invalid("invalid parts layout, size or package binding");
	composition.payload_size = static_cast<std::uint64_t>(size->integer_value);
	std::string previous;
	bool video = false;
	for (std::size_t i = 0; i < parts->array.size(); ++i) {
		const auto& part = parts->array[i];
		const auto& selection = selections->array[i];
		const char* const part_fields[] = {"role", "path"};
		const char* const selection_fields[] = {"role", "part_id"};
		if (part.type != json::Type::object || selection.type != json::Type::object ||
			!HasOnly(part, part_fields, 2, &error) || !HasOnly(selection, selection_fields, 2, &error))
			return Invalid("invalid parts entry");
		const std::string *role = nullptr, *part_path = nullptr, *selected_role = nullptr, *part_id = nullptr;
		if (!StringMember(part, "role", &role, &error) ||
			!StringMember(part, "path", &part_path, &error) ||
			!StringMember(selection, "role", &selected_role, &error) ||
			!StringMember(selection, "part_id", &part_id, &error)) return error;
		if ((*role != "expansion" && *role != "video") || *role <= previous ||
			*role != *selected_role || !Path(*part_path) || !PackageID(*part_id))
			return Invalid("parts roles must ascend and match their paths");
		previous = *role;
		video |= *role == "video";
		result->parts.push_back({*role, *part_path});
		composition.parts.push_back({*role, *part_id});
	}
	if (!video) return Invalid("developer parts require video");
	result->payload_path = *payload;
	return {};
}

// Multi-slot composition: one {"slot","path"} per requested card, ascending,
// bound to the slot tuple {"slot","expansion_id"} in the same order.
Error ReadSlotComposition(const json::Value& root, const std::string& package_id,
	CoreCompositionRequest* result)
{
	Error error;
	const std::string* payload = nullptr;
	if (!StringMember(root, "payload_path", &payload, &error)) return error;
	if (!Path(*payload)) return Invalid("invalid composition paths or package identity");
	const auto* list = Find(root, "expansions");
	if (list == nullptr || list->type != json::Type::array || list->array.empty() ||
		list->array.size() > 7)
		return Invalid("expansions must list one to seven slots");
	CoreCompositionRequest parsed;
	parsed.payload_path = *payload;
	std::int64_t previous = 0;
	for (const auto& entry : list->array) {
		if (entry.type != json::Type::object) return Invalid("expansion slot must be an object");
		const char* const fields[] = {"slot", "path"};
		if (!HasOnly(entry, fields, 2, &error)) return error;
		const std::string* path = nullptr;
		if (!StringMember(entry, "path", &path, &error)) return error;
		const auto* slot = Find(entry, "slot");
		if (!BoundedInteger(slot, previous + 1, 7) || !Path(*path))
			return Invalid("expansion slots must ascend within 1..7 with absolute paths");
		previous = slot->integer_value;
		parsed.expansions.push_back({static_cast<std::uint8_t>(slot->integer_value), *path});
	}
	const auto* tuple = Find(root, "composition");
	if (tuple == nullptr || tuple->type != json::Type::object)
		return Invalid("composition must be an object");
	const char* const tuple_fields[] = {"composition_id", "package_id", "expansions",
		"shell_sha256", "payload_sha256", "payload_size"};
	if (!HasOnly(*tuple, tuple_fields, 6, &error)) return error;
	auto& composition = parsed.composition;
	const char* const identities[] = {"composition_id", "package_id", "shell_sha256",
		"payload_sha256"};
	std::string* destinations[] = {&composition.id, &composition.package_id,
		&composition.shell_sha256, &composition.payload_sha256};
	for (unsigned index = 0; index < 4; ++index) {
		const std::string* value = nullptr;
		if (!StringMember(*tuple, identities[index], &value, &error)) return error;
		if (!PackageID(*value)) return Invalid("composition identities must be lowercase SHA-256");
		*destinations[index] = *value;
	}
	const auto* slots = Find(*tuple, "expansions");
	if (slots == nullptr || slots->type != json::Type::array ||
		slots->array.size() != parsed.expansions.size())
		return Invalid("composition expansions must match the requested slots");
	for (std::size_t index = 0; index < slots->array.size(); ++index) {
		const auto& entry = slots->array[index];
		if (entry.type != json::Type::object)
			return Invalid("composition expansion must be an object");
		const char* const fields[] = {"slot", "expansion_id"};
		if (!HasOnly(entry, fields, 2, &error)) return error;
		const std::string* expansion = nullptr;
		if (!StringMember(entry, "expansion_id", &expansion, &error)) return error;
		const auto* slot = Find(entry, "slot");
		const std::uint8_t requested = parsed.expansions[index].slot;
		if (!BoundedInteger(slot, requested, requested) || !PackageID(*expansion))
			return Invalid("composition expansions must match the requested slots");
		composition.expansions.push_back({requested, *expansion});
	}
	const auto* size = Find(*tuple, "payload_size");
	if (!BoundedInteger(size, 40408, 32 * 1024 * 1024) || composition.package_id != package_id)
		return Invalid("invalid composition size or package binding");
	composition.payload_size = static_cast<std::uint64_t>(size->integer_value);
	*result = std::move(parsed);
	return {};
}

Error ReadSingleCompositionTuple(const json::Value& root, const std::string& package_id,
	CoreCompositionRequest* result)
{
	Error error;
	const auto* tuple = Find(root, "composition");
	if (!tuple || tuple->type != json::Type::object)
		return Invalid("composition must be an object");
	const char* const tuple_fields[] = {"composition_id", "package_id", "expansion_id",
		"shell_sha256", "payload_sha256", "payload_size"};
	if (!HasOnly(*tuple, tuple_fields, 6, &error)) return error;
	auto& c = result->composition;
	std::string* destinations[] = {&c.id, &c.package_id, &c.expansion_id,
		&c.shell_sha256, &c.payload_sha256};
	for (unsigned i = 0; i < 5; ++i) {
		const std::string* value = nullptr;
		if (!StringMember(*tuple, tuple_fields[i], &value, &error)) return error;
		if (!PackageID(*value)) return Invalid("composition identities must be lowercase SHA-256");
		*destinations[i] = *value;
	}
	const auto* size = Find(*tuple, "payload_size");
	if (!size || size->type != json::Type::integer || size->integer_value < 40408 ||
		size->integer_value > 32 * 1024 * 1024 || c.package_id != package_id)
		return Invalid("invalid composition size or package binding");
	c.payload_size = static_cast<std::uint64_t>(size->integer_value);
	return {};
}

} // namespace detail
} // namespace daemon
} // namespace mister
