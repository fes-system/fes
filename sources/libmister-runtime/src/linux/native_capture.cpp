// SPDX-License-Identifier: GPL-3.0-or-later
#include "linux/native_capture.hpp"

#include <cerrno>
#include <chrono>
#include <system_error>
#include <vector>
#if defined(__linux__)
#include <arpa/inet.h>
#include <climits>
#include <csignal>
#include <fcntl.h>
#include <pthread.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>
#endif

namespace mister {
namespace {
#if defined(__linux__)
Error InvalidCapture(const char* message)
{
	return {ErrorCode::invalid_request, message, "capture"};
}

bool PrivateAddress(const std::string& value)
{
	in_addr address{};
	if (value.find('\0') != std::string::npos || inet_pton(AF_INET, value.c_str(), &address) != 1)
		return false;
	const auto ip = ntohl(address.s_addr);
	return (ip >> 24) == 10 || (ip >> 20) == 0xac1 || (ip >> 16) == 0xc0a8;
}

// These managed exit codes are emitted by scripts/pc386_native_capture_reader.c.
// This fixed vocabulary crosses the local runtime and paired agent protocols.
std::string CaptureReaderError(int exit_status)
{
	switch (exit_status) {
	case 10: return "video_no_publication";
	case 11: return "video_sequence_gap";
	case 12: return "video_token_changed";
	case 13: return "video_crc_mismatch";
	case 14: return "video_geometry";
	case 15: return "video_clock";
	case 16: return "audio_ring";
	case 17: return "capture_window";
	case 20: return "video_queue_overflow";
	case 21: return "audio_queue_overflow";
	case 30: return "transport_send";
	case 31: return "transport_timeout";
	case 32: return "transport_connect";
	default: return "capture reader exited " + std::to_string(exit_status);
	}
}

std::string InstalledReader()
{
	char path[PATH_MAX];
	const auto length = readlink("/proc/self/exe", path, sizeof(path));
	if (length <= 0 || static_cast<std::size_t>(length) == sizeof(path)) return {};
	const std::string executable(path, static_cast<std::size_t>(length));
	const auto slash = executable.rfind('/');
	if (slash == std::string::npos) return {};
	return executable.substr(0, slash + 1) + "pc386-native-capture-reader";
}
#endif
} // namespace

NativeCaptureWorker::~NativeCaptureWorker() { Retire(); }

void NativeCaptureWorker::Cancel(std::unique_lock<std::mutex>& lock)
{
#if defined(__linux__)
	if (pid_ > 0) {
		cancelled_ = true;
		kill(pid_, SIGKILL);
	}
#endif
	if (supervisor_.joinable()) {
		lock.unlock();
		supervisor_.join();
		lock.lock();
	}
}

void NativeCaptureWorker::Retire()
{
	std::unique_lock<std::mutex> lock(mutex_);
	Cancel(lock);
}

Error NativeCaptureWorker::Command(const NativeCaptureRequest& req, NativeCaptureStatus* result,
	const std::string& test_reader, Hardware* de25, const std::string& source_clock, bool wait_for_bgrx)
{
#if defined(__linux__)
	std::unique_lock<std::mutex> lock(mutex_);
	if (req.action == NativeCaptureAction::start) {
		if (!PrivateAddress(req.address) || !req.port)
			return InvalidCapture("capture requires a private IPv4 address and port");
		if (owner_.id == req.id) {
			if (owner_.generation != req.generation || owner_.address != req.address ||
				owner_.port != req.port || owner_.ticket != req.ticket)
				return InvalidCapture("capture identity was already used with different parameters");
		} else {
			if (pid_ > 0) return {ErrorCode::busy, "another native capture is running", "capture"};
			Cancel(lock);
			const std::string reader = test_reader.empty() ? InstalledReader() : test_reader;
			if (reader.empty()) return {ErrorCode::io_failed, "cannot locate capture reader", "capture"};
			int window_fd = -1;
			if (de25) {
				const Error opened = de25->DuplicateNativeCaptureWindow(&window_fd);
				if (!opened.ok()) return opened;
				if (window_fd < 0) return {ErrorCode::io_failed, "missing DE25 capture window", "capture"};
				// Disable compact FVI1 index8 during strict capture so mid-frame VGA
				// DAC palette writes never drop a frame and create sequence gaps.
				(void)de25->SetCpuHdmiCompactIndex8(false);
				if (wait_for_bgrx)
					std::this_thread::sleep_for(std::chrono::milliseconds(40));
			}
			owner_ = req;
			cancelled_ = false;
			stopping_ = false;
			result_ = {req.id, "running", {}};
			try {
				supervisor_ = std::thread(&NativeCaptureWorker::Run, this, reader, req, window_fd, source_clock, de25);
			} catch (const std::system_error&) {
				if (window_fd >= 0) close(window_fd);
				if (de25) (void)de25->SetCpuHdmiCompactIndex8(true);
				result_ = {req.id, "failed", "could not start capture supervisor"};
			}
			if (supervisor_.joinable())
				changed_.wait(lock, [this] { return pid_ > 0 || result_.state == "failed" || result_.state == "complete"; });
		}
	} else {
		if (owner_.id != req.id || owner_.generation != req.generation)
			return InvalidCapture("capture identity or generation changed");
		if (req.action == NativeCaptureAction::abort) {
			Cancel(lock);
		} else if (req.action == NativeCaptureAction::stop && pid_ > 0 && !stopping_) {
			stopping_ = true;
			kill(pid_, SIGUSR1);
		}
	}
	*result = result_;
	return {};
#else
	(void)req; (void)result; (void)test_reader; (void)de25; (void)source_clock; (void)wait_for_bgrx;
	return {ErrorCode::unsupported_target, "capture requires Linux", "capture"};
#endif
}

void NativeCaptureWorker::Run(std::string reader, NativeCaptureRequest request, int window_fd, std::string source_clock, Hardware* hardware)
{
#if defined(__linux__)
	const std::string port = std::to_string(request.port);
	// At 70 Hz, 128 native VGA frames use 62.5 MiB and cover 1.83 s
	// of transient sender backlog. Acquisition still never waits for TCP.
	const bool de25 = window_fd >= 0;
	std::vector<const char*> arguments = { reader.c_str(), de25 ? "--de25-window-fd" : "--persistent-video",
		de25 ? "3" : "cached", "--seconds", "1800",
		"--source-rate", "--audio", "--profile", "--split-cpus", "1", "0", "--video-size", "320", "400",
		"--queue-frames", "128", "--capture-rt", "--strict", "--tcp-output", request.address.c_str(),
		port.c_str(), "--tcp-ticket", request.ticket.c_str(), "--capture-id", request.id.c_str() };
	if (de25 && !source_clock.empty()) {
		arguments.push_back("--source-clock");
		arguments.push_back(source_clock.c_str());
	}
	arguments.push_back(nullptr);
	const auto parent = getpid();
	const long maxfd = sysconf(_SC_OPEN_MAX);
	sigset_t blocked;
	sigemptyset(&blocked);
	sigaddset(&blocked, SIGUSR1);
	// Even a stop immediately after Start must reach the reader's handler.
	// Its main unblocks SIGUSR1 once that handler has been installed.
	const pid_t child = pthread_sigmask(SIG_SETMASK, &blocked, nullptr) == 0 ? fork() : -1;
	if (child == 0) {
		if (prctl(PR_SET_PDEATHSIG, SIGKILL) != 0 || getppid() != parent) _exit(126);
		// Keep only the DE25 setup descriptor (if any), not the runtime's
		// sockets or other hardware. The reader closes it after mapping.
		if (de25 && (dup2(window_fd, 3) < 0 || fcntl(3, F_SETFD, 0) < 0)) _exit(126);
		const unsigned first = de25 ? 4 : 3;
#ifdef SYS_close_range
		if (syscall(SYS_close_range, first, ~0u, 0u) != 0)
#endif
		{
			if (maxfd < 0) _exit(126);
			for (long fd = first; fd < maxfd; ++fd) close(static_cast<int>(fd));
		}
		// Match the certified capture's nice -n -5 before it sets CPU affinity.
		(void)setpriority(PRIO_PROCESS, 0, -5);
		execv(reader.c_str(), const_cast<char* const*>(arguments.data()));
		_exit(127);
	}
	if (de25) close(window_fd);
	std::unique_lock<std::mutex> lock(mutex_);
	if (child < 0) {
		lock.unlock();
		if (hardware) (void)hardware->SetCpuHdmiCompactIndex8(true);
		lock.lock();
		result_.state = "failed";
		result_.error = "could not fork capture reader";
		changed_.notify_all();
		return;
	}
	pid_ = child;
	changed_.notify_all();
	lock.unlock();
	// Wait for death without releasing the PID. Once mutex_ protects the
	// final reap, simultaneous stop/abort can never signal a recycled PID.
	siginfo_t info{};
	int waited;
	do { waited = waitid(P_PID, child, &info, WEXITED | WNOWAIT); } while (waited < 0 && errno == EINTR);
	lock.lock();
	int status = 0;
	pid_t reaped;
	do { reaped = waitpid(child, &status, 0); } while (reaped < 0 && errno == EINTR);
	pid_ = -1;
	lock.unlock();
	if (hardware) (void)hardware->SetCpuHdmiCompactIndex8(true);
	lock.lock();
	const bool success = !cancelled_ && waited == 0 && reaped == child && WIFEXITED(status) && WEXITSTATUS(status) == 0;
	result_.state = success ? "complete" : "failed";
	if (!success) {
		if (cancelled_) result_.error = "capture aborted";
		else if (reaped == child && WIFEXITED(status)) result_.error = CaptureReaderError(WEXITSTATUS(status));
		else result_.error = "capture reader terminated unexpectedly";
	}
	changed_.notify_all();
#else
	(void)reader; (void)request; (void)window_fd; (void)source_clock; (void)hardware;
#endif
}
} // namespace mister
