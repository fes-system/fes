// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mister_pce_cd.hpp"
#include "native/atari_st_geometry.hpp"

#include "libmister-runtime/runtime.h"
#include "linux/cpu_hdmi.hpp"
#include "linux/native_capture.hpp"
#include "linux/audio_tap.hpp"
#include "native/diagnostic.hpp"
#include "native/de25_nds_display.hpp"
#include "native/de25_core_contract.hpp"
#include "native/media_data.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_computer.hpp"
#include "native/generated/fes_core.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/fes_mister_shell.hpp"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cerrno>
#include <condition_variable>
#include <ctime>
#include <deque>
#include <mutex>
#include <limits>
#include <thread>
#include <utility>
#if defined(__linux__)
#include <sys/random.h>
#elif defined(__APPLE__)
#include <sys/random.h>
#include <unistd.h>
#endif

namespace mister {
namespace {

// Shared by launch, core-data, Stop, development load, idle recovery and
// menu configure. Only a menu frame being drawn or presented is waited out
// (2s); idle-display reactivation (menu_reactivating_) may run longer on DE25
// and gets 15s. Every other busy reason still rejects immediately afterward.
constexpr std::chrono::milliseconds kMenuFrameMutationWait(2000);
constexpr std::chrono::milliseconds kMenuReactivationWait(15000);

Error Busy(const char* message)
{
	return {ErrorCode::busy, message, "lifecycle"};
}

std::uint64_t CaptureMonotonicNs()
{
#if defined(__linux__)
	struct timespec ts {};
	if (clock_gettime(CLOCK_MONOTONIC, &ts) == 0) {
		return static_cast<std::uint64_t>(ts.tv_sec) * 1000000000ull +
			static_cast<std::uint64_t>(ts.tv_nsec);
	}
#endif
	return static_cast<std::uint64_t>(
		std::chrono::duration_cast<std::chrono::nanoseconds>(
			std::chrono::steady_clock::now().time_since_epoch()).count());
}

Error Invalid(const char* message)
{
	return {ErrorCode::invalid_request, message, "request"};
}

void EmitBusyFence(const char* operation)
{
	EmitFence(kDiagnosticKindFenceOwnership, "warn", operation, false);
}

Error IdleFailure(const Error& cause)
{
	return {ErrorCode::idle_failed,
		cause.message.empty() ? "idle load failed" : cause.message,
		"recovery", cause.expected, cause.observed};
}

bool ValidLibraryGameId(const std::string& id) {
 if(id.empty()||id.size()>256||id.front()=='-'||id.back()=='-')return false;
 bool hyphen=false;
 for(char c:id){if(!((c>='a'&&c<='z')||(c>='0'&&c<='9')||c=='-')||(c=='-'&&hyphen))return false;hyphen=c=='-';}
 return true;
}

Error SaveFailure(const Error& cause)
{
	return {ErrorCode::save_failed,
		cause.message.empty() ? "save persistence failed" : cause.message,
		"save", cause.expected, cause.observed};
}

bool ValidAbsolutePath(const std::string& path)
{
	return !path.empty() && path.size() <= 4095 && path[0] == '/' &&
		path.find('\0') == std::string::npos;
}

bool ValidPackageId(const std::string& value)
{
	if (value.size() != 64) return false;
	for (const unsigned char byte : value)
		if (!((byte >= '0' && byte <= '9') ||
			(byte >= 'a' && byte <= 'f'))) return false;
	return true;
}

bool ValidShellPersona(const std::string& persona)
{
	if (persona.empty() || persona.size() > 128) return false;
	for (const unsigned char ch : persona) {
		const bool ok = (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-';
		if (!ok) return false;
	}
	return true;
}

std::string NewRuntimeInstance()
{
	unsigned char bytes[16] = {};
#if defined(__linux__)
	std::size_t offset = 0;
	while (offset < sizeof(bytes)) {
		const auto count = getrandom(bytes + offset, sizeof(bytes) - offset, GRND_NONBLOCK);
		if (count < 0 && errno == EINTR) continue;
		if (count <= 0) return {};
		offset += static_cast<std::size_t>(count);
	}
#elif defined(__APPLE__)
	if (getentropy(bytes, sizeof(bytes)) != 0) return {};
#else
	// Do not issue a reusable identity on platforms without an entropy source.
	return {};
#endif
	const char hex[] = "0123456789abcdef";
	std::string value;
	value.reserve(32);
	for (const auto byte : bytes) { value.push_back(hex[byte >> 4]); value.push_back(hex[byte & 15]); }
	return value == std::string(32, '0') ? std::string() : value;
}

constexpr char PC386CaptureID[] = "fes.capture.pc386-native";
constexpr char De25NativeCaptureID[] = "fes.capture.de25-native";

bool HasCaptureInterface(const std::vector<SupportedInterface>& interfaces)
{
	return std::any_of(interfaces.begin(), interfaces.end(), [](const SupportedInterface& item) {
		return (item.id == PC386CaptureID || item.id == De25NativeCaptureID) &&
			item.major == 1 && item.minor == 0;
	});
}

bool SameCpuHdmiConfig(const CpuHdmiRequest& a, const CpuHdmiRequest& b, CpuHdmiNdsLayout layout)
{
	if (a.cpu != b.cpu || a.realtime != b.realtime || a.poll_us != b.poll_us) return false;
	// Reconfiguring a filter the DS presenter cannot use must not blank a paused game.
	return layout != CpuHdmiNdsLayout::none ||
		(a.scale == b.scale && a.mode == b.mode && a.stripes == b.stripes && a.crt == b.crt);
}

bool IsDe25PC386CaptureTarget(const CoreDescriptor& descriptor)
{
	return descriptor.target.platform == "de25_nano" &&
		(descriptor.target.programming_profile == "de25-linux-computer-v1" ||
			descriptor.target.programming_profile == "de25-hdmi-pr-shell-v1");
}

bool IsAsciiWordChar(unsigned char ch)
{
	return std::isalnum(ch) || ch == '_';
}

// Identify the exact VCO/C0 clock profile for a DE25 pc386 or pcp5 package so
// the capture reader converts hardware ticks using the active model's PLL clock.
std::string De25PC386CaptureClock(const CoreDescriptor& descriptor)
{
	if (!IsDe25PC386CaptureTarget(descriptor)) return {};
	if (descriptor.core.id == "fes.pcp5") return "de25-pcp5";
	if (descriptor.core.id != "fes.pc386") return {};
	bool seen_sx = false;
	bool seen_dx = false;
	const std::string& desc = descriptor.core.description;
	for (std::size_t i = 0; i < desc.size();) {
		if (!IsAsciiWordChar(static_cast<unsigned char>(desc[i]))) {
			++i;
			continue;
		}
		std::size_t end = i + 1;
		while (end < desc.size() && IsAsciiWordChar(static_cast<unsigned char>(desc[end]))) ++end;
		std::string token;
		token.reserve(end - i);
		for (std::size_t j = i; j < end; ++j)
			token.push_back(static_cast<char>(std::tolower(static_cast<unsigned char>(desc[j]))));
		if (token == "486sx" || token == "i486sx") seen_sx = true;
		else if (token == "486dx" || token == "i486dx") seen_dx = true;
		i = end;
	}
	if (seen_dx && !seen_sx) return "de25-486dx";
	if (seen_sx && !seen_dx) return "de25-486sx";
	return {};
}

void OfferPC386Capture(const CoreDescriptor& descriptor, const std::string& test_reader, SupportedABI& abi)
{
	(void)test_reader;
	bool de10 = descriptor.target.platform == "de10_nano" &&
		descriptor.target.programming_profile == "fes-gp-v1";
	bool de25 = IsDe25PC386CaptureTarget(descriptor);
#if !defined(__linux__) || !defined(__arm__)
	de10 = de10 && !test_reader.empty();
#endif
#if !defined(__linux__) || !defined(__aarch64__)
	de25 = de25 && !test_reader.empty();
#endif
	if ((!de10 && !de25) || abi.id != native::generated::FesComputerABIID ||
		descriptor.abi.major != 1 || descriptor.abi.minor != 1) return;
	// The capture belongs to a pc386 machine, whatever its core id.
	if (std::none_of(descriptor.interfaces.begin(), descriptor.interfaces.end(), [](const CoreInterface& item) {
		return item.id == native::generated::FesComputerInterfacePc386MachineID && item.required && item.major == 1;
	})) return;
	for (const auto& declared : descriptor.interfaces) {
		if (declared.id != PC386CaptureID || declared.required || declared.major != 1 || declared.minor != 0) continue;
		// The protocol projects the intersection of this ABI and the package
		// declaration. Offer the reader only for the active, eligible machine.
		const auto position = std::lower_bound(abi.interfaces.begin(), abi.interfaces.end(), declared.id,
			[](const SupportedInterface& item, const std::string& id) { return item.id < id; });
		if (position == abi.interfaces.end() || position->id != PC386CaptureID)
			abi.interfaces.insert(position, {PC386CaptureID, 1, 0});
		return;
	}
}

bool IsDe25NativeCaptureTarget(const CoreDescriptor& descriptor, const SupportedABI& abi)
{
	if (descriptor.target.platform != "de25_nano") return false;
	if (descriptor.target.programming_profile == "de25-linux-computer-v1") {
		return abi.id == native::generated::FesComputerABIID &&
			descriptor.abi.major == 1 &&
			descriptor.abi.minor <= native::generated::FesComputerABIMinor;
	}
	if (descriptor.target.programming_profile == "de25-mister-shell-v1") {
		return abi.id == native::generated::FesMisterShellABIID &&
			descriptor.abi.major == 1 &&
			descriptor.abi.minor >= 3 &&
			descriptor.abi.minor <= native::generated::FesMisterShellABIMinor;
	}
	if (descriptor.target.programming_profile == "de25-core-v2") {
		return abi.id == "fes.core" && descriptor.abi.major == 2 && descriptor.abi.minor == 0;
	}
	if (descriptor.target.programming_profile == "de25-hdmi-pr-shell-v1") {
		if (abi.id == native::generated::FesComputerABIID) {
			return descriptor.abi.major == 1 &&
				descriptor.abi.minor <= native::generated::FesComputerABIMinor;
		}
		return (abi.id == native::generated::FesApplicationABIID ||
				abi.id == native::generated::FesSimpleComputerABIID ||
				abi.id == native::generated::FesGpABIID) &&
			descriptor.abi.major == 1 && descriptor.abi.minor == 0;
	}
	return false;
}

void OfferDe25NativeCapture(const CoreDescriptor& descriptor, SupportedABI& abi)
{
	if (!IsDe25NativeCaptureTarget(descriptor, abi) ||
		std::none_of(descriptor.interfaces.begin(), descriptor.interfaces.end(), [](const CoreInterface& item) {
			return item.id == "fes.fabric.de25-hps-window" && item.required &&
				item.major == 1 && item.minor == 0;
		})) return;
	for (const auto& declared : descriptor.interfaces) {
		if (declared.id != De25NativeCaptureID || declared.required || declared.major != 1 || declared.minor != 0)
			continue;
		const auto position = std::lower_bound(abi.interfaces.begin(), abi.interfaces.end(), declared.id,
			[](const SupportedInterface& item, const std::string& id) { return item.id < id; });
		if (position == abi.interfaces.end() || position->id != De25NativeCaptureID)
			abi.interfaces.insert(position, {De25NativeCaptureID, 1, 0});
		return;
	}
}

void NegotiateActiveInterfaces(const CoreDescriptor& descriptor, const std::string& test_reader,
	Capabilities& capabilities)
{
	auto& result = capabilities.active_interfaces;
	result.clear();
	for (SupportedABI& abi : capabilities.abis) {
		if (abi.id != descriptor.abi.id || abi.major != descriptor.abi.major ||
			(abi.minor != descriptor.abi.minor &&
				!((abi.id == native::generated::FesComputerABIID ||
					abi.id == native::generated::FesMisterShellABIID) && descriptor.abi.minor < abi.minor))) continue;
		OfferPC386Capture(descriptor, test_reader, abi);
		OfferDe25NativeCapture(descriptor, abi);
		for (const CoreInterface& declared : descriptor.interfaces) {
			for (const SupportedInterface& supported : abi.interfaces) {
				if (declared.id == supported.id &&
					declared.major == supported.major &&
					declared.minor == supported.minor)
					result.push_back(supported);
			}
		}
		break;
	}
	std::sort(result.begin(), result.end(),
		[](const SupportedInterface& left, const SupportedInterface& right) {
			return left.id < right.id;
		});
}

bool RequiresInterface(const CoreDescriptor& descriptor, const char* id)
{
	for (const CoreInterface& interface : descriptor.interfaces)
		if (interface.id == id && interface.required && interface.major == 1 &&
			interface.minor == 0)
			return true;
	return false;
}

bool DeclaresComputerInterface(const CoreDescriptor& descriptor, const char* id)
{
	return descriptor.abi.id == native::generated::FesComputerABIID && RequiresInterface(descriptor, id);
}

// A computer takes a USB keyboard's state as HID rows or key events; a MiSTer
// port with a PS/2 keyboard takes the rows.
bool TakesKeyboardHid(const CoreDescriptor& descriptor)
{
	using namespace native::generated;
	return DeclaresComputerInterface(descriptor, FesComputerInterfaceKeyboardHidID) ||
		DeclaresComputerInterface(descriptor, FesComputerInterfaceKeyboardEventsID) ||
		(descriptor.abi.id == "fes.core" && RequiresInterface(descriptor, "fes.input.keyboard")) ||
		(descriptor.abi.id == FesMisterShellABIID && RequiresInterface(descriptor, FesComputerInterfaceKeyboardHidID));
}

} // namespace

class Runtime::Impl final : public HardwareFaultSink {
 enum class FailureScope { lifecycle, menu_frame };
public:
	Impl(Hardware& hardware, LogSink& log, const std::string* test_instance = nullptr,
		const std::string& test_capture_reader = {})
		: mutex_(), condition_(), hardware_(hardware),
		  log_(log), status_(), faults_(), busy_(false), started_(false),
		  stopping_(false), next_generation_(0), active_generation_(0),
		  pending_fault_generation_(0), test_capture_reader_(test_capture_reader), fault_thread_(&Impl::DrainFaults, this),
		  keyboard_thread_(&Impl::ServiceKeyboard, this),
		  console_thread_(&Impl::ServiceConsole, this)
	{
		instance_ = test_instance ? *test_instance : NewRuntimeInstance();
		hardware_.SetFaultSink(this);
		status_.capabilities = hardware_.capabilities();
	}

	~Impl()
	{
		hardware_.SetFaultSink(nullptr);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			stopping_ = true;
			capture_.Retire();
			audio_tap_.Stop();
			if (cpu_hdmi_active_ || cpu_hdmi_.Running()) {
				(void)cpu_hdmi_.Stop();
				cpu_hdmi_active_ = false;
				cpu_hdmi_overlay_visible_ = false;
			}
			appcore_slots_.Stop();
			faults_.clear();
		}
		condition_.notify_all();
		if (fault_thread_.joinable()) fault_thread_.join();
		if (keyboard_thread_.joinable()) keyboard_thread_.join();
		if (console_thread_.joinable()) console_thread_.join();
	}

	void ReportHardwareFault(HardwareFault fault) override
	{
		if (!fault.error.ok() && fault.error.phase.empty())
			fault.error.phase = "input";
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (stopping_) return;
			if (fault.generation != 0 &&
				fault.generation == active_generation_)
				pending_fault_generation_ = fault.generation;
			faults_.push_back(std::move(fault));
		}
		condition_.notify_all();
	}

	void Log(const std::string& operation, const std::string& system,
		const std::string& core, const std::string& phase, const Error& error = {})
	{
		log_.Write({operation, system, core, phase, error});
	}

	Error Start(const std::string& menu_directory, const std::string& menu_package_id)
	{
		if ((!menu_directory.empty() || !menu_package_id.empty()) &&
			(!ValidAbsolutePath(menu_directory) || !ValidPackageId(menu_package_id)))
			return Invalid("invalid startup menu package request");
		LogRecord rejection;
		bool rejected = false;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || started_) {
				rejection = {"start", "", "", "validate",
					Busy("runtime already started")};
				rejected = true;
			} else {
				busy_ = true;
				started_ = true;
				status_ = FreshStatus(State::starting);
			}
		}
		if (rejected) {
			log_.Write(rejection);
			EmitBusyFence("start");
			return rejection.error;
		}
		Log("start", "", "", "validate");
		Log("start", "", "", "starting");
		HardwareResult result = menu_directory.empty() ? hardware_.LoadIdle() :
			hardware_.ConfigureMenuPackage(menu_directory, menu_package_id);
		if (!result.error.ok() && !menu_directory.empty()) {
			Log("start", "", "", "menu-failed", result.error);
			// The board owns splash admission. DE10 can retain a usable idle
			// after a selected MENU failure; DE25 refuses this recipe before I/O.
			result = hardware_.LoadIdle();
		}
		if (!result.error.ok()) {
			const Error error = IdleFailure(result.error);
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_.state = State::reboot_required;
				status_.error = error;
				busy_ = false;
			}
			Log("start", "", "", "failure", error);
			EmitFence(kDiagnosticKindFenceRecovery, "error", "start", false);
			return error;
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_ = FreshStatus(State::idle);
			busy_ = false;
		}
		condition_.notify_all();
		Log("start", "", "", "idle");
		if (!result.observed_core.empty())
			EmitCoreNameChange(result.observed_core, result.observed_core, true);
		return {};
	}

 Error ConfigureMenuPackage(const std::string& directory,const std::string& id)
 {
  if(!ValidAbsolutePath(directory)||!ValidPackageId(id))return Invalid("invalid menu package request");
  bool retire_shell = false;
  {
   std::unique_lock<std::mutex> lock(mutex_);
   WaitForMenuFrame(lock);
   if(busy_||!started_||status_.state!=State::idle)return Busy("menu configuration requires idle runtime");
   if(next_menu_generation_==std::numeric_limits<std::uint64_t>::max())return Invalid("menu generation exhausted");
   retire_shell = hdmi_pr_shell_active_;
   busy_=true;
   RetireAudioTap();
  }
  if (retire_shell) {
   const Error shut = ShutdownPersistentShellBeforeTier2("configure_menu");
   if (!shut.ok()) return shut;
  }
  const HardwareResult result=hardware_.ConfigureMenuPackage(directory,id);
  if(!result.error.ok()) {
   if(result.mutation_attempted)return FinishLaunchFailure("configure_menu","","fes.menu",result);
   std::lock_guard<std::mutex> lock(mutex_);busy_=false;condition_.notify_all();return result.error;
  }
  {
   std::lock_guard<std::mutex> lock(mutex_);status_=FreshStatus(State::idle);busy_=false;
  }
  condition_.notify_all();return {};
 }
 // The idle display's periodic liveness re-read. Status requests pace it,
 // so a menu frame never pays for it; the hardware caps the rate again.
 // Lost scanout takes the ordinary bounded menu reactivation path, which is
 // the only thing that can put an idle picture back on the wire.
 Error CheckIdleDisplayHealth()
 {
  {
   std::lock_guard<std::mutex> lock(mutex_);
   // A preparation the client is still drawing into counts as an
   // outstanding frame: every other path that can reprogram drains it
   // first. This one does not wait at all, because a status request must
   // not be held for seconds; the next request a second later retries.
   if(busy_||MenuFrameOutstanding()||hdmi_pr_shell_active_||!started_||stopping_||pending_fault_generation_!=0||
    status_.state!=State::idle||!status_.menu_display.available||status_.menu_display.session)
    return {};
   // Nothing is due yet. Claiming the mutation fence for a read the pacing
   // would discard would hold up begin and commit on the frame connection
   // for every status request, which the agent sends every 25 ms. Hardware
   // answers this from a timestamp and touches no bus, and no concurrent
   // write to it is possible while busy_ is clear.
   if(!hardware_.IdleDisplayHealthDue())return {};
   // A health read owns the display registers exactly as a frame does, so
   // no present, grant or mutation can interleave with it.
   busy_=true;menu_frame_busy_=true;menu_read_busy_=true;
  }
  const Error error=hardware_.CheckIdleDisplayHealth();
  if(error.ok()) {
   {
    std::lock_guard<std::mutex> lock(mutex_);
    const auto& hw_menu=hardware_.menu_display();
    status_.menu_display.live=hw_menu.live;
    if(!hw_menu.available) {
     status_.menu_display.available=false;
     status_.menu_display.generation=0;
     status_.menu_display.error=hw_menu.error;
    }
    busy_=false;menu_frame_busy_=false;menu_read_busy_=false;
   }
   condition_.notify_all();return {};
  }
  // From here the display is being reprogrammed, which no frame waits for.
  { std::lock_guard<std::mutex> lock(mutex_);menu_read_busy_=false;menu_reactivating_=true; }
  condition_.notify_all();
  // Hardware kept the menu package while its bounded reactivation budget
  // allowed one; LoadIdle reprograms that package, or the splash once the
  // budget is gone. The failure path already revoked the window.
  const Error failure=FinishLaunchFailure("menu_display_health","","fes.menu",
   {error,true,"fes.menu"},nullptr,nullptr,FailureScope::menu_frame);
  { std::lock_guard<std::mutex> lock(mutex_);menu_reactivating_=false;menu_frame_busy_=false; }
  condition_.notify_all();return failure;
 }
 Error ShareMenuWindow(std::uint64_t generation,int* fd,bool* blitter,std::uint16_t* blitter_minor,
  bool permit_frame_mapping,bool* frame_mapping)
 {
  if(!fd||!blitter||!blitter_minor)return Invalid("missing menu window output");
  std::unique_lock<std::mutex> lock(mutex_);
  WaitForMenuRead(lock);
  Error error=AdmitMenuGeneration(generation);if(!error.ok())return error;
  if(cpu_hdmi_active_) {
   *blitter=false;*blitter_minor=0;
   if(frame_mapping)*frame_mapping=false;
   return cpu_hdmi_.DupOverlayFd(fd);
  }
  if(appcore_slots_.HasCustomPresenter()) {
   *blitter=false;*blitter_minor=0;
   if(frame_mapping)*frame_mapping=false;
   return appcore_slots_.DupOverlayFd(fd);
  }
  if(status_.menu_display.frame_mapping&&(!permit_frame_mapping||!frame_mapping||status_.menu_display.blitter))
   return {ErrorCode::unsupported_interface,"menu grant requires per-frame unmapping before commit","menu"};
  *blitter=status_.menu_display.blitter;*blitter_minor=status_.menu_display.blitter_minor;
  if(frame_mapping)*frame_mapping=status_.menu_display.frame_mapping;
  error=hardware_.ShareMenuWindow(fd);
  if(!error.ok()&&!hardware_.menu_display().available) {
   status_.menu_display.available=false;
   status_.menu_display.generation=0;
   status_.menu_display.error=error;
   status_.menu_display.live=hardware_.menu_display().live;
  }
  return error;
 }
 Error BeginMenuFrame(std::uint64_t generation,std::unique_ptr<MenuFrame>* output)
 {
  if(!output||*output)return Invalid("menu preparation requires an empty frame output");
  std::unique_lock<std::mutex> lock(mutex_);
  WaitForMenuRead(lock);
  Error error=AdmitMenuGeneration(generation);if(!error.ok())return error;
  if(!preparation_.expired())return Busy("one menu preparation is already outstanding");
  std::unique_ptr<MenuFrame> frame(new MenuFrame);
  error=cpu_hdmi_active_?cpu_hdmi_.OverlayBackSlot(&frame->slot_)
   :appcore_slots_.HasCustomPresenter()?appcore_slots_.OverlayBackSlot(&frame->slot_)
   :hardware_.MenuBackSlot(&frame->slot_);
  if(!error.ok())return error;
  if(prepared_generation_!=generation) {prepared_generation_=generation;preparations_=0;}
  frame->preparation_=std::make_shared<int>(0);frame->generation_=generation;frame->preparation_count_=++preparations_;
  preparation_=frame->preparation_;*output=std::move(frame);return {};
 }
 Error PresentMenuFrame(std::uint64_t generation,MenuFrame& frame,MenuDisplayInfo* output)
 {
  if(!output)return Invalid("missing menu completion output");
  bool session=false;
  bool use_cpu_hdmi=false;
  bool use_custom_presenter=false;
  {
   std::unique_lock<std::mutex> lock(mutex_);
   WaitForMenuRead(lock);
   Error error=AdmitMenuGeneration(generation);if(!error.ok())return error;
   if(frame.generation_!=generation||!frame.preparation_||preparation_.lock()!=frame.preparation_)
    return Invalid("menu preparation does not belong to this generation");
   // A list needs the blitter's grant, which takes only lists once one has run.
   if(frame.draw_.blit?!status_.menu_display.blitter:status_.menu_display.blitted)
    return Invalid(frame.draw_.blit?"menu grant has no blitter":"menu grant takes only lists after its first list");
   busy_=true;
   menu_frame_busy_=true;
   session=status_.menu_display.session;
   use_cpu_hdmi=cpu_hdmi_active_;
   use_custom_presenter=!use_cpu_hdmi&&appcore_slots_.HasCustomPresenter();
  }
  MenuDisplayInfo info;
  const Error error=use_cpu_hdmi
   ?cpu_hdmi_.PublishOverlaySlot(frame.slot_,&info)
   :use_custom_presenter
   ?appcore_slots_.PublishOverlaySlot(frame.slot_,&info)
   :hardware_.PresentMenuSlot(frame.slot_,frame.draw_,&info);
  frame.preparation_.reset();
  if(!error.ok()) {
   if(use_cpu_hdmi||use_custom_presenter) {
    {
     std::lock_guard<std::mutex> lock(mutex_);
     if(use_cpu_hdmi) {
      cpu_hdmi_active_=cpu_hdmi_.Running();
      if(!cpu_hdmi_active_) {
       cpu_hdmi_overlay_visible_=false;
       status_.menu_display.available=false;
       status_.menu_display.generation=0;
      }
     }
     status_.menu_display.error=error;
     busy_=false;menu_frame_busy_=false;
    }
    condition_.notify_all();return error;
   }
   if(session) {
    // Display ownership is revoked without retiring the running generation.
    // Hardware only disables the plane; this branch can never program idle.
    {
     std::lock_guard<std::mutex> lock(mutex_);
     status_.menu_display=hardware_.menu_display();
     status_.menu_display.available=false;status_.menu_display.generation=0;
     status_.menu_display.error=error;preparation_.reset();busy_=false;menu_frame_busy_=false;
    }
    condition_.notify_all();return error;
   }
   // Hardware keeps the menu package while a bounded reactivation is allowed
   // and clears it once that limit is exhausted. LoadIdle then reprograms the
   // package or the splash. The failure path revoked the window.
   const Error failure=FinishLaunchFailure("menu_frame_commit","","fes.menu",{error,true,"fes.menu"},
    nullptr,nullptr,FailureScope::menu_frame);
   { std::lock_guard<std::mutex> lock(mutex_);menu_frame_busy_=false; }
   condition_.notify_all();return failure;
  }
  {
   std::lock_guard<std::mutex> lock(mutex_);
   status_.menu_display.displayed_sequence=info.displayed_sequence;
   status_.menu_display.underflows=info.underflows;
   // Hardware dropped its own verdict on the commit, but clients read this
   // copy, and the only thing that otherwise refreshes it is a health check
   // up to a second away. Without this store the reply after a present still
   // carries a verdict measured against the frame before it -- exactly the
   // sample speaking for a frame it never saw that the drop exists to
   // prevent. Only the verdict moves: recovery_abandoned and the
   // enabled, faulted and quiesced facts stay published, because a client
   // that sees no live evidence at all presents into a loss the runtime has
   // given up on.
   status_.menu_display.live.scanout_frame=use_cpu_hdmi
    ?MenuScanoutFrame::matching
    :hardware_.menu_display().live.scanout_frame;
   // A new completed frame retires only the prior presentation error.
   // Lifecycle failures remain independently visible in status_.error.
   status_.menu_display.error={};busy_=false;menu_frame_busy_=false;*output=info;
   if(frame.draw_.blit)status_.menu_display.blitted=true;
  }
  condition_.notify_all();return {};
 }

 Error PlayMenuAudio(const std::vector<std::int16_t>& pcm48k_stereo)
 {
  if (pcm48k_stereo.size() < 2u) return {};
  std::unique_lock<std::mutex> lock(mutex_, std::try_to_lock);
  if (!lock.owns_lock()) return {};
  if (!started_ || stopping_ || busy_) return {};
  return hardware_.PlayMenuAudio(pcm48k_stereo.data(), pcm48k_stereo.size() / 2u);
 }

 Error SetDisplayRefresh(std::uint32_t hz)
 {
  if (hz != 50u && hz != 60u) return Invalid("display refresh must be 50 or 60 Hz");
  {
   std::lock_guard<std::mutex> lock(mutex_);
   if (!started_ || stopping_) return Busy("runtime is not started");
  }
  // The display owner serializes this against a launch that is binding it, so
  // a rate chosen mid-launch is not lost.
  return hardware_.SetDisplayRefresh(hz);
 }

 // Launcher focus releases the core's held keys. The keyboard thread sends the
 // releases the core had no room for yet. The caller holds mutex_.
 void ContinueKeyboard(std::uint64_t generation,bool pending)
 {
  if(!pending)return;
  keyboard_generation_=generation;keyboard_steps_=0;
 }

 Error ReadDisplayEdid(DisplayEdid* result)
 {
  if (!result) return Invalid("display EDID needs a result");
  {
   std::lock_guard<std::mutex> lock(mutex_);
   if (!started_ || stopping_) return Busy("runtime is not started");
  }
  return hardware_.ReadDisplayEdid(result);
 }

 Error SetSessionDisplay(const std::string& package_id,std::uint64_t generation,bool visible,bool launcher_focus)
 {
  if(!ValidPackageId(package_id)||!generation||(!visible&&launcher_focus))return Invalid("invalid session display request");
  bool shown=false;std::uint64_t shown_generation=0;
  bool keep_cpu_hdmi=false;
  bool stop_cpu_hdmi=false;
  {
   std::unique_lock<std::mutex> lock(mutex_);
   WaitForMenuFrame(lock);
   if(busy_||!started_||pending_fault_generation_||status_.state!=State::running_development)
    return Busy("session display is unavailable");
   if(generation!=active_generation_||generation!=status_.generation||package_id!=status_.active_package.package_id)
    return Invalid("session display package or generation changed");
   const bool fes_core=status_.active_package.descriptor.abi.id==native::generated::FesCoreABIID;
   bool capable=false;
   for(const auto& interface:status_.capabilities.active_interfaces)
    if(((fes_core&&interface.id==native::generated::FesCoreInterfaceVideoOverlayID)||
     (!fes_core&&(interface.id==native::generated::FesSimpleComputerInterfaceVideoSessionDisplayID||
     interface.id==native::generated::FesComputerInterfaceVideoSessionDisplayID)))&&
     interface.major==1&&interface.minor==0)
     capable=true;
   if(!capable)return {ErrorCode::unsupported_interface,"session display is unavailable","menu"};
   keep_cpu_hdmi=(cpu_hdmi_active_&&cpu_hdmi_.Running())||appcore_slots_.HasCustomPresenter();
   stop_cpu_hdmi=cpu_hdmi_active_&&!cpu_hdmi_.Running();
   shown=status_.menu_display.available;shown_generation=status_.menu_display.generation;
   if(!stop_cpu_hdmi&&(visible?(shown&&status_.menu_display.launcher_focus==launcher_focus)
    :(keep_cpu_hdmi&&!shown&&!status_.menu_display.launcher_focus)))return {};
   if(visible&&!shown&&next_menu_generation_==std::numeric_limits<std::uint64_t>::max())return Invalid("menu generation exhausted");
   // Moving focus on a shown plane keeps its generation and preparation.
   busy_=true;if(!visible||!shown)preparation_.reset();
  }
  if(keep_cpu_hdmi) {
   // Hardware keeps the scanout plane open while CPU HDMI owns it; only
   // input focus and key/controller suppression change on the hardware side.
   const Error error=hardware_.SetSessionDisplay(true,launcher_focus);
   const bool keys_pending=hardware_.KeyboardPending();
   if(!error.ok())Log("session_display","","",visible?"show":"close",error);
   if(error.ok()) {
    if(cpu_hdmi_active_&&cpu_hdmi_.Running()) cpu_hdmi_.SetOverlayVisible(visible);
    else if(appcore_slots_.HasCustomPresenter()) appcore_slots_.SetOverlayVisible(visible);
    appcore_slots_.ArmInputChords(!(visible&&launcher_focus));
   }
   {
    std::lock_guard<std::mutex> lock(mutex_);
    if(error.ok()) {
     cpu_hdmi_overlay_visible_=visible;
     status_.menu_display=hardware_.menu_display();
     status_.menu_display.session=true;status_.menu_display.core_generation=generation;
     status_.menu_display.package_id=package_id;
     status_.menu_display.blitter=false;status_.menu_display.blitter_minor=0;
     status_.menu_display.frame_mapping=false;
     status_.menu_display.available=visible;
     status_.menu_display.launcher_focus=visible&&launcher_focus;
     status_.menu_display.generation=visible?(shown?shown_generation:++next_menu_generation_):0;
     status_.menu_display.live.scanout_frame=visible?MenuScanoutFrame::matching:MenuScanoutFrame::unknown;
    } else {
     status_.menu_display=hardware_.menu_display();
     status_.menu_display.session=true;status_.menu_display.core_generation=generation;
     status_.menu_display.package_id=package_id;
     status_.menu_display.blitter=false;status_.menu_display.blitter_minor=0;
     status_.menu_display.frame_mapping=false;
     status_.menu_display.available=cpu_hdmi_overlay_visible_;
     status_.menu_display.generation=cpu_hdmi_overlay_visible_?shown_generation:0;
    }
    ContinueKeyboard(generation,keys_pending);
    busy_=false;
   }
   condition_.notify_all();return error;
  }
  if(stop_cpu_hdmi) {
   (void)cpu_hdmi_.Stop();
   std::lock_guard<std::mutex> lock(mutex_);
   cpu_hdmi_active_=false;
   cpu_hdmi_overlay_visible_=false;
   cpu_hdmi_active_request_=CpuHdmiRequest{};
   status_.menu_display=hardware_.menu_display();
   status_.menu_display.session=true;status_.menu_display.core_generation=generation;
   status_.menu_display.package_id=package_id;
   status_.menu_display.generation=status_.menu_display.available?shown_generation:0;
   shown=status_.menu_display.available;shown_generation=status_.menu_display.generation;
   if((visible==shown)&&(!visible||status_.menu_display.launcher_focus==launcher_focus)) {
    busy_=false;condition_.notify_all();return {};
   }
  }
  const Error error=hardware_.SetSessionDisplay(visible,launcher_focus);
  const bool keys_pending=hardware_.KeyboardPending();
  // A subsequent show can replace the status error from the first close.
  // Preserve that boundary failure in the existing log before another request.
  if(!error.ok())Log("session_display","","",visible?"show":"close",error);
  else appcore_slots_.ArmInputChords(!(visible&&launcher_focus));
  {
   std::lock_guard<std::mutex> lock(mutex_);
   // Hardware owns the focus gate. A close or failure that cannot prove the
   // plane drained keeps launcher focus, so machine input stays suppressed
   // until a later request succeeds.
   status_.menu_display=hardware_.menu_display();
   status_.menu_display.session=true;status_.menu_display.core_generation=generation;
   status_.menu_display.package_id=package_id;status_.menu_display.generation=0;
   if(status_.menu_display.available)
    status_.menu_display.generation=shown?shown_generation:++next_menu_generation_;
   ContinueKeyboard(generation,keys_pending);
   busy_=false;
  }
  condition_.notify_all();return error;
 }

	Status status() const
	{
		std::lock_guard<std::mutex> lock(mutex_);
		Status result = status_;
		result.runtime_instance = instance_;
		if (result.generation != 0 && !result.active_package.package_id.empty() &&
			result.active_package.descriptor.target.programming_profile == "de25-mister-shell-v1")
			result.capabilities.pad_actions = hardware_.GamepadActions();
		// The core may change its picture's shape while it runs.
		const auto& geometry = result.menu_display.geometry;
		if (cpu_hdmi_active_ && result.menu_display.session && geometry.width >= CpuHdmiScaler::kOutWidth &&
			geometry.height >= CpuHdmiScaler::kOutHeight)
			result.menu_display.picture = cpu_hdmi_.Picture();
		if (result.menu_display.session) result.menu_display.paused = hardware_.PausedButton();
		return result;
	}

	Error InspectCore(const std::string& directory,
		const std::string& expected_package_id, CorePackageInspection* output)
	{
		if (output == nullptr || !ValidAbsolutePath(directory) ||
			!ValidPackageId(expected_package_id))
			return Invalid("invalid core package inspection request");
		CorePackageInspection inspection;
		const Error error = hardware_.InspectCorePackage(directory,
			expected_package_id, &inspection);
		Log("inspect_core", "", "", error.ok() ? "admission" :
			(error.phase.empty() ? "admission" : error.phase), error);
		if (!error.ok()) return error;
		*output = std::move(inspection);
		return {};
	}

	Error LoadCore(const std::string& directory, const std::string& expected_package_id,
		const std::string& data_root = "", const CoreCompositionRequest* composition = nullptr,
		const std::string& programmed_path = "", const std::string& programmed_sha256 = "", const CoreROMLink* rom_link = nullptr,
		const CoreROMLinks* rom_links = nullptr, const InitialComputerMedia* initial_media = nullptr,
		const std::string& game_id = "", const AtaDiskImage* disk = nullptr,
		const std::string& firmware_path = "", const std::vector<InitialComputerMedia>* floppies = nullptr,
		const DreamcastLaunchFiles* dreamcast = nullptr,
		const Pc386CdImage* cd_image = nullptr,
		const Pc386MidiConfig* midi = nullptr,
		const Model3LaunchFiles* model3 = nullptr,
		const NdsLaunchFiles* nds = nullptr,
		const Pc386SerialConfig* serial = nullptr,
		const Pc386NetConfig* net = nullptr)
	{
		if (composition && composition->has_static_selection &&
			(!programmed_path.empty() || rom_link || rom_links || initial_media || !game_id.empty() || disk ||
             !composition->composition.id.empty() || !composition->expansion_path.empty() ||
             !composition->payload_path.empty() || !composition->parts.empty() || !composition->expansions.empty()))
			return Invalid("static selection cannot mix ROM or initialized machine inputs");
		LogRecord rejection;
		bool rejected = false;
		bool replacing = false;
		bool retire_shell = false;
 Status previous_status;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (((dreamcast || (composition && composition->has_static_selection)) && status_.state != State::idle) || busy_ || !started_ || next_generation_ == std::numeric_limits<std::uint64_t>::max() || status_.state == State::starting ||
				status_.state == State::reboot_required) {
				rejection = {"load_core", "", "", "validate",
					Busy("runtime mutation is busy")};
				rejected = true;
			} else {
				busy_ = true;
 previous_status=status_;
				replacing = status_.state == State::running_development;
				retire_shell = hdmi_pr_shell_active_;
			}
		}
		if (rejected) {
			log_.Write(rejection);
			EmitBusyFence("load_core");
			return rejection.error;
		}
		if (!ValidAbsolutePath(directory) || !ValidPackageId(expected_package_id)) {
			const Error error = Invalid("invalid core package request");
			{
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
			}
			Log("load_core", "", "", "validate", error);
			return error;
		}

		std::unique_ptr<AdmittedCorePackage> package;
		const Error admitted = composition ? hardware_.AdmitCoreComposition(directory,
			expected_package_id, *composition, &package) : hardware_.AdmitCorePackage(directory,
			expected_package_id, &package);
		if (!admitted.ok() || !package) {
			const Error error = admitted.ok() ?
				Error{ErrorCode::invalid_request, "hardware returned no admitted package"} :
				admitted;
			{
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
			}
			condition_.notify_all();
			Log("load_core", "", "", "validate", error);
			return error;
		}
		if (dreamcast || package->info().declared_core == "fes.dreamcast") {
			const auto& info = package->info();
			const Error prepared = dreamcast && info.declared_core == "fes.dreamcast" ?
				hardware_.PrepareDreamcast(package.get(), *dreamcast) :
				Error{ErrorCode::unsupported_interface, "select Dreamcast firmware and optional disc", "admission"};
			if (!prepared.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					busy_ = false;
				}
				condition_.notify_all();
				return prepared;
			}
		}
		// A generic launch cannot stage a DS card. Reject it before retiring
		// the current generation or its display and input workers.
		const bool ds_package = native::DeclaresDe25NdsLoader(package->info().descriptor);
		if (nds || ds_package) {
			const Error prepared = nds && ds_package ? hardware_.PrepareNds(package.get(), *nds) :
				Error{ErrorCode::invalid_request, "DS launch requires a DS package and card", "admission"};
			if (!prepared.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					busy_ = false;
				}
				condition_.notify_all();
				return prepared;
			}
		}
		if (model3) {
			const Error prepared = hardware_.PrepareModel3(package.get(), *model3);
			if (!prepared.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					busy_ = false;
				}
				condition_.notify_all();
				return prepared;
			}
		}
		if (!data_root.empty() && package->info().declared_core == "fes.menu") {
			const CorePackageInfo info = package->info();
			const Error error{ErrorCode::unsupported_interface,
				"MENU packages cannot be launched from the core library", "admission"};
			{
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
			}
			condition_.notify_all();
			Log("load_library_core", info.system, info.declared_core, "admission", error);
			return error;
		}
		if ((package->info().descriptor.format == 3) != (rom_link != nullptr) ||
			(package->info().descriptor.format == 4) != (rom_links != nullptr)) {
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
			condition_.notify_all();
			return {ErrorCode::unsupported_abi, "ROM activation requires its format-specific source identity", "admission"};
		}
		CoreData data;
		data.package_id = package->info().package_id;
		data.core_id = package->info().declared_core;
		if (!data_root.empty()) {
			// A package without a machine record uses the game only for its
			// disks. Its volatile core-data namespace stays per core.
			const auto& descriptor = package->info().descriptor;
			const bool disks_only = (disk || floppies || cd_image) &&
				(DeclaresComputerInterface(descriptor, native::generated::FesComputerInterfaceMediaAtaDiskID) ||
				DeclaresComputerInterface(descriptor, native::generated::FesComputerInterfaceMediaAtapiCdID)) &&
				!DeclaresComputerInterface(descriptor, native::generated::FesComputerInterfacePersistenceWordsID);
			const bool slot_game = composition && !game_id.empty();
			Error prepared;
			if (slot_game && (descriptor.abi.major != 1 || descriptor.abi.minor != 1 ||
				!DeclaresComputerInterface(descriptor, native::generated::FesComputerInterfacePersistenceWordsID) ||
				!DeclaresComputerInterface(descriptor, native::generated::FesComputerInterfaceMachineModelID))) {
				prepared = {ErrorCode::unsupported_interface, "slotted game requires a machine model record", "admission"};
			} else {
				prepared = hardware_.PrepareCoreData(package.get(), data_root, disks_only ? "" : game_id, &data);
			}
			if (prepared.ok() && disk != nullptr)
				prepared = hardware_.PrepareAtaDisk(package.get(), game_id, *disk);
			if (prepared.ok() && floppies != nullptr && !floppies->empty())
				prepared = hardware_.PreparePc386Floppies(package.get(), *floppies);
			if (prepared.ok() && cd_image != nullptr)
				prepared = hardware_.PreparePc386Cd(package.get(), game_id, *cd_image);
			if (prepared.ok() && midi != nullptr)
				prepared = hardware_.PreparePc386Midi(package.get(), *midi);
			if (prepared.ok() && serial != nullptr)
				prepared = hardware_.PreparePc386Serial(package.get(), *serial);
			if (prepared.ok() && net != nullptr)
				prepared = hardware_.PreparePc386Net(package.get(), *net);
			if (!prepared.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					busy_ = false;
				}
				condition_.notify_all();
				return prepared;
			}
		}
		const CorePackageInfo info = package->info();
		const std::vector<std::uint8_t> appcore_elf_bytes = package->appcore_elf_bytes();
		const CoreComposition admitted_composition = package->composition();
		const CoreStaticComposition admitted_static_composition = package->static_composition();
		if (!firmware_path.empty() && (!rom_link || !programmed_path.empty() || composition)) {
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
			condition_.notify_all();
			return Invalid("firmware upload takes one ROM source and no linked bitstream");
		}
		if (!programmed_path.empty() || rom_link || rom_links) {
			const Error attached = !firmware_path.empty() ?
				hardware_.AttachFirmwareSource(package.get(), firmware_path, *rom_link) :
				rom_links ? hardware_.AttachROMsBitstream(package.get(), programmed_path, *rom_links) :
				rom_link ? hardware_.AttachROMBitstream(package.get(), programmed_path, *rom_link) :
				hardware_.AttachProgrammedBitstream(package.get(), programmed_path, programmed_sha256);
			if (!attached.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					busy_ = false;
				}
				condition_.notify_all();
				Log("load_core", info.system, info.declared_core, "validate", attached);
				return attached;
			}
		}
		if (initial_media) {
			const Error prepared = hardware_.PrepareInitialComputerMedia(package.get(), *initial_media);
			if (!prepared.ok()) {
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
				return prepared;
			}
		}
		const Error rechecked = hardware_.RecheckProgrammedBitstream(package.get());
		if (!rechecked.ok()) {
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
			condition_.notify_all();
			return rechecked;
		}
		std::vector<LinuxAppCoreSlotSession::PreparedMediaUnit> prepared_app_media;
		const bool want_appcore_media = info.descriptor.target.platform == "de25_nano" &&
			!appcore_elf_bytes.empty() && HasCustomAppCoreRoutines(info.descriptor);
		if (want_appcore_media) {
			Error media_err;
			bool unit0_bound = false;
			if (initial_media != nullptr) {
				bool rom_load_only = false;
				if (info.descriptor.has_media) {
					for (const auto& slot : info.descriptor.media.slots) {
						if (slot.target_index == initial_media->binding.unit && slot.transport == "rom-load") {
							rom_load_only = true;
							break;
						}
					}
				}
				LinuxAppCoreSlotSession::PreparedMediaUnit pm;
				if (!rom_load_only && !initial_media->data_root.empty() &&
					!initial_media->binding.write_protected) {
					media_err = LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(
						info.descriptor, initial_media->binding.unit, initial_media->path,
						initial_media->size, initial_media->data_root, initial_media->binding, &pm);
				} else {
					media_err = LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(
						initial_media->binding.unit, initial_media->path,
						initial_media->size, initial_media->binding.base_media_id, &pm);
				}
				if (media_err.ok()) {
					if (initial_media->binding.unit == 0u) unit0_bound = true;
					prepared_app_media.push_back(std::move(pm));
				}
			}
			if (media_err.ok() && floppies != nullptr) {
				for (const auto& f : *floppies) {
					LinuxAppCoreSlotSession::PreparedMediaUnit pm;
					if (!f.data_root.empty() && !f.binding.write_protected) {
						media_err = LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(
							info.descriptor, f.binding.unit, f.path, f.size, f.data_root, f.binding, &pm);
					} else {
						media_err = LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(
							f.binding.unit, f.path, f.size, f.binding.base_media_id, &pm);
					}
					if (!media_err.ok()) break;
					if (f.binding.unit == 0u) unit0_bound = true;
					prepared_app_media.push_back(std::move(pm));
				}
			}
			if (media_err.ok() && cd_image != nullptr) {
				LinuxAppCoreSlotSession::PreparedMediaUnit pm;
				media_err = LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(
					native::generated::FesComputerAtapiCdUnit,
					cd_image->path, cd_image->size, cd_image->base_media_id, &pm);
				if (media_err.ok()) prepared_app_media.push_back(std::move(pm));
			}
			if (media_err.ok() && disk != nullptr && !unit0_bound) {
				LinuxAppCoreSlotSession::PreparedMediaUnit pm;
				if (!disk->data_root.empty()) {
					media_err = LinuxAppCoreSlotSession::PrepareAtaMediaUnit(
						info.descriptor.core.id, game_id, 0u, *disk, &pm);
				} else {
					media_err = LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(
						0u, disk->path, disk->size, disk->base_media_id, &pm);
				}
				if (media_err.ok()) prepared_app_media.push_back(std::move(pm));
			}
			if (!media_err.ok()) {
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
				return media_err;
			}
		}
		Log("load_core", info.system, info.declared_core, "validate");

		std::uint64_t retired_generation = 0;
		if (replacing) {
			{
				std::lock_guard<std::mutex> lock(mutex_);
				retired_generation = active_generation_;
				RetireCoreGeneration();
			}
			const Error saved = FlushAllSaves();
			if (!saved.ok()) {
				return RestoreAfterSaveFailure("load_core", info.system,
					info.declared_core, retired_generation, saved);
			}
		} else {
			std::lock_guard<std::mutex> lock(mutex_);
			RetireAudioTap();
		}

		if (!data_root.empty()) {
			const Error refreshed = hardware_.RefreshCoreData(package.get(), &data);
			if (!refreshed.ok()) {
				if (replacing)
					return RestoreAfterSaveFailure("load_library_core", info.system,
						info.declared_core, retired_generation, refreshed);
				{
					std::lock_guard<std::mutex> lock(mutex_);
					busy_ = false;
				}
				condition_.notify_all();
				return refreshed;
			}
		}

		if (initial_media) {
			const Error refreshed = hardware_.RefreshInitialComputerMedia(package.get());
			if (!refreshed.ok()) {
				if (replacing) return RestoreAfterSaveFailure("load_core", info.system,
					info.declared_core, retired_generation, refreshed);
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
				return refreshed;
			}
		}
		for (auto& pm : prepared_app_media) {
			const Error refreshed = LinuxAppCoreSlotSession::RefreshPreparedMediaUnit(&pm);
			if (!refreshed.ok()) {
				if (replacing) return RestoreAfterSaveFailure("load_core", info.system,
					info.declared_core, retired_generation, refreshed);
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
				return refreshed;
			}
		}
		KeepLoadingPicture(info.descriptor);
		if (retire_shell) {
			const Error shut = ShutdownPersistentShellBeforeTier2("load_core");
			if (!shut.ok()) return shut;
		}
		std::uint64_t generation = 0;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			generation = ++next_generation_;
			active_generation_ = generation;
			pending_fault_generation_ = 0;
			status_ = FreshStatus(State::starting);
			status_.execution = Execution::development;
			status_.declared_core = info.declared_core;
			status_.package_id = info.package_id;
		}
		Log("load_core", info.system, info.declared_core, "starting");
		HardwareResult result = hardware_.LoadCore(std::move(package), generation);
		if (!result.error.ok() && (replacing || retire_shell) && !result.mutation_attempted)
			result.mutation_attempted = true;
		if (!result.error.ok() && !result.bound_media_may_have_run)
			return FinishLaunchFailure("load_core", info.system,
				result.observed_core.empty() ? info.declared_core : result.observed_core,
				result,&previous_status);
		const bool wants_custom_presenter = result.error.ok() &&
			info.descriptor.target.platform == "de25_nano" &&
			!appcore_elf_bytes.empty() &&
			info.descriptor.has_cpu &&
			info.descriptor.cpu.slots.perf1.scanout_role == "presenter";
		bool opened_custom_presenter_display = false;
		if (wants_custom_presenter && !hardware_.menu_display().available) {
			opened_custom_presenter_display = hardware_.SetSessionDisplay(true, false).ok();
		}
		Status retained_owner;
		bool auto_start_cpu_hdmi = false;
		bool close_custom_presenter_display = false;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			// Keep the public starting projection empty while a failed release is saved.
			// Only failed-save recovery publishes the complete retained owner.
			if (!result.error.ok()) retained_owner = status_;
			Status& activated = result.error.ok() ? status_ : retained_owner;
			activated.state = State::running_development;
			activated.execution = Execution::development;
			activated.core = result.observed_core;
			activated.declared_core = info.declared_core;
			activated.package_id = info.package_id;
			activated.generation = generation;
			activated.core_data = data;
			activated.active_package.package_id = info.package_id;
			activated.active_package.descriptor = info.descriptor;
			activated.active_package.composition = admitted_composition;
			activated.active_package.static_composition = admitted_static_composition;
			if (rom_link) activated.active_package.rom_link = *rom_link;
			if (rom_links) activated.active_package.rom_links = *rom_links;
			if (info.descriptor.target.programming_profile != "mister-megadrive-v1" &&
				info.descriptor.target.programming_profile != "mister-sms-v1" &&
				info.descriptor.target.programming_profile != "mister-gameboy-v1" &&
				info.descriptor.target.programming_profile != "mister-snes-v1" &&
				info.descriptor.target.programming_profile != "mister-nes-v1" &&
				info.descriptor.target.programming_profile != "mister-pce-v1" &&
				info.descriptor.target.programming_profile != "mister-megacd-v1" &&
				info.descriptor.target.programming_profile != "mister-gba-v1" &&
				(info.descriptor.abi.id == "fes.simple-game" ||
				info.descriptor.abi.id == "fes.simple-computer" ||
				info.descriptor.abi.id == "fes.application" ||
				info.descriptor.abi.id == native::generated::FesComputerABIID ||
				info.descriptor.abi.id == "fes.core")) {
				activated.active_package.observed.abi = info.descriptor.abi;
				activated.active_package.observed.build_id = info.descriptor.build.id;
			}
			NegotiateActiveInterfaces(info.descriptor, test_capture_reader_, activated.capabilities);
			const Capabilities observed = hardware_.capabilities();
			activated.capabilities.media_stream = observed.media_stream;
			activated.capabilities.media_units = observed.media_units;
			const bool saves_floppy = floppies && std::any_of(floppies->begin(), floppies->end(),
				[](const InitialComputerMedia& floppy) { return !floppy.binding.write_protected; });
			if (initial_media || disk || saves_floppy || (nds && !nds->data_root.empty()))
				activated.core_data.mode = "persistent";
   activated.menu_display=hardware_.menu_display();
			if (activated.capabilities.media_stream.interface.id.empty()) {
				auto& interfaces = activated.capabilities.active_interfaces;
				interfaces.erase(std::remove_if(interfaces.begin(), interfaces.end(),
					[](const SupportedInterface& item) {
						return item.id == native::generated::FesSimpleComputerInterfaceMediaBlobStreamID;
					}), interfaces.end());
			}
			activated.error = {};
			if (result.error.ok() && info.descriptor.target.platform == "de25_nano") {
				std::unique_ptr<CpuHdmiBackend> pres_backend;
				if (wants_custom_presenter) {
					pres_backend = CreateLinuxCpuHdmiBackend(hardware_, /*require_capture=*/false);
				}
				int coh_fd = -1;
				const bool wants_coherent = info.descriptor.has_cpu &&
					info.descriptor.cpu.has_fpga_coupling &&
					info.descriptor.cpu.fpga_coupling.coherent_bytes > 0;
				if (wants_coherent) {
					const Error coh_err = hardware_.DuplicateCoherentArenaFd(&coh_fd);
					if (!coh_err.ok() || coh_fd < 0) {
						result.error = coh_err.ok() ?
							Error{ErrorCode::io_failed, "DE25 coherent arena grant FD is missing", "programming"} :
							coh_err;
						result.mutation_attempted = true;
						result.bound_media_may_have_run = true;
					}
				}
				if (result.error.ok()) {
					appcore_custom_active_ = want_appcore_media;
					appcore_slots_.Start(info.descriptor, DetectLinuxAppCoreSlots(), appcore_elf_bytes,
						std::move(pres_backend), std::move(prepared_app_media), coh_fd);
					if (wants_custom_presenter && (opened_custom_presenter_display || hardware_.menu_display().available)) {
						cpu_hdmi_overlay_visible_ = false;
						activated.menu_display.session = true;
						activated.menu_display.core_generation = generation;
						activated.menu_display.package_id = info.package_id;
						activated.menu_display.blitter = false;
						activated.menu_display.blitter_minor = 0;
						activated.menu_display.frame_mapping = false;
						activated.menu_display.available = false;
						activated.menu_display.launcher_focus = false;
						activated.menu_display.generation = 0;
					}
					if (appcore_custom_active_) {
						appcore_slots_.ReportDurableMedia(&activated.capabilities.media_units);
						for (const auto& mu : activated.capabilities.media_units) {
							if (mu.persistence_mode == "persistent") {
								activated.core_data.mode = "persistent";
								break;
							}
						}
					}
				} else if (opened_custom_presenter_display) {
					close_custom_presenter_display = true;
				}
			}
			auto_start_cpu_hdmi =
				result.error.ok() && !cpu_hdmi_active_ && SupportsCpuHdmiLocked() && AllowsCpuHdmiByTopologyLocked();
			busy_ = !result.error.ok() || auto_start_cpu_hdmi;
		}
		if (close_custom_presenter_display)
			(void)hardware_.SetSessionDisplay(false, false);
		if (!result.error.ok())
			return FinishLaunchFailure("load_core", info.system,
				result.observed_core.empty() ? info.declared_core : result.observed_core,
				result, &previous_status, &retained_owner);
		if (auto_start_cpu_hdmi) {
			Log("load_core", info.system, result.observed_core, "running");
			MaybeAutoStartCpuHdmi(generation, true);
		} else {
			condition_.notify_all();
			Log("load_core", info.system, result.observed_core, "running");
		}
		return {};
	}

	Error AccessCoreData(const std::string& directory, const std::string& package_id,
		const std::string& data_root, const std::string& game_id, const std::string& revision,
		const CoreSettingsUpdate* update, CoreData* output)
	{
		if (!output || !ValidAbsolutePath(directory) || !ValidAbsolutePath(data_root) ||
			!ValidPackageId(package_id) ||
			(update && ((update->pc386 && update->pcxt) ||
				(!update->pc386 && !update->pcxt && update->paddle_speed > 2) ||
				(revision != "absent" && !ValidPackageId(revision)))))
			return Invalid("invalid core-data request");
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state == State::starting || status_.state == State::reboot_required)
				return Busy("runtime core-data access is busy");
			busy_ = true;
		}
		CoreData data;
		Error error = update ? hardware_.UpdateCoreSettings(
								   directory, package_id, data_root, game_id, revision, *update, &data)
							 : hardware_.InspectCoreData(directory, package_id, data_root, game_id, &data);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		if (error.ok())
			*output = std::move(data);
		return error;
	}

	// Inspect reads a saved record at any time the runtime is not mid
	// transition. Discard also needs no core loaded: a running core may hold
	// that record bound and would save it straight back at Stop.
	Error AccessMediaData(const MediaDataQuery& query, const std::string* expected_revision,
		const std::string* export_path, MediaDataInspection* output)
	{
		if (!output || !ValidAbsolutePath(query.data_root) ||
			(expected_revision && !ValidPackageId(*expected_revision)) ||
			(export_path && (!expected_revision || !ValidAbsolutePath(*export_path))))
			return Invalid("invalid media-data request");
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state == State::starting || status_.state == State::reboot_required)
				return Busy("runtime media-data access is busy");
			if (expected_revision && !export_path && status_.state != State::idle)
				return Busy("stop the running core before discarding saved media");
			busy_ = true;
		}
		MediaDataInspection data;
		Error error = export_path ? hardware_.ExportMediaData(query, *expected_revision, *export_path, &data)
			: expected_revision ? hardware_.DiscardMediaData(query, *expected_revision, &data)
								: hardware_.InspectMediaData(query, &data);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		if (error.ok())
			*output = std::move(data);
		return error;
	}

	Error LoadDevelopmentRBF(const std::string& rbf)
	{
		LogRecord rejection;
		bool rejected = false;
		bool retire_shell = false;
 Status previous_status;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (busy_ || !started_ || next_generation_ == std::numeric_limits<std::uint64_t>::max() || status_.state != State::idle) {
				rejection = {"load_development_rbf", "", "", "validate",
					Busy("runtime is not idle")};
				rejected = true;
			} else {
				busy_ = true;previous_status=status_;
				retire_shell = hdmi_pr_shell_active_;
			}
		}
		if (rejected) {
			log_.Write(rejection);
			EmitBusyFence("load_development_rbf");
			return rejection.error;
		}
		if (!ValidAbsolutePath(rbf)) {
			const Error error = Invalid("invalid RBF path");
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_.error = error;
				busy_ = false;
			}
			Log("load_development_rbf", "", "", "validate", error);
			return error;
		}
		Log("load_development_rbf", "", "", "validate");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			RetireAudioTap();
		}
		if (retire_shell) {
			const Error shut = ShutdownPersistentShellBeforeTier2("load_development_rbf");
			if (!shut.ok()) return shut;
		}
		std::uint64_t generation = 0;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			generation = ++next_generation_;
			active_generation_ = generation;
			pending_fault_generation_ = 0;
			status_ = FreshStatus(State::starting);
			status_.execution = Execution::development;
		}
		Log("load_development_rbf", "", "", "starting");
		const HardwareResult result = hardware_.LoadContainedDevelopmentRBF(rbf, generation);
		if (result.error.ok()) {
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_ = FreshStatus(State::running_development);
				status_.execution = Execution::development;
				status_.core = result.observed_core;
				status_.generation = generation;
				busy_ = false;
			}
			Log("load_development_rbf", "", "", "running");
			return {};
		}
		return FinishLaunchFailure("load_development_rbf", "", "", result,&previous_status);
	}

	Error SetController(const std::string& package_id, std::uint64_t generation,
		std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad, const ControllerAxes* axes)
	{
		using namespace native::generated;
		if (!ValidPackageId(package_id) || generation == 0 ||
			port >= FesApplicationControllerPortCount ||
			(buttons & ~(axes ? kControllerAnalogButtonMask : kControllerButtonMask)) != 0 ||
			(keypad & ~FesApplicationControllerKeypadMask) != 0 || (axes && keypad != 0) ||
			(axes && std::any_of(axes->begin(), axes->end(),
				[](std::int16_t axis) { return axis < -kControllerAxisMaximum; })))
			return Invalid("invalid controller snapshot");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("controller session is not available");
			if (generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("controller package or generation changed");
			busy_ = true;
		}
		const Error error = axes ? hardware_.SetAnalogController(port, buttons, *axes) :
			hardware_.SetController(port, buttons, keypad);
		if (error.ok()) {
			std::array<std::int16_t, 6> pad_axes{};
			if (axes != nullptr) {
				for (std::size_t i = 0; i < axes->size(); ++i) pad_axes[i] = (*axes)[i];
			}
			appcore_slots_.PushUsbGamepad(port, static_cast<std::uint32_t>(buttons),
				axes != nullptr ? &pad_axes : nullptr);
		}
		// Invalid snapshots and absent interfaces cannot mutate the fabric. A
		// failed exchange may have applied half a snapshot: retire this generation
		// through the same one-shot input fault cleanup used by evdev delivery.
		if (!error.ok() && error.code != ErrorCode::invalid_request &&
			error.code != ErrorCode::unsupported_interface)
			ReportHardwareFault({generation, error});
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		return error;
	}

	Error SetComputerKeyboard(const std::string& instance, const std::string& package_id, std::uint64_t generation,
		std::uint64_t matrix)
	{
		if (matrix >> 40) return Invalid("invalid computer keyboard matrix");
		if ((!package_id.empty() && !ValidPackageId(package_id)) || generation == 0)
			return Invalid("invalid computer keyboard binding");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0 || status_.state != State::running_development)
				return Busy("FES computer is not running");
			if (instance_.empty() || instance != instance_ || generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("keyboard package or generation changed");
   if(status_.menu_display.launcher_focus&&matrix!=((std::uint64_t(1)<<40)-1))return {};
			busy_ = true;
		}
		const Error error = hardware_.SetComputerKeyboard(matrix);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		Log("set_keyboard", status_.system, status_.core,
			error.ok() ? "running" : "input", error);
		return error;
	}

	Error LoadComputerMedia(const std::string& path,
		const std::string& package_id = {}, std::uint64_t generation = 0)
	{
		if (!ValidAbsolutePath(path))
			return Invalid("invalid computer media path");
		if ((!package_id.empty() || generation != 0) &&
			(!ValidPackageId(package_id) || generation == 0))
			return Invalid("invalid computer media binding");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("FES computer is not running");
			if (!package_id.empty()) {
				if (generation != active_generation_ || generation != status_.generation ||
					package_id != status_.active_package.package_id)
					return Invalid("media package or generation changed");
			}
			busy_ = true;
		}
		const Error error = hardware_.LoadComputerMedia(path);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		Log("load_media", status_.system, status_.core,
			error.ok() ? "running" : "request", error);
		return error;
	}

	Error ReplaceLiveComputerMedia(const std::string& path,
		const std::string& package_id, std::uint64_t generation)
	{
		if (!ValidAbsolutePath(path) || !ValidPackageId(package_id) || generation == 0)
			return Invalid("invalid live media request");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("FES computer is not available");
			if (generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("media package or generation changed");
			if (status_.active_package.descriptor.abi.id !=
				native::generated::FesSimpleComputerABIID)
				return {ErrorCode::unsupported_interface,
					"live media requires fes.simple-computer", "compatibility"};
			busy_ = true;
		}
		const Error error = hardware_.LoadComputerMediaLive(path);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		Log("replace_live_media", status_.system, status_.core,
			error.ok() ? "running" : "request", error);
		return error;
	}

	Error ClearComputerMedia(const std::string& package_id, std::uint64_t generation)
	{
		if (!ValidPackageId(package_id) || generation == 0)
			return Invalid("invalid clear media request");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("FES computer is not available");
			if (generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("media package or generation changed");
			if (status_.active_package.descriptor.abi.id !=
				native::generated::FesSimpleComputerABIID)
				return {ErrorCode::unsupported_interface,
					"clear media requires fes.simple-computer", "compatibility"};
			busy_ = true;
		}
		const Error error = hardware_.ClearComputerMedia();
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		Log("clear_media", status_.system, status_.core,
			error.ok() ? "running" : "request", error);
		return error;
	}

	// A core that is sent its game after it is loaded stands still with a black
	// picture meanwhile, for 20 s and more with a large cartridge. The menu's
	// last frame, its loading box, is kept over the core load and shown until
	// the game is in. Only a picture: nothing here fails a launch. The caller
	// of both holds busy_, which guards loading_picture_.
	void KeepLoadingPicture(const CoreDescriptor& descriptor)
	{
		loading_picture_.reset();
		const auto declares = [&](const char* id) {
			return std::any_of(descriptor.interfaces.begin(), descriptor.interfaces.end(),
				[id](const CoreInterface& item) { return item.id == id; });
		};
		if (!declares(De25NativeCaptureID) ||
			!declares(native::generated::FesSimpleComputerInterfaceMediaBlobStreamID)) return;
		std::unique_ptr<CapturedFrame> picture(new CapturedFrame);
		// Sequence 0 is the black the menu starts with.
		if (hardware_.CaptureMenuFrame(picture.get()).ok() && picture->sequence)
			loading_picture_ = std::move(picture);
	}

	bool ShowLoadingPicture()
	{
		const std::unique_ptr<CapturedFrame> picture = std::move(loading_picture_);
		if (!picture) return false;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (!cpu_hdmi_active_ || cpu_hdmi_overlay_visible_) return false;
		}
		const Error error = cpu_hdmi_.ShowPicture(*picture);
		if (!error.ok()) Log("loading_picture", "", "", "show", error);
		return error.ok();
	}

	Error LoadComputerMediaStream(const std::string& path, const std::string& package_id,
		std::uint64_t generation, std::uint32_t size, const MediaDataQuery& cartridge)
	{
		if (!ValidAbsolutePath(path) || !ValidPackageId(package_id) || generation == 0 ||
			size < native::generated::FesSimpleComputerMediaStreamMinBytes ||
			size > (cartridge.game_id.empty() ? native::generated::FesSimpleComputerMediaStreamMaxBytes : native::kPceCdMaximumBytes))
			return Invalid("invalid media stream request");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("FES computer is not available");
			if (generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("media stream package or generation changed");
			const auto& media = status_.capabilities.media_stream;
			if (media.interface.id.empty())
				return {ErrorCode::unsupported_interface, "observed media stream is unavailable", "compatibility"};
			if (size < media.min_bytes || size > media.max_bytes)
				return Invalid("media exceeds observed endpoint capacity");
			busy_ = true;
		}
		const bool picture_shown = ShowLoadingPicture();
		const Error error = hardware_.LoadComputerMediaStream(path, size, cartridge);
		if (picture_shown) cpu_hdmi_.SetOverlayVisible(false);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_.error = error;
			// Preserve ownership/package/generation if cleanup could not synchronize.
			if (error.phase == "recovery") {
				status_.state = State::reboot_required;
				// The terminal recovery error owns reconciliation now. A fault queued
				// while busy must not leave Stop permanently blocked by its marker.
				RetireCoreGeneration();
				pending_fault_generation_ = 0;
			}
			busy_ = false;
		}
		condition_.notify_all();
		return error;
	}

	Error WriteNdsTouch(std::uint64_t generation, unsigned x, unsigned y, bool down)
	{
		const Error error = hardware_.SetNdsTouch(x, y, down);
		if (!error.ok() && error.code != ErrorCode::invalid_request && error.code != ErrorCode::unsupported_interface)
			ReportHardwareFault({generation, error});
		return error;
	}

	Error SetNdsTouch(const std::string& instance, const std::string& package_id,
		std::uint64_t generation, unsigned x, unsigned y, bool down)
	{
		if (!ValidPackageId(package_id) || !generation || x >= CpuHdmiScaler::kOutWidth || y >= CpuHdmiScaler::kOutHeight)
			return Invalid("invalid DS stylus report");
		unsigned px = 0, py = 0;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || stopping_ || pending_fault_generation_ ||
				status_.state != State::running_development)
				return Busy("DS stylus is unavailable");
			if (instance_.empty() || instance != instance_ || generation != active_generation_ ||
				generation != status_.generation || package_id != status_.active_package.package_id)
				return Invalid("DS stylus session changed");
			if (!native::DeclaresDe25NdsLoader(status_.active_package.descriptor))
				return {ErrorCode::unsupported_interface, "DS stylus requires the native loader", "compatibility"};
			if (down && status_.menu_display.launcher_focus) return {};
			const bool custom_pres = appcore_slots_.HasCustomPresenter();
			if (down && !custom_pres && (!cpu_hdmi_active_ || !cpu_hdmi_.Running()))
				return Busy("DS picture is unavailable");
			// Leaving the lower LCD lifts the pen. Explicit releases must also
			// reach the guest while the presenter is stopped.
			down = down && (custom_pres
				? appcore_slots_.MapNdsTouchPixel(x, y, &px, &py)
				: native::De25NdsTouchPixel(cpu_hdmi_.Picture(), x, y, &px, &py));
			busy_ = true;
		}
		const Error error = WriteNdsTouch(generation, px, py, down);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		return error;
	}

	Error SendMouseRelative(const std::string& package_id, std::uint64_t generation,
		std::int16_t dx, std::int16_t dy, std::uint8_t buttons)
	{
		using namespace native::generated;
		if (!ValidPackageId(package_id) || generation == 0 || buttons > 3)
			return Invalid("invalid relative mouse input");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (busy_ || !started_ || pending_fault_generation_ != 0)
				return Busy("mouse session is not available");
			// With no core running the caller's generation is over for good. Busy
			// would tell it to try again.
			if (status_.state != State::running_development || generation != active_generation_ || generation != status_.generation || package_id != status_.active_package.package_id)
				return Invalid("mouse package or generation changed");
			if (!DeclaresComputerInterface(status_.active_package.descriptor, FesComputerInterfaceMouseRelativeID) &&
				!(status_.active_package.descriptor.abi.id == "fes.core" &&
				  RequiresInterface(status_.active_package.descriptor, "fes.input.pointer")))
				return {ErrorCode::unsupported_interface, "mouse requires fes.computer with fes.mouse.relative or fes.core with fes.input.pointer", "compatibility"};
			busy_ = true;
		}
		const Error error = hardware_.SendMouseRelative(dx, dy, buttons);
		if (!error.ok() && error.code != ErrorCode::invalid_request && error.code != ErrorCode::unsupported_interface)
			ReportHardwareFault({generation, error});
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		return error;
	}

	Error SetKeyboardHid(const std::string& instance, const std::string& package_id, std::uint64_t generation,
		const KeyboardHidRows& rows)
	{
		using namespace native::generated;
		if (!ValidPackageId(package_id) || generation == 0 ||
			(rows[0] & FesComputerKeyboardReservedRow0Mask) != 0 ||
			(rows[FesComputerKeyboardModifierRow] & ~FesComputerKeyboardModifierMask) != 0)
			return Invalid("invalid keyboard HID snapshot");
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (!started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("keyboard session is not available");
			if (instance_.empty() || instance != instance_ || generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("keyboard package or generation changed");
			if (!TakesKeyboardHid(status_.active_package.descriptor))
				return {ErrorCode::unsupported_interface,
					"the running core declares no fes.keyboard.hid", "compatibility"};
			bool neutral = true;
			for (const std::uint16_t row : rows) if (row != 0) neutral = false;
			if (status_.menu_display.launcher_focus && !neutral) return {};
			if (busy_) {
				if (!keyboard_service_busy_)
					return Busy("keyboard session is not available");
				// Preserve each snapshot while the event worker owns the mailbox.
				// Coalescing here can erase a press when its release arrives before
				// the worker gets another turn.
				keyboard_snapshots_.push_back(rows);
				keyboard_generation_ = generation;
				keyboard_steps_ = 0;
				return {};
			}
			if (!keyboard_snapshots_.empty()) {
				// Keep later requests behind queued snapshots, even between worker
				// steps when no hardware operation currently owns the runtime.
				keyboard_snapshots_.push_back(rows);
				keyboard_generation_ = generation;
				keyboard_steps_ = 0;
				return {};
			}
			busy_ = true;
		}
		const Error error = hardware_.SetKeyboardHid(rows);
		if (error.ok())
			MirrorKeyboardHidToAppCore(rows);
		// A failed row exchange may have applied part of the snapshot. Retire this
		// generation through the one-shot input fault cleanup, as for controllers.
		if (!error.ok() && error.code != ErrorCode::invalid_request &&
			error.code != ErrorCode::unsupported_interface)
			ReportHardwareFault({generation, error});
		const bool pending = error.ok() && hardware_.KeyboardPending();
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
			// Key events the core refused or has not delivered yet: the
			// keyboard thread takes the later steps.
			keyboard_generation_ = pending ? generation : 0;
			keyboard_steps_ = 0;
		}
		condition_.notify_all();
		return error;
	}

	Error InsertMedia(const std::string& path, const std::string& package_id,
		std::uint64_t generation, std::uint8_t unit, std::uint32_t size)
	{
		using namespace native::generated;
		const std::uint32_t min_bytes = unit == FesComputerAtapiCdUnit
			? FesComputerAtapiCdMinBytes : FesComputerMediaMinBytes;
		const std::uint32_t max_bytes = unit == FesComputerAtapiCdUnit
			? FesComputerAtapiCdMaxBytes : FesComputerMediaMaxBytes;
		if (!ValidAbsolutePath(path) || !ValidPackageId(package_id) || generation == 0 ||
			unit >= FesComputerMediaUnitCount || size < min_bytes ||
			size > max_bytes)
			return Invalid("invalid media unit request");
		std::string system, core;
		bool custom_active = false;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			const Error rejected = AdmitMediaUnit(lock, package_id, generation, unit);
			if (!rejected.ok()) return rejected;
			for (const MediaUnitCapability& observed : status_.capabilities.media_units)
				if (observed.unit == unit && (size < observed.min_bytes || size > observed.max_bytes))
					return Invalid("media size is outside the observed unit limits");
			busy_ = true;
			system = status_.system;
			core = status_.core;
			custom_active = appcore_custom_active_;
		}
		LinuxAppCoreSlotSession::PreparedMediaUnit prepared_media;
		if (custom_active) {
			const Error flushed = appcore_slots_.FlushMediaUnit(unit);
			if (!flushed.ok())
				return RestoreAfterSaveFailure("insert_media", system, core, generation, flushed);
			const Error prep = LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(
				unit, path, size, "", &prepared_media);
			if (!prep.ok()) {
				FinishMediaUnit(false);
				Log("insert_media", system, core, "request", prep);
				return prep;
			}
		}
		// Execution stays released. Cleanup ejects only a transfer that accepted
		// or ambiguously issued Begin; a rejected replacement retains the disk.
		Error error = hardware_.InsertComputerMedia(unit, path, size);
		if (error.ok() && custom_active) {
			error = appcore_slots_.InstallPreparedMediaUnit(std::move(prepared_media));
		}
		if (error.code == ErrorCode::save_failed)
			return RestoreAfterSaveFailure("insert_media", system, core, generation, error);
		FinishMediaUnit(error.code != ErrorCode::unsupported_interface);
		Log("insert_media", system, core, error.ok() ? "running" : "request", error);
		return error;
	}

	Error InsertLibraryMedia(const std::string& path, const std::string& package_id,
		std::uint64_t generation, std::uint8_t unit, std::uint32_t size,
		const std::string& root, const MediaDataBinding& binding)
	{
		if (!ValidAbsolutePath(path) || !ValidAbsolutePath(root) || !ValidPackageId(package_id) ||
			!ValidPackageId(binding.base_media_id) || generation == 0 || binding.unit != unit ||
			(unit == native::generated::FesComputerPcFloppyUnitA || unit == native::generated::FesComputerPcFloppyUnitB ?
				!native::PcFloppySizeAdmitted(size) :
				unit != 0 || (size != native::generated::FesComputerC64DiskBytes &&
					size != native::generated::FesComputerPcxtFloppyBytes && size != native::kAtariStTrackImageBytes && !native::InferAtariStGeometry(size))) ||
			!ValidLibraryGameId(binding.game_id))
			return Invalid("invalid library media request");
		std::string system, core;
		bool custom_active = false;
		CoreDescriptor active_descriptor;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			const Error rejected = AdmitMediaUnit(lock, package_id, generation, unit);
			if (!rejected.ok()) return rejected;
			busy_ = true; system = status_.system; core = status_.core;
			custom_active = appcore_custom_active_;
			if (custom_active) active_descriptor = status_.active_package.descriptor;
		}
		LinuxAppCoreSlotSession::PreparedMediaUnit prepared_media;
		if (custom_active) {
			const Error flushed = appcore_slots_.FlushMediaUnit(unit);
			if (!flushed.ok())
				return RestoreAfterSaveFailure("insert_library_media", system, core, generation, flushed);
			const Error prep = !binding.write_protected ?
				LinuxAppCoreSlotSession::PrepareLibraryMediaUnit(
					active_descriptor, unit, path, size, root, binding, &prepared_media) :
				LinuxAppCoreSlotSession::PrepareReadOnlyMediaUnit(
					unit, path, size, binding.base_media_id, &prepared_media);
			if (!prep.ok()) {
				FinishMediaUnit(false);
				Log("insert_library_media", system, core, "request", prep);
				return prep;
			}
		}
		Error error = hardware_.InsertLibraryComputerMedia(unit, path, size, root, binding);
		if (error.ok() && custom_active) {
			error = appcore_slots_.InstallPreparedMediaUnit(std::move(prepared_media));
		}
		if (error.code == ErrorCode::save_failed && error.phase != "request")
			return RestoreAfterSaveFailure("insert_library_media", system, core, generation, error);
		FinishMediaUnit(error.code != ErrorCode::unsupported_interface);
		Log("insert_library_media", system, core, error.ok() ? "running" : "request", error);
		return error;
	}

	Error SaveMedia(const std::string& package_id, std::uint64_t generation, std::uint8_t unit)
	{
		if (!ValidPackageId(package_id) || generation == 0 || unit != 0)
			return Invalid("invalid media save binding");
		std::string system, core;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			const Error rejected = AdmitMediaUnit(lock, package_id, generation, unit);
			if (!rejected.ok()) return rejected;
			bool persistent = false;
			for (const auto& media : status_.capabilities.media_units) {
				if (media.unit != unit) continue;
				if (!media.saveable)
					return {ErrorCode::unsupported_interface,
						"media unit does not support an explicit save while the computer is running", "compatibility"};
				if (media.persistence_mode == "persistent") persistent = true;
			}
			if (!persistent) return {ErrorCode::unsupported_interface,
				"media has no library data binding", "compatibility"};
			busy_ = true; system = status_.system; core = status_.core;
		}
		return RestoreAfterSaveFailure("save_media", system, core, generation, FlushAllSaves());
	}

	Error CaptureZx81Tape(const std::string& path, const std::string& package_id, std::uint64_t generation)
	{
		if (!ValidPackageId(package_id) || generation == 0 || path.empty())
			return Invalid("invalid ZX81 tape capture");
		std::string system, core;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			const Error rejected = AdmitMediaUnit(lock, package_id, generation, 0);
			if (!rejected.ok()) return rejected;
			busy_ = true; system = status_.system; core = status_.core;
		}
		const Error error = hardware_.CaptureZx81Tape(path);
		FinishMediaUnit(error.code != ErrorCode::unsupported_interface);
		Log("capture_zx81_tape", system, core, error.ok() ? "running" : "request", error);
		return error;
	}

	Error AcknowledgeZx81Tape(const std::string& package_id, std::uint64_t generation)
	{
		if (!ValidPackageId(package_id) || generation == 0)
			return Invalid("invalid ZX81 tape acknowledgement");
		std::string system, core;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			const Error rejected = AdmitMediaUnit(lock, package_id, generation, 0);
			if (!rejected.ok()) return rejected;
			busy_ = true; system = status_.system; core = status_.core;
		}
		const Error error = hardware_.AcknowledgeZx81Tape();
		if (error.code == ErrorCode::save_failed)
			return RestoreAfterSaveFailure("acknowledge_zx81_tape", system, core, generation, error);
		FinishMediaUnit(error.code != ErrorCode::unsupported_interface);
		Log("acknowledge_zx81_tape", system, core, error.ok() ? "running" : "request", error);
		return error;
	}

	Error CoreOptions(const std::string& package_id, std::uint64_t generation,
		const CoreOptionChange* change, std::vector<CoreOption>* options)
	{
		if (!ValidPackageId(package_id) || generation == 0 || options == nullptr)
			return Invalid("invalid core settings request");
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				return Busy("core settings are not available");
			if (generation != active_generation_ || generation != status_.generation ||
				package_id != status_.active_package.package_id)
				return Invalid("core settings package or generation changed");
			busy_ = true;
		}
		Error error = change ? hardware_.SetCoreOption(change->id, change->value) : Error{};
		if (error.ok()) error = hardware_.CoreOptions(options);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			busy_ = false;
		}
		condition_.notify_all();
		return error;
	}

	Error EjectMedia(const std::string& package_id, std::uint64_t generation,
		std::uint8_t unit)
	{
		if (!ValidPackageId(package_id) || generation == 0 ||
			unit >= native::generated::FesComputerMediaUnitCount)
			return Invalid("invalid media unit request");
		std::string system, core;
		bool custom_active = false;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			const Error rejected = AdmitMediaUnit(lock, package_id, generation, unit);
			if (!rejected.ok()) return rejected;
			busy_ = true;
			system = status_.system;
			core = status_.core;
			custom_active = appcore_custom_active_;
		}
		if (custom_active) {
			const Error flushed = appcore_slots_.FlushMediaUnit(unit);
			if (!flushed.ok())
				return RestoreAfterSaveFailure("eject_media", system, core, generation, flushed);
		}
		const Error error = hardware_.EjectComputerMedia(unit);
		if (error.ok() && custom_active) appcore_slots_.UnbindMediaUnit(unit);
		if (error.code == ErrorCode::save_failed)
			return RestoreAfterSaveFailure("eject_media", system, core, generation, error);
		FinishMediaUnit(error.code != ErrorCode::unsupported_interface);
		Log("eject_media", system, core, error.ok() ? "running" : "request", error);
		return error;
	}

    Error CaptureAudio(std::uint32_t after_seq, CapturedAudioChunk* result)
    {
        if (!result) return Invalid("missing audio capture output");
        *result = {};
        {
            std::unique_lock<std::mutex> lock(mutex_);
            if (!started_ || stopping_ || pending_fault_generation_)
                return Busy("audio capture requires a healthy running runtime");
            if (!audio_tap_active_) {
                // Stop, launch, replace, and fault recovery retire the tap and
                // then release mutex_ before hardware revokes the HPS window.
                // A lazy restart in that gap would remap the retiring window.
                if (busy_)
                    return Busy("audio capture requires a healthy running runtime");
                audio_tap_.Start(&hardware_);
                audio_tap_active_ = true;
            }
        }
        return audio_tap_.Capture(after_seq, result);
    }

    Error CaptureFrame(FrameCaptureSource source, CapturedFrame* result)
    {
        if (!result) return Invalid("missing frame capture output");
        *result = {};
        std::future<CapturedFrame> queued;
        std::future<DreamcastFrame> dc_queued;
        bool use_dc = false;
        bool use_menu = false;
        {
            std::unique_lock<std::mutex> lock(mutex_);
            if (!started_ || stopping_ || pending_fault_generation_)
                return Busy("frame capture requires a healthy running runtime");
            if (status_.state == State::running_development) {
                if (cpu_hdmi_active_) {
                    const Error err = cpu_hdmi_.QueueFrameCapture(source, &queued);
                    if (!err.ok()) return err;
                } else if (appcore_slots_.HasCustomPresenter()) {
                    const Error err = appcore_slots_.QueueFrameCapture(source, &queued);
                    if (!err.ok()) return err;
                } else if (status_.active_package.descriptor.core.id == "fes.menu" &&
                    status_.menu_display.available) {
                    if (source == FrameCaptureSource::raw)
                        return {ErrorCode::unsupported_target, "raw core capture requires an active capture-capable core", "capture"};
                    WaitForMenuCapture(lock);
                    if (!started_ || stopping_ || pending_fault_generation_ || busy_ ||
                        status_.state != State::running_development ||
                        status_.active_package.descriptor.core.id != "fes.menu" ||
                        !status_.menu_display.available)
                        return Busy("MENU display changed during frame capture");
                    busy_ = true;
                    menu_frame_busy_ = true;
                    menu_read_busy_ = true;
                    use_menu = true;
                } else if (status_.active_package.descriptor.core.id == "fes.dreamcast") {
                    if (source == FrameCaptureSource::display)
                        return {ErrorCode::unsupported_target, "Dreamcast without CPU HDMI exposes raw field capture only", "capture"};
                    const Error err = hardware_.QueueDreamcastFrame(&dc_queued);
                    if (!err.ok()) return err;
                    use_dc = true;
                } else {
                    return {ErrorCode::unsupported_target, "active core does not expose DE25 frame capture", "capture"};
                }
            } else if (status_.state == State::idle && status_.menu_display.available) {
                if (source == FrameCaptureSource::raw)
                    return {ErrorCode::unsupported_target, "raw core capture requires an active capture-capable core", "capture"};
                WaitForMenuCapture(lock);
                if (!started_ || stopping_ || pending_fault_generation_ || busy_ ||
                    status_.state != State::idle || !status_.menu_display.available)
                    return Busy("MENU display changed during frame capture");
                busy_ = true;
                menu_frame_busy_ = true;
                menu_read_busy_ = true;
                use_menu = true;
            } else {
                return {ErrorCode::unsupported_target, "no active DE25 display or capture source", "capture"};
            }
        }
        if (use_menu) {
            const Error err = hardware_.CaptureMenuFrame(result);
            if (err.ok() && result->monotonic_ns == 0) {
                result->monotonic_ns = CaptureMonotonicNs();
            }
            {
                std::lock_guard<std::mutex> lock(mutex_);
                busy_ = false;
                menu_frame_busy_ = false;
                menu_read_busy_ = false;
            }
            condition_.notify_all();
            return err;
        }
        if (use_dc) {
            if (!dc_queued.valid() || dc_queued.wait_for(std::chrono::seconds(4)) != std::future_status::ready)
                return {ErrorCode::io_failed, "Dreamcast capture did not complete", "capture"};
            DreamcastFrame dc = dc_queued.get();
            if (!dc.error.ok()) return dc.error;
            if (dc.ppm.rfind("P6\n", 0) != 0)
                return {ErrorCode::io_failed, "invalid Dreamcast PPM header", "capture"};
            const auto line1 = dc.ppm.find('\n', 3);
            if (line1 == std::string::npos)
                return {ErrorCode::io_failed, "invalid Dreamcast PPM dimensions", "capture"};
            const auto line2 = dc.ppm.find('\n', line1 + 1);
            if (line2 == std::string::npos || dc.ppm.substr(line1 + 1, line2 - line1 - 1) != "255")
                return {ErrorCode::io_failed, "invalid Dreamcast PPM maxval", "capture"};
            std::uint32_t w = 0, h = 0;
            const std::string dims = dc.ppm.substr(3, line1 - 3);
            const auto space = dims.find(' ');
            if (space == std::string::npos)
                return {ErrorCode::io_failed, "invalid Dreamcast PPM dimension separator", "capture"};
            try {
                w = static_cast<std::uint32_t>(std::stoul(dims.substr(0, space)));
                h = static_cast<std::uint32_t>(std::stoul(dims.substr(space + 1)));
            } catch (...) {
                return {ErrorCode::io_failed, "invalid Dreamcast PPM dimensions", "capture"};
            }
            const std::size_t header_bytes = line2 + 1;
            const std::size_t expected = static_cast<std::size_t>(w) * static_cast<std::size_t>(h) * 3u;
            if (!w || !h || w > 1280 || h > 720 || dc.ppm.size() != header_bytes + expected)
                return {ErrorCode::io_failed, "Dreamcast PPM payload size mismatch", "capture"};
            result->source = "raw";
            result->capture_format = "bgr888";
            result->width = w;
            result->height = h;
            result->stride = w * 3u;
            result->monotonic_ns = CaptureMonotonicNs();
            result->rgb24 = dc.ppm.substr(header_bytes, expected);
            return {};
        }
        if (!queued.valid() || queued.wait_for(std::chrono::seconds(4)) != std::future_status::ready)
            return {ErrorCode::io_failed, "frame capture did not complete", "capture"};
        CapturedFrame frame = queued.get();
        if (!frame.error.ok()) return frame.error;
        if (frame.monotonic_ns == 0) {
            frame.monotonic_ns = CaptureMonotonicNs();
        }
        *result = std::move(frame);
        return {};
    }

    Error CaptureDreamcastFrame(const std::string& instance, const std::string& package,
        std::uint64_t generation, std::string* ppm)
    {
        if (!ppm) return Invalid("missing Dreamcast frame output");
        ppm->clear();
        const auto active = [&] {
            return started_ && !stopping_ && !busy_ && !pending_fault_generation_ &&
                status_.state == State::running_development &&
                status_.active_package.descriptor.core.id == "fes.dreamcast" &&
                !instance_.empty() && instance == instance_ && generation &&
                generation == active_generation_ && generation == status_.generation &&
                !package.empty() && package == status_.active_package.package_id;
        };
        std::future<DreamcastFrame> result;
        {
            std::lock_guard<std::mutex> lock(mutex_);
            if (!active()) return Invalid("no matching running Dreamcast session");
            auto e = cpu_hdmi_active_ ? cpu_hdmi_.QueuePresentedFrame(&result)
                                      : hardware_.QueueDreamcastFrame(&result);
            if (!e.ok()) return e;
        }
        // Never block input, Stop or the fault worker while pixels are copied.
        if (!result.valid() || result.wait_for(std::chrono::seconds(4)) != std::future_status::ready)
            return {ErrorCode::io_failed, "Dreamcast capture did not complete", "capture"};
        auto frame = result.get();
        if (!frame.error.ok()) return frame.error;
        std::lock_guard<std::mutex> lock(mutex_);
        if (!active()) return Invalid("Dreamcast session changed during capture");
        *ppm = std::move(frame.ppm);
        return {};
    }

    Error NativeCapture(const NativeCaptureRequest& request, NativeCaptureStatus* result)
	{
		if (!result || !ValidPackageId(request.id) || !ValidPackageId(request.package_id) ||
			(request.action == NativeCaptureAction::start && !ValidPackageId(request.ticket)))
			return Invalid("invalid capture identity");
		std::lock_guard<std::mutex> lock(mutex_);
		if (!started_ || stopping_ || pending_fault_generation_ || status_.state != State::running_development)
			return Busy("capture requires an active core");
		if (instance_.empty() || request.instance != instance_ ||
			!request.generation || request.generation != active_generation_ || request.generation != status_.generation ||
			request.package_id != status_.active_package.package_id)
			return Invalid("capture runtime, package or generation changed");
		const auto& interfaces = status_.capabilities.active_interfaces;
		if (std::none_of(interfaces.begin(), interfaces.end(), [](const SupportedInterface& item) {
			return item.id == PC386CaptureID && item.major == 1 && item.minor == 0;
		})) return {ErrorCode::unsupported_target, "active package does not offer native capture", "capture"};
		if (request.action == NativeCaptureAction::start && busy_) return Busy("core lifecycle mutation is busy");
		const bool de25 = IsDe25PC386CaptureTarget(status_.active_package.descriptor);
		const std::string source_clock = de25
			? De25PC386CaptureClock(status_.active_package.descriptor)
			: std::string{};
		if (request.action == NativeCaptureAction::start && de25 && source_clock.empty())
			return {ErrorCode::unsupported_target, "active DE25 package has unknown native capture clock", "capture"};
		const auto error = capture_.Command(request, result, test_capture_reader_,
			de25 ? &hardware_ : nullptr, source_clock);
		if (request.action == NativeCaptureAction::start && !error.ok())
			log_.Write({"capture", status_.system, status_.core, "start", error});
		return error;
	}

#ifdef MISTER_RUNTIME_TESTING
	void SetCpuHdmiBackendFactory(std::function<std::unique_ptr<CpuHdmiBackend>()> factory)
	{
		std::lock_guard<std::mutex> lock(mutex_);
		cpu_hdmi_factory_ = std::move(factory);
	}
	void ReadAppCoreInputForTest(bool* armed, std::uint32_t* chord_flags,
		std::uint32_t* pad0_buttons, std::array<std::uint8_t, 8>* kbd_hid) const
	{
		const auto snap = appcore_slots_.ReadInputSnapshot();
		if (armed) *armed = snap.armed;
		if (chord_flags) *chord_flags = snap.chord_flags;
		if (pad0_buttons) *pad0_buttons = snap.pad_buttons[0];
		if (kbd_hid) *kbd_hid = snap.kbd_hid;
	}
#endif

	Error CpuHdmi(const CpuHdmiRequest& request, CpuHdmiStatus* result)
	{
		return CpuHdmiInternal(request, result);
	}

	Error CpuHdmiInternal(const CpuHdmiRequest& request, CpuHdmiStatus* result,
		std::uint64_t expected_generation = 0, bool caller_holds_busy = false)
	{
		if (!result) {
			if (caller_holds_busy) {
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
			}
			return Invalid("missing CPU HDMI status output");
		}
		if (request.action == CpuHdmiAction::status) {
			if (caller_holds_busy) {
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
			}
			*result = cpu_hdmi_.Status();
			return {};
		}
		if (request.action == CpuHdmiAction::stop) {
			std::uint64_t core_gen = 0, menu_gen = 0;
			bool overlay_was_open = false, release_pen = false;
			std::string pkg_id;
			{
				std::unique_lock<std::mutex> lock(mutex_);
				if (!caller_holds_busy) WaitForMenuFrame(lock);
				if (!caller_holds_busy && busy_) return Busy("core lifecycle mutation is busy");
				if (!cpu_hdmi_active_) {
					if (caller_holds_busy) busy_ = false;
					lock.unlock();
					if (caller_holds_busy) condition_.notify_all();
					*result = cpu_hdmi_.Status();
					return {};
				}
				busy_ = true;
				release_pen = native::DeclaresDe25NdsLoader(status_.active_package.descriptor);
				overlay_was_open = cpu_hdmi_overlay_visible_;
				core_gen = status_.generation;
				menu_gen = status_.menu_display.generation;
				pkg_id = status_.active_package.package_id;
				preparation_.reset();
			}
			const Error released = release_pen ? WriteNdsTouch(core_gen, 0, 0, false) : Error{};
			*result = cpu_hdmi_.Stop();
			if (!overlay_was_open) (void)hardware_.SetSessionDisplay(false, false);
			{
				std::lock_guard<std::mutex> lock(mutex_);
				cpu_hdmi_active_ = false;
				cpu_hdmi_overlay_visible_ = false;
				cpu_hdmi_active_request_ = CpuHdmiRequest{};
				if (status_.state == State::running_development && status_.generation == core_gen) {
					status_.menu_display = hardware_.menu_display();
					status_.menu_display.session = true;
					status_.menu_display.core_generation = core_gen;
					status_.menu_display.package_id = pkg_id;
					if (overlay_was_open && status_.menu_display.available) {
						status_.menu_display.generation =
							(next_menu_generation_ == std::numeric_limits<std::uint64_t>::max())
								? menu_gen
								: ++next_menu_generation_;
					} else {
						status_.menu_display.available = false;
						status_.menu_display.launcher_focus = false;
						status_.menu_display.generation = 0;
					}
				}
				busy_ = false;
			}
			condition_.notify_all();
			return released;
		}
		if (request.cpu >= 64 || request.poll_us < 10 || request.poll_us > 5000) {
			if (caller_holds_busy) {
				std::lock_guard<std::mutex> lock(mutex_);
				busy_ = false;
				condition_.notify_all();
			}
			return Invalid("invalid CPU HDMI parameters");
		}

		bool cleanup_previous = false;
		bool overlay_was_open = false;
		bool open_display = false;
		std::uint64_t core_gen = 0, menu_gen = 0;
		std::string pkg_id, system_name, core_name;
		std::unique_ptr<CpuHdmiBackend> backend;
		CpuHdmiNdsLayout nds_layout = CpuHdmiNdsLayout::none;
		CpuHdmiSlotPolicy slot_policy;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			if (!caller_holds_busy) WaitForMenuFrame(lock);
			auto release_if_held = [&]() {
				if (caller_holds_busy) {
					busy_ = false;
					lock.unlock();
					condition_.notify_all();
				}
			};
			if (expected_generation != 0 && status_.generation != expected_generation) {
				release_if_held();
				return {};
			}
			if ((!caller_holds_busy && busy_) || !started_ || stopping_ || pending_fault_generation_ ||
				status_.state != State::running_development) {
				release_if_held();
				return Busy("CPU HDMI requires an active core");
			}
			if (!caller_holds_busy && MenuFrameOutstanding()) {
				release_if_held();
				return Busy("menu presentation is busy");
			}
			if (native::DeclaresDe25NdsLoader(status_.active_package.descriptor))
				nds_layout = CpuHdmiNdsLayout::stacked;
			if (cpu_hdmi_active_ && cpu_hdmi_.Running()) {
				if (SameCpuHdmiConfig(request, cpu_hdmi_active_request_, nds_layout)) {
					if (caller_holds_busy) busy_ = false;
					lock.unlock();
					if (caller_holds_busy) condition_.notify_all();
					*result = cpu_hdmi_.Status();
					return {};
				}
				cleanup_previous = true;
			} else {
				cleanup_previous = cpu_hdmi_active_;
			}
			if (!SupportsCpuHdmiLocked()) {
				release_if_held();
				return {ErrorCode::unsupported_target,
					"active package does not support DE25 CPU HDMI capture path", "menu"};
			}
			slot_policy = ResolveLinuxCpuHdmiSlotPolicy(status_.active_package.descriptor);
			if (!slot_policy.enabled) {
				release_if_held();
				return {ErrorCode::unsupported_interface,
					"core package [cpu] topology does not allocate fes.routine.hdmi_scanout", "menu"};
			}
			overlay_was_open = status_.menu_display.available;
			open_display = !hardware_.menu_display().available;
			if (overlay_was_open && next_menu_generation_ == std::numeric_limits<std::uint64_t>::max()) {
				release_if_held();
				return Invalid("menu generation exhausted");
			}
			core_gen = status_.generation;
			menu_gen = status_.menu_display.generation;
			pkg_id = status_.active_package.package_id;
			system_name = status_.system;
			core_name = status_.core;
#ifdef MISTER_RUNTIME_TESTING
			backend = cpu_hdmi_factory_ ? cpu_hdmi_factory_() : CreateLinuxCpuHdmiBackend(hardware_);
#else
			backend = CreateLinuxCpuHdmiBackend(hardware_);
#endif
			busy_ = true;
			preparation_.reset();
		}
		if (cleanup_previous) {
			(void)cpu_hdmi_.Stop();
			std::lock_guard<std::mutex> lock(mutex_);
			cpu_hdmi_active_ = false;
			cpu_hdmi_overlay_visible_ = false;
			cpu_hdmi_active_request_ = CpuHdmiRequest{};
			status_.menu_display = hardware_.menu_display();
			status_.menu_display.session = true;
			status_.menu_display.core_generation = core_gen;
			status_.menu_display.package_id = pkg_id;
			if (overlay_was_open && status_.menu_display.available) {
				status_.menu_display.generation = menu_gen;
			} else {
				status_.menu_display.available = false;
				status_.menu_display.launcher_focus = false;
				status_.menu_display.generation = 0;
			}
			open_display = !hardware_.menu_display().available;
			menu_gen = status_.menu_display.generation;
		}
		bool opened_hw_display = false;
		if (open_display) {
			const Error disp_err = hardware_.SetSessionDisplay(true, false);
			if (!disp_err.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_.menu_display = hardware_.menu_display();
					status_.menu_display.session = true;
					status_.menu_display.core_generation = core_gen;
					status_.menu_display.package_id = pkg_id;
					status_.menu_display.available = false;
					status_.menu_display.launcher_focus = false;
					status_.menu_display.generation = 0;
					busy_ = false;
				}
				condition_.notify_all();
				Log("cpu_hdmi", system_name, core_name, "show", disp_err);
				return disp_err;
			}
			opened_hw_display = true;
		}
		const Error started = cpu_hdmi_.Start(request, std::move(backend), result, overlay_was_open, nds_layout, &slot_policy);
		if (!started.ok() && (opened_hw_display || cleanup_previous) && !overlay_was_open)
			(void)hardware_.SetSessionDisplay(false, false);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			cpu_hdmi_active_ = started.ok();
			cpu_hdmi_overlay_visible_ = started.ok() && overlay_was_open;
			cpu_hdmi_active_request_ = started.ok() ? request : CpuHdmiRequest{};
			status_.menu_display = hardware_.menu_display();
			status_.menu_display.session = true;
			status_.menu_display.core_generation = core_gen;
			status_.menu_display.package_id = pkg_id;
			if (started.ok()) {
				status_.menu_display.blitter = false;
				status_.menu_display.blitter_minor = 0;
				status_.menu_display.frame_mapping = false;
				status_.menu_display.available = overlay_was_open;
				if (overlay_was_open) {
					status_.menu_display.generation = ++next_menu_generation_;
					status_.menu_display.live.scanout_frame = MenuScanoutFrame::matching;
				} else {
					status_.menu_display.launcher_focus = false;
					status_.menu_display.generation = 0;
				}
			} else if (overlay_was_open) {
				if (cleanup_previous && status_.menu_display.available &&
					next_menu_generation_ < std::numeric_limits<std::uint64_t>::max()) {
					status_.menu_display.generation = ++next_menu_generation_;
				} else {
					status_.menu_display.generation = status_.menu_display.available ? menu_gen : 0;
				}
			} else {
				status_.menu_display.available = false;
				status_.menu_display.launcher_focus = false;
				status_.menu_display.generation = 0;
			}
			busy_ = false;
		}
		condition_.notify_all();
		if (!started.ok()) Log("cpu_hdmi", system_name, core_name, "start", started);
		return started;
	}

	bool SupportsCpuHdmiLocked() const
	{
		const auto& desc = status_.active_package.descriptor;
		const auto& ifaces = status_.capabilities.active_interfaces;
		const bool has_session = std::any_of(ifaces.begin(), ifaces.end(), [](const SupportedInterface& item) {
			return item.id == native::generated::FesComputerInterfaceVideoSessionDisplayID &&
				item.major == 1 && item.minor == 0;
		});
		return desc.target.platform == "de25_nano" && has_session && HasCaptureInterface(ifaces);
	}

	bool AllowsCpuHdmiByTopologyLocked() const
	{
		return ResolveLinuxCpuHdmiSlotPolicy(status_.active_package.descriptor).enabled;
	}

	void MaybeAutoStartCpuHdmi(std::uint64_t generation, bool caller_holds_busy = false)
	{
		std::string system_name, core_name;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if ((!caller_holds_busy && busy_) || !started_ || stopping_ || pending_fault_generation_ ||
				status_.state != State::running_development ||
				status_.generation != generation || cpu_hdmi_active_ ||
				!SupportsCpuHdmiLocked() || !AllowsCpuHdmiByTopologyLocked()) {
				if (caller_holds_busy) {
					busy_ = false;
					condition_.notify_all();
				}
				return;
			}
			system_name = status_.system;
			core_name = status_.core;
		}
		CpuHdmiRequest req;
		req.action = CpuHdmiAction::start;
		req.mode = CpuHdmiDeliveryMode::beam;
		req.scale = CpuHdmiScaleMode::bilinear;
		req.crt = CpuHdmiCrtMode::none;
		req.stripes = 8;
		req.cpu = -1;
		req.realtime = true;
		req.poll_us = 100;
		CpuHdmiStatus ignored;
		const Error err = CpuHdmiInternal(req, &ignored, generation, caller_holds_busy);
		if (!err.ok()) Log("cpu_hdmi", system_name, core_name, "auto_start", err);
	}

	Error HdmiPrShell(const HdmiPrShellRequest& request, HdmiPrShellStatus* result)
	{
		if (!result) return Invalid("missing HDMI+PR shell status output");
		if (request.action == HdmiPrShellAction::status) {
			if (!request.bundle_path.empty() || !request.package_id.empty() || !request.persona.empty() || request.requires_hps_window || request.has_ata_disk || !request.game_id.empty())
				return Invalid("HDMI+PR shell status takes no parameters");
			return hardware_.GetHdmiPrShellStatus(result);
		}
		switch (request.action) {
		case HdmiPrShellAction::status:
			break;
		case HdmiPrShellAction::start:
			if (!request.persona.empty() || request.requires_hps_window || request.has_ata_disk || !request.game_id.empty() ||
				(request.bundle_path.empty() && request.package_id.empty()) ||
				(!request.bundle_path.empty() && !ValidAbsolutePath(request.bundle_path)) ||
				(!request.package_id.empty() && !ValidPackageId(request.package_id)))
				return Invalid("HDMI+PR shell start requires a valid bundle_path or package_id");
			break;
		case HdmiPrShellAction::switch_persona:
			if (!request.bundle_path.empty() || !request.package_id.empty() || !ValidShellPersona(request.persona))
				return Invalid("HDMI+PR shell switch requires a valid persona");
			if (request.has_ata_disk != !request.game_id.empty() ||
				(request.has_ata_disk && (!native::ValidLibraryGameID(request.game_id) ||
					(request.persona != "pc286" && request.persona != "fes.pc286"))))
				return Invalid("HDMI+PR shell hard disk requires a pc286 persona and valid game identity");
			break;
		case HdmiPrShellAction::stop_to_idle:
		case HdmiPrShellAction::shutdown:
			if (!request.bundle_path.empty() || !request.package_id.empty() || !request.persona.empty() || request.requires_hps_window || request.has_ata_disk || !request.game_id.empty())
				return Invalid("HDMI+PR shell request carries unexpected parameters");
			break;
		}
		bool had_menu = false;
		bool restore_menu = false;
		bool prev_persona_running = false;
		std::uint64_t next_gen = 0;
		Status previous_status;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (!started_ || stopping_ || busy_ || pending_fault_generation_ != 0)
				return Busy("runtime mutation is busy");
			if (status_.state == State::reboot_required)
				return status_.error;
			if (request.action == HdmiPrShellAction::start) {
				if (status_.state != State::idle)
					return Busy("persistent HDMI+PR shell requires idle runtime");
				if (hdmi_pr_shell_active_)
					return Busy("persistent HDMI+PR shell is already active");
				had_menu = status_.menu_display.available;
				previous_status = status_;
				busy_ = true;
				RetireAudioTap();
			} else if (request.action == HdmiPrShellAction::switch_persona ||
				request.action == HdmiPrShellAction::stop_to_idle) {
				if (!hdmi_pr_shell_active_)
					return Invalid("persistent HDMI+PR shell is not active");
				if (status_.state != State::idle &&
					!(hdmi_pr_shell_persona_running_ && status_.state == State::running_development))
					return Busy("persistent HDMI+PR shell requires idle runtime");
				if (request.action == HdmiPrShellAction::switch_persona) {
					if (next_generation_ == std::numeric_limits<std::uint64_t>::max())
						return Busy("runtime generation exhausted");
					next_gen = ++next_generation_;
				}
				previous_status = status_;
				prev_persona_running = hdmi_pr_shell_persona_running_;
				busy_ = true;
			} else if (request.action == HdmiPrShellAction::shutdown) {
				if (!hdmi_pr_shell_active_) {
					lock.unlock();
					return hardware_.GetHdmiPrShellStatus(result);
				}
				if (status_.state != State::idle &&
					!(hdmi_pr_shell_persona_running_ && status_.state == State::running_development))
					return Busy("persistent HDMI+PR shell requires idle runtime");
				previous_status = status_;
				prev_persona_running = hdmi_pr_shell_persona_running_;
				restore_menu = hdmi_pr_shell_restore_menu_;
				busy_ = true;
			}
		}

		if (request.action == HdmiPrShellAction::start) {
			const HardwareResult started = hardware_.StartHdmiPrShell(
				request.bundle_path, request.package_id, 20000, result);
			if (started.error.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_ = FreshStatus(State::idle);
					hdmi_pr_shell_active_ = true;
					hdmi_pr_shell_restore_menu_ = had_menu;
					busy_ = false;
				}
				condition_.notify_all();
				Log("hdmi_pr_shell", "", "fes.menu", "start");
				return {};
			}
			Log("hdmi_pr_shell", "", "", "start", started.error);
			if (result->poisoned) {
				const Error recovery = IdleFailure(started.error);
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_ = FreshStatus(State::reboot_required);
					status_.error = recovery;
					hdmi_pr_shell_active_ = true;
					hdmi_pr_shell_restore_menu_ = had_menu;
					busy_ = false;
				}
				condition_.notify_all();
				EmitFence(kDiagnosticKindFenceRecovery, "error", "hdmi_pr_shell", false);
				return started.error;
			}
			if (started.mutation_attempted && had_menu) {
				const HardwareResult restored = hardware_.LoadIdle();
				if (!restored.error.ok()) {
					const Error recovery = IdleFailure(restored.error);
					{
						std::lock_guard<std::mutex> lock(mutex_);
						status_ = FreshStatus(State::reboot_required);
						status_.error = recovery;
						busy_ = false;
					}
					condition_.notify_all();
					EmitFence(kDiagnosticKindFenceRecovery, "error", "hdmi_pr_shell", false);
					return recovery;
				}
				previous_status = FreshStatus(State::idle);
			}
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_ = previous_status;
				status_.error = started.error;
				busy_ = false;
			}
			condition_.notify_all();
			return started.error;
		}

		std::uint64_t retired_generation = 0;
		if ((request.action == HdmiPrShellAction::switch_persona ||
			request.action == HdmiPrShellAction::stop_to_idle ||
			request.action == HdmiPrShellAction::shutdown) && prev_persona_running) {
			{
				std::lock_guard<std::mutex> lock(mutex_);
				retired_generation = active_generation_;
				RetireCoreGeneration();
			}
			const Error saved = FlushAllSaves();
			if (!saved.ok()) {
				hardware_.GetHdmiPrShellStatus(result);
				return RestoreAfterSaveFailure("hdmi_pr_shell", previous_status.system,
					previous_status.core, retired_generation, saved);
			}
		} else if (request.action == HdmiPrShellAction::switch_persona ||
			request.action == HdmiPrShellAction::stop_to_idle ||
			request.action == HdmiPrShellAction::shutdown) {
			std::lock_guard<std::mutex> lock(mutex_);
			RetireAudioTap();
			if (cpu_hdmi_active_ || cpu_hdmi_.Running()) {
				(void)cpu_hdmi_.Stop();
				cpu_hdmi_active_ = false;
				cpu_hdmi_overlay_visible_ = false;
				cpu_hdmi_active_request_ = CpuHdmiRequest{};
				preparation_.reset();
			}
		}

		if (request.action == HdmiPrShellAction::switch_persona ||
			request.action == HdmiPrShellAction::stop_to_idle) {
			if (request.action == HdmiPrShellAction::switch_persona) {
				std::lock_guard<std::mutex> lock(mutex_);
				active_generation_ = next_gen;
				pending_fault_generation_ = 0;
			}
			const HardwareResult res = (request.action == HdmiPrShellAction::switch_persona)
				? hardware_.SwitchHdmiPrShellPersona(request.persona, request.requires_hps_window, request.has_ata_disk ? 120000 : 20000, result, next_gen, request.firmware_path,
					request.game_id, request.has_ata_disk ? &request.ata_disk : nullptr)
				: hardware_.StopHdmiPrShellToIdle(20000, result);
			const char* phase = request.action == HdmiPrShellAction::switch_persona ? "switch" : "stop_to_idle";
			if (res.error.ok()) {
				bool auto_start_cpu_hdmi = false;
				{
					std::lock_guard<std::mutex> lock(mutex_);
					if (request.action == HdmiPrShellAction::switch_persona && result->core_running) {
						status_ = FreshStatus(State::running_development);
						active_generation_ = next_gen;
						status_.generation = next_gen;
						status_.execution = Execution::development;
						status_.core = result->active_core_id;
						status_.declared_core = result->active_core_id;
						status_.system.clear();
						status_.package_id = result->package_id;
						status_.active_package.package_id = result->package_id;
						status_.core_data.mode = "volatile";
						const Capabilities observed = hardware_.capabilities();
						if (result->has_active_descriptor) {
							status_.capabilities = observed;
							status_.active_package.descriptor = result->active_descriptor;
							if (!result->package_id.empty()) {
								status_.active_package.observed.abi = result->active_descriptor.abi;
								status_.active_package.observed.build_id = result->active_descriptor.build.id;
							}
							NegotiateActiveInterfaces(result->active_descriptor, test_capture_reader_, status_.capabilities);
						} else {
							status_.capabilities.media_units = observed.media_units;
						}
						RecomputeComputerPersistence();
						hdmi_pr_shell_persona_running_ = true;
						if (status_.active_package.descriptor.target.platform == "de25_nano") {
							appcore_slots_.Start(status_.active_package.descriptor);
						}
						auto_start_cpu_hdmi = !cpu_hdmi_active_ && SupportsCpuHdmiLocked() && AllowsCpuHdmiByTopologyLocked();
					} else {
						RetireCoreGeneration();
						pending_fault_generation_ = 0;
						status_ = FreshStatus(State::idle);
						hdmi_pr_shell_persona_running_ = false;
					}
					status_.error = {};
					busy_ = auto_start_cpu_hdmi;
				}
				if (auto_start_cpu_hdmi) {
					Log("hdmi_pr_shell", "", res.observed_core, phase);
					MaybeAutoStartCpuHdmi(next_gen, true);
				} else {
					condition_.notify_all();
					Log("hdmi_pr_shell", "", res.observed_core, phase);
				}
				return {};
			}
			Log("hdmi_pr_shell", "", "", phase, res.error);
			if (result->poisoned) {
				const Error recovery = IdleFailure(res.error);
				{
					std::lock_guard<std::mutex> lock(mutex_);
					RetireCoreGeneration();
					pending_fault_generation_ = 0;
					hdmi_pr_shell_persona_running_ = false;
					status_ = FreshStatus(State::reboot_required);
					status_.error = recovery;
					busy_ = false;
				}
				condition_.notify_all();
				EmitFence(kDiagnosticKindFenceRecovery, "error", "hdmi_pr_shell", false);
				return res.error;
			}
			if (!res.mutation_attempted && prev_persona_running) {
				const Error restored = hardware_.RestoreInput(retired_generation);
				if (!restored.ok()) {
					const Error recovery = IdleFailure(restored);
					{
						std::lock_guard<std::mutex> lock(mutex_);
						RetireCoreGeneration();
						pending_fault_generation_ = 0;
						hdmi_pr_shell_persona_running_ = false;
						status_ = FreshStatus(State::reboot_required);
						status_.error = recovery;
						busy_ = false;
					}
					condition_.notify_all();
					Log("hdmi_pr_shell", previous_status.system, previous_status.core, "recovery", recovery);
					EmitFence(kDiagnosticKindFenceRecovery, "error", "hdmi_pr_shell", false);
					return recovery;
				}
			}
			bool restore_cpu_hdmi = false;
			{
				std::lock_guard<std::mutex> lock(mutex_);
				if (res.mutation_attempted) {
					RetireCoreGeneration();
					pending_fault_generation_ = 0;
					hdmi_pr_shell_persona_running_ = false;
					status_ = FreshStatus(State::idle);
					status_.error = res.error;
				} else {
					if (prev_persona_running) {
						active_generation_ = retired_generation;
						pending_fault_generation_ = 0;
					} else {
						RetireCoreGeneration();
						pending_fault_generation_ = 0;
					}
					status_ = previous_status;
					status_.error = res.error;
					hdmi_pr_shell_persona_running_ = prev_persona_running;
					if (prev_persona_running) {
						restore_cpu_hdmi = !cpu_hdmi_active_ && SupportsCpuHdmiLocked() && AllowsCpuHdmiByTopologyLocked();
					}
				}
				busy_ = restore_cpu_hdmi;
			}
			if (restore_cpu_hdmi) {
				MaybeAutoStartCpuHdmi(retired_generation, true);
			} else {
				condition_.notify_all();
			}
			return res.error;
		}

		const HardwareResult shut = hardware_.ShutdownHdmiPrShell(20000, result);
		if (!shut.error.ok()) {
			const Error recovery = IdleFailure(shut.error);
			{
				std::lock_guard<std::mutex> lock(mutex_);
				hdmi_pr_shell_persona_running_ = false;
				status_ = FreshStatus(State::reboot_required);
				status_.error = recovery;
				busy_ = false;
			}
			condition_.notify_all();
			Log("hdmi_pr_shell", "", "", "shutdown", recovery);
			EmitFence(kDiagnosticKindFenceRecovery, "error", "hdmi_pr_shell", false);
			return shut.error;
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			hdmi_pr_shell_active_ = false;
			hdmi_pr_shell_persona_running_ = false;
			hdmi_pr_shell_restore_menu_ = false;
		}
		if (restore_menu) {
			const HardwareResult idle = hardware_.LoadIdle();
			if (!idle.error.ok()) {
				const Error recovery = IdleFailure(idle.error);
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_ = FreshStatus(State::reboot_required);
					status_.error = recovery;
					busy_ = false;
				}
				condition_.notify_all();
				Log("hdmi_pr_shell", "", "", "restore_idle", recovery);
				EmitFence(kDiagnosticKindFenceRecovery, "error", "hdmi_pr_shell", false);
				return recovery;
			}
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_ = FreshStatus(State::idle);
			busy_ = false;
		}
		condition_.notify_all();
		Log("hdmi_pr_shell", "", "", "shutdown");
		return {};
	}

	Error Stop(bool dreamcast_only = false)
	{
		LogRecord immediate;
		bool return_immediately = false;
		bool retire_shell = false;
		bool restore_menu_from_shell = false;
		std::uint64_t retired_generation = 0;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (busy_ || pending_fault_generation_ != 0 || !started_) {
				immediate = {"stop", status_.system, status_.core, "validate",
					Busy("runtime mutation is busy")};
				return_immediately = true;
			} else if (dreamcast_only && (status_.state != State::running_development ||
				status_.active_package.descriptor.core.id != "fes.dreamcast")) {
				immediate = {"stop", status_.system, status_.core, "validate",
					Invalid("no running Dreamcast WIP session")};
				return_immediately = true;
			} else if (status_.state == State::reboot_required) {
				immediate = {"stop", "", "", "validate",
					status_.error};
				return_immediately = true;
			} else if (hdmi_pr_shell_active_ &&
				(status_.state == State::idle ||
				 (hdmi_pr_shell_persona_running_ && status_.state == State::running_development))) {
				busy_ = true;
				retire_shell = true;
				restore_menu_from_shell = hdmi_pr_shell_restore_menu_;
				if (hdmi_pr_shell_persona_running_) {
					retired_generation = active_generation_;
					RetireCoreGeneration();
				} else {
					RetireAudioTap();
				}
			} else if (status_.state == State::idle && status_.menu_display.available) {
 busy_=true;
				RetireAudioTap();
			} else if (status_.state == State::idle) {
				status_.error = {};
				immediate = {"stop", "", "", "idle", {}};
				return_immediately = true;
			} else if (status_.state != State::running_development) {
				immediate = {"stop", status_.system, status_.core, "validate",
					Busy("runtime is not stoppable")};
				return_immediately = true;
			} else {
				busy_ = true;
				// Input is being retired even if persistence needs a later retry.
				retired_generation = active_generation_;
				RetireCoreGeneration();
			}
		}
		if (return_immediately) {
			log_.Write(immediate);
			if (immediate.error.code == ErrorCode::busy)
				EmitBusyFence("stop");
			return immediate.error;
		}
		if (retire_shell) {
			if (retired_generation != 0) {
				const Error saved = FlushAllSaves();
				if (!saved.ok()) {
					return RestoreAfterSaveFailure("stop", "", "",
						retired_generation, saved);
				}
			}
			const Error shut = ShutdownPersistentShellBeforeTier2("stop");
			if (!shut.ok()) return shut;
			if (!restore_menu_from_shell) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_ = FreshStatus(State::idle);
					busy_ = false;
				}
				condition_.notify_all();
				Log("stop", "", "", "idle");
				return {};
			}
		}
		const Error saved = retire_shell ? Error{} : FlushAllSaves();
		if (!saved.ok()) {
			return RestoreAfterSaveFailure("stop", "", "",
				retired_generation, saved);
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_ = FreshStatus(State::starting);
			status_.execution = Execution::none;
		}
		Log("stop", "", "", "starting");
		const HardwareResult result = hardware_.LoadIdle();
		if (!result.error.ok()) {
			const Error error = IdleFailure(result.error);
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_ = FreshStatus(State::reboot_required);
				status_.error = error;
				busy_ = false;
			}
			Log("stop", "", "", "failure", error);
			EmitFence(kDiagnosticKindFenceRecovery, "error", "stop", false);
			return error;
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_ = FreshStatus(State::idle);
			busy_ = false;
		}
		condition_.notify_all();
		Log("stop", "", "", "idle");
		return {};
	}

	Error RecoverIdle()
	{
		bool retry_idle = false;
		bool retire_shell = false;
		bool restore_menu_from_shell = false;
		{
			std::unique_lock<std::mutex> lock(mutex_);
			WaitForMenuFrame(lock);
			if (busy_ || pending_fault_generation_ != 0 || !started_) {
				const Error error = Busy("runtime mutation is busy");
				Log("recover_idle", status_.system, status_.core, "validate", error);
				return error;
			}
			if (status_.state == State::running_development) {
				// Stop owns save and the first idle program.
			} else if (status_.state == State::idle && hdmi_pr_shell_active_) {
				busy_ = true;
				retire_shell = true;
				restore_menu_from_shell = hdmi_pr_shell_restore_menu_;
				RetireAudioTap();
			} else if (status_.state == State::idle) {
				status_.error = {};
				Log("recover_idle", "", "", "idle");
				return {};
			} else if (status_.state != State::reboot_required) {
				const Error error = Busy("runtime is not recoverable");
				Log("recover_idle", "", "", "validate", error);
				return error;
			} else {
				for (const auto& media : status_.capabilities.media_units)
					if (media.persistence_mode == "persistent") {
						const Error error{ErrorCode::save_failed,
							"retained library disk requires recovery before idle programming", "recovery"};
						Log("recover_idle", status_.system, status_.core, "recovery", error);
						return error;
					}
				busy_ = true;
				RetireAudioTap();
				retire_shell = hdmi_pr_shell_active_;
				restore_menu_from_shell = hdmi_pr_shell_restore_menu_;
				retry_idle = true;
			}
		}
		if (retire_shell) {
			const Error shut = ShutdownPersistentShellBeforeTier2("recover_idle");
			if (!shut.ok()) return shut;
			if (!restore_menu_from_shell && !retry_idle) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_ = FreshStatus(State::idle);
					busy_ = false;
				}
				condition_.notify_all();
				Log("recover_idle", "", "", "idle");
				return {};
			}
			retry_idle = true;
		}
		if (!retry_idle) return Stop();
		Log("recover_idle", "", "", "starting");
		const HardwareResult result = hardware_.LoadIdle();
		if (!result.error.ok()) {
			const Error error = IdleFailure(result.error);
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_ = FreshStatus(State::reboot_required);
				status_.error = error;
				busy_ = false;
			}
			Log("recover_idle", "", "", "failure", error);
			EmitFence(kDiagnosticKindFenceRecovery, "error", "recover_idle", false);
			return error;
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_ = FreshStatus(State::idle);
			busy_ = false;
		}
		condition_.notify_all();
		Log("recover_idle", "", "", "idle");
		return {};
	}

	private:
	// All callers hold mutex_. Stop any active audio tap and unmap its HPS
	// window before hardware revokes or reprograms the window.
	void RetireAudioTap()
	{
		if (audio_tap_active_ || audio_tap_.Running()) {
			audio_tap_.Stop();
			audio_tap_active_ = false;
		}
	}

	void MirrorKeyboardHidToAppCore(const KeyboardHidRows& rows)
	{
		using namespace native::generated;
		std::array<std::uint8_t, 8> report{};
		report[0] = static_cast<std::uint8_t>(
			rows[FesComputerKeyboardModifierRow] & FesComputerKeyboardModifierMask);
		std::size_t out_idx = 2;
		for (unsigned row = 0; row < FesComputerKeyboardUsageRows && out_idx < report.size(); ++row) {
			const std::uint16_t bits = rows[row];
			if (!bits) continue;
			for (unsigned bit = 0; bit < 16 && out_idx < report.size(); ++bit) {
				if ((bits >> bit) & 1u)
					report[out_idx++] = static_cast<std::uint8_t>(row * 16u + bit);
			}
		}
		appcore_slots_.PushUsbKeyboard(report);
	}

	Error FlushAllSaves()
	{
		const Error app = appcore_slots_.FlushMediaUnits();
		if (!app.ok()) return app;
		return hardware_.FlushSave();
	}

	Error FlushAllFaultSaves()
	{
		const Error app = appcore_slots_.FlushMediaUnits();
		if (!app.ok()) return app;
		return hardware_.FlushFaultSave();
	}

	// All callers hold mutex_. Reap before another owner can reuse the FPGA or its DDR.
	void RetireCoreGeneration()
	{
		capture_.Retire();
		RetireAudioTap();
		if (cpu_hdmi_active_ || cpu_hdmi_.Running()) {
			(void)cpu_hdmi_.Stop();
			cpu_hdmi_active_ = false;
			cpu_hdmi_active_request_ = CpuHdmiRequest{};
		}
		cpu_hdmi_overlay_visible_ = false;
		preparation_.reset();
		appcore_slots_.Stop();
		appcore_custom_active_ = false;
		active_generation_ = 0;
		keyboard_snapshots_.clear();
		keyboard_generation_ = 0;
	}
 // Give one lifecycle operation a bounded chance to claim the runtime after
 // the current display transfer. New frames cannot enter while it waits.
 // Launch, core-data, ZX81 SAVE capture/ack, Stop, development load,
 // idle recovery and menu configure share kMenuFrameMutationWait.
 // The caller proceeds only after
 // the frame fence drops, then applies its existing busy checks.
 void WaitForMenuFrame(std::unique_lock<std::mutex>& lock) {
  if(!MenuFrameOutstanding())return;
  ++menu_mutation_waiters_;
  // An abandoned client preparation or stalled frame present is bounded at
  // kMenuFrameMutationWait (2s). An active idle-display reactivation
  // (menu_reactivating_) may reprogram fes.menu for several seconds on DE25
  // and gets kMenuReactivationWait.
  const auto now=std::chrono::steady_clock::now();
  const auto frame_until=now+kMenuFrameMutationWait;
  const auto reactivate_until=now+kMenuReactivationWait;
  while(true) {
   const auto current=std::chrono::steady_clock::now();
   const bool waiting_reactivate=menu_reactivating_&&current<reactivate_until;
   const bool waiting_frame=(menu_frame_busy_||!preparation_.expired())&&current<frame_until;
   if(!waiting_reactivate&&!waiting_frame)break;
   condition_.wait_for(lock,std::chrono::milliseconds(10));
  }
  --menu_mutation_waiters_;
 }
 // A capture or a health read holds the display for a moment without changing
 // it, so a client's frame takes its turn after it instead of being refused.
 void WaitForMenuRead(std::unique_lock<std::mutex>& lock) {
  if(!menu_read_busy_)return;
  ++menu_client_waiters_;
  const auto until=std::chrono::steady_clock::now()+kMenuFrameMutationWait;
  while(menu_read_busy_&&std::chrono::steady_clock::now()<until)
   condition_.wait_for(lock,std::chrono::milliseconds(10));
  if(!--menu_client_waiters_)condition_.notify_all();
 }
 // A capture reads the shown slot and a client draws the other, so it waits
 // only for a transfer. Clients and lifecycle operations go first: captures
 // asked for one after another must not keep them out.
 void WaitForMenuCapture(std::unique_lock<std::mutex>& lock) {
  const auto until=std::chrono::steady_clock::now()+kMenuFrameMutationWait;
  while((menu_frame_busy_||menu_client_waiters_||menu_mutation_waiters_)&&std::chrono::steady_clock::now()<until)
   condition_.wait_for(lock,std::chrono::milliseconds(10));
 }
 // The client draws into the granted window between begin and commit.
 bool MenuFrameOutstanding() const {return menu_frame_busy_||!preparation_.expired();}
 Error AdmitMenuGeneration(std::uint64_t generation) const {
  if(busy_||menu_mutation_waiters_||!started_||pending_fault_generation_||!status_.menu_display.available)
   return Busy("menu display is unavailable");
  if((cpu_hdmi_active_||appcore_slots_.HasCustomPresenter())&&!cpu_hdmi_overlay_visible_)
   return Busy("CPU HDMI overlay is hidden");
  if(status_.menu_display.session) {
   if(status_.state!=State::running_development||!active_generation_||
    status_.menu_display.core_generation!=active_generation_||status_.generation!=active_generation_||
    status_.menu_display.package_id!=status_.active_package.package_id)
    return Invalid("session display binding changed");
  } else if(status_.state!=State::idle)return Busy("idle menu display is unavailable");
  if(!generation||generation!=status_.menu_display.generation)return Invalid("menu generation changed");
  return {};
 }
	// Caller holds mutex_. Media units bind the exact active fes.computer
	// generation and one of its declared, observed units.
	Error AdmitMediaUnit(std::unique_lock<std::mutex>& lock, const std::string& package_id,
		std::uint64_t generation, std::uint8_t unit)
	{
		WaitForMenuFrame(lock);
		if (busy_ || !started_ || pending_fault_generation_ != 0 ||
			status_.state != State::running_development)
			return Busy("FES computer is not available");
		if (generation != active_generation_ || generation != status_.generation ||
			package_id != status_.active_package.package_id)
			return Invalid("media package or generation changed");
		if (status_.active_package.descriptor.abi.id != native::generated::FesComputerABIID &&
			status_.active_package.descriptor.abi.id != "fes.core")
			return {ErrorCode::unsupported_interface, "media units require fes.computer or fes.core",
				"compatibility"};
		for (const MediaUnitCapability& observed : status_.capabilities.media_units)
			if (observed.unit == unit) return {};
		return {ErrorCode::unsupported_interface,
			"media unit is not declared by the active computer", "compatibility"};
	}

	// Caller holds mutex_. A fes.computer package is persistent through its
	// record layout (the pc386 machine) or through a bound persistent unit.
	void RecomputeComputerPersistence()
	{
		if (status_.active_package.descriptor.abi.id != native::generated::FesComputerABIID &&
			status_.active_package.descriptor.abi.id != "fes.core") return;
		// DS backup ownership is fixed at launch, independent of media units.
		if (native::DeclaresDe25NdsLoader(status_.active_package.descriptor)) return;
		const bool persistent_record = status_.core_data.mode == "persistent" &&
			!status_.core_data.layout.id.empty();
		status_.core_data.mode = persistent_record ? "persistent" : "volatile";
		for (const auto& media : status_.capabilities.media_units)
			if (media.persistence_mode == "persistent") status_.core_data.mode = "persistent";
	}

	void FinishMediaUnit(bool recompute_persistence)
	{
		{
			std::lock_guard<std::mutex> lock(mutex_);
			// Publish the driver's unit state from its last live exchange.
			status_.capabilities.media_units = hardware_.capabilities().media_units;
			if (appcore_custom_active_)
				appcore_slots_.ReportDurableMedia(&status_.capabilities.media_units);
			if (recompute_persistence) RecomputeComputerPersistence();
			busy_ = false;
		}
		condition_.notify_all();
	}

	Error RestoreAfterSaveFailure(const std::string& operation,
		const std::string& system, const std::string& core,
		std::uint64_t generation, const Error& cause)
	{
		const Error save_error = cause.ok() ? Error{} : SaveFailure(cause);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			// Publish ownership before input becomes eligible so an immediate
			// worker fault is attributed to the restored generation.
			active_generation_ = generation;
			pending_fault_generation_ = 0;
		}
		const Error restored = hardware_.RestoreInput(generation);
		if (restored.ok()) {
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_.error = save_error;
				status_.capabilities.media_units = hardware_.capabilities().media_units;
				if (appcore_custom_active_)
					appcore_slots_.ReportDurableMedia(&status_.capabilities.media_units);
				RecomputeComputerPersistence();
				busy_ = false;
			}
			condition_.notify_all();
			Log(operation, system, core, cause.ok() ? "running" : "save", save_error);
			return save_error;
		}

		const Error recovery = IdleFailure(restored);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			RetireCoreGeneration();
			pending_fault_generation_ = 0;
			hdmi_pr_shell_persona_running_ = false;
			if (status_.core_data.mode == "persistent")
				status_.state = State::reboot_required;
			else
				status_ = FreshStatus(State::reboot_required);
			status_.error = recovery;
			busy_ = false;
		}
		condition_.notify_all();
		Log(operation, system, core, "recovery", recovery);
		EmitFence(kDiagnosticKindFenceRecovery, "error", operation.c_str(), false);
		return recovery;
	}

	Status FreshStatus(State state)
	{
  if(state!=State::idle)preparation_.reset();
		Status result;
		result.state = state;
		result.capabilities = hardware_.capabilities();
		result.capabilities.media_stream = {};
		result.capabilities.media_units.clear();
  if(state==State::idle) {
   result.menu_display=hardware_.menu_display();
   if(result.menu_display.available) {
    if(next_menu_generation_==std::numeric_limits<std::uint64_t>::max()) {
     result.menu_display.available=false;result.menu_display.error=Invalid("menu generation exhausted");
     result.error=result.menu_display.error;
    } else result.menu_display.generation=++next_menu_generation_;
   }
  }
  return result;
	}

	Error FinishLaunchFailure(const std::string& operation,
		const std::string& system, const std::string& core,
		const HardwareResult& result,const Status* previous_status=nullptr,
		const Status* retained_owner=nullptr,
  FailureScope scope=FailureScope::lifecycle)
	{
		const Error primary = result.error;
		Status retained;
  Error retained_lifecycle_error;
		if (result.bound_media_may_have_run) {
			std::lock_guard<std::mutex> lock(mutex_);
			retained = retained_owner ? *retained_owner : status_;
		}

		{
			std::lock_guard<std::mutex> lock(mutex_);
			RetireCoreGeneration();
			pending_fault_generation_ = 0;
   if(scope==FailureScope::menu_frame)retained_lifecycle_error=status_.error;
		}
		Log(operation, system, core, "failure", primary);
		if (!result.mutation_attempted) {
			std::lock_guard<std::mutex> lock(mutex_);
   if(previous_status&&previous_status->menu_display.available)status_=*previous_status;
   else status_=FreshStatus(State::idle);
			status_.error = primary;
			busy_ = false;
			condition_.notify_all();
			return primary;
		}
		Log(operation, system, core, "cleanup");
		if (result.bound_media_may_have_run) {
			// The release command is never replayed. Recover the mailbox through
			// the existing fault-save path, freeze and save before retiring its FPGA.
			const Error saved = FlushAllFaultSaves();
			if (!saved.ok()) {
				const Error recovery = IdleFailure(saved);
				{
					std::lock_guard<std::mutex> lock(mutex_);
					status_ = std::move(retained);
					status_.state = State::reboot_required;
					status_.capabilities.media_units = hardware_.capabilities().media_units;
					status_.error = recovery;
					busy_ = false;
				}
				condition_.notify_all();
				Log(operation, system, core, "recovery", recovery);
				EmitFence(kDiagnosticKindFenceRecovery, "error", operation.c_str(), false);
				return recovery;
			}
		}
		const HardwareResult cleanup = hardware_.LoadIdle();
		if (cleanup.error.ok()) {
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_ = FreshStatus(State::idle);
    if(scope==FailureScope::menu_frame&&status_.menu_display.available&&
       status_.menu_display.error.ok()&&status_.error.ok()) {
     // Cleanup authenticated a replacement MENU grant. Preserve the failed
     // request/log, and keep its error local until a confirmed new frame.
     status_.error=retained_lifecycle_error;
     status_.menu_display.error=primary;
    } else status_.error = primary;
				busy_ = false;
			}
			condition_.notify_all();
			EmitFence(kDiagnosticKindFenceRecovery, "ok", operation.c_str(), true);
			return primary;
		}
		const Error idle_error = IdleFailure(cleanup.error);
		{
			std::lock_guard<std::mutex> lock(mutex_);
			status_ = FreshStatus(State::reboot_required);
			status_.error = idle_error;
			busy_ = false;
		}
		condition_.notify_all();
		Log(operation, system, core, "cleanup", idle_error);
		EmitFence(kDiagnosticKindFenceRecovery, "error", operation.c_str(), false);
		return idle_error;
	}

	// fes.keyboard.events' later steps (mister-packages docs/computer-io.md,
	// "Key events"): while the last keyboard snapshot left the core with
	// events refused or not yet delivered, one hardware step a millisecond,
	// and one every ten once that has gone on for 32 steps. A step takes the
	// hardware as any request does, and waits its turn when another has it.
	void ServiceKeyboard()
	{
		std::unique_lock<std::mutex> lock(mutex_);
		for (;;) {
			condition_.wait(lock, [this]() { return stopping_ || keyboard_generation_ != 0; });
			if (stopping_) return;
			const auto interval = std::chrono::milliseconds(keyboard_steps_ < 32 ? 1 : 10);
			if (condition_.wait_for(lock, interval, [this]() { return stopping_; })) return;
			const std::uint64_t generation = keyboard_generation_;
			if (generation == 0) continue;
			if (generation != active_generation_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development) {
				keyboard_snapshots_.clear();
				keyboard_generation_ = 0;
				continue;
			}
			if (busy_) continue;
			busy_ = true;
			keyboard_service_busy_ = true;
			lock.unlock();
			Error error = hardware_.ServiceKeyboard();
			bool pending = error.ok() && hardware_.KeyboardPending();
			if (!error.ok()) ReportHardwareFault({generation, error});
			lock.lock();
			unsigned applied_snapshots = 0;
			while (error.ok() && !pending && generation == active_generation_ &&
				pending_fault_generation_ == 0 && !keyboard_snapshots_.empty() &&
				applied_snapshots < 16) {
				const KeyboardHidRows rows = keyboard_snapshots_.front();
				keyboard_snapshots_.pop_front();
				++applied_snapshots;
				keyboard_steps_ = 0;
				lock.unlock();
				error = hardware_.SetKeyboardHid(rows);
				if (error.ok())
					MirrorKeyboardHidToAppCore(rows);
				pending = error.ok() && hardware_.KeyboardPending();
				if (!error.ok() && error.code != ErrorCode::invalid_request &&
					error.code != ErrorCode::unsupported_interface)
					ReportHardwareFault({generation, error});
				lock.lock();
			}
			if (!error.ok() || generation != active_generation_ ||
				pending_fault_generation_ != 0) {
				keyboard_snapshots_.clear();
				keyboard_generation_ = 0;
			} else if (!pending && keyboard_snapshots_.empty()) {
				keyboard_generation_ = 0;
			} else if (keyboard_steps_ < 32) {
				++keyboard_steps_;
			}
			keyboard_service_busy_ = false;
			busy_ = false;
			condition_.notify_all();
		}
	}

	// The running core's console, every 20 ms. A step reads a few shell
	// registers; it holds the runtime's lock throughout, so it never runs
	// beside a lifecycle step and a request waits for it rather than finding
	// the hardware busy. Its lines go to the diagnostic stream after.
	void ServiceConsole()
	{
		std::unique_lock<std::mutex> lock(mutex_);
		for (;;) {
			if (condition_.wait_for(lock, std::chrono::milliseconds(20), [this]() { return stopping_; }))
				return;
			if (busy_ || !started_ || pending_fault_generation_ != 0 ||
				status_.state != State::running_development)
				continue;
			const std::uint64_t generation = active_generation_;
			std::vector<ConsoleLine> lines;
			const Error error = hardware_.ServiceConsole(&lines);
			lock.unlock();
			for (const ConsoleLine& line : lines)
				EmitDiagnostic(kDiagnosticLayerFpga, "core.uart", line.overflow ? "warn" : "info",
					{DiagnosticString("line", line.text), DiagnosticBool("overflow", line.overflow)});
			if (!error.ok()) ReportHardwareFault({generation, error});
			lock.lock();
		}
	}

	void DrainFaults()
	{
		for (;;) {
			HardwareFault fault;
			std::string system;
			std::string core;
			Status retained;
			bool durable_state = false;
			bool shell_persona_fault = false;
			{
				std::unique_lock<std::mutex> lock(mutex_);
				condition_.wait(lock, [this]() {
					return stopping_ || (!busy_ && !faults_.empty());
				});
				if (stopping_) return;
				fault = std::move(faults_.front());
				faults_.pop_front();
				if (fault.generation == 0 ||
					fault.generation != active_generation_ ||
					fault.generation != pending_fault_generation_ ||
					status_.state != State::running_development)
					continue;
				busy_ = true;
				RetireCoreGeneration();
				pending_fault_generation_ = 0;
				shell_persona_fault = hdmi_pr_shell_active_ && hdmi_pr_shell_persona_running_;
				system = status_.system;
				core = status_.core;
				// A persistent fes.computer record (the pc386 machine) is
				// captured too; Pong progress keeps its Stop-only boundary.
				durable_state = hardware_.HasPersistentCartridge() ||
					(status_.core_data.mode == "persistent" &&
					 status_.active_package.descriptor.abi.id == native::generated::FesComputerABIID);
				for (const auto& media : status_.capabilities.media_units)
					if (media.persistence_mode == "persistent") durable_state = true;
				if (durable_state) retained = status_;
				const bool dreamcast = status_.active_package.descriptor.core.id == "fes.dreamcast";
				status_ = FreshStatus(State::starting);
				status_.execution = Execution::none;
				// Expose the cause while the full FPGA returns to MENU.
				if (dreamcast) status_.error = fault.error;
			}

			Log("input_fault", system, core, "failure", fault.error);
			Log("input_fault", system, core, "cleanup");
			if (durable_state) {
				const Error saved = FlushAllFaultSaves();
				if (!saved.ok()) {
					const Error recovery = IdleFailure(saved);
					{
						std::lock_guard<std::mutex> lock(mutex_);
						status_ = std::move(retained);
						status_.state = State::reboot_required;
						status_.error = recovery;
						busy_ = false;
					}
					condition_.notify_all();
					Log("input_fault", system, core, "recovery", recovery);
					EmitFence(kDiagnosticKindFenceRecovery, "error", "input_fault", false);
					continue;
				}
			}
			HdmiPrShellStatus shell_ignored;
			const HardwareResult cleanup = shell_persona_fault ?
				hardware_.StopHdmiPrShellToIdle(20000, &shell_ignored) :
				hardware_.LoadIdle();
			if (cleanup.error.ok()) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					if (shell_persona_fault) hdmi_pr_shell_persona_running_ = false;
					status_ = FreshStatus(State::idle);
					status_.error = fault.error;
					busy_ = false;
				}
				condition_.notify_all();
				Log("input_fault", system, core, "idle", fault.error);
				EmitFence(kDiagnosticKindFenceRecovery, "ok", "input_fault", true);
				continue;
			}

			Error idle_error = IdleFailure(cleanup.error);
			if (fault.error.observed == "dreamcast_memory_fault") {
				idle_error.expected = fault.error.expected;
				idle_error.observed = fault.error.observed;
			}
			{
				std::lock_guard<std::mutex> lock(mutex_);
				if (shell_persona_fault) hdmi_pr_shell_persona_running_ = false;
				status_ = FreshStatus(State::reboot_required);
				status_.error = idle_error;
				busy_ = false;
			}
			condition_.notify_all();
			Log("input_fault", system, core, "cleanup", idle_error);
			EmitFence(kDiagnosticKindFenceRecovery, "error", "input_fault", false);
		}
	}

	Error ShutdownPersistentShellBeforeTier2(const char* operation)
	{
		HdmiPrShellStatus ignored;
		const HardwareResult shut = hardware_.ShutdownHdmiPrShell(20000, &ignored);
		if (!shut.error.ok()) {
			const Error recovery = IdleFailure(shut.error);
			{
				std::lock_guard<std::mutex> lock(mutex_);
				status_ = FreshStatus(State::reboot_required);
				status_.error = recovery;
				busy_ = false;
			}
			condition_.notify_all();
			Log(operation, "", "", "shutdown_shell", recovery);
			EmitFence(kDiagnosticKindFenceRecovery, "error", operation, false);
			return recovery;
		}
		std::lock_guard<std::mutex> lock(mutex_);
		hdmi_pr_shell_active_ = false;
		hdmi_pr_shell_persona_running_ = false;
		hdmi_pr_shell_restore_menu_ = false;
		return {};
	}

	mutable std::mutex mutex_;
	std::condition_variable condition_;
	Hardware& hardware_;
	LogSink& log_;
	Status status_;
	std::string instance_;
	std::deque<HardwareFault> faults_;
	bool busy_;
	bool hdmi_pr_shell_active_ = false;
	bool hdmi_pr_shell_persona_running_ = false;
	bool hdmi_pr_shell_restore_menu_ = false;
	bool keyboard_service_busy_ = false;
	bool menu_frame_busy_=false;
	bool menu_reactivating_=false;
	bool menu_read_busy_=false;
	unsigned menu_client_waiters_=0;
	unsigned menu_mutation_waiters_=0;
	bool started_;
	bool stopping_;
	std::uint64_t next_generation_;
 std::uint64_t next_menu_generation_=0;
 std::weak_ptr<void> preparation_;
 // Preparations begun on prepared_generation_, which tell a client whether
 // another peer drew on the grant since its own last frame.
 std::uint64_t prepared_generation_=0,preparations_=0;
	std::uint64_t active_generation_;
	std::uint64_t pending_fault_generation_;
	// The generation whose keyboard still needs steps, and how many it has had.
	std::uint64_t keyboard_generation_ = 0;
	unsigned keyboard_steps_ = 0;
	std::deque<KeyboardHidRows> keyboard_snapshots_;
	const std::string test_capture_reader_;
	NativeCaptureWorker capture_;
	AudioTap audio_tap_;
	bool audio_tap_active_ = false;
	CpuHdmiWorker cpu_hdmi_;
	LinuxAppCoreSlotSession appcore_slots_;
	bool appcore_custom_active_ = false;
	bool cpu_hdmi_active_ = false;
	bool cpu_hdmi_overlay_visible_ = false;
	std::unique_ptr<CapturedFrame> loading_picture_;
	CpuHdmiRequest cpu_hdmi_active_request_;
#ifdef MISTER_RUNTIME_TESTING
	std::function<std::unique_ptr<CpuHdmiBackend>()> cpu_hdmi_factory_;
#endif
	std::thread fault_thread_;
	std::thread keyboard_thread_;
	std::thread console_thread_;
};

Runtime::Runtime(Hardware& hardware, LogSink& log)
	: impl_(new Impl(hardware, log)) {}
#ifdef MISTER_RUNTIME_TESTING
Runtime::Runtime(Hardware& hardware, LogSink& log, const std::string& test_instance, const std::string& test_capture_reader)
	: impl_(new Impl(hardware, log, &test_instance, test_capture_reader)) {}
void Runtime::SetCpuHdmiBackendFactory(std::function<std::unique_ptr<CpuHdmiBackend>()> factory)
{
	impl_->SetCpuHdmiBackendFactory(std::move(factory));
}
void Runtime::ReadAppCoreInputForTest(bool* armed, std::uint32_t* chord_flags,
	std::uint32_t* pad0_buttons, std::array<std::uint8_t, 8>* kbd_hid) const
{
	impl_->ReadAppCoreInputForTest(armed, chord_flags, pad0_buttons, kbd_hid);
}
#endif

Runtime::~Runtime() = default;

Error Runtime::CaptureFrame(FrameCaptureSource source, CapturedFrame* result)
{
    return impl_->CaptureFrame(source, result);
}
Error Runtime::CaptureAudio(std::uint32_t after_seq, CapturedAudioChunk* result)
{
    return impl_->CaptureAudio(after_seq, result);
}
Error Runtime::CaptureDreamcastFrame(const std::string& instance, const std::string& package_id,
    std::uint64_t generation, std::string* ppm)
{
    return impl_->CaptureDreamcastFrame(instance, package_id, generation, ppm);
}
Error Runtime::NativeCapture(const NativeCaptureRequest& request, NativeCaptureStatus* result)
{
	return impl_->NativeCapture(request, result);
}

Error Runtime::CpuHdmi(const CpuHdmiRequest& request, CpuHdmiStatus* result)
{
	return impl_->CpuHdmi(request, result);
}

Error Runtime::HdmiPrShell(const HdmiPrShellRequest& request, HdmiPrShellStatus* result)
{
	return impl_->HdmiPrShell(request, result);
}

Error Runtime::Start(const std::string& directory, const std::string& id) { return impl_->Start(directory, id); }
Error Runtime::ConfigureMenuPackage(const std::string& directory,const std::string& id) {return impl_->ConfigureMenuPackage(directory,id);}
Error Runtime::CheckIdleDisplayHealth() {return impl_->CheckIdleDisplayHealth();}
Error Runtime::ShareMenuWindow(std::uint64_t generation,int* fd,bool* blitter,std::uint16_t* blitter_minor,
 bool permit_frame_mapping,bool* frame_mapping) {return impl_->ShareMenuWindow(generation,fd,blitter,blitter_minor,permit_frame_mapping,frame_mapping);}
Error Runtime::BeginMenuFrame(std::uint64_t generation,std::unique_ptr<MenuFrame>* output) {return impl_->BeginMenuFrame(generation,output);}
Error Runtime::SetSessionDisplay(const std::string& package_id,std::uint64_t generation,bool visible,bool launcher_focus) {return impl_->SetSessionDisplay(package_id,generation,visible,launcher_focus);}
Error Runtime::PresentMenuFrame(std::uint64_t generation,MenuFrame& frame,MenuDisplayInfo* output) {return impl_->PresentMenuFrame(generation,frame,output);}
Error Runtime::PlayMenuAudio(const std::vector<std::int16_t>& pcm48k_stereo) {return impl_->PlayMenuAudio(pcm48k_stereo);}
Error Runtime::SetDisplayRefresh(std::uint32_t hz) {return impl_->SetDisplayRefresh(hz);}
Error Runtime::ReadDisplayEdid(DisplayEdid* result) {return impl_->ReadDisplayEdid(result);}

Status Runtime::status() const { return impl_->status(); }
Error Runtime::LoadDreamcastCore(const std::string& directory, const std::string& id,
	const DreamcastLaunchFiles& files)
{
	if (!files.image_path.empty()) {
		if (!ValidAbsolutePath(files.image_path) || !files.bios_path.empty() || !files.gdi_path.empty() || !files.flash_path.empty())
			return Invalid("staged Dreamcast media must be a single absolute path");
	} else if (!ValidAbsolutePath(files.bios_path) || (!files.no_disc() && !ValidAbsolutePath(files.gdi_path)) ||
		(!files.flash_path.empty() && !ValidAbsolutePath(files.flash_path)))
		return Invalid("Dreamcast media must use absolute paths");
	return impl_->LoadCore(directory, id, "", nullptr, "", "", nullptr, nullptr, nullptr,
		"", nullptr, "", nullptr, &files);
}
Error Runtime::LoadNdsCore(const std::string& directory, const std::string& id,
	const NdsLaunchFiles& files)
{
	if (!NdsLaunchFiles::ValidSaveBytes(files.save_bytes) || !ValidAbsolutePath(files.image_path) ||
		(!files.firmware_path.empty() && !ValidAbsolutePath(files.firmware_path)) ||
		(files.bios7_path.empty() != files.bios9_path.empty()) ||
		(!files.bios7_path.empty() && (!ValidAbsolutePath(files.bios7_path) || !ValidAbsolutePath(files.bios9_path))) ||
		(files.data_root.empty() != files.game_id.empty()) ||
		(!files.data_root.empty() && (!ValidAbsolutePath(files.data_root) || !native::ValidLibraryGameID(files.game_id))))
		return Invalid("invalid DS media or backup identity");
	return impl_->LoadCore(directory, id, "", nullptr, "", "", nullptr, nullptr, nullptr,
		"", nullptr, "", nullptr, nullptr, nullptr, nullptr, nullptr, &files);
}
Error Runtime::LoadModel3Core(const std::string& directory, const std::string& id,
	const Model3LaunchFiles& files)
{
	if (!ValidAbsolutePath(files.image_path) ||
		(!files.data_root.empty() && !ValidAbsolutePath(files.data_root)))
		return Invalid("Model 3 media must use absolute paths");
	return impl_->LoadCore(directory, id, "", nullptr, "", "", nullptr, nullptr, nullptr,
		"", nullptr, "", nullptr, nullptr, nullptr, nullptr, &files);
}
Error Runtime::LoadCore(const std::string& directory,
	const std::string& expected_package_id, const InitialComputerMedia* initial_media)
{
	return impl_->LoadCore(directory, expected_package_id, "", nullptr, "", "", nullptr, nullptr, initial_media);
}

Error Runtime::LoadComposedCore(const std::string& directory, const std::string& id,
	const CoreCompositionRequest& request)
{
	return impl_->LoadCore(directory, id, "", &request);
}
namespace {
// Launch disks bind the request's game.
Error CheckLaunchDisks(const std::string& game_id, const AtaDiskImage* disk,
	const std::vector<InitialComputerMedia>* floppies, const Pc386CdImage* cd_image)
{
	if (disk && (game_id.empty() || !ValidAbsolutePath(disk->path) || !ValidAbsolutePath(disk->data_root)))
		return Invalid("invalid ATA disk");
	if (floppies)
		for (const auto& floppy : *floppies)
			if (!ValidAbsolutePath(floppy.path) || !ValidAbsolutePath(floppy.data_root) ||
				!native::PcFloppySizeAdmitted(floppy.size) || game_id.empty() || floppy.binding.game_id != game_id)
				return Invalid("invalid launch floppy");
	if (cd_image && (!ValidAbsolutePath(cd_image->path) ||
		cd_image->size < native::generated::FesComputerAtapiCdMinBytes ||
		cd_image->size > native::generated::FesComputerAtapiCdMaxBytes ||
		(!cd_image->data_root.empty() && (!ValidAbsolutePath(cd_image->data_root) || game_id.empty()))))
		return Invalid("invalid launch CD image");
	return {};
}
} // namespace

Error Runtime::LoadLibraryCore(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& game_id, const AtaDiskImage* disk,
	const InitialComputerMedia* initial_media,
	const std::vector<InitialComputerMedia>* floppies,
	const Pc386CdImage* cd_image,
	const Pc386MidiConfig* midi,
	const Pc386SerialConfig* serial,
	const Pc386NetConfig* net)
{
	if (!ValidAbsolutePath(root)) return Invalid("invalid core-data root");
	if (initial_media && (disk || floppies || cd_image || midi || serial || net || game_id.empty() || initial_media->binding.game_id != game_id))
		return Invalid("initial_media game_id must match request game_id");
	const Error disks = CheckLaunchDisks(game_id, disk, floppies, cd_image);
	if (!disks.ok()) return disks;
	if (midi && !midi->soundfont_path.empty() && !ValidAbsolutePath(midi->soundfont_path))
		return Invalid("invalid SoundFont path");
	if (serial) {
		std::string serial_error;
		if (serial->mode != "off" && serial->mode != "modem" &&
			serial->mode != "tcp_client" && serial->mode != "tcp_listen")
			return Invalid("serial mode must be one of: off, modem, tcp_client, tcp_listen");
		if (serial->mode == "off" && (!serial->remote.empty() || serial->listen_port != 0 || serial->turbo_baud))
			return Invalid("serial mode 'off' cannot set remote, listen_port, or turbo_baud");
		if (serial->mode == "modem" && !serial->remote.empty())
			return Invalid("serial mode 'modem' cannot set remote");
		if (serial->mode == "tcp_client" && (serial->remote.empty() || serial->listen_port != 0))
			return Invalid("serial mode 'tcp_client' requires remote and forbids listen_port");
		if (serial->mode == "tcp_listen" && (!serial->remote.empty() || serial->listen_port == 0))
			return Invalid("serial mode 'tcp_listen' requires listen_port and forbids remote");
	}
	if (net) {
		if (net->mode != "off" && net->mode != "nat" &&
			net->mode != "ipx_client" && net->mode != "ipx_server" && net->mode != "udp_l2")
			return Invalid("net mode must be one of: off, nat, ipx_client, ipx_server, udp_l2");
		if (net->mode == "off" && (!net->remote.empty() || net->listen_port != 0 || !net->mac.empty()))
			return Invalid("net mode 'off' cannot set remote, listen_port, or mac");
		if (net->mode == "nat" && (!net->remote.empty() || net->listen_port != 0))
			return Invalid("net mode 'nat' cannot set remote or listen_port");
		if (net->mode == "ipx_client" && (net->remote.empty() || net->listen_port != 0))
			return Invalid("net mode 'ipx_client' requires remote and forbids listen_port");
		if (net->mode == "ipx_server" && (!net->remote.empty() || net->listen_port == 0))
			return Invalid("net mode 'ipx_server' requires listen_port and forbids remote");
		if (net->mode == "udp_l2" && (net->remote.empty() || net->listen_port == 0))
			return Invalid("net mode 'udp_l2' requires remote and listen_port");
	}
	return impl_->LoadCore(directory, id, root, nullptr, "", "", nullptr, nullptr, initial_media, game_id, disk, "", floppies, nullptr, cd_image, midi, nullptr, nullptr, serial, net);
}
Error Runtime::LoadROMCore(const std::string& directory, const std::string& id,
	const std::string& path, const CoreROMLink& link, const InitialComputerMedia* initial_media)
{ return impl_->LoadCore(directory, id, "", nullptr, path, "", &link, nullptr, initial_media); }
Error Runtime::LoadROMLibraryCore(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& path, const CoreROMLink& link, const InitialComputerMedia* initial_media,
	const std::string& game_id)
{
	if (!ValidAbsolutePath(root)) return Invalid("invalid core-data root");
	if (initial_media && !game_id.empty() && initial_media->binding.game_id != game_id)
		return Invalid("initial_media game_id must match request game_id");
	return impl_->LoadCore(directory, id, root, nullptr, path, "", &link, nullptr, initial_media, game_id);
}
Error Runtime::LoadROMComposedCore(const std::string& directory, const std::string& id,
	const CoreCompositionRequest& request, const std::string& path, const CoreROMLink& link,
	const InitialComputerMedia* initial_media, const std::string& root, const std::string& game_id)
{
	if (!root.empty() || !game_id.empty()) {
		if (!ValidAbsolutePath(root) || !native::ValidLibraryGameID(game_id) ||
			request.expansions.empty() || request.composition.expansions.empty() ||
			!request.expansion_path.empty() || !request.parts.empty() || request.has_static_selection)
			return Invalid("slotted game requires a core-data root, game ID and indexed cards");
		if (initial_media && initial_media->binding.game_id != game_id)
			return Invalid("initial_media game_id must match request game_id");
	}
	return impl_->LoadCore(directory, id, root, &request, path, "", &link, nullptr, initial_media, game_id);
}

Error Runtime::LoadFirmwareCore(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& path, const CoreROMLink& link,
	const InitialComputerMedia* initial_media, const std::string& game_id, const AtaDiskImage* disk,
	const std::vector<InitialComputerMedia>* floppies, const Pc386CdImage* cd_image)
{
	if (!ValidAbsolutePath(path) || (!root.empty() && !ValidAbsolutePath(root)))
		return Invalid("firmware upload requires a firmware source path");
	if (root.empty() && !game_id.empty())
		return Invalid("firmware game_id requires a core-data root");
	if (initial_media && !game_id.empty() && initial_media->binding.game_id != game_id)
		return Invalid("initial_media game_id must match request game_id");
	if (initial_media && (disk || floppies || cd_image))
		return Invalid("firmware load cannot combine initial_media with other disks");
	const Error disks = CheckLaunchDisks(game_id, disk, floppies, cd_image);
	if (!disks.ok()) return disks;
	return impl_->LoadCore(directory, id, root, nullptr, "", "", &link, nullptr, initial_media, game_id, disk, path, floppies,
		nullptr, cd_image);
}
Error Runtime::LoadROMsCore(const std::string& directory, const std::string& id,
	const std::string& path, const CoreROMLinks& links)
{ return impl_->LoadCore(directory, id, "", nullptr, path, "", nullptr, &links); }
Error Runtime::LoadROMsLibraryCore(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& path, const CoreROMLinks& links)
{
	if (!ValidAbsolutePath(root)) return Invalid("invalid core-data root");
	return impl_->LoadCore(directory, id, root, nullptr, path, "", nullptr, &links);
}
Error Runtime::LoadROMsComposedCore(const std::string& directory, const std::string& id,
	const CoreCompositionRequest& request, const std::string& path, const CoreROMLinks& links)
{ return impl_->LoadCore(directory, id, "", &request, path, "", nullptr, &links); }

Error Runtime::LoadInitializedCore(const std::string& directory, const std::string& id,
	const std::string& programmed_path, const std::string& programmed_sha256)
{
	return impl_->LoadCore(directory, id, "", nullptr, programmed_path, programmed_sha256);
}
Error Runtime::LoadInitializedLibraryCore(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& programmed_path, const std::string& programmed_sha256)
{
	if (!ValidAbsolutePath(root))
		return Invalid("invalid core-data root");
	return impl_->LoadCore(directory, id, root, nullptr, programmed_path, programmed_sha256);
}
Error Runtime::LoadInitializedComposedCore(const std::string& directory, const std::string& id,
	const CoreCompositionRequest& request, const std::string& programmed_path,
	const std::string& programmed_sha256)
{
	return impl_->LoadCore(directory, id, "", &request, programmed_path, programmed_sha256);
}
Error Runtime::InspectCoreData(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& game_id, CoreData* output)
{
	return impl_->AccessCoreData(directory, id, root, game_id, "", nullptr, output);
}
Error Runtime::UpdateCoreSettings(const std::string& directory, const std::string& id,
	const std::string& root, const std::string& game_id, const std::string& revision,
	const CoreSettingsUpdate& update, CoreData* output)
{
	return impl_->AccessCoreData(directory, id, root, game_id, revision, &update, output);
}
Error Runtime::InspectMediaData(const MediaDataQuery& query, MediaDataInspection* output)
{
	return impl_->AccessMediaData(query, nullptr, nullptr, output);
}
Error Runtime::DiscardMediaData(const MediaDataQuery& query, const std::string& expected_revision,
	MediaDataInspection* output)
{
	return impl_->AccessMediaData(query, &expected_revision, nullptr, output);
}
Error Runtime::ExportMediaData(const MediaDataQuery& query, const std::string& expected_revision,
	const std::string& path, MediaDataInspection* output)
{
	return impl_->AccessMediaData(query, &expected_revision, &path, output);
}

Error Runtime::InspectCore(const std::string& directory,
	const std::string& expected_package_id, CorePackageInspection* output)
{
	return impl_->InspectCore(directory, expected_package_id, output);
}
Error Runtime::SetController(const std::string& package_id, std::uint64_t generation,
	std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad)
{
	return impl_->SetController(package_id, generation, port, buttons, keypad, nullptr);
}
Error Runtime::SetController(const std::string& package_id, std::uint64_t generation,
	std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad, const ControllerAxes& axes)
{
	return impl_->SetController(package_id, generation, port, buttons, keypad, &axes);
}

Error Runtime::SetComputerKeyboard(const std::string& instance, const std::string& package_id, std::uint64_t generation,
	std::uint64_t matrix)
{
	return impl_->SetComputerKeyboard(instance, package_id, generation, matrix);
}
Error Runtime::LoadComputerMedia(const std::string& path)
{
	return impl_->LoadComputerMedia(path);
}

Error Runtime::LoadComputerMedia(const std::string& path,
	const std::string& expected_package_id, std::uint64_t expected_generation)
{
	return impl_->LoadComputerMedia(path, expected_package_id, expected_generation);
}

Error Runtime::ReplaceLiveComputerMedia(const std::string& path,
	const std::string& expected_package_id, std::uint64_t expected_generation)
{
	return impl_->ReplaceLiveComputerMedia(path, expected_package_id, expected_generation);
}

Error Runtime::ClearComputerMedia(const std::string& expected_package_id,
	std::uint64_t expected_generation)
{
	return impl_->ClearComputerMedia(expected_package_id, expected_generation);
}

Error Runtime::LoadComputerMediaStream(const std::string& path,
	const std::string& package_id, std::uint64_t generation, std::uint32_t size, const MediaDataQuery& cartridge)
{
	return impl_->LoadComputerMediaStream(path, package_id, generation, size, cartridge);
}
Error Runtime::SetNdsTouch(const std::string& instance, const std::string& package_id,
	std::uint64_t generation, unsigned x, unsigned y, bool down)
{
	return impl_->SetNdsTouch(instance, package_id, generation, x, y, down);
}

Error Runtime::SendMouseRelative(const std::string& package_id, std::uint64_t generation,
	std::int16_t dx, std::int16_t dy, std::uint8_t buttons)
{
	return impl_->SendMouseRelative(package_id, generation, dx, dy, buttons);
}

Error Runtime::SetKeyboardHid(const std::string& instance, const std::string& package_id, std::uint64_t generation,
	const KeyboardHidRows& rows)
{
	return impl_->SetKeyboardHid(instance, package_id, generation, rows);
}
Error Runtime::InsertMedia(const std::string& path, const std::string& package_id,
	std::uint64_t generation, std::uint8_t unit, std::uint32_t size)
{
	return impl_->InsertMedia(path, package_id, generation, unit, size);
}
Error Runtime::CoreOptions(const std::string& package_id, std::uint64_t generation,
	const CoreOptionChange* change, std::vector<CoreOption>* options)
{
	return impl_->CoreOptions(package_id, generation, change, options);
}

Error Runtime::EjectMedia(const std::string& package_id, std::uint64_t generation,
	std::uint8_t unit)
{
	return impl_->EjectMedia(package_id, generation, unit);
}
Error Runtime::InsertLibraryMedia(const std::string& path, const std::string& package_id,
	std::uint64_t generation, std::uint8_t unit, std::uint32_t size,
	const std::string& root, const MediaDataBinding& binding)
{
	return impl_->InsertLibraryMedia(path, package_id, generation, unit, size, root, binding);
}
Error Runtime::SaveMedia(const std::string& package_id, std::uint64_t generation, std::uint8_t unit)
{
	return impl_->SaveMedia(package_id, generation, unit);
}
Error Runtime::CaptureZx81Tape(const std::string& path, const std::string& package_id,
	std::uint64_t generation)
{
	return impl_->CaptureZx81Tape(path, package_id, generation);
}
Error Runtime::AcknowledgeZx81Tape(const std::string& package_id, std::uint64_t generation)
{
	return impl_->AcknowledgeZx81Tape(package_id, generation);
}
Error Runtime::LoadContainedDevelopmentRBF(const std::string& rbf)
{
	return impl_->LoadDevelopmentRBF(rbf);
}
Error Runtime::Stop() { return impl_->Stop(); }
Error Runtime::StopDreamcast() { return impl_->Stop(true); }
Error Runtime::RecoverIdle() { return impl_->RecoverIdle(); }

const char* ErrorCodeName(ErrorCode code)
{
	switch (code) {
	case ErrorCode::none: return "none";
	case ErrorCode::invalid_request: return "invalid_request";
	case ErrorCode::unsupported_protocol: return "unsupported_protocol";
	case ErrorCode::unknown_system: return "unknown_system";
	case ErrorCode::missing_media: return "missing_media";
	case ErrorCode::busy: return "busy";
	case ErrorCode::program_failed: return "program_failed";
	case ErrorCode::core_mismatch: return "core_mismatch";
	case ErrorCode::io_failed: return "io_failed";
	case ErrorCode::idle_failed: return "idle_failed";
	case ErrorCode::save_failed: return "save_failed";
	case ErrorCode::invalid_package: return "invalid_package";
	case ErrorCode::unsupported_target: return "unsupported_target";
	case ErrorCode::unsupported_programming_profile: return "unsupported_programming_profile";
	case ErrorCode::unsupported_abi: return "unsupported_abi";
	case ErrorCode::unsupported_interface: return "unsupported_interface";
	case ErrorCode::corrupt_data:
		return "corrupt_data";
	case ErrorCode::incompatible_data:
		return "incompatible_data";
	case ErrorCode::stale_revision:
		return "stale_revision";
	}
	return "invalid";
}

const char* StateName(State state)
{
	switch (state) {
	case State::idle: return "idle";
	case State::starting: return "starting";
	case State::running_development: return "running_development";
	case State::reboot_required: return "reboot_required";
	}
	return "invalid";
}

const char* ExecutionName(Execution execution)
{
	switch (execution) {
	case Execution::none: return "none";
	case Execution::development: return "development";
	}
	return "invalid";
}

const char* MediaUnitStateName(MediaUnitState state)
{
	switch (state) {
	case MediaUnitState::empty: return "empty";
	case MediaUnitState::loading: return "loading";
	case MediaUnitState::ready: return "ready";
	}
	return "invalid";
}

} // namespace mister
