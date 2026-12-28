// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/generated/fes_pc386_net.hpp"

#include <array>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <functional>
#include <string>
#include <vector>

namespace mister {
namespace native {

using MacAddr = std::array<std::uint8_t, 6>;
using Ipv4Addr = std::array<std::uint8_t, 4>;

bool ValidatePc386NetConfig(const Pc386NetConfig& cfg, std::string* error_out = nullptr);
bool ParseNetHostPort(const std::string& input, std::uint16_t default_port,
	std::string* host, std::uint16_t* port);
bool ParseMacAddress(const std::string& input, MacAddr* out);
std::string FormatMacAddress(const MacAddr& mac);
MacAddr DefaultPc386NetMac(const std::string& seed = {});

struct Pc386NetStats {
	std::uint64_t tx_frames = 0;
	std::uint64_t rx_frames = 0;
	std::uint64_t tx_bytes = 0;
	std::uint64_t rx_bytes = 0;
	bool tx_overflow = false;
	bool rx_overflow = false;
	bool link_up = false;
	bool gen_acked = false;
	std::string state = "off";
};

// Pure lock-free protocol view over the 128 KiB fes.fabric.pc386-net DDR window.
// Performs zero OS syscalls.
class Pc386NetWindow {
public:
	static constexpr std::size_t kRequiredRegionBytes = generated::FesPc386NetWindowBytes;

	bool Init(std::uint8_t* window_base, std::size_t window_bytes,
		std::uint16_t gen, const MacAddr& mac, bool link_up);
	void Shutdown();
	bool Active() const { return active_ && base_ != nullptr; }

	void SetLinkUp(bool link_up);

	// Pops one complete Ethernet frame from TxRing if available.
	bool PollTxFrame(std::vector<std::uint8_t>* out,
		bool* tx_ovf_out = nullptr, bool* rx_ovf_out = nullptr, bool* gen_acked_out = nullptr);

	// Available slots in RxRing.
	std::size_t RxSpace() const;

	// Pushes one complete Ethernet frame (14..1518 bytes) into RxRing.
	bool PushRxFrame(const std::uint8_t* data, std::size_t len);

	Pc386NetStats Stats() const;

private:
	std::uint64_t ReadWord64(std::size_t byte_offset) const;
	void WriteWord64(std::size_t byte_offset, std::uint64_t value);
	void WriteHostCtl();

	std::uint8_t* base_ = nullptr;
	std::size_t bytes_ = 0;
	std::uint16_t gen_ = 0;
	MacAddr mac_{};
	bool active_ = false;
	bool link_up_ = false;
	bool gen_acked_ = false;
	bool last_tx_ovf_ = false;
	bool last_rx_ovf_ = false;
	std::uint32_t tx_consumed_ = 0;
	std::uint32_t rx_produced_ = 0;
	std::uint64_t total_tx_frames_ = 0;
	std::uint64_t total_rx_frames_ = 0;
	std::uint64_t total_tx_bytes_ = 0;
	std::uint64_t total_rx_bytes_ = 0;
};

// Detects, unwraps, and re-wraps Novell IPX frames across Ethernet II (0x8137),
// raw Novell 802.3 (FF FF), and IEEE 802.2 LLC (E0 E0 03), translating between
// the DOS guest MAC and the DOSBox IPXNET assigned 6-byte node address.
class IpxEthernetCodec {
public:
	enum class Encap {
		ethernet_ii,
		raw_802_3,
		llc_802_2,
	};

	Encap last_encap() const { return last_encap_; }

	// Unwraps an Ethernet frame containing IPX into a raw IPX packet (>= 30 bytes).
	// Rewrites src_node from guest_mac -> assigned_node when assigned_node is non-zero.
	bool Unwrap(const std::uint8_t* frame, std::size_t len,
		const MacAddr& guest_mac, const MacAddr& assigned_node,
		std::vector<std::uint8_t>* ipx_out);

	// Wraps a raw IPX packet (>= 30 bytes) into an Ethernet frame using last_encap_.
	// Rewrites dst_node from assigned_node -> guest_mac (preserving broadcast).
	bool Wrap(const std::uint8_t* ipx, std::size_t len,
		const MacAddr& guest_mac, const MacAddr& assigned_node,
		std::vector<std::uint8_t>* frame_out) const;

	static bool IsBroadcast(const MacAddr& mac);
	static bool IsZero(const MacAddr& mac);

private:
	Encap last_encap_ = Encap::ethernet_ii;
};

// Wire-compatible DOSBox IPXNET UDP hub/client state machine (zero sockets).
class DosboxIpxHub {
public:
	static constexpr std::size_t kMaxPeers = 16;
	static constexpr std::uint64_t kPeerTimeoutMs = 120000;
	static constexpr std::size_t kIpxHeaderBytes = 30;
	static constexpr std::uint16_t kRegSocket = 2;

	struct Endpoint {
		Ipv4Addr ip{};
		std::uint16_t port = 0; // host byte order
		bool operator==(const Endpoint& o) const { return ip == o.ip && port == o.port; }
	};

	struct Datagram {
		Endpoint to;
		std::vector<std::uint8_t> payload;
	};

	static MacAddr NodeFromEndpoint(const Endpoint& ep);
	static std::vector<std::uint8_t> BuildRegistrationRequest();
	static bool IsRegistrationPacket(const std::uint8_t* data, std::size_t len);
	static bool ParseRegistrationReply(const std::uint8_t* data, std::size_t len, MacAddr* assigned_node);

	// Registers or updates the local virtual guest node (for ipx_server mode).
	void SetLocalNode(const MacAddr& node);
	const MacAddr& LocalNode() const { return local_node_; }

	// Handles a UDP datagram received from a remote peer endpoint.
	// Emits outbound UDP datagrams and optionally an IPX packet for the local guest.
	void OnUdpDatagram(const Endpoint& from, const std::uint8_t* data, std::size_t len,
		std::uint64_t now_ms,
		std::vector<Datagram>* udp_out,
		std::vector<std::uint8_t>* local_ipx_out);

	// Handles an IPX packet emitted by the local guest on an ipx_server hub.
	void OnLocalIpx(const std::uint8_t* ipx, std::size_t len,
		std::uint64_t now_ms,
		std::vector<Datagram>* udp_out);

	void ExpirePeers(std::uint64_t now_ms);
	std::size_t PeerCount() const { return peers_.size(); }

private:
	struct Peer {
		Endpoint ep;
		MacAddr node{};
		std::uint64_t last_seen_ms = 0;
	};

	Peer* FindOrAddPeer(const Endpoint& ep, std::uint64_t now_ms);

	MacAddr local_node_{0x7F, 0x00, 0x00, 0x01, 0x00, 0x01};
	bool has_local_ = false;
	std::vector<Peer> peers_;
};

// Pure user-mode Ethernet + ARP + DHCP + IPv4 + ICMP + UDP/TCP NAT stack.
// Outbound host socket I/O is abstracted via Callbacks so all protocol logic
// is unit-testable without real sockets.
class UserNetStack {
public:
	static constexpr Ipv4Addr kGatewayIp{10, 0, 2, 2};
	static constexpr Ipv4Addr kDnsIp{10, 0, 2, 3};
	static constexpr Ipv4Addr kGuestIp{10, 0, 2, 15};
	static constexpr Ipv4Addr kNetmask{255, 255, 255, 0};
	static constexpr MacAddr kGatewayMac{0x02, 0xFE, 0x53, 0x00, 0x00, 0x02};

	struct TcpKey {
		Ipv4Addr dst_ip{};
		std::uint16_t src_port = 0;
		std::uint16_t dst_port = 0;
		bool operator==(const TcpKey& o) const {
			return dst_ip == o.dst_ip && src_port == o.src_port && dst_port == o.dst_port;
		}
	};

	struct Callbacks {
		std::function<void(const std::vector<std::uint8_t>& frame)> emit_frame;
		std::function<void(const Ipv4Addr& dst_ip, std::uint16_t src_port, std::uint16_t dst_port,
			const std::uint8_t* payload, std::size_t len)> on_udp_tx;
		std::function<void(std::uint16_t src_port, const std::uint8_t* payload, std::size_t len)> on_dns_query;
		std::function<void(const Ipv4Addr& dst_ip, std::uint16_t id, std::uint16_t seq,
			const std::uint8_t* payload, std::size_t len)> on_icmp_echo;
		std::function<void(const TcpKey& key)> on_tcp_syn;
		std::function<std::size_t(const TcpKey& key, const std::uint8_t* data,
			std::size_t len, std::uint16_t* new_window)> on_tcp_data;
		std::function<void(const TcpKey& key)> on_tcp_fin;
		std::function<void(const TcpKey& key)> on_tcp_rst;
	};

	static constexpr std::size_t kMaxToGuestBytes = 65536u;
	static constexpr std::uint64_t kTcpRtoMs = 250u;
	static constexpr std::uint64_t kTcpZeroWinProbeMs = 500u;

	UserNetStack(const MacAddr& guest_mac, Callbacks cb);

	void OnGuestFrame(const std::uint8_t* frame, std::size_t len, std::uint64_t now_ms = 0);

	// Host-side injectors building valid Ethernet/IPv4 frames back to the guest.
	void InjectUdpRx(const Ipv4Addr& src_ip, std::uint16_t src_port, std::uint16_t dst_port,
		const std::uint8_t* payload, std::size_t len);
	void InjectDnsReply(std::uint16_t dst_port, const std::uint8_t* payload, std::size_t len);
	void InjectIcmpEchoReply(const Ipv4Addr& src_ip, std::uint16_t id, std::uint16_t seq,
		const std::uint8_t* payload, std::size_t len);
	void InjectTcpSynAck(const TcpKey& key, std::uint64_t now_ms = 0);
	std::size_t InjectTcpData(const TcpKey& key, const std::uint8_t* data, std::size_t len,
		std::uint64_t now_ms = 0);
	void InjectTcpFin(const TcpKey& key, std::uint64_t now_ms = 0);
	void InjectTcpRst(const TcpKey& key);
	void UpdateTcpLocalWindow(const TcpKey& key, std::uint16_t new_window);
	std::size_t TcpInboundSpace(const TcpKey& key) const;
	bool TcpHasPendingInbound(const TcpKey& key) const;
	void TickTcp(std::uint64_t now_ms, std::size_t rx_frame_budget);

	static std::uint16_t InternetChecksum(const std::uint8_t* data, std::size_t len,
		std::uint32_t initial = 0);

private:
	struct TcpConn {
		TcpKey key;
		std::uint32_t guest_next_seq = 0;
		std::uint32_t host_una = 0;
		std::uint32_t host_next_seq = 0;
		std::uint32_t host_max_seq = 0;
		std::uint16_t guest_rwnd = 0;
		std::uint16_t local_rwnd = 65535u;
		bool syn_acked = false;
		bool host_fin_queued = false;
		bool host_fin_sent = false;
		bool host_fin_acked = false;
		std::uint8_t dup_acks = 0;
		bool zero_win_probing = false;
		std::uint64_t last_tx_ms = 0;
		std::uint64_t last_zero_win_probe_ms = 0;
		std::deque<std::uint8_t> to_guest;
	};

	TcpConn* FindTcp(const TcpKey& key);
	const TcpConn* FindTcp(const TcpKey& key) const;
	void RemoveTcp(const TcpKey& key);
	void HandleArp(const std::uint8_t* pkt, std::size_t len);
	void HandleIpv4(const std::uint8_t* pkt, std::size_t len, std::uint64_t now_ms);
	void HandleIcmp(const Ipv4Addr& src, const Ipv4Addr& dst, const std::uint8_t* pkt, std::size_t len);
	void HandleUdp(const Ipv4Addr& src, const Ipv4Addr& dst, const std::uint8_t* pkt, std::size_t len);
	void HandleTcp(const Ipv4Addr& src, const Ipv4Addr& dst, const std::uint8_t* pkt, std::size_t len,
		std::uint64_t now_ms);
	void HandleDhcp(const std::uint8_t* payload, std::size_t len);

	void EmitIpv4(const Ipv4Addr& src, const Ipv4Addr& dst, std::uint8_t proto,
		const std::uint8_t* l4, std::size_t l4_len, bool broadcast = false);
	void EmitTcpSegment(const TcpKey& key, std::uint32_t seq, std::uint32_t ack,
		std::uint8_t flags, std::uint16_t window, const std::uint8_t* data, std::size_t len);

	MacAddr guest_mac_{};
	Callbacks cb_;
	std::uint16_t ip_id_ = 1;
	std::uint32_t tcp_isn_ = 0x10203040u;
	std::vector<TcpConn> tcp_conns_;
};

} // namespace native
} // namespace mister
