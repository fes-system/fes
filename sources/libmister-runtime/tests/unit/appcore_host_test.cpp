// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "linux/appcore_host.hpp"

#include <cassert>
#include <chrono>
#include <csignal>
#include <cstdio>
#include <cstring>
#include <string>
#include <sys/mman.h>
#include <unistd.h>

int main(int argc, char** argv)
{
	if (argc >= 2 && std::string(argv[1]) == "--appcore-host") {
		return mister::linux_os::RunAppCoreHostMain(argc, argv);
	}

	using namespace mister::linux_os;

	// Case 1: seccomp-bpf kills process immediately on forbidden openat().
	{
		AppCoreHostProcess proc;
		const auto err = proc.StartTestCase(AppCoreHostTestCase::forbidden_openat);
		assert(err.ok());
		const auto res = proc.WaitExit(1000);
		assert(res.exited);
		assert(res.killed_by_seccomp && res.term_signal == SIGSYS);
	}

	// Case 2: SIGSEGV is caught by sigaltstack handler and retired without killing worker.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::segfault_retire).ok());
		assert(proc.WaitFaulted(1000));
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 3: 2 ms watchdog SIGUSR1 preempts hung step() and worker stays alive cleanly.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::hung_step_fuse).ok());
		assert(proc.WaitFuseTripped(1000));
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 4: 5 ms SIGKILL force-park terminates hung exclusive run().
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::hung_run_sigkill).ok());
		assert(proc.WaitReady(1000));
		const auto res = proc.Stop(5);
		assert(res.exited && res.forced_kill && res.term_signal == SIGKILL);
	}

	// Case 5: MediaRing SPSC request/response round-trip through shared memfd.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::media_ring_roundtrip).ok());
		assert(proc.WaitReady(1000));
		bool seen = false;
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1000);
		while (std::chrono::steady_clock::now() < deadline && !seen) {
			proc.PollMediaRing([&](const AppCoreMediaReq& req, std::uint8_t*, std::size_t) {
				AppCoreMediaResp resp{};
				if (req.tag == 0x123456789abcdef0ull && req.lba_or_offset == 42) {
					seen = true;
					resp.status = 0;
					resp.bytes_transferred = req.len;
				} else {
					resp.status = -1;
				}
				return resp;
			});
			if (!seen) usleep(200);
		}
		assert(seen);
		const auto resp_deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1000);
		while (std::chrono::steady_clock::now() < resp_deadline && proc.control()->steps.load() != 16) {
			usleep(200);
		}
		const auto res = proc.Stop(200);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
		assert(proc.control()->steps.load() == 16);
	}

	// Case 6: Rapid back-to-back short steps (total > 2 ms fuse) must never trip the fuse.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::rapid_short_steps).ok());
		assert(proc.WaitReady(1000));
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1000);
		while (std::chrono::steady_clock::now() < deadline &&
			proc.control()->steps.load() < 40 &&
			proc.control()->faulted.load() == 0) {
			usleep(500);
		}
		assert(proc.control()->faulted.load() == 0);
		assert(proc.control()->fuse_trips.load() == 0);
		assert(proc.control()->steps.load() == 40);
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 7: Dual-alias memfd W^X JIT execution + teardown zeroing.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::jit_dual_alias_exec, "/proc/self/exe", 65536, 4096, true, false).ok());
		assert(proc.WaitReady(1000));
		assert(proc.control()->test_out0.load(std::memory_order_acquire) == 42u);
		// Backing memfd must be non-zero while running.
		assert(proc.jit_parent_map() != nullptr && proc.jit_parent_map()[0] != 0);
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
		// Backing memfd must be securely zeroed after Stop().
		for (std::size_t i = 0; i < 64; ++i) {
			assert(proc.jit_parent_map()[i] == 0);
		}
	}

	// Case 8: Non-exec slot receives jit_rw != nullptr and jit_rx == nullptr.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::jit_nonexec_slot, "/proc/self/exe", 65536, 4096, false, false).ok());
		assert(proc.WaitReady(1000));
		assert(proc.control()->test_out0.load(std::memory_order_acquire) == 1u);
		assert(proc.control()->test_out1.load(std::memory_order_acquire) == 1u);
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 9: Writing to PROT_READ|PROT_EXEC jit_rx faults cleanly without killing worker.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::jit_write_rx_fault, "/proc/self/exe", 65536, 4096, true, false).ok());
		assert(proc.WaitFaulted(1000));
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 10: Executing PROT_READ|PROT_WRITE jit_rw (NX) faults cleanly without killing worker.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::jit_exec_rw_fault, "/proc/self/exe", 65536, 4096, true, false).ok());
		assert(proc.WaitFaulted(1000));
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 11: Presenter seccomp kills mprotect(PROT_EXEC) immediately with SIGSYS.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::presenter_mprotect_exec_seccomp, "/proc/self/exe", 65536, 0, false, true).ok());
		const auto res = proc.WaitExit(1000);
		assert(res.exited && res.killed_by_seccomp && res.term_signal == SIGSYS);
	}

	// Case 12: Presenter seccomp kills mprotect on non-slot address immediately with SIGSYS.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::presenter_mprotect_bad_addr_seccomp, "/proc/self/exe", 65536, 4096, false, true).ok());
		const auto res = proc.WaitExit(1000);
		assert(res.exited && res.killed_by_seccomp && res.term_signal == SIGSYS);
	}

	// Case 13: Presenter flip via futex mailbox revokes submitted slot so subsequent write faults cleanly.
	{
		AppCoreHostProcess proc;
		assert(proc.StartTestCase(AppCoreHostTestCase::presenter_flip_and_revoke_fault, "/proc/self/exe", 65536, 0, false, true).ok());
		assert(proc.WaitReady(1000));
		std::uint32_t req = 0;
		assert(proc.WaitPresentRequest(0, 1000, &req));
		const std::uint32_t slot = proc.control()->present_slot.load(std::memory_order_acquire);
		assert(slot == 1u);
		const auto* px = reinterpret_cast<const std::uint32_t*>(proc.presenter_slots_map() + slot * kAppCoreScanoutSlotBytes);
		assert(px[0] == 0xFF224466u);
		proc.control()->present_status.store(0, std::memory_order_release);
		proc.control()->present_back_slot.store(slot ^ 1u, std::memory_order_release);
		proc.control()->present_done_seq.store(req, std::memory_order_release);
		proc.WakePresenterDone();
		assert(proc.WaitFaulted(1000));
		assert(proc.control()->test_rc0.load(std::memory_order_acquire) == 0);
		assert(proc.control()->test_out0.load(std::memory_order_acquire) == (slot ^ 1u));
		assert(px[0] == 0xFF224466u);
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
	}

	// Case 14: Two workers share one external_shared_fd arena and receive live seqlocked input updates.
	{
		const int shared_fd = CreateAppCoreMemfd("fes-test-shared", 65536);
		assert(shared_fd >= 0);
		AppCoreHostStartOptions opts_a;
		opts_a.shared_bytes = 65536;
		opts_a.external_shared_fd = shared_fd;
		AppCoreHostStartOptions opts_b = opts_a;
		AppCoreHostProcess peer_a, peer_b;
		assert(peer_a.StartTestCase(AppCoreHostTestCase::shared_arena_peer_and_input, opts_a).ok());
		assert(peer_b.StartTestCase(AppCoreHostTestCase::shared_arena_peer_and_input, opts_b).ok());
		close(shared_fd);
		assert(peer_a.WaitReady(1000));
		assert(peer_b.WaitReady(1000));
		peer_a.control()->test_out1.store(0u, std::memory_order_release);
		peer_b.control()->test_out1.store(1u, std::memory_order_release);
		peer_a.control()->test_out0.store(1u, std::memory_order_release);
		peer_b.control()->test_out0.store(1u, std::memory_order_release);

		// Publish seqlocked fes_input_snapshot_t (pad_buttons[0]=0x55 @ 0x18, kbd_hid[2]=0x04 @ 0x5a).
		std::uint8_t snap[128] = {};
		const std::uint32_t pad0 = 0x55u;
		std::memcpy(snap + 0x18, &pad0, sizeof(pad0));
		snap[0x58 + 2] = 0x04u;
		peer_a.UpdateInputSnapshot(snap, sizeof(snap));

		const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1000);
		while (std::chrono::steady_clock::now() < deadline &&
			(peer_a.control()->steps.load(std::memory_order_acquire) == 0u ||
			 peer_b.control()->steps.load(std::memory_order_acquire) == 0u)) {
			usleep(500);
		}
		assert(peer_a.control()->steps.load(std::memory_order_acquire) == 1u);
		assert(peer_b.control()->steps.load(std::memory_order_acquire) == 1u);
		auto* s32 = reinterpret_cast<const std::uint32_t*>(peer_a.shared());
		assert(s32[0x500 / 4] == 0xC0DEC0DEu);
		assert(s32[0x504 / 4] == 0x55AA55AAu);
		assert(s32[0x508 / 4] == 0xFEEDFACEu);
		const auto res_a = peer_a.Stop(100);
		const auto res_b = peer_b.Stop(100);
		assert(res_a.exited && !res_a.forced_kill && res_a.exit_code == 0);
		assert(res_b.exited && !res_b.forced_kill && res_b.exit_code == 0);
	}

	// 15. Phase 4 Tier B coherent arena memfd mapping & atomic wakeup across parent/child.
	{
		constexpr std::size_t kCohBytes = 256u << 10;
		const int coh_fd = CreateAppCoreMemfd("fes-coh-test", kCohBytes);
		assert(coh_fd >= 0);
		void* coh_map = mmap(nullptr, kCohBytes, PROT_READ | PROT_WRITE, MAP_SHARED, coh_fd, 0);
		assert(coh_map != MAP_FAILED);
		auto* coh32 = static_cast<std::uint32_t*>(coh_map);
		std::memset(coh_map, 0, kCohBytes);

		AppCoreHostProcess proc;
		AppCoreHostStartOptions opts;
		opts.coherent_bytes = kCohBytes;
		opts.external_coherent_fd = coh_fd;
		assert(proc.StartTestCase(AppCoreHostTestCase::coherent_arena_rw_and_wakeup, opts).ok());
		assert(proc.WaitReady(1000));
		__atomic_store_n(&coh32[0], 0xC04E0001u, __ATOMIC_RELEASE);
		for (int i = 0; i < 400 && proc.control()->steps.load(std::memory_order_acquire) == 0u; ++i) {
			usleep(500);
		}
		assert(proc.control()->steps.load(std::memory_order_acquire) == 1u);
		assert(proc.control()->test_out0.load(std::memory_order_relaxed) == 0xC04E0001u);
		assert(proc.control()->test_out1.load(std::memory_order_relaxed) == kCohBytes);
		assert(__atomic_load_n(&coh32[1], __ATOMIC_ACQUIRE) == 0xA5A55A5Au);
		const auto res = proc.Stop(100);
		assert(res.exited && !res.forced_kill && res.exit_code == 0);
		munmap(coh_map, kCohBytes);
		close(coh_fd);
	}

	// 16. Phase 4 seccomp rejects mprotect(PROT_EXEC) on coherent arena mapping.
	{
		constexpr std::size_t kCohBytes = 256u << 10;
		const int coh_fd = CreateAppCoreMemfd("fes-coh-seccomp", kCohBytes);
		assert(coh_fd >= 0);
		AppCoreHostProcess proc;
		AppCoreHostStartOptions opts;
		opts.coherent_bytes = kCohBytes;
		opts.external_coherent_fd = coh_fd;
		assert(proc.StartTestCase(AppCoreHostTestCase::coherent_arena_mprotect_exec_seccomp, opts).ok());
		const auto res = proc.WaitExit(1000);
		assert(res.exited && res.killed_by_seccomp);
		close(coh_fd);
	}

	std::puts("appcore_host_test: all 16 cases passed");
	return 0;
}
