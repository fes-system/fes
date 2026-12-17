// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/de25_mister_shell.hpp"

#include <algorithm>
#include <cctype>
#include <cstring>

namespace mister { namespace native {
namespace {
using namespace generated;

constexpr std::uint32_t kOwned = FesMisterShellGpStrobeMask | FesMisterShellGpFileSelectMask |
	FesMisterShellGpOsdSelectMask | FesMisterShellGpUserSelectMask | FesMisterShellGpDataMask;
// The longest configuration string the driver reads, in bytes.
constexpr std::size_t kConfigBytes = 4096;
// A core.uart event carries at most this many bytes of one line.
constexpr std::size_t kUartLineBytes = 160;
// The shell's UART FIFO holds 256 bytes; one service step drains it.
constexpr std::size_t kUartStepBytes = 256;

Error Deadline() { return {ErrorCode::io_failed, "deadline exceeded", "transport"}; }
Error Unidentified() { return {ErrorCode::core_mismatch, "MiSTer shell core is not identified", "identity"}; }
} // namespace

Error De25MisterShellMmio::Read32(std::uint32_t offset, std::uint32_t* value)
{
	if (!value || (offset & 3u) || offset > FesMisterShellUartOffset)
		return {ErrorCode::io_failed, "outside MiSTer shell registers", "transport"};
	__sync_synchronize();
	Error error = physical_.Read32(De25MisterShellCpuBase + offset, value);
	__sync_synchronize();
	return error;
}

Error De25MisterShellMmio::Write32(std::uint32_t offset, std::uint32_t value)
{
	if (offset != FesMisterShellControlOffset && offset != FesMisterShellGpoOffset &&
		offset != FesMisterShellDisplayOffset && offset != FesMisterShellFaultOffset)
		return {ErrorCode::io_failed, "outside MiSTer shell write registers", "transport"};
	__sync_synchronize();
	Error error = physical_.Write32(De25MisterShellCpuBase + offset, value);
	__sync_synchronize();
	return error;
}

Error De25MisterShellDisplay::ReadReply(std::uint32_t* reply)
{
	Error error = mmio_.Read32(FesMisterShellReplyOffset, reply);
	constexpr std::uint32_t known = FesMisterShellReplyBusy | FesMisterShellReplyToggle |
		FesMisterShellReplyError | FesMisterShellReplyDataMask;
	if (error.ok() && (*reply & ~known))
		error = {ErrorCode::io_failed, "MiSTer shell display reply has unknown bits", "menu"};
	return error;
}

Error De25MisterShellDisplay::Exchange(std::uint8_t opcode, std::uint8_t index,
	std::uint16_t argument, std::uint64_t deadline, std::uint16_t* response)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (poisoned_) return {ErrorCode::io_failed, "MiSTer shell display exchange is ambiguous", "menu"};
	if (opcode > 0x7fu) return {ErrorCode::io_failed, "invalid display opcode", "menu"};
	std::uint32_t reply = 0;
	Error error = ReadReply(&reply);
	if (error.ok() && (reply & FesMisterShellReplyBusy))
		error = {ErrorCode::io_failed, "MiSTer shell display is busy", "menu"};
	if (error.ok() && clock_.NowMs() >= deadline) error = Deadline();
	if (!error.ok()) return error;
	// The shell flips the reply toggle once per completed command.
	const bool toggle = reply & FesMisterShellReplyToggle;
	error = mmio_.Write32(FesMisterShellDisplayOffset,
		(std::uint32_t(opcode) << 24) | (std::uint32_t(index) << 16) | argument);
	while (error.ok()) {
		error = ReadReply(&reply);
		if (!error.ok()) break;
		if (!(reply & FesMisterShellReplyBusy) && bool(reply & FesMisterShellReplyToggle) != toggle) break;
		if (clock_.NowMs() >= deadline) error = Deadline();
	}
	if (!error.ok()) {
		poisoned_ = true;
		return error;
	}
	if (reply & FesMisterShellReplyError)
		return {ErrorCode::io_failed, "MiSTer shell display command rejected", "menu"};
	if (response) *response = static_cast<std::uint16_t>(reply & FesMisterShellReplyDataMask);
	return {};
}

bool De25MisterShellDisplay::Poisoned()
{
	std::lock_guard<std::mutex> lock(mutex_);
	return poisoned_;
}

Error De25MisterShellDisplay::Recover(const CoreDescriptor&, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!poisoned_) return {};
	for (;;) {
		std::uint32_t id = 0, reply = 0;
		Error error = mmio_.Read32(FesMisterShellIdOffset, &id);
		if (error.ok() && id != FesMisterShellIdentity)
			return {ErrorCode::core_mismatch, "FPGA image is no longer the MiSTer shell", "identity"};
		if (error.ok()) error = ReadReply(&reply);
		if (!error.ok()) return error;
		if (!(reply & FesMisterShellReplyBusy)) break;
		if (clock_.NowMs() >= deadline) return Deadline();
	}
	poisoned_ = false;
	return {};
}

void De25MisterShellDisplay::BeginSession()
{
	std::lock_guard<std::mutex> lock(mutex_);
	poisoned_ = false;
}

Error De25MisterShellSpi::Expired(std::uint64_t deadline) const
{
	return clock_.NowMs() >= deadline ? Deadline() : Error{};
}

Error De25MisterShellSpi::Identify(std::uint16_t declared_minor, std::uint64_t deadline)
{
	std::uint32_t id = 0, version = 0, fault = 0;
	Error error = mmio_.Read32(FesMisterShellIdOffset, &id);
	if (error.ok()) error = mmio_.Read32(FesMisterShellVersionOffset, &version);
	if (!error.ok()) return error;
	if (id != FesMisterShellIdentity || (version >> 16) != FesMisterShellABIMajor ||
		(version & 0xffffu) < declared_minor)
		return {ErrorCode::core_mismatch, "FPGA image is not the fes.mister-shell its package declares", "identity"};
	minor_ = static_cast<std::uint16_t>(version & 0xffffu);
	// A fresh image starts with nothing in flight and no recorded fault.
	error = mmio_.Read32(FesMisterShellFaultOffset, &fault);
	if (error.ok() && fault) error = mmio_.Write32(FesMisterShellFaultOffset, fault);
	if (error.ok()) error = mmio_.Read32(FesMisterShellGpoOffset, &gpo_);
	return error.ok() ? Expired(deadline) : error;
}

Error De25MisterShellSpi::WriteGpo(std::uint32_t value, std::uint64_t deadline)
{
	for (;;) {
		std::uint32_t status = 0;
		Error error = mmio_.Read32(FesMisterShellStatusOffset, &status);
		if (!error.ok()) return error;
		if (!(status & FesMisterShellStatusGpoBusy)) break;
		error = Expired(deadline);
		if (!error.ok()) return error;
	}
	Error error = mmio_.Write32(FesMisterShellGpoOffset, value);
	if (error.ok()) gpo_ = value;
	return error;
}

Error De25MisterShellSpi::SynchronizeCore(std::uint64_t deadline)
{
	// Main lowers gp_out[31] and reads the core magic before its first user
	// I/O. GPI follows the core's gp_in once the word has crossed, so poll it.
	const std::uint32_t low = gpo_ & ~FesMisterShellGpCoreIdStrobeMask;
	Error error = WriteGpo(low, deadline);
	std::uint32_t magic = 0;
	while (error.ok()) {
		error = mmio_.Read32(FesMisterShellGpiOffset, &magic);
		if (!error.ok() || magic == FesMisterShellCoreMagic) break;
		if (clock_.NowMs() >= deadline)
			return {ErrorCode::core_mismatch, "expected the MiSTer core signature", "identity"};
	}
	if (!error.ok()) return error;
	return WriteGpo(low | FesMisterShellGpCoreIdStrobeMask, deadline);
}

Error De25MisterShellSpi::Exchange(std::uint8_t target,
	const std::vector<std::uint16_t>& request, std::vector<std::uint16_t>* output,
	std::uint64_t deadline)
{
	if (request.empty()) return {ErrorCode::io_failed, "empty GP request", "transport"};
	std::uint32_t select = 0;
	if (target == kFileIoTarget) select = FesMisterShellGpFileSelectMask;
	else if (target == kUserIoTarget) select = FesMisterShellGpUserSelectMask;
	else return {ErrorCode::unsupported_protocol, "unknown GP target", "transport"};
	const std::uint32_t original = gpo_;
	const std::uint32_t selected = (original & ~kOwned) | select;
	Error error = WriteGpo(selected, deadline);
	std::vector<std::uint16_t> response;
	if (output) response.reserve(request.size());
	auto await_ack = [&](bool high, std::uint32_t* observed) -> Error {
		for (;;) {
			Error result = mmio_.Read32(FesMisterShellGpiOffset, observed);
			if (!result.ok() || bool(*observed & FesMisterShellGpAckMask) == high) return result;
			result = Expired(deadline);
			if (!result.ok()) return result;
		}
	};
	for (std::size_t index = 0; error.ok() && index < request.size(); ++index) {
		const std::uint32_t low = selected | request[index];
		error = WriteGpo(low | FesMisterShellGpStrobeMask, deadline);
		std::uint32_t observed = 0;
		if (error.ok()) error = await_ack(true, &observed);
		if (error.ok() && output) response.push_back(static_cast<std::uint16_t>(observed));
		if (error.ok()) error = WriteGpo(low, deadline);
		if (error.ok()) error = await_ack(false, &observed);
	}
	// Deselect even after a failure, unless the shell itself is unreachable.
	const Error deselect = WriteGpo(original & ~kOwned, deadline);
	if (error.ok()) error = deselect;
	if (!error.ok()) return error;
	if (output) *output = std::move(response);
	return {};
}

Error De25MisterShellSpi::ReadWide(bool* wide, std::uint64_t deadline)
{
	// Main_MiSTer's fpga_get_fio_size: GPI bit 16 once the core is selected.
	// GPI shows the magic until gp_out[31] has crossed; the magic's own
	// version bits read 1, so wait for a word that is not the magic.
	for (;;) {
		std::uint32_t gpi = 0;
		Error error = mmio_.Read32(FesMisterShellGpiOffset, &gpi);
		if (!error.ok()) return error;
		if (gpi != FesMisterShellCoreMagic &&
			(gpi & FesMisterShellGpVersionMask) >> FesMisterShellGpVersionShift == FesMisterShellGpVersion) {
			*wide = gpi & FesMisterShellGpWideMask;
			return {};
		}
		if (clock_.NowMs() >= deadline)
			return {ErrorCode::core_mismatch, "MiSTer core did not leave its signature", "identity"};
	}
}

Error De25MisterShellSpi::SetRun(bool run, std::uint64_t deadline)
{
	Error error = Expired(deadline);
	if (error.ok()) error = mmio_.Write32(FesMisterShellControlOffset, run ? FesMisterShellControlRun : 0);
	std::uint32_t control = 0;
	if (error.ok()) error = mmio_.Read32(FesMisterShellControlOffset, &control);
	if (error.ok() && (control & FesMisterShellControlRun) != (run ? FesMisterShellControlRun : 0))
		error = {ErrorCode::io_failed, "MiSTer shell RUN did not take", "transport"};
	return error;
}

Error De25MisterShellSpi::WaitVideoReady(std::uint64_t deadline)
{
	for (;;) {
		std::uint32_t status = 0;
		Error error = mmio_.Read32(FesMisterShellStatusOffset, &status);
		if (!error.ok()) return error;
		if (status & FesMisterShellStatusFault)
			return {ErrorCode::io_failed, "MiSTer shell reports a fault", "video"};
		if (status & FesMisterShellStatusVideoReady) return {};
		if (clock_.NowMs() >= deadline)
			return {ErrorCode::io_failed, "MiSTer shell video did not become ready", "video"};
	}
}

Error De25MisterShellSpi::ReadUart(std::size_t max_bytes, std::string* bytes, bool* overflow)
{
	*overflow = false;
	if (minor_ < 2) return {};
	for (std::size_t count = 0; count < max_bytes; ++count) {
		std::uint32_t word = 0;
		Error error = mmio_.Read32(FesMisterShellUartOffset, &word);
		if (!error.ok()) return error;
		if (word & ~(FesMisterShellUartValid | FesMisterShellUartOverflow | FesMisterShellUartDataMask))
			return {ErrorCode::io_failed, "MiSTer shell UART word has unknown bits", "transport"};
		if (!(word & FesMisterShellUartValid)) break;
		*overflow = *overflow || (word & FesMisterShellUartOverflow);
		bytes->push_back(static_cast<char>(word & FesMisterShellUartDataMask));
	}
	return {};
}

std::string MisterConfigString(const std::vector<std::uint16_t>& words)
{
	std::string config;
	for (std::size_t index = 1; index < words.size(); ++index) {
		const char byte = static_cast<char>(words[index] & 0xffu);
		if (!byte) break;
		config.push_back(byte);
	}
	return config;
}

std::string MisterCoreName(const std::string& config)
{
	return config.substr(0, config.find(';'));
}

namespace {
std::vector<std::string> ConfigFields(const std::string& config)
{
	std::vector<std::string> fields;
	std::size_t start = 0;
	for (;;) {
		const std::size_t end = config.find(';', start);
		fields.push_back(config.substr(start, end == std::string::npos ? std::string::npos : end - start));
		if (end == std::string::npos) return fields;
		start = end + 1;
	}
}

// One status-bit name: 0-9, then A-V for 10 to 31.
int StatusBit(char name)
{
	if (name >= '0' && name <= '9') return name - '0';
	if (name >= 'A' && name <= 'V') return name - 'A' + 10;
	return -1;
}
} // namespace

bool MisterFirstFileEntry(const std::string& config, std::uint32_t hide_mask, MisterFileEntry* found)
{
	// Main_MiSTer's menu (menu.cpp) starts at the third field: the first is
	// the core's name and the second its own options.
	const std::vector<std::string> fields = ConfigFields(config);
	// Each page counts its own visible entries: P<n>... is on page n, and
	// P<n>, is the first page's link to it.
	unsigned positions[10] = {};
	for (std::size_t index = 2; index < fields.size(); ++index) {
		std::string entry = fields[index];
		if (entry == "DIP" || entry.compare(0, 7, "DEFMRA,") == 0) continue;
		bool hidden = false;
		while (entry.size() > 2 && (entry[0] == 'H' || entry[0] == 'h' || entry[0] == 'D' || entry[0] == 'd')) {
			const int bit = StatusBit(entry[1]);
			const bool set = bit >= 0 && (hide_mask >> bit) & 1u;
			if (entry[0] == 'H') hidden = hidden || set;
			if (entry[0] == 'h') hidden = hidden || !set;
			entry.erase(0, 2);
		}
		unsigned page = 0;
		if (entry.size() > 2 && entry[0] == 'P' && entry[1] >= '1' && entry[1] <= '9' && entry[2] != ',') {
			page = unsigned(entry[1] - '0');
			entry.erase(0, 2);
		}
		if (hidden || entry.empty() || entry[0] < 'A' || entry[0] == 'f') continue;
		unsigned& position = positions[page];
		if (entry[0] == 'F') {
			std::size_t at = 1;
			if (at < entry.size() && entry[at] == 'S') ++at;
			if (at < entry.size() && entry[at] == 'C') ++at;
			const bool digit = at < entry.size() && entry[at] >= '0' && entry[at] <= '9';
			const std::size_t comma = entry.find(',');
			if (comma == std::string::npos) return false;
			std::string extension = entry.substr(comma + 1, 3);
			extension.erase(extension.find_last_not_of(' ') + 1);
			if (extension.empty() || extension.find_first_of("*?,") != std::string::npos) return false;
			found->slot = static_cast<std::uint8_t>(digit ? entry[at] - '0' : position + 1);
			found->extension = extension;
			return found->slot < 64;
		}
		++position;
	}
	return false;
}

std::vector<std::pair<std::uint16_t, std::uint32_t>> MisterJoystickMap(const std::string& config)
{
	std::vector<std::pair<std::uint16_t, std::uint32_t>> map = {{kMisterShellPadRight, 1u << 0},
		{kMisterShellPadLeft, 1u << 1}, {kMisterShellPadDown, 1u << 2}, {kMisterShellPadUp, 1u << 3}};
	static const struct { const char* name; std::uint16_t bit; } pad[] = {{"a", kMisterShellPadA},
		{"b", kMisterShellPadB}, {"x", kMisterShellPadX}, {"y", kMisterShellPadY}, {"l", kMisterShellPadL},
		{"r", kMisterShellPadR}, {"select", kMisterShellPadSelect}, {"start", kMisterShellPadStart}};
	auto field = [&](const char* prefix) {
		for (std::size_t start = 0; start <= config.size();) {
			std::size_t end = config.find(';', start);
			if (end == std::string::npos) end = config.size();
			const std::string item = config.substr(start, end - start);
			if (item.compare(0, std::strlen(prefix), prefix) == 0) return item.substr(std::strlen(prefix));
			start = end + 1;
		}
		return std::string();
	};
	std::string names = field("jn,");
	if (names.empty()) names = field("J1,");
	if (names.empty()) names = field("J,");
	std::uint32_t joystick_bit = 1u << 4;
	for (std::size_t start = 0; start <= names.size() && joystick_bit; joystick_bit <<= 1) {
		std::size_t end = names.find(',', start);
		if (end == std::string::npos) end = names.size();
		std::string name = names.substr(start, std::min(end, names.find('|', start)) - start);
		for (char& c : name) c = char(std::tolower(static_cast<unsigned char>(c)));
		for (const auto& entry : pad) {
			// A pad button drives one core button: the first that names it.
			const bool used = std::any_of(map.begin(), map.end(),
				[&](const auto& m) { return m.first == entry.bit; });
			if (name == entry.name && !used) map.push_back({entry.bit, joystick_bit});
		}
		if (end == names.size()) break;
		start = end + 1;
	}
	return map;
}

void De25MisterShellCoreDriver::BeginSession()
{
	std::lock_guard<std::mutex> lock(mutex_);
	shell_seen_ = identified_ = wide_ = false;
	config_.clear();
	joystick_.clear();
	uart_line_.clear();
	uart_skip_ = false;
	if (display_) display_->BeginSession();
}

Error De25MisterShellCoreDriver::Status(bool reset, std::uint64_t deadline)
{
	// Upstream's 128-bit status; bit 0 is the core's reset.
	return shell_.Exchange(kUserIoTarget, {0x1e, std::uint16_t(reset), 0, 0, 0, 0, 0, 0, 0},
		nullptr, deadline);
}

Error De25MisterShellCoreDriver::WaitVideoReady(std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	return identified_ ? shell_.WaitVideoReady(deadline) : Unidentified();
}

CoreDriverResult De25MisterShellCoreDriver::Identify(const CoreDriverContext& context, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	shell_seen_ = identified_ = wide_ = false;
	config_.clear();
	if (!context.descriptor || context.descriptor->abi.id != FesMisterShellABIID)
		return {{ErrorCode::unsupported_abi, "MiSTer shell driver selected for another contract", "compatibility"}, false, {}};
	Error error = shell_.Identify(context.descriptor->abi.minor, deadline);
	if (!error.ok()) return {error, false, {}};
	// The shell is proven: holding the core in reset is always safe now.
	shell_seen_ = true;
	error = shell_.SetRun(false, deadline);
	if (error.ok()) error = shell_.SynchronizeCore(deadline);
	if (error.ok()) error = shell_.ReadWide(&wide_, deadline);
	std::vector<std::uint16_t> request(1 + kConfigBytes), response;
	request[0] = 0x14;
	if (error.ok()) error = shell_.Exchange(kUserIoTarget, request, &response, deadline);
	if (!error.ok()) return {error, true, {}, true};
	config_ = MisterConfigString(response);
	joystick_ = MisterJoystickMap(config_);
	if (MisterCoreName(config_).empty())
		return {{ErrorCode::core_mismatch, "MiSTer core has no configuration string", "identity"}, true, {}, true};
	error = Status(true, deadline);
	identified_ = error.ok();
	return {error, true, context.descriptor->core.id, true};
}

CoreDriverResult De25MisterShellCoreDriver::Quiesce(const CoreDriverContext&, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!shell_seen_) return {Unidentified(), false, {}};
	return {shell_.SetRun(false, deadline), true, {}};
}

CoreDriverResult De25MisterShellCoreDriver::NeutralizeButtons(const CoreDriverContext& context, std::uint64_t deadline)
{
	return SetButtons(context, 0, deadline);
}

CoreDriverResult De25MisterShellCoreDriver::SetButtons(const CoreDriverContext&, std::uint16_t map, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return {Unidentified(), false, {}};
	std::uint32_t joystick = 0;
	for (const auto& entry : joystick_)
		if (map & entry.first) joystick |= entry.second;
	// Upstream's joystick 0: the low word, then the high word.
	return {shell_.Exchange(kUserIoTarget, {0x02, std::uint16_t(joystick), std::uint16_t(joystick >> 16)},
		nullptr, deadline), true, {}};
}

void De25MisterShellCoreDriver::EndUartLine(bool overflow, std::vector<ConsoleLine>* lines)
{
	ConsoleLine line;
	for (const char byte : uart_line_)
		line.text.push_back(byte >= 0x20 && byte < 0x7f ? byte : '?');
	line.overflow = overflow;
	lines->push_back(std::move(line));
	uart_line_.clear();
}

Error De25MisterShellCoreDriver::ServiceConsole(std::uint64_t, std::vector<ConsoleLine>* lines)
{
	std::unique_lock<std::mutex> lock(mutex_, std::try_to_lock);
	if (!lock.owns_lock() || !identified_) return {};
	std::string bytes;
	bool overflow = false;
	Error error = shell_.ReadUart(kUartStepBytes, &bytes, &overflow);
	// The FIFO keeps the oldest bytes and drops the newest, so a loss sits
	// after the bytes just read. Finish those first, then cut the line they
	// left open. Bytes until the next newline are the tail past the gap and
	// must not join it. A loss with nothing open is not an empty line.
	for (const char byte : bytes) {
		if (uart_skip_) {
			if (byte == '\n') uart_skip_ = false;
			continue;
		}
		if (byte == '\r') continue;
		if (byte == '\n') { EndUartLine(false, lines); continue; }
		uart_line_.push_back(byte);
		if (uart_line_.size() == kUartLineBytes) EndUartLine(false, lines);
	}
	if (overflow) {
		if (!uart_line_.empty()) EndUartLine(true, lines);
		uart_skip_ = true;
	}
	return error;
}

Error De25MisterShellCoreDriver::LoadMedia(const std::vector<std::uint8_t>& bytes, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (bytes.empty()) return {ErrorCode::invalid_request, "empty MiSTer core file", "request"};
	// Main_MiSTer reads the mask before it draws the menu (UIO_GET_OSDMASK).
	std::vector<std::uint16_t> mask;
	Error error = shell_.Exchange(kUserIoTarget, {0x2e, 0}, &mask, deadline);
	if (!error.ok()) return error;
	MisterFileEntry entry;
	if (!MisterFirstFileEntry(config_, mask.size() > 1 ? mask[1] : 0, &entry))
		return {ErrorCode::unsupported_interface, "MiSTer core offers no file to load", "request"};
	// user_io_file_tx: the index is the extension's position (the first, 0)
	// above the slot, then the name's extension with its dot, upper case.
	const std::string name = "." + entry.extension;
	auto letter = [&](std::size_t at) {
		return std::uint16_t(at < name.size() ? std::toupper(static_cast<unsigned char>(name[at])) : 0);
	};
	error = shell_.Exchange(kFileIoTarget, {0x55, entry.slot}, nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget,
		{std::uint16_t(0x56), std::uint16_t(letter(0) << 8 | letter(1)), std::uint16_t(letter(2) << 8 | letter(3))},
		nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < bytes.size();) {
		const std::size_t end = std::min(bytes.size(), offset + 4096);
		std::vector<std::uint16_t> words{0x54};
		words.reserve(1 + (end - offset + 1) / (wide_ ? 2 : 1));
		while (offset < end) {
			std::uint16_t word = bytes[offset++];
			if (wide_ && offset < end) word |= std::uint16_t(bytes[offset++]) << 8;
			words.push_back(word);
		}
		error = shell_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	// End the download even after a failed word, so the core leaves it.
	const Error ended = shell_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

CoreDriverResult De25MisterShellCoreDriver::Start(const CoreDriverContext&, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return {Unidentified(), false, {}};
	Error error = shell_.SetRun(true, deadline);
	if (error.ok()) error = Status(false, deadline);
	CoreDriverResult result{error, true, {}};
	result.execution_may_have_run = true;
	return result;
}

} } // namespace mister::native
