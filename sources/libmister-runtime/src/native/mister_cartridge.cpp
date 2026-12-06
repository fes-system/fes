// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_cartridge.hpp"
#include "native/video_recipe.hpp"
#include "native/diagnostic.hpp"
#include "native/fes_gp.hpp"
#include "native/hardware.hpp"
#include <chrono>
#include <cctype>
#include <system_error>
#include <algorithm>
#include <pthread.h>
#include <sched.h>

namespace mister {
namespace native {
namespace {
Error Unidentified()
{
	return {ErrorCode::core_mismatch, "MiSTer cartridge core identity has not been verified"};
}
// Capture the upstream video_calc counters at lifecycle boundaries.
void ObserveVideo(Spi& spi, const char* core, const char* phase, std::uint64_t deadline)
{
	std::vector<std::uint16_t> request(14), timing, frame;
	request.front() = 0x23;
	if (!spi.Exchange(kUserIoTarget, request, &timing, deadline).ok() ||
		timing.size() != request.size() ||
		!spi.Exchange(kUserIoTarget, {0x42}, &frame, deadline).ok() || frame.size() != 1)
		return;
	if (!(frame[0] & 0x100)) return;
	auto pair = [&](unsigned i) { return timing[i] | (std::uint32_t(timing[i+1]) << 16); };
	EmitDiagnostic(kDiagnosticLayerFpga, "mister_cartridge.video", "info",
		{DiagnosticString("core", core), DiagnosticString("phase", phase), DiagnosticInt("frame_count", frame[0] & 0xff),
		DiagnosticInt("width", pair(2)), DiagnosticInt("height", pair(4)),
		DiagnosticInt("line_ticks", pair(6)), DiagnosticInt("frame_ticks", pair(8)),
		DiagnosticInt("hdmi_ticks", pair(12))});
}

constexpr std::size_t kLoRomHeader = 0x7fc0;

// Support standard, headerless, power-of-two NTSC LoROM images. Coprocessor
// types and other SRAM sizes need their own mapping and save contracts.
bool IsSupportedLoRom(const std::vector<std::uint8_t>& bytes)
{
	const auto size = bytes.size();
	if (size < kSnesMinimumRomBytes || size > kSnesMaximumRomBytes || (size & (size - 1))) return false;
	const auto* header = bytes.data() + kLoRomHeader;
	const auto reset_vector = header[60] | (std::uint16_t(header[61]) << 8);
	return (header[21] == 0x20 || header[21] == 0x30) &&
		((header[22] == 0 && header[24] == 0) || (header[22] == 2 && header[24] == 3)) &&
		(header[25] == 0 || header[25] == 1) && reset_vector >= 0x8000;
}

constexpr std::uint32_t kGbaLoadBackup = 1u << 12;
constexpr std::uint32_t kGbaSaveBackup = 1u << 13;
constexpr std::size_t kGbaRestoreBytes = kGbaFlashRtcBytes;

// Upstream puts "RT" in the 16-bit SD word, then 42 packed BCD
// calendar bits followed by the unsigned 32-bit host timestamp.
void SeedGbaRtc(std::vector<std::uint8_t>& image, const std::tm& local, std::uint32_t seconds)
{
	const auto bcd = [](unsigned n) -> std::uint64_t { return ((n / 10) << 4) | (n % 10); };
	const std::uint64_t state = bcd((local.tm_year + 1900) % 100) << 34 |
		bcd(local.tm_mon + 1) << 29 | bcd(local.tm_mday) << 23 |
		std::uint64_t(local.tm_wday) << 20 | bcd(local.tm_hour) << 14 |
		bcd(local.tm_min) << 7 | bcd(local.tm_sec);
	auto footer = image.begin() + kGbaFlashBytes;
	footer[0] = 'T';
	footer[1] = 'R';
	const auto low = state | (std::uint64_t(seconds) << 42);
	for (unsigned i = 0; i < 8; ++i) footer[i + 2] = std::uint8_t(low >> (i * 8));
	footer[10] = std::uint8_t(seconds >> 22);
	footer[11] = std::uint8_t(seconds >> 30);
}

std::vector<std::uint16_t> SnesUploadHeader(std::size_t size, bool battery)
{
	// MiSTer consumes a 512-byte metadata block before the cartridge data.
	// The first byte encodes log2 ROM and RAM sizes in KiB. Mapper and
	// region are zero for the standard NTSC LoROM path.
	std::uint16_t rom_size_code = 0;
	for (auto kib = size >> 10; kib > 1; kib >>= 1) ++rom_size_code;
	std::vector<std::uint16_t> words(257, 0);
	words[0] = 0x54;
	words[1] = rom_size_code | (battery ? 0x30 : 0);
	words[3] = kLoRomHeader;
	words[5] = size & 0xffff;
	words[6] = size >> 16;
	return words;
}

}

std::size_t GbaBackupSize(const std::vector<std::uint8_t>& rom)
{
	const auto contains = [&rom](const std::string& marker) {
		return std::search(rom.begin(), rom.end(), marker.begin(), marker.end()) != rom.end();
	};
	if ((rom.size() != kGbaRetailRomBytes && rom.size() != kGbaFlashRomBytes) ||
		contains("FLASH_V") || contains("FLASH512_V"))
		return 0;
	const bool sram = contains("SRAM_V");
	const bool flash = contains("FLASH1M_V");
	const bool eeprom = contains("EEPROM_V");
	if (int(sram) + int(flash) + int(eeprom) != 1) return 0;
	if (contains("SIIRTC_V")) {
		// Match the stock core's GPIO RTC quirk. Other GPIO devices and
		// RTC/backup combinations are not part of this layout.
		const std::string family(rom.begin() + 0xac, rom.begin() + 0xaf);
		return flash && rom.size() == kGbaFlashRomBytes &&
			(family == "BPE" || family == "AXV" || family == "AXP") ? kGbaFlashRtcBytes : 0;
	}
	if (eeprom) return kGbaEepromBytes;
	if (flash) return kGbaFlashBytes;
	return rom.size() == kGbaRetailRomBytes ? kGbaBackupBytes : 0;
}

namespace {
bool HasNesCartridgeHeader(const std::vector<std::uint8_t>& bytes)
{
	return bytes.size() >= 16 && bytes[0] == 'N' && bytes[1] == 'E' && bytes[2] == 'S' && bytes[3] == 0x1a;
}

bool IsNesNromCartridge(const std::vector<std::uint8_t>& bytes)
{
	if (!HasNesCartridgeHeader(bytes) || bytes[5] != 1 || bytes[6] > 1) return false;
	if (!std::all_of(bytes.begin() + 7, bytes.begin() + 16, [](std::uint8_t value) { return value == 0; })) return false;
	return (bytes[4] == 1 && bytes.size() == kNesMinimumRomBytes) ||
		(bytes[4] == 2 && bytes.size() == kNesMaximumRomBytes);
}
}

bool IsNesMmc1BatteryCartridge(const std::vector<std::uint8_t>& bytes)
{
	// A NES 2.0 NVRAM shift of seven makes the stock core request
	// sixteen sectors. Legacy headers use its larger backup window.
	return bytes.size() == kNesMaximumRomBytes && HasNesCartridgeHeader(bytes) &&
		bytes[4] == 2 && bytes[5] == 1 && (bytes[6] & 0xfe) == 0x12 &&
		bytes[7] == 0x08 && bytes[8] == 0 && bytes[9] == 0 && bytes[10] == 0x70 &&
		std::all_of(bytes.begin() + 11, bytes.begin() + 16, [](std::uint8_t value) { return value == 0; });
}

bool IsSnesBatteryCartridge(const std::vector<std::uint8_t>& bytes)
{
	return IsSupportedLoRom(bytes) && bytes[kLoRomHeader + 22] == 2;
}

bool IsGameBoyMbc1BatteryCartridge(const std::vector<std::uint8_t>& bytes)
{
	return bytes.size() == kGameBoyMbc1RomBytes && !(bytes[0x143] & 0x80) &&
		bytes[0x147] == 0x03 && bytes[0x148] == 0x01 && bytes[0x149] == 0x02;
}

MisterCartridgeDriver::~MisterCartridgeDriver()
{
	StopDisc();
}

void MisterCartridgeDriver::RunDisc()
{
	if (pce_external_sdram_ || megacd_disc_) {
		// Keep normal userspace scheduling from stalling a drive
		// transfer. SPI exchanges retain their bounded deadlines.
		// DE10 Linux delivers the USB, SD and Ethernet interrupts on CPU 0.
		cpu_set_t cpus;
		CPU_ZERO(&cpus);
		CPU_SET(1, &cpus);
		const int affinity = pthread_setaffinity_np(pthread_self(), sizeof(cpus), &cpus);
		sched_param priority{};
		priority.sched_priority = 1;
		const int result = pthread_setschedparam(pthread_self(), SCHED_FIFO, &priority);
		EmitDiagnostic(kDiagnosticLayerFpga, megacd_disc_ ? "mister_megacd.scheduler" : "mister_pce.cd.scheduler", "info",
			{DiagnosticInt("result", result), DiagnosticInt("affinity_result", affinity)});
	}
	while (poll_disc_.load()) {
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (!poll_disc_.load()) return;
			const auto now = clock_->NowMs();
			disc_error_ = megacd_disc_ ? megacd_disc_->Poll(now, now + 100) : disc_->Poll(now, now + 100);
			if (!disc_error_.ok()) {
				EmitDiagnostic(kDiagnosticLayerFpga, megacd_disc_ ? "mister_megacd.cd" : "mister_pce.cd", "error",
					{DiagnosticString("core", CoreName()), DiagnosticString("message", disc_error_.message)});
				return;
			}
		}
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
}

Error MisterCartridgeDriver::StartDisc()
{
	poll_disc_.store(true);
	try {
		disc_thread_ = std::thread(&MisterCartridgeDriver::RunDisc, this);
	} catch (const std::system_error&) {
		StopDisc();
		return {ErrorCode::io_failed, "could not start CD service"};
	}
	return {};
}

void MisterCartridgeDriver::StopDisc()
{
	poll_disc_.store(false);
	if (disc_thread_.joinable()) disc_thread_.join();
	disc_.reset();
	megacd_disc_.reset();
}

void MisterCartridgeDriver::BeginSession()
{
	StopDisc();
	std::lock_guard<std::mutex> lock(mutex_);
	identified_ = quiesce_safe_ = cartridge_loaded_ = transfer_failed_ = backup_mounted_ = pce_external_sdram_ = false;
	gba_backup_bytes_ = 0;
	disc_error_ = {};
}

const char* MisterCartridgeDriver::CoreName() const
{
	switch (cartridge_) {
	case MisterCartridge::megadrive: return "MegaDrive";
	case MisterCartridge::master_system: return "SMS";
	case MisterCartridge::gameboy: return "GAMEBOY";
	case MisterCartridge::snes: return "SNES";
	case MisterCartridge::nes: return "NES";
	case MisterCartridge::pce: return "TGFX16";
	case MisterCartridge::megacd: return "MEGACD";
	case MisterCartridge::gba: return "GBA";
	}
	return "";
}

Error MisterCartridgeDriver::Status(bool reset, std::uint64_t deadline, std::uint32_t flags)
{
	// The bundled Game Boy boot ROM provides a short boot path for diagnostics.
	if (cartridge_ == MisterCartridge::gba) flags |= 1u << 15; // use onboard DDR3
	const std::uint16_t fast_boot = cartridge_ == MisterCartridge::gameboy ? 0x0400 : 0;
	// Lite selects SDRAM through the status bit. The standard build
	// uses the installed-memory notification instead.
	if (cartridge_ == MisterCartridge::pce && !pce_external_sdram_) flags |= 1u << 6;
	return spi_.Exchange(kUserIoTarget, {0x1e, std::uint16_t(flags | reset), std::uint16_t(flags >> 16), fast_boot, 0, 0, 0, 0, 0},
		nullptr, deadline);
}

CoreDriverResult MisterCartridgeDriver::Identify(const CoreDriverContext&, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	identified_ = quiesce_safe_ = cartridge_loaded_ = transfer_failed_ = backup_mounted_ = pce_external_sdram_ = false;
	gba_backup_bytes_ = 0;
	Error error = spi_.SynchronizeCore(deadline);
	std::vector<std::uint16_t> request(11), response;
	request[0] = 0x14;
	if (error.ok()) error = spi_.Exchange(kUserIoTarget, request, &response, deadline);
	if (!error.ok()) return {error, true, {}};
	const std::string name = std::string(CoreName()) + ";";
	if (response.size() != request.size() || !std::equal(name.begin(), name.end(),
		response.begin() + 1, [](unsigned char ch, std::uint16_t word) { return std::toupper(ch) == std::toupper(word & 255); }))
		return {{ErrorCode::core_mismatch, "unexpected MiSTer configuration string"}, true, {}};
	quiesce_safe_ = true;
	// The standard TGFX16 build selects DDR3 when MiSTer advertises no SDRAM.
	if (cartridge_ == MisterCartridge::pce || cartridge_ == MisterCartridge::gba)
		error = spi_.Exchange(kUserIoTarget, {0x31, 0}, nullptr, deadline);
	if (error.ok()) error = Status(true, deadline);
	if (error.ok()) error = spi_.Exchange(kUserIoTarget, Menu720p60Recipe().timing_words, nullptr, deadline);
	// sys_top clears cfg_set during SET_VIDEOMODE. SET_CONFIG latches the
	// PLL settings and enables scaler output. Audio powers up attenuated.
	if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x01, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x26, 0}, nullptr, deadline);
	identified_ = error.ok();
	return {error, true, CoreName(), true};
}

CoreDriverResult MisterCartridgeDriver::Quiesce(const CoreDriverContext&, std::uint64_t deadline)
{
	StopDisc();
	std::lock_guard<std::mutex> lock(mutex_);
	if (cartridge_loaded_) ObserveVideo(spi_, CoreName(), "stop", deadline);
	cartridge_loaded_ = false;
	if (!quiesce_safe_) return {Unidentified(), false, {}};
	return {Status(true, deadline), true, {}};
}

CoreDriverResult MisterCartridgeDriver::NeutralizeButtons(const CoreDriverContext& context, std::uint64_t deadline)
{
	return SetButtons(context, 0, deadline);
}

CoreDriverResult MisterCartridgeDriver::SetButtons(const CoreDriverContext&, std::uint16_t map, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return {Unidentified(), false, {}};
	if (map && !disc_error_.ok()) return {disc_error_, true, {}};
	return {spi_.Exchange(kUserIoTarget, {2, map}, nullptr, deadline), true, {}};
}

CoreDriverResult MisterCartridgeDriver::Start(const CoreDriverContext&, std::uint64_t)
{
	// The ordinary package lifecycle delivers cartridge media after activation.
	// Keep reset asserted until every word and the file-end command succeed.
	std::lock_guard<std::mutex> lock(mutex_);
	return {identified_ ? Error{} : Unidentified(), false, {}};
}

Error MisterCartridgeDriver::TransferBackup(bool load, std::vector<std::uint8_t>& image, std::uint64_t deadline)
{
	const bool wide = cartridge_ != MisterCartridge::nes;
	const unsigned words_per_sector = wide ? 256 : 512;
	for (unsigned sector = 0; sector < image.size() / 512; ++sector) {
		std::vector<std::uint16_t> status;
		Error error;
		do {
			error = spi_.Exchange(kUserIoTarget, {0x16, 0, 0, 0}, &status, deadline);
			if (!error.ok()) return error;
			if (status.size() != 4 || !(status[0] & 0x8000))
				return {ErrorCode::io_failed, "invalid cartridge backup status"};
		} while (!(status[0] & 3));
		if ((status[0] & 0x3f) != (load ? 1 : 2) || status[2] != sector || status[3] != 0)
			return {ErrorCode::io_failed, "unexpected cartridge backup sector"};

		std::vector<std::uint16_t> words(1 + words_per_sector), reply;
		words[0] = load ? 0x17 : 0x18;
		const unsigned base = sector * 512;
		if (load) {
			for (unsigned w = 0; w < words_per_sector; ++w) {
				const auto offset = base + (wide ? 2 * w : w);
				words[w + 1] = image[offset];
				if (wide) words[w + 1] |= std::uint16_t(image[offset + 1]) << 8;
			}
		}
		error = spi_.Exchange(kUserIoTarget, words, load ? nullptr : &reply, deadline);
		if (!error.ok()) return error;
		if (!load) {
			if (reply.size() != words.size())
				return {ErrorCode::io_failed, "incomplete cartridge backup sector"};
			for (unsigned w = 0; w < words_per_sector; ++w) {
				const auto offset = base + (wide ? 2 * w : w);
				image[offset] = reply[w + 1];
				if (wide) image[offset + 1] = reply[w + 1] >> 8;
			}
		}
	}
	return {};
}

Error MisterCartridgeDriver::ReadBackup(std::vector<std::uint8_t>* image, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	const bool gameboy = cartridge_ == MisterCartridge::gameboy;
	const bool snes = cartridge_ == MisterCartridge::snes;
	const bool nes = cartridge_ == MisterCartridge::nes;
	const bool pce = cartridge_ == MisterCartridge::pce;
	const bool gba = cartridge_ == MisterCartridge::gba;
	const auto expected = gba ? gba_backup_bytes_ : cartridge_ == MisterCartridge::megacd ? kMegaCdBackupBytes : pce ? kPceBackupBytes : nes ? kNesBackupBytes : snes ? kSnesBackupBytes : (gameboy ? kGameBoyBackupBytes : BackupBytes);
	if (!image || !cartridge_loaded_ || !backup_mounted_)
		return {ErrorCode::save_failed, "no running battery-backed cartridge"};
	std::vector<std::uint8_t> snapshot(expected);
	Error error = Status(false, deadline, gba ? kGbaSaveBackup : (pce || nes) ? 1u << 7 : snes ? 1u << 13 : (gameboy ? 1u << 10 : 1u << 17));
	if (error.ok()) error = TransferBackup(false, snapshot, deadline);
	const Error cleared = Status(false, deadline);
	if (!error.ok()) return error;
	if (!cleared.ok()) return cleared;
	if (expected == kGbaFlashRtcBytes && !HasGbaRtcFooter(snapshot))
		return {ErrorCode::save_failed, "invalid GBA RTC sector"};
	*image = std::move(snapshot);
	return {};
}

Error MisterCartridgeDriver::LoadMedia(const std::vector<std::uint8_t>& bytes, std::uint64_t deadline)
{
	return LoadCartridge(bytes, nullptr, deadline);
}

Error MisterCartridgeDriver::LoadCartridge(const std::vector<std::uint8_t>& bytes,
	std::vector<std::uint8_t>* backup, std::uint64_t deadline)
{
	return LoadCartridgeMedia(bytes, backup, deadline, nullptr);
}

Error MisterCartridgeDriver::OpenRawPceCd(const std::string& path, std::uint32_t size,
	const std::string& digest, Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* bios,
	std::unique_ptr<MisterPceCd>* disc)
{
	return MisterPceCd::OpenRaw(spi_, path, size, digest, clock, deadline, bios, disc);
}

Error MisterCartridgeDriver::LoadRawPceCd(const std::vector<std::uint8_t>& bios,
	std::unique_ptr<MisterPceCd> disc, std::vector<std::uint8_t>* backup, std::uint64_t deadline)
{
	return LoadCartridgeMedia(bios, backup, deadline, std::move(disc));
}

Error MisterCartridgeDriver::LoadGba(const std::vector<std::uint8_t>& bytes,
	const std::function<Error()>& stage, const std::vector<std::uint8_t>* backup, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (cartridge_ != MisterCartridge::gba || transfer_failed_ || cartridge_loaded_ ||
		(!backup && bytes.size() != kGbaDiagnosticBytes) ||
		(backup && bytes.size() != kGbaRetailRomBytes && bytes.size() != kGbaFlashRomBytes) ||
		bytes[0xb2] != 0x96 || !stage)
		return {ErrorCode::invalid_request, "expected a GBA diagnostic or a bound cartridge"};
	const auto backup_size = backup ? GbaBackupSize(bytes) : 0;
	if (backup && (!backup_size || backup->size() != backup_size))
		return {ErrorCode::invalid_request, "GBA backup does not match the admitted cartridge save hardware"};
	std::uint8_t checksum = 0xe7;
	for (std::size_t i = 0xa0; i < 0xbd; ++i) checksum -= bytes[i];
	if (checksum != bytes[0xbd])
		return {ErrorCode::invalid_request, "GBA header checksum does not match"};
	const bool rtc = backup_size == kGbaFlashRtcBytes;
	const bool fresh_rtc = rtc && std::all_of(backup->begin(), backup->end(),
		[](std::uint8_t byte) { return byte == 0xff; });
	if (rtc && !fresh_rtc && !HasGbaRtcFooter(*backup))
		return {ErrorCode::invalid_request, "invalid stored GBA RTC sector"};
	std::time_t rtc_now = 0;
	std::tm rtc_local{};
	auto sample_synchronized_rtc_clock = [&]() {
		return clock_ && clock_->WallTime(&rtc_now, &rtc_local) && rtc_now > 0 &&
			static_cast<std::uint64_t>(rtc_now) <= UINT32_MAX && WallClockSynced(rtc_local);
	};
	if (rtc && !sample_synchronized_rtc_clock())
		return {ErrorCode::io_failed, "GBA RTC needs a synchronized kit wall clock"};
	auto error = spi_.Exchange(kUserIoTarget, {0x39, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x55, 1}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e47, 0x4241}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget,
		{0x53, 0xff, std::uint16_t(bytes.size()), std::uint16_t(bytes.size() >> 16)}, nullptr, deadline);
	if (error.ok()) error = stage();
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok() && backup) {
		// The mounted size sets the writable backup range. The core requests
		// its full backup address range during a restore.
		std::vector<std::uint8_t> restore(kGbaRestoreBytes, 0xff);
		std::copy(backup->begin(), backup->end(), restore.begin());
		if (rtc) {
			if (!sample_synchronized_rtc_clock()) {
				error = {ErrorCode::io_failed, "GBA RTC needs a synchronized kit wall clock"};
			} else {
				const auto seconds = static_cast<std::uint32_t>(rtc_now);
				// Elapsed time uses UTC seconds so timezone and DST changes
				// do not move a restored cartridge calendar.
				if (fresh_rtc) SeedGbaRtc(restore, rtc_local, seconds);
				error = spi_.Exchange(kUserIoTarget,
					{0x24, std::uint16_t(seconds), std::uint16_t(seconds >> 16)}, nullptr, deadline);
			}
		}
		if (error.ok()) error = spi_.Exchange(kUserIoTarget,
			{0x1d, std::uint16_t(backup_size), std::uint16_t(backup_size >> 16), 0, 0}, nullptr, deadline);
		if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x1c, 1}, nullptr, deadline);
		if (error.ok()) error = Status(true, deadline, kGbaLoadBackup);
		if (error.ok()) error = TransferBackup(true, restore, deadline);
	}
	if (error.ok()) error = Status(false, deadline);
	cartridge_loaded_ = error.ok();
	backup_mounted_ = error.ok() && backup;
	gba_backup_bytes_ = backup_mounted_ ? backup_size : 0;
	transfer_failed_ = !error.ok();
	return error;
}

Error MisterCartridgeDriver::LoadMegaCd(const std::vector<std::uint8_t>& bios,
	std::unique_ptr<RawCdFile> media, std::vector<std::uint8_t>& backup, std::uint64_t deadline)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (transfer_failed_ || cartridge_loaded_ || !clock_ || !media ||
		bios.size() != kMegaCdBiosBytes || backup.size() != kMegaCdBackupBytes)
		return {ErrorCode::invalid_request, "invalid Sega CD launch"};
	auto error = spi_.Exchange(kUserIoTarget, {0x39, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x55, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e52, 0x4f4d}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < bios.size(); offset += 4096) {
		std::vector<std::uint16_t> words(1 + 2048);
		words[0] = 0x54;
		for (std::size_t i = 0; i < 2048; ++i)
			words[1 + i] = bios[offset + 2 * i] | (std::uint16_t(bios[offset + 2 * i + 1]) << 8);
		error = spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x55, 5}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x1d, kMegaCdBackupBytes, 0, 0, 0}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x1c, 1}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok()) error = TransferBackup(true, backup, deadline);
	if (error.ok()) error = Status(false, deadline);
	if (error.ok()) {
		megacd_disc_.reset(new MisterMegaCd(spi_, std::move(media)));
		error = StartDisc();
	}
	cartridge_loaded_ = backup_mounted_ = error.ok();
	transfer_failed_ = !error.ok();
	return error;
}

Error MisterCartridgeDriver::LoadCartridgeMedia(const std::vector<std::uint8_t>& bytes,
	std::vector<std::uint8_t>* backup, std::uint64_t deadline, std::unique_ptr<MisterPceCd> disc)
{
	std::lock_guard<std::mutex> lock(mutex_);
	if (!identified_) return Unidentified();
	if (transfer_failed_) return {ErrorCode::io_failed, "cartridge transfer requires a new session"};
	if (cartridge_loaded_) return {ErrorCode::invalid_request, "cartridge already loaded"};
	const bool gameboy = cartridge_ == MisterCartridge::gameboy;
	const bool snes = cartridge_ == MisterCartridge::snes;
	const bool nes = cartridge_ == MisterCartridge::nes;
	const bool pce = cartridge_ == MisterCartridge::pce;
	const bool cd = pce && HasPceCdHeader(bytes);
	if (cartridge_ == MisterCartridge::megacd)
		return {ErrorCode::invalid_request, "Sega CD requires a bound raw disc"};
	if (cartridge_ == MisterCartridge::gba)
		return {ErrorCode::invalid_request, "GBA requires its DDR-backed stream"};
	if (cd && ((!disc && !IsPceCdMedia(bytes)) || !clock_))
		return {ErrorCode::invalid_request, "expected a Japanese System Card and complete Mode 1 CD sectors"};
	const std::size_t rom_offset = cd ? 8 : 0;
	const std::size_t rom_end = cd ? kPceCdDiscOffset : bytes.size();
	const bool wide = !nes && cartridge_ != MisterCartridge::master_system;
	if (backup && (cartridge_ == MisterCartridge::master_system ||
		backup->size() != (pce ? kPceBackupBytes : nes ? kNesBackupBytes : snes ? kSnesBackupBytes : (gameboy ? kGameBoyBackupBytes : BackupBytes))))
		return {ErrorCode::invalid_request, "invalid cartridge backup size"};
	if (bytes.empty())
		return {ErrorCode::invalid_request, "empty MiSTer cartridge"};
	const bool color = gameboy && bytes.size() == kGameBoyRomOnlyBytes && bytes[0x143] == 0xc0;
	if (gameboy) {
		const bool rom_only = bytes.size() == kGameBoyRomOnlyBytes && (color || !(bytes[0x143] & 0x80)) &&
			bytes[0x147] == 0 && bytes[0x148] == 0 && bytes[0x149] == 0;
		if ((backup && !IsGameBoyMbc1BatteryCartridge(bytes)) || (!backup && !rom_only))
			return {ErrorCode::invalid_request, "expected a 32 KiB DMG or CGB-only ROM, or a bound 64 KiB DMG MBC1 cartridge with 8 KiB battery RAM"};
	}
	if (snes && (!IsSupportedLoRom(bytes) || bool(backup) != IsSnesBatteryCartridge(bytes)))
		return {ErrorCode::invalid_request, "expected standard NTSC LoROM, with a library binding for 8 KiB battery RAM"};
	if (nes && !(backup ? IsNesMmc1BatteryCartridge(bytes) : IsNesNromCartridge(bytes)))
		return {ErrorCode::invalid_request, "expected NTSC iNES NROM or bound NES 2.0 MMC1 with 8 KiB battery RAM"};
	if (pce && !cd && (bytes.size() > kPceMaximumRomBytes || bytes.size() % kPceRomBankBytes != 0))
		return {ErrorCode::invalid_request, "expected a headerless PC Engine HuCard up to 1 MiB"};
	// GBC is the first extension in slot 1. The second extension selects DMG.
	const std::uint16_t index = cd ? 0 : pce || nes ? 0x40 : (gameboy && !color ? 0x41 : 1);
	// The full-disc lane uses the board's external SDRAM for the BIOS
	// and CD expansion RAM. Announce it before loading BIOS bytes.
	pce_external_sdram_ = pce && bool(disc);
	Error error;
	if (pce_external_sdram_) {
		error = spi_.Exchange(kUserIoTarget, {0x31, 0x8001}, nullptr, deadline);
		if (error.ok()) error = Status(true, deadline);
		// Match MiSTer's default audio startup. AFILTER resets the
		// shell audio pipeline and selects its default coefficients.
		if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x39, 0}, nullptr, deadline);
	}
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x55, index}, nullptr, deadline);
	// MiSTer identifies SMS slot 1 with the .SMS extension. Its file
	// port consumes one byte per strobe, while Mega Drive consumes words.
	if (error.ok() && snes)
		error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e53, 0x4643}, nullptr, deadline);
	if (error.ok() && nes)
		error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e4e, 0x4553}, nullptr, deadline);
	if (error.ok() && pce && !cd)
		error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e50, 0x4345}, nullptr, deadline);
	if (error.ok() && cartridge_ == MisterCartridge::master_system)
		error = spi_.Exchange(kFileIoTarget, {0x56, 0x2e53, 0x4d53}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	if (error.ok() && snes) error = spi_.Exchange(kFileIoTarget, SnesUploadHeader(bytes.size(), backup != nullptr), nullptr, deadline);
	for (std::size_t offset = rom_offset; error.ok() && offset < rom_end;) {
		std::vector<std::uint16_t> words{0x54};
		const auto end = std::min(rom_end, offset + 4096);
		words.reserve(1 + (end - offset + (wide ? 1 : 0)) / (wide ? 2 : 1));
		while (offset < end) {
			std::uint16_t word = bytes[offset++];
			if (wide && offset < end) word |= std::uint16_t(bytes[offset++]) << 8;
			words.push_back(word);
		}
		error = spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	// TGFX16 loads all 260 sectors, even with Memory Base 128 disabled.
	// Its ordinary save writes only the first four internal BRAM sectors.
	std::vector<std::uint8_t> pce_restore;
	if (error.ok() && pce && backup) {
		pce_restore = *backup;
		pce_restore.resize(kPceBackupBytes + (128u << 10), 0xff);
	}
	if (error.ok() && backup) {
		const auto mount_size = pce ? pce_restore.size() : backup->size();
		error = spi_.Exchange(kUserIoTarget, {0x1d, std::uint16_t(mount_size), std::uint16_t(mount_size >> 16), 0, 0}, nullptr, deadline);
		if (error.ok()) error = spi_.Exchange(kUserIoTarget, {0x1c, 1}, nullptr, deadline);
	}
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	if (error.ok() && backup) error = TransferBackup(true, pce ? pce_restore : *backup, deadline);
	// CD enable is cleared during the BIOS download and latched by the
	// stock shell's separate nonzero mount notification after file end.
	if (error.ok() && cd) error = spi_.Exchange(kUserIoTarget, {0x1d, 1, 0, 0, 0}, nullptr, deadline);
	if (error.ok() && cd) error = spi_.Exchange(kUserIoTarget, {0x1c, 1}, nullptr, deadline);
	if (error.ok()) ObserveVideo(spi_, CoreName(), "before_release", deadline);
	if (error.ok()) error = Status(false, deadline);
	if (error.ok() && cd) {
		disc_ = std::move(disc);
		if (!disc_) disc_.reset(new MisterPceCd(spi_, bytes));
		error = StartDisc();
	}
	cartridge_loaded_ = error.ok();
	backup_mounted_ = cartridge_loaded_ && backup != nullptr;
	transfer_failed_ = !error.ok();
	return error;
}

} // namespace native
} // namespace mister
