// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/linux/menu_window.hpp"
#include "native/pc386_net.hpp"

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

// Runs Pc386NetWindow over the persistent non-cacheable RW window grant
// [0x025A0000, 0x025C0000) with user-mode NAT, DOSBox-compatible IPX-over-UDP
// client/server, or raw L2 UDP bridge on a dedicated worker thread.
class Pc386NetService {
public:
	Pc386NetService() = default;
	~Pc386NetService();
	Pc386NetService(const Pc386NetService&) = delete;
	Pc386NetService& operator=(const Pc386NetService&) = delete;

	Error Start(DiskWindow* disk_window, const Pc386NetConfig& config);
	void Stop();

	bool Running() const;
	std::uint16_t BoundListenPort() const;
	Pc386NetStats Stats() const;

private:
	struct ResolveState {
		std::mutex mu;
		bool done = false;
		bool cancelled = false;
		bool ok = false;
		Ipv4Addr ip{};
		std::uint16_t port = 0;
	};

	struct UdpFlow {
		int fd = -1;
		Ipv4Addr dst_ip{};
		std::uint16_t src_port = 0;
		std::uint16_t dst_port = 0;
		bool is_dns = false;
		std::uint64_t last_active_ms = 0;
	};

	struct TcpFlow {
		int fd = -1;
		UserNetStack::TcpKey key;
		bool connecting = false;
		bool syn_acked = false;
		bool guest_fin_pending = false;
		bool guest_fin_sent = false;
		bool remote_eof = false;
		std::deque<std::uint8_t> tx_buf;
		std::uint64_t last_active_ms = 0;
	};

	struct IcmpFlow {
		int fd = -1;
		Ipv4Addr dst_ip{};
		std::uint16_t guest_id = 0;
		std::uint16_t seq = 0;
		std::uint64_t last_active_ms = 0;
	};

	void WorkerMain();
	void CloseAllSockets();
	void BeginResolve(const std::string& host, std::uint16_t port);
	void QueueGuestRx(std::vector<std::uint8_t> frame);
	void FlushGuestRx();
	void HandleGuestTx(const std::vector<std::uint8_t>& frame, std::uint64_t now_ms);
	void HandleNatUdpTx(const Ipv4Addr& dst_ip, std::uint16_t src_port,
		std::uint16_t dst_port, const std::uint8_t* payload, std::size_t len,
		bool is_dns, std::uint64_t now_ms);
	void HandleNatTcpSyn(const UserNetStack::TcpKey& key, std::uint64_t now_ms);
	std::size_t HandleNatTcpData(const UserNetStack::TcpKey& key, const std::uint8_t* data,
		std::size_t len, std::uint16_t* new_window, std::uint64_t now_ms);
	void HandleNatTcpFin(const UserNetStack::TcpKey& key);
	void HandleNatTcpRst(const UserNetStack::TcpKey& key);
	void HandleNatIcmpEcho(const Ipv4Addr& dst_ip, std::uint16_t id, std::uint16_t seq,
		const std::uint8_t* payload, std::size_t len, std::uint64_t now_ms);
	void ReapExpiredFlows(std::uint64_t now_ms);
	void SendUdpTo(int fd, const DosboxIpxHub::Endpoint& to,
		const std::uint8_t* data, std::size_t len);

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

	Pc386NetConfig config_;
	MacAddr guest_mac_{};
	Ipv4Addr dns_server_{1, 1, 1, 1};
	Pc386NetWindow window_;

	// Mode state
	int udp_fd_ = -1;
	bool has_remote_ep_ = false;
	DosboxIpxHub::Endpoint remote_ep_{};
	bool ipx_registered_ = false;
	MacAddr ipx_assigned_node_{};
	std::uint64_t next_ipx_reg_ms_ = 0;
	std::shared_ptr<ResolveState> resolve_state_;

	IpxEthernetCodec ipx_codec_;
	DosboxIpxHub ipx_hub_;
	std::unique_ptr<UserNetStack> nat_stack_;

	std::vector<UdpFlow> udp_flows_;
	std::vector<TcpFlow> tcp_flows_;
	std::vector<IcmpFlow> icmp_flows_;
	std::deque<std::vector<std::uint8_t>> guest_rx_queue_;

	Pc386NetStats cached_stats_;
	std::thread worker_;
};

} // namespace native
} // namespace mister
