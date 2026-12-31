// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "linux/appcore_host.hpp"

#include <cassert>
#include <chrono>
#include <csignal>
#include <cstdio>
#include <cstring>
#include <string>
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

	std::puts("appcore_host_test: all 6 cases passed");
	return 0;
}
