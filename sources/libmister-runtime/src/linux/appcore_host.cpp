// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "linux/appcore_host.hpp"

#include <algorithm>
#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstddef>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/futex.h>
#include <linux/seccomp.h>
#include <pthread.h>
#include <sched.h>
#include <setjmp.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/socket.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>

namespace mister {
namespace linux_os {

int CreateAppCoreMemfd(const char* name, std::size_t size)
{
#ifndef MFD_CLOEXEC
#define MFD_CLOEXEC 0x0001u
#endif
	const int fd = static_cast<int>(syscall(SYS_memfd_create, name, MFD_CLOEXEC));
	if (fd < 0) return -1;
	if (ftruncate(fd, static_cast<off_t>(size)) != 0) {
		close(fd);
		return -1;
	}
	return fd;
}

void SecureZeroMemory(void* ptr, std::size_t bytes)
{
	if (ptr == nullptr || bytes == 0) return;
	volatile std::uint8_t* p = static_cast<volatile std::uint8_t*>(ptr);
	for (std::size_t i = 0; i < bytes; ++i) {
		p[i] = 0;
	}
}

namespace {

constexpr std::uint64_t kCoreMMIOBase = 0x20020000ull;
constexpr std::size_t kCoreMMIOSize = 0x10000u;
constexpr std::size_t kGuardStackSize = 64u * 1024u;
constexpr std::size_t kMaxSpans = 16u;
constexpr std::size_t kMaxPassedFds = 9u;
constexpr std::uint32_t kMaxTestCase = 18u;
constexpr std::size_t kCaptureBeaconOffset = kAppCoreCaptureSlotBytes - 64u + 8u * 4u;

#if defined(__aarch64__)
constexpr std::uint32_t kExpectedAuditArch = AUDIT_ARCH_AARCH64;
#elif defined(__x86_64__)
constexpr std::uint32_t kExpectedAuditArch = AUDIT_ARCH_X86_64;
#elif defined(__arm__)
constexpr std::uint32_t kExpectedAuditArch = AUDIT_ARCH_ARM;
#else
constexpr std::uint32_t kExpectedAuditArch = 0;
#endif

#ifndef SECCOMP_SET_MODE_FILTER
#define SECCOMP_SET_MODE_FILTER 1
#endif
#ifndef SECCOMP_FILTER_FLAG_TSYNC
#define SECCOMP_FILTER_FLAG_TSYNC (1UL << 0)
#endif
#ifndef SECCOMP_RET_KILL_PROCESS
#define SECCOMP_RET_KILL_PROCESS 0x80000000U
#endif
#ifndef SYS_seccomp
#if defined(__x86_64__)
#define SYS_seccomp 317
#elif defined(__aarch64__)
#define SYS_seccomp 277
#elif defined(__arm__)
#define SYS_seccomp 383
#endif
#endif

struct WireSpan {
	std::uint64_t offset;
	std::uint64_t bytes;
	std::uint32_t perm;
	std::uint32_t pad;
};

struct WirePayload {
	AppCoreHostLaunchConfig cfg;
	WireSpan spans[kMaxSpans];
};

bool SendConfigAndFds(int sock, const WirePayload& payload, const int* fds, std::size_t fd_count)
{
	iovec iov{};
	iov.iov_base = const_cast<WirePayload*>(&payload);
	iov.iov_len = sizeof(payload);
	char cmsg_buf[CMSG_SPACE(sizeof(int) * kMaxPassedFds)] = {};
	msghdr msg{};
	msg.msg_iov = &iov;
	msg.msg_iovlen = 1;
	if (fd_count > 0) {
		msg.msg_control = cmsg_buf;
		msg.msg_controllen = CMSG_SPACE(sizeof(int) * fd_count);
		cmsghdr* cmsg = CMSG_FIRSTHDR(&msg);
		cmsg->cmsg_level = SOL_SOCKET;
		cmsg->cmsg_type = SCM_RIGHTS;
		cmsg->cmsg_len = CMSG_LEN(sizeof(int) * fd_count);
		std::memcpy(CMSG_DATA(cmsg), fds, sizeof(int) * fd_count);
	}
	return sendmsg(sock, &msg, MSG_NOSIGNAL) == static_cast<ssize_t>(sizeof(payload));
}

bool RecvConfigAndFds(int sock, WirePayload* payload, int* fds, std::size_t* fd_count)
{
	iovec iov{};
	iov.iov_base = payload;
	iov.iov_len = sizeof(*payload);
	char cmsg_buf[CMSG_SPACE(sizeof(int) * kMaxPassedFds)] = {};
	msghdr msg{};
	msg.msg_iov = &iov;
	msg.msg_iovlen = 1;
	msg.msg_control = cmsg_buf;
	msg.msg_controllen = sizeof(cmsg_buf);
	const ssize_t n = recvmsg(sock, &msg, MSG_CMSG_CLOEXEC);
	if (n != static_cast<ssize_t>(sizeof(*payload))) return false;
	*fd_count = 0;
	for (cmsghdr* cmsg = CMSG_FIRSTHDR(&msg); cmsg != nullptr; cmsg = CMSG_NXTHDR(&msg, cmsg)) {
		if (cmsg->cmsg_level == SOL_SOCKET && cmsg->cmsg_type == SCM_RIGHTS) {
			const std::size_t bytes = cmsg->cmsg_len - CMSG_LEN(0);
			const std::size_t count = std::min<std::size_t>(bytes / sizeof(int), kMaxPassedFds);
			std::memcpy(fds, CMSG_DATA(cmsg), count * sizeof(int));
			*fd_count = count;
		}
	}
	return true;
}

bool InstallSeccompFilter(bool allow_presenter_mprotect, std::uintptr_t slot0_va, std::uintptr_t slot1_va)
{
	if (kExpectedAuditArch == 0) return false;
	const std::uint32_t allowed[] = {
#ifdef SYS_futex
		static_cast<std::uint32_t>(SYS_futex),
#endif
#ifdef SYS_clock_gettime
		static_cast<std::uint32_t>(SYS_clock_gettime),
#endif
#ifdef SYS_clock_nanosleep
		static_cast<std::uint32_t>(SYS_clock_nanosleep),
#endif
#ifdef SYS_nanosleep
		static_cast<std::uint32_t>(SYS_nanosleep),
#endif
#ifdef SYS_sched_yield
		static_cast<std::uint32_t>(SYS_sched_yield),
#endif
#ifdef SYS_rt_sigreturn
		static_cast<std::uint32_t>(SYS_rt_sigreturn),
#endif
#ifdef SYS_rt_sigprocmask
		static_cast<std::uint32_t>(SYS_rt_sigprocmask),
#endif
#ifdef SYS_tgkill
		static_cast<std::uint32_t>(SYS_tgkill),
#endif
#ifdef SYS_gettid
		static_cast<std::uint32_t>(SYS_gettid),
#endif
#ifdef SYS_getpid
		static_cast<std::uint32_t>(SYS_getpid),
#endif
#ifdef SYS_exit
		static_cast<std::uint32_t>(SYS_exit),
#endif
#ifdef SYS_exit_group
		static_cast<std::uint32_t>(SYS_exit_group),
#endif
	};

	std::vector<sock_filter> filter;
	// Verify architecture matches expected audit arch.
	filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(seccomp_data, arch)));
	filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, kExpectedAuditArch, 1, 0));
	filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));
	// Load syscall number.
	filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(seccomp_data, nr)));
	for (std::uint32_t nr : allowed) {
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, nr, 0, 1));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW));
	}

#ifdef SYS_mprotect
	if (allow_presenter_mprotect && slot0_va != 0 && slot1_va != 0) {
		// Range- and prot-locked SYS_mprotect strictly for the two 4 MiB presenter slots:
		//   args[0] == slot0_va || args[0] == slot1_va (full 64-bit check)
		//   args[1] == 0x00400000 (4 MiB, hi == 0)
		//   args[2] == PROT_NONE (0) || PROT_READ|PROT_WRITE (3) (hi == 0, NEVER PROT_EXEC)
		const auto s0_lo = static_cast<std::uint32_t>(slot0_va & 0xffffffffull);
		const auto s0_hi = static_cast<std::uint32_t>(static_cast<std::uint64_t>(slot0_va) >> 32);
		const auto s1_lo = static_cast<std::uint32_t>(slot1_va & 0xffffffffull);
		const auto s1_hi = static_cast<std::uint32_t>(static_cast<std::uint64_t>(slot1_va) >> 32);
		const auto arg0_lo = static_cast<std::uint32_t>(offsetof(seccomp_data, args[0]));
		const auto arg0_hi = arg0_lo + 4u;
		const auto arg1_lo = static_cast<std::uint32_t>(offsetof(seccomp_data, args[1]));
		const auto arg1_hi = arg1_lo + 4u;
		const auto arg2_lo = static_cast<std::uint32_t>(offsetof(seccomp_data, args[2]));
		const auto arg2_hi = arg2_lo + 4u;

		const std::size_t nr_jump_idx = filter.size();
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, static_cast<std::uint32_t>(SYS_mprotect), 0, 0));

		// Check len == 4 MiB (hi==0, lo==0x00400000).
		std::vector<std::size_t> kill_jumps;
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg1_hi));
		kill_jumps.push_back(filter.size());
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 0u, 1, 0));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg1_lo));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, static_cast<std::uint32_t>(kAppCoreScanoutSlotBytes), 1, 0));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));

		// Check prot == PROT_NONE (0) || PROT_READ|PROT_WRITE (3), hi==0.
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg2_hi));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 0u, 1, 0));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg2_lo));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, PROT_NONE, 2, 0));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, PROT_READ | PROT_WRITE, 1, 0));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));

		// Check addr == slot0_va || addr == slot1_va (full 64-bit).
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg0_lo));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, s0_lo, 0, 3));
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg0_hi));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, s0_hi, 0, 1));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW));
		// Reload arg0_lo for slot1 check.
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg0_lo));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, s1_lo, 0, 3));
		filter.push_back(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, arg0_hi));
		filter.push_back(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, s1_hi, 0, 1));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW));
		filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));

		const std::size_t after_mprotect = filter.size();
		filter[nr_jump_idx].jf = static_cast<std::uint8_t>(after_mprotect - nr_jump_idx - 1u);
		(void)kill_jumps;
	}
#else
	(void)allow_presenter_mprotect;
	(void)slot0_va;
	(void)slot1_va;
#endif

	// Default: kill entire process immediately.
	filter.push_back(BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS));

	sock_fprog prog{};
	prog.len = static_cast<unsigned short>(filter.size());
	prog.filter = filter.data();

	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0) return false;
#ifdef SYS_seccomp
	return syscall(SYS_seccomp, SECCOMP_SET_MODE_FILTER, SECCOMP_FILTER_FLAG_TSYNC, &prog) == 0;
#else
	return prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog) == 0;
#endif
}

// Matching binary ABI for fes_host_api_v1_t and fes_routine_ctx_t (fes_appcore.h).
struct AppCoreHostAPIV1 {
	std::uint32_t struct_size;
	std::uint32_t version;
	const void* input;
	const void* viewport;
	int (*media_try_submit)(const AppCoreMediaReq* req);
	int (*media_try_poll)(AppCoreMediaResp* out);
	void (*log_utf8)(const char* ptr, std::uint32_t len);
	int (*scanout_present)(std::uint32_t slot_index, std::uint32_t crop_960);
	void (*jit_flush_all)(void);
};

struct AppCoreRoutineCtx {
	std::uint32_t abi_version;
	std::uint32_t slot_id;
	volatile std::uint32_t* stop_req;
	std::uint64_t cntfrq_hz;

	void* scratch_mem;
	std::uint64_t scratch_bytes;
	void* shared_mem;
	std::uint64_t shared_bytes;
	void* hps_window_mem;
	std::uint64_t hps_window_bytes;
	void* coherent_mem;
	std::uint64_t coherent_bytes;

	std::uint8_t* jit_rw;
	const void* jit_rx;
	std::uint64_t jit_bytes;

	volatile std::uint32_t* mmio_core;
	std::uint64_t mmio_core_bytes;
	volatile void* burst_window;
	std::uint64_t burst_bytes;
	void* scanout_slots[2];
	const void* capture_slots[3];
	const std::uint32_t* raster_beacon;

	const AppCoreHostAPIV1* host;
};

#if defined(__aarch64__) || defined(__LP64__)
// These ABI sizes only hold on 64-bit LP64 hosts (DE25 aarch64 and x86_64 CI);
// 32-bit armhf kit-software compiles this file without executing aarch64 ELFs.
static_assert(sizeof(AppCoreHostAPIV1) == 64, "AppCoreHostAPIV1 size");
static_assert(sizeof(AppCoreRoutineCtx) == 200, "AppCoreRoutineCtx size");
#endif

AppCoreHostControlPage* g_ctrl = nullptr;
AppCoreHostLogRing* g_log_ring = nullptr;
AppCoreMediaRing* g_media_ring = nullptr;
std::uint8_t* g_jit_rw = nullptr;
void* g_jit_rx = nullptr;
std::uint64_t g_jit_bytes = 0;
bool g_is_presenter = false;
void* g_presenter_slots[2] = {nullptr, nullptr};

int HostMediaTrySubmit(const AppCoreMediaReq* req)
{
	if (g_media_ring == nullptr || req == nullptr) return -EINVAL;
	const std::uint64_t head = g_media_ring->req_head.load(std::memory_order_relaxed);
	const std::uint64_t tail = g_media_ring->req_tail.load(std::memory_order_acquire);
	if (head - tail >= 16u) return -EAGAIN;
	g_media_ring->reqs[head & 15u] = *req;
	g_media_ring->req_head.store(head + 1u, std::memory_order_release);
	return 0;
}

int HostMediaTryPoll(AppCoreMediaResp* out)
{
	if (g_media_ring == nullptr || out == nullptr) return -EINVAL;
	const std::uint64_t head = g_media_ring->resp_head.load(std::memory_order_acquire);
	const std::uint64_t tail = g_media_ring->resp_tail.load(std::memory_order_relaxed);
	if (head == tail) return -EAGAIN;
	*out = g_media_ring->resps[tail & 15u];
	g_media_ring->resp_tail.store(tail + 1u, std::memory_order_release);
	return 0;
}

void HostLogUtf8(const char* ptr, std::uint32_t len)
{
	if (g_log_ring == nullptr || ptr == nullptr || len == 0) return;
	const std::uint32_t n = std::min<std::uint32_t>(len, 256u);
	std::uint64_t head = g_log_ring->head.load(std::memory_order_relaxed);
	for (std::uint32_t i = 0; i < n; ++i) {
		g_log_ring->buf[head % kAppCoreLogRingCap] = ptr[i];
		++head;
	}
	g_log_ring->head.store(head, std::memory_order_release);
}

int HostScanoutPresent(std::uint32_t slot_index, std::uint32_t crop_960)
{
	if (!g_is_presenter || g_ctrl == nullptr || g_presenter_slots[0] == nullptr || g_presenter_slots[1] == nullptr)
		return -EPERM;
	if (slot_index >= 2u || crop_960 >= 2u) return -EINVAL;
	if (slot_index != g_ctrl->present_back_slot.load(std::memory_order_acquire)) return -EINVAL;
	if (crop_960 != 0u && g_ctrl->present_crop_allowed.load(std::memory_order_acquire) == 0u) return -EINVAL;

	// Immediately revoke access to the submitted slot before waking parent.
	if (mprotect(g_presenter_slots[slot_index], kAppCoreScanoutSlotBytes, PROT_NONE) != 0) {
		return -EIO;
	}

	g_ctrl->present_slot.store(slot_index, std::memory_order_relaxed);
	g_ctrl->present_crop.store(crop_960, std::memory_order_relaxed);
	const std::uint32_t req = g_ctrl->present_req_seq.load(std::memory_order_relaxed) + 1u;
	g_ctrl->present_req_seq.store(req, std::memory_order_release);
	(void)syscall(SYS_futex, reinterpret_cast<std::uint32_t*>(&g_ctrl->present_req_seq), FUTEX_WAKE, 1, nullptr, nullptr, 0);

	for (;;) {
		const std::uint32_t done = g_ctrl->present_done_seq.load(std::memory_order_acquire);
		if (done == req) break;
		if (g_ctrl->stop_req.load(std::memory_order_acquire) != 0u) return -ECANCELED;
		timespec ts{0, 1000000}; // 1 ms wake check for stop_req
		(void)syscall(SYS_futex, reinterpret_cast<std::uint32_t*>(&g_ctrl->present_done_seq), FUTEX_WAIT, done, &ts, nullptr, 0);
	}

	const std::int32_t st = g_ctrl->present_status.load(std::memory_order_acquire);
	const std::uint32_t next_back = g_ctrl->present_back_slot.load(std::memory_order_acquire);
	if (next_back < 2u) {
		(void)mprotect(g_presenter_slots[next_back], kAppCoreScanoutSlotBytes, PROT_READ | PROT_WRITE);
		__atomic_store_n(reinterpret_cast<std::uint32_t*>(g_ctrl->viewport_hint + 16), next_back, __ATOMIC_RELEASE);
	}
	g_ctrl->present_calls.fetch_add(1u, std::memory_order_relaxed);
	return st;
}

void HostJitFlushAll(void)
{
	if (g_jit_rx != nullptr && g_jit_bytes > 0) {
		char* start = static_cast<char*>(g_jit_rx);
		__builtin___clear_cache(start, start + g_jit_bytes);
	}
}

void HostJitPublishRange(std::uint64_t offset, std::uint64_t len)
{
#if defined(__aarch64__)
	if (g_jit_rw != nullptr && g_jit_rx != nullptr) {
		std::uintptr_t rw = reinterpret_cast<std::uintptr_t>(g_jit_rw) + static_cast<std::uintptr_t>(offset);
		std::uintptr_t rx = reinterpret_cast<std::uintptr_t>(g_jit_rx) + static_cast<std::uintptr_t>(offset);
		const std::uintptr_t end_rw = rw + static_cast<std::uintptr_t>(len);
		const std::uintptr_t end_rx = rx + static_cast<std::uintptr_t>(len);
		for (std::uintptr_t p = rw & ~std::uintptr_t{63u}; p < end_rw; p += 64u) {
			__asm__ volatile("dc cvau, %0" :: "r"(p) : "memory");
		}
		__asm__ volatile("dsb ish" ::: "memory");
		for (std::uintptr_t p = rx & ~std::uintptr_t{63u}; p < end_rx; p += 64u) {
			__asm__ volatile("ic ivau, %0" :: "r"(p) : "memory");
		}
		__asm__ volatile("dsb ish; isb" ::: "memory");
	}
#else
	(void)offset;
	(void)len;
	HostJitFlushAll();
#endif
}

std::uint64_t ReadHostCntFrqHz()
{
#if defined(__aarch64__)
	std::uint64_t frq = 0;
	__asm__ volatile("mrs %0, cntfrq_el0" : "=r"(frq));
	if (frq != 0) return frq;
#endif
	return 1000000000ull;
}

#if defined(__aarch64__)
std::uint64_t ReadHostCntPct()
{
	std::uint64_t pct = 0;
	__asm__ volatile("mrs %0, cntvct_el0" : "=r"(pct));
	return pct;
}
#endif

sigjmp_buf g_step_jmp;
volatile sig_atomic_t g_in_step = 0;
volatile sig_atomic_t g_fault_kind = 0; // 1=fault, 2=fuse
std::atomic<std::uint64_t> g_step_gen{0};
std::atomic<std::uint64_t> g_step_start_ns{0};

void ChildSignalHandler(int sig)
{
	if (!g_in_step) _exit(128 + sig);
	g_fault_kind = (sig == SIGUSR1) ? 2 : 1;
	siglongjmp(g_step_jmp, g_fault_kind);
}

void InstallSignalHandlers(void* alt_stack, std::size_t alt_size)
{
	stack_t ss{};
	ss.ss_sp = alt_stack;
	ss.ss_size = alt_size;
	ss.ss_flags = 0;
	sigaltstack(&ss, nullptr);

	struct sigaction sa{};
	sa.sa_handler = ChildSignalHandler;
	sigemptyset(&sa.sa_mask);
	sa.sa_flags = SA_ONSTACK | SA_NODEFER;
	sigaction(SIGSEGV, &sa, nullptr);
	sigaction(SIGBUS, &sa, nullptr);
	sigaction(SIGILL, &sa, nullptr);
	sigaction(SIGFPE, &sa, nullptr);
	sigaction(SIGUSR1, &sa, nullptr);
}

void PinCurrentThread(int cpu)
{
	if (cpu < 0) return;
	cpu_set_t set;
	CPU_ZERO(&set);
	CPU_SET(cpu, &set);
	(void)sched_setaffinity(0, sizeof(set), &set);
}

std::uint64_t NowNanos()
{
	timespec ts{};
	clock_gettime(CLOCK_MONOTONIC, &ts);
	return static_cast<std::uint64_t>(ts.tv_sec) * 1000000000ull +
		static_cast<std::uint64_t>(ts.tv_nsec);
}

inline void ArmStepFuse()
{
	const std::uint64_t even = g_step_gen.load(std::memory_order_relaxed) & ~std::uint64_t{1u};
	g_step_start_ns.store(NowNanos(), std::memory_order_relaxed);
	g_step_gen.store(even + 1u, std::memory_order_release);
	g_in_step = 1;
}

inline void DisarmStepFuse()
{
	g_in_step = 0;
	const std::uint64_t cur = g_step_gen.load(std::memory_order_relaxed);
	if ((cur & 1u) != 0u) {
		g_step_gen.store(cur + 1u, std::memory_order_release);
	}
}

std::thread StartFuseWatchdog(std::atomic<bool>& wd_done, std::uint32_t fuse_ms)
{
	const pid_t self_pid = getpid();
	const pid_t main_tid = static_cast<pid_t>(syscall(SYS_gettid));
	const std::uint64_t effective_ms = fuse_ms > 0 ? fuse_ms : 2u;
	const std::uint64_t fuse_ns = effective_ms * 1000000ull;
	std::atomic<bool> wd_started{false};
	std::thread t([&wd_done, &wd_started, self_pid, main_tid, fuse_ns]() {
		wd_started.store(true, std::memory_order_release);
		std::uint64_t signaled_gen = 0;
		while (!wd_done.load(std::memory_order_acquire)) {
			if (g_in_step) {
				const std::uint64_t gen = g_step_gen.load(std::memory_order_acquire);
				const std::uint64_t start = g_step_start_ns.load(std::memory_order_relaxed);
				if ((gen & 1u) != 0u && gen != signaled_gen && start != 0u) {
					const std::uint64_t now = NowNanos();
					if (now >= start && now - start >= fuse_ns) {
						if (g_in_step && g_step_gen.load(std::memory_order_acquire) == gen) {
							signaled_gen = gen;
							(void)syscall(SYS_tgkill, self_pid, main_tid, SIGUSR1);
						}
					}
				}
			}
			timespec ts{0, 500000};
			nanosleep(&ts, nullptr);
		}
	});
	while (!wd_started.load(std::memory_order_acquire)) {
		sched_yield();
	}
	return t;
}

void EmitReturn42(std::uint8_t* rw)
{
#if defined(__x86_64__)
	// mov eax, 42; ret
	const std::uint8_t code[] = {0xb8, 0x2a, 0x00, 0x00, 0x00, 0xc3};
	std::memcpy(rw, code, sizeof(code));
#elif defined(__aarch64__)
	// mov w0, #42; ret
	const std::uint32_t code[] = {0x52800540u, 0xd65f03c0u};
	std::memcpy(rw, code, sizeof(code));
#else
	(void)rw;
#endif
}

static void* g_test_fault_page = nullptr;
static void* g_capture_map = nullptr;
static void* g_coherent_map = nullptr;
static std::uint64_t g_coherent_bytes = 0;

int RunChildTestCase(AppCoreHostTestCase tc, AppCoreHostControlPage* ctrl,
	std::uint8_t* shared, std::size_t shared_bytes)
{
	if (tc == AppCoreHostTestCase::forbidden_openat) {
		ctrl->ready.store(1, std::memory_order_release);
		(void)syscall(SYS_openat, AT_FDCWD, "/etc/passwd", O_RDONLY, 0);
		return 1;
	}
	if (tc == AppCoreHostTestCase::segfault_retire) {
		ctrl->ready.store(1, std::memory_order_release);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			volatile int* bad = static_cast<volatile int*>(g_test_fault_page);
			if (bad != nullptr) *bad = 42;
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
			ctrl->faulted.store(1, std::memory_order_release);
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			ctrl->steps.fetch_add(1, std::memory_order_relaxed);
			sched_yield();
		}
		return 0;
	}
	if (tc == AppCoreHostTestCase::hung_step_fuse) {
		ctrl->ready.store(1, std::memory_order_release);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			for (;;) {}
		} else {
			DisarmStepFuse();
			ctrl->fuse_trips.fetch_add(1, std::memory_order_release);
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			ctrl->steps.fetch_add(1, std::memory_order_relaxed);
			sched_yield();
		}
		return 0;
	}
	if (tc == AppCoreHostTestCase::hung_run_sigkill) {
		ctrl->ready.store(1, std::memory_order_release);
		for (;;) {}
	}
	if (tc == AppCoreHostTestCase::media_ring_roundtrip) {
		if (shared == nullptr || shared_bytes < sizeof(AppCoreMediaRing) + 64) return 2;
		auto* ring = reinterpret_cast<AppCoreMediaRing*>(shared);
		const std::uint64_t head = ring->req_head.load(std::memory_order_relaxed);
		AppCoreMediaReq req{};
		req.unit = 1;
		req.op = 1;
		req.lba_or_offset = 42;
		req.len = 16;
		req.shared_buf_offset = sizeof(AppCoreMediaRing);
		req.tag = 0x123456789abcdef0ull;
		ring->reqs[head & 15] = req;
		ring->req_head.store(head + 1, std::memory_order_release);
		ctrl->ready.store(1, std::memory_order_release);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			const std::uint64_t rhead = ring->resp_head.load(std::memory_order_acquire);
			const std::uint64_t rtail = ring->resp_tail.load(std::memory_order_relaxed);
			if (rhead != rtail) {
				const AppCoreMediaResp resp = ring->resps[rtail & 15];
				ring->resp_tail.store(rtail + 1, std::memory_order_release);
				if (resp.tag == req.tag && resp.status == 0) {
					ctrl->steps.store(resp.bytes_transferred, std::memory_order_release);
					break;
				}
			}
			sched_yield();
		}
		return 0;
	}
	if (tc == AppCoreHostTestCase::rapid_short_steps) {
		ctrl->ready.store(1, std::memory_order_release);
		for (volatile int i = 0; i < 40; ++i) {
			if (sigsetjmp(g_step_jmp, 1) == 0) {
				ArmStepFuse();
				const std::uint64_t end = NowNanos() + 250000ull;
				while (NowNanos() < end) {}
				DisarmStepFuse();
				ctrl->steps.fetch_add(1, std::memory_order_release);
			} else {
				DisarmStepFuse();
				ctrl->fuse_trips.fetch_add(1, std::memory_order_release);
				ctrl->faulted.store(1, std::memory_order_release);
				break;
			}
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::jit_dual_alias_exec) {
		if (g_jit_rw == nullptr || g_jit_rx == nullptr) return 2;
		EmitReturn42(g_jit_rw);
		HostJitPublishRange(0, 64);
		using Fn = int (*)();
		const int v = reinterpret_cast<Fn>(g_jit_rx)();
		ctrl->test_out0.store(static_cast<std::uint32_t>(v), std::memory_order_release);
		ctrl->ready.store(1, std::memory_order_release);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::jit_nonexec_slot) {
		ctrl->test_out0.store(g_jit_rw != nullptr ? 1u : 0u, std::memory_order_relaxed);
		ctrl->test_out1.store(g_jit_rx == nullptr ? 1u : 0u, std::memory_order_release);
		ctrl->ready.store(1, std::memory_order_release);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::jit_write_rx_fault) {
		ctrl->ready.store(1, std::memory_order_release);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			volatile std::uint32_t* rx = static_cast<volatile std::uint32_t*>(g_jit_rx);
			if (rx != nullptr) *rx = 0xdeadbeefu;
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
			ctrl->faulted.store(1, std::memory_order_release);
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::jit_exec_rw_fault) {
		if (g_jit_rw == nullptr) return 2;
		EmitReturn42(g_jit_rw);
		ctrl->ready.store(1, std::memory_order_release);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			using Fn = int (*)();
			(void)reinterpret_cast<Fn>(g_jit_rw)();
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
			ctrl->faulted.store(1, std::memory_order_release);
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::presenter_mprotect_exec_seccomp) {
		ctrl->ready.store(1, std::memory_order_release);
		(void)syscall(SYS_mprotect, g_presenter_slots[0], kAppCoreScanoutSlotBytes, PROT_READ | PROT_EXEC);
		return 1; // must be killed by seccomp SIGSYS
	}
	if (tc == AppCoreHostTestCase::presenter_mprotect_bad_addr_seccomp) {
		ctrl->ready.store(1, std::memory_order_release);
		void* target = g_jit_rw != nullptr ? static_cast<void*>(g_jit_rw) : static_cast<void*>(ctrl);
		(void)syscall(SYS_mprotect, target, kAppCoreScanoutSlotBytes, PROT_READ | PROT_WRITE);
		return 1; // must be killed by seccomp SIGSYS
	}
	if (tc == AppCoreHostTestCase::presenter_flip_and_revoke_fault) {
		const std::uint32_t back = ctrl->present_back_slot.load(std::memory_order_acquire);
		const std::uint32_t vp_back = __atomic_load_n(
			reinterpret_cast<const volatile std::uint32_t*>(ctrl->viewport_hint + 16), __ATOMIC_ACQUIRE);
		if (back >= 2u || vp_back != back || g_presenter_slots[back] == nullptr) return 2;
		auto* px = static_cast<std::uint32_t*>(g_presenter_slots[back]);
		px[0] = 0xFF224466u;
		px[1] = 0xFF224466u;
		ctrl->ready.store(1, std::memory_order_release);
		const int rc = HostScanoutPresent(back, 0u);
		const std::uint32_t vp_after = __atomic_load_n(
			reinterpret_cast<const volatile std::uint32_t*>(ctrl->viewport_hint + 16), __ATOMIC_ACQUIRE);
		ctrl->test_out0.store(vp_after, std::memory_order_release);
		ctrl->test_rc0.store(rc, std::memory_order_release);
		// Now `back` is revoked (PROT_NONE); writing it MUST SIGSEGV into handler.
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			volatile std::uint32_t* revoked = static_cast<volatile std::uint32_t*>(g_presenter_slots[back]);
			*revoked = 0xDEADBEEFu;
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
			ctrl->faulted.store(1, std::memory_order_release);
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::presenter_overlay_crop_reject) {
		ctrl->ready.store(1, std::memory_order_release);
		while (ctrl->viewport_hint[8] == 0 && ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			sched_yield();
		}
		const std::uint32_t back = ctrl->present_back_slot.load(std::memory_order_acquire);
		std::uint32_t crop_allowed = 0;
		std::memcpy(&crop_allowed, ctrl->viewport_hint + 12, sizeof(crop_allowed));
		ctrl->test_out0.store(crop_allowed, std::memory_order_relaxed);
		ctrl->test_rc0.store(HostScanoutPresent(back, 1u), std::memory_order_release);
		auto* px = static_cast<std::uint32_t*>(g_presenter_slots[back]);
		px[0] = 0x00102030u;
		px[1280 + 165] = 0x00102030u;
		ctrl->test_rc1.store(HostScanoutPresent(back, 0u), std::memory_order_release);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::shared_arena_peer_and_input) {
		if (shared == nullptr || shared_bytes < 0x600u) return 2;
		auto* s32 = reinterpret_cast<volatile std::uint32_t*>(shared);
		// Distinguish peer role via ctrl->test_out1 (0=writer/input-reader, 1=reader/responder).
		ctrl->ready.store(1, std::memory_order_release);
		while (ctrl->test_out0.load(std::memory_order_acquire) == 0 &&
			ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			sched_yield();
		}
		if (ctrl->test_out1.load(std::memory_order_acquire) == 0u) {
			__atomic_store_n(&s32[0x500 / 4], 0xC0DEC0DEu, __ATOMIC_RELEASE);
			// Wait for peer response in shared_mem+0x508.
			while (__atomic_load_n(&s32[0x508 / 4], __ATOMIC_ACQUIRE) != 0xFEEDFACEu &&
				ctrl->stop_req.load(std::memory_order_acquire) == 0) {
				sched_yield();
			}
			// Wait for live seqlocked fes_input_snapshot_t update (pad_buttons[0] == 0x55 && kbd_hid[2] == 0x04).
			while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
				auto* seq_ptr = reinterpret_cast<const std::uint64_t*>(ctrl->input_snapshot);
				const std::uint64_t seq0 = __atomic_load_n(seq_ptr, __ATOMIC_ACQUIRE);
				if ((seq0 & 1u) != 0u) { sched_yield(); continue; }
				std::uint32_t pad0 = 0;
				std::uint8_t kbd2 = 0;
				std::memcpy(&pad0, ctrl->input_snapshot + 0x18, sizeof(pad0));
				std::memcpy(&kbd2, ctrl->input_snapshot + 0x58 + 2, sizeof(kbd2));
				const std::uint64_t seq1 = __atomic_load_n(seq_ptr, __ATOMIC_ACQUIRE);
				if (seq0 == seq1 && pad0 == 0x55u && kbd2 == 0x04u) {
					__atomic_store_n(&s32[0x504 / 4], 0x55AA55AAu, __ATOMIC_RELEASE);
					ctrl->steps.store(1, std::memory_order_release);
					break;
				}
				sched_yield();
			}
		} else {
			while (__atomic_load_n(&s32[0x500 / 4], __ATOMIC_ACQUIRE) != 0xC0DEC0DEu &&
				ctrl->stop_req.load(std::memory_order_acquire) == 0) {
				sched_yield();
			}
			__atomic_store_n(&s32[0x508 / 4], 0xFEEDFACEu, __ATOMIC_RELEASE);
			ctrl->steps.store(1, std::memory_order_release);
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::coherent_arena_rw_and_wakeup) {
		if (g_coherent_map == nullptr || g_coherent_bytes < 262144u) return 2;
		ctrl->ready.store(1, std::memory_order_release);
		auto* coh32 = static_cast<volatile std::uint32_t*>(g_coherent_map);
		// Wait for parent to publish 0xC04E0001u in coherent arena word 0.
		while (__atomic_load_n(&coh32[0], __ATOMIC_ACQUIRE) != 0xC04E0001u) {
			if (ctrl->stop_req.load(std::memory_order_acquire) != 0) return 3;
			sched_yield();
		}
		__atomic_store_n(&coh32[1], 0xA5A55A5Au, __ATOMIC_RELEASE);
		ctrl->test_out0.store(__atomic_load_n(&coh32[0], __ATOMIC_RELAXED), std::memory_order_relaxed);
		ctrl->test_out1.store(static_cast<std::uint32_t>(g_coherent_bytes), std::memory_order_relaxed);
		ctrl->steps.store(1, std::memory_order_release);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	if (tc == AppCoreHostTestCase::coherent_arena_mprotect_exec_seccomp) {
		if (g_coherent_map == nullptr || g_coherent_bytes == 0) return 2;
		(void)mprotect(g_coherent_map, static_cast<std::size_t>(g_coherent_bytes), PROT_READ | PROT_WRITE | PROT_EXEC);
		return 4;
	}
	if (tc == AppCoreHostTestCase::presenter_capture_ro_and_media) {
		if (g_capture_map == nullptr || shared == nullptr || shared_bytes < sizeof(AppCoreMediaRing) + 64u) return 2;
		const auto* cap = static_cast<const std::uint8_t*>(g_capture_map);
		const std::uint32_t cap_magic = *reinterpret_cast<const std::uint32_t*>(cap);
		const std::uint32_t beacon = *reinterpret_cast<const std::uint32_t*>(cap + kCaptureBeaconOffset);
		ctrl->test_out0.store(cap_magic, std::memory_order_relaxed);
		ctrl->test_out1.store(beacon, std::memory_order_release);
		// Writing the read-only capture mapping MUST fault with SIGSEGV.
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			volatile std::uint32_t* bad_cap = reinterpret_cast<volatile std::uint32_t*>(g_capture_map);
			*bad_cap = 0xDEADBEEFu;
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
			ctrl->faulted.store(1, std::memory_order_release);
		}
		// Submit WRITE -> FLUSH -> READ via production MediaRing loop.
		auto submit_and_wait = [&](std::uint32_t op, std::uint32_t len, std::uint64_t tag, std::int32_t* out_st, std::uint32_t* out_xfer) {
			auto* ring = reinterpret_cast<AppCoreMediaRing*>(shared);
			const std::uint64_t head = ring->req_head.load(std::memory_order_relaxed);
			AppCoreMediaReq req{};
			req.unit = 0;
			req.op = op;
			req.lba_or_offset = 0;
			req.len = len;
			req.shared_buf_offset = sizeof(AppCoreMediaRing);
			req.tag = tag;
			ring->reqs[head & 15] = req;
			ring->req_head.store(head + 1, std::memory_order_release);
			while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
				const std::uint64_t rhead = ring->resp_head.load(std::memory_order_acquire);
				const std::uint64_t rtail = ring->resp_tail.load(std::memory_order_relaxed);
				if (rhead != rtail) {
					const AppCoreMediaResp resp = ring->resps[rtail & 15];
					ring->resp_tail.store(rtail + 1, std::memory_order_release);
					if (resp.tag == tag) {
						*out_st = resp.status;
						*out_xfer = resp.bytes_transferred;
						return true;
					}
				}
				sched_yield();
			}
			return false;
		};
		static const char kPattern[] = "FES-APPCORE-MR!";
		std::memcpy(shared + sizeof(AppCoreMediaRing), kPattern, 15);
		std::int32_t st = -1;
		std::uint32_t xfer = 0;
		bool ok = submit_and_wait(2u /*WRITE*/, 15u, 101u, &st, &xfer) && st == 0 && xfer == 15u;
		if (ok) ok = submit_and_wait(3u /*FLUSH*/, 0u, 102u, &st, &xfer) && st == 0;
		std::memset(shared + sizeof(AppCoreMediaRing), 0, 15);
		if (ok) ok = submit_and_wait(1u /*READ*/, 15u, 103u, &st, &xfer) && st == 0 && xfer == 15u &&
			std::memcmp(shared + sizeof(AppCoreMediaRing), kPattern, 15) == 0;
		ctrl->test_rc0.store(ok ? 0 : -EIO, std::memory_order_release);
		ctrl->ready.store(1, std::memory_order_release);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) sched_yield();
		return 0;
	}
	return 2;
}

} // namespace

int RunAppCoreHostMain(int argc, char** argv)
{
	if (argc != 3) _exit(2);
	char* end = nullptr;
	const long sock_long = std::strtol(argv[2], &end, 10);
	if (end == argv[2] || *end != '\0' || sock_long < 3) _exit(2);
	const int sock = static_cast<int>(sock_long);

	(void)prctl(PR_SET_PDEATHSIG, SIGKILL, 0, 0, 0);

	WirePayload payload{};
	int fds[kMaxPassedFds] = {-1, -1, -1, -1, -1, -1, -1, -1, -1};
	std::size_t fd_count = 0;
	if (!RecvConfigAndFds(sock, &payload, fds, &fd_count) ||
		payload.cfg.ctrl_fd_idx < 0 || payload.cfg.shared_fd_idx < 0 ||
		static_cast<std::size_t>(payload.cfg.ctrl_fd_idx) >= fd_count ||
		static_cast<std::size_t>(payload.cfg.shared_fd_idx) >= fd_count) {
		close(sock);
		_exit(3);
	}
	close(sock);

	auto fd_at = [&](std::int8_t idx) -> int {
		if (idx < 0 || static_cast<std::size_t>(idx) >= fd_count) return -1;
		return fds[idx];
	};

	const int control_fd = fd_at(payload.cfg.ctrl_fd_idx);
	const int shared_fd = fd_at(payload.cfg.shared_fd_idx);
	const int image_fd = fd_at(payload.cfg.image_fd_idx);
	const int scratch_fd = fd_at(payload.cfg.scratch_fd_idx);
	const int jit_fd = fd_at(payload.cfg.jit_fd_idx);
	const int coherent_fd = fd_at(payload.cfg.coherent_fd_idx);
	const int presenter_slots_fd = fd_at(payload.cfg.presenter_slots_fd_idx);
	const int capture_fd = fd_at(payload.cfg.capture_fd_idx);

	void* ctrl_map = mmap(nullptr, kAppCoreControlMemfdBytes, PROT_READ | PROT_WRITE, MAP_SHARED, control_fd, 0);
	const std::size_t shared_bytes = payload.cfg.shared_bytes >= 4096 ? payload.cfg.shared_bytes : 4096;
	void* shared_map = mmap(nullptr, shared_bytes, PROT_READ | PROT_WRITE, MAP_SHARED, shared_fd, 0);
	if (ctrl_map == MAP_FAILED || shared_map == MAP_FAILED) _exit(4);

	std::uint8_t* image_map = nullptr;
	std::uint64_t image_map_size = 0;
	native::AppCoreExport elf_export{};
	bool have_elf_export = false;
	if (image_fd >= 0 && payload.cfg.relocate_in_child && payload.cfg.raw_elf_bytes > 0) {
		void* raw_map = mmap(nullptr, static_cast<std::size_t>(payload.cfg.raw_elf_bytes),
			PROT_READ, MAP_PRIVATE, image_fd, 0);
		if (raw_map == MAP_FAILED) _exit(5);
		native::ParsedAppCoreELF parsed;
		const Error verr = native::ValidateAppCoreELF(static_cast<const std::uint8_t*>(raw_map),
			static_cast<std::size_t>(payload.cfg.raw_elf_bytes), &parsed);
		munmap(raw_map, static_cast<std::size_t>(payload.cfg.raw_elf_bytes));
		if (!verr.ok() || parsed.mem_span == 0) _exit(6);
		image_map_size = parsed.mem_span;
		void* base = mmap(nullptr, static_cast<std::size_t>(image_map_size),
			PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
		if (base == MAP_FAILED) _exit(7);
		image_map = static_cast<std::uint8_t*>(base);
		native::RelocatedAppCore reloc;
		const Error rerr = native::RelocateAppCoreELF(parsed,
			static_cast<std::uint64_t>(reinterpret_cast<std::uintptr_t>(image_map)),
			image_map, static_cast<std::size_t>(image_map_size), &reloc);
		if (!rerr.ok()) _exit(7);
		const std::string rname(payload.cfg.routine_name,
			strnlen(payload.cfg.routine_name, sizeof(payload.cfg.routine_name)));
		auto it = reloc.routines.find(rname);
		if (it == reloc.routines.end()) _exit(10);
		elf_export = it->second;
		have_elf_export = true;
		if (mprotect(image_map, static_cast<std::size_t>(image_map_size), PROT_NONE) != 0) _exit(7);
		for (const auto& sp : reloc.pages) {
			int prot = PROT_READ;
			if (sp.perm == native::AppCorePagePerm::rx) prot = PROT_READ | PROT_EXEC;
			else if (sp.perm == native::AppCorePagePerm::rw) prot = PROT_READ | PROT_WRITE;
			if ((prot & (PROT_WRITE | PROT_EXEC)) == (PROT_WRITE | PROT_EXEC)) _exit(6);
			if (mprotect(image_map + sp.offset, static_cast<std::size_t>(sp.bytes), prot) != 0) _exit(7);
			if (prot == (PROT_READ | PROT_EXEC)) {
				char* start = reinterpret_cast<char*>(image_map + sp.offset);
				__builtin___clear_cache(start, start + sp.bytes);
			}
		}
	}

	void* scratch_map = nullptr;
	if (scratch_fd >= 0 && payload.cfg.scratch_bytes > 0) {
		scratch_map = mmap(nullptr, payload.cfg.scratch_bytes, PROT_READ | PROT_WRITE, MAP_SHARED, scratch_fd, 0);
		if (scratch_map == MAP_FAILED) _exit(8);
	}

	// Phase 3 opt-in dual-alias strict-W^X memfd JIT mapping (jit_rx ONLY when allow_jit_exec).
	if (jit_fd >= 0 && payload.cfg.jit_bytes > 0) {
		void* rw = mmap(nullptr, static_cast<std::size_t>(payload.cfg.jit_bytes),
			PROT_READ | PROT_WRITE, MAP_SHARED, jit_fd, 0);
		if (rw == MAP_FAILED) _exit(11);
		g_jit_rw = static_cast<std::uint8_t*>(rw);
		g_jit_bytes = payload.cfg.jit_bytes;
		if (payload.cfg.allow_jit_exec) {
			void* rx = mmap(nullptr, static_cast<std::size_t>(payload.cfg.jit_bytes),
				PROT_READ | PROT_EXEC, MAP_SHARED, jit_fd, 0);
			if (rx == MAP_FAILED) _exit(12);
			g_jit_rx = rx;
		} else {
			g_jit_rx = nullptr;
		}
	}

	// Phase 4 Tier B bounded coherent arena mapping (RW only, never executable).
	if (coherent_fd >= 0 && payload.cfg.coherent_bytes > 0) {
		void* coh = mmap(nullptr, static_cast<std::size_t>(payload.cfg.coherent_bytes),
			PROT_READ | PROT_WRITE, MAP_SHARED, coherent_fd, 0);
		if (coh == MAP_FAILED) _exit(14);
		g_coherent_map = coh;
		g_coherent_bytes = payload.cfg.coherent_bytes;
	}

	// Phase 3 unspoofable custom perf1 presenter slots (hardware scan_fd is NEVER mapped here!).
	void* capture_map = nullptr;
	if (payload.cfg.is_presenter && presenter_slots_fd >= 0) {
		void* slots_base = mmap(nullptr, kAppCorePresenterSlotsBytes,
			PROT_READ | PROT_WRITE, MAP_SHARED, presenter_slots_fd, 0);
		if (slots_base == MAP_FAILED) _exit(13);
		g_is_presenter = true;
		g_presenter_slots[0] = slots_base;
		g_presenter_slots[1] = static_cast<std::uint8_t*>(slots_base) + kAppCoreScanoutSlotBytes;
		const std::uint32_t front = payload.cfg.initial_back_slot == 0u ? 1u : 0u;
		if (mprotect(g_presenter_slots[front], kAppCoreScanoutSlotBytes, PROT_NONE) != 0) _exit(13);
		if (capture_fd >= 0 && payload.cfg.capture_view_bytes >= kAppCoreCaptureViewBytes &&
			(payload.cfg.capture_view_offset % 4096u) == 0u) {
			void* cm = mmap(nullptr, static_cast<std::size_t>(payload.cfg.capture_view_bytes),
				PROT_READ, MAP_SHARED, capture_fd, static_cast<off_t>(payload.cfg.capture_view_offset));
			if (cm != MAP_FAILED) {
				capture_map = cm;
				g_capture_map = cm;
			}
		}
	}

	// Optional Tier A core-64k MMIO mapping (0x2002_0000 64 KiB ONLY).
	void* mmio_map = nullptr;
	if (payload.cfg.map_mmio_core) {
		const int mem_fd = open("/dev/mem", O_RDWR | O_SYNC | O_CLOEXEC);
		if (mem_fd >= 0) {
			void* m = mmap(nullptr, kCoreMMIOSize, PROT_READ | PROT_WRITE, MAP_SHARED, mem_fd, static_cast<off_t>(kCoreMMIOBase));
			if (m != MAP_FAILED) mmio_map = m;
			close(mem_fd);
		}
	}

	// Close ALL received memfds BEFORE installing seccomp and entering user code.
	for (std::size_t i = 0; i < fd_count; ++i) {
		if (fds[i] >= 0) close(fds[i]);
	}

	// Allocate guarded alternate signal stack.
	void* alt = mmap(nullptr, kGuardStackSize, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	if (alt == MAP_FAILED) _exit(9);
	InstallSignalHandlers(alt, kGuardStackSize);
	PinCurrentThread(payload.cfg.pin_cpu);

	auto* ctrl = static_cast<AppCoreHostControlPage*>(ctrl_map);
	auto* log_ring = reinterpret_cast<AppCoreHostLogRing*>(static_cast<std::uint8_t*>(ctrl_map) + kAppCoreLogRingOffset);
	auto* shared = static_cast<std::uint8_t*>(shared_map);
	g_ctrl = ctrl;
	g_log_ring = log_ring;
	g_media_ring = (shared_bytes >= sizeof(AppCoreMediaRing)) ? reinterpret_cast<AppCoreMediaRing*>(shared) : nullptr;

	const auto slot0_va = reinterpret_cast<std::uintptr_t>(g_presenter_slots[0]);
	const auto slot1_va = reinterpret_cast<std::uintptr_t>(g_presenter_slots[1]);

	// Test mode runs before full ELF dispatch (for x86_64/arm64 host verification).
	if (payload.cfg.test_case != 0 && payload.cfg.test_case <= kMaxTestCase) {
		const auto tc = static_cast<AppCoreHostTestCase>(payload.cfg.test_case);
		std::atomic<bool> wd_done{false};
		std::thread watchdog;
		if (tc == AppCoreHostTestCase::hung_step_fuse || tc == AppCoreHostTestCase::rapid_short_steps) {
			watchdog = StartFuseWatchdog(wd_done, payload.cfg.fuse_ms);
		}
		if (tc == AppCoreHostTestCase::segfault_retire) {
			void* fp = mmap(nullptr, 4096, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
			if (fp != MAP_FAILED) g_test_fault_page = fp;
		}
		if (!InstallSeccompFilter(g_is_presenter, slot0_va, slot1_va)) _exit(126);
		const int rc = RunChildTestCase(tc, ctrl, shared, shared_bytes);
		wd_done.store(true, std::memory_order_release);
		_exit(rc);
	}

	// Production ELF mode (arm64 DE25 target).
	if (image_map == nullptr || !have_elf_export) _exit(10);
	std::atomic<bool> wd_done{false};
	std::thread watchdog;
	if (!payload.cfg.exclusive) {
		watchdog = StartFuseWatchdog(wd_done, payload.cfg.fuse_ms);
	}
	if (!InstallSeccompFilter(g_is_presenter, slot0_va, slot1_va)) _exit(126);

	AppCoreHostAPIV1 host_api{};
	host_api.struct_size = sizeof(host_api);
	host_api.version = 1;
	host_api.input = ctrl->input_snapshot;
	host_api.viewport = ctrl->viewport_hint;
	host_api.media_try_submit = HostMediaTrySubmit;
	host_api.media_try_poll = HostMediaTryPoll;
	host_api.log_utf8 = HostLogUtf8;
	host_api.scanout_present = HostScanoutPresent;
	host_api.jit_flush_all = HostJitFlushAll;

	AppCoreRoutineCtx ctx{};
	ctx.abi_version = 1;
	ctx.slot_id = payload.cfg.slot_id;
	ctx.stop_req = reinterpret_cast<volatile std::uint32_t*>(&ctrl->stop_req);
	ctx.cntfrq_hz = ctrl->cntfrq_hz != 0 ? ctrl->cntfrq_hz : ReadHostCntFrqHz();
	ctx.scratch_mem = scratch_map;
	ctx.scratch_bytes = scratch_map ? payload.cfg.scratch_bytes : 0;
	ctx.shared_mem = shared;
	ctx.shared_bytes = shared_bytes;
	ctx.coherent_mem = g_coherent_map;
	ctx.coherent_bytes = g_coherent_map ? g_coherent_bytes : 0;
	ctx.jit_rw = g_jit_rw;
	ctx.jit_rx = g_jit_rx;
	ctx.jit_bytes = g_jit_rw ? g_jit_bytes : 0;
	ctx.mmio_core = static_cast<volatile std::uint32_t*>(mmio_map);
	ctx.mmio_core_bytes = mmio_map ? kCoreMMIOSize : 0;
	if (g_is_presenter) {
		ctx.scanout_slots[0] = g_presenter_slots[0];
		ctx.scanout_slots[1] = g_presenter_slots[1];
		if (capture_map != nullptr) {
			const auto* cap_base = static_cast<const std::uint8_t*>(capture_map);
			for (int i = 0; i < 3; ++i) {
				ctx.capture_slots[i] = cap_base + static_cast<std::size_t>(i) * kAppCoreCaptureSlotBytes;
			}
			ctx.raster_beacon = reinterpret_cast<const std::uint32_t*>(cap_base + kCaptureBeaconOffset);
		}
	}
	ctx.host = &host_api;
	ctrl->ready.store(1, std::memory_order_release);
#if defined(__aarch64__)
	using InitFn = int (*)(AppCoreRoutineCtx*);
	using RunFn = void (*)(AppCoreRoutineCtx*);
	using StepFn = std::uint32_t (*)(AppCoreRoutineCtx*, std::uint64_t);
	using QuiesceFn = void (*)(AppCoreRoutineCtx*);
	const auto base_addr = static_cast<std::uint64_t>(reinterpret_cast<std::uintptr_t>(image_map));
	if (elf_export.init != 0 && elf_export.init >= base_addr && elf_export.init < base_addr + image_map_size) {
		auto init_fn = reinterpret_cast<InitFn>(elf_export.init);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			(void)init_fn(&ctx);
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
			ctrl->faulted.store(1, std::memory_order_release);
			wd_done.store(true, std::memory_order_release);
			_exit(0);
		}
	}
	if (payload.cfg.exclusive) {
		if (elf_export.run == 0 || elf_export.run < base_addr || elf_export.run >= base_addr + image_map_size) _exit(10);
		auto fn = reinterpret_cast<RunFn>(elf_export.run);
		fn(&ctx);
	} else {
		if (elf_export.step == 0 || elf_export.step < base_addr || elf_export.step >= base_addr + image_map_size) _exit(10);
		auto fn = reinterpret_cast<StepFn>(elf_export.step);
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			if (sigsetjmp(g_step_jmp, 1) == 0) {
				ArmStepFuse();
				(void)fn(&ctx, ReadHostCntPct());
				DisarmStepFuse();
				ctrl->steps.fetch_add(1, std::memory_order_relaxed);
			} else {
				DisarmStepFuse();
				if (g_fault_kind == 2) {
					ctrl->fuse_trips.fetch_add(1, std::memory_order_relaxed);
				}
				ctrl->faulted.store(1, std::memory_order_release);
				break;
			}
			sched_yield();
		}
	}
	if (elf_export.quiesce != 0 && elf_export.quiesce >= base_addr && elf_export.quiesce < base_addr + image_map_size &&
		ctrl->faulted.load(std::memory_order_acquire) == 0) {
		auto quiesce_fn = reinterpret_cast<QuiesceFn>(elf_export.quiesce);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			quiesce_fn(&ctx);
			DisarmStepFuse();
		} else {
			DisarmStepFuse();
		}
	}
#else
	(void)ctx;
#endif
	wd_done.store(true, std::memory_order_release);
	_exit(0);
}

AppCoreHostProcess::~AppCoreHostProcess()
{
	Cleanup();
}

void AppCoreHostProcess::Cleanup()
{
	if (pid_ > 0) {
		(void)Stop(5);
	}
	if (jit_map_ != nullptr && jit_map_ != MAP_FAILED) {
		// Explicitly zero JIT backing memory on teardown so generated code never leaks.
		SecureZeroMemory(jit_map_, jit_bytes_);
		munmap(jit_map_, jit_bytes_);
		jit_map_ = nullptr;
	}
	jit_bytes_ = 0;
	if (presenter_slots_map_ != nullptr && presenter_slots_map_ != MAP_FAILED) {
		munmap(presenter_slots_map_, presenter_slots_bytes_);
		presenter_slots_map_ = nullptr;
	}
	presenter_slots_bytes_ = 0;
	if (control_ != nullptr && control_ != MAP_FAILED) {
		munmap(control_, kAppCoreControlMemfdBytes);
		control_ = nullptr;
		log_ring_ = nullptr;
	}
	if (shared_ != nullptr && shared_ != MAP_FAILED) {
		munmap(shared_, shared_bytes_);
		shared_ = nullptr;
	}
	if (sock_fd_ >= 0) { close(sock_fd_); sock_fd_ = -1; }
	if (control_fd_ >= 0) { close(control_fd_); control_fd_ = -1; }
	if (owned_shared_fd_ >= 0) { close(owned_shared_fd_); owned_shared_fd_ = -1; }
	if (owned_jit_fd_ >= 0) { close(owned_jit_fd_); owned_jit_fd_ = -1; }
	if (owned_presenter_slots_fd_ >= 0) { close(owned_presenter_slots_fd_); owned_presenter_slots_fd_ = -1; }
	shared_bytes_ = 0;
}

Error AppCoreHostProcess::SpawnWithMemfds(AppCoreHostLaunchConfig cfg,
	const std::vector<native::AppCorePageSpan>& spans,
	const std::uint8_t* image_bytes,
	std::size_t image_len,
	const std::string& self_exe_path,
	int external_shared_fd,
	int external_jit_fd,
	int external_coherent_fd,
	int external_presenter_slots_fd,
	int external_capture_fd)
{
	Cleanup();
	shared_bytes_ = cfg.shared_bytes >= 4096 ? cfg.shared_bytes : 4096;
	control_fd_ = CreateAppCoreMemfd("fes-appcore-ctrl", kAppCoreControlMemfdBytes);
	int shared_fd = -1;
	if (external_shared_fd >= 0) {
		shared_fd = external_shared_fd;
	} else {
		owned_shared_fd_ = CreateAppCoreMemfd("fes-appcore-shared", shared_bytes_);
		shared_fd = owned_shared_fd_;
	}
	if (control_fd_ < 0 || shared_fd < 0) {
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: memfd_create failed", "launch"};
	}
	void* cm = mmap(nullptr, kAppCoreControlMemfdBytes, PROT_READ | PROT_WRITE, MAP_SHARED, control_fd_, 0);
	void* sm = mmap(nullptr, shared_bytes_, PROT_READ | PROT_WRITE, MAP_SHARED, shared_fd, 0);
	if (cm == MAP_FAILED || sm == MAP_FAILED) {
		if (cm != MAP_FAILED) munmap(cm, kAppCoreControlMemfdBytes);
		if (sm != MAP_FAILED) munmap(sm, shared_bytes_);
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: parent mmap failed", "launch"};
	}
	std::memset(cm, 0, kAppCoreControlMemfdBytes);
	if (external_shared_fd < 0) {
		std::memset(sm, 0, shared_bytes_);
	}
	control_ = static_cast<AppCoreHostControlPage*>(cm);
	log_ring_ = reinterpret_cast<AppCoreHostLogRing*>(static_cast<std::uint8_t*>(cm) + kAppCoreLogRingOffset);
	control_->cntfrq_hz = ReadHostCntFrqHz();
	control_->present_back_slot.store(cfg.initial_back_slot, std::memory_order_relaxed);
	control_->present_crop_allowed.store(cfg.initial_crop_allowed, std::memory_order_relaxed);
	__atomic_store_n(reinterpret_cast<std::uint32_t*>(control_->viewport_hint + 16),
		cfg.initial_back_slot & 1u, __ATOMIC_RELEASE);
	shared_ = static_cast<std::uint8_t*>(sm);

	int image_fd = -1;
	if (image_bytes != nullptr && image_len > 0) {
		image_fd = CreateAppCoreMemfd("fes-appcore-img", image_len);
		if (image_fd < 0 || pwrite(image_fd, image_bytes, image_len, 0) != static_cast<ssize_t>(image_len)) {
			if (image_fd >= 0) close(image_fd);
			Cleanup();
			return {ErrorCode::io_failed, "appcore host: image memfd failed", "launch"};
		}
	}

	int scratch_fd = -1;
	if (cfg.scratch_bytes > 0) {
		scratch_fd = CreateAppCoreMemfd("fes-appcore-scratch", cfg.scratch_bytes);
		if (scratch_fd < 0) {
			if (image_fd >= 0) close(image_fd);
			Cleanup();
			return {ErrorCode::io_failed, "appcore host: scratch memfd_create failed", "launch"};
		}
	}

	int jit_fd = -1;
	if (cfg.jit_bytes > 0) {
		if (external_jit_fd >= 0) {
			jit_fd = external_jit_fd;
		} else {
			owned_jit_fd_ = CreateAppCoreMemfd("fes-appcore-jit", static_cast<std::size_t>(cfg.jit_bytes));
			if (owned_jit_fd_ < 0) {
				if (image_fd >= 0) close(image_fd);
				if (scratch_fd >= 0) close(scratch_fd);
				Cleanup();
				return {ErrorCode::io_failed, "appcore host: jit memfd_create failed", "launch"};
			}
			jit_fd = owned_jit_fd_;
			void* jm = mmap(nullptr, static_cast<std::size_t>(cfg.jit_bytes),
				PROT_READ | PROT_WRITE, MAP_SHARED, jit_fd, 0);
			if (jm == MAP_FAILED) {
				if (image_fd >= 0) close(image_fd);
				if (scratch_fd >= 0) close(scratch_fd);
				Cleanup();
				return {ErrorCode::io_failed, "appcore host: jit parent mmap failed", "launch"};
			}
			jit_map_ = static_cast<std::uint8_t*>(jm);
			jit_bytes_ = static_cast<std::size_t>(cfg.jit_bytes);
		}
	}

	int pres_fd = -1;
	if (cfg.is_presenter) {
		if (external_presenter_slots_fd >= 0) {
			pres_fd = external_presenter_slots_fd;
		} else {
			owned_presenter_slots_fd_ = CreateAppCoreMemfd("fes-appcore-pres", kAppCorePresenterSlotsBytes);
			if (owned_presenter_slots_fd_ < 0) {
				if (image_fd >= 0) close(image_fd);
				if (scratch_fd >= 0) close(scratch_fd);
				Cleanup();
				return {ErrorCode::io_failed, "appcore host: presenter memfd_create failed", "launch"};
			}
			pres_fd = owned_presenter_slots_fd_;
			void* pm = mmap(nullptr, kAppCorePresenterSlotsBytes,
				PROT_READ | PROT_WRITE, MAP_SHARED, pres_fd, 0);
			if (pm == MAP_FAILED) {
				if (image_fd >= 0) close(image_fd);
				if (scratch_fd >= 0) close(scratch_fd);
				Cleanup();
				return {ErrorCode::io_failed, "appcore host: presenter parent mmap failed", "launch"};
			}
			std::memset(pm, 0, kAppCorePresenterSlotsBytes);
			presenter_slots_map_ = static_cast<std::uint8_t*>(pm);
			presenter_slots_bytes_ = kAppCorePresenterSlotsBytes;
		}
	}

	int sv[2] = {-1, -1};
	if (socketpair(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC, 0, sv) != 0) {
		if (image_fd >= 0) close(image_fd);
		if (scratch_fd >= 0) close(scratch_fd);
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: socketpair failed", "launch"};
	}

	const pid_t child = fork();
	if (child < 0) {
		close(sv[0]);
		close(sv[1]);
		if (image_fd >= 0) close(image_fd);
		if (scratch_fd >= 0) close(scratch_fd);
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: fork failed", "launch"};
	}
	if (child == 0) {
		close(sv[0]);
		const int flags = fcntl(sv[1], F_GETFD);
		if (flags >= 0) fcntl(sv[1], F_SETFD, flags & ~FD_CLOEXEC);
		char fd_str[32];
		std::snprintf(fd_str, sizeof(fd_str), "%d", sv[1]);
		char* const args[] = {const_cast<char*>(self_exe_path.c_str()),
			const_cast<char*>("--appcore-host"), fd_str, nullptr};
		execv(self_exe_path.c_str(), args);
		_exit(127);
	}

	close(sv[1]);
	sock_fd_ = sv[0];
	pid_ = child;

	int send_fds[kMaxPassedFds];
	std::size_t send_count = 0;
	auto push_fd = [&](int fd) -> std::int8_t {
		if (fd < 0 || send_count >= kMaxPassedFds) return -1;
		send_fds[send_count] = fd;
		return static_cast<std::int8_t>(send_count++);
	};
	cfg.ctrl_fd_idx = push_fd(control_fd_);
	cfg.shared_fd_idx = push_fd(shared_fd);
	cfg.image_fd_idx = push_fd(image_fd);
	cfg.scratch_fd_idx = push_fd(scratch_fd);
	cfg.jit_fd_idx = push_fd(jit_fd);
	cfg.coherent_fd_idx = push_fd(external_coherent_fd);
	cfg.presenter_slots_fd_idx = push_fd(pres_fd);
	cfg.capture_fd_idx = push_fd(external_capture_fd);

	WirePayload payload{};
	payload.cfg = cfg;
	payload.cfg.page_span_count = static_cast<std::uint32_t>(std::min<std::size_t>(spans.size(), kMaxSpans));
	for (std::uint32_t i = 0; i < payload.cfg.page_span_count; ++i) {
		payload.spans[i].offset = spans[i].offset;
		payload.spans[i].bytes = spans[i].bytes;
		payload.spans[i].perm = static_cast<std::uint32_t>(spans[i].perm);
	}
	const bool sent = SendConfigAndFds(sock_fd_, payload, send_fds, send_count);
	if (image_fd >= 0) close(image_fd);
	if (scratch_fd >= 0) close(scratch_fd);
	if (!sent) {
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: sendmsg failed", "launch"};
	}
	return {};
}

Error AppCoreHostProcess::StartELF(const native::ParsedAppCoreELF& parsed,
	const std::string& routine_name,
	bool exclusive,
	const AppCoreHostStartOptions& opts)
{
	if (parsed.raw.empty()) {
		return {ErrorCode::invalid_package, "appcore host: empty raw ELF bytes", "launch"};
	}
	if (routine_name.empty() || routine_name.size() >= sizeof(AppCoreHostLaunchConfig::routine_name)) {
		return {ErrorCode::invalid_package, "appcore host: invalid routine name: " + routine_name, "launch"};
	}
	auto it = parsed.exports.find(routine_name);
	if (it == parsed.exports.end()) {
		return {ErrorCode::invalid_package, "appcore host: routine not exported: " + routine_name, "launch"};
	}
	const std::uint64_t entry = exclusive ? it->second.run : it->second.step;
	if (entry == 0) {
		return {ErrorCode::invalid_package, "appcore host: missing entry for " + routine_name, "launch"};
	}
	AppCoreHostLaunchConfig cfg;
	cfg.scratch_bytes = static_cast<std::uint32_t>(opts.scratch_bytes);
	cfg.shared_bytes = static_cast<std::uint32_t>(opts.shared_bytes >= 4096 ? opts.shared_bytes : 4096);
	cfg.jit_bytes = opts.jit_bytes;
	cfg.allow_jit_exec = opts.allow_jit_exec;
	cfg.coherent_bytes = opts.coherent_bytes;
	cfg.is_presenter = opts.is_presenter;
	cfg.capture_view_offset = opts.capture_view_offset;
	cfg.capture_view_bytes = opts.capture_view_bytes;
	cfg.initial_back_slot = opts.initial_back_slot;
	cfg.initial_crop_allowed = opts.initial_crop_allowed;
	cfg.fuse_ms = 2;
	cfg.stop_grace_ms = 5;
	cfg.slot_id = opts.slot_id;
	cfg.pin_cpu = opts.pin_cpu;
	cfg.map_mmio_core = opts.map_mmio_core;
	cfg.exclusive = exclusive;
	cfg.relocate_in_child = true;
	cfg.raw_elf_bytes = parsed.raw.size();
	cfg.mem_span = parsed.mem_span;
	std::memcpy(cfg.routine_name, routine_name.data(), routine_name.size());
	return SpawnWithMemfds(cfg, {}, parsed.raw.data(), parsed.raw.size(), "/proc/self/exe",
		opts.external_shared_fd, opts.external_jit_fd, opts.external_coherent_fd,
		opts.external_presenter_slots_fd, opts.external_capture_fd);
}

Error AppCoreHostProcess::StartELF(const native::ParsedAppCoreELF& parsed,
	const std::string& routine_name,
	bool exclusive,
	std::uint64_t scratch_bytes,
	std::uint64_t shared_bytes,
	bool map_mmio_core,
	int pin_cpu,
	std::uint32_t slot_id)
{
	AppCoreHostStartOptions opts;
	opts.scratch_bytes = scratch_bytes;
	opts.shared_bytes = shared_bytes;
	opts.map_mmio_core = map_mmio_core;
	opts.pin_cpu = pin_cpu;
	opts.slot_id = slot_id;
	return StartELF(parsed, routine_name, exclusive, opts);
}

Error AppCoreHostProcess::StartTestCase(AppCoreHostTestCase test_case,
	const AppCoreHostStartOptions& opts,
	const std::string& self_exe_path)
{
	AppCoreHostLaunchConfig cfg;
	cfg.shared_bytes = static_cast<std::uint32_t>(opts.shared_bytes >= 4096 ? opts.shared_bytes : 4096);
	cfg.jit_bytes = opts.jit_bytes;
	cfg.allow_jit_exec = opts.allow_jit_exec;
	cfg.coherent_bytes = opts.coherent_bytes;
	cfg.is_presenter = opts.is_presenter;
	cfg.capture_view_offset = opts.capture_view_offset;
	cfg.capture_view_bytes = opts.capture_view_bytes;
	cfg.initial_back_slot = opts.initial_back_slot;
	cfg.initial_crop_allowed = opts.initial_crop_allowed;
	cfg.fuse_ms = 2;
	cfg.stop_grace_ms = 5;
	cfg.slot_id = opts.slot_id;
	cfg.pin_cpu = opts.pin_cpu;
	cfg.test_case = static_cast<std::uint32_t>(test_case);
	return SpawnWithMemfds(cfg, {}, nullptr, 0, self_exe_path,
		opts.external_shared_fd, opts.external_jit_fd, opts.external_coherent_fd,
		opts.external_presenter_slots_fd, opts.external_capture_fd);
}

Error AppCoreHostProcess::StartTestCase(AppCoreHostTestCase test_case,
	const std::string& self_exe_path, std::uint32_t shared_bytes,
	std::uint64_t jit_bytes, bool allow_jit_exec, bool is_presenter)
{
	AppCoreHostStartOptions opts;
	opts.shared_bytes = shared_bytes;
	opts.jit_bytes = jit_bytes;
	opts.allow_jit_exec = allow_jit_exec;
	opts.is_presenter = is_presenter;
	return StartTestCase(test_case, opts, self_exe_path);
}

int AppCoreHostProcess::PollMediaRing(
	const std::function<AppCoreMediaResp(const AppCoreMediaReq&, std::uint8_t*, std::size_t)>& handler)
{
	if (shared_ == nullptr || shared_bytes_ < sizeof(AppCoreMediaRing)) return 0;
	auto* ring = reinterpret_cast<AppCoreMediaRing*>(shared_);
	int handled = 0;
	for (;;) {
		const std::uint64_t tail = ring->req_tail.load(std::memory_order_relaxed);
		const std::uint64_t head = ring->req_head.load(std::memory_order_acquire);
		if (tail == head) return handled;
		const AppCoreMediaReq req = ring->reqs[tail & 15];
		ring->req_tail.store(tail + 1, std::memory_order_release);
		AppCoreMediaResp resp{};
		resp.tag = req.tag;
		if (req.shared_buf_offset > shared_bytes_ || req.len > shared_bytes_ - req.shared_buf_offset) {
			resp.status = -EINVAL;
		} else if (handler) {
			resp = handler(req, shared_, shared_bytes_);
			resp.tag = req.tag;
		}
		const std::uint64_t rhead = ring->resp_head.load(std::memory_order_relaxed);
		if (rhead - ring->resp_tail.load(std::memory_order_acquire) < 16) {
			ring->resps[rhead & 15] = resp;
			ring->resp_head.store(rhead + 1, std::memory_order_release);
		}
		++handled;
	}
}

std::string AppCoreHostProcess::DrainLog()
{
	if (log_ring_ == nullptr) return {};
	const std::uint64_t head = log_ring_->head.load(std::memory_order_acquire);
	std::uint64_t tail = log_ring_->tail.load(std::memory_order_relaxed);
	if (head == tail) return {};
	if (head - tail > kAppCoreLogRingCap) tail = head - kAppCoreLogRingCap;
	std::string out;
	out.reserve(static_cast<std::size_t>(head - tail));
	while (tail != head) {
		out.push_back(log_ring_->buf[tail % kAppCoreLogRingCap]);
		++tail;
	}
	log_ring_->tail.store(tail, std::memory_order_release);
	return out;
}

void AppCoreHostProcess::UpdateInputSnapshot(const void* data, std::size_t bytes)
{
	if (control_ == nullptr || data == nullptr || bytes < 128u) return;
	const auto* src = static_cast<const std::uint8_t*>(data);
	auto* dst_seq = reinterpret_cast<std::uint64_t*>(control_->input_snapshot);
	const std::uint64_t prev = __atomic_load_n(dst_seq, __ATOMIC_RELAXED) & ~std::uint64_t{1u};
	const std::uint64_t odd = prev + 1u;
	__atomic_store_n(dst_seq, odd, __ATOMIC_RELEASE);
	std::memcpy(control_->input_snapshot + 8, src + 8, 120);
	__atomic_store_n(dst_seq, odd + 1u, __ATOMIC_RELEASE);
}

void AppCoreHostProcess::UpdateViewportHint(const void* data, std::size_t bytes)
{
	if (control_ == nullptr || data == nullptr) return;
	const std::size_t n = std::min<std::size_t>(bytes, 16u);
	std::memcpy(control_->viewport_hint, data, n);
}

void AppCoreHostProcess::WakePresenterDone()
{
	if (control_ == nullptr) return;
	(void)syscall(SYS_futex, reinterpret_cast<std::uint32_t*>(&control_->present_done_seq), FUTEX_WAKE, 1, nullptr, nullptr, 0);
}

bool AppCoreHostProcess::WaitPresentRequest(std::uint32_t last_seen, std::uint32_t timeout_ms, std::uint32_t* out_seq)
{
	if (control_ == nullptr) return false;
	const std::uint32_t cur = control_->present_req_seq.load(std::memory_order_acquire);
	if (cur != last_seen) {
		if (out_seq) *out_seq = cur;
		return true;
	}
	timespec ts{};
	ts.tv_sec = static_cast<time_t>(timeout_ms / 1000u);
	ts.tv_nsec = static_cast<long>((timeout_ms % 1000u) * 1000000u);
	(void)syscall(SYS_futex, reinterpret_cast<std::uint32_t*>(&control_->present_req_seq), FUTEX_WAIT, last_seen, &ts, nullptr, 0);
	const std::uint32_t after = control_->present_req_seq.load(std::memory_order_acquire);
	if (after != last_seen) {
		if (out_seq) *out_seq = after;
		return true;
	}
	return false;
}

bool AppCoreHostProcess::Running()
{
	if (pid_ <= 0) return false;
	int status = 0;
	const pid_t r = waitpid(pid_, &status, WNOHANG);
	if (r == pid_) {
		pid_ = -1;
		return false;
	}
	return r == 0;
}

bool AppCoreHostProcess::WaitReady(std::uint32_t timeout_ms)
{
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
	while (std::chrono::steady_clock::now() < deadline) {
		if (control_ != nullptr && control_->ready.load(std::memory_order_acquire) != 0) return true;
		usleep(200);
	}
	return false;
}

bool AppCoreHostProcess::WaitFaulted(std::uint32_t timeout_ms)
{
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
	while (std::chrono::steady_clock::now() < deadline) {
		if (control_ != nullptr && control_->faulted.load(std::memory_order_acquire) != 0) return true;
		usleep(200);
	}
	return false;
}

bool AppCoreHostProcess::WaitFuseTripped(std::uint32_t timeout_ms)
{
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
	while (std::chrono::steady_clock::now() < deadline) {
		if (control_ != nullptr && control_->fuse_trips.load(std::memory_order_acquire) != 0) return true;
		usleep(200);
	}
	return false;
}

AppCoreHostStopResult AppCoreHostProcess::WaitExit(std::uint32_t timeout_ms)
{
	AppCoreHostStopResult out;
	if (pid_ <= 0) return out;
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
	for (;;) {
		int status = 0;
		const pid_t r = waitpid(pid_, &status, WNOHANG);
		if (r == pid_) {
			pid_ = -1;
			out.exited = true;
			if (WIFEXITED(status)) out.exit_code = WEXITSTATUS(status);
			if (WIFSIGNALED(status)) {
				out.term_signal = WTERMSIG(status);
				out.killed_by_seccomp = (out.term_signal == SIGSYS);
			}
			return out;
		}
		if (std::chrono::steady_clock::now() >= deadline) return out;
		usleep(200);
	}
}

AppCoreHostStopResult AppCoreHostProcess::Stop(std::uint32_t grace_ms)
{
	AppCoreHostStopResult out;
	if (pid_ <= 0) {
		if (jit_map_ != nullptr && jit_bytes_ > 0) SecureZeroMemory(jit_map_, jit_bytes_);
		return out;
	}
	if (control_ != nullptr) {
		control_->stop_req.store(1, std::memory_order_release);
		WakePresenterDone();
	}
	out = WaitExit(grace_ms);
	if (!out.exited) {
		out.forced_kill = true;
		kill(pid_, SIGKILL);
		int status = 0;
		if (waitpid(pid_, &status, 0) == pid_) {
			pid_ = -1;
			out.exited = true;
			if (WIFSIGNALED(status)) out.term_signal = WTERMSIG(status);
		}
	}
	if (jit_map_ != nullptr && jit_bytes_ > 0) {
		SecureZeroMemory(jit_map_, jit_bytes_);
	}
	return out;
}

} // namespace linux_os
} // namespace mister
