// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_net.hpp"

#include <cassert>
#include <cstdint>
#include <cstring>
#include <iostream>
#include <vector>

namespace {

using namespace mister::native;

std::uint64_t Read64(const std::vector<std::uint8_t>& buf, std::size_t off)
{
	std::uint64_t v = 0;
	std::memcpy(&v, buf.data() + off, 8);
	return v;
}

void Write64(std::vector<std::uint8_t>& buf, std::size_t off, std::uint64_t v)
{
	std::memcpy(buf.data() + off, &v, 8);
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

void TestConfigValidation()
{
	mister::Pc386NetConfig cfg;
	assert(ValidatePc386NetConfig(cfg));
	cfg.mode = "nat";
	cfg.mac = "02:fe:53:12:34:56";
	assert(ValidatePc386NetConfig(cfg));
	cfg.mac = "01:02:03:04:05:06"; // multicast rejected
	assert(!ValidatePc386NetConfig(cfg));
	cfg.mac = "00:00:00:00:00:00"; // zero rejected
	assert(!ValidatePc386NetConfig(cfg));
	cfg.mac.clear();
	cfg.listen_port = 1234;
	assert(!ValidatePc386NetConfig(cfg));
	cfg = {"ipx_client", "127.0.0.1:213", 0, ""};
	assert(ValidatePc386NetConfig(cfg));
	cfg = {"ipx_server", "", 2130, ""};
	assert(ValidatePc386NetConfig(cfg));
	cfg = {"udp_l2", "127.0.0.1:4001", 4000, ""};
	assert(ValidatePc386NetConfig(cfg));
	std::cout << "[PASS] config validation\n";
}

void TestNetWindowRings()
{
	std::vector<std::uint8_t> mem(Pc386NetWindow::kRequiredRegionBytes, 0);
	Pc386NetWindow win;
	const MacAddr mac{0x02, 0xFE, 0x53, 0x10, 0x20, 0x30};
	assert(win.Init(mem.data(), mem.size(), 7, mac, true));
	assert(win.Active());
	assert((Read64(mem, generated::FesPc386NetHostCtlOffset) & 0xFFFFFFFFu) == generated::FesPc386NetMagic);
	assert(((Read64(mem, generated::FesPc386NetHostCtlOffset) >> 32) & 0xFFFFu) == 7);

	// Push 20 RX frames with core consuming along the way (wrap 16-slot ring).
	std::uint32_t core_rx_consumed = 0;
	for (std::uint32_t i = 0; i < 20; ++i) {
		std::vector<std::uint8_t> f(61 + (i % 7), static_cast<std::uint8_t>(0x30 + i));
		assert(win.PushRxFrame(f.data(), f.size()));
		const std::size_t slot = i % generated::FesPc386NetRxRingSlots;
		const std::size_t off = generated::FesPc386NetRxRingOffset + slot * generated::FesPc386NetRxRingSlotBytes;
		assert((Read64(mem, off) & 0xFFFFu) == f.size());
		assert((Read64(mem, off) >> 32) == i);
		assert(mem[off + 8] == f[0] && mem[off + 8 + f.size() - 1] == f.back());
		++core_rx_consumed;
		Write64(mem, generated::FesPc386NetCoreRxConsumedOffset,
			static_cast<std::uint64_t>(core_rx_consumed) | (7ULL << 32));
	}

	// Simulate core TX frame and overflow flags.
	std::vector<std::uint8_t> tx_frame(1518);
	for (std::size_t i = 0; i < tx_frame.size(); ++i) tx_frame[i] = static_cast<std::uint8_t>(i * 7 + 3);
	const std::size_t tx_off = generated::FesPc386NetTxRingOffset;
	Write64(mem, tx_off, static_cast<std::uint64_t>(tx_frame.size()));
	std::memcpy(mem.data() + tx_off + 8, tx_frame.data(), tx_frame.size());
	Write64(mem, generated::FesPc386NetCoreTxProducedOffset, 1ULL | (7ULL << 32) | (1ULL << 48));

	std::vector<std::uint8_t> got;
	bool tx_ovf = false, rx_ovf = false, acked = false;
	assert(win.PollTxFrame(&got, &tx_ovf, &rx_ovf, &acked));
	assert(acked && tx_ovf && !rx_ovf);
	assert(got == tx_frame);
	assert(!win.PollTxFrame(&got));

	win.Shutdown();
	assert(Read64(mem, generated::FesPc386NetHostCtlOffset) == 0);
	std::cout << "[PASS] Pc386NetWindow TX/RX wrap & overflow\n";
}

void TestIpxEthernetCodec()
{
	IpxEthernetCodec codec;
	const MacAddr guest_mac{0x02, 0xFE, 0x53, 0x01, 0x02, 0x03};
	const MacAddr assigned{192, 168, 1, 10, 0x12, 0x34};
	const MacAddr peer{192, 168, 1, 20, 0x56, 0x78};

	std::vector<std::uint8_t> ipx(46, 0);
	ipx[0] = 0xFF; ipx[1] = 0xFF;
	WriteBe16(ipx.data() + 2, 46);
	std::memset(ipx.data() + 10, 0xFF, 6); // dst broadcast
	std::memcpy(ipx.data() + 22, guest_mac.data(), 6);
	WriteBe16(ipx.data() + 16, 0x4545);
	WriteBe16(ipx.data() + 28, 0x4545);

	// Ethernet II
	std::vector<std::uint8_t> eth2(60, 0);
	std::memset(eth2.data(), 0xFF, 6);
	std::memcpy(eth2.data() + 6, guest_mac.data(), 6);
	WriteBe16(eth2.data() + 12, 0x8137);
	std::memcpy(eth2.data() + 14, ipx.data(), ipx.size());
	std::vector<std::uint8_t> out;
	assert(codec.Unwrap(eth2.data(), eth2.size(), guest_mac, assigned, &out));
	assert(codec.last_encap() == IpxEthernetCodec::Encap::ethernet_ii);
	assert(std::memcmp(out.data() + 22, assigned.data(), 6) == 0);

	// Unicast reply rewritten back to guest_mac.
	std::memcpy(out.data() + 10, assigned.data(), 6);
	std::memcpy(out.data() + 22, peer.data(), 6);
	std::vector<std::uint8_t> wrapped;
	assert(codec.Wrap(out.data(), out.size(), guest_mac, assigned, &wrapped));
	assert(std::memcmp(wrapped.data(), guest_mac.data(), 6) == 0);
	assert(std::memcmp(wrapped.data() + 14 + 10, guest_mac.data(), 6) == 0);

	// Raw Novell 802.3
	std::vector<std::uint8_t> raw(60, 0);
	WriteBe16(raw.data() + 12, 46);
	std::memcpy(raw.data() + 14, ipx.data(), ipx.size());
	assert(codec.Unwrap(raw.data(), raw.size(), guest_mac, assigned, &out));
	assert(codec.last_encap() == IpxEthernetCodec::Encap::raw_802_3);
	assert(codec.Wrap(out.data(), out.size(), guest_mac, assigned, &wrapped));
	assert(wrapped[14] == 0xFF && wrapped[15] == 0xFF);

	// 802.2 LLC
	std::vector<std::uint8_t> llc(63, 0);
	WriteBe16(llc.data() + 12, 49);
	llc[14] = 0xE0; llc[15] = 0xE0; llc[16] = 0x03;
	std::memcpy(llc.data() + 17, ipx.data(), ipx.size());
	assert(codec.Unwrap(llc.data(), llc.size(), guest_mac, assigned, &out));
	assert(codec.last_encap() == IpxEthernetCodec::Encap::llc_802_2);
	assert(codec.Wrap(out.data(), out.size(), guest_mac, assigned, &wrapped));
	assert(wrapped[14] == 0xE0 && wrapped[15] == 0xE0 && wrapped[16] == 0x03);
	std::cout << "[PASS] IpxEthernetCodec 3 encapsulations + node rewrite\n";
}

void TestDosboxIpxHub()
{
	DosboxIpxHub hub;
	const MacAddr local_node{0x02, 0xFE, 0x53, 0x00, 0x00, 0x01};
	hub.SetLocalNode(local_node);
	const DosboxIpxHub::Endpoint p1{{192, 168, 1, 10}, 10001};
	const DosboxIpxHub::Endpoint p2{{192, 168, 1, 20}, 10002};
	const auto reg = DosboxIpxHub::BuildRegistrationRequest();
	assert(DosboxIpxHub::IsRegistrationPacket(reg.data(), reg.size()));

	std::vector<DosboxIpxHub::Datagram> out;
	std::vector<std::uint8_t> local;
	hub.OnUdpDatagram(p1, reg.data(), reg.size(), 1000, &out, &local);
	assert(out.size() == 1);
	MacAddr n1{};
	assert(DosboxIpxHub::ParseRegistrationReply(out[0].payload.data(), out[0].payload.size(), &n1));
	assert(n1 == DosboxIpxHub::NodeFromEndpoint(p1));

	out.clear();
	hub.OnUdpDatagram(p2, reg.data(), reg.size(), 1000, &out, &local);
	assert(out.size() == 1);
	MacAddr n2{};
	assert(DosboxIpxHub::ParseRegistrationReply(out[0].payload.data(), out[0].payload.size(), &n2));
	assert(hub.PeerCount() == 2);

	// Broadcast from p1 -> delivered to p2 and local, NOT echoed to p1.
	std::vector<std::uint8_t> bcast(40, 0);
	bcast[0] = 0xFF; bcast[1] = 0xFF;
	WriteBe16(bcast.data() + 2, 40);
	std::memset(bcast.data() + 10, 0xFF, 6);
	std::memcpy(bcast.data() + 22, n1.data(), 6);
	out.clear(); local.clear();
	hub.OnUdpDatagram(p1, bcast.data(), bcast.size(), 1100, &out, &local);
	assert(out.size() == 1 && out[0].to == p2);
	assert(local.size() == 40);

	// Unicast from local -> p1 only.
	std::vector<std::uint8_t> uni = bcast;
	std::memcpy(uni.data() + 10, n1.data(), 6);
	out.clear();
	hub.OnLocalIpx(uni.data(), uni.size(), 1200, &out);
	assert(out.size() == 1 && out[0].to == p1);

	// Timeout expiry.
	hub.ExpirePeers(1000 + DosboxIpxHub::kPeerTimeoutMs + 1000);
	assert(hub.PeerCount() == 0);
	std::cout << "[PASS] DosboxIpxHub registration, broadcast, unicast, expiry\n";
}

void TestUserNetStack()
{
	const MacAddr gmac{0x02, 0xFE, 0x53, 0xAA, 0xBB, 0xCC};
	std::vector<std::vector<std::uint8_t>> emitted;
	bool saw_udp = false, saw_tcp_syn = false, saw_tcp_data = false, saw_tcp_fin = false;
	UserNetStack::TcpKey last_key;

	UserNetStack::Callbacks cb;
	cb.emit_frame = [&](const std::vector<std::uint8_t>& f) { emitted.push_back(f); };
	cb.on_udp_tx = [&](const Ipv4Addr& dst, std::uint16_t sp, std::uint16_t dp,
		const std::uint8_t* p, std::size_t n) {
		assert(dst == (Ipv4Addr{1, 2, 3, 4}) && sp == 40000 && dp == 9999 && n == 4 && p[0] == 'P');
		saw_udp = true;
	};
	cb.on_tcp_syn = [&](const UserNetStack::TcpKey& k) { last_key = k; saw_tcp_syn = true; };
	cb.on_tcp_data = [&](const UserNetStack::TcpKey&, const std::uint8_t* d, std::size_t n,
		std::uint16_t* new_win) -> std::size_t {
		assert(n == 5 && std::memcmp(d, "HELLO", 5) == 0);
		saw_tcp_data = true;
		*new_win = 65530u;
		return n;
	};
	cb.on_tcp_fin = [&](const UserNetStack::TcpKey&) { saw_tcp_fin = true; };
	UserNetStack stack(gmac, cb);

	// 1. ARP request for 10.0.2.2
	std::vector<std::uint8_t> arp(60, 0);
	std::memset(arp.data(), 0xFF, 6);
	std::memcpy(arp.data() + 6, gmac.data(), 6);
	WriteBe16(arp.data() + 12, 0x0806);
	WriteBe16(arp.data() + 14, 1);
	WriteBe16(arp.data() + 16, 0x0800);
	arp[18] = 6; arp[19] = 4;
	WriteBe16(arp.data() + 20, 1);
	std::memcpy(arp.data() + 22, gmac.data(), 6);
	std::memcpy(arp.data() + 28, UserNetStack::kGuestIp.data(), 4);
	std::memcpy(arp.data() + 38, UserNetStack::kGatewayIp.data(), 4);
	stack.OnGuestFrame(arp.data(), arp.size());
	assert(emitted.size() == 1 && emitted[0][12] == 0x08 && emitted[0][13] == 0x06 && emitted[0][21] == 2);
	emitted.clear();

	// 2. DHCP DISCOVER -> OFFER
	std::vector<std::uint8_t> dhcp(314, 0);
	std::memset(dhcp.data(), 0xFF, 6);
	std::memcpy(dhcp.data() + 6, gmac.data(), 6);
	WriteBe16(dhcp.data() + 12, 0x0800);
	dhcp[14] = 0x45; WriteBe16(dhcp.data() + 16, 300); dhcp[22] = 64; dhcp[23] = 17;
	std::memset(dhcp.data() + 30, 0xFF, 4);
	WriteBe16(dhcp.data() + 34, 68); WriteBe16(dhcp.data() + 36, 67); WriteBe16(dhcp.data() + 38, 280);
	dhcp[42] = 1; dhcp[43] = 1; dhcp[44] = 6;
	std::memcpy(dhcp.data() + 70, gmac.data(), 6);
	WriteBe32(dhcp.data() + 42 + 236, 0x63825363u);
	dhcp[42 + 240] = 53; dhcp[42 + 241] = 1; dhcp[42 + 242] = 1; dhcp[42 + 243] = 255;
	stack.OnGuestFrame(dhcp.data(), dhcp.size());
	assert(emitted.size() == 1 && emitted[0][42 + 242] == 2); // OFFER
	assert(std::memcmp(emitted[0].data() + 42 + 16, UserNetStack::kGuestIp.data(), 4) == 0);
	emitted.clear();

	// 3. ICMP Echo Request -> Reply
	std::vector<std::uint8_t> icmp(60, 0);
	WriteBe16(icmp.data() + 12, 0x0800);
	icmp[14] = 0x45; WriteBe16(icmp.data() + 16, 32); icmp[22] = 64; icmp[23] = 1;
	std::memcpy(icmp.data() + 26, UserNetStack::kGuestIp.data(), 4);
	std::memcpy(icmp.data() + 30, UserNetStack::kGatewayIp.data(), 4);
	icmp[34] = 8; WriteBe16(icmp.data() + 38, 0x1234); WriteBe16(icmp.data() + 40, 1);
	stack.OnGuestFrame(icmp.data(), icmp.size());
	assert(emitted.size() == 1 && emitted[0][34] == 0); // Echo Reply
	emitted.clear();

	// 4. UDP TX
	std::vector<std::uint8_t> udp(60, 0);
	WriteBe16(udp.data() + 12, 0x0800);
	udp[14] = 0x45; WriteBe16(udp.data() + 16, 32); udp[22] = 64; udp[23] = 17;
	std::memcpy(udp.data() + 26, UserNetStack::kGuestIp.data(), 4);
	udp[30] = 1; udp[31] = 2; udp[32] = 3; udp[33] = 4;
	WriteBe16(udp.data() + 34, 40000); WriteBe16(udp.data() + 36, 9999); WriteBe16(udp.data() + 38, 12);
	std::memcpy(udp.data() + 42, "PING", 4);
	stack.OnGuestFrame(udp.data(), udp.size());
	assert(saw_udp);

	// 5. TCP SYN -> SYN-ACK -> DATA -> FIN
	std::vector<std::uint8_t> tcp(60, 0);
	WriteBe16(tcp.data() + 12, 0x0800);
	tcp[14] = 0x45; WriteBe16(tcp.data() + 16, 40); tcp[22] = 64; tcp[23] = 6;
	std::memcpy(tcp.data() + 26, UserNetStack::kGuestIp.data(), 4);
	tcp[30] = 5; tcp[31] = 6; tcp[32] = 7; tcp[33] = 8;
	WriteBe16(tcp.data() + 34, 50000); WriteBe16(tcp.data() + 36, 80);
	WriteBe32(tcp.data() + 38, 1000);
	tcp[46] = 0x50; tcp[47] = 0x02; // SYN
	stack.OnGuestFrame(tcp.data(), tcp.size());
	assert(saw_tcp_syn);
	stack.InjectTcpSynAck(last_key);
	assert(emitted.size() == 1 && emitted[0][47] == 0x12);
	emitted.clear();

	std::vector<std::uint8_t> tdata(60, 0);
	WriteBe16(tdata.data() + 12, 0x0800);
	tdata[14] = 0x45; WriteBe16(tdata.data() + 16, 45); tdata[22] = 64; tdata[23] = 6;
	std::memcpy(tdata.data() + 26, UserNetStack::kGuestIp.data(), 4);
	tdata[30] = 5; tdata[31] = 6; tdata[32] = 7; tdata[33] = 8;
	WriteBe16(tdata.data() + 34, 50000); WriteBe16(tdata.data() + 36, 80);
	WriteBe32(tdata.data() + 38, 1001);
	tdata[46] = 0x50; tdata[47] = 0x18; // PSH+ACK
	std::memcpy(tdata.data() + 54, "HELLO", 5);
	stack.OnGuestFrame(tdata.data(), tdata.size());
	assert(saw_tcp_data && emitted.size() == 1 && emitted[0][47] == 0x10);
	emitted.clear();

	tdata[47] = 0x11; // FIN+ACK
	WriteBe16(tdata.data() + 16, 40);
	WriteBe32(tdata.data() + 38, 1006);
	stack.OnGuestFrame(tdata.data(), tdata.size());
	assert(saw_tcp_fin);
	std::cout << "[PASS] UserNetStack ARP/DHCP/ICMP/UDP/TCP\n";
}

void TestTcpWindowingRetransmitAndPartialAck()
{
	const MacAddr gmac{0x02, 0xFE, 0x53, 0x11, 0x22, 0x44};
	std::vector<std::vector<std::uint8_t>> emitted;
	std::size_t tx_buf_limit = 5;
	std::size_t tx_buf_used = 0;
	bool saw_fin = false;
	UserNetStack::TcpKey key;

	UserNetStack::Callbacks cb;
	cb.emit_frame = [&](const std::vector<std::uint8_t>& f) { emitted.push_back(f); };
	cb.on_tcp_syn = [&](const UserNetStack::TcpKey& k) { key = k; };
	cb.on_tcp_data = [&](const UserNetStack::TcpKey&, const std::uint8_t*, std::size_t n,
		std::uint16_t* new_win) -> std::size_t {
		std::size_t room = (tx_buf_used < tx_buf_limit) ? (tx_buf_limit - tx_buf_used) : 0;
		std::size_t take = (n < room) ? n : room;
		tx_buf_used += take;
		*new_win = static_cast<std::uint16_t>(tx_buf_limit - tx_buf_used);
		return take;
	};
	cb.on_tcp_fin = [&](const UserNetStack::TcpKey&) { saw_fin = true; };

	UserNetStack stack(gmac, cb);
	auto make_tcp = [&](std::uint32_t seq, std::uint32_t ack, std::uint8_t flags,
		std::uint16_t win, const char* payload, std::size_t plen) {
		std::vector<std::uint8_t> f(std::max<std::size_t>(60, 54 + plen), 0);
		WriteBe16(f.data() + 12, 0x0800);
		f[14] = 0x45;
		WriteBe16(f.data() + 16, static_cast<std::uint16_t>(40 + plen));
		f[22] = 64; f[23] = 6;
		std::memcpy(f.data() + 26, UserNetStack::kGuestIp.data(), 4);
		f[30] = 9; f[31] = 8; f[32] = 7; f[33] = 6;
		WriteBe16(f.data() + 34, 51000); WriteBe16(f.data() + 36, 443);
		WriteBe32(f.data() + 38, seq); WriteBe32(f.data() + 42, ack);
		f[46] = 0x50; f[47] = flags;
		WriteBe16(f.data() + 48, win);
		if (plen > 0) std::memcpy(f.data() + 54, payload, plen);
		return f;
	};
	auto read_be32 = [](const std::uint8_t* p) {
		return (std::uint32_t(p[0]) << 24) | (std::uint32_t(p[1]) << 16) |
		       (std::uint32_t(p[2]) << 8) | std::uint32_t(p[3]);
	};
	auto read_be16 = [](const std::uint8_t* p) {
		return static_cast<std::uint16_t>((std::uint16_t(p[0]) << 8) | p[1]);
	};

	// SYN with small 4-byte guest window
	auto syn = make_tcp(100, 0, 0x02, 4, nullptr, 0);
	stack.OnGuestFrame(syn.data(), syn.size(), 1000);
	stack.InjectTcpSynAck(key, 1000);
	assert(emitted.size() == 1 && emitted[0][47] == 0x12);
	const std::uint32_t host_isn = read_be32(emitted[0].data() + 38);
	emitted.clear();

	// Outbound partial ACK when tx_buf only fits 5 of 8 bytes (and FIN must NOT fire!)
	auto data_fin = make_tcp(101, host_isn + 1, 0x19, 4, "ABCDEFGH", 8);
	stack.OnGuestFrame(data_fin.data(), data_fin.size(), 1010);
	assert(tx_buf_used == 5);
	assert(!saw_fin);
	assert(emitted.size() == 1);
	assert(read_be32(emitted[0].data() + 42) == 106u); // ACKed only 5 bytes!
	assert(read_be16(emitted[0].data() + 48) == 0u);   // advertised zero window!
	emitted.clear();

	// Inbound retention + guest_rwnd=4 backpressure + RTO retransmit + ACK drain
	const std::uint8_t inbound[] = "0123456789";
	assert(stack.InjectTcpData(key, inbound, 10, 1020) == 10);
	stack.TickTcp(1020, 10);
	assert(emitted.size() == 1);
	assert(std::memcmp(emitted[0].data() + 54, "0123", 4) == 0);
	assert(read_be32(emitted[0].data() + 38) == host_isn + 1);
	emitted.clear();

	// Window full -> no new segment before ACK or RTO
	stack.TickTcp(1050, 10);
	assert(emitted.empty());

	// RTO elapsed -> retransmits "0123" from host_una
	stack.TickTcp(1020 + UserNetStack::kTcpRtoMs + 10, 10);
	assert(emitted.size() == 1);
	assert(std::memcmp(emitted[0].data() + 54, "0123", 4) == 0);
	emitted.clear();

	// Guest ACKs first 4 bytes and opens window to 16 -> sends remaining "456789"
	auto ack4 = make_tcp(106, host_isn + 5, 0x10, 16, nullptr, 0);
	stack.OnGuestFrame(ack4.data(), ack4.size(), 1300);
	stack.TickTcp(1300, 10);
	assert(emitted.size() == 1);
	assert(std::memcmp(emitted[0].data() + 54, "456789", 6) == 0);
	assert(read_be32(emitted[0].data() + 38) == host_isn + 5);
	emitted.clear();

	// Guest ACKs all remaining bytes -> inbound empty
	auto ack10 = make_tcp(106, host_isn + 11, 0x10, 16, nullptr, 0);
	stack.OnGuestFrame(ack10.data(), ack10.size(), 1310);
	assert(!stack.TcpHasPendingInbound(key));

	// High-water mark preserved across partial RTO retransmission:
	// send 3,000 bytes (3 MSS segments), trigger RTO with budget=1, then send
	// delayed cumulative ACK for all 3,000 bytes with zero receive window.
	std::vector<std::uint8_t> bulk(3000, 0x42);
	auto win_open = make_tcp(106, host_isn + 11, 0x10, 16384, nullptr, 0);
	stack.OnGuestFrame(win_open.data(), win_open.size(), 2000);
	assert(stack.InjectTcpData(key, bulk.data(), bulk.size(), 2000) == 3000);
	stack.TickTcp(2000, 10);
	assert(emitted.size() == 3);
	emitted.clear();
	// RTO fires with budget=1 -> rewinds host_next_seq, resends only 1,400 bytes.
	stack.TickTcp(2000 + UserNetStack::kTcpRtoMs + 10, 1);
	assert(emitted.size() == 1);
	emitted.clear();
	// Delayed cumulative ACK covering all 3,000 bytes with window=0 must be accepted!
	auto ack_all = make_tcp(106, host_isn + 11 + 3000, 0x10, 0, nullptr, 0);
	stack.OnGuestFrame(ack_all.data(), ack_all.size(), 2300);
	assert(!stack.TcpHasPendingInbound(key));

	// Zero-window persist probes: while guest advertises win=0 with buffered data,
	// emit periodic 1-byte probes until the guest ACKs and/or reopens its window.
	const std::uint32_t base_seq = host_isn + 11 + 3000;
	const std::uint8_t probe_msg[] = "PROBE!";
	assert(stack.InjectTcpData(key, probe_msg, 6, 2300) == 6);
	stack.TickTcp(2300, 10);
	assert(emitted.empty());
	stack.TickTcp(2300 + UserNetStack::kTcpZeroWinProbeMs, 10);
	assert(emitted.size() == 1);
	assert(read_be32(emitted[0].data() + 38) == base_seq);
	assert(emitted[0].size() == 60u); // padded min Ethernet frame
	assert(emitted[0][54] == 'P');
	assert(stack.TcpHasPendingInbound(key));
	emitted.clear();
	// Guest still advertises win=0 without accepting the probe byte -> probe again.
	auto keep_zero = make_tcp(106, base_seq, 0x10, 0, nullptr, 0);
	stack.OnGuestFrame(keep_zero.data(), keep_zero.size(), 2900);
	stack.TickTcp(2300 + 2 * UserNetStack::kTcpZeroWinProbeMs, 10);
	assert(emitted.size() == 1);
	assert(read_be32(emitted[0].data() + 38) == base_seq);
	assert(emitted[0][54] == 'P');
	emitted.clear();
	// Guest accepts the 1-byte probe and reopens window -> sends remaining "ROBE!".
	auto reopen_accepted = make_tcp(106, base_seq + 1, 0x10, 16, nullptr, 0);
	stack.OnGuestFrame(reopen_accepted.data(), reopen_accepted.size(), 3400);
	stack.TickTcp(3400, 10);
	assert(emitted.size() == 1);
	assert(read_be32(emitted[0].data() + 38) == base_seq + 1);
	assert(std::memcmp(emitted[0].data() + 54, "ROBE!", 5) == 0);
	emitted.clear();
	auto ack_probe_all = make_tcp(106, base_seq + 6, 0x10, 0, nullptr, 0);
	stack.OnGuestFrame(ack_probe_all.data(), ack_probe_all.size(), 3500);
	assert(!stack.TcpHasPendingInbound(key));

	// Guest drops the probe byte and reopens window -> sends full buffered payload.
	const std::uint32_t base_seq2 = base_seq + 6;
	const std::uint8_t xy[] = "XY";
	assert(stack.InjectTcpData(key, xy, 2, 3500) == 2);
	stack.TickTcp(3500 + UserNetStack::kTcpZeroWinProbeMs, 10);
	assert(emitted.size() == 1);
	assert(read_be32(emitted[0].data() + 38) == base_seq2);
	assert(emitted[0][54] == 'X');
	emitted.clear();
	auto reopen_dropped = make_tcp(106, base_seq2, 0x10, 16, nullptr, 0);
	stack.OnGuestFrame(reopen_dropped.data(), reopen_dropped.size(), 4100);
	stack.TickTcp(4100, 10);
	assert(emitted.size() == 1);
	assert(read_be32(emitted[0].data() + 38) == base_seq2);
	assert(std::memcmp(emitted[0].data() + 54, "XY", 2) == 0);
	emitted.clear();
	auto ack_xy = make_tcp(106, base_seq2 + 2, 0x10, 16, nullptr, 0);
	stack.OnGuestFrame(ack_xy.data(), ack_xy.size(), 4200);
	assert(!stack.TcpHasPendingInbound(key));

	std::cout << "[PASS] TCP windowing, RTO retransmit, partial ACK, FIN deferral\n";
}

} // namespace

int main()
{
	TestConfigValidation();
	TestNetWindowRings();
	TestIpxEthernetCodec();
	TestDosboxIpxHub();
	TestUserNetStack();
	TestTcpWindowingRetransmitAndPartialAck();
	std::cout << "ALL pc386_net_test CHECKS PASSED\n";
	return 0;
}
