// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_psx.hpp"

#include <algorithm>
#include <cstring>

namespace mister {
namespace native {
namespace {

constexpr std::uint16_t kCdHeartbeat = 0x34;   // UIO_CD_GET
constexpr unsigned kCdSlot = 1, kMemcardSlot = 2;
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

Error MisterPsxDisc::SendFile(std::uint8_t index, const std::vector<std::uint8_t>& bytes, std::uint64_t deadline)
{
	Error error = spi_.Exchange(kFileIoTarget, {0x55, index}, nullptr, deadline);
	if (error.ok()) error = spi_.Exchange(kFileIoTarget, {0x53, 0xff}, nullptr, deadline);
	for (std::size_t offset = 0; error.ok() && offset < bytes.size(); offset += 4096) {
		std::vector<std::uint16_t> words{0x54};
		const auto data = MisterIoWords(bytes.data() + offset, std::min<std::size_t>(4096, bytes.size() - offset), wide_);
		words.insert(words.end(), data.begin(), data.end());
		error = spi_.Exchange(kFileIoTarget, words, nullptr, deadline);
	}
	// End the download even after a failed word, so the core leaves it.
	const Error ended = spi_.Exchange(kFileIoTarget, {0x53, 0}, nullptr, deadline);
	return error.ok() ? ended : error;
}

Error MisterPsxDisc::Mount(const std::vector<std::uint8_t>& bios, std::uint64_t deadline)
{
	if (bios.size() != kPsxBiosBytes)
		return {ErrorCode::invalid_request, "PSX launch requires a 512 KiB BIOS", "request"};
	Error error = SendFile(0xc0, bios, deadline);
	if (error.ok()) error = SendFile(251, MisterPsxTrackInfo(media_->tracks(), media_->sectors(), region_, true),
		deadline);
	if (error.ok()) error = MisterSdMount(spi_, kMemcardSlot, kPsxMemcardBytes, false, deadline);
	if (error.ok()) error = MisterSdMount(spi_, kCdSlot, std::uint64_t(media_->sectors() + kPsxLeadInSectors) * kRawSectorBytes,
		true, deadline);
	return error;
}

std::size_t MisterPsxDisc::BlockBytes(unsigned slot, std::size_t core_block) const
{
	return slot == kCdSlot ? kRawSectorBytes : core_block;
}

bool MisterPsxDisc::TakesBurst(unsigned slot) const
{
	// cd_top.vhd keeps the sector in block RAM, a word a clock. The drive's
	// double speed is 150 sectors a second, 0.35 MB/s: more than a strobe a
	// word over GP keeps up with, and the core stops the machine while it waits.
	return slot == kCdSlot;
}

Error MisterPsxDisc::ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data)
{
	const std::uint64_t offset = std::uint64_t(lba) * block;
	if (slot == kCdSlot) {
		for (std::size_t at = 0; at < data->size(); at += block)
			MisterPsxReadSector(*media_, lba + std::uint32_t(at / block), data->data() + at);
	} else if (slot == kMemcardSlot && offset < memcard_.size()) {
		std::copy_n(memcard_.begin() + offset, std::min<std::uint64_t>(data->size(), memcard_.size() - offset),
			data->begin());
	}
	return {};
}

Error MisterPsxDisc::WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data)
{
	// Only the memory card takes writes; the disc is read-only.
	const std::uint64_t offset = std::uint64_t(lba) * block;
	if (slot == kMemcardSlot && offset < memcard_.size())
		std::copy_n(data.begin(), std::min<std::uint64_t>(data.size(), memcard_.size() - offset),
			memcard_.begin() + offset);
	return {};
}

Error MisterPsxDisc::Poll(std::uint64_t deadline)
{
	Error error = spi_.Exchange(kUserIoTarget, {kCdHeartbeat}, nullptr, deadline);
	bool served = true;
	for (int request = 0; error.ok() && served && request < 4; ++request)
		error = MisterSdServe(spi_, wide_, *this, &served, deadline);
	return error;
}

} // namespace native
} // namespace mister
