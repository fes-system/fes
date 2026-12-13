// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"
#include <condition_variable>
#include <mutex>
#include <thread>

namespace mister {

// Runtime serializes commands with generation changes. The supervisor alone
// forks and reaps its reader. A short-lived socket thread must not parent it.
class NativeCaptureWorker {
public:
	~NativeCaptureWorker();
	Error Command(const NativeCaptureRequest&, NativeCaptureStatus*, const std::string& test_reader, Hardware* de25,
		const std::string& source_clock = {}, bool wait_for_bgrx = false);
	void Retire();

private:
	void Run(std::string reader, NativeCaptureRequest request, int window_fd, std::string source_clock, Hardware* hardware);
	void Cancel(std::unique_lock<std::mutex>& lock);
	std::mutex mutex_;
#if defined(__linux__)
	std::condition_variable changed_;
#endif
	std::thread supervisor_;
#if defined(__linux__)
	int pid_ = -1;
	bool cancelled_ = false;
	bool stopping_ = false;
	NativeCaptureRequest owner_;
	NativeCaptureStatus result_;
#endif
};

} // namespace mister
