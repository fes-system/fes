// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_psx.hpp"

#include <algorithm>
#include <cstring>

namespace mister {
namespace native {
namespace {

constexpr std::uint16_t kSdStatus = 0x16;      // UIO_GET_SDSTAT
constexpr std::uint16_t kSectorRead = 0x17;    // UIO_SECTOR_RD: data to the core
constexpr std::uint16_t kSectorWrite = 0x18;   // UIO_SECTOR_WR: data from the core
constexpr std::uint16_t kSdMounted = 0x1c;     // UIO_SET_SDSTAT
constexpr std::uint16_t kSdInfo = 0x1d;        // UIO_SET_SDINFO
constexpr std::uint16_t kCdHeartbeat = 0x34;   // UIO_CD_GET
constexpr unsigned kCdSlot = 1, kMemcardSlot = 2;
// Main serves a request from one 16 KiB buffer.
constexpr std::size_t kSdBufferBytes = 16384;
constexpr std::uint32_t kRootDirectoryLba = kPsxLeadInSectors + 22;

std::uint8_t Bcd(unsigned value)
{
	return std::uint8_t(((value / 10) << 4) | (value % 10));
}

void Put32(std::vector<std::uint8_t>& out, std::size_t at, std::uint32_t value)
{
	for (int i = 0; i < 4; ++i) out[at + i] = std::uint8_t(value >> (8 * i));
}

const std::uint8_t* Find(const std::uint8_t* data, std::size_t size, const char* needle, std::size_t length)
{
	const auto end = data + size;
	const auto at = std::search(data, end, needle, needle + length);
	return at == end ? nullptr : at;
}

} // namespace

void MisterPsxReadSector(const RawCdFile& media, std::uint32_t lba, std::uint8_t* sector)
{
	if (lba < kPsxLeadInSectors) {
		std::fill_n(sector, kRawSectorBytes, 0);
		return;
	}
	if (lba - kPsxLeadInSectors >= media.sectors() ||
		!media.Read(lba - kPsxLeadInSectors, sector, kRawSectorBytes))
		std::fill_n(sector, kRawSectorBytes, 0xaa);
}

std::string MisterPsxGameId(const PsxSectorReader& read, PsxRegion* prefix_region)
{
	static const struct { const char* prefix; PsxRegion region; } kPrefixes[] = {
		{"SCES", PsxRegion::europe}, {"SLES", PsxRegion::europe}, {"SCUS", PsxRegion::usa},
		{"SLUS", PsxRegion::usa}, {"SCPM", PsxRegion::japan}, {"SLPM", PsxRegion::japan},
		{"SCPS", PsxRegion::japan}, {"SLPS", PsxRegion::japan}, {"SIPS", PsxRegion::japan},
		// Demo discs.
		{"PUPX", PsxRegion::usa}, {"PEPX", PsxRegion::europe}, {"PAPX", PsxRegion::japan},
		{"PCPX", PsxRegion::japan}, {"SCZS", PsxRegion::japan}, {"SCED", PsxRegion::europe},
		{"SLED", PsxRegion::europe},
	};
	std::vector<std::uint8_t> sector(kRawSectorBytes);
	for (std::uint32_t lba = kRootDirectoryLba; lba < kRootDirectoryLba + 25; ++lba) {
		read(lba, sector.data());
		const std::uint8_t* start = nullptr;
		PsxRegion region = PsxRegion::unknown;
		for (const auto& entry : kPrefixes) {
			start = Find(sector.data(), sector.size(), entry.prefix, 4);
			region = entry.region;
			if (start) break;
		}
		if (!start) continue;
		const auto end = Find(start, sector.data() + sector.size() - start, ";1", 2);
		if (!end) continue;
		std::string id(reinterpret_cast<const char*>(start), end - start);
		// Usually CCCC_DDD.DD on the disc; Main names it CCCC-DDDDD.
		if (id.size() == 11) {
			if (id[4] == '_') id[4] = '-';
			if (id[8] == '.') id.erase(8, 1);
		}
		if (id.size() > 10) id.resize(10);
		if (prefix_region) *prefix_region = region;
		return id;
	}
	if (prefix_region) *prefix_region = PsxRegion::unknown;
	return {};
}

PsxRegion MisterPsxRegion(const PsxSectorReader& read)
{
	std::vector<std::uint8_t> sector(kRawSectorBytes);
	read(kPsxLeadInSectors + 4, sector.data());
	static const char kLicence[] = "          Licensed  by          Sony Computer Entertainment ";
	const auto licence = Find(sector.data(), sector.size(), kLicence, sizeof(kLicence) - 1);
	if (licence) {
		const auto region = licence + sizeof(kLicence) - 1;
		const std::size_t left = sector.data() + sector.size() - region;
		auto is = [&](const char* text) {
			return std::strlen(text) <= left && std::memcmp(region, text, std::strlen(text)) == 0;
		};
		if (is("Amer  ica ")) return PsxRegion::usa;
		if (is("Inc.")) return PsxRegion::japan;
		if (is("Euro pe")) return PsxRegion::europe;
	}
	PsxRegion region = PsxRegion::unknown;
	MisterPsxGameId(read, &region);
	return region;
}

std::vector<std::uint8_t> MisterPsxTrackInfo(const std::vector<CdTrack>& tracks, std::uint32_t sectors,
	PsxRegion region, bool reset)
{
	std::vector<std::uint8_t> info(kPsxTrackInfoBytes, 0);
	const auto count = std::min<std::size_t>(tracks.size(), 99);
	const std::uint32_t total = kPsxLeadInSectors + sectors;
	auto msf = [](std::uint32_t lba) {
		return std::uint32_t(Bcd(lba / 75 / 60) << 8 | Bcd(lba / 75 % 60));
	};
	Put32(info, 0, std::uint32_t(Bcd(count) << 8 | count));
	Put32(info, 4, total);
	Put32(info, 8, msf(total));
	// libcrypt_mask (12) stays zero: no SBI subchannel data reaches the kit.
	info[14] = std::uint8_t(region) | (reset ? 4 : 0);
	for (std::size_t i = 0; i < count; ++i) {
		const auto first = kPsxLeadInSectors + tracks[i].pregap;
		const auto next = i + 1 < count ? kPsxLeadInSectors + tracks[i + 1].pregap : total;
		const std::size_t at = 16 + i * 16;
		Put32(info, at, i ? first : 0);
		Put32(info, at + 4, next - 1);
		Put32(info, at + 8, msf(kPsxLeadInSectors + tracks[i].start) | (tracks[i].data ? 0 : 1u << 16));
	}
	return info;
}

std::vector<std::uint8_t> MisterPsxBlankMemcard()
{
	std::vector<std::uint8_t> card(kPsxMemcardBytes, 0);
	auto frame = [&](unsigned index) { return card.data() + index * 128; };
	for (const unsigned header : {0u, 63u}) {
		frame(header)[0] = 'M';
		frame(header)[1] = 'C';
		frame(header)[127] = 'M' ^ 'C';
	}
	for (unsigned block = 1; block < 16; ++block) {
		frame(block)[0] = 0xa0;            // Free.
		frame(block)[8] = frame(block)[9] = 0xff; // No next block.
		frame(block)[127] = 0xa0;
	}
	for (unsigned broken = 16; broken < 36; ++broken) {
		std::fill_n(frame(broken), 4, 0xff); // No broken sector.
		frame(broken)[8] = frame(broken)[9] = 0xff;
	}
	return card;
}

MisterPsxDisc::MisterPsxDisc(Spi& spi, bool wide, std::unique_ptr<RawCdFile> media, std::vector<std::uint8_t> memcard)
	: spi_(spi), wide_(wide), media_(std::move(media)), memcard_(std::move(memcard))
{
	memcard_.resize(kPsxMemcardBytes, 0);
	const PsxSectorReader read = [this](std::uint32_t lba, std::uint8_t* sector) {
		MisterPsxReadSector(*media_, lba, sector);
	};
	region_ = MisterPsxRegion(read);
	game_id_ = MisterPsxGameId(read);
}

std::vector<std::uint16_t> MisterPsxDisc::Words(const std::uint8_t* data, std::size_t size) const
{
	std::vector<std::uint16_t> words;
	words.reserve(wide_ ? (size + 1) / 2 : size);
	for (std::size_t offset = 0; offset < size;) {
		std::uint16_t word = data[offset++];
		if (wide_ && offset < size) word |= std::uint16_t(data[offset++]) << 8;
		words.push_back(word);
	}
	return words;
}

Error MisterPsxDisc::SendFile(std::uint8_t index, const std::vector<std::uint8_t>& bytes, std::uint64_t deadline)
{
	Error error = spi_.Exchange(kFileIoTarget, {0x55, index}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < bytes.size(); offset += 4096) {
		std::vector<std::uint16_t> words{0x54};
		const auto data = Words(bytes.data() + offset, std::min<std::size_t>(4096, bytes.size() - offset));
		words.insert(words.end(), data.begin(), data.end());
		error = spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	// End the download even after a failed word, so the core leaves it.
	const Error ended = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

Error MisterPsxDisc::MountSlot(unsigned slot, std::uint64_t size, bool read_only, std::uint64_t deadline)
{
	Error error = spi_.Exchange(kUserIoTarget, {kSdInfo, std::uint16_t(size), std::uint16_t(size >> 16),
		std::uint16_t(size >> 32), std::uint16_t(size >> 48)}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kUserIoTarget,
		{kSdMounted, std::uint16_t((1u << slot) | (read_only ? 0x80 : 0))}, nullptr, deadline);
	return error;
}

Error MisterPsxDisc::Mount(const std::vector<std::uint8_t>& bios, std::uint64_t deadline)
{
	if (bios.size() != kPsxBiosBytes)
		return {ErrorCode::invalid_request, "PSX launch requires a 512 KiB BIOS", "request"};
	Error error = SendFile(0xc0, bios, deadline);
	if (error.ok()) error = SendFile(251, MisterPsxTrackInfo(media_->tracks(), media_->sectors(), region_, true),
		deadline);
	if (error.ok()) error = MountSlot(kMemcardSlot, kPsxMemcardBytes, false, deadline);
	if (error.ok()) error = MountSlot(kCdSlot, std::uint64_t(media_->sectors() + kPsxLeadInSectors) * kRawSectorBytes,
		true, deadline);
	return error;
}

Error MisterPsxDisc::Poll(std::uint64_t deadline)
{
	Error error = spi_.Exchange(kUserIoTarget, {kCdHeartbeat}, nullptr, deadline);
	for (int request = 0; error.ok() && request < 4; ++request) {
		std::vector<std::uint16_t> status;
		error = spi_.Exchange(kUserIoTarget, {kSdStatus, 0, 0, 0}, &status, deadline);
		if (!error.ok()) return error;
		if (status.size() != 4) return {ErrorCode::io_failed, "short SD status reply", "transport"};
		const std::uint16_t c = status[0];
		const unsigned op = c & 3;
		if (!(c & 0x8000) || !op) return {};
		const unsigned slot = (c >> 2) & 0xf;
		const std::uint32_t lba = status[2] | (std::uint32_t(status[3]) << 16);
		const std::size_t block = slot == kCdSlot ? kRawSectorBytes : 128u << ((c >> 6) & 7);
		std::size_t blocks = ((c >> 9) & 0x3f) + 1;
		blocks = std::min(blocks, kSdBufferBytes / block);
		const std::uint16_t ack = std::uint16_t(slot << 8);
		std::vector<std::uint8_t> data(block * blocks, 0);
		if (op == 2) {
			std::vector<std::uint16_t> request(1 + (wide_ ? (data.size() + 1) / 2 : data.size()), 0), received;
			request[0] = kSectorWrite | ack;
			error = spi_.Exchange(kUserIoTarget, request, &received, deadline);
			if (!error.ok()) return error;
			if (received.size() != request.size()) return {ErrorCode::io_failed, "short SD write data", "transport"};
			for (std::size_t i = 0, word = 1; i < data.size(); ++word) {
				data[i++] = std::uint8_t(received[word]);
				if (wide_ && i < data.size()) data[i++] = std::uint8_t(received[word] >> 8);
			}
			// Only the memory card takes writes; the disc is read-only.
			const std::uint64_t offset = std::uint64_t(lba) * block;
			if (slot == kMemcardSlot && offset < memcard_.size())
				std::copy_n(data.begin(), std::min<std::uint64_t>(data.size(), memcard_.size() - offset),
					memcard_.begin() + offset);
			continue;
		}
		if (slot == kCdSlot) {
			for (std::size_t i = 0; i < blocks; ++i)
				MisterPsxReadSector(*media_, lba + i, data.data() + i * block);
		} else if (slot == kMemcardSlot) {
			const std::uint64_t offset = std::uint64_t(lba) * block;
			if (offset < memcard_.size())
				std::copy_n(memcard_.begin() + offset, std::min<std::uint64_t>(data.size(), memcard_.size() - offset),
					data.begin());
		}
		// Even an unmounted slot gets its block, or the core waits forever.
		std::vector<std::uint16_t> words{std::uint16_t(kSectorRead | ack)};
		const auto payload = Words(data.data(), data.size());
		words.insert(words.end(), payload.begin(), payload.end());
		error = spi_.Exchange(kUserIoTarget, words, nullptr, deadline);
	}
	return error;
}

} // namespace native
} // namespace mister
