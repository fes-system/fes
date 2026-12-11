// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/de25_hdmi_pr_shell.hpp"

#include "native/de25_core_contract.hpp"
#include "native/sha256.hpp"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <limits>
#include <set>
#include <utility>
#include <vector>

namespace mister {
namespace native {
namespace {

constexpr const char* kBundleKind = "de25-hdmi-pr-shell-bundle";
constexpr const char* kContract = "de25-hdmi-pr-shell-v1";
constexpr const char* kDevice = "A5EB013BB23BE4SCS";
constexpr const char* kProfile = "de25-linux-computer-v1";
constexpr const char* kRegionId = "0x01000000";
constexpr std::uint32_t kIdlePersonaId = 0xc0030001u;
constexpr std::uint64_t kMaxBundleFileBytes = 33554432u;
constexpr std::size_t kMaxJsonBytes = 1024u * 1024u;

Error AdmissionError(const std::string& message)
{
	return {ErrorCode::invalid_request, message, "admission"};
}

bool IsLowerHex(const std::string& value, std::size_t length)
{
	if (value.size() != length) return false;
	for (char c : value) {
		if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
	}
	return true;
}

bool IsNonZeroHex32(const std::string& value)
{
	return IsLowerHex(value, 32) && value != std::string(32, '0');
}

enum class JsonType {
	null_value,
	boolean,
	integer,
	unsigned_integer,
	floating,
	string,
	array,
	object,
};

struct JsonValue {
	JsonType type = JsonType::null_value;
	bool boolean_value = false;
	std::int64_t integer_value = 0;
	std::uint64_t unsigned_value = 0;
	double float_value = 0.0;
	std::string string_value;
	std::vector<JsonValue> array;
	std::vector<std::pair<std::string, JsonValue>> object;
};

// Self-contained RFC 8259 JSON parser for bundle metadata. Leaves
// daemon::json::ParseResponse strict (integers + 64 KiB cap) for RPC traffic
// while supporting floating STA slack fields and >64 KiB build-inputs.json.
class JsonParser {
public:
	JsonParser(const std::string& input, std::string* message)
		: input_(input), message_(message) {}

	bool ParseDocument(JsonValue* value)
	{
		if (input_.size() > kMaxJsonBytes) return Fail("metadata exceeds 1 MiB");
		SkipWhitespace();
		if (!ParseValue(0, value)) return false;
		SkipWhitespace();
		return position_ == input_.size() || Fail("trailing data");
	}

private:
	static constexpr int kMaxLevels = 16;

	bool Fail(const char* message)
	{
		if (message_) *message_ = message;
		return false;
	}

	void SkipWhitespace()
	{
		while (position_ < input_.size()) {
			const char c = input_[position_];
			if (c != ' ' && c != '\n' && c != '\r' && c != '\t') break;
			++position_;
		}
	}

	bool ConsumeCharacter(char expected)
	{
		if (position_ >= input_.size() || input_[position_] != expected) return false;
		++position_;
		return true;
	}

	bool Consume(const char* token)
	{
		std::size_t n = 0;
		while (token[n] != '\0') {
			if (position_ + n >= input_.size() || input_[position_ + n] != token[n]) return false;
			++n;
		}
		position_ += n;
		return true;
	}

	bool ParseValue(int level, JsonValue* value)
	{
		if (position_ >= input_.size()) return Fail("missing value");
		const char token = input_[position_];
		if (token == '{') return ParseObject(level + 1, value);
		if (token == '[') return ParseArray(level + 1, value);
		if (token == '"') {
			value->type = JsonType::string;
			return ParseString(&value->string_value);
		}
		if (token == '-' || (token >= '0' && token <= '9')) return ParseNumber(value);
		if (token == 't' && Consume("true")) {
			value->type = JsonType::boolean;
			value->boolean_value = true;
			return true;
		}
		if (token == 'f' && Consume("false")) {
			value->type = JsonType::boolean;
			value->boolean_value = false;
			return true;
		}
		if (token == 'n' && Consume("null")) {
			value->type = JsonType::null_value;
			return true;
		}
		return Fail("invalid value");
	}

	bool ParseObject(int level, JsonValue* value)
	{
		if (level > kMaxLevels) return Fail("object nesting exceeds 16 levels");
		++position_;
		value->type = JsonType::object;
		value->object.clear();
		SkipWhitespace();
		if (ConsumeCharacter('}')) return true;
		for (;;) {
			if (position_ >= input_.size() || input_[position_] != '"')
				return Fail("object key must be a string");
			std::string key;
			if (!ParseString(&key)) return false;
			for (const auto& entry : value->object) {
				if (entry.first == key) return Fail("duplicate object key");
			}
			SkipWhitespace();
			if (!ConsumeCharacter(':')) return Fail("missing object colon");
			SkipWhitespace();
			JsonValue member;
			if (!ParseValue(level, &member)) return false;
			value->object.push_back(std::make_pair(std::move(key), std::move(member)));
			SkipWhitespace();
			if (ConsumeCharacter('}')) return true;
			if (!ConsumeCharacter(',')) return Fail("missing object comma");
			SkipWhitespace();
		}
	}

	bool ParseArray(int level, JsonValue* value)
	{
		if (level > kMaxLevels) return Fail("array nesting exceeds 16 levels");
		++position_;
		value->type = JsonType::array;
		value->array.clear();
		SkipWhitespace();
		if (ConsumeCharacter(']')) return true;
		for (;;) {
			JsonValue member;
			if (!ParseValue(level, &member)) return false;
			value->array.push_back(std::move(member));
			SkipWhitespace();
			if (ConsumeCharacter(']')) return true;
			if (!ConsumeCharacter(',')) return Fail("missing array comma");
			SkipWhitespace();
		}
	}

	bool ParseString(std::string* output)
	{
		if (!ConsumeCharacter('"')) return Fail("missing string quote");
		output->clear();
		while (position_ < input_.size()) {
			const unsigned char byte = static_cast<unsigned char>(input_[position_]);
			if (byte == '"') {
				++position_;
				return true;
			}
			if (byte < 0x20u) return Fail("unescaped control character");
			if (byte == '\\') {
				++position_;
				if (!ParseEscape(output)) return false;
				continue;
			}
			if (byte < 0x80u) {
				output->push_back(static_cast<char>(byte));
				++position_;
				continue;
			}
			std::size_t count = 0;
			if (!Utf8Sequence(position_, &count)) return false;
			output->append(input_, position_, count);
			position_ += count;
		}
		return Fail("unterminated string");
	}

	bool ParseEscape(std::string* output)
	{
		if (position_ >= input_.size()) return Fail("unterminated escape");
		const char escape = input_[position_++];
		switch (escape) {
		case '"': output->push_back('"'); return true;
		case '\\': output->push_back('\\'); return true;
		case '/': output->push_back('/'); return true;
		case 'b': output->push_back('\b'); return true;
		case 'f': output->push_back('\f'); return true;
		case 'n': output->push_back('\n'); return true;
		case 'r': output->push_back('\r'); return true;
		case 't': output->push_back('\t'); return true;
		case 'u': return ParseUnicodeEscape(output);
		default: return Fail("invalid escape");
		}
	}

	bool ParseHexCodepoint(std::uint32_t* out)
	{
		if (position_ + 4 > input_.size()) return Fail("short unicode escape");
		*out = 0;
		for (int i = 0; i < 4; ++i) {
			const char d = input_[position_++];
			*out <<= 4;
			if (d >= '0' && d <= '9') *out |= static_cast<std::uint32_t>(d - '0');
			else if (d >= 'a' && d <= 'f') *out |= static_cast<std::uint32_t>(d - 'a' + 10);
			else if (d >= 'A' && d <= 'F') *out |= static_cast<std::uint32_t>(d - 'A' + 10);
			else return Fail("invalid unicode escape");
		}
		return true;
	}

	bool ParseUnicodeEscape(std::string* output)
	{
		std::uint32_t cp = 0;
		if (!ParseHexCodepoint(&cp)) return false;
		if (cp >= 0xd800u && cp <= 0xdbffu) {
			if (position_ + 2 > input_.size() || input_[position_] != '\\' || input_[position_ + 1] != 'u')
				return Fail("unpaired high surrogate");
			position_ += 2;
			std::uint32_t low = 0;
			if (!ParseHexCodepoint(&low)) return false;
			if (low < 0xdc00u || low > 0xdfffu) return Fail("invalid surrogate pair");
			cp = 0x10000u + ((cp - 0xd800u) << 10) + (low - 0xdc00u);
		} else if (cp >= 0xdc00u && cp <= 0xdfffu) {
			return Fail("unpaired low surrogate");
		}
		if (cp <= 0x7fu) {
			output->push_back(static_cast<char>(cp));
		} else if (cp <= 0x7ffu) {
			output->push_back(static_cast<char>(0xc0u | (cp >> 6)));
			output->push_back(static_cast<char>(0x80u | (cp & 0x3fu)));
		} else if (cp <= 0xffffu) {
			output->push_back(static_cast<char>(0xe0u | (cp >> 12)));
			output->push_back(static_cast<char>(0x80u | ((cp >> 6) & 0x3fu)));
			output->push_back(static_cast<char>(0x80u | (cp & 0x3fu)));
		} else {
			output->push_back(static_cast<char>(0xf0u | (cp >> 18)));
			output->push_back(static_cast<char>(0x80u | ((cp >> 12) & 0x3fu)));
			output->push_back(static_cast<char>(0x80u | ((cp >> 6) & 0x3fu)));
			output->push_back(static_cast<char>(0x80u | (cp & 0x3fu)));
		}
		return true;
	}

	bool Utf8Sequence(std::size_t start, std::size_t* count)
	{
		const unsigned char first = static_cast<unsigned char>(input_[start]);
		if (first >= 0xc2u && first <= 0xdfu) *count = 2;
		else if (first >= 0xe0u && first <= 0xefu) *count = 3;
		else if (first >= 0xf0u && first <= 0xf4u) *count = 4;
		else return Fail("invalid UTF-8");
		if (start + *count > input_.size()) return Fail("truncated UTF-8");
		for (std::size_t i = 1; i < *count; ++i) {
			const unsigned char c = static_cast<unsigned char>(input_[start + i]);
			if (c < 0x80u || c > 0xbfu) return Fail("invalid UTF-8");
		}
		const unsigned char second = static_cast<unsigned char>(input_[start + 1]);
		if ((first == 0xe0u && second < 0xa0u) || (first == 0xedu && second > 0x9fu) ||
			(first == 0xf0u && second < 0x90u) || (first == 0xf4u && second > 0x8fu))
			return Fail("invalid UTF-8");
		return true;
	}

	bool ParseNumber(JsonValue* value)
	{
		const std::size_t start = position_;
		const bool negative = ConsumeCharacter('-');
		if (position_ >= input_.size() || input_[position_] < '0' || input_[position_] > '9')
			return Fail("invalid number");
		if (input_[position_] == '0') {
			++position_;
			if (position_ < input_.size() && input_[position_] >= '0' && input_[position_] <= '9')
				return Fail("leading zero");
		} else {
			while (position_ < input_.size() && input_[position_] >= '0' && input_[position_] <= '9')
				++position_;
		}
		bool is_float = false;
		if (position_ < input_.size() && input_[position_] == '.') {
			is_float = true;
			++position_;
			if (position_ >= input_.size() || input_[position_] < '0' || input_[position_] > '9')
				return Fail("invalid fraction");
			while (position_ < input_.size() && input_[position_] >= '0' && input_[position_] <= '9')
				++position_;
		}
		if (position_ < input_.size() && (input_[position_] == 'e' || input_[position_] == 'E')) {
			is_float = true;
			++position_;
			if (position_ < input_.size() && (input_[position_] == '+' || input_[position_] == '-'))
				++position_;
			if (position_ >= input_.size() || input_[position_] < '0' || input_[position_] > '9')
				return Fail("invalid exponent");
			while (position_ < input_.size() && input_[position_] >= '0' && input_[position_] <= '9')
				++position_;
		}
		const std::string token = input_.substr(start, position_ - start);
		if (!is_float) {
			const std::size_t digits_start = negative ? 1u : 0u;
			const std::uint64_t limit = negative
				? static_cast<std::uint64_t>(std::numeric_limits<std::int64_t>::max()) + 1u
				: std::numeric_limits<std::uint64_t>::max();
			std::uint64_t parsed = 0;
			bool overflow = false;
			for (std::size_t i = digits_start; i < token.size(); ++i) {
				const std::uint64_t d = static_cast<std::uint64_t>(token[i] - '0');
				if (parsed > (limit - d) / 10u) {
					overflow = true;
					break;
				}
				parsed = parsed * 10u + d;
			}
			if (!overflow) {
				if (negative) {
					value->type = JsonType::integer;
					value->integer_value = (parsed == limit)
						? std::numeric_limits<std::int64_t>::min()
						: -static_cast<std::int64_t>(parsed);
				} else if (parsed > static_cast<std::uint64_t>(std::numeric_limits<std::int64_t>::max())) {
					value->type = JsonType::unsigned_integer;
					value->unsigned_value = parsed;
				} else {
					value->type = JsonType::integer;
					value->integer_value = static_cast<std::int64_t>(parsed);
				}
				return true;
			}
		}
		char* end = nullptr;
		errno = 0;
		const double d = std::strtod(token.c_str(), &end);
		if (end != token.c_str() + token.size() || !std::isfinite(d) || errno == ERANGE)
			return Fail("number out of range");
		value->type = JsonType::floating;
		value->float_value = d;
		return true;
	}

	const std::string& input_;
	std::size_t position_ = 0;
	std::string* message_;
};

const JsonValue* FindField(const JsonValue& obj, const std::string& key)
{
	if (obj.type != JsonType::object) return nullptr;
	const JsonValue* found = nullptr;
	unsigned count = 0;
	for (const auto& entry : obj.object) {
		if (entry.first == key) {
			++count;
			found = &entry.second;
		}
	}
	return count == 1 ? found : nullptr;
}

bool GetString(const JsonValue& obj, const std::string& key, std::string* out)
{
	const auto* v = FindField(obj, key);
	if (!v || v->type != JsonType::string) return false;
	*out = v->string_value;
	return true;
}

bool GetBool(const JsonValue& obj, const std::string& key, bool* out)
{
	const auto* v = FindField(obj, key);
	if (!v || v->type != JsonType::boolean) return false;
	*out = v->boolean_value;
	return true;
}

bool GetUint64(const JsonValue& obj, const std::string& key, std::uint64_t* out)
{
	const auto* v = FindField(obj, key);
	if (!v) return false;
	if (v->type == JsonType::unsigned_integer) {
		*out = v->unsigned_value;
		return true;
	}
	if (v->type == JsonType::integer && v->integer_value >= 0) {
		*out = static_cast<std::uint64_t>(v->integer_value);
		return true;
	}
	return false;
}

bool GetDouble(const JsonValue& obj, const std::string& key, double* out)
{
	const auto* v = FindField(obj, key);
	if (!v) return false;
	if (v->type == JsonType::floating) {
		*out = v->float_value;
		return true;
	}
	if (v->type == JsonType::integer) {
		*out = static_cast<double>(v->integer_value);
		return true;
	}
	if (v->type == JsonType::unsigned_integer) {
		*out = static_cast<double>(v->unsigned_value);
		return true;
	}
	return false;
}

bool ValidSafeFilename(const std::string& name)
{
	if (name.empty() || name == "." || name == "..") return false;
	if (name.find('/') != std::string::npos || name.find('\0') != std::string::npos) return false;
	return true;
}

Error HashDescriptor(const Artifact& artifact, std::string* out_hex)
{
	if (artifact.fd() < 0) return AdmissionError("bundle artifact is not open");
	struct stat st {};
	if (fstat(artifact.fd(), &st) != 0 || !S_ISREG(st.st_mode))
		return AdmissionError("bundle artifact is not a regular file");
	if ((st.st_mode & 0222) != 0)
		return AdmissionError("bundle artifact is writable: " + artifact.path());
	if (static_cast<std::uint64_t>(st.st_size) != artifact.size() ||
		artifact.size() == 0 || artifact.size() > kMaxBundleFileBytes)
		return AdmissionError("bundle artifact size changed or exceeds bound: " + artifact.path());

	Sha256 sha;
	std::vector<std::uint8_t> buf(65536);
	std::uint64_t offset = 0;
	while (offset < artifact.size()) {
		const std::size_t chunk = static_cast<std::size_t>(
			std::min<std::uint64_t>(buf.size(), artifact.size() - offset));
		const ssize_t n = pread(artifact.fd(), buf.data(), chunk, static_cast<off_t>(offset));
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0) return AdmissionError("failed reading bundle artifact: " + artifact.path());
		sha.Update(buf.data(), static_cast<std::size_t>(n));
		offset += static_cast<std::uint64_t>(n);
	}
	// Ensure file did not grow past recorded size.
	std::uint8_t extra = 0;
	ssize_t tail = 0;
	do {
		tail = pread(artifact.fd(), &extra, 1, static_cast<off_t>(offset));
	} while (tail < 0 && errno == EINTR);
	if (tail != 0) return AdmissionError("bundle artifact grew during verification: " + artifact.path());

	*out_hex = Sha256Hex(sha.Final());
	return {};
}

Error ReadJsonFile(int dir_fd, const std::string& name, JsonValue* out)
{
	const int fd = openat(dir_fd, name.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW);
	if (fd < 0) return AdmissionError("cannot open bundle file " + name + ": " + std::strerror(errno));
	struct stat st {};
	if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode)) {
		close(fd);
		return AdmissionError("bundle entry is not a regular file: " + name);
	}
	if ((st.st_mode & 0222) != 0) {
		close(fd);
		return AdmissionError("bundle metadata is writable: " + name);
	}
	if (st.st_size <= 0 || static_cast<std::size_t>(st.st_size) > kMaxJsonBytes) {
		close(fd);
		return AdmissionError("bundle metadata size out of bounds: " + name);
	}
	std::string contents(static_cast<std::size_t>(st.st_size), '\0');
	std::size_t offset = 0;
	while (offset < contents.size()) {
		const ssize_t n = read(fd, &contents[offset], contents.size() - offset);
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0) {
			close(fd);
			return AdmissionError("failed reading bundle metadata: " + name);
		}
		offset += static_cast<std::size_t>(n);
	}
	std::uint8_t extra = 0;
	if (read(fd, &extra, 1) != 0) {
		close(fd);
		return AdmissionError("bundle metadata grew while reading: " + name);
	}
	close(fd);

	std::string msg;
	if (!JsonParser(contents, &msg).ParseDocument(out) || out->type != JsonType::object) {
		return AdmissionError("invalid bundle JSON in " + name + (msg.empty() ? "" : ": " + msg));
	}
	return {};
}

Error ValidateReadOnlyMetadataFile(int dir_fd, const std::string& name)
{
	JsonValue parsed;
	return ReadJsonFile(dir_fd, name, &parsed);
}

Error EnumerateReadOnlyEntries(int dir_fd, std::set<std::string>* entries)
{
	const int dup_fd = dup(dir_fd);
	if (dup_fd < 0) return AdmissionError("dup bundle directory failed");
	DIR* dir = fdopendir(dup_fd);
	if (!dir) {
		close(dup_fd);
		return AdmissionError("fdopendir on bundle failed");
	}
	errno = 0;
	while (struct dirent* ent = readdir(dir)) {
		const std::string name(ent->d_name);
		if (name == "." || name == "..") continue;
		struct stat st {};
		if (fstatat(dir_fd, name.c_str(), &st, AT_SYMLINK_NOFOLLOW) != 0) {
			closedir(dir);
			return AdmissionError("cannot stat bundle entry: " + name);
		}
		if (!S_ISREG(st.st_mode)) {
			closedir(dir);
			return AdmissionError("bundle contains non-regular entry or symlink: " + name);
		}
		if ((st.st_mode & 0222) != 0) {
			closedir(dir);
			return AdmissionError("bundle entry is writable: " + name);
		}
		if (st.st_size <= 0 || static_cast<std::uint64_t>(st.st_size) > kMaxBundleFileBytes) {
			closedir(dir);
			return AdmissionError("bundle entry size out of bounds: " + name);
		}
		entries->insert(name);
	}
	const int saved = errno;
	closedir(dir);
	if (saved != 0) return AdmissionError("readdir failed on bundle directory");
	return {};
}

Error CheckPof0(const JsonValue& obj, const std::string& expected_region,
	const std::string& expected_hash)
{
	const auto* pof0 = FindField(obj, "pof0");
	std::string region, hash;
	if (!pof0 || pof0->type != JsonType::object ||
		!GetString(*pof0, "region_id", &region) || !GetString(*pof0, "hash", &hash) ||
		region != expected_region || hash != expected_hash)
		return AdmissionError("bundle POF0 metadata differs from sealed shell");
	return {};
}

} // namespace

Error De25HdmiPrShellBundle::Recheck() const
{
	std::string digest;
	Error error = HashDescriptor(shell, &digest);
	if (!error.ok()) return error;
	if (digest != shell_sha256)
		return AdmissionError("retained shell.core.rbf differs from manifest SHA-256");
	for (const auto& persona : personas) {
		error = HashDescriptor(persona.artifact, &digest);
		if (!error.ok()) return error;
		if (digest != persona.sha256)
			return AdmissionError("retained persona " + persona.file + " differs from manifest SHA-256");
	}
	return {};
}

const De25HdmiPrShellPersona* De25HdmiPrShellBundle::FindPersona(
	const std::string& id_or_core_id) const
{
	for (const auto& persona : personas) {
		if (persona.id == id_or_core_id || persona.core_id == id_or_core_id)
			return &persona;
	}
	return nullptr;
}

Error De25HdmiPrShellBundle::ControlBuildWords(std::array<std::uint32_t, 4>* out) const
{
	return De25BuildWords(control_build_id, out);
}

De25StaticSelection De25HdmiPrShellBundle::SelectionFor(const De25HdmiPrShellPersona& persona) const
{
	De25StaticSelection sel;
	sel.base_sha256 = shell_sha256;
	sel.persona_sha256 = persona.sha256;
	sel.control_build_id = control_build_id;
	sel.persona_id = persona.hardware_id;
	return sel;
}

Error OpenDe25HdmiPrShellBundle(const std::string& directory,
	std::unique_ptr<De25HdmiPrShellBundle>* out)
{
	if (!out) return AdmissionError("missing bundle output pointer");
	out->reset();
	if (directory.empty() || directory.find('\0') != std::string::npos)
		return AdmissionError("invalid bundle directory path");

	const int dir_fd = open(directory.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
	if (dir_fd < 0)
		return AdmissionError("cannot open HDMI+PR shell bundle " + directory + ": " + std::strerror(errno));

	auto close_dir = [&]() { close(dir_fd); };

	std::set<std::string> actual_files;
	Error error = EnumerateReadOnlyEntries(dir_fd, &actual_files);
	if (!error.ok()) { close_dir(); return error; }

	for (const char* req : {"manifest.json", "timing-signoff.json", "build-inputs.json"}) {
		if (!actual_files.count(req)) {
			close_dir();
			return AdmissionError(std::string("bundle missing required file: ") + req);
		}
	}

	error = ValidateReadOnlyMetadataFile(dir_fd, "build-inputs.json");
	if (!error.ok()) { close_dir(); return error; }

	JsonValue manifest, signoff;
	error = ReadJsonFile(dir_fd, "manifest.json", &manifest);
	if (error.ok()) error = ReadJsonFile(dir_fd, "timing-signoff.json", &signoff);
	if (!error.ok()) { close_dir(); return error; }

	std::uint64_t format = 0;
	std::string kind, contract, device, profile;
	if (!GetUint64(manifest, "format", &format) || format != 1 ||
		!GetString(manifest, "kind", &kind) || kind != kBundleKind ||
		!GetString(manifest, "contract", &contract) || contract != kContract ||
		!GetString(manifest, "device", &device) || device != kDevice ||
		!GetString(manifest, "programming_profile", &profile) || profile != kProfile) {
		close_dir();
		return AdmissionError("bundle manifest header/contract differs from de25-hdmi-pr-shell-v1");
	}

	auto bundle = std::unique_ptr<De25HdmiPrShellBundle>(new De25HdmiPrShellBundle());
	if (!GetString(manifest, "build_id", &bundle->build_id) || !IsNonZeroHex32(bundle->build_id) ||
		!GetString(manifest, "control_build_id", &bundle->control_build_id) ||
		!IsNonZeroHex32(bundle->control_build_id) ||
		!GetString(manifest, "package_id", &bundle->package_id) ||
		!IsLowerHex(bundle->package_id, 64) ||
		!GetString(manifest, "root_qdb_sha256", &bundle->root_qdb_sha256) ||
		!IsLowerHex(bundle->root_qdb_sha256, 64) ||
		!GetString(manifest, "interface_sha256", &bundle->interface_sha256) ||
		!IsLowerHex(bundle->interface_sha256, 64) ||
		!GetString(manifest, "clock_reset_sha256", &bundle->clock_reset_sha256) ||
		!IsLowerHex(bundle->clock_reset_sha256, 64)) {
		close_dir();
		return AdmissionError("bundle manifest identities are invalid");
	}

	const auto* pof0 = FindField(manifest, "pof0");
	if (!pof0 || pof0->type != JsonType::object ||
		!GetString(*pof0, "region_id", &bundle->pof0_region_id) ||
		bundle->pof0_region_id != kRegionId ||
		!GetString(*pof0, "hash", &bundle->pof0_hash) ||
		!IsLowerHex(bundle->pof0_hash, 64)) {
		close_dir();
		return AdmissionError("bundle manifest POF0 record is invalid");
	}

	const auto* csr = FindField(manifest, "csr_offsets");
	std::string csr_pr, csr_comp, csr_win;
	if (!csr || csr->type != JsonType::object ||
		!GetString(*csr, "fes_pr_control", &csr_pr) || csr_pr != "0x10700" ||
		!GetString(*csr, "fes_pr_bridge_computer", &csr_comp) || csr_comp != "0x10300" ||
		!GetString(*csr, "fes_pr_bridge_win_ctrl", &csr_win) || csr_win != "0x10400") {
		close_dir();
		return AdmissionError("bundle CSR offsets differ from persistent shell contract");
	}

	const auto* shell_obj = FindField(manifest, "shell");
	std::string shell_file;
	if (!shell_obj || shell_obj->type != JsonType::object ||
		!GetString(*shell_obj, "file", &shell_file) || shell_file != "shell.core.rbf" ||
		!GetString(*shell_obj, "sha256", &bundle->shell_sha256) ||
		!IsLowerHex(bundle->shell_sha256, 64) ||
		!GetUint64(*shell_obj, "size", &bundle->shell_size) ||
		bundle->shell_size == 0 || bundle->shell_size > kMaxBundleFileBytes) {
		close_dir();
		return AdmissionError("bundle shell descriptor is invalid");
	}

	const auto* personas_val = FindField(manifest, "personas");
	if (!personas_val || personas_val->type != JsonType::array || personas_val->array.empty()) {
		close_dir();
		return AdmissionError("bundle declares no PR personas");
	}

	std::set<std::string> expected_files = {
		"manifest.json", "timing-signoff.json", "build-inputs.json", shell_file
	};
	std::set<std::string> seen_ids;
	bool saw_idle = false;
	PosixArtifactOpener opener;

	error = opener.OpenRelative(dir_fd, directory, shell_file, kMaxBundleFileBytes, &bundle->shell);
	if (error.ok() && bundle->shell.size() != bundle->shell_size)
		error = AdmissionError("shell.core.rbf size differs from manifest");
	if (!error.ok()) { close_dir(); return error; }

	for (const auto& entry : personas_val->array) {
		if (entry.type != JsonType::object) {
			close_dir();
			return AdmissionError("persona entry is not an object");
		}
		De25HdmiPrShellPersona persona;
		std::uint64_t hwid64 = 0;
		if (!GetString(entry, "id", &persona.id) || persona.id.empty() ||
			!GetString(entry, "core_id", &persona.core_id) || persona.core_id.empty() ||
			!GetString(entry, "file", &persona.file) || !ValidSafeFilename(persona.file) ||
			!GetString(entry, "sha256", &persona.sha256) || !IsLowerHex(persona.sha256, 64) ||
			!GetUint64(entry, "size", &persona.size) || persona.size == 0 ||
			persona.size > kMaxBundleFileBytes ||
			!GetUint64(entry, "hardware_id", &hwid64) ||
			hwid64 == 0 || hwid64 > 0xffffffffu) {
			close_dir();
			return AdmissionError("invalid persona metadata entry in bundle manifest");
		}
		persona.hardware_id = static_cast<std::uint32_t>(hwid64);
		if (!seen_ids.insert(persona.id).second) {
			close_dir();
			return AdmissionError("duplicate persona id in bundle manifest: " + persona.id);
		}
		if (!expected_files.insert(persona.file).second) {
			close_dir();
			return AdmissionError("duplicate or colliding persona file in manifest: " + persona.file);
		}
		if (persona.id == "idle") {
			if (persona.hardware_id != kIdlePersonaId) {
				close_dir();
				return AdmissionError("idle persona hardware_id differs from 0xc0030001");
			}
			saw_idle = true;
		}
		const auto* sel = FindField(entry, "selection");
		if (!sel || sel->type != JsonType::object) {
			close_dir();
			return AdmissionError("persona selection block missing for " + persona.id);
		}
		std::string s_base, s_cr, s_ctrl, s_if, s_per, s_pof, s_qdb;
		std::uint64_t s_hwid = 0;
		if (!GetString(*sel, "base_sha256", &s_base) || s_base != bundle->shell_sha256 ||
			!GetString(*sel, "clock_reset_sha256", &s_cr) || s_cr != bundle->clock_reset_sha256 ||
			!GetString(*sel, "control_build_id", &s_ctrl) || s_ctrl != bundle->control_build_id ||
			!GetString(*sel, "interface_sha256", &s_if) || s_if != bundle->interface_sha256 ||
			!GetString(*sel, "persona_sha256", &s_per) || s_per != persona.sha256 ||
			!GetString(*sel, "pof0_hash", &s_pof) || s_pof != bundle->pof0_hash ||
			!GetString(*sel, "root_qdb_sha256", &s_qdb) || s_qdb != bundle->root_qdb_sha256 ||
			!GetUint64(*sel, "hardware_id", &s_hwid) || s_hwid != persona.hardware_id) {
			close_dir();
			return AdmissionError("persona selection binding mismatch for " + persona.id);
		}
		error = opener.OpenRelative(dir_fd, directory, persona.file, kMaxBundleFileBytes, &persona.artifact);
		if (error.ok() && persona.artifact.size() != persona.size)
			error = AdmissionError("persona size differs from manifest for " + persona.file);
		if (!error.ok()) { close_dir(); return error; }
		bundle->personas.push_back(std::move(persona));
	}

	if (!saw_idle) {
		close_dir();
		return AdmissionError("bundle manifest does not contain the idle persona");
	}
	if (actual_files != expected_files) {
		close_dir();
		return AdmissionError("bundle directory file set differs from manifest");
	}

	// Validate timing-signoff.json cleanly against manifest and personas.
	std::uint64_t sig_format = 0;
	std::string sig_contract;
	bool admitted = false;
	if (!GetUint64(signoff, "format", &sig_format) || sig_format != 1 ||
		!GetString(signoff, "contract", &sig_contract) || sig_contract != kContract ||
		!GetBool(signoff, "package_timing_admission", &admitted) || !admitted ||
		!CheckPof0(signoff, bundle->pof0_region_id, bundle->pof0_hash).ok()) {
		close_dir();
		return AdmissionError("bundle timing sign-off failed or does not admit package");
	}
	const auto* revs = FindField(signoff, "revisions");
	if (!revs || revs->type != JsonType::object) {
		close_dir();
		return AdmissionError("bundle timing sign-off revisions missing");
	}
	std::set<std::string> expected_revs = {"pr_base_b2"};
	for (const auto& persona : bundle->personas)
		expected_revs.insert("persona_" + persona.id + "_b2");
	if (revs->object.size() != expected_revs.size()) {
		close_dir();
		return AdmissionError("bundle timing sign-off revision set differs from manifest");
	}
	for (const auto& rev_name : expected_revs) {
		const auto* rev = FindField(*revs, rev_name);
		std::string rev_status;
		std::uint64_t neg_rows = 1;
		if (!rev || rev->type != JsonType::object ||
			!GetString(*rev, "status", &rev_status) || rev_status != "pass" ||
			!GetUint64(*rev, "sta_negative_rows", &neg_rows) || neg_rows != 0 ||
			!CheckPof0(*rev, bundle->pof0_region_id, bundle->pof0_hash).ok()) {
			close_dir();
			return AdmissionError("bundle STA timing sign-off failed for revision " + rev_name);
		}
		if (FindField(*rev, "sta_worst_slack")) {
			double slack = -1.0;
			if (!GetDouble(*rev, "sta_worst_slack", &slack) || slack < 0.0) {
				close_dir();
				return AdmissionError("bundle STA worst slack is invalid or negative for " + rev_name);
			}
		}
		if (rev_name != "pr_base_b2") {
			bool reused = false;
			std::string integrity;
			if (!GetBool(*rev, "root_partition_reused", &reused) || !reused ||
				!GetString(*rev, "integrity", &integrity) || integrity != "OK") {
				close_dir();
				return AdmissionError("bundle persona root_partition/integrity check failed for " + rev_name);
			}
		}
	}

	close_dir();
	error = bundle->Recheck();
	if (!error.ok()) return error;
	*out = std::move(bundle);
	return {};
}

} // namespace native
} // namespace mister
