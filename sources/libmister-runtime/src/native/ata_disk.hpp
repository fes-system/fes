// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/media_data.hpp"
#include <array>
#include <map>
#include <memory>
#include <string>
#include <vector>
namespace mister { namespace native {
// fes.ata-disk.delta 1.0 (mister-packages docs/media-data.md, "ATA disk
// delta"): the 64 KiB chunks a guest changed over an immutable base image.
struct AtaDeltaChunk {
    std::uint32_t index = 0;
    std::string sha256;
};
struct AtaDiskDelta {
    MediaDataIdentity identity;
    std::uint64_t base_size = 0;
    std::vector<AtaDeltaChunk> chunks;  // strictly ascending index
    std::string revision = "absent";
};
// The largest image of a core that declares fes.fabric.de25-ata-paged-large.
constexpr std::uint64_t kAtaDiskLargeMaxBytes =
    std::uint64_t(generated::FesDe25AtaPagedLargeMaxSectors) * generated::FesDe25AtaPagedSectorBytes;
// 1 MiB to max_bytes (128 MiB in the DE10 DDR window, 2 GiB on DE25 paged ATA,
// kAtaDiskLargeMaxBytes with the large interface) in whole 512-byte sectors.
inline bool ValidAtaDiskSize(std::uint64_t bytes,
    std::uint64_t max_bytes = generated::FesComputerAtaDiskMaxBytes)
{
    return max_bytes >= generated::FesComputerAtaDiskMinBytes &&
        max_bytes <= kAtaDiskLargeMaxBytes &&
        bytes % generated::FesComputerAtaDiskSectorBytes == 0 &&
        bytes >= generated::FesComputerAtaDiskMinBytes && bytes <= max_bytes;
}
inline bool ValidAtaDiskTranslation(std::uint8_t translation)
{
    return translation <= generated::FesDe25AtaPagedTranslationRechs;
}
inline std::uint32_t AtaDiskChunkCount(std::uint64_t base_size)
{
    return static_cast<std::uint32_t>((base_size + generated::FesComputerAtaDiskChunkBytes - 1) /
        generated::FesComputerAtaDiskChunkBytes);
}
// The last chunk of an image that is not a whole number of chunks is short.
inline std::uint32_t AtaDiskChunkLength(std::uint64_t base_size, std::uint32_t index)
{
    const std::uint64_t start = std::uint64_t(index) * generated::FesComputerAtaDiskChunkBytes;
    if (start >= base_size) return 0;
    const std::uint64_t left = base_size - start;
    return static_cast<std::uint32_t>(left < generated::FesComputerAtaDiskChunkBytes ? left :
        generated::FesComputerAtaDiskChunkBytes);
}
// A geometry DiskCommit accepts for an image of size bytes.
inline bool ValidAtaDiskGeometry(std::uint64_t size, std::uint32_t cylinders, std::uint32_t heads,
    std::uint32_t sectors, std::uint64_t max_bytes = generated::FesComputerAtaDiskMaxBytes,
    std::uint8_t translation = 0)
{
    const bool translation_ok = max_bytes > generated::FesComputerAtaDiskMaxBytes ?
        ValidAtaDiskTranslation(translation) : translation == generated::FesDe25AtaPagedTranslationNone;
    const std::uint32_t max_cylinders = max_bytes > generated::FesDe25AtaPagedMaxBytes ?
        generated::FesDe25AtaPagedLargeMaxCylinders : generated::FesComputerAtaDiskMaxCylinders;
    return ValidAtaDiskSize(size, max_bytes) && translation_ok &&
        cylinders >= 1 && cylinders <= max_cylinders &&
        heads >= 1 && heads <= generated::FesComputerAtaDiskMaxHeads && sectors >= 1 &&
        sectors <= generated::FesComputerAtaDiskMaxSectorsPerTrack &&
        std::uint64_t(cylinders) * heads * sectors <= size / generated::FesComputerAtaDiskSectorBytes;
}
// The staged base image, read with no-follow open and pread.
//
// Reading a multi-gigabyte image back from the SD card takes minutes, so its
// SHA-256 is not recomputed at every launch. Beside <image> the file
// <image>.chunks lists the SHA-256 of each 64 KiB chunk (mister-packages
// docs/media-data.md, "Staged image chunk list"), and ReadChunk checks each
// chunk it returns against that list.
class AtaBaseImage {
public:
    ~AtaBaseImage();
    static Error Open(const std::string& path, std::uint64_t size, std::unique_ptr<AtaBaseImage>*,
        std::uint64_t max_bytes = generated::FesComputerAtaDiskMaxBytes);
    Error Read(std::uint64_t offset, unsigned char* bytes, std::size_t size) const;
    // Binds the image to its SHA-256: loads its chunk list, or without a
    // valid one hashes the whole image, checks it and writes the list. An
    // image that differs from sha256 is corrupt data in phase identity.
    Error Verify(const std::string& sha256);
    // A verified image's chunk. A chunk that differs from the list also
    // removes the list, so the next launch checks the whole image.
    Error ReadChunk(std::uint32_t index, std::vector<unsigned char>*) const;
    AtaBaseImage(const AtaBaseImage&) = delete;
    AtaBaseImage& operator=(const AtaBaseImage&) = delete;
private:
    AtaBaseImage(int fd, std::string path, std::uint64_t size) : fd_(fd), path_(std::move(path)), size_(size) {}
    int fd_;
    std::string path_;
    std::uint64_t size_;
    std::vector<std::array<std::uint8_t, 32>> chunks_;
};
Error EncodeAtaDelta(const AtaDiskDelta&, std::vector<unsigned char>*,
    std::uint64_t max_bytes = generated::FesComputerAtaDiskMaxBytes);
Error DecodeAtaDelta(const std::vector<unsigned char>&, const MediaDataIdentity&,
    std::uint64_t base_size, AtaDiskDelta*,
    std::uint64_t max_bytes = generated::FesComputerAtaDiskMaxBytes);
// The existing manifest with each changed chunk added or replaced.
AtaDiskDelta MergeAtaDelta(const AtaDiskDelta& existing, const std::vector<AtaDeltaChunk>& changed);

// record.bin and chunk-<sha256> files in the media-data namespace. Open
// takes the namespace lock and removes leftover private temporaries. A
// missing record reads as an empty manifest with revision "absent".
class AtaDeltaFile {
public:
    ~AtaDeltaFile();
    static Error Open(const std::string& root, const MediaDataIdentity&, std::uint64_t base_size,
        std::unique_ptr<AtaDeltaFile>*,
        std::uint64_t max_bytes = generated::FesComputerAtaDiskMaxBytes);
    Error Read(AtaDiskDelta*) const;
    Error CheckWritable() const;
    // A named chunk's bytes; a missing file or a length or hash that differs
    // from the manifest is corruption.
    Error ReadChunk(const AtaDeltaChunk&, std::vector<unsigned char>*) const;
    // Writes and syncs one chunk file under its content name. Holds a shared
    // per-digest lease until this object's successful Publish or RemoveChunk,
    // so concurrent collection cannot remove staged, unpublished data.
    Error WriteChunk(const unsigned char* bytes, std::size_t size, std::string* sha256);
    // Removes a staging chunk only if the current committed manifest does not
    // name it. The check and unlink share the namespace's exclusive lock.
    Error RemoveChunk(const std::string& sha256);
    // Under the lock: compares the revision, syncs the directory so every
    // chunk file is durable, publishes the manifest by rename, syncs again,
    // then deletes chunk files the published manifest does not name, unless
    // another writer still holds a staging lease for that digest.
    Error Publish(const AtaDiskDelta&, const std::string& expected_revision, AtaDiskDelta*);
    AtaDeltaFile(const AtaDeltaFile&) = delete;
    AtaDeltaFile& operator=(const AtaDeltaFile&) = delete;
private:
    AtaDeltaFile(int directory, MediaDataIdentity, std::uint64_t base_size, std::uint64_t max_bytes);
    Error ReadLocked(AtaDiskDelta*) const;
    Error CollectLocked(const AtaDiskDelta&);
    int directory_;
    MediaDataIdentity identity_;
    std::uint64_t base_size_;
    std::uint64_t max_bytes_;
    // Shared digest locks keep this object's staged chunks alive until a
    // successful Publish or RemoveChunk. Collectors take the exclusive lock.
    std::map<std::string, int> staged_chunks_;
};
// A disk bound to a launch, between preparation and load.
struct PreparedAtaDisk {
    AtaDiskImage image;
    MediaDataIdentity identity;
    std::unique_ptr<AtaBaseImage> base;
    std::unique_ptr<AtaDeltaFile> file;
};
} }
