// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once
#include "libmister-runtime/runtime.h"
#include "native/ata_disk.hpp"
#include "native/linux/menu_window.hpp"
#include <atomic>
#include <cstdint>
#include <list>
#include <map>
#include <memory>
#include <mutex>
#include <set>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

namespace mister { namespace native {

// Demand-paged ATA sector service for fes.fabric.de25-ata-paged 1.0.
//
// Maps the 8 KiB shared control + sector buffer at FesDe25AtaPagedWindowOffset
// in the DE25 HPS DDR window and services single-sector READ/WRITE RPCs from
// the FPGA against an AtaBaseImage plus a bounded copy-on-write 64 KiB chunk
// overlay backed by uncommitted AtaDeltaFile chunks.
//
// Thread-safety and shutdown ordering:
//   1. FlushDirty() is called only after the core acknowledges Freeze (so no
//      guest disk writes are in flight); the worker thread remains running
//      while Freeze runs so any in-flight RPC completes cleanly.
//   2. Dirty chunks spilled during execution remain uncommitted until
//      FlushDirty() combines them with resident dirty chunks.
//   3. CommitPublished() updates the committed chunk index and clears flushed
//      dirty chunks after AtaDeltaFile::Publish succeeds.
//   4. Stop() joins the worker thread and unmaps, revokes and closes the 8 KiB
//      window grant; it must run after execution hold and before
//      De25HpsWindow::ReleaseAfterQuiesce().
class De25PagedAtaServer final {
public:
	De25PagedAtaServer() = default;
	~De25PagedAtaServer();
	De25PagedAtaServer(const De25PagedAtaServer&) = delete;
	De25PagedAtaServer& operator=(const De25PagedAtaServer&) = delete;

	// Binds the opened base image to its media identity (AtaBaseImage::Verify)
	// before mapping the shared window or serving disk requests.
	Error Start(MenuWindowOperations& window, std::unique_ptr<AtaBaseImage> base,
		AtaDeltaFile* delta_file, const AtaDiskDelta& initial_delta, std::uint64_t base_size,
		const std::string& base_sha256);

	// Returns every uncommitted dirty 64 KiB chunk, writing resident chunks as
	// content-addressed files and combining them with chunks spilled during
	// execution. Keeps the overlay until CommitPublished() so a failed publish
	// can safely resume and retry.
	Error FlushDirty(std::vector<AtaDeltaChunk>* changed);

	// Updates committed chunk metadata and releases the dirty overlay after
	// AtaDeltaFile::Publish() succeeds.
	void CommitPublished(const AtaDiskDelta& published);

	// Returns any I/O error latched by the background worker while serving RPCs.
	Error CheckError() const;

	// Idempotently stops the background worker and revokes/closes the 8 KiB
	// shared window range.
	Error Stop();

private:
	void RunLoop();
	std::uint32_t HandleRequest(std::uint32_t op, std::uint32_t reserved, std::uint32_t lba);
	// A base image chunk from the read cache, filled with a checked copy.
	Error BaseChunkLocked(std::uint32_t chunk_index, const std::vector<unsigned char>** out);
	Error LoadChunkLocked(std::uint32_t chunk_index, std::vector<unsigned char>* out);
	Error StageDirtyChunkLocked(std::uint32_t chunk_index);

	MenuWindowOperations* window_ = nullptr;
	std::unique_ptr<AtaBaseImage> base_;
	AtaDeltaFile* delta_file_ = nullptr;
	std::uint64_t base_size_ = 0;
	std::uint32_t total_sectors_ = 0;
	int grant_ = -1;
	unsigned char* mapping_ = nullptr;

	std::atomic<bool> stop_requested_{false};
	std::thread worker_;

	mutable std::mutex state_mutex_;
	std::unordered_map<std::uint32_t, std::string> committed_chunks_;
	std::map<std::uint32_t, std::string> pending_chunks_;
	std::set<std::string> cleanup_chunks_;
	std::map<std::uint32_t, std::vector<unsigned char>> dirty_chunks_;
	struct BaseChunk {
		std::uint32_t index = 0;
		std::vector<unsigned char> bytes;
	};
	std::list<BaseChunk> base_chunks_;  // most recently used first
	bool has_cached_delta_chunk_ = false;
	std::uint32_t cached_delta_chunk_index_ = 0;
	std::string cached_delta_chunk_sha256_;
	std::vector<unsigned char> cached_delta_chunk_;
	Error io_error_;
};

} } // namespace mister::native
