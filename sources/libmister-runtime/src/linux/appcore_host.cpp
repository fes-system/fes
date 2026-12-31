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
namespace {

constexpr std::uint64_t kCoreMMIOBase = 0x20020000ull;
constexpr std::size_t kCoreMMIOSize = 0x10000u;
constexpr std::size_t kGuardStackSize = 64u * 1024u;
constexpr std::size_t kMaxSpans = 16u;
constexpr std::uint32_t kMaxTestCase = 6u;

#if defined(__aarch64__)
constexpr std::uint32_t kExpectedAuditArch = AUDIT_ARCH_AARCH64;
#elif defined(__x86_64__)
constexpr std::uint32_t kExpectedAuditArch = AUDIT_ARCH_X86_64;
#elif defined(__arm__)
constexpr std::uint32_t kExpectedAuditArch = AUDIT_ARCH_ARM;
#else
constexpr std::uint32_t kExpectedAuditArch = 0;
#endif

#ifndef MFD_CLOEXEC
#define MFD_CLOEXEC 0x0001u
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

int CreateMemfd(const char* name, std::size_t size)
{
	const int fd = static_cast<int>(syscall(SYS_memfd_create, name, MFD_CLOEXEC));
	if (fd < 0) return -1;
	if (ftruncate(fd, static_cast<off_t>(size)) != 0) {
		close(fd);
		return -1;
	}
	return fd;
}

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
	char cmsg_buf[CMSG_SPACE(sizeof(int) * 4)] = {};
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
	char cmsg_buf[CMSG_SPACE(sizeof(int) * 4)] = {};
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
			const std::size_t count = std::min<std::size_t>(bytes / sizeof(int), 4);
			std::memcpy(fds, CMSG_DATA(cmsg), count * sizeof(int));
			*fd_count = count;
		}
	}
	return true;
}

bool InstallSeccompFilter()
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

static_assert(sizeof(AppCoreHostAPIV1) == 64, "AppCoreHostAPIV1 size");
static_assert(sizeof(AppCoreRoutineCtx) == 200, "AppCoreRoutineCtx size");

AppCoreMediaRing* g_media_ring = nullptr;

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

void HostLogNoop(const char*, std::uint32_t) {}
int HostScanoutPresentStub(std::uint32_t, std::uint32_t) { return -ENOSYS; }
void HostJitFlushAllNoop(void) {}

std::uint64_t ReadHostCntFrqHz()
{
#if defined(__aarch64__)
	std::uint64_t frq = 0;
	__asm__ volatile("mrs %0, cntfrq_el0" : "=r"(frq));
	if (frq != 0) return frq;
#endif
	return 1000000000ull;
}

sigjmp_buf g_step_jmp;
volatile sig_atomic_t g_in_step = 0;
volatile sig_atomic_t g_fault_kind = 0; // 1=fault, 2=fuse
std::atomic<std::uint64_t> g_step_gen{0};      // odd while an invocation is active, even when idle
std::atomic<std::uint64_t> g_step_start_ns{0}; // monotonic start of current odd generation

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
		// Signal startup only after glibc/pthread TLS init has finished so TSYNC
		// seccomp never kills the worker mid-thread-bootstrap on rseq/set_robust_list.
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

static void* g_test_fault_page = nullptr;

int RunChildTestCase(AppCoreHostTestCase tc, AppCoreHostControlPage* ctrl,
	std::uint8_t* shared, std::size_t shared_bytes)
{
	if (tc == AppCoreHostTestCase::forbidden_openat) {
		ctrl->ready.store(1, std::memory_order_release);
		(void)syscall(SYS_openat, AT_FDCWD, "/etc/passwd", O_RDONLY, 0);
		return 1; // Should never be reached (killed by seccomp).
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
		// Keep running until parent sets stop_req (proves fault containment).
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			ctrl->steps.fetch_add(1, std::memory_order_relaxed);
			sched_yield();
		}
		return 0;
	}
	if (tc == AppCoreHostTestCase::hung_step_fuse) {
		// Watchdog thread was created before InstallSeccompFilter() so no clone()
		// is needed under seccomp-bpf; only allowed futex/nanosleep/tgkill run.
		ctrl->ready.store(1, std::memory_order_release);
		if (sigsetjmp(g_step_jmp, 1) == 0) {
			ArmStepFuse();
			for (;;) {
				// Infinite hung step().
			}
		} else {
			DisarmStepFuse();
			ctrl->fuse_trips.fetch_add(1, std::memory_order_release);
		}
		// Continue ticking cleanly after fuse trip until Stop().
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			ctrl->steps.fetch_add(1, std::memory_order_relaxed);
			sched_yield();
		}
		return 0;
	}
	if (tc == AppCoreHostTestCase::hung_run_sigkill) {
		ctrl->ready.store(1, std::memory_order_release);
		for (;;) {
			// Infinite hung exclusive run() ignoring stop_req.
		}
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
		// 40 back-to-back 250 us steps (10 ms total > 2 ms fuse) must never trip the fuse.
		for (volatile int i = 0; i < 40; ++i) {
			if (sigsetjmp(g_step_jmp, 1) == 0) {
				ArmStepFuse();
				const std::uint64_t end = NowNanos() + 250000ull;
				while (NowNanos() < end) {
				}
				DisarmStepFuse();
				ctrl->steps.fetch_add(1, std::memory_order_release);
			} else {
				DisarmStepFuse();
				ctrl->fuse_trips.fetch_add(1, std::memory_order_release);
				ctrl->faulted.store(1, std::memory_order_release);
				break;
			}
		}
		while (ctrl->stop_req.load(std::memory_order_acquire) == 0) {
			sched_yield();
		}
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
	int fds[4] = {-1, -1, -1, -1};
	std::size_t fd_count = 0;
	if (!RecvConfigAndFds(sock, &payload, fds, &fd_count) || fd_count < 2) {
		close(sock);
		_exit(3);
	}
	close(sock);

	const int control_fd = fds[0];
	const int shared_fd = fds[1];
	const int image_fd = (fd_count >= 3) ? fds[2] : -1;
	const int scratch_fd = (fd_count >= 4) ? fds[3] : -1;

	void* ctrl_map = mmap(nullptr, 4096, PROT_READ | PROT_WRITE, MAP_SHARED, control_fd, 0);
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
		// Relocate against the child's actual randomized mmap base before applying W^X.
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
		// Enforce strict W^X protections: first drop RW everywhere, then enable exact spans.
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
	} else if (image_fd >= 0 && payload.cfg.mem_span > 0) {
		image_map_size = payload.cfg.mem_span;
		void* base = mmap(nullptr, payload.cfg.mem_span, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
		if (base == MAP_FAILED) _exit(5);
		image_map = static_cast<std::uint8_t*>(base);
		for (std::uint32_t i = 0; i < payload.cfg.page_span_count && i < kMaxSpans; ++i) {
			const WireSpan& sp = payload.spans[i];
			int prot = PROT_READ;
			if (sp.perm == static_cast<std::uint32_t>(native::AppCorePagePerm::rx)) prot = PROT_READ | PROT_EXEC;
			else if (sp.perm == static_cast<std::uint32_t>(native::AppCorePagePerm::rw)) prot = PROT_READ | PROT_WRITE;
			// Strict W^X: never PROT_WRITE|PROT_EXEC.
			if ((prot & (PROT_WRITE | PROT_EXEC)) == (PROT_WRITE | PROT_EXEC)) _exit(6);
			void* r = mmap(image_map + sp.offset, sp.bytes, prot, MAP_SHARED | MAP_FIXED, image_fd, static_cast<off_t>(sp.offset));
			if (r == MAP_FAILED) _exit(7);
		}
	}

	void* scratch_map = nullptr;
	if (scratch_fd >= 0 && payload.cfg.scratch_bytes > 0) {
		scratch_map = mmap(nullptr, payload.cfg.scratch_bytes, PROT_READ | PROT_WRITE, MAP_SHARED, scratch_fd, 0);
		if (scratch_map == MAP_FAILED) _exit(8);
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

	// Close all received memfds BEFORE installing seccomp and entering user code.
	for (std::size_t i = 0; i < fd_count; ++i) {
		if (fds[i] >= 0) close(fds[i]);
	}

	// Allocate guarded alternate signal stack.
	void* alt = mmap(nullptr, kGuardStackSize, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	if (alt == MAP_FAILED) _exit(9);
	InstallSignalHandlers(alt, kGuardStackSize);
	PinCurrentThread(payload.cfg.pin_cpu);

	auto* ctrl = static_cast<AppCoreHostControlPage*>(ctrl_map);
	auto* shared = static_cast<std::uint8_t*>(shared_map);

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
		if (!InstallSeccompFilter()) _exit(126);
		const int rc = RunChildTestCase(tc, ctrl, shared, shared_bytes);
		wd_done.store(true, std::memory_order_release);
		_exit(rc);
	}

	// Production ELF mode (arm64 DE25 target): start cooperative fuse watchdog and apply seccomp-bpf.
	if (image_map == nullptr || !have_elf_export) _exit(10);
	std::atomic<bool> wd_done{false};
	std::thread watchdog;
	if (!payload.cfg.exclusive) {
		watchdog = StartFuseWatchdog(wd_done, payload.cfg.fuse_ms);
	}
	if (!InstallSeccompFilter()) _exit(126);
	g_media_ring = (shared_bytes >= sizeof(AppCoreMediaRing)) ? reinterpret_cast<AppCoreMediaRing*>(shared) : nullptr;
	AppCoreHostAPIV1 host_api{};
	host_api.struct_size = sizeof(host_api);
	host_api.version = 1;
	host_api.input = ctrl->input_snapshot;
	host_api.viewport = ctrl->viewport_hint;
	host_api.media_try_submit = HostMediaTrySubmit;
	host_api.media_try_poll = HostMediaTryPoll;
	host_api.log_utf8 = HostLogNoop;
	host_api.scanout_present = HostScanoutPresentStub;
	host_api.jit_flush_all = HostJitFlushAllNoop;
	AppCoreRoutineCtx ctx{};
	ctx.abi_version = 1;
	ctx.slot_id = payload.cfg.slot_id;
	ctx.stop_req = reinterpret_cast<volatile std::uint32_t*>(&ctrl->stop_req);
	ctx.cntfrq_hz = ctrl->cntfrq_hz != 0 ? ctrl->cntfrq_hz : ReadHostCntFrqHz();
	ctx.scratch_mem = scratch_map;
	ctx.scratch_bytes = scratch_map ? payload.cfg.scratch_bytes : 0;
	ctx.shared_mem = shared;
	ctx.shared_bytes = shared_bytes;
	ctx.mmio_core = static_cast<volatile std::uint32_t*>(mmio_map);
	ctx.mmio_core_bytes = mmio_map ? kCoreMMIOSize : 0;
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
				(void)fn(&ctx, NowNanos());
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
	if (control_ != nullptr && control_ != MAP_FAILED) {
		munmap(control_, 4096);
		control_ = nullptr;
	}
	if (shared_ != nullptr && shared_ != MAP_FAILED) {
		munmap(shared_, shared_bytes_);
		shared_ = nullptr;
	}
	if (sock_fd_ >= 0) { close(sock_fd_); sock_fd_ = -1; }
	if (control_fd_ >= 0) { close(control_fd_); control_fd_ = -1; }
	if (shared_fd_ >= 0) { close(shared_fd_); shared_fd_ = -1; }
	shared_bytes_ = 0;
}

Error AppCoreHostProcess::SpawnWithMemfds(const AppCoreHostLaunchConfig& cfg,
	const std::vector<native::AppCorePageSpan>& spans,
	const std::uint8_t* image_bytes,
	std::size_t image_len,
	const std::string& self_exe_path)
{
	Cleanup();
	shared_bytes_ = cfg.shared_bytes >= 4096 ? cfg.shared_bytes : 4096;
	control_fd_ = CreateMemfd("fes-appcore-ctrl", 4096);
	shared_fd_ = CreateMemfd("fes-appcore-shared", shared_bytes_);
	if (control_fd_ < 0 || shared_fd_ < 0) {
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: memfd_create failed", "launch"};
	}
	void* cm = mmap(nullptr, 4096, PROT_READ | PROT_WRITE, MAP_SHARED, control_fd_, 0);
	void* sm = mmap(nullptr, shared_bytes_, PROT_READ | PROT_WRITE, MAP_SHARED, shared_fd_, 0);
	if (cm == MAP_FAILED || sm == MAP_FAILED) {
		if (cm != MAP_FAILED) munmap(cm, 4096);
		if (sm != MAP_FAILED) munmap(sm, shared_bytes_);
		Cleanup();
		return {ErrorCode::io_failed, "appcore host: parent mmap failed", "launch"};
	}
	std::memset(cm, 0, 4096);
	std::memset(sm, 0, shared_bytes_);
	control_ = static_cast<AppCoreHostControlPage*>(cm);
	control_->cntfrq_hz = ReadHostCntFrqHz();
	shared_ = static_cast<std::uint8_t*>(sm);

	int image_fd = -1;
	if (image_bytes != nullptr && image_len > 0) {
		image_fd = CreateMemfd("fes-appcore-img", image_len);
		if (image_fd < 0) {
			Cleanup();
			return {ErrorCode::io_failed, "appcore host: image memfd_create failed", "launch"};
		}
		if (pwrite(image_fd, image_bytes, image_len, 0) != static_cast<ssize_t>(image_len)) {
			close(image_fd);
			Cleanup();
			return {ErrorCode::io_failed, "appcore host: image write failed", "launch"};
		}
	}
	int scratch_fd = -1;
	if (cfg.scratch_bytes > 0) {
		scratch_fd = CreateMemfd("fes-appcore-scratch", cfg.scratch_bytes);
		if (scratch_fd < 0) {
			if (image_fd >= 0) close(image_fd);
			Cleanup();
			return {ErrorCode::io_failed, "appcore host: scratch memfd_create failed", "launch"};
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
		// Clear FD_CLOEXEC on child socket so exec'd worker inherits it.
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

	WirePayload payload{};
	payload.cfg = cfg;
	payload.cfg.page_span_count = static_cast<std::uint32_t>(std::min<std::size_t>(spans.size(), kMaxSpans));
	for (std::uint32_t i = 0; i < payload.cfg.page_span_count; ++i) {
		payload.spans[i].offset = spans[i].offset;
		payload.spans[i].bytes = spans[i].bytes;
		payload.spans[i].perm = static_cast<std::uint32_t>(spans[i].perm);
	}
	int send_fds[4] = {control_fd_, shared_fd_, image_fd, scratch_fd};
	std::size_t send_count = 2;
	if (image_fd >= 0) send_count = (scratch_fd >= 0) ? 4 : 3;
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
	std::uint64_t scratch_bytes,
	std::uint64_t shared_bytes,
	bool map_mmio_core,
	int pin_cpu,
	std::uint32_t slot_id)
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
	cfg.scratch_bytes = static_cast<std::uint32_t>(scratch_bytes);
	cfg.shared_bytes = static_cast<std::uint32_t>(shared_bytes >= 4096 ? shared_bytes : 4096);
	cfg.fuse_ms = 2;
	cfg.stop_grace_ms = 5;
	cfg.slot_id = slot_id;
	cfg.pin_cpu = pin_cpu;
	cfg.map_mmio_core = map_mmio_core;
	cfg.exclusive = exclusive;
	cfg.relocate_in_child = true;
	cfg.raw_elf_bytes = parsed.raw.size();
	cfg.mem_span = parsed.mem_span;
	std::memcpy(cfg.routine_name, routine_name.data(), routine_name.size());
	// Send raw ELF bytes; the child relocates against its actual randomized mmap base before W^X mprotect.
	return SpawnWithMemfds(cfg, {}, parsed.raw.data(), parsed.raw.size(), "/proc/self/exe");
}

Error AppCoreHostProcess::StartTestCase(AppCoreHostTestCase test_case,
	const std::string& self_exe_path, std::uint32_t shared_bytes)
{
	AppCoreHostLaunchConfig cfg;
	cfg.shared_bytes = shared_bytes;
	cfg.fuse_ms = 2;
	cfg.stop_grace_ms = 5;
	cfg.test_case = static_cast<std::uint32_t>(test_case);
	return SpawnWithMemfds(cfg, {}, nullptr, 0, self_exe_path);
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

void AppCoreHostProcess::UpdateInputSnapshot(const void* data, std::size_t bytes)
{
	if (control_ == nullptr || data == nullptr) return;
	const std::size_t n = std::min<std::size_t>(bytes, sizeof(control_->input_snapshot));
	std::memcpy(control_->input_snapshot, data, n);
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
	if (pid_ <= 0) return out;
	if (control_ != nullptr) {
		control_->stop_req.store(1, std::memory_order_release);
	}
	out = WaitExit(grace_ms);
	if (out.exited) return out;
	out.forced_kill = true;
	kill(pid_, SIGKILL);
	int status = 0;
	if (waitpid(pid_, &status, 0) == pid_) {
		pid_ = -1;
		out.exited = true;
		if (WIFSIGNALED(status)) out.term_signal = WTERMSIG(status);
	}
	return out;
}

} // namespace linux_os
} // namespace mister
