// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/core_driver.hpp"
#include "native/keyboard_events.hpp"
#include "native/menu_display_channel.hpp"

#include <cstdint>
#include <ctime>
#include <mutex>
#include <vector>

namespace mister {
namespace native {

class Clock;
class Mmio;
class ComputerMediaSnapshot;
struct MachineRecord;

enum class FesGpTransport { de10_gp, de25_computer, de25_pr_bridge };

// A kit whose clock never synced counts from 1970. Any kit time before
// 2026-01-01 is taken as unsynced, and the clock then starts at noon that
// day, a Thursday: MS-DOS 6.22 boots 224 bytes smaller when the clock reads
// midnight (#1433).
constexpr int kWallClockSyncedFloorYear = 2026, kWallClockSyncedFloorMonth = 1,
	kWallClockSyncedFloorDay = 1, kWallClockSyncedFloorWeekday = 4,
	kWallClockSyncedFloorHour = 12;
inline bool WallClockSynced(const std::tm& local)
{
	const int year = local.tm_year + 1900;
	const int month = local.tm_mon + 1;
	return year > kWallClockSyncedFloorYear ||
		(year == kWallClockSyncedFloorYear &&
			(month > kWallClockSyncedFloorMonth ||
				(month == kWallClockSyncedFloorMonth && local.tm_mday >= kWallClockSyncedFloorDay)));
}
std::tm WallClockSyncedFloor();

struct MediaStreamInfo {
	std::uint32_t minimum = 0;
	std::uint32_t maximum = 0;
	std::uint16_t chunk_bytes = 0;
};

class FesGp final : public MenuDisplayChannel {
public:
	FesGp(Mmio&, Clock&, FesGpTransport = FesGpTransport::de10_gp);
	void BeginSession();
	bool Poisoned() override;
 Error WaitVideoReady(std::uint64_t deadline);
	// Sample a stable ACK, align the host toggle to it, and drop poison.
	// Does not issue a command. Failure leaves the mailbox poisoned.
	Error Realign(std::uint64_t absolute_deadline_ms);
	std::uint64_t NowMs() const;
	// Poll the runtime clock until `absolute_ms`. Equal samples are a coarse
	// millisecond clock: yield one wall millisecond and sample again. A clock
	// that stays flat for the whole wait, a clock that steps backwards, or a
	// deadline that arrives first returns an I/O error and issues no command.
	Error WaitUntilMs(std::uint64_t absolute_ms, std::uint64_t absolute_deadline_ms);
	Error Exchange(std::uint8_t opcode, std::uint8_t index,
		std::uint16_t argument, std::uint64_t absolute_deadline_ms,
		std::uint16_t* response) override;
	// Send up to 512 bytes of an image, two per word, word N under index N.
	// Each word goes once the one before is acknowledged, and the settled response
	// is read once for all, with the DE25 bridges' state and held command: the
	// image's CRC covers its bytes.
	Error SendBytes(std::uint8_t opcode, const std::uint8_t* bytes, std::size_t length,
		std::uint64_t absolute_deadline_ms);
	// Realign, then re-identify the same core.
	Error Recover(const CoreDescriptor&, std::uint64_t absolute_deadline_ms) override;
	Error Identify(const CoreDescriptor&, std::uint64_t absolute_deadline_ms,
		bool* safe_to_quiesce = nullptr, std::uint32_t* observed_capabilities = nullptr,
		std::uint64_t* observed_capabilities64 = nullptr);
	// Non-blocking, non-poisoning 48 kHz interleaved stereo signed-16 PCM burst
	// for the DE25 PR-shell MENU audio FIFO (0x1030c / 0x10308).
	Error PlayMenuAudio(const std::int16_t* pcm48k_stereo, std::size_t frames);

private:
	// Caller holds mutex_. Read only; never reissues the outstanding request.
	Error ReadSettledResponse(bool acknowledged, std::uint64_t deadline,
		std::uint32_t* response);
	Error ExchangeDe25(std::uint32_t fields, std::uint64_t deadline,
		std::uint16_t* response);
	Error ExchangeDe25PrBridge(std::uint32_t fields, std::uint64_t deadline,
		std::uint16_t* response);
	Mmio& mmio_;
	Clock& clock_;
	const FesGpTransport transport_;
	const std::uint32_t command_address_, response_address_;
	std::mutex mutex_;
	bool request_toggle_ = false;
	bool poisoned_ = false;
};

class FesGpCoreDriver final : public CoreDriver {
public:
	explicit FesGpCoreDriver(FesGp&);
 Error WaitVideoReady(std::uint64_t deadline) override;
 bool OwnsAudio() const override;
	void BeginSession() override;
	Error CaptureData(
		const CoreDriverContext&, std::uint64_t, std::vector<std::uint16_t>*) override;
	Error RestoreData(
		const CoreDriverContext&, const std::vector<std::uint16_t>&, std::uint64_t) override;
	Error ResumeData(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t,
		std::uint64_t) override;
	CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
	Error SetKeyboardMatrix(std::uint64_t matrix, std::uint64_t deadline);
	Error SetController(std::uint8_t port, std::uint16_t buttons,
		std::uint16_t keypad, std::uint64_t deadline);
	Error SetGamepadAnalog(std::uint8_t port, std::uint8_t axis,
		std::int16_t value, std::uint64_t deadline);
	// Launch-time primary bind: Quiesce (hold reset) → begin/data/commit → release.
	Error LoadMedia(const std::vector<std::uint8_t>& bytes, std::uint64_t deadline) override;
	// Mid-session replace: begin/data/commit while execution stays released.
	Error LoadMediaLive(const std::vector<std::uint8_t>& bytes, std::uint64_t deadline) override;
	// Mid-session eject: media begin with eject index and argument 0.
	// A core that rejects that index (error 2) is retried with control-index
	// begin and argument 0. Error 3 on that command is invalid argument:
	// sealed golden cores reject argument 0 and have no media_busy sample.
	// Clear waits until the runtime clock advances across the longest $0347
	// copy before a minimum-length begin, which is what drops readiness.
	// A repeated millisecond is not a stall. If the clock stays flat or the
	// wait does not fit in the deadline, the mailbox is left unchanged and
	// the result is busy. Execution stays released: reset would restart BASIC.
	Error ClearMedia(std::uint64_t deadline) override;
	Error StreamInfo(MediaStreamInfo*) const;
	Error LoadMediaStream(const ComputerMediaSnapshot&, Clock&, std::uint64_t deadline);
	Error AbortMediaStream(std::uint64_t deadline);
	// Word 7, and word 16 in bits 16..31 for a fes.computer 1.1 identity.
	std::uint32_t observed_capabilities() const { return observed_capabilities_; }
	// Full 64-bit capability mask for fes.core 2.0 (lower 32 bits for v1 ABIs).
	std::uint64_t observed_capabilities64() const { return observed_capabilities64_; }
	bool fes_core() const { return fes_core_; }
	bool OverlayCapable() const { return fes_core_overlay_; }
	bool BlitterCapable() const { return fes_core_blitter_; }
	bool HostAudioCapable() const { return fes_core_host_audio_; }
	std::uint16_t KeyboardMode() const { return fes_core_keyboard_mode_; }
	bool BlockCapable() const { return fes_core_block_; }
	bool PersistCapable() const { return fes_core_persist_ && persistence_verified_; }
	struct PersistLayout {
		std::uint16_t word_count = 0, tag = 0, major = 0, minor = 0;
	};
	PersistLayout persist_layout() const {
		return {data_.word_count, data_.tag, persist_major_, persist_minor_};
	}

	// fes.computer. Rows that equal the last acknowledged state are not
	// written; after Start every row is written once, in ascending order.
	Error SetKeyboardHid(const KeyboardHidRows& rows, std::uint64_t deadline) override;
	Error ServiceKeyboard(std::uint64_t deadline, bool* pending) override;
	Error SendMouseRelative(std::int16_t dx, std::int16_t dy, std::uint8_t buttons,
		std::uint64_t deadline);
	Error SendPointerRelative(std::uint8_t port, std::int16_t dx, std::int16_t dy,
		std::uint8_t buttons, std::uint64_t deadline);
	Error SendPointerAbsolute(std::uint8_t port, std::uint16_t x, std::uint16_t y,
		std::uint8_t buttons, std::uint64_t deadline);
	Error CaptureMedia(std::uint8_t unit, Clock&, std::uint64_t deadline, std::vector<unsigned char>*);
	Error CaptureZx81Tape(Clock&, std::uint64_t deadline, std::vector<unsigned char>*);
	Error AcknowledgeZx81Tape(std::uint64_t deadline);
	Error EnsureZx81TapeSaved(std::uint64_t deadline);
	// Verify a lost standard machine before abandonment, without fresh-media
	// discovery, adopting its session or acknowledging an unsaved snapshot.
	// A machine with a writable unit-0 medium (the ZX81 cassette, the ST
	// floppy) must have nothing unsaved; one without proves its identity only.
	Error EnsureRetainedComputerSaved(const CoreDescriptor&, std::uint64_t deadline);
	// fes.fabric.firmware-upload 1.0: the machine's firmware, sent while
	// execution is held. The endpoint names one exact image size and refuses
	// release until a CRC-matching image is committed. FirmwareInfo is read
	// first: a ready image is left alone and `uploaded` stays false. A failed
	// transfer is never replayed; the image stays loading and Start refuses.
	bool FirmwareUploadDeclared() const { return firmware_upload_; }
	Error UploadFirmware(const ComputerMediaSnapshot&, Clock&, std::uint64_t deadline,
		bool* uploaded = nullptr);
	Error ResumeMedia(std::uint8_t unit, std::uint64_t deadline);
	Error RefreshMediaState(std::uint8_t unit, std::uint64_t deadline);
	Error MarkMediaSaved(std::uint8_t unit, std::uint64_t deadline);
	bool MediaWriteCapable(std::uint8_t unit) const;
	bool TapeWriteCapable() const;
    bool MediaGeometryCapable(std::uint8_t unit) const;
    // fes.media.atari-st-floppy-tracks 1.0: unit 0 takes an image of raw tracks.
    bool MediaTracksCapable(std::uint8_t unit) const;
	bool home_computer() const { return home_computer_; }
	// fes.media.ata-disk 1.0 on unit 0. The image lives in the HPS DDR window;
	// the mailbox carries control, geometry, the CRC and the dirty map.
	struct AtaDiskInfo {
		std::uint32_t minimum = 0, maximum = 0;
		std::uint16_t chunk_sectors = 0, state = 0, flags = 0, epoch = 0;
	};
	bool AtaDiskCapable() const { return ata_disk_; }
	bool AtaDiskPagedCapable() const { return ata_disk_paged_; }
	std::uint32_t AtaDiskMaxBytes() const;
	Error ReadAtaDiskInfo(std::uint64_t deadline, AtaDiskInfo*);
	Error AtaDiskControl(std::uint16_t argument, std::uint64_t deadline);
	// DiskCommit words 0..7 and Commit, then DiskInfo until the core's CRC
	// pass ends: ready, or a CRC mismatch that leaves the unit loading.
	// Word 7 carries flags (0 on DE10; CMOS 39h translation bits 1:0 on DE25
	// paged ATA).
	Error CommitAtaDisk(std::uint32_t sectors, std::uint16_t cylinders, std::uint16_t heads,
		std::uint16_t sectors_per_track, std::uint32_t crc, std::uint64_t deadline,
		std::uint16_t flags = 0);
	// After Freeze: the ascending chunk indices of the dirty map.
	Error ReadAtaDirty(std::uint64_t deadline, std::vector<std::uint32_t>* chunks);
	// Generic fes.core block storage (opcodes 48..51).
	Error ReadBlockInfo(std::uint8_t unit, std::uint64_t deadline, AtaDiskInfo* info);
	Error BlockControl(std::uint8_t unit, std::uint16_t argument, std::uint64_t deadline);
	Error CommitBlock(std::uint8_t unit, std::uint32_t sectors, std::uint16_t cylinders,
		std::uint16_t heads, std::uint16_t sectors_per_track, std::uint32_t crc,
		std::uint16_t flags, std::uint64_t deadline);
	Error ReadBlockDirty(std::uint8_t unit, std::uint64_t deadline, std::vector<std::uint32_t>* chunks);
	// fes.media.pc-floppy 1.0: drives A: (unit 1) and B: (unit 2) beside the
	// ATA disk, on the same Disk operations, valid while execution runs.
	bool PcFloppyCapable() const { return pc_floppy_; }
	// fes.media.pc-floppy-adf 1.0: those drives hold ADF images, not PC disks.
	bool PcFloppyAdf() const { return pc_floppy_adf_; }
	// fes.media.pc-floppy-tracks 1.0: they take images of raw tracks too.
	bool PcFloppyTracks() const { return pc_floppy_tracks_; }
	Error FloppyControl(std::uint8_t unit, std::uint16_t argument, std::uint64_t deadline);
	// DiskCommit words unit*8+0..7 (word 7 write-protect) and Commit, then
	// DiskInfo until the core's CRC pass ends, as CommitAtaDisk.
	Error CommitFloppy(std::uint8_t unit, std::uint32_t sectors, std::uint16_t cylinders, std::uint16_t heads,
		std::uint16_t sectors_per_track, std::uint32_t crc, bool write_protected, std::uint64_t deadline);
	// DiskInfo field 6 of a floppy unit: bit 0 dirty, 1 frozen, 3 CRC error.
	Error ReadFloppyFlags(std::uint8_t unit, std::uint64_t deadline, std::uint16_t* flags);
	// fes.media.atapi-cd 1.0: secondary-IDE ATAPI CD-ROM (unit 3) serviced over
	// the HPS DDR window while execution runs.
	bool AtapiCdCapable() const { return atapi_cd_; }
	Error AtapiCdControl(std::uint16_t argument, std::uint64_t deadline);
	Error ReadAtapiCdInfo(std::uint64_t deadline, AtaDiskInfo* info);
	// fes.rtc.wall-clock 1.0: the four words of a local time, while held. A
	// time before kWallClockSyncedFloor is an unsynced kit clock and sends the
	// floor instead.
	bool WallClockCapable() const { return wall_clock_; }
	Error SetWallClock(const std::tm& local, std::uint64_t deadline);
	// fes.pc386.machine 1.0: the runtime zeroes the guest's memory at launch.
	bool Pc386MachineCapable() const { return pc386_machine_; }
	// Units of declared media interfaces with their last live MediaInfo state.
	const std::vector<MediaUnitCapability>& media_units() const override { return media_units_; }
	// Live transfer while execution stays released: MediaInfo, Begin, 512-byte
	// Chunk/Data, Commit, then MediaInfo must report ready. Any failure after the
	// first mailbox exchange ejects the unit once within `cleanup_ms`; an
	// ambiguous mutation is never repeated.
	Error InsertMedia(std::uint8_t unit, const ComputerMediaSnapshot&, Clock&,
		std::uint64_t deadline, std::uint32_t cleanup_ms) override;
	Error EjectMedia(std::uint8_t unit, std::uint64_t deadline) override;

private:
 bool fpga_video_=false;
	CoreDriverResult Gameplay(std::uint16_t, std::uint64_t);
	CoreDriverResult NeutralizeKeyboard(std::uint64_t deadline);
	Error NeutralizeControllers(std::uint64_t deadline);
	Error DataControl(std::uint16_t, std::uint64_t);
	bool ValidData(const std::vector<std::uint16_t>&) const;
	// The persistence opcodes and layout of the identified registry.
	struct DataLayout {
		std::uint8_t control, read, write, info;
		std::uint16_t word_count, tag;
		const char* layout;
	};
	DataLayout data_{};
	Error StreamCommand(std::uint8_t opcode, std::uint8_t index,
		std::uint16_t argument, std::uint64_t deadline);
	Error TransferMediaBlob(const std::vector<std::uint8_t>& bytes,
		std::uint64_t deadline, bool hold_reset);
	Error MediaBusyOrIo(const Error& error) const;
	Error RecoverPoisonedMediaLink(std::uint64_t deadline);
	struct LiveMediaInfo {
		std::uint32_t minimum = 0;
		std::uint32_t maximum = 0;
		std::uint16_t chunk_bytes = 0;
		std::uint16_t state = 0;
	};
	MediaUnitCapability* FindMediaUnit(std::uint8_t unit);
	Error ComputerCommand(std::uint8_t opcode, std::uint8_t index, std::uint16_t argument,
		std::uint64_t deadline, bool* mutation_started = nullptr,
		const char* phase = "input");
	Error ReadMediaInfo(std::uint8_t unit, std::uint64_t deadline, LiveMediaInfo*);
	Error ReadMediaState(std::uint8_t unit, std::uint64_t deadline, std::uint16_t* state);
	Error RecoverComputerMailbox(std::uint64_t deadline);
	Error CheckZx81SnapshotSaved(std::uint64_t deadline);
	// The unit-0 snapshot of a writable floppy: frozen and not dirty, or absent.
	Error CheckFloppySnapshotSaved(std::uint64_t deadline);
	struct FirmwareInfo {
		std::uint32_t bytes = 0, received = 0;
		std::uint16_t state = 0;
	};
	Error ReadFirmwareInfo(std::uint64_t deadline, FirmwareInfo*);
	Error TransferMediaUnit(MediaUnitCapability&, const ComputerMediaSnapshot&, Clock&,
		std::uint64_t deadline, bool* mutation_started);
	Error AbandonMediaUnit(MediaUnitCapability&, std::uint64_t deadline);
	FesGp& gp_;
	CoreDescriptor identified_{};
	bool have_identity_ = false;
	bool persistence_verified_ = false;
	bool reset_held_ = true;
	bool freeze_attempted_ = false;
	bool computer_ = false;
	bool media_ = false;
	bool application_ = false;
	bool gamepad_ = false;
	bool controller_ports_ = false;
	bool keypad_ports_ = false;
	std::uint32_t observed_capabilities_ = 0;
	std::uint64_t observed_capabilities64_ = 0;
	bool fes_core_ = false;
	bool fes_core_overlay_ = false;
	bool fes_core_blitter_ = false;
	bool fes_core_host_audio_ = false;
	bool fes_core_gamepad_ = false;
	bool fes_core_keypad_ = false;
	bool fes_core_pointer_ = false;
	bool fes_core_rom_load_ = false;
	bool fes_core_removable_ = false;
	bool fes_core_block_ = false;
	bool fes_core_persist_ = false;
	bool fes_core_wall_clock_ = false;
	std::uint16_t fes_core_keyboard_mode_ = 0;
	std::uint16_t persist_major_ = 0;
	std::uint16_t persist_minor_ = 0;
	std::array<std::uint16_t, 8> fes_core_video_info_{};
	std::array<std::uint16_t, 8> fes_core_unit_flags_{};
	MediaStreamInfo stream_info_;
	bool stream_verified_ = false;
	bool stream_pending_ = false;
	bool home_computer_ = false;
	bool keyboard_hid_ = false;
	// fes.keyboard.events in place of the rows: key state stays here.
	bool keyboard_events_ = false;
	KeyboardEvents key_events_;
	bool mouse_relative_ = false;
	bool floppy_write_ = false;
	bool pcxt_floppy_write_ = false;
	bool c64_disk_write_ = false;
	bool tape_write_ = false;
	bool wall_clock_ = false;
	bool pc386_machine_ = false;
	const MachineRecord* machine_record_ = nullptr;
	bool ata_disk_ = false;
	bool ata_disk_paged_ = false;
	bool pc_floppy_ = false;
	bool pc_floppy_adf_ = false;
	bool pc_floppy_tracks_ = false;
	bool st_floppy_tracks_ = false;
	bool atapi_cd_ = false;
	bool firmware_upload_ = false;
	// This session saw the endpoint report a ready image.
	bool firmware_ready_ = false;
	KeyboardHidRows hid_rows_{};
	bool hid_rows_known_ = false;
	std::vector<MediaUnitCapability> media_units_;
};

} // namespace native
} // namespace mister
