// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_n64.hpp"
#include "native/hardware.hpp"

#include <algorithm>
#include <cctype>
#include <cerrno>
#include <cmath>
#include <cstring>
#include <fcntl.h>
#include <string>
#include <sys/stat.h>
#include <unistd.h>

namespace mister { namespace native {
namespace {

// The database's settings: save type in bits 0-2, CIC + 1 in bits 4-7, region
// + 1 in bits 8-9 (0 is not stated), then one bit for each of the rest.
constexpr unsigned kSmallRam = 1u << 10, kControllerPak = 1u << 11, kRumblePak = 1u << 12,
	kTransferPak = 1u << 13, kClock = 1u << 14;
struct Md5Entry {
	char digest[33];
	std::uint16_t settings;
};
struct IdEntry {
	// A cartridge ID and revision ("NSME00"); '_' matches anything.
	char id[7];
	std::uint16_t settings;
};
struct Patch {
	std::uint16_t entry;
	std::uint32_t word, bits;
};
#include "native/mister_n64_database.inc"

constexpr std::size_t kHeaderBytes = 4096;
constexpr std::size_t kMaximumBytes = 64u << 20;

std::string Md5(const std::uint8_t* data, std::size_t size)
{
	static constexpr unsigned kShift[4][4] = {{7, 12, 17, 22}, {5, 9, 14, 20}, {4, 11, 16, 23}, {6, 10, 15, 21}};
	static constexpr std::uint32_t kSine[64] = {
		0xd76aa478, 0xe8c7b756, 0x242070db, 0xc1bdceee, 0xf57c0faf, 0x4787c62a, 0xa8304613, 0xfd469501,
		0x698098d8, 0x8b44f7af, 0xffff5bb1, 0x895cd7be, 0x6b901122, 0xfd987193, 0xa679438e, 0x49b40821,
		0xf61e2562, 0xc040b340, 0x265e5a51, 0xe9b6c7aa, 0xd62f105d, 0x02441453, 0xd8a1e681, 0xe7d3fbc8,
		0x21e1cde6, 0xc33707d6, 0xf4d50d87, 0x455a14ed, 0xa9e3e905, 0xfcefa3f8, 0x676f02d9, 0x8d2a4c8a,
		0xfffa3942, 0x8771f681, 0x6d9d6122, 0xfde5380c, 0xa4beea44, 0x4bdecfa9, 0xf6bb4b60, 0xbebfbc70,
		0x289b7ec6, 0xeaa127fa, 0xd4ef3085, 0x04881d05, 0xd9d4d039, 0xe6db99e5, 0x1fa27cf8, 0xc4ac5665,
		0xf4292244, 0x432aff97, 0xab9423a7, 0xfc93a039, 0x655b59c3, 0x8f0ccc92, 0xffeff47d, 0x85845dd1,
		0x6fa87e4f, 0xfe2ce6e0, 0xa3014314, 0x4e0811a1, 0xf7537e82, 0xbd3af235, 0x2ad7d2bb, 0xeb86d391};
	std::uint32_t state[4] = {0x67452301, 0xefcdab89, 0x98badcfe, 0x10325476};
	const auto block = [&](const std::uint8_t* bytes) {
		std::uint32_t words[16];
		for (unsigned i = 0; i < 16; ++i)
			words[i] = std::uint32_t(bytes[4 * i]) | std::uint32_t(bytes[4 * i + 1]) << 8 |
				std::uint32_t(bytes[4 * i + 2]) << 16 | std::uint32_t(bytes[4 * i + 3]) << 24;
		std::uint32_t a = state[0], b = state[1], c = state[2], d = state[3];
		for (unsigned i = 0; i < 64; ++i) {
			std::uint32_t mix;
			unsigned word;
			switch (i / 16) {
			case 0: mix = (b & c) | (~b & d); word = i; break;
			case 1: mix = (d & b) | (~d & c); word = (5 * i + 1) % 16; break;
			case 2: mix = b ^ c ^ d; word = (3 * i + 5) % 16; break;
			default: mix = c ^ (b | ~d); word = 7 * i % 16; break;
			}
			mix += a + kSine[i] + words[word];
			const unsigned shift = kShift[i / 16][i % 4];
			a = d;
			d = c;
			c = b;
			b += mix << shift | mix >> (32 - shift);
		}
		state[0] += a;
		state[1] += b;
		state[2] += c;
		state[3] += d;
	};
	std::size_t at = 0;
	for (; size - at >= 64; at += 64) block(data + at);
	std::uint8_t tail[128] = {};
	const std::size_t left = size - at, padded = left < 56 ? 64 : 128;
	if (left) std::memcpy(tail, data + at, left);
	tail[left] = 0x80;
	for (unsigned i = 0; i < 8; ++i) tail[padded - 8 + i] = std::uint8_t((std::uint64_t(size) * 8) >> (8 * i));
	for (at = 0; at < padded; at += 64) block(tail + at);
	std::string text;
	for (unsigned i = 0; i < 16; ++i) {
		const unsigned byte = state[i / 4] >> (8 * (i % 4)) & 0xff;
		text += "0123456789abcdef"[byte >> 4];
		text += "0123456789abcdef"[byte & 15];
	}
	return text;
}

std::uint32_t Crc32(std::uint32_t crc, const std::uint8_t* data, std::size_t size)
{
	crc = ~crc;
	for (std::size_t i = 0; i < size; ++i) {
		crc ^= data[i];
		for (unsigned bit = 0; bit < 8; ++bit) crc = crc >> 1 ^ (crc & 1 ? 0xedb88320u : 0);
	}
	return ~crc;
}

const Md5Entry* FindMd5(const std::string& digest)
{
	for (const Md5Entry& entry : kMd5Entries)
		if (digest == entry.digest) return &entry;
	return nullptr;
}

const IdEntry* FindId(const std::string& id)
{
	for (const IdEntry& entry : kIdEntries) {
		std::size_t at = 0;
		while (at < id.size() && entry.id[at] && (entry.id[at] == '_' || entry.id[at] == id[at])) ++at;
		if (at == id.size() || !entry.id[at]) return &entry;
	}
	return nullptr;
}

bool PalCountry(char country)
{
	return country && std::strchr("DFHILPSUWXYZ", country);
}

// The boot chip a ROM's own boot code (0x40-0xfff) was signed for. Aleck 64
// games have shorter boot code, so theirs is a CRC-32 of its first part.
// False leaves the 6102 most games use.
bool BootChip(const std::vector<std::uint8_t>& rom, MisterN64Game* game)
{
	const std::uint32_t part = Crc32(0, rom.data() + 0x40, 0xbc0);
	const std::uint32_t whole = Crc32(part, rom.data() + 0xc00, 0x400);
	const bool pal = game->pal;
	for (const std::uint32_t crc : {whole, part}) {
		switch (crc) {
		case 0x90bb6cb5: case 0x51b6203c: case 0xb98ced9a: case 0xcd19fef1: case 0x65f63844: case 0xd47bcc94:
		case 0x2e264bdf: case 0x607478f4: case 0x8cc97201: case 0x1bf5705a: case 0xb364bc58: case 0x9a5bb9aa:
		case 0x02cdea0e: case 0xf332e111: case 0xc36199c4: case 0xb531bde6: case 0xaabeb54e: case 0x345e1229:
		case 0x9dda2d36: case 0xef76c372: case 0x498b2f65: case 0x86472013: case 0x971e77d3: case 0xe2d9b974:
		case 0x6d089c64: case 0xb3b8ab39: case 0xb814477b: case 0xcfb39b3c: case 0xc59d2f67:
			game->cic = pal ? 2 : 1;
			return true;
		case 0x009e9ea3: case 0x3c283826:
			game->pal = true;
			game->cic = 3;
			return true;
		case 0x6170a4a1: case 0x67ee130d:
			game->pal = false;
			game->cic = 0;
			return true;
		case 0x0b050ee0: case 0x9ce7c6e5: case 0xe71c2766:
			game->cic = pal ? 5 : 4;
			return true;
		case 0x98bc2c86: case 0x5f8df1aa:
			game->cic = pal ? 7 : 6;
			return true;
		case 0xacc8580a:
			game->cic = pal ? 9 : 8;
			return true;
		case 0x0c965795: case 0xbc605d0a: case 0x502c4466: game->cic = 10; return true;
		case 0x10c68b18: game->cic = 11; return true;
		case 0x0e018159: game->cic = 12; return true;
		case 0x8feba21e: game->cic = 13; return true;
		case 0x587bd543: case 0xe351f733: case 0x3b46348c: game->cic = 14; return true;
		}
	}
	game->cic = pal ? 2 : 1;
	return false;
}

} // namespace

Error MisterN64Prepare(std::vector<std::uint8_t>* rom, MisterN64Game* game)
{
	*game = {};
	std::vector<std::uint8_t>& bytes = *rom;
	if (bytes.size() < kHeaderBytes || bytes.size() > kMaximumBytes)
		return {ErrorCode::invalid_request, "an N64 ROM is 4 KiB to 64 MiB", "request"};
	// The first byte of a cartridge is 0x80. Copiers wrote the 16-bit words
	// (.v64) or the 32-bit ones (.n64) the other way round.
	const std::uint8_t first = bytes[0];
	if (first == 0x37 || first == 0x27)
		for (std::size_t at = 0; at + 1 < bytes.size(); at += 2) std::swap(bytes[at], bytes[at + 1]);
	else if (first == 0x40 || first == 0x41)
		for (std::size_t at = 0; at + 3 < bytes.size(); at += 4) std::reverse(&bytes[at], &bytes[at] + 4);
	else if (first != 0x80)
		return {ErrorCode::invalid_request, "not an N64 ROM", "request"};

	std::string id;
	for (std::size_t at = 0x3b; at < 0x3f; ++at) id += std::isalnum(bytes[at]) ? char(bytes[at]) : '?';
	const char country = id[3];
	id += "0123456789ABCDEF"[bytes[0x3f] >> 4];
	id += "0123456789ABCDEF"[bytes[0x3f] & 15];

	// Main's order: the first 4 KiB, the whole file, then the cartridge's ID.
	const Md5Entry* exact = FindMd5(Md5(bytes.data(), kHeaderBytes));
	if (!exact) exact = FindMd5(Md5(bytes.data(), bytes.size()));
	unsigned settings = 0;
	if (exact) {
		settings = exact->settings;
	} else if (id.find('?') == std::string::npos) {
		if (const IdEntry* entry = FindId(id)) settings = entry->settings;
	}
	const std::uint8_t* pads = &bytes[0x34];
	if (settings || exact) {
		game->known = true;
	} else {
		// Homebrew names its controllers' paks in the header, and with the
		// game code "ED" its save type and clock in the revision byte
		// (https://n64brew.dev/wiki/ROM_Header).
		for (unsigned pad = 0; pad < 4; ++pad) {
			if (pads[pad] == 1) settings |= kRumblePak;
			if (pads[pad] == 2) settings |= kControllerPak;
		}
		if (pads[0] == 3) settings |= kTransferPak;
		if (id[1] == 'E' && id[2] == 'D') {
			const unsigned save = bytes[0x3f] >> 4;
			if (save <= 5) settings |= save;
			if (bytes[0x3f] & 1) settings |= kClock;
		}
	}
	game->save = settings & 7;
	game->small_ram = settings & kSmallRam;
	game->controller_pak = settings & kControllerPak;
	game->rumble_pak = settings & kRumblePak;
	game->transfer_pak = settings & kTransferPak;
	game->clock = settings & kClock;
	const unsigned cic = settings >> 4 & 15, region = settings >> 8 & 3;
	if (cic && region) {
		game->cic = cic - 1;
		game->pal = region == 2;
	} else {
		game->pal = PalCountry(country);
		BootChip(bytes, game);
	}

	if (exact) {
		const std::size_t index = std::size_t(exact - kMd5Entries);
		for (const Patch& patch : kPatches) {
			const std::size_t at = std::size_t(patch.word) * 4;
			if (patch.entry != index || at + 4 > bytes.size()) continue;
			for (unsigned byte = 0; byte < 4; ++byte) bytes[at + byte] ^= std::uint8_t(patch.bits >> (8 * byte));
		}
	}
	return {};
}

void MisterN64Stick(std::int16_t x, std::int16_t y, std::int8_t* out_x, std::int8_t* out_y)
{
	constexpr double along = 85, diagonal = 69, full = 32767;
	*out_x = *out_y = 0;
	const double across = std::abs(double(x)), down = std::abs(double(y)), length = std::hypot(across, down);
	if (length == 0) return;
	// The octagon's edge in this direction: the line from (85, 0) to (69, 69),
	// mirrored into every octant.
	const double major = std::max(across, down) / length, minor = std::min(across, down) / length;
	const double edge = along / (major + (along - diagonal) / diagonal * minor);
	const double scale = std::min(length / full, 1.0) * edge / length;
	*out_x = std::int8_t(std::lround(x * scale));
	*out_y = std::int8_t(std::lround(y * scale));
}

std::size_t MisterN64SaveBytes(const MisterN64Game& game)
{
	static constexpr std::size_t kBytes[] = {0, 512, 2u << 10, 32u << 10, 96u << 10, 128u << 10};
	return (game.save < 6 ? kBytes[game.save] : 0) + (game.controller_pak || game.transfer_pak ? kMisterN64PaksBytes : 0);
}

std::vector<std::uint8_t> MisterN64BlankSave(const MisterN64Game& game)
{
	constexpr std::size_t kPak = 32u << 10, kPage = 256;
	std::vector<std::uint8_t> image(MisterN64SaveBytes(game), 0xff);
	if (!game.controller_pak && !game.transfer_pak) return image;
	const std::size_t paks = image.size() - kMisterN64PaksBytes;
	std::fill(image.begin() + std::ptrdiff_t(paks), image.end(), 0);
	for (unsigned pak = 0; pak < 4; ++pak) {
		// The pak's file system, as Main_MiSTer formats one. Page 0 holds four
		// copies of an ID block: a serial number, the device type, the bank
		// count, then a checksum and its complement to 0xfff2.
		std::uint8_t* const data = &image[paks + pak * kPak];
		std::uint8_t serial[32] = {'F', 'E', 'S', ' ', 'P', 'A', 'K', ' ', std::uint8_t('1' + pak)};
		serial[0x19] = 0x81;
		serial[0x1a] = 0x01;
		std::uint16_t sum = 0;
		for (unsigned at = 0; at < 0x1c; at += 2) sum = std::uint16_t(sum + (serial[at] << 8 | serial[at + 1]));
		const std::uint16_t inverse = std::uint16_t(0xfff2 - sum);
		serial[0x1c] = std::uint8_t(sum >> 8);
		serial[0x1d] = std::uint8_t(sum);
		serial[0x1e] = std::uint8_t(inverse >> 8);
		serial[0x1f] = std::uint8_t(inverse);
		for (const unsigned block : {1u, 3u, 4u, 6u}) std::memcpy(data + block * 32, serial, sizeof serial);
		// Pages 1 and 2 are the page table and its copy: 123 free pages.
		std::uint8_t table[kPage] = {};
		for (std::size_t entry = 5; entry < kPage / 2; ++entry) table[2 * entry + 1] = 3;
		std::uint8_t check = 0;
		for (std::size_t at = 2; at < kPage; ++at) check = std::uint8_t(check + table[at]);
		table[1] = check;
		std::memcpy(data + kPage, table, kPage);
		std::memcpy(data + 2 * kPage, table, kPage);
		// The core moves paks as 32-bit words, their last byte first.
		for (std::size_t at = 0; at < 3 * kPage; at += 4) std::reverse(data + at, data + at + 4);
	}
	return image;
}

Error MisterN64ReadBound(const std::string& path, std::uint32_t size, Clock& clock, std::uint64_t deadline,
	std::vector<std::uint8_t>* stream)
{
	auto refused = [](const char* message) {
		return Error{ErrorCode::invalid_request, std::string("N64 launch: ") + message, "request"};
	};
	if (path.empty() || path[0] != '/' || size == 0 || size > kMisterN64MaximumBytes)
		return refused("invalid bound cartridge stream");
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0) return refused("bound cartridge stream cannot be opened");
	struct stat file{};
	if (fstat(fd, &file) != 0 || !S_ISREG(file.st_mode) || file.st_size != size) {
		close(fd);
		return refused("bound cartridge stream size does not match request");
	}
	stream->assign(size, 0);
	constexpr std::size_t kBlock = 128u << 10;
	for (std::size_t offset = 0; offset < size;) {
		if (clock.NowMs() >= deadline) {
			close(fd);
			return {ErrorCode::io_failed, "N64 launch: bound cartridge stream read timed out", "request"};
		}
		const auto read_count = pread(fd, stream->data() + offset, std::min<std::size_t>(kBlock, size - offset), offset);
		if (read_count < 0 && errno == EINTR) continue;
		if (read_count <= 0) {
			close(fd);
			return refused("bound cartridge stream read failed");
		}
		offset += read_count;
	}
	close(fd);
	return {};
}

} } // namespace mister::native
