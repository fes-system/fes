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
// manifest.json schema version. Format 2 derives control_build_id from the
// manifest static_shell identity, not from the full build_id.
constexpr std::uint64_t kBundleFormat = 2;
constexpr std::uint64_t kStaticShellFormat = 1;
constexpr const char* kStaticShellKind = "de25-hdmi-pr-static-shell";
constexpr const char* kControlDomain = "fes-de25-hdmi-pr-static-control-v1";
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

Error ReadJsonFile(int dir_fd, const std::string& name, JsonValue* out,
	std::string* out_sha256 = nullptr)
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

	if (out_sha256) {
		Sha256 sha;
		sha.Update(contents.data(), contents.size());
		*out_sha256 = Sha256Hex(sha.Final());
	}

	std::string msg;
	if (!JsonParser(contents, &msg).ParseDocument(out) || out->type != JsonType::object) {
		return AdmissionError("invalid bundle JSON in " + name + (msg.empty() ? "" : ": " + msg));
	}
	return {};
}

int Base64Value(unsigned char c)
{
	if (c >= 'A' && c <= 'Z') return c - 'A';
	if (c >= 'a' && c <= 'z') return c - 'a' + 26;
	if (c >= '0' && c <= '9') return c - '0' + 52;
	if (c == '+') return 62;
	if (c == '/') return 63;
	return -1;
}

bool DecodeBase64Exact64(const std::string& input, std::vector<std::uint8_t>* out)
{
	if (input.size() != 88 || input[86] != '=' || input[87] != '=') return false;
	out->clear();
	out->reserve(64);
	for (std::size_t i = 0; i < input.size(); i += 4) {
		const int a = Base64Value(static_cast<unsigned char>(input[i]));
		const int b = Base64Value(static_cast<unsigned char>(input[i + 1]));
		if (a < 0 || b < 0) return false;
		if (i + 4 == input.size()) {
			if ((b & 0x0f) != 0) return false;
			out->push_back(static_cast<std::uint8_t>((a << 2) | (b >> 4)));
			break;
		}
		const int c = Base64Value(static_cast<unsigned char>(input[i + 2]));
		const int d = Base64Value(static_cast<unsigned char>(input[i + 3]));
		if (c < 0 || d < 0) return false;
		const std::uint32_t v = (static_cast<std::uint32_t>(a) << 18) |
			(static_cast<std::uint32_t>(b) << 12) |
			(static_cast<std::uint32_t>(c) << 6) |
			static_cast<std::uint32_t>(d);
		out->push_back(static_cast<std::uint8_t>((v >> 16) & 0xffu));
		out->push_back(static_cast<std::uint8_t>((v >> 8) & 0xffu));
		out->push_back(static_cast<std::uint8_t>(v & 0xffu));
	}
	return out->size() == 64;
}

Error VerifySignatureDoc(const JsonValue& sig_doc, const std::string& expected_package_id,
	const std::string& build_inputs_sha256, const std::string& timing_signoff_sha256,
	std::string* out_key_id)
{
	if (sig_doc.type != JsonType::object || sig_doc.object.size() != 7)
		return AdmissionError("bundle signature.json object shape differs from v1 schema");
	std::uint64_t format = 0;
	std::string alg, key_id, pkg_id, bi_sha, ts_sha, sig_b64;
	if (!GetUint64(sig_doc, "format", &format) || format != 1 ||
		!GetString(sig_doc, "algorithm", &alg) || alg != "ed25519" ||
		!GetString(sig_doc, "key_id", &key_id) || !IsLowerHex(key_id, 16) ||
		!GetString(sig_doc, "package_id", &pkg_id) || pkg_id != expected_package_id ||
		!GetString(sig_doc, "build_inputs_sha256", &bi_sha) || bi_sha != build_inputs_sha256 ||
		!GetString(sig_doc, "timing_signoff_sha256", &ts_sha) || ts_sha != timing_signoff_sha256 ||
		!GetString(sig_doc, "signature", &sig_b64)) {
		return AdmissionError("bundle signature.json metadata or digest bindings differ");
	}
	std::vector<std::uint8_t> raw_sig;
	if (!DecodeBase64Exact64(sig_b64, &raw_sig))
		return AdmissionError("bundle signature.json signature is not valid 64-byte base64");
	*out_key_id = key_id;
	return {};
}

// Unused in this path now that build-inputs.json identity is parsed and checked directly.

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

constexpr const char* kExpectedInterfaceSha256 =
	"72198f9f9e2b86c4d4c53b582275c1a29f9457d3f63d8f593611642493045209";
constexpr const char* kExpectedClockResetSha256 =
	"b3c7fb4298eef9ea81ed983633dd4eb527fb55423d73d0d605f24129c774ccc6";

void AppendHexByte(std::uint8_t b, std::string* out)
{
	static const char hex[] = "0123456789abcdef";
	out->push_back(hex[b >> 4]);
	out->push_back(hex[b & 0x0fu]);
}

void AppendUnicodeEscape16(std::uint16_t unit, std::string* out)
{
	out->append("\\u");
	AppendHexByte(static_cast<std::uint8_t>((unit >> 8) & 0xffu), out);
	AppendHexByte(static_cast<std::uint8_t>(unit & 0xffu), out);
}

bool AppendCanonicalString(const std::string& s, bool escape_non_ascii, std::string* out)
{
	out->push_back('"');
	for (std::size_t i = 0; i < s.size();) {
		const unsigned char c = static_cast<unsigned char>(s[i]);
		switch (c) {
		case '"': out->append("\\\""); ++i; break;
		case '\\': out->append("\\\\"); ++i; break;
		case '\b': out->append("\\b"); ++i; break;
		case '\f': out->append("\\f"); ++i; break;
		case '\n': out->append("\\n"); ++i; break;
		case '\r': out->append("\\r"); ++i; break;
		case '\t': out->append("\\t"); ++i; break;
		default:
			if (c < 0x20u) {
				AppendUnicodeEscape16(c, out);
				++i;
			} else if (c < 0x80u || !escape_non_ascii) {
				out->push_back(static_cast<char>(c));
				++i;
			} else {
				std::uint32_t cp = 0;
				std::size_t len = 0;
				if ((c & 0xe0u) == 0xc0u && i + 1 < s.size()) {
					cp = ((c & 0x1fu) << 6) | (static_cast<unsigned char>(s[i + 1]) & 0x3fu);
					len = 2;
				} else if ((c & 0xf0u) == 0xe0u && i + 2 < s.size()) {
					cp = ((c & 0x0fu) << 12) |
						((static_cast<unsigned char>(s[i + 1]) & 0x3fu) << 6) |
						(static_cast<unsigned char>(s[i + 2]) & 0x3fu);
					len = 3;
				} else if ((c & 0xf8u) == 0xf0u && i + 3 < s.size()) {
					cp = ((c & 0x07u) << 18) |
						((static_cast<unsigned char>(s[i + 1]) & 0x3fu) << 12) |
						((static_cast<unsigned char>(s[i + 2]) & 0x3fu) << 6) |
						(static_cast<unsigned char>(s[i + 3]) & 0x3fu);
					len = 4;
				} else {
					return false;
				}
				if (cp <= 0xffffu) {
					AppendUnicodeEscape16(static_cast<std::uint16_t>(cp), out);
				} else {
					cp -= 0x10000u;
					AppendUnicodeEscape16(static_cast<std::uint16_t>(0xd800u + (cp >> 10)), out);
					AppendUnicodeEscape16(static_cast<std::uint16_t>(0xdc00u + (cp & 0x3ffu)), out);
				}
				i += len;
			}
			break;
		}
	}
	out->push_back('"');
	return true;
}

bool CanonicalJson(const JsonValue& v, bool escape_non_ascii, std::string* out)
{
	switch (v.type) {
	case JsonType::null_value: out->append("null"); return true;
	case JsonType::boolean: out->append(v.boolean_value ? "true" : "false"); return true;
	case JsonType::integer: out->append(std::to_string(v.integer_value)); return true;
	case JsonType::unsigned_integer: out->append(std::to_string(v.unsigned_value)); return true;
	case JsonType::floating: return false;
	case JsonType::string: return AppendCanonicalString(v.string_value, escape_non_ascii, out);
	case JsonType::array: {
		out->push_back('[');
		for (std::size_t i = 0; i < v.array.size(); ++i) {
			if (i > 0) out->push_back(',');
			if (!CanonicalJson(v.array[i], escape_non_ascii, out)) return false;
		}
		out->push_back(']');
		return true;
	}
	case JsonType::object: {
		std::vector<const std::pair<std::string, JsonValue>*> members;
		members.reserve(v.object.size());
		for (const auto& entry : v.object) members.push_back(&entry);
		std::sort(members.begin(), members.end(),
			[](const std::pair<std::string, JsonValue>* a, const std::pair<std::string, JsonValue>* b) {
				return a->first < b->first;
			});
		out->push_back('{');
		for (std::size_t i = 0; i < members.size(); ++i) {
			if (i > 0) out->push_back(',');
			if (!AppendCanonicalString(members[i]->first, escape_non_ascii, out)) return false;
			out->push_back(':');
			if (!CanonicalJson(members[i]->second, escape_non_ascii, out)) return false;
		}
		out->push_back('}');
		return true;
	}
	}
	return false;
}

std::string Sha256Bytes(const std::string& bytes)
{
	Sha256 sha;
	if (!bytes.empty()) sha.Update(bytes.data(), bytes.size());
	return Sha256Hex(sha.Final());
}

std::string DomainDigest(const char* domain, const std::string& payload)
{
	Sha256 sha;
	const std::size_t domain_len = std::strlen(domain);
	sha.Update(domain, domain_len);
	const char nul = '\0';
	sha.Update(&nul, 1);
	if (!payload.empty()) sha.Update(payload.data(), payload.size());
	return Sha256Hex(sha.Final());
}

bool IsLockBasename(const std::string& path)
{
	const auto slash = path.rfind('/');
	const std::string base = slash == std::string::npos ? path : path.substr(slash + 1);
	return base == "toolchain.lock" || base == "quartus.lock";
}

bool IsDesignV1Input(const std::string& path)
{
	static const std::set<std::string> kNonDesignInputs = {
		"scripts/input_identity.py",
		"scripts/export_core_package.py",
		"scripts/core_package.py",
		"scripts/rfc3986_validator.py",
		"scripts/source_repository.py",
		"scripts/source_provenance.py",
		"scripts/source_closure.py",
		"scripts/source_closures.json",
		"cores/fes-pc386/tools/pc386_seal_evidence.py",
		"boards/de25nano/package/export_core_package.py",
		"boards/de25nano/package/core_package.py",
		"boards/de25nano/scanout/async_inputs.py",
		"scripts/bootstrap.sh",
		"scripts/lockfile.py",
		"scripts/toolchain_cache.py",
		"scripts/functional_execution.py",
		"scripts/compiler_read_audit.py",
		"scripts/quartus_tools.py",
		"cores/fes-pc386/tools/pc386_execution.py",
		"cores/fes-pc386/tools/pc386_owned_job.py",
	};
	return !IsLockBasename(path) && !kNonDesignInputs.count(path);
}

bool IsToolchainParameter(const std::string& key)
{
	static const std::set<std::string> kToolchainParams = {
		"execution_sha256",
		"gpu_device",
		"gpu_backend",
		"gpu_architectures",
		"toolchain_configuration",
		"toolchain_lock",
		"toolchain_lock_sha256",
		"compiler",
		"pnr_recipe_sha256",
		"quartus_version",
		"quartus_threads",
		"selection_only",
		"toolchain_pins",
		"front_end",
		"front_end_program_sha256",
		"quartus_qsf_sha256",
	};
	return kToolchainParams.count(key) != 0;
}

bool ParseCommaSet(const std::string& text, std::set<std::string>* out)
{
	out->clear();
	std::size_t start = 0;
	while (start <= text.size()) {
		const std::size_t comma = text.find(',', start);
		const std::size_t end = comma == std::string::npos ? text.size() : comma;
		std::size_t a = start, b = end;
		while (a < b && std::isspace(static_cast<unsigned char>(text[a]))) ++a;
		while (b > a && std::isspace(static_cast<unsigned char>(text[b - 1]))) --b;
		if (a < b) {
			if (!out->insert(text.substr(a, b - a)).second) return false;
		}
		if (comma == std::string::npos) break;
		start = comma + 1;
	}
	return !out->empty();
}

Error VerifyBuildInputsRecord(const JsonValue& record, std::string* out_build_id,
	std::set<std::string>* out_personas)
{
	std::uint64_t format = 0;
	if (!GetUint64(record, "format", &format) || format != 2)
		return AdmissionError("build-inputs.json must use format 2");
	const auto* source_inputs = FindField(record, "source_inputs");
	const auto* parameters = FindField(record, "parameters");
	const auto* identities = FindField(record, "identities");
	if (!source_inputs || source_inputs->type != JsonType::object || source_inputs->object.empty() ||
		!parameters || parameters->type != JsonType::object ||
		!identities || identities->type != JsonType::object) {
		return AdmissionError("build-inputs.json lacks required source_inputs, parameters or identities");
	}
	std::string policy, personas_csv, rec_digest, des_digest;
	if (!GetString(*parameters, "identity_policy", &policy) || policy != "design-v1" ||
		!GetString(*parameters, "personas", &personas_csv) || !ParseCommaSet(personas_csv, out_personas) ||
		!GetString(*identities, "record", &rec_digest) || !IsLowerHex(rec_digest, 64) ||
		!GetString(*identities, "design", &des_digest) || !IsLowerHex(des_digest, 64)) {
		return AdmissionError("build-inputs.json identity_policy, personas or identities are invalid");
	}

	JsonValue original;
	original.type = JsonType::object;
	for (const auto& entry : record.object) {
		if (entry.first != "identities") original.object.push_back(entry);
	}
	std::string orig_canon;
	if (!CanonicalJson(original, false, &orig_canon))
		return AdmissionError("build-inputs.json contains non-canonical record values");
	orig_canon.push_back('\n');
	if (Sha256Bytes(orig_canon) != rec_digest)
		return AdmissionError("build-inputs.json record digest mismatch");

	static const std::set<std::string> kExcludedDesignKeys = {
		"repository", "revision", "source_path", "source_roots",
		"tools", "toolchain", "source_inputs", "parameters", "identities",
	};
	JsonValue design;
	design.type = JsonType::object;
	for (const auto& entry : record.object) {
		if (!kExcludedDesignKeys.count(entry.first)) design.object.push_back(entry);
	}
	JsonValue design_inputs;
	design_inputs.type = JsonType::object;
	for (const auto& entry : source_inputs->object) {
		if (IsDesignV1Input(entry.first)) design_inputs.object.push_back(entry);
	}
	JsonValue design_params;
	design_params.type = JsonType::object;
	for (const auto& entry : parameters->object) {
		if (!IsToolchainParameter(entry.first)) design_params.object.push_back(entry);
	}
	design.object.push_back(std::make_pair(std::string("source_inputs"), std::move(design_inputs)));
	design.object.push_back(std::make_pair(std::string("parameters"), std::move(design_params)));

	std::string des_canon;
	if (!CanonicalJson(design, false, &des_canon))
		return AdmissionError("build-inputs.json design projection is non-canonical");
	if (DomainDigest("fes-design-v1", des_canon) != des_digest)
		return AdmissionError("build-inputs.json design digest mismatch");

	*out_build_id = des_digest.substr(0, 32);
	return {};
}

bool SameCanonical(const JsonValue& a, const JsonValue& b)
{
	std::string ca, cb;
	return CanonicalJson(a, true, &ca) && CanonicalJson(b, true, &cb) && ca == cb;
}

// Checks that the manifest static_shell object is a faithful projection of
// build-inputs.json and derives control_build_id from it.
Error StaticShellControlBuildId(const JsonValue* static_shell, const JsonValue& record,
	std::string* out_control_build_id)
{
	// Parameters the producer binds into the static shell identity; persona
	// selection is never one of them.
	static const char* const kStaticParameters[] = {
		"clock_reset_sha256", "contract", "device", "hps_initialization",
		"interface_sha256", "pixel_clock_hz", "placement", "programming_profile",
		"routing", "source_closure_policy", "system_clock_hz",
	};
	if (!static_shell || static_shell->type != JsonType::object || static_shell->object.size() != 5)
		return AdmissionError("bundle manifest static_shell keys differ from schema");
	std::uint64_t format = 0;
	std::string kind;
	const auto* inputs = FindField(*static_shell, "source_inputs");
	const auto* tools = FindField(*static_shell, "tools");
	const auto* params = FindField(*static_shell, "parameters");
	if (!GetUint64(*static_shell, "format", &format) || !GetString(*static_shell, "kind", &kind) ||
		!inputs || !tools || !params)
		return AdmissionError("bundle manifest static_shell keys differ from schema");
	if (format != kStaticShellFormat || kind != kStaticShellKind)
		return AdmissionError("bundle manifest static_shell format or kind differs");
	const auto* record_inputs = FindField(record, "source_inputs");
	if (inputs->type != JsonType::object || inputs->object.empty() || !record_inputs)
		return AdmissionError("bundle manifest static_shell has no source inputs");
	for (const auto& entry : inputs->object) {
		std::string want;
		if (entry.second.type != JsonType::string || !IsLowerHex(entry.second.string_value, 64) ||
			!GetString(*record_inputs, entry.first, &want) || want != entry.second.string_value)
			return AdmissionError("bundle manifest static_shell source input " + entry.first +
				" differs from build-inputs.json");
	}
	const auto* record_tools = FindField(record, "tools");
	if (tools->type != JsonType::object || !record_tools || !SameCanonical(*tools, *record_tools))
		return AdmissionError("bundle manifest static_shell tools differ from build-inputs.json");
	const auto* record_params = FindField(record, "parameters");
	const std::size_t param_count = sizeof(kStaticParameters) / sizeof(kStaticParameters[0]);
	if (params->type != JsonType::object || params->object.size() != param_count || !record_params)
		return AdmissionError("bundle manifest static_shell parameter set differs from schema");
	for (const char* name : kStaticParameters) {
		const auto* got = FindField(*params, name);
		if (!got)
			return AdmissionError("bundle manifest static_shell parameter set differs from schema");
		const auto* want = FindField(*record_params, name);
		if (!want || !SameCanonical(*got, *want))
			return AdmissionError(std::string("bundle manifest static_shell parameter ") + name +
				" differs from build-inputs.json");
	}
	std::string canon;
	if (!CanonicalJson(*static_shell, true, &canon))
		return AdmissionError("bundle manifest static_shell contains non-canonical values");
	*out_control_build_id = DomainDigest(kControlDomain, canon).substr(0, 32);
	return {};
}

Error VerifyManifestPackageId(const JsonValue& manifest, const std::string& expected_package_id)
{
	JsonValue payload;
	payload.type = JsonType::object;
	for (const auto& entry : manifest.object) {
		if (entry.first != "package_id") payload.object.push_back(entry);
	}
	std::string canon;
	if (!CanonicalJson(payload, true, &canon))
		return AdmissionError("manifest.json contains non-canonical values");
	if (DomainDigest("fes-hdmi-pr-shell-bundle-v1", canon) != expected_package_id)
		return AdmissionError("manifest package_id mismatch");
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

namespace {

Error OpenVerifiedDe25HdmiPrShellBundle(int dir_fd, const std::string& directory,
	const std::string& expected_package_id, std::unique_ptr<De25HdmiPrShellBundle>* out)
{
	auto close_dir = [&]() { close(dir_fd); };

	if (!expected_package_id.empty() && !IsLowerHex(expected_package_id, 64)) {
		close_dir();
		return AdmissionError("expected package_id must be 64 lowercase hex characters");
	}

	std::set<std::string> actual_files;
	Error error = EnumerateReadOnlyEntries(dir_fd, &actual_files);
	if (!error.ok()) { close_dir(); return error; }

	for (const char* req : {"manifest.json", "timing-signoff.json", "build-inputs.json"}) {
		if (!actual_files.count(req)) {
			close_dir();
			return AdmissionError(std::string("bundle missing required file: ") + req);
		}
	}

	JsonValue build_inputs, manifest, signoff;
	std::string build_inputs_sha256, signoff_sha256;
	error = ReadJsonFile(dir_fd, "build-inputs.json", &build_inputs, &build_inputs_sha256);
	if (error.ok()) error = ReadJsonFile(dir_fd, "manifest.json", &manifest);
	if (error.ok()) error = ReadJsonFile(dir_fd, "timing-signoff.json", &signoff, &signoff_sha256);
	if (!error.ok()) { close_dir(); return error; }

	std::string derived_build_id;
	std::set<std::string> record_personas;
	error = VerifyBuildInputsRecord(build_inputs, &derived_build_id, &record_personas);
	if (!error.ok()) { close_dir(); return error; }

	std::uint64_t format = 0;
	std::string kind, contract, device, profile;
	if (GetUint64(manifest, "format", &format) && format == 1) {
		close_dir();
		return AdmissionError("bundle manifest format 1 is no longer accepted; format 2 derives "
			"control_build_id from the static shell identity");
	}
	if (!GetUint64(manifest, "format", &format) || format != kBundleFormat ||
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
		bundle->interface_sha256 != kExpectedInterfaceSha256 ||
		!GetString(manifest, "clock_reset_sha256", &bundle->clock_reset_sha256) ||
		bundle->clock_reset_sha256 != kExpectedClockResetSha256) {
		close_dir();
		return AdmissionError("bundle manifest identities are invalid");
	}
	if (bundle->build_id != derived_build_id) {
		close_dir();
		return AdmissionError("bundle manifest build_id differs from build-inputs.json");
	}
	std::string static_control_build_id;
	error = StaticShellControlBuildId(FindField(manifest, "static_shell"), build_inputs, &static_control_build_id);
	if (!error.ok()) { close_dir(); return error; }
	if (bundle->control_build_id != static_control_build_id) {
		close_dir();
		return AdmissionError("bundle manifest control_build_id differs from its static shell identity");
	}
	error = VerifyManifestPackageId(manifest, bundle->package_id);
	if (!error.ok()) { close_dir(); return error; }
	if (!expected_package_id.empty() && bundle->package_id != expected_package_id) {
		close_dir();
		return AdmissionError("bundle package_id does not match expected identity");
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
	if (actual_files.count("signature.json")) {
		expected_files.insert("signature.json");
		JsonValue sig_doc;
		error = ReadJsonFile(dir_fd, "signature.json", &sig_doc);
		if (error.ok()) {
			error = VerifySignatureDoc(sig_doc, bundle->package_id,
				build_inputs_sha256, signoff_sha256, &bundle->signature_key_id);
		}
		if (!error.ok()) { close_dir(); return error; }
		bundle->signed_bundle = true;
	}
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
		if (const auto* capture_val = FindField(entry, "capture")) {
			if (capture_val->type != JsonType::string) {
				close_dir();
				return AdmissionError("persona capture field must be a string for " + persona.id);
			}
			persona.capture = capture_val->string_value;
			if (!persona.capture.empty() &&
				persona.capture != "de25-native" &&
				persona.capture != "pc386-native") {
				close_dir();
				return AdmissionError("unsupported persona capture value for " + persona.id + ": " + persona.capture);
			}
			if (!persona.capture.empty() &&
				(persona.id == "idle" || persona.hardware_id == kIdlePersonaId)) {
				close_dir();
				return AdmissionError("idle persona cannot declare capture");
			}
		}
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
	if (seen_ids != record_personas) {
		close_dir();
		return AdmissionError("bundle manifest personas differ from build-inputs.json");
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
		std::uint64_t sta_rows = 0;
		std::uint64_t neg_rows = 1;
		double slack = -1.0;
		if (!rev || rev->type != JsonType::object ||
			!GetString(*rev, "status", &rev_status) || rev_status != "pass" ||
			!GetUint64(*rev, "sta_rows", &sta_rows) || sta_rows == 0 ||
			!GetUint64(*rev, "sta_negative_rows", &neg_rows) || neg_rows != 0 ||
			!GetDouble(*rev, "sta_worst_slack", &slack) || slack < 0.0 ||
			!CheckPof0(*rev, bundle->pof0_region_id, bundle->pof0_hash).ok()) {
			close_dir();
			return AdmissionError("bundle STA timing sign-off failed for revision " + rev_name);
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

} // namespace

Error OpenDe25HdmiPrShellBundle(const std::string& directory,
	std::unique_ptr<De25HdmiPrShellBundle>* out)
{
	if (!out) return AdmissionError("missing bundle output pointer");
	out->reset();
	if (directory.empty() || directory.find('\0') != std::string::npos)
		return AdmissionError("invalid bundle directory path");

	const int dir_fd = open(directory.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (dir_fd < 0)
		return AdmissionError("cannot open HDMI+PR shell bundle " + directory + ": " + std::strerror(errno));
	return OpenVerifiedDe25HdmiPrShellBundle(dir_fd, directory, "", out);
}

Error OpenDe25HdmiPrShellBundle(const std::vector<std::string>& trusted_roots,
	const std::string& directory, const std::string& expected_package_id,
	std::unique_ptr<De25HdmiPrShellBundle>* out)
{
	auto denied = [] {
		return Error{ErrorCode::invalid_package,
			"HDMI+PR shell bundle path is outside trusted roots", "admission"};
	};
	if (!out) return AdmissionError("missing bundle output pointer");
	out->reset();
	if (directory.empty() || directory[0] != '/' ||
		directory.find('\0') != std::string::npos) {
		return denied();
	}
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
		Error error = OpenVerifiedDe25HdmiPrShellBundle(
			current, directory, expected_package_id, out);
		if (!error.ok() && error.phase.empty()) error.phase = "admission";
		if (!error.ok() && error.code == ErrorCode::invalid_request)
			error.code = ErrorCode::invalid_package;
		return error;
	}
	return denied();
}

Error ResolveDe25HdmiPrShellBundlePath(const std::vector<std::string>& trusted_roots,
	const std::string& package_id, std::string* resolved_path)
{
	if (!resolved_path) return AdmissionError("missing resolved bundle path output");
	resolved_path->clear();
	if (!IsLowerHex(package_id, 64))
		return {ErrorCode::invalid_package, "invalid HDMI+PR shell package_id", "admission"};
	for (std::string root : trusted_roots) {
		if (root.empty() || root[0] != '/' || root.find('\0') != std::string::npos)
			continue;
		while (root.size() > 1 && root.back() == '/') root.pop_back();
		const int root_fd = open(root.c_str(), O_RDONLY | O_DIRECTORY | O_NOFOLLOW |
			O_NONBLOCK | O_CLOEXEC);
		if (root_fd < 0) continue;
		const int sub_fd = openat(root_fd, package_id.c_str(),
			O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC);
		close(root_fd);
		if (sub_fd >= 0) {
			close(sub_fd);
			*resolved_path = (root == "/" ? "" : root) + "/" + package_id;
			return {};
		}
	}
	return {ErrorCode::invalid_package,
		"HDMI+PR shell bundle not found under trusted roots: " + package_id, "admission"};
}

} // namespace native
} // namespace mister
