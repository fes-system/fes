// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/linux/spi.hpp"
#include "native/mister_sd.hpp"
#include "native/raw_cd_file.hpp"

#include <functional>
#include <memory>
#include <string>
#include <vector>

namespace mister {
namespace native {

// The PSX core (MiSTer-devel/PSX_MiSTer) behind fes.mister-shell, served as
// Main_MiSTer's support/psx/psx.cpp serves it. A bound library launch
// streams a raw FESPSX1 disc: the shared raw-CD track table, the user's
// 512 KiB BIOS, then 2352-byte sectors from track 1's first sector.
constexpr const char* kMisterPsxCoreId = "mister.psx";
constexpr const char* kPsxDiscMagic = "FESPSX1";
constexpr std::size_t kPsxBiosBytes = 512u << 10;
constexpr std::size_t kPsxMemcardBytes = 128u << 10;
// Main's disk_t, sent as file index 251: counts, then 99 tracks of 16 bytes.
constexpr std::size_t kPsxTrackInfoBytes = 16 + 99 * 16;
// The core addresses the disc from its lead-in, track 1 at LBA 150.
constexpr std::uint32_t kPsxLeadInSectors = 150;

enum class PsxRegion : std::uint8_t { unknown = 0, japan = 1, usa = 2, europe = 3 };

// One raw sector by the core's LBA: zeros in the lead-in, 0xAA past the
// disc, as Main's psx_read_cd fills them.
using PsxSectorReader = std::function<void(std::uint32_t lba, std::uint8_t* sector)>;

// The disc's region from the licence text at LBA 154, else from the
// game id's prefix in the root directory (Main's psx_get_region and
// psx_get_game_info).
PsxRegion MisterPsxRegion(const PsxSectorReader&);
// The game id (e.g. SLUS-00594) from the root directory, or empty.
std::string MisterPsxGameId(const PsxSectorReader&, PsxRegion* prefix_region = nullptr);
// Main's disk_t for the shared raw-CD track table: each track's first and
// last LBA, its index 1 as minutes:seconds BCD with bit 16 set for audio,
// the disc's region in the low two bits of the metadata and bit 2 when the
// core should reset into the new disc.
std::vector<std::uint8_t> MisterPsxTrackInfo(const std::vector<CdTrack>&, std::uint32_t sectors,
	PsxRegion, bool reset);
// A formatted, empty memory card (directory frames free, no bad sectors).
std::vector<std::uint8_t> MisterPsxBlankMemcard();
void MisterPsxReadSector(const RawCdFile&, std::uint32_t lba, std::uint8_t* sector);

// The disc, its BIOS and memory card 1, served to the core over hps_io: the
// CD on SD slot 1 in 2352-byte blocks, the card on slot 2 in 1024-byte
// blocks, and the hps_ext heartbeat (0x34) Main sends on every poll.
class MisterPsxDisc final : private MisterSdBackend {
public:
	MisterPsxDisc(Spi& spi, bool wide, std::unique_ptr<RawCdFile> media, std::vector<std::uint8_t> memcard);
	// What Main's psx_mount_cd does for a new disc: the BIOS as cd_bios.rom
	// (index 0xC0, so the core boots it for every region), the track table,
	// memory card 1 mounted writable, then the disc mounted read-only.
	Error Mount(const std::vector<std::uint8_t>& bios, std::uint64_t deadline);
	// One step of Main's user_io_poll for this core: the heartbeat, then
	// every pending SD request until the core reports none.
	Error Poll(std::uint64_t deadline);
	const std::vector<std::uint8_t>& memcard() const { return memcard_; }
	PsxRegion region() const { return region_; }
	const std::string& game_id() const { return game_id_; }

private:
	Error SendFile(std::uint8_t index, const std::vector<std::uint8_t>&, std::uint64_t deadline);
	std::size_t BlockBytes(unsigned slot, std::size_t core_block) const override;
	bool TakesBurst(unsigned slot) const override;
	Error ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data) override;
	Error WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data) override;
	Spi& spi_;
	const bool wide_;
	std::unique_ptr<RawCdFile> media_;
	std::vector<std::uint8_t> memcard_;
	PsxRegion region_ = PsxRegion::unknown;
	std::string game_id_;
};

} // namespace native
} // namespace mister
