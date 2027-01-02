// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/core_driver.hpp"
#include "native/generated/fes_mister_shell.hpp"
#include "native/linux/mmio.hpp"
#include "native/linux/spi.hpp"
#include "native/menu_display_channel.hpp"
#include "native/mister_keyboard.hpp"
#include "native/mister_megacd.hpp"
#include "native/mister_pce_cd.hpp"
#include "native/mister_psx.hpp"
#include "native/mister_sd.hpp"

#include <array>
#include <atomic>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <vector>

namespace mister { namespace native {

constexpr std::uint32_t De25MisterShellCpuBase =
	0x20000000u + generated::FesMisterShellPeripheralOffset;

// fes.mister-shell 1.x's registers (packages/abi/fes_mister_shell.yaml), at
// the board's computer offset. Offsets are relative to the endpoint; only its
// read registers and its CONTROL, GPO and FAULT writes are legal.
class De25MisterShellMmio final : public Mmio {
public:
	explicit De25MisterShellMmio(Mmio& physical) : physical_(physical) {}
	Error Read32(std::uint32_t offset, std::uint32_t* value) override;
	Error Write32(std::uint32_t offset, std::uint32_t value) override;
private:
	Mmio& physical_;
};

// Main's GP exchange over the shell's GPO/GPI registers. Each GPO word
// crosses to the core whole; the shell refuses a write while the last one is
// in flight, so every write first waits for GPO_BUSY to clear.
class De25MisterShellSpi final : public Spi {
public:
	De25MisterShellSpi(Mmio& registers, Clock& clock) : mmio_(registers), clock_(clock) {}
	Error SynchronizeCore(std::uint64_t absolute_deadline_ms) override;
	Error Exchange(std::uint8_t target, const std::vector<std::uint16_t>& request,
		std::vector<std::uint16_t>* response, std::uint64_t absolute_deadline_ms) override;
	Error WriteSectorBurst(const std::vector<std::uint16_t>& request, std::uint64_t absolute_deadline_ms) override;
	// The image is a fes.mister-shell of the runtime's major, offering at
	// least the minor its package declares.
	Error Identify(std::uint16_t declared_minor, std::uint64_t absolute_deadline_ms);
	Error SetRun(bool run, std::uint64_t absolute_deadline_ms);
	Error WaitVideoReady(std::uint64_t absolute_deadline_ms);
	// Whether the core's hps_io file port is WIDE (16-bit words), as GPI
	// reports it once the core is selected.
	Error ReadWide(bool* wide, std::uint64_t absolute_deadline_ms);
	// The core's UART_TXD bytes the shell has received (1.2), oldest first,
	// at most max_bytes. overflow means a newer byte was dropped while the
	// FIFO was full, so the loss is after the bytes the FIFO kept. An image
	// older than 1.2 has no UART register and yields none.
	Error ReadUart(std::size_t max_bytes, std::string* bytes, bool* overflow);
	// The board SDRAM chips the image gives the core: 2 when STATUS says so
	// (1.7, SDRAM_TWO_CHIPS), else 1.
	Error SdramChips(unsigned* chips);
	bool HasPictureShape() const { return minor_ >= 8; }
	// The core's VIDEO_ARX and VIDEO_ARY (1.8) and the rotation it asks for (1.9,
	// 0 before: 1 clockwise, 2 anticlockwise, 3 upside down). An older image has
	// no ASPECT register and says it is unsupported.
	Error PictureShape(std::uint16_t* arx, std::uint16_t* ary, std::uint8_t* rotation);
	std::uint16_t minor() const { return minor_; }
	// Opens or closes the core's menu, as its OSD_STATUS sees it (1.12).
	bool HasOsd() const { return minor_ >= 12; }
	Error SetOsd(bool open, std::uint64_t absolute_deadline_ms);
	// Non-blocking drain of interleaved 48 kHz stereo signed-16 PCM frames
	// from the 1.10 0x4143 capture FIFO (0x38 / 0x3c). Images older than 1.10
	// return unavailable without touching those offsets. When the FIFO has
	// filled, the frames it kept come first, then it restarts: overflowed.
	Hardware::AudioCaptureFifoRead ReadAudioCaptureFifo(std::int16_t* stereo_out,
		std::size_t max_frames, std::size_t* frames_read, bool clear_first = false);
	std::uint64_t NowMs() const { return clock_.NowMs(); }
	bool WallTime(std::time_t* now, std::tm* local) const { return clock_.WallTime(now, local); }
private:
	Error WriteGpo(std::uint32_t, std::uint64_t deadline);
	Error Transfer(std::uint8_t target, const std::vector<std::uint16_t>& request,
		std::vector<std::uint16_t>* response, bool burst, std::uint64_t deadline);
	Error Burst(const std::uint16_t* words, std::size_t count, std::uint64_t deadline);
	Error Expired(std::uint64_t deadline) const;
	Mmio& mmio_;
	Clock& clock_;
	std::uint32_t gpo_ = 0;
	std::atomic<std::uint16_t> minor_{0};
};

// The session display's command channel: the shell's DISPLAY and REPLY
// registers, one display-plane command in flight at a time. A command that
// does not complete leaves the channel poisoned until it is seen idle again.
class De25MisterShellDisplay final : public MenuDisplayChannel {
public:
	De25MisterShellDisplay(Mmio& registers, Clock& clock) : mmio_(registers), clock_(clock) {}
	Error Exchange(std::uint8_t opcode, std::uint8_t index, std::uint16_t argument,
		std::uint64_t absolute_deadline_ms, std::uint16_t* response) override;
	bool Poisoned() override;
	Error Recover(const CoreDescriptor&, std::uint64_t absolute_deadline_ms) override;
	// A newly programmed shell has nothing in flight.
	void BeginSession();
private:
	Error ReadReply(std::uint32_t*);
	Mmio& mmio_;
	Clock& clock_;
	std::mutex mutex_;
	bool poisoned_ = false;
};

// The first word of a configuration string read over user I/O 0x14 is the
// command's own echo; each following word holds one byte. A string ends at
// its first zero byte.
std::string MisterConfigString(const std::vector<std::uint16_t>& words);
// A configuration string's first field is the core's name.
std::string MisterCoreName(const std::string& config);

// Where Main_MiSTer sends a file the user picks from a core's first file
// entry (F...), on any menu page: the entry's slot, which is the digit it
// names or else its position among its page's visible entries plus one, and
// the extensions it takes. hide_mask is the core's OSD mask (UIO 0x2E), which
// hides H<n> entries and shows h<n> ones. An FS entry also mounts the file's
// save on SD slot 0.
struct MisterFileEntry {
	std::uint8_t slot = 0;
	bool opens_save = false;
	// The extensions it takes, in order, as written there without padding.
	std::vector<std::string> extensions;
};
// With an extension, the first entry that takes it, and only failing that the
// core's first.
bool MisterFirstFileEntry(const std::string& config, std::uint32_t hide_mask, MisterFileEntry* entry,
	const std::string& extension = "");
// The position of a file's extension in the entry's list, as Main_MiSTer's
// user_io_ext_idx finds it: on its first three letters, 0 when it is not there.
// The core's file index has two bits for it.
std::size_t MisterExtensionIndex(const MisterFileEntry& entry, const std::string& extension);
// The core's drive for a file type: the first visible S entry that takes the
// extension, and the SD slot it names (0 when it names none).
struct MisterMountEntry {
	std::uint8_t slot = 0;
	std::vector<std::string> extensions;
};
bool MisterMountFor(const std::string& config, std::uint32_t hide_mask, const std::string& extension,
	MisterMountEntry* entry);
// The core's "Save Backup RAM" menu entry: the status bit it pulses to write
// its battery RAM to SD slot 0. The OSD mask greys the entry out (D<n>, d<n>)
// while the running cartridge has no battery RAM. An entry with no such flag
// may be hidden (H<n>, h<n>) instead; one that has it is offered whether or
// not it is hidden (the NES core hides its own while Autosave is on).
struct MisterSaveEntry {
	unsigned status_bit = 0;
	bool disabled = false, hidden = false;
};
bool MisterSaveTrigger(const std::string& config, std::uint32_t mask, MisterSaveEntry* entry);
// What Main_MiSTer sends the SNES core for a ROM file (support/snes/snes.cpp):
// a 512-byte block naming the cartridge's map, chips, sizes and region, then
// the ROM without its copier header, mirrored up to a power of two. The core
// takes its map from that block and does not read the ROM's own header.
std::vector<std::uint8_t> MisterSnesImage(const std::vector<std::uint8_t>& file);
// The blank image size to mount for a game with no save yet, or 0. The NES and
// GBA cores leave the last game's battery RAM in place unless a save loads;
// MisterSaveImage reads as erased RAM past its end.
std::size_t MisterBlankSaveBytes(const std::string& core, const std::vector<std::uint8_t>& game);
// The agent stages some bound streams larger than a ComputerMediaSnapshot.
// Read the exact file whole under the port's own limit. The caller verifies
// the game digest before passing any bytes to the core.
Error ReadBoundMisterMedia(const std::string& path, std::uint32_t size, std::uint32_t maximum,
	Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* stream);
// A MiSTer port's boot ROMs ahead of its file, as Main_MiSTer sends a core's
// boot.rom (index 0) to boot3.rom (0xC0) before the user picks a game. The
// host builds the stream from the user's own firmware ([firmware.mister]):
// "FESBOOT1", a little-endian u32 count (1..4), count {u32 index, u32 size}
// pairs, those ROMs in that order, then the file. A stream without the magic
// is the file alone, and the core keeps its built-in firmware.
struct MisterBootRom {
	std::uint8_t index = 0;
	std::size_t offset = 0, size = 0;
};
struct MisterBootLoad {
	std::vector<MisterBootRom> roms;
	std::size_t file_offset = 0;
};
Error MisterBootPlan(const std::vector<std::uint8_t>& stream, MisterBootLoad* load);
// The FES controller bits of a pad on one of the shell's ports.
constexpr std::uint16_t kMisterShellPadUp = 0x1, kMisterShellPadDown = 0x2, kMisterShellPadLeft = 0x4,
	kMisterShellPadRight = 0x8, kMisterShellPadA = 0x10, kMisterShellPadB = 0x20, kMisterShellPadSelect = 0x40,
	kMisterShellPadStart = 0x80, kMisterShellPadX = 0x100, kMisterShellPadY = 0x200, kMisterShellPadL = 0x400,
	kMisterShellPadR = 0x800;
// What a pad with sticks adds (fes.gamepad.analog): four more buttons, and the
// right stick pushed past half way as four controls a jn line may name, for a
// core whose machine has buttons where a pad has its second stick.
constexpr std::uint32_t kMisterShellPadL2 = 0x1000, kMisterShellPadR2 = 0x2000, kMisterShellPadL3 = 0x4000,
	kMisterShellPadR3 = 0x8000, kMisterShellPadRightStickUp = 0x10000, kMisterShellPadRightStickRight = 0x20000,
	kMisterShellPadRightStickDown = 0x40000, kMisterShellPadRightStickLeft = 0x80000;
// Main_MiSTer's players the shell passes on, one FES controller port each.
constexpr std::uint8_t kMisterShellPorts = 2;
// One setting of the core's own menu: O (or o, the upper 32 bits) in its
// configuration string, a field of the 128 status bits.
struct MisterOption {
	unsigned low = 0, width = 0;
	std::string page, label;
	std::vector<std::string> values;
	bool disabled = false;
	// The core retunes its memory clock for it, so a game cannot run through a change.
	bool retunes = false;
};
// The settings FES can honour that the core shows now, in the menu's order,
// each status bit once.
// Entries for what FES does not have (savestates, SNAC and the like) or
// decides itself are left out, as is the aspect ratio when the image does not
// report the picture's shape. mask is the core's own hide/grey mask (UIO_GET_OSDMASK).
std::vector<MisterOption> MisterOptions(const std::string& config, std::uint32_t mask, bool picture_shape);
// Each FES controller bit and the MiSTer joystick bit it sets for a core. The
// directions are upstream's fixed bits 0-3; button n of the core's J1 list is
// bit 4+n. The configuration string's jn line names, per J1 button, the
// standard pad button (A, B, X, Y, L, R, Select, Start) that drives it, as
// Main_MiSTer maps a pad; without a jn line the J1 names are matched, up to a
// bracket, with LT and RT as L and R. A J1 button named "-" takes no jn entry.
// An arcade game's MRA brings its own button names and defaults in place of the
// core's J1 and jn lines. A jn entry may also name L2, R2, L3, R3 and the right
// stick's directions (RS Up, RS Right, RS Down, RS Left), and several controls
// for one core button with "/" between them: "RS Down/B".
std::vector<std::pair<std::uint32_t, std::uint32_t>> MisterJoystickMap(const std::string& config,
	const std::string& button_names = "", const std::string& button_defaults = "");
// The map entry of the button an arcade game calls Pause, or zeros when it has
// none on an ordinary pad button. Every such core pauses on one press and runs
// on at the next, and a reset ends the pause.
std::pair<std::uint32_t, std::uint32_t> MisterPauseButton(const std::string& config,
	const std::string& button_names,
	const std::vector<std::pair<std::uint32_t, std::uint32_t>>& joystick);

// The de25-mister-shell-v1 driver: any upstream-shaped MiSTer core behind
// fes.mister-shell. Identify proves the shell, the core magic and a
// configuration string; Start releases the core from reset; Quiesce holds it.
// The caller serializes lifecycle and control calls.
class De25MisterShellCoreDriver final : public CoreDriver {
public:
	explicit De25MisterShellCoreDriver(De25MisterShellSpi& shell, De25MisterShellDisplay* display = nullptr)
		: shell_(shell), display_(display) {}
	~De25MisterShellCoreDriver() override;
	void BeginSession() override;
	Error WaitVideoReady(std::uint64_t deadline) override;
	CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t, std::uint64_t) override;
	// One player's pad: port 0 is the core's joystick 0, port 1 its joystick 1.
	Error SetController(std::uint8_t port, std::uint16_t buttons, std::uint16_t keypad, std::uint64_t deadline);
	// The same with sticks, for a core that declares fes.gamepad.analog: the
	// left stick is the core's joystick_l_analog, the right its joystick_r_analog.
	Error SetAnalogController(std::uint8_t port, std::uint16_t buttons, const ControllerAxes& axes,
		std::uint64_t deadline);
	// The core's PS/2 keyboard. A later step sends what its FIFO had no room for.
	Error SetKeyboardHid(const KeyboardHidRows&, std::uint64_t deadline) override;
	Error ServiceKeyboard(std::uint64_t deadline, bool* pending) override;
	CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
	// The lines the core has finished on UART_TXD since the last step. A
	// step that finds the driver in another call takes nothing.
	Error ServiceConsole(std::uint64_t, std::vector<ConsoleLine>* lines) override;
	// Sends the bytes to the core as Main_MiSTer sends a file picked from the
	// core's first file entry, over the shell's file I/O. The file goes as the
	// entry's extension NameMedia named, or its first. The core runs it as upstream does.
	Error LoadMedia(const std::vector<std::uint8_t>& bytes, std::uint64_t deadline) override;
	void NameMedia(const std::string& extension) override;
	// Its first file entry opens a save and its menu can write it back, or
	// the file is a disk small enough to keep its writes as the game's save,
	// or an arcade game whose MRA names its NVRAM.
	bool KeepsSave(const std::vector<std::uint8_t>& bytes) override;
	// Load checks this before it lets go of the game that is running.
	Error AdmitMedia(const std::vector<std::uint8_t>& bytes, const std::vector<std::uint8_t>* save,
		std::uint64_t deadline) override;
	// A file of a type that one of the core's drives and no file entry takes is mounted
	// there instead of sent, read-only unless LoadCartridge brings its save.
	// LoadMedia with the game's save mounted on SD slot 0 as Main_MiSTer
	// mounts it, at the end of the download. The core reads it before it
	// runs the game; a worker serves it until the core is held.
	Error LoadCartridge(const std::vector<std::uint8_t>& bytes, std::vector<std::uint8_t>* backup,
		std::uint64_t deadline) override;
	// The PCE drive in RTL reads a data ISO or a mixed-mode disc from slot 0.
	Error LoadPceDisc(const std::vector<std::uint8_t>& card, std::unique_ptr<MisterPceDisc>,
		std::uint64_t deadline);
	// Mount the CD BIOS and internal backup RAM, then serve CDD and CDDA.
	Error LoadMegaCd(const std::vector<std::uint8_t>& bios, std::unique_ptr<RawCdFile>,
		std::vector<std::uint8_t>& backup, std::uint64_t deadline);
	// A 32X cartridge takes the Mega-CD port's cartridge bus, without the
	// CD drive, internal backup RAM or a save file.
	Error Load32XCartridge(const std::vector<std::uint8_t>& bytes, const std::string& base_media_id,
		std::uint64_t deadline);
	// The PSX core's disc (mister_psx.hpp): mounts it as Main_MiSTer's
	// psx_mount_cd does, then serves its SD and heartbeat requests from a
	// worker until the core is held or the session ends.
	Error LoadPsxDisc(const std::vector<std::uint8_t>& bios, std::unique_ptr<RawCdFile>,
		std::vector<std::uint8_t> memcard, std::uint64_t deadline);
	// The mounted save after the core has written it back. For the PSX,
	// memory card 1 after Main's "Save Memory Cards" (status bit 13), once the
	// core reports none pending; for a cartridge, the image after its "Save
	// Backup RAM", once its writes stop; for a disk, the image once writes stop;
	// for an arcade game, its NVRAM.
	Error ReadBackup(std::vector<std::uint8_t>*, std::uint64_t deadline) override;
	// The CPU HDMI presenter reads this from its own thread. It is one
	// register read, so it does not wait for a lifecycle call. An arcade
	// game's own turn replaces the rotation the core reports, not its shape.
	Error PictureShape(std::uint16_t* arx, std::uint16_t* ary, std::uint8_t* rotation);
	// The pad button that ends the arcade game's pause ("a", "l", "start"), or
	// empty while it is not paused. Any thread may ask.
	std::string PausedButton() const;
 PadActions GamepadActions() const override;
	const std::string& config() const { return config_; }
	// The settings the core shows now, and their values.
	Error Options(std::vector<CoreOption>* options, std::uint64_t deadline);
	// Set the setting whose lowest status bit is low, as a menu choice does.
	// Once a file is loaded, one that retunes the memory clock is only
	// reported back, for the caller to set before the next launch's file.
	Error SetOption(unsigned low, unsigned value, std::uint64_t deadline);
	// Non-blocking drain of the 1.10 0x4143 stereo capture FIFO while the core
	// is actively running. Returns busy on mutex contention.
	Hardware::AudioCaptureFifoRead ReadAudioCaptureFifo(std::int16_t* stereo_out,
		std::size_t max_frames, std::size_t* frames_read, bool clear_first = false);
private:
	Error Status(bool reset, std::uint64_t deadline);
	// Upstream's 128-bit status: the session's bits, reset (bit 0) and, for
	// one pulse, a menu trigger's bit.
	Error SendStatus(bool reset, int trigger, std::uint64_t deadline);
	Error PulseStatus(unsigned bit, std::uint64_t deadline);
	Error SendTime(std::uint64_t deadline);
	// Whether the file is for one of the core's drives, not its file entry.
	bool Mounts(std::uint32_t mask, MisterMountEntry* entry) const;
	Error MountDisk(const MisterMountEntry&, const std::uint8_t* data, std::size_t size,
		const std::vector<std::uint8_t>* save, std::uint64_t deadline);
	// An empty save becomes the blank image of a core that needs a formatted one.
	Error Load(const std::vector<std::uint8_t>& bytes, std::vector<std::uint8_t>* save, std::uint64_t deadline);
	Error SendGame(const std::vector<std::uint8_t>& bytes, std::vector<std::uint8_t>* save, std::uint64_t deadline);
	// The N64 core's ROM and per-game settings (mister_n64.hpp).
	Error PrepareN64(std::vector<std::uint8_t>* rom, std::vector<std::uint8_t>* save, std::uint64_t deadline);
	Error OsdMask(std::uint16_t* mask, std::uint64_t deadline);
	Error ReadPsxCard(std::vector<std::uint8_t>*, std::uint64_t deadline);
	Error ReadCartridgeSave(std::vector<std::uint8_t>*, std::uint64_t deadline);
	Error ReadDisk(std::vector<std::uint8_t>*, std::uint64_t deadline);
	Error ReadNvram(std::vector<std::uint8_t>*, std::uint64_t deadline);
	// Serves the core's next request, if any, and follows its load of the save.
	Error ServeSave(bool* served, std::uint64_t deadline);
	// The core reads its save without an end and has not run the game.
	bool StuckInSaveLoad() const;
	// Serves the save until the core has asked for nothing for a while, or is
	// stuck in its load.
	Error SettleSave(std::uint64_t deadline);
	Error PollSd(std::uint64_t deadline);
	// The NEOGEO core's FESNEO1 launch: its downloads, then its status.
	Error LoadNeoGeo(const std::vector<std::uint8_t>& container, std::uint64_t deadline);
	// An arcade core's FESMRA1 launch (mister_arcade.hpp), sent in reset.
	Error LoadArcade(const std::vector<std::uint8_t>& stream, const std::vector<std::uint8_t>* save,
		std::uint64_t deadline);
	Error Download(std::uint8_t index, const std::vector<std::uint16_t>& words, std::uint64_t deadline);
	Error SendFile(std::uint8_t index, const std::uint8_t* data, std::size_t size, std::uint64_t deadline);
	void StartSd();
	void RunSd();
	void StopSd();
	Error RetireMedia(std::uint64_t deadline);
	void SetAudioRunning(bool running);
	void EndUartLine(bool overflow, std::vector<ConsoleLine>* lines);
	De25MisterShellSpi& shell_;
	De25MisterShellDisplay* display_;
	std::mutex mutex_;
	bool shell_seen_ = false;
	bool identified_ = false;
	// The capture FIFO holds 43 ms, less than a disc or save request may hold
	// mutex_, so the audio reader takes only this one. Taken after mutex_.
	std::mutex audio_mutex_;
	bool audio_running_ = false;
	std::string config_;
	std::string extension_;
	// hps_io's WIDE: the file port takes 16-bit words, low byte first.
	bool wide_ = false;
	// Status bits the session's media sets beside reset (bit 0): the Neo Geo
	// core's bit 1 selects MVS, which the core latches while it is in reset.
	std::array<std::uint16_t, 8> status_{};
	// The settings as the user chose them: status_ but for those that wait.
	std::array<std::uint16_t, 8> chosen_{};
	bool file_sent_ = false;
	// The launched game's MisterArcadeLoad::turn, read by the presenter.
	std::atomic<std::uint8_t> turn_{0};
	std::vector<std::pair<std::uint32_t, std::uint32_t>> joystick_;
 // Status can be read while the FileIO thread owns the device.
 std::shared_ptr<const PadActions> pad_actions_;
 void SetJoystickMap(const std::string& names = "", const std::string& defaults = "");
	// The arcade game's Pause button, which ports hold it, and its pad bit
	// while the game is paused.
	std::pair<std::uint32_t, std::uint32_t> pause_{};
	std::array<bool, kMisterShellPorts> pause_held_{};
	std::atomic<std::uint32_t> paused_{0};
	// The core declares fes.gamepad.analog, and the stick words each port has.
	bool analog_ = false;
	struct Sticks { bool known = false; std::uint16_t left = 0, right = 0; };
	std::array<Sticks, kMisterShellPorts> sticks_{};
	Error SendPad(std::uint8_t port, std::uint32_t buttons, const ControllerAxes& axes, std::uint64_t deadline);
	MisterKeyboard keyboard_;
	std::string uart_line_;
	// After a reported loss, drop bytes through the next newline.
	bool uart_skip_ = false;
	// What the core's SD slots reach, at most one of them, and its worker.
	std::unique_ptr<MisterPsxDisc> psx_;
	std::unique_ptr<MisterMegaCd> megacd_;
	std::unique_ptr<MisterSaveImage> save_;
	// A core reads its save before it runs the game. That load is over at the
	// first pause after a read, or at a write.
	bool save_loaded_ = false;
	std::uint64_t save_read_ms_ = 0;
	std::unique_ptr<MisterPceDisc> pce_disc_;
	std::unique_ptr<MisterDiskImage> disk_;
	// The save disk_ was launched with; empty for none.
	std::vector<std::uint8_t> disk_save_;
	// The running arcade game's NVRAM, when it is kept: where the core takes
	// it, the last scores it gave or was given, and when the game started.
	struct ArcadeNvram {
		std::uint8_t index;
		std::size_t size;
		std::vector<std::uint8_t> saved;
		std::uint64_t started_ms;
	};
	std::unique_ptr<ArcadeNvram> nvram_;
	std::thread sd_thread_;
	std::atomic<bool> poll_sd_{false};
};

} } // namespace mister::native
