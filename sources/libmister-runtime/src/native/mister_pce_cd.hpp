// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/mister_sd.hpp"
#include "native/raw_cd_file.hpp"

namespace mister {
namespace native {

constexpr const char* kMisterPceCoreId = "mister.fes-pce";
constexpr std::size_t kPceCdBiosBytes = 256u << 10;
constexpr std::size_t kPceCdSectorBytes = 2048;
constexpr std::uint32_t kPceCdMaximumBytes = kRawCdMaximumBytes;
constexpr std::size_t kPceCdDiscOffset = 8 + kPceCdBiosBytes;

bool HasPceCdHeader(const std::vector<std::uint8_t>&);
bool IsPceCdMedia(const std::vector<std::uint8_t>&);

class Clock;

// The DE25 port runs the drive in RTL. SD slot 0 carries either a flat ISO
// or a read-only table of contents followed by one 4 KiB stride per sector.
class MisterPceDisc final : public MisterSdBackend {
public:
	static Error Open(const std::string& path, std::uint32_t size, const std::string& digest,
		bool raw, Clock&, std::uint64_t deadline, std::vector<std::uint8_t>* card, std::unique_ptr<MisterPceDisc>*);
	std::uint32_t size() const;
	const char* extension() const { return raw_ ? "pcd" : "iso"; }
	bool TakesBurst(unsigned slot) const override { return slot == 0; }
	Error ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data) override;
	Error WriteSd(unsigned, std::uint32_t, std::size_t, const std::vector<std::uint8_t>&) override
	{
		return {ErrorCode::io_failed, "PC Engine CD is read-only", "transport"};
	}

private:
	MisterPceDisc() = default;
	std::unique_ptr<PceIsoFile> iso_;
	std::unique_ptr<RawCdFile> raw_;
};

class MisterPceCd {
public:
	MisterPceCd(Spi& spi, const std::vector<std::uint8_t>& media);
	static Error OpenRaw(Spi&, const std::string& path, std::uint32_t size,
		const std::string& digest, Clock&, std::uint64_t deadline,
		std::vector<std::uint8_t>* bios, std::unique_ptr<MisterPceCd>*);
	Error Poll(std::uint64_t now, std::uint64_t deadline);

private:
	Error Command(const std::vector<std::uint16_t>&, std::uint64_t now, std::uint64_t deadline);
	Error SendStatus(std::uint16_t, std::uint64_t, bool request_data = false);
	Error SendData(const std::uint8_t*, std::size_t, std::uint64_t, std::uint16_t index = 2);
	Error ReportSense(std::uint8_t key, std::uint8_t code, std::uint64_t);
	void Reset();
	MisterPceCd(Spi& spi, std::unique_ptr<RawCdFile> raw);
	std::size_t TrackIndex(std::uint32_t lba) const;
	bool DataRange(std::uint32_t lba, unsigned count) const;
	bool ReadSector(std::uint32_t lba, bool audio, std::uint8_t* out) const;
	bool AudioAddress(const std::vector<std::uint16_t>&, std::uint32_t*) const;
	Error PollAudio(std::uint64_t now, std::uint64_t deadline);
	Error SendSubcode(std::uint64_t deadline);
	const std::uint32_t sectors_;
	std::vector<CdTrack> tracks_;
	std::unique_ptr<RawCdFile> raw_;
	std::vector<std::uint8_t> disc_;
	Spi& spi_;
	std::uint32_t lba_ = 0;
	unsigned remaining_ = 0;
	std::uint32_t read_start_ = 0;
	enum class Audio { stopped, playing, paused };
	Audio audio_ = Audio::stopped;
	unsigned audio_mode_ = 0;
	std::uint32_t audio_start_ = 0;
	std::uint32_t audio_end_ = 0; // Exclusive.
	std::uint64_t next_audio_tick_ = 0; // In units of 1/75 ms.
	std::uint64_t last_audio_poll_ = 0;
	std::uint64_t audio_max_gap_ms_ = 0;
	unsigned audio_late_ticks_ = 0;
	bool audio_prime_ = false;
	bool audio_interrupt_ = false;
	std::uint64_t next_sector_ = 0;
	std::uint64_t next_query_trace_ = 0;
	bool ready_for_sector_ = false;
	bool status_due_ = false;
	bool logged_read_wait_ = false;
	std::uint8_t request_ = 0;
	std::uint8_t sense_key_ = 0;
	std::uint8_t sense_code_ = 0;
};

} // namespace native
} // namespace mister
