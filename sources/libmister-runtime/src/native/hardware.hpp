// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/core_driver.hpp"
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/idle_recipe.hpp"
#include "native/ata_disk.hpp"
#include "native/atapi_cd_service.hpp"
#include "native/mpu401_service.hpp"
#include "native/media_data.hpp"

#include <atomic>
#include <cstdint>
#include <cstdlib>
#include <ctime>
#include <functional>
#include <mutex>
#include <memory>
#include <string>

namespace mister {
namespace native {

class Artifact;
class CoreDataFile;
class ArtifactOpener;
class CoreVideoBringup;
class InputSession;
struct InputDeviceIdentity;
class VideoBringup;
class MenuDisplay;
class MenuMemory;
class DiskWindow;
class De25HpsWindow;
class De25NdsLoader;
class De25Model3Loader;
struct Model3Persistence;
class De25PagedAtaServer;
class FesGpCoreDriver;
class Pc386NetService;
class Pc386SerialService;

class Clock {
public:
	virtual ~Clock() {}
	virtual std::uint64_t NowMs() const = 0;
	// Second time source for bounds that must hold even if NowMs() stalls.
	// Production keeps the kernel clock. A logical-clock test may override it
	// so host scheduling cannot expire a bound, but it must keep advancing.
	virtual std::uint64_t MonotonicNs() const
	{
		struct timespec stamp = {};
		if (clock_gettime(CLOCK_MONOTONIC, &stamp) != 0) std::abort();
		return static_cast<std::uint64_t>(stamp.tv_sec) * 1000000000u +
			static_cast<std::uint64_t>(stamp.tv_nsec);
	}
	// The kit's local calendar time, for a core's wall clock.
	virtual bool LocalTime(std::tm*) const { return false; }
	// A single sample for battery clocks that also need elapsed wall time.
	virtual bool WallTime(std::time_t*, std::tm*) const { return false; }
};

struct NativeTimeouts {
	std::uint32_t program_ms = 30000;
	std::uint32_t core_io_ms = 10000;
	std::uint32_t video_ms = 10000;
	// Stream-media snapshots and delivery have a separate finite deadline.
	std::uint32_t media_io_ms = 120000;
};

struct NativeResult {
	Error error;
	bool mutation_attempted = false;
};

class FpgaManager {
public:
	virtual ~FpgaManager() {}
	// Cyclone V profiles leave the SDR FPGA ports in reset. The DE25
	// profile uses its permanent kernel owner and never this port recipe.
	virtual NativeResult Program(const Artifact&,
		ProgrammingProfile,
		std::uint64_t absolute_deadline_ms) = 0;
	// A DE25 computer whose memory is a window in HPS DDR: as Program, but
	// the configuration also declares the bitstream's window block, which
	// the kernel owner needs before it allocates a window.
	virtual NativeResult ProgramWindowMachine(const Artifact&, ProgrammingProfile, std::uint64_t)
	{
		return {{ErrorCode::unsupported_programming_profile, "window machines are unavailable", "admission"}, false};
	}
	virtual bool SupportsStaticComposition() const { return false; }
	// A cold two-image launch, never an in-place persona replacement.
	virtual NativeResult ProgramStatic(const Artifact&, const Artifact&,
		const CoreStaticComposition&, std::uint64_t)
	{
		return {{ErrorCode::unsupported_programming_profile, "static startup unavailable", "admission"}, false};
	}
	virtual bool SupportsPersistentHdmiPrShell() const { return false; }
	virtual NativeResult ProgramTwoTierSlot(const Artifact&, const Artifact&,
		const De25StaticSelection&, const std::function<Error()>&, std::uint64_t)
	{
		return {{ErrorCode::unsupported_programming_profile, "persistent HDMI+PR shell unavailable", "admission"}, false};
	}
	virtual NativeResult FreezeTwoTierSlot(std::uint64_t)
	{
		return {{ErrorCode::unsupported_programming_profile, "persistent HDMI+PR shell unavailable", "admission"}, false};
	}
	virtual De25TwoTierStatus TwoTierStatus() const { return {}; }
	// fes.memory.hps-ddr: releases the SDR FPGA ports only when the loaded
	// core's fpga2sdram mirrors equal the shared layout. A mismatch is
	// core_mismatch; any failure leaves the ports in reset.
	virtual Error ReleaseHpsDdrPorts(std::uint64_t absolute_deadline_ms) = 0;
	// Whether the SDR controller latched the fes.memory.hps-ddr layout at
	// boot. U-Boot's bridge enable applies the port layout of the core it
	// loaded; it never changes afterwards. Without it every DDR command is
	// refused, so the interface is neither advertised nor admitted.
	virtual bool BootHpsDdrLayout() = 0;
	// Explicit process handoff, after the caller proves memory retirement.
	// Destruction and process death never imply this boundary.
	virtual NativeResult ReleaseConfiguration(std::uint64_t)
	{
		return {{ErrorCode::unsupported_interface, "configuration release is unavailable"}, false};
	}
};

class NativeHardware final : public Hardware {
public:
	NativeHardware(ArtifactOpener&, FpgaManager&, VideoBringup&,
		CoreVideoBringup&, InputSession&, const InputDeviceIdentity&, Clock&,
		LogSink&, std::string idle_rbf, NativeTimeouts, CoreDriver* fes_gp_driver,
		std::vector<std::string> package_roots = {},
		IdleRecipe idle_recipe = SplashIdle(),
 MenuDisplay* menu_display = nullptr,MenuMemory* menu_window = nullptr,
		DiskWindow* disk_window = nullptr,
		NativePlatform platform = NativePlatform::de10_nano,
		CoreDriver* de25_driver = nullptr, CoreDriver* de25_menu_driver = nullptr,
		CoreDriver* megadrive_driver = nullptr, CoreDriver* sms_driver = nullptr, CoreDriver* gameboy_driver = nullptr, CoreDriver* snes_driver = nullptr, CoreDriver* nes_driver = nullptr, CoreDriver* pce_driver = nullptr, CoreDriver* megacd_driver = nullptr, CoreDriver* gba_driver = nullptr, CoreDriver* dreamcast_driver = nullptr, CoreDriver* mister_shell_driver = nullptr);
	~NativeHardware();
	// The DE25's fes.memory.hps-ddr: a window the kernel owner grants per
	// session (fes.fabric.de25-hps-window). Without one, or where its owner
	// offers none, the interface stays refused as on a DE10 without the boot
	// layout. disk_window must run over the same window.
	void SetHpsWindow(De25HpsWindow*);
	void SetNdsLoader(De25NdsLoader* loader) { nds_loader_ = loader; }
	void SetModel3Loader(De25Model3Loader* loader) { model3_loader_ = loader; }
	void SetPrShellDriver(CoreDriver* driver) { pr_shell_driver_ = driver; }
	Error AttachPersistentShellDriver(CoreDriver* driver,
		const CoreDescriptor& descriptor, std::uint64_t generation,
		const std::string& package_id = {});
	Error DetachPersistentShellDriver(std::uint64_t deadline_ms, bool retain_ata = false);
	Error RetirePersistentShellAtaDisk(std::uint64_t deadline_ms);
	Error PreparePersistentShellAtaDisk(const std::string& core_id, const std::string& game_id,
		const AtaDiskImage&, std::unique_ptr<PreparedAtaDisk>*);
	Error LoadPersistentShellAtaDisk(FesGpCoreDriver&, PreparedAtaDisk&);
	Error Shutdown();
	HardwareResult QuiesceIdleForPersistentShell();
	void SetFaultSink(HardwareFaultSink*) override;
	HardwareResult LoadIdle() override;
 HardwareResult ConfigureMenuPackage(const std::string&,const std::string&) override;
 Error CheckIdleDisplayHealth() override;
 bool IdleDisplayHealthDue() const override;
 MenuDisplayStatus menu_display() const override {
  MenuDisplayStatus status=menu_status_;status.launcher_focus=session_display_focused_;return status;
 }
 Error SetSessionDisplay(bool visible,bool launcher_focus) override;
 Error ShareMenuWindow(int*) override;
 Error CaptureMenuFrame(CapturedFrame*) override;
 Error DuplicateNativeCaptureWindow(int*) override;
 Error DuplicateCoherentArenaFd(int*) override;
 using CoherentArenaAllocHook = std::function<Error(std::uint64_t bytes, std::uint64_t generation, int* out_fd)>;
 using CoherentArenaRevokeHook = std::function<Error(int grant_fd)>;
 void SetCoherentArenaHooksForTest(CoherentArenaAllocHook alloc, CoherentArenaRevokeHook revoke)
 {
  coherent_alloc_hook_ = std::move(alloc);
  coherent_revoke_hook_ = std::move(revoke);
 }
 Error MenuBackSlot(std::uint8_t*) const override;
 Error PresentMenuSlot(std::uint8_t,const MenuDraw&,MenuDisplayInfo*) override;
 Error PresentMenuSlotPaced(std::uint8_t,std::uint32_t,MenuDisplayInfo*) override;
 Error PollMenuScanout(MenuDisplayInfo*) override;
 Error SetCpuHdmiPresenterSuppressed(bool) override;
 Error SetCpuHdmiScanoutCrop(bool) override;
 Error CpuHdmiPictureShape(std::uint16_t*,std::uint16_t*,std::uint8_t*) override;
 std::string PausedButton() const override;
 PadActions GamepadActions() const override;
 Error PlayMenuAudio(const std::int16_t* pcm48k_stereo,std::size_t frames) override;
	Error FlushSave() override;
	Error FlushFaultSave() override;
	bool HasPersistentCartridge() const override { return bool(cartridge_backup_); }
	Error RestoreInput(std::uint64_t generation) override;
	Error AdmitCorePackage(const std::string&, const std::string&,
		std::unique_ptr<AdmittedCorePackage>*) override;
	Error AdmitCoreComposition(const std::string&, const std::string&,
		const CoreCompositionRequest&, std::unique_ptr<AdmittedCorePackage>*) override;
	Error AttachProgrammedBitstream(AdmittedCorePackage*, const std::string&,
		const std::string&) override;
	Error InspectCorePackage(const std::string&, const std::string&,
		CorePackageInspection*) override;
	Error PrepareCoreData(AdmittedCorePackage*, const std::string&, const std::string&, CoreData*) override;
	Error RefreshCoreData(AdmittedCorePackage*, CoreData*) override;
	Error PrepareAtaDisk(AdmittedCorePackage*, const std::string&, const AtaDiskImage&) override;
	Error PreparePc386Floppies(AdmittedCorePackage*, const std::vector<InitialComputerMedia>&) override;
	Error PreparePc386Cd(AdmittedCorePackage*, const std::string&, const Pc386CdImage&) override;
	Error PreparePc386Midi(AdmittedCorePackage*, const Pc386MidiConfig&) override;
	Error PreparePc386Net(AdmittedCorePackage*, const Pc386NetConfig&) override;
	Error PreparePc386Serial(AdmittedCorePackage*, const Pc386SerialConfig&) override;
	Error PrepareInitialComputerMedia(AdmittedCorePackage*, const InitialComputerMedia&) override;
	Error RefreshInitialComputerMedia(AdmittedCorePackage*) override;
	Error InspectCoreData(const std::string&, const std::string&, const std::string&,
		const std::string&, CoreData*) override;
	Error UpdateCoreSettings(const std::string&, const std::string&, const std::string&,
		const std::string&, const std::string&, const CoreSettingsUpdate&, CoreData*) override;
	Error InspectMediaData(const MediaDataQuery&, MediaDataInspection*) override;
	Error DiscardMediaData(const MediaDataQuery&, const std::string&, MediaDataInspection*) override;
	Error ExportMediaData(const MediaDataQuery&, const std::string&, const std::string&,
		MediaDataInspection*) override;
	Error AttachROMBitstream(AdmittedCorePackage*, const std::string&, const CoreROMLink&) override;
	Error AttachFirmwareSource(AdmittedCorePackage*, const std::string&, const CoreROMLink&) override;
	Error AttachROMsBitstream(AdmittedCorePackage*, const std::string&, const CoreROMLinks&) override;
	Error QueueDreamcastFrame(std::future<DreamcastFrame>*) override;
	Error PrepareDreamcast(AdmittedCorePackage*, const DreamcastLaunchFiles&) override;
	Error PrepareNds(AdmittedCorePackage*, const NdsLaunchFiles&) override;
	Error PrepareModel3(AdmittedCorePackage*, const Model3LaunchFiles&) override;
	Error RecheckProgrammedBitstream(AdmittedCorePackage*) override;
	Capabilities capabilities() const override;
	HardwareResult LoadCore(std::unique_ptr<AdmittedCorePackage>,
		std::uint64_t generation) override;
	HardwareResult LoadContainedDevelopmentRBF(const std::string&,
		std::uint64_t generation) override;
	Error SetComputerKeyboard(std::uint64_t matrix) override;
	Error SetController(std::uint8_t port, std::uint16_t buttons,
		std::uint16_t keypad) override;
	Error SetAnalogController(std::uint8_t port, std::uint16_t buttons, const ControllerAxes& axes) override;
	Error LoadComputerMedia(const std::string& path) override;
	Error LoadComputerMediaLive(const std::string& path) override;
	Error ClearComputerMedia() override;
	Error LoadComputerMediaStream(const std::string& path, std::uint32_t size, const MediaDataQuery& cartridge = {}) override;
	Error SetNdsTouch(unsigned x, unsigned y, bool down) override;
	Error SendMouseRelative(std::int16_t dx, std::int16_t dy, std::uint8_t buttons) override;
	Error SetKeyboardHid(const KeyboardHidRows& rows) override;
	bool KeyboardPending() override { return keyboard_pending_; }
	Error ServiceKeyboard() override;
	Error ServiceConsole(std::vector<ConsoleLine>* lines) override;
	Error InsertComputerMedia(std::uint8_t unit, const std::string& path,
		std::uint32_t size) override;
    Error InsertLibraryComputerMedia(std::uint8_t, const std::string&, std::uint32_t,
        const std::string&, const MediaDataBinding&) override;
	Error CoreOptions(std::vector<CoreOption>* options) override;
	Error SetCoreOption(unsigned id, unsigned value) override;
	Error EjectComputerMedia(std::uint8_t unit) override;
	Error CaptureZx81Tape(const std::string& path) override;
	Error AcknowledgeZx81Tape() override;

private:
	Error AdmitCorePackageInternal(const std::string&, const std::string&, bool,
		std::unique_ptr<AdmittedCorePackage>*);
	HardwareResult LoadCoreInternal(std::unique_ptr<AdmittedCorePackage>,std::uint64_t,bool);
 HardwareResult LoadSplashIdle();
 Error RevokeMenuWindow();
 const CoreDescriptor* ActiveSessionDescriptor() const;
 void SetSessionDisplayInputFocus(bool launcher_focus);
 bool MenuReactivationAllowed();
 bool ReadIdleDisplayLive(MenuDisplayLive*);
 void LogIdleDisplayLive(const MenuDisplayLive&);
 Error FailMenuPresent(const Error&);
 Error PresentMenuSlotInternal(std::uint8_t,const MenuDraw&,std::uint32_t,bool,MenuDisplayInfo*);
 Error ReleaseControllers();
 MenuDisplay* menu_display_;
 MenuMemory* menu_window_;
 DiskWindow* disk_window_;
 De25HpsWindow* hps_window_ = nullptr;
 De25NdsLoader* nds_loader_ = nullptr;
 De25Model3Loader* model3_loader_ = nullptr;
 std::string model3_save_dir_;
 std::unique_ptr<Model3Persistence> model3_pending_save_;
 std::string model3_pending_save_dir_;
 bool HpsDdrAvailable() const;
 Error OpenCoherentArena(std::uint64_t bytes, std::uint64_t generation);
 Error ReleaseCoherentArena(const char* operation, const std::string& system, const std::string& core);
 Error ReleaseHpsWindow(const char* operation, const std::string& system, const std::string& core,
  bool machine_quiesced = false, std::uint64_t deadline = 0);
 int coherent_arena_fd_ = -1;
 std::uint64_t coherent_arena_bytes_ = 0;
 bool coherent_arena_poisoned_ = false;
 CoherentArenaAllocHook coherent_alloc_hook_;
 CoherentArenaRevokeHook coherent_revoke_hook_;
 MenuDisplayStatus menu_status_;
 Error menu_revoke_error_;
 std::string menu_directory_,menu_package_id_;
 std::uint8_t menu_slot_=0;
 bool menu_unsafe_=false;
 bool menu_audio_=false;
 bool session_display_focused_=false;
 unsigned menu_underflow_streak_=0;
 unsigned menu_reactivations_=0;
 std::uint64_t menu_reactivation_window_start_=0;
 // First and latest time the menu display was seen good since it was loaded.
 bool menu_seen_good_=false;
 std::uint64_t menu_good_since_=0,menu_good_until_=0;
 void NoteMenuGood();
 // The last idle health check, and whether one has run since this image was
 // programmed. The check is paced from here, never from a present. A
 // successful menu program sets both, so the first read of a fresh display
 // is one interval later and never catches it settling.
 std::uint64_t menu_health_checked_at_=0;
 bool menu_health_checked_=false;
 // Whether a live sample has been recorded since this image was programmed.
 // Without it the first sample that cannot be read is indistinguishable from
 // the freshly reset baseline, and an unreadable display would never be
 // logged at all.
 bool menu_health_sampled_=false;
 // Whether the last check could not read the display at all. An unreadable
 // sample measures nothing, so it neither replaces the published sample nor
 // repeats its own line once a second; this is the streak that line is
 // logged once for.
 bool menu_health_read_failed_=false;
 bool menu_health_budget_logged_=false;
 // The previous tick's sequence-mismatch verdict, so the health line is
 // logged on a transition rather than on every present.
 bool menu_health_sequence_mismatch_=false;
 // A transmitter-only loss seen once and awaiting a second reading, the
 // reason the last reactivation was spent on, and a reason that reactivation
 // failed to clear. A healthy read clears all three.
 std::string menu_health_settling_;
 std::string menu_health_reactivated_for_;
 std::string menu_health_unrecoverable_;
 Error PrepareCoreDataInternal(AdmittedCorePackage*, const std::string&, const std::string&, CoreData*, bool);
	Error StopInput(std::uint64_t absolute_deadline_ms);
	HardwareResult QuiesceForReplacement(const char* operation,
		const std::string& system, const std::string& core);
	CoreDriver* ResolveDriver(ProgrammingProfile) const;
	void ForgetActiveCore();
	void ForwardInputFault(std::uint64_t generation, Error);
	ArtifactOpener& opener_;
	FpgaManager& fpga_;
	VideoBringup& idle_video_;
	CoreVideoBringup& game_video_;
	InputSession& input_;
	const InputDeviceIdentity& input_identity_;
	Clock& clock_;
	LogSink& log_;
	std::string idle_rbf_;
	IdleRecipe idle_recipe_;
	NativeTimeouts timeouts_;
	NativePlatform platform_;
	CoreDriver* de25_driver_;
	CoreDriver* de25_menu_driver_;
	CoreDriver* megadrive_driver_;
	CoreDriver* sms_driver_;
	CoreDriver* gameboy_driver_;
	CoreDriver* snes_driver_;
	CoreDriver* nes_driver_;
	CoreDriver* pce_driver_;
	CoreDriver* megacd_driver_;
	CoreDriver* gba_driver_;
	bool ActiveMisterShell() const;
	Error LoadMisterShellMedia(const std::string&, std::uint32_t, const MediaDataQuery&);
	Error LoadGba(const std::string&, std::uint32_t, const MediaDataQuery&);
	Error LoadMegaCd(const std::string&, std::uint32_t, const MediaDataQuery&);
	Error LoadMisterPsx(const std::string&, std::uint32_t, const MediaDataQuery&);
	CoreDriver* fes_gp_driver_;
	CoreDriver* pr_shell_driver_ = nullptr;
	ContainedCoreDriver contained_driver_;
	CoreDriverRegistry driver_registry_;
	std::vector<std::string> package_roots_;
	CoreDriver* active_driver_;
	CoreDriverContext active_context_;
	std::unique_ptr<AdmittedCorePackage> active_package_;
	std::unique_ptr<CoreDescriptor> pr_shell_descriptor_;
	std::mutex fault_sink_mutex_;
	bool keyboard_pending_ = false;
	HardwareFaultSink* fault_sink_;
	bool input_open_;
	std::shared_ptr<std::atomic<bool>> input_identity_verified_;
	std::shared_ptr<std::atomic<bool>> input_delivery_enabled_;
	InputRecipe active_input_recipe_;
	bool has_active_input_recipe_ = false;
	std::unique_ptr<CoreDataFile> core_data_file_;
	CoreData durable_data_;
	std::vector<std::uint16_t> core_snapshot_;
	bool core_data_flushed_ = false;
    Error FlushMediaSave();
    bool RawTracksInserted() const;
    void ForgetMediaData();
	void ReportAtaDisk(std::vector<MediaUnitCapability>*) const;
	void ReportDurableMedia(std::vector<MediaUnitCapability>* units) const;
    std::unique_ptr<MediaDataFile> media_data_file_;
    std::unique_ptr<MediaDataFile> cartridge_backup_;
    MediaDiskRecord cartridge_record_;
    bool cartridge_sync_pending_ = false;
	// A FES machine's save memory (fes.fabric.de25-save-memory) is kept as a
	// cartridge's: cartridge_backup_ binds it, read over the DDR window.
	Error RestoreSaveMemory(MediaDiskRecord* record);
	Error FlushBackup();
	Error ReadSaveMemory(std::vector<unsigned char>* bytes, std::uint64_t deadline);
	bool save_memory_ = false;
    MediaDiskRecord durable_media_;
    std::vector<unsigned char> media_snapshot_;
    std::uint32_t media_base_size_ = 0;
    bool media_data_flushed_ = false;
    bool media_image_uncertain_ = false;
	Error LoadAtaDisk(FesGpCoreDriver&, PreparedAtaDisk&);
	Error PrepareAtaDiskBinding(const std::string& core_id, const std::string& game_id,
		const AtaDiskImage&, std::uint64_t max_bytes, std::unique_ptr<PreparedAtaDisk>*);
	Error ClearPc386GuestMemory();
	Error FlushAtaDiskSave();
	Error StopPagedAtaServer();
	void ForgetAtaDisk();
	std::unique_ptr<De25PagedAtaServer> ata_paged_server_;
	std::unique_ptr<AtaDeltaFile> ata_delta_file_;
	AtaDiskDelta ata_delta_;
	MediaDataIdentity ata_identity_;
	std::uint64_t ata_size_ = 0;
	bool ata_ready_ = false;
	bool ata_flushed_ = false;
	// fes.media.pc-floppy's drives A: and B: (units 1 and 2). Each holds a
	// whole image in the window; a writable one is bound to its
	// fes.pc386-floppy.image record (namespace unit 1), saved before Eject
	// and at Stop.
	struct Pc386Floppy {
		bool loaded = false, write_protected = false, flushed = false;
		std::uint32_t size = 0;
		MediaDataIdentity identity;
		std::unique_ptr<MediaDataFile> file;
		MediaDiskRecord durable;
	};
	Pc386Floppy floppies_[2];
	FesGpCoreDriver* ActiveFesGpDriver() const;
	void ReportPc386Floppies(std::vector<MediaUnitCapability>* units) const;
	FesGpCoreDriver* Pc386FloppyDriver(std::uint8_t unit);
	Error ReadPc386FloppyImage(const std::string& path, std::uint32_t size, const std::string& base_media_id,
		const char* phase, std::vector<unsigned char>* image);
	Error InsertPc386Floppy(std::uint8_t unit, const std::string& path, std::uint32_t size,
		const std::string& root, const MediaDataBinding& binding);
	Error InsertPc386ReadOnlyFloppy(std::uint8_t unit, const std::string& path, std::uint32_t size);
	Error SavePc386Floppy(FesGpCoreDriver& driver, std::uint8_t unit, std::uint64_t deadline);
	Error EjectPc386Floppy(std::uint8_t unit);
	Error FlushPc386FloppySaves();
	void ForgetPc386Floppies();
	// fes.media.atapi-cd (unit 3): read-only ATAPI CD-ROM serviced through
	// an uncached RW grant over [0x02000000, 0x02500000).
	std::unique_ptr<AtapiCdService> cd_service_;
	std::unique_ptr<AtapiCdDisc> prepared_cd_disc_;
	std::string prepared_cd_base_media_id_;
	std::string cd_base_media_id_;
	FesGpCoreDriver* Pc386CdDriver();
	void ReportPc386Cd(std::vector<MediaUnitCapability>* units) const;
	Error StartPc386Cd(FesGpCoreDriver& driver, std::unique_ptr<AtapiCdDisc> disc,
		const std::string& base_media_id);
	Error InsertPc386Cd(const std::string& path, std::uint64_t size,
		const std::string& base_media_id = "");
	Error EjectPc386Cd();
	void StopAtapiCdService();
	void ForgetPc386Cd();
	// MPU-401 MIDI (UART mode, 330h-331h, IRQ 2/9) and 48 kHz stereo PCM return
	// serviced through an uncached RW grant over [0x02500000, 0x02580000).
	std::unique_ptr<Mpu401Service> mpu401_service_;
	Error StartPc386Mpu401(const Pc386MidiConfig& midi);
	void StopMpu401Service();
	// Optional DE25 pc386 paravirt Ethernet frame ring (fes.fabric.pc386-net,
	// [0x025A0000, 0x025C0000)). Forward-declared to keep hardware.hpp's
	// include closure unchanged.
	std::unique_ptr<Pc386NetService> net_service_;
	void StopNetService();
	// Optional DE25 pc386 COM1 serial bridge (fes.fabric.pc386-serial,
	// [0x02580000, 0x02590000)). Forward-declared to keep hardware.hpp's
	// include closure unchanged.
	std::unique_ptr<Pc386SerialService> serial_service_;
	void StopSerialService();
};

} // namespace native
} // namespace mister
