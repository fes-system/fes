// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/atapi_cd.hpp"
#include "native/generated/fes_pc386_atapi_cd.hpp"

#include <algorithm>
#include <cassert>
#include <chrono>
#include <condition_variable>
#include <cstdio>
#include <cstring>
#include <fcntl.h>
#include <functional>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <unistd.h>
#include <vector>

using namespace mister::native;
using namespace mister::native::generated;

namespace {

std::uint16_t ReadBe16(const std::uint8_t* p)
{
	return static_cast<std::uint16_t>((std::uint16_t(p[0]) << 8) | p[1]);
}

std::uint32_t ReadBe32(const std::uint8_t* p)
{
	return (std::uint32_t(p[0]) << 24) | (std::uint32_t(p[1]) << 16) |
		(std::uint32_t(p[2]) << 8) | p[3];
}

std::uint64_t ReadLe64(const std::uint8_t* base, std::size_t off)
{
	std::uint64_t v = 0;
	std::memcpy(&v, base + off, sizeof(v));
	return v;
}

void WriteLe64(std::uint8_t* base, std::size_t off, std::uint64_t v)
{
	std::memcpy(base + off, &v, sizeof(v));
}

std::vector<std::uint8_t> MakeTestIso(std::uint32_t sectors)
{
	std::vector<std::uint8_t> iso(std::size_t(sectors) * FesPc386AtapiCdSectorBytes, 0);
	for (std::uint32_t lba = 0; lba < sectors; ++lba) {
		std::uint8_t* s = iso.data() + std::size_t(lba) * FesPc386AtapiCdSectorBytes;
		for (std::size_t i = 0; i < FesPc386AtapiCdSectorBytes; ++i) {
			s[i] = static_cast<std::uint8_t>((lba * 17u + i) & 0xffu);
		}
	}
	return iso;
}

void TestMsfHelpers()
{
	std::uint8_t m = 0, s = 0, f = 0;
	AtapiCdLbaToMsf(0, &m, &s, &f);
	assert(m == 0 && s == 2 && f == 0);
	assert(AtapiCdMsfToLba(m, s, f) == 0);

	AtapiCdLbaToMsf(4500, &m, &s, &f);
	assert(m == 1 && s == 2 && f == 0);
	assert(AtapiCdMsfToLba(m, s, f) == 4500);
}

void TestCueParsingAndMixedMode()
{
	char dir_tmpl[] = "/tmp/fes-atapi-cue-XXXXXX";
	char* dir = mkdtemp(dir_tmpl);
	assert(dir != nullptr);
	const std::string bin_path = std::string(dir) + "/disc.bin";
	const std::string cue_path = std::string(dir) + "/disc.cue";

	// 4 sectors: track 1 = 2 Mode1/2352 data sectors, track 2 = 1 sector pregap + 1 audio sector.
	std::vector<std::uint8_t> bin(4u * 2352u, 0);
	for (int s = 0; s < 2; ++s) {
		std::uint8_t* sec = bin.data() + s * 2352;
		sec[15] = 0x01;
		for (int i = 0; i < 2048; ++i) sec[16 + i] = static_cast<std::uint8_t>(s + i);
	}
	for (int i = 0; i < 2352; ++i) {
		bin[3 * 2352 + i] = static_cast<std::uint8_t>(0xa0 + (i & 0x1f));
	}

	{
		FILE* bf = std::fopen(bin_path.c_str(), "wb");
		assert(bf != nullptr);
		assert(std::fwrite(bin.data(), 1, bin.size(), bf) == bin.size());
		std::fclose(bf);

		FILE* cf = std::fopen(cue_path.c_str(), "w");
		assert(cf != nullptr);
		std::fprintf(cf,
			"FILE \"disc.bin\" BINARY\n"
			"  TRACK 01 MODE1/2352\n"
			"    INDEX 01 00:00:00\n"
			"  TRACK 02 AUDIO\n"
			"    INDEX 00 00:00:02\n"
			"    INDEX 01 00:00:03\n");
		std::fclose(cf);
	}

	std::unique_ptr<AtapiCdDisc> disc;
	std::string err;
	assert(AtapiCdDisc::OpenFile(cue_path, &disc, &err));
	assert(disc != nullptr);
	assert(disc->total_sectors() == 4);
	assert(disc->tracks().size() == 2);
	assert(disc->tracks()[0].number == 1 && !disc->tracks()[0].is_audio &&
		disc->tracks()[0].start_lba == 0 && disc->tracks()[0].end_lba == 2);
	assert(disc->tracks()[1].number == 2 && disc->tracks()[1].is_audio &&
		disc->tracks()[1].pregap_lba == 2 && disc->tracks()[1].start_lba == 3 &&
		disc->tracks()[1].end_lba == 4);

	std::uint8_t user[2048];
	assert(disc->ReadUser2048(1, user));
	assert(user[0] == 1 && user[10] == 11);
	assert(!disc->ReadUser2048(3, user)); // Audio track rejected for ReadUser2048

	std::uint8_t raw[2352];
	assert(disc->ReadRaw2352(3, raw));
	assert(raw[0] == 0xa0 && raw[1] == 0xa1);

	std::remove(cue_path.c_str());
	std::remove(bin_path.c_str());
	rmdir(dir);
}

// A CD-i disc's CDI/2352 track holds raw Mode 2 sectors, read as MODE2/2352 is.
void TestCueCdiTrack()
{
	char dir_tmpl[] = "/tmp/fes-atapi-cdi-XXXXXX";
	char* dir = mkdtemp(dir_tmpl);
	assert(dir != nullptr);
	const std::string bin_path = std::string(dir) + "/disc.bin";
	const std::string cue_path = std::string(dir) + "/disc.cue";
	std::vector<std::uint8_t> bin(2u * 2352u, 0);
	bin[2352 + 15] = 0x02;
	bin[2352 + 24] = 0x5a;
	FILE* bf = std::fopen(bin_path.c_str(), "wb");
	assert(bf != nullptr);
	assert(std::fwrite(bin.data(), 1, bin.size(), bf) == bin.size());
	std::fclose(bf);
	FILE* cf = std::fopen(cue_path.c_str(), "w");
	assert(cf != nullptr);
	std::fprintf(cf, "FILE \"disc.bin\" BINARY\n  TRACK 01 CDI/2352\n    INDEX 01 00:00:00\n");
	std::fclose(cf);

	std::unique_ptr<AtapiCdDisc> disc;
	std::string err;
	assert(AtapiCdDisc::OpenFile(cue_path, &disc, &err));
	assert(disc->total_sectors() == 2 && disc->tracks().size() == 1 && !disc->tracks()[0].is_audio);
	std::uint8_t raw[2352];
	assert(disc->ReadRaw2352(1, raw));
	assert(raw[15] == 0x02 && raw[24] == 0x5a);
	std::uint8_t user[2048];
	assert(disc->ReadUser2048(1, user));
	assert(user[0] == 0x5a);

	std::remove(cue_path.c_str());
	std::remove(bin_path.c_str());
	rmdir(dir);
}

void TestCommandsAndState()
{
	AtapiCdDevice dev;

	// IDENTIFY PACKET words
	std::uint16_t id[256];
	AtapiCdDevice::FillIdentifyPacket(id);
	assert((id[0] >> 14) == 2 && ((id[0] >> 8) & 0x1f) == 5 && (id[0] & 0x80) != 0);
	assert(id[49] == 0x0200);

	// Empty tray: TEST UNIT READY -> NOT READY 02/3A/00
	std::uint8_t tur[12] = {0x00};
	auto r = dev.ExecutePacket(tur);
	assert(r.status == FesPc386AtapiCdStatusCheck && r.sense_key == 0x02 && r.asc == 0x3a);

	// INQUIRY always succeeds cleanly
	std::uint8_t inq[12] = {0x12, 0, 0, 0, 36, 0};
	r = dev.ExecutePacket(inq);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 36);
	assert(r.data_in[0] == 0x05 && r.data_in[1] == 0x80);

	// Insert disc -> Unit Attention on first non-exempt command, then clear
	dev.InsertDisc(AtapiCdDisc::FromIsoBytes(MakeTestIso(32)));
	r = dev.ExecutePacket(tur);
	assert(r.status == FesPc386AtapiCdStatusCheck && r.sense_key == 0x06 && r.asc == 0x28);

	std::uint8_t req_sense[12] = {0x03, 0, 0, 0, 18, 0};
	r = dev.ExecutePacket(req_sense);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 18 && r.data_in[2] == 0x06);

	r = dev.ExecutePacket(tur);
	assert(r.status == FesPc386AtapiCdStatusGood);

	// READ CAPACITY
	std::uint8_t cap[12] = {0x25};
	r = dev.ExecutePacket(cap);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 8);
	assert(ReadBe32(&r.data_in[0]) == 31 && ReadBe32(&r.data_in[4]) == 2048);

	// READ(10) multi-sector, 0-length, out-of-range
	std::uint8_t rd10[12] = {0x28, 0, 0, 0, 0, 5, 0, 0, 3, 0};
	r = dev.ExecutePacket(rd10);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 3u * 2048u);
	assert(r.data_in[0] == static_cast<std::uint8_t>((5u * 17u) & 0xffu));
	assert(r.data_in[2 * 2048 + 7] == static_cast<std::uint8_t>((7u * 17u + 7u) & 0xffu));

	rd10[8] = 0; // 0 blocks
	r = dev.ExecutePacket(rd10);
	assert(r.status == FesPc386AtapiCdStatusGood && r.direction == FesPc386AtapiCdDirNone);

	rd10[5] = 31; rd10[8] = 2; // OOR
	r = dev.ExecutePacket(rd10);
	assert(r.status == FesPc386AtapiCdStatusCheck && r.sense_key == 0x05 && r.asc == 0x21);

	// READ(12)
	std::uint8_t rd12[12] = {0xa8, 0, 0, 0, 0, 10, 0, 0, 0, 2, 0, 0};
	r = dev.ExecutePacket(rd12);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 4096);

	// READ CD (2048 user only = 0x10 and 2352 raw = 0xF8)
	std::uint8_t rdcd[12] = {0xbe, 0, 0, 0, 0, 1, 0, 0, 1, 0x10, 0, 0};
	r = dev.ExecutePacket(rdcd);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 2048);
	rdcd[9] = 0xf8;
	r = dev.ExecutePacket(rdcd);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 2352);
	assert(r.data_in[0] == 0x00 && r.data_in[1] == 0xff && r.data_in[15] == 0x01);
	assert(r.data_in[16] == static_cast<std::uint8_t>(17u & 0xffu));

	// READ TOC format 0, 1, 2 & SFF-8020i legacy format bits in cdb[9]
	std::uint8_t toc[12] = {0x43, 0x02, 0, 0, 0, 0, 1, 0, 64, 0};
	r = dev.ExecutePacket(toc);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 20);
	assert(ReadBe16(&r.data_in[0]) == 18 && r.data_in[2] == 1 && r.data_in[3] == 1);
	assert(r.data_in[6] == 1 && r.data_in[14] == 0xaa);

	std::uint8_t toc_aa[12] = {0x43, 0x00, 0, 0, 0, 0, 0xaa, 0, 12, 0};
	r = dev.ExecutePacket(toc_aa);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 12);
	assert(ReadBe16(&r.data_in[0]) == 10 && r.data_in[2] == 1 && r.data_in[3] == 1);
	assert(r.data_in[6] == 0xaa);

	toc[9] = 0x80; // legacy SFF-8020i format 2 (Full TOC)
	r = dev.ExecutePacket(toc);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 4 + 4 * 11);

	// MODE SENSE(10) and MODE SELECT(10) round-trip on page 0x0E
	std::uint8_t msense[12] = {0x5a, 0, 0x0e, 0, 0, 0, 0, 0, 64, 0};
	r = dev.ExecutePacket(msense);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in.size() == 24);
	assert(r.data_in[8] == 0x0e && r.data_in[17] == 0xff);

	std::uint8_t msel[12] = {0x55, 0x10, 0, 0, 0, 0, 0, 0, 24, 0};
	r = dev.ExecutePacket(msel);
	assert(r.expects_data_out && r.total_bytes == 24);
	std::vector<std::uint8_t> payload = {
		0, 0, 0, 0, 0, 0, 0, 0,
		0x0e, 0x0e, 0x04, 0, 0, 0, 0, 75,
		0x01, 0x80, 0x02, 0x40, 0, 0, 0, 0
	};
	r = dev.FinishDataOut(msel, payload.data(), payload.size());
	assert(r.status == FesPc386AtapiCdStatusGood);
	assert(dev.audio_control().volume[0] == 0x80 && dev.audio_control().volume[1] == 0x40);

	// PLAY AUDIO / SUB-CHANNEL / PAUSE / STOP on an audio track
	std::vector<std::uint8_t> aud(10u * 2352u, 0x5a);
	AtapiCdTrack atr;
	atr.number = 1; atr.control = 0x10; atr.sector_size = 2352; atr.is_audio = true;
	atr.start_lba = 0; atr.end_lba = 10;
	dev.InsertDisc(AtapiCdDisc::FromMemoryFiles({aud}, {atr}, 10));
	assert(dev.ExecutePacket(tur).status == FesPc386AtapiCdStatusCheck); // clear UA
	std::uint8_t play10[12] = {0x45, 0, 0, 0, 0, 2, 0, 0, 5, 0};
	assert(dev.ExecutePacket(play10).status == FesPc386AtapiCdStatusGood);
	assert(dev.audio_status() == AtapiCdDevice::kAudioPlaying && dev.audio_lba() == 2);

	std::uint8_t pause[12] = {0x4b, 0, 0, 0, 0, 0, 0, 0, 0, 0};
	assert(dev.ExecutePacket(pause).status == FesPc386AtapiCdStatusGood);
	assert(dev.audio_status() == AtapiCdDevice::kAudioPaused);

	std::uint8_t subq[12] = {0x42, 0, 0x40, 0x01, 0, 0, 0, 0, 16, 0};
	r = dev.ExecutePacket(subq);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in[1] == AtapiCdDevice::kAudioPaused);

	std::uint8_t stop[12] = {0x4e};
	assert(dev.ExecutePacket(stop).status == FesPc386AtapiCdStatusGood);
	assert(dev.audio_status() == AtapiCdDevice::kAudioNoStatus);

	// GET EVENT STATUS NOTIFICATION + PREVENT + START STOP UNIT
	std::uint8_t gesn[12] = {0x4a, 0x01, 0, 0, 0x10, 0, 0, 0, 8, 0};
	r = dev.ExecutePacket(gesn);
	assert(r.status == FesPc386AtapiCdStatusGood && r.data_in[4] == 2);
	std::uint8_t prev[12] = {0x1e, 0, 0, 0, 1, 0};
	assert(dev.ExecutePacket(prev).status == FesPc386AtapiCdStatusGood && dev.locked());
	std::uint8_t eject[12] = {0x1b, 0, 0, 0, 2, 0};
	r = dev.ExecutePacket(eject);
	assert(r.status == FesPc386AtapiCdStatusCheck && r.asc == 0x53); // Locked

	// Unknown command -> ILLEGAL REQUEST 05/20/00
	std::uint8_t bogus[12] = {0xff};
	r = dev.ExecutePacket(bogus);
	assert(r.status == FesPc386AtapiCdStatusCheck && r.sense_key == 0x05 && r.asc == 0x20);
}

void TestWindowServiceRingWrapAndDataOut()
{
	std::vector<std::uint8_t> region(AtapiCdWindowService::kRequiredRegionBytes, 0);
	AtapiCdWindowService svc;
	// 2500 sectors = 5,120,000 bytes > FesPc386AtapiCdRingBytes (4,128,768), forcing ring wrap.
	const auto iso = MakeTestIso(2500);
	svc.device().InsertDisc(AtapiCdDisc::FromIsoBytes(iso));
	svc.Init(region.data(), region.size());

	// Verify magic & IDENTIFY PACKET in control page
	assert(ReadLe64(region.data(), FesPc386AtapiCdHostStatusOffset) & 0xffffffffull);
	assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdHostStatusOffset)) ==
		FesPc386AtapiCdMagic);
	std::uint16_t id0 = 0;
	std::memcpy(&id0, region.data() + FesPc386AtapiCdIdentifyOffset, 2);
	assert(id0 == 0x85c0u);

	auto post_req = [&](std::uint32_t seq, std::uint8_t flags, const std::uint8_t cdb[12]) {
		std::uint64_t lo = 0, hi = 0;
		for (int i = 0; i < 8; ++i) lo |= std::uint64_t(cdb[i]) << (i * 8);
		for (int i = 0; i < 4; ++i) hi |= std::uint64_t(cdb[8 + i]) << (i * 8);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 8, lo);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 16, hi);
		WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset, std::uint64_t(seq) << 32);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset,
			std::uint64_t(seq) | (std::uint64_t(2048) << 32) | (std::uint64_t(flags) << 48));
	};

	// Clear unit attention first
	const std::uint8_t tur[12] = {0x00};
	post_req(1, 0, tur);
	svc.Poll(region.data(), region.size());
	assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdFinalOffset)) == 1u);

	// Read 2200 sectors = 4,505,600 bytes across the 4,128,768-byte ring
	const std::uint8_t rd10[12] = {0x28, 0, 0, 0, 0, 0, 0, 0x08, 0x98, 0}; // 0x0898 = 2200
	post_req(2, 0, rd10);
	svc.Poll(region.data(), region.size());

	const std::uint64_t resp0 = ReadLe64(region.data(), FesPc386AtapiCdResponseOffset);
	assert(static_cast<std::uint32_t>(resp0) == 2u);
	assert(((resp0 >> 32) & 0xffu) == FesPc386AtapiCdDirIn);
	assert(ReadLe64(region.data(), FesPc386AtapiCdResponseOffset + 8) == 2200ull * 2048ull);

	const std::uint8_t* ring = region.data() + (FesPc386AtapiCdRingOffset - FesPc386AtapiCdControlOffset);
	std::vector<std::uint8_t> received;
	received.reserve(2200u * 2048u);
	std::uint32_t consumed = 0;
	while (consumed < 2200u * 2048u) {
		const std::uint64_t prod_w = ReadLe64(region.data(), FesPc386AtapiCdProducedOffset);
		assert(static_cast<std::uint32_t>(prod_w >> 32) == 2u);
		const std::uint32_t prod = static_cast<std::uint32_t>(prod_w);
		assert(prod >= consumed && prod - consumed <= FesPc386AtapiCdRingBytes);
		while (consumed < prod) {
			received.push_back(ring[consumed % FesPc386AtapiCdRingBytes]);
			++consumed;
		}
		WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset,
			std::uint64_t(consumed) | (2ull << 32));
		svc.Poll(region.data(), region.size());
	}
	assert(received.size() == 2200u * 2048u);
	assert(std::equal(received.begin(), received.end(), iso.begin()));
	assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdFinalOffset)) == 2u);
	assert(!svc.command_active());

	// Data-out test via window service (MODE SELECT 10)
	const std::uint8_t msel[12] = {0x55, 0x10, 0, 0, 0, 0, 0, 0, 24, 0};
	post_req(3, 0, msel);
	svc.Poll(region.data(), region.size());
	assert(svc.command_active());
	const std::uint8_t mod_payload[24] = {
		0, 0, 0, 0, 0, 0, 0, 0,
		0x0e, 0x0e, 0x04, 0, 0, 0, 0, 75,
		0x01, 0x33, 0x02, 0x44, 0, 0, 0, 0
	};
	std::memcpy(const_cast<std::uint8_t*>(ring), mod_payload, sizeof(mod_payload));
	WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset, 24ull | (3ull << 32));
	svc.Poll(region.data(), region.size());
	assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdFinalOffset)) == 3u);
	assert(svc.device().audio_control().volume[0] == 0x33);
}

void TestFesCdContainerAndCddaWindowService()
{
	// Build a 500-sector FESCD01 image: Track 1 = 20 Mode1/2048 sectors, Track 2 = 2 pregap + 478 audio sectors.
	constexpr std::uint32_t kDataSectors = 20;
	constexpr std::uint32_t kPregapSectors = 2;
	constexpr std::uint32_t kAudioSectors = 478;
	constexpr std::uint32_t kTotalSectors = kDataSectors + kPregapSectors + kAudioSectors;
	constexpr std::uint64_t kDataOffset = 4096;
	constexpr std::uint64_t kAudioOffset = kDataOffset + kDataSectors * 2048ull;
	constexpr std::uint64_t kPayloadBytes = kDataSectors * 2048ull + kAudioSectors * 2352ull;
	std::vector<std::uint8_t> img(4096u + kPayloadBytes, 0);

	auto write_le16 = [](std::uint8_t* p, std::uint16_t v) {
		p[0] = static_cast<std::uint8_t>(v & 0xffu);
		p[1] = static_cast<std::uint8_t>(v >> 8);
	};
	auto write_le32 = [](std::uint8_t* p, std::uint32_t v) {
		for (int i = 0; i < 4; ++i) p[i] = static_cast<std::uint8_t>((v >> (i * 8)) & 0xffu);
	};
	auto write_le64_p = [](std::uint8_t* p, std::uint64_t v) {
		for (int i = 0; i < 8; ++i) p[i] = static_cast<std::uint8_t>((v >> (i * 8)) & 0xffu);
	};

	std::memcpy(img.data(), "FESCD01\0", 8);
	write_le32(img.data() + 8, 1);
	write_le32(img.data() + 12, 2);
	write_le32(img.data() + 16, kTotalSectors);
	write_le32(img.data() + 20, 4096);
	write_le64_p(img.data() + 24, kPayloadBytes);

	// Track 1
	std::uint8_t* t1 = img.data() + 32;
	t1[0] = 1; t1[1] = 0x14; t1[2] = 0;
	write_le16(t1 + 4, 2048); write_le16(t1 + 6, 0);
	write_le32(t1 + 8, 0); write_le32(t1 + 12, 0); write_le32(t1 + 16, kDataSectors);
	write_le64_p(t1 + 24, kDataOffset);

	// Track 2
	std::uint8_t* t2 = img.data() + 32 + 40;
	t2[0] = 2; t2[1] = 0x10; t2[2] = 1;
	write_le16(t2 + 4, 2352); write_le16(t2 + 6, 0);
	write_le32(t2 + 8, kDataSectors);
	write_le32(t2 + 12, kDataSectors + kPregapSectors);
	write_le32(t2 + 16, kTotalSectors);
	write_le64_p(t2 + 24, kAudioOffset);

	for (std::uint32_t s = 0; s < kDataSectors; ++s) {
		img[kDataOffset + s * 2048u] = static_cast<std::uint8_t>(0x30 + s);
	}
	for (std::uint32_t s = 0; s < kAudioSectors; ++s) {
		std::uint8_t* sec = img.data() + kAudioOffset + s * 2352u;
		sec[0] = static_cast<std::uint8_t>(s & 0xffu);
		sec[1] = static_cast<std::uint8_t>((s >> 8) & 0xffu);
		sec[2351] = 0x77;
	}

	char tmpl[] = "/tmp/fes-cd-bin-XXXXXX";
	const int fd = mkstemp(tmpl);
	assert(fd >= 0);
	const std::size_t wr = static_cast<std::size_t>(write(fd, img.data(), img.size()));
	close(fd);
	assert(wr == img.size());

	std::unique_ptr<AtapiCdDisc> disc;
	std::string err;
	assert(AtapiCdDisc::OpenFile(tmpl, &disc, &err));
	assert(disc != nullptr && disc->total_sectors() == kTotalSectors && disc->tracks().size() == 2);
	std::remove(tmpl);

	std::vector<std::uint8_t> region(AtapiCdWindowService::kRequiredRegionBytes, 0);
	AtapiCdWindowService svc;
	svc.device().InsertDisc(std::move(disc));
	svc.Init(region.data(), region.size());

	auto post_req = [&](std::uint32_t seq, const std::uint8_t cdb[12]) {
		std::uint64_t lo = 0, hi = 0;
		for (int i = 0; i < 8; ++i) lo |= std::uint64_t(cdb[i]) << (i * 8);
		for (int i = 0; i < 4; ++i) hi |= std::uint64_t(cdb[8 + i]) << (i * 8);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 8, lo);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 16, hi);
		WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset, std::uint64_t(seq) << 32);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset,
			std::uint64_t(seq) | (std::uint64_t(2048) << 32));
	};

	const std::uint8_t tur[12] = {0x00};
	post_req(1, tur);
	svc.Poll(region.data(), region.size()); // clears Unit Attention

	// A FESCD01 disc is read from its file, so sequential READ CD reads ahead.
	std::uint8_t read_cd[12] = {0xbe, 0, 0, 0, 0, 0, 0, 0, 1, 0xf8, 0, 0};
	(void)svc.device().ExecutePacket(read_cd);
	read_cd[5] = 1;
	assert(svc.device().ExecutePacket(read_cd).status == FesPc386AtapiCdStatusGood);
	assert(svc.device().disc()->reading_ahead());

	// PLAY AUDIO(10) on track 2 for 460 sectors (> 445-slot ring -> forces refill & wrap).
	const std::uint32_t play_start = kDataSectors + kPregapSectors;
	const std::uint16_t play_len = 460;
	const std::uint8_t play10[12] = {
		0x45, 0,
		0, 0, 0, static_cast<std::uint8_t>(play_start),
		0, static_cast<std::uint8_t>(play_len >> 8), static_cast<std::uint8_t>(play_len & 0xff), 0
	};
	post_req(2, play10);
	svc.Poll(region.data(), region.size());

	assert(svc.cdda_active());
	const std::uint64_t ctl0 = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl0 & FesPc386AtapiCdCddaCtlPlayBit) != 0);
	assert((ctl0 & FesPc386AtapiCdCddaCtlPauseBit) == 0);
	const std::uint16_t gen1 = static_cast<std::uint16_t>((ctl0 >> 32) & 0xffffu);
	assert(gen1 == 1);
	const std::uint64_t range1 = ReadLe64(region.data(), FesPc386AtapiCdCddaRangeOffset);
	assert(static_cast<std::uint32_t>(range1) == play_start && static_cast<std::uint32_t>(range1 >> 32) == play_len);

	// Initial watermark = 75 sectors produced.
	const std::uint64_t prod1 = ReadLe64(region.data(), FesPc386AtapiCdCddaProducedOffset);
	assert(static_cast<std::uint32_t>(prod1) == FesPc386AtapiCdCddaStartWatermark);
	assert(static_cast<std::uint16_t>(prod1 >> 32) == gen1);

	// Simulate FPGA startup acknowledgement for gen1 before consuming sectors.
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset, std::uint64_t(gen1) << 32);
	svc.Poll(region.data(), region.size());

	// Simulate core consuming 30 sectors and verify live READ SUB-CHANNEL sees LBA = play_start + 30.
	WriteLe64(region.data(), FesPc386AtapiCdCddaPositionOffset,
		std::uint64_t(30) | (std::uint64_t(gen1) << 48));
	for (int i = 0; i < 30; ++i) svc.Poll(region.data(), region.size());
	assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdCddaProducedOffset)) == play_len);

	const std::uint8_t subq[12] = {0x42, 0, 0x40, 0x01, 0, 0, 0, 0, 16, 0};
	post_req(3, subq);
	svc.Poll(region.data(), region.size());
	const std::uint8_t* data_ring = region.data() + (FesPc386AtapiCdRingOffset - FesPc386AtapiCdControlOffset);
	assert(data_ring[1] == AtapiCdDevice::kAudioPlaying);
	assert(data_ring[6] == 2); // Track 2
	assert(ReadBe32(&data_ring[8]) == play_start + 30u);
	assert(ReadBe32(&data_ring[12]) == 30u);

	// Check wrapped slot (sector 450 -> slot 450 % 445 = 5) in CD-DA ring.
	const std::uint8_t* cdda_ring = region.data() + (FesPc386AtapiCdCddaOffset - FesPc386AtapiCdControlOffset);
	const std::uint8_t* slot5 = cdda_ring + 5u * 2352u;
	assert(slot5[0] == static_cast<std::uint8_t>(450u & 0xffu) &&
		slot5[1] == static_cast<std::uint8_t>((450u >> 8) & 0xffu));

	// PAUSE sets PauseBit, then PLAY AUDIO replaces range using gen idle handshake.
	const std::uint8_t pause[12] = {0x4b};
	post_req(4, pause);
	svc.Poll(region.data(), region.size());
	assert((ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset) & FesPc386AtapiCdCddaCtlPauseBit) != 0);

	const std::uint8_t play_new[12] = {0x45, 0, 0, 0, 0, static_cast<std::uint8_t>(play_start + 5), 0, 0, 4, 0};
	post_req(5, play_new);
	svc.Poll(region.data(), region.size());
	// PlayBit cleared while waiting for gen1 idle.
	assert((ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset) & FesPc386AtapiCdCddaCtlPlayBit) == 0);
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset,
		(std::uint64_t(gen1) << 32) | (std::uint64_t(FesPc386AtapiCdCddaStatusIdleBit) << 48));
	svc.Poll(region.data(), region.size());
	const std::uint64_t ctl2 = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl2 & FesPc386AtapiCdCddaCtlPlayBit) != 0);
	assert(((ctl2 >> 32) & 0xffffu) == 2u);
	assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdCddaProducedOffset)) == 4u);

	// Natural completion on DoneBit clears PlayBit and sets kAudioCompleted.
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset, 2ull << 32); // startup ack gen=2
	svc.Poll(region.data(), region.size());
	WriteLe64(region.data(), FesPc386AtapiCdCddaPositionOffset,
		std::uint64_t(4) | (2ull << 48));
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset,
		(2ull << 32) | (std::uint64_t(FesPc386AtapiCdCddaStatusIdleBit | FesPc386AtapiCdCddaStatusDoneBit) << 48));
	svc.Poll(region.data(), region.size());
	assert(!svc.cdda_active());
	assert((ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset) & FesPc386AtapiCdCddaCtlPlayBit) == 0);
	assert(svc.device().audio_status() == AtapiCdDevice::kAudioCompleted);
}

void TestCddaStartupAckBeforeStopRace()
{
	std::vector<std::uint8_t> region(AtapiCdWindowService::kRequiredRegionBytes, 0);
	AtapiCdWindowService svc;
	std::vector<std::uint8_t> audio(64u * 2352u, 0x2a);
	AtapiCdTrack atr;
	atr.number = 1; atr.control = 0x10; atr.sector_size = 2352; atr.is_audio = true;
	atr.start_lba = 0; atr.end_lba = 64;
	svc.device().InsertDisc(AtapiCdDisc::FromMemoryFiles({audio}, {atr}, 64));
	svc.Init(region.data(), region.size());

	auto post_req = [&](std::uint32_t seq, const std::uint8_t cdb[12]) {
		std::uint64_t lo = 0, hi = 0;
		for (int i = 0; i < 8; ++i) lo |= std::uint64_t(cdb[i]) << (i * 8);
		for (int i = 0; i < 4; ++i) hi |= std::uint64_t(cdb[8 + i]) << (i * 8);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 8, lo);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 16, hi);
		WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset, std::uint64_t(seq) << 32);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset,
			std::uint64_t(seq) | (std::uint64_t(2048) << 32));
	};

	const std::uint8_t tur[12] = {0x00};
	post_req(1, tur);
	svc.Poll(region.data(), region.size());

	// 1. PLAY followed immediately by STOP before FPGA writes stat_gen=1:
	//    PlayBit must stay 1 until startup ack arrives, then drop for IdleBit.
	const std::uint8_t play1[12] = {0x45, 0, 0, 0, 0, 0, 0, 0, 16, 0};
	post_req(2, play1);
	svc.Poll(region.data(), region.size());
	assert(svc.cdda_active());
	assert((ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset) & FesPc386AtapiCdCddaCtlPlayBit) != 0);

	const std::uint8_t stop_cmd[12] = {0x4e}; // STOP PLAY/SCAN
	post_req(3, stop_cmd);
	svc.Poll(region.data(), region.size());
	// PlayBit MUST stay 1 while stat_gen != 1.
	std::uint64_t ctl = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl & FesPc386AtapiCdCddaCtlPlayBit) != 0);
	assert(((ctl >> 32) & 0xffffu) == 1u);

	// FPGA adopts gen1 and publishes CDDA_STATUS(gen1, IdleBit=0).
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset, 1ull << 32);
	svc.Poll(region.data(), region.size());
	// Now runtime clears PlayBit=0 to request stop.
	ctl = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl & FesPc386AtapiCdCddaCtlPlayBit) == 0);
	assert(((ctl >> 32) & 0xffffu) == 1u);
	assert(svc.cdda_active());

	// FPGA completes STOP handshake with IdleBit=1 for gen1.
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset,
		(1ull << 32) | (std::uint64_t(FesPc386AtapiCdCddaStatusIdleBit) << 48));
	svc.Poll(region.data(), region.size());
	assert(!svc.cdda_active());

	// 2. PLAY gen2 followed immediately by PLAY gen3 before FPGA acks gen2 startup.
	const std::uint8_t play2[12] = {0x45, 0, 0, 0, 0, 0, 0, 0, 8, 0};
	post_req(4, play2);
	svc.Poll(region.data(), region.size());
	ctl = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl & FesPc386AtapiCdCddaCtlPlayBit) != 0 && ((ctl >> 32) & 0xffffu) == 2u);

	const std::uint8_t play3[12] = {0x45, 0, 0, 0, 0, 10, 0, 0, 12, 0};
	post_req(5, play3);
	svc.Poll(region.data(), region.size());
	// Must keep PlayBit=1, gen=2 until FPGA acks gen2.
	ctl = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl & FesPc386AtapiCdCddaCtlPlayBit) != 0 && ((ctl >> 32) & 0xffffu) == 2u);

	// FPGA acks gen2 startup -> runtime clears PlayBit=0 -> FPGA acks gen2 idle -> gen3 starts.
	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset, 2ull << 32);
	svc.Poll(region.data(), region.size());
	ctl = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl & FesPc386AtapiCdCddaCtlPlayBit) == 0 && ((ctl >> 32) & 0xffffu) == 2u);

	WriteLe64(region.data(), FesPc386AtapiCdCddaStatusOffset,
		(2ull << 32) | (std::uint64_t(FesPc386AtapiCdCddaStatusIdleBit) << 48));
	svc.Poll(region.data(), region.size());
	ctl = ReadLe64(region.data(), FesPc386AtapiCdCddaCtlOffset);
	assert((ctl & FesPc386AtapiCdCddaCtlPlayBit) != 0 && ((ctl >> 32) & 0xffffu) == 3u);
}

// A disc whose reads stop at one sector until released, like a busy SD card.
class GatedReads {
public:
	void Read(std::uint32_t lba)
	{
		std::unique_lock<std::mutex> lock(mutex_);
		started_.push_back(lba);
		cv_.notify_all();
		cv_.wait(lock, [&]() { return lba != gate_; });
	}
	void SetGate(std::uint32_t lba)
	{
		std::lock_guard<std::mutex> lock(mutex_);
		gate_ = lba;
		cv_.notify_all();
	}
	std::vector<std::uint32_t> WaitStarted(std::uint32_t lba)
	{
		std::unique_lock<std::mutex> lock(mutex_);
		cv_.wait(lock, [&]() { return !started_.empty() && started_.back() == lba; });
		return started_;
	}

	static constexpr std::uint32_t kOpen = 0xffffffffu;

private:
	std::mutex mutex_;
	std::condition_variable cv_;
	std::uint32_t gate_ = kOpen;
	std::vector<std::uint32_t> started_;
};
constexpr std::uint32_t GatedReads::kOpen;

void TestReadAheadOnSlowStorage()
{
	GatedReads reads;
	std::vector<std::uint32_t> expected;
	const auto expect = [&](std::uint32_t begin, std::uint32_t end) {
		for (std::uint32_t lba = begin; lba < end; ++lba) expected.push_back(lba);
	};
	AtapiCdReadAhead ahead([&](std::uint32_t lba) { reads.Read(lba); });

	// Asking again while a read is stuck neither blocks nor repeats a sector.
	reads.SetGate(15);
	ahead.Want(10, 20);
	expect(10, 16);
	assert(reads.WaitStarted(15) == expected);
	ahead.Want(12, 30);
	std::this_thread::sleep_for(std::chrono::milliseconds(2));
	reads.SetGate(GatedReads::kOpen);
	expect(16, 30);
	assert(reads.WaitStarted(29) == expected);
	std::uint32_t slowest_lba = 0;
	assert(ahead.TakeSlowest(&slowest_lba) >= 2000);
	assert(slowest_lba >= 10 && slowest_lba < 30);

	// A jump back and a jump forward each start where the reader now is.
	ahead.Want(5, 8);
	expect(5, 8);
	assert(reads.WaitStarted(7) == expected);
	reads.SetGate(101);
	ahead.Want(100, 200);
	expect(100, 102);
	assert(reads.WaitStarted(101) == expected);
	ahead.Want(400, 402); // Drops the rest of the old range.
	reads.SetGate(GatedReads::kOpen);
	expect(400, 402);
	assert(reads.WaitStarted(401) == expected);
}

void TestReadCdReadsAheadOnlyWhenSequential()
{
	constexpr std::uint32_t kSectors = 1000;
	const std::vector<std::uint8_t> iso = MakeTestIso(kSectors);
	char path[] = "/tmp/fes-cd-ahead-XXXXXX";
	const int fd = mkstemp(path);
	assert(fd >= 0);
	const bool written = write(fd, iso.data(), iso.size()) == static_cast<ssize_t>(iso.size());
	close(fd);
	assert(written);
	std::unique_ptr<AtapiCdDisc> file_disc;
	const bool opened = AtapiCdDisc::OpenFile(path, &file_disc);
	std::remove(path);
	assert(opened);

	AtapiCdDevice file;
	AtapiCdDevice memory;
	file.InsertDisc(std::move(file_disc));
	memory.InsertDisc(AtapiCdDisc::FromIsoBytes(iso));
	const std::uint8_t tur[12] = {};
	(void)file.ExecutePacket(tur); // Clears UNIT ATTENTION.
	(void)memory.ExecutePacket(tur);

	const auto read_cd = [&](std::uint32_t lba, std::uint8_t count) {
		const std::uint8_t cdb[12] = {0xbe, 0, 0, 0, static_cast<std::uint8_t>(lba >> 8),
			static_cast<std::uint8_t>(lba), 0, 0, count, 0xf8, 0, 0};
		const AtapiCdCommandResult a = file.ExecutePacket(cdb);
		const AtapiCdCommandResult b = memory.ExecutePacket(cdb);
		assert(a.status == FesPc386AtapiCdStatusGood && b.status == FesPc386AtapiCdStatusGood);
		assert(a.data_in.size() == std::size_t(count) * 2352u);
		assert(a.data_in == b.data_in);
	};

	// Separate reads, and READ(10), start no read-ahead.
	read_cd(500, 10);
	read_cd(100, 10);
	const std::uint8_t read10[12] = {0x28, 0, 0, 0, 0, 110, 0, 0, 10, 0, 0, 0};
	assert(file.ExecutePacket(read10).status == FesPc386AtapiCdStatusGood);
	assert(!file.disc()->reading_ahead());

	// A read that continues the last one does; the data stays the same up to the
	// end of the disc and across a jump back.
	read_cd(110, 10);
	assert(file.disc()->reading_ahead());
	for (std::uint32_t lba = 120; lba + 75 <= kSectors; lba += 75) read_cd(lba, 75);
	read_cd(kSectors - 5, 5);
	for (std::uint32_t lba = 0; lba < 300; lba += 75) read_cd(lba, 75);
	assert(!memory.disc()->reading_ahead());
	file.EjectDisc(); // Stops a read-ahead that may still be running.
	assert(!file.has_disc());
}

// One command may ask for the whole disc: the answer comes in pieces, equal to
// what single-sector reads give, and never sits in memory as a whole.
void TestLongReadsComeInPieces()
{
	constexpr std::uint32_t kData = 200, kAudio = 2400, kTotal = kData + kAudio;
	const auto make_disc = [&]() {
		std::vector<std::vector<std::uint8_t>> files(2);
		files[0] = MakeTestIso(kData);
		files[1].resize(std::size_t(kAudio) * 2352u);
		for (std::size_t i = 0; i < files[1].size(); ++i) {
			files[1][i] = static_cast<std::uint8_t>(i * 7u + i / 2352u);
		}
		std::vector<AtapiCdTrack> tracks(2);
		tracks[0].end_lba = kData;
		tracks[1].number = 2;
		tracks[1].control = 0x10;
		tracks[1].sector_size = 2352;
		tracks[1].start_lba = tracks[1].pregap_lba = kData;
		tracks[1].end_lba = kTotal;
		tracks[1].file_index = 1;
		tracks[1].is_audio = true;
		return AtapiCdDisc::FromMemoryFiles(std::move(files), std::move(tracks), kTotal);
	};
	std::vector<std::uint8_t> region(AtapiCdWindowService::kRequiredRegionBytes, 0);
	AtapiCdWindowService svc;
	svc.device().InsertDisc(make_disc());
	svc.Init(region.data(), region.size());
	AtapiCdDevice single;
	single.InsertDisc(make_disc());
	const std::uint8_t tur[12] = {};
	(void)single.ExecutePacket(tur);
	(void)svc.device().ExecutePacket(tur);

	std::uint32_t seq = 0;
	const auto post = [&](const std::uint8_t cdb[12]) {
		++seq;
		std::uint64_t lo = 0, hi = 0;
		for (int i = 0; i < 8; ++i) lo |= std::uint64_t(cdb[i]) << (i * 8);
		for (int i = 0; i < 4; ++i) hi |= std::uint64_t(cdb[8 + i]) << (i * 8);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 8, lo);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset + 16, hi);
		WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset, std::uint64_t(seq) << 32);
		WriteLe64(region.data(), FesPc386AtapiCdRequestOffset, std::uint64_t(seq));
		svc.Poll(region.data(), region.size());
	};
	const auto produced = [&]() {
		const std::uint64_t w = ReadLe64(region.data(), FesPc386AtapiCdProducedOffset);
		assert(static_cast<std::uint32_t>(w >> 32) == seq);
		return static_cast<std::uint32_t>(w);
	};
	const std::uint8_t* const ring = region.data() +
		(FesPc386AtapiCdRingOffset - FesPc386AtapiCdControlOffset);
	// Takes the whole answer, and calls act once that much of it has arrived.
	const auto drain = [&](std::uint32_t total, std::uint32_t at, std::function<void()> act) {
		std::vector<std::uint8_t> got;
		while (got.size() < total) {
			const std::uint32_t prod = produced();
			assert(prod > got.size() && prod - got.size() <= FesPc386AtapiCdRingBytes);
			while (got.size() < prod) got.push_back(ring[got.size() % FesPc386AtapiCdRingBytes]);
			WriteLe64(region.data(), FesPc386AtapiCdConsumedOffset,
				std::uint64_t(got.size()) | (std::uint64_t(seq) << 32));
			if (act && got.size() >= at) {
				act();
				act = nullptr;
			}
			svc.Poll(region.data(), region.size());
		}
		assert(!svc.command_active());
		assert(static_cast<std::uint32_t>(ReadLe64(region.data(), FesPc386AtapiCdFinalOffset)) == seq);
		return got;
	};
	const auto final_status = [&]() {
		return static_cast<std::uint8_t>(ReadLe64(region.data(), FesPc386AtapiCdFinalOffset) >> 32);
	};

	// READ CD to the end of the disc, with the user data of each kind of sector.
	constexpr std::uint32_t kBytes = kData * 2048u + kAudio * 2352u;
	const std::uint8_t all[12] = {0xbe, 0, 0, 0, 0, 0, 0,
		static_cast<std::uint8_t>(kTotal >> 8), static_cast<std::uint8_t>(kTotal & 0xffu), 0x10, 0, 0};
	post(all);
	assert(ReadLe64(region.data(), FesPc386AtapiCdResponseOffset + 8) == kBytes);
	assert(produced() == AtapiCdDevice::kReadChunkSectors * 2048u); // Not a full ring at once.
	const auto got = drain(kBytes, 0, nullptr);
	assert(final_status() == FesPc386AtapiCdStatusGood);
	std::vector<std::uint8_t> want;
	for (std::uint32_t lba = 0; lba < kTotal; ++lba) {
		const std::uint8_t one[12] = {0xbe, 0, 0, 0, static_cast<std::uint8_t>(lba >> 8),
			static_cast<std::uint8_t>(lba), 0, 0, 1, 0x10, 0, 0};
		const auto r = single.ExecutePacket(one);
		assert(r.total_bytes == r.data_in.size() && r.stream.remaining == 0);
		want.insert(want.end(), r.data_in.begin(), r.data_in.end());
	}
	assert(got == want);

	// The next command ends a long read.
	post(all);
	const std::uint8_t two[12] = {0xbe, 0, 0, 0, 0, 5, 0, 0, 2, 0x10, 0, 0};
	post(two);
	assert(drain(4096, 0, nullptr) ==
		std::vector<std::uint8_t>(want.begin() + 5 * 2048, want.begin() + 7 * 2048));

	// READ(10) that runs into the audio track, and a disc that is taken out or changed
	// during a read: the promised length still arrives, then the command fails.
	const std::uint8_t into_audio[12] = {0x28, 0, 0, 0, 0, 100, 0, 0, 150, 0, 0, 0};
	post(into_audio);
	(void)drain(150u * 2048u, 0, nullptr);
	assert(final_status() == FesPc386AtapiCdStatusCheck && svc.device().asc() == 0x64);
	for (const bool change : {false, true}) {
		post(all);
		const auto cut = drain(kBytes, 1u << 20, [&]() {
			svc.device().EjectDisc();
			if (change) svc.device().InsertDisc(make_disc());
		});
		assert(std::equal(cut.begin(), cut.begin() + (1u << 20), want.begin()) && cut.back() == 0);
		assert(final_status() == FesPc386AtapiCdStatusCheck && svc.device().asc() == 0x3a);
		if (!change) svc.device().InsertDisc(make_disc());
		(void)svc.device().ExecutePacket(tur);
	}
}

} // namespace

int main()
{
	TestMsfHelpers();
	TestCueParsingAndMixedMode();
	TestCueCdiTrack();
	TestCommandsAndState();
	TestWindowServiceRingWrapAndDataOut();
	TestLongReadsComeInPieces();
	TestFesCdContainerAndCddaWindowService();
	TestCddaStartupAckBeforeStopRace();
	TestReadAheadOnSlowStorage();
	TestReadCdReadsAheadOnlyWhenSequential();
	return 0;
}
