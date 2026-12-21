// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_neogeo.hpp"
#include "native/hardware.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <cerrno>
#include <cstring>
#include <fcntl.h>
#include <string>
#include <sys/stat.h>
#include <unistd.h>

namespace mister { namespace native {
namespace {

std::uint32_t Le32(const std::vector<std::uint8_t>& bytes, std::size_t at)
{
	return std::uint32_t(bytes[at]) | std::uint32_t(bytes[at + 1]) << 8 | std::uint32_t(bytes[at + 2]) << 16 |
		std::uint32_t(bytes[at + 3]) << 24;
}

Error Refused(const std::string& message)
{
	return {ErrorCode::invalid_request, "Neo Geo launch: " + message, "request"};
}

// Main_MiSTer's NeoFile: four header bytes ("NEO", version 1), then
// little-endian sizes and the cartridge's NGH number; the name at byte 44.
constexpr std::size_t kNeoHeaderBytes = 4096, kNeoPSize = 4, kNeoSSize = 8, kNeoMSize = 12, kNeoV1Size = 16,
	kNeoV2Size = 20, kNeoCSize = 24, kNeoNgh = 40, kNeoName = 44;

// Main_MiSTer's neo_quirks: per NGH number, the legacy chip (hw), the CMC,
// PVC and SMA protection chips, extra RAM, unmirrored V ROMs, and the ROM and
// P ROM wait states.
struct NeoQuirk {
	std::uint16_t id;
	std::uint8_t hw, cmc, pvc, sma, xram, mir, rwait, pwait;
};
constexpr NeoQuirk kNeoQuirks[] = {
	{0x022, 0, 0, 0, 0, 0, 1, 0, 0}, // Blue's Journey
	{0x050, 0, 0, 0, 0, 0, 0, 1, 0}, // Ninja Commando
	{0x052, 1, 0, 0, 0, 0, 0, 0, 0}, // Super Sidekicks
	{0x047, 1, 0, 0, 0, 0, 0, 0, 0}, // Fatal Fury 2
	{0x006, 2, 0, 0, 0, 0, 0, 0, 0}, // Riding Hero
	{0x263, 0, 1, 0, 0, 0, 0, 0, 0}, // Metal Slug 4
	{0x253, 0, 1, 0, 2, 0, 0, 0, 0}, // Garou - Mark of the Wolves
	{0x251, 0, 0, 0, 1, 0, 0, 0, 0}, // King of Fighters 99
	{0x257, 0, 2, 0, 5, 0, 0, 0, 0}, // King of Fighters 2000
	{0x271, 0, 2, 1, 0, 0, 0, 0, 0}, // King of Fighters 2003
	{0x055, 0, 0, 0, 0, 0, 0, 1, 1}, // King of Fighters 94
	{0x266, 0, 2, 0, 0, 0, 0, 0, 0}, // Matrimelee
	{0x256, 0, 1, 0, 4, 0, 0, 0, 0}, // Metal Slug 3
	{0x268, 0, 0, 1, 0, 0, 0, 0, 0}, // Metal Slug 5
	{0x269, 0, 2, 1, 0, 0, 0, 0, 0}, // SNK vs Capcom
	{0x008, 0, 0, 0, 0, 1, 0, 0, 0}, // JockeyGP
	{0x3E7, 0, 0, 0, 0, 1, 0, 0, 0}, // V-Liner
};

constexpr std::size_t kMiB = 1u << 20;
constexpr std::size_t kVromBytes = 16 * kMiB;
// The core's SDRAM map (neogeo.sv): P from 2 MiB, sprites from CROM_START
// MiB, at least 3, which the end of the P download sets.
constexpr std::size_t kPBase = 2 * kMiB, kCromStartMin = 3 * kMiB;

// The configuration word load_neo sets from the header and its quirks.
std::uint32_t NeoConfig(const std::vector<std::uint8_t>& neo, std::size_t base, bool* mirrored, int* use_pcm)
{
	const std::uint32_t psize = Le32(neo, base + kNeoPSize), ssize = Le32(neo, base + kNeoSSize);
	const std::uint32_t ngh = Le32(neo, base + kNeoNgh);
	const auto name = [&](std::size_t at) { return char(neo[base + kNeoName + at]); };
	std::uint32_t hw = 0, pvc = 0, sma = 0, cmc = 0, mir = 1, rom_wait = 0, p_wait = 0, xram = 0, ms5p = 0;
	for (const NeoQuirk& quirk : kNeoQuirks) {
		if (quirk.id != ngh) continue;
		bool skip = false;
		switch (ngh) {
		case 0x0251: skip = psize != 9437184; break;   // kof99 prototype vs final
		case 0x0253: skip = psize != 9437184;          // garou prototype vs the SMA versions; garouh needs SMA 3
			if (name(27) == 'A') { sma = 3; cmc = 1; mir = 0; skip = true; }
			break;
		case 0x0256: skip = psize != 9437184; break;   // mslug3: SMA vs normal banking
		case 0x0263: skip = ssize != 524288; break;    // mslug4 bootlegs vs original
		case 0x0268: if (psize == 5242880) ms5p = 1;   // mslug5 bootlegs vs original
			skip = psize != 8388608;
			break;
		case 0x0269: skip = psize != 8388608;          // svc bootlegs vs original
			if (name(15) == 'S') { cmc = 0; pvc = 1; skip = true; } // svcsplus needs PVC
			break;
		case 0x0271: skip = psize != 9437184; break;   // kof2003 bootlegs vs original
		}
		if (skip) break;
		hw = quirk.hw; cmc = quirk.cmc; sma = quirk.sma; pvc = quirk.pvc; xram = quirk.xram;
		mir = !quirk.mir; rom_wait = quirk.rwait; p_wait = quirk.pwait;
		break;
	}
	const std::uint32_t v1size = Le32(neo, base + kNeoV1Size), v2size = Le32(neo, base + kNeoV2Size);
	*use_pcm = v2size ? 0 : v1size > kVromBytes ? 2 : 1;
	*mirrored = mir != 0;
	std::uint32_t config = (ms5p & 1) << 17 | (xram & 1) << 18 | (hw & 3) << 24 | (cmc & 3) << 26;
	if (pvc) config |= 2u << 20;
	else if (sma) config |= ((2 + sma) & 7) << 20;
	config |= (*use_pcm ? 1u : 0u) << 23 | (*use_pcm == 2 ? 1u : 0u) << 19;
	config |= (rom_wait & 1) << 28 | (p_wait & 3) << 29;
	return config;
}

} // namespace

Error MisterNeoGeoPlan(const std::vector<std::uint8_t>& container, std::uint32_t sdram_bytes,
	MisterNeoGeoLoad* load)
{
	if (container.size() < kMisterNeoGeoHeaderBytes ||
		std::memcmp(container.data(), kMisterNeoGeoMagic, sizeof kMisterNeoGeoMagic) != 0)
		return Refused("not an FESNEO1 container");
	const std::uint32_t flags = Le32(container, 8), system = Le32(container, 12), lo = Le32(container, 16),
		sfix = Le32(container, 20), neo = Le32(container, 24);
	if ((flags & ~kMisterNeoGeoMvs) || Le32(container, 28))
		return Refused("unknown FESNEO1 flags");
	if (system != kMisterNeoGeoSystemBytes || lo != kMisterNeoGeoLoBytes || sfix != kMisterNeoGeoSfixBytes)
		return Refused("the system ROM, LO and SFIX must be 128 KiB, 64 KiB and 128 KiB");
	const std::size_t system_at = kMisterNeoGeoHeaderBytes, lo_at = system_at + system, sfix_at = lo_at + lo,
		neo_at = sfix_at + sfix;
	if (neo < kNeoHeaderBytes || container.size() != neo_at + neo)
		return Refused("the container's sizes do not match its length");
	if (container[neo_at] != 'N' || container[neo_at + 1] != 'E' || container[neo_at + 2] != 'O' ||
		container[neo_at + 3] != 1)
		return Refused("the cartridge is not a version 1 .neo file");
	const std::uint32_t psize = Le32(container, neo_at + kNeoPSize), ssize = Le32(container, neo_at + kNeoSSize),
		msize = Le32(container, neo_at + kNeoMSize), v1size = Le32(container, neo_at + kNeoV1Size),
		v2size = Le32(container, neo_at + kNeoV2Size), csize = Le32(container, neo_at + kNeoCSize);
	// The core's regions: S1 512 KiB, M1 512 KiB, the ADPCM-A ROM 16 MiB (32
	// with no ADPCM-B ROM), the ADPCM-B ROM 16 MiB, and P then the sprites in
	// SDRAM.
	if (!psize || ssize > (512u << 10) || msize > (512u << 10) || v2size > kVromBytes ||
		v1size > (v2size ? kVromBytes : 2 * kVromBytes))
		return Refused("a cartridge section is larger than the core's region for it");
	const std::size_t ppadded = (psize + kMiB - 1) & ~(kMiB - 1);
	const std::size_t crom_start = std::max(kCromStartMin, kPBase + ppadded);
	if (crom_start + csize > sdram_bytes)
		return Refused("the cartridge needs more than the " + std::to_string(sdram_bytes >> 20) +
			" MiB of SDRAM this DE25 shell image drives");
	const std::uint64_t sections = std::uint64_t(psize) + ssize + msize + v1size + v2size + csize;
	if (kNeoHeaderBytes + sections > neo) return Refused("the .neo file is shorter than its header says");

	MisterNeoGeoLoad plan;
	plan.mvs = flags & kMisterNeoGeoMvs;
	bool mirrored = true;
	int use_pcm = 1;
	plan.config = NeoConfig(container, neo_at, &mirrored, &use_pcm);
	const auto add = [&](std::uint8_t index, MisterNeoGeoKind kind, std::size_t at, std::size_t size,
		std::size_t padded, std::uint8_t fill) {
		if (size) plan.sections.push_back({index, kind, at, size, std::max(size, padded), fill});
	};
	// load_neo's order: P, S, M, ADPCM-A, ADPCM-B, C. P is padded to whole MiB, as
	// Main_MiSTer's copy of it is, so the sprites start after it.
	std::size_t at = neo_at + kNeoHeaderBytes;
	add(4, MisterNeoGeoKind::words, at, psize, ppadded, 0);
	at += psize;
	add(8, MisterNeoGeoKind::fix, at, ssize, 0, 0);
	at += ssize;
	add(9, MisterNeoGeoKind::words, at, msize, 0, 0);
	at += msize;
	// Unmirrored V ROMs fill their 16 MiB with 0x08, as load_rom_to_mem does.
	add(16, MisterNeoGeoKind::words, at, v1size, mirrored ? 0 : kVromBytes, 0x08);
	at += v1size;
	add(48, MisterNeoGeoKind::words, at, v2size, mirrored ? 0 : kVromBytes, 0x08);
	at += v2size;
	add(15, MisterNeoGeoKind::sprite, at, csize, 0, 0);
	// Then neogeo_romset_tx's system ROMs: the system ROM, SFIX and LO.
	add(0, MisterNeoGeoKind::words, system_at, system, 0, 0);
	add(2, MisterNeoGeoKind::fix, sfix_at, sfix, 0, 0);
	add(1, MisterNeoGeoKind::bytes, lo_at, lo, 0, 0);
	*load = std::move(plan);
	return {};
}

void MisterNeoGeoWords(const std::vector<std::uint8_t>& container, const MisterNeoGeoSection& section,
	std::size_t at, std::size_t count, std::vector<std::uint16_t>* words)
{
	// The block's bytes as the file has them, padded with the section's fill
	// past its data and to whole 128-byte groups for the reorders.
	const std::size_t groups = (count + 127) & ~std::size_t(127);
	std::vector<std::uint8_t> in(groups, section.fill);
	if (at < section.size) {
		const std::size_t have = std::min(count, section.size - at);
		std::copy_n(container.begin() + std::ptrdiff_t(section.offset + at), have, in.begin());
	}
	std::vector<std::uint8_t> out(groups);
	switch (section.kind) {
	case MisterNeoGeoKind::words:
	case MisterNeoGeoKind::bytes:
		out = in;
		break;
	case MisterNeoGeoKind::fix:
		// fix_convert: a tile line's pixel pairs become one two-word burst.
		for (std::size_t i = 0; i < groups; ++i)
			out[i] = in[(i & ~std::size_t(0x1f)) | ((i >> 2) & 7) | ((i & 1) << 3) | (((i & 2) << 3) ^ 0x10)];
		break;
	case MisterNeoGeoKind::sprite:
		// spr_bswap, then spr_convert_dbl on 16-bit words: a tile line's four
		// bitplanes become one four-word burst.
		for (std::size_t i = 0; i < groups; i += 4) std::swap(in[i + 1], in[i + 2]);
		for (std::size_t i = 0; i < groups / 2; ++i) {
			const std::size_t from =
				(i & ~std::size_t(0x3f)) | ((i ^ 1) & 1) | ((i >> 1) & 0x1e) | (((i & 2) ^ 2) << 4);
			out[2 * i] = in[2 * from];
			out[2 * i + 1] = in[2 * from + 1];
		}
		break;
	}
	words->clear();
	if (section.kind == MisterNeoGeoKind::bytes) {
		for (std::size_t i = 0; i < count; ++i) words->push_back(out[i]);
		return;
	}
	for (std::size_t i = 0; i < count; i += 2)
		words->push_back(std::uint16_t(out[i] | (i + 1 < count ? out[i + 1] << 8 : 0)));
}

std::vector<std::uint16_t> MisterNeoGeoConfigRecord(std::uint32_t config)
{
	// notify_conf: bit 15 of the first word marks a configuration record.
	return {0x8000, std::uint16_t(config), std::uint16_t(config >> 16), 0, 0};
}

Error MisterNeoGeoReadBound(const std::string& path, std::uint32_t size, const std::string& digest,
	Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* container)
{
	if (path.empty() || path[0] != '/' || size < kMisterNeoGeoHeaderBytes || size > kMisterNeoGeoMaximumBytes)
		return Refused("invalid bound container");
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0) return Refused("bound container cannot be opened");
	struct stat file{};
	if (fstat(fd, &file) != 0 || !S_ISREG(file.st_mode) || file.st_size != size) {
		close(fd);
		return Refused("bound container size does not match request");
	}
	container->assign(size, 0);
	Sha256 hash;
	constexpr std::size_t kBlock = 128u << 10;
	for (std::size_t offset = 0; offset < size;) {
		if (clock.NowMs() >= deadline) {
			close(fd);
			return {ErrorCode::io_failed, "Neo Geo launch: bound container read timed out", "request"};
		}
		const auto read_count = pread(fd, container->data() + offset, std::min<std::size_t>(kBlock, size - offset), offset);
		if (read_count < 0 && errno == EINTR) continue;
		if (read_count <= 0) {
			close(fd);
			return Refused("bound container read failed");
		}
		hash.Update(container->data() + offset, read_count);
		offset += read_count;
	}
	close(fd);
	if (Sha256Hex(hash.Final()) != digest)
		return {ErrorCode::invalid_request, "Neo Geo launch: library cartridge digest changed", "media_data"};
	return {};
}

} } // namespace mister::native
