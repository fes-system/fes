// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/linux/menu_window.hpp"
#include "native/pc386_serial.hpp"

#include <condition_variable>
#include <cstdint>
#include <deque>
#include <memory>
#include <mutex>
#include <sys/socket.h>
#include <thread>
#include <vector>

namespace mister {
namespace native {

// Runs Pc386SerialWindow over the persistent non-cacheable RW window grant
// [0x02580000, 0x02590000) with either a virtual Hayes AT modem or raw TCP
// null-modem transport on a dedicated worker thread.
class Pc386SerialService {
public:
	Pc386SerialService() = default;
	~Pc386SerialService();
	Pc386SerialService(const Pc386SerialService&) = delete;
	Pc386SerialService& operator=(const Pc386SerialService&) = delete;

	Error Start(DiskWindow* disk_window, const Pc386SerialConfig& config);
	void Stop();

	bool Running() const;
	std::uint16_t BoundListenPort() const;
	Pc386SerialStats Stats() const;

private:
	struct ResolveEntry {
		int family = 0;
		int socktype = 0;
		int protocol = 0;
		struct sockaddr_storage addr;
		socklen_t len = 0;
	};
	struct ResolveState {
		std::mutex mu;
		bool done = false;
		bool cancelled = false;
		std::vector<ResolveEntry> entries;
	};

	void WorkerMain();
	void ClosePeer();
	void CloseListen();
	bool StartListener(std::uint16_t port, std::uint16_t* bound_port, std::string* err_out);
	bool ConnectNextEntry(std::uint64_t deadline_ms);
	bool ConnectResolvedEntries(std::vector<ResolveEntry> entries, std::uint64_t deadline_ms);
	bool BeginConnect(const std::string& host, std::uint16_t port, std::uint64_t now_ms);
	void QueuePeerTx(const std::uint8_t* data, std::size_t len);
	void QueueGuestRx(const std::uint8_t* data, std::size_t len);
	void FlushPeerTx();
	void FlushGuestRx();
	void ApplyModemActions(const HayesModem::Actions& actions, std::uint64_t now_ms);
	void UpdateModemLines();

	mutable std::mutex mutex_;
	std::condition_variable cv_;
	DiskWindow* disk_window_ = nullptr;
	int grant_fd_ = -1;
	void* mapped_ = nullptr;
	std::size_t mapped_bytes_ = 0;
	bool running_ = false;
	bool stop_requested_ = false;
	std::uint16_t next_gen_ = 1;
	std::uint16_t bound_listen_port_ = 0;

	Pc386SerialConfig config_;
	Pc386SerialWindow window_;
	HayesModem modem_;

	int listen_fd_ = -1;
	int peer_fd_ = -1;
	int pending_fd_ = -1;
	bool pending_has_rx_data_ = false;
	bool connecting_ = false;
	bool resolving_ = false;
	std::shared_ptr<ResolveState> resolve_state_;
	std::vector<ResolveEntry> pending_entries_;
	std::size_t pending_entry_idx_ = 0;
	std::uint64_t connect_deadline_ms_ = 0;
	std::uint64_t next_reconnect_ms_ = 0;
	std::string client_host_;
	std::uint16_t client_port_ = 0;
	bool have_dtr_ = false;
	bool last_dtr_ = false;

	std::deque<std::uint8_t> peer_tx_buf_;
	std::deque<std::uint8_t> guest_rx_buf_;
	std::vector<std::uint8_t> scratch_;

	Pc386SerialStats cached_stats_;
	std::thread worker_;
};

} // namespace native
} // namespace mister
