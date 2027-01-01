// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "linux/production_hardware.hpp"

#include "native/de25_hps_window.hpp"
#include "native/artifacts.hpp"
#include "native/core_driver.hpp"
#include "native/fes_gp.hpp"
#include "native/de25_core_driver.hpp"
#include "native/de25_nds_loader.hpp"
#include "native/de25_model3_loader.hpp"
#include "native/de25_mister_shell.hpp"
#include "native/mister_cartridge.hpp"
#include "native/linux/de25_computer_mmio.hpp"
#include "native/linux/de25_nds_mmio.hpp"
#include "native/linux/de25_model3_mmio.hpp"
#include "native/linux/de25_fpga_manager.hpp"
#include "native/linux/de25_menu.hpp"
#include "native/linux/de25_pr_bridge_mmio.hpp"
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/de25_hdmi_pr_shell_session.hpp"
#include "native/hardware.hpp"
#include "native/input.hpp"
#include "native/menu_display.hpp"
#include "native/linux/menu_window.hpp"
#include "native/linux/fpga_manager.hpp"
#include "native/linux/i2c.hpp"
#include "native/linux/input.hpp"
#include "native/linux/mmio.hpp"
#include "native/linux/window_driver.hpp"
#include "native/idle_recipe.hpp"
#include "native/video.hpp"
#include "native/video_recipe.hpp"

#include <cstddef>
#include <cstring>
#include <cstdlib>
#include <fstream>
#include <functional>
#include <mutex>
#include <string>
#include <time.h>
#include <utility>

#ifndef MISTER_RUNTIME_IDLE_RBF
#define MISTER_RUNTIME_IDLE_RBF "/usr/share/mister-runtime/idle.rbf"
#endif

#ifndef MISTER_RUNTIME_CORES_DIR
#define MISTER_RUNTIME_CORES_DIR "/usr/share/mister-runtime/cores"
#endif

namespace mister {
namespace {

const char kDe10Model[] = "Terasic DE10-nano";
const char kDe10Compatible[] = "altr,socfpga-cyclone5\0altr,socfpga";
const char kDe25Model[] = "SoCFPGA Agilex5 Terasic DE25-Nano";
const char kDe25Compatible[] = "intel,socfpga-agilex5-socdk\0intel,socfpga-agilex5";

std::string ProductionArchitecture()
{
#if defined(__linux__) && defined(__arm__) && defined(__ARM_ARCH) && __ARM_ARCH == 7
	return "armv7";
#elif defined(__aarch64__)
	return "aarch64";
#else
	return "unsupported";
#endif
}

std::string DeviceTreeIdentity(const char* path)
{
	std::ifstream stream(path, std::ios::binary);
	std::string bytes(256, '\0');
	stream.read(&bytes[0], bytes.size());
	if (stream.bad()) return {};
	bytes.resize(static_cast<std::size_t>(stream.gcount()));
	return bytes;
}

Error RequireProductionBoard(const std::string& architecture,
	const std::string& model, const std::string& compatible, native::NativePlatform* selected)
{
	// Match the board identity used by FES boot/reset preparation. Raw device-
	// tree properties include their terminating NULs; prefixes are not identities.
	if (architecture == "armv7" && model == std::string(kDe10Model, sizeof(kDe10Model)) &&
		compatible == std::string(kDe10Compatible, sizeof(kDe10Compatible))) {
		*selected = native::NativePlatform::de10_nano; return {};
	}
	if (architecture == "aarch64" && model == std::string(kDe25Model, sizeof(kDe25Model)) &&
		compatible == std::string(kDe25Compatible, sizeof(kDe25Compatible))) {
		*selected = native::NativePlatform::de25_nano; return {};
	}
	return {ErrorCode::unsupported_target,
		"production hardware requires the exact DE10 ARMv7 or DE25 AArch64 board identity", "platform"};
}

class UnavailableHardware final : public Hardware {
public:
	explicit UnavailableHardware(Error reason) : reason_(std::move(reason))
	{
		if (reason_.code != ErrorCode::io_failed)
			reason_ = {ErrorCode::io_failed,
				reason_.message.empty() ? "production hardware unavailable" : reason_.message};
	}
	void SetFaultSink(HardwareFaultSink*) override {}
	HardwareResult LoadIdle() override { return {reason_, false, ""}; }
	Error DuplicateNativeCaptureWindow(int*) override { return reason_; }
	Error DuplicateCoherentArenaFd(int* out) override { if (out) *out = -1; return reason_; }
	Error AdmitCorePackage(const std::string&, const std::string&,
		std::unique_ptr<AdmittedCorePackage>*) override { return reason_; }
	Error InspectCorePackage(const std::string&, const std::string&,
		CorePackageInspection*) override { return reason_; }
	HardwareResult LoadCore(std::unique_ptr<AdmittedCorePackage>,
		std::uint64_t) override { return {reason_, false, ""}; }
	HardwareResult LoadContainedDevelopmentRBF(const std::string&,
		std::uint64_t) override { return {reason_, false, ""}; }

private:
	Error reason_;
};

class SteadyClock final : public native::Clock {
public:
	std::uint64_t NowMs() const override
	{
		struct timespec stamp = {};
		if (clock_gettime(CLOCK_MONOTONIC, &stamp) != 0) std::abort();
		return static_cast<std::uint64_t>(stamp.tv_sec) * 1000u +
			static_cast<std::uint64_t>(stamp.tv_nsec) / 1000000u;
	}
	bool LocalTime(std::tm* output) const override
	{
		std::time_t now;
		return WallTime(&now, output);
	}
	bool WallTime(std::time_t* now, std::tm* local) const override
	{
		*now = std::time(nullptr);
		return *now != static_cast<std::time_t>(-1) && localtime_r(now, local) != nullptr;
	}
};

class ProductionHardware final : public Hardware {
public:
	explicit ProductionHardware(LogSink& log,
        native::NativePlatform platform = native::NativePlatform::de10_nano)
        : opener_(), mmio_(), clock_(), input_device_(clock_), timeouts_(),
          input_session_(input_device_, clock_, timeouts_.core_io_ms)
    {
        const std::vector<std::string> package_roots = {
            "/tmp/fogcast-development/core-packages", "/usr/share/mister-runtime/core-packages"};
        native::VideoBringup* idle = nullptr;
        native::CoreVideoBringup* video = nullptr;
        native::MenuDisplay* display = nullptr;
        native::MenuMemory* memory = nullptr;
        if (platform == native::NativePlatform::de10_nano) {
            fpga_.reset(new native::LinuxFpgaManager(mmio_, clock_));
            i2c_.reset(new native::LinuxI2c(clock_));
            fes_gp_.reset(new native::FesGp(mmio_, clock_));
            spi_.reset(new native::LinuxSpi(mmio_, clock_));
            megadrive_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::megadrive));
            sms_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::master_system));
            gameboy_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::gameboy));
            snes_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::snes));
            nes_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::nes));
            pce_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::pce, &clock_));
            gba_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::gba, &clock_));
            megacd_.reset(new native::MisterCartridgeDriver(*spi_, native::MisterCartridge::megacd, &clock_));
            fes_gp_driver_.reset(new native::FesGpCoreDriver(*fes_gp_));
            menu_display_.reset(new native::MenuDisplayDriver(*fes_gp_, clock_));
            menu_window_.reset(new native::MenuWindow);
            disk_window_.reset(new native::DiskWindow);
            idle_video_.reset(new native::SplashVideoBringup(*i2c_, clock_, log, native::Menu720p60Recipe()));
            game_video_.reset(new native::FixedVideoBringup(*i2c_, clock_, log, native::Menu720p60Recipe()));
            idle = idle_video_.get(); video = game_video_.get();
            display = menu_display_.get(); memory = menu_window_.get();
        } else {
            de25_registers_.reset(new native::De25ComputerMmio(mmio_));
            mister_shell_registers_.reset(new native::De25MisterShellMmio(mmio_));
            mister_shell_.reset(new native::De25MisterShellSpi(*mister_shell_registers_, clock_));
            mister_shell_display_channel_.reset(new native::De25MisterShellDisplay(*mister_shell_registers_, clock_));
            mister_shell_driver_.reset(new native::De25MisterShellCoreDriver(*mister_shell_, mister_shell_display_channel_.get()));
            de25_.reset(new native::De25Computer(*de25_registers_, clock_));
            de25_driver_.reset(new native::De25ComputerCoreDriver(*de25_));
            fes_gp_.reset(new native::FesGp(*de25_registers_,clock_,native::FesGpTransport::de25_computer));
            fes_gp_driver_.reset(new native::FesGpCoreDriver(*fes_gp_));
            menu_display_.reset(new native::MenuDisplayDriver(*fes_gp_,clock_));
            de25_menu_.reset(new native::LinuxDe25Menu(clock_,*menu_display_));
            mister_shell_display_.reset(new native::MenuDisplayDriver(*mister_shell_display_channel_,clock_));
            de25_menu_->SetMisterShellEndpoint(*mister_shell_display_);
            de25_fpga_ = new native::LinuxDe25FpgaManager(clock_,*de25_menu_,package_roots,
                [this](const CoreDescriptor& descriptor,std::uint64_t deadline) {
                    fes_gp_driver_->BeginSession();
                    return fes_gp_driver_->EnsureRetainedComputerSaved(descriptor,deadline);
                });
            fpga_.reset(de25_fpga_);
            de25_menu_driver_.reset(new native::De25MenuCoreDriver(*de25_menu_));
            dreamcast_driver_.reset(new native::De25DreamcastCoreDriver(*de25_menu_, dreamcast_mmio_, clock_));
            de25_nds_mmio_.reset(new native::De25NdsMmio(nds_mmio_));
            nds_loader_.reset(new native::De25NdsLoader(*de25_nds_mmio_, clock_));
            de25_model3_mmio_.reset(new native::De25Model3Mmio(model3_mmio_));
            model3_loader_.reset(new native::De25Model3Loader(*de25_model3_mmio_, clock_));
            de25_video_.reset(new native::De25VideoBringup);
            idle = de25_video_.get(); video = de25_video_.get();
            display = de25_menu_.get(); memory = de25_menu_.get();
            // fes.memory.hps-ddr is the kernel owner's per-session window.
            // A kernel without the owner's window ABI offers none, and the
            // interface stays refused.
            de25_window_kernel_ = native::LinuxDe25WindowKernel();
            de25_window_owner_.reset(new native::De25KernelWindowOwner(*de25_window_kernel_));
            de25_window_.reset(new native::De25HpsWindow(*de25_window_owner_));
            disk_window_.reset(new native::DiskWindow(*de25_window_));
            de25_pr_bridge_mmio_.reset(new native::De25PrBridgeMmio(mmio_));
            de25_pr_bridge_gp_.reset(new native::FesGp(*de25_pr_bridge_mmio_, clock_, native::FesGpTransport::de25_pr_bridge));
            de25_pr_bridge_driver_.reset(new native::FesGpCoreDriver(*de25_pr_bridge_gp_));
            de25_shell_scanout_.reset(new native::LinuxDe25MenuShellScanout(*de25_menu_));
            de25_shell_session_.reset(new native::De25HdmiPrShellSession(
                clock_, *de25_fpga_, *de25_shell_scanout_, de25_window_.get(),
                de25_pr_bridge_gp_.get(), de25_pr_bridge_driver_.get(), disk_window_.get()));
        }
        hardware_.reset(new native::NativeHardware(opener_, *fpga_, *idle, *video,
            input_session_, native::FogCastGamepadIdentity(), clock_, log,
            MISTER_RUNTIME_IDLE_RBF, timeouts_, fes_gp_driver_.get(),
            package_roots,
            native::SplashIdle(), display, memory, disk_window_.get(), platform,
            de25_driver_.get(), de25_menu_driver_.get(), megadrive_.get(), sms_.get(), gameboy_.get(), snes_.get(), nes_.get(), pce_.get(), megacd_.get(), gba_.get(), dreamcast_driver_.get(), mister_shell_driver_.get()));
        hardware_->SetHpsWindow(de25_window_.get());
        if (nds_loader_) {
            hardware_->SetNdsLoader(nds_loader_.get());
        }
        if (model3_loader_) {
            hardware_->SetModel3Loader(model3_loader_.get());
        }
        if (de25_pr_bridge_driver_) {
            hardware_->SetPrShellDriver(de25_pr_bridge_driver_.get());
        }
    }
    Error PrepareDe25()
    {
        // No FPGA/configfs/MMIO mutation: require the matched kernel receipt,
        // permanent owner and ABI before this backend can advertise profiles.
        const auto deadline = clock_.NowMs() + timeouts_.core_io_ms;
        Error error = de25_fpga_->CheckPlatform(deadline);
        return error.ok() ? de25_menu_->CheckOwnerAbi(deadline) : error;
    }
    bool RequiresShutdown() const { return de25_fpga_ != nullptr; }
    Error Shutdown()
    {
        if (de25_shell_session_) {
            const auto st = de25_shell_session_->Status();
            if (st.active || st.poisoned) {
                const HardwareResult shut = ShutdownHdmiPrShell(timeouts_.program_ms, nullptr);
                if (!shut.error.ok()) return shut.error;
            }
        }
        return hardware_->Shutdown();
    }

	void SetFaultSink(HardwareFaultSink* sink) override
	{
		hardware_->SetFaultSink(sink);
	}
	HardwareResult LoadIdle() override { return hardware_->LoadIdle(); }
 HardwareResult ConfigureMenuPackage(const std::string& path,const std::string& id) override {return hardware_->ConfigureMenuPackage(path,id);}
 MenuDisplayStatus menu_display() const override {return hardware_->menu_display();}
 Error CheckIdleDisplayHealth() override {return hardware_->CheckIdleDisplayHealth();}
 bool IdleDisplayHealthDue() const override {return hardware_->IdleDisplayHealthDue();}
 Error SetSessionDisplay(bool visible,bool launcher_focus) override {return hardware_->SetSessionDisplay(visible,launcher_focus);}
 Error ShareMenuWindow(int* fd) override {return hardware_->ShareMenuWindow(fd);}
 Error CaptureMenuFrame(CapturedFrame* result) override {return hardware_->CaptureMenuFrame(result);}
 Error DuplicateNativeCaptureWindow(int* fd) override {return hardware_->DuplicateNativeCaptureWindow(fd);}
 Error DuplicateCoherentArenaFd(int* fd) override {return hardware_->DuplicateCoherentArenaFd(fd);}
 Error MenuBackSlot(std::uint8_t* slot) const override {return hardware_->MenuBackSlot(slot);}
 Error PresentMenuSlot(std::uint8_t slot,const MenuDraw& draw,MenuDisplayInfo* info) override {return hardware_->PresentMenuSlot(slot,draw,info);}
 Error PresentMenuSlotPaced(std::uint8_t slot,std::uint32_t poll_us,MenuDisplayInfo* info) override {return hardware_->PresentMenuSlotPaced(slot,poll_us,info);}
 Error PollMenuScanout(MenuDisplayInfo* info) override {return hardware_->PollMenuScanout(info);}
 Error SetCpuHdmiPresenterSuppressed(bool suppressed) override {return hardware_->SetCpuHdmiPresenterSuppressed(suppressed);}
 Error SetCpuHdmiScanoutCrop(bool crop_960) override {return hardware_->SetCpuHdmiScanoutCrop(crop_960);}
 Error CpuHdmiPictureShape(std::uint16_t* arx,std::uint16_t* ary,std::uint8_t* rotation) override {return hardware_->CpuHdmiPictureShape(arx,ary,rotation);}
 std::string PausedButton() const override {return hardware_->PausedButton();}
 PadActions GamepadActions() const override { return hardware_->GamepadActions(); }
 Error SetDisplayRefresh(std::uint32_t hz) override {
  if (!de25_menu_) return Hardware::SetDisplayRefresh(hz);
  return de25_menu_->SetRefresh(hz, clock_.NowMs() + timeouts_.core_io_ms);
 }
 Error ReadDisplayEdid(DisplayEdid* result) override {
  return de25_menu_ ? de25_menu_->ReadEdid(result) : Hardware::ReadDisplayEdid(result);
 }
 std::uint32_t DisplayRefreshHz() const override {
  return de25_menu_ ? de25_menu_->RefreshHz() : Hardware::DisplayRefreshHz();
 }
 Error PlayMenuAudio(const std::int16_t* pcm48k_stereo, std::size_t frames) override {
  std::unique_lock<std::mutex> lock(shell_mutex_, std::try_to_lock);
  if (!lock.owns_lock()) return {};
  if (de25_shell_session_)
   return de25_shell_session_->PlayMenuAudio(pcm48k_stereo, frames);
  return hardware_->PlayMenuAudio(pcm48k_stereo, frames);
 }
 AudioCaptureFifoRead ReadAudioCaptureFifo(std::int16_t* stereo_out, std::size_t max_frames,
  std::size_t* frames_read, bool clear_first = false) override {
  if (frames_read) *frames_read = 0;
  if (!stereo_out || max_frames == 0 || !frames_read) return AudioCaptureFifoRead::unavailable;
  {
   std::unique_lock<std::mutex> lock(shell_mutex_, std::try_to_lock);
   if (!lock.owns_lock()) return AudioCaptureFifoRead::busy;
   if (de25_pr_bridge_mmio_ && de25_shell_session_) {
    const auto st = de25_shell_session_->Status();
    if (st.active && !st.poisoned && st.scanout_active) {
     std::uint32_t csr = 0;
     if (!de25_pr_bridge_mmio_->Read32(0x28u, &csr).ok() || (csr >> 16) != 0x4143u)
      return AudioCaptureFifoRead::unavailable;
     if (clear_first) {
      if (!de25_pr_bridge_mmio_->Write32(0x28u, 0x01u).ok()) return AudioCaptureFifoRead::unavailable;
      if (!de25_pr_bridge_mmio_->Read32(0x28u, &csr).ok() || (csr >> 16) != 0x4143u)
       return AudioCaptureFifoRead::unavailable;
     }
     const std::size_t level = static_cast<std::size_t>(csr & 0xfffu);
     const std::size_t count = std::min(level, max_frames);
     std::size_t got = 0;
     for (; got < count; ++got) {
      std::uint32_t word = 0;
      if (!de25_pr_bridge_mmio_->Read32(0x2cu, &word).ok()) break;
      stereo_out[got * 2] = static_cast<std::int16_t>(word >> 16);
      stereo_out[got * 2 + 1] = static_cast<std::int16_t>(word & 0xffffu);
     }
     *frames_read = got;
     return AudioCaptureFifoRead::ok;
    }
   }
  }
  if (mister_shell_driver_)
   return mister_shell_driver_->ReadAudioCaptureFifo(stereo_out, max_frames, frames_read, clear_first);
  return AudioCaptureFifoRead::unavailable;
 }
	Error FlushSave() override { return hardware_->FlushSave(); }
	Error FlushFaultSave() override { return hardware_->FlushFaultSave(); }
	bool HasPersistentCartridge() const override { return hardware_->HasPersistentCartridge(); }
	Error RestoreInput(std::uint64_t generation) override
	{
		return hardware_->RestoreInput(generation);
	}
	Error AdmitCorePackage(const std::string& directory,
		const std::string& expected_id,
		std::unique_ptr<AdmittedCorePackage>* package) override
	{
		return hardware_->AdmitCorePackage(directory, expected_id, package);
	}
	Error InspectCorePackage(const std::string& directory,
		const std::string& expected_id, CorePackageInspection* inspection) override
	{
		return hardware_->InspectCorePackage(directory, expected_id, inspection);
	}
	Error AdmitCoreComposition(const std::string& directory, const std::string& id,
		const CoreCompositionRequest& request, std::unique_ptr<AdmittedCorePackage>* output) override
	{
		return hardware_->AdmitCoreComposition(directory, id, request, output);
	}
	Error PrepareCoreData(AdmittedCorePackage* package, const std::string& root,
		const std::string& game_id, CoreData* output) override
	{
		return hardware_->PrepareCoreData(package, root, game_id, output);
	}
	Error RefreshCoreData(AdmittedCorePackage* package, CoreData* output) override
	{
		return hardware_->RefreshCoreData(package, output);
	}
	Error PrepareAtaDisk(AdmittedCorePackage* package, const std::string& game_id,
		const AtaDiskImage& image) override
	{
		return hardware_->PrepareAtaDisk(package, game_id, image);
	}
	Error PreparePc386Floppies(AdmittedCorePackage* package, const std::vector<InitialComputerMedia>& floppies) override
	{ return hardware_->PreparePc386Floppies(package, floppies); }
	Error PreparePc386Cd(AdmittedCorePackage* package, const std::string& game_id,
		const Pc386CdImage& cd_image) override
	{ return hardware_->PreparePc386Cd(package, game_id, cd_image); }
	Error PreparePc386Midi(AdmittedCorePackage* package, const Pc386MidiConfig& midi) override
	{ return hardware_->PreparePc386Midi(package, midi); }
	Error PreparePc386Net(AdmittedCorePackage* package, const Pc386NetConfig& net) override
	{ return hardware_->PreparePc386Net(package, net); }
	Error PreparePc386Serial(AdmittedCorePackage* package, const Pc386SerialConfig& serial) override
	{ return hardware_->PreparePc386Serial(package, serial); }
	Error PrepareInitialComputerMedia(AdmittedCorePackage* package, const InitialComputerMedia& media) override
	{ return hardware_->PrepareInitialComputerMedia(package, media); }
	Error RefreshInitialComputerMedia(AdmittedCorePackage* package) override
	{ return hardware_->RefreshInitialComputerMedia(package); }
	Error AttachProgrammedBitstream(AdmittedCorePackage* package,
		const std::string& path, const std::string& sha256) override
	{
		return hardware_->AttachProgrammedBitstream(package, path, sha256);
	}
	Error InspectMediaData(const MediaDataQuery& query, MediaDataInspection* output) override
	{
		return hardware_->InspectMediaData(query, output);
	}
	Error DiscardMediaData(const MediaDataQuery& query, const std::string& revision,
		MediaDataInspection* output) override
	{
		return hardware_->DiscardMediaData(query, revision, output);
	}
	Error ExportMediaData(const MediaDataQuery& query, const std::string& revision,
		const std::string& path, MediaDataInspection* output) override
	{
		return hardware_->ExportMediaData(query, revision, path, output);
	}
	Error InspectCoreData(const std::string& directory, const std::string& expected_id,
		const std::string& root, const std::string& game_id, CoreData* output) override
	{
		return hardware_->InspectCoreData(directory, expected_id, root, game_id, output);
	}
	Error UpdateCoreSettings(const std::string& directory, const std::string& expected_id,
		const std::string& root, const std::string& game_id, const std::string& revision,
		const CoreSettingsUpdate& update, CoreData* output) override
	{
		return hardware_->UpdateCoreSettings(directory, expected_id, root, game_id, revision,
			update, output);
	}
	Error AttachROMBitstream(AdmittedCorePackage* package, const std::string& path,
		const CoreROMLink& link) override
	{ return hardware_->AttachROMBitstream(package, path, link); }
	Error AttachFirmwareSource(AdmittedCorePackage* package, const std::string& path,
		const CoreROMLink& link) override
	{ return hardware_->AttachFirmwareSource(package, path, link); }
	Error AttachROMsBitstream(AdmittedCorePackage* package, const std::string& path,
		const CoreROMLinks& links) override
	{ return hardware_->AttachROMsBitstream(package, path, links); }
	Error QueueDreamcastFrame(std::future<DreamcastFrame>* result) override
	{ return hardware_->QueueDreamcastFrame(result); }
	Error PrepareDreamcast(AdmittedCorePackage* package, const DreamcastLaunchFiles& files) override
	{ return hardware_->PrepareDreamcast(package, files); }
	Error PrepareNds(AdmittedCorePackage* package, const NdsLaunchFiles& files) override
	{ return hardware_->PrepareNds(package, files); }
	Error PrepareModel3(AdmittedCorePackage* package, const Model3LaunchFiles& files) override
	{ return hardware_->PrepareModel3(package, files); }

	Error RecheckProgrammedBitstream(AdmittedCorePackage* package) override
	{ return hardware_->RecheckProgrammedBitstream(package); }
	Capabilities capabilities() const override { return hardware_->capabilities(); }
	HardwareResult LoadCore(std::unique_ptr<AdmittedCorePackage> package,
		std::uint64_t generation) override
	{
		return hardware_->LoadCore(std::move(package), generation);
	}
	HardwareResult LoadContainedDevelopmentRBF(const std::string& path,
		std::uint64_t generation) override
	{
		return hardware_->LoadContainedDevelopmentRBF(path, generation);
	}
	Error SetController(std::uint8_t port, std::uint16_t buttons,
		std::uint16_t keypad) override
	{
		return hardware_->SetController(port, buttons, keypad);
	}
	Error SetAnalogController(std::uint8_t port, std::uint16_t buttons, const ControllerAxes& axes) override
	{
		return hardware_->SetAnalogController(port, buttons, axes);
	}
	Error SetComputerKeyboard(std::uint64_t matrix) override
	{
		return hardware_->SetComputerKeyboard(matrix);
	}
	Error LoadComputerMedia(const std::string& path) override
	{
		return hardware_->LoadComputerMedia(path);
	}
	Error LoadComputerMediaLive(const std::string& path) override
	{
		return hardware_->LoadComputerMediaLive(path);
	}
	Error ClearComputerMedia() override
	{
		return hardware_->ClearComputerMedia();
	}
	Error LoadComputerMediaStream(const std::string& path, std::uint32_t size, const MediaDataQuery& cartridge) override
	{
		return hardware_->LoadComputerMediaStream(path, size, cartridge);
	}
	Error SetNdsTouch(unsigned x, unsigned y, bool down) override
	{
		return hardware_->SetNdsTouch(x, y, down);
	}
	Error SendMouseRelative(std::int16_t dx, std::int16_t dy, std::uint8_t buttons) override
	{
		return hardware_->SendMouseRelative(dx, dy, buttons);
	}
	Error SetKeyboardHid(const KeyboardHidRows& rows) override
	{
		return hardware_->SetKeyboardHid(rows);
	}
	bool KeyboardPending() override { return hardware_->KeyboardPending(); }
	Error ServiceKeyboard() override { return hardware_->ServiceKeyboard(); }
	Error ServiceConsole(std::vector<ConsoleLine>* lines) override
	{
		return hardware_->ServiceConsole(lines);
	}
	Error InsertComputerMedia(std::uint8_t unit, const std::string& path,
		std::uint32_t size) override
	{
		return hardware_->InsertComputerMedia(unit, path, size);
	}
    Error InsertLibraryComputerMedia(std::uint8_t unit, const std::string& path,
        std::uint32_t size, const std::string& root, const MediaDataBinding& binding) override {
        return hardware_->InsertLibraryComputerMedia(unit,path,size,root,binding);
    }
	Error CoreOptions(std::vector<CoreOption>* options) override
	{
		return hardware_->CoreOptions(options);
	}
	Error SetCoreOption(unsigned id, unsigned value) override
	{
		return hardware_->SetCoreOption(id, value);
	}
	Error EjectComputerMedia(std::uint8_t unit) override
	{
		return hardware_->EjectComputerMedia(unit);
	}
	Error CaptureZx81Tape(const std::string& path) override
	{
		return hardware_->CaptureZx81Tape(path);
	}
	Error AcknowledgeZx81Tape() override
	{
		return hardware_->AcknowledgeZx81Tape();
	}
	Error GetHdmiPrShellStatus(HdmiPrShellStatus* output) override
	{
		std::lock_guard<std::mutex> lock(shell_mutex_);
		if (output) PopulateShellStatusLocked(output);
		return {};
	}
	HardwareResult StartHdmiPrShell(const std::string& bundle_dir,
		const std::string& expected_package_id,
		std::uint64_t timeout_ms, HdmiPrShellStatus* output) override
	{
		std::lock_guard<std::mutex> lock(shell_mutex_);
		if (!de25_fpga_ || !de25_shell_session_) {
			if (output) *output = {};
			return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell requires DE25", "platform"}, false, ""};
		}
		if (!de25_fpga_->SupportsPersistentHdmiPrShell()) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::unsupported_target, "matched kernel receipt lacks persistent HDMI+PR shell support", "admission"}, false, ""};
		}
		const auto current = de25_shell_session_->Status();
		if (current.poisoned) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::io_failed, "persistent HDMI+PR session is poisoned", "recovery"}, false, ""};
		}
		if (current.active) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::busy, "persistent HDMI+PR shell is already active", "admission"}, false, ""};
		}
		static const std::vector<std::string> kTrustedShellRoots = {
			"/usr/share/mister-runtime/hdmi-pr-shells",
			"/run/fogcast/fesdata3/hdmi-pr-shells",
			"/tmp/fogcast-development/hdmi-pr-shells",
		};
		std::string resolved_dir = bundle_dir;
		Error error;
		if (resolved_dir.empty()) {
			error = native::ResolveDe25HdmiPrShellBundlePath(
				kTrustedShellRoots, expected_package_id, &resolved_dir);
			if (!error.ok()) {
				PopulateShellStatusLocked(output);
				return {error, false, ""};
			}
		}
		std::unique_ptr<native::De25HdmiPrShellBundle> bundle;
		error = native::OpenDe25HdmiPrShellBundle(
			kTrustedShellRoots, resolved_dir, expected_package_id, &bundle);
		if (!error.ok()) {
			PopulateShellStatusLocked(output);
			return {error, false, ""};
		}
		const HardwareResult quiesced = hardware_->QuiesceIdleForPersistentShell();
		if (!quiesced.error.ok()) {
			PopulateShellStatusLocked(output);
			return quiesced;
		}
		const std::uint64_t budget = timeout_ms ? timeout_ms : timeouts_.program_ms;
		error = de25_shell_session_->Start(*bundle, clock_.NowMs() + budget);
		if (!error.ok()) {
			PopulateShellStatusLocked(output);
			const bool poisoned = de25_shell_session_->Status().poisoned;
			return {error, quiesced.mutation_attempted || poisoned, ""};
		}
		de25_shell_bundle_ = std::move(bundle);
		shell_active_persona_ = "idle";
		const auto* idle = de25_shell_bundle_->FindPersona("idle");
		shell_active_core_id_ = idle ? idle->core_id : std::string("fes.menu");
		shell_observed_caps_ = 0;
		shell_has_active_descriptor_ = false;
		shell_active_descriptor_ = {};
		PopulateShellStatusLocked(output);
		return {{}, true, shell_active_core_id_};
	}
	HardwareResult SwitchHdmiPrShellPersona(const std::string& persona_or_core_id,
		bool requires_hps_window, std::uint64_t timeout_ms, HdmiPrShellStatus* output,
		std::uint64_t generation = 0, const std::string& firmware_path = "",
		const std::string& game_id = "", const AtaDiskImage* ata_disk = nullptr) override
	{
		std::lock_guard<std::mutex> lock(shell_mutex_);
		if (!de25_fpga_ || !de25_shell_session_) {
			if (output) *output = {};
			return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell requires DE25", "platform"}, false, ""};
		}
		const auto st_before = de25_shell_session_->Status();
		if (!de25_shell_bundle_ || !st_before.active || st_before.poisoned) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::invalid_request, "persistent HDMI+PR shell is not active", "admission"}, false, ""};
		}
		const auto* candidate = de25_shell_bundle_->FindPersona(persona_or_core_id);
		if (!candidate) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::invalid_request, "unknown PR persona: " + persona_or_core_id, "admission"}, false, ""};
		}
		const bool needs_window = requires_hps_window || !candidate->capture.empty() || ata_disk;
		if (candidate->id == "idle" && needs_window) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::invalid_request, "idle persona cannot claim an HPS DDR window", "admission"}, false, ""};
		}
		if (candidate->id == "idle" && !firmware_path.empty()) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::invalid_request, "idle persona cannot accept firmware_path", "admission"}, false, ""};
		}
		if (needs_window && !de25_window_) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::unsupported_interface, "HPS DDR window is unavailable", "admission"}, false, ""};
		}
		const Error fw_precheck = PrevalidateDe25PrPersonaFirmware(
			*candidate, firmware_path, clock_, clock_.NowMs() + timeouts_.core_io_ms);
		if (!fw_precheck.ok()) {
			PopulateShellStatusLocked(output);
			return {fw_precheck, false, ""};
		}
		std::unique_ptr<native::PreparedAtaDisk> prepared_disk;
		if (ata_disk) {
			const Error disk_precheck = hardware_->PreparePersistentShellAtaDisk(
				candidate->core_id, game_id, *ata_disk, &prepared_disk);
			if (!disk_precheck.ok()) {
				PopulateShellStatusLocked(output);
				return {disk_precheck, false, ""};
			}
		}
		const bool had_driver = shell_has_active_descriptor_;
		const Error detached = hardware_->DetachPersistentShellDriver(clock_.NowMs() + timeouts_.core_io_ms, true);
		shell_has_active_descriptor_ = false;
		shell_active_descriptor_ = {};
		if (!detached.ok()) {
			if (had_driver) {
				CleanupDetachedShellToIdleLocked(output);
			} else {
				PopulateShellStatusLocked(output);
			}
			return {detached, true, ""};
		}
		const std::uint64_t budget = timeout_ms ? timeout_ms : timeouts_.program_ms;
		std::uint16_t caps = 0;
		CoreDescriptor active_desc;
		bool attached_held = false;
		std::function<Error(native::FesGpCoreDriver&, const CoreDescriptor&, std::uint64_t)> prepare_media;
		if (prepared_disk) {
			prepare_media = [&](native::FesGpCoreDriver& driver, const CoreDescriptor& desc, std::uint64_t) {
				Error prepared = hardware_->AttachPersistentShellDriver(
					&driver, desc, generation, de25_shell_bundle_->package_id);
				if (prepared.ok()) {
					attached_held = true;
					prepared = hardware_->LoadPersistentShellAtaDisk(driver, *prepared_disk);
				}
				return prepared;
			};
		}
		const Error error = de25_shell_session_->SwitchPersona(
			persona_or_core_id, requires_hps_window, clock_.NowMs() + budget,
			&caps, &active_desc, nullptr, firmware_path, prepare_media,
			[&] { return hardware_->RetirePersistentShellAtaDisk(clock_.NowMs() + timeouts_.core_io_ms); });
		const auto st = de25_shell_session_->Status();
		if (!error.ok()) {
			if (!st.poisoned && had_driver) {
				CleanupDetachedShellToIdleLocked(output);
				return {error, true, ""};
			}
			PopulateShellStatusLocked(output);
			return {error, st.poisoned, ""};
		}
		if (st.core_running && de25_pr_bridge_driver_ && !attached_held) {
			const Error attached = hardware_->AttachPersistentShellDriver(
				de25_pr_bridge_driver_.get(), active_desc, generation,
				de25_shell_bundle_->package_id);
			if (!attached.ok()) {
				CleanupDetachedShellToIdleLocked(output);
				return {attached, true, ""};
			}
		}
		if (st.core_running && de25_pr_bridge_driver_) {
			shell_active_descriptor_ = active_desc;
			shell_has_active_descriptor_ = true;
		}
		if (const auto* target = de25_shell_bundle_->FindPersona(persona_or_core_id)) {
			shell_active_persona_ = target->id;
			shell_active_core_id_ = target->core_id;
			shell_observed_caps_ = target->id == "idle" ? 0 : caps;
		}
		PopulateShellStatusLocked(output);
		return {{}, true, shell_active_core_id_};
	}
	HardwareResult StopHdmiPrShellToIdle(std::uint64_t timeout_ms, HdmiPrShellStatus* output) override
	{
		std::lock_guard<std::mutex> lock(shell_mutex_);
		if (!de25_fpga_ || !de25_shell_session_) {
			if (output) *output = {};
			return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell requires DE25", "platform"}, false, ""};
		}
		if (!de25_shell_bundle_) {
			PopulateShellStatusLocked(output);
			return {{ErrorCode::invalid_request, "persistent HDMI+PR shell is not active", "admission"}, false, ""};
		}
		const bool had_driver = shell_has_active_descriptor_;
		const Error detached = hardware_->DetachPersistentShellDriver(clock_.NowMs() + timeouts_.core_io_ms, true);
		shell_has_active_descriptor_ = false;
		shell_active_descriptor_ = {};
		const std::uint64_t budget = timeout_ms ? timeout_ms : timeouts_.program_ms;
		const Error error = de25_shell_session_->StopToIdle(clock_.NowMs() + budget,
			[&] { return hardware_->RetirePersistentShellAtaDisk(clock_.NowMs() + timeouts_.core_io_ms); });
		const auto st = de25_shell_session_->Status();
		if (!error.ok()) {
			PopulateShellStatusLocked(output);
			if (had_driver && output) output->poisoned = true;
			return {error, st.poisoned || had_driver, ""};
		}
		if (const auto* idle = de25_shell_bundle_->FindPersona("idle")) {
			shell_active_persona_ = idle->id;
			shell_active_core_id_ = idle->core_id;
		} else {
			shell_active_persona_ = "idle";
			shell_active_core_id_ = "fes.menu";
		}
		shell_observed_caps_ = 0;
		PopulateShellStatusLocked(output);
		if (!detached.ok()) {
			return {detached, true, ""};
		}
		return {{}, true, shell_active_core_id_};
	}
	HardwareResult ShutdownHdmiPrShell(std::uint64_t timeout_ms, HdmiPrShellStatus* output) override
	{
		std::lock_guard<std::mutex> lock(shell_mutex_);
		if (!de25_fpga_ || !de25_shell_session_) {
			if (output) *output = {};
			return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell requires DE25", "platform"}, false, ""};
		}
		(void)hardware_->DetachPersistentShellDriver(clock_.NowMs() + timeouts_.core_io_ms, true);
		shell_has_active_descriptor_ = false;
		shell_active_descriptor_ = {};
		const std::uint64_t budget = timeout_ms ? timeout_ms : timeouts_.program_ms;
		const Error error = de25_shell_session_->Shutdown(clock_.NowMs() + budget,
			[&] { return hardware_->RetirePersistentShellAtaDisk(clock_.NowMs() + timeouts_.core_io_ms); });
		const auto st = de25_shell_session_->Status();
		if (error.ok()) {
			de25_shell_bundle_.reset();
			shell_active_persona_.clear();
			shell_active_core_id_.clear();
			shell_observed_caps_ = 0;
		}
		PopulateShellStatusLocked(output);
		return {error, st.poisoned || st.active == false, ""};
	}

private:
	bool CleanupDetachedShellToIdleLocked(HdmiPrShellStatus* output)
	{
		const Error stopped = de25_shell_session_->StopToIdle(clock_.NowMs() + timeouts_.program_ms,
			[&] { return hardware_->RetirePersistentShellAtaDisk(clock_.NowMs() + timeouts_.core_io_ms); });
		const auto st = de25_shell_session_->Status();
		if (stopped.ok() && !st.poisoned) {
			if (const auto* idle = de25_shell_bundle_->FindPersona("idle")) {
				shell_active_persona_ = idle->id;
				shell_active_core_id_ = idle->core_id;
			} else {
				shell_active_persona_ = "idle";
				shell_active_core_id_ = "fes.menu";
			}
			shell_observed_caps_ = 0;
			PopulateShellStatusLocked(output);
			return true;
		}
		PopulateShellStatusLocked(output);
		if (output) output->poisoned = true;
		return false;
	}
	void PopulateShellStatusLocked(HdmiPrShellStatus* output) const
	{
		if (!output) return;
		*output = {};
		if (!de25_fpga_ || !de25_shell_session_) return;
		output->supported = de25_fpga_->SupportsPersistentHdmiPrShell();
		const auto st = de25_shell_session_->Status();
		output->active = st.active;
		output->poisoned = st.poisoned;
		output->scanout_active = st.scanout_active;
		output->window_open = st.window_open;
		output->core_running = st.core_running;
		output->active_persona_id = st.active_persona_id;
		output->observed_caps = shell_observed_caps_;
		output->hot_swap_count = st.hot_swap_count;
		output->control_build_id = st.control_build_id;
		output->active_persona = shell_active_persona_;
		output->active_core_id = shell_active_core_id_;
		output->has_active_descriptor = shell_has_active_descriptor_;
		if (shell_has_active_descriptor_) {
			output->active_descriptor = shell_active_descriptor_;
		}
		if (de25_shell_bundle_) {
			output->build_id = de25_shell_bundle_->build_id;
			output->package_id = de25_shell_bundle_->package_id;
			output->signature_key_id = de25_shell_bundle_->signature_key_id;
			for (const auto& persona : de25_shell_bundle_->personas) {
				output->personas.push_back(persona.id);
			}
		}
	}
    native::PosixArtifactOpener opener_;
    native::LinuxMmio mmio_;
    SteadyClock clock_;
    std::unique_ptr<native::FpgaManager> fpga_;
    native::LinuxDe25FpgaManager* de25_fpga_ = nullptr;
    std::unique_ptr<native::LinuxI2c> i2c_;
    std::unique_ptr<native::FesGp> fes_gp_;
    std::unique_ptr<native::LinuxSpi> spi_;
    std::unique_ptr<native::MisterCartridgeDriver> megadrive_;
    std::unique_ptr<native::MisterCartridgeDriver> sms_;
    std::unique_ptr<native::MisterCartridgeDriver> gameboy_;
    std::unique_ptr<native::MisterCartridgeDriver> snes_;
    std::unique_ptr<native::MisterCartridgeDriver> nes_;
    std::unique_ptr<native::MisterCartridgeDriver> pce_;
    std::unique_ptr<native::MisterCartridgeDriver> megacd_;
    std::unique_ptr<native::MisterCartridgeDriver> gba_;
    std::unique_ptr<native::FesGpCoreDriver> fes_gp_driver_;
    std::unique_ptr<native::MenuDisplayDriver> menu_display_;
    std::unique_ptr<native::MenuWindow> menu_window_;
    std::unique_ptr<native::De25WindowKernel> de25_window_kernel_;
    std::unique_ptr<native::De25WindowOperations> de25_window_owner_;
    std::unique_ptr<native::De25HpsWindow> de25_window_;
    std::unique_ptr<native::DiskWindow> disk_window_;
    std::unique_ptr<native::SplashVideoBringup> idle_video_;
    std::unique_ptr<native::FixedVideoBringup> game_video_;
    std::unique_ptr<native::De25ComputerMmio> de25_registers_;
    std::unique_ptr<native::De25Computer> de25_;
    std::unique_ptr<native::De25ComputerCoreDriver> de25_driver_;
    // The MiSTer shell's display endpoint outlives the menu that drives it.
    std::unique_ptr<native::De25MisterShellMmio> mister_shell_registers_;
    std::unique_ptr<native::De25MisterShellSpi> mister_shell_;
    std::unique_ptr<native::De25MisterShellDisplay> mister_shell_display_channel_;
    std::unique_ptr<native::MenuDisplayDriver> mister_shell_display_;
    std::unique_ptr<native::LinuxDe25Menu> de25_menu_;
    std::unique_ptr<native::De25MenuCoreDriver> de25_menu_driver_;
    native::LinuxMmio dreamcast_mmio_;
    std::unique_ptr<native::De25DreamcastCoreDriver> dreamcast_driver_;
    native::LinuxMmio nds_mmio_;
    std::unique_ptr<native::De25NdsMmio> de25_nds_mmio_;
    std::unique_ptr<native::De25NdsLoader> nds_loader_;
    native::LinuxMmio model3_mmio_;
    std::unique_ptr<native::De25Model3Mmio> de25_model3_mmio_;
    std::unique_ptr<native::De25Model3Loader> model3_loader_;
    std::unique_ptr<native::De25MisterShellCoreDriver> mister_shell_driver_;
    std::unique_ptr<native::De25VideoBringup> de25_video_;
    native::LinuxInput input_device_;
    native::NativeTimeouts timeouts_;
    native::NativeInputSession input_session_;
    std::unique_ptr<native::NativeHardware> hardware_;
    mutable std::mutex shell_mutex_;
    std::unique_ptr<native::De25PrBridgeMmio> de25_pr_bridge_mmio_;
    std::unique_ptr<native::FesGp> de25_pr_bridge_gp_;
    std::unique_ptr<native::FesGpCoreDriver> de25_pr_bridge_driver_;
    std::unique_ptr<native::LinuxDe25MenuShellScanout> de25_shell_scanout_;
    std::unique_ptr<native::De25HdmiPrShellBundle> de25_shell_bundle_;
    std::unique_ptr<native::De25HdmiPrShellSession> de25_shell_session_;
    std::string shell_active_persona_;
    std::string shell_active_core_id_;
    std::uint16_t shell_observed_caps_ = 0;
    bool shell_has_active_descriptor_ = false;
    CoreDescriptor shell_active_descriptor_;
};

Error MakeDe25Hardware(LogSink& log, std::unique_ptr<Hardware>* hardware)
{
    std::unique_ptr<ProductionHardware> result(new ProductionHardware(log, native::NativePlatform::de25_nano));
    Error error = result->PrepareDe25();
    if (!error.ok()) return error;
    *hardware = std::move(result);
    return {};
}

Error ConstructProductionHardware(LogSink& log, std::unique_ptr<Hardware>* hardware,
	const std::string& architecture, const std::string& model,
	const std::string& compatible, const std::function<Error()>& load_window_driver,
	const std::function<Error(std::unique_ptr<Hardware>*)>& construct_de25)
{
	if (hardware == nullptr)
		return {ErrorCode::invalid_request, "missing production hardware output"};
	native::NativePlatform selected = native::NativePlatform::de10_nano;
	const Error platform = RequireProductionBoard(architecture, model, compatible, &selected);
	if (!platform.ok()) return platform;
	if (selected == native::NativePlatform::de25_nano) {
		if (!construct_de25)
			return {ErrorCode::unsupported_target, "DE25 preparation is unavailable", "platform"};
		return construct_de25(hardware);
	}
	// Identity precedes module loading and construction of every physical adapter.
	// A driver load failure is reported but retains the existing DE10 idle path.
	const Error window = load_window_driver();
	if (!window.ok())
		log.Write({"window_driver", "", "", "failure", window});
	hardware->reset(new ProductionHardware(log));
	return {};
}

} // namespace

bool RequiresProductionShutdown(const Hardware& hardware)
{
    const auto* production = dynamic_cast<const ProductionHardware*>(&hardware);
    return production != nullptr && production->RequiresShutdown();
}

Error ShutdownProductionHardware(Hardware& hardware)
{
    auto* production = dynamic_cast<ProductionHardware*>(&hardware);
    return production != nullptr && production->RequiresShutdown() ? production->Shutdown() : Error{};
}

Error CreateProductionHardware(LogSink& log,
	std::unique_ptr<Hardware>* hardware)
{
	return ConstructProductionHardware(log, hardware, ProductionArchitecture(),
		DeviceTreeIdentity("/proc/device-tree/model"),
		DeviceTreeIdentity("/proc/device-tree/compatible"), [] {
			return native::LoadWindowDriver(native::WindowDriverDirectory());
		}, [&log](std::unique_ptr<Hardware>* output) { return MakeDe25Hardware(log, output); });
}

std::unique_ptr<Hardware> CreateUnavailableHardware(const Error& reason)
{
	return std::make_unique<UnavailableHardware>(reason);
}

#if defined(MISTER_RUNTIME_TESTING)
Error CreateProductionHardware(LogSink& log, std::unique_ptr<Hardware>* hardware,
	const std::string& architecture, const std::string& model,
	const std::string& compatible, const std::function<Error()>& load_window_driver,
	const std::function<Error(std::unique_ptr<Hardware>*)>& construct_de25)
{
	return ConstructProductionHardware(log, hardware, architecture, model, compatible,
		load_window_driver, construct_de25);
}
#endif

} // namespace mister
