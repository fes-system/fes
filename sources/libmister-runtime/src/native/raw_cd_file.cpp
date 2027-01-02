// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/raw_cd_file.hpp"
#include "native/hardware.hpp"
#include "native/mister_pce_cd.hpp"
#include "native/sha256.hpp"

#include <algorithm>
#include <array>
#include <cerrno>
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

namespace mister {
namespace native {
namespace {
constexpr std::uint32_t kMaxLba = 100 * 60 * 75 - 151;

std::uint32_t Little32(const std::uint8_t* p)
{
	return std::uint32_t(p[0]) | (std::uint32_t(p[1]) << 8) |
		(std::uint32_t(p[2]) << 16) | (std::uint32_t(p[3]) << 24);
}

bool ReadAt(int fd, std::uint8_t* out, std::size_t size, std::uint32_t offset)
{
	while (size) {
		const auto read_count = pread(fd, out, size, offset);
		if (read_count < 0 && errno == EINTR) continue;
		if (read_count <= 0) return false;
		out += read_count;
		offset += read_count;
		size -= read_count;
	}
	return true;
}

// The agent checks a disc while it copies it to the kit's storage, and gives
// only a complete copy its digest as its name. Reading such a copy again takes
// most of a minute with the core already on the screen, so its name is trusted.
bool IsCheckedCopy(const std::string& path, const std::string& digest)
{
	const auto name = "/" + digest + ".img";
	return path.size() > name.size() && path.compare(path.size() - name.size(), name.size(), name) == 0;
}

Error VerifyDisc(int fd, const std::string& path, std::uint32_t base, std::uint32_t size,
	const std::string& digest, Clock& clock, std::uint64_t deadline, const Error& invalid)
{
	if (IsCheckedCopy(path, digest)) return {};
	Sha256 hash;
	std::vector<std::uint8_t> block(128u << 10);
	for (std::uint32_t offset = base; offset < size;) {
		const auto n = std::min<std::size_t>(block.size(), size - offset);
		if (clock.NowMs() >= deadline)
			return {ErrorCode::io_failed, "CD verification timed out", "request"};
		if (!ReadAt(fd, block.data(), n, offset)) return invalid;
		hash.Update(block.data(), n);
		offset += n;
	}
	if (Sha256Hex(hash.Final()) != digest) return invalid;
	return {};
}

constexpr std::uint32_t kPceIsoHeaderBytes = 20;
constexpr std::uint32_t kPceIsoOffset = kPceIsoHeaderBytes + kPceCdBiosBytes;
} // namespace

RawCdFile::~RawCdFile()
{
	if (raw_fd_ >= 0) close(raw_fd_);
}

Error RawCdFile::Open(const char* magic, std::size_t bios_bytes, const std::string& path, std::uint32_t size,
	const std::string& digest, Clock& clock, std::uint64_t deadline,
	std::vector<std::uint8_t>* bios, std::unique_ptr<RawCdFile>* output, const RawCdBoot* boot, bool allow_positions)
{
	const Error invalid{ErrorCode::invalid_request, "invalid raw CD disc", "request"};
	std::unique_ptr<RawCdFile> disc;
	const int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (fd < 0) return invalid;
	struct stat file{};
	std::array<std::uint8_t, 16> header{};
	if (fstat(fd, &file) != 0 || !S_ISREG(file.st_mode) || file.st_size != size ||
		!ReadAt(fd, header.data(), header.size(), 0)) {
		close(fd);
		return invalid;
	}
	std::uint32_t base = 0;
	if (!std::equal(header.begin(), header.begin() + 8, magic)) {
		if (!boot) {
			close(fd);
			return {};
		}
		std::vector<std::uint8_t> prefix(boot->header.size());
		if (prefix.empty() || prefix.size() > size || boot->payload_bytes > size - prefix.size() ||
			!ReadAt(fd, prefix.data(), prefix.size(), 0) || prefix != boot->header ||
			!ReadAt(fd, header.data(), header.size(), prefix.size() + boot->payload_bytes) ||
			!std::equal(header.begin(), header.begin() + 8, magic)) {
			close(fd);
			return invalid;
		}
		base = prefix.size() + boot->payload_bytes;
	}
	// Only the DE25 PCD consumer accepts an extended track table. All
	// other callers continue to require a plain 32-bit count in 1..99.
	const auto table = Little32(header.data() + 8);
	const auto extra = allow_positions ? table >> 8 : 0u;
	const auto count = allow_positions ? table & 255u : table;
	const auto sectors = Little32(header.data() + 12);
	disc.reset(new RawCdFile(sectors));
	disc->raw_fd_ = fd;
	if (extra > 28 || !count || count > 99 || !sectors || sectors > kMaxLba || size > kRawCdMaximumBytes)
		return invalid;
	if (base) {
		disc->boot_.resize(boot->payload_bytes);
		if (!ReadAt(fd, disc->boot_.data(), disc->boot_.size(), boot->header.size())) return invalid;
	}
	const std::uint32_t bios_offset = base + header.size() + count * 12 + extra * 8;
	disc->raw_offset_ = bios_offset + bios_bytes;
	if (size != disc->raw_offset_ + sectors * kRawSectorBytes)
		return invalid;
	for (unsigned i = 0; i < count; ++i) {
		std::array<std::uint8_t, 12> entry{};
		if (!ReadAt(fd, entry.data(), entry.size(), base + header.size() + i * entry.size())) return invalid;
		const auto gap = Little32(entry.data());
		const auto start = Little32(entry.data() + 4);
		const auto mode = Little32(entry.data() + 8);
		if (gap > start || start >= sectors || mode > 1 ||
			(i == 0 ? gap != 0 : gap <= disc->tracks_.back().start)) return invalid;
		disc->tracks_.push_back({gap, start, mode == 1});
	}
	if (extra) {
		// Directory words 100..127 contain the transitions. INDEX 00
		// already has an address in the track table. The other records
		// name an explicit INDEX 01 with PRE or consecutive later indexes.
		unsigned next = 0;
		std::array<std::uint8_t, 8> mark{};
		for (unsigned i = 0; i < count; ++i) {
			const auto& track = disc->tracks_[i];
			const auto end = i + 1 == count ? sectors : disc->tracks_[i + 1].pregap;
			const bool gap = track.pregap < track.start;
			if (gap) disc->positions_.push_back({i + 1, track.pregap, 0, false});
			unsigned previous = 1;
			auto last_lba = track.start;
			bool emphasis = false;
			while (next < extra) {
				if (!ReadAt(fd, mark.data(), mark.size(), bios_offset - (extra - next) * 8))
					return invalid;
				const auto tag = Little32(mark.data());
				const auto number = (tag >> 8) & 255;
				const auto index = tag & 255;
				const auto address = Little32(mark.data() + 4);
				if (number > i + 1) break;
				if (number != i + 1 || (tag >> 17) || index > 99 || address >= end)
					return invalid;
				const bool pre = (tag & 0x10000) != 0;
				if (index == 1) {
					if (!pre || track.data || emphasis || previous != 1 || address != track.start)
						return invalid;
					emphasis = true;
					if (gap) disc->positions_.back().emphasis = true;
				} else if (index != previous + 1 || address <= last_lba || pre != emphasis) {
					return invalid;
				}
				disc->positions_.push_back({number, address, std::uint8_t(index), pre});
				previous = index;
				last_lba = address;
				++next;
			}
			if (disc->positions_.size() > 28) return invalid;
		}
		if (next != extra) return invalid;
	}
	bios->resize(bios_bytes);
	if (!ReadAt(fd, bios->data(), bios_bytes, bios_offset)) return invalid;
	// Bind the entire original CD stream (including the CD BIOS). Optional
	// boot ROMs are not part of the disc's save identity. All reads use
	// the same descriptor, retained after the agent unlinks the staged file.
	const auto error = VerifyDisc(fd, path, base, size, digest, clock, deadline, invalid);
	if (!error.ok()) return error;
	*output = std::move(disc);
	return {};
}

bool RawCdFile::Read(std::uint32_t lba, std::uint8_t* out, std::size_t size, std::size_t offset) const
{
	if (lba >= sectors_ || offset > kRawSectorBytes || size > kRawSectorBytes - offset) return false;
	return ReadAt(raw_fd_, out, size, raw_offset_ + lba * kRawSectorBytes + offset);
}

PceIsoFile::~PceIsoFile()
{
	if (fd_ >= 0) close(fd_);
}

Error PceIsoFile::Open(const std::string& path, std::uint32_t size, const std::string& digest,
	Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* card, std::unique_ptr<PceIsoFile>* output)
{
	const Error invalid{ErrorCode::invalid_request, "PC Engine CD requires a System Card and a bound Mode 1 ISO", "request"};
	if (size <= kPceIsoOffset || size > kPceCdMaximumBytes || (size - kPceIsoOffset) % kPceCdSectorBytes)
		return invalid;
	std::unique_ptr<PceIsoFile> disc(new PceIsoFile(size - kPceIsoOffset));
	disc->fd_ = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
	if (disc->fd_ < 0) return invalid;
	// Exactly one FESBOOT1 ROM for file index zero. The library digest is
	// the ISO's, independent of the user's System Card.
	struct stat file{};
	std::array<std::uint8_t, kPceIsoHeaderBytes> header{};
	if (fstat(disc->fd_, &file) != 0 || !S_ISREG(file.st_mode) || file.st_size != size ||
		!ReadAt(disc->fd_, header.data(), header.size(), 0) ||
		!std::equal(header.begin(), header.begin() + 8, "FESBOOT1") ||
		Little32(header.data() + 8) != 1 || Little32(header.data() + 12) != 0 ||
		Little32(header.data() + 16) != kPceCdBiosBytes)
		return invalid;
	const auto error = VerifyDisc(disc->fd_, path, kPceIsoOffset, size, digest, clock, deadline, invalid);
	if (!error.ok()) return error;
	card->resize(kPceCdBiosBytes);
	if (!ReadAt(disc->fd_, card->data(), card->size(), kPceIsoHeaderBytes)) return invalid;
	*output = std::move(disc);
	return {};
}

Error PceIsoFile::Read(std::uint64_t offset, std::uint8_t* out, std::size_t length) const
{
	if (offset > size_ || length > size_ - offset || !ReadAt(fd_, out, length, kPceIsoOffset + offset))
		return {ErrorCode::io_failed, "PC Engine ISO block unavailable", "transport"};
	return {};
}

} // namespace native
} // namespace mister
