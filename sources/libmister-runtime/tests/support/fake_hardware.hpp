// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"

#include <algorithm>
#include <atomic>
#include <condition_variable>
#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>
#include <functional>
#include <cstdint>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace mister_test {

class FakeHardware final : public mister::Hardware {
public:
	std::function<mister::Error(int*)> duplicate_native_capture_window;
	mister::Error DuplicateNativeCaptureWindow(int* out) override
	{
		if (duplicate_native_capture_window) return duplicate_native_capture_window(out);
		return {mister::ErrorCode::unsupported_target, "no DE25 capture window in fake hardware", "capture"};
	}
	std::function<mister::Error(int*)> duplicate_coherent_arena_fd;
	mister::Error DuplicateCoherentArenaFd(int* out) override
	{
		if (duplicate_coherent_arena_fd) return duplicate_coherent_arena_fd(out);
		if (out) *out = -1;
		return {};
	}

	FakeHardware();
	void SetFaultSink(mister::HardwareFaultSink*) override;
	mister::HardwareResult LoadIdle() override;
 mister::HardwareResult ConfigureMenuPackage(const std::string&,const std::string& id) override {
  ++menu_configure_calls;if(!menu_configure_result.error.ok())return menu_configure_result;
  menu_status.session=false;menu_status.core_generation=0;
  menu_configured=true;menu_status.available=true;menu_status.package_id=id;
  menu_status.geometry={1280,720,5120,3686400,4194304};return {{},true,"fes.menu"};
 }
 mister::MenuDisplayStatus menu_display() const override {return menu_status;}
 std::string paused_button;
 std::string PausedButton() const override { return paused_button; }
 // The live re-read of the idle display. A scripted loss retires the menu
 // exactly as the native hardware's bounded failure path does.
 mister::Error CheckIdleDisplayHealth() override {
  ++check_idle_display_calls;
  // A test hook for the work this call stands for: GP and I2C reads, and,
  // on a loss, a whole reprogram. Nothing may wait on it.
  if(on_check_idle_display)on_check_idle_display();
  // Native hardware compares the sample it just read against the committed
  // sequence and publishes the answer here, so the fake publishes one too:
  // a healthy check always finds the frame it committed.
  if(check_idle_display_result.ok()){
   menu_status.live.read=true;menu_status.live.enabled=true;
   menu_status.live.scanout_frame=mister::MenuScanoutFrame::matching;
   return {};
  }
  menu_status.available=false;menu_status.error=check_idle_display_result;
  return check_idle_display_result;
 }
 // Native hardware answers this from its own 1 s pacing; here a test says
 // when a read is due, so the runtime's fencing can be exercised directly.
 bool IdleDisplayHealthDue() const override {
  return idle_display_health_due&&menu_status.available&&!menu_status.session;
 }
 bool idle_display_health_due=true;
 unsigned check_idle_display_calls=0;
 std::function<void()> on_check_idle_display;
 mister::Error check_idle_display_result;
 // The grant is ordinary memory here: both 4 MiB slots, plus the lists and
 // heap with a blitter, mappable by clients.
 std::function<mister::Error(mister::CapturedFrame*)> capture_menu_frame;
 mister::Error CaptureMenuFrame(mister::CapturedFrame* result) override {
  if (capture_menu_frame) return capture_menu_frame(result);
  return {mister::ErrorCode::unsupported_target, "idle MENU frame capture unavailable", "capture"};
 }
 std::function<mister::Hardware::AudioCaptureFifoRead(std::int16_t*, std::size_t, std::size_t*, bool)> read_audio_capture_fifo;
 mister::Hardware::AudioCaptureFifoRead ReadAudioCaptureFifo(std::int16_t* stereo_out, std::size_t max_frames,
  std::size_t* frames_read, bool clear_first = false) override {
  if (read_audio_capture_fifo)
   return read_audio_capture_fifo(stereo_out, max_frames, frames_read, clear_first);
  if (frames_read) *frames_read = 0;
  return mister::Hardware::AudioCaptureFifoRead::unavailable;
 }
 mister::Error ShareMenuWindow(int* fd) override {
  ++menu_share_calls;if(!menu_status.available)return {mister::ErrorCode::busy,"menu presentation unavailable","menu"};
  if(menu_window<0) {
   menu_window=memfd_create("fake-menu-window",MFD_CLOEXEC);
   if(menu_window<0||ftruncate(menu_window,menu_status.blitter?83886080:8388608)<0)return {mister::ErrorCode::io_failed,"fake window","menu"};
  }
  *fd=fcntl(menu_window,F_DUPFD_CLOEXEC,0);return *fd<0?mister::Error{mister::ErrorCode::io_failed,"fake window","menu"}:mister::Error{};
 }
 int menu_window=-1;
 mister::Error MenuBackSlot(std::uint8_t* slot) const override {
  if(!menu_status.available)return {mister::ErrorCode::busy,"menu presentation unavailable","menu"};
  *slot=std::uint8_t(menu_slot^1);return {};
 }
 mister::Error PresentMenuSlot(std::uint8_t slot,const mister::MenuDraw& draw,mister::MenuDisplayInfo* info) override {
  ++menu_present_calls;menu_present_slots.push_back(slot);menu_present_draws.push_back(draw);if(on_menu_present)on_menu_present();
  if(!menu_present_result.ok()) {
   if(menu_status.session){menu_status.available=false;menu_status.error=menu_present_result;}
   return menu_present_result;
  }
  // The commit moves the committed sequence, so the last verdict no longer
  // describes what is on the wire -- native hardware drops it here too.
  menu_slot=slot;info->geometry=menu_status.geometry;info->displayed_sequence=++menu_status.displayed_sequence;
  menu_status.live.scanout_frame=mister::MenuScanoutFrame::unknown;
  return {};
 }
 std::uint8_t menu_slot=0;
 std::vector<std::uint8_t> menu_present_slots;
 std::vector<mister::MenuDraw> menu_present_draws;
 unsigned menu_share_calls=0;
 bool menu_configured=false;
 unsigned menu_configure_calls=0;
 mister::HardwareResult menu_configure_result;
 mister::MenuDisplayStatus menu_status;
 unsigned menu_present_calls=0;
 mister::Error menu_present_result;
 std::function<void()> on_menu_present;
 std::vector<std::uint32_t> display_refreshes;
 mister::Error display_refresh_result;
 mister::Error SetDisplayRefresh(std::uint32_t hz) override {
  display_refreshes.push_back(hz);return display_refresh_result;
 }
 mister::DisplayEdid display_edid;
 mister::Error display_edid_result;
 mister::Error ReadDisplayEdid(mister::DisplayEdid* out) override {
  if(display_edid_result.ok())*out=display_edid;
  return display_edid_result;
 }
 // A failure models a plane whose drain is not proved: launcher focus stays.
 mister::Error SetSessionDisplay(bool visible,bool launcher_focus) override {
  ++session_display_calls;if(on_session_display)on_session_display();
  if(!session_display_result.ok()){
   menu_status.available=false;menu_status.launcher_focus=true;menu_status.error=session_display_result;
   return session_display_result;
  }
  menu_status.available=visible;menu_status.launcher_focus=launcher_focus;if(visible)menu_status.error={};return {};
 }
 unsigned session_display_calls=0;
 mister::Error session_display_result;
 std::function<void()> on_session_display;
 bool cpu_hdmi_presenter_suppressed=false;
 std::vector<bool> presenter_suppress_history;
 mister::Error SetCpuHdmiPresenterSuppressed(bool suppressed) override {
  cpu_hdmi_presenter_suppressed=suppressed;
  presenter_suppress_history.push_back(suppressed);
  return {};
 }
 mister::Error SetComputerKeyboard(std::uint64_t matrix) override {
  ++keyboard_calls;keyboard_matrix=matrix;return {};
 }
 unsigned keyboard_calls=0;
 std::uint64_t keyboard_matrix=0;
	bool persistent_cartridge = false;
	bool HasPersistentCartridge() const override { return persistent_cartridge; }
	mister::Error FlushSave() override { ++flush_calls; if (on_flush) on_flush(); return flush_result; }
	mister::Error RestoreInput(std::uint64_t generation) override
	{
		++restore_input_calls;
		restored_input_generations.push_back(generation);
		if (on_restore_input) on_restore_input();
		return restore_input_result;
	}
	mister::Error PrepareDreamcast(mister::AdmittedCorePackage*, const mister::DreamcastLaunchFiles& files) override {
		++dreamcast_prepare_calls;
		dreamcast_launch_files = files;
		return dreamcast_prepare_result;
	}
	mister::Error PrepareNds(mister::AdmittedCorePackage*, const mister::NdsLaunchFiles& files) override {
		nds_launch_files = files;
		return nds_prepare_result;
	}
	mister::NdsLaunchFiles nds_launch_files;
	mister::Error nds_prepare_result;
	mister::Error PrepareModel3(mister::AdmittedCorePackage*, const mister::Model3LaunchFiles& files) override {
		++model3_prepare_calls;
		model3_launch_files = files;
		return model3_prepare_result;
	}
	int model3_prepare_calls = 0;
	mister::Model3LaunchFiles model3_launch_files;
	mister::Error model3_prepare_result;
    std::function<void(std::future<mister::DreamcastFrame>*)> on_dreamcast_frame;
    mister::Error QueueDreamcastFrame(std::future<mister::DreamcastFrame>* frame) override {
        if (!on_dreamcast_frame) return {mister::ErrorCode::unsupported_interface, "missing FBR1"};
        on_dreamcast_frame(frame);
        return {};
    }
	int dreamcast_prepare_calls = 0;
	mister::DreamcastLaunchFiles dreamcast_launch_files;
	mister::Error dreamcast_prepare_result;
	mister::Error AdmitCorePackage(const std::string&, const std::string&,
		std::unique_ptr<mister::AdmittedCorePackage>*) override;
	mister::Error AdmitCoreComposition(const std::string&, const std::string&,
		const mister::CoreCompositionRequest&, std::unique_ptr<mister::AdmittedCorePackage>*) override;
	mister::Error InspectCorePackage(const std::string&, const std::string&,
		mister::CorePackageInspection*) override;
	mister::Capabilities capabilities() const override
	{
		mister::Capabilities out = supported;
		if (hdmi_pr_shell_status.active && hdmi_pr_shell_status.core_running &&
			hdmi_pr_shell_status.has_active_descriptor) {
			if (std::find(out.programming_profiles.begin(), out.programming_profiles.end(),
				"de25-hdmi-pr-shell-v1") == out.programming_profiles.end()) {
				out.programming_profiles.push_back("de25-hdmi-pr-shell-v1");
				std::sort(out.programming_profiles.begin(), out.programming_profiles.end());
			}
			const auto& desc = hdmi_pr_shell_status.active_descriptor;
			mister::SupportedABI abi;
			abi.id = desc.abi.id;
			abi.major = desc.abi.major;
			abi.minor = desc.abi.minor;
			for (const auto& iface : desc.interfaces) {
				abi.interfaces.push_back({iface.id, iface.major, iface.minor});
			}
			bool replaced = false;
			for (auto& existing : out.abis) {
				if (existing.id == abi.id && existing.major == abi.major) {
					if (existing.minor < abi.minor) existing.minor = abi.minor;
					for (const auto& iface : abi.interfaces) {
						bool seen = false;
						for (const auto& cur : existing.interfaces)
							if (cur.id == iface.id) seen = true;
						if (!seen) existing.interfaces.push_back(iface);
					}
					replaced = true;
					break;
				}
			}
			if (!replaced) out.abis.push_back(std::move(abi));
			if (hdmi_pr_shell_status.active_persona == "zx81" && out.media_units.empty()) {
				mister::MediaUnitCapability u;
				u.unit = 0;
				u.interface = {"fes.media.zx81-tape", 1, 0};
				u.min_bytes = 1;
				u.max_bytes = 16384;
				u.chunk_bytes = 512;
				u.state = mister::MediaUnitState::empty;
				u.saveable = true;
				out.media_units.push_back(u);
			} else if (hdmi_pr_shell_status.active_persona == "486sx" && out.media_units.empty()) {
				for (std::uint8_t unit_num : {std::uint8_t(1), std::uint8_t(2)}) {
					mister::MediaUnitCapability u;
					u.unit = unit_num;
					u.interface = {"fes.media.pc-floppy", 1, 0};
					u.min_bytes = 163840;
					u.max_bytes = 2949120;
					u.chunk_bytes = 512;
					u.state = mister::MediaUnitState::empty;
					u.saveable = false;
					out.media_units.push_back(u);
				}
			}
		}
		return out;
	}
	mister::Error SetNdsTouch(unsigned x, unsigned y, bool down) override
	{
		++nds_touch_calls;
		nds_touch = {x, y, unsigned(down)};
		return {};
	}
	unsigned nds_touch_calls = 0;
	std::vector<unsigned> nds_touch;
	mister::Error SendMouseRelative(std::int16_t dx, std::int16_t dy, std::uint8_t buttons) override {
		++mouse_calls; mouse_snapshot = {dx,dy,buttons}; if(on_mouse) on_mouse(); return mouse_result;
	}
	int mouse_calls=0; std::vector<std::int32_t> mouse_snapshot;
	mister::Error mouse_result; std::function<void()> on_mouse;
	mister::Error SetController(std::uint8_t port, std::uint16_t buttons,
		std::uint16_t keypad) override
	{
		++controller_calls;
		controller_snapshot = {port, buttons, keypad};
		if (on_controller) on_controller();
		return controller_result;
	}
	mister::Error SetAnalogController(std::uint8_t port, std::uint16_t buttons,
		const mister::ControllerAxes& axes) override
	{
		++controller_calls;
		controller_snapshot = {port, buttons, 0};
		controller_axes = axes;
		controller_analog = true;
		if (on_controller) on_controller();
		return controller_result;
	}
	int controller_calls = 0;
	std::vector<std::uint16_t> controller_snapshot;
	bool controller_analog = false;
	mister::ControllerAxes controller_axes{};
	std::function<void()> on_controller;
	mister::Error controller_result;
	mister::Error SetKeyboardHid(const mister::KeyboardHidRows& rows) override
	{
		++keyboard_hid_calls;
		keyboard_hid_rows = rows;
		if (on_keyboard_hid) on_keyboard_hid();
		return keyboard_hid_result;
	}
	// fes.keyboard.events: the steps a snapshot still needs, counted down by
	// ServiceKeyboard.
	bool KeyboardPending() override { return keyboard_steps_pending.load() > 0; }
	mister::Error ServiceKeyboard() override
	{
		++keyboard_service_calls;
		if (on_keyboard_service) on_keyboard_service();
		if (keyboard_service_result.ok()) --keyboard_steps_pending;
		return keyboard_service_result;
	}
	std::atomic<int> keyboard_steps_pending{0};
	std::atomic<int> keyboard_service_calls{0};
	std::function<void()> on_keyboard_service;
	mister::Error keyboard_service_result;
	mister::Error InsertComputerMedia(std::uint8_t unit, const std::string& path,
		std::uint32_t size) override
	{
		++insert_media_calls;
		insert_media_unit = unit;
		insert_media_path = path;
		insert_media_size = size;
		if (on_insert_media) on_insert_media();
		return insert_media_result;
	}
	mister::Error CaptureZx81Tape(const std::string& path) override {
		++capture_tape_calls;
		return on_capture_tape ? on_capture_tape() : Hardware::CaptureZx81Tape(path);
	}
	mister::Error AcknowledgeZx81Tape() override {
		++acknowledge_tape_calls;
		return on_acknowledge_tape ? on_acknowledge_tape() : Hardware::AcknowledgeZx81Tape();
	}
	int capture_tape_calls = 0;
	int acknowledge_tape_calls = 0;
	std::function<mister::Error()> on_capture_tape;
	std::function<mister::Error()> on_acknowledge_tape;
	mister::Error GetHdmiPrShellStatus(mister::HdmiPrShellStatus* output) override {
		++hdmi_pr_shell_status_calls;
		if (output) *output = hdmi_pr_shell_status;
		return hdmi_pr_shell_status_error;
	}
	mister::HardwareResult StartHdmiPrShell(const std::string& bundle_dir,
		const std::string& expected_package_id,
		std::uint64_t timeout_ms, mister::HdmiPrShellStatus* output) override {
		(void)timeout_ms;
		++hdmi_pr_shell_start_calls;
		hdmi_pr_shell_bundle_dir = bundle_dir;
		hdmi_pr_shell_expected_package_id = expected_package_id;
		if (on_hdmi_pr_shell_start) on_hdmi_pr_shell_start();
		if (hdmi_pr_shell_start_result.error.ok()) {
			hdmi_pr_shell_status.supported = true;
			hdmi_pr_shell_status.active = true;
			hdmi_pr_shell_status.scanout_active = true;
			hdmi_pr_shell_status.window_open = false;
			hdmi_pr_shell_status.core_running = false;
			hdmi_pr_shell_status.active_persona_id = 0xc0030001u;
			if (!expected_package_id.empty()) {
				hdmi_pr_shell_status.package_id = expected_package_id;
			}
			hdmi_pr_shell_status.active_persona = "idle";
			hdmi_pr_shell_status.active_core_id = "fes.menu";
			hdmi_pr_shell_status.personas = {"idle", "zx81", "486sx"};
			menu_status.available = false;
		} else if (hdmi_pr_shell_start_poisoned) {
			hdmi_pr_shell_status.poisoned = true;
		}
		if (output) *output = hdmi_pr_shell_status;
		return hdmi_pr_shell_start_result;
	}
	mister::HardwareResult SwitchHdmiPrShellPersona(const std::string& persona,
		bool requires_hps_window, std::uint64_t timeout_ms, mister::HdmiPrShellStatus* output,
		std::uint64_t generation = 0, const std::string& firmware_path = "",
		const std::string& game_id = "", const mister::AtaDiskImage* ata_disk = nullptr) override {
		(void)timeout_ms;
		++hdmi_pr_shell_switch_calls;
		hdmi_pr_shell_last_persona = persona;
		hdmi_pr_shell_last_window = requires_hps_window;
		hdmi_pr_shell_last_generation = generation;
		hdmi_pr_shell_last_firmware_path = firmware_path;
		hdmi_pr_shell_last_game_id = game_id;
		hdmi_pr_shell_last_has_ata = ata_disk != nullptr;
		if (ata_disk) hdmi_pr_shell_last_ata = *ata_disk;
		if (hdmi_pr_shell_switch_result.error.ok()) {
			hdmi_pr_shell_status.active_persona = persona;
			hdmi_pr_shell_status.active_core_id = persona == "zx81" ? "fes.zx81"
				: (persona == "486sx" ? "fes.pc386"
				: (persona == "pong" ? "fes.pong"
				: (persona == "riscv" ? "fes.riscv"
				: (persona == "spectrum" ? "fes.spectrum"
				: (persona == "c64" ? "fes.c64"
				: (persona == "pcxt" ? "fes.pcxt-dos"
				: (persona == "atari_st" ? "fes.atari-st"
				: (persona == "apple2" ? "fes.apple2"
				: (persona == "pc286" ? "fes.pc286"
				: (persona == "sg1000" ? "fes.sg1000"
				: (persona == "coleco" ? "fes.coleco"
				: (persona == "sms" ? "fes.sms" : "fes.menu"))))))))))));
			hdmi_pr_shell_status.active_persona_id = persona == "zx81" ? 0xc0030002u
				: (persona == "486sx" ? 0xc0030003u
				: (persona == "pong" ? 0xc0030004u
				: (persona == "riscv" ? 0xc0030005u
				: (persona == "spectrum" ? 0xc0030006u
				: (persona == "c64" ? 0xc0030007u
				: (persona == "pcxt" ? 0xc0030008u
				: (persona == "atari_st" ? 0xc0030009u
				: (persona == "apple2" ? 0xc003000au
				: (persona == "pc286" ? 0xc003000bu
				: (persona == "sg1000" ? 0xc003000cu
				: (persona == "coleco" ? 0xc003000du
				: (persona == "sms" ? 0xc003000eu : 0xc0030001u))))))))))));
			hdmi_pr_shell_status.window_open = requires_hps_window;
			hdmi_pr_shell_status.core_running = persona != "idle";
			hdmi_pr_shell_status.observed_caps = persona == "idle" ? 0 : 0x3109u;
			++hdmi_pr_shell_status.hot_swap_count;
			if (persona == "idle") {
				hdmi_pr_shell_status.has_active_descriptor = false;
				hdmi_pr_shell_status.active_descriptor = {};
			} else {
				mister::CoreDescriptor desc;
				desc.format = 2;
				desc.core.id = hdmi_pr_shell_status.active_core_id;
				desc.core.name = persona;
				desc.core.system = persona == "486sx" ? "pc386"
					: (persona == "pcxt" ? "pcxt-dos"
					: (persona == "atari_st" ? "atari-st" : persona));
				desc.core.version = "0.1.0";
				desc.target.platform = "de25_nano";
				desc.target.device = "A5EB013BB23BE4SCS";
				desc.target.programming_profile = "de25-hdmi-pr-shell-v1";
				desc.payload.file = "core.rbf";
				desc.payload.size = 1u;
				desc.payload.sha256 = std::string(64, '0');
				desc.build.repository = "https://github.com/fes-system/fes";
				desc.build.revision = std::string(40, '0');
				desc.build.recipe_sha256 = std::string(64, '0');
				desc.build.toolchain = "de25-hdmi-pr-shell-v1";
				if (persona == "zx81") {
					desc.abi = {"fes.computer", 1, 0};
					desc.build.id = "000000000000000000000000c0030002";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.keyboard.hid", 1, 0, true},
						{"fes.media.zx81-tape", 1, 0, true},
						{"fes.media.zx81-tape-write", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
						{"fes.video.session-display", 1, 0, true},
					};
				} else if (persona == "486sx") {
					desc.abi = {"fes.computer", 1, 1};
					desc.build.id = "000000000000000000000000c0030003";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.keyboard.events", 1, 0, true},
						{"fes.media.ata-disk", 1, 0, true},
						{"fes.media.pc-floppy", 1, 0, true},
						{"fes.memory.hps-ddr", 1, 0, true},
						{"fes.mouse.relative", 1, 0, true},
						{"fes.pc386.machine", 1, 0, true},
						{"fes.persistence.words", 1, 0, true},
						{"fes.rtc.wall-clock", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
						{"fes.video.session-display", 1, 0, true},
					};
				} else if (persona == "pong") {
					desc.abi = {"fes.simple-game", 1, 0};
					desc.build.id = "000000000000000000000000c0030004";
					desc.interfaces = {
						{"fes.gamepad", 1, 0, true},
						{"fes.persistence.words", 1, 0, true},
						{"fes.pong.progress", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "spectrum") {
					desc.abi = {"fes.computer", 1, 0};
					desc.build.id = "000000000000000000000000c0030006";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.fabric.firmware-upload", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.keyboard.hid", 1, 0, true},
						{"fes.media.spectrum-snapshot", 1, 0, false},
						{"fes.media.spectrum-tape", 2, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "c64") {
					desc.abi = {"fes.computer", 1, 0};
					desc.build.id = "000000000000000000000000c0030007";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.fabric.firmware-upload", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.keyboard.hid", 1, 0, true},
						{"fes.media.c64-disk", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "atari_st") {
					desc.abi = {"fes.computer", 1, 0};
					desc.build.id = "000000000000000000000000c0030009";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.fabric.de25-hps-window", 1, 0, true},
						{"fes.fabric.firmware-upload", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.keyboard.hid", 1, 0, true},
						{"fes.media.atari-st-floppy", 1, 0, true},
						{"fes.media.atari-st-floppy-geometry", 1, 0, true},
						{"fes.media.atari-st-floppy-write", 1, 0, true},
						{"fes.memory.hps-ddr", 1, 0, true},
						{"fes.mouse.relative", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "apple2") {
					desc.abi = {"fes.computer", 1, 0};
					desc.build.id = "000000000000000000000000c003000a";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.fabric.firmware-upload", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.keyboard.hid", 1, 0, true},
						{"fes.media.apple2-floppy", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "pc286") {
					desc.abi = {"fes.computer", 1, 1};
					desc.build.id = "000000000000000000000000c003000b";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.fabric.de25-ata-paged", 1, 0, true},
						{"fes.fabric.de25-hps-window", 1, 0, true},
						{"fes.keyboard.events", 1, 0, true},
						{"fes.media.ata-disk", 1, 0, true},
						{"fes.memory.hps-ddr", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "sg1000") {
					desc.abi = {"fes.application", 1, 0};
					desc.build.id = "000000000000000000000000c003000c";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.media.blob", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "coleco") {
					desc.abi = {"fes.application", 1, 0};
					desc.build.id = "000000000000000000000000c003000d";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.gamepad.ports", 1, 0, true},
						{"fes.keypad.ports", 1, 0, true},
						{"fes.media.blob", 1, 0, true},
						{"fes.media.blob-stream", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else if (persona == "sms") {
					desc.abi = {"fes.simple-computer", 1, 0};
					desc.build.id = "000000000000000000000000c003000e";
					desc.interfaces = {
						{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
						{"fes.keyboard", 1, 0, true},
						{"fes.media.blob", 1, 0, true},
						{"fes.media.blob-stream", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				} else {
					desc.abi = {"fes.application", 1, 0};
					desc.build.id = "000000000000000000000000c0030005";
					desc.interfaces = {
						{"fes.gamepad", 1, 0, true},
						{"fes.video.fixed-720p60", 1, 0, true},
					};
				}
				hdmi_pr_shell_status.has_active_descriptor = true;
				hdmi_pr_shell_status.active_descriptor = std::move(desc);
			}
			if (on_hdmi_pr_shell_switch) on_hdmi_pr_shell_switch(generation);
		} else if (hdmi_pr_shell_switch_poisoned) {
			hdmi_pr_shell_status.poisoned = true;
		}
		if (output) *output = hdmi_pr_shell_status;
		return hdmi_pr_shell_switch_result;
	}
	mister::HardwareResult StopHdmiPrShellToIdle(std::uint64_t timeout_ms,
		mister::HdmiPrShellStatus* output) override {
		(void)timeout_ms;
		++hdmi_pr_shell_stop_to_idle_calls;
		if (hdmi_pr_shell_stop_to_idle_result.error.ok()) {
			hdmi_pr_shell_status.active_persona = "idle";
			hdmi_pr_shell_status.active_core_id = "fes.menu";
			hdmi_pr_shell_status.active_persona_id = 0xc0030001u;
			hdmi_pr_shell_status.window_open = false;
			hdmi_pr_shell_status.core_running = false;
			hdmi_pr_shell_status.observed_caps = 0;
			hdmi_pr_shell_status.has_active_descriptor = false;
			hdmi_pr_shell_status.active_descriptor = {};
			++hdmi_pr_shell_status.hot_swap_count;
		} else if (hdmi_pr_shell_stop_to_idle_poisoned) {
			hdmi_pr_shell_status.poisoned = true;
		}
		if (output) *output = hdmi_pr_shell_status;
		return hdmi_pr_shell_stop_to_idle_result;
	}
	mister::HardwareResult ShutdownHdmiPrShell(std::uint64_t timeout_ms,
		mister::HdmiPrShellStatus* output) override {
		(void)timeout_ms;
		++hdmi_pr_shell_shutdown_calls;
		if (hdmi_pr_shell_shutdown_result.error.ok()) {
			hdmi_pr_shell_status.active = false;
			hdmi_pr_shell_status.poisoned = false;
			hdmi_pr_shell_status.scanout_active = false;
			hdmi_pr_shell_status.window_open = false;
			hdmi_pr_shell_status.core_running = false;
			hdmi_pr_shell_status.active_persona_id = 0;
			hdmi_pr_shell_status.active_persona.clear();
			hdmi_pr_shell_status.active_core_id.clear();
			hdmi_pr_shell_status.observed_caps = 0;
			hdmi_pr_shell_status.has_active_descriptor = false;
			hdmi_pr_shell_status.active_descriptor = {};
		} else if (hdmi_pr_shell_shutdown_poisoned) {
			hdmi_pr_shell_status.poisoned = true;
		}
		if (output) *output = hdmi_pr_shell_status;
		return hdmi_pr_shell_shutdown_result;
	}
	mister::HdmiPrShellStatus hdmi_pr_shell_status;
	mister::Error hdmi_pr_shell_status_error;
	mister::HardwareResult hdmi_pr_shell_start_result{{}, true, "fes.menu"};
	mister::HardwareResult hdmi_pr_shell_switch_result{{}, true, "fes.zx81"};
	mister::HardwareResult hdmi_pr_shell_stop_to_idle_result{{}, true, "fes.menu"};
	mister::HardwareResult hdmi_pr_shell_shutdown_result{{}, true, ""};
	bool hdmi_pr_shell_start_poisoned = false;
	bool hdmi_pr_shell_switch_poisoned = false;
	bool hdmi_pr_shell_stop_to_idle_poisoned = false;
	bool hdmi_pr_shell_shutdown_poisoned = false;
	std::function<void()> on_hdmi_pr_shell_start;
	std::function<void(std::uint64_t)> on_hdmi_pr_shell_switch;
	int hdmi_pr_shell_status_calls = 0;
	int hdmi_pr_shell_start_calls = 0;
	int hdmi_pr_shell_switch_calls = 0;
	int hdmi_pr_shell_stop_to_idle_calls = 0;
	int hdmi_pr_shell_shutdown_calls = 0;
	std::string hdmi_pr_shell_bundle_dir;
	std::string hdmi_pr_shell_expected_package_id;
	std::string hdmi_pr_shell_last_persona;
	std::string hdmi_pr_shell_last_firmware_path;
	std::string hdmi_pr_shell_last_game_id;
	bool hdmi_pr_shell_last_has_ata = false;
	mister::AtaDiskImage hdmi_pr_shell_last_ata;
	bool hdmi_pr_shell_last_window = false;
	std::uint64_t hdmi_pr_shell_last_generation = 0;
	std::vector<mister::CoreOption> core_options;
	std::vector<std::pair<unsigned, unsigned>> core_option_changes;
	mister::Error core_options_result;
	std::function<void()> on_core_options;
	mister::Error CoreOptions(std::vector<mister::CoreOption>* options) override
	{
		if (on_core_options) on_core_options();
		if (core_options_result.ok()) *options = core_options;
		return core_options_result;
	}
	mister::Error SetCoreOption(unsigned id, unsigned value) override
	{
		core_option_changes.push_back({id, value});
		for (auto& option : core_options)
			if (option.id == id && value < option.values.size()) {
				option.value = value;
				return {};
			}
		return {mister::ErrorCode::invalid_request, "no such setting", "input"};
	}
	mister::Error EjectComputerMedia(std::uint8_t unit) override
	{
		++eject_media_calls;
		eject_media_unit = unit;
		if (on_eject_media) on_eject_media();
		return eject_media_result;
	}
    mister::Error InsertLibraryComputerMedia(std::uint8_t unit,const std::string& path,
        std::uint32_t size,const std::string& root,const mister::MediaDataBinding& binding) override {
        ++library_media_calls; library_media_root=root;library_media_binding=binding;
        return InsertComputerMedia(unit,path,size);
    }
    int library_media_calls=0;
    std::string library_media_root;
    mister::MediaDataBinding library_media_binding;
	int keyboard_hid_calls = 0;
	mister::KeyboardHidRows keyboard_hid_rows{};
	std::function<void()> on_keyboard_hid;
	mister::Error keyboard_hid_result;
	int insert_media_calls = 0;
	std::uint8_t insert_media_unit = 0xff;
	std::string insert_media_path;
	std::uint32_t insert_media_size = 0;
	std::function<void()> on_insert_media;
	mister::Error insert_media_result;
	int eject_media_calls = 0;
	std::uint8_t eject_media_unit = 0xff;
	std::function<void()> on_eject_media;
	mister::Error eject_media_result;
	mister::Error LoadComputerMediaStream(const std::string& path, std::uint32_t size, const mister::MediaDataQuery&) override
	{
		++media_stream_calls;
		media_stream_path = path;
		media_stream_size = size;
		if (on_media_stream) on_media_stream();
		return media_stream_result;
	}
	mister::Error LoadComputerMedia(const std::string& path) override
	{
		++media_calls;
		media_path = path;
		if (on_media) on_media();
		return media_result;
	}
	mister::Error LoadComputerMediaLive(const std::string& path) override
	{
		++live_media_calls;
		live_media_path = path;
		if (on_live_media) on_live_media();
		return live_media_result;
	}
	mister::Error ClearComputerMedia() override
	{
		++clear_media_calls;
		if (on_clear_media) on_clear_media();
		return clear_media_result;
	}
	int media_stream_calls = 0;
	std::string media_stream_path;
	std::uint32_t media_stream_size = 0;
	std::function<void()> on_media_stream;
	mister::Error media_stream_result;
	int media_calls = 0;
	std::string media_path;
	std::function<void()> on_media;
	mister::Error media_result;
	int live_media_calls = 0;
	std::string live_media_path;
	std::function<void()> on_live_media;
	mister::Error live_media_result;
	int clear_media_calls = 0;
	std::function<void()> on_clear_media;
	mister::Error clear_media_result;
	mister::HardwareResult LoadCore(
		std::unique_ptr<mister::AdmittedCorePackage>, std::uint64_t) override;
	int flush_calls = 0;
	std::function<void()> on_flush;
	mister::Error flush_result;
	int restore_input_calls = 0;
	std::function<void()> on_restore_input;
	mister::Error restore_input_result;
	std::vector<std::uint64_t> restored_input_generations;
	mister::HardwareResult LoadDevelopmentRBF(const std::string&,
		std::uint64_t generation);
	mister::HardwareResult LoadContainedDevelopmentRBF(const std::string&,
		std::uint64_t generation) override;
	void BlockLaunch();
	void WaitUntilLaunchEntered();
	void ReleaseLaunch();
	void BlockNextIdle();
	void WaitUntilIdleEntered();
	void ReleaseIdle();
	void ReportFault(std::uint64_t generation, mister::Error);
	bool WaitForIdleCalls(int count);

	mister::HardwareResult idle_result;
	mister::HardwareResult launch_result;
	mister::HardwareResult development_result;
	mister::Error admission_result;
	mister::HardwareResult core_result;
	mister::Error inspection_result;
	bool inspection_compatible = true;
	mister::Error compatibility_error;
	mister::Capabilities supported;
	mister::CorePackageInfo core_info = {
		std::string(64, 'a'), "custom-core", "", {}};
	int idle_calls;
	int launch_calls;
	int development_calls;
	int admission_calls = 0;
	int core_calls = 0;
	int inspection_calls = 0;
	int contained_development_calls = 0;
	int fault_sink_sets;
	bool idle_without_fault_sink;
	std::vector<std::uint64_t> launch_generations;
	std::vector<std::string> development_rbfs;
	std::vector<std::uint64_t> development_generations;
	std::vector<std::thread::id> idle_threads;
	std::vector<std::string> events;
	std::vector<std::uint64_t> core_generations;

private:
	std::mutex mutex_;
	std::condition_variable condition_;
	bool block_launch_;
	bool launch_entered_;
	bool release_launch_;
	bool block_idle_ = false;
	bool idle_entered_ = false;
	bool release_idle_ = false;
	mister::HardwareFaultSink* fault_sink_;
};

} // namespace mister_test
