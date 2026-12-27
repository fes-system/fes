// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_serial_service.hpp"

#include <arpa/inet.h>
#include <cerrno>
#include <chrono>
#include <cstring>
#include <fcntl.h>
#include <netdb.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <sys/socket.h>
#include <sys/types.h>
#include <unistd.h>

namespace mister {
namespace native {

namespace {

constexpr std::size_t kMaxQueuedBytes = 65536u;
constexpr std::uint64_t kConnectTimeoutMs = 5000u;
constexpr std::uint64_t kReconnectBackoffMs = 500u;

std::uint64_t SteadyNowMs()
{
	const auto now = std::chrono::steady_clock::now().time_since_epoch();
	return static_cast<std::uint64_t>(
		std::chrono::duration_cast<std::chrono::milliseconds>(now).count());
}

void SetSocketOptions(int fd)
{
	int one = 1;
	(void)setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof(one));
	const int flags = fcntl(fd, F_GETFL, 0);
	if (flags >= 0) {
		(void)fcntl(fd, F_SETFL, flags | O_NONBLOCK);
	}
	const int fd_flags = fcntl(fd, F_GETFD, 0);
	if (fd_flags >= 0) {
		(void)fcntl(fd, F_SETFD, fd_flags | FD_CLOEXEC);
	}
}

int CreateSocket(int family, int type, int protocol)
{
	int fd = -1;
#if defined(SOCK_NONBLOCK) && defined(SOCK_CLOEXEC)
	fd = socket(family, type | SOCK_NONBLOCK | SOCK_CLOEXEC, protocol);
	if (fd >= 0) return fd;
#endif
	fd = socket(family, type, protocol);
	if (fd >= 0) {
		const int flags = fcntl(fd, F_GETFL, 0);
		if (flags >= 0) (void)fcntl(fd, F_SETFL, flags | O_NONBLOCK);
		const int fd_flags = fcntl(fd, F_GETFD, 0);
		if (fd_flags >= 0) (void)fcntl(fd, F_SETFD, fd_flags | FD_CLOEXEC);
	}
	return fd;
}

int SendFlags()
{
#ifdef MSG_NOSIGNAL
	return MSG_NOSIGNAL;
#else
	return 0;
#endif
}

} // namespace

Pc386SerialService::~Pc386SerialService()
{
	Stop();
}

bool Pc386SerialService::StartListener(std::uint16_t port, std::uint16_t* bound_port,
	std::string* err_out)
{
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	addr.sin_addr.s_addr = htonl(INADDR_ANY);
	addr.sin_port = htons(port);

	const int fd = CreateSocket(AF_INET, SOCK_STREAM, 0);
	if (fd < 0) {
		if (err_out) *err_out = std::string("socket: ") + std::strerror(errno);
		return false;
	}
	int reuse = 1;
	(void)setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &reuse, sizeof(reuse));
	if (bind(fd, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) != 0) {
		if (err_out) *err_out = std::string("bind: ") + std::strerror(errno);
		close(fd);
		return false;
	}
	if (listen(fd, 4) != 0) {
		if (err_out) *err_out = std::string("listen: ") + std::strerror(errno);
		close(fd);
		return false;
	}
	if (bound_port) {
		struct sockaddr_in actual;
		socklen_t len = sizeof(actual);
		if (getsockname(fd, reinterpret_cast<struct sockaddr*>(&actual), &len) == 0) {
			*bound_port = ntohs(actual.sin_port);
		} else {
			*bound_port = port;
		}
	}
	listen_fd_ = fd;
	return true;
}

Error Pc386SerialService::Start(DiskWindow* disk_window, const Pc386SerialConfig& config)
{
	Stop();
	std::string err;
	if (!ValidatePc386SerialConfig(config, &err)) {
		return {ErrorCode::invalid_request, err, "admission"};
	}
	if (config.mode == "off") {
		return {};
	}
	if (!disk_window) {
		return {ErrorCode::unsupported_interface, "pc386 serial requires a disk window", "input"};
	}

	std::string host;
	std::uint16_t port = 0;
	if (config.mode == "tcp_client") {
		if (!ParseSerialHostPort(config.remote, 0, &host, &port)) {
			return {ErrorCode::invalid_request, "invalid serial remote host:port", "admission"};
		}
	}

	std::uint16_t bound_port = 0;
	if (config.mode == "tcp_listen" || (config.mode == "modem" && config.listen_port > 0)) {
		if (!StartListener(config.listen_port, &bound_port, &err)) {
			return {ErrorCode::io_failed, "serial listener failed: " + err, "input"};
		}
	}

	void* mapped = nullptr;
	int grant_fd = -1;
	const Error open_err = disk_window->OpenPersistentNc(
		generated::FesPc386SerialWindowOffset,
		generated::FesPc386SerialWindowBytes,
		&grant_fd,
		&mapped);
	if (!open_err.ok()) {
		CloseListen();
		return open_err;
	}

	std::lock_guard<std::mutex> lock(mutex_);
	disk_window_ = disk_window;
	grant_fd_ = grant_fd;
	mapped_ = mapped;
	mapped_bytes_ = generated::FesPc386SerialWindowBytes;
	config_ = config;
	client_host_ = host;
	client_port_ = port;
	bound_listen_port_ = bound_port;
	stop_requested_ = false;
	connecting_ = false;
	connect_deadline_ms_ = 0;
	next_reconnect_ms_ = 0;
	have_dtr_ = false;
	last_dtr_ = false;
	peer_tx_buf_.clear();
	guest_rx_buf_.clear();
	scratch_.resize(2048u);

	const std::uint64_t now_ms = SteadyNowMs();
	modem_.Reset(now_ms);
	bool cts = true;
	bool dsr = true;
	bool ri = false;
	bool dcd = false;
	if (config_.mode == "modem") {
		modem_.ModemLines(&cts, &dsr, &ri, &dcd);
	}

	const std::uint16_t gen = next_gen_;
	next_gen_ = static_cast<std::uint16_t>(next_gen_ + 1u);
	if (next_gen_ == 0u) next_gen_ = 1u;
	if (!window_.Init(static_cast<std::uint8_t*>(mapped_), mapped_bytes_, gen,
			config_.turbo_baud, cts, dsr, ri, dcd)) {
		(void)disk_window_->ClosePersistent(grant_fd_, mapped_, mapped_bytes_);
		grant_fd_ = -1;
		mapped_ = nullptr;
		mapped_bytes_ = 0;
		disk_window_ = nullptr;
		CloseListen();
		return {ErrorCode::invalid_request, "failed to initialize pc386 serial window", "input"};
	}

	cached_stats_ = window_.Stats();
	cached_stats_.state = (config_.mode == "modem") ? modem_.StateName() : "disconnected";
	running_ = true;
	worker_ = std::thread(&Pc386SerialService::WorkerMain, this);
	return {};
}

void Pc386SerialService::Stop()
{
	DiskWindow* window = nullptr;
	int grant_fd = -1;
	void* mapped = nullptr;
	std::size_t mapped_bytes = 0;
	std::thread thread;
	{
		std::lock_guard<std::mutex> lock(mutex_);
		if (!running_ && !worker_.joinable() && !disk_window_ && listen_fd_ < 0 && peer_fd_ < 0 && pending_fd_ < 0) {
			return;
		}
		stop_requested_ = true;
		cv_.notify_all();
		thread = std::move(worker_);
		window = disk_window_;
		grant_fd = grant_fd_;
		mapped = mapped_;
		mapped_bytes = mapped_bytes_;
		running_ = false;
	}
	if (thread.joinable()) {
		thread.join();
	}
	{
		std::lock_guard<std::mutex> lock(mutex_);
		ClosePeer();
		CloseListen();
		window_.Shutdown();
		peer_tx_buf_.clear();
		guest_rx_buf_.clear();
		bound_listen_port_ = 0;
		grant_fd_ = -1;
		mapped_ = nullptr;
		mapped_bytes_ = 0;
		disk_window_ = nullptr;
		cached_stats_ = {};
		cached_stats_.state = "off";
	}
	if (window && grant_fd >= 0) {
		(void)window->ClosePersistent(grant_fd, mapped, mapped_bytes);
	}
}

bool Pc386SerialService::Running() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return running_;
}

std::uint16_t Pc386SerialService::BoundListenPort() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return bound_listen_port_;
}

Pc386SerialStats Pc386SerialService::Stats() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return cached_stats_;
}

void Pc386SerialService::ClosePeer()
{
	if (peer_fd_ >= 0) {
		close(peer_fd_);
		peer_fd_ = -1;
	}
	if (pending_fd_ >= 0) {
		close(pending_fd_);
		pending_fd_ = -1;
	}
	connecting_ = false;
	connect_deadline_ms_ = 0;
	peer_tx_buf_.clear();
}

void Pc386SerialService::CloseListen()
{
	if (listen_fd_ >= 0) {
		close(listen_fd_);
		listen_fd_ = -1;
	}
}

bool Pc386SerialService::BeginConnect(const std::string& host, std::uint16_t port,
	std::uint64_t now_ms)
{
	ClosePeer();
	const std::string port_str = std::to_string(port);
	struct addrinfo hints;
	struct addrinfo* res = nullptr;
	std::memset(&hints, 0, sizeof(hints));
	hints.ai_family = AF_UNSPEC;
	hints.ai_socktype = SOCK_STREAM;
	hints.ai_flags = AI_NUMERICHOST;

	int gai = getaddrinfo(host.c_str(), port_str.c_str(), &hints, &res);
	if (gai != 0) {
		hints.ai_flags = 0;
		gai = getaddrinfo(host.c_str(), port_str.c_str(), &hints, &res);
		if (gai != 0 || !res) {
			return false;
		}
	}

	int connected_fd = -1;
	bool in_progress = false;
	for (struct addrinfo* rp = res; rp != nullptr; rp = rp->ai_next) {
		const int fd = CreateSocket(rp->ai_family, rp->ai_socktype, rp->ai_protocol);
		if (fd < 0) continue;
		SetSocketOptions(fd);
		const int rc = connect(fd, rp->ai_addr, rp->ai_addrlen);
		if (rc == 0) {
			connected_fd = fd;
			in_progress = false;
			break;
		}
		if (errno == EINPROGRESS) {
			connected_fd = fd;
			in_progress = true;
			break;
		}
		close(fd);
	}
	freeaddrinfo(res);

	if (connected_fd < 0) {
		return false;
	}
	peer_fd_ = connected_fd;
	connecting_ = in_progress;
	connect_deadline_ms_ = in_progress ? (now_ms + kConnectTimeoutMs) : 0;
	return true;
}

void Pc386SerialService::QueuePeerTx(const std::uint8_t* data, std::size_t len)
{
	for (std::size_t i = 0; i < len && peer_tx_buf_.size() < kMaxQueuedBytes; ++i) {
		peer_tx_buf_.push_back(data[i]);
	}
}

void Pc386SerialService::QueueGuestRx(const std::uint8_t* data, std::size_t len)
{
	for (std::size_t i = 0; i < len && guest_rx_buf_.size() < kMaxQueuedBytes; ++i) {
		guest_rx_buf_.push_back(data[i]);
	}
}

void Pc386SerialService::FlushPeerTx()
{
	if (peer_fd_ < 0 || connecting_ || peer_tx_buf_.empty()) return;
	std::uint8_t chunk[1024];
	while (!peer_tx_buf_.empty()) {
		const std::size_t n = std::min(sizeof(chunk), peer_tx_buf_.size());
		for (std::size_t i = 0; i < n; ++i) chunk[i] = peer_tx_buf_[i];
		const ssize_t sent = send(peer_fd_, chunk, n, SendFlags());
		if (sent > 0) {
			for (ssize_t i = 0; i < sent; ++i) peer_tx_buf_.pop_front();
			continue;
		}
		if (sent < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) {
			break;
		}
		if (sent < 0 && errno == EINTR) {
			continue;
		}
		// Peer closed or errored.
		ClosePeer();
		if (config_.mode == "modem") {
			HayesModem::Actions act;
			modem_.OnDisconnected(SteadyNowMs(), &act);
			ApplyModemActions(act, SteadyNowMs());
		} else if (config_.mode == "tcp_client") {
			next_reconnect_ms_ = SteadyNowMs() + kReconnectBackoffMs;
		}
		break;
	}
}

void Pc386SerialService::FlushGuestRx()
{
	if (guest_rx_buf_.empty()) return;
	const std::size_t space = window_.RxSpace();
	if (space == 0u) return;
	std::uint8_t chunk[1024];
	while (!guest_rx_buf_.empty()) {
		const std::size_t avail = window_.RxSpace();
		if (avail == 0u) break;
		const std::size_t n = std::min(std::min(sizeof(chunk), avail), guest_rx_buf_.size());
		for (std::size_t i = 0; i < n; ++i) chunk[i] = guest_rx_buf_[i];
		const std::size_t pushed = window_.PushRx(chunk, n);
		if (pushed == 0u) break;
		for (std::size_t i = 0; i < pushed; ++i) guest_rx_buf_.pop_front();
	}
}

void Pc386SerialService::ApplyModemActions(const HayesModem::Actions& actions, std::uint64_t now_ms)
{
	if (!actions.guest_rx.empty()) {
		QueueGuestRx(actions.guest_rx.data(), actions.guest_rx.size());
	}
	if (actions.hangup) {
		ClosePeer();
	}
	if (actions.answer && pending_fd_ >= 0) {
		if (peer_fd_ >= 0) close(peer_fd_);
		peer_fd_ = pending_fd_;
		pending_fd_ = -1;
		connecting_ = false;
		SetSocketOptions(peer_fd_);
	}
	if (actions.dial) {
		if (!BeginConnect(actions.dial_host, actions.dial_port, now_ms)) {
			HayesModem::Actions fail;
			modem_.OnDisconnected(now_ms, &fail);
			if (!fail.guest_rx.empty()) {
				QueueGuestRx(fail.guest_rx.data(), fail.guest_rx.size());
			}
		} else if (!connecting_) {
			HayesModem::Actions ok;
			modem_.OnConnected(now_ms, &ok);
			if (!ok.guest_rx.empty()) {
				QueueGuestRx(ok.guest_rx.data(), ok.guest_rx.size());
			}
		}
	}
	if (!actions.peer_tx.empty()) {
		QueuePeerTx(actions.peer_tx.data(), actions.peer_tx.size());
	}
}

void Pc386SerialService::UpdateModemLines()
{
	if (config_.mode == "modem") {
		bool cts = true;
		bool dsr = true;
		bool ri = false;
		bool dcd = false;
		modem_.ModemLines(&cts, &dsr, &ri, &dcd);
		window_.SetModemLines(cts, dsr, ri, dcd);
	} else {
		const bool connected = (peer_fd_ >= 0 && !connecting_);
		window_.SetModemLines(true, true, false, connected);
	}
}

void Pc386SerialService::WorkerMain()
{
	while (true) {
		int listen_fd = -1;
		int peer_fd = -1;
		bool want_pollout = false;
		bool want_pollin = false;

		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (stop_requested_) return;

			const std::uint64_t now_ms = SteadyNowMs();

			// Auto-connect for tcp_client mode.
			if (config_.mode == "tcp_client" && peer_fd_ < 0 && now_ms >= next_reconnect_ms_) {
				if (!BeginConnect(client_host_, client_port_, now_ms)) {
					next_reconnect_ms_ = now_ms + kReconnectBackoffMs;
				}
			}

			// Connect timeout for async connect().
			if (peer_fd_ >= 0 && connecting_ && now_ms >= connect_deadline_ms_) {
				ClosePeer();
				if (config_.mode == "modem") {
					HayesModem::Actions act;
					modem_.OnDisconnected(now_ms, &act);
					ApplyModemActions(act, now_ms);
				} else if (config_.mode == "tcp_client") {
					next_reconnect_ms_ = now_ms + kReconnectBackoffMs;
				}
			}

			// 1. Poll TX from DOS guest.
			bool dtr = false;
			bool rts = false;
			bool overflow = false;
			bool gen_acked = false;
			const std::size_t n_tx = window_.PollTx(scratch_.data(), scratch_.size(),
				&dtr, &rts, &overflow, &gen_acked);
			if (config_.mode == "modem") {
				if (gen_acked && (!have_dtr_ || dtr != last_dtr_)) {
					have_dtr_ = true;
					last_dtr_ = dtr;
					HayesModem::Actions act;
					modem_.OnDtrChanged(dtr, now_ms, &act);
					ApplyModemActions(act, now_ms);
				}
				if (n_tx > 0u) {
					HayesModem::Actions act;
					modem_.OnGuestTx(scratch_.data(), n_tx, now_ms, &act);
					ApplyModemActions(act, now_ms);
				}
				HayesModem::Actions tick_act;
				modem_.Tick(now_ms, &tick_act);
				ApplyModemActions(tick_act, now_ms);
			} else if (n_tx > 0u && peer_fd_ >= 0 && !connecting_) {
				QueuePeerTx(scratch_.data(), n_tx);
			}

			// 2. Flush queued bytes out to TCP peer and into guest RX ring.
			FlushPeerTx();
			FlushGuestRx();
			UpdateModemLines();

			cached_stats_ = window_.Stats();
			cached_stats_.connected = (peer_fd_ >= 0 && !connecting_);
			cached_stats_.state = (config_.mode == "modem")
				? modem_.StateName()
				: (cached_stats_.connected ? "connected" : "disconnected");

			listen_fd = listen_fd_;
			peer_fd = peer_fd_;
			want_pollout = (peer_fd_ >= 0 && (connecting_ || !peer_tx_buf_.empty()));
			want_pollin = (peer_fd_ >= 0 && !connecting_ && guest_rx_buf_.size() < (kMaxQueuedBytes / 2u) && window_.RxSpace() > 0u);
		}

		struct pollfd pfds[2];
		nfds_t nfds = 0;
		int listen_idx = -1;
		int peer_idx = -1;
		if (listen_fd >= 0) {
			listen_idx = static_cast<int>(nfds);
			pfds[nfds].fd = listen_fd;
			pfds[nfds].events = POLLIN;
			pfds[nfds].revents = 0;
			++nfds;
		}
		if (peer_fd >= 0) {
			peer_idx = static_cast<int>(nfds);
			pfds[nfds].fd = peer_fd;
			pfds[nfds].events = static_cast<short>((want_pollin ? POLLIN : 0) | (want_pollout ? POLLOUT : 0));
			pfds[nfds].revents = 0;
			++nfds;
		}

		if (nfds > 0) {
			(void)poll(pfds, nfds, 1);
		} else {
			std::unique_lock<std::mutex> lock(mutex_);
			cv_.wait_for(lock, std::chrono::milliseconds(1), [this] { return stop_requested_; });
			continue;
		}

		std::lock_guard<std::mutex> lock(mutex_);
		if (stop_requested_) return;
		const std::uint64_t now_ms = SteadyNowMs();

		// Incoming TCP connections.
		if (listen_idx >= 0 && (pfds[listen_idx].revents & POLLIN)) {
			struct sockaddr_storage ss;
			socklen_t slen = sizeof(ss);
			const int acc = accept(listen_fd_, reinterpret_cast<struct sockaddr*>(&ss), &slen);
			if (acc >= 0) {
				SetSocketOptions(acc);
				if (config_.mode == "tcp_listen") {
					if (peer_fd_ < 0) {
						peer_fd_ = acc;
						connecting_ = false;
					} else {
						close(acc);
					}
				} else if (config_.mode == "modem") {
					if (peer_fd_ < 0 && pending_fd_ < 0 && modem_.state() == HayesModem::State::command) {
						pending_fd_ = acc;
						HayesModem::Actions act;
						modem_.OnIncomingCall(now_ms, &act);
						ApplyModemActions(act, now_ms);
					} else {
						close(acc);
					}
				} else {
					close(acc);
				}
			}
		}

		// Peer socket events.
		if (peer_idx >= 0 && peer_fd_ == peer_fd) {
			const short rev = pfds[peer_idx].revents;
			if (connecting_) {
				if (rev & (POLLOUT | POLLERR | POLLHUP)) {
					int so_err = 0;
					socklen_t elen = sizeof(so_err);
					const bool ok = (getsockopt(peer_fd_, SOL_SOCKET, SO_ERROR, &so_err, &elen) == 0 && so_err == 0);
					if (ok) {
						connecting_ = false;
						connect_deadline_ms_ = 0;
						if (config_.mode == "modem") {
							HayesModem::Actions act;
							modem_.OnConnected(now_ms, &act);
							ApplyModemActions(act, now_ms);
						}
					} else {
						ClosePeer();
						if (config_.mode == "modem") {
							HayesModem::Actions act;
							modem_.OnDisconnected(now_ms, &act);
							ApplyModemActions(act, now_ms);
						} else if (config_.mode == "tcp_client") {
							next_reconnect_ms_ = now_ms + kReconnectBackoffMs;
						}
					}
				}
			} else {
				if (rev & POLLIN) {
					const std::size_t max_read = std::min(scratch_.size(), window_.RxSpace());
					if (max_read > 0u) {
						const ssize_t n = recv(peer_fd_, scratch_.data(), max_read, 0);
						if (n > 0) {
							if (config_.mode == "modem") {
								HayesModem::Actions act;
								modem_.OnPeerRx(scratch_.data(), static_cast<std::size_t>(n), now_ms, &act);
								ApplyModemActions(act, now_ms);
							} else {
								QueueGuestRx(scratch_.data(), static_cast<std::size_t>(n));
							}
						} else if (n == 0 || (errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR)) {
							ClosePeer();
							if (config_.mode == "modem") {
								HayesModem::Actions act;
								modem_.OnDisconnected(now_ms, &act);
								ApplyModemActions(act, now_ms);
							} else if (config_.mode == "tcp_client") {
								next_reconnect_ms_ = now_ms + kReconnectBackoffMs;
							}
						}
					}
				}
				if (peer_fd_ >= 0 && (rev & POLLOUT)) {
					FlushPeerTx();
				}
				if (peer_fd_ >= 0 && (rev & (POLLERR | POLLHUP))) {
					ClosePeer();
					if (config_.mode == "modem") {
						HayesModem::Actions act;
						modem_.OnDisconnected(now_ms, &act);
						ApplyModemActions(act, now_ms);
					} else if (config_.mode == "tcp_client") {
						next_reconnect_ms_ = now_ms + kReconnectBackoffMs;
					}
				}
			}
		}

		FlushGuestRx();
		UpdateModemLines();
	}
}

} // namespace native
} // namespace mister
