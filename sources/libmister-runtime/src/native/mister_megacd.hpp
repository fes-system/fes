// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/linux/spi.hpp"
#include "native/raw_cd_file.hpp"

#include <array>

namespace mister {
namespace native {

constexpr const char* kMisterMegaCdCoreId = "mister.megacd";
constexpr std::size_t kMegaCdBiosBytes = 128u << 10;
constexpr std::size_t kMegaCdBackupBytes = 8u << 10;
constexpr std::size_t kSega32XCartBytes = 4u << 20;
constexpr std::size_t kSega32XBootBytes = 2048 + 1024 + 256;
constexpr std::size_t kSega32XStreamBytes = 12 + 3 * 8 + kSega32XBootBytes + kSega32XCartBytes;

const RawCdBoot* MisterMegaCdBoot(const CoreDescriptor& descriptor);
bool Mister32XCartridge(const CoreDescriptor& descriptor);

class MisterMegaCd {
public:
	MisterMegaCd(Spi& spi, std::unique_ptr<RawCdFile> media)
		: spi_(spi), media_(std::move(media)) {}
	// The caller holds reset through Mount and releases it before polling.
	Error Mount(const std::vector<std::uint8_t>& bios, std::vector<std::uint8_t>& backup,
		std::uint64_t deadline);
	Error Poll(std::uint64_t now, std::uint64_t deadline);

private:
	enum class State : std::uint8_t { stopped = 0, playing = 1, seeking = 2,
		scanning = 3, paused = 4, open = 5, invalid = 7, toc = 9, end = 12 };
	void Command(const std::vector<std::uint16_t>&);
	void SetReply(State, unsigned type);
	void FillToc();
	void Seek(std::int32_t lba, bool play);
	std::size_t TrackIndex() const;
	bool DataMode() const;
	Error SendReply(std::uint64_t deadline);
	Error SendSector(std::uint64_t deadline);

	Spi& spi_;
	std::unique_ptr<RawCdFile> media_;
	State state_ = State::stopped;
	std::array<std::uint8_t, 9> reply_{};
	std::int32_t lba_ = 0;
	std::uint64_t next_tick_ = 0; // 1/75 ms units.
	std::uint8_t request_ = 255;
	unsigned latency_ = 10;
	int scan_step_ = 0;
	bool reply_pending_ = false;
	bool audio_prime_ = true;
	int last_sector_track_ = -1;
};

} // namespace native
} // namespace mister
