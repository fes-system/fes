// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/de25_mister_shell.hpp"
#include "native/de25_core_contract.hpp"
#include "native/diagnostic.hpp"
#include "native/fes_gp.hpp"
#include "native/mister_arcade.hpp"
#include "native/mister_n64.hpp"
#include "native/mister_neogeo.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <bitset>
#include <cctype>
#include <cerrno>
#include <chrono>
#include <cstdio>
#include <cstring>
#include <fcntl.h>
#include <initializer_list>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <utility>

namespace mister { namespace native {
namespace {
using namespace generated;

constexpr std::uint32_t kOwned = FesMisterShellGpStrobeMask | FesMisterShellGpFileSelectMask |
	FesMisterShellGpOsdSelectMask | FesMisterShellGpUserSelectMask | FesMisterShellGpDataMask;
// The longest configuration string the driver reads, in bytes.
constexpr std::size_t kConfigBytes = 4096;
// The bytes of a file one 0x54 command carries. A burst (1.6) waits for its
// last bank to drain before the next command, so long commands keep both
// banks busy; hps_io counts addresses across commands either way.
constexpr std::size_t kFileCommandBytes = 1u << 20;
// A core.uart event carries at most this many bytes of one line.
constexpr std::size_t kUartLineBytes = 160;
// The shell's UART FIFO holds 256 bytes; one service step drains it.
constexpr std::size_t kUartStepBytes = 256;
// hps_io reports no end of a save. A core asks for the next sector within
// microseconds of the last, so a pause this long is one.
constexpr std::uint64_t kSaveQuietMs = 50;

Error Deadline() { return {ErrorCode::io_failed, "deadline exceeded", "transport"}; }
// A stalled wait names what it waited for and the last word it read, so a kit
// log tells a stopped core clock (GPO not taken) from a lost ack.
Error Stalled(const std::string& wait, const char* reg, std::uint32_t value)
{
	char text[24];
	std::snprintf(text, sizeof(text), "%s 0x%08x", reg, value);
	return {ErrorCode::io_failed, "deadline exceeded: " + wait + ", " + text, "transport"};
}
Error Unidentified() { return {ErrorCode::core_mismatch, "MiSTer shell core is not identified", "identity"}; }
bool CaseEqual(const std::string& a, const char* b)
{
	const std::size_t length = std::strlen(b);
	return a.size() == length && std::equal(a.begin(), a.end(), b, [](char x, char y) {
		return std::toupper(static_cast<unsigned char>(x)) == std::toupper(static_cast<unsigned char>(y));
	});
}
} // namespace

Error De25MisterShellMmio::Read32(std::uint32_t offset, std::uint32_t* value)
{
	if (!value || (offset & 3u) || offset > FesMisterShellAudioCapPopOffset)
		return {ErrorCode::io_failed, "outside MiSTer shell registers", "transport"};
	__sync_synchronize();
	Error error = physical_.Read32(De25MisterShellCpuBase + offset, value);
	__sync_synchronize();
	return error;
}

Error De25MisterShellMmio::Write32(std::uint32_t offset, std::uint32_t value)
{
	if (offset != FesMisterShellControlOffset && offset != FesMisterShellGpoOffset &&
		offset != FesMisterShellDisplayOffset && offset != FesMisterShellFaultOffset &&
		offset != FesMisterShellFileDataOffset && offset != FesMisterShellFileCommitOffset &&
		offset != FesMisterShellAudioCapCsrOffset)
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
		if (clock_.NowMs() >= deadline) return Stalled("the core has not taken the last GPO word", "GPO", gpo_);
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
	// From 1.6 a file transfer's data words go through the shell's burst.
	return Transfer(target, request, output, minor_ >= 6 && target == kFileIoTarget && !output &&
		request.size() > 1 && request[0] == 0x54, deadline);
}

Error De25MisterShellSpi::WriteSectorBurst(const std::vector<std::uint16_t>& request, std::uint64_t deadline)
{
	// From 1.11 the shell strobes a bank into the user target too.
	return Transfer(kUserIoTarget, request, nullptr, minor_ >= 11 && request.size() > 1, deadline);
}

Error De25MisterShellSpi::SetOsd(bool open, std::uint64_t deadline)
{
	return Exchange(kOsdTarget, {std::uint16_t(open ? 0x41 : 0x40)}, nullptr, deadline);
}

Error De25MisterShellSpi::Transfer(std::uint8_t target,
	const std::vector<std::uint16_t>& request, std::vector<std::uint16_t>* output,
	bool burst, std::uint64_t deadline)
{
	if (request.empty()) return {ErrorCode::io_failed, "empty GP request", "transport"};
	std::uint32_t select = 0;
	if (target == kFileIoTarget) select = FesMisterShellGpFileSelectMask;
	else if (target == kUserIoTarget) select = FesMisterShellGpUserSelectMask;
	else if (target == kOsdTarget && HasOsd()) select = FesMisterShellGpOsdSelectMask;
	else return {ErrorCode::unsupported_protocol, "unknown GP target", "transport"};
	// A burst sends the command word over GP, then the data words in banks the
	// shell strobes into hps_io itself, with the target held selected.
	if (minor_ >= 6) {
		// A burst left pending (its transfer failed) would strobe stale words
		// into the next file command; only a new image clears it.
		std::uint32_t status = 0;
		Error error = mmio_.Read32(FesMisterShellStatusOffset, &status);
		if (!error.ok()) return error;
		if (status & FesMisterShellStatusFileBusy)
			return {ErrorCode::io_failed, "MiSTer shell file burst still pending", "transport"};
	}
	const std::uint32_t original = gpo_;
	const std::uint32_t selected = (original & ~kOwned) | select;
	Error error = WriteGpo(selected, deadline);
	std::vector<std::uint16_t> response;
	if (output) response.reserve(request.size());
	auto await_ack = [&](bool high, std::uint32_t* observed) -> Error {
		for (;;) {
			Error result = mmio_.Read32(FesMisterShellGpiOffset, observed);
			if (!result.ok() || bool(*observed & FesMisterShellGpAckMask) == high) return result;
			if (clock_.NowMs() >= deadline)
				return Stalled(high ? "the core has not acknowledged a word" : "the core has not dropped its acknowledge",
					"GPI", *observed);
		}
	};
	for (std::size_t index = 0; error.ok() && index < (burst ? 1 : request.size()); ++index) {
		const std::uint32_t low = selected | request[index];
		error = WriteGpo(low | FesMisterShellGpStrobeMask, deadline);
		std::uint32_t observed = 0;
		if (error.ok()) error = await_ack(true, &observed);
		if (error.ok() && output) response.push_back(static_cast<std::uint16_t>(observed));
		if (error.ok()) error = WriteGpo(low, deadline);
		if (error.ok()) error = await_ack(false, &observed);
	}
	if (error.ok() && burst) error = Burst(request.data() + 1, request.size() - 1, deadline);
	// Deselect even after a failure, unless the shell itself is unreachable.
	const Error deselect = WriteGpo(original & ~kOwned, deadline);
	if (error.ok()) error = deselect;
	if (!error.ok()) return error;
	if (output) *output = std::move(response);
	return {};
}

Error De25MisterShellSpi::Burst(const std::uint16_t* words, std::size_t count, std::uint64_t deadline)
{
	auto wait_status = [&](std::uint32_t bit, bool set, const char* wait) -> Error {
		for (;;) {
			std::uint32_t status = 0;
			Error error = mmio_.Read32(FesMisterShellStatusOffset, &status);
			if (!error.ok() || bool(status & bit) == set) return error;
			if (clock_.NowMs() >= deadline) return Stalled(wait, "STATUS", status);
		}
	};
	Error error;
	for (std::size_t at = 0; error.ok() && at < count;) {
		// One bank fills while the other drains.
		error = wait_status(FesMisterShellStatusFileReady, true, "no file bank came free");
		const std::size_t n = std::min<std::size_t>(count - at, FesMisterShellFileBankWords);
		for (std::size_t i = 0; error.ok() && i < n; i += 2) {
			const std::uint32_t high = i + 1 < n ? words[at + i + 1] : 0;
			error = mmio_.Write32(FesMisterShellFileDataOffset, words[at + i] | high << 16);
		}
		if (error.ok()) error = mmio_.Write32(FesMisterShellFileCommitOffset, std::uint32_t(n));
		at += n;
	}
	if (error.ok()) error = wait_status(FesMisterShellStatusFileBusy, false, "the core has not taken the file bank");
	std::uint32_t fault = 0;
	if (error.ok()) error = mmio_.Read32(FesMisterShellFaultOffset, &fault);
	if (error.ok() && (fault & FesMisterShellFaultFile))
		return {ErrorCode::io_failed, "MiSTer shell refused file burst data", "transport"};
	return error;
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

Error De25MisterShellSpi::SdramChips(unsigned* chips)
{
	*chips = 1;
	if (minor_ < 7) return {};
	std::uint32_t status = 0;
	const Error error = mmio_.Read32(FesMisterShellStatusOffset, &status);
	if (error.ok() && (status & FesMisterShellStatusSdramTwoChips)) *chips = 2;
	return error;
}

Error De25MisterShellSpi::PictureShape(std::uint16_t* arx, std::uint16_t* ary, std::uint8_t* rotation)
{
	if (!HasPictureShape())
		return {ErrorCode::unsupported_interface, "MiSTer shell image reports no picture shape", "menu"};
	std::uint32_t shape = 0;
	const Error error = mmio_.Read32(FesMisterShellAspectOffset, &shape);
	if (!error.ok()) return error;
	*arx = static_cast<std::uint16_t>((shape >> 16) & 0x1fffu);
	*ary = static_cast<std::uint16_t>(shape & 0x1fffu);
	*rotation = static_cast<std::uint8_t>((shape >> 29) & 3u);
	return {};
}

Hardware::AudioCaptureFifoRead De25MisterShellSpi::ReadAudioCaptureFifo(
	std::int16_t* stereo_out, std::size_t max_frames, std::size_t* frames_read, bool clear_first)
{
	if (frames_read) *frames_read = 0;
	if (!stereo_out || max_frames == 0 || !frames_read || minor_ < 10u)
		return Hardware::AudioCaptureFifoRead::unavailable;
	std::uint32_t csr = 0;
	if (!mmio_.Read32(FesMisterShellAudioCapCsrOffset, &csr).ok() ||
		(csr >> 16) != FesMisterShellAudioCapMagic)
		return Hardware::AudioCaptureFifoRead::unavailable;
	if (clear_first) {
		if (!mmio_.Write32(FesMisterShellAudioCapCsrOffset, FesMisterShellAudioCapClear).ok())
			return Hardware::AudioCaptureFifoRead::unavailable;
		if (!mmio_.Read32(FesMisterShellAudioCapCsrOffset, &csr).ok() ||
			(csr >> 16) != FesMisterShellAudioCapMagic)
			return Hardware::AudioCaptureFifoRead::unavailable;
	}
	const std::size_t level = static_cast<std::size_t>(csr & FesMisterShellAudioCapLevelMask);
	const std::size_t count = std::min(level, max_frames);
	std::size_t got = 0;
	for (; got < count; ++got) {
		std::uint32_t word = 0;
		if (!mmio_.Read32(FesMisterShellAudioCapPopOffset, &word).ok()) break;
		stereo_out[got * 2] = static_cast<std::int16_t>(word >> 16);
		stereo_out[got * 2 + 1] = static_cast<std::int16_t>(word & 0xffffu);
	}
	*frames_read = got;
	// The FIFO drops new samples once full, so the loss follows what it held.
	if (got == level && (csr & FesMisterShellAudioCapOverflow) &&
		mmio_.Write32(FesMisterShellAudioCapCsrOffset, FesMisterShellAudioCapClear).ok())
		return Hardware::AudioCaptureFifoRead::overflowed;
	return Hardware::AudioCaptureFifoRead::ok;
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

namespace {
// Main_MiSTer support/snes/snes.cpp (GPL-3.0), its ROM file path.
enum SnesHeaderField : std::uint32_t {
	kSnesMapper = 0x15, kSnesRomType = 0x16, kSnesRomSize = 0x17, kSnesRamSize = 0x18, kSnesRegion = 0x19,
	kSnesCompany = 0x1a, kSnesComplement = 0x1c, kSnesChecksum = 0x1e, kSnesResetVector = 0x3c,
};

int SnesHeaderScore(const std::uint8_t* data, std::uint32_t size, std::uint32_t addr)
{
	if (size < addr + 64) return 0;
	const auto word = [&](std::uint32_t at) { return unsigned(data[addr + at] | data[addr + at + 1] << 8); };
	const unsigned reset = word(kSnesResetVector), checksum = word(kSnesChecksum), complement = word(kSnesComplement);
	if (reset < 0x8000) return 0;
	// The first opcode run after reset says how likely this header is real.
	const std::uint8_t op = data[(addr & ~0x7fffu) | (reset & 0x7fff)];
	const auto any = [op](std::initializer_list<std::uint8_t> ops) { return std::find(ops.begin(), ops.end(), op) != ops.end(); };
	int score = 0;
	if (any({0x78, 0x18, 0x38, 0x9c, 0x4c, 0x5c})) score += 8;
	if (any({0xc2, 0xe2, 0xad, 0xae, 0xac, 0xaf, 0xa9, 0xa2, 0xa0, 0x20, 0x22})) score += 4;
	if (any({0x40, 0x60, 0x6b, 0xcd, 0xec, 0xcc})) score -= 4;
	if (any({0x00, 0x02, 0xdb, 0x42, 0xff})) score -= 8;
	if (checksum + complement == 0xffff && checksum && complement) score += 4;
	const std::uint8_t mapper = data[addr + kSnesMapper] & ~0x10;
	if ((addr == 0x7fc0 && mapper == 0x20) || (addr == 0xffc0 && mapper == 0x21) ||
		(addr == 0x7fc0 && mapper == 0x22) || (addr == 0x40ffc0 && mapper == 0x25)) score += 2;
	if (data[addr + kSnesCompany] == 0x33) score += 2;
	score += (data[addr + kSnesRomType] < 0x08) + (data[addr + kSnesRomSize] < 0x10) +
		(data[addr + kSnesRamSize] < 0x08) + (data[addr + kSnesRegion] < 14);
	return std::max(score, 0);
}

std::uint32_t SnesHeaderAddress(const std::uint8_t* data, std::uint32_t size)
{
	const int lo = SnesHeaderScore(data, size, 0x7fc0), hi = SnesHeaderScore(data, size, 0xffc0);
	int ex = SnesHeaderScore(data, size, 0x40ffc0);
	if (ex) ex += 4;
	if (lo >= hi && lo >= ex) return lo ? 0x7fc0 : 0;
	if (hi >= ex) return hi ? 0xffc0 : 0;
	return ex ? 0x40ffc0 : 0;
}

constexpr std::uint8_t kSnesCc92[32] = {
	0x00, 0x08, 0x22, 0x02, 0x1C, 0x00, 0x10, 0x00, 0x08, 0x65, 0x80, 0x84, 0x20, 0x00, 0x22, 0x25,
	0x00, 0x83, 0x0C, 0x80, 0x10, 0x00, 0x00, 0xA0, 0x80, 0x01, 0x80, 0x80, 0x00, 0x01, 0x02, 0x2D};
constexpr std::uint8_t kSnesPf94_10k[32] = {
	0xC9, 0x80, 0x80, 0x44, 0x15, 0x00, 0x62, 0x09, 0x29, 0xA0, 0x52, 0x70, 0x50, 0x12, 0x05, 0x35,
	0x31, 0x63, 0xC0, 0x22, 0x01, 0x80, 0xC2, 0x3A, 0x6C, 0xB0, 0xE8, 0x4A, 0x11, 0x20, 0xC0, 0xF8};
constexpr std::uint8_t kSnesPf94_1m[64] = {
	0x50, 0x52, 0x45, 0x48, 0x49, 0x53, 0x54, 0x4F, 0x52, 0x49, 0x4B, 0x20, 0x4D, 0x41, 0x4E, 0x20,
	0x20, 0x20, 0x20, 0x20, 0x20, 0x30, 0x00, 0x0A, 0x00, 0x01, 0x33, 0x00, 0xFF, 0xFF, 0x00, 0x00,
	0xFF, 0xFF, 0xFF, 0xFF, 0x2B, 0x80, 0x2B, 0x80, 0x2B, 0x80, 0xFE, 0x91, 0x2B, 0x80, 0xA4, 0xF7,
	0xFF, 0xFF, 0xFF, 0xFF, 0x2B, 0x80, 0x2B, 0x80, 0x2B, 0x80, 0x75, 0xF7, 0x00, 0x80, 0xA4, 0xF7};

void SnesHeader(const std::uint8_t* buf, std::uint32_t size, std::uint8_t* hdr)
{
	const auto put32 = [hdr](std::size_t at, std::uint32_t value) {
		for (int i = 0; i < 4; ++i) hdr[at + i] = std::uint8_t(value >> (8 * i));
	};
	const auto at = [&](std::uint32_t offset, const void* text, std::size_t length) {
		return offset + length <= size && !std::memcmp(buf + offset, text, length);
	};
	put32(8, size);
	std::uint32_t addr = SnesHeaderAddress(buf, size);
	const bool bsx_bios = at(0x7fc0, "Satellaview BS-X     ", 21);
	bool sufami_bios = false, sufami_base = false, sufami_turbo = false;
	if (at(0, "BANDAI SFC-ADX", 14)) {
		for (std::uint32_t offset = 0; offset < size; offset += 1u << 20) {
			if (!at(offset, "BANDAI SFC-ADX", 14)) continue;
			if (at(offset + 0x10, "SFC-ADX BACKUP", 14)) {
				sufami_bios = true;
			} else {
				if (!sufami_base) addr = offset;
				sufami_turbo = sufami_base;
				sufami_base = true;
			}
		}
	}
	const bool cc92 = at(0x7fc0, kSnesCc92, sizeof kSnesCc92);
	const bool pf94 = at(0x7fc0, kSnesPf94_10k, sizeof kSnesPf94_10k) || at(0x7fc0, kSnesPf94_1m, sizeof kSnesPf94_1m);
	if (addr && addr + 64 <= size) {
		const auto field = [&](std::uint32_t offset) { return buf[addr + offset]; };
		std::uint8_t ramsz = field(kSnesRamSize);
		if (ramsz >= 9) ramsz = 0;
		std::uint8_t romsz = 15;
		std::uint32_t bits = size - 1;
		if (!(bits & 0xff000000))
			while (!(bits & 0x1000000)) { --romsz; bits <<= 1; }
		const std::uint8_t mapper = field(kSnesMapper), type = field(kSnesRomType), company = field(kSnesCompany);
		const auto id = [&](std::uint32_t back) { return buf[addr - back]; };
		const bool bsx_slot = addr >= 14 && id(14) == 'Z' && id(11) == 'J' && std::isalnum(id(13)) &&
			!std::islower(id(13)) && (company == 0x33 || (id(10) == 0 && id(4) == 0));
		hdr[1] = addr == 0xffc0 ? 1 : addr == 0x40ffc0 ? 2 : bsx_slot ? 3 : 0;
		if (bsx_bios) {
			hdr[1] = 0x30;
		} else if (sufami_base) {
			static constexpr std::uint8_t rom_sizes[9] = {0, 7, 8, 9, 9, 10, 10, 10, 10};
			static constexpr std::uint8_t ram_sizes[5] = {0, 1, 2, 3, 3};
			hdr[1] = 0x20 | (sufami_turbo ? 8 : 0) | (sufami_bios ? 4 : 0);
			romsz = field(0x36) >= 8 ? rom_sizes[8] : rom_sizes[field(0x36) & 0x0f];
			ramsz = field(0x37) >= 4 ? ram_sizes[4] : ram_sizes[field(0x37) & 0x07];
		} else if (cc92) {
			hdr[1] = 0xe4;
			ramsz = 3;
		} else if (pf94) {
			hdr[1] = 0xf4;
			ramsz = 3;
		} else {
			if (mapper == 0x20 && type == 0x03) hdr[1] |= 0x84;                          // DSP1
			else if (mapper == 0x21 && type == 0x03) hdr[1] |= 0x80;                     // DSP1B
			else if (mapper == 0x30 && type == 0x05 && company != 0xb2) hdr[1] |= 0x80;  // DSP1B
			else if (mapper == 0x31 && (type == 0x03 || type == 0x05)) hdr[1] |= 0x80;   // DSP1B
			else if (mapper == 0x20 && type == 0x05) hdr[1] |= 0x90;                     // DSP2
			else if (mapper == 0x30 && type == 0x05 && company == 0xb2) hdr[1] |= 0xa0;  // DSP3
			else if (mapper == 0x30 && type == 0x03) hdr[1] |= 0xb0;                     // DSP4
			else if (mapper == 0x30 && type == 0xf6) {                                    // ST010, ST011
				hdr[1] |= 0x88;
				ramsz = 1;
				if (field(kSnesRomSize) < 10) hdr[1] |= 0x20;
			}
			else if (mapper == 0x30 && type == 0x25) hdr[1] |= 0xc0;                     // OBC1
			if (mapper == 0x3a && (type == 0xf5 || type == 0xf9)) hdr[1] |= 0xd0 | (type == 0xf9 ? 8 : 0);  // SPC7110
			if (mapper == 0x35 && type == 0x55) hdr[1] |= 0x08;                          // S-RTC
			if (mapper == 0x20 && type == 0xf3) hdr[1] |= 0x40;                          // CX4
			if (mapper == 0x32 && (type == 0x43 || type == 0x45) && romsz < 14) hdr[1] |= 0x50;  // S-DD1
			if (mapper == 0x23 && type >= 0x32 && type <= 0x35) hdr[1] |= 0x60;          // SA-1
			if (mapper == 0x20 && (type == 0x13 || type == 0x14 || type == 0x15 || type == 0x1a)) {  // Super FX
				ramsz = addr >= 3 ? id(3) : 0;
				if (ramsz == 0xff) ramsz = 5;
				if (ramsz > 6) ramsz = 6;
				hdr[1] |= 0x70;
			}
		}
		const std::uint8_t region = field(kSnesRegion);
		if (((region >= 0x02 && region <= 0x0c) || region == 0x11) && !sufami_base && !cc92 && !pf94) hdr[3] |= 1;
		hdr[0] = std::uint8_t(ramsz << 4 | romsz);
	}
	put32(4, addr);
}

std::uint32_t SnesMirror(std::uint32_t addr, std::uint32_t size)
{
	std::uint32_t base = 0, mask = 1;
	while (mask < size) mask <<= 1;
	while (addr >= size) {
		while (mask && !(addr & mask)) mask >>= 1;
		if (!mask) return addr % size;
		addr -= mask;
		if (size > mask) {
			size -= mask;
			base += mask;
		}
		mask >>= 1;
	}
	return base + addr;
}
} // namespace

Error ReadBoundMisterMedia(const std::string& path, std::uint32_t size, std::uint32_t maximum,
	Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* stream)
{
	auto refused = [](const char* message) {
		return Error{ErrorCode::invalid_request, std::string("MiSTer launch: ") + message, "request"};
	};
	if (path.empty() || path[0] != '/' || path.find('\0') != std::string::npos || size == 0 || size > maximum)
		return refused("invalid bound stream");
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0) return refused("bound stream cannot be opened");
	struct stat file{};
	if (fstat(fd, &file) != 0 || !S_ISREG(file.st_mode) || file.st_size != size) {
		close(fd);
		return refused("bound stream size does not match request");
	}
	stream->assign(size, 0);
	constexpr std::size_t kBlock = 128u << 10;
	for (std::size_t offset = 0; offset < size;) {
		if (clock.NowMs() >= deadline) {
			close(fd);
			return {ErrorCode::io_failed, "MiSTer launch: bound stream read timed out", "request"};
		}
		const auto read_count = pread(fd, stream->data() + offset, std::min<std::size_t>(kBlock, size - offset), offset);
		if (read_count < 0 && errno == EINTR) continue;
		if (read_count <= 0) {
			close(fd);
			return refused("bound stream read failed");
		}
		offset += read_count;
	}
	close(fd);
	return {};
}

Error MisterBootPlan(const std::vector<std::uint8_t>& stream, MisterBootLoad* load)
{
	static constexpr char kMagic[8] = {'F', 'E', 'S', 'B', 'O', 'O', 'T', '1'};
	constexpr std::size_t kMaximumRoms = 4;
	*load = {};
	if (stream.size() < sizeof kMagic || std::memcmp(stream.data(), kMagic, sizeof kMagic) != 0) return {};
	auto le32 = [&](std::size_t at) {
		return std::uint32_t(stream[at]) | std::uint32_t(stream[at + 1]) << 8 |
			std::uint32_t(stream[at + 2]) << 16 | std::uint32_t(stream[at + 3]) << 24;
	};
	auto refused = [](const char* message) { return Error{ErrorCode::invalid_request, message, "request"}; };
	if (stream.size() < 12) return refused("FESBOOT1 stream ends in its header");
	const std::uint32_t count = le32(8);
	if (count < 1 || count > kMaximumRoms) return refused("FESBOOT1 names 1 to 4 boot ROMs");
	std::size_t at = 12 + 8 * std::size_t(count);
	if (stream.size() < at) return refused("FESBOOT1 stream ends in its header");
	for (std::uint32_t i = 0; i < count; ++i) {
		const std::uint32_t index = le32(12 + 8 * i), size = le32(16 + 8 * i);
		if (index > 0xff || size == 0) return refused("a FESBOOT1 ROM needs an index below 256 and bytes");
		if (stream.size() - at < size) return refused("FESBOOT1 stream ends in a boot ROM");
		load->roms.push_back({std::uint8_t(index), at, size});
		at += size;
	}
	if (at == stream.size()) return refused("FESBOOT1 stream carries no file");
	load->file_offset = at;
	return {};
}

std::vector<std::uint8_t> MisterSnesImage(const std::vector<std::uint8_t>& file)
{
	// A copier's 512-byte header leaves the size 512 past a whole kilobyte.
	const std::uint8_t* rom = file.data() + (file.size() & 512);
	const auto size = std::uint32_t(file.size() - (file.size() & 512));
	std::vector<std::uint8_t> image(512, 0);
	SnesHeader(rom, size, image.data());
	std::uint32_t padded = size ? 1 : 0;
	while (padded < size) padded <<= 1;
	image.reserve(512 + padded);
	image.insert(image.end(), rom, rom + size);
	for (std::uint32_t at = size; at < padded;) {
		const std::uint32_t from = SnesMirror(at, size), run = std::min(size - from, padded - at);
		image.insert(image.end(), rom + from, rom + from + run);
		at += run;
	}
	return image;
}

namespace {
// Main_MiSTer's menu (menu.cpp) starts at the third field: the first is the
// core's name and the second its own options.
constexpr std::size_t kFirstMenuField = 2;

// One menu entry without its H/h/D/d flags and page. P<n>... is on page n, and
// P<n>, is the first page's link to it. False when the menu does not show it.
bool VisibleEntry(std::string* entry, unsigned* page, std::uint32_t hide_mask)
{
	if (*entry == "DIP" || entry->compare(0, 7, "DEFMRA,") == 0) return false;
	bool hidden = false;
	while (entry->size() > 2 && ((*entry)[0] == 'H' || (*entry)[0] == 'h' || (*entry)[0] == 'D' || (*entry)[0] == 'd')) {
		const int bit = StatusBit((*entry)[1]);
		const bool set = bit >= 0 && (hide_mask >> bit) & 1u;
		if ((*entry)[0] == 'H') hidden = hidden || set;
		if ((*entry)[0] == 'h') hidden = hidden || !set;
		entry->erase(0, 2);
	}
	*page = 0;
	if (entry->size() > 2 && (*entry)[0] == 'P' && (*entry)[1] >= '1' && (*entry)[1] <= '9' && (*entry)[2] != ',') {
		*page = unsigned((*entry)[1] - '0');
		entry->erase(0, 2);
	}
	return !hidden && !entry->empty() && (*entry)[0] >= 'A' && (*entry)[0] != 'f';
}

// An entry's extensions: three letters each, padded with spaces, up to the
// next comma. Empty without a list or for a wildcard.
std::vector<std::string> EntryExtensions(const std::string& entry)
{
	std::vector<std::string> extensions;
	const std::size_t comma = entry.find(',');
	if (comma == std::string::npos) return extensions;
	const std::string list = entry.substr(comma + 1, entry.find(',', comma + 1) - comma - 1);
	for (std::size_t from = 0; from < list.size(); from += 3) {
		std::string extension = list.substr(from, 3);
		extension.erase(extension.find_last_not_of(' ') + 1);
		if (extension.empty() || extension.find_first_of("*?") != std::string::npos) break;
		extensions.push_back(extension);
	}
	return extensions;
}

bool TakesExtension(const std::vector<std::string>& extensions, const std::string& extension)
{
	return std::any_of(extensions.begin(), extensions.end(),
		[&](const std::string& taken) { return CaseEqual(taken, extension.substr(0, 3).c_str()); });
}

// Types Main_MiSTer rewrites before it mounts them or as it serves them: 1541
// and 1571 disks as GCR tracks, Spectrum images as .trd, CDs by their tracks.
// The plain file is no use to the core.
bool ConvertedDisk(const std::string& extension)
{
	return TakesExtension({"d64", "g64", "d71", "g71", "t64", "scl", "fdi", "udi", "cue", "chd"}, extension);
}
} // namespace

bool MisterFirstFileEntry(const std::string& config, std::uint32_t hide_mask, MisterFileEntry* found,
	const std::string& extension)
{
	bool any = false;
	const std::vector<std::string> fields = ConfigFields(config);
	// Each page counts its own visible entries.
	unsigned positions[10] = {};
	for (std::size_t index = kFirstMenuField; index < fields.size(); ++index) {
		std::string entry = fields[index];
		unsigned page = 0;
		if (!VisibleEntry(&entry, &page, hide_mask)) continue;
		unsigned& position = positions[page];
		if (entry[0] == 'F') {
			std::size_t at = 1;
			const bool opens_save = at < entry.size() && entry[at] == 'S';
			if (opens_save) ++at;
			if (at < entry.size() && entry[at] == 'C') ++at;
			const bool digit = at < entry.size() && entry[at] >= '0' && entry[at] <= '9';
			std::vector<std::string> extensions = EntryExtensions(entry);
			const unsigned slot = digit ? unsigned(entry[at] - '0') : position + 1;
			const bool takes = TakesExtension(extensions, extension);
			if (!any && (extensions.empty() || slot >= 64) && extension.empty()) return false;
			if (!extensions.empty() && slot < 64 && (!any || takes)) {
				found->slot = static_cast<std::uint8_t>(slot);
				found->extensions = std::move(extensions);
				found->opens_save = opens_save;
				any = true;
				if (takes || extension.empty()) return true;
			}
		}
		++position;
	}
	return any;
}

bool MisterMountFor(const std::string& config, std::uint32_t hide_mask, const std::string& extension,
	MisterMountEntry* found)
{
	const std::vector<std::string> fields = ConfigFields(config);
	for (std::size_t index = kFirstMenuField; index < fields.size() && !extension.empty(); ++index) {
		std::string entry = fields[index];
		unsigned page = 0;
		if (!VisibleEntry(&entry, &page, hide_mask) || entry[0] != 'S') continue;
		std::vector<std::string> extensions = EntryExtensions(entry);
		if (!TakesExtension(extensions, extension)) continue;
		const std::size_t at = entry[1] == 'C' ? 2 : 1;
		found->slot = static_cast<std::uint8_t>(entry[at] >= '0' && entry[at] <= '9' ? entry[at] - '0' : 0);
		found->extensions = std::move(extensions);
		// UIO_SET_SDSTAT has a bit for each of eight slots, bit 7 shared
		// with the read-only flag.
		return found->slot < 7;
	}
	return false;
}

std::size_t MisterExtensionIndex(const MisterFileEntry& entry, const std::string& extension)
{
	for (std::size_t index = 0; index < entry.extensions.size() && index < 4; ++index)
		if (CaseEqual(entry.extensions[index], extension.substr(0, 3).c_str())) return index;
	return 0;
}

bool MisterSaveTrigger(const std::string& config, std::uint32_t mask, MisterSaveEntry* found)
{
	for (std::string entry : ConfigFields(config)) {
		MisterSaveEntry save;
		bool greys = false;
		while (entry.size() > 2 && (entry[0] == 'H' || entry[0] == 'h' || entry[0] == 'D' || entry[0] == 'd')) {
			const int bit = StatusBit(entry[1]);
			const bool set = bit >= 0 && (mask >> bit) & 1u;
			if (entry[0] == 'H') save.hidden = save.hidden || set;
			if (entry[0] == 'h') save.hidden = save.hidden || !set;
			if (entry[0] == 'D') save.disabled = save.disabled || set;
			if (entry[0] == 'd') save.disabled = save.disabled || !set;
			greys = greys || entry[0] == 'D' || entry[0] == 'd';
			entry.erase(0, 2);
		}
		if (entry.size() > 2 && entry[0] == 'P' && entry[1] >= '1' && entry[1] <= '9') entry.erase(0, 2);
		const std::size_t comma = entry.find(',');
		if (comma == std::string::npos || !CaseEqual(entry.substr(comma + 1), "Save Backup RAM")) continue;
		// R and T pulse a status bit, r and t one of the upper 32. The bit is
		// one name, or a number in brackets.
		if (std::string("RTrt").find(entry[0]) == std::string::npos) continue;
		const std::string name = entry.substr(1, comma - 1);
		int bit = -1;
		if (name.size() == 1) {
			bit = StatusBit(name[0]);
			if (bit >= 0 && (entry[0] == 'r' || entry[0] == 't')) bit += 32;
		} else if (name.size() >= 3 && name.size() <= 5 && name.front() == '[' && name.back() == ']') {
			bit = 0;
			for (std::size_t at = 1; at + 1 < name.size(); ++at) {
				if (name[at] < '0' || name[at] > '9') { bit = -1; break; }
				bit = bit * 10 + (name[at] - '0');
			}
		}
		// Bit 0 is reset.
		if (bit < 1 || bit > 127) continue;
		save.status_bit = unsigned(bit);
		save.hidden = save.hidden && !greys;
		*found = save;
		return true;
	}
	return false;
}

namespace {
// The bits an O or o entry names: one or two bit letters, [n], or [high:low].
bool OptionBits(const std::string& name, bool upper, unsigned* low, unsigned* width)
{
	int first = -1, last = -1;
	if (name.size() >= 3 && name.front() == '[' && name.back() == ']') {
		int numbers[2] = {0, -1}, count = 0;
		bool digit = false;
		for (std::size_t at = 1; at + 1 < name.size(); ++at) {
			if (name[at] == ':' && digit && count == 0) {
				numbers[++count] = 0;
				digit = false;
			} else if (name[at] >= '0' && name[at] <= '9' && numbers[count] < 128) {
				numbers[count] = numbers[count] * 10 + (name[at] - '0');
				digit = true;
			} else {
				return false;
			}
		}
		if (!digit) return false;
		last = numbers[0];
		first = count ? numbers[1] : last;
	} else if (name.size() == 1 || name.size() == 2) {
		first = StatusBit(name.front());
		last = StatusBit(name.back());
		if (first >= 0 && last >= 0 && upper) { first += 32; last += 32; }
	}
	// Bit 0 is reset, and no menu offers more than 256 choices.
	if (first < 1 || last < first || last > 127 || last - first > 7) return false;
	*low = unsigned(first);
	*width = unsigned(last - first + 1);
	return true;
}

// Settings that act on hardware or services FES does not have, or that FES
// decides itself (when a save is written). The Neo Geo's system and BIOS come
// from the user's files.
bool UnsupportedOption(const std::string& core, const std::string& label)
{
	static const char* const names[] = {"Autosave", "Save to SDCard", "Automount Memory Card 1",
		"Savestates to SDCard", "Savestate Slot", "Autoincrement Slot", "SNAC", "SNAC MemCard",
		"Pause when OSD is open", "Pause when OSD open", "Cheats Enabled"};
	// What the N64 loader sets for each game, and what needs hardware or files
	// FES does not have.
	static const char* const n64[] = {"Auto Detect", "Patch games", "RAM size", "System Type", "CIC",
		"Auto Setup Pak Type", "ControllerPak", "RumblePak", "TransferPak", "RTC", "Save Type",
		"Pad 1 Type", "Pad 2 Type", "Pad 3 Type", "Pad 4 Type", "Mouse for P1", "Dual Controller"};
	const auto is = [&](const char* name) { return CaseEqual(label, name); };
	return std::any_of(std::begin(names), std::end(names), is) ||
		(CaseEqual(core, "NEOGEO") && (is("System Type") || is("BIOS"))) ||
		(CaseEqual(core, "N64") && std::any_of(std::begin(n64), std::end(n64), is));
}

// The region settings of the cores that make the memory clock with the PLL they
// retune for the region. The SDRAM restarts with that PLL.
bool RetunesMemory(const std::string& core, const std::string& label)
{
	return (CaseEqual(core, "NES") && CaseEqual(label, "System Type")) ||
		(CaseEqual(core, "SNES") && CaseEqual(label, "Video Region")) ||
		(CaseEqual(core, "NEOGEO") && CaseEqual(label, "Video Mode")) ||
		(CaseEqual(core, "MegaCD") && CaseEqual(label, "Region")) ||
		(CaseEqual(core, "MegaDrive") &&
			(CaseEqual(label, "Region") || CaseEqual(label, "Auto Region") || CaseEqual(label, "Priority")));
}

void SetField(std::array<std::uint16_t, 8>* status, const MisterOption& option, unsigned value)
{
	for (unsigned at = 0; at < option.width; ++at) {
		const unsigned bit = option.low + at;
		const auto flag = std::uint16_t(1u << (bit % 16));
		(*status)[bit / 16] = std::uint16_t(((*status)[bit / 16] & ~flag) | ((value >> at & 1u) ? flag : 0));
	}
}
} // namespace

std::vector<MisterOption> MisterOptions(const std::string& config, std::uint32_t mask, bool picture_shape)
{
	std::vector<MisterOption> options;
	std::string pages[10];
	std::bitset<128> used;
	const std::vector<std::string> fields = ConfigFields(config);
	for (std::size_t index = 2; index < fields.size(); ++index) {
		std::string entry = fields[index];
		MisterOption option;
		bool hidden = false;
		while (entry.size() > 2 && (entry[0] == 'H' || entry[0] == 'h' || entry[0] == 'D' || entry[0] == 'd')) {
			const int bit = StatusBit(entry[1]);
			const bool set = bit >= 0 && (mask >> bit) & 1u;
			if (entry[0] == 'H') hidden = hidden || set;
			if (entry[0] == 'h') hidden = hidden || !set;
			if (entry[0] == 'D') option.disabled = option.disabled || set;
			if (entry[0] == 'd') option.disabled = option.disabled || !set;
			entry.erase(0, 2);
		}
		if (entry.size() > 2 && entry[0] == 'P' && entry[1] >= '1' && entry[1] <= '9') {
			std::string& page = pages[entry[1] - '0'];
			if (entry[2] == ',') {
				page = entry.substr(3);
				continue;
			}
			option.page = page;
			entry.erase(0, 2);
		}
		if (hidden || entry.empty() || (entry[0] != 'O' && entry[0] != 'o')) continue;
		std::vector<std::string> parts;
		for (std::size_t start = 0;;) {
			const std::size_t comma = entry.find(',', start);
			parts.push_back(entry.substr(start, comma == std::string::npos ? comma : comma - start));
			if (comma == std::string::npos) break;
			start = comma + 1;
		}
		// An empty value ends the list, as in Main_MiSTer's menu.
		if (parts.size() < 3 || !OptionBits(parts[0].substr(1), entry[0] == 'o', &option.low, &option.width)) continue;
		option.label = parts[1];
		// [ARC1] and [ARC2] stand for shapes from a MiSTer.ini, which FES has not.
		option.values.assign(parts.begin() + 2, std::find_if(parts.begin() + 2, parts.end(),
			[](const std::string& value) { return value.empty() || value == "[ARC1]" || value == "[ARC2]"; }));
		if (option.values.size() > (1u << option.width)) option.values.resize(1u << option.width);
		if (option.label.empty() || option.values.size() < 2 || UnsupportedOption(fields.front(), option.label) ||
			(!picture_shape && CaseEqual(option.label, "Aspect ratio"))) continue;
		if (CaseEqual(fields.front(), "N64") && option.page == "Debug settings") continue;
		bool taken = false;
		for (unsigned bit = option.low; bit < option.low + option.width; ++bit) taken = taken || used[bit];
		if (taken) continue;
		for (unsigned bit = option.low; bit < option.low + option.width; ++bit) used[bit] = true;
		option.retunes = RetunesMemory(fields.front(), option.label);
		options.push_back(option);
	}
	return options;
}

namespace {

std::string MisterConfigField(const std::string& config, const char* prefix)
{
	for (std::size_t start = 0; start <= config.size();) {
		std::size_t end = config.find(';', start);
		if (end == std::string::npos) end = config.size();
		const std::string item = config.substr(start, end - start);
		if (item.compare(0, std::strlen(prefix), prefix) == 0) return item.substr(std::strlen(prefix));
		start = end + 1;
	}
	return {};
}

std::vector<std::string> SplitButtons(const std::string& list)
{
	std::vector<std::string> items;
	for (std::size_t start = 0; !list.empty() && start <= list.size();) {
		std::size_t end = list.find(',', start);
		if (end == std::string::npos) end = list.size();
		// A note in brackets is not part of the name: the SNES core's "LT(SS Cursor)".
		std::string item = list.substr(start, std::min(end, list.find_first_of("|(", start)) - start);
		item.erase(0, item.find_first_not_of(' '));
		item.erase(item.find_last_not_of(' ') + 1);
		for (char& c : item) c = char(std::tolower(static_cast<unsigned char>(c)));
		if (item == "lt" || item == "rt") item.pop_back();
		items.push_back(std::move(item));
		start = end + 1;
	}
	return items;
}

std::vector<std::string> MisterButtonNames(const std::string& config, const std::string& button_names)
{
	std::string named = button_names;
	if (named.empty()) named = MisterConfigField(config, "J1,");
	if (named.empty()) named = MisterConfigField(config, "J,");
	return SplitButtons(named);
}

const struct { const char* name; std::uint32_t bit; } kDigitalPadButtons[] = {{"a", kMisterShellPadA},
	{"b", kMisterShellPadB}, {"x", kMisterShellPadX}, {"y", kMisterShellPadY}, {"l", kMisterShellPadL},
	{"r", kMisterShellPadR}, {"select", kMisterShellPadSelect}, {"start", kMisterShellPadStart}};

} // namespace

std::pair<std::uint32_t, std::uint32_t> MisterPauseButton(const std::string& config,
	const std::string& button_names, const std::vector<std::pair<std::uint32_t, std::uint32_t>>& joystick)
{
	const std::vector<std::string> names = MisterButtonNames(config, button_names);
	const auto at = std::find(names.begin(), names.end(), "pause");
	const auto button = std::size_t(at - names.begin());
	if (at == names.end() || button >= 28) return {};
	for (const auto& entry : joystick)
		if (entry.second == 1u << (4 + button))
			for (const auto& known : kDigitalPadButtons)
				if (known.bit == entry.first) return entry;
	return {};
}

std::vector<std::pair<std::uint32_t, std::uint32_t>> MisterJoystickMap(const std::string& config,
	const std::string& button_names, const std::string& button_defaults)
{
	std::vector<std::pair<std::uint32_t, std::uint32_t>> map = {{kMisterShellPadRight, 1u << 0},
		{kMisterShellPadLeft, 1u << 1}, {kMisterShellPadDown, 1u << 2}, {kMisterShellPadUp, 1u << 3}};
	// Main_MiSTer takes C and D for the pad's third and fourth buttons.
	static const struct { const char* name; std::uint32_t bit; } pad[] = {{"a", kMisterShellPadA},
		{"b", kMisterShellPadB}, {"x", kMisterShellPadX}, {"c", kMisterShellPadX}, {"y", kMisterShellPadY},
		{"d", kMisterShellPadY}, {"l", kMisterShellPadL}, {"r", kMisterShellPadR},
		{"select", kMisterShellPadSelect}, {"start", kMisterShellPadStart},
		{"l2", kMisterShellPadL2}, {"r2", kMisterShellPadR2}, {"l3", kMisterShellPadL3}, {"r3", kMisterShellPadR3},
		{"rs up", kMisterShellPadRightStickUp}, {"rs right", kMisterShellPadRightStickRight},
		{"rs down", kMisterShellPadRightStickDown}, {"rs left", kMisterShellPadRightStickLeft}};
	// One entry's controls: "rs down/b" is the right stick pushed down, or B.
	auto controls = [](const std::string& entry) {
		std::vector<std::string> items;
		for (std::size_t start = 0; start <= entry.size();) {
			std::size_t end = entry.find('/', start);
			if (end == std::string::npos) end = entry.size();
			std::string item = entry.substr(start, end - start);
			item.erase(0, item.find_first_not_of(' '));
			item.erase(item.find_last_not_of(' ') + 1);
			if (item == "lt" || item == "rt") item.pop_back();
			items.push_back(std::move(item));
			start = end + 1;
		}
		return items;
	};
	const std::vector<std::string> names = MisterButtonNames(config, button_names);
	const std::vector<std::string> defaults =
		SplitButtons(button_defaults.empty() ? MisterConfigField(config, "jn,") : button_defaults);
	std::size_t given = 0;
	const std::size_t count = std::min<std::size_t>(names.empty() ? defaults.size() : names.size(), 28);
	for (std::size_t button = 0; button < count; ++button) {
		// A button named "-" keeps its joystick bit but has no default of its own.
		if (!names.empty() && names[button] == "-") continue;
		const std::string name = defaults.empty() ? names[button] : given < defaults.size() ? defaults[given] : "";
		++given;
		for (const std::string& control : controls(name))
			for (const auto& entry : pad) {
				// A pad button drives one core button: the first that names it.
				const bool used = std::any_of(map.begin(), map.end(),
					[&](const auto& m) { return m.first == entry.bit; });
				if (control == entry.name && !used) map.push_back({entry.bit, 1u << (4 + button)});
			}
	}
	return map;
}

De25MisterShellCoreDriver::~De25MisterShellCoreDriver()
{
	StopSd();
}

void De25MisterShellCoreDriver::StopSd()
{
	poll_sd_.store(false);
	if (sd_thread_.joinable()) sd_thread_.join();
	std::lock_guard<std::mutex> lock(mutex_);
	psx_.reset();
	pce_disc_.reset();
	megacd_.reset();
	save_.reset();
	disk_.reset();
	nvram_.reset();
}

Error De25MisterShellCoreDriver::RetireMedia(std::uint64_t deadline)
{
	// A soft reset leaves the PCE adapter's last SD request asserted until
	// the host replies. Once the worker is joined, clear that request with
	// emu.RESET before a shorter disc or a cartridge takes its place.
	const bool replacing_disc = bool(pce_disc_);
	StopSd();
	if (!replacing_disc) return {};
	std::lock_guard<std::mutex> lock(mutex_);
	Error error = shell_.SetRun(false, deadline);
	if (error.ok()) error = shell_.SetRun(true, deadline);
	return error;
}

void De25MisterShellCoreDriver::StartSd()
{
	poll_sd_.store(true);
	sd_thread_ = std::thread(&De25MisterShellCoreDriver::RunSd, this);
}

Error De25MisterShellCoreDriver::PollSd(std::uint64_t deadline)
{
	if (megacd_) return megacd_->Poll(shell_.NowMs(), deadline);
	if (psx_) return psx_->Poll(deadline);
	MisterSdBackend* backend = disk_.get();
	if (pce_disc_) backend = pce_disc_.get();
	bool served = true;
	Error error;
	for (int request = 0; error.ok() && served && request < 4; ++request)
		error = backend ? MisterSdServe(shell_, wide_, *backend, &served, deadline) : ServeSave(&served, deadline);
	return error;
}

void De25MisterShellCoreDriver::RunSd()
{
	while (poll_sd_.load()) {
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (!poll_sd_.load()) return;
			// Up to four requests of 16 KiB, each some 70 ms on a core that
			// takes bytes: only a core that stopped answering takes a second.
			const Error error = PollSd(shell_.NowMs() + 1000);
			if (!error.ok()) {
				const char* source = megacd_ ? "mister_megacd.cd" : psx_ ? "mister_psx.cd" :
					pce_disc_ ? "mister_pce.cd" : disk_ ? "mister_shell.disk" : "mister_shell.save";
				EmitDiagnostic(kDiagnosticLayerFpga, source, "error",
					{DiagnosticString("message", error.message)});
				poll_sd_.store(false);
				return;
			}
		}
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
}

void De25MisterShellCoreDriver::BeginSession()
{
	StopSd();
	std::lock_guard<std::mutex> lock(mutex_);
	SetAudioRunning(false);
	shell_seen_ = identified_ = wide_ = file_sent_ = false;
	turn_ = 0;
	status_.fill(0);
	chosen_.fill(0);
	config_.clear();
	joystick_.clear();
	std::atomic_store(&pad_actions_, std::shared_ptr<const PadActions>{});
	pause_ = {};
	pause_held_.fill(false);
	paused_ = 0;
	uart_line_.clear();
	uart_skip_ = false;
	if (display_) display_->BeginSession();
}

Error De25MisterShellCoreDriver::SendStatus(bool reset, int trigger, std::uint64_t deadline)
{
	std::vector<std::uint16_t> words{0x1e};
	words.insert(words.end(), status_.begin(), status_.end());
	if (reset) words[1] |= 1;
	// Bit 0 is the core's reset, also when its own menu pulses it.
	if (reset || trigger == 0) paused_ = 0;
	if (trigger >= 0) words[1 + unsigned(trigger) / 16] |= std::uint16_t(1u << (unsigned(trigger) % 16));
	return shell_.Exchange(kUserIoTarget, words, nullptr, deadline);
}

Error De25MisterShellCoreDriver::Status(bool reset, std::uint64_t deadline)
{
	return SendStatus(reset, -1, deadline);
}

Error De25MisterShellCoreDriver::PulseStatus(unsigned bit, std::uint64_t deadline)
{
	const Error error = SendStatus(false, int(bit), deadline);
	const Error cleared = SendStatus(false, -1, deadline);
	return error.ok() ? cleared : error;
}

Error De25MisterShellCoreDriver::Options(std::vector<CoreOption>* options, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	options->clear();
	if (!identified_) return Unidentified();
	std::uint16_t mask = 0;
	const Error error = OsdMask(&mask, deadline);
	if (!error.ok()) return error;
	for (MisterOption& option : MisterOptions(config_, mask, shell_.HasPictureShape())) {
		CoreOption state;
		state.id = option.low;
		for (unsigned at = 0; at < option.width; ++at) {
			const unsigned bit = option.low + at;
			state.value |= unsigned(chosen_[bit / 16] >> (bit % 16) & 1u) << at;
		}
		state.page = std::move(option.page);
		state.label = std::move(option.label);
		state.values = std::move(option.values);
		state.disabled = option.disabled;
		state.next_launch = option.retunes && file_sent_;
		options->push_back(std::move(state));
	}
	return {};
}

Error De25MisterShellCoreDriver::SetOption(unsigned low, unsigned value, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	std::uint16_t mask = 0;
	const Error masked = OsdMask(&mask, deadline);
	if (!masked.ok()) return masked;
	for (const MisterOption& option : MisterOptions(config_, mask, shell_.HasPictureShape())) {
		if (option.low != low) continue;
		if (option.disabled) return {ErrorCode::invalid_request, "the core has this setting greyed out now", "input"};
		if (value >= option.values.size()) break;
		if (!option.retunes || !file_sent_) {
			const auto previous = status_;
			SetField(&status_, option, value);
			const Error error = Status(false, deadline);
			if (!error.ok()) {
				status_ = previous;
				return error;
			}
		}
		SetField(&chosen_, option, value);
		return {};
	}
	return {ErrorCode::invalid_request, "the core has no such setting or value", "input"};
}

Error De25MisterShellCoreDriver::OsdMask(std::uint16_t* mask, std::uint64_t deadline)
{
	// UIO_GET_OSDMASK, which Main_MiSTer reads before it draws the menu.
	std::vector<std::uint16_t> words;
	const Error error = shell_.Exchange(kUserIoTarget, {0x2e, 0}, &words, deadline);
	*mask = words.size() > 1 ? words[1] : 0;
	return error;
}

Error De25MisterShellCoreDriver::SendTime(std::uint64_t deadline)
{
	// user_io_send_rtc: the calendar in BCD (UIO_RTC), then seconds
	// (UIO_TIMESTAMP). The seconds are UTC, so a cartridge clock that adds up
	// elapsed time does not jump with the time zone. A kit that does not know
	// the time sends none.
	std::time_t now = 0;
	std::tm local{};
	if (!shell_.WallTime(&now, &local) || now <= 0 || std::uint64_t(now) > UINT32_MAX || !WallClockSynced(local)) return {};
	const auto bcd = [](int value) { return std::uint16_t(value / 10 % 10 << 4 | value % 10); };
	const auto pair = [&](int low, int high) { return std::uint16_t(bcd(high) << 8 | bcd(low)); };
	Error error = shell_.Exchange(kUserIoTarget, {0x22, pair(local.tm_sec, local.tm_min),
		pair(local.tm_hour, local.tm_mday), pair(local.tm_mon + 1, local.tm_year),
		std::uint16_t(0x4000 | local.tm_wday)}, nullptr, deadline);
	const auto seconds = static_cast<std::uint32_t>(now);
	if (error.ok()) error = shell_.Exchange(kUserIoTarget,
		{0x24, std::uint16_t(seconds), std::uint16_t(seconds >> 16)}, nullptr, deadline);
	return error;
}

Error De25MisterShellCoreDriver::PictureShape(std::uint16_t* arx, std::uint16_t* ary, std::uint8_t* rotation)
{
	const Error error = shell_.PictureShape(arx, ary, rotation);
	const std::uint8_t turn = turn_;
	if (error.ok() && turn) *rotation = turn - 1;
	return error;
}

Error De25MisterShellCoreDriver::WaitVideoReady(std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	return identified_ ? shell_.WaitVideoReady(deadline) : Unidentified();
}

CoreDriverResult De25MisterShellCoreDriver::Identify(const CoreDriverContext& context, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	SetAudioRunning(false);
	shell_seen_ = identified_ = wide_ = analog_ = false;
	sticks_.fill({});
	config_.clear();
	keyboard_.Reset();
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
	SetJoystickMap();
	analog_ = std::any_of(context.descriptor->interfaces.begin(), context.descriptor->interfaces.end(),
		[](const auto& interface) { return interface.id == kGamepadAnalogInterfaceID && interface.major == 1; });
	if (MisterCoreName(config_).empty())
		return {{ErrorCode::core_mismatch, "MiSTer core has no configuration string", "identity"}, true, {}, true};
	error = Status(true, deadline);
	identified_ = error.ok();
	return {error, true, context.descriptor->core.id, true};
}

CoreDriverResult De25MisterShellCoreDriver::Quiesce(const CoreDriverContext&, std::uint64_t deadline)
{
	StopSd();
	std::lock_guard<std::mutex> lock(mutex_);
	SetAudioRunning(false);
	paused_ = 0;
	if (!shell_seen_) return {Unidentified(), false, {}};
	return {shell_.SetRun(false, deadline), true, {}};
}

CoreDriverResult De25MisterShellCoreDriver::NeutralizeButtons(const CoreDriverContext&, std::uint64_t deadline)
{
	Error error;
	for (std::uint8_t port = 0; error.ok() && port < kMisterShellPorts; ++port)
		error = SetController(port, 0, 0, deadline);
	return {error, true, {}};
}

CoreDriverResult De25MisterShellCoreDriver::SetButtons(const CoreDriverContext&, std::uint16_t map, std::uint64_t deadline)
{
	return {SetController(0, map, 0, deadline), true, {}};
}

Error De25MisterShellCoreDriver::SetController(std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad,
	std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (port >= kMisterShellPorts || (buttons & ~kControllerButtonMask) != 0 || keypad != 0)
		return {ErrorCode::invalid_request, "invalid controller snapshot", "input"};
	// A snapshot without sticks leaves them at rest.
	return SendPad(port, buttons, ControllerAxes{}, deadline);
}

Error De25MisterShellCoreDriver::SetAnalogController(std::uint8_t port, std::uint16_t buttons,
	const ControllerAxes& axes, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (!analog_) return {ErrorCode::unsupported_interface, "the core declares no fes.gamepad.analog", "input"};
	if (port >= kMisterShellPorts || std::any_of(axes.begin(), axes.end(),
			[](std::int16_t axis) { return axis < -kControllerAxisMaximum; }))
		return {ErrorCode::invalid_request, "invalid controller snapshot", "input"};
	return SendPad(port, buttons, axes, deadline);
}

Error De25MisterShellCoreDriver::SendPad(std::uint8_t port, std::uint32_t buttons, const ControllerAxes& axes,
	std::uint64_t deadline)
{
	// A pad cannot hold opposite directions, and some games misbehave on them.
	constexpr std::uint32_t across = kMisterShellPadLeft | kMisterShellPadRight,
		along = kMisterShellPadUp | kMisterShellPadDown;
	if ((buttons & across) == across) buttons &= ~across;
	if ((buttons & along) == along) buttons &= ~along;
	// The right stick as four controls: past half way counts as pushed.
	constexpr std::int16_t pushed = kControllerAxisMaximum / 2;
	if (axes[3] <= -pushed) buttons |= kMisterShellPadRightStickUp;
	if (axes[2] >= pushed) buttons |= kMisterShellPadRightStickRight;
	if (axes[3] >= pushed) buttons |= kMisterShellPadRightStickDown;
	if (axes[2] <= -pushed) buttons |= kMisterShellPadRightStickLeft;
	std::uint32_t joystick = 0;
	for (const auto& entry : joystick_)
		if (buttons & entry.first) joystick |= entry.second;
	// UIO_JOYSTICK0 and UIO_JOYSTICK1: the low word, then the high word.
	Error error = shell_.Exchange(kUserIoTarget, {std::uint16_t(0x02 + port), std::uint16_t(joystick),
		std::uint16_t(joystick >> 16)}, nullptr, deadline);
	if (pause_.second && error.ok()) {
		// The core sees the two pads' buttons as one, and acts on the press.
		const bool held = pause_held_[0] || pause_held_[1];
		pause_held_[port] = (joystick & pause_.second) != 0;
		if (!held && pause_held_[port]) paused_ = paused_ ? 0 : pause_.first;
	}
	if (analog_ && error.ok()) {
		// UIO_ASTICK and UIO_ASTICK_2: the port, then Y in the high byte and X in
		// the low one, each -127..127 with right and down positive.
		auto word = [](std::int8_t x, std::int8_t y) {
			return std::uint16_t(std::uint16_t(std::uint8_t(y)) << 8 | std::uint8_t(x));
		};
		constexpr int step = (kControllerAxisMaximum + 1) / 127;
		std::int8_t x = std::int8_t(axes[0] / step), y = std::int8_t(axes[1] / step);
		// The N64's stick moves in an octagon, which its games expect.
		if (CaseEqual(MisterCoreName(config_), "N64")) MisterN64Stick(axes[0], axes[1], &x, &y);
		const std::uint16_t left = word(x, y), right = word(std::int8_t(axes[2] / step), std::int8_t(axes[3] / step));
		Sticks& sent = sticks_[port];
		if (!sent.known || sent.left != left)
			error = shell_.Exchange(kUserIoTarget, {0x1a, port, left}, nullptr, deadline);
		if (error.ok() && (!sent.known || sent.right != right))
			error = shell_.Exchange(kUserIoTarget, {0x3d, port, right}, nullptr, deadline);
		// A failed exchange leaves the core's sticks unknown: the next snapshot sends both.
		sent = {error.ok(), left, right};
	}
	if (!error.ok()) error.phase = "input";
	return error;
}

void De25MisterShellCoreDriver::SetJoystickMap(const std::string& names, const std::string& defaults)
{
	joystick_ = MisterJoystickMap(config_, names, defaults);
	const auto labels = MisterButtonNames(config_, names);
	PadActions actions;
	for (const auto& entry : joystick_) {
		for (const auto& button : kDigitalPadButtons) {
			if (button.bit != entry.first) continue;
			for (std::size_t i = 0; i < labels.size() && i < 28; ++i) {
				if (entry.second != (1u << (4 + i))) continue;
				auto label = labels[i].substr(0, 32);
				if (label.empty() || !std::all_of(label.begin(), label.end(),
							[](unsigned char ch){ return ch >= 32 && ch < 127; })) continue;
				actions.emplace_back(button.name, label);
			}
		}
	}
	std::atomic_store(&pad_actions_, std::make_shared<const PadActions>(std::move(actions)));
}

PadActions De25MisterShellCoreDriver::GamepadActions() const
{
	const auto actions = std::atomic_load(&pad_actions_);
	return actions ? *actions : PadActions{};
}

std::string De25MisterShellCoreDriver::PausedButton() const
{
	const std::uint32_t paused = paused_;
	for (const auto& button : kDigitalPadButtons)
		if (button.bit == paused) return button.name;
	return {};
}

Error De25MisterShellCoreDriver::SetKeyboardHid(const KeyboardHidRows& rows, std::uint64_t)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	keyboard_.SetDesired(rows);
	return {};
}

Error De25MisterShellCoreDriver::ServiceKeyboard(std::uint64_t deadline, bool* pending)
{
	std::lock_guard<std::mutex> lock(mutex_);
	*pending = false;
	if (!identified_) return {};
	Error error = keyboard_.Service(shell_, shell_.NowMs(), deadline);
	if (!error.ok()) error.phase = "input";
	*pending = error.ok() && keyboard_.pending();
	return error;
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
	return Load(bytes, nullptr, deadline);
}

bool De25MisterShellCoreDriver::Mounts(std::uint32_t mask, MisterMountEntry* entry) const
{
	MisterFileEntry file;
	if (MisterFirstFileEntry(config_, mask, &file, extension_) && TakesExtension(file.extensions, extension_)) return false;
	return MisterMountFor(config_, mask, extension_, entry);
}

void De25MisterShellCoreDriver::NameMedia(const std::string& extension)
{
	std::lock_guard<std::mutex> lock(mutex_);
	extension_ = extension;
}

bool De25MisterShellCoreDriver::KeepsSave(const std::vector<std::uint8_t>& bytes)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (MisterArcadeStream(bytes)) {
		MisterArcadeLoad arcade;
		return identified_ && shell_.HasOsd() && MisterArcadePlan(bytes, &arcade).ok() && arcade.nvram_size &&
			arcade.nvram_size <= kMisterSaveMaximumBytes;
	}
	MisterMountEntry drive;
	if (identified_ && Mounts(0, &drive)) {
		MisterBootLoad boot;
		return MisterBootPlan(bytes, &boot).ok() && bytes.size() - boot.file_offset <= kMisterSaveMaximumBytes;
	}
	MisterFileEntry entry;
	MisterSaveEntry save;
	if (!identified_ || !MisterFirstFileEntry(config_, 0, &entry, extension_) || !entry.opens_save ||
		!MisterSaveTrigger(config_, 0, &save)) return false;
	if (CaseEqual(MisterCoreName(config_), "N64")) {
		// Not every cartridge saves, and the core offers its entry for all.
		MisterBootLoad boot;
		if (!MisterBootPlan(bytes, &boot).ok()) return false;
		std::vector<std::uint8_t> rom(bytes.begin() + std::ptrdiff_t(boot.file_offset), bytes.end());
		MisterN64Game n64;
		return MisterN64Prepare(&rom, &n64).ok() && MisterN64SaveBytes(n64) != 0;
	}
	if (!CaseEqual(MisterCoreName(config_), "NES")) return true;
	// An FDS game saves by writing its disk; an NSF has nothing to save.
	const std::string& type = entry.extensions[MisterExtensionIndex(entry, extension_)];
	if (CaseEqual(type, "FDS")) return true;
	if (CaseEqual(type, "NSF")) return false;
	// The NES core offers its save for every cartridge, battery or not; Main
	// writes none until the game does. The iNES header says which has one: a
	// battery (byte 6 bit 1) or a Vs. System board (byte 7).
	MisterBootLoad boot;
	if (!MisterBootPlan(bytes, &boot).ok() || bytes.size() - boot.file_offset < 16) return false;
	const std::uint8_t* header = bytes.data() + boot.file_offset;
	return !std::memcmp(header, "NES\x1a", 4) && ((header[6] & 2) || (header[7] & 3) == 1);
}

Error De25MisterShellCoreDriver::LoadCartridge(const std::vector<std::uint8_t>& bytes,
	std::vector<std::uint8_t>* backup, std::uint64_t deadline)
{
	return Load(bytes, backup, deadline);
}

Error De25MisterShellCoreDriver::AdmitMedia(const std::vector<std::uint8_t>& bytes,
	const std::vector<std::uint8_t>* save, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (bytes.empty()) return {ErrorCode::invalid_request, "empty MiSTer core file", "request"};
	// These two loaders read their own streams.
	if (CaseEqual(MisterCoreName(config_), "NEOGEO") || MisterArcadeStream(bytes)) return {};
	MisterBootLoad boot;
	Error error = MisterBootPlan(bytes, &boot);
	std::uint16_t mask = 0;
	if (error.ok()) error = OsdMask(&mask, deadline);
	if (!error.ok()) return error;
	MisterMountEntry drive;
	if (Mounts(mask, &drive)) {
		if (CaseEqual(MisterCoreName(config_), "PCE"))
			return {ErrorCode::invalid_request, "PC Engine CD requires a bound disc and System Card", "request"};
		if (ConvertedDisk(extension_))
			return {ErrorCode::unsupported_interface, "this disk type needs a conversion FES does not have", "request"};
		if (save && !save->empty() && save->size() != bytes.size() - boot.file_offset)
			return {ErrorCode::invalid_request, "the saved disk is not the size of the game's", "media_data"};
		return {};
	}
	MisterFileEntry entry;
	if (!MisterFirstFileEntry(config_, mask, &entry, extension_))
		return {ErrorCode::unsupported_interface, "MiSTer core offers no file to load", "request"};
	return {};
}

Error De25MisterShellCoreDriver::Load(const std::vector<std::uint8_t>& bytes, std::vector<std::uint8_t>* save,
	std::uint64_t deadline)
{
	Error error = AdmitMedia(bytes, save, deadline);
	if (error.ok()) error = RetireMedia(deadline);
	if (!error.ok()) return error;
	std::lock_guard<std::mutex> lock(mutex_);
	error = SendGame(bytes, save, deadline);
	if (!error.ok()) {
		disk_.reset();
		nvram_.reset();
		return error;
	}
	if (save && !disk_ && !nvram_) {
		save_.reset(new MisterSaveImage(*save));
		save_loaded_ = false;
	}
	if (save_ || disk_) StartSd();
	return {};
}

Error De25MisterShellCoreDriver::MountDisk(const MisterMountEntry& entry, const std::uint8_t* data, std::size_t size,
	const std::vector<std::uint8_t>* save, std::uint64_t deadline)
{
	disk_save_ = save ? *save : std::vector<std::uint8_t>();
	// Without a place to keep them the core must not take writes.
	disk_.reset(new MisterDiskImage(entry.slot,
		disk_save_.empty() ? std::vector<std::uint8_t>(data, data + size) : disk_save_, !save));
	return MisterSdMount(shell_, entry.slot, size, !save, deadline);
}

std::size_t MisterBlankSaveBytes(const std::string& core, const std::vector<std::uint8_t>& game)
{
	// The NES core reads its own number of sectors from any image. Mappers 30
	// and 111 save into their program ROM: a blank save would erase the game.
	if (CaseEqual(core, "NES")) {
		if (game.size() < 16 || std::memcmp(game.data(), "NES\x1a", 4)) return 0;
		const unsigned mapper = (game[6] >> 4) | (game[7] & 0xf0);
		return mapper == 30 || mapper == 111 ? 0 : 32u << 10;
	}
	if (!CaseEqual(core, "GBA")) return 0;
	// The GBA core takes the save's size from the image, so only a game that
	// names one kind of save hardware gets a blank.
	std::size_t bytes = 0;
	for (const auto& kind : {std::make_pair("EEPROM_V", 8u << 10), std::make_pair("SRAM_V", 32u << 10),
		std::make_pair("SRAM_F_V", 32u << 10), std::make_pair("FLASH_V", 64u << 10),
		std::make_pair("FLASH512_V", 64u << 10), std::make_pair("FLASH1M_V", 128u << 10)}) {
		const std::string marker = kind.first;
		if (std::search(game.begin(), game.end(), marker.begin(), marker.end()) == game.end()) continue;
		if (bytes && bytes != kind.second) return 0;
		bytes = kind.second;
	}
	return bytes;
}

Error De25MisterShellCoreDriver::SendGame(const std::vector<std::uint8_t>& bytes,
	std::vector<std::uint8_t>* save, std::uint64_t deadline)
{
	file_sent_ = true;
	turn_ = 0;
	if (CaseEqual(MisterCoreName(config_), "NEOGEO")) return LoadNeoGeo(bytes, deadline);
	if (MisterArcadeStream(bytes)) return LoadArcade(bytes, save, deadline);
	MisterBootLoad boot;
	Error error = MisterBootPlan(bytes, &boot);
	if (error.ok()) error = SendTime(deadline);
	if (!error.ok()) return error;
	// Main_MiSTer sends a core's boot ROMs before its file (user_io_file_tx).
	for (const MisterBootRom& rom : boot.roms) {
		error = SendFile(rom.index, bytes.data() + rom.offset, rom.size, deadline);
		if (!error.ok()) return error;
	}
	std::uint16_t mask = 0;
	error = OsdMask(&mask, deadline);
	if (!error.ok()) return error;
	MisterMountEntry drive;
	if (Mounts(mask, &drive))
		return MountDisk(drive, bytes.data() + boot.file_offset, bytes.size() - boot.file_offset, save, deadline);
	MisterFileEntry entry;
	if (!MisterFirstFileEntry(config_, mask, &entry, extension_))
		return {ErrorCode::unsupported_interface, "MiSTer core offers no file to load", "request"};
	// user_io_file_tx: the index is the extension's position above the slot
	// (user_io_ext_idx), then the extension with its dot, upper case.
	const std::size_t type = MisterExtensionIndex(entry, extension_);
	const std::string name = "." + entry.extensions[type];
	auto letter = [&](std::size_t at) {
		return std::uint16_t(at < name.size() ? std::toupper(static_cast<unsigned char>(name[at])) : 0);
	};
	// Main_MiSTer gives the SNES core its own block ahead of a ROM file.
	std::vector<std::uint8_t> game;
	if (boot.file_offset) game.assign(bytes.begin() + boot.file_offset, bytes.end());
	const std::vector<std::uint8_t>& stream_file = boot.file_offset ? game : bytes;
	std::vector<std::uint8_t> snes;
	if (CaseEqual(MisterCoreName(config_), "SNES")) snes = MisterSnesImage(stream_file);
	if (CaseEqual(MisterCoreName(config_), "N64")) {
		if (!boot.file_offset) game = bytes;
		error = PrepareN64(&game, save, deadline);
		if (!error.ok()) return error;
	}
	const std::vector<std::uint8_t>& file = !snes.empty() ? snes : game.empty() ? stream_file : game;
	error = shell_.Exchange(kFileIoTarget, {0x55, std::uint16_t(type << 6 | entry.slot)}, nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget,
		{std::uint16_t(0x56), std::uint16_t(letter(0) << 8 | letter(1)), std::uint16_t(letter(2) << 8 | letter(3))},
		nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < file.size();) {
		const std::size_t end = std::min(file.size(), offset + kFileCommandBytes);
		std::vector<std::uint16_t> words{0x54};
		words.reserve(1 + (end - offset + 1) / (wide_ ? 2 : 1));
		while (offset < end) {
			std::uint16_t word = file[offset++];
			if (wide_ && offset < end) word |= std::uint16_t(file[offset++]) << 8;
			words.push_back(word);
		}
		error = shell_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	// The core only takes a save mounted before its download ends. A new game
	// gets a blank one where the core would otherwise keep the last game's.
	if (error.ok() && save) error = MisterSdMount(shell_, 0,
		save->empty() ? MisterBlankSaveBytes(MisterCoreName(config_), stream_file) : save->size(), false, deadline);
	// End the download even after a failed word, so the core leaves it.
	const Error ended = shell_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

Error De25MisterShellCoreDriver::PrepareN64(std::vector<std::uint8_t>* rom, std::vector<std::uint8_t>* save,
	std::uint64_t deadline)
{
	if (!wide_) return {ErrorCode::core_mismatch, "the N64 core's file port is not WIDE", "identity"};
	MisterN64Game n64;
	const Error error = MisterN64Prepare(rom, &n64);
	if (!error.ok()) return error;
	const auto set = [&](unsigned low, unsigned width, unsigned value) {
		MisterOption field;
		field.low = low;
		field.width = width;
		SetField(&status_, field, value);
		SetField(&chosen_, field, value);
	};
	// The bits Main_MiSTer sets from its database, and pad 1's pak (none, or
	// the first of transfer, controller and rumble the game uses).
	set(65, 4, n64.cic);
	set(70, 1, n64.small_ram);
	set(71, 1, n64.controller_pak);
	set(72, 1, n64.rumble_pak);
	set(73, 1, n64.transfer_pak);
	set(74, 1, n64.clock);
	set(75, 3, n64.save);
	set(79, 2, n64.pal);
	set(49, 3, n64.controller_pak ? 2 : n64.rumble_pak ? 3 : 0);
	EmitDiagnostic(kDiagnosticLayerFpga, "mister_n64.game", "info",
		{DiagnosticString("database", n64.known ? "known" : "unknown"), DiagnosticString("cic", std::to_string(n64.cic)),
		 DiagnosticString("save", std::to_string(n64.save)), DiagnosticString("region", n64.pal ? "pal" : "ntsc")});
	// The paks must be formatted, so a new game's image is made here.
	if (save && save->empty()) *save = MisterN64BlankSave(n64);
	return Status(false, deadline);
}

Error De25MisterShellCoreDriver::SendFile(std::uint8_t index, const std::uint8_t* data, std::size_t size,
	std::uint64_t deadline)
{
	// user_io_set_index, then the bytes between user_io_set_download(1) and
	// (0), as LoadMedia sends a file.
	Error error = shell_.Exchange(kFileIoTarget, {0x55, index}, nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < size;) {
		const std::size_t end = std::min(size, offset + kFileCommandBytes);
		std::vector<std::uint16_t> words{0x54};
		while (offset < end) {
			std::uint16_t word = data[offset++];
			if (wide_ && offset < end) word |= std::uint16_t(data[offset++]) << 8;
			words.push_back(word);
		}
		error = shell_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	const Error ended = shell_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

Error De25MisterShellCoreDriver::Download(std::uint8_t index, const std::vector<std::uint16_t>& words,
	std::uint64_t deadline)
{
	// user_io_set_index, then one transfer between user_io_set_download(1)
	// and (0), as Main_MiSTer's Neo Geo loader sends each part.
	Error error = shell_.Exchange(kFileIoTarget, {0x55, index}, nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	if (error.ok()) {
		std::vector<std::uint16_t> request{0x54};
		request.insert(request.end(), words.begin(), words.end());
		error = shell_.Exchange(kFileIoTarget, request, nullptr, deadline);
	}
	const Error ended = shell_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

Error De25MisterShellCoreDriver::LoadNeoGeo(const std::vector<std::uint8_t>& container, std::uint64_t deadline)
{
	if (!wide_) return {ErrorCode::core_mismatch, "the NEOGEO core's file port is not WIDE", "identity"};
	unsigned chips = 1;
	Error error = shell_.SdramChips(&chips);
	if (!error.ok()) return error;
	MisterNeoGeoLoad load;
	error = MisterNeoGeoPlan(container, chips * kMisterNeoGeoSdramChipBytes, &load);
	if (!error.ok()) return error;
	// Main_MiSTer holds the core in reset through the load, and the core
	// latches its system type (bit 1, MVS) there.
	status_[0] = std::uint16_t((status_[0] & ~0x2) | (load.mvs ? 0x2 : 0));
	error = Status(true, deadline);
	// On an image with both chips, Main's UIO_SET_MEMSZ for a 128 MB module
	// (sdram_sz: bit 15 a known size, 3 the 128 MB code), which the core
	// latches in that reset. Its controller sends addresses from 64 MiB to
	// the second chip either way.
	if (error.ok() && chips == 2) error = shell_.Exchange(kUserIoTarget, {0x31, 0x8003}, nullptr, deadline);
	// neogeo_romset_tx: a first record with only cd_en (off), the parts, then
	// the cartridge's configuration.
	if (error.ok()) error = Download(10, MisterNeoGeoConfigRecord(0), deadline);
	constexpr std::size_t kStep = kFileCommandBytes;
	std::vector<std::uint16_t> words;
	for (const MisterNeoGeoSection& section : load.sections) {
		if (!error.ok()) break;
		error = shell_.Exchange(kFileIoTarget, {0x55, section.index}, nullptr, deadline);
		if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
		// The LO ROM takes a byte a word, so half a step's bytes.
		const std::size_t step = section.kind == MisterNeoGeoKind::bytes ? kStep / 2 : kStep;
		for (std::size_t at = 0; error.ok() && at < section.padded; at += step) {
			MisterNeoGeoWords(container, section, at, std::min(step, section.padded - at), &words);
			words.insert(words.begin(), 0x54);
			error = shell_.Exchange(kFileIoTarget, words, nullptr, deadline);
		}
		// End the download even after a failed word, so the core leaves it.
		const Error ended = shell_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
		if (error.ok()) error = ended;
	}
	if (error.ok()) error = Download(10, MisterNeoGeoConfigRecord(load.config), deadline);
	// The core runs once the load is whole, as after neogeo_romset_tx.
	if (error.ok()) error = Status(false, deadline);
	return error;
}

Error De25MisterShellCoreDriver::LoadArcade(const std::vector<std::uint8_t>& stream,
	const std::vector<std::uint8_t>* save, std::uint64_t deadline)
{
	MisterArcadeLoad load;
	Error error = MisterArcadePlan(stream, &load);
	if (!error.ok()) return error;
	turn_ = load.turn;
	SetJoystickMap(load.button_names, load.button_defaults);
	pause_ = MisterPauseButton(config_, load.button_names, joystick_);
	// Main_MiSTer holds an arcade core in reset until its MRA is sent. Most of
	// these cores do not reset on a download themselves.
	error = Status(true, deadline);
	for (const MisterArcadeDownload& download : load.downloads) {
		if (!error.ok()) return error;
		error = SendFile(download.index, stream.data() + download.offset, download.size, deadline);
	}
	// The NVRAM goes last, as Main_MiSTer sends it. The core puts high scores
	// into game RAM itself, once the game has set up its table there.
	if (error.ok() && save && !save->empty())
		error = SendFile(load.nvram_index, save->data(), std::min(save->size(), load.nvram_size), deadline);
	if (error.ok()) error = Status(false, deadline);
	if (error.ok() && save)
		nvram_.reset(new ArcadeNvram{load.nvram_index, load.nvram_size, *save, shell_.NowMs()});
	return error;
}

Error De25MisterShellCoreDriver::LoadPceDisc(const std::vector<std::uint8_t>& card,
	std::unique_ptr<MisterPceDisc> disc, std::uint64_t deadline)
{
	// Check the port before retiring a working disc. The original PCE shell
	// offers S0,ISO and cannot interpret a mixed disc's table of contents.
	{
		std::lock_guard<std::mutex> lock(mutex_);
		if (!identified_) return Unidentified();
		if (!disc || card.size() != kPceCdBiosBytes)
			return {ErrorCode::invalid_request, "invalid PC Engine CD launch", "request"};
		std::uint16_t mask = 0;
		const Error error = OsdMask(&mask, deadline);
		if (!error.ok()) return error;
		MisterFileEntry file;
		MisterMountEntry drive;
		if (!wide_ || !CaseEqual(MisterCoreName(config_), "PCE") ||
			!MisterFirstFileEntry(config_, mask, &file, "pce") || file.slot || !TakesExtension(file.extensions, "pce") ||
			!MisterMountFor(config_, mask, disc->extension(), &drive) || drive.slot)
			return {ErrorCode::unsupported_interface, "PC Engine core lacks this CD drive", "request"};
	}
	Error error = RetireMedia(deadline);
	if (!error.ok()) return error;
	std::lock_guard<std::mutex> lock(mutex_);
	file_sent_ = true;
	// Keep the CPU in reset until both the System Card and drive are ready.
	error = Status(true, deadline);
	if (error.ok()) error = SendFile(0, card.data(), card.size(), deadline);
	if (error.ok()) error = MisterSdMount(shell_, 0, disc->size(), true, deadline);
	if (error.ok()) error = Status(false, deadline);
	if (!error.ok()) return error;
	pce_disc_ = std::move(disc);
	StartSd();
	return {};
}

Error De25MisterShellCoreDriver::Load32XCartridge(const std::vector<std::uint8_t>& bytes,
	const std::string& base_media_id, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (!wide_ || shell_.minor() < 6 || !CaseEqual(MisterCoreName(config_), "MegaCD"))
		return {ErrorCode::unsupported_interface, "32X needs a wide MegaCD core with file bursts", "request"};
	if (file_sent_ || bytes.size() > kSega32XStreamBytes)
		return {ErrorCode::invalid_request, "invalid 32X cartridge launch", "request"};
	MisterBootLoad boot;
	Error error = MisterBootPlan(bytes, &boot);
	if (!error.ok()) return error;
	if (boot.roms.size() != 3 || boot.roms[0].index != 6 || boot.roms[0].size != 2048 ||
		boot.roms[1].index != 6 || boot.roms[1].size != 1024 ||
		boot.roms[2].index != 6 || boot.roms[2].size != 256)
		return {ErrorCode::invalid_request, "32X requires master, slave and vector ROMs", "request"};
	const auto* game = bytes.data() + boot.file_offset;
	const std::size_t size = bytes.size() - boot.file_offset;
	if (size < 1024 || size > kSega32XCartBytes || size % 2 || std::memcmp(game + 0x100, "SEGA 32X", 8))
		return {ErrorCode::invalid_request, "invalid 32X cartridge image", "request"};
	Sha256 hash;
	hash.Update(game, size);
	if (Sha256Hex(hash.Final()) != base_media_id)
		return {ErrorCode::invalid_request, "library cartridge digest changed", "media_data"};

	// The cartridge selects ROM mode and clears the previous expansion.
	// The adapter then accepts all three boot ROMs as one transfer in reset.
	file_sent_ = true;
	error = Status(true, deadline);
	if (error.ok()) error = shell_.SetRun(false, deadline);
	if (error.ok()) error = SendFile(0x40, game, size, deadline);
	if (error.ok()) error = SendFile(6, bytes.data() + boot.roms.front().offset, kSega32XBootBytes, deadline);
	if (error.ok()) error = shell_.SetRun(true, deadline);
	if (error.ok()) error = Status(false, deadline);
	return error;
}

Error De25MisterShellCoreDriver::LoadMegaCd(const std::vector<std::uint8_t>& bios,
	std::unique_ptr<RawCdFile> media, std::vector<std::uint8_t>& backup, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (!wide_ || shell_.minor() < 6 || !CaseEqual(MisterCoreName(config_), "MegaCD"))
		return {ErrorCode::unsupported_interface, "Sega CD needs a wide MegaCD core with file bursts", "request"};
	if (file_sent_ || !media || bios.size() != kMegaCdBiosBytes || backup.size() != kMegaCdBackupBytes)
		return {ErrorCode::invalid_request, "invalid Sega CD launch", "request"};
	// The CD drive and backup slot are bound to this session. A partial
	// transfer must also start afresh, with the CPU still held in reset.
	file_sent_ = true;
	// The adapter only accepts file 6 under emu.RESET. Status bit 0
	// resets the console but does not assert the shell's execution hold.
	const bool expansion = !media->boot().empty();
	auto drive = std::make_unique<MisterMegaCd>(shell_, std::move(media));
	Error error = Status(true, deadline);
	if (error.ok() && expansion) error = shell_.SetRun(false, deadline);
	if (error.ok()) error = drive->Mount(bios, backup, deadline);
	if (error.ok() && expansion) error = shell_.SetRun(true, deadline);
	if (error.ok()) error = Status(false, deadline);
	if (!error.ok()) return error;
	megacd_ = std::move(drive);
	StartSd();
	return {};
}

Error De25MisterShellCoreDriver::LoadPsxDisc(const std::vector<std::uint8_t>& bios,
	std::unique_ptr<RawCdFile> media, std::vector<std::uint8_t> memcard, std::uint64_t deadline)
{
	StopSd();
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (!CaseEqual(MisterCoreName(config_), "PSX"))
		return {ErrorCode::unsupported_interface, "MiSTer core is not the PSX core", "request"};
	if (!media) return {ErrorCode::invalid_request, "PSX launch requires a raw disc", "request"};
	psx_.reset(new MisterPsxDisc(shell_, wide_, std::move(media), std::move(memcard)));
	EmitDiagnostic(kDiagnosticLayerFpga, "mister_psx.disc", "info",
		{DiagnosticString("game_id", psx_->game_id()),
		 DiagnosticString("region", std::to_string(unsigned(psx_->region())))});
	const Error error = psx_->Mount(bios, deadline);
	if (!error.ok()) {
		psx_.reset();
		return error;
	}
	StartSd();
	return {};
}

Error De25MisterShellCoreDriver::ReadBackup(std::vector<std::uint8_t>* bytes, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (megacd_) {
		if (!bytes) return {ErrorCode::invalid_request, "missing Sega CD backup destination", "media_data"};
		// Hold the backup request (bit 17) through all sixteen writes.
		// Keep the previous save if any sector or the release fails.
		std::vector<std::uint8_t> snapshot(kMegaCdBackupBytes);
		Error error = SendStatus(false, 17, deadline);
		if (error.ok()) error = MisterFixedBackup(shell_, true, false, snapshot, deadline);
		const Error cleared = Status(false, deadline);
		if (!error.ok()) return error;
		if (!cleared.ok()) return cleared;
		*bytes = std::move(snapshot);
		return {};
	}
	if (psx_) return ReadPsxCard(bytes, deadline);
	if (save_) return ReadCartridgeSave(bytes, deadline);
	if (disk_ && !disk_->read_only()) return ReadDisk(bytes, deadline);
	if (nvram_) return ReadNvram(bytes, deadline);
	return {ErrorCode::unsupported_interface, "cartridge backup unavailable", "media_data"};
}

Error De25MisterShellCoreDriver::ReadPsxCard(std::vector<std::uint8_t>* bytes, std::uint64_t deadline)
{
	// PSX_MiSTer's menu mask: bit 10 a changed card, bit 12 a save in progress.
	constexpr std::uint16_t kPending = 1u << 10, kSaving = 1u << 12;
	Error error = PulseStatus(13, deadline);
	for (int quiet = 0; error.ok() && quiet < 2;) {
		std::uint16_t mask = 0;
		error = OsdMask(&mask, deadline);
		if (!error.ok()) break;
		quiet = !(mask & (kPending | kSaving)) ? quiet + 1 : 0;
		// The core writes the card through the SD slot while it saves.
		error = PollSd(deadline);
		if (error.ok() && shell_.NowMs() >= deadline) error = Deadline();
	}
	if (error.ok()) *bytes = psx_->memcard();
	return error;
}

Error De25MisterShellCoreDriver::ReadDisk(std::vector<std::uint8_t>* bytes, std::uint64_t deadline)
{
	// Sectors of one write follow each other within microseconds. The core may
	// go on reading: its drive keeps turning.
	constexpr std::uint64_t kQuietMs = 50;
	Error error;
	std::size_t writes = disk_->writes();
	std::uint64_t last = shell_.NowMs();
	while (error.ok() && shell_.NowMs() - last < kQuietMs) {
		error = PollSd(deadline);
		if (disk_->writes() != writes) {
			writes = disk_->writes();
			last = shell_.NowMs();
		}
		if (error.ok() && shell_.NowMs() >= deadline) error = Deadline();
	}
	// A disk nobody has written has no save of its own.
	if (error.ok()) *bytes = writes ? disk_->image() : disk_save_;
	return error;
}

Error De25MisterShellCoreDriver::ReadNvram(std::vector<std::uint8_t>* bytes, std::uint64_t deadline)
{
	// Until a game has written its first table its RAM holds what its self
	// test left there. With a save the core itself waits for the table.
	constexpr std::uint64_t kFirstTableMs = 10000;
	*bytes = nvram_->saved;
	if (nvram_->saved.empty() && shell_.NowMs() - nvram_->started_ms < kFirstTableMs) return {};
	// hiscore.v copies the scores out of game RAM when the menu opens, two
	// passes of a few core clocks a byte with the game held.
	const std::uint64_t copied = shell_.NowMs() + 20 + nvram_->size / 1024;
	Error error = shell_.SetOsd(true, deadline);
	while (error.ok() && shell_.NowMs() < copied) {
		if (shell_.NowMs() >= deadline) error = Deadline();
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
	const Error closed = shell_.SetOsd(false, deadline);
	if (error.ok()) error = closed;
	// Main_MiSTer's upload: the index, 0xaa for the direction, then a word out
	// for each word in.
	if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x55, nvram_->index}, nullptr, deadline);
	if (error.ok()) error = shell_.Exchange(kFileIoTarget, {0x53, 0xaa}, nullptr, deadline);
	if (!error.ok()) return error;
	std::vector<std::uint16_t> request(1 + (wide_ ? (nvram_->size + 1) / 2 : nvram_->size)), words;
	request[0] = 0x54;
	error = shell_.Exchange(kFileIoTarget, request, &words, deadline);
	const Error ended = shell_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok()) error = ended;
	if (!error.ok()) return error;
	std::vector<std::uint8_t> image;
	for (std::size_t i = 1; i < words.size(); ++i) {
		image.push_back(std::uint8_t(words[i]));
		if (wide_) image.push_back(std::uint8_t(words[i] >> 8));
	}
	image.resize(nvram_->size);
	// The core has copied nothing yet, or the game's table is still blank.
	if (std::any_of(image.begin(), image.end(), [](std::uint8_t byte) { return byte != 0; }))
		*bytes = nvram_->saved = std::move(image);
	return {};
}

Error De25MisterShellCoreDriver::ServeSave(bool* served, std::uint64_t deadline)
{
	const std::uint64_t asked = shell_.NowMs(), read = save_->read_bytes();
	const Error error = MisterSdServe(shell_, wide_, *save_, served, deadline);
	if (save_->read_bytes() != read) save_read_ms_ = shell_.NowMs();
	else if (save_->writes() || (read && asked - save_read_ms_ >= kSaveQuietMs)) save_loaded_ = true;
	return error;
}

bool De25MisterShellCoreDriver::StuckInSaveLoad() const
{
	return !save_loaded_ && save_->read_bytes() > kMisterSaveMaximumBytes;
}

Error De25MisterShellCoreDriver::SettleSave(std::uint64_t deadline)
{
	Error error;
	std::uint64_t last = shell_.NowMs();
	while (error.ok() && !StuckInSaveLoad() && shell_.NowMs() - last < kSaveQuietMs) {
		bool served = false;
		error = ServeSave(&served, deadline);
		if (served) last = shell_.NowMs();
		if (error.ok() && shell_.NowMs() >= deadline) error = Deadline();
	}
	return error;
}

Error De25MisterShellCoreDriver::ReadCartridgeSave(std::vector<std::uint8_t>* bytes, std::uint64_t deadline)
{
	// A core still reading its save after the load ignores the trigger; let
	// that end first. One that never ends it has not run the game: it has no
	// newer save to lose, and Stop must be able to end it.
	constexpr std::uint64_t kFirstWriteMs = 1000;
	Error error = SettleSave(deadline);
	if (error.ok() && StuckInSaveLoad()) {
		EmitDiagnostic(kDiagnosticLayerFpga, "mister_shell.save", "warn",
			{DiagnosticString("message", "the core never finished reading its save; the last one stays")});
		*bytes = save_->image();
		return {};
	}
	std::uint16_t mask = 0;
	if (error.ok()) error = OsdMask(&mask, deadline);
	MisterSaveEntry entry;
	if (error.ok() && MisterSaveTrigger(config_, mask, &entry) && !entry.disabled) {
		const std::size_t before = save_->writes();
		error = PulseStatus(entry.status_bit, deadline);
		const std::uint64_t first = std::min(deadline, shell_.NowMs() + kFirstWriteMs);
		while (error.ok() && save_->writes() == before && shell_.NowMs() < first) error = PollSd(deadline);
		if (error.ok() && save_->writes() != before) error = SettleSave(deadline);
		// A hidden entry may be out of use; an offered one must save. The N64
		// core writes only a save the game has changed (savemem's
		// changePending), so its silence is an unchanged save.
		else if (error.ok() && !entry.hidden && !CaseEqual(MisterCoreName(config_), "N64"))
			error = {ErrorCode::save_failed, "MiSTer core did not write its battery RAM", "media_data"};
	}
	if (error.ok()) *bytes = save_->image();
	return error;
}

CoreDriverResult De25MisterShellCoreDriver::Start(const CoreDriverContext&, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return {Unidentified(), false, {}};
	Error error = shell_.SetRun(true, deadline);
	if (error.ok()) error = Status(false, deadline);
	if (error.ok()) SetAudioRunning(true);
	CoreDriverResult result{error, true, {}};
	result.execution_may_have_run = true;
	return result;
}

void De25MisterShellCoreDriver::SetAudioRunning(bool running)
{
	std::lock_guard<std::mutex> lock(audio_mutex_);
	audio_running_ = running;
}

Hardware::AudioCaptureFifoRead De25MisterShellCoreDriver::ReadAudioCaptureFifo(
	std::int16_t* stereo_out, std::size_t max_frames, std::size_t* frames_read, bool clear_first)
{
	if (frames_read) *frames_read = 0;
	if (!stereo_out || max_frames == 0 || !frames_read)
		return Hardware::AudioCaptureFifoRead::unavailable;
	std::unique_lock<std::mutex> lock(audio_mutex_, std::try_to_lock);
	if (!lock.owns_lock()) return Hardware::AudioCaptureFifoRead::busy;
	if (!audio_running_)
		return Hardware::AudioCaptureFifoRead::unavailable;
	return shell_.ReadAudioCaptureFifo(stereo_out, max_frames, frames_read, clear_first);
}

} } // namespace mister::native
