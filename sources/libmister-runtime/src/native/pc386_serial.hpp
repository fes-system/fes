// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/generated/fes_pc386_serial.hpp"

#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

namespace mister {
namespace native {

bool ValidatePc386SerialConfig(const Pc386SerialConfig& cfg, std::string* error_out = nullptr);

// Parses host:port or [ipv6]:port. When default_port != 0, allows omitting :port.
bool ParseSerialHostPort(const std::string& input, std::uint16_t default_port,
	std::string* host, std::uint16_t* port);

struct Pc386SerialStats {
	std::uint64_t tx_bytes = 0;
	std::uint64_t rx_bytes = 0;
	bool dtr = false;
	bool rts = false;
	bool cts = false;
	bool dsr = false;
	bool ri = false;
	bool dcd = false;
	bool tx_overflow = false;
	bool connected = false;
	bool gen_acked = false;
	std::string state = "off";
};

// Pure lock-free protocol view over the 64 KiB fes.fabric.pc386-serial DDR window.
// Performs zero OS syscalls.
class Pc386SerialWindow {
public:
	static constexpr std::size_t kRequiredRegionBytes = generated::FesPc386SerialWindowBytes;

	bool Init(std::uint8_t* window_base, std::size_t window_bytes, std::uint16_t gen,
		bool turbo_baud, bool cts, bool dsr, bool ri, bool dcd);
	void Shutdown();
	bool Active() const { return active_ && base_ != nullptr; }

	void SetModemLines(bool cts, bool dsr, bool ri, bool dcd);

	// Reads up to max_bytes from the core's TX ring and updates DTR/RTS/overflow/gen_acked.
	std::size_t PollTx(std::uint8_t* out, std::size_t max_bytes,
		bool* dtr_out = nullptr, bool* rts_out = nullptr,
		bool* overflow_out = nullptr, bool* gen_acked_out = nullptr);

	// Available slots in the core's RX ring.
	std::size_t RxSpace() const;

	// Writes up to RxSpace() bytes into the core's RX ring and advances HostRxProduced.
	std::size_t PushRx(const std::uint8_t* data, std::size_t len);

	Pc386SerialStats Stats() const;

private:
	std::uint64_t ReadWord64(std::size_t byte_offset) const;
	void WriteWord64(std::size_t byte_offset, std::uint64_t value);
	void WriteHostCtl();

	std::uint8_t* base_ = nullptr;
	std::size_t bytes_ = 0;
	std::uint16_t gen_ = 0;
	bool active_ = false;
	bool turbo_baud_ = false;
	bool cts_ = false;
	bool dsr_ = false;
	bool ri_ = false;
	bool dcd_ = false;
	bool last_dtr_ = false;
	bool last_rts_ = false;
	bool last_overflow_ = false;
	bool gen_acked_ = false;
	std::uint32_t tx_consumed_ = 0;
	std::uint32_t rx_produced_ = 0;
	std::uint64_t total_tx_bytes_ = 0;
	std::uint64_t total_rx_bytes_ = 0;
};

// Pure C++ Hayes AT command modem state machine (zero sockets / OS calls).
class HayesModem {
public:
	enum class State {
		command,
		dialing,
		ringing,
		online,
		online_command,
	};

	struct Actions {
		bool dial = false;
		std::string dial_host;
		std::uint16_t dial_port = 0;
		bool hangup = false;
		bool answer = false;
		std::vector<std::uint8_t> peer_tx;
		std::vector<std::uint8_t> guest_rx;
	};

	HayesModem();
	void Reset(std::uint64_t now_ms = 0);

	State state() const { return state_; }
	const char* StateName() const;

	// Processes bytes emitted by the DOS guest.
	void OnGuestTx(const std::uint8_t* data, std::size_t len, std::uint64_t now_ms, Actions* out);
	// Processes bytes received from the remote TCP peer.
	void OnPeerRx(const std::uint8_t* data, std::size_t len, std::uint64_t now_ms, Actions* out);
	// Advances guard-time escape detection and incoming RING cadence.
	void Tick(std::uint64_t now_ms, Actions* out);

	void OnConnected(std::uint64_t now_ms, Actions* out);
	void OnDisconnected(std::uint64_t now_ms, Actions* out);
	void OnIncomingCall(std::uint64_t now_ms, Actions* out);
	void OnDtrChanged(bool dtr, std::uint64_t now_ms, Actions* out);

	void ModemLines(bool* cts, bool* dsr, bool* ri, bool* dcd) const;

private:
	void SoftReset(std::uint64_t now_ms);
	void EmitResult(int numeric_code, const char* text, Actions* out);
	void EmitText(const std::string& text, Actions* out);
	void EmitGuestBytes(const std::uint8_t* data, std::size_t len, Actions* out);
	void ExecuteCommandLine(const std::string& line, std::uint64_t now_ms, Actions* out);
	void FlushEscapeBuffer(Actions* out);

	State state_ = State::command;
	bool echo_ = true;
	bool quiet_ = false;
	bool verbose_ = true;
	bool dcd_follows_carrier_ = true;
	int dtr_mode_ = 2; // 0=ignore, 1=online_command, 2=hangup
	bool last_dtr_ = true;

	std::uint8_t s_regs_[16];

	std::string cmd_buf_;
	std::string last_cmd_;
	bool saw_at_prefix_ = false;

	std::uint64_t last_guest_tx_ms_ = 0;
	bool have_guest_tx_ = false;
	std::size_t esc_count_ = 0;
	std::uint64_t esc_first_ms_ = 0;
	std::uint64_t esc_last_ms_ = 0;
	bool esc_armed_ = false;

	bool has_carrier_ = false;
	bool ring_active_ = false;
	int ring_count_ = 0;
	std::uint64_t next_ring_ms_ = 0;
	std::uint64_t ring_off_ms_ = 0;
};

} // namespace native
} // namespace mister
