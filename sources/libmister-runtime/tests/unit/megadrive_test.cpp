// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_cartridge.hpp"
#include "native/hardware.hpp"
#include "native/sha256.hpp"
#include <unistd.h>
#include <algorithm>
#include <cassert>
#include <chrono>
#include <cstdio>
#include <utility>

using namespace mister;
using namespace mister::native;
namespace {
class Wire final : public Spi {
public:
	bool match = true, fail_data = false;
	bool fail_synchronize = false;
	int fail_command = -1;
	bool narrow_backup = false;
	std::string core_name = "MegaDrive;";
	std::vector<std::vector<std::uint16_t>> requests;
	std::vector<std::uint16_t> ram = std::vector<std::uint16_t>(32768);
	unsigned sector = 0, direction = 1;
	std::atomic<unsigned> cd_polls{0};
	std::vector<std::uint16_t> cd_request = std::vector<std::uint16_t>(8);
	unsigned wrong_lba_sector = ~0u, short_read_sector = ~0u;
	Error SynchronizeCore(std::uint64_t) override {
		return fail_synchronize ? Error{ErrorCode::io_failed, "sync failed"} : Error{};
	}
	Error Exchange(std::uint8_t target, const std::vector<std::uint16_t>& words,
		std::vector<std::uint16_t>* response, std::uint64_t) override
	{
		requests.push_back(words);
		assert(target == (words[0] >= 0x53 && words[0] <= 0x56 ? kFileIoTarget : kUserIoTarget));
		if (words[0] == fail_command) {
			fail_command = -1;
			return {ErrorCode::io_failed, "injected setup failure"};
		}
		if (response && words[0] != 0x14) {
			response->assign(words.size(), 0);
		} else if (response) {
			const std::string name = match ? core_name : "OtherCore;";
			response->assign(1, 0);
			response->insert(response->end(), name.begin(), name.end());
			response->resize(words.size());
		}
		if (words[0] == 0x34) {
			*response = cd_request;
			++cd_polls;
		}
		if (words[0] == 0x1e && words.size() > 2 && (words[2] == 2 || (words[1] & (0x80 | 0x400 | 0x2000)))) {
			direction = 2;
			sector = 0;
		}
		if (words == std::vector<std::uint16_t>{0x1c, 1}) {
			direction = 1;
			sector = 0;
		}
		if (words[0] == 0x16) {
			assert(response && sector < ram.size() / (narrow_backup ? 512 : 256));
			*response = {std::uint16_t(0x8000 | direction), 0, std::uint16_t(sector + (sector == wrong_lba_sector)), 0};
		}
		if (words[0] == 0x17 || words[0] == 0x18) {
			const auto count = narrow_backup ? 512 : 256;
			assert(words.size() == 1u + count && sector < ram.size() / count);
			auto data = ram.begin() + count * sector++;
			if (words[0] == 0x17) std::copy(words.begin()+1, words.end(), data);
			else {
				std::copy(data, data+count, response->begin()+1);
				if (sector - 1 == short_read_sector) response->pop_back();
			}
		}
		if (fail_data && words.front() == 0x54) return {ErrorCode::io_failed, "timeout"};
		return {};
	}
};
}

namespace {
void TestIdentifyFailureQuiesce()
{
	struct Variant { MisterCartridge cartridge; const char* name; };
	const Variant variants[] = {
		{MisterCartridge::megadrive, "MegaDrive;"},
		{MisterCartridge::master_system, "SMS;"},
		{MisterCartridge::gameboy, "GAMEBOY;"},
		{MisterCartridge::snes, "SNES;"},
		{MisterCartridge::nes, "NES;"},
		{MisterCartridge::pce, "TGFX16;"},
		{MisterCartridge::megacd, "MEGACD;"},
		{MisterCartridge::gba, "GBA;"},
	};
	for (const auto& variant : variants) {
		std::vector<int> failures = {0x1e, 0x20, 0x01, 0x26};
		if (variant.cartridge == MisterCartridge::pce || variant.cartridge == MisterCartridge::gba)
			failures.push_back(0x31);
		for (const int command : failures) {
			Wire wire;
			wire.core_name = variant.name;
			wire.fail_command = command;
			MisterCartridgeDriver driver(wire, variant.cartridge);
			const auto result = driver.Identify({}, 100);
			assert(result.error.code == ErrorCode::io_failed && result.safe_to_quiesce);
			const auto before = wire.requests.size();
			assert(!driver.Start({}, 100).error.ok());
			assert(!driver.SetButtons({}, 1, 100).error.ok());
			assert(wire.requests.size() == before);
			const auto quiesced = driver.Quiesce({}, 100);
			assert(quiesced.error.ok() && quiesced.mutation_attempted);
			assert(wire.requests.size() == before + 1);
			assert(wire.requests.back()[0] == 0x1e && (wire.requests.back()[1] & 1));
			driver.BeginSession();
			const auto after = wire.requests.size();
			assert(!driver.Quiesce({}, 100).error.ok());
			assert(wire.requests.size() == after);
		}
	}

	// An unverified or newly mismatched identity must not inherit cleanup
	// authority from a previous successful session.
	for (int failure = 0; failure != 3; ++failure) {
		Wire wire;
		MisterCartridgeDriver driver(wire, MisterCartridge::megadrive);
		assert(driver.Identify({}, 100).error.ok());
		if (failure == 0) wire.fail_synchronize = true;
		if (failure == 1) wire.fail_command = 0x14;
		if (failure == 2) wire.match = false;
		const auto result = driver.Identify({}, 100);
		assert(!result.error.ok() && !result.safe_to_quiesce);
		const auto before = wire.requests.size();
		assert(!driver.Quiesce({}, 100).error.ok());
		assert(wire.requests.size() == before);
	}
}

std::vector<std::uint8_t> PceCdImage()
{
	std::vector<std::uint8_t> image(kPceCdDiscOffset + 3 * kPceCdSectorBytes);
	const std::uint8_t header[] = {'F', 'E', 'S', 'P', 'C', 'D', '1', 0};
	std::copy(std::begin(header), std::end(header), image.begin());
	return image;
}

void TestPceCd()
{
	using Words = std::vector<std::uint16_t>;
	Wire wire;
	auto image = PceCdImage();
	assert(IsPceCdMedia(image));
	auto no_sectors = image;
	no_sectors.resize(kPceCdDiscOffset);
	assert(HasPceCdHeader(no_sectors) && !IsPceCdMedia(no_sectors));
	image.push_back(0);
	assert(!IsPceCdMedia(image));
	image.pop_back();
	image[kPceCdDiscOffset] = 0x12;
	image[kPceCdDiscOffset + 1] = 0x34;
	image[kPceCdDiscOffset + kPceCdSectorBytes] = 0x56;
	image[kPceCdDiscOffset + 2 * kPceCdSectorBytes] = 0x78;
	MisterPceCd cd(wire, image);

	wire.cd_request = {1, 0x02de, 1, 0, 0, 0, 0, 0};
	assert(cd.Poll(0, 100).ok());
	assert(wire.requests[1] == Words({0x55, 2}));
	assert(wire.requests[3] == Words({0x54, 0x8004, 0x0200, 0x0400}));
	assert(wire.requests.back() == Words({0x35, 0, 0}));

	wire.cd_request = {2, 0x08, 0, 3, 0, 0, 0, 0};
	assert(cd.Poll(1, 200).ok());
	assert(wire.requests.back().front() == 0x34);
	assert(cd.Poll(16, 200).ok());
	assert(wire.requests.back().front() == 0x34);
	assert(cd.Poll(17, 200).ok());
	const auto& pair = wire.requests[wire.requests.size() - 2];
	assert(pair.size() == 2050 && pair[1] == 0x9000);
	assert(pair[2] == 0x3412 && pair[1026] == 0x56);
	assert(cd.Poll(38, 200).ok());
	assert(wire.requests.back().front() == 0x34);

	wire.cd_request = {3, 0, 0, 0, 0, 0, 0, 2};
	assert(cd.Poll(39, 200).ok());
	const auto& final = wire.requests[wire.requests.size() - 2];
	assert(final.size() == 1026 && final[1] == 0x8800 && final[2] == 0x78);
	assert(cd.Poll(55, 200).ok());
	assert(wire.requests.back().front() == 0x34);
	wire.cd_request = {4, 0, 0, 0, 0, 0, 0, 2};
	assert(cd.Poll(56, 200).ok());
	assert(wire.requests.back() == Words({0x35, 0, 0}));
	wire.cd_request = {5, 0x08, 0x0200, 2, 0, 0, 0, 0};
	assert(cd.Poll(57, 200).ok());
	assert(wire.requests.back() == Words({0x35, 1, 0}));
	wire.cd_request = {6, 0x03, 0, 0, 0, 0, 0, 0};
	assert(cd.Poll(58, 200).ok());
	const auto& sense = wire.requests[wire.requests.size() - 3];
	assert(sense[3] == 5 && sense[8] == 0x21);

	// Reset cancels an outstanding multi-sector read and its completion.
	wire.cd_request = {7, 0x08, 0, 3, 0, 0, 0, 0};
	assert(cd.Poll(70, 200).ok());
	assert(cd.Poll(86, 200).ok());
	wire.cd_request = {8, 0, 0, 0, 0, 0, 0, 0xff};
	assert(cd.Poll(90, 200).ok());
	wire.cd_request = {9, 0, 0, 0, 0, 0, 0, 2};
	wire.requests.clear();
	assert(cd.Poll(105, 200).ok());
	assert(wire.requests.size() == 1);

	wire.fail_data = true;
	wire.cd_request = {10, 0x08, 0, 1, 0, 0, 0, 0};
	assert(cd.Poll(110, 200).ok());
	assert(!cd.Poll(126, 200).ok());
	assert(wire.requests.back() == Words({0x53, 0}));
}

class TestCdClock final : public Clock {
public:
	std::uint64_t NowMs() const override
	{
		return std::chrono::duration_cast<std::chrono::milliseconds>(
			std::chrono::steady_clock::now().time_since_epoch()).count();
	}
};

void TestGbaDdrDownload()
{
	Wire wire;
	wire.core_name = "GBA;";
	MisterCartridgeDriver driver(wire, MisterCartridge::gba);
	assert(driver.Identify({}, 100).error.ok());
	assert((wire.requests[1] == std::vector<std::uint16_t>{0x31, 0}));
	assert(wire.requests[2][1] == 0x8001);
	std::vector<std::uint8_t> rom(kGbaDiagnosticBytes);
	rom[0xb2] = 0x96;
	bool staged = false;
	auto stage = [&]() -> Error {
		staged = true;
		assert((wire.requests.back() == std::vector<std::uint16_t>{0x53, 0xff, 32768, 0}));
		return {};
	};
	wire.requests.clear();
	assert(!driver.LoadGba(rom, stage, nullptr, 100).ok());
	assert(!staged && wire.requests.empty());
	rom[0xbd] = 0x51;
	assert(driver.LoadGba(rom, stage, nullptr, 100).ok());
	assert(staged && wire.requests.size() == 6);
	assert((wire.requests[4] == std::vector<std::uint16_t>{0x53, 0}));
	assert(wire.requests[5][0] == 0x1e && wire.requests[5][1] == 0x8000);
}

void TestGbaSram()
{
	using Words = std::vector<std::uint16_t>;
	Wire wire;
	wire.core_name = "GBA;";
	wire.ram.resize(257 * 256);
	MisterCartridgeDriver driver(wire, MisterCartridge::gba);
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	std::vector<std::uint8_t> rom(kGbaRetailRomBytes);
	rom[0xb2] = 0x96;
	rom[0xbd] = 0x51;
	std::vector<std::uint8_t> backup(kGbaBackupBytes, 0x34);
	backup[1] = 0x12;
	bool staged = false;
	auto stage = [&]() -> Error {
		staged = true;
		assert(wire.requests.back() == Words({0x53, 0xff, 0, 128}));
		return {};
	};
	assert(!driver.LoadGba(rom, stage, nullptr, 100).ok());
	assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
	const std::string sram = "SRAM_V112";
	std::copy(sram.begin(), sram.end(), rom.begin() + 0x200);
	const std::string flash = "FLASH1M_V";
	std::copy(flash.begin(), flash.end(), rom.begin() + 0x300);
	assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(!staged && wire.requests.empty());
	std::fill_n(rom.begin() + 0x300, flash.size(), 0);
	const std::string rtc = "SIIRTC_V";
	std::copy(rtc.begin(), rtc.end(), rom.begin() + 0x300);
	assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(!staged && wire.requests.empty());
	std::fill_n(rom.begin() + 0x300, rtc.size(), 0);
	assert(driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(staged && wire.sector == 257);
	assert(wire.requests[4] == Words({0x53, 0}));
	assert(wire.requests[5] == Words({0x1d, 32768, 0, 0, 0}));
	assert(wire.requests[6] == Words({0x1c, 1}));
	assert(wire.requests[7][0] == 0x1e && wire.requests[7][1] == 0x9001);
	assert(wire.requests.back()[0] == 0x1e && wire.requests.back()[1] == 0x8000);
	assert(wire.ram.front() == 0x1234 && wire.ram[kGbaBackupBytes / 2 - 1] == 0x3434);
	assert(wire.ram[kGbaBackupBytes / 2] == 0xffff && wire.ram.back() == 0xffff);
	std::vector<std::uint8_t> read;
	const auto start = wire.requests.size();
	assert(driver.ReadBackup(&read, 100).ok());
	assert(wire.requests[start][0] == 0x1e && wire.requests[start][1] == 0xa000);
	assert(wire.sector == kGbaBackupBytes / 512 && read == backup);

	Wire interrupted;
	interrupted.core_name = "GBA;";
	interrupted.ram.resize(257 * 256);
	interrupted.wrong_lba_sector = 1;
	MisterCartridgeDriver retry(interrupted, MisterCartridge::gba);
	assert(retry.Identify({}, 100).error.ok());
	assert(!retry.LoadGba(rom, [] { return Error{}; }, &backup, 100).ok());
	assert(interrupted.requests.back() == Words({0x16, 0, 0, 0}));
	assert(!retry.ReadBackup(&read, 100).ok());
}

void TestGbaFlash()
{
	using Words = std::vector<std::uint16_t>;
	Wire wire;
	wire.core_name = "GBA;";
	wire.ram.resize(257 * 256);
	MisterCartridgeDriver driver(wire, MisterCartridge::gba);
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	std::vector<std::uint8_t> rom(kGbaFlashRomBytes);
	rom[0xb2] = 0x96;
	rom[0xbd] = 0x51;
	const std::string flash = "FLASH1M_V103";
	std::copy(flash.begin(), flash.end(), rom.begin() + 0x300);
	std::vector<std::uint8_t> backup(kGbaFlashBytes, 0xff);
	backup[kGbaFlashBytes / 2] = 0x12;
	backup.back() = 0x34;
	bool staged = false;
	auto stage = [&]() -> Error {
		staged = true;
		assert(wire.requests.back() == Words({0x53, 0xff, 0, 256}));
		return {};
	};
	const std::vector<std::uint8_t> sram(kGbaBackupBytes, 0xff);
	assert(!driver.LoadGba(rom, stage, &sram, 100).ok());
	for (const std::string marker : {"SIIRTC_V", "SRAM_V", "EEPROM_V", "FLASH512_V"}) {
		std::copy(marker.begin(), marker.end(), rom.begin() + 0x400);
		assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
		std::fill_n(rom.begin() + 0x400, marker.size(), 0);
	}
	assert(!staged && wire.requests.empty());
	assert(driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(staged && wire.sector == 257);
	assert(wire.requests[5] == Words({0x1d, 0, 2, 0, 0}));
	assert(wire.ram[kGbaFlashBytes / 4] == 0xff12);
	assert(wire.ram[kGbaFlashBytes / 2 - 1] == 0x34ff);
	assert(wire.ram[kGbaFlashBytes / 2] == 0xffff && wire.ram.back() == 0xffff);
	std::vector<std::uint8_t> read;
	assert(driver.ReadBackup(&read, 100).ok());
	assert(wire.sector == 256 && read == backup);
}

void TestGbaFlashRtc()
{
	using Words = std::vector<std::uint16_t>;
	class RtcClock final : public Clock {
	public:
		std::time_t seconds = 0x6932c8e5;
		int year_since_1900 = 126;
		std::uint64_t NowMs() const override { return 0; }
		bool WallTime(std::time_t* now, std::tm* local) const override {
			*now = seconds;
			local->tm_year = year_since_1900;
			local->tm_mon = 11;
			local->tm_mday = 5;
			local->tm_wday = 6;
			local->tm_hour = 19;
			local->tm_min = 31;
			local->tm_sec = 17;
			return true;
		}
	} clock;
	Wire wire;
	wire.core_name = "GBA;";
	wire.ram.resize(kGbaFlashRtcBytes / 2);
	MisterCartridgeDriver driver(wire, MisterCartridge::gba, &clock);
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	std::vector<std::uint8_t> rom(kGbaFlashRomBytes);
	std::copy_n("BPEE", 4, rom.begin() + 0xac);
	rom[0xb2] = 0x96;
	rom[0xbd] = 0xe7;
	for (unsigned i = 0xa0; i < 0xbd; ++i) rom[0xbd] -= rom[i];
	std::copy_n("FLASH1M_V103", 12, rom.begin() + 0x300);
	std::copy_n("SIIRTC_V001", 11, rom.begin() + 0x400);
	assert(GbaBackupSize(rom) == kGbaFlashRtcBytes);
	const auto stage = [] { return Error{}; };
	std::vector<std::uint8_t> backup(kGbaFlashBytes, 0xff);
	assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
	backup.resize(kGbaFlashRtcBytes, 0xff);
	backup[0] = 7;
	assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(wire.requests.empty());
	backup[0] = 0xff;
	clock.seconds = 5;
	clock.year_since_1900 = 70;
	const auto unsynced_fresh_clock = driver.LoadGba(rom, stage, &backup, 100);
	assert(unsynced_fresh_clock.code == ErrorCode::io_failed &&
		unsynced_fresh_clock.message == "GBA RTC needs a synchronized kit wall clock");
	assert(wire.requests.empty());
	clock.seconds = 0x6932c8e5;
	clock.year_since_1900 = 126;
	assert(driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(wire.requests[5] == Words({0x24, 0xc8e5, 0x6932}));
	assert(wire.requests[6] == Words({0x1d, 512, 2, 0, 0}));
	assert(wire.requests[8][0] == 0x1e && (wire.requests[8][1] & 0x1001) == 0x1001);
	assert(wire.sector == 257);
	const Words rtc = {0x5254, 0x5897, 0x42e6, 0x949a, 0xcb23, 0x1a4};
	assert(std::equal(rtc.begin(), rtc.end(), wire.ram.begin() + kGbaFlashBytes / 2));
	wire.ram[100] = 0x4321;
	std::vector<std::uint8_t> read;
	assert(driver.ReadBackup(&read, 100).ok() && wire.sector == 257);
	assert(HasGbaRtcFooter(read) && read[200] == 0x21);
	wire.ram[kGbaFlashBytes / 2] = 0;
	auto verified = read;
	assert(!driver.ReadBackup(&read, 100).ok() && read == verified);

	driver.BeginSession();
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	clock.seconds = 5;
	clock.year_since_1900 = 70;
	const auto unsynced_saved_clock = driver.LoadGba(rom, stage, &read, 100);
	assert(unsynced_saved_clock.code == ErrorCode::io_failed &&
		unsynced_saved_clock.message == "GBA RTC needs a synchronized kit wall clock");
	assert(wire.requests.empty());

	driver.BeginSession();
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	clock.year_since_1900 = 126;
	clock.seconds = 0x6932c8e5;
	clock.seconds += 300;
	assert(driver.LoadGba(rom, stage, &read, 100).ok());
	assert(wire.requests[5] == Words({0x24, 0xca11, 0x6932}));
	assert(std::equal(rtc.begin(), rtc.end(), wire.ram.begin() + kGbaFlashBytes / 2));
	assert(wire.ram[100] == 0x4321);

	driver.BeginSession();
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	wire.fail_command = 0x24;
	assert(!driver.LoadGba(rom, stage, &read, 100).ok());
	assert(wire.requests.back() == Words({0x24, 0xca11, 0x6932}));
	assert(!driver.ReadBackup(&read, 100).ok());
}

void TestGbaEeprom()
{
	using Words = std::vector<std::uint16_t>;
	Wire wire;
	wire.core_name = "GBA;";
	wire.ram.resize(257 * 256);
	MisterCartridgeDriver driver(wire, MisterCartridge::gba);
	assert(driver.Identify({}, 100).error.ok());
	wire.requests.clear();
	std::vector<std::uint8_t> rom(kGbaFlashRomBytes);
	rom[0xb2] = 0x96;
	rom[0xbd] = 0x51;
	const std::string eeprom = "EEPROM_V124";
	std::copy(eeprom.begin(), eeprom.end(), rom.begin() + 0x300);
	std::vector<std::uint8_t> backup(kGbaEepromBytes, 0xff);
	backup[0] = 0x56;
	backup.back() = 0x78;
	auto stage = [] { return Error{}; };
	for (const std::string marker : {"SIIRTC_V", "SRAM_V", "FLASH1M_V"}) {
		std::copy(marker.begin(), marker.end(), rom.begin() + 0x400);
		assert(!driver.LoadGba(rom, stage, &backup, 100).ok());
		std::fill_n(rom.begin() + 0x400, marker.size(), 0);
	}
	const std::vector<std::uint8_t> short_eeprom(512, 0xff);
	assert(!driver.LoadGba(rom, stage, &short_eeprom, 100).ok());
	assert(wire.requests.empty());
	assert(driver.LoadGba(rom, stage, &backup, 100).ok());
	assert(wire.requests[5] == Words({0x1d, 8192, 0, 0, 0}));
	assert(wire.sector == 257 && wire.ram[0] == 0xff56);
	assert(wire.ram[kGbaEepromBytes / 2 - 1] == 0x78ff);
	assert(wire.ram[kGbaEepromBytes / 2] == 0xffff && wire.ram.back() == 0xffff);
	std::vector<std::uint8_t> read;
	assert(driver.ReadBackup(&read, 100).ok());
	assert(wire.sector == 16 && read == backup);
}

void TestMegaCdLeadIn()
{
	constexpr unsigned offset = 16 + 12 + kMegaCdBiosBytes;
	std::vector<std::uint8_t> image(offset + kRawSectorBytes);
	const std::uint8_t header[] = {
		'F', 'E', 'S', 'M', 'C', 'D', '1', 0,
		1, 0, 0, 0, 1, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0,
	};
	std::copy(std::begin(header), std::end(header), image.begin());
	image[offset + 16] = 0x53;
	image[offset + 17] = 0x45;
	char path[] = "/tmp/fes-test-megacd-disc-XXXXXX";
	const int fd = mkstemp(path);
	assert(fd >= 0);
	assert(write(fd, image.data(), image.size()) == static_cast<ssize_t>(image.size()));
	assert(close(fd) == 0);

	TestCdClock clock;
	Sha256 hash;
	hash.Update(image.data(), image.size());
	std::vector<std::uint8_t> bios;
	std::unique_ptr<RawCdFile> media;
	assert(RawCdFile::Open("FESMCD1", kMegaCdBiosBytes, path, image.size(),
		Sha256Hex(hash.Final()), clock, clock.NowMs() + 2000, &bios, &media).ok());
	assert(unlink(path) == 0 && media && bios.size() == kMegaCdBiosBytes);

	Wire wire;
	// PLAY at 00:01:73 requests two lead-in sectors before the program area.
	wire.cd_request = {1, 0, 0x0003, 0x3710, 0x4000};
	MisterMegaCd cd(wire, std::move(media));
	for (unsigned tick = 0; tick != 17; ++tick)
		assert(cd.Poll(tick * 14, 1000).ok());
	std::vector<std::vector<std::uint16_t>> sectors;
	for (const auto& words : wire.requests) {
		if (words[0] == 0x54) sectors.push_back(words);
	}
	assert(sectors.size() == 3);
	assert(sectors[0].size() == 1 + kRawSectorBytes / 2);
	assert(sectors[0][7] == 0x0100 && sectors[0][8] == 0x0173 && sectors[0][9] == 0);
	assert(sectors[1][7] == 0x0100 && sectors[1][8] == 0x0174 && sectors[1][9] == 0);
	assert(sectors[2][7] == 0x0200 && sectors[2][8] == 0x0100 && sectors[2][9] == 0x4553);
}

void TestPceRawDisc()
{
	constexpr unsigned sector = 2352;
	constexpr unsigned offset = 16 + 3 * 12 + kPceCdBiosBytes;
	std::vector<std::uint8_t> image(offset + 6 * sector);
	const std::uint8_t header[] = {
		'F', 'E', 'S', 'P', 'C', 'D', '2', 0,
		3, 0, 0, 0, 6, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0,
		4, 0, 0, 0, 4, 0, 0, 0, 0, 0, 0, 0,
	};
	std::copy(std::begin(header), std::end(header), image.begin());
	image[offset + sector + 16] = 0x52;
	image[offset + 2 * sector + 16] = 0x32;
	image[offset + 3 * sector + 16] = 0x43;
	image[offset + 4 * sector] = 0x34;
	image[offset + 4 * sector + 1] = 0x12;
	image[offset + 5 * sector] = 0x56;
	char path[] = "/tmp/fes-test-pce-disc-XXXXXX";
	const auto fd = mkstemp(path);
	assert(fd >= 0);
	assert(write(fd, image.data(), image.size()) == static_cast<ssize_t>(image.size()));
	assert(close(fd) == 0);
	Sha256 hash;
	hash.Update(image.data(), image.size());

	using Words = std::vector<std::uint16_t>;
	Wire wire;
	TestCdClock clock;
	std::vector<std::uint8_t> bios;
	std::unique_ptr<MisterPceCd> cd;
	const auto deadline = clock.NowMs() + 2000;
	assert(!MisterPceCd::OpenRaw(wire, path, image.size(), std::string(64, '0'),
		clock, deadline, &bios, &cd).ok());
	assert(!cd);
	assert(MisterPceCd::OpenRaw(wire, path, image.size(), Sha256Hex(hash.Final()),
		clock, deadline, &bios, &cd).ok());
	assert(cd && bios.size() == kPceCdDiscOffset);
	assert(unlink(path) == 0);

	wire.cd_request = {1, 0x02de, 2, 0, 0, 0, 0, 0};
	assert(cd->Poll(0, 100).ok());
	assert(wire.requests[3] == Words({0x54, 0x8004, 0x0200, 0x0401}));
	assert(wire.requests.back() == Words({0x35, 0, 0}));

	wire.cd_request = {3, 0x08, 0x0100, 3, 0, 0, 0, 0x8000};
	assert(cd->Poll(2, 100).ok());
	assert(cd->Poll(18, 100).ok());
	const auto& first = wire.requests[wire.requests.size() - 2];
	assert(first.size() == 1026 && first[1] == 0x8800 && first[2] == 0x52);
	assert(cd->Poll(34, 100).ok());
	assert(wire.requests.back() == Words({0x34, 0, 0, 0, 0, 0, 0, 0}));
	wire.cd_request = {4, 0, 0, 0, 0, 0, 0, 2};
	assert(cd->Poll(35, 100).ok());
	const auto& second = wire.requests[wire.requests.size() - 2];
	assert(second.size() == 1026 && second[1] == 0x8800 && second[2] == 0x32);
	wire.cd_request = {5, 0, 0, 0, 0, 0, 0, 2};
	assert(cd->Poll(51, 200).ok());
	const auto& third = wire.requests[wire.requests.size() - 2];
	assert(third.size() == 1026 && third[1] == 0x8800 && third[2] == 0x43);
	wire.cd_request = {6, 0, 0, 0, 0, 0, 0, 2};
	assert(cd->Poll(67, 200).ok());
	assert(wire.requests.back() == Words({0x35, 0, 0}));

	// Play track three. The first tick primes the stock core with two
	// un-swapped 2352-byte audio sectors, each followed by subcode.
	wire.cd_request = {7, 0x03d8, 3, 0, 0, 0x8000, 0, 0x8000};
	assert(cd->Poll(68, 200).ok());
	wire.requests.clear();
	assert(cd->Poll(82, 200).ok());
	assert(wire.requests.size() == 17);
	assert(wire.requests[1] == Words({0x55, 3}));
	assert(wire.requests[3].size() == 1178 && wire.requests[3][1] == sector && wire.requests[3][2] == 0x1234);
	assert(wire.requests[5] == Words({0x55, 4}));
	assert(wire.requests[7][1] == 98 && wire.requests[7][2] == 0x8000);
	assert(wire.requests[11][2] == 0x56);

	wire.cd_request = {8, 0xda, 0, 0, 0, 0, 0, 0};
	wire.requests.clear();
	assert(cd->Poll(86, 200).ok());
	assert(wire.requests.size() == 2 && wire.requests.back() == Words({0x35, 0, 0}));
	wire.cd_request = {9, 0x08, 0x0300, 1, 0, 0, 0, 0};
	assert(cd->Poll(87, 200).ok());
	wire.requests.clear();
	assert(cd->Poll(128, 200).ok());
	assert(wire.requests.size() == 1);
	assert(cd->Poll(129, 200).ok());
	assert(wire.requests[wire.requests.size() - 2][2] == 0x43);
	wire.cd_request = {10, 0, 0, 0, 0, 0, 0, 2};
	assert(cd->Poll(145, 500).ok());
	assert(wire.requests.back() == Words({0x35, 0, 0}));

	// Setting the end immediately after a silent start leaves the
	// original seek period in effect before the first sound sector.
	wire.cd_request = {11, 0x00d8, 3, 0, 0, 0x8000, 0, 0};
	assert(cd->Poll(146, 500).ok());
	wire.cd_request = {12, 0x03d9, 4, 0, 0, 0x8000, 0, 0};
	assert(cd->Poll(160, 500).ok());
	wire.requests.clear();
	assert(cd->Poll(372, 500).ok());
	assert(wire.requests.size() == 1);
	assert(cd->Poll(373, 500).ok());
	assert(wire.requests.size() == 18 && wire.requests[2] == Words({0x55, 3}));

	// The raw FIFO can hold the tail sector while the previous one
	// finishes. A lost drain hint cannot block a command indefinitely.
	wire.cd_request = {13, 0x08, 0x0200, 2, 0, 0, 0, 0x8000};
	assert(cd->Poll(400, 600).ok());
	assert(cd->Poll(416, 600).ok());
	wire.requests.clear();
	assert(cd->Poll(471, 600).ok());
	assert(wire.requests.size() == 1);
	assert(cd->Poll(472, 600).ok());
	assert(wire.requests[4][2] == 0x43);
	assert(cd->Poll(488, 600).ok());
	assert(wire.requests.back() == Words({0x34, 0, 0, 0, 0, 0, 0, 0}));
	assert(cd->Poll(528, 600).ok());
	assert(wire.requests.back() == Words({0x35, 0, 0}));
}

void TestPceCdLifecycle()
{
	TestCdClock clock;
	Wire wire;
	wire.core_name = "TGFX16;";
	MisterCartridgeDriver driver(wire, MisterCartridge::pce, &clock);
	const CoreDriverContext context;
	const auto deadline = clock.NowMs() + 2000;
	driver.BeginSession();
	assert(driver.Identify(context, deadline).error.ok());
	assert(driver.LoadCartridge(PceCdImage(), nullptr, deadline).ok());
	while (wire.cd_polls == 0 && clock.NowMs() < deadline)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(wire.cd_polls != 0);

	assert(driver.Quiesce(context, clock.NowMs() + 2000).error.ok());
	assert(wire.requests.back()[0] == 0x1e && (wire.requests.back()[1] & 1));
	const auto stopped_polls = wire.cd_polls.load();
	driver.BeginSession();
	assert(driver.Identify(context, clock.NowMs() + 2000).error.ok());
	assert(driver.LoadMedia(std::vector<std::uint8_t>(kPceRomBankBytes),
		clock.NowMs() + 2000).ok());
	assert(driver.Quiesce(context, clock.NowMs() + 2000).error.ok());
	assert(wire.cd_polls == stopped_polls);
}
}

int main()
{
	TestIdentifyFailureQuiesce();
	TestPceCd();
	TestPceCdLifecycle();
	TestPceRawDisc();
	TestMegaCdLeadIn();
	TestGbaDdrDownload();
	TestGbaSram();
	TestGbaFlash();
	TestGbaFlashRtc();
	TestGbaEeprom();
	Wire wire;
	MisterCartridgeDriver driver(wire, MisterCartridge::megadrive);
	CoreDriverContext context;
	wire.match = false;
	assert(!driver.Identify(context, 100).error.ok());
	assert(!driver.SetButtons(context, 1, 100).error.ok());
	assert(wire.requests.size() == 1);
	wire.match = true;
	driver.BeginSession();
	assert(driver.Identify(context, 100).error.ok());
	assert(wire.requests[wire.requests.size() - 3].front() == 0x20);
	assert((wire.requests[wire.requests.size() - 2] == std::vector<std::uint16_t>{1, 0}));
	assert((wire.requests.back() == std::vector<std::uint16_t>{0x26, 0}));
	assert(driver.Start(context, 100).error.ok());
	wire.fail_data = true;
	assert(!driver.LoadMedia({0, 1}, 100).ok());
	assert(wire.requests.back().front() == 0x54);
	assert(!driver.LoadMedia({2, 3}, 100).ok());
	assert(driver.Quiesce(context, 100).error.ok());
	assert(wire.requests.back()[1] == 1);
	driver.BeginSession();
	wire.fail_data = false;
	assert(driver.Identify(context, 100).error.ok());
	wire.requests.clear();
	assert(driver.LoadMedia({0x12, 0x34, 0xab}, 100).ok());
	assert(wire.requests.size() == 7);
	assert((wire.requests[0] == std::vector<std::uint16_t>{0x55, 1}));
	assert((wire.requests[2] == std::vector<std::uint16_t>{0x54, 0x3412, 0xab}));
	assert((wire.requests[3] == std::vector<std::uint16_t>{0x53, 0}));
	assert(wire.requests[4].front() == 0x23 && wire.requests[5].front() == 0x42);
	assert(wire.requests[6][0] == 0x1e && wire.requests[6][1] == 0);
	assert(driver.SetButtons(context, 1, 100).error.ok());
	assert((wire.requests.back() == std::vector<std::uint16_t>{2, 1}));
	assert(!driver.LoadMedia({1, 2}, 100).ok());
	driver.BeginSession();
	assert(driver.Identify(context, 100).error.ok());
	std::vector<std::uint8_t> image(MisterCartridgeDriver::BackupBytes);
	for (unsigned i = 0; i < image.size(); ++i) image[i] = (i >> 8) ^ i;
	assert(driver.LoadCartridge({0,1}, &image, 100).ok());
	assert(wire.sector == 128);
	wire.ram[19413] = 0x95ab;
	image[38826] = 0xab;
	image[38827] = 0x95;
	std::vector<std::uint8_t> saved;
	assert(driver.ReadBackup(&saved, 100).ok());
	assert(saved == image && wire.sector == 128);
	Wire sms_wire;
	sms_wire.core_name = "SMS;";
	MisterCartridgeDriver sms(sms_wire, MisterCartridge::master_system);
	assert(sms.Identify(context, 100).error.ok());
	assert(!sms.LoadCartridge({0x12}, &image, 100).ok());
	sms_wire.requests.clear();
	assert(sms.LoadMedia({0x12, 0x34, 0xab}, 100).ok());
	assert((sms_wire.requests[1] == std::vector<std::uint16_t>{0x56, 0x2e53, 0x4d53}));
	assert((sms_wire.requests[3] == std::vector<std::uint16_t>{0x54, 0x12, 0x34, 0xab}));
	assert((sms_wire.requests[4] == std::vector<std::uint16_t>{0x53, 0}));
	assert(!sms.ReadBackup(&saved, 100).ok());
	Wire gb_wire;
	gb_wire.core_name = "GAMEBOY;";
	MisterCartridgeDriver gb(gb_wire, MisterCartridge::gameboy);
	assert(gb.Identify(context, 100).error.ok());
	gb_wire.requests.clear();
	assert(!gb.LoadMedia({0, 1}, 100).ok() && gb_wire.requests.empty());
	std::vector<std::uint8_t> gb_rom(32768);
	// Reject dual-mode, mapper, ROM size and cartridge RAM headers here.
	for (const auto& field : {std::pair<std::size_t, std::uint8_t>{0x143, 0x80},
		{0x147, 1}, {0x148, 1}, {0x149, 1}}) {
		gb_rom[field.first] = field.second;
		assert(!gb.LoadMedia(gb_rom, 100).ok() && gb_wire.requests.empty());
		gb_rom[field.first] = 0;
	}
	assert(!gb.LoadCartridge(gb_rom, &image, 100).ok() && gb_wire.requests.empty());
	gb_rom[0] = 0x12;
	gb_rom[1] = 0x34;
	assert(gb.LoadMedia(gb_rom, 100).ok());
	assert((gb_wire.requests.front() == std::vector<std::uint16_t>{0x55, 0x41}));
	assert(gb_wire.requests[2][0] == 0x54 && gb_wire.requests[2][1] == 0x3412);
	assert(gb_wire.requests.back()[1] == 0 && gb_wire.requests.back()[3] == 0x0400);
	gb.BeginSession();
	assert(gb.Identify(context, 100).error.ok());
	gb_wire.requests.clear();
	gb_rom[0x143] = 0xc0;
	gb_rom.push_back(0);
	assert(!gb.LoadMedia(gb_rom, 100).ok() && gb_wire.requests.empty());
	gb_rom.pop_back();
	gb_rom[0x149] = 2;
	assert(!gb.LoadMedia(gb_rom, 100).ok() && gb_wire.requests.empty());
	gb_rom[0x149] = 0;
	assert(!gb.LoadCartridge(gb_rom, &image, 100).ok() && gb_wire.requests.empty());
	assert(gb.LoadMedia(gb_rom, 100).ok());
	assert((gb_wire.requests.front() == std::vector<std::uint16_t>{0x55, 1}));
	assert(gb_wire.requests[2][0] == 0x54 && gb_wire.requests[2][1] == 0x3412);
	assert(gb_wire.requests.back()[1] == 0 && gb_wire.requests.back()[3] == 0x0400);
	assert(!gb.ReadBackup(&saved, 100).ok());
	gb.BeginSession();
	assert(gb.Identify(context, 100).error.ok());
	gb_wire.requests.clear();
	gb_rom[0x143] = 0;
	gb_rom.resize(kGameBoyMbc1RomBytes);
	gb_rom[0x147] = 3;
	gb_rom[0x148] = 1;
	gb_rom[0x149] = 2;
	std::vector<std::uint8_t> gb_backup(kGameBoyBackupBytes, 0xff);
	gb_backup.front() = 0x25;
	gb_backup.back() = 0xa2;
	assert(!gb.LoadMedia(gb_rom, 100).ok() && gb_wire.requests.empty());
	assert(gb.LoadCartridge(gb_rom, &gb_backup, 100).ok());
	assert(gb_wire.sector == 16 && gb_wire.ram[0] == 0xff25 && gb_wire.ram[4095] == 0xa2ff);
	const std::vector<std::uint16_t> mount_size{0x1d, 8192, 0, 0, 0};
	const auto mount = std::find(gb_wire.requests.begin(), gb_wire.requests.end(), mount_size);
	assert(mount != gb_wire.requests.end());
	assert((*(mount + 1) == std::vector<std::uint16_t>{0x1c, 1}));
	assert((*(mount + 2) == std::vector<std::uint16_t>{0x53, 0}));
	gb_wire.ram[1] = 0x3bfe;
	gb_backup[2] = 0xfe;
	gb_backup[3] = 0x3b;
	assert(gb.ReadBackup(&saved, 100).ok() && saved == gb_backup);
	assert(gb_wire.sector == 16 && gb_wire.requests.back()[1] == 0 && gb_wire.requests.back()[3] == 0x0400);
	// A short reply must leave the last complete image intact.
	gb_wire.short_read_sector = 7;
	gb_wire.ram[0] = 0x6789;
	assert(!gb.ReadBackup(&saved, 100).ok() && saved == gb_backup);
	assert(gb_wire.requests.back()[1] == 0);

	// An unexpected restore sector cannot release the CPU or expose a save.
	Wire misordered;
	misordered.core_name = "GAMEBOY;";
	misordered.wrong_lba_sector = 7;
	MisterCartridgeDriver interrupted(misordered, MisterCartridge::gameboy);
	assert(interrupted.Identify(context, 100).error.ok());
	misordered.requests.clear();
	assert(!interrupted.LoadCartridge(gb_rom, &gb_backup, 100).ok());
	assert(std::none_of(misordered.requests.begin(), misordered.requests.end(),
		[](const auto& request) { return request[0] == 0x1e && request[1] == 0; }));
	const auto sent = misordered.requests.size();
	assert(!interrupted.LoadCartridge(gb_rom, &gb_backup, 100).ok());
	assert(!interrupted.ReadBackup(&saved, 100).ok() && misordered.requests.size() == sent);
	Wire snes_wire;
	snes_wire.core_name = "SNES;";
	MisterCartridgeDriver snes(snes_wire, MisterCartridge::snes);
	assert(snes.Identify(context, 100).error.ok());
	snes_wire.requests.clear();
	std::vector<std::uint8_t> lorom(kSnesMinimumRomBytes);
	lorom[0] = 0x12;
	lorom[1] = 0x34;
	lorom[0x7fd5] = 0x21;
	lorom[0x7ffd] = 0x80;
	assert(!snes.LoadMedia(lorom, 100).ok() && snes_wire.requests.empty());
	lorom[0x7fd5] = 0x20;
	lorom[0x7fd9] = 2;
	assert(!snes.LoadMedia(lorom, 100).ok() && snes_wire.requests.empty());
	lorom[0x7fd9] = 1;
	lorom.resize(kSnesMinimumRomBytes + 512);
	assert(!snes.LoadMedia(lorom, 100).ok() && snes_wire.requests.empty());
	lorom.resize(kSnesMinimumRomBytes);
	assert(snes.LoadMedia(lorom, 100).ok());
	assert(snes_wire.requests.at(3).at(1) == 5);
	assert(snes_wire.sector == 0 && !snes.ReadBackup(&saved, 100).ok());

	snes.BeginSession();
	assert(snes.Identify(context, 100).error.ok());
	snes_wire.requests.clear();
	lorom[0x7fd6] = 2;
	lorom[0x7fd8] = 3;
	assert(IsSnesBatteryCartridge(lorom));
	assert(!snes.LoadMedia(lorom, 100).ok() && snes_wire.requests.empty());
	std::vector<std::uint8_t> snes_backup(kSnesBackupBytes, 0xff);
	snes_backup.back() = 0x93;
	assert(snes.LoadCartridge(lorom, &snes_backup, 100).ok());
	const auto& prefix = snes_wire.requests.at(3);
	assert(prefix.size() == 257 && prefix[0] == 0x54 && prefix[1] == 0x35);
	assert(prefix[3] == 0x7fc0 && prefix[5] == 0x8000);
	assert(snes_wire.requests.at(4)[1] == 0x3412);
	assert(snes_wire.sector == 16 && snes_wire.ram[4095] == 0x93ff);
	snes_wire.ram[0] = 0xb36d;
	snes_backup[0] = 0x6d;
	snes_backup[1] = 0xb3;
	assert(snes.ReadBackup(&saved, 100).ok() && saved == snes_backup);
	assert(snes_wire.sector == 16 && snes_wire.requests.back()[1] == 0);
	Wire nes_wire;
	nes_wire.core_name = "NES;";
	nes_wire.narrow_backup = true;
	MisterCartridgeDriver nes(nes_wire, MisterCartridge::nes);
	assert(nes.Identify(context, 100).error.ok());
	std::vector<std::uint8_t> ines(kNesMaximumRomBytes);
	const std::vector<std::uint8_t> header{'N', 'E', 'S', 0x1a, 2, 1};
	std::copy(header.begin(), header.end(), ines.begin());
	nes_wire.requests.clear();
	ines[6] = 4;
	assert(!nes.LoadMedia(ines, 100).ok() && nes_wire.requests.empty());
	ines[6] = 0;
	assert(nes.LoadMedia(ines, 100).ok());
	assert((nes_wire.requests[0] == std::vector<std::uint16_t>{0x55, 0x40}));
	assert((nes_wire.requests[1] == std::vector<std::uint16_t>{0x56, 0x2e4e, 0x4553}));
	assert(nes_wire.requests[3][1] == 'N' && nes_wire.requests[3][2] == 'E');
	assert(!nes.ReadBackup(&saved, 100).ok());
	nes.BeginSession();
	assert(nes.Identify(context, 100).error.ok());
	ines[6] = 0x12;
	ines[7] = 8;
	ines[10] = 0x70;
	assert(IsNesMmc1BatteryCartridge(ines));
	assert(!nes.LoadMedia(ines, 100).ok());
	std::vector<std::uint8_t> nes_backup(kNesBackupBytes, 0xff);
	nes_backup.back() = 0xa7;
	assert(nes.LoadCartridge(ines, &nes_backup, 100).ok());
	assert(nes_wire.sector == 16 && nes_wire.ram[8191] == 0xa7);
	nes_wire.ram[512] = 0x6d;
	nes_backup[512] = 0x6d;
	assert(nes.ReadBackup(&saved, 100).ok() && saved == nes_backup);
	assert(nes_wire.sector == 16 && nes_wire.requests.back()[1] == 0);
	Wire pce_wire;
	pce_wire.core_name = "TGFX16;";
	MisterCartridgeDriver pce(pce_wire, MisterCartridge::pce);
	assert(pce.Identify(context, 100).error.ok());
	assert((pce_wire.requests[1] == std::vector<std::uint16_t>{0x31, 0}));
	assert(pce_wire.requests[2][0] == 0x1e && pce_wire.requests[2][1] == 0x41);
	std::vector<std::uint8_t> hucard(kPceRomBankBytes + 512);
	pce_wire.requests.clear();
	assert(!pce.LoadMedia(hucard, 100).ok() && pce_wire.requests.empty());
	hucard.resize(kPceRomBankBytes);
	hucard[0] = 0x34;
	hucard[1] = 0x12;
	assert(pce.LoadMedia(hucard, 100).ok());
	assert((pce_wire.requests[0] == std::vector<std::uint16_t>{0x55, 0x40}));
	assert((pce_wire.requests[1] == std::vector<std::uint16_t>{0x56, 0x2e50, 0x4345}));
	assert(pce_wire.requests[3].size() == 2049 && pce_wire.requests[3][1] == 0x1234);
	assert(pce_wire.requests.back()[0] == 0x1e && pce_wire.requests.back()[1] == 0x40);
	pce.BeginSession();
	pce_wire.ram.resize(260 * 256);
	assert(pce.Identify(context, 100).error.ok());
	std::vector<std::uint8_t> bram(kPceBackupBytes, 0xff);
	bram[0] = 'H';
	bram.back() = 0x93;
	assert(pce.LoadCartridge(hucard, &bram, 100).ok());
	assert(pce_wire.sector == 260 && pce_wire.ram[0] == 0xff48);
	assert(pce_wire.ram[1023] == 0x93ff && pce_wire.ram[1024] == 0xffff);
	pce_wire.ram[1023] = 0xc529;
	bram[bram.size() - 2] = 0x29;
	bram.back() = 0xc5;
	assert(pce.ReadBackup(&saved, 100).ok() && saved == bram);
	assert(pce_wire.sector == 4 && pce_wire.requests.back()[1] == 0x40);
	puts("MiSTer cartridge identity, transfer, input and interrupted transfer passed");
}
