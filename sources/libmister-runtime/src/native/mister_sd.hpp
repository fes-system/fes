// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "native/linux/spi.hpp"

#include <cstddef>
#include <cstdint>
#include <vector>

namespace mister { namespace native {

// hps_io's SD slots over user I/O, as Main_MiSTer's user_io_poll serves them.

// What the host keeps behind a core's SD slots.
class MisterSdBackend {
public:
	virtual ~MisterSdBackend() {}
	// The bytes of one block on this slot; core_block is what hps_io reports.
	virtual std::size_t BlockBytes(unsigned slot, std::size_t core_block) const { (void)slot; return core_block; }
	// Whether the core stores this slot's words as fast as they are strobed.
	// The NES writes a save to SDRAM as it arrives, and would lose words.
	virtual bool TakesBurst(unsigned slot) const { (void)slot; return false; }
	// Fills data, which arrives zeroed. A slot with nothing mounted leaves it
	// so: the core still gets its block, or it waits forever.
	virtual Error ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data) = 0;
	virtual Error WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data) = 0;
};

// Announces an image on a slot: its size, then the mount itself.
Error MisterSdMount(Spi&, unsigned slot, std::uint64_t size, bool read_only, std::uint64_t deadline);
// A fixed-size cartridge backup uses slot zero, in ascending 512-byte sectors.
// Reject wrong directions, skipped sectors and incomplete replies.
Error MisterFixedBackup(Spi&, bool wide, bool load, std::vector<std::uint8_t>& image, std::uint64_t deadline);
// Serves the request the core has pending, if any. A WIDE core's words carry
// two bytes, low byte first.
Error MisterSdServe(Spi&, bool wide, MisterSdBackend&, bool* served, std::uint64_t deadline);
// The words of a byte run as hps_io takes them.
std::vector<std::uint16_t> MisterIoWords(const std::uint8_t*, std::size_t, bool wide);

// A cartridge's battery RAM: the image Main_MiSTer keeps as the game's .sav
// on slot 0. A new game starts with an empty image, which the core's first
// save makes as long as the cartridge needs.
constexpr std::size_t kMisterSaveMaximumBytes = 1u << 20;
class MisterSaveImage final : public MisterSdBackend {
public:
	explicit MisterSaveImage(std::vector<std::uint8_t> image) : image_(std::move(image)) {}
	Error ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data) override;
	Error WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data) override;
	const std::vector<std::uint8_t>& image() const { return image_; }
	// The writes the core has made to the image.
	std::size_t writes() const { return writes_; }
	// The bytes it has read, any of them more than once and past the end too.
	std::uint64_t read_bytes() const { return read_bytes_; }
private:
	std::vector<std::uint8_t> image_;
	std::size_t writes_ = 0;
	std::uint64_t read_bytes_ = 0;
};

// A disk the user launched, on the slot the core's configuration string gives
// its type. A write stays in the image, never in the user's file, and one past
// the image's end or to a read-only disk is dropped, as Main_MiSTer drops it.
class MisterDiskImage final : public MisterSdBackend {
public:
	MisterDiskImage(unsigned slot, std::vector<std::uint8_t> image, bool read_only)
		: slot_(slot), image_(std::move(image)), read_only_(read_only) {}
	Error ReadSd(unsigned slot, std::uint32_t lba, std::size_t block, std::vector<std::uint8_t>* data) override;
	Error WriteSd(unsigned slot, std::uint32_t lba, std::size_t block, const std::vector<std::uint8_t>& data) override;
	unsigned slot() const { return slot_; }
	bool read_only() const { return read_only_; }
	const std::vector<std::uint8_t>& image() const { return image_; }
	std::size_t writes() const { return writes_; }
private:
	unsigned slot_;
	std::vector<std::uint8_t> image_;
	bool read_only_;
	std::size_t writes_ = 0;
};

} } // namespace mister::native
