// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_serial.hpp"

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cstring>

namespace mister {
namespace native {

namespace {

inline void DmaReadBarrier()
{
#if defined(__arm__) || defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_acquire);
#endif
}

inline void DmaWriteBarrier()
{
#if defined(__arm__) || defined(__aarch64__)
	asm volatile("dsb sy" ::: "memory");
#else
	std::atomic_thread_fence(std::memory_order_release);
#endif
}

inline std::uint64_t PackHostCtl(std::uint16_t gen, bool enable, bool cts, bool dsr,
	bool ri, bool dcd, bool turbo_baud)
{
	std::uint64_t v = static_cast<std::uint64_t>(generated::FesPc386SerialMagic);
	v |= static_cast<std::uint64_t>(gen) << 32;
	std::uint32_t flags = 0;
	if (enable) flags |= generated::FesPc386SerialHostCtlEnableBit;
	if (cts) flags |= generated::FesPc386SerialHostCtlCtsBit;
	if (dsr) flags |= generated::FesPc386SerialHostCtlDsrBit;
	if (ri) flags |= generated::FesPc386SerialHostCtlRiBit;
	if (dcd) flags |= generated::FesPc386SerialHostCtlDcdBit;
	if (turbo_baud) flags |= generated::FesPc386SerialHostCtlTurboBaudBit;
	v |= static_cast<std::uint64_t>(flags) << 48;
	return v;
}

inline std::uint64_t PackGenCursor(std::uint16_t gen, std::uint32_t cursor)
{
	return static_cast<std::uint64_t>(cursor) | (static_cast<std::uint64_t>(gen) << 32);
}

bool HasInvalidHostChar(const std::string& s)
{
	for (unsigned char c : s) {
		if (c <= 0x20 || c >= 0x7f) return true;
	}
	return false;
}

bool ParsePortNumber(const std::string& s, std::uint16_t* out)
{
	if (s.empty() || s.size() > 5) return false;
	if (s.size() > 1 && s[0] == '0') return false;
	std::uint32_t val = 0;
	for (unsigned char c : s) {
		if (!std::isdigit(c)) return false;
		val = val * 10u + static_cast<std::uint32_t>(c - '0');
	}
	if (val < 1u || val > 65535u) return false;
	*out = static_cast<std::uint16_t>(val);
	return true;
}

std::string TrimSpaces(const std::string& s)
{
	std::size_t begin = 0;
	while (begin < s.size() && (s[begin] == ' ' || s[begin] == '\t')) ++begin;
	std::size_t end = s.size();
	while (end > begin && (s[end - 1] == ' ' || s[end - 1] == '\t')) --end;
	return s.substr(begin, end - begin);
}

bool ParseNumberAt(const std::string& s, std::size_t* pos, int* out, bool* has_digits)
{
	std::size_t i = *pos;
	int val = 0;
	bool digits = false;
	while (i < s.size() && std::isdigit(static_cast<unsigned char>(s[i]))) {
		digits = true;
		if (val < 100000) {
			val = val * 10 + (s[i] - '0');
		}
		++i;
	}
	*pos = i;
	if (out) *out = val;
	if (has_digits) *has_digits = digits;
	return digits;
}

} // namespace

bool ParseSerialHostPort(const std::string& raw, std::uint16_t default_port,
	std::string* host, std::uint16_t* port)
{
	const std::string input = TrimSpaces(raw);
	if (input.empty() || HasInvalidHostChar(input)) return false;

	std::string parsed_host;
	std::uint16_t parsed_port = default_port;

	if (input.front() == '[') {
		const std::size_t close = input.find(']');
		if (close == std::string::npos || close <= 1) return false;
		parsed_host = input.substr(1, close - 1);
		if (parsed_host.find('[') != std::string::npos || parsed_host.find(']') != std::string::npos) {
			return false;
		}
		if (close + 1 == input.size()) {
			if (default_port == 0) return false;
		} else {
			if (input[close + 1] != ':') return false;
			if (!ParsePortNumber(input.substr(close + 2), &parsed_port)) return false;
		}
	} else {
		const std::size_t colon = input.rfind(':');
		if (colon == std::string::npos) {
			if (default_port == 0) return false;
			parsed_host = input;
		} else {
			if (input.find(':') != colon) return false; // Unbracketed IPv6 ambiguous with port.
			parsed_host = input.substr(0, colon);
			if (!ParsePortNumber(input.substr(colon + 1), &parsed_port)) return false;
		}
	}

	if (parsed_host.empty() || HasInvalidHostChar(parsed_host)) return false;
	if (parsed_port == 0) return false;
	if (host) *host = parsed_host;
	if (port) *port = parsed_port;
	return true;
}

bool ValidatePc386SerialConfig(const Pc386SerialConfig& cfg, std::string* error_out)
{
	auto fail = [error_out](const char* msg) {
		if (error_out) *error_out = msg;
		return false;
	};
	if (cfg.mode == "off") {
		if (!cfg.remote.empty() || cfg.listen_port != 0 || cfg.turbo_baud) {
			return fail("serial mode 'off' cannot set remote, listen_port, or turbo_baud");
		}
		return true;
	}
	if (cfg.mode == "modem") {
		if (!cfg.remote.empty()) {
			return fail("serial mode 'modem' cannot set remote");
		}
		return true;
	}
	if (cfg.mode == "tcp_client") {
		if (cfg.listen_port != 0) {
			return fail("serial mode 'tcp_client' cannot set listen_port");
		}
		std::string host;
		std::uint16_t port = 0;
		if (!ParseSerialHostPort(cfg.remote, 0, &host, &port)) {
			return fail("serial mode 'tcp_client' requires valid remote host:port");
		}
		return true;
	}
	if (cfg.mode == "tcp_listen") {
		if (!cfg.remote.empty()) {
			return fail("serial mode 'tcp_listen' cannot set remote");
		}
		if (cfg.listen_port == 0) {
			return fail("serial mode 'tcp_listen' requires listen_port >= 1");
		}
		return true;
	}
	return fail("serial mode must be one of: off, modem, tcp_client, tcp_listen");
}

std::uint64_t Pc386SerialWindow::ReadWord64(std::size_t byte_offset) const
{
	const auto* ptr = reinterpret_cast<const volatile std::uint64_t*>(base_ + byte_offset);
	const std::uint64_t val = *ptr;
	DmaReadBarrier();
	return val;
}

void Pc386SerialWindow::WriteWord64(std::size_t byte_offset, std::uint64_t value)
{
	DmaWriteBarrier();
	auto* ptr = reinterpret_cast<volatile std::uint64_t*>(base_ + byte_offset);
	*ptr = value;
}

void Pc386SerialWindow::WriteHostCtl()
{
	WriteWord64(generated::FesPc386SerialControlOffset + generated::FesPc386SerialHostCtlOffset,
		PackHostCtl(gen_, active_, cts_, dsr_, ri_, dcd_, turbo_baud_));
}

bool Pc386SerialWindow::Init(std::uint8_t* window_base, std::size_t window_bytes,
	std::uint16_t gen, bool turbo_baud, bool cts, bool dsr, bool ri, bool dcd)
{
	if (!window_base || window_bytes < kRequiredRegionBytes || gen == 0u) {
		return false;
	}
	base_ = window_base;
	bytes_ = window_bytes;
	gen_ = gen;
	turbo_baud_ = turbo_baud;
	cts_ = cts;
	dsr_ = dsr;
	ri_ = ri;
	dcd_ = dcd;
	last_dtr_ = false;
	last_rts_ = false;
	last_overflow_ = false;
	gen_acked_ = false;
	tx_consumed_ = 0;
	rx_produced_ = 0;
	total_tx_bytes_ = 0;
	total_rx_bytes_ = 0;

	std::memset(base_ + generated::FesPc386SerialControlOffset, 0, 0x100u);
	WriteWord64(generated::FesPc386SerialControlOffset + generated::FesPc386SerialHostTxConsumedOffset,
		PackGenCursor(gen_, 0u));
	WriteWord64(generated::FesPc386SerialControlOffset + generated::FesPc386SerialHostRxProducedOffset,
		PackGenCursor(gen_, 0u));
	active_ = true;
	WriteHostCtl();
	return true;
}

void Pc386SerialWindow::Shutdown()
{
	if (base_) {
		active_ = false;
		WriteWord64(generated::FesPc386SerialControlOffset + generated::FesPc386SerialHostCtlOffset, 0u);
	}
	base_ = nullptr;
	bytes_ = 0;
	gen_ = 0;
	gen_acked_ = false;
	cts_ = dsr_ = ri_ = dcd_ = false;
	last_dtr_ = last_rts_ = last_overflow_ = false;
}

void Pc386SerialWindow::SetModemLines(bool cts, bool dsr, bool ri, bool dcd)
{
	if (!Active()) return;
	if (cts == cts_ && dsr == dsr_ && ri == ri_ && dcd == dcd_) return;
	cts_ = cts;
	dsr_ = dsr;
	ri_ = ri;
	dcd_ = dcd;
	WriteHostCtl();
}

std::size_t Pc386SerialWindow::PollTx(std::uint8_t* out, std::size_t max_bytes,
	bool* dtr_out, bool* rts_out, bool* overflow_out, bool* gen_acked_out)
{
	if (!Active()) {
		if (dtr_out) *dtr_out = false;
		if (rts_out) *rts_out = false;
		if (overflow_out) *overflow_out = false;
		if (gen_acked_out) *gen_acked_out = false;
		return 0;
	}
	const std::uint64_t txp_word = ReadWord64(
		generated::FesPc386SerialControlOffset + generated::FesPc386SerialCoreTxProducedOffset);
	const auto core_gen = static_cast<std::uint16_t>((txp_word >> 32) & 0xffffu);
	if (core_gen != gen_) {
		if (dtr_out) *dtr_out = last_dtr_;
		if (rts_out) *rts_out = last_rts_;
		if (overflow_out) *overflow_out = last_overflow_;
		if (gen_acked_out) *gen_acked_out = false;
		return 0;
	}
	gen_acked_ = true;
	const auto tx_produced = static_cast<std::uint32_t>(txp_word & 0xffffffffu);
	const auto flags = static_cast<std::uint32_t>((txp_word >> 48) & 0xffffu);
	last_dtr_ = (flags & generated::FesPc386SerialCoreTxProducedDtrBit) != 0u;
	last_rts_ = (flags & generated::FesPc386SerialCoreTxProducedRtsBit) != 0u;
	last_overflow_ = (flags & generated::FesPc386SerialCoreTxProducedTxOverflowBit) != 0u;

	if (dtr_out) *dtr_out = last_dtr_;
	if (rts_out) *rts_out = last_rts_;
	if (overflow_out) *overflow_out = last_overflow_;
	if (gen_acked_out) *gen_acked_out = true;

	std::uint32_t available = tx_produced - tx_consumed_;
	if (available > generated::FesPc386SerialTxRingSlots) {
		available = generated::FesPc386SerialTxRingSlots;
		tx_consumed_ = tx_produced - available;
	}
	const std::size_t to_read = std::min<std::size_t>(available, max_bytes);
	if (to_read == 0u || !out) {
		return 0;
	}

	const std::uint32_t mask = generated::FesPc386SerialTxRingSlots - 1u;
	for (std::size_t i = 0; i < to_read; ++i) {
		const std::uint32_t slot = (tx_consumed_ + static_cast<std::uint32_t>(i)) & mask;
		const std::uint64_t word = ReadWord64(
			generated::FesPc386SerialTxRingOffset + static_cast<std::size_t>(slot) * 8u);
		out[i] = static_cast<std::uint8_t>(word & 0xffu);
	}
	tx_consumed_ += static_cast<std::uint32_t>(to_read);
	total_tx_bytes_ += to_read;
	WriteWord64(generated::FesPc386SerialControlOffset + generated::FesPc386SerialHostTxConsumedOffset,
		PackGenCursor(gen_, tx_consumed_));
	return to_read;
}

std::size_t Pc386SerialWindow::RxSpace() const
{
	if (!Active()) return 0;
	const std::uint64_t rxc_word = ReadWord64(
		generated::FesPc386SerialControlOffset + generated::FesPc386SerialCoreRxConsumedOffset);
	const auto core_gen = static_cast<std::uint16_t>((rxc_word >> 32) & 0xffffu);
	const std::uint32_t rx_consumed = (core_gen == gen_)
		? static_cast<std::uint32_t>(rxc_word & 0xffffffffu)
		: 0u;
	const std::uint32_t used = rx_produced_ - rx_consumed;
	if (used >= generated::FesPc386SerialRxRingSlots) return 0;
	return generated::FesPc386SerialRxRingSlots - used;
}

std::size_t Pc386SerialWindow::PushRx(const std::uint8_t* data, std::size_t len)
{
	if (!Active() || !data || len == 0u) return 0;
	const std::size_t space = RxSpace();
	const std::size_t to_write = std::min(space, len);
	if (to_write == 0u) return 0;

	const std::uint32_t mask = generated::FesPc386SerialRxRingSlots - 1u;
	for (std::size_t i = 0; i < to_write; ++i) {
		const std::uint32_t slot = (rx_produced_ + static_cast<std::uint32_t>(i)) & mask;
		WriteWord64(generated::FesPc386SerialRxRingOffset + static_cast<std::size_t>(slot) * 8u,
			static_cast<std::uint64_t>(data[i]));
	}
	rx_produced_ += static_cast<std::uint32_t>(to_write);
	total_rx_bytes_ += to_write;
	WriteWord64(generated::FesPc386SerialControlOffset + generated::FesPc386SerialHostRxProducedOffset,
		PackGenCursor(gen_, rx_produced_));
	return to_write;
}

Pc386SerialStats Pc386SerialWindow::Stats() const
{
	Pc386SerialStats stats;
	stats.tx_bytes = total_tx_bytes_;
	stats.rx_bytes = total_rx_bytes_;
	stats.dtr = last_dtr_;
	stats.rts = last_rts_;
	stats.cts = cts_;
	stats.dsr = dsr_;
	stats.ri = ri_;
	stats.dcd = dcd_;
	stats.tx_overflow = last_overflow_;
	stats.gen_acked = gen_acked_;
	return stats;
}

HayesModem::HayesModem()
{
	Reset(0);
}

void HayesModem::Reset(std::uint64_t now_ms)
{
	SoftReset(now_ms);
	state_ = State::command;
	has_carrier_ = false;
	ring_active_ = false;
	ring_count_ = 0;
	next_ring_ms_ = 0;
	ring_off_ms_ = 0;
	last_dtr_ = true;
	last_cmd_.clear();
}

void HayesModem::SoftReset(std::uint64_t now_ms)
{
	echo_ = true;
	quiet_ = false;
	verbose_ = true;
	dcd_follows_carrier_ = true;
	dtr_mode_ = 2;
	std::memset(s_regs_, 0, sizeof(s_regs_));
	s_regs_[0] = 0;   // auto-answer rings (0 = disabled)
	s_regs_[2] = 43;  // escape character '+'
	s_regs_[7] = 50;  // wait time for carrier (seconds)
	s_regs_[12] = 50; // guard time in 20 ms units (1000 ms)
	cmd_buf_.clear();
	saw_at_prefix_ = false;
	esc_count_ = 0;
	esc_armed_ = false;
	esc_first_ms_ = 0;
	esc_last_ms_ = 0;
	last_guest_tx_ms_ = now_ms;
	have_guest_tx_ = false;
}

const char* HayesModem::StateName() const
{
	switch (state_) {
	case State::command: return "command";
	case State::dialing: return "dialing";
	case State::ringing: return "ringing";
	case State::online: return "online";
	case State::online_command: return "online_command";
	}
	return "unknown";
}

void HayesModem::EmitGuestBytes(const std::uint8_t* data, std::size_t len, Actions* out)
{
	if (!out || !data || len == 0u) return;
	out->guest_rx.insert(out->guest_rx.end(), data, data + len);
}

void HayesModem::EmitText(const std::string& text, Actions* out)
{
	EmitGuestBytes(reinterpret_cast<const std::uint8_t*>(text.data()), text.size(), out);
}

void HayesModem::EmitResult(int numeric_code, const char* text, Actions* out)
{
	if (quiet_) return;
	if (verbose_) {
		std::string s = "\r\n";
		s += text;
		s += "\r\n";
		EmitText(s, out);
	} else {
		std::string s = std::to_string(numeric_code);
		s += "\r";
		EmitText(s, out);
	}
}

void HayesModem::FlushEscapeBuffer(Actions* out)
{
	if (esc_count_ == 0u) return;
	const std::uint8_t esc_ch = s_regs_[2];
	if (out) {
		for (std::size_t i = 0; i < esc_count_; ++i) {
			out->peer_tx.push_back(esc_ch);
		}
	}
	esc_count_ = 0;
	esc_armed_ = false;
}

void HayesModem::OnGuestTx(const std::uint8_t* data, std::size_t len,
	std::uint64_t now_ms, Actions* out)
{
	if (!data || len == 0u) return;
	const std::uint64_t guard_ms = static_cast<std::uint64_t>(s_regs_[12]) * 20u;
	const std::uint8_t esc_ch = s_regs_[2];

	for (std::size_t i = 0; i < len; ++i) {
		const std::uint8_t ch = data[i];

		if (state_ == State::dialing) {
			// Any keypress during dialing aborts the call (standard Hayes behavior).
			state_ = State::command;
			has_carrier_ = false;
			if (out) out->hangup = true;
			EmitResult(3, "NO CARRIER", out);
			last_guest_tx_ms_ = now_ms;
			have_guest_tx_ = true;
			continue;
		}

		if (state_ == State::online) {
			const bool silent_before = !have_guest_tx_ || (now_ms >= last_guest_tx_ms_ && (now_ms - last_guest_tx_ms_) >= guard_ms);
			if (esc_ch != 0u && ch == esc_ch && (esc_count_ > 0u || silent_before)) {
				if (esc_count_ == 0u) {
					esc_count_ = 1u;
					esc_first_ms_ = now_ms;
					esc_last_ms_ = now_ms;
					esc_armed_ = false;
				} else if (esc_count_ < 3u && (now_ms - esc_last_ms_) < guard_ms) {
					++esc_count_;
					esc_last_ms_ = now_ms;
					if (esc_count_ == 3u) esc_armed_ = true;
				} else {
					FlushEscapeBuffer(out);
					if (out) out->peer_tx.push_back(ch);
				}
			} else {
				FlushEscapeBuffer(out);
				if (out) out->peer_tx.push_back(ch);
			}
			last_guest_tx_ms_ = now_ms;
			have_guest_tx_ = true;
			continue;
		}

		last_guest_tx_ms_ = now_ms;
		have_guest_tx_ = true;

		// Command, ringing, or online_command state.
		if (echo_) {
			EmitGuestBytes(&ch, 1u, out);
		}
		if (ch == '\r' || ch == '\n') {
			// Only execute on CR (or LF when buffer is non-empty and not preceded by CR).
			if (!cmd_buf_.empty()) {
				const std::string line = cmd_buf_;
				cmd_buf_.clear();
				ExecuteCommandLine(line, now_ms, out);
			}
			continue;
		}
		if (ch == '\b' || ch == 0x7fu) {
			if (!cmd_buf_.empty()) cmd_buf_.pop_back();
			continue;
		}
		// Detect immediate "A/" repeat without CR.
		if (cmd_buf_.size() == 1u && (cmd_buf_[0] == 'A' || cmd_buf_[0] == 'a') && ch == '/') {
			cmd_buf_.clear();
			if (!last_cmd_.empty()) {
				ExecuteCommandLine(last_cmd_, now_ms, out);
			} else {
				EmitResult(0, "OK", out);
			}
			continue;
		}
		if (cmd_buf_.size() < 256u) {
			cmd_buf_.push_back(static_cast<char>(ch));
		}
	}
}

void HayesModem::ExecuteCommandLine(const std::string& raw_line, std::uint64_t now_ms, Actions* out)
{
	std::string line = TrimSpaces(raw_line);
	if (line.size() < 2u) return;
	const char c0 = static_cast<char>(std::toupper(static_cast<unsigned char>(line[0])));
	const char c1 = static_cast<char>(std::toupper(static_cast<unsigned char>(line[1])));
	if (c0 != 'A' || c1 != 'T') {
		return;
	}
	last_cmd_ = line;
	saw_at_prefix_ = true;

	std::size_t pos = 2u;
	bool ok = true;
	bool emitted_result = false;

	while (pos < line.size()) {
		while (pos < line.size() && (line[pos] == ' ' || line[pos] == '\t')) ++pos;
		if (pos >= line.size()) break;

		const char ch = static_cast<char>(std::toupper(static_cast<unsigned char>(line[pos])));
		++pos;

		if (ch == 'D') {
			// Consume at most one optional dial modifier directly following 'D'
			// so hostnames beginning with T, P, I, or W remain intact.
			if (pos < line.size()) {
				const char m = static_cast<char>(std::toupper(static_cast<unsigned char>(line[pos])));
				const bool next_is_sep_or_addr = (pos + 1u < line.size()) &&
					(line[pos + 1u] == ' ' || line[pos + 1u] == '\t' ||
					 std::isdigit(static_cast<unsigned char>(line[pos + 1u])) ||
					 line[pos + 1u] == '[');
				if (m == 'T' || m == 'P' || (m == 'I' && next_is_sep_or_addr)) {
					++pos;
				}
			}
			const std::string target = TrimSpaces(line.substr(pos));
			pos = line.size();
			std::string host;
			std::uint16_t port = 0;
			if (!ParseSerialHostPort(target, 23u, &host, &port)) {
				EmitResult(4, "ERROR", out);
				return;
			}
			state_ = State::dialing;
			ring_active_ = false;
			if (out) {
				out->dial = true;
				out->dial_host = host;
				out->dial_port = port;
			}
			return;
		}
		if (ch == 'A') {
			if (state_ == State::ringing) {
				ring_active_ = false;
				has_carrier_ = true;
				state_ = State::online;
				if (out) out->answer = true;
				EmitResult(1, "CONNECT 115200", out);
				return;
			}
			EmitResult(3, "NO CARRIER", out);
			return;
		}
		if (ch == 'H') {
			int arg = 0;
			bool has = false;
			ParseNumberAt(line, &pos, &arg, &has);
			if (!has || arg == 0) {
				const bool was_call = (state_ == State::online || state_ == State::online_command ||
					state_ == State::dialing || state_ == State::ringing || has_carrier_);
				state_ = State::command;
				has_carrier_ = false;
				ring_active_ = false;
				ring_count_ = 0;
				esc_count_ = 0;
				esc_armed_ = false;
				if (was_call && out) out->hangup = true;
			}
			continue;
		}
		if (ch == 'O') {
			int arg = 0;
			ParseNumberAt(line, &pos, &arg, nullptr);
			if (state_ == State::online_command && has_carrier_) {
				state_ = State::online;
				esc_count_ = 0;
				esc_armed_ = false;
				EmitResult(1, "CONNECT 115200", out);
			} else {
				EmitResult(3, "NO CARRIER", out);
			}
			return;
		}
		if (ch == 'Z') {
			int profile = 0;
			ParseNumberAt(line, &pos, &profile, nullptr);
			const bool had_call = has_carrier_ || state_ == State::dialing || state_ == State::ringing;
			SoftReset(now_ms);
			state_ = State::command;
			has_carrier_ = false;
			ring_active_ = false;
			ring_count_ = 0;
			if (had_call && out) out->hangup = true;
			continue;
		}
		if (ch == 'E') {
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			echo_ = (val != 0);
			continue;
		}
		if (ch == 'Q') {
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			quiet_ = (val != 0);
			continue;
		}
		if (ch == 'V') {
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			verbose_ = (val != 0);
			continue;
		}
		if (ch == 'I') {
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			(void)val;
			EmitText("\r\nFES Virtual Hayes Modem 1.0\r\n", out);
			continue;
		}
		if (ch == 'S') {
			int reg = 0;
			if (!ParseNumberAt(line, &pos, &reg, nullptr) || reg < 0 || reg >= 16) {
				ok = false;
				break;
			}
			if (pos < line.size() && line[pos] == '=') {
				++pos;
				int val = 0;
				if (!ParseNumberAt(line, &pos, &val, nullptr) || val < 0 || val > 255) {
					ok = false;
					break;
				}
				s_regs_[reg] = static_cast<std::uint8_t>(val);
			} else if (pos < line.size() && line[pos] == '?') {
				++pos;
				char buf[16];
				std::snprintf(buf, sizeof(buf), "\r\n%03u\r\n", static_cast<unsigned>(s_regs_[reg]));
				EmitText(buf, out);
			} else {
				ok = false;
				break;
			}
			continue;
		}
		if (ch == '&') {
			if (pos >= line.size()) {
				ok = false;
				break;
			}
			const char sub = static_cast<char>(std::toupper(static_cast<unsigned char>(line[pos])));
			++pos;
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			if (sub == 'F') {
				SoftReset(now_ms);
			} else if (sub == 'C') {
				dcd_follows_carrier_ = (val != 0);
			} else if (sub == 'D') {
				if (val >= 0 && val <= 2) dtr_mode_ = val;
			} else if (sub == 'K' || sub == 'W' || sub == 'V' || sub == 'M' || sub == 'S' || sub == 'Q') {
				// Accept common init commands gracefully.
			} else {
				ok = false;
				break;
			}
			continue;
		}
		if (ch == '\\' || ch == '%') {
			if (pos < line.size()) ++pos;
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			(void)val;
			continue;
		}
		if (ch == 'M' || ch == 'L' || ch == 'X' || ch == 'W' || ch == 'B' || ch == 'N' ||
			ch == 'F' || ch == 'P' || ch == 'T') {
			int val = 0;
			ParseNumberAt(line, &pos, &val, nullptr);
			(void)val;
			continue;
		}
		ok = false;
		break;
	}

	if (!emitted_result) {
		if (ok) {
			EmitResult(0, "OK", out);
		} else {
			EmitResult(4, "ERROR", out);
		}
	}
}

void HayesModem::OnPeerRx(const std::uint8_t* data, std::size_t len,
	std::uint64_t now_ms, Actions* out)
{
	(void)now_ms;
	if (!data || len == 0u) return;
	if (state_ == State::online) {
		EmitGuestBytes(data, len, out);
	}
}

void HayesModem::Tick(std::uint64_t now_ms, Actions* out)
{
	if (state_ == State::online && esc_count_ > 0u) {
		const std::uint64_t guard_ms = static_cast<std::uint64_t>(s_regs_[12]) * 20u;
		if (now_ms >= esc_last_ms_ && (now_ms - esc_last_ms_) >= guard_ms) {
			if (esc_armed_ && esc_count_ == 3u) {
				esc_count_ = 0;
				esc_armed_ = false;
				state_ = State::online_command;
				EmitResult(0, "OK", out);
			} else {
				FlushEscapeBuffer(out);
			}
		}
	}

	if (state_ == State::ringing) {
		if (ring_active_ && now_ms >= ring_off_ms_) {
			ring_active_ = false;
		}
		if (now_ms >= next_ring_ms_) {
			++ring_count_;
			ring_active_ = true;
			ring_off_ms_ = now_ms + 1000u;
			next_ring_ms_ = now_ms + 3000u;
			EmitResult(2, "RING", out);
			if (s_regs_[0] > 0 && ring_count_ >= static_cast<int>(s_regs_[0])) {
				ring_active_ = false;
				has_carrier_ = true;
				state_ = State::online;
				if (out) out->answer = true;
				EmitResult(1, "CONNECT 115200", out);
			}
		}
	}
}

void HayesModem::OnConnected(std::uint64_t now_ms, Actions* out)
{
	ring_active_ = false;
	ring_count_ = 0;
	has_carrier_ = true;
	state_ = State::online;
	esc_count_ = 0;
	esc_armed_ = false;
	last_guest_tx_ms_ = now_ms;
	have_guest_tx_ = false;
	EmitResult(1, "CONNECT 115200", out);
}

void HayesModem::OnDisconnected(std::uint64_t now_ms, Actions* out)
{
	(void)now_ms;
	const bool notify = (state_ == State::online || state_ == State::online_command ||
		state_ == State::dialing || has_carrier_);
	has_carrier_ = false;
	ring_active_ = false;
	ring_count_ = 0;
	esc_count_ = 0;
	esc_armed_ = false;
	state_ = State::command;
	if (notify) {
		EmitResult(3, "NO CARRIER", out);
	}
}

void HayesModem::OnIncomingCall(std::uint64_t now_ms, Actions* out)
{
	if (state_ != State::command) return;
	state_ = State::ringing;
	ring_count_ = 1;
	ring_active_ = true;
	ring_off_ms_ = now_ms + 1000u;
	next_ring_ms_ = now_ms + 3000u;
	EmitResult(2, "RING", out);
	if (s_regs_[0] > 0 && ring_count_ >= static_cast<int>(s_regs_[0])) {
		ring_active_ = false;
		has_carrier_ = true;
		state_ = State::online;
		if (out) out->answer = true;
		EmitResult(1, "CONNECT 115200", out);
	}
}

void HayesModem::OnDtrChanged(bool dtr, std::uint64_t now_ms, Actions* out)
{
	(void)now_ms;
	const bool dropped = last_dtr_ && !dtr;
	last_dtr_ = dtr;
	if (!dropped) return;
	if (state_ == State::online || state_ == State::online_command || state_ == State::dialing) {
		if (dtr_mode_ == 1) {
			esc_count_ = 0;
			esc_armed_ = false;
			state_ = State::online_command;
			EmitResult(0, "OK", out);
		} else if (dtr_mode_ == 2) {
			has_carrier_ = false;
			ring_active_ = false;
			ring_count_ = 0;
			esc_count_ = 0;
			esc_armed_ = false;
			state_ = State::command;
			if (out) out->hangup = true;
			EmitResult(3, "NO CARRIER", out);
		}
	}
}

void HayesModem::ModemLines(bool* cts, bool* dsr, bool* ri, bool* dcd) const
{
	if (cts) *cts = true;
	if (dsr) *dsr = true;
	if (ri) *ri = (state_ == State::ringing && ring_active_);
	if (dcd) {
		*dcd = !dcd_follows_carrier_ ||
			has_carrier_ ||
			state_ == State::online ||
			state_ == State::online_command;
	}
}

} // namespace native
} // namespace mister
