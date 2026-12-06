// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#include "native/de25_ata_paged.hpp"
#include "native/generated/fes_de25_ata_paged.hpp"
#include "native/sha256.hpp"
#include <chrono>
#include <cstring>

namespace mister { namespace native {
namespace {
using namespace generated;

static_assert(FesDe25AtaPagedWindowBytes == 0x2000u, "paged ATA window is 8 KiB");
static_assert(FesDe25AtaPagedSectorBytes == FesComputerAtaDiskSectorBytes, "sector size matches ATA disk");
static_assert(FesDe25AtaPagedChunkBytes == FesComputerAtaDiskChunkBytes, "chunk size matches ATA disk");
static_assert(FesDe25AtaPagedDataOffset + FesDe25AtaPagedSectorBytes <= FesDe25AtaPagedWindowBytes,
	"sector buffer fits inside the paged ATA window");

constexpr std::size_t kMaxResidentDirtyChunks = 16;

bool ValidSha256(const std::string& value)
{
	if (value.size() != 64) return false;
	for (char c : value)
		if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
	return true;
}

Error VerifyBaseIdentity(AtaBaseImage& base, std::uint32_t base_size, const std::string& expected_sha256)
{
	Sha256 hash;
	std::vector<unsigned char> chunk(FesDe25AtaPagedChunkBytes);
	for (std::uint32_t index = 0; index < AtaDiskChunkCount(base_size); ++index) {
		const std::uint32_t length = AtaDiskChunkLength(base_size, index);
		const std::uint64_t offset = std::uint64_t(index) * FesDe25AtaPagedChunkBytes;
		const Error error = base.Read(offset, chunk.data(), length);
		if (!error.ok()) return error;
		hash.Update(chunk.data(), length);
	}
	if (Sha256Hex(hash.Final()) != expected_sha256)
		return {ErrorCode::corrupt_data, "ATA disk image differs from its base identity", "identity"};
	return {};
}

void FullMemoryBarrier()
{
#if defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#elif defined(__arm__)
	asm volatile("dsb" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_seq_cst);
#endif
}

std::uint64_t LoadControlWord(const unsigned char* base, std::size_t offset)
{
	return __atomic_load_n(reinterpret_cast<const std::uint64_t*>(base + offset), __ATOMIC_ACQUIRE);
}

void StoreControlWord(unsigned char* base, std::size_t offset, std::uint64_t value)
{
	__atomic_store_n(reinterpret_cast<std::uint64_t*>(base + offset), value, __ATOMIC_RELEASE);
}

void CopyFromShared(unsigned char* dst, const volatile unsigned char* src, std::size_t length)
{
	for (std::size_t i = 0; i < length; ++i) dst[i] = src[i];
}

void CopyToShared(volatile unsigned char* dst, const unsigned char* src, std::size_t length)
{
	for (std::size_t i = 0; i < length; ++i) dst[i] = src[i];
}

void ZeroShared(volatile unsigned char* dst, std::size_t length)
{
	for (std::size_t i = 0; i < length; ++i) dst[i] = 0;
}

} // namespace

De25PagedAtaServer::~De25PagedAtaServer()
{
	(void)Stop();
}

Error De25PagedAtaServer::Start(MenuWindowOperations& window, std::unique_ptr<AtaBaseImage> base,
	AtaDeltaFile* delta_file, const AtaDiskDelta& initial_delta, std::uint32_t base_size,
	const std::string& base_sha256)
{
	if (!base || !delta_file || !ValidAtaDiskSize(base_size, FesDe25AtaPagedMaxBytes) ||
		!ValidSha256(base_sha256))
		return {ErrorCode::invalid_request, "invalid DE25 paged ATA server arguments", "input"};
	if (worker_.joinable() || grant_ >= 0)
		return {ErrorCode::busy, "DE25 paged ATA server is already active", "input"};
	Error error = VerifyBaseIdentity(*base, base_size, base_sha256);
	if (!error.ok()) return error;

	int grant = -1;
	error = window.Grant(FesDe25AtaPagedWindowOffset, FesDe25AtaPagedWindowBytes, &grant);
	if (!error.ok()) return error;

	void* mapped = nullptr;
	error = window.Map(grant, FesDe25AtaPagedWindowBytes, &mapped);
	if (!error.ok()) {
		(void)window.Revoke(grant);
		window.Close(grant);
		return error;
	}

	window_ = &window;
	base_ = std::move(base);
	delta_file_ = delta_file;
	base_size_ = base_size;
	total_sectors_ = base_size / FesDe25AtaPagedSectorBytes;
	grant_ = grant;
	mapping_ = static_cast<unsigned char*>(mapped);

	{
		std::lock_guard<std::mutex> lock(state_mutex_);
		committed_chunks_.clear();
		pending_chunks_.clear();
		cleanup_chunks_.clear();
		dirty_chunks_.clear();
		has_cached_delta_chunk_ = false;
		cached_delta_chunk_index_ = 0;
		cached_delta_chunk_sha256_.clear();
		cached_delta_chunk_.clear();
		io_error_ = {};
		for (const auto& chunk : initial_delta.chunks)
			committed_chunks_[chunk.index] = chunk.sha256;
	}

	ZeroShared(mapping_, FesDe25AtaPagedWindowBytes);
	const std::uint64_t magic_word =
		(static_cast<std::uint64_t>(FesDe25AtaPagedMagic) << 32) |
		static_cast<std::uint64_t>(FesDe25AtaPagedVersion);
	FullMemoryBarrier();
	StoreControlWord(mapping_, FesDe25AtaPagedMagicOffset, magic_word);
	FullMemoryBarrier();

	stop_requested_.store(false, std::memory_order_release);
	worker_ = std::thread(&De25PagedAtaServer::RunLoop, this);
	return {};
}

Error De25PagedAtaServer::LoadChunkLocked(std::uint32_t chunk_index, std::vector<unsigned char>* out)
{
	const std::uint32_t length = AtaDiskChunkLength(base_size_, chunk_index);
	if (!length) return {ErrorCode::io_failed, "paged ATA chunk out of range", "media_data"};
	const auto pending = pending_chunks_.find(chunk_index);
	const auto committed = committed_chunks_.find(chunk_index);
	const std::string* delta_sha256 = pending != pending_chunks_.end() ? &pending->second :
		committed != committed_chunks_.end() ? &committed->second : nullptr;
	if (delta_sha256) {
		if (has_cached_delta_chunk_ && cached_delta_chunk_index_ == chunk_index &&
			cached_delta_chunk_sha256_ == *delta_sha256 && cached_delta_chunk_.size() == length) {
			*out = cached_delta_chunk_;
			return {};
		}
		std::vector<unsigned char> chunk;
		const Error error = delta_file_->ReadChunk({chunk_index, *delta_sha256}, &chunk);
		if (!error.ok()) return error;
		cached_delta_chunk_index_ = chunk_index;
		cached_delta_chunk_sha256_ = *delta_sha256;
		cached_delta_chunk_ = chunk;
		has_cached_delta_chunk_ = true;
		*out = std::move(chunk);
		return {};
	}
	std::vector<unsigned char> chunk(length);
	const std::uint64_t offset = std::uint64_t(chunk_index) * FesDe25AtaPagedChunkBytes;
	const Error error = base_->Read(offset, chunk.data(), length);
	if (!error.ok()) return error;
	*out = std::move(chunk);
	return {};
}

Error De25PagedAtaServer::StageDirtyChunkLocked(std::uint32_t chunk_index)
{
	const auto dirty = dirty_chunks_.find(chunk_index);
	if (dirty == dirty_chunks_.end()) return {};
	if (!delta_file_)
		return {ErrorCode::save_failed, "paged ATA delta file is unavailable", "media_data"};
	std::string sha256;
	const Error error = delta_file_->WriteChunk(dirty->second.data(), dirty->second.size(), &sha256);
	if (!error.ok()) return error;
	const auto previous = pending_chunks_.find(chunk_index);
	if (previous != pending_chunks_.end() && previous->second != sha256) {
		const std::string superseded = previous->second;
		bool referenced = false;
		for (const auto& entry : committed_chunks_) {
			if (entry.second == superseded) {
				referenced = true;
				break;
			}
		}
		if (!referenced) {
			for (const auto& entry : pending_chunks_) {
				if (entry.first != chunk_index && entry.second == superseded) {
					referenced = true;
					break;
				}
			}
		}
		if (!referenced) {
			const Error cleanup = delta_file_->RemoveChunk(superseded);
			if (cleanup.ok()) cleanup_chunks_.erase(superseded);
			else cleanup_chunks_.insert(superseded);
		}
	}
	pending_chunks_[chunk_index] = std::move(sha256);
	cleanup_chunks_.erase(pending_chunks_[chunk_index]);
	if (has_cached_delta_chunk_ && cached_delta_chunk_index_ == chunk_index) {
		has_cached_delta_chunk_ = false;
		cached_delta_chunk_index_ = 0;
		cached_delta_chunk_sha256_.clear();
		cached_delta_chunk_.clear();
	}
	dirty_chunks_.erase(dirty);
	return {};
}

std::uint32_t De25PagedAtaServer::HandleRequest(std::uint32_t op, std::uint32_t reserved, std::uint32_t lba)
{
	std::lock_guard<std::mutex> lock(state_mutex_);
	volatile unsigned char* const data = mapping_ + FesDe25AtaPagedDataOffset;
	if (reserved != 0 || lba >= total_sectors_) {
		if (op == FesDe25AtaPagedOpRead) ZeroShared(data, FesDe25AtaPagedSectorBytes);
		return FesDe25AtaPagedStatusOutOfRange;
	}

	const std::uint32_t chunk_index = lba / FesDe25AtaPagedChunkSectors;
	const std::uint32_t sector_offset = (lba % FesDe25AtaPagedChunkSectors) * FesDe25AtaPagedSectorBytes;

	if (op == FesDe25AtaPagedOpRead) {
		const auto dirty = dirty_chunks_.find(chunk_index);
		if (dirty != dirty_chunks_.end()) {
			CopyToShared(data, dirty->second.data() + sector_offset, FesDe25AtaPagedSectorBytes);
			return FesDe25AtaPagedStatusOk;
		}
		const auto pending = pending_chunks_.find(chunk_index);
		const auto committed = committed_chunks_.find(chunk_index);
		const std::string* delta_sha256 = pending != pending_chunks_.end() ? &pending->second :
			committed != committed_chunks_.end() ? &committed->second : nullptr;
		if (delta_sha256) {
			if (!has_cached_delta_chunk_ || cached_delta_chunk_index_ != chunk_index ||
				cached_delta_chunk_sha256_ != *delta_sha256) {
				std::vector<unsigned char> chunk;
				const Error error = delta_file_->ReadChunk({chunk_index, *delta_sha256}, &chunk);
				if (!error.ok()) {
					if (io_error_.ok()) io_error_ = error;
					ZeroShared(data, FesDe25AtaPagedSectorBytes);
					return FesDe25AtaPagedStatusIoError;
				}
				cached_delta_chunk_index_ = chunk_index;
				cached_delta_chunk_sha256_ = *delta_sha256;
				cached_delta_chunk_ = std::move(chunk);
				has_cached_delta_chunk_ = true;
			}
			CopyToShared(data, cached_delta_chunk_.data() + sector_offset, FesDe25AtaPagedSectorBytes);
			return FesDe25AtaPagedStatusOk;
		}
		unsigned char sector[FesDe25AtaPagedSectorBytes];
		const Error error = base_->Read(std::uint64_t(lba) * FesDe25AtaPagedSectorBytes, sector, sizeof(sector));
		if (!error.ok()) {
			if (io_error_.ok()) io_error_ = error;
			ZeroShared(data, FesDe25AtaPagedSectorBytes);
			return FesDe25AtaPagedStatusIoError;
		}
		CopyToShared(data, sector, sizeof(sector));
		return FesDe25AtaPagedStatusOk;
	}

	// WRITE: copy sector from shared window, then apply to copy-on-write 64 KiB chunk.
	unsigned char sector[FesDe25AtaPagedSectorBytes];
	CopyFromShared(sector, data, sizeof(sector));
	auto dirty = dirty_chunks_.find(chunk_index);
	if (dirty == dirty_chunks_.end()) {
		if (dirty_chunks_.size() >= kMaxResidentDirtyChunks) {
			const Error staged = StageDirtyChunkLocked(dirty_chunks_.begin()->first);
			if (!staged.ok()) {
				if (io_error_.ok()) io_error_ = staged;
				return FesDe25AtaPagedStatusIoError;
			}
		}
		std::vector<unsigned char> chunk;
		const Error error = LoadChunkLocked(chunk_index, &chunk);
		if (!error.ok()) {
			if (io_error_.ok()) io_error_ = error;
			return FesDe25AtaPagedStatusIoError;
		}
		dirty = dirty_chunks_.emplace(chunk_index, std::move(chunk)).first;
	}
	std::memcpy(dirty->second.data() + sector_offset, sector, sizeof(sector));
	return FesDe25AtaPagedStatusOk;
}

void De25PagedAtaServer::RunLoop()
{
	std::uint32_t last_seq = 0;
	unsigned idle_spins = 0;
	while (!stop_requested_.load(std::memory_order_acquire)) {
		const std::uint64_t request = LoadControlWord(mapping_, FesDe25AtaPagedRequestOffset);
		const std::uint32_t req_seq = static_cast<std::uint32_t>(request & 0xffffffffu);
		if (req_seq == 0 || req_seq == last_seq) {
			if (req_seq == 0) last_seq = 0;
			if (idle_spins < 200u) {
				++idle_spins;
				std::this_thread::yield();
			} else {
				std::this_thread::sleep_for(std::chrono::microseconds(100));
			}
			continue;
		}
		idle_spins = 0;
		last_seq = req_seq;
		const std::uint32_t op = static_cast<std::uint32_t>((request >> 32) & 1u);
		const std::uint32_t reserved = static_cast<std::uint32_t>((request >> 33) & 0x7u);
		const std::uint32_t lba = static_cast<std::uint32_t>(request >> 36);
		const std::uint32_t status = HandleRequest(op, reserved, lba);
		const std::uint64_t response =
			(static_cast<std::uint64_t>(status) << 32) | static_cast<std::uint64_t>(req_seq);
		FullMemoryBarrier();
		StoreControlWord(mapping_, FesDe25AtaPagedResponseOffset, response);
		FullMemoryBarrier();
	}
}

Error De25PagedAtaServer::FlushDirty(std::vector<AtaDeltaChunk>* changed)
{
	if (!changed) return {ErrorCode::save_failed, "missing dirty chunk output", "media_data"};
	changed->clear();
	std::lock_guard<std::mutex> lock(state_mutex_);
	if (!io_error_.ok()) return io_error_;
	if (!delta_file_) return {ErrorCode::save_failed, "paged ATA delta file is unavailable", "media_data"};
	std::map<std::uint32_t, std::string> hashes = pending_chunks_;
	for (const auto& entry : dirty_chunks_) {
		std::string sha256;
		const Error error = delta_file_->WriteChunk(entry.second.data(), entry.second.size(), &sha256);
		if (!error.ok()) return error;
		hashes[entry.first] = std::move(sha256);
	}
	for (const auto& entry : hashes) changed->push_back({entry.first, entry.second});
	return {};
}

void De25PagedAtaServer::CommitPublished(const AtaDiskDelta& published)
{
	std::lock_guard<std::mutex> lock(state_mutex_);
	committed_chunks_.clear();
	for (const auto& chunk : published.chunks)
		committed_chunks_[chunk.index] = chunk.sha256;
	pending_chunks_.clear();
	cleanup_chunks_.clear();
	dirty_chunks_.clear();
	has_cached_delta_chunk_ = false;
	cached_delta_chunk_index_ = 0;
	cached_delta_chunk_sha256_.clear();
	cached_delta_chunk_.clear();
}

Error De25PagedAtaServer::CheckError() const
{
	std::lock_guard<std::mutex> lock(state_mutex_);
	return io_error_;
}

Error De25PagedAtaServer::Stop()
{
	stop_requested_.store(true, std::memory_order_release);
	if (worker_.joinable()) worker_.join();
	Error result;
	if (window_) {
		if (mapping_) {
			window_->Unmap(mapping_, FesDe25AtaPagedWindowBytes);
			mapping_ = nullptr;
		}
		if (grant_ >= 0) {
			result = window_->Revoke(grant_);
			window_->Close(grant_);
			grant_ = -1;
		}
		window_ = nullptr;
	}
	{
		std::lock_guard<std::mutex> lock(state_mutex_);
		for (const auto& sha256 : cleanup_chunks_) {
			bool referenced = false;
			for (const auto& entry : pending_chunks_) {
				if (entry.second == sha256) {
					referenced = true;
					break;
				}
			}
			if (!referenced && delta_file_)
				(void)delta_file_->RemoveChunk(sha256);
		}
		committed_chunks_.clear();
		pending_chunks_.clear();
		cleanup_chunks_.clear();
		dirty_chunks_.clear();
		has_cached_delta_chunk_ = false;
		cached_delta_chunk_index_ = 0;
		cached_delta_chunk_sha256_.clear();
		cached_delta_chunk_.clear();
	}
	base_.reset();
	delta_file_ = nullptr;
	return result;
}

} } // namespace mister::native
