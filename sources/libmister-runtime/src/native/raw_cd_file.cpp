// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/raw_cd_file.hpp"
#include "native/hardware.hpp"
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

} // namespace

RawCdFile::~RawCdFile()
{
	if (raw_fd_ >= 0) close(raw_fd_);
}

Error RawCdFile::Open(const char* magic, std::size_t bios_bytes, const std::string& path, std::uint32_t size,
	const std::string& digest, Clock& clock, std::uint64_t deadline,
	std::vector<std::uint8_t>* bios, std::unique_ptr<RawCdFile>* output, const RawCdBoot* boot)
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
	const auto count = Little32(header.data() + 8);
	const auto sectors = Little32(header.data() + 12);
	disc.reset(new RawCdFile(sectors));
	disc->raw_fd_ = fd;
	if (!count || count > 99 || !sectors || sectors > kMaxLba || size > kRawCdMaximumBytes)
		return invalid;
	if (base) {
		disc->boot_.resize(boot->payload_bytes);
		if (!ReadAt(fd, disc->boot_.data(), disc->boot_.size(), boot->header.size())) return invalid;
	}
	const std::uint32_t bios_offset = base + header.size() + count * 12;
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
	bios->resize(bios_bytes);
	if (!ReadAt(fd, bios->data(), bios_bytes, bios_offset)) return invalid;
	// Bind the entire original CD stream (including the CD BIOS). Optional
	// boot ROMs are not part of the disc's save identity. All reads use
	// the same descriptor, retained after the agent unlinks the staged file.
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
	*output = std::move(disc);
	return {};
}

bool RawCdFile::Read(std::uint32_t lba, std::uint8_t* out, std::size_t size, std::size_t offset) const
{
	if (lba >= sectors_ || offset > kRawSectorBytes || size > kRawSectorBytes - offset) return false;
	return ReadAt(raw_fd_, out, size, raw_offset_ + lba * kRawSectorBytes + offset);
}

} // namespace native
} // namespace mister
