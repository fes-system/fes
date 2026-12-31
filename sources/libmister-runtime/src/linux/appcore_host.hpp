// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"
#include "native/appcore_elf.hpp"

#include <atomic>
#include <cstdint>
#include <functional>
#include <memory>
#include <string>
#include <sys/types.h>
#include <vector>

namespace mister {
namespace linux_os {

constexpr std::size_t kAppCoreControlMemfdBytes = 8192u;
constexpr std::size_t kAppCoreLogRingOffset = 4096u;
constexpr std::size_t kAppCoreLogRingCap = 3968u; // 4096 - 128 header bytes
constexpr std::size_t kAppCoreScanoutSlotBytes = 4u * 1024u * 1024u;
constexpr std::size_t kAppCorePresenterSlotsBytes = 2u * kAppCoreScanoutSlotBytes; // 8 MiB
constexpr std::size_t kAppCoreCaptureSlotBytes = 2u * 1024u * 1024u;
constexpr std::size_t kAppCoreCaptureViewBytes = 3u * kAppCoreCaptureSlotBytes; // 6 MiB

// Shared control page layout inside page 0 of control_fd mapped into --appcore-host.
struct AppCoreHostControlPage {
	std::atomic<std::uint32_t> stop_req;
	std::atomic<std::uint32_t> faulted;
	std::atomic<std::uint32_t> fuse_trips;
	std::atomic<std::uint32_t> ready;
	std::atomic<std::uint64_t> steps;
	std::uint64_t cntfrq_hz;
	std::uint8_t input_snapshot[128];
	alignas(4) std::uint8_t viewport_hint[24];

	// Phase 3 futex-backed custom perf1 presenter mailbox (no socket/IO syscalls).
	std::atomic<std::uint32_t> present_req_seq;
	std::atomic<std::uint32_t> present_done_seq;
	std::atomic<std::uint32_t> present_slot;
	std::atomic<std::uint32_t> present_crop;
	std::atomic<std::uint32_t> present_back_slot;
	std::atomic<std::uint32_t> present_crop_allowed;
	std::atomic<std::int32_t> present_status;
	std::atomic<std::uint32_t> present_calls;
	std::atomic<std::uint32_t> test_out0;
	std::atomic<std::uint32_t> test_out1;
	std::atomic<std::int32_t> test_rc0;
	std::atomic<std::int32_t> test_rc1;
};

// SPSC UTF-8 log ring inside page 1 (+4096) of control_fd.
struct AppCoreHostLogRing {
	std::atomic<std::uint64_t> head;
	std::uint64_t pad0[7];
	std::atomic<std::uint64_t> tail;
	std::uint64_t pad1[7];
	char buf[kAppCoreLogRingCap];
};

static_assert(sizeof(AppCoreHostControlPage) <= 4096, "ControlPage fits page 0");
static_assert(sizeof(AppCoreHostLogRing) == 4096, "LogRing fills page 1");

// Fixed-offset SPSC MediaRing layout matching fes_appcore.h (0x400 bytes).
struct AppCoreMediaReq {
	std::uint32_t unit;
	std::uint32_t op;
	std::uint64_t lba_or_offset;
	std::uint32_t len;
	std::uint32_t shared_buf_offset;
	std::uint64_t tag;
};

struct AppCoreMediaResp {
	std::uint64_t tag;
	std::int32_t status;
	std::uint32_t bytes_transferred;
};

struct AppCoreMediaRing {
	std::atomic<std::uint64_t> req_head;
	std::uint64_t pad0[7];
	std::atomic<std::uint64_t> req_tail;
	std::uint64_t pad1[7];
	std::atomic<std::uint64_t> resp_head;
	std::uint64_t pad2[7];
	std::atomic<std::uint64_t> resp_tail;
	std::uint64_t pad3[7];
	AppCoreMediaReq reqs[16];
	AppCoreMediaResp resps[16];
};

static_assert(sizeof(AppCoreMediaReq) == 32, "MediaReq size");
static_assert(sizeof(AppCoreMediaResp) == 16, "MediaResp size");
static_assert(sizeof(AppCoreMediaRing) == 0x400, "MediaRing size");

// Test mode enum used by tests/unit/appcore_host_test.cpp on x86_64/arm64 hosts.
enum class AppCoreHostTestCase : std::uint32_t {
	none = 0,
	forbidden_openat = 1,
	segfault_retire = 2,
	hung_step_fuse = 3,
	hung_run_sigkill = 4,
	media_ring_roundtrip = 5,
	rapid_short_steps = 6,
	jit_dual_alias_exec = 7,
	jit_nonexec_slot = 8,
	jit_write_rx_fault = 9,
	jit_exec_rw_fault = 10,
	presenter_mprotect_exec_seccomp = 11,
	presenter_mprotect_bad_addr_seccomp = 12,
	presenter_flip_and_revoke_fault = 13,
	presenter_overlay_crop_reject = 14,
	shared_arena_peer_and_input = 15,
	presenter_capture_ro_and_media = 16,
	coherent_arena_rw_and_wakeup = 17,
	coherent_arena_mprotect_exec_seccomp = 18,
};

struct AppCoreHostLaunchConfig {
	std::uint32_t scratch_bytes = 0;
	std::uint32_t shared_bytes = 65536;
	std::uint64_t jit_bytes = 0;
	std::uint64_t coherent_bytes = 0;
	std::uint64_t capture_view_offset = 0;
	std::uint64_t capture_view_bytes = 0;
	std::uint32_t fuse_ms = 2;
	std::uint32_t stop_grace_ms = 5;
	std::uint32_t test_case = 0;
	std::uint32_t slot_id = 0;
	std::uint32_t initial_back_slot = 1;
	std::uint32_t initial_crop_allowed = 1;
	std::int32_t pin_cpu = -1;
	bool map_mmio_core = false;
	bool exclusive = false;
	bool relocate_in_child = false;
	bool allow_jit_exec = false;
	bool is_presenter = false;
	std::int8_t ctrl_fd_idx = -1;
	std::int8_t shared_fd_idx = -1;
	std::int8_t image_fd_idx = -1;
	std::int8_t scratch_fd_idx = -1;
	std::int8_t jit_fd_idx = -1;
	std::int8_t coherent_fd_idx = -1;
	std::int8_t presenter_slots_fd_idx = -1;
	std::int8_t capture_fd_idx = -1;
	std::uint32_t page_span_count = 0;
	std::uint64_t entry_offset = 0;
	std::uint64_t mem_span = 0;
	std::uint64_t raw_elf_bytes = 0;
	char routine_name[64] = {};
};

struct AppCoreHostStopResult {
	bool exited = false;
	bool forced_kill = false;
	bool killed_by_seccomp = false;
	int term_signal = 0;
	int exit_code = -1;
};

struct AppCoreHostStartOptions {
	std::uint64_t scratch_bytes = 0;
	std::uint64_t shared_bytes = 65536;
	int external_shared_fd = -1;
	std::uint64_t jit_bytes = 0;
	int external_jit_fd = -1;
	bool allow_jit_exec = false;
	std::uint64_t coherent_bytes = 0;
	int external_coherent_fd = -1;
	bool map_mmio_core = false;
	bool is_presenter = false;
	int external_presenter_slots_fd = -1;
	int external_capture_fd = -1;
	std::uint64_t capture_view_offset = 0;
	std::uint64_t capture_view_bytes = 0;
	std::uint32_t initial_back_slot = 1;
	std::uint32_t initial_crop_allowed = 1;
	int pin_cpu = -1;
	std::uint32_t slot_id = 0;
};

// Entry point invoked when mister-runtime is executed with "--appcore-host".
int RunAppCoreHostMain(int argc, char** argv);

// Utility to create an anonymous CLOEXEC memfd sized to `size` bytes.
int CreateAppCoreMemfd(const char* name, std::size_t size);

// Explicitly zero memory (not elided by compiler) for clean JIT teardown.
void SecureZeroMemory(void* ptr, std::size_t bytes);

// Parent-side manager for an isolated --appcore-host worker process.
class AppCoreHostProcess {
public:
	AppCoreHostProcess() = default;
	~AppCoreHostProcess();

	AppCoreHostProcess(const AppCoreHostProcess&) = delete;
	AppCoreHostProcess& operator=(const AppCoreHostProcess&) = delete;

	Error StartELF(const native::ParsedAppCoreELF& parsed,
		const std::string& routine_name,
		bool exclusive,
		const AppCoreHostStartOptions& opts);

	Error StartELF(const native::ParsedAppCoreELF& parsed,
		const std::string& routine_name,
		bool exclusive,
		std::uint64_t scratch_bytes,
		std::uint64_t shared_bytes,
		bool map_mmio_core,
		int pin_cpu,
		std::uint32_t slot_id = 0);

	Error StartTestCase(AppCoreHostTestCase test_case,
		const AppCoreHostStartOptions& opts,
		const std::string& self_exe_path = "/proc/self/exe");

	Error StartTestCase(AppCoreHostTestCase test_case,
		const std::string& self_exe_path = "/proc/self/exe",
		std::uint32_t shared_bytes = 65536,
		std::uint64_t jit_bytes = 0,
		bool allow_jit_exec = false,
		bool is_presenter = false);

	int PollMediaRing(const std::function<AppCoreMediaResp(const AppCoreMediaReq&, std::uint8_t*, std::size_t)>& handler);
	std::string DrainLog();
	void UpdateInputSnapshot(const void* data, std::size_t bytes);
	void UpdateViewportHint(const void* data, std::size_t bytes);
	void WakePresenterDone();

	bool Running();
	bool WaitReady(std::uint32_t timeout_ms);
	bool WaitFaulted(std::uint32_t timeout_ms);
	bool WaitFuseTripped(std::uint32_t timeout_ms);
	bool WaitPresentRequest(std::uint32_t last_seen, std::uint32_t timeout_ms, std::uint32_t* out_seq);
	AppCoreHostStopResult Stop(std::uint32_t grace_ms = 5);
	AppCoreHostStopResult WaitExit(std::uint32_t timeout_ms);

	AppCoreHostControlPage* control() { return control_; }
	std::uint8_t* shared() { return shared_; }
	std::size_t shared_bytes() const { return shared_bytes_; }
	std::uint8_t* jit_parent_map() { return jit_map_; }
	std::size_t jit_bytes() const { return jit_bytes_; }
	std::uint8_t* presenter_slots_map() { return presenter_slots_map_; }
	pid_t pid() const { return pid_; }

private:
	Error SpawnWithMemfds(AppCoreHostLaunchConfig cfg,
		const std::vector<native::AppCorePageSpan>& spans,
		const std::uint8_t* image_bytes,
		std::size_t image_len,
		const std::string& self_exe_path,
		int external_shared_fd,
		int external_jit_fd,
		int external_coherent_fd,
		int external_presenter_slots_fd,
		int external_capture_fd);
	void Cleanup();

	pid_t pid_ = -1;
	int sock_fd_ = -1;
	int control_fd_ = -1;
	int owned_shared_fd_ = -1;
	int owned_jit_fd_ = -1;
	int owned_presenter_slots_fd_ = -1;
	AppCoreHostControlPage* control_ = nullptr;
	AppCoreHostLogRing* log_ring_ = nullptr;
	std::uint8_t* shared_ = nullptr;
	std::size_t shared_bytes_ = 0;
	std::uint8_t* jit_map_ = nullptr;
	std::size_t jit_bytes_ = 0;
	std::uint8_t* presenter_slots_map_ = nullptr;
	std::size_t presenter_slots_bytes_ = 0;
};

} // namespace linux_os
} // namespace mister
