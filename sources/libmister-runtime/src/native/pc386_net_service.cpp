// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/pc386_net_service.hpp"

#include <algorithm>
#include <arpa/inet.h>
#include <cerrno>
#include <chrono>
#include <cstdio>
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

constexpr std::size_t kMaxUdpFlows = 64;
constexpr std::size_t kMaxTcpFlows = 32;
constexpr std::size_t kMaxTcpTxBuf = 65536u;
constexpr std::size_t kMaxIcmpFlows = 8;
constexpr std::size_t kMaxRxQueue = 64;
constexpr std::uint64_t kUdpTimeoutMs = 60000;
constexpr std::uint64_t kTcpIdleTimeoutMs = 300000;
constexpr std::uint64_t kIcmpTimeoutMs = 10000;
constexpr std::uint64_t kIpxRegRetryMs = 2000;

std::uint64_t SteadyNowMs()
{
	const auto now = std::chrono::steady_clock::now().time_since_epoch();
	return static_cast<std::uint64_t>(
		std::chrono::duration_cast<std::chrono::milliseconds>(now).count());
}

void SetNonBlockCloexec(int fd)
{
	const int flags = fcntl(fd, F_GETFL, 0);
	if (flags >= 0) (void)fcntl(fd, F_SETFL, flags | O_NONBLOCK);
	const int fd_flags = fcntl(fd, F_GETFD, 0);
	if (fd_flags >= 0) (void)fcntl(fd, F_SETFD, fd_flags | FD_CLOEXEC);
}

int CreateSocket(int family, int type, int protocol)
{
	int fd = -1;
#if defined(SOCK_NONBLOCK) && defined(SOCK_CLOEXEC)
	fd = socket(family, type | SOCK_NONBLOCK | SOCK_CLOEXEC, protocol);
	if (fd >= 0) return fd;
#endif
	fd = socket(family, type, protocol);
	if (fd >= 0) SetNonBlockCloexec(fd);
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

Ipv4Addr ReadResolvConfDns()
{
	std::FILE* fp = std::fopen("/etc/resolv.conf", "r");
	if (fp) {
		char line[256];
		while (std::fgets(line, sizeof(line), fp)) {
			char addr_str[64];
			if (std::sscanf(line, " nameserver %63s", addr_str) == 1) {
				struct in_addr in{};
				if (inet_pton(AF_INET, addr_str, &in) == 1) {
					std::fclose(fp);
					Ipv4Addr out{};
					std::memcpy(out.data(), &in.s_addr, 4);
					return out;
				}
			}
		}
		std::fclose(fp);
	}
	return Ipv4Addr{1, 1, 1, 1};
}

struct sockaddr_in MakeSockAddr(const Ipv4Addr& ip, std::uint16_t port)
{
	struct sockaddr_in addr;
	std::memset(&addr, 0, sizeof(addr));
	addr.sin_family = AF_INET;
	std::memcpy(&addr.sin_addr.s_addr, ip.data(), 4);
	addr.sin_port = htons(port);
	return addr;
}

bool BindUdpSocket(std::uint16_t port, int* fd_out, std::uint16_t* bound_port, std::string* err_out)
{
	const int fd = CreateSocket(AF_INET, SOCK_DGRAM, 0);
	if (fd < 0) {
		if (err_out) *err_out = std::string("socket: ") + std::strerror(errno);
		return false;
	}
	int reuse = 1;
	(void)setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &reuse, sizeof(reuse));
	struct sockaddr_in addr = MakeSockAddr(Ipv4Addr{0, 0, 0, 0}, port);
	if (bind(fd, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) != 0) {
		if (err_out) *err_out = std::string("bind: ") + std::strerror(errno);
		close(fd);
		return false;
	}
	if (bound_port) {
		struct sockaddr_in actual{};
		socklen_t len = sizeof(actual);
		if (getsockname(fd, reinterpret_cast<struct sockaddr*>(&actual), &len) == 0) {
			*bound_port = ntohs(actual.sin_port);
		} else {
			*bound_port = port;
		}
	}
	*fd_out = fd;
	return true;
}

bool ParseLiteralIpv4(const std::string& host, Ipv4Addr* out)
{
	struct in_addr in{};
	if (inet_pton(AF_INET, host.c_str(), &in) != 1) return false;
	if (out) std::memcpy(out->data(), &in.s_addr, 4);
	return true;
}

} // namespace

Pc386NetService::~Pc386NetService()
{
	Stop();
}

void Pc386NetService::BeginResolve(const std::string& host, std::uint16_t port)
{
	auto st = std::make_shared<ResolveState>();
	resolve_state_ = st;
	std::thread([st, host, port]() {
		struct addrinfo hints{};
		hints.ai_family = AF_INET;
		hints.ai_socktype = SOCK_DGRAM;
		struct addrinfo* res = nullptr;
		const std::string port_str = std::to_string(port);
		const int rc = getaddrinfo(host.c_str(), port_str.c_str(), &hints, &res);
		std::lock_guard<std::mutex> lock(st->mu);
		if (st->cancelled) {
			if (res) freeaddrinfo(res);
			return;
		}
		if (rc == 0 && res) {
			for (struct addrinfo* p = res; p; p = p->ai_next) {
				if (p->ai_family == AF_INET && p->ai_addrlen >= sizeof(struct sockaddr_in)) {
					const auto* sin = reinterpret_cast<const struct sockaddr_in*>(p->ai_addr);
					std::memcpy(st->ip.data(), &sin->sin_addr.s_addr, 4);
					st->port = port;
					st->ok = true;
					break;
				}
			}
			freeaddrinfo(res);
		}
		st->done = true;
	}).detach();
}

Error Pc386NetService::Start(DiskWindow* disk_window, const Pc386NetConfig& config)
{
	Stop();
	std::string err;
	if (!ValidatePc386NetConfig(config, &err)) {
		return {ErrorCode::invalid_request, err, "admission"};
	}
	if (config.mode.empty() || config.mode == "off") {
		return {};
	}
	if (!disk_window) {
		return {ErrorCode::unsupported_interface, "pc386 net requires a disk window", "input"};
	}

	MacAddr mac = DefaultPc386NetMac(config.mode + ":" + config.remote + ":" + std::to_string(config.listen_port));
	if (!config.mac.empty() && !ParseMacAddress(config.mac, &mac)) {
		return {ErrorCode::invalid_request, "invalid net mac address", "admission"};
	}

	int udp_fd = -1;
	std::uint16_t bound_port = 0;
	bool has_remote = false;
	DosboxIpxHub::Endpoint remote_ep{};
	std::string resolve_host;
	std::uint16_t resolve_port = 0;

	if (config.mode == "ipx_server" || config.mode == "udp_l2") {
		if (!BindUdpSocket(config.listen_port, &udp_fd, &bound_port, &err)) {
			return {ErrorCode::io_failed, "net listener failed: " + err, "input"};
		}
	} else if (config.mode == "ipx_client") {
		if (!BindUdpSocket(0, &udp_fd, &bound_port, &err)) {
			return {ErrorCode::io_failed, "net udp socket failed: " + err, "input"};
		}
	}

	if (config.mode == "ipx_client" || config.mode == "udp_l2") {
		if (!ParseNetHostPort(config.remote, 0, &resolve_host, &resolve_port)) {
			if (udp_fd >= 0) close(udp_fd);
			return {ErrorCode::invalid_request, "invalid net remote host:port", "admission"};
		}
		Ipv4Addr literal{};
		if (ParseLiteralIpv4(resolve_host, &literal)) {
			has_remote = true;
			remote_ep.ip = literal;
			remote_ep.port = resolve_port;
			resolve_host.clear();
		}
	}

	void* mapped = nullptr;
	int grant_fd = -1;
	const Error open_err = disk_window->OpenPersistentNc(
		generated::FesPc386NetWindowOffset,
		generated::FesPc386NetWindowBytes,
		&grant_fd,
		&mapped);
	if (!open_err.ok()) {
		if (udp_fd >= 0) close(udp_fd);
		return open_err;
	}

	{
		std::lock_guard<std::mutex> lock(mutex_);
		disk_window_ = disk_window;
		grant_fd_ = grant_fd;
		mapped_ = mapped;
		mapped_bytes_ = generated::FesPc386NetWindowBytes;
		config_ = config;
		guest_mac_ = mac;
		dns_server_ = ReadResolvConfDns();
		udp_fd_ = udp_fd;
		bound_listen_port_ = bound_port;
		has_remote_ep_ = has_remote;
		remote_ep_ = remote_ep;
		ipx_registered_ = false;
		ipx_assigned_node_ = {};
		next_ipx_reg_ms_ = 0;
		ipx_codec_ = IpxEthernetCodec{};
		ipx_hub_ = DosboxIpxHub{};
		if (config_.mode == "ipx_server") {
			ipx_hub_.SetLocalNode(guest_mac_);
		}
		nat_stack_.reset();
		if (config_.mode == "nat") {
			UserNetStack::Callbacks cb;
			cb.emit_frame = [this](const std::vector<std::uint8_t>& frame) {
				QueueGuestRx(frame);
			};
			cb.on_udp_tx = [this](const Ipv4Addr& dst_ip, std::uint16_t src_port,
				std::uint16_t dst_port, const std::uint8_t* payload, std::size_t len) {
				HandleNatUdpTx(dst_ip, src_port, dst_port, payload, len, false, SteadyNowMs());
			};
			cb.on_dns_query = [this](std::uint16_t src_port,
				const std::uint8_t* payload, std::size_t len) {
				HandleNatUdpTx(dns_server_, src_port, 53, payload, len, true, SteadyNowMs());
			};
			cb.on_icmp_echo = [this](const Ipv4Addr& dst_ip, std::uint16_t id,
				std::uint16_t seq, const std::uint8_t* payload, std::size_t len) {
				HandleNatIcmpEcho(dst_ip, id, seq, payload, len, SteadyNowMs());
			};
			cb.on_tcp_syn = [this](const UserNetStack::TcpKey& key) {
				HandleNatTcpSyn(key, SteadyNowMs());
			};
			cb.on_tcp_data = [this](const UserNetStack::TcpKey& key,
				const std::uint8_t* data, std::size_t len, std::uint16_t* new_window) {
				return HandleNatTcpData(key, data, len, new_window, SteadyNowMs());
			};
			cb.on_tcp_fin = [this](const UserNetStack::TcpKey& key) {
				HandleNatTcpFin(key);
			};
			cb.on_tcp_rst = [this](const UserNetStack::TcpKey& key) {
				HandleNatTcpRst(key);
			};
			nat_stack_ = std::make_unique<UserNetStack>(guest_mac_, std::move(cb));
		}

		stop_requested_ = false;
		running_ = true;
		const std::uint16_t gen = next_gen_++;
		if (next_gen_ == 0) next_gen_ = 1;
		const bool initial_link = (config_.mode == "nat" || config_.mode == "ipx_server" ||
		                           (config_.mode == "udp_l2" && has_remote_ep_));
		window_.Init(static_cast<std::uint8_t*>(mapped_), mapped_bytes_, gen, guest_mac_, initial_link);
		cached_stats_ = window_.Stats();
		if (!resolve_host.empty()) {
			BeginResolve(resolve_host, resolve_port);
		}
		worker_ = std::thread(&Pc386NetService::WorkerMain, this);
	}
	return {};
}

void Pc386NetService::Stop()
{
	std::thread to_join;
	std::shared_ptr<ResolveState> resolve_to_cancel;
	{
		std::lock_guard<std::mutex> lock(mutex_);
		stop_requested_ = true;
		resolve_to_cancel = resolve_state_;
		cv_.notify_all();
		if (worker_.joinable()) {
			to_join = std::move(worker_);
		}
	}
	if (resolve_to_cancel) {
		std::lock_guard<std::mutex> rlock(resolve_to_cancel->mu);
		resolve_to_cancel->cancelled = true;
	}
	if (to_join.joinable()) {
		to_join.join();
	}
	CloseAllSockets();
	std::lock_guard<std::mutex> lock(mutex_);
	resolve_state_.reset();
	window_.Shutdown();
	if (disk_window_ && grant_fd_ >= 0) {
		(void)disk_window_->ClosePersistent(grant_fd_, mapped_, mapped_bytes_);
	}
	disk_window_ = nullptr;
	grant_fd_ = -1;
	mapped_ = nullptr;
	mapped_bytes_ = 0;
	running_ = false;
	bound_listen_port_ = 0;
	guest_rx_queue_.clear();
	nat_stack_.reset();
	cached_stats_ = Pc386NetStats{};
}

bool Pc386NetService::Running() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return running_;
}

std::uint16_t Pc386NetService::BoundListenPort() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return bound_listen_port_;
}

Pc386NetStats Pc386NetService::Stats() const
{
	std::lock_guard<std::mutex> lock(mutex_);
	return cached_stats_;
}

void Pc386NetService::CloseAllSockets()
{
	if (udp_fd_ >= 0) {
		close(udp_fd_);
		udp_fd_ = -1;
	}
	for (auto& f : udp_flows_) {
		if (f.fd >= 0) close(f.fd);
	}
	udp_flows_.clear();
	for (auto& f : tcp_flows_) {
		if (f.fd >= 0) close(f.fd);
	}
	tcp_flows_.clear();
	for (auto& f : icmp_flows_) {
		if (f.fd >= 0) close(f.fd);
	}
	icmp_flows_.clear();
}

void Pc386NetService::QueueGuestRx(std::vector<std::uint8_t> frame)
{
	if (guest_rx_queue_.size() >= kMaxRxQueue) return;
	guest_rx_queue_.push_back(std::move(frame));
}

void Pc386NetService::FlushGuestRx()
{
	while (!guest_rx_queue_.empty() && window_.RxSpace() > 0) {
		const auto& f = guest_rx_queue_.front();
		if (!window_.PushRxFrame(f.data(), f.size())) break;
		guest_rx_queue_.pop_front();
	}
}

void Pc386NetService::SendUdpTo(int fd, const DosboxIpxHub::Endpoint& to,
	const std::uint8_t* data, std::size_t len)
{
	if (fd < 0 || !data || len == 0) return;
	struct sockaddr_in addr = MakeSockAddr(to.ip, to.port);
	(void)sendto(fd, data, len, SendFlags(),
		reinterpret_cast<const struct sockaddr*>(&addr), sizeof(addr));
}

void Pc386NetService::HandleGuestTx(const std::vector<std::uint8_t>& frame, std::uint64_t now_ms)
{
	if (config_.mode == "nat" && nat_stack_) {
		nat_stack_->OnGuestFrame(frame.data(), frame.size(), now_ms);
		return;
	}
	if (config_.mode == "udp_l2") {
		if (has_remote_ep_ && udp_fd_ >= 0) {
			SendUdpTo(udp_fd_, remote_ep_, frame.data(), frame.size());
		}
		return;
	}
	if (config_.mode == "ipx_client") {
		if (!has_remote_ep_ || !ipx_registered_ || udp_fd_ < 0) return;
		std::vector<std::uint8_t> ipx;
		if (ipx_codec_.Unwrap(frame.data(), frame.size(), guest_mac_, ipx_assigned_node_, &ipx)) {
			SendUdpTo(udp_fd_, remote_ep_, ipx.data(), ipx.size());
		}
		return;
	}
	if (config_.mode == "ipx_server") {
		std::vector<std::uint8_t> ipx;
		if (ipx_codec_.Unwrap(frame.data(), frame.size(), guest_mac_, ipx_hub_.LocalNode(), &ipx)) {
			std::vector<DosboxIpxHub::Datagram> out;
			ipx_hub_.OnLocalIpx(ipx.data(), ipx.size(), now_ms, &out);
			for (const auto& dg : out) {
				SendUdpTo(udp_fd_, dg.to, dg.payload.data(), dg.payload.size());
			}
		}
	}
}

void Pc386NetService::HandleNatUdpTx(const Ipv4Addr& dst_ip, std::uint16_t src_port,
	std::uint16_t dst_port, const std::uint8_t* payload, std::size_t len,
	bool is_dns, std::uint64_t now_ms)
{
	UdpFlow* flow = nullptr;
	for (auto& f : udp_flows_) {
		if (f.src_port == src_port && f.dst_ip == dst_ip && f.dst_port == dst_port && f.is_dns == is_dns) {
			flow = &f;
			break;
		}
	}
	if (!flow) {
		if (udp_flows_.size() >= kMaxUdpFlows) {
			ReapExpiredFlows(now_ms);
			if (udp_flows_.size() >= kMaxUdpFlows) return;
		}
		const int fd = CreateSocket(AF_INET, SOCK_DGRAM, 0);
		if (fd < 0) return;
		UdpFlow nf;
		nf.fd = fd;
		nf.dst_ip = dst_ip;
		nf.src_port = src_port;
		nf.dst_port = dst_port;
		nf.is_dns = is_dns;
		nf.last_active_ms = now_ms;
		udp_flows_.push_back(nf);
		flow = &udp_flows_.back();
	}
	flow->last_active_ms = now_ms;
	struct sockaddr_in addr = MakeSockAddr(dst_ip, dst_port);
	(void)sendto(flow->fd, payload, len, SendFlags(),
		reinterpret_cast<const struct sockaddr*>(&addr), sizeof(addr));
}

void Pc386NetService::HandleNatTcpSyn(const UserNetStack::TcpKey& key, std::uint64_t now_ms)
{
	for (auto it = tcp_flows_.begin(); it != tcp_flows_.end(); ++it) {
		if (it->key == key) {
			if (it->fd >= 0) close(it->fd);
			tcp_flows_.erase(it);
			break;
		}
	}
	if (tcp_flows_.size() >= kMaxTcpFlows) {
		if (nat_stack_) nat_stack_->InjectTcpRst(key);
		return;
	}
	const int fd = CreateSocket(AF_INET, SOCK_STREAM, 0);
	if (fd < 0) {
		if (nat_stack_) nat_stack_->InjectTcpRst(key);
		return;
	}
	int one = 1;
	(void)setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof(one));
	struct sockaddr_in addr = MakeSockAddr(key.dst_ip, key.dst_port);
	const int rc = connect(fd, reinterpret_cast<const struct sockaddr*>(&addr), sizeof(addr));
	if (rc < 0 && errno != EINPROGRESS) {
		close(fd);
		if (nat_stack_) nat_stack_->InjectTcpRst(key);
		return;
	}
	TcpFlow tf;
	tf.fd = fd;
	tf.key = key;
	tf.connecting = (rc < 0);
	tf.syn_acked = (rc == 0);
	tf.last_active_ms = now_ms;
	tcp_flows_.push_back(std::move(tf));
	if (rc == 0 && nat_stack_) {
		nat_stack_->InjectTcpSynAck(key, now_ms);
	}
}

std::size_t Pc386NetService::HandleNatTcpData(const UserNetStack::TcpKey& key,
	const std::uint8_t* data, std::size_t len, std::uint16_t* new_window, std::uint64_t now_ms)
{
	for (auto& f : tcp_flows_) {
		if (f.key == key) {
			f.last_active_ms = now_ms;
			const std::size_t room = (f.tx_buf.size() < kMaxTcpTxBuf)
				? (kMaxTcpTxBuf - f.tx_buf.size()) : 0;
			const std::size_t accepted = std::min(len, room);
			if (accepted > 0) {
				f.tx_buf.insert(f.tx_buf.end(), data, data + accepted);
			}
			if (new_window) {
				const std::size_t rem = (f.tx_buf.size() < kMaxTcpTxBuf)
					? (kMaxTcpTxBuf - f.tx_buf.size()) : 0;
				*new_window = static_cast<std::uint16_t>(std::min<std::size_t>(65535u, rem));
			}
			return accepted;
		}
	}
	if (new_window) *new_window = 0;
	return 0;
}

void Pc386NetService::HandleNatTcpFin(const UserNetStack::TcpKey& key)
{
	for (auto& f : tcp_flows_) {
		if (f.key == key) {
			f.guest_fin_pending = true;
			if (!f.connecting && f.syn_acked && f.tx_buf.empty() && !f.guest_fin_sent && f.fd >= 0) {
				(void)shutdown(f.fd, SHUT_WR);
				f.guest_fin_sent = true;
				f.guest_fin_pending = false;
			}
			return;
		}
	}
}

void Pc386NetService::HandleNatTcpRst(const UserNetStack::TcpKey& key)
{
	for (auto it = tcp_flows_.begin(); it != tcp_flows_.end(); ++it) {
		if (it->key == key) {
			if (it->fd >= 0) close(it->fd);
			tcp_flows_.erase(it);
			return;
		}
	}
}

void Pc386NetService::HandleNatIcmpEcho(const Ipv4Addr& dst_ip, std::uint16_t id,
	std::uint16_t seq, const std::uint8_t* payload, std::size_t len, std::uint64_t now_ms)
{
	if (icmp_flows_.size() >= kMaxIcmpFlows) {
		ReapExpiredFlows(now_ms);
		if (icmp_flows_.size() >= kMaxIcmpFlows) return;
	}
	const int fd = CreateSocket(AF_INET, SOCK_DGRAM, IPPROTO_ICMP);
	if (fd < 0) return; // Unprivileged ICMP disabled on this kernel; degrade gracefully.
	std::vector<std::uint8_t> pkt(8 + len, 0);
	pkt[0] = 8; // Echo Request
	pkt[4] = static_cast<std::uint8_t>((id >> 8) & 0xFFu);
	pkt[5] = static_cast<std::uint8_t>(id & 0xFFu);
	pkt[6] = static_cast<std::uint8_t>((seq >> 8) & 0xFFu);
	pkt[7] = static_cast<std::uint8_t>(seq & 0xFFu);
	if (len > 0 && payload) std::memcpy(pkt.data() + 8, payload, len);
	struct sockaddr_in addr = MakeSockAddr(dst_ip, 0);
	if (sendto(fd, pkt.data(), pkt.size(), SendFlags(),
		reinterpret_cast<const struct sockaddr*>(&addr), sizeof(addr)) < 0) {
		close(fd);
		return;
	}
	IcmpFlow f;
	f.fd = fd;
	f.dst_ip = dst_ip;
	f.guest_id = id;
	f.seq = seq;
	f.last_active_ms = now_ms;
	icmp_flows_.push_back(f);
}

void Pc386NetService::ReapExpiredFlows(std::uint64_t now_ms)
{
	udp_flows_.erase(std::remove_if(udp_flows_.begin(), udp_flows_.end(),
		[now_ms](UdpFlow& f) {
			if (now_ms >= f.last_active_ms && (now_ms - f.last_active_ms) > kUdpTimeoutMs) {
				if (f.fd >= 0) close(f.fd);
				return true;
			}
			return false;
		}), udp_flows_.end());
	tcp_flows_.erase(std::remove_if(tcp_flows_.begin(), tcp_flows_.end(),
		[now_ms](TcpFlow& f) {
			if (now_ms >= f.last_active_ms && (now_ms - f.last_active_ms) > kTcpIdleTimeoutMs) {
				if (f.fd >= 0) close(f.fd);
				return true;
			}
			return false;
		}), tcp_flows_.end());
	icmp_flows_.erase(std::remove_if(icmp_flows_.begin(), icmp_flows_.end(),
		[now_ms](IcmpFlow& f) {
			if (now_ms >= f.last_active_ms && (now_ms - f.last_active_ms) > kIcmpTimeoutMs) {
				if (f.fd >= 0) close(f.fd);
				return true;
			}
			return false;
		}), icmp_flows_.end());
}

void Pc386NetService::WorkerMain()
{
	std::vector<std::uint8_t> rx_buf(2048);
	std::vector<std::uint8_t> tx_frame;
	std::uint64_t last_reap_ms = SteadyNowMs();

	for (;;) {
		std::shared_ptr<ResolveState> rs;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (stop_requested_) break;
			rs = resolve_state_;
		}
		const std::uint64_t now_ms = SteadyNowMs();

		// Check async hostname resolution completion.
		if (rs) {
			bool done = false, ok = false;
			Ipv4Addr ip{};
			std::uint16_t port = 0;
			{
				std::lock_guard<std::mutex> rlock(rs->mu);
				if (rs->done) {
					done = true;
					ok = rs->ok;
					ip = rs->ip;
					port = rs->port;
				}
			}
			if (done) {
				{
					std::lock_guard<std::mutex> lock(mutex_);
					if (resolve_state_ == rs) resolve_state_.reset();
				}
				if (ok) {
					remote_ep_.ip = ip;
					remote_ep_.port = port;
					has_remote_ep_ = true;
					if (config_.mode == "udp_l2") window_.SetLinkUp(true);
				}
			}
		}

		// Send DOSBox IPXNET registration request periodically until registered.
		if (config_.mode == "ipx_client" && has_remote_ep_ && !ipx_registered_ &&
			udp_fd_ >= 0 && now_ms >= next_ipx_reg_ms_) {
			const auto req = DosboxIpxHub::BuildRegistrationRequest();
			SendUdpTo(udp_fd_, remote_ep_, req.data(), req.size());
			next_ipx_reg_ms_ = now_ms + kIpxRegRetryMs;
		}

		// Poll up to 8 TX frames from the FPGA ring per loop iteration.
		for (int i = 0; i < 8; ++i) {
			if (!window_.PollTxFrame(&tx_frame)) break;
			HandleGuestTx(tx_frame, now_ms);
		}
		if (nat_stack_) {
			const std::size_t budget = (guest_rx_queue_.size() < kMaxRxQueue)
				? (kMaxRxQueue - guest_rx_queue_.size()) : 0;
			nat_stack_->TickTcp(now_ms, budget);
		}
		FlushGuestRx();

		// Gather sockets for poll().
		std::vector<struct pollfd> pfds;
		const std::size_t udp_main_idx = (udp_fd_ >= 0) ? pfds.size() : std::size_t(-1);
		if (udp_fd_ >= 0) pfds.push_back(pollfd{udp_fd_, POLLIN, 0});

		const std::size_t udp_flows_start = pfds.size();
		for (const auto& f : udp_flows_) pfds.push_back(pollfd{f.fd, POLLIN, 0});

		const std::size_t tcp_flows_start = pfds.size();
		for (const auto& f : tcp_flows_) {
			short ev = 0;
			if (!f.connecting && f.syn_acked && !f.remote_eof && nat_stack_ &&
				nat_stack_->TcpInboundSpace(f.key) > 0 && guest_rx_queue_.size() < (kMaxRxQueue / 2)) {
				ev |= POLLIN;
			}
			if (f.connecting || !f.tx_buf.empty()) ev |= POLLOUT;
			pfds.push_back(pollfd{f.fd, ev, 0});
		}

		const std::size_t icmp_flows_start = pfds.size();
		for (const auto& f : icmp_flows_) pfds.push_back(pollfd{f.fd, POLLIN, 0});

		if (!pfds.empty()) {
			(void)poll(pfds.data(), pfds.size(), 2);
		} else {
			std::this_thread::sleep_for(std::chrono::milliseconds(1));
		}

		const std::uint64_t after_ms = SteadyNowMs();

		// Main UDP socket (ipx_client / ipx_server / udp_l2).
		if (udp_main_idx != std::size_t(-1) && (pfds[udp_main_idx].revents & POLLIN)) {
			for (int n = 0; n < 16; ++n) {
				struct sockaddr_in from{};
				socklen_t from_len = sizeof(from);
				const ssize_t got = recvfrom(udp_fd_, rx_buf.data(), rx_buf.size(), 0,
					reinterpret_cast<struct sockaddr*>(&from), &from_len);
				if (got <= 0) break;
				DosboxIpxHub::Endpoint ep;
				std::memcpy(ep.ip.data(), &from.sin_addr.s_addr, 4);
				ep.port = ntohs(from.sin_port);

				if (config_.mode == "udp_l2") {
					if (static_cast<std::size_t>(got) >= generated::FesPc386NetMinFrameBytes &&
					    static_cast<std::size_t>(got) <= generated::FesPc386NetMaxFrameBytes) {
						QueueGuestRx(std::vector<std::uint8_t>(rx_buf.begin(), rx_buf.begin() + got));
					}
				} else if (config_.mode == "ipx_client") {
					if (!ipx_registered_) {
						MacAddr node{};
						if (DosboxIpxHub::ParseRegistrationReply(rx_buf.data(), static_cast<std::size_t>(got), &node)) {
							ipx_assigned_node_ = node;
							ipx_registered_ = true;
							window_.SetLinkUp(true);
						}
					} else {
						std::vector<std::uint8_t> eth;
						if (ipx_codec_.Wrap(rx_buf.data(), static_cast<std::size_t>(got),
							guest_mac_, ipx_assigned_node_, &eth)) {
							QueueGuestRx(std::move(eth));
						}
					}
				} else if (config_.mode == "ipx_server") {
					std::vector<DosboxIpxHub::Datagram> out;
					std::vector<std::uint8_t> local_ipx;
					ipx_hub_.OnUdpDatagram(ep, rx_buf.data(), static_cast<std::size_t>(got),
						after_ms, &out, &local_ipx);
					for (const auto& dg : out) {
						SendUdpTo(udp_fd_, dg.to, dg.payload.data(), dg.payload.size());
					}
					if (!local_ipx.empty()) {
						std::vector<std::uint8_t> eth;
						if (ipx_codec_.Wrap(local_ipx.data(), local_ipx.size(),
							guest_mac_, ipx_hub_.LocalNode(), &eth)) {
							QueueGuestRx(std::move(eth));
						}
					}
				}
			}
		}

		// NAT UDP flows.
		for (std::size_t i = 0; i < udp_flows_.size(); ++i) {
			if ((pfds[udp_flows_start + i].revents & POLLIN) == 0) continue;
			auto& f = udp_flows_[i];
			struct sockaddr_in from{};
			socklen_t from_len = sizeof(from);
			const ssize_t got = recvfrom(f.fd, rx_buf.data(), 1472, 0,
				reinterpret_cast<struct sockaddr*>(&from), &from_len);
			if (got >= 0 && nat_stack_) {
				f.last_active_ms = after_ms;
				if (f.is_dns) {
					nat_stack_->InjectDnsReply(f.src_port, rx_buf.data(), static_cast<std::size_t>(got));
				} else {
					Ipv4Addr src_ip{};
					std::memcpy(src_ip.data(), &from.sin_addr.s_addr, 4);
					nat_stack_->InjectUdpRx(src_ip, ntohs(from.sin_port), f.src_port,
						rx_buf.data(), static_cast<std::size_t>(got));
				}
			}
		}

		// NAT TCP flows.
		for (std::size_t i = tcp_flows_.size(); i-- > 0;) {
			const short rev = pfds[tcp_flows_start + i].revents;
			auto& f = tcp_flows_[i];
			bool close_flow = false;
			if (f.connecting && (rev & (POLLOUT | POLLERR | POLLHUP))) {
				int so_err = 0;
				socklen_t elen = sizeof(so_err);
				if (getsockopt(f.fd, SOL_SOCKET, SO_ERROR, &so_err, &elen) != 0 || so_err != 0) {
					if (nat_stack_) nat_stack_->InjectTcpRst(f.key);
					close_flow = true;
				} else {
					f.connecting = false;
					f.syn_acked = true;
					if (nat_stack_) nat_stack_->InjectTcpSynAck(f.key, after_ms);
					if (f.guest_fin_pending && f.tx_buf.empty() && !f.guest_fin_sent && f.fd >= 0) {
						(void)shutdown(f.fd, SHUT_WR);
						f.guest_fin_sent = true;
						f.guest_fin_pending = false;
					}
				}
			}
			if (!close_flow && f.syn_acked && !f.tx_buf.empty() && (rev & POLLOUT)) {
				std::vector<std::uint8_t> tmp(f.tx_buf.begin(), f.tx_buf.end());
				const ssize_t sent = send(f.fd, tmp.data(), tmp.size(), SendFlags());
				if (sent > 0) {
					f.tx_buf.erase(f.tx_buf.begin(), f.tx_buf.begin() + sent);
					f.last_active_ms = after_ms;
					if (nat_stack_) {
						const std::size_t rem = (f.tx_buf.size() < kMaxTcpTxBuf)
							? (kMaxTcpTxBuf - f.tx_buf.size()) : 0;
						nat_stack_->UpdateTcpLocalWindow(f.key,
							static_cast<std::uint16_t>(std::min<std::size_t>(65535u, rem)));
					}
				} else if (sent < 0 && errno != EAGAIN && errno != EWOULDBLOCK) {
					if (nat_stack_) nat_stack_->InjectTcpRst(f.key);
					close_flow = true;
				}
			}
			if (!close_flow && f.syn_acked && f.tx_buf.empty() && f.guest_fin_pending &&
				!f.guest_fin_sent && f.fd >= 0) {
				(void)shutdown(f.fd, SHUT_WR);
				f.guest_fin_sent = true;
				f.guest_fin_pending = false;
			}
			if (!close_flow && f.syn_acked && !f.remote_eof && (rev & (POLLIN | POLLHUP | POLLERR))) {
				const std::size_t in_space = nat_stack_ ? nat_stack_->TcpInboundSpace(f.key) : 0;
				if (in_space > 0) {
					const std::size_t max_read = std::min<std::size_t>(1400u, in_space);
					const ssize_t got = recv(f.fd, rx_buf.data(), max_read, 0);
					if (got > 0) {
						f.last_active_ms = after_ms;
						if (nat_stack_) {
							(void)nat_stack_->InjectTcpData(f.key, rx_buf.data(),
								static_cast<std::size_t>(got), after_ms);
						}
					} else if (got == 0) {
						f.remote_eof = true;
						if (nat_stack_) nat_stack_->InjectTcpFin(f.key, after_ms);
					} else if (errno != EAGAIN && errno != EWOULDBLOCK) {
						if (nat_stack_) nat_stack_->InjectTcpRst(f.key);
						close_flow = true;
					}
				}
			}
			if (!close_flow && f.remote_eof && f.tx_buf.empty() && !f.guest_fin_pending &&
				(!nat_stack_ || !nat_stack_->TcpHasPendingInbound(f.key))) {
				close_flow = true;
			}
			if (close_flow) {
				if (f.fd >= 0) close(f.fd);
				tcp_flows_.erase(tcp_flows_.begin() + static_cast<std::ptrdiff_t>(i));
			}
		}

		// NAT ICMP flows.
		for (std::size_t i = icmp_flows_.size(); i-- > 0;) {
			if ((pfds[icmp_flows_start + i].revents & POLLIN) == 0) continue;
			auto& f = icmp_flows_[i];
			const ssize_t got = recv(f.fd, rx_buf.data(), rx_buf.size(), 0);
			if (got >= 8 && rx_buf[0] == 0 && nat_stack_) {
				nat_stack_->InjectIcmpEchoReply(f.dst_ip, f.guest_id, f.seq,
					rx_buf.data() + 8, static_cast<std::size_t>(got) - 8);
			}
			close(f.fd);
			icmp_flows_.erase(icmp_flows_.begin() + static_cast<std::ptrdiff_t>(i));
		}

		if (nat_stack_) {
			const std::size_t budget = (guest_rx_queue_.size() < kMaxRxQueue)
				? (kMaxRxQueue - guest_rx_queue_.size()) : 0;
			nat_stack_->TickTcp(after_ms, budget);
		}
		FlushGuestRx();
		if (after_ms - last_reap_ms > 5000) {
			ReapExpiredFlows(after_ms);
			last_reap_ms = after_ms;
		}
		{
			std::lock_guard<std::mutex> lock(mutex_);
			cached_stats_ = window_.Stats();
		}
	}
}

} // namespace native
} // namespace mister
