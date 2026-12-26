// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/de25_ata_paged.hpp"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/sha256.hpp"
#include "ata_chunk_list.hpp"

#include <algorithm>
#include <array>
#include <atomic>
#include <cassert>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <dirent.h>
#include <fcntl.h>
#include <fstream>
#include <iterator>
#include <limits.h>
#include <set>
#include <string>
#include <sys/stat.h>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>
#include <vector>

namespace {

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

class FakeWindow final : public MenuWindowOperations {
public:
	std::vector<unsigned char> backing = std::vector<unsigned char>(FesDe25AtaPagedWindowBytes, 0xaa);
	std::uint64_t granted_offset = 0;
	std::uint64_t granted_bytes = 0;
	bool active_grant = false;
	bool mapped = false;
	bool revoked = false;
	bool closed = false;

	Error Grant(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		if (active_grant || offset != FesDe25AtaPagedWindowOffset || bytes != FesDe25AtaPagedWindowBytes)
			return {ErrorCode::invalid_request, "unexpected grant", "input"};
		granted_offset = offset;
		granted_bytes = bytes;
		active_grant = true;
		revoked = false;
		closed = false;
		*fd = 42;
		return {};
	}
	Error Map(int fd, std::size_t bytes, void** mapping) override
	{
		if (fd != 42 || bytes != backing.size()) return {ErrorCode::invalid_request, "unexpected map", "input"};
		mapped = true;
		*mapping = backing.data();
		return {};
	}
	void Unmap(void* mapping, std::size_t bytes) override
	{
		assert(mapping == backing.data() && bytes == backing.size());
		mapped = false;
	}
	Error Clean(int, std::uint64_t, std::uint32_t, std::uint32_t, std::uint32_t) override { return {}; }
	Error Revoke(int fd) override
	{
		assert(fd == 42);
		revoked = true;
		return {};
	}
	Error Duplicate(int, int*) override { return {ErrorCode::unsupported_interface, "no dup", "input"}; }
	void Close(int fd) override
	{
		assert(fd == 42);
		active_grant = false;
		closed = true;
	}
};

std::uint64_t SendRpc(FakeWindow& window, std::uint32_t op, std::uint32_t lba, std::uint32_t seq)
{
	auto* const req = reinterpret_cast<std::uint64_t*>(window.backing.data() + FesDe25AtaPagedRequestOffset);
	auto* const rsp = reinterpret_cast<std::uint64_t*>(window.backing.data() + FesDe25AtaPagedResponseOffset);
	const std::uint64_t word = (static_cast<std::uint64_t>(lba) << 36) |
		(static_cast<std::uint64_t>(op) << 32) | static_cast<std::uint64_t>(seq);
	__atomic_store_n(req, word, __ATOMIC_RELEASE);
	for (unsigned attempt = 0; attempt < 50000; ++attempt) {
		const std::uint64_t observed = __atomic_load_n(rsp, __ATOMIC_ACQUIRE);
		if (static_cast<std::uint32_t>(observed & 0xffffffffu) == seq)
			return observed;
		std::this_thread::sleep_for(std::chrono::microseconds(100));
	}
	assert(false && "paged ATA RPC timed out");
	return 0;
}

void MakeSparseImage(const std::string& path, std::uint32_t size,
	std::uint32_t high_lba, const unsigned char* high_sector)
{
	const int fd = open(path.c_str(), O_RDWR | O_CREAT | O_TRUNC | O_CLOEXEC, 0600);
	assert(fd >= 0);
	assert(ftruncate(fd, static_cast<off_t>(size)) == 0);
	unsigned char sector0[512];
	std::memset(sector0, 0x11, sizeof(sector0));
	sector0[510] = 0x55;
	sector0[511] = 0xaa;
	assert(pwrite(fd, sector0, sizeof(sector0), 0) == 512);
	assert(pwrite(fd, high_sector, 512, static_cast<off_t>(std::uint64_t(high_lba) * 512u)) == 512);
	close(fd);
}

std::string HashBase(AtaBaseImage& base, std::uint32_t size)
{
	Sha256 hash;
	std::vector<unsigned char> chunk(FesDe25AtaPagedChunkBytes);
	for (std::uint32_t index = 0; index < AtaDiskChunkCount(size); ++index) {
		const std::uint32_t length = AtaDiskChunkLength(size, index);
		assert(base.Read(std::uint64_t(index) * FesDe25AtaPagedChunkBytes, chunk.data(), length).ok());
		hash.Update(chunk.data(), length);
	}
	return Sha256Hex(hash.Final());
}

void RemoveDirectory(const std::string& path)
{
	const pid_t child = fork();
	assert(child >= 0);
	if (child == 0) {
		execlp("rm", "rm", "-rf", "--", path.c_str(), static_cast<char*>(nullptr));
		_exit(127);
	}
	int status = 0;
	assert(waitpid(child, &status, 0) == child);
	assert(WIFEXITED(status) && WEXITSTATUS(status) == 0);
}

std::string HashChunk(const std::vector<unsigned char>& chunk)
{
	Sha256 hash;
	hash.Update(chunk.data(), chunk.size());
	return Sha256Hex(hash.Final());
}

std::string ReadText(const std::string& path)
{
	std::ifstream in(path, std::ios::binary);
	return {std::istreambuf_iterator<char>(in), std::istreambuf_iterator<char>()};
}

// The chunk list: written once from a whole hash, trusted afterwards, and
// removed when a chunk no longer matches it.
void TestChunkList(const std::string& root)
{
	const std::uint32_t size = (1u << 20) + 512;  // a short last chunk
	const std::string path = root + "/listed.img", list = path + ".chunks";
	std::string pattern(size, '\0');
	for (std::uint32_t at = 0; at < size; ++at) pattern[at] = static_cast<char>(at * 7 + (at >> 9));
	std::ofstream(path, std::ios::binary) << pattern;
	std::unique_ptr<AtaBaseImage> image;
	const auto reopen = [&] { assert(AtaBaseImage::Open(path, size, &image, FesDe25AtaPagedMaxBytes).ok()); };
	reopen();
	const std::string sha256 = HashBase(*image, size);
	std::vector<unsigned char> chunk;
	assert(!image->ReadChunk(0, &chunk).ok());
	assert(image->Verify(std::string(64, 'a')).phase == "identity" && access(list.c_str(), F_OK) != 0);
	assert(image->Verify(sha256).ok());
	std::vector<std::array<std::uint8_t, 32>> chunks;
	for (std::uint32_t index = 0; index < AtaDiskChunkCount(size); ++index) {
		assert(image->ReadChunk(index, &chunk).ok() && chunk.size() == AtaDiskChunkLength(size, index));
		chunks.push_back(mister_test::HashBytes(chunk));
	}
	assert(chunk.size() == 512 && !image->ReadChunk(17, &chunk).ok());
	const std::string expected = mister_test::ChunkList(sha256, size, chunks);
	assert(ReadText(list) == expected);
	// FogCast's TestDiskImageStoreWritesTheChunkList has the same image and list.
	assert(Sha256Hex(mister_test::HashBytes({expected.begin(), expected.end()})) ==
		"d933af04a1a100803f134dfa9f37504b4961bbd7ad60fb3e8554c14739a980c8");

	const auto damage = [&](std::uint64_t at) {
		const int fd = open(path.c_str(), O_RDWR | O_CLOEXEC);
		const unsigned char byte = 0xee;
		assert(fd >= 0 && pwrite(fd, &byte, 1, static_cast<off_t>(at)) == 1);
		close(fd);
	};
	// A damaged list is not believed, and is written again.
	std::string broken = expected;
	broken[60] ^= 1;
	{ std::ofstream out(list, std::ios::binary); out << broken; }
	reopen();
	assert(image->Verify(sha256).ok() && ReadText(list) == expected);
	// With a list only the chunks that are read are checked. One that differs
	// is refused, and the next launch finds the whole image corrupt.
	damage(3 * 65536 + 9);
	reopen();
	assert(image->Verify(sha256).ok() && image->ReadChunk(2, &chunk).ok());
	const Error error = image->ReadChunk(3, &chunk);
	assert(error.code == ErrorCode::corrupt_data && error.phase == "identity" && access(list.c_str(), F_OK) != 0);
	reopen();
	assert(image->Verify(sha256).phase == "identity");
}

// The size of a real 10 GB Amiga disk image, sparse, with a prepared list.
void TestLargeImage(const std::string& root, const std::string& data_root)
{
	const std::uint64_t size = 10277535744ull;
	const std::uint32_t last_lba = static_cast<std::uint32_t>(size / 512 - 1);
	assert(ValidAtaDiskGeometry(size, 19914, 16, 63, kAtaDiskLargeMaxBytes));
	assert(!ValidAtaDiskGeometry(size, 19915, 16, 63, kAtaDiskLargeMaxBytes));
	assert(!ValidAtaDiskGeometry(size, 16383, 16, 63, FesDe25AtaPagedMaxBytes));
	assert(!ValidAtaDiskGeometry(FesDe25AtaPagedMaxBytes, 16384, 16, 8, FesDe25AtaPagedMaxBytes));
	assert(ValidAtaDiskGeometry(FesDe25AtaPagedMaxBytes, 16384, 16, 8, kAtaDiskLargeMaxBytes));
	assert(ValidAtaDiskSize(kAtaDiskLargeMaxBytes, kAtaDiskLargeMaxBytes));
	assert(!ValidAtaDiskSize(kAtaDiskLargeMaxBytes + 512, kAtaDiskLargeMaxBytes));

	const std::string path = root + "/large.img";
	unsigned char last[512];
	std::memset(last, 0x3c, sizeof(last));
	const std::string sha256(64, 'b');
	mister_test::MakeListedSparseImage(path, size, sha256, last);

	const MediaDataIdentity id{"fes.amiga", "large", sha256, 0};
	std::unique_ptr<AtaBaseImage> image;
	std::unique_ptr<AtaDeltaFile> file;
	AtaDiskDelta delta;
	assert(AtaBaseImage::Open(path, size, &image, kAtaDiskLargeMaxBytes).ok());
	assert(AtaDeltaFile::Open(data_root, id, size, &file, kAtaDiskLargeMaxBytes).ok() && file->Read(&delta).ok());
	FakeWindow window;
	De25PagedAtaServer server;
	assert(server.Start(window, std::move(image), file.get(), delta, size, sha256).ok());
	unsigned char* const data = window.backing.data() + FesDe25AtaPagedDataOffset;
	assert(SendRpc(window, FesDe25AtaPagedOpRead, last_lba, 1) >> 32 == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(data, last, 512) == 0);
	assert(SendRpc(window, FesDe25AtaPagedOpRead, last_lba + 1, 2) >> 32 == FesDe25AtaPagedStatusOutOfRange);
	// Past 4 GiB a write must not land on the sector 4 GiB below it.
	const std::uint32_t lba = 8388608 + 5;
	std::memset(data, 0x99, 512);
	assert(SendRpc(window, FesDe25AtaPagedOpWrite, lba, 3) >> 32 == FesDe25AtaPagedStatusOk);
	assert(SendRpc(window, FesDe25AtaPagedOpRead, 5, 4) >> 32 == FesDe25AtaPagedStatusOk && data[0] == 0);
	assert(SendRpc(window, FesDe25AtaPagedOpRead, lba, 5) >> 32 == FesDe25AtaPagedStatusOk && data[0] == 0x99);
	std::vector<AtaDeltaChunk> changed;
	assert(server.FlushDirty(&changed).ok() && changed.size() == 1 && changed[0].index == lba / 128);
	AtaDiskDelta published;
	assert(file->Publish(MergeAtaDelta(delta, changed), delta.revision, &published).ok());
	assert(server.Stop().ok());
	// The record is layout 1.1, whose size field counts sectors.
	const std::string record = ReadText(data_root + "/" + MediaDataNamespace(id) + "/record.bin");
	const std::string header("\x01\x00\x01\x00\x12\x00\x60\x4b\x32\x01", 10);
	assert(record.compare(106, 10, header) == 0);
	assert(file->Read(&delta).ok() && delta.base_size == size && delta.chunks.size() == 1);
	std::vector<unsigned char> bytes(record.begin(), record.end());
	assert(DecodeAtaDelta(bytes, id, size - 512, &delta, kAtaDiskLargeMaxBytes).code == ErrorCode::incompatible_data);
}

std::string ChunkPath(const std::string& data_root, const MediaDataIdentity& id, const std::string& sha256)
{
	return data_root + "/" + MediaDataNamespace(id) + "/chunk-" + sha256;
}

std::size_t ChunkFileCount(const std::string& data_root, const MediaDataIdentity& id)
{
	const std::string path = data_root + "/" + MediaDataNamespace(id);
	DIR* dir = opendir(path.c_str());
	assert(dir != nullptr);
	std::size_t count = 0;
	while (const dirent* entry = readdir(dir))
		if (std::string(entry->d_name).compare(0, 6, "chunk-") == 0) ++count;
	assert(closedir(dir) == 0);
	return count;
}

} // namespace

int main()
{
	const char* test_tmp_dir = std::getenv("TMPDIR");
	if (!test_tmp_dir || !*test_tmp_dir) test_tmp_dir = "/tmp";
	std::string tmpl = std::string(test_tmp_dir) + "/de25-ata-paged-test-XXXXXX";
	char* dir = mkdtemp(&tmpl[0]);
	assert(dir != nullptr);
	char resolved[PATH_MAX];
	assert(realpath(dir, resolved) != nullptr);
	const std::string root(resolved);
	const std::string img_path = root + "/disk2g.img";
	const std::string data_root = root + "/data";
	assert(mkdir(data_root.c_str(), 0700) == 0);
	TestChunkList(root);
	TestLargeImage(root, data_root);

	// 2 GiB sparse base image (4,194,304 sectors).
	const std::uint32_t disk_size = FesDe25AtaPagedMaxBytes;
	const std::uint32_t last_lba = FesDe25AtaPagedMaxSectors - 1u;
	unsigned char last_sector_init[512];
	for (unsigned i = 0; i < 512; ++i) last_sector_init[i] = static_cast<unsigned char>((i * 7 + 3) & 0xff);
	MakeSparseImage(img_path, disk_size, last_lba, last_sector_init);

	assert(ValidAtaDiskSize(disk_size, FesDe25AtaPagedMaxBytes));
	assert(!ValidAtaDiskSize(disk_size, FesComputerAtaDiskMaxBytes));
	assert(ValidAtaDiskGeometry(disk_size, 4161, 16, 63, FesDe25AtaPagedMaxBytes, FesDe25AtaPagedTranslationLarge));
	assert(!ValidAtaDiskGeometry(disk_size, 4161, 16, 63, FesComputerAtaDiskMaxBytes, 0));
	assert(!ValidAtaDiskGeometry(2u << 20, 4, 16, 63, FesComputerAtaDiskMaxBytes, FesDe25AtaPagedTranslationLba));
	assert(ValidAtaDiskGeometry(2u << 20, 4, 16, 63, FesDe25AtaPagedMaxBytes, FesDe25AtaPagedTranslationLba));

	std::unique_ptr<AtaBaseImage> base;
	assert(AtaBaseImage::Open(img_path, disk_size, &base, FesDe25AtaPagedMaxBytes).ok());
	const std::string base_sha256 = HashBase(*base, disk_size);
	const MediaDataIdentity id{"fes.pc386", "dos-2g", base_sha256, 0};
	std::unique_ptr<AtaDeltaFile> delta_file;
	assert(AtaDeltaFile::Open(data_root, id, disk_size, &delta_file, FesDe25AtaPagedMaxBytes).ok());
	AtaDiskDelta initial;
	assert(delta_file->Read(&initial).ok());

	// A same-size staged file mutation must be rejected before the paged server
	// grants its shared window under the original media identity.
	const std::uint32_t small_size = generated::FesComputerAtaDiskMinBytes;
	const std::string small_path = root + "/changed-base.img";
	unsigned char small_sector[512];
	std::memset(small_sector, 0x37, sizeof(small_sector));
	MakeSparseImage(small_path, small_size, 0, small_sector);
	std::unique_ptr<AtaBaseImage> changed_base;
	assert(AtaBaseImage::Open(small_path, small_size, &changed_base, FesDe25AtaPagedMaxBytes).ok());
	const std::string original_small_sha256 = HashBase(*changed_base, small_size);
	const int changed_fd = open(small_path.c_str(), O_RDWR | O_CLOEXEC);
	assert(changed_fd >= 0);
	const unsigned char replacement = 0x91;
	assert(pwrite(changed_fd, &replacement, 1, 4096) == 1);
	close(changed_fd);
	const MediaDataIdentity changed_id{"fes.pc386", "changed-base", original_small_sha256, 0};
	std::unique_ptr<AtaDeltaFile> changed_delta_file;
	assert(AtaDeltaFile::Open(data_root, changed_id, small_size, &changed_delta_file,
		FesDe25AtaPagedMaxBytes).ok());
	AtaDiskDelta changed_initial;
	assert(changed_delta_file->Read(&changed_initial).ok());
	FakeWindow rejected_window;
	De25PagedAtaServer rejected_server;
	const Error changed_result = rejected_server.Start(rejected_window, std::move(changed_base),
		changed_delta_file.get(), changed_initial, small_size, original_small_sha256);
	assert(changed_result.code == ErrorCode::corrupt_data && changed_result.phase == "identity");
	assert(!rejected_window.active_grant && !rejected_window.mapped);

	FakeWindow window;
	De25PagedAtaServer server;
	assert(server.Start(window, std::move(base), delta_file.get(), initial, disk_size, base_sha256).ok());

	// Magic + version published at +0x10.
	const std::uint64_t magic = __atomic_load_n(
		reinterpret_cast<const std::uint64_t*>(window.backing.data() + FesDe25AtaPagedMagicOffset),
		__ATOMIC_ACQUIRE);
	assert(magic == ((static_cast<std::uint64_t>(FesDe25AtaPagedMagic) << 32) | FesDe25AtaPagedVersion));

	// Read sector 0 and last sector of 2 GiB disk.
	std::uint64_t rsp = SendRpc(window, FesDe25AtaPagedOpRead, 0, 1);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(window.backing[FesDe25AtaPagedDataOffset + 510] == 0x55);
	assert(window.backing[FesDe25AtaPagedDataOffset + 511] == 0xaa);

	rsp = SendRpc(window, FesDe25AtaPagedOpRead, last_lba, 2);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, last_sector_init, 512) == 0);

	// Out-of-range LBA returns OUT_OF_RANGE without hanging or latching an I/O error.
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, FesDe25AtaPagedMaxSectors, 3);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOutOfRange);
	assert(server.CheckError().ok());

	// Write a modified sector at last_lba (chunk 32767) and verify immediate readback.
	unsigned char updated[512];
	for (unsigned i = 0; i < 512; ++i) updated[i] = static_cast<unsigned char>(0xa5 ^ i);
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, updated, 512);
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, last_lba, 4);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);

	std::memset(window.backing.data() + FesDe25AtaPagedDataOffset, 0, 512);
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, last_lba, 5);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, updated, 512) == 0);

	// Crossing the resident dirty-chunk bound spills older chunks to the delta
	// namespace while reads continue to observe the latest write.
	std::vector<unsigned char> chunk_zero(FesDe25AtaPagedChunkBytes, 0);
	std::uint32_t seq = 6;
	for (std::uint32_t index = 0; index < 17; ++index, ++seq) {
		unsigned char sector[512];
		for (unsigned byte = 0; byte < sizeof(sector); ++byte)
			sector[byte] = static_cast<unsigned char>(index * 19u + byte * 3u);
		if (index == 0) std::memcpy(chunk_zero.data(), sector, sizeof(sector));
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, sector, sizeof(sector));
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite, index * FesDe25AtaPagedChunkSectors, seq);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	Sha256 chunk_zero_hash;
	chunk_zero_hash.Update(chunk_zero.data(), chunk_zero.size());
	const std::string chunk_zero_path = ChunkPath(data_root, id, Sha256Hex(chunk_zero_hash.Final()));
	assert(access(chunk_zero_path.c_str(), F_OK) == 0);
	assert(ChunkFileCount(data_root, id) == 2);
	std::memset(window.backing.data() + FesDe25AtaPagedDataOffset, 0, 512);
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, 0, seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, chunk_zero.data(), 512) == 0);

	// Re-spilling chunk 0 replaces its old content-addressed file. Each new
	// unique chunk adds one live spill; successive versions of chunk 0 do not.
	constexpr unsigned repeated_spills = 8;
	unsigned char latest_zero_sector[512];
	for (unsigned version = 0; version < repeated_spills; ++version) {
		for (unsigned byte = 0; byte < sizeof(latest_zero_sector); ++byte)
			latest_zero_sector[byte] = static_cast<unsigned char>(0xc3u + version * 17u + byte * 5u);
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, latest_zero_sector,
			sizeof(latest_zero_sector));
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 0, seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);

		unsigned char other_sector[512];
		for (unsigned byte = 0; byte < sizeof(other_sector); ++byte)
			other_sector[byte] = static_cast<unsigned char>(0x31u + version * 11u + byte * 7u);
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, other_sector, sizeof(other_sector));
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite,
			(17u + version) * FesDe25AtaPagedChunkSectors, seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
		assert(ChunkFileCount(data_root, id) == 2u + version + 1u);
	}
	std::memset(window.backing.data() + FesDe25AtaPagedDataOffset, 0, 512);
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, 0, seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, latest_zero_sector, 512) == 0);

	// Two pending chunks with identical bytes share one content file. Replacing
	// the first keeps it for the second; replacing the last removes it.
	std::vector<unsigned char> shared_chunk(FesDe25AtaPagedChunkBytes);
	for (std::uint32_t sector_index = 0; sector_index < FesDe25AtaPagedChunkSectors; ++sector_index) {
		unsigned char sector[512];
		for (unsigned byte = 0; byte < sizeof(sector); ++byte)
			sector[byte] = static_cast<unsigned char>(0x53u + sector_index * 13u + byte * 3u);
		std::memcpy(shared_chunk.data() + sector_index * sizeof(sector), sector, sizeof(sector));
		for (std::uint32_t chunk_index = 25; chunk_index <= 26; ++chunk_index) {
			std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, sector, sizeof(sector));
			rsp = SendRpc(window, FesDe25AtaPagedOpWrite,
				chunk_index * FesDe25AtaPagedChunkSectors + sector_index, seq++);
			assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
		}
	}
	const std::string shared_hash = HashChunk(shared_chunk);
	const std::string shared_path = ChunkPath(data_root, id, shared_hash);
	for (std::uint32_t chunk_index = 27; chunk_index <= 41; ++chunk_index) {
		unsigned char sector[512];
		for (unsigned byte = 0; byte < sizeof(sector); ++byte)
			sector[byte] = static_cast<unsigned char>(chunk_index * 9u + byte * 5u);
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, sector, sizeof(sector));
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite,
			chunk_index * FesDe25AtaPagedChunkSectors, seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	assert(access(shared_path.c_str(), F_OK) == 0);

	std::vector<unsigned char> expected25 = shared_chunk;
	unsigned char updated25[512];
	for (unsigned byte = 0; byte < sizeof(updated25); ++byte)
		updated25[byte] = static_cast<unsigned char>(0x81u + byte * 7u);
	std::memcpy(expected25.data(), updated25, sizeof(updated25));
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, updated25, sizeof(updated25));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 25u * FesDe25AtaPagedChunkSectors, seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	unsigned char extra_sector[512];
	for (unsigned byte = 0; byte < sizeof(extra_sector); ++byte)
		extra_sector[byte] = static_cast<unsigned char>(0x42u + byte * 11u);
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, extra_sector, sizeof(extra_sector));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 42u * FesDe25AtaPagedChunkSectors, seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(access(shared_path.c_str(), F_OK) == 0);

	std::vector<unsigned char> expected26 = shared_chunk;
	unsigned char updated26[512];
	for (unsigned byte = 0; byte < sizeof(updated26); ++byte)
		updated26[byte] = static_cast<unsigned char>(0x27u + byte * 19u);
	std::memcpy(expected26.data(), updated26, sizeof(updated26));
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, updated26, sizeof(updated26));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 26u * FesDe25AtaPagedChunkSectors, seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, extra_sector, sizeof(extra_sector));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 43u * FesDe25AtaPagedChunkSectors, seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(access(shared_path.c_str(), F_OK) != 0);

	// Flush dirty chunks and publish delta manifest.
	std::vector<AtaDeltaChunk> changed;
	assert(server.FlushDirty(&changed).ok());
	assert(changed.size() == 45);
	for (std::uint32_t index = 0; index < 44; ++index) assert(changed[index].index == index);
	assert(changed.back().index == FesDe25AtaPagedMaxChunks - 1u);
	AtaDiskDelta published;
	assert(delta_file->Publish(MergeAtaDelta(initial, changed), initial.revision, &published).ok());
	server.CommitPublished(published);

	assert(server.Stop().ok());
	assert(!window.mapped && window.revoked && window.closed && !window.active_grant);

	// Restart server from the persisted 2 GiB delta and confirm high LBA persisted!
	std::unique_ptr<AtaBaseImage> base2;
	assert(AtaBaseImage::Open(img_path, disk_size, &base2, FesDe25AtaPagedMaxBytes).ok());
	AtaDiskDelta reloaded;
	assert(delta_file->Read(&reloaded).ok());
	assert(reloaded.chunks.size() == 45 &&
		reloaded.chunks.back().index == FesDe25AtaPagedMaxChunks - 1u);
	std::vector<unsigned char> persisted_chunk;
	assert(delta_file->ReadChunk(reloaded.chunks[0], &persisted_chunk).ok());
	assert(std::memcmp(persisted_chunk.data(), latest_zero_sector, sizeof(latest_zero_sector)) == 0);
	assert(delta_file->ReadChunk(reloaded.chunks[25], &persisted_chunk).ok());
	assert(persisted_chunk == expected25);
	assert(delta_file->ReadChunk(reloaded.chunks[26], &persisted_chunk).ok());
	assert(persisted_chunk == expected26);

	De25PagedAtaServer server2;
	assert(server2.Start(window, std::move(base2), delta_file.get(), reloaded, disk_size, base_sha256).ok());
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, last_lba, 1);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, updated, 512) == 0);
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, 25u * FesDe25AtaPagedChunkSectors, 2);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, updated25, 512) == 0);
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, 26u * FesDe25AtaPagedChunkSectors, 3);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset, updated26, 512) == 0);

	// A pending chunk that shares a committed hash must not remove the file
	// when its pending version is replaced.
	std::vector<unsigned char> committed_chunk;
	assert(delta_file->ReadChunk(reloaded.chunks[0], &committed_chunk).ok());
	const std::string committed_path = ChunkPath(data_root, id, HashChunk(committed_chunk));
	std::uint32_t persisted_seq = 4;
	for (std::uint32_t sector_index = 0; sector_index < FesDe25AtaPagedChunkSectors; ++sector_index) {
		const unsigned char* const sector = committed_chunk.data() + sector_index * 512u;
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, sector, 512);
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite,
			100u * FesDe25AtaPagedChunkSectors + sector_index, persisted_seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	for (std::uint32_t chunk_index = 101; chunk_index <= 115; ++chunk_index) {
		unsigned char sector[512];
		std::memset(sector, static_cast<int>(chunk_index), sizeof(sector));
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, sector, sizeof(sector));
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite,
			chunk_index * FesDe25AtaPagedChunkSectors, persisted_seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	unsigned char spill_trigger[512];
	std::memset(spill_trigger, 0xe7, sizeof(spill_trigger));
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, spill_trigger, sizeof(spill_trigger));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 116u * FesDe25AtaPagedChunkSectors, persisted_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(access(committed_path.c_str(), F_OK) == 0);
	unsigned char committed_replacement[512];
	std::memset(committed_replacement, 0xa6, sizeof(committed_replacement));
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset,
		committed_replacement, sizeof(committed_replacement));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 100u * FesDe25AtaPagedChunkSectors, persisted_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, spill_trigger, sizeof(spill_trigger));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 117u * FesDe25AtaPagedChunkSectors, persisted_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(access(committed_path.c_str(), F_OK) == 0);

	// An unlink failure leaves the old pending chunk tracked for cleanup, while
	// the newly staged chunk remains referenced and final Publish can proceed.
	unsigned char old_failure_sector[512];
	std::memset(old_failure_sector, 0x4d, sizeof(old_failure_sector));
	std::vector<unsigned char> failure_chunk(FesDe25AtaPagedChunkBytes, 0);
	std::memcpy(failure_chunk.data(), old_failure_sector, sizeof(old_failure_sector));
	for (std::uint32_t chunk_index = 200; chunk_index <= 216; ++chunk_index) {
		unsigned char sector[512];
		std::memset(sector, chunk_index == 200 ? 0x4d : static_cast<int>(chunk_index), sizeof(sector));
		if (chunk_index == 200) std::memcpy(failure_chunk.data(), sector, sizeof(sector));
		std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, sector, sizeof(sector));
		rsp = SendRpc(window, FesDe25AtaPagedOpWrite,
			chunk_index * FesDe25AtaPagedChunkSectors, persisted_seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	const std::string failure_hash = HashChunk(failure_chunk);
	const std::string failure_path = ChunkPath(data_root, id, failure_hash);
	const std::string failure_backup = failure_path + ".saved";
	assert(access(failure_path.c_str(), F_OK) == 0);
	unsigned char latest_failure_sector[512];
	std::memset(latest_failure_sector, 0xb9, sizeof(latest_failure_sector));
	std::vector<unsigned char> latest_failure_chunk = failure_chunk;
	std::memcpy(latest_failure_chunk.data(), latest_failure_sector, sizeof(latest_failure_sector));
	const std::string latest_failure_hash = HashChunk(latest_failure_chunk);
	const std::string latest_failure_path = ChunkPath(data_root, id, latest_failure_hash);
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset,
		latest_failure_sector, sizeof(latest_failure_sector));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 200u * FesDe25AtaPagedChunkSectors, persisted_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(rename(failure_path.c_str(), failure_backup.c_str()) == 0);
	assert(mkdir(failure_path.c_str(), 0700) == 0);
	std::memcpy(window.backing.data() + FesDe25AtaPagedDataOffset, spill_trigger, sizeof(spill_trigger));
	rsp = SendRpc(window, FesDe25AtaPagedOpWrite, 217u * FesDe25AtaPagedChunkSectors, persisted_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(server2.CheckError().ok());
	assert(access(latest_failure_path.c_str(), F_OK) == 0);
	std::memset(window.backing.data() + FesDe25AtaPagedDataOffset, 0, sizeof(latest_failure_sector));
	rsp = SendRpc(window, FesDe25AtaPagedOpRead, 200u * FesDe25AtaPagedChunkSectors, persisted_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(std::memcmp(window.backing.data() + FesDe25AtaPagedDataOffset,
		latest_failure_sector, sizeof(latest_failure_sector)) == 0);
	std::vector<AtaDeltaChunk> failed_flush;
	assert(server2.FlushDirty(&failed_flush).ok());
	assert(std::any_of(failed_flush.begin(), failed_flush.end(), [&](const AtaDeltaChunk& chunk) {
		return chunk.index == 200u && chunk.sha256 == latest_failure_hash;
	}));
	assert(rmdir(failure_path.c_str()) == 0);
	assert(rename(failure_backup.c_str(), failure_path.c_str()) == 0);
	AtaDiskDelta collected;
	assert(delta_file->Publish(MergeAtaDelta(reloaded, failed_flush), reloaded.revision, &collected).ok());
	server2.CommitPublished(collected);
	const auto saved_failure_chunk = std::find_if(collected.chunks.begin(), collected.chunks.end(),
		[](const AtaDeltaChunk& chunk) { return chunk.index == 200u; });
	assert(saved_failure_chunk != collected.chunks.end() && saved_failure_chunk->sha256 == latest_failure_hash);
	assert(delta_file->ReadChunk(*saved_failure_chunk, &persisted_chunk).ok());
	assert(persisted_chunk == latest_failure_chunk);
	assert(access(failure_path.c_str(), F_OK) != 0);
	std::set<std::string> saved_hashes;
	for (const auto& chunk : collected.chunks) saved_hashes.insert(chunk.sha256);
	assert(ChunkFileCount(data_root, id) == saved_hashes.size());
	assert(server2.Stop().ok());

	// Another media writer can commit after Start's snapshot. Replacing the
	// same local pending hash must consult the live manifest before unlinking it.
	const MediaDataIdentity concurrent_id{"fes.pc386", "concurrent-publish", base_sha256, 0};
	std::unique_ptr<AtaDeltaFile> concurrent_file;
	std::unique_ptr<AtaDeltaFile> concurrent_peer;
	assert(AtaDeltaFile::Open(data_root, concurrent_id, disk_size, &concurrent_file,
		FesDe25AtaPagedMaxBytes).ok());
	assert(AtaDeltaFile::Open(data_root, concurrent_id, disk_size, &concurrent_peer,
		FesDe25AtaPagedMaxBytes).ok());
	AtaDiskDelta concurrent_initial;
	assert(concurrent_file->Read(&concurrent_initial).ok());
	std::unique_ptr<AtaBaseImage> base3;
	assert(AtaBaseImage::Open(img_path, disk_size, &base3, FesDe25AtaPagedMaxBytes).ok());
	FakeWindow concurrent_window;
	De25PagedAtaServer concurrent_server;
	assert(concurrent_server.Start(concurrent_window, std::move(base3), concurrent_file.get(),
		concurrent_initial, disk_size, base_sha256).ok());
	std::vector<unsigned char> concurrent_chunk(FesDe25AtaPagedChunkBytes);
	for (std::size_t i = 0; i < concurrent_chunk.size(); ++i)
		concurrent_chunk[i] = static_cast<unsigned char>((i * 13u + 0x37u) & 0xffu);
	std::string concurrent_hash;
	assert(concurrent_peer->WriteChunk(concurrent_chunk.data(), concurrent_chunk.size(), &concurrent_hash).ok());
	const std::string concurrent_path = ChunkPath(data_root, concurrent_id, concurrent_hash);
	assert(access(concurrent_path.c_str(), F_OK) == 0);
	AtaDiskDelta concurrent_current;
	assert(concurrent_file->Read(&concurrent_current).ok());
	AtaDiskDelta collector_publish;
	assert(concurrent_file->Publish(MergeAtaDelta(concurrent_current, {}), concurrent_current.revision,
		&collector_publish).ok());
	// This publication collected unreferenced chunks while the peer's spill
	// remained staged; the lease must keep its only copy available to publish.
	assert(access(concurrent_path.c_str(), F_OK) == 0);
	assert(concurrent_peer->Read(&concurrent_current).ok());
	AtaDiskDelta external_publish;
	assert(concurrent_peer->Publish(MergeAtaDelta(concurrent_current, {{300u, concurrent_hash}}),
		concurrent_current.revision, &external_publish).ok());
	std::uint32_t concurrent_seq = 1;
	for (std::uint32_t sector = 0; sector < FesDe25AtaPagedChunkSectors; ++sector) {
		std::memcpy(concurrent_window.backing.data() + FesDe25AtaPagedDataOffset,
			concurrent_chunk.data() + sector * FesDe25AtaPagedSectorBytes, FesDe25AtaPagedSectorBytes);
		rsp = SendRpc(concurrent_window, FesDe25AtaPagedOpWrite,
			200u * FesDe25AtaPagedChunkSectors + sector, concurrent_seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	for (std::uint32_t index = 201; index <= 215; ++index) {
		unsigned char sector[512];
		std::memset(sector, static_cast<int>(index), sizeof(sector));
		std::memcpy(concurrent_window.backing.data() + FesDe25AtaPagedDataOffset, sector, sizeof(sector));
		rsp = SendRpc(concurrent_window, FesDe25AtaPagedOpWrite,
			index * FesDe25AtaPagedChunkSectors, concurrent_seq++);
		assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	}
	std::memcpy(concurrent_window.backing.data() + FesDe25AtaPagedDataOffset,
		spill_trigger, sizeof(spill_trigger));
	rsp = SendRpc(concurrent_window, FesDe25AtaPagedOpWrite,
		216u * FesDe25AtaPagedChunkSectors, concurrent_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	unsigned char concurrent_replacement[512];
	std::memset(concurrent_replacement, 0xd2, sizeof(concurrent_replacement));
	std::vector<unsigned char> concurrent_replacement_chunk = concurrent_chunk;
	std::memcpy(concurrent_replacement_chunk.data(), concurrent_replacement, sizeof(concurrent_replacement));
	std::memcpy(concurrent_window.backing.data() + FesDe25AtaPagedDataOffset,
		concurrent_replacement, sizeof(concurrent_replacement));
	rsp = SendRpc(concurrent_window, FesDe25AtaPagedOpWrite,
		200u * FesDe25AtaPagedChunkSectors, concurrent_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	std::memcpy(concurrent_window.backing.data() + FesDe25AtaPagedDataOffset,
		spill_trigger, sizeof(spill_trigger));
	rsp = SendRpc(concurrent_window, FesDe25AtaPagedOpWrite,
		217u * FesDe25AtaPagedChunkSectors, concurrent_seq++);
	assert((rsp >> 32) == FesDe25AtaPagedStatusOk);
	assert(access(concurrent_path.c_str(), F_OK) == 0);
	assert(concurrent_peer->Read(&concurrent_current).ok());
	const auto externally_referenced = std::find_if(concurrent_current.chunks.begin(), concurrent_current.chunks.end(),
		[&](const AtaDeltaChunk& chunk) { return chunk.index == 300u && chunk.sha256 == concurrent_hash; });
	assert(externally_referenced != concurrent_current.chunks.end());
	assert(concurrent_peer->ReadChunk(*externally_referenced, &persisted_chunk).ok());
	assert(persisted_chunk == concurrent_chunk);
	std::vector<AtaDeltaChunk> concurrent_changed;
	assert(concurrent_server.FlushDirty(&concurrent_changed).ok());
	assert(concurrent_peer->Read(&concurrent_current).ok());
	AtaDiskDelta concurrent_saved;
	assert(concurrent_file->Publish(MergeAtaDelta(concurrent_current, concurrent_changed),
		concurrent_current.revision, &concurrent_saved).ok());
	assert(std::any_of(concurrent_saved.chunks.begin(), concurrent_saved.chunks.end(),
		[&](const AtaDeltaChunk& chunk) { return chunk.index == 300u && chunk.sha256 == concurrent_hash; }));
	concurrent_server.CommitPublished(concurrent_saved);
	assert(concurrent_server.Stop().ok());

	RemoveDirectory(root);
	assert(access(root.c_str(), F_OK) != 0);
	std::puts("de25_ata_paged_test: passed");
	return 0;
}
