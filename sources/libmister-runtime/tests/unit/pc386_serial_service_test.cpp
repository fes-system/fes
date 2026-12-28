// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_serial_service.hpp"

#include <arpa/inet.h>
#include <atomic>
#include <cassert>
#include <chrono>
#include <cstring>
#include <iostream>
#include <netinet/in.h>
#include <sys/socket.h>
#include <thread>
#include <unistd.h>
#include <vector>

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

namespace {

class FakeWindowOperations final : public MenuWindowOperations {
public:
	std::vector<std::uint8_t> memory;
	int rw_nc_grants = 0;
	std::uint64_t last_offset = 0;
	std::uint64_t last_bytes = 0;
	int unmaps = 0;
	int revokes = 0;
	int closes = 0;

	explicit FakeWindowOperations(std::size_t size) : memory(size, 0) {}

	Error Grant(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		last_offset = offset;
		last_bytes = bytes;
		if (bytes > memory.size()) return {ErrorCode::io_failed, "out of range"};
		*fd = 88;
		return {};
	}
	Error GrantReadWriteNc(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		++rw_nc_grants;
		return Grant(offset, bytes, fd);
	}
	Error Map(int, std::size_t bytes, void** mapping) override
	{
		if (bytes > memory.size()) return {ErrorCode::io_failed, "out of range"};
		*mapping = memory.data();
		return {};
	}
	void Unmap(void*, std::size_t) override { ++unmaps; }
	Error Clean(int, std::uint64_t, std::uint32_t, std::uint32_t, std::uint32_t) override { return {}; }
	Error Revoke(int) override { ++revokes; return {}; }
	Error Duplicate(int fd, int* copy) override { *copy = fd; return {}; }
	void Close(int) override { ++closes; }
};

std::uint64_t ReadLe64(const std::uint8_t* base, std::size_t off)
{
	std::uint64_t v = 0;
	std::memcpy(&v, base + off, 8);
	return v;
}

void WriteLe64(std::uint8_t* base, std::size_t off, std::uint64_t v)
{
	std::memcpy(base + off, &v, 8);
}

struct MockGuest {
	std::uint8_t* mem = nullptr;
	std::uint16_t gen = 0;
	std::uint32_t tx_prod = 0;
	std::uint32_t rx_cons = 0;

	explicit MockGuest(std::uint8_t* m) : mem(m)
	{
		const std::uint64_t ctl = ReadLe64(mem, FesPc386SerialHostCtlOffset);
		assert((ctl & 0xffffffffu) == FesPc386SerialMagic);
		gen = static_cast<std::uint16_t>((ctl >> 32) & 0xffffu);
		assert(gen != 0);
		WriteLe64(mem, FesPc386SerialCoreTxProducedOffset,
			(static_cast<std::uint64_t>(FesPc386SerialCoreTxProducedDtrBit | FesPc386SerialCoreTxProducedRtsBit) << 48) |
			(static_cast<std::uint64_t>(gen) << 32) | tx_prod);
		WriteLe64(mem, FesPc386SerialCoreRxConsumedOffset,
			(static_cast<std::uint64_t>(gen) << 32) | rx_cons);
	}

	bool Dcd() const
	{
		const std::uint64_t ctl = ReadLe64(mem, FesPc386SerialHostCtlOffset);
		return ((ctl >> 48) & FesPc386SerialHostCtlDcdBit) != 0;
	}

	void Send(const std::uint8_t* data, std::size_t len)
	{
		std::size_t sent = 0;
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(5);
		while (sent < len) {
			const std::uint32_t host_txc = static_cast<std::uint32_t>(
				ReadLe64(mem, FesPc386SerialHostTxConsumedOffset) & 0xffffffffu);
			const std::uint32_t used = tx_prod - host_txc;
			if (used >= FesPc386SerialTxRingSlots) {
				assert(std::chrono::steady_clock::now() < deadline);
				std::this_thread::sleep_for(std::chrono::milliseconds(1));
				continue;
			}
			const std::uint32_t slot = tx_prod & (FesPc386SerialTxRingSlots - 1u);
			WriteLe64(mem, FesPc386SerialTxRingOffset + slot * 8u, data[sent]);
			++tx_prod;
			++sent;
			WriteLe64(mem, FesPc386SerialCoreTxProducedOffset,
				(static_cast<std::uint64_t>(FesPc386SerialCoreTxProducedDtrBit | FesPc386SerialCoreTxProducedRtsBit) << 48) |
				(static_cast<std::uint64_t>(gen) << 32) | tx_prod);
		}
	}

	void SendString(const std::string& s)
	{
		Send(reinterpret_cast<const std::uint8_t*>(s.data()), s.size());
	}

	std::vector<std::uint8_t> DrainRx()
	{
		std::vector<std::uint8_t> out;
		const std::uint64_t word = ReadLe64(mem, FesPc386SerialHostRxProducedOffset);
		if (((word >> 32) & 0xffffu) != gen) return out;
		const std::uint32_t host_rxp = static_cast<std::uint32_t>(word & 0xffffffffu);
		while (rx_cons != host_rxp) {
			const std::uint32_t slot = rx_cons & (FesPc386SerialRxRingSlots - 1u);
			out.push_back(static_cast<std::uint8_t>(ReadLe64(mem, FesPc386SerialRxRingOffset + slot * 8u) & 0xffu));
			++rx_cons;
		}
		if (!out.empty()) {
			WriteLe64(mem, FesPc386SerialCoreRxConsumedOffset,
				(static_cast<std::uint64_t>(gen) << 32) | rx_cons);
		}
		return out;
	}

	std::string WaitForRxContains(const std::string& needle, int timeout_ms = 3000)
	{
		std::string acc;
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
		while (std::chrono::steady_clock::now() < deadline) {
			auto chunk = DrainRx();
			acc.append(reinterpret_cast<const char*>(chunk.data()), chunk.size());
			if (acc.find(needle) != std::string::npos) return acc;
			std::this_thread::sleep_for(std::chrono::milliseconds(2));
		}
		return acc;
	}
};

void TestNullModemTcpRoundTrip()
{
	FakeWindowOperations server_ops(FesPc386SerialWindowBytes);
	FakeWindowOperations client_ops(FesPc386SerialWindowBytes);
	DiskWindow server_win(server_ops);
	DiskWindow client_win(client_ops);
	Pc386SerialService server;
	Pc386SerialService client;

	// Pick an unused loopback port cleanly.
	int probe = socket(AF_INET, SOCK_STREAM, 0);
	assert(probe >= 0);
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	addr.sin_port = 0;
	assert(bind(probe, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	socklen_t alen = sizeof(addr);
	assert(getsockname(probe, reinterpret_cast<struct sockaddr*>(&addr), &alen) == 0);
	const std::uint16_t port = ntohs(addr.sin_port);
	close(probe);

	Pc386SerialConfig srv_cfg{"tcp_listen", "", port, true};
	assert(server.Start(&server_win, srv_cfg).ok());
	assert(server.BoundListenPort() == port);

	Pc386SerialConfig cli_cfg{"tcp_client", "127.0.0.1:" + std::to_string(port), 0, true};
	assert(client.Start(&client_win, cli_cfg).ok());

	MockGuest g_srv(server_ops.memory.data());
	MockGuest g_cli(client_ops.memory.data());

	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(3);
	while (!(server.Stats().connected && client.Stats().connected)) {
		assert(std::chrono::steady_clock::now() < deadline);
		std::this_thread::sleep_for(std::chrono::milliseconds(5));
	}
	assert(g_srv.Dcd() && g_cli.Dcd());

	// 8 KiB payload > 2048-slot ring, verifying zero drops.
	std::vector<std::uint8_t> payload(8192);
	for (std::size_t i = 0; i < payload.size(); ++i) payload[i] = static_cast<std::uint8_t>((i * 37u + 13u) & 0xffu);

	std::thread sender([&] { g_cli.Send(payload.data(), payload.size()); });
	std::vector<std::uint8_t> received;
	const auto rx_deadline = std::chrono::steady_clock::now() + std::chrono::seconds(5);
	while (received.size() < payload.size()) {
		auto chunk = g_srv.DrainRx();
		received.insert(received.end(), chunk.begin(), chunk.end());
		if (received.size() < payload.size()) {
			assert(std::chrono::steady_clock::now() < rx_deadline);
			std::this_thread::sleep_for(std::chrono::milliseconds(2));
		}
	}
	sender.join();
	assert(received == payload);

	server.Stop();
	client.Stop();
	assert(ReadLe64(server_ops.memory.data(), FesPc386SerialHostCtlOffset) == 0);
	assert(ReadLe64(client_ops.memory.data(), FesPc386SerialHostCtlOffset) == 0);
	assert(server_ops.rw_nc_grants == 1 && server_ops.unmaps == 1 && server_ops.revokes == 1 && server_ops.closes == 1);
}

void TestModemDialEchoEscapeHangup()
{
	// Start local loopback TCP echo server.
	int ls = socket(AF_INET, SOCK_STREAM, 0);
	assert(ls >= 0);
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	addr.sin_port = 0;
	assert(bind(ls, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	assert(listen(ls, 2) == 0);
	socklen_t alen = sizeof(addr);
	assert(getsockname(ls, reinterpret_cast<struct sockaddr*>(&addr), &alen) == 0);
	const std::uint16_t echo_port = ntohs(addr.sin_port);

	std::atomic<bool> stop_echo{false};
	std::thread echo_thread([&] {
		struct timeval tv{0, 50000};
		setsockopt(ls, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
		while (!stop_echo.load()) {
			int c = accept(ls, nullptr, nullptr);
			if (c < 0) continue;
			setsockopt(c, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
			char buf[256];
			while (!stop_echo.load()) {
				const ssize_t n = recv(c, buf, sizeof(buf), 0);
				if (n > 0) {
					(void)send(c, buf, static_cast<std::size_t>(n), 0);
				} else if (n == 0) {
					break;
				}
			}
			close(c);
		}
		close(ls);
	});

	FakeWindowOperations ops(FesPc386SerialWindowBytes);
	DiskWindow win(ops);
	Pc386SerialService service;
	Pc386SerialConfig cfg{"modem", "", 0, false};
	assert(service.Start(&win, cfg).ok());

	MockGuest guest(ops.memory.data());
	// Shorten guard time S12=5 (100 ms) so the unit test finishes quickly.
	guest.SendString("ATE0S12=5\r");
	assert(guest.WaitForRxContains("OK").find("OK") != std::string::npos);

	guest.SendString("ATDT 127.0.0.1:" + std::to_string(echo_port) + "\r");
	assert(guest.WaitForRxContains("CONNECT 115200").find("CONNECT 115200") != std::string::npos);
	assert(guest.Dcd());

	guest.SendString("HELLO_DOOM_SERIAL!");
	assert(guest.WaitForRxContains("HELLO_DOOM_SERIAL!").find("HELLO_DOOM_SERIAL!") != std::string::npos);

	// Guard wait -> "+++" -> guard wait -> OK -> ATH -> OK + DCD drop.
	std::this_thread::sleep_for(std::chrono::milliseconds(160));
	guest.SendString("+++");
	assert(guest.WaitForRxContains("OK").find("OK") != std::string::npos);
	guest.SendString("ATH\r");
	assert(guest.WaitForRxContains("OK").find("OK") != std::string::npos);
	std::this_thread::sleep_for(std::chrono::milliseconds(20));
	assert(!guest.Dcd());

	service.Stop();
	stop_echo.store(true);
	echo_thread.join();
}

void TestModemIncomingAutoAnswer()
{
	FakeWindowOperations ops(FesPc386SerialWindowBytes);
	DiskWindow win(ops);
	Pc386SerialService service;

	// Pick an ephemeral port.
	int probe = socket(AF_INET, SOCK_STREAM, 0);
	assert(probe >= 0);
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	addr.sin_port = 0;
	assert(bind(probe, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	socklen_t alen = sizeof(addr);
	assert(getsockname(probe, reinterpret_cast<struct sockaddr*>(&addr), &alen) == 0);
	const std::uint16_t port = ntohs(addr.sin_port);
	close(probe);

	Pc386SerialConfig cfg{"modem", "", port, false};
	assert(service.Start(&win, cfg).ok());

	MockGuest guest(ops.memory.data());
	guest.SendString("ATE0S0=1\r");
	assert(guest.WaitForRxContains("OK").find("OK") != std::string::npos);

	int peer = socket(AF_INET, SOCK_STREAM, 0);
	assert(peer >= 0);
	assert(connect(peer, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);

	const std::string banner = guest.WaitForRxContains("CONNECT 115200");
	assert(banner.find("RING") != std::string::npos);
	assert(banner.find("CONNECT 115200") != std::string::npos);
	assert(guest.Dcd());

	const char msg[] = "PING!";
	assert(send(peer, msg, 5, 0) == 5);
	assert(guest.WaitForRxContains("PING!").find("PING!") != std::string::npos);

	close(peer);
	assert(guest.WaitForRxContains("NO CARRIER").find("NO CARRIER") != std::string::npos);
	service.Stop();
}

void TestPendingIncomingCallDisconnect()
{
	FakeWindowOperations ops(FesPc386SerialWindowBytes);
	DiskWindow win(ops);
	Pc386SerialService service;

	// Pick an ephemeral port (listen_port=0 disables the modem listener).
	int probe = socket(AF_INET, SOCK_STREAM, 0);
	assert(probe >= 0);
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	addr.sin_port = 0;
	assert(bind(probe, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	socklen_t alen = sizeof(addr);
	assert(getsockname(probe, reinterpret_cast<struct sockaddr*>(&addr), &alen) == 0);
	const std::uint16_t port = ntohs(addr.sin_port);
	close(probe);

	Pc386SerialConfig cfg{"modem", "", port, false};
	assert(service.Start(&win, cfg).ok());
	assert(service.BoundListenPort() == port);

	MockGuest guest(ops.memory.data());
	guest.SendString("ATE0\r");
	assert(guest.WaitForRxContains("OK").find("OK") != std::string::npos);

	// Caller 1 connects, triggers RING, then disconnects before ATA.
	int caller1 = socket(AF_INET, SOCK_STREAM, 0);
	assert(caller1 >= 0);
	assert(connect(caller1, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	assert(guest.WaitForRxContains("RING").find("RING") != std::string::npos);
	assert(service.Stats().state == "ringing");

	close(caller1);
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
	while (service.Stats().state != "command") {
		assert(std::chrono::steady_clock::now() < deadline);
		std::this_thread::sleep_for(std::chrono::milliseconds(5));
	}

	// Caller 2 connects afterwards, is accepted, rings, and can be answered with ATA.
	int caller2 = socket(AF_INET, SOCK_STREAM, 0);
	assert(caller2 >= 0);
	assert(connect(caller2, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	assert(guest.WaitForRxContains("RING").find("RING") != std::string::npos);
	assert(service.Stats().state == "ringing");

	guest.SendString("ATA\r");
	assert(guest.WaitForRxContains("CONNECT 115200").find("CONNECT 115200") != std::string::npos);
	assert(guest.Dcd());

	const char msg[] = "OK2";
	assert(send(caller2, msg, 3, 0) == 3);
	assert(guest.WaitForRxContains("OK2").find("OK2") != std::string::npos);
	close(caller2);
	service.Stop();
}

void TestModemAsyncHostnameAndFastStop()
{
	// Verify non-numeric hostname ("localhost") resolves asynchronously and connects.
	int ls = socket(AF_INET, SOCK_STREAM, 0);
	assert(ls >= 0);
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
	addr.sin_port = 0;
	assert(bind(ls, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) == 0);
	assert(listen(ls, 1) == 0);
	socklen_t alen = sizeof(addr);
	assert(getsockname(ls, reinterpret_cast<struct sockaddr*>(&addr), &alen) == 0);
	const std::uint16_t port = ntohs(addr.sin_port);

	std::atomic<bool> accepted{false};
	std::thread server_thread([&] {
		int c = accept(ls, nullptr, nullptr);
		if (c >= 0) {
			accepted.store(true);
			std::this_thread::sleep_for(std::chrono::milliseconds(50));
			close(c);
		}
		close(ls);
	});

	FakeWindowOperations ops(FesPc386SerialWindowBytes);
	DiskWindow win(ops);
	Pc386SerialService service;
	Pc386SerialConfig cfg{"modem", "", 0, false};
	assert(service.Start(&win, cfg).ok());

	MockGuest guest(ops.memory.data());
	guest.SendString("ATE0\r");
	assert(guest.WaitForRxContains("OK").find("OK") != std::string::npos);

	guest.SendString("ATDT localhost:" + std::to_string(port) + "\r");
	assert(guest.WaitForRxContains("CONNECT 115200").find("CONNECT 115200") != std::string::npos);
	assert(accepted.load());
	service.Stop();
	server_thread.join();

	// Verify Stop() returns promptly even while a non-numeric hostname dial is in flight.
	FakeWindowOperations ops2(FesPc386SerialWindowBytes);
	DiskWindow win2(ops2);
	Pc386SerialService service2;
	assert(service2.Start(&win2, cfg).ok());
	MockGuest guest2(ops2.memory.data());
	guest2.SendString("ATE0\r");
	assert(guest2.WaitForRxContains("OK").find("OK") != std::string::npos);
	guest2.SendString("ATDT nonexistent.invalid:23\r");
	std::this_thread::sleep_for(std::chrono::milliseconds(10));
	const auto t0 = std::chrono::steady_clock::now();
	service2.Stop();
	const auto elapsed_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
		std::chrono::steady_clock::now() - t0).count();
	assert(elapsed_ms < 200);
}

} // namespace

int main()
{
	TestNullModemTcpRoundTrip();
	TestModemDialEchoEscapeHangup();
	TestModemIncomingAutoAnswer();
	TestPendingIncomingCallDisconnect();
	TestModemAsyncHostnameAndFastStop();
	std::cout << "pc386_serial_service_test PASS\n";
	return 0;
}
