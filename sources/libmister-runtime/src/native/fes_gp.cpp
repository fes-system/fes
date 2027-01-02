// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/atari_st_geometry.hpp"

#include "native/fes_gp.hpp"
#include "native/artifacts.hpp"

#include "native/pc386_machine.hpp"
#include "native/machine_record.hpp"
#include "native/core_package.hpp"
#include "native/de25_core_contract.hpp"
#include "native/generated/de10_nano.hpp"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/generated/fes_de25_computer.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/hardware.hpp"
#include "native/linux/mmio.hpp"

#include <algorithm>
#include <array>
#include <cerrno>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <limits>
#include <string>
#include <utility>
#include <vector>

namespace mister {
namespace native {
namespace {

using namespace generated;

constexpr std::uint64_t kExchangeTimeoutMs = 100u;
constexpr std::uint64_t kDiscoveryTimeoutMs = 2000u;
// The $0347 patch copies at most one byte per ce_cpu_p, and ce_cpu_p is one
// pulse per 16 cycles of the 52 MHz system clock. A full 16384-byte blob is
// 16384 * 16 / 52e6 seconds (5.034 ms). Cores sealed before media_busy cannot
// report that the copy is running; a legal media begin is what clears
// readiness, so it has to wait until a copy already in progress has finished.
constexpr std::uint64_t kLegacyLoaderCopyBoundMs = 8u;
constexpr std::uint32_t kResponseVariableMask =
	FesGpAckMask | FesGpErrorMask | FesGpResponseMask;
constexpr std::uint32_t kResponseFixedMask = ~kResponseVariableMask;

std::uint64_t MonotonicWallNs()
{
	struct timespec stamp = {};
	if (clock_gettime(CLOCK_MONOTONIC, &stamp) != 0) std::abort();
	return static_cast<std::uint64_t>(stamp.tv_sec) * 1000000000u +
		static_cast<std::uint64_t>(stamp.tv_nsec);
}

std::uint64_t MonotonicWallMs()
{
	return MonotonicWallNs() / 1000000u;
}

void SleepOneMillisecond()
{
	struct timespec remaining = {};
	remaining.tv_nsec = 1000000L;
	while (nanosleep(&remaining, &remaining) != 0) {
		if (errno != EINTR) return;
	}
}

constexpr std::uint32_t FieldUnit(std::uint32_t mask)
{
	return mask & (~mask + 1u);
}

constexpr std::uint32_t FieldMaximum(std::uint32_t mask)
{
	return mask / FieldUnit(mask);
}

constexpr std::uint32_t EncodeField(std::uint32_t value, std::uint32_t mask)
{
	return value * FieldUnit(mask);
}

static_assert((FesGpSignature & kResponseVariableMask) == 0,
	"FES GP response signature overlaps generated variable fields");
static_assert(FieldMaximum(FesGpOpcodeMask) < 0xffu,
	"FES GP opcode admission needs a wider API type");
static_assert(FieldMaximum(FesGpIndexMask) == 0xffu,
	"FES GP index mask does not match its API type");
static_assert(FieldMaximum(FesGpArgumentMask) == 0xffffu,
	"FES GP argument mask does not match its API type");
static_assert(FesGpIdentityBuildIDStartIndex + 8u <= FesGpIdentityWordCount,
	"FES GP generated identity layout cannot hold the build ID");

// Application media deliberately reuses the computer codec, but never its
// keyboard opcode or ABI identity. Detect contract drift before building a driver.
static_assert(FesApplicationOpcodeIdentity == FesGpOpcodeIdentity &&
	FesApplicationOpcodeExecution == FesGpOpcodeGameplay &&
	FesApplicationOpcodeButtons == FesGpOpcodeButtons &&
	FesApplicationButtonMask == FesGpButtonMask &&
	FesApplicationOpcodeMediaBegin == FesSimpleComputerOpcodeMediaBegin &&
	FesApplicationOpcodeMediaData == FesSimpleComputerOpcodeMediaData &&
	FesApplicationOpcodeMediaCommit == FesSimpleComputerOpcodeMediaCommit &&
	FesApplicationOpcodeMediaStreamInfo == FesSimpleComputerOpcodeMediaStreamInfo &&
	FesApplicationOpcodeMediaStreamBegin == FesSimpleComputerOpcodeMediaStreamBegin &&
	FesApplicationOpcodeMediaStreamChunk == FesSimpleComputerOpcodeMediaStreamChunk &&
	FesApplicationOpcodeMediaStreamData == FesSimpleComputerOpcodeMediaStreamData &&
	FesApplicationOpcodeMediaStreamCommit == FesSimpleComputerOpcodeMediaStreamCommit &&
	FesApplicationOpcodeMediaStreamAbort == FesSimpleComputerOpcodeMediaStreamAbort,
	"application codec requires matching shared control and media opcodes");

// fes.computer shares the FES GP transport, identity layout and execution
// control; only its tag, capabilities and remaining opcodes are its own.
static_assert(FesComputerSignature == FesGpSignature &&
	FesComputerRequestMask == FesGpRequestMask && FesComputerOpcodeMask == FesGpOpcodeMask &&
	FesComputerIndexMask == FesGpIndexMask && FesComputerArgumentMask == FesGpArgumentMask &&
	FesComputerAckMask == FesGpAckMask && FesComputerErrorMask == FesGpErrorMask &&
	FesComputerResponseMask == FesGpResponseMask &&
	FesComputerIdentityMagic0 == FesGpIdentityMagic0 &&
	FesComputerIdentityMagic1 == FesGpIdentityMagic1 &&
	FesComputerTransportMajor == FesGpTransportMajor &&
	FesComputerTransportMinor == FesGpTransportMinor &&
	FesComputerIdentityAbiTagIndex == FesGpIdentityAbiTagIndex &&
	FesComputerIdentityCapabilitiesIndex == FesGpIdentityCapabilitiesIndex &&
	FesComputerIdentityBuildIDStartIndex == FesGpIdentityBuildIDStartIndex &&
	FesComputerIdentityWordCount == FesGpIdentityWordCount &&
	FesComputerIdentityCapabilitiesHighIndex == FesGpIdentityWordCount &&
	FesComputerIdentityExtendedWordCount == FesGpIdentityWordCount + 1u &&
	FesComputerOpcodeIdentity == FesGpOpcodeIdentity &&
	FesComputerOpcodeExecution == FesGpOpcodeGameplay &&
	FesComputerControlIndex == FesGpControlIndex &&
	FesComputerExecutionHoldReset == FesGpGameplayHoldReset &&
	FesComputerExecutionRelease == FesGpGameplayRelease &&
	FesComputerMediaUnitCount * FesComputerMediaInfoStride <= 0x100u &&
	FesComputerMediaChunkMaxBytes / 2u <= 0x100u,
	"fes.computer requires the shared FES GP transport and control layout");

constexpr std::uint16_t kComputerCapabilityMask = static_cast<std::uint16_t>(
	FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
	FesComputerCapabilityGamepadPorts | FesComputerCapabilityAudioPcmS16Stereo48k |
	FesComputerCapabilityMediaApple2Floppy | FesComputerCapabilityMediaSpectrumTape |
	FesComputerCapabilityMediaZx81Tape |
	FesComputerCapabilityMediaC64Disk | FesComputerCapabilityMediaAtariStFloppy |
	FesComputerCapabilityMouseRelative | FesComputerCapabilityMediaAtariStFloppyWrite |
	FesComputerCapabilityMediaZx81TapeWrite | FesComputerCapabilityMediaSpectrumDisk |
    FesComputerCapabilityMediaAtariStFloppyGeometry |
	FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityVideoSessionDisplay);
// Identity word 16 (ABI 1.1) carries capability bits 16..31.
constexpr std::uint16_t kComputerHighCapabilityMask = static_cast<std::uint16_t>(
	(FesComputerCapabilityMediaAtaDisk | FesComputerCapabilityPersistenceWords |
	 FesComputerCapabilityRtcWallClock | FesComputerCapabilityPc386Machine |
	 FesComputerCapabilityPcxtMachine | FesComputerCapabilityMachineModel |
	 FesComputerCapabilityMediaPcxtFloppy | FesComputerCapabilityMediaPcxtFloppyWrite |
	 FesComputerCapabilityMediaPcFloppy | FesComputerCapabilityKeyboardEvents |
	 FesComputerCapabilityMediaC64DiskWrite | FesComputerCapabilityMediaC64Tape |
	 FesComputerCapabilityMediaAtapiCd) >> 16);

std::uint64_t AddDeadline(std::uint64_t now, std::uint64_t duration)
{
	const std::uint64_t maximum = std::numeric_limits<std::uint64_t>::max();
	return now > maximum - duration ? maximum : now + duration;
}

Error Io(const std::string& message)
{
	return {ErrorCode::io_failed, message};
}

Error WithPhase(Error error, const char* phase)
{
	if (!error.ok() && error.phase.empty()) error.phase = phase;
	return error;
}

Error Mismatch(const std::string& message, std::string expected = {},
	std::string observed = {})
{
	return {ErrorCode::core_mismatch, message, "identity",
		std::move(expected), std::move(observed)};
}

Error C64MediaLimits(const std::string& id, std::uint32_t minimum, std::uint32_t maximum)
{
	if (id == FesComputerInterfaceMediaC64DiskID &&
		(minimum != FesComputerC64DiskBytes || maximum != FesComputerC64DiskBytes))
		return Mismatch("C64 disk requires a 35-track D64 image");
	if (id == FesComputerInterfaceMediaC64TapeID &&
		(minimum != FesComputerC64TapeMinBytes || maximum != FesComputerC64TapeMaxBytes))
		return Mismatch("C64 TAP live limits differ from the playback contract");
	return {};
}

// Validate the immutable snapshot before Begin can detach a playing tape.
// Carry an extended pulse across reads without buffering a second whole TAP.
Error ValidateC64Tape(const ComputerMediaSnapshot& media, Clock& clock, std::uint64_t deadline)
{
	std::array<std::uint8_t, 4096> buf;
	Error error = media.Read(0, buf.data(), 20, clock, deadline);
	if (!error.ok()) return error;
	const auto length = buf[16] | (buf[17] << 8) | (buf[18] << 16) |
		(static_cast<std::uint32_t>(buf[19]) << 24);
	if (std::memcmp(buf.data(), "C64-TAPE-RAW", 12) || buf[12] > 1 || buf[13] != 0 ||
		buf[14] > 3 || buf[15] != 0 || length != media.size() - 20)
		return {ErrorCode::invalid_request, "invalid C64 TAP header or length", "request"};
	if (buf[12] == 0) return {};
	unsigned remaining = 0, nonzero = 0;
	for (std::uint32_t offset = 20; offset < media.size();) {
		const auto count = std::min<std::uint32_t>(buf.size(), media.size() - offset);
		error = media.Read(offset, buf.data(), count, clock, deadline);
		if (!error.ok()) return error;
		for (std::uint32_t i = 0; i < count; ++i) {
			if (remaining != 0) {
				nonzero |= buf[i];
				if (--remaining == 0 && !nonzero)
					return {ErrorCode::invalid_request, "empty C64 TAP pulse", "request"};
			} else if (buf[i] == 0) {
				remaining = 3;
				nonzero = 0;
			}
		}
		offset += count;
	}
	if (remaining) return {ErrorCode::invalid_request, "truncated C64 TAP pulse", "request"};
	return {};
}

bool ExchangeTransportGlitch(const Error& error)
{
	if (error.code != ErrorCode::io_failed) return false;
	const std::string& message = error.message;
	return message.find("FES GP exchange state is ambiguous") != std::string::npos ||
		message.find("FES GP exchange deadline exceeded") != std::string::npos ||
		message.find("FES GP response stability deadline exceeded") != std::string::npos ||
		message.find("unstable FES GP response") != std::string::npos ||
		message.find("invalid FES GP response signature") != std::string::npos;
}

bool CommandRejected(const Error& error, std::uint32_t code)
{
	return error.code == ErrorCode::io_failed &&
		error.message == "FES GP command rejected with response " + std::to_string(code);
}

bool HexNibble(char value, unsigned* output)
{
	if (value >= '0' && value <= '9') *output = static_cast<unsigned>(value - '0');
	else if (value >= 'a' && value <= 'f')
		*output = static_cast<unsigned>(value - 'a' + 10);
	else return false;
	return true;
}

bool BuildWords(const std::string& build_id, std::vector<std::uint16_t>* words)
{
	if (build_id.size() != 32 || words == nullptr) return false;
	words->clear();
	for (std::size_t offset = 0; offset < build_id.size(); offset += 4) {
		unsigned a = 0, b = 0, c = 0, d = 0;
		if (!HexNibble(build_id[offset], &a) || !HexNibble(build_id[offset + 1], &b) ||
			!HexNibble(build_id[offset + 2], &c) || !HexNibble(build_id[offset + 3], &d))
			return false;
		const std::uint16_t first = static_cast<std::uint16_t>((a << 4) | b);
		const std::uint16_t second = static_cast<std::uint16_t>((c << 4) | d);
		words->push_back(static_cast<std::uint16_t>(first | (second << 8)));
	}
	return true;
}

std::string BuildId(const std::vector<std::uint16_t>& words)
{
	static const char hex[] = "0123456789abcdef";
	std::string result;
	for (std::size_t index = FesGpIdentityBuildIDStartIndex;
		index < words.size(); ++index) {
		const std::uint16_t word = words[index];
		for (unsigned shift : {0u, 8u}) {
			const unsigned byte = (word >> shift) & 0xffu;
			result.push_back(hex[byte >> 4]);
			result.push_back(hex[byte & 0x0fu]);
		}
	}
	return result;
}

std::string WordEvidence(std::size_t index, std::uint16_t value)
{
	return "identity[" + std::to_string(index) + "]=" +
		std::to_string(value);
}

} // namespace

FesGp::FesGp(Mmio& mmio, Clock& clock, FesGpTransport transport)
	: mmio_(mmio), clock_(clock), transport_(transport),
	  command_address_(transport == FesGpTransport::de25_computer ?
		FesDe25ComputerGpoOffset :
		transport == FesGpTransport::de25_pr_bridge ? 0x00u : generated::kFpgaGpoAddress),
	  response_address_(transport == FesGpTransport::de25_computer ?
		FesDe25ComputerGpiOffset :
		transport == FesGpTransport::de25_pr_bridge ? 0x04u : generated::kSpiGpiAddress) {}

void FesGp::BeginSession()
{
	std::lock_guard<std::mutex> lock(mutex_);
	request_toggle_ = false;
	// A DE25 transport fault cannot be cleared by a software session boundary.
	// The lifecycle must discard the uncertain hardware context.
	if (transport_ == FesGpTransport::de10_gp) poisoned_ = false;
}

bool FesGp::Poisoned()
{
	std::lock_guard<std::mutex> lock(mutex_);
	return poisoned_;
}

Error FesGp::PlayMenuAudio(const std::int16_t* pcm48k_stereo, std::size_t frames)
{
	if (!pcm48k_stereo || frames == 0u) return {};
	if (frames > 2048u) frames = 2048u;
	std::unique_lock<std::mutex> lock(mutex_, std::try_to_lock);
	if (!lock.owns_lock()) return {};
	if (poisoned_)
		return {ErrorCode::unsupported_interface, "GP mailbox poisoned", "menu"};
	if (transport_ != FesGpTransport::de25_pr_bridge)
		return {ErrorCode::unsupported_interface, "menu audio unsupported on transport", "menu"};
	std::uint32_t csr = 0;
	Error err = mmio_.Read32(0x0cu, &csr);
	if (!err.ok()) return err;
	if ((csr >> 16) != 0x4d41u)
		return {ErrorCode::unsupported_interface, "PR shell lacks menu audio FIFO", "menu"};
	err = mmio_.Write32(0x08u, 0x01u);
	if (!err.ok()) return err;
	for (std::size_t i = 0; i < frames; ++i) {
		const std::uint32_t left = static_cast<std::uint16_t>(pcm48k_stereo[i * 2u]);
		const std::uint32_t right = static_cast<std::uint16_t>(pcm48k_stereo[i * 2u + 1u]);
		err = mmio_.Write32(0x0cu, (left << 16) | right);
		if (!err.ok()) return err;
	}
	return {};
}

Error FesGp::WaitVideoReady(std::uint64_t deadline)
{
 std::lock_guard<std::mutex> lock(mutex_);
 if(transport_!=FesGpTransport::de25_computer)
  return {ErrorCode::unsupported_interface,"FPGA readiness is a DE25 transport operation","video"};
 if(poisoned_)return Io("FES GP exchange state is ambiguous");
 auto last=clock_.NowMs();
 if(last>=deadline)return Io("FES GP DE25 video deadline exceeded");
 const auto end=clock_.MonotonicNs()+std::min<std::uint64_t>(deadline-last,120000)*1000000u;
 auto timely=[&]() -> Error {
  const auto now=clock_.NowMs();
  if(now<last||now>=deadline||clock_.MonotonicNs()>=end)
   return Io("FES GP DE25 video deadline exceeded");
  last=now;return {};
 };
 auto read=[&](std::uint32_t offset,std::uint32_t* value) -> Error {
  Error e=timely();if(e.ok())e=mmio_.Read32(offset,value);
  return e.ok()?timely():e;
 };
 for(;;) {
  std::uint32_t identity=0,version=0,status=0,fault=0,video=0;
  Error e=read(FesDe25ComputerIdOffset,&identity);
  if(e.ok())e=read(FesDe25ComputerVersionOffset,&version);
  if(e.ok())e=read(FesDe25ComputerStatusOffset,&status);
  if(e.ok())e=read(FesDe25ComputerFaultOffset,&fault);
  if(e.ok()&&(identity!=FesDe25ComputerIdentity||version!=FesDe25ComputerVersion||
      status!=FesDe25ComputerStatusReady||fault))
   e=Io("FES GP DE25 video bridge identity or idle health differs");
  if(e.ok())e=read(FesDe25ComputerVideoStatusOffset,&video);
  if(e.ok()&&(video&~FesDe25ComputerVideoReady))e=Io("FES GP DE25 video readiness has unknown bits");
  if(!e.ok()){poisoned_=true;return e;}
  if(video&FesDe25ComputerVideoReady)return {};
  SleepOneMillisecond();
 }
}

Error FesGp::Recover(const CoreDescriptor& identity, std::uint64_t deadline)
{
	Error error = Realign(deadline);
	return error.ok() ? Identify(identity, deadline) : error;
}

Error FesGp::Realign(std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!poisoned_) return {};
	if (transport_ == FesGpTransport::de25_computer ||
		transport_ == FesGpTransport::de25_pr_bridge)
		return Io("FES GP DE25 transport uncertainty requires a new hardware context");
	if (clock_.NowMs() >= deadline)
		return Io("FES GP exchange deadline exceeded");
	std::uint32_t observed = 0;
	Error error = mmio_.Read32(response_address_, &observed);
	if (!error.ok()) return error;
	if ((observed & kResponseFixedMask) != FesGpSignature)
		return Io("invalid FES GP response signature or reserved bits");
	std::uint32_t confirmed = 0;
	error = ReadSettledResponse((observed & FesGpAckMask) != 0, deadline, &confirmed);
	if (!error.ok()) return error;
	request_toggle_ = (confirmed & FesGpAckMask) != 0;
	poisoned_ = false;
	return {};
}

Error FesGp::ReadSettledResponse(bool acknowledged, std::uint64_t deadline,
	std::uint32_t* response)
{
	const std::uint64_t now = clock_.NowMs();
	if (now >= deadline) return Io("FES GP response stability deadline exceeded");
	// HPS observes the FPGA response asynchronously. Keep the original GPO
	// held, allow one microsecond after observing ACK, then require two equal
	// complete samples. This is response sampling, never command replay.
	constexpr std::uint64_t kSettlingGuardNs = 1000u;
	const std::uint64_t started = clock_.MonotonicNs();
	const std::uint64_t wall_bound = std::min(deadline - now, kExchangeTimeoutMs) * 1000000u;
	const std::uint64_t guard_started = MonotonicWallNs();
	while (MonotonicWallNs() - guard_started < kSettlingGuardNs) {}
	std::uint32_t previous = 0;
	bool have_previous = false;
	for (;;) {
		if (clock_.NowMs() >= deadline || clock_.MonotonicNs() - started >= wall_bound)
			return Io("FES GP response stability deadline exceeded");
		std::uint32_t observed = 0;
		Error error = mmio_.Read32(response_address_, &observed);
		if (!error.ok()) return error;
		if ((observed & kResponseFixedMask) != FesGpSignature)
			return Io("invalid FES GP response signature or reserved bits");
		if (((observed & FesGpAckMask) != 0) != acknowledged)
			return Io("unstable FES GP response: acknowledgement reverted");
		if (clock_.NowMs() >= deadline || clock_.MonotonicNs() - started >= wall_bound)
			return Io("FES GP response stability deadline exceeded");
		if (have_previous && observed == previous) {
			*response = observed;
			return {};
		}
		previous = observed;
		have_previous = true;
	}
}

std::uint64_t FesGp::NowMs() const
{
	return clock_.NowMs();
}

Error FesGp::WaitUntilMs(std::uint64_t absolute_ms, std::uint64_t deadline)
{
	std::uint64_t now = clock_.NowMs();
	// One extra wall millisecond covers a sleep that returns slightly late
	// and SteadyClock still reading the millisecond it just entered.
	constexpr std::uint64_t kStallSlackMs = 2u;
	std::uint64_t last_progress_wall = MonotonicWallMs();
	while (now < absolute_ms) {
		if (now >= deadline)
			return Io("FES GP exchange deadline exceeded");
		const std::uint64_t next = clock_.NowMs();
		if (next > now) {
			now = next;
			last_progress_wall = MonotonicWallMs();
			continue;
		}
		// SteadyClock truncates CLOCK_MONOTONIC to whole milliseconds, so
		// the next sample is often the same value. That is one millisecond
		// still in progress, not a stalled clock. A clock that stays flat
		// for the remaining bound has not shown that bound elapsed.
		if (next < now)
			return Io("FES GP exchange deadline exceeded");
		const std::uint64_t wall_now = MonotonicWallMs();
		const std::uint64_t remain = absolute_ms - now;
		if (wall_now - last_progress_wall >= remain + kStallSlackMs)
			return Io("FES GP exchange deadline exceeded");
		SleepOneMillisecond();
	}
	if (now >= deadline)
		return Io("FES GP exchange deadline exceeded");
	return {};
}

Error FesGp::Exchange(std::uint8_t opcode, std::uint8_t index,
	std::uint16_t argument, std::uint64_t deadline, std::uint16_t* response)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (response == nullptr) return Io("missing FES GP response output");
	if (opcode > FieldMaximum(FesGpOpcodeMask))
		return Io("FES GP opcode exceeds the wire field");
	if (poisoned_) return Io("FES GP exchange state is ambiguous");
	const std::uint64_t now = clock_.NowMs();
	if (now >= deadline) return Io("FES GP exchange deadline exceeded");
	const std::uint64_t exchange_deadline = std::min(deadline,
		AddDeadline(now, kExchangeTimeoutMs));
	const bool next_toggle = !request_toggle_;
	const std::uint32_t fields =
		EncodeField(opcode, FesGpOpcodeMask) |
		EncodeField(index, FesGpIndexMask) |
		EncodeField(argument, FesGpArgumentMask);
	if (transport_ == FesGpTransport::de25_computer)
		return ExchangeDe25(fields, exchange_deadline, response);
	if (transport_ == FesGpTransport::de25_pr_bridge)
		return ExchangeDe25PrBridge(fields, exchange_deadline, response);
	const std::uint32_t settled = fields |
		(request_toggle_ ? FesGpRequestMask : 0u);
	Error error = mmio_.Write32(command_address_, settled);
	if (!error.ok()) return error;
	request_toggle_ = next_toggle;
	error = mmio_.Write32(command_address_,
		fields | (next_toggle ? FesGpRequestMask : 0u));
	if (!error.ok()) {
		poisoned_ = true;
		return error;
	}

	bool response_seen = false;
	bool last_ack = false;
	for (;;) {
		if (clock_.NowMs() >= exchange_deadline) {
			poisoned_ = true;
			// Identify the stalled handshake without logging media arguments or
			// response data. Preserve the existing deadline and no-retry rule.
			return Io("FES GP exchange deadline exceeded: opcode=" +
				std::to_string(opcode) + " index=" + std::to_string(index) +
				" request=" + std::to_string(next_toggle) + " ack=" +
				(response_seen ? std::to_string(last_ack) : "unobserved"));
		}
		std::uint32_t observed = 0;
		error = mmio_.Read32(response_address_, &observed);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		if ((observed & kResponseFixedMask) != FesGpSignature) {
			poisoned_ = true;
			return Io("invalid FES GP response signature or reserved bits");
		}
		const bool acknowledged = (observed & FesGpAckMask) != 0;
		response_seen = true;
		last_ack = acknowledged;
		if (acknowledged != next_toggle) continue;
		std::uint32_t confirmed = 0;
		error = ReadSettledResponse(next_toggle, exchange_deadline, &confirmed);
		if (!error.ok()) {
			poisoned_ = true;
			return error;
		}
		*response = static_cast<std::uint16_t>(confirmed & FesGpResponseMask);
		if ((confirmed & FesGpErrorMask) != 0)
			return Io("FES GP command rejected with response " +
				std::to_string(*response));
		return {};
	}
}

Error FesGp::ExchangeDe25(std::uint32_t fields, std::uint64_t deadline,
	std::uint16_t* response)
{
	// Unlike the Cyclone V GP bus, this bridge accepts one atomic word only.
	// Validate its retained request and fault state around every submission.
	poisoned_ = true;
	std::uint64_t last_time = clock_.NowMs();
	if (last_time >= deadline) return Io("FES GP exchange deadline exceeded");
	const auto wall_end = clock_.MonotonicNs() + (deadline - last_time) * 1000000u;
	auto timely = [&]() -> Error {
		const auto now = clock_.NowMs();
		if (now < last_time || now >= deadline || clock_.MonotonicNs() >= wall_end)
			return Io("FES GP DE25 completion deadline exceeded");
		last_time = now;
		return {};
	};
	auto read = [&](std::uint32_t address, std::uint32_t* value) -> Error {
		Error error = timely();
		if (error.ok()) error = mmio_.Read32(address, value);
		return error.ok() ? timely() : error;
	};
	auto status = [&](bool idle) -> Error {
		std::uint32_t value = 0, fault = 0;
		Error error = read(FesDe25ComputerStatusOffset, &value);
		if (error.ok()) error = read(FesDe25ComputerFaultOffset, &fault);
		if (!error.ok()) return error;
		const auto known = FesDe25ComputerStatusReady | FesDe25ComputerStatusBusy |
			FesDe25ComputerStatusFault;
		if (fault || (value & FesDe25ComputerStatusFault) || (value & ~known) ||
			!(value & FesDe25ComputerStatusReady) ||
			(idle && (value & FesDe25ComputerStatusBusy)))
			return Io("FES GP DE25 bridge fault or invalid status");
		return {};
	};
	std::uint32_t identity = 0, version = 0, previous = 0, held = 0;
	Error error = read(FesDe25ComputerIdOffset, &identity);
	if (error.ok()) error = read(FesDe25ComputerVersionOffset, &version);
	if (!error.ok()) return error;
	if (identity != FesDe25ComputerIdentity || version != FesDe25ComputerVersion)
		return Io("FES GP DE25 bridge identity/version mismatch");
	error = status(true);
	if (error.ok()) error = read(response_address_, &previous);
	if (error.ok()) error = read(command_address_, &held);
	if (!error.ok()) return error;
	if ((previous & kResponseFixedMask) != FesGpSignature)
		return Io("invalid FES GP response signature or reserved bits");
	const bool old_ack = (previous & FesGpAckMask) != 0;
	if (((held & FesGpRequestMask) != 0) != old_ack)
		return Io("FES GP DE25 idle request/acknowledgement mismatch");
	const bool toggle = !old_ack;
	const auto word = fields | (toggle ? FesGpRequestMask : 0u);
	error = timely();
	if (error.ok()) error = mmio_.Write32(command_address_, word);
	if (!error.ok()) return error;
	error = status(false);
	if (error.ok()) error = read(command_address_, &held);
	if (!error.ok()) return error;
	if (held != word) return Io("FES GP DE25 submitted word changed");
	for (;;) {
		error = status(false);
		std::uint32_t observed = 0;
		if (error.ok()) error = read(response_address_, &observed);
		if (!error.ok()) return error;
		if ((observed & kResponseFixedMask) != FesGpSignature)
			return Io("invalid FES GP response signature or reserved bits");
		if (((observed & FesGpAckMask) != 0) != toggle) continue;
		std::uint32_t confirmed = 0;
		error = ReadSettledResponse(toggle, deadline, &confirmed);
		if (error.ok()) error = status(true);
		if (error.ok()) error = read(command_address_, &held);
		if (error.ok()) error = status(true);
		if (!error.ok()) return error;
		if (held != word) return Io("FES GP DE25 completed word changed");
		*response = static_cast<std::uint16_t>(confirmed & FesGpResponseMask);
		if ((confirmed & FesGpErrorMask) &&
			(*response < FesComputerErrorInvalidOpcode || *response > FesComputerErrorInvalidState))
			return Io("FES GP DE25 returned an unknown rejection code");
		request_toggle_ = toggle;
		poisoned_ = false;
		return (confirmed & FesGpErrorMask) ?
			Io("FES GP command rejected with response " + std::to_string(*response)) : Error{};
	}
}

Error FesGp::ExchangeDe25PrBridge(std::uint32_t fields, std::uint64_t deadline,
	std::uint16_t* response)
{
	poisoned_ = true;
	std::uint64_t last_time = clock_.NowMs();
	if (last_time >= deadline) return Io("FES GP exchange deadline exceeded");
	const auto wall_end = clock_.MonotonicNs() + (deadline - last_time) * 1000000u;
	auto timely = [&]() -> Error {
		const auto now = clock_.NowMs();
		if (now < last_time || now >= deadline || clock_.MonotonicNs() >= wall_end)
			return Io("FES GP DE25 PR bridge completion deadline exceeded");
		last_time = now;
		return {};
	};
	auto read = [&](std::uint32_t address, std::uint32_t* value) -> Error {
		Error error = timely();
		if (error.ok()) error = mmio_.Read32(address, value);
		return error.ok() ? timely() : error;
	};
	auto status = [&]() -> Error {
		std::uint32_t value = 0;
		Error error = read(0x08u, &value);
		if (!error.ok()) return error;
		if ((value & ~0x7u) || !(value & 0x1u))
			return Io("FES GP DE25 PR bridge slot is frozen or status invalid");
		return {};
	};
	std::uint32_t previous = 0;
	Error error = status();
	if (error.ok()) error = read(response_address_, &previous);
	if (!error.ok()) return error;
	if ((previous & kResponseFixedMask) != FesGpSignature)
		return Io("invalid FES GP response signature or reserved bits");
	const bool toggle = (previous & FesGpAckMask) == 0;
	const std::uint32_t word = fields | (toggle ? FesGpRequestMask : 0u);
	error = timely();
	if (error.ok()) error = mmio_.Write32(command_address_, word);
	if (!error.ok()) return error;
	std::uint32_t held = 0;
	error = read(command_address_, &held);
	if (!error.ok()) return error;
	if (held != word) return Io("FES GP DE25 PR bridge submitted word changed");
	for (;;) {
		error = status();
		std::uint32_t observed = 0;
		if (error.ok()) error = read(response_address_, &observed);
		if (!error.ok()) return error;
		if ((observed & kResponseFixedMask) != FesGpSignature)
			return Io("invalid FES GP response signature or reserved bits");
		if (((observed & FesGpAckMask) != 0) != toggle) continue;
		std::uint32_t confirmed = 0;
		error = ReadSettledResponse(toggle, deadline, &confirmed);
		if (error.ok()) error = status();
		if (error.ok()) error = read(command_address_, &held);
		if (!error.ok()) return error;
		if (held != word) return Io("FES GP DE25 PR bridge completed word changed");
		*response = static_cast<std::uint16_t>(confirmed & FesGpResponseMask);
		if ((confirmed & FesGpErrorMask) &&
			(*response < FesComputerErrorInvalidOpcode || *response > FesComputerErrorInvalidState))
			return Io("FES GP DE25 PR bridge returned an unknown rejection code");
		request_toggle_ = toggle;
		poisoned_ = false;
		return (confirmed & FesGpErrorMask) ?
			Io("FES GP command rejected with response " + std::to_string(*response)) : Error{};
	}
}

Error FesGp::SendBytes(std::uint8_t opcode, const std::uint8_t* bytes, std::size_t length,
	std::uint64_t deadline)
{
	if (bytes == nullptr || length == 0 || length > 512)
		return Io("invalid FES GP byte run");
	const std::size_t count = (length + 1) / 2;
	const auto argument = [&](std::size_t n) {
		return static_cast<std::uint16_t>(bytes[2 * n] |
			(2 * n + 1 < length ? static_cast<std::uint16_t>(bytes[2 * n + 1]) << 8 : 0));
	};
	const Error invalid = Io("invalid FES computer media acknowledgement");
	// The first word goes as a whole exchange, which proves the transport, the
	// signature and the toggle for the rest.
	std::uint16_t first = 0;
	const Error started = Exchange(opcode, 0, argument(0), deadline, &first);
	if (!started.ok()) return started;
	if (first != 0) return invalid;
	if (count == 1) return {};

	std::lock_guard<std::mutex> lock(mutex_);
	if (poisoned_) return Io("FES GP exchange state is ambiguous");
	poisoned_ = true;
	std::uint64_t word_end = 0, last_time = clock_.NowMs();
	std::uint64_t wall_end = 0;
	auto timely = [&]() -> Error {
		const auto now = clock_.NowMs();
		if (now < last_time || now >= word_end || clock_.MonotonicNs() >= wall_end)
			return Io("FES GP completion deadline exceeded");
		last_time = now;
		return {};
	};
	std::uint32_t word = 0, observed = 0;
	const bool de10 = transport_ == FesGpTransport::de10_gp;
	bool toggle = request_toggle_;
	for (std::size_t n = 1; n < count; ++n) {
		if (last_time >= deadline) return Io("FES GP exchange deadline exceeded");
		word_end = std::min(deadline, AddDeadline(last_time, kExchangeTimeoutMs));
		wall_end = clock_.MonotonicNs() + (word_end - last_time) * 1000000u;
		toggle = !toggle;
		word = EncodeField(opcode, FesGpOpcodeMask) |
			EncodeField(static_cast<std::uint8_t>(n), FesGpIndexMask) |
			EncodeField(argument(n), FesGpArgumentMask) | (toggle ? FesGpRequestMask : 0u);
		// The DE10's core samples these wires with its own clock, so the word
		// stands on them before the request changes, as in a whole exchange.
		Error error = de10 ? mmio_.Write32(command_address_, word ^ FesGpRequestMask) : Error{};
		if (error.ok()) error = mmio_.Write32(command_address_, word);
		if (!error.ok()) return error;
		do {
			error = mmio_.Read32(response_address_, &observed);
			if (error.ok()) error = timely();
			if (!error.ok()) return error;
			if ((observed & kResponseFixedMask) != FesGpSignature)
				return Io("invalid FES GP response signature or reserved bits");
		} while (((observed & FesGpAckMask) != 0) != toggle);
		// A rejected word ends the run; the settled response below says why.
		if ((observed & (FesGpErrorMask | FesGpResponseMask)) != 0) break;
	}
	Error error = ReadSettledResponse(toggle, word_end, &observed);
	if (!error.ok()) return error;
	if (!de10) {
		// The atomic bridge keeps a fault until the core is loaded again, so one look
		// covers the run. It drops every write after the fault, which ends a run too.
		const bool pr_bridge = transport_ == FesGpTransport::de25_pr_bridge;
		std::uint32_t status = 0, fault = 0, held = 0;
		error = mmio_.Read32(FesDe25ComputerStatusOffset, &status);
		if (error.ok() && !pr_bridge) error = mmio_.Read32(FesDe25ComputerFaultOffset, &fault);
		if (error.ok()) error = mmio_.Read32(command_address_, &held);
		if (error.ok()) error = timely();
		if (!error.ok()) return error;
		if (pr_bridge ? (status & ~0x7u) || !(status & 0x1u) : fault || status != FesDe25ComputerStatusReady)
			return Io(pr_bridge ? "FES GP DE25 PR bridge slot is frozen or status invalid" :
				"FES GP DE25 bridge fault or invalid status");
		if (held != word) return Io("FES GP DE25 completed word changed");
	}
	const auto response = static_cast<std::uint16_t>(observed & FesGpResponseMask);
	if ((observed & FesGpErrorMask) &&
		(response < FesComputerErrorInvalidOpcode || response > FesComputerErrorInvalidState))
		return Io("FES GP returned an unknown rejection code");
	request_toggle_ = toggle;
	poisoned_ = false;
	if (observed & FesGpErrorMask)
		return Io("FES GP command rejected with response " + std::to_string(response));
	return response != 0 ? invalid : Error{};
}

Error FesGp::Identify(const CoreDescriptor& descriptor, std::uint64_t deadline,
	bool* safe_to_quiesce, std::uint32_t* observed_capabilities,
	std::uint64_t* observed_capabilities64)
{
	if (observed_capabilities != nullptr) *observed_capabilities = 0;
	if (observed_capabilities64 != nullptr) *observed_capabilities64 = 0;
	if (safe_to_quiesce != nullptr) *safe_to_quiesce = false;
	const std::uint64_t now = clock_.NowMs();
	if (now >= deadline) return Io("FES GP discovery deadline exceeded");
	const std::uint64_t discovery_deadline = std::min(deadline,
		AddDeadline(now, kDiscoveryTimeoutMs));
	if (descriptor.abi.id == FesCoreABIID && descriptor.abi.major == FesCoreABIMajor) {
		std::vector<std::uint16_t> base(FesCoreIdentityBaseWordCount);
		for (std::uint32_t index = 0; index < FesCoreIdentityBaseWordCount; ++index) {
			const Error error = Exchange(static_cast<std::uint8_t>(FesCoreOpcodeIdentity),
				static_cast<std::uint8_t>(index), 0, discovery_deadline, &base[index]);
			if (!error.ok()) return WithPhase(error, "transport");
		}
		if (base[FesCoreIdentityMagic0Index] != FesCoreIdentityMagic0 ||
			base[FesCoreIdentityMagic1Index] != FesCoreIdentityMagic1 ||
			base[FesCoreIdentityTransportMajorIndex] != FesCoreTransportMajor ||
			base[FesCoreIdentityTransportMinorIndex] != FesCoreTransportMinor ||
			base[FesCoreIdentityAbiTagIndex] != FesCoreAbiTag ||
			base[FesCoreIdentityAbiMajorIndex] != descriptor.abi.major ||
			base[FesCoreIdentityAbiMinorIndex] != descriptor.abi.minor)
			return Mismatch("live fes.core identity does not match package",
				"fes.core 2.0 tag 6", "mismatch");
		const std::uint16_t cap_words = base[FesCoreIdentityCapWordCountIndex];
		if (cap_words < 1 || cap_words > FesCoreIdentityMaxCapWords)
			return Mismatch("live fes.core cap_word_count out of range",
				"1..16", std::to_string(cap_words));
		std::vector<std::uint16_t> build;
		if (!BuildWords(descriptor.build.id, &build))
			return Mismatch("package build ID is invalid for fes.core discovery",
				"32 lowercase hexadecimal characters", descriptor.build.id);
		for (std::size_t index = 0; index < build.size(); ++index) {
			if (base[FesCoreIdentityBuildIDStartIndex + index] != build[index])
				return Mismatch("live fes.core build ID does not match package",
					descriptor.build.id, BuildId(base));
		}
		std::uint64_t expected_caps = 0;
		for (const CoreInterface& interface : descriptor.interfaces) {
			if (!interface.required || interface.major != 1 || interface.minor != 0) continue;
			if (interface.id == FesCoreInterfaceVideoScanoutID) expected_caps |= FesCoreCapabilityVideoScanout;
			else if (interface.id == FesCoreInterfaceVideoOverlayID) expected_caps |= FesCoreCapabilityVideoOverlay;
			else if (interface.id == FesCoreInterfaceVideoBlitterID) expected_caps |= FesCoreCapabilityVideoBlitter;
			else if (interface.id == FesCoreInterfaceMemoryHpsDdrID) expected_caps |= FesCoreCapabilityMemoryHpsDdr;
			else if (interface.id == FesCoreInterfaceAudioPcmS16Stereo48kID) expected_caps |= FesCoreCapabilityAudioPcmS16Stereo48k;
			else if (interface.id == FesCoreInterfaceAudioHostPcmID) expected_caps |= FesCoreCapabilityAudioHostPcm;
			else if (interface.id == FesCoreInterfaceInputGamepadID) expected_caps |= FesCoreCapabilityInputGamepad;
			else if (interface.id == FesCoreInterfaceInputKeypadID) expected_caps |= FesCoreCapabilityInputKeypad;
			else if (interface.id == FesCoreInterfaceInputKeyboardID) expected_caps |= FesCoreCapabilityInputKeyboard;
			else if (interface.id == FesCoreInterfaceInputPointerID) expected_caps |= FesCoreCapabilityInputPointer;
			else if (interface.id == FesCoreInterfaceStorageRomLoadID) expected_caps |= FesCoreCapabilityStorageRomLoad;
			else if (interface.id == FesCoreInterfaceStorageRemovableID) expected_caps |= FesCoreCapabilityStorageRemovable;
			else if (interface.id == FesCoreInterfaceStorageBlockID) expected_caps |= FesCoreCapabilityStorageBlock;
			else if (interface.id == FesCoreInterfacePersistStateID) expected_caps |= FesCoreCapabilityPersistState;
			else if (interface.id == FesCoreInterfaceRtcWallClockID) expected_caps |= FesCoreCapabilityRtcWallClock;
		}
		std::uint64_t observed_caps = 0;
		for (std::uint16_t w = 0; w < cap_words; ++w) {
			std::uint16_t word = 0;
			const Error error = Exchange(static_cast<std::uint8_t>(FesCoreOpcodeIdentity),
				static_cast<std::uint8_t>(FesCoreIdentityCapabilitiesStartIndex + w), 0,
				discovery_deadline, &word);
			if (!error.ok()) return WithPhase(error, "transport");
			if (w < 4) observed_caps |= static_cast<std::uint64_t>(word) << (w * 16);
			else if (word != 0)
				return Mismatch("live fes.core advertised unknown high capability word",
					"0", std::to_string(word));
		}
		if (observed_caps != expected_caps)
			return Mismatch("live fes.core capabilities do not match package interfaces",
				std::to_string(expected_caps), std::to_string(observed_caps));
		if (safe_to_quiesce != nullptr) *safe_to_quiesce = true;
		if (observed_capabilities != nullptr)
			*observed_capabilities = static_cast<std::uint32_t>(observed_caps);
		if (observed_capabilities64 != nullptr)
			*observed_capabilities64 = observed_caps;
		return {};
	}
	// A fes.computer 1.1 package's identity has word 16, the second
	// capability word; every other identity is words 0..15.
	const bool extended = descriptor.abi.id == FesComputerABIID && descriptor.abi.minor >= 1;
	const std::uint32_t word_count = extended ? FesComputerIdentityExtendedWordCount :
		FesGpIdentityWordCount;
	std::vector<std::uint16_t> observed;
	for (std::uint32_t index = 0; index < word_count; ++index) {
		std::uint16_t word = 0;
		const Error error = Exchange(static_cast<std::uint8_t>(FesGpOpcodeIdentity),
			static_cast<std::uint8_t>(index), 0, discovery_deadline, &word);
		if (!error.ok()) return WithPhase(error, "transport");
		observed.push_back(word);
	}

	std::vector<std::uint16_t> expected(word_count);
	expected[FesGpIdentityMagic0Index] = static_cast<std::uint16_t>(FesGpIdentityMagic0);
	expected[FesGpIdentityMagic1Index] = static_cast<std::uint16_t>(FesGpIdentityMagic1);
	expected[FesGpIdentityTransportMajorIndex] =
		static_cast<std::uint16_t>(FesGpTransportMajor);
	expected[FesGpIdentityTransportMinorIndex] =
		static_cast<std::uint16_t>(FesGpTransportMinor);
	const bool computer = descriptor.abi.id == FesSimpleComputerABIID;
	const bool application = descriptor.abi.id == FesApplicationABIID;
	const bool home = descriptor.abi.id == FesComputerABIID;
	expected[FesGpIdentityAbiTagIndex] = static_cast<std::uint16_t>(
		application ? FesApplicationAbiTag : home ? FesComputerAbiTag :
		computer ? FesSimpleComputerAbiTag : FesGpAbiTag);
	expected[FesGpIdentityAbiMajorIndex] = static_cast<std::uint16_t>(descriptor.abi.major);
	expected[FesGpIdentityAbiMinorIndex] = static_cast<std::uint16_t>(descriptor.abi.minor);
	std::uint32_t capabilities = 0;
	for (const CoreInterface& interface : descriptor.interfaces) {
		if (home) {
			// Admission requires every recognized operational interface to be
			// required when declared; the bus and unknown optionals grant nothing.
			if (!interface.required || !ComputerInterfaceCurrent(interface)) continue;
			if (interface.id == FesComputerInterfaceVideoFixed720p60ID)
				capabilities |= FesComputerCapabilityVideoFixed720p60;
			else if (interface.id == FesComputerInterfaceKeyboardHidID)
				capabilities |= FesComputerCapabilityKeyboardHid;
			else if (interface.id == FesComputerInterfaceMouseRelativeID)
				capabilities |= FesComputerCapabilityMouseRelative;
			else if (interface.id == FesComputerInterfaceMediaAtariStFloppyWriteID)
				capabilities |= FesComputerCapabilityMediaAtariStFloppyWrite;
			else if (interface.id == FesComputerInterfaceMediaZx81TapeWriteID)
				capabilities |= FesComputerCapabilityMediaZx81TapeWrite;
            else if (interface.id == FesComputerInterfaceMediaAtariStFloppyGeometryID)
                capabilities |= FesComputerCapabilityMediaAtariStFloppyGeometry;
			else if (interface.id == FesComputerInterfaceGamepadPortsID)
				capabilities |= FesComputerCapabilityGamepadPorts;
			else if (interface.id == FesComputerInterfaceAudioPcmS16Stereo48kID)
				capabilities |= FesComputerCapabilityAudioPcmS16Stereo48k;
			else if (interface.id == FesComputerInterfaceMediaApple2FloppyID)
				capabilities |= FesComputerCapabilityMediaApple2Floppy;
			else if (interface.id == FesComputerInterfaceMediaSpectrumTapeID)
				capabilities |= FesComputerCapabilityMediaSpectrumTape;
			else if (interface.id == FesComputerInterfaceMediaSpectrumDiskID)
				capabilities |= FesComputerCapabilityMediaSpectrumDisk;
			else if (interface.id == FesComputerInterfaceMediaZx81TapeID)
				capabilities |= FesComputerCapabilityMediaZx81Tape;
			else if (interface.id == FesComputerInterfaceMediaC64DiskWriteID)
				capabilities |= FesComputerCapabilityMediaC64DiskWrite;
			else if (interface.id == FesComputerInterfaceMediaC64TapeID)
				capabilities |= FesComputerCapabilityMediaC64Tape;
			else if (interface.id == FesComputerInterfaceMediaC64DiskID)
				capabilities |= FesComputerCapabilityMediaC64Disk;
			else if (interface.id == FesComputerInterfaceMediaAtariStFloppyID)
				capabilities |= FesComputerCapabilityMediaAtariStFloppy;
			else if (interface.id == FesComputerInterfaceMediaPcxtFloppyID)
				capabilities |= FesComputerCapabilityMediaPcxtFloppy;
			else if (interface.id == FesComputerInterfaceMediaPcxtFloppyWriteID)
				capabilities |= FesComputerCapabilityMediaPcxtFloppyWrite;
			else if (interface.id == FesComputerInterfaceMemoryHpsDdrID &&
				interface.required && interface.major == 1 && interface.minor == 0)
				capabilities |= FesComputerCapabilityMemoryHpsDdr;
			else if (interface.id == FesComputerInterfaceVideoSessionDisplayID &&
				interface.required && interface.major == 1 && interface.minor == 0)
				capabilities |= FesComputerCapabilityVideoSessionDisplay;
			else if (interface.id == FesComputerInterfaceMediaAtaDiskID)
				capabilities |= FesComputerCapabilityMediaAtaDisk;
			else if (interface.id == FesComputerInterfaceMediaPcFloppyID)
				capabilities |= FesComputerCapabilityMediaPcFloppy;
			else if (interface.id == FesComputerInterfaceMediaAtapiCdID)
				capabilities |= FesComputerCapabilityMediaAtapiCd;
			else if (interface.id == FesComputerInterfacePersistenceWordsID)
				capabilities |= FesComputerCapabilityPersistenceWords;
			else if (interface.id == FesComputerInterfacePc386MachineID)
				capabilities |= FesComputerCapabilityPc386Machine;
			else if (interface.id == FesComputerInterfacePcxtMachineID)
				capabilities |= FesComputerCapabilityPcxtMachine;
			else if (interface.id == FesComputerInterfaceMachineModelID)
				capabilities |= FesComputerCapabilityMachineModel;
			else if (interface.id == FesComputerInterfaceKeyboardEventsID)
				capabilities |= FesComputerCapabilityKeyboardEvents;
			else if (interface.id == FesComputerInterfaceRtcWallClockID)
				capabilities |= FesComputerCapabilityRtcWallClock;
			continue;
		}
		if (application) {
			// The blitter's minors add ops under the same capability bit.
			const bool minor_ok = interface.minor == 0 ||
				(interface.id == FesApplicationInterfaceVideoMenuBlitterID &&
				 interface.minor <= FesApplicationInterfaceVideoMenuBlitterMinor);
			if (!interface.required || interface.major != 1 || !minor_ok) continue;
			if (interface.id == FesApplicationInterfaceGamepadID)
				capabilities |= FesApplicationCapabilityGamepad;
			else if (interface.id == FesApplicationInterfaceVideoFixed720p60ID)
				capabilities |= FesApplicationCapabilityVideoFixed720p60;
			else if (interface.id == FesApplicationInterfaceMediaBlobID)
				capabilities |= FesApplicationCapabilityMediaBlob;
			else if (interface.id == FesApplicationInterfaceMediaBlobStreamID)
				capabilities |= FesApplicationCapabilityMediaBlobStream;
			else if (interface.id == FesApplicationInterfaceAudioPcmS16Stereo48kID)
				capabilities |= FesApplicationCapabilityAudioPcmS16Stereo48k;
			else if (interface.id == FesApplicationInterfaceGamepadPortsID)
				capabilities |= FesApplicationCapabilityGamepadPorts;
			else if (interface.id == FesApplicationInterfaceKeypadPortsID)
				capabilities |= FesApplicationCapabilityKeypadPorts;
			else if (interface.id == FesApplicationInterfaceMemoryHpsDdrID)
				capabilities |= FesApplicationCapabilityMemoryHpsDdr;
			else if (interface.id == FesApplicationInterfaceVideoMenuDisplayID)
				capabilities |= FesApplicationCapabilityVideoMenuDisplay;
			else if (interface.id == FesApplicationInterfaceVideoMenuBlitterID)
				capabilities |= FesApplicationCapabilityVideoMenuBlitter;
			else if (interface.id == FesApplicationInterfaceVideoSessionDisplayID)
				capabilities |= FesApplicationCapabilityVideoSessionDisplay;
			continue;
		}
		if (computer) {
			if (interface.id == FesSimpleComputerInterfaceKeyboardID)
				capabilities = static_cast<std::uint16_t>(capabilities |
					FesSimpleComputerCapabilityKeyboard);
			else if (interface.id == FesSimpleComputerInterfaceVideoFixed720p60ID)
				capabilities = static_cast<std::uint16_t>(capabilities |
					FesSimpleComputerCapabilityVideoFixed720p60);
			else if (interface.id == FesSimpleComputerInterfaceMediaBlobID)
				capabilities = static_cast<std::uint16_t>(capabilities |
					FesSimpleComputerCapabilityMediaBlob);
			else if (interface.id == FesSimpleComputerInterfaceMediaBlobStreamID &&
				interface.required &&
				interface.major == FesSimpleComputerInterfaceMediaBlobStreamMajor &&
				interface.minor == FesSimpleComputerInterfaceMediaBlobStreamMinor)
				capabilities = static_cast<std::uint16_t>(capabilities |
					FesSimpleComputerCapabilityMediaBlobStream);
			else if (interface.id == FesSimpleComputerInterfaceAudioPcmS16Stereo48kID &&
				interface.required &&
				interface.major == FesSimpleComputerInterfaceAudioPcmS16Stereo48kMajor &&
				interface.minor == FesSimpleComputerInterfaceAudioPcmS16Stereo48kMinor)
				capabilities = static_cast<std::uint16_t>(capabilities |
					FesSimpleComputerCapabilityAudioPcmS16Stereo48k);
			else if (interface.id == FesSimpleComputerInterfaceMemoryHpsDdrID &&
				interface.required && interface.major == 1 && interface.minor == 0)
				capabilities |= FesSimpleComputerCapabilityMemoryHpsDdr;
			else if (interface.id == FesSimpleComputerInterfaceVideoSessionDisplayID &&
				interface.required && interface.major == 1 && interface.minor == 0)
				capabilities |= FesSimpleComputerCapabilityVideoSessionDisplay;
			continue;
		}
		if (interface.id == FesGpInterfaceGamepadID)
			capabilities = static_cast<std::uint16_t>(capabilities |
				FesGpCapabilityGamepad);
		else if (interface.id == FesGpInterfacePersistenceWordsID)
			capabilities |= FesGpCapabilityPersistenceWords;
		else if (interface.id == FesGpInterfacePongProgressID)
			capabilities |= FesGpCapabilityPongProgress;
		else if (interface.id == FesGpInterfaceVideoFixed720p60ID)
			capabilities = static_cast<std::uint16_t>(capabilities |
				FesGpCapabilityVideoFixed720p60);
	}
	expected[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(capabilities);
	if (extended)
		expected[FesComputerIdentityCapabilitiesHighIndex] =
			static_cast<std::uint16_t>(capabilities >> 16);
	std::vector<std::uint16_t> build;
	if (!BuildWords(descriptor.build.id, &build))
		return Mismatch("package build ID is invalid for FES GP discovery",
			"32 lowercase hexadecimal characters", descriptor.build.id);
	for (std::size_t index = 0; index < build.size(); ++index)
		expected[FesGpIdentityBuildIDStartIndex + index] = build[index];
	for (std::size_t index = 0; index < expected.size(); ++index) {
		if (extended && index == FesComputerIdentityCapabilitiesHighIndex) {
			if ((observed[index] & kComputerHighCapabilityMask) != expected[index])
				return Mismatch("live FES GP capabilities do not match package interfaces",
					"capabilities_high=" + std::to_string(expected[index]),
					"capabilities_high=" + std::to_string(observed[index]));
			if (safe_to_quiesce != nullptr) *safe_to_quiesce = true;
			continue;
		}
		if (index == FesGpIdentityCapabilitiesIndex) {
			const std::uint16_t application_mask = FesApplicationCapabilityGamepad |
				FesApplicationCapabilityVideoFixed720p60 | FesApplicationCapabilityMediaBlob |
				FesApplicationCapabilityMediaBlobStream | FesApplicationCapabilityAudioPcmS16Stereo48k |
				FesApplicationCapabilityGamepadPorts | FesApplicationCapabilityKeypadPorts |
				FesApplicationCapabilityMemoryHpsDdr | FesApplicationCapabilityVideoMenuDisplay |
				FesApplicationCapabilityVideoMenuBlitter | FesApplicationCapabilityVideoSessionDisplay;
			const std::uint16_t simple_computer_mask = FesSimpleComputerCapabilityKeyboard |
				FesSimpleComputerCapabilityVideoFixed720p60 |
				FesSimpleComputerCapabilityMediaBlob |
				FesSimpleComputerCapabilityMediaBlobStream |
				FesSimpleComputerCapabilityAudioPcmS16Stereo48k |
				FesSimpleComputerCapabilityMemoryHpsDdr |
				FesSimpleComputerCapabilityVideoSessionDisplay;
			// Registered application and computer bits must equal the declared set.
			if ((application && (observed[index] & application_mask) != expected[index]) ||
				(home && (observed[index] & kComputerCapabilityMask) != expected[index]) ||
				(computer && (observed[index] & simple_computer_mask) != expected[index]) ||
				(!application && !home && !computer &&
					(observed[index] & expected[index]) != expected[index]))
				return Mismatch("live FES GP capabilities do not match package interfaces",
					"capabilities=" + std::to_string(expected[index]),
					"capabilities=" + std::to_string(observed[index]));
		} else if (observed[index] != expected[index]) {
			if (index >= FesGpIdentityBuildIDStartIndex)
				return Mismatch("live FES GP build ID does not match package",
					descriptor.build.id, BuildId(std::vector<std::uint16_t>(observed.begin(),
						observed.begin() + FesGpIdentityWordCount)));
			return Mismatch("live FES GP identity does not match package",
				WordEvidence(index, expected[index]),
				WordEvidence(index, observed[index]));
		}
		if (index == FesGpIdentityCapabilitiesIndex && safe_to_quiesce != nullptr &&
			!(home && extended))
			*safe_to_quiesce = true;
	}
	if (!extended && (capabilities >> 16) != 0) {
		if (safe_to_quiesce != nullptr) *safe_to_quiesce = false;
		return Mismatch("FES computer interface requires extended identity", "ABI minor 1", "ABI minor 0");
	}
	if (observed_capabilities != nullptr)
		*observed_capabilities = observed[FesGpIdentityCapabilitiesIndex] |
			(extended ? static_cast<std::uint32_t>(observed[FesComputerIdentityCapabilitiesHighIndex]) << 16 : 0u);
	return {};
}

FesGpCoreDriver::FesGpCoreDriver(FesGp& gp) : gp_(gp) {}

void FesGpCoreDriver::BeginSession()
{
 fpga_video_=false;
	gp_.BeginSession();
	persistence_verified_ = false;
	reset_held_ = true;
	freeze_attempted_ = false;
	computer_ = false;
	application_ = false;
	media_ = false;
	gamepad_ = false;
	controller_ports_ = false;
	keypad_ports_ = false;
	observed_capabilities_ = 0;
	observed_capabilities64_ = 0;
	fes_core_ = false;
	fes_core_overlay_ = false;
	fes_core_blitter_ = false;
	fes_core_host_audio_ = false;
	fes_core_gamepad_ = false;
	fes_core_keypad_ = false;
	fes_core_pointer_ = false;
	fes_core_rom_load_ = false;
	fes_core_removable_ = false;
	fes_core_block_ = false;
	fes_core_persist_ = false;
	fes_core_wall_clock_ = false;
	fes_core_keyboard_mode_ = 0;
	persist_major_ = 0;
	persist_minor_ = 0;
	fes_core_video_info_ = {};
	fes_core_unit_flags_ = {};
	stream_info_ = {};
	stream_verified_ = false;
	stream_pending_ = false;
	home_computer_ = false;
	keyboard_hid_ = false;
	keyboard_events_ = false;
	key_events_.Reset();
	mouse_relative_ = false;
	floppy_write_ = false;
	pcxt_floppy_write_ = false;
	c64_disk_write_ = false;
	tape_write_ = false;
	firmware_upload_ = false;
	firmware_ready_ = false;
	hid_rows_ = {};
	hid_rows_known_ = false;
	media_units_.clear();
}

CoreDriverResult FesGpCoreDriver::Quiesce(const CoreDriverContext&,
	std::uint64_t deadline)
{
	const bool session_plane =
		(computer_ && (observed_capabilities_ & FesSimpleComputerCapabilityVideoSessionDisplay)) ||
		(home_computer_ && (observed_capabilities_ & FesComputerCapabilityVideoSessionDisplay)) ||
		(application_ && (observed_capabilities_ & FesApplicationCapabilityVideoSessionDisplay)) ||
		(fes_core_ && fes_core_overlay_);
	if ((application_ && (observed_capabilities_ & FesApplicationCapabilityVideoMenuDisplay)) ||
		session_plane) {
		if ((computer_ || home_computer_ || session_plane) && gp_.Poisoned()) {
			Error error = gp_.Realign(deadline);
			if (error.ok() && have_identity_) error = gp_.Identify(identified_, deadline);
			if (!error.ok()) return {WithPhase(std::move(error), "quiesce"), false, ""};
		}
		std::uint16_t state = 0;
		Error error = gp_.Exchange(FesApplicationOpcodeMenuControl, 0,
			FesApplicationMenuControlQuiesce, deadline, &state);
		if (error.ok()) error = gp_.Exchange(FesApplicationOpcodeMenuInfo,
			FesApplicationMenuInfoStateIndex, 0, deadline, &state);
		if (error.ok() && ((state & ~std::uint16_t(31)) ||
			!(state & FesApplicationMenuStateQuiesced) ||
			(state & (FesApplicationMenuStateEnabled | FesApplicationMenuStatePending |
				(session_plane ? 0 : FesApplicationMenuStateFaulted)))))
			error = {ErrorCode::io_failed, "menu did not prove drained quiescence", "quiesce"};
		if (!error.ok()) return {WithPhase(std::move(error), "quiesce"), true, ""};
	}
	CoreDriverResult result = Gameplay(
		static_cast<std::uint16_t>(FesGpGameplayHoldReset), deadline);
	if (result.error.ok()) {
		reset_held_ = true;
		if (fes_core_ || home_computer_) {
			// A computer/fes.core 2.0 hold neutralizes every key row and all ports in
			// the core itself; the host input state is neutral from here on.
			hid_rows_ = {};
			hid_rows_known_ = true;
			key_events_.Reset();
		} else {
			result.error = NeutralizeControllers(deadline);
		}
	}
	result.error = WithPhase(std::move(result.error), "quiesce");
	return result;
}

bool FesGpCoreDriver::OwnsAudio() const
{
 return fpga_video_ && (fes_core_ ?
  (observed_capabilities64_ & FesCoreCapabilityAudioPcmS16Stereo48k) != 0 :
  (observed_capabilities_ & FesComputerCapabilityAudioPcmS16Stereo48k) != 0);
}

Error FesGpCoreDriver::WaitVideoReady(std::uint64_t deadline)
{
 if(!fpga_video_)return {ErrorCode::unsupported_interface,"selected core does not own DE25 video readiness","video"};
 return gp_.WaitVideoReady(deadline);
}

CoreDriverResult FesGpCoreDriver::Identify(const CoreDriverContext& context,
	std::uint64_t deadline)
{
 fpga_video_=false;
	if (context.descriptor == nullptr)
		return {{ErrorCode::invalid_request, "missing FES GP descriptor",
			"request"}, false, ""};
	bool safe_to_quiesce = false;
	persistence_verified_ = false;
	stream_verified_ = false;
	stream_info_ = {};
	Error error = gp_.Identify(*context.descriptor, deadline, &safe_to_quiesce,
		&observed_capabilities_, &observed_capabilities64_);
	fes_core_ = error.ok() && context.descriptor->abi.id == FesCoreABIID;
	fes_core_overlay_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityVideoOverlay) != 0;
	fes_core_blitter_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityVideoBlitter) != 0;
	fes_core_host_audio_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityAudioHostPcm) != 0;
	fes_core_gamepad_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityInputGamepad) != 0;
	fes_core_keypad_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityInputKeypad) != 0;
	fes_core_pointer_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityInputPointer) != 0;
	fes_core_rom_load_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityStorageRomLoad) != 0;
	fes_core_removable_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityStorageRemovable) != 0;
	fes_core_block_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityStorageBlock) != 0;
	fes_core_persist_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityPersistState) != 0;
	fes_core_wall_clock_ = fes_core_ && (observed_capabilities64_ & FesCoreCapabilityRtcWallClock) != 0;
	fes_core_keyboard_mode_ = 0;
	persist_major_ = 0;
	persist_minor_ = 0;
	fes_core_video_info_ = {};
	fes_core_unit_flags_ = {};
	computer_ = error.ok() && context.descriptor->abi.id == FesSimpleComputerABIID;
	application_ = error.ok() && context.descriptor->abi.id == FesApplicationABIID;
	media_ = computer_;
	gamepad_ = error.ok() && context.descriptor->abi.id == FesGpABIID;
	if (application_) {
		for (const auto& interface : context.descriptor->interfaces) {
			if (interface.major != 1 || interface.minor != 0) continue;
			if (interface.id == FesApplicationInterfaceMediaBlobID)
				media_ = (observed_capabilities_ & FesApplicationCapabilityMediaBlob) != 0;
			if (interface.id == FesApplicationInterfaceGamepadID)
				gamepad_ = (observed_capabilities_ & FesApplicationCapabilityGamepad) != 0;
			if (interface.id == FesApplicationInterfaceGamepadPortsID)
				controller_ports_ = (observed_capabilities_ & FesApplicationCapabilityGamepadPorts) != 0;
			if (interface.id == FesApplicationInterfaceKeypadPortsID)
				keypad_ports_ = (observed_capabilities_ & FesApplicationCapabilityKeypadPorts) != 0;
		}
	}
	home_computer_ = error.ok() && context.descriptor->abi.id == FesComputerABIID;
 fpga_video_=error.ok()&&context.descriptor->target.platform=="de25_nano"&&
  ((home_computer_&&(context.descriptor->target.programming_profile=="de25-linux-computer-v1" ||
    (De25StaticEnabled() && context.descriptor->target.programming_profile=="de25-linux-static-computer-v1"))) ||
   (fes_core_&&context.descriptor->target.programming_profile=="de25-core-v2"));
	wall_clock_ = false;
	pc386_machine_ = false;
	machine_record_ = nullptr;
	ata_disk_ = false;
	ata_disk_paged_ = false;
	pc_floppy_ = false;
	pc_floppy_adf_ = false;
	pc_floppy_tracks_ = false;
	atapi_cd_ = false;
	keyboard_hid_ = false;
	keyboard_events_ = false;
	key_events_.Reset();
	mouse_relative_ = false;
	floppy_write_ = false;
	pcxt_floppy_write_ = false;
	c64_disk_write_ = false;
	tape_write_ = false;
	firmware_upload_ = false;
	firmware_ready_ = false;
	hid_rows_ = {};
	hid_rows_known_ = false;
	media_units_.clear();
	if (fes_core_) {
		controller_ports_ = fes_core_gamepad_;
		keypad_ports_ = fes_core_keypad_;
		mouse_relative_ = fes_core_pointer_;
		wall_clock_ = fes_core_wall_clock_;
		if (error.ok() && (observed_capabilities64_ & FesCoreCapabilityInputKeyboard) != 0) {
			std::uint16_t mode = 0;
			error = gp_.Exchange(FesCoreOpcodeKeyboardStatus, FesCoreKeyboardStatusModeIndex, 0, deadline, &mode);
			const std::uint16_t known_modes = static_cast<std::uint16_t>(
				FesCoreKeyboardModeHidRowsMask | FesCoreKeyboardModeEventQueueMask);
			if (error.ok() && (mode == 0 || (mode & ~known_modes) != 0))
				error = Mismatch("invalid live fes.core keyboard mode", "non-zero mask of HID/event bits", std::to_string(mode));
			if (error.ok()) {
				fes_core_keyboard_mode_ = mode;
				keyboard_hid_ = (mode & FesCoreKeyboardModeHidRowsMask) != 0;
				keyboard_events_ = !keyboard_hid_ && (mode & FesCoreKeyboardModeEventQueueMask) != 0;
			}
		}
		for (std::uint8_t idx = 0; idx < FesCoreVideoInfoWordCount && error.ok(); ++idx)
			error = gp_.Exchange(FesCoreOpcodeVideoInfo, idx, 0, deadline, &fes_core_video_info_[idx]);
		if (error.ok() && context.descriptor->has_media && (fes_core_rom_load_ || fes_core_removable_ || fes_core_block_)) {
			for (const auto& slot : context.descriptor->media.slots) {
				if (slot.transport == "block") {
					if (!fes_core_block_ || slot.target_index >= FesCoreMediaUnitCount) {
						error = Mismatch("fes.core block slot out of range or disabled", "0..7 with storage.block", std::to_string(slot.target_index));
						break;
					}
					AtaDiskInfo info;
					error = ReadBlockInfo(slot.target_index, deadline, &info);
					if (!error.ok()) break;
					if (info.state != FesCoreMediaStateEmpty || info.chunk_sectors == 0) {
						error = Mismatch("invalid live fes.core block unit", "empty unit with nonzero chunk_sectors",
							"unit=" + std::to_string(slot.target_index) + " state=" + std::to_string(info.state));
						break;
					}
					MediaUnitCapability unit;
					unit.unit = slot.target_index;
					unit.interface = {FesCoreInterfaceStorageBlockID, 1, 0};
					unit.min_bytes = info.minimum;
					unit.max_bytes = info.maximum;
					unit.chunk_bytes = info.chunk_sectors;
					unit.state = MediaUnitState::empty;
					unit.saveable = true;
					media_units_.push_back(unit);
					continue;
				}
				if (slot.transport != "rom-load" && slot.transport != "removable") continue;
				if (slot.target_index >= FesCoreMediaUnitCount) {
					error = Mismatch("fes.core media slot target_index out of range", "0..7", std::to_string(slot.target_index));
					break;
				}
				LiveMediaInfo info;
				error = ReadMediaInfo(slot.target_index, deadline, &info);
				if (!error.ok()) break;
				std::uint16_t flags = 0;
				error = gp_.Exchange(FesCoreOpcodeMediaInfo,
					static_cast<std::uint8_t>(slot.target_index * FesCoreMediaInfoStride + FesCoreMediaInfoFlagsField),
					0, deadline, &flags);
				if (!error.ok()) break;
				if (info.state != FesCoreMediaStateEmpty ||
					info.chunk_bytes != FesCoreMediaChunkMaxBytes ||
					info.minimum < FesCoreMediaMinBytes || info.minimum > info.maximum ||
					info.maximum > FesCoreMediaMaxBytes) {
					error = Mismatch("invalid live fes.core media unit",
						"empty unit, 512-byte chunks", "unit=" + std::to_string(slot.target_index) + " state=" + std::to_string(info.state));
					break;
				}
				if (slot.transport == "rom-load" && (flags & FesCoreMediaFlagRomLoadOnlyMask) == 0) {
					error = Mismatch("fes.core rom-load unit missing RomLoadOnly flag",
						"RomLoadOnly", std::to_string(flags));
					break;
				}
				if (slot.transport == "removable" && (flags & FesCoreMediaFlagHotSwapMask) == 0) {
					error = Mismatch("fes.core removable unit missing HotSwap flag",
						"HotSwap", std::to_string(flags));
					break;
				}
				fes_core_unit_flags_[slot.target_index] = flags;
				MediaUnitCapability unit;
				unit.unit = slot.target_index;
				unit.interface = slot.transport == "rom-load" ?
					SupportedInterface{FesCoreInterfaceStorageRomLoadID, 1, 0} :
					SupportedInterface{FesCoreInterfaceStorageRemovableID, 1, 0};
				unit.min_bytes = info.minimum;
				unit.max_bytes = info.maximum;
				unit.chunk_bytes = info.chunk_bytes;
				unit.state = MediaUnitState::empty;
				unit.saveable = (flags & FesCoreMediaFlagWritableMask) != 0;
				media_units_.push_back(unit);
			}
			std::sort(media_units_.begin(), media_units_.end(),
				[](const MediaUnitCapability& a, const MediaUnitCapability& b) { return a.unit < b.unit; });
		}
		if (!error.ok()) {
			fes_core_ = false;
			media_units_.clear();
		}
	}
	if (home_computer_) {
		// Identity already proved that the live capabilities equal these
		// required declarations, so each one is an operational interface.
		for (const auto& interface : context.descriptor->interfaces) {
			if (!interface.required || !ComputerInterfaceCurrent(interface)) continue;
			if (interface.id == FesComputerInterfaceKeyboardHidID) keyboard_hid_ = true;
			if (interface.id == FesComputerInterfaceKeyboardEventsID) keyboard_events_ = true;
			if (interface.id == FesComputerInterfaceMouseRelativeID) mouse_relative_ = true;
			if (interface.id == FesComputerInterfaceMediaAtariStFloppyWriteID) floppy_write_ = true;
			// Optional, so this loop doesn't see it.
			if (interface.id == FesComputerInterfaceMediaAtariStFloppyGeometryID)
				st_floppy_tracks_ = De25Declares(*context.descriptor, kDe25AtariStFloppyTracksInterfaceID);
			if (interface.id == FesComputerInterfaceMediaC64DiskWriteID) c64_disk_write_ = true;
			if (interface.id == FesComputerInterfaceMediaPcxtFloppyWriteID) pcxt_floppy_write_ = true;
			if (interface.id == FesComputerInterfaceMediaZx81TapeWriteID) tape_write_ = true;
			if (interface.id == FesComputerInterfaceGamepadPortsID) controller_ports_ = true;
			if (interface.id == FesComputerInterfaceRtcWallClockID) wall_clock_ = true;
			if (interface.id == FesComputerInterfacePc386MachineID) pc386_machine_ = true;
			if (const MachineRecord* record = FindMachineRecord(interface.id)) {
				if (machine_record_)
					error = {ErrorCode::unsupported_interface,
						"persistence requires exactly one registered layout", "compatibility"};
				machine_record_ = record;
			}
			if (interface.id == FesComputerInterfaceMediaAtaDiskID) ata_disk_ = true;
			if (interface.id == kDe25AtaPagedInterfaceID) ata_disk_paged_ = true;
			if (interface.id == FesComputerInterfaceMediaPcFloppyID) pc_floppy_ = true;
			if (interface.id == kDe25PcFloppyAdfInterfaceID) {
				pc_floppy_adf_ = true;
				// Optional, so this loop doesn't see it.
				pc_floppy_tracks_ = De25Declares(*context.descriptor, kDe25PcFloppyTracksInterfaceID);
			}
			if (interface.id == FesComputerInterfaceMediaAtapiCdID) atapi_cd_ = true;
			if (interface.id == kFirmwareUploadInterfaceID) firmware_upload_ = true;
			if (interface.id == FesComputerInterfaceMediaApple2FloppyID ||
				interface.id == FesComputerInterfaceMediaSpectrumTapeID ||
				interface.id == FesComputerInterfaceMediaSpectrumDiskID ||
				interface.id == FesComputerInterfaceMediaZx81TapeID ||
				interface.id == FesComputerInterfaceMediaAtariStFloppyID ||
				interface.id == FesComputerInterfaceMediaPcxtFloppyID ||
				interface.id == FesComputerInterfaceMediaC64TapeID ||
				interface.id == FesComputerInterfaceMediaC64DiskID) {
				MediaUnitCapability unit;
				unit.unit = static_cast<std::uint8_t>(
					interface.id == FesComputerInterfaceMediaSpectrumTapeID ?
					FesComputerSpectrumTapeUnit :
					interface.id == FesComputerInterfaceMediaSpectrumDiskID ?
					FesComputerSpectrumDiskUnit :
					interface.id == FesComputerInterfaceMediaZx81TapeID ?
					FesComputerZx81TapeUnit :
					interface.id == FesComputerInterfaceMediaC64DiskID ?
					FesComputerC64DiskUnit :
					interface.id == FesComputerInterfaceMediaC64TapeID ?
					FesComputerC64TapeUnit :
					interface.id == FesComputerInterfaceMediaPcxtFloppyID ?
					FesComputerPcxtFloppyUnit :
					interface.id == FesComputerInterfaceMediaAtariStFloppyID ?
					FesComputerAtariStFloppyUnit : FesComputerApple2FloppyUnit);
				unit.interface = {interface.id, interface.major, interface.minor};
				if (interface.id == FesComputerInterfaceMediaC64TapeID) unit.saveable = false;
				media_units_.push_back(unit);
			}
		}
		std::sort(media_units_.begin(), media_units_.end(),
			[](const MediaUnitCapability& a, const MediaUnitCapability& b) { return a.unit < b.unit; });
		for (std::size_t i = 1; i < media_units_.size(); ++i)
			if (media_units_[i - 1].unit == media_units_[i].unit)
				error = Mismatch("a core declares each media unit once",
					"one unit-0 medium of fes.media.apple2-floppy, fes.media.c64-disk, fes.media.atari-st-floppy, fes.media.spectrum-tape, fes.media.zx81-tape",
					"two on unit " + std::to_string(media_units_[i].unit));
		// Discovery reads each declared unit's live limits. A freshly programmed
		// endpoint leaves every implemented unit empty; limits come from Info.
		for (auto& unit : media_units_) {
			LiveMediaInfo info;
			if (error.ok()) error = ReadMediaInfo(unit.unit, deadline, &info);
			if (error.ok() && (info.state != FesComputerMediaStateEmpty ||
				info.chunk_bytes != FesComputerMediaChunkMaxBytes ||
				info.minimum < FesComputerMediaMinBytes || info.minimum > info.maximum ||
				info.maximum > FesComputerMediaMaxBytes))
				error = Mismatch("invalid live media unit",
					"empty unit, 512-byte chunks, 1 <= minimum <= maximum <= " +
						std::to_string(FesComputerMediaMaxBytes),
					"unit=" + std::to_string(unit.unit) + " state=" + std::to_string(info.state) +
						" chunk=" + std::to_string(info.chunk_bytes) + " minimum=" +
						std::to_string(info.minimum) + " maximum=" + std::to_string(info.maximum));
			if (error.ok() && unit.interface.id == FesComputerInterfaceMediaAtariStFloppyID &&
				(info.minimum != (MediaGeometryCapable(unit.unit) ? FesComputerAtariStFloppyGeometryMinBytes : FesComputerAtariStFloppyBytes) ||
                 info.maximum != (MediaGeometryCapable(unit.unit) ? FesComputerAtariStFloppyGeometryMaxBytes : FesComputerAtariStFloppyBytes)))
				error = Mismatch("Atari ST floppy live limits differ from its contract",
					"limits matching the declared Atari ST geometry contract", "minimum=" + std::to_string(info.minimum) +
					" maximum=" + std::to_string(info.maximum));
			if (error.ok()) error = C64MediaLimits(unit.interface.id, info.minimum, info.maximum);
			if (error.ok() && unit.interface.id == FesComputerInterfaceMediaPcxtFloppyID &&
				(info.minimum != FesComputerPcxtFloppyBytes || info.maximum != FesComputerPcxtFloppyBytes))
				error = Mismatch("PC/XT floppy live limits differ from its contract",
					"exact 360 KiB medium", "minimum=" + std::to_string(info.minimum) +
					" maximum=" + std::to_string(info.maximum));
			if (!error.ok()) break;
			unit.min_bytes = info.minimum;
			unit.max_bytes = info.maximum;
			unit.chunk_bytes = info.chunk_bytes;
			unit.state = MediaUnitState::empty;
		}
		// A freshly programmed disk is empty with the contract's limits.
		if (error.ok() && ata_disk_) {
			AtaDiskInfo info;
			error = ReadAtaDiskInfo(deadline, &info);
			const std::uint32_t expected_max = AtaDiskMaxBytes();
			if (error.ok() && (info.state != FesComputerMediaStateEmpty ||
				info.minimum != FesComputerAtaDiskMinBytes || info.maximum != expected_max ||
				info.chunk_sectors != FesComputerAtaDiskChunkSectors))
				error = Mismatch("invalid live ATA disk",
					ata_disk_paged_ ? "empty disk of 1..2048 MiB with 128-sector chunks" :
						"empty disk of 1..128 MiB with 128-sector chunks",
					"state=" + std::to_string(info.state) + " minimum=" + std::to_string(info.minimum) +
						" maximum=" + std::to_string(info.maximum) + " chunk=" +
						std::to_string(info.chunk_sectors));
		}
		if (!error.ok()) {
			keyboard_hid_ = false;
			keyboard_events_ = false;
			mouse_relative_ = false;
			floppy_write_ = false;
			pcxt_floppy_write_ = false;
			c64_disk_write_ = false;
			tape_write_ = false;
			wall_clock_ = false;
			pc386_machine_ = false;
			machine_record_ = nullptr;
			ata_disk_ = false;
			ata_disk_paged_ = false;
			pc_floppy_ = false;
			pc_floppy_adf_ = false;
			pc_floppy_tracks_ = false;
			atapi_cd_ = false;
			firmware_upload_ = false;
			media_units_.clear();
		}
	}
	bool stream_declared = false;
	for (const auto& interface : context.descriptor->interfaces)
		if (interface.id == FesSimpleComputerInterfaceMediaBlobStreamID &&
			interface.major == FesSimpleComputerInterfaceMediaBlobStreamMajor &&
			interface.minor == FesSimpleComputerInterfaceMediaBlobStreamMinor)
			stream_declared = true;
	if (media_ && stream_declared &&
		(observed_capabilities_ & FesSimpleComputerCapabilityMediaBlobStream)) {
		// Query actual endpoint limits during discovery, separately from declarations.
		std::uint16_t words[5] = {};
		for (std::uint8_t index = 0; index < 5 && error.ok(); ++index)
			error = gp_.Exchange(FesSimpleComputerOpcodeMediaStreamInfo,
				index, 0, deadline, &words[index]);
		MediaStreamInfo info;
		info.minimum = words[0] | (static_cast<std::uint32_t>(words[1]) << 16);
		info.maximum = words[2] | (static_cast<std::uint32_t>(words[3]) << 16);
		info.chunk_bytes = words[4];
		if (error.ok() && (info.minimum != FesSimpleComputerMediaStreamMinBytes ||
			info.maximum < FesSimpleComputerMediaStreamGuaranteedMaxBytes ||
			info.maximum > FesSimpleComputerMediaStreamMaxBytes ||
			info.chunk_bytes != FesSimpleComputerMediaStreamChunkMaxBytes))
			error = Mismatch("invalid live media stream capacity");
		if (error.ok()) {
			stream_info_ = info;
			for (const auto& interface : context.descriptor->interfaces)
				if (interface.id == FesSimpleComputerInterfaceMediaBlobStreamID &&
					interface.major == FesSimpleComputerInterfaceMediaBlobStreamMajor &&
					interface.minor == FesSimpleComputerInterfaceMediaBlobStreamMinor)
					stream_verified_ = true;
		}
	}
	if (error.ok() && fes_core_) {
		if (fes_core_persist_) {
			std::uint16_t words[4] = {};
			for (std::uint8_t index = 0; index < 4 && error.ok(); ++index)
				error = gp_.Exchange(FesCoreOpcodePersistInfo, index, 0, deadline, &words[index]);
			if (error.ok() && (words[FesCorePersistInfoWordCountIndex] < 1 ||
				words[FesCorePersistInfoWordCountIndex] > FesCorePersistMaximumWords ||
				words[FesCorePersistInfoLayoutTagIndex] == 0))
				error = Mismatch("invalid live fes.core persistence layout",
					"1..256 words and nonzero layout tag",
					"words=" + std::to_string(words[FesCorePersistInfoWordCountIndex]) +
						" tag=" + std::to_string(words[FesCorePersistInfoLayoutTagIndex]));
			if (error.ok()) {
				data_ = DataLayout{FesCoreOpcodePersistControl, FesCoreOpcodePersistRead,
					FesCoreOpcodePersistWrite, FesCoreOpcodePersistInfo,
					words[FesCorePersistInfoWordCountIndex],
					words[FesCorePersistInfoLayoutTagIndex],
					FesCoreInterfacePersistStateID};
				persist_major_ = words[FesCorePersistInfoLayoutMajorIndex];
				persist_minor_ = words[FesCorePersistInfoLayoutMinorIndex];
				persistence_verified_ = true;
			}
		}
	} else if (error.ok()) {
		// Pong's progress on fes.simple-game opcodes 4..7, or a machine
		// record on fes.computer opcodes 24..27.
		data_ = home_computer_ ?
			DataLayout{FesComputerOpcodeDataControl, FesComputerOpcodeDataRead,
				FesComputerOpcodeDataWrite, FesComputerOpcodeDataInfo,
				machine_record_ ? machine_record_->word_count : std::uint16_t{0},
				machine_record_ ? machine_record_->tag : std::uint16_t{0},
				machine_record_ ? machine_record_->layout : ""} :
			DataLayout{FesGpOpcodeDataControl, FesGpOpcodeDataRead, FesGpOpcodeDataWrite,
				FesGpOpcodeDataInfo, FesGpPongProgressWordCount, FesGpPongProgressTag,
				FesGpInterfacePongProgressID};
		bool words = false, layout = false;
		for (const auto& interface : context.descriptor->interfaces) {
			if (interface.id == FesGpInterfacePersistenceWordsID)
				words = interface.required && interface.major == 1 && interface.minor == 0;
			if (interface.id == data_.layout)
				layout = interface.required && interface.major == 1 && interface.minor == 0;
		}
		if (words != layout)
			error = {ErrorCode::unsupported_interface,
				"persistence requires exactly one supported layout", "compatibility"};
		if (error.ok() && words) {
			const std::uint16_t expected[] = {data_.word_count, data_.tag, 1, 0};
			for (std::uint8_t index = 0; index < 4 && error.ok(); ++index) {
				std::uint16_t value = 0;
				error = gp_.Exchange(data_.info, index, 0, deadline, &value);
				if (error.ok() && value != expected[index])
					error = Mismatch("live persistence layout differs from package");
			}
			persistence_verified_ = error.ok();
		}
	}
	if (error.ok()) {
		identified_ = *context.descriptor;
		have_identity_ = true;
	}
	return {error, false, error.ok() ? context.descriptor->core.id : "",
		safe_to_quiesce};
}

CoreDriverResult FesGpCoreDriver::NeutralizeButtons(
	const CoreDriverContext& context, std::uint64_t deadline)
{
	return SetButtons(context, 0, deadline);
}

CoreDriverResult FesGpCoreDriver::SetButtons(const CoreDriverContext&,
	std::uint16_t map, std::uint64_t deadline)
{
	if (application_ && !gamepad_)
		return {{ErrorCode::unsupported_interface, "application gamepad is inactive", "input"}, false, ""};
	// Opcode 3 is KeyboardHid on fes.computer and VideoInfo on fes.core; controllers use opcode 4.
	if (home_computer_ || fes_core_)
		return {{ErrorCode::unsupported_interface, "legacy gamepad buttons are unavailable", "input"},
			false, ""};
	if ((map & ~static_cast<std::uint16_t>(FesGpButtonMask)) != 0)
		return {{ErrorCode::invalid_request, "FES GP button mask is invalid"}, false, ""};
	std::uint16_t response = 0;
	const Error error = gp_.Exchange(static_cast<std::uint8_t>(FesGpOpcodeButtons),
		static_cast<std::uint8_t>(FesGpControlIndex), map, deadline, &response);
	if (!error.ok()) return {WithPhase(error, "input"), true, ""};
	if (response != (application_ ? 0 : map))
		return {{ErrorCode::io_failed, "FES GP accepted button mask is invalid",
			"input"}, true, ""};
	return {{}, true, ""};
}

Error FesGpCoreDriver::SetGamepadAnalog(std::uint8_t port, std::uint8_t axis,
	std::int16_t value, std::uint64_t deadline)
{
	if (!fes_core_ || !fes_core_gamepad_)
		return {ErrorCode::unsupported_interface, "gamepad analog interface is inactive", "input"};
	if (port >= FesCoreGamepadPortCount || axis >= FesCoreGamepadAxisCount)
		return {ErrorCode::invalid_request, "invalid gamepad analog index", "input"};
	std::uint16_t response = 0;
	const std::uint8_t index = static_cast<std::uint8_t>(port * FesCoreGamepadAxisCount + axis);
	Error error = gp_.Exchange(FesCoreOpcodeGamepadAnalog, index, static_cast<std::uint16_t>(value), deadline, &response);
	if (error.ok() && response != 0)
		error = {ErrorCode::io_failed, "invalid gamepad analog acknowledgement", "input"};
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::SetController(std::uint8_t port, std::uint16_t buttons,
	std::uint16_t keypad, std::uint64_t deadline)
{
	if (fes_core_) {
		if (!fes_core_gamepad_ && buttons != 0)
			return {ErrorCode::unsupported_interface, "gamepad interface is inactive", "input"};
		if (!fes_core_keypad_ && keypad != 0)
			return {ErrorCode::unsupported_interface, "keypad interface is inactive", "input"};
		if (port >= FesCoreGamepadPortCount)
			return {ErrorCode::invalid_request, "invalid controller port", "input"};
		if (fes_core_gamepad_) {
			std::uint16_t response = 0;
			Error error = gp_.Exchange(FesCoreOpcodeGamepadButtons, port, buttons, deadline, &response);
			if (error.ok() && response != 0)
				error = {ErrorCode::io_failed, "invalid controller acknowledgement", "input"};
			if (!error.ok()) return WithPhase(error, "input");
		}
		if (fes_core_keypad_) {
			std::uint16_t response = 0;
			Error error = gp_.Exchange(FesCoreOpcodeKeypadState, port, keypad, deadline, &response);
			if (error.ok() && response != 0)
				error = {ErrorCode::io_failed, "invalid keypad acknowledgement", "input"};
			if (!error.ok()) return WithPhase(error, "input");
		}
		return {};
	}
	if (home_computer_) {
		if (!controller_ports_)
			return {ErrorCode::unsupported_interface, "controller ports are inactive", "input"};
		if (port >= FesComputerControllerPortCount ||
			(buttons & ~FesComputerControllerButtonMask) != 0)
			return {ErrorCode::invalid_request, "invalid controller snapshot", "input"};
		// fes.computer has no keypad interface.
		if (keypad != 0)
			return {ErrorCode::unsupported_interface, "keypad ports are inactive", "input"};
		std::uint16_t response = 0;
		Error error = gp_.Exchange(FesComputerOpcodeControllerButtons, port, buttons,
			deadline, &response);
		if (error.ok() && response != 0)
			error = {ErrorCode::io_failed, "invalid controller acknowledgement", "input"};
		return WithPhase(error, "input");
	}
	if (!application_ || !controller_ports_)
		return {ErrorCode::unsupported_interface, "controller ports are inactive", "input"};
	if (port >= FesApplicationControllerPortCount ||
		(buttons & ~FesApplicationControllerButtonMask) != 0 ||
		(keypad & ~FesApplicationControllerKeypadMask) != 0)
		return {ErrorCode::invalid_request, "invalid controller snapshot", "input"};
	if (keypad != 0 && !keypad_ports_)
		return {ErrorCode::unsupported_interface, "keypad ports are inactive", "input"};
	std::uint16_t response = 0;
	Error error = gp_.Exchange(FesApplicationOpcodeControllerButtons, port,
		buttons, deadline, &response);
	if (error.ok() && response != 0)
		error = {ErrorCode::io_failed, "invalid controller acknowledgement", "input"};
	if (error.ok() && keypad_ports_) {
		error = gp_.Exchange(FesApplicationOpcodeControllerKeypad, port,
			keypad, deadline, &response);
		if (error.ok() && response != 0)
			error = {ErrorCode::io_failed, "invalid keypad acknowledgement", "input"};
	}
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::NeutralizeControllers(std::uint64_t deadline)
{
	if (!controller_ports_) return {};
	for (std::uint8_t port = 0; port < FesApplicationControllerPortCount; ++port) {
		const Error error = SetController(port, 0, 0, deadline);
		if (!error.ok()) return error;
	}
	return {};
}

CoreDriverResult FesGpCoreDriver::Gameplay(std::uint16_t argument,
	std::uint64_t deadline)
{
	std::uint16_t response = 0;
	const Error error = gp_.Exchange(static_cast<std::uint8_t>(FesGpOpcodeGameplay),
		static_cast<std::uint8_t>(FesGpControlIndex), argument, deadline, &response);
	if (!error.ok()) return {error, true, "", false, gp_.Poisoned()};
	if (response != 0)
		return {{ErrorCode::io_failed, "FES GP gameplay response is invalid"}, true, "", false, true};
	return {{}, true, "", false, true};
}

CoreDriverResult FesGpCoreDriver::NeutralizeKeyboard(std::uint64_t deadline)
{
	for (std::uint8_t row = 0; row < FesSimpleComputerKeyboardRowCount; ++row) {
		std::uint16_t response = 0;
		const Error error = gp_.Exchange(
			static_cast<std::uint8_t>(FesSimpleComputerOpcodeKeyboard), row,
			static_cast<std::uint16_t>(FesSimpleComputerKeyboardNeutralRow),
			deadline, &response);
		if (!error.ok())
			return {WithPhase(error, "input"), true, ""};
		if (response != 0)
			return {{ErrorCode::io_failed, "FES computer keyboard row is invalid",
				"input"}, true, ""};
	}
	return {{}, true, ""};
}

Error FesGpCoreDriver::SetKeyboardMatrix(std::uint64_t matrix, std::uint64_t deadline)
{
	if (!computer_)
		return {ErrorCode::unsupported_interface, "FES computer keyboard is inactive",
			"input"};
	if ((matrix & ~0xffffffffffull) != 0)
		return {ErrorCode::invalid_request, "FES computer keyboard matrix is invalid",
			"input"};
	for (std::uint8_t row = 0; row < FesSimpleComputerKeyboardRowCount; ++row) {
		const std::uint16_t mask = static_cast<std::uint16_t>(
			(matrix >> (row * 5u)) & FesSimpleComputerKeyboardRowMask);
		std::uint16_t response = 0;
		const Error error = gp_.Exchange(
			static_cast<std::uint8_t>(FesSimpleComputerOpcodeKeyboard), row, mask,
			deadline, &response);
		if (!error.ok()) return WithPhase(error, "input");
		if (response != 0)
			return {ErrorCode::io_failed, "FES computer keyboard row is invalid",
				"input"};
	}
	return {};
}

Error FesGpCoreDriver::MediaBusyOrIo(const Error& error) const
{
	// Endpoint invalid-state (error 4) while the tape-loader is copying maps to
	// busy so hosts can retry without tearing down the session.
	if (error.code == ErrorCode::io_failed &&
		error.message.find("response " +
			std::to_string(FesSimpleComputerErrorInvalidState)) != std::string::npos)
		return {ErrorCode::busy, "tape loader is busy", "input"};
	return error;
}

Error FesGpCoreDriver::TransferMediaBlob(
	const std::vector<std::uint8_t>& bytes, std::uint64_t deadline, bool hold_reset)
{
	if (stream_pending_) return Io("media stream requires recovery before legacy media");
	if (!media_)
		return {ErrorCode::unsupported_interface, "FES computer media is inactive",
			"input"};
	if (bytes.size() < FesSimpleComputerMediaMinBytes ||
		bytes.size() > FesSimpleComputerMediaMaxBytes)
		return {ErrorCode::invalid_request, "FES computer media size is invalid",
			"request"};
	if (hold_reset) {
		// Launch bind: the computer consumes committed media while execution
		// reset is held. Never release after a partial transfer or an
		// unacknowledged commit.
		CoreDriverResult held = Quiesce({}, deadline);
		if (!held.error.ok()) return held.error;
	} else if (reset_held_) {
		return {ErrorCode::busy, "execution reset is held; use launch media bind",
			"input"};
	}
	std::uint16_t response = 0;
	Error error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaBegin),
		static_cast<std::uint8_t>(FesSimpleComputerControlIndex),
		static_cast<std::uint16_t>(bytes.size()), deadline, &response);
	if (!error.ok()) return MediaBusyOrIo(WithPhase(error, "input"));
	if (response != 0)
		return {ErrorCode::io_failed, "FES computer media begin failed", "input"};
	for (std::size_t offset = 0; offset + 1 < bytes.size(); offset += 2) {
		const std::uint16_t pair = static_cast<std::uint16_t>(
			bytes[offset] | (static_cast<std::uint16_t>(bytes[offset + 1]) << 8));
		error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaData),
			static_cast<std::uint8_t>(FesSimpleComputerMediaDataPairIndex), pair,
			deadline, &response);
		if (!error.ok()) return WithPhase(error, "input");
		if (response != 0)
			return {ErrorCode::io_failed, "FES computer media data failed", "input"};
	}
	if ((bytes.size() % 2) != 0) {
		error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaData),
			static_cast<std::uint8_t>(FesSimpleComputerMediaDataTailIndex),
			bytes.back(), deadline, &response);
		if (!error.ok()) return WithPhase(error, "input");
		if (response != 0)
			return {ErrorCode::io_failed, "FES computer media tail failed", "input"};
	}
	error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaCommit),
		static_cast<std::uint8_t>(FesSimpleComputerControlIndex), 0, deadline, &response);
	if (!error.ok()) return WithPhase(error, "input");
	if (response != 0)
		return {ErrorCode::io_failed, "FES computer media commit failed", "input"};
	if (!hold_reset) return {};
	CoreDriverResult released = Gameplay(
		static_cast<std::uint16_t>(FesGpGameplayRelease), deadline);
	if (released.error.ok()) reset_held_ = false;
	return WithPhase(std::move(released.error), "input");
}

Error FesGpCoreDriver::LoadMedia(
	const std::vector<std::uint8_t>& bytes, std::uint64_t deadline)
{
	return TransferMediaBlob(bytes, deadline, true);
}

Error FesGpCoreDriver::LoadMediaLive(
	const std::vector<std::uint8_t>& bytes, std::uint64_t deadline)
{
	return TransferMediaBlob(bytes, deadline, false);
}

Error FesGpCoreDriver::RecoverPoisonedMediaLink(std::uint64_t deadline)
{
	// A keyboard exchange can poison the toggle without taking the core down.
	// Realign from the live ACK, then re-identify, before eject mutates media.
	const Error realigned = gp_.Realign(deadline);
	if (!realigned.ok() || !have_identity_)
		return {ErrorCode::busy, "tape loader is busy", "input"};
	const Error identified = gp_.Identify(identified_, deadline);
	if (!identified.ok())
		return {ErrorCode::busy, "tape loader is busy", "input"};
	return {};
}

Error FesGpCoreDriver::ClearMedia(std::uint64_t deadline)
{
	if (stream_pending_) return Io("media stream requires recovery before clear media");
	if (!media_)
		return {ErrorCode::unsupported_interface, "FES computer media is inactive",
			"input"};
	if (reset_held_)
		return {ErrorCode::busy, "execution reset is held; use launch media bind",
			"input"};
	if (gp_.Poisoned()) {
		const Error recovered = RecoverPoisonedMediaLink(deadline);
		if (!recovered.ok()) return recovered;
	}
	// A completed rejection is not a poisoned toggle, so re-identify does not
	// run. Classify the acknowledgement the core actually returned.
	const auto classify = [&](Error exchange, std::uint16_t response) -> Error {
		if (!exchange.ok()) {
			exchange = WithPhase(std::move(exchange), "input");
			// Deadline, unstable ACK, or a poisoned toggle after HID traffic is
			// retryable. A hard MMIO failure stays io_failed so the host can still
			// tell a dead link from a busy loader.
			if (ExchangeTransportGlitch(exchange)) {
				(void)gp_.Realign(deadline);
				// The eject command may have reached the core before its ACK was
				// lost. Keep the transport error so callers do not claim that the
				// current media is unchanged.
				return exchange;
			}
			return MediaBusyOrIo(exchange);
		}
		if (response != 0)
			return {ErrorCode::io_failed, "FES computer media clear failed", "input"};
		return {};
	};
	std::uint16_t response = 0;
	Error error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaBegin),
		static_cast<std::uint8_t>(FesSimpleComputerMediaEjectIndex), 0, deadline, &response);
	// Response 2 is invalid index, not invalid state. Cores sealed before
	// MediaEjectIndex check the index first, so they answer 2 even while
	// media_busy is high and never reach the invalid-state (4) reject.
	if (!CommandRejected(error, FesSimpleComputerErrorInvalidIndex))
		return classify(error, response);

	// Cores that added eject before MediaEjectIndex use control-index begin
	// with argument 0. Invalid state on that command is still a busy loader.
	error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaBegin),
		static_cast<std::uint8_t>(FesSimpleComputerControlIndex), 0, deadline, &response);
	// Response 3 is invalid argument, not busy (busy is response 4). The
	// sealed golden mailbox rejects argument 0 because it is below
	// MediaMinBytes; media-begin-zero stays that reject, and those bitstreams
	// have no media_busy input. The busy guard arrived in the same change as
	// argument-0 eject, so this core never answers a later begin with error 4.
	// Any legal begin drops media_ready and media_size immediately. A copy
	// already inside $0347 finishes within kLegacyLoaderCopyBoundMs while
	// readiness is left alone. The minimum begin waits until the runtime
	// clock advances by that bound. Repeated samples of one millisecond are
	// normal on SteadyClock and are not a stall; a clock that stays flat
	// across the bound returns busy and does not write the begin.
	// This is not a loader-idle sample. tape_busy is not in the GPI word, and
	// holding execution reset would clear tapeloader only by restarting the
	// CPU, which drops the BASIC session clear is supposed to leave running.
	// A LOAD that first fetches $0347 during the bound can still overlap the
	// begin. Do not commit afterwards: commit would mark the minimum blob ready.
	if (CommandRejected(error, FesSimpleComputerErrorInvalidArgument)) {
		const std::uint64_t now = gp_.NowMs();
		const std::uint64_t idle_at = now > std::numeric_limits<std::uint64_t>::max() -
			kLegacyLoaderCopyBoundMs ? std::numeric_limits<std::uint64_t>::max() :
			now + kLegacyLoaderCopyBoundMs;
		if (idle_at >= deadline)
			return {ErrorCode::busy, "tape loader is busy", "input"};
		const Error waited = gp_.WaitUntilMs(idle_at, deadline);
		if (!waited.ok())
			return {ErrorCode::busy, "tape loader is busy", "input"};
		error = gp_.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaBegin),
			static_cast<std::uint8_t>(FesSimpleComputerControlIndex),
			static_cast<std::uint16_t>(FesSimpleComputerMediaMinBytes),
			deadline, &response);
		const Error classified = classify(error, response);
		if (classified.ok() || classified.code == ErrorCode::busy) return classified;
		return {ErrorCode::io_failed,
			"FES computer media clear failed after sealed media begin: " +
				classified.message,
			"input"};
	}
	const Error classified = classify(error, response);
	if (classified.ok() || classified.code == ErrorCode::busy) return classified;
	return {ErrorCode::io_failed,
		"FES computer media clear failed after invalid eject index: " +
			classified.message,
		"input"};
}

Error FesGpCoreDriver::StreamInfo(MediaStreamInfo* output) const
{
	if (!stream_verified_ || output == nullptr)
		return {ErrorCode::unsupported_interface, "verified media stream is unavailable",
			"compatibility"};
	*output = stream_info_;
	return {};
}

Error FesGpCoreDriver::StreamCommand(std::uint8_t opcode, std::uint8_t index,
	std::uint16_t argument, std::uint64_t deadline)
{
	std::uint16_t response = 0;
	Error error = gp_.Exchange(opcode, index, argument, deadline, &response);
	if (error.ok() && response != 0) error = Io("invalid media stream response");
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::AbortMediaStream(std::uint64_t deadline)
{
	if (!stream_pending_) return {};
	// Exchange refuses all writes after an ambiguous ACK; never replay a mutation.
	Error error = StreamCommand(FesSimpleComputerOpcodeMediaStreamAbort,
		FesSimpleComputerControlIndex, 0, deadline);
	if (error.ok()) stream_pending_ = false;
	return error;
}

Error FesGpCoreDriver::LoadMediaStream(const ComputerMediaSnapshot& media,
	Clock& clock, std::uint64_t deadline)
{
	MediaStreamInfo info;
	Error error = StreamInfo(&info);
	if (!error.ok()) return error;
	if (stream_pending_) return Io("media stream requires recovery");
	if (media.size() < info.minimum || media.size() > info.maximum)
		return {ErrorCode::invalid_request, "media exceeds live stream capacity", "request"};
	// Also retain ownership if hold-reset itself completes ambiguously.
	stream_pending_ = true;
	error = Quiesce({}, deadline).error;
	if (!error.ok()) return error;
	// Mark pending before the first Begin word: its acceptance invalidates readiness.
	stream_pending_ = true;
	const std::uint16_t header[] = {static_cast<std::uint16_t>(media.size()),
		static_cast<std::uint16_t>(media.size() >> 16),
		static_cast<std::uint16_t>(media.crc32()),
		static_cast<std::uint16_t>(media.crc32() >> 16)};
	for (std::uint8_t index = 0; index < 4 && error.ok(); ++index)
		error = StreamCommand(FesSimpleComputerOpcodeMediaStreamBegin,
			index, header[index], deadline);
	std::array<std::uint8_t, FesSimpleComputerMediaStreamChunkMaxBytes> bytes = {};
	for (std::uint32_t offset = 0; offset < media.size() && error.ok();) {
		const auto length = std::min<std::uint32_t>(bytes.size(), media.size() - offset);
		error = media.Read(offset, bytes.data(), length, clock, deadline);
		const std::uint16_t chunk[] = {static_cast<std::uint16_t>(offset),
			static_cast<std::uint16_t>(offset >> 16), static_cast<std::uint16_t>(length)};
		for (std::uint8_t index = 0; index < 3 && error.ok(); ++index)
			error = StreamCommand(FesSimpleComputerOpcodeMediaStreamChunk,
				index, chunk[index], deadline);
		for (std::uint32_t byte = 0; byte < length && error.ok(); byte += 2) {
			const std::uint16_t word = static_cast<std::uint16_t>(bytes[byte] |
				(byte + 1 < length ? static_cast<std::uint16_t>(bytes[byte + 1]) << 8 : 0));
			error = StreamCommand(FesSimpleComputerOpcodeMediaStreamData,
				static_cast<std::uint8_t>(byte / 2), word, deadline);
		}
		offset += length;
	}
	if (error.ok()) error = StreamCommand(FesSimpleComputerOpcodeMediaStreamCommit,
		FesSimpleComputerControlIndex, 0, deadline);
	if (!error.ok()) return error;
	error = Gameplay(FesGpGameplayRelease, deadline).error;
	if (error.ok()) {
		reset_held_ = false;
		stream_pending_ = false;
	}
	return WithPhase(error, "input");
}

bool FesGpCoreDriver::MediaGeometryCapable(std::uint8_t unit) const
{
    return home_computer_ && unit == 0 &&
        (observed_capabilities_ & FesComputerCapabilityMediaAtariStFloppyGeometry) != 0;
}

bool FesGpCoreDriver::MediaTracksCapable(std::uint8_t unit) const
{
    return MediaGeometryCapable(unit) && st_floppy_tracks_;
}

bool FesGpCoreDriver::TapeWriteCapable() const
{
	return home_computer_ && tape_write_ &&
		(observed_capabilities_ & FesComputerCapabilityMediaZx81TapeWrite) != 0;
}

bool FesGpCoreDriver::MediaWriteCapable(std::uint8_t unit) const
{
	if (fes_core_) {
		if (!fes_core_removable_ || unit >= FesCoreMediaUnitCount ||
			(fes_core_unit_flags_[unit] & FesCoreMediaFlagWritableMask) == 0)
			return false;
		for (const auto& info : media_units_)
			if (info.unit == unit && info.interface.id == FesCoreInterfaceStorageRemovableID)
				return true;
		return false;
	}
	if (!home_computer_ || unit != 0) return false;
	for (const auto& info : media_units_)
		if (info.unit == unit && ((floppy_write_ && info.interface.id == FesComputerInterfaceMediaAtariStFloppyID) ||
			(c64_disk_write_ && info.interface.id == FesComputerInterfaceMediaC64DiskID) ||
			(pcxt_floppy_write_ && info.interface.id == FesComputerInterfaceMediaPcxtFloppyID))) return true;
	return false;
}

Error FesGpCoreDriver::ResumeMedia(std::uint8_t unit, std::uint64_t deadline)
{
	if (!MediaWriteCapable(unit)) return {ErrorCode::unsupported_interface, "writable medium is inactive", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	const std::uint8_t op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaSnapshotControl) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaSnapshotControl);
	const std::uint16_t arg = static_cast<std::uint16_t>(fes_core_ ? FesCoreMediaSnapshotResume : FesComputerMediaSnapshotResume);
	return ComputerCommand(op, unit, arg, deadline);
}

Error FesGpCoreDriver::MarkMediaSaved(std::uint8_t unit, std::uint64_t deadline)
{
	if (!MediaWriteCapable(unit)) return {ErrorCode::unsupported_interface, "writable medium is inactive", "input"};
	const std::uint8_t op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaSnapshotControl) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaSnapshotControl);
	const std::uint16_t arg = static_cast<std::uint16_t>(fes_core_ ? FesCoreMediaSnapshotSaved : FesComputerMediaSnapshotSaved);
	return ComputerCommand(op, unit, arg, deadline);
}

Error FesGpCoreDriver::RefreshMediaState(std::uint8_t unit, std::uint64_t deadline)
{
	MediaUnitCapability* target = FindMediaUnit(unit);
	if (!target) return {ErrorCode::unsupported_interface, "media unit is inactive", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	std::uint16_t state = 0;
	error = ReadMediaState(unit, deadline, &state);
	if (!error.ok()) return error;
	if (state != FesComputerMediaStateEmpty && state != FesComputerMediaStateLoading &&
		state != FesComputerMediaStateReady) return Io("invalid observed media unit state");
	target->state = state == FesComputerMediaStateReady ? MediaUnitState::ready :
		state == FesComputerMediaStateLoading ? MediaUnitState::loading : MediaUnitState::empty;
	return {};
}

Error FesGpCoreDriver::CaptureMedia(std::uint8_t unit, Clock& clock, std::uint64_t deadline,
	std::vector<unsigned char>* output)
{
	if (!output) return {ErrorCode::invalid_request, "missing media capture destination", "input"};
	output->clear();
	if (!MediaWriteCapable(unit)) return {ErrorCode::unsupported_interface, "writable medium is inactive", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	const std::uint8_t ctrl_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaSnapshotControl) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaSnapshotControl);
	const std::uint8_t info_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaSnapshotInfo) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaSnapshotInfo);
	const std::uint8_t chunk_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaSnapshotChunk) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaSnapshotChunk);
	const std::uint8_t data_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaSnapshotData) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaSnapshotData);
	const std::uint16_t freeze_arg = static_cast<std::uint16_t>(fes_core_ ? FesCoreMediaSnapshotFreeze : FesComputerMediaSnapshotFreeze);
	error = ComputerCommand(ctrl_op, unit, freeze_arg, deadline);
	if (!error.ok()) return error;
	std::uint16_t info[FesComputerMediaSnapshotInfoStride] = {};
	for (unsigned field = 0; field < FesComputerMediaSnapshotInfoStride; ++field) {
		error = gp_.Exchange(info_op, static_cast<std::uint8_t>(unit * FesComputerMediaSnapshotInfoStride + field), 0, deadline, &info[field]);
		if (!error.ok()) return WithPhase(error, "input");
	}
	const std::uint32_t size = info[FesComputerMediaSnapshotSizeLoField] | (static_cast<std::uint32_t>(info[FesComputerMediaSnapshotSizeHiField]) << 16);
	const auto* medium = FindMediaUnit(unit);
	const bool pcxt = medium && medium->interface.id == FesComputerInterfaceMediaPcxtFloppyID;
	const bool c64 = medium && medium->interface.id == FesComputerInterfaceMediaC64DiskID;
	const bool valid_layout = fes_core_ ?
		(medium && size >= medium->min_bytes && size <= medium->max_bytes) :
		(c64 ?
			info[FesComputerMediaSnapshotLayoutTagField] == FesComputerC64DiskLayoutTag &&
			info[FesComputerMediaSnapshotLayoutMajorField] == FesComputerC64DiskLayoutMajor &&
			info[FesComputerMediaSnapshotLayoutMinorField] == FesComputerC64DiskLayoutMinor && size == FesComputerC64DiskBytes :
		pcxt ?
			info[FesComputerMediaSnapshotLayoutTagField] == FesComputerPcxtFloppyLayoutTag &&
			info[FesComputerMediaSnapshotLayoutMajorField] == FesComputerPcxtFloppyLayoutMajor &&
			info[FesComputerMediaSnapshotLayoutMinorField] == FesComputerPcxtFloppyLayoutMinor && size == FesComputerPcxtFloppyBytes :
			info[FesComputerMediaSnapshotLayoutTagField] == FesComputerAtariStFloppyLayoutTag &&
			info[FesComputerMediaSnapshotLayoutMajorField] == FesComputerAtariStFloppyLayoutMajor &&
			info[FesComputerMediaSnapshotLayoutMinorField] == (size == FesComputerAtariStFloppyBytes ? FesComputerAtariStFloppyLayoutMinor : FesComputerAtariStFloppyGeometryLayoutMinor) && AtariStSizeAdmitted(size, MediaGeometryCapable(unit), false));
	if ((info[FesComputerMediaSnapshotFlagsField] & ~(FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotDirtyMask | FesComputerMediaSnapshotFrozenMask | FesComputerMediaSnapshotBusyMask)) != 0 ||
		(info[FesComputerMediaSnapshotFlagsField] & (FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotFrozenMask | FesComputerMediaSnapshotBusyMask)) != (FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotFrozenMask) ||
		!valid_layout || info[FesComputerMediaSnapshotChunkMaxField] != FesComputerMediaChunkMaxBytes)
		return Io("invalid frozen floppy media snapshot identity");
	std::vector<unsigned char> bytes;
	bytes.reserve(size);
	for (std::uint32_t offset = 0; offset < size;) {
		if (clock.NowMs() >= deadline) return Io("media snapshot deadline expired");
		std::uint16_t length = static_cast<std::uint16_t>(std::min<std::uint32_t>(FesComputerMediaChunkMaxBytes, size - offset));
		if (fes_core_ && (length & 1u) != 0 && length != 1) length = static_cast<std::uint16_t>(length - 1);
		const std::uint16_t header[3] = {static_cast<std::uint16_t>(offset), static_cast<std::uint16_t>(offset >> 16), length};
		for (unsigned word = 0; word < 3; ++word) {
			error = ComputerCommand(chunk_op, static_cast<std::uint8_t>(unit * FesComputerMediaHeaderStride + word), header[word], deadline);
			if (!error.ok()) return error;
		}
		const unsigned words = length == 1 ? 1u : length / 2u;
		for (unsigned ordinal = 0; ordinal < words; ++ordinal) {
			std::uint16_t data = 0;
			error = gp_.Exchange(data_op, static_cast<std::uint8_t>(ordinal), 0, deadline, &data);
			if (!error.ok()) return WithPhase(error, "input");
			if (length == 1) {
				if ((data >> 8) != 0) return Io("invalid media snapshot tail");
				bytes.push_back(static_cast<unsigned char>(data));
			} else {
				bytes.push_back(static_cast<unsigned char>(data));
				bytes.push_back(static_cast<unsigned char>(data >> 8));
			}
		}
		offset += length;
	}
	std::uint16_t epoch = 0, flags = 0;
	error = gp_.Exchange(info_op, static_cast<std::uint8_t>(unit * FesComputerMediaSnapshotInfoStride + FesComputerMediaSnapshotEpochField), 0, deadline, &epoch);
	if (error.ok()) error = gp_.Exchange(info_op, static_cast<std::uint8_t>(unit * FesComputerMediaSnapshotInfoStride), 0, deadline, &flags);
	if (!error.ok()) return WithPhase(error, "input");
	if (epoch != info[FesComputerMediaSnapshotEpochField] || flags != info[FesComputerMediaSnapshotFlagsField]) return Io("frozen media changed during capture");
	*output = std::move(bytes);
	return {};
}

Error FesGpCoreDriver::CaptureZx81Tape(Clock& clock, std::uint64_t deadline,
	std::vector<unsigned char>* output)
{
	if (!output) return {ErrorCode::invalid_request, "missing ZX81 tape destination", "input"};
	output->clear();
	if (!TapeWriteCapable()) return {ErrorCode::unsupported_interface, "ZX81 tape save is inactive", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	std::uint16_t initial_flags = 0;
	error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &initial_flags);
	if (!error.ok()) return WithPhase(error, "input");
	const std::uint16_t initial_known = FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotDirtyMask |
		FesComputerMediaSnapshotFrozenMask | FesComputerMediaSnapshotBusyMask;
	if ((initial_flags & ~initial_known) != 0) return Io("invalid ZX81 tape snapshot state");
	// A fresh machine (or a PR-slot wake-up / overflowed SAVE with !save_ready
	// and !save_busy) has no completed SAVE, so Freeze is rejected by the
	// mailbox with E_STATE (4). Treat !ready && !busy as no bytes to capture.
	if ((initial_flags & (FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotBusyMask)) == 0) return {};
	error = ComputerCommand(FesComputerOpcodeMediaSnapshotControl, 0, FesComputerMediaSnapshotFreeze, deadline);
	if (!error.ok()) return error;
	auto resume = [&]() {
		const Error abandoned = ComputerCommand(FesComputerOpcodeMediaSnapshotControl, 0,
			FesComputerMediaSnapshotResume, deadline);
		if (!abandoned.ok() && error.ok()) error = abandoned;
	};
	std::uint16_t info[FesComputerMediaSnapshotInfoStride] = {};
	for (unsigned field = 0; field < FesComputerMediaSnapshotInfoStride; ++field) {
		error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo,
			static_cast<std::uint8_t>(field), 0, deadline, &info[field]);
		if (!error.ok()) {
			error = WithPhase(error, "input");
			resume();
			return error;
		}
	}
	const std::uint32_t size = info[FesComputerMediaSnapshotSizeLoField] |
		(static_cast<std::uint32_t>(info[FesComputerMediaSnapshotSizeHiField]) << 16);
	const std::uint16_t flags = info[FesComputerMediaSnapshotFlagsField];
	const std::uint16_t known = FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotDirtyMask |
		FesComputerMediaSnapshotFrozenMask | FesComputerMediaSnapshotBusyMask;
	const std::uint16_t ready_frozen = FesComputerMediaSnapshotReadyMask |
		FesComputerMediaSnapshotFrozenMask;
	if ((flags & ~known) != 0 ||
		(flags & (ready_frozen | FesComputerMediaSnapshotBusyMask)) != ready_frozen ||
		info[FesComputerMediaSnapshotLayoutTagField] != FesComputerZx81TapeLayoutTag ||
		info[FesComputerMediaSnapshotLayoutMajorField] != FesComputerZx81TapeLayoutMajor ||
		info[FesComputerMediaSnapshotLayoutMinorField] != FesComputerZx81TapeLayoutMinor ||
		info[FesComputerMediaSnapshotChunkMaxField] != FesComputerMediaChunkMaxBytes) {
		error = Io("invalid frozen ZX81 tape snapshot");
		resume();
		return error;
	}
	if ((flags & FesComputerMediaSnapshotDirtyMask) == 0) {
		error = ComputerCommand(FesComputerOpcodeMediaSnapshotControl, 0,
			FesComputerMediaSnapshotResume, deadline);
		return error;
	}
	if (size < FesComputerZx81TapeMinBytes || size > FesComputerZx81TapeMaxBytes) {
		error = Io("invalid frozen ZX81 tape size");
		resume();
		return error;
	}
	std::vector<unsigned char> bytes;
	bytes.reserve(size);
	for (std::uint32_t offset = 0; offset < size && error.ok();) {
		if (clock.NowMs() >= deadline) {
			error = Io("ZX81 tape snapshot deadline expired");
			break;
		}
		std::uint16_t length = static_cast<std::uint16_t>(std::min<std::uint32_t>(
			FesComputerMediaChunkMaxBytes, size - offset));
		if ((length & 1u) != 0 && length != 1) length = static_cast<std::uint16_t>(length - 1);
		const std::uint16_t header[3] = {static_cast<std::uint16_t>(offset),
			static_cast<std::uint16_t>(offset >> 16), length};
		for (unsigned word = 0; word < 3 && error.ok(); ++word)
			error = ComputerCommand(FesComputerOpcodeMediaSnapshotChunk,
				static_cast<std::uint8_t>(word), header[word], deadline);
		const unsigned words = length == 1 ? 1u : length / 2u;
		for (unsigned ordinal = 0; ordinal < words && error.ok(); ++ordinal) {
			std::uint16_t data = 0;
			error = gp_.Exchange(FesComputerOpcodeMediaSnapshotData,
				static_cast<std::uint8_t>(ordinal), 0, deadline, &data);
			if (!error.ok()) error = WithPhase(error, "input");
			else if (length == 1) {
				if ((data >> 8) != 0) error = Io("invalid ZX81 tape tail");
				else bytes.push_back(static_cast<unsigned char>(data));
			} else {
				bytes.push_back(static_cast<unsigned char>(data));
				bytes.push_back(static_cast<unsigned char>(data >> 8));
			}
		}
		offset += length;
	}
	if (error.ok() && bytes.size() != size) error = Io("incomplete ZX81 tape snapshot");
	std::uint16_t epoch = 0, end_flags = 0;
	if (error.ok()) error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo,
		FesComputerMediaSnapshotEpochField, 0, deadline, &epoch);
	if (error.ok()) error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &end_flags);
	if (error.ok() && (epoch != info[FesComputerMediaSnapshotEpochField] || end_flags != flags))
		error = Io("frozen ZX81 tape changed during capture");
	if (!error.ok()) {
		resume();
		return error;
	}
	// Keep the completed snapshot frozen and dirty until the host has durably
	// stored the library row and explicitly acknowledges it.
	*output = std::move(bytes);
	return {};
}

Error FesGpCoreDriver::AcknowledgeZx81Tape(std::uint64_t deadline)
{
	if (!TapeWriteCapable())
		return {ErrorCode::unsupported_interface, "ZX81 tape save is inactive", "request"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	std::uint16_t flags = 0;
	error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &flags);
	if (!error.ok()) return WithPhase(error, "save");
	const std::uint16_t required = FesComputerMediaSnapshotReadyMask |
		FesComputerMediaSnapshotDirtyMask | FesComputerMediaSnapshotFrozenMask;
	const std::uint16_t known = required | FesComputerMediaSnapshotBusyMask;
	if ((flags & ~known) != 0 ||
		(flags & (required | FesComputerMediaSnapshotBusyMask)) != required)
		return {ErrorCode::save_failed, "ZX81 SAVE snapshot is not awaiting acknowledgement", "save"};
	return ComputerCommand(FesComputerOpcodeMediaSnapshotControl, 0,
		FesComputerMediaSnapshotSaved, deadline);
}

Error FesGpCoreDriver::EnsureZx81TapeSaved(std::uint64_t deadline)
{
	if (!TapeWriteCapable()) return {};
	return CheckZx81SnapshotSaved(deadline);
}

Error FesGpCoreDriver::EnsureRetainedComputerSaved(const CoreDescriptor& descriptor,
	std::uint64_t deadline)
{
	// The retained image's machine interfaces must all be ones this runtime
	// serves, under a supported fes.computer minor: they say what it may hold
	// unsaved. The shell's own interfaces are checked by package admission
	// before this guard runs.
	std::uint16_t needed_minor = 0;
	if (!CheckDe25DeclaredInterfaces(descriptor, &needed_minor).ok() || descriptor.abi.id != FesComputerABIID ||
		descriptor.abi.major != 1 || descriptor.abi.minor < needed_minor || descriptor.abi.minor > FesComputerABIMinor)
		return {ErrorCode::unsupported_interface, "retained computer requires a supported media contract", "save"};
	// The lost process owned the game ID and file lock. GP identity alone
	// cannot establish whether the guest changed backup storage.
	if (DeclaresDe25NdsLoader(descriptor))
		return {ErrorCode::save_failed, "a retained DS session may contain unsaved backup data", "save"};
	const bool tape = De25Declares(descriptor, FesComputerInterfaceMediaZx81TapeWriteID);
	const bool floppy = De25Declares(descriptor, FesComputerInterfaceMediaAtariStFloppyWriteID) ||
		De25Declares(descriptor, FesComputerInterfaceMediaC64DiskWriteID) ||
		De25Declares(descriptor, FesComputerInterfaceMediaPcxtFloppyWriteID);
	// A window machine's disk lives in HPS DDR behind the lost session's
	// window, and its dirty chunks were that session's to store. Until a
	// retained window and its save state can be recovered, nothing may
	// replace the machine: its guest disk writes would be lost.
	if (DeclaresDe25HpsWindow(descriptor) &&
		(DeclaresDe25AtaPaged(descriptor) || De25Declares(descriptor, FesComputerInterfacePc386MachineID)))
		return {ErrorCode::save_failed, "a retained window machine's disk cannot be checked for unsaved changes", "save"};
	// Normal Identify discovers a newly programmed empty unit. A lost image
	// can have media loaded: verify its live identity/capabilities only, then
	// use the same SAVE check, without publishing active driver state.
	const Error identity = gp_.Identify(descriptor, deadline);
	if (!identity.ok()) return identity;
	if (tape) return CheckZx81SnapshotSaved(deadline);
	// A read-only machine (the Spectrum's cassette) holds nothing to save.
	return floppy ? CheckFloppySnapshotSaved(deadline) : Error{};
}

Error FesGpCoreDriver::CheckFloppySnapshotSaved(std::uint64_t deadline)
{
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	const std::uint16_t known = FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotDirtyMask |
		FesComputerMediaSnapshotFrozenMask | FesComputerMediaSnapshotBusyMask;
	std::uint16_t flags = 0;
	error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &flags);
	if (!error.ok()) return WithPhase(error, "save");
	if ((flags & ~known) != 0) return Io("invalid floppy snapshot state");
	// An empty drive has no snapshot and nothing to save.
	if (flags == 0) return {};
	// Freeze waits out a sector in flight, so the dirty bit read after it is
	// final. Nothing is acknowledged: an unsaved disk stays unsaved.
	error = ComputerCommand(FesComputerOpcodeMediaSnapshotControl, 0,
		FesComputerMediaSnapshotFreeze, deadline, nullptr, "save");
	if (!error.ok()) return error;
	error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &flags);
	if (!error.ok()) return WithPhase(error, "save");
	const std::uint16_t required = FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotFrozenMask;
	if ((flags & ~known) != 0 ||
		(flags & (required | FesComputerMediaSnapshotBusyMask)) != required)
		return {ErrorCode::io_failed, "invalid frozen floppy state", "save"};
	if ((flags & FesComputerMediaSnapshotDirtyMask) != 0)
		return {ErrorCode::save_failed, "floppy changes must be stored before stopping", "save"};
	return {};
}

Error FesGpCoreDriver::ReadFirmwareInfo(std::uint64_t deadline, FirmwareInfo* info)
{
	std::uint16_t words[FesFirmwareUploadInfoReceivedHigh + 1] = {};
	for (std::uint8_t field = 0; field <= FesFirmwareUploadInfoReceivedHigh; ++field) {
		const Error error = gp_.Exchange(FesFirmwareUploadOpcodeInfo, field, 0, deadline, &words[field]);
		if (!error.ok()) return WithPhase(error, "firmware");
	}
	info->bytes = words[FesFirmwareUploadInfoBytesLow] |
		(static_cast<std::uint32_t>(words[FesFirmwareUploadInfoBytesHigh]) << 16);
	info->state = words[FesFirmwareUploadInfoState];
	info->received = words[FesFirmwareUploadInfoReceivedLow] |
		(static_cast<std::uint32_t>(words[FesFirmwareUploadInfoReceivedHigh]) << 16);
	if (info->bytes == 0 || info->bytes > FesFirmwareUploadMaxBytes ||
		info->state > FesFirmwareUploadStateReady || info->received > info->bytes)
		return WithPhase(Io("invalid live firmware upload endpoint"), "firmware");
	return {};
}

Error FesGpCoreDriver::UploadFirmware(const ComputerMediaSnapshot& image, Clock& clock,
	std::uint64_t deadline, bool* uploaded)
{
	if (uploaded != nullptr) *uploaded = false;
	firmware_ready_ = false;
	if (!home_computer_ || !firmware_upload_)
		return {ErrorCode::unsupported_interface,
			"firmware upload is not declared by the active computer", "firmware"};
	// Begin is valid only while execution is held.
	if (!reset_held_)
		return {ErrorCode::busy, "firmware upload requires held execution", "firmware"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return WithPhase(error, "firmware");
	FirmwareInfo info;
	error = ReadFirmwareInfo(deadline, &info);
	if (!error.ok()) return error;
	if (info.bytes != image.size())
		return {ErrorCode::core_mismatch, "firmware size differs from the core's upload endpoint",
			"firmware", std::to_string(info.bytes) + " bytes", std::to_string(image.size()) + " bytes"};
	if (info.state == FesFirmwareUploadStateReady) {
		firmware_ready_ = true;
		return {};
	}
	const std::uint16_t header[] = {static_cast<std::uint16_t>(image.size()),
		static_cast<std::uint16_t>(image.size() >> 16),
		static_cast<std::uint16_t>(image.crc32()),
		static_cast<std::uint16_t>(image.crc32() >> 16)};
	for (std::uint8_t word = 0; word < 4 && error.ok(); ++word)
		error = ComputerCommand(FesFirmwareUploadOpcodeBegin, word, header[word], deadline,
			nullptr, "firmware");
	std::array<std::uint8_t, 512> bytes = {};
	for (std::uint32_t offset = 0; offset < image.size() && error.ok();) {
		const auto length = std::min<std::uint32_t>(bytes.size(), image.size() - offset);
		error = WithPhase(image.Read(offset, bytes.data(), length, clock, deadline), "firmware");
		// The index is the word ordinal modulo 256; the low byte is stored
		// first, and the last word of an odd image carries one byte.
		if (error.ok())
			error = WithPhase(gp_.SendBytes(FesFirmwareUploadOpcodeData, bytes.data(), length, deadline), "firmware");
		offset += length;
	}
	if (error.ok())
		error = ComputerCommand(FesFirmwareUploadOpcodeCommit, 0, 0, deadline, nullptr, "firmware");
	if (error.ok()) error = ReadFirmwareInfo(deadline, &info);
	if (error.ok() && (info.state != FesFirmwareUploadStateReady || info.received != image.size()))
		error = WithPhase(Io("firmware image is not ready after commit"), "firmware");
	if (!error.ok()) return error;
	firmware_ready_ = true;
	if (uploaded != nullptr) *uploaded = true;
	return {};
}

Error FesGpCoreDriver::CheckZx81SnapshotSaved(std::uint64_t deadline)
{
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	std::uint16_t initial_flags = 0;
	error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &initial_flags);
	if (!error.ok()) return WithPhase(error, "save");
	const std::uint16_t initial_known = FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotDirtyMask |
		FesComputerMediaSnapshotFrozenMask | FesComputerMediaSnapshotBusyMask;
	if ((initial_flags & ~initial_known) != 0) return Io("invalid ZX81 tape snapshot state");
	// Freeze is valid only after SAVE completed. With !save_ready and !save_busy
	// (including stale PR-slot dirty/frozen wake-up bits or an overflowed SAVE),
	// there is no completed snapshot to persist and Stop can proceed without
	// hitting E_STATE (4). Keep failing if SAVE is busy or ready && dirty.
	if ((initial_flags & (FesComputerMediaSnapshotReadyMask | FesComputerMediaSnapshotBusyMask)) == 0) return {};
	error = ComputerCommand(FesComputerOpcodeMediaSnapshotControl, 0,
		FesComputerMediaSnapshotFreeze, deadline);
	if (!error.ok()) return error;
	std::uint16_t flags = 0;
	error = gp_.Exchange(FesComputerOpcodeMediaSnapshotInfo, 0, 0, deadline, &flags);
	if (!error.ok()) return WithPhase(error, "save");
	const std::uint16_t required = FesComputerMediaSnapshotReadyMask |
		FesComputerMediaSnapshotFrozenMask;
	const std::uint16_t known = required | FesComputerMediaSnapshotDirtyMask |
		FesComputerMediaSnapshotBusyMask;
	if ((flags & ~known) != 0 ||
		(flags & (required | FesComputerMediaSnapshotBusyMask)) != required)
		return {ErrorCode::io_failed, "invalid frozen ZX81 tape state", "save"};
	if ((flags & FesComputerMediaSnapshotDirtyMask) != 0)
		return {ErrorCode::save_failed, "ZX81 SAVE must be stored before stopping", "save"};
	return {};
}

Error FesGpCoreDriver::SendMouseRelative(std::int16_t dx, std::int16_t dy,
	std::uint8_t buttons, std::uint64_t deadline)
{
	return SendPointerRelative(0, dx, dy, buttons, deadline);
}

Error FesGpCoreDriver::SendPointerRelative(std::uint8_t port, std::int16_t dx, std::int16_t dy,
	std::uint8_t buttons, std::uint64_t deadline)
{
	if ((!home_computer_ && !fes_core_) || !mouse_relative_)
		return {ErrorCode::unsupported_interface, "relative mouse is inactive", "input"};
	if (buttons > (fes_core_ ? FesCorePointerButtonMask : FesComputerMouseButtonMask) ||
		port >= (fes_core_ ? FesCorePointerPortCount : 1u))
		return {ErrorCode::invalid_request, "invalid pointer relative index", "input"};
	std::int32_t x = dx, y = dy;
	const std::uint8_t op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodePointerRelative) :
		static_cast<std::uint8_t>(FesComputerOpcodeMouseRelative);
	const std::uint8_t index = fes_core_ ? static_cast<std::uint8_t>((port << FesCorePointerPortShift) | buttons) : buttons;
	do {
		const auto step_x = std::max(-128, std::min(127, x));
		const auto step_y = std::max(-128, std::min(127, y));
		const std::uint16_t argument = static_cast<std::uint8_t>(step_x) |
			(static_cast<std::uint16_t>(static_cast<std::uint8_t>(step_y)) << 8);
		std::uint16_t response = 0;
		Error error = gp_.Exchange(op, index, argument, deadline, &response);
		if (error.ok() && response != 0)
			error = {ErrorCode::io_failed, "invalid mouse acknowledgement", "input"};
		if (!error.ok()) return WithPhase(error, "input");
		x -= step_x;
		y -= step_y;
	} while (x != 0 || y != 0);
	return {};
}

Error FesGpCoreDriver::SendPointerAbsolute(std::uint8_t port, std::uint16_t x, std::uint16_t y,
	std::uint8_t buttons, std::uint64_t deadline)
{
	if (!fes_core_ || !fes_core_pointer_)
		return {ErrorCode::unsupported_interface, "absolute pointer is inactive", "input"};
	if (port >= FesCorePointerPortCount || buttons > FesCorePointerButtonMask)
		return {ErrorCode::invalid_request, "invalid absolute pointer index", "input"};
	const std::uint8_t base = static_cast<std::uint8_t>(port * FesCorePointerAbsStride);
	const std::uint16_t values[3] = {x, y, buttons};
	for (std::uint8_t field = 0; field < 3; ++field) {
		std::uint16_t response = 0;
		Error error = gp_.Exchange(FesCoreOpcodePointerAbsolute, static_cast<std::uint8_t>(base + field),
			values[field], deadline, &response);
		if (error.ok() && response != 0)
			error = {ErrorCode::io_failed, "invalid absolute pointer acknowledgement", "input"};
		if (!error.ok()) return WithPhase(error, "input");
	}
	return {};
}

// fes.keyboard.events: one pass of the host's side. Held, the core takes no
// event and has nothing queued, so the keys wait for the release.
Error FesGpCoreDriver::ServiceKeyboard(std::uint64_t deadline, bool* pending)
{
	*pending = false;
	if ((!home_computer_ && !fes_core_) || !keyboard_events_ || reset_held_) return {};
	const std::uint8_t event_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeKeyboardEvent) :
		static_cast<std::uint8_t>(FesComputerOpcodeKeyboardEvent);
	const std::uint8_t status_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeKeyboardStatus) :
		static_cast<std::uint8_t>(FesComputerOpcodeKeyboardStatus);
	Error error = key_events_.Service([&](std::uint8_t opcode, std::uint8_t index,
		std::uint16_t argument, std::uint16_t* response) {
		return gp_.Exchange(opcode, index, argument, deadline, response);
	}, event_op, status_op);
	if (!error.ok()) return WithPhase(error, "input");
	*pending = key_events_.pending();
	return {};
}

Error FesGpCoreDriver::SetKeyboardHid(const KeyboardHidRows& rows, std::uint64_t deadline)
{
	if ((!home_computer_ && !fes_core_) || (!keyboard_hid_ && !keyboard_events_))
		return {ErrorCode::unsupported_interface, "keyboard HID is inactive", "input"};
	if ((rows[0] & FesComputerKeyboardReservedRow0Mask) != 0 ||
		(rows[FesComputerKeyboardModifierRow] & ~FesComputerKeyboardModifierMask) != 0)
		return {ErrorCode::invalid_request, "invalid keyboard HID rows", "input"};
	if (keyboard_events_) {
		// The snapshot is the keys that are down. The difference from what
		// the core has accepted goes as events in ServiceKeyboard's steps,
		// the first of them straight after this.
		key_events_.SetDesired(rows);
		return {};
	}
	const bool known = hid_rows_known_;
	// Each row is a separate, observable transaction, with no upper bound on
	// the time between rows. Split a change into releases and makes so a key
	// can never overtake its modifier even across a slow acknowledgement.
	// If the previous state is unknown, first neutralize keys then modifiers:
	// a failed transaction can have reached the core despite the error.
	hid_rows_known_ = false;
	const std::uint8_t kbd_op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeKeyboardHid) :
		static_cast<std::uint8_t>(FesComputerOpcodeKeyboardHid);
	auto write_row = [&](std::uint8_t row, std::uint16_t value) -> Error {
		std::uint16_t response = 0;
		Error error = gp_.Exchange(kbd_op, row, value, deadline,
			&response);
		if (error.ok() && response != 0)
			error = {ErrorCode::io_failed, "invalid keyboard HID acknowledgement", "input"};
		if (!error.ok()) return WithPhase(error, "input");
		hid_rows_[row] = value;
		return {};
	};
	constexpr std::uint8_t modifier = FesComputerKeyboardModifierRow;
	if (!known) {
		for (std::uint8_t row = 0; row < FesComputerKeyboardRowCount; ++row) {
			Error error = write_row(row, 0);
			if (!error.ok()) return error;
		}
	}
	for (std::uint8_t row = 0; row < modifier; ++row) {
		const std::uint16_t retained = hid_rows_[row] & rows[row];
		if (retained == hid_rows_[row]) continue;
		Error error = write_row(row, retained);
		if (!error.ok()) return error;
	}
	const std::uint16_t retained_modifiers = hid_rows_[modifier] & rows[modifier];
	if (retained_modifiers != hid_rows_[modifier]) {
		Error error = write_row(modifier, retained_modifiers);
		if (!error.ok()) return error;
	}
	if (hid_rows_[modifier] != rows[modifier]) {
		Error error = write_row(modifier, rows[modifier]);
		if (!error.ok()) return error;
	}
	for (std::uint8_t row = 0; row < modifier; ++row) {
		if (hid_rows_[row] == rows[row]) continue;
		Error error = write_row(row, rows[row]);
		if (!error.ok()) return error;
	}
	hid_rows_known_ = true;
	return {};
}

MediaUnitCapability* FesGpCoreDriver::FindMediaUnit(std::uint8_t unit)
{
	if (!home_computer_ && !fes_core_) return nullptr;
	for (auto& candidate : media_units_)
		if (candidate.unit == unit) return &candidate;
	return nullptr;
}

Error FesGpCoreDriver::ComputerCommand(std::uint8_t opcode, std::uint8_t index,
	std::uint16_t argument, std::uint64_t deadline, bool* mutation_started,
	const char* phase)
{
	std::uint16_t response = 0;
	Error error = gp_.Exchange(opcode, index, argument, deadline, &response);
	if (mutation_started != nullptr) *mutation_started = error.ok() || gp_.Poisoned();
	if (error.ok() && response != 0) error = Io("invalid FES computer media acknowledgement");
	return WithPhase(error, phase);
}

Error FesGpCoreDriver::ReadMediaInfo(std::uint8_t unit, std::uint64_t deadline,
	LiveMediaInfo* info)
{
	const std::uint8_t op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaInfo) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaInfo);
	std::uint16_t words[FesComputerMediaInfoStateField + 1] = {};
	for (std::uint8_t field = 0; field <= FesComputerMediaInfoStateField; ++field) {
		const Error error = gp_.Exchange(op,
			static_cast<std::uint8_t>(unit * FesComputerMediaInfoStride + field), 0, deadline,
			&words[field]);
		if (!error.ok()) return WithPhase(error, "input");
	}
	info->minimum = words[FesComputerMediaInfoMinLoField] |
		(static_cast<std::uint32_t>(words[FesComputerMediaInfoMinHiField]) << 16);
	info->maximum = words[FesComputerMediaInfoMaxLoField] |
		(static_cast<std::uint32_t>(words[FesComputerMediaInfoMaxHiField]) << 16);
	info->chunk_bytes = words[FesComputerMediaInfoChunkMaxField];
	info->state = words[FesComputerMediaInfoStateField];
	return {};
}

Error FesGpCoreDriver::ReadMediaState(std::uint8_t unit, std::uint64_t deadline,
	std::uint16_t* state)
{
	const std::uint8_t op = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaInfo) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaInfo);
	return WithPhase(gp_.Exchange(op,
		static_cast<std::uint8_t>(unit * FesComputerMediaInfoStride + FesComputerMediaInfoStateField),
		0, deadline, state), "input");
}

Error FesGpCoreDriver::RecoverComputerMailbox(std::uint64_t deadline)
{
	if (!gp_.Poisoned()) return {};
	// Realign from the live ACK, then prove that the same core still answers
	// before any media mutation. The ambiguous request itself is not repeated.
	Error error = gp_.Realign(deadline);
	if (error.ok() && !have_identity_) error = Io("FES computer identity is unavailable");
	if (error.ok()) error = gp_.Identify(identified_, deadline);
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::TransferMediaUnit(MediaUnitCapability& unit,
	const ComputerMediaSnapshot& media, Clock& clock, std::uint64_t deadline,
	bool* mutation_started)
{
	*mutation_started = false;
	LiveMediaInfo info;
	Error error = ReadMediaInfo(unit.unit, deadline, &info);
	if (!error.ok()) return error;
	if (info.state < FesComputerMediaStateEmpty || info.state > FesComputerMediaStateReady)
		return Io("FES computer media unit is absent");
	unit.state = info.state == FesComputerMediaStateReady ? MediaUnitState::ready :
		info.state == FesComputerMediaStateLoading ? MediaUnitState::loading : MediaUnitState::empty;
	if (info.chunk_bytes != FesComputerMediaChunkMaxBytes ||
		info.minimum < FesComputerMediaMinBytes || info.minimum > info.maximum ||
		info.maximum > FesComputerMediaMaxBytes)
		return Io("invalid live FES computer media unit limits");
	if (unit.interface.id == FesComputerInterfaceMediaAtariStFloppyID &&
		(info.minimum != (MediaGeometryCapable(unit.unit) ? FesComputerAtariStFloppyGeometryMinBytes : FesComputerAtariStFloppyBytes) ||
                 info.maximum != (MediaGeometryCapable(unit.unit) ? FesComputerAtariStFloppyGeometryMaxBytes : FesComputerAtariStFloppyBytes)))
		return Mismatch("Atari ST floppy live limits differ from its contract",
			"limits matching the declared Atari ST geometry contract", "minimum=" + std::to_string(info.minimum) +
			" maximum=" + std::to_string(info.maximum));
	error = C64MediaLimits(unit.interface.id, info.minimum, info.maximum);
	if (!error.ok()) return error;
	if (unit.interface.id == FesComputerInterfaceMediaPcxtFloppyID &&
		(info.minimum != FesComputerPcxtFloppyBytes || info.maximum != FesComputerPcxtFloppyBytes))
		return Mismatch("PC/XT floppy live limits differ from its contract",
			"exact 360 KiB medium", "minimum=" + std::to_string(info.minimum) +
			" maximum=" + std::to_string(info.maximum));
	unit.min_bytes = info.minimum;
	unit.max_bytes = info.maximum;
	unit.chunk_bytes = info.chunk_bytes;
	if (unit.interface.id == FesComputerInterfaceMediaAtariStFloppyID &&
        !AtariStSizeAdmitted(media.size(), MediaGeometryCapable(unit.unit), MediaTracksCapable(unit.unit)))
        return {ErrorCode::invalid_request, "unsupported Atari ST image geometry", "request"};
	const bool tracks = MediaTracksCapable(unit.unit) && media.size() == kAtariStTrackImageBytes;
	if (!tracks && (media.size() < info.minimum || media.size() > info.maximum))
		return {ErrorCode::invalid_request, "media size is outside the live unit limits", "request"};
	if (unit.interface.id == FesComputerInterfaceMediaC64TapeID) {
		error = ValidateC64Tape(media, clock, deadline);
		if (!error.ok()) return error;
	}
	const std::uint16_t header[] = {static_cast<std::uint16_t>(media.size()),
		static_cast<std::uint16_t>(media.size() >> 16),
		static_cast<std::uint16_t>(media.crc32()),
		static_cast<std::uint16_t>(media.crc32() >> 16)};
	const std::uint8_t op_begin = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaBegin) : static_cast<std::uint8_t>(FesComputerOpcodeMediaBegin);
	const std::uint8_t op_chunk = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaChunk) : static_cast<std::uint8_t>(FesComputerOpcodeMediaChunk);
	const std::uint8_t op_data = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaData) : static_cast<std::uint8_t>(FesComputerOpcodeMediaData);
	const std::uint8_t op_commit = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaCommit) : static_cast<std::uint8_t>(FesComputerOpcodeMediaCommit);
	for (std::uint8_t word = 0; word < 4 && error.ok(); ++word) {
		error = ComputerCommand(op_begin,
			static_cast<std::uint8_t>(unit.unit * FesComputerMediaHeaderStride + word),
			header[word], deadline,
			word == FesComputerMediaBeginTotalLoWord ? mutation_started : nullptr);
		// A rejected first header leaves the current disk untouched. Accepted
		// or ambiguous word 0 makes it loading: the machine sees an empty drive.
		if (*mutation_started) unit.state = MediaUnitState::loading;
	}
	std::array<std::uint8_t, FesComputerMediaChunkMaxBytes> bytes = {};
	for (std::uint32_t offset = 0; offset < media.size() && error.ok();) {
		const auto length = std::min<std::uint32_t>(bytes.size(), media.size() - offset);
		error = media.Read(offset, bytes.data(), length, clock, deadline);
		const std::uint16_t chunk[] = {static_cast<std::uint16_t>(offset),
			static_cast<std::uint16_t>(offset >> 16), static_cast<std::uint16_t>(length)};
		for (std::uint8_t word = 0; word < 3 && error.ok(); ++word)
			error = ComputerCommand(op_chunk,
				static_cast<std::uint8_t>(unit.unit * FesComputerMediaHeaderStride + word),
				chunk[word], deadline);
		if (error.ok()) error = gp_.SendBytes(op_data, bytes.data(), length, deadline);
		offset += length;
	}
	if (error.ok())
		error = ComputerCommand(op_commit, unit.unit, 0, deadline);
	std::uint16_t state = 0;
	if (error.ok()) error = ReadMediaState(unit.unit, deadline, &state);
	if (error.ok() && state != FesComputerMediaStateReady)
		error = Io("FES computer media unit is not ready after commit");
	if (error.ok()) unit.state = MediaUnitState::ready;
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::AbandonMediaUnit(MediaUnitCapability& unit, std::uint64_t deadline)
{
	const std::uint8_t op_eject = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaEject) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaEject);
	Error error = RecoverComputerMailbox(deadline);
	if (error.ok())
		error = ComputerCommand(op_eject, unit.unit, 0, deadline);
	// Without an acknowledged eject the unit is not known to be ready.
	unit.state = error.ok() ? MediaUnitState::empty : MediaUnitState::loading;
	return error;
}

Error FesGpCoreDriver::InsertMedia(std::uint8_t unit, const ComputerMediaSnapshot& media,
	Clock& clock, std::uint64_t deadline, std::uint32_t cleanup_ms)
{
	MediaUnitCapability* target = FindMediaUnit(unit);
	if (target == nullptr)
		return {ErrorCode::unsupported_interface,
			"media unit is not declared by the active computer", "request"};
	if (media.size() < FesComputerMediaMinBytes || media.size() > FesComputerMediaMaxBytes)
		return {ErrorCode::invalid_request, "media size exceeds the computer media limit", "request"};
	Error error = RecoverComputerMailbox(deadline);
	bool mutation_started = false;
	if (error.ok()) error = TransferMediaUnit(*target, media, clock, deadline, &mutation_started);
	if (error.ok()) return {};
	// Discovery or a completed first-Begin rejection did not replace the disk.
	// Ejecting here could destroy it as soon as a busy guest writer drains.
	if (!mutation_started) return error;
	// Never repeat an ambiguous mutation: eject this unit once, report the
	// failure and leave execution released.
	const Error ejected = AbandonMediaUnit(*target, AddDeadline(gp_.NowMs(), cleanup_ms));
	if (!ejected.ok()) error.message += "; media eject failed: " + ejected.message;
	return error;
}

Error FesGpCoreDriver::EjectMedia(std::uint8_t unit, std::uint64_t deadline)
{
	MediaUnitCapability* target = FindMediaUnit(unit);
	if (target == nullptr)
		return {ErrorCode::unsupported_interface,
			"media unit is not declared by the active computer", "request"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	const std::uint8_t op_eject = fes_core_ ? static_cast<std::uint8_t>(FesCoreOpcodeMediaEject) :
		static_cast<std::uint8_t>(FesComputerOpcodeMediaEject);
	error = ComputerCommand(op_eject, unit, 0, deadline);
	// A completed rejection changes no endpoint state; an ambiguous one might.
	if (!error.ok()) {
		// Invalid state is the completed busy rejection defined by the computer
		// mailbox. Preserve it as busy so clients can distinguish this pre-eject
		// no-op from a numeric rejection while confirming the post-eject state.
		if (CommandRejected(error, FesSimpleComputerErrorInvalidState))
			return {ErrorCode::busy, "media unit eject is busy", "input"};
		if (gp_.Poisoned()) target->state = MediaUnitState::loading;
		return error;
	}
	target->state = MediaUnitState::empty;
	std::uint16_t state = 0;
	error = ReadMediaState(unit, deadline, &state);
	if (error.ok() && state != FesComputerMediaStateEmpty) {
		target->state = state == FesComputerMediaStateReady ? MediaUnitState::ready :
			MediaUnitState::loading;
		error = Io("FES computer media unit is not empty after eject");
	}
	return WithPhase(error, "input");
}

CoreDriverResult FesGpCoreDriver::Start(const CoreDriverContext&,
	std::uint64_t deadline)
{
	if (stream_pending_) return {Io("incomplete media stream cannot start"), false, ""};
	if (home_computer_ || fes_core_) {
		// Native activation may insert an initial library disk before Start.
		// Release preserves that disk; the first HID snapshot writes every row.
		hid_rows_known_ = false;
		// The endpoint refuses this release itself. Refusing here keeps the
		// mailbox untouched and names the missing step.
		if (firmware_upload_ && !firmware_ready_)
			return {{ErrorCode::invalid_request,
				"machine firmware must be uploaded before execution is released", "firmware"}, false, ""};
		CoreDriverResult result = Gameplay(
			static_cast<std::uint16_t>(fes_core_ ? FesCoreExecutionRelease : FesComputerExecutionRelease),
			deadline);
		if (result.error.ok()) reset_held_ = false;
		result.error = WithPhase(std::move(result.error), "transport");
		return result;
	}
	const Error controller_neutral = NeutralizeControllers(deadline);
	if (!controller_neutral.ok()) return {controller_neutral, true, ""};
	if (computer_) {
		CoreDriverResult neutralized = NeutralizeKeyboard(deadline);
		if (!neutralized.error.ok()) return neutralized;
	}
	// Fresh stream endpoints and media-bearing applications reject release
	// until media is committed. Activation publishes the reset-held session.
	if (stream_verified_ || (application_ && media_)) return Quiesce({}, deadline);
	CoreDriverResult result = Gameplay(
		static_cast<std::uint16_t>(FesGpGameplayRelease), deadline);
	if (result.error.ok())
		reset_held_ = false;
	result.error = WithPhase(std::move(result.error), "transport");
	return result;
}

Error FesGpCoreDriver::DataControl(std::uint16_t argument, std::uint64_t deadline)
{
	std::uint16_t response = 0;
	Error error =
		gp_.Exchange(data_.control, FesGpControlIndex, argument, deadline, &response);
	if (error.ok() && response != 0)
		error = Io("invalid persistence control response");
	return WithPhase(error, "core_data");
}
Error FesGpCoreDriver::CaptureData(
	const CoreDriverContext&, std::uint64_t deadline, std::vector<std::uint16_t>* output)
{
	if (!persistence_verified_ || reset_held_ || !output)
		return Io("persistence snapshot is unavailable");
	// An input fault can leave the shared mailbox poisoned. Realign from the
	// live ACK and verify this is still the same core before freezing its data.
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	freeze_attempted_ = true;
	error = DataControl(static_cast<std::uint16_t>(fes_core_ ? FesCorePersistControlFreeze : FesGpDataFreeze), deadline);
	std::vector<std::uint16_t> snapshot;
	for (std::uint16_t index = 0; index < data_.word_count && error.ok(); ++index) {
		std::uint16_t value = 0;
		error = gp_.Exchange(
			data_.read, static_cast<std::uint8_t>(index), 0, deadline, &value);
		if (error.ok())
			snapshot.push_back(value);
	}
	if (error.ok() && !ValidData(snapshot))
		error = Io("invalid persistence snapshot setting");
	if (error.ok())
		*output = std::move(snapshot);
	return WithPhase(error, "core_data");
}
Error FesGpCoreDriver::RestoreData(
	const CoreDriverContext&, const std::vector<std::uint16_t>& words, std::uint64_t deadline)
{
	if (!persistence_verified_ || !reset_held_ || !ValidData(words))
		return Io("persistence restore is unavailable or invalid");
	Error error = DataControl(static_cast<std::uint16_t>(fes_core_ ? FesCorePersistControlBegin : FesGpDataBegin), deadline);
	for (std::size_t index = 0; index < words.size() && error.ok(); ++index) {
		std::uint16_t response = 0;
		error = gp_.Exchange(data_.write, static_cast<std::uint8_t>(index), words[index],
			deadline, &response);
		if (error.ok() && response != 0)
			error = Io("invalid persistence write response");
	}
	if (error.ok())
		error = DataControl(static_cast<std::uint16_t>(fes_core_ ? FesCorePersistControlCommit : FesGpDataCommit), deadline);
	return WithPhase(error, "core_data");
}
bool FesGpCoreDriver::ValidData(const std::vector<std::uint16_t>& words) const
{
	if (words.size() != data_.word_count) return false;
	if (fes_core_) return true;
	return home_computer_ ? (machine_record_ && machine_record_->valid(words)) :
		words[FesGpPongPaddleSpeedIndex] <= FesGpPongPaddleSpeedFast;
}

std::tm WallClockSyncedFloor()
{
	std::tm floor{};
	floor.tm_year = kWallClockSyncedFloorYear - 1900;
	floor.tm_mon = kWallClockSyncedFloorMonth - 1;
	floor.tm_mday = kWallClockSyncedFloorDay;
	floor.tm_hour = kWallClockSyncedFloorHour;
	floor.tm_wday = kWallClockSyncedFloorWeekday;
	return floor;
}

Error FesGpCoreDriver::SetWallClock(const std::tm& local, std::uint64_t deadline)
{
	if (!wall_clock_ || !reset_held_)
		return {ErrorCode::unsupported_interface, "wall clock is unavailable", "transport"};
	// An unsynced kit clock starts the machine at the floor; a leap second is
	// held at 59.
	const std::tm time = WallClockSynced(local) ? local : WallClockSyncedFloor();
	const std::uint32_t max_year = fes_core_ ? FesCoreWallClockMaxYear : FesComputerWallClockMaxYear;
	const std::uint32_t word_count = fes_core_ ? FesCoreWallClockWordCount : FesComputerWallClockWordCount;
	const std::uint8_t opcode = static_cast<std::uint8_t>(fes_core_ ? FesCoreOpcodeWallClock : FesComputerOpcodeWallClock);
	if (time.tm_year + 1900 > static_cast<int>(max_year))
		return {ErrorCode::invalid_request, "kit time is past the wall clock's range", "transport"};
	const std::uint16_t words[] = {
		static_cast<std::uint16_t>(time.tm_year + 1900),
		static_cast<std::uint16_t>((time.tm_mon + 1) | (time.tm_mday << 8)),
		static_cast<std::uint16_t>(time.tm_hour | (time.tm_min << 8)),
		static_cast<std::uint16_t>(std::min(time.tm_sec, 59) | ((time.tm_wday + 1) << 8))};
	Error error;
	for (std::uint8_t index = 0; index < word_count && error.ok(); ++index)
		error = ComputerCommand(opcode, index, words[index], deadline,
			nullptr, "transport");
	return WithPhase(error, "transport");
}

std::uint32_t FesGpCoreDriver::AtaDiskMaxBytes() const
{
	return ata_disk_paged_ ? FesDe25AtaPagedMaxBytes : FesComputerAtaDiskMaxBytes;
}

Error FesGpCoreDriver::ReadAtaDiskInfo(std::uint64_t deadline, AtaDiskInfo* info)
{
	if (!ata_disk_ || !info) return {ErrorCode::unsupported_interface, "ATA disk is unavailable", "input"};
	std::uint16_t words[FesComputerDiskInfoStride] = {};
	for (std::uint8_t field = 0; field < FesComputerDiskInfoStride; ++field) {
		const Error error = gp_.Exchange(FesComputerOpcodeDiskInfo, field, 0, deadline, &words[field]);
		if (!error.ok()) return WithPhase(error, "input");
	}
	info->minimum = words[FesComputerDiskInfoMinLoField] |
		(static_cast<std::uint32_t>(words[FesComputerDiskInfoMinHiField]) << 16);
	info->maximum = words[FesComputerDiskInfoMaxLoField] |
		(static_cast<std::uint32_t>(words[FesComputerDiskInfoMaxHiField]) << 16);
	info->chunk_sectors = words[FesComputerDiskInfoChunkSectorsField];
	info->state = words[FesComputerDiskInfoStateField];
	info->flags = words[FesComputerDiskInfoFlagsField];
	info->epoch = words[FesComputerDiskInfoEpochField];
	return {};
}

Error FesGpCoreDriver::AtaDiskControl(std::uint16_t argument, std::uint64_t deadline)
{
	if (!ata_disk_) return {ErrorCode::unsupported_interface, "ATA disk is unavailable", "input"};
	// A fault save freezes the disk after an input fault may have poisoned
	// the mailbox, so realign and reidentify first, as media operations do.
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	return ComputerCommand(FesComputerOpcodeDiskControl, FesComputerAtaDiskUnit, argument, deadline);
}

Error FesGpCoreDriver::CommitAtaDisk(std::uint32_t sectors, std::uint16_t cylinders, std::uint16_t heads,
	std::uint16_t sectors_per_track, std::uint32_t crc, std::uint64_t deadline, std::uint16_t flags)
{
	if (!ata_disk_) return {ErrorCode::unsupported_interface, "ATA disk is unavailable", "input"};
	const std::uint16_t words[FesComputerDiskCommitWordCount] = {
		static_cast<std::uint16_t>(sectors), static_cast<std::uint16_t>(sectors >> 16),
		cylinders, heads, sectors_per_track,
		static_cast<std::uint16_t>(crc), static_cast<std::uint16_t>(crc >> 16), flags};
	Error error;
	for (std::uint8_t word = 0; word < FesComputerDiskCommitWordCount && error.ok(); ++word)
		error = ComputerCommand(FesComputerOpcodeDiskCommit, word, words[word], deadline);
	if (error.ok()) error = AtaDiskControl(FesComputerDiskControlCommit, deadline);
	// The core reads the whole image from DDR (about 0.2 s for 128 MiB).
	while (error.ok()) {
		std::uint16_t state = 0;
		error = gp_.Exchange(FesComputerOpcodeDiskInfo, FesComputerDiskInfoStateField, 0, deadline, &state);
		if (!error.ok() || state == FesComputerMediaStateReady) break;
		if (state != FesComputerDiskStateVerifying) {
			constexpr std::uint16_t kCrcErrorFlag = 1u << 3;
			std::uint16_t flags = 0;
			error = gp_.Exchange(FesComputerOpcodeDiskInfo, FesComputerDiskInfoFlagsField, 0, deadline, &flags);
			if (error.ok()) {
				if (flags & kCrcErrorFlag)
					error = {ErrorCode::corrupt_data, "the core reported an ATA disk image CRC mismatch", "input"};
				else
					error = {ErrorCode::io_failed,
						"the core left ATA disk verification without reporting ready or a CRC error", "input"};
			}
			break;
		}
		const std::uint64_t now = gp_.NowMs();
		error = gp_.WaitUntilMs(now + 10 < deadline ? now + 10 : deadline, deadline);
	}
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::FloppyControl(std::uint8_t unit, std::uint16_t argument, std::uint64_t deadline)
{
	if (!pc_floppy_ || (unit != FesComputerPcFloppyUnitA && unit != FesComputerPcFloppyUnitB))
		return {ErrorCode::unsupported_interface, "floppy drive is unavailable", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	return ComputerCommand(FesComputerOpcodeDiskControl, unit, argument, deadline);
}

Error FesGpCoreDriver::ReadFloppyFlags(std::uint8_t unit, std::uint64_t deadline, std::uint16_t* flags)
{
	if (!pc_floppy_ || !flags || (unit != FesComputerPcFloppyUnitA && unit != FesComputerPcFloppyUnitB))
		return {ErrorCode::unsupported_interface, "floppy drive is unavailable", "input"};
	return WithPhase(gp_.Exchange(FesComputerOpcodeDiskInfo,
		static_cast<std::uint8_t>(unit * FesComputerDiskInfoStride + FesComputerDiskInfoFlagsField), 0, deadline,
		flags), "input");
}

Error FesGpCoreDriver::AtapiCdControl(std::uint16_t argument, std::uint64_t deadline)
{
	if (!atapi_cd_)
		return {ErrorCode::unsupported_interface, "ATAPI CD-ROM is unavailable", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	return ComputerCommand(FesComputerOpcodeDiskControl, FesComputerAtapiCdUnit, argument, deadline);
}

Error FesGpCoreDriver::ReadAtapiCdInfo(std::uint64_t deadline, AtaDiskInfo* info)
{
	if (!atapi_cd_ || !info)
		return {ErrorCode::unsupported_interface, "ATAPI CD-ROM is unavailable", "input"};
	*info = {};
	std::uint16_t words[FesComputerDiskInfoStride]{};
	for (std::uint8_t field = 0; field < FesComputerDiskInfoStride; ++field) {
		const std::uint8_t index = static_cast<std::uint8_t>(
			FesComputerAtapiCdUnit * FesComputerDiskInfoStride + field);
		const Error error = gp_.Exchange(FesComputerOpcodeDiskInfo, index, 0, deadline, &words[field]);
		if (!error.ok()) return WithPhase(error, "input");
	}
	info->minimum = static_cast<std::uint32_t>(words[FesComputerDiskInfoMinLoField]) |
		(static_cast<std::uint32_t>(words[FesComputerDiskInfoMinHiField]) << 16);
	info->maximum = static_cast<std::uint32_t>(words[FesComputerDiskInfoMaxLoField]) |
		(static_cast<std::uint32_t>(words[FesComputerDiskInfoMaxHiField]) << 16);
	info->chunk_sectors = words[FesComputerDiskInfoChunkSectorsField];
	info->state = words[FesComputerDiskInfoStateField];
	info->flags = words[FesComputerDiskInfoFlagsField];
	info->epoch = words[FesComputerDiskInfoEpochField];
	return {};
}

Error FesGpCoreDriver::CommitFloppy(std::uint8_t unit, std::uint32_t sectors, std::uint16_t cylinders,
	std::uint16_t heads, std::uint16_t sectors_per_track, std::uint32_t crc, bool write_protected,
	std::uint64_t deadline)
{
	if (!pc_floppy_ || (unit != FesComputerPcFloppyUnitA && unit != FesComputerPcFloppyUnitB))
		return {ErrorCode::unsupported_interface, "floppy drive is unavailable", "input"};
	const std::uint16_t words[FesComputerDiskCommitWordCount] = {
		static_cast<std::uint16_t>(sectors), static_cast<std::uint16_t>(sectors >> 16),
		cylinders, heads, sectors_per_track,
		static_cast<std::uint16_t>(crc), static_cast<std::uint16_t>(crc >> 16),
		static_cast<std::uint16_t>(write_protected ? FesComputerDiskCommitWriteProtectMask : 0)};
	Error error;
	for (std::uint8_t word = 0; word < FesComputerDiskCommitWordCount && error.ok(); ++word)
		error = ComputerCommand(FesComputerOpcodeDiskCommit,
			static_cast<std::uint8_t>(unit * FesComputerDiskCommitWordCount + word), words[word], deadline);
	if (error.ok()) error = FloppyControl(unit, FesComputerDiskControlCommit, deadline);
	// The core reads at most 2.88 MB from DDR between the controller's transfers.
	const std::uint8_t state_index =
		static_cast<std::uint8_t>(unit * FesComputerDiskInfoStride + FesComputerDiskInfoStateField);
	while (error.ok()) {
		std::uint16_t state = 0;
		error = gp_.Exchange(FesComputerOpcodeDiskInfo, state_index, 0, deadline, &state);
		if (!error.ok() || state == FesComputerMediaStateReady) break;
		if (state != FesComputerDiskStateVerifying) {
			std::uint16_t flags = 0;
			error = ReadFloppyFlags(unit, deadline, &flags);
			if (error.ok())
				error = (flags & FesComputerDiskFlagErrorMask)
					? Error{ErrorCode::corrupt_data, "the core reported a floppy image CRC mismatch", "input"}
					: Error{ErrorCode::io_failed,
						"the core left floppy verification without reporting ready or a CRC error", "input"};
			break;
		}
		const std::uint64_t now = gp_.NowMs();
		error = gp_.WaitUntilMs(now + 2 < deadline ? now + 2 : deadline, deadline);
	}
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::ReadAtaDirty(std::uint64_t deadline, std::vector<std::uint32_t>* chunks)
{
	if (!ata_disk_ || !chunks) return {ErrorCode::unsupported_interface, "ATA disk is unavailable", "input"};
	chunks->clear();
	const Error recovered = RecoverComputerMailbox(deadline);
	if (!recovered.ok()) return recovered;
	for (std::uint32_t word = 0; word < FesComputerAtaDiskDirtyWordCount; ++word) {
		std::uint16_t bits = 0;
		const Error error = gp_.Exchange(FesComputerOpcodeDiskDirty, static_cast<std::uint8_t>(word), 0,
			deadline, &bits);
		if (!error.ok()) return WithPhase(error, "input");
		for (std::uint32_t bit = 0; bit < FesComputerAtaDiskDirtyChunksPerWord; ++bit)
			if (bits & (1u << bit)) chunks->push_back(word * FesComputerAtaDiskDirtyChunksPerWord + bit);
	}
	return {};
}

Error FesGpCoreDriver::ReadBlockInfo(std::uint8_t unit, std::uint64_t deadline, AtaDiskInfo* info)
{
	if (!fes_core_ || !fes_core_block_ || !info || unit >= FesCoreMediaUnitCount)
		return {ErrorCode::unsupported_interface, "block storage is unavailable", "input"};
	std::uint16_t words[FesCoreBlockInfoStride] = {};
	for (std::uint8_t field = 0; field < FesCoreBlockInfoStride; ++field) {
		const Error error = gp_.Exchange(FesCoreOpcodeBlockInfo,
			static_cast<std::uint8_t>(unit * FesCoreBlockInfoStride + field), 0, deadline, &words[field]);
		if (!error.ok()) return WithPhase(error, "input");
	}
	info->minimum = words[FesCoreBlockInfoMinLoField] |
		(static_cast<std::uint32_t>(words[FesCoreBlockInfoMinHiField]) << 16);
	info->maximum = words[FesCoreBlockInfoMaxLoField] |
		(static_cast<std::uint32_t>(words[FesCoreBlockInfoMaxHiField]) << 16);
	info->chunk_sectors = words[FesCoreBlockInfoChunkSectorsField];
	info->state = words[FesCoreBlockInfoStateField];
	info->flags = words[FesCoreBlockInfoFlagsField];
	info->epoch = words[FesCoreBlockInfoEpochField];
	return {};
}

Error FesGpCoreDriver::BlockControl(std::uint8_t unit, std::uint16_t argument, std::uint64_t deadline)
{
	if (!fes_core_ || !fes_core_block_ || unit >= FesCoreMediaUnitCount)
		return {ErrorCode::unsupported_interface, "block storage is unavailable", "input"};
	Error error = RecoverComputerMailbox(deadline);
	if (!error.ok()) return error;
	return ComputerCommand(FesCoreOpcodeBlockControl, unit, argument, deadline);
}

Error FesGpCoreDriver::CommitBlock(std::uint8_t unit, std::uint32_t sectors, std::uint16_t cylinders,
	std::uint16_t heads, std::uint16_t sectors_per_track, std::uint32_t crc, std::uint16_t flags,
	std::uint64_t deadline)
{
	if (!fes_core_ || !fes_core_block_ || unit >= FesCoreMediaUnitCount || sectors == 0)
		return {ErrorCode::unsupported_interface, "block storage is unavailable", "input"};
	const std::uint16_t words[FesCoreBlockCommitWordCount] = {
		static_cast<std::uint16_t>(sectors), static_cast<std::uint16_t>(sectors >> 16),
		cylinders, heads, sectors_per_track,
		static_cast<std::uint16_t>(crc), static_cast<std::uint16_t>(crc >> 16), flags};
	Error error;
	const std::uint8_t base = static_cast<std::uint8_t>(unit * FesCoreBlockCommitWordCount);
	for (std::uint8_t word = 0; word < FesCoreBlockCommitWordCount && error.ok(); ++word)
		error = ComputerCommand(FesCoreOpcodeBlockCommit, static_cast<std::uint8_t>(base + word), words[word], deadline);
	if (error.ok()) error = BlockControl(unit, FesCoreBlockControlCommit, deadline);
	const std::uint8_t state_index = static_cast<std::uint8_t>(unit * FesCoreBlockInfoStride + FesCoreBlockInfoStateField);
	const std::uint8_t flags_index = static_cast<std::uint8_t>(unit * FesCoreBlockInfoStride + FesCoreBlockInfoFlagsField);
	while (error.ok()) {
		std::uint16_t state = 0;
		error = gp_.Exchange(FesCoreOpcodeBlockInfo, state_index, 0, deadline, &state);
		if (!error.ok() || state == FesCoreMediaStateReady) break;
		if (state != FesCoreBlockStateVerifying) {
			constexpr std::uint16_t kCrcErrorFlag = 1u << 3;
			std::uint16_t st_flags = 0;
			error = gp_.Exchange(FesCoreOpcodeBlockInfo, flags_index, 0, deadline, &st_flags);
			if (error.ok()) {
				error = (st_flags & kCrcErrorFlag)
					? Error{ErrorCode::corrupt_data, "the core reported a block image CRC mismatch", "input"}
					: Error{ErrorCode::io_failed, "the core left block verification without reporting ready or a CRC error", "input"};
			}
			break;
		}
		const std::uint64_t now = gp_.NowMs();
		error = gp_.WaitUntilMs(now + 10 < deadline ? now + 10 : deadline, deadline);
	}
	return WithPhase(error, "input");
}

Error FesGpCoreDriver::ReadBlockDirty(std::uint8_t unit, std::uint64_t deadline, std::vector<std::uint32_t>* chunks)
{
	if (!fes_core_ || !fes_core_block_ || !chunks || unit != 0)
		return {ErrorCode::unsupported_interface, "block storage is unavailable", "input"};
	chunks->clear();
	const Error recovered = RecoverComputerMailbox(deadline);
	if (!recovered.ok()) return recovered;
	for (std::uint32_t word = 0; word < FesCoreBlockDirtyWordCount; ++word) {
		std::uint16_t bits = 0;
		const Error error = gp_.Exchange(FesCoreOpcodeBlockDirty, static_cast<std::uint8_t>(word), 0, deadline, &bits);
		if (!error.ok()) return WithPhase(error, "input");
		for (std::uint32_t bit = 0; bit < 16u; ++bit)
			if (bits & (1u << bit)) chunks->push_back(word * 16u + bit);
	}
	return {};
}

Error FesGpCoreDriver::ResumeData(const CoreDriverContext&, std::uint64_t deadline)
{
	if (!persistence_verified_)
		return Io("persistence resume is unavailable");
	if (!freeze_attempted_)
		return {};
	Error error = DataControl(static_cast<std::uint16_t>(fes_core_ ? FesCorePersistControlResume : FesGpDataResume), deadline);
	if (error.ok())
		freeze_attempted_ = false;
	return error;
}

} // namespace native
} // namespace mister
