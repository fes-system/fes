// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/mister_sd.hpp"

#include <algorithm>

namespace mister { namespace native {
namespace {
constexpr std::uint16_t kSdStatus = 0x16;      // UIO_GET_SDSTAT
constexpr std::uint16_t kSectorRead = 0x17;    // UIO_SECTOR_RD: data to the core
constexpr std::uint16_t kSectorWrite = 0x18;   // UIO_SECTOR_WR: data from the core
constexpr std::uint16_t kSdMounted = 0x1c;     // UIO_SET_SDSTAT
constexpr std::uint16_t kSdInfo = 0x1d;        // UIO_SET_SDINFO
// Main serves a request from one 16 KiB buffer.
constexpr std::size_t kSdBufferBytes = 16384;
} // namespace

std::vector<std::uint16_t> MisterIoWords(const std::uint8_t* data, std::size_t size, bool wide)
{
	std::vector<std::uint16_t> words;
	words.reserve(wide ? (size + 1) / 2 : size);
	for (std::size_t offset = 0; offset < size;) {
		std::uint16_t word = data[offset++];
		if (wide && offset < size) word |= std::uint16_t(data[offset++]) << 8;
		words.push_back(word);
	}
	return words;
}

Error MisterSdMount(Spi& spi, unsigned slot, std::uint64_t size, bool read_only, std::uint64_t deadline)
{
	Error error = spi.Exchange(kUserIoTarget, {kSdInfo, std::uint16_t(size), std::uint16_t(size >> 16),
		std::uint16_t(size >> 32), std::uint16_t(size >> 48)}, nullptr, deadline);
	if (error.ok()) error = spi.Exchange(kUserIoTarget,
		{kSdMounted, std::uint16_t((1u << slot) | (read_only ? 0x80 : 0))}, nullptr, deadline);
	return error;
}

Error MisterFixedBackup(Spi& spi, bool wide, bool load, std::vector<std::uint8_t>& image, std::uint64_t deadline)
{
	if (image.empty() || image.size() % 512)
		return {ErrorCode::invalid_request, "cartridge backup needs complete sectors"};
	const unsigned words_per_sector = wide ? 256 : 512;
	for (unsigned sector = 0; sector < image.size() / 512; ++sector) {
		std::vector<std::uint16_t> status;
		Error error;
		do {
			error = spi.Exchange(kUserIoTarget, {kSdStatus, 0, 0, 0}, &status, deadline);
			if (!error.ok()) return error;
			if (status.size() != 4 || !(status[0] & 0x8000))
				return {ErrorCode::io_failed, "invalid cartridge backup status"};
		} while (!(status[0] & 3));
		if ((status[0] & 0x3f) != (load ? 1 : 2) || status[2] != sector || status[3] != 0)
			return {ErrorCode::io_failed, "unexpected cartridge backup sector"};

		std::vector<std::uint16_t> words(1 + words_per_sector), reply;
		words[0] = load ? kSectorRead : kSectorWrite;
		const unsigned base = sector * 512;
		if (load) {
			for (unsigned w = 0; w < words_per_sector; ++w) {
				const auto offset = base + (wide ? 2 * w : w);
				words[w + 1] = image[offset];
				if (wide) words[w + 1] |= std::uint16_t(image[offset + 1]) << 8;
			}
		}
		error = spi.Exchange(kUserIoTarget, words, load ? nullptr : &reply, deadline);
		if (!error.ok()) return error;
		if (!load) {
			if (reply.size() != words.size())
				return {ErrorCode::io_failed, "incomplete cartridge backup sector"};
			for (unsigned w = 0; w < words_per_sector; ++w) {
				const auto offset = base + (wide ? 2 * w : w);
				image[offset] = reply[w + 1];
				if (wide) image[offset + 1] = reply[w + 1] >> 8;
			}
		}
	}
	return {};
}

Error MisterSdServe(Spi& spi, bool wide, MisterSdBackend& backend, bool* served, std::uint64_t deadline)
{
	*served = false;
	std::vector<std::uint16_t> status;
	Error error = spi.Exchange(kUserIoTarget, {kSdStatus, 0, 0, 0}, &status, deadline);
	if (!error.ok()) return error;
	if (status.size() != 4) return {ErrorCode::io_failed, "short SD status reply", "transport"};
	const std::uint16_t c = status[0];
	const unsigned op = c & 3;
	if (!(c & 0x8000) || !op) return {};
	const unsigned slot = (c >> 2) & 0xf;
	const std::uint32_t lba = status[2] | (std::uint32_t(status[3]) << 16);
	const std::size_t block = backend.BlockBytes(slot, 128u << ((c >> 6) & 7));
	const std::size_t blocks = std::min<std::size_t>(((c >> 9) & 0x3f) + 1, kSdBufferBytes / block);
	const std::uint16_t ack = std::uint16_t(slot << 8);
	std::vector<std::uint8_t> data(block * blocks, 0);
	*served = true;
	if (op == 2) {
		std::vector<std::uint16_t> request(1 + (wide ? (data.size() + 1) / 2 : data.size()), 0), received;
		request[0] = kSectorWrite | ack;
		error = spi.Exchange(kUserIoTarget, request, &received, deadline);
		if (!error.ok()) return error;
		if (received.size() != request.size()) return {ErrorCode::io_failed, "short SD write data", "transport"};
		for (std::size_t i = 0, word = 1; i < data.size(); ++word) {
			data[i++] = std::uint8_t(received[word]);
			if (wide && i < data.size()) data[i++] = std::uint8_t(received[word] >> 8);
		}
		return backend.WriteSd(slot, lba, block, data);
	}
	error = backend.ReadSd(slot, lba, block, &data);
	if (!error.ok()) return error;
	std::vector<std::uint16_t> words{std::uint16_t(kSectorRead | ack)};
	const auto payload = MisterIoWords(data.data(), data.size(), wide);
	words.insert(words.end(), payload.begin(), payload.end());
	return backend.TakesBurst(slot) ? spi.WriteSectorBurst(words, deadline) :
		spi.Exchange(kUserIoTarget, words, nullptr, deadline);
}

Error MisterSaveImage::ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data)
{
	if (slot != 0) return {};
	read_bytes_ += data->size();
	// Past the image is erased battery RAM.
	std::fill(data->begin(), data->end(), 0xff);
	const std::uint64_t offset = std::uint64_t(lba) * block;
	if (offset < image_.size())
		std::copy_n(image_.begin() + std::ptrdiff_t(offset),
			std::min<std::uint64_t>(data->size(), image_.size() - offset), data->begin());
	return {};
}

Error MisterSaveImage::WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data)
{
	if (slot != 0) return {};
	const std::uint64_t offset = std::uint64_t(lba) * block;
	if (offset + data.size() > kMisterSaveMaximumBytes)
		return {ErrorCode::save_failed, "MiSTer core saves past the largest battery image", "media_data"};
	if (image_.size() < offset + data.size()) image_.resize(std::size_t(offset) + data.size(), 0xff);
	std::copy(data.begin(), data.end(), image_.begin() + std::ptrdiff_t(offset));
	++writes_;
	return {};
}

Error MisterDiskImage::ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data)
{
	const std::uint64_t offset = std::uint64_t(lba) * block;
	if (slot == slot_ && offset < image_.size())
		std::copy_n(image_.begin() + std::ptrdiff_t(offset),
			std::min<std::uint64_t>(data->size(), image_.size() - offset), data->begin());
	return {};
}

Error MisterDiskImage::WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data)
{
	const std::uint64_t offset = std::uint64_t(lba) * block;
	if (slot != slot_ || read_only_ || offset >= image_.size()) return {};
	std::copy_n(data.begin(), std::min<std::uint64_t>(data.size(), image_.size() - offset),
		image_.begin() + std::ptrdiff_t(offset));
	++writes_;
	return {};
}

} } // namespace mister::native
