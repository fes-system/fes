// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/core_driver.hpp"
#include "native/mister_pce_cd.hpp"
#include "native/mister_megacd.hpp"
#include <atomic>
#include <thread>
#include <mutex>

namespace mister {
namespace native {

// The upstream shell serializes file and user I/O on the same HPS pins.
enum class MisterCartridge { megadrive, master_system, gameboy, snes, nes, pce, megacd, gba };

constexpr std::size_t kGameBoyRomOnlyBytes = 32u << 10;
constexpr std::size_t kGameBoyMbc1RomBytes = 64u << 10;
constexpr std::size_t kGameBoyBackupBytes = 8u << 10;
bool IsGameBoyMbc1BatteryCartridge(const std::vector<std::uint8_t>&);

constexpr std::size_t kSnesMinimumRomBytes = 32u << 10;
constexpr std::size_t kSnesMaximumRomBytes = 4u << 20;
constexpr std::size_t kSnesBackupBytes = 8u << 10;
bool IsSnesBatteryCartridge(const std::vector<std::uint8_t>&);

constexpr std::size_t kNesMinimumRomBytes = 16 + 16 * 1024 + 8 * 1024;
constexpr std::size_t kNesMaximumRomBytes = 16 + 32 * 1024 + 8 * 1024;
constexpr std::size_t kNesBackupBytes = 8u << 10;
bool IsNesMmc1BatteryCartridge(const std::vector<std::uint8_t>&);

constexpr std::size_t kPceRomBankBytes = 8u << 10;
constexpr std::size_t kPceMaximumRomBytes = 1u << 20;
constexpr std::size_t kPceBackupBytes = 2u << 10;

constexpr std::size_t kGbaDiagnosticBytes = 32u << 10;
constexpr std::size_t kGbaRetailRomBytes = 8u << 20;
constexpr std::size_t kGbaFlashRomBytes = 16u << 20;
constexpr std::size_t kGbaBackupBytes = 32u << 10;
constexpr std::size_t kGbaFlashBytes = 128u << 10;
constexpr std::size_t kGbaEepromBytes = 8u << 10;
constexpr std::size_t kGbaFlashRtcBytes = kGbaFlashBytes + 512;
inline bool HasGbaRtcFooter(const std::vector<std::uint8_t>& image)
{
	return image.size() == kGbaFlashRtcBytes &&
		image[kGbaFlashBytes] == 'T' && image[kGbaFlashBytes + 1] == 'R';
}
std::size_t GbaBackupSize(const std::vector<std::uint8_t>& rom);

class MisterCartridgeDriver final : public CoreDriver {
public:
	MisterCartridgeDriver(Spi& spi, MisterCartridge cartridge, Clock* clock = nullptr)
		: spi_(spi), cartridge_(cartridge), clock_(clock) {}
	~MisterCartridgeDriver() override;
	void BeginSession() override;
	CoreDriverResult Identify(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult Quiesce(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult NeutralizeButtons(const CoreDriverContext&, std::uint64_t) override;
	CoreDriverResult SetButtons(const CoreDriverContext&, std::uint16_t, std::uint64_t) override;
	CoreDriverResult Start(const CoreDriverContext&, std::uint64_t) override;
	Error LoadMedia(const std::vector<std::uint8_t>&, std::uint64_t) override;
	// Each image is the fixed-width virtual SD disk exported by this core.
	static constexpr std::size_t BackupBytes = 128 * 512;
	Error LoadCartridge(const std::vector<std::uint8_t>&, std::vector<std::uint8_t>* backup,
		std::uint64_t deadline);
	Error OpenRawPceCd(const std::string& path, std::uint32_t size, const std::string& digest,
		Clock&, std::uint64_t deadline, std::vector<std::uint8_t>* bios, std::unique_ptr<MisterPceCd>*);
	Error LoadRawPceCd(const std::vector<std::uint8_t>& bios, std::unique_ptr<MisterPceCd>,
		std::vector<std::uint8_t>* backup, std::uint64_t deadline);
	Error LoadGba(const std::vector<std::uint8_t>&, const std::function<Error()>&,
		const std::vector<std::uint8_t>* backup, std::uint64_t deadline);
	Error LoadMegaCd(const std::vector<std::uint8_t>& bios, std::unique_ptr<RawCdFile>,
		std::vector<std::uint8_t>& backup, std::uint64_t deadline);
	Error ReadBackup(std::vector<std::uint8_t>*, std::uint64_t deadline);
private:
	Error LoadCartridgeMedia(const std::vector<std::uint8_t>&, std::vector<std::uint8_t>*,
		std::uint64_t deadline, std::unique_ptr<MisterPceCd>);
	Error TransferBackup(bool load, std::vector<std::uint8_t>&, std::uint64_t deadline);
	Error StartDisc();
	void RunDisc();
	void StopDisc();
	Spi& spi_;
	const MisterCartridge cartridge_;
	Clock* const clock_;
	std::mutex mutex_;
	std::unique_ptr<MisterPceCd> disc_;
	std::unique_ptr<MisterMegaCd> megacd_disc_;
	std::thread disc_thread_;
	std::atomic<bool> poll_disc_{false};
	Error disc_error_;
	bool identified_ = false;
	// A verified MiSTer identity permits bounded reset even if setup fails.
	bool quiesce_safe_ = false;
	bool transfer_failed_ = false;
	bool cartridge_loaded_ = false;
	bool backup_mounted_ = false;
	std::size_t gba_backup_bytes_ = 0;
	bool pce_external_sdram_ = false;
	const char* CoreName() const;
	Error Status(bool reset, std::uint64_t deadline, std::uint32_t flags = 0);
};

} // namespace native
} // namespace mister
