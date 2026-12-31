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

// Shared control page layout inside the RO memfd mapped into --appcore-host.
struct AppCoreHostControlPage {
	std::atomic<std::uint32_t> stop_req;
	std::atomic<std::uint32_t> faulted;
	std::atomic<std::uint32_t> fuse_trips;
	std::atomic<std::uint32_t> ready;
	std::atomic<std::uint64_t> steps;
	std::uint64_t cntfrq_hz;
	std::uint8_t input_snapshot[128];
	std::uint8_t viewport_hint[16];
};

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
};

struct AppCoreHostLaunchConfig {
	std::uint32_t scratch_bytes = 0;
	std::uint32_t shared_bytes = 65536;
	std::uint32_t fuse_ms = 2;
	std::uint32_t stop_grace_ms = 5;
	std::uint32_t test_case = 0;
	std::uint32_t slot_id = 0;
	std::int32_t pin_cpu = -1;
	bool map_mmio_core = false;
	bool exclusive = false;
	bool relocate_in_child = false;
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

// Entry point invoked when mister-runtime is executed with "--appcore-host".
int RunAppCoreHostMain(int argc, char** argv);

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
		std::uint64_t scratch_bytes,
		std::uint64_t shared_bytes,
		bool map_mmio_core,
		int pin_cpu,
		std::uint32_t slot_id = 0);

	Error StartTestCase(AppCoreHostTestCase test_case,
		const std::string& self_exe_path = "/proc/self/exe",
		std::uint32_t shared_bytes = 65536);

	int PollMediaRing(const std::function<AppCoreMediaResp(const AppCoreMediaReq&, std::uint8_t*, std::size_t)>& handler);
	void UpdateInputSnapshot(const void* data, std::size_t bytes);

	bool Running();
	bool WaitReady(std::uint32_t timeout_ms);
	bool WaitFaulted(std::uint32_t timeout_ms);
	bool WaitFuseTripped(std::uint32_t timeout_ms);
	AppCoreHostStopResult Stop(std::uint32_t grace_ms = 5);
	AppCoreHostStopResult WaitExit(std::uint32_t timeout_ms);

	AppCoreHostControlPage* control() { return control_; }
	std::uint8_t* shared() { return shared_; }
	std::size_t shared_bytes() const { return shared_bytes_; }
	pid_t pid() const { return pid_; }

private:
	Error SpawnWithMemfds(const AppCoreHostLaunchConfig& cfg,
		const std::vector<native::AppCorePageSpan>& spans,
		const std::uint8_t* image_bytes,
		std::size_t image_len,
		const std::string& self_exe_path);
	void Cleanup();

	pid_t pid_ = -1;
	int sock_fd_ = -1;
	int control_fd_ = -1;
	int shared_fd_ = -1;
	AppCoreHostControlPage* control_ = nullptr;
	std::uint8_t* shared_ = nullptr;
	std::size_t shared_bytes_ = 0;
};

} // namespace linux_os
} // namespace mister
