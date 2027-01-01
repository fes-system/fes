// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/hardware.hpp"
#include "native/de25_core_driver.hpp"
#include "native/de25_nds_loader.hpp"
#include "native/de25_model3_loader.hpp"
#include "native/de25_ata_paged.hpp"
#include "native/de25_hps_window.hpp"
#include "native/linux/coherent_arena_driver.hpp"

#include "native/artifacts.hpp"
#include "native/atapi_cd.hpp"
#include "native/mpu401_tsf.hpp"
#include "native/pc386_net.hpp"
#include "native/pc386_net_service.hpp"
#include "native/pc386_serial_service.hpp"
#include "native/sha256.hpp"
#include "native/core_driver.hpp"
#include "native/core_package.hpp"
#include "native/de25_core_contract.hpp"
#include "native/de25_mister_shell.hpp"
#include "native/mister_arcade.hpp"
#include "native/mister_n64.hpp"
#include "native/mister_neogeo.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/core_composition.hpp"
#include "native/ata_disk.hpp"
#include "native/core_data.hpp"
#include "native/media_data.hpp"
#include "native/mister_cartridge.hpp"
#include "native/diagnostic.hpp"
#include "native/fes_gp.hpp"
#include "native/pc386_machine.hpp"
#include "native/generated/fes_pc386_mpu401.hpp"
#include "native/generated/fes_de25_save_memory.hpp"
#include "native/machine_record.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_mister_shell.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_display_plane.hpp"
#include "native/input.hpp"
#include "native/menu_admission.hpp"
#include "native/menu_display.hpp"
#include "native/menu_underflow.hpp"
#include "native/linux/menu_window.hpp"
#include <ctime>
#include <thread>
#include <fcntl.h>
#include <unistd.h>
#include <chrono>
#include "native/video.hpp"
#include "native/adv7513.hpp"

#include <algorithm>
#include <cstring>
#if defined(__linux__)
#include <sys/ioctl.h>
#include <sys/mman.h>
#include "native/linux/de25_dma.h"
#endif
#include <array>
#include <atomic>
#include <cctype>
#include <cerrno>
#include <cstdlib>
#include <limits.h>
#include <limits>
#include <memory>
#include <string>
#include <sys/stat.h>
#include <vector>
#include <utility>

namespace mister {
namespace native {
namespace {

constexpr char kPc386SerialInterfaceID[] = "fes.fabric.pc386-serial";

bool DeclaresOptionalInterface(const CoreDescriptor& descriptor, const char* id, int64_t major)
{
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == id && interface.major == major) return true;
	return false;
}

// Whether the machine declares interface id at 1.0, required: what picks its
// media behaviour, never its core id.
bool DeclaresMachineInterface(const CoreDescriptor& descriptor, const char* id)
{
	for (const auto& interface : descriptor.interfaces)
		if (interface.id == id && interface.required && interface.major == 1 && interface.minor == 0) return true;
	return false;
}

// The System Card treats the word at 0x8010 as the length of the
// first entry. The zero-length entry marks the end of an empty directory.
constexpr std::uint8_t kPceEmptyDirectory[] = {
	'H', 'U', 'B', 'M', 0x00, 0x88, 0x10, 0x80,
	0x00, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
	0x00, 0x00,
};
constexpr unsigned kPceFirstEntryOffset =
	(kPceEmptyDirectory[6] | (kPceEmptyDirectory[7] << 8)) - 0x8000;
static_assert(sizeof(kPceEmptyDirectory) <= kPceBackupBytes &&
	kPceFirstEntryOffset == 0x10 && kPceFirstEntryOffset + 2 == sizeof(kPceEmptyDirectory) &&
	kPceEmptyDirectory[kPceFirstEntryOffset] == 0 &&
	kPceEmptyDirectory[kPceFirstEntryOffset + 1] == 0,
	"fresh PC Engine backup RAM must have an empty System Card directory");

std::uint64_t Deadline(Clock& clock, std::uint32_t duration)
{
	const std::uint64_t now = clock.NowMs();
	if (duration > std::numeric_limits<std::uint64_t>::max() - now)
		return std::numeric_limits<std::uint64_t>::max();
	return now + duration;
}

Error WithPhase(Error error, const char* phase)
{
	if (!error.ok() && error.phase.empty()) error.phase = phase;
	return error;
}

// JTFRAME CPS ports need a program download before reset is released.
// Check the small blob path too, so a mod or DIP file alone never boots.
Error CheckCpsMedia(const std::string& core, const std::vector<std::uint8_t>& bytes)
{
	if (core != kMisterCps1CoreId && core != kMisterCps15CoreId && core != kMisterCps2CoreId) return {};
	MisterArcadeLoad load;
	const Error error = MisterArcadePlan(bytes, &load);
	if (!error.ok()) return error;
	for (const auto& download : load.downloads)
		if (!download.index && download.size) return {};
	return {ErrorCode::invalid_request, "arcade launch: missing index 0 ROM", "request"};
}

bool RequiresFesGamepad(const CoreDescriptor& descriptor)
{
	const bool model3 = DeclaresDe25Model3Loader(descriptor);
	for (const CoreInterface& interface : descriptor.interfaces) {
		if (!interface.required) continue;
		if (interface.id == generated::FesGpInterfaceGamepadID)
			return true;
		if (model3 && interface.id == generated::FesComputerInterfaceGamepadPortsID &&
			interface.major == 1 && interface.minor == 0)
			return true;
	}
	return false;
}

std::string Zx81CaptureDirectoryError(const std::string& path, std::string* directory)
{
	if (path.empty() || path.size() > 4095 || path.find('\0') != std::string::npos)
		return "invalid path length or embedded NUL";
	const std::size_t slash = path.rfind('/');
	if (slash == std::string::npos || path.substr(slash + 1) != "program.p")
		return "invalid filename";
	const std::string parent = path.substr(0, slash);
	const std::size_t parent_slash = parent.rfind('/');
	const std::string name = parent.substr(parent_slash == std::string::npos ? 0 : parent_slash + 1);
	const std::string prefix = "fogcast-zx81-tape-";
	if (name.compare(0, prefix.size(), prefix) != 0)
		return "invalid directory prefix";
	char resolved[PATH_MAX];
	if (realpath(parent.c_str(), resolved) == nullptr)
		return "realpath failed (errno " + std::to_string(errno) + ")";
	if (parent != resolved)
		return "directory path is not canonical";
	struct stat info;
	if (stat(parent.c_str(), &info) != 0)
		return "stat failed (errno " + std::to_string(errno) + ")";
	if (!S_ISDIR(info.st_mode)) return "not a directory";
	if (info.st_uid != geteuid()) return "directory owner mismatch";
	if ((info.st_mode & 0777) != 0700) return "directory permissions are not 0700";
	*directory = parent;
	return {};
}

bool HasMenu(const CoreDescriptor& descriptor) {
 for(const auto& interface:descriptor.interfaces)
  if(interface.id==generated::FesApplicationInterfaceVideoMenuDisplayID)return true;
 return false;
}
bool HasMenuBlitter(const CoreDescriptor& descriptor) {
 for(const auto& interface:descriptor.interfaces)
  if(interface.id==generated::FesApplicationInterfaceVideoMenuBlitterID)return true;
 return false;
}
bool HasMenuAudio(const CoreDescriptor& descriptor) {
 for(const auto& interface:descriptor.interfaces)
  if(interface.id==generated::FesApplicationInterfaceAudioPcmS16Stereo48kID)return true;
 return false;
}
std::uint16_t MenuBlitterMinor(const CoreDescriptor& descriptor) {
 for(const auto& interface:descriptor.interfaces)
  if(interface.id==generated::FesApplicationInterfaceVideoMenuBlitterID)return std::uint16_t(interface.minor);
 return 0;
}
// The ABIs whose session display the runtime binds: FES computers and
// applications, and a MiSTer core behind fes.mister-shell (whose shell
// carries the display channel).
bool HasSessionDisplay(const CoreDescriptor& descriptor) {
 const bool pr_shell_simple_game=
  descriptor.abi.id==generated::FesGpABIID&&
  descriptor.target.programming_profile=="de25-hdmi-pr-shell-v1";
 if(descriptor.abi.id!=generated::FesSimpleComputerABIID&&
  descriptor.abi.id!=generated::FesComputerABIID&&
  descriptor.abi.id!=generated::FesCoreABIID&&
  descriptor.abi.id!=generated::FesApplicationABIID&&
  !pr_shell_simple_game&&
  descriptor.abi.id!=generated::FesMisterShellABIID)return false;
 for(const auto& interface:descriptor.interfaces)
  if((interface.id==generated::FesSimpleComputerInterfaceVideoSessionDisplayID||
   interface.id==generated::FesComputerInterfaceVideoSessionDisplayID||
   interface.id==generated::FesApplicationInterfaceVideoSessionDisplayID||
   (descriptor.abi.id==generated::FesCoreABIID&&interface.id==generated::FesCoreInterfaceVideoOverlayID))&&
   interface.required&&interface.major==1&&interface.minor==0)return true;
 return false;
}
} // namespace

#if defined(MISTER_RUNTIME_TESTING)
std::string Zx81CaptureDirectoryErrorForTest(const std::string& path, std::string* directory)
{
	return Zx81CaptureDirectoryError(path, directory);
}
bool HasSessionDisplayForTest(const CoreDescriptor& descriptor)
{
	return HasSessionDisplay(descriptor);
}
#endif

// Kit software packing reads the records from this section of the stripped binary.
#if defined(__ELF__)
#define MISTER_MENU_INTERFACE_SECTION __attribute__((section(".fes_menu_interfaces"), used))
#else
#define MISTER_MENU_INTERFACE_SECTION __attribute__((used))
#endif
#define MISTER_MENU_INTERFACE_RECORD(id, major, minor) id "=" #major "." #minor "\0"
const char kMenuInterfaceRecords[] MISTER_MENU_INTERFACE_SECTION =
	MISTER_MENU_INTERFACES(MISTER_MENU_INTERFACE_RECORD);

Error CheckMenu(const CoreDescriptor& descriptor, NativePlatform platform) {
 if(platform==NativePlatform::de25_nano) {
  Error error=CheckDe25MenuContract(descriptor);
  return error.ok()?CheckCoreCompatibility(descriptor,platform):error;
 }
 if(descriptor.format!=2||descriptor.core.id!="fes.menu"||!descriptor.core.system.empty()||
  descriptor.abi.id!=generated::FesApplicationABIID||
  descriptor.interfaces.size()!=(3u+(HasMenuBlitter(descriptor)?1u:0u)+(HasMenuAudio(descriptor)?1u:0u))||!HasMenu(descriptor))
  return {ErrorCode::invalid_package,"idle menu requires the described fes.menu video/DDR/menu package","admission"};
 return CheckCoreCompatibility(descriptor,platform);
}

namespace {

// Applications and simple computers share the boot-latched DDR port layout.
bool RequiresHpsDdr(const CoreDescriptor& descriptor)
{
	if (descriptor.target.programming_profile == "mister-megadrive-v1" ||
		descriptor.target.programming_profile == "mister-sms-v1" ||
		descriptor.target.programming_profile == "mister-gameboy-v1" ||
		descriptor.target.programming_profile == "mister-snes-v1" ||
		descriptor.target.programming_profile == "mister-nes-v1" ||
		descriptor.target.programming_profile == "mister-pce-v1" ||
		descriptor.target.programming_profile == "mister-megacd-v1" ||
		descriptor.target.programming_profile == "mister-gba-v1") return true;
	if (descriptor.abi.id != generated::FesApplicationABIID &&
		descriptor.abi.id != generated::FesSimpleComputerABIID &&
		descriptor.abi.id != generated::FesComputerABIID &&
		descriptor.abi.id != generated::FesCoreABIID &&
		descriptor.abi.id != generated::FesMisterShellABIID) return false;
	for (const CoreInterface& interface : descriptor.interfaces)
		if (interface.id == generated::FesApplicationInterfaceMemoryHpsDdrID &&
			interface.required &&
			interface.major == generated::FesApplicationInterfaceMemoryHpsDdrMajor &&
			interface.minor == generated::FesApplicationInterfaceMemoryHpsDdrMinor)
			return true;
	return false;
}

// The SDR controller keeps the port layout U-Boot latched from its boot
// core; under any other layout every DDR command is refused.
Error BootHpsDdrLayoutError()
{
	return {ErrorCode::unsupported_interface,
		"fes.memory.hps-ddr needs the boot core to latch its port layout; "
		"this card's U-Boot idle core does not"};
}

// A live layout mismatch is a core that does not implement its declared
// interface. MMIO failures stay with the FPGA manager's programming phase.
Error HpsDdrError(Error error)
{
	const char* const phase = error.code == ErrorCode::core_mismatch ?
		"identity" : "programming";
	return WithPhase(std::move(error), phase);
}

Error ProgramError(Error error)
{
	error.code = ErrorCode::program_failed;
	if (error.message.empty()) error.message = "FPGA programming failed";
	return WithPhase(std::move(error), "programming");
}

void ObserveIdentify(const std::string& expected, const CoreDriverResult& identified)
{
	if (identified.error.code == ErrorCode::core_mismatch) {
		std::vector<DiagnosticField> detail;
		detail.push_back(DiagnosticString("operation", "identity"));
		detail.push_back(DiagnosticBool("ok", false));
		if (!expected.empty())
			detail.push_back(DiagnosticString("expected", expected));
		if (!identified.observed_core.empty())
			detail.push_back(DiagnosticString("observed", identified.observed_core));
		else if (!identified.error.observed.empty())
			detail.push_back(DiagnosticString("observed", identified.error.observed));
		if (!identified.error.expected.empty() && expected.empty())
			detail.push_back(DiagnosticString("expected", identified.error.expected));
		EmitDiagnostic(kDiagnosticLayerRuntime, kDiagnosticKindFenceAbi, "error",
			detail);
		return;
	}
	if (identified.error.ok() && !identified.observed_core.empty())
		EmitCoreNameChange(expected, identified.observed_core, true);
}

void ObserveProgram(const char* operation, const NativeResult& programmed)
{
	EmitFence(kDiagnosticKindFenceProgram,
		programmed.error.ok() ? "ok" : "error", operation, programmed.error.ok());
}

void ObserveHandoff(const char* operation, const Error& error)
{
	EmitFence(kDiagnosticKindFenceHandoff, error.ok() ? "ok" : "error",
		operation, error.ok());
}

Error CoreIoError(Error error, const char* phase = "transport")
{
	error.code = ErrorCode::io_failed;
	if (error.message.empty()) error.message = "core I/O failed";
	return WithPhase(std::move(error), phase);
}

// Standard linear 68000 cartridge address window, without bank switching.
constexpr std::uint32_t kMegaDriveCartridgeBytes = 4u << 20;
constexpr std::uint32_t kSmsCartridgeBytes = 512u << 10;

InputRecipe GamepadRecipe(ProgrammingProfile profile)
{
	InputRecipe recipe;
	recipe.player_count = 1;
	recipe.player_command = static_cast<std::uint16_t>(
		generated::FesGpOpcodeButtons);
	recipe.up = generated::FesGpButtonUp;
	recipe.down = generated::FesGpButtonDown;
	recipe.left = generated::FesGpButtonLeft;
	recipe.right = generated::FesGpButtonRight;
	recipe.a = generated::FesGpButtonA;
	recipe.b = generated::FesGpButtonB;
	recipe.select = generated::FesGpButtonSelect;
	recipe.start = generated::FesGpButtonStart;
	if (profile == ProgrammingProfile::de25_linux_dreamcast_v1) {
		recipe.x = kDreamcastInputX;
		recipe.y = kDreamcastInputY;
		recipe.analog_stick = true;
	}
	if (IsMisterCartridgeProfile(profile)) {
		recipe.player_command = 2;
		recipe.up = 8; recipe.down = 4; recipe.left = 2; recipe.right = 1;
		recipe.select = 0;
		if (profile == ProgrammingProfile::gameboy_mister || profile == ProgrammingProfile::nes_mister ||
			profile == ProgrammingProfile::pce_mister) {
			recipe.a = 0x10; recipe.b = 0x20; recipe.select = 0x40; recipe.start = 0x80;
		} else if (profile == ProgrammingProfile::gba_mister) {
			recipe.a = 0x10; recipe.b = 0x20; recipe.l = 0x40; recipe.r = 0x80;
			recipe.select = 0x100; recipe.start = 0x200;
		} else if (profile == ProgrammingProfile::snes_mister) {
			recipe.a = 0x10; recipe.b = 0x20; recipe.x = 0x40; recipe.y = 0x80;
			recipe.l = 0x100; recipe.r = 0x200; recipe.select = 0x400; recipe.start = 0x800;
		} else if (profile == ProgrammingProfile::sms_mister) {
			recipe.a = 0x10; recipe.b = 0x20; recipe.start = 0x40;
		} else {
			if (profile == ProgrammingProfile::megacd_mister) recipe.start = 0x80;
			recipe.c = 0x40;
		}
	}
	return recipe;
}

Error SendControllerInput(CoreDriver& driver, const CoreDriverContext& context,
	const InputSnapshot& input, std::uint64_t deadline)
{
	if (auto* dreamcast = dynamic_cast<De25DreamcastCoreDriver*>(&driver))
		return dreamcast->SetControllerInput(input.buttons, input.x, input.y).error;
	return driver.SetButtons(context, input.buttons, deadline).error;
}

InputRecipe Model3GamepadRecipe(std::uint32_t input_mode)
{
	InputRecipe recipe = GamepadRecipe(ProgrammingProfile::fes_gp_v1);
	recipe.x = kModel3InputX;
	recipe.y = kModel3InputY;
	recipe.l = kModel3InputL;
	recipe.r = kModel3InputR;
	recipe.analog_stick = (input_mode == generated::FesDe25Model3LoaderInputModeBass ||
		input_mode == generated::FesDe25Model3LoaderInputModeBassUpright ||
		input_mode == generated::FesDe25Model3LoaderInputModeVehicleShift4 ||
		input_mode == generated::FesDe25Model3LoaderInputModeVehicleShiftUpDown ||
		input_mode == generated::FesDe25Model3LoaderInputModeAnalogGun);
	return recipe;
}

struct PreparedInitialMedia {
	ComputerMediaSnapshot base;
	std::unique_ptr<ComputerMediaSnapshot> restored;
	std::unique_ptr<MediaDataFile> file;
	MediaDiskRecord record;
};

class NativeAdmittedCore final : public AdmittedCorePackage {
public:
	NativeAdmittedCore(OpenedCorePackage opened, ProgrammingProfile profile,
		CoreDriver* driver, CoreDriverContext context)
		: AdmittedCorePackage({opened.package_id, opened.descriptor.core.id,
			opened.descriptor.core.system, opened.descriptor}), opened_(std::move(opened)),
		  profile_(profile), driver_(driver), context_(std::move(context)) {
		if (opened_.descriptor.format == 6 && opened_.descriptor.has_cpu &&
			opened_.descriptor.cpu.has_binary && opened_.appcore_elf.fd() >= 0 &&
			opened_.appcore_elf.size() > 0) {
			appcore_elf_bytes_.resize(static_cast<std::size_t>(opened_.appcore_elf.size()));
			std::size_t off = 0;
			while (off < appcore_elf_bytes_.size()) {
				const ssize_t n = pread(opened_.appcore_elf.fd(),
					appcore_elf_bytes_.data() + off,
					appcore_elf_bytes_.size() - off,
					static_cast<off_t>(off));
				if (n < 0 && errno == EINTR) continue;
				if (n <= 0) { appcore_elf_bytes_.clear(); break; }
				off += static_cast<std::size_t>(n);
			}
		}
	}

	OpenedCorePackage opened_;
	ProgrammingProfile profile_;
	CoreDriver* driver_;
	CoreDriverContext context_;
	std::unique_ptr<CoreDataFile> data_file_;
	CoreData data_;
	std::unique_ptr<OpenedCoreComposition> composition_;
	std::unique_ptr<OpenedCoreStaticComposition> static_composition_;
	Artifact programmed_;
	std::string programmed_sha256_;
	bool has_programmed_ = false;
	CoreROMLink rom_link_;
	CoreROMLinks rom_links_;
	std::unique_ptr<PreparedInitialMedia> initial_media_;
	// The verified firmware source of a launch-time upload package.
	std::unique_ptr<ComputerMediaSnapshot> firmware_;
	std::unique_ptr<De25DreamcastMedia> dreamcast_;
	std::unique_ptr<De25NdsImage> nds_image_;
	std::unique_ptr<De25Model3Image> model3_image_;
	std::string model3_save_dir_;
	Model3Persistence model3_saved_;
	std::unique_ptr<PreparedAtaDisk> ata_disk_;
	// pc386 launch disks, inserted held after the ATA disk.
	std::vector<InitialComputerMedia> launch_floppies_;
	std::unique_ptr<AtapiCdDisc> launch_cd_disc_;
	std::string launch_cd_base_media_id_;
	std::unique_ptr<MediaDataFile> save_memory_file_;
	MediaDiskRecord save_memory_record_;
	Pc386MidiConfig launch_midi_;
	std::unique_ptr<Mpu401Sink> launch_midi_sink_;
	Pc386NetConfig launch_net_;
	Pc386SerialConfig launch_serial_;
	CoreComposition composition() const override { return composition_ ? composition_->info : CoreComposition{}; }
	CoreStaticComposition static_composition() const override { return static_composition_ ? static_composition_->info : CoreStaticComposition{}; }
	std::vector<std::uint8_t> appcore_elf_bytes_;
	const std::vector<std::uint8_t>& appcore_elf_bytes() const override { return appcore_elf_bytes_; }
};

} // namespace

NativeHardware::NativeHardware(ArtifactOpener& opener, FpgaManager& fpga,
	VideoBringup& idle_video, CoreVideoBringup& game_video,
	InputSession& input, const InputDeviceIdentity& input_identity, Clock& clock,
	LogSink& log, std::string idle_rbf, NativeTimeouts timeouts,
	CoreDriver* fes_gp_driver, std::vector<std::string> package_roots,
	IdleRecipe idle_recipe,MenuDisplay* menu_display,MenuMemory* menu_window,
	DiskWindow* disk_window, NativePlatform platform, CoreDriver* de25_driver, CoreDriver* de25_menu_driver, CoreDriver* megadrive_driver, CoreDriver* sms_driver, CoreDriver* gameboy_driver, CoreDriver* snes_driver, CoreDriver* nes_driver, CoreDriver* pce_driver, CoreDriver* megacd_driver, CoreDriver* gba_driver, CoreDriver* dreamcast_driver, CoreDriver* mister_shell_driver)
	: menu_display_(menu_display),menu_window_(menu_window),disk_window_(disk_window),opener_(opener), fpga_(fpga), idle_video_(idle_video),
	  game_video_(game_video), input_(input), input_identity_(input_identity),
	  clock_(clock), log_(log), idle_rbf_(std::move(idle_rbf)),
	  idle_recipe_(std::move(idle_recipe)),
	  timeouts_(timeouts),
	  platform_(platform), de25_driver_(de25_driver), de25_menu_driver_(de25_menu_driver),
	  megadrive_driver_(megadrive_driver), sms_driver_(sms_driver), gameboy_driver_(gameboy_driver), snes_driver_(snes_driver), nes_driver_(nes_driver), pce_driver_(pce_driver), megacd_driver_(megacd_driver), gba_driver_(gba_driver), fes_gp_driver_(fes_gp_driver), contained_driver_(),
	  driver_registry_(fes_gp_driver_, contained_driver_, de25_driver_, platform_, de25_menu_driver_, megadrive_driver_, sms_driver_, gameboy_driver_, snes_driver_, nes_driver_, pce_driver_, megacd_driver_, gba_driver_, dreamcast_driver, mister_shell_driver),
	  package_roots_(std::move(package_roots)),
	  active_driver_(nullptr), active_context_(), active_package_(),
	  fault_sink_mutex_(), fault_sink_(nullptr),
	  input_open_(false), input_delivery_enabled_() {}

NativeHardware::~NativeHardware()
{
	SetFaultSink(nullptr);
	StopSerialService();
	ForgetPc386Cd();
	StopMpu401Service();
	StopNetService();
	ForgetAtaDisk();
	if (coherent_arena_fd_ >= 0) {
		(void)ReleaseCoherentArena("destroy", "", "");
	}
	if (input_open_) (void)StopInput(Deadline(clock_, timeouts_.core_io_ms));
	// The driver is owned by the production adapter and outlives this
	// lifecycle. Retire its worker before it can call back into this object.
	if (auto* dreamcast = ResolveDriver(ProgrammingProfile::de25_linux_dreamcast_v1))
		dreamcast->BeginSession();
}

void NativeHardware::SetHpsWindow(De25HpsWindow* window)
{
	hps_window_ = window;
}

Error NativeHardware::DuplicateNativeCaptureWindow(int* fd)
{
 if (platform_ != NativePlatform::de25_nano || !hps_window_)
  return {ErrorCode::unsupported_target, "no DE25 HPS capture window", "capture"};
 return hps_window_->DuplicateForCapture(fd);
}

Error NativeHardware::DuplicateCoherentArenaFd(int* out)
{
	if (!out) return {ErrorCode::invalid_request, "coherent arena out_fd is null", "admission"};
	*out = -1;
	if (coherent_arena_poisoned_)
		return {ErrorCode::io_failed, "DE25 coherent arena is poisoned", "quiesce"};
	if (coherent_arena_fd_ < 0)
		return {};
	const int dup_fd = fcntl(coherent_arena_fd_, F_DUPFD_CLOEXEC, 0);
	if (dup_fd < 0)
		return {ErrorCode::io_failed, "dup coherent arena fd failed", "programming"};
	*out = dup_fd;
	return {};
}

Error NativeHardware::OpenCoherentArena(std::uint64_t bytes, std::uint64_t generation)
{
	if (coherent_arena_poisoned_)
		return {ErrorCode::io_failed, "DE25 coherent arena is poisoned; reboot required", "quiesce"};
	if (coherent_arena_fd_ >= 0)
		return {ErrorCode::busy, "DE25 coherent arena is already granted", "programming"};
	int grant_fd = -1;
	Error err;
	if (coherent_alloc_hook_) {
		err = coherent_alloc_hook_(bytes, generation, &grant_fd);
	} else {
		err = LoadCoherentArenaDriver(CoherentArenaDriverDirectory());
		if (err.ok()) err = AllocateCoherentArenaGrant(bytes, generation, &grant_fd);
	}
	if (!err.ok() || grant_fd < 0) {
		if (grant_fd >= 0) close(grant_fd);
		return err.ok() ? Error{ErrorCode::io_failed, "coherent arena allocation returned invalid fd", "programming"} : err;
	}
	coherent_arena_fd_ = grant_fd;
	coherent_arena_bytes_ = bytes;
	return {};
}

Error NativeHardware::ReleaseCoherentArena(const char* operation,
	const std::string& system, const std::string& core)
{
	if (coherent_arena_poisoned_)
		return {ErrorCode::io_failed, "DE25 coherent arena cannot be released", "quiesce"};
	if (coherent_arena_fd_ < 0) return {};
	if (!coherent_revoke_hook_) {
		std::uint32_t status = 0, fault = 0, doorbells = 0;
		std::uint64_t phys = 0;
		const Error info_err = QueryCoherentArenaGrantInfo(
			coherent_arena_fd_, &status, &fault, &doorbells, &phys);
		if (info_err.ok() && fault != 0u) {
			char msg[256];
			std::snprintf(msg, sizeof(msg),
				"fes_de25_coherent fault before release: phys=0x%llx status=0x%08x fault=0x%08x doorbells=%u",
				static_cast<unsigned long long>(phys), status, fault, doorbells);
			std::fprintf(stderr, "%s\n", msg);
			log_.Write({operation, system, core, "coherent_arena_fault", {ErrorCode::io_failed, msg}});
		}
	}
	const Error err = coherent_revoke_hook_ ?
		coherent_revoke_hook_(coherent_arena_fd_) :
		RevokeCoherentArenaGrant(coherent_arena_fd_);
	close(coherent_arena_fd_);
	coherent_arena_fd_ = -1;
	coherent_arena_bytes_ = 0;
	if (!err.ok()) {
		coherent_arena_poisoned_ = true;
		log_.Write({operation, system, core, "coherent_arena_release", err});
		return WithPhase(err, "quiesce");
	}
	log_.Write({operation, system, core, "coherent_arena_release", {}});
	return {};
}

// Hand the window back before anything else may be programmed. Normally the
// driver holds the machine first; where no driver is left (a failed quiesce
// forgot it, or a load failed after the window opened) the owner's release
// still clears the grant only while every port is drained. A window that
// cannot be released keeps the configuration and stays poisoned, so every
// later replacement is refused too.
Error NativeHardware::ReleaseHpsWindow(const char* operation, const std::string& system,
	const std::string& core, bool machine_quiesced, std::uint64_t deadline)
{
	if (!hps_window_) return {};
	const Error paged_error = StopPagedAtaServer();
	Error error;
	if (machine_quiesced) error = hps_window_->ReleaseAfterQuiesce(clock_, deadline);
	else {
		error = hps_window_->Blocking();
		if (error.ok() && hps_window_->Ready()) error = hps_window_->Release();
		else if (error.ok() && paged_error.ok()) return {};
	}
	if (error.ok() && !paged_error.ok()) error = paged_error;
	log_.Write({operation, system, core, "hps_window_release", error});
	return error;
}

bool NativeHardware::HpsDdrAvailable() const
{
	// The DE25 has no boot layout: only its window owner can offer DDR.
	if (hps_window_) return hps_window_->OwnerAvailable();
	return platform_ != NativePlatform::de25_nano && fpga_.BootHpsDdrLayout();
}

Error NativeHardware::Shutdown()
{
    if (platform_ != NativePlatform::de25_nano) return {};
    if (menu_unsafe_ || !menu_revoke_error_.ok())
        return {ErrorCode::io_failed, "DE25 shutdown retains an uncertain MENU", "recovery"};
    if (active_driver_ != nullptr && active_driver_ != de25_menu_driver_)
        return {ErrorCode::busy, "DE25 process handoff requires idle MENU", "recovery"};
    const HardwareResult quiesced = QuiesceForReplacement("shutdown", "", "");
    if (!quiesced.error.ok()) return quiesced.error;
    const NativeResult released = fpga_.ReleaseConfiguration(Deadline(clock_, timeouts_.core_io_ms));
    log_.Write({"shutdown", "", "", "configuration_release", released.error});
    if (!released.error.ok()) return released.error;
    ForgetActiveCore(); menu_status_ = {}; menu_audio_ = false; menu_directory_.clear(); menu_package_id_.clear();
    return {};
}

HardwareResult NativeHardware::QuiesceIdleForPersistentShell()
{
    if (platform_ != NativePlatform::de25_nano)
        return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell requires DE25", "platform"}, false, ""};
    if (menu_unsafe_ || !menu_revoke_error_.ok())
        return {{ErrorCode::io_failed, "DE25 persistent shell requires healthy idle MENU", "recovery"}, false, ""};
    if (active_driver_ != nullptr && active_driver_ != de25_menu_driver_)
        return {{ErrorCode::busy, "persistent HDMI+PR shell requires idle MENU", "admission"}, false, ""};
    const HardwareResult quiesced = QuiesceForReplacement("hdmi_pr_shell_start", "", "");
    if (!quiesced.error.ok()) return quiesced;
    const NativeResult released = fpga_.ReleaseConfiguration(Deadline(clock_, timeouts_.core_io_ms));
    log_.Write({"hdmi_pr_shell_start", "", "", "configuration_release", released.error});
    if (!released.error.ok())
        return {released.error, quiesced.mutation_attempted || released.mutation_attempted, ""};
    ForgetActiveCore();
    menu_status_ = {};
    return {{}, quiesced.mutation_attempted || released.mutation_attempted, ""};
}

FesGpCoreDriver* NativeHardware::ActiveFesGpDriver() const
{
	if (active_driver_ == nullptr) return nullptr;
	if (active_driver_ != fes_gp_driver_ &&
		(pr_shell_driver_ == nullptr || active_driver_ != pr_shell_driver_))
		return nullptr;
	return dynamic_cast<FesGpCoreDriver*>(active_driver_);
}

Error NativeHardware::AttachPersistentShellDriver(CoreDriver* driver,
	const CoreDescriptor& descriptor, std::uint64_t generation,
	const std::string& package_id)
{
	if (driver == nullptr)
		return {ErrorCode::invalid_request, "missing PR shell driver", "admission"};
	const std::uint64_t deadline = Deadline(clock_, timeouts_.core_io_ms);
	Error stopped = StopInput(deadline);
	if (!stopped.ok()) return WithPhase(stopped, "input");
	ForgetMediaData();
	ForgetAtaDisk();
	ForgetPc386Floppies();
	ForgetPc386Cd();
	keyboard_pending_ = false;
	has_active_input_recipe_ = false;

	pr_shell_descriptor_.reset(new CoreDescriptor(descriptor));
	active_driver_ = driver;
	active_context_ = {};
	active_context_.descriptor = pr_shell_descriptor_.get();
	active_context_.expected_core = descriptor.core.id;
	active_context_.generation = generation;
	active_context_.report_fault = [this](std::uint64_t fault_gen, Error fault_err) {
		ForwardInputFault(fault_gen, std::move(fault_err));
	};

	if (RequiresFesGamepad(descriptor)) {
		const InputRecipe recipe = GamepadRecipe(ProgrammingProfile::fes_gp_v1);
		auto identity_verified = std::make_shared<std::atomic<bool>>(true);
		auto input_delivery_enabled = std::make_shared<std::atomic<bool>>(true);
		CoreDriver* const input_driver = driver;
		CoreDriverContext input_context = active_context_;
		Error error = input_.Open(input_identity_, recipe, deadline,
			[input_driver, input_context, identity_verified, input_delivery_enabled](
				const InputSnapshot& input, std::uint64_t write_deadline) {
				if (!identity_verified->load() ||
					(!input.IsNeutral() && !input_delivery_enabled->load()))
					return Error{};
				return SendControllerInput(*input_driver, input_context, input, write_deadline);
			});
		if (!error.ok()) {
			active_driver_ = nullptr;
			active_context_ = {};
			pr_shell_descriptor_.reset();
			return CoreIoError(error, "input");
		}
		input_open_ = true;
		input_identity_verified_ = identity_verified;
		input_delivery_enabled_ = input_delivery_enabled;
		error = input_.Neutralize(deadline);
		if (error.ok()) {
			error = input_.Start(generation,
				[this](std::uint64_t fault_gen, Error fault_err) {
					ForwardInputFault(fault_gen, std::move(fault_err));
				});
		}
		if (!error.ok()) {
			(void)StopInput(Deadline(clock_, timeouts_.core_io_ms));
			active_driver_ = nullptr;
			active_context_ = {};
			pr_shell_descriptor_.reset();
			return CoreIoError(error, "input");
		}
		active_input_recipe_ = recipe;
		has_active_input_recipe_ = true;
	}
	if (HasSessionDisplay(descriptor) && menu_display_ && menu_window_) {
		MenuDisplayInfo info;
		const Error disp_err = menu_display_->ReadInfo(deadline, &info);
		if (!disp_err.ok() || !info.enabled || !info.configured || info.quiesced || info.faulted) {
			(void)StopInput(Deadline(clock_, timeouts_.core_io_ms));
			active_driver_ = nullptr;
			active_context_ = {};
			pr_shell_descriptor_.reset();
			has_active_input_recipe_ = false;
			menu_status_ = {};
			session_display_focused_ = false;
			menu_underflow_streak_ = 0;
			return disp_err.ok()
				? Error{ErrorCode::io_failed, "persistent shell scanout is unavailable for session display", "menu"}
				: disp_err;
		}
		menu_status_ = {};
		menu_status_.available = true;
		menu_status_.session = true;
		menu_status_.core_generation = generation;
		menu_status_.package_id = package_id;
		menu_status_.geometry = info.geometry;
		if (info.picture.w != 0 && info.picture.h != 0) {
			menu_status_.picture = info.picture;
		} else if (info.geometry.width != 0 && info.geometry.height != 0) {
			menu_status_.picture = {0, 0,
				static_cast<std::uint16_t>(info.geometry.width),
				static_cast<std::uint16_t>(info.geometry.height)};
		}
		menu_status_.frame_mapping = menu_window_->FrameMapping();
		menu_status_.displayed_sequence = info.displayed_sequence;
		menu_status_.live.scanout_frame = MenuScanoutFrame::unknown;
		menu_slot_ = info.displayed_slot;
		menu_underflow_streak_ = 0;
		session_display_focused_ = false;
	} else {
		menu_status_ = {};
		session_display_focused_ = false;
		menu_underflow_streak_ = 0;
	}
	return {};
}

Error NativeHardware::DetachPersistentShellDriver(std::uint64_t deadline_ms, bool retain_ata)
{
	const Error input_err = StopInput(deadline_ms);
	const Error floppy_err = FlushPc386FloppySaves();
	ForgetPc386Floppies();
	ForgetPc386Cd();
	ForgetMediaData();
	if (!retain_ata) ForgetAtaDisk();
	if (active_driver_ == pr_shell_driver_) {
		active_driver_ = nullptr;
		active_context_ = {};
	}
	pr_shell_descriptor_.reset();
	menu_status_ = {};
	session_display_focused_ = false;
	menu_underflow_streak_ = 0;
	keyboard_pending_ = false;
	has_active_input_recipe_ = false;
	if (!input_err.ok()) return WithPhase(input_err, "input");
	return floppy_err;
}

Error NativeHardware::RetirePersistentShellAtaDisk(std::uint64_t deadline_ms)
{
	// Freeze only fences writes; reads can still be outstanding until the
	// machine is held. Do not stop their server or release unsaved changes.
	if (ata_delta_file_ && !ata_flushed_)
		return {ErrorCode::save_failed, "persistent shell ATA disk has not been saved", "media_data"};
	if (ata_paged_server_) {
		if (!hps_window_)
			return {ErrorCode::io_failed, "persistent shell ATA window is unavailable", "quiesce"};
		const Error drained = hps_window_->WaitForQuiesce(clock_, deadline_ms);
		if (!drained.ok()) return drained;
	}
	const Error stopped = StopPagedAtaServer();
	if (!stopped.ok()) return stopped;
	ForgetAtaDisk();
	return {};
}

void NativeHardware::SetFaultSink(HardwareFaultSink* sink)
{
	std::lock_guard<std::mutex> lock(fault_sink_mutex_);
	fault_sink_ = sink;
}

void NativeHardware::ForwardInputFault(std::uint64_t generation, Error error)
{
	std::lock_guard<std::mutex> lock(fault_sink_mutex_);
	if (fault_sink_ != nullptr)
		fault_sink_->ReportHardwareFault({generation, std::move(error)});
}

Error NativeHardware::StopInput(std::uint64_t deadline)
{
	if (!input_open_) {
		if (input_identity_verified_)
			input_identity_verified_->store(false);
		if (input_delivery_enabled_)
			input_delivery_enabled_->store(false);
		input_identity_verified_.reset();
		input_delivery_enabled_.reset();
		return {};
	}
	const Error error = input_.Stop(deadline);
	if (input_identity_verified_)
		input_identity_verified_->store(false);
	if (input_delivery_enabled_)
		input_delivery_enabled_->store(false);
	input_identity_verified_.reset();
	input_delivery_enabled_.reset();
	input_open_ = false;
	return error;
}

Error NativeHardware::FlushBackup()
{
	if (cartridge_backup_) {
		MediaDiskRecord snapshot = cartridge_record_;
		const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
		Error error = save_memory_ ? ReadSaveMemory(&snapshot.bytes, deadline) :
			active_driver_->ReadBackup(&snapshot.bytes, deadline);
		if (error.ok() && (cartridge_sync_pending_ || snapshot.bytes != cartridge_record_.bytes)) {
			error = cartridge_backup_->Persist(snapshot, cartridge_record_.revision, &cartridge_record_);
			if (error.ok()) {
				cartridge_sync_pending_ = false;
			} else if (error.code == ErrorCode::save_failed) {
				// A successful rename followed by a failed directory sync leaves
				// this record visible. Retry publication against that revision.
				MediaDiskRecord visible;
				if (cartridge_backup_->Read(&visible).ok() && visible.bytes == snapshot.bytes) {
					cartridge_record_ = std::move(visible);
					cartridge_sync_pending_ = true;
				}
			}
		}
		if (!error.ok()) return WithPhase(error, "media_data");
	}
	return {};
}

Error NativeHardware::FlushSave()
{
	const Error backup = FlushBackup();
	if (!backup.ok()) return backup;
	auto* driver = ActiveFesGpDriver();
	if (driver != nullptr && driver->TapeWriteCapable()) {
		const Error tape = driver->EnsureZx81TapeSaved(Deadline(clock_, timeouts_.media_io_ms));
		if (!tape.ok()) return tape;
	}
    const Error media = FlushMediaSave();
    if (!media.ok()) return media;
    const Error floppies = FlushPc386FloppySaves();
    if (!floppies.ok()) return floppies;
    const Error disk = FlushAtaDiskSave();
    if (!disk.ok()) return disk;
	if (core_data_file_) {
		if (core_data_flushed_)
			return {};
		Error error = StopInput(Deadline(clock_, timeouts_.core_io_ms));
		if (error.ok() && core_snapshot_.empty())
			error = active_driver_->CaptureData(
				active_context_, Deadline(clock_, timeouts_.core_io_ms), &core_snapshot_);
		const std::size_t words = durable_data_.game_id.empty() ?
			generated::FesGpPongProgressWordCount :
			FindMachineRecord(durable_data_.layout.id)->word_count;
		if (error.ok() && core_snapshot_.size() != words)
			error = {ErrorCode::save_failed, "incomplete core-data snapshot", "core_data"};
		if (error.ok()) {
			CoreData snapshot = durable_data_;
			if (snapshot.game_id.empty()) {
				snapshot.paddle_speed = core_snapshot_[generated::FesGpPongPaddleSpeedIndex];
				snapshot.best_rally = core_snapshot_[generated::FesGpPongBestRallyIndex];
			} else {
				snapshot.words = core_snapshot_;
			}
			// Reopen after uncertain publication; never mistake a cached revision for
			// the current complete record on retry.
			CoreData current;
			error = core_data_file_->Read(&current);
			if (error.ok())
				error = core_data_file_->Persist(snapshot, current.revision, &durable_data_);
		}
		if (!error.ok()) {
			error.code = ErrorCode::save_failed;
			return WithPhase(error, "core_data");
		}
		core_data_flushed_ = true;
		return {};
	}
	return {};
}

Error NativeHardware::FlushFaultSave()
{
    // StopInput joins/closes delivery even when its final neutral command
    // fails on the poisoned mailbox. Capture then explicitly reidentifies
    // that mailbox; no stale asynchronous writer remains eligible.
    (void)StopInput(Deadline(clock_, timeouts_.core_io_ms));
    return FlushSave();
}

Error NativeHardware::RestoreInput(std::uint64_t generation)
{
    if (media_data_file_) {
        auto* driver = ActiveFesGpDriver();
        if (!driver || generation == 0) return {ErrorCode::io_failed,"active media cannot be resumed","media_data"};
        // A destructive command may have committed before its response was
        // lost. Read the state without repeating that command or allowing a
        // frozen old image to change before its ownership is confirmed.
        const Error observed = driver->RefreshMediaState(durable_media_.identity.unit, Deadline(clock_,timeouts_.core_io_ms));
        if (!observed.ok()) return observed;
        for (const auto& unit : driver->media_units()) if (unit.unit == durable_media_.identity.unit) {
            if (unit.state == MediaUnitState::empty) { ForgetMediaData(); return {}; }
            if (unit.state != MediaUnitState::ready)
                return {ErrorCode::io_failed,"retained media state is unresolved","media_data"};
        }
        if (media_image_uncertain_) {
            std::vector<unsigned char> observed_image;
            const Error captured = driver->CaptureMedia(durable_media_.identity.unit,clock_,
                Deadline(clock_,timeouts_.media_io_ms),&observed_image);
            if (!captured.ok()) return captured;
            if (observed_image != media_snapshot_)
                return {ErrorCode::io_failed,"retained media image differs after failed replacement","media_data"};
        }
        const Error resumed = driver->ResumeMedia(durable_media_.identity.unit, Deadline(clock_,timeouts_.core_io_ms));
        if (!resumed.ok()) return resumed;
        media_image_uncertain_ = false;
        media_snapshot_.clear(); media_data_flushed_ = false;
        return {};
    }
	for (std::uint8_t unit = generated::FesComputerPcFloppyUnitA; unit <= generated::FesComputerPcFloppyUnitB; ++unit) {
		// A writable drive may be frozen by a save that failed partway.
		Pc386Floppy& drive = floppies_[unit - 1];
		if (!drive.loaded || drive.write_protected || !drive.file) continue;
		FesGpCoreDriver* driver = Pc386FloppyDriver(unit);
		if (!driver || generation == 0) return {ErrorCode::io_failed, "active floppy cannot be resumed", "media_data"};
		const Error resumed = driver->FloppyControl(unit, generated::FesComputerDiskControlResume,
			Deadline(clock_, timeouts_.core_io_ms));
		if (!resumed.ok()) return resumed;
		drive.flushed = false;
	}
	if (ata_delta_file_) {
		auto* driver = ActiveFesGpDriver();
		if (!driver || generation == 0) return {ErrorCode::io_failed, "active ATA disk cannot be resumed", "media_data"};
		const Error resumed = driver->AtaDiskControl(generated::FesComputerDiskControlResume, Deadline(clock_, timeouts_.core_io_ms));
		if (!resumed.ok()) return resumed;
		ata_flushed_ = false;
	}
	if (!core_data_file_)
		return {};
	if (active_driver_ == nullptr || generation == 0)
		return {ErrorCode::io_failed,
			"active persistent data cannot be restored", "core_data"};
	if (input_open_)
		return {ErrorCode::io_failed,
			"active input was not fully stopped", "input"};

	if (core_data_file_) {
		const Error resumed =
			active_driver_->ResumeData(active_context_, Deadline(clock_, timeouts_.core_io_ms));
		if (!resumed.ok())
			return resumed;
	}
	// Some persistent computer packages have no host input recipe. Their
	// machine record still needs Resume after a failed save, and once it has
	// resumed the guest may change RAM before the next save attempt.
	if (!has_active_input_recipe_) {
		core_snapshot_.clear();
		core_data_flushed_ = false;
		return {};
	}
	CoreDriver* const driver = active_driver_;
	De25Model3Loader* const model3 = (active_package_ && DeclaresDe25Model3Loader(active_package_->info().descriptor)) ? model3_loader_ : nullptr;
	const CoreDriverContext context = active_context_;
	const std::shared_ptr<std::atomic<bool>> identity_verified =
		std::make_shared<std::atomic<bool>>(false);
	const std::shared_ptr<std::atomic<bool>> delivery_enabled =
		std::make_shared<std::atomic<bool>>(!session_display_focused_);
	Error error = input_.Open(input_identity_, active_input_recipe_,
		Deadline(clock_, timeouts_.core_io_ms),
		[driver, model3, context, identity_verified, delivery_enabled](const InputSnapshot& input,
			std::uint64_t deadline) {
			if (!identity_verified->load() ||
				(!input.IsNeutral() && !delivery_enabled->load())) return Error{};
			if (model3)
				return model3->ApplyInputSnapshot(input, deadline);
			return SendControllerInput(*driver, context, input, deadline);
		});
	if (!error.ok()) return WithPhase(std::move(error), "input");
	input_open_ = true;
	input_identity_verified_ = identity_verified;
	input_delivery_enabled_ = delivery_enabled;
	identity_verified->store(true);
	error = input_.Neutralize(Deadline(clock_, timeouts_.core_io_ms));
	if (error.ok()) {
		error = input_.Start(generation,
			[this](std::uint64_t reported_generation, Error fault) {
				ForwardInputFault(reported_generation, std::move(fault));
			});
	}
	if (!error.ok()) {
		const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
		return WithPhase(stopped.ok() ? std::move(error) : stopped, "input");
	}

	// The failed write's snapshot described an earlier instant. Once play can
	// continue, the next save attempt must capture the then-current RAM.
	core_snapshot_.clear();
	core_data_flushed_ = false;
	log_.Write({"restore_input", "", "", "input", {}});
	return {};
}

CoreDriver* NativeHardware::ResolveDriver(ProgrammingProfile profile) const
{
	return driver_registry_.Resolve(profile);
}

void NativeHardware::ForgetActiveCore()
{
    ForgetMediaData();
    ForgetAtaDisk();
    ForgetPc386Floppies();
    ForgetPc386Cd();
	session_display_focused_ = false;
	active_driver_ = nullptr;
	active_context_ = {};
	active_package_.reset();
	pr_shell_descriptor_.reset();
	has_active_input_recipe_ = false;
}

HardwareResult NativeHardware::QuiesceForReplacement(const char* operation,
	const std::string& system, const std::string& core)
{
	if (!game_video_.SupportsPlatform(platform_))
		return {{ErrorCode::unsupported_target, "core video backend differs from selected platform", "platform"}, false, ""};
	// STOP and read back DS backup bytes while both execution and the grant
	// are still live. A failed drain or publish keeps its owner for retry.
	if (nds_loader_ && nds_loader_->active()) {
		const Error saved = nds_loader_->StopAndSave(Deadline(clock_, timeouts_.media_io_ms));
		log_.Write({operation, system, core, "nds_stop_save", saved});
		if (!saved.ok()) {
			ObserveHandoff(operation, saved);
			return {WithPhase(saved, "save"), true, ""};
		}
	}
	if (model3_pending_save_) {
		const Error persist_err = De25Model3Loader::SavePersistenceFiles(
			model3_pending_save_dir_, *model3_pending_save_);
		log_.Write({operation, system, core, "model3_stop_save", persist_err});
		if (!persist_err.ok()) {
			ObserveHandoff(operation, persist_err);
			return {WithPhase(persist_err, "save"), true, ""};
		}
		model3_pending_save_.reset();
		model3_pending_save_dir_.clear();
	}
	// A live HPS window goes first: the owner's REAP (the menu's revoke) revokes
	// the window before the scanout and answers EAGAIN while a guest port still
	// runs, so the machine is quiesced and its window released before REAP.
	bool machine_quiesced = false;
	CoreDriverResult early;
	if ((hps_window_ && hps_window_->IsOpen()) ||
		coherent_arena_fd_ >= 0 || coherent_arena_poisoned_ ||
		active_context_.expected_core == "fes.dreamcast") {
		if (active_driver_ != nullptr) {
			const auto deadline = Deadline(clock_, timeouts_.core_io_ms);
			bool exposure_stopped = false;
			if (hps_window_ && hps_window_->IsOpen() && menu_window_) {
				const Error stopped = menu_window_->StopExposure(deadline);
				log_.Write({operation, system, core, "menu_exposure_stop", stopped});
				if (!stopped.ok()) {
					ObserveHandoff(operation, stopped);
					if (menu_status_.available) {menu_unsafe_ = true; menu_status_.available = false;
						menu_directory_.clear(); menu_package_id_.clear();}
					ForgetActiveCore();
					return {WithPhase(stopped, "quiesce"), true, ""};
				}
				exposure_stopped = true;
			}
			if (model3_loader_ && model3_loader_->active()) {
				std::unique_ptr<Model3Persistence> saved;
				if (!model3_save_dir_.empty()) saved.reset(new Model3Persistence);
				const Error m3err = model3_loader_->StopAndSave(
					Deadline(clock_, timeouts_.media_io_ms),
					saved.get());
				Error persist_err = m3err;
				if (persist_err.ok() && saved)
					persist_err = De25Model3Loader::SavePersistenceFiles(model3_save_dir_, *saved);
				log_.Write({operation, system, core, "model3_stop_save", persist_err});
				if (!m3err.ok()) {
					ObserveHandoff(operation, m3err);
					return {WithPhase(m3err, "save"), true, ""};
				}
				if (!persist_err.ok()) {
					model3_pending_save_ = std::move(saved);
					model3_pending_save_dir_ = std::move(model3_save_dir_);
					model3_save_dir_.clear();
					ObserveHandoff(operation, persist_err);
					return {WithPhase(persist_err, "save"), true, ""};
				}
				model3_save_dir_.clear();
			}
			early = active_driver_->Quiesce(active_context_, deadline);
			log_.Write({operation, system, core, "driver_quiesce", early.error});
			if (early.error.ok() && save_memory_) {
				// The machine ran on after its save was flushed. Held and drained,
				// it can change its save memory no more: this is the last word.
				const Error drained = hps_window_->WaitForQuiesce(clock_, deadline);
				Error last = drained.ok() ? FlushBackup() : drained;
				log_.Write({operation, system, core, "save_memory", last});
				if (drained.ok() && !last.ok()) {
					// The image stays in the window of the held core, with its record's
					// binding: idle recovery comes here again and retries.
					last.code = ErrorCode::save_failed;
					return {WithPhase(last, "quiesce"), true, early.observed_core};
				}
			}
			StopAtapiCdService();
			StopMpu401Service();
			StopNetService();
			StopSerialService();
			if (early.error.ok()) {
				early.error = ReleaseCoherentArena(operation, system, core);
				if (!early.error.ok()) early.mutation_attempted = true;
			}
			if (early.error.ok()) {
				early.error = ReleaseHpsWindow(operation, system, core, true, deadline);
				if (!early.error.ok()) early.mutation_attempted = true;
			}
			if (!early.error.ok()) {
				if (exposure_stopped) early.mutation_attempted = true;
				ObserveHandoff(operation, early.error);
				if (exposure_stopped || menu_status_.available) {menu_unsafe_ = true; menu_status_.available = false;
					menu_directory_.clear(); menu_package_id_.clear();}
				if (early.mutation_attempted) ForgetActiveCore();
				return {WithPhase(early.error, "quiesce"), early.mutation_attempted, early.observed_core};
			}
			machine_quiesced = true;
		} else {
			// With no driver left, the owner itself must prove the window drained.
			// Retire it before the menu can reap the allocation.
			StopAtapiCdService();
			StopMpu401Service();
			StopNetService();
			StopSerialService();
			const Error coh_released = ReleaseCoherentArena(operation, system, core);
			if (!coh_released.ok()) {
				ObserveHandoff(operation, coh_released);
				return {WithPhase(coh_released, "quiesce"), false, ""};
			}
			const Error released = ReleaseHpsWindow(operation, system, core);
			if (!released.ok()) {
				ObserveHandoff(operation, released);
				return {WithPhase(released, "quiesce"), false, ""};
			}
		}
	}
	// No process writes the menu window once quiesce or programming begins.
	const bool had_menu = menu_status_.available;
	const Error revoked = RevokeMenuWindow();
	if (!revoked.ok()) {
		ObserveHandoff(operation, revoked);
		return {WithPhase(revoked, "quiesce"), true, ""};
	}
	if (had_menu) menu_status_.available = false;
	const VideoQuiesceResult video = game_video_.Quiesce(
		Deadline(clock_, timeouts_.video_ms));
	log_.Write({operation, system, core, "hdmi_quiesce", video.error});
	if (!video.error.ok()) {
		ObserveHandoff(operation, video.error);
		return {WithPhase(video.error, "quiesce"),
			had_menu || video.mutation_attempted, ""};
	}
	if (active_driver_ == nullptr) {
		Error blocked = ReleaseCoherentArena(operation, system, core);
		if (blocked.ok()) blocked = ReleaseHpsWindow(operation, system, core);
		ObserveHandoff(operation, blocked);
		return {WithPhase(blocked, "quiesce"), had_menu || video.mutation_attempted, ""};
	}
	CoreDriverResult driver = early;
	if (!machine_quiesced) {
		const auto deadline = Deadline(clock_, timeouts_.core_io_ms);
		driver = active_driver_->Quiesce(active_context_, deadline);
		log_.Write({operation, system, core, "driver_quiesce", driver.error});
		StopAtapiCdService();
		StopMpu401Service();
		StopNetService();
		StopSerialService();
		if (driver.error.ok()) {
			driver.error = ReleaseCoherentArena(operation, system, core);
			if (!driver.error.ok()) driver.mutation_attempted = true;
		}
		if (driver.error.ok()) {
			driver.error = ReleaseHpsWindow(operation, system, core, true, deadline);
			if (!driver.error.ok()) driver.mutation_attempted = true;
		}
	}
	ObserveHandoff(operation, driver.error);
 if(!driver.error.ok()&&had_menu){menu_unsafe_=true;menu_status_.available=false;menu_directory_.clear();menu_package_id_.clear();}
	if (!driver.error.ok() && driver.mutation_attempted) ForgetActiveCore();
	return {WithPhase(driver.error, "quiesce"),
		had_menu || video.mutation_attempted || driver.mutation_attempted,
		driver.observed_core};
}

Error NativeHardware::AdmitCorePackage(const std::string& directory,
	const std::string& expected_id,
	std::unique_ptr<AdmittedCorePackage>* output)
{
	return AdmitCorePackageInternal(directory, expected_id, false, output);
}

Error NativeHardware::AdmitCorePackageInternal(const std::string& directory,
	const std::string& expected_id, bool for_composition,
	std::unique_ptr<AdmittedCorePackage>* output)
{
	if (output == nullptr)
		return {ErrorCode::invalid_request,
			"missing admitted package output", "request"};
	if (expected_id.empty())
		return {ErrorCode::invalid_request,
			"package activation requires expected identity", "request"};
	if (!game_video_.SupportsPlatform(platform_))
		return {ErrorCode::unsupported_target, "core video backend differs from selected platform", "platform"};
	OpenedCorePackage opened;
	Error error = native::OpenCorePackage(package_roots_, directory,
		expected_id, &opened);
	if (error.ok()) error = CheckCoreCompatibility(opened.descriptor, platform_);
	if (error.ok() && opened.descriptor.format == 5 &&
		(!for_composition || !fpga_.SupportsStaticComposition()))
		error = {ErrorCode::unsupported_programming_profile,
			"static startup requires an owned two-image composition backend", "admission"};
	if (error.ok() && RequiresHpsDdr(opened.descriptor) && !HpsDdrAvailable())
		error = BootHpsDdrLayoutError();
	if (error.ok() && HasSessionDisplay(opened.descriptor) && (!menu_display_ || !menu_window_))
		error = {ErrorCode::unsupported_interface, "session presentation adapter unavailable", "admission"};
	ProgrammingProfile profile = ProgrammingProfile::development_contained_v1;
	CoreDriver* driver = nullptr;
	if (error.ok()) error = driver_registry_.Resolve(opened.descriptor,
		&profile, &driver);
	CoreDriverContext context;
	context.report_fault = [this](std::uint64_t generation, Error fault) {
		ForwardInputFault(generation, std::move(fault));
	};
	if (error.ok()) context.expected_core = opened.descriptor.core.id;
	if (!error.ok()) return error;
	context.descriptor = &opened.descriptor;
	std::unique_ptr<NativeAdmittedCore> admitted(new NativeAdmittedCore(
		std::move(opened), profile, driver, context));
	// Rebind the context after moving the retained descriptor.
	admitted->context_.descriptor = &admitted->opened_.descriptor;
	*output = std::move(admitted);
	return {};
}

Error NativeHardware::AdmitCoreComposition(const std::string& directory,
	const std::string& id, const CoreCompositionRequest& request,
	std::unique_ptr<AdmittedCorePackage>* output)
{
	if (!output) return {ErrorCode::invalid_request, "missing admitted composition output", "request"};
	std::unique_ptr<AdmittedCorePackage> package;
	Error error=AdmitCorePackageInternal(directory,id,true,&package);
	if (!error.ok()) return error;
	auto* native=dynamic_cast<NativeAdmittedCore*>(package.get());
	if (request.has_static_selection) {
		if (!request.composition.id.empty() || !request.expansion_path.empty() ||
			!request.payload_path.empty() || !request.expansions.empty() || !request.parts.empty())
			return {ErrorCode::invalid_request, "static selection mixes composition forms", "admission"};
		std::unique_ptr<OpenedCoreStaticComposition> selected(new OpenedCoreStaticComposition);
		error=OpenCoreStaticComposition(package_roots_,native->opened_,request.static_selection,selected.get());
		if (!error.ok()) return error;
		native->static_composition_=std::move(selected);
		*output=std::move(package);return {};
	}
	std::unique_ptr<OpenedCoreComposition> composition(new OpenedCoreComposition);
	error=OpenCoreComposition(package_roots_,native->opened_,request,composition.get());
	if (!error.ok()) return error;
	native->composition_=std::move(composition);
	*output=std::move(package);return {};
}

Error NativeHardware::InspectCorePackage(const std::string& directory,
	const std::string& expected_id, CorePackageInspection* output)
{
	if (output == nullptr)
		return {ErrorCode::invalid_request,
			"missing core package inspection output", "request"};
	if (!game_video_.SupportsPlatform(platform_))
		return {ErrorCode::unsupported_target, "core video backend differs from selected platform", "platform"};
	OpenedCorePackage opened;
	Error error = native::OpenCorePackage(package_roots_, directory,
		expected_id, &opened);
	if (!error.ok()) return error;
	Error compatibility = CheckCoreCompatibility(opened.descriptor, platform_);
	if (compatibility.ok() && RequiresHpsDdr(opened.descriptor) &&
		!HpsDdrAvailable())
		compatibility = BootHpsDdrLayoutError();
	if (compatibility.ok() && HasSessionDisplay(opened.descriptor) && (!menu_display_ || !menu_window_))
		compatibility = {ErrorCode::unsupported_interface, "session presentation adapter unavailable", "admission"};
	ProgrammingProfile profile = ProgrammingProfile::development_contained_v1;
	CoreDriver* driver = nullptr;
	if (compatibility.ok())
		compatibility = driver_registry_.Resolve(opened.descriptor,
			&profile, &driver);
	CorePackageInspection inspection;
	inspection.package_id = opened.package_id;
	inspection.descriptor = std::move(opened.descriptor);
	if (compatibility.ok())
		compatibility =
			CorePersistenceLayout(inspection.descriptor, &inspection.persistence_layout);
	inspection.compatible = compatibility.ok();
	inspection.compatibility_error = std::move(compatibility);
	*output = std::move(inspection);
	return {};
}

Error NativeHardware::PrepareCoreData(AdmittedCorePackage* package, const std::string& root,
	const std::string& game_id, CoreData* output)
{
	return PrepareCoreDataInternal(package, root, game_id, output, true);
}

Error NativeHardware::PrepareCoreDataInternal(AdmittedCorePackage* package,
	const std::string& root, const std::string& game_id, CoreData* output, bool writable)
{
	auto admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted || !output)
		return {ErrorCode::invalid_request, "invalid admitted core-data request"};
	VersionedContract layout;
	Error error = CorePersistenceLayout(admitted->opened_.descriptor, &layout);
	if (!error.ok())
		return error;
	const std::string& id = admitted->opened_.descriptor.core.id;
	// A fes.computer record belongs to one library game; Pong's to its core.
	const bool per_game = !layout.id.empty() &&
		admitted->opened_.descriptor.abi.id == generated::FesComputerABIID;
	if (per_game ? !ValidLibraryGameID(game_id) : !game_id.empty())
		return {ErrorCode::invalid_request, "core-data game identity does not fit the package", "core_data"};
	if (core_data_file_ && durable_data_.core_id == id && layout.id.empty())
		return {ErrorCode::incompatible_data, "active namespace requires persistence", "core_data"};
	std::unique_ptr<CoreDataFile> file;
	error = per_game ? CoreDataFile::OpenGame(root, id, game_id, &file, layout.id) :
		CoreDataFile::Open(root, id, &file);
	CoreData data;
	if (error.ok())
		error = file->Read(&data);
	if (!error.ok())
		return error;
	if (layout.id.empty() && data.revision != "absent")
		return {
			ErrorCode::incompatible_data, "existing namespace requires persistence", "core_data"};
	if (writable && !layout.id.empty()) {
		error = file->CheckWritable();
		if (!error.ok())
			return error;
	}
	data.package_id = admitted->info().package_id;
	data.layout = layout;
	data.mode = layout.id.empty() ? "volatile" : "persistent";
	admitted->data_ = data;
	// Volatile candidates still admit/inspect the namespace, but never retain a
	// writer or restore target-owned data into a development session.
	if (!layout.id.empty())
		admitted->data_file_ = std::move(file);
	*output = std::move(data);
	return {};
}
Error NativeHardware::RefreshCoreData(AdmittedCorePackage* package, CoreData* output)
{
	auto admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted || !output)
		return {ErrorCode::invalid_request, "invalid core-data refresh"};
	if (!admitted->data_file_) {
		*output = admitted->data_;
		return {};
	}
	CoreData data;
	Error error = admitted->data_file_->Read(&data);
	if (!error.ok())
		return error;
	data.package_id = admitted->info().package_id;
	admitted->data_ = data;
	*output = std::move(data);
	return {};
}
Error NativeHardware::InspectCoreData(const std::string& path, const std::string& id,
	const std::string& root, const std::string& game_id, CoreData* output)
{
	std::unique_ptr<AdmittedCorePackage> admitted;
	// Library parts preflight inspects a native shell's namespace without
	// activating it. Composition remains mandatory on every native load path.
	Error error = AdmitCorePackageInternal(path, id, true, &admitted);
	if (error.ok())
		error = PrepareCoreDataInternal(admitted.get(), root, game_id, output, false);
	return error;
}
Error NativeHardware::InspectMediaData(const MediaDataQuery& query, MediaDataInspection* output)
{
	return native::InspectMediaData(query.data_root,
		MediaDataIdentity{query.core_id, query.game_id, query.base_media_id, query.unit}, output);
}
Error NativeHardware::DiscardMediaData(const MediaDataQuery& query, const std::string& revision,
	MediaDataInspection* output)
{
	return native::DiscardMediaData(query.data_root,
		MediaDataIdentity{query.core_id, query.game_id, query.base_media_id, query.unit}, revision, output);
}
Error NativeHardware::ExportMediaData(const MediaDataQuery& query, const std::string& revision,
	const std::string& path, MediaDataInspection* output)
{
	return native::ExportMediaData(query.data_root,
		MediaDataIdentity{query.core_id, query.game_id, query.base_media_id, query.unit}, revision, path, output);
}
Error NativeHardware::UpdateCoreSettings(const std::string& path, const std::string& id,
	const std::string& root, const std::string& game_id, const std::string& revision,
	const CoreSettingsUpdate& update, CoreData* output)
{
	if (update.pc386 && update.pcxt)
		return {ErrorCode::invalid_request, "settings update cannot target two machine layouts", "request"};
	if (!update.pc386 && !update.pcxt && update.paddle_speed > generated::FesGpPongPaddleSpeedFast)
		return {ErrorCode::invalid_request, "invalid paddle speed", "request"};
	std::unique_ptr<AdmittedCorePackage> package;
	Error error = AdmitCorePackage(path, id, &package);
	if (!error.ok())
		return error;
	VersionedContract layout;
	error = CorePersistenceLayout(package->info().descriptor, &layout);
	if (!error.ok())
		return error;
	const bool per_game = !layout.id.empty() &&
		package->info().descriptor.abi.id == generated::FesComputerABIID;
	if (per_game ? !ValidLibraryGameID(game_id) : !game_id.empty())
		return {ErrorCode::invalid_request, "core-data game identity does not fit the package", "core_data"};
	if (active_package_ && active_package_->info().declared_core == package->info().declared_core &&
		(game_id.empty() || durable_data_.game_id == game_id))
		return {ErrorCode::busy, "core-data namespace is active", "core_data"};
	CoreData data;
	error = PrepareCoreData(package.get(), root, game_id, &data);
	if (!error.ok())
		return error;
	auto admitted = dynamic_cast<NativeAdmittedCore*>(package.get());
	if (!admitted->data_file_)
		return {
			ErrorCode::unsupported_interface, "package has no persistent settings", "core_data"};
	const bool machine = update.pc386 || update.pcxt || update.model;
	if (machine != !data.game_id.empty() ||
		(update.pc386 && data.layout.id != generated::FesComputerInterfacePc386MachineID) ||
		(update.pcxt && data.layout.id != generated::FesComputerInterfacePcxtMachineID) ||
		(update.model && data.layout.id != generated::FesComputerInterfaceMachineModelID))
		return {ErrorCode::invalid_request, "settings do not match the package's layout", "request"};
	if (update.pcxt) {
		data.words = {update.pcxt_machine.video_card, update.pcxt_machine.mono_tint, 0, 0};
		if (!ValidPcxtMachine(data.words))
			return {ErrorCode::invalid_request, "invalid pcxt machine settings", "request"};
	} else if (update.model) {
		data.words = {update.machine_model.model, update.machine_model.memory, 0, 0};
		if (!ValidMachineModel(data.words))
			return {ErrorCode::invalid_request, "invalid machine model settings", "request"};
	} else if (update.pc386) {
		// Settings for the next launch; the machine's CMOS words stay.
		const Pc386MachineSettings& m = update.machine;
		const std::uint16_t settings[] = {m.preset, m.frequency, m.code_profile, m.turbo,
			m.sb_base, m.sb_irq, m.sb_dma, m.gameport};
		std::copy(std::begin(settings), std::end(settings), data.words.begin());
		if (!ValidPc386Machine(data.words))
			return {ErrorCode::invalid_request, "invalid pc386 machine settings", "request"};
	} else {
		data.paddle_speed = update.paddle_speed;
	}
	CoreData published;
	error = admitted->data_file_->Persist(data, revision, &published);
	if (error.ok()) {
		published.package_id = id;
		*output = std::move(published);
	}
	return error;
}

Capabilities NativeHardware::capabilities() const
{
	Capabilities result;
 if (platform_ == NativePlatform::de25_nano) {
  if (!game_video_.SupportsPlatform(platform_)) return result;
  if ((de25_driver_ || fes_gp_driver_) && game_video_.SupportsPlatform(platform_)) {
   if(de25_driver_)result.programming_profiles.push_back("de25-hps-first-v1");
   if(fes_gp_driver_&&menu_display_&&menu_window_)
    result.programming_profiles.push_back("de25-linux-computer-v1");
   SupportedABI computer;
   computer.id = generated::FesComputerABIID; computer.major = 1; computer.minor = 0;
   // The standard shell's PC/XT declares the fes.computer 1.1 floppy.
   if(fes_gp_driver_&&menu_display_&&menu_window_) computer.minor = generated::FesComputerABIMinor;
   computer.interfaces = {{generated::FesComputerInterfaceKeyboardHidID, 1, 0},
    {generated::FesComputerInterfaceMediaZx81TapeID, 1, 0},
    {generated::FesComputerInterfaceVideoFixed720p60ID, 1, 0}};
   if(fes_gp_driver_&&menu_display_&&menu_window_) {
    computer.interfaces.push_back({generated::FesComputerInterfaceGamepadPortsID,1,0});
    computer.interfaces.push_back({generated::FesComputerInterfaceAudioPcmS16Stereo48kID,1,0});
    computer.interfaces.push_back({generated::FesComputerInterfaceMediaZx81TapeWriteID,1,0});
    computer.interfaces.push_back({generated::FesComputerInterfaceVideoSessionDisplayID,1,0});
    computer.interfaces.push_back({"fes.fabric.video.display-plane",1,0});
    // The standard shell's machine interfaces, plus the key-events keyboard a
    // machine may take in place of the HID one. Firmware upload has no
    // capability bit; a host reads it here to know this runtime delivers a
    // format-3 source at launch. Interfaces served from an HPS DDR window are
    // advertised only where the kernel owner offers a window.
    std::vector<SupportedInterface> machine;
    for(const auto& entry:kDe25MachineInterfaces) {
     if(entry.window&&!HpsDdrAvailable())continue;
     if(!nds_loader_&&entry.contract.id==std::string(kDe25NdsLoaderInterfaceID))continue;
     machine.push_back({entry.contract.id,entry.contract.major,entry.contract.minor});
    }
    if(HpsDdrAvailable())machine.push_back({generated::FesComputerInterfaceKeyboardEventsID,1,0});
    for(const auto& interface:machine) {
     bool listed=false;
     for(const auto& known:computer.interfaces)listed=listed||known.id==interface.id;
     if(!listed)computer.interfaces.push_back(interface);
    }
    computer.interfaces.push_back({"fes.fabric.de25-scanout",1,3});
    if(De25StaticEnabled() && fpga_.SupportsStaticComposition())
     computer.interfaces.push_back({"fes.expansion.zx81-bus",2,0});
    std::sort(computer.interfaces.begin(),computer.interfaces.end(),
     [](const SupportedInterface& a,const SupportedInterface& b){return a.id<b.id;});
   }
   result.abis.push_back(std::move(computer));
  }
  if (fes_gp_driver_ && menu_display_ && menu_window_) {
   result.programming_profiles.push_back("de25-core-v2");
   SupportedABI fes_core;
   fes_core.id = generated::FesCoreABIID;
   fes_core.major = generated::FesCoreABIMajor;
   fes_core.minor = generated::FesCoreABIMinor;
   fes_core.interfaces = {
    {generated::FesCoreInterfaceAudioHostPcmID, 1, 0},
    {generated::FesCoreInterfaceAudioPcmS16Stereo48kID, 1, 0},
    {"fes.fabric.de25-coherent-arena", 1, 0},
    {"fes.fabric.de25-scanout", 1, 3},
    {"fes.fabric.video.display-plane", 1, 0},
    {generated::FesCoreInterfaceInputGamepadID, 1, 0},
    {generated::FesCoreInterfaceInputKeyboardID, 1, 0},
    {generated::FesCoreInterfaceInputKeypadID, 1, 0},
    {generated::FesCoreInterfaceInputPointerID, 1, 0},
    {generated::FesCoreInterfacePersistStateID, 1, 0},
    {generated::FesCoreInterfaceRtcWallClockID, 1, 0},
    {generated::FesCoreInterfaceStorageRemovableID, 1, 0},
    {generated::FesCoreInterfaceStorageRomLoadID, 1, 0},
    {generated::FesCoreInterfaceVideoBlitterID, 1, 0},
    {generated::FesCoreInterfaceVideoOverlayID, 1, 0},
    {generated::FesCoreInterfaceVideoScanoutID, 1, 0},
   };
   if (HpsDdrAvailable()) {
    fes_core.interfaces.push_back({"fes.capture.de25-native", 1, 0});
    fes_core.interfaces.push_back({"fes.fabric.de25-hps-window", 1, 0});
    fes_core.interfaces.push_back({generated::FesCoreInterfaceMemoryHpsDdrID, 1, 0});
    fes_core.interfaces.push_back({generated::FesCoreInterfaceStorageBlockID, 1, 0});
   }
   std::sort(fes_core.interfaces.begin(), fes_core.interfaces.end(),
    [](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
   result.abis.push_back(std::move(fes_core));
  }
  if (de25_menu_driver_ && menu_display_ && menu_window_) {
   const bool has_dreamcast = ResolveDriver(ProgrammingProfile::de25_linux_dreamcast_v1) != nullptr;
   if (has_dreamcast) result.programming_profiles.push_back("de25-linux-dreamcast-v1");
   result.programming_profiles.push_back("de25-linux-menu-v1");
   SupportedABI application;
   application.id = generated::FesApplicationABIID; application.major = 1; application.minor = 0;
   application.interfaces = {{"fes.fabric.de25-scanout",1,3},
    {generated::FesApplicationInterfaceVideoFixed720p60ID,1,0},
	{generated::FesApplicationInterfaceVideoMenuDisplayID,1,0}};
   if (has_dreamcast) {
    application.interfaces.push_back({generated::FesApplicationInterfaceGamepadPortsID,1,0});
    if (HpsDdrAvailable()) {
     application.interfaces.push_back({"fes.capture.de25-native",1,0});
     application.interfaces.push_back({"fes.fabric.de25-hps-window",1,0});
     application.interfaces.push_back({generated::FesApplicationInterfaceMemoryHpsDdrID,1,0});
     application.interfaces.push_back({generated::FesApplicationInterfaceVideoSessionDisplayID,1,0});
    }
    std::sort(application.interfaces.begin(), application.interfaces.end(),
     [](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
   }
   // Protocol 2 requires ascending ABI identities. Driver construction puts
   // the computer first; the application belongs before it on the wire.
   result.abis.insert(result.abis.begin(), std::move(application));
  }
  if (ResolveDriver(ProgrammingProfile::de25_mister_shell_v1)) {
   result.programming_profiles.push_back("de25-mister-shell-v1");
   SupportedABI shell;
   shell.id = generated::FesMisterShellABIID; shell.major = generated::FesMisterShellABIMajor;
   shell.minor = HpsDdrAvailable() ? generated::FesMisterShellABIMinor : 2;
   shell.interfaces = {{kArcadeRotationInterfaceID,1,0},{"fes.audio.pcm-s16-stereo-48k",1,0}};
   if (HpsDdrAvailable()) shell.interfaces.push_back({"fes.fabric.de25-hps-window",1,0});
   shell.interfaces.push_back({"fes.fabric.de25-scanout",1,3});
   shell.interfaces.push_back({"fes.fabric.video.display-plane",1,0});
   shell.interfaces.push_back({"fes.gamepad",1,0});
   shell.interfaces.push_back({kGamepadAnalogInterfaceID,1,0});
   shell.interfaces.push_back({generated::FesComputerInterfaceKeyboardHidID,1,0});
   shell.interfaces.push_back({generated::FesSimpleComputerInterfaceMediaBlobID,1,0});
   shell.interfaces.push_back({generated::FesSimpleComputerInterfaceMediaBlobStreamID,1,0});
   if (HpsDdrAvailable()) shell.interfaces.push_back({"fes.memory.hps-ddr",1,0});
   shell.interfaces.push_back({"fes.video.fixed-720p60",1,0});
   shell.interfaces.push_back({"fes.video.session-display",1,0});
   result.abis.push_back(std::move(shell));
  }
  if (pr_shell_driver_ != nullptr && active_driver_ == pr_shell_driver_ && pr_shell_descriptor_) {
   if (std::find(result.programming_profiles.begin(), result.programming_profiles.end(),
       "de25-hdmi-pr-shell-v1") == result.programming_profiles.end()) {
    result.programming_profiles.push_back("de25-hdmi-pr-shell-v1");
    std::sort(result.programming_profiles.begin(), result.programming_profiles.end());
   }
   auto merge_pr_shell_abi = [&](const std::string& abi_id, std::uint16_t abi_major,
       std::uint16_t abi_minor, const std::vector<SupportedInterface>& base_ifaces) {
    SupportedABI* target = nullptr;
    for (auto& abi : result.abis) {
     if (abi.id == abi_id && abi.major == abi_major) {
      target = &abi;
      break;
     }
    }
    if (target == nullptr) {
     SupportedABI added;
     added.id = abi_id;
     added.major = abi_major;
     added.minor = abi_minor;
     added.interfaces = base_ifaces;
     result.abis.push_back(std::move(added));
     target = &result.abis.back();
    } else {
     if (target->minor < abi_minor) target->minor = abi_minor;
     for (const auto& iface : base_ifaces) {
      bool present = false;
      for (const auto& existing : target->interfaces) {
       if (existing.id == iface.id && existing.major == iface.major &&
           existing.minor == iface.minor) {
        present = true;
        break;
       }
      }
      if (!present) target->interfaces.push_back(iface);
     }
    }
    for (const auto& declared : pr_shell_descriptor_->interfaces) {
     if (!declared.required) continue;
     bool present = false;
     for (const auto& existing : target->interfaces) {
      if (existing.id == declared.id && existing.major == declared.major &&
          existing.minor == declared.minor) {
       present = true;
       break;
      }
     }
     if (!present) {
      target->interfaces.push_back({declared.id, declared.major, declared.minor});
     }
    }
    std::sort(target->interfaces.begin(), target->interfaces.end(),
     [](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
    std::sort(result.abis.begin(), result.abis.end(),
     [](const SupportedABI& a, const SupportedABI& b) {
      if (a.id != b.id) return a.id < b.id;
      if (a.major != b.major) return a.major < b.major;
      return a.minor < b.minor;
     });
   };
   if (pr_shell_descriptor_->abi.id == generated::FesApplicationABIID) {
    merge_pr_shell_abi(generated::FesApplicationABIID, generated::FesApplicationABIMajor,
     generated::FesApplicationABIMinor, {});
   } else if (pr_shell_descriptor_->abi.id == generated::FesGpABIID) {
    merge_pr_shell_abi(generated::FesGpABIID, generated::FesGpABIMajor,
     generated::FesGpABIMinor, {
      {generated::FesGpInterfaceGamepadID, 1, 0},
      {generated::FesGpInterfacePersistenceWordsID, 1, 0},
      {generated::FesGpInterfacePongProgressID, 1, 0},
      {generated::FesGpInterfaceVideoFixed720p60ID, 1, 0},
     });
   } else if (pr_shell_descriptor_->abi.id == generated::FesSimpleComputerABIID) {
    merge_pr_shell_abi(generated::FesSimpleComputerABIID,
     generated::FesSimpleComputerABIMajor, generated::FesSimpleComputerABIMinor, {});
   } else if (pr_shell_descriptor_->abi.id == generated::FesComputerABIID) {
    merge_pr_shell_abi(generated::FesComputerABIID, generated::FesComputerABIMajor,
     generated::FesComputerABIMinor, {});
   }
  }
  if (active_driver_) result.media_units = active_driver_->media_units();
  // A DE25 machine's ATA disk, PC386 floppies, and bound library disk report as on the DE10.
  if (const auto* driver = ActiveFesGpDriver()) {
   MediaStreamInfo info;
   ReportAtaDisk(&result.media_units);
   ReportPc386Floppies(&result.media_units);
   ReportPc386Cd(&result.media_units);
   ReportDurableMedia(&result.media_units);
   if (driver->StreamInfo(&info).ok()) {
    result.media_stream.interface = {generated::FesSimpleComputerInterfaceMediaBlobStreamID,
     generated::FesSimpleComputerInterfaceMediaBlobStreamMajor,
     generated::FesSimpleComputerInterfaceMediaBlobStreamMinor};
    result.media_stream.min_bytes = info.minimum;
    result.media_stream.max_bytes = info.maximum;
    result.media_stream.chunk_bytes = info.chunk_bytes;
   }
  }
  if (De25StaticEnabled() && fes_gp_driver_ && menu_display_ && menu_window_ &&
      fpga_.SupportsStaticComposition()) {
   if (std::find(result.programming_profiles.begin(), result.programming_profiles.end(),
       "de25-linux-static-computer-v1") == result.programming_profiles.end()) {
    result.programming_profiles.push_back("de25-linux-static-computer-v1");
   }
  }
  std::sort(result.programming_profiles.begin(), result.programming_profiles.end());
  std::sort(result.abis.begin(), result.abis.end(),
   [](const SupportedABI& a, const SupportedABI& b) {
    if (a.id != b.id) return a.id < b.id;
    if (a.major != b.major) return a.major < b.major;
    return a.minor < b.minor;
   });
  // A MiSTer port that declares the stream takes a file of any size the
  // stream carries; the core decides what it accepts, as upstream.
  if (ActiveMisterShell() && active_package_) {
   for (const auto& item : active_package_->info().descriptor.interfaces) {
    if (item.id == generated::FesSimpleComputerInterfaceMediaBlobStreamID && item.required) {
     result.media_stream.interface = {item.id, 1, 0};
     result.media_stream.min_bytes = generated::FesSimpleComputerMediaStreamMinBytes;
     // PSX, PC Engine and Sega CD share the bound disc limit. A bound Neo Geo cartridge is
     // its FESNEO1 container. N64 cartridges and bound CPS-2 FESMRA1
     // streams reach 64 MiB. Other MiSTer ports
     // may prepend a FESBOOT1 envelope (up to kMisterBootOverheadBytes) ahead
     // of a 32 MiB game stream.
     const std::string& core = active_package_->info().descriptor.core.id;
     result.media_stream.max_bytes = (core == kMisterPsxCoreId || core == kMisterPceCoreId ||
      core == kMisterMegaCdCoreId) ? kRawCdMaximumBytes :
      core == kMisterNeoGeoCoreId ? kMisterNeoGeoMaximumBytes :
      core == kMisterN64CoreId ? kMisterN64MaximumBytes :
      core == kMisterCps2CoreId ? kMisterCps2MaximumBytes :
      generated::FesSimpleComputerMediaStreamMaxBytes + kMisterBootOverheadBytes;
     result.media_stream.chunk_bytes = generated::FesSimpleComputerMediaStreamChunkMaxBytes;
    }
   }
  }
  return result;
 }
	result.rom_linking = 1;
	result.programming_profiles = {"development-contained-v1"};
	// The protocol requires capabilities in ascending order.
	if (gameboy_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-gameboy-v1");
	if (gba_driver_ && disk_window_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-gba-v1");
	if (megacd_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-megacd-v1");
	if (megadrive_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-megadrive-v1");
	if (nes_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-nes-v1");
	if (pce_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-pce-v1");
	if (sms_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-sms-v1");
	if (snes_driver_ && HpsDdrAvailable())
		result.programming_profiles.push_back("mister-snes-v1");
	if (fes_gp_driver_ != nullptr) {
		result.programming_profiles.insert(result.programming_profiles.begin() + 1,
			"fes-gp-v1");
		SupportedABI fes;
		fes.id = generated::FesGpABIID;
		fes.major = generated::FesGpABIMajor;
		fes.minor = generated::FesGpABIMinor;
		fes.interfaces = {
			{generated::FesGpInterfaceGamepadID, generated::FesGpInterfaceGamepadMajor,
				generated::FesGpInterfaceGamepadMinor},
			{generated::FesGpInterfaceVideoFixed720p60ID,
				generated::FesGpInterfaceVideoFixed720p60Major,
				generated::FesGpInterfaceVideoFixed720p60Minor},
			{generated::FesGpInterfacePersistenceWordsID,
				generated::FesGpInterfacePersistenceWordsMajor,
				generated::FesGpInterfacePersistenceWordsMinor},
			{generated::FesGpInterfacePongProgressID, generated::FesGpInterfacePongProgressMajor,
				generated::FesGpInterfacePongProgressMinor}};
		std::sort(fes.interfaces.begin(), fes.interfaces.end(),
			[](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
		result.abis.insert(result.abis.begin(), std::move(fes));
		SupportedABI computer;
		computer.id = generated::FesSimpleComputerABIID;
		computer.major = generated::FesSimpleComputerABIMajor;
		computer.minor = generated::FesSimpleComputerABIMinor;
		computer.interfaces = {
			{"fes.expansion.zx81-bus", 1, 0},
			{generated::FesSimpleComputerInterfaceAudioPcmS16Stereo48kID,
				generated::FesSimpleComputerInterfaceAudioPcmS16Stereo48kMajor,
				generated::FesSimpleComputerInterfaceAudioPcmS16Stereo48kMinor},
			{generated::FesSimpleComputerInterfaceKeyboardID,
				generated::FesSimpleComputerInterfaceKeyboardMajor,
				generated::FesSimpleComputerInterfaceKeyboardMinor},
			{generated::FesSimpleComputerInterfaceVideoFixed720p60ID,
				generated::FesSimpleComputerInterfaceVideoFixed720p60Major,
				generated::FesSimpleComputerInterfaceVideoFixed720p60Minor},
			{generated::FesSimpleComputerInterfaceMediaBlobID,
				generated::FesSimpleComputerInterfaceMediaBlobMajor,
				generated::FesSimpleComputerInterfaceMediaBlobMinor},
			{generated::FesSimpleComputerInterfaceMediaBlobStreamID,
				generated::FesSimpleComputerInterfaceMediaBlobStreamMajor,
				generated::FesSimpleComputerInterfaceMediaBlobStreamMinor}};
		if (fpga_.BootHpsDdrLayout())
			computer.interfaces.push_back({generated::FesSimpleComputerInterfaceMemoryHpsDdrID,1,0});
		if (fpga_.BootHpsDdrLayout() && menu_display_ && menu_window_) {
			computer.interfaces.push_back({generated::FesSimpleComputerInterfaceVideoSessionDisplayID,1,0});
			computer.interfaces.push_back({kDisplayPlaneInterfaceID,
				generated::FesDisplayPlaneMajor, generated::FesDisplayPlaneMinor});
		}
		std::sort(computer.interfaces.begin(), computer.interfaces.end(),
			[](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
		result.abis.insert(result.abis.begin(), std::move(computer));
		SupportedABI application;
		application.id = generated::FesApplicationABIID;
		application.major = generated::FesApplicationABIMajor;
		application.minor = generated::FesApplicationABIMinor;
		application.interfaces = {
			{generated::FesApplicationInterfaceAudioPcmS16Stereo48kID, 1, 0},
			{generated::FesApplicationInterfaceGamepadID, 1, 0},
			{generated::FesApplicationInterfaceGamepadPortsID, 1, 0},
			{generated::FesApplicationInterfaceKeypadPortsID, 1, 0},
			{generated::FesApplicationInterfaceMediaBlobID, 1, 0},
			{generated::FesApplicationInterfaceMediaBlobStreamID, 1, 0},
			{generated::FesApplicationInterfaceVideoFixed720p60ID, 1, 0}};
		// Advertised only when the boot core latched the port layout.
		if (fpga_.BootHpsDdrLayout())
			application.interfaces.push_back(
				{generated::FesApplicationInterfaceMemoryHpsDdrID, 1, 0});
		if(fpga_.BootHpsDdrLayout()&&menu_display_&&menu_window_) {
   application.interfaces.push_back({generated::FesApplicationInterfaceVideoMenuDisplayID,1,0});
   application.interfaces.push_back({generated::FesApplicationInterfaceVideoMenuBlitterID,1,generated::FesApplicationInterfaceVideoMenuBlitterMinor});
   application.interfaces.push_back({generated::FesApplicationInterfaceVideoSessionDisplayID,1,0});
   application.interfaces.push_back({kDisplayPlaneInterfaceID,
    generated::FesDisplayPlaneMajor, generated::FesDisplayPlaneMinor});
  }
		std::sort(application.interfaces.begin(), application.interfaces.end(),
			[](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
		result.abis.insert(result.abis.begin(), std::move(application));
		SupportedABI computer_io;
		computer_io.id = generated::FesComputerABIID;
		computer_io.major = generated::FesComputerABIMajor;
		computer_io.minor = 0;
		computer_io.interfaces = {
			{kApple2ExpansionBusID, 1, 0},
			{kAtariStExpansionBusID, 1, 0},
			{kC64ExpansionBusID, 1, 0},
			{generated::FesComputerInterfaceAudioPcmS16Stereo48kID,
				generated::FesComputerInterfaceAudioPcmS16Stereo48kMajor,
				generated::FesComputerInterfaceAudioPcmS16Stereo48kMinor},
			{generated::FesComputerInterfaceGamepadPortsID,
				generated::FesComputerInterfaceGamepadPortsMajor,
				generated::FesComputerInterfaceGamepadPortsMinor},
			{generated::FesComputerInterfaceMouseRelativeID,
				generated::FesComputerInterfaceMouseRelativeMajor,
				generated::FesComputerInterfaceMouseRelativeMinor},
			{generated::FesComputerInterfaceKeyboardHidID,
				generated::FesComputerInterfaceKeyboardHidMajor,
				generated::FesComputerInterfaceKeyboardHidMinor},
			{generated::FesComputerInterfaceMediaApple2FloppyID,
				generated::FesComputerInterfaceMediaApple2FloppyMajor,
				generated::FesComputerInterfaceMediaApple2FloppyMinor},
			{generated::FesComputerInterfaceMediaC64DiskID,
				generated::FesComputerInterfaceMediaC64DiskMajor,
				generated::FesComputerInterfaceMediaC64DiskMinor},
			{generated::FesComputerInterfaceMediaAtariStFloppyID,
				generated::FesComputerInterfaceMediaAtariStFloppyMajor,
				generated::FesComputerInterfaceMediaAtariStFloppyMinor},
			{generated::FesComputerInterfaceMediaAtariStFloppyGeometryID, 1, 0},
            {generated::FesComputerInterfaceMediaAtariStFloppyWriteID,
                generated::FesComputerInterfaceMediaAtariStFloppyWriteMajor,
                generated::FesComputerInterfaceMediaAtariStFloppyWriteMinor},
			{generated::FesComputerInterfaceMediaSpectrumTapeID,
				generated::FesComputerInterfaceMediaSpectrumTapeMajor,
				generated::FesComputerInterfaceMediaSpectrumTapeMinor},
			{generated::FesComputerInterfaceMediaSpectrumDiskID,
				generated::FesComputerInterfaceMediaSpectrumDiskMajor,
				generated::FesComputerInterfaceMediaSpectrumDiskMinor},
			{"fes.media.spectrum-snapshot", 1, 0},
			{"fes.media.spectrum-snapshot-128", 1, 0},
			{"fes.media.spectrum-snapshot-plus3", 1, 0},
			{generated::FesComputerInterfaceMediaZx81TapeID,
				generated::FesComputerInterfaceMediaZx81TapeMajor,
				generated::FesComputerInterfaceMediaZx81TapeMinor},
			{generated::FesComputerInterfaceMediaZx81TapeWriteID,
				generated::FesComputerInterfaceMediaZx81TapeWriteMajor,
				generated::FesComputerInterfaceMediaZx81TapeWriteMinor},
			{kSpectrumExpansionBusID, 1, 0},
			{generated::FesComputerInterfaceVideoFixed720p60ID,
				generated::FesComputerInterfaceVideoFixed720p60Major,
				generated::FesComputerInterfaceVideoFixed720p60Minor}};
		// DDR follows the latched boot layout. Session display also needs both
		// presentation adapters, matching admission of each interface. Its
		// shared plane is advertised with it.
		if (fpga_.BootHpsDdrLayout())
			computer_io.interfaces.push_back(
				{generated::FesComputerInterfaceMemoryHpsDdrID, 1, 0});
		if (fpga_.BootHpsDdrLayout() && menu_display_ && menu_window_) {
			computer_io.interfaces.push_back(
				{generated::FesComputerInterfaceVideoSessionDisplayID, 1, 0});
			computer_io.interfaces.push_back({kDisplayPlaneInterfaceID,
				generated::FesDisplayPlaneMajor, generated::FesDisplayPlaneMinor});
		}
		std::sort(computer_io.interfaces.begin(), computer_io.interfaces.end(),
			[](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
		// 1.1 adds identity word 16 and its interfaces. Each minor is its own
		// entry, so a 1.0 package keeps matching its exact ABI.
		SupportedABI computer_11 = computer_io;
		computer_11.minor = generated::FesComputerABIMinor;
		computer_11.interfaces.push_back({generated::FesComputerInterfacePersistenceWordsID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfacePc386MachineID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfacePcxtMachineID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceMachineModelID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceKeyboardEventsID,
			generated::FesComputerInterfaceKeyboardEventsMajor,
			generated::FesComputerInterfaceKeyboardEventsMinor});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceRtcWallClockID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaPcxtFloppyID,
			generated::FesComputerInterfaceMediaPcxtFloppyMajor,
			generated::FesComputerInterfaceMediaPcxtFloppyMinor});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaPcxtFloppyWriteID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaC64DiskWriteID, 1, 0});
		computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaC64TapeID, 1, 0});
		if (fpga_.BootHpsDdrLayout() && disk_window_) {
			computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaAtaDiskID, 1, 0});
			computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaPcFloppyID, 1, 0});
			computer_11.interfaces.push_back({generated::FesComputerInterfaceMediaAtapiCdID, 1, 0});
		}
		std::sort(computer_11.interfaces.begin(), computer_11.interfaces.end(),
			[](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
		result.abis.insert(result.abis.begin(), std::move(computer_11));
		result.abis.insert(result.abis.begin(), std::move(computer_io));
		SupportedABI fes_core;
		fes_core.id = generated::FesCoreABIID;
		fes_core.major = generated::FesCoreABIMajor;
		fes_core.minor = generated::FesCoreABIMinor;
		fes_core.interfaces = {
			{generated::FesCoreInterfaceAudioPcmS16Stereo48kID, 1, 0},
			{generated::FesCoreInterfaceInputGamepadID, 1, 0},
			{generated::FesCoreInterfaceInputKeyboardID, 1, 0},
			{generated::FesCoreInterfaceInputKeypadID, 1, 0},
			{generated::FesCoreInterfaceInputPointerID, 1, 0},
			{generated::FesCoreInterfacePersistStateID, 1, 0},
			{generated::FesCoreInterfaceRtcWallClockID, 1, 0},
			{generated::FesCoreInterfaceStorageRemovableID, 1, 0},
			{generated::FesCoreInterfaceStorageRomLoadID, 1, 0},
			{generated::FesCoreInterfaceVideoScanoutID, 1, 0},
		};
		if (fpga_.BootHpsDdrLayout()) {
			fes_core.interfaces.push_back({generated::FesCoreInterfaceMemoryHpsDdrID, 1, 0});
			if (disk_window_) fes_core.interfaces.push_back({generated::FesCoreInterfaceStorageBlockID, 1, 0});
			if (menu_display_ && menu_window_) {
				fes_core.interfaces.push_back({generated::FesCoreInterfaceAudioHostPcmID, 1, 0});
				fes_core.interfaces.push_back({generated::FesCoreInterfaceVideoBlitterID, 1, 0});
				fes_core.interfaces.push_back({generated::FesCoreInterfaceVideoOverlayID, 1, 0});
				fes_core.interfaces.push_back({kDisplayPlaneInterfaceID, generated::FesDisplayPlaneMajor, generated::FesDisplayPlaneMinor});
			}
		}
		std::sort(fes_core.interfaces.begin(), fes_core.interfaces.end(),
			[](const SupportedInterface& a, const SupportedInterface& b) { return a.id < b.id; });
		result.abis.push_back(std::move(fes_core));
		std::sort(result.abis.begin(), result.abis.end(),
			[](const SupportedABI& a, const SupportedABI& b) {
				if (a.id != b.id) return a.id < b.id;
				if (a.major != b.major) return a.major < b.major;
				return a.minor < b.minor; });
		const bool sms = sms_driver_ && active_driver_ == sms_driver_;
		const bool gameboy = gameboy_driver_ && active_driver_ == gameboy_driver_;
		const bool snes = snes_driver_ && active_driver_ == snes_driver_;
		const bool nes = nes_driver_ && active_driver_ == nes_driver_;
		const bool pce = pce_driver_ && active_driver_ == pce_driver_;
		const bool megacd = megacd_driver_ && active_driver_ == megacd_driver_;
		const bool gba = gba_driver_ && active_driver_ == gba_driver_;
		if ((pce || megacd || gba || nes || snes || gameboy || sms || (megadrive_driver_ && active_driver_ == megadrive_driver_)) && active_package_) {
			for (const auto& item : active_package_->info().descriptor.interfaces) {
				if (item.id == generated::FesApplicationInterfaceMediaBlobStreamID && item.required) {
					result.media_stream.interface = {item.id, 1, 0};
					// The streaming ABI advertises its transport minimum.
					// The cartridge size is enforced when loading the payload.
					result.media_stream.min_bytes = generated::FesSimpleComputerMediaStreamMinBytes;
					result.media_stream.max_bytes = gba ? kGbaFlashRomBytes : (pce || megacd) ? kPceCdMaximumBytes : nes ? kNesMaximumRomBytes : gameboy ? kGameBoyMbc1RomBytes :
						(sms ? kSmsCartridgeBytes : (snes ? kSnesMaximumRomBytes : kMegaDriveCartridgeBytes));
					result.media_stream.chunk_bytes = generated::FesSimpleComputerMediaStreamChunkMaxBytes;
				}
			}
		}
	}
	if (active_driver_) result.media_units = active_driver_->media_units();
	if (const auto* driver = ActiveFesGpDriver()) {
		MediaStreamInfo info;
		ReportAtaDisk(&result.media_units);
		ReportPc386Floppies(&result.media_units);
		ReportPc386Cd(&result.media_units);
		ReportDurableMedia(&result.media_units);
		if (driver->StreamInfo(&info).ok()) {
			result.media_stream.interface = {generated::FesSimpleComputerInterfaceMediaBlobStreamID,
				generated::FesSimpleComputerInterfaceMediaBlobStreamMajor,
				generated::FesSimpleComputerInterfaceMediaBlobStreamMinor};
			result.media_stream.min_bytes = info.minimum;
			result.media_stream.max_bytes = info.maximum;
			result.media_stream.chunk_bytes = info.chunk_bytes;
		}
	}
	return result;
}

Error NativeHardware::SetController(std::uint8_t port, std::uint16_t buttons,
	std::uint16_t keypad)
{
	if (session_display_focused_ && (buttons != 0 || keypad != 0))
		return {}; // UI focus never sends navigation buttons to the running machine.
	if (active_package_ && DeclaresDe25NdsLoader(active_package_->info().descriptor)) {
		// The computer mailbox takes eight bits per port. Keep the whole
		// snapshot together in the DS loader, independently of keyboard HID.
		if (!nds_loader_ || keypad != 0 || !DeclaresMachineInterface(
				active_package_->info().descriptor, generated::FesComputerInterfaceGamepadPortsID))
			return {ErrorCode::unsupported_interface, "DS gamepad ports are inactive or keypad requested", "input"};
		return nds_loader_->ApplyController(port, buttons, Deadline(clock_, timeouts_.core_io_ms));
	}
	if (active_package_ && DeclaresDe25Model3Loader(active_package_->info().descriptor)) {
		if (!model3_loader_ || !model3_loader_->active() || keypad != 0)
			return {ErrorCode::unsupported_interface, "Model 3 loader supports two gamepad ports without keypad", "input"};
		return model3_loader_->ApplyController(port, buttons, Deadline(clock_, timeouts_.core_io_ms));
	}
	if (active_package_ && HasDe25DreamcastWindow(active_package_->info().descriptor)) {
		auto* dreamcast = dynamic_cast<De25DreamcastCoreDriver*>(active_driver_);
		if (!dreamcast || port != 0 || keypad != 0)
			return {ErrorCode::unsupported_interface, "Dreamcast capture supports one Maple controller", "input"};
		return dreamcast->SetControllerInput(buttons, 0, 0).error;
	}
	if (auto* shell = dynamic_cast<De25MisterShellCoreDriver*>(active_driver_))
		return shell->SetController(port, buttons, keypad, Deadline(clock_, timeouts_.core_io_ms));
	auto* driver = ActiveFesGpDriver();
	if (driver == nullptr)
		return {ErrorCode::unsupported_interface, "controller ports are inactive", "input"};
	return driver->SetController(
		port, buttons, keypad, Deadline(clock_, timeouts_.core_io_ms));
}

// A snapshot with sticks reaches only a MiSTer port that declares
// fes.gamepad.analog: its driver refuses it for any other core.
Error NativeHardware::SetAnalogController(std::uint8_t port, std::uint16_t buttons, const ControllerAxes& axes)
{
	if (session_display_focused_ && (buttons != 0 || axes != ControllerAxes{}))
		return {}; // UI focus never sends the pad to the running machine.
	if (auto* shell = dynamic_cast<De25MisterShellCoreDriver*>(active_driver_))
		return shell->SetAnalogController(port, buttons, axes, Deadline(clock_, timeouts_.core_io_ms));
	return {ErrorCode::unsupported_interface, "analog controller ports are inactive", "input"};
}

// ReleaseControllers lets go of every controller port. A core without
// controller ports has nothing to release.
Error NativeHardware::ReleaseControllers()
{
	const CoreDescriptor* desc = active_package_ ? &active_package_->info().descriptor : pr_shell_descriptor_.get();
	const std::uint8_t ports = desc && desc->abi.id == generated::FesComputerABIID ?
		std::uint8_t(generated::FesComputerControllerPortCount) :
		std::uint8_t(generated::FesApplicationControllerPortCount);
	for (std::uint8_t port = 0; port < ports; ++port) {
		const Error error = SetController(port, 0, 0);
		if (error.code == ErrorCode::unsupported_interface) return {};
		if (!error.ok()) return error;
	}
	return {};
}

Error NativeHardware::SetComputerKeyboard(std::uint64_t matrix)
{
	if (matrix >> 40) return {ErrorCode::invalid_request,"invalid computer keyboard matrix","input"};
	if (session_display_focused_ && matrix != ((std::uint64_t(1)<<40)-1))
		return {}; // UI focus never sends navigation keys to the running machine.
	auto* driver = ActiveFesGpDriver();
	if (driver == nullptr)
		return {ErrorCode::unsupported_interface,
			"FES computer is not active", "input"};
	return driver->SetKeyboardMatrix(
		matrix, Deadline(clock_, timeouts_.core_io_ms));
}

Error NativeHardware::LoadComputerMedia(const std::string& path)
{
	if (active_driver_ == nullptr)
		return {ErrorCode::unsupported_interface,
			"FES computer is not active", "request"};
	std::vector<std::uint8_t> bytes;
	const Error admitted = ReadComputerMedia(path, &bytes);
	if (!admitted.ok()) return WithPhase(admitted, "request");
	if (ActiveMisterShell() && active_package_) {
		const Error checked = CheckCpsMedia(active_package_->info().descriptor.core.id, bytes);
		if (!checked.ok()) return checked;
	}
	return active_driver_->LoadMedia(
		bytes, Deadline(clock_, timeouts_.core_io_ms));
}

Error NativeHardware::LoadComputerMediaLive(const std::string& path)
{
	if (active_driver_ == nullptr)
		return {ErrorCode::unsupported_interface,
			"FES computer is not active", "request"};
	std::vector<std::uint8_t> bytes;
	const Error admitted = ReadComputerMedia(path, &bytes);
	if (!admitted.ok()) return WithPhase(admitted, "request");
	return active_driver_->LoadMediaLive(
		bytes, Deadline(clock_, timeouts_.core_io_ms));
}

Error NativeHardware::ClearComputerMedia()
{
	if (active_driver_ == nullptr)
		return {ErrorCode::unsupported_interface,
			"FES computer is not active", "request"};
	return active_driver_->ClearMedia(
		Deadline(clock_, timeouts_.core_io_ms));
}

bool NativeHardware::ActiveMisterShell() const
{
	return active_driver_ != nullptr &&
		active_driver_ == ResolveDriver(ProgrammingProfile::de25_mister_shell_v1);
}

Error NativeHardware::CoreOptions(std::vector<CoreOption>* options)
{
	if (!ActiveMisterShell()) return Hardware::CoreOptions(options);
	return static_cast<De25MisterShellCoreDriver*>(active_driver_)->Options(options,
		Deadline(clock_, timeouts_.core_io_ms));
}

Error NativeHardware::SetCoreOption(unsigned id, unsigned value)
{
	if (!ActiveMisterShell()) return Hardware::SetCoreOption(id, value);
	return static_cast<De25MisterShellCoreDriver*>(active_driver_)->SetOption(id, value,
		Deadline(clock_, timeouts_.core_io_ms));
}

// A MiSTer port's file goes to its core whole, as Main_MiSTer sends it.
Error NativeHardware::LoadMisterShellMedia(const std::string& path, std::uint32_t size, const MediaDataQuery& cartridge)
{
	if (active_package_ && active_package_->info().descriptor.core.id == kMisterMegaCdCoreId) {
		if (cartridge.extension != "32x") return LoadMegaCd(path, size, cartridge);
		if (cartridge.game_id.empty() || !Mister32XCartridge(active_package_->info().descriptor))
			return {ErrorCode::invalid_request, "32X requires a bound cartridge and its firmware slot", "request"};
		const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
		std::vector<std::uint8_t> bytes;
		const Error error = ReadBoundMisterMedia(path, size, kSega32XStreamBytes, clock_, deadline, &bytes);
		if (!error.ok()) return error;
		auto* driver = static_cast<De25MisterShellCoreDriver*>(active_driver_);
		return driver->Load32XCartridge(bytes, cartridge.base_media_id, deadline);
	}
	if (active_package_ && active_package_->info().descriptor.core.id == kMisterPsxCoreId)
		return LoadMisterPsx(path, size, cartridge);
	// Put the running game's save away first: this may be the same game again.
	// Its save stays bound until the core is known to take the new file.
	if (cartridge_backup_) {
		const Error flushed = FlushSave();
		if (!flushed.ok()) return flushed;
	}
	const auto release_save = [this] {
		cartridge_backup_.reset();
		cartridge_record_ = {};
		cartridge_sync_pending_ = false;
	};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	const bool pce = active_package_ && active_package_->info().descriptor.core.id == kMisterPceCoreId;
	if (pce && (cartridge.extension == "pcd" || cartridge.extension == "iso")) {
		if (cartridge.game_id.empty())
			return {ErrorCode::invalid_request, "PC Engine CD requires a bound library disc", "request"};
		std::vector<std::uint8_t> card;
		std::unique_ptr<MisterPceDisc> disc;
		auto error = MisterPceDisc::Open(path, size, cartridge.base_media_id, cartridge.extension == "pcd",
			clock_, deadline, &card, &disc);
		if (!error.ok()) return error;
		auto* driver = dynamic_cast<De25MisterShellCoreDriver*>(active_driver_);
		if (!driver) return {ErrorCode::unsupported_interface, "PC Engine CD requires a MiSTer shell", "request"};
		error = driver->LoadPceDisc(card, std::move(disc), deadline);
		if (error.ok()) release_save();
		return error;
	}
	active_driver_->NameMedia(cartridge.extension);
	// A Neo Geo cartridge is bound to its library game only for its size:
	// the core keeps no save.
	if (!cartridge.game_id.empty() && active_package_ &&
		active_package_->info().descriptor.core.id == kMisterNeoGeoCoreId) {
		std::vector<std::uint8_t> container;
		const Error error = MisterNeoGeoReadBound(path, size, cartridge.base_media_id, clock_, deadline, &container);
		if (!error.ok()) return error;
		return active_driver_->LoadMedia(container, deadline);
	}
	const bool n64 = !cartridge.game_id.empty() && active_package_ &&
		active_package_->info().descriptor.core.id == kMisterN64CoreId;
	const bool cps2 = !cartridge.game_id.empty() && active_package_ &&
		active_package_->info().descriptor.core.id == kMisterCps2CoreId;
	std::vector<std::uint8_t> bytes;
	MisterBootLoad boot;
	Error error;
	// The game's digest is its own file's, without the user's boot ROMs.
	const auto game_is_the_librarys = [&]() -> Error {
		Sha256 digest;
		digest.Update(bytes.data() + boot.file_offset, bytes.size() - boot.file_offset);
		if (Sha256Hex(digest.Final()) != cartridge.base_media_id)
			return {ErrorCode::invalid_request, "library cartridge digest changed", "media_data"};
		return {};
	};
	if (n64 || cps2) {
		// The larger limit is only for a library game. A CPS-2 game's
		// digest covers the entire FESMRA1 stream, including all downloads.
		error = ReadBoundMisterMedia(path, size, n64 ? kMisterN64MaximumBytes : kMisterCps2MaximumBytes,
			clock_, deadline, &bytes);
		if (error.ok() && n64) error = MisterBootPlan(bytes, &boot);
		if (error.ok()) error = game_is_the_librarys();
		if (!error.ok()) return error;
	} else {
		ComputerMediaSnapshot snapshot;
		error = snapshot.Prepare(path, generated::FesSimpleComputerMediaStreamMinBytes,
			generated::FesSimpleComputerMediaStreamMaxBytes + kMisterBootOverheadBytes, clock_, deadline);
		if (!error.ok()) return WithPhase(error, "request");
		if (snapshot.size() != size)
			return {ErrorCode::invalid_request, "media size does not match request", "request"};
		bytes.resize(size);
		error = snapshot.Read(0, bytes.data(), size, clock_, deadline);
		if (!error.ok()) return WithPhase(error, "request");
		// Validate the optional FESBOOT1 envelope separately from the 32 MiB game
		// payload so a 32 MiB game launches with its boot ROMs while raw streams
		// and game payloads past 32 MiB stay rejected (#724).
		error = MisterBootPlan(bytes, &boot);
		if (!error.ok()) return error;
		if (boot.file_offset > kMisterBootOverheadBytes)
			return {ErrorCode::invalid_request, "boot ROM envelope exceeds overhead limit", "request"};
		if (bytes.size() - boot.file_offset > generated::FesSimpleComputerMediaStreamMaxBytes)
			return {ErrorCode::invalid_request, "game payload exceeds media stream limit", "request"};
	}
	if (active_package_) {
		error = CheckCpsMedia(active_package_->info().descriptor.core.id, bytes);
		if (!error.ok()) return error;
	}
	if (cartridge.game_id.empty() || !active_package_ || !active_driver_->KeepsSave(bytes)) {
		error = active_driver_->AdmitMedia(bytes, nullptr, deadline);
		if (!error.ok()) return error;
		release_save();
		return active_driver_->LoadMedia(bytes, deadline);
	}
	if (!n64 && !cps2) {
		error = game_is_the_librarys();
		if (!error.ok()) return error;
	}
	const MediaDataIdentity id{active_package_->info().descriptor.core.id, cartridge.game_id, cartridge.base_media_id, 0};
	std::unique_ptr<MediaDataFile> file;
	MediaDiskRecord record;
	error = MediaDataFile::Open(cartridge.data_root, id, &file);
	if (error.ok()) error = file->Read(&record);
	if (error.ok()) error = file->CheckWritable();
	if (error.ok()) error = ExpectMediaDataLayout(&record, MediaDataLayout::mister_save);
	if (error.ok()) error = active_driver_->AdmitMedia(bytes, &record.bytes, deadline);
	if (!error.ok()) return error;
	release_save();
	error = active_driver_->LoadCartridge(bytes, &record.bytes, deadline);
	if (error.ok()) {
		cartridge_backup_ = std::move(file);
		cartridge_record_ = std::move(record);
	}
	return error;
}

Error NativeHardware::LoadComputerMediaStream(const std::string& path, std::uint32_t size, const MediaDataQuery& cartridge)
{
	if (ActiveMisterShell()) return LoadMisterShellMedia(path, size, cartridge);
	const bool megadrive = megadrive_driver_ && active_driver_ == megadrive_driver_;
	const bool sms = sms_driver_ && active_driver_ == sms_driver_;
	const bool gameboy = gameboy_driver_ && active_driver_ == gameboy_driver_;
	const bool snes = snes_driver_ && active_driver_ == snes_driver_;
	const bool nes = nes_driver_ && active_driver_ == nes_driver_;
	const bool pce = pce_driver_ && active_driver_ == pce_driver_;
	if (megacd_driver_ && active_driver_ == megacd_driver_)
		return LoadMegaCd(path, size, cartridge);
	if (gba_driver_ && active_driver_ == gba_driver_)
		return LoadGba(path, size, cartridge);
	const bool mister_cartridge = megadrive || sms || gameboy || snes || nes || pce;
	auto* driver = dynamic_cast<FesGpCoreDriver*>(active_driver_);
	if (!cartridge.game_id.empty() && !megadrive && !gameboy && !snes && !nes && !pce)
		return {ErrorCode::invalid_request, "active core does not support library cartridge saves", "media_data"};
	if (!mister_cartridge && !driver)
		return {ErrorCode::unsupported_interface, "computer stream is not active", "request"};
	MediaStreamInfo info{};
	Error error;
	if (mister_cartridge) {
		info.minimum = pce ? kPceRomBankBytes : nes ? kNesMinimumRomBytes : gameboy ? kGameBoyRomOnlyBytes : (snes ? kSnesMinimumRomBytes : 1);
		info.maximum = pce && !cartridge.game_id.empty() ? kPceCdMaximumBytes : pce ? kPceMaximumRomBytes : nes ? kNesMaximumRomBytes : gameboy ? kGameBoyMbc1RomBytes : (sms ? kSmsCartridgeBytes : (snes ? kSnesMaximumRomBytes : kMegaDriveCartridgeBytes));
	} else {
		error = driver->StreamInfo(&info);
	}
	if (!error.ok()) return error;
	if (size < info.minimum || size > info.maximum)
		return {ErrorCode::invalid_request, "size exceeds observed media stream capacity", "request"};
	// One budget includes file snapshot/CRC and every transfer exchange.
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	ComputerMediaSnapshot snapshot;
	std::vector<std::uint8_t> bytes;
	std::unique_ptr<MisterPceCd> disc;
	auto* pce_cartridge = pce ? dynamic_cast<MisterCartridgeDriver*>(active_driver_) : nullptr;
	if (pce_cartridge && !cartridge.game_id.empty()) {
		error = pce_cartridge->OpenRawPceCd(path, size, cartridge.base_media_id, clock_, deadline, &bytes, &disc);
		if (!error.ok()) return error;
		if (!disc && size > kPceMaximumRomBytes)
			return {ErrorCode::invalid_request, "large PC Engine streams require a raw CD image", "request"};
	}
	if (!disc) {
		error = snapshot.Prepare(path, info.minimum, std::min(info.maximum,
			generated::FesSimpleComputerMediaStreamMaxBytes), clock_, deadline);
		if (!error.ok()) return WithPhase(error, "request");
		if (snapshot.size() != size)
			return {ErrorCode::invalid_request, "media size does not match request", "request"};
	}
	if (mister_cartridge) {
		if (!disc) {
			bytes.resize(size);
			error = snapshot.Read(0, bytes.data(), size, clock_, deadline);
			if (!error.ok()) return WithPhase(error, "request");
			if (cartridge.game_id.empty()) return active_driver_->LoadMedia(bytes, deadline);
			Sha256 digest;
			digest.Update(bytes.data(), bytes.size());
			if (Sha256Hex(digest.Final()) != cartridge.base_media_id)
				return {ErrorCode::invalid_request, "library cartridge digest changed", "media_data"};
		}
		// RA F8 20 denotes ordinary battery-backed, odd-byte parallel SRAM.
		// EEPROM and other mapper-specific formats require their own admission.
		const bool battery = pce || (nes ? IsNesMmc1BatteryCartridge(bytes) : snes ? IsSnesBatteryCartridge(bytes) : gameboy ? IsGameBoyMbc1BatteryCartridge(bytes) :
			bytes.size() >= 0x1bc && bytes[0x1b0] == 'R' && bytes[0x1b1] == 'A' &&
			bytes[0x1b2] == 0xf8 && bytes[0x1b3] == 0x20);
		if (!battery)
			return active_driver_->LoadMedia(bytes, deadline);

		const MediaDataIdentity id{active_package_->info().descriptor.core.id, cartridge.game_id, cartridge.base_media_id, 0};
		std::unique_ptr<MediaDataFile> file;
		MediaDiskRecord record;
		error = MediaDataFile::Open(cartridge.data_root, id, &file);
		if (error.ok()) error = file->Read(&record);
		if (error.ok()) error = file->CheckWritable();
		if (!error.ok()) return error;
		if (record.revision == "absent") {
			record.bytes.assign(pce ? kPceBackupBytes : nes ? kNesBackupBytes : (snes ? kSnesBackupBytes : (gameboy ? kGameBoyBackupBytes : kMegaDriveBackupBytes)), 0xff);
			if (pce) {
				// Only the directory prefix is initialized. The rest of the
				// internal RAM retains the erased value.
				std::copy(std::begin(kPceEmptyDirectory), std::end(kPceEmptyDirectory),
					record.bytes.begin());
			}
		}
		error = disc ? pce_cartridge->LoadRawPceCd(bytes,
			std::move(disc), &record.bytes, deadline) : active_driver_->LoadCartridge(bytes, &record.bytes, deadline);
		if (error.ok()) {
			cartridge_backup_ = std::move(file);
			cartridge_record_ = std::move(record);
		}
		return error;
	}
	error = driver->LoadMediaStream(snapshot, clock_, deadline);
	if (!error.ok()) {
		// Cleanup is independently bounded; a poisoned mailbox performs no writes.
		const auto cleanup = driver->AbortMediaStream(Deadline(clock_, timeouts_.core_io_ms));
		if (!cleanup.ok()) {
			error.message += "; media stream cleanup failed: " + cleanup.message;
			error.phase = "recovery";
		}
	}
	return error;
}

Error NativeHardware::LoadGba(const std::string& path, std::uint32_t size,
	const MediaDataQuery& binding)
{
	const bool battery = !binding.game_id.empty();
	if (!disk_window_ || (battery ? (size != kGbaRetailRomBytes && size != kGbaFlashRomBytes) : size != kGbaDiagnosticBytes))
		return {ErrorCode::invalid_request, "GBA requires an unbound diagnostic or a bound 8 or 16 MiB cartridge", "request"};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	ComputerMediaSnapshot snapshot;
	auto error = snapshot.Prepare(path, size, size, clock_, deadline);
	if (!error.ok()) return WithPhase(error, "request");
	std::vector<std::uint8_t> bytes(size);
	error = snapshot.Read(0, bytes.data(), bytes.size(), clock_, deadline);
	if (!error.ok()) return WithPhase(error, "request");
	auto* driver = dynamic_cast<MisterCartridgeDriver*>(active_driver_);
	if (!driver) return {ErrorCode::unsupported_interface, "GBA driver is unavailable", "request"};

	std::unique_ptr<MediaDataFile> file;
	MediaDiskRecord record;
	if (battery) {
		const auto backup_size = GbaBackupSize(bytes);
		if (!backup_size) return {ErrorCode::invalid_request, "unsupported GBA save hardware", "request"};
		const auto layout = backup_size == kGbaEepromBytes ? MediaDataLayout::gba_eeprom :
			backup_size == kGbaFlashRtcBytes ? MediaDataLayout::gba_flash_rtc :
			backup_size == kGbaFlashBytes ? MediaDataLayout::gba_flash : MediaDataLayout::gba_sram;
		Sha256 digest;
		digest.Update(bytes.data(), bytes.size());
		if (Sha256Hex(digest.Final()) != binding.base_media_id)
			return {ErrorCode::invalid_request, "library cartridge digest changed", "media_data"};
		const MediaDataIdentity id{active_package_->info().descriptor.core.id, binding.game_id, binding.base_media_id, 0};
		error = MediaDataFile::Open(binding.data_root, id, &file);
		if (error.ok()) error = file->Read(&record);
		if (error.ok()) error = file->CheckWritable();
		if (!error.ok()) return error;
		if (record.revision == "absent") {
			record.layout = layout;
			record.bytes.assign(backup_size, 0xff);
		} else if (record.layout != layout || record.bytes.size() != backup_size) {
			return {ErrorCode::invalid_request, "GBA backup record does not match cartridge save hardware", "media_data"};
		}
	}

	// The stock core's FS slot reads the HPS DDR at 0x300c0000.
	// Revoke the grant to write back the CPU caches before file end.
	constexpr std::uint32_t rom_offset = 0x000c0000;
	constexpr std::size_t padding = 4096;
	static_assert(rom_offset + kGbaFlashRomBytes + padding <= generated::FesApplicationHpsDdrWindowBytes,
		"GBA ROM must fit the reserved DDR window");
	error = driver->LoadGba(bytes, [&] {
		return disk_window_->Access(rom_offset, bytes.size() + padding, [&](unsigned char* memory) -> Error {
			std::copy(bytes.begin(), bytes.end(), memory);
			std::fill_n(memory + bytes.size(), padding, 0);
			return {};
		});
	}, battery ? &record.bytes : nullptr, deadline);
	if (error.ok() && file) {
		cartridge_backup_ = std::move(file);
		cartridge_record_ = std::move(record);
	}
	return error;
}

// A bound PSX disc: the raw FESPSX1 stream and memory card 1 as the game's
// persistent record, served by the MiSTer shell driver's disc worker.
Error NativeHardware::LoadMisterPsx(const std::string& path, std::uint32_t size, const MediaDataQuery& binding)
{
	if (binding.game_id.empty())
		return {ErrorCode::invalid_request, "PSX requires a bound library disc", "request"};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	std::vector<std::uint8_t> bios;
	std::unique_ptr<RawCdFile> media;
	auto error = RawCdFile::Open(kPsxDiscMagic, kPsxBiosBytes, path, size,
		binding.base_media_id, clock_, deadline, &bios, &media);
	if (!error.ok()) return error;
	if (!media || !media->tracks().front().data)
		return {ErrorCode::invalid_request, "PSX requires a raw disc with a data track first", "request"};
	const MediaDataIdentity id{active_package_->info().descriptor.core.id, binding.game_id, binding.base_media_id, 0};
	std::unique_ptr<MediaDataFile> file;
	MediaDiskRecord record;
	error = MediaDataFile::Open(binding.data_root, id, &file);
	if (error.ok()) error = file->Read(&record);
	if (error.ok()) error = file->CheckWritable();
	if (!error.ok()) return error;
	if (record.revision == "absent") record.bytes = MisterPsxBlankMemcard();
	if (record.bytes.size() != kPsxMemcardBytes)
		return {ErrorCode::invalid_request, "PSX memory card record is not 128 KiB", "media_data"};
	auto* driver = static_cast<De25MisterShellCoreDriver*>(active_driver_);
	error = driver->LoadPsxDisc(bios, std::move(media), record.bytes, deadline);
	if (error.ok()) {
		cartridge_backup_ = std::move(file);
		cartridge_record_ = std::move(record);
	}
	return error;
}

Error NativeHardware::LoadMegaCd(const std::string& path, std::uint32_t size, const MediaDataQuery& binding)
{
	if (binding.game_id.empty())
		return {ErrorCode::invalid_request, "Sega CD requires a bound library disc", "request"};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	std::vector<std::uint8_t> bios;
	std::unique_ptr<RawCdFile> media;
	const auto* boot = ActiveMisterShell() ? MisterMegaCdBoot(active_package_->info().descriptor) : nullptr;
	auto error = RawCdFile::Open("FESMCD1", kMegaCdBiosBytes, path, size,
		binding.base_media_id, clock_, deadline, &bios, &media, boot);
	if (!error.ok()) return error;
	if (!media || !media->tracks().front().data || media->tracks().front().start != 0)
		return {ErrorCode::invalid_request, "Sega CD requires a Mode 1 boot track at LBA zero", "request"};

	const MediaDataIdentity id{active_package_->info().descriptor.core.id, binding.game_id, binding.base_media_id, 0};
	std::unique_ptr<MediaDataFile> file;
	MediaDiskRecord record;
	error = MediaDataFile::Open(binding.data_root, id, &file);
	if (error.ok()) error = file->Read(&record);
	if (error.ok()) error = file->CheckWritable();
	if (!error.ok()) return error;
	if (record.revision == "absent") {
		record.bytes.assign(kMegaCdBackupBytes, 0);
		const std::uint8_t footer[] = {
			'_', '_', '_', '_', '_', '_', '_', '_', '_', '_', '_', 0, 0, 0, 0, 0x40,
			0, 0x7d, 0, 0x7d, 0, 0x7d, 0, 0x7d, 0, 0, 0, 0, 0, 0, 0, 0,
			'S', 'E', 'G', 'A', '_', 'C', 'D', '_', 'R', 'O', 'M', 0, 1, 0, 0, 0,
			'R', 'A', 'M', '_', 'C', 'A', 'R', 'T', 'R', 'I', 'D', 'G', 'E', '_', '_', '_',
		};
		std::copy(std::begin(footer), std::end(footer), record.bytes.end() - sizeof(footer));
	}
	if (ActiveMisterShell()) {
		auto* driver = static_cast<De25MisterShellCoreDriver*>(active_driver_);
		error = driver->LoadMegaCd(bios, std::move(media), record.bytes, deadline);
	} else {
		auto* driver = static_cast<MisterCartridgeDriver*>(active_driver_);
		error = driver->LoadMegaCd(bios, std::move(media), record.bytes, deadline);
	}
	if (error.ok()) {
		cartridge_backup_ = std::move(file);
		cartridge_record_ = std::move(record);
	}
	return error;
}

Error NativeHardware::SetNdsTouch(unsigned x, unsigned y, bool down)
{
	if (!active_package_ || !DeclaresDe25NdsLoader(active_package_->info().descriptor) || !nds_loader_)
		return {ErrorCode::unsupported_interface, "DS stylus is inactive", "input"};
	if (session_display_focused_ && down) return {};
	return nds_loader_->SetTouch(x, y, down, Deadline(clock_, timeouts_.core_io_ms));
}

Error NativeHardware::SendMouseRelative(std::int16_t dx, std::int16_t dy, std::uint8_t buttons)
{
	auto* driver = ActiveFesGpDriver();
	if (!driver) return {ErrorCode::unsupported_interface, "FES computer is not active", "input"};
	return driver->SendMouseRelative(dx, dy, buttons, Deadline(clock_, timeouts_.core_io_ms));
}

Error NativeHardware::SetKeyboardHid(const KeyboardHidRows& rows)
{
	if (active_driver_ == nullptr)
		return {ErrorCode::unsupported_interface, "FES computer is not active", "input"};
	const std::uint64_t deadline = Deadline(clock_, timeouts_.core_io_ms);
	Error error = active_driver_->SetKeyboardHid(rows, deadline);
	keyboard_pending_ = false;
	return error.ok() ? active_driver_->ServiceKeyboard(deadline, &keyboard_pending_) : error;
}

Error NativeHardware::ServiceKeyboard()
{
	keyboard_pending_ = false;
	if (active_driver_ == nullptr) return {};
	return active_driver_->ServiceKeyboard(Deadline(clock_, timeouts_.core_io_ms), &keyboard_pending_);
}

Error NativeHardware::ServiceConsole(std::vector<ConsoleLine>* lines)
{
	if (active_driver_ == nullptr) return {};
	return active_driver_->ServiceConsole(Deadline(clock_, timeouts_.core_io_ms), lines);
}

Error NativeHardware::InsertComputerMedia(std::uint8_t unit, const std::string& path,
	std::uint32_t size)
{
	if (Pc386FloppyDriver(unit)) return InsertPc386ReadOnlyFloppy(unit, path, size);
	if (unit == generated::FesComputerAtapiCdUnit && Pc386CdDriver())
		return InsertPc386Cd(path, size);
	auto* driver = active_driver_;
	const MediaUnitCapability* info = nullptr;
	if (driver != nullptr)
		for (const auto& candidate : driver->media_units())
			if (candidate.unit == unit) info = &candidate;
	if (info == nullptr)
		return {ErrorCode::unsupported_interface, "FES computer media unit is not active", "request"};
	if (size < info->min_bytes || size > info->max_bytes)
		return {ErrorCode::invalid_request, "size is outside the observed media unit limits", "request"};
	// One budget covers the snapshot, CRC and every transfer exchange. Execution
	// stays released throughout; cleanup has its own bounded deadline.
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	ComputerMediaSnapshot snapshot;
	Error error = snapshot.Prepare(path, info->min_bytes, info->max_bytes, clock_, deadline);
	if (!error.ok()) return WithPhase(error, "request");
	if (snapshot.size() != size)
		return {ErrorCode::invalid_request, "media size does not match request", "request"};
	if (info->interface.id == generated::FesComputerInterfaceMediaAtariStFloppyID) {
        std::array<unsigned char, 512> boot{};
        error = snapshot.Read(0, boot.data(), boot.size(), clock_, deadline);
        if (!error.ok()) return WithPhase(error, "request");
        if (!AtariStBaseBpbValid(boot.data(), boot.size(), size))
            return {ErrorCode::invalid_request, "Atari ST base BPB disagrees with geometry", "request"};
    }
	// Unit 1 (e.g. Datassette PLAY) never owns or replaces unit 0's saved disk.
	if (media_data_file_ && durable_media_.identity.unit != unit)
		return driver->InsertMedia(unit, snapshot, clock_, deadline, timeouts_.core_io_ms);
	error = FlushMediaSave();
    if (!error.ok()) return error;
    const Error inserted = driver->InsertMedia(unit,snapshot,clock_,
        Deadline(clock_,timeouts_.media_io_ms),timeouts_.core_io_ms);
    // Successful insert or confirmed failure-eject retires the old binding.
    if (inserted.ok()) ForgetMediaData();
    else for (const auto& state : driver->media_units())
        if (state.unit==unit && state.state==MediaUnitState::empty) ForgetMediaData();
    if (!inserted.ok() && media_data_file_) {
        media_image_uncertain_ = true;
        return {ErrorCode::save_failed,inserted.message,"media_data"};
    }
    return inserted;
}

Error NativeHardware::CaptureZx81Tape(const std::string& path)
{
	auto* driver = ActiveFesGpDriver();
	if (driver == nullptr || !driver->TapeWriteCapable())
		return {ErrorCode::unsupported_interface, "ZX81 tape save is inactive", "request"};
	std::string directory;
	const std::string destination_error = Zx81CaptureDirectoryError(path, &directory);
	if (!destination_error.empty())
		return {ErrorCode::invalid_request, "invalid ZX81 tape capture destination: " + destination_error, "request"};
	std::vector<unsigned char> bytes;
	Error error = driver->CaptureZx81Tape(clock_, Deadline(clock_, timeouts_.media_io_ms), &bytes);
	if (!error.ok()) return error;
	const int dir_fd = open(directory.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC | O_NOFOLLOW);
	if (dir_fd < 0) return {ErrorCode::save_failed, "cannot open ZX81 tape capture directory", "media_data"};
	struct stat directory_info;
	if (fstat(dir_fd, &directory_info) != 0 || !S_ISDIR(directory_info.st_mode) ||
		directory_info.st_uid != geteuid() || (directory_info.st_mode & 0777) != 0700) {
		close(dir_fd);
		return {ErrorCode::invalid_request, "unsafe ZX81 tape capture directory", "request"};
	}
	const int fd = openat(dir_fd, "program.p",
		O_CREAT | O_WRONLY | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0600);
	if (fd < 0) {
		close(dir_fd);
		return {ErrorCode::save_failed, "cannot create ZX81 tape capture", "media_data"};
	}
	std::size_t at = 0;
	while (at < bytes.size()) {
		const ssize_t wrote = write(fd, bytes.data() + at, bytes.size() - at);
		if (wrote < 0 && errno == EINTR) continue;
		if (wrote <= 0) {
			close(fd);
			unlinkat(dir_fd, "program.p", 0);
			close(dir_fd);
			return {ErrorCode::save_failed, "cannot write ZX81 tape", "media_data"};
		}
		at += static_cast<std::size_t>(wrote);
	}
	const bool file_synced = fsync(fd) == 0;
	const bool file_closed = close(fd) == 0;
	if (!file_synced || !file_closed || fsync(dir_fd) != 0) {
		unlinkat(dir_fd, "program.p", 0);
		close(dir_fd);
		return {ErrorCode::save_failed, "cannot sync ZX81 tape", "media_data"};
	}
	close(dir_fd);
	return {};
}

Error NativeHardware::AcknowledgeZx81Tape()
{
	auto* driver = ActiveFesGpDriver();
	if (driver == nullptr || !driver->TapeWriteCapable())
		return {ErrorCode::unsupported_interface, "ZX81 tape save is inactive", "request"};
	return driver->AcknowledgeZx81Tape(Deadline(clock_, timeouts_.media_io_ms));
}

Error NativeHardware::EjectComputerMedia(std::uint8_t unit)
{
	if (Pc386FloppyDriver(unit)) return EjectPc386Floppy(unit);
	if (unit == generated::FesComputerAtapiCdUnit && Pc386CdDriver())
		return EjectPc386Cd();
	auto* driver = active_driver_;
	if (driver == nullptr)
		return {ErrorCode::unsupported_interface, "FES computer media unit is not active", "request"};
	bool present = false;
	for (const auto& candidate : driver->media_units())
		if (candidate.unit == unit) present = true;
	if (!present)
		return {ErrorCode::unsupported_interface, "FES computer media unit is not active", "request"};
	if (media_data_file_ && durable_media_.identity.unit != unit)
		return driver->EjectMedia(unit, Deadline(clock_, timeouts_.core_io_ms));
	const Error saved = FlushMediaSave();
    if (!saved.ok()) return saved;
    Error ejected = driver->EjectMedia(unit,Deadline(clock_,timeouts_.core_io_ms));
    if (ejected.ok()) ForgetMediaData();
    else if (media_data_file_) {
        ejected.code = ErrorCode::save_failed;
        ejected.phase = "media_data";
    }
    return ejected;
}

Error NativeHardware::PrepareAtaDisk(AdmittedCorePackage* package, const std::string& game_id,
	const AtaDiskImage& image)
{
	auto admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted ATA disk request", "admission"};
	const CoreDescriptor& descriptor = admitted->opened_.descriptor;
	bool declared = false;
	for (const auto& interface : descriptor.interfaces)
		declared |= interface.id == generated::FesComputerInterfaceMediaAtaDiskID && interface.required;
	if (!declared || descriptor.abi.id != generated::FesComputerABIID)
		return {ErrorCode::unsupported_interface, "package has no ATA disk", "admission"};
	return PrepareAtaDiskBinding(descriptor.core.id, game_id, image, De25AtaDiskMaxBytes(descriptor),
		&admitted->ata_disk_);
}

Error NativeHardware::PreparePersistentShellAtaDisk(const std::string& core_id,
	const std::string& game_id, const AtaDiskImage& image, std::unique_ptr<PreparedAtaDisk>* output)
{
	if (core_id != "fes.pc286")
		return {ErrorCode::unsupported_interface, "PR persona does not support a PC286 hard disk", "admission"};
	return PrepareAtaDiskBinding(core_id, game_id, image, generated::FesDe25AtaPagedMaxBytes, output);
}

Error NativeHardware::PrepareAtaDiskBinding(const std::string& core_id, const std::string& game_id,
	const AtaDiskImage& image, std::uint64_t max_bytes, std::unique_ptr<PreparedAtaDisk>* output)
{
	if (!output) return {ErrorCode::invalid_request, "missing prepared ATA disk output", "admission"};
	if (!ValidAtaDiskGeometry(image.size, image.cylinders, image.heads, image.sectors_per_track,
		max_bytes, image.translation))
		return {ErrorCode::invalid_request, "invalid ATA disk size or geometry", "admission"};
	auto prepared = std::unique_ptr<PreparedAtaDisk>(new PreparedAtaDisk);
	prepared->image = image;
	prepared->identity = {core_id, game_id, image.base_media_id, 0};
	if (!ValidMediaDataIdentity(prepared->identity))
		return {ErrorCode::invalid_request, "invalid ATA disk binding", "admission"};
	Error error = AtaBaseImage::Open(image.path, image.size, &prepared->base, max_bytes);
	if (error.ok()) error = AtaDeltaFile::Open(image.data_root, prepared->identity, image.size, &prepared->file, max_bytes);
	AtaDiskDelta delta;
	if (error.ok()) error = prepared->file->Read(&delta);
	if (error.ok()) error = prepared->file->CheckWritable();
	if (!error.ok()) return error;
	*output = std::move(prepared);
	return {};
}

Error NativeHardware::LoadPersistentShellAtaDisk(FesGpCoreDriver& driver, PreparedAtaDisk& disk)
{
	if (!driver.AtaDiskPagedCapable())
		return {ErrorCode::unsupported_interface, "PR persona lacks paged ATA", "admission"};
	Error error = LoadAtaDisk(driver, disk);
	if (!error.ok()) return error;
	ata_delta_file_ = std::move(disk.file);
	ata_identity_ = disk.identity;
	ata_size_ = disk.image.size;
	ata_ready_ = true;
	ata_flushed_ = false;
	return {};
}

// Held, after the ports leave reset: a pc386 load starts from zeroed guest
// RAM and VRAM, as a cold AT does, so no run inherits the previous run's
// memory (#1408). A guest reset never comes back here, so it keeps memory.
Error NativeHardware::ClearPc386GuestMemory()
{
	constexpr std::uint64_t kGuestRamOffset = 0x04000000u, kGuestRamBytes = 32u << 20;
	constexpr std::uint64_t kVramOffset = 0x00800000u, kVramBytes = 256u << 10;
	constexpr std::uint64_t kMpuCtlOffset = generated::FesPc386Mpu401WindowOffset;
	constexpr std::uint64_t kMpuCtlBytes = generated::FesPc386Mpu401ControlBytes;
	constexpr std::size_t kGrant = 4u << 20;
	const struct { std::uint64_t offset, bytes; } regions[] = {
		{kGuestRamOffset, kGuestRamBytes}, {kVramOffset, kVramBytes}, {kMpuCtlOffset, kMpuCtlBytes}};
	Error error;
	for (const auto& region : regions)
		for (std::uint64_t at = 0; at < region.bytes && error.ok(); at += kGrant) {
			const std::size_t span = static_cast<std::size_t>(std::min<std::uint64_t>(kGrant, region.bytes - at));
			error = disk_window_->Access(region.offset + at, span,
				[span](unsigned char* window) { std::memset(window, 0, span); return Error{}; });
		}
	return error;
}

// Held, after identity: on DE25 paged ATA, start the on-demand 8 KiB sector
// server, Prepare, and Commit with CMOS translation flags (no full-image DDR
// copy). On DE10, Prepare; copy base + delta chunks into DDR while computing
// the base SHA-256 and image CRC-32; Commit with that CRC.
Error NativeHardware::LoadAtaDisk(FesGpCoreDriver& driver, PreparedAtaDisk& disk)
{
	Error error = disk.file->Read(&ata_delta_);
	if (!error.ok()) return error;
	if (driver.AtaDiskPagedCapable()) {
		if (!hps_window_)
			return {ErrorCode::unsupported_interface, "DE25 HPS window is unavailable for paged ATA", "input"};
		std::unique_ptr<De25PagedAtaServer> server(new De25PagedAtaServer);
		error = server->Start(*hps_window_, std::move(disk.base), disk.file.get(), ata_delta_,
			disk.image.size, disk.identity.base_media_id);
		// The mailbox deadline starts here: an image without its chunk list
		// was just hashed, which takes minutes for a large one.
		const std::uint64_t deadline = Deadline(clock_, timeouts_.media_io_ms);
		if (error.ok()) error = driver.AtaDiskControl(generated::FesComputerDiskControlPrepare, deadline);
		if (error.ok())
			error = driver.CommitAtaDisk(static_cast<std::uint32_t>(disk.image.size / generated::FesComputerAtaDiskSectorBytes),
				disk.image.cylinders, disk.image.heads, disk.image.sectors_per_track, 0, deadline,
				disk.image.translation);
		if (!error.ok()) {
			(void)server->Stop();
			return error;
		}
		ata_paged_server_ = std::move(server);
		return {};
	}
	const std::uint64_t deadline = Deadline(clock_, timeouts_.media_io_ms);
	error = driver.AtaDiskControl(generated::FesComputerDiskControlPrepare, deadline);
	if (!error.ok()) return error;
	constexpr std::uint32_t kChunk = generated::FesComputerAtaDiskChunkBytes;
	constexpr std::uint32_t kGrant = 64 * kChunk;  // 4 MiB a grant
	Sha256 base_hash;
	// CRC-32/IEEE a byte at a time: up to 128 MiB per launch on the HPS.
	std::uint32_t crc_table[256];
	for (std::uint32_t n = 0; n < 256; ++n) {
		std::uint32_t c = n;
		for (unsigned bit = 0; bit < 8; ++bit) c = (c >> 1) ^ ((c & 1u) ? 0xedb88320u : 0u);
		crc_table[n] = c;
	}
	std::uint32_t crc = 0xffffffffu;
	std::vector<unsigned char> chunk(kChunk), replaced;
	std::size_t next = 0;
	const std::uint32_t image_size = static_cast<std::uint32_t>(disk.image.size);  // 128 MiB at most
	for (std::uint32_t offset = 0; offset < image_size && error.ok(); offset += kGrant) {
		const std::uint32_t span = std::min(kGrant, image_size - offset);
		// Grants are page aligned; the image is whole sectors, so round up.
		const std::uint32_t mapped = (span + 4095u) & ~4095u;
		error = disk_window_->Access(generated::FesComputerAtaDiskWindowOffset + offset, mapped,
			[&](unsigned char* window) {
				for (std::uint32_t at = 0; at < span; at += kChunk) {
					const std::uint32_t index = (offset + at) / kChunk;
					const std::uint32_t length = AtaDiskChunkLength(image_size, index);
					Error read = disk.base->Read(offset + at, chunk.data(), length);
					if (!read.ok()) return read;
					base_hash.Update(chunk.data(), length);
					const unsigned char* bytes = chunk.data();
					if (next < ata_delta_.chunks.size() && ata_delta_.chunks[next].index == index) {
						read = disk.file->ReadChunk(ata_delta_.chunks[next++], &replaced);
						if (!read.ok()) return read;
						bytes = replaced.data();
					}
					std::memcpy(window + at, bytes, length);
					for (std::uint32_t i = 0; i < length; ++i)
						crc = crc_table[(crc ^ bytes[i]) & 0xffu] ^ (crc >> 8);
				}
				return Error{};
			});
	}
	// Phase identity marks the base file itself as wrong; a CRC the core does
	// not match is input, since the file can be right and the window wrong.
	if (error.ok() && Sha256Hex(base_hash.Final()) != disk.identity.base_media_id)
		error = {ErrorCode::corrupt_data, "ATA disk image differs from its base identity", "identity"};
	if (error.ok())
		error = driver.CommitAtaDisk(static_cast<std::uint32_t>(disk.image.size / generated::FesComputerAtaDiskSectorBytes),
			disk.image.cylinders, disk.image.heads, disk.image.sectors_per_track, crc ^ 0xffffffffu, deadline);
	return error;
}

// Freeze; the dirty map; the dirty chunks read from the window and stored;
// the merged manifest published; Saved. The disk stays frozen after a
// failure until RestoreInput resumes it.
Error NativeHardware::FlushAtaDiskSave()
{
	if (!ata_delta_file_ || ata_flushed_) return {};
	auto* driver = ActiveFesGpDriver();
	if (!driver || !driver->AtaDiskCapable() || !disk_window_)
		return {ErrorCode::save_failed, "active ATA disk cannot be saved", "media_data"};
	const std::uint64_t deadline = Deadline(clock_, timeouts_.media_io_ms);
	std::vector<std::uint32_t> dirty;
	Error error = driver->AtaDiskControl(generated::FesComputerDiskControlFreeze, deadline);
	// A window that faulted is fatal to its contract: none of its chunks is
	// stored over the last good save. Freeze fences only the guest's disk
	// writes, so the other ports run on: the window is checked before the
	// chunks are read and again before they are published. The disk was
	// loaded through the window, so it is open here.
	const auto check_window = [&] {
		Error checked = hps_window_ ? hps_window_->Blocking() : Error{};
		if (checked.ok() && hps_window_) checked = hps_window_->Check();
		return checked;
	};
	if (error.ok()) error = check_window();
	std::vector<AtaDeltaChunk> changed;
	if (driver->AtaDiskPagedCapable()) {
		if (error.ok() && !ata_paged_server_)
			error = {ErrorCode::save_failed, "paged ATA server is not active", "media_data"};
		if (error.ok()) error = ata_paged_server_->FlushDirty(&changed);
		if (error.ok()) error = check_window();
		AtaDiskDelta current;
		if (error.ok()) error = ata_delta_file_->Read(&current);
		if (error.ok() && !changed.empty()) {
			error = ata_delta_file_->Publish(MergeAtaDelta(current, changed), current.revision, &ata_delta_);
			if (error.ok()) ata_paged_server_->CommitPublished(ata_delta_);
		}
	} else {
		if (error.ok()) error = driver->ReadAtaDirty(deadline, &dirty);
		constexpr std::uint32_t kChunk = generated::FesComputerAtaDiskChunkBytes;
		for (std::uint32_t index : dirty) {
			if (!error.ok()) break;
			const std::uint32_t length = AtaDiskChunkLength(ata_size_, index);
			if (!length) { error = {ErrorCode::save_failed, "dirty chunk past the ATA disk image", "media_data"}; break; }
			std::string sha256;
			error = disk_window_->Access(generated::FesComputerAtaDiskWindowOffset + std::uint64_t(index) * kChunk,
				kChunk, [&](unsigned char* window) { return ata_delta_file_->WriteChunk(window, length, &sha256); });
			if (error.ok()) changed.push_back({index, sha256});
		}
		if (error.ok()) error = check_window();
		AtaDiskDelta current;
		if (error.ok()) error = ata_delta_file_->Read(&current);
		if (error.ok() && !changed.empty())
			error = ata_delta_file_->Publish(MergeAtaDelta(current, changed), current.revision, &ata_delta_);
	}
	if (error.ok()) error = driver->AtaDiskControl(generated::FesComputerDiskControlSaved, deadline);
	if (!error.ok()) {
		error.code = ErrorCode::save_failed;
		return WithPhase(error, "media_data");
	}
	ata_flushed_ = true;
	return {};
}

Error NativeHardware::StopPagedAtaServer()
{
	if (!ata_paged_server_) return {};
	const Error error = ata_paged_server_->Stop();
	ata_paged_server_.reset();
	return error;
}

void NativeHardware::ForgetAtaDisk()
{
	(void)StopPagedAtaServer();
	ata_delta_file_.reset();
	ata_delta_ = {};
	ata_identity_ = {};
	ata_size_ = 0;
	ata_ready_ = false;
	ata_flushed_ = false;
}

// A home computer's ATA disk unit (unit 1 of fes.computer 1.1), first in the
// list, on both boards.
void NativeHardware::ReportAtaDisk(std::vector<MediaUnitCapability>* units) const
{
	const auto* driver = ActiveFesGpDriver();
	if (driver == nullptr || !driver->home_computer() || !driver->AtaDiskCapable()) return;
	MediaUnitCapability unit;
	unit.unit = generated::FesComputerAtaDiskUnit;
	unit.interface = {generated::FesComputerInterfaceMediaAtaDiskID, 1, 0};
	unit.min_bytes = generated::FesComputerAtaDiskMinBytes;
	unit.max_bytes = driver->AtaDiskMaxBytes();
	unit.chunk_bytes = generated::FesComputerAtaDiskChunkBytes;
	unit.state = ata_ready_ ? MediaUnitState::ready : MediaUnitState::empty;
	unit.saveable = false;
	if (ata_delta_file_) {
		unit.persistence_mode = "persistent"; unit.game_id = ata_identity_.game_id;
		unit.base_media_id = ata_identity_.base_media_id; unit.revision = ata_delta_.revision;
	}
	units->insert(units->begin(), unit);
}

void NativeHardware::ReportPc386Floppies(std::vector<MediaUnitCapability>* units) const
{
	const auto* driver = ActiveFesGpDriver();
	if (driver == nullptr || !driver->home_computer() || !driver->PcFloppyCapable()) return;
	for (std::uint8_t number = generated::FesComputerPcFloppyUnitA;
		 number <= generated::FesComputerPcFloppyUnitB; ++number) {
		const Pc386Floppy& drive = floppies_[number - 1];
		MediaUnitCapability unit;
		unit.unit = number;
		unit.interface = {generated::FesComputerInterfaceMediaPcFloppyID,
			generated::FesComputerInterfaceMediaPcFloppyMajor,
			generated::FesComputerInterfaceMediaPcFloppyMinor};
		// Raw tracks are the declared interface's business: the limits stay an
		// ADF's, which older software knows.
		unit.min_bytes = driver->PcFloppyAdf() ? kAdfFloppyBytes : generated::FesComputerPcFloppyMinBytes;
		unit.max_bytes = driver->PcFloppyAdf() ? kAdfFloppyBytes : generated::FesComputerPcFloppyMaxBytes;
		unit.chunk_bytes = generated::FesComputerPcFloppySectorBytes;
		unit.state = drive.loaded ? MediaUnitState::ready : MediaUnitState::empty;
		unit.saveable = false;
		if (drive.file) {
			unit.persistence_mode = "persistent";
			unit.game_id = drive.identity.game_id;
			unit.base_media_id = drive.identity.base_media_id;
			unit.revision = drive.durable.revision;
		}
		units->push_back(unit);
	}
}

// The durable library disk's binding, on the unit that holds it.
void NativeHardware::ReportDurableMedia(std::vector<MediaUnitCapability>* units) const
{
    if (!media_data_file_) return;
    for (auto& unit : *units) {
        if (unit.unit == durable_media_.identity.unit) {
            unit.persistence_mode="persistent"; unit.game_id=durable_media_.identity.game_id;
            unit.base_media_id=durable_media_.identity.base_media_id; unit.revision=durable_media_.revision;
        }
    }
}

void NativeHardware::ForgetMediaData()
{
    cartridge_backup_.reset();
    cartridge_record_ = {};
    cartridge_sync_pending_ = false;
    save_memory_ = false;
    media_data_file_.reset(); media_snapshot_.clear(); durable_media_={}; media_base_size_=0; media_data_flushed_=false;
    media_image_uncertain_=false;
}
Error NativeHardware::FlushMediaSave()
{
    if (!media_data_file_ || media_data_flushed_) return {};
    auto* driver=ActiveFesGpDriver();
    if(!driver) return {ErrorCode::save_failed,"active media snapshot unavailable","media_data"};
    const auto deadline=Deadline(clock_,timeouts_.media_io_ms);
    Error error;
    if(media_snapshot_.empty()) error=driver->CaptureMedia(durable_media_.identity.unit,clock_,deadline,&media_snapshot_);
    if(error.ok() && media_snapshot_.size()!=media_base_size_)
        error={ErrorCode::save_failed,"incomplete media snapshot","media_data"};
    if(error.ok()) {
        MediaDiskRecord current; error=media_data_file_->Read(&current);
        if(error.ok() && current.revision!=durable_media_.revision && current.bytes!=media_snapshot_)
            error={ErrorCode::stale_revision,"media-data revision changed","media_data"};
        if(error.ok()) {
            MediaDiskRecord snapshot=durable_media_; snapshot.bytes=media_snapshot_;
            error=media_data_file_->Persist(snapshot,current.revision,&durable_media_);
            if(!error.ok() && error.code==ErrorCode::save_failed) {
                // A rename can succeed before directory sync fails. Retain
                // that exact visible revision as ours while still reporting
                // uncertain durability. After Resume, new guest writes can
                // checkpoint against it instead of appearing concurrent.
                MediaDiskRecord visible;
                if(media_data_file_->Read(&visible).ok() && visible.bytes==media_snapshot_)
                    durable_media_=std::move(visible);
            }
        }
    }
    if(error.ok()) error=driver->MarkMediaSaved(durable_media_.identity.unit,deadline);
    if(!error.ok()) { error.code=ErrorCode::save_failed; return WithPhase(error,"media_data"); }
    media_data_flushed_=true; return {};
}
Error NativeHardware::InsertLibraryComputerMedia(std::uint8_t unit,const std::string& path,
    std::uint32_t size,const std::string& root,const MediaDataBinding& binding)
{
    if(binding.unit==unit && Pc386FloppyDriver(unit)) return InsertPc386Floppy(unit,path,size,root,binding);
    auto* driver=ActiveFesGpDriver();
    const bool pcxt = active_context_.descriptor &&
        DeclaresMachineInterface(*active_context_.descriptor, generated::FesComputerInterfaceMediaPcxtFloppyID);
    const bool c64 = active_context_.descriptor &&
        DeclaresMachineInterface(*active_context_.descriptor, generated::FesComputerInterfaceMediaC64DiskID);
    const MediaDataLayout layout = c64 ? MediaDataLayout::c64_disk : pcxt ? MediaDataLayout::pcxt_floppy : MediaDataLayout::atari_st;
    if(!driver || !active_context_.descriptor || unit!=0 || binding.unit!=unit ||
        (c64 ? size != generated::FesComputerC64DiskBytes : pcxt ? size != generated::FesComputerPcxtFloppyBytes : !AtariStSizeAdmitted(size,driver && driver->MediaGeometryCapable(unit))))
        return {ErrorCode::unsupported_interface,"library disk unit is unavailable","request"};
    MediaDataIdentity identity{active_context_.descriptor->core.id,binding.game_id,binding.base_media_id,unit};
    if(!ValidMediaDataIdentity(identity)) return {ErrorCode::invalid_request,"invalid library disk binding","request"};
    const auto deadline=Deadline(clock_,timeouts_.media_io_ms);
    ComputerMediaSnapshot base; Error error=base.Prepare(path,size,size,clock_,deadline);
    if(!error.ok()) return WithPhase(error,"request");
    Sha256 source; std::array<std::uint8_t,512> bytes{};
    for(std::uint32_t offset=0;offset<size && error.ok();offset+=bytes.size()) {
        const auto count = std::min<std::size_t>(bytes.size(), size - offset);
        error=base.Read(offset,bytes.data(),count,clock_,deadline);
        if(error.ok() && !c64 && !pcxt && offset==0 && !AtariStBaseBpbValid(bytes.data(),bytes.size(),size))
            return {ErrorCode::invalid_request,"Atari ST base BPB disagrees with geometry","request"};
        if(error.ok()) source.Update(bytes.data(),count);
    }
    if(!error.ok()) return WithPhase(error,"request");
    if(Sha256Hex(source.Final())!=binding.base_media_id)
        return {ErrorCode::invalid_request,"library disk source digest mismatch","request"};
    std::unique_ptr<MediaDataFile> incoming;
    error=MediaDataFile::Open(root,identity,&incoming);
    MediaDiskRecord record;
    if(error.ok()) error=incoming->Read(&record);
    if(error.ok()) error=ExpectMediaDataLayout(&record,layout);
    if(!error.ok()) return WithPhase(error,"request");
    if(!record.bytes.empty() && record.bytes.size()!=size)
        return {ErrorCode::incompatible_data,"saved disk geometry differs from immutable base","request"};
    if(!driver->MediaWriteCapable(unit)) {
        if(record.revision!="absent") return {ErrorCode::incompatible_data,"library disk requires writable media contract","media_data"};
        return InsertComputerMedia(unit,path,size);
    }
    error=incoming->CheckWritable();
    if(!error.ok()) return WithPhase(error,"request");
    error=FlushMediaSave();
    if(!error.ok()) return error;
    // Outgoing and incoming disk can be the same namespace. Restore the
    // freshly published bytes, never the earlier preflight record.
    error=incoming->Read(&record);
    if(error.ok()) error=ExpectMediaDataLayout(&record,layout);
    // Capture and insertion are separately bounded media phases. The old
    // image stays Frozen/Saved until the next Begin actually changes it.
    const auto insert_deadline=Deadline(clock_,timeouts_.media_io_ms);
    ComputerMediaSnapshot restored;
    if(error.ok() && !record.bytes.empty() && record.bytes.size()!=size)
        error={ErrorCode::incompatible_data,"saved disk geometry differs from immutable base","request"};
    if(error.ok() && !record.bytes.empty()) error=restored.PrepareBytes(record.bytes,clock_,insert_deadline);
    if(!error.ok()) {
        if(media_data_file_) { error.code=ErrorCode::save_failed;return WithPhase(error,"media_data"); }
        return WithPhase(error,"request");
    }
    error=driver->InsertMedia(unit,record.bytes.empty()?base:restored,clock_,insert_deadline,timeouts_.core_io_ms);
    if(!error.ok()) {
        for(const auto& state:driver->media_units())
            if(state.unit==unit && state.state==MediaUnitState::empty) ForgetMediaData();
        if(media_data_file_) {
            media_image_uncertain_=true;
            return {ErrorCode::save_failed,error.message,"media_data"};
        }
        return error;
    }
    media_data_file_=std::move(incoming); durable_media_=std::move(record); media_base_size_=size;
    media_snapshot_.clear(); media_data_flushed_=false; media_image_uncertain_=false;
    return {};
}

namespace {
// The formats fes.media.pc-floppy admits, and which of pc386's drives reads
// each: A: is a 3.5" 1.44M drive, B: a 5.25" 1.2M one (docs/design/
// pc386-removable-media.md, D11). A machine that declares
// fes.media.pc-floppy-adf reads Amiga disks in both drives and nothing else,
// and with fes.media.pc-floppy-tracks images of raw tracks too.
struct Pc386FloppyFormat { std::uint32_t bytes; std::uint16_t cylinders, heads, sectors; std::uint8_t drives; };
constexpr std::uint8_t kDriveA = 1, kDriveB = 2, kDrivesAdf = 4, kDrivesTracks = 8;
const Pc386FloppyFormat kPc386FloppyFormats[] = {
	{163840, 40, 1, 8, kDriveB}, {184320, 40, 1, 9, kDriveB}, {327680, 40, 2, 8, kDriveB},
	{368640, 40, 2, 9, kDriveB}, {737280, 80, 2, 9, kDriveA}, {901120, 80, 2, 11, kDrivesAdf}, {1228800, 80, 2, 15, kDriveB},
	{1474560, 80, 2, 18, kDriveA}, {1720320, 80, 2, 21, kDriveA}, {2752512, 84, 2, 32, kDrivesTracks},
	{2949120, 80, 2, 36, 0}};
// The format of an image this machine's drive reads, or none.
const Pc386FloppyFormat* Pc386FloppyFormatFor(std::uint32_t bytes, std::uint8_t unit, bool adf, bool tracks) {
	const std::uint8_t drive = adf ? kDrivesAdf | (tracks ? kDrivesTracks : 0) :
		unit == generated::FesComputerPcFloppyUnitA ? kDriveA : kDriveB;
	for (const auto& format : kPc386FloppyFormats)
		if (format.bytes == bytes && (format.drives & drive)) return &format;
	return nullptr;
}
std::uint64_t Pc386FloppyWindowOffset(std::uint8_t unit) {
	return generated::FesComputerPcFloppyWindowOffset +
		std::uint64_t(unit - generated::FesComputerPcFloppyUnitA) * generated::FesComputerPcFloppyWindowStride;
}
std::uint32_t Crc32(const std::vector<unsigned char>& bytes) {
	std::uint32_t crc = 0xffffffffu;
	for (unsigned char byte : bytes) {
		crc ^= byte;
		for (unsigned bit = 0; bit < 8; ++bit) crc = (crc >> 1) ^ ((crc & 1u) ? 0xedb88320u : 0u);
	}
	return crc ^ 0xffffffffu;
}

bool FloppyStateRejected(const Error& error) {
	return error.code == ErrorCode::io_failed &&
		error.message == "FES GP command rejected with response " +
			std::to_string(generated::FesComputerErrorInvalidState);
}
} // namespace

FesGpCoreDriver* NativeHardware::Pc386FloppyDriver(std::uint8_t unit)
{
	auto* driver = ActiveFesGpDriver();
	if (!driver || !driver->PcFloppyCapable() || !disk_window_ || !active_context_.descriptor ||
		(unit != generated::FesComputerPcFloppyUnitA && unit != generated::FesComputerPcFloppyUnitB))
		return nullptr;
	return driver;
}

Error NativeHardware::InsertPc386ReadOnlyFloppy(std::uint8_t unit, const std::string& path,
	std::uint32_t size)
{
	FesGpCoreDriver* driver = Pc386FloppyDriver(unit);
	if (!driver) return {ErrorCode::unsupported_interface, "floppy drive is unavailable", "request"};
	const Pc386FloppyFormat* format = Pc386FloppyFormatFor(size, unit, driver->PcFloppyAdf(), driver->PcFloppyTracks());
	if (!format)
		return {ErrorCode::invalid_request, "that drive cannot read a disk of this size", "request"};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	ComputerMediaSnapshot snapshot;
	Error error = snapshot.Prepare(path, size, size, clock_, deadline);
	if (!error.ok()) return WithPhase(error, "request");
	if (snapshot.size() != size)
		return {ErrorCode::invalid_request, "media size does not match request", "request"};
	std::vector<unsigned char> image(size);
	for (std::uint32_t offset = 0; offset < size && error.ok(); offset += 512)
		error = snapshot.Read(offset, image.data() + offset, 512, clock_, deadline);
	if (!error.ok()) return WithPhase(error, "request");
	if (floppies_[unit - 1].loaded) {
		error = EjectPc386Floppy(unit);
		if (!error.ok()) return error;
	}
	error = driver->FloppyControl(unit, generated::FesComputerDiskControlPrepare, deadline);
	if (error.ok()) {
		const std::size_t mapped = (std::size_t(size) + 4095u) & ~std::size_t(4095u);
		error = disk_window_->Access(Pc386FloppyWindowOffset(unit), mapped,
			[&](unsigned char* window) { std::memcpy(window, image.data(), size); return Error{}; });
	}
	if (error.ok()) {
		error = driver->CommitFloppy(unit, size / 512, format->cylinders, format->heads, format->sectors,
			Crc32(image), true, deadline);
	}
	if (!error.ok()) {
		const Error original = error;
		driver->FloppyControl(unit, generated::FesComputerDiskControlEject,
			Deadline(clock_, timeouts_.media_io_ms));
		return original;
	}
	Pc386Floppy& drive = floppies_[unit - 1];
	drive = Pc386Floppy{};
	drive.loaded = true;
	drive.write_protected = true;
	drive.size = size;
	return {};
}

Error NativeHardware::PreparePc386Floppies(AdmittedCorePackage* package,
	const std::vector<InitialComputerMedia>& floppies)
{
	auto admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted floppy request", "admission"};
	const CoreDescriptor& descriptor = admitted->opened_.descriptor;
	bool declared = false;
	for (const auto& interface : descriptor.interfaces)
		declared |= interface.id == generated::FesComputerInterfaceMediaPcFloppyID && interface.required &&
			interface.major == generated::FesComputerInterfaceMediaPcFloppyMajor;
	if (!declared || descriptor.abi.id != generated::FesComputerABIID)
		return {ErrorCode::unsupported_interface, "package has no pc386 floppy drives", "admission"};
	if (floppies.size() > 2 || (floppies.size() == 2 && floppies[0].binding.unit == floppies[1].binding.unit))
		return {ErrorCode::invalid_request, "one launch disk per drive", "admission"};
	if (floppies.size() == 2 && !floppies[0].binding.write_protected && !floppies[1].binding.write_protected &&
		floppies[0].binding.base_media_id == floppies[1].binding.base_media_id)
		return {ErrorCode::invalid_request, "one drive may write a disk", "admission"};
	for (const auto& floppy : floppies) {
		const std::uint8_t unit = floppy.binding.unit;
		if ((unit != generated::FesComputerPcFloppyUnitA && unit != generated::FesComputerPcFloppyUnitB) ||
			!Pc386FloppyFormatFor(floppy.size, unit, De25Declares(descriptor, kDe25PcFloppyAdfInterfaceID),
				De25Declares(descriptor, kDe25PcFloppyTracksInterfaceID)))
			return {ErrorCode::invalid_request, "that drive cannot read a disk of this size", "admission"};
		const MediaDataIdentity identity{descriptor.core.id, floppy.binding.game_id, floppy.binding.base_media_id,
			kPc386FloppyNamespaceUnit};
		if (!ValidMediaDataIdentity(identity))
			return {ErrorCode::invalid_request, "invalid floppy binding", "admission"};
		// Before programming, so a bad disk never costs the running core:
		// the image read and its digest checked, a writable disk's record
		// read and its namespace writable. The held insert does it again.
		std::vector<unsigned char> image;
		Error error = ReadPc386FloppyImage(floppy.path, floppy.size, floppy.binding.base_media_id, "admission", &image);
		if (error.ok() && !floppy.binding.write_protected) {
			std::unique_ptr<MediaDataFile> file;
			MediaDiskRecord record;
			error = MediaDataFile::Open(floppy.data_root, identity, &file);
			if (error.ok()) error = file->Read(&record);
			if (error.ok()) error = ExpectMediaDataLayout(&record, MediaDataLayout::pc386_floppy);
			if (error.ok() && !record.bytes.empty() && record.bytes.size() != floppy.size)
				error = {ErrorCode::incompatible_data, "saved floppy differs in size from its base", "admission"};
			if (error.ok()) error = file->CheckWritable();
		}
		if (!error.ok()) return WithPhase(error, "admission");
	}
	admitted->launch_floppies_ = floppies;
	return {};
}

// The whole image read, and its SHA-256 checked against the binding's base.
Error NativeHardware::ReadPc386FloppyImage(const std::string& path, std::uint32_t size,
	const std::string& base_media_id, const char* phase, std::vector<unsigned char>* image)
{
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	ComputerMediaSnapshot base;
	Error error = base.Prepare(path, size, size, clock_, deadline);
	image->assign(size, 0);
	Sha256 source;
	for (std::uint32_t offset = 0; offset < size && error.ok(); offset += 512) {
		error = base.Read(offset, image->data() + offset, 512, clock_, deadline);
		if (error.ok()) source.Update(image->data() + offset, 512);
	}
	if (!error.ok()) return WithPhase(error, phase);
	if (Sha256Hex(source.Final()) != base_media_id)
		return {ErrorCode::invalid_request, "floppy source digest mismatch", phase};
	return {};
}

// A disk into drive A: (unit 1) or B: (unit 2), held or running: the old disk
// saved and ejected first, then Prepare, the image written through the window,
// DiskCommit with its CRC, and ready. A writable disk restores its saved image.
Error NativeHardware::InsertPc386Floppy(std::uint8_t unit, const std::string& path, std::uint32_t size,
	const std::string& root, const MediaDataBinding& binding)
{
	FesGpCoreDriver* driver = Pc386FloppyDriver(unit);
	if (!driver) return {ErrorCode::unsupported_interface, "floppy drive is unavailable", "request"};
	const Pc386FloppyFormat* format = Pc386FloppyFormatFor(size, unit, driver->PcFloppyAdf(), driver->PcFloppyTracks());
	if (!format)
		return {ErrorCode::invalid_request, "that drive cannot read a disk of this size", "request"};
	MediaDataIdentity identity{active_context_.descriptor->core.id, binding.game_id, binding.base_media_id,
		kPc386FloppyNamespaceUnit};
	if (!ValidMediaDataIdentity(identity)) return {ErrorCode::invalid_request, "invalid floppy binding", "request"};
	// An Amiga disk fits both drives, but its record has one writer.
	const Pc386Floppy& other = floppies_[unit == generated::FesComputerPcFloppyUnitA ? 1 : 0];
	if (!binding.write_protected && other.loaded && other.file &&
		other.identity.game_id == identity.game_id && other.identity.base_media_id == identity.base_media_id)
		return {ErrorCode::invalid_request, "that disk is already in the other drive", "request"};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	std::vector<unsigned char> image;
	Error error = ReadPc386FloppyImage(path, size, binding.base_media_id, "request", &image);
	if (!error.ok()) return error;
	std::unique_ptr<MediaDataFile> file;
	MediaDiskRecord record;
	record.identity = identity;
	record.layout = MediaDataLayout::pc386_floppy;
	const auto check_record = [&]() {
		Error checked = file->Read(&record);
		if (checked.ok()) checked = ExpectMediaDataLayout(&record, MediaDataLayout::pc386_floppy);
		if (checked.ok() && !record.bytes.empty() && record.bytes.size() != size)
			checked = {ErrorCode::incompatible_data, "saved floppy differs in size from its base"};
		return checked;
	};
	const auto incoming_error = [](Error error, const char* phase) {
		// Record I/O for the incoming disk has no outgoing save to resume.
		if (error.code == ErrorCode::save_failed) error.code = ErrorCode::io_failed;
		error.phase = phase;
		return error;
	};
	// A write-protected disk reads its base and binds no record (one writer).
	if (!binding.write_protected) {
		error = MediaDataFile::Open(root, identity, &file);
		if (error.ok()) error = check_record();
		if (error.ok()) error = file->CheckWritable();
		if (!error.ok()) return incoming_error(error, "request");
	}
	// The disk in the drive goes out first, saved. It may be this same
	// disk, so the record is read again after: the freshly published bytes.
	if (floppies_[unit - 1].loaded) {
		error = EjectPc386Floppy(unit);
		if (!error.ok()) return error;
		if (file) error = check_record();
		if (!error.ok()) return incoming_error(error, "media_data");
	}
	if (file && !record.bytes.empty()) image = record.bytes;
	error = driver->FloppyControl(unit, generated::FesComputerDiskControlPrepare, deadline);
	if (error.ok()) {
		const std::size_t mapped = (std::size_t(size) + 4095u) & ~std::size_t(4095u);
		error = disk_window_->Access(Pc386FloppyWindowOffset(unit), mapped,
			[&](unsigned char* window) { std::memcpy(window, image.data(), size); return Error{}; });
	}
	if (error.ok())
		error = driver->CommitFloppy(unit, size / 512, format->cylinders, format->heads, format->sectors,
			Crc32(image), binding.write_protected, deadline);
	if (!error.ok()) {
		// Prepare may have been accepted even when its reply, a later transfer,
		// or the commit verification poll failed. Leave no possibly committed
		// disk in a drive that has no runtime binding.
		const Error original = error;
		driver->FloppyControl(unit, generated::FesComputerDiskControlEject,
			Deadline(clock_, timeouts_.media_io_ms));
		return original;
	}
	Pc386Floppy& drive = floppies_[unit - 1];
	drive.loaded = true;
	drive.write_protected = binding.write_protected;
	drive.size = size;
	drive.identity = identity;
	drive.file = std::move(file);
	drive.durable = std::move(record);
	return {};
}

// A writable disk: Freeze; if dirty, the image read from the window and
// published; Saved. The drive stays frozen until RestoreInput resumes it or
// Eject takes the disk out. A write-protected disk has nothing to save.
Error NativeHardware::SavePc386Floppy(FesGpCoreDriver& driver, std::uint8_t unit, std::uint64_t deadline)
{
	Pc386Floppy& drive = floppies_[unit - 1];
	if (!drive.loaded || drive.write_protected || !drive.file || drive.flushed) return {};
	Error error = driver.FloppyControl(unit, generated::FesComputerDiskControlFreeze, deadline);
	std::uint16_t flags = 0;
	if (error.ok()) error = driver.ReadFloppyFlags(unit, deadline, &flags);
	if (error.ok() && (flags & generated::FesComputerDiskFlagDirtyMask)) {
		std::vector<unsigned char> bytes(drive.size);
		const std::size_t mapped = (std::size_t(drive.size) + 4095u) & ~std::size_t(4095u);
		error = disk_window_->Access(Pc386FloppyWindowOffset(unit), mapped,
			[&](unsigned char* window) { std::memcpy(bytes.data(), window, drive.size); return Error{}; });
		MediaDiskRecord current;
		if (error.ok()) error = drive.file->Read(&current);
		if (error.ok() && current.revision != drive.durable.revision && current.bytes != bytes)
			error = {ErrorCode::stale_revision, "floppy record changed elsewhere", "media_data"};
		if (error.ok()) {
			MediaDiskRecord snapshot = drive.durable;
			snapshot.bytes = std::move(bytes);
			error = drive.file->Persist(snapshot, current.revision, &drive.durable);
		}
	}
	if (error.ok()) error = driver.FloppyControl(unit, generated::FesComputerDiskControlSaved, deadline);
	if (!error.ok()) {
		error.code = ErrorCode::save_failed;
		return WithPhase(error, "media_data");
	}
	drive.flushed = true;
	return {};
}

Error NativeHardware::EjectPc386Floppy(std::uint8_t unit)
{
	FesGpCoreDriver* driver = Pc386FloppyDriver(unit);
	if (!driver) return {ErrorCode::unsupported_interface, "floppy drive is unavailable", "request"};
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	// A failed save returns save_failed; the runtime's recovery resumes
	// every loaded writable drive, so the disk stays in and running.
	Error error = SavePc386Floppy(*driver, unit, deadline);
	if (!error.ok()) return error;
	error = driver->FloppyControl(unit, generated::FesComputerDiskControlEject, deadline);
	if (!error.ok()) {
		const Error eject_error = error;
		// An accepted Eject empties the RTL drive before its acknowledgement
		// waits for the FDC to drain. Freeze is a state probe: it succeeds only
		// for a READY disk. On an empty drive it is rejected; read the flags
		// after that acknowledged state response before dropping our binding.
		const std::uint64_t probe_deadline = Deadline(clock_, timeouts_.core_io_ms);
		const Error state_probe = driver->FloppyControl(unit, generated::FesComputerDiskControlFreeze,
			probe_deadline);
		std::uint16_t flags = 0;
		const Error flags_error = driver->ReadFloppyFlags(unit, probe_deadline, &flags);
		if (FloppyStateRejected(state_probe) && flags_error.ok() && flags == 0) {
			floppies_[unit - 1] = Pc386Floppy{};
			return {};
		}
		// A writable drive is still frozen from the save, and the controller's
		// fence is shared by both drives: report it as a save failure so the
		// same recovery resumes it and the disk stays in.
		const Pc386Floppy& drive = floppies_[unit - 1];
		if (drive.write_protected || !drive.file) {
			// The probe freezes a still-ready write-protected disk. Restore its
			// live state because this error path has no writable-save recovery.
			driver->FloppyControl(unit, generated::FesComputerDiskControlResume,
				Deadline(clock_, timeouts_.core_io_ms));
			return eject_error;
		}
		error = eject_error;
		error.code = ErrorCode::save_failed;
		return WithPhase(error, "media_data");
	}
	floppies_[unit - 1] = Pc386Floppy{};
	return {};
}

Error NativeHardware::FlushPc386FloppySaves()
{
	for (std::uint8_t unit = generated::FesComputerPcFloppyUnitA; unit <= generated::FesComputerPcFloppyUnitB; ++unit) {
		if (!floppies_[unit - 1].loaded) continue;
		FesGpCoreDriver* driver = Pc386FloppyDriver(unit);
		if (!driver) return {ErrorCode::save_failed, "active floppy cannot be saved", "media_data"};
		const Error error = SavePc386Floppy(*driver, unit, Deadline(clock_, timeouts_.media_io_ms));
		if (!error.ok()) return error;
	}
	return {};
}

void NativeHardware::ForgetPc386Floppies()
{
	for (auto& drive : floppies_) drive = Pc386Floppy{};
}

FesGpCoreDriver* NativeHardware::Pc386CdDriver()
{
	FesGpCoreDriver* driver = ActiveFesGpDriver();
	return (driver && driver->home_computer() && driver->AtapiCdCapable()) ? driver : nullptr;
}

void NativeHardware::ReportPc386Cd(std::vector<MediaUnitCapability>* units) const
{
	const auto* driver = ActiveFesGpDriver();
	if (driver == nullptr || !driver->home_computer() || !driver->AtapiCdCapable()) return;
	MediaUnitCapability unit;
	unit.unit = generated::FesComputerAtapiCdUnit;
	unit.interface = {generated::FesComputerInterfaceMediaAtapiCdID,
		generated::FesComputerInterfaceMediaAtapiCdMajor,
		generated::FesComputerInterfaceMediaAtapiCdMinor};
	unit.min_bytes = generated::FesComputerAtapiCdMinBytes;
	unit.max_bytes = generated::FesComputerAtapiCdMaxBytes;
	unit.chunk_bytes = generated::FesComputerAtapiCdSectorBytes;
	unit.state = (cd_service_ && cd_service_->HasDisc()) ? MediaUnitState::ready : MediaUnitState::empty;
	unit.saveable = false;
	units->push_back(unit);
}

void NativeHardware::StopAtapiCdService()
{
	if (cd_service_) {
		cd_service_->Stop();
		cd_service_.reset();
	}
	cd_base_media_id_.clear();
}

void NativeHardware::StopMpu401Service()
{
	if (mpu401_service_) {
		mpu401_service_->Stop();
		mpu401_service_.reset();
	}
}

void NativeHardware::StopSerialService()
{
	if (serial_service_) {
		serial_service_->Stop();
		serial_service_.reset();
	}
}

void NativeHardware::StopNetService()
{
	if (net_service_) {
		net_service_->Stop();
		net_service_.reset();
	}
}

Error StartMpu401WithSink(DiskWindow* disk_window, LogSink& log,
	std::unique_ptr<Mpu401Service>& mpu401_service, const Pc386MidiConfig& midi,
	std::unique_ptr<Mpu401Sink> prepared_sink)
{
	if (mpu401_service) {
		mpu401_service->Stop();
		mpu401_service.reset();
	}
	if (!disk_window) {
		return {ErrorCode::unsupported_interface, "MPU-401 window is unavailable", "input"};
	}
	std::unique_ptr<Mpu401Sink> sink = std::move(prepared_sink);
	if (midi.enabled && !sink) {
		std::string sf_error;
		if (!midi.soundfont_path.empty()) {
			sink = TsfMpu401Sink::LoadFromFile(midi.soundfont_path, &sf_error);
			if (!sink) {
				return {ErrorCode::invalid_request,
					"load SoundFont: " + (sf_error.empty() ? midi.soundfont_path : sf_error), "input"};
			}
		} else {
			const std::string discovered = TsfMpu401Sink::DiscoverDefaultSoundFont();
			if (!discovered.empty()) {
				sink = TsfMpu401Sink::LoadFromFile(discovered, &sf_error);
				if (!sink) {
					log.Write({"load_core", "pc386", "fes.pc386", "mpu401_soundfont",
						{ErrorCode::invalid_request, "auto-discovered SoundFont failed: " + sf_error, "input"}});
				}
			}
		}
	}
	std::unique_ptr<Mpu401Service> service(new Mpu401Service);
	Error error = service->Start(disk_window, std::move(sink));
	if (!error.ok()) {
		return error;
	}
	mpu401_service = std::move(service);
	return {};
}

Error NativeHardware::PreparePc386Midi(AdmittedCorePackage* package, const Pc386MidiConfig& midi)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted package", "admission"};
	const CoreDescriptor& descriptor = admitted->opened_.descriptor;
	const bool declared = std::any_of(descriptor.interfaces.begin(), descriptor.interfaces.end(),
		[](const CoreInterface& i) {
			return i.id == generated::FesComputerInterfacePc386MachineID && i.required && i.major == 1 && i.minor == 0;
		});
	if (!declared)
		return {ErrorCode::unsupported_interface, "package declares no pc386 machine", "admission"};
	std::unique_ptr<Mpu401Sink> prepared;
	if (midi.enabled && !midi.soundfont_path.empty()) {
		std::string sf_error;
		prepared = TsfMpu401Sink::LoadFromFile(midi.soundfont_path, &sf_error);
		if (!prepared) {
			return {ErrorCode::invalid_request,
				"load SoundFont: " + (sf_error.empty() ? midi.soundfont_path : sf_error), "admission"};
		}
	}
	admitted->launch_midi_ = midi;
	admitted->launch_midi_sink_ = std::move(prepared);
	return {};
}

Error NativeHardware::PreparePc386Serial(AdmittedCorePackage* package, const Pc386SerialConfig& serial)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted package", "admission"};
	std::string err;
	if (!ValidatePc386SerialConfig(serial, &err))
		return {ErrorCode::invalid_request, err, "admission"};
	if (serial.mode != "off" && !DeclaresOptionalInterface(admitted->opened_.descriptor, kPc386SerialInterfaceID, 1))
		return {ErrorCode::unsupported_interface, "package declares no pc386 serial bridge", "admission"};
	admitted->launch_serial_ = serial;
	return {};
}

Error NativeHardware::StartPc386Mpu401(const Pc386MidiConfig& midi)
{
	return StartMpu401WithSink(disk_window_, log_, mpu401_service_, midi, nullptr);
}

namespace {
constexpr char kPc386NetInterfaceID[] = "fes.fabric.pc386-net";
bool DeclaresPc386NetInterface(const CoreDescriptor& descriptor)
{
	return std::any_of(descriptor.interfaces.begin(), descriptor.interfaces.end(),
		[](const CoreInterface& i) { return i.id == kPc386NetInterfaceID && i.major == 1; });
}
} // namespace

Error NativeHardware::PreparePc386Net(AdmittedCorePackage* package, const Pc386NetConfig& net)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted package", "admission"};
	std::string err;
	if (!ValidatePc386NetConfig(net, &err)) {
		return {ErrorCode::invalid_request, err, "admission"};
	}
	if (!net.mode.empty() && net.mode != "off" && !DeclaresPc386NetInterface(admitted->opened_.descriptor)) {
		return {ErrorCode::unsupported_interface, "package declares no fes.fabric.pc386-net 1.x", "admission"};
	}
	admitted->launch_net_ = net;
	return {};
}

void NativeHardware::ForgetPc386Cd()
{
	StopAtapiCdService();
	prepared_cd_disc_.reset();
	prepared_cd_base_media_id_.clear();
}

namespace {
using SaveMemoryBeat = std::array<unsigned char, 16>;

std::uint32_t LittleEndian32(const unsigned char* bytes)
{
	return bytes[0] | bytes[1] << 8 | bytes[2] << 16 | std::uint32_t(bytes[3]) << 24;
}

// Page-aligned access to [offset, offset + bytes) of the save-memory region.
Error AccessSaveMemory(DiskWindow& window, std::uint32_t offset, std::size_t bytes,
	const std::function<void(unsigned char*)>& use)
{
	const std::size_t mapped = (bytes + 4095u) & ~std::size_t(4095u);
	return window.Access(generated::FesDe25SaveMemoryWindowOffset + offset, mapped,
		[&](unsigned char* region) { use(region); return Error{}; });
}

// The value of one control record, or 0 before the core has written it.
Error ReadSaveMemoryControl(DiskWindow& window, std::uint32_t offset, std::uint32_t* value)
{
	SaveMemoryBeat beat{};
	const Error error = AccessSaveMemory(window, 0, 4096,
		[&](unsigned char* page) { std::memcpy(beat.data(), page + offset, beat.size()); });
	*value = LittleEndian32(beat.data()) == generated::FesDe25SaveMemoryMagic ?
		LittleEndian32(beat.data() + 4) : 0;
	return error;
}

// Waits for the core to write one of its control records.
Error WaitSaveMemoryControl(DiskWindow& window, std::uint32_t offset, const Clock& clock,
	std::uint64_t deadline, std::uint32_t* value)
{
	for (;;) {
		const Error error = ReadSaveMemoryControl(window, offset, value);
		if (!error.ok() || *value != 0) return error;
		if (clock.NowMs() >= deadline)
			return {ErrorCode::io_failed, "the core's save memory did not answer", "media_data"};
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
}
} // namespace

// The machine is held: its save memory gets the record's image, or stays as
// the core leaves it when the game has no record yet.
Error NativeHardware::RestoreSaveMemory(MediaDiskRecord* record)
{
	using namespace generated;
	const auto deadline = Deadline(clock_, timeouts_.core_io_ms);
	std::uint32_t size = 0;
	Error error = WaitSaveMemoryControl(*disk_window_, FesDe25SaveMemoryOfferOffset, clock_, deadline, &size);
	if (!error.ok()) return error;
	if (size > FesDe25SaveMemoryMaxBytes)
		return {ErrorCode::io_failed, "the core's save memory has an invalid size", "media_data"};
	const bool saved = !record->bytes.empty();
	if (saved && record->bytes.size() != size)
		return {ErrorCode::incompatible_data, "saved memory differs in size from the core's", "media_data"};
	if (saved) {
		error = AccessSaveMemory(*disk_window_, FesDe25SaveMemoryRestoreImageOffset, size,
			[&](unsigned char* image) { std::memcpy(image, record->bytes.data(), size); });
		if (!error.ok()) return error;
	}
	const std::uint32_t source = saved ? FesDe25SaveMemoryRestoreImage : FesDe25SaveMemoryRestoreBlank;
	SaveMemoryBeat beat{};
	for (unsigned at = 0; at < 4; ++at) {
		beat[at] = static_cast<unsigned char>(FesDe25SaveMemoryMagic >> 8 * at);
		beat[4 + at] = static_cast<unsigned char>(source >> 8 * at);
	}
	// The value goes last: the core acts on a record only when both are there.
	error = AccessSaveMemory(*disk_window_, 0, 4096, [&](unsigned char* page) {
		std::memcpy(page + FesDe25SaveMemoryRestoreOffset + 4, beat.data() + 4, 12);
		std::atomic_thread_fence(std::memory_order_seq_cst);
		std::memcpy(page + FesDe25SaveMemoryRestoreOffset, beat.data(), 4);
	});
	std::uint32_t ready = 0;
	if (error.ok())
		error = WaitSaveMemoryControl(*disk_window_, FesDe25SaveMemoryReadyOffset, clock_, deadline, &ready);
	if (error.ok() && ready != source)
		error = {ErrorCode::io_failed, "the core did not take the saved memory", "media_data"};
	return error;
}

// The last complete image the core published, or the bytes as they are when
// the machine has not written its save memory. The core keeps running.
Error NativeHardware::ReadSaveMemory(std::vector<unsigned char>* bytes, std::uint64_t deadline)
{
	using namespace generated;
	const auto failed = [](Error error) { error.code = ErrorCode::save_failed; return error; };
	std::uint32_t size = 0, before = 0, after = 0;
	Error error = ReadSaveMemoryControl(*disk_window_, FesDe25SaveMemoryHeadOffset, &before);
	if (error.ok() && before == 0) return {};
	if (error.ok()) error = ReadSaveMemoryControl(*disk_window_, FesDe25SaveMemoryOfferOffset, &size);
	if (!error.ok()) return failed(error);
	if (size == 0 || size > FesDe25SaveMemoryMaxBytes)
		return {ErrorCode::save_failed, "the core's save memory has an invalid size", "media_data"};
	std::vector<unsigned char> image(size);
	for (;; before = after) {
		error = AccessSaveMemory(*disk_window_,
			before & 1 ? FesDe25SaveMemoryOddImageOffset : FesDe25SaveMemoryEvenImageOffset, size,
			[&](unsigned char* area) { std::memcpy(image.data(), area, size); });
		if (error.ok()) error = ReadSaveMemoryControl(*disk_window_, FesDe25SaveMemoryHeadOffset, &after);
		if (!error.ok()) return failed(error);
		if (after == before) break;
		if (clock_.NowMs() >= deadline)
			return {ErrorCode::save_failed, "the save memory did not come to rest", "media_data"};
	}
	*bytes = std::move(image);
	return {};
}

Error NativeHardware::PreparePc386Cd(AdmittedCorePackage* package, const std::string& game_id,
	const Pc386CdImage& cd_image)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted package", "admission"};
	const CoreDescriptor& descriptor = admitted->opened_.descriptor;
	const bool declared = std::any_of(descriptor.interfaces.begin(), descriptor.interfaces.end(),
		[](const CoreInterface& i) {
			return i.id == generated::FesComputerInterfaceMediaAtapiCdID && i.required && i.major == 1 && i.minor == 0;
		});
	if (!declared)
		return {ErrorCode::unsupported_interface, "package declares no ATAPI CD-ROM", "admission"};
	if (!disk_window_)
		return {ErrorCode::unsupported_interface, "ATAPI CD window is unavailable", "admission"};
	if (cd_image.size < generated::FesComputerAtapiCdMinBytes ||
		cd_image.size > generated::FesComputerAtapiCdMaxBytes)
		return {ErrorCode::invalid_request, "CD image size is outside the unit limits", "admission"};
	std::unique_ptr<AtapiCdDisc> disc;
	std::string open_error;
	if (!AtapiCdDisc::OpenFile(cd_image.path, &disc, &open_error) || !disc) {
		return {ErrorCode::invalid_request,
			open_error.empty() ? "cannot open CD image" : open_error, "admission"};
	}
	const std::uint64_t disc_bytes =
		static_cast<std::uint64_t>(disc->total_sectors()) * generated::FesComputerAtapiCdSectorBytes;
	if (disc_bytes < generated::FesComputerAtapiCdMinBytes ||
		disc_bytes > generated::FesComputerAtapiCdMaxBytes)
		return {ErrorCode::invalid_request, "CD disc sector count is outside the unit limits", "admission"};
	const bool keeps_saves = De25Declares(descriptor, kDe25SaveMemoryInterfaceID);
	if (keeps_saves != !cd_image.data_root.empty())
		return {ErrorCode::invalid_request, keeps_saves ? "the launch names no root for the machine's saves" :
			"package declares no save memory", "admission"};
	if (keeps_saves) {
		const MediaDataIdentity identity{descriptor.core.id, game_id, cd_image.base_media_id, 0};
		std::unique_ptr<MediaDataFile> file;
		MediaDiskRecord record;
		Error error = MediaDataFile::Open(cd_image.data_root, identity, &file);
		if (error.ok()) error = file->Read(&record);
		if (error.ok()) error = ExpectMediaDataLayout(&record, MediaDataLayout::save_memory);
		if (error.ok()) error = file->CheckWritable();
		if (!error.ok()) return WithPhase(error, "admission");
		admitted->save_memory_file_ = std::move(file);
	}
	admitted->launch_cd_disc_ = std::move(disc);
	admitted->launch_cd_base_media_id_ = cd_image.base_media_id;
	return {};
}

Error NativeHardware::StartPc386Cd(FesGpCoreDriver& driver, std::unique_ptr<AtapiCdDisc> disc,
	const std::string& base_media_id)
{
	StopAtapiCdService();
	if (!disk_window_) {
		return disc ? Error{ErrorCode::unsupported_interface, "ATAPI CD window is unavailable", "input"} : Error{};
	}
	const bool has_disc = disc != nullptr;
	std::unique_ptr<AtapiCdService> service(new AtapiCdService);
	Error error = service->Start(disk_window_, std::move(disc));
	if (!error.ok()) return error;
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	if (has_disc) {
		error = driver.AtapiCdControl(generated::FesComputerDiskControlPrepare, deadline);
		if (error.ok()) error = driver.AtapiCdControl(generated::FesComputerDiskControlCommit, deadline);
	} else {
		error = driver.AtapiCdControl(generated::FesComputerDiskControlEject, deadline);
	}
	if (!error.ok()) {
		service->Stop();
		return error;
	}
	cd_service_ = std::move(service);
	cd_base_media_id_ = has_disc ? base_media_id : "";
	return {};
}

Error NativeHardware::InsertPc386Cd(const std::string& path, std::uint64_t size,
	const std::string& base_media_id)
{
	FesGpCoreDriver* driver = Pc386CdDriver();
	if (!driver) return {ErrorCode::unsupported_interface, "ATAPI CD-ROM is unavailable", "request"};
	if (!cd_service_ || !cd_service_->Running())
		return {ErrorCode::unsupported_interface, "ATAPI CD service is inactive", "request"};
	if (size < generated::FesComputerAtapiCdMinBytes || size > generated::FesComputerAtapiCdMaxBytes)
		return {ErrorCode::invalid_request, "CD size is outside the observed unit limits", "request"};
	if (cd_service_->IsLocked())
		return {ErrorCode::busy, "ATAPI CD tray is locked by the guest OS", "request"};

	std::unique_ptr<AtapiCdDisc> disc;
	std::string open_error;
	if (!AtapiCdDisc::OpenFile(path, &disc, &open_error) || !disc) {
		return {ErrorCode::invalid_request,
			open_error.empty() ? "cannot open CD image" : open_error, "request"};
	}
	const std::uint64_t disc_bytes =
		static_cast<std::uint64_t>(disc->total_sectors()) * generated::FesComputerAtapiCdSectorBytes;
	if (disc_bytes < generated::FesComputerAtapiCdMinBytes ||
		disc_bytes > generated::FesComputerAtapiCdMaxBytes)
		return {ErrorCode::invalid_request, "CD disc sector count is outside the unit limits", "request"};

	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	Error error = driver->AtapiCdControl(generated::FesComputerDiskControlPrepare, deadline);
	if (!error.ok()) return error;
	error = cd_service_->InsertDisc(std::move(disc), false);
	if (!error.ok()) {
		if (cd_service_->HasDisc()) {
			(void)driver->AtapiCdControl(generated::FesComputerDiskControlCommit,
				Deadline(clock_, timeouts_.core_io_ms));
		} else {
			(void)driver->AtapiCdControl(generated::FesComputerDiskControlEject,
				Deadline(clock_, timeouts_.core_io_ms));
			cd_base_media_id_.clear();
		}
		return error;
	}
	error = driver->AtapiCdControl(generated::FesComputerDiskControlCommit, deadline);
	if (!error.ok()) {
		(void)cd_service_->EjectDisc(true);
		(void)driver->AtapiCdControl(generated::FesComputerDiskControlEject,
			Deadline(clock_, timeouts_.core_io_ms));
		cd_base_media_id_.clear();
		return error;
	}
	cd_base_media_id_ = base_media_id;
	return {};
}

Error NativeHardware::EjectPc386Cd()
{
	FesGpCoreDriver* driver = Pc386CdDriver();
	if (!driver) return {ErrorCode::unsupported_interface, "ATAPI CD-ROM is unavailable", "request"};
	if (!cd_service_ || !cd_service_->Running())
		return {ErrorCode::unsupported_interface, "ATAPI CD service is inactive", "request"};
	// Perform the lock check and disc detachment inside the serialized worker
	// before notifying the FPGA mailbox so a guest lock prevents mailbox mutation.
	Error error = cd_service_->EjectDisc(false);
	if (!error.ok()) return error;
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	error = driver->AtapiCdControl(generated::FesComputerDiskControlEject, deadline);
	if (error.ok()) cd_base_media_id_.clear();
	return error;
}

Error NativeHardware::PrepareInitialComputerMedia(AdmittedCorePackage* package,
	const InitialComputerMedia& request)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted package", "admission"};
	const CoreDescriptor& descriptor = admitted->opened_.descriptor;
	if (descriptor.abi.id == generated::FesCoreABIID) {
		if (descriptor.format != 6 || !descriptor.has_media || request.binding.unit != 0)
			return {ErrorCode::unsupported_interface, "initial media requires a format-6 fes.core unit-0 slot", "admission"};
		const CoreMediaSlot* matched = nullptr;
		for (const auto& slot : descriptor.media.slots) {
			if (slot.target_index == request.binding.unit &&
				(slot.transport == "rom-load" || slot.transport == "removable")) {
				matched = &slot;
				break;
			}
		}
		if (!matched)
			return {ErrorCode::unsupported_interface, "package declares no unit-0 rom-load or removable slot", "admission"};
		if (request.size < generated::FesCoreMediaMinBytes ||
			request.size > generated::FesCoreMediaMaxBytes ||
			request.size < matched->min_bytes || request.size > matched->max_bytes)
			return {ErrorCode::invalid_request, "initial media size is outside the declared slot bounds", "admission"};
		if (!request.binding.base_media_id.empty()) {
			const std::string& digest = request.binding.base_media_id;
			const bool valid_hex = digest.size() == 64 &&
				std::all_of(digest.begin(), digest.end(), [](char ch) {
					return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f');
				});
			if (!valid_hex)
				return {ErrorCode::invalid_request, "invalid initial media digest", "admission"};
		}
		std::unique_ptr<PreparedInitialMedia> prepared(new PreparedInitialMedia);
		const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
		Error error = prepared->base.Prepare(request.path, request.size, request.size, clock_, deadline);
		if (error.ok() && !request.binding.base_media_id.empty()) {
			Sha256 hash;
			std::array<std::uint8_t, 512> bytes{};
			for (std::uint32_t offset = 0; offset < request.size && error.ok(); offset += bytes.size()) {
				const std::size_t chunk = std::min<std::size_t>(bytes.size(), request.size - offset);
				error = prepared->base.Read(offset, bytes.data(), chunk, clock_, deadline);
				if (error.ok()) hash.Update(bytes.data(), chunk);
			}
			if (error.ok() && Sha256Hex(hash.Final()) != request.binding.base_media_id)
				error = {ErrorCode::invalid_request, "initial media source digest mismatch", "admission"};
		}
		if (!error.ok()) return WithPhase(error, "admission");
		admitted->initial_media_ = std::move(prepared);
		return {};
	}
	bool floppy = false, writable = false, geometry = false, pcxt_floppy = false, pcxt_writable = false;
	bool c64_disk = false, c64_write = false;
	for (const auto& interface : descriptor.interfaces) {
		if (!interface.required || interface.major != 1 || interface.minor != 0) continue;
		if (interface.id == generated::FesComputerInterfaceMediaAtariStFloppyID) floppy = true;
		if (interface.id == generated::FesComputerInterfaceMediaAtariStFloppyWriteID) writable = true;
        if (interface.id == generated::FesComputerInterfaceMediaAtariStFloppyGeometryID) geometry = true;
		if (interface.id == generated::FesComputerInterfaceMediaC64DiskID) c64_disk = true;
		if (interface.id == generated::FesComputerInterfaceMediaC64DiskWriteID) c64_write = true;
		if (interface.id == generated::FesComputerInterfaceMediaPcxtFloppyID) pcxt_floppy = true;
		if (interface.id == generated::FesComputerInterfaceMediaPcxtFloppyWriteID) pcxt_writable = true;
	}
	// The DE10 package links its firmware (format 2); the DE25 one uploads it (format 3).
	// Picked by the writable floppy the machine declares, never by its core id.
	const bool pcxt = (descriptor.format == 2 || (descriptor.format == 3 && descriptor.rom.role == "firmware")) &&
		pcxt_floppy && pcxt_writable && !floppy;
	const bool st = descriptor.format == 3 && descriptor.rom.role == "firmware" && floppy && writable && !pcxt_floppy;
	const bool c64 = descriptor.format == 3 && descriptor.rom.role == "firmware" &&
		c64_disk && c64_write && !pcxt_floppy && !floppy;
	if ((!st && !pcxt && !c64) || descriptor.abi.id != generated::FesComputerABIID)
		return {ErrorCode::unsupported_interface, "initial disk requires a supported writable floppy", "admission"};
	MediaDataIdentity identity{descriptor.core.id, request.binding.game_id, request.binding.base_media_id,
		request.binding.unit};
	if ((c64 ? request.size != generated::FesComputerC64DiskBytes : pcxt ? request.size != generated::FesComputerPcxtFloppyBytes : !AtariStSizeAdmitted(request.size, geometry)) || request.binding.unit != 0 || !ValidMediaDataIdentity(identity))
		return {ErrorCode::invalid_request, "invalid initial disk identity or geometry", "admission"};
	std::unique_ptr<PreparedInitialMedia> prepared(new PreparedInitialMedia);
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	Error error = prepared->base.Prepare(request.path, request.size, request.size, clock_, deadline);
	Sha256 hash;
	std::array<std::uint8_t, 512> bytes{};
	for (std::uint32_t offset = 0; offset < request.size && error.ok(); offset += bytes.size()) {
		// 683 sectors leave one 256-byte tail in a 512-byte mailbox chunk.
		const auto count = std::min<std::size_t>(bytes.size(), request.size - offset);
		error = prepared->base.Read(offset, bytes.data(), count, clock_, deadline);
		if (error.ok() && st && offset == 0 && !AtariStBaseBpbValid(bytes.data(), bytes.size(), request.size))
            return {ErrorCode::invalid_request, "Atari ST base BPB disagrees with geometry", "admission"};
        if (error.ok()) hash.Update(bytes.data(), count);
	}
	if (!error.ok()) return WithPhase(error, "admission");
	if (Sha256Hex(hash.Final()) != request.binding.base_media_id)
		return {ErrorCode::invalid_request, "initial disk source digest mismatch", "admission"};
	error = MediaDataFile::Open(request.data_root, identity, &prepared->file);
	if (error.ok()) error = prepared->file->Read(&prepared->record);
	if (error.ok()) error = ExpectMediaDataLayout(&prepared->record, c64 ? MediaDataLayout::c64_disk : pcxt ? MediaDataLayout::pcxt_floppy : MediaDataLayout::atari_st);
	if (error.ok() && !prepared->record.bytes.empty() && prepared->record.bytes.size() != request.size)
        error = {ErrorCode::incompatible_data, "saved disk geometry differs from immutable base", "admission"};
	if (error.ok()) error = prepared->file->CheckWritable();
	if (error.ok() && !prepared->record.bytes.empty()) {
		prepared->restored.reset(new ComputerMediaSnapshot);
		error = prepared->restored->PrepareBytes(prepared->record.bytes, clock_, deadline);
	}
	if (!error.ok()) return WithPhase(error, "admission");
	admitted->initial_media_ = std::move(prepared);
	return {};
}

Error NativeHardware::RefreshInitialComputerMedia(AdmittedCorePackage* package)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted || !admitted->initial_media_)
		return {ErrorCode::invalid_request, "initial disk is not prepared", "admission"};
	auto& prepared = *admitted->initial_media_;
	if (!prepared.file) return {};
	const MediaDataLayout layout = prepared.record.layout;
	Error error = prepared.file->Read(&prepared.record);
	if (error.ok()) error = ExpectMediaDataLayout(&prepared.record, layout);
	if (error.ok() && !prepared.record.bytes.empty() && prepared.record.bytes.size() != prepared.base.size())
        error = {ErrorCode::incompatible_data, "saved disk geometry differs from immutable base", "admission"};
	if (error.ok()) {
		std::unique_ptr<ComputerMediaSnapshot> restored;
		if (!prepared.record.bytes.empty()) {
			restored.reset(new ComputerMediaSnapshot);
			error = restored->PrepareBytes(prepared.record.bytes, clock_, Deadline(clock_, timeouts_.media_io_ms));
		}
		if (error.ok()) prepared.restored = std::move(restored);
	}
	return WithPhase(error, "admission");
}

Error NativeHardware::AttachProgrammedBitstream(AdmittedCorePackage* package,
	const std::string& path, const std::string& sha256)
{
	NativeAdmittedCore* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (admitted == nullptr || sha256.size() != 64)
		return {ErrorCode::invalid_request, "programmed bitstream is invalid", "admission"};
	if (admitted->opened_.descriptor.format == 5 || admitted->static_composition_)
		return {ErrorCode::invalid_request, "static composition cannot bind a monolithic bitstream", "admission"};
	Artifact artifact;
	Error error = OpenRBFArtifact(path, opener_, &artifact);
	if (!error.ok()) return error;
	std::string digest;
	error = HashOpenedArtifact(artifact, &digest);
	if (!error.ok() || digest != sha256)
		return {ErrorCode::invalid_request, "programmed bitstream does not match its receipt", "admission"};
	admitted->rom_link_ = {};
	admitted->rom_links_ = {};
	admitted->programmed_ = std::move(artifact);
	admitted->programmed_sha256_ = sha256;
	admitted->has_programmed_ = true;
	return {};
}

Error NativeHardware::AttachROMBitstream(AdmittedCorePackage* package,
	const std::string& path, const CoreROMLink& link)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	auto digest = [](const std::string& value) {
		return value.size() == 64 && std::all_of(value.begin(), value.end(),
			[](char c) { return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'); });
	};
	if (!admitted || admitted->opened_.descriptor.format != 3)
		return {ErrorCode::invalid_request, "ROM link requires format 3", "admission"};
	if (DeclaresFirmwareUpload(admitted->opened_.descriptor))
		return {ErrorCode::invalid_request, "firmware-upload package takes its ROM source, not a linked bitstream", "admission"};
	const auto& rom = admitted->opened_.descriptor.rom;
	if (link.rom_id != rom.id || link.map_sha256 != rom.sha256 ||
		link.source_size != rom.source_size || !digest(link.map_sha256) ||
		!digest(link.source_sha256) || !digest(link.programmed_sha256) || link.programmed_size == 0)
		return {ErrorCode::invalid_request, "ROM link does not match package", "admission"};
	const Error attached = AttachProgrammedBitstream(package, path, link.programmed_sha256);
	if (!attached.ok()) return attached;
	if (admitted->programmed_.size() != link.programmed_size) {
		admitted->has_programmed_ = false;
		return {ErrorCode::invalid_request, "ROM programmed size does not match receipt", "admission"};
	}
	admitted->rom_link_ = link;
	return {};
}

Error NativeHardware::AttachFirmwareSource(AdmittedCorePackage* package,
	const std::string& path, const CoreROMLink& link)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	auto digest = [](const std::string& value) {
		return value.size() == 64 && std::all_of(value.begin(), value.end(),
			[](char c) { return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'); });
	};
	if (!admitted || admitted->opened_.descriptor.format != 3)
		return {ErrorCode::invalid_request, "firmware upload requires format 3", "admission"};
	const auto& descriptor = admitted->opened_.descriptor;
	bool declared = false;
	for (const auto& interface : descriptor.interfaces)
		declared = declared || (interface.id == kFirmwareUploadInterfaceID && interface.required &&
			interface.major == generated::FesFirmwareUploadMajor &&
			interface.minor == generated::FesFirmwareUploadMinor);
	if (platform_ != NativePlatform::de25_nano || !declared || descriptor.rom.role != "firmware")
		return {ErrorCode::unsupported_interface,
			"package does not declare launch-time firmware upload", "admission"};
	Error error = CheckFirmwareUploadMap(admitted->opened_);
	if (!error.ok()) return error;
	// The payload is not patched, so the receipt's programmed identity is the
	// package payload's, and its source identity is the file's.
	const auto& rom = descriptor.rom;
	if (link.rom_id != rom.id || link.map_sha256 != rom.sha256 ||
		link.source_size != rom.source_size || !digest(link.source_sha256) ||
		link.programmed_sha256 != descriptor.payload.sha256 ||
		link.programmed_size != descriptor.payload.size)
		return {ErrorCode::invalid_request, "firmware link does not match package", "admission"};
	if (rom.source_size > generated::FesFirmwareUploadMaxBytes)
		return {ErrorCode::invalid_request, "firmware exceeds the upload limit", "admission"};
	const auto size = static_cast<std::uint32_t>(rom.source_size);
	const auto deadline = Deadline(clock_, timeouts_.media_io_ms);
	std::unique_ptr<ComputerMediaSnapshot> firmware(new ComputerMediaSnapshot);
	// The snapshot is a private copy: the bytes hashed here are the bytes sent.
	error = firmware->Prepare(path, size, size, clock_, deadline);
	if (!error.ok())
		return {ErrorCode::invalid_request, "firmware source cannot be admitted at its declared size: " + error.message, "admission"};
	Sha256 hash;
	std::array<std::uint8_t, 512> bytes{};
	for (std::uint32_t offset = 0; offset < size && error.ok(); offset += bytes.size()) {
		const std::size_t length = std::min<std::size_t>(bytes.size(), size - offset);
		error = firmware->Read(offset, bytes.data(), length, clock_, deadline);
		if (error.ok()) hash.Update(bytes.data(), length);
	}
	if (!error.ok()) return WithPhase(error, "admission");
	if (Sha256Hex(hash.Final()) != link.source_sha256)
		return {ErrorCode::invalid_request, "firmware source digest mismatch", "admission"};
	admitted->has_programmed_ = false;
	admitted->rom_links_ = {};
	admitted->rom_link_ = link;
	admitted->firmware_ = std::move(firmware);
	return {};
}

Error NativeHardware::AttachROMsBitstream(AdmittedCorePackage* package,
	const std::string& path, const CoreROMLinks& links)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	auto digest = [](const std::string& value) {
		return value.size() == 64 && std::all_of(value.begin(), value.end(),
			[](char c) { return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'); });
	};
	if (!admitted || admitted->opened_.descriptor.format != 4)
		return {ErrorCode::invalid_request, "two-source ROM link requires format 4", "admission"};
	const auto& descriptor = admitted->opened_.descriptor;
	if (links.sources.size() != 2 || descriptor.roms.size() != 2 ||
		links.map_sha256 != descriptor.rom_map.sha256 || !digest(links.map_sha256) ||
		!digest(links.programmed_sha256) || links.programmed_size == 0)
		return {ErrorCode::invalid_request, "two-source ROM link does not match package", "admission"};
	for (std::size_t i = 0; i < 2; ++i) {
		const auto& observed = links.sources[i];
		const auto& required = descriptor.roms[i];
		if (observed.id != required.id || observed.role != required.role ||
			observed.source_size != required.source_size || !digest(observed.source_sha256))
			return {ErrorCode::invalid_request, "ROM source identity does not match package", "admission"};
	}
	const Error attached = AttachProgrammedBitstream(package, path, links.programmed_sha256);
	if (!attached.ok()) return attached;
	if (admitted->programmed_.size() != links.programmed_size) {
		admitted->has_programmed_ = false;
		return {ErrorCode::invalid_request, "ROM programmed size does not match receipt", "admission"};
	}
	admitted->rom_links_ = links;
	return {};
}

Error NativeHardware::QueueDreamcastFrame(std::future<DreamcastFrame>* result)
{
    auto* driver = dynamic_cast<De25DreamcastCoreDriver*>(active_driver_);
    if (!driver)
        return {ErrorCode::unsupported_interface, "no active DE25 Dreamcast driver", "capture"};
    return driver->QueueFrame(result);
}

Error NativeHardware::PrepareDreamcast(AdmittedCorePackage* package, const DreamcastLaunchFiles& files)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted || admitted->profile_ != ProgrammingProfile::de25_linux_dreamcast_v1 ||
		(!files.image_path.empty() && !HasDe25DreamcastWindow(admitted->opened_.descriptor)))
		return {ErrorCode::unsupported_programming_profile, "incompatible DE25 Dreamcast package", "admission"};
	std::unique_ptr<De25DreamcastMedia> media(new De25DreamcastMedia);
	const Error e = media->Prepare(files, clock_, Deadline(clock_, timeouts_.media_io_ms));
	if (e.ok()) admitted->dreamcast_ = std::move(media);
	return e;
}

Error NativeHardware::PrepareNds(AdmittedCorePackage* package, const NdsLaunchFiles& files)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted || !DeclaresDe25NdsLoader(admitted->opened_.descriptor) || !nds_loader_ || !HpsDdrAvailable())
		return {ErrorCode::unsupported_interface, "DS loader or window unavailable", "admission"};
	if (files.data_root.empty() != files.game_id.empty() ||
		(!files.data_root.empty() && (files.data_root.front() != '/' || !ValidLibraryGameID(files.game_id))))
		return {ErrorCode::invalid_request, "invalid DS backup identity", "admission"};
	const NdsFiles media{files.firmware_path, files.bios7_path, files.bios9_path,
		files.data_root, files.game_id};
	std::unique_ptr<De25NdsImage> image(new De25NdsImage);
	const Error opened = image->Open(files.image_path, files.save_bytes, media);
	if (opened.ok()) admitted->nds_image_ = std::move(image);
	return opened;
}

Error NativeHardware::PrepareModel3(AdmittedCorePackage* package, const Model3LaunchFiles& files)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted || !DeclaresDe25Model3Loader(admitted->opened_.descriptor))
		return {ErrorCode::unsupported_programming_profile, "package does not declare fes.fabric.de25-model3-loader", "admission"};
	if (!model3_loader_)
		return {ErrorCode::unsupported_interface, "Model 3 loader is unavailable on this platform", "admission"};
	std::unique_ptr<De25Model3Image> img(new De25Model3Image);
	Error e = img->Open(files.image_path);
	if (!e.ok()) return e;
	Model3Persistence saved;
	std::string save_dir;
	if (!files.data_root.empty() && !files.game_id.empty()) {
		save_dir = files.data_root + "/fes.model3/" + files.game_id;
		e = De25Model3Loader::LoadPersistenceFiles(save_dir, &saved);
		if (!e.ok()) return e;
	}
	admitted->model3_image_ = std::move(img);
	admitted->model3_save_dir_ = std::move(save_dir);
	admitted->model3_saved_ = std::move(saved);
	return {};
}

Error NativeHardware::RecheckProgrammedBitstream(AdmittedCorePackage* package)
{
	auto* admitted = dynamic_cast<NativeAdmittedCore*>(package);
	if (!admitted) return {ErrorCode::invalid_request, "invalid admitted package", "admission"};
	if (admitted->profile_ == ProgrammingProfile::de25_linux_dreamcast_v1 && !admitted->dreamcast_)
		return {ErrorCode::invalid_request, "Dreamcast launch must bind user BIOS and GDI", "admission"};
	if (admitted->opened_.descriptor.format == 5) {
		if (!admitted->static_composition_ || admitted->has_programmed_ || admitted->composition_)
			return {ErrorCode::invalid_request, "static startup requires separate bound images", "admission"};
		return RecheckCoreStaticComposition(admitted->opened_,*admitted->static_composition_);
	}
	// A firmware-upload package programs its own payload and binds the source.
	const bool upload = DeclaresFirmwareUpload(admitted->opened_.descriptor);
	if (upload != (admitted->firmware_ != nullptr) || (upload && admitted->has_programmed_))
		return {ErrorCode::unsupported_abi, "firmware-upload activation requires its bound ROM source alone", "admission"};
	if (admitted->opened_.descriptor.format == 3 &&
		((!upload && !admitted->has_programmed_) || admitted->rom_link_.rom_id.empty()))
		return {ErrorCode::unsupported_abi, "format-3 activation requires a bound ROM link", "admission"};
	if (admitted->opened_.descriptor.format == 4 &&
		(!admitted->has_programmed_ || admitted->rom_links_.sources.size() != 2))
		return {ErrorCode::unsupported_abi, "format-4 activation requires two bound ROM sources", "admission"};
	if (admitted->has_programmed_) {
		std::string digest;
		const Error error = HashOpenedArtifact(admitted->programmed_, &digest);
		if (!error.ok() || digest != admitted->programmed_sha256_)
			return {ErrorCode::invalid_request, "programmed bitstream changed after admission", "admission"};
	}
	return {};
}

HardwareResult NativeHardware::LoadCore(std::unique_ptr<AdmittedCorePackage> package,
	std::uint64_t generation)
{
	// MENU remains an idle configuration on DE10. DE25 also uses this package
	// as its volatile development load; Runtime rejects library launches before
	// they reach this hardware operation.
	return LoadCoreInternal(std::move(package),generation,
		platform_ == NativePlatform::de25_nano);
}

HardwareResult NativeHardware::LoadCoreInternal(
 std::unique_ptr<AdmittedCorePackage> package,std::uint64_t generation,bool allow_menu)
{
	NativeAdmittedCore* admitted = dynamic_cast<NativeAdmittedCore*>(package.get());
	if (admitted == nullptr || admitted->driver_ == nullptr)
		return {{ErrorCode::invalid_request,
			"invalid admitted core package", "request"}, false, ""};
	const bool static_load=admitted->opened_.descriptor.format==5;
	if ((static_load || admitted->static_composition_) &&
		(!De25StaticEnabled() || platform_ != NativePlatform::de25_nano ||
		 !static_load || !admitted->static_composition_ || !fpga_.SupportsStaticComposition() ||
		 admitted->has_programmed_ || admitted->composition_ ||
		 admitted->profile_ != ProgrammingProfile::de25_linux_static_computer_v1))
		return {{ErrorCode::unsupported_programming_profile,
			"static startup requires the enabled owned two-image backend", "admission"},false,""};
 const bool menu=HasMenu(admitted->opened_.descriptor);
 const bool session_display=HasSessionDisplay(admitted->opened_.descriptor);
 const bool dreamcast_window=HasDe25DreamcastWindow(admitted->opened_.descriptor);
 const bool blitter=menu&&HasMenuBlitter(admitted->opened_.descriptor)&&
  MenuBlitterMinor(admitted->opened_.descriptor)>=kMenuBlitterMinimumMinor;
 if(menu&&!allow_menu)return {{ErrorCode::unsupported_interface,"menu packages require idle configuration","admission"},false,""};
 if(menu&&(!menu_display_||!menu_window_))return {{ErrorCode::unsupported_interface,"menu presentation adapter unavailable","admission"},false,""};
 if(session_display&&(!menu_display_||!menu_window_))return {{ErrorCode::unsupported_interface,"session presentation adapter unavailable","admission"},false,""};
 if(menu){const auto checked=CheckMenu(admitted->opened_.descriptor,platform_);if(!checked.ok())return {checked,false,""};}
	Error error = RecheckCorePackage(admitted->opened_);
	if (error.ok() && admitted->composition_) error=RecheckCoreComposition(*admitted->composition_);
	if (error.ok()) error = CheckCoreCompatibility(admitted->opened_.descriptor, platform_);
	if (!error.ok()) return {error, false, ""};
	ProgrammingProfile checked_profile;
	CoreDriver* checked_driver = nullptr;
	error = driver_registry_.Resolve(admitted->opened_.descriptor,
		&checked_profile, &checked_driver);
	if (!error.ok() || checked_profile != admitted->profile_ ||
		checked_driver != admitted->driver_)
		return {{ErrorCode::unsupported_abi,
			"admitted core driver changed before activation", "compatibility"},
			false, ""};

	// Ordinary load_core cannot replace the running machine with an empty DS.
	if (DeclaresDe25NdsLoader(admitted->opened_.descriptor) &&
		(!nds_loader_ || !admitted->nds_image_ || !HpsDdrAvailable()))
		return {{ErrorCode::invalid_request, "DS launch requires an admitted image and window", "admission"}, false, ""};
	error = RecheckProgrammedBitstream(package.get());
	if (!error.ok()) return {error, false, ""};
	const bool fes_gp = admitted->profile_ == ProgrammingProfile::fes_gp_v1 ||
  admitted->profile_ == ProgrammingProfile::de25_linux_computer_v1 ||
  admitted->profile_ == ProgrammingProfile::de25_core || static_load;
	const bool mister_cartridge = IsMisterCartridgeProfile(admitted->profile_);
	const bool managed = mister_cartridge || fes_gp || admitted->profile_ == ProgrammingProfile::de25_hps_first_v1 ||
		admitted->profile_ == ProgrammingProfile::de25_linux_menu_v1 ||
		admitted->profile_ == ProgrammingProfile::de25_linux_dreamcast_v1 ||
		admitted->profile_ == ProgrammingProfile::de25_mister_shell_v1;
	// The MiSTer shell's pads arrive as controller snapshots (SetController).
	const bool fes_gamepad = (fes_gp || mister_cartridge || admitted->profile_ == ProgrammingProfile::de25_linux_dreamcast_v1) &&
		RequiresFesGamepad(admitted->opened_.descriptor);
	error = StopInput(Deadline(clock_, timeouts_.core_io_ms));
	log_.Write({"load_core", admitted->opened_.descriptor.core.system,
		admitted->opened_.descriptor.core.id, "input_stop", error});
	if (!error.ok()) return {WithPhase(error, "input"), true, ""};
	std::shared_ptr<std::atomic<bool>> identity_verified;
	std::shared_ptr<std::atomic<bool>> input_delivery_enabled;
	if (fes_gamepad) {
		identity_verified = std::make_shared<std::atomic<bool>>(false);
		input_delivery_enabled = std::make_shared<std::atomic<bool>>(true);
		CoreDriver* const input_driver = admitted->driver_;
		De25Model3Loader* const model3 = admitted->model3_image_ ? model3_loader_ : nullptr;
		const InputRecipe recipe = admitted->model3_image_ ?
			Model3GamepadRecipe(admitted->model3_image_->header().input_mode) :
			GamepadRecipe(admitted->profile_);
		CoreDriverContext input_context;
		input_context.generation = generation;
		error = input_.Open(input_identity_, recipe,
			Deadline(clock_, timeouts_.core_io_ms),
			[input_driver, model3, input_context, identity_verified, input_delivery_enabled](const InputSnapshot& input,
				std::uint64_t deadline) {
				// Identity admission gates every write. Focus suppresses nonzero
				// snapshots but still permits neutralization.
				if (!identity_verified->load() ||
					(!input.IsNeutral() && !input_delivery_enabled->load())) return Error{};
				if (model3)
					return model3->ApplyInputSnapshot(input, deadline);
				return SendControllerInput(*input_driver, input_context, input, deadline);
			});
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			admitted->opened_.descriptor.core.id, "input_open", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, ""};
		input_open_ = true;
		input_identity_verified_ = identity_verified;
		input_delivery_enabled_ = input_delivery_enabled;
	}
	const HardwareResult quiesced = QuiesceForReplacement("load_core",
		admitted->opened_.descriptor.core.system,
		admitted->opened_.descriptor.core.id);
	if (!quiesced.error.ok()) {
		const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
		return {stopped.ok() ? quiesced.error : WithPhase(stopped, "input"),
			quiesced.mutation_attempted, quiesced.observed_core};
	}
 menu_status_={};menu_audio_=false;session_display_focused_=false;
	const Artifact* bitstream = &admitted->opened_.payload;
	if (admitted->has_programmed_) bitstream = &admitted->programmed_;
	else if (admitted->composition_) bitstream = &admitted->composition_->payload;
	const NativeResult programmed = static_load ?
		fpga_.ProgramStatic(admitted->opened_.payload,
			admitted->static_composition_->persona(admitted->opened_),
			admitted->static_composition_->info, Deadline(clock_, timeouts_.program_ms)) :
		hps_window_ && RequiresHpsDdr(admitted->opened_.descriptor) ?
		fpga_.ProgramWindowMachine(*bitstream, admitted->profile_, Deadline(clock_, timeouts_.program_ms)) :
		fpga_.Program(*bitstream, admitted->profile_, Deadline(clock_, timeouts_.program_ms));
	ObserveProgram("load_core", programmed);
	if (!programmed.error.ok()) {
		const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
		if (programmed.mutation_attempted) ForgetActiveCore();
		return {stopped.ok() ? ProgramError(programmed.error) :
			WithPhase(stopped, "input"),
			quiesced.mutation_attempted || programmed.mutation_attempted, ""};
	}
	// Programming retired the former core's disk ownership. Its record remains,
	// but only explicit insertion may bind the new core to that namespace.
	ForgetMediaData();
	ForgetAtaDisk();
	ForgetPc386Floppies();
	ForgetPc386Cd();
	menu_unsafe_=false;
	admitted->driver_->BeginSession();
	admitted->context_.generation = generation;
	active_driver_ = admitted->driver_;
	active_package_ = std::move(package);
	NativeAdmittedCore* retained =
		dynamic_cast<NativeAdmittedCore*>(active_package_.get());
	active_context_ = retained->context_;
	admitted = retained;
	CoreDriverResult identified = admitted->driver_->Identify(
		admitted->context_, Deadline(clock_, timeouts_.core_io_ms));
	ObserveIdentify(admitted->context_.expected_core, identified);
	if (!identified.error.ok()) {
		const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
		if (managed && !identified.safe_to_quiesce)
			ForgetActiveCore();
		if (!stopped.ok()) identified.error = WithPhase(stopped, "input");
		else {
			const char* const phase =
				identified.error.code == ErrorCode::core_mismatch ?
				"identity" : "transport";
			identified.error = WithPhase(std::move(identified.error), phase);
		}
		return {identified.error, true, identified.observed_core};
	}
	if (RequiresHpsDdr(admitted->opened_.descriptor)) {
		// Identity proved capability bit 8. The ports leave reset only when the
		// live fpga2sdram inputs also match, and before execution is released.
		// On the DE25 the kernel owner grants this build its window instead,
		// while the machine is still held.
		// On the DE25 the kernel owner grants this build its window instead,
		// below, once the session display holds its allocation: the owner
		// allocates the scanout only while it holds nothing else.
		if (!hps_window_) {
			error = fpga_.ReleaseHpsDdrPorts(Deadline(clock_, timeouts_.core_io_ms));
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "hps_ddr", error});
			if (!error.ok()) {
				const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
				return {stopped.ok() ? HpsDdrError(std::move(error)) :
					WithPhase(stopped, "input"), true, identified.observed_core};
			}
		}
	}
 if(menu||(session_display&&!dreamcast_window)) {
  if(session_display)error=menu_window_->BindSession(admitted->opened_.descriptor,Deadline(clock_,timeouts_.core_io_ms));
  if(error.ok())error=menu_window_->Activate(true,blitter);
  if(error.ok())menu_underflow_streak_=0;
  if(error.ok())error=menu_display_->Configure(Deadline(clock_,timeouts_.core_io_ms));
  if(!error.ok()){menu_unsafe_=true;return {error,true,identified.observed_core};}
 }
	if (hps_window_ && RequiresHpsDdr(admitted->opened_.descriptor)) {
		// The machine is still held: its guest memory is cleared and its disk
		// loaded through the window next.
		std::array<std::uint32_t,4> words{};
		error = De25BuildWords(admitted->opened_.descriptor.build.id, &words);
		if (error.ok()) error = hps_window_->Open(words);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "hps_ddr", error});
		if (!error.ok()) {
			const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
			return {stopped.ok() ? HpsDdrError(std::move(error)) :
				WithPhase(stopped, "input"), true, identified.observed_core};
		}
	}
	if (platform_ == NativePlatform::de25_nano &&
		admitted->opened_.descriptor.has_cpu &&
		admitted->opened_.descriptor.cpu.has_fpga_coupling &&
		admitted->opened_.descriptor.cpu.fpga_coupling.coherent_bytes > 0) {
		// Grant while the core is still held and drained, before driver_->Start.
		error = OpenCoherentArena(
			admitted->opened_.descriptor.cpu.fpga_coupling.coherent_bytes,
			generation > 0 ? generation : 1u);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "coherent_arena", error});
		if (!error.ok()) {
			const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
			return {stopped.ok() ? WithPhase(std::move(error), "programming") :
				WithPhase(stopped, "input"), true, identified.observed_core};
		}
	}
	auto* const computer = fes_gp ? dynamic_cast<FesGpCoreDriver*>(admitted->driver_) : nullptr;
	if (computer && computer->Pc386MachineCapable() && RequiresHpsDdr(admitted->opened_.descriptor)) {
		const std::uint64_t started = clock_.NowMs();
		error = disk_window_ ? ClearPc386GuestMemory() :
			Error{ErrorCode::unsupported_interface, "guest memory window is unavailable", "input"};
		if (error.ok()) error.message = "zeroed in " + std::to_string(clock_.NowMs() - started) + " ms";
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "guest_memory", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
	}
	if (admitted->data_file_) {
		const std::vector<std::uint16_t> words = admitted->data_.game_id.empty() ?
			std::vector<std::uint16_t>{admitted->data_.paddle_speed, admitted->data_.best_rally} :
			admitted->data_.words;
		error = admitted->driver_->RestoreData(admitted->context_, words,
			Deadline(clock_, timeouts_.core_io_ms));
		if (!error.ok())
			return {WithPhase(error, "core_data"), true, identified.observed_core};
	}
	if (computer && computer->WallClockCapable()) {
		// The machine's clock starts from the kit's local time at every launch.
		// An unsynced kit clock gives the record's last time instead, when that
		// is past the floor, or else the floor (SetWallClock).
		std::tm local {}, saved {};
		const bool known = clock_.LocalTime(&local);
		const bool synced = known && WallClockSynced(local);
		const bool resumed = known && !synced && admitted->data_file_ &&
			Pc386RecordClock(admitted->data_.words, &saved) && WallClockSynced(saved);
		error = known ? computer->SetWallClock(resumed ? saved : local,
			Deadline(clock_, timeouts_.core_io_ms)) :
			Error{ErrorCode::io_failed, "kit local time is unavailable", "transport"};
		if (!error.ok()) return {error, true, identified.observed_core};
		if (!synced) {
			error.message = resumed ? "unsynced kit clock: the record's time" : "unsynced kit clock: the floor";
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "wall_clock", error});
			error = {};
		}
	}
	if (admitted->ata_disk_) {
		auto* driver = dynamic_cast<FesGpCoreDriver*>(admitted->driver_);
		if (!driver || !driver->AtaDiskCapable() || !disk_window_)
			return {{ErrorCode::unsupported_interface, "ATA disk contract is unavailable", "input"},
				true, identified.observed_core};
		error = LoadAtaDisk(*driver, *admitted->ata_disk_);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "ata_disk", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
		ata_delta_file_ = std::move(admitted->ata_disk_->file);
		ata_identity_ = admitted->ata_disk_->identity;
		ata_size_ = admitted->ata_disk_->image.size;
		ata_ready_ = true;
		admitted->ata_disk_.reset();
	}
	// Held, so the BIOS finds A:'s disk at its first boot read.
	for (const auto& floppy : admitted->launch_floppies_) {
		error = InsertPc386Floppy(floppy.binding.unit, floppy.path, floppy.size, floppy.data_root, floppy.binding);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "floppy", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
	}
	admitted->launch_floppies_.clear();
	if (computer && computer->home_computer() && computer->AtapiCdCapable()) {
		error = StartPc386Cd(*computer, std::move(admitted->launch_cd_disc_),
			admitted->launch_cd_base_media_id_);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "atapi_cd", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
	}
	if (De25Declares(admitted->opened_.descriptor, kDe25SaveMemoryInterfaceID)) {
		MediaDiskRecord& record = admitted->save_memory_record_;
		error = disk_window_ ? Error{} :
			Error{ErrorCode::unsupported_interface, "save memory window is unavailable", "input"};
		if (error.ok() && admitted->save_memory_file_) {
			// Read again: the core that just stopped may have been this same game.
			error = admitted->save_memory_file_->Read(&record);
			if (error.ok()) error = ExpectMediaDataLayout(&record, MediaDataLayout::save_memory);
		}
		// Without a library game and a disc the record is empty: a blank memory.
		if (error.ok()) error = RestoreSaveMemory(&record);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "save_memory", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
	}
	if (computer && computer->home_computer() && computer->Pc386MachineCapable()) {
		error = StartMpu401WithSink(disk_window_, log_, mpu401_service_,
			admitted->launch_midi_, std::move(admitted->launch_midi_sink_));
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "mpu401", error});
		if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
		if (admitted->launch_serial_.mode != "off" &&
			DeclaresOptionalInterface(admitted->opened_.descriptor, kPc386SerialInterfaceID, 1)) {
			StopSerialService();
			std::unique_ptr<Pc386SerialService> svc(new Pc386SerialService);
			error = svc->Start(disk_window_, admitted->launch_serial_);
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "pc386_serial", error});
			if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
			serial_service_ = std::move(svc);
		}
		if (!admitted->launch_net_.mode.empty() && admitted->launch_net_.mode != "off" &&
			DeclaresPc386NetInterface(admitted->opened_.descriptor)) {
			StopNetService();
			std::unique_ptr<Pc386NetService> svc(new Pc386NetService);
			error = svc->Start(disk_window_, admitted->launch_net_);
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "pc386_net", error});
			if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
			net_service_ = std::move(svc);
		}
	}
	if (admitted->dreamcast_) {
		auto* driver = dynamic_cast<De25DreamcastCoreDriver*>(admitted->driver_);
		error = driver ? driver->Install(std::move(admitted->dreamcast_), Deadline(clock_, timeouts_.media_io_ms)) :
			Error{ErrorCode::unsupported_interface, "Dreamcast boot loader is unavailable", "transport"};
		if (!error.ok()) return {WithPhase(error, "transport"), true, identified.observed_core};
	}
	if (admitted->nds_image_) {
		error = nds_loader_->LoadImage(*admitted->nds_image_, Deadline(clock_, timeouts_.media_io_ms));
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "nds_load", error});
		if (!error.ok()) return {WithPhase(error, "transport"), true, identified.observed_core};
	}
	if (admitted->model3_image_) {
		// Refresh persistence after QuiesceForReplacement saved any outgoing guest
		// so reloading the currently running game restores its latest save state.
		if (!admitted->model3_save_dir_.empty()) {
			Model3Persistence fresh;
			error = De25Model3Loader::LoadPersistenceFiles(admitted->model3_save_dir_, &fresh);
			if (!error.ok()) {
				log_.Write({"load_core", admitted->opened_.descriptor.core.system,
					identified.observed_core, "model3_load", error});
				return {WithPhase(error, "save"), true, identified.observed_core};
			}
			admitted->model3_saved_ = std::move(fresh);
		}
		// Load RAM/ROMs while FesGpCoreDriver is still held (guest_hold == 1).
		error = model3_loader_ ?
			model3_loader_->LoadImage(*admitted->model3_image_, Deadline(clock_, timeouts_.media_io_ms),
				admitted->model3_saved_.has_backup_ram ? &admitted->model3_saved_ : nullptr) :
			Error{ErrorCode::unsupported_interface, "Model 3 loader is unavailable", "transport"};
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "model3_load", error});
		if (!error.ok()) return {WithPhase(error, "transport"), true, identified.observed_core};
	}
	if (admitted->firmware_) {
		// Identity proved the package's build; its endpoint names the image
		// size. The machine is still held, and stays held until Start below.
		error = computer && computer->FirmwareUploadDeclared() ?
			computer->UploadFirmware(*admitted->firmware_, clock_,
				Deadline(clock_, timeouts_.media_io_ms)) :
			Error{ErrorCode::unsupported_interface, "firmware upload contract is unavailable", "firmware"};
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "firmware", error});
		if (!error.ok()) return {WithPhase(error, "firmware"), true, identified.observed_core};
		admitted->firmware_.reset();
	}
	if (admitted->initial_media_) {
		auto* driver = dynamic_cast<FesGpCoreDriver*>(admitted->driver_);
		auto& prepared = *admitted->initial_media_;
		if (driver && driver->fes_core() && !prepared.file) {
			error = driver->InsertMedia(0, prepared.base,
				clock_, Deadline(clock_, timeouts_.media_io_ms), timeouts_.core_io_ms);
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "initial_media", error});
			if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
			admitted->initial_media_.reset();
		} else {
			if (!driver || !driver->MediaWriteCapable(0))
				return {{ErrorCode::unsupported_interface, "initial disk live write contract is unavailable", "input"},
					true, identified.observed_core};
			error = driver->InsertMedia(0, prepared.restored ? *prepared.restored : prepared.base,
				clock_, Deadline(clock_, timeouts_.media_io_ms), timeouts_.core_io_ms);
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "initial_media", error});
			if (!error.ok()) return {WithPhase(error, "input"), true, identified.observed_core};
			// InsertMedia confirmed ready; execution is still held until Start below.
			media_data_file_ = std::move(prepared.file);
			durable_media_ = std::move(prepared.record);
			media_base_size_ = prepared.base.size();
			admitted->initial_media_.reset();
		}
	}
	if (managed) {
		if (identity_verified)
			identity_verified->store(true);
		bool audio = false;
		// Application and computer audio are the same interface and contract.
		const std::string& abi = admitted->opened_.descriptor.abi.id;
		const char* const audio_id = abi == generated::FesCoreABIID ?
			generated::FesCoreInterfaceAudioPcmS16Stereo48kID :
			abi == generated::FesComputerABIID ?
			generated::FesComputerInterfaceAudioPcmS16Stereo48kID :
			abi == generated::FesSimpleComputerABIID ?
			generated::FesSimpleComputerInterfaceAudioPcmS16Stereo48kID :
			generated::FesApplicationInterfaceAudioPcmS16Stereo48kID;
		if (abi == generated::FesCoreABIID || abi == generated::FesApplicationABIID ||
			abi == generated::FesComputerABIID || abi == generated::FesSimpleComputerABIID)
			for (const auto& interface : admitted->opened_.descriptor.interfaces)
				if (interface.id == audio_id &&
					interface.required && interface.major == 1 && interface.minor == 0)
					audio = true;
		// Identity already proved the exact declared/live capability set.
		const auto video_deadline = Deadline(clock_, timeouts_.video_ms);
		const VideoResult video = (admitted->profile_ == ProgrammingProfile::pce_mister ||
			admitted->profile_ == ProgrammingProfile::megacd_mister || admitted->profile_ == ProgrammingProfile::gba_mister) ?
			game_video_.BringUpMister(video_deadline) :
			game_video_.BringUpSelected(*admitted->driver_, video_deadline, audio);
		log_.Write({"load_core", admitted->opened_.descriptor.core.system,
			identified.observed_core, "video", video.error});
		if (!video.error.ok()) {
			const Error stopped = StopInput(Deadline(clock_, timeouts_.core_io_ms));
			return {stopped.ok() ? CoreIoError(video.error, "video") :
				WithPhase(stopped, "input"),
				true, identified.observed_core};
		}
		if (fes_gamepad) {
			error = input_.Neutralize(Deadline(clock_, timeouts_.core_io_ms));
			if (!error.ok()) return {CoreIoError(error, "input"), true,
				identified.observed_core};
		}
		CoreDriverResult started = admitted->driver_->Start(admitted->context_,
			Deadline(clock_, timeouts_.core_io_ms));
		if (!started.error.ok()) return {WithPhase(std::move(started.error),
			"transport"), true, identified.observed_core,
			(media_data_file_ != nullptr || ata_delta_file_ != nullptr) &&
				started.execution_may_have_run};
		if (admitted->nds_image_) {
			admitted->nds_image_.reset();
			error = nds_loader_->StartGuest(Deadline(clock_, timeouts_.media_io_ms));
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "nds_start", error});
			if (!error.ok()) return {WithPhase(error, "transport"), true, identified.observed_core};
		}
		if (admitted->model3_image_) {
			// Now that FesGpCoreDriver::Start released exec_hold, issue RUN!
			// and preload saved 93C46 EEPROM words outside guest_rst.
			error = model3_loader_->StartGuest(Deadline(clock_, timeouts_.media_io_ms),
				admitted->model3_saved_.has_eeprom ? &admitted->model3_saved_ : nullptr);
			log_.Write({"load_core", admitted->opened_.descriptor.core.system,
				identified.observed_core, "model3_start", error});
			if (!error.ok()) return {WithPhase(error, "transport"), true, identified.observed_core};
			model3_save_dir_ = std::move(admitted->model3_save_dir_);
		}
  if(menu) {
   error=menu_display_->Enable(Deadline(clock_,timeouts_.core_io_ms));
   MenuDisplayInfo info;if(error.ok())error=menu_display_->ReadInfo(Deadline(clock_,timeouts_.core_io_ms),&info);
   // Programming and port reset clear the underflow register (initial value 0;
   // fes_menu_video.v also clears it on rst). There is no GP clear. A nonzero
   // count here is a fault in this image, not history from the previous core.
   if(error.ok()&&(!info.enabled||!info.configured||info.quiesced||info.pending||info.faulted||info.displayed_sequence||info.underflows))
    error={ErrorCode::io_failed,"menu initial state is not safe black","menu"};
   if(error.ok()&&info.pixel_format!=generated::FesApplicationMenuPixelFormat)
    error={ErrorCode::io_failed,"idle menu must scan the XRGB format","menu"};
   MenuBlitState blit;
   if(error.ok()&&blitter)error=menu_display_->ReadBlit(Deadline(clock_,timeouts_.core_io_ms),&blit);
   if(error.ok()&&(blit.busy||blit.faulted||blit.completed))
    error={ErrorCode::io_failed,"menu blitter initial state is not idle","menu"};
   if(!error.ok()){menu_unsafe_=true;return {error,true,identified.observed_core};}
   menu_status_={};menu_status_.available=true;menu_status_.package_id=admitted->opened_.package_id;
   // The display and the transmitter have just been reprogrammed. The pixel
   // PLL and the sink's detected mode settle over the following frames, so
   // the first live read is one whole interval away, not immediate: a read
   // taken now would call a healthy bring-up lost and spend the bounded
   // reactivation budget at exactly the moment a kit needs it.
   menu_health_checked_=true;menu_health_checked_at_=clock_.NowMs();
   menu_health_sampled_=false;menu_health_read_failed_=false;
   menu_health_sequence_mismatch_=false;menu_health_settling_.clear();
   menu_status_.geometry=info.geometry;menu_status_.blitter=blitter;menu_status_.frame_mapping=menu_window_->FrameMapping();menu_slot_=0;
   menu_status_.blitter_minor=blitter?MenuBlitterMinor(admitted->opened_.descriptor):0;
   menu_audio_=HasMenuAudio(admitted->opened_.descriptor);
  } else if(session_display) {
   MenuDisplayInfo info;error=menu_display_->ReadInfo(Deadline(clock_,timeouts_.core_io_ms),&info);
   if(error.ok()&&(!info.configured||info.enabled!=dreamcast_window||info.quiesced==dreamcast_window||
      info.pending||info.faulted||info.displayed_sequence||info.underflows))
    error={ErrorCode::io_failed,dreamcast_window ? "Dreamcast CPU HDMI bootstrap is not ready" :
        "session display initial state is not drained","menu"};
   const auto pixel_format = dreamcast_window ? generated::FesApplicationMenuPixelFormat :
       generated::FesDisplayPlanePixelFormatPremultipliedRgba;
   if(error.ok()&&info.pixel_format!=pixel_format)
    error={ErrorCode::io_failed,dreamcast_window ? "Dreamcast CPU HDMI must scan the XRGB format" :
        "session display must blend premultiplied RGBA","menu"};
   if(!error.ok())return {error,true,identified.observed_core};
   menu_status_={};menu_audio_=false;menu_status_.session=true;menu_status_.core_generation=generation;
   menu_status_.package_id=admitted->opened_.package_id;menu_status_.geometry=info.geometry;
   menu_status_.frame_mapping=menu_window_->FrameMapping();menu_slot_=0;
   menu_status_.picture=info.picture;
  }
		if (fes_gamepad) {
			error = input_.Start(generation,
				[this](std::uint64_t reported_generation, Error fault) {
					ForwardInputFault(reported_generation, std::move(fault));
				});
			if (!error.ok()) return {CoreIoError(error, "input"), true,
				identified.observed_core};
		}
	}
	if (fes_gamepad) {
		active_input_recipe_ = admitted->model3_image_ ?
			Model3GamepadRecipe(admitted->model3_image_->header().input_mode) :
			GamepadRecipe(admitted->profile_);
		has_active_input_recipe_ = true;
	} else {
		has_active_input_recipe_ = false;
	}
	if (admitted->save_memory_file_) {
		cartridge_backup_ = std::move(admitted->save_memory_file_);
		cartridge_record_ = std::move(admitted->save_memory_record_);
		save_memory_ = true;
	}
	core_data_file_ = std::move(admitted->data_file_);
	durable_data_ = admitted->data_;
	core_snapshot_.clear();
	core_data_flushed_ = false;
	return {{}, true, identified.observed_core};
}

Error NativeHardware::SetSessionDisplay(bool visible,bool launcher_focus)
{
 const CoreDescriptor* desc=ActiveSessionDescriptor();
 if(!desc||!HasSessionDisplay(*desc)||
  !menu_status_.session||!menu_display_||!menu_window_)
  return {ErrorCode::unsupported_interface,"session display is inactive","menu"};
 if(!visible&&launcher_focus)
  return {ErrorCode::invalid_request,"a closed session display leaves input with the machine","menu"};
 const auto deadline=Deadline(clock_,timeouts_.core_io_ms);
 if(visible) {
  if(launcher_focus&&!session_display_focused_) {
   // Neutralize held machine keys and controllers before handing navigation
   // to the UI. There is no execution hold here: the machine keeps running.
   const std::string& abi=desc->abi.id;
   Error error;
   const bool gamepad=RequiresFesGamepad(*desc);
   if(gamepad&&input_delivery_enabled_) {
    input_delivery_enabled_->store(false);
    input_.SetButtonDeliveryEnabled(false);
    error=input_.Neutralize(deadline);
   }
   if(error.ok()&&(abi==generated::FesComputerABIID||abi==generated::FesMisterShellABIID)){
    error=SetKeyboardHid({});
    if(error.code==ErrorCode::unsupported_interface)error={};
   }else if(error.ok()&&abi==generated::FesSimpleComputerABIID){
    error=SetComputerKeyboard((std::uint64_t(1)<<40)-1);
   }
   if(error.ok()&&DeclaresDe25NdsLoader(*desc))error=SetNdsTouch(0,0,false);
   if(error.ok())error=ReleaseControllers();
   // A shown plane stays up with the machine still holding input.
   if(!error.ok()) {
    if(gamepad&&input_delivery_enabled_) {
     const bool enabled=!session_display_focused_;
     input_delivery_enabled_->store(enabled);
     input_.SetButtonDeliveryEnabled(enabled);
    }
    return menu_status_.available?error:FailMenuPresent(error);
   }
  }
  // Moving focus on a shown plane keeps its grant and frames.
  if(menu_status_.available){SetSessionDisplayInputFocus(launcher_focus);return {};}
  // DE10 regrants retained pixels. A per-frame DE25 allocation starts with
  // cleared slots and hardware front slot0, while its logical sequence continues.
  Error error;
  if (!HasDe25DreamcastWindow(*desc)) {
   error=menu_window_->Activate(false,false);
   if(error.ok()&&menu_window_->FreshSlotsOnActivate())menu_slot_=0;
   if(error.ok())error=menu_display_->Enable(deadline);
  }
  if(!error.ok())return FailMenuPresent(error);
  SetSessionDisplayInputFocus(launcher_focus);
  MenuDisplayInfo info;error=menu_display_->ReadInfo(deadline,&info);
  if(error.ok()&&(!info.enabled||!info.configured||info.quiesced||info.pending||info.faulted||
   info.displayed_sequence!=menu_status_.displayed_sequence))
   error={ErrorCode::io_failed,"session display enable did not preserve slot ownership","menu"};
  if(!error.ok())return FailMenuPresent(error);
  menu_underflow_streak_=0;menu_status_.available=true;menu_status_.error={};
  return {};
 }
 // A persistent HDMI+PR shell owns scanout across persona switches and
 // overlay hides until ShutdownHdmiPrShell. Only release input focus here.
 if(pr_shell_descriptor_!=nullptr) {
  SetSessionDisplayInputFocus(false);
  return {};
 }
 // The owner retires a scanout allocation with REAP, which retires a live
 // HPS window first and answers EAGAIN while its guest ports run. A running
 // window machine therefore keeps its session display until it stops, which
 // quiesces the machine and releases the window before the menu's revoke.
	if(hps_window_&&hps_window_->IsOpen())
  return {ErrorCode::busy,"a running HPS-window machine keeps its session display until it stops","menu"};
 const Error revoked=RevokeMenuWindow();
 MenuDisplayInfo info;
 const Error error=menu_display_->Quiesce(deadline,desc,&info);
 menu_status_.available=false;
 if(!error.ok()||!revoked.ok()){
  menu_status_.error=revoked.ok()?error:revoked;
  SetSessionDisplayInputFocus(true);return menu_status_.error;
 }
 // Hiding the plane moves the committed sequence too, so the verdict stops
 // describing it here just as it does on a present.
 menu_status_.displayed_sequence=info.displayed_sequence;
 menu_status_.live.scanout_frame=MenuScanoutFrame::unknown;
 SetSessionDisplayInputFocus(false);menu_underflow_streak_=0;
 return {};
}

HardwareResult NativeHardware::ConfigureMenuPackage(const std::string& directory,const std::string& id)
{
 std::unique_ptr<AdmittedCorePackage> package;Error error=AdmitCorePackage(directory,id,&package);
 if(!error.ok())return {error,false,""};
 error=CheckMenu(package->info().descriptor,platform_);if(!error.ok())return {error,false,""};
 const auto result=LoadCoreInternal(std::move(package),0,true);
 if(result.error.ok()){
  menu_directory_=directory;menu_package_id_=id;
  menu_underflow_streak_=0;menu_reactivations_=0;menu_reactivation_window_start_=0;
  menu_seen_good_=false;
  // A new configuration is a new display: forget what the old one was
  // failing with. The program itself set the settle deadline.
  menu_health_budget_logged_=false;menu_health_reactivated_for_.clear();
  menu_health_unrecoverable_.clear();
 }
 else if(result.mutation_attempted){menu_directory_.clear();menu_package_id_.clear();menu_status_.available=false;menu_status_.error=result.error;}
 return result;
}
HardwareResult NativeHardware::LoadIdle()
{
 menu_seen_good_=false;
 if(!menu_directory_.empty()) {
  std::unique_ptr<AdmittedCorePackage> package;Error error=AdmitCorePackage(menu_directory_,menu_package_id_,&package);
  HardwareResult result;
  if(error.ok())error=CheckMenu(package->info().descriptor,platform_);
  if(error.ok())result=LoadCoreInternal(std::move(package),0,true);else result={error,false,""};
  // Keep the MENU target for save retries. A DS session also retains
  // its backup across revision conflicts and transport errors.
  if(result.error.ok()||result.error.code==ErrorCode::save_failed||
     (nds_loader_&&nds_loader_->active()))return result;
  menu_directory_.clear();menu_package_id_.clear();
  const auto fallback=LoadSplashIdle();menu_status_.available=false;menu_status_.error=result.error;
  return fallback;
 }
 return LoadSplashIdle();
}
HardwareResult NativeHardware::LoadSplashIdle()
{
 // The splash recipe programs a Cyclone V image and its Linux-owned I2C
 // transmitter. DE25 needs its own managed idle package before startup opens.
 if (platform_ != NativePlatform::de10_nano)
  return {{ErrorCode::unsupported_interface, "DE25 managed idle profile is unavailable", "admission"}, false, ""};
	const Error revoked = RevokeMenuWindow();
	if (!revoked.ok()) return {WithPhase(revoked, "quiesce"), true, ""};
	// Startup/fault/failed-launch cleanup deliberately has no save side effect.
	core_data_file_.reset();
	core_snapshot_.clear();
	core_data_flushed_ = false;
	durable_data_ = {};
	const Error input_error = StopInput(Deadline(clock_, timeouts_.core_io_ms));
	Artifact artifact;
	Error error = OpenRBFArtifact(idle_rbf_, opener_, &artifact);
	log_.Write({"start", "", "", "preflight", error});
	if (!error.ok()) return {input_error.ok() ? error : input_error, false, ""};
	const VideoQuiesceResult quiesced = idle_video_.Quiesce(
		Deadline(clock_, timeouts_.video_ms));
	error = quiesced.error;
	log_.Write({"start", "", "", "hdmi_quiesce", error});
	if (!error.ok()) return {input_error.ok() ? error : input_error,
		quiesced.mutation_attempted, ""};
	bool quiesce_mutation = quiesced.mutation_attempted;
	if (active_driver_ != nullptr && !menu_unsafe_) {
		const auto deadline = Deadline(clock_, timeouts_.core_io_ms);
		const CoreDriverResult driver = active_driver_->Quiesce(active_context_, deadline);
		quiesce_mutation = quiesce_mutation || driver.mutation_attempted;
		log_.Write({"start", "", "", "driver_quiesce", driver.error});
		StopAtapiCdService();
		StopMpu401Service();
		StopNetService();
		StopSerialService();
		if (driver.error.ok()) {
			const Error coh = ReleaseCoherentArena("start", "", "");
			if (!coh.ok()) return {WithPhase(coh, "quiesce"), true, driver.observed_core};
			const Error window = ReleaseHpsWindow("start", "", "", true, deadline);
			if (!window.ok()) return {WithPhase(window, "quiesce"), true, driver.observed_core};
		}
  if(!driver.error.ok()) {
   if(!menu_status_.available)return {input_error.ok()?driver.error:input_error,quiesce_mutation,driver.observed_core};
   menu_unsafe_=true;menu_status_.error=driver.error;
  }
	}
	{
		// The idle image replaces a window machine as a core does.
		StopAtapiCdService();
		StopMpu401Service();
		StopNetService();
		StopSerialService();
		const Error coh_blocked = ReleaseCoherentArena("start", "", "");
		if (!coh_blocked.ok()) return {WithPhase(coh_blocked, "quiesce"), quiesce_mutation, ""};
		const Error blocked = ReleaseHpsWindow("start", "", "");
		if (!blocked.ok()) return {WithPhase(blocked, "quiesce"), quiesce_mutation, ""};
	}
	const NativeResult programmed = fpga_.Program(artifact,
		idle_recipe_.programming_profile,
		Deadline(clock_, timeouts_.program_ms));
	ObserveProgram("start", programmed);
	error = programmed.error.ok() ? Error{} : ProgramError(programmed.error);
	log_.Write({"start", "", "", "program", error});
	if (!error.ok()) {
		if (programmed.mutation_attempted) ForgetActiveCore();
		return {input_error.ok() ? error : input_error,
			quiesce_mutation || programmed.mutation_attempted, ""};
	}
 ForgetMediaData();
 ForgetAtaDisk();
 ForgetPc386Floppies();
 ForgetPc386Cd();
 menu_unsafe_=false;session_display_focused_=false;
 if(menu_status_.session)menu_status_={};else menu_status_.available=false;
 menu_audio_=false;
	const VideoResult video = idle_video_.BringUp(idle_recipe_,
		Deadline(clock_, timeouts_.video_ms));
	if (!video.error.ok())
		return {input_error.ok() ? CoreIoError(video.error) : input_error,
			true, video.observed_core};
	active_driver_ = ResolveDriver(idle_recipe_.programming_profile);
	active_package_.reset();
	active_context_ = {};
	active_context_.expected_core = idle_recipe_.expected_core;
	has_active_input_recipe_ = false;
	return {input_error, true, video.observed_core};
}


Error NativeHardware::RevokeMenuWindow()
{
 if(!menu_revoke_error_.ok())return menu_revoke_error_;
 const Error error=menu_window_?menu_window_->Revoke():Error{};
 if(!error.ok()) {
  menu_revoke_error_=error;
  menu_unsafe_=true;menu_status_.available=false;menu_status_.error=error;
 }
 return error;
}
const CoreDescriptor* NativeHardware::ActiveSessionDescriptor() const
{
 return active_package_ ? &active_package_->info().descriptor : pr_shell_descriptor_.get();
}
void NativeHardware::SetSessionDisplayInputFocus(bool launcher_focus)
{
 session_display_focused_=launcher_focus;
 const CoreDescriptor* desc=ActiveSessionDescriptor();
 if(input_delivery_enabled_&&desc&&RequiresFesGamepad(*desc)) {
  const bool enabled=!launcher_focus;
  input_delivery_enabled_->store(enabled);
  input_.SetButtonDeliveryEnabled(enabled);
 }
}
namespace {
bool ReadIdleDisplayLiveStatus(MenuDisplay* menu_display,CoreVideoBringup& game_video,
 Clock& clock,std::uint32_t core_io_ms,MenuDisplayLive* live,Error* display_error)
{
 if(display_error)*display_error={};
 const auto deadline=Deadline(clock,core_io_ms);
 MenuDisplayInfo info;
 const Error error=menu_display->ReadInfo(deadline,&info);
 if(!error.ok()){if(display_error)*display_error=error;return false;}
 live->read=true;
 live->enabled=info.enabled&&info.configured;
 live->faulted=info.faulted;live->quiesced=info.quiesced;
 live->displayed_sequence=info.displayed_sequence;live->underflows_total=info.underflows;
 VideoLinkHealth link;
 const Error link_error=game_video.ReadLinkHealth(deadline,&link);
 if(!link_error.ok())return link_error.code==ErrorCode::unsupported_interface;
 live->link=true;
 live->hot_plug=(link.status&adv7513::kStatusHpd)!=0;
 live->rx_sense=(link.status&adv7513::kStatusMonitorSense)!=0;
 live->pll_lock=(link.pll&adv7513::kPllLocked)!=0;
 live->vic=std::uint8_t(link.vic_raw>>adv7513::kVicShift);
 return true;
}
}
// Reads the live display registers and, when the board owns the
// transmitter, the ADV7513's link, PLL lock and detected mode. A board with
// no transmitter has a valid display-only sample; a failed read from an owned
// transmitter makes the sample incomplete.
bool NativeHardware::ReadIdleDisplayLive(MenuDisplayLive* live)
{
 return ReadIdleDisplayLiveStatus(menu_display_,game_video_,clock_,timeouts_.core_io_ms,live,nullptr);
}
void NativeHardware::LogIdleDisplayLive(const MenuDisplayLive& live)
{
 log_.Write({"menu_display_health","","fes.menu","scanout",
  {ErrorCode::none,std::string("read=")+(live.read?"1":"0")+
   " enabled="+(live.enabled?"1":"0")+" faulted="+(live.faulted?"1":"0")+
   " quiesced="+(live.quiesced?"1":"0")+
   " displayed_sequence="+std::to_string(live.displayed_sequence)+
   " scanout_frame="+MenuScanoutFrameName(live.scanout_frame)+
   " underflows_total="+std::to_string(live.underflows_total)+
   " link="+(live.link?"1":"0")+" hpd="+(live.hot_plug?"1":"0")+
   " rx_sense="+(live.rx_sense?"1":"0")+" pll_lock="+(live.pll_lock?"1":"0")+
   " vic="+std::to_string(live.vic)}});
}
// A confirmed present proves only that one frame reached scanout. Nothing
// re-read the display or the transmitter afterwards, so an idle Home that
// stopped being scanned out stayed invisible to every log. This is that
// missing re-read, paced to about once a second and never on a present.
Error NativeHardware::CheckIdleDisplayHealth()
{
 // IdleDisplayHealthDue carries both the idle-menu-only condition and the
 // pacing, so the runtime can ask the same question without fencing frames.
 if(!IdleDisplayHealthDue())return {};
 menu_health_checked_=true;menu_health_checked_at_=clock_.NowMs();
 MenuDisplayLive live;
 // A register that could not be read is not evidence of a lost scanout.
 // Reprogramming the menu because a bus call failed would be its own fault
 // loop, so an unreadable display or transmitter only logs, once per streak.
 // It changes nothing published either: the live member stays what the
 // registers last answered, because overwriting a measured sample with an
 // unmeasured one would also retract a give-up that is still in force. A
 // client that had stopped presenting into an abandoned loss would then see
 // no live reads at all, find its own cached sequence unchanged, call that
 // healthy and start presenting again -- into the loss the runtime gave up
 // on.
 Error read_error;
 if(!ReadIdleDisplayLiveStatus(menu_display_,game_video_,clock_,timeouts_.core_io_ms,&live,&read_error)) {
  if(!read_error.ok()&&platform_==NativePlatform::de25_nano&&menu_window_&&menu_window_->FrameMapping()) {
   live={};
   live.read=true;
   live.enabled=false;
   live.faulted=true;
   live.quiesced=false;
   live.displayed_sequence=menu_status_.displayed_sequence;
   live.underflows_total=menu_status_.live.underflows_total;
   live.scanout_frame=MenuScanoutFrame::unknown;
   menu_status_.live=live;
   menu_health_sampled_=true;
   menu_health_read_failed_=false;
   menu_health_sequence_mismatch_=false;
   LogIdleDisplayLive(live);
   const std::string lost="DE25 MENU allocation is unready";
   const Error failure={read_error.code==ErrorCode::none?ErrorCode::io_failed:read_error.code,
    read_error.message.empty()?lost:read_error.message,"menu"};
   if(lost==menu_health_unrecoverable_) {
    menu_status_.live.recovery_abandoned=true;
    menu_status_.available=false;
    menu_status_.error=failure;
    return {};
   }
   if(lost==menu_health_reactivated_for_) {
    menu_health_unrecoverable_=lost;
    menu_health_reactivated_for_.clear();
    menu_status_.live.recovery_abandoned=true;
    menu_status_.available=false;
    menu_status_.error=failure;
    log_.Write({"menu_display_health","","fes.menu","latched",
     {ErrorCode::none,"reactivation did not clear it, so no further reactivation for: "+lost}});
    return {};
   }
   if(!MenuReactivationAllowed()) {
    menu_status_.live.recovery_abandoned=true;
    menu_status_.available=false;
    menu_status_.error=failure;
    if(!menu_health_budget_logged_) {
     menu_health_budget_logged_=true;
     log_.Write({"menu_display_health","","fes.menu","budget",
      {ErrorCode::none,"idle display reactivation budget is exhausted: "+lost}});
    }
    return {};
   }
   menu_health_budget_logged_=false;
   menu_health_reactivated_for_=lost;
   log_.Write({"menu_display_health","","fes.menu","present",failure});
   return FailMenuPresent(failure);
  }
  if(!menu_health_read_failed_){menu_health_read_failed_=true;LogIdleDisplayLive(live);}
  return {};
 }
 menu_health_read_failed_=false;
 std::string lost;
 if(!live.enabled)lost="menu scanout is disabled";
 else if(live.faulted)lost="menu scanout reports a fault";
 else if(live.quiesced)lost="menu scanout is quiesced";
 else if(live.displayed_sequence!=menu_status_.displayed_sequence)
  lost="menu scanout no longer shows the committed frame";
 else if(live.link&&!live.pll_lock)lost="menu pixel PLL is unlocked";
 else if(live.link&&!live.rx_sense)lost="menu HDMI sink sense is lost";
 else if(live.link&&live.vic!=adv7513::kVic720p60)lost="menu HDMI mode is not 720p60";
 // The verdict, published where it was made. live.displayed_sequence and
 // menu_status_.displayed_sequence were both read inside this one check, so
 // this is the only place the two can honestly be compared; a client holding
 // a sample from up to a second ago and its own newest present is comparing
 // two instants and would call every present a loss.
 //
 // It is the comparison itself, not which reason won the chain above. A
 // disabled, faulted or quiesced display is tested first and would otherwise
 // publish "matching" -- "scanout is showing the committed frame" -- beside a
 // sample that says the plane is off, which is false in the log and false to
 // anything that reads the member. The chain decides recovery; this decides
 // only what the two sequence numbers said.
 const bool mismatch=live.displayed_sequence!=menu_status_.displayed_sequence;
 live.scanout_frame=mismatch?MenuScanoutFrame::mismatched:MenuScanoutFrame::matching;
 // The raw displayed sequence advances with every present, so including it
 // here would emit a line on every tick of an animating menu. The log records
 // it; only a health transition, or the verdict flipping, is a change worth a
 // line.
 // The first measured sample after programming is always worth a line: the
 // reset baseline is all-zero, so a display that reads back all-zero matches
 // it exactly and would otherwise be logged neither now nor on any identical
 // later tick.
 const bool changed=!menu_health_sampled_||live.link!=menu_status_.live.link||
  live.enabled!=menu_status_.live.enabled||live.faulted!=menu_status_.live.faulted||
  live.quiesced!=menu_status_.live.quiesced||live.rx_sense!=menu_status_.live.rx_sense||
  live.hot_plug!=menu_status_.live.hot_plug||live.pll_lock!=menu_status_.live.pll_lock||
  live.vic!=menu_status_.live.vic||mismatch!=menu_health_sequence_mismatch_;
 menu_status_.live=live;menu_health_sequence_mismatch_=mismatch;menu_health_sampled_=true;
 if(changed)LogIdleDisplayLive(live);
 if(lost.empty()) {
  NoteMenuGood();
  // A healthy read ends every streak and clears the latch, so a loss that
  // really does come back is treated as new.
  menu_health_budget_logged_=false;menu_health_settling_.clear();
  menu_health_reactivated_for_.clear();menu_health_unrecoverable_.clear();
  return {};
 }
 // PLL lock, Rx sense and the detected VIC settle over several frames after
 // the pixel stream restarts. One reading of them is not a lost scanout;
 // two consecutive readings of the same loss are. The display registers
 // need no such window: they report their own state immediately.
 const bool settling=live.link&&(lost=="menu pixel PLL is unlocked"||
  lost=="menu HDMI sink sense is lost"||lost=="menu HDMI mode is not 720p60");
 if(settling&&menu_health_settling_!=lost){menu_health_settling_=lost;return {};}
 if(!settling)menu_health_settling_.clear();
 // A reactivation that did not clear its own reason will not clear it next
 // time either. Latch it once rather than reprogramming the idle Home twice
 // every ten minutes for the rest of the kit's uptime.
 // Every give-up below publishes itself in the live sample. A client that
 // sees an unhealthy display and no such flag may present to force recovery;
 // once the runtime has stopped trying, presenting only spends the budget
 // this policy is protecting, so the status has to say so.
 if(lost==menu_health_unrecoverable_){menu_status_.live.recovery_abandoned=true;return {};}
 if(lost==menu_health_reactivated_for_) {
  menu_health_unrecoverable_=lost;menu_health_reactivated_for_.clear();
  menu_status_.live.recovery_abandoned=true;
  log_.Write({"menu_display_health","","fes.menu","latched",
   {ErrorCode::none,"reactivation did not clear it, so no further reactivation for: "+lost}});
  return {};
 }
 const Error failure={ErrorCode::io_failed,lost,"menu"};
 // The bounded budget is the whole recovery policy. Exhausted, the display
 // stays exactly as it is: a reprogram loop is worse than a black screen
 // that the kit log now names.
 if(!MenuReactivationAllowed()) {
  menu_status_.live.recovery_abandoned=true;
  if(!menu_health_budget_logged_) {
   menu_health_budget_logged_=true;
   log_.Write({"menu_display_health","","fes.menu","budget",
    {ErrorCode::none,"idle display reactivation budget is exhausted: "+lost}});
  }
  return {};
 }
 menu_health_budget_logged_=false;menu_health_reactivated_for_=lost;
 log_.Write({"menu_display_health","","fes.menu","present",failure});
 return FailMenuPresent(failure);
}
// Cheap enough for the runtime to ask before it fences out menu frames: it
// reads a timestamp and touches no bus. The idle menu only. A session plane
// belongs to a running machine: its display is owned by that session and is
// never read or reprogrammed from here.
bool NativeHardware::IdleDisplayHealthDue() const
{
 if(!menu_display_||!menu_status_.available||menu_status_.session||menu_unsafe_||
  menu_directory_.empty()||active_package_==nullptr)
  return false;
 return !menu_health_checked_||clock_.NowMs()-menu_health_checked_at_>=kMenuHealthIntervalMs;
}
void NativeHardware::NoteMenuGood()
{
 menu_good_until_=clock_.NowMs();
 if(!menu_seen_good_){menu_seen_good_=true;menu_good_since_=menu_good_until_;}
}
bool NativeHardware::MenuReactivationAllowed()
{
 const auto now=clock_.NowMs();
 if(platform_==NativePlatform::de25_nano&&menu_seen_good_&&menu_good_until_-menu_good_since_>=kMenuSteadyMs)
  menu_reactivation_window_start_=0;
 if(menu_reactivation_window_start_==0||now-menu_reactivation_window_start_>=kMenuReactivationWindowMs){
  menu_reactivation_window_start_=now;menu_reactivations_=0;
 }
 return menu_reactivations_<kMenuReactivationLimit;
}
Error NativeHardware::FailMenuPresent(const Error& error)
{
 if(menu_status_.session) {
  // Record the publication failure before retirement can add a second error.
  log_.Write({"session_display","","","present",error});
  menu_underflow_streak_=0;menu_status_.available=false;
  // Both RevokeMenuWindow and menu_display_->Quiesce call the owner's REAP
  // on DE25, which retires a live HPS window first and answers EAGAIN while
  // its guest ports run, latching revoke_failed and stranding Stop. Keep the
  // scanout allocation pinned and the plane unavailable until Stop quiesces
  // the machine and releases the window before the menu's revoke.
	  if((hps_window_&&hps_window_->IsOpen())||coherent_arena_fd_>=0||coherent_arena_poisoned_||pr_shell_descriptor_!=nullptr) {
   menu_status_.error=error;
   SetSessionDisplayInputFocus(true);
   return menu_status_.error;
  }
  const Error revoked=RevokeMenuWindow();
  menu_status_.error=revoked.ok()?error:revoked;
  // The only physical recovery is disabling this plane. Never execute hold,
  // program another core, or spend the idle-menu reactivation budget here.
  MenuDisplayInfo info;
  const Error drained=menu_display_->Quiesce(Deadline(clock_,timeouts_.core_io_ms),
   active_package_?&active_package_->info().descriptor:nullptr,&info);
  SetSessionDisplayInputFocus(!drained.ok());
  if(drained.ok()){
   menu_status_.displayed_sequence=info.displayed_sequence;
   menu_status_.live.scanout_frame=MenuScanoutFrame::unknown;
  }
  if(!drained.ok())menu_status_.error={menu_status_.error.code,menu_status_.error.message+"; session display quiesce failed: "+drained.message,"menu"};
  return menu_status_.error;
 }
 // The runtime's present failure path calls LoadIdle. Keeping the package
 // selects menu reactivation; clearing it selects splash. The counter resets
 // on that program, so the streak does not carry into the new image.
 const Error revoked=RevokeMenuWindow();
 menu_underflow_streak_=0;menu_status_.available=false;menu_status_.error=revoked.ok()?error:revoked;
 if(!revoked.ok()){menu_directory_.clear();menu_package_id_.clear();return revoked;}
 if(!menu_directory_.empty()&&MenuReactivationAllowed()){++menu_reactivations_;return error;}
 menu_unsafe_=true;menu_directory_.clear();menu_package_id_.clear();return error;
}
Error NativeHardware::ShareMenuWindow(int* fd)
{
 if(!menu_status_.available||menu_unsafe_||!menu_window_)
  return {ErrorCode::busy,"menu presentation unavailable","menu"};
 const Error error=menu_window_->Share(fd);
 if(!error.ok()&&platform_==NativePlatform::de25_nano&&menu_window_->FrameMapping()&&
    error.message.find("DE25 MENU cannot share an unready allocation")==0) {
  menu_status_.available=false;
  menu_status_.error=error;
  if(menu_status_.live.read) {
   menu_status_.live.enabled=false;
   menu_status_.live.faulted=true;
   menu_status_.live.scanout_frame=MenuScanoutFrame::unknown;
  }
 }
 return error;
}
Error NativeHardware::CaptureMenuFrame(CapturedFrame* result)
{
 if(!result) return {ErrorCode::invalid_request,"missing MENU frame output","capture"};
 *result={};
#if defined(__linux__)
 const auto capture_monotonic_ns=[]() -> std::uint64_t {
  struct timespec ts {};
  if(clock_gettime(CLOCK_MONOTONIC,&ts)==0)
   return static_cast<std::uint64_t>(ts.tv_sec)*1000000000ull+
          static_cast<std::uint64_t>(ts.tv_nsec);
  return static_cast<std::uint64_t>(
   std::chrono::duration_cast<std::chrono::nanoseconds>(
    std::chrono::steady_clock::now().time_since_epoch()).count());
 };
 if(platform_!=NativePlatform::de25_nano||!menu_status_.available||menu_unsafe_||!menu_window_)
  return {ErrorCode::unsupported_target,"DE25 MENU display unavailable","capture"};
 if(menu_status_.geometry.width==0||menu_status_.geometry.height==0)
  return {ErrorCode::busy,"DE25 MENU has no displayed frame","capture"};
 if(menu_status_.displayed_sequence==0) {
  // DE25 MENU activation submits and verifies two black bootstrap frames,
  // which the board adapter hides from the logical sequence. Expose that
  // validated initial black state so capture clients can observe the
  // safe-black screen before the presenter submits its first frame.
  MenuDisplayInfo info;
  const Error observed=menu_display_->PollScanout(Deadline(clock_,timeouts_.core_io_ms),&info);
  if(!observed.ok())return observed;
  if(!info.configured||!info.enabled||info.pending||info.quiesced||info.faulted||
     info.displayed_sequence!=0||info.underflows!=0||
     info.pixel_format!=generated::FesApplicationMenuPixelFormat||
     info.geometry.width!=menu_status_.geometry.width||
     info.geometry.height!=menu_status_.geometry.height||
     info.geometry.stride!=menu_status_.geometry.stride)
   return {ErrorCode::busy,"DE25 MENU has no validated initial black frame","capture"};
  result->source="menu";
  result->capture_format="bgrx8888";
  result->width=info.geometry.width;
  result->height=info.geometry.height;
  result->stride=info.geometry.width*3u;
  result->sequence=0;
  result->monotonic_ns=capture_monotonic_ns();
  result->rgb24.assign(std::size_t(info.geometry.width)*std::size_t(info.geometry.height)*3u,'\0');
  return {};
 }
 int fd=-1;
 Error err=ShareMenuWindow(&fd);
 if(!err.ok()) return err;
 if(fd<0) return {ErrorCode::io_failed,"DE25 MENU descriptor missing","capture"};
 struct FdGuard {
  int fd;
  ~FdGuard(){ if(fd>=0) close(fd); }
 } guard{fd};

 for(unsigned attempt=0;attempt<3;++attempt) {
  fes_de25_dma_info info{};
  if(ioctl(fd,FES_DE25_DMA_INFO,&info)<0)
   return {ErrorCode::io_failed,"DE25 MENU info failed","capture"};
  if(info.version!=FES_DE25_DMA_ABI_VERSION||info.state!=FES_DE25_DMA_EXPOSED||
     info.displayed_sequence==0||info.displayed_slot>=info.slots||
     info.width==0||info.width>1280||info.height==0||info.height>720||
     info.stride<info.width*4u)
   return {ErrorCode::busy,"DE25 MENU has no healthy displayed frame","capture"};
  const std::uint64_t slot_offset=std::uint64_t(info.displayed_slot)*std::uint64_t(info.slot_bytes);
  const std::uint64_t frame_span=std::uint64_t(info.height-1u)*std::uint64_t(info.stride)+
                                 std::uint64_t(info.width)*4u;
  if(info.slot_bytes<frame_span||slot_offset+frame_span>info.allocation_bytes)
   return {ErrorCode::io_failed,"DE25 MENU slot geometry out of range","capture"};

  fes_de25_dma_info before{};
  before.version=info.version;
  before.generation=info.generation;
  if(ioctl(fd,FES_DE25_DMA_POLL,&before)<0)
   return {ErrorCode::io_failed,"DE25 MENU poll before copy failed","capture"};
  if(before.displayed_sequence!=info.displayed_sequence||
     before.displayed_slot!=info.displayed_slot)
   continue;

  void* mapping=mmap(nullptr,info.allocation_bytes,PROT_READ,MAP_SHARED,fd,0);
  if(mapping==MAP_FAILED)
   return {ErrorCode::io_failed,"cannot map DE25 MENU for readback","capture"};
  const auto* base=static_cast<const unsigned char*>(mapping)+slot_offset;
  std::string rgb24(std::size_t(info.width)*std::size_t(info.height)*3u,'\0');
  // The mapping is uncached: every load from it goes to DRAM, so take whole rows.
  std::vector<unsigned char> row(std::size_t(info.width)*4u);
  for(std::uint32_t y=0;y<info.height;++y) {
   std::memcpy(row.data(),base+std::size_t(y)*info.stride,row.size());
   const unsigned char* src=row.data();
   char* dst=&rgb24[std::size_t(y)*info.width*3u];
   for(std::uint32_t x=0;x<info.width;++x) {
    dst[0]=static_cast<char>(src[2]);
    dst[1]=static_cast<char>(src[1]);
    dst[2]=static_cast<char>(src[0]);
    src+=4;
    dst+=3;
   }
  }
  const int unmapped=munmap(mapping,info.allocation_bytes);
  if(unmapped!=0)
   return {ErrorCode::io_failed,"could not unmap DE25 MENU","capture"};

  fes_de25_dma_info after{};
  after.version=info.version;
  after.generation=info.generation;
  if(ioctl(fd,FES_DE25_DMA_POLL,&after)<0)
   return {ErrorCode::io_failed,"DE25 MENU poll after copy failed","capture"};
  if(after.generation!=info.generation||
     after.displayed_slot!=info.displayed_slot||
     after.displayed_sequence!=info.displayed_sequence)
   continue;

  result->source="menu";
  result->capture_format="bgrx8888";
  result->width=info.width;
  result->height=info.height;
  result->stride=info.width*3u;
  result->sequence=info.displayed_sequence;
  result->monotonic_ns=capture_monotonic_ns();
  result->rgb24=std::move(rgb24);
  return {};
 }
 return {ErrorCode::busy,"displayed DE25 MENU frame changed during readback","capture"};
#else
 return {ErrorCode::unsupported_target,"DE25 MENU frame capture requires Linux","capture"};
#endif
}
Error NativeHardware::MenuBackSlot(std::uint8_t* slot) const
{
 if(!slot||!menu_status_.available||menu_unsafe_||!menu_display_||!menu_window_)
  return {ErrorCode::busy,"menu presentation unavailable","menu"};
 *slot=std::uint8_t(menu_slot_^1);return {};
}
Error NativeHardware::PresentMenuSlot(std::uint8_t slot,const MenuDraw& draw,MenuDisplayInfo* output)
{
 return PresentMenuSlotInternal(slot,draw,200,false,output);
}
Error NativeHardware::PresentMenuSlotPaced(std::uint8_t slot,std::uint32_t poll_us,MenuDisplayInfo* output)
{
 const std::uint32_t clamped=std::max<std::uint32_t>(10,std::min<std::uint32_t>(5000,poll_us));
 return PresentMenuSlotInternal(slot,MenuDraw{},clamped,true,output);
}
Error NativeHardware::PollMenuScanout(MenuDisplayInfo* output)
{
 if(!output||!menu_status_.available||menu_unsafe_||!menu_display_)
  return {ErrorCode::busy,"menu presentation unavailable","menu"};
 return menu_display_->PollScanout(Deadline(clock_,timeouts_.core_io_ms),output);
}
Error NativeHardware::SetCpuHdmiPresenterSuppressed(bool suppressed)
{
 if(!menu_status_.session||!menu_display_)return {};
 return menu_display_->SetPresenterSuppressed(suppressed,Deadline(clock_,timeouts_.core_io_ms));
}
Error NativeHardware::SetCpuHdmiScanoutCrop(bool crop_960)
{
 if(!menu_status_.session||!menu_display_)
  return {ErrorCode::unsupported_interface,"CPU HDMI scanout crop unsupported","menu"};
 return menu_display_->SetScanoutCrop(crop_960,Deadline(clock_,timeouts_.core_io_ms));
}
Error NativeHardware::CpuHdmiPictureShape(std::uint16_t* arx,std::uint16_t* ary,std::uint8_t* rotation)
{
 auto* driver=ResolveDriver(ProgrammingProfile::de25_mister_shell_v1);
 if(!driver||active_driver_!=driver)
  return {ErrorCode::unsupported_interface,"picture shape unavailable","menu"};
 return static_cast<De25MisterShellCoreDriver*>(driver)->PictureShape(arx,ary,rotation);
}
std::string NativeHardware::PausedButton() const
{
 // Only a running arcade game sets it, so the active driver need not be asked for.
 const auto* driver=ResolveDriver(ProgrammingProfile::de25_mister_shell_v1);
 return driver?static_cast<const De25MisterShellCoreDriver*>(driver)->PausedButton():std::string();
}
PadActions NativeHardware::GamepadActions() const
{
 const auto* driver=ResolveDriver(ProgrammingProfile::de25_mister_shell_v1);
 return driver?driver->GamepadActions():PadActions();
}
Error NativeHardware::PlayMenuAudio(const std::int16_t* pcm48k_stereo,std::size_t frames)
{
 if(!pcm48k_stereo||frames==0u)return {};
 if(!menu_status_.available||menu_status_.session||menu_unsafe_||!menu_display_||!menu_audio_)
  return {ErrorCode::unsupported_interface,"menu audio unavailable","menu"};
 return menu_display_->PlayMenuAudio(pcm48k_stereo,frames,Deadline(clock_,timeouts_.core_io_ms));
}
Error NativeHardware::PresentMenuSlotInternal(std::uint8_t slot,const MenuDraw& draw,std::uint32_t poll_us,bool paced_scanout,MenuDisplayInfo* output)
{
 if(!output||!menu_status_.available||menu_unsafe_||!menu_display_||!menu_window_)
  return {ErrorCode::busy,"menu presentation unavailable","menu"};
 // Scanout is reading the other slot, so a wrong slot is a client error,
 // refused before it can reach the display.
 if(slot!=std::uint8_t(menu_slot_^1))return {ErrorCode::invalid_request,"menu commit names the displayed slot","menu"};
 // A list needs the blitter's grant. That grant takes CPU frames until a list
 // has run, then only lists: a CPU frame's write-back leaves its lines valid
 // in the PL310, and a CPU write over what the blitter drew could make such a
 // stale line dirty and evict it over the blitter's pixels.
 if(draw.blit?!menu_status_.blitter:menu_status_.blitted)
  return {ErrorCode::invalid_request,draw.blit?"menu grant has no blitter":"menu grant takes only lists after its first list","menu"};
 const auto deadline=Deadline(clock_,timeouts_.core_io_ms);
 MenuDisplayInfo info;Error error=paced_scanout?menu_display_->PollScanout(deadline,&info):menu_display_->ReadInfo(deadline,&info);
 // History accumulated before this present is not a reason to reject it.
 const auto baseline=error.ok()?info.underflows:0;
 if(error.ok()&&(!info.enabled||!info.configured||info.pending||info.quiesced||info.faulted||
  info.displayed_sequence!=menu_status_.displayed_sequence))
  error={ErrorCode::io_failed,"menu slot ownership or scanout state changed","menu"};
 if(error.ok()&&info.displayed_sequence==std::numeric_limits<std::uint32_t>::max())
  error={ErrorCode::io_failed,"menu sequence exhausted","menu"};
 const auto sequence=info.displayed_sequence+1;
 using Steady=std::chrono::steady_clock;
 const auto micros=[](Steady::time_point from,Steady::time_point to){
  return std::uint32_t(std::chrono::duration_cast<std::chrono::microseconds>(to-from).count());};
 MenuBlitState blit;
 if(error.ok()&&draw.blit) {
  error=menu_display_->ReadBlit(deadline,&blit);
  if(error.ok()&&(blit.busy||blit.faulted))error={ErrorCode::io_failed,"menu blitter is not idle","menu"};
 }
 // The client wrote through its cached mapping; fpga2sdram bypasses the
 // caches, so its lines reach DDR before the fabric reads them.
 const auto clean_start=Steady::now();
 if(error.ok())error=draw.blit?menu_window_->CleanBlit(draw.first,draw.count,draw.uploaded):menu_window_->Clean(slot,draw.written);
 const auto blit_start=Steady::now();
 if(error.ok()&&draw.blit) {
  const std::uint16_t completed=std::uint16_t(blit.completed+1);
  error=menu_display_->RunBlit(draw.first,draw.count,slot,deadline);
  while(error.ok()) {
   error=menu_display_->ReadBlit(deadline,&blit);if(!error.ok())break;
   if(blit.faulted){error={ErrorCode::io_failed,"menu blitter fault "+std::to_string(blit.fault),"menu"};break;}
   if(blit.completed==completed&&!blit.busy)break;
   if(blit.completed==std::uint16_t(completed-1)&&!blit.busy) {
    // Completion can land between the separate count and state requests.
    // Confirm this ambiguous old-count/idle pair before treating it as a fault.
    MenuBlitState confirmation;
    error=menu_display_->ReadBlit(deadline,&confirmation);if(!error.ok())break;
    if(confirmation.faulted){error={ErrorCode::io_failed,"menu blitter fault "+std::to_string(confirmation.fault),"menu"};break;}
    if(confirmation.completed==completed&&!confirmation.busy){blit=confirmation;break;}
    if(confirmation.completed==std::uint16_t(completed-1)&&!confirmation.busy) {
     error={ErrorCode::io_failed,"menu blitter completion does not match its run","menu"};break;
    }
    blit=confirmation;
   }
   if(blit.completed!=std::uint16_t(completed-1)||!blit.busy){error={ErrorCode::io_failed,"menu blitter completion does not match its run","menu"};break;}
   if(clock_.NowMs()>=deadline){error={ErrorCode::io_failed,"menu blitter completion timed out","menu"};break;}
   std::this_thread::sleep_for(std::chrono::milliseconds(1));
  }
 }
 const auto submit_start=Steady::now();
 if(error.ok())error=menu_display_->Submit(slot,sequence,deadline);
 const auto wait_start=Steady::now();
 while(error.ok()) {
  error=paced_scanout?menu_display_->PollScanout(deadline,&info):menu_display_->ReadInfo(deadline,&info);
  if(!error.ok())break;
  if(!info.enabled||!info.configured||info.quiesced||info.faulted||
   (info.displayed_sequence!=menu_status_.displayed_sequence&&info.displayed_sequence!=sequence)) {
   error={ErrorCode::io_failed,"menu completion or scanout fault","menu"};break;
  }
  if(info.displayed_sequence==sequence&&!info.pending){
   const auto delta=info.underflows>=baseline?info.underflows-baseline:info.underflows;
   // fes_menu_video saturates underflows at 0xffffffff instead of wrapping.
   // A saturated baseline and a saturated completion both subtract to zero,
   // which would reset the streak and accept a stuck scanout.
   const auto saturated=std::numeric_limits<std::uint32_t>::max();
   if(baseline==saturated||info.underflows==saturated||delta>kMenuUnderflowPresentCap){error={ErrorCode::io_failed,"menu underflow exceeded the per-present cap","menu"};break;}
   if(delta>0){if(++menu_underflow_streak_>=kMenuUnderflowSustainPresents){error={ErrorCode::io_failed,"menu underflow persisted across presents","menu"};break;}}
   else menu_underflow_streak_=0;
   // The committed frame has moved, so the last health check's verdict no
   // longer speaks to what is on the wire. Dropping it to unknown is one
   // store next to the one that moves the sequence -- nothing on this path
   // reads a register or takes a lock for it -- and it drops only the
   // verdict: the abandoned flag and the enabled/faulted/quiesced facts
   // stay published, because a client that sees no live reads at all goes
   // back to presenting into a loss the runtime gave up on.
   menu_slot_=slot;menu_status_.displayed_sequence=sequence;menu_status_.underflows=delta;info.underflows=delta;
   menu_status_.live.scanout_frame=MenuScanoutFrame::unknown;
   if(draw.blit)menu_status_.blitted=true;
   NoteMenuGood();
   info.clean_us=micros(clean_start,blit_start);info.blit_us=micros(blit_start,submit_start);
   info.submit_us=micros(submit_start,wait_start);
   info.scanout_wait_us=micros(wait_start,Steady::now());
   *output=info;return {};
  }
  if(clock_.NowMs()>=deadline){error={ErrorCode::io_failed,"menu display completion timed out","menu"};break;}
  std::this_thread::sleep_for(std::chrono::microseconds(poll_us));
 }
 return FailMenuPresent(error);
}

HardwareResult NativeHardware::LoadContainedDevelopmentRBF(const std::string& rbf,
	std::uint64_t generation)
{
	const auto profile = ProgrammingProfile::development_contained_v1;
	Artifact artifact;
	Error error = OpenRBFArtifact(rbf, opener_, &artifact);
	log_.Write({"load_development_rbf", "", "", "preflight", error});
	if (!error.ok()) return {WithPhase(error, "admission"), false, ""};
	const HardwareResult quiesced = QuiesceForReplacement(
		"load_development_rbf", "", "");
	error = quiesced.error;
	if (!error.ok()) return {error, quiesced.mutation_attempted, ""};
	menu_status_.available=false;
	const NativeResult programmed = fpga_.Program(artifact,
		profile,
		Deadline(clock_, timeouts_.program_ms));
	ObserveProgram("load_development_rbf", programmed);
	error = programmed.error.ok() ? Error{} : ProgramError(programmed.error);
	log_.Write({"load_development_rbf", "", "", "program", error});
	if (!error.ok()) {
		if (programmed.mutation_attempted) ForgetActiveCore();
		return {error, quiesced.mutation_attempted ||
			programmed.mutation_attempted, ""};
	}

	ForgetMediaData();
	ForgetAtaDisk();
	ForgetPc386Floppies();
	ForgetPc386Cd();
	CoreDriver* driver = ResolveDriver(profile);
	if (driver == nullptr)
		return {{ErrorCode::unsupported_abi,
			"core driver is unavailable", "compatibility"},
			true, ""};
	CoreDriverContext context;
	context.generation = generation;
	CoreDriverResult identified = driver->Identify(context,
		Deadline(clock_, timeouts_.core_io_ms));
	ObserveIdentify(context.expected_core, identified);
	error = identified.error;
	if (!error.ok() && error.code == ErrorCode::core_mismatch)
		error = WithPhase(std::move(error), "identity");
	else if (!error.ok()) error = CoreIoError(error, "transport");
	log_.Write({"load_development_rbf", "", identified.observed_core,
		"probe", error});
	if (error.ok()) {
		active_driver_ = driver;
		active_package_.reset();
		active_context_ = context;
		has_active_input_recipe_ = false;
	}
	return {error, true, identified.observed_core};
}

} // namespace native
} // namespace mister
