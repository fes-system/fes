// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/mister_psx.hpp"
#include "native/hardware.hpp"
#include "native/sha256.hpp"

#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <fcntl.h>
#include <unistd.h>

#include <algorithm>
#include <cstring>
#include <deque>
#include <fstream>
#include <string>
#include <vector>

namespace {
using namespace mister;
using namespace mister::native;

class FixedClock final : public Clock {
public:
	std::uint64_t NowMs() const override { return 1; }
};

// hps_io as Main sees it: the SD status a request at a time, and the
// sector-write command's data words from the core.
class FakeSpi final : public Spi {
public:
	Error SynchronizeCore(std::uint64_t) override { return {}; }
	Error Exchange(std::uint8_t target, const std::vector<std::uint16_t>& request,
		std::vector<std::uint16_t>* response, std::uint64_t) override
	{
		log.push_back({target, request});
		if (response) response->assign(request.size(), 0);
		if (target == kUserIoTarget && request[0] == 0x16 && response) {
			if (!status.empty()) {
				*response = status.front();
				status.pop_front();
			} else {
				*response = {0x8000, 0x8000, 0, 0};
			}
		}
		if (target == kUserIoTarget && (request[0] & 0xff) == 0x18 && response)
			for (std::size_t i = 1; i < request.size(); ++i) (*response)[i] = std::uint16_t(0x4000 + i);
		return {};
	}
	Error WriteSectorBurst(const std::vector<std::uint16_t>& request, std::uint64_t deadline) override
	{
		bursts.push_back(request[0]);
		return Exchange(kUserIoTarget, request, nullptr, deadline);
	}
	struct Call {
		std::uint8_t target;
		std::vector<std::uint16_t> words;
	};
	std::vector<Call> log;
	std::vector<std::uint16_t> bursts;
	std::deque<std::vector<std::uint16_t>> status;
};

constexpr std::uint32_t kSectors = 40;

std::vector<std::uint8_t> Sector(std::uint32_t index)
{
	std::vector<std::uint8_t> sector(kRawSectorBytes, std::uint8_t(index));
	if (index == 4) {
		const char licence[] = "          Licensed  by          Sony Computer Entertainment Euro pe";
		std::memcpy(sector.data() + 24, licence, sizeof(licence) - 1);
	}
	if (index == 22) {
		const char entry[] = "SLES_123.45;1";
		std::memcpy(sector.data() + 100, entry, sizeof(entry) - 1);
	}
	return sector;
}

void Put32(std::vector<std::uint8_t>& out, std::uint32_t value)
{
	for (int i = 0; i < 4; ++i) out.push_back(std::uint8_t(value >> (8 * i)));
}

std::uint32_t Le32(const std::vector<std::uint8_t>& in, std::size_t at)
{
	return in[at] | (in[at + 1] << 8) | (in[at + 2] << 16) | (std::uint32_t(in[at + 3]) << 24);
}

// A data track at the disc's start and an audio track whose two-second
// pregap starts at sector 20, as the host lays out a FESPSX1 stream.
std::unique_ptr<RawCdFile> Disc(std::vector<std::uint8_t>* bios)
{
	std::vector<std::uint8_t> file(kPsxDiscMagic, kPsxDiscMagic + 8);
	Put32(file, 2);
	Put32(file, kSectors);
	for (const std::uint32_t value : {0u, 0u, 1u, 20u, 22u, 0u}) Put32(file, value);
	for (std::size_t i = 0; i < kPsxBiosBytes; ++i) file.push_back(std::uint8_t(i * 7));
	for (std::uint32_t i = 0; i < kSectors; ++i) {
		const auto sector = Sector(i);
		file.insert(file.end(), sector.begin(), sector.end());
	}
	char path[] = "/tmp/mister_psx_test_XXXXXX";
	const int fd = mkstemp(path);
	assert(fd >= 0);
	assert(write(fd, file.data(), file.size()) == ssize_t(file.size()));
	close(fd);
	Sha256 hash;
	hash.Update(file.data(), file.size());
	FixedClock clock;
	std::unique_ptr<RawCdFile> disc;
	assert(RawCdFile::Open(kPsxDiscMagic, kPsxBiosBytes, path, file.size(), Sha256Hex(hash.Final()),
		clock, 100, bios, &disc).ok());
	unlink(path);
	assert(disc);
	return disc;
}

// The agent checked its kept copy while it made it, so only an upload is read
// whole against the digest.
void TestTheKeptCopyIsNotReadWholeAgain()
{
	std::vector<std::uint8_t> file(16 + 12 + kPsxBiosBytes + 2 * kRawSectorBytes);
	std::copy_n("FESPSX1", 8, file.begin());
	file[8] = 1;   // Tracks.
	file[12] = 2;  // Sectors.
	file[24] = 1;  // A data track at 0.
	Sha256 hash;
	hash.Update(file.data(), file.size());
	const auto digest = Sha256Hex(hash.Final());
	file.back() ^= 1;
	char dir[] = "/tmp/mister_psx_test_XXXXXX";
	assert(mkdtemp(dir));
	const auto open_as = [&](const std::string& name, std::size_t size) {
		const auto path = std::string(dir) + "/" + name;
		const int fd = open(path.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
		assert(fd >= 0 && write(fd, file.data(), size) == ssize_t(size));
		close(fd);
		FixedClock clock;
		std::vector<std::uint8_t> bios;
		std::unique_ptr<RawCdFile> disc;
		const auto error = RawCdFile::Open(kPsxDiscMagic, kPsxBiosBytes, path, file.size(), digest, clock, 100, &bios, &disc);
		unlink(path.c_str());
		return error.ok() && disc;
	};
	assert(!open_as("media.bin", file.size()));
	assert(open_as(digest + ".img", file.size()));
	assert(!open_as(digest + ".img", file.size() - 1));
	rmdir(dir);
}

void TestTheTrackInfoIsMainsDiskT()
{
	const std::vector<CdTrack> tracks{{0, 0, true}, {20, 22, false}};
	const auto info = MisterPsxTrackInfo(tracks, kSectors, PsxRegion::europe, true);
	assert(info.size() == kPsxTrackInfoBytes);
	assert(Le32(info, 0) == 0x0202);
	assert(Le32(info, 4) == 190);          // Lead-in plus the disc.
	assert(Le32(info, 8) == 0x0002);       // 00:02.
	assert(info[12] == 0 && info[13] == 0); // No LibCrypt mask.
	assert(info[14] == (3 | 4) && info[15] == 0);
	assert(Le32(info, 16) == 0 && Le32(info, 20) == 169 && Le32(info, 24) == 0x0002);
	// The audio track starts at its pregap; index 1 two seconds later.
	assert(Le32(info, 32) == 170 && Le32(info, 36) == 189 && Le32(info, 40) == (0x0002u | 1u << 16));
	assert(Le32(info, 48) == 0 && Le32(info, 52) == 0);
	assert(MisterPsxTrackInfo(tracks, kSectors, PsxRegion::usa, false)[14] == 2);
}

void TestTheTrackInfoCountsInBcd()
{
	std::vector<CdTrack> tracks;
	for (std::uint32_t i = 0; i < 12; ++i) tracks.push_back({i * 1000, i * 1000 + (i ? 150 : 0), i == 0});
	const auto info = MisterPsxTrackInfo(tracks, 75 * 60 * 3, PsxRegion::japan, false);
	assert(Le32(info, 0) == (0x12u << 8 | 12));
	assert(Le32(info, 8) == 0x0302);       // 03:02 with the lead-in.
	assert(Le32(info, 16 + 11 * 16 + 4) == 150 + 75 * 60 * 3 - 1);
}

void TestSectorsFollowTheLeadInAndEndOfDisc()
{
	std::vector<std::uint8_t> bios;
	const auto disc = Disc(&bios);
	std::vector<std::uint8_t> sector(kRawSectorBytes);
	MisterPsxReadSector(*disc, 149, sector.data());
	assert(sector == std::vector<std::uint8_t>(kRawSectorBytes, 0));
	MisterPsxReadSector(*disc, 150, sector.data());
	assert(sector == Sector(0));
	MisterPsxReadSector(*disc, 150 + 39, sector.data());
	assert(sector == Sector(39));
	MisterPsxReadSector(*disc, 150 + 40, sector.data());
	assert(sector == std::vector<std::uint8_t>(kRawSectorBytes, 0xaa));
	assert(bios.size() == kPsxBiosBytes && bios[1] == 7);
}

void TestTheRegionAndGameIdComeFromTheDisc()
{
	std::vector<std::uint8_t> bios;
	FakeSpi spi;
	MisterPsxDisc disc(spi, true, Disc(&bios), MisterPsxBlankMemcard());
	assert(disc.region() == PsxRegion::europe);
	assert(disc.game_id() == "SLES-12345");
	// Without the licence text, the id's prefix names the region.
	const PsxSectorReader read = [](std::uint32_t lba, std::uint8_t* out) {
		const auto sector = Sector(lba == 154 ? 0 : lba - 150);
		std::memcpy(out, sector.data(), sector.size());
	};
	assert(MisterPsxRegion(read) == PsxRegion::europe);
	const PsxSectorReader blank = [](std::uint32_t, std::uint8_t* out) { std::memset(out, 0, kRawSectorBytes); };
	assert(MisterPsxRegion(blank) == PsxRegion::unknown && MisterPsxGameId(blank).empty());
}

std::vector<std::uint8_t> Received(const FakeSpi& spi, std::uint16_t index)
{
	std::vector<std::uint8_t> bytes;
	bool active = false;
	for (const auto& call : spi.log) {
		if (call.target != kFileIoTarget) continue;
		if (call.words[0] == 0x55) active = call.words[1] == index;
		if (active && call.words[0] == 0x54)
			for (std::size_t i = 1; i < call.words.size(); ++i) {
				bytes.push_back(std::uint8_t(call.words[i]));
				bytes.push_back(std::uint8_t(call.words[i] >> 8));
			}
	}
	return bytes;
}

void TestMountSendsBiosTrackInfoCardAndDisc()
{
	std::vector<std::uint8_t> bios;
	FakeSpi spi;
	MisterPsxDisc disc(spi, true, Disc(&bios), MisterPsxBlankMemcard());
	assert(disc.Mount(bios, 100).ok());
	assert(Received(spi, 0xc0) == bios);
	assert(Received(spi, 251) == MisterPsxTrackInfo({{0, 0, true}, {20, 22, false}}, kSectors, PsxRegion::europe, true));
	std::vector<std::vector<std::uint16_t>> user;
	for (const auto& call : spi.log)
		if (call.target == kUserIoTarget) user.push_back(call.words);
	const std::uint32_t cd = 190 * kRawSectorBytes;
	assert((user == std::vector<std::vector<std::uint16_t>>{
		{0x1d, 0, 2, 0, 0}, {0x1c, 1u << 2},
		{0x1d, std::uint16_t(cd), std::uint16_t(cd >> 16), 0, 0}, {0x1c, (1u << 1) | 0x80}}));
	assert(!disc.Mount(std::vector<std::uint8_t>(16), 100).ok());
}

void TestPollAnswersCdReadsWithRawSectors()
{
	std::vector<std::uint8_t> bios;
	FakeSpi spi;
	MisterPsxDisc disc(spi, true, Disc(&bios), MisterPsxBlankMemcard());
	// Two blocks from LBA 151 on slot 1 (BLKSZ 3 as PSX_MiSTer declares).
	spi.status.push_back({0x8000 | (1u << 9) | (3u << 6) | (1u << 2) | 1, 0, 151, 0});
	assert(disc.Poll(100).ok());
	assert(spi.log[0].words == std::vector<std::uint16_t>{0x34});
	const auto& read = spi.log[2].words;
	assert(read[0] == 0x117 && read.size() == 1 + kRawSectorBytes);
	std::vector<std::uint8_t> bytes;
	for (std::size_t i = 1; i < read.size(); ++i) {
		bytes.push_back(std::uint8_t(read[i]));
		bytes.push_back(std::uint8_t(read[i] >> 8));
	}
	auto expected = Sector(1);
	const auto second = Sector(2);
	expected.insert(expected.end(), second.begin(), second.end());
	assert(bytes == expected);
	assert(spi.bursts == std::vector<std::uint16_t>{0x117});
	// The poll ends at the first status with no request.
	assert(spi.log.size() == 4 && spi.log[3].words[0] == 0x16);
}

void TestTheMemoryCardTakesWritesAndReadsThemBack()
{
	std::vector<std::uint8_t> bios;
	FakeSpi spi;
	MisterPsxDisc disc(spi, true, Disc(&bios), MisterPsxBlankMemcard());
	const std::uint16_t card = 0x8000 | (3u << 6) | (2u << 2);
	spi.status.push_back({std::uint16_t(card | 2), 0, 1, 0});
	spi.status.push_back({std::uint16_t(card | 1), 0, 1, 0});
	assert(disc.Poll(100).ok());
	const auto& write = spi.log[2].words;
	assert(write[0] == 0x218 && write.size() == 1 + 512);
	assert(disc.memcard()[1024] == 0x01 && disc.memcard()[1025] == 0x40);
	assert(disc.memcard()[2046] == 0x00 && disc.memcard()[2047] == 0x42);
	assert(disc.memcard()[0] == 'M' && disc.memcard()[2048] == 0xff);
	const auto& read = spi.log[4].words;
	assert(read[0] == 0x217 && read.size() == 1 + 512 && read[1] == 0x4001 && read[512] == 0x4200);
	assert(spi.bursts.empty());
}

void TestABlankCardIsFormatted()
{
	const auto card = MisterPsxBlankMemcard();
	assert(card.size() == kPsxMemcardBytes);
	assert(card[0] == 'M' && card[1] == 'C' && card[127] == 0x0e);
	assert(card[63 * 128] == 'M' && card[63 * 128 + 127] == 0x0e);
	for (unsigned block = 1; block < 16; ++block)
		assert(card[block * 128] == 0xa0 && card[block * 128 + 8] == 0xff && card[block * 128 + 127] == 0xa0);
	for (unsigned frame = 16; frame < 36; ++frame)
		assert(card[frame * 128] == 0xff && card[frame * 128 + 3] == 0xff && card[frame * 128 + 127] == 0);
	assert(card[36 * 128] == 0 && card[64 * 128] == 0);
}

} // namespace

int main()
{
	TestTheKeptCopyIsNotReadWholeAgain();
	TestTheTrackInfoIsMainsDiskT();
	TestTheTrackInfoCountsInBcd();
	TestSectorsFollowTheLeadInAndEndOfDisc();
	TestTheRegionAndGameIdComeFromTheDisc();
	TestMountSendsBiosTrackInfoCardAndDisc();
	TestPollAnswersCdReadsWithRawSectors();
	TestTheMemoryCardTakesWritesAndReadsThemBack();
	TestABlankCardIsFormatted();
	puts("mister_psx_test: PASS");
	return 0;
}
