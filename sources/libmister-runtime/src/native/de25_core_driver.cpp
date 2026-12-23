// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/de25_core_driver.hpp"
#include "native/de25_core_contract.hpp"
#include "native/artifacts.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_de25_computer.hpp"
#include "native/linux/de25_menu.hpp"
#include "native/hardware.hpp"
#include "native/linux/mmio.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/dreamcast/gdrom_host.h"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <stdexcept>
namespace mister { namespace native {
using namespace generated;
VideoResult De25VideoBringup::BringUpCustom(std::uint64_t, bool)
{
 VideoResult result;
 result.error = {ErrorCode::unsupported_interface, "DE25 video needs the selected core driver", "video"};
 return result;
}
VideoResult De25VideoBringup::BringUp(const IdleRecipe&, std::uint64_t deadline)
{
 return BringUpCustom(deadline);
}
VideoResult De25VideoBringup::BringUpSelected(CoreDriver& driver, std::uint64_t deadline, bool audio)
{
 VideoResult result;
 result.phase = "fpga-video";
 if (audio && !driver.OwnsAudio()) result.error = {ErrorCode::unsupported_interface, "selected DE25 driver has no FPGA-owned audio", "video"};
 else result.error = driver.WaitVideoReady(deadline);
 return result;
}
void De25ComputerCoreDriver::BeginSession()
{
	selected_ = false; core_.clear(); build_.clear(); media_.clear();
	// A lifecycle boundary never clears the protocol client's sticky fault.
}
Error De25ComputerCoreDriver::WaitVideoReady(std::uint64_t deadline)
{
	Error error = Ready();
	return error.ok() ? client_.WaitVideoReady(deadline) : error;
}
Error De25ComputerCoreDriver::Ready() const
{
	if (!selected_ || client_.Poisoned())
		return {ErrorCode::io_failed, "DE25 driver requires a healthy selected identity", "transport"};
	return {};
}
Error De25ComputerCoreDriver::Context(const CoreDriverContext& context) const
{
	Error error = Ready(); if (!error.ok()) return error;
	if (!context.descriptor || context.descriptor->core.id != core_ ||
		context.expected_core != core_ || context.descriptor->build.id != build_)
		return {ErrorCode::core_mismatch, "DE25 driver context changed", "identity"};
	return {};
}
CoreDriverResult De25ComputerCoreDriver::Identify(const CoreDriverContext& context,
	std::uint64_t deadline)
{
	BeginSession();
	const auto* descriptor = context.descriptor;
	if (!descriptor || context.expected_core != descriptor->core.id)
		return {{ErrorCode::core_mismatch, "DE25 selected core context differs", "identity"}, false, ""};
	Error contract = CheckDe25ComputerContract(*descriptor);
	if (!contract.ok()) { contract.phase = "identity"; return {contract, false, ""}; }
	De25ComputerIdentity identity; De25TapeInfo tape;
	Error error = client_.Identify(descriptor->build.id, deadline, &identity, &tape);
	if (!error.ok()) return {error, false, ""};
	core_ = descriptor->core.id; build_ = descriptor->build.id; selected_ = true;
	MediaUnitCapability unit; unit.unit = FesComputerZx81TapeUnit;
	unit.interface = {FesComputerInterfaceMediaZx81TapeID, 1, 0};
	unit.min_bytes = tape.minimum; unit.max_bytes = tape.maximum;
	unit.chunk_bytes = tape.chunk_bytes; unit.saveable = false;
	unit.state = tape.state == FesComputerMediaStateReady ? MediaUnitState::ready :
		tape.state == FesComputerMediaStateLoading ? MediaUnitState::loading : MediaUnitState::empty;
	media_.push_back(unit);
	CoreDriverResult result;
	result.observed_core = core_; result.safe_to_quiesce = true;
	return result;
}
CoreDriverResult De25ComputerCoreDriver::Quiesce(const CoreDriverContext& context,
	std::uint64_t deadline)
{
	Error error = Context(context); if (!error.ok()) return {error, false, ""};
	return {client_.Hold(deadline), true, core_};
}
CoreDriverResult De25ComputerCoreDriver::NeutralizeButtons(const CoreDriverContext& context,
	std::uint64_t deadline)
{
	Error error = Context(context); if (!error.ok()) return {error, false, ""};
	return {client_.SetKeyboardHid({}, deadline), true, core_};
}
CoreDriverResult De25ComputerCoreDriver::SetButtons(const CoreDriverContext& context,
	std::uint16_t buttons, std::uint64_t deadline)
{
	if (buttons) return {{ErrorCode::unsupported_interface, "DE25 ZX81 has no gamepad interface", "input"}, false, ""};
	return NeutralizeButtons(context, deadline);
}
CoreDriverResult De25ComputerCoreDriver::Start(const CoreDriverContext& context,
	std::uint64_t deadline)
{
	Error error = Context(context); if (!error.ok()) return {error, false, ""};
	error = client_.WaitVideoReady(deadline);
	if (!error.ok()) return {error, false, core_};
	error = client_.Run(deadline);
	CoreDriverResult result{error, true, core_};
	result.execution_may_have_run = error.ok() || client_.Poisoned();
	return result;
}
Error De25ComputerCoreDriver::SetKeyboardHid(const KeyboardHidRows& rows,
	std::uint64_t deadline)
{
	Error error = Ready(); return error.ok() ? client_.SetKeyboardHid(rows, deadline) : error;
}
Error De25ComputerCoreDriver::LoadMedia(const std::vector<std::uint8_t>& bytes,
	std::uint64_t deadline)
{
	Error error = Ready(); if (!error.ok()) return error;
	if (bytes.empty() || bytes.size() > FesDe25ComputerZx81TapeMaxBytes)
		return {ErrorCode::invalid_request, "DE25 tape is outside the selected media limits", "request"};
	// Launch binding stays held; Start is the only release operation.
	error = client_.Hold(deadline);
	return error.ok() ? RecordTransfer(client_.LoadTape(bytes, deadline), MediaUnitState::ready) : error;
}
Error De25ComputerCoreDriver::LoadMediaLive(const std::vector<std::uint8_t>& bytes,
	std::uint64_t deadline)
{
	Error error = Ready(); return error.ok() ? RecordTransfer(client_.LoadTape(bytes, deadline), MediaUnitState::ready) : error;
}
Error De25ComputerCoreDriver::ClearMedia(std::uint64_t deadline)
{
	Error error = Ready(); return error.ok() ? RecordTransfer(client_.EjectTape(deadline), MediaUnitState::empty) : error;
}
Error De25ComputerCoreDriver::RecordTransfer(Error error, MediaUnitState success)
{
	if (!media_.empty()) {
		if (error.ok()) media_[0].state = success;
		else if (client_.Poisoned()) media_[0].state = MediaUnitState::loading;
	}
	return error;
}
Error De25ComputerCoreDriver::InsertMedia(std::uint8_t unit,
	const ComputerMediaSnapshot& snapshot, Clock& clock, std::uint64_t deadline,
	std::uint32_t cleanup_ms)
{
	(void)cleanup_ms; // An uncertain DE25 command must never trigger a cleanup command.
	Error error = Ready(); if (!error.ok()) return error;
	if (unit != FesComputerZx81TapeUnit)
		return {ErrorCode::unsupported_interface, "DE25 tape unit is inactive", "request"};
	if (snapshot.size() < media_[0].min_bytes || snapshot.size() > media_[0].max_bytes)
		return {ErrorCode::invalid_request, "DE25 snapshot exceeds live tape limits", "request"};
	std::vector<std::uint8_t> bytes(snapshot.size());
	error = snapshot.Read(0, bytes.data(), bytes.size(), clock, deadline);
	if (!error.ok()) return error;
	return LoadMediaLive(bytes, deadline);
}
Error De25ComputerCoreDriver::EjectMedia(std::uint8_t unit, std::uint64_t deadline)
{
	if (unit != FesComputerZx81TapeUnit)
		return {ErrorCode::unsupported_interface, "DE25 tape unit is inactive", "request"};
	return ClearMedia(deadline);
}

void De25MenuCoreDriver::BeginSession()
{
	selected_ = false; build_.clear();
	// The shared presenter retains any uncertain grant until guarded retirement.
}
Error De25MenuCoreDriver::Context(const CoreDriverContext& context) const
{
	if (!selected_ || !context.descriptor || context.expected_core != "fes.menu" ||
		context.descriptor->build.id != build_)
		return {ErrorCode::core_mismatch, "DE25 MENU selected context differs", "identity"};
	return CheckDe25MenuContract(*context.descriptor);
}
CoreDriverResult De25MenuCoreDriver::Identify(const CoreDriverContext& context, std::uint64_t deadline)
{
	BeginSession();
	if (!context.descriptor || context.expected_core != "fes.menu")
		return {{ErrorCode::core_mismatch, "DE25 MENU selected context differs", "identity"}, false, ""};
	Error error = CheckDe25MenuContract(*context.descriptor);
	std::array<std::uint32_t,4> words{};
	if (error.ok()) error = De25BuildWords(context.descriptor->build.id, &words);
	if (!error.ok()) return {error, false, ""};
	error = menu_.Bind(words, deadline);
	CoreDriverResult result{error, true, error.ok() ? "fes.menu" : ""};
	if (error.ok()) {
		selected_ = true; build_ = context.descriptor->build.id;
		result.safe_to_quiesce = true;
	}
	return result;
}
Error De25MenuCoreDriver::WaitVideoReady(std::uint64_t deadline)
{
	if (!selected_)
		return {ErrorCode::core_mismatch, "DE25 MENU has no selected identity", "video"};
	MenuDisplayInfo info;
	Error error = menu_.ReadInfo(deadline, &info);
	if (error.ok() && (!info.enabled || !info.configured || info.quiesced || info.pending || info.faulted || info.underflows))
		error = {ErrorCode::io_failed, "DE25 MENU has no completed ready frame", "video"};
	return error;
}
CoreDriverResult De25MenuCoreDriver::Quiesce(const CoreDriverContext& context, std::uint64_t deadline)
{
	Error error = Context(context);
	return {error.ok() ? menu_.Quiesce(deadline) : error, true, "fes.menu"};
}
CoreDriverResult De25MenuCoreDriver::NeutralizeButtons(const CoreDriverContext& context, std::uint64_t)
{
	return {Context(context), false, "fes.menu"};
}
CoreDriverResult De25MenuCoreDriver::SetButtons(const CoreDriverContext& context, std::uint16_t buttons,
	std::uint64_t deadline)
{
	if (buttons) return {{ErrorCode::unsupported_interface, "DE25 MENU has no gamepad interface", "input"}, false, ""};
	return NeutralizeButtons(context, deadline);
}
CoreDriverResult De25MenuCoreDriver::Start(const CoreDriverContext& context, std::uint64_t deadline)
{
	Error error = Context(context);
	return {error.ok() ? WaitVideoReady(deadline) : error, false, "fes.menu"};
}
namespace {
constexpr unsigned kBootId = 0x10, kBootRead = 0x18, kBootCursor = 0x34, kBootData = 0x38;
constexpr unsigned kButtons = 0x3c;
constexpr std::uint32_t kUnclaimed = 0x44434231, kClaimed = 0xc4434231;
constexpr std::uint32_t kClaim = 0x434c414d, kClear = 0x434c5221, kCleared = 0x57524102;
constexpr std::uint32_t kStart = 0x52554e21, kStop = 0x53544f50;
constexpr std::uint32_t kStatus = 4, kCommand = 8, kClearStatus = 24;
constexpr std::uint32_t kReady = 1, kRunning = 2, kMemoryFault = 4;
constexpr auto kHealthInterval = std::chrono::milliseconds(5);
constexpr std::uint32_t kFirmwareBase = 0x00800000;
constexpr unsigned kBiosSize = 2 * 1024 * 1024, kFlashSize = 128 * 1024;
constexpr const char* kCore = "fes.dreamcast";

struct DreamcastDriveIo {
    Mmio& mmio;
    std::uint32_t base;
    std::uint32_t read(unsigned address) {
        std::uint32_t value = 0;
        const Error error = mmio.Read32(base + address, &value);
        if (!error.ok()) throw std::runtime_error(error.message);
        return value;
    }
    void write(unsigned address, std::uint32_t value) {
        const Error error = mmio.Write32(base + address, value);
        if (!error.ok()) throw std::runtime_error(error.message);
    }
};
}

De25DreamcastMedia::De25DreamcastMedia() : drive(new DreamcastGdromHost) {}
De25DreamcastMedia::~De25DreamcastMedia() = default;
Error De25DreamcastMedia::Prepare(const DreamcastLaunchFiles& files, Clock& clock, std::uint64_t deadline)
{
    firmware.assign(kBiosSize + kFlashSize, 0xff);
    if (!files.image_path.empty()) {
        if (!drive->mount_image(files.image_path, firmware))
            return {ErrorCode::invalid_request, "invalid staged Dreamcast firmware or disc", "admission"};
        return {};
    }
    const auto copy = [&](const std::string& path, unsigned size, unsigned offset) {
        ComputerMediaSnapshot snapshot;
        Error e = snapshot.Prepare(path, size, size, clock, deadline);
        if (e.ok()) e = snapshot.Read(0, firmware.data() + offset, size, clock, deadline);
        return e;
    };
    Error e = copy(files.bios_path, kBiosSize, 0);
    if (e.ok() && !files.flash_path.empty()) e = copy(files.flash_path, kFlashSize, kBiosSize);
    if (e.ok() && !files.no_disc() && !drive->mount(files.gdi_path.c_str(), false, true))
        e = {ErrorCode::invalid_request, "Dreamcast requires a read-only GDI with adjacent regular tracks", "admission"};
    return e;
}

De25DreamcastCoreDriver::~De25DreamcastCoreDriver() { StopService(); }
void De25DreamcastCoreDriver::StopService()
{
    stop_service_ = true;
    if (service_.joinable()) service_.join();
    std::lock_guard<std::mutex> guard(registers_);
    FinishFrame({ErrorCode::busy, "Dreamcast stopped during capture", "capture"});
}
void De25DreamcastCoreDriver::BeginSession()
{
    StopService();
    std::lock_guard<std::mutex> guard(registers_);
    media_.reset();
    identified_ = claimed_ = launch_ready_ = window_capture_ = false;
    mailbox_base_ = DreamcastGdromHost::cpu_base;
}
Error De25DreamcastCoreDriver::Read(unsigned address, std::uint32_t* value)
{ return mmio_.Read32(mailbox_base_ + address, value); }
Error De25DreamcastCoreDriver::Write(unsigned address, std::uint32_t value)
{ return mmio_.Write32(mailbox_base_ + address, value); }
Error De25DreamcastCoreDriver::WaitRegister(std::uint32_t address, std::uint32_t expected, std::uint64_t deadline)
{
    Error e = Write(kBootCursor, address);
    while (e.ok() && clock_.NowMs() < deadline) {
        std::uint32_t value = 0;
        e = Read(kBootRead, &value);
        if (!e.ok() || value == expected) return e;
        if (value == 0xffffffffu || (address == kStatus && (value & kMemoryFault)) ||
            (address == kClearStatus && value == 0x57524103))
            return {ErrorCode::io_failed, "Dreamcast boot loader reported a memory fault", "transport"};
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return e.ok() ? Error{ErrorCode::io_failed, "Dreamcast boot loader deadline", "transport"} : e;
}
Error De25DreamcastCoreDriver::WaitStopped(std::uint64_t deadline)
{
    // STOP holds the CPU but cannot clear a failed memory transaction.
    // Ready and held permits retiring this image only. Never accept this
    // sticky indication for firmware staging or RUN.
    Error e = Write(kBootCursor, kStatus);
    while (e.ok() && clock_.NowMs() < deadline) {
        std::uint32_t value = 0;
        e = Read(kBootRead, &value);
        if (!e.ok() || value == kReady || value == (kReady | kMemoryFault)) return e;
        if (value != (kReady | kRunning) && value != (kReady | kRunning | kMemoryFault))
            return {ErrorCode::io_failed, "Dreamcast loader did not confirm a safe stop", "transport"};
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    return e.ok() ? Error{ErrorCode::io_failed, "Dreamcast stop deadline", "transport"} : e;
}
CoreDriverResult De25DreamcastCoreDriver::Identify(const CoreDriverContext& context, std::uint64_t deadline)
{
    if (!context.descriptor || context.expected_core != kCore)
        return {{ErrorCode::core_mismatch, "wrong Dreamcast package context", "identity"}, false, ""};
    std::array<std::uint32_t, 4> words{};
    Error e = CheckDe25DreamcastContract(*context.descriptor);
    if (e.ok()) e = De25BuildWords(context.descriptor->build.id, &words);
    if (e.ok()) e = menu_.Bind(words, deadline);
    if (!e.ok()) return {e, false, ""};
    std::lock_guard<std::mutex> guard(registers_);
    window_capture_ = HasDe25DreamcastWindow(*context.descriptor);
    mailbox_base_ = DreamcastGdromHost::cpu_base + (window_capture_ ? 0x40u : 0u);
    std::uint32_t id = 0;
    e = Read(DreamcastGdromHost::Id, &id);
    if (e.ok() && id != DreamcastGdromHost::id)
        e = {ErrorCode::core_mismatch, "Dreamcast GD-ROM identity does not match", "identity"};
    if (e.ok()) e = Read(kBootId, &id);
    if (e.ok() && id != kUnclaimed)
        e = {ErrorCode::core_mismatch, "Dreamcast boot identity is absent or already claimed", "identity"};
    identified_ = e.ok();
    CoreDriverResult result{e, false, e.ok() ? kCore : ""};
    result.safe_to_quiesce = e.ok();
    return result;
}
Error De25DreamcastCoreDriver::Install(std::unique_ptr<De25DreamcastMedia> media, std::uint64_t deadline)
{
    std::lock_guard<std::mutex> guard(registers_);
    if (!identified_ || claimed_ || !media || media->firmware.size() != kBiosSize + kFlashSize)
        return {ErrorCode::invalid_request, "Dreamcast firmware and GDI are not prepared", "admission"};
    Error e = Write(kBootCursor, kClaim);
    std::uint32_t value = 0;
    if (e.ok()) e = Read(kBootId, &value);
    if (e.ok() && value != kClaimed)
        e = {ErrorCode::io_failed, "could not claim the held Dreamcast boot loader", "transport"};
    if (!e.ok()) return e;
    claimed_ = true;
    e = WaitRegister(kStatus, kReady, deadline);
    if (e.ok()) e = Write(kBootCursor, kCommand);
    if (e.ok()) e = Write(kBootData, kClear);
    if (e.ok()) e = WaitRegister(kClearStatus, kCleared, deadline);
    const auto word = [&](std::size_t i) {
        const auto* b = media->firmware.data() + i;
        return std::uint32_t(b[0]) | std::uint32_t(b[1]) << 8 |
               std::uint32_t(b[2]) << 16 | std::uint32_t(b[3]) << 24;
    };
    for (const bool verify : {false, true}) {
        if (e.ok()) e = Write(kBootCursor, kFirmwareBase);
        for (std::size_t i = 0; e.ok() && i < media->firmware.size(); i += 4) {
            if ((i & 4095) == 0 && clock_.NowMs() >= deadline)
                return {ErrorCode::io_failed, "Dreamcast firmware staging deadline", "transport"};
            if (!verify) e = Write(kBootData, word(i));
            else {
                e = Read(kBootRead, &value);
                if (e.ok() && value != word(i))
                    e = {ErrorCode::io_failed, "Dreamcast firmware readback differs", "transport"};
            }
        }
    }
    if (e.ok()) e = WaitRegister(kStatus, kReady, deadline);
    if (e.ok()) {
        std::vector<std::uint8_t>().swap(media->firmware);
        media_ = std::move(media);
        launch_ready_ = true;
    }
    return e;
}
Error De25DreamcastCoreDriver::WaitVideoReady(std::uint64_t deadline)
{
    Error e = menu_.Activate(true, false);
    if (e.ok()) e = menu_.Configure(deadline);
    if (e.ok()) e = menu_.Enable(deadline);
    MenuDisplayInfo info;
    if (e.ok()) e = menu_.ReadInfo(deadline, &info);
    if (e.ok() && (!info.enabled || !info.configured || info.quiesced || info.pending ||
                   info.faulted || info.underflows))
        e = {ErrorCode::io_failed, "Dreamcast display bootstrap is not ready", "video"};
    return e;
}
Error De25DreamcastCoreDriver::CheckRunning()
{
    // The mailbox cursor is shared with framebuffer readback on wet builds.
    // Select status for every sample. The GD-ROM status bit 2 describes DMA.
    std::uint32_t value = 0;
    Error e = Write(kBootCursor, kStatus);
    if (e.ok()) e = Read(kBootRead, &value);
    if (!e.ok() || value == (kReady | kRunning)) return e;
    if (value >= kMemoryFault && value <= (kReady | kRunning | kMemoryFault))
        return {ErrorCode::io_failed, "Dreamcast memory fault during play", "transport",
                "dreamcast_memory_ok", "dreamcast_memory_fault"};
    return {ErrorCode::io_failed, "Dreamcast loader lost running status", "transport",
            "dreamcast_running", "dreamcast_status_lost"};
}
Error De25DreamcastCoreDriver::QueueFrame(std::future<DreamcastFrame>* result)
{
    std::lock_guard<std::mutex> guard(registers_);
    if (window_capture_)
        return {ErrorCode::unsupported_interface, "Dreamcast capture uses CPU HDMI", "capture"};
    if (!result || stop_service_ || capture_)
        return {ErrorCode::busy, "Dreamcast capture needs a free running worker", "capture"};
    capture_.reset(new Capture);
    capture_->deadline = std::chrono::steady_clock::now() + std::chrono::seconds(3);
    *result = capture_->reply.get_future();
    return {};
}

void De25DreamcastCoreDriver::FinishFrame(Error error)
{
    if (!capture_) return;
    if (!error.ok()) capture_->ppm.clear();
    capture_->reply.set_value({std::move(error), std::move(capture_->ppm)});
    capture_.reset();
}

Error De25DreamcastCoreDriver::ReadAt(std::uint32_t address, std::uint32_t* value)
{
    auto e = Write(kBootCursor, address);
    return e.ok() ? Read(kBootRead, value) : e;
}

Error De25DreamcastCoreDriver::ReadFrameChunk()
{
    auto& frame = *capture_;
    if (std::chrono::steady_clock::now() >= frame.deadline)
        return {ErrorCode::io_failed, "Dreamcast framebuffer deadline", "capture"};
    if (!frame.words) {
        std::uint32_t id, control, size, source;
        auto e = ReadAt(28, &id);
        if (!e.ok()) return e;
        if (id != 0x46425231) // FBR1
            return {ErrorCode::unsupported_interface, "Dreamcast image lacks FBR1", "capture"};
        // Reading control latches the size, field and base together. Pixel
        // memory remains live, so a moving guest can tear during a capture.
        e = ReadAt(12, &control);
        if (e.ok()) e = ReadAt(16, &size);
        if (e.ok()) e = ReadAt(20, &source);
        if (!e.ok()) return e;
        frame.depth = 1 + ((control >> 2) & 3);
        frame.words = (size & 1023) + 1;
        frame.rows = ((size >> 10) & 1023) + 1;
        frame.stride = 4 * (frame.words + ((size >> 20) & 1023) - 1);
        const auto base = source & 0xffffff;
        if (!(control & 1) || frame.depth == 1 || (frame.depth == 3 && frame.words % 3) ||
            source >> 25 || (base & 3) || frame.stride < 4 * frame.words ||
            base + (frame.rows - 1) * frame.stride + 4 * frame.words > 0x800000)
            return {ErrorCode::invalid_request, "invalid or disabled Dreamcast RGB field", "capture"};
        frame.address = 0x02000000 + base;
        const auto width = 4 * frame.words / frame.depth;
        frame.ppm = "P6\n" + std::to_string(width) + " " + std::to_string(frame.rows) + "\n255\n";
        frame.ppm.reserve(32 + width * frame.rows * 3);
    }

    // 96 words always end at a pixel boundary, even for packed BGR triples.
    // The health check can seek to status between any two chunks.
    auto e = Write(kBootCursor, frame.address + 4 * frame.x);
    if (!e.ok()) return e;
    const auto count = std::min(96u, frame.words - frame.x);
    std::uint8_t bytes[96 * 4];
    for (unsigned i = 0; i < count; ++i) {
        std::uint32_t word;
        e = Read(kBootRead, &word);
        if (!e.ok()) return e;
        for (unsigned j = 0; j < 4; ++j) bytes[4*i+j] = word >> (8*j);
    }
    for (unsigned i = 0; i < count * 4; i += frame.depth) {
        if (frame.depth == 2) {
            const unsigned p = bytes[i] | (bytes[i+1] << 8);
            const unsigned r = p >> 11, g = (p >> 5) & 63, b = p & 31;
            frame.ppm.push_back(char((r << 3) | (r >> 2)));
            frame.ppm.push_back(char((g << 2) | (g >> 4)));
            frame.ppm.push_back(char((b << 3) | (b >> 2)));
        } else {
            frame.ppm.push_back(char(bytes[i+2]));
            frame.ppm.push_back(char(bytes[i+1]));
            frame.ppm.push_back(char(bytes[i]));
        }
    }
    frame.x += count;
    if (frame.x == frame.words) {
        frame.x = 0;
        frame.address += frame.stride;
        --frame.rows;
    }
    return {};
}

void De25DreamcastCoreDriver::RunService(CoreDriverContext context)
{
    const auto start = std::chrono::steady_clock::now();
    auto next_check = start;
    DreamcastDriveIo io{mmio_, mailbox_base_};
    try {
        while (!stop_service_) {
            const auto now = std::chrono::steady_clock::now();
            const auto time = now - start;
            const auto cycle = std::chrono::duration_cast<std::chrono::nanoseconds>(time).count() / 5;
            bool running;
            {
                std::unique_lock<std::mutex> guard(registers_);
                if (stop_service_) break;
                // Both ends of the copy require a fresh health sample. A
                // failure takes exactly the same recovery path as a normal poll.
                if (now >= next_check || (capture_ && (!capture_->words || !capture_->rows))) {
                    Error error = CheckRunning();
                    if (!error.ok()) {
                        const bool report = !stop_service_.exchange(true);
                        FinishFrame(error);
                        guard.unlock();
                        if (report && context.report_fault)
                            context.report_fault(context.generation, std::move(error));
                        return;
                    }
                    if (capture_ && !capture_->rows && capture_->words) FinishFrame({});
                    next_check = now + kHealthInterval;
                }
                // The HPS loader owns the audio FIFO write offsets (0x34/0x38).
                // Advance the drive clock without writing samples into the loader.
                if (!media_->drive->poll(io, cycle, nullptr, false))
                    throw std::runtime_error(media_->drive->failure());
                running = io.read(DreamcastGdromHost::Status) & 1;
                if (capture_) {
                    auto error = ReadFrameChunk();
                    if (!error.ok()) FinishFrame(std::move(error));
                    else running = true; // service the next chunk without the idle sleep
                }
            }
            if (!running) std::this_thread::sleep_for(std::chrono::milliseconds(1));
        }
    } catch (const std::exception& e) {
        Error error{ErrorCode::io_failed, e.what(), "transport"};
        const bool report = !stop_service_.exchange(true);
        {
            std::lock_guard<std::mutex> guard(registers_);
            FinishFrame(error);
        }
        if (report && context.report_fault)
            context.report_fault(context.generation, std::move(error));
    }
}
CoreDriverResult De25DreamcastCoreDriver::Start(const CoreDriverContext& context, std::uint64_t deadline)
{
    std::lock_guard<std::mutex> guard(registers_);
    if (!launch_ready_ || !media_ || context.expected_core != kCore)
        return {{ErrorCode::invalid_request, "Dreamcast launch has no staged inputs", "transport"}, false, ""};
    launch_ready_ = false;
    try {
        stop_service_ = false;
        service_ = std::thread(&De25DreamcastCoreDriver::RunService, this, context);
    } catch (const std::system_error&) {
        stop_service_ = true;
        return {{ErrorCode::io_failed, "could not start the Dreamcast disc service", "transport"}, false, kCore};
    }
    Error e = Write(kBootCursor, kCommand);
    const bool release_attempted = e.ok();
    if (e.ok()) e = Write(kBootData, kStart);
    if (e.ok()) e = WaitRegister(kStatus, kReady | kRunning, deadline);
    if (!e.ok()) stop_service_ = true;
    CoreDriverResult result{e, release_attempted, kCore};
    result.execution_may_have_run = release_attempted;
    return result;
}
CoreDriverResult De25DreamcastCoreDriver::Quiesce(const CoreDriverContext& context, std::uint64_t deadline)
{
    Error e;
    bool held = false;
    {
        std::lock_guard<std::mutex> guard(registers_);
        if (!identified_ || context.expected_core != kCore)
            return {{ErrorCode::core_mismatch, "Dreamcast core was not identified", "identity"}, false, ""};
        launch_ready_ = false;
        if (claimed_) {
            held = true;
            e = Write(kBootCursor, kCommand);
            if (e.ok()) e = Write(kBootData, kStop);
            if (e.ok()) e = WaitStopped(deadline);
        }
        stop_service_ = true;
    }
    StopService();
    // Hardware releases the drained capture window before it retires scanout.
    if (e.ok() && !window_capture_) e = menu_.Quiesce(deadline);
    if (e.ok()) media_.reset();
    return {e, held, kCore};
}
CoreDriverResult De25DreamcastCoreDriver::NeutralizeButtons(const CoreDriverContext& c, std::uint64_t d)
{ return SetButtons(c, 0, d); }
CoreDriverResult De25DreamcastCoreDriver::SetButtons(const CoreDriverContext&, std::uint16_t buttons, std::uint64_t)
{
    return SetControllerInput(buttons, 0, 0);
}
CoreDriverResult De25DreamcastCoreDriver::SetControllerInput(std::uint16_t buttons, std::int8_t x, std::int8_t y)
{
    std::lock_guard<std::mutex> guard(registers_);
    if (!claimed_) return {{}, false, kCore};
    return {Write(kButtons, EncodeDreamcastInput(buttons, x, y)), true, kCore};
}
std::uint32_t EncodeDreamcastInput(std::uint16_t buttons, std::int8_t x, std::int8_t y)
{
    // A standard Dreamcast stick is radially limited, not a square gate.
    const int magnitude_squared = x * x + y * y;
    if (magnitude_squared > 128 * 128) {
        const float scale = std::sqrt(static_cast<float>(magnitude_squared)) / 128.0f;
        x = static_cast<std::int8_t>(std::lround(x / scale));
        y = static_cast<std::int8_t>(std::lround(y / scale));
    }
    // Maple buttons are inverted by the FPGA when it returns GETCOND.
    const std::uint16_t maple =
        ((buttons & FesGpButtonB) ? 2 : 0) | ((buttons & FesGpButtonA) ? 4 : 0) |
        ((buttons & FesGpButtonStart) ? 8 : 0) | ((buttons & FesGpButtonUp) ? 16 : 0) |
        ((buttons & FesGpButtonDown) ? 32 : 0) | ((buttons & FesGpButtonLeft) ? 64 : 0) |
        ((buttons & FesGpButtonRight) ? 128 : 0) | ((buttons & kDreamcastInputY) ? 512 : 0) |
        ((buttons & kDreamcastInputX) ? 1024 : 0);
    return maple | (std::uint32_t(std::uint8_t(x)) << 16) |
        (std::uint32_t(std::uint8_t(y)) << 24);
}
} } // namespace mister::native
