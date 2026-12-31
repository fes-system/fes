// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include <string>

#include "libmister-runtime/runtime.h"

namespace mister {
namespace daemon {

std::string EncodeDreamcastLaunch(const std::string& path, const std::string& id,
	const DreamcastLaunchFiles& files);

enum class Operation {
	native_capture,
	cpu_hdmi,
	hdmi_pr_shell,
 configure_menu,menu_frame_grant,menu_frame_begin,menu_frame_commit,menu_audio,session_display,display_refresh,display_edid,
	status,
	sst1_status,
	sst1_stage,
	inspect_core,
	load_core,
	load_dreamcast_core,
	load_nds_core,
	load_model3_core,
	dreamcast_framebuffer,
	capture_frame,
	capture_audio,
	load_composed_core,
	load_parts_core,
	load_parts_library_core,
	inspect_parts_core,
	load_rom_core,
	load_rom_library_core,
	load_rom_composed_core,
	load_initialized_core,
	load_initialized_library_core,
	load_initialized_composed_core,
	load_library_core,
	inspect_core_data,
	update_core_settings,
	inspect_media_data,
	discard_media_data,
	export_media_data,
	set_keyboard,
	set_controller,
	load_media,
	replace_live_media,
	clear_media,
	load_media_stream,
	set_keyboard_hid,
	set_nds_touch,
	send_mouse_relative,
	insert_media,
	insert_library_media,
	save_media,
	capture_zx81_tape,
	acknowledge_zx81_tape,
	eject_media,
	core_options,
	set_core_option,
	load_development_rbf,
	stop,
	stop_dreamcast,
	recover_idle,
};

struct Request {
	std::int64_t protocol = 2;
	Operation operation = Operation::status;
	NativeCaptureRequest capture;
	CpuHdmiRequest cpu_hdmi;
	CoreOptionChange core_option;
	HdmiPrShellRequest hdmi_pr_shell;
	FrameCaptureSource capture_source = FrameCaptureSource::auto_select;
	std::uint32_t audio_after_seq = 0;
	std::string rbf;
	std::string package_path;
	std::string package_id;
	std::string runtime_instance;
	std::string programming_profile;
	std::string data_root;
	std::string expected_revision;
	std::string game_id;
	CoreSettingsUpdate settings;
	bool has_ata_disk = false;
	AtaDiskImage ata_disk;
	// pc386 launch disks for A: and B: (load_library_core's floppies).
	std::vector<InitialComputerMedia> floppies;
	bool has_cd_image = false;
	Pc386CdImage cd_image;
	bool has_midi = false;
	Pc386MidiConfig midi;
	bool has_net = false;
	Pc386NetConfig net;
	bool has_serial = false;
	Pc386SerialConfig serial;
	std::uint64_t keyboard_matrix = 0;
	std::uint8_t controller_port = 0;
	std::uint16_t controller_buttons = 0;
	std::uint16_t controller_keypad = 0;
	// set_controller's optional axes: a snapshot with sticks (fes.gamepad.analog).
	bool controller_analog = false;
	ControllerAxes controller_axes{};
	std::string media_path;
	std::string expected_package_id;
	std::uint64_t expected_generation = 0;
	std::uint32_t media_size = 0;
 bool frame_mapping=false;
 std::uint8_t menu_slot=0;
 // What a menu commit drew.
 MenuDraw menu_draw;
 std::vector<std::int16_t> menu_audio_pcm;
 bool visible=false,launcher_focus=false;
 std::uint32_t refresh_hz=0;
	std::uint8_t media_unit = 0;
	MediaDataBinding media_binding;
	// inspect_media_data and discard_media_data name a saved record directly.
	MediaDataQuery media_query;
	KeyboardHidRows keyboard_rows{};
	unsigned nds_x = 0, nds_y = 0;
	bool nds_down = false;
	std::int16_t mouse_dx = 0, mouse_dy = 0;
	std::uint8_t mouse_buttons = 0;
	CoreCompositionRequest composition_request;
	std::string programmed_path;
	// A launch-time upload load names the ROM source instead of a linked
	// bitstream; exactly one of the two paths is set on a ROM load.
	std::string firmware_path;
	DreamcastLaunchFiles dreamcast;
	NdsLaunchFiles nds;
	Model3LaunchFiles model3;
	std::string programmed_sha256;
	CoreROMLink rom_link;
	CoreROMLinks rom_links;
	bool has_initial_media = false;
	InitialComputerMedia initial_media;
};

struct MenuFrameReply {
 // A grant carries the window descriptor; a preparation names the slot to
 // draw; a presentation reports completion.
 enum class Kind {granted,prepared,presented} kind=Kind::presented;
 std::uint64_t generation=0;
 std::uint8_t slot=0;
 // A preparation's count on its generation.
 std::uint64_t preparation=0;
 // A grant that also covers the blitter's lists and heap, and the
 // menu-blitter minor its firmware declares.
 bool blitter=false,frame_mapping=false;
 std::uint16_t blitter_minor=0;
 std::uint32_t displayed_sequence=0,underflows=0;
 // Present timing, encoded as menu_frame.timing on a commit reply.
 std::uint32_t clean_us=0,blit_us=0,submit_us=0,scanout_wait_us=0;
};
struct FrameCaptureReply {
	std::string source;
	std::string capture_format;
	std::uint32_t width = 0;
	std::uint32_t height = 0;
	std::uint32_t stride = 0;
	std::uint32_t byte_count = 0;
	std::uint32_t sequence = 0;
	std::uint64_t monotonic_ns = 0;
};
struct AudioCaptureReply {
	std::string source;
	std::uint32_t sample_rate = 48000;
	std::uint16_t channels = 2;
	std::uint32_t frames = 0;
	std::uint32_t byte_count = 0;
	std::uint32_t first_sequence = 0;
	std::uint32_t sequence = 0;
	std::uint64_t monotonic_ns = 0;
};
Error ParseRequest(const std::string& line, Request* request);
// `ok` is the current request result.  Status::error is lifecycle evidence and
// is intentionally encoded even when a later status request itself succeeds.
std::string EncodeResponse(std::int64_t protocol, bool ok, const Status& status,
	const std::string& version, const CorePackageInspection* inspected_package = nullptr,
	const CoreData* core_data = nullptr,const MenuFrameReply* menu_frame = nullptr,
	const MediaDataInspection* media_data = nullptr, const NativeCaptureStatus* capture = nullptr,
	const CpuHdmiStatus* cpu_hdmi = nullptr, const HdmiPrShellStatus* hdmi_pr_shell = nullptr,
	const FrameCaptureReply* frame_capture = nullptr,
	const AudioCaptureReply* audio_capture = nullptr,
	const std::vector<CoreOption>* core_options = nullptr,
	const DisplayEdid* display_edid = nullptr);

} // namespace daemon
} // namespace mister
