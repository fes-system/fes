// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_net_service.hpp"

#include <arpa/inet.h>
#include <cassert>
#include <chrono>
#include <cstring>
#include <iostream>
#include <netinet/in.h>
#include <sys/socket.h>
#include <thread>
#include <unistd.h>
#include <vector>

namespace {

using namespace mister::native;

class FakeWindowOperations final : public MenuWindowOperations {
public:
	std::vector<std::uint8_t> memory;

	explicit FakeWindowOperations(std::size_t size) : memory(size, 0) {}

	mister::Error Grant(std::uint64_t, std::uint64_t bytes, int* fd) override
	{
		if (bytes > memory.size()) return {mister::ErrorCode::io_failed, "out of range"};
		*fd = 88;
		return {};
	}
	mister::Error GrantReadWriteNc(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		return Grant(offset, bytes, fd);
	}
	mister::Error Map(int, std::size_t bytes, void** mapping) override
	{
		if (bytes > memory.size()) return {mister::ErrorCode::io_failed, "out of range"};
		*mapping = memory.data();
		return {};
	}
	void Unmap(void*, std::size_t) override {}
	mister::Error Clean(int, std::uint64_t, std::uint32_t, std::uint32_t, std::uint32_t) override { return {}; }
	mister::Error Revoke(int) override { return {}; }
	mister::Error Duplicate(int fd, int* copy) override { *copy = fd; return {}; }
	void Close(int) override {}
};

struct MemoryDiskWindow {
	FakeWindowOperations ops;
	DiskWindow win;
	MemoryDiskWindow() : ops(generated::FesPc386NetWindowBytes), win(ops) {}
	DiskWindow* operator&() { return &win; }

	std::uint64_t Read64(std::size_t off) const {
		std::uint64_t v = 0;
		std::memcpy(&v, ops.memory.data() + off, 8);
		return v;
	}
	void Write64(std::size_t off, std::uint64_t v) {
		std::memcpy(ops.memory.data() + off, &v, 8);
	}
	std::uint16_t ActiveGen() const {
		return static_cast<std::uint16_t>((Read64(generated::FesPc386NetHostCtlOffset) >> 32) & 0xFFFFu);
	}
	void GuestTx(std::uint32_t& tx_seq, const std::vector<std::uint8_t>& frame) {
		const std::uint16_t gen = ActiveGen();
		const std::size_t slot = tx_seq % generated::FesPc386NetTxRingSlots;
		const std::size_t off = generated::FesPc386NetTxRingOffset + slot * generated::FesPc386NetTxRingSlotBytes;
		Write64(off, static_cast<std::uint64_t>(frame.size()) | (static_cast<std::uint64_t>(tx_seq) << 32));
		std::memcpy(ops.memory.data() + off + 8, frame.data(), frame.size());
		++tx_seq;
		Write64(generated::FesPc386NetCoreTxProducedOffset,
			static_cast<std::uint64_t>(tx_seq) | (static_cast<std::uint64_t>(gen) << 32));
	}
	bool GuestRx(std::uint32_t& rx_seq, std::vector<std::uint8_t>* out, int timeout_ms = 2000) {
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
		while (std::chrono::steady_clock::now() < deadline) {
			const std::uint64_t word = Read64(generated::FesPc386NetHostRxProducedOffset);
			const std::uint32_t prod = static_cast<std::uint32_t>(word & 0xFFFFFFFFu);
			if (prod != rx_seq) {
				const std::size_t slot = rx_seq % generated::FesPc386NetRxRingSlots;
				const std::size_t off = generated::FesPc386NetRxRingOffset + slot * generated::FesPc386NetRxRingSlotBytes;
				const std::uint16_t len = static_cast<std::uint16_t>(Read64(off) & 0xFFFFu);
				out->assign(ops.memory.data() + off + 8, ops.memory.data() + off + 8 + len);
				++rx_seq;
				Write64(generated::FesPc386NetCoreRxConsumedOffset,
					static_cast<std::uint64_t>(rx_seq) | (static_cast<std::uint64_t>(ActiveGen()) << 32));
				return true;
			}
			std::this_thread::sleep_for(std::chrono::milliseconds(2));
		}
		return false;
	}
};

std::uint16_t ProbeFreeUdpPort()
{
	int fd = socket(AF_INET, SOCK_DGRAM, 0);
	assert(fd >= 0);
	struct sockaddr_in addr{};
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	addr.sin_port = 0;
	assert(bind(fd, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	socklen_t len = sizeof(addr);
	assert(getsockname(fd, reinterpret_cast<struct sockaddr*>(&addr), &len) == 0);
	std::uint16_t port = ntohs(addr.sin_port);
	close(fd);
	return port;
}

void WriteBe16(std::uint8_t* p, std::uint16_t v) {
	p[0] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
	p[1] = static_cast<std::uint8_t>(v & 0xFFu);
}

void WriteBe32(std::uint8_t* p, std::uint32_t v) {
	p[0] = static_cast<std::uint8_t>((v >> 24) & 0xFFu);
	p[1] = static_cast<std::uint8_t>((v >> 16) & 0xFFu);
	p[2] = static_cast<std::uint8_t>((v >> 8) & 0xFFu);
	p[3] = static_cast<std::uint8_t>(v & 0xFFu);
}

void TestNatLoopbackUdpAndTcp()
{
	// Start loopback UDP echo server
	int ufd = socket(AF_INET, SOCK_DGRAM, 0);
	assert(ufd >= 0);
	struct sockaddr_in uaddr{};
	uaddr.sin_family = AF_INET;
	uaddr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	assert(bind(ufd, reinterpret_cast<struct sockaddr*>(&uaddr), sizeof(uaddr)) == 0);
	socklen_t ulen = sizeof(uaddr);
	assert(getsockname(ufd, reinterpret_cast<struct sockaddr*>(&uaddr), &ulen) == 0);
	const std::uint16_t udp_port = ntohs(uaddr.sin_port);
	std::thread udp_srv([ufd]() {
		std::uint8_t b[2048];
		struct sockaddr_in from{};
		socklen_t flen = sizeof(from);
		ssize_t n = recvfrom(ufd, b, sizeof(b), 0, reinterpret_cast<struct sockaddr*>(&from), &flen);
		if (n > 0) (void)sendto(ufd, b, static_cast<std::size_t>(n), 0,
			reinterpret_cast<struct sockaddr*>(&from), flen);
		close(ufd);
	});

	// Start loopback TCP echo server
	int tfd = socket(AF_INET, SOCK_STREAM, 0);
	assert(tfd >= 0);
	struct sockaddr_in taddr{};
	taddr.sin_family = AF_INET;
	taddr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	assert(bind(tfd, reinterpret_cast<struct sockaddr*>(&taddr), sizeof(taddr)) == 0);
	assert(listen(tfd, 1) == 0);
	socklen_t tlen = sizeof(taddr);
	assert(getsockname(tfd, reinterpret_cast<struct sockaddr*>(&taddr), &tlen) == 0);
	const std::uint16_t tcp_port = ntohs(taddr.sin_port);
	std::thread tcp_srv([tfd]() {
		int c = accept(tfd, nullptr, nullptr);
		if (c >= 0) {
			std::uint8_t b[256];
			ssize_t n = recv(c, b, sizeof(b), 0);
			if (n > 0) (void)send(c, b, static_cast<std::size_t>(n), 0);
			close(c);
		}
		close(tfd);
	});

	MemoryDiskWindow win;
	Pc386NetService svc;
	mister::Pc386NetConfig cfg;
	cfg.mode = "nat";
	cfg.mac = "02:fe:53:11:22:33";
	assert(svc.Start(&win, cfg).ok());
	assert(svc.Running());

	std::uint32_t tx_seq = 0, rx_seq = 0;

	// UDP echo 16 bytes to 127.0.0.1:udp_port
	std::vector<std::uint8_t> udp(60, 0);
	WriteBe16(udp.data() + 12, 0x0800);
	udp[14] = 0x45; WriteBe16(udp.data() + 16, 44); udp[22] = 64; udp[23] = 17;
	std::memcpy(udp.data() + 26, UserNetStack::kGuestIp.data(), 4);
	udp[30] = 127; udp[31] = 0; udp[32] = 0; udp[33] = 1;
	WriteBe16(udp.data() + 34, 41000); WriteBe16(udp.data() + 36, udp_port); WriteBe16(udp.data() + 38, 24);
	std::memcpy(udp.data() + 42, "FES_UDP_ECHO_123", 16);
	win.GuestTx(tx_seq, udp);

	std::vector<std::uint8_t> rx;
	assert(win.GuestRx(rx_seq, &rx));
	assert(rx.size() >= 58 && std::memcmp(rx.data() + 42, "FES_UDP_ECHO_123", 16) == 0);

	// TCP SYN -> SYN-ACK -> data -> echoed data -> FIN
	std::vector<std::uint8_t> tcp(60, 0);
	WriteBe16(tcp.data() + 12, 0x0800);
	tcp[14] = 0x45; WriteBe16(tcp.data() + 16, 40); tcp[22] = 64; tcp[23] = 6;
	std::memcpy(tcp.data() + 26, UserNetStack::kGuestIp.data(), 4);
	tcp[30] = 127; tcp[31] = 0; tcp[32] = 0; tcp[33] = 1;
	WriteBe16(tcp.data() + 34, 42000); WriteBe16(tcp.data() + 36, tcp_port);
	WriteBe32(tcp.data() + 38, 5000);
	tcp[46] = 0x50; tcp[47] = 0x02; // SYN
	WriteBe16(tcp.data() + 48, 16384);
	win.GuestTx(tx_seq, tcp);
	assert(win.GuestRx(rx_seq, &rx) && (rx[47] & 0x12) == 0x12); // SYN-ACK

	std::vector<std::uint8_t> tdata(60, 0);
	WriteBe16(tdata.data() + 12, 0x0800);
	tdata[14] = 0x45; WriteBe16(tdata.data() + 16, 45); tdata[22] = 64; tdata[23] = 6;
	std::memcpy(tdata.data() + 26, UserNetStack::kGuestIp.data(), 4);
	tdata[30] = 127; tdata[31] = 0; tdata[32] = 0; tdata[33] = 1;
	WriteBe16(tdata.data() + 34, 42000); WriteBe16(tdata.data() + 36, tcp_port);
	WriteBe32(tdata.data() + 38, 5001);
	tdata[46] = 0x50; tdata[47] = 0x18;
	WriteBe16(tdata.data() + 48, 16384);
	std::memcpy(tdata.data() + 54, "HELLO", 5);
	win.GuestTx(tx_seq, tdata);
	assert(win.GuestRx(rx_seq, &rx) && rx[47] == 0x10); // ACK
	assert(win.GuestRx(rx_seq, &rx) && std::memcmp(rx.data() + 54, "HELLO", 5) == 0);

	svc.Stop();
	udp_srv.join();
	tcp_srv.join();
	std::cout << "[PASS] NAT loopback UDP + TCP echo\n";
}

void TestIpxServerAndClientRoundTrip()
{
	const std::uint16_t hub_port = ProbeFreeUdpPort();
	MemoryDiskWindow win_srv, win_cli;
	Pc386NetService srv, cli;
	assert(srv.Start(&win_srv, {"ipx_server", "", hub_port, "02:fe:53:00:00:01"}).ok());
	assert(cli.Start(&win_cli, {"ipx_client", "127.0.0.1:" + std::to_string(hub_port), 0, "02:fe:53:00:00:02"}).ok());

	// Wait for client registration to bring link up.
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(3);
	while (std::chrono::steady_clock::now() < deadline && !cli.Stats().link_up) {
		std::this_thread::sleep_for(std::chrono::milliseconds(10));
	}
	assert(cli.Stats().link_up);

	// Client sends broadcast IPX frame; server's local guest receives it!
	std::uint32_t cli_tx = 0, srv_rx = 0;
	std::vector<std::uint8_t> eth(60, 0);
	std::memset(eth.data(), 0xFF, 6);
	eth[6] = 0x02; eth[7] = 0xFE; eth[8] = 0x53; eth[9] = 0x00; eth[10] = 0x00; eth[11] = 0x02;
	WriteBe16(eth.data() + 12, 0x8137);
	eth[14] = 0xFF; eth[15] = 0xFF;
	WriteBe16(eth.data() + 16, 46);
	std::memset(eth.data() + 24, 0xFF, 6);
	std::memcpy(eth.data() + 36, eth.data() + 6, 6);
	WriteBe16(eth.data() + 30, 0x4545);
	WriteBe16(eth.data() + 42, 0x4545);
	std::memcpy(eth.data() + 44, "FES_IPX_PING_01", 15);
	win_cli.GuestTx(cli_tx, eth);

	std::vector<std::uint8_t> rx;
	assert(win_srv.GuestRx(srv_rx, &rx));
	assert(std::memcmp(rx.data() + 44, "FES_IPX_PING_01", 15) == 0);

	cli.Stop();
	srv.Stop();
	std::cout << "[PASS] IPX server + client 2-node round-trip\n";
}

void TestUdpL2RoundTrip()
{
	const std::uint16_t p1 = ProbeFreeUdpPort();
	const std::uint16_t p2 = ProbeFreeUdpPort();
	MemoryDiskWindow w1, w2;
	Pc386NetService s1, s2;
	assert(s1.Start(&w1, {"udp_l2", "127.0.0.1:" + std::to_string(p2), p1, ""}).ok());
	assert(s2.Start(&w2, {"udp_l2", "127.0.0.1:" + std::to_string(p1), p2, ""}).ok());

	std::uint32_t tx1 = 0, rx2 = 0;
	std::vector<std::uint8_t> frame(64, 0x5A);
	w1.GuestTx(tx1, frame);
	std::vector<std::uint8_t> got;
	assert(w2.GuestRx(rx2, &got));
	assert(got == frame);

	s1.Stop();
	s2.Stop();
	std::cout << "[PASS] udp_l2 raw Ethernet bridge round-trip\n";
}

void TestNatTcpPayloadWithFin()
{
	int tfd = socket(AF_INET, SOCK_STREAM, 0);
	assert(tfd >= 0);
	struct sockaddr_in taddr{};
	taddr.sin_family = AF_INET;
	taddr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	assert(bind(tfd, reinterpret_cast<struct sockaddr*>(&taddr), sizeof(taddr)) == 0);
	assert(listen(tfd, 1) == 0);
	socklen_t tlen = sizeof(taddr);
	assert(getsockname(tfd, reinterpret_cast<struct sockaddr*>(&taddr), &tlen) == 0);
	const std::uint16_t tcp_port = ntohs(taddr.sin_port);
	std::string received;
	bool saw_eof = false;
	std::thread tcp_srv([tfd, &received, &saw_eof]() {
		int c = accept(tfd, nullptr, nullptr);
		if (c >= 0) {
			char b[256];
			for (;;) {
				ssize_t n = recv(c, b, sizeof(b), 0);
				if (n > 0) received.append(b, static_cast<std::size_t>(n));
				else { saw_eof = (n == 0); break; }
			}
			close(c);
		}
		close(tfd);
	});

	MemoryDiskWindow win;
	Pc386NetService svc;
	mister::Pc386NetConfig cfg;
	cfg.mode = "nat";
	cfg.mac = "02:fe:53:22:33:44";
	assert(svc.Start(&win, cfg).ok());

	std::uint32_t tx_seq = 0, rx_seq = 0;
	std::vector<std::uint8_t> rx;
	std::vector<std::uint8_t> syn(60, 0);
	WriteBe16(syn.data() + 12, 0x0800);
	syn[14] = 0x45; WriteBe16(syn.data() + 16, 40); syn[22] = 64; syn[23] = 6;
	std::memcpy(syn.data() + 26, UserNetStack::kGuestIp.data(), 4);
	syn[30] = 127; syn[31] = 0; syn[32] = 0; syn[33] = 1;
	WriteBe16(syn.data() + 34, 43000); WriteBe16(syn.data() + 36, tcp_port);
	WriteBe32(syn.data() + 38, 7000);
	syn[46] = 0x50; syn[47] = 0x02;
	WriteBe16(syn.data() + 48, 16384);
	win.GuestTx(tx_seq, syn);
	assert(win.GuestRx(rx_seq, &rx) && (rx[47] & 0x12) == 0x12);

	// Combined PSH+FIN+ACK with payload: must deliver all bytes before SHUT_WR EOF!
	const char msg[] = "FINAL_UPLOAD_BYTES";
	const std::size_t mlen = sizeof(msg) - 1;
	std::vector<std::uint8_t> pfin(54 + mlen, 0);
	WriteBe16(pfin.data() + 12, 0x0800);
	pfin[14] = 0x45; WriteBe16(pfin.data() + 16, static_cast<std::uint16_t>(40 + mlen));
	pfin[22] = 64; pfin[23] = 6;
	std::memcpy(pfin.data() + 26, UserNetStack::kGuestIp.data(), 4);
	pfin[30] = 127; pfin[31] = 0; pfin[32] = 0; pfin[33] = 1;
	WriteBe16(pfin.data() + 34, 43000); WriteBe16(pfin.data() + 36, tcp_port);
	WriteBe32(pfin.data() + 38, 7001);
	pfin[46] = 0x50; pfin[47] = 0x19; // PSH+FIN+ACK
	WriteBe16(pfin.data() + 48, 16384);
	std::memcpy(pfin.data() + 54, msg, mlen);
	win.GuestTx(tx_seq, pfin);

	tcp_srv.join();
	svc.Stop();
	assert(saw_eof);
	assert(received == "FINAL_UPLOAD_BYTES");
	std::cout << "[PASS] NAT TCP PSH+FIN drains payload before EOF\n";
}

void TestResolverShutdownSafety()
{
	MemoryDiskWindow win;
	Pc386NetService svc;
	for (int i = 0; i < 8; ++i) {
		assert(svc.Start(&win, {"ipx_client", "localhost:21300", 0, "02:fe:53:aa:bb:cc"}).ok());
		std::this_thread::sleep_for(std::chrono::milliseconds(2));
		svc.Stop();
	}
	std::cout << "[PASS] Concurrent resolver shutdown safety\n";
}

} // namespace

int main()
{
	TestNatLoopbackUdpAndTcp();
	TestNatTcpPayloadWithFin();
	TestResolverShutdownSafety();
	TestIpxServerAndClientRoundTrip();
	TestUdpL2RoundTrip();
	std::cout << "ALL pc386_net_service_test CHECKS PASSED\n";
	return 0;
}
