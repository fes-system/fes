// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "native/ata_disk.hpp"
#include "native/sha256.hpp"
#include <array>
#include <cassert>
#include <cstring>
#include <fcntl.h>
#include <fstream>
#include <string>
#include <unistd.h>
#include <vector>

namespace mister_test {

inline std::array<std::uint8_t, 32> HashBytes(const std::vector<unsigned char>& bytes)
{
	mister::native::Sha256 hash;
	hash.Update(bytes.data(), bytes.size());
	return hash.Final();
}

// A chunk list as docs/media-data.md lays it out.
inline std::string ChunkList(const std::string& sha256, std::uint64_t size,
	const std::vector<std::array<std::uint8_t, 32>>& chunks)
{
	std::string bytes = "FESCHNK1";
	for (std::size_t at = 0; at < 64; at += 2)
		bytes.push_back(static_cast<char>(std::stoul(sha256.substr(at, 2), nullptr, 16)));
	const auto put = [&bytes](std::uint64_t value, unsigned count) {
		for (unsigned i = 0; i < count; ++i) bytes.push_back(static_cast<char>(value >> (8 * i)));
	};
	put(size, 8);
	put(65536, 4);
	put(chunks.size(), 4);
	for (const auto& chunk : chunks) bytes.append(chunk.begin(), chunk.end());
	mister::native::Sha256 hash;
	hash.Update(bytes.data(), bytes.size());
	const auto checksum = hash.Final();
	bytes.append(checksum.begin(), checksum.end());
	return bytes;
}

// A sparse image of zeros, with an optional last sector, and its chunk list. No
// test has the time to hash gigabytes, so sha256 is just the name the list
// gives the image.
inline void MakeListedSparseImage(const std::string& path, std::uint64_t size, const std::string& sha256,
	const unsigned char* last_sector = nullptr)
{
	using namespace mister::native;
	const int fd = open(path.c_str(), O_RDWR | O_CREAT | O_TRUNC | O_CLOEXEC, 0600);
	assert(fd >= 0 && ftruncate(fd, static_cast<off_t>(size)) == 0);
	if (last_sector) assert(pwrite(fd, last_sector, 512, static_cast<off_t>(size - 512)) == 512);
	close(fd);
	std::vector<unsigned char> chunk(65536);
	const std::uint32_t count = AtaDiskChunkCount(size);
	std::vector<std::array<std::uint8_t, 32>> chunks(count, HashBytes(chunk));
	chunk.resize(AtaDiskChunkLength(size, count - 1));
	if (last_sector) std::memcpy(chunk.data() + chunk.size() - 512, last_sector, 512);
	chunks.back() = HashBytes(chunk);
	std::ofstream(path + ".chunks", std::ios::binary) << ChunkList(sha256, size, chunks);
}

} // namespace mister_test
