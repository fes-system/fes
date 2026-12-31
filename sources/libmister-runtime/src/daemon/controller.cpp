// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "daemon/controller.hpp"

#include <utility>
#include <cerrno>
#ifdef __linux__
#include <fcntl.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#endif

#include "daemon/protocol.hpp"
#include "native/diagnostic.hpp"

namespace mister {
namespace daemon {

Controller::Controller(Runtime& runtime, std::string version)
	: runtime_(runtime), version_(std::move(version)) {}

std::string Controller::Handle(const std::string& line, Deferred& deferred)
{
	deferred = Deferred::none;
	Request request;
	const Error parsed = ParseRequest(line, &request);
	if (!parsed.ok()) return Respond(request.protocol, parsed);

	Error result;
	CorePackageInspection inspection;
	CoreData data;
	const CoreData* core_data = nullptr;
	MediaDataInspection media;
	const MediaDataInspection* media_data = nullptr;
	const CorePackageInspection* inspected = nullptr;
	bool idle_display_health = false;
	switch (request.operation) {
	case Operation::native_capture: {
		NativeCaptureStatus capture;
		result = runtime_.NativeCapture(request.capture, &capture);
		return Respond(request.protocol, result, nullptr, nullptr, nullptr, nullptr, result.ok() ? &capture : nullptr);
	}
	case Operation::cpu_hdmi: {
		CpuHdmiStatus cpu_hdmi;
		result = runtime_.CpuHdmi(request.cpu_hdmi, &cpu_hdmi);
		return Respond(request.protocol, result, nullptr, nullptr, nullptr, nullptr, nullptr, &cpu_hdmi);
	}
	case Operation::core_options:
	case Operation::set_core_option: {
		std::vector<CoreOption> options;
		result = runtime_.CoreOptions(request.expected_package_id, request.expected_generation,
			request.operation == Operation::set_core_option ? &request.core_option : nullptr, &options);
		return Respond(request.protocol, result, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr,
			nullptr, nullptr, result.ok() ? &options : nullptr);
	}
	case Operation::hdmi_pr_shell: {
		HdmiPrShellStatus shell;
		result = runtime_.HdmiPrShell(request.hdmi_pr_shell, &shell);
		return Respond(request.protocol, result, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &shell);
	}
 case Operation::menu_audio:
  result=runtime_.PlayMenuAudio(request.menu_audio_pcm);break;
 case Operation::display_refresh:
  result=runtime_.SetDisplayRefresh(request.refresh_hz);break;
 case Operation::display_edid: {
  DisplayEdid edid;
  result=runtime_.ReadDisplayEdid(&edid);
  return Respond(request.protocol,result,nullptr,nullptr,nullptr,nullptr,nullptr,nullptr,nullptr,
   nullptr,nullptr,nullptr,result.ok()?&edid:nullptr);
 }
 case Operation::configure_menu:
  result=runtime_.ConfigureMenuPackage(request.package_path,request.package_id);break;
 case Operation::session_display:
  result=runtime_.SetSessionDisplay(request.expected_package_id,request.expected_generation,request.visible,request.launcher_focus);break;
 case Operation::dreamcast_framebuffer:
 case Operation::capture_frame:
 case Operation::capture_audio:
  result={ErrorCode::invalid_request,"framebuffer requires a descriptor exchange","request"};break;
 case Operation::menu_frame_grant:
 case Operation::menu_frame_begin:
 case Operation::menu_frame_commit:
  result={ErrorCode::invalid_request,"menu frame requires its own connection exchange","request"};break;
	case Operation::sst1_stage:
		return Respond(request.protocol, {ErrorCode::invalid_request, "SST-1 needs two descriptors", "request"});
	case Operation::sst1_status: {
		// Only the private lease holder asks for this admission snapshot.
		// Preserve the exact protocol 2 response schema for every client.
		const auto observed = runtime_.status();
		if (!observed.sst1_lease_available)
			return Respond(request.protocol, {ErrorCode::busy, "SST-1 session unavailable", "validate"});
		return EncodeResponse(request.protocol, true, observed, version_);
	}
	case Operation::status:
		// Every status request paces the idle display's liveness re-read.
		// The server runs it only once this reply has been sent, so a client
		// never waits on the reads, let alone on a recovery, and the next
		// status carries their result.
		idle_display_health = true;
		break;
	case Operation::inspect_core:
		result = runtime_.InspectCore(request.package_path,
			request.package_id, &inspection);
		if (result.ok()) inspected = &inspection;
		break;
	case Operation::load_library_core:
		result =
			runtime_.LoadLibraryCore(request.package_path, request.package_id, request.data_root,
				request.game_id, request.has_ata_disk ? &request.ata_disk : nullptr,
				request.has_initial_media ? &request.initial_media : nullptr,
				request.floppies.empty() ? nullptr : &request.floppies,
				request.has_cd_image ? &request.cd_image : nullptr,
				request.has_midi ? &request.midi : nullptr,
				request.has_serial ? &request.serial : nullptr,
				request.has_net ? &request.net : nullptr);
		EmitFifoConsume("load_library_core", result.ok());
		break;
	case Operation::inspect_core_data:
		result = runtime_.InspectCoreData(request.package_path, request.package_id,
			request.data_root, request.game_id, &data);
		if (result.ok())
			core_data = &data;
		break;
	case Operation::update_core_settings:
		result = runtime_.UpdateCoreSettings(request.package_path, request.package_id,
			request.data_root, request.game_id, request.expected_revision, request.settings, &data);
		EmitFifoConsume("update_core_settings", result.ok());
		if (result.ok())
			core_data = &data;
		break;
	case Operation::inspect_media_data:
		result = runtime_.InspectMediaData(request.media_query, &media);
		if (result.ok())
			media_data = &media;
		break;
	case Operation::discard_media_data:
		result = runtime_.DiscardMediaData(request.media_query, request.expected_revision, &media);
		if (result.ok())
			media_data = &media;
		break;
	case Operation::export_media_data:
		result = runtime_.ExportMediaData(request.media_query, request.expected_revision,
			request.media_path, &media);
		if (result.ok())
			media_data = &media;
		break;
	case Operation::load_dreamcast_core:
		result = runtime_.LoadDreamcastCore(request.package_path, request.package_id, request.dreamcast);
		break;
	case Operation::load_nds_core:
		result = runtime_.LoadNdsCore(request.package_path, request.package_id, request.nds);
		break;
	case Operation::load_model3_core:
		result = runtime_.LoadModel3Core(request.package_path, request.package_id, request.model3);
		break;
	case Operation::load_core:
		result = runtime_.LoadCore(request.package_path, request.package_id,
			request.has_initial_media ? &request.initial_media : nullptr);
		EmitFifoConsume("load_core", result.ok());
		break;
	case Operation::load_composed_core:
	case Operation::load_parts_core:
		result = runtime_.LoadComposedCore(request.package_path, request.package_id,
			request.composition_request);
		EmitFifoConsume(request.operation == Operation::load_parts_core ?
			"load_parts_core" : "load_composed_core", result.ok());
		break;
	case Operation::inspect_parts_core:
		result = runtime_.InspectPartsCore(request.package_path, request.package_id,
			request.composition_request, &inspection);
		if (result.ok()) inspected = &inspection;
		break;
	case Operation::load_parts_library_core:
		result = runtime_.LoadLibraryPartsCore(request.package_path, request.package_id,
			request.data_root, request.composition_request);
		EmitFifoConsume("load_parts_library_core", result.ok());
		break;
	case Operation::load_rom_core:
		result = !request.firmware_path.empty() ?
			runtime_.LoadFirmwareCore(request.package_path, request.package_id, "",
				request.firmware_path, request.rom_link, request.has_initial_media ? &request.initial_media : nullptr) :
			request.rom_links.sources.empty() ?
			runtime_.LoadROMCore(request.package_path, request.package_id,
				request.programmed_path, request.rom_link, request.has_initial_media ? &request.initial_media : nullptr) :
			runtime_.LoadROMsCore(request.package_path, request.package_id,
				request.programmed_path, request.rom_links);
		break;
	case Operation::load_rom_library_core:
		result = !request.firmware_path.empty() ?
			runtime_.LoadFirmwareCore(request.package_path, request.package_id, request.data_root,
				request.firmware_path, request.rom_link,
				request.has_initial_media ? &request.initial_media : nullptr, request.game_id,
				request.has_ata_disk ? &request.ata_disk : nullptr,
				request.floppies.empty() ? nullptr : &request.floppies,
				request.has_cd_image ? &request.cd_image : nullptr) :
			request.rom_links.sources.empty() ?
			runtime_.LoadROMLibraryCore(request.package_path, request.package_id,
				request.data_root, request.programmed_path, request.rom_link,
				request.has_initial_media ? &request.initial_media : nullptr, request.game_id) :
			runtime_.LoadROMsLibraryCore(request.package_path, request.package_id,
				request.data_root, request.programmed_path, request.rom_links);
		break;
	case Operation::load_rom_composed_core:
		result = request.rom_links.sources.empty() ?
			runtime_.LoadROMComposedCore(request.package_path, request.package_id,
				request.composition_request, request.programmed_path, request.rom_link,
				request.has_initial_media ? &request.initial_media : nullptr, request.data_root, request.game_id) :
			runtime_.LoadROMsComposedCore(request.package_path, request.package_id,
				request.composition_request, request.programmed_path, request.rom_links);
		break;
	case Operation::load_initialized_core:
		result = runtime_.LoadInitializedCore(request.package_path, request.package_id,
			request.programmed_path, request.programmed_sha256);
		EmitFifoConsume("load_initialized_core", result.ok());
		break;
	case Operation::load_initialized_library_core:
		result = runtime_.LoadInitializedLibraryCore(request.package_path, request.package_id,
			request.data_root, request.programmed_path, request.programmed_sha256);
		EmitFifoConsume("load_initialized_library_core", result.ok());
		break;
	case Operation::load_initialized_composed_core:
		result = runtime_.LoadInitializedComposedCore(request.package_path, request.package_id,
			request.composition_request, request.programmed_path, request.programmed_sha256);
		EmitFifoConsume("load_initialized_composed_core", result.ok());
		break;
	case Operation::set_keyboard:
		result = runtime_.SetComputerKeyboard(request.runtime_instance, request.package_id, request.expected_generation,
			request.keyboard_matrix);
		break;
	case Operation::set_controller:
		result = request.controller_analog ?
			runtime_.SetController(request.package_id, request.expected_generation, request.controller_port,
				request.controller_buttons, request.controller_keypad, request.controller_axes) :
			runtime_.SetController(request.package_id, request.expected_generation,
				request.controller_port, request.controller_buttons, request.controller_keypad);
		break;
	case Operation::load_media:
		result = runtime_.LoadComputerMedia(request.media_path,
			request.expected_package_id, request.expected_generation);
		break;
	case Operation::replace_live_media:
		result = runtime_.ReplaceLiveComputerMedia(request.media_path,
			request.expected_package_id, request.expected_generation);
		break;
	case Operation::clear_media:
		result = runtime_.ClearComputerMedia(request.expected_package_id,
			request.expected_generation);
		break;
	case Operation::load_media_stream:
		result = runtime_.LoadComputerMediaStream(request.media_path,
			request.expected_package_id, request.expected_generation, request.media_size, request.media_query);
		break;
	case Operation::set_nds_touch:
		result = runtime_.SetNdsTouch(request.runtime_instance, request.package_id, request.expected_generation,
			request.nds_x, request.nds_y, request.nds_down);
		break;
	case Operation::send_mouse_relative:
		result = runtime_.SendMouseRelative(request.package_id, request.expected_generation,
			request.mouse_dx, request.mouse_dy, request.mouse_buttons);
		break;
	case Operation::set_keyboard_hid:
		result = runtime_.SetKeyboardHid(request.runtime_instance, request.package_id, request.expected_generation,
			request.keyboard_rows);
		break;
	case Operation::insert_media:
		result = runtime_.InsertMedia(request.media_path, request.expected_package_id,
			request.expected_generation, request.media_unit, request.media_size);
		break;
	case Operation::insert_library_media:
        result = runtime_.InsertLibraryMedia(request.media_path, request.expected_package_id,
            request.expected_generation, request.media_unit, request.media_size,
            request.data_root, request.media_binding);
        break;
    case Operation::save_media:
        result=runtime_.SaveMedia(request.expected_package_id,request.expected_generation,request.media_unit);
        break;
	case Operation::capture_zx81_tape:
		result = runtime_.CaptureZx81Tape(request.media_path, request.expected_package_id,
			request.expected_generation);
		break;
	case Operation::acknowledge_zx81_tape:
		result = runtime_.AcknowledgeZx81Tape(request.expected_package_id,
			request.expected_generation);
		break;
	case Operation::eject_media:
		result = runtime_.EjectMedia(request.expected_package_id,
			request.expected_generation, request.media_unit);
		break;
	case Operation::load_development_rbf:
		result = runtime_.LoadContainedDevelopmentRBF(request.rbf);
		EmitFifoConsume("load_development_rbf", result.ok());
		break;
	case Operation::stop_dreamcast:
		result = runtime_.StopDreamcast();
		break;
	case Operation::stop:
		result = runtime_.Stop();
		EmitFifoConsume("stop", result.ok());
		break;
	case Operation::recover_idle:
		result = runtime_.RecoverIdle();
		EmitFifoConsume("recover_idle", result.ok());
		break;
	}
	// Composing the reply is not sending it: the health work is handed back
	// to the server, which runs it after the bytes are on the socket.
	if (idle_display_health) deferred = Deferred::idle_display_health;
	return Respond(request.protocol, result, inspected, core_data, nullptr, media_data);
}

// Runs on the connection thread once the reply has been sent. The reads then
// cost that client nothing, and a menu frame can only be fenced out by a read
// that is actually due.
void Controller::RunDeferred(Deferred deferred)
{
	if (deferred == Deferred::idle_display_health) runtime_.CheckIdleDisplayHealth();
}

std::string Controller::CaptureFrame(const Request& request, int* fd)
{
    *fd = -1;
#ifdef __linux__
    const auto before = runtime_.status();
    CapturedFrame frame;
    auto error = runtime_.CaptureFrame(request.capture_source, &frame);
    if (!error.ok()) return Respond(request.protocol, error);
    if (frame.rgb24.empty() || frame.width == 0 || frame.height == 0 ||
        frame.stride != frame.width * 3u ||
        frame.rgb24.size() != static_cast<std::size_t>(frame.stride) * frame.height) {
        return Respond(request.protocol, {ErrorCode::io_failed, "captured frame geometry invalid", "capture"});
    }
    const int image = memfd_create("fes-capture-frame", MFD_CLOEXEC | MFD_ALLOW_SEALING);
    std::size_t offset = 0;
    while (image >= 0 && offset < frame.rgb24.size()) {
        const ssize_t written = pwrite(image, frame.rgb24.data() + offset,
            frame.rgb24.size() - offset, static_cast<off_t>(offset));
        if (written < 0 && errno == EINTR) continue;
        if (written <= 0) break;
        offset += static_cast<std::size_t>(written);
    }
    if (image < 0 || offset != frame.rgb24.size() ||
        fcntl(image, F_ADD_SEALS, F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK | F_SEAL_SEAL) < 0) {
        if (image >= 0) close(image);
        return Respond(request.protocol, {ErrorCode::io_failed, "could not seal captured frame", "capture"});
    }
    FrameCaptureReply reply;
    reply.source = frame.source;
    reply.capture_format = frame.capture_format;
    reply.width = frame.width;
    reply.height = frame.height;
    reply.stride = frame.stride;
    reply.byte_count = static_cast<std::uint32_t>(frame.rgb24.size());
    reply.sequence = frame.sequence;
    reply.monotonic_ns = frame.monotonic_ns;
    // The response supplies the package and generation to the frame API.
    // Never tag pixels copied before Stop or replacement with a new owner.
    const auto observed = runtime_.status();
    if (observed.state != before.state || observed.generation != before.generation ||
        observed.active_package.package_id != before.active_package.package_id) {
        close(image);
        return Respond(request.protocol, {ErrorCode::busy, "core changed during frame capture", "capture"});
    }
    *fd = image;
    return EncodeResponse(request.protocol, true, observed, version_, nullptr, nullptr, nullptr, nullptr,
                          nullptr, nullptr, nullptr, &reply);
#else
    (void)request;
    return Respond(request.protocol, {ErrorCode::unsupported_target, "DE25 capture requires Linux", "capture"});
#endif
}

std::string Controller::CaptureAudio(const Request& request, int* fd)
{
    *fd = -1;
#ifdef __linux__
    CapturedAudioChunk chunk;
    auto error = runtime_.CaptureAudio(request.audio_after_seq, &chunk);
    if (!error.ok()) return Respond(request.protocol, error);
    if (chunk.pcm.empty() || chunk.frames == 0 || chunk.channels != 2 ||
        chunk.sample_rate != 48000 ||
        chunk.pcm.size() != static_cast<std::size_t>(chunk.frames) * chunk.channels * 2u) {
        return Respond(request.protocol, {ErrorCode::io_failed, "captured audio geometry invalid", "capture"});
    }
    const int image = memfd_create("fes-capture-audio", MFD_CLOEXEC | MFD_ALLOW_SEALING);
    std::size_t offset = 0;
    while (image >= 0 && offset < chunk.pcm.size()) {
        const ssize_t written = pwrite(image, chunk.pcm.data() + offset,
            chunk.pcm.size() - offset, static_cast<off_t>(offset));
        if (written < 0 && errno == EINTR) continue;
        if (written <= 0) break;
        offset += static_cast<std::size_t>(written);
    }
    if (image < 0 || offset != chunk.pcm.size() ||
        fcntl(image, F_ADD_SEALS, F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK | F_SEAL_SEAL) < 0) {
        if (image >= 0) close(image);
        return Respond(request.protocol, {ErrorCode::io_failed, "could not seal captured audio", "capture"});
    }
    AudioCaptureReply reply;
    reply.source = chunk.source;
    reply.sample_rate = chunk.sample_rate;
    reply.channels = chunk.channels;
    reply.frames = chunk.frames;
    reply.byte_count = static_cast<std::uint32_t>(chunk.pcm.size());
    reply.first_sequence = chunk.first_sequence;
    reply.sequence = chunk.sequence;
    reply.monotonic_ns = chunk.monotonic_ns;
    *fd = image;
    return Respond(request.protocol, {}, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &reply);
#else
    (void)request;
    return Respond(request.protocol, {ErrorCode::unsupported_target, "DE25 audio capture requires Linux", "capture"});
#endif
}

std::string Controller::StageSst1(const Request& request, int writer, int commands)
{
#ifdef __linux__
	// Validate immutability before the length. The sender cannot truncate
	// the mapping or change commands between validation and the DDR copy.
	const int required = F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK;
	const int seals = fcntl(commands, F_GET_SEALS);
	struct stat file {};
	if (seals < 0 || (seals & required) != required || fstat(commands, &file) ||
		!S_ISREG(file.st_mode) || file.st_size <= 0 || file.st_size % 8 || file.st_size > (64 << 20))
		return Respond(request.protocol, {ErrorCode::invalid_request, "invalid sealed SST-1 commands", "request"});
	const auto bytes = static_cast<std::size_t>(file.st_size);
	void* src = mmap(nullptr, bytes, PROT_READ, MAP_PRIVATE, commands, 0);
	if (src == MAP_FAILED)
		return Respond(request.protocol, {ErrorCode::io_failed, "cannot map SST-1 commands", "sst1"});
	const auto result = runtime_.StageSst1(request.runtime_instance, request.package_id,
		request.expected_generation, writer, static_cast<const std::uint8_t*>(src), bytes);
	munmap(src, bytes);
	return Respond(request.protocol, result);
#else
	(void)writer;
	(void)commands;
	return Respond(request.protocol, {ErrorCode::unsupported_target, "SST-1 staging requires Linux", "sst1"});
#endif
}

std::string Controller::CaptureDreamcastFrame(const Request& request, int* fd)
{
    *fd = -1;
#ifdef __linux__
    std::string ppm;
    auto error = runtime_.CaptureDreamcastFrame(request.runtime_instance, request.package_id,
        request.expected_generation, &ppm);
    if (!error.ok()) return Respond(request.protocol, error);
    const int image = memfd_create("fes-dreamcast-field", MFD_CLOEXEC | MFD_ALLOW_SEALING);
    if (image < 0 || ppm.empty() || pwrite(image, ppm.data(), ppm.size(), 0) != ssize_t(ppm.size()) ||
        fcntl(image, F_ADD_SEALS, F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK | F_SEAL_SEAL) < 0) {
        if (image >= 0) close(image);
        return Respond(request.protocol, {ErrorCode::io_failed, "could not seal Dreamcast field", "capture"});
    }
    *fd = image;
    return Respond(request.protocol, {});
#else
    return Respond(request.protocol, {ErrorCode::unsupported_target, "DE25 capture requires Linux", "capture"});
#endif
}

std::string Controller::GrantMenuWindow(const Request& request,int* fd)
{
 *fd=-1;
 MenuFrameReply reply;reply.kind=MenuFrameReply::Kind::granted;reply.generation=request.expected_generation;
 const auto error=runtime_.ShareMenuWindow(request.expected_generation,fd,&reply.blitter,&reply.blitter_minor,request.frame_mapping,&reply.frame_mapping);
 return Respond(request.protocol,error,nullptr,nullptr,error.ok()?&reply:nullptr);
}
std::string Controller::BeginMenuFrame(const Request& request,std::unique_ptr<MenuFrame>* frame)
{
 const auto error=runtime_.BeginMenuFrame(request.expected_generation,frame);
 MenuFrameReply reply;reply.kind=MenuFrameReply::Kind::prepared;reply.generation=request.expected_generation;
 if(error.ok()) {reply.slot=(*frame)->slot();reply.preparation=(*frame)->preparation();}
 return Respond(request.protocol,error,nullptr,nullptr,error.ok()?&reply:nullptr);
}
std::string Controller::CommitMenuFrame(const Request& request,MenuFrame& frame)
{
 Error error;MenuDisplayInfo info;
 if(request.menu_slot!=frame.slot())error={ErrorCode::invalid_request,"menu commit names another slot than its preparation","request"};
 frame.SetDraw(request.menu_draw);
 if(error.ok())error=runtime_.PresentMenuFrame(request.expected_generation,frame,&info);
 MenuFrameReply reply;reply.generation=request.expected_generation;reply.slot=frame.slot();
 reply.displayed_sequence=info.displayed_sequence;reply.underflows=info.underflows;
 reply.clean_us=info.clean_us;reply.blit_us=info.blit_us;reply.submit_us=info.submit_us;reply.scanout_wait_us=info.scanout_wait_us;
 return Respond(request.protocol,error,nullptr,nullptr,error.ok()?&reply:nullptr);
}

std::string Controller::InvalidRequest(const std::string& message)
{
	return Respond(1, {ErrorCode::invalid_request, message, "request"});
}

std::string Controller::Respond(std::int64_t protocol, const Error& result,
	const CorePackageInspection* inspection, const CoreData* data,const MenuFrameReply* frame,
	const MediaDataInspection* media, const NativeCaptureStatus* capture, const CpuHdmiStatus* cpu_hdmi,
	const HdmiPrShellStatus* hdmi_pr_shell, const FrameCaptureReply* frame_capture,
	const AudioCaptureReply* audio_capture, const std::vector<CoreOption>* core_options,
	const DisplayEdid* display_edid)
{
	Status observed = runtime_.status();
	if (!result.ok()) observed.error = result;
	return EncodeResponse(protocol, result.ok(), observed, version_, inspection, data, frame, media, capture, cpu_hdmi, hdmi_pr_shell, frame_capture, audio_capture, core_options, display_edid);
}

} // namespace daemon
} // namespace mister
