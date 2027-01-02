// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <memory>

namespace mister {
namespace native {

class Clock;

constexpr std::uint32_t kRawSectorBytes = 2352;
constexpr std::uint32_t kRawCdMaximumBytes = 900u << 20;

struct CdPosition {
	std::uint32_t track; // one based
	std::uint32_t sector;
	std::uint8_t index;
	bool emphasis;
};

struct CdTrack {
	std::uint32_t pregap;
	std::uint32_t start;
	bool data;
};

// An optional, fixed firmware envelope in front of the bound CD stream.
// Only a matching core may opt in. The header must match byte for byte.
struct RawCdBoot {
	std::vector<std::uint8_t> header;
	std::uint32_t payload_bytes;
};

// Holds the staged file after the target agent unlinks its path. Open checks an
// upload against its digest, but not the agent's kept copy, <digest>.img.
class RawCdFile {
public:
	~RawCdFile();
	static Error Open(const char* magic, std::size_t bios_bytes, const std::string& path,
		std::uint32_t size, const std::string& digest, Clock&, std::uint64_t deadline,
		std::vector<std::uint8_t>* bios, std::unique_ptr<RawCdFile>*, const RawCdBoot* = nullptr,
		bool allow_positions = false);
	bool Read(std::uint32_t lba, std::uint8_t* out, std::size_t size, std::size_t offset = 0) const;
	const std::vector<std::uint8_t>& boot() const { return boot_; }
	// DE25 bridge: Q changes grouped by one-based track, in stream order.
	const std::vector<CdPosition>& positions() const { return positions_; }
	const std::vector<CdTrack>& tracks() const { return tracks_; }
	std::uint32_t sectors() const { return sectors_; }

private:
	explicit RawCdFile(std::uint32_t sectors) : sectors_(sectors) {}
	const std::uint32_t sectors_;
	std::vector<CdTrack> tracks_;
	std::vector<CdPosition> positions_;
	std::vector<std::uint8_t> boot_;
	int raw_fd_ = -1;
	std::uint32_t raw_offset_ = 0;
};

// The DE25 PC Engine uses a cooked data track. Keep the same descriptor
// through validation, the System Card download and all later sector reads.
class PceIsoFile {
public:
	~PceIsoFile();
	PceIsoFile(const PceIsoFile&) = delete;
	PceIsoFile& operator=(const PceIsoFile&) = delete;
	static Error Open(const std::string& path, std::uint32_t size, const std::string& digest,
		Clock&, std::uint64_t deadline, std::vector<std::uint8_t>* card, std::unique_ptr<PceIsoFile>*);
	std::uint32_t size() const { return size_; }
	Error Read(std::uint64_t offset, std::uint8_t* out, std::size_t length) const;

private:
	explicit PceIsoFile(std::uint32_t size) : size_(size) {}
	const std::uint32_t size_;
	int fd_ = -1;
};

} // namespace native
} // namespace mister
