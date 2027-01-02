// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include <array>
#include <cstdint>
#include <future>
#ifdef MISTER_RUNTIME_TESTING
#include <functional>
#endif
#include <memory>
#include <string>
#include <utility>
#include <vector>

namespace mister {

enum class ErrorCode {
	none,
	invalid_request,
	unsupported_protocol,
	unknown_system,
	missing_media,
	busy,
	program_failed,
	core_mismatch,
	io_failed,
	idle_failed,
	save_failed,
	invalid_package,
	unsupported_target,
	unsupported_programming_profile,
	unsupported_abi,
	unsupported_interface,
	corrupt_data,
	incompatible_data,
	stale_revision,
};

enum class State {
	idle,
	starting,
	running_development,
	reboot_required,
};

enum class Execution { none, development };

struct Error {
	Error() = default;
	Error(ErrorCode code_value, std::string message_value,
		std::string phase_value = {}, std::string expected_value = {},
		std::string observed_value = {})
		: code(code_value), message(std::move(message_value)),
		  phase(std::move(phase_value)), expected(std::move(expected_value)),
		  observed(std::move(observed_value)) {}
	ErrorCode code = ErrorCode::none;
	std::string message;
	std::string phase;
	std::string expected;
	std::string observed;
	bool ok() const { return code == ErrorCode::none; }
};

struct LogRecord {
	std::string operation;
	std::string system;
	std::string core;
	std::string phase;
	Error error;
};

class LogSink {
public:
	virtual ~LogSink() {}
	virtual void Write(const LogRecord&) = 0;
};

struct CoreMetadata {
	std::string id;
	std::string name;
	std::string description;
	std::string version;
	std::string system;
};

struct CoreTarget {
	std::string platform;
	std::string device;
	std::string programming_profile;
};

struct CorePayload {
	std::string file;
	std::uint64_t size = 0;
	std::string sha256;
};

struct CoreRom {
	std::string id;
	std::string role;
	std::uint64_t source_size = 0;
	std::string file;
	std::uint64_t size = 0;
	std::string sha256;
};

struct CoreRomRequirement {
	std::string id;
	std::string role;
	std::uint64_t source_size = 0;
	std::uint64_t source_offset = 0;
};

struct CoreRomMap {
	std::string file;
	std::uint64_t size = 0;
	std::string sha256;
};

struct VersionedContract {
	std::string id;
	std::uint16_t major = 0;
	std::uint16_t minor = 0;
};

struct CoreInterface {
	std::string id;
	std::uint16_t major = 0;
	std::uint16_t minor = 0;
	bool required = false;
};

struct CoreBuild {
	std::string id;
	std::string repository;
	std::string revision;
	std::string recipe_sha256;
	std::string toolchain;
};

// Optional [source]: the licence of a core's compiled files, the repository
// and commit they were built from and, for a port, the upstream it follows.
struct CoreSource {
	std::string license;
	std::string repository;
	std::string revision;
	std::string upstream_repository;
	std::string upstream_revision;
	std::string notice;
};

struct CoreStaticExpansion {
	std::string file, sha256, control_build_id;
	std::uint64_t size = 0;
	std::uint32_t hardware_id = 0;
	std::string root_qdb_sha256, interface_sha256, clock_reset_sha256, pof0_hash;
};

struct CoreMediaSlot {
	std::string id;
	std::string kind;
	std::string transport;
	std::uint8_t target_index = 0;
	bool required = false;
	bool hot_swap = false;
	bool writable = false;
	std::vector<std::string> extensions;
	std::uint64_t min_bytes = 0;
	std::uint64_t max_bytes = 0;
	std::string format;
	std::string icon;
};

struct CoreMediaDeclaration {
	std::vector<CoreMediaSlot> slots;
};

struct CoreFirmwareFile {
	std::string role;
	std::uint8_t target_index = 0;
	std::vector<std::string> candidates;
	std::vector<std::uint64_t> sizes;
};

struct CoreFirmwareSlot {
	std::string id;
	bool required = false;
	std::string delivery;
	std::vector<std::string> when_extensions;
	bool region_keyed = false;
	std::vector<CoreFirmwareFile> files;
};

struct CoreFirmwareDeclaration {
	std::vector<CoreFirmwareSlot> slots;
};

struct CoreCpuSlot {
	std::string mode;
	std::string routine;
	std::vector<std::string> routines;
	std::uint32_t max_step_us = 0;
	std::string scanout_role;
};

struct CoreCpuBinary {
	std::string file;
	std::uint64_t size = 0;
	std::string sha256;
	std::uint64_t scratch_bytes = 0;
	std::uint64_t shared_bytes = 0;
	std::uint64_t jit_bytes = 0;
	std::vector<std::string> jit_exec_slots;
};

struct CoreCpuHpsWindowSlice {
	std::uint64_t offset = 0;
	std::uint64_t bytes = 0;
};

struct CoreCpuFpgaIrq {
	std::uint32_t line = 0;
	std::string target;
	std::string trigger;
	std::string mode;
};

struct CoreCpuFpgaCoupling {
	std::string mmio_aperture;
	bool burst_window = false;
	bool has_hps_window_slice = false;
	CoreCpuHpsWindowSlice hps_window_slice;
	std::uint64_t coherent_bytes = 0;
	std::vector<CoreCpuFpgaIrq> fpga_irqs;
};

struct CoreCpuSlots {
	bool has_perf1 = false;
	CoreCpuSlot perf1;
	bool has_perf0 = false;
	CoreCpuSlot perf0;
	bool has_eff0 = false;
	CoreCpuSlot eff0;
};

struct CoreCpuDeclaration {
	std::string abi;
	bool has_slots = false;
	CoreCpuSlots slots;
	bool has_binary = false;
	CoreCpuBinary binary;
	bool has_fpga_coupling = false;
	CoreCpuFpgaCoupling fpga_coupling;
};

struct ResolvedCoreCpuTopology {
	CoreCpuSlot perf1;
	CoreCpuSlot perf0;
	CoreCpuSlot eff0;

	bool FindRoutineSlot(const std::string& routine, std::string* slot_name) const;
	bool HasRoutine(const std::string& routine) const;
};

struct CoreDescriptor {
	std::uint16_t format = 0;
	CoreMetadata core;
	CoreTarget target;
	CorePayload payload;
	CoreRom rom;
	std::vector<CoreRomRequirement> roms;
	CoreRomMap rom_map;
	VersionedContract abi;
	std::vector<CoreInterface> interfaces;
	CoreBuild build;
	CoreStaticExpansion static_expansion;
	bool has_source = false;
	CoreSource source;
	bool has_media = false;
	CoreMediaDeclaration media;
	bool has_firmware = false;
	CoreFirmwareDeclaration firmware;
	bool has_cpu = false;
	CoreCpuDeclaration cpu;
};

inline bool CoreCpuSlotHasRoutine(const CoreCpuSlot& slot, const std::string& routine)
{
	if (slot.mode == "exclusive") return slot.routine == routine;
	if (slot.mode == "pipeline") {
		for (const auto& item : slot.routines) {
			if (item == routine) return true;
		}
	}
	return false;
}

inline CoreCpuSlot ResolveCoreCpuSlotWithDefaultStep(const CoreCpuSlot& slot)
{
	CoreCpuSlot out = slot;
	if (out.mode == "pipeline" && out.max_step_us == 0) out.max_step_us = 100;
	return out;
}

inline bool ResolvedCoreCpuTopology::FindRoutineSlot(const std::string& routine, std::string* slot_name) const
{
	if (CoreCpuSlotHasRoutine(perf1, routine)) {
		if (slot_name) *slot_name = "perf1";
		return true;
	}
	if (CoreCpuSlotHasRoutine(perf0, routine)) {
		if (slot_name) *slot_name = "perf0";
		return true;
	}
	if (CoreCpuSlotHasRoutine(eff0, routine)) {
		if (slot_name) *slot_name = "eff0";
		return true;
	}
	return false;
}

inline bool ResolvedCoreCpuTopology::HasRoutine(const std::string& routine) const
{
	return FindRoutineSlot(routine, nullptr);
}

inline ResolvedCoreCpuTopology ResolveCoreCpuTopology(const CoreDescriptor& descriptor)
{
	ResolvedCoreCpuTopology out;
	const bool has_slots = descriptor.has_cpu && descriptor.cpu.has_slots;
	if (has_slots && descriptor.cpu.slots.has_perf1) {
		out.perf1 = ResolveCoreCpuSlotWithDefaultStep(descriptor.cpu.slots.perf1);
	} else {
		out.perf1.mode = "exclusive";
		out.perf1.routine = "fes.routine.hdmi_scanout";
	}
	if (has_slots && descriptor.cpu.slots.has_eff0) {
		out.eff0 = ResolveCoreCpuSlotWithDefaultStep(descriptor.cpu.slots.eff0);
	} else {
		out.eff0.mode = "pipeline";
		out.eff0.routines = {"fes.routine.usb_input", "fes.routine.audio_fifo"};
		out.eff0.max_step_us = 100;
	}
	if (has_slots && descriptor.cpu.slots.has_perf0) {
		out.perf0 = ResolveCoreCpuSlotWithDefaultStep(descriptor.cpu.slots.perf0);
	} else if (CoreCpuSlotHasRoutine(out.perf1, "fes.routine.hdmi_scanout") ||
		CoreCpuSlotHasRoutine(out.eff0, "fes.routine.hdmi_scanout")) {
		out.perf0.mode = "exclusive";
		out.perf0.routine = "fes.routine.hdmi_helper";
	} else {
		out.perf0.mode = "off";
	}
	return out;
}

struct SupportedInterface {
	std::string id;
	std::uint16_t major = 0;
	std::uint16_t minor = 0;
};

struct SupportedABI {
	std::string id;
	std::uint16_t major = 0;
	std::uint16_t minor = 0;
	std::vector<SupportedInterface> interfaces;
};

struct MediaStreamCapability {
	SupportedInterface interface;
	std::uint32_t min_bytes = 0;
	std::uint32_t max_bytes = 0;
	std::uint32_t chunk_bytes = 0;
};

enum class MediaUnitState { empty, loading, ready };
struct MediaDataBinding {
    std::string game_id, base_media_id;
    std::uint8_t unit = 0;
    // A pc386 floppy (units 1 and 2) inserted write-protected: the core
    // refuses its writes and nothing is saved for it.
    bool write_protected = false;
};

// Explicit library disk delivered while a ROM-linked ST is still reset-held.
struct InitialComputerMedia {
    std::string path, data_root;
    std::uint32_t size = 0;
    MediaDataBinding binding;
};

// Optional read-only ATAPI CD-ROM image (.iso or .cue) staged for a launch.
struct Pc386CdImage {
    std::string path;
    std::string base_media_id;
    std::uint64_t size = 0;
    // The media-data root of the machine's save memory, for a package that
    // declares fes.fabric.de25-save-memory. Empty otherwise.
    std::string data_root;
};

// Optional MPU-401 General MIDI synthesizer settings for a pc386 launch.
// When enabled and soundfont_path is empty, the runtime auto-discovers a .sf2
// in /media/fat/fogcast/soundfonts (or $MISTER_RUNTIME_SOUNDFONT_DIR).
struct Pc386MidiConfig {
    bool enabled = true;
    std::string soundfont_path;
};

// Optional DE25 pc386 COM1 serial bridge configuration (fes.fabric.pc386-serial).
// mode: "off", "modem", "tcp_client", or "tcp_listen".
struct Pc386SerialConfig {
    std::string mode = "off";
    std::string remote;
    std::uint16_t listen_port = 0;
    bool turbo_baud = false;
};

// Optional DE25 pc386 paravirt Ethernet configuration (fes.fabric.pc386-net).
// mode: "off", "nat", "ipx_client", "ipx_server", or "udp_l2".
struct Pc386NetConfig {
    std::string mode = "off";
    std::string remote;
    std::uint16_t listen_port = 0;
    std::string mac;
};

// One removable-media unit of an active fes.computer generation. Limits and
// state come from the unit's live MediaInfo, not from its declaration.
struct MediaUnitCapability {
	std::uint8_t unit = 0;
	SupportedInterface interface;
	std::uint32_t min_bytes = 0;
	std::uint32_t max_bytes = 0;
	std::uint32_t chunk_bytes = 0;
	MediaUnitState state = MediaUnitState::empty;
	// Persistent bindings may exist without an in-session save operation.
	bool saveable = true;
    // Explicit library binding only; ordinary development insertion omits it.
    std::string persistence_mode = "volatile", game_id, base_media_id, revision = "absent";
};

// One setting of a running MiSTer core's own menu. id is its lowest status
// bit, value an index into values. A disabled one is shown greyed. A
// next_launch one shows the user's choice, which the running game does not have.
struct CoreOption {
	unsigned id = 0, value = 0;
	std::string page, label;
	std::vector<std::string> values;
	bool disabled = false, next_launch = false;
};

struct CoreOptionChange {
	unsigned id = 0, value = 0;
};

// Logical pad control and the name of the core button it drives.
using PadActions = std::vector<std::pair<std::string, std::string>>;

struct Capabilities {
	std::uint32_t rom_linking = 0;
	std::vector<std::string> programming_profiles;
	std::vector<SupportedABI> abis;
	std::vector<SupportedInterface> active_interfaces;
	// Empty interface ID means absent. This is observed active-session data,
	// not the compiled driver declaration registry above.
	MediaStreamCapability media_stream;
	// Observed units of the active fes.computer generation, ascending by unit.
	std::vector<MediaUnitCapability> media_units;
	PadActions pad_actions;
};

// fes.keyboard.hid 1.0: rows 0..7 hold Keyboard/Keypad usages 16r..16r+15,
// row 8 the eight modifier usages 0xe0..0xe7 in bits 0..7.
using KeyboardHidRows = std::array<std::uint16_t, 9>;

// One line a running core wrote to its console. overflow says the source
// dropped bytes before the line ended, so it is cut short.
struct ConsoleLine {
	std::string text;
	bool overflow = false;
};

struct ObservedIdentity {
	VersionedContract abi;
	std::string build_id;
};

struct CoreCompositionSlot {
	std::uint8_t slot = 0;
	std::string expansion_id;
};

struct CoreCompositionPart {
	std::string role, part_id;
};

// A single-socket composition names one expansion_id. A multi-slot
// composition instead lists one expansion per slot in ascending slot order.
struct CoreComposition {
	std::string id, package_id, expansion_id, shell_sha256, payload_sha256;
	std::uint64_t payload_size = 0;
	std::vector<CoreCompositionSlot> expansions;
	std::string layout;
	std::vector<CoreCompositionPart> parts;
};

struct CoreExpansionPath {
	std::uint8_t slot = 0;
	std::string path;
};

struct CorePartPath { std::string role, path; };

// Cold-start selection over two separate, unchanged vendor images. An empty
// expansion_id chooses the package's sealed default persona.
struct CoreStaticComposition {
	std::string id, package_id, expansion_id, base_sha256, persona_sha256, control_build_id;
	std::uint64_t base_size = 0, persona_size = 0;
	std::uint32_t hardware_id = 0;
};

struct CoreStaticCompositionRequest {
	std::string expansion_path;
	CoreStaticComposition composition;
};

struct CoreCompositionRequest {
	std::string expansion_path, payload_path;
	std::vector<CoreExpansionPath> expansions;
	std::vector<CorePartPath> parts;
	CoreComposition composition;
	bool has_static_selection = false;
	CoreStaticCompositionRequest static_selection;
};

struct CoreROMLink {
	std::string rom_id, map_sha256, source_sha256, programmed_sha256;
	std::uint64_t source_size = 0, programmed_size = 0;
};

struct CoreROMSource {
	std::string id, role, source_sha256;
	std::uint64_t source_size = 0;
};

struct CoreROMLinks {
	std::vector<CoreROMSource> sources;
	std::string map_sha256, programmed_sha256;
	std::uint64_t programmed_size = 0;
};

struct ActiveCorePackage {
	std::string package_id;
	CoreDescriptor descriptor;
	ObservedIdentity observed;
	CoreComposition composition;
	CoreROMLink rom_link;
	CoreROMLinks rom_links;
	CoreStaticComposition static_composition;
};

// fes.pc386.machine 1.0 settings, words 0..7 of its record.
struct Pc386MachineSettings {
	std::uint16_t preset = 0;
	std::uint16_t frequency = 0;
	std::uint16_t code_profile = 0;
	std::uint16_t turbo = 0;
	std::uint16_t sb_base = 0x220;
	std::uint16_t sb_irq = 7;
	std::uint16_t sb_dma = 1;
	std::uint16_t gameport = 0;
};

// fes.pcxt.machine 1.0 settings, words 0..1 of its record.
struct PcxtMachineSettings {
	std::uint16_t video_card = 0;
	std::uint16_t mono_tint = 0;
};

// fes.machine.model 1.0 settings, words 0..1 of its record. The core names the values.
struct MachineModelSettings {
	std::uint16_t model = 0;
	std::uint16_t memory = 0;
};

struct CoreData {
	std::string package_id;
	std::string core_id;
	VersionedContract layout;
	std::string mode = "volatile";
	std::string revision = "absent";
	std::uint16_t paddle_speed = 1;
	std::uint16_t best_rally = 0;
	// A per-game record (fes.computer) names its library game and keeps the
	// layout's words; a per-core Pong record leaves both empty.
	std::string game_id;
	std::vector<std::uint16_t> words;
};

// One saved media record's identity for inspection or discard: the namespace
// a library launch binds, named without loading a package.
struct MediaDataQuery {
	std::string data_root;
	std::string core_id;
	std::string game_id;
	std::string base_media_id;
	std::uint8_t unit = 0;
	// The streamed file's extension, lower case without its dot, or empty.
	std::string extension;
};

// What is saved for a MediaDataQuery. state is "absent", "present" or
// "corrupt"; revision is the digest of the record file, or "absent".
// changed is true for a present record whose image differs from the base
// image it was saved over: a disk saved at Stop without a write is present
// and unchanged.
struct MediaDataInspection {
	std::string state = "absent";
	std::string revision = "absent";
	std::uint64_t bytes = 0;
	bool changed = false;
};

// A fes.media.ata-disk launch: the staged immutable base image, the geometry
// its partition table was written with, optional BIOS CMOS 39h translation
// (0=none, 1=lba, 2=large, 3=rechs; DE25 paged ATA only), and the media-data
// root that holds its game's chunk delta.
struct AtaDiskImage {
	std::string path;
	std::uint64_t size = 0;
	std::string base_media_id;
	std::string data_root;
	std::uint16_t cylinders = 0;
	std::uint16_t heads = 0;
	std::uint16_t sectors_per_track = 0;
	std::uint8_t translation = 0;
};

// A next-launch settings change: Pong's paddle speed, or the settings of
// a library game's pc386, PC/XT or family machine.
struct CoreSettingsUpdate {
	std::uint16_t paddle_speed = 1;
	bool pc386 = false;
	Pc386MachineSettings machine;
	bool pcxt = false;
	PcxtMachineSettings pcxt_machine;
	bool model = false;
	MachineModelSettings machine_model;
};

struct CorePackageInspection {
	std::string package_id;
	CoreDescriptor descriptor;
	VersionedContract persistence_layout;
	bool compatible = false;
	Error compatibility_error;
};

struct MenuGeometry {
 std::uint32_t width=0,height=0,stride=0,frame_bytes=0,slot_bytes=0;
};
// A region of a menu frame, in pixels.
struct MenuRect {
 std::uint16_t x=0,y=0,w=0,h=0;
};
struct MenuDisplayInfo {
 MenuGeometry geometry;
 // Idle firmware scans XRGB (format 1). A session-display plane blends
 // premultiplied RGBA (format 2) and reports where the machine picture lands.
 std::uint16_t pixel_format=0;
 MenuRect picture;
 bool configured=false,enabled=false,pending=false,quiesced=false,faulted=false;
 std::uint8_t displayed_slot=0;
 std::uint32_t displayed_sequence=0,underflows=0;
 // Timing of the present that produced this info, for frame-time
 // diagnostics: writing back the client's pixels, the slot submit, and the
 // wait until scanout shows the new slot, and for a blitter frame the run
 // that drew it. Zero when not measured.
 std::uint32_t clean_us=0,blit_us=0,submit_us=0,scanout_wait_us=0;
};
// Whether scanout was found showing the frame the runtime has committed.
// Both halves of that comparison are read in the same breath by the health
// check, so it is the runtime's verdict and not something a client can
// reconstruct from a sample it received up to a second late.
// unknown is the honest answer whenever no measurement describes the frame
// now on the wire -- before the first health check of a programming, and
// after a present has moved the committed frame on. Only mismatched is a
// loss; unknown costs at most one more second before the next check
// re-establishes the verdict, and that is the direction to err in.
enum class MenuScanoutFrame : std::uint8_t { unknown=0, matching=1, mismatched=2 };
// The wire and log spelling of that verdict. One name for both, so a kit log
// line and a status reply never disagree about which verdict was published.
constexpr const char* MenuScanoutFrameName(MenuScanoutFrame frame)
{
 switch(frame) {
  case MenuScanoutFrame::matching: return "matching";
  case MenuScanoutFrame::mismatched: return "mismatched";
  case MenuScanoutFrame::unknown: break;
 }
 return "unknown";
}
// What the idle display and its HDMI transmitter actually report, re-read
// about once a second while the idle menu owns the screen. A confirmed
// present is not evidence that scanout is still running: everything here is
// measured after the fact, never cached from the present that set it up.
struct MenuDisplayLive {
 // read is true once a health check has read the display registers, and
 // link once the ADV7513 reads of that check also succeeded. Both false
 // means nothing was measured, not that the display is healthy.
 bool read=false,link=false;
 bool enabled=false,faulted=false,quiesced=false;
 // underflows_total is the hardware's absolute counter since this image was
 // programmed, not the per-present delta that MenuDisplayStatus::underflows
 // carries. The one-scanline per-present cap does not apply to it.
 // displayed_sequence is what the register read answered at that moment,
 // kept for the log and for diagnostics. It is a sample: a client that
 // compares it with the sequence its own present returned is comparing two
 // different instants, and after every present it is one behind until the
 // next check. scanout_frame is the comparison, made where both numbers are
 // read together.
 std::uint32_t displayed_sequence=0,underflows_total=0;
 MenuScanoutFrame scanout_frame=MenuScanoutFrame::unknown;
 // ADV7513 0x42 (HPD and Rx sense), 0x9e bit 4 (pixel PLL lock) and the
 // detected VIC from 0x3e>>2. A 720p60 link reports VIC 4.
 bool hot_plug=false,rx_sense=false,pll_lock=false;
 std::uint8_t vic=0;
 // recovery_abandoned says the runtime has stopped trying to recover the
 // loss this sample describes: either a reactivation already ran for this
 // reason and did not clear it, or the bounded reactivation budget is
 // spent. It is false on a healthy display, false while a transmitter loss
 // is still settling, and false while a loss is still eligible for a
 // reactivation. A check that cannot read the registers at all leaves the
 // verdict standing, because the latch behind it is still in force.
 // A client that sees it must not present to force recovery the runtime has
 // deliberately given up on. It must not pull a supervised readiness marker
 // down over it either: that marker drives process and bundle supervision,
 // so withdrawing it stops and restarts the kit's software group every few
 // minutes, and each restart reprograms the same dead display -- the
 // reprogram loop this whole policy exists to avoid. The kit log names the
 // loss; the picture stays gone until the hardware changes.
 bool recovery_abandoned=false;
};
struct MenuDisplayStatus {
 bool available=false;
 // A running-core plane binds both its independent display generation and
 // the gameplay generation. Idle MENU status omits these fields on the wire.
 bool session=false;
 std::uint64_t core_generation=0;
 std::string package_id;
 std::uint64_t generation=0;
 MenuGeometry geometry;
 // Session planes only: the machine picture inside the launcher frame, and
 // whether the launcher holds input. A shown plane may leave input with the
 // machine, as a surround does.
 MenuRect picture;
 bool launcher_focus=false;
 // The pad button that ends an arcade game's own pause, empty when it runs.
 std::string paused;
 std::uint32_t displayed_sequence=0,underflows=0;
 // The grant also covers the blitter's command lists and texture heap, and
 // blitter_minor is the menu-blitter minor the firmware declares, which says
 // which ops it runs. Reported in the grant, not in status.
 bool blitter=false;
 // The peer must close its descriptor and unmap before committing each frame.
 // Allocation-backed adapters use this to permit recovery before the reply.
 bool frame_mapping=false;
 std::uint16_t blitter_minor=0;
 // A list frame has run on this blitter grant. The grant takes CPU frames
 // until then and only lists after. Not reported.
 bool blitted=false;
 // The last idle health check's live reads. Session planes never carry it.
 MenuDisplayLive live;
 Error error;
};
constexpr std::size_t kMenuWrittenMaxRects=16;
// Window bytes the client wrote, by window offset.
struct MenuSpan {
 std::uint32_t offset=0,bytes=0;
};
constexpr std::size_t kMenuUploadedMaxSpans=16;
// What a frame drew into its slot. A CPU frame names the regions it wrote
// (empty: the whole frame). A blitter frame names count commands from first
// in the list region, and the heap bytes it uploaded since its last frame.
struct MenuDraw {
 std::vector<MenuRect> written;
 bool blit=false;
 std::uint32_t first=0,count=0;
 std::vector<MenuSpan> uploaded;
};
class Runtime;
// One outstanding menu preparation: the client draws into slot of the
// granted window, then commits that slot and what it drew. Preparations on a
// generation count from 1, so a client whose last preparation was n knows
// another peer could have written the shared heap when this one is not n+1.
class MenuFrame final {
public:
 MenuFrame()=default;
 MenuFrame(const MenuFrame&)=delete;
 MenuFrame& operator=(const MenuFrame&)=delete;
 std::uint8_t slot() const {return slot_;}
 std::uint64_t preparation() const {return preparation_count_;}
 void SetDraw(MenuDraw draw) {draw_=std::move(draw);}
private:
 friend class Runtime;
 std::shared_ptr<void> preparation_;
 std::uint64_t generation_=0,preparation_count_=0;
 std::uint8_t slot_=0;
 MenuDraw draw_;
};

struct Status {
 // Unique to this Runtime authority; empty means its identity is unavailable.
 std::string runtime_instance;
 MenuDisplayStatus menu_display;
	State state = State::starting;
	Execution execution = Execution::none;
	std::string system;
	std::string core;
	std::string package_id;
	std::string declared_core;
	Capabilities capabilities;
	ActiveCorePackage active_package;
	CoreData core_data;
	std::uint64_t generation = 0;
	Error error;
};

// The widest controller snapshot any port takes: Up, Down, Left, Right, A, B,
// Select, Start, X, Y, L, R from bit 0. A core's contract may take fewer.
constexpr std::uint16_t kControllerButtonMask = 0xfff;
// fes.gamepad.analog 1.0: a snapshot with sticks. It adds L2, R2, L3 and R3
// from bit 12 and four axes: left X, left Y, right X, right Y, each from
// -kControllerAxisMaximum to kControllerAxisMaximum, right and down positive.
constexpr std::uint16_t kControllerAnalogButtonMask = 0xffff;
constexpr std::size_t kControllerAxisCount = 4;
constexpr std::int16_t kControllerAxisMaximum = 32767;
using ControllerAxes = std::array<std::int16_t, kControllerAxisCount>;

struct InputRecipe {
	std::uint8_t player_count = 0;
	std::uint16_t player_command = 0;
	std::uint16_t up = 0, down = 0, left = 0, right = 0;
	std::uint16_t a = 0, b = 0, c = 0, start = 0;
	std::uint16_t x = 0, y = 0, l = 0, r = 0, select = 0;
	bool analog_stick = false;
};

struct HardwareResult {
	Error error;
	bool mutation_attempted = false;
	std::string observed_core;
	// A failed execution release may have run the newly bound library disk.
	// Failure cleanup must save it or retain that owner without idle programming.
	bool bound_media_may_have_run = false;
};

struct HardwareFault {
	std::uint64_t generation = 0;
	Error error;
};

struct CorePackageInfo {
	std::string package_id;
	std::string declared_core;
	std::string system;
	CoreDescriptor descriptor;
};

class AdmittedCorePackage {
public:
	virtual ~AdmittedCorePackage() {}
	const CorePackageInfo& info() const { return info_; }
	virtual CoreComposition composition() const { return {}; }
	virtual CoreStaticComposition static_composition() const { return {}; }
	virtual const std::vector<std::uint8_t>& appcore_elf_bytes() const {
		static const std::vector<std::uint8_t> kEmpty;
		return kEmpty;
	}

protected:
	explicit AdmittedCorePackage(CorePackageInfo info)
		: info_(std::move(info)) {}

private:
	CorePackageInfo info_;
};

class HardwareFaultSink {
public:
	virtual ~HardwareFaultSink() = default;
	virtual void ReportHardwareFault(HardwareFault fault) = 0;
};

enum class FrameCaptureSource { auto_select, raw, display };

// Contiguous 48 kHz stereo s16le blocks of one source, copied from the
// non-blocking audio tap. The capture follows the previous one without a gap
// when its first_sequence is the previous sequence + 1.
struct CapturedAudioChunk {
	Error error;
	std::string source;          // "pcm1", "pcm2", "fpga_fifo", "silence"
	std::uint32_t sample_rate = 48000;
	std::uint16_t channels = 2;
	std::uint32_t frames = 0;    // stereo frames in pcm
	std::uint32_t first_sequence = 0; // first tap block in pcm
	std::uint32_t sequence = 0;       // last tap block in pcm
	std::uint64_t monotonic_ns = 0;   // when the first block was captured
	std::string pcm;             // frames * channels * 2 bytes, little-endian
};

// Single raw, display, or idle MENU frame copied out as packed RGB24.
struct CapturedFrame {
	Error error;
	std::string source;         // "raw", "display", or "menu"
	std::string capture_format; // "fvc1", "fv56", "fvi1", "fv24", "fvd1", or "bgrx8888"
	std::uint32_t width = 0;
	std::uint32_t height = 0;
	std::uint32_t stride = 0;   // width * 3 (packed rgb24)
	std::uint32_t sequence = 0;
	std::uint64_t monotonic_ns = 0;
	std::string rgb24;          // width * height * 3 bytes
};

// Single guest field copied by the running disc worker. Never a live mapping.
struct DreamcastFrame {
    Error error;
    std::string ppm;
};

struct DreamcastLaunchFiles {
    std::string bios_path, gdi_path, flash_path;
    // A staged library image already contains firmware and the complete TOC.
    std::string image_path{};
    bool no_disc() const { return gdi_path == "--no-disc"; }
};

struct NdsLaunchFiles {
    static bool ValidSaveBytes(std::uint32_t bytes)
    {
        return bytes == 512 || bytes == 8192 || bytes == 65536 || bytes == 262144 ||
               bytes == 524288 || bytes == 1048576;
    }

    std::string image_path;
    std::uint32_t save_bytes = 0;
    std::string firmware_path;
    std::string bios7_path;
    std::string bios9_path;
    std::string data_root;
    std::string game_id;
};

struct Model3LaunchFiles {
    std::string image_path;
    std::string data_root;
    std::string game_id;
};

enum class HdmiPrShellAction { status, start, switch_persona, stop_to_idle, shutdown };

struct HdmiPrShellRequest {
	HdmiPrShellAction action = HdmiPrShellAction::status;
	std::string bundle_path;
	std::string package_id;
	std::string persona;
	std::string firmware_path;
	bool requires_hps_window = false;
	std::string game_id;
	bool has_ata_disk = false;
	AtaDiskImage ata_disk;
};

struct HdmiPrShellStatus {
	bool supported = false;
	bool active = false;
	bool poisoned = false;
	bool scanout_active = false;
	bool window_open = false;
	bool core_running = false;
	std::uint32_t active_persona_id = 0;
	std::uint16_t observed_caps = 0;
	std::uint64_t hot_swap_count = 0;
	std::string build_id;
	std::string control_build_id;
	std::string package_id;
	std::string signature_key_id;
	std::string active_persona;
	std::string active_core_id;
	std::vector<std::string> personas;
	// Internal runtime metadata (omitted from wire serialization).
	bool has_active_descriptor = false;
	CoreDescriptor active_descriptor;
};

// The first two EDID blocks, unchecked; the bytes are zero unless complete.
struct DisplayEdid {
 enum class Result { reading, complete, none, no_acknowledge };
 Result result = Result::reading;
 std::array<std::uint8_t, 256> bytes{};
};

class Hardware {
public:
	virtual ~Hardware() {}
	virtual void SetFaultSink(HardwareFaultSink*) = 0;
	virtual HardwareResult LoadIdle() = 0;
 virtual HardwareResult ConfigureMenuPackage(const std::string&,const std::string&) {
  return {{ErrorCode::unsupported_interface,"menu display unavailable"},false,""};
 }
 virtual MenuDisplayStatus menu_display() const {return {};}
 // Re-reads the live idle display and its HDMI transmitter, at most about
 // once a second, and records what they report in menu_display().live.
 // A non-ok result is positive evidence that the idle menu is no longer
 // being scanned out, and the caller reprograms it through LoadIdle. The
 // implementation spends the bounded reactivation budget before reporting
 // one, so an exhausted budget reports ok and leaves the display alone.
 virtual Error CheckIdleDisplayHealth() {return {};}
 // Whether CheckIdleDisplayHealth would read anything if called now. It
 // takes no bus and no deadline, so the runtime can test it before claiming
 // the mutation fence and refusing a menu frame for a read it would skip.
 // Hardware that measures nothing answers false and is never fenced.
 virtual bool IdleDisplayHealthDue() const {return false;}
 virtual Error SetSessionDisplay(bool,bool) {
  return {ErrorCode::unsupported_interface,"session display unavailable","menu"};
 }
 // A new descriptor, owned by the caller, for the grant of both menu slots
 // and, with a blitter, its lists and heap.
 // Internal capture setup, never exported through the daemon API. The caller
 // owns the returned descriptor; it is for the trusted installed reader only.
 virtual Error DuplicateNativeCaptureWindow(int*) = 0;
 // Returns a caller-owned duplicate of the active held-granted coherent arena
 // FD (or *out == -1 when no coherent arena is active).
 virtual Error DuplicateCoherentArenaFd(int* out) {
  if (out) *out = -1;
  return {};
 }
 virtual Error ShareMenuWindow(int*) {
  return {ErrorCode::unsupported_interface,"menu display unavailable"};
 }
 // Copies the currently displayed idle DE25 MENU slot into packed RGB24.
 virtual Error CaptureMenuFrame(CapturedFrame* result) {
  (void)result;
  return {ErrorCode::unsupported_target,"idle MENU frame capture unavailable","capture"};
 }
 // The slot scanout is not showing, which the next frame is drawn into.
 virtual Error MenuBackSlot(std::uint8_t*) const {
  return {ErrorCode::unsupported_interface,"menu display unavailable"};
 }
 // Writes back what the client wrote for the fabric, runs the blitter for a
 // blitter frame, then shows slot.
 virtual Error PresentMenuSlot(std::uint8_t,const MenuDraw&,MenuDisplayInfo*) {
  return {ErrorCode::unsupported_interface,"menu display unavailable"};
 }
 // Direct-slot presentation paced at `poll_us` microseconds for CPU-driven
 // scanout loops, polling scanout completion without per-poll GP mailbox reads.
 virtual Error PresentMenuSlotPaced(std::uint8_t slot,std::uint32_t,MenuDisplayInfo* output) {
  return PresentMenuSlot(slot,MenuDraw{},output);
 }
 // Reads scanout registers directly (sequence, underflows, fault flags) without
 // a GP mailbox round trip, for periodic beam-raced health/underflow monitoring.
 virtual Error PollMenuScanout(MenuDisplayInfo* output) {
  (void)output;
  return {ErrorCode::unsupported_interface,"menu display unavailable"};
 }
 // Notifies the FPGA core whether the CPU HDMI path owns scanout so it can
 // suppress presenter DDR fetches without blanking Tenfoot/overlay frames.
 virtual Error SetCpuHdmiPresenterSuppressed(bool suppressed) {
  (void)suppressed;
  return {};
 }
 // Selects packed 960x720 active-box DDR scanout fetches (crop_960=1) instead
 // of full 1280x720 fetches when supported by the FPGA session display.
 virtual Error SetCpuHdmiScanoutCrop(bool crop_960) {
  (void)crop_960;
  return {ErrorCode::unsupported_interface, "CPU HDMI scanout crop unsupported", "menu"};
 }
 // The pad button that ends the active arcade game's pause ("a", "l",
 // "start"), or empty while it is not paused. Any thread may ask.
 virtual std::string PausedButton() const { return {}; }
 virtual PadActions GamepadActions() const { return {}; }
 // The picture shape the active core asks for, as upstream's VIDEO_ARX and
 // VIDEO_ARY (fes.mister-shell 1.8). Unsupported for a core that has none.
 virtual Error CpuHdmiPictureShape(std::uint16_t* arx, std::uint16_t* ary, std::uint8_t* rotation) {
  (void)arx;
  (void)ary;
  (void)rotation;
  return {ErrorCode::unsupported_interface, "picture shape unavailable", "menu"};
 }
 // Remembers the HDMI refresh rate (50 or 60 Hz) and applies it to this and
 // every later core. unsupported_interface: what is loaded now outputs 60 Hz
 // only; a later core that offers the rate still gets it.
 virtual Error SetDisplayRefresh(std::uint32_t hz) {
  if (hz == 60u) return {};
  return {ErrorCode::unsupported_interface, "HDMI output is fixed at 60 Hz", "menu"};
 }
 // The refresh rate the 720p raster was last given.
 virtual std::uint32_t DisplayRefreshHz() const { return 60u; }
 // The display's EDID as the loaded design last read it. unsupported_interface:
 // what is loaded now does not read it, which says nothing about the display.
 virtual Error ReadDisplayEdid(DisplayEdid*) {
  return {ErrorCode::unsupported_interface, "the display's EDID is not readable now", "menu"};
 }
 virtual Error PlayMenuAudio(const std::int16_t* pcm48k_stereo, std::size_t frames) {
  (void)pcm48k_stereo;
  (void)frames;
  return {ErrorCode::unsupported_interface, "menu audio unavailable", "menu"};
 }
 enum class AudioCaptureFifoRead {
  unavailable,
  busy,
  ok,
  overflowed,
 };
 // Non-blocking drain of up to `max_frames` 48 kHz stereo s16le frames from
 // the DE25 FPGA audio capture FIFO (magic 0x4143 at bridge offset 0x28/0x2c).
 // Returns `ok` when the capture FIFO is present and healthy (even if 0 frames
 // were currently queued), `busy` when the shell mutex is temporarily contended
 // (callers preserve attachment and buffered samples and retry), `overflowed`
 // when samples were lost after the returned frames because the FIFO filled, or
 // `unavailable` when no capture FIFO is available.
 virtual AudioCaptureFifoRead ReadAudioCaptureFifo(std::int16_t* stereo_out, std::size_t max_frames,
  std::size_t* frames_read, bool clear_first = false) {
  (void)stereo_out; (void)max_frames; (void)clear_first;
  if (frames_read) *frames_read = 0;
  return AudioCaptureFifoRead::unavailable;
 }
	virtual bool HasPersistentCartridge() const { return false; }
	virtual Error FlushSave() { return {}; }
	// Fault retirement revokes asynchronous input before capturing bound media.
	virtual Error FlushFaultSave() { return FlushSave(); }
	// FlushSave may stop input before a persistence failure. RestoreInput
	// re-establishes the still-active generation after that proven pre-mutation
	// failure.
	virtual Error RestoreInput(std::uint64_t) { return {}; }
	virtual Error AdmitCoreComposition(const std::string&, const std::string&,
		const CoreCompositionRequest&, std::unique_ptr<AdmittedCorePackage>*)
	{
		return {ErrorCode::unsupported_protocol, "core composition loading is unavailable"};
	}
	virtual Error AdmitCorePackage(const std::string&, const std::string&,
		std::unique_ptr<AdmittedCorePackage>*)
	{
		return {ErrorCode::unsupported_protocol,
			"core package loading is unavailable"};
	}
	virtual Error InspectCorePackage(const std::string&, const std::string&,
		CorePackageInspection*)
	{
		return {ErrorCode::unsupported_protocol,
			"core package inspection is unavailable"};
	}
	// The game ID keys a per-game record; it is empty for per-core data.
	virtual Error PrepareCoreData(AdmittedCorePackage*, const std::string&, const std::string&, CoreData*)
	{
		return {ErrorCode::unsupported_interface, "core data unavailable"};
	}
	virtual Error RefreshCoreData(AdmittedCorePackage*, CoreData*)
	{
		return {};
	}
	// Binds the game's ATA disk: opens the image and its delta namespace and
	// reads the manifest, before programming.
	virtual Error PrepareAtaDisk(AdmittedCorePackage*, const std::string&, const AtaDiskImage&)
	{ return {ErrorCode::unsupported_interface, "ATA disk unavailable", "admission"}; }
	// pc386's launch disks for A: (unit 1) and B: (unit 2): checked here,
	// inserted while the machine is held so the BIOS boots from A:.
	virtual Error PreparePc386Floppies(AdmittedCorePackage*, const std::vector<InitialComputerMedia>&)
	{ return {ErrorCode::unsupported_interface, "pc386 floppy drives unavailable", "admission"}; }
	// Optional pc386 ATAPI CD-ROM launch disc (unit 3), attached while held.
	virtual Error PreparePc386Cd(AdmittedCorePackage*, const std::string&, const Pc386CdImage&)
	{ return {ErrorCode::unsupported_interface, "pc386 ATAPI CD-ROM unavailable", "admission"}; }
	// Optional pc386 MPU-401 General MIDI synth configuration.
	virtual Error PreparePc386Midi(AdmittedCorePackage*, const Pc386MidiConfig&)
	{ return {ErrorCode::unsupported_interface, "pc386 MIDI unavailable", "admission"}; }
	// Optional DE25 pc386 COM1 serial bridge configuration.
	virtual Error PreparePc386Serial(AdmittedCorePackage*, const Pc386SerialConfig&)
	{ return {ErrorCode::unsupported_interface, "pc386 serial is unavailable", "admission"}; }
	// Optional DE25 pc386 paravirt Ethernet configuration.
	virtual Error PreparePc386Net(AdmittedCorePackage*, const Pc386NetConfig&)
	{ return {ErrorCode::unsupported_interface, "pc386 net is unavailable", "admission"}; }
    virtual Error QueueDreamcastFrame(std::future<DreamcastFrame>*)
    { return {ErrorCode::unsupported_interface, "Dreamcast framebuffer unavailable", "capture"}; }
    virtual Error PrepareDreamcast(AdmittedCorePackage*, const DreamcastLaunchFiles&)
    { return {ErrorCode::unsupported_interface, "Dreamcast media unavailable", "admission"}; }
    virtual Error PrepareNds(AdmittedCorePackage*, const NdsLaunchFiles&)
    { return {ErrorCode::unsupported_interface, "DS loader unavailable", "admission"}; }
    virtual Error PrepareModel3(AdmittedCorePackage*, const Model3LaunchFiles&)
    { return {ErrorCode::unsupported_interface, "Model 3 loader unavailable", "admission"}; }
	virtual Error PrepareInitialComputerMedia(AdmittedCorePackage*, const InitialComputerMedia&)
	{ return {ErrorCode::unsupported_interface, "initial computer media unavailable", "admission"}; }
	virtual Error RefreshInitialComputerMedia(AdmittedCorePackage*)
	{ return {ErrorCode::unsupported_interface, "initial computer media unavailable", "admission"}; }
	virtual Error AttachProgrammedBitstream(AdmittedCorePackage*, const std::string&,
		const std::string&)
	{
		return {ErrorCode::unsupported_protocol, "programmed bitstream is unavailable"};
	}
	virtual Error AttachROMBitstream(AdmittedCorePackage*, const std::string&, const CoreROMLink&)
	{ return {ErrorCode::unsupported_protocol, "ROM linking is unavailable"}; }
	// A format-3 package whose payload is not patched: the firmware source file
	// itself, uploaded while the core is held. The link's programmed identity
	// is the package payload's.
	virtual Error AttachFirmwareSource(AdmittedCorePackage*, const std::string&, const CoreROMLink&)
	{ return {ErrorCode::unsupported_protocol, "launch-time firmware upload is unavailable"}; }
	virtual Error AttachROMsBitstream(AdmittedCorePackage*, const std::string&, const CoreROMLinks&)
	{ return {ErrorCode::unsupported_protocol, "two-source ROM linking is unavailable"}; }
	virtual Error RecheckProgrammedBitstream(AdmittedCorePackage*) { return {}; }
	virtual Error InspectCoreData(const std::string&, const std::string&, const std::string&,
		const std::string&, CoreData*)
	{
		return {ErrorCode::unsupported_interface, "core data unavailable"};
	}
	virtual Error UpdateCoreSettings(const std::string&, const std::string&, const std::string&,
		const std::string&, const std::string&, const CoreSettingsUpdate&, CoreData*)
	{
		return {ErrorCode::unsupported_interface, "core data unavailable"};
	}
	virtual Error InspectMediaData(const MediaDataQuery&, MediaDataInspection*)
	{
		return {ErrorCode::unsupported_interface, "media data unavailable"};
	}
	virtual Error DiscardMediaData(const MediaDataQuery&, const std::string&, MediaDataInspection*)
	{
		return {ErrorCode::unsupported_interface, "media data unavailable"};
	}
	virtual Error ExportMediaData(const MediaDataQuery&, const std::string&, const std::string&,
		MediaDataInspection*)
	{
		return {ErrorCode::unsupported_interface, "media data unavailable"};
	}
	virtual Capabilities capabilities() const { return {}; }
	virtual HardwareResult LoadCore(std::unique_ptr<AdmittedCorePackage>,
		std::uint64_t)
	{
		return {{ErrorCode::unsupported_protocol,
			"core package loading is unavailable"}, false, ""};
	}
	virtual HardwareResult LoadContainedDevelopmentRBF(const std::string&,
		std::uint64_t)
	{
		return {{ErrorCode::unsupported_programming_profile,
			"contained development loading is unavailable", "compatibility"},
			false, ""};
	}
	virtual Error SetController(std::uint8_t, std::uint16_t, std::uint16_t)
	{
		return {ErrorCode::unsupported_interface, "controller ports are unavailable", "input"};
	}
	// A snapshot with sticks, for a core that declares fes.gamepad.analog.
	virtual Error SetAnalogController(std::uint8_t, std::uint16_t, const ControllerAxes&)
	{
		return {ErrorCode::unsupported_interface, "analog controller ports are unavailable", "input"};
	}
	virtual Error SetComputerKeyboard(std::uint64_t)
	{
		return {ErrorCode::unsupported_interface,
			"computer keyboard is unavailable", "input"};
	}
	virtual Error LoadComputerMedia(const std::string&)
	{
		return {ErrorCode::unsupported_interface,
			"computer media is unavailable", "request"};
	}
	virtual Error LoadComputerMediaLive(const std::string&)
	{
		return {ErrorCode::unsupported_interface,
			"live computer media is unavailable", "request"};
	}
	virtual Error ClearComputerMedia()
	{
		return {ErrorCode::unsupported_interface,
			"clear computer media is unavailable", "request"};
	}
	virtual Error LoadComputerMediaStream(const std::string&, std::uint32_t, const MediaDataQuery& = {})
	{
		return {ErrorCode::unsupported_interface, "computer media stream is unavailable", "request"};
	}
	virtual Error SendMouseRelative(std::int16_t, std::int16_t, std::uint8_t)
	{
		return {ErrorCode::unsupported_interface, "relative mouse is unavailable", "input"};
	}
	// Native lower LCD coordinates, already mapped by the presenter.
	virtual Error SetNdsTouch(unsigned, unsigned, bool)
	{
		return {ErrorCode::unsupported_interface, "DS stylus is unavailable", "input"};
	}
	virtual Error SetKeyboardHid(const KeyboardHidRows&)
	{
		return {ErrorCode::unsupported_interface, "keyboard HID is unavailable", "input"};
	}
	// Whether the keyboard needs ServiceKeyboard steps after the last
	// SetKeyboardHid: a core that takes key events may refuse or drop some.
	virtual bool KeyboardPending() { return false; }
	// One such step. A failure is an input fault, as SetKeyboardHid's is.
	virtual Error ServiceKeyboard() { return {}; }
	// One step of the running core's console (a MiSTer core's UART_TXD
	// behind fes.mister-shell 1.2): the lines it has finished since the last
	// step. The runtime takes one every 20 ms while a core runs and nothing
	// else holds the hardware, and emits each line as an fpga core.uart
	// diagnostic event. A failure is reported as a hardware fault.
	virtual Error ServiceConsole(std::vector<ConsoleLine>*) { return {}; }
	virtual Error InsertComputerMedia(std::uint8_t, const std::string&, std::uint32_t)
	{
		return {ErrorCode::unsupported_interface, "computer media units are unavailable", "request"};
	}
    virtual Error InsertLibraryComputerMedia(std::uint8_t, const std::string&, std::uint32_t,
        const std::string&, const MediaDataBinding&) {
        return {ErrorCode::unsupported_interface, "library media persistence is unavailable"};
    }
	virtual Error EjectComputerMedia(std::uint8_t)
	{
		return {ErrorCode::unsupported_interface, "computer media units are unavailable", "request"};
	}
	// The settings a running MiSTer core shows now, and one choice in them.
	virtual Error CoreOptions(std::vector<CoreOption>*)
	{
		return {ErrorCode::unsupported_interface, "the running core has no settings", "request"};
	}
	virtual Error SetCoreOption(unsigned, unsigned)
	{
		return {ErrorCode::unsupported_interface, "the running core has no settings", "request"};
	}
	// Writes a completed BASIC SAVE image. An empty file means no SAVE is pending.
	virtual Error CaptureZx81Tape(const std::string&)
	{
		return {ErrorCode::unsupported_interface, "ZX81 tape capture is inactive", "request"};
	}
	virtual Error AcknowledgeZx81Tape()
	{
		return {ErrorCode::unsupported_interface, "ZX81 tape acknowledgement is inactive", "request"};
	}
	virtual Error GetHdmiPrShellStatus(HdmiPrShellStatus* output)
	{
		if (output) *output = {};
		return {};
	}
	virtual HardwareResult StartHdmiPrShell(const std::string& bundle_dir,
		const std::string& expected_package_id,
		std::uint64_t timeout_ms, HdmiPrShellStatus* output)
	{
		(void)bundle_dir;
		(void)expected_package_id;
		(void)timeout_ms;
		if (output) *output = {};
		return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell is unavailable", "admission"}, false, ""};
	}
	virtual HardwareResult SwitchHdmiPrShellPersona(const std::string& persona_or_core_id,
		bool requires_hps_window, std::uint64_t timeout_ms, HdmiPrShellStatus* output,
		std::uint64_t generation = 0, const std::string& firmware_path = "",
		const std::string& game_id = "", const AtaDiskImage* ata_disk = nullptr)
	{
		(void)persona_or_core_id;
		(void)requires_hps_window;
		(void)timeout_ms;
		(void)generation;
		(void)firmware_path;
		(void)game_id;
		(void)ata_disk;
		if (output) *output = {};
		return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell is unavailable", "admission"}, false, ""};
	}
	virtual HardwareResult StopHdmiPrShellToIdle(std::uint64_t timeout_ms, HdmiPrShellStatus* output)
	{
		(void)timeout_ms;
		if (output) *output = {};
		return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell is unavailable", "admission"}, false, ""};
	}
	virtual HardwareResult ShutdownHdmiPrShell(std::uint64_t timeout_ms, HdmiPrShellStatus* output)
	{
		(void)timeout_ms;
		if (output) *output = {};
		return {{ErrorCode::unsupported_target, "persistent HDMI+PR shell is unavailable", "admission"}, false, ""};
	}
};

enum class NativeCaptureAction { start, status, stop, abort };

struct NativeCaptureRequest {
	NativeCaptureAction action = NativeCaptureAction::status;
	std::string id, package_id, instance;
	std::uint64_t generation = 0;
	std::string address, ticket;
	std::uint16_t port = 0;
};

struct NativeCaptureStatus {
	std::string id, state, error;
};

enum class CpuHdmiAction { start, status, stop };
enum class CpuHdmiScaleMode { nearest, bilinear };
enum class CpuHdmiDeliveryMode { frame, stripe, beam };
enum class CpuHdmiCrtMode { none, scanlines, grille, shadow_mask, crt_full };

struct CpuHdmiRequest {
	CpuHdmiAction action = CpuHdmiAction::status;
	CpuHdmiScaleMode scale = CpuHdmiScaleMode::bilinear;
	CpuHdmiDeliveryMode mode = CpuHdmiDeliveryMode::frame;
	std::uint32_t stripes = 8;
	CpuHdmiCrtMode crt = CpuHdmiCrtMode::none;
	int cpu = -1;
	bool realtime = true;
	std::uint32_t poll_us = 100;
};

struct CpuHdmiStageStats {
	std::uint64_t calls = 0, total_ns = 0, min_ns = 0, max_ns = 0;
};

struct CpuHdmiStatus {
	std::string state = "idle";
	std::string error;
	CpuHdmiScaleMode scale = CpuHdmiScaleMode::bilinear;
	CpuHdmiDeliveryMode mode = CpuHdmiDeliveryMode::frame;
	std::uint32_t stripes = 0;
	CpuHdmiCrtMode crt = CpuHdmiCrtMode::none;
	int cpu = -1;
	bool realtime_active = false;
	bool hardware_stripe_progress = false;
	bool hardware_raster_beacon = false;
	std::uint32_t poll_us = 0, source_width = 0, source_height = 0;
	std::uint64_t wall_ns = 0;
	std::uint64_t frames_presented = 0, source_frames_observed = 0, source_frames_skipped = 0;
	std::uint64_t slot_races = 0, underflows = 0;
	std::uint64_t stripes_rendered = 0, beam_waits = 0;
	std::int32_t min_beam_margin_lines = 0;
	std::uint32_t last_source_sequence = 0, last_displayed_sequence = 0, last_raster_v = 0;
	CpuHdmiStageStats capture_wait, scale_write, publish, scanout_wait;
	CpuHdmiStageStats capture_to_publish, capture_to_displayed, frame_interval;
	CpuHdmiStageStats stripe_wait, beam_wait, stripe_to_scanout;
};

class CpuHdmiBackend;

class Runtime {
public:
	Runtime(Hardware&, LogSink&);
#ifdef MISTER_RUNTIME_TESTING
	// Deterministic identity/failure injection; absent from production builds.
	Runtime(Hardware&, LogSink&, const std::string& test_instance,
		const std::string& test_capture_reader = {});
	void SetCpuHdmiBackendFactory(std::function<std::unique_ptr<CpuHdmiBackend>()> factory);
	void ReadAppCoreInputForTest(bool* armed, std::uint32_t* chord_flags,
		std::uint32_t* pad0_buttons, std::array<std::uint8_t, 8>* kbd_hid) const;
#endif
	~Runtime();
	Runtime(const Runtime&) = delete;
	Runtime& operator=(const Runtime&) = delete;
	// A selected MENU is the initial idle image. Empty arguments use the
	// board's splash recipe; they never program a foreign splash before MENU.
	Error Start(const std::string& menu_directory = {}, const std::string& menu_package_id = {});
	Error NativeCapture(const NativeCaptureRequest& request, NativeCaptureStatus* result);
	Error CpuHdmi(const CpuHdmiRequest& request, CpuHdmiStatus* result);
	Error HdmiPrShell(const HdmiPrShellRequest& request, HdmiPrShellStatus* result);
 Error ConfigureMenuPackage(const std::string&,const std::string&);
 Error SetSessionDisplay(const std::string& expected_package_id,
  std::uint64_t expected_generation,bool visible,bool launcher_focus);
 // blitter reports whether the grant covers the blitter's lists and heap.
 Error ShareMenuWindow(std::uint64_t,int*,bool* blitter,std::uint16_t* blitter_minor,
  bool permit_frame_mapping=false,bool* frame_mapping=nullptr);
 Error BeginMenuFrame(std::uint64_t,std::unique_ptr<MenuFrame>*);
 Error PresentMenuFrame(std::uint64_t,MenuFrame&,MenuDisplayInfo*);
 Error PlayMenuAudio(const std::vector<std::int16_t>& pcm48k_stereo);
 Error SetDisplayRefresh(std::uint32_t hz);
 Error ReadDisplayEdid(DisplayEdid* result);
	Status status() const;
    Error CaptureFrame(FrameCaptureSource source, CapturedFrame* result);
    // Copies the next tap chunk after `after_seq` (0 = wait for the next live
    // chunk). Slow callers skip dropped history; the producer never blocks.
    Error CaptureAudio(std::uint32_t after_seq, CapturedAudioChunk* result);
    Error CaptureDreamcastFrame(const std::string& instance, const std::string& package_id,
        std::uint64_t generation, std::string* ppm);
    Error LoadDreamcastCore(const std::string& directory, const std::string& package_id,
        const DreamcastLaunchFiles&);
    Error LoadNdsCore(const std::string& directory, const std::string& package_id,
        const NdsLaunchFiles&);
    Error LoadModel3Core(const std::string& directory, const std::string& package_id,
        const Model3LaunchFiles&);
	Error LoadCore(const std::string& directory,
		const std::string& expected_package_id, const InitialComputerMedia* initial_media = nullptr);
	// The game ID keys a fes.computer package's per-game record.
	Error LoadLibraryCore(const std::string&, const std::string&, const std::string&,
		const std::string& game_id = "", const AtaDiskImage* disk = nullptr,
		const InitialComputerMedia* initial_media = nullptr,
		const std::vector<InitialComputerMedia>* floppies = nullptr,
		const Pc386CdImage* cd_image = nullptr,
		const Pc386MidiConfig* midi = nullptr,
		const Pc386SerialConfig* serial = nullptr,
		const Pc386NetConfig* net = nullptr);
	Error LoadComposedCore(const std::string&, const std::string&, const CoreCompositionRequest&);
	Error LoadInitializedCore(const std::string&, const std::string&, const std::string&, const std::string&);
	Error LoadInitializedLibraryCore(const std::string&, const std::string&, const std::string&,
		const std::string&, const std::string&);
	Error LoadInitializedComposedCore(const std::string&, const std::string&, const CoreCompositionRequest&,
		const std::string&, const std::string&);
	Error LoadROMCore(const std::string&, const std::string&, const std::string&, const CoreROMLink&, const InitialComputerMedia* = nullptr);
	// game_id keys the per-game record of a machine that keeps one.
	Error LoadROMLibraryCore(const std::string&, const std::string&, const std::string&, const std::string&, const CoreROMLink&, const InitialComputerMedia* = nullptr, const std::string& game_id = "");
	Error LoadROMComposedCore(const std::string&, const std::string&, const CoreCompositionRequest&,
		const std::string&, const CoreROMLink&, const InitialComputerMedia* = nullptr,
		const std::string& data_root = "", const std::string& game_id = "");
	// Launch-time firmware upload: `firmware_path` is the ROM source the link
	// identifies, not a linked bitstream. An empty data root is a plain load.
	Error LoadFirmwareCore(const std::string& directory, const std::string& package_id,
		const std::string& data_root, const std::string& firmware_path, const CoreROMLink&,
		const InitialComputerMedia* = nullptr, const std::string& game_id = "",
		const AtaDiskImage* disk = nullptr, const std::vector<InitialComputerMedia>* floppies = nullptr,
		const Pc386CdImage* cd_image = nullptr);
	Error LoadROMsCore(const std::string&, const std::string&, const std::string&, const CoreROMLinks&);
	Error LoadROMsLibraryCore(const std::string&, const std::string&, const std::string&, const std::string&, const CoreROMLinks&);
	Error LoadROMsComposedCore(const std::string&, const std::string&, const CoreCompositionRequest&, const std::string&, const CoreROMLinks&);
	Error InspectCoreData(const std::string&, const std::string&, const std::string&,
		const std::string& game_id, CoreData*);
	Error UpdateCoreSettings(const std::string&, const std::string&, const std::string&,
		const std::string& game_id, const std::string& revision, const CoreSettingsUpdate&, CoreData*);
	// A saved media record without loading its package. Discard needs an
	// idle runtime: a loaded core may hold the record bound.
	Error InspectMediaData(const MediaDataQuery&, MediaDataInspection*);
	Error DiscardMediaData(const MediaDataQuery&, const std::string& expected_revision,
		MediaDataInspection*);
	// Writes the saved image to a new file at path; the record is unchanged.
	Error ExportMediaData(const MediaDataQuery&, const std::string& expected_revision,
		const std::string& path, MediaDataInspection*);
	Error InspectCore(const std::string& directory,
		const std::string& expected_package_id, CorePackageInspection*);
	Error LoadContainedDevelopmentRBF(const std::string&);
	Error SetComputerKeyboard(const std::string& instance, const std::string& package_id, std::uint64_t generation,
		std::uint64_t matrix);
	Error SetController(const std::string& package_id, std::uint64_t generation,
		std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad);
	// The same with sticks (fes.gamepad.analog): buttons may hold bits 12-15.
	Error SetController(const std::string& package_id, std::uint64_t generation,
		std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad, const ControllerAxes& axes);
	// Launch-time hold-reset primary bind (optional package/generation when unbound).
	Error LoadComputerMedia(const std::string& path);
	Error LoadComputerMedia(const std::string& path, const std::string& expected_package_id,
		std::uint64_t expected_generation);
	// Mid-session mailbox fill without hold-reset soft-reboot.
	Error ReplaceLiveComputerMedia(const std::string& path,
		const std::string& expected_package_id, std::uint64_t expected_generation);
	Error ClearComputerMedia(const std::string& expected_package_id,
		std::uint64_t expected_generation);
	Error LoadComputerMediaStream(const std::string& path,
		const std::string& expected_package_id, std::uint64_t expected_generation,
		std::uint32_t size, const MediaDataQuery& cartridge = {});
	// Relative motion is transient; an unconfirmed delivery must not be retried.
	Error SendMouseRelative(const std::string& package_id, std::uint64_t generation,
		std::int16_t dx, std::int16_t dy, std::uint8_t buttons);
	// Absolute stylus snapshot on the physical 1280x720 HDMI surface.
	Error SetNdsTouch(const std::string& instance, const std::string& package_id,
		std::uint64_t generation, unsigned x, unsigned y, bool down);
	// fes.computer or a MiSTer port: complete HID snapshot. The driver clears all nine rows if
	// prior state is unknown, then applies releases before makes; a mixed row may
	// be written twice.
	Error SetKeyboardHid(const std::string& instance, const std::string& package_id, std::uint64_t generation,
		const KeyboardHidRows& rows);
	// fes.computer: live transfer into one declared media unit without holding
	// execution reset. A failed transfer ejects that unit once.
	Error InsertMedia(const std::string& path, const std::string& expected_package_id,
		std::uint64_t expected_generation, std::uint8_t unit, std::uint32_t size);
    Error SaveMedia(const std::string& expected_package_id, std::uint64_t expected_generation, std::uint8_t unit);
	Error CaptureZx81Tape(const std::string& path, const std::string& expected_package_id,
		std::uint64_t expected_generation);
	Error AcknowledgeZx81Tape(const std::string& expected_package_id,
		std::uint64_t expected_generation);
    Error InsertLibraryMedia(const std::string& path, const std::string& expected_package_id,
        std::uint64_t expected_generation, std::uint8_t unit, std::uint32_t size,
        const std::string& data_root, const MediaDataBinding&);
	// The settings the running MiSTer core shows, after making *change if any.
	Error CoreOptions(const std::string& expected_package_id, std::uint64_t expected_generation,
		const CoreOptionChange* change, std::vector<CoreOption>* options);
	Error EjectMedia(const std::string& expected_package_id,
		std::uint64_t expected_generation, std::uint8_t unit);
	Error Stop();
	Error StopDreamcast();
	// Programs idle again after reboot_required. Stop does not.
	Error RecoverIdle();
	// Re-reads the live idle display about once a second and reprograms the
	// idle menu, within its existing bounded budget, when scanout is gone.
	// Does nothing while a core session owns the display. Status requests
	// pace it, so no menu frame pays for the reads.
	Error CheckIdleDisplayHealth();

private:
	class Impl;
	std::unique_ptr<Impl> impl_;
};

const char* ErrorCodeName(ErrorCode);
const char* StateName(State);
const char* ExecutionName(Execution);
const char* MediaUnitStateName(MediaUnitState);

} // namespace mister
