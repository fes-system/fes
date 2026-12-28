// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_serial.hpp"

#include <cassert>
#include <cstring>
#include <iostream>
#include <string>
#include <vector>

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

namespace {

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

std::string BytesToString(const std::vector<std::uint8_t>& v)
{
	return std::string(reinterpret_cast<const char*>(v.data()), v.size());
}

void SendText(HayesModem& m, const std::string& s, std::uint64_t now_ms, HayesModem::Actions* act)
{
	m.OnGuestTx(reinterpret_cast<const std::uint8_t*>(s.data()), s.size(), now_ms, act);
}

void TestConfigValidation()
{
	Pc386SerialConfig c;
	c.mode = "off";
	assert(ValidatePc386SerialConfig(c));
	c.turbo_baud = true;
	assert(!ValidatePc386SerialConfig(c));
	c.turbo_baud = false;
	c.listen_port = 2323;
	assert(!ValidatePc386SerialConfig(c));
	c.listen_port = 0;
	c.remote = "127.0.0.1:2323";
	assert(!ValidatePc386SerialConfig(c));

	c = Pc386SerialConfig{"modem", "", 0, false};
	assert(ValidatePc386SerialConfig(c));
	c.listen_port = 2323;
	c.turbo_baud = true;
	assert(ValidatePc386SerialConfig(c));
	c.remote = "127.0.0.1:2323";
	assert(!ValidatePc386SerialConfig(c));

	c = Pc386SerialConfig{"tcp_client", "127.0.0.1:2323", 0, false};
	assert(ValidatePc386SerialConfig(c));
	c.remote = "[::1]:2323";
	assert(ValidatePc386SerialConfig(c));
	c.remote = "dosbox.local:5000";
	assert(ValidatePc386SerialConfig(c));
	c.remote = "127.0.0.1"; // missing port
	assert(!ValidatePc386SerialConfig(c));
	c.remote = "127.0.0.1:0";
	assert(!ValidatePc386SerialConfig(c));
	c.remote = "127.0.0.1:70000";
	assert(!ValidatePc386SerialConfig(c));
	c.remote = "127.0.0.1:23 23";
	assert(!ValidatePc386SerialConfig(c));
	c.remote = "127.0.0.1:2323";
	c.listen_port = 2324;
	assert(!ValidatePc386SerialConfig(c));

	c = Pc386SerialConfig{"tcp_listen", "", 2323, true};
	assert(ValidatePc386SerialConfig(c));
	c.listen_port = 0;
	assert(!ValidatePc386SerialConfig(c));
	c.listen_port = 2323;
	c.remote = "127.0.0.1:2323";
	assert(!ValidatePc386SerialConfig(c));

	c = Pc386SerialConfig{"bogus", "", 0, false};
	assert(!ValidatePc386SerialConfig(c));

	// ParseSerialHostPort with default port (modem ATD).
	std::string host;
	std::uint16_t port = 0;
	assert(ParseSerialHostPort("bbs.example.com", 23, &host, &port));
	assert(host == "bbs.example.com" && port == 23);
	assert(ParseSerialHostPort(" [::1]:6400 ", 23, &host, &port));
	assert(host == "::1" && port == 6400);
	assert(ParseSerialHostPort("10.0.0.2:5555", 23, &host, &port));
	assert(host == "10.0.0.2" && port == 5555);
	assert(!ParseSerialHostPort("", 23, &host, &port));
	assert(!ParseSerialHostPort(":2323", 23, &host, &port));
	assert(!ParseSerialHostPort("10.0.0.2:0023", 23, &host, &port));
}

void TestWindowRingAndModemBits()
{
	std::vector<std::uint8_t> mem(FesPc386SerialWindowBytes, 0xaa);
	Pc386SerialWindow win;
	assert(!win.Init(mem.data(), 1024, 1, false, false, false, false, false));
	assert(!win.Init(mem.data(), mem.size(), 0, false, false, false, false, false));
	assert(win.Init(mem.data(), mem.size(), 7, true, true, true, false, false));
	assert(win.Active());

	std::uint64_t ctl = ReadLe64(mem.data(), FesPc386SerialHostCtlOffset);
	assert((ctl & 0xffffffffu) == FesPc386SerialMagic);
	assert(((ctl >> 32) & 0xffffu) == 7u);
	std::uint32_t flags = static_cast<std::uint32_t>(ctl >> 48);
	assert((flags & FesPc386SerialHostCtlEnableBit) != 0);
	assert((flags & FesPc386SerialHostCtlCtsBit) != 0);
	assert((flags & FesPc386SerialHostCtlDsrBit) != 0);
	assert((flags & FesPc386SerialHostCtlRiBit) == 0);
	assert((flags & FesPc386SerialHostCtlDcdBit) == 0);
	assert((flags & FesPc386SerialHostCtlTurboBaudBit) != 0);

	// Update modem lines.
	win.SetModemLines(true, true, true, true);
	ctl = ReadLe64(mem.data(), FesPc386SerialHostCtlOffset);
	flags = static_cast<std::uint32_t>(ctl >> 48);
	assert((flags & FesPc386SerialHostCtlRiBit) != 0);
	assert((flags & FesPc386SerialHostCtlDcdBit) != 0);
	assert((flags & FesPc386SerialHostCtlTurboBaudBit) != 0);

	// Stale generation in CoreTxProduced must be ignored.
	WriteLe64(mem.data(), FesPc386SerialCoreTxProducedOffset, (6ull << 32) | 5ull);
	std::uint8_t buf[256];
	bool dtr = false, rts = false, ovf = false, ack = false;
	assert(win.PollTx(buf, sizeof(buf), &dtr, &rts, &ovf, &ack) == 0);
	assert(!ack);

	// TX ring wraparound: 2100 bytes > 2048 slots.
	std::uint32_t tx_prod = 0;
	std::vector<std::uint8_t> tx_got;
	for (int chunk = 0; chunk < 21; ++chunk) {
		for (int i = 0; i < 100; ++i) {
			const std::uint32_t slot = (tx_prod + static_cast<std::uint32_t>(i)) & (FesPc386SerialTxRingSlots - 1u);
			WriteLe64(mem.data(), FesPc386SerialTxRingOffset + slot * 8u, static_cast<std::uint64_t>((tx_prod + i) & 0xff));
		}
		tx_prod += 100u;
		const std::uint64_t core_flags = FesPc386SerialCoreTxProducedDtrBit | FesPc386SerialCoreTxProducedRtsBit;
		WriteLe64(mem.data(), FesPc386SerialCoreTxProducedOffset,
			(core_flags << 48) | (7ull << 32) | tx_prod);
		const std::size_t n = win.PollTx(buf, sizeof(buf), &dtr, &rts, &ovf, &ack);
		assert(n == 100 && ack && dtr && rts && !ovf);
		tx_got.insert(tx_got.end(), buf, buf + n);
	}
	assert(tx_got.size() == 2100);
	for (std::size_t i = 0; i < tx_got.size(); ++i) {
		assert(tx_got[i] == static_cast<std::uint8_t>(i & 0xff));
	}
	assert((ReadLe64(mem.data(), FesPc386SerialHostTxConsumedOffset) & 0xffffffffu) == 2100u);

	// RX ring backpressure + wraparound.
	assert(win.RxSpace() == FesPc386SerialRxRingSlots);
	std::vector<std::uint8_t> fill(FesPc386SerialRxRingSlots + 100, 0x5a);
	assert(win.PushRx(fill.data(), fill.size()) == FesPc386SerialRxRingSlots);
	assert(win.RxSpace() == 0);
	assert(win.PushRx(fill.data(), 10) == 0);
	// Core consumes 200 bytes.
	WriteLe64(mem.data(), FesPc386SerialCoreRxConsumedOffset, (7ull << 32) | 200ull);
	assert(win.RxSpace() == 200);
	std::vector<std::uint8_t> wrap(200);
	for (std::size_t i = 0; i < wrap.size(); ++i) wrap[i] = static_cast<std::uint8_t>(i);
	assert(win.PushRx(wrap.data(), wrap.size()) == 200);
	assert(win.RxSpace() == 0);
	for (std::size_t i = 0; i < wrap.size(); ++i) {
		assert((ReadLe64(mem.data(), FesPc386SerialRxRingOffset + i * 8u) & 0xffu) == i);
	}
	assert(win.Stats().rx_bytes == FesPc386SerialRxRingSlots + 200);
	assert(win.Stats().tx_bytes == 2100);

	win.Shutdown();
	assert(!win.Active());
	assert(ReadLe64(mem.data(), FesPc386SerialHostCtlOffset) == 0);
}

void TestHayesModem()
{
	HayesModem m;
	HayesModem::Actions act;
	bool cts = false, dsr = false, ri = false, dcd = false;

	// Basic AT.
	SendText(m, "AT\r", 0, &act);
	assert(BytesToString(act.guest_rx).find("OK") != std::string::npos);

	// Compound DOS game init string: echo off (after echoing this line), verbose on, quiet off, S0=0.
	act = {};
	SendText(m, "AT&F0E0V1Q0S0=0&C1&D2&K3\r", 10, &act);
	assert(BytesToString(act.guest_rx) == "AT&F0E0V1Q0S0=0&C1&D2&K3\r\r\nOK\r\n");

	// Query S12 default (50 * 20ms = 1000ms); echo is now off.
	act = {};
	SendText(m, "ATS12?\r", 20, &act);
	assert(BytesToString(act.guest_rx) == "\r\n050\r\n\r\nOK\r\n");

	// Dial abort on keypress.
	act = {};
	SendText(m, "ATDT 127.0.0.1:2323\r", 30, &act);
	assert(act.dial && act.dial_host == "127.0.0.1" && act.dial_port == 2323);
	assert(m.state() == HayesModem::State::dialing);
	act = {};
	SendText(m, "x", 40, &act);
	assert(act.hangup && m.state() == HayesModem::State::command);
	assert(BytesToString(act.guest_rx).find("NO CARRIER") != std::string::npos);

	// Successful dial -> online -> data passthrough.
	act = {};
	SendText(m, "ATDT127.0.0.1:2323\r", 100, &act);
	assert(act.dial && act.dial_host == "127.0.0.1" && act.dial_port == 2323);
	act = {};
	m.OnConnected(150, &act);
	assert(m.state() == HayesModem::State::online);
	assert(BytesToString(act.guest_rx).find("CONNECT 115200") != std::string::npos);
	m.ModemLines(&cts, &dsr, &ri, &dcd);
	assert(cts && dsr && !ri && dcd);

	// Interrupted "+++" sends literal bytes to peer instead of escaping.
	act = {};
	SendText(m, "+++x", 2000, &act);
	assert(m.state() == HayesModem::State::online);
	assert(BytesToString(act.peer_tx) == "+++x");

	// Valid "+++" escape with guard time before and after.
	act = {};
	SendText(m, "+++", 4000, &act);
	assert(act.peer_tx.empty() && m.state() == HayesModem::State::online);
	m.Tick(4500, &act);
	assert(m.state() == HayesModem::State::online); // guard time not elapsed
	m.Tick(5100, &act);
	assert(m.state() == HayesModem::State::online_command);
	assert(BytesToString(act.guest_rx).find("OK") != std::string::npos);

	// ATO resumes online.
	act = {};
	SendText(m, "ATO\r", 5200, &act);
	assert(m.state() == HayesModem::State::online);
	assert(BytesToString(act.guest_rx).find("CONNECT 115200") != std::string::npos);

	// DTR drop with AT&D2 hangs up.
	act = {};
	m.OnDtrChanged(true, 5250, &act);
	m.OnDtrChanged(false, 5300, &act);
	assert(act.hangup && m.state() == HayesModem::State::command);
	m.ModemLines(&cts, &dsr, &ri, &dcd);
	assert(!dcd);

	// Incoming call with manual ATA.
	act = {};
	m.OnIncomingCall(6000, &act);
	assert(m.state() == HayesModem::State::ringing);
	assert(BytesToString(act.guest_rx).find("RING") != std::string::npos);
	m.ModemLines(&cts, &dsr, &ri, &dcd);
	assert(ri && !dcd);
	act = {};
	SendText(m, "ATA\r", 6100, &act);
	assert(act.answer && m.state() == HayesModem::State::online);
	m.ModemLines(&cts, &dsr, &ri, &dcd);
	assert(!ri && dcd);
	act = {};
	m.OnDisconnected(6200, &act);
	assert(m.state() == HayesModem::State::command);
	assert(BytesToString(act.guest_rx).find("NO CARRIER") != std::string::npos);

	// Incoming call with ATS0=2 auto-answer.
	act = {};
	SendText(m, "ATS0=2\r", 7000, &act);
	assert(BytesToString(act.guest_rx).find("OK") != std::string::npos);
	act = {};
	m.OnIncomingCall(7100, &act);
	assert(m.state() == HayesModem::State::ringing);
	act = {};
	m.Tick(10200, &act);
	assert(act.answer && m.state() == HayesModem::State::online);
	assert(BytesToString(act.guest_rx).find("CONNECT 115200") != std::string::npos);

	// Escape from online, then ATZ hangs up and resets to command mode.
	act = {};
	SendText(m, "+++", 12000, &act);
	m.Tick(13100, &act);
	assert(m.state() == HayesModem::State::online_command);
	act = {};
	SendText(m, "ATZ\r", 13200, &act);
	assert(act.hangup && m.state() == HayesModem::State::command);
	// Dial target parsing preserves hostnames beginning with T, P, I, or W.
	const struct {
		const char* cmd;
		const char* host;
		std::uint16_t port;
	} dial_cases[] = {
		{"ATDT www.example.com:23\r", "www.example.com", 23},
		{"ATD www.example.com:23\r", "www.example.com", 23},
		{"ATDwww.example.com:23\r", "www.example.com", 23},
		{"ATDTbbs.example.com:23\r", "bbs.example.com", 23},
		{"ATDP test.example.com:23\r", "test.example.com", 23},
		{"ATDI 127.0.0.1:23\r", "127.0.0.1", 23},
		{"ATDT127.0.0.1:2323\r", "127.0.0.1", 2323},
		{"ATD i.example.com:23\r", "i.example.com", 23},
	};
	for (const auto& tc : dial_cases) {
		HayesModem dm;
		HayesModem::Actions dact;
		SendText(dm, tc.cmd, 0, &dact);
		assert(dact.dial && dact.dial_host == tc.host && dact.dial_port == tc.port);
	}

	// Incomplete escape sequences (1 or 2 '+' bytes) flush when guard time expires.
	for (const char* plus : {"+", "++"}) {
		HayesModem em;
		HayesModem::Actions eact;
		SendText(em, "ATE0S12=5\r", 0, &eact);
		eact = {};
		SendText(em, "ATDT 127.0.0.1:23\r", 10, &eact);
		eact = {};
		em.OnConnected(20, &eact);
		eact = {};
		SendText(em, plus, 200, &eact);
		assert(eact.peer_tx.empty() && em.state() == HayesModem::State::online);
		em.Tick(250, &eact);
		assert(eact.peer_tx.empty() && em.state() == HayesModem::State::online);
		em.Tick(350, &eact);
		assert(BytesToString(eact.peer_tx) == plus && em.state() == HayesModem::State::online);
	}

	// Numeric result mode (ATV0) and quiet mode (ATQ1).
	act = {};
	SendText(m, "ATE0V0\r", 13300, &act);
	assert(BytesToString(act.guest_rx) == "ATE0V0\r0\r");
	act = {};
	SendText(m, "ATQ1\r", 13400, &act);
	assert(act.guest_rx.empty());
}

} // namespace

int main()
{
	TestConfigValidation();
	TestWindowRingAndModemBits();
	TestHayesModem();
	std::cout << "pc386_serial_test PASS\n";
	return 0;
}
