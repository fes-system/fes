// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/core_package.hpp"
#include "native/appcore_elf.hpp"
#include "daemon/json.hpp"
#include "native/de25_core_contract.hpp"
#include "native/generated/de25_nano_programming.hpp"

#include "native/generated/de10_nano_programming.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_display_plane.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/machine_record.hpp"
#include "native/sha256.hpp"

#include <toml.hpp>

#include <arpa/inet.h>
#include <dirent.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <cerrno>
#include <cstring>
#include <initializer_list>
#include <limits>
#include <set>
#include <sstream>
#include <utility>

namespace mister {
namespace native {
namespace {

constexpr std::uint64_t kMaximumManifestSize = 65536;
constexpr std::uint64_t kMaximumPayloadSize = 32u * 1024u * 1024u;
// corepackage.MaxSourceNotice: the bound is on the notice as the protocol echoes
// it (JSON-escaped), so a response carrying two descriptors (the running
// package and an inspected one) with admitted notices fits 64 KiB.
constexpr std::size_t kMaximumSourceNotice = 16u * 1024u;

Error Invalid(const std::string& message)
{
	return {ErrorCode::invalid_request, message};
}

class DirectoryDescriptor {
public:
	explicit DirectoryDescriptor(int descriptor) : descriptor_(descriptor) {}
	~DirectoryDescriptor() { if (descriptor_ >= 0) close(descriptor_); }
	DirectoryDescriptor(const DirectoryDescriptor&) = delete;
	DirectoryDescriptor& operator=(const DirectoryDescriptor&) = delete;
	int get() const { return descriptor_; }
private:
	int descriptor_;
};

Error CheckDirectoryEntries(int directory, const CoreDescriptor& descriptor)
{
	const int scan_descriptor = openat(directory, ".",
		O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC);
	if (scan_descriptor < 0) return Invalid("cannot inspect package directory");
	DIR* scan = fdopendir(scan_descriptor);
	if (scan == nullptr) {
		close(scan_descriptor);
		return Invalid("cannot inspect package directory");
	}
	std::set<std::string> names;
	errno = 0;
	while (dirent* entry = readdir(scan)) {
		const std::string name(entry->d_name);
		if (name != "." && name != "..") names.insert(name);
		errno = 0;
	}
	const int scan_error = errno;
	closedir(scan);
	if (scan_error != 0) return Invalid("cannot inspect package directory");
	std::set<std::string> expected = {"core.rbf", "manifest.toml"};
	if (descriptor.format == 3 || descriptor.format == 4) expected.insert("rom-map.json");
	if (descriptor.format == 5) expected.insert("persona.rbf");
	if (descriptor.format == 6 && descriptor.has_cpu && descriptor.cpu.has_binary)
		expected.insert("appcore.elf");
	if (names != expected)
		return Invalid("package directory members do not match manifest format");
	return {};
}

Error ReadArtifact(const Artifact& artifact, std::string* bytes)
{
	if (artifact.size() > std::numeric_limits<std::size_t>::max())
		return Invalid("package member is too large for this runtime");
	std::string content(static_cast<std::size_t>(artifact.size()), '\0');
	std::size_t offset = 0;
	while (offset < content.size()) {
		const ssize_t count = pread(artifact.fd(), &content[offset],
			content.size() - offset, static_cast<off_t>(offset));
		if (count < 0 && errno == EINTR) continue;
		if (count <= 0) return Invalid("incomplete package member read");
		offset += static_cast<std::size_t>(count);
	}
	*bytes = std::move(content);
	return {};
}

Error HashArtifact(const Artifact& artifact, Sha256* hash)
{
	std::array<unsigned char, 16384> buffer = {};
	std::uint64_t offset = 0;
	while (offset < artifact.size()) {
		const std::size_t wanted = static_cast<std::size_t>(
			std::min<std::uint64_t>(buffer.size(), artifact.size() - offset));
		const ssize_t count = pread(artifact.fd(), buffer.data(), wanted,
			static_cast<off_t>(offset));
		if (count < 0 && errno == EINTR) continue;
		if (count <= 0) return Invalid("incomplete payload read");
		hash->Update(buffer.data(), static_cast<std::size_t>(count));
		offset += static_cast<std::size_t>(count);
	}
	return {};
}

void HashLittleEndian64(Sha256* hash, std::uint64_t value)
{
	std::uint8_t bytes[8] = {};
	for (unsigned index = 0; index < 8; ++index)
		bytes[index] = static_cast<std::uint8_t>(value >> (index * 8));
	hash->Update(bytes, sizeof(bytes));
}

bool ValidUtf8Text(const std::string& value, std::size_t maximum,
	bool allow_empty)
{
	if ((!allow_empty && value.empty()) || value.size() > maximum) return false;
	for (std::size_t index = 0; index < value.size();) {
		const unsigned char first = static_cast<unsigned char>(value[index]);
		std::size_t continuation = 0;
		std::uint32_t codepoint = 0;
		if (first <= 0x7f) {
			codepoint = first;
		} else if (first >= 0xc2 && first <= 0xdf) {
			continuation = 1;
			codepoint = first & 0x1fu;
		} else if (first >= 0xe0 && first <= 0xef) {
			continuation = 2;
			codepoint = first & 0x0fu;
		} else if (first >= 0xf0 && first <= 0xf4) {
			continuation = 3;
			codepoint = first & 0x07u;
		} else {
			return false;
		}
		if (index + continuation >= value.size()) return false;
		for (std::size_t offset = 1; offset <= continuation; ++offset) {
			const unsigned char byte = static_cast<unsigned char>(value[index + offset]);
			if ((byte & 0xc0u) != 0x80u) return false;
			codepoint = (codepoint << 6) | (byte & 0x3fu);
		}
		if ((continuation == 1 && codepoint < 0x80u) ||
			(continuation == 2 && codepoint < 0x800u) ||
			(continuation == 3 && codepoint < 0x10000u) ||
			(codepoint >= 0xd800u && codepoint <= 0xdfffu) ||
			codepoint > 0x10ffffu || codepoint <= 0x1fu ||
			(codepoint >= 0x7fu && codepoint <= 0x9fu))
			return false;
		index += continuation + 1;
	}
	return true;
}

bool ValidIdentifier(const std::string& value)
{
	if (value.empty() || value.size() > 96 || value[0] < 'a' || value[0] > 'z')
		return false;
	for (const unsigned char byte : value) {
		if (!((byte >= 'a' && byte <= 'z') || (byte >= '0' && byte <= '9') ||
			byte == '_' || byte == '.' || byte == '-')) return false;
	}
	return true;
}

bool ValidHex(const std::string& value, std::size_t length, bool lowercase_only)
{
	if (value.size() != length) return false;
	for (const unsigned char byte : value) {
		if (byte >= '0' && byte <= '9') continue;
		if (byte >= 'a' && byte <= 'f') continue;
		if (!lowercase_only && byte >= 'A' && byte <= 'F') continue;
		return false;
	}
	return true;
}

bool ValidSemverIdentifier(const std::string& value, bool prerelease)
{
	if (value.empty()) return false;
	bool numeric = true;
	for (const unsigned char byte : value) {
		if (!((byte >= '0' && byte <= '9') || (byte >= 'A' && byte <= 'Z') ||
			(byte >= 'a' && byte <= 'z') || byte == '-')) return false;
		if (byte < '0' || byte > '9') numeric = false;
	}
	return !(prerelease && numeric && value.size() > 1 && value[0] == '0');
}

bool ValidSemver(const std::string& value)
{
	std::size_t build = value.find('+');
	if (build != std::string::npos && value.find('+', build + 1) != std::string::npos)
		return false;
	const std::string without_build = value.substr(0, build);
	const std::string build_text = build == std::string::npos ? "" : value.substr(build + 1);
	std::size_t prerelease = without_build.find('-');
	const std::string release = without_build.substr(0, prerelease);
	const std::string prerelease_text = prerelease == std::string::npos ? "" :
		without_build.substr(prerelease + 1);
	std::vector<std::string> release_parts;
	std::size_t start = 0;
	while (start <= release.size()) {
		const std::size_t end = release.find('.', start);
		release_parts.push_back(release.substr(start, end - start));
		if (end == std::string::npos) break;
		start = end + 1;
	}
	if (release_parts.size() != 3) return false;
	for (const std::string& part : release_parts) {
		if (part.empty() || (part.size() > 1 && part[0] == '0')) return false;
		for (const unsigned char byte : part)
			if (byte < '0' || byte > '9') return false;
	}
	auto valid_list = [](const std::string& text, bool pre) {
		if (text.empty()) return false;
		std::size_t begin = 0;
		while (begin <= text.size()) {
			const std::size_t end = text.find('.', begin);
			if (!ValidSemverIdentifier(text.substr(begin, end - begin), pre)) return false;
			if (end == std::string::npos) break;
			begin = end + 1;
		}
		return true;
	};
	if (prerelease != std::string::npos && !valid_list(prerelease_text, true)) return false;
	if (build != std::string::npos && !valid_list(build_text, false)) return false;
	return true;
}

bool UriUnreserved(unsigned char byte)
{
	return (byte >= 'a' && byte <= 'z') || (byte >= 'A' && byte <= 'Z') ||
		(byte >= '0' && byte <= '9') || std::strchr("-._~", byte);
}

bool UriSubDelimiter(unsigned char byte)
{
	return std::strchr("!$&'()*+,;=", byte);
}

bool ValidUriComponent(const std::string& value, bool allow_colon_at,
	bool allow_slash_question)
{
	for (std::size_t index = 0; index < value.size(); ++index) {
		const unsigned char byte = static_cast<unsigned char>(value[index]);
		if (UriUnreserved(byte) || UriSubDelimiter(byte) ||
			(allow_colon_at && (byte == ':' || byte == '@')) ||
			(allow_slash_question && (byte == '/' || byte == '?'))) continue;
		if (byte != '%' || index + 2 >= value.size() ||
			!ValidHex(value.substr(index + 1, 2), 2, false)) return false;
		index += 2;
	}
	return true;
}

bool ValidAuthority(const std::string& authority)
{
	if (authority.empty() || authority.find('@') != std::string::npos) return false;
	auto valid_port = [](const std::string& port) {
		for (const unsigned char byte : port)
			if (byte < '0' || byte > '9') return false;
		return true;
	};
	if (authority[0] == '[') {
		const std::size_t right = authority.find(']');
		if (right == std::string::npos || right <= 1 ||
			authority.find('[', 1) != std::string::npos ||
			authority.find(']', right + 1) != std::string::npos ||
			(right + 1 != authority.size() && authority[right + 1] != ':')) return false;
		const std::string address = authority.substr(1, right - 1);
		unsigned char binary[16] = {};
		bool valid_address = inet_pton(AF_INET6, address.c_str(), binary) == 1;
		if (!valid_address && address.size() > 3 && address[0] == 'v') {
			const std::size_t dot = address.find('.');
			valid_address = dot > 1 && dot + 1 < address.size() &&
				ValidHex(address.substr(1, dot - 1), dot - 1, false);
			for (std::size_t index = dot + 1; valid_address && index < address.size(); ++index) {
				const unsigned char byte = static_cast<unsigned char>(address[index]);
				valid_address = UriUnreserved(byte) || UriSubDelimiter(byte) || byte == ':';
			}
		}
		return valid_address && (right + 1 == authority.size() ||
			valid_port(authority.substr(right + 2)));
	}
	if (authority.find('[') != std::string::npos ||
		authority.find(']') != std::string::npos) return false;
	const std::size_t colon = authority.rfind(':');
	if (colon != std::string::npos && authority.find(':') != colon) return false;
	const std::string host = authority.substr(0, colon);
	return ValidUriComponent(host, false, false) &&
		(colon == std::string::npos || valid_port(authority.substr(colon + 1)));
}

bool ValidRepository(const std::string& value)
{
	const std::string scheme = "https://";
	if (value.compare(0, scheme.size(), scheme) != 0) return false;
	const std::size_t authority_end = value.find_first_of("/?#", scheme.size());
	const std::size_t end = authority_end == std::string::npos ? value.size() : authority_end;
	if (!ValidAuthority(value.substr(scheme.size(), end - scheme.size()))) return false;

	const std::size_t fragment = value.find('#', end);
	if (fragment != std::string::npos && value.find('#', fragment + 1) != std::string::npos)
		return false;
	std::size_t query = value.find('?', end);
	if (fragment != std::string::npos && query > fragment) query = std::string::npos;
	const std::size_t path_end = std::min(query == std::string::npos ? value.size() : query,
		fragment == std::string::npos ? value.size() : fragment);
	const std::string path = value.substr(end, path_end - end);
	if ((!path.empty() && path[0] != '/') || !ValidUriComponent(path, true, true))
		return false;
	if (query != std::string::npos) {
		const std::size_t query_end = fragment == std::string::npos ? value.size() : fragment;
		if (!ValidUriComponent(value.substr(query + 1, query_end - query - 1), true, true))
			return false;
	}
	return fragment == std::string::npos ||
		ValidUriComponent(value.substr(fragment + 1), true, true);
}

Error CheckKeys(const toml::table& table,
	std::initializer_list<const char*> required,
	std::initializer_list<const char*> optional = {})
{
	std::set<std::string> allowed;
	for (const char* key : required) allowed.insert(key);
	for (const char* key : optional) allowed.insert(key);
	for (const auto& item : table)
		if (allowed.count(item.first) == 0) return Invalid("unknown manifest field: " + item.first);
	for (const char* key : required)
		if (table.count(key) == 0) return Invalid(std::string("missing manifest field: ") + key);
	return {};
}

const toml::value* Field(const toml::table& table, const char* key)
{
	const auto found = table.find(key);
	return found == table.end() ? nullptr : &found->second;
}

Error TableField(const toml::table& parent, const char* key, const toml::table** output)
{
	const toml::value* value = Field(parent, key);
	if (value == nullptr || !value->is_table())
		return Invalid(std::string("manifest field must be a table: ") + key);
	*output = &value->as_table(std::nothrow);
	return {};
}

Error StringField(const toml::table& table, const char* key, std::string* output)
{
	const toml::value* value = Field(table, key);
	if (value == nullptr || !value->is_string())
		return Invalid(std::string("manifest field must be a string: ") + key);
	*output = value->as_string(std::nothrow).str;
	return {};
}

Error IntegerField(const toml::table& table, const char* key, std::int64_t* output)
{
	const toml::value* value = Field(table, key);
	if (value == nullptr || !value->is_integer())
		return Invalid(std::string("manifest field must be an integer: ") + key);
	*output = value->as_integer(std::nothrow);
	return {};
}

Error ContractFields(const toml::table& table, VersionedContract* contract)
{
	Error error = CheckKeys(table, {"id", "major", "minor"});
	std::int64_t major = 0, minor = 0;
	if (error.ok()) error = StringField(table, "id", &contract->id);
	if (error.ok()) error = IntegerField(table, "major", &major);
	if (error.ok()) error = IntegerField(table, "minor", &minor);
	if (!error.ok()) return error;
	if (!ValidIdentifier(contract->id) || major < 1 || major > 65535 ||
		minor < 0 || minor > 65535) return Invalid("invalid versioned contract");
	contract->major = static_cast<std::uint16_t>(major);
	contract->minor = static_cast<std::uint16_t>(minor);
	return {};
}

// The manifest's optional [source], with corepackage.validateSource's rules.
static Error ParseSource(const toml::table& root, CoreSource* source)
{
	const toml::table* table = nullptr;
	Error error = TableField(root, "source", &table);
	if (!error.ok()) return error;
	error = CheckKeys(*table, {"license", "repository", "revision", "notice"},
		{"upstream_repository", "upstream_revision"});
	if (error.ok()) error = StringField(*table, "license", &source->license);
	if (error.ok()) error = StringField(*table, "repository", &source->repository);
	if (error.ok()) error = StringField(*table, "revision", &source->revision);
	if (error.ok()) error = StringField(*table, "notice", &source->notice);
	const bool upstream = Field(*table, "upstream_repository") != nullptr;
	if (error.ok() && upstream != (Field(*table, "upstream_revision") != nullptr))
		return Invalid("source upstream repository and revision go together");
	if (error.ok() && upstream) error = StringField(*table, "upstream_repository", &source->upstream_repository);
	if (error.ok() && upstream) error = StringField(*table, "upstream_revision", &source->upstream_revision);
	if (!error.ok()) return error;
	// The notice is multi-line: newlines and tabs are its only control characters.
	std::string notice = source->notice;
	for (char& byte : notice)
		if (byte == '\n' || byte == '\t') byte = ' ';
	if (!ValidUtf8Text(source->license, 512, false) ||
		!ValidRepository(source->repository) || !ValidHex(source->revision, 40, false) ||
		(upstream && (!ValidRepository(source->upstream_repository) ||
			!ValidHex(source->upstream_revision, 40, false))) ||
		!ValidUtf8Text(notice, kMaximumSourceNotice, false))
		return Invalid("invalid source provenance");
	std::size_t escaped = 0;
	for (char byte : source->notice)
		escaped += (byte == '"' || byte == '\\' || byte == '\n' || byte == '\t') ? 2 : 1;
	if (escaped > kMaximumSourceNotice) return Invalid("source notice exceeds its escaped size limit");
	return {};
}

// Exact validation rules matching Go corepackage/format6.go (ADR 0016).
static bool ValidMediaExtension(const std::string& ext)
{
	if (ext.size() < 2 || ext.size() > 16 || ext[0] != '.') return false;
	for (std::size_t i = 1; i < ext.size(); ++i) {
		const char c = ext[i];
		if (!((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9'))) return false;
	}
	return true;
}

static bool ValidFirmwareCandidate(const std::string& name)
{
	if (name.empty() || name.size() > 128 || name == "." || name == ".." ||
		name.find("..") != std::string::npos) return false;
	for (unsigned char c : name) {
		if (c == '/' || c == '\\' || c < 32 || c == 127) return false;
	}
	return ValidUtf8Text(name, 128, false);
}

static bool ParseUniqueExtensions(const toml::table& table, const char* key,
	std::size_t limit, std::vector<std::string>* out)
{
	const toml::value* value = Field(table, key);
	if (value == nullptr) return true;
	if (!value->is_array()) return false;
	const auto& arr = value->as_array(std::nothrow);
	if (arr.size() > limit) return false;
	std::set<std::string> seen;
	for (const toml::value& item : arr) {
		if (!item.is_string()) return false;
		const std::string& ext = item.as_string(std::nothrow).str;
		if (!ValidMediaExtension(ext) || !seen.insert(ext).second) return false;
		out->push_back(ext);
	}
	return true;
}

static bool BoolField(const toml::table& table, const char* key, bool* output)
{
	const toml::value* value = Field(table, key);
	if (value == nullptr || !value->is_boolean()) return false;
	*output = value->as_boolean(std::nothrow);
	return true;
}

static Error ParseMedia(const toml::table& root, CoreMediaDeclaration* media)
{
	const toml::table* table = nullptr;
	Error error = TableField(root, "media", &table);
	if (!error.ok()) return error;
	if (!(error = CheckKeys(*table, {"slots"})).ok()) return error;
	const toml::value* slots_val = Field(*table, "slots");
	if (slots_val == nullptr || !slots_val->is_array()) return Invalid("media.slots must be an array");
	const auto& slots = slots_val->as_array(std::nothrow);
	if (slots.empty() || slots.size() > 8) return Invalid("media.slots must contain 1 through 8 slots");
	static const std::set<std::string> kKinds = {"cartridge", "disk", "floppy", "hard_disk", "disc", "cassette", "romset"};
	static const std::set<std::string> kTrans = {"rom-load", "removable", "block", "mister-ioctl", "mister-sd"};
	std::set<std::string> seen;
	for (const toml::value& item : slots) {
		if (!item.is_table()) return Invalid("media slot must be a table");
		const toml::table& slot_tbl = item.as_table(std::nothrow);
		error = CheckKeys(slot_tbl,
			{"id", "kind", "transport", "target_index", "required", "hot_swap", "writable", "min_bytes", "max_bytes"},
			{"extensions", "format", "icon"});
		if (!error.ok()) return error;
		CoreMediaSlot slot;
		std::int64_t target_index = 0, min_bytes = 0, max_bytes = 0;
		if (!(error = StringField(slot_tbl, "id", &slot.id)).ok() ||
			!(error = StringField(slot_tbl, "kind", &slot.kind)).ok() ||
			!(error = StringField(slot_tbl, "transport", &slot.transport)).ok() ||
			!(error = IntegerField(slot_tbl, "target_index", &target_index)).ok() ||
			!(error = IntegerField(slot_tbl, "min_bytes", &min_bytes)).ok() ||
			!(error = IntegerField(slot_tbl, "max_bytes", &max_bytes)).ok()) return error;
		if (!BoolField(slot_tbl, "required", &slot.required) ||
			!BoolField(slot_tbl, "hot_swap", &slot.hot_swap) ||
			!BoolField(slot_tbl, "writable", &slot.writable))
			return Invalid("media slot flags must be booleans");
		if (!ValidIdentifier(slot.id) || !seen.insert(slot.id).second ||
			kKinds.count(slot.kind) == 0 || kTrans.count(slot.transport) == 0 ||
			target_index < 0 || target_index > 255 ||
			min_bytes < 1 || min_bytes > 943718400 ||
			max_bytes < min_bytes || max_bytes > 943718400)
			return Invalid("invalid media slot declaration");
		slot.target_index = static_cast<std::uint8_t>(target_index);
		slot.min_bytes = static_cast<std::uint64_t>(min_bytes);
		slot.max_bytes = static_cast<std::uint64_t>(max_bytes);
		if (!ParseUniqueExtensions(slot_tbl, "extensions", 32, &slot.extensions))
			return Invalid("invalid media slot extensions");
		if (Field(slot_tbl, "format") != nullptr) {
			if (!(error = StringField(slot_tbl, "format", &slot.format)).ok()) return error;
			if (!ValidIdentifier(slot.format)) return Invalid("invalid media slot format");
		}
		if (Field(slot_tbl, "icon") != nullptr) {
			if (!(error = StringField(slot_tbl, "icon", &slot.icon)).ok()) return error;
			if (!ValidIdentifier(slot.icon)) return Invalid("invalid media slot icon");
		}
		media->slots.push_back(std::move(slot));
	}
	return {};
}

static Error ParseFirmware(const toml::table& root, CoreFirmwareDeclaration* firmware)
{
	const toml::table* table = nullptr;
	Error error = TableField(root, "firmware", &table);
	if (!error.ok()) return error;
	if (!(error = CheckKeys(*table, {"slots"})).ok()) return error;
	const toml::value* slots_val = Field(*table, "slots");
	if (slots_val == nullptr || !slots_val->is_array()) return Invalid("firmware.slots must be an array");
	const auto& slots = slots_val->as_array(std::nothrow);
	if (slots.empty() || slots.size() > 8) return Invalid("firmware.slots must contain 1 through 8 slots");
	static const std::set<std::string> kDeliveries = {"rom-link", "rom-load", "mister-ioctl", "mister-neogeo-pack", "mister-snes-chip", "mister-snes-chip-optional"};
	std::set<std::string> seen_slots;
	for (const toml::value& item : slots) {
		if (!item.is_table()) return Invalid("firmware slot must be a table");
		const toml::table& slot_tbl = item.as_table(std::nothrow);
		error = CheckKeys(slot_tbl, {"id", "required", "delivery", "files"}, {"when_extensions", "region_keyed"});
		if (!error.ok()) return error;
		CoreFirmwareSlot slot;
		if (!(error = StringField(slot_tbl, "id", &slot.id)).ok() ||
			!(error = StringField(slot_tbl, "delivery", &slot.delivery)).ok()) return error;
		if (!BoolField(slot_tbl, "required", &slot.required))
			return Invalid("firmware slot required must be boolean");
		if (Field(slot_tbl, "region_keyed") != nullptr && !BoolField(slot_tbl, "region_keyed", &slot.region_keyed))
			return Invalid("firmware slot region_keyed must be boolean");
		if (!ValidIdentifier(slot.id) || !seen_slots.insert(slot.id).second || kDeliveries.count(slot.delivery) == 0)
			return Invalid("invalid firmware slot declaration");
		if (!ParseUniqueExtensions(slot_tbl, "when_extensions", 16, &slot.when_extensions))
			return Invalid("invalid firmware slot when_extensions");
		const toml::value* files_val = Field(slot_tbl, "files");
		if (files_val == nullptr || !files_val->is_array()) return Invalid("firmware slot files must be an array");
		const auto& files = files_val->as_array(std::nothrow);
		if (files.empty() || files.size() > 8) return Invalid("firmware slot files must contain 1 through 8 entries");
		const bool multi_file = files.size() > 1;
		std::set<std::string> seen_roles;
		for (const toml::value& fitem : files) {
			if (!fitem.is_table()) return Invalid("firmware file must be a table");
			const toml::table& ftbl = fitem.as_table(std::nothrow);
			if (!(error = CheckKeys(ftbl, {"role", "target_index", "sizes"}, {"candidates"})).ok()) return error;
			CoreFirmwareFile file;
			std::int64_t target_index = 0;
			if (!(error = StringField(ftbl, "role", &file.role)).ok() ||
				!(error = IntegerField(ftbl, "target_index", &target_index)).ok()) return error;
			if (!ValidIdentifier(file.role) || !seen_roles.insert(file.role).second ||
				target_index < 0 || target_index > 255)
				return Invalid("invalid firmware file declaration");
			file.target_index = static_cast<std::uint8_t>(target_index);
			const toml::value* cand_val = Field(ftbl, "candidates");
			if (cand_val != nullptr) {
				if (!cand_val->is_array()) return Invalid("firmware file candidates must be an array");
				const auto& cands = cand_val->as_array(std::nothrow);
				if (cands.size() > 8) return Invalid("firmware file candidates exceeds 8 entries");
				std::set<std::string> seen_cands;
				for (const toml::value& citem : cands) {
					if (!citem.is_string()) return Invalid("firmware candidate must be a string");
					const std::string& name = citem.as_string(std::nothrow).str;
					if (!ValidFirmwareCandidate(name) || !seen_cands.insert(name).second)
						return Invalid("invalid or duplicate firmware candidate");
					file.candidates.push_back(name);
				}
			}
			if (multi_file && file.candidates.empty())
				return Invalid("multi-file firmware slot requires candidates");
			const toml::value* sizes_val = Field(ftbl, "sizes");
			if (sizes_val == nullptr || !sizes_val->is_array()) return Invalid("firmware file sizes must be an array");
			const auto& sizes = sizes_val->as_array(std::nothrow);
			if (sizes.empty() || sizes.size() > 8) return Invalid("firmware file sizes must contain 1 through 8 entries");
			std::set<std::uint64_t> seen_sizes;
			for (const toml::value& sitem : sizes) {
				if (!sitem.is_integer()) return Invalid("firmware size must be an integer");
				const std::int64_t sz = sitem.as_integer(std::nothrow);
				if (sz < 1 || sz > 16777216 || !seen_sizes.insert(static_cast<std::uint64_t>(sz)).second)
					return Invalid("invalid or duplicate firmware size");
				file.sizes.push_back(static_cast<std::uint64_t>(sz));
			}
			slot.files.push_back(std::move(file));
		}
		firmware->slots.push_back(std::move(slot));
	}
	return {};
}

} // namespace
} // namespace native

namespace native {
namespace {

static bool IsAllowedCpuRoutine(const std::string& name)
{
	static const std::set<std::string> kRoutines = {
		"fes.routine.hdmi_scanout",
		"fes.routine.hdmi_helper",
		"fes.routine.usb_input",
		"fes.routine.audio_fifo",
		"fes.routine.ata_paged",
		"fes.routine.atapi_cd",
	};
	return kRoutines.count(name) != 0 || IsCustomAppCoreRoutine(name);
}

static bool IsPowerOfTwoU64(std::uint64_t v)
{
	return v > 0 && (v & (v - 1u)) == 0;
}

static Error ParseCpuSlot(const toml::table& tbl, const std::string& slot_name,
	const std::string& field, CoreCpuSlot* out)
{
	static const std::set<std::string> kModes = {"off", "exclusive", "pipeline"};
	Error error = CheckKeys(tbl, {"mode"}, {"routine", "routines", "max_step_us", "scanout_role"});
	if (!error.ok()) return error;
	CoreCpuSlot slot;
	if (!(error = StringField(tbl, "mode", &slot.mode)).ok()) return error;
	if (kModes.count(slot.mode) == 0) return Invalid(field + ".mode is invalid");
	if (Field(tbl, "scanout_role") != nullptr) {
		if (slot_name != "perf1") return Invalid(field + ".scanout_role is allowed only on perf1");
		if (!(error = StringField(tbl, "scanout_role", &slot.scanout_role)).ok()) return error;
		if (!slot.scanout_role.empty() && slot.scanout_role != "presenter")
			return Invalid(field + ".scanout_role is invalid");
	}
	if (slot.mode == "off") {
		if (Field(tbl, "routine") != nullptr || Field(tbl, "routines") != nullptr ||
			Field(tbl, "max_step_us") != nullptr || Field(tbl, "scanout_role") != nullptr)
			return Invalid(field + " mode off cannot specify routine, routines, max_step_us, or scanout_role");
	} else if (slot.mode == "exclusive") {
		if (Field(tbl, "routines") != nullptr || Field(tbl, "max_step_us") != nullptr)
			return Invalid(field + " mode exclusive cannot specify routines or max_step_us");
		if (!(error = StringField(tbl, "routine", &slot.routine)).ok()) return error;
		if (!IsAllowedCpuRoutine(slot.routine)) return Invalid(field + ".routine is invalid");
		if (slot.scanout_role == "presenter" && !IsCustomAppCoreRoutine(slot.routine))
			return Invalid(field + ".scanout_role presenter requires custom: routine");
	} else {
		if (Field(tbl, "routine") != nullptr || Field(tbl, "scanout_role") != nullptr)
			return Invalid(field + " mode pipeline cannot specify routine or scanout_role");
		const toml::value* list_val = Field(tbl, "routines");
		if (list_val == nullptr || !list_val->is_array())
			return Invalid(field + ".routines must be an array");
		const auto& arr = list_val->as_array(std::nothrow);
		if (arr.empty() || arr.size() > 8)
			return Invalid(field + ".routines must contain 1 through 8 entries");
		std::set<std::string> seen;
		for (const toml::value& item : arr) {
			if (!item.is_string()) return Invalid(field + ".routines entries must be strings");
			const std::string& name = item.as_string(std::nothrow).str;
			if (!IsAllowedCpuRoutine(name)) return Invalid(field + ".routines entry is invalid");
			if (name == "fes.routine.hdmi_helper")
				return Invalid(field + ".routines cannot include fes.routine.hdmi_helper");
			if (!seen.insert(name).second)
				return Invalid(field + ".routines contains duplicate entry");
			slot.routines.push_back(name);
		}
		if (Field(tbl, "max_step_us") != nullptr) {
			std::int64_t step = 0;
			if (!(error = IntegerField(tbl, "max_step_us", &step)).ok()) return error;
			if (step < 10 || step > 2000)
				return Invalid(field + ".max_step_us must be 10 through 2000");
			slot.max_step_us = static_cast<std::uint32_t>(step);
		}
	}
	*out = std::move(slot);
	return {};
}

static Error ParseCpu(const toml::table& root, const CoreTarget& target,
	const std::vector<CoreInterface>& interfaces, CoreCpuDeclaration* cpu)
{
	if (target.platform != "de25_nano" || target.device != "A5EB013BB23BE4SCS")
		return Invalid("cpu declaration requires de25_nano target");
	const toml::table* table = nullptr;
	Error error = TableField(root, "cpu", &table);
	if (!error.ok()) return error;
	if (!(error = CheckKeys(*table, {"abi"}, {"slots", "binary", "fpga_coupling"})).ok()) return error;
	CoreCpuDeclaration out;
	if (!(error = StringField(*table, "abi", &out.abi)).ok()) return error;
	if (out.abi != "fes.appcore.v1") return Invalid("unsupported cpu.abi");
	if (Field(*table, "slots") != nullptr) {
		const toml::table* slots_tbl = nullptr;
		if (!(error = TableField(*table, "slots", &slots_tbl)).ok()) return error;
		if (!(error = CheckKeys(*slots_tbl, {}, {"perf1", "perf0", "eff0"})).ok()) return error;
		if (slots_tbl->empty()) return Invalid("cpu.slots must declare at least one slot");
		out.has_slots = true;
		if (Field(*slots_tbl, "perf1") != nullptr) {
			const toml::table* st = nullptr;
			if (!(error = TableField(*slots_tbl, "perf1", &st)).ok()) return error;
			if (!(error = ParseCpuSlot(*st, "perf1", "cpu.slots.perf1", &out.slots.perf1)).ok()) return error;
			out.slots.has_perf1 = true;
		}
		if (Field(*slots_tbl, "perf0") != nullptr) {
			const toml::table* st = nullptr;
			if (!(error = TableField(*slots_tbl, "perf0", &st)).ok()) return error;
			if (!(error = ParseCpuSlot(*st, "perf0", "cpu.slots.perf0", &out.slots.perf0)).ok()) return error;
			out.slots.has_perf0 = true;
		}
		if (Field(*slots_tbl, "eff0") != nullptr) {
			const toml::table* st = nullptr;
			if (!(error = TableField(*slots_tbl, "eff0", &st)).ok()) return error;
			if (!(error = ParseCpuSlot(*st, "eff0", "cpu.slots.eff0", &out.slots.eff0)).ok()) return error;
			out.slots.has_eff0 = true;
		}
	}
	if (Field(*table, "binary") != nullptr) {
		const toml::table* bt = nullptr;
		if (!(error = TableField(*table, "binary", &bt)).ok()) return error;
		if (!(error = CheckKeys(*bt, {"file", "size", "sha256", "scratch_bytes", "shared_bytes"},
			{"jit_bytes", "jit_exec_slots"})).ok()) return error;
		std::int64_t sz = 0, scratch = 0, shared = 0, jit = 0;
		if (!(error = StringField(*bt, "file", &out.binary.file)).ok()) return error;
		if (out.binary.file != "appcore.elf") return Invalid("cpu.binary.file must be appcore.elf");
		if (!(error = IntegerField(*bt, "size", &sz)).ok()) return error;
		if (sz < 1 || static_cast<std::uint64_t>(sz) > kAppCoreMaxELFBytes)
			return Invalid("cpu.binary.size out of bounds");
		out.binary.size = static_cast<std::uint64_t>(sz);
		if (!(error = StringField(*bt, "sha256", &out.binary.sha256)).ok()) return error;
		if (!ValidHex(out.binary.sha256, 64, true)) return Invalid("invalid cpu.binary.sha256");
		if (!(error = IntegerField(*bt, "scratch_bytes", &scratch)).ok()) return error;
		if (!(error = IntegerField(*bt, "shared_bytes", &shared)).ok()) return error;
		if (Field(*bt, "jit_bytes") != nullptr) {
			if (!(error = IntegerField(*bt, "jit_bytes", &jit)).ok()) return error;
		}
		if (scratch < 0 || scratch > (8 * 1024 * 1024) || (scratch % 4096) != 0)
			return Invalid("invalid cpu.binary.scratch_bytes");
		if (shared < 0 || shared > (4 * 1024 * 1024) || (shared % 4096) != 0)
			return Invalid("invalid cpu.binary.shared_bytes");
		if (jit < 0 || jit > (16 * 1024 * 1024) || (jit % 4096) != 0)
			return Invalid("invalid cpu.binary.jit_bytes");
		out.binary.scratch_bytes = static_cast<std::uint64_t>(scratch);
		out.binary.shared_bytes = static_cast<std::uint64_t>(shared);
		out.binary.jit_bytes = static_cast<std::uint64_t>(jit);
		if (out.binary.scratch_bytes + out.binary.shared_bytes + out.binary.jit_bytes > kAppCoreMaxCombinedArenaBytes)
			return Invalid("cpu.binary combined arenas exceed 16 MiB");
		if (Field(*bt, "jit_exec_slots") != nullptr) {
			const toml::value* arr_v = Field(*bt, "jit_exec_slots");
			if (!arr_v->is_array()) return Invalid("cpu.binary.jit_exec_slots must be an array");
			std::set<std::string> seen_es;
			for (const toml::value& item : arr_v->as_array(std::nothrow)) {
				if (!item.is_string()) return Invalid("cpu.binary.jit_exec_slots entries must be strings");
				const std::string& es = item.as_string(std::nothrow).str;
				if (es != "perf1" && es != "perf0" && es != "eff0")
					return Invalid("invalid cpu.binary.jit_exec_slots entry");
				if (!seen_es.insert(es).second)
					return Invalid("duplicate cpu.binary.jit_exec_slots entry");
				out.binary.jit_exec_slots.push_back(es);
			}
		}
		if (out.binary.jit_bytes > 0 && out.binary.jit_exec_slots.empty())
			return Invalid("cpu.binary.jit_exec_slots required when jit_bytes > 0");
		if (out.binary.jit_bytes == 0 && !out.binary.jit_exec_slots.empty())
			return Invalid("cpu.binary.jit_exec_slots forbidden when jit_bytes == 0");
		out.has_binary = true;
	}
	CoreDescriptor tmp;
	tmp.format = 6;
	tmp.has_cpu = true;
	tmp.cpu = out;
	const ResolvedCoreCpuTopology resolved = ResolveCoreCpuTopology(tmp);
	const std::pair<const char*, const CoreCpuSlot*> all[3] = {
		{"perf1", &resolved.perf1},
		{"perf0", &resolved.perf0},
		{"eff0", &resolved.eff0},
	};
	std::map<std::string, const char*> seen;
	bool has_scanout = false;
	bool has_helper = false;
	bool uses_custom = false;
	for (const auto& entry : all) {
		std::vector<std::string> list;
		if (entry.second->mode == "exclusive") list.push_back(entry.second->routine);
		else if (entry.second->mode == "pipeline") list = entry.second->routines;
		for (const auto& r : list) {
			if (seen.count(r) != 0)
				return Invalid("routine " + r + " assigned to multiple CPU slots");
			seen[r] = entry.first;
			if (r == "fes.routine.hdmi_scanout") has_scanout = true;
			if (r == "fes.routine.hdmi_helper") has_helper = true;
			if (IsCustomAppCoreRoutine(r)) uses_custom = true;
		}
	}
	if (has_helper && !has_scanout)
		return Invalid("fes.routine.hdmi_helper requires fes.routine.hdmi_scanout on another slot");
	if (resolved.perf1.scanout_role == "presenter" && (has_scanout || has_helper))
		return Invalid("perf1 scanout_role presenter cannot be combined with fes.routine.hdmi_scanout or fes.routine.hdmi_helper");
	if (uses_custom && !out.has_binary)
		return Invalid("cpu.binary required when any slot uses custom:");
	if (!uses_custom && out.has_binary)
		return Invalid("cpu.binary forbidden when no slot uses custom:");
	if (out.has_binary) {
		for (const auto& es : out.binary.jit_exec_slots) {
			const CoreCpuSlot* target = nullptr;
			for (const auto& entry : all) {
				if (es == entry.first) { target = entry.second; break; }
			}
			bool has_custom = false;
			if (target != nullptr) {
				if (target->mode == "exclusive") {
					has_custom = IsCustomAppCoreRoutine(target->routine);
				} else if (target->mode == "pipeline") {
					for (const auto& r : target->routines) {
						if (IsCustomAppCoreRoutine(r)) { has_custom = true; break; }
					}
				}
			}
			if (!has_custom)
				return Invalid("cpu.binary.jit_exec_slots entry must run a custom: routine");
		}
	}
	if (Field(*table, "fpga_coupling") != nullptr) {
		const toml::table* ft = nullptr;
		if (!(error = TableField(*table, "fpga_coupling", &ft)).ok()) return error;
		if (!(error = CheckKeys(*ft, {}, {"mmio_aperture", "burst_window", "hps_window_slice",
			"coherent_bytes", "fpga_irqs"})).ok()) return error;
		if (Field(*ft, "mmio_aperture") != nullptr) {
			if (!(error = StringField(*ft, "mmio_aperture", &out.fpga_coupling.mmio_aperture)).ok()) return error;
			if (!out.fpga_coupling.mmio_aperture.empty() && out.fpga_coupling.mmio_aperture != "core-64k")
				return Invalid("invalid cpu.fpga_coupling.mmio_aperture");
		}
		if (Field(*ft, "burst_window") != nullptr) {
			if (!BoolField(*ft, "burst_window", &out.fpga_coupling.burst_window))
				return Invalid("cpu.fpga_coupling.burst_window must be a boolean");
		}
		if (Field(*ft, "hps_window_slice") != nullptr) {
			const toml::table* wt = nullptr;
			if (!(error = TableField(*ft, "hps_window_slice", &wt)).ok()) return error;
			if (!(error = CheckKeys(*wt, {"offset", "bytes"}, {})).ok()) return error;
			std::int64_t off = 0, bytes = 0;
			if (!(error = IntegerField(*wt, "offset", &off)).ok()) return error;
			if (!(error = IntegerField(*wt, "bytes", &bytes)).ok()) return error;
			if (off < 0x02000000 || bytes <= 0 || (off % 4096) != 0 || (bytes % 4096) != 0 ||
				static_cast<std::uint64_t>(off) + static_cast<std::uint64_t>(bytes) > 0x10000000ull)
				return Invalid("invalid cpu.fpga_coupling.hps_window_slice");
			bool has_iface = false;
			for (const auto& iface : interfaces) {
				if (iface.id == "fes.fabric.de25-hps-window" && iface.major == 1) {
					has_iface = true;
					break;
				}
			}
			if (!has_iface)
				return Invalid("cpu.fpga_coupling.hps_window_slice requires fes.fabric.de25-hps-window 1.x");
			out.fpga_coupling.has_hps_window_slice = true;
			out.fpga_coupling.hps_window_slice.offset = static_cast<std::uint64_t>(off);
			out.fpga_coupling.hps_window_slice.bytes = static_cast<std::uint64_t>(bytes);
		}
		if (Field(*ft, "coherent_bytes") != nullptr) {
			std::int64_t cb = 0;
			if (!(error = IntegerField(*ft, "coherent_bytes", &cb)).ok()) return error;
			if (cb < 0) return Invalid("invalid cpu.fpga_coupling.coherent_bytes");
			const std::uint64_t ucb = static_cast<std::uint64_t>(cb);
			if (ucb != 0 && (ucb < 262144u || ucb > 2097152u || !IsPowerOfTwoU64(ucb)))
				return Invalid("invalid cpu.fpga_coupling.coherent_bytes");
			if (ucb != 0) {
				if (!out.has_binary)
					return Invalid("cpu.fpga_coupling.coherent_bytes requires a custom: routine and cpu.binary");
				bool has_coh_iface = false;
				for (const auto& iface : interfaces) {
					if (iface.id == "fes.fabric.de25-coherent-arena" && iface.major == 1) {
						has_coh_iface = true;
						break;
					}
				}
				if (!has_coh_iface)
					return Invalid("cpu.fpga_coupling.coherent_bytes requires fes.fabric.de25-coherent-arena 1.x");
			}
			out.fpga_coupling.coherent_bytes = ucb;
		}
		if (Field(*ft, "fpga_irqs") != nullptr) {
			const toml::value* irqs_v = Field(*ft, "fpga_irqs");
			if (!irqs_v->is_array()) return Invalid("cpu.fpga_coupling.fpga_irqs must be an array");
			const auto& arr = irqs_v->as_array(std::nothrow);
			if (arr.size() > 8) return Invalid("cpu.fpga_coupling.fpga_irqs exceeds 8 entries");
			std::set<std::uint32_t> seen_lines;
			for (const toml::value& item : arr) {
				if (!item.is_table()) return Invalid("fpga_irqs entry must be a table");
				const toml::table& it = item.as_table(std::nothrow);
				if (!(error = CheckKeys(it, {"line", "target", "trigger", "mode"}, {})).ok()) return error;
				CoreCpuFpgaIrq irq;
				std::int64_t line = 0;
				if (!(error = IntegerField(it, "line", &line)).ok()) return error;
				if (line < 0 || line > 63) return Invalid("fpga_irqs.line must be 0..63");
				irq.line = static_cast<std::uint32_t>(line);
				if (!seen_lines.insert(irq.line).second) return Invalid("duplicate fpga_irqs.line");
				if (!(error = StringField(it, "target", &irq.target)).ok()) return error;
				const CoreCpuSlot* target_slot = nullptr;
				if (irq.target == "perf1") target_slot = &resolved.perf1;
				else if (irq.target == "perf0") target_slot = &resolved.perf0;
				else if (irq.target == "eff0") target_slot = &resolved.eff0;
				else return Invalid("invalid fpga_irqs.target");
				if (target_slot->mode == "off") return Invalid("fpga_irqs targets off slot");
				if (!(error = StringField(it, "trigger", &irq.trigger)).ok()) return error;
				if (irq.trigger != "edge" && irq.trigger != "level") return Invalid("invalid fpga_irqs.trigger");
				if (!(error = StringField(it, "mode", &irq.mode)).ok()) return error;
				if (irq.mode != "wfi" && irq.mode != "vector") return Invalid("invalid fpga_irqs.mode");
				out.fpga_coupling.fpga_irqs.push_back(std::move(irq));
			}
		}
		out.has_fpga_coupling = true;
	}
	*cpu = std::move(out);
	return {};
}

Error ParseManifest(const std::string& bytes, CoreDescriptor* descriptor)
{
	try {
		std::istringstream input(bytes);
		const toml::value root_value = toml::parse(input, "manifest.toml");
		if (!root_value.is_table()) return Invalid("manifest root must be a table");
		const toml::table& root = root_value.as_table(std::nothrow);
		std::int64_t format = 0;
		Error error = IntegerField(root, "format", &format);
		if (!error.ok()) return error;
		if (format != 2 && format != 3 && format != 4 && format != 5 && format != 6) return Invalid("unsupported core manifest format");
		error = format == 3 ? CheckKeys(root,
			{"format", "core", "target", "payload", "abi", "interfaces", "build", "rom"}, {"source"}) :
			format == 4 ? CheckKeys(root,
			{"format", "core", "target", "payload", "abi", "interfaces", "build", "roms", "rom_map"}, {"source"}) :
			format == 5 ? CheckKeys(root,
			{"format", "core", "target", "payload", "abi", "interfaces", "build", "static_expansion"}, {"source"}) :
			format == 6 ? CheckKeys(root,
			{"format", "core", "target", "payload", "abi", "interfaces", "build"}, {"source", "media", "firmware", "cpu"}) :
			CheckKeys(root, {"format", "core", "target", "payload", "abi", "interfaces", "build"}, {"source"});
		if (!error.ok()) return error;
		CoreDescriptor candidate;
		candidate.format = static_cast<std::uint16_t>(format);
		if (format == 3) {
			const toml::table* rom = nullptr;
			error = TableField(root, "rom", &rom);
			if (error.ok()) error = CheckKeys(*rom, {"id", "role", "source_size", "file", "size", "sha256"});
			std::int64_t source_size = 0, size = 0;
			if (error.ok()) error = StringField(*rom, "id", &candidate.rom.id);
			if (error.ok()) error = StringField(*rom, "role", &candidate.rom.role);
			if (error.ok()) error = IntegerField(*rom, "source_size", &source_size);
			if (error.ok()) error = StringField(*rom, "file", &candidate.rom.file);
			if (error.ok()) error = IntegerField(*rom, "size", &size);
			if (error.ok()) error = StringField(*rom, "sha256", &candidate.rom.sha256);
			if (!error.ok()) return error;
			if (!ValidIdentifier(candidate.rom.id) ||
				(candidate.rom.role != "firmware" && candidate.rom.role != "cartridge") ||
				source_size < 1024 || source_size > generated::FesFirmwareUploadMaxBytes ||
				source_size % 1024 != 0 ||
				candidate.rom.file != "rom-map.json" || size < 1 ||
				size > static_cast<std::int64_t>(kMaximumPayloadSize) ||
				!ValidHex(candidate.rom.sha256, 64, true)) return Invalid("invalid ROM map metadata");
			candidate.rom.source_size = static_cast<std::uint64_t>(source_size);
			candidate.rom.size = static_cast<std::uint64_t>(size);
		}
		if (format == 4) {
			const toml::value* roms = Field(root, "roms");
			if (roms == nullptr || !roms->is_array() || roms->as_array(std::nothrow).size() != 2)
				return Invalid("format 4 requires two ROM source tables");
			std::int64_t total = 0;
			for (const toml::value& entry : roms->as_array(std::nothrow)) {
				if (!entry.is_table()) return Invalid("ROM source must be a table");
				const toml::table& table = entry.as_table(std::nothrow);
				error = CheckKeys(table, {"id", "role", "source_size", "source_offset"});
				std::int64_t size = 0, offset = 0;
				CoreRomRequirement source;
				if (error.ok()) error = StringField(table, "id", &source.id);
				if (error.ok()) error = StringField(table, "role", &source.role);
				if (error.ok()) error = IntegerField(table, "source_size", &size);
				if (error.ok()) error = IntegerField(table, "source_offset", &offset);
				if (!error.ok()) return error;
				const bool first = candidate.roms.empty();
				if (!ValidIdentifier(source.id) ||
					source.role != (first ? "firmware" : "cartridge") ||
					(!first && source.id == candidate.roms.front().id) ||
					size < 1024 || size > 262144 || size % 1024 != 0 || offset != total)
					return Invalid("invalid ordered ROM source metadata");
				source.source_size = static_cast<std::uint64_t>(size);
				source.source_offset = static_cast<std::uint64_t>(offset);
				candidate.roms.push_back(std::move(source));
				total += size;
			}
			if (total > 262144) return Invalid("combined ROM source exceeds 256 KiB");
			const toml::table* rom_map = nullptr;
			error = TableField(root, "rom_map", &rom_map);
			if (error.ok()) error = CheckKeys(*rom_map, {"file", "size", "sha256"});
			std::int64_t size = 0;
			if (error.ok()) error = StringField(*rom_map, "file", &candidate.rom_map.file);
			if (error.ok()) error = IntegerField(*rom_map, "size", &size);
			if (error.ok()) error = StringField(*rom_map, "sha256", &candidate.rom_map.sha256);
			if (!error.ok()) return error;
			if (candidate.rom_map.file != "rom-map.json" || size < 1 ||
				size > static_cast<std::int64_t>(kMaximumPayloadSize) ||
				!ValidHex(candidate.rom_map.sha256, 64, true))
				return Invalid("invalid format-4 ROM map metadata");
			candidate.rom_map.size = static_cast<std::uint64_t>(size);
		}
		if (format == 5) {
			const toml::table* table = nullptr;
			auto& selected = candidate.static_expansion;
			error = TableField(root, "static_expansion", &table);
			if (error.ok()) error = CheckKeys(*table, {"file", "size", "sha256", "control_build_id", "hardware_id", "root_qdb_sha256", "interface_sha256", "clock_reset_sha256", "pof0_hash"});
			std::int64_t size = 0, hardware_id = 0;
			if (error.ok()) error = StringField(*table, "file", &selected.file);
			if (error.ok()) error = IntegerField(*table, "size", &size);
			if (error.ok()) error = IntegerField(*table, "hardware_id", &hardware_id);
			if (error.ok()) error = StringField(*table, "sha256", &selected.sha256);
			if (error.ok()) error = StringField(*table, "control_build_id", &selected.control_build_id);
			if (error.ok()) error = StringField(*table, "root_qdb_sha256", &selected.root_qdb_sha256);
			if (error.ok()) error = StringField(*table, "interface_sha256", &selected.interface_sha256);
			if (error.ok()) error = StringField(*table, "clock_reset_sha256", &selected.clock_reset_sha256);
			if (error.ok()) error = StringField(*table, "pof0_hash", &selected.pof0_hash);
			if (!error.ok()) return error;
			if (selected.file != "persona.rbf" || size < 1 || size > static_cast<std::int64_t>(kMaximumPayloadSize) || hardware_id != 0xc001a001LL ||
				!ValidHex(selected.control_build_id, 32, true) || selected.control_build_id == std::string(32, '0'))
				return Invalid("invalid default static persona metadata");
			for (const auto* digest : {&selected.sha256, &selected.root_qdb_sha256, &selected.interface_sha256, &selected.clock_reset_sha256, &selected.pof0_hash})
				if (!ValidHex(*digest, 64, true) || *digest == std::string(64, '0')) return Invalid("invalid static base/persona binding");
			selected.size = static_cast<std::uint64_t>(size);
			selected.hardware_id = static_cast<std::uint32_t>(hardware_id);
		}
		const toml::table *core = nullptr, *target = nullptr, *payload = nullptr;
		const toml::table *abi = nullptr, *build = nullptr;
		if ((error = TableField(root, "core", &core)).ok()) error =
			CheckKeys(*core, {"id", "name", "description", "version"}, {"system"});
		if (error.ok()) error = StringField(*core, "id", &candidate.core.id);
		if (error.ok()) error = StringField(*core, "name", &candidate.core.name);
		if (error.ok()) error = StringField(*core, "description", &candidate.core.description);
		if (error.ok()) error = StringField(*core, "version", &candidate.core.version);
		const bool core_system_present = error.ok() && Field(*core, "system") != nullptr;
		if (error.ok() && core_system_present)
			error = StringField(*core, "system", &candidate.core.system);
		if (!error.ok()) return error;
		if (!ValidIdentifier(candidate.core.id) ||
			!ValidUtf8Text(candidate.core.name, 128, false) ||
			!ValidUtf8Text(candidate.core.description, 2048, true) ||
			!ValidSemver(candidate.core.version) ||
			(core_system_present && !ValidIdentifier(candidate.core.system)))
			return Invalid("invalid core metadata");

		if ((error = TableField(root, "target", &target)).ok()) error =
			CheckKeys(*target, {"platform", "device", "programming_profile"});
		if (error.ok()) error = StringField(*target, "platform", &candidate.target.platform);
		if (error.ok()) error = StringField(*target, "device", &candidate.target.device);
		if (error.ok()) error = StringField(*target, "programming_profile",
			&candidate.target.programming_profile);
		if (!error.ok()) return error;
		if (!ValidIdentifier(candidate.target.platform) ||
			!ValidUtf8Text(candidate.target.device, kMaximumManifestSize, false) ||
			!ValidIdentifier(candidate.target.programming_profile))
			return Invalid("invalid target metadata");

		if ((error = TableField(root, "payload", &payload)).ok()) error =
			CheckKeys(*payload, {"file", "size", "sha256"});
		std::int64_t payload_size = 0;
		if (error.ok()) error = StringField(*payload, "file", &candidate.payload.file);
		if (error.ok()) error = IntegerField(*payload, "size", &payload_size);
		if (error.ok()) error = StringField(*payload, "sha256", &candidate.payload.sha256);
		if (!error.ok()) return error;
		if (candidate.payload.file != "core.rbf" || payload_size < 1 ||
			payload_size > static_cast<std::int64_t>(kMaximumPayloadSize) ||
			!ValidHex(candidate.payload.sha256, 64, true))
			return Invalid("invalid payload metadata");
		candidate.payload.size = static_cast<std::uint64_t>(payload_size);

		if ((error = TableField(root, "abi", &abi)).ok())
			error = ContractFields(*abi, &candidate.abi);
		if (!error.ok()) return error;

		const toml::value* interfaces = Field(root, "interfaces");
		if (interfaces == nullptr || !interfaces->is_array())
			return Invalid("manifest interfaces must be an array");
		std::set<std::string> interface_ids;
		for (const toml::value& value : interfaces->as_array(std::nothrow)) {
			if (!value.is_table()) return Invalid("manifest interface must be a table");
			const toml::table& table = value.as_table(std::nothrow);
			error = CheckKeys(table, {"id", "major", "minor", "required"});
			std::int64_t major = 0, minor = 0;
			CoreInterface interface;
			if (error.ok()) error = StringField(table, "id", &interface.id);
			if (error.ok()) error = IntegerField(table, "major", &major);
			if (error.ok()) error = IntegerField(table, "minor", &minor);
			const toml::value* required = Field(table, "required");
			if (error.ok() && (required == nullptr || !required->is_boolean()))
				error = Invalid("manifest interface required must be a Boolean");
			if (!error.ok()) return error;
			if (!ValidIdentifier(interface.id) || major < 1 || major > 65535 ||
				minor < 0 || minor > 65535 || !interface_ids.insert(interface.id).second)
				return Invalid("invalid or duplicate interface contract");
			interface.major = static_cast<std::uint16_t>(major);
			interface.minor = static_cast<std::uint16_t>(minor);
			interface.required = required->as_boolean(std::nothrow);
			candidate.interfaces.push_back(std::move(interface));
		}
		// A ROM map names at most 256 blocks of 1 KiB; only an uploaded ROM may be larger.
		if (format == 3 && candidate.rom.source_size > 262144 &&
			(candidate.target.platform != generated::kDe25NanoProgrammingPlatform ||
			 std::none_of(candidate.interfaces.begin(), candidate.interfaces.end(),
				[](const auto& interface) { return interface.id == kFirmwareUploadInterfaceID &&
					interface.major == 1 && interface.minor == 0 && interface.required; })))
			return Invalid("a ROM over 256 KiB requires fes.fabric.firmware-upload 1.0");

		if ((error = TableField(root, "build", &build)).ok()) error = CheckKeys(*build,
			{"id", "repository", "revision", "recipe_sha256", "toolchain"});
		if (error.ok()) error = StringField(*build, "id", &candidate.build.id);
		if (error.ok()) error = StringField(*build, "repository", &candidate.build.repository);
		if (error.ok()) error = StringField(*build, "revision", &candidate.build.revision);
		if (error.ok()) error = StringField(*build, "recipe_sha256", &candidate.build.recipe_sha256);
		if (error.ok()) error = StringField(*build, "toolchain", &candidate.build.toolchain);
		if (!error.ok()) return error;
		if (!ValidHex(candidate.build.id, 32, true) ||
			!ValidRepository(candidate.build.repository) ||
			!ValidHex(candidate.build.revision, 40, false) ||
			!ValidHex(candidate.build.recipe_sha256, 64, true) ||
			!ValidUtf8Text(candidate.build.toolchain, 1024, false))
			return Invalid("invalid build provenance");
		if (Field(root, "source") != nullptr) {
			error = ParseSource(root, &candidate.source);
			if (!error.ok()) return error;
			candidate.has_source = true;
		}
		if (format == 6 && Field(root, "media") != nullptr) {
			error = ParseMedia(root, &candidate.media);
			if (!error.ok()) return error;
			candidate.has_media = true;
		}
		if (format == 6 && Field(root, "firmware") != nullptr) {
			error = ParseFirmware(root, &candidate.firmware);
			if (!error.ok()) return error;
			candidate.has_firmware = true;
		}
		if (format == 6 && Field(root, "cpu") != nullptr) {
			error = ParseCpu(root, candidate.target, candidate.interfaces, &candidate.cpu);
			if (!error.ok()) return error;
			candidate.has_cpu = true;
		}
		if (format == 5 && (candidate.target.platform != "de25_nano" || candidate.target.device != "A5EB013BB23BE4SCS" ||
			candidate.target.programming_profile != "de25-linux-static-computer-v1"))
			return Invalid("format 5 requires the explicit DE25 static computer target");
		*descriptor = std::move(candidate);
		return {};
	} catch (const std::exception&) {
		return Invalid("manifest parse failed");
	} catch (...) {
		return Invalid("manifest parse failed");
	}
}

Error CompatibilityError(ErrorCode code, const char* message,
	const std::string& expected = {}, const std::string& observed = {})
{
	return {code, std::string("incompatible core package: ") + message,
		"compatibility", expected, observed};
}

// Session display is the shared premultiplied plane, so a package declares
// both. A runtime without the plane, or a package from before it, is refused
// here instead of after programming.
static_assert(generated::FesDisplayPlaneMajor == 1 && generated::FesDisplayPlaneMinor == 0,
	"admission accepts fes.fabric.video.display-plane 1.0");
Error CheckDisplayPlanePairing(bool display, bool plane)
{
	if (display == plane) return {};
	return CompatibilityError(ErrorCode::unsupported_interface, display ?
		"session display requires the shared display plane" :
		"display plane requires session display");
}

} // namespace

Error OpenVerifiedCorePackage(int raw_directory, const std::string& directory,
	const std::string& expected_id, OpenedCorePackage* result)
{
	if (result == nullptr) return Invalid("missing core package output");
	if (!expected_id.empty() && !ValidHex(expected_id, 64, true))
		return Invalid("invalid expected package identity");
	DirectoryDescriptor directory_descriptor(raw_directory);
	Error error;

	PosixArtifactOpener opener;
	Artifact manifest;
	Artifact payload;
	Artifact rom_map;
	Artifact persona;
	Artifact appcore_elf;
	error = opener.OpenRelative(directory_descriptor.get(), directory,
		"manifest.toml", kMaximumManifestSize, &manifest);
	if (!error.ok()) return Invalid("invalid package manifest file");
	error = opener.OpenRelative(directory_descriptor.get(), directory,
		"core.rbf", kMaximumPayloadSize, &payload);
	if (!error.ok()) return Invalid("invalid package payload file");
	std::string manifest_bytes;
	error = ReadArtifact(manifest, &manifest_bytes);
	if (!error.ok()) return error;
	CoreDescriptor descriptor;
	error = ParseManifest(manifest_bytes, &descriptor);
	if (!error.ok()) return error;
	error = CheckDirectoryEntries(directory_descriptor.get(), descriptor);
	if (!error.ok()) return error;
	if (descriptor.format == 3 || descriptor.format == 4) {
		error = opener.OpenRelative(directory_descriptor.get(), directory,
			"rom-map.json", kMaximumPayloadSize, &rom_map);
		if (!error.ok()) return Invalid("invalid ROM map file");
		Sha256 map_hash;
		const std::uint64_t expected_size = descriptor.format == 3 ? descriptor.rom.size : descriptor.rom_map.size;
		const std::string& expected_hash = descriptor.format == 3 ? descriptor.rom.sha256 : descriptor.rom_map.sha256;
		if (rom_map.size() != expected_size || !HashArtifact(rom_map, &map_hash).ok() ||
			Sha256Hex(map_hash.Final()) != expected_hash)
			return Invalid("ROM map size or digest does not match manifest");
	}
	if (descriptor.format == 5) {
		error = opener.OpenRelative(directory_descriptor.get(), directory, "persona.rbf", kMaximumPayloadSize, &persona);
		if (!error.ok()) return Invalid("invalid default persona file");
		Sha256 persona_hash;
		if (persona.size() != descriptor.static_expansion.size || !HashArtifact(persona, &persona_hash).ok() ||
			Sha256Hex(persona_hash.Final()) != descriptor.static_expansion.sha256)
			return Invalid("default persona size or digest does not match manifest");
	}
	if (descriptor.format == 6 && descriptor.has_cpu && descriptor.cpu.has_binary) {
		error = opener.OpenRelative(directory_descriptor.get(), directory, "appcore.elf", kAppCoreMaxELFBytes, &appcore_elf);
		if (!error.ok()) return Invalid("invalid appcore.elf file");
		std::string elf_bytes;
		error = ReadArtifact(appcore_elf, &elf_bytes);
		if (!error.ok()) return error;
		Sha256 elf_hash;
		elf_hash.Update(elf_bytes.data(), elf_bytes.size());
		if (elf_bytes.size() != descriptor.cpu.binary.size ||
			Sha256Hex(elf_hash.Final()) != descriptor.cpu.binary.sha256)
			return Invalid("appcore.elf size or digest does not match manifest");
		ParsedAppCoreELF parsed;
		error = ValidateAppCoreELF(reinterpret_cast<const std::uint8_t*>(elf_bytes.data()), elf_bytes.size(), &parsed);
		if (!error.ok()) return error;
		error = ValidateAppCoreExportsForDescriptor(descriptor, parsed);
		if (!error.ok()) return error;
	}
	if (descriptor.payload.size != payload.size())
		return Invalid("payload size does not match manifest");
	Sha256 payload_hash;
	error = HashArtifact(payload, &payload_hash);
	if (!error.ok()) return error;
	const std::string payload_digest = Sha256Hex(payload_hash.Final());
	if (payload_digest != descriptor.payload.sha256)
		return Invalid("payload digest does not match manifest");

	Sha256 package_hash;
	const std::string domain = descriptor.format == 6 ? "FES-CORE-PACKAGE-6\n" :
		descriptor.format == 5 ? "FES-CORE-PACKAGE-5\n" :
		descriptor.format == 4 ? "FES-CORE-PACKAGE-4\n" :
		descriptor.format == 3 ? "FES-CORE-PACKAGE-3\n" : "FES-CORE-PACKAGE-2\n";
	package_hash.Update(domain.data(), domain.size());
	HashLittleEndian64(&package_hash, manifest_bytes.size());
	package_hash.Update(manifest_bytes.data(), manifest_bytes.size());
	HashLittleEndian64(&package_hash, payload.size());
	error = HashArtifact(payload, &package_hash);
	if (!error.ok()) return error;
	if (descriptor.format == 3 || descriptor.format == 4) {
		HashLittleEndian64(&package_hash, rom_map.size());
		error = HashArtifact(rom_map, &package_hash);
		if (!error.ok()) return error;
	}
	if (descriptor.format == 5) {
		HashLittleEndian64(&package_hash, persona.size());
		error = HashArtifact(persona, &package_hash);
		if (!error.ok()) return error;
	}
	if (descriptor.format == 6 && descriptor.has_cpu && descriptor.cpu.has_binary) {
		HashLittleEndian64(&package_hash, appcore_elf.size());
		error = HashArtifact(appcore_elf, &package_hash);
		if (!error.ok()) return error;
	}
	const std::string package_id = Sha256Hex(package_hash.Final());
	if (!expected_id.empty() && package_id != expected_id)
		return Invalid("package identity does not match expected identity");
	error = CheckDirectoryEntries(directory_descriptor.get(), descriptor);
	if (!error.ok()) return error;

	OpenedCorePackage opened;
	opened.descriptor = std::move(descriptor);
	opened.manifest_bytes = std::move(manifest_bytes);
	opened.payload = std::move(payload);
	opened.rom_map = std::move(rom_map);
	opened.persona = std::move(persona);
	opened.appcore_elf = std::move(appcore_elf);
	opened.package_id = package_id;
	error = RecheckCorePackage(opened);
	if (!error.ok()) return Invalid("package changed during admission");
	*result = std::move(opened);
	return {};
}

Error OpenCorePackage(const std::string& directory,
	const std::string& expected_id, OpenedCorePackage* result)
{
	if (result == nullptr) return Invalid("missing core package output");
	if (directory.empty() || directory.find('\0') != std::string::npos)
		return Invalid("invalid core package directory");
	const int raw_directory = open(directory.c_str(),
		O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC);
	if (raw_directory < 0) return Invalid("cannot open core package directory");
	return OpenVerifiedCorePackage(raw_directory, directory, expected_id, result);
}

Error OpenCorePackage(const std::vector<std::string>& trusted_roots,
	const std::string& directory, const std::string& expected_id,
	OpenedCorePackage* result)
{
	auto denied = [] {
		return Error{ErrorCode::invalid_package,
			"core package path is outside trusted roots", "admission"};
	};
	if (result == nullptr)
		return {ErrorCode::invalid_request, "missing core package output", "request"};
	if (directory.empty() || directory[0] != '/' ||
		directory.find('\0') != std::string::npos) return denied();
	for (std::string root : trusted_roots) {
		if (root.empty() || root[0] != '/' || root.find('\0') != std::string::npos)
			continue;
		while (root.size() > 1 && root.back() == '/') root.pop_back();
		std::string relative;
		if (root == "/") relative = directory.substr(1);
		else if (directory.size() > root.size() &&
			directory.compare(0, root.size(), root) == 0 &&
			directory[root.size()] == '/')
			relative = directory.substr(root.size() + 1);
		else continue;
		if (relative.empty() || relative.back() == '/' ||
			relative.find("//") != std::string::npos) continue;
		int current = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_NOFOLLOW |
			O_NONBLOCK | O_CLOEXEC);
		if (current < 0) continue;
		bool valid = true;
		std::size_t begin = 0;
		while (begin < relative.size()) {
			const std::size_t slash = relative.find('/', begin);
			const std::string component = relative.substr(begin, slash - begin);
			if (component.empty() || component == "." || component == "..") {
				valid = false;
				break;
			}
			const int next = openat(current, component.c_str(),
				O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC);
			close(current);
			current = next;
			if (current < 0) {
				valid = false;
				break;
			}
			if (slash == std::string::npos) break;
			begin = slash + 1;
		}
		if (!valid) {
			if (current >= 0) close(current);
			continue;
		}
		Error error = OpenVerifiedCorePackage(current, directory,
			expected_id, result);
		if (!error.ok() && error.phase.empty()) error.phase = "admission";
		if (!error.ok() && error.code == ErrorCode::invalid_request)
			error.code = ErrorCode::invalid_package;
		return error;
	}
	return denied();
}

Error RecheckCorePackage(const OpenedCorePackage& package)
{
	auto changed = [] {
		return Error{ErrorCode::invalid_package,
			"core package bytes changed after admission", "admission"};
	};
	struct stat metadata = {};
	if (fstat(package.payload.fd(), &metadata) != 0 ||
		!S_ISREG(metadata.st_mode) || metadata.st_size < 0 ||
		static_cast<std::uint64_t>(metadata.st_size) != package.payload.size())
		return changed();
	Sha256 payload_hash;
	if (!HashArtifact(package.payload, &payload_hash).ok() ||
		Sha256Hex(payload_hash.Final()) != package.descriptor.payload.sha256)
		return changed();
	Sha256 package_hash;
	const std::string domain = package.descriptor.format == 6 ? "FES-CORE-PACKAGE-6\n" :
		package.descriptor.format == 5 ? "FES-CORE-PACKAGE-5\n" :
		package.descriptor.format == 4 ? "FES-CORE-PACKAGE-4\n" :
		package.descriptor.format == 3 ? "FES-CORE-PACKAGE-3\n" : "FES-CORE-PACKAGE-2\n";
	package_hash.Update(domain.data(), domain.size());
	HashLittleEndian64(&package_hash, package.manifest_bytes.size());
	package_hash.Update(package.manifest_bytes.data(), package.manifest_bytes.size());
	HashLittleEndian64(&package_hash, package.payload.size());
	if (!HashArtifact(package.payload, &package_hash).ok()) return changed();
	if (package.descriptor.format == 3 || package.descriptor.format == 4) {
		if (fstat(package.rom_map.fd(), &metadata) != 0 || !S_ISREG(metadata.st_mode) ||
			metadata.st_size < 0 || static_cast<std::uint64_t>(metadata.st_size) != package.rom_map.size() ||
			package.rom_map.size() != (package.descriptor.format == 3 ?
				package.descriptor.rom.size : package.descriptor.rom_map.size)) return changed();
		Sha256 map_hash;
		if (!HashArtifact(package.rom_map, &map_hash).ok() ||
			Sha256Hex(map_hash.Final()) != (package.descriptor.format == 3 ?
				package.descriptor.rom.sha256 : package.descriptor.rom_map.sha256)) return changed();
		HashLittleEndian64(&package_hash, package.rom_map.size());
		if (!HashArtifact(package.rom_map, &package_hash).ok()) return changed();
	}
	if (package.descriptor.format == 5) {
		if (fstat(package.persona.fd(), &metadata) != 0 || !S_ISREG(metadata.st_mode) || metadata.st_size < 1 ||
			static_cast<std::uint64_t>(metadata.st_size) != package.persona.size() || package.persona.size() != package.descriptor.static_expansion.size)
			return changed();
		Sha256 persona_hash;
		if (!HashArtifact(package.persona, &persona_hash).ok() || Sha256Hex(persona_hash.Final()) != package.descriptor.static_expansion.sha256) return changed();
		HashLittleEndian64(&package_hash, package.persona.size());
		if (!HashArtifact(package.persona, &package_hash).ok()) return changed();
	}
	if (package.descriptor.format == 6 && package.descriptor.has_cpu && package.descriptor.cpu.has_binary) {
		if (fstat(package.appcore_elf.fd(), &metadata) != 0 || !S_ISREG(metadata.st_mode) || metadata.st_size < 1 ||
			static_cast<std::uint64_t>(metadata.st_size) != package.appcore_elf.size() ||
			package.appcore_elf.size() != package.descriptor.cpu.binary.size)
			return changed();
		Sha256 elf_hash;
		if (!HashArtifact(package.appcore_elf, &elf_hash).ok() ||
			Sha256Hex(elf_hash.Final()) != package.descriptor.cpu.binary.sha256)
			return changed();
		HashLittleEndian64(&package_hash, package.appcore_elf.size());
		if (!HashArtifact(package.appcore_elf, &package_hash).ok()) return changed();
	}
	if (Sha256Hex(package_hash.Final()) != package.package_id)
		return changed();
	return {};
}

Error CheckFirmwareUploadMap(const OpenedCorePackage& package)
{
	const auto differs = [] {
		return Error{ErrorCode::invalid_package,
			"firmware-upload map differs from the sealed package", "admission"};
	};
	const CoreDescriptor& descriptor = package.descriptor;
	if (descriptor.format != 3 || package.rom_map.size() < 1 || package.rom_map.size() > 1024)
		return differs();
	std::string bytes;
	daemon::json::Value map;
	if (!ReadArtifact(package.rom_map, &bytes).ok() ||
		!daemon::json::Parse(bytes, &map, nullptr) ||
		map.type != daemon::json::Type::object || map.object.size() != 5) return differs();
	// The reader rejects a repeated key, so five members that each match one
	// of the five names are exactly those names.
	for (const auto& member : map.object) {
		const daemon::json::Value& value = member.second;
		const bool text = value.type == daemon::json::Type::string;
		const bool integer = value.type == daemon::json::Type::integer;
		if (member.first == "format" ? !integer || value.integer_value != 1 :
			member.first == "device" ? !text || value.string_value != descriptor.target.device :
			member.first == "encoding" ? !text || value.string_value != kFirmwareUploadMapEncoding :
			member.first == "base_sha256" ? !text || value.string_value != descriptor.payload.sha256 :
			member.first == "source_size" ? !integer || value.integer_value < 0 ||
				static_cast<std::uint64_t>(value.integer_value) != descriptor.rom.source_size :
			true) return differs();
	}
	return {};
}

Error HashOpenedArtifact(const Artifact& artifact, std::string* digest)
{
	struct stat info {};
	if (fstat(artifact.fd(), &info) != 0 || !S_ISREG(info.st_mode) || info.st_size < 0 ||
		static_cast<std::uint64_t>(info.st_size) != artifact.size())
		return {ErrorCode::invalid_request, "programmed bitstream size changed", "admission"};
	Sha256 hash;
	const Error error = HashArtifact(artifact, &hash);
	if (!error.ok()) return error;
	*digest = Sha256Hex(hash.Final());
	return {};
}

Error CheckCoreCompatibility(const CoreDescriptor& descriptor, NativePlatform platform)
{
	using namespace generated;
	if (platform != NativePlatform::de10_nano && platform != NativePlatform::de25_nano)
		return CompatibilityError(ErrorCode::unsupported_target, "unknown selected runtime platform");
	const bool de25 = platform == NativePlatform::de25_nano;
	const char* expected_platform = de25 ? kDe25NanoProgrammingPlatform : kDe10NanoProgrammingPlatform;
	const char* expected_device = de25 ? kDe25NanoProgrammingDevice : kDe10NanoProgrammingDevice;
	if (descriptor.target.platform != expected_platform)
		return CompatibilityError(ErrorCode::unsupported_target,
			"unsupported target platform", expected_platform, descriptor.target.platform);
	if (descriptor.target.device != expected_device)
		return CompatibilityError(ErrorCode::unsupported_target,
			"unsupported target device", expected_device, descriptor.target.device);
	if (descriptor.target.programming_profile == "de25-linux-static-computer-v1" && !De25StaticEnabled())
		return CompatibilityError(ErrorCode::unsupported_programming_profile, "static startup is disabled in this build");

	auto check_pair = [&](const auto& rows) -> Error {
		bool activatable = false, paired = false;
		for (const auto& row : rows) {
			if (descriptor.target.programming_profile != row.profile || row.diagnostic_only) continue;
			activatable = true;
			if (row.abi && descriptor.abi.id == row.abi && descriptor.abi.major == row.major)
				paired = true;
		}
		if (!activatable) return CompatibilityError(ErrorCode::unsupported_programming_profile,
			"unsupported programming profile", "registered profile", descriptor.target.programming_profile);
		return paired ? Error{} : CompatibilityError(ErrorCode::unsupported_abi,
			"unsupported profile and ABI pairing");
	};
	Error pairing = de25 ? check_pair(kDe25NanoProgrammingProfilePairs) :
		check_pair(kDe10NanoProgrammingProfilePairs);
	if (!pairing.ok()) return pairing;
	if (de25) {
  if (descriptor.target.programming_profile == "de25-linux-dreamcast-v1")
   return CheckDe25DreamcastContract(descriptor);
  if (descriptor.target.programming_profile == "de25-mister-shell-v1")
   return CheckDe25MisterShellContract(descriptor);
  if (descriptor.target.programming_profile == "de25-core-v2")
   return CheckDe25CoreV2Contract(descriptor);
  if(descriptor.target.programming_profile=="de25-linux-computer-v1" ||
     descriptor.target.programming_profile=="de25-linux-static-computer-v1")
   return CheckDe25StandardComputerContract(descriptor);
  return descriptor.abi.id == FesApplicationABIID ?
   CheckDe25MenuContract(descriptor) : CheckDe25ComputerContract(descriptor);
 }
	struct MisterRelease {
		const char* profile;
		const char* core;
		const char* sha256;
		std::uint32_t bytes;
		bool stream_required;
	};
	const MisterRelease releases[] = {
		{"mister-gba-v1", "mister.gba", "401d070cc9c0076998fbc66acd5cb7b0c1178ded573bc44b4c35b76a00181820", 4283264, true},
		{"mister-megacd-v1", "mister.megacd", "520967fd70297bc05a440e82ef2fbe5e079ba4be7a69aae109e9e72e0029d15c", 4185148, true},
		{"mister-pce-v1", "mister.pce", "06e07d5a73737d2b7a37c8b9a9fb95f6fe25acfde2a2a0e03b9936df66067988", 4226552, true},
		{"mister-nes-v1", "mister.nes", "a4c023defa4f7856585e5dba429a3b61aee3e01eb3de2c731bb0036c12f11701", 3282472, true},
		{"mister-snes-v1", "mister.snes", "0c13347c0939f597ead5f1f835532d4508b10613e82e7316e902eabe712a9c83", 4446024, true},
		{"mister-megadrive-v1", "mister.megadrive", "0cd43ea2c96e726999f04924713ca090ae73829f3ab08109c6b552cebeba0839", 4296864, false},
		{"mister-sms-v1", "mister.sms", "8dc408b050a709ecb951503f203b5c2e165c04e565895fdc7b62d07471981f6d", 4073288, true},
		{"mister-gameboy-v1", "mister.gameboy", "b282728c2bb6f21c49fb39e3cc1c78966a8c1b06fc5ca0ec343eb10e7a4f5bbe", 3782524, true},
	};
	for (const auto& release : releases) {
		if (descriptor.target.programming_profile != release.profile) continue;
		if (descriptor.format != 2 || descriptor.core.id != release.core ||
			descriptor.payload.sha256 != release.sha256 || descriptor.payload.size != release.bytes ||
			descriptor.abi.minor != 0)
			return CompatibilityError(ErrorCode::unsupported_abi, "unsupported MiSTer cartridge release");
		const std::set<std::string> expected = {"fes.audio.pcm-s16-stereo-48k", "fes.gamepad",
			"fes.media.blob", "fes.video.fixed-720p60"};
		std::set<std::string> observed;
		for (const auto& item : descriptor.interfaces) {
			if (!item.required || item.major != 1 || item.minor != 0 || !observed.insert(item.id).second)
				return CompatibilityError(ErrorCode::unsupported_interface, "invalid MiSTer cartridge interface");
		}
		// The original package declares only the legacy blob endpoint.
		const bool streams = observed.erase("fes.media.blob-stream") != 0;
		if (observed != expected || (release.stream_required && !streams))
			return CompatibilityError(ErrorCode::unsupported_interface, "incomplete MiSTer cartridge contract");
		return {};
	}
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == "fes.fabric.video.native-pixels")
			return CompatibilityError(ErrorCode::unsupported_interface, "native video fabric socket is not supported");
	// Linked cartridges arrive in CRAM and have no later media commit. These
	// mailbox contracts keep Start reset-held, so accepting them would publish
	// a running session whose core never executes. Firmware ROMs may still use
	// a separate cartridge/tape/disk delivery and retain their normal lifecycle.
	if ((descriptor.format == 3 && descriptor.rom.role == "cartridge") ||
		descriptor.format == 4) {
		for (const auto& interface : descriptor.interfaces) {
			if (interface.major == 1 && interface.minor == 0 &&
				(interface.id == FesApplicationInterfaceMediaBlobStreamID ||
				 (descriptor.abi.id == FesApplicationABIID &&
				  descriptor.abi.major == 1 && interface.id == FesApplicationInterfaceMediaBlobID)))
				return CompatibilityError(ErrorCode::unsupported_interface,
					"linked cartridge cannot declare a reset-held media mailbox");
		}
	}
	if (descriptor.abi.id == FesApplicationABIID &&
		descriptor.abi.major == FesApplicationABIMajor) {
		if (descriptor.abi.minor > FesApplicationABIMinor || !descriptor.core.system.empty())
			return CompatibilityError(ErrorCode::unsupported_abi,
				"unsupported FES application ABI or system declaration");
		bool video = false, blob = false, stream = false, menu = false, blitter = false, ddr = false, audio = false;
		bool gamepad = false, ports = false, keypad = false, display = false, plane = false;
		for (const auto& interface : descriptor.interfaces) {
			if (interface.id == kDisplayPlaneInterfaceID) {
				if (!interface.required || interface.major != 1 || interface.minor != 0)
					return CompatibilityError(ErrorCode::unsupported_interface, "display plane must be required at version 1.0");
				plane = true;
				continue;
			}
			if (interface.id == "fes.fabric.video.raster-rgb888")
				return CompatibilityError(ErrorCode::unsupported_interface, "application ABI has no video fabric socket");
			const bool known = interface.id == FesApplicationInterfaceGamepadID ||
				interface.id == FesApplicationInterfaceGamepadPortsID ||
				interface.id == FesApplicationInterfaceKeypadPortsID ||
				interface.id == FesApplicationInterfaceVideoFixed720p60ID ||
				interface.id == FesApplicationInterfaceMediaBlobID ||
				interface.id == FesApplicationInterfaceMediaBlobStreamID ||
				interface.id == FesApplicationInterfaceAudioPcmS16Stereo48kID ||
				interface.id == FesApplicationInterfaceMemoryHpsDdrID ||
				interface.id == FesApplicationInterfaceVideoMenuDisplayID ||
				interface.id == FesApplicationInterfaceVideoMenuBlitterID ||
				interface.id == FesApplicationInterfaceVideoSessionDisplayID;
			// The blitter's minors add ops, so a menu may declare any of them.
			const bool supported = known && interface.major == 1 && (interface.minor == 0 ||
				(interface.id == FesApplicationInterfaceVideoMenuBlitterID &&
				 interface.minor <= FesApplicationInterfaceVideoMenuBlitterMinor));
			if (!supported && interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"required application interface is unsupported");
			if (!supported) continue;
			if (!interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"application operational interfaces must be required when declared");
			if (interface.id == FesApplicationInterfaceVideoFixed720p60ID)
				video = interface.required;
			if (interface.id == FesApplicationInterfaceMemoryHpsDdrID) ddr = true;
			if (interface.id == FesApplicationInterfaceAudioPcmS16Stereo48kID) audio = true;
			if (interface.id == FesApplicationInterfaceVideoMenuDisplayID) menu = true;
			if (interface.id == FesApplicationInterfaceVideoMenuBlitterID) blitter = true;
			if (interface.id == FesApplicationInterfaceVideoSessionDisplayID) display = true;
			if (interface.id == FesApplicationInterfaceMediaBlobID) blob = true;
			if (interface.id == FesApplicationInterfaceMediaBlobStreamID) stream = true;
			if (interface.id == FesApplicationInterfaceGamepadID) gamepad = true;
			if (interface.id == FesApplicationInterfaceGamepadPortsID) ports = true;
			if (interface.id == FesApplicationInterfaceKeypadPortsID) keypad = true;
		}
		if (blitter && !menu)
			return CompatibilityError(ErrorCode::unsupported_interface, "menu blitter requires the menu display");
		// The idle MENU's display and a running machine's session plane are
		// separate contracts; no package is both.
		if (display && (!ddr || menu))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"session display requires HPS DDR and excludes the menu display");
		Error pairing = CheckDisplayPlanePairing(display, plane);
		if (!pairing.ok()) return pairing;
		if (menu && (!ddr || descriptor.interfaces.size() != (3u + (blitter ? 1u : 0u) + (audio ? 1u : 0u))))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"menu display requires exactly fixed video, HPS DDR, menu display and optionally the menu blitter and audio");
		if ((gamepad && ports) || (keypad && !ports))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"controller ports exclude single gamepad and keypad requires ports");
		if (!video || (stream && !blob))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"application requires fixed video and stream requires blob media");
		return {};
	}
	if (descriptor.abi.id == FesCoreABIID &&
		descriptor.abi.major == FesCoreABIMajor) {
		if (descriptor.abi.minor > FesCoreABIMinor || !descriptor.core.system.empty())
			return CompatibilityError(ErrorCode::unsupported_abi,
				"unsupported fes.core ABI minor or system declaration");
		if (descriptor.format != 2 && descriptor.format != 6)
			return CompatibilityError(ErrorCode::unsupported_abi,
				"fes.core 2.0 requires format 2 or format 6");
		bool scanout = false, overlay = false, blitter = false, hps_ddr = false;
		bool audio = false, host_pcm = false, display_plane = false;
		bool rom_load = false, removable = false, block = false;
		for (std::size_t i = 0; i < descriptor.interfaces.size(); ++i)
			for (std::size_t j = 0; j < i; ++j)
				if (descriptor.interfaces[i].id == descriptor.interfaces[j].id)
					return CompatibilityError(ErrorCode::unsupported_interface, "duplicate fes.core 2.0 interface");
		for (const auto& iface : descriptor.interfaces) {
			const bool exact10 = iface.major == 1 && iface.minor == 0;
			if (iface.id == FesCoreInterfaceVideoScanoutID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.video.scanout must be required 1.0");
				scanout = true;
			} else if (iface.id == FesCoreInterfaceVideoOverlayID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.video.overlay must be required 1.0");
				overlay = true;
			} else if (iface.id == FesCoreInterfaceVideoBlitterID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.video.blitter must be required 1.0");
				blitter = true;
			} else if (iface.id == FesCoreInterfaceMemoryHpsDdrID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.memory.hps-ddr must be required 1.0");
				hps_ddr = true;
			} else if (iface.id == FesCoreInterfaceAudioPcmS16Stereo48kID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.audio.pcm-s16-stereo-48k must be required 1.0");
				audio = true;
			} else if (iface.id == FesCoreInterfaceAudioHostPcmID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.audio.host-pcm must be required 1.0");
				host_pcm = true;
			} else if (iface.id == kDisplayPlaneInterfaceID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "display-plane must be required 1.0");
				display_plane = true;
			} else if (iface.id == FesCoreInterfaceInputGamepadID ||
				iface.id == FesCoreInterfaceInputKeypadID ||
				iface.id == FesCoreInterfaceInputKeyboardID ||
				iface.id == FesCoreInterfaceInputPointerID ||
				iface.id == FesCoreInterfacePersistStateID ||
				iface.id == FesCoreInterfaceRtcWallClockID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.core 2.0 operational interface must be required 1.0");
			} else if (iface.id == FesCoreInterfaceStorageRomLoadID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.storage.rom-load must be required 1.0");
				rom_load = true;
			} else if (iface.id == FesCoreInterfaceStorageRemovableID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.storage.removable must be required 1.0");
				removable = true;
			} else if (iface.id == FesCoreInterfaceStorageBlockID) {
				if (!iface.required || !exact10) return CompatibilityError(ErrorCode::unsupported_interface, "fes.storage.block must be required 1.0");
				block = true;
			} else if (iface.required) {
				return CompatibilityError(ErrorCode::unsupported_interface, "required fes.core 2.0 interface is unsupported");
			}
		}
		if (!scanout)
			return CompatibilityError(ErrorCode::unsupported_interface, "fes.core 2.0 requires fes.video.scanout");
		if (overlay && (!hps_ddr || !display_plane))
			return CompatibilityError(ErrorCode::unsupported_interface, "fes.video.overlay requires HPS DDR and display-plane");
		if (blitter && !overlay)
			return CompatibilityError(ErrorCode::unsupported_interface, "fes.video.blitter requires fes.video.overlay");
		if (host_pcm && !audio)
			return CompatibilityError(ErrorCode::unsupported_interface, "fes.audio.host-pcm requires fes.audio.pcm-s16-stereo-48k");
		if (block && !hps_ddr)
			return CompatibilityError(ErrorCode::unsupported_interface, "fes.storage.block requires fes.memory.hps-ddr");
		return CheckCoreV2Slots(descriptor, rom_load, removable, block);
	}
	if (descriptor.abi.id == FesComputerABIID &&
		descriptor.abi.major == FesComputerABIMajor) {
		if (descriptor.abi.minor > FesComputerABIMinor || !descriptor.core.system.empty())
			return CompatibilityError(ErrorCode::unsupported_abi,
				"unsupported FES computer ABI or system declaration");
		// Execution is released right after identity: there is no media gate
		// that could hold a linked cartridge, so only a firmware ROM links.
		if (descriptor.format == 4 ||
			(descriptor.format == 3 && descriptor.rom.role != "firmware"))
			return CompatibilityError(ErrorCode::unsupported_abi,
				"FES computer packages may link only a firmware ROM");
		bool video = false;
		bool ddr = false;
		bool display = false;
		bool plane = false;
		bool zx81_tape = false;
		bool zx81_tape_write = false;
		bool spectrum_tape = false;
		bool spectrum_disk = false;
		bool c64_disk = false, c64_write = false, c64_tape = false;
		bool second_word = false;
		bool ata_disk = false, pc_floppy = false, atapi_cd = false;
		int keyboards = 0;
		int media_units = 0;
		int buses = 0;
		for (const auto& interface : descriptor.interfaces) {
			const bool bus = interface.id == kApple2ExpansionBusID ||
				interface.id == kC64ExpansionBusID ||
				interface.id == kAtariStExpansionBusID ||
				interface.id == kSpectrumExpansionBusID;
			const bool media = interface.id == FesComputerInterfaceMediaApple2FloppyID ||
				interface.id == FesComputerInterfaceMediaAtaDiskID ||
				interface.id == FesComputerInterfaceMediaC64DiskID ||
				interface.id == FesComputerInterfaceMediaAtariStFloppyID ||
				interface.id == FesComputerInterfaceMediaPcxtFloppyID ||
				interface.id == FesComputerInterfaceMediaSpectrumTapeID ||
				interface.id == FesComputerInterfaceMediaZx81TapeID;
			const bool known = interface.id == FesComputerInterfaceVideoFixed720p60ID ||
				interface.id == FesComputerInterfaceKeyboardHidID ||
				interface.id == FesComputerInterfaceKeyboardEventsID ||
				interface.id == FesComputerInterfaceMouseRelativeID ||
				interface.id == FesComputerInterfaceMediaAtariStFloppyWriteID ||
				interface.id == FesComputerInterfaceMediaC64DiskWriteID ||
				interface.id == FesComputerInterfaceMediaC64TapeID ||
				interface.id == FesComputerInterfaceMediaPcxtFloppyWriteID ||
				interface.id == FesComputerInterfaceMediaZx81TapeWriteID ||
				interface.id == FesComputerInterfaceMediaSpectrumDiskID ||
                interface.id == FesComputerInterfaceMediaAtariStFloppyGeometryID ||
				interface.id == FesComputerInterfaceGamepadPortsID ||
				interface.id == FesComputerInterfaceAudioPcmS16Stereo48kID ||
				interface.id == FesComputerInterfaceMemoryHpsDdrID ||
				interface.id == FesComputerInterfaceVideoSessionDisplayID ||
				interface.id == kDisplayPlaneInterfaceID ||
				interface.id == FesComputerInterfacePersistenceWordsID ||
				interface.id == FesComputerInterfacePc386MachineID ||
				interface.id == FesComputerInterfacePcxtMachineID ||
				interface.id == FesComputerInterfaceMachineModelID ||
				interface.id == FesComputerInterfaceRtcWallClockID ||
				interface.id == FesComputerInterfaceMediaPcFloppyID ||
				interface.id == FesComputerInterfaceMediaAtapiCdID ||
				media;
			const bool supported = (known || bus) && ComputerInterfaceCurrent(interface);
			if (!supported && interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"required computer interface is unsupported");
			if (!supported) continue;
			if (bus && interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"computer expansion bus must be optional");
			if (bus) {
				buses++;
				continue;
			}
			if (!interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"computer operational interfaces must be required when declared");
			if (interface.id == FesComputerInterfaceVideoFixed720p60ID) video = true;
			if (interface.id == FesComputerInterfaceMemoryHpsDdrID) ddr = true;
			if (interface.id == FesComputerInterfaceVideoSessionDisplayID) display = true;
			if (interface.id == kDisplayPlaneInterfaceID) plane = true;
			if (media) media_units++;
			if (interface.id == FesComputerInterfaceMediaZx81TapeID) zx81_tape = true;
			if (interface.id == FesComputerInterfaceMediaZx81TapeWriteID) zx81_tape_write = true;
			if (interface.id == FesComputerInterfaceMediaSpectrumTapeID) spectrum_tape = true;
			if (interface.id == FesComputerInterfaceMediaSpectrumDiskID) spectrum_disk = true;
			if (interface.id == FesComputerInterfaceMediaC64DiskID) c64_disk = true;
			if (interface.id == FesComputerInterfaceMediaC64DiskWriteID) c64_write = true;
			if (interface.id == FesComputerInterfaceMediaC64TapeID) c64_tape = true;
			// Capability bits 16..31 are identity word 16, which only 1.1 has.
			if (interface.id == FesComputerInterfaceMediaAtaDiskID ||
				interface.id == FesComputerInterfaceMediaPcxtFloppyID ||
				interface.id == FesComputerInterfaceMediaC64DiskWriteID ||
				interface.id == FesComputerInterfaceMediaC64TapeID ||
				interface.id == FesComputerInterfaceMediaPcxtFloppyWriteID ||
				interface.id == FesComputerInterfacePersistenceWordsID ||
				interface.id == FesComputerInterfacePc386MachineID ||
				interface.id == FesComputerInterfacePcxtMachineID ||
				interface.id == FesComputerInterfaceMachineModelID ||
				interface.id == FesComputerInterfaceRtcWallClockID ||
				interface.id == FesComputerInterfaceKeyboardEventsID ||
				interface.id == FesComputerInterfaceMediaPcFloppyID ||
				interface.id == FesComputerInterfaceMediaAtapiCdID) second_word = true;
			if (interface.id == FesComputerInterfaceKeyboardHidID ||
				interface.id == FesComputerInterfaceKeyboardEventsID) keyboards++;
			if (interface.id == FesComputerInterfaceMediaAtaDiskID) ata_disk = true;
			if (interface.id == FesComputerInterfaceMediaPcFloppyID) pc_floppy = true;
			if (interface.id == FesComputerInterfaceMediaAtapiCdID) atapi_cd = true;
		}
		if (second_word && descriptor.abi.minor < 1)
			return CompatibilityError(ErrorCode::unsupported_abi,
				"computer capability bits 16..31 require ABI 1.1");
		if (keyboards > 1)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"a computer declares one keyboard interface");
		bool writable = false, geometry = false, st_medium = false, pcxt_medium = false, pcxt_writable = false;
		for (const auto& interface : descriptor.interfaces) {
			geometry |= interface.id == FesComputerInterfaceMediaAtariStFloppyGeometryID && interface.required && interface.major == 1 && interface.minor == 0;
			writable |= interface.id == FesComputerInterfaceMediaAtariStFloppyWriteID && interface.required && interface.major == 1 && interface.minor == 0;
			st_medium |= interface.id == FesComputerInterfaceMediaAtariStFloppyID && interface.required && interface.major == 1 && interface.minor == 0;
			pcxt_medium |= interface.id == FesComputerInterfaceMediaPcxtFloppyID && interface.required && interface.major == 1 && interface.minor == 0;
			pcxt_writable |= interface.id == FesComputerInterfaceMediaPcxtFloppyWriteID && interface.required && interface.major == 1 && interface.minor == 0;
		}
		if (display && !ddr)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"session display requires HPS DDR");
		Error pairing = CheckDisplayPlanePairing(display, plane);
		if (!pairing.ok()) return pairing;
		if ((writable || geometry) && !st_medium) return CompatibilityError(ErrorCode::unsupported_interface, "Atari ST media extensions require the base floppy interface");
		if (pcxt_writable && !pcxt_medium) return CompatibilityError(ErrorCode::unsupported_interface, "PC/XT write requires the base floppy interface");
		if ((c64_write || c64_tape) && !c64_disk)
			return CompatibilityError(ErrorCode::unsupported_interface, "C64 media extensions require a D64 unit");
		if (c64_tape && !ddr)
			return CompatibilityError(ErrorCode::unsupported_interface, "C64 tape requires HPS DDR");
		if (zx81_tape_write && !zx81_tape)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"ZX81 tape write requires the base tape interface");
		// The unit-1 disk sits beside a Spectrum cassette and keeps its image
		// in the core's HPS DDR window.
		if (spectrum_disk && (!spectrum_tape || !ddr))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"Spectrum disk requires the Spectrum tape and HPS DDR");
		// The hard disk's image lives in the core's HPS DDR window.
		if (ata_disk && !ddr)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"ATA disk requires HPS DDR");
		// The floppy drives sit on units 1 and 2 beside the hard disk and
		// share its Disk operations; they are not a unit-0 medium.
		if (pc_floppy && (!ata_disk || !ddr))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"PC floppy requires the ATA disk and HPS DDR");
		if (atapi_cd && !ddr)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"ATAPI CD-ROM requires HPS DDR");
		if (media_units > 1 || buses > 1)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"computer declares more than one unit-0 medium or expansion bus");
		if (!video)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"computer requires fixed video");
		VersionedContract layout;
		Error persistence = CorePersistenceLayout(descriptor, &layout);
		if (!persistence.ok()) return persistence;
		return {};
	}
	if (descriptor.abi.id == FesSimpleComputerABIID &&
		descriptor.abi.major == FesSimpleComputerABIMajor) {
		if (descriptor.abi.minor > FesSimpleComputerABIMinor)
			return CompatibilityError(ErrorCode::unsupported_abi,
				"ABI minor is newer than the tested driver");
		if (!descriptor.core.system.empty())
			return CompatibilityError(ErrorCode::unsupported_abi,
				"FES GP packages must omit core.system");
		bool keyboard = false, video = false, media = false, ddr = false, display = false;
		bool plane = false;
		for (const CoreInterface& interface : descriptor.interfaces) {
			if (interface.id == FesSimpleComputerInterfaceKeyboardID) {
				const bool supported =
					interface.major == FesSimpleComputerInterfaceKeyboardMajor &&
					interface.minor <= FesSimpleComputerInterfaceKeyboardMinor;
				if (!supported && interface.required)
					return CompatibilityError(ErrorCode::unsupported_interface,
						"required keyboard interface is unsupported");
				keyboard = supported && interface.required;
			} else if (interface.id == FesSimpleComputerInterfaceVideoFixed720p60ID) {
				const bool supported =
					interface.major == FesSimpleComputerInterfaceVideoFixed720p60Major &&
					interface.minor <= FesSimpleComputerInterfaceVideoFixed720p60Minor;
				if (!supported && interface.required)
					return CompatibilityError(ErrorCode::unsupported_interface,
						"required fixed-video interface is unsupported");
				video = supported && interface.required;
			} else if (interface.id == FesSimpleComputerInterfaceMediaBlobID) {
				const bool supported =
					interface.major == FesSimpleComputerInterfaceMediaBlobMajor &&
					interface.minor <= FesSimpleComputerInterfaceMediaBlobMinor;
				if (!supported && interface.required)
					return CompatibilityError(ErrorCode::unsupported_interface,
						"required media interface is unsupported");
				media = supported && interface.required;
			} else if (interface.id == FesSimpleComputerInterfaceMediaBlobStreamID) {
				if (interface.required &&
					(interface.major != FesSimpleComputerInterfaceMediaBlobStreamMajor ||
					interface.minor != FesSimpleComputerInterfaceMediaBlobStreamMinor))
					return CompatibilityError(ErrorCode::unsupported_interface,
						"required media stream interface is unsupported");
			} else if (interface.id == FesSimpleComputerInterfaceAudioPcmS16Stereo48kID) {
				if (!interface.required ||
					interface.major != FesSimpleComputerInterfaceAudioPcmS16Stereo48kMajor ||
					interface.minor != FesSimpleComputerInterfaceAudioPcmS16Stereo48kMinor)
					return CompatibilityError(ErrorCode::unsupported_interface,
						"simple-computer audio must be required at version 1.0");
			} else if (interface.id == FesSimpleComputerInterfaceMemoryHpsDdrID ||
				interface.id == FesSimpleComputerInterfaceVideoSessionDisplayID ||
				interface.id == kDisplayPlaneInterfaceID) {
				if (!interface.required || interface.major != 1 || interface.minor != 0)
					return CompatibilityError(ErrorCode::unsupported_interface,
						"simple-computer DDR, session display and display plane must be required at version 1.0");
				if (interface.id == FesSimpleComputerInterfaceMemoryHpsDdrID) ddr = true;
				else if (interface.id == kDisplayPlaneInterfaceID) plane = true;
				else display = true;
			} else if (interface.required) {
				return CompatibilityError(ErrorCode::unsupported_interface,
					"required interface is unsupported");
			}
		}
		if (display && !ddr)
			return CompatibilityError(ErrorCode::unsupported_interface,
				"session display requires HPS DDR");
		Error pairing = CheckDisplayPlanePairing(display, plane);
		if (!pairing.ok()) return pairing;
		const bool linked_cartridge = descriptor.format == 3 &&
			descriptor.rom.role == "cartridge";
		if (!keyboard || !video || (!media && !linked_cartridge))
			return CompatibilityError(ErrorCode::unsupported_interface,
				"required FES computer interfaces are missing");
		return {};
	}
	if (descriptor.abi.id != FesGpABIID || descriptor.abi.major != FesGpABIMajor)
		return CompatibilityError(ErrorCode::unsupported_abi,
			"ABI driver is unavailable");
	if (descriptor.abi.minor > FesGpABIMinor)
		return CompatibilityError(ErrorCode::unsupported_abi,
			"ABI minor is newer than the tested driver");
	if (!descriptor.core.system.empty())
		return CompatibilityError(ErrorCode::unsupported_abi,
			"FES GP packages must omit core.system");
	bool gamepad = false, video = false;
	for (const CoreInterface& interface : descriptor.interfaces) {
		if (interface.id == FesGpInterfaceGamepadID) {
			const bool supported = interface.major == FesGpInterfaceGamepadMajor &&
				interface.minor <= FesGpInterfaceGamepadMinor;
			if (!supported && interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"required gamepad interface is unsupported");
			gamepad = supported && interface.required;
		} else if (interface.id == FesGpInterfaceVideoFixed720p60ID) {
			const bool supported = interface.major == FesGpInterfaceVideoFixed720p60Major &&
				interface.minor <= FesGpInterfaceVideoFixed720p60Minor;
			if (!supported && interface.required)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"required fixed-video interface is unsupported");
			video = supported && interface.required;
		} else if (interface.id == FesGpInterfacePersistenceWordsID ||
				   interface.id == FesGpInterfacePongProgressID) {
			if (!interface.required || interface.major != 1 || interface.minor != 0)
				return CompatibilityError(ErrorCode::unsupported_interface,
					"unsupported persistence interface version or requirement");
		} else if (interface.required) {
			return CompatibilityError(ErrorCode::unsupported_interface,
				"required interface is unsupported");
		}
	}
	VersionedContract layout;
	Error persistence = CorePersistenceLayout(descriptor, &layout);
	if (!persistence.ok())
		return persistence;
	if (!gamepad || !video)
		return CompatibilityError(ErrorCode::unsupported_interface,
			"required FES GP interfaces are missing");
	return {};
}

Error CorePersistenceLayout(const CoreDescriptor& descriptor, VersionedContract* output)
{
	if (!output)
		return {ErrorCode::invalid_request, "missing persistence layout output"};
	*output = {};
	// One registered layout per core: Pong's progress on fes.simple-game,
	// or one per-game machine layout on fes.computer.
	const bool computer = descriptor.abi.id == generated::FesComputerABIID;
	bool words = false;
	unsigned layouts = 0;
	for (const auto& interface : descriptor.interfaces) {
		if (interface.id == generated::FesGpInterfacePersistenceWordsID) {
			if (words || !interface.required ||
				interface.major != generated::FesGpInterfacePersistenceWordsMajor ||
				interface.minor != generated::FesGpInterfacePersistenceWordsMinor)
				return {ErrorCode::unsupported_interface,
					"unsupported persistence transport declaration", "compatibility"};
			words = true;
		}
		const bool match = computer ?
			FindMachineRecord(interface.id) != nullptr :
			(interface.id == generated::FesGpInterfacePongProgressID);
		if (match) {
			++layouts;
			if (!interface.required || interface.major != 1 || interface.minor != 0)
				return {ErrorCode::unsupported_interface,
					"unsupported persistence layout declaration", "compatibility"};
			*output = {interface.id, interface.major, interface.minor};
		}
	}
	if ((words && layouts != 1) || (!words && layouts != 0))
		return {ErrorCode::unsupported_interface,
			"persistence requires exactly one registered layout", "compatibility"};
	return {};
}

} // namespace native
} // namespace mister
