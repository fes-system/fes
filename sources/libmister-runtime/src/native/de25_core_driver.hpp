// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/core_driver.hpp"
#include "native/de25_computer.hpp"
#include "native/video.hpp"
#include <atomic>
#include <chrono>
#include <mutex>
#include <thread>

class DreamcastGdromHost;

namespace mister { namespace native {
// HDMI configuration belongs to this FPGA image. Linux observes readiness;
// it never writes the DE10 I2C recipe. Core quiesce remains the driver's HOLD.
class De25VideoBringup final : public CoreVideoBringup, public VideoBringup {
public:
 bool SupportsPlatform(NativePlatform p) const override { return p == NativePlatform::de25_nano; }
 VideoResult BringUpCustom(std::uint64_t deadline, bool audio = false) override;
 VideoResult BringUpSelected(CoreDriver&, std::uint64_t, bool audio = false) override;
 VideoResult BringUp(const IdleRecipe&, std::uint64_t) override;
 VideoQuiesceResult Quiesce(std::uint64_t) override { return {}; }
};

// Driver for the explicit reduced BRAM ZX81 profile. The standard computer
// profile instead selects FesGpCoreDriver. Its caller serializes lifecycle/control calls
// and owns the exclusive protocol client.
class De25ComputerCoreDriver final : public CoreDriver {
public:
	explicit De25ComputerCoreDriver(De25Computer& client) : client_(client) {}
	void BeginSession() override;
	Error WaitVideoReady(std::uint64_t deadline) override;
	CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t, std::uint64_t) override;
	CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
	Error SetKeyboardHid(const KeyboardHidRows&, std::uint64_t) override;
	Error LoadMedia(const std::vector<std::uint8_t>&, std::uint64_t) override;
	Error LoadMediaLive(const std::vector<std::uint8_t>&, std::uint64_t) override;
	Error ClearMedia(std::uint64_t) override;
	const std::vector<MediaUnitCapability>& media_units() const override { return media_; }
	Error InsertMedia(std::uint8_t, const ComputerMediaSnapshot&, Clock&,
		std::uint64_t, std::uint32_t) override;
	Error EjectMedia(std::uint8_t, std::uint64_t) override;
private:
	Error Ready() const;
	Error Context(const CoreDriverContext&) const;
	Error RecordTransfer(Error, MediaUnitState);
	De25Computer& client_;
	std::vector<MediaUnitCapability> media_;
	bool selected_ = false;
	std::string core_, build_;
};

class LinuxDe25Menu;
// The application has no guest CPU or GP mailbox. Identify binds the selected
// allocation; Configure performs the two observed black frames before Start.
class De25MenuCoreDriver final : public CoreDriver {
public:
	explicit De25MenuCoreDriver(LinuxDe25Menu& menu) : menu_(menu) {}
	void BeginSession() override;
	Error WaitVideoReady(std::uint64_t) override;
	CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t, std::uint64_t) override;
	CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
private:
	Error Context(const CoreDriverContext&) const;
	LinuxDe25Menu& menu_;
	bool selected_ = false;
	std::string build_;
};
// Host-local immutable launch inputs are opened before any programming.
struct De25DreamcastMedia {
    De25DreamcastMedia();
    ~De25DreamcastMedia();
    Error Prepare(const DreamcastLaunchFiles&, Clock&, std::uint64_t);
    std::vector<std::uint8_t> firmware;
    std::unique_ptr<::DreamcastGdromHost> drive;
};

constexpr std::uint16_t kDreamcastInputX = 0x0100, kDreamcastInputY = 0x0200;
std::uint32_t EncodeDreamcastInput(std::uint16_t buttons, std::int8_t x, std::int8_t y);

class De25DreamcastCoreDriver final : public CoreDriver {
public:
    De25DreamcastCoreDriver(LinuxDe25Menu& menu, Mmio& mmio, Clock& clock)
        : menu_(menu), mmio_(mmio), clock_(clock) {}
    ~De25DreamcastCoreDriver() override;
    void BeginSession() override;
    Error QueueFrame(std::future<DreamcastFrame>*);
    Error Install(std::unique_ptr<De25DreamcastMedia>, std::uint64_t deadline);
    Error WaitVideoReady(std::uint64_t) override;
    CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
    CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
    CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
    CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t, std::uint64_t) override;
    CoreDriverResult SetControllerInput(std::uint16_t, std::int8_t x, std::int8_t y);
    CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
private:
    Error Read(unsigned, std::uint32_t*);
    Error Write(unsigned, std::uint32_t);
    Error WaitRegister(std::uint32_t address, std::uint32_t value, std::uint64_t);
    Error WaitStopped(std::uint64_t);
    Error CheckRunning();
    // Only the disc worker accesses the loader while running. Advance at most
    // one bounded chunk between polls and reselect the cursor every time.
    struct Capture {
        std::promise<DreamcastFrame> reply;
        std::chrono::steady_clock::time_point deadline;
        std::string ppm;
        unsigned address = 0, stride = 0, words = 0, rows = 0, x = 0, depth = 0;
    };
    std::unique_ptr<Capture> capture_;
    Error ReadAt(std::uint32_t, std::uint32_t*);
    Error ReadFrameChunk();
    void FinishFrame(Error);
    void StopService();
    void RunService(CoreDriverContext);
    LinuxDe25Menu& menu_;
    Mmio& mmio_;
    Clock& clock_;
    std::unique_ptr<De25DreamcastMedia> media_;
    std::mutex registers_;
    std::thread service_;
    std::atomic<bool> stop_service_{true};
    std::uint32_t mailbox_base_ = 0;
    bool window_capture_ = false;
    bool identified_ = false, claimed_ = false, launch_ready_ = false;
};

} } // namespace mister::native
