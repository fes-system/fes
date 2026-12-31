// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "capture_diagnostic.hpp"
#include "capture_log.hpp"
#include "fake_hardware.hpp"
#include "libmister-runtime/runtime.h"
#include "linux/cpu_hdmi.hpp"

#include <assert.h>
#include <stdio.h>

#include <chrono>
#include <algorithm>
#include <atomic>
#include <fcntl.h>
#include <cstdlib>
#include <fstream>
#include <signal.h>
#include <cerrno>
#if defined(__linux__)
#include <sys/mman.h>
#include <sys/file.h>
#include <sys/prctl.h>
#include <sys/wait.h>
#endif
#include <unistd.h>
#include <condition_variable>
#include <mutex>
#include <thread>
#include <vector>

namespace {

using mister::ErrorCode;
using mister::Execution;
using mister::State;


struct Fixture {
 Fixture() : hardware(), log(), runtime(hardware, log) {}
 mister_test::FakeHardware hardware;
 mister_test::CaptureLog log;
 mister::Runtime runtime;
};

bool WaitForState(mister::Runtime&, State);

#if defined(__linux__)
void TestSst1Lease()
{
	char path[] = "/tmp/fes-sst1-lock-XXXXXX";
	const int fd = mkstemp(path);
	assert(fd >= 0 && !setenv("FES_TEST_SST1_LOCK", path, 1));
	{
		Fixture f;
		const std::string id(64, 'a');
		f.hardware.core_info.declared_core = f.hardware.core_info.descriptor.core.id = "fes.voodoo";
		assert(f.runtime.Start().ok());
		assert(!f.runtime.status().sst1_lease_available);
		assert(f.runtime.LoadCore("/package", id).ok());
		assert(!flock(fd, LOCK_EX | LOCK_NB));
		const auto before = f.runtime.status();
		assert(before.sst1_lease_available);
		const std::uint8_t command[8] = {0x28, 1, 0, 0, 1};
		const auto& instance = before.runtime_instance;
		const auto gen = before.generation;
		const int other_fd = open(path, O_RDONLY);
		assert(other_fd >= 0);
		assert(!f.runtime.StageSst1(instance, id, gen, other_fd, command, 8).ok());
		close(other_fd);
		assert(!f.runtime.StageSst1("", id, gen, fd, command, 8).ok());
		assert(!f.runtime.StageSst1(instance, "stale", gen, fd, command, 8).ok());
		assert(!f.runtime.StageSst1(instance, id, gen + 1, fd, command, 8).ok());
		assert(!f.runtime.StageSst1(instance, id, gen, fd, command, 7).ok());
		assert(f.hardware.commands.empty());
		const int writer = dup(fd);
		assert(f.runtime.StageSst1(instance, id, gen, writer, command, 8).ok());
		close(writer);
		assert(f.hardware.commands == std::vector<std::uint8_t>(command, command + 8));
		f.hardware.commands.clear();
		assert(f.runtime.Stop().code == ErrorCode::busy);
		assert(f.runtime.RecoverIdle().code == ErrorCode::busy);
		assert(f.runtime.LoadCore("/package", id).code == ErrorCode::busy);
		assert(f.runtime.status().generation == before.generation);
		mister_test::FakeHardware other;
		other.supported.programming_profiles.push_back("de25-core-v2");
		mister::Runtime restart(other, f.log);
		assert(restart.Start().code == ErrorCode::busy);
		f.hardware.ReportFault(before.generation, {ErrorCode::io_failed, "input fault"});
		std::this_thread::sleep_for(std::chrono::milliseconds(60));
		assert(!f.runtime.status().sst1_lease_available);
		assert(!f.runtime.StageSst1(instance, id, gen, fd, command, 8).ok());
		assert(f.hardware.commands.empty());
		assert(f.runtime.status().state == State::running_development);
		close(fd);
		assert(WaitForState(f.runtime, State::idle));
		assert(f.runtime.LoadCore("/package", id).ok());
		assert(f.runtime.Stop().ok());
	}
	unsetenv("FES_TEST_SST1_LOCK");
	unlink(path);
}
#endif

void TestDreamcastWipLifecycle()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	const std::string id(64, 'a');
	const mister::DreamcastLaunchFiles files{"/bios.bin", "/media/disc.gdi", "/flash.bin"};
	assert(!f.runtime.LoadDreamcastCore("/package", id, files).ok());
	assert(f.hardware.dreamcast_prepare_calls == 0 && f.hardware.core_calls == 0);
	assert(f.runtime.LoadCore("/package", id).ok());
	assert(!f.runtime.StopDreamcast().ok());
	assert(f.runtime.LoadDreamcastCore("/package", id, files).code == ErrorCode::busy);
	assert(f.runtime.Stop().ok());
	f.hardware.core_info.declared_core = f.hardware.core_info.descriptor.core.id = "fes.dreamcast";
	f.hardware.core_info.descriptor.core.system = "dc";
	f.hardware.core_result.observed_core = "fes.dreamcast";
	assert(!f.runtime.LoadCore("/package", id).ok());
	assert(f.hardware.core_calls == 1);
	f.hardware.dreamcast_prepare_result = {ErrorCode::invalid_request, "missing GDI track", "admission"};
	assert(!f.runtime.LoadDreamcastCore("/package", id, files).ok());
	assert(f.hardware.dreamcast_prepare_calls == 1 && f.hardware.core_calls == 1);
	assert(f.runtime.status().state == State::idle);
	f.hardware.dreamcast_prepare_result = {};
	assert(f.runtime.LoadDreamcastCore("/package", id, files).ok());
	assert(f.hardware.dreamcast_prepare_calls == 2 && f.hardware.core_calls == 2);
	assert(f.hardware.dreamcast_launch_files.gdi_path == "/media/disc.gdi");
	assert(f.runtime.status().active_package.descriptor.core.id == "fes.dreamcast");
	const auto active = f.runtime.status();
	std::promise<mister::DreamcastFrame> reply;
	std::promise<void> queued;
	f.hardware.on_dreamcast_frame = [&](std::future<mister::DreamcastFrame>* result) {
		*result = reply.get_future();
		queued.set_value();
	};
	std::string ppm = "old";
	assert(!f.runtime.CaptureDreamcastFrame("stale", id, active.generation, &ppm).ok() && ppm.empty());
	assert(!f.runtime.CaptureDreamcastFrame(active.runtime_instance, id, active.generation+1, &ppm).ok());
	assert(!f.runtime.CaptureDreamcastFrame(active.runtime_instance, std::string(64,'b'), active.generation, &ppm).ok());
	auto capture = std::async(std::launch::async, [&] {
		return f.runtime.CaptureDreamcastFrame(active.runtime_instance, id, active.generation, &ppm);
	});
	assert(queued.get_future().wait_for(std::chrono::seconds(2)) == std::future_status::ready);
	assert(f.runtime.StopDreamcast().ok());
	assert(f.runtime.LoadDreamcastCore("/package", id, files).ok());
	reply.set_value({{}, "stale field"});
	assert(!capture.get().ok() && ppm.empty());
	assert(f.runtime.StopDreamcast().ok());
	assert(f.runtime.status().state == State::idle);
}

void TestDreamcastMemoryFaultRetiresBeforeColdLaunch()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	f.hardware.core_info.declared_core = f.hardware.core_info.descriptor.core.id = "fes.dreamcast";
	f.hardware.core_info.descriptor.core.system = "dc";
	f.hardware.core_result.observed_core = "fes.dreamcast";
	const mister::DreamcastLaunchFiles files{"/bios.bin", "/media/disc.gdi", "/flash.bin"};
	const auto launch = [&] { return f.runtime.LoadDreamcastCore("/package", std::string(64, 'a'), files); };
	const mister::Error fault{ErrorCode::io_failed, "memory fault", "transport",
		"dreamcast_memory_ok", "dreamcast_memory_fault"};
	assert(launch().ok());
	const auto first = f.hardware.core_generations.back();
	f.hardware.BlockNextIdle();
	f.hardware.ReportFault(first, fault);
	f.hardware.WaitUntilIdleEntered();
	const auto recovering = f.runtime.status();
	assert(recovering.state == State::starting && recovering.execution == Execution::none);
	assert(recovering.error.observed == fault.observed);
	assert(launch().code == ErrorCode::busy);
	f.hardware.ReleaseIdle();
	assert(WaitForState(f.runtime, State::idle));
	assert(f.runtime.status().error.observed == fault.observed);
	assert(f.hardware.core_calls == 1);
	assert(launch().ok());
	const auto second = f.hardware.core_generations.back();
	assert(second != first && f.hardware.dreamcast_prepare_calls == 2);
	assert(f.runtime.status().error.ok());
	f.hardware.ReportFault(first, fault);
	assert(!f.hardware.WaitForIdleCalls(3));
	f.hardware.idle_result.error = {ErrorCode::program_failed, "MENU failed"};
	f.hardware.ReportFault(second, fault);
	assert(WaitForState(f.runtime, State::reboot_required));
	assert(f.runtime.status().error.code == ErrorCode::idle_failed);
	assert(f.runtime.status().error.observed == fault.observed);
	assert(!launch().ok() && f.hardware.core_calls == 2);
}

void TestSaveFailurePreservesSessionForStopRetry()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const auto before = f.runtime.status();
	f.hardware.flush_result = {ErrorCode::save_failed, "disk full"};
	assert(f.runtime.Stop().code == ErrorCode::save_failed);
	const auto failed = f.runtime.status();
	assert(failed.state == before.state && failed.execution == before.execution);
	assert(failed.system == before.system && failed.core == before.core);
	assert(failed.error.code == ErrorCode::save_failed);
	assert(failed.error.phase == "save");
	assert(f.hardware.restore_input_calls == 1);
	assert(f.hardware.restored_input_generations ==
		std::vector<std::uint64_t>({before.generation}));
	assert(f.hardware.idle_calls == 1);
	assert(f.hardware.flush_calls == 1);
	assert(f.runtime.LoadCore("/package", std::string(64, 'a')).code == ErrorCode::save_failed);
	f.hardware.flush_result = {};
	assert(f.runtime.Stop().ok());
	assert(f.hardware.flush_calls == 3 && f.hardware.idle_calls == 2);
	assert(f.runtime.status().state == State::idle);
	assert(f.runtime.Stop().ok());
	assert(f.hardware.flush_calls == 3);
}

void TestSaveFailureInputRestoreFailureRequiresRecovery()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	f.hardware.flush_result = {ErrorCode::save_failed, "disk full"};
	f.hardware.restore_input_result = {ErrorCode::io_failed,
		"input reopen failed"};
	const mister::Error error = f.runtime.Stop();
	assert(error.code == ErrorCode::idle_failed);
	assert(error.phase == "recovery");
	const mister::Status failed = f.runtime.status();
	assert(failed.state == State::reboot_required);
	assert(failed.generation == 0);
	assert(failed.error.code == ErrorCode::idle_failed);
	assert(f.runtime.Stop().code == ErrorCode::idle_failed);
}

void TestInputFaultDuringFailedSaveCannotDiscardSnapshot()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const auto generation = f.hardware.core_generations.back();
	f.hardware.on_flush = [&] {
		f.hardware.ReportFault(generation, {ErrorCode::io_failed, "late input error"});
	};
	f.hardware.flush_result = {ErrorCode::save_failed, "disk full"};
	assert(f.runtime.Stop().code == ErrorCode::save_failed);
	assert(!f.hardware.WaitForIdleCalls(2));
	assert(f.runtime.status().state == State::running_development);
	f.hardware.on_flush = {};
	f.hardware.flush_result = {};
	assert(f.runtime.Stop().ok());
	assert(f.hardware.idle_calls == 2);
}

void TestInputFaultDuringRestoreIsOwnedByRestoredGeneration()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const std::uint64_t generation = f.hardware.core_generations.back();
	f.hardware.flush_result = {ErrorCode::save_failed, "disk full"};
	f.hardware.on_restore_input = [&] {
		f.hardware.ReportFault(generation,
			{ErrorCode::io_failed, "restored input failed immediately"});
	};
	assert(f.runtime.Stop().code == ErrorCode::save_failed);
	assert(f.hardware.WaitForIdleCalls(2));
	assert(WaitForState(f.runtime, State::idle));
	assert(f.runtime.status().error.message ==
		"restored input failed immediately");
}

void Start(Fixture& fixture)
{
	assert(fixture.runtime.Start().ok());
}

bool HasLog(const std::vector<mister::LogRecord>& records,
	const char* operation, const char* phase, ErrorCode code = ErrorCode::none)
{
	for (const mister::LogRecord& record : records) {
		if (record.operation == operation && record.phase == phase &&
			record.error.code == code) return true;
	}
	return false;
}

bool WaitForState(mister::Runtime& runtime, State state)
{
	const auto deadline = std::chrono::steady_clock::now() +
		std::chrono::seconds(2);
	do {
		if (runtime.status().state == state) return true;
		std::this_thread::yield();
	} while (std::chrono::steady_clock::now() < deadline);
	return runtime.status().state == state;
}

class StatusReentrantLog final : public mister::LogSink {
public:
	void Enable(mister::Runtime& runtime)
	{
		std::lock_guard<std::mutex> lock(mutex_);
		runtime_ = &runtime;
		enabled_ = true;
	}

	void Write(const mister::LogRecord&) override
	{
		mister::Runtime* runtime = nullptr;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (enabled_) runtime = runtime_;
		}
		if (runtime == nullptr) return;
		const mister::Status status = runtime->status();
		{
			std::lock_guard<std::mutex> lock(mutex_);
			observed_state_ = status.state;
			reentered_ = true;
		}
		condition_.notify_all();
	}

	bool WaitUntilReentered()
	{
		std::unique_lock<std::mutex> lock(mutex_);
		return condition_.wait_for(lock, std::chrono::seconds(2),
			[this]() { return reentered_; });
	}

	mister::State observed_state() const
	{
		std::lock_guard<std::mutex> lock(mutex_);
		return observed_state_;
	}

private:
	mutable std::mutex mutex_;
	std::condition_variable condition_;
	mister::Runtime* runtime_ = nullptr;
	bool enabled_ = false;
	bool reentered_ = false;
	mister::State observed_state_ = mister::State::starting;
};

class BlockingFaultIdleLog final : public mister::LogSink {
public:
	void Write(const mister::LogRecord& record) override
	{
		bool block = false;
		{
			std::lock_guard<std::mutex> lock(mutex_);
			if (armed_ && record.operation == "input_fault" &&
				record.phase == "idle") {
				armed_ = false;
				blocked_ = true;
				block = true;
			}
		}
		condition_.notify_all();
		if (!block) return;
		std::unique_lock<std::mutex> lock(mutex_);
		condition_.wait(lock, [this]() { return released_; });
	}

	void Arm()
	{
		std::lock_guard<std::mutex> lock(mutex_);
		armed_ = true;
		blocked_ = false;
		released_ = false;
	}

	bool WaitUntilBlocked()
	{
		std::unique_lock<std::mutex> lock(mutex_);
		return condition_.wait_for(lock, std::chrono::seconds(2),
			[this]() { return blocked_; });
	}

	void Release()
	{
		{
			std::lock_guard<std::mutex> lock(mutex_);
			released_ = true;
		}
		condition_.notify_all();
	}

private:
	std::mutex mutex_;
	std::condition_variable condition_;
	bool armed_ = false;
	bool blocked_ = false;
	bool released_ = false;
};

void TestStartLoadsIdleOnceAndPublishesIdle()
{
	Fixture fixture;
	assert(fixture.runtime.Start().ok());
	assert(fixture.hardware.idle_calls == 1);
	assert(fixture.runtime.status().state == State::idle);
}

void TestStartWithSelectedMenuAvoidsSplash()
{
	Fixture f;
	const std::string id(64, 'a');
	assert(f.runtime.Start("/menu", "").code == ErrorCode::invalid_request);
	assert(f.hardware.idle_calls == 0 && f.hardware.menu_configure_calls == 0);
	assert(f.runtime.Start("/menu", id).ok());
	assert(f.hardware.idle_calls == 0 && f.hardware.menu_configure_calls == 1);
	const auto status=f.runtime.status();
	assert(status.state == State::idle && status.menu_display.available && status.menu_display.package_id == id && status.menu_display.generation);
	assert(f.runtime.Start("/menu", id).code == ErrorCode::busy);
	assert(f.hardware.menu_configure_calls == 1);
	Fixture failed;
	failed.hardware.menu_configure_result = {{ErrorCode::program_failed, "selected menu failed"},true,""};
	assert(failed.runtime.Start("/menu",id).ok());
	assert(failed.runtime.status().state == State::idle);
	assert(failed.hardware.idle_calls == 1 && failed.hardware.menu_configure_calls == 1);
	assert(!failed.runtime.status().menu_display.available);
	Fixture unsupported;
	unsupported.hardware.menu_configure_result = failed.hardware.menu_configure_result;
	unsupported.hardware.idle_result.error = {ErrorCode::unsupported_interface, "board has no splash idle"};
	assert(unsupported.runtime.Start("/menu",id).code == ErrorCode::idle_failed);
	assert(unsupported.runtime.status().state == State::reboot_required);
	assert(unsupported.hardware.idle_calls == 1 && unsupported.hardware.menu_configure_calls == 1);
	Fixture uncertain;
	uncertain.hardware.menu_configure_result = failed.hardware.menu_configure_result;
	uncertain.hardware.idle_result.error = {ErrorCode::program_failed, "idle program failed"};
	assert(uncertain.runtime.Start("/menu",id).code == ErrorCode::idle_failed);
	assert(uncertain.runtime.status().state == State::reboot_required);
	assert(uncertain.hardware.idle_calls == 1 && uncertain.hardware.menu_configure_calls == 1);
}

void TestNonMenuIdlePublishesIdleWithoutReboot()
{
	Fixture fixture;
	fixture.hardware.idle_result.observed_core = "OTHER";
	assert(fixture.runtime.Start().ok());
	assert(fixture.hardware.idle_calls == 1);
	assert(fixture.runtime.status().state == State::idle);
	assert(fixture.runtime.status().error.ok());
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.status().state == State::idle);
}

void TestProbeLessIdlePublishesIdleWithoutReboot()
{
	mister_test::CaptureDiagnostic capture;
	mister::DiagnosticInstall install(&capture);
	Fixture fixture;
	fixture.hardware.idle_result.observed_core.clear();
	assert(fixture.runtime.Start().ok());
	assert(fixture.hardware.idle_calls == 1);
	assert(fixture.runtime.status().state == State::idle);
	assert(fixture.runtime.status().error.ok());
	assert(capture.Count("corename.change") == 0);
}

void TestFailedStartRequiresReboot()
{
	Fixture fixture;
	fixture.hardware.idle_result.error = {ErrorCode::program_failed,
		"idle program", "programming", "MENU", "OTHER"};
	assert(fixture.runtime.Start().code == ErrorCode::idle_failed);
	assert(fixture.hardware.idle_calls == 1);
	assert(fixture.runtime.status().state == State::reboot_required);
	assert(fixture.runtime.status().error.phase == "recovery");
	const mister::Error stopped = fixture.runtime.Stop();
	assert(stopped.phase == "recovery");
	assert(stopped.expected == "MENU" && stopped.observed == "OTHER");
}


// A saved disk can be looked at whenever the runtime is settled, but only an
// idle runtime may discard one: a running core may hold it bound and would
// save it straight back at Stop.
void TestMediaDataDiscardNeedsAnIdleRuntime()
{
	Fixture f;
	Start(f);
	mister::MediaDataQuery query;
	query.data_root = "/data/media";
	query.core_id = "fes.atari-st";
	query.game_id = "atari-st-desktop";
	query.base_media_id = std::string(64, 'a');
	const std::string revision(64, 'b');
	mister::MediaDataInspection state;
	// Idle requests reach the hardware, which this fixture does not provide.
	assert(f.runtime.InspectMediaData(query, &state).code == ErrorCode::unsupported_interface);
	assert(f.runtime.DiscardMediaData(query, revision, &state).code == ErrorCode::unsupported_interface);
	assert(f.runtime.DiscardMediaData(query, "absent", &state).code == ErrorCode::invalid_request);
	auto relative = query;
	relative.data_root = "data/media";
	assert(f.runtime.InspectMediaData(relative, &state).code == ErrorCode::invalid_request);
	assert(f.runtime.LoadCore("/packages/custom", std::string(64, 'a')).ok());
	assert(f.runtime.status().state == State::running_development);
	assert(f.runtime.InspectMediaData(query, &state).code == ErrorCode::unsupported_interface);
	// A running core does not stop its last saved image being read out.
	assert(f.runtime.ExportMediaData(query, revision, "/tmp/export.st", &state).code == ErrorCode::unsupported_interface);
	assert(f.runtime.ExportMediaData(query, revision, "export.st", &state).code == ErrorCode::invalid_request);
	const auto refused = f.runtime.DiscardMediaData(query, revision, &state);
	assert(refused.code == ErrorCode::busy && refused.message == "stop the running core before discarding saved media");
	assert(f.runtime.status().state == State::running_development);
}

void TestControllerSnapshotBindingAndFaultCleanup()
{
	Fixture f;
	Start(f);
	const std::string id(64, 'a');
	assert(f.runtime.LoadCore("/packages/custom", id).ok());
	const auto generation = f.runtime.status().generation;
	assert(f.runtime.SetController(id, generation + 1, 0, 0, 0).code == ErrorCode::invalid_request);
	assert(f.runtime.SetController(std::string(64, 'b'), generation, 0, 0, 0).code == ErrorCode::invalid_request);
	assert(f.runtime.SetController(id, generation, 2, 0, 0).code == ErrorCode::invalid_request);
	assert(f.runtime.SetController(id, generation, 0, 4096, 0).code == ErrorCode::invalid_request);
	assert(f.runtime.SetController(id, generation, 0, 0, 4096).code == ErrorCode::invalid_request);
	assert(f.hardware.controller_calls == 0);
	f.hardware.on_controller = [&] { assert(f.runtime.Stop().code == ErrorCode::busy); };
	assert(f.runtime.SetController(id, generation, 1, 4095, 4095).ok());
	assert(f.hardware.controller_snapshot == std::vector<std::uint16_t>({1, 4095, 4095}));
	assert(!f.hardware.controller_analog);
	// A snapshot with sticks holds four more buttons and no keypad.
	assert(f.runtime.SetController(id, generation, 0, 0, 1, mister::ControllerAxes{}).code ==
		ErrorCode::invalid_request);
	assert(f.runtime.SetController(id, generation, 0, 0, 0, mister::ControllerAxes{0, 0, 0, -32768}).code ==
		ErrorCode::invalid_request);
	assert(f.hardware.controller_calls == 1);
	assert(f.runtime.SetController(id, generation, 1, 0xf010, 0, mister::ControllerAxes{1, -2, 32767, -32767}).ok());
	assert(f.hardware.controller_analog && f.hardware.controller_calls == 2);
	assert(f.hardware.controller_snapshot == std::vector<std::uint16_t>({1, 0xf010, 0}));
	assert((f.hardware.controller_axes == mister::ControllerAxes{1, -2, 32767, -32767}));
	f.hardware.controller_result = {ErrorCode::unsupported_interface, "unsupported"};
	assert(!f.runtime.SetController(id, generation, 0, 0, 0).ok());
	assert(f.runtime.status().state == State::running_development);
	f.hardware.controller_result = {ErrorCode::io_failed, "partial snapshot", "input"};
	assert(!f.runtime.SetController(id, generation, 0, 0, 0).ok());
	assert(f.hardware.WaitForIdleCalls(2));
	assert(WaitForState(f.runtime, State::idle));
	assert(f.runtime.status().error.message == "partial snapshot");
	assert(f.runtime.SetController(id, generation, 0, 0, 0).code == ErrorCode::busy);
}

void TestCoreSettingsAreBoundToTheRunningGeneration()
{
	Fixture f;
	Start(f);
	const std::string id(64, 'a');
	std::vector<mister::CoreOption> options;
	assert(f.runtime.CoreOptions(id, 1, nullptr, &options).code == ErrorCode::busy);
	assert(f.runtime.LoadCore("/packages/custom", id).ok());
	const auto generation = f.runtime.status().generation;
	mister::CoreOption region;
	region.id = 70;
	region.label = "System Type";
	region.values = {"NTSC", "PAL"};
	f.hardware.core_options = {region};
	assert(f.runtime.CoreOptions(id, generation + 1, nullptr, &options).code == ErrorCode::invalid_request);
	assert(f.runtime.CoreOptions(std::string(64, 'b'), generation, nullptr, &options).code == ErrorCode::invalid_request);
	f.hardware.on_core_options = [&] { assert(f.runtime.Stop().code == ErrorCode::busy); };
	assert(f.runtime.CoreOptions(id, generation, nullptr, &options).ok());
	assert(options.size() == 1 && options[0].value == 0 && f.hardware.core_option_changes.empty());
	const mister::CoreOptionChange pal{70, 1}, none{70, 2};
	assert(f.runtime.CoreOptions(id, generation, &pal, &options).ok() && options[0].value == 1);
	// A refused change leaves the core running with its settings.
	assert(f.runtime.CoreOptions(id, generation, &none, &options).code == ErrorCode::invalid_request);
	assert(f.runtime.status().state == State::running_development);
	assert(f.runtime.CoreOptions(id, generation, nullptr, &options).ok() && options[0].value == 1);
	f.hardware.on_core_options = {};
	assert(f.runtime.Stop().ok());
	assert(f.runtime.CoreOptions(id, generation, nullptr, &options).code == ErrorCode::busy);
}

void TestUnsupportedPackageLeavesRunningSessionExactlyUntouched()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const mister::Status before = fixture.runtime.status();
	const std::vector<std::string> events = fixture.hardware.events;
	fixture.hardware.admission_result = {
		ErrorCode::unsupported_protocol, "package driver unavailable"};
	const mister::Error error = fixture.runtime.LoadCore(
		"/packages/custom", std::string(64, 'a'));
	assert(error.code == ErrorCode::unsupported_protocol);
	const mister::Status after = fixture.runtime.status();
	assert(after.state == before.state && after.execution == before.execution);
	assert(after.system == before.system && after.core == before.core);
	assert(after.error.code == before.error.code &&
		after.error.message == before.error.message);
	assert(fixture.hardware.events == events);
	assert(fixture.hardware.flush_calls == 0);
	assert(fixture.hardware.core_calls == 1);
}

void TestPackageSaveFailurePreventsProgrammingAndRetainsActiveGeneration()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const std::uint64_t generation = fixture.hardware.core_generations.back();
	fixture.hardware.flush_result = {ErrorCode::save_failed, "disk full"};
	assert(fixture.runtime.LoadCore("/packages/custom", std::string(64, 'a')).code ==
		ErrorCode::save_failed);
	assert(fixture.hardware.core_calls == 1);
	assert(fixture.hardware.restore_input_calls == 1);
	assert(fixture.hardware.restored_input_generations ==
		std::vector<std::uint64_t>({generation}));
	assert(fixture.runtime.status().state == State::running_development);
	fixture.hardware.ReportFault(generation,
		{ErrorCode::io_failed, "still active after failed save"});
	assert(fixture.hardware.WaitForIdleCalls(2));
	assert(WaitForState(fixture.runtime, State::idle));
}

void TestInputFaultFlushesBoundCartridge()
{
	Fixture fixture;
	Start(fixture);
	const std::string id(64, 'a');
	assert(fixture.runtime.LoadCore("/packages/custom", id).ok());
	fixture.hardware.persistent_cartridge = true;
	fixture.hardware.ReportFault(fixture.runtime.status().generation,
		{ErrorCode::io_failed, "cartridge input fault", "input"});
	assert(fixture.hardware.WaitForIdleCalls(2));
	assert(WaitForState(fixture.runtime, State::idle));
	assert(fixture.hardware.flush_calls == 1);
}

void TestPackageGenerationsRejectOldFaultsAndAcceptTheActiveFault()
{
	Fixture fixture;
	Start(fixture);
	const std::string id(64, 'a');
	assert(fixture.runtime.LoadCore("/packages/custom", id).ok());
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadCore("/packages/custom", id).ok());
	assert(fixture.hardware.core_generations ==
		std::vector<std::uint64_t>({1, 2}));
	fixture.hardware.ReportFault(1,
		{ErrorCode::io_failed, "stale package input fault"});
	fixture.hardware.ReportFault(2,
		{ErrorCode::io_failed, "active package input fault"});
	assert(fixture.hardware.WaitForIdleCalls(3));
	assert(WaitForState(fixture.runtime, State::idle));
	assert(fixture.runtime.status().error.message == "active package input fault");
}

void TestDevelopmentPathRejectsEmbeddedNulBeforeHardwareMutation()
{
	Fixture fixture;
	Start(fixture);
	const std::string path("/cores/real.rbf\0ignored.rbf", 27);
	assert(fixture.runtime.LoadContainedDevelopmentRBF(path).code == ErrorCode::invalid_request);
	assert(fixture.hardware.development_calls == 0);
}

void TestBlockedLaunchPublishesStarting()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.BlockLaunch();
	std::thread launch([&fixture]() {
		assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	});
	fixture.hardware.WaitUntilLaunchEntered();
	const mister::Status status = fixture.runtime.status();
	assert(status.state == State::starting);
	assert(status.execution == Execution::development);
	assert(status.system.empty());
	fixture.hardware.ReleaseLaunch();
	launch.join();
}


void TestConcurrentMutationReturnsBusyWithoutQueueing()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.BlockLaunch();
	std::thread launch([&fixture]() {
		assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	});
	fixture.hardware.WaitUntilLaunchEntered();
	assert(fixture.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf").code ==
		ErrorCode::busy);
	assert(fixture.hardware.development_calls == 0);
	fixture.hardware.ReleaseLaunch();
	launch.join();
}

void TestRejectedMutationLogCanReadStatusWithoutDeadlock()
{
	mister_test::FakeHardware hardware;
	StatusReentrantLog log;
	mister::Runtime runtime(hardware, log);
	assert(runtime.Start().ok());
	log.Enable(runtime);
	mister::Error second_start;
	std::thread rejected([&runtime, &second_start]() {
		second_start = runtime.Start();
	});
	if (!log.WaitUntilReentered()) {
		fputs("reentrant log could not read status\n", stderr);
		abort();
	}
	rejected.join();
	assert(second_start.code == ErrorCode::busy);
	assert(log.observed_state() == State::idle);
}

void TestStatusRemainsReadableDuringMutation()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.BlockLaunch();
	std::thread launch([&fixture]() {
		assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	});
	fixture.hardware.WaitUntilLaunchEntered();
	assert(fixture.runtime.status().state == State::starting);
	fixture.hardware.ReleaseLaunch();
	launch.join();
}

void TestSuccessfulGameRecordsIdentity()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const mister::Status status = fixture.runtime.status();
	assert(status.state == State::running_development);
	assert(status.execution == Execution::development);
	assert(status.system.empty());
	assert(status.core == "custom-core");
}


void TestPreMutationFailureDoesNotCleanUp()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.core_result.error = {ErrorCode::program_failed, "before write"};
	fixture.hardware.core_result.mutation_attempted = false;
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).code ==
		ErrorCode::program_failed);
	assert(fixture.hardware.idle_calls == 1);
}

void TestPostMutationFailureCleansUpExactlyOnce()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.core_result.error = {ErrorCode::io_failed, "after write"};
	fixture.hardware.core_result.mutation_attempted = true;
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).code == ErrorCode::io_failed);
	assert(fixture.hardware.idle_calls == 2);
}

void TestSuccessfulCleanupPreservesPrimaryError()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.core_result.error = {ErrorCode::io_failed, "primary"};
	fixture.hardware.core_result.mutation_attempted = true;
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).code == ErrorCode::io_failed);
	const mister::Status status = fixture.runtime.status();
	assert(status.state == State::idle);
	assert(status.error.code == ErrorCode::io_failed);
}

void TestFailedCleanupRequiresReboot()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.core_result.error = {ErrorCode::io_failed, "primary"};
	fixture.hardware.core_result.mutation_attempted = true;
	fixture.hardware.idle_result.error = {ErrorCode::program_failed, "cleanup idle"};
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).code ==
		ErrorCode::idle_failed);
	const mister::Status status = fixture.runtime.status();
	assert(status.state == State::reboot_required);
	assert(status.error.code == ErrorCode::idle_failed);
}

void TestDevelopmentHasNoGameIdentity()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.development_result.observed_core = "MegaDrive";
	assert(fixture.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf").ok());
	const mister::Status status = fixture.runtime.status();
	assert(status.state == State::running_development);
	assert(status.execution == Execution::development);
	assert(status.system.empty());
	assert(status.core == "MegaDrive");
}

void TestEveryDevelopmentFailureUsesItsMutationBoundary()
{
	Fixture preflight;
	Start(preflight);
	preflight.hardware.development_result = {
		{ErrorCode::io_failed, "preflight"}, false, ""};
	assert(preflight.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf").code ==
		ErrorCode::io_failed);
	assert(preflight.hardware.idle_calls == 1);
	assert(preflight.runtime.status().state == State::idle);
	assert(preflight.runtime.status().error.message == "preflight");

	const std::vector<const char*> post_mutation_failures = {
		"HDMI power-down write", "FPGA programming", "core synchronization",
		"core observation",
	};
	for (const char* failure : post_mutation_failures) {
		Fixture fixture;
		Start(fixture);
		fixture.hardware.development_result = {
			{ErrorCode::io_failed, failure}, true, ""};
		const mister::Error error =
			fixture.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf");
		assert(error.code == ErrorCode::io_failed);
		assert(error.message == failure);
		assert(fixture.hardware.idle_calls == 2);
		const mister::Status status = fixture.runtime.status();
		assert(status.state == State::idle);
		assert(status.error.code == ErrorCode::io_failed);
		assert(status.error.message == failure);
	}
}

void TestDevelopmentCleanupFailureRequiresReboot()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.development_result = {
		{ErrorCode::io_failed, "core observation"}, true, ""};
	fixture.hardware.idle_result.error = {
		ErrorCode::program_failed, "development cleanup idle failed"};
	const mister::Error error =
		fixture.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf");
	assert(error.code == ErrorCode::idle_failed);
	assert(error.message == "development cleanup idle failed");
	assert(fixture.hardware.idle_calls == 2);
	const mister::Status status = fixture.runtime.status();
	assert(status.state == State::reboot_required);
	assert(status.error.code == ErrorCode::idle_failed);
	assert(status.error.message == "development cleanup idle failed");
}

void TestStopFromBothRunningStatesLoadsIdleOnce()
{
	Fixture game;
	Start(game);
	assert(game.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	assert(game.runtime.Stop().ok());
	assert(game.hardware.idle_calls == 2);
	Fixture development;
	Start(development);
	assert(development.runtime.LoadContainedDevelopmentRBF("/dev.rbf").ok());
	assert(development.runtime.Stop().ok());
	assert(development.hardware.idle_calls == 2);
	assert(development.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	assert(development.runtime.status().state == State::running_development);
}

void TestLibraryMenuRejectedBeforeDataPreparation()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.core_info.declared_core = "fes.menu";
	fixture.hardware.core_info.descriptor.core.id = "fes.menu";
	const mister::Error error = fixture.runtime.LoadLibraryCore(
		"/package", std::string(64, 'a'), "/tmp/fes-menu-data", "menu");
	assert(error.code == ErrorCode::unsupported_interface);
	assert(error.phase == "admission");
	assert(fixture.hardware.core_calls == 0);
	assert(fixture.runtime.status().state == State::idle);
}

void TestInitialMediaGameIDMismatchRejectedBeforeHardwareMutation()
{
	Fixture fixture;
	Start(fixture);
	const std::string digest(64, 'a');
	mister::InitialComputerMedia initial;
	initial.path = "/tmp/floppy.img";
	initial.data_root = "/tmp/media-data";
	initial.size = 368640;
	initial.binding = {"game-b", std::string(64, 'b'), 0};
	const mister::CoreROMLink link{"machine-rom", digest, digest, digest, 73728, 40408};
	auto other_game = std::vector<mister::InitialComputerMedia>{initial};
	other_game[0].binding.unit = 1;
	auto same_game = other_game;
	same_game[0].binding.game_id = "game-a";

	mister::Pc386CdImage cd;
	cd.path = "/tmp/disc.img";
	cd.size = 4096;
	cd.base_media_id = digest;
	auto short_cd = cd;
	short_cd.size = 2047;

	for (const auto& error : {
		fixture.runtime.LoadFirmwareCore("/package", digest, "/tmp/fes-data", "/roms/pcxt.bin", link, nullptr, "game-a", nullptr, nullptr, &short_cd),
		fixture.runtime.LoadFirmwareCore("/package", digest, "/tmp/fes-data", "/roms/pcxt.bin", link, &same_game[0], "game-a", nullptr, nullptr, &cd),
		fixture.runtime.LoadFirmwareCore("/package", digest, "/tmp/fes-data", "/roms/pcxt.bin", link, nullptr, "game-a", nullptr, &other_game),
		fixture.runtime.LoadFirmwareCore("/package", digest, "/tmp/fes-data", "/roms/pcxt.bin", link, &same_game[0], "game-a", nullptr, &same_game),
		fixture.runtime.LoadLibraryCore("/package", digest, "/tmp/fes-data", "game-a", nullptr, &initial),
		fixture.runtime.LoadLibraryCore("/package", digest, "/tmp/fes-data", "", nullptr, &initial),
		fixture.runtime.LoadFirmwareCore("/package", digest, "/tmp/fes-data", "/roms/pcxt.bin", link, &initial, "game-a"),
		fixture.runtime.LoadFirmwareCore("/package", digest, "", "/roms/pcxt.bin", link, &initial, "game-a"),
	}) {
		assert(error.code == ErrorCode::invalid_request);
		assert(fixture.hardware.core_calls == 0);
		assert(fixture.runtime.status().state == State::idle);
	}
}

void TestStopFromIdleIsIdempotent()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.Stop().ok());
	assert(fixture.hardware.idle_calls == 1);
}

void TestStopFromRebootRequiredDoesNotCallHardware()
{
	Fixture fixture;
	fixture.hardware.idle_result.error = {ErrorCode::program_failed, "failed"};
	assert(fixture.runtime.Start().code == ErrorCode::idle_failed);
	assert(fixture.runtime.Stop().code == ErrorCode::idle_failed);
	assert(fixture.hardware.idle_calls == 1);
}

void TestRecoverIdleRetriesProgramFromRebootRequired()
{
	Fixture fixture;
	fixture.hardware.idle_result.error = {ErrorCode::program_failed, "failed"};
	assert(fixture.runtime.Start().code == ErrorCode::idle_failed);
	assert(fixture.hardware.idle_calls == 1);
	fixture.hardware.idle_result.error = {};
	assert(fixture.runtime.RecoverIdle().ok());
	assert(fixture.runtime.status().state == State::idle);
	assert(fixture.runtime.status().error.code == ErrorCode::none);
	assert(fixture.hardware.idle_calls == 2);
	assert(fixture.runtime.Stop().ok());
	assert(fixture.hardware.idle_calls == 2);
}

void TestRecoverIdleFailureStaysRebootRequired()
{
	Fixture fixture;
	fixture.hardware.idle_result.error = {ErrorCode::program_failed, "failed"};
	assert(fixture.runtime.Start().code == ErrorCode::idle_failed);
	assert(fixture.runtime.RecoverIdle().code == ErrorCode::idle_failed);
	assert(fixture.runtime.status().state == State::reboot_required);
	assert(fixture.hardware.idle_calls == 2);
	assert(fixture.runtime.Stop().code == ErrorCode::idle_failed);
	assert(fixture.hardware.idle_calls == 2);
}


void TestRebootRequiredRejectsBothLaunchKinds()
{
	Fixture fixture;
	fixture.hardware.idle_result.error = {ErrorCode::program_failed, "failed"};
	assert(fixture.runtime.Start().code == ErrorCode::idle_failed);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).code == ErrorCode::busy);
	assert(fixture.runtime.LoadContainedDevelopmentRBF("/dev.rbf").code ==
		ErrorCode::busy);
	assert(fixture.hardware.core_calls == 0);
	assert(fixture.hardware.development_calls == 0);
}

void TestFailedStartAndStopNeverPerformSecondCleanup()
{
	Fixture start;
	start.hardware.idle_result.error = {ErrorCode::program_failed, "failed"};
	assert(start.runtime.Start().code == ErrorCode::idle_failed);
	assert(start.hardware.idle_calls == 1);
	Fixture stop;
	Start(stop);
	assert(stop.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	stop.hardware.idle_result.error = {ErrorCode::program_failed, "failed"};
	assert(stop.runtime.Stop().code == ErrorCode::idle_failed);
	assert(stop.hardware.idle_calls == 2);
}



void TestPostMutationFailureLogsCleanupAndPrimary()
{
	Fixture fixture;
	Start(fixture);
	fixture.log.Clear();
	fixture.hardware.core_result.error = {ErrorCode::io_failed, "primary"};
	fixture.hardware.core_result.mutation_attempted = true;
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).code == ErrorCode::io_failed);
	const std::vector<mister::LogRecord> records = fixture.log.records();
	assert(HasLog(records, "load_core", "failure", ErrorCode::io_failed));
	assert(HasLog(records, "load_core", "cleanup"));
	assert(fixture.runtime.status().error.code == ErrorCode::io_failed);
}

void TestFailedCleanupLogsBothFailuresAndDevelopmentInventsNoIdentity()
{
	Fixture failed;
	Start(failed);
	failed.log.Clear();
	failed.hardware.core_result.error = {ErrorCode::io_failed, "primary"};
	failed.hardware.core_result.mutation_attempted = true;
	failed.hardware.idle_result.error = {ErrorCode::program_failed, "idle"};
	assert(failed.runtime.LoadCore("/package", std::string(64, 'a')).code ==
		ErrorCode::idle_failed);
	const std::vector<mister::LogRecord> records = failed.log.records();
	assert(HasLog(records, "load_core", "failure", ErrorCode::io_failed));
	assert(HasLog(records, "load_core", "cleanup", ErrorCode::idle_failed));
	Fixture development;
	Start(development);
	development.log.Clear();
	assert(development.runtime.LoadContainedDevelopmentRBF("/dev.rbf").ok());
	for (const mister::LogRecord& record : development.log.records()) {
		assert(record.operation != "load_development_rbf" ||
			(record.system.empty() && record.core.empty()));
	}
}

void TestRuntimeOwnsFaultSinkBeforeStartupAndReleasesItOnDestruction()
{
	mister_test::FakeHardware hardware;
	mister_test::CaptureLog log;
	{
		mister::Runtime runtime(hardware, log);
		assert(hardware.fault_sink_sets == 1);
		assert(runtime.Start().ok());
		assert(!hardware.idle_without_fault_sink);
	}
	assert(hardware.fault_sink_sets == 2);
}

void TestStopAndImmediateRelaunchUseStrictlyNewGenerations()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	assert(fixture.hardware.core_generations ==
		std::vector<std::uint64_t>({1, 2}));
	assert(fixture.runtime.status().state == State::running_development);
}

void TestFaultQueuedDuringLaunchRunsOffReporterAndCleansActiveGenerationOnce()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.BlockLaunch();
	mister::Error core_result;
	std::thread launch([&]() {
		core_result = fixture.runtime.LoadCore("/package", std::string(64, 'a'));
	});
	fixture.hardware.WaitUntilLaunchEntered();
	assert(fixture.hardware.core_generations ==
		std::vector<std::uint64_t>({1}));
	const std::thread::id reporter = std::this_thread::get_id();
	fixture.hardware.ReportFault(1,
		{ErrorCode::io_failed, "queued input read failed"});
	assert(fixture.hardware.idle_calls == 1);
	fixture.hardware.ReleaseLaunch();
	launch.join();
	assert(core_result.ok());
	assert(fixture.hardware.WaitForIdleCalls(2));
	assert(WaitForState(fixture.runtime, State::idle));
	const mister::Status status = fixture.runtime.status();
	assert(status.error.code == ErrorCode::io_failed);
	assert(status.error.message == "queued input read failed");
	assert(fixture.hardware.idle_calls == 2);
	assert(fixture.hardware.idle_threads.size() == 2);
	assert(fixture.hardware.idle_threads[1] != reporter);
}

void TestStaleFaultCannotCleanOrOverwriteANewerGeneration()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	fixture.hardware.ReportFault(1,
		{ErrorCode::io_failed, "stale input failure"});
	fixture.hardware.ReportFault(2,
		{ErrorCode::io_failed, "active input failure"});
	assert(fixture.hardware.WaitForIdleCalls(3));
	assert(WaitForState(fixture.runtime, State::idle));
	const mister::Status status = fixture.runtime.status();
	assert(status.error.code == ErrorCode::io_failed);
	assert(status.error.message == "active input failure");
	assert(fixture.hardware.idle_calls == 3);
}

void TestActiveInputFaultCleanupFailureRequiresReboot()
{
	Fixture fixture;
	Start(fixture);
	assert(fixture.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	fixture.hardware.idle_result.error = {
		ErrorCode::program_failed, "fault cleanup idle failed"};
	fixture.hardware.ReportFault(1,
		{ErrorCode::io_failed, "input device removed"});
	assert(fixture.hardware.WaitForIdleCalls(2));
	assert(WaitForState(fixture.runtime, State::reboot_required));
	const mister::Status status = fixture.runtime.status();
	assert(status.error.code == ErrorCode::idle_failed);
	assert(status.error.message == "fault cleanup idle failed");
	assert(fixture.runtime.Stop().code == ErrorCode::idle_failed);
	assert(fixture.hardware.idle_calls == 2);
}

void TestActiveFaultRetiresPublishedIdentityBeforeBlockedRecovery()
{
	Fixture fixture;
	Start(fixture);
	const std::string id(64, 'a');
	assert(fixture.runtime.LoadCore("/packages/custom", id).ok());
	fixture.hardware.BlockNextIdle();
	fixture.hardware.ReportFault(1,
		{ErrorCode::io_failed, "active package input failure"});
	fixture.hardware.WaitUntilIdleEntered();
	const mister::Status recovering = fixture.runtime.status();
	assert(recovering.state == State::starting);
	assert(recovering.execution == Execution::none);
	assert(recovering.system.empty() && recovering.core.empty());
	assert(recovering.generation == 0);
	assert(recovering.active_package.package_id.empty());
	assert(recovering.capabilities.active_interfaces.empty());
	fixture.hardware.ReleaseIdle();
	assert(fixture.hardware.WaitForIdleCalls(2));
	assert(WaitForState(fixture.runtime, State::idle));
	assert(fixture.runtime.status().error.phase == "input");
}

void TestQueuedActiveFaultReservesCleanupBeforeStopAndPreservesError()
{
	mister_test::FakeHardware hardware;
	BlockingFaultIdleLog log;
	mister::Runtime runtime(hardware, log);
	assert(runtime.Start().ok());
	assert(runtime.LoadCore("/package", std::string(64, 'a')).ok());

	log.Arm();
	hardware.ReportFault(1,
		{ErrorCode::io_failed, "first input failure"});
	assert(log.WaitUntilBlocked());
	assert(runtime.status().state == State::idle);
	assert(runtime.LoadCore("/package", std::string(64, 'a')).ok());

	hardware.ReportFault(2,
		{ErrorCode::io_failed, "reserved input failure"});
	const mister::Error stop = runtime.Stop();
	assert(stop.code == ErrorCode::busy);
	assert(hardware.idle_calls == 2);

	log.Release();
	assert(hardware.WaitForIdleCalls(3));
	assert(WaitForState(runtime, State::idle));
	const mister::Status status = runtime.status();
	assert(status.error.code == ErrorCode::io_failed);
	assert(status.error.message == "reserved input failure");
	assert(hardware.idle_calls == 3);
}

void TestInspectionAndProtocol2IdentityShareTheLifecycleGeneration()
{
	Fixture fixture;
	Start(fixture);
	fixture.hardware.core_info.system = "pong";
	fixture.hardware.core_info.descriptor.core.system = "pong";
	fixture.hardware.core_info.descriptor.interfaces = {
		{"fes.video.fixed-720p60", 1, 0, true},
		{"vendor.optional", 1, 0, false},
		{"fes.gamepad", 1, 0, true}};
	const std::string id(64, 'a');
	mister::CorePackageInspection inspection;
	assert(fixture.runtime.InspectCore("/tmp/package", id, &inspection).ok());
	assert(inspection.package_id == id && inspection.compatible);
	assert(fixture.hardware.inspection_calls == 1);
	assert(fixture.runtime.status().generation == 0);
	assert(fixture.hardware.core_calls == 0);

	assert(fixture.runtime.LoadCore("/tmp/package", id).ok());
	mister::Status active = fixture.runtime.status();
	assert(active.generation == 1);
	assert(active.active_package.package_id == id);
	assert(active.active_package.descriptor.build.id == std::string(32, 'c'));
	assert(active.active_package.observed.abi.id == "fes.simple-game");
	assert(active.active_package.observed.build_id == std::string(32, 'c'));
	assert(active.system.empty());
	assert(active.active_package.descriptor.core.system == "pong");
	assert(active.capabilities.active_interfaces.size() == 2);
	assert(active.capabilities.active_interfaces[0].id == "fes.gamepad");
	assert(active.capabilities.active_interfaces[1].id ==
		"fes.video.fixed-720p60");
	assert(fixture.runtime.InspectCore("/tmp/package", id, &inspection).ok());
	assert(fixture.runtime.status().generation == 1);

	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.status().generation == 0);
	assert(fixture.runtime.status().active_package.package_id.empty());
	assert(fixture.runtime.LoadContainedDevelopmentRBF("/tmp/core.rbf").ok());
	active = fixture.runtime.status();
	assert(active.generation == 2);
	assert(active.active_package.package_id.empty());
	assert(active.capabilities.active_interfaces.empty());
	assert(fixture.hardware.development_generations.back() == 2);
	assert(fixture.runtime.Stop().ok());
}

} // namespace

void TestLiveMediaGenerationBindingAndBusy()
{
	Fixture f;
	const std::string id(64, 'a');
	f.hardware.core_info.descriptor.abi = {"fes.simple-computer", 1, 0};
	f.hardware.core_info.descriptor.interfaces = {
		{"fes.keyboard", 1, 0, true},
		{"fes.media.blob", 1, 0, true},
		{"fes.video.fixed-720p60", 1, 0, true}};
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/packages/zx81", id).ok());
	const auto generation = f.runtime.status().generation;
	assert(generation > 0);
	assert(f.runtime.status().active_package.descriptor.abi.id == "fes.simple-computer");

	assert(f.runtime.LoadComputerMedia("/tmp/a.p").ok());
	assert(f.hardware.media_calls == 1 && f.hardware.live_media_calls == 0);
	assert(f.hardware.media_path == "/tmp/a.p");

	assert(!f.runtime.ReplaceLiveComputerMedia("/tmp/b.p", id, 0).ok());
	assert(!f.runtime.ReplaceLiveComputerMedia("/tmp/b.p", std::string(64, 'b'), generation).ok());
	assert(!f.runtime.ReplaceLiveComputerMedia("relative.p", id, generation).ok());
	assert(f.hardware.live_media_calls == 0);

	f.hardware.on_live_media = [&] {
		assert(f.runtime.ReplaceLiveComputerMedia("/tmp/b.p", id, generation).code ==
			ErrorCode::busy);
		assert(f.runtime.ClearComputerMedia(id, generation).code == ErrorCode::busy);
		assert(f.runtime.Stop().code == ErrorCode::busy);
	};
	assert(f.runtime.ReplaceLiveComputerMedia("/tmp/b.p", id, generation).ok());
	assert(f.hardware.live_media_calls == 1);
	assert(f.hardware.live_media_path == "/tmp/b.p");
	assert(f.hardware.media_calls == 1);

	f.hardware.live_media_result = {ErrorCode::busy, "tape loader is busy", "input"};
	assert(f.runtime.ReplaceLiveComputerMedia("/tmp/c.p", id, generation).code ==
		ErrorCode::busy);
	f.hardware.live_media_result = {};

	assert(f.runtime.ClearComputerMedia(id, generation).ok());
	assert(f.hardware.clear_media_calls == 1);
	assert(!f.runtime.ClearComputerMedia(id, generation + 1).ok());
	assert(f.hardware.clear_media_calls == 1);

	assert(f.runtime.Stop().ok());
	assert(!f.runtime.ReplaceLiveComputerMedia("/tmp/b.p", id, generation).ok());
	assert(f.hardware.live_media_calls == 2);
}


void TestStreamBindingCapacityOwnershipAndStop()
{
	Fixture f;
	const std::string id(64, 'a');
	f.hardware.supported.media_stream = {{"fes.media.blob-stream", 1, 0}, 1, 32768, 512};
	assert(f.runtime.Start().ok());
	assert(f.runtime.status().capabilities.media_stream.interface.id.empty());
	assert(f.runtime.LoadCore("/packages/sms", id).ok());
	const auto generation = f.runtime.status().generation;
	assert(generation > 0);
	assert(f.runtime.status().capabilities.media_stream.max_bytes == 32768);
	for (auto size : {0u, 32769u, 33554433u, 0xffffffffu})
		assert(!f.runtime.LoadComputerMediaStream("/media", id, generation, size).ok());
	assert(!f.runtime.LoadComputerMediaStream("/media", id, 0, 1).ok());
	assert(!f.runtime.LoadComputerMediaStream("/media", id, generation + 1, 1).ok());
	assert(!f.runtime.LoadComputerMediaStream("/media", std::string(64, 'b'), generation, 1).ok());
	assert(!f.runtime.LoadComputerMediaStream("relative", id, generation, 1).ok());
	assert(f.hardware.media_stream_calls == 0);
	f.hardware.on_media_stream = [&] {
		assert(f.runtime.Stop().code == ErrorCode::busy);
		assert(f.runtime.LoadCore("/packages/sms", id).code == ErrorCode::busy);
		assert(f.runtime.LoadComputerMediaStream("/media", id, generation, 3).code == ErrorCode::busy);
	};
	assert(f.runtime.LoadComputerMediaStream("/media", id, generation, 32768).ok());
	assert(f.hardware.media_stream_calls == 1 && f.hardware.media_stream_size == 32768);
	assert(f.hardware.media_stream_path == "/media");
	f.hardware.media_stream_result = {ErrorCode::io_failed, "transfer failed", "input"};
	assert(!f.runtime.LoadComputerMediaStream("/media", id, generation, 3).ok());
	assert(f.runtime.status().generation == generation);
	assert(f.runtime.status().active_package.package_id == id);
	assert(f.runtime.Stop().ok());
	assert(f.runtime.status().capabilities.media_stream.interface.id.empty());
	f.hardware.on_media_stream = {};
	f.hardware.media_stream_result = {};
	assert(f.runtime.LoadCore("/packages/sms", id).ok());
	assert(f.runtime.status().generation != generation);
	assert(!f.runtime.LoadComputerMediaStream("/media", id, generation, 3).ok());
	assert(f.runtime.LoadComputerMediaStream("/media", id, f.runtime.status().generation, 3).ok());
	const auto current = f.runtime.status().generation;
	f.hardware.on_media_stream = [&] {
		f.hardware.ReportFault(current, {ErrorCode::io_failed, "same-generation input fault", "input"});
	};
	f.hardware.media_stream_result = {ErrorCode::io_failed, "ambiguous cleanup", "recovery"};
	assert(!f.runtime.LoadComputerMediaStream("/media", id, current, 3).ok());
	assert(f.runtime.status().state == State::reboot_required);
	assert(f.runtime.status().generation == current);
	assert(f.runtime.status().active_package.package_id == id);
	const auto calls = f.hardware.media_stream_calls;
	assert(!f.runtime.LoadComputerMediaStream("/media", id, current, 3).ok());
	const auto idle_calls = f.hardware.idle_calls;
	const auto stopped = f.runtime.Stop();
	assert(stopped.code == ErrorCode::io_failed && stopped.phase == "recovery");
	assert(stopped.message == "ambiguous cleanup");
	f.hardware.ReportFault(current, {ErrorCode::io_failed, "late retired-generation fault", "input"});
	assert(f.runtime.Stop().message == "ambiguous cleanup");
	assert(f.runtime.status().error.message == "ambiguous cleanup");
	assert(f.hardware.idle_calls == idle_calls); // no replay or background cleanup
	assert(f.hardware.media_stream_calls == calls);
}

void TestStaticCompositionRequiresStopAndReportsExactSelection()
{
    Fixture f;assert(f.runtime.Start().ok());
    const std::string id(64,'a');mister::CoreCompositionRequest request;
    request.has_static_selection=true;
    auto& c=request.static_selection.composition;
    c.id=std::string(64,'e');c.package_id=id;c.base_sha256=std::string(64,'b');
    c.base_size=12;c.persona_sha256=std::string(64,'c');c.persona_size=26;
    c.control_build_id=std::string(32,'d');c.hardware_id=0xc001a001u;
    assert(f.runtime.LoadComposedCore("/base",id,request).ok());
    const auto generation=f.runtime.status().generation;
    assert(f.runtime.status().active_package.static_composition.id==c.id);
    assert(f.runtime.status().active_package.composition.id.empty());
    const auto calls=f.hardware.core_calls, admissions=f.hardware.admission_calls;
    c.hardware_id=0xc002b002u;c.expansion_id=std::string(64,'f');c.id=std::string(64,'f');
    request.static_selection.expansion_path="/partial";
    assert(f.runtime.LoadComposedCore("/base",id,request).code==ErrorCode::busy);
    assert(f.hardware.core_calls==calls && f.hardware.admission_calls==admissions);
    assert(f.runtime.status().generation==generation && f.runtime.status().active_package.static_composition.hardware_id==0xc001a001u);
    assert(f.runtime.Stop().ok());assert(f.runtime.status().active_package.static_composition.id.empty());
    request.payload_path="/linked.rbf";
    assert(f.runtime.LoadComposedCore("/base",id,request).code==ErrorCode::invalid_request);
    assert(f.hardware.core_calls==calls);request.payload_path.clear();
    assert(f.runtime.LoadComposedCore("/base",id,request).ok());
    assert(f.runtime.status().generation>generation);
    assert(f.runtime.status().active_package.static_composition.id==c.id);
    assert(f.runtime.Stop().ok());assert(f.runtime.status().active_package.static_composition.id.empty());
}

void TestCompositionUsesExistingLifecycle()
{
	Fixture f;
	assert(f.runtime.Start().ok());
	const std::string id(64, 'a');
	mister::CoreCompositionRequest request;
	request.composition.id = std::string(64, 'e');
	request.composition.package_id = id;
	assert(f.runtime.LoadComposedCore("/base", id, request).ok());
	auto status = f.runtime.status();
	assert(status.active_package.package_id == id);
	assert(status.active_package.composition.id == request.composition.id);
	const auto generation = status.generation;
	const auto calls = f.hardware.core_calls;
	f.hardware.admission_result = {ErrorCode::invalid_package, "invalid composition"};
	assert(!f.runtime.LoadComposedCore("/bad", id, request).ok());
	assert(f.runtime.status().generation == generation);
	assert(f.runtime.status().active_package.composition.id == request.composition.id);
	assert(f.hardware.core_calls == calls);
	f.hardware.admission_result = {};
	assert(f.runtime.LoadCore("/plain", id).ok());
	assert(f.runtime.status().active_package.composition.id.empty());
	assert(f.runtime.LoadComposedCore("/base", id, request).ok());
	assert(f.runtime.Stop().ok());
	assert(f.runtime.status().active_package.composition.id.empty());
}

void UseComputerPackage(mister_test::FakeHardware& hardware)
{
	hardware.core_info.descriptor.core.id = "fes.apple2";
	hardware.core_info.declared_core = "fes.apple2";
	hardware.core_info.descriptor.abi = {"fes.computer", 1, 0};
	hardware.core_info.descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true},
		{"fes.keyboard.hid", 1, 0, true}, {"fes.gamepad.ports", 1, 0, true},
		{"fes.media.apple2-floppy", 1, 0, true}, {"fes.expansion.apple2-bus", 1, 0, false}};
	hardware.supported.abis.push_back({"fes.computer", 1, 0, {{"fes.audio.pcm-s16-stereo-48k", 1, 0},
		{"fes.expansion.apple2-bus", 1, 0}, {"fes.gamepad.ports", 1, 0}, {"fes.keyboard.hid", 1, 0},
		{"fes.media.apple2-floppy", 1, 0}, {"fes.video.fixed-720p60", 1, 0}}});
	mister::MediaUnitCapability unit;
	unit.unit = 0;
	unit.interface = {"fes.media.apple2-floppy", 1, 0};
	unit.min_bytes = unit.max_bytes = 143360;
	unit.chunk_bytes = 512;
	hardware.supported.media_units = {unit};
}

void TestComputerMouseBindingAndFaultRetirement()
{
	Fixture f; UseComputerPackage(f.hardware);
	f.hardware.core_info.descriptor.interfaces.push_back({"fes.mouse.relative",1,0,true});
	f.hardware.supported.abis.back().interfaces.push_back({"fes.mouse.relative",1,0});
	Start(f); const std::string id(64,'a');
	assert(f.runtime.SendMouseRelative(id,1,1,1,0).code==ErrorCode::invalid_request);
	assert(f.runtime.LoadCore("/packages/apple2",id).ok());
	const auto generation=f.runtime.status().generation;
	assert(f.runtime.SendMouseRelative(id,generation+1,1,1,0).code==ErrorCode::invalid_request);
	assert(f.runtime.SendMouseRelative(id,generation,1,1,4).code==ErrorCode::invalid_request);
	f.hardware.on_mouse=[&]{assert(f.runtime.SendMouseRelative(id,generation,0,0,0).code==ErrorCode::busy);};
	assert(f.runtime.SendMouseRelative(id,generation,-32768,32767,3).ok());
	assert(f.hardware.mouse_snapshot==std::vector<std::int32_t>({-32768,32767,3}));
	f.hardware.mouse_result={ErrorCode::io_failed,"unconfirmed mouse","input"};
	assert(!f.runtime.SendMouseRelative(id,generation,1,1,0).ok());
	assert(WaitForState(f.runtime, State::idle));
	assert(f.runtime.status().execution==mister::Execution::none);
	assert(f.hardware.mouse_calls==2);
	assert(f.runtime.SendMouseRelative(id,generation,1,1,0).code==ErrorCode::invalid_request);
}

void TestComputerKeyboardBindingSerializationAndFaults()
{
	Fixture f;
	UseComputerPackage(f.hardware);
	Start(f);
	const std::string id(64, 'a');
	mister::KeyboardHidRows rows{};
	rows[0] = 0x0010;
	rows[8] = 0x0002;
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, 1, rows).code == ErrorCode::busy);
	assert(f.runtime.LoadCore("/packages/apple2", id).ok());
	const auto generation = f.runtime.status().generation;
	assert(f.runtime.status().active_package.observed.abi.id == "fes.computer");
	auto reserved = rows;
	reserved[0] |= 0x0001;
	auto modifier = rows;
	modifier[8] = 0x0100;
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, reserved).code == ErrorCode::invalid_request);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, modifier).code == ErrorCode::invalid_request);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation + 1, rows).code == ErrorCode::invalid_request);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, std::string(64, 'b'), generation, rows).code == ErrorCode::invalid_request);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, 0, rows).code == ErrorCode::invalid_request);
	assert(f.hardware.keyboard_hid_calls == 0);
	f.hardware.on_keyboard_hid = [&] {
		assert(f.runtime.Stop().code == ErrorCode::busy);
		assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).code == ErrorCode::busy);
		assert(f.runtime.EjectMedia(id, generation, 0).code == ErrorCode::busy);
	};
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).ok());
	assert(f.hardware.keyboard_hid_calls == 1 && f.hardware.keyboard_hid_rows == rows);
	f.hardware.on_keyboard_hid = {};
	// A keyboard that takes key events may leave some refused or undelivered:
	// the runtime takes the later steps itself, and stops when none is left.
	assert(f.hardware.keyboard_service_calls == 0);
	f.hardware.on_keyboard_hid = [&] { f.hardware.keyboard_steps_pending = 3; };
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).ok());
	f.hardware.on_keyboard_hid = {};
	for (int waited = 0; f.hardware.keyboard_steps_pending > 0 && waited < 2000; ++waited)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(f.hardware.keyboard_steps_pending == 0 && f.hardware.keyboard_service_calls == 3);
	std::this_thread::sleep_for(std::chrono::milliseconds(20));
	assert(f.hardware.keyboard_service_calls == 3);
	f.hardware.keyboard_hid_result = {ErrorCode::unsupported_interface, "inactive", "input"};
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).code == ErrorCode::unsupported_interface);
	assert(f.runtime.status().state == State::running_development);
	// A failed row exchange retires the generation like a controller fault.
	f.hardware.keyboard_hid_result = {ErrorCode::io_failed, "partial HID snapshot", "input"};
	assert(!f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).ok());
	assert(f.hardware.WaitForIdleCalls(2));
	assert(WaitForState(f.runtime, State::idle));
	assert(f.runtime.status().error.message == "partial HID snapshot");
	assert(f.runtime.status().capabilities.media_units.empty());
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).code == ErrorCode::busy);

	// Other ABIs, and computers without the keyboard, never reach hardware.
	Fixture game;
	Start(game);
	assert(game.runtime.LoadCore("/packages/pong", id).ok());
	const auto calls = game.hardware.keyboard_hid_calls;
	assert(game.runtime.SetKeyboardHid(game.runtime.status().runtime_instance, id, game.runtime.status().generation, rows).code ==
		ErrorCode::unsupported_interface);
	Fixture silent;
	UseComputerPackage(silent.hardware);
	silent.hardware.core_info.descriptor.interfaces.erase(
		silent.hardware.core_info.descriptor.interfaces.begin() + 1);
	Start(silent);
	assert(silent.runtime.LoadCore("/packages/apple2", id).ok());
	assert(silent.runtime.SetKeyboardHid(silent.runtime.status().runtime_instance, id, silent.runtime.status().generation, rows).code ==
		ErrorCode::unsupported_interface);
	assert(game.hardware.keyboard_hid_calls == calls && silent.hardware.keyboard_hid_calls == 0);
}

void TestLibraryDiskPersistenceFailureRetainsSession()
{
    Fixture f;UseComputerPackage(f.hardware);
    auto& unit=f.hardware.supported.media_units[0];unit.interface={"fes.media.atari-st-floppy",1,0};unit.min_bytes=unit.max_bytes=737280;
    for(auto& i:f.hardware.core_info.descriptor.interfaces)if(i.id=="fes.media.apple2-floppy")i.id="fes.media.atari-st-floppy";
    for(auto& i:f.hardware.supported.abis.back().interfaces)if(i.id=="fes.media.apple2-floppy")i.id="fes.media.atari-st-floppy";
    Start(f);const std::string id(64,'a');assert(f.runtime.LoadCore("/packages/st",id).ok());const auto gen=f.runtime.status().generation;
    mister::MediaDataBinding binding;binding.game_id="atari-st-desktop";binding.base_media_id=std::string(64,'b');binding.unit=0;
    auto invalid=binding;invalid.game_id="bad/name";
    assert(f.runtime.InsertLibraryMedia("/disk.st",id,gen,0,737280,"/data",invalid).code==ErrorCode::invalid_request);
    assert(f.hardware.library_media_calls==0);
    f.hardware.on_insert_media=[&]{unit.state=mister::MediaUnitState::ready;unit.persistence_mode="persistent";unit.game_id=binding.game_id;unit.base_media_id=binding.base_media_id;assert(f.runtime.Stop().code==ErrorCode::busy);};
    assert(f.runtime.InsertLibraryMedia("/disk.st",id,gen,0,737280,"/data",binding).ok());
    assert(f.runtime.status().core_data.mode=="persistent");
    f.hardware.on_flush=[&]{unit.revision=std::string(64,'c');};
    assert(f.runtime.SaveMedia(id,gen,0).ok());assert(f.hardware.restore_input_calls==1);
    assert(f.runtime.status().capabilities.media_units[0].revision==std::string(64,'c'));
    const int idle=f.hardware.idle_calls;
    f.hardware.flush_result={ErrorCode::save_failed,"disk publication failed","media_data"};
    assert(f.runtime.Stop().code==ErrorCode::save_failed);
    assert(f.runtime.status().generation==gen&&f.runtime.status().state==State::running_development);
    assert(f.runtime.status().capabilities.media_units[0].game_id==binding.game_id&&f.hardware.idle_calls==idle);
    f.hardware.eject_media_result=f.hardware.flush_result;
    assert(f.runtime.EjectMedia(id,gen,0).code==ErrorCode::save_failed);
    assert(f.runtime.status().capabilities.media_units[0].persistence_mode=="persistent");
    f.hardware.insert_media_result=f.hardware.flush_result;
    assert(f.runtime.InsertMedia("/other.st",id,gen,0,737280).code==ErrorCode::save_failed);
    assert(f.runtime.status().generation==gen&&f.hardware.idle_calls==idle);
    f.hardware.restore_input_result={ErrorCode::io_failed,"resume unconfirmed","media_data"};
    assert(f.runtime.Stop().code==ErrorCode::idle_failed);
    assert(f.runtime.status().state==State::reboot_required&&f.runtime.status().generation==gen);
    assert(f.runtime.status().capabilities.media_units[0].game_id==binding.game_id);
}

void TestComputerMediaUnitsStayLiveAndReportUnitState()
{
	Fixture f;
	UseComputerPackage(f.hardware);
	Start(f);
	const std::string id(64, 'a');
	assert(f.runtime.InsertMedia("/media/dos33.dsk", id, 1, 0, 143360).code == ErrorCode::busy);
	assert(f.runtime.status().capabilities.media_units.empty());
	assert(f.runtime.LoadCore("/packages/apple2", id).ok());
	const auto generation = f.runtime.status().generation;
	auto units = f.runtime.status().capabilities.media_units;
	assert(units.size() == 1 && units[0].unit == 0 && units[0].state == mister::MediaUnitState::empty);
	for (const auto& invalid : std::vector<std::pair<std::string, std::uint32_t>>{
		{"relative.dsk", 143360}, {"/media/dos33.dsk", 0}, {"/media/dos33.dsk", 33554433}})
		assert(f.runtime.InsertMedia(invalid.first, id, generation, 0, invalid.second).code ==
			ErrorCode::invalid_request);
	assert(f.runtime.InsertMedia("/media/dos33.dsk", id, generation, 8, 143360).code ==
		ErrorCode::invalid_request);
	assert(f.runtime.InsertMedia("/media/dos33.dsk", id, generation, 0, 143359).code ==
		ErrorCode::invalid_request);
	assert(f.runtime.InsertMedia("/media/dos33.dsk", id, generation, 1, 143360).code ==
		ErrorCode::unsupported_interface);
	assert(f.runtime.InsertMedia("/media/dos33.dsk", id, generation + 1, 0, 143360).code ==
		ErrorCode::invalid_request);
	assert(f.runtime.InsertMedia("/media/dos33.dsk", std::string(64, 'b'), generation, 0, 143360).code ==
		ErrorCode::invalid_request);
	assert(f.runtime.EjectMedia(id, generation, 1).code == ErrorCode::unsupported_interface);
	assert(f.hardware.insert_media_calls == 0 && f.hardware.eject_media_calls == 0);
	f.hardware.on_insert_media = [&] {
		assert(f.runtime.Stop().code == ErrorCode::busy);
		assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, mister::KeyboardHidRows{}).code == ErrorCode::busy);
		assert(f.runtime.InsertMedia("/media/dos33.dsk", id, generation, 0, 143360).code == ErrorCode::busy);
		f.hardware.supported.media_units[0].state = mister::MediaUnitState::ready;
	};
	assert(f.runtime.InsertMedia("/media/dos33.dsk", id, generation, 0, 143360).ok());
	assert(f.hardware.insert_media_calls == 1 && f.hardware.insert_media_unit == 0);
	assert(f.hardware.insert_media_path == "/media/dos33.dsk" && f.hardware.insert_media_size == 143360);
	assert(f.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::ready);
	// A failed transfer reports its error and leaves the generation running.
	f.hardware.on_insert_media = [&] {
		f.hardware.supported.media_units[0].state = mister::MediaUnitState::loading;
	};
	f.hardware.insert_media_result = {ErrorCode::io_failed,
		"transfer failed; media eject failed: unavailable", "input"};
	const auto failed = f.runtime.InsertMedia("/media/other.dsk", id, generation, 0, 143360);
	assert(failed.code == ErrorCode::io_failed && failed.phase == "input");
	assert(f.runtime.status().state == State::running_development);
	assert(f.runtime.status().generation == generation);
	assert(f.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::loading);
	assert(f.hardware.idle_calls == 1);
	f.hardware.on_eject_media = [&] {
		f.hardware.supported.media_units[0].state = mister::MediaUnitState::empty;
	};
	assert(f.runtime.EjectMedia(id, generation, 0).ok());
	assert(f.hardware.eject_media_calls == 1 && f.hardware.eject_media_unit == 0);
	assert(f.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::empty);
	f.hardware.eject_media_result = {ErrorCode::io_failed, "eject failed", "input"};
	assert(f.runtime.EjectMedia(id, generation, 0).code == ErrorCode::io_failed);
	assert(f.runtime.status().state == State::running_development);
	assert(f.runtime.Stop().ok());
	assert(f.runtime.status().capabilities.media_units.empty());
	assert(f.runtime.EjectMedia(id, generation, 0).code == ErrorCode::busy);

	// Media units belong only to fes.computer generations.
	Fixture game;
	game.hardware.supported.media_units = f.hardware.supported.media_units;
	Start(game);
	assert(game.runtime.LoadCore("/packages/pong", id).ok());
	assert(game.runtime.InsertMedia("/media/dos33.dsk", id, game.runtime.status().generation, 0,
		143360).code == ErrorCode::unsupported_interface);
	assert(game.hardware.insert_media_calls == 0);
}


// Nothing re-read the live display after the first confirmed present, so an
// idle Home that stopped being scanned out stayed invisible. The health
// check reprograms it through the ordinary bounded menu failure path.
void TestIdleDisplayHealthReprogramsLostMenuScanout()
{
 Fixture f;const std::string id(64,'a');
 assert(f.runtime.Start().ok());
 assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto menu=f.runtime.status().menu_display;
 assert(menu.available&&!menu.live.read);
 // A healthy re-read publishes what the display reported and nothing else.
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(f.hardware.check_idle_display_calls==1);
 auto status=f.runtime.status();
 assert(status.state==State::idle&&status.menu_display.available&&status.menu_display.live.read);
 assert(status.menu_display.generation==menu.generation);
 const auto idles=f.hardware.idle_calls;
 // A lost scanout retires the menu and reprograms idle, which republishes
 // the grant under a new generation.
 f.hardware.check_idle_display_result={ErrorCode::io_failed,"menu scanout is disabled","menu"};
 const auto lost=f.runtime.CheckIdleDisplayHealth();
 assert(!lost.ok()&&lost.message=="menu scanout is disabled");
 assert(f.hardware.idle_calls==idles+1);
 status=f.runtime.status();
 assert(status.state==State::idle&&status.menu_display.available);
 assert(status.menu_display.generation>menu.generation);
 assert(status.menu_display.error.message=="menu scanout is disabled");
 // A running core owns the display: the check is not even asked.
 f.hardware.check_idle_display_result={};
 assert(f.runtime.LoadCore("/game",id).ok());
 const auto asked=f.hardware.check_idle_display_calls;
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(f.hardware.check_idle_display_calls==asked);
 assert(f.runtime.status().state==State::running_development);
 assert(f.runtime.Stop().ok());
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(f.hardware.check_idle_display_calls==asked+1);

 // A client is drawing into the granted window between begin and commit.
 // Every other path that can reprogram drains that preparation first; this
 // one is a status request and must not wait, so it skips the tick
 // entirely rather than revoking a window mid-frame.
 const auto generation=f.runtime.status().menu_display.generation;
 std::unique_ptr<mister::MenuFrame> frame;
 assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
 const auto drawing=f.hardware.check_idle_display_calls;
 const auto idle_programs=f.hardware.idle_calls;
 f.hardware.check_idle_display_result={ErrorCode::io_failed,"menu scanout is disabled","menu"};
 const auto skipped=std::chrono::steady_clock::now();
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(std::chrono::steady_clock::now()-skipped<std::chrono::milliseconds(500));
 assert(f.hardware.check_idle_display_calls==drawing&&f.hardware.idle_calls==idle_programs);
 assert(f.runtime.status().menu_display.available&&
  f.runtime.status().menu_display.generation==generation);
 mister::MenuDisplayInfo info;
 assert(f.runtime.PresentMenuFrame(generation,*frame,&info).ok());
 frame.reset();

 // Pacing is the hardware's answer, and the runtime asks it before claiming
 // the mutation fence: a tick that would read nothing must not reach the
 // hardware or refuse a menu frame for the duration of a status request.
 f.hardware.check_idle_display_result={};
 f.hardware.idle_display_health_due=false;
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(f.hardware.check_idle_display_calls==drawing);
 assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
 frame.reset();
 f.hardware.idle_display_health_due=true;
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(f.hardware.check_idle_display_calls==drawing+1);
}

// There are two copies of the live sample: the one hardware keeps and the one
// the runtime publishes in status, which is what a client actually receives.
// Only a health check refreshes the published copy, so a present that moves
// the committed sequence has to drop the verdict there as well; otherwise the
// reply a probe reads up to a second later still says the frame it just sent
// is the one on the wire, which is a verdict about the previous frame.
void TestPublishedScanoutVerdictDropsOnAPresent()
{
 Fixture f;const std::string id(64,'a');
 assert(f.runtime.Start().ok());
 assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto generation=f.runtime.status().menu_display.generation;
 // A give-up already in force rides on the sample and must survive a present:
 // a client that stops seeing live evidence presents into the loss again.
 f.hardware.menu_status.live.recovery_abandoned=true;
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 auto published=f.runtime.status().menu_display.live;
 assert(published.read&&published.enabled&&published.recovery_abandoned);
 assert(published.scanout_frame==mister::MenuScanoutFrame::matching);

 // The present commits a new frame. The verdict no longer speaks for what is
 // on the wire, and the published copy has to say so, not the hardware copy
 // alone.
 std::unique_ptr<mister::MenuFrame> frame;mister::MenuDisplayInfo info;
 assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
 assert(f.runtime.PresentMenuFrame(generation,*frame,&info).ok());
 frame.reset();
 assert(f.hardware.menu_display().live.scanout_frame==mister::MenuScanoutFrame::unknown);
 published=f.runtime.status().menu_display.live;
 assert(published.scanout_frame==mister::MenuScanoutFrame::unknown);
 // Only the verdict moved.
 assert(published.read&&published.enabled&&published.recovery_abandoned);
 assert(f.runtime.status().menu_display.displayed_sequence==info.displayed_sequence);

 // The next check measures the frame that is now committed and says so again.
 assert(f.runtime.CheckIdleDisplayHealth().ok());
 assert(f.runtime.status().menu_display.live.scanout_frame==mister::MenuScanoutFrame::matching);
}

void TestMenuGenerationAndPreparationFencing()
{
 Fixture f;const std::string id(64,'a');
 assert(f.runtime.Start().ok());assert(!f.runtime.status().menu_display.available);
 assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto menu=f.runtime.status().menu_display;
 assert(menu.available&&menu.generation!=0&&f.runtime.status().generation==0);
 std::unique_ptr<mister::MenuFrame> frame;
 assert(!f.runtime.BeginMenuFrame(0,&frame).ok());
 assert(f.runtime.BeginMenuFrame(menu.generation,&frame).ok());assert(frame->preparation()==1);
 std::unique_ptr<mister::MenuFrame> second;
 assert(f.runtime.BeginMenuFrame(menu.generation,&second).code==ErrorCode::busy);
 mister::MenuDisplayInfo info;
 assert(f.hardware.menu_present_slots.empty());
 assert(f.runtime.PresentMenuFrame(menu.generation,*frame,&info).ok());assert(f.hardware.menu_present_calls==1);
 // Every preparation counts, presented or abandoned.
 frame.reset();assert(f.runtime.BeginMenuFrame(menu.generation,&frame).ok());assert(frame->preparation()==2);
 frame.reset();assert(f.runtime.BeginMenuFrame(menu.generation,&frame).ok());assert(frame->preparation()==3);
 f.hardware.admission_result={ErrorCode::invalid_package,"bad package"};
 frame.reset();assert(!f.runtime.LoadCore("/game",id).ok());assert(f.runtime.status().menu_display.generation==menu.generation);
 assert(f.runtime.BeginMenuFrame(menu.generation,&frame).ok());
 // The client draws into the window until it commits: a launch waits out the
 // preparation for its bound, then revokes the window and proceeds.
 const auto launch_start=std::chrono::steady_clock::now();
 f.hardware.admission_result={};assert(f.runtime.LoadCore("/game",id).ok());
 assert(std::chrono::steady_clock::now()-launch_start>=std::chrono::milliseconds(1900));
 assert(!f.runtime.status().menu_display.available);
 assert(!f.runtime.PresentMenuFrame(menu.generation,*frame,&info).ok());assert(f.hardware.menu_present_calls==1);
 assert(f.runtime.Stop().ok());const auto fresh=f.runtime.status().menu_display;
 assert(fresh.available&&fresh.generation>menu.generation);
 assert(!f.runtime.PresentMenuFrame(fresh.generation,*frame,&info).ok());
 // A new generation counts its preparations from 1 again.
 frame.reset();assert(f.runtime.BeginMenuFrame(fresh.generation,&frame).ok());assert(frame->preparation()==1);
 assert(f.runtime.ConfigureMenuPackage("relative",id).code==ErrorCode::invalid_request);
}

// A live monitor asks for one picture after another. The launcher's frames take
// their turn between them: refused frames keep it from ever counting as ready.
void TestMenuFramesTakeTurnsWithCaptures()
{
 Fixture f;const std::string id(64,'a');assert(f.runtime.Start().ok());assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto generation=f.runtime.status().menu_display.generation;
 std::atomic<unsigned> captures{0};std::atomic<bool> reading{false};
 f.hardware.capture_menu_frame=[&](mister::CapturedFrame* frame)->mister::Error {
  assert(!reading.exchange(true));
  std::this_thread::sleep_for(std::chrono::milliseconds(20));
  frame->source="menu";++captures;reading.store(false);return {};
 };
 // A present or a lifecycle change never meets a capture that is reading.
 f.hardware.on_menu_present=[&]{assert(!reading.load());};
 std::atomic<bool> closed{false};std::vector<std::thread> viewers;
 for(int i=0;i<2;++i)viewers.emplace_back([&]{
  mister::CapturedFrame shown;
  while(!closed.load())(void)f.runtime.CaptureFrame(mister::FrameCaptureSource::auto_select,&shown);
 });
 while(!captures.load())std::this_thread::sleep_for(std::chrono::milliseconds(1));
 std::unique_ptr<mister::MenuFrame> frame;mister::MenuDisplayInfo info;
 for(int i=0;i<20;++i) {
  int fd=-1;bool blitter=false;std::uint16_t minor=0;
  assert(f.runtime.ShareMenuWindow(generation,&fd,&blitter,&minor).ok());close(fd);
  assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
  // The picture on screen is captured while the client draws the next one.
  const unsigned before=captures.load();
  for(int waited=0;captures.load()<before+2&&waited<1000;++waited)std::this_thread::sleep_for(std::chrono::milliseconds(1));
  assert(captures.load()>=before+2);
  assert(f.runtime.PresentMenuFrame(generation,*frame,&info).ok());frame.reset();
  assert(f.runtime.CheckIdleDisplayHealth().ok());
 }
 assert(f.runtime.Stop().ok()&&!f.runtime.status().menu_display.error.message.size());
 closed.store(true);for(auto& viewer:viewers)viewer.join();

 // A frame that arrives during a health read waits for it as well.
 const auto fresh=f.runtime.status().menu_display.generation;
 std::atomic<bool> read{false};
 f.hardware.on_check_idle_display=[&]{read.store(true);std::this_thread::sleep_for(std::chrono::milliseconds(50));};
 std::thread health([&]{assert(f.runtime.CheckIdleDisplayHealth().ok());});
 while(!read.load())std::this_thread::sleep_for(std::chrono::milliseconds(1));
 assert(f.runtime.BeginMenuFrame(fresh,&frame).ok());health.join();
}

void TestMenuIdleStopAndPreMutationFailurePreserveFences()
{
 Fixture f;const std::string id(64,'a');assert(f.runtime.Start().ok());assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto generation=f.runtime.status().menu_display.generation;
 f.hardware.core_result={{ErrorCode::invalid_package,"recheck failed"},false,""};
 assert(!f.runtime.LoadCore("/game",id).ok());assert(f.runtime.status().menu_display.generation==generation);
 // Stop waits out the outstanding preparation for its bound, then revokes it.
 std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
 assert(f.runtime.Stop().ok());assert(f.runtime.status().menu_display.generation>generation);
 mister::MenuDisplayInfo info;assert(!f.runtime.PresentMenuFrame(generation,*frame,&info).ok());frame.reset();
 const auto fresh=f.runtime.status().menu_display.generation;assert(f.runtime.BeginMenuFrame(fresh,&frame).ok());
 f.hardware.on_menu_present=[&]{assert(f.runtime.Stop().code==ErrorCode::busy);assert(f.runtime.ConfigureMenuPackage("/menu",id).code==ErrorCode::busy);};
 assert(f.runtime.PresentMenuFrame(fresh,*frame,&info).ok());
}

void TestMenuPresentationFailureUsesIdleRecovery()
{
 Fixture f;const std::string id(64,'a');assert(f.runtime.Start().ok());
 assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 auto generation=f.runtime.status().menu_display.generation;
 std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
 f.hardware.menu_present_result={ErrorCode::io_failed,"display timeout"};
 f.hardware.idle_result={{ErrorCode::io_failed,"containment failed"},true,""};
 mister::MenuDisplayInfo info;assert(!f.runtime.PresentMenuFrame(generation,*frame,&info).ok());
 assert(f.runtime.status().state==State::reboot_required);
 assert(!f.runtime.status().menu_display.available);
 assert(!f.runtime.BeginMenuFrame(generation,&frame).ok());
}

// A recovered presentation has its own error lifetime. It must not become a
// permanent lifecycle fault, or erase a different launch failure on redraw.
void TestRecoveredMenuFrameErrorClearsOnlyAfterConfirmedRedraw()
{
 for(const bool prior_launch_error : {false,true}) {
  Fixture f;const std::string id(64,'a');assert(f.runtime.Start().ok());
  assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
  if(prior_launch_error) {
   f.hardware.core_result={{ErrorCode::io_failed,"earlier core refusal","load"},false,""};
   assert(!f.runtime.LoadCore("/game",id).ok());
  }
  const auto prior=f.runtime.status().error;
  const auto generation=f.runtime.status().menu_display.generation;
  std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
  f.hardware.menu_present_result={ErrorCode::io_failed,"DE25 HDMI is not ready","menu"};
  mister::MenuDisplayInfo info;
  const auto failed=f.runtime.PresentMenuFrame(generation,*frame,&info);
  assert(failed.code==ErrorCode::io_failed&&failed.message=="DE25 HDMI is not ready");
  const auto recovered=f.runtime.status();
  assert(recovered.state==State::idle&&recovered.menu_display.available);
  assert(recovered.menu_display.generation>generation);
  assert(recovered.error.code==prior.code&&recovered.error.message==prior.message);
  assert(recovered.menu_display.error.message==failed.message);
  // Opening the new generation is insufficient to acknowledge a redraw.
  frame.reset();assert(f.runtime.BeginMenuFrame(recovered.menu_display.generation,&frame).ok());
  assert(f.runtime.status().menu_display.error.message==failed.message);
  f.hardware.menu_present_result={};
  assert(f.runtime.PresentMenuFrame(recovered.menu_display.generation,*frame,&info).ok());
  const auto redrawn=f.runtime.status();
  assert(info.displayed_sequence>0&&redrawn.menu_display.error.ok());
  assert(redrawn.error.code==prior.code&&redrawn.error.message==prior.message);
 }
}

void TestMenuFrameRecoveryRequiresHealthyAvailableMenu()
{
 for(const bool stale_menu_fault : {false,true}) {
  Fixture f;const std::string id(64,'a');assert(f.runtime.Start().ok());
  assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
  const auto generation=f.runtime.status().menu_display.generation;
  std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
  f.hardware.menu_present_result={ErrorCode::io_failed,"presentation refused","menu"};
  f.hardware.on_menu_present=[&] {
   if(stale_menu_fault)f.hardware.menu_status.error={ErrorCode::io_failed,"cleanup display fault","menu"};
   else f.hardware.menu_configured=false;
  };
  mister::MenuDisplayInfo info;assert(!f.runtime.PresentMenuFrame(generation,*frame,&info).ok());
  assert(f.runtime.status().error.message=="presentation refused");
  assert(stale_menu_fault?!f.runtime.status().menu_display.error.ok():!f.runtime.status().menu_display.available);
 }
}

void TestMenuFrameYieldsToCoreDataAndLaunch()
{
 for (const bool inspect_data : {true, false}) {
  Fixture f; const std::string id(64, 'a');
  assert(f.runtime.Start().ok());
  assert(f.runtime.ConfigureMenuPackage("/menu", id).ok());
  const auto generation = f.runtime.status().menu_display.generation;
  std::unique_ptr<mister::MenuFrame> frame;
  assert(f.runtime.BeginMenuFrame(generation, &frame).ok());
  std::mutex mutex; std::condition_variable condition;
  bool presenting = false; bool release = false;
  bool mutation_started = false; bool mutation_finished = false;
  f.hardware.on_menu_present = [&] {
   std::unique_lock<std::mutex> lock(mutex);
   presenting = true; condition.notify_all();
   condition.wait(lock, [&] { return release; });
  };
  mister::MenuDisplayInfo info;
  std::thread frame_thread([&] {
   assert(f.runtime.PresentMenuFrame(generation, *frame, &info).ok());
  });
  {
   std::unique_lock<std::mutex> lock(mutex);
   assert(condition.wait_for(lock, std::chrono::seconds(2), [&] { return presenting; }));
  }
  mister::Error mutation_error;
  std::thread mutation_thread([&] {
   {
    std::lock_guard<std::mutex> lock(mutex);
    mutation_started = true;
   }
   condition.notify_all();
   if (inspect_data) {
    mister::CoreData data;
    mutation_error = f.runtime.InspectCoreData("/game", id, "/data", "", &data);
   } else {
    mutation_error = f.runtime.LoadCore("/game", id);
   }
   {
    std::lock_guard<std::mutex> lock(mutex);
    mutation_finished = true;
   }
   condition.notify_all();
  });
  {
   std::unique_lock<std::mutex> lock(mutex);
   assert(condition.wait_for(lock, std::chrono::seconds(2), [&] { return mutation_started; }));
  }
  std::this_thread::sleep_for(std::chrono::milliseconds(100));
  {
   std::lock_guard<std::mutex> lock(mutex);
   assert(!mutation_finished);
   release = true;
  }
  condition.notify_all();
  frame_thread.join(); mutation_thread.join();
  if (inspect_data) assert(mutation_error.code == ErrorCode::unsupported_interface);
  else assert(mutation_error.ok());
  assert(f.runtime.status().state == (inspect_data ? State::idle : State::running_development));
  assert(f.runtime.Stop().ok());
  assert(f.runtime.status().menu_display.available);
 }
}

void TestMenuFrameWaitIsBounded()
{
 Fixture f; const std::string id(64, 'a');
 assert(f.runtime.Start().ok());
 assert(f.runtime.ConfigureMenuPackage("/menu", id).ok());
 const auto generation = f.runtime.status().menu_display.generation;
 std::unique_ptr<mister::MenuFrame> frame;
 assert(f.runtime.BeginMenuFrame(generation, &frame).ok());
 f.hardware.on_menu_present = [&] {
  const auto start = std::chrono::steady_clock::now();
  const auto result = f.runtime.LoadCore("/game", id);
  const auto elapsed = std::chrono::steady_clock::now() - start;
  assert(result.code == ErrorCode::busy);
  assert(elapsed >= std::chrono::milliseconds(1900));
  assert(elapsed < std::chrono::seconds(4));
 };
 mister::MenuDisplayInfo info;
 assert(f.runtime.PresentMenuFrame(generation, *frame, &info).ok());
 assert(f.runtime.status().state == State::idle);
 assert(f.runtime.LoadCore("/game", id).ok());
 assert(f.runtime.Stop().ok());
}

void PrepareMenuFrame(mister::Runtime& runtime, std::uint64_t generation,
	std::unique_ptr<mister::MenuFrame>* frame)
{
	assert(runtime.BeginMenuFrame(generation, frame).ok());
}

void TestMenuFrameYieldsToLifecycleOps()
{
	const std::string id(64, 'a');
	enum class Op { stop, develop, recover, configure };
	for (const Op op : {Op::stop, Op::develop, Op::recover, Op::configure}) {
		Fixture f;
		assert(f.runtime.Start().ok());
		assert(f.runtime.ConfigureMenuPackage("/menu", id).ok());
		const auto generation = f.runtime.status().menu_display.generation;
		const auto idle_before = f.hardware.idle_calls;
		std::unique_ptr<mister::MenuFrame> frame;
		PrepareMenuFrame(f.runtime, generation, &frame);
		std::mutex mutex;
		std::condition_variable condition;
		bool presenting = false, release = false, mutation_started = false;
		bool mutation_finished = false, begin_rejected = false;
		f.hardware.on_menu_present = [&] {
			std::unique_lock<std::mutex> lock(mutex);
			presenting = true;
			condition.notify_all();
			assert(condition.wait_for(lock, std::chrono::seconds(2), [&] { return mutation_started; }));
			lock.unlock();
			std::unique_ptr<mister::MenuFrame> rejected;
			const bool rejected_begin = !f.runtime.BeginMenuFrame(generation, &rejected).ok();
			lock.lock();
			begin_rejected = rejected_begin;
			if (op == Op::stop) assert(f.hardware.idle_calls == idle_before);
			if (op == Op::develop) assert(f.hardware.development_calls == 0);
			condition.notify_all();
			condition.wait(lock, [&] { return release; });
		};
		mister::MenuDisplayInfo info;
		std::thread frame_thread([&] {
			assert(f.runtime.PresentMenuFrame(generation, *frame, &info).ok());
		});
		{
			std::unique_lock<std::mutex> lock(mutex);
			assert(condition.wait_for(lock, std::chrono::seconds(2), [&] { return presenting; }));
		}
		mister::Error mutation_error;
		const auto started = std::chrono::steady_clock::now();
		std::thread mutation_thread([&] {
			{
				std::lock_guard<std::mutex> lock(mutex);
				mutation_started = true;
			}
			condition.notify_all();
			if (op == Op::stop) mutation_error = f.runtime.Stop();
			else if (op == Op::develop) mutation_error = f.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf");
			else if (op == Op::recover) mutation_error = f.runtime.RecoverIdle();
			else mutation_error = f.runtime.ConfigureMenuPackage("/menu", id);
			{
				std::lock_guard<std::mutex> lock(mutex);
				mutation_finished = true;
			}
			condition.notify_all();
		});
		{
			std::unique_lock<std::mutex> lock(mutex);
			assert(condition.wait_for(lock, std::chrono::seconds(2), [&] { return begin_rejected; }));
			assert(!mutation_finished);
			release = true;
		}
		condition.notify_all();
		frame_thread.join();
		mutation_thread.join();
		const auto elapsed = std::chrono::steady_clock::now() - started;
		assert(mutation_error.ok());
		assert(begin_rejected);
		assert(elapsed < std::chrono::milliseconds(1900));
		if (op == Op::stop) {
			assert(f.runtime.status().menu_display.available);
			assert(f.runtime.status().menu_display.generation > generation);
			assert(f.hardware.idle_calls == idle_before + 1);
		} else if (op == Op::develop) {
			assert(f.runtime.status().state == State::running_development);
			assert(!f.runtime.status().menu_display.available);
			assert(f.hardware.development_calls == 1);
			assert(f.runtime.Stop().ok());
		} else if (op == Op::recover) {
			assert(f.runtime.status().state == State::idle);
			assert(f.runtime.status().menu_display.generation == generation);
			assert(f.hardware.idle_calls == idle_before);
		} else {
			assert(f.runtime.status().menu_display.available);
			assert(f.runtime.status().menu_display.generation > generation);
		}
	}
}

void TestMenuLifecycleWaitIsBounded()
{
	const std::string id(64, 'a');
	for (int kind = 0; kind < 4; ++kind) {
		Fixture f;
		assert(f.runtime.Start().ok());
		assert(f.runtime.ConfigureMenuPackage("/menu", id).ok());
		const auto generation = f.runtime.status().menu_display.generation;
		const auto idle_before = f.hardware.idle_calls;
		std::unique_ptr<mister::MenuFrame> frame;
		PrepareMenuFrame(f.runtime, generation, &frame);
		f.hardware.on_menu_present = [&] {
			const auto start = std::chrono::steady_clock::now();
			mister::Error result;
			if (kind == 0) result = f.runtime.Stop();
			else if (kind == 1) result = f.runtime.LoadContainedDevelopmentRBF("/cores/dev.rbf");
			else if (kind == 2) result = f.runtime.RecoverIdle();
			else result = f.runtime.ConfigureMenuPackage("/menu", id);
			const auto elapsed = std::chrono::steady_clock::now() - start;
			assert(result.code == ErrorCode::busy);
			assert(elapsed >= std::chrono::milliseconds(1900));
			assert(elapsed < std::chrono::seconds(4));
		};
		mister::MenuDisplayInfo info;
		assert(f.runtime.PresentMenuFrame(generation, *frame, &info).ok());
		assert(f.runtime.status().state == State::idle);
		assert(f.runtime.status().menu_display.generation == generation);
		assert(f.hardware.idle_calls == idle_before);
		assert(f.hardware.development_calls == 0);
	}
}

void TestStaleMenuErrorIsNotPromotedOntoIdleStatus()
{
	Fixture f;
	const std::string id(64, 'a');
	assert(f.runtime.Start().ok());
	assert(f.runtime.ConfigureMenuPackage("/menu", id).ok());
	assert(f.runtime.LoadCore("/game", id).ok());
	f.hardware.menu_status.error = {ErrorCode::io_failed, "stale menu map", "menu_window"};
	f.hardware.menu_configured = true;
	assert(f.runtime.Stop().ok());
	assert(f.runtime.status().error.ok());
	assert(f.runtime.status().state == State::idle);
	assert(f.runtime.status().menu_display.available);
	assert(f.runtime.status().menu_display.error.code == ErrorCode::io_failed);
	assert(f.runtime.status().menu_display.error.phase == "menu_window");
	assert(f.runtime.status().menu_display.error.message == "stale menu map");
}

void StartSessionDisplayFixture(Fixture& f,const std::string& id)
{
 f.hardware.core_info.descriptor.abi={"fes.simple-computer",1,0};
 f.hardware.core_info.descriptor.interfaces={
  {"fes.keyboard",1,0,true},{"fes.video.fixed-720p60",1,0,true},
  {"fes.media.blob",1,0,true},{"fes.memory.hps-ddr",1,0,true},
  {"fes.video.session-display",1,0,true},{"fes.fabric.video.display-plane",1,0,true}};
 f.hardware.supported.abis={{"fes.simple-computer",1,0,{
  {"fes.keyboard",1,0},{"fes.video.fixed-720p60",1,0},
  {"fes.media.blob",1,0},{"fes.memory.hps-ddr",1,0},{"fes.video.session-display",1,0},
  {"fes.fabric.video.display-plane",1,0}}}};
 assert(f.runtime.Start().ok());assert(f.runtime.LoadCore("/zx81",id).ok());
}

void StartComputerSessionDisplayFixture(Fixture& f, const std::string& id)
{
	f.hardware.core_info.descriptor.core.id = "fes.zx81";
	f.hardware.core_info.declared_core = "fes.zx81";
	f.hardware.core_info.descriptor.abi = {"fes.computer", 1, 0};
	f.hardware.core_info.descriptor.interfaces = {
		{"fes.keyboard.hid", 1, 0, true}, {"fes.video.fixed-720p60", 1, 0, true},
		{"fes.media.zx81-tape", 1, 0, true}, {"fes.memory.hps-ddr", 1, 0, true},
		{"fes.video.session-display", 1, 0, true}, {"fes.fabric.video.display-plane", 1, 0, true}};
	f.hardware.supported.abis.push_back({"fes.computer", 1, 0, {
		{"fes.keyboard.hid", 1, 0}, {"fes.video.fixed-720p60", 1, 0},
		{"fes.media.zx81-tape", 1, 0}, {"fes.memory.hps-ddr", 1, 0},
		{"fes.video.session-display", 1, 0}, {"fes.fabric.video.display-plane", 1, 0}}});
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/zx81", id).ok());
}

void TestComputerSessionDisplayPresentsFramesAndRestoresVideo()
{
	Fixture f;
	const std::string id(64, 'a');
	StartComputerSessionDisplayFixture(f, id);
	const auto loaded = f.runtime.status();
	const auto generation = loaded.generation;
	assert(loaded.state == State::running_development);
	assert(loaded.menu_display.session && !loaded.menu_display.available);
	assert(loaded.menu_display.generation == 0);
	assert(loaded.menu_display.package_id == id);
	assert(loaded.menu_display.core_generation == generation);
	mister::KeyboardHidRows rows{};
	rows[2] = 1;
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).ok());
	assert(f.hardware.keyboard_hid_calls == 1);
	const auto idle_before = f.hardware.idle_calls;
	const auto core_before = f.hardware.core_calls;
	assert(f.runtime.SetSessionDisplay(id, generation,true,true).ok());
	const auto opened = f.runtime.status().menu_display;
	assert(opened.available && opened.session && opened.generation != 0);
	assert(opened.package_id == id && opened.core_generation == generation);
	assert(f.runtime.status().generation == generation);
	assert(f.hardware.idle_calls == idle_before && f.hardware.core_calls == core_before);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).ok());
	assert(f.hardware.keyboard_hid_calls == 1);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, {}).ok());
	assert(f.hardware.keyboard_hid_calls == 2);
	std::unique_ptr<mister::MenuFrame> frame;
	PrepareMenuFrame(f.runtime, opened.generation, &frame);
	mister::MenuDisplayInfo info;
	assert(f.runtime.PresentMenuFrame(opened.generation, *frame, &info).ok());
	assert(f.hardware.menu_present_calls == 1);
	// The HDMI rate reaches the hardware mid-session and disturbs nothing.
	assert(f.runtime.SetDisplayRefresh(50).ok());
	assert(f.runtime.SetDisplayRefresh(70).code == ErrorCode::invalid_request);
	assert(f.hardware.display_refreshes == std::vector<std::uint32_t>({50}));
	mister::DisplayEdid edid;
	f.hardware.display_edid.result = mister::DisplayEdid::Result::none;
	assert(f.runtime.ReadDisplayEdid(&edid).ok() && edid.result == mister::DisplayEdid::Result::none);
	f.hardware.display_edid_result = {ErrorCode::unsupported_interface, "not now", "menu"};
	assert(f.runtime.ReadDisplayEdid(&edid).code == ErrorCode::unsupported_interface);
	f.hardware.display_refresh_result = {ErrorCode::unsupported_interface, "60 Hz only", "menu"};
	assert(f.runtime.SetDisplayRefresh(50).code == ErrorCode::unsupported_interface);
	assert(f.runtime.status().state == State::running_development);
	assert(f.runtime.status().menu_display.generation == opened.generation);
	assert(f.runtime.SetSessionDisplay(id, generation,false,false).ok());
	const auto closed = f.runtime.status();
	assert(closed.state == State::running_development && closed.generation == generation);
	assert(closed.menu_display.session && !closed.menu_display.available);
	assert(closed.menu_display.generation == 0);
	assert(f.hardware.idle_calls == idle_before && f.hardware.core_calls == core_before);
	assert(!f.runtime.PresentMenuFrame(opened.generation, *frame, &info).ok());
	assert(f.hardware.menu_present_calls == 1);
	assert(f.runtime.SetKeyboardHid(f.runtime.status().runtime_instance, id, generation, rows).ok());
	assert(f.hardware.keyboard_hid_calls == 3);
	// Launcher focus releases the held keys. The releases the core had no
	// room for go on by themselves.
	const int steps = f.hardware.keyboard_service_calls;
	f.hardware.on_session_display = [&] { f.hardware.keyboard_steps_pending = 3; };
	assert(f.runtime.SetSessionDisplay(id, generation, true, true).ok());
	f.hardware.on_session_display = {};
	for (int waited = 0; f.hardware.keyboard_steps_pending > 0 && waited < 2000; ++waited)
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	assert(f.hardware.keyboard_steps_pending == 0 && f.hardware.keyboard_service_calls == steps + 3);
}

void TestFesCoreOverlaySessionDisplay()
{
	{
		Fixture f;
		const std::string id(64, 'a');
		f.hardware.core_info.descriptor.abi = {"fes.core", 2, 0};
		f.hardware.core_info.descriptor.interfaces = {
			{"fes.video.scanout", 1, 0, true},
			{"fes.video.overlay", 1, 0, true},
			{"fes.fabric.video.display-plane", 1, 0, true},
		};
		f.hardware.supported.abis = {{"fes.core", 2, 0, {
			{"fes.video.scanout", 1, 0},
			{"fes.video.overlay", 1, 0},
			{"fes.fabric.video.display-plane", 1, 0},
		}}};
		assert(f.runtime.Start().ok());
		assert(f.runtime.LoadCore("/pilot", id).ok());
		const auto gen = f.runtime.status().generation;
		assert(f.runtime.SetSessionDisplay(id, gen, true, true).ok());
		assert(f.runtime.status().menu_display.available);
		assert(f.runtime.SetSessionDisplay(id, gen, false, false).ok());
		assert(!f.runtime.status().menu_display.available);
	}
	{
		Fixture f;
		const std::string id(64, 'b');
		f.hardware.core_info.descriptor.abi = {"fes.core", 2, 0};
		f.hardware.core_info.descriptor.interfaces = {
			{"fes.video.scanout", 1, 0, true},
		};
		f.hardware.supported.abis = {{"fes.core", 2, 0, {
			{"fes.video.scanout", 1, 0},
		}}};
		assert(f.runtime.Start().ok());
		assert(f.runtime.LoadCore("/pilot-no-overlay", id).ok());
		const auto gen = f.runtime.status().generation;
		assert(f.runtime.SetSessionDisplay(id, gen, true, true).code == ErrorCode::unsupported_interface);
	}
}

#if defined(__linux__)
void TestCoreNativeFrame()
{
	using mister::FrameCaptureSource;
	Fixture f;
	auto& desc = f.hardware.core_info.descriptor;
	desc.abi = {"fes.core", 2, 0};
	desc.target.platform = "de25_nano";
	desc.target.programming_profile = "de25-core-v2";
	desc.interfaces = {
		{"fes.video.scanout", 1, 0, true}, {"fes.video.overlay", 1, 0, true},
		{"fes.fabric.video.display-plane", 1, 0, true}, {"fes.fabric.de25-scanout", 1, 3, true},
		{"fes.memory.hps-ddr", 1, 0, true}, {"fes.fabric.de25-hps-window", 1, 0, true},
	};
	f.hardware.supported.abis = {{"fes.core", 2, 0, {
		{"fes.video.scanout", 1, 0}, {"fes.video.overlay", 1, 0},
		{"fes.fabric.video.display-plane", 1, 0}, {"fes.fabric.de25-scanout", 1, 3},
		{"fes.memory.hps-ddr", 1, 0}, {"fes.fabric.de25-hps-window", 1, 0},
	}}};
	const int fd = memfd_create("runtime-core-window", MFD_CLOEXEC);
	assert(fd >= 0 && ftruncate(fd, 0x01020000) == 0);
	f.hardware.duplicate_native_capture_window = [&](int* out) {
		*out = fcntl(fd, F_DUPFD_CLOEXEC, 0);
		assert(*out >= 0);
		return mister::Error{};
	};
	assert(f.runtime.Start().ok());
	assert(f.runtime.LoadCore("/core", std::string(64, 'c')).ok());
	mister::CapturedFrame frame;
	assert(f.runtime.CaptureFrame(FrameCaptureSource::raw, &frame).code == ErrorCode::unsupported_target);
	assert(f.runtime.Stop().ok());
	desc.interfaces.push_back({"fes.capture.de25-native", 1, 0, false});
	assert(f.runtime.LoadCore("/core", std::string(64, 'd')).ok());
	assert(f.runtime.CaptureFrame(FrameCaptureSource::display, &frame).code == ErrorCode::unsupported_target);
	assert(f.runtime.CaptureFrame(FrameCaptureSource::raw, &frame).code == ErrorCode::busy);
	// A slot commits after its pixels. The newest slot wins across wrap.
	auto put = [fd](off_t at, std::uint32_t value) {
		assert(pwrite(fd, &value, 4, at) == 4);
	};
	const off_t base = 0xa00000, slot = 0x200000, trailer = slot - 64;
	for (int i = 0; i < 3; ++i) {
		const auto at = base + slot*i + trailer;
		put(at+4, 0x00020002);
		put(at+16, 0x36355646);
		put(at, 0);
	}
	put(base+trailer, 0xffffffffu);
	put(base+slot, 0x07e0f800u);
	put(base+slot+1600, 0xffff001fu);
	put(base+slot+trailer, 1);
	// Ignore an in-progress third slot, then an impossible geometry.
	for (auto source : {FrameCaptureSource::raw, FrameCaptureSource::auto_select}) {
		assert(f.runtime.CaptureFrame(source, &frame).ok());
		assert(frame.source == "raw" && frame.capture_format == "fv56");
		assert(frame.sequence == 1 && frame.monotonic_ns > 0);
		assert(frame.width == 2 && frame.height == 2 && frame.stride == 6);
		assert(frame.rgb24 == std::string("\xff\0\0\0\xff\0\0\0\xff\xff\xff\xff", 12));
		put(base+2*slot+trailer+4, 0xffff0002);
		put(base+2*slot+trailer, 2);
	}
	assert(!f.runtime.status().menu_display.available);
	assert(f.runtime.Stop().ok());
	assert(f.runtime.CaptureFrame(FrameCaptureSource::raw, &frame).code == ErrorCode::unsupported_target);
	assert(frame.rgb24.empty());
	close(fd);
}
#endif

void TestSessionDisplayBindingsFocusAndFrameRevocation()
{
 Fixture f;const std::string id(64,'a');StartSessionDisplayFixture(f,id);
 const auto active=f.runtime.status();const auto core_generation=active.generation;
 assert(active.menu_display.session&&!active.menu_display.available);
 assert(active.menu_display.package_id==id&&active.menu_display.core_generation==core_generation);
 assert(active.menu_display.generation==0);
 assert(f.runtime.SetSessionDisplay(id,0,true,true).code==ErrorCode::invalid_request);
 assert(f.runtime.SetSessionDisplay(id,core_generation+1,true,true).code==ErrorCode::invalid_request);
 assert(f.runtime.SetSessionDisplay(std::string(64,'b'),core_generation,true,true).code==ErrorCode::invalid_request);
 assert(f.hardware.session_display_calls==0);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==1);
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,true).ok());
 const auto opened=f.runtime.status().menu_display;
 assert(opened.available&&opened.generation&&opened.core_generation==core_generation);
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,true).ok());
 assert(f.runtime.status().menu_display.generation==opened.generation&&f.hardware.session_display_calls==1);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==1);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, (std::uint64_t(1)<<40)-1).ok()&&f.hardware.keyboard_calls==2);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, std::uint64_t(1)<<40).code==ErrorCode::invalid_request);
 std::unique_ptr<mister::MenuFrame> old;PrepareMenuFrame(f.runtime,opened.generation,&old);
 assert(f.runtime.SetSessionDisplay(id,core_generation,false,false).ok());
 assert(!f.runtime.status().menu_display.available&&f.runtime.status().menu_display.generation==0);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==3);
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,true).ok());
 const auto fresh=f.runtime.status().menu_display.generation;assert(fresh>opened.generation);
 std::unique_ptr<mister::MenuFrame> frame;PrepareMenuFrame(f.runtime,fresh,&frame);
 mister::MenuDisplayInfo info;
 assert(!f.runtime.PresentMenuFrame(opened.generation,*old,&info).ok());
 assert(!f.runtime.PresentMenuFrame(fresh,*old,&info).ok());
 assert(f.hardware.menu_present_calls==0);
 f.hardware.on_menu_present=[&] {
  assert(f.runtime.ReplaceLiveComputerMedia("/next.p",id,core_generation).code==ErrorCode::busy);
  assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).code==ErrorCode::busy);
 };
 assert(f.runtime.PresentMenuFrame(fresh,*frame,&info).ok());
 assert(f.runtime.ReplaceLiveComputerMedia("/next.p",id,core_generation).ok());
 assert(f.runtime.ClearComputerMedia(id,core_generation).ok());
 assert(f.runtime.status().generation==core_generation&&f.hardware.core_calls==1&&f.hardware.idle_calls==1);
 frame.reset();PrepareMenuFrame(f.runtime,fresh,&frame);
 assert(f.runtime.LoadCore("/replacement",id).ok());
 assert(!f.runtime.PresentMenuFrame(fresh,*frame,&info).ok());
 const auto replacement=f.runtime.status().generation;assert(replacement>core_generation);
	assert(!f.runtime.SetComputerKeyboard(active.runtime_instance, id, core_generation, 0).ok());
 assert(!f.runtime.SetSessionDisplay(id,core_generation,true,true).ok());
 assert(f.runtime.SetSessionDisplay(id,replacement,true,true).ok());
 std::unique_ptr<mister::MenuFrame> next;PrepareMenuFrame(f.runtime,f.runtime.status().menu_display.generation,&next);
 assert(f.runtime.Stop().ok());
 assert(!f.runtime.PresentMenuFrame(fresh,*next,&info).ok());
}

void TestMatrixKeyboardRejectsPreviousRuntimeInstance()
{
 Fixture first; Fixture second; const std::string id(64,'a');
 StartSessionDisplayFixture(first,id); StartSessionDisplayFixture(second,id);
	// Every new Runtime reaches active only after its own successful idle load.
	assert(first.hardware.idle_calls==1 && second.hardware.idle_calls==1);
 const auto a=first.runtime.status(); const auto b=second.runtime.status();
 assert(!a.runtime_instance.empty() && !b.runtime_instance.empty());
 assert(a.runtime_instance != b.runtime_instance && a.generation == b.generation);
 assert(!second.runtime.SetComputerKeyboard(a.runtime_instance,id,a.generation,0).ok());
	assert(second.runtime.SetKeyboardHid(a.runtime_instance,id,a.generation,{}).code==ErrorCode::invalid_request);
 assert(second.hardware.keyboard_calls==0);
 assert(second.runtime.SetComputerKeyboard(b.runtime_instance,id,b.generation,0).ok());
 assert(second.hardware.keyboard_calls==1);
	Fixture failed;
	failed.hardware.idle_result={{ErrorCode::io_failed,"idle failed"},true,""};
	assert(!failed.runtime.Start().ok());
	assert(!failed.runtime.LoadCore("/zx81",id).ok());
	assert(failed.hardware.core_calls==0);
}

void TestMissingRuntimeEntropyRefusesKeyboardWrites()
{
	mister_test::FakeHardware hardware;
	mister_test::CaptureLog log;
	mister::Runtime runtime(hardware, log, "");
	const std::string id(64, 'a');
	assert(runtime.Start().ok());
	assert(runtime.LoadCore("/zx81", id).ok());
	const auto status = runtime.status();
	assert(status.runtime_instance.empty());
	assert(!runtime.SetComputerKeyboard("", id, status.generation, 0).ok());
	assert(!runtime.SetKeyboardHid("", id, status.generation, {}).ok());
	assert(hardware.keyboard_calls == 0 && hardware.keyboard_hid_calls == 0);
}

// A surround shows the plane while the machine keeps its keys. Moving focus on
// the shown plane keeps the display generation that frames are bound to.
void TestSessionDisplayMachineFocusKeepsInput()
{
 Fixture f;const std::string id(64,'a');StartSessionDisplayFixture(f,id);
 const auto core_generation=f.runtime.status().generation;
 assert(f.runtime.SetSessionDisplay(id,core_generation,false,true).code==ErrorCode::invalid_request);
 assert(f.hardware.session_display_calls==0);
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,false).ok());
 const auto shown=f.runtime.status().menu_display;
 assert(shown.available&&shown.generation&&!shown.launcher_focus&&f.hardware.session_display_calls==1);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==1);
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,false).ok()&&f.hardware.session_display_calls==1);
 std::unique_ptr<mister::MenuFrame> frame;PrepareMenuFrame(f.runtime,shown.generation,&frame);
 mister::MenuDisplayInfo info;assert(f.runtime.PresentMenuFrame(shown.generation,*frame,&info).ok());
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,true).ok());
 auto focused=f.runtime.status().menu_display;
 assert(focused.available&&focused.launcher_focus&&focused.generation==shown.generation);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==1);
 frame.reset();PrepareMenuFrame(f.runtime,shown.generation,&frame);
 assert(f.runtime.PresentMenuFrame(shown.generation,*frame,&info).ok());
 assert(f.runtime.SetSessionDisplay(id,core_generation,true,false).ok());
 focused=f.runtime.status().menu_display;
 assert(focused.available&&!focused.launcher_focus&&focused.generation==shown.generation);
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==2);
 assert(f.runtime.SetSessionDisplay(id,core_generation,false,false).ok());
 assert(!f.runtime.status().menu_display.available&&f.runtime.status().menu_display.generation==0);
 assert(f.hardware.menu_present_calls==2&&f.hardware.idle_calls==1&&f.hardware.core_calls==1);
}

void TestSessionDisplayFailuresNeverReloadIdleOrRetireCore()
{
 Fixture f;const std::string id(64,'a');StartSessionDisplayFixture(f,id);
 const auto active=f.runtime.status();const auto generation=active.generation;
 assert(f.runtime.SetSessionDisplay(id,generation,true,true).ok());
 const auto display=f.runtime.status().menu_display.generation;
 std::unique_ptr<mister::MenuFrame> frame;PrepareMenuFrame(f.runtime,display,&frame);
 f.hardware.idle_result={{ErrorCode::io_failed,"idle must never be called"},true,""};
 f.hardware.menu_present_result={ErrorCode::io_failed,"session frame timed out","menu"};
 mister::MenuDisplayInfo info;assert(!f.runtime.PresentMenuFrame(display,*frame,&info).ok());
 const auto failed=f.runtime.status();
 assert(failed.state==active.state&&failed.generation==generation&&failed.active_package.package_id==id);
 assert(failed.menu_display.session&&!failed.menu_display.available&&failed.menu_display.generation==0);
 assert(failed.menu_display.error.message=="session frame timed out");
 assert(f.hardware.idle_calls==1&&f.hardware.core_calls==1&&f.hardware.flush_calls==0);
 assert(f.runtime.ClearComputerMedia(id,generation).ok());
 f.hardware.session_display_result={ErrorCode::io_failed,"drain not proved","menu"};
 assert(!f.runtime.SetSessionDisplay(id,generation,false,false).ok());
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==0);
 assert(f.runtime.status().generation==generation&&f.hardware.idle_calls==1);
 f.hardware.session_display_result={};assert(f.runtime.SetSessionDisplay(id,generation,false,false).ok());
 assert(f.runtime.SetComputerKeyboard(f.runtime.status().runtime_instance, id, f.runtime.status().generation, 0).ok()&&f.hardware.keyboard_calls==1);
 f.hardware.session_display_result={ErrorCode::io_failed,"enable failed","menu"};
 assert(!f.runtime.SetSessionDisplay(id,generation,true,true).ok());
 assert(f.runtime.status().generation==generation&&f.hardware.idle_calls==1);
 // Keep the earlier close failure in the event stream even after a later
 // reopen replaces the status error; that first failure owns the diagnosis.
 const auto records=f.log.records();
 bool close_failure=false,open_failure=false;
 for(const auto& record:records) if(record.operation=="session_display") {
  if(record.phase=="close"&&record.error.message=="drain not proved")close_failure=true;
  if(record.phase=="show"&&record.error.message=="enable failed") {
   assert(close_failure);open_failure=true;
  }
 }
 assert(close_failure&&open_failure);
}

void TestSessionCloseAndStopWaitForInFlightFrame()
{
 for(bool stop:{false,true}) {
  Fixture f;const std::string id(64,'a');StartSessionDisplayFixture(f,id);
  const auto generation=f.runtime.status().generation;
  assert(f.runtime.SetSessionDisplay(id,generation,true,true).ok());
  const auto display=f.runtime.status().menu_display.generation;
  std::unique_ptr<mister::MenuFrame> frame;PrepareMenuFrame(f.runtime,display,&frame);
  std::mutex mutex;std::condition_variable ready;bool entered=false,release=false;
  f.hardware.on_menu_present=[&] {
   std::unique_lock<std::mutex> lock(mutex);entered=true;ready.notify_all();
   ready.wait(lock,[&]{return release;});
  };
  mister::MenuDisplayInfo info;
  std::thread present([&]{assert(f.runtime.PresentMenuFrame(display,*frame,&info).ok());});
  {std::unique_lock<std::mutex> lock(mutex);ready.wait(lock,[&]{return entered;});}
  mister::Error result;
  std::thread mutation([&]{result=stop?f.runtime.Stop():f.runtime.SetSessionDisplay(id,generation,false,false);});
  std::this_thread::sleep_for(std::chrono::milliseconds(25));
  assert(f.hardware.session_display_calls==1&&f.hardware.idle_calls==1);
  {std::lock_guard<std::mutex> lock(mutex);release=true;ready.notify_all();}
  present.join();mutation.join();assert(result.ok());
  assert(!f.runtime.status().menu_display.available);
  assert(f.runtime.status().state==(stop?State::idle:State::running_development));
 }
}

void TestComputerMediaWaitsForInFlightSessionFrame()
{
	for (unsigned operation = 0; operation < 4; ++operation) for (bool stale : {false, true}) {
		Fixture f;
		const std::string id(64, 'a');
		mister::MediaUnitCapability unit;
		unit.unit = 0; unit.interface = {"fes.media.zx81-tape", 1, 0};
		unit.min_bytes = 1; unit.max_bytes = 16384; unit.chunk_bytes = 512;
		f.hardware.supported.media_units = {unit};
		f.hardware.on_capture_tape = [] { return mister::Error{}; };
		f.hardware.on_acknowledge_tape = [] { return mister::Error{}; };
		StartComputerSessionDisplayFixture(f, id);
		const auto generation = f.runtime.status().generation;
		assert(f.runtime.SetSessionDisplay(id, generation, true, false).ok());
		const auto display = f.runtime.status().menu_display.generation;
		std::unique_ptr<mister::MenuFrame> frame;
		PrepareMenuFrame(f.runtime, display, &frame);
		std::mutex mutex; std::condition_variable ready;
		bool entered = false, release = false;
		f.hardware.on_menu_present = [&] {
			std::unique_lock<std::mutex> lock(mutex);
			entered = true; ready.notify_all();
			ready.wait(lock, [&] { return release; });
		};
		mister::MenuDisplayInfo info;
		std::thread present([&] { assert(f.runtime.PresentMenuFrame(display, *frame, &info).ok()); });
		{ std::unique_lock<std::mutex> lock(mutex); ready.wait(lock, [&] { return entered; }); }
		mister::Error result;
		std::atomic<bool> completed{false};
		const auto requested = generation + (stale ? 1 : 0);
		std::thread save([&] {
			if (operation == 0) result = f.runtime.InsertMedia("/tmp/tape.p", id, requested, 0, 923);
			else if (operation == 1) result = f.runtime.EjectMedia(id, requested, 0);
			else if (operation == 2) result = f.runtime.CaptureZx81Tape("/tmp/capture.p", id, requested);
			else result = f.runtime.AcknowledgeZx81Tape(id, requested);
			completed = true;
		});
		std::this_thread::sleep_for(std::chrono::milliseconds(25));
		assert(!completed);
		{ std::lock_guard<std::mutex> lock(mutex); release = true; ready.notify_all(); }
		present.join(); save.join();
		assert(stale ? result.code == ErrorCode::invalid_request : result.ok());
		assert(f.hardware.insert_media_calls == (!stale && operation == 0 ? 1 : 0));
		assert(f.hardware.eject_media_calls == (!stale && operation == 1 ? 1 : 0));
		assert(f.hardware.capture_tape_calls == (!stale && operation == 2 ? 1 : 0));
		assert(f.hardware.acknowledge_tape_calls == (!stale && operation == 3 ? 1 : 0));
		assert(f.runtime.status().state == State::running_development);
		assert(f.runtime.status().generation == generation);
	}
}

void TestMenuFrameMappingRequiresExplicitClientAgreement()
{
 for(bool blitter:{false,true}) {
  Fixture f;const std::string id(64,'a');
  f.hardware.menu_status.frame_mapping=true;f.hardware.menu_status.blitter=blitter;
  assert(f.runtime.Start().ok());assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
  const auto generation=f.runtime.status().menu_display.generation;
  int fd=-1;bool granted=false,mapping=false;std::uint16_t minor=0;
  assert(f.runtime.ShareMenuWindow(generation,&fd,&granted,&minor).code==ErrorCode::unsupported_interface);
  assert(fd==-1&&f.hardware.menu_share_calls==0);
  const auto result=f.runtime.ShareMenuWindow(generation,&fd,&granted,&minor,true,&mapping);
  if(blitter)assert(result.code==ErrorCode::unsupported_interface&&fd==-1&&f.hardware.menu_share_calls==0);
  else {assert(result.ok()&&fd>=0&&mapping&&!granted&&f.hardware.menu_share_calls==1);close(fd);}
 }
}

void TestMenuFramesAlternateSlots()
{
 Fixture f;const std::string id(64,'a');
 assert(f.runtime.Start().ok());assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto menu=f.runtime.status().menu_display;
 int window=-1;bool blitter=true;std::uint16_t minor=9;
 assert(f.runtime.ShareMenuWindow(menu.generation,&window,&blitter,&minor).ok()&&window>=0&&!blitter&&minor==0);close(window);
 assert(f.runtime.ShareMenuWindow(menu.generation+1,&window,&blitter,&minor).code==ErrorCode::invalid_request);
 mister::MenuDisplayInfo info;
 for(const std::uint8_t expected:{std::uint8_t(1),std::uint8_t(0),std::uint8_t(1)}) {
  std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(menu.generation,&frame).ok());
  assert(frame->slot()==expected);
  assert(f.runtime.PresentMenuFrame(menu.generation,*frame,&info).ok());
 }
 assert((f.hardware.menu_present_slots==std::vector<std::uint8_t>{1,0,1}));
}

// A list needs a blitter grant. A blitter grant takes CPU frames, as tenfoot
// draws them, until its first list and only lists after; the next activation's
// grant starts over. A refused commit is the client's error: it reaches no
// hardware and leaves the menu running.
void TestMenuBlitterGrantTakesCpuFramesUntilAList()
{
 for(const bool blitter:{false,true}) {
  Fixture f;const std::string id(64,'a');f.hardware.menu_status.blitter=blitter;
  f.hardware.menu_status.blitter_minor=blitter?1:0;
  assert(f.runtime.Start().ok());assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
  auto generation=f.runtime.status().menu_display.generation;
  // The grant names the firmware's menu-blitter minor.
  int window=-1;bool granted=!blitter;std::uint16_t minor=7;
  assert(f.runtime.ShareMenuWindow(generation,&window,&granted,&minor).ok()&&granted==blitter&&minor==(blitter?1:0));close(window);
  mister::MenuDisplayInfo info;
  const auto present=[&](const mister::MenuDraw& draw){
   std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
   frame->SetDraw(draw);return f.runtime.PresentMenuFrame(generation,*frame,&info);
  };
  mister::MenuDraw whole,damage,listed;damage.written={{8,2,16,3}};
  listed.blit=true;listed.first=7;listed.count=9;listed.uploaded={{16777216,64}};
  assert(present(whole).ok()&&present(damage).ok()&&f.hardware.menu_present_calls==2);
  assert(!f.hardware.menu_present_draws.at(0).blit&&f.hardware.menu_present_draws.at(1).written.size()==1);
  if(!blitter) {
   assert(present(listed).code==ErrorCode::invalid_request);
   assert(f.hardware.menu_present_calls==2&&f.runtime.status().menu_display.available);
   continue;
  }
  assert(present(listed).ok()&&f.hardware.menu_present_calls==3);
  const auto& presented=f.hardware.menu_present_draws.at(2);
  assert(presented.blit&&presented.first==7&&presented.count==9&&presented.uploaded.size()==1);
  assert(present(whole).code==ErrorCode::invalid_request&&present(damage).code==ErrorCode::invalid_request);
  assert(f.hardware.menu_present_calls==3&&f.runtime.status().menu_display.available);
  assert(present(listed).ok()&&f.hardware.menu_present_calls==4);
  assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());generation=f.runtime.status().menu_display.generation;
  assert(present(whole).ok()&&f.hardware.menu_present_calls==5);
 }
}

// A preparation the client abandons, or keeps past the bound, never holds a
// lifecycle operation for longer than kMenuFrameMutationWait.
void TestMenuPreparationFencesLifecycle()
{
 Fixture f;const std::string id(64,'a');
 assert(f.runtime.Start().ok());assert(f.runtime.ConfigureMenuPackage("/menu",id).ok());
 const auto generation=f.runtime.status().menu_display.generation;
 std::unique_ptr<mister::MenuFrame> frame;assert(f.runtime.BeginMenuFrame(generation,&frame).ok());
 std::thread release([&]{std::this_thread::sleep_for(std::chrono::milliseconds(200));frame.reset();});
 auto start=std::chrono::steady_clock::now();
 assert(f.runtime.Stop().ok());
 auto elapsed=std::chrono::steady_clock::now()-start;
 release.join();
 assert(elapsed>=std::chrono::milliseconds(150)&&elapsed<std::chrono::milliseconds(1500));
 const auto fresh=f.runtime.status().menu_display.generation;
 assert(fresh>generation&&f.runtime.BeginMenuFrame(fresh,&frame).ok());
 start=std::chrono::steady_clock::now();
 assert(f.runtime.Stop().ok());
 elapsed=std::chrono::steady_clock::now()-start;
 assert(elapsed>=std::chrono::milliseconds(1900)&&elapsed<std::chrono::seconds(4));
 mister::MenuDisplayInfo info;
 assert(!f.runtime.PresentMenuFrame(fresh,*frame,&info).ok());
}

#if defined(__linux__)
static int CaptureTestReader(int argc, char** argv)
{
	const std::vector<std::string> args(argv + 1, argv + argc);
	const std::vector<std::string> fixed = {"--persistent-video", "cached", "--seconds", "1800",
		"--source-rate", "--audio", "--profile", "--split-cpus", "1", "0", "--video-size", "320", "400",
		"--queue-frames", "128", "--capture-rt", "--strict", "--tcp-output", "192.168.1.2"};
	if (args.size() != fixed.size() + 5 || !std::equal(fixed.begin(), fixed.end(), args.begin()) ||
		args[fixed.size() + 1] != "--tcp-ticket" || args[fixed.size() + 2] != std::string(64, 'e') ||
		args[fixed.size() + 3] != "--capture-id" || args.back().size() != 64) return 90;
	sigset_t mask;
	if (sigprocmask(SIG_BLOCK, nullptr, &mask) != 0 || sigismember(&mask, SIGUSR1) != 1) return 91;
	{ std::ofstream marker(std::getenv("FES_TEST_CAPTURE_PID")); marker << getpid(); }
	const auto& port = args[fixed.size()];
	if (port == "12346") return 19;
	if (port == "12347") return 0;
	if (port == "12348") return args.back() == std::string(64, '0') ? 20 : 97;
	if (port != "12345") return 92;
	sigemptyset(&mask);
	sigaddset(&mask, SIGUSR1);
	int received = 0;
	return sigwait(&mask, &received) == 0 && received == SIGUSR1 ? 0 : 93;
}

static constexpr char capture_interface[] = "fes.capture.pc386-native";

static void PrepareCaptureComputer(mister_test::FakeHardware& hardware)
{
	hardware.core_info.descriptor.core.id = "fes.pc386";
	hardware.core_info.descriptor.abi = {"fes.computer", 1, 1};
	hardware.core_info.descriptor.interfaces = {{capture_interface, 1, 0, false}, {"fes.pc386.machine", 1, 0, true}};
	hardware.supported.abis = {{"fes.computer", 1, 1, {}}};
}

static int CaptureDe25TestReader(int argc, char** argv)
{
	const std::vector<std::string> args(argv + 1, argv + argc);
	const std::string want_clock = std::getenv("FES_TEST_DE25_CLOCK") ? std::getenv("FES_TEST_DE25_CLOCK") : "";
	const std::vector<std::string> fixed = {"--de25-window-fd", "3", "--seconds", "1800",
		"--source-rate", "--audio", "--profile", "--split-cpus", "1", "0", "--video-size", "320", "400",
		"--queue-frames", "128", "--capture-rt", "--strict", "--tcp-output", "192.168.1.2"};
	if (args.size() != fixed.size() + 7 || !std::equal(fixed.begin(), fixed.end(), args.begin()) ||
		args[fixed.size() + 1] != "--tcp-ticket" || args[fixed.size() + 2] != std::string(64, 'e') ||
		args[fixed.size() + 3] != "--capture-id" || args[fixed.size() + 4].size() != 64 ||
		args[fixed.size() + 5] != "--source-clock" || args[fixed.size() + 6] != want_clock) return 90;
	int flags = fcntl(3, F_GETFD);
	if (flags < 0) return 91;
	return 0;
}

static void TestDe25NativeCaptureClocks()
{
	using Action = mister::NativeCaptureAction;
	mister_test::FakeHardware hardware;
	mister_test::CaptureLog log;
	mister::Runtime runtime(hardware, log, std::string(32,'d'), "/proc/self/exe");
	hardware.duplicate_native_capture_window = [](int* out) -> mister::Error {
		*out = open("/dev/null", O_RDONLY);
		return *out >= 0 ? mister::Error{} : mister::Error{mister::ErrorCode::io_failed, "open", "capture"};
	};
	const std::string package(64, 'c');
	assert(runtime.Start().ok());
	auto configure = [&](const char* core_id, const char* description) {
		PrepareCaptureComputer(hardware);
		hardware.core_info.descriptor.target.platform = "de25_nano";
		hardware.core_info.descriptor.target.programming_profile = "de25-linux-computer-v1";
		hardware.core_info.descriptor.core.id = core_id;
		hardware.core_info.descriptor.core.description = description;
	};
	struct Case { const char* core_id; const char* description; const char* clock; char capture_id; };
	for (const Case& item : {
		Case{"fes.pc386", "Standard DE25 pc386: the i486DX with 387", "de25-486dx", 'a'},
		Case{"fes.pc386", "Standard DE25 pc386: fes_i386_cpu as a 486SX", "de25-486sx", 'b'},
		Case{"fes.pcp5", "DE25 Pentium-class PC: P5 CPU", "de25-pcp5", 'c'},
	}) {
		assert(setenv("FES_TEST_DE25_CLOCK", item.clock, 1) == 0);
		configure(item.core_id, item.description);
		assert(runtime.LoadCore("/fixture", package).ok());
		mister::NativeCaptureRequest req{Action::start, std::string(64, item.capture_id), package, std::string(32,'d'),
			runtime.status().generation, "192.168.1.2", std::string(64,'e'), 12345};
		mister::NativeCaptureStatus result;
		assert(runtime.NativeCapture(req, &result).ok());
		for (int i = 0; i < 400 && result.state == "running"; ++i) {
			req.action = Action::status;
			req.port = 0;
			req.ticket.clear();
			assert(runtime.NativeCapture(req, &result).ok());
			if (result.state != "running") break;
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		}
		assert(result.state == "complete");
		assert(runtime.Stop().ok());
	}
	configure("fes.pc386", "DE25 pc386 with unknown clock");
	assert(runtime.LoadCore("/fixture", package).ok());
	mister::NativeCaptureRequest bad{Action::start, std::string(64,'d'), package, std::string(32,'d'),
		runtime.status().generation, "192.168.1.2", std::string(64,'e'), 12345};
	mister::NativeCaptureStatus bad_res;
	assert(runtime.NativeCapture(bad, &bad_res).code == mister::ErrorCode::unsupported_target);
	assert(runtime.Stop().ok());
	unsetenv("FES_TEST_DE25_CLOCK");
}

static int CaptureTestDaemon()
{
	mister_test::FakeHardware hardware;
	mister_test::CaptureLog log;
	mister::Runtime runtime(hardware, log, std::string(32,'d'), "/proc/self/exe");
	PrepareCaptureComputer(hardware);
	const std::string package(64, 'b');
	if (!runtime.Start().ok() || !runtime.LoadCore("/fixture", package).ok()) return 94;
	mister::NativeCaptureRequest request{mister::NativeCaptureAction::start, std::string(64,'a'),
		package, std::string(32,'d'), runtime.status().generation, "192.168.1.2", std::string(64,'e'), 12345};
	bool started = false;
	std::thread connection([&] {
		mister::NativeCaptureStatus result;
		started = runtime.NativeCapture(request, &result).ok() && result.state == "running";
	});
	connection.join();  // This short-lived command thread cannot own the child.
	if (!started) return 95;
	for (;;) pause();
}

static void TestNativeCaptureLifecycle()
{
	using Action = mister::NativeCaptureAction;
	char marker[] = "/tmp/fes-test-native-capture-XXXXXX";
	const int fd = mkstemp(marker);
	assert(fd >= 0);
	close(fd);
	assert(setenv("FES_TEST_CAPTURE_PID", marker, 1) == 0);
	mister_test::FakeHardware hardware;
	mister_test::CaptureLog log;
	mister::Runtime runtime(hardware, log, std::string(32,'d'), "/proc/self/exe");
	const std::string package(64, 'b');
	PrepareCaptureComputer(hardware);
	mister::NativeCaptureRequest request{Action::start, std::string(64,'a'), package, std::string(32,'d'), 1, "192.168.1.2", std::string(64,'e'), 12345};
	mister::NativeCaptureStatus result;
	auto command = [&](Action action) {
		request.action = action;
		return runtime.NativeCapture(request, &result);
	};
	auto terminal = [&]() {
		for (int i=0; i<400; ++i) {
			assert(command(Action::status).ok());
			if (result.state != "running") return;
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		}
		assert(false && "capture did not terminate");
	};
	auto child = [&]() {
		int pid = -1;
		for (int i=0; i<400 && pid<=0; ++i) {
			std::ifstream(marker) >> pid;
			if (pid<=0) std::this_thread::sleep_for(std::chrono::milliseconds(5));
		}
		assert(pid>0);
		return pid;
	};
	assert(runtime.Start().ok());
	assert(!command(Action::start).ok());
#if !defined(__arm__)
	{
		mister_test::FakeHardware other_hardware;
		mister_test::CaptureLog other_log;
		PrepareCaptureComputer(other_hardware);
		mister::Runtime host_runtime(other_hardware, other_log, std::string(32,'d'));
		assert(host_runtime.Start().ok() && host_runtime.LoadCore("/fixture", package).ok());
		request.generation = host_runtime.status().generation;
		assert(host_runtime.status().capabilities.active_interfaces.empty());
		assert(host_runtime.NativeCapture(request, &result).code == ErrorCode::unsupported_target);
		assert(host_runtime.Stop().ok());
	}
#endif
	auto reject_capture = [&] {
		assert(runtime.LoadCore("/fixture", package).ok());
		request.generation = runtime.status().generation;
		assert(runtime.status().capabilities.active_interfaces.empty());
		assert(runtime.status().capabilities.abis.front().interfaces.empty());
		assert(command(Action::start).code == ErrorCode::unsupported_target);
		assert(runtime.Stop().ok());
	};
	hardware.core_info.descriptor.abi.minor = 0;
	reject_capture();
	hardware.core_info.descriptor.abi.minor = 1;
	hardware.core_info.descriptor.interfaces.clear();
	reject_capture();
	PrepareCaptureComputer(hardware);
	hardware.core_info.descriptor.interfaces[0].minor = 1;
	reject_capture();
	hardware.core_info.descriptor.interfaces[0] = {capture_interface, 1, 0, true};
	reject_capture();
	PrepareCaptureComputer(hardware);
	hardware.core_info.descriptor.interfaces.pop_back(); // no pc386 machine
	reject_capture();
	PrepareCaptureComputer(hardware);
	hardware.core_info.descriptor.interfaces.back().required = false;
	reject_capture();
	PrepareCaptureComputer(hardware);
	hardware.core_info.descriptor.core.id = "fes.pc386-renamed"; // the id picks nothing
	hardware.core_info.descriptor.target.platform = "de25_nano";
	reject_capture();
	hardware.core_info.descriptor.target.platform = "de10_nano";
	hardware.core_info.descriptor.target.programming_profile = "development-contained-v1";
	reject_capture();
	hardware.core_info.descriptor.target.programming_profile = "fes-gp-v1";
	assert(runtime.LoadCore("/fixture", package).ok());
	const auto caps = runtime.status().capabilities;
	assert(caps.active_interfaces.size() == 1 && caps.active_interfaces.front().id == capture_interface);
	assert(caps.abis.front().interfaces.size() == 1 && caps.abis.front().interfaces.front().id == capture_interface);
	assert(!command(Action::start).ok()); // previous generation
	request.generation = runtime.status().generation;
	request.package_id.assign(64, 'f');
	assert(!command(Action::start).ok());
	request.package_id = package;
	request.instance = std::string(32,'f');
	assert(!command(Action::start).ok());
	request.instance = runtime.status().runtime_instance;
	request.address = "8.8.8.8";
	assert(!command(Action::start).ok());
	request.address = "192.168.1.2";
	assert(command(Action::start).ok() && result.id == request.id);
	assert(command(Action::start).ok() && result.state == "running");
	request.id.assign(64,'b');
	assert(command(Action::start).code == ErrorCode::busy && !command(Action::stop).ok());
	request.id.assign(64,'a');
	assert(command(Action::stop).ok());
	terminal();
	assert(result.state == "complete" && result.error.empty());
	request.port = 12346;
	assert(!command(Action::start).ok()); // consumed capture ID cannot change endpoint
	request.id.assign(64,'b');
	assert(command(Action::start).ok());
	terminal();
	assert(result.state == "failed" && result.error.find("19") != std::string::npos);
	request.id.assign(64,'0');
	request.port = 12348;
	assert(command(Action::start).ok());
	terminal();
	assert(result.state == "failed" && result.error == "video_queue_overflow");
	request.id.assign(64,'c');
	request.port = 12347;
	assert(command(Action::start).ok());
	terminal();
	assert(result.state == "complete");

	request.port = 12345;
	auto start_alive = [&](char id) {
		request.id.assign(64,id);
		std::ofstream(marker, std::ios::trunc).close();
		assert(command(Action::start).ok());
		return child();
	};
	auto gone = [](int pid) { assert(kill(pid,0)==-1 && errno==ESRCH); };
	auto pid = start_alive('d');
	assert(command(Action::abort).ok() && result.state == "failed");
	gone(pid);
	pid = start_alive('e');
	assert(runtime.Stop().ok());
	assert(runtime.status().capabilities.active_interfaces.empty());
	assert(runtime.status().capabilities.abis.front().interfaces.empty());
	gone(pid);
	assert(!command(Action::status).ok());
	assert(runtime.LoadCore("/fixture", package).ok());
	request.generation = runtime.status().generation;
	pid = start_alive('f');
	assert(runtime.LoadCore("/fixture", package).ok());
	gone(pid);
	request.generation = runtime.status().generation;
	pid = start_alive('1');
	hardware.ReportFault(request.generation, {ErrorCode::io_failed, "input test fault"});
	assert(WaitForState(runtime, State::idle));
	gone(pid);

	// Adopt the test orphan so the assertion observes an actual signal exit
	// and never leaves a zombie hanging off the environment's init process.
	int original_subreaper = 0;
	assert(prctl(PR_GET_CHILD_SUBREAPER, &original_subreaper) == 0);
	assert(prctl(PR_SET_CHILD_SUBREAPER, 1) == 0);
	std::ofstream(marker, std::ios::trunc).close();
	const auto daemon = fork();
	assert(daemon >= 0);
	if (daemon == 0) {
		execl("/proc/self/exe", "runtime_test", "--capture-daemon", static_cast<char*>(nullptr));
		_exit(99);
	}
	const int orphan = child();
	assert(kill(daemon, SIGKILL) == 0);
	int status = 0;
	assert(waitpid(daemon, &status, 0) == daemon);
	pid_t reaped = 0;
	for (int i=0; i<300 && reaped==0; ++i) {
		reaped = waitpid(orphan, &status, WNOHANG);
		if (reaped == 0) std::this_thread::sleep_for(std::chrono::milliseconds(5));
	}
	if (reaped == 0) {
		kill(orphan, SIGKILL);
		waitpid(orphan, &status, 0);
	}
	assert(reaped == orphan && WIFSIGNALED(status) && WTERMSIG(status) == SIGKILL);
	assert(prctl(PR_SET_CHILD_SUBREAPER, original_subreaper) == 0);
	unlink(marker);
	unsetenv("FES_TEST_CAPTURE_PID");
}

void TestKeyboardSnapshotsQueueBehindEventService()
{
	Fixture f;
	UseComputerPackage(f.hardware);
	for (auto& interface : f.hardware.core_info.descriptor.interfaces)
		if (interface.id == "fes.keyboard.hid") interface.id = "fes.keyboard.events";
	for (auto& interface : f.hardware.supported.abis.back().interfaces)
		if (interface.id == "fes.keyboard.hid") interface.id = "fes.keyboard.events";
	Start(f);
	const std::string id(64, 'a');
	assert(f.runtime.LoadCore("/packages/apple2", id).ok());
	const auto active = f.runtime.status();

	std::mutex service_mutex;
	std::condition_variable service_condition;
	unsigned service_entries = 0;
	bool release_first_service = false;
	bool release_second_service = false;
	f.hardware.on_keyboard_service = [&] {
		std::unique_lock<std::mutex> lock(service_mutex);
		const unsigned entry = ++service_entries;
		service_condition.notify_all();
		if (entry == 1)
			service_condition.wait(lock, [&] { return release_first_service; });
		else if (entry == 2)
			service_condition.wait(lock, [&] { return release_second_service; });
	};

	std::mutex snapshots_mutex;
	std::condition_variable snapshots_condition;
	std::vector<mister::KeyboardHidRows> snapshots;
	f.hardware.on_keyboard_hid = [&] {
		bool first = false;
		{
			std::lock_guard<std::mutex> lock(snapshots_mutex);
			snapshots.push_back(f.hardware.keyboard_hid_rows);
			first = snapshots.size() == 1;
		}
		if (first) f.hardware.keyboard_steps_pending = 2;
		snapshots_condition.notify_all();
	};

	mister::KeyboardHidRows pressed{};
	pressed[0] = 0x0010;
	assert(f.runtime.SetKeyboardHid(active.runtime_instance, id, active.generation, pressed).ok());
	{
		std::unique_lock<std::mutex> lock(service_mutex);
		assert(service_condition.wait_for(lock, std::chrono::seconds(2),
			[&] { return service_entries >= 1; }));
	}

	// This arrives while the worker is in its mailbox exchange. It must be
	// queued after the make so a quick release cannot erase a short tap.
	mister::KeyboardHidRows released{};
	const mister::Error release_result = f.runtime.SetKeyboardHid(
		active.runtime_instance, id, active.generation, released);
	{
		std::lock_guard<std::mutex> lock(service_mutex);
		release_first_service = true;
	}
	service_condition.notify_all();
	assert(release_result.ok());
	{
		std::unique_lock<std::mutex> lock(service_mutex);
		assert(service_condition.wait_for(lock, std::chrono::seconds(2),
			[&] { return service_entries >= 2; }));
	}
	{
		std::lock_guard<std::mutex> lock(snapshots_mutex);
		assert(snapshots.size() == 1 && snapshots[0] == pressed);
	}
	{
		std::lock_guard<std::mutex> lock(service_mutex);
		release_second_service = true;
	}
	service_condition.notify_all();

	{
		std::unique_lock<std::mutex> lock(snapshots_mutex);
		assert(snapshots_condition.wait_for(lock, std::chrono::seconds(2),
			[&] { return snapshots.size() == 2; }));
		assert(snapshots[0] == pressed);
		assert(snapshots[1] == released);
	}
}

void TestKeyboardSnapshotsAreClearedOnGenerationRetirement()
{
	Fixture f;
	UseComputerPackage(f.hardware);
	for (auto& interface : f.hardware.core_info.descriptor.interfaces)
		if (interface.id == "fes.keyboard.hid") interface.id = "fes.keyboard.events";
	for (auto& interface : f.hardware.supported.abis.back().interfaces)
		if (interface.id == "fes.keyboard.hid") interface.id = "fes.keyboard.events";
	Start(f);
	const std::string id(64, 'a');
	assert(f.runtime.LoadCore("/packages/apple2", id).ok());
	auto active = f.runtime.status();

	std::mutex service_mutex;
	std::condition_variable service_condition;
	unsigned service_entries = 0;
	bool release_first_service = false;
	bool release_second_service = false;
	bool stopper_attempted = false;
	f.hardware.on_keyboard_service = [&] {
		std::unique_lock<std::mutex> lock(service_mutex);
		const unsigned entry = ++service_entries;
		service_condition.notify_all();
		if (entry == 1)
			service_condition.wait(lock, [&] { return release_first_service; });
		else if (entry == 2)
			service_condition.wait(lock, [&] { return release_second_service; });
		// Keep KeyboardPending() true across retries under scheduler contention
		// so Stop() retires the generation before the worker can drain stale.
		if (entry >= 2) f.hardware.keyboard_steps_pending = 2;
	};

	std::mutex snapshots_mutex;
	std::vector<mister::KeyboardHidRows> snapshots;
	mister::KeyboardHidRows initial{};
	initial[0] = 0x0010;
	f.hardware.on_keyboard_hid = [&] {
		bool first = false;
		{
			std::lock_guard<std::mutex> lock(snapshots_mutex);
			snapshots.push_back(f.hardware.keyboard_hid_rows);
			first = snapshots.size() == 1;
		}
		if (first) f.hardware.keyboard_steps_pending = 3;
	};
	assert(f.runtime.SetKeyboardHid(active.runtime_instance, id, active.generation, initial).ok());
	{
		std::unique_lock<std::mutex> lock(service_mutex);
		assert(service_condition.wait_for(lock, std::chrono::seconds(2),
			[&] { return service_entries >= 1; }));
	}

	// This pressed snapshot stays queued while the worker is in its service
	// step. Retirement between steps must discard it before the next core loads.
	mister::KeyboardHidRows stale{};
	stale[0] = 0x0020;
	assert(f.runtime.SetKeyboardHid(active.runtime_instance, id, active.generation, stale).ok());
	{
		std::lock_guard<std::mutex> lock(service_mutex);
		release_first_service = true;
	}
	service_condition.notify_all();
	{
		std::unique_lock<std::mutex> lock(service_mutex);
		assert(service_condition.wait_for(lock, std::chrono::seconds(2),
			[&] { return service_entries >= 2; }));
	}

	// Stop retries only across the worker's bounded busy interval. It retires
	// the generation after service returns and before queued input is replayed.
	std::atomic<bool> stop_done{false};
	std::thread stopper([&] {
		for (unsigned attempt = 0; attempt < 2000; ++attempt) {
			const mister::Error error = f.runtime.Stop();
			{
				std::lock_guard<std::mutex> lock(service_mutex);
				if (!stopper_attempted) {
					stopper_attempted = true;
					service_condition.notify_all();
				}
			}
			if (error.ok()) {
				stop_done = true;
				return;
			}
			std::this_thread::sleep_for(std::chrono::microseconds(100));
		}
	});
	{
		std::unique_lock<std::mutex> lock(service_mutex);
		assert(service_condition.wait_for(lock, std::chrono::seconds(2),
			[&] { return stopper_attempted; }));
		release_second_service = true;
	}
	service_condition.notify_all();
	stopper.join();
	assert(stop_done.load());
	f.hardware.keyboard_steps_pending = 0;

	assert(f.runtime.LoadCore("/packages/apple2", id).ok());
	active = f.runtime.status();
	mister::KeyboardHidRows neutral{};
	assert(f.runtime.SetKeyboardHid(active.runtime_instance, id, active.generation, neutral).ok());
	{
		std::lock_guard<std::mutex> lock(snapshots_mutex);
		assert(snapshots.size() == 2);
		assert(snapshots[0] == initial);
		assert(snapshots[1] == neutral);
	}
}
static void TestCpuHdmiRuntimeLifecycle()
{
	constexpr std::uint32_t kCapSlotWords = 2u * 1024u * 1024u / 4u;
	constexpr std::uint32_t kCapTrailerWord = (2u * 1024u * 1024u - 64u) / 4u;
	constexpr std::uint32_t kScanSlotWords = 1280u * 720u;
	struct Rig {
		std::vector<std::uint32_t> cap = std::vector<std::uint32_t>(3u * kCapSlotWords, 0u);
		std::vector<std::uint32_t> scan = std::vector<std::uint32_t>(2u * kScanSlotWords, 0u);
		std::atomic<bool> closed{false};
		void Publish(unsigned slot, std::uint32_t seq, std::uint32_t bgrx)
		{
			auto* base = cap.data() + slot * kCapSlotWords;
			auto* trailer = base + kCapTrailerWord;
			__atomic_store_n(&trailer[0], 0u, __ATOMIC_RELEASE);
			for (unsigned y = 0; y < 400; ++y)
				for (unsigned x = 0; x < 320; ++x)
					base[y * 800u + x] = bgrx;
			trailer[1] = (400u << 16) | 320u;
			trailer[4] = 0x31435646u;
			__atomic_store_n(&trailer[0], seq, __ATOMIC_RELEASE);
		}
	};
	class TestBackend final : public mister::CpuHdmiBackend {
	public:
		TestBackend(mister::Hardware& hw, Rig& rig) : hw_(hw), rig_(rig) {}
		mister::Error Open(mister::CpuHdmiMapping* mapping) override
		{
			for (unsigned i = 0; i < 3; ++i) {
				auto* base = rig_.cap.data() + i * kCapSlotWords;
				mapping->capture_slots[i] = base;
				mapping->capture_trailers[i] = base + kCapTrailerWord;
			}
			for (unsigned i = 0; i < 2; ++i)
				mapping->scanout_slots[i] = rig_.scan.data() + i * kScanSlotWords;
			rig_.closed.store(false);
			const mister::Error err = hw_.SetCpuHdmiPresenterSuppressed(true);
			if (err.ok()) suppressed_ = true;
			return err;
		}
		void Close() override
		{
			if (suppressed_) {
				suppressed_ = false;
				(void)hw_.SetCpuHdmiPresenterSuppressed(false);
			}
			rig_.closed.store(true);
		}
		mister::Error BackSlot(std::uint8_t* slot) override { return hw_.MenuBackSlot(slot); }
		mister::Error Present(std::uint8_t slot, std::uint32_t poll_us, mister::MenuDisplayInfo* info) override
		{
			return hw_.PresentMenuSlotPaced(slot, poll_us, info);
		}
	private:
		mister::Hardware& hw_;
		Rig& rig_;
		bool suppressed_ = false;
	};

	mister_test::FakeHardware hardware;
	mister_test::CaptureLog log;
	mister::Runtime runtime(hardware, log, std::string(32, 'd'), "/proc/self/exe");
	Rig rig;
	runtime.SetCpuHdmiBackendFactory([&] {
		return std::unique_ptr<mister::CpuHdmiBackend>(new TestBackend(hardware, rig));
	});

	mister::CpuHdmiRequest req;
	req.action = mister::CpuHdmiAction::start;
	req.scale = mister::CpuHdmiScaleMode::nearest;
	req.mode = mister::CpuHdmiDeliveryMode::stripe;
	req.stripes = 4;
	req.crt = mister::CpuHdmiCrtMode::scanlines;
	req.realtime = false;
	req.poll_us = 50;
	mister::CpuHdmiStatus st;

	assert(runtime.Start().ok());
	// Refused while idle.
	assert(runtime.CpuHdmi(req, &st).code == ErrorCode::busy);

	// Configure a DE25 pc386 package with session-display + native capture.
	hardware.core_info.descriptor.core.id = "fes.pc386";
	hardware.core_info.descriptor.target.platform = "de25_nano";
	hardware.core_info.descriptor.target.programming_profile = "de25-linux-computer-v1";
	hardware.core_info.descriptor.abi = {"fes.computer", 1, 1};
	hardware.core_info.descriptor.interfaces = {
		{"fes.video.session-display", 1, 0, true},
		{"fes.pc386.machine", 1, 0, true},
		{capture_interface, 1, 0, false},
	};
	hardware.supported.abis = {{"fes.computer", 1, 1, {
		{"fes.video.session-display", 1, 0},
	}}};
	const std::string pkg(64, 'c');
	assert(runtime.LoadCore("/fixture", pkg).ok());
	const auto gen = runtime.status().generation;

	// DE25 pc386 load auto-starts CPU HDMI (beam, bilinear, none, stripes=8) with presenter suppressed.
	assert(hardware.cpu_hdmi_presenter_suppressed);
	assert((hardware.presenter_suppress_history == std::vector<bool>{true}));
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running");
	assert(st.mode == mister::CpuHdmiDeliveryMode::beam);
	assert(st.scale == mister::CpuHdmiScaleMode::bilinear);
	assert(st.crt == mister::CpuHdmiCrtMode::none);
	assert(st.stripes == 8);
	assert(!runtime.status().menu_display.available);

	// Identical start request is an idempotent no-op (no close/reopen).
	mister::CpuHdmiRequest default_req;
	default_req.action = mister::CpuHdmiAction::start;
	default_req.mode = mister::CpuHdmiDeliveryMode::beam;
	default_req.scale = mister::CpuHdmiScaleMode::bilinear;
	default_req.crt = mister::CpuHdmiCrtMode::none;
	default_req.stripes = 8;
	assert(runtime.CpuHdmi(default_req, &st).ok());
	assert(st.state == "running");
	assert((hardware.presenter_suppress_history == std::vector<bool>{true}));

	// Opening session display overlay while auto-started binds memfd and keeps CPU HDMI running.
	assert(runtime.SetSessionDisplay(pkg, gen, true, false).ok());
	assert(runtime.status().menu_display.available);
	assert(!runtime.status().menu_display.blitter);
	assert(!runtime.status().menu_display.frame_mapping);
	assert(hardware.cpu_hdmi_presenter_suppressed);
	const auto hw_menu_gen = runtime.status().menu_display.generation;

	// Different config reconfigures cleanly in place, keeps presenter suppressed, and bumps overlay generation.
	assert(runtime.CpuHdmi(req, &st).ok());
	assert(st.state == "running");
	assert(st.mode == mister::CpuHdmiDeliveryMode::stripe);
	assert(st.stripes == 4);
	assert(st.crt == mister::CpuHdmiCrtMode::scanlines);
	assert(runtime.status().menu_display.available);
	assert(!runtime.status().menu_display.launcher_focus);
	assert(!runtime.status().menu_display.blitter);
	assert(!runtime.status().menu_display.frame_mapping);
	assert(runtime.status().menu_display.generation != hw_menu_gen);
	assert(hardware.cpu_hdmi_presenter_suppressed);
	assert((hardware.presenter_suppress_history == std::vector<bool>{true, false, true}));

	// External menu overlay operations now succeed through CpuHdmi memfd while running.
	int shared_fd = -1;
	bool blitter = true;
	std::uint16_t minor = 9;
	bool frame_mapping = true;
	assert(runtime.ShareMenuWindow(runtime.status().menu_display.generation,
		&shared_fd, &blitter, &minor, false, &frame_mapping).ok());
	assert(shared_fd >= 0);
	assert(!blitter && minor == 0 && !frame_mapping);
	void* ov_map = mmap(nullptr, 2u * 4u * 1024u * 1024u, PROT_READ | PROT_WRITE,
		MAP_SHARED, shared_fd, 0);
	close(shared_fd);
	assert(ov_map != MAP_FAILED);

	std::unique_ptr<mister::MenuFrame> ext_frame;
	assert(runtime.BeginMenuFrame(runtime.status().menu_display.generation, &ext_frame).ok());
	auto* ov_slot = reinterpret_cast<std::uint32_t*>(
		static_cast<std::uint8_t*>(ov_map) + static_cast<std::size_t>(ext_frame->slot()) * (4u << 20));
	ov_slot[0] = 0x80203040u;
	ov_slot[160] = 0xFF123456u;
	mister::MenuDisplayInfo ov_info;
	assert(runtime.PresentMenuFrame(runtime.status().menu_display.generation, *ext_frame, &ov_info).ok());
	ext_frame.reset();
	assert(ov_info.displayed_sequence == 1);

	rig.Publish(0, 1, 0x00112233u);
	for (int i = 0; i < 400; ++i) {
		mister::CpuHdmiRequest status_req;
		status_req.action = mister::CpuHdmiAction::status;
		assert(runtime.CpuHdmi(status_req, &st).ok());
		if (st.frames_presented >= 1) break;
		std::this_thread::sleep_for(std::chrono::milliseconds(1));
	}
	assert(st.frames_presented >= 1);

	// Taking launcher focus KEEPS CPU HDMI running, preserves presenter suppression, and keeps overlay active.
	assert(runtime.SetSessionDisplay(pkg, gen, true, true).ok());
	assert(runtime.status().menu_display.available);
	assert(runtime.status().menu_display.launcher_focus);
	assert(!rig.closed.load());
	assert(hardware.cpu_hdmi_presenter_suppressed);
	{
		mister::CpuHdmiRequest status_req;
		status_req.action = mister::CpuHdmiAction::status;
		assert(runtime.CpuHdmi(status_req, &st).ok());
		assert(st.state == "running");
	}
	assert(runtime.BeginMenuFrame(runtime.status().menu_display.generation, &ext_frame).ok());
	assert(runtime.PresentMenuFrame(runtime.status().menu_display.generation, *ext_frame, &ov_info).ok());
	ext_frame.reset();

	// Hiding session display refuses external menu frames while keeping CPU HDMI running.
	assert(runtime.SetSessionDisplay(pkg, gen, false, false).ok());
	assert(!runtime.status().menu_display.available);
	assert(!runtime.status().menu_display.launcher_focus);
	assert(runtime.BeginMenuFrame(runtime.status().menu_display.generation, &ext_frame).code == ErrorCode::busy);
	{
		mister::CpuHdmiRequest status_req;
		status_req.action = mister::CpuHdmiAction::status;
		assert(runtime.CpuHdmi(status_req, &st).ok());
		assert(st.state == "running");
	}

	// Stopping CPU HDMI explicitly while paused focused overlay also works cleanly.
	assert(runtime.SetSessionDisplay(pkg, gen, true, true).ok());
	mister::CpuHdmiRequest stop_req;
	stop_req.action = mister::CpuHdmiAction::stop;
	assert(runtime.CpuHdmi(stop_req, &st).ok());
	assert(st.state == "stopped");
	assert(rig.closed.load());
	assert(!hardware.cpu_hdmi_presenter_suppressed);
	assert(runtime.status().menu_display.available);
	assert(runtime.status().menu_display.launcher_focus);

	// Toggling session display while CPU HDMI is stopped must NOT suppress presenter.
	assert(runtime.SetSessionDisplay(pkg, gen, true, false).ok());
	assert(!hardware.cpu_hdmi_presenter_suppressed);
	assert((hardware.presenter_suppress_history == std::vector<bool>{true, false, true, false}));
	assert(runtime.SetSessionDisplay(pkg, gen, true, true).ok());

	// Starting CPU HDMI while launcher ALREADY holds focus succeeds and keeps overlay open!
	(void)munmap(ov_map, 2u * 4u * 1024u * 1024u);
	assert(runtime.CpuHdmi(req, &st).ok());
	assert(st.state == "running");
	assert(runtime.status().menu_display.available);
	assert(runtime.status().menu_display.launcher_focus);
	assert(hardware.cpu_hdmi_presenter_suppressed);
	assert(runtime.Stop().ok());
	assert(rig.closed.load());
	assert(!hardware.cpu_hdmi_presenter_suppressed);
	assert((hardware.presenter_suppress_history == std::vector<bool>{true, false, true, false, true, false}));
	{
		mister::CpuHdmiRequest status_req;
		status_req.action = mister::CpuHdmiAction::status;
		assert(runtime.CpuHdmi(status_req, &st).ok());
		assert(st.state == "stopped");
	}

	// If CPU HDMI auto-start fails (e.g. backend Open failure), LoadCore still succeeds cleanly
	// without presenter suppression or leaving a blank session display open.
	class FailingBackend final : public mister::CpuHdmiBackend {
	public:
		mister::Error Open(mister::CpuHdmiMapping*) override { return {mister::ErrorCode::io_failed, "injected open failure", "test"}; }
		void Close() override {}
		mister::Error BackSlot(std::uint8_t*) override { return {mister::ErrorCode::busy, "unused"}; }
		mister::Error Present(std::uint8_t, std::uint32_t, mister::MenuDisplayInfo*) override { return {mister::ErrorCode::busy, "unused"}; }
	};
	hardware.presenter_suppress_history.clear();
	runtime.SetCpuHdmiBackendFactory([] {
		return std::unique_ptr<mister::CpuHdmiBackend>(new FailingBackend());
	});
	assert(runtime.LoadCore("/fixture", pkg).ok());
	assert(!hardware.cpu_hdmi_presenter_suppressed);
	assert(hardware.presenter_suppress_history.empty());
	assert(!hardware.menu_display().available);
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state != "running");
	assert(runtime.Stop().ok());

	// Even with concurrent keyboard servicing, LoadCore retains busy_ into CPU HDMI auto-start
	// so no worker can preempt auto-start between core run and CpuHdmiInternal.
	rig.closed = false;
	runtime.SetCpuHdmiBackendFactory([&] {
		return std::unique_ptr<mister::CpuHdmiBackend>(new TestBackend(hardware, rig));
	});
	hardware.keyboard_steps_pending = 500;
	assert(runtime.LoadCore("/fixture", pkg).ok());
	hardware.keyboard_steps_pending = 0;
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running");
	assert(runtime.status().state == mister::State::running_development);
	assert(runtime.Stop().ok());

	// DE25 Spectrum on fes.computer 1.0 + fes.fabric.de25-hps-window + fes.capture.de25-native
	// negotiates active fes.capture.de25-native 1.0 and auto-starts CPU HDMI cleanly.
	rig.closed = false;
	hardware.core_info.descriptor.core.id = "fes.spectrum";
	hardware.core_info.descriptor.abi = {"fes.computer", 1, 0};
	hardware.core_info.descriptor.interfaces = {
		{"fes.video.session-display", 1, 0, true},
		{"fes.memory.hps-ddr", 1, 0, true},
		{"fes.fabric.de25-hps-window", 1, 0, true},
		{"fes.capture.de25-native", 1, 0, false},
	};
	hardware.supported.abis = {{"fes.computer", 1, 1, {
		{"fes.video.session-display", 1, 0},
	}}};
	assert(runtime.LoadCore("/fixture", pkg).ok());
	const auto& active = runtime.status().capabilities.active_interfaces;
	assert(std::any_of(active.begin(), active.end(), [](const mister::SupportedInterface& item) {
		return item.id == "fes.capture.de25-native" && item.major == 1 && item.minor == 0;
	}));
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running");
	assert(hardware.cpu_hdmi_presenter_suppressed);
	assert(runtime.Stop().ok());

	// The admitted loader, not a core name alone, selects the two DS panels.
	hardware.core_info.declared_core = hardware.core_info.descriptor.core.id = "fes.nds";
	mister::NdsLaunchFiles card{"/games/homebrew.nds", 512, "", "", "", "/data", "homebrew"};
	hardware.core_info.descriptor.interfaces.push_back({"fes.fabric.de25-nds-loader", 1, 0, false});
	for (bool required : {false, true}) {
		hardware.core_info.descriptor.interfaces.back().required = required;
		if (required) {
			assert(runtime.LoadNdsCore("/fixture", pkg, card).ok());
			assert(hardware.nds_launch_files.game_id == card.game_id);
			assert(runtime.status().core_data.mode == "persistent");
			assert(runtime.status().core_data.layout.id.empty());
			// A generic load or failed DS admission must not retire the
			// current game, even if the package IDs match.
			const auto generation = runtime.status().generation;
			const auto calls = hardware.core_calls, flushes = hardware.flush_calls;
			assert(runtime.LoadCore("/fixture", pkg).code == ErrorCode::invalid_request);
			hardware.nds_prepare_result = {ErrorCode::save_failed, "unwritable save directory"};
			assert(runtime.LoadNdsCore("/fixture", pkg, card).code == ErrorCode::save_failed);
			hardware.nds_prepare_result = {};
			assert(runtime.status().generation == generation && !rig.closed);
			assert(hardware.core_calls == calls && hardware.flush_calls == flushes);
		} else {
			assert(runtime.LoadNdsCore("/fixture", pkg, card).code == ErrorCode::invalid_request);
			assert(runtime.LoadCore("/fixture", pkg).ok());
		}
		assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
		assert(st.state == "running");
		assert(st.mode == (required ? mister::CpuHdmiDeliveryMode::frame : mister::CpuHdmiDeliveryMode::beam));
		assert(st.scale == (required ? mister::CpuHdmiScaleMode::nearest : mister::CpuHdmiScaleMode::bilinear));
		if (required) {
			auto filters = default_req;
			filters.crt = mister::CpuHdmiCrtMode::crt_full;
			const auto transitions = hardware.presenter_suppress_history.size();
			assert(runtime.CpuHdmi(filters, &st).ok());
			assert(hardware.presenter_suppress_history.size() == transitions);
			assert(st.crt == mister::CpuHdmiCrtMode::none);
		}
		assert(runtime.CpuHdmi(req, &st).ok());
		assert(st.mode == (required ? mister::CpuHdmiDeliveryMode::frame : mister::CpuHdmiDeliveryMode::stripe));
		assert(st.crt == (required ? mister::CpuHdmiCrtMode::none : mister::CpuHdmiCrtMode::scanlines));
		const auto ds = runtime.status();
		const auto touch = [&](unsigned x, unsigned y, bool down) {
			return runtime.SetNdsTouch(ds.runtime_instance, pkg, ds.generation, x, y, down);
		};
		if (!required) {
			assert(touch(520, 480, true).code == ErrorCode::unsupported_interface);
		} else {
			assert(runtime.SetNdsTouch("", pkg, ds.generation, 1, 2, true).code == ErrorCode::invalid_request);
			assert(runtime.SetNdsTouch(ds.runtime_instance, std::string(64, 'a'), ds.generation,
				1, 2, true).code == ErrorCode::invalid_request);
			assert(runtime.SetNdsTouch(ds.runtime_instance, pkg, ds.generation - 1,
				1, 2, false).code == ErrorCode::invalid_request);
			assert(touch(1280, 480, true).code == ErrorCode::invalid_request && !hardware.nds_touch_calls);
			assert(touch(520, 480, true).ok());
			assert((hardware.nds_touch == std::vector<unsigned>{64,64,1}));
			assert(touch(520, 359, true).ok());
			assert((hardware.nds_touch == std::vector<unsigned>{0,0,0}));
			assert(runtime.SetSessionDisplay(pkg, ds.generation, true, true).ok());
			const auto writes = hardware.nds_touch_calls;
			assert(touch(879, 719, true).ok() && hardware.nds_touch_calls == writes);
			assert(runtime.SetSessionDisplay(pkg, ds.generation, false, false).ok());
			assert(touch(879, 719, true).ok());
			assert((hardware.nds_touch == std::vector<unsigned>{255,191,1}));
			assert(runtime.CpuHdmi(stop_req, &st).ok() && !hardware.nds_touch.back());
			assert(touch(879, 719, true).code == ErrorCode::busy);
			assert(touch(879, 719, false).ok());
			hardware.flush_result = {ErrorCode::save_failed, "injected flush failure"};
			assert(runtime.Stop().code == ErrorCode::save_failed);
			assert(runtime.status().core_data.mode == "persistent");
			hardware.flush_result = {};
			assert(runtime.Stop().ok());
			card.data_root.clear();
			card.game_id.clear();
			assert(runtime.LoadNdsCore("/fixture", pkg, card).ok());
			assert(runtime.status().core_data.mode == "volatile");
		}
		assert(runtime.Stop().ok());
	}
	hardware.core_info.descriptor.interfaces.pop_back();

	// A Dreamcast package using the shared capture interface takes its screenshot
	// from CPU HDMI. The native mailbox is still covered by TestDreamcastWipLifecycle.
	rig.closed = false;
	hardware.core_info.declared_core = hardware.core_info.descriptor.core.id = "fes.dreamcast";
	hardware.core_info.descriptor.core.system = "dc";
	hardware.core_result.observed_core = "fes.dreamcast";
	hardware.on_dreamcast_frame = [](std::future<mister::DreamcastFrame>*) {
		assert(false && "active CPU HDMI must bypass the native screenshot mailbox");
	};
	const mister::DreamcastLaunchFiles files{"/bios.bin", "/media/disc.gdi", "/flash.bin"};
	assert(runtime.LoadDreamcastCore("/fixture", pkg, files).ok());
	const auto dreamcast = runtime.status();
	rig.Publish(1, 2, 0x00112233u);
	std::string ppm;
	assert(runtime.CaptureDreamcastFrame(dreamcast.runtime_instance, pkg, dreamcast.generation, &ppm).ok());
	const std::string header = "P6\n1280 720\n255\n";
	assert(ppm.compare(0, header.size(), header) == 0);
	assert(ppm.compare(header.size() + 160 * 3, 3, "\x11\x22\x33", 3) == 0);
	assert(runtime.StopDreamcast().ok());

	// DE25 MiSTer shell 1.3 (mister.nes) + fes.fabric.de25-hps-window + optional
	// fes.capture.de25-native negotiates active fes.capture.de25-native 1.0 and
	// auto-starts CPU HDMI cleanly.
	rig.closed = false;
	hardware.core_info.declared_core = hardware.core_info.descriptor.core.id = "mister.nes";
	hardware.core_info.descriptor.core.system.clear();
	hardware.core_result.observed_core.clear();
	hardware.on_dreamcast_frame = nullptr;
	hardware.core_info.descriptor.target.programming_profile = "de25-mister-shell-v1";
	hardware.core_info.descriptor.abi = {"fes.mister-shell", 1, 3};
	hardware.core_info.descriptor.interfaces = {
		{"fes.audio.pcm-s16-stereo-48k", 1, 0, true},
		{"fes.fabric.de25-hps-window", 1, 0, true},
		{"fes.fabric.de25-scanout", 1, 3, true},
		{"fes.fabric.video.display-plane", 1, 0, true},
		{"fes.gamepad", 1, 0, true},
		{"fes.memory.hps-ddr", 1, 0, true},
		{"fes.video.fixed-720p60", 1, 0, true},
		{"fes.video.session-display", 1, 0, true},
		{"fes.capture.de25-native", 1, 0, false},
	};
	hardware.supported.programming_profiles.push_back("de25-mister-shell-v1");
	hardware.supported.abis = {{"fes.mister-shell", 1, 3, {
		{"fes.audio.pcm-s16-stereo-48k", 1, 0},
		{"fes.fabric.de25-hps-window", 1, 0},
		{"fes.fabric.de25-scanout", 1, 3},
		{"fes.fabric.video.display-plane", 1, 0},
		{"fes.gamepad", 1, 0},
		{"fes.memory.hps-ddr", 1, 0},
		{"fes.video.fixed-720p60", 1, 0},
		{"fes.video.session-display", 1, 0},
	}}};
	assert(runtime.LoadCore("/fixture", pkg).ok());
	const auto& shell_active = runtime.status().capabilities.active_interfaces;
	assert(std::any_of(shell_active.begin(), shell_active.end(), [](const mister::SupportedInterface& item) {
		return item.id == "fes.capture.de25-native" && item.major == 1 && item.minor == 0;
	}));
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running");
	assert(hardware.cpu_hdmi_presenter_suppressed);
	// A port that declares no keyboard takes no keys; one that does, takes them.
	const auto press = [&] {
		const auto now = runtime.status();
		mister::KeyboardHidRows rows{};
		rows[0] = 1u << 4;
		return runtime.SetKeyboardHid(now.runtime_instance, pkg, now.generation, rows);
	};
	assert(press().code == mister::ErrorCode::unsupported_interface);
	assert(runtime.Stop().ok());
	hardware.core_info.descriptor.interfaces.push_back({"fes.keyboard.hid", 1, 0, true});
	hardware.supported.abis[0].interfaces.insert(hardware.supported.abis[0].interfaces.begin() + 5, {"fes.keyboard.hid", 1, 0});
	assert(runtime.LoadCore("/fixture", pkg).ok());
	assert(press().ok());
	assert(runtime.Stop().ok());
}

static void TestHdmiPrShellCpuHdmiLifecycle()
{
	using mister::ErrorCode;
	struct BackendState {
		std::atomic<unsigned> width{960};
		std::vector<std::uint32_t> cap = std::vector<std::uint32_t>(3u * (800u * 600u + 16u), 0);
		std::vector<std::uint32_t> scan = std::vector<std::uint32_t>(2u * (1280u * 720u), 0);
		std::atomic<int> opens{0};
		std::atomic<int> closes{0};
	};
	class MinimalBackend final : public mister::CpuHdmiBackend {
	public:
		MinimalBackend(mister::Hardware& hw, BackendState& st) : hw_(hw), st_(st) {}
		mister::Error Open(mister::CpuHdmiMapping* mapping) override
		{
			for (unsigned i = 0; i < 3; ++i) {
				auto* base = st_.cap.data() + i * (800u * 600u + 16u);
				mapping->capture_slots[i] = base;
				mapping->capture_trailers[i] = base + (800u * 600u);
			}
			for (unsigned i = 0; i < 2; ++i)
				mapping->scanout_slots[i] = st_.scan.data() + i * (1280u * 720u);
			open_ = true;
			++st_.opens;
			return {};
		}
		void Close() override
		{
			if (open_) {
				open_ = false;
				++st_.closes;
			}
		}
		mister::Error BackSlot(std::uint8_t* slot) override { return hw_.MenuBackSlot(slot); }
		mister::Error Present(std::uint8_t slot, std::uint32_t poll_us, mister::MenuDisplayInfo* info) override
		{
			return hw_.PresentMenuSlotPaced(slot, poll_us, info);
		}
		mister::CpuHdmiPicture Picture() override { return {st_.width.load(), mister::CpuHdmiRotation::none}; }
	private:
		mister::Hardware& hw_;
		BackendState& st_;
		bool open_ = false;
	};
	mister_test::FakeHardware hw;
	mister::CoreDescriptor next_desc;
	hw.on_hdmi_pr_shell_switch = [&](std::uint64_t generation) {
		hw.hdmi_pr_shell_status.has_active_descriptor = true;
		hw.hdmi_pr_shell_status.active_descriptor = next_desc;
		hw.hdmi_pr_shell_status.active_core_id = next_desc.core.id;
		hw.menu_status.available = true;
		hw.menu_status.session = true;
		hw.menu_status.core_generation = generation;
		hw.menu_status.package_id = hw.hdmi_pr_shell_status.package_id;
		hw.menu_status.geometry = {1280, 720, 5120, 3686400, 4194304};
	};
	mister_test::CaptureLog log;
	mister::Runtime runtime(hw, log, std::string(32, 'e'), "/proc/self/exe");
	BackendState state;
	runtime.SetCpuHdmiBackendFactory([&] {
		return std::unique_ptr<mister::CpuHdmiBackend>(new MinimalBackend(hw, state));
	});

	assert(runtime.Start().ok());
	mister::HdmiPrShellRequest req;
	mister::HdmiPrShellStatus shell;
	req.action = mister::HdmiPrShellAction::start;
	req.bundle_path = "/tmp/pr-shell";
	req.package_id = std::string(64, 'c');
	assert(runtime.HdmiPrShell(req, &shell).ok());

	auto has_iface = [](const std::vector<mister::SupportedInterface>& ifaces, const char* id) {
		return std::any_of(ifaces.begin(), ifaces.end(), [&](const mister::SupportedInterface& item) {
			return item.id == id && item.major == 1 && item.minor == 0;
		});
	};

	// 1. Switch to fes.simple-game (pong) with de25-native capture -> negotiates & auto-starts CPU-HDMI.
	next_desc = {};
	next_desc.format = 2;
	next_desc.core.id = "fes.pong";
	next_desc.core.system = "pong";
	next_desc.target.platform = "de25_nano";
	next_desc.target.programming_profile = "de25-hdmi-pr-shell-v1";
	next_desc.abi = {"fes.simple-game", 1, 0};
	next_desc.build.id = "000000000000000000000000c0030004";
	next_desc.interfaces = {
		{"fes.gamepad", 1, 0, true},
		{"fes.memory.hps-ddr", 1, 0, true},
		{"fes.fabric.de25-hps-window", 1, 0, true},
		{"fes.fabric.de25-scanout", 1, 3, true},
		{"fes.video.session-display", 1, 0, true},
		{"fes.capture.de25-native", 1, 0, false},
	};
	hw.supported.abis = {{"fes.simple-game", 1, 0, {
		{"fes.gamepad", 1, 0},
		{"fes.memory.hps-ddr", 1, 0},
		{"fes.fabric.de25-hps-window", 1, 0},
		{"fes.fabric.de25-scanout", 1, 3},
		{"fes.video.session-display", 1, 0},
	}}};

	req = {};
	req.action = mister::HdmiPrShellAction::switch_persona;
	req.persona = "pong";
	assert(runtime.HdmiPrShell(req, &shell).ok());
	assert(has_iface(runtime.status().capabilities.active_interfaces, "fes.capture.de25-native"));
	assert(has_iface(runtime.status().capabilities.active_interfaces, "fes.video.session-display"));
	mister::CpuHdmiStatus st;
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running" && state.opens.load() == 1);
	const auto pong_pic = runtime.status().menu_display.picture;
	assert(pong_pic.x == mister::CpuHdmiScaler::kPictureLeft && pong_pic.y == 0 &&
		pong_pic.w == mister::CpuHdmiScaler::kPictureWidth &&
		pong_pic.h == mister::CpuHdmiScaler::kPictureHeight);
	assert(runtime.status().menu_display.paused.empty());
	hw.paused_button = "l";
	assert(runtime.status().menu_display.paused == "l");
	hw.paused_button.clear();

	// 2. Live overlay toggle works while CPU-HDMI runs on the persistent shell.
	const std::uint64_t pong_gen = runtime.status().generation;
	assert(runtime.SetSessionDisplay(shell.package_id, pong_gen, true, true).ok());
	assert(runtime.status().menu_display.available && runtime.status().menu_display.launcher_focus);
	assert(runtime.SetSessionDisplay(shell.package_id, pong_gen, false, false).ok());
	assert(!runtime.status().menu_display.available && !runtime.status().menu_display.launcher_focus);
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running");

	// 3. Failed precheck switch (!mutation_attempted) restores CPU-HDMI on still-running persona.
	// The restarted presenter reports the shape the core asks for by then.
	state.width.store(1080);
	hw.hdmi_pr_shell_switch_result = {{ErrorCode::invalid_request, "bad persona", "admission"}, false, ""};
	req.persona = "missing";
	assert(runtime.HdmiPrShell(req, &shell).code == ErrorCode::invalid_request);
	assert(runtime.status().generation == pong_gen);
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running" && state.opens.load() == 2 && state.closes.load() == 1);
	const auto wide_pic = runtime.status().menu_display.picture;
	assert(wide_pic.x == 100 && wide_pic.y == 0 && wide_pic.w == 1080 && wide_pic.h == 720);
	state.width.store(960);
	hw.hdmi_pr_shell_switch_result = {};

	// 4. Switch to fes.computer 1.1 (486sx) with pc386-native stops previous worker and auto-starts new one.
	next_desc = {};
	next_desc.format = 2;
	next_desc.core.id = "fes.pc386";
	next_desc.core.system = "pc386";
	next_desc.target.platform = "de25_nano";
	next_desc.target.programming_profile = "de25-hdmi-pr-shell-v1";
	next_desc.abi = {"fes.computer", 1, 1};
	next_desc.build.id = "000000000000000000000000c0030003";
	next_desc.interfaces = {
		{"fes.pc386.machine", 1, 0, true},
		{"fes.memory.hps-ddr", 1, 0, true},
		{"fes.fabric.de25-hps-window", 1, 0, true},
		{"fes.fabric.de25-scanout", 1, 3, true},
		{"fes.video.session-display", 1, 0, true},
		{capture_interface, 1, 0, false},
	};
	hw.supported.abis = {{"fes.computer", 1, 1, {
		{"fes.pc386.machine", 1, 0},
		{"fes.memory.hps-ddr", 1, 0},
		{"fes.fabric.de25-hps-window", 1, 0},
		{"fes.fabric.de25-scanout", 1, 3},
		{"fes.video.session-display", 1, 0},
	}}};
	req.persona = "486sx";
	assert(runtime.HdmiPrShell(req, &shell).ok());
	assert(has_iface(runtime.status().capabilities.active_interfaces, capture_interface));
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "running" && state.opens.load() == 3 && state.closes.load() == 2);

	// 4b. Pre-advertised fes.capture.de25-native on fes.application must not duplicate.
	next_desc = {};
	next_desc.format = 2;
	next_desc.core.id = "fes.coleco";
	next_desc.core.system = "coleco";
	next_desc.target.platform = "de25_nano";
	next_desc.target.programming_profile = "de25-hdmi-pr-shell-v1";
	next_desc.abi = {"fes.application", 1, 0};
	next_desc.build.id = "000000000000000000000000c003000d";
	next_desc.interfaces = {
		{"fes.gamepad.ports", 1, 0, true},
		{"fes.memory.hps-ddr", 1, 0, true},
		{"fes.fabric.de25-hps-window", 1, 0, true},
		{"fes.fabric.de25-scanout", 1, 3, true},
		{"fes.video.session-display", 1, 0, true},
		{"fes.capture.de25-native", 1, 0, false},
	};
	hw.supported.abis = {{"fes.application", 1, 0, {
		{"fes.capture.de25-native", 1, 0},
		{"fes.fabric.de25-hps-window", 1, 0},
		{"fes.fabric.de25-scanout", 1, 3},
		{"fes.gamepad.ports", 1, 0},
		{"fes.memory.hps-ddr", 1, 0},
		{"fes.video.session-display", 1, 0},
	}}};
	req.persona = "coleco";
	assert(runtime.HdmiPrShell(req, &shell).ok());
	const auto count_iface = [](const std::vector<mister::SupportedInterface>& ifaces, const char* id) {
		return std::count_if(ifaces.begin(), ifaces.end(), [&](const mister::SupportedInterface& item) {
			return item.id == id;
		});
	};
	assert(count_iface(runtime.status().capabilities.active_interfaces, "fes.capture.de25-native") == 1);
	for (const auto& abi : runtime.status().capabilities.abis) {
		if (abi.id == "fes.application") {
			assert(count_iface(abi.interfaces, "fes.capture.de25-native") == 1);
		}
	}

	// 5. stop_to_idle stops CPU-HDMI cleanly; shutdown succeeds.
	req = {};
	req.action = mister::HdmiPrShellAction::stop_to_idle;
	assert(runtime.HdmiPrShell(req, &shell).ok());
	assert(runtime.CpuHdmi(mister::CpuHdmiRequest{mister::CpuHdmiAction::status}, &st).ok());
	assert(st.state == "stopped" && state.closes.load() == 4);

	req = {};
	req.action = mister::HdmiPrShellAction::shutdown;
	assert(runtime.HdmiPrShell(req, &shell).ok());
}
#endif

int main(int argc, char** argv)
{
#if defined(__linux__)
	if (argc > 1 && std::string(argv[1]) == "--persistent-video") return CaptureTestReader(argc,argv);
	if (argc > 1 && std::string(argv[1]) == "--de25-window-fd") return CaptureDe25TestReader(argc, argv);
	if (argc == 2 && std::string(argv[1]) == "--capture-daemon") return CaptureTestDaemon();
	TestSst1Lease();
	TestNativeCaptureLifecycle();
	TestDe25NativeCaptureClocks();
	TestCoreNativeFrame();
#else
	(void)argc; (void)argv;
#endif
 TestDreamcastWipLifecycle();
 TestDreamcastMemoryFaultRetiresBeforeColdLaunch();
 TestStartWithSelectedMenuAvoidsSplash();
 TestComputerSessionDisplayPresentsFramesAndRestoresVideo();
 TestSessionDisplayBindingsFocusAndFrameRevocation();
 TestFesCoreOverlaySessionDisplay();
 TestMatrixKeyboardRejectsPreviousRuntimeInstance();
 TestMissingRuntimeEntropyRefusesKeyboardWrites();
 TestSessionDisplayMachineFocusKeepsInput();
 TestSessionDisplayFailuresNeverReloadIdleOrRetireCore();
 TestSessionCloseAndStopWaitForInFlightFrame();
 TestComputerMediaWaitsForInFlightSessionFrame();
 TestLibraryDiskPersistenceFailureRetainsSession();
 TestMenuFrameYieldsToLifecycleOps();
 TestMenuLifecycleWaitIsBounded();
 TestStaleMenuErrorIsNotPromotedOntoIdleStatus();
 TestMenuFrameYieldsToCoreDataAndLaunch();
 TestMenuFrameWaitIsBounded();
 TestMenuGenerationAndPreparationFencing();TestMenuFramesTakeTurnsWithCaptures();
 TestIdleDisplayHealthReprogramsLostMenuScanout();
 TestPublishedScanoutVerdictDropsOnAPresent();
 TestMenuFrameMappingRequiresExplicitClientAgreement();
 TestMenuFramesAlternateSlots();
 TestMenuBlitterGrantTakesCpuFramesUntilAList();
 TestMenuPreparationFencesLifecycle();
 TestMenuPresentationFailureUsesIdleRecovery();
 TestRecoveredMenuFrameErrorClearsOnlyAfterConfirmedRedraw();
 TestMenuFrameRecoveryRequiresHealthyAvailableMenu();
 TestMenuIdleStopAndPreMutationFailurePreserveFences();
	TestComputerMouseBindingAndFaultRetirement();
	TestComputerKeyboardBindingSerializationAndFaults();
	TestKeyboardSnapshotsQueueBehindEventService();
	TestKeyboardSnapshotsAreClearedOnGenerationRetirement();
	TestComputerMediaUnitsStayLiveAndReportUnitState();
	TestStaticCompositionRequiresStopAndReportsExactSelection();
	TestCompositionUsesExistingLifecycle();
	TestMediaDataDiscardNeedsAnIdleRuntime();
	TestControllerSnapshotBindingAndFaultCleanup();
	TestCoreSettingsAreBoundToTheRunningGeneration();
	TestStreamBindingCapacityOwnershipAndStop();
	TestLiveMediaGenerationBindingAndBusy();
	TestInputFaultDuringFailedSaveCannotDiscardSnapshot();
	TestInputFaultDuringRestoreIsOwnedByRestoredGeneration();
	TestSaveFailurePreservesSessionForStopRetry();
	TestSaveFailureInputRestoreFailureRequiresRecovery();
	TestStartLoadsIdleOnceAndPublishesIdle();
	TestNonMenuIdlePublishesIdleWithoutReboot();
	TestProbeLessIdlePublishesIdleWithoutReboot();
	TestFailedStartRequiresReboot();
	TestUnsupportedPackageLeavesRunningSessionExactlyUntouched();
	TestPackageSaveFailurePreventsProgrammingAndRetainsActiveGeneration();
	TestInputFaultFlushesBoundCartridge();
	TestPackageGenerationsRejectOldFaultsAndAcceptTheActiveFault();
	TestDevelopmentPathRejectsEmbeddedNulBeforeHardwareMutation();
	TestBlockedLaunchPublishesStarting();
	TestConcurrentMutationReturnsBusyWithoutQueueing();
	TestRejectedMutationLogCanReadStatusWithoutDeadlock();
	TestStatusRemainsReadableDuringMutation();
	TestSuccessfulGameRecordsIdentity();
	TestPreMutationFailureDoesNotCleanUp();
	TestPostMutationFailureCleansUpExactlyOnce();
	TestSuccessfulCleanupPreservesPrimaryError();
	TestFailedCleanupRequiresReboot();
	TestDevelopmentHasNoGameIdentity();
	TestEveryDevelopmentFailureUsesItsMutationBoundary();
	TestDevelopmentCleanupFailureRequiresReboot();
	TestStopFromBothRunningStatesLoadsIdleOnce();
 TestLibraryMenuRejectedBeforeDataPreparation();
	TestInitialMediaGameIDMismatchRejectedBeforeHardwareMutation();
	TestStopFromIdleIsIdempotent();
	TestStopFromRebootRequiredDoesNotCallHardware();
	TestRecoverIdleRetriesProgramFromRebootRequired();
	TestRecoverIdleFailureStaysRebootRequired();
	TestRebootRequiredRejectsBothLaunchKinds();
	TestFailedStartAndStopNeverPerformSecondCleanup();
	TestPostMutationFailureLogsCleanupAndPrimary();
	TestFailedCleanupLogsBothFailuresAndDevelopmentInventsNoIdentity();
	TestRuntimeOwnsFaultSinkBeforeStartupAndReleasesItOnDestruction();
	TestStopAndImmediateRelaunchUseStrictlyNewGenerations();
	TestFaultQueuedDuringLaunchRunsOffReporterAndCleansActiveGenerationOnce();
	TestStaleFaultCannotCleanOrOverwriteANewerGeneration();
	TestActiveInputFaultCleanupFailureRequiresReboot();
	TestActiveFaultRetiresPublishedIdentityBeforeBlockedRecovery();
	TestQueuedActiveFaultReservesCleanupBeforeStopAndPreservesError();
	TestInspectionAndProtocol2IdentityShareTheLifecycleGeneration();
#if defined(__linux__)
	TestCpuHdmiRuntimeLifecycle();
	TestHdmiPrShellCpuHdmiLifecycle();
#endif
	{
		Fixture f;
		assert(f.runtime.Start().ok());
		mister::HdmiPrShellRequest req;
		mister::HdmiPrShellStatus shell;
		req.action = mister::HdmiPrShellAction::start;
		req.bundle_path = "/tmp/pr-shell";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		mister::MediaUnitCapability unit;
		unit.unit = 0;
		unit.interface = {"fes.media.ata-disk", 1, 0};
		unit.persistence_mode = "persistent";
		unit.game_id = "dos";
		unit.base_media_id = std::string(64, 'a');
		f.hardware.supported.media_units = {unit};
		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "pc286";
		req.game_id = "dos";
		req.has_ata_disk = true;
		req.ata_disk.path = "/tmp/dos.img";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(f.hardware.hdmi_pr_shell_last_has_ata && f.hardware.hdmi_pr_shell_last_game_id == "dos");
		assert(f.hardware.hdmi_pr_shell_last_ata.path == "/tmp/dos.img");
		assert(f.runtime.status().core_data.mode == "persistent");
	}
	{
		Fixture f;
		const std::string menu_id(64, 'a');
		assert(f.runtime.Start("/tmp/menu", menu_id).ok());
		assert(f.runtime.status().menu_display.available);
		assert(f.hardware.idle_calls == 0 && f.hardware.menu_configure_calls == 1);

		mister::HdmiPrShellRequest req;
		mister::HdmiPrShellStatus shell;
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(!shell.active);

		req.action = mister::HdmiPrShellAction::start;
		req.bundle_path = "/tmp/pr-shell";
		req.package_id = std::string(64, 'c');
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active && shell.scanout_active && shell.active_persona == "idle");
		assert(f.hardware.hdmi_pr_shell_expected_package_id == std::string(64, 'c'));
		assert(shell.package_id == std::string(64, 'c'));
		assert(!f.runtime.status().menu_display.available);
		// Starting twice refuses busy without mutating hardware.
		assert(f.runtime.HdmiPrShell(req, &shell).code == ErrorCode::busy);
		assert(f.hardware.hdmi_pr_shell_start_calls == 1);

		// Idle display health check is suppressed while the persistent shell owns scanout.
		f.hardware.check_idle_display_result = {ErrorCode::io_failed, "menu gone", "menu"};
		assert(f.runtime.CheckIdleDisplayHealth().ok());
		assert(f.hardware.check_idle_display_calls == 0);

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "zx81";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "zx81" && shell.core_running && !shell.window_open);
		assert(f.runtime.status().state == State::running_development);
		const std::uint64_t zx81_gen = f.runtime.status().generation;
		assert(zx81_gen > 0 && f.runtime.status().core == "fes.zx81" &&
			f.runtime.status().system.empty() &&
			f.runtime.status().active_package.descriptor.core.system == "zx81" &&
			f.runtime.status().core_data.mode == "volatile");
		assert(f.runtime.status().capabilities.media_units.size() == 1);
		const std::string instance_id = f.runtime.status().runtime_instance;
		assert(f.runtime.SetKeyboardHid(instance_id, std::string(64, 'c'), zx81_gen, {}).ok());
		assert(f.hardware.keyboard_hid_calls == 1);
		assert(f.runtime.SetController(std::string(64, 'c'), zx81_gen, 0, 1, 0).ok());
		assert(f.hardware.controller_calls == 1);
		{
			char dir_tmpl[] = "/tmp/fes-pr-rt-XXXXXX";
			char* dir = mkdtemp(dir_tmpl);
			assert(dir != nullptr);
			const std::string tape = std::string(dir) + "/test.p";
			{
				std::ofstream out(tape, std::ios::binary);
				out << std::string(64, 'x');
				assert(out.good());
			}
			assert(f.runtime.InsertMedia(tape, std::string(64, 'c'), zx81_gen, 0, 64).ok());
			assert(f.hardware.insert_media_calls == 1);
			assert(f.runtime.EjectMedia(std::string(64, 'c'), zx81_gen, 0).ok());
			assert(f.hardware.eject_media_calls == 1);
			unlink(tape.c_str());
			rmdir(dir);
		}

		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "486sx";
		req.requires_hps_window = true;
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "486sx" && shell.window_open && shell.hot_swap_count == 2);
		assert(f.runtime.status().state == State::running_development);
		const std::uint64_t pc_gen = f.runtime.status().generation;
		assert(pc_gen > zx81_gen && f.runtime.status().core == "fes.pc386");
		assert(f.runtime.SendMouseRelative(std::string(64, 'c'), pc_gen, 4, -2, 1).ok());
		assert(f.hardware.mouse_calls == 1);

		// Async input fault while a PR persona is running recovers via StopHdmiPrShellToIdle
		// (keeping persistent HDMI scanout alive instead of LoadIdle).
		const int idle_before_shell_fault = f.hardware.idle_calls;
		const int stop_idle_before_fault = f.hardware.hdmi_pr_shell_stop_to_idle_calls;
		f.hardware.ReportFault(pc_gen, {ErrorCode::io_failed, "pr bridge fault", "input"});
		for (int i = 0; i < 100 && f.runtime.status().state != State::idle; ++i) {
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		}
		assert(f.runtime.status().state == State::idle);
		assert(f.hardware.hdmi_pr_shell_stop_to_idle_calls == stop_idle_before_fault + 1);
		assert(f.hardware.idle_calls == idle_before_shell_fault);

		// Re-switch and verify Stop() tears down active running PR persona cleanly.
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(f.runtime.status().state == State::running_development);
		const int shut_before_stop = f.hardware.hdmi_pr_shell_shutdown_calls;
		assert(f.runtime.Stop().ok());
		assert(f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_stop + 1);
		assert(f.runtime.status().state == State::idle && f.hardware.idle_calls == idle_before_shell_fault + 1);

		// Re-start for explicit stop_to_idle -> shutdown assertions.
		req = {};
		req.action = mister::HdmiPrShellAction::start;
		req.bundle_path = "/tmp/pr-shell";
		req.package_id = std::string(64, 'c');
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "spectrum";
		req.firmware_path = "/tmp/spectrum-48k.rom";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "spectrum" && shell.core_running && !shell.window_open);
		assert(f.hardware.hdmi_pr_shell_last_firmware_path == "/tmp/spectrum-48k.rom");
		assert(f.runtime.status().core == "fes.spectrum");

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "c64";
		req.firmware_path = "/tmp/c64-pal.bin";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "c64" && shell.core_running && !shell.window_open);
		assert(f.hardware.hdmi_pr_shell_last_firmware_path == "/tmp/c64-pal.bin");
		assert(f.runtime.status().core == "fes.c64");

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "pcxt";
		req.requires_hps_window = true;
		req.firmware_path = "/tmp/pcxt.rom";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "pcxt" && shell.core_running && shell.window_open);
		assert(f.hardware.hdmi_pr_shell_last_firmware_path == "/tmp/pcxt.rom");
		assert(f.runtime.status().core == "fes.pcxt-dos");

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "zx81";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());

		// Pending unsaved state must abort switch, stop_to_idle, and shutdown with save_failed
		// without tearing down the running persona or generation.
		const auto saved_gen = f.runtime.status().generation;
		const int sw_before_save_fail = f.hardware.hdmi_pr_shell_switch_calls;
		const int stop_idle_before_save_fail = f.hardware.hdmi_pr_shell_stop_to_idle_calls;
		const int shut_before_save_fail = f.hardware.hdmi_pr_shell_shutdown_calls;
		f.hardware.flush_result = {ErrorCode::save_failed, "unsaved ZX81 tape snapshot", "media_data"};
		for (auto action : {mister::HdmiPrShellAction::switch_persona,
			mister::HdmiPrShellAction::stop_to_idle,
			mister::HdmiPrShellAction::shutdown}) {
			mister::HdmiPrShellRequest blocked;
			blocked.action = action;
			if (action == mister::HdmiPrShellAction::switch_persona) blocked.persona = "pong";
			assert(f.runtime.HdmiPrShell(blocked, &shell).code == ErrorCode::save_failed);
			assert(f.runtime.status().state == State::running_development);
			assert(f.runtime.status().generation == saved_gen);
			assert(f.runtime.status().core == "fes.zx81");
		}
		assert(f.hardware.hdmi_pr_shell_switch_calls == sw_before_save_fail);
		assert(f.hardware.hdmi_pr_shell_stop_to_idle_calls == stop_idle_before_save_fail);
		assert(f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_save_fail);
		f.hardware.flush_result = {};

		// Destructive detachment failure must transition runtime back to idle without restoring input.
		const int restore_before_detach_fail = f.hardware.restore_input_calls;
		f.hardware.hdmi_pr_shell_switch_result = {{ErrorCode::io_failed, "input detach failed", "input"}, true, ""};
		f.hardware.hdmi_pr_shell_switch_poisoned = false;
		mister::HdmiPrShellRequest detach_sw;
		detach_sw.action = mister::HdmiPrShellAction::switch_persona;
		detach_sw.persona = "pong";
		assert(f.runtime.HdmiPrShell(detach_sw, &shell).code == ErrorCode::io_failed);
		assert(f.runtime.status().state == State::idle);
		assert(f.hardware.restore_input_calls == restore_before_detach_fail);
		f.hardware.hdmi_pr_shell_switch_result = {};

		// Immediate input worker fault reported before SwitchHdmiPrShellPersona returns
		// must be retained and processed by FaultLoop once the switch commits.
		const int stop_idle_before_early_fault = f.hardware.hdmi_pr_shell_stop_to_idle_calls;
		f.hardware.on_hdmi_pr_shell_switch = [&](std::uint64_t gen) {
			f.hardware.ReportFault(gen, {ErrorCode::io_failed, "early input worker exit", "input"});
		};
		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "pong";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		f.hardware.on_hdmi_pr_shell_switch = nullptr;
		for (int i = 0; i < 400 && f.runtime.status().state != State::idle; ++i) {
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		}
		assert(f.runtime.status().state == State::idle);
		assert(f.runtime.status().error.code == ErrorCode::io_failed);
		assert(f.runtime.status().error.message == "early input worker exit");
		assert(f.hardware.hdmi_pr_shell_stop_to_idle_calls == stop_idle_before_early_fault + 1);

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "spectrum";
		req.firmware_path = "/tmp/spectrum-48k.rom";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "spectrum" && shell.core_running && !shell.window_open);
		assert(f.hardware.hdmi_pr_shell_last_firmware_path == "/tmp/spectrum-48k.rom");
		assert(f.runtime.status().core == "fes.spectrum");

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "c64";
		req.firmware_path = "/tmp/c64-pal.bin";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "c64" && shell.core_running && !shell.window_open);
		assert(f.hardware.hdmi_pr_shell_last_firmware_path == "/tmp/c64-pal.bin");
		assert(f.runtime.status().core == "fes.c64");

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "pcxt";
		req.requires_hps_window = true;
		req.firmware_path = "/tmp/pcxt.rom";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "pcxt" && shell.core_running && shell.window_open);
		assert(f.hardware.hdmi_pr_shell_last_firmware_path == "/tmp/pcxt.rom");
		assert(f.runtime.status().core == "fes.pcxt-dos");

		req = {};
		req.action = mister::HdmiPrShellAction::switch_persona;
		req.persona = "zx81";
		assert(f.runtime.HdmiPrShell(req, &shell).ok());

		req = {};
		req.action = mister::HdmiPrShellAction::stop_to_idle;
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(shell.active_persona == "idle" && !shell.window_open && !shell.core_running);
		assert(f.runtime.status().state == State::idle);

		// Shutdown restores prior DE25 MENU via LoadIdle().
		const int shut_before_explicit = f.hardware.hdmi_pr_shell_shutdown_calls;
		const int idle_before_explicit = f.hardware.idle_calls;
		req.action = mister::HdmiPrShellAction::shutdown;
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(!shell.active && f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_explicit + 1);
		assert(f.hardware.idle_calls == idle_before_explicit + 1);
		assert(f.runtime.status().state == State::idle);
		// Shutdown while inactive is idempotent.
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_explicit + 1);

		// Tier-1 -> Tier-2 handoff: LoadCore automatically tears down active shell before loading.
		req = {};
		req.action = mister::HdmiPrShellAction::start;
		req.bundle_path = "/tmp/pr-shell";
		const int shut_before_handoff = f.hardware.hdmi_pr_shell_shutdown_calls;
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(f.runtime.LoadCore("/tmp/core", std::string(64, 'a')).ok());
		assert(f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_handoff + 1);
		assert(f.hardware.core_calls == 1);
		assert(f.runtime.Stop().ok());

		// Poisoned SwitchPersona retains shell ownership across reboot_required
		// so RecoverIdle() must retire ShutdownHdmiPrShell before LoadIdle().
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		f.hardware.hdmi_pr_shell_switch_result = {{ErrorCode::program_failed, "PR swap failed", "program"}, true, ""};
		f.hardware.hdmi_pr_shell_switch_poisoned = true;
		mister::HdmiPrShellRequest bad_sw;
		bad_sw.action = mister::HdmiPrShellAction::switch_persona;
		bad_sw.persona = "zx81";
		assert(!f.runtime.HdmiPrShell(bad_sw, &shell).ok());
		assert(shell.poisoned);
		assert(f.runtime.status().state == State::reboot_required);

		const int idle_before_failed_recover = f.hardware.idle_calls;
		const int shut_before_failed_recover = f.hardware.hdmi_pr_shell_shutdown_calls;
		f.hardware.hdmi_pr_shell_shutdown_result = {{ErrorCode::io_failed, "shutdown failed", "recovery"}, false, ""};
		f.hardware.hdmi_pr_shell_shutdown_poisoned = true;
		assert(!f.runtime.RecoverIdle().ok());
		assert(f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_failed_recover + 1);
		assert(f.hardware.idle_calls == idle_before_failed_recover);
		assert(f.runtime.status().state == State::reboot_required);

		f.hardware.hdmi_pr_shell_shutdown_result = {};
		f.hardware.hdmi_pr_shell_shutdown_poisoned = false;
		assert(f.runtime.RecoverIdle().ok());
		assert(f.hardware.hdmi_pr_shell_shutdown_calls == shut_before_failed_recover + 2);
		assert(f.hardware.idle_calls == idle_before_failed_recover + 1);
		assert(f.runtime.status().state == State::idle);
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		req = {};
		req.action = mister::HdmiPrShellAction::shutdown;
		assert(f.runtime.HdmiPrShell(req, &shell).ok());
		assert(!shell.poisoned && !shell.active);
	}
	{
		// Unified CaptureFrame: idle MENU supports auto/display, rejects raw;
		// non-capture running core is rejected cleanly.
		Fixture f;
		assert(f.runtime.Start().ok());
		mister::CapturedFrame out;
		assert(f.runtime.CaptureFrame(mister::FrameCaptureSource::auto_select, &out).code == ErrorCode::unsupported_target);
		f.hardware.menu_status.available = true;
		f.hardware.menu_status.displayed_sequence = 5;
		f.hardware.menu_status.geometry = {1280, 720, 5120, 3686400, 4194304};
		f.hardware.capture_menu_frame = [](mister::CapturedFrame* dst) -> mister::Error {
			dst->source = "menu";
			dst->capture_format = "bgrx8888";
			dst->width = 2;
			dst->height = 1;
			dst->stride = 6;
			dst->sequence = 5;
			dst->rgb24.assign("\x11\x22\x33\x44\x55\x66", 6);
			return {};
		};
		assert(f.runtime.ConfigureMenuPackage("/tmp/menu", std::string(64, 'a')).ok());
		assert(f.runtime.CaptureFrame(mister::FrameCaptureSource::raw, &out).code == ErrorCode::unsupported_target);
		assert(f.runtime.CaptureFrame(mister::FrameCaptureSource::auto_select, &out).ok());
		assert(out.source == "menu" && out.width == 2 && out.height == 1 && out.sequence == 5 && out.monotonic_ns > 0);
		assert(out.rgb24 == std::string("\x11\x22\x33\x44\x55\x66", 6));
		assert(f.runtime.CaptureFrame(mister::FrameCaptureSource::display, &out).ok());
		assert(out.source == "menu");
	}
	{
		Fixture f;
		assert(f.runtime.Start().ok());
		mister::CapturedAudioChunk chunk;
		assert(f.runtime.CaptureAudio(0, &chunk).ok());
		assert(chunk.sample_rate == 48000 && chunk.channels == 2 && chunk.frames > 0);
		assert(chunk.pcm.size() == static_cast<std::size_t>(chunk.frames) * 4u);
		assert(chunk.sequence != 0 && chunk.monotonic_ns != 0);
		mister::CapturedAudioChunk next;
		assert(f.runtime.CaptureAudio(chunk.sequence, &next).ok());
		assert(next.sequence != chunk.sequence);
	}
	{
		// Generic FPGA audio capture FIFO (0x4143): clears on attach, preserves
		// attachment and buffered samples across busy polls, emits stereo
		// fpga_fifo chunks, and falls back to silence if unavailable.
		Fixture f;
		std::atomic<bool> fifo_present{true};
		std::atomic<int> clears{0};
		std::atomic<int> calls{0};
		f.hardware.read_audio_capture_fifo = [&](std::int16_t* out, std::size_t max_frames,
				std::size_t* got, bool clear_first) -> mister::Hardware::AudioCaptureFifoRead {
			if (!fifo_present.load()) {
				*got = 0;
				return mister::Hardware::AudioCaptureFifoRead::unavailable;
			}
			const int n = calls.fetch_add(1);
			if (n == 1 || n == 2) {
				*got = 0;
				return mister::Hardware::AudioCaptureFifoRead::busy;
			}
			if (clear_first) clears.fetch_add(1);
			if (n == 0 || n == 3) {
				const std::size_t base = (n == 3) ? 480u : 0u;
				const std::size_t frames = std::min<std::size_t>(max_frames, 480);
				for (std::size_t i = 0; i < frames; ++i) {
					const std::size_t idx = base + i;
					out[i * 2] = static_cast<std::int16_t>(100 + idx);
					out[i * 2 + 1] = static_cast<std::int16_t>(-200 - static_cast<int>(idx));
				}
				*got = frames;
			} else {
				*got = 0;
			}
			return mister::Hardware::AudioCaptureFifoRead::ok;
		};
		assert(f.runtime.Start().ok());
		mister::CapturedAudioChunk live;
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
		std::uint32_t after = 0;
		bool saw_fifo = false;
		while (std::chrono::steady_clock::now() < deadline && !saw_fifo) {
			if (f.runtime.CaptureAudio(after, &live).ok()) {
				after = live.sequence;
				if (live.source == "fpga_fifo") saw_fifo = true;
			}
		}
		assert(saw_fifo && clears.load() == 1);
		assert(live.frames == 960 && live.pcm.size() == 960u * 4u);
		const auto* stereo = reinterpret_cast<const std::int16_t*>(live.pcm.data());
		assert(stereo[0] == 100 && stereo[1] == -200);
		assert(stereo[480 * 2] == 580 && stereo[480 * 2 + 1] == -680);

		fifo_present.store(false);
		bool saw_silence = false;
		const auto fb_deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
		while (std::chrono::steady_clock::now() < fb_deadline && !saw_silence) {
			if (f.runtime.CaptureAudio(after, &live).ok()) {
				after = live.sequence;
				if (live.source == "silence") saw_silence = true;
			}
		}
		assert(saw_silence);
	}
	{
		// The read that attaches finds the FIFO just emptied. The first block
		// still comes from the FIFO, because a stream reports its first source.
		Fixture f;
		std::atomic<int> calls{0};
		f.hardware.read_audio_capture_fifo = [&](std::int16_t* out, std::size_t max_frames,
				std::size_t* got, bool clear_first) -> mister::Hardware::AudioCaptureFifoRead {
			const int n = calls.fetch_add(1);
			assert(clear_first == (n == 0));
			*got = n == 0 ? 0 : std::min<std::size_t>(max_frames, 96);
			std::fill(out, out + *got * 2, std::int16_t{7});
			return mister::Hardware::AudioCaptureFifoRead::ok;
		};
		assert(f.runtime.Start().ok());
		mister::CapturedAudioChunk first;
		assert(f.runtime.CaptureAudio(0xffffffffu, &first).ok());
		assert(first.first_sequence == 1 && first.source == "fpga_fifo");
	}
	{
		// Samples lost to a full FIFO show as a sequence gap, after the frames
		// it kept and before the ones that follow.
		Fixture f;
		std::atomic<int> calls{0};
		f.hardware.read_audio_capture_fifo = [&](std::int16_t* out, std::size_t max_frames,
				std::size_t* got, bool) -> mister::Hardware::AudioCaptureFifoRead {
			const int n = calls.fetch_add(1);
			*got = n < 2 ? 2048 : 0;
			assert(*got <= max_frames);
			for (std::size_t i = 0; i < *got; ++i)
				out[i * 2] = out[i * 2 + 1] = static_cast<std::int16_t>(1 + i + n * 10000);
			return n == 0 ? mister::Hardware::AudioCaptureFifoRead::overflowed : mister::Hardware::AudioCaptureFifoRead::ok;
		};
		assert(f.runtime.Start().ok());
		std::vector<std::int16_t> heard;
		std::vector<std::size_t> gaps;
		// after_seq 0 starts at the newest block, so ask from before the first.
		std::uint32_t after = 0xffffffffu;
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
		while (heard.size() < 4096 && std::chrono::steady_clock::now() < deadline) {
			mister::CapturedAudioChunk chunk;
			if (!f.runtime.CaptureAudio(after, &chunk).ok()) continue;
			if (chunk.source == "fpga_fifo") {
				if (!heard.empty() && chunk.first_sequence != after + 1) gaps.push_back(heard.size());
				const auto* stereo = reinterpret_cast<const std::int16_t*>(chunk.pcm.data());
				for (std::uint32_t i = 0; i < chunk.frames; ++i) heard.push_back(stereo[i * 2]);
			}
			after = chunk.sequence;
		}
		assert(heard.size() == 4096 && heard[2047] == 2048 && heard[2048] == 10001);
		assert(gaps == std::vector<std::size_t>{2048});
	}
#if defined(__linux__)
	{
		Fixture f;
		const int fd = memfd_create("runtime-audio-window", MFD_CLOEXEC);
		assert(fd >= 0);
		assert(ftruncate(fd, 0x01005000 + 64 * 1024 + 4096) == 0);
		std::atomic<int> dups{0};
		f.hardware.duplicate_native_capture_window = [&](int* out) {
			*out = fcntl(fd, F_DUPFD_CLOEXEC, 0);
			if (*out < 0) return mister::Error{ErrorCode::io_failed, "dup audio window", "capture"};
			dups.fetch_add(1);
			return mister::Error{};
		};
		assert(f.runtime.Start().ok());
		assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
		mister::CapturedAudioChunk chunk;
		assert(f.runtime.CaptureAudio(0, &chunk).ok());
		const auto mapped_deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
		while (dups.load() == 0 && std::chrono::steady_clock::now() < mapped_deadline)
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		assert(dups.load() >= 1);
		const int mapped = dups.load();
		assert(f.runtime.Stop().ok());
		mister::CapturedAudioChunk after;
		assert(f.runtime.CaptureAudio(0, &after).ok());
		const auto remap_deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
		while (dups.load() <= mapped && std::chrono::steady_clock::now() < remap_deadline)
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		assert(dups.load() > mapped);
		close(fd);
	}
	{
		Fixture f;
		const int fd = memfd_create("runtime-audio-stop-window", MFD_CLOEXEC);
		assert(fd >= 0);
		assert(ftruncate(fd, 0x01005000 + 64 * 1024 + 4096) == 0);
		std::atomic<int> dups{0};
		f.hardware.duplicate_native_capture_window = [&](int* out) {
			*out = fcntl(fd, F_DUPFD_CLOEXEC, 0);
			if (*out < 0) return mister::Error{ErrorCode::io_failed, "dup audio window", "capture"};
			dups.fetch_add(1);
			return mister::Error{};
		};
		assert(f.runtime.Start().ok());
		assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
		mister::CapturedAudioChunk chunk;
		assert(f.runtime.CaptureAudio(0, &chunk).ok());
		const auto mapped_deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
		while (dups.load() == 0 && std::chrono::steady_clock::now() < mapped_deadline)
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		assert(dups.load() >= 1);
		const int mapped = dups.load();
		f.hardware.BlockNextIdle();
		std::thread stopper([&] { assert(f.runtime.Stop().ok()); });
		f.hardware.WaitUntilIdleEntered();
		mister::CapturedAudioChunk blocked;
		assert(f.runtime.CaptureAudio(0, &blocked).code == ErrorCode::busy);
		std::this_thread::sleep_for(std::chrono::milliseconds(50));
		assert(dups.load() == mapped);
		f.hardware.ReleaseIdle();
		stopper.join();
		mister::CapturedAudioChunk after;
		assert(f.runtime.CaptureAudio(0, &after).ok());
		const auto remap_deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
		while (dups.load() <= mapped && std::chrono::steady_clock::now() < remap_deadline)
			std::this_thread::sleep_for(std::chrono::milliseconds(5));
		assert(dups.load() > mapped);
		close(fd);
	}
	{
		struct AudioWindowProbe {
			int memfd = -1;
			std::atomic<int> dups{0};
			std::atomic<int> last_dup_fd{-1};

			explicit AudioWindowProbe(const char* name, mister_test::FakeHardware* hardware)
			{
				memfd = memfd_create(name, MFD_CLOEXEC);
				assert(memfd >= 0);
				assert(ftruncate(memfd, 0x01005000 + 64 * 1024 + 4096) == 0);
				hardware->duplicate_native_capture_window = [this](int* out) {
					*out = fcntl(memfd, F_DUPFD_CLOEXEC, 0);
					if (*out < 0) return mister::Error{ErrorCode::io_failed, "dup audio window", "capture"};
					last_dup_fd.store(*out);
					dups.fetch_add(1);
					return mister::Error{};
				};
			}

			~AudioWindowProbe()
			{
				if (memfd >= 0) close(memfd);
			}

			std::pair<int, int> CaptureAndWaitForMap(mister::Runtime* runtime, int prev_dups)
			{
				mister::CapturedAudioChunk chunk;
				assert(runtime->CaptureAudio(0, &chunk).ok());
				const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(1);
				while (dups.load() <= prev_dups && std::chrono::steady_clock::now() < deadline)
					std::this_thread::sleep_for(std::chrono::milliseconds(5));
				const int mapped = dups.load();
				const int dup_fd = last_dup_fd.load();
				assert(mapped > prev_dups);
				assert(dup_fd >= 0 && fcntl(dup_fd, F_GETFD) != -1);
				return {mapped, dup_fd};
			}

			void AssertRetiredDuringTransition(mister::Runtime* runtime, int prev_mapped, int retired_fd)
			{
				assert(fcntl(retired_fd, F_GETFD) == -1 && errno == EBADF);
				mister::CapturedAudioChunk blocked;
				assert(runtime->CaptureAudio(0, &blocked).code == ErrorCode::busy);
				std::this_thread::sleep_for(std::chrono::milliseconds(50));
				assert(dups.load() == prev_mapped);
			}
		};

		// Idle -> core launch, then stop -> restarted idle -> core launch.
		Fixture f;
		AudioWindowProbe probe("runtime-audio-idle-to-core-window", &f.hardware);
		assert(f.runtime.Start().ok());

		const auto idle_map = probe.CaptureAndWaitForMap(&f.runtime, 0);
		f.hardware.BlockLaunch();
		std::thread first_launch([&] {
			assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
		});
		f.hardware.WaitUntilLaunchEntered();
		probe.AssertRetiredDuringTransition(&f.runtime, idle_map.first, idle_map.second);
		f.hardware.ReleaseLaunch();
		first_launch.join();

		const auto core_map = probe.CaptureAndWaitForMap(&f.runtime, idle_map.first);
		assert(f.runtime.Stop().ok());

		const auto restarted_map = probe.CaptureAndWaitForMap(&f.runtime, core_map.first);
		f.hardware.BlockLaunch();
		std::thread second_launch([&] {
			assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
		});
		f.hardware.WaitUntilLaunchEntered();
		probe.AssertRetiredDuringTransition(&f.runtime, restarted_map.first, restarted_map.second);
		f.hardware.ReleaseLaunch();
		second_launch.join();

		(void)probe.CaptureAndWaitForMap(&f.runtime, restarted_map.first);

		// Idle -> persistent HDMI+PR shell start -> idle -> persona switch.
		Fixture pr;
		AudioWindowProbe pr_probe("runtime-audio-pr-shell-idle-window", &pr.hardware);
		assert(pr.runtime.Start().ok());

		const auto pr_idle_map = pr_probe.CaptureAndWaitForMap(&pr.runtime, 0);
		bool start_checked = false;
		pr.hardware.on_hdmi_pr_shell_start = [&] {
			pr_probe.AssertRetiredDuringTransition(&pr.runtime, pr_idle_map.first, pr_idle_map.second);
			start_checked = true;
		};
		mister::HdmiPrShellRequest start_req;
		start_req.action = mister::HdmiPrShellAction::start;
		start_req.bundle_path = "/tmp/pr-shell";
		start_req.package_id = std::string(64, 'c');
		mister::HdmiPrShellStatus shell_status;
		assert(pr.runtime.HdmiPrShell(start_req, &shell_status).ok());
		assert(start_checked);

		const auto shell_idle_map = pr_probe.CaptureAndWaitForMap(&pr.runtime, pr_idle_map.first);
		bool switch_checked = false;
		pr.hardware.on_hdmi_pr_shell_switch = [&](std::uint64_t) {
			pr_probe.AssertRetiredDuringTransition(&pr.runtime, shell_idle_map.first, shell_idle_map.second);
			switch_checked = true;
		};
		mister::HdmiPrShellRequest switch_req;
		switch_req.action = mister::HdmiPrShellAction::switch_persona;
		switch_req.persona = "486sx";
		switch_req.requires_hps_window = true;
		assert(pr.runtime.HdmiPrShell(switch_req, &shell_status).ok());
		assert(switch_checked);

		(void)pr_probe.CaptureAndWaitForMap(&pr.runtime, shell_idle_map.first);
	}
#endif
	puts("runtime_test: all groups passed");
	return 0;
}
