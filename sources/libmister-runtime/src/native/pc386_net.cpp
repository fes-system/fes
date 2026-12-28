// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_net.hpp"

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cstdio>
#include <cstring>

namespace mister {
namespace native {

namespace {

constexpr std::size_t kEthHdrBytes = 14;
constexpr std::size_t kMinEthFrame = 60;
constexpr std::size_t kMaxEthFrame = generated::FesPc386NetMaxFrameBytes;
constexpr std::size_t kRingSlots = generated::FesPc386NetTxRingSlots;
constexpr std::size_t kSlotBytes = generated::FesPc386NetTxRingSlotBytes;

std::uint16_t ReadBe16(const std::uint8_t* p)
{
	return static_cast<std::uint16_t>((std::uint16_t(p[0]) << 8) | p[1]);
}

std::uint32_t ReadBe32(const std::uint8_t* p)
{
	return (std::uint32_t(p[0]) << 24) | (std::uint32_t(p[1]) << 16) |
	       (std::uint32_t(p[2]) << 8) | std::uint32_t(p[3]);
}

void WriteBe16(std::uint8_t* p, std::uint16_t v)
{
	p[0] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
	p[1] = static_cast<std::uint8_t>(v & 0xFFu);
}

void WriteBe32(std::uint8_t* p, std::uint32_t v)
{
	p[0] = static_cast<std::uint8_t>((v >> 24) & 0xFFu);
	p[1] = static_cast<std::uint8_t>((v >> 16) & 0xFFu);
	p[2] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
	p[3] = static_cast<std::uint8_t>(v & 0xFFu);
}

std::uint16_t PseudoHeaderSum(const Ipv4Addr& src, const Ipv4Addr& dst,
	std::uint8_t proto, std::size_t l4_len)
{
	std::uint32_t sum = 0;
	sum += (std::uint32_t(src[0]) << 8) | src[1];
	sum += (std::uint32_t(src[2]) << 8) | src[3];
	sum += (std::uint32_t(dst[0]) << 8) | dst[1];
	sum += (std::uint32_t(dst[2]) << 8) | dst[3];
	sum += proto;
	sum += static_cast<std::uint32_t>(l4_len);
	return static_cast<std::uint16_t>((sum & 0xFFFFu) + (sum >> 16));
}

int HexDigit(char c)
{
	if (c >= '0' && c <= '9') return c - '0';
	if (c >= 'a' && c <= 'f') return 10 + (c - 'a');
	if (c >= 'A' && c <= 'F') return 10 + (c - 'A');
	return -1;
}

} // namespace

// ============================================================================
// Validation & address helpers
// ============================================================================

bool ParseNetHostPort(const std::string& input, std::uint16_t default_port,
	std::string* host, std::uint16_t* port)
{
	if (input.empty()) return false;
	for (unsigned char ch : input) {
		if (ch <= 0x20 || ch >= 0x7f) return false;
	}
	std::string h, pstr;
	if (input.front() == '[') {
		const auto close = input.find(']');
		if (close == std::string::npos || close <= 1) return false;
		h = input.substr(1, close - 1);
		if (h.find('[') != std::string::npos || h.find(']') != std::string::npos) return false;
		if (close + 1 < input.size()) {
			if (input[close + 1] != ':' || close + 2 >= input.size()) return false;
			pstr = input.substr(close + 2);
		}
	} else {
		const auto colon = input.rfind(':');
		if (colon == std::string::npos) {
			h = input;
		} else {
			if (input.find(':') != colon || colon == 0 || colon + 1 >= input.size()) return false;
			h = input.substr(0, colon);
			pstr = input.substr(colon + 1);
		}
	}
	if (h.empty()) return false;
	std::uint32_t parsed_port = default_port;
	if (!pstr.empty()) {
		if (pstr.size() > 5 || (pstr.size() > 1 && pstr[0] == '0')) return false;
		parsed_port = 0;
		for (char c : pstr) {
			if (c < '0' || c > '9') return false;
			parsed_port = parsed_port * 10u + static_cast<std::uint32_t>(c - '0');
		}
		if (parsed_port < 1 || parsed_port > 65535) return false;
	}
	if (parsed_port < 1 || parsed_port > 65535) return false;
	if (host) *host = h;
	if (port) *port = static_cast<std::uint16_t>(parsed_port);
	return true;
}

bool ParseMacAddress(const std::string& input, MacAddr* out)
{
	if (input.size() != 17) return false;
	MacAddr mac{};
	for (int i = 0; i < 6; ++i) {
		const int hi = HexDigit(input[i * 3]);
		const int lo = HexDigit(input[i * 3 + 1]);
		if (hi < 0 || lo < 0) return false;
		if (i < 5 && input[i * 3 + 2] != ':') return false;
		mac[i] = static_cast<std::uint8_t>((hi << 4) | lo);
	}
	// Must be unicast and non-zero.
	if ((mac[0] & 0x01u) != 0) return false;
	bool nonzero = false;
	for (auto b : mac) nonzero = nonzero || (b != 0);
	if (!nonzero) return false;
	if (out) *out = mac;
	return true;
}

std::string FormatMacAddress(const MacAddr& mac)
{
	char buf[18];
	std::snprintf(buf, sizeof(buf), "%02x:%02x:%02x:%02x:%02x:%02x",
		mac[0], mac[1], mac[2], mac[3], mac[4], mac[5]);
	return buf;
}

MacAddr DefaultPc386NetMac(const std::string& seed)
{
	std::uint32_t h = 0x811C9DC5u;
	for (unsigned char c : seed) {
		h ^= c;
		h *= 0x01000193u;
	}
	return MacAddr{
		0x02, 0xFE, 0x53,
		static_cast<std::uint8_t>((h >> 16) & 0xFFu),
		static_cast<std::uint8_t>((h >> 8) & 0xFFu),
		static_cast<std::uint8_t>((h & 0xFFu) == 0 ? 0x15u : (h & 0xFFu)),
	};
}

bool ValidatePc386NetConfig(const Pc386NetConfig& cfg, std::string* error_out)
{
	const auto fail = [&](const std::string& msg) {
		if (error_out) *error_out = msg;
		return false;
	};
	if (!cfg.mac.empty() && !ParseMacAddress(cfg.mac, nullptr)) {
		return fail("net mac must be a valid unicast xx:xx:xx:xx:xx:xx address");
	}
	if (cfg.mode.empty() || cfg.mode == "off") {
		if (!cfg.remote.empty() || cfg.listen_port != 0 || !cfg.mac.empty()) {
			return fail("net mode 'off' cannot set remote, listen_port, or mac");
		}
		return true;
	}
	if (cfg.mode == "nat") {
		if (!cfg.remote.empty() || cfg.listen_port != 0) {
			return fail("net mode 'nat' cannot set remote or listen_port");
		}
		return true;
	}
	if (cfg.mode == "ipx_client") {
		if (cfg.listen_port != 0) {
			return fail("net mode 'ipx_client' cannot set listen_port");
		}
		if (!ParseNetHostPort(cfg.remote, 0, nullptr, nullptr)) {
			return fail("net mode 'ipx_client' requires valid remote host:port");
		}
		return true;
	}
	if (cfg.mode == "ipx_server") {
		if (!cfg.remote.empty()) {
			return fail("net mode 'ipx_server' cannot set remote");
		}
		if (cfg.listen_port == 0) {
			return fail("net mode 'ipx_server' requires listen_port >= 1");
		}
		return true;
	}
	if (cfg.mode == "udp_l2") {
		if (cfg.listen_port == 0) {
			return fail("net mode 'udp_l2' requires listen_port >= 1");
		}
		if (!ParseNetHostPort(cfg.remote, 0, nullptr, nullptr)) {
			return fail("net mode 'udp_l2' requires valid remote host:port");
		}
		return true;
	}
	return fail("net mode must be one of: off, nat, ipx_client, ipx_server, udp_l2");
}

// ============================================================================
// Pc386NetWindow
// ============================================================================

std::uint64_t Pc386NetWindow::ReadWord64(std::size_t byte_offset) const
{
	const volatile std::uint64_t* ptr =
		reinterpret_cast<const volatile std::uint64_t*>(base_ + byte_offset);
	return *ptr;
}

void Pc386NetWindow::WriteWord64(std::size_t byte_offset, std::uint64_t value)
{
	volatile std::uint64_t* ptr =
		reinterpret_cast<volatile std::uint64_t*>(base_ + byte_offset);
	*ptr = value;
}

void Pc386NetWindow::WriteHostCtl()
{
	std::uint64_t ctl = static_cast<std::uint64_t>(generated::FesPc386NetMagic) |
	                    (static_cast<std::uint64_t>(gen_) << 32);
	if (active_) ctl |= (std::uint64_t(generated::FesPc386NetHostCtlEnableBit) << 48);
	if (link_up_) ctl |= (std::uint64_t(generated::FesPc386NetHostCtlLinkUpBit) << 48);
	WriteWord64(generated::FesPc386NetHostCtlOffset, ctl);
}

bool Pc386NetWindow::Init(std::uint8_t* window_base, std::size_t window_bytes,
	std::uint16_t gen, const MacAddr& mac, bool link_up)
{
	if (!window_base || window_bytes < kRequiredRegionBytes || gen == 0) {
		return false;
	}
	base_ = window_base;
	bytes_ = window_bytes;
	gen_ = gen;
	mac_ = mac;
	link_up_ = link_up;
	active_ = true;
	gen_acked_ = false;
	last_tx_ovf_ = false;
	last_rx_ovf_ = false;
	tx_consumed_ = 0;
	rx_produced_ = 0;
	total_tx_frames_ = 0;
	total_rx_frames_ = 0;
	total_tx_bytes_ = 0;
	total_rx_bytes_ = 0;

	std::uint64_t mac_word = static_cast<std::uint64_t>(gen_) << 48;
	for (int i = 0; i < 6; ++i) {
		mac_word |= static_cast<std::uint64_t>(mac_[i]) << (8 * i);
	}
	WriteWord64(generated::FesPc386NetHostMacOffset, mac_word);
	WriteWord64(generated::FesPc386NetHostTxConsumedOffset, static_cast<std::uint64_t>(gen_) << 32);
	WriteWord64(generated::FesPc386NetHostRxProducedOffset, static_cast<std::uint64_t>(gen_) << 32);
	std::atomic_thread_fence(std::memory_order_release);
	WriteHostCtl();
	return true;
}

void Pc386NetWindow::Shutdown()
{
	if (base_ && active_) {
		active_ = false;
		link_up_ = false;
		std::atomic_thread_fence(std::memory_order_release);
		WriteWord64(generated::FesPc386NetHostCtlOffset, 0);
	}
	base_ = nullptr;
	bytes_ = 0;
	active_ = false;
}

void Pc386NetWindow::SetLinkUp(bool link_up)
{
	link_up_ = link_up;
	if (base_ && active_) {
		std::atomic_thread_fence(std::memory_order_release);
		WriteHostCtl();
	}
}

bool Pc386NetWindow::PollTxFrame(std::vector<std::uint8_t>* out,
	bool* tx_ovf_out, bool* rx_ovf_out, bool* gen_acked_out)
{
	if (!Active()) return false;
	const std::uint64_t word = ReadWord64(generated::FesPc386NetCoreTxProducedOffset);
	std::atomic_thread_fence(std::memory_order_acquire);
	const std::uint16_t seen_gen = static_cast<std::uint16_t>((word >> 32) & 0xFFFFu);
	if (seen_gen != gen_) {
		if (gen_acked_out) *gen_acked_out = false;
		return false;
	}
	gen_acked_ = true;
	const std::uint32_t tx_produced = static_cast<std::uint32_t>(word & 0xFFFFFFFFu);
	last_tx_ovf_ = ((word >> 48) & generated::FesPc386NetCoreTxProducedTxOverflowBit) != 0;
	last_rx_ovf_ = ((word >> 48) & generated::FesPc386NetCoreTxProducedRxOverflowBit) != 0;
	if (tx_ovf_out) *tx_ovf_out = last_tx_ovf_;
	if (rx_ovf_out) *rx_ovf_out = last_rx_ovf_;
	if (gen_acked_out) *gen_acked_out = true;

	if (tx_consumed_ == tx_produced) return false;
	const std::size_t slot = tx_consumed_ % kRingSlots;
	const std::size_t slot_off = generated::FesPc386NetTxRingOffset + slot * kSlotBytes;
	const std::uint64_t hdr = ReadWord64(slot_off);
	const std::uint16_t len = static_cast<std::uint16_t>(hdr & 0xFFFFu);
	const std::uint32_t seq = static_cast<std::uint32_t>(hdr >> 32);
	if (seq != tx_consumed_ || len < generated::FesPc386NetMinFrameBytes || len > kMaxEthFrame) {
		return false;
	}
	if (out) {
		out->resize(len);
		const std::size_t beats = (len + 7u) / 8u;
		for (std::size_t b = 0; b < beats; ++b) {
			const std::uint64_t beat = ReadWord64(slot_off + 8u + b * 8u);
			for (std::size_t j = 0; j < 8u && b * 8u + j < len; ++j) {
				(*out)[b * 8u + j] = static_cast<std::uint8_t>((beat >> (8u * j)) & 0xFFu);
			}
		}
	}
	++tx_consumed_;
	++total_tx_frames_;
	total_tx_bytes_ += len;
	std::atomic_thread_fence(std::memory_order_release);
	WriteWord64(generated::FesPc386NetHostTxConsumedOffset,
		static_cast<std::uint64_t>(tx_consumed_) | (static_cast<std::uint64_t>(gen_) << 32));
	return true;
}

std::size_t Pc386NetWindow::RxSpace() const
{
	if (!Active()) return 0;
	const std::uint64_t word = ReadWord64(generated::FesPc386NetCoreRxConsumedOffset);
	std::atomic_thread_fence(std::memory_order_acquire);
	const std::uint16_t seen_gen = static_cast<std::uint16_t>((word >> 32) & 0xFFFFu);
	const std::uint32_t consumed = (seen_gen == gen_) ? static_cast<std::uint32_t>(word & 0xFFFFFFFFu) : 0u;
	const std::uint32_t used = rx_produced_ - consumed;
	return (used >= kRingSlots) ? 0 : (kRingSlots - used);
}

bool Pc386NetWindow::PushRxFrame(const std::uint8_t* data, std::size_t len)
{
	if (!Active() || !data || len < generated::FesPc386NetMinFrameBytes || len > kMaxEthFrame) {
		return false;
	}
	if (RxSpace() == 0) return false;
	const std::size_t slot = rx_produced_ % kRingSlots;
	const std::size_t slot_off = generated::FesPc386NetRxRingOffset + slot * kSlotBytes;
	const std::size_t beats = (len + 7u) / 8u;
	for (std::size_t b = 0; b < beats; ++b) {
		std::uint64_t beat = 0;
		for (std::size_t j = 0; j < 8u && b * 8u + j < len; ++j) {
			beat |= static_cast<std::uint64_t>(data[b * 8u + j]) << (8u * j);
		}
		WriteWord64(slot_off + 8u + b * 8u, beat);
	}
	WriteWord64(slot_off, static_cast<std::uint64_t>(len) | (static_cast<std::uint64_t>(rx_produced_) << 32));
	++rx_produced_;
	++total_rx_frames_;
	total_rx_bytes_ += len;
	std::atomic_thread_fence(std::memory_order_release);
	WriteWord64(generated::FesPc386NetHostRxProducedOffset,
		static_cast<std::uint64_t>(rx_produced_) | (static_cast<std::uint64_t>(gen_) << 32));
	return true;
}

Pc386NetStats Pc386NetWindow::Stats() const
{
	Pc386NetStats s;
	s.tx_frames = total_tx_frames_;
	s.rx_frames = total_rx_frames_;
	s.tx_bytes = total_tx_bytes_;
	s.rx_bytes = total_rx_bytes_;
	s.tx_overflow = last_tx_ovf_;
	s.rx_overflow = last_rx_ovf_;
	s.link_up = link_up_;
	s.gen_acked = gen_acked_;
	s.state = active_ ? (link_up_ ? "up" : "down") : "off";
	return s;
}

// ============================================================================
// IpxEthernetCodec
// ============================================================================

bool IpxEthernetCodec::IsBroadcast(const MacAddr& mac)
{
	return std::all_of(mac.begin(), mac.end(), [](std::uint8_t b) { return b == 0xFFu; });
}

bool IpxEthernetCodec::IsZero(const MacAddr& mac)
{
	return std::all_of(mac.begin(), mac.end(), [](std::uint8_t b) { return b == 0x00u; });
}

bool IpxEthernetCodec::Unwrap(const std::uint8_t* frame, std::size_t len,
	const MacAddr& guest_mac, const MacAddr& assigned_node,
	std::vector<std::uint8_t>* ipx_out)
{
	if (!frame || !ipx_out || len < kEthHdrBytes + 30) return false;
	const std::uint16_t type_or_len = ReadBe16(frame + 12);
	std::size_t offset = 0;
	if (type_or_len == 0x8137u) {
		last_encap_ = Encap::ethernet_ii;
		offset = 14;
	} else if (type_or_len <= 1500u && len >= 14u + 30u) {
		if (frame[14] == 0xFFu && frame[15] == 0xFFu) {
			last_encap_ = Encap::raw_802_3;
			offset = 14;
		} else if (len >= 17u + 30u && frame[14] == 0xE0u && frame[15] == 0xE0u && frame[16] == 0x03u) {
			last_encap_ = Encap::llc_802_2;
			offset = 17;
		} else {
			return false;
		}
	} else {
		return false;
	}
	const std::uint16_t ipx_len = ReadBe16(frame + offset + 2);
	if (ipx_len < 30u || offset + ipx_len > len) return false;
	ipx_out->assign(frame + offset, frame + offset + ipx_len);
	if (!IsZero(assigned_node)) {
		MacAddr src_node{};
		std::memcpy(src_node.data(), ipx_out->data() + 22, 6);
		if (src_node == guest_mac || IsZero(src_node)) {
			std::memcpy(ipx_out->data() + 22, assigned_node.data(), 6);
		}
	}
	return true;
}

bool IpxEthernetCodec::Wrap(const std::uint8_t* ipx, std::size_t len,
	const MacAddr& guest_mac, const MacAddr& assigned_node,
	std::vector<std::uint8_t>* frame_out) const
{
	if (!ipx || !frame_out || len < 30u) return false;
	std::size_t hdr_len = (last_encap_ == Encap::llc_802_2) ? 17u : 14u;
	if (hdr_len + len > kMaxEthFrame) return false;
	const std::size_t total = std::max<std::size_t>(kMinEthFrame, hdr_len + len);
	frame_out->assign(total, 0);

	MacAddr dst_node{};
	std::memcpy(dst_node.data(), ipx + 10, 6);
	MacAddr src_node{};
	std::memcpy(src_node.data(), ipx + 22, 6);

	MacAddr eth_dst = dst_node;
	if (!IsZero(assigned_node) && dst_node == assigned_node) {
		eth_dst = guest_mac;
	} else if (IsBroadcast(dst_node)) {
		eth_dst = dst_node;
	}
	std::memcpy(frame_out->data(), eth_dst.data(), 6);
	std::memcpy(frame_out->data() + 6, src_node.data(), 6);

	if (last_encap_ == Encap::ethernet_ii) {
		WriteBe16(frame_out->data() + 12, 0x8137u);
	} else if (last_encap_ == Encap::raw_802_3) {
		WriteBe16(frame_out->data() + 12, static_cast<std::uint16_t>(len));
	} else {
		WriteBe16(frame_out->data() + 12, static_cast<std::uint16_t>(len + 3u));
		(*frame_out)[14] = 0xE0u;
		(*frame_out)[15] = 0xE0u;
		(*frame_out)[16] = 0x03u;
	}
	std::memcpy(frame_out->data() + hdr_len, ipx, len);
	if (!IsZero(assigned_node) && dst_node == assigned_node) {
		std::memcpy(frame_out->data() + hdr_len + 10, guest_mac.data(), 6);
	}
	return true;
}

// ============================================================================
// DosboxIpxHub
// ============================================================================

MacAddr DosboxIpxHub::NodeFromEndpoint(const Endpoint& ep)
{
	return MacAddr{
		ep.ip[0], ep.ip[1], ep.ip[2], ep.ip[3],
		static_cast<std::uint8_t>((ep.port >> 8) & 0xFFu),
		static_cast<std::uint8_t>(ep.port & 0xFFu),
	};
}

std::vector<std::uint8_t> DosboxIpxHub::BuildRegistrationRequest()
{
	std::vector<std::uint8_t> p(kIpxHeaderBytes, 0);
	p[0] = 0xFFu;
	p[1] = 0xFFu;
	WriteBe16(p.data() + 2, static_cast<std::uint16_t>(kIpxHeaderBytes));
	WriteBe16(p.data() + 16, kRegSocket);
	WriteBe16(p.data() + 28, kRegSocket);
	return p;
}

bool DosboxIpxHub::IsRegistrationPacket(const std::uint8_t* data, std::size_t len)
{
	if (!data || len != kIpxHeaderBytes) return false;
	if (ReadBe16(data + 2) != kIpxHeaderBytes) return false;
	if (ReadBe16(data + 16) != kRegSocket || ReadBe16(data + 28) != kRegSocket) return false;
	for (int i = 0; i < 6; ++i) {
		if (data[10 + i] != 0 || data[22 + i] != 0) return false;
	}
	return true;
}

bool DosboxIpxHub::ParseRegistrationReply(const std::uint8_t* data, std::size_t len, MacAddr* assigned_node)
{
	if (!data || len < kIpxHeaderBytes) return false;
	if (ReadBe16(data + 16) != kRegSocket || ReadBe16(data + 28) != kRegSocket) return false;
	MacAddr node{};
	std::memcpy(node.data(), data + 10, 6);
	if (IpxEthernetCodec::IsZero(node)) return false;
	if (assigned_node) *assigned_node = node;
	return true;
}

void DosboxIpxHub::SetLocalNode(const MacAddr& node)
{
	local_node_ = node;
	has_local_ = true;
}

DosboxIpxHub::Peer* DosboxIpxHub::FindOrAddPeer(const Endpoint& ep, std::uint64_t now_ms)
{
	for (auto& p : peers_) {
		if (p.ep == ep) {
			p.last_seen_ms = now_ms;
			return &p;
		}
	}
	ExpirePeers(now_ms);
	if (peers_.size() >= kMaxPeers) return nullptr;
	Peer peer;
	peer.ep = ep;
	peer.node = NodeFromEndpoint(ep);
	peer.last_seen_ms = now_ms;
	peers_.push_back(peer);
	return &peers_.back();
}

void DosboxIpxHub::ExpirePeers(std::uint64_t now_ms)
{
	peers_.erase(std::remove_if(peers_.begin(), peers_.end(),
		[now_ms](const Peer& p) {
			return now_ms >= p.last_seen_ms && (now_ms - p.last_seen_ms) > kPeerTimeoutMs;
		}), peers_.end());
}

void DosboxIpxHub::OnUdpDatagram(const Endpoint& from, const std::uint8_t* data, std::size_t len,
	std::uint64_t now_ms,
	std::vector<Datagram>* udp_out,
	std::vector<std::uint8_t>* local_ipx_out)
{
	if (!data || len < kIpxHeaderBytes) return;
	if (IsRegistrationPacket(data, len)) {
		Peer* peer = FindOrAddPeer(from, now_ms);
		if (peer && udp_out) {
			std::vector<std::uint8_t> reply(kIpxHeaderBytes, 0);
			reply[0] = 0xFFu;
			reply[1] = 0xFFu;
			WriteBe16(reply.data() + 2, static_cast<std::uint16_t>(kIpxHeaderBytes));
			std::memcpy(reply.data() + 10, peer->node.data(), 6);
			WriteBe16(reply.data() + 16, kRegSocket);
			WriteBe16(reply.data() + 28, kRegSocket);
			udp_out->push_back(Datagram{from, std::move(reply)});
		}
		return;
	}
	Peer* sender = FindOrAddPeer(from, now_ms);
	if (!sender) return;

	MacAddr dst_node{};
	std::memcpy(dst_node.data(), data + 10, 6);
	const bool bcast = IpxEthernetCodec::IsBroadcast(dst_node);

	if (udp_out) {
		for (const auto& peer : peers_) {
			if (peer.ep == from) continue;
			if (bcast || peer.node == dst_node) {
				udp_out->push_back(Datagram{peer.ep, std::vector<std::uint8_t>(data, data + len)});
			}
		}
	}
	if (has_local_ && local_ipx_out && (bcast || dst_node == local_node_)) {
		local_ipx_out->assign(data, data + len);
	}
}

void DosboxIpxHub::OnLocalIpx(const std::uint8_t* ipx, std::size_t len,
	std::uint64_t now_ms, std::vector<Datagram>* udp_out)
{
	if (!ipx || len < kIpxHeaderBytes || !udp_out) return;
	ExpirePeers(now_ms);
	MacAddr dst_node{};
	std::memcpy(dst_node.data(), ipx + 10, 6);
	const bool bcast = IpxEthernetCodec::IsBroadcast(dst_node);
	for (const auto& peer : peers_) {
		if (bcast || peer.node == dst_node) {
			udp_out->push_back(Datagram{peer.ep, std::vector<std::uint8_t>(ipx, ipx + len)});
		}
	}
}

// ============================================================================
// UserNetStack
// ============================================================================

constexpr Ipv4Addr UserNetStack::kGatewayIp;
constexpr Ipv4Addr UserNetStack::kDnsIp;
constexpr Ipv4Addr UserNetStack::kGuestIp;
constexpr Ipv4Addr UserNetStack::kNetmask;
constexpr MacAddr UserNetStack::kGatewayMac;

std::uint16_t UserNetStack::InternetChecksum(const std::uint8_t* data, std::size_t len,
	std::uint32_t initial)
{
	std::uint32_t sum = initial;
	std::size_t i = 0;
	while (i + 1 < len) {
		sum += (std::uint32_t(data[i]) << 8) | data[i + 1];
		i += 2;
	}
	if (i < len) {
		sum += std::uint32_t(data[i]) << 8;
	}
	while (sum >> 16) {
		sum = (sum & 0xFFFFu) + (sum >> 16);
	}
	return static_cast<std::uint16_t>(~sum & 0xFFFFu);
}

UserNetStack::UserNetStack(const MacAddr& guest_mac, Callbacks cb)
	: guest_mac_(guest_mac), cb_(std::move(cb)) {}

void UserNetStack::OnGuestFrame(const std::uint8_t* frame, std::size_t len, std::uint64_t now_ms)
{
	if (!frame || len < kEthHdrBytes) return;
	const std::uint16_t ethertype = ReadBe16(frame + 12);
	if (ethertype == 0x0806u) {
		HandleArp(frame + kEthHdrBytes, len - kEthHdrBytes);
	} else if (ethertype == 0x0800u) {
		HandleIpv4(frame + kEthHdrBytes, len - kEthHdrBytes, now_ms);
	}
}

void UserNetStack::HandleArp(const std::uint8_t* pkt, std::size_t len)
{
	if (len < 28 || !cb_.emit_frame) return;
	if (ReadBe16(pkt) != 1 || ReadBe16(pkt + 2) != 0x0800u || pkt[4] != 6 || pkt[5] != 4) return;
	if (ReadBe16(pkt + 6) != 1) return; // ARP Request only
	Ipv4Addr tpa{};
	std::memcpy(tpa.data(), pkt + 24, 4);
	if (tpa != kGatewayIp && tpa != kDnsIp) return;

	std::vector<std::uint8_t> out(kMinEthFrame, 0);
	std::memcpy(out.data(), pkt + 8, 6);
	std::memcpy(out.data() + 6, kGatewayMac.data(), 6);
	WriteBe16(out.data() + 12, 0x0806u);
	std::uint8_t* a = out.data() + 14;
	WriteBe16(a, 1);
	WriteBe16(a + 2, 0x0800u);
	a[4] = 6;
	a[5] = 4;
	WriteBe16(a + 6, 2); // ARP Reply
	std::memcpy(a + 8, kGatewayMac.data(), 6);
	std::memcpy(a + 14, tpa.data(), 4);
	std::memcpy(a + 18, pkt + 8, 6);
	std::memcpy(a + 24, pkt + 14, 4);
	cb_.emit_frame(out);
}

void UserNetStack::HandleIpv4(const std::uint8_t* pkt, std::size_t len, std::uint64_t now_ms)
{
	if (len < 20) return;
	if ((pkt[0] >> 4) != 4) return;
	const std::size_t ihl = static_cast<std::size_t>(pkt[0] & 0x0Fu) * 4u;
	if (ihl < 20 || len < ihl) return;
	const std::uint16_t total_len = ReadBe16(pkt + 2);
	if (total_len < ihl || total_len > len) return;

	Ipv4Addr src{}, dst{};
	std::memcpy(src.data(), pkt + 12, 4);
	std::memcpy(dst.data(), pkt + 16, 4);
	const std::uint8_t proto = pkt[9];
	const std::uint8_t* l4 = pkt + ihl;
	const std::size_t l4_len = total_len - ihl;

	if (proto == 1) {
		HandleIcmp(src, dst, l4, l4_len);
	} else if (proto == 17) {
		HandleUdp(src, dst, l4, l4_len);
	} else if (proto == 6) {
		HandleTcp(src, dst, l4, l4_len, now_ms);
	}
}

void UserNetStack::HandleIcmp(const Ipv4Addr&, const Ipv4Addr& dst,
	const std::uint8_t* pkt, std::size_t len)
{
	if (len < 8 || pkt[0] != 8 || pkt[1] != 0) return; // Echo Request
	const std::uint16_t id = ReadBe16(pkt + 4);
	const std::uint16_t seq = ReadBe16(pkt + 6);
	if (dst == kGatewayIp || dst == kDnsIp) {
		InjectIcmpEchoReply(dst, id, seq, pkt + 8, len - 8);
	} else if (cb_.on_icmp_echo) {
		cb_.on_icmp_echo(dst, id, seq, pkt + 8, len - 8);
	}
}

void UserNetStack::HandleUdp(const Ipv4Addr&, const Ipv4Addr& dst,
	const std::uint8_t* pkt, std::size_t len)
{
	if (len < 8) return;
	const std::uint16_t src_port = ReadBe16(pkt);
	const std::uint16_t dst_port = ReadBe16(pkt + 2);
	const std::uint16_t udp_len = ReadBe16(pkt + 4);
	if (udp_len < 8 || udp_len > len) return;
	const std::uint8_t* payload = pkt + 8;
	const std::size_t pay_len = udp_len - 8;

	if (dst_port == 67 && src_port == 68) {
		HandleDhcp(payload, pay_len);
		return;
	}
	if (dst == kDnsIp && dst_port == 53) {
		if (cb_.on_dns_query) cb_.on_dns_query(src_port, payload, pay_len);
		return;
	}
	if (cb_.on_udp_tx) {
		cb_.on_udp_tx(dst, src_port, dst_port, payload, pay_len);
	}
}

void UserNetStack::HandleDhcp(const std::uint8_t* p, std::size_t len)
{
	if (len < 244 || p[0] != 1) return; // BOOTREQUEST
	if (ReadBe32(p + 236) != 0x63825363u) return; // magic cookie
	std::uint8_t msg_type = 0;
	std::size_t off = 240;
	while (off < len) {
		const std::uint8_t opt = p[off++];
		if (opt == 255) break;
		if (opt == 0) continue;
		if (off >= len) break;
		const std::uint8_t olen = p[off++];
		if (off + olen > len) break;
		if (opt == 53 && olen == 1) msg_type = p[off];
		off += olen;
	}
	std::uint8_t reply_type = 0;
	if (msg_type == 1) reply_type = 2; // DISCOVER -> OFFER
	else if (msg_type == 3) reply_type = 5; // REQUEST -> ACK
	else return;

	std::vector<std::uint8_t> d(300, 0);
	d[0] = 2; // BOOTREPLY
	d[1] = 1; // Ethernet
	d[2] = 6;
	std::memcpy(d.data() + 4, p + 4, 4); // xid
	std::memcpy(d.data() + 16, kGuestIp.data(), 4); // yiaddr
	std::memcpy(d.data() + 20, kGatewayIp.data(), 4); // siaddr
	std::memcpy(d.data() + 28, p + 28, 16); // chaddr
	WriteBe32(d.data() + 236, 0x63825363u);

	std::size_t o = 240;
	d[o++] = 53; d[o++] = 1; d[o++] = reply_type;
	d[o++] = 54; d[o++] = 4; std::memcpy(d.data() + o, kGatewayIp.data(), 4); o += 4;
	d[o++] = 51; d[o++] = 4; WriteBe32(d.data() + o, 86400u); o += 4;
	d[o++] = 1;  d[o++] = 4; std::memcpy(d.data() + o, kNetmask.data(), 4); o += 4;
	d[o++] = 3;  d[o++] = 4; std::memcpy(d.data() + o, kGatewayIp.data(), 4); o += 4;
	d[o++] = 6;  d[o++] = 4; std::memcpy(d.data() + o, kDnsIp.data(), 4); o += 4;
	d[o++] = 255;

	std::vector<std::uint8_t> l4(8 + d.size(), 0);
	WriteBe16(l4.data(), 67);
	WriteBe16(l4.data() + 2, 68);
	WriteBe16(l4.data() + 4, static_cast<std::uint16_t>(l4.size()));
	std::memcpy(l4.data() + 8, d.data(), d.size());
	const std::uint16_t csum = InternetChecksum(l4.data(), l4.size(),
		PseudoHeaderSum(kGatewayIp, Ipv4Addr{255, 255, 255, 255}, 17, l4.size()));
	WriteBe16(l4.data() + 6, csum == 0 ? 0xFFFFu : csum);
	EmitIpv4(kGatewayIp, Ipv4Addr{255, 255, 255, 255}, 17, l4.data(), l4.size(), true);
}

UserNetStack::TcpConn* UserNetStack::FindTcp(const TcpKey& key)
{
	for (auto& c : tcp_conns_) {
		if (c.key == key) return &c;
	}
	return nullptr;
}

const UserNetStack::TcpConn* UserNetStack::FindTcp(const TcpKey& key) const
{
	for (const auto& c : tcp_conns_) {
		if (c.key == key) return &c;
	}
	return nullptr;
}

void UserNetStack::RemoveTcp(const TcpKey& key)
{
	tcp_conns_.erase(std::remove_if(tcp_conns_.begin(), tcp_conns_.end(),
		[&key](const TcpConn& c) { return c.key == key; }), tcp_conns_.end());
}

void UserNetStack::HandleTcp(const Ipv4Addr&, const Ipv4Addr& dst,
	const std::uint8_t* pkt, std::size_t len, std::uint64_t now_ms)
{
	if (len < 20) return;
	const std::size_t hdr_len = static_cast<std::size_t>((pkt[12] >> 4) & 0x0Fu) * 4u;
	if (hdr_len < 20 || hdr_len > len) return;
	TcpKey key;
	key.dst_ip = dst;
	key.src_port = ReadBe16(pkt);
	key.dst_port = ReadBe16(pkt + 2);
	const std::uint32_t seq = ReadBe32(pkt + 4);
	const std::uint32_t ack_num = ReadBe32(pkt + 8);
	const std::uint8_t flags = pkt[13];
	const std::uint16_t guest_win = ReadBe16(pkt + 14);
	const bool syn = (flags & 0x02u) != 0;
	const bool ack = (flags & 0x10u) != 0;
	const bool fin = (flags & 0x01u) != 0;
	const bool rst = (flags & 0x04u) != 0;
	const std::uint8_t* data = pkt + hdr_len;
	const std::size_t data_len = len - hdr_len;

	if (rst) {
		RemoveTcp(key);
		if (cb_.on_tcp_rst) cb_.on_tcp_rst(key);
		return;
	}
	if (syn && !ack) {
		RemoveTcp(key);
		TcpConn conn;
		conn.key = key;
		conn.guest_next_seq = seq + 1;
		conn.host_una = tcp_isn_;
		conn.host_next_seq = tcp_isn_;
		conn.host_max_seq = tcp_isn_;
		conn.guest_rwnd = guest_win;
		conn.local_rwnd = 65535u;
		conn.last_tx_ms = now_ms;
		tcp_isn_ += 65537u;
		tcp_conns_.push_back(std::move(conn));
		if (cb_.on_tcp_syn) cb_.on_tcp_syn(key);
		return;
	}
	TcpConn* conn = FindTcp(key);
	if (!conn) return;
	conn->guest_rwnd = guest_win;
	if (conn->guest_rwnd > 0) {
		conn->zero_win_probing = false;
	} else if (!conn->zero_win_probing && !conn->to_guest.empty()) {
		conn->zero_win_probing = true;
		conn->last_zero_win_probe_ms = now_ms;
	}
	if (ack && conn->syn_acked) {
		const std::uint32_t in_flight = conn->host_max_seq - conn->host_una;
		const std::uint32_t delta = ack_num - conn->host_una;
		if (delta > 0 && delta <= in_flight) {
			if (conn->host_fin_sent && delta == in_flight && conn->to_guest.empty()) {
				conn->host_fin_acked = true;
			}
			const std::size_t bytes_acked = std::min<std::size_t>(delta, conn->to_guest.size());
			if (bytes_acked > 0) {
				conn->to_guest.erase(conn->to_guest.begin(),
					conn->to_guest.begin() + static_cast<std::ptrdiff_t>(bytes_acked));
			}
			const std::uint32_t sent_ahead = conn->host_next_seq - conn->host_una;
			conn->host_una = ack_num;
			if (sent_ahead < delta) {
				conn->host_next_seq = ack_num;
			}
			conn->dup_acks = 0;
			conn->last_tx_ms = now_ms;
		} else if (delta == 0 && data_len == 0 && !fin && in_flight > 0) {
			if (++conn->dup_acks >= 3) {
				conn->host_next_seq = conn->host_una;
				if (conn->to_guest.empty() && conn->host_fin_sent && !conn->host_fin_acked) {
					conn->host_fin_sent = false;
				}
				conn->dup_acks = 0;
			}
		}
	}
	if (data_len > 0 && seq == conn->guest_next_seq) {
		std::uint16_t new_win = conn->local_rwnd;
		std::size_t accepted = cb_.on_tcp_data ? cb_.on_tcp_data(key, data, data_len, &new_win) : data_len;
		if (accepted > data_len) accepted = data_len;
		conn->guest_next_seq += static_cast<std::uint32_t>(accepted);
		conn->local_rwnd = new_win;
		EmitTcpSegment(key, conn->host_next_seq, conn->guest_next_seq, 0x10u, conn->local_rwnd, nullptr, 0);
	}
	if (fin && (seq + static_cast<std::uint32_t>(data_len) == conn->guest_next_seq)) {
		conn->guest_next_seq += 1;
		EmitTcpSegment(key, conn->host_next_seq, conn->guest_next_seq, 0x10u, conn->local_rwnd, nullptr, 0);
		if (cb_.on_tcp_fin) cb_.on_tcp_fin(key);
	}
}

void UserNetStack::EmitIpv4(const Ipv4Addr& src, const Ipv4Addr& dst, std::uint8_t proto,
	const std::uint8_t* l4, std::size_t l4_len, bool broadcast)
{
	if (!cb_.emit_frame) return;
	const std::size_t ip_len = 20 + l4_len;
	if (kEthHdrBytes + ip_len > kMaxEthFrame) return;
	const std::size_t total = std::max<std::size_t>(kMinEthFrame, kEthHdrBytes + ip_len);
	std::vector<std::uint8_t> out(total, 0);
	if (broadcast) {
		std::memset(out.data(), 0xFF, 6);
	} else {
		std::memcpy(out.data(), guest_mac_.data(), 6);
	}
	std::memcpy(out.data() + 6, kGatewayMac.data(), 6);
	WriteBe16(out.data() + 12, 0x0800u);
	std::uint8_t* ip = out.data() + 14;
	ip[0] = 0x45u;
	WriteBe16(ip + 2, static_cast<std::uint16_t>(ip_len));
	WriteBe16(ip + 4, ip_id_++);
	ip[8] = 64;
	ip[9] = proto;
	std::memcpy(ip + 12, src.data(), 4);
	std::memcpy(ip + 16, dst.data(), 4);
	WriteBe16(ip + 10, InternetChecksum(ip, 20));
	std::memcpy(ip + 20, l4, l4_len);
	cb_.emit_frame(out);
}

void UserNetStack::InjectUdpRx(const Ipv4Addr& src_ip, std::uint16_t src_port, std::uint16_t dst_port,
	const std::uint8_t* payload, std::size_t len)
{
	std::vector<std::uint8_t> l4(8 + len, 0);
	WriteBe16(l4.data(), src_port);
	WriteBe16(l4.data() + 2, dst_port);
	WriteBe16(l4.data() + 4, static_cast<std::uint16_t>(l4.size()));
	if (len > 0 && payload) std::memcpy(l4.data() + 8, payload, len);
	const std::uint16_t csum = InternetChecksum(l4.data(), l4.size(),
		PseudoHeaderSum(src_ip, kGuestIp, 17, l4.size()));
	WriteBe16(l4.data() + 6, csum == 0 ? 0xFFFFu : csum);
	EmitIpv4(src_ip, kGuestIp, 17, l4.data(), l4.size());
}

void UserNetStack::InjectDnsReply(std::uint16_t dst_port, const std::uint8_t* payload, std::size_t len)
{
	InjectUdpRx(kDnsIp, 53, dst_port, payload, len);
}

void UserNetStack::InjectIcmpEchoReply(const Ipv4Addr& src_ip, std::uint16_t id, std::uint16_t seq,
	const std::uint8_t* payload, std::size_t len)
{
	std::vector<std::uint8_t> l4(8 + len, 0);
	l4[0] = 0; // Echo Reply
	l4[1] = 0;
	WriteBe16(l4.data() + 4, id);
	WriteBe16(l4.data() + 6, seq);
	if (len > 0 && payload) std::memcpy(l4.data() + 8, payload, len);
	WriteBe16(l4.data() + 2, InternetChecksum(l4.data(), l4.size()));
	EmitIpv4(src_ip, kGuestIp, 1, l4.data(), l4.size());
}

void UserNetStack::EmitTcpSegment(const TcpKey& key, std::uint32_t seq, std::uint32_t ack,
	std::uint8_t flags, std::uint16_t window, const std::uint8_t* data, std::size_t len)
{
	std::vector<std::uint8_t> l4(20 + len, 0);
	WriteBe16(l4.data(), key.dst_port);
	WriteBe16(l4.data() + 2, key.src_port);
	WriteBe32(l4.data() + 4, seq);
	WriteBe32(l4.data() + 8, ack);
	l4[12] = 0x50u;
	l4[13] = flags;
	WriteBe16(l4.data() + 14, window);
	if (len > 0 && data) std::memcpy(l4.data() + 20, data, len);
	WriteBe16(l4.data() + 16, InternetChecksum(l4.data(), l4.size(),
		PseudoHeaderSum(key.dst_ip, kGuestIp, 6, l4.size())));
	EmitIpv4(key.dst_ip, kGuestIp, 6, l4.data(), l4.size());
}

void UserNetStack::InjectTcpSynAck(const TcpKey& key, std::uint64_t now_ms)
{
	TcpConn* conn = FindTcp(key);
	if (!conn || conn->syn_acked) return;
	conn->syn_acked = true;
	EmitTcpSegment(key, conn->host_una, conn->guest_next_seq, 0x12u, conn->local_rwnd, nullptr, 0);
	conn->host_una += 1;
	conn->host_next_seq = conn->host_una;
	conn->host_max_seq = conn->host_una;
	conn->last_tx_ms = now_ms;
}

std::size_t UserNetStack::InjectTcpData(const TcpKey& key, const std::uint8_t* data, std::size_t len,
	std::uint64_t now_ms)
{
	TcpConn* conn = FindTcp(key);
	if (!conn || !conn->syn_acked || conn->host_fin_queued || len == 0 || !data) return 0;
	const std::size_t room = (conn->to_guest.size() < kMaxToGuestBytes)
		? (kMaxToGuestBytes - conn->to_guest.size()) : 0;
	const std::size_t accepted = std::min(len, room);
	if (accepted > 0) {
		conn->to_guest.insert(conn->to_guest.end(), data, data + accepted);
		if (conn->guest_rwnd == 0 && !conn->zero_win_probing && now_ms >= conn->last_tx_ms) {
			conn->zero_win_probing = true;
			conn->last_zero_win_probe_ms = now_ms;
		}
	}
	return accepted;
}

void UserNetStack::InjectTcpFin(const TcpKey& key, std::uint64_t)
{
	TcpConn* conn = FindTcp(key);
	if (!conn || conn->host_fin_queued) return;
	conn->host_fin_queued = true;
}

void UserNetStack::InjectTcpRst(const TcpKey& key)
{
	TcpConn* conn = FindTcp(key);
	if (conn) {
		EmitTcpSegment(key, conn->host_next_seq, conn->guest_next_seq, 0x14u, conn->local_rwnd, nullptr, 0);
		RemoveTcp(key);
	}
}

void UserNetStack::UpdateTcpLocalWindow(const TcpKey& key, std::uint16_t new_window)
{
	TcpConn* conn = FindTcp(key);
	if (!conn) return;
	const std::uint16_t prev = conn->local_rwnd;
	conn->local_rwnd = new_window;
	if (conn->syn_acked && prev < 1400u && (new_window >= 1400u || new_window == 65535u)) {
		EmitTcpSegment(key, conn->host_next_seq, conn->guest_next_seq, 0x10u, new_window, nullptr, 0);
	}
}

std::size_t UserNetStack::TcpInboundSpace(const TcpKey& key) const
{
	const TcpConn* conn = FindTcp(key);
	if (!conn || !conn->syn_acked || conn->host_fin_queued || conn->to_guest.size() >= kMaxToGuestBytes) {
		return 0;
	}
	return kMaxToGuestBytes - conn->to_guest.size();
}

bool UserNetStack::TcpHasPendingInbound(const TcpKey& key) const
{
	const TcpConn* conn = FindTcp(key);
	if (!conn) return false;
	if (!conn->to_guest.empty()) return true;
	if (conn->host_fin_queued && !conn->host_fin_acked) return true;
	return false;
}

void UserNetStack::TickTcp(std::uint64_t now_ms, std::size_t rx_frame_budget)
{
	constexpr std::size_t kMss = 1400u;
	std::vector<std::uint8_t> chunk_buf;
	for (auto& conn : tcp_conns_) {
		if (!conn.syn_acked || rx_frame_budget == 0) continue;
		if (conn.guest_rwnd > 0 || conn.to_guest.empty()) {
			conn.zero_win_probing = false;
		}
		const std::uint32_t in_flight_now = conn.host_max_seq - conn.host_una;
		if (in_flight_now > 0 && now_ms >= conn.last_tx_ms && (now_ms - conn.last_tx_ms) >= kTcpRtoMs) {
			conn.host_next_seq = conn.host_una;
			if (conn.to_guest.empty() && conn.host_fin_sent && !conn.host_fin_acked) {
				conn.host_fin_sent = false;
			}
		}
		while (rx_frame_budget > 0) {
			const std::size_t in_flight = static_cast<std::size_t>(conn.host_next_seq - conn.host_una);
			if (in_flight < conn.to_guest.size()) {
				const std::size_t win_room = (conn.guest_rwnd > in_flight)
					? (conn.guest_rwnd - in_flight) : 0;
				if (win_room == 0) {
					if (conn.guest_rwnd == 0 && in_flight == 0) {
						if (!conn.zero_win_probing) {
							conn.zero_win_probing = true;
							conn.last_zero_win_probe_ms = now_ms;
						} else if (now_ms >= conn.last_zero_win_probe_ms &&
						           (now_ms - conn.last_zero_win_probe_ms) >= kTcpZeroWinProbeMs) {
							const std::uint8_t probe_byte = conn.to_guest.front();
							EmitTcpSegment(conn.key, conn.host_una, conn.guest_next_seq, 0x10u,
								conn.local_rwnd, &probe_byte, 1);
							if (conn.host_max_seq == conn.host_una) {
								conn.host_max_seq = conn.host_una + 1;
							}
							conn.last_tx_ms = now_ms;
							conn.last_zero_win_probe_ms = now_ms;
							--rx_frame_budget;
						}
					}
					break;
				}
				const std::size_t avail = conn.to_guest.size() - in_flight;
				const std::size_t chunk = std::min(std::min(kMss, avail), win_room);
				chunk_buf.assign(conn.to_guest.begin() + static_cast<std::ptrdiff_t>(in_flight),
					conn.to_guest.begin() + static_cast<std::ptrdiff_t>(in_flight + chunk));
				EmitTcpSegment(conn.key, conn.host_next_seq, conn.guest_next_seq, 0x18u,
					conn.local_rwnd, chunk_buf.data(), chunk_buf.size());
				conn.host_next_seq += static_cast<std::uint32_t>(chunk);
				if ((conn.host_next_seq - conn.host_una) > (conn.host_max_seq - conn.host_una)) {
					conn.host_max_seq = conn.host_next_seq;
				}
				conn.last_tx_ms = now_ms;
				--rx_frame_budget;
			} else if (conn.host_fin_queued && !conn.host_fin_sent && conn.to_guest.empty()) {
				EmitTcpSegment(conn.key, conn.host_next_seq, conn.guest_next_seq, 0x11u,
					conn.local_rwnd, nullptr, 0);
				conn.host_next_seq += 1;
				if ((conn.host_next_seq - conn.host_una) > (conn.host_max_seq - conn.host_una)) {
					conn.host_max_seq = conn.host_next_seq;
				}
				conn.host_fin_sent = true;
				conn.last_tx_ms = now_ms;
				--rx_frame_budget;
				break;
			} else {
				break;
			}
		}
	}
}

} // namespace native
} // namespace mister
