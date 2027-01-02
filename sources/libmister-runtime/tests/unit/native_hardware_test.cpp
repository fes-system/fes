// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "ata_chunk_list.hpp"
#include "capture_log.hpp"
#include "de25_menu_operations.hpp"
#include "de25_computer_endpoint.hpp"
#include "de25_standard_descriptor.hpp"
#include "native/de25_core_driver.hpp"
#include "daemon/protocol.hpp"
#include "fake_input.hpp"
#include "fake_mmio.hpp"
#include "fes_computer_endpoint.hpp"
#include "linux/production_hardware.hpp"
#include "native/artifacts.hpp"
#include "native/core_package.hpp"
#include "native/sha256.hpp"
#include "native/fes_gp.hpp"
#include "native/generated/fes_gp.hpp"
#include "native/generated/de10_nano.hpp"
#include "native/generated/fes_de25_computer.hpp"
#include "native/generated/fes_application.hpp"
#include "native/generated/fes_firmware_upload.hpp"
#include "native/generated/fes_pc386_atapi_cd.hpp"
#include "native/generated/fes_de25_save_memory.hpp"
#include "native/generated/fes_pc386_mpu401.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/hardware.hpp"
#include "native/de25_hps_window.hpp"
#include "de25_nds_endpoint.hpp"
#include "native/de25_model3_loader.hpp"
#include "native/generated/fes_de25_model3_loader.hpp"
#include "native/generated/fes_de25_hps_window.hpp"
#include "native/generated/fes_display_plane.hpp"
#include "native/de25_core_contract.hpp"
#include "native/menu_admission.hpp"
#include "native/menu_display.hpp"
#include "native/menu_underflow.hpp"
#include "native/linux/menu_window.hpp"
#include "native/core_data.hpp"
#include "native/media_data.hpp"
#include "native/mister_arcade.hpp"
#include "native/mister_pce_cd.hpp"
#include "native/input.hpp"
#include "native/linux/fpga_manager.hpp"
#include "native/linux/i2c.hpp"
#include "native/linux/input.hpp"
#include "native/video.hpp"
#include "native/video_recipe.hpp"

#include <assert.h>
#include <algorithm>
#include <dirent.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include <sys/stat.h>

#include <cstdint>
#include <cstring>
#include <chrono>
#include <condition_variable>
#include <functional>
#include <fstream>
#include <cstdlib>
#include <limits>
#include <memory>
#include <mutex>
#include <sstream>
#include <string>
#include <thread>
#include <utility>
#include <vector>
#if defined(__linux__)
#include <sys/syscall.h>
#include <atomic>
#include <cerrno>
static std::atomic<bool> fail_media_directory_sync{false};
extern "C" int fsync(int descriptor)
{
    struct stat state {};
    if (fail_media_directory_sync.load() && fstat(descriptor,&state)==0 &&
        S_ISDIR(state.st_mode) && fail_media_directory_sync.exchange(false)) {
        errno=EIO;return -1;
    }
    return static_cast<int>(syscall(SYS_fsync,descriptor));
}
#endif

void AssertComputerABIVersions(const mister::Capabilities& capabilities);

namespace {

std::vector<std::string> live_computer_status_responses;

void RecordLiveComputerStatus(const mister::Status& status)
{
	AssertComputerABIVersions(status.capabilities);
	// Keep the checked-in synthetic fixture deterministic while exercising the
	// production serializer with the same shape as a real Runtime instance.
	assert(status.runtime_instance.size() == 32);
	mister::Status fixture_status = status;
	fixture_status.runtime_instance = "123456789abcdef0123456789abcdef0";
	const std::string response = mister::daemon::EncodeResponse(2, true, fixture_status, "fixture");
	live_computer_status_responses.push_back(response);
}

mister::CoreSettingsUpdate PaddleSpeed(std::uint16_t speed)
{
	mister::CoreSettingsUpdate update;
	update.paddle_speed = speed;
	return update;
}

mister::Error CreateKnownProductionHardware(mister::LogSink& log,
	std::unique_ptr<mister::Hardware>* hardware)
{
	const char model[] = "Terasic DE10-nano";
	const char compatible[] = "altr,socfpga-cyclone5\0altr,socfpga";
	return mister::CreateProductionHardware(log, hardware, "armv7",
		std::string(model, sizeof(model)), std::string(compatible, sizeof(compatible)),
		[] { return mister::Error{}; });
}

struct TempDirectory {
	explicit TempDirectory(const std::string& parent = "/tmp")
	{
		const std::string name = parent + "/libmister-native-hardware.XXXXXX";
		std::vector<char> pattern(name.begin(), name.end());
		pattern.push_back(0);
		char* created = mkdtemp(pattern.data());
		assert(created != nullptr);
		path = created;
	}
	~TempDirectory()
	{
		for (const std::string& file : files) {
			assert(unlink(file.c_str()) == 0);
			// A paged launch of an image without a chunk list writes one.
			unlink((file + ".chunks").c_str());
		}
		assert(rmdir(path.c_str()) == 0);
	}
	std::string File(const std::string& name, const std::string& contents)
	{
		const std::string file = path + "/" + name;
		const int descriptor = open(file.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
		assert(descriptor >= 0);
		assert(write(descriptor, contents.data(), contents.size()) ==
			static_cast<ssize_t>(contents.size()));
		assert(close(descriptor) == 0);
		files.push_back(file);
		return file;
	}
	std::string SparseFile(const std::string& name, std::uint64_t size)
	{
		const std::string file = path + "/" + name;
		const int descriptor = open(file.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
		assert(descriptor >= 0);
		assert(ftruncate(descriptor, static_cast<off_t>(size)) == 0);
		assert(close(descriptor) == 0);
		files.push_back(file);
		return file;
	}
	std::string path;
	std::vector<std::string> files;
};

class FixedClock final : public mister::native::Clock {
public:
	explicit FixedClock(std::uint64_t now) : now_(now) {}
	std::uint64_t NowMs() const override { return now_; }
	bool LocalTime(std::tm* output) const override
	{
		if (has_local) *output = local;
		return has_local;
	}
	std::uint64_t now_;
	bool has_local = false;
	std::tm local {};
};

std::string BaseName(const std::string& path)
{
	const std::size_t slash = path.find_last_of('/');
	return slash == std::string::npos ? path : path.substr(slash + 1);
}


std::string ReadText(const std::string& path)
{
	std::ifstream input(path, std::ios::binary);
	assert(input.good());
	return std::string(std::istreambuf_iterator<char>(input),
		std::istreambuf_iterator<char>());
}

void PopulateFesGpPackage(TempDirectory* package)
{
	package->File("manifest.toml", ReadText(
		"tests/fixtures/core-bundle-v2/manifests/valid-basic.toml"));
	package->File("core.rbf", ReadText(
		"tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
}

void ReplaceAll(std::string* text, const std::string& from,
	const std::string& to)
{
	std::size_t position = 0;
	while ((position = text->find(from, position)) != std::string::npos) {
		text->replace(position, from.size(), to);
		position += to.size();
	}
}


class LedgerLog final : public mister::LogSink {
public:
	explicit LedgerLog(std::vector<std::string>& events) : events_(events) {}
	void Write(const mister::LogRecord& record) override
	{
		std::lock_guard<std::mutex> lock(mutex_);
		records_.push_back(record);
		if (record.operation == "launch" && record.phase == "validate" &&
			record.error.ok())
			events_.push_back("profile.validate:" + record.system);
		if (record.operation == "launch" && record.phase == "preflight" &&
			record.error.ok())
			events_.push_back("media.sort:1");
		if (record.operation == "launch" && record.phase == "running")
			events_.push_back("runtime.running_game");
		if (record.operation == "stop" && record.phase == "idle")
			events_.push_back("runtime.idle");
	}
	std::vector<mister::LogRecord> records() const
	{
		std::lock_guard<std::mutex> lock(mutex_);
		return records_;
	}
	void Clear()
	{
		std::lock_guard<std::mutex> lock(mutex_);
		records_.clear();
	}

private:
	std::vector<std::string>& events_;
	mutable std::mutex mutex_;
	std::vector<mister::LogRecord> records_;
};

class RecordingOpener final : public mister::native::ArtifactOpener {
public:
	explicit RecordingOpener(std::vector<std::string>& events)
		: events_(events), delegate(), calls(0), fail_call(0) {}
	mister::Error Open(const std::string& path, std::uint64_t maximum,
		mister::native::Artifact* artifact) override
	{
		++calls;
		events_.push_back("artifact.open:" + BaseName(path));
		if (calls == fail_call)
			return {mister::ErrorCode::io_failed, "injected preflight"};
		return delegate.Open(path, maximum, artifact);
	}
	std::vector<std::string>& events_;
	mister::native::PosixArtifactOpener delegate;
	int calls;
	int fail_call;
};

class RecordingFpga final : public mister::native::FpgaManager {
public:
	explicit RecordingFpga(std::vector<std::string>& events) : events_(events) {}
	mister::native::NativeResult Program(const mister::native::Artifact& artifact,
		mister::native::ProgrammingProfile profile,
		std::uint64_t deadline) override
	{
		events_.push_back("fpga.program");
		profiles.push_back(profile);
		programmed.push_back(BaseName(artifact.path()));
		char first_byte = 0;
		assert(pread(artifact.fd(), &first_byte, 1, 0) == 1);
		programmed_first_bytes.push_back(first_byte);
		deadlines.push_back(deadline);
		++calls;
		if (on_program) on_program();
		if (calls == fail_call) return failure;
		return result;
	}
	bool SupportsStaticComposition() const override { return supports_static; }
	mister::native::NativeResult ProgramStatic(const mister::native::Artifact& base,
		const mister::native::Artifact& persona, const mister::CoreStaticComposition& selection,
		std::uint64_t deadline) override {
		events_.push_back("fpga.static");++static_calls;static_selection=selection;
		std::string base_hash,persona_hash;
		assert(mister::native::HashOpenedArtifact(base,&base_hash).ok());
		assert(mister::native::HashOpenedArtifact(persona,&persona_hash).ok());
		assert(base_hash==selection.base_sha256 && persona_hash==selection.persona_sha256);
		assert(base.size()==selection.base_size && persona.size()==selection.persona_size);
		return Program(base,mister::native::ProgrammingProfile::de25_linux_static_computer_v1,deadline);
	}
	mister::native::NativeResult ProgramWindowMachine(const mister::native::Artifact& artifact,
		mister::native::ProgrammingProfile profile, std::uint64_t deadline) override
	{
		events_.push_back("fpga.window");++window_calls;
		return Program(artifact,profile,deadline);
	}
	unsigned window_calls=0;
	bool supports_static=false;
	unsigned static_calls=0;
	mister::CoreStaticComposition static_selection;
	bool BootHpsDdrLayout() override { return boot_hps_ddr_layout; }
	mister::native::NativeResult ReleaseConfiguration(std::uint64_t) override
	{
		events_.push_back("fpga.release");++release_calls;
		if (on_release) on_release();
		return release_result;
	}
	int release_calls = 0;
	std::function<void()> on_release;
	mister::native::NativeResult release_result;
	mister::Error ReleaseHpsDdrPorts(std::uint64_t deadline) override
	{
		events_.push_back("fpga.hps_ddr");
		hps_ddr_deadlines.push_back(deadline);
		++hps_ddr_calls;
		if (on_hps_ddr) on_hps_ddr();
		return hps_ddr_result;
	}
	std::vector<std::string>& events_;
	mister::Error hps_ddr_result;
	bool boot_hps_ddr_layout = true;
	std::vector<std::uint64_t> hps_ddr_deadlines;
	std::function<void()> on_hps_ddr;
	int hps_ddr_calls = 0;
	mister::native::NativeResult result;
	mister::native::NativeResult failure = {
		{mister::ErrorCode::program_failed, "injected program failure"}, true};
	std::vector<std::string> programmed;
	std::vector<char> programmed_first_bytes;
	std::vector<std::uint64_t> deadlines;
	std::vector<mister::native::ProgrammingProfile> profiles;
	std::function<void()> on_program;
	int calls = 0;
	int fail_call = 0;
};

class RecordingVideo final : public mister::native::VideoBringup {
public:
	explicit RecordingVideo(std::vector<std::string>& events) : events_(events)
	{
		result.phase = "hdmi_verify";
		result.observed_core = "MENU";
		quiesce_result.mutation_attempted = true;
	}
	mister::native::VideoQuiesceResult Quiesce(
		std::uint64_t deadline) override
	{
		events_.push_back("idle.video.quiesce");
		quiesce_deadlines.push_back(deadline);
		++quiesce_calls;
		return quiesce_result;
	}
	mister::native::VideoResult BringUp(const mister::native::IdleRecipe& idle,
		std::uint64_t deadline) override
	{
		last_idle = idle;
		events_.push_back("idle.video:" + idle.expected_core);
		deadlines.push_back(deadline);
		++calls;
		return result;
	}
	std::vector<std::string>& events_;
	mister::native::VideoResult result;
	mister::native::VideoQuiesceResult quiesce_result;
	mister::native::IdleRecipe last_idle;
	std::vector<std::uint64_t> quiesce_deadlines;
	std::vector<std::uint64_t> deadlines;
	int quiesce_calls = 0;
	int calls = 0;
};

class RecordingI2c final : public mister::native::I2c {
public:
	explicit RecordingI2c(std::vector<std::string>& events) : events_(events) {}
	mister::Error SelectFirst(std::uint8_t slave, std::uint8_t detection,
		std::uint64_t deadline, std::string* bus, std::uint8_t* value) override
	{
		assert(slave == 0x39 && detection == 0x41);
		deadlines.push_back(deadline);
		timing_seen_ = false;
		mode_seen_ = false;
		selection_pending_ = true;
		if (!select_error.ok()) {
			const mister::Error error = select_error;
			select_error = {};
			return error;
		}
		*bus = "/dev/i2c-1";
		*value = 0x10;
		return {};
	}
	mister::Error ReadByte(std::uint8_t address, std::uint8_t* value,
		std::uint64_t deadline) override
	{
		deadlines.push_back(deadline);
		if (address == 0x41) {
			*value = 0x10;
			return {};
		}
		// The live transmitter registers a health check reads: 0x9e bit 4 is
		// pixel PLL lock and 0x3e>>2 is the detected VIC (4 = 720p60).
		if (address == 0x9e || address == 0x3e) {
			if (!detail_read_error.ok()) return detail_read_error;
			*value = address == 0x9e ? pll_status : vic_status;
			return {};
		}
		assert(address == 0x42);
		events_.push_back("video.link.ready");
		if (on_link_ready) on_link_ready();
		if (fail_event == "video.link.ready") {
			fail_event.clear();
			return {mister::ErrorCode::io_failed, "injected game video failure"};
		}
		*value = 0x60;
		return {};
	}
	mister::Error WriteByte(std::uint8_t address, std::uint8_t value,
		std::uint64_t deadline) override
	{
		deadlines.push_back(deadline);
		++write_calls;
		if (selection_pending_) {
			const std::string selection_event =
				address == 0x41 && value == 0x50 ?
				"video.quiesce" : "video.adv.initialize";
			events_.push_back(selection_event);
			selection_pending_ = false;
			if (fail_event == selection_event) {
				fail_event.clear();
				return {mister::ErrorCode::io_failed,
					"injected game video failure"};
			}
			if (selection_event == "video.quiesce" && on_quiesce)
				on_quiesce();
		}
		if (timing_seen_ && !mode_seen_) {
			events_.push_back("video.adv.mode");
			mode_seen_ = true;
			if (fail_event == "video.adv.mode") {
				fail_event.clear();
				return {mister::ErrorCode::io_failed,
					"injected game video failure"};
			}
		}
		if (write_calls == fail_write_call)
			return {mister::ErrorCode::io_failed, "injected game video failure"};
		return {};
	}
	void MarkTiming() { timing_seen_ = true; }
	void ResetCycle()
	{
		timing_seen_ = false;
		mode_seen_ = false;
	}
	std::uint8_t pll_status = 0x12;
	std::uint8_t vic_status = 0x10;
	mister::Error detail_read_error;
	std::vector<std::uint64_t> deadlines;
	mister::Error select_error;
	std::string fail_event;
	std::size_t write_calls = 0;
	std::size_t fail_write_call = 0;
	std::function<void()> on_quiesce;
	std::function<void()> on_link_ready;

private:
	std::vector<std::string>& events_;
	bool timing_seen_ = false;
	bool mode_seen_ = false;
	bool selection_pending_ = false;
};


class RecordingInput final : public mister::native::InputSession {
public:
	RecordingInput(std::vector<std::string>& events,
		const mister::native::Clock& clock) : events_(events), clock_(clock) {}
	mister::Error Open(const mister::native::InputDeviceIdentity& identity,
		const mister::InputRecipe& recipe, std::uint64_t deadline,
		mister::native::InputWriter writer = {}) override
	{
		events_.push_back("input.resolve:" + identity.name);
		identities.push_back(identity);
		recipes.push_back(recipe);
		writer_ = std::move(writer);
		writers.push_back(writer_);
		open_deadlines.push_back(deadline);
		++open_calls;
		if (!open_error.ok()) return open_error;
		opened_ = true;
		descriptors.push_back(open_calls);
		return {};
	}
	void SetButtonDeliveryEnabled(bool) override {}
	mister::Error Start(std::uint64_t generation,
		std::function<void(std::uint64_t, mister::Error)> callback) override
	{
		events_.push_back("input.start:" + std::to_string(generation));
		++start_calls;
		generations.push_back(generation);
		if (!start_error.ok()) return start_error;
		callback_ = std::move(callback);
		workers.push_back(start_calls);
		return {};
	}
	mister::Error Neutralize(std::uint64_t deadline) override
	{
		events_.push_back("input.neutral");
		neutral_deadlines.push_back(deadline);
		if (reject_expired_deadline && clock_.NowMs() >= deadline)
			return {mister::ErrorCode::io_failed, "input deadline expired"};
		if (!neutral_error.ok()) return neutral_error;
		if (writer_ && recipes.back().player_command ==
			mister::native::generated::FesGpOpcodeButtons)
			return writer_({}, deadline);
		return {};
	}
	mister::Error Stop(std::uint64_t deadline) override
	{
		assert(opened_);
		events_.push_back("input.stop");
		events_.push_back("input.final-neutral");
		stop_deadlines.push_back(deadline);
		++stop_calls;
		mister::Error result = stop_error;
		if (result.ok() && writer_ && recipes.back().player_command ==
			mister::native::generated::FesGpOpcodeButtons)
			result = writer_({}, deadline);
		opened_ = false;
		callback_ = {};
		writer_ = {};
		return result;
	}
	void Report(mister::Error error)
	{
		assert(static_cast<bool>(callback_));
		callback_(generations.back(), std::move(error));
	}
	mister::Error Deliver(std::uint16_t map, std::uint64_t deadline)
	{
		assert(static_cast<bool>(writer_));
		return writer_({map}, deadline);
	}
	bool HasActiveCallback() const { return static_cast<bool>(callback_); }
	std::vector<std::string>& events_;
	mister::Error open_error;
	mister::Error neutral_error;
	mister::Error start_error;
	mister::Error stop_error;
	int open_calls = 0;
	int start_calls = 0;
	int stop_calls = 0;
	std::vector<int> descriptors;
	std::vector<int> workers;
	std::vector<mister::native::InputDeviceIdentity> identities;
	std::vector<mister::InputRecipe> recipes;
	std::vector<std::uint64_t> open_deadlines;
	std::vector<std::uint64_t> neutral_deadlines;
	std::vector<std::uint64_t> stop_deadlines;
	std::vector<std::uint64_t> generations;
	std::vector<mister::native::InputWriter> writers;
	bool reject_expired_deadline = false;

private:
	const mister::native::Clock& clock_;
	bool opened_ = false;
	std::function<void(std::uint64_t, mister::Error)> callback_;
	mister::native::InputWriter writer_;
};

class RetainingNativeInput final : public mister::native::InputSession {
public:
	RetainingNativeInput(mister::native::InputDevice& device,
		mister::native::Clock& clock)
		: native_(device, clock, 25) {}
	mister::Error Open(const mister::native::InputDeviceIdentity& identity,
		const mister::InputRecipe& recipe, std::uint64_t deadline,
		mister::native::InputWriter writer = {}) override
	{
		writers.push_back(writer);
		return native_.Open(identity, recipe, deadline, std::move(writer));
	}
	void SetButtonDeliveryEnabled(bool enabled) override
	{
		native_.SetButtonDeliveryEnabled(enabled);
	}
	mister::Error Start(std::uint64_t generation,
		std::function<void(std::uint64_t, mister::Error)> callback) override
	{
		callbacks.push_back(callback);
		return native_.Start(generation, std::move(callback));
	}
	mister::Error Neutralize(std::uint64_t deadline) override
	{
		return native_.Neutralize(deadline);
	}
	mister::Error Stop(std::uint64_t deadline) override
	{
		return native_.Stop(deadline);
	}
	std::vector<mister::native::InputWriter> writers;
	std::vector<std::function<void(std::uint64_t, mister::Error)>> callbacks;

private:
	mister::native::NativeInputSession native_;
};

class RecordingFaultSink final : public mister::HardwareFaultSink {
public:
	void ReportHardwareFault(mister::HardwareFault fault) override
	{
		std::lock_guard<std::mutex> lock(mutex_);
		faults_.push_back(std::move(fault));
		condition_.notify_all();
	}
	bool WaitForFaults(std::size_t count)
	{
		std::unique_lock<std::mutex> lock(mutex_);
		return condition_.wait_for(lock, std::chrono::seconds(2),
			[this, count] { return faults_.size() >= count; });
	}
	std::vector<mister::HardwareFault> Faults()
	{
		std::lock_guard<std::mutex> lock(mutex_);
		return faults_;
	}

private:
	std::mutex mutex_;
	std::condition_variable condition_;
	std::vector<mister::HardwareFault> faults_;
};

class RecordingDriver final : public mister::native::CoreDriver {
public:
 mister::Error WaitVideoReady(std::uint64_t) override {
  events_.push_back("driver.video.ready");return {};
 }

	explicit RecordingDriver(std::vector<std::string>& events) : events_(events) {}
	void BeginSession() override { events_.push_back("driver.begin"); }
	mister::native::CoreDriverResult Quiesce(
		const mister::native::CoreDriverContext& context, std::uint64_t) override
	{
		events_.push_back("driver.quiesce");
		quiesce_generations.push_back(context.generation);
		return quiesce_result;
	}
	mister::native::CoreDriverResult Identify(
		const mister::native::CoreDriverContext& context, std::uint64_t) override
	{
		events_.push_back("driver.identify");
		identify_generations.push_back(context.generation);
		mister::native::CoreDriverResult result = identify_result;
		if (result.error.ok() && result.observed_core.empty() &&
			context.descriptor != nullptr)
			result.observed_core = context.descriptor->core.id;
		return result;
	}
	mister::native::CoreDriverResult NeutralizeButtons(
		const mister::native::CoreDriverContext&, std::uint64_t) override
	{
		events_.push_back("driver.buttons");
		return buttons_result;
	}
	mister::native::CoreDriverResult SetButtons(
		const mister::native::CoreDriverContext&, std::uint16_t map,
		std::uint64_t) override
	{
		events_.push_back("driver.buttons");
		button_maps.push_back(map);
		if (on_buttons) on_buttons();
		return buttons_result;
	}
	mister::native::CoreDriverResult Start(
		const mister::native::CoreDriverContext& context, std::uint64_t) override
	{
		events_.push_back("driver.start");
		if (on_start) on_start();
		start_generations.push_back(context.generation);
		fault_ = context.report_fault;
		return start_result;
	}
	void Report(std::uint64_t generation, mister::Error error)
	{
		assert(static_cast<bool>(fault_));
		fault_(generation, std::move(error));
	}

	mister::Error CaptureData(const mister::native::CoreDriverContext&, std::uint64_t,
		std::vector<std::uint16_t>* output) override
	{
		events_.push_back("driver.capture");
		*output = live_data;
		if (on_capture)
			on_capture();
		return {};
	}
	mister::Error RestoreData(const mister::native::CoreDriverContext&,
		const std::vector<std::uint16_t>& words, std::uint64_t) override
	{
		events_.push_back("driver.restore");
		live_data = words;
		restored_data.push_back(words);
		return {};
	}
	mister::Error ResumeData(const mister::native::CoreDriverContext&, std::uint64_t) override
	{
		events_.push_back("driver.resume");
		return resume_error;
	}
	mister::Error SetKeyboardHid(const mister::KeyboardHidRows& rows, std::uint64_t) override
	{ keyboard = rows; ++keyboard_calls; return control_error; }
	mister::Error LoadMedia(const std::vector<std::uint8_t>& bytes, std::uint64_t) override
	{ media = bytes; ++media_calls; return control_error; }
	void NameMedia(const std::string& name) override { extension = name; }
	bool KeepsSave(const std::vector<std::uint8_t>&) override { return keeps_save; }
	mister::Error AdmitMedia(const std::vector<std::uint8_t>&, const std::vector<std::uint8_t>*, std::uint64_t) override
	{ return admit; }
	mister::Error LoadCartridge(const std::vector<std::uint8_t>& bytes, std::vector<std::uint8_t>* save, std::uint64_t) override
	{ media = bytes; backup = *save; ++cartridge_calls; return control_error; }
	mister::Error ReadBackup(std::vector<std::uint8_t>* save, std::uint64_t) override
	{ *save = backup; return control_error; }
	mister::Error LoadMediaLive(const std::vector<std::uint8_t>& bytes, std::uint64_t) override
	{ media = bytes; ++live_media_calls; return control_error; }
	mister::Error ClearMedia(std::uint64_t) override
	{ ++clear_calls; return control_error; }
	const std::vector<mister::MediaUnitCapability>& media_units() const override { return units; }
	mister::Error InsertMedia(std::uint8_t unit, const mister::native::ComputerMediaSnapshot& snapshot,
		mister::native::Clock& clock, std::uint64_t deadline, std::uint32_t) override
	{
		assert(unit == 0); ++unit_insert_calls; media.resize(snapshot.size());
		auto error = snapshot.Read(0, media.data(), media.size(), clock, deadline);
		if (!error.ok()) return error;
		if (control_error.ok()) units[0].state = mister::MediaUnitState::ready;
		return control_error;
	}
	mister::Error EjectMedia(std::uint8_t unit, std::uint64_t) override
	{
		assert(unit == 0); ++unit_eject_calls;
		if (control_error.ok()) units[0].state = mister::MediaUnitState::empty;
		return control_error;
	}
	std::vector<mister::MediaUnitCapability> units;
	unsigned unit_insert_calls = 0, unit_eject_calls = 0;
	mister::KeyboardHidRows keyboard{};
	std::vector<std::uint8_t> media;
	std::vector<std::uint8_t> backup;
	bool keeps_save = false;
	mister::Error admit;
	std::string extension;
	unsigned keyboard_calls = 0, media_calls = 0, cartridge_calls = 0, live_media_calls = 0, clear_calls = 0;
	mister::Error control_error;
	std::vector<std::uint16_t> live_data{1, 0};
	std::vector<std::vector<std::uint16_t>> restored_data;
	std::function<void()> on_capture;
	mister::Error resume_error;
	std::vector<std::string>& events_;
	mister::native::CoreDriverResult quiesce_result;
	mister::native::CoreDriverResult identify_result;
	mister::native::CoreDriverResult buttons_result;
	mister::native::CoreDriverResult start_result;
	std::vector<std::uint64_t> quiesce_generations;
	std::vector<std::uint64_t> identify_generations;
	std::vector<std::uint64_t> start_generations;
	std::vector<std::uint16_t> button_maps;
	std::function<void(std::uint64_t, mister::Error)> fault_;
	std::function<void()> on_buttons;
	std::function<void()> on_start;
};

// fes-window grants over a memory copy of the window from the ATA disk offset.
// A grant below it (guest memory) maps a fresh buffer of stale bytes, and its
// revoke records the span and whether every byte was zeroed by then. When
// floppy or save is sized, grants in the pc386 floppy window or in the
// save-memory region map it instead.
class ScriptedDiskWindow final : public mister::native::MenuWindowOperations {
public:
	static constexpr int kGuestFd = 1 << 20;
	static constexpr int kFloppyFd = 1 << 21;
	static constexpr int kCdFd = 1 << 22;
	static constexpr int kMpuFd = 1 << 23;
	static constexpr int kSaveFd = 1 << 24;
	struct GuestGrant {
		std::uint64_t offset, bytes;
		bool zeroed;
	};
	mister::Error GrantReadWriteNc(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		const std::uint64_t cd_base = mister::native::generated::FesComputerAtapiCdWindowOffset;
		if (!cd.empty() && offset == cd_base && bytes == cd.size()) {
			if (cd_granted) return {mister::ErrorCode::io_failed, "grant uncached rw window: Device or resource busy"};
			cd_granted = true;
			++cd_grant_calls;
			*fd = kCdFd;
			return {};
		}
		const std::uint64_t mpu_base = mister::native::generated::FesPc386Mpu401WindowOffset;
		const std::size_t mpu_bytes = mister::native::generated::FesPc386Mpu401WindowBytes;
		if (offset == mpu_base && bytes == mpu_bytes) {
			if (mpu_granted) return {mister::ErrorCode::io_failed, "grant uncached rw window: Device or resource busy"};
			if (mpu.size() != mpu_bytes) mpu.assign(mpu_bytes, 0);
			mpu_granted = true;
			++mpu_grant_calls;
			*fd = kMpuFd;
			return {};
		}
		return {mister::ErrorCode::io_failed, "unexpected RW-NC grant"};
	}
	mister::Error Grant(std::uint64_t offset, std::uint64_t bytes, int* fd) override
	{
		const std::uint64_t base = mister::native::generated::FesComputerAtaDiskWindowOffset;
		if (offset % 4096 || bytes % 4096)
			return {mister::ErrorCode::io_failed, "unaligned scripted grant"};
		const std::uint64_t save_base = mister::native::generated::FesDe25SaveMemoryWindowOffset;
		if (!save.empty() && offset >= save_base && offset + bytes <= save_base + save.size()) {
			save_offset = offset - save_base;
			*fd = kSaveFd;
			return {};
		}
		const std::uint64_t floppy_base = mister::native::generated::FesComputerPcFloppyWindowOffset;
		if (!floppy.empty() && offset >= floppy_base && offset + bytes <= floppy_base + floppy.size()) {
			floppy_grants.push_back(offset - floppy_base);
			*fd = kFloppyFd + static_cast<int>(floppy_grants.size()) - 1;
			return {};
		}
		if (offset < base && offset + bytes <= base) {
			guest.assign(static_cast<std::size_t>(bytes), 0xa5);
			guest_offset = offset;
			*fd = kGuestFd;
			return {};
		}
		if (offset < base || offset - base + bytes > region.size())
			return {mister::ErrorCode::io_failed, "grant outside the scripted disk region"};
		grants.push_back({offset - base, bytes});
		*fd = static_cast<int>(grants.size());
		return {};
	}
	mister::Error Map(int fd, std::size_t, void** mapping) override
	{
		*mapping = fd == kSaveFd ? save.data() + save_offset :
			fd == kMpuFd ? mpu.data() :
			fd == kCdFd ? cd.data() :
			fd == kGuestFd ? guest.data() :
			fd >= kFloppyFd ? floppy.data() + floppy_grants[static_cast<std::size_t>(fd - kFloppyFd)] :
			region.data() + grants[static_cast<std::size_t>(fd - 1)].first;
		return {};
	}
	void Unmap(void*, std::size_t) override {}
	mister::Error Clean(int, std::uint64_t, std::uint32_t, std::uint32_t, std::uint32_t) override { return {}; }
	mister::Error Revoke(int fd) override
	{
		if (fd == kSaveFd) { if (on_save_revoke) on_save_revoke(); return {}; }
		if (fd == kMpuFd) { mpu_granted = false; return {}; }
		if (fd == kCdFd) { cd_granted = false; return {}; }
		if (fd == kGuestFd) {
			guest_grants.push_back({guest_offset, guest.size(),
				std::all_of(guest.begin(), guest.end(), [](std::uint8_t b) { return b == 0; })});
			if (on_guest_revoke) on_guest_revoke();
			return {};
		}
		if (fd >= kFloppyFd) return {};
		++revokes;
		if (on_disk_revoke) on_disk_revoke();
		return {};
	}
	mister::Error Duplicate(int, int*) override { return {mister::ErrorCode::io_failed, "unused"}; }
	void Close(int) override { ++closes; }
	std::vector<std::uint8_t> region, guest, floppy, cd, mpu, save;
	std::uint64_t save_offset = 0;
	std::vector<std::uint64_t> floppy_grants;
	std::uint64_t guest_offset = 0;
	std::vector<std::pair<std::uint64_t, std::uint64_t>> grants;
	std::vector<GuestGrant> guest_grants;
	std::function<void()> on_guest_revoke, on_disk_revoke, on_save_revoke;
	unsigned revokes = 0, closes = 0;
	unsigned cd_grant_calls = 0;
	bool cd_granted = false;
	unsigned mpu_grant_calls = 0;
	bool mpu_granted = false;
};

struct Fixture {
	explicit Fixture(mister::native::CoreDriver* gp_driver = nullptr,
		mister::native::IdleRecipe idle_recipe = mister::native::SplashIdle(),
        mister::native::MenuMemory* menu_memory = nullptr,
		mister::native::MenuDisplay* display = nullptr)
		: temporary(), events(), idle(temporary.File("idle.rbf", "idle")),
		  rbf(temporary.File("megadrive.rbf", "game")),
		  media_two(temporary.File("two.bin", "22")),
		  media_zero(temporary.File("zero.bin", "0")),
		  rom(temporary.File("sonic2.bin", "sonic")), opener(events), mmio(), fpga(events),
		  i2c(events), idle_video(events), clock(100),
		  log(events), game_video(i2c, clock, log,
			mister::native::Menu720p60Recipe()), input(events, clock),
		  input_identity({"FogCast Virtual Gamepad", 0x0006, 0x0000, 0x0001,
			0x0001}), sink(), disk_operations(), disk_window(disk_operations),
			hardware(opener, fpga, idle_video, game_video, input,
			input_identity, clock, log, idle, {30000, 10000, 10000},
			gp_driver, {"/tmp"}, std::move(idle_recipe), display, menu_memory, &disk_window)
	{
		hardware.SetFaultSink(&sink);
	}
	TempDirectory temporary;
	std::vector<std::string> events;
	std::string idle;
	std::string rbf;
	std::string media_two;
	std::string media_zero;
	std::string rom;
	RecordingOpener opener;
	mister_test::FakeMmio mmio;
	RecordingFpga fpga;
	RecordingI2c i2c;
	RecordingVideo idle_video;
	FixedClock clock;
	LedgerLog log;
	mister::native::FixedVideoBringup game_video;
	RecordingInput input;
	mister::native::InputDeviceIdentity input_identity;
	RecordingFaultSink sink;
	ScriptedDiskWindow disk_operations;
	mister::native::DiskWindow disk_window;
	mister::native::NativeHardware hardware;
};

std::size_t Find(const std::vector<std::string>& events, const std::string& value)
{
	for (std::size_t index = 0; index < events.size(); ++index) {
		if (events[index] == value) return index;
	}
	return events.size();
}

std::size_t Count(const std::vector<std::string>& values,
	const std::string& wanted)
{
	std::size_t count = 0;
	for (const std::string& value : values) {
		if (value == wanted) ++count;
	}
	return count;
}

void PushFesGpResponse(mister_test::FakeMmio* mmio, bool toggle,
	std::uint16_t response, bool failed = false)
{
	using namespace mister::native::generated;
	const std::uint32_t completed = FesGpSignature |
		(toggle ? FesGpAckMask : 0u) | (failed ? FesGpErrorMask : 0u) | response;
	mmio->PushRead(kSpiGpiAddress, completed ^ FesGpAckMask);
	mmio->PushRead(kSpiGpiAddress, completed);
	mmio->PushRead(kSpiGpiAddress, completed);
	mmio->PushRead(kSpiGpiAddress, completed);
}

std::vector<std::uint16_t> FesGpIdentityWords()
{
	using namespace mister::native::generated;
	std::vector<std::uint16_t> words(FesGpIdentityWordCount);
	words[FesGpIdentityMagic0Index] = FesGpIdentityMagic0;
	words[FesGpIdentityMagic1Index] = FesGpIdentityMagic1;
	words[FesGpIdentityTransportMajorIndex] = FesGpTransportMajor;
	words[FesGpIdentityTransportMinorIndex] = FesGpTransportMinor;
	words[FesGpIdentityAbiTagIndex] = FesGpAbiTag;
	words[FesGpIdentityAbiMajorIndex] = FesGpAbiMajor;
	words[FesGpIdentityAbiMinorIndex] = FesGpAbiMinor;
	words[FesGpIdentityCapabilitiesIndex] =
		FesGpCapabilityGamepad | FesGpCapabilityVideoFixed720p60;
	const std::string build = "0123456789abcdef0123456789abcdef";
	std::size_t word = FesGpIdentityBuildIDStartIndex;
	for (std::size_t offset = 0; offset < build.size(); offset += 4) {
		const unsigned first = static_cast<unsigned>(std::stoul(
			build.substr(offset, 2), nullptr, 16));
		const unsigned second = static_cast<unsigned>(std::stoul(
			build.substr(offset + 2, 2), nullptr, 16));
		words[word++] = static_cast<std::uint16_t>(first | (second << 8));
	}
	return words;
}

void ScriptFesGpIdentity(mister_test::FakeMmio* mmio,
	const std::vector<std::uint16_t>& words)
{
	bool toggle = false;
	for (std::uint16_t value : words) {
		toggle = !toggle;
		PushFesGpResponse(mmio, toggle, value);
	}
}

void ScriptFesGpActivation(mister_test::FakeMmio* mmio)
{
	ScriptFesGpIdentity(mmio, FesGpIdentityWords());
	PushFesGpResponse(mmio, true, 0);  // initial neutral after 16 words
	PushFesGpResponse(mmio, false, 0); // gameplay release
}

bool WaitForState(mister::Runtime& runtime, mister::State state)
{
	const auto deadline = std::chrono::steady_clock::now() +
		std::chrono::seconds(2);
	do {
		if (runtime.status().state == state) return true;
		std::this_thread::yield();
	} while (std::chrono::steady_clock::now() < deadline);
	return runtime.status().state == state;
}

struct IntegratedFixture {
	explicit IntegratedFixture(mister::native::CoreDriver* gp_driver = nullptr,
		mister::native::IdleRecipe idle_recipe = mister::native::SplashIdle(),
		mister::native::MenuMemory* menu_memory = nullptr,
		mister::native::MenuDisplay* display = nullptr)
		: native(gp_driver, std::move(idle_recipe), menu_memory, display),
		  runtime(native.hardware, native.log) {}
	void Start()
	{
		assert(runtime.Start().ok());
		native.events.clear();
		native.log.Clear();
	}
	Fixture native;
	mister::Runtime runtime;
};



void TestFesGpPackageUsesSelectedDriverAndReturnsToMenuThroughThatDriver()
{
	std::vector<std::string> driver_events;
	RecordingDriver gp(driver_events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	gp.on_buttons = [&] {
		assert(Find(fixture.native.events, "video.adv.initialize") <
			fixture.native.events.size());
		assert(Find(fixture.native.events, "video.timing:menu_720p60") ==
			fixture.native.events.size());
	};
	gp.on_start = [&] {
		assert(gp.button_maps == std::vector<std::uint16_t>({0}));
	};
	TempDirectory package;
	PopulateFesGpPackage(&package);
	bool outgoing_reset_seen = false;
	fixture.native.fpga.on_program = [&] {
		if (fixture.native.fpga.calls == 2)
			outgoing_reset_seen = fixture.native.mmio.writes.empty() &&
				driver_events.empty();
	};
	const std::string package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	assert(fixture.runtime.LoadCore(package.path, package_id).ok());
	assert(outgoing_reset_seen);
	assert(fixture.native.fpga.profiles.back() ==
		mister::native::ProgrammingProfile::fes_gp_v1);
	assert(driver_events == std::vector<std::string>({
		"driver.begin", "driver.identify", "driver.buttons", "driver.start"}));
	assert(fixture.native.input.open_calls == 1);
	assert(fixture.native.input.start_calls == 1);
	assert(fixture.native.input.HasActiveCallback());
	assert(gp.button_maps == std::vector<std::uint16_t>({0}));
	const mister::Status running = fixture.runtime.status();
	assert(running.state == mister::State::running_development);
	assert(running.package_id == package_id);
	assert(running.declared_core == "fes.pong");
	assert(running.core == "fes.pong");
	assert(gp.start_generations == std::vector<std::uint64_t>({1}));

	driver_events.clear();
	fixture.native.fpga.on_program = [&] {
		if (fixture.native.fpga.calls == 3)
			assert(driver_events == std::vector<std::string>({
				"driver.buttons", "driver.quiesce"}));
	};
	assert(fixture.runtime.Stop().ok());
	assert(fixture.native.fpga.profiles.back() ==
		mister::native::ProgrammingProfile::development_contained_v1);
}

void TestProductionFesInputDisconnectAndGenerationRetirement()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	TempDirectory temporary;
	TempDirectory package;
	PopulateFesGpPackage(&package);
	std::vector<std::string> events;
	RecordingOpener opener(events);
	mister_test::FakeMmio mmio;
	RecordingFpga fpga(events);
	RecordingI2c i2c(events);


	RecordingVideo idle_video(events);
	FixedClock clock(100);

	LedgerLog log(events);
	FixedVideoBringup game_video(i2c, clock, log,
		Menu720p60Recipe());
	mister_test::FakeInputDevice device;
	RetainingNativeInput input(device, clock);
	const InputDeviceIdentity identity = {
		"FogCast Virtual Gamepad", 0x0006, 0x0000, 0x0001, 0x0001};
	FesGp transport(mmio, clock);
	FesGpCoreDriver gp_driver(transport);
	RecordingFaultSink sink;
	const std::string idle = temporary.File("idle.rbf", "idle");
	NativeHardware hardware(opener, fpga, idle_video, game_video,
		input, identity, clock, log, idle, {30000, 10000, 10000},
		&gp_driver, {"/tmp"});
	hardware.SetFaultSink(&sink);
	const std::string package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";

	std::unique_ptr<mister::AdmittedCorePackage> first;
	assert(hardware.AdmitCorePackage(package.path, package_id, &first).ok());
	ScriptFesGpActivation(&mmio);
	const mister::HardwareResult activated = hardware.LoadCore(std::move(first), 1);
	assert(activated.error.ok() && activated.observed_core == "fes.pong");
	assert(mmio.writes.size() == 36);

	PushFesGpResponse(&mmio, true, FesGpButtonUp);
	device.Push({InputControl::up, 1});
	device.Push({InputControl::synchronize, 0});
	assert(device.WaitForReads(2));
	device.PushError({mister::ErrorCode::io_failed, "gamepad disconnected"});
	assert(device.WaitForReads(3));
	// Reading the error precedes the worker's fault callback. Observe delivery
	// before replacement retires the generation and suppresses pending faults.
	assert(sink.WaitForFaults(1));

	// The replacement joins the failed worker, sends its final neutral, then
	// quiesces the outgoing fabric before resetting the new GP session.
	PushFesGpResponse(&mmio, false, 0);
	PushFesGpResponse(&mmio, true, FesGpGameplayHoldReset);
	ScriptFesGpActivation(&mmio);
	std::unique_ptr<mister::AdmittedCorePackage> replacement;
	assert(hardware.AdmitCorePackage(package.path, package_id, &replacement).ok());
	const mister::HardwareResult replaced =
		hardware.LoadCore(std::move(replacement), 2);
	assert(replaced.error.ok() && replaced.observed_core == "fes.pong");
	assert(input.writers.size() == 2 && input.callbacks.size() == 2);
	assert(mmio.writes.size() == 78);
	assert((mmio.writes[37].value & FesGpOpcodeMask) ==
		FesGpOpcodeButtons * (FesGpOpcodeMask & (~FesGpOpcodeMask + 1u)));
	assert((mmio.writes[37].value & FesGpArgumentMask) == FesGpButtonUp);
	assert((mmio.writes[39].value & FesGpArgumentMask) == 0);
	const auto disconnect_faults = sink.Faults();
	assert(disconnect_faults.size() == 1 && disconnect_faults[0].generation == 1);

	const std::size_t replacement_writes = mmio.writes.size();
	assert(input.writers[0]({FesGpButtonUp}, 1000).ok());
	input.callbacks[0](1,
		{mister::ErrorCode::io_failed, "retained old-generation callback"});
	assert(mmio.writes.size() == replacement_writes);
	const auto retired_faults = sink.Faults();
	assert(retired_faults.size() == 2 && retired_faults[1].generation == 1);

	// Satisfy destruction's final neutral without weakening the stale-writer
	// assertion above.
	PushFesGpResponse(&mmio, true, 0);
}

void TestOnlyVerifiedFesGpMismatchIsQuiescedDuringIdleRecovery()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	auto run = [](std::vector<std::uint16_t> words, bool expect_quiesce) {
		TempDirectory temporary;
		TempDirectory package;
		PopulateFesGpPackage(&package);
		std::vector<std::string> events;
		RecordingOpener opener(events);
		mister_test::FakeMmio mmio;
		RecordingFpga fpga(events);
		RecordingI2c i2c(events);


		RecordingVideo idle_video(events);
		FixedClock clock(100);

		LedgerLog log(events);
		FixedVideoBringup game_video(i2c, clock, log,
			Menu720p60Recipe());
		RecordingInput input(events, clock);
		const InputDeviceIdentity identity = {
			"FogCast Virtual Gamepad", 0x0006, 0x0000, 0x0001, 0x0001};
		FesGp transport(mmio, clock);
		FesGpCoreDriver gp_driver(transport);
		NativeHardware hardware(opener, fpga, idle_video, game_video,
			input, identity, clock, log, temporary.File("idle.rbf", "idle"),
			{30000, 10000, 10000}, &gp_driver, {"/tmp"});
		const std::string package_id =
			"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(hardware.AdmitCorePackage(package.path, package_id, &admitted).ok());
		ScriptFesGpIdentity(&mmio, words);
		if (expect_quiesce) PushFesGpResponse(&mmio, true, 0);
		const mister::HardwareResult loaded = hardware.LoadCore(std::move(admitted), 1);
		assert(loaded.error.code == mister::ErrorCode::core_mismatch);
		assert(mmio.writes.size() == FesGpIdentityWordCount * 2);
		const std::size_t expected_writes = FesGpIdentityWordCount * 2 +
			(expect_quiesce ? 2 : 0);
		fpga.on_program = [&] {
			if (fpga.calls == 2) assert(mmio.writes.size() == expected_writes);
		};
		assert(hardware.LoadIdle().error.ok());
		assert(fpga.calls == 2);
		assert(mmio.writes.size() == expected_writes);
		if (expect_quiesce) {
			const auto& command = mmio.writes[expected_writes - 1].value;
			assert((command & FesGpOpcodeMask) ==
				FesGpOpcodeGameplay * (FesGpOpcodeMask & (~FesGpOpcodeMask + 1u)));
			assert((command & FesGpArgumentMask) == FesGpGameplayHoldReset);
		}
	};

	std::vector<std::uint16_t> wrong_magic = FesGpIdentityWords();
	wrong_magic[FesGpIdentityMagic0Index] ^= 1u;
	run(std::move(wrong_magic), false);
	std::vector<std::uint16_t> wrong_abi = FesGpIdentityWords();
	wrong_abi[FesGpIdentityAbiMajorIndex] ^= 1u;
	run(std::move(wrong_abi), false);
	std::vector<std::uint16_t> missing_capability = FesGpIdentityWords();
	missing_capability[FesGpIdentityCapabilitiesIndex] = 0;
	run(std::move(missing_capability), false);
	std::vector<std::uint16_t> wrong_build = FesGpIdentityWords();
	wrong_build[FesGpIdentityBuildIDStartIndex] ^= 1u;
	run(std::move(wrong_build), true);
}

void TestUnknownAndContainedFabricReceiveNoMisterQuiesceWords()
{
	Fixture startup;
	assert(startup.hardware.LoadIdle().error.ok());
	assert(startup.mmio.writes.empty());

	Fixture contained;
	assert(contained.hardware.LoadContainedDevelopmentRBF(contained.rbf, 1).error.ok());
	contained.mmio.writes.clear();
	assert(contained.hardware.LoadIdle().error.ok());
	assert(contained.mmio.writes.empty());
}


void TestDriverIdentifyStartAndQuiesceFailuresHaveOneRecoveryDecision()
{
	const std::string package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		gp.identify_result.error = {mister::ErrorCode::core_mismatch,
			"injected stable identity mismatch"};
		gp.identify_result.safe_to_quiesce = true;
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).code ==
			mister::ErrorCode::core_mismatch);
		assert(fixture.native.fpga.calls == 3);
		assert(fixture.runtime.status().state == mister::State::idle);
		assert(Count(events, "driver.identify") == 1);
		assert(Count(events, "driver.buttons") == 0);
		assert(Count(events, "driver.quiesce") == 1);
		assert(gp.quiesce_generations == std::vector<std::uint64_t>({1}));
	}
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		gp.identify_result.error = {mister::ErrorCode::core_mismatch,
			"injected unverified identity mismatch"};
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).code ==
			mister::ErrorCode::core_mismatch);
		assert(fixture.native.fpga.calls == 3);
		assert(fixture.runtime.status().state == mister::State::idle);
		assert(Count(events, "driver.identify") == 1);
		assert(Count(events, "driver.quiesce") == 0);
	}
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		gp.identify_result.error = {mister::ErrorCode::io_failed,
			"injected identify failure"};
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).code ==
			mister::ErrorCode::io_failed);
		assert(fixture.native.fpga.calls == 3);
		assert(fixture.runtime.status().state == mister::State::idle);
		assert(Count(events, "driver.identify") == 1);
		assert(Count(events, "driver.buttons") == 0);
		assert(Count(events, "driver.quiesce") == 0);
	}
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		gp.start_result.error = {mister::ErrorCode::io_failed,
			"injected start failure"};
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).code ==
			mister::ErrorCode::io_failed);
		assert(fixture.native.fpga.calls == 3);
		assert(Count(events, "driver.start") == 1);
		assert(Count(events, "driver.quiesce") == 1);
	}
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).ok());
		gp.quiesce_result = {{mister::ErrorCode::io_failed,
			"injected quiesce failure"}, true, ""};
		assert(fixture.runtime.Stop().code == mister::ErrorCode::idle_failed);
		assert(fixture.runtime.status().state == mister::State::reboot_required);
		assert(fixture.native.fpga.calls == 2);
		assert(Count(events, "driver.quiesce") == 1);
	}
}



void TestPackageReplacementQuiesceFailureRespectsMutationBoundary()
{
	const std::string package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).ok());
		events.clear();
		gp.quiesce_generations.clear();
		gp.quiesce_result = {{mister::ErrorCode::io_failed,
			"injected pre-mutation quiesce failure"}, false, ""};
		const mister::Error error = fixture.runtime.LoadCore(package.path, package_id);
		assert(error.code == mister::ErrorCode::idle_failed);
		assert(fixture.runtime.status().state == mister::State::reboot_required);
		assert(fixture.native.fpga.calls == 2);
		assert(Count(events, "driver.quiesce") == 2);
		assert(gp.quiesce_generations ==
			std::vector<std::uint64_t>({1, 1}));
		assert(gp.start_generations == std::vector<std::uint64_t>({1}));
	}
	{
		std::vector<std::string> events;
		RecordingDriver gp(events);
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		PopulateFesGpPackage(&package);
		assert(fixture.runtime.LoadCore(package.path, package_id).ok());
		events.clear();
		gp.quiesce_generations.clear();
		gp.quiesce_result = {{mister::ErrorCode::io_failed,
			"injected ambiguous quiesce failure"}, true, ""};
		const mister::Error error = fixture.runtime.LoadCore(package.path, package_id);
		assert(error.code == mister::ErrorCode::io_failed);
		assert(fixture.runtime.status().state == mister::State::idle);
		assert(fixture.native.fpga.calls == 3);
		assert(Count(events, "driver.quiesce") == 1);
		assert(gp.quiesce_generations == std::vector<std::uint64_t>({1}));
		assert(gp.start_generations == std::vector<std::uint64_t>({1}));
		assert(fixture.native.fpga.profiles.back() ==
			mister::native::ProgrammingProfile::development_contained_v1);
	}
}

void TestMutatingProgramFailureForgetsOutgoingDriverBeforeRecovery()
{
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	fixture.native.fpga.fail_call = 2;
	TempDirectory package;
	PopulateFesGpPackage(&package);
	const mister::Error error = fixture.runtime.LoadCore(package.path,
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0");
	assert(error.code == mister::ErrorCode::program_failed);
	assert(fixture.native.fpga.calls == 3);
	assert(fixture.native.mmio.writes.empty());
	assert(events.empty());
	assert(fixture.runtime.status().state == mister::State::idle);
}

void TestDriverFaultCallbackRejectsOldPackageGeneration()
{
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	TempDirectory package;
	PopulateFesGpPackage(&package);
	const std::string package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	assert(fixture.runtime.LoadCore(package.path, package_id).ok());
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadCore(package.path, package_id).ok());
	assert(gp.start_generations == std::vector<std::uint64_t>({1, 2}));
	gp.Report(1, {mister::ErrorCode::io_failed, "stale GP input fault"});
	assert(fixture.runtime.status().state == mister::State::running_development);
	gp.Report(2, {mister::ErrorCode::io_failed, "active GP input fault"});
	assert(WaitForState(fixture.runtime, mister::State::idle));
	assert(fixture.runtime.status().error.message == "active GP input fault");
	assert(fixture.native.fpga.calls == 5);
}















void TestIdleRequiresVideo()
{
	Fixture fixture;
	const mister::HardwareResult idle = fixture.hardware.LoadIdle();
	assert(idle.error.ok());
	assert(idle.mutation_attempted);
	assert(idle.observed_core == "MENU");
	assert(fixture.events == std::vector<std::string>({
		"artifact.open:idle.rbf",
		"idle.video.quiesce",
		"fpga.program",
		"idle.video:",
	}));
	assert(fixture.idle_video.deadlines == std::vector<std::uint64_t>({10100}));
	assert(fixture.fpga.profiles == std::vector<mister::native::ProgrammingProfile>({
		mister::native::ProgrammingProfile::development_contained_v1}));
	assert(fixture.idle_video.last_idle.expected_core.empty());
}



void TestSplashIdleProgramsWithoutProbeOrFramebuffer()
{
	Fixture fixture(nullptr, mister::native::SplashIdle());
	fixture.idle_video.result.observed_core.clear();
	const mister::HardwareResult idle = fixture.hardware.LoadIdle();
	assert(idle.error.ok());
	assert(idle.mutation_attempted);
	assert(idle.observed_core.empty());
	assert(fixture.fpga.profiles == std::vector<mister::native::ProgrammingProfile>({
		mister::native::ProgrammingProfile::development_contained_v1}));
	assert(fixture.idle_video.last_idle.expected_core.empty());
}



void TestIdlePreflightFailureCallsNeitherFpgaNorVideo()
{
	Fixture fixture;
	fixture.opener.fail_call = 1;
	const mister::HardwareResult result = fixture.hardware.LoadIdle();
	assert(result.error.code == mister::ErrorCode::io_failed);
	assert(!result.mutation_attempted);
	assert(fixture.fpga.calls == 0);
	assert(fixture.idle_video.calls == 0);
}

void TestIdleFpgaFailureAfterQuiesceReportsHardwareMutation()
{
	Fixture before;
	before.fpga.result = {{mister::ErrorCode::program_failed, "before"}, false};
	const mister::HardwareResult before_result = before.hardware.LoadIdle();
	assert(before_result.error.code == mister::ErrorCode::program_failed);
	assert(before_result.mutation_attempted);
	assert(before.idle_video.calls == 0);

	Fixture after;
	after.fpga.result = {{mister::ErrorCode::program_failed, "after"}, true};
	const mister::HardwareResult after_result = after.hardware.LoadIdle();
	assert(after_result.error.code == mister::ErrorCode::program_failed);
	assert(after_result.mutation_attempted);
	assert(after.idle_video.calls == 0);
}

void TestIdleVideoFailureIsAttemptedIoFailureWithoutCleanup()
{
	Fixture fixture;
	fixture.idle_video.result.error = {
		mister::ErrorCode::program_failed, "injected video failure"};
	fixture.idle_video.result.observed_core = "MENU";
	const mister::HardwareResult result = fixture.hardware.LoadIdle();
	assert(result.error.code == mister::ErrorCode::io_failed);
	assert(result.error.message == "injected video failure");
	assert(result.mutation_attempted);
	assert(result.observed_core == "MENU");
	assert(fixture.fpga.calls == 1);
	assert(fixture.idle_video.calls == 1);
	assert(fixture.events == std::vector<std::string>({
		"artifact.open:idle.rbf",
		"idle.video.quiesce",
		"fpga.program",
		"idle.video:",
	}));
}














void TestUnavailableHardwareRemainsFailureOnly()
{
	const mister::Error reason = {
		mister::ErrorCode::io_failed, "injected construction failure"};
	std::unique_ptr<mister::Hardware> hardware =
		mister::CreateUnavailableHardware(reason);
	assert(hardware);
	assert(hardware->LoadIdle().error.code == mister::ErrorCode::io_failed);
	assert(hardware->LoadContainedDevelopmentRBF("/x", 1).error.code ==
		mister::ErrorCode::io_failed);
	assert(hardware->LoadContainedDevelopmentRBF("/x", 1).error.code ==
		mister::ErrorCode::io_failed);
	std::unique_ptr<mister::AdmittedCorePackage> package;
	assert(hardware->AdmitCorePackage("/x", std::string(64, 'a'), &package).code ==
		mister::ErrorCode::io_failed);
	mister::CorePackageInspection inspection;
	assert(hardware->InspectCorePackage("/x", std::string(64, 'a'),
		&inspection).code == mister::ErrorCode::io_failed);
}

void TestMisterCartridgeCapabilitiesAreSorted()
{
	Fixture kit;
	RecordingDriver driver(kit.events);
	mister::native::NativeHardware hardware(kit.opener, kit.fpga, kit.idle_video,
		kit.game_video, kit.input, kit.input_identity, kit.clock, kit.log, kit.idle,
		{30000, 10000, 10000}, &driver, {"/tmp"}, mister::native::SplashIdle(),
		nullptr, nullptr, &kit.disk_window, mister::native::NativePlatform::de10_nano,
		nullptr, nullptr, &driver, &driver, &driver, &driver, &driver);
	kit.fpga.boot_hps_ddr_layout = true;
	assert(hardware.capabilities().programming_profiles == std::vector<std::string>({
		"development-contained-v1", "fes-gp-v1", "mister-gameboy-v1",
		"mister-megadrive-v1", "mister-nes-v1", "mister-sms-v1", "mister-snes-v1"}));
}

void TestInspectionReportsActualDriverCompatibilityWithoutMutation()
{
	std::vector<std::string> gp_events;
	RecordingDriver gp_driver(gp_events);
	Fixture available(&gp_driver);
	TempDirectory package;
	PopulateFesGpPackage(&package);
	const std::string id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	mister::CorePackageInspection inspection;
	assert(available.hardware.InspectCorePackage(package.path, id,
		&inspection).ok());
	assert(inspection.compatible && inspection.compatibility_error.ok());
	assert(inspection.package_id == id);
	assert(available.fpga.programmed.empty() && gp_events.empty());
	const mister::Capabilities capabilities = available.hardware.capabilities();
	assert(capabilities.programming_profiles == std::vector<std::string>({
		"development-contained-v1", "fes-gp-v1"}));
	assert(capabilities.abis.size() == 6);
	assert(capabilities.abis[0].id == "fes.application");
	assert(capabilities.abis[0].interfaces.size() == 8);
	assert(capabilities.abis[0].interfaces[6].id == "fes.memory.hps-ddr");
	assert(capabilities.abis[0].interfaces[6].major == 1);
	assert(capabilities.abis[0].interfaces[6].minor == 0);
	assert(capabilities.abis[0].interfaces[7].id == "fes.video.fixed-720p60");
	const auto& computer = capabilities.abis[1];
	assert(computer.id == "fes.computer" && computer.major == 1 && computer.minor == 0);
	std::vector<std::string> computer_interfaces;
	for (const auto& interface : computer.interfaces) {
		// Spectrum tape is a PZX stream; snapshot interfaces are host metadata.
		assert(interface.major == (interface.id == "fes.media.spectrum-tape" ? 2 : 1) && interface.minor == 0);
		computer_interfaces.push_back(interface.id);
	}
	assert(computer_interfaces == std::vector<std::string>({"fes.audio.pcm-s16-stereo-48k",
		"fes.expansion.apple2-bus", "fes.expansion.atari-st-bus", "fes.expansion.c64-bus", "fes.expansion.spectrum-bus",
		"fes.gamepad.ports", "fes.keyboard.hid", "fes.media.apple2-floppy",
		"fes.media.atari-st-floppy", "fes.media.atari-st-floppy-geometry", "fes.media.atari-st-floppy-tracks", "fes.media.atari-st-floppy-write", "fes.media.c64-disk", "fes.media.spectrum-disk", "fes.media.spectrum-snapshot", "fes.media.spectrum-snapshot-128", "fes.media.spectrum-snapshot-plus3", "fes.media.spectrum-tape", "fes.media.zx81-tape", "fes.media.zx81-tape-write",
		"fes.memory.hps-ddr", "fes.mouse.relative", "fes.video.fixed-720p60"}));
	// 1.1 is its own entry: the 1.0 interfaces and identity word 16's.
	const auto& computer_11 = capabilities.abis[2];
	assert(computer_11.id == "fes.computer" && computer_11.major == 1 && computer_11.minor == 1);
	std::vector<std::string> computer_11_interfaces;
	for (const auto& interface : computer_11.interfaces) computer_11_interfaces.push_back(interface.id);
	std::vector<std::string> expected_11 = computer_interfaces;
	expected_11.insert(expected_11.end(), {"fes.keyboard.events", "fes.machine.model", "fes.media.ata-disk", "fes.media.atapi-cd", "fes.media.c64-disk-write", "fes.media.c64-tape", "fes.media.pc-floppy", "fes.media.pcxt-floppy", "fes.media.pcxt-floppy-write", "fes.pc386.machine", "fes.pcxt.machine", "fes.persistence.words",
		"fes.rtc.wall-clock"});
	std::sort(expected_11.begin(), expected_11.end());
	assert(computer_11_interfaces == expected_11);
	const auto& core_v2 = capabilities.abis[3];
	assert(core_v2.id == "fes.core" && core_v2.major == 2 && core_v2.minor == 0);
	std::vector<std::string> core_v2_interfaces;
	for (const auto& interface : core_v2.interfaces) {
		assert(interface.major == 1 && interface.minor == 0);
		core_v2_interfaces.push_back(interface.id);
	}
	assert(core_v2_interfaces == std::vector<std::string>({
		"fes.audio.pcm-s16-stereo-48k",
		"fes.input.gamepad",
		"fes.input.keyboard",
		"fes.input.keypad",
		"fes.input.pointer",
		"fes.memory.hps-ddr",
		"fes.persist.state",
		"fes.rtc.wall-clock",
		"fes.storage.block",
		"fes.storage.removable",
		"fes.storage.rom-load",
		"fes.video.scanout"}));
	assert(capabilities.abis[4].id == "fes.simple-computer");
	assert(capabilities.abis[4].interfaces[0].id == "fes.audio.pcm-s16-stereo-48k");
	assert(capabilities.abis[5].id == "fes.simple-game");
	assert(capabilities.media_units.empty());

	Fixture unavailable;
	assert(unavailable.hardware.InspectCorePackage(package.path, id,
		&inspection).ok());
	assert(!inspection.compatible);
	assert(inspection.compatibility_error.code == mister::ErrorCode::unsupported_abi);
	assert(inspection.compatibility_error.phase == "compatibility");
	assert(unavailable.hardware.capabilities().programming_profiles ==
		std::vector<std::string>({"development-contained-v1"}));
	assert(unavailable.hardware.InspectCorePackage(package.path,
		std::string(64, '0'), &inspection).code ==
		mister::ErrorCode::invalid_package);
}

void TestPcxtDosPackageInspectionAcceptsRuntimeFloppyContract()
{
	std::vector<std::string> gp_events;
	RecordingDriver gp_driver(gp_events);
	Fixture available(&gp_driver);
	TempDirectory package;
	std::string manifest = ReadText(
		"tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "id = \"fes.pong\"", "id = \"fes.pcxt-dos\"");
	ReplaceAll(&manifest, "id = \"fes.simple-game\"", "id = \"fes.computer\"");
	ReplaceAll(&manifest, "[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 0",
		"[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 1");
	ReplaceAll(&manifest, "id = \"fes.gamepad\"", "id = \"fes.media.pcxt-floppy\"");
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText(
		"tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(opened.descriptor.core.id == "fes.pcxt-dos");
	assert(opened.descriptor.abi.id == "fes.computer" &&
		opened.descriptor.abi.major == 1 && opened.descriptor.abi.minor == 1);
	assert(opened.descriptor.interfaces.size() == 2);
	mister::CorePackageInspection inspection;
	assert(available.hardware.InspectCorePackage(package.path, opened.package_id,
		&inspection).ok());
	assert(inspection.compatible && inspection.compatibility_error.ok());
	assert(inspection.persistence_layout.id.empty());
	assert(inspection.descriptor.core.id == "fes.pcxt-dos");
	assert(available.fpga.programmed.empty() && gp_events.empty());
}

void TestApplicationVideoOnlyLifecycleNeedsNoInput()
{
	for (const bool ports : {false, true}) {
	for (const bool audio : {false, true}) {
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	TempDirectory package;
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.simple-game", "fes.application");
	const auto first = manifest.find("[[interfaces]]");
	const auto second = manifest.find("[[interfaces]]", first + 1);
	assert(first != std::string::npos && second != std::string::npos);
	manifest.erase(first, second - first); // remove gamepad; retain fixed video
	if (ports) manifest += "\n[[interfaces]]\nid = \"fes.gamepad.ports\"\nmajor = 1\nminor = 0\nrequired = true\n";
	if (audio) manifest += "\n[[interfaces]]\nid = \"fes.audio.pcm-s16-stereo-48k\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	for (unsigned run = 0; run < 2; ++run) {
		assert(fixture.runtime.LoadCore(package.path, opened.package_id).ok());
		const auto status = fixture.runtime.status();
		assert(status.active_package.observed.abi.id == "fes.application");
		assert(status.active_package.observed.build_id == opened.descriptor.build.id);
		assert(status.capabilities.active_interfaces.size() == 1u + (audio ? 1u : 0u) + (ports ? 1u : 0u));
		assert(status.capabilities.active_interfaces.back().id == "fes.video.fixed-720p60");
		if (audio) assert(status.capabilities.active_interfaces[0].id == "fes.audio.pcm-s16-stereo-48k");
		assert(fixture.native.input.open_calls == 0);
		assert(fixture.runtime.Stop().ok());
		assert(fixture.runtime.status().state == mister::State::idle);
	}
	}
	}
}

void TestSimpleComputerAudioIsEnabledOnlyAfterIdentity()
{
	std::vector<std::string> driver_events;
	RecordingDriver driver(driver_events);
	Fixture fixture(&driver);
	auto load = [&](bool audio, std::uint64_t generation) {
		TempDirectory package;
		std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
		ReplaceAll(&manifest, "fes.simple-game", "fes.simple-computer");
		ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard");
		manifest += "\n[[interfaces]]\nid = \"fes.media.blob\"\nmajor = 1\nminor = 0\nrequired = true\n";
		if (audio)
			manifest += "\n[[interfaces]]\nid = \"fes.audio.pcm-s16-stereo-48k\"\nmajor = 1\nminor = 0\nrequired = true\n";
		package.File("manifest.toml", manifest);
		package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
		mister::native::OpenedCorePackage opened;
		assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(fixture.hardware.AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
		return fixture.hardware.LoadCore(std::move(admitted), generation);
	};
	auto has_phase = [&](const char* phase) {
		for (const auto& entry : fixture.log.records())
			if (entry.phase == phase && entry.error.ok()) return true;
		return false;
	};
	assert(load(true, 1).error.ok());
	assert(has_phase("audio_setup") && has_phase("audio_enable"));
	fixture.log.Clear();
	assert(load(false, 2).error.ok());
	assert(!has_phase("audio_setup") && !has_phase("audio_enable"));
	fixture.log.Clear();
	driver.identify_result.error = {mister::ErrorCode::core_mismatch, "injected identity failure"};
	assert(!load(true, 3).error.ok());
	assert(!has_phase("audio_setup") && !has_phase("audio_enable"));
}

void TestComputerControlsDispatchThroughSelectedCoreDriver()
{
	std::vector<std::string> events; RecordingDriver driver(events); Fixture fixture(&driver);
	mister::KeyboardHidRows rows{}; rows[0] = 32;
	assert(!fixture.hardware.SetKeyboardHid(rows).ok() && driver.keyboard_calls == 0);
	TempDirectory package; PopulateFesGpPackage(&package);
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	std::unique_ptr<mister::AdmittedCorePackage> admitted;
	assert(fixture.hardware.AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
	assert(fixture.hardware.LoadCore(std::move(admitted), 1).error.ok());
	assert(fixture.hardware.SetKeyboardHid(rows).ok());
	assert(driver.keyboard_calls == 1 && driver.keyboard == rows);
	assert(fixture.hardware.LoadComputerMedia(fixture.media_two).ok());
	assert(driver.media_calls == 1 && driver.media == std::vector<std::uint8_t>({'2','2'}));
	assert(fixture.hardware.LoadComputerMediaLive(fixture.media_zero).ok());
	assert(driver.live_media_calls == 1 && driver.media == std::vector<std::uint8_t>({'0'}));
	assert(fixture.hardware.ClearComputerMedia().ok() && driver.clear_calls == 1);
	mister::MediaUnitCapability unit; unit.unit = 0;
	unit.interface = {"fes.media.zx81-tape", 1, 0};
	unit.min_bytes = 1; unit.max_bytes = 16384; unit.chunk_bytes = 512; unit.saveable = false;
	driver.units.push_back(unit);
	assert(fixture.hardware.capabilities().media_units.size() == 1);
	assert(!fixture.hardware.InsertComputerMedia(1, fixture.media_two, 2).ok());
	assert(!fixture.hardware.InsertComputerMedia(0, fixture.media_two, 1).ok());
	assert(driver.unit_insert_calls == 0);
	assert(fixture.hardware.InsertComputerMedia(0, fixture.media_two, 2).ok());
	assert(driver.unit_insert_calls == 1 && driver.media == std::vector<std::uint8_t>({'2','2'}));
	assert(fixture.hardware.capabilities().media_units[0].state == mister::MediaUnitState::ready);
	assert(!fixture.hardware.capabilities().media_units[0].saveable);
	assert(fixture.hardware.EjectComputerMedia(0).ok() && driver.unit_eject_calls == 1);
	assert(fixture.hardware.capabilities().media_units[0].state == mister::MediaUnitState::empty);
	driver.control_error = {mister::ErrorCode::io_failed, "injected selected-driver error"};
	assert(fixture.hardware.SetKeyboardHid(rows).code == mister::ErrorCode::io_failed);
	assert(fixture.hardware.ClearComputerMedia().code == mister::ErrorCode::io_failed);
}

void TestComputerSnapshotInterfacesBecomeActiveThroughRuntime()
{
	std::vector<std::string> events;
	RecordingDriver driver(events);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	TempDirectory package;
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.simple-game", "fes.computer");
	ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard.hid");
	for (const char* id : {"fes.media.spectrum-snapshot", "fes.media.spectrum-snapshot-128",
		"fes.media.spectrum-snapshot-plus3"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id +
			"\"\nmajor = 1\nminor = 0\nrequired = false\n";
	manifest += "\n[[interfaces]]\nid = \"fes.media.spectrum-snapshot-unknown\"\nmajor = 1\nminor = 0\nrequired = false\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(fixture.runtime.LoadCore(package.path, opened.package_id).ok());
	const auto status = fixture.runtime.status();
	for (const char* id : {"fes.media.spectrum-snapshot", "fes.media.spectrum-snapshot-128",
		"fes.media.spectrum-snapshot-plus3"}) {
		bool active = false;
		for (const auto& interface : status.capabilities.active_interfaces)
			if (interface.id == id && interface.major == 1 && interface.minor == 0)
				active = true;
		assert(active);
	}
	for (const auto& interface : status.capabilities.active_interfaces)
		assert(interface.id != "fes.media.spectrum-snapshot-unknown");
	assert(fixture.runtime.Stop().ok());
}

// A video-only application, optionally requiring fes.memory.hps-ddr 1.0.
void PopulateHpsDdrApplication(TempDirectory* package, bool hps_ddr,
	mister::native::OpenedCorePackage* opened)
{
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.simple-game", "fes.application");
	const auto first = manifest.find("[[interfaces]]");
	const auto second = manifest.find("[[interfaces]]", first + 1);
	assert(first != std::string::npos && second != std::string::npos);
	manifest.erase(first, second - first); // remove gamepad; retain fixed video
	if (hps_ddr)
		manifest += "\n[[interfaces]]\nid = \"fes.memory.hps-ddr\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package->File("manifest.toml", manifest);
	package->File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	assert(mister::native::OpenCorePackage(package->path, "", opened).ok());
}

// The successful MSEL 9 readback sequence that the FPGA manager test scripts.
void ScriptFpgaProgramming(mister_test::FakeMmio* mmio)
{
	using namespace mister::native::generated;
	const auto mode = [](std::uint32_t value) { return (9u << 3) | value; };
	mmio->values[kFpgaControlAddress] = 0xa5a500c2u;
	mmio->values[kFpgaMonitorAddress] = 7;
	for (const std::uint32_t value : {4u, 0u, 1u, 1u, 2u, 2u, 3u, 3u, 4u, 4u})
		mmio->PushRead(kFpgaStatusAddress, mode(value));
	for (const std::uint32_t value : {1u, 3u, 7u})
		mmio->PushRead(kFpgaMonitorAddress, value);
	for (const std::uint32_t value : {1u, 0u, 1u, 1u, 1u})
		mmio->PushRead(kFpgaDclkStatusAddress, value);
}

void SetHpsDdrMirrors(mister_test::FakeMmio* mmio, bool matching)
{
	using namespace mister::native::generated;
	const std::pair<std::uint32_t, std::uint32_t> mirrors[] = {
		{kSdrCportWidthAddress, FesApplicationHpsDdrCfgPortWidth},
		{kSdrCportWmapAddress, FesApplicationHpsDdrCfgCportWfifoMap},
		{kSdrCportRmapAddress, FesApplicationHpsDdrCfgCportRfifoMap},
		{kSdrRfifoCmapAddress, FesApplicationHpsDdrCfgRfifoCportMap},
		{kSdrWfifoCmapAddress, FesApplicationHpsDdrCfgWfifoCportMap},
		{kSdrCportRdwrAddress, FesApplicationHpsDdrCfgCportType},
		{kSdrPortCfgAddress, FesApplicationHpsDdrCfgAxiMmSelect}};
	// A core without the fpga2sdram cell leaves every cfg_* input reading one.
	for (const auto& mirror : mirrors)
		mmio->values[mirror.first] = matching ? mirror.second : 0xffffffffu;
}

// Programming, the FES GP mailbox and the SDR registers share one bus, as in
// production, so the fake records the complete activation write order.
class MenuOperations final : public mister::native::MenuWindowOperations {
public:
 std::vector<std::uint32_t> pixels=std::vector<std::uint32_t>(8388608/4,0xdeadbeef);
 bool driver=true,fail_revoke=false;unsigned grants=0,revokes=0,cleans=0;
 struct Cleaned {std::uint64_t offset;std::uint32_t width,height,stride;};
 std::vector<Cleaned> cleaned;
 std::vector<std::uint64_t> granted;
 mister::Error Grant(std::uint64_t offset,std::uint64_t bytes,int* fd) override {
  assert(offset==0&&(bytes==8388608||bytes==83886080));
  if(!driver)return {mister::ErrorCode::io_failed,"no fes-window driver"};
  granted.push_back(bytes);*fd=int(100+ ++grants);return {};
 }
 mister::Error Map(int,std::size_t bytes,void** out) override {assert(bytes==8388608);*out=pixels.data();return {};}
 void Unmap(void*,std::size_t) override {}
 mister::Error Clean(int,std::uint64_t offset,std::uint32_t width,std::uint32_t height,std::uint32_t stride) override {
  cleaned.push_back({offset,width,height,stride});++cleans;return {};
 }
 mister::Error Revoke(int) override {
  ++revokes;return fail_revoke?mister::Error{mister::ErrorCode::io_failed,"menu revoke failed"}:mister::Error{};
 }
 mister::Error Duplicate(int fd,int* copy) override {*copy=fd+1000;return {};}
 void Close(int) override {}
 bool Granted() const {return grants>revokes;}
};
void TestMenuRevocationFailureBlocksIdleAndReplacement()
{
 using namespace mister::native;
 MenuOperations operations;MenuWindow memory(operations);
 assert(memory.Activate(false,false).ok());
 operations.fail_revoke=true;
 Fixture fixture(nullptr,SplashIdle(),&memory);
 const auto idle=fixture.hardware.LoadIdle();
 assert(!idle.error.ok()&&idle.error.phase=="quiesce");
 assert(fixture.fpga.calls==0&&fixture.opener.calls==0&&fixture.idle_video.calls==0);
 // Even a later successful-looking device cannot erase a failed revoke.
 operations.fail_revoke=false;
 const auto replacement=fixture.hardware.LoadContainedDevelopmentRBF(fixture.rbf,17);
 assert(!replacement.error.ok()&&replacement.error.phase=="quiesce");
 assert(fixture.fpga.calls==0&&operations.revokes==1);
 assert(!memory.Activate(true,false).ok()&&operations.grants==1);
}
// The client draws into the slot the hardware names, then commits it.
mister::Error PresentBackSlot(mister::native::NativeHardware& hardware,mister::MenuDisplayInfo* info)
{
 std::uint8_t slot=0;mister::Error error=hardware.MenuBackSlot(&slot);
 return error.ok()?hardware.PresentMenuSlot(slot,{},info):error;
}
// The (index, argument) of each MenuBlit exchange written since begin. An
// exchange writes its fields twice, settled and then toggled.
std::vector<std::pair<unsigned,unsigned>> BlitRequests(const mister_test::FakeMmio& mmio,std::size_t begin)
{
 using namespace mister::native::generated;
 std::vector<std::pair<unsigned,unsigned>> requests;bool second=false;
 for(std::size_t i=begin;i<mmio.writes.size();++i) {
  const auto value=mmio.writes[i].value;
  if(mmio.writes[i].offset!=kSpiGpoAddress||((value&FesGpOpcodeMask)>>24)!=FesApplicationOpcodeMenuBlit)continue;
  if((second=!second))continue;
  requests.push_back({unsigned((value&FesGpIndexMask)>>16),unsigned(value&FesGpArgumentMask)});
 }
 return requests;
}
struct MenuGpScript {
 mister_test::FakeMmio* mmio;
 bool toggle=false;
 // A session plane reports premultiplied RGBA and its picture rectangle.
 bool session=false;
 void Reply(std::uint16_t value=0){toggle=!toggle;PushFesGpResponse(mmio,toggle,value);}
 void Info(std::uint16_t state,std::uint32_t sequence,std::uint32_t underflows=0){
  const std::uint16_t words[]={1280,720,5120,16384,56,0,64,std::uint16_t(session?2:1),2,state,
   static_cast<std::uint16_t>(sequence),static_cast<std::uint16_t>(sequence>>16),
   static_cast<std::uint16_t>(underflows),static_cast<std::uint16_t>(underflows>>16)};
  for(auto word:words)Reply(word);
  if(session)for(std::uint16_t word:{312,90,656,540})Reply(word);
 }
 void Identity(std::uint16_t capabilities){
  using namespace mister::native::generated;
  auto words=FesGpIdentityWords();
  words[FesGpIdentityAbiTagIndex]=FesApplicationAbiTag;
  words[FesGpIdentityCapabilitiesIndex]=capabilities;
  for(auto word:words)Reply(word);
 }
 // A blitter menu also proves its blitter idle with nothing completed.
 void BringUp(bool blitter=false,bool read_blitter=true,std::uint16_t capabilities=770){
  Identity(blitter?1794:capabilities);Info(8,0);Reply();Reply();Reply();Info(3,0);
  if(blitter&&read_blitter){Reply(0);Reply(0);}
 }
 // ReadBlit reads the completed count, then the state.
 void BlitState(std::uint16_t state,std::uint16_t completed){Reply(completed);Reply(state);}
 // Three quiesce exchanges, then BeginSession clears the GP toggle.
 void QuiesceRunningMenu(){Reply(0);Reply(8);Reply(0);toggle=false;}
 void Present(std::uint32_t sequence,std::uint32_t baseline,std::uint32_t final_underflows,bool pending_poll=false){
  Info(3,sequence,baseline);Reply();Reply();Reply();
  if(pending_poll)Info(7,sequence,baseline);
  Info(3,sequence+1,final_underflows);
 }
};
void TestSessionDisplayPreservesMachineOnCloseAndPlaneFailure(bool frame_mapping=false)
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"fes.simple-game","fes.simple-computer");ReplaceAll(&manifest,"fes.gamepad","fes.keyboard");
 for(const char* id:{"fes.media.blob","fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane"})
  manifest+="\n[[interfaces]]\nid = \""+std::string(id)+"\"\nmajor = 1\nminor = 0\nrequired = true\n";
 package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 // Exercise the lifecycle's explicit per-frame agreement independently of
 // the board adapter's allocation/publication tests.
 struct MappedMemory final : MenuMemory {
  MenuMemory& underlying;
  explicit MappedMemory(MenuMemory& m):underlying(m) {}
  bool FrameMapping() const override {return true;}
  bool FreshSlotsOnActivate() const override {return true;}
  mister::Error Activate(bool c,bool b) override {return underlying.Activate(c,b);}
  mister::Error Revoke() override {return underlying.Revoke();}
  mister::Error Share(int* fd) const override {return underlying.Share(fd);}
  mister::Error Clean(std::uint8_t slot,const std::vector<mister::MenuRect>& r) const override {return underlying.Clean(slot,r);}
  mister::Error CleanBlit(std::uint32_t f,std::uint32_t n,const std::vector<mister::MenuSpan>& r) const override {return underlying.CleanBlit(f,n,r);}
 } mapped(memory);
 MenuMemory* selected_memory=frame_mapping?static_cast<MenuMemory*>(&mapped):&memory;
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 const InputDeviceIdentity identity={"test",0,0,0,0};
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,selected_memory);
 std::unique_ptr<mister::AdmittedCorePackage> admitted;
 fpga.boot_hps_ddr_layout=false;
 assert(!hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 fpga.boot_hps_ddr_layout=true;
 // The shared plane is advertised with session display, so FogCast sees every
 // required interface of the package as supported.
 bool advertised=false,plane=false;for(const auto& abi:hardware.capabilities().abis)for(const auto& interface:abi.interfaces)
  if(abi.id==FesSimpleComputerABIID) {
   advertised|=interface.id==FesSimpleComputerInterfaceVideoSessionDisplayID;
   plane|=interface.id==std::string(kDisplayPlaneInterfaceID)&&interface.major==1&&interface.minor==0;
  }
 assert(advertised&&plane);
 assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 MenuGpScript script{&mmio};script.session=true;auto words=FesGpIdentityWords();
 words[FesGpIdentityAbiTagIndex]=FesSimpleComputerAbiTag;
 words[FesGpIdentityCapabilitiesIndex]=775;
 for(auto word:words)script.Reply(word);
 script.Info(8,0);script.Reply(); // configure
 for(unsigned row=0;row<8;++row){script.Reply();}
 script.Reply(); // execution release
 script.Info(9,0); // disabled, configured, drained
 auto loaded=hardware.LoadCore(std::move(admitted),17);
 if(!loaded.error.ok())fprintf(stderr,"session display activation: %s\n",loaded.error.message.c_str());
 assert(loaded.error.ok()&&fpga.calls==1&&fpga.hps_ddr_calls==1);
 assert(!hardware.menu_display().available&&hardware.menu_display().session&&hardware.menu_display().core_generation==17);
 assert(hardware.menu_display().package_id==opened.package_id);
 assert(hardware.menu_display().frame_mapping==frame_mapping);
 const auto begin=mmio.writes.size();
 const auto open_plane=[&] {
  for(unsigned row=0;row<8;++row){script.Reply();}
  script.Reply();script.Info(3,hardware.menu_display().displayed_sequence);
  assert(hardware.SetSessionDisplay(true,true).ok()&&hardware.menu_display().available);
  assert(hardware.menu_display().launcher_focus);
 };
 open_plane();
 // The plane belongs to the running machine. The idle health check never
 // reads a session display and can never reprogram one out from under it.
 {
  const auto owned=mmio.writes.size();
  assert(hardware.CheckIdleDisplayHealth().ok());
  assert(mmio.writes.size()==owned&&hardware.menu_display().available);
  assert(!hardware.menu_display().live.read&&fpga.calls==1);
 }
 const auto focused=mmio.writes.size();assert(hardware.SetComputerKeyboard(0).ok()&&mmio.writes.size()==focused);
 script.Present(0,0,0);mister::MenuDisplayInfo info;assert(PresentBackSlot(hardware,&info).ok());
 script.Reply();script.Info(9,1);assert(hardware.SetSessionDisplay(false,false).ok());
 assert(!hardware.menu_display().available&&!hardware.menu_display().launcher_focus&&fpga.calls==1);
 // A closed plane never holds launcher focus.
 assert(hardware.SetSessionDisplay(false,true).code==mister::ErrorCode::invalid_request);
 // A surround shows the plane while the machine keeps input: no neutral post,
 // and machine keys still reach the core.
 script.Reply();script.Info(3,1);
 assert(hardware.SetSessionDisplay(true,false).ok()&&hardware.menu_display().available);
 assert(!hardware.menu_display().launcher_focus);
 std::uint8_t reopened_slot=0;assert(hardware.MenuBackSlot(&reopened_slot).ok());
 assert(reopened_slot==(frame_mapping?1:0));
 auto keys=mmio.writes.size();for(unsigned row=0;row<8;++row){script.Reply();}
 assert(hardware.SetComputerKeyboard(0).ok()&&mmio.writes.size()>keys);
 // Taking focus on the shown plane neutralizes keys without touching the plane.
 for(unsigned row=0;row<8;++row){script.Reply();}
 assert(hardware.SetSessionDisplay(true,true).ok()&&hardware.menu_display().launcher_focus&&operations.Granted());
 keys=mmio.writes.size();assert(hardware.SetComputerKeyboard(0).ok()&&mmio.writes.size()==keys);
 // Returning focus is local, and the plane stays shown.
 assert(hardware.SetSessionDisplay(true,false).ok()&&mmio.writes.size()==keys);
 assert(hardware.menu_display().available&&!hardware.menu_display().launcher_focus&&operations.Granted());
 script.Reply();script.Info(9,1);assert(hardware.SetSessionDisplay(false,false).ok());
 assert(!hardware.menu_display().available&&!operations.Granted());
 open_plane();
 // Completion with a bad underflow delta invokes only plane quiesce.
 script.Present(1,0,kMenuUnderflowPresentCap+1);script.Reply();script.Info(25,2,kMenuUnderflowPresentCap+1);
 assert(!PresentBackSlot(hardware,&info).ok());
 assert(!hardware.menu_display().available&&hardware.menu_display().error.message=="menu underflow exceeded the per-present cap");
 bool original_failure_logged=false;
 for(const auto& record:log.records())
  if(record.operation=="session_display"&&record.phase=="present"&&
   record.error.message=="menu underflow exceeded the per-present cap")original_failure_logged=true;
 assert(original_failure_logged);
 assert(fpga.calls==1&&hardware.menu_display().core_generation==17&&!operations.Granted());
 for(std::size_t i=begin;i<mmio.writes.size();++i)
  if(mmio.writes[i].offset==kSpiGpoAddress)assert(((mmio.writes[i].value>>24)&127)!=FesSimpleComputerOpcodeExecution);
 // A session plane can prove drained while its sticky reader fault remains.
 script.Reply();script.Info(25,2);assert(hardware.SetSessionDisplay(false,false).ok());
 for(unsigned row=0;row<8;++row){script.Reply();}
 assert(hardware.SetComputerKeyboard(0).ok());
 // Stop still drains first, then uses the ordinary lifecycle execution hold.
 script.Reply();script.Reply(25);script.Reply();
 assert(hardware.LoadIdle().error.ok()&&fpga.calls==2&&fpga.programmed.back()=="idle.rbf");
 assert(!hardware.menu_display().session);
}

// An application machine with controller ports carries the same session plane. Launcher focus releases every port instead
// of a keyboard, and buttons pressed while the UI has focus never reach the
// machine.
void TestApplicationSessionDisplayReleasesControllers()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"fes.simple-game","fes.application");ReplaceAll(&manifest,"\"fes.gamepad\"","\"fes.gamepad.ports\"");
 for(const char* id:{"fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane"})
  manifest+="\n[[interfaces]]\nid = \""+std::string(id)+"\"\nmajor = 1\nminor = 0\nrequired = true\n";
 package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 const InputDeviceIdentity identity={"test",0,0,0,0};
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 fpga.boot_hps_ddr_layout=true;
 bool advertised=false,plane=false;for(const auto& abi:hardware.capabilities().abis)for(const auto& interface:abi.interfaces)
  if(abi.id==FesApplicationABIID) {
   advertised|=interface.id==FesApplicationInterfaceVideoSessionDisplayID;
   plane|=interface.id==std::string(kDisplayPlaneInterfaceID)&&interface.major==1&&interface.minor==0;
  }
 assert(advertised&&plane);
 std::unique_ptr<mister::AdmittedCorePackage> admitted;
 assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 MenuGpScript script{&mmio};script.session=true;
 script.Identity(FesApplicationCapabilityVideoFixed720p60|FesApplicationCapabilityGamepadPorts|
  FesApplicationCapabilityMemoryHpsDdr|FesApplicationCapabilityVideoSessionDisplay);
 script.Info(8,0);script.Reply(); // configure
 script.Reply();script.Reply(); // both controller ports released
 script.Reply(); // execution release
 script.Info(9,0); // disabled, configured, drained
 auto loaded=hardware.LoadCore(std::move(admitted),17);
 if(!loaded.error.ok())fprintf(stderr,"application session display activation: %s\n",loaded.error.message.c_str());
 assert(loaded.error.ok()&&hardware.menu_display().session&&!hardware.menu_display().available);
 // A surround leaves the controllers with the machine.
 script.Reply();script.Info(3,0);
 assert(hardware.SetSessionDisplay(true,false).ok()&&hardware.menu_display().available);
 script.Reply();auto writes=mmio.writes.size();
 assert(hardware.SetController(0,0x20,0).ok()&&mmio.writes.size()>writes);
 // Only a MiSTer port that declares fes.gamepad.analog takes a pad's sticks.
 writes=mmio.writes.size();
 assert(hardware.SetAnalogController(0,0x1000,mister::ControllerAxes{100,0,0,0}).code==
  mister::ErrorCode::unsupported_interface&&mmio.writes.size()==writes);
 // Focus releases both ports, then pressed buttons go nowhere.
 script.Reply();script.Reply();writes=mmio.writes.size();
 assert(hardware.SetSessionDisplay(true,true).ok()&&hardware.menu_display().launcher_focus);
 std::vector<std::uint32_t> released;
 for(std::size_t i=writes;i<mmio.writes.size();++i)
  if(mmio.writes[i].offset==kSpiGpoAddress&&(mmio.writes[i].value>>31))released.push_back(mmio.writes[i].value);
 assert(released.size()==2);
 for(std::size_t port=0;port<2;++port)
  assert(((released[port]>>24)&127)==FesApplicationOpcodeControllerButtons&&
   ((released[port]>>16)&255)==port&&(released[port]&65535)==0);
 writes=mmio.writes.size();
 assert(hardware.SetController(1,0x20,0).ok()&&mmio.writes.size()==writes);
 assert(hardware.SetAnalogController(1,0,mister::ControllerAxes{0,-100,0,0}).ok()&&mmio.writes.size()==writes);
 // Returning focus is local; the machine's controllers work again.
 assert(hardware.SetSessionDisplay(true,false).ok()&&mmio.writes.size()==writes);
 script.Reply();assert(hardware.SetController(1,0x20,0).ok()&&mmio.writes.size()>writes);
}

void TestApplicationSessionDisplayMutesSingleGamepad()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"fes.simple-game","fes.application");
 for(const char* id:{"fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane"})
  manifest+="\n[[interfaces]]\nid = \""+std::string(id)+"\"\nmajor = 1\nminor = 0\nrequired = true\n";
 package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());
 mister_test::FakeInputDevice device;RetainingNativeInput input(device,clock);
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 const InputDeviceIdentity identity={"test",0,0,0,0};
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 fpga.boot_hps_ddr_layout=true;
 std::unique_ptr<mister::AdmittedCorePackage> admitted;
 assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 MenuGpScript script{&mmio};script.session=true;
 script.Identity(FesApplicationCapabilityVideoFixed720p60|FesApplicationCapabilityGamepad|
  FesApplicationCapabilityMemoryHpsDdr|FesApplicationCapabilityVideoSessionDisplay);
 script.Info(8,0);script.Reply(); // configure
 script.Reply(); // input neutralization
 script.Reply(); // execution release
 script.Info(9,0); // disabled, configured, drained
 auto loaded=hardware.LoadCore(std::move(admitted),17);
 if(!loaded.error.ok())fprintf(stderr,"single-gamepad session activation: %s\n",loaded.error.message.c_str());
 assert(loaded.error.ok()&&hardware.menu_display().session&&!hardware.menu_display().available);
 assert(device.WaitUntilReading());

 std::size_t input_reads=0;
 auto push_report=[&](InputControl control,std::int32_t value) {
  device.Push({control,value});
  device.Push({InputControl::synchronize,0});
  device.Push({InputControl::horizontal,0});
  input_reads+=3;
  assert(device.WaitForReads(input_reads));
  // The worker's next blocking read proves Apply finished this report.
  assert(device.WaitUntilReading());
 };

 const auto button_arguments=[&](std::size_t begin) {
  std::vector<std::uint16_t> arguments;
  for(std::size_t i=begin;i<mmio.writes.size();++i) {
   const auto& write=mmio.writes[i];
   if(write.offset!=kSpiGpoAddress||!(write.value&FesGpRequestMask)||
    ((write.value&FesGpOpcodeMask)>>24)!=FesApplicationOpcodeButtons)continue;
   arguments.push_back(static_cast<std::uint16_t>(write.value&FesGpArgumentMask));
  }
  return arguments;
 };
 script.Reply();script.Info(3,0);
 assert(hardware.SetSessionDisplay(true,false).ok());
 auto writes=mmio.writes.size();script.Reply();
 assert(hardware.SetSessionDisplay(true,true).ok()&&hardware.menu_display().launcher_focus);
 auto arguments=button_arguments(writes);
 assert(arguments.size()==1&&arguments[0]==0);
 push_report(InputControl::a,1);
 assert(button_arguments(writes).size()==1); // A is held only for the launcher.

 assert(hardware.SetSessionDisplay(true,false).ok()&&!hardware.menu_display().launcher_focus);
 script.Reply();push_report(InputControl::b,1);
 arguments=button_arguments(writes);
 assert(arguments.size()==2&&arguments[0]==0&&arguments[1]==0x20);
 push_report(InputControl::a,0);
 arguments=button_arguments(writes);
 assert(arguments.size()==2&&arguments[1]==0x20);
 // NativeHardware joins the worker on teardown and sends its final neutral.
 script.Reply();
}

void TestApplicationSessionDisplaySuppressesOppositeDirections()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"fes.simple-game","fes.application");
 for(const char* id:{"fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane"})
  manifest+="\n[[interfaces]]\nid = \""+std::string(id)+"\"\nmajor = 1\nminor = 0\nrequired = true\n";
 package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());
 mister_test::FakeInputDevice device;RetainingNativeInput input(device,clock);
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 const InputDeviceIdentity identity={"test",0,0,0,0};
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 fpga.boot_hps_ddr_layout=true;
 std::unique_ptr<mister::AdmittedCorePackage> admitted;
 assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 MenuGpScript script{&mmio};script.session=true;
 script.Identity(FesApplicationCapabilityVideoFixed720p60|FesApplicationCapabilityGamepad|
  FesApplicationCapabilityMemoryHpsDdr|FesApplicationCapabilityVideoSessionDisplay);
 script.Info(8,0);script.Reply(); // configure
 script.Reply(); // input neutralization
 script.Reply(); // execution release
 script.Info(9,0); // disabled, configured, drained
 auto loaded=hardware.LoadCore(std::move(admitted),17);
 if(!loaded.error.ok())fprintf(stderr,"opposite-direction session activation: %s\n",loaded.error.message.c_str());
 assert(loaded.error.ok()&&hardware.menu_display().session&&!hardware.menu_display().available);
 assert(device.WaitUntilReading());

 std::size_t input_reads=0;
 auto push_report=[&](InputControl control,std::int32_t value) {
  device.Push({control,value});
  device.Push({InputControl::synchronize,0});
  device.Push({InputControl::horizontal,0});
  input_reads+=3;
  assert(device.WaitForReads(input_reads));
  // The worker's next blocking read proves Apply finished this report.
  assert(device.WaitUntilReading());
 };
 const auto button_arguments=[&](std::size_t begin) {
  std::vector<std::uint16_t> arguments;
  for(std::size_t i=begin;i<mmio.writes.size();++i) {
   const auto& write=mmio.writes[i];
   if(write.offset!=kSpiGpoAddress||!(write.value&FesGpRequestMask)||
    ((write.value&FesGpOpcodeMask)>>24)!=FesApplicationOpcodeButtons)continue;
   arguments.push_back(static_cast<std::uint16_t>(write.value&FesGpArgumentMask));
  }
  return arguments;
 };
 script.Reply();script.Info(3,0);
 assert(hardware.SetSessionDisplay(true,false).ok());
 const auto writes=mmio.writes.size();script.Reply();
 assert(hardware.SetSessionDisplay(true,true).ok()&&hardware.menu_display().launcher_focus);
 auto arguments=button_arguments(writes);
 assert(arguments.size()==1&&arguments[0]==0);

 push_report(InputControl::left,1);
 push_report(InputControl::right,1);
 assert(button_arguments(writes).size()==1); // Opposite held directions stay muted.
 assert(hardware.SetSessionDisplay(true,false).ok()&&!hardware.menu_display().launcher_focus);
 script.Reply(); // Used by a leaked write on the failing implementation, or the fresh press below.
 push_report(InputControl::right,0);
 arguments=button_arguments(writes);
 assert(arguments.size()==1&&arguments[0]==0); // Releasing one side cannot restore the other.
 push_report(InputControl::left,0);
 assert(button_arguments(writes).size()==1);
 push_report(InputControl::left,1);
 arguments=button_arguments(writes);
 assert(arguments.size()==2&&arguments[1]==FesGpButtonLeft);
 script.Reply(); // NativeHardware joins the worker on teardown and sends its final neutral.
}

// A session package built before the shared plane (ZX81 1.5.0) declares no
// display plane, so inspection and admission refuse it before programming.
// A package that declares the plane but whose bitstream still reports the
// idle XRGB format fails closed after programming, so the runtime returns to idle.
void TestSessionDisplayRejectsPlaneWithoutBlend()
{
 using namespace mister::native;using namespace mister::native::generated;
 auto session_package=[](TempDirectory* package,bool plane,OpenedCorePackage* opened) {
  auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
  ReplaceAll(&manifest,"fes.simple-game","fes.simple-computer");ReplaceAll(&manifest,"fes.gamepad","fes.keyboard");
  for(const char* id:{"fes.media.blob","fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane"})
   if(plane||std::string(id)!=kDisplayPlaneInterfaceID)
    manifest+="\n[[interfaces]]\nid = \""+std::string(id)+"\"\nmajor = 1\nminor = 0\nrequired = true\n";
  package->File("manifest.toml",manifest);package->File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
  assert(OpenCorePackage(package->path,"",opened).ok());
 };
 TempDirectory opaque,package;OpenedCorePackage opaque_opened,opened;
 session_package(&opaque,false,&opaque_opened);session_package(&package,true,&opened);
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 const InputDeviceIdentity identity={"test",0,0,0,0};
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 std::unique_ptr<mister::AdmittedCorePackage> admitted;
 mister::CorePackageInspection inspection;
 assert(hardware.InspectCorePackage(opaque.path,opaque_opened.package_id,&inspection).ok());
 assert(!inspection.compatible&&inspection.compatibility_error.code==mister::ErrorCode::unsupported_interface);
 const auto refused=hardware.AdmitCorePackage(opaque.path,opaque_opened.package_id,&admitted);
 assert(refused.code==mister::ErrorCode::unsupported_interface&&refused.phase=="compatibility");
 assert(!admitted&&fpga.calls==0);
 assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 MenuGpScript script{&mmio};auto words=FesGpIdentityWords();
 words[FesGpIdentityAbiTagIndex]=FesSimpleComputerAbiTag;
 words[FesGpIdentityCapabilitiesIndex]=775;
 for(auto word:words)script.Reply(word);
 script.Info(8,0);script.Reply(); // configure
 for(unsigned row=0;row<8;++row){script.Reply();}
 script.Reply(); // execution release
 script.Info(9,0); // drained, but pixel format 1
 const auto loaded=hardware.LoadCore(std::move(admitted),17);
 assert(loaded.error.code==mister::ErrorCode::io_failed&&loaded.error.phase=="menu");
 assert(loaded.error.message=="session display must blend premultiplied RGBA");
 assert(loaded.mutation_attempted&&fpga.calls==1&&!hardware.menu_display().session);
}

// Kit software packing publishes these records so an image can refuse a
// runtime that would reject its menu. The union covers both explicit board
// contracts. DE10 keeps its accepted older minors; DE25 requires scanout1.3.
void TestMenuInterfaceRecordsMatchMenuAdmission()
{
 using namespace mister::native;
 std::vector<CoreInterface> listed;
 for(const char* record=kMenuInterfaceRecords;*record!='\0';record+=std::strlen(record)+1){
  const std::string text(record);
  const auto equals=text.find('='),dot=text.rfind('.');
  assert(equals!=std::string::npos&&equals>0&&dot!=std::string::npos&&dot>equals+1&&dot+1<text.size());
  listed.push_back({text.substr(0,equals),static_cast<std::uint16_t>(std::stoul(text.substr(equals+1,dot-equals-1))),
   static_cast<std::uint16_t>(std::stoul(text.substr(dot+1))),true});
 }
 assert(!listed.empty());
 const auto all=listed;
 listed.erase(std::remove_if(listed.begin(),listed.end(),[](const CoreInterface& i){
  return i.id=="fes.fabric.de25-scanout";
 }),listed.end());
 CoreDescriptor menu;
 menu.format=2;menu.core.id="fes.menu";
 menu.target.platform="de10_nano";menu.target.device="5CSEBA6U23I7";menu.target.programming_profile="fes-gp-v1";
 menu.abi={generated::FesApplicationABIID,generated::FesApplicationABIMajor,generated::FesApplicationABIMinor};
 menu.interfaces=listed;
 assert(CheckMenu(menu).ok());
 for(std::size_t index=0;index<listed.size();++index){
  for(std::uint16_t minor=0;minor<listed[index].minor;++minor){
   auto older=menu;older.interfaces[index].minor=minor;
   assert(CheckMenu(older).ok());
  }
  auto newer=menu;++newer.interfaces[index].minor;
  assert(!CheckMenu(newer).ok());
 }
 // The list is complete: an application interface CheckMenu admits beside
 // the listed ones must itself be listed, or an image whose menu declares
 // it would hold back a runtime that accepts it.
 for(const char* id:{generated::FesApplicationInterfaceGamepadID,generated::FesApplicationInterfaceVideoFixed720p60ID,
  generated::FesApplicationInterfaceMediaBlobID,generated::FesApplicationInterfaceMediaBlobStreamID,
  generated::FesApplicationInterfaceAudioPcmS16Stereo48kID,generated::FesApplicationInterfaceGamepadPortsID,
  generated::FesApplicationInterfaceKeypadPortsID,
  generated::FesApplicationInterfaceMemoryHpsDdrID,generated::FesApplicationInterfaceVideoMenuDisplayID,
  generated::FesApplicationInterfaceVideoMenuBlitterID}){
  bool named=false;
  for(const auto& interface:listed)named=named||interface.id==id;
  if(named)continue;
  auto extra=menu;extra.interfaces.push_back({id,1,0,true});
  assert(!CheckMenu(extra).ok());
 }
 auto allocated=menu;
 allocated.target.platform="de25_nano";allocated.target.device="A5EB013BB23BE4SCS";
 allocated.target.programming_profile="de25-linux-menu-v1";
 allocated.build.id="0123456789abcdeffedcba9876543210";allocated.interfaces.clear();
 for(const auto& i:all)
  if(i.id=="fes.video.fixed-720p60"||i.id=="fes.video.menu-display"||i.id=="fes.fabric.de25-scanout")
   allocated.interfaces.push_back(i);
 assert(allocated.interfaces.size()==3&&CheckMenu(allocated,NativePlatform::de25_nano).ok());
 assert(!CheckMenu(allocated).ok());
 for(std::size_t i=0;i<allocated.interfaces.size();++i) {
  auto newer=allocated;++newer.interfaces[i].minor;
  assert(!CheckMenu(newer,NativePlatform::de25_nano).ok());
 }

}

void TestNativeMenuActivationAndCompletion()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 TempDirectory wrong;OpenedCorePackage nonmenu;PopulateHpsDdrApplication(&wrong,true,&nonmenu);
 assert(hardware.ConfigureMenuPackage(wrong.path,nonmenu.package_id).error.code==mister::ErrorCode::invalid_package);
 assert(hardware.ConfigureMenuPackage(package.path,std::string(64,'0')).error.code==mister::ErrorCode::invalid_package);
 fpga.boot_hps_ddr_layout=false;
 assert(hardware.ConfigureMenuPackage(package.path,opened.package_id).error.code==mister::ErrorCode::unsupported_interface);
 assert(fpga.calls==0&&operations.cleans==0&&mmio.writes.empty());fpga.boot_hps_ddr_layout=true;
 bool advertised=false;for(const auto& abi:hardware.capabilities().abis)for(const auto& interface:abi.interfaces)
  if(interface.id==FesApplicationInterfaceVideoMenuDisplayID)advertised=true;
 assert(advertised);
 MenuGpScript gp_script{&mmio};
 gp_script.BringUp();
 auto result=hardware.ConfigureMenuPackage(package.path,opened.package_id);
 if(!result.error.ok())fprintf(stderr,"menu activation: %s\n",result.error.message.c_str());
 assert(result.error.ok());assert(hardware.menu_display().available&&fpga.hps_ddr_calls==1);
 // The slots were filled black through a grant revoked before the client's,
 // so activation cleaned nothing and left no slot line cached.
 assert(operations.Granted()&&operations.cleans==0&&!hardware.menu_display().blitter);
 assert((operations.granted==std::vector<std::uint64_t>{8388608,8388608})&&operations.revokes==1);
 assert(operations.pixels[0]==0&&operations.pixels[3686400/4]==0xdeadbeef);
 // The first frame goes to slot 1; slot 0 is what scanout shows black.
 // Committing the displayed slot is refused before any GP traffic.
 std::uint8_t back=9;assert(hardware.MenuBackSlot(&back).ok()&&back==1);
 mister::MenuDisplayInfo displayed;const auto before_wrong=mmio.writes.size();
 assert(hardware.PresentMenuSlot(0,{},&displayed).code==mister::ErrorCode::invalid_request);
 assert(mmio.writes.size()==before_wrong&&hardware.menu_display().available);
 int shared=-1;assert(memory.Share(&shared).ok()&&shared==1102);
 gp_script.Present(0,0,0,true);
 assert(PresentBackSlot(hardware,&displayed).ok());
 // The client drew the slot; the runtime copied nothing and only wrote back
 // that slot's frame for the fabric before submitting it.
 assert(displayed.displayed_sequence==1&&displayed.underflows==0&&operations.cleans==1);
 assert(operations.cleaned[0].offset==4194304&&operations.cleaned[0].width==3686400&&
  operations.cleaned[0].height==1&&operations.cleaned[0].stride==5120);
 // Without a blitter, a list frame is refused before any GP traffic.
 mister::MenuDraw listed;listed.blit=true;listed.count=1;const auto before_list=mmio.writes.size();
 assert(hardware.PresentMenuSlot(0,listed,&displayed).code==mister::ErrorCode::invalid_request);
 assert(mmio.writes.size()==before_list&&hardware.menu_display().available);
 assert(hardware.MenuBackSlot(&back).ok()&&back==0);
 // Generic game launch must reject the menu before touching the running display.
 std::unique_ptr<mister::AdmittedCorePackage> admitted;assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 const auto programs=fpga.calls;assert(!hardware.LoadCore(std::move(admitted),1).error.ok());assert(fpga.calls==programs&&hardware.menu_display().available);
 // An uncertain live state does not copy. The package is kept so idle recovery
 // reactivates the menu instead of dropping straight to splash.
 gp_script.Info(7,1,0);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 assert(!operations.Granted());
 gp_script.QuiesceRunningMenu();gp_script.BringUp();
 assert(hardware.LoadIdle().error.ok());
 assert(hardware.menu_display().available&&hardware.menu_display().error.ok());
 assert(fpga.programmed.back()=="core.rbf");
 assert(operations.Granted());

}

void TestNativeMenuBlitterPresent(std::uint16_t declared_minor)
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-blitter\"\nmajor = 1\nminor = "+
  std::to_string(declared_minor)+"\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 fpga.boot_hps_ddr_layout=true;
 bool advertised=false;for(const auto& abi:hardware.capabilities().abis)for(const auto& interface:abi.interfaces)
  if(abi.id==FesApplicationABIID&&interface.id==FesApplicationInterfaceVideoMenuBlitterID&&
   interface.minor==FesApplicationInterfaceVideoMenuBlitterMinor)advertised=true;
 assert(advertised);
 MenuGpScript gp_script{&mmio};
 gp_script.BringUp(true,declared_minor>=kMenuBlitterMinimumMinor);
 auto result=hardware.ConfigureMenuPackage(package.path,opened.package_id);
 if(!result.error.ok())fprintf(stderr,"blitter menu activation: %s\n",result.error.message.c_str());
 const bool has_blitter=declared_minor>=kMenuBlitterMinimumMinor;
 assert(result.error.ok()&&hardware.menu_display().available&&hardware.menu_display().blitter==has_blitter);
 assert(hardware.menu_display().blitter_minor==(has_blitter?declared_minor:0));
 assert((operations.granted==std::vector<std::uint64_t>{8388608,has_blitter?83886080u:8388608u})&&
  operations.Granted()&&operations.cleans==0);
 {
  const std::int16_t sample[2]={123,123};
  assert(hardware.PlayMenuAudio(sample,1).code==mister::ErrorCode::unsupported_interface);
 }
 if(!has_blitter) {
  // Minor 0 remains a CPU-only menu grant. No peer can opt the shared window
  // into list-only commits, so CPU presentation remains available afterwards.
  mister::MenuDisplayInfo displayed;gp_script.Present(0,0,0);
  assert(PresentBackSlot(hardware,&displayed).ok()&&displayed.displayed_sequence==1);
  mister::MenuDraw list;list.blit=true;list.first=100;list.count=1;
  const auto before_rejected_list=mmio.writes.size();
  assert(hardware.PresentMenuSlot(0,list,&displayed).code==mister::ErrorCode::invalid_request);
  assert(mmio.writes.size()==before_rejected_list&&operations.cleans==1&&hardware.menu_display().available);
  gp_script.Present(1,1,0);
  assert(PresentBackSlot(hardware,&displayed).ok()&&displayed.displayed_sequence==2&&operations.cleans==2);
  return;
 }
 // The client's grant covers the slots, lists and heap, and names the
 // firmware's menu-blitter minor.
 assert(hardware.menu_display().blitter_minor==1);
 // Until its first list, a blitter grant takes CPU frames as tenfoot draws
 // them: the slot's frame is written back and submitted, and the blitter
 // never runs.
 mister::MenuDisplayInfo displayed;const auto before_cpu=mmio.writes.size();
 gp_script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&displayed.displayed_sequence==1);
 assert(BlitRequests(mmio,before_cpu).empty()&&!hardware.menu_display().blitted);
 assert(operations.cleans==1&&operations.cleaned[0].offset==4194304&&operations.cleaned[0].width==3686400&&
  operations.cleaned[0].height==1&&operations.cleaned[0].stride==5120);
 // The list and the uploads reach DDR, the blitter draws slot 0 from them,
 // and only once that run completes is the slot submitted.
 mister::MenuDraw draw;draw.blit=true;draw.first=100;draw.count=3;draw.uploaded={{16777216,8192},{83886076,4}};
 gp_script.Info(3,1,0);gp_script.BlitState(0,0);
 gp_script.Reply();gp_script.Reply();gp_script.Reply();
 // The run completes between the count and state reads: the first pair looks
 // like the old count with idle state, then the confirming sample sees it done.
 gp_script.BlitState(0,0);gp_script.BlitState(0,1);
 gp_script.Reply();gp_script.Reply();gp_script.Reply();gp_script.Info(3,2,0);
 const auto before_blit=mmio.writes.size();
 assert(hardware.PresentMenuSlot(0,draw,&displayed).ok()&&displayed.displayed_sequence==2);
 assert((BlitRequests(mmio,before_blit)==std::vector<std::pair<unsigned,unsigned>>{
  {4,0},{3,0},{0,100},{1,3},{2,0},{4,0},{3,0},{4,0},{3,0}}));
 assert(operations.cleans==4&&hardware.menu_display().blitted);
 assert(operations.cleaned[1].offset==8388608+100*32&&operations.cleaned[1].width==96&&operations.cleaned[1].height==1);
 assert(operations.cleaned[2].offset==16777216&&operations.cleaned[2].width==8192);
 assert(operations.cleaned[3].offset==83886076&&operations.cleaned[3].width==4);
 std::uint8_t back=9;assert(hardware.MenuBackSlot(&back).ok()&&back==1);
 // After a list only the blitter draws this grant's slots. A CPU frame is
 // refused before any GP traffic or write-back, and the menu keeps running.
 const auto before_refused=mmio.writes.size();
 assert(hardware.PresentMenuSlot(1,{},&displayed).code==mister::ErrorCode::invalid_request);
 assert(mmio.writes.size()==before_refused&&operations.cleans==4&&hardware.menu_display().available);
 // A fault is a failed present: the grant is revoked, the slot is never
 // submitted, and the package is kept for bounded reactivation.
 draw.uploaded.clear();
 gp_script.Info(3,2,0);gp_script.BlitState(0,1);
 gp_script.Reply();gp_script.Reply();gp_script.Reply();
 gp_script.BlitState(0x0302,1);
 const auto before_fault=mmio.writes.size();
 const auto faulted=hardware.PresentMenuSlot(1,draw,&displayed);
 assert(faulted.code==mister::ErrorCode::io_failed&&faulted.message=="menu blitter fault 3");
 for(std::size_t i=before_fault;i<mmio.writes.size();++i)
  if(mmio.writes[i].offset==kSpiGpoAddress)assert(((mmio.writes[i].value&FesGpOpcodeMask)>>24)!=FesApplicationOpcodeMenuSubmit);
 assert(!hardware.menu_display().available&&!operations.Granted()&&operations.cleans==5);
 // The reactivated menu's new grant takes CPU frames again.
 gp_script.QuiesceRunningMenu();gp_script.BringUp(true);
 assert(hardware.LoadIdle().error.ok()&&hardware.menu_display().available&&hardware.menu_display().blitter);
 assert(operations.Granted()&&operations.granted.back()==83886080&&!hardware.menu_display().blitted);
 gp_script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&displayed.displayed_sequence==1&&operations.cleans==6);
}

class UnitDe25CoreVideo final : public mister::native::CoreVideoBringup {
public:
	bool SupportsPlatform(mister::native::NativePlatform platform) const override
	{ return platform == mister::native::NativePlatform::de25_nano; }
	mister::native::VideoResult BringUpCustom(std::uint64_t, bool) override { return {}; }
	mister::native::VideoQuiesceResult Quiesce(std::uint64_t) override { return {}; }
};

void TestDe25MenuDevelopmentCoreLoad()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	TempDirectory package;
	OpenedCorePackage opened;
	PopulateHpsDdrApplication(&package, false, &opened);
	std::string manifest=ReadText(package.path+"/manifest.toml");
	ReplaceAll(&manifest,"fes.pong","fes.menu");
	ReplaceAll(&manifest,"de10_nano","de25_nano");
	ReplaceAll(&manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
	ReplaceAll(&manifest,"fes-gp-v1","de25-linux-menu-v1");
	manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest+="\n[[interfaces]]\nid = \"fes.fabric.de25-scanout\"\nmajor = 1\nminor = 3\nrequired = true\n";
	{std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
	assert(OpenCorePackage(package.path,"",&opened).ok());
	std::vector<std::string> events;
	RecordingOpener opener(events);RecordingFpga fpga(events);
	mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
	MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
	UnitDe25CoreVideo game_video;
	RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
	FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
	const InputDeviceIdentity identity={"test",0,0,0,0};
	TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
	NativeHardware hardware(opener,fpga,idle_video,game_video,input,identity,clock,log,
		idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory,
		nullptr,NativePlatform::de25_nano,nullptr,&driver);
	fpga.boot_hps_ddr_layout=true;
	MenuGpScript script{&mmio};script.BringUp(false,true,514);
	std::unique_ptr<mister::AdmittedCorePackage> admitted;
	const auto admission=hardware.AdmitCorePackage(package.path,opened.package_id,&admitted);
	if(!admission.ok())fprintf(stderr,"DE25 MENU development admission: %s\n",admission.message.c_str());
	assert(admission.ok());
	const auto loaded=hardware.LoadCore(std::move(admitted),1);
	if(!loaded.error.ok())fprintf(stderr,"DE25 MENU development load: %s\n",loaded.error.message.c_str());
	assert(loaded.error.ok());
	assert(fpga.calls==1&&hardware.menu_display().available);
}

// A confirmed present proves one frame reached scanout. These tests cover
// the periodic re-read that notices when it stops, and the bounded
// reactivation it is allowed to spend.
void TestIdleDisplayHealthDetectsLostScanoutWithinBudget()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 MenuGpScript script{&mmio};script.BringUp();
 assert(hardware.ConfigureMenuPackage(package.path,opened.package_id).error.ok());
 mister::MenuDisplayInfo displayed;
 script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&hardware.menu_display().displayed_sequence==1);
 const auto links=[&]{
  std::size_t count=0;for(const auto& event:events)if(event=="video.link.ready")++count;return count;
 };
 // A present never reads the transmitter, and the health check is the only
 // thing that does. The scripted GP exchanges would desync on an extra read.
 const auto present_links=links();
 script.Present(1,0,0);assert(PresentBackSlot(hardware,&displayed).ok());
 assert(links()==present_links&&hardware.menu_display().displayed_sequence==2);
 assert(!hardware.menu_display().live.read);

 // Programming the menu starts the settle window: the pixel PLL and the
 // sink's detected mode need frames to come back, so no read happens at the
 // activation moment however many status requests arrive.
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(!hardware.IdleDisplayHealthDue()&&!hardware.menu_display().live.read);
 assert(links()==present_links);

 // A healthy re-read records what the display and the ADV7513 report.
 clock.now_+=kMenuHealthIntervalMs;
 assert(hardware.IdleDisplayHealthDue());
 script.Info(3,2);
 assert(hardware.CheckIdleDisplayHealth().ok());
 const auto healthy=hardware.menu_display().live;
 assert(healthy.read&&healthy.link&&healthy.enabled&&!healthy.faulted&&!healthy.quiesced);
 assert(healthy.displayed_sequence==2&&healthy.pll_lock&&healthy.rx_sense&&healthy.hot_plug);
 assert(healthy.vic==4&&hardware.menu_display().available);
 assert(links()==present_links+1);
 // Paced: a second call inside the interval reads nothing at all.
 const auto writes=mmio.writes.size();
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(mmio.writes.size()==writes&&links()==present_links+1);

 const auto reactivate=[&]{
  script.QuiesceRunningMenu();script.BringUp();
  assert(hardware.LoadIdle().error.ok());
  assert(hardware.menu_display().available&&fpga.programmed.back()=="core.rbf");
 };
 // A latched pixel-PLL fault gates video off until the core is reprogrammed.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(19,2);
 const auto faulted=hardware.CheckIdleDisplayHealth();
 assert(!faulted.ok()&&faulted.message=="menu scanout reports a fault");
 assert(!hardware.menu_display().available&&!operations.Granted());
 assert(hardware.menu_display().error.message=="menu scanout reports a fault");
 reactivate();

 // A disabled scanout is the same invisible loss, and spends the last of
 // the budget.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(1,0);
 const auto disabled=hardware.CheckIdleDisplayHealth();
 assert(!disabled.ok()&&disabled.message=="menu scanout is disabled");
 reactivate();

 // Budget exhausted: the loss is reported once and nothing is reprogrammed.
 clock.now_+=kMenuHealthIntervalMs;
 const auto programs=fpga.calls;
 script.Info(3,9);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().available&&fpga.calls==programs&&operations.Granted());
 bool budget_logged=false;
 for(const auto& record:log.records())
  if(record.operation=="menu_display_health"&&record.phase=="budget")budget_logged=true;
 assert(budget_logged);
 // It stays reported once: the second refusal does not log again.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,9);
 assert(hardware.CheckIdleDisplayHealth().ok());
 std::size_t budget_records=0;
 for(const auto& record:log.records())
  if(record.operation=="menu_display_health"&&record.phase=="budget")++budget_records;
 assert(budget_records==1);

 // Once the window passes the budget is whole again, and a scanout showing
 // another sequence than the committed frame is a loss like any other.
 clock.now_+=kMenuReactivationWindowMs;
 script.Info(3,9);
 const auto stale=hardware.CheckIdleDisplayHealth();
 assert(!stale.ok()&&stale.message=="menu scanout no longer shows the committed frame");
 reactivate();

 // An unreadable transmitter is not evidence of anything: it degrades to a
 // failed sample and never reactivates on its own. Keep the last measured
 // sample because an incomplete read cannot establish that the display is
 // healthy.
 clock.now_+=kMenuHealthIntervalMs;
 i2c.detail_read_error={mister::ErrorCode::io_failed,"scripted ADV read failure"};
 const auto before_adv=fpga.calls;
 const auto before_adv_live=hardware.menu_display().live;
 script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.read==before_adv_live.read);
 assert(hardware.menu_display().live.link==before_adv_live.link);
 assert(hardware.menu_display().live.displayed_sequence==before_adv_live.displayed_sequence);
 assert(hardware.menu_display().available&&fpga.calls==before_adv);
 // Repeated failures stay quiet rather than storming the reactivation path.
 for(unsigned i=0;i<4;++i) {
  clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
  assert(hardware.CheckIdleDisplayHealth().ok());
 }
 assert(fpga.calls==before_adv&&hardware.menu_display().available);
 i2c.detail_read_error={};

 // A sink that stopped reporting Rx sense, or a mode that is no longer
 // 720p60, is the same lost picture. These three signals settle over
 // several frames, so one reading is not enough: a second, consecutive
 // reading of the same loss is what reprograms.
 clock.now_+=kMenuHealthIntervalMs;
 i2c.pll_status=0x02;
 script.Info(3,0);
 const auto settling=fpga.calls;
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(fpga.calls==settling&&hardware.menu_display().available);
 assert(!hardware.menu_display().live.pll_lock);
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,0);
 const auto unlocked=hardware.CheckIdleDisplayHealth();
 assert(!unlocked.ok()&&unlocked.message=="menu pixel PLL is unlocked");
 i2c.pll_status=0x12;
 reactivate();
 // A fresh window, so this loss is judged on its own evidence.
 clock.now_+=kMenuReactivationWindowMs;
 i2c.vic_status=0x04;
 script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,0);
 const auto mode=hardware.CheckIdleDisplayHealth();
 assert(!mode.ok()&&mode.message=="menu HDMI mode is not 720p60");
 // That reactivation cannot clear a sink that reports this mode for this
 // picture. Reporting the same reason again latches it: the idle Home is
 // not reprogrammed twice every ten minutes for the rest of the uptime.
 reactivate();
 const auto latched=fpga.calls;
 // An ADV7513 read failure leaves the link state unknown. It must not take
 // the healthy path and clear the same-loss reactivation latch.
 clock.now_+=kMenuHealthIntervalMs;
 i2c.detail_read_error={mister::ErrorCode::io_failed,"scripted ADV read failure"};
 const auto before_unknown=hardware.menu_display().live;
 script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.link==before_unknown.link);
 assert(hardware.menu_display().live.recovery_abandoned==before_unknown.recovery_abandoned);
 assert(fpga.calls==latched&&hardware.menu_display().available);
 i2c.detail_read_error={};
 // The persistent mode loss remains the same reason. A read failure between
 // its confirming samples must not allow another reactivation.
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(fpga.calls==latched);
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.recovery_abandoned&&fpga.calls==latched);
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(fpga.calls==latched&&hardware.menu_display().available);
 std::size_t latch_records=0;
 for(const auto& record:log.records())
  if(record.operation=="menu_display_health"&&record.phase=="latched")++latch_records;
 assert(latch_records==1);
 // Even a whole new budget window does not reopen a latched reason.
 clock.now_+=kMenuReactivationWindowMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(fpga.calls==latched);
 // A healthy read clears the latch, so a loss that genuinely returns later
 // is treated as new evidence again.
 i2c.vic_status=0x10;
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 i2c.vic_status=0x04;
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 clock.now_+=kMenuHealthIntervalMs;script.Info(3,0);
 const auto again=hardware.CheckIdleDisplayHealth();
 assert(!again.ok()&&again.message=="menu HDMI mode is not 720p60");
 assert(!hardware.menu_display().available&&!operations.Granted());
 i2c.vic_status=0x10;
}

// Both give-ups -- a latched reason and a spent budget -- leave the display
// exactly as it is, so status is the only place a client can learn that the
// runtime has stopped recovering. Without that the launcher reads an
// unhealthy sample it is still expected to act on and presents a whole frame
// every probe, spending from the present path the budget this policy kept.
void TestIdleDisplayHealthPublishesWhenItStopsRecovering()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 MenuGpScript script{&mmio};script.BringUp();
 assert(hardware.ConfigureMenuPackage(package.path,opened.package_id).error.ok());
 mister::MenuDisplayInfo displayed;
 script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&hardware.menu_display().displayed_sequence==1);
 const auto reactivate=[&]{
  script.QuiesceRunningMenu();script.BringUp();
  assert(hardware.LoadIdle().error.ok()&&hardware.menu_display().available);
 };

 // A healthy display has given nothing up.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,1);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.read&&!hardware.menu_display().live.recovery_abandoned);

 // The first confirmed loss is reactivated, so the runtime is still trying
 // and the launcher's own present is still the right answer.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(1,0);
 const auto disabled=hardware.CheckIdleDisplayHealth();
 assert(!disabled.ok()&&disabled.message=="menu scanout is disabled");
 assert(!hardware.menu_display().live.recovery_abandoned);
 reactivate();

 // The same reason, after the reactivation that was meant to clear it, is
 // latched. Nothing is reprogrammed, and status says why.
 clock.now_+=kMenuHealthIntervalMs;
 const auto latched=fpga.calls;
 script.Info(1,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.recovery_abandoned&&fpga.calls==latched);
 assert(hardware.menu_display().available);
 // Every later sample of that latched loss keeps saying it.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(1,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.recovery_abandoned&&fpga.calls==latched);

 // A check that cannot read the registers at all measures nothing and so
 // replaces nothing: the latch is still in force, and the sample that named
 // it stays on the wire. Dropping the live member here would leave the
 // client with no live reads, its own cached sequence unchanged, and every
 // reason to call the display healthy and present into the loss again.
 clock.now_+=kMenuHealthIntervalMs;
 script.toggle=!script.toggle;PushFesGpResponse(&mmio,script.toggle,0,true);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.read&&hardware.menu_display().live.recovery_abandoned);
 assert(fpga.calls==latched&&hardware.menu_display().available);

 // A healthy read clears the latch, and the flag goes with it.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(!hardware.menu_display().live.recovery_abandoned);

 // A second reason inside the same window spends the last reactivation.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,9);
 const auto stale=hardware.CheckIdleDisplayHealth();
 assert(!stale.ok()&&stale.message=="menu scanout no longer shows the committed frame");
 assert(!hardware.menu_display().live.recovery_abandoned);
 reactivate();

 // With the budget spent, a new reason is left exactly as it is -- and that
 // give-up is published too, not only written to the kit log.
 clock.now_+=kMenuHealthIntervalMs;
 const auto spent=fpga.calls;
 script.Info(1,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.recovery_abandoned&&fpga.calls==spent);
 bool budget_logged=false;
 for(const auto& record:log.records())
  if(record.operation=="menu_display_health"&&record.phase=="budget")budget_logged=true;
 assert(budget_logged&&hardware.menu_display().available);

 // And a display that comes back is a healthy sample like any other.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,0);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(!hardware.menu_display().live.recovery_abandoned);
}

// Whether scanout still shows the committed frame is a comparison of two
// numbers read in the same breath, so the runtime makes it and publishes the
// answer. A client cannot: the sample it holds was taken up to a second ago
// and its own present has moved the committed frame since, so comparing them
// calls every ordinary present a loss and sends a whole frame to "recover"
// from it, which moves the sequence again. A present therefore drops the
// verdict to unknown rather than leaving a stale one to speak for a frame it
// never saw.
void TestIdleDisplayHealthPublishesTheCommittedFrameVerdict()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 MenuGpScript script{&mmio};script.BringUp();
 assert(hardware.ConfigureMenuPackage(package.path,opened.package_id).error.ok());
 mister::MenuDisplayInfo displayed;

 // Nothing has been measured yet, so there is no verdict to publish.
 assert(hardware.menu_display().live.scanout_frame==mister::MenuScanoutFrame::unknown);
 script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&hardware.menu_display().displayed_sequence==1);

 // A check that finds scanout on the committed frame says so.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,1);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.scanout_frame==mister::MenuScanoutFrame::matching);
 assert(hardware.menu_display().live.displayed_sequence==1);

 // The next present commits a new frame. The sample is now one behind the
 // committed sequence -- which is exactly the pair a client would have
 // subtracted -- so the verdict goes with it rather than reading as a loss.
 // Only the verdict: the sample itself stays on the wire.
 script.Present(1,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&hardware.menu_display().displayed_sequence==2);
 const auto stale=hardware.menu_display().live;
 assert(stale.scanout_frame==mister::MenuScanoutFrame::unknown);
 assert(stale.read&&stale.enabled&&stale.displayed_sequence==1);
 // A present never reads a register for this, so the pacing is untouched and
 // the verdict stays unknown until the next check is due.
 assert(!hardware.IdleDisplayHealthDue());
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.scanout_frame==mister::MenuScanoutFrame::unknown);

 // The next check re-establishes it against the frame that is now committed.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,2);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.scanout_frame==mister::MenuScanoutFrame::matching);

 // And a genuine loss is still a loss: the verdict says mismatched and the
 // bounded recovery runs for it exactly as before.
 clock.now_+=kMenuHealthIntervalMs;
 const auto before=fpga.calls;
 script.Info(3,9);
 const auto lost=hardware.CheckIdleDisplayHealth();
 assert(!lost.ok()&&lost.message=="menu scanout no longer shows the committed frame");
 assert(hardware.menu_display().live.scanout_frame==mister::MenuScanoutFrame::mismatched);
 assert(!hardware.menu_display().available&&fpga.calls==before);
}

// The verdict is the comparison of the two sequence numbers, not a report of
// which reason won the loss chain. A quiesced plane is tested before the
// sequence, so deriving the verdict from the chain published "scanout is
// showing the committed frame" next to a sample saying the plane is down --
// false in the kit log and false to anything reading the member.
void TestIdleDisplayHealthVerdictFollowsTheSequenceNotTheLossReason()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 MenuGpScript script{&mmio};script.BringUp();
 assert(hardware.ConfigureMenuPackage(package.path,opened.package_id).error.ok());
 mister::MenuDisplayInfo displayed;
 script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&hardware.menu_display().displayed_sequence==1);

 // Configured and enabled, but quiesced, and showing a frame that is not the
 // committed one. Quiesced wins the chain and drives the recovery; the
 // verdict still reports what the two sequence numbers said.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(FesApplicationMenuStateConfigured|FesApplicationMenuStateEnabled|
  FesApplicationMenuStateQuiesced,9);
 const auto lost=hardware.CheckIdleDisplayHealth();
 assert(!lost.ok()&&lost.message=="menu scanout is quiesced");
 const auto live=hardware.menu_display().live;
 assert(live.quiesced&&live.displayed_sequence==9);
 assert(live.scanout_frame==mister::MenuScanoutFrame::mismatched);
}

// An unreadable display is never recovered from -- a failed bus call is no
// evidence of a lost scanout -- but the policy says it is logged. A reset
// baseline is all-zero, so the first unreadable sample matched it exactly and
// was logged neither then nor on any identical tick after it.
void TestIdleDisplayHealthLogsTheFirstUnreadableSample()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 MenuGpScript script{&mmio};script.BringUp();
 assert(hardware.ConfigureMenuPackage(package.path,opened.package_id).error.ok());
 mister::MenuDisplayInfo displayed;
 script.Present(0,0,0);
 assert(PresentBackSlot(hardware,&displayed).ok()&&hardware.menu_display().displayed_sequence==1);
 const auto scanouts=[&]{
  std::vector<std::string> lines;
  for(const auto& record:log.records())
   if(record.operation=="menu_display_health"&&record.phase=="scanout")
    lines.push_back(record.error.message);
  return lines;
 };
 assert(scanouts().empty());

 // The display rejects the read. Nothing is reprogrammed -- a failed bus
 // call is no evidence of a lost scanout -- and the sample is named once.
 const auto reject=[&]{script.toggle=!script.toggle;PushFesGpResponse(&mmio,script.toggle,0,true);};
 clock.now_+=kMenuHealthIntervalMs;
 const auto programs=fpga.calls;
 reject();
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(fpga.calls==programs&&hardware.menu_display().available&&operations.Granted());
 assert(!hardware.menu_display().live.read);
 assert(scanouts().size()==1u&&scanouts().back().find("read=0")!=std::string::npos);

 // Every later unreadable tick says exactly what the first one said, and
 // repeating it once a second is the noise this policy avoids.
 clock.now_+=kMenuHealthIntervalMs;
 reject();
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(scanouts().size()==1u&&fpga.calls==programs);

 // Reading again is a transition, and transitions are what the log records.
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,1);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(hardware.menu_display().live.read&&hardware.menu_display().available);
 assert(scanouts().size()==2u&&scanouts().back().find("read=1")!=std::string::npos);
 clock.now_+=kMenuHealthIntervalMs;
 script.Info(3,1);
 assert(hardware.CheckIdleDisplayHealth().ok());
 assert(scanouts().size()==2u);
}

void TestMenuUnderflowPolicyReactivatesThenSplashes()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;OpenedCorePackage opened;PopulateHpsDdrApplication(&package,true,&opened);
 std::string manifest=ReadText(package.path+"/manifest.toml");ReplaceAll(&manifest,"fes.pong","fes.menu");
 manifest+="\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
 {std::ofstream output(package.path+"/manifest.toml",std::ios::trunc);output<<manifest;assert(output.good());}
 assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver display(gp,clock);MenuOperations operations;MenuWindow memory(operations);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 const InputDeviceIdentity identity={"test",0,0,0,0};
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&memory);
 MenuGpScript script{&mmio};script.BringUp();
 auto configured=hardware.ConfigureMenuPackage(package.path,opened.package_id);
 if(!configured.error.ok())fprintf(stderr,"menu underflow setup: %s\n",configured.error.message.c_str());
 assert(configured.error.ok());
 mister::MenuDisplayInfo displayed;
 auto show=[&](std::uint32_t sequence,std::uint32_t baseline,std::uint32_t final_underflows){
  script.Present(sequence,baseline,final_underflows);
  return PresentBackSlot(hardware,&displayed);
 };
 auto reactivate=[&]{
  script.QuiesceRunningMenu();script.BringUp();
  const auto idle_result=hardware.LoadIdle();
  if(!idle_result.error.ok())fprintf(stderr,"menu reactivation: %s\n",idle_result.error.message.c_str());
  assert(idle_result.error.ok());
  assert(hardware.menu_display().available&&hardware.menu_display().error.ok());
  assert(fpga.programmed.back()=="core.rbf");
 };
 assert(show(0,0,100).ok());
 assert(displayed.underflows==100&&hardware.menu_display().underflows==100&&hardware.menu_display().available);
 assert(show(1,5000,5000).ok());
 assert(displayed.underflows==0);
 assert(show(2,0,kMenuUnderflowPresentCap).ok());
 assert(displayed.underflows==kMenuUnderflowPresentCap);
 assert(show(3,kMenuUnderflowPresentCap,kMenuUnderflowPresentCap).ok());
 assert(displayed.underflows==0);
 std::uint32_t sequence=4,baseline=10;
 for(unsigned i=0;i+1<kMenuUnderflowSustainPresents;++i,++sequence,++baseline){
  assert(show(sequence,baseline,baseline+1).ok());
  assert(displayed.underflows==1);
 }
 script.Present(sequence,baseline,baseline+1);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 assert(!hardware.menu_display().available);
 assert(hardware.menu_display().error.message=="menu underflow persisted across presents");
 reactivate();
 script.Present(0,0,kMenuUnderflowPresentCap+1);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 assert(hardware.menu_display().error.message=="menu underflow exceeded the per-present cap");
 reactivate();
 clock.now_+=kMenuReactivationWindowMs;
 script.Present(0,0,kMenuUnderflowPresentCap+1);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 reactivate();
 script.Present(0,0,kMenuUnderflowPresentCap+1);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 reactivate();
 script.Present(0,0,kMenuUnderflowPresentCap+1);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 assert(!hardware.menu_display().available);
 assert(hardware.menu_display().error.message=="menu underflow exceeded the per-present cap");
 const auto programs=fpga.calls;
 assert(hardware.LoadIdle().error.ok());
 assert(!hardware.menu_display().available);
 assert(hardware.menu_display().error.message=="menu underflow exceeded the per-present cap");
 assert(fpga.programmed.back()=="idle.rbf"&&fpga.calls==programs+1);
 assert(!operations.Granted());
 // Revoked: no client can be handed the window until it is granted again.
 int shared=-1;assert(!memory.Share(&shared).ok()&&shared==-1);
 script.toggle=false;script.BringUp();
 configured=hardware.ConfigureMenuPackage(package.path,opened.package_id);
 if(!configured.error.ok())fprintf(stderr,"menu reconfigure: %s\n",configured.error.message.c_str());
 assert(configured.error.ok()&&hardware.menu_display().available&&operations.Granted());
 script.Present(0,0,kMenuUnderflowPresentCap+1);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 reactivate();
 // A counter stuck at 0xffffffff is not a clean present: both samples
 // saturated used to subtract to a zero delta and reset the streak.
 script.Present(0,0xffffffffu,0xffffffffu);
 assert(!PresentBackSlot(hardware,&displayed).ok());
 assert(!hardware.menu_display().available);
 assert(hardware.menu_display().error.message=="menu underflow exceeded the per-present cap");
}

void TestHpsDdrPortsReleaseAfterIdentityBeforeExecution()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	enum class Core { undeclared, matching, missing_cell };
	for (const Core core : {Core::undeclared, Core::matching, Core::missing_cell}) {
		const bool declared = core != Core::undeclared;
		TempDirectory temporary;
		TempDirectory package;
		OpenedCorePackage opened;
		PopulateHpsDdrApplication(&package, declared, &opened);
		std::vector<std::string> events;
		RecordingOpener opener(events);
		mister_test::FakeMmio mmio;
		FixedClock clock(100);
		LinuxFpgaManager fpga(mmio, clock, temporary.File("boot-hps-ddr", "latched\n"));
		RecordingI2c i2c(events);
		RecordingVideo idle_video(events);
		LedgerLog log(events);
		FixedVideoBringup game_video(i2c, clock, log, Menu720p60Recipe());
		RecordingInput input(events, clock);
		const InputDeviceIdentity identity = {
			"FogCast Virtual Gamepad", 0x0006, 0x0000, 0x0001, 0x0001};
		FesGp transport(mmio, clock);
		FesGpCoreDriver driver(transport);
		NativeHardware hardware(opener, fpga, idle_video, game_video, input, identity,
			clock, log, temporary.File("idle.rbf", "idle"), {30000, 10000, 10000},
			&driver, {"/tmp"});
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(hardware.AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
		ScriptFpgaProgramming(&mmio);
		SetHpsDdrMirrors(&mmio, core == Core::matching);
		auto words = FesGpIdentityWords();
		words[FesGpIdentityAbiTagIndex] = FesApplicationAbiTag;
		words[FesGpIdentityCapabilitiesIndex] = static_cast<std::uint16_t>(
			FesApplicationCapabilityVideoFixed720p60 |
			(declared ? FesApplicationCapabilityMemoryHpsDdr : 0u));
		ScriptFesGpIdentity(&mmio, words);
		PushFesGpResponse(&mmio, true, 0); // execution release
		const mister::HardwareResult loaded = hardware.LoadCore(std::move(admitted), 1);

		// Programming holds the ports in reset and releases only the bridge
		// reset and L3 remap; identity follows directly.
		std::vector<std::uint32_t> port_resets;
		std::size_t remap = mmio.writes.size();
		for (std::size_t index = 0; index < mmio.writes.size(); ++index) {
			const auto& write = mmio.writes[index];
			if (write.offset == kSdrFpgaPortResetAddress) port_resets.push_back(write.value);
			if (write.offset == kL3RemapAddress && write.value == kL3RemapFpgaEnabled)
				remap = index;
		}
		assert(remap < mmio.writes.size());
		assert(mmio.writes[remap - 1].offset == kBridgeResetAddress);
		assert(mmio.writes[remap - 1].value == kBridgesReleased);
		const std::size_t identity_end = remap + 1 + FesGpIdentityWordCount * 2;
		assert(mmio.writes.size() >= identity_end);
		for (std::size_t index = remap + 1; index < identity_end; ++index)
			assert(mmio.writes[index].offset == kFpgaGpoAddress);
		std::size_t mirror_reads = 0;
		for (const std::uint32_t read : mmio.reads)
			if (read == kSdrCportWidthAddress) ++mirror_reads;
		assert(mirror_reads == (declared ? 1u : 0u));
		if (core == Core::missing_cell) {
			assert(loaded.error.code == mister::ErrorCode::core_mismatch);
			assert(loaded.error.phase == "identity");
			assert(loaded.error.message ==
				"HPS DDR CPORTWIDTH mismatch: observed=0xfff expected=0x16");
			assert(loaded.mutation_attempted);
			// Neither the ports nor execution leave reset.
			assert(port_resets == std::vector<std::uint32_t>({kSdrFpgaPortsDisabled}));
			assert(mmio.writes.size() == identity_end);
			continue;
		}
		if (!loaded.error.ok()) fprintf(stderr, "HPS DDR activation: %s\n",
			loaded.error.message.c_str());
		assert(loaded.error.ok());
		std::size_t release = identity_end;
		if (core == Core::matching) {
			assert(mmio.writes[release].offset == kSdrFpgaPortResetAddress);
			assert(mmio.writes[release].value == kSdrFpgaPortsEnabled);
			++release;
			assert(port_resets == std::vector<std::uint32_t>({
				kSdrFpgaPortsDisabled, kSdrFpgaPortsEnabled}));
		} else {
			assert(port_resets == std::vector<std::uint32_t>({kSdrFpgaPortsDisabled}));
		}
		// The execution-release request is the only exchange after the ports.
		assert(mmio.writes.size() == release + 2);
		const std::uint32_t command = mmio.writes.back().value;
		assert(mmio.writes.back().offset == kFpgaGpoAddress);
		assert((command & FesGpOpcodeMask) ==
			FesGpOpcodeGameplay * (FesGpOpcodeMask & (~FesGpOpcodeMask + 1u)));
		assert((command & FesGpArgumentMask) == FesGpGameplayRelease);
	}
}

// A card whose U-Boot core did not latch the layout (an old splash kept by
// a network update) neither advertises nor admits fes.memory.hps-ddr.
void TestHpsDdrNeedsTheBootLayout()
{
	using namespace mister::native;
	for (const bool latched : {true, false}) {
		TempDirectory temporary;
		TempDirectory declaring;
		TempDirectory plain;
		OpenedCorePackage declared;
		OpenedCorePackage undeclared;
		PopulateHpsDdrApplication(&declaring, true, &declared);
		PopulateHpsDdrApplication(&plain, false, &undeclared);
		std::vector<std::string> events;
		RecordingOpener opener(events);
		mister_test::FakeMmio mmio;
		FixedClock clock(100);
		LinuxFpgaManager fpga(mmio, clock,
			temporary.File("boot-hps-ddr", latched ? "latched\n" : "absent\n"));
		RecordingI2c i2c(events);
		RecordingVideo idle_video(events);
		LedgerLog log(events);
		FixedVideoBringup game_video(i2c, clock, log, Menu720p60Recipe());
		RecordingInput input(events, clock);
		const InputDeviceIdentity identity = {
			"FogCast Virtual Gamepad", 0x0006, 0x0000, 0x0001, 0x0001};
		FesGp transport(mmio, clock);
		FesGpCoreDriver driver(transport);
		NativeHardware hardware(opener, fpga, idle_video, game_video, input, identity,
			clock, log, temporary.File("idle.rbf", "idle"), {30000, 10000, 10000},
			&driver, {"/tmp"});

		bool advertised = false;
		for (const auto& abi : hardware.capabilities().abis)
			for (const auto& interface : abi.interfaces)
				if (interface.id == "fes.memory.hps-ddr") advertised = true;
		assert(advertised == latched);

		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		const mister::Error admission =
			hardware.AdmitCorePackage(declaring.path, declared.package_id, &admitted);
		mister::CorePackageInspection inspection;
		assert(hardware.InspectCorePackage(declaring.path, declared.package_id,
			&inspection).ok());
		if (latched) {
			assert(admission.ok());
			assert(inspection.compatible);
		} else {
			assert(admission.code == mister::ErrorCode::unsupported_interface);
			assert(!inspection.compatible);
			assert(inspection.compatibility_error.code == mister::ErrorCode::unsupported_interface);
		}
		// Cores that do not declare the interface are unaffected.
		std::unique_ptr<mister::AdmittedCorePackage> other;
		assert(hardware.AdmitCorePackage(plain.path, undeclared.package_id, &other).ok());
		// The verdict came from the record, not the bus.
		assert(mmio.reads.empty());
	}
}


// The DE25's fes.memory.hps-ddr is the kernel owner's per-session window,
// not a boot layout: a load opens it for the package's build in place of the
// DE10 port release, and Stop releases it once the driver holds the machine,
// before the next core is programmed. An owner that offers no window refuses
// the interface; a window that cannot be released keeps the configuration.
class WindowOwner final : public mister::native::De25WindowOperations {
public:
	WindowOwner(std::vector<std::string>& events, const std::string& build) : events_(events)
	{
		assert(mister::native::De25BuildWords(build, &grant.build_id).ok());
		grant.generation = 3;
		grant.version = mister::native::generated::FesDe25HpsWindowVersion;
		grant.span = mister::native::generated::FesDe25HpsWindowSpan;
		grant.status = mister::native::generated::FesDe25HpsWindowStatusGranted |
			mister::native::generated::FesDe25HpsWindowStatusHeld |
			mister::native::generated::FesDe25HpsWindowStatusDrained;
	}
	bool Available() override { return available; }
	mister::Error Allocate(int* window) override { events_.push_back("window.allocate"); *window = 40; return {}; }
	mister::Error Info(int, mister::native::De25WindowGrant* out) override { *out = grant; return info_error; }
	mister::Error Grant(int, std::uint64_t, std::uint64_t, int*) override { return {mister::ErrorCode::io_failed, "unused"}; }
	mister::Error Map(int, std::size_t, void**) override { return {mister::ErrorCode::io_failed, "unused"}; }
	void Unmap(void*, std::size_t) override {}
	mister::Error Revoke(int) override { return {}; }
	mister::Error Release(int) override { events_.push_back("window.release"); return release; }
	void Close(int) override {}
	mister::native::De25WindowGrant grant;
	bool available = true;
	mister::Error info_error, release;
private:
	std::vector<std::string>& events_;
};

// Records the menu window's revoke, the owner's REAP, among the driver's events.
struct RevokeRecordingMemory final : mister::native::MenuMemory {
	explicit RevokeRecordingMemory(std::vector<std::string>& e) : events(e) {}
	mister::Error Activate(bool, bool) override { return {}; }
	mister::Error Revoke() override { events.push_back("menu.revoke"); return {}; }
	mister::Error Share(int*) const override { return {}; }
	mister::Error Clean(std::uint8_t, const std::vector<mister::MenuRect>&) const override { return {}; }
	mister::Error CleanBlit(std::uint32_t, std::uint32_t, const std::vector<mister::MenuSpan>&) const override { return {}; }
	std::vector<std::string>& events;
};

void TestDe25WindowIsGrantedPerSession()
{
	using namespace mister::native::generated;
	enum class Trial { offered, not_offered, release_fails, replaced, poisoned_replaced, quiesce_fails, quiesce_and_release_fail };
	for (const Trial trial : {Trial::offered, Trial::not_offered, Trial::release_fails, Trial::replaced, Trial::poisoned_replaced,
			Trial::quiesce_fails, Trial::quiesce_and_release_fail}) {
		std::vector<std::string> driver_events;
		RecordingDriver gp(driver_events);
		RevokeRecordingMemory menu(driver_events);
		IntegratedFixture fixture(&gp, mister::native::SplashIdle(), &menu);
		// No boot layout: only the window can admit the interface.
		fixture.native.fpga.boot_hps_ddr_layout = false;
		TempDirectory package;
		mister::native::OpenedCorePackage opened;
		PopulateHpsDdrApplication(&package, true, &opened);
		WindowOwner owner(driver_events, opened.descriptor.build.id);
		owner.available = trial != Trial::not_offered;
		if (trial == Trial::release_fails || trial == Trial::quiesce_and_release_fail)
			owner.release = {mister::ErrorCode::busy, "ports not drained"};
		mister::native::De25HpsWindow window(owner);
		fixture.native.hardware.SetHpsWindow(&window);
		fixture.Start();
		const mister::Error error = fixture.runtime.LoadCore(package.path, opened.package_id);
		if (trial == Trial::not_offered) {
			assert(error.code == mister::ErrorCode::unsupported_interface);
			assert(Count(driver_events, "window.allocate") == 0);
			continue;
		}
		if (!error.ok()) fprintf(stderr, "window load: %s\n", error.message.c_str());
		assert(error.ok());
		// Programmed with the window block declared, opened after identity,
		// before execution; never the DE10 port path.
		assert(fixture.native.fpga.window_calls == 1);
		assert(fixture.native.fpga.hps_ddr_calls == 0);
		assert(Find(driver_events, "driver.identify") < Find(driver_events, "window.allocate"));
		assert(Find(driver_events, "window.allocate") < Find(driver_events, "driver.start"));
		assert(window.Ready());
		const int programs = fixture.native.fpga.calls;
		if (trial == Trial::poisoned_replaced) {
			owner.info_error = {mister::ErrorCode::io_failed, "window observation failed"};
			assert(window.Check().code == mister::ErrorCode::io_failed);
			assert(window.IsOpen() && !window.Ready());
			assert(window.Blocking().code == mister::ErrorCode::unsupported_interface);
			owner.info_error = {};
		}
		if (trial == Trial::replaced || trial == Trial::poisoned_replaced) {
			// Replacing the core quiesces it, then releases, then programs.
			TempDirectory plain;
			mister::native::OpenedCorePackage other;
			PopulateHpsDdrApplication(&plain, false, &other);
			int programs_at_release = -1;
			fixture.native.fpga.on_program = [&] {
				if (programs_at_release < 0 && Count(driver_events, "window.release") == 1)
					programs_at_release = fixture.native.fpga.calls;
			};
			const std::size_t before = driver_events.size();
			assert(fixture.runtime.LoadCore(plain.path, other.package_id).ok());
			assert(Find(driver_events, "driver.quiesce") < Find(driver_events, "window.release"));
			// The owner's REAP revokes the window first and answers EAGAIN while a
			// guest port runs: the machine is quiesced and the window released
			// before the replacement's menu revoke.
			const std::size_t release_at = Find(driver_events, "window.release");
			for (std::size_t at = before; at < release_at; ++at) assert(driver_events[at] != "menu.revoke");
			assert(std::find(driver_events.begin() + release_at, driver_events.end(), "menu.revoke") != driver_events.end());
			assert(programs_at_release == programs + 1 && !window.IsOpen() && !window.Ready());
			continue;
		}
		if (trial == Trial::quiesce_fails || trial == Trial::quiesce_and_release_fail) {
			// The driver's quiesce fails after mutating, so the window is never
			// released there and the core is forgotten. The next replacement
			// finds no driver, but the window is still open: the owner must
			// release it (only while drained) before anything is programmed.
			gp.quiesce_result = {{mister::ErrorCode::io_failed, "quiesce lost"}, true, ""};
			TempDirectory plain;
			mister::native::OpenedCorePackage other;
			PopulateHpsDdrApplication(&plain, false, &other);
			const auto load_plain = [&] {
				std::unique_ptr<mister::AdmittedCorePackage> admitted;
				assert(fixture.native.hardware.AdmitCorePackage(plain.path, other.package_id, &admitted).ok());
				return fixture.native.hardware.LoadCore(std::move(admitted), 0).error;
			};
			assert(!load_plain().ok());
			assert(Count(driver_events, "window.release") == 0 && window.Ready());
			assert(fixture.native.fpga.calls == programs);
			int releases_at_program = -1;
			fixture.native.fpga.on_program = [&] {
				if (releases_at_program < 0) releases_at_program = static_cast<int>(Count(driver_events, "window.release"));
			};
			const std::size_t quiesces = Count(driver_events, "driver.quiesce");
			const mister::Error loaded = load_plain();
			// No driver was left to quiesce.
			assert(Count(driver_events, "driver.quiesce") == quiesces);
			assert(Count(driver_events, "window.release") == 1 && !window.Ready());
			if (trial == Trial::quiesce_fails) {
				assert(loaded.ok() && releases_at_program == 1);
			} else {
				// A release the owner refuses poisons the window: nothing is
				// programmed, now or by the idle image.
				assert(!loaded.ok() && fixture.native.fpga.calls == programs);
				assert(!fixture.native.hardware.LoadIdle().error.ok());
				assert(fixture.native.fpga.calls == programs);
			}
			continue;
		}
		const mister::Error stopped = fixture.runtime.Stop();
		assert(Find(driver_events, "driver.quiesce") < Find(driver_events, "window.release"));
		if (trial == Trial::release_fails) {
			// The machine keeps its configuration: nothing else is programmed.
			assert(!stopped.ok());
			assert(fixture.native.fpga.calls == programs);
			assert(!window.Ready());
			// The unreleased window stays poisoned: no later Stop or load may
			// program over it either.
			TempDirectory plain;
			mister::native::OpenedCorePackage other;
			PopulateHpsDdrApplication(&plain, false, &other);
			assert(!fixture.runtime.Stop().ok());
			assert(!fixture.runtime.LoadCore(plain.path, other.package_id).ok());
			// The hardware refuses on its own, not only through the runtime's
			// latched failure: it has forgotten the core, so no driver is left
			// to quiesce, and the poisoned window must still refuse.
			std::unique_ptr<mister::AdmittedCorePackage> admitted;
			assert(fixture.native.hardware.AdmitCorePackage(plain.path, other.package_id, &admitted).ok());
			assert(!fixture.native.hardware.LoadCore(std::move(admitted), 0).error.ok());
			assert(!fixture.native.hardware.LoadIdle().error.ok());
			assert(fixture.native.fpga.calls == programs);
			continue;
		}
		assert(stopped.ok());
		assert(!window.Ready());
		assert(fixture.native.fpga.calls == programs + 1);
	}
}

void TestHpsDdrReleaseFailureRecoversBeforeExecution()
{
	struct Case {
		bool declared;
		mister::Error failure;
		const char* phase;
	};
	const Case cases[] = {
		{false, {}, ""},
		{true, {}, ""},
		{true, {mister::ErrorCode::core_mismatch,
			"HPS DDR PORTCFG mismatch: observed=0x1 expected=0x0", "",
			"PORTCFG=0x0", "PORTCFG=0x1"}, "identity"},
		{true, {mister::ErrorCode::program_failed,
			"HPS DDR CPORTRDWR read failed: injected"}, "programming"},
	};
	for (const Case& item : cases) {
		std::vector<std::string> driver_events;
		RecordingDriver gp(driver_events);
		IntegratedFixture fixture(&gp);
		fixture.Start();
		TempDirectory package;
		mister::native::OpenedCorePackage opened;
		PopulateHpsDdrApplication(&package, item.declared, &opened);
		RecordingFpga& fpga = fixture.native.fpga;
		fpga.hps_ddr_result = item.failure;
		fpga.on_hps_ddr = [&] {
			assert(driver_events == std::vector<std::string>({
				"driver.begin", "driver.identify"}));
		};
		gp.on_start = [&] { assert(fpga.hps_ddr_calls == (item.declared ? 1 : 0)); };
		const mister::Error error = fixture.runtime.LoadCore(package.path, opened.package_id);
		assert(fpga.hps_ddr_calls == (item.declared ? 1 : 0));
		const mister::Status status = fixture.runtime.status();
		if (item.failure.ok()) {
			assert(error.ok());
			assert(status.state == mister::State::running_development);
			if (item.declared)
				assert(fpga.hps_ddr_deadlines == std::vector<std::uint64_t>({10100}));
			bool active = false;
			for (const auto& contract : status.capabilities.active_interfaces)
				if (contract.id == "fes.memory.hps-ddr") active = true;
			assert(active == item.declared);
			assert(fixture.runtime.Stop().ok());
			continue;
		}
		assert(error.code == item.failure.code && error.phase == item.phase);
		assert(error.message == item.failure.message);
		assert(error.expected == item.failure.expected);
		assert(error.observed == item.failure.observed);
		assert(Count(driver_events, "driver.start") == 0);
		// The one defined-idle recovery holds the identified core and reprograms.
		assert(Count(driver_events, "driver.quiesce") == 1);
		assert(fpga.calls == 3);
		assert(status.state == mister::State::idle);
		assert(status.error.code == item.failure.code && status.error.phase == item.phase);
	}
}

void TestCompositionProgramsRetainedLinkedArtifactAndRechecksBeforeMutation()
{
	for (const bool mutate : {false, true}) {
		std::vector<std::string> driver_events;
		RecordingDriver driver(driver_events);
		Fixture fixture(&driver);
		TempDirectory package, expansion, composition;
		std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
		ReplaceAll(&manifest, "fes.simple-game", "fes.simple-computer");
		ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard");
		manifest += "\n[[interfaces]]\nid = \"fes.expansion.zx81-bus\"\nmajor = 1\nminor = 0\nrequired = false\n";
		manifest += "\n[[interfaces]]\nid = \"fes.media.blob\"\nmajor = 1\nminor = 0\nrequired = true\n";
		package.File("manifest.toml", manifest);
		package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
		mister::native::OpenedCorePackage base;
		assert(mister::native::OpenCorePackage(package.path, "", &base).ok());
		auto hash = [](const std::string& value) {
			mister::native::Sha256 h; h.Update(value.data(), value.size());
			return mister::native::Sha256Hex(h.Final());
		};
		const std::string cart(40408, 'c'), linked(40408, 'l');
		expansion.File("cart.rbf", cart);
		manifest = "{\"cart_sha256\":\"" + hash(cart) + "\",\"cart_size\":40408,\"device\":\"5CSEBA6U23I7\",\"format\":1,"
			"\"map\":\"fes.zx81-bus.socket/1\",\"recipe_sha256\":\"" + std::string(64,'c') + "\",\"revision\":\"" + std::string(40,'d') +
			"\",\"shell_build_id\":\"" + base.descriptor.build.id + "\",\"shell_package_id\":\"" + base.package_id +
			"\",\"shell_sha256\":\"" + base.descriptor.payload.sha256 + "\",\"slot\":\"fes.expansion.zx81-bus\",\"slot_major\":1,\"slot_minor\":0}";
		expansion.File("manifest.json", manifest);
		mister::CoreCompositionRequest request;
		request.expansion_path = expansion.path;
		request.payload_path = composition.File("linked.rbf", linked);
		auto& info = request.composition;
		info.package_id = base.package_id;
		info.shell_sha256 = base.descriptor.payload.sha256;
		info.expansion_id = hash(std::string("fes-expansion-v1\0",17) + manifest);
		info.payload_sha256 = hash(linked); info.payload_size = linked.size();
		info.id = hash(std::string("fes-composition-v1\0",19) + info.package_id + std::string(1,'\0') + info.expansion_id + std::string(1,'\0') + info.payload_sha256);
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		const auto admission = fixture.hardware.AdmitCoreComposition(package.path, base.package_id, request, &admitted);
		if (!admission.ok()) fprintf(stderr, "composition admission: %s\n", admission.message.c_str());
		assert(admission.ok());
		fixture.events.clear();
		if (mutate) {
			const int fd = open(request.payload_path.c_str(), O_WRONLY);
			assert(fd >= 0 && pwrite(fd, "x", 1, 0) == 1); assert(close(fd) == 0);
		} else {
			assert(rename(request.payload_path.c_str(), (composition.path + "/retained.rbf").c_str()) == 0);
			composition.files.back() = composition.path + "/retained.rbf";
			composition.File("linked.rbf", std::string(40408, 'x'));
		}
		const auto result = fixture.hardware.LoadCore(std::move(admitted), 1);
		if (mutate) {
			assert(result.error.code == mister::ErrorCode::invalid_package);
			assert(!result.mutation_attempted);
			assert(fixture.events.empty() && driver_events.empty());
		} else {
			assert(result.error.ok());
			assert(fixture.fpga.programmed == std::vector<std::string>{"linked.rbf"});
			assert(fixture.fpga.programmed_first_bytes == std::vector<char>{'l'});
		}
	}
}

// A video part travels with the shell's linked firmware: the programmed
// bitstream is the one that carries both.
void TestFirmwareLinkedVideoPartsLoad()
{
	std::vector<std::string> driver_events;
	RecordingDriver driver(driver_events);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	auto hash = [](const std::string& value) {
		mister::native::Sha256 h; h.Update(value.data(), value.size());
		return mister::native::Sha256Hex(h.Final());
	};
	TempDirectory package, part, composition;
	const std::string map = "{}\n";
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "format = 2", "format = 3");
	ReplaceAll(&manifest, "fes.simple-game", "fes.computer");
	ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard.hid");
	ReplaceAll(&manifest, "fes.pong", "fes.atari-st");
	for (const char* id : {"fes.expansion.atari-st-bus", "fes.fabric.video.raster-rgb888"})
		manifest += "\n[[interfaces]]\nid = \"" + std::string(id) + "\"\nmajor = 1\nminor = 0\nrequired = false\n";
	manifest += "\n[rom]\nid = \"atari-st-firmware\"\nrole = \"firmware\"\nsource_size = 196608\n"
		"file = \"rom-map.json\"\nsize = 3\nsha256 = \"" + hash(map) + "\"\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	package.File("rom-map.json", map);
	mister::native::OpenedCorePackage base;
	assert(mister::native::OpenCorePackage(package.path, "", &base).ok());

	const std::string cart(40408, 'c'), linked(40408, 'l'), programmed(40408, 'p');
	part.File("cart.rbf", cart);
	manifest = "{\"cart_sha256\":\"" + hash(cart) + "\",\"cart_size\":40408,\"device\":\"5CSEBA6U23I7\",\"format\":1,"
		"\"map\":\"fes.atari-st-video.socket/1\",\"recipe_sha256\":\"" + std::string(64, 'c') + "\",\"revision\":\"" + std::string(40, 'd') +
		"\",\"shell_build_id\":\"" + base.descriptor.build.id + "\",\"shell_package_id\":\"" + base.package_id +
		"\",\"shell_sha256\":\"" + base.descriptor.payload.sha256 + "\",\"slot\":\"fes.fabric.video.raster-rgb888\",\"slot_major\":1,\"slot_minor\":0}";
	part.File("manifest.json", manifest);
	mister::CoreCompositionRequest request;
	request.parts = {{"video", part.path}};
	request.payload_path = composition.File("linked.rbf", linked);
	auto& info = request.composition;
	info.package_id = base.package_id;
	info.shell_sha256 = base.descriptor.payload.sha256;
	info.payload_sha256 = hash(linked);
	info.payload_size = linked.size();
	info.layout = "fes.atari-st-video.parts/1";
	info.parts = {{"video", hash(std::string("fes-expansion-v1\0", 17) + manifest)}};
	info.id = hash("fes-parts-composition-v1" + std::string(1, '\0') + info.package_id +
		std::string(1, '\0') + info.layout + std::string(1, '\0') + "video:" +
		info.parts[0].part_id + std::string(1, '\0') + info.payload_sha256);
	const std::string programmed_path = composition.File("programmed.rbf", programmed);
	mister::CoreROMLink link;
	link.rom_id = base.descriptor.rom.id;
	link.map_sha256 = base.descriptor.rom.sha256;
	link.source_sha256 = std::string(64, 'a');
	link.source_size = base.descriptor.rom.source_size;
	link.programmed_sha256 = hash(programmed);
	link.programmed_size = programmed.size();

	const auto programs = fixture.native.fpga.calls;
	// Parts without their firmware, and saved-game loads with parts, never program.
	assert(fixture.runtime.LoadComposedCore(package.path, base.package_id, request).code ==
		mister::ErrorCode::unsupported_abi);
	assert(fixture.runtime.LoadROMComposedCore(package.path, base.package_id, request, programmed_path, link,
		nullptr, "/tmp/data", "atari-st-desktop").code == mister::ErrorCode::invalid_request);
	assert(fixture.native.fpga.calls == programs && driver_events.empty());
	const auto loaded = fixture.runtime.LoadROMComposedCore(package.path, base.package_id, request, programmed_path, link);
	if (!loaded.ok()) fprintf(stderr, "video parts load: %s\n", loaded.message.c_str());
	assert(loaded.ok());
	const auto status = fixture.runtime.status();
	assert(status.active_package.package_id == base.package_id && status.active_package.composition.id == info.id);
	assert(status.active_package.composition.parts[0].part_id == info.parts[0].part_id);
	assert(status.active_package.rom_link.source_sha256 == link.source_sha256);
	assert(status.core_data.mode == "volatile" && status.core_data.core_id == "fes.atari-st");
	assert(fixture.native.fpga.programmed.back() == "programmed.rbf");
	assert(fixture.runtime.Stop().ok());
}

void TestActivationRechecksRetainedPayloadIdentityBeforeMutation()
{
	std::vector<std::string> gp_events;
	RecordingDriver gp_driver(gp_events);
	Fixture fixture(&gp_driver);
	TempDirectory package;
	PopulateFesGpPackage(&package);
	const std::string id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	std::unique_ptr<mister::AdmittedCorePackage> admitted;
	assert(fixture.hardware.AdmitCorePackage(package.path, id, &admitted).ok());
	const int payload = open((package.path + "/core.rbf").c_str(), O_WRONLY);
	assert(payload >= 0);
	const char replacement[] = "changed-data";
	static_assert(sizeof(replacement) - 1 == 12, "fixture payload size");
	assert(write(payload, replacement, sizeof(replacement) - 1) == 12);
	assert(close(payload) == 0);
	const mister::HardwareResult result =
		fixture.hardware.LoadCore(std::move(admitted), 1);
	assert(result.error.code == mister::ErrorCode::invalid_package);
	assert(result.error.phase == "admission");
	assert(!result.mutation_attempted);
	assert(fixture.fpga.programmed.empty() && gp_events.empty());
}

std::string PersistentPackage(TempDirectory* package, const std::string& suffix = "")
{
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	manifest +=
		"\n[[interfaces]]\nid = \"fes.persistence.words\"\nmajor = 1\nminor = 0\nrequired = "
		"true\n[[interfaces]]\nid = \"fes.pong.progress\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest += suffix;
	package->File("manifest.toml", manifest);
	package->File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package->path, "", &opened).ok());
	return opened.package_id;
}
void TestProductionFactoryForwardsCoreDataWithoutHardwareMutation()
{
	const char* development_root = "/tmp/fogcast-development";
	const char* package_root = "/tmp/fogcast-development/core-packages";
	const bool created_development = mkdir(development_root, 0700) == 0;
	assert(created_development || errno == EEXIST);
	const bool created_packages = mkdir(package_root, 0700) == 0;
	assert(created_packages || errno == EEXIST);
	bool inspected = false, prepared = false, refreshed = false, updated = false;
	{
		TempDirectory package(package_root), data;
		const std::string id = PersistentPackage(&package);
		mister_test::CaptureLog log;
		std::unique_ptr<mister::Hardware> hardware;
		assert(CreateKnownProductionHardware(log, &hardware).ok());
		// Creation and data operations are lazy with respect to all physical devices.
		// Do not call Start/LoadIdle/LoadCore: this exercises only production admission/storage.
		mister::CoreData observed;
		auto result = hardware->InspectCoreData(package.path, id, data.path, "", &observed);
		inspected = result.ok() && observed.package_id == id && observed.mode == "persistent" &&
					observed.revision == "absent" && observed.paddle_speed == 1 &&
					observed.best_rally == 0;
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(hardware->AdmitCorePackage(package.path, id, &admitted).ok());
		result = hardware->PrepareCoreData(admitted.get(), data.path, "", &observed);
		prepared = result.ok() && observed.package_id == id && observed.revision == "absent";
		std::unique_ptr<mister::native::CoreDataFile> file;
		assert(mister::native::CoreDataFile::Open(data.path, "fes.pong", &file).ok());
		mister::CoreData saved;
		saved.core_id = "fes.pong";
		saved.layout = {"fes.pong.progress", 1, 0};
		saved.paddle_speed = 2;
		saved.best_rally = 17;
		assert(file->Persist(saved, "absent", &saved).ok());
		observed = {};
		result = hardware->RefreshCoreData(admitted.get(), &observed);
		refreshed = result.ok() && observed.package_id == id &&
					observed.revision == saved.revision && observed.paddle_speed == 2 &&
					observed.best_rally == 17;
		result =
			hardware->UpdateCoreSettings(package.path, id, data.path, "", saved.revision, PaddleSpeed(0), &observed);
		mister::CoreData reread;
		assert(file->Read(&reread).ok());
		updated = result.ok() && observed.package_id == id && observed.revision != saved.revision &&
				  observed.revision == reread.revision && reread.paddle_speed == 0 &&
				  reread.best_rally == 17;
		const std::string directory =
			data.path + "/" + mister::native::CoreDataNamespace("fes.pong");
		hardware.reset();
		admitted.reset();
		file.reset();
		assert(unlink((directory + "/record.bin").c_str()) == 0);
		assert(rmdir(directory.c_str()) == 0);
	}
	if (created_packages)
		assert(rmdir(package_root) == 0 || errno == ENOTEMPTY);
	if (created_development)
		assert(rmdir(development_root) == 0 || errno == ENOTEMPTY);
	assert(inspected && prepared && refreshed && updated);
}

void TestProductionFactoryForwardsProgrammedBitstreamWithoutHardwareMutation()
{
	const char* development_root = "/tmp/fogcast-development";
	const char* package_root = "/tmp/fogcast-development/core-packages";
	const bool created_development = mkdir(development_root, 0700) == 0;
	assert(created_development || errno == EEXIST);
	const bool created_packages = mkdir(package_root, 0700) == 0;
	assert(created_packages || errno == EEXIST);
	bool rejected = false;
	bool attached = false;
	{
		TempDirectory package(package_root), bits;
		const std::string id = PersistentPackage(&package);
		const std::string bytes = "rom-init-bitstream";
		const std::string bitstream = bits.File("programmed.rbf", bytes);
		mister::native::Sha256 hash;
		hash.Update(bytes.data(), bytes.size());
		const std::string digest = mister::native::Sha256Hex(hash.Final());
		mister_test::CaptureLog log;
		std::unique_ptr<mister::Hardware> hardware;
		assert(CreateKnownProductionHardware(log, &hardware).ok());
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(hardware->AdmitCorePackage(package.path, id, &admitted).ok());
		const auto mismatch = hardware->AttachProgrammedBitstream(
			admitted.get(), bitstream, std::string(64, 'a'));
		rejected = mismatch.code == mister::ErrorCode::invalid_request &&
				   mismatch.phase == "admission" &&
				   mismatch.message == "programmed bitstream does not match its receipt";
		const auto match =
			hardware->AttachProgrammedBitstream(admitted.get(), bitstream, digest);
		attached = match.ok();
		hardware.reset();
		admitted.reset();
	}
	if (created_packages)
		assert(rmdir(package_root) == 0 || errno == ENOTEMPTY);
	if (created_development)
		assert(rmdir(development_root) == 0 || errno == ENOTEMPTY);
	assert(rejected && attached);
}

std::string Pc386Manifest()
{
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.pong", "fes.pc386");
	ReplaceAll(&manifest, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0",
		"id = \"fes.computer\"\nmajor = 1\nminor = 1");
	ReplaceAll(&manifest, "id = \"fes.gamepad\"", "id = \"fes.keyboard.hid\"");
	for (const auto* id : {"fes.audio.pcm-s16-stereo-48k", "fes.mouse.relative",
		"fes.persistence.words", "fes.pc386.machine", "fes.rtc.wall-clock"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id +
			"\"\nmajor = 1\nminor = 0\nrequired = true\n";
	return manifest;
}

// A pc386 library launch restores its game's machine record and seeds the
// clock while held; Stop captures the record; each game has its own.
void TestPc386LibraryRecordAndWallClock()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mon = 9;
	fixture.native.clock.local.tm_mday = 28;
	fixture.native.clock.local.tm_hour = 14;
	fixture.native.clock.local.tm_min = 5;
	fixture.native.clock.local.tm_sec = 37;
	fixture.native.clock.local.tm_wday = 3;
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, data;
	package.File("manifest.toml", Pc386Manifest());
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const std::string id = opened.package_id;
	// The record is per game: a pc386 package needs a game, Pong never takes one.
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path).code ==
		mister::ErrorCode::invalid_request);
	mister::CoreData inspected;
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "ultima-vi", &inspected).ok());
	assert(inspected.revision == "absent" && inspected.words == Pc386MachineDefaults() &&
		inspected.mode == "persistent" && inspected.game_id == "ultima-vi");
	mister::CoreSettingsUpdate settings;
	settings.pc386 = true;
	settings.machine.preset = 1;
	settings.machine.sb_base = 0x240;
	settings.machine.sb_irq = 5;
	settings.machine.gameport = 2;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "ultima-vi", "absent",
		PaddleSpeed(1), &inspected).code == mister::ErrorCode::invalid_request);
	auto invalid = settings;
	invalid.machine.sb_irq = 9;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "ultima-vi", "absent",
		invalid, &inspected).code == mister::ErrorCode::invalid_request);
	auto invalid_gameport = settings;
	invalid_gameport.machine.gameport = 3;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "ultima-vi", "absent",
		invalid_gameport, &inspected).code == mister::ErrorCode::invalid_request);
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "ultima-vi", "absent",
		settings, &inspected).ok());
	assert(inspected.words[0] == 1 && inspected.words[4] == 0x240 && inspected.words[5] == 5 &&
		inspected.words[7] == 2);

	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-vi").ok());
	assert(!endpoint.held && fixture.runtime.status().core_data.mode == "persistent");
	assert(endpoint.machine_words == inspected.words);
	assert(endpoint.clock == std::vector<unsigned>({2026, 10, 28, 14, 5, 37, 4}));
	// Restore and the clock both precede release.
	std::size_t commit = 0, clock_word = 0, release = 0;
	for (std::size_t at = 0; at < endpoint.requests.size(); ++at) {
		const auto& r = endpoint.requests[at];
		if (r.opcode == FesComputerOpcodeDataControl && r.argument == FesComputerDataCommit) commit = at;
		if (r.opcode == FesComputerOpcodeWallClock && r.index == 3) clock_word = at;
		if (r.opcode == FesComputerOpcodeExecution && r.argument == FesComputerExecutionRelease) release = at;
	}
	assert(commit && commit < release && clock_word < release && clock_word);
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "ultima-vi",
		inspected.revision, settings, &inspected).code == mister::ErrorCode::busy);
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "", "absent",
		settings, &inspected).code == mister::ErrorCode::invalid_request);
	endpoint.GuestCmosWrite(0x40, 0x5a);
	assert(fixture.runtime.Stop().ok());
	mister::CoreData saved;
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "ultima-vi", &saved).ok());
	assert(saved.words[8 + 0x20] == 0x5a && saved.words[0] == 1 && saved.revision != inspected.revision);
	auto changed_settings = settings;
	changed_settings.machine.preset = 2;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "ultima-vi",
		saved.revision, changed_settings, &inspected).ok());
	assert(inspected.words[0] == 2 && inspected.words[8 + 0x20] == 0x5a);
	// A Stop whose record cannot be published resumes the core, and the
	// package stays persistent through its record although it has no disk.
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-vi").ok());
	const std::string first_record = data.path + "/games/" + GameDataNamespace("fes.pc386", "ultima-vi");
	assert(chmod(first_record.c_str(), 0500) == 0);
	assert(fixture.runtime.Stop().code == mister::ErrorCode::save_failed);
	assert(fixture.runtime.status().state == mister::State::running_development &&
		fixture.runtime.status().core_data.mode == "persistent");
	assert(chmod(first_record.c_str(), 0700) == 0);
	assert(fixture.runtime.Stop().ok());
	// A diskless 1.1 input fault still snapshots the durable machine record.
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-vii").ok());
	assert(fixture.runtime.status().core_data.mode == "persistent" && fixture.runtime.status().capabilities.media_units.empty());
	endpoint.GuestCmosWrite(0x40, 0x6b);
	const auto fault_generation = fixture.runtime.status().generation;
	bool input_failed = false;
	endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
		if (request.opcode == FesComputerOpcodeKeyboardHid && !input_failed) {
			input_failed = true;
			return true;
		}
		return false;
	};
	assert(!fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, id, fault_generation, mister::KeyboardHidRows{}).ok());
	if (!WaitForState(fixture.runtime, mister::State::idle)) {
		const auto failed = fixture.runtime.status();
		std::fprintf(stderr, "pc386 input fault state=%u error=%s phase=%s\n",
			static_cast<unsigned>(failed.state), failed.error.message.c_str(), failed.error.phase.c_str());
		assert(false);
	}
	endpoint.fail_after_request = {};
	assert(input_failed);
	mister::CoreData fault_saved;
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "ultima-vii", &fault_saved).ok());
	assert(fault_saved.words[8 + 0x20] == 0x6b && fault_saved.revision != "absent");
	// Another game of the same package starts from the defaults.
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "ultima-vii", &inspected).ok());
	assert(inspected.revision == fault_saved.revision && inspected.words[8 + 0x20] == 0x6b);
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "ultima-viii", &inspected).ok());
	assert(inspected.revision == "absent" && inspected.words == Pc386MachineDefaults());
	const std::string games = data.path + "/games/";
	// An unsynced kit clock (1970 plus uptime) starts a game with no record at
	// the floor, and a game whose record holds a later time from that time.
	const std::tm synced = fixture.native.clock.local;
	fixture.native.clock.local = {};
	fixture.native.clock.local.tm_year = 70;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_min = 3;
	fixture.native.clock.local.tm_wday = 4;
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-viii").ok());
	assert(endpoint.clock == std::vector<unsigned>({2026, 1, 1, 12, 0, 0, 5}));
	// The guest left 2026-11-04 21:45:30 in BCD, 24-hour form, century 20.
	for (const auto& cmos : std::vector<std::pair<unsigned, std::uint8_t>>{{0x00, 0x30}, {0x02, 0x45},
		{0x04, 0x21}, {0x07, 0x04}, {0x08, 0x11}, {0x09, 0x26}, {0x0b, 0x02}, {0x32, 0x20}})
		endpoint.GuestCmosWrite(cmos.first, cmos.second);
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-viii").ok());
	assert(endpoint.clock == std::vector<unsigned>({2026, 11, 4, 21, 45, 30, 4}));
	// The same bytes in binary, 12-hour form: 9 PM.
	for (const auto& cmos : std::vector<std::pair<unsigned, std::uint8_t>>{{0x00, 30}, {0x02, 45},
		{0x04, 0x89}, {0x07, 4}, {0x08, 11}, {0x09, 26}, {0x0b, 0x04}})
		endpoint.GuestCmosWrite(cmos.first, cmos.second);
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-viii").ok());
	assert(endpoint.clock == std::vector<unsigned>({2026, 11, 4, 21, 45, 30, 4}));
	// A record time before the floor is no better than the floor.
	endpoint.GuestCmosWrite(0x09, 80);
	endpoint.GuestCmosWrite(0x32, 0x19);
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-viii").ok());
	assert(endpoint.clock == std::vector<unsigned>({2026, 1, 1, 12, 0, 0, 5}));
	// A synced kit clock always wins over the record.
	assert(fixture.runtime.Stop().ok());
	fixture.native.clock.local = synced;
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-viii").ok());
	assert(endpoint.clock == std::vector<unsigned>({2026, 10, 28, 14, 5, 37, 4}));
	assert(fixture.runtime.Stop().ok());
	// Without fes.memory.hps-ddr there is no guest memory window to clear.
	assert(fixture.native.disk_operations.guest_grants.empty());
	assert(unlink((games + GameDataNamespace("fes.pc386", "ultima-viii") + "/record.bin").c_str()) == 0);
	fixture.native.clock.has_local = false;
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "ultima-vi").code ==
		mister::ErrorCode::io_failed);
	fixture.native.clock.has_local = true;
	const std::string first = games + GameDataNamespace("fes.pc386", "ultima-vi");
	assert(unlink((first + "/record.bin").c_str()) == 0 && rmdir(first.c_str()) == 0);
	assert(unlink((games + GameDataNamespace("fes.pc386", "ultima-vii") + "/record.bin").c_str()) == 0);
	assert(rmdir((games + GameDataNamespace("fes.pc386", "ultima-vii")).c_str()) == 0);
	assert(rmdir((games + GameDataNamespace("fes.pc386", "ultima-viii")).c_str()) == 0);
	assert(rmdir(games.c_str()) == 0);
}

// The kernel owner allocates a session display's scanout only while it holds
// nothing else, so a window machine opens its window after the session
// display has bound (found on Kit D25: the window first left the bind busy).
void TestDe25WindowOpensAfterTheSessionDisplayBinds()
{
 using namespace mister::native;using namespace mister::native::generated;
 TempDirectory package;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"fes.simple-game","fes.simple-computer");ReplaceAll(&manifest,"fes.gamepad","fes.keyboard");
 for(const char* id:{"fes.media.blob","fes.memory.hps-ddr","fes.video.session-display","fes.fabric.video.display-plane"})
  manifest+="\n[[interfaces]]\nid = \""+std::string(id)+"\"\nmajor = 1\nminor = 0\nrequired = true\n";
 package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
 std::vector<std::string> events;RecordingOpener opener(events);RecordingFpga fpga(events);
 mister_test::FakeMmio mmio;FixedClock clock(100);FesGp gp(mmio,clock);FesGpCoreDriver driver(gp);
 MenuDisplayDriver real_display(gp,clock);
 struct ObservingDisplay final : MenuDisplay {
  MenuDisplay& underlying;std::vector<std::string>& events;
  ObservingDisplay(MenuDisplay& d,std::vector<std::string>& e):underlying(d),events(e) {}
  mister::Error ReadInfo(std::uint64_t d,mister::MenuDisplayInfo* o) override {return underlying.ReadInfo(d,o);}
  mister::Error Configure(std::uint64_t d) override {return underlying.Configure(d);}
  mister::Error Enable(std::uint64_t d) override {return underlying.Enable(d);}
  mister::Error Submit(std::uint8_t s,std::uint32_t q,std::uint64_t d) override {return underlying.Submit(s,q,d);}
  mister::Error Quiesce(std::uint64_t d,const mister::CoreDescriptor* id,mister::MenuDisplayInfo* o) override {
   events.push_back("menu.quiesce");return underlying.Quiesce(d,id,o);
  }
  mister::Error RunBlit(std::uint32_t f,std::uint32_t c,std::uint8_t s,std::uint64_t d) override {return underlying.RunBlit(f,c,s,d);}
  mister::Error ReadBlit(std::uint64_t d,MenuBlitState* o) override {return underlying.ReadBlit(d,o);}
 } display(real_display,events);
 MenuOperations operations;MenuWindow memory(operations);
 struct BindingMemory final : MenuMemory {
  MenuMemory& underlying;std::vector<std::string>& events;
  BindingMemory(MenuMemory& m,std::vector<std::string>& e):underlying(m),events(e) {}
  mister::Error BindSession(const mister::CoreDescriptor&,std::uint64_t) override {events.push_back("menu.bind");return {};}
  mister::Error Activate(bool c,bool b) override {return underlying.Activate(c,b);}
  mister::Error Revoke() override {events.push_back("menu.revoke");return underlying.Revoke();}
  mister::Error Share(int* fd) const override {return underlying.Share(fd);}
  mister::Error Clean(std::uint8_t slot,const std::vector<mister::MenuRect>& r) const override {return underlying.Clean(slot,r);}
  mister::Error CleanBlit(std::uint32_t f,std::uint32_t n,const std::vector<mister::MenuSpan>& r) const override {return underlying.CleanBlit(f,n,r);}
 } binding(memory,events);
 RecordingI2c i2c(events);RecordingVideo idle_video(events);LedgerLog log(events);
 FixedVideoBringup video(i2c,clock,log,Menu720p60Recipe());RecordingInput input(events,clock);
 TempDirectory splash;const auto idle=splash.File("idle.rbf","idle");
 const InputDeviceIdentity identity={"test",0,0,0,0};
 NativeHardware hardware(opener,fpga,idle_video,video,input,identity,clock,log,
  idle,{30000,10000,10000},&driver,{"/tmp"},SplashIdle(),&display,&binding);
 WindowOwner owner(events,opened.descriptor.build.id);
 De25HpsWindow window(owner);
 hardware.SetHpsWindow(&window);
 fpga.boot_hps_ddr_layout=false;
 std::unique_ptr<mister::AdmittedCorePackage> admitted;
 assert(hardware.AdmitCorePackage(package.path,opened.package_id,&admitted).ok());
 MenuGpScript script{&mmio};script.session=true;auto words=FesGpIdentityWords();
 words[FesGpIdentityAbiTagIndex]=FesSimpleComputerAbiTag;
 words[FesGpIdentityCapabilitiesIndex]=775;
 for(auto word:words)script.Reply(word);
 script.Info(8,0);script.Reply();
 for(unsigned row=0;row<8;++row){script.Reply();}
 script.Reply();
 script.Info(9,0);
 auto loaded=hardware.LoadCore(std::move(admitted),17);
 if(!loaded.error.ok())fprintf(stderr,"window after bind: %s\n",loaded.error.message.c_str());
 assert(loaded.error.ok()&&window.Ready()&&fpga.hps_ddr_calls==0);
 assert(Find(events,"menu.bind")<Find(events,"window.allocate"));
 owner.info_error={mister::ErrorCode::io_failed,"window observation failed"};
 assert(window.Check().code==mister::ErrorCode::io_failed);
 owner.info_error={};
 assert(window.IsOpen()&&!window.Ready());
 // Closing the plane would reap the scanout, and the owner's REAP retires
 // the live window first (EAGAIN while its ports run): the machine keeps
 // its session display, and nothing is revoked, until it stops.
 const std::size_t revokes=Count(events,"menu.revoke");
 assert(hardware.SetSessionDisplay(false,false).code==mister::ErrorCode::busy);
 assert(Count(events,"menu.revoke")==revokes&&Count(events,"menu.quiesce")==0&&window.IsOpen()&&!window.Ready());
 // Opening the plane and hitting a presentation failure marks the plane
 // unavailable without revoking or quiescing the scanout while the poisoned
 // window descriptor is still open, so replacement can quiesce the machine
 // and retire the window before the menu's revoke.
 for(unsigned row=0;row<8;++row){script.Reply();}
 script.Reply();script.Info(3,0);
 assert(hardware.SetSessionDisplay(true,true).ok()&&hardware.menu_display().available);
 script.Present(0,0,kMenuUnderflowPresentCap+1);
 mister::MenuDisplayInfo info;
 assert(!PresentBackSlot(hardware,&info).ok());
 assert(!hardware.menu_display().available);
 assert(hardware.menu_display().error.message=="menu underflow exceeded the per-present cap");
 assert(hardware.menu_display().launcher_focus&&Count(events,"menu.revoke")==revokes&&
  Count(events,"menu.quiesce")==0&&window.IsOpen()&&!window.Ready());
 // Replacing or stopping the machine quiesces it, releases the window,
 // and then calls menu.revoke cleanly without a sticky revoke error.
 TempDirectory plain;OpenedCorePackage other;
 PopulateHpsDdrApplication(&plain,false,&other);
 std::unique_ptr<mister::AdmittedCorePackage> plain_admitted;
 assert(hardware.AdmitCorePackage(plain.path,other.package_id,&plain_admitted).ok());
 script.Reply();script.Reply(25);script.Reply();
 script.toggle=false;script.Identity(2);script.Reply();
 const std::size_t before_stop=events.size();
 assert(hardware.LoadCore(std::move(plain_admitted),18).error.ok()&&!window.IsOpen()&&!window.Ready());
 assert(Count(events,"menu.revoke")==revokes+1);
 const auto stop_begin=events.begin()+before_stop;
 const auto release_pos=std::find(stop_begin,events.end(),"window.release");
 const auto revoke_pos=std::find(stop_begin,events.end(),"menu.revoke");
 assert(release_pos!=events.end()&&revoke_pos!=events.end()&&release_pos<revoke_pos);
}

// A window that faulted while the machine ran is fatal to its contract: Stop
// refuses to store any of its disk chunks over the last good save. Disk
// Freeze fences only guest disk writes, so a fault can also latch while the
// dirty chunks are being read.
void TestPc386WindowFaultRefusesTheDiskSave()
{
 for (const bool during_read : {false, true}) {
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.verify_reads = 0;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_wday = 4;
	fixture.native.fpga.boot_hps_ddr_layout = false;
	fixture.native.disk_operations.region.assign(4u << 20, 0xee);
	endpoint.window = &fixture.native.disk_operations.region;
	TempDirectory package, data, media, images;
	auto manifest = Pc386Manifest();
	for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	std::vector<std::string> events;
	WindowOwner owner(events, opened.descriptor.build.id);
	De25HpsWindow window(owner);
	fixture.native.hardware.SetHpsWindow(&window);
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	const std::uint32_t size = 2u << 20;
	const std::string base(size, '\x5a');
	Sha256 hash;
	hash.Update(base.data(), base.size());
	mister::AtaDiskImage disk{images.File("disk.img", base), size, Sha256Hex(hash.Final()), media.path, 4, 16, 63};
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", &disk).ok());
	assert(Count(events, "window.allocate") == 1 && window.Ready());
	endpoint.GuestSectorWrite(0, 0x11);
	const auto fault = [&] {
		owner.grant.status |= FesDe25HpsWindowStatusFault;
		owner.grant.fault = 1u | FesDe25HpsWindowFaultOutside;
	};
	const unsigned load_revokes = fixture.native.disk_operations.revokes;
	if (during_read) fixture.native.disk_operations.on_disk_revoke = fault;
	else fault();
	const auto stopped = fixture.runtime.Stop();
	assert(stopped.code == mister::ErrorCode::save_failed &&
		stopped.message.find("port 0, outside") != std::string::npos);
	assert(fixture.runtime.status().state == mister::State::running_development);
	// Nothing was stored, and the window stays held until reprogramming.
	std::unique_ptr<AtaDeltaFile> file;
	AtaDiskDelta saved;
	const MediaDataIdentity identity{"fes.pc386", "ultima-vi", disk.base_media_id, 0};
	assert(AtaDeltaFile::Open(media.path, identity, size, &file).ok());
	assert(file->Read(&saved).ok() && saved.revision == "absent" && saved.chunks.empty());
	assert(Count(events, "window.release") == 0 && window.Blocking().code == mister::ErrorCode::unsupported_interface);
	file.reset();
	const std::string ns = media.path + "/" + MediaDataNamespace(identity);
	if (DIR* chunks = opendir(ns.c_str())) {
		// Chunks read before the late fault are unreferenced: nothing published them.
		while (const dirent* entry = readdir(chunks))
			if (entry->d_name[0] != '.' || std::strncmp(entry->d_name, ".staged-", 8) == 0)
				assert(unlink((ns + "/" + entry->d_name).c_str()) == 0);
		closedir(chunks);
	}
	assert(rmdir(ns.c_str()) == 0);
	const std::string games = data.path + "/games/";
	assert(rmdir((games + GameDataNamespace("fes.pc386", "ultima-vi")).c_str()) == 0 && rmdir(games.c_str()) == 0);
	// The late fault came after the chunk was read: it was read, not published.
	assert((fixture.native.disk_operations.revokes > load_revokes) == during_read);
 }
}

// A fixed-configuration AT has no persistent settings. The ATA delta
// is still persistent and belongs to exactly one game and base image.
void TestPc286AtaDiskLaunchSaveAndRestore()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const auto caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardEvents |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityVideoSessionDisplay |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.verify_reads = 0;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	MenuDisplayDriver display(transport, clock);
	MenuOperations operations;
	MenuWindow memory(operations);
	IntegratedFixture fixture(&driver, SplashIdle(), &memory, &display);
	auto& region = fixture.native.disk_operations.region;
	region.assign(4u << 20, 0xee);
	endpoint.window = &region;
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, data, media, images;
	auto manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.pong", "fes.pc286");
	ReplaceAll(&manifest, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0",
		"id = \"fes.computer\"\nmajor = 1\nminor = 1");
	ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard.events");
	for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk", "fes.video.session-display",
		"fes.audio.pcm-s16-stereo-48k", "fes.fabric.video.display-plane"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const std::uint32_t size = 2u << 20;
	const std::string base(size, '\x5a');
	Sha256 hash;
	hash.Update(base.data(), base.size());
	mister::AtaDiskImage disk{images.File("disk.img", base), size, Sha256Hex(hash.Final()), media.path, 4, 16, 63};
	assert(!fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "dos").ok());
	assert(!fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "", &disk).ok());
	const auto launch = [&](const std::string& game) {
		const auto result = fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, game, &disk);
		if (!result.ok()) std::fprintf(stderr, "PC286 load %s: %s (%s)\n", game.c_str(), result.message.c_str(), result.phase.c_str());
		assert(result.ok());
		const auto status = fixture.runtime.status();
		assert(status.core_data.mode == "persistent" && status.core_data.layout.id.empty() &&
			status.core_data.game_id.empty() && status.capabilities.media_units.size() == 1);
		const auto& unit = status.capabilities.media_units[0];
		assert(unit.game_id == game && unit.base_media_id == disk.base_media_id &&
			unit.persistence_mode == "persistent" && unit.state == mister::MediaUnitState::ready);
	};
	const auto stop = [&] {
		const auto result = fixture.runtime.Stop();
		if (!result.ok()) std::fprintf(stderr, "PC286 Stop: %s (%s)\n", result.message.c_str(), result.phase.c_str());
		assert(result.ok());
	};
	launch("dos");
	endpoint.GuestSectorWrite(0, 0x11);
	stop();
	launch("other");
	assert(region.front() == 0x5a);
	stop();
	launch("dos");
	assert(region.front() == 0x11 && region[511] == 0x11 && region[512] == 0x5a);
	stop();
	assert(fixture.native.disk_operations.guest_grants.empty());
	assert(rmdir((data.path + "/" + CoreDataNamespace("fes.pc286")).c_str()) == 0);
	for (const auto* game : {"dos", "other"}) {
		const MediaDataIdentity identity{"fes.pc286", game, disk.base_media_id, 0};
		const std::string ns = media.path + "/" + MediaDataNamespace(identity);
		std::unique_ptr<AtaDeltaFile> file;
		assert(AtaDeltaFile::Open(media.path, identity, size, &file).ok());
		AtaDiskDelta saved;
		assert(file->Read(&saved).ok());
		file.reset();
		if (!saved.chunks.empty()) {
			assert(unlink((ns + "/record.bin").c_str()) == 0);
			for (const auto& entry : saved.chunks) unlink((ns + "/chunk-" + entry.sha256).c_str());
		}
		assert(rmdir(ns.c_str()) == 0);
	}
}

// A pc386 launch writes the base image with its game's delta into the
// window and commits it with its CRC; Stop stores the dirty chunks and
// publishes the merged manifest; the next launch restores them over the base.
void TestPc386AtaDiskLaunchSaveAndRestore()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.verify_reads = 0;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_wday = 4;
	fixture.native.disk_operations.region.assign(4u << 20, 0xee);
	endpoint.window = &fixture.native.disk_operations.region;
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, data, media, images;
	auto manifest = Pc386Manifest();
	for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const std::uint32_t size = (2u << 20) + 1536;
	std::string base(size, '\0');
	for (std::uint32_t at = 0; at < size; ++at) base[at] = static_cast<char>(at * 7 + (at >> 11));
	Sha256 hash;
	hash.Update(base.data(), base.size());
	mister::AtaDiskImage disk{images.File("disk.img", base), size, Sha256Hex(hash.Final()), media.path, 4, 16, 63};
	const MediaDataIdentity identity{"fes.pc386", "ultima-vi", disk.base_media_id, 0};
	bool cleared_held = true;
	fixture.native.disk_operations.on_guest_revoke = [&] { cleared_held = cleared_held && endpoint.held; };
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi").ok());
	// Every launch zeroes guest RAM, VRAM, and the MPU-401 control page while held (#1408).
	const auto AssertGuestCleared = [&](std::size_t launches) {
		const auto& cleared = fixture.native.disk_operations.guest_grants;
		assert(cleared.size() == 10 * launches && cleared_held);
		for (std::size_t launch = 0; launch < launches; ++launch) {
			for (std::size_t at = 0; at < 8; ++at) {
				const auto& grant = cleared[10 * launch + at];
				assert(grant.offset == 0x04000000u + (at << 22) && grant.bytes == 4u << 20 && grant.zeroed);
			}
			const auto& vram = cleared[10 * launch + 8];
			assert(vram.offset == 0x00800000u && vram.bytes == 256u << 10 && vram.zeroed);
			const auto& mpu = cleared[10 * launch + 9];
			assert(mpu.offset == 0x02500000u && mpu.bytes == 4u << 10 && mpu.zeroed);
		}
	};
	AssertGuestCleared(1);
	const auto empty_status = fixture.runtime.status();
	AssertComputerABIVersions(empty_status.capabilities);
	RecordLiveComputerStatus(empty_status);
	assert(empty_status.core_data.mode == "persistent" && empty_status.capabilities.media_units.size() == 1);
	assert(empty_status.capabilities.media_units[0].interface.id == FesComputerInterfaceMediaAtaDiskID &&
		empty_status.capabilities.media_units[0].state == mister::MediaUnitState::empty &&
		!empty_status.capabilities.media_units[0].saveable);
	const auto empty_generation = empty_status.generation;
	assert(fixture.runtime.InsertMedia(disk.path, opened.package_id, empty_generation, 0, size).code ==
		mister::ErrorCode::unsupported_interface);
	assert(fixture.runtime.status().core_data.mode == "persistent");
	assert(fixture.runtime.EjectMedia(opened.package_id, empty_generation, 0).code ==
		mister::ErrorCode::unsupported_interface);
	assert(fixture.runtime.status().core_data.mode == "persistent");
	assert(fixture.runtime.Stop().ok());
	// The disk binds to the request's game and needs geometry that fits.
	auto bad = disk;
	bad.cylinders = 5;
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", &bad).code ==
		mister::ErrorCode::invalid_request);
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", &disk).ok());
	AssertGuestCleared(2);
	auto& region = fixture.native.disk_operations.region;
	assert(std::equal(base.begin(), base.end(), region.begin(),
		[](char a, std::uint8_t b) { return static_cast<std::uint8_t>(a) == b; }));
	assert(endpoint.disk_state == 3 && endpoint.disk_geometry == std::vector<unsigned>({size / 512, 4, 16, 63}));
	assert(fixture.native.disk_operations.revokes == fixture.native.disk_operations.grants.size());
	const auto status = fixture.runtime.status();
	AssertComputerABIVersions(status.capabilities);
	RecordLiveComputerStatus(status);
	assert(status.capabilities.media_units.size() == 1);
	const auto& unit = status.capabilities.media_units[0];
	assert(unit.interface.id == "fes.media.ata-disk" && unit.state == mister::MediaUnitState::ready &&
		unit.chunk_bytes == 65536 && !unit.saveable && unit.persistence_mode == "persistent" && unit.revision == "absent");
	// Released: the disk is fixed while the machine runs.
	assert(!endpoint.held && !fixture.runtime.InsertMedia(images.path + "/disk.img", opened.package_id,
		status.generation, 0, size).ok());
	const auto live_disk_request_count = endpoint.requests.size();
	assert(fixture.runtime.SaveMedia(opened.package_id, status.generation, 0).code ==
		mister::ErrorCode::unsupported_interface);
	assert(endpoint.requests.size() == live_disk_request_count && !endpoint.disk_frozen);
	assert(fixture.runtime.EjectMedia(opened.package_id, status.generation, 0).code ==
		mister::ErrorCode::unsupported_interface);
	assert(endpoint.requests.size() == live_disk_request_count && !endpoint.disk_frozen);
	endpoint.GuestSectorWrite(0, 0x11);
	endpoint.GuestSectorWrite(300, 0x22);
	endpoint.GuestSectorWrite(size / 512 - 1, 0x33);  // in the 1536-byte tail chunk
	const auto modified = region;
	const std::string record_directory = data.path + "/games/" +
		GameDataNamespace("fes.pc386", "ultima-vi");
	assert(chmod(record_directory.c_str(), 0500) == 0);
	const std::size_t failed_save_requests = endpoint.requests.size();
	const auto failed_save = fixture.runtime.Stop();
	assert(failed_save.code == mister::ErrorCode::save_failed);
	assert(fixture.runtime.status().state == mister::State::running_development);
	assert(!endpoint.disk_frozen && endpoint.data_snapshot.empty());
	bool ata_resumed = false, data_resumed = false;
	for (std::size_t at = failed_save_requests; at < endpoint.requests.size(); ++at) {
		const auto& request = endpoint.requests[at];
		ata_resumed = ata_resumed || (request.opcode == FesComputerOpcodeDiskControl &&
			request.argument == FesComputerDiskControlResume);
		data_resumed = data_resumed || (request.opcode == FesComputerOpcodeDataControl &&
			request.argument == FesComputerDataResume);
	}
	assert(ata_resumed && data_resumed);
	assert(chmod(record_directory.c_str(), 0700) == 0);
	// The resumed guest can change CMOS before retrying Stop. The retry must
	// capture this new state rather than reuse the failed save's frozen words.
	endpoint.machine_words[8 + 0x20] = 0x5a;
	assert(fixture.runtime.Stop().ok());
	mister::CoreData retried_machine;
	assert(fixture.runtime.InspectCoreData(package.path, opened.package_id, data.path,
		"ultima-vi", &retried_machine).ok());
	assert(retried_machine.words[8 + 0x20] == 0x5a);
	std::unique_ptr<AtaDeltaFile> file;
	assert(AtaDeltaFile::Open(media.path, identity, size, &file).ok());
	AtaDiskDelta saved;
	assert(file->Read(&saved).ok() && saved.revision != "absent" && saved.chunks.size() == 3);
	assert(saved.chunks[0].index == 0 && saved.chunks[1].index == 2 && saved.chunks[2].index == 32);
	std::vector<unsigned char> chunk;
	assert(file->ReadChunk(saved.chunks[2], &chunk).ok() && chunk.size() == 1536 && chunk.back() == 0x33);
	assert(endpoint.dirty_chunks.empty());
	// The next launch writes the base and the saved chunks over stale DDR.
	std::fill(region.begin(), region.end(), 0xee);
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", &disk).ok());
	assert(std::equal(modified.begin(), modified.begin() + size, region.begin()));
	assert(fixture.runtime.status().capabilities.media_units[0].revision == saved.revision);
	// A Stop with no guest writes publishes nothing new.
	assert(fixture.runtime.Stop().ok());
	assert(file->Read(&saved).ok() && saved.chunks.size() == 3);
	// A completed execution-release rejection proves the guest never ran. It
	// must take idle cleanup without trying to capture a record while held.
	bool rejected_release = false;
	endpoint.reject_request = [&](const mister_test::ComputerEndpoint::Request& request) {
		if (!rejected_release && request.opcode == FesComputerOpcodeExecution &&
			request.argument == FesComputerExecutionRelease) {
			rejected_release = true;
			return 4u;
		}
		return 0u;
	};
	const std::size_t failed_start_requests = endpoint.requests.size();
	const auto failed_start = fixture.runtime.LoadLibraryCore(package.path, opened.package_id,
		data.path, "ultima-vi", &disk);
	assert(rejected_release && failed_start.code == mister::ErrorCode::io_failed);
	assert(fixture.runtime.status().state == mister::State::idle);
	for (std::size_t at = failed_start_requests; at < endpoint.requests.size(); ++at)
		assert(!(endpoint.requests[at].opcode == FesComputerOpcodeDiskControl &&
			endpoint.requests[at].argument == FesComputerDiskControlFreeze));
	endpoint.reject_request = {};
	// A base that differs from its identity, or a corrupt chunk, blocks the launch.
	std::string changed = base;
	changed[4096] ^= 1;
	{ std::ofstream rewrite(disk.path, std::ios::binary | std::ios::trunc); rewrite << changed; }
	const auto changed_base = fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", &disk);
	assert(changed_base.code == mister::ErrorCode::corrupt_data && changed_base.phase == "identity");
	{ std::ofstream rewrite(disk.path, std::ios::binary | std::ios::trunc); rewrite << base; }
	const std::string ns = media.path + "/" + MediaDataNamespace(identity);
	{ std::ofstream corrupt(ns + "/chunk-" + saved.chunks[1].sha256, std::ios::binary | std::ios::trunc); corrupt << "x"; }
	const auto corrupt_chunk = fixture.runtime.LoadLibraryCore(package.path, opened.package_id,
		data.path, "ultima-vi", &disk);
	assert(corrupt_chunk.code == mister::ErrorCode::corrupt_data &&
		corrupt_chunk.phase == "media_data");
	file.reset();
	assert(unlink((ns + "/record.bin").c_str()) == 0);
	for (const auto& entry : saved.chunks) unlink((ns + "/chunk-" + entry.sha256).c_str());
	assert(rmdir(ns.c_str()) == 0);
	const std::string games = data.path + "/games/";
	const std::string record = games + GameDataNamespace("fes.pc386", "ultima-vi");
	assert(unlink((record + "/record.bin").c_str()) == 0 && rmdir(record.c_str()) == 0 && rmdir(games.c_str()) == 0);
}

// pc386's A: and B: (fes.media.pc-floppy): library disks insert while the
// machine runs; a drive refuses a size it cannot read; a swap saves a dirty
// disk first and restores the freshly published bytes; a save that fails
// after Freeze leaves the drive resumed, and the retry publishes the guest's
// later writes.
void TestPc386FloppySwapSaveAndResume(bool renamed = false)
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock | FesComputerCapabilityMediaPcFloppy;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.verify_reads = 0;  // the fixed clock cannot wait between polls
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_wday = 4;
	auto& window = fixture.native.disk_operations;
	window.region.assign(4u << 20, 0xee);
	window.floppy.assign(2 * FesComputerPcFloppyWindowStride, 0xee);
	endpoint.window = &window.region;
	for (unsigned k = 0; k < 2; ++k) {
		endpoint.floppies[k].region = &window.floppy;
		endpoint.floppies[k].offset = k * FesComputerPcFloppyWindowStride;
	}
	fixture.Start();
	fixture.native.fpga.on_program = [&] {
		endpoint.Reset();
		for (auto& f : endpoint.floppies) f.Reset(1);
	};
	TempDirectory package, data, media, images;
	auto manifest = Pc386Manifest();
	// The floppies follow the declared fes.media.pc-floppy, so a machine under
	// another core id saves and restores them the same way.
	const std::string core_id = renamed ? "fes.dos-pc" : "fes.pc386";
	ReplaceAll(&manifest, "id = \"fes.pc386\"", "id = \"" + core_id + "\"");
	for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk", "fes.media.pc-floppy"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const auto Image = [&](const std::string& name, std::uint32_t size, mister::MediaDataBinding* binding) {
		std::string bytes(size, '\0');
		for (std::uint32_t at = 0; at < size; ++at) bytes[at] = static_cast<char>(at * 7 + (at >> 11) + size);
		Sha256 hash;
		hash.Update(bytes.data(), bytes.size());
		binding->game_id = "ultima-vi";
		binding->base_media_id = Sha256Hex(hash.Final());
		return images.File(name, bytes);
	};
	mister::MediaDataBinding a, b;
	const std::string a_path = Image("a.img", 1474560, &a), b_path = Image("b.img", 368640, &b);
	a.unit = 1;
	b.unit = 2;
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi").ok());
	auto status = fixture.runtime.status();
	const auto gen = status.generation;
	std::vector<std::uint8_t> drives;
	for (const auto& unit : status.capabilities.media_units)
		if (unit.interface.id == FesComputerInterfaceMediaPcFloppyID) {
			drives.push_back(unit.unit);
			assert(unit.state == mister::MediaUnitState::empty && unit.max_bytes == 2949120);
		}
	assert(drives == std::vector<std::uint8_t>({1, 2}));
	// A size the drive cannot read is refused before any exchange.
	auto wrong = b;
	wrong.unit = 1;
	const auto before = endpoint.requests.size();
	assert(fixture.runtime.InsertLibraryMedia(b_path, opened.package_id, gen, 1, 368640, media.path, wrong).code ==
		mister::ErrorCode::invalid_request);
	assert(endpoint.requests.size() == before);
	// The verify poll can fail after the endpoint has completed CRC and made
	// the disk READY. The runtime must eject that unbound disk before returning.
	endpoint.verify_reads = 1;
	bool lost_ready_poll = false;
	endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
		if (!lost_ready_poll && request.opcode == FesComputerOpcodeDiskInfo &&
			request.index == FesComputerPcFloppyUnitA * FesComputerDiskInfoStride + FesComputerDiskInfoStateField) {
			lost_ready_poll = true;
			assert(endpoint.floppies[0].state == 3);
			return true;
		}
		return false;
	};
	const auto failed_insert = fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1,
		1474560, media.path, a);
	endpoint.fail_after_request = {};
	endpoint.verify_reads = 0;
	assert(lost_ready_poll && failed_insert.code == mister::ErrorCode::io_failed);
	assert(endpoint.floppies[0].state == 1);
	status = fixture.runtime.status();
	const auto empty_a = std::find_if(status.capabilities.media_units.begin(), status.capabilities.media_units.end(),
		[](const mister::MediaUnitCapability& unit) { return unit.unit == 1; });
	assert(empty_a != status.capabilities.media_units.end() && empty_a->state == mister::MediaUnitState::empty &&
		empty_a->base_media_id.empty());
	// A: writable while the machine runs; B: write-protected.
	assert(!endpoint.held);
	assert(fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a).ok());
	b.write_protected = true;
	assert(fixture.runtime.InsertLibraryMedia(b_path, opened.package_id, gen, 2, 368640, media.path, b).ok());
	assert(endpoint.floppies[0].state == 3 && endpoint.floppies[0].geometry ==
		std::vector<unsigned>({2880, 0, 80, 2, 18}) && !endpoint.floppies[0].write_protect);
	assert(endpoint.floppies[1].state == 3 && endpoint.floppies[1].write_protect);
	const std::string a_base = ReadText(a_path);
	assert(std::equal(a_base.begin(), a_base.end(), window.floppy.begin(),
		[](char x, std::uint8_t y) { return static_cast<std::uint8_t>(x) == y; }));
	status = fixture.runtime.status();
	// Shared with FogCast: A: writable and bound, B: write-protected.
	if (!renamed) RecordLiveComputerStatus(status);
	for (const auto& unit : status.capabilities.media_units) {
		if (unit.unit == 1) assert(unit.state == mister::MediaUnitState::ready && unit.persistence_mode == "persistent" &&
			unit.revision == "absent");
		if (unit.unit == 2) assert(unit.state == mister::MediaUnitState::ready && unit.persistence_mode != "persistent");
	}
	// Eject may empty the endpoint before its acknowledgement is lost. The
	// runtime must reconcile its local binding instead of reporting READY.
	bool lost_eject_ack = false;
	endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
		if (!lost_eject_ack && request.opcode == FesComputerOpcodeDiskControl && request.index == 1 &&
			request.argument == FesComputerDiskControlEject) {
			lost_eject_ack = true;
			assert(endpoint.floppies[0].state == 1);
			return true;
		}
		return false;
	};
	const auto reconciled_eject = fixture.runtime.EjectMedia(opened.package_id, gen, 1);
	endpoint.fail_after_request = {};
	assert(lost_eject_ack && reconciled_eject.ok() && endpoint.floppies[0].state == 1);
	status = fixture.runtime.status();
	const auto ejected_a = std::find_if(status.capabilities.media_units.begin(), status.capabilities.media_units.end(),
		[](const mister::MediaUnitCapability& unit) { return unit.unit == 1; });
	assert(ejected_a != status.capabilities.media_units.end() && ejected_a->state == mister::MediaUnitState::empty &&
		ejected_a->base_media_id.empty());
	assert(fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a).ok());
	// The guest writes A:; the same disk goes back into A:. The swap saves
	// it first and the drive then holds the saved bytes, not the base.
	window.floppy[512] ^= 0x5a;
	endpoint.GuestFloppyWrite(1);
	const std::vector<std::uint8_t> written(window.floppy.begin(), window.floppy.begin() + 1474560);
	assert(fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a).ok());
	assert(std::equal(written.begin(), written.end(), window.floppy.begin()) && endpoint.floppies[0].state == 3);
	const MediaDataIdentity identity{core_id, a.game_id, a.base_media_id, kPc386FloppyNamespaceUnit};
	std::unique_ptr<MediaDataFile> record;
	assert(MediaDataFile::Open(media.path, identity, &record).ok());
	MediaDiskRecord saved;
	assert(record->Read(&saved).ok() && saved.bytes == written && saved.revision != "absent");
	const std::string ns = media.path + "/" + MediaDataNamespace(identity);
	// A live eject whose save fails leaves the disk in and the drive running,
	// not frozen (the save-failure recovery resumes it); the retry saves both
	// writes and ejects it.
	window.floppy[3000] ^= 0x11;
	endpoint.GuestFloppyWrite(1);
	assert(chmod(ns.c_str(), 0500) == 0);
	assert(fixture.runtime.EjectMedia(opened.package_id, gen, 1).code == mister::ErrorCode::save_failed);
	assert(chmod(ns.c_str(), 0700) == 0);
	assert(!endpoint.floppies[0].frozen && endpoint.floppies[0].state == 3);
	window.floppy[3001] ^= 0x22;
	endpoint.GuestFloppyWrite(1);
	const std::uint8_t at_3000 = window.floppy[3000], at_3001 = window.floppy[3001];
	// The save succeeds but the Eject command is refused: the drive was frozen
	// for the save, and the controller fence is shared, so it must be resumed
	// and the disk stay in, not left frozen with both drives stalled.
	bool rejected_eject = false;
	endpoint.reject_request = [&](const mister_test::ComputerEndpoint::Request& request) {
		if (!rejected_eject && request.opcode == FesComputerOpcodeDiskControl && request.index == 1 &&
			request.argument == FesComputerDiskControlEject) {
			rejected_eject = true;
			return 4u;
		}
		return 0u;
	};
	assert(fixture.runtime.EjectMedia(opened.package_id, gen, 1).code == mister::ErrorCode::save_failed);
	endpoint.reject_request = {};
	assert(rejected_eject && !endpoint.floppies[0].frozen && endpoint.floppies[0].state == 3);
	assert(fixture.runtime.EjectMedia(opened.package_id, gen, 1).ok() && endpoint.floppies[0].state != 3);
	assert(record->Read(&saved).ok() && saved.bytes[3000] == at_3000 && saved.bytes[3001] == at_3001);
	assert(fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a).ok());

	// Incoming record failures retain the mounted disk at preflight and report
	// an empty drive if the record changes after a successful eject.
	const auto check_changed_record = [&](const auto& change_record, const auto& restore_record,
		mister::ErrorCode expected) {
		change_record();
		const auto before_preflight = endpoint.requests.size();
		const auto preflight = fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a);
		assert(preflight.code == expected && preflight.phase == "request");
		assert(endpoint.requests.size() == before_preflight && endpoint.floppies[0].state == 3);
		restore_record();
		endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
			if (request.opcode == FesComputerOpcodeDiskControl && request.index == 1 &&
				request.argument == FesComputerDiskControlEject)
				change_record();
			return false;
		};
		const auto after_eject = fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a);
		endpoint.fail_after_request = {};
		assert(after_eject.code == expected && after_eject.phase == "media_data");
		assert(endpoint.floppies[0].state == 1 && endpoint.floppies[1].state == 3 && !endpoint.held);
		status = fixture.runtime.status();
		assert(status.generation == gen);
		const auto unit_a = std::find_if(status.capabilities.media_units.begin(), status.capabilities.media_units.end(),
			[](const mister::MediaUnitCapability& unit) { return unit.unit == 1; });
		assert(unit_a != status.capabilities.media_units.end() && unit_a->state == mister::MediaUnitState::empty &&
			unit_a->base_media_id.empty());
		restore_record();
		assert(fixture.runtime.InsertLibraryMedia(a_path, opened.package_id, gen, 1, 1474560, media.path, a).ok());
	};
	MediaDiskRecord wrong_size = saved;
	wrong_size.bytes.resize(737280);
	MediaDiskRecord replacement;
	check_changed_record([&] { assert(record->Persist(wrong_size, saved.revision, &replacement).ok()); },
		[&] { assert(record->Persist(saved, replacement.revision, &saved).ok()); },
		mister::ErrorCode::incompatible_data);
	// The record reader uses O_NOFOLLOW, so a replaced path reports an I/O error.
	const std::string record_path = ns + "/record.bin", record_backup = ns + "/record-backup.bin";
	check_changed_record([&] {
		assert(rename(record_path.c_str(), record_backup.c_str()) == 0);
		assert(symlink(record_backup.c_str(), record_path.c_str()) == 0);
	}, [&] {
		assert(unlink(record_path.c_str()) == 0 && rename(record_backup.c_str(), record_path.c_str()) == 0);
	}, mister::ErrorCode::io_failed);

	// A save that fails after Freeze resumes the drive; the guest writes on,
	// and the retry publishes that later write.
	window.floppy[1024] ^= 0x33;
	endpoint.GuestFloppyWrite(1);
	assert(chmod(ns.c_str(), 0500) == 0);
	const auto failed_at = endpoint.requests.size();
	assert(fixture.runtime.Stop().code == mister::ErrorCode::save_failed);
	assert(chmod(ns.c_str(), 0700) == 0);
	bool resumed = false;
	for (std::size_t at = failed_at; at < endpoint.requests.size(); ++at)
		resumed = resumed || (endpoint.requests[at].opcode == FesComputerOpcodeDiskControl &&
			endpoint.requests[at].index == 1 && endpoint.requests[at].argument == FesComputerDiskControlResume);
	assert(resumed && !endpoint.floppies[0].frozen);
	window.floppy[2048] ^= 0x77;
	endpoint.GuestFloppyWrite(1);
	assert(fixture.runtime.Stop().ok());
	assert(record->Read(&saved).ok() && saved.bytes[1024] == window.floppy[1024] &&
		saved.bytes[2048] == window.floppy[2048]);
	record.reset();
	assert(unlink((ns + "/record.bin").c_str()) == 0 && rmdir(ns.c_str()) == 0);
	const std::string games = data.path + "/games/";
	const std::string machine = games + GameDataNamespace(core_id, "ultima-vi");
	assert(unlink((machine + "/record.bin").c_str()) == 0 && rmdir(machine.c_str()) == 0 && rmdir(games.c_str()) == 0);
}

// Launch disks: A: writable and B: write-protected go in while the machine is
// held, before execution is released, so the BIOS boots from A:. A relaunch
// with the same A: disk restores its saved bytes. A package without the
// drives, a disk its drive cannot read, a disk whose bytes are not its digest
// and a disk of another game are all refused before programming.
void TestPc386FloppyLaunch()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock | FesComputerCapabilityMediaPcFloppy;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.verify_reads = 0;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_wday = 4;
	auto& window = fixture.native.disk_operations;
	window.region.assign(4u << 20, 0xee);
	window.floppy.assign(2 * FesComputerPcFloppyWindowStride, 0xee);
	endpoint.window = &window.region;
	for (unsigned k = 0; k < 2; ++k) {
		endpoint.floppies[k].region = &window.floppy;
		endpoint.floppies[k].offset = k * FesComputerPcFloppyWindowStride;
	}
	fixture.Start();
	int programmed = 0;
	fixture.native.fpga.on_program = [&] {
		++programmed;
		endpoint.Reset();
		for (auto& f : endpoint.floppies) f.Reset(1);
	};
	TempDirectory package, bare, data, media, images;
	const auto Manifest = [](bool floppy) {
		auto manifest = Pc386Manifest();
		for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk", "fes.media.pc-floppy"})
			if (floppy || std::string(id) != "fes.media.pc-floppy")
				manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
		return manifest;
	};
	package.File("manifest.toml", Manifest(true));
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	bare.File("manifest.toml", Manifest(false));
	bare.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened, opened_bare;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	assert(OpenCorePackage(bare.path, "", &opened_bare).ok());
	const auto Disk = [&](const std::string& name, std::uint32_t size, std::uint8_t unit, bool protect) {
		std::string bytes(size, '\0');
		for (std::uint32_t at = 0; at < size; ++at) bytes[at] = static_cast<char>(at * 5 + (at >> 9) + unit);
		Sha256 hash;
		hash.Update(bytes.data(), bytes.size());
		mister::InitialComputerMedia disk;
		disk.path = images.File(name, bytes);
		disk.data_root = media.path;
		disk.size = size;
		disk.binding.game_id = "freedos";
		disk.binding.base_media_id = Sha256Hex(hash.Final());
		disk.binding.unit = unit;
		disk.binding.write_protected = protect;
		return disk;
	};
	const std::vector<mister::InitialComputerMedia> disks = {
		Disk("boot.img", 1474560, 1, false), Disk("b.img", 1228800, 2, true)};
	// Refused before programming: no drives declared, or the wrong drive.
	assert(fixture.runtime.LoadLibraryCore(bare.path, opened_bare.package_id, data.path, "freedos", nullptr, nullptr,
		&disks).code == mister::ErrorCode::unsupported_interface);
	auto swapped = disks;
	swapped[0].binding.unit = 2;
	swapped[1].binding.unit = 1;
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "freedos", nullptr, nullptr,
		&swapped).code == mister::ErrorCode::invalid_request);
	// A disk whose bytes are not its digest's, or of another game.
	auto corrupt = disks;
	corrupt[1].binding.base_media_id = disks[0].binding.base_media_id;
	const auto refused = fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "freedos",
		nullptr, nullptr, &corrupt);
	assert(refused.code == mister::ErrorCode::invalid_request && refused.phase == "admission");
	assert(!fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", nullptr, nullptr,
		&disks).ok());
	assert(programmed == 0);
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "freedos", nullptr, nullptr, &disks).ok());
	std::size_t release = 0, last_commit = 0;
	for (std::size_t at = 0; at < endpoint.requests.size(); ++at) {
		const auto& request = endpoint.requests[at];
		if (!release && request.opcode == FesComputerOpcodeExecution && request.argument == FesComputerExecutionRelease)
			release = at;
		if (request.opcode == FesComputerOpcodeDiskCommit && request.index >= 8) last_commit = at;
	}
	assert(last_commit && release > last_commit);
	assert(endpoint.floppies[0].state == 3 && !endpoint.floppies[0].write_protect &&
		endpoint.floppies[1].state == 3 && endpoint.floppies[1].write_protect);
	const std::string boot = ReadText(disks[0].path);
	assert(std::equal(boot.begin(), boot.end(), window.floppy.begin(),
		[](char x, std::uint8_t y) { return static_cast<std::uint8_t>(x) == y; }));
	// The guest writes A:; Stop saves it; the next launch restores it.
	window.floppy[4096] ^= 0x42;
	endpoint.GuestFloppyWrite(1);
	const std::vector<std::uint8_t> written(window.floppy.begin(), window.floppy.begin() + 1474560);
	assert(fixture.runtime.Stop().ok());
	std::fill(window.floppy.begin(), window.floppy.end(), 0xee);
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "freedos", nullptr, nullptr, &disks).ok());
	assert(std::equal(written.begin(), written.end(), window.floppy.begin()));
	assert(fixture.runtime.Stop().ok());
	const MediaDataIdentity identity{"fes.pc386", "freedos", disks[0].binding.base_media_id, kPc386FloppyNamespaceUnit};
	const std::string ns = media.path + "/" + MediaDataNamespace(identity);
	assert(unlink((ns + "/record.bin").c_str()) == 0 && rmdir(ns.c_str()) == 0);
	const std::string games = data.path + "/games/";
	const std::string machine = games + GameDataNamespace("fes.pc386", "freedos");
	assert(unlink((machine + "/record.bin").c_str()) == 0 && rmdir(machine.c_str()) == 0 && rmdir(games.c_str()) == 0);
}

void TestPc386CdLaunchAndLiveSwap()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock | FesComputerCapabilityMediaAtapiCd;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_wday = 4;
	auto& window = fixture.native.disk_operations;
	window.region.assign(4u << 20, 0xee);
	window.cd.assign(FesComputerAtapiCdWindowBytes, 0);
	endpoint.window = &window.region;
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, bare, data, images;
	const auto Manifest = [](bool cd_cap) {
		auto manifest = Pc386Manifest();
		for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk", "fes.media.atapi-cd"})
			if (cd_cap || std::string(id) != "fes.media.atapi-cd")
				manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
		return manifest;
	};
	package.File("manifest.toml", Manifest(true));
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	bare.File("manifest.toml", Manifest(false));
	bare.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened, opened_bare;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	assert(OpenCorePackage(bare.path, "", &opened_bare).ok());

	std::string iso1(4096, '\0'), iso2(8192, '\0');
	iso1[0] = 0x11; iso2[0] = 0x22;
	Sha256 h1; h1.Update(iso1.data(), iso1.size());
	mister::Pc386CdImage cd1{images.File("disc1.iso", iso1), Sha256Hex(h1.Final()), static_cast<std::uint64_t>(iso1.size()), ""};
	// Package without fes.media.atapi-cd refuses cd_image before programming.
	assert(fixture.runtime.LoadLibraryCore(bare.path, opened_bare.package_id, data.path, "descent",
		nullptr, nullptr, nullptr, &cd1).code == mister::ErrorCode::unsupported_interface);
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "descent",
		nullptr, nullptr, nullptr, &cd1).ok());
	assert(endpoint.cd_state == 3 && endpoint.cd_epoch == 1);

	const std::uint64_t gen = fixture.runtime.status().generation;
	assert(fixture.runtime.EjectMedia(opened.package_id, gen, FesComputerAtapiCdUnit).ok());
	assert(endpoint.cd_state == 1 && endpoint.cd_epoch == 2);
	const std::string p2 = images.File("disc2.iso", iso2);
	assert(fixture.runtime.InsertMedia(p2, opened.package_id, gen, FesComputerAtapiCdUnit, iso2.size()).ok());
	assert(endpoint.cd_state == 3 && endpoint.cd_epoch == 3);

	// Guest locks tray via PREVENT MEDIUM REMOVAL -> serialized worker refuses eject and retains READY state.
	const auto send_prevent = [&](std::uint32_t seq, bool lock_medium) {
		std::uint8_t* ctrl = window.cd.data();
		const std::uint64_t lo = static_cast<std::uint64_t>(0x1eu) |
			(static_cast<std::uint64_t>(lock_medium ? 1u : 0u) << 32);
		const std::uint64_t hi = 0;
		std::memcpy(ctrl + FesPc386AtapiCdRequestOffset + 8, &lo, sizeof(lo));
		std::memcpy(ctrl + FesPc386AtapiCdRequestOffset + 16, &hi, sizeof(hi));
		std::atomic_thread_fence(std::memory_order_release);
		const std::uint64_t w0 = static_cast<std::uint64_t>(seq);
		std::memcpy(ctrl + FesPc386AtapiCdRequestOffset, &w0, sizeof(w0));
		for (int i = 0; i < 2000; ++i) {
			std::uint64_t fw = 0;
			std::memcpy(&fw, ctrl + FesPc386AtapiCdFinalOffset, sizeof(fw));
			if (static_cast<std::uint32_t>(fw) == seq) break;
			std::this_thread::sleep_for(std::chrono::microseconds(200));
		}
	};
	send_prevent(1, true);
	assert(fixture.runtime.EjectMedia(opened.package_id, gen, FesComputerAtapiCdUnit).code ==
		mister::ErrorCode::busy);
	assert(endpoint.cd_state == 3 && endpoint.cd_epoch == 3);
	send_prevent(2, false);
	assert(fixture.runtime.EjectMedia(opened.package_id, gen, FesComputerAtapiCdUnit).ok());
	assert(endpoint.cd_state == 1 && endpoint.cd_epoch == 4);

	assert(fixture.runtime.Stop().ok());
	assert(!window.cd_granted);
	const unsigned grants_after_cd_session = window.cd_grant_calls;

	// Loading a core without fes.media.atapi-cd on the same FesGpCoreDriver must reset
	// atapi_cd_ so it does not attempt an RW-NC window grant on the next core.
	endpoint.set_capabilities(caps & ~FesComputerCapabilityMediaAtapiCd);
	assert(fixture.runtime.LoadLibraryCore(bare.path, opened_bare.package_id, data.path, "descent").ok());
	assert(!driver.AtapiCdCapable());
	assert(window.cd_grant_calls == grants_after_cd_session);
	assert(!window.cd_granted);
	assert(fixture.runtime.Stop().ok());

	const std::string games = data.path + "/games/";
	const std::string game = games + GameDataNamespace("fes.pc386", "descent");
	assert(unlink((game + "/record.bin").c_str()) == 0 && rmdir(game.c_str()) == 0 && rmdir(games.c_str()) == 0);
}

void TestPc386MidiLaunch()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
		FesComputerCapabilityRtcWallClock;
	mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.verify_reads = 0;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.native.clock.has_local = true;
	fixture.native.clock.local.tm_year = 126;
	fixture.native.clock.local.tm_mday = 1;
	fixture.native.clock.local.tm_wday = 4;
	fixture.native.disk_operations.region.assign(4u << 20, 0xee);
	endpoint.window = &fixture.native.disk_operations.region;
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, data, sf_dir;
	auto manifest = Pc386Manifest();
	for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());

	// Minimal valid SoundFont file is rejected when invalid, accepted when disabled.
	mister::Pc386MidiConfig disabled;
	disabled.enabled = false;
	assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "doom",
		nullptr, nullptr, nullptr, nullptr, &disabled).ok());
	assert(fixture.runtime.Stop().ok());

	mister::Pc386MidiConfig missing;
	missing.enabled = true;
	missing.soundfont_path = sf_dir.path + "/missing.sf2";
	const mister::Error err = fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "doom",
		nullptr, nullptr, nullptr, nullptr, &missing);
	assert(!err.ok());
	assert(err.code == mister::ErrorCode::invalid_request);
	assert(err.phase == "admission");

	// A file with a valid RIFF/sfbk signature but corrupt SoundFont tables must
	// also fail during admission, before replacing any running core.
	const std::string corrupt_sf2 = sf_dir.File("corrupt.sf2", std::string("RIFF\x10\x00\x00\x00sfbk", 12) + std::string(16, 'X'));
	mister::Pc386MidiConfig corrupt;
	corrupt.enabled = true;
	corrupt.soundfont_path = corrupt_sf2;
	const mister::Error cerr = fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "doom",
		nullptr, nullptr, nullptr, nullptr, &corrupt);
	assert(!cerr.ok());
	assert(cerr.code == mister::ErrorCode::invalid_request);
	assert(cerr.phase == "admission");

	const std::string games = data.path + "/games/";
	const std::string game = games + GameDataNamespace("fes.pc386", "doom");
	assert(unlink((game + "/record.bin").c_str()) == 0 && rmdir(game.c_str()) == 0 && rmdir(games.c_str()) == 0);
}

// An input fault, or an execution release lost at launch, leaves the
// computer mailbox poisoned. The fault save realigns it before freezing the
// ATA disk, stores the dirty chunks and the machine record, and reaches idle.
// A declared disk that was never loaded saves the record alone, and a failed
// activation saves the disk but never the record.
void TestPc386DiskFaultSaveRealignsMailbox()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	for (const std::string kind : {"bound disk", "empty disk", "ambiguous release"}) {
		const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
			FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
			FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityMediaAtaDisk |
			FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine |
			FesComputerCapabilityRtcWallClock;
		mister_test::ComputerEndpoint endpoint(caps, {}, "0123456789abcdef0123456789abcdef");
		endpoint.abi_minor = 1;
		endpoint.verify_reads = 0;
		FixedClock clock(100);
		FesGp transport(endpoint, clock);
		FesGpCoreDriver driver(transport);
		IntegratedFixture fixture(&driver);
		fixture.native.clock.has_local = true;
		fixture.native.clock.local.tm_year = 126;
		fixture.native.clock.local.tm_mday = 1;
		fixture.native.clock.local.tm_wday = 4;
		fixture.native.disk_operations.region.assign(4u << 20, 0xee);
		endpoint.window = &fixture.native.disk_operations.region;
		fixture.Start();
		fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
		TempDirectory package, data, media, images;
		auto manifest = Pc386Manifest();
		for (const auto* id : {"fes.memory.hps-ddr", "fes.media.ata-disk"})
			manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
		package.File("manifest.toml", manifest);
		package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
		OpenedCorePackage opened;
		assert(OpenCorePackage(package.path, "", &opened).ok());
		const std::uint32_t size = (2u << 20) + 1536;
		std::string base(size, '\0');
		for (std::uint32_t at = 0; at < size; ++at) base[at] = static_cast<char>(at * 7 + (at >> 11));
		Sha256 hash;
		hash.Update(base.data(), base.size());
		mister::AtaDiskImage disk{images.File("disk.img", base), size, Sha256Hex(hash.Final()), media.path, 4, 16, 63};
		const MediaDataIdentity identity{"fes.pc386", "ultima-vi", disk.base_media_id, 0};
		std::size_t poisoned = 0;
		if (kind == "ambiguous release") {
			endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
				if (poisoned || request.opcode != FesComputerOpcodeExecution || request.argument != FesComputerExecutionRelease)
					return false;
				poisoned = endpoint.requests.size();
				return true;
			};
			assert(!fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi", &disk).ok());
		} else {
			assert(fixture.runtime.LoadLibraryCore(package.path, opened.package_id, data.path, "ultima-vi",
				kind == "bound disk" ? &disk : nullptr).ok());
			const auto generation = fixture.runtime.status().generation;
			if (kind == "bound disk") endpoint.GuestSectorWrite(0, 0x11);
			endpoint.GuestCmosWrite(0x40, 0x6b);
			endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
				if (poisoned || request.opcode != FesComputerOpcodeKeyboardHid) return false;
				poisoned = endpoint.requests.size();
				return true;
			};
			assert(!fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, opened.package_id, generation, mister::KeyboardHidRows{}).ok());
		}
		if (!WaitForState(fixture.runtime, mister::State::idle)) {
			const auto failed = fixture.runtime.status();
			std::fprintf(stderr, "pc386 %s fault state=%u error=%s\n", kind.c_str(),
				static_cast<unsigned>(failed.state), failed.error.message.c_str());
			assert(false);
		}
		endpoint.fail_after_request = {};
		assert(poisoned && !endpoint.disk_frozen);
		bool froze = false, saved_disk = false;
		for (std::size_t at = poisoned; at < endpoint.requests.size(); ++at) {
			const auto& request = endpoint.requests[at];
			froze = froze || (request.opcode == FesComputerOpcodeDiskControl && request.argument == FesComputerDiskControlFreeze);
			saved_disk = saved_disk || (request.opcode == FesComputerOpcodeDiskControl && request.argument == FesComputerDiskControlSaved);
		}
		assert(froze == (kind != "empty disk") && saved_disk == froze);
		std::unique_ptr<AtaDeltaFile> file;
		assert(AtaDeltaFile::Open(media.path, identity, size, &file).ok());
		AtaDiskDelta saved;
		assert(file->Read(&saved).ok());
		assert(saved.chunks.size() == (kind == "bound disk" ? 1u : 0u));
		mister::CoreData record;
		assert(fixture.runtime.InspectCoreData(package.path, opened.package_id, data.path, "ultima-vi", &record).ok());
		if (kind == "ambiguous release")
			assert(record.revision == "absent");
		else
			assert(record.revision != "absent" && record.words[8 + 0x20] == 0x6b);
		file.reset();
		const std::string ns = media.path + "/" + MediaDataNamespace(identity);
		unlink((ns + "/record.bin").c_str());
		for (const auto& entry : saved.chunks) assert(unlink((ns + "/chunk-" + entry.sha256).c_str()) == 0);
		rmdir(ns.c_str());
		const std::string games = data.path + "/games/";
		const std::string game = games + GameDataNamespace("fes.pc386", "ultima-vi");
		unlink((game + "/record.bin").c_str());
		assert(rmdir(game.c_str()) == 0 && rmdir(games.c_str()) == 0);
	}
}

// Pong progress keeps Stop as its only durability boundary: an input fault
// on a persistent library launch idles without capturing the progress.
void TestPongInputFaultDoesNotCapture()
{
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	TempDirectory package, data;
	const auto id = PersistentPackage(&package);
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path).ok());
	assert(fixture.runtime.status().core_data.mode == "persistent");
	const auto generation = fixture.runtime.status().generation;
	gp.live_data = {2, 42};
	events.clear();
	gp.Report(generation, {mister::ErrorCode::io_failed, "pong input fault", "input"});
	assert(WaitForState(fixture.runtime, mister::State::idle));
	assert(Find(events, "driver.capture") == events.size());
	mister::CoreData inspected;
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "", &inspected).ok());
	assert(inspected.revision == "absent");
	assert(rmdir((data.path + "/" + mister::native::CoreDataNamespace("fes.pong")).c_str()) == 0);
}

void TestPcxtLibraryRecordAndSettings()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityPcxtMachine |
		FesComputerCapabilityMediaPcxtFloppy;
	mister_test::ComputerEndpoint endpoint(caps, {{0, {FesComputerPcxtFloppyBytes, FesComputerPcxtFloppyBytes}}},
		"0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, data;
	std::string manifest = Pc386Manifest();
	ReplaceAll(&manifest, "id = \"fes.pc386\"", "id = \"fes.pcxt-dos\"");
	ReplaceAll(&manifest, "id = \"fes.pc386.machine\"", "id = \"fes.pcxt.machine\"");
	ReplaceAll(&manifest, "id = \"fes.rtc.wall-clock\"", "id = \"fes.media.pcxt-floppy\"");
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const std::string id = opened.package_id;
	mister::CoreData inspected;
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "beast-1984", &inspected).ok());
	assert(inspected.revision == "absent" && inspected.layout.id == FesComputerInterfacePcxtMachineID &&
		inspected.words == PcxtMachineDefaults());
	mister::CoreSettingsUpdate update;
	update.pcxt = true;
	update.pcxt_machine.video_card = FesComputerPcxtVideoCardHercules;
	update.pcxt_machine.mono_tint = FesComputerPcxtMonoTintAmber;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "beast-1984", "absent",
		update, &inspected).ok());
	assert(inspected.words == std::vector<std::uint16_t>({2, 2, 0, 0}));
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path, "beast-1984").ok());
	assert(!endpoint.held && fixture.runtime.status().core_data.layout.id == FesComputerInterfacePcxtMachineID);
	assert(endpoint.machine_words == inspected.words);
	assert(fixture.runtime.Stop().ok());

	const std::string games = data.path + "/games/";
	const std::string record_dir = games + GameDataNamespace("fes.pcxt-dos", "beast-1984");
	assert(unlink((record_dir + "/record.bin").c_str()) == 0 && rmdir(record_dir.c_str()) == 0);
	assert(rmdir(games.c_str()) == 0);
}

void TestMachineModelLibraryRecordAndSettings()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardHid |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityPersistenceWords | FesComputerCapabilityMachineModel |
		FesComputerCapabilityMediaZx81Tape;
	mister_test::ComputerEndpoint endpoint(caps, {{0, {1, 16375}}},
		"0123456789abcdef0123456789abcdef");
	endpoint.abi_minor = 1;
	endpoint.model_max = 3;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package, data;
	std::string manifest = Pc386Manifest();
	ReplaceAll(&manifest, "id = \"fes.pc386\"", "id = \"fes.zx81\"");
	ReplaceAll(&manifest, "id = \"fes.pc386.machine\"", "id = \"fes.machine.model\"");
	ReplaceAll(&manifest, "id = \"fes.rtc.wall-clock\"", "id = \"fes.media.zx81-tape\"");
	// The shape of a DE10 family core: a linked ROM and a per-game model.
	const std::string map = "{}\n";
	Sha256 hash;
	hash.Update(map.data(), map.size());
	ReplaceAll(&manifest, "format = 2", "format = 3");
	manifest += "\n[rom]\nid = \"machine-rom\"\nrole = \"firmware\"\nsource_size = 12288\n"
		"file = \"rom-map.json\"\nsize = 3\nsha256 = \"" + Sha256Hex(hash.Final()) + "\"\n";
	package.File("rom-map.json", map);
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const std::string id = opened.package_id;
	mister::CoreData inspected;
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "maze-game", &inspected).ok());
	assert(inspected.revision == "absent" && inspected.layout.id == FesComputerInterfaceMachineModelID &&
		inspected.words == MachineModelDefaults());
	mister::CoreSettingsUpdate update;
	update.pcxt = true;
	assert(!fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "maze-game", "absent",
		update, &inspected).ok());
	update.pcxt = false;
	update.model = true;
	update.machine_model.model = 2;
	update.machine_model.memory = 1;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "maze-game", "absent",
		update, &inspected).ok());
	assert(inspected.words == std::vector<std::uint16_t>({2, 1, 0, 0}));
	mister::CoreROMLink link;
	link.rom_id = opened.descriptor.rom.id;
	link.map_sha256 = opened.descriptor.rom.sha256;
	link.source_sha256 = std::string(64, 'a');
	link.source_size = opened.descriptor.rom.source_size;
	link.programmed_sha256 = opened.descriptor.payload.sha256;
	link.programmed_size = opened.descriptor.payload.size;
	TempDirectory linked;
	const std::string programmed = linked.File("linked.rbf", ReadText(package.path + "/core.rbf"));
	// The record is per game, so a linked load that names none is refused.
	assert(fixture.runtime.LoadROMLibraryCore(package.path, id, data.path, programmed, link).code ==
		mister::ErrorCode::invalid_request);
	assert(fixture.runtime.LoadROMLibraryCore(package.path, id, data.path, programmed, link, nullptr, "maze-game").ok());
	assert(!endpoint.held && fixture.runtime.status().core_data.layout.id == FesComputerInterfaceMachineModelID);
	assert(endpoint.machine_words == inspected.words);
	assert(fixture.runtime.Stop().ok());

	const std::string games = data.path + "/games/";
	const std::string record_dir = games + GameDataNamespace("fes.zx81", "maze-game");
	assert(unlink((record_dir + "/record.bin").c_str()) == 0 && rmdir(record_dir.c_str()) == 0);
	assert(rmdir(games.c_str()) == 0);
}

void TestPersistentReplacementRefreshAndSaveFailureResume()
{
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	TempDirectory a, b, data;
	auto aid = PersistentPackage(&a);
	auto bid = PersistentPackage(&b, "# next compatible version\n");
	mister::CoreData preflight;
	assert(fixture.runtime.InspectCoreData(a.path, aid, data.path, "", &preflight).ok());
	const std::string namespace_path =
		data.path + "/" + mister::native::CoreDataNamespace("fes.pong");
	assert(chmod(namespace_path.c_str(), 0500) == 0);
	const auto before_program = fixture.native.fpga.calls;
	assert(fixture.runtime.LoadLibraryCore(a.path, aid, data.path).code ==
		   mister::ErrorCode::save_failed);
	assert(fixture.native.fpga.calls == before_program && fixture.native.input.open_calls == 0);
	assert(chmod(namespace_path.c_str(), 0700) == 0);
	assert(fixture.runtime.LoadLibraryCore(a.path, aid, data.path).ok());
	assert(gp.restored_data.back() == std::vector<std::uint16_t>({1, 0}));
	gp.live_data = {2, 17};
	assert(fixture.runtime.LoadLibraryCore(b.path, bid, data.path).ok());
	assert(gp.restored_data.back() == std::vector<std::uint16_t>({2, 17}));
	assert(fixture.runtime.status().core_data.mode == "persistent");
	mister::CoreData inspected;
	assert(fixture.runtime.InspectCoreData(b.path, bid, data.path, "", &inspected).ok());
	assert(inspected.paddle_speed == 2 && inspected.best_rally == 17);
	assert(fixture.runtime
			   .UpdateCoreSettings(b.path, bid, data.path, "", inspected.revision, PaddleSpeed(0), &inspected)
			   .code == mister::ErrorCode::busy);
	const std::string dir = data.path + "/" + mister::native::CoreDataNamespace("fes.pong");
	gp.on_capture = [&] { assert(chmod(dir.c_str(), 0500) == 0); };
	gp.live_data = {2, 19};
	const auto generation = fixture.runtime.status().generation;
	const auto programs = fixture.native.fpga.calls;
	events.clear();
	assert(fixture.runtime.Stop().code == mister::ErrorCode::save_failed);
	assert(fixture.runtime.status().generation == generation &&
		   fixture.native.input.HasActiveCallback());
	assert(fixture.native.fpga.calls == programs);
	assert(Find(events, "driver.capture") < Find(events, "driver.resume"));
	assert(events.back() == "driver.buttons");
	assert(Find(events, "driver.quiesce") == events.size());
	assert(chmod(dir.c_str(), 0700) == 0);
	gp.on_capture = {};
	assert(fixture.runtime.InspectCoreData(b.path, bid, data.path, "", &inspected).ok() &&
		   inspected.best_rally == 17);
	gp.live_data = {2, 25};
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.InspectCoreData(b.path, bid, data.path, "", &inspected).ok() &&
		   inspected.best_rally == 25);
	assert(
		fixture.runtime.UpdateCoreSettings(b.path, bid, data.path, "", "absent", PaddleSpeed(0), &inspected).code ==
		mister::ErrorCode::stale_revision);
	auto revision = inspected.revision;
	assert(
		fixture.runtime.UpdateCoreSettings(b.path, bid, data.path, "", revision, PaddleSpeed(0), &inspected).ok() &&
		inspected.best_rally == 25 && inspected.paddle_speed == 0);
	TempDirectory old;
	PopulateFesGpPackage(&old);
	assert(fixture.runtime
			   .InspectCoreData(old.path,
				   "b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0", data.path, "",
				   &inspected)
			   .code == mister::ErrorCode::incompatible_data);
	assert(unlink((dir + "/record.bin").c_str()) == 0);
	assert(rmdir(dir.c_str()) == 0);
}

void TestPersistenceUnsafeResumeRetainsRecoveryOwnership()
{
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	TempDirectory package, data;
	auto id = PersistentPackage(&package);
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path).ok());
	const auto generation = fixture.runtime.status().generation;
	const auto programs = fixture.native.fpga.calls;
	const std::string dir = data.path + "/" + mister::native::CoreDataNamespace("fes.pong");
	gp.live_data = {2, 17};
	gp.on_capture = [&] { assert(chmod(dir.c_str(), 0500) == 0); };
	gp.resume_error = {mister::ErrorCode::io_failed, "ambiguous resume", "core_data"};
	events.clear();
	auto error = fixture.runtime.Stop();
	assert(error.code == mister::ErrorCode::idle_failed && error.phase == "recovery");
	const auto status = fixture.runtime.status();
	assert(status.state == mister::State::reboot_required && status.generation == generation &&
		   status.package_id == id && status.core_data.mode == "persistent");
	assert(fixture.native.fpga.calls == programs && !fixture.native.input.HasActiveCallback());
	assert(Find(events, "driver.quiesce") == events.size());
	mister::CoreData inspected;
	assert(fixture.runtime.UpdateCoreSettings(package.path, id, data.path, "", "absent", PaddleSpeed(0), &inspected)
			   .code == mister::ErrorCode::busy);
	assert(chmod(dir.c_str(), 0700) == 0);
	assert(rmdir(dir.c_str()) == 0);
}
void TestPersistenceContractAdmissionAndVolatileIsolation()
{
	std::vector<std::string> events;
	RecordingDriver gp(events);
	IntegratedFixture fixture(&gp);
	fixture.Start();
	const auto capabilities = fixture.native.hardware.capabilities();
	assert(std::is_sorted(capabilities.abis[0].interfaces.begin(),
		capabilities.abis[0].interfaces.end(),
		[](const mister::SupportedInterface& a, const mister::SupportedInterface& b) {
			return a.id < b.id;
		}));
	TempDirectory package, data, old;
	auto id = PersistentPackage(&package);
	PopulateFesGpPackage(&old);
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, id, &opened).ok());
	auto incomplete = opened.descriptor;
	incomplete.interfaces.pop_back();
	assert(!mister::native::CheckCoreCompatibility(incomplete).ok());
	auto multiple = opened.descriptor;
	multiple.interfaces.push_back(multiple.interfaces.back());
	assert(!mister::native::CheckCoreCompatibility(multiple).ok());
	assert(fixture.runtime.LoadLibraryCore(package.path, id, data.path).ok());
	mister::CoreData inspected;
	assert(fixture.runtime
			   .InspectCoreData(old.path,
				   "b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0", data.path, "",
				   &inspected)
			   .code == mister::ErrorCode::incompatible_data);
	gp.live_data = {2, 17};
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "", &inspected).ok());
	auto revision = inspected.revision;
	assert(fixture.runtime.LoadCore(package.path, id).ok());
	assert(fixture.runtime.status().core_data.mode == "volatile");
	gp.live_data = {0, 99};
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.InspectCoreData(package.path, id, data.path, "", &inspected).ok() &&
		   inspected.revision == revision && inspected.best_rally == 17);
	const std::string dir = data.path + "/" + mister::native::CoreDataNamespace("fes.pong");
	assert(unlink((dir + "/record.bin").c_str()) == 0);
	assert(rmdir(dir.c_str()) == 0);
}

} // namespace

// Model the endpoint readiness gate, rather than acknowledging premature release.
// Other protocol responses remain scripted; this is not a second stream codec.
class MediaReadyGate final : public mister::native::Mmio {
public:
	mister_test::FakeMmio scripted;
	bool ready = false;
	bool reset_held = true;
	unsigned releases = 0;
	mister::Error Write32(std::uint32_t address, std::uint32_t value) override
	{
		request_ = value;
		return scripted.Write32(address, value);
	}
	mister::Error Read32(std::uint32_t address, std::uint32_t* value) override
	{
		using namespace mister::native::generated;
		auto error = scripted.Read32(address, value);
		if (!error.ok()) return error;
		const bool toggle = (request_ & FesGpRequestMask) != 0;
		if (((*value & FesGpAckMask) != 0) != toggle) return {};
		const auto opcode = (request_ & FesGpOpcodeMask) >> 24;
		const auto argument = request_ & FesGpArgumentMask;
		if (opcode == FesSimpleComputerOpcodeExecution &&
			argument == FesSimpleComputerExecutionRelease && !ready)
			*value = (*value & ~FesGpResponseMask) | FesGpErrorMask |
				FesSimpleComputerErrorInvalidState;
		if (toggle == applied_toggle_) return {};
		applied_toggle_ = toggle;
		if (*value & FesGpErrorMask) return {};
		if (opcode == FesSimpleComputerOpcodeMediaStreamBegin ||
			opcode == FesSimpleComputerOpcodeMediaStreamAbort) ready = false;
		if (opcode == FesSimpleComputerOpcodeMediaStreamCommit) ready = true;
		if (opcode == FesSimpleComputerOpcodeExecution) {
			reset_held = argument == FesSimpleComputerExecutionHoldReset;
			if (!reset_held) ++releases;
		}
		return {};
	}
private:
	std::uint32_t request_ = 0;
	bool applied_toggle_ = false;
};

void TestNativeStreamSnapshotSizeCleanupAndObservedCapabilities()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	for (const bool controller_ports : {false, true}) {
	MediaReadyGate endpoint;
	auto& mmio = endpoint.scripted;
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	Fixture fixture(&driver);
	TempDirectory package;
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.simple-game", controller_ports ? "fes.application" : "fes.simple-computer");
	ReplaceAll(&manifest, "fes.gamepad", controller_ports ? "fes.gamepad.ports" : "fes.keyboard");
	if (controller_ports)
		manifest += "\n[[interfaces]]\nid = \"fes.keypad.ports\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest += "\n[[interfaces]]\nid = \"fes.media.blob\"\nmajor = 1\nminor = 0\nrequired = true\n"
		"\n[[interfaces]]\nid = \"fes.media.blob-stream\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	std::unique_ptr<mister::AdmittedCorePackage> admitted;
	assert(fixture.hardware.AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
	assert(fixture.hardware.capabilities().media_stream.interface.id.empty());
	auto words = FesGpIdentityWords();
	words[FesGpIdentityAbiTagIndex] = controller_ports ? FesApplicationAbiTag : FesSimpleComputerAbiTag;
	words[FesGpIdentityCapabilitiesIndex] = controller_ports ? 110 : 15;
	ScriptFesGpIdentity(&mmio, words);
	bool toggle = false;
	auto reply = [&](std::uint16_t value = 0, bool failed = false) {
		toggle = !toggle;
		PushFesGpResponse(&mmio, toggle, value, failed);
	};
	for (auto value : {1, 0, 32768, 0, 512}) reply(value);
	for (unsigned i = 0; i < 9u; ++i) reply(); // neutral inputs + hold
	const auto activated = fixture.hardware.LoadCore(std::move(admitted), 1);
	if (!activated.error.ok()) fprintf(stderr, "fresh stream activation: %s\n", activated.error.message.c_str());
	assert(activated.error.ok());
	assert(endpoint.reset_held && !endpoint.ready && endpoint.releases == 0);
	const auto capacity = fixture.hardware.capabilities().media_stream;
	assert(capacity.interface.id == "fes.media.blob-stream");
	assert(capacity.min_bytes == 1 && capacity.max_bytes == 32768 && capacity.chunk_bytes == 512);
	const auto media = package.File("media", "123");
	const auto before = mmio.writes.size();
	assert(!fixture.hardware.LoadComputerMediaStream(media, 4).ok());
	assert(!fixture.hardware.LoadComputerMediaStream(media, 32769).ok());
	for (const auto& path : {package.path + "/missing", package.path + "/missing/media", package.path}) {
		const auto admission = fixture.hardware.LoadComputerMediaStream(path, 3);
		assert(admission.code == mister::ErrorCode::io_failed);
		assert(admission.phase == "request");
		assert(mmio.writes.size() == before); // no hold, transfer or Abort on admission failure
	}
	assert(mmio.writes.size() == before);
	for (unsigned i = 0; i < (controller_ports ? 16u : 12u); ++i) reply();
	assert(fixture.hardware.LoadComputerMediaStream(media, 3).ok());
	assert(mmio.writes.size() == before + (controller_ports ? 32 : 24));
	assert(!endpoint.reset_held && endpoint.ready && endpoint.releases == 1);
	if (controller_ports) {
		// The real native path snapshots and sends all 64 chunks, including upper ROM.
		const auto full_media = package.File("full-media", std::string(32768, 'x'));
		for (unsigned i = 0; i < 11 + 64 * (3 + 256); ++i) reply();
		assert(fixture.hardware.LoadComputerMediaStream(full_media, 32768).ok());
		assert(!endpoint.reset_held && endpoint.ready && endpoint.releases == 2);
		reply(); reply();
		assert(driver.SetController(1, 0x20, 0x800, 10000).ok());
	}
	// A rejected Commit (including endpoint CRC failure) must never release media.
	const auto releases_before_rejection = endpoint.releases;
	for (unsigned i = 0; i < (controller_ports ? 14u : 10u); ++i) reply();
	reply(4, true);
	reply(); // bounded Abort
	assert(!fixture.hardware.LoadComputerMediaStream(media, 3).ok());
	assert(endpoint.reset_held && !endpoint.ready);
	assert(endpoint.releases == releases_before_rejection);
	// Explicit data rejection causes one independently acknowledged Abort, no release.
	for (unsigned i = 0; i < (controller_ports ? 12u : 8u); ++i) reply();
	reply(4, true);
	reply();
	auto error = fixture.hardware.LoadComputerMediaStream(media, 3);
	assert(!error.ok() && error.phase == "input");
	assert(((mmio.writes.back().value >> 24) & 127) == FesSimpleComputerOpcodeMediaStreamAbort);
	for (unsigned i = 0; i < (controller_ports ? 16u : 12u); ++i) reply();
	assert(fixture.hardware.LoadComputerMediaStream(media, 3).ok());
	// Abort failure retains pending ownership; retry cannot send Begin or legacy data.
	for (unsigned i = 0; i < (controller_ports ? 12u : 8u); ++i) reply();
	reply(4, true);
	reply(4, true);
	error = fixture.hardware.LoadComputerMediaStream(media, 3);
	assert(!error.ok() && error.phase == "recovery");
	const auto failed = mmio.writes.size();
	assert(!driver.LoadMedia({1}, 10000).ok());
	assert(mmio.writes.size() == failed);
	// Explicit Stop can establish a new programmed session outside the stream path.
	if (controller_ports) for (unsigned i = 0; i < 4; ++i) reply();
	reply(); // outgoing hold reset
	assert(fixture.hardware.LoadIdle().error.ok());
	assert(fixture.hardware.capabilities().media_stream.interface.id.empty());
	}
}

void TestFormat3InspectionAndLoadGateBeforeMutation()
{
	std::vector<std::string> driver_events;
	RecordingDriver driver(driver_events);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	TempDirectory outgoing;
	PopulateFesGpPackage(&outgoing);
	mister::native::OpenedCorePackage base;
	assert(mister::native::OpenCorePackage(outgoing.path, "", &base).ok());
	assert(fixture.runtime.LoadCore(outgoing.path, base.package_id).ok());
	const auto before = fixture.runtime.status();
	fixture.native.events.clear();
	driver_events.clear();
	TempDirectory package;
	const std::string map = "{}\n";
	mister::native::Sha256 hash;
	hash.Update(map.data(), map.size());
	std::string manifest = base.manifest_bytes;
	ReplaceAll(&manifest, "format = 2", "format = 3");
	manifest += "\n[rom]\nid = \"bios.main\"\nrole = \"firmware\"\nsource_size = 8192\n"
		"file = \"rom-map.json\"\nsize = 3\nsha256 = \"" +
		mister::native::Sha256Hex(hash.Final()) + "\"\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText(outgoing.path + "/core.rbf"));
	package.File("rom-map.json", map);
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	mister::CorePackageInspection inspection;
	assert(fixture.runtime.InspectCore(package.path, opened.package_id, &inspection).ok());
	assert(inspection.descriptor.format == 3 && inspection.compatible);
	assert(inspection.compatibility_error.ok());
	assert(fixture.runtime.LoadCore(package.path, opened.package_id).code == mister::ErrorCode::unsupported_abi);
	assert(fixture.runtime.LoadInitializedCore(package.path, opened.package_id,
		outgoing.path + "/core.rbf", base.descriptor.payload.sha256).code == mister::ErrorCode::unsupported_abi);
	assert(driver_events.empty());
	assert(std::all_of(fixture.native.events.begin(), fixture.native.events.end(),
		[](const std::string& event) { return event.find("artifact.open:") == 0; }));
	assert(fixture.runtime.status().generation == before.generation);
	assert(fixture.runtime.status().active_package.package_id == before.active_package.package_id);
	mister::CoreROMLink link;
	link.rom_id = opened.descriptor.rom.id;
	link.map_sha256 = opened.descriptor.rom.sha256;
	link.source_sha256 = std::string(64, 'a');
	link.source_size = opened.descriptor.rom.source_size;
	link.programmed_sha256 = base.descriptor.payload.sha256;
	link.programmed_size = base.descriptor.payload.size;
	const std::string programmed = outgoing.path + "/core.rbf";
	for (unsigned mismatch = 0; mismatch < 6; ++mismatch) {
		auto bad = link;
		if (mismatch == 0) bad.rom_id = "other";
		if (mismatch == 1) bad.map_sha256 = std::string(64, 'b');
		if (mismatch == 2) bad.source_size++;
		if (mismatch == 3) bad.source_sha256 = std::string(64, 'A');
		if (mismatch == 4) bad.programmed_sha256 = std::string(64, 'b');
		if (mismatch == 5) bad.programmed_size++;
		assert(!fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, bad).ok());
		assert(driver_events.empty());
		assert(std::all_of(fixture.native.events.begin(), fixture.native.events.end(),
			[](const std::string& event) { return event.find("artifact.open:") == 0; }));
		assert(fixture.runtime.status().generation == before.generation);
	}
	assert(!fixture.runtime.LoadROMCore(outgoing.path, base.package_id, programmed, link).ok());
	assert(driver_events.empty());
	assert(std::all_of(fixture.native.events.begin(), fixture.native.events.end(),
		[](const std::string& event) { return event.find("artifact.open:") == 0; }));
	std::unique_ptr<mister::AdmittedCorePackage> unbound;
	assert(fixture.native.hardware.AdmitCorePackage(package.path, opened.package_id, &unbound).ok());
	assert(fixture.native.hardware.AttachProgrammedBitstream(unbound.get(), programmed, link.programmed_sha256).ok());
	const auto rejected = fixture.native.hardware.LoadCore(std::move(unbound), 99);
	assert(!rejected.error.ok() && !rejected.mutation_attempted);
	assert(driver_events.empty());
	assert(std::all_of(fixture.native.events.begin(), fixture.native.events.end(),
		[](const std::string& event) { return event.find("artifact.open:") == 0; }));
	assert(fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, link).ok());
	assert(fixture.runtime.status().active_package.rom_link.source_sha256 == link.source_sha256);
	assert(fixture.runtime.status().capabilities.rom_linking == 1);
	fixture.native.events.clear(); driver_events.clear();
	for (bool append : {false, true}) {
		TempDirectory linked;
		const auto linked_path = linked.File("linked.rbf", ReadText(programmed));
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(fixture.native.hardware.AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
		assert(fixture.native.hardware.AttachROMBitstream(admitted.get(), linked_path, link).ok());
		fixture.native.events.clear();
		int fd = open(linked_path.c_str(), O_WRONLY);
		assert(fd >= 0);
		assert(pwrite(fd, "!", 1, append ? link.programmed_size : 0) == 1);
		assert(close(fd) == 0);
		const auto result = fixture.native.hardware.LoadCore(std::move(admitted), 99);
		assert(!result.error.ok() && !result.mutation_attempted);
		assert(driver_events.empty());
		assert(std::all_of(fixture.native.events.begin(), fixture.native.events.end(),
			[](const std::string& event) { return event.find("artifact.open:") == 0; }));
	}
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.status().active_package.rom_link.rom_id.empty());
}

void TestFormat4TwoSourceAdmissionBeforeMutation()
{
	std::vector<std::string> driver_events;
	RecordingDriver driver(driver_events);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	TempDirectory base;
	PopulateFesGpPackage(&base);
	mister::native::OpenedCorePackage opened_base;
	assert(mister::native::OpenCorePackage(base.path, "", &opened_base).ok());
	const std::string map = "{}\n";
	mister::native::Sha256 map_hash;
	map_hash.Update(map.data(), map.size());
	std::string manifest = opened_base.manifest_bytes;
	ReplaceAll(&manifest, "format = 2", "format = 4");
	manifest += "\n[[roms]]\nid = \"coleco-bios\"\nrole = \"firmware\"\nsource_size = 1024\nsource_offset = 0\n"
		"\n[[roms]]\nid = \"coleco-cart\"\nrole = \"cartridge\"\nsource_size = 1024\nsource_offset = 1024\n"
		"\n[rom_map]\nfile = \"rom-map.json\"\nsize = 3\nsha256 = \"" +
		mister::native::Sha256Hex(map_hash.Final()) + "\"\n";
	TempDirectory package;
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText(base.path + "/core.rbf"));
	package.File("rom-map.json", map);
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(package.path, "", &opened).ok());
	assert(opened.descriptor.format == 4 && opened.descriptor.roms.size() == 2);
	assert(fixture.runtime.LoadCore(package.path, opened.package_id).code == mister::ErrorCode::unsupported_abi);
	assert(fixture.runtime.LoadInitializedCore(package.path, opened.package_id,
		base.path + "/core.rbf", opened_base.descriptor.payload.sha256).code == mister::ErrorCode::unsupported_abi);
	assert(driver_events.empty());
	mister::CoreROMLinks links;
	links.map_sha256 = opened.descriptor.rom_map.sha256;
	links.programmed_sha256 = opened_base.descriptor.payload.sha256;
	links.programmed_size = opened_base.descriptor.payload.size;
	links.sources = {{"coleco-bios", "firmware", std::string(64, 'a'), 1024},
		{"coleco-cart", "cartridge", std::string(64, 'b'), 1024}};
	const std::string programmed = base.path + "/core.rbf";
	// Exercise the actual production adapter as well as the native test fixture.
	// Admission and attachment retain files without touching physical devices.
	mister_test::CaptureLog production_log;
	std::unique_ptr<mister::Hardware> production;
	assert(CreateKnownProductionHardware(production_log, &production).ok());
	std::unique_ptr<mister::AdmittedCorePackage> retained;
	assert(fixture.native.hardware.AdmitCorePackage(package.path, opened.package_id, &retained).ok());
	assert(production->AttachROMsBitstream(retained.get(), programmed, links).ok());
	assert(production->RecheckProgrammedBitstream(retained.get()).ok());
	for (unsigned mismatch = 0; mismatch < 6; ++mismatch) {
		auto bad = links;
		if (mismatch == 0) bad.sources.pop_back();
		if (mismatch == 1) bad.sources[0].id = "wrong";
		if (mismatch == 2) bad.sources[1].source_size++;
		if (mismatch == 3) bad.sources[0].source_sha256 = std::string(64, 'A');
		if (mismatch == 4) bad.map_sha256 = std::string(64, 'c');
		if (mismatch == 5) bad.programmed_sha256 = std::string(64, 'd');
		assert(!fixture.runtime.LoadROMsCore(package.path, opened.package_id, programmed, bad).ok());
		assert(driver_events.empty());
	}
	assert(fixture.runtime.LoadROMsCore(package.path, opened.package_id, programmed, links).ok());
	assert(fixture.runtime.status().active_package.rom_links.sources.size() == 2);
	assert(fixture.runtime.Stop().ok());
}

std::string ComputerManifest()
{
	std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "fes.simple-game", "fes.computer");
	ReplaceAll(&manifest, "id = \"fes.gamepad\"", "id = \"fes.keyboard.hid\"");
	for (const auto* id : {"fes.gamepad.ports", "fes.audio.pcm-s16-stereo-48k", "fes.media.apple2-floppy"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id +
			"\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest += "\n[[interfaces]]\nid = \"fes.expansion.apple2-bus\"\nmajor = 1\nminor = 0\nrequired = false\n";
	return manifest;
}

void AssertComputerABIVersions(const mister::Capabilities& capabilities)
{
	bool computer_10 = false;
	bool computer_11 = false;
	for (const auto& abi : capabilities.abis) {
		if (abi.id != "fes.computer" || abi.major != 1) continue;
		computer_10 = computer_10 || abi.minor == 0;
		computer_11 = computer_11 || abi.minor == 1;
	}
	assert(computer_10 && computer_11);
}

std::string ComputerDisk(std::size_t size)
{
	std::string bytes(size, '\0');
	for (std::size_t i = 0; i < size; ++i)
		bytes[i] = static_cast<char>((i * 13u + (i >> 9)) & 0xffu);
	return bytes;
}

void TestGeometryDiskBaseAdmissionAndRestoredLength()
{
    using namespace mister::native;using namespace mister::native::generated;
    for(bool extension:{false,true}) {
        const auto caps=31-16+FesComputerCapabilityMediaAtariStFloppy+FesComputerCapabilityMediaAtariStFloppyWrite+(extension?FesComputerCapabilityMediaAtariStFloppyGeometry:0);
        mister_test::ComputerEndpoint endpoint(caps,{{0,{extension?368640u:737280u,extension?839680u:737280u}}},"0123456789abcdef0123456789abcdef");
        FixedClock clock(100);FesGp transport(endpoint,clock);FesGpCoreDriver driver(transport);
        IntegratedFixture fixture(&driver);fixture.Start();fixture.native.fpga.on_program=[&]{endpoint.Reset();};
        TempDirectory package,media,storage;
        auto manifest=ComputerManifest();ReplaceAll(&manifest,"fes.pong","fes.atari-st");ReplaceAll(&manifest,"fes.media.apple2-floppy","fes.media.atari-st-floppy");ReplaceAll(&manifest,"fes.expansion.apple2-bus","fes.expansion.atari-st-bus");
        manifest+="\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n";
        if(extension) manifest+="\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-geometry\"\nmajor = 1\nminor = 0\nrequired = true\n";
        package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
        OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
        assert(fixture.runtime.LoadCore(package.path,opened.package_id).ok());const auto generation=fixture.runtime.status().generation;
        AssertComputerABIVersions(fixture.runtime.status().capabilities);
        if (!extension) RecordLiveComputerStatus(fixture.runtime.status());
        auto bytes=ComputerDisk(409600);
        const auto path=media.File("disk.st",bytes);
        Sha256 hash;hash.Update(bytes.data(),bytes.size());
        mister::MediaDataBinding binding{"atari-st-demo",Sha256Hex(hash.Final()),0};
        MediaDataIdentity identity{"fes.atari-st",binding.game_id,binding.base_media_id,0};
        const auto before=endpoint.requests.size();
        auto error=fixture.runtime.InsertLibraryMedia(path,opened.package_id,generation,0,409600,storage.path,binding);
        assert(error.ok()==extension);
        if(!extension) {for(std::size_t i=before;i<endpoint.requests.size();++i) assert(endpoint.requests[i].opcode!=FesComputerOpcodeMediaBegin);continue;}
        assert(endpoint.unit(0).data.size()==409600);
        // A size that is no layout fails without replacing/saving the guest disk.
        const auto badpath=media.File("bad.st",ComputerDisk(409600+512));
        const auto stable=endpoint.requests.size();
        assert(!fixture.runtime.InsertMedia(badpath,opened.package_id,generation,0,409600+512).ok());
        assert(endpoint.requests.size()==stable);
        // The boot sector, as made and as the guest changes it, says nothing of
        // the layout: that is the byte length's.
        endpoint.unit(0).data[24]=0;endpoint.dirty=true;
        assert(fixture.runtime.SaveMedia(opened.package_id,generation,0).ok());
        assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,generation,0,409600,storage.path,binding).ok());
        assert(endpoint.unit(0).data[24]==0);
        assert(fixture.runtime.EjectMedia(opened.package_id,generation,0).ok());
        std::unique_ptr<MediaDataFile> file;assert(MediaDataFile::Open(storage.path,identity,&file).ok());
        MediaDiskRecord record;assert(file->Read(&record).ok());record.bytes.resize(839680);
        assert(file->Persist(record,record.revision,nullptr).ok());
        const auto untouched=endpoint.requests.size();
        assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,generation,0,409600,storage.path,binding).code==mister::ErrorCode::incompatible_data);
        assert(endpoint.requests.size()==untouched);
        file.reset();const auto ns=storage.path+"/"+MediaDataNamespace(identity);
        assert(unlink((ns+"/record.bin").c_str())==0);assert(rmdir(ns.c_str())==0);
    }
}

void TestC64DiskAndTapeLifecycle()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const auto caps = 15u | FesComputerCapabilityMediaC64Disk | FesComputerCapabilityMediaC64DiskWrite |
		FesComputerCapabilityMediaC64Tape | FesComputerCapabilityMemoryHpsDdr;
	const auto size = FesComputerC64DiskBytes;
	mister_test::ComputerEndpoint endpoint(caps,
		{{0, {size, size}}, {1, {FesComputerC64TapeMinBytes, FesComputerC64TapeMaxBytes}}},
		"0123456789abcdef0123456789abcdef", FesComputerExtendedAbiMinor);
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	std::string manifest = ComputerManifest();
	ReplaceAll(&manifest, "id = \"fes.computer\"\nmajor = 1\nminor = 0",
		"id = \"fes.computer\"\nmajor = 1\nminor = 1");
	ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.c64-disk");
	ReplaceAll(&manifest, "fes.expansion.apple2-bus", "fes.expansion.c64-bus");
	ReplaceAll(&manifest, "fes.pong", "fes.c64");
	for (const auto* id : {"fes.memory.hps-ddr", "fes.media.c64-disk-write", "fes.media.c64-tape"})
		manifest += std::string("\n[[interfaces]]\nid = \"") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	TempDirectory package, media, storage;
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	const auto& id = opened.package_id;
	assert(fixture.runtime.LoadCore(package.path, id).ok());
	const auto generation = fixture.runtime.status().generation;
	const auto base = ComputerDisk(size);
	const auto disk = media.File("blank.d64", base);
	Sha256 hash;
	hash.Update(base.data(), base.size());
	mister::MediaDataBinding binding;
	binding.game_id = "basic-lab";
	binding.base_media_id = Sha256Hex(hash.Final());
	binding.unit = 0;
	auto mount = [&] { return fixture.runtime.InsertLibraryMedia(disk, id, generation, 0, size, storage.path, binding); };
	assert(mount().ok());
	auto changed = endpoint.unit(0).data;
	changed.back() ^= 0x5a;
	endpoint.unit(0).data = changed;
	endpoint.dirty = true;
	const std::string image("C64-TAPE-RAW\1\0\0\0\4\0\0\0\0\0\1\0", 24);
	const auto tape = media.File("hello.tap", image);
	assert(fixture.runtime.InsertMedia(tape, id, generation, 1, image.size()).ok());
	assert(endpoint.dirty && endpoint.unit(0).data == changed && endpoint.unit(1).state == 3);
	RecordLiveComputerStatus(fixture.runtime.status());
	auto truncated = image.substr(0, 23);
	truncated[16] = 3;
	const auto bad = media.File("truncated.tap", truncated);
	assert(fixture.runtime.InsertMedia(bad, id, generation, 1, truncated.size()).code == mister::ErrorCode::invalid_request);
	assert(endpoint.unit(1).state == 3 && endpoint.unit(1).data.size() == image.size());
	assert(fixture.runtime.EjectMedia(id, generation, 1).ok());
	assert(endpoint.dirty && endpoint.unit(0).data == changed && endpoint.unit(1).state == 1);
	auto units = fixture.runtime.status().capabilities.media_units;
	assert(units.size() == 2 && units[0].persistence_mode == "persistent" && !units[1].saveable);
	assert(fixture.runtime.SaveMedia(id, generation, 0).ok());
	assert(!endpoint.dirty && !endpoint.frozen);
	assert(fixture.runtime.EjectMedia(id, generation, 0).ok());
	assert(mount().ok() && endpoint.unit(0).data == changed);
	assert(ReadText(disk) == base);
	assert(fixture.runtime.EjectMedia(id, generation, 0).ok());
	const MediaDataIdentity identity{"fes.c64", binding.game_id, binding.base_media_id, 0};
	const auto ns = storage.path + "/" + MediaDataNamespace(identity);
	assert(unlink((ns + "/record.bin").c_str()) == 0);
	assert(rmdir(ns.c_str()) == 0);
}

void TestWritableLibraryDiskCaptureRestoreAndFailedSave()
{
    using namespace mister::native;using namespace mister::native::generated;
    mister_test::ComputerEndpoint endpoint(31-16+FesComputerCapabilityMediaAtariStFloppy+FesComputerCapabilityMediaAtariStFloppyWrite,
        {{0,{737280,737280}}},"0123456789abcdef0123456789abcdef");
    FixedClock clock(100);FesGp transport(endpoint,clock);FesGpCoreDriver driver(transport);
    IntegratedFixture fixture(&driver);fixture.Start();fixture.native.fpga.on_program=[&]{endpoint.Reset();};
    TempDirectory package,media,storage;
    std::string manifest=ComputerManifest();ReplaceAll(&manifest,"fes.pong","fes.atari-st");ReplaceAll(&manifest,"fes.media.apple2-floppy","fes.media.atari-st-floppy");ReplaceAll(&manifest,"fes.expansion.apple2-bus","fes.expansion.atari-st-bus");
    manifest+="\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n";
    package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
    OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
    const std::string original=ComputerDisk(737280),path=media.File("disk.st",original);Sha256 hash;hash.Update(original.data(),original.size());
    mister::MediaDataBinding binding;binding.game_id="atari-st-desktop";binding.base_media_id=Sha256Hex(hash.Final());binding.unit=0;
    MediaDataIdentity identity{"fes.atari-st",binding.game_id,binding.base_media_id,0};
    std::unique_ptr<MediaDataFile> record;assert(MediaDataFile::Open(storage.path,identity,&record).ok());
    assert(fixture.runtime.LoadCore(package.path,opened.package_id).ok());auto gen=fixture.runtime.status().generation;
    // Busy replacement is a completed rejection. The guest may finish its
    // write before any cleanup could run; never eject the unchanged raw disk.
    assert(fixture.runtime.InsertMedia(path,opened.package_id,gen,0,737280).ok());
    const auto old_bytes=endpoint.unit(0).data;
    auto replacement=original;replacement[1234]^=0x5a;
    const auto replacement_path=media.File("replacement.st",replacement);
    endpoint.write_busy=true;bool rejected_begin=false;
    endpoint.fail_after_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaBegin&&request.index==0){
            rejected_begin=true;endpoint.write_busy=false;
        }
        return false;
    };
    const auto rejected_at=endpoint.requests.size();
    const auto rejected_insert=fixture.runtime.InsertMedia(replacement_path,opened.package_id,gen,0,737280);
    assert(rejected_insert.message=="FES GP command rejected with response 4");
    endpoint.fail_after_request={};
    assert(rejected_begin&&endpoint.requests.size()==rejected_at+6+1);
    assert(endpoint.requests.back().opcode==FesComputerOpcodeMediaBegin);
    assert(endpoint.unit(0).state==3&&endpoint.unit(0).data==old_bytes&&!endpoint.held);
    auto unchanged=fixture.runtime.status();
    assert(unchanged.generation==gen&&unchanged.active_package.package_id==opened.package_id);
    assert(unchanged.capabilities.media_units[0].state==mister::MediaUnitState::ready);
    assert(unchanged.capabilities.media_units[0].persistence_mode=="volatile");
    endpoint.write_busy=true;const auto eject_at=endpoint.requests.size();
    const auto rejected_eject=fixture.runtime.EjectMedia(opened.package_id,gen,0);
    assert(rejected_eject.code==mister::ErrorCode::busy&&rejected_eject.message=="media unit eject is busy");
    assert(endpoint.requests.size()==eject_at+1&&endpoint.unit(0).data==old_bytes&&endpoint.unit(0).state==3);
    assert(fixture.runtime.status().generation==gen&&fixture.runtime.status().capabilities.media_units[0].state==mister::MediaUnitState::ready);
    endpoint.write_busy=false;
    assert(fixture.runtime.InsertMedia(replacement_path,opened.package_id,gen,0,737280).ok());
    assert(std::string(endpoint.unit(0).data.begin(),endpoint.unit(0).data.end())==replacement);
    auto invalid=binding;invalid.base_media_id=std::string(64,'a');const auto before=endpoint.requests.size();
    assert(!fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,invalid).ok());assert(endpoint.requests.size()==before);
    assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding).ok());
    assert(fixture.runtime.status().capabilities.media_units[0].persistence_mode=="persistent");
    // A clean first insertion is still frozen and captured before destruction.
    auto changed=endpoint.unit(0).data;changed[512]^=0x5a;changed[737279]^=0xe3;endpoint.unit(0).data=changed;endpoint.dirty=false;
    const auto capture_start=endpoint.requests.size();assert(fixture.runtime.SaveMedia(opened.package_id,gen,0).ok());
    assert(endpoint.requests[capture_start].opcode==FesComputerOpcodeMediaSnapshotControl&&endpoint.requests[capture_start].argument==FesComputerMediaSnapshotFreeze);
    assert(!endpoint.frozen&&!endpoint.held&&endpoint.unit(0).data==changed);
    MediaDiskRecord saved;assert(record->Read(&saved).ok()&&saved.bytes==changed&&saved.revision!="absent");
    const auto frozen_end=endpoint.requests.size();assert(fixture.runtime.EjectMedia(opened.package_id,gen,0).ok());
    assert(endpoint.unit(0).state==1&&fixture.runtime.status().core_data.mode=="volatile");
    for(std::size_t at=frozen_end;at<endpoint.requests.size();++at)
        assert(!(endpoint.requests[at].opcode==FesComputerOpcodeMediaSnapshotControl&&endpoint.requests[at].argument==FesComputerMediaSnapshotResume));
    assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding).ok());assert(endpoint.unit(0).data==changed);

    // A completed Eject rejection changes no image. Resume and observe the
    // same bound disk; a response-lost accepted Eject instead retires it.
    bool rejected=false;
    endpoint.lose_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaEject&&!rejected){endpoint.saved=false;rejected=true;}
        return false;
    };
    assert(fixture.runtime.EjectMedia(opened.package_id,gen,0).code==mister::ErrorCode::save_failed);
    endpoint.lose_request={};assert(rejected&&!endpoint.frozen&&endpoint.unit(0).data==changed);
    assert(fixture.runtime.status().core_data.mode=="persistent"&&fixture.runtime.status().generation==gen);
    bool lost=false;endpoint.fail_after_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaEject&&!lost){lost=true;return true;}return false;
    };
    assert(fixture.runtime.EjectMedia(opened.package_id,gen,0).code==mister::ErrorCode::save_failed);
    endpoint.fail_after_request={};assert(lost&&endpoint.unit(0).state==1);
    assert(fixture.runtime.status().core_data.mode=="volatile"&&fixture.runtime.status().capabilities.media_units[0].persistence_mode=="volatile");
    assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding).ok());

    // A lost read response before Begin never changed the image. Neither raw
    // nor library replacement may eject it or drop its binding; recovery
    // realigns the mailbox and resumes that same owned disk.
    for(bool library:{false,true}) {
        bool failed=false,unexpected_eject=false;
        endpoint.fail_after_request=[&](const mister_test::ComputerEndpoint::Request& request){
            if(request.opcode==FesComputerOpcodeMediaInfo&&!failed){failed=true;return true;}return false;
        };
        endpoint.lose_request=[&](const mister_test::ComputerEndpoint::Request& request){
            if(request.opcode==FesComputerOpcodeMediaEject){unexpected_eject=true;}
            return false;
        };
        const auto error=library?fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding):fixture.runtime.InsertMedia(path,opened.package_id,gen,0,737280);
        endpoint.fail_after_request={};endpoint.lose_request={};
        assert(error.code==mister::ErrorCode::save_failed&&failed&&!unexpected_eject);
        assert(fixture.runtime.status().state==mister::State::running_development&&fixture.runtime.status().generation==gen);
        assert(fixture.runtime.status().capabilities.media_units[0].game_id==binding.game_id&&!endpoint.frozen&&endpoint.unit(0).data==changed);
    }

    // Directory sync can fail after a complete rename. Retain the visible
    // revision without claiming durability, then admit new guest writes on
    // an explicit retry rather than calling our own revision concurrent.
#if defined(__linux__)
    endpoint.unit(0).data[3000]^=0x21;
    bool armed=false;endpoint.lose_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaSnapshotControl&&request.argument==FesComputerMediaSnapshotFreeze&&!armed){fail_media_directory_sync=true;armed=true;}
        return false;
    };
    assert(fixture.runtime.SaveMedia(opened.package_id,gen,0).code==mister::ErrorCode::save_failed);
    endpoint.lose_request={};assert(armed&&!fail_media_directory_sync.load()&&!endpoint.frozen);
    assert(record->Read(&saved).ok()&&saved.bytes==endpoint.unit(0).data);
    assert(fixture.runtime.status().capabilities.media_units[0].revision==saved.revision);
    endpoint.unit(0).data[3001]^=0x42;
    assert(fixture.runtime.SaveMedia(opened.package_id,gen,0).ok());
    changed=endpoint.unit(0).data;assert(record->Read(&saved).ok()&&saved.bytes==changed);
#endif

    // A healthy incoming record can change after preflight while the outgoing
    // disk is captured. Failure before Begin must resume the old owned disk.
    auto other_id=identity;other_id.game_id="st-other";auto other_binding=binding;other_binding.game_id=other_id.game_id;
    std::unique_ptr<MediaDataFile> other_file;assert(MediaDataFile::Open(storage.path,other_id,&other_file).ok());
    MediaDiskRecord other;other.identity=other_id;other.bytes=changed;assert(other_file->Persist(other,"absent",&other).ok());
    const std::string other_ns=storage.path+"/"+MediaDataNamespace(other_id);
    bool corrupted=false;endpoint.lose_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaSnapshotControl&&request.argument==FesComputerMediaSnapshotSaved&&!corrupted){
            std::ofstream bad(other_ns+"/record.bin",std::ios::binary|std::ios::trunc);bad<<"corrupt";bad.close();corrupted=true;
        }
        return false;
    };
    assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,other_binding).code==mister::ErrorCode::save_failed);
    endpoint.lose_request={};assert(corrupted&&!endpoint.frozen&&!endpoint.held&&endpoint.unit(0).data==changed);
    assert(fixture.runtime.status().generation==gen&&fixture.runtime.status().capabilities.media_units[0].game_id==binding.game_id);
    other_file.reset();assert(unlink((other_ns+"/record.bin").c_str())==0);assert(rmdir(other_ns.c_str())==0);
    // Another writer changes the durable revision. Capture must refuse to
    // overwrite it, preserve the current image and keep this generation.
    auto concurrent=saved;concurrent.bytes[1024]^=0x2e;assert(record->Persist(concurrent,saved.revision,&concurrent).ok());
    endpoint.unit(0).data[2048]^=0x87;const auto retained=endpoint.unit(0).data;
    assert(fixture.runtime.Stop().code==mister::ErrorCode::save_failed);
    assert(fixture.runtime.status().generation==gen&&fixture.runtime.status().state==mister::State::running_development);
    assert(endpoint.unit(0).data==retained&&!endpoint.frozen&&!endpoint.held);
    assert(fixture.runtime.status().capabilities.media_units[0].game_id==binding.game_id);
    // Restore the expected durable record, then Stop publishes the retained
    // machine image before ExecutionHold and FPGA programming.
    assert(record->Persist(saved,concurrent.revision,&saved).ok());
    assert(fixture.runtime.Stop().ok());assert(record->Read(&saved).ok()&&saved.bytes==retained);
    assert(ReadText(path)==original);
    assert(fixture.runtime.LoadCore(package.path,opened.package_id).ok());gen=fixture.runtime.status().generation;
    assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding).ok());assert(endpoint.unit(0).data==retained);
    // Raw replacement is explicitly volatile after the outgoing disk saves.
    assert(fixture.runtime.InsertMedia(path,opened.package_id,gen,0,737280).ok());assert(fixture.runtime.status().capabilities.media_units[0].persistence_mode=="volatile");
    assert(fixture.runtime.Stop().ok());
    // If a replacement Commit actually succeeded but both its response and
    // cleanup failed, Ready can describe the new image. Never attach the old
    // durable namespace to those different bytes: retain ownership in recovery.
    assert(fixture.runtime.LoadCore(package.path,opened.package_id).ok());gen=fixture.runtime.status().generation;
    assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding).ok());
    bool commit_lost=false,cleanup_failed=false;
    endpoint.fail_after_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaCommit&&!commit_lost){commit_lost=true;return true;}return false;
    };
    endpoint.lose_request=[&](const mister_test::ComputerEndpoint::Request& request){
        if(request.opcode==FesComputerOpcodeMediaEject&&!cleanup_failed){endpoint.frozen=true;endpoint.saved=false;cleanup_failed=true;}
        return false;
    };
    assert(!fixture.runtime.InsertMedia(path,opened.package_id,gen,0,737280).ok());
    endpoint.fail_after_request={};endpoint.lose_request={};
    assert(commit_lost&&cleanup_failed&&fixture.runtime.status().state==mister::State::reboot_required);
    assert(fixture.runtime.status().generation==gen&&fixture.runtime.status().capabilities.media_units[0].game_id==binding.game_id);
    assert(endpoint.frozen&&record->Read(&saved).ok()&&saved.bytes==retained);
    const std::string ns=storage.path+"/"+MediaDataNamespace(identity);record.reset();assert(unlink((ns+"/record.bin").c_str())==0);assert(rmdir(ns.c_str())==0);
}

// A DE10 ST whose package declares raw tracks starts with such a disk, and the
// status names the interface: the agent checks the started disk against it.
void TestInitialSTRawTracks(bool declared)
{
    using namespace mister::native;
    using namespace mister::native::generated;
    constexpr unsigned size = 2752512;
    mister_test::ComputerEndpoint endpoint(15 | FesComputerCapabilityMediaAtariStFloppy |
        FesComputerCapabilityMediaAtariStFloppyWrite | FesComputerCapabilityMediaAtariStFloppyGeometry,
        {{0, {368640u, 839680u}}}, "0123456789abcdef0123456789abcdef");
    endpoint.st_tracks = true;  // only the declaration lets one through
    FixedClock clock(100);
    FesGp gp(endpoint, clock);
    FesGpCoreDriver driver(gp);
    IntegratedFixture fixture(&driver);
    fixture.Start();
    fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
    TempDirectory package, media, storage;
    auto manifest = ComputerManifest();
    ReplaceAll(&manifest, "format = 2", "format = 3");
    ReplaceAll(&manifest, "fes.pong", "fes.atari-st");
    ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.atari-st-floppy");
    ReplaceAll(&manifest, "fes.expansion.apple2-bus", "fes.expansion.atari-st-bus");
    const std::string map = "{}\n";
    Sha256 map_hash; map_hash.Update(map.data(), map.size());
    for (const char* id : {"write", "geometry"})
        manifest += std::string("\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-") + id + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
    if (declared) manifest += "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-tracks\"\nmajor = 1\nminor = 0\nrequired = false\n";
    manifest += "\n[rom]\nid = \"bios.main\"\nrole = \"firmware\"\nsource_size = 8192\n"
        "file = \"rom-map.json\"\nsize = 3\nsha256 = \"" + Sha256Hex(map_hash.Final()) + "\"\n";
    package.File("manifest.toml", manifest);
    const auto programmed = package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
    package.File("rom-map.json", map);
    OpenedCorePackage opened;
    assert(OpenCorePackage(package.path, "", &opened).ok());
    mister::CoreROMLink link;
    link.rom_id = opened.descriptor.rom.id;
    link.map_sha256 = opened.descriptor.rom.sha256;
    link.source_sha256 = std::string(64, 'a');
    link.source_size = opened.descriptor.rom.source_size;
    link.programmed_sha256 = opened.descriptor.payload.sha256;
    link.programmed_size = opened.descriptor.payload.size;
    const auto original = ComputerDisk(size);
    mister::InitialComputerMedia initial;
    initial.path = media.File("protected.st", original);
    initial.size = size;
    initial.data_root = storage.path;
    Sha256 source; source.Update(original.data(), original.size());
    initial.binding = {"st-tracks", Sha256Hex(source.Final()), 0};
    const auto programs = fixture.native.fpga.calls;
    const auto loaded = fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, link, &initial);
    assert(loaded.ok() == declared);
    if (!declared) { assert(fixture.native.fpga.calls == programs); return; }
    const auto status = fixture.runtime.status();
    unsigned active = 0;
    for (const auto& interface : status.capabilities.active_interfaces)
        active += interface.id == "fes.media.atari-st-floppy-tracks";
    assert(active == 1 && status.core_data.mode == "persistent");
    const auto& unit = status.capabilities.media_units[0];
    assert(unit.state == mister::MediaUnitState::ready && unit.base_media_id == initial.binding.base_media_id);
    assert(endpoint.unit(0).data == std::vector<std::uint8_t>(original.begin(), original.end()));
    assert(fixture.runtime.Stop().ok());
    // Nothing was saved: only the game's empty folder is left.
    const MediaDataIdentity identity{"fes.atari-st", initial.binding.game_id, initial.binding.base_media_id, 0};
    assert(rmdir((storage.path + "/" + MediaDataNamespace(identity)).c_str()) == 0);
}

void TestInitialSTDiskBeforeExecution(unsigned size = 737280)
{
    using namespace mister::native;
    using namespace mister::native::generated;
    mister_test::ComputerEndpoint endpoint(15 | FesComputerCapabilityMediaAtariStFloppy |
        FesComputerCapabilityMediaAtariStFloppyWrite | (size == 737280 ? 0 : FesComputerCapabilityMediaAtariStFloppyGeometry),
        {{0, {size == 737280 ? 737280u : 368640u, size == 737280 ? 737280u : 839680u}}},
        "0123456789abcdef0123456789abcdef");
    FixedClock clock(100);
    FesGp gp(endpoint, clock);
    FesGpCoreDriver driver(gp);
    IntegratedFixture fixture(&driver);
    fixture.Start();
    // Computer controller ports do not use the legacy gamepad input worker.
    // A poisoned worker startup must therefore not affect any ST launch.
    fixture.native.input.start_error = {mister::ErrorCode::io_failed, "legacy input start must not run"};

    fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
    TempDirectory package, media, storage;
    auto manifest = ComputerManifest();
    ReplaceAll(&manifest, "format = 2", "format = 3");
    ReplaceAll(&manifest, "fes.pong", "fes.atari-st");
    ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.atari-st-floppy");
    ReplaceAll(&manifest, "fes.expansion.apple2-bus", "fes.expansion.atari-st-bus");
    const std::string map = "{}\n";
    Sha256 map_hash; map_hash.Update(map.data(), map.size());
    manifest += "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n"
        "\n[rom]\nid = \"bios.main\"\nrole = \"firmware\"\nsource_size = 8192\n"
        "file = \"rom-map.json\"\nsize = 3\nsha256 = \"" + Sha256Hex(map_hash.Final()) + "\"\n";
    if (size != 737280) manifest += "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-geometry\"\nmajor = 1\nminor = 0\nrequired = true\n";
    package.File("manifest.toml", manifest);
    const auto programmed = package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
    package.File("rom-map.json", map);
    OpenedCorePackage opened;
    assert(OpenCorePackage(package.path, "", &opened).ok());
    mister::CoreROMLink link;
    link.rom_id = opened.descriptor.rom.id;
    link.map_sha256 = opened.descriptor.rom.sha256;
    link.source_sha256 = std::string(64, 'a');
    link.source_size = opened.descriptor.rom.source_size;
    link.programmed_sha256 = opened.descriptor.payload.sha256;
    link.programmed_size = opened.descriptor.payload.size;
    auto original = ComputerDisk(size);
    if (size != 737280) {
        AtariStGeometry geometry; assert(InferAtariStGeometry(size, &geometry));
        const auto word = [&](unsigned at, unsigned value) { original[at]=value;original[at+1]=value>>8; };
        word(11,512);word(19,size/512);word(24,geometry.sectors);word(26,geometry.heads);
    }
    mister::InitialComputerMedia initial;
    initial.path = media.File("disk.st", original);
    initial.size = size;
    initial.data_root = storage.path;
    Sha256 source; source.Update(original.data(), original.size());
    initial.binding = {"st-initial", Sha256Hex(source.Final()), 0};
    mister_test::CaptureLog production_log;
    std::unique_ptr<mister::Hardware> production;
    assert(CreateKnownProductionHardware(production_log, &production).ok());
    std::unique_ptr<mister::AdmittedCorePackage> prepared;
    assert(fixture.native.hardware.AdmitCorePackage(package.path, opened.package_id, &prepared).ok());
    assert(production->PrepareInitialComputerMedia(prepared.get(), initial).ok());
    assert(production->RefreshInitialComputerMedia(prepared.get()).ok());
    prepared.reset();
    std::vector<std::uint8_t> expected(original.begin(), original.end());
    unsigned releases = 0, held_transfers = 0;
    endpoint.lose_request = [&](const mister_test::ComputerEndpoint::Request& request) {
        if (request.opcode >= FesComputerOpcodeMediaBegin && request.opcode <= FesComputerOpcodeMediaCommit) {
            assert(endpoint.held); ++held_transfers;
        }
        if (request.opcode == FesComputerOpcodeExecution && request.argument == FesComputerExecutionRelease) {
            assert(endpoint.held && endpoint.unit(0).state == FesComputerMediaStateReady);
            assert(endpoint.unit(0).data == expected); ++releases;
        }
        return false;
    };
    auto load = [&] { return fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, link, &initial); };
    // The source path can be removed after preflight: activation uses retained bytes.
    fixture.native.fpga.on_program = [&] { endpoint.Reset(); assert(unlink(initial.path.c_str()) == 0); };
    assert(load().ok());
    assert(releases == 1 && held_transfers > size / 2);
    assert(fixture.native.input.start_calls == 0 && fixture.native.input.open_calls == 0);
    assert(fixture.runtime.status().core_data.mode == "persistent");
    auto unit = fixture.runtime.status().capabilities.media_units[0];
    assert(unit.state == mister::MediaUnitState::ready && unit.persistence_mode == "persistent");
    assert(unit.game_id == initial.binding.game_id && unit.base_media_id == initial.binding.base_media_id);
    { std::ofstream restored_source(initial.path, std::ios::binary);
      restored_source.write(original.data(), original.size()); assert(restored_source.good()); }
    fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
    MediaDataIdentity identity{"fes.atari-st", initial.binding.game_id, initial.binding.base_media_id, 0};
    std::unique_ptr<MediaDataFile> record;
    assert(MediaDataFile::Open(storage.path, identity, &record).ok());
    // Same namespace must refresh the incoming absent record after outgoing save.
    endpoint.unit(0).data[4096] ^= 0x91;
    expected = endpoint.unit(0).data;
    assert(load().ok() && releases == 2 && endpoint.unit(0).data == expected);
    MediaDiskRecord saved;
    assert(record->Read(&saved).ok() && saved.bytes == expected);
    const auto generation = fixture.runtime.status().generation;
    const auto programs = fixture.native.fpga.calls;
    for (unsigned failure = 0; failure < 5; ++failure) {
        auto bad = initial;
        if (failure == 0) bad.binding.base_media_id = std::string(64, 'b');
        if (failure == 1) bad.size--;
        if (failure == 2) bad.binding.unit = 1;
        if (failure == 3) bad.data_root = storage.path + "/../bad";
        if (failure == 4) bad.path = media.path + "/missing.st";
        assert(!fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, link, &bad).ok());
        assert(fixture.native.fpga.calls == programs && fixture.runtime.status().generation == generation);
        assert(endpoint.unit(0).data == expected && !endpoint.held);
    }
    const auto record_path = storage.path + "/" + MediaDataNamespace(identity) + "/record.bin";
    const auto canonical = ReadText(record_path);
    { std::ofstream corrupt(record_path, std::ios::binary | std::ios::trunc); corrupt << "broken"; }
    assert(!load().ok() && fixture.native.fpga.calls == programs);
    assert(fixture.runtime.status().generation == generation && endpoint.unit(0).data == expected);
    { std::ofstream repaired(record_path, std::ios::binary | std::ios::trunc); repaired.write(canonical.data(), canonical.size()); }
    // A read-only shell cannot accept this explicitly persistent initial disk.
    TempDirectory readonly;
    auto readonly_manifest = manifest;
    ReplaceAll(&readonly_manifest, "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n", "\n");
    readonly.File("manifest.toml", readonly_manifest);
    readonly.File("core.rbf", ReadText(programmed)); readonly.File("rom-map.json", map);
    OpenedCorePackage read_only; assert(OpenCorePackage(readonly.path, "", &read_only).ok());
    assert(!fixture.runtime.LoadROMCore(readonly.path, read_only.package_id, programmed, link, &initial).ok());
    assert(fixture.native.fpga.calls == programs && fixture.runtime.status().generation == generation);
    // Requiring the legacy interface cannot make input_.Start reachable on ST:
    // computer admission rejects it before programming or disk ownership changes.
    TempDirectory legacy_gamepad;
    legacy_gamepad.File("manifest.toml", manifest +
        "\n[[interfaces]]\nid = \"fes.gamepad\"\nmajor = 1\nminor = 0\nrequired = true\n");
    legacy_gamepad.File("core.rbf", ReadText(programmed));
    legacy_gamepad.File("rom-map.json", map);
    OpenedCorePackage legacy_package;
    assert(OpenCorePackage(legacy_gamepad.path, "", &legacy_package).ok());
    const auto legacy_rejected = fixture.runtime.LoadROMCore(legacy_gamepad.path,
        legacy_package.package_id, programmed, link, &initial);
    assert(legacy_rejected.code == mister::ErrorCode::unsupported_interface);
    assert(fixture.native.fpga.calls == programs && fixture.runtime.status().generation == generation);
    assert(endpoint.unit(0).data == expected && fixture.native.input.start_calls == 0);
    // Failure during outgoing capture preserves its ownership and forbids programming.
    bool capture_failed = false;
    endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
        if (!capture_failed && request.opcode == FesComputerOpcodeMediaSnapshotData) { capture_failed = true; return true; }
        return false;
    };
    assert(load().code == mister::ErrorCode::save_failed && capture_failed);
    endpoint.fail_after_request = {};
    assert(fixture.native.fpga.calls == programs && fixture.runtime.status().generation == generation);
    assert(fixture.runtime.status().capabilities.media_units[0].game_id == initial.binding.game_id);
    assert(endpoint.unit(0).data == expected);
    assert(fixture.runtime.Stop().ok());
    assert(load().ok() && releases == 3 && endpoint.unit(0).data == expected);
    assert(fixture.runtime.Stop().ok());
    // A partially accepted initial upload fails without releasing execution.
    bool upload_failed = false;
    endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
        if (!upload_failed && request.opcode == FesComputerOpcodeMediaData) { upload_failed = true; return true; }
        return false;
    };
    const auto failed_upload = load();
    assert(!failed_upload.ok() && failed_upload.phase == "input");
    assert(upload_failed && releases == 3 && endpoint.held);
    endpoint.fail_after_request = {};
    assert(record->Read(&saved).ok() && saved.bytes == expected && ReadText(initial.path) == original);
    record.reset();
    assert(unlink(record_path.c_str()) == 0);
    assert(rmdir((storage.path + "/" + MediaDataNamespace(identity)).c_str()) == 0);
}

void TestInitialSTDiskAmbiguousReleaseSavesOrRetainsOwner()
{
    for (unsigned failure = 0; failure < 3; ++failure) {
        using namespace mister::native;
        using namespace mister::native::generated;
        mister_test::ComputerEndpoint endpoint(15 | FesComputerCapabilityMediaAtariStFloppy |
            FesComputerCapabilityMediaAtariStFloppyWrite, {{0, {737280, 737280}}},
            "0123456789abcdef0123456789abcdef");
        FixedClock clock(100);
        FesGp gp(endpoint, clock);
        FesGpCoreDriver driver(gp);
        IntegratedFixture fixture(&driver);
        fixture.Start();
        bool saved_before_idle = false;
        fixture.native.fpga.on_program = [&] {
            if (fixture.native.fpga.calls > 2) saved_before_idle = endpoint.saved;
            endpoint.Reset();
        };
        TempDirectory package, media, storage;
        auto manifest = ComputerManifest();
        ReplaceAll(&manifest, "format = 2", "format = 3");
        ReplaceAll(&manifest, "fes.pong", "fes.atari-st");
        ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.atari-st-floppy");
        ReplaceAll(&manifest, "fes.expansion.apple2-bus", "fes.expansion.atari-st-bus");
        const std::string map = "{}\n";
        Sha256 map_hash; map_hash.Update(map.data(), map.size());
        manifest += "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n"
            "\n[rom]\nid = \"bios.main\"\nrole = \"firmware\"\nsource_size = 8192\n"
            "file = \"rom-map.json\"\nsize = 3\nsha256 = \"" + Sha256Hex(map_hash.Final()) + "\"\n";
        package.File("manifest.toml", manifest);
        const auto programmed = package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
        package.File("rom-map.json", map);
        OpenedCorePackage opened;
        assert(OpenCorePackage(package.path, "", &opened).ok());
        mister::CoreROMLink link;
        link.rom_id = opened.descriptor.rom.id;
        link.map_sha256 = opened.descriptor.rom.sha256;
        link.source_sha256 = std::string(64, 'a');
        link.source_size = opened.descriptor.rom.source_size;
        link.programmed_sha256 = opened.descriptor.payload.sha256;
        link.programmed_size = opened.descriptor.payload.size;
        const auto original = ComputerDisk(737280);
        mister::InitialComputerMedia initial;
        initial.path = media.File("disk.st", original);
        initial.size = 737280;
        initial.data_root = storage.path;
        Sha256 source; source.Update(original.data(), original.size());
        initial.binding = {"st-initial", Sha256Hex(source.Final()), 0};
        MediaDataIdentity identity{"fes.atari-st", initial.binding.game_id, initial.binding.base_media_id, 0};
        const auto ns = storage.path + "/" + MediaDataNamespace(identity);
        std::unique_ptr<MediaDataFile> record;
        // Preflight creates this namespace; verify the actual record after activation.
        unsigned release_requests = 0;
        bool snapshot_failed = false;
        std::vector<std::uint8_t> changed;
        endpoint.fail_after_request = [&](const mister_test::ComputerEndpoint::Request& request) {
            if (request.opcode == FesComputerOpcodeExecution && request.argument == FesComputerExecutionRelease) {
                ++release_requests;
                assert(!endpoint.held && endpoint.unit(0).state == FesComputerMediaStateReady);
                endpoint.unit(0).data[4096] ^= 0x91;
                endpoint.dirty = true;
                changed = endpoint.unit(0).data;
                // An unlinked open namespace permits Read(absent), but durable
                // publication cannot create its temporary record through that fd.
                if (failure == 2) assert(rmdir(ns.c_str()) == 0);
                return true; // command accepted; its acknowledgement is unavailable
            }
            if (request.opcode == FesComputerOpcodeMediaSnapshotControl &&
                request.argument == FesComputerMediaSnapshotFreeze) {
                const auto saving = fixture.runtime.status();
                assert(saving.state == mister::State::starting && saving.generation == 0);
                assert(saving.active_package.package_id.empty() && saving.capabilities.media_units.empty());
            }
            if (failure == 1 && !snapshot_failed && request.opcode == FesComputerOpcodeMediaSnapshotData) {
                snapshot_failed = true;
                return true;
            }
            return false;
        };
        const auto programs_before = fixture.native.fpga.calls;
        const auto result = fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, link, &initial);
        assert(!result.ok() && release_requests == 1); // no replay or second launch
        const auto state = fixture.runtime.status();
        if (failure == 0) {
            assert(state.state == mister::State::idle && result.phase == "transport");
            assert(saved_before_idle && fixture.native.fpga.calls == programs_before + 2);
            assert(MediaDataFile::Open(storage.path, identity, &record).ok());
            MediaDiskRecord saved; assert(record->Read(&saved).ok() && saved.bytes == changed);
            assert(saved.revision != "absent" && endpoint.unit(0).state == FesComputerMediaStateEmpty);
            record.reset();
            assert(unlink((ns + "/record.bin").c_str()) == 0);
        } else {
            assert(state.state == mister::State::reboot_required && result.phase == "recovery");
            assert(fixture.native.fpga.calls == programs_before + 1 && endpoint.unit(0).data == changed);
            assert(state.generation != 0 && state.package_id == opened.package_id);
            assert(state.active_package.rom_link.source_sha256 == link.source_sha256);
            assert(state.core_data.mode == "persistent" && state.capabilities.media_units.size() == 1);
            assert(state.capabilities.media_units[0].game_id == initial.binding.game_id);
            assert(state.capabilities.media_units[0].base_media_id == initial.binding.base_media_id);
            assert(state.capabilities.media_units[0].revision == "absent");
            assert(!fixture.runtime.Stop().ok());
            assert(fixture.runtime.RecoverIdle().code == mister::ErrorCode::save_failed);
            assert(!fixture.runtime.LoadROMCore(package.path, opened.package_id, programmed, link, &initial).ok());
            assert(fixture.native.fpga.calls == programs_before + 1 && endpoint.unit(0).data == changed);
            assert(snapshot_failed == (failure == 1));
        }
        assert(ReadText(initial.path) == original);
        if (failure != 2) assert(rmdir(ns.c_str()) == 0);
    }
}

void TestDiskBindingRetiresAfterProgramming()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	for (bool menu_idle : {false, true}) {
		mister_test::ComputerEndpoint computer(15 | FesComputerCapabilityMediaAtariStFloppy |
			FesComputerCapabilityMediaAtariStFloppyWrite, {{0, {737280, 737280}}},
			"0123456789abcdef0123456789abcdef");
		mister_test::FakeMmio menu;
		class SelectedMmio final : public Mmio {
		public:
			SelectedMmio(Mmio& computer, Mmio& menu) : computer_(computer), menu_(menu) {}
			mister::Error Read32(std::uint32_t address, std::uint32_t* value) override
			{ return (menu_active ? menu_ : computer_).Read32(address, value); }
			mister::Error Write32(std::uint32_t address, std::uint32_t value) override
			{ return (menu_active ? menu_ : computer_).Write32(address, value); }
			bool menu_active = false;
		private:
			Mmio& computer_;
			Mmio& menu_;
		} mmio(computer, menu);
		FixedClock clock(100);
		FesGp gp(mmio, clock);
		FesGpCoreDriver driver(gp);
		MenuDisplayDriver display(gp, clock);
		MenuOperations operations;
		MenuWindow memory(operations);
		std::vector<std::string> events;
		RecordingOpener opener(events);
		RecordingFpga fpga(events);
		RecordingI2c i2c(events);
		RecordingVideo idle_video(events);
		LedgerLog log(events);
		FixedVideoBringup video(i2c, clock, log, Menu720p60Recipe());
		RecordingInput input(events, clock);
		TempDirectory splash, package, menu_package, media, storage;
		const auto idle = splash.File("idle.rbf", "idle");
		NativeHardware hardware(opener, fpga, idle_video, video, input, {"test", 0, 0, 0, 0},
			clock, log, idle, {30000, 10000, 10000}, &driver, {"/tmp"}, SplashIdle(), &display, &memory);
		mister::Runtime runtime(hardware, log);
		assert(runtime.Start().ok());
		bool next_menu = false;
		fpga.on_program = [&] { computer.Reset(); mmio.menu_active = next_menu; };
		MenuGpScript script{&menu};
		if (menu_idle) {
			OpenedCorePackage opened_menu;
			PopulateHpsDdrApplication(&menu_package, true, &opened_menu);
			auto manifest = ReadText(menu_package.path + "/manifest.toml");
			ReplaceAll(&manifest, "fes.pong", "fes.menu");
			manifest += "\n[[interfaces]]\nid = \"fes.video.menu-display\"\nmajor = 1\nminor = 0\nrequired = true\n";
			{ std::ofstream output(menu_package.path + "/manifest.toml"); output << manifest; assert(output.good()); }
			assert(OpenCorePackage(menu_package.path, "", &opened_menu).ok());
			next_menu = true;
			script.BringUp();
			assert(runtime.ConfigureMenuPackage(menu_package.path, opened_menu.package_id).ok());
		}
		auto manifest = ComputerManifest();
		ReplaceAll(&manifest, "fes.pong", "fes.atari-st");
		ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.atari-st-floppy");
		ReplaceAll(&manifest, "fes.expansion.apple2-bus", "fes.expansion.atari-st-bus");
		manifest += "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n";
		package.File("manifest.toml", manifest);
		package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
		OpenedCorePackage opened;
		assert(OpenCorePackage(package.path, "", &opened).ok());
		const auto original = ComputerDisk(737280);
		const auto path = media.File("disk.st", original);
		Sha256 hash;
		hash.Update(original.data(), original.size());
		mister::MediaDataBinding binding;
		binding.game_id = "st-relaunch";
		binding.base_media_id = Sha256Hex(hash.Final());
		MediaDataIdentity identity{"fes.atari-st", binding.game_id, binding.base_media_id, 0};
		std::unique_ptr<MediaDataFile> record;
		assert(MediaDataFile::Open(storage.path, identity, &record).ok());
		auto load_fresh = [&] {
			if (mmio.menu_active) script.QuiesceRunningMenu();
			next_menu = false;
			assert(runtime.LoadCore(package.path, opened.package_id).ok());
			const auto status = runtime.status();
			assert(status.core_data.mode == "volatile" && status.capabilities.media_units.size() == 1);
			for (const auto& unit : hardware.capabilities().media_units) {
				assert(unit.state == mister::MediaUnitState::empty && unit.persistence_mode == "volatile");
				assert(unit.game_id.empty() && unit.base_media_id.empty() && unit.revision == "absent");
			}
			assert(status.capabilities.media_units[0].persistence_mode == "volatile");
			return status.generation;
		};
		auto stop = [&] {
			next_menu = menu_idle;
			if (menu_idle) script.BringUp();
			assert(runtime.Stop().ok());
			assert(runtime.status().capabilities.media_units.empty());
			assert(runtime.status().menu_display.available == menu_idle);
		};
		auto generation = load_fresh();
		assert(runtime.InsertLibraryMedia(path, opened.package_id, generation, 0, 737280, storage.path, binding).ok());
		computer.unit(0).data[4096] ^= 0x91;
		const auto changed = computer.unit(0).data;
		stop();
		MediaDiskRecord saved;
		assert(record->Read(&saved).ok() && saved.bytes == changed);
		// A normal Stop/relaunch in the same daemon starts with no binding;
		// only explicit insertion may restore the retained record.
		generation = load_fresh();
		assert(runtime.InsertLibraryMedia(path, opened.package_id, generation, 0, 737280, storage.path, binding).ok());
		assert(computer.unit(0).data == changed);
		// Replacement also retires the old binding after its successful save.
		generation = load_fresh();
		assert(runtime.InsertLibraryMedia(path, opened.package_id, generation, 0, 737280, storage.path, binding).ok());
		assert(computer.unit(0).data == changed);
		stop();
		assert(record->Read(&saved).ok() && saved.bytes == changed && ReadText(path) == original);
		record.reset();
		const auto directory = storage.path + "/" + MediaDataNamespace(identity);
		assert(unlink((directory + "/record.bin").c_str()) == 0);
		assert(rmdir(directory.c_str()) == 0);
	}
}

void TestWritableDiskInputFaultSavesBeforeIdleOrRetainsRAM()
{
    using namespace mister::native;using namespace mister::native::generated;
    for(bool capture_fails:{false,true}) {
        mister_test::ComputerEndpoint endpoint(15+FesComputerCapabilityMediaAtariStFloppy+FesComputerCapabilityMediaAtariStFloppyWrite,
            {{0,{737280,737280}}},"0123456789abcdef0123456789abcdef");
        FixedClock clock(100);FesGp transport(endpoint,clock);FesGpCoreDriver driver(transport);
        IntegratedFixture fixture(&driver);fixture.Start();fixture.native.fpga.on_program=[&]{endpoint.Reset();};
        TempDirectory package,media,storage;
        std::string manifest=ComputerManifest();ReplaceAll(&manifest,"fes.pong","fes.atari-st");ReplaceAll(&manifest,"fes.media.apple2-floppy","fes.media.atari-st-floppy");ReplaceAll(&manifest,"fes.expansion.apple2-bus","fes.expansion.atari-st-bus");
        manifest+="\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n";
        package.File("manifest.toml",manifest);package.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
        OpenedCorePackage opened;assert(OpenCorePackage(package.path,"",&opened).ok());
        const std::string original=ComputerDisk(737280),path=media.File("disk.st",original);Sha256 hash;hash.Update(original.data(),original.size());
        mister::MediaDataBinding binding;binding.game_id="st-fault";binding.base_media_id=Sha256Hex(hash.Final());binding.unit=0;
        MediaDataIdentity identity{"fes.atari-st",binding.game_id,binding.base_media_id,0};
        std::unique_ptr<MediaDataFile> record;assert(MediaDataFile::Open(storage.path,identity,&record).ok());
        assert(fixture.runtime.LoadCore(package.path,opened.package_id).ok());const auto gen=fixture.runtime.status().generation;
        assert(fixture.runtime.InsertLibraryMedia(path,opened.package_id,gen,0,737280,storage.path,binding).ok());
        endpoint.unit(0).data[4096]^=0x91;endpoint.dirty=true;const auto changed=endpoint.unit(0).data;
        const auto programs=fixture.native.fpga.calls;
        bool input_failed=false,snapshot_failed=false;
        endpoint.fail_after_request=[&](const mister_test::ComputerEndpoint::Request& request){
            if(request.opcode==FesComputerOpcodeKeyboardHid&&!input_failed){input_failed=true;return true;}
            if(capture_fails&&request.opcode==FesComputerOpcodeMediaSnapshotControl&&request.argument==FesComputerMediaSnapshotFreeze&&!snapshot_failed){snapshot_failed=true;return true;}
            return false;
        };
        assert(!fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, opened.package_id,gen,mister::KeyboardHidRows{}).ok());
        assert(WaitForState(fixture.runtime,capture_fails?mister::State::reboot_required:mister::State::idle));
        assert(!fixture.native.input.HasActiveCallback());
        endpoint.fail_after_request={};assert(input_failed);
        MediaDiskRecord saved;assert(record->Read(&saved).ok());
        if(capture_fails) {
            assert(snapshot_failed&&fixture.native.fpga.calls==programs&&endpoint.unit(0).data==changed);
            assert(fixture.runtime.status().generation==gen&&fixture.runtime.status().capabilities.media_units[0].game_id==binding.game_id);
            assert(saved.revision=="absent"&&saved.bytes.empty());
            assert(!fixture.runtime.Stop().ok()&&fixture.native.fpga.calls==programs);
            assert(fixture.runtime.RecoverIdle().code==mister::ErrorCode::save_failed);
            assert(fixture.native.fpga.calls==programs&&endpoint.unit(0).data==changed);
        } else {
            assert(fixture.native.fpga.calls==programs+1&&saved.bytes==changed&&endpoint.unit(0).state==1);
        }
        assert(ReadText(path)==original);
        const std::string ns=storage.path+"/"+MediaDataNamespace(identity);record.reset();
        if(!capture_fails)assert(unlink((ns+"/record.bin").c_str())==0);
        assert(rmdir(ns.c_str())==0);
    }
}

void TestComputerLiveMediaLifecycleThroughRuntime()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	mister_test::ComputerEndpoint endpoint(31, {{0, {143360, 143360}}},
		"0123456789abcdef0123456789abcdef");
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	// Every FPGA program replaces the endpoint with a freshly configured one.
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	TempDirectory package;
	package.File("manifest.toml", ComputerManifest());
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	mister::CorePackageInspection inspection;
	assert(fixture.runtime.InspectCore(package.path, opened.package_id, &inspection).ok());
	assert(inspection.compatible && inspection.persistence_layout.id.empty());

	TempDirectory media;
	for (unsigned run = 0; run < 2; ++run) {
		const auto first = endpoint.requests.size();
		assert(fixture.runtime.LoadCore(package.path, opened.package_id).ok());
		auto status = fixture.runtime.status();
		const auto generation = status.generation;
		assert(status.active_package.observed.abi.id == "fes.computer");
		assert(status.capabilities.active_interfaces.size() == 6);
		assert(status.capabilities.media_units.size() == 1);
		const auto unit = status.capabilities.media_units[0];
		assert(unit.unit == 0 && unit.interface.id == "fes.media.apple2-floppy");
		assert(unit.min_bytes == 143360 && unit.max_bytes == 143360 && unit.chunk_bytes == 512);
		assert(unit.state == mister::MediaUnitState::empty);
		// Identity, unit discovery, then release: no media gate, no evdev worker.
		assert(endpoint.requests.size() - first == 16u + 6u + 1u);
		assert(endpoint.requests.back().opcode == FesComputerOpcodeExecution &&
			endpoint.requests.back().argument == FesComputerExecutionRelease);
		assert(!endpoint.held && fixture.native.input.open_calls == 0);

		mister::KeyboardHidRows rows{};
		rows[0] = 0x0010;
		rows[8] = 0x0002;
		auto before = endpoint.requests.size();
		assert(fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, opened.package_id, generation, rows).ok());
		assert(endpoint.requests.size() == before + 11);
		for (unsigned row = 0; row < 9; ++row) {
			const auto& request = endpoint.requests[before + row];
			assert(request.opcode == FesComputerOpcodeKeyboardHid && request.index == row && request.argument == 0);
		}
		assert(endpoint.requests[before + 9].opcode == FesComputerOpcodeKeyboardHid &&
			endpoint.requests[before + 9].index == 8 && endpoint.requests[before + 9].argument == 2);
		assert(endpoint.requests[before + 10].opcode == FesComputerOpcodeKeyboardHid &&
			endpoint.requests[before + 10].index == 0 && endpoint.requests[before + 10].argument == 0x10);
		rows[0] = 0;
		assert(fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, opened.package_id, generation, rows).ok());
		assert(endpoint.requests.size() == before + 12);
		assert(endpoint.requests[before + 11].opcode == FesComputerOpcodeKeyboardHid &&
			endpoint.requests[before + 11].index == 0 && endpoint.requests[before + 11].argument == 0);
		assert(endpoint.rows == std::vector<std::uint16_t>({0, 0, 0, 0, 0, 0, 0, 0, 2}));
		assert(fixture.runtime.SetController(opened.package_id, generation, 1, 0x28, 0).ok());
		assert(endpoint.ports == std::vector<std::uint16_t>({0, 0x28}));
		assert(fixture.runtime.SetController(opened.package_id, generation, 0, 0, 1).code ==
			mister::ErrorCode::unsupported_interface);
		assert(fixture.runtime.status().state == mister::State::running_development);

		const auto disk = media.File("disk" + std::to_string(run) + ".dsk", ComputerDisk(143360));
		const auto shorter = media.File("short" + std::to_string(run) + ".dsk", ComputerDisk(143359));
		before = endpoint.requests.size();
		assert(fixture.runtime.InsertMedia(disk, opened.package_id, generation, 0, 143360).ok());
		assert(endpoint.unit(0).state == 3 && endpoint.unit(0).data.size() == 143360);
		const std::string expected = ComputerDisk(143360);
		assert(std::equal(expected.begin(), expected.end(), endpoint.unit(0).data.begin(),
			[](char a, std::uint8_t b) { return static_cast<std::uint8_t>(a) == b; }));
		assert(endpoint.requests.size() == before + 6 + 4 + 280 * (3 + 256) + 1 + 1);
		for (std::size_t i = before; i < endpoint.requests.size(); ++i)
			assert(endpoint.requests[i].opcode != FesComputerOpcodeExecution);
		assert(!endpoint.held);
		assert(fixture.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::ready);
		// Outside the observed limits: rejected before hardware.
		before = endpoint.requests.size();
		assert(fixture.runtime.InsertMedia(shorter, opened.package_id, generation, 0, 143359).code ==
			mister::ErrorCode::invalid_request);
		// A file that does not match the request fails admission without an exchange.
		assert(fixture.runtime.InsertMedia(shorter, opened.package_id, generation, 0, 143360).code ==
			mister::ErrorCode::invalid_request);
		assert(endpoint.requests.size() == before && endpoint.unit(0).state == 3);
		assert(fixture.runtime.EjectMedia(opened.package_id, generation, 0).ok());
		assert(endpoint.requests.size() == before + 2 && endpoint.unit(0).state == 1);
		assert(fixture.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::empty);
		assert(fixture.runtime.InsertMedia(disk, opened.package_id, generation, 0, 143360).ok());

		// Stop holds execution before reprogramming; the hold itself neutralizes
		// keys and ports in the core, so no neutral writes follow it.
		before = endpoint.requests.size();
		bool held_before_program = false;
		fixture.native.fpga.on_program = [&] {
			held_before_program = endpoint.held && endpoint.rows == std::vector<std::uint16_t>(9, 0) &&
				endpoint.ports == std::vector<std::uint16_t>({0, 0});
			endpoint.Reset();
		};
		assert(fixture.runtime.Stop().ok());
		assert(held_before_program && endpoint.requests.size() == before + 1);
		assert(endpoint.requests.back().opcode == FesComputerOpcodeExecution &&
			endpoint.requests.back().argument == FesComputerExecutionHoldReset);
		assert(fixture.runtime.status().capabilities.media_units.empty());
		assert(fixture.native.hardware.capabilities().media_units.empty());
		assert(fixture.runtime.InsertMedia(disk, opened.package_id, generation, 0, 143360).code ==
			mister::ErrorCode::busy);
		fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	}
	// The production factory forwards the computer operations to native hardware.
	mister_test::CaptureLog production_log;
	std::unique_ptr<mister::Hardware> production;
	assert(CreateKnownProductionHardware(production_log, &production).ok());
	assert(production->SetKeyboardHid(mister::KeyboardHidRows{}).message == "FES computer is not active");
	assert(production->InsertComputerMedia(0, "/media/disk.dsk", 143360).message ==
		"FES computer media unit is not active");
	assert(production->EjectComputerMedia(0).message == "FES computer media unit is not active");
}

void TestPcxtFloppyLifecycleThroughRuntime()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const auto caps = 15u | FesComputerCapabilityMediaPcxtFloppy;
	mister_test::ComputerEndpoint endpoint(caps,
		{{0, {FesComputerPcxtFloppyBytes, FesComputerPcxtFloppyBytes}}},
		"0123456789abcdef0123456789abcdef", FesComputerExtendedAbiMinor);
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };
	std::string manifest = ComputerManifest();
	ReplaceAll(&manifest, "id = \"fes.computer\"\nmajor = 1\nminor = 0",
		"id = \"fes.computer\"\nmajor = 1\nminor = 1");
	ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.pcxt-floppy");
	ReplaceAll(&manifest, "fes.pong", "fes.pcxt-dos");
	TempDirectory package;
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	assert(fixture.runtime.LoadCore(package.path, opened.package_id).ok());
	const auto status = fixture.runtime.status();
	assert(status.capabilities.media_units.size() == 1);
	assert(status.capabilities.media_units[0].interface.id == "fes.media.pcxt-floppy");
	assert(status.capabilities.media_units[0].min_bytes == FesComputerPcxtFloppyBytes &&
		status.capabilities.media_units[0].max_bytes == FesComputerPcxtFloppyBytes);
	assert(driver.observed_capabilities() == caps && !endpoint.held);
	const auto generation = status.generation;
	// The 1.1 PC/XT media path must retain the same ordered HID behavior as
	// the 1.0 computer path while the generation stays active.
	mister::KeyboardHidRows keys{};
	keys[0] = 0x0010; keys[8] = 0x0002; // Shift+A
	const auto keyboard_start = endpoint.requests.size();
	assert(fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, opened.package_id, generation, keys).ok());
	assert(endpoint.requests.size() == keyboard_start + 11);
	for (unsigned row = 0; row < 9; ++row) {
		const auto& request = endpoint.requests[keyboard_start + row];
		assert(request.opcode == FesComputerOpcodeKeyboardHid && request.index == row && request.argument == 0);
	}
	assert(endpoint.requests[keyboard_start + 9].opcode == FesComputerOpcodeKeyboardHid &&
		endpoint.requests[keyboard_start + 9].index == 8 && endpoint.requests[keyboard_start + 9].argument == 2);
	assert(endpoint.requests[keyboard_start + 10].opcode == FesComputerOpcodeKeyboardHid &&
		endpoint.requests[keyboard_start + 10].index == 0 && endpoint.requests[keyboard_start + 10].argument == 0x10);
	keys[0] = 0; keys[8] = 0;
	assert(fixture.runtime.SetKeyboardHid(fixture.runtime.status().runtime_instance, opened.package_id, generation, keys).ok());
	assert(endpoint.requests.size() == keyboard_start + 13);
	assert(endpoint.requests[keyboard_start + 11].opcode == FesComputerOpcodeKeyboardHid &&
		endpoint.requests[keyboard_start + 11].index == 0 && endpoint.requests[keyboard_start + 11].argument == 0);
	assert(endpoint.requests[keyboard_start + 12].opcode == FesComputerOpcodeKeyboardHid &&
		endpoint.requests[keyboard_start + 12].index == 8 && endpoint.requests[keyboard_start + 12].argument == 0);
	assert(fixture.runtime.status().generation == generation);
	TempDirectory media;
	const auto bytes = ComputerDisk(FesComputerPcxtFloppyBytes);
	const auto disk = media.File("disk.img", bytes);
	const auto start = endpoint.requests.size();
	assert(fixture.runtime.InsertMedia(disk, opened.package_id, generation, 0, bytes.size()).ok());
	assert(endpoint.unit(0).state == FesComputerMediaStateReady && endpoint.unit(0).data.size() == bytes.size());
	assert(std::equal(bytes.begin(), bytes.end(), endpoint.unit(0).data.begin(),
		[](char a, std::uint8_t b) { return static_cast<std::uint8_t>(a) == b; }));
	assert(fixture.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::ready);
	assert(fixture.runtime.EjectMedia(opened.package_id, generation, 0).ok());
	assert(fixture.runtime.status().capabilities.media_units[0].state == mister::MediaUnitState::empty);
	for (std::size_t i = start; i < endpoint.requests.size(); ++i)
		assert(endpoint.requests[i].opcode != FesComputerOpcodeExecution);
	assert(!endpoint.held && fixture.runtime.status().generation == generation);
	assert(fixture.runtime.Stop().ok());
}

void TestZx81CleanMachineStopsWithoutFreeze()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const std::uint16_t capabilities = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaZx81Tape |
		FesComputerCapabilityMediaZx81TapeWrite;
	mister_test::ComputerEndpoint endpoint(capabilities,
		{{0, {1, FesComputerZx81TapeMaxBytes}}}, "0123456789abcdef0123456789abcdef");
	FixedClock clock(100);
	FesGp transport(endpoint, clock);
	FesGpCoreDriver driver(transport);
	IntegratedFixture fixture(&driver);
	fixture.Start();
	fixture.native.fpga.on_program = [&] { endpoint.Reset(); };

	TempDirectory package;
	std::string manifest = ComputerManifest();
	ReplaceAll(&manifest, "fes.pong", "fes.zx81");
	ReplaceAll(&manifest, "fes.media.apple2-floppy", "fes.media.zx81-tape");
	ReplaceAll(&manifest, "fes.expansion.apple2-bus", "fes.expansion.zx81-bus");
	manifest += "\n[[interfaces]]\nid = \"fes.media.zx81-tape-write\"\nmajor = 1\nminor = 0\nrequired = true\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());
	assert(fixture.runtime.LoadCore(package.path, opened.package_id).ok());
	assert(!endpoint.save_ready && !endpoint.dirty);

	const std::size_t before_stop = endpoint.requests.size();
	assert(fixture.runtime.Stop().ok());
	assert(fixture.runtime.status().state == mister::State::idle);
	for (std::size_t i = before_stop; i < endpoint.requests.size(); ++i)
		assert(!(endpoint.requests[i].opcode == FesComputerOpcodeMediaSnapshotControl &&
			endpoint.requests[i].argument == FesComputerMediaSnapshotFreeze));
}

void TestComputerSlotCompositionActivatesLinkedPayload()
{
	auto hash = [](const std::string& value) {
		mister::native::Sha256 h;
		h.Update(value.data(), value.size());
		return mister::native::Sha256Hex(h.Final());
	};
	for (const bool mutate : {false, true}) {
		std::vector<std::string> driver_events;
		RecordingDriver driver(driver_events);
		IntegratedFixture fixture(&driver);
		fixture.Start();
		TempDirectory package, slot4, slot6, composition;
		package.File("manifest.toml", ComputerManifest());
		package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
		mister::native::OpenedCorePackage base;
		assert(mister::native::OpenCorePackage(package.path, "", &base).ok());
		mister::CoreCompositionRequest request;
		for (auto* card : {&slot4, &slot6}) {
			const unsigned slot = card == &slot4 ? 4 : 6;
			const std::string cart(40408, static_cast<char>('0' + slot));
			card->File("cart.rbf", cart);
			const std::string manifest = "{\"cart_sha256\":\"" + hash(cart) +
				"\",\"cart_size\":40408,\"device\":\"5CSEBA6U23I7\",\"format\":1,"
				"\"map\":\"fes.apple2-bus.slots/1\",\"recipe_sha256\":\"" + std::string(64, 'c') +
				"\",\"revision\":\"" + std::string(40, 'd') + "\",\"shell_build_id\":\"" +
				base.descriptor.build.id + "\",\"shell_package_id\":\"" + base.package_id +
				"\",\"shell_sha256\":\"" + base.descriptor.payload.sha256 +
				"\",\"slot\":\"fes.expansion.apple2-bus\",\"slot_index\":" + std::to_string(slot) +
				",\"slot_major\":1,\"slot_minor\":0}";
			card->File("manifest.json", manifest);
			request.expansions.push_back({static_cast<std::uint8_t>(slot), card->path});
			request.composition.expansions.push_back({static_cast<std::uint8_t>(slot),
				hash(std::string("fes-expansion-v1\0", 17) + manifest)});
		}
		const std::string linked(40408, 'l');
		request.payload_path = composition.File("linked.rbf", linked);
		auto& info = request.composition;
		info.package_id = base.package_id;
		info.shell_sha256 = base.descriptor.payload.sha256;
		info.payload_sha256 = hash(linked);
		info.payload_size = linked.size();
		std::string canonical = std::string("fes-composition-v2\0", 19) + info.package_id + std::string(1, '\0');
		for (const auto& slot : info.expansions)
			canonical += std::to_string(slot.slot) + ":" + slot.expansion_id + std::string(1, '\0');
		info.id = hash(canonical + info.payload_sha256);
		if (mutate) {
			// Admission retains every card; the second is rechecked before programming.
			std::unique_ptr<mister::AdmittedCorePackage> admitted;
			assert(fixture.native.hardware.AdmitCoreComposition(package.path, base.package_id,
				request, &admitted).ok());
			const int fd = open((slot6.path + "/cart.rbf").c_str(), O_WRONLY);
			assert(fd >= 0 && pwrite(fd, "x", 1, 0) == 1 && close(fd) == 0);
			fixture.native.events.clear();
			const auto result = fixture.native.hardware.LoadCore(std::move(admitted), 1);
			assert(result.error.code == mister::ErrorCode::invalid_package && !result.mutation_attempted);
			assert(fixture.native.events.empty() && driver_events.empty());
			continue;
		}
		assert(fixture.runtime.LoadComposedCore(package.path, base.package_id, request).ok());
		assert(fixture.native.fpga.programmed.back() == "linked.rbf");
		assert(fixture.native.fpga.programmed_first_bytes.back() == 'l');
		const auto status = fixture.runtime.status();
		assert(status.active_package.composition.id == info.id);
		assert(status.active_package.composition.expansion_id.empty());
		assert(status.active_package.composition.expansions.size() == 2);
		assert(status.active_package.composition.expansions[1].slot == 6);
		assert(fixture.runtime.Stop().ok());
		assert(fixture.runtime.status().active_package.composition.id.empty());
	}
}

// The ZX81 interface table matches build_fes_zx81_oss._manifest. Computer DDR
// follows the boot layout alone. Session display also needs both presentation
// adapters, so a DDR-only computer is admitted without them.
void TestZx81ComputerDisplayPackageAdmittedWhenAdvertised()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	auto open_computer = [](bool session_display, TempDirectory* package, OpenedCorePackage* opened) {
		std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
		ReplaceAll(&manifest, "fes.simple-game", "fes.computer");
		if (session_display) {
			ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard.hid");
			manifest +=
				"\n[[interfaces]]\nid = \"fes.gamepad.ports\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.audio.pcm-s16-stereo-48k\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.media.zx81-tape\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.media.zx81-tape-write\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.memory.hps-ddr\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.video.session-display\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.fabric.video.display-plane\"\nmajor = 1\nminor = 0\nrequired = true\n"
				"\n[[interfaces]]\nid = \"fes.expansion.zx81-bus\"\nmajor = 2\nminor = 0\nrequired = false\n";
		} else {
			const auto first = manifest.find("[[interfaces]]");
			const auto second = manifest.find("[[interfaces]]", first + 1);
			assert(first != std::string::npos && second != std::string::npos);
			manifest.erase(first, second - first);
			manifest +=
				"\n[[interfaces]]\nid = \"fes.memory.hps-ddr\"\nmajor = 1\nminor = 0\nrequired = true\n";
		}
		package->File("manifest.toml", manifest);
		package->File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
		assert(OpenCorePackage(package->path, "", opened).ok());
		assert(opened->descriptor.abi.id == FesComputerABIID);
		assert(CheckCoreCompatibility(opened->descriptor).ok());
	};
	TempDirectory display_package;
	TempDirectory ddr_package;
	OpenedCorePackage display_opened;
	OpenedCorePackage ddr_opened;
	open_computer(true, &display_package, &display_opened);
	open_computer(false, &ddr_package, &ddr_opened);

	auto advertised = [](const NativeHardware& hardware, const char* id) {
		for (const auto& abi : hardware.capabilities().abis)
			if (abi.id == FesComputerABIID)
				for (const auto& interface : abi.interfaces)
					if (interface.id == id) return true;
		return false;
	};
	auto admitted = [](NativeHardware* hardware, const std::string& path, const std::string& id) {
		mister::CorePackageInspection inspection;
		assert(hardware->InspectCorePackage(path, id, &inspection).ok());
		std::unique_ptr<mister::AdmittedCorePackage> package;
		const mister::Error admission = hardware->AdmitCorePackage(path, id, &package);
		if (admission.ok()) {
			assert(inspection.compatible);
			return true;
		}
		assert(!inspection.compatible);
		assert(inspection.compatibility_error.code == mister::ErrorCode::unsupported_interface);
		assert(admission.code == mister::ErrorCode::unsupported_interface);
		return false;
	};
	struct Case {
		bool layout;
		bool adapters;
	};
	const Case cases[] = {{false, false}, {false, true}, {true, false}, {true, true}};
	for (const Case& item : cases) {
		std::vector<std::string> events;
		RecordingOpener opener(events);
		RecordingFpga fpga(events);
		fpga.boot_hps_ddr_layout = item.layout;
		mister_test::FakeMmio mmio;
		FixedClock clock(100);
		FesGp transport(mmio, clock);
		FesGpCoreDriver driver(transport);
		MenuDisplayDriver display(transport, clock);
		MenuOperations operations;
		MenuWindow memory(operations);
		RecordingI2c i2c(events);
		RecordingVideo idle_video(events);
		LedgerLog log(events);
		FixedVideoBringup video(i2c, clock, log, Menu720p60Recipe());
		RecordingInput input(events, clock);
		TempDirectory splash;
		const InputDeviceIdentity identity = {"test", 0, 0, 0, 0};
		NativeHardware hardware(opener, fpga, idle_video, video, input, identity, clock, log,
			splash.File("idle.rbf", "idle"), {30000, 10000, 10000}, &driver, {"/tmp"},
			SplashIdle(), item.adapters ? &display : nullptr, item.adapters ? &memory : nullptr);
		const bool plane = item.layout && item.adapters;
		assert(advertised(hardware, FesComputerInterfaceMemoryHpsDdrID) == item.layout);
		assert(advertised(hardware, FesComputerInterfaceVideoSessionDisplayID) == plane);
		assert(advertised(hardware, kDisplayPlaneInterfaceID) == plane);
		assert(admitted(&hardware, display_package.path, display_opened.package_id) == plane);
		assert(admitted(&hardware, ddr_package.path, ddr_opened.package_id) == item.layout);
	}
}

void TestLiveComputerStatusResponsesMatchRuntime()
{
	assert(live_computer_status_responses.size() == 5);
	if (std::getenv("FES_EMIT_LIVE_COMPUTER_FIXTURES")) {
		for (const auto& response : live_computer_status_responses)
			puts(response.c_str());
		return;
	}
	std::istringstream expected(ReadText("tests/fixtures/protocol-v2-live-computer-statuses.jsonl"));
	std::string line;
	for (const std::string& response : live_computer_status_responses) {
		assert(std::getline(expected, line));
		assert(response == line);
	}
	assert(!std::getline(expected, line));
}

class RecordingCoreVideo final : public mister::native::CoreVideoBringup {
public:
 explicit RecordingCoreVideo(std::vector<std::string>& events) : events_(events) {}
 bool SupportsPlatform(mister::native::NativePlatform p) const override {
  return p == mister::native::NativePlatform::de25_nano;
 }
 mister::native::VideoResult BringUpCustom(std::uint64_t, bool audio) override {
  assert(!audio); events_.push_back("de25.video.ready");
  mister::native::VideoResult result; result.error = failure; return result;
 }
 mister::native::VideoQuiesceResult Quiesce(std::uint64_t) override {
  events_.push_back("de25.video.quiesce"); return {};
 }
 mister::Error failure;
 std::vector<std::string>& events_;
};

void TestDe25SelectedPlatformLifecycle()
{
 using namespace mister;
 using namespace mister::native;
 Fixture base;
 std::vector<std::string> events;
 RecordingDriver selected(events), wrong_driver(events);
 RecordingCoreVideo video(events);
 TempDirectory package;
 std::string manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest, "fes.pong", "zx81");
 ReplaceAll(&manifest, "de10_nano", "de25_nano");
 ReplaceAll(&manifest, "5CSEBA6U23I7", "A5EB013BB23BE4SCS");
 ReplaceAll(&manifest, "fes-gp-v1", "de25-hps-first-v1");
 ReplaceAll(&manifest, "fes.simple-game", "fes.computer");
 ReplaceAll(&manifest, "fes.gamepad", "fes.keyboard.hid");
 manifest += "\n[[interfaces]]\nid = \"fes.media.zx81-tape\"\nmajor = 1\nminor = 0\nrequired = true\n";
 package.File("manifest.toml", manifest);
 package.File("core.rbf", ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage opened;
 assert(OpenCorePackage(package.path, "", &opened).ok());
 const auto make_hardware = [&](CoreVideoBringup& backend, CoreDriver* driver) {
  return std::unique_ptr<NativeHardware>(new NativeHardware(base.opener, base.fpga,
   base.idle_video, backend, base.input, base.input_identity, base.clock, base.log,
   base.idle, {}, &wrong_driver, {"/tmp"}, SplashIdle(), nullptr, nullptr, nullptr,
   NativePlatform::de25_nano, driver));
 };
 // Selecting DE25 cannot execute the DE10 transmitter recipe or its driver.
 for (unsigned kind = 0; kind < 2; ++kind) {
  auto refused = make_hardware(kind == 0 ? static_cast<CoreVideoBringup&>(base.game_video) : video,
   kind == 0 ? &selected : nullptr);
  std::unique_ptr<AdmittedCorePackage> admitted;
  assert(!refused->AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
  assert(!admitted && base.fpga.calls == 0 && events.empty());
  assert(refused->capabilities().programming_profiles.empty());
 }
 auto hardware = make_hardware(video, &selected);
 assert(!hardware->LoadIdle().error.ok());
 assert(base.fpga.calls == 0 && base.i2c.write_calls == 0 && events.empty());
 const auto capabilities = hardware->capabilities();
 assert(capabilities.rom_linking == 0 && capabilities.programming_profiles ==
  std::vector<std::string>({"de25-hps-first-v1"}));
 assert(capabilities.abis.size() == 1 && capabilities.abis[0].id == "fes.computer" &&
  capabilities.abis[0].interfaces.size() == 3);
 assert(capabilities.media_units.empty());
 MediaUnitCapability tape;
 tape.unit = 0; tape.interface = {"fes.media.zx81-tape",1,0};
 tape.min_bytes = 1; tape.max_bytes = generated::FesDe25ComputerZx81TapeMaxBytes;
 tape.chunk_bytes = 512; tape.state = MediaUnitState::empty; tape.saveable = false;
 selected.units.push_back(tape);
 for (unsigned generation = 1; generation <= 2; ++generation) {
  std::unique_ptr<AdmittedCorePackage> admitted;
  assert(hardware->AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
  events.clear();
  auto loaded = hardware->LoadCore(std::move(admitted), generation);
  assert(loaded.error.ok() && loaded.observed_core == "zx81");
  assert(Find(events, "driver.identify") < Find(events, "de25.video.ready"));
  assert(Find(events, "de25.video.ready") < Find(events, "driver.start"));
  assert(base.fpga.profiles.back() == ProgrammingProfile::de25_hps_first_v1);
  assert(base.fpga.hps_ddr_calls == 0 && base.input.open_calls == 0);
  const auto live = hardware->capabilities();
  assert(live.media_units.size() == 1 && live.media_units[0].unit == 0 &&
   live.media_units[0].max_bytes == tape.max_bytes && !live.media_units[0].saveable);
  selected.units[0].state = MediaUnitState::ready;
  assert(hardware->capabilities().media_units[0].state == MediaUnitState::ready);
  selected.units[0].state = MediaUnitState::empty;
 }
 video.failure = {ErrorCode::io_failed, "injected FPGA video not ready"};
 std::unique_ptr<AdmittedCorePackage> admitted;
 assert(hardware->AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
 events.clear();
 assert(!hardware->LoadCore(std::move(admitted), 3).error.ok());
 assert(Find(events, "driver.start") == events.size());
 assert(wrong_driver.identify_generations.empty() && wrong_driver.start_generations.empty());
 assert(base.i2c.write_calls == 0 && base.idle_video.quiesce_calls == 0);
 // A foreign platform is refused before programming even with both drivers supplied.
 TempDirectory foreign; PopulateFesGpPackage(&foreign);
 OpenedCorePackage foreign_opened; assert(OpenCorePackage(foreign.path, "", &foreign_opened).ok());
 const int programmed = base.fpga.calls;
 assert(!hardware->AdmitCorePackage(foreign.path, foreign_opened.package_id, &admitted).ok());
 assert(base.fpga.calls == programmed);
}

enum class StaticTrial { ordinary, empty, ram16k, missing_backend, changed_empty, changed_ram, program_failure };
void TestDe25StandardComputerUsesSharedDriverAndAllocatedSession(StaticTrial trial=StaticTrial::ordinary,bool configuration_timeout=false,bool concurrent_retirement_fault=false) {
 using namespace mister;using namespace mister::native;using namespace mister::native::generated;
 namespace dm=mister_test::de25_menu;
 Fixture base;dm::Operations operations;dm::SessionControl control(operations);
 const bool static_load=trial!=StaticTrial::ordinary;
 const bool selected=trial==StaticTrial::ram16k || trial==StaticTrial::changed_ram;
 base.fpga.supports_static=trial!=StaticTrial::missing_backend;
 auto d=mister_test::De25StandardDescriptor();
 const auto capabilities=FesComputerCapabilityVideoFixed720p60|FesComputerCapabilityKeyboardHid|
  FesComputerCapabilityGamepadPorts|FesComputerCapabilityAudioPcmS16Stereo48k|
  FesComputerCapabilityMediaZx81Tape|FesComputerCapabilityMediaZx81TapeWrite|FesComputerCapabilityVideoSessionDisplay;
 mister_test::AtomicComputerBridge bridge(capabilities,d.build.id);De25ComputerMmio registers(bridge);
 FesGp gp(registers,operations.clock,FesGpTransport::de25_computer);FesGpCoreDriver driver(gp);
 bridge.display=[&](unsigned op,unsigned index,unsigned argument){return control.Command(op,index,argument);};
 MenuDisplayDriver display(gp,operations.clock);
 LinuxDe25Menu presenter(operations.clock,operations,display,5);De25MenuCoreDriver menu_driver(presenter);
 De25VideoBringup video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},&driver,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,nullptr,&menu_driver);
 TempDirectory menu,game,expansion;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"de10_nano","de25_nano");ReplaceAll(&manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 ReplaceAll(&manifest,"0123456789abcdef0123456789abcdef",d.build.id);
 auto menu_manifest=manifest;
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 ReplaceAll(&manifest,"fes.pong","fes.zx81");ReplaceAll(&manifest,"fes-gp-v1","de25-linux-computer-v1");
 ReplaceAll(&manifest,"fes.simple-game","fes.computer");
 manifest.erase(manifest.find("[[interfaces]]"),manifest.find("[build]")-manifest.find("[[interfaces]]"));
 for(const auto& interface:d.interfaces)
  manifest+="\n[[interfaces]]\nid=\""+interface.id+"\"\nmajor=1\nminor="+std::to_string(interface.minor)+"\nrequired=true\n";
 const auto payload=ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
 menu.File("manifest.toml",menu_manifest);menu.File("core.rbf",payload);
 if(static_load) {
  ReplaceAll(&manifest,"format = 2","format = 5");
  ReplaceAll(&manifest,"de25-linux-computer-v1","de25-linux-static-computer-v1");
  manifest+="\n[[interfaces]]\nid=\"fes.expansion.zx81-bus\"\nmajor=2\nminor=0\nrequired=false\n";
  auto v5=ReadText("tests/fixtures/core-bundle-v5/manifests/valid-basic.toml");
  manifest+="\n"+v5.substr(v5.find("[static_expansion]"));
  game.File("persona.rbf",ReadText("tests/fixtures/core-bundle-v5/payloads/persona.rbf"));
 }
 game.File("manifest.toml",manifest);game.File("core.rbf",payload);
 OpenedCorePackage menu_package,game_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok()&&OpenCorePackage(game.path,"",&game_package).ok());
 Runtime runtime(hardware,base.log);assert(runtime.Start(menu.path,menu_package.package_id).ok());
 CoreCompositionRequest request;
 if(static_load) {
  const auto hash=[](const std::string& value){Sha256 h;h.Update(value.data(),value.size());return Sha256Hex(h.Final());};
  request.has_static_selection=true;auto& c=request.static_selection.composition;
  c.package_id=game_package.package_id;c.base_sha256=game_package.descriptor.payload.sha256;
  c.base_size=game_package.payload.size();c.persona_sha256=game_package.descriptor.static_expansion.sha256;
  c.persona_size=game_package.persona.size();c.control_build_id=game_package.descriptor.static_expansion.control_build_id;
  c.hardware_id=game_package.descriptor.static_expansion.hardware_id;
  if(selected) {
   auto partial=ReadText("tests/fixtures/core-bundle-v5/expansions/ram16k/manifest.json");
   ReplaceAll(&partial,"1ad97e43e69bdf5c70da5d3ec01dd8b86289fa6cfc920c3b83831638aacd7bb1",c.package_id);
   ReplaceAll(&partial,"0123456789abcdef0123456789abcdef",game_package.descriptor.build.id);
   ReplaceAll(&partial,"e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1",c.base_sha256);
   auto cart=ReadText("tests/fixtures/core-bundle-v5/expansions/ram16k/cart.rbf");
   expansion.File("manifest.json",partial);expansion.File("cart.rbf",cart);
   request.static_selection.expansion_path=expansion.path;
   c.expansion_id=hash(std::string("fes-expansion-v2")+std::string(1,'\0')+partial);
   c.hardware_id=0xc002b002u;c.persona_size=cart.size();c.persona_sha256=hash(cart);
  }
  std::string identity="fes-de25-static-composition-v1";
  for(const auto& field:{c.package_id,c.expansion_id,c.base_sha256,std::to_string(c.base_size),
   c.persona_sha256,std::to_string(c.persona_size),c.control_build_id,std::to_string(c.hardware_id)}) {
   identity.push_back('\0');identity+=field;
  }
  c.id=hash(identity);
  std::unique_ptr<AdmittedCorePackage> admitted;
  const auto preflight=hardware.AdmitCoreComposition(game.path,game_package.package_id,request,&admitted);
  const auto caps=hardware.capabilities();
  bool socket=false;
  for(const auto& abi:caps.abis)for(const auto& interface:abi.interfaces)
   if(abi.id=="fes.computer"&&interface.id=="fes.expansion.zx81-bus") {
    assert(interface.major==2&&interface.minor==0);socket=true;
   }
  if(!De25StaticEnabled() || !base.fpga.supports_static) {
   assert(!socket);
   assert(std::find(caps.programming_profiles.begin(),caps.programming_profiles.end(),"de25-linux-static-computer-v1")==caps.programming_profiles.end());
   assert(!preflight.ok()&&base.fpga.calls==1&&base.fpga.static_calls==0);return;
  }
  if(!preflight.ok())fprintf(stderr,"static admission: %s\n",preflight.message.c_str());
  assert(preflight.ok());
  assert(!hardware.AttachProgrammedBitstream(admitted.get(),game.path+"/core.rbf",c.base_sha256).ok());
  std::unique_ptr<AdmittedCorePackage> plain;
  assert(!hardware.AdmitCorePackage(game.path,game_package.package_id,&plain).ok());
  assert(socket);
  assert(std::find(caps.programming_profiles.begin(),caps.programming_profiles.end(),"de25-linux-static-computer-v1")!=caps.programming_profiles.end());
  if(trial==StaticTrial::changed_empty || trial==StaticTrial::changed_ram) {
   const auto path=trial==StaticTrial::changed_ram?expansion.path+"/cart.rbf":game.path+"/persona.rbf";
   const int fd=open(path.c_str(),O_WRONLY);assert(fd>=0);assert(pwrite(fd,"x",1,0)==1);assert(close(fd)==0);
   const auto programs=base.fpga.calls;assert(!hardware.LoadCore(std::move(admitted),2).error.ok());
   assert(base.fpga.calls==programs&&base.fpga.static_calls==0);return;
  }
  if(trial==StaticTrial::program_failure)base.fpga.fail_call=2;
 }
 const auto loaded=static_load?runtime.LoadComposedCore(game.path,game_package.package_id,request):runtime.LoadCore(game.path,game_package.package_id);
 if(trial==StaticTrial::program_failure) {
  assert(!loaded.ok()&&base.fpga.static_calls==1&&base.fpga.calls==3);
  assert(runtime.status().state==State::idle&&!runtime.status().menu_display.session);return;
 }
 if(!loaded.ok())fprintf(stderr,"standard DE25 launch: %s (%s)\n",loaded.message.c_str(),loaded.phase.c_str());
 assert(loaded.ok()&&!bridge.endpoint.held&&driver.OwnsAudio());
 assert(base.fpga.profiles.back()==(static_load?ProgrammingProfile::de25_linux_static_computer_v1:ProgrammingProfile::de25_linux_computer_v1)&&base.fpga.hps_ddr_calls==0);
 if(static_load) {
  assert(base.fpga.static_calls==1&&base.fpga.static_selection.id==request.static_selection.composition.id);
  assert(base.fpga.static_selection.hardware_id==(selected?0xc002b002u:0xc001a001u));
  assert(!runtime.LoadComposedCore(game.path,game_package.package_id,request).ok()&&base.fpga.static_calls==1);
 }
 const auto state=runtime.status();const auto generation=state.generation;
 if(static_load)assert(state.active_package.static_composition.id==request.static_selection.composition.id);
 assert(state.menu_display.session&&state.menu_display.frame_mapping&&!state.menu_display.available);
 assert(state.capabilities.media_units.size()==1&&state.capabilities.media_units[0].max_bytes==16384&&state.capabilities.media_units[0].saveable);
 if(const char* path=std::getenv("FES_TEST_DE25_STANDARD_PROTOCOL_STATUS_RECORD")) {
  std::ofstream output(path);output<<daemon::EncodeResponse(2,true,state,"de25-standard-producer-fixture")<<'\n';assert(output.good());
 }
 if(configuration_timeout) {
  assert(runtime.SetSessionDisplay(game_package.package_id,generation,true,true).ok());
  const auto opened=runtime.status().menu_display.generation;
  std::unique_ptr<MenuFrame> frame;assert(runtime.BeginMenuFrame(opened,&frame).ok());
  bool expired=false;
  operations.on_poll=[&] {
   if(!expired&&(operations.state.state&8)) {
    expired=true;operations.ready=false;operations.never_complete=true;
    operations.state.hardware_status&=~FesDe25ScanoutStatusDisplayReady;
    // Actual production deadline is10000ms; advance the existing fake clock
    // beyond it after accepted publication, without relaxing that deadline.
    operations.clock.now+=10001;
   }
  };
  if(concurrent_retirement_fault)operations.on_reap=[&]{operations.state.hardware_errors=0x8;operations.state.underflows=1;};
  const auto programs=base.fpga.calls;
  const auto publications=operations.published.size();const auto reaps=operations.reaps;
  MenuDisplayInfo info;
  const auto failure=runtime.PresentMenuFrame(opened,*frame,&info);
  assert(expired&&!failure.ok());
  const auto failed=runtime.status();
  assert(failed.state==State::running_development&&failed.generation==generation&&
   !failed.menu_display.available&&failed.menu_display.generation==0&&
   !bridge.endpoint.held&&base.fpga.calls==programs);
  assert(operations.published.size()==publications+1&&operations.reaps==reaps+1&&!operations.allocated&&!operations.grant_open);
  const auto allocations=operations.allocations;
  operations.ready=true;operations.never_complete=false;
  operations.state.hardware_status|=FesDe25ScanoutStatusDisplayReady;
  const auto shown=runtime.SetSessionDisplay(game_package.package_id,generation,true,true);
  assert(!runtime.PresentMenuFrame(opened,*frame,&info).ok());
  if(concurrent_retirement_fault) {
   assert(!shown.ok()&&operations.allocations==allocations&&operations.published.size()==publications+1);
   assert(operations.retirement_queries==1&&operations.retirement.hardware_errors==0x8&&operations.retirement.underflows==1);
   puts("PASS concurrent draining fault retained in receipt; config-timeout reopen refused without programming/CPUhold");
  } else {
   assert(shown.ok()&&operations.allocations==allocations+1);
   const auto fresh=runtime.status().menu_display.generation;
   assert(fresh&&fresh!=opened&&runtime.status().menu_display.displayed_sequence==0);
   assert(runtime.BeginMenuFrame(fresh,&frame).code==ErrorCode::invalid_request);frame.reset();
   assert(runtime.BeginMenuFrame(fresh,&frame).ok()&&runtime.PresentMenuFrame(fresh,*frame,&info).ok());
   assert(info.displayed_sequence==1&&operations.published.size()==publications+2);
   assert(runtime.SetSessionDisplay(game_package.package_id,generation,false,false).ok());
   puts("PASS config deadline cancellation: old frame not ACKed/replayed; fresh allocation/display generation reopens without programming/CPUhold");
  }
  bool original=false;
  for(const auto& record:base.log.records())
   if(record.operation=="session_display"&&record.phase=="present"&&record.error.message.find("deadline")!=std::string::npos)original=true;
  assert(original&&base.fpga.calls==programs&&!bridge.endpoint.held&&runtime.status().generation==generation);
  operations.on_poll=nullptr;operations.on_reap=nullptr;
  return;
 }
 for(unsigned cycle=0;cycle<3;++cycle) {
  assert(runtime.SetSessionDisplay(game_package.package_id,generation,true,true).ok());
  std::uint8_t slot=0;assert(hardware.MenuBackSlot(&slot).ok()&&slot==1);
  MenuDisplayInfo info;assert(PresentBackSlot(hardware,&info).ok()&&info.displayed_sequence==cycle+1);
  assert(runtime.SetSessionDisplay(game_package.package_id,generation,false,false).ok());
  assert(!bridge.endpoint.held&&base.fpga.calls==2);
 }
 const auto stopped=runtime.Stop();
 if(!stopped.ok())fprintf(stderr,"standard DE25 Stop: %s (%s), programs=%d\n",stopped.message.c_str(),stopped.phase.c_str(),base.fpga.calls);
 assert(stopped.ok()&&runtime.status().menu_display.available&&base.fpga.calls==3);
 assert(base.input.open_calls==0&&base.i2c.write_calls==0&&base.fpga.hps_ddr_calls==0);
 assert(control.submits==0&&control.quiesces>=3);
}

void TestDe25AllocatedMenuLaunchStopAndPinnedPeer(bool clean_shutdown = false)
{
 using namespace mister;using namespace mister::native;
 namespace dm=mister_test::de25_menu;
 Fixture base;dm::Operations operations;
 LinuxDe25Menu presenter(operations.clock,operations,5);De25MenuCoreDriver menu_driver(presenter);
 RecordingDriver computer(base.events);De25VideoBringup video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},nullptr,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,&computer,&menu_driver);
 TempDirectory menu,game;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"de10_nano","de25_nano");ReplaceAll(&manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 auto menu_manifest=manifest;
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 ReplaceAll(&menu_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 auto game_manifest=manifest;
 ReplaceAll(&game_manifest,"fes.pong","zx81");ReplaceAll(&game_manifest,"fes-gp-v1","de25-hps-first-v1");
 ReplaceAll(&game_manifest,"fes.simple-game","fes.computer");ReplaceAll(&game_manifest,"fes.gamepad","fes.keyboard.hid");
 game_manifest+="\n[[interfaces]]\nid=\"fes.media.zx81-tape\"\nmajor=1\nminor=0\nrequired=true\n";
 menu.File("manifest.toml",menu_manifest);game.File("manifest.toml",game_manifest);
 const auto payload=ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
 menu.File("core.rbf",payload);game.File("core.rbf",payload);
 OpenedCorePackage menu_package,game_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok()&&OpenCorePackage(game.path,"",&game_package).ok());
 const auto capabilities=hardware.capabilities();assert(capabilities.abis.size()==2&&capabilities.programming_profiles.size()==2);
 Runtime runtime(hardware,base.log);
 const auto started=runtime.Start(menu.path,menu_package.package_id);
 if(!started.ok())fprintf(stderr,"DE25 allocated MENU startup: %s (%s)\n",started.message.c_str(),started.phase.c_str());
 assert(started.ok());
 CapturedFrame safe_black;
 assert(runtime.CaptureFrame(FrameCaptureSource::display,&safe_black).ok());
 assert(safe_black.source=="menu"&&safe_black.capture_format=="bgrx8888"&&
  safe_black.width==1280&&safe_black.height==720&&safe_black.stride==1280u*3u&&
  safe_black.sequence==0&&safe_black.rgb24.size()==1280u*720u*3u&&
  std::all_of(safe_black.rgb24.begin(),safe_black.rgb24.end(),[](char pixel){return pixel==0;}));
 // Export the real serialized production capabilities for the independent
 // agent decoder regression; the regular test needs no output file.
 if(!clean_shutdown) {
  if(const char* path=std::getenv("FES_TEST_DE25_PROTOCOL_STATUS_RECORD")) {
   std::ofstream output(path);
   output<<daemon::EncodeResponse(2,true,runtime.status(),"de25-producer-fixture")<<'\n';
   assert(output.good());
  }
 }
 // The wire contract requires ABI identity order, regardless of which board
 // driver was constructed first. The agent refuses an unordered capability set.
 assert(capabilities.abis[0].id=="fes.application"&&capabilities.abis[1].id=="fes.computer");
 assert(runtime.status().menu_display.available&&runtime.status().menu_display.frame_mapping);
 const auto initial_generation=runtime.status().menu_display.generation;
 for(unsigned turn=0;turn<2;++turn) {
  assert(runtime.LoadCore(game.path,game_package.package_id).ok());
  assert(runtime.status().state==State::running_development&&!operations.allocated);
  assert(runtime.Stop().ok()&&runtime.status().menu_display.available);
 }
 assert(runtime.status().menu_display.generation>initial_generation);
 assert(operations.allocations==3&&operations.reaps==2&&operations.published.size()==6);
 assert(base.fpga.profiles==std::vector<ProgrammingProfile>({ProgrammingProfile::de25_linux_menu_v1,
  ProgrammingProfile::de25_hps_first_v1,ProgrammingProfile::de25_linux_menu_v1,
  ProgrammingProfile::de25_hps_first_v1,ProgrammingProfile::de25_linux_menu_v1}));
 assert(base.fpga.hps_ddr_calls==0&&base.i2c.write_calls==0&&base.input.open_calls==0);
 assert(runtime.LoadCore(menu.path,menu_package.package_id).ok());
 CapturedFrame active_menu_safe_black;
 const Error active_capture=runtime.CaptureFrame(FrameCaptureSource::display,&active_menu_safe_black);
 if(!active_capture.ok())fprintf(stderr,"DE25 active MENU capture: %s (%s)\n",active_capture.message.c_str(),active_capture.phase.c_str());
 assert(active_capture.ok());
 assert(active_menu_safe_black.source=="menu"&&active_menu_safe_black.capture_format=="bgrx8888"&&
  active_menu_safe_black.width==1280&&active_menu_safe_black.height==720&&
  active_menu_safe_black.stride==1280u*3u&&active_menu_safe_black.sequence==0&&
  active_menu_safe_black.rgb24.size()==1280u*720u*3u&&
  std::all_of(active_menu_safe_black.rgb24.begin(),active_menu_safe_black.rgb24.end(),[](char pixel){return pixel==0;}));
 assert(runtime.Stop().ok());
 if(clean_shutdown) {
  // No release while a computer owns the context. A normal Stop returns to
  // MENU; the final shutdown must prove drain and OWNER_IDLE before release.
  assert(runtime.LoadCore(game.path,game_package.package_id).ok());
  assert(!hardware.Shutdown().ok()&&base.fpga.release_calls==0);
  assert(runtime.Stop().ok());
  const int reaps=operations.reaps;
  base.fpga.on_release=[&] {
   assert(operations.reaps==reaps+1&&!operations.allocated&&!operations.grant_open&&!operations.peers);
  };
  assert(hardware.Shutdown().ok()&&base.fpga.release_calls==1);
  return;
 }
 int peer=-1;assert(presenter.Share(&peer).ok());const int programs=base.fpga.calls;
 assert(!hardware.Shutdown().ok()&&base.fpga.release_calls==0&&operations.peers==1);
 assert(!runtime.LoadCore(game.path,game_package.package_id).ok());
 assert(base.fpga.calls==programs&&runtime.status().state==State::reboot_required&&operations.peers==1);
 operations.Close(peer);assert(!runtime.Stop().ok()&&base.fpga.calls==programs);
 assert(!hardware.Shutdown().ok()&&base.fpga.release_calls==0);
}

void TestDe25MenuOutlastsRepeatedTransientUnderflows()
{
 using namespace mister;using namespace mister::native;
 namespace dm=mister_test::de25_menu;
 Fixture base;dm::Operations operations;
 LinuxDe25Menu presenter(operations.clock,operations,5);De25MenuCoreDriver menu_driver(presenter);
 RecordingDriver computer(base.events);De25VideoBringup video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},nullptr,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,&computer,&menu_driver);
 TempDirectory menu;
 auto menu_manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&menu_manifest,"de10_nano","de25_nano");ReplaceAll(&menu_manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 ReplaceAll(&menu_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 menu.File("manifest.toml",menu_manifest);
 menu.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage menu_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok());
 Runtime runtime(hardware,base.log);
 assert(runtime.Start(menu.path,menu_package.package_id).ok());

 const auto present=[&] {
  const auto generation=runtime.status().menu_display.generation;
  std::unique_ptr<MenuFrame> frame;MenuDisplayInfo info;
  assert(runtime.BeginMenuFrame(generation,&frame).ok());
  return runtime.PresentMenuFrame(generation,*frame,&info);
 };
 // One memory stall latches the allocation until it is retired.
 const auto stall=[&] {
  operations.poll_error=true;
  operations.on_reap=[&]{operations.poll_error=false;};
  const Error failed=present();
  operations.on_reap={};
  return failed;
 };

 // More stalls than one budget holds, all inside its window. Frames shown
 // for a second after each one prove that its reactivation worked.
 for(unsigned turn=0;turn<3*kMenuReactivationLimit;++turn) {
  assert(present().ok());
  operations.clock.now+=kMenuSteadyMs;
  assert(present().ok());
  const int programs=base.fpga.calls;
  assert(!stall().ok()&&base.fpga.calls==programs+1);
  assert(runtime.status().state==State::idle&&runtime.status().menu_display.available);
 }
 assert(operations.clock.now<kMenuReactivationWindowMs);

 // A display that fails again before it has been good for that long still
 // ends once the budget is spent.
 for(unsigned turn=1;turn<kMenuReactivationLimit;++turn) {
  assert(present().ok());operations.clock.now+=kMenuSteadyMs-1;assert(present().ok());
  assert(!stall().ok()&&runtime.status().menu_display.available);
 }
 const int programs=base.fpga.calls;
 assert(!stall().ok()&&base.fpga.calls==programs);
 assert(runtime.status().state==State::reboot_required&&!runtime.status().menu_display.available);
}

void TestDe25IdleDisplayHealthRecoversFaultedAllocation()
{
 using namespace mister;using namespace mister::native;
 namespace dm=mister_test::de25_menu;
 Fixture base;dm::Operations operations;
 LinuxDe25Menu presenter(operations.clock,operations,5);De25MenuCoreDriver menu_driver(presenter);
 RecordingDriver computer(base.events);De25VideoBringup video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},nullptr,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,&computer,&menu_driver);
 TempDirectory menu;
 auto menu_manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&menu_manifest,"de10_nano","de25_nano");ReplaceAll(&menu_manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 ReplaceAll(&menu_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 menu.File("manifest.toml",menu_manifest);
 menu.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage menu_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok());
 Runtime runtime(hardware,base.log);
 assert(runtime.Start(menu.path,menu_package.package_id).ok());

 // Healthy first health check keeps allocation ready and ShareMenuWindow working.
 operations.clock.now+=kMenuHealthIntervalMs;
 assert(runtime.CheckIdleDisplayHealth().ok());
 auto st=runtime.status();
 assert(st.menu_display.available&&st.menu_display.live.read&&st.menu_display.live.enabled&&!st.menu_display.live.faulted);
 int fd=-1;bool blitter=false;std::uint16_t minor=0;bool mapping=false;
 const auto gen1=st.menu_display.generation;
 assert(runtime.ShareMenuWindow(gen1,&fd,&blitter,&minor,true,&mapping).ok()&&fd>=0&&mapping);
 operations.Close(fd);fd=-1;

 // Transient DE25 Poll fault reactivates idle MENU onto a fresh allocation.
 operations.poll_error=true;
 operations.on_reap=[&]{operations.poll_error=false;};
 operations.clock.now+=kMenuHealthIntervalMs;
 const int allocs_before=operations.allocations;
 assert(!runtime.CheckIdleDisplayHealth().ok());
 operations.on_reap={};
 assert(operations.allocations==allocs_before+1);
 st=runtime.status();
 assert(st.menu_display.available&&st.menu_display.generation>gen1&&!st.menu_display.error.ok());
 assert(runtime.ShareMenuWindow(st.menu_display.generation,&fd,&blitter,&minor,true,&mapping).ok()&&fd>=0);
 operations.Close(fd);fd=-1;

 // Second fault immediately after reactivation latches unrecoverable and clears availability.
 operations.poll_error=true;
 operations.clock.now+=kMenuHealthIntervalMs;
 const int fpga_before=base.fpga.calls;
 assert(runtime.CheckIdleDisplayHealth().ok());
 st=runtime.status();
 assert(base.fpga.calls==fpga_before);
 assert(!st.menu_display.available&&st.menu_display.generation==0);
 assert(!st.menu_display.error.ok());
 assert(st.menu_display.live.read&&!st.menu_display.live.enabled&&st.menu_display.live.faulted&&st.menu_display.live.recovery_abandoned);
 assert(!runtime.ShareMenuWindow(gen1,&fd,&blitter,&minor,true,&mapping).ok()&&fd==-1);
}

void TestDe25ShareFailureClearsUnreadyMenuAvailability()
{
 using namespace mister;using namespace mister::native;
 namespace dm=mister_test::de25_menu;
 Fixture base;dm::Operations operations;
 LinuxDe25Menu presenter(operations.clock,operations,5);De25MenuCoreDriver menu_driver(presenter);
 RecordingDriver computer(base.events);De25VideoBringup video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},nullptr,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,&computer,&menu_driver);
 TempDirectory menu;
 auto menu_manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&menu_manifest,"de10_nano","de25_nano");ReplaceAll(&menu_manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 ReplaceAll(&menu_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 menu.File("manifest.toml",menu_manifest);
 menu.File("core.rbf",ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf"));
 OpenedCorePackage menu_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok());
 Runtime runtime(hardware,base.log);
 assert(runtime.Start(menu.path,menu_package.package_id).ok());

 // Fault presenter before ShareMenuWindow runs.
 operations.poll_error=true;
 MenuDisplayInfo info;
 assert(!presenter.ReadInfo(operations.clock.now+100,&info).ok());
 int fd=-1;bool blitter=false;std::uint16_t minor=0;bool mapping=false;
 const auto gen=runtime.status().menu_display.generation;
 const Error share_err=runtime.ShareMenuWindow(gen,&fd,&blitter,&minor,true,&mapping);
 assert(!share_err.ok()&&fd==-1);
 assert(share_err.message.find("DE25 MENU cannot share an unready allocation")==0);
 assert(share_err.message.find("grant=1 bootstrapped=1 faulted=1 revoke_failed=0")!=std::string::npos);
 const auto st=runtime.status();
 assert(!st.menu_display.available&&st.menu_display.generation==0&&st.menu_display.error.message==share_err.message);
}

void TestDe25QuiesceFailureAfterMenuRevokeRecoversIdleMenu()
{
 using namespace mister;using namespace mister::native;
 namespace dm=mister_test::de25_menu;
 struct FailingQuiesceDe25Video final : CoreVideoBringup, VideoBringup {
  bool fail_quiesce=false;
  bool SupportsPlatform(NativePlatform p) const override {return p==NativePlatform::de25_nano;}
  VideoResult BringUpCustom(std::uint64_t,bool=false) override {return {};}
  VideoResult BringUpSelected(CoreDriver&,std::uint64_t,bool=false) override {return {};}
  VideoResult BringUp(const IdleRecipe&,std::uint64_t) override {return {};}
  VideoQuiesceResult Quiesce(std::uint64_t) override {
   if(fail_quiesce){fail_quiesce=false;return {{ErrorCode::io_failed,"video quiesce failed","quiesce"},false};}
   return {};
  }
 };
 Fixture base;dm::Operations operations;
 LinuxDe25Menu presenter(operations.clock,operations,5);De25MenuCoreDriver menu_driver(presenter);
 RecordingDriver computer(base.events);FailingQuiesceDe25Video video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},nullptr,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,&computer,&menu_driver);
 TempDirectory menu,game;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"de10_nano","de25_nano");ReplaceAll(&manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 auto menu_manifest=manifest;
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 ReplaceAll(&menu_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 auto game_manifest=manifest;
 ReplaceAll(&game_manifest,"fes.pong","zx81");ReplaceAll(&game_manifest,"fes-gp-v1","de25-hps-first-v1");
 ReplaceAll(&game_manifest,"fes.simple-game","fes.computer");ReplaceAll(&game_manifest,"fes.gamepad","fes.keyboard.hid");
 game_manifest+="\n[[interfaces]]\nid=\"fes.media.zx81-tape\"\nmajor=1\nminor=0\nrequired=true\n";
 menu.File("manifest.toml",menu_manifest);game.File("manifest.toml",game_manifest);
 const auto payload=ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
 menu.File("core.rbf",payload);game.File("core.rbf",payload);
 OpenedCorePackage menu_package,game_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok()&&OpenCorePackage(game.path,"",&game_package).ok());
 Runtime runtime(hardware,base.log);
 assert(runtime.Start(menu.path,menu_package.package_id).ok());

 const auto gen1=runtime.status().menu_display.generation;
 video.fail_quiesce=true;
 const auto launch_err=runtime.LoadCore(game.path,game_package.package_id);
 assert(!launch_err.ok());
 // Quiesce revoked the menu allocation before failing, so Runtime must have
 // run LoadIdle recovery and re-allocated a shareable MENU grant.
 const auto st=runtime.status();
 assert(st.state==State::idle&&st.menu_display.available&&st.menu_display.generation>gen1);
 assert(operations.allocations==2);
 int fd=-1;bool blitter=false;std::uint16_t minor=0;bool mapping=false;
 assert(runtime.ShareMenuWindow(st.menu_display.generation,&fd,&blitter,&minor,true,&mapping).ok()&&fd>=0);
 operations.Close(fd);
}


// A DE25 firmware machine end to end: package admission, the bound ROM
// source, programming of the unpatched payload, upload while held, release.
enum class FirmwareTrial { launch, short_file, wrong_digest, wrong_link_size, patched_identity, no_source,
 linked_bitstream, held_rom_map, endpoint_without_upload, endpoint_other_size };
void TestDe25FirmwareMachineUploadsBeforeRelease(bool atari_st,FirmwareTrial trial=FirmwareTrial::launch,bool tracks=false) {
 using namespace mister;using namespace mister::native;using namespace mister::native::generated;
 namespace dm=mister_test::de25_menu;
 Fixture base;dm::Operations operations;dm::SessionControl control(operations);
 auto d=atari_st?mister_test::De25AtariStDescriptor():mister_test::De25SpectrumDescriptor(32768);
 if(tracks)d.interfaces.push_back({"fes.media.atari-st-floppy-tracks",1,0,false});
 const std::uint32_t bytes=static_cast<std::uint32_t>(d.rom.source_size);
 mister_test::AtomicComputerBridge bridge(atari_st?0x278fu:0x202fu,d.build.id,atari_st?
  std::make_pair(FesComputerAtariStFloppyGeometryMinBytes,FesComputerAtariStFloppyGeometryMaxBytes):
  std::make_pair(FesComputerSpectrumTapeMinBytes,FesComputerSpectrumTapeMaxBytes));
 bridge.endpoint.st_tracks=true;  // only the declaration lets one through
 bridge.endpoint.firmware_bytes=trial==FirmwareTrial::endpoint_without_upload?0:
  trial==FirmwareTrial::endpoint_other_size?bytes+1024:bytes;
 De25ComputerMmio registers(bridge);
 FesGp gp(registers,operations.clock,FesGpTransport::de25_computer);FesGpCoreDriver driver(gp);
 bridge.display=[&](unsigned op,unsigned index,unsigned argument){return control.Command(op,index,argument);};
 MenuDisplayDriver display(gp,operations.clock);
 LinuxDe25Menu presenter(operations.clock,operations,display,5);De25MenuCoreDriver menu_driver(presenter);
 De25VideoBringup video;
 NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
  operations.clock,base.log,base.idle,{},&driver,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
  NativePlatform::de25_nano,nullptr,&menu_driver);
 const auto hash=[](const std::string& value){Sha256 h;h.Update(value.data(),value.size());return Sha256Hex(h.Final());};
 TempDirectory menu,game,source;
 auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
 ReplaceAll(&manifest,"de10_nano","de25_nano");ReplaceAll(&manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
 ReplaceAll(&manifest,"0123456789abcdef0123456789abcdef",d.build.id);
 auto menu_manifest=manifest;
 ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
 ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
 menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
 ReplaceAll(&manifest,"fes.pong",d.core.id);ReplaceAll(&manifest,"fes-gp-v1","de25-linux-computer-v1");
 ReplaceAll(&manifest,"fes.simple-game","fes.computer");ReplaceAll(&manifest,"format = 2","format = 3");
 manifest.erase(manifest.find("[[interfaces]]"),manifest.find("[build]")-manifest.find("[[interfaces]]"));
 for(const auto& interface:d.interfaces)
  manifest+="\n[[interfaces]]\nid=\""+interface.id+"\"\nmajor="+std::to_string(interface.major)+
   "\nminor="+std::to_string(interface.minor)+"\nrequired="+(interface.required?"true":"false")+"\n";
 const auto payload=ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
 const std::string map="{\"format\":1,\"device\":\"A5EB013BB23BE4SCS\",\"encoding\":\""+
  std::string(trial==FirmwareTrial::held_rom_map?"cpu-csr-v1":"gp-firmware-upload-v1")+
  "\",\"base_sha256\":\""+hash(payload)+"\",\"source_size\":"+std::to_string(bytes)+"}\n";
 manifest+="\n[rom]\nid=\"machine-rom\"\nrole=\"firmware\"\nsource_size="+std::to_string(bytes)+
  "\nfile=\"rom-map.json\"\nsize="+std::to_string(map.size())+"\nsha256=\""+hash(map)+"\"\n";
 menu.File("manifest.toml",menu_manifest);menu.File("core.rbf",payload);
 game.File("manifest.toml",manifest);game.File("core.rbf",payload);game.File("rom-map.json",map);
 std::string image(bytes,'\0');
 for(std::size_t i=0;i<image.size();++i)image[i]=static_cast<char>((i*13+5)^(i>>9));
 source.File("machine.rom",trial==FirmwareTrial::short_file?image.substr(0,bytes-1024):image);
 const std::string rom=source.path+"/machine.rom";
 OpenedCorePackage menu_package,game_package;
 assert(OpenCorePackage(menu.path,"",&menu_package).ok()&&OpenCorePackage(game.path,"",&game_package).ok());
 assert(game_package.descriptor.format==3);
 Runtime runtime(hardware,base.log);assert(runtime.Start(menu.path,menu_package.package_id).ok());
 // The runtime tells a host that it delivers this package's firmware.
 bool advertised=false;
 bool coherent_advertised=false;
 for(const auto& abi:hardware.capabilities().abis)for(const auto& interface:abi.interfaces) {
  if(abi.id=="fes.computer"&&interface.id=="fes.fabric.firmware-upload"&&interface.major==1&&interface.minor==0)advertised=true;
  if(abi.id=="fes.core"&&abi.major==2&&abi.minor==0&&interface.id=="fes.fabric.de25-coherent-arena"&&interface.major==1&&interface.minor==0)coherent_advertised=true;
 }
 assert(advertised&&coherent_advertised&&hardware.capabilities().rom_linking==0);
	// pc386 is in the table, but nothing behind an HPS DDR window is
	// advertised until this runtime has a window backend.
	for(const auto& abi:hardware.capabilities().abis)for(const auto& interface:abi.interfaces)
		assert(interface.id!="fes.memory.hps-ddr"&&interface.id!="fes.fabric.de25-hps-window"&&
			interface.id!="fes.fabric.de25-ata-paged"&&interface.id!="fes.media.ata-disk"&&
			interface.id!="fes.pc386.machine"&&interface.id!="fes.media.pc-floppy");
 CoreROMLink link;
 link.rom_id="machine-rom";link.map_sha256=hash(map);link.source_sha256=hash(image);link.source_size=bytes;
 link.programmed_sha256=hash(payload);link.programmed_size=payload.size();
 if(trial==FirmwareTrial::wrong_digest)link.source_sha256=hash(image+"x");
 if(trial==FirmwareTrial::wrong_link_size)link.source_size=bytes-1024;
 if(trial==FirmwareTrial::patched_identity)link.programmed_sha256=hash(payload+"x");
 const int programs=base.fpga.calls;
 const auto requests=bridge.endpoint.requests.size();
 const Error loaded=trial==FirmwareTrial::no_source?runtime.LoadCore(game.path,game_package.package_id):
  trial==FirmwareTrial::linked_bitstream?runtime.LoadROMCore(game.path,game_package.package_id,game.path+"/core.rbf",link):
  runtime.LoadFirmwareCore(game.path,game_package.package_id,"",rom,link);
 const bool endpoint_failure=trial==FirmwareTrial::endpoint_without_upload||trial==FirmwareTrial::endpoint_other_size;
 if(trial!=FirmwareTrial::launch) {
  if(loaded.ok())fprintf(stderr,"firmware trial %d admitted\n",static_cast<int>(trial));
  assert(!loaded.ok()&&bridge.endpoint.held&&bridge.endpoint.firmware_state!=FesFirmwareUploadStateReady);
  // Everything the sealed package or the link decides is refused before the
  // FPGA is touched. Only the live endpoint can refuse after programming.
  if(!endpoint_failure)assert(base.fpga.calls==programs&&bridge.endpoint.requests.size()==requests);
  else {
   assert(base.fpga.calls>programs&&loaded.phase=="firmware");
   for(const auto& request:bridge.endpoint.requests)
    assert(request.opcode!=FesFirmwareUploadOpcodeBegin&&request.opcode!=FesFirmwareUploadOpcodeData&&
     !(request.opcode==FesComputerOpcodeExecution&&request.argument==FesComputerExecutionRelease));
  }
  return;
 }
 if(!loaded.ok())fprintf(stderr,"DE25 firmware launch: %s (%s)\n",loaded.message.c_str(),loaded.phase.c_str());
 assert(loaded.ok()&&!bridge.endpoint.held&&driver.OwnsAudio());
 assert(base.fpga.profiles.back()==ProgrammingProfile::de25_linux_computer_v1&&base.fpga.hps_ddr_calls==0);
 assert(bridge.endpoint.firmware_state==FesFirmwareUploadStateReady&&
  std::string(bridge.endpoint.firmware.begin(),bridge.endpoint.firmware.end())==image);
 // Identity, then the whole image, then the one release.
 std::size_t last_identity=0,first_firmware=0,commit=0,release=0,releases=0;
 for(std::size_t i=requests;i<bridge.endpoint.requests.size();++i) {
  const auto& request=bridge.endpoint.requests[i];
  if(request.opcode==FesComputerOpcodeIdentity)last_identity=i;
  if(request.opcode==FesFirmwareUploadOpcodeInfo&&!first_firmware)first_firmware=i;
  if(request.opcode==FesFirmwareUploadOpcodeCommit)commit=i;
  if(request.opcode==FesComputerOpcodeExecution&&request.argument==FesComputerExecutionRelease){release=i;++releases;}
 }
 assert(last_identity&&last_identity<first_firmware&&first_firmware<commit&&commit<release&&releases==1);
 const auto state=runtime.status();
 assert(state.state==State::running_development&&state.active_package.rom_link.source_sha256==link.source_sha256&&
  state.active_package.rom_link.programmed_sha256==game_package.descriptor.payload.sha256);
 bool active=false;
 for(const auto& interface:state.capabilities.active_interfaces)active=active||interface.id=="fes.fabric.firmware-upload";
 assert(active&&state.capabilities.media_units.size()==1&&state.menu_display.session);
 if(atari_st) {
  // A bound library disk reports its binding on DE25 as it does on the DE10:
  // a persistent package whose disk carries no binding is not a valid status.
  TempDirectory media,storage;
  const std::string disk=ComputerDisk(737280),path=media.File("desk.st",disk);
  Sha256 h;h.Update(disk.data(),disk.size());
  MediaDataBinding binding;binding.game_id="de25-st-desk";binding.base_media_id=Sha256Hex(h.Final());binding.unit=0;
  const auto inserted=runtime.InsertLibraryMedia(path,game_package.package_id,state.generation,0,737280,storage.path,binding);
  if(!inserted.ok())fprintf(stderr,"DE25 library disk: %s (%s)\n",inserted.message.c_str(),inserted.phase.c_str());
  assert(inserted.ok());
  const auto unit=runtime.status().capabilities.media_units[0];
  assert(unit.state==MediaUnitState::ready&&unit.persistence_mode=="persistent"&&
   unit.game_id==binding.game_id&&unit.base_media_id==binding.base_media_id&&unit.revision=="absent"&&unit.saveable);
  // An image of raw tracks takes the drive of a core that declares them. It
  // keeps the binding, but nothing of it is ever read back or saved.
  std::string raw(2752512,'\0');for(std::size_t i=0;i<raw.size();i+=509)raw[i]=static_cast<char>(i>>8|1);
  const std::string raw_path=media.File("original.raw",raw);
  Sha256 r;r.Update(raw.data(),raw.size());
  MediaDataBinding original;original.game_id="de25-st-original";original.base_media_id=Sha256Hex(r.Final());original.unit=0;
  const auto insert=[&]{return runtime.InsertLibraryMedia(raw_path,game_package.package_id,runtime.status().generation,0,2752512,storage.path,original);};
  const auto reads=[&]{unsigned n=0;for(const auto& request:bridge.endpoint.requests)n+=request.opcode==FesComputerOpcodeMediaSnapshotData;return n;};
  if(!tracks) assert(!insert().ok()&&runtime.status().capabilities.media_units[0].base_media_id==binding.base_media_id);
  else {
   assert(insert().ok());
   const auto raw_unit=runtime.status().capabilities.media_units[0];
   assert(raw_unit.state==MediaUnitState::ready&&raw_unit.game_id==original.game_id&&raw_unit.revision=="absent"&&!raw_unit.saveable&&
    raw_unit.max_bytes==FesComputerAtariStFloppyGeometryMaxBytes);
   assert(std::string(bridge.endpoint.unit(0).data.begin(),bridge.endpoint.unit(0).data.end())==raw);
   const unsigned before=reads();
   assert(insert().ok()&&reads()==before);
  }
  const unsigned before_stop=reads();
  assert(runtime.Stop().ok()&&runtime.status().state==State::idle);
  assert(tracks==(reads()==before_stop));
  if(tracks) {
   // A game can start from one too.
   InitialComputerMedia initial;initial.path=raw_path;initial.size=2752512;initial.data_root=storage.path;initial.binding=original;
   bridge.endpoint.unit(0).state=FesComputerMediaStateEmpty; // programming clears the drive
   const Error started=runtime.LoadFirmwareCore(game.path,game_package.package_id,"",rom,link,&initial);
   if(!started.ok())fprintf(stderr,"DE25 raw start disk: %s (%s)\n",started.message.c_str(),started.phase.c_str());
   assert(started.ok());
   assert(std::string(bridge.endpoint.unit(0).data.begin(),bridge.endpoint.unit(0).data.end())==raw);
   assert(runtime.status().capabilities.media_units[0].base_media_id==original.base_media_id);
   assert(runtime.Stop().ok()&&reads()==before_stop);
   const auto unsaved=storage.path+"/"+MediaDataNamespace(MediaDataIdentity{d.core.id,original.game_id,original.base_media_id,0});
   struct stat st;assert(stat((unsaved+"/record.bin").c_str(),&st)!=0);rmdir(unsaved.c_str());
  }
  const auto ns=storage.path+"/"+MediaDataNamespace(MediaDataIdentity{d.core.id,binding.game_id,binding.base_media_id,0});
  if(DIR* dir=opendir(ns.c_str())) {
   while(const dirent* entry=readdir(dir))
    if(std::string(entry->d_name)!="."&&std::string(entry->d_name)!="..")assert(unlink((ns+"/"+entry->d_name).c_str())==0);
   closedir(dir);assert(rmdir(ns.c_str())==0);
  }
  return;
 }
 assert(runtime.Stop().ok()&&runtime.status().state==State::idle);
}

// With adf the machine declares fes.media.pc-floppy-adf: both drives take an
// ADF image and no PC disk, and one drive at a time may write a disk. Its hard
// disk is a fes.fabric.de25-ata-paged-large one. With tracks it declares
// fes.media.pc-floppy-tracks as well, and only then takes an image of raw tracks.
void TestDe25Pc386PagedAtaAndFloppyLifecycle(bool adf = false, bool tracks = false) {
	using namespace mister;
	using namespace mister::native;
	using namespace mister::native::generated;
	namespace dm = mister_test::de25_menu;
	Fixture base;
	dm::Operations operations;
	base.clock.has_local = true;
	base.clock.local.tm_year = 126;
	base.clock.local.tm_mday = 1;
	base.clock.local.tm_wday = 4;
	dm::SessionControl control(operations);
	auto d = mister_test::De25Pc386Descriptor();
	const std::uint32_t rom_bytes = 65536;
	if (adf) {
		// As an Amiga: an uploaded ROM and no machine record.
		d.interfaces.erase(std::remove_if(d.interfaces.begin(), d.interfaces.end(), [](const CoreInterface& i) {
			return i.id == FesComputerInterfacePersistenceWordsID || i.id == FesComputerInterfacePc386MachineID;
		}), d.interfaces.end());
		d.interfaces.push_back({"fes.media.pc-floppy-adf", 1, 0, true});
		if (tracks) d.interfaces.push_back({"fes.media.pc-floppy-tracks", 1, 0, false});
		d.interfaces.push_back({"fes.fabric.firmware-upload", 1, 0, true});
		d.interfaces.push_back({"fes.fabric.de25-ata-paged-large", 1, 0, false});
	}
	std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardEvents |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityVideoSessionDisplay |
		FesComputerCapabilityMediaAtaDisk | FesComputerCapabilityPersistenceWords |
		FesComputerCapabilityPc386Machine | FesComputerCapabilityRtcWallClock |
		FesComputerCapabilityMediaPcFloppy;
	if (adf) caps &= ~(FesComputerCapabilityPersistenceWords | FesComputerCapabilityPc386Machine);
	mister_test::AtomicComputerBridge bridge(caps, d.build.id, {1, 2048});
	bridge.endpoint.ata_paged = true;
	bridge.endpoint.ata_large = adf;
	if (adf) bridge.endpoint.firmware_bytes = rom_bytes;
	bridge.endpoint.abi_minor = 1;
	bridge.endpoint.verify_reads = 0;
	bridge.endpoint.floppy_adf = adf;
	bridge.endpoint.floppy_tracks = tracks;
	base.disk_operations.region.assign(4u << 20, 0xee);
	base.disk_operations.floppy.assign(2 * FesComputerPcFloppyWindowStride, 0xee);
	bridge.endpoint.window = &base.disk_operations.region;
	for (unsigned k = 0; k < 2; ++k) {
		bridge.endpoint.floppies[k].region = &base.disk_operations.floppy;
		bridge.endpoint.floppies[k].offset = k * FesComputerPcFloppyWindowStride;
	}
	De25ComputerMmio registers(bridge);
	FesGp gp(registers, base.clock, FesGpTransport::de25_computer);
	FesGpCoreDriver driver(gp);
	MenuDisplayDriver display(gp, base.clock);
	LinuxDe25Menu presenter(base.clock, operations, display, 5);
	De25MenuCoreDriver menu_driver(presenter);
	De25VideoBringup video;
	NativeHardware hardware(base.opener, base.fpga, video, video, base.input, base.input_identity,
		base.clock, base.log, base.idle, {}, &driver, {"/tmp"}, SplashIdle(), &presenter, &presenter,
		&base.disk_window, NativePlatform::de25_nano, nullptr, &menu_driver);
	struct PagedWindowOwner final : De25WindowOperations {
		PagedWindowOwner(std::vector<std::string>& ev, const std::string& build) : events(ev) {
			assert(De25BuildWords(build, &grant.build_id).ok());
			grant.generation = 3;
			grant.version = FesDe25HpsWindowVersion;
			grant.span = FesDe25HpsWindowSpan;
			grant.status = FesDe25HpsWindowStatusGranted | FesDe25HpsWindowStatusHeld | FesDe25HpsWindowStatusDrained;
		}
		bool Available() override { return available; }
		Error Allocate(int* w) override { events.push_back("window.allocate"); *w = 40; return {}; }
		Error Info(int, De25WindowGrant* out) override { *out = grant; return {}; }
		Error Grant(int w, std::uint64_t offset, std::uint64_t bytes, int* fd) override {
			assert(w == 40 && offset == FesDe25AtaPagedWindowOffset && bytes == FesDe25AtaPagedWindowBytes && !granted);
			granted = true; *fd = 41; return {};
		}
		Error Map(int fd, std::size_t bytes, void** mapping) override {
			assert(fd == 41 && bytes == FesDe25AtaPagedWindowBytes);
			mapped = true; *mapping = ring.data(); return {};
		}
		void Unmap(void* mapping, std::size_t bytes) override {
			assert(mapping == ring.data() && bytes == FesDe25AtaPagedWindowBytes);
			mapped = false;
		}
		Error Revoke(int fd) override { assert(fd == 41); return {}; }
		Error Release(int) override { events.push_back("window.release"); return {}; }
		void Close(int fd) override { if (fd == 41) granted = false; }
		std::vector<std::string>& events;
		De25WindowGrant grant;
		std::vector<unsigned char> ring = std::vector<unsigned char>(FesDe25AtaPagedWindowBytes, 0);
		bool available = true, granted = false, mapped = false;
	} owner(base.events, d.build.id);
	De25HpsWindow window(owner);
	hardware.SetHpsWindow(&window);
	// On DE25 HPS-window machines, driver quiesce drains the display plane
	// before releasing the HPS window and revoking the menu scanout.
	bridge.display = [&](unsigned op, unsigned index, unsigned argument) -> std::pair<unsigned, std::uint16_t> {
		if (op == FesApplicationOpcodeMenuControl && index == 0 && argument == FesApplicationMenuControlQuiesce &&
			window.IsOpen()) {
			control.enabled = false;
			control.quiesced = true;
			++control.quiesces;
			return {0u, 0u};
		}
		return control.Command(op, index, argument);
	};
	const auto payload = ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
	TempDirectory menu, game, data, media, images;
	auto manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "de10_nano", "de25_nano");
	ReplaceAll(&manifest, "5CSEBA6U23I7", "A5EB013BB23BE4SCS");
	ReplaceAll(&manifest, "0123456789abcdef0123456789abcdef", d.build.id);
	auto menu_manifest = manifest;
	ReplaceAll(&menu_manifest, "fes.pong", "fes.menu");
	ReplaceAll(&menu_manifest, "fes-gp-v1", "de25-linux-menu-v1");
	ReplaceAll(&menu_manifest, "fes.simple-game", "fes.application");
	ReplaceAll(&menu_manifest, "fes.gamepad", "fes.video.menu-display");
	menu_manifest += "\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
	ReplaceAll(&manifest, "fes.pong", d.core.id);
	ReplaceAll(&manifest, "fes-gp-v1", d.target.programming_profile);
	ReplaceAll(&manifest, "fes.simple-game", d.abi.id);
	ReplaceAll(&manifest, "minor = 0", "minor = 1");
	manifest.erase(manifest.find("[[interfaces]]"), manifest.find("[build]") - manifest.find("[[interfaces]]"));
	for (const auto& interface : d.interfaces)
		manifest += "\n[[interfaces]]\nid=\"" + interface.id + "\"\nmajor=" + std::to_string(interface.major) +
			"\nminor=" + std::to_string(interface.minor) + "\nrequired=" + (interface.required ? "true" : "false") + "\n";
	const auto hash = [](const std::string& value) { Sha256 h; h.Update(value.data(), value.size()); return Sha256Hex(h.Final()); };
	const std::string rom(rom_bytes, '\x4e');
	CoreROMLink link;
	if (adf) {
		const std::string map = "{\"format\":1,\"device\":\"A5EB013BB23BE4SCS\",\"encoding\":\"gp-firmware-upload-v1\","
			"\"base_sha256\":\"" + hash(payload) + "\",\"source_size\":" + std::to_string(rom_bytes) + "}\n";
		ReplaceAll(&manifest, "format = 2", "format = 3");
		manifest += "\n[rom]\nid=\"machine-rom\"\nrole=\"firmware\"\nsource_size=" + std::to_string(rom_bytes) +
			"\nfile=\"rom-map.json\"\nsize=" + std::to_string(map.size()) + "\nsha256=\"" + hash(map) + "\"\n";
		game.File("rom-map.json", map);
		link = {"machine-rom", hash(map), hash(rom), hash(payload), rom_bytes, payload.size()};
	}
	const std::string rom_path = images.File("machine.rom", rom);
	menu.File("manifest.toml", menu_manifest);
	menu.File("core.rbf", payload);
	game.File("manifest.toml", manifest);
	game.File("core.rbf", payload);
	OpenedCorePackage menu_package, game_package;
	assert(OpenCorePackage(menu.path, "", &menu_package).ok() && OpenCorePackage(game.path, "", &game_package).ok());
	Runtime runtime(hardware, base.log);
	assert(runtime.Start(menu.path, menu_package.package_id).ok());
	bool has_floppy = false, has_paged = false;
	for (const auto& abi : hardware.capabilities().abis)
		for (const auto& interface : abi.interfaces)
			if (abi.id == "fes.computer") {
				if (interface.id == "fes.media.pc-floppy" && interface.major == 1 && interface.minor == 0) has_floppy = true;
				if (interface.id == "fes.fabric.de25-ata-paged" && interface.major == 1 && interface.minor == 0) has_paged = true;
			}
	assert(has_floppy && has_paged);
	owner.available = false;
	for (const auto& abi : hardware.capabilities().abis)
		for (const auto& interface : abi.interfaces)
			assert(interface.id != "fes.media.pc-floppy" && interface.id != "fes.fabric.de25-ata-paged");
	owner.available = true;
	base.fpga.on_program = [&] {
		bridge.endpoint.Reset();
		for (auto& f : bridge.endpoint.floppies) f.Reset(1);
		bridge.held = 0;
		bridge.display_response = false;
	};
	const auto rm_dir = [](const std::string& path) {
		if (DIR* dir = opendir(path.c_str())) {
			while (const dirent* entry = readdir(dir))
				if (std::string(entry->d_name) != "." && std::string(entry->d_name) != "..")
					assert(unlink((path + "/" + entry->d_name).c_str()) == 0);
			closedir(dir);
			assert(rmdir(path.c_str()) == 0);
		}
	};
	const std::uint32_t hd_bytes = 2u << 20;
	const std::string hd_base(hd_bytes, '\x5a');
	Sha256 hd_hash;
	hd_hash.Update(hd_base.data(), hd_base.size());
	AtaDiskImage disk{images.File("disk.img", hd_base), hd_bytes, Sha256Hex(hd_hash.Final()), media.path, 4, 16, 63, 1};
	if (adf) {
		// Past 8 GiB, with a geometry only the large interface allows.
		disk = {images.path + "/large.img", 10277535744ull, std::string(64, 'e'), media.path, 19914, 16, 63, 0};
		mister_test::MakeListedSparseImage(disk.path, disk.size, disk.base_media_id);
	}
	const auto load = [&](const AtaDiskImage* hard, const std::vector<InitialComputerMedia>* floppies) {
		return adf ? runtime.LoadFirmwareCore(game.path, game_package.package_id, data.path, rom_path, link, nullptr,
			"ultima-vi", hard, floppies) :
			runtime.LoadLibraryCore(game.path, game_package.package_id, data.path, "ultima-vi", hard, nullptr, floppies);
	};
	const auto loaded = load(&disk, nullptr);
	if (!loaded.ok())
		std::fprintf(stderr, "DE25 pc386 load failed: %s (phase=%s)\n", loaded.message.c_str(), loaded.phase.c_str());
	assert(loaded.ok());
	assert(!bridge.endpoint.held && owner.granted && owner.mapped);
	if (adf) {
		assert(unlink(disk.path.c_str()) == 0 && unlink((disk.path + ".chunks").c_str()) == 0);
		assert(bridge.endpoint.disk_geometry == std::vector<unsigned>({20073312, 19914, 16, 63}));
	}
	if (adf) assert(std::string(bridge.endpoint.firmware.begin(), bridge.endpoint.firmware.end()) == rom);
	auto status = runtime.status();
	const auto gen = status.generation;
	std::vector<std::uint8_t> drives;
	for (const auto& unit : status.capabilities.media_units)
		if (unit.interface.id == FesComputerInterfaceMediaPcFloppyID) {
			drives.push_back(unit.unit);
			assert(unit.state == MediaUnitState::empty && unit.min_bytes == (adf ? 901120u : 163840u) &&
				unit.max_bytes == (adf ? 901120u : 2949120u));
		}
	assert(drives == std::vector<std::uint8_t>({1, 2}));
	assert(status.capabilities.media_units[0].interface.id == FesComputerInterfaceMediaAtaDiskID &&
		status.capabilities.media_units[0].max_bytes == FesDe25AtaPagedMaxBytes);
	const auto MakeFloppy = [&](const std::string& name, std::uint32_t size, MediaDataBinding* binding) {
		std::string bytes(size, '\0');
		for (std::uint32_t at = 0; at < size; ++at) bytes[at] = static_cast<char>(at * 7 + (at >> 11) + size);
		Sha256 h;
		h.Update(bytes.data(), bytes.size());
		binding->game_id = "ultima-vi";
		binding->base_media_id = Sha256Hex(h.Final());
		return images.File(name, bytes);
	};
	MediaDataBinding a1440, a720, b1200;
	const std::string a1440_path = MakeFloppy("a1440.img", 1474560, &a1440);
	const std::string a720_path = MakeFloppy("a720.img", 737280, &a720);
	const std::string b1200_path = MakeFloppy("b1200.img", 1228800, &b1200);
	a1440.unit = 1;
	a720.unit = 1;
	b1200.unit = 2;
	b1200.write_protected = true;
	MediaDataBinding df0;
	const std::string adf_path = MakeFloppy("workbench.adf", 901120, &df0);
	df0.unit = 1;
	if (adf) {
		const auto refused = [&](const std::string& path, std::uint32_t size, const MediaDataBinding& binding) {
			const auto before = bridge.endpoint.requests.size();
			return runtime.InsertLibraryMedia(path, game_package.package_id, gen, binding.unit, size, media.path,
				binding).code == ErrorCode::invalid_request && bridge.endpoint.requests.size() == before;
		};
		assert(refused(a1440_path, 1474560, a1440) && refused(b1200_path, 1228800, b1200));
		assert(runtime.InsertLibraryMedia(adf_path, game_package.package_id, gen, 1, 901120, media.path, df0).ok());
		assert(bridge.endpoint.floppies[0].state == 3 && !bridge.endpoint.floppies[0].write_protect &&
			bridge.endpoint.floppies[0].geometry == std::vector<unsigned>({1760, 0, 80, 2, 11}));
		auto df1 = df0;
		df1.unit = 2;
		assert(refused(adf_path, 901120, df1));
		df1.write_protected = true;
		assert(runtime.InsertLibraryMedia(adf_path, game_package.package_id, gen, 2, 901120, media.path, df1).ok());
		assert(bridge.endpoint.floppies[1].state == 3 && bridge.endpoint.floppies[1].write_protect);
		base.disk_operations.floppy[512] ^= 0x5a;
		bridge.endpoint.GuestFloppyWrite(1);
		const std::vector<std::uint8_t> written(base.disk_operations.floppy.begin(),
			base.disk_operations.floppy.begin() + 901120);
		assert(runtime.EjectMedia(game_package.package_id, gen, 1).ok());
		// Out of DF0:, the disk may go into DF1: with its saved changes.
		df1.write_protected = false;
		assert(runtime.InsertLibraryMedia(adf_path, game_package.package_id, gen, 2, 901120, media.path, df1).ok());
		assert(std::equal(written.begin(), written.end(),
			base.disk_operations.floppy.begin() + FesComputerPcFloppyWindowStride));
		// Raw tracks, with a record like any other disk's: the core's drive never writes them.
		MediaDataBinding protected_disk;
		const std::string tracks_path = MakeFloppy("protected.ipf", 2752512, &protected_disk);
		protected_disk.unit = 1;
		std::size_t active = 0;
		for (const auto& interface : runtime.status().capabilities.active_interfaces)
			active += interface.id == "fes.media.pc-floppy-tracks";
		assert(active == (tracks ? 1u : 0u));
		if (tracks) {
			const auto inserted = runtime.InsertLibraryMedia(tracks_path, game_package.package_id, gen, 1, 2752512,
				media.path, protected_disk);
			if (!inserted.ok())
				std::fprintf(stderr, "%s: %s\n", inserted.phase.c_str(), inserted.message.c_str());
			assert(inserted.ok());
			assert(bridge.endpoint.floppies[0].state == 3 &&
				bridge.endpoint.floppies[0].geometry == std::vector<unsigned>({5376, 0, 84, 2, 32}));
			assert(runtime.EjectMedia(game_package.package_id, gen, 1).ok());
		} else {
			assert(refused(tracks_path, 2752512, protected_disk));
		}
		assert(runtime.Stop().ok());
		// From its floppy alone, with the saved changes and the ROM, before release.
		std::fill(base.disk_operations.floppy.begin(), base.disk_operations.floppy.end(), 0xee);
		const std::vector<InitialComputerMedia> boot{{adf_path, media.path, 901120, df0}};
		const auto from_floppy = load(nullptr, &boot);
		if (!from_floppy.ok())
			std::fprintf(stderr, "floppy load failed: %s (phase=%s)\n", from_floppy.message.c_str(), from_floppy.phase.c_str());
		assert(runtime.status().core_data.mode == "persistent");
		assert(from_floppy.ok() && !bridge.endpoint.held && !owner.mapped &&
			bridge.endpoint.firmware_state == FesFirmwareUploadStateReady && bridge.endpoint.floppies[0].state == 3 &&
			std::equal(written.begin(), written.end(), base.disk_operations.floppy.begin()));
		assert(runtime.Stop().ok());
		const std::vector<InitialComputerMedia> boot_tracks{{tracks_path, media.path, 2752512, protected_disk}};
		assert(load(nullptr, &boot_tracks).ok() == tracks);
		if (tracks) assert(runtime.Stop().ok());
		rm_dir(media.path + "/" + MediaDataNamespace({"fes.pc386", protected_disk.game_id, protected_disk.base_media_id, kPc386FloppyNamespaceUnit}));
		rm_dir(media.path + "/" + MediaDataNamespace({"fes.pc386", df0.game_id, df0.base_media_id, kPc386FloppyNamespaceUnit}));
		rm_dir(media.path + "/" + MediaDataNamespace({"fes.pc386", "ultima-vi", disk.base_media_id, 0}));
		rm_dir(data.path + "/" + CoreDataNamespace("fes.pc386"));
		return;
	}
	assert(runtime.InsertLibraryMedia(adf_path, game_package.package_id, gen, 1, 901120, media.path, df0).code ==
		ErrorCode::invalid_request);
	assert(runtime.InsertLibraryMedia(a1440_path, game_package.package_id, gen, 1, 1474560, media.path, a1440).ok());
	assert(runtime.InsertLibraryMedia(b1200_path, game_package.package_id, gen, 2, 1228800, media.path, b1200).ok());
	assert(bridge.endpoint.floppies[0].state == 3 && !bridge.endpoint.floppies[0].write_protect);
	assert(bridge.endpoint.floppies[1].state == 3 && bridge.endpoint.floppies[1].write_protect);
	base.disk_operations.floppy[512] ^= 0x5a;
	bridge.endpoint.GuestFloppyWrite(1);
	const std::vector<std::uint8_t> written(base.disk_operations.floppy.begin(),
		base.disk_operations.floppy.begin() + 1474560);
	assert(runtime.InsertLibraryMedia(a720_path, game_package.package_id, gen, 1, 737280, media.path, a720).ok());
	assert(bridge.endpoint.floppies[0].state == 3 && bridge.endpoint.floppies[0].geometry ==
		std::vector<unsigned>({1440, 0, 80, 2, 9}));
	const MediaDataIdentity a1440_id{"fes.pc386", a1440.game_id, a1440.base_media_id, kPc386FloppyNamespaceUnit};
	std::unique_ptr<MediaDataFile> record;
	assert(MediaDataFile::Open(media.path, a1440_id, &record).ok());
	MediaDiskRecord saved;
	assert(record->Read(&saved).ok() && saved.bytes == written && saved.revision != "absent");
	record.reset();
	base.disk_operations.floppy[1024] ^= 0x33;
	bridge.endpoint.GuestFloppyWrite(1);
	const std::vector<std::uint8_t> a720_written(base.disk_operations.floppy.begin(),
		base.disk_operations.floppy.begin() + 737280);
	assert(runtime.Stop().ok() && runtime.status().state == State::idle);
	assert(control.quiesces >= 1 && operations.reaps >= 1 && !owner.granted && !owner.mapped &&
		Count(base.events, "window.release") == 1);
	const MediaDataIdentity a720_id{"fes.pc386", a720.game_id, a720.base_media_id, kPc386FloppyNamespaceUnit};
	assert(MediaDataFile::Open(media.path, a720_id, &record).ok());
	assert(record->Read(&saved).ok() && saved.bytes == a720_written && saved.revision != "absent");
	record.reset();
	const MediaDataIdentity b_id{"fes.pc386", b1200.game_id, b1200.base_media_id, kPc386FloppyNamespaceUnit};
	struct stat b_stat{};
	assert(stat((media.path + "/" + MediaDataNamespace(b_id)).c_str(), &b_stat) != 0);

	// PR shell activation reuses the paged server while the guest is held.
	// Save a real sector and keep the server mapped until after Hold.
	std::array<std::uint32_t, 4> words{};
	assert(De25BuildWords(d.build.id, &words).ok());
	assert(window.Open(words).ok());
	bridge.endpoint.Reset();
	driver.BeginSession();
	CoreDescriptor pr_desc = d;
	pr_desc.core.id = "fes.pc286";
	CoreDriverContext pr_context;
	pr_context.descriptor = &pr_desc;
	pr_context.expected_core = "fes.pc286";
	pr_context.generation = 100;
	const auto pr_identified = driver.Identify(pr_context, base.clock.NowMs() + 10000);
	if (!pr_identified.error.ok())
		std::fprintf(stderr, "PR shell driver identify failed: %s (%s)\n", pr_identified.error.message.c_str(), pr_identified.error.phase.c_str());
	assert(pr_identified.error.ok());
	hardware.SetPrShellDriver(&driver);
	CoreDescriptor attached_desc = pr_desc;
	attached_desc.interfaces.erase(std::remove_if(attached_desc.interfaces.begin(), attached_desc.interfaces.end(),
		[](const CoreInterface& i) { return i.id == FesComputerInterfaceVideoSessionDisplayID; }), attached_desc.interfaces.end());
	assert(hardware.AttachPersistentShellDriver(&driver, attached_desc, 100, std::string(64, 'b')).ok());
	std::unique_ptr<PreparedAtaDisk> shell_disk;
	assert(hardware.PreparePersistentShellAtaDisk("fes.pc286", "dos", disk, &shell_disk).ok());
	assert(hardware.LoadPersistentShellAtaDisk(driver, *shell_disk).ok());
	assert(owner.mapped && driver.Start(pr_context, base.clock.NowMs() + 10000).error.ok());
	assert(hardware.RetirePersistentShellAtaDisk(base.clock.NowMs() + 10000).code == ErrorCode::save_failed && owner.mapped);
	std::fill(owner.ring.begin() + FesDe25AtaPagedDataOffset,
		owner.ring.begin() + FesDe25AtaPagedDataOffset + 512, 0x37);
	auto* req = reinterpret_cast<std::uint64_t*>(owner.ring.data() + FesDe25AtaPagedRequestOffset);
	auto* rsp = reinterpret_cast<std::uint64_t*>(owner.ring.data() + FesDe25AtaPagedResponseOffset);
	__atomic_store_n(req, (std::uint64_t(7) << 36) | (std::uint64_t(FesDe25AtaPagedOpWrite) << 32) | 1u, __ATOMIC_RELEASE);
	bool acknowledged = false;
	for (unsigned n = 0; n < 50000 && !acknowledged; ++n) {
		acknowledged = std::uint32_t(__atomic_load_n(rsp, __ATOMIC_ACQUIRE)) == 1u;
		if (!acknowledged) std::this_thread::sleep_for(std::chrono::microseconds(100));
	}
	assert(acknowledged);
	assert(hardware.FlushSave().ok());
	assert(hardware.DetachPersistentShellDriver(base.clock.NowMs() + 10000, true).ok() && owner.mapped);
	std::uint16_t response = 0;
	assert(gp.Exchange(FesComputerOpcodeExecution, FesComputerControlIndex, FesComputerExecutionHoldReset,
		base.clock.NowMs() + 10000, &response).ok());
	assert(hardware.RetirePersistentShellAtaDisk(base.clock.NowMs() + 10000).ok() && !owner.mapped);
	assert(window.ReleaseAfterQuiesce(base.clock, base.clock.NowMs() + 10000).ok());
	const MediaDataIdentity pr_id{"fes.pc286", "dos", disk.base_media_id, 0};
	std::unique_ptr<AtaDeltaFile> pr_file;
	assert(AtaDeltaFile::Open(media.path, pr_id, disk.size, &pr_file, FesDe25AtaPagedMaxBytes).ok());
	AtaDiskDelta pr_delta;
	assert(pr_file->Read(&pr_delta).ok() && pr_delta.chunks.size() == 1);
	std::vector<unsigned char> chunk;
	assert(pr_file->ReadChunk(pr_delta.chunks.front(), &chunk).ok());
	assert(chunk.size() >= 8 * 512 && std::all_of(chunk.begin() + 7 * 512, chunk.begin() + 8 * 512,
		[](unsigned char value) { return value == 0x37; }));
	pr_file.reset();
	rm_dir(media.path + "/" + MediaDataNamespace(a1440_id));
	rm_dir(media.path + "/" + MediaDataNamespace(a720_id));
	const MediaDataIdentity hd_id{"fes.pc386", "ultima-vi", disk.base_media_id, 0};
	rm_dir(media.path + "/" + MediaDataNamespace(hd_id));
	rm_dir(media.path + "/" + MediaDataNamespace(pr_id));
	const std::string games = data.path + "/games/";
	rm_dir(games + GameDataNamespace("fes.pc386", "ultima-vi"));
	(void)rmdir(games.c_str());
}

// The core's side of fes.fabric.de25-save-memory over the scripted region.
struct SaveMemoryCore {
	explicit SaveMemoryCore(std::vector<std::uint8_t>& window) : region(window) {}
	void Put(std::uint32_t offset, std::uint32_t value)
	{
		const std::uint32_t beat[4] = {mister::native::generated::FesDe25SaveMemoryMagic, value, 0, 0};
		std::memcpy(region.data() + offset, beat, sizeof beat);
	}
	// The kernel zeroed the window; the core offers its size.
	void Program()
	{
		using namespace mister::native::generated;
		region.assign(FesDe25SaveMemoryWindowBytes, 0);
		memory.assign(size, 0xff);
		sequence = restored = 0;
		Put(FesDe25SaveMemoryOfferOffset, size);
	}
	void TakeRestore()
	{
		using namespace mister::native::generated;
		std::uint32_t beat[4];
		std::memcpy(beat, region.data() + FesDe25SaveMemoryRestoreOffset, sizeof beat);
		if (mute || restored || beat[0] != FesDe25SaveMemoryMagic) return;
		restored = beat[1];
		if (restored == FesDe25SaveMemoryRestoreImage)
			std::copy_n(region.begin() + FesDe25SaveMemoryRestoreImageOffset, size, memory.begin());
		Put(FesDe25SaveMemoryReadyOffset, restored);
	}
	void Write(std::size_t at, std::uint8_t value)
	{
		using namespace mister::native::generated;
		memory[at] = value;
		++sequence;
		std::copy(memory.begin(), memory.end(), region.begin() +
			(sequence & 1 ? FesDe25SaveMemoryOddImageOffset : FesDe25SaveMemoryEvenImageOffset));
		Put(FesDe25SaveMemoryHeadOffset, sequence);
	}
	std::vector<std::uint8_t>& region;
	std::vector<std::uint8_t> memory;
	std::uint32_t size = 1024, sequence = 0, restored = 0;
	bool mute = false;
};

// A machine with an ATAPI drive and save memory, as the Amiga CD32: each
// library game and disc keeps its own image, restored held and saved at Stop.
void TestDe25SaveMemory()
{
	using namespace mister;
	using namespace mister::native;
	using namespace mister::native::generated;
	namespace dm = mister_test::de25_menu;
	Fixture base;
	base.clock.has_local = true;
	base.clock.local.tm_year = 126;
	base.clock.local.tm_mday = 1;
	base.clock.local.tm_wday = 4;
	dm::Operations operations;
	dm::SessionControl control(operations);
	auto d = mister_test::De25Pc386Descriptor();
	d.interfaces.erase(std::remove_if(d.interfaces.begin(), d.interfaces.end(), [](const CoreInterface& i) {
		return i.id == FesComputerInterfacePersistenceWordsID || i.id == FesComputerInterfacePc386MachineID ||
			i.id == FesComputerInterfaceMediaPcFloppyID || i.id == FesComputerInterfaceMediaAtaDiskID ||
			i.id == "fes.fabric.de25-ata-paged";
	}), d.interfaces.end());
	d.interfaces.push_back({FesComputerInterfaceMediaAtapiCdID, 1, 0, true});
	d.interfaces.push_back({"fes.fabric.de25-save-memory", 1, 0, true});
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 | FesComputerCapabilityKeyboardEvents |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMouseRelative |
		FesComputerCapabilityMemoryHpsDdr | FesComputerCapabilityVideoSessionDisplay |
		FesComputerCapabilityRtcWallClock | FesComputerCapabilityMediaAtapiCd;
	mister_test::AtomicComputerBridge bridge(caps, d.build.id, {});
	bridge.endpoint.abi_minor = 1;
	base.disk_operations.cd.assign(FesComputerAtapiCdWindowBytes, 0);
	SaveMemoryCore core(base.disk_operations.save);
	core.Program();
	base.disk_operations.on_save_revoke = [&] {
		if (core.mute) base.clock.now_ += 4000;
		assert(bridge.endpoint.held || core.restored);
		core.TakeRestore();
	};
	De25ComputerMmio registers(bridge);
	FesGp gp(registers, base.clock, FesGpTransport::de25_computer);
	FesGpCoreDriver driver(gp);
	MenuDisplayDriver display(gp, base.clock);
	LinuxDe25Menu presenter(base.clock, operations, display, 5);
	De25MenuCoreDriver menu_driver(presenter);
	De25VideoBringup video;
	NativeHardware hardware(base.opener, base.fpga, video, video, base.input, base.input_identity,
		base.clock, base.log, base.idle, {}, &driver, {"/tmp"}, SplashIdle(), &presenter, &presenter,
		&base.disk_window, NativePlatform::de25_nano, nullptr, &menu_driver);
	struct WindowOwner final : De25WindowOperations {
		bool Available() override { return true; }
		Error Allocate(int* window) override { *window = 40; return {}; }
		Error Info(int, De25WindowGrant* out) override { if (observed) observed(); *out = grant; return {}; }
		Error Grant(int, std::uint64_t, std::uint64_t, int*) override { return {ErrorCode::io_failed, "unused"}; }
		Error Map(int, std::size_t, void**) override { return {ErrorCode::io_failed, "unused"}; }
		void Unmap(void*, std::size_t) override {}
		Error Revoke(int) override { return {}; }
		Error Release(int) override { return {}; }
		void Close(int) override {}
		De25WindowGrant grant;
		std::function<void()> observed;
	} owner;
	assert(De25BuildWords(d.build.id, &owner.grant.build_id).ok());
	owner.grant.generation = 3;
	owner.grant.version = FesDe25HpsWindowVersion;
	owner.grant.span = FesDe25HpsWindowSpan;
	owner.grant.status = FesDe25HpsWindowStatusGranted | FesDe25HpsWindowStatusHeld | FesDe25HpsWindowStatusDrained;
	De25HpsWindow window(owner);
	hardware.SetHpsWindow(&window);
	bridge.display = [&](unsigned op, unsigned index, unsigned argument) -> std::pair<unsigned, std::uint16_t> {
		if (op == FesApplicationOpcodeMenuControl && index == 0 && argument == FesApplicationMenuControlQuiesce &&
			window.IsOpen()) {
			control.enabled = false;
			control.quiesced = true;
			++control.quiesces;
			return {0u, 0u};
		}
		return control.Command(op, index, argument);
	};
	const auto payload = ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
	TempDirectory menu, game, data, media, images;
	auto manifest = ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
	ReplaceAll(&manifest, "de10_nano", "de25_nano");
	ReplaceAll(&manifest, "5CSEBA6U23I7", "A5EB013BB23BE4SCS");
	ReplaceAll(&manifest, "0123456789abcdef0123456789abcdef", d.build.id);
	auto menu_manifest = manifest;
	ReplaceAll(&menu_manifest, "fes.pong", "fes.menu");
	ReplaceAll(&menu_manifest, "fes-gp-v1", "de25-linux-menu-v1");
	ReplaceAll(&menu_manifest, "fes.simple-game", "fes.application");
	ReplaceAll(&menu_manifest, "fes.gamepad", "fes.video.menu-display");
	menu_manifest += "\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
	ReplaceAll(&manifest, "fes.pong", d.core.id);
	ReplaceAll(&manifest, "fes-gp-v1", d.target.programming_profile);
	ReplaceAll(&manifest, "fes.simple-game", d.abi.id);
	ReplaceAll(&manifest, "minor = 0", "minor = 1");
	manifest.erase(manifest.find("[[interfaces]]"), manifest.find("[build]") - manifest.find("[[interfaces]]"));
	for (const auto& interface : d.interfaces)
		manifest += "\n[[interfaces]]\nid=\"" + interface.id + "\"\nmajor=" + std::to_string(interface.major) +
			"\nminor=" + std::to_string(interface.minor) + "\nrequired=" + (interface.required ? "true" : "false") + "\n";
	menu.File("manifest.toml", menu_manifest);
	menu.File("core.rbf", payload);
	game.File("manifest.toml", manifest);
	game.File("core.rbf", payload);
	OpenedCorePackage menu_package, package;
	assert(OpenCorePackage(menu.path, "", &menu_package).ok() && OpenCorePackage(game.path, "", &package).ok());
	Runtime runtime(hardware, base.log);
	assert(runtime.Start(menu.path, menu_package.package_id).ok());
	base.fpga.on_program = [&] {
		bridge.endpoint.Reset();
		bridge.held = 0;
		bridge.display_response = false;
		core.Program();
	};
	const auto Disc = [&](const std::string& name, char fill) {
		const std::string bytes(4096, fill);
		Sha256 hash;
		hash.Update(bytes.data(), bytes.size());
		Pc386CdImage disc;
		disc.path = images.File(name, bytes);
		disc.base_media_id = Sha256Hex(hash.Final());
		disc.size = bytes.size();
		disc.data_root = media.path;
		return disc;
	};
	const Pc386CdImage disc = Disc("one.iso", 1), other = Disc("two.iso", 2);
	const auto Load = [&](const Pc386CdImage& cd, const char* title) {
		return runtime.LoadLibraryCore(game.path, package.package_id, data.path, title, nullptr, nullptr, nullptr, &cd);
	};
	const auto Record = [&](const Pc386CdImage& cd, const char* title) {
		MediaDataInspection seen;
		assert(InspectMediaData(media.path, {d.core.id, title, cd.base_media_id, 0}, &seen).ok());
		return seen;
	};
	// A launch must say where the saves go.
	auto rootless = disc;
	rootless.data_root.clear();
	assert(Load(rootless, "oscar").code == ErrorCode::invalid_request);
	// Without a library game the core starts blank and keeps nothing.
	const Error plain = runtime.LoadCore(game.path, package.package_id);
	if (!plain.ok()) std::fprintf(stderr, "plain load failed: %s\n", plain.message.c_str());
	assert(plain.ok() && !bridge.endpoint.held && core.restored == FesDe25SaveMemoryRestoreBlank);
	core.Write(0, 0x12);
	assert(runtime.Stop().ok() && Record(disc, "oscar").state == "absent");
	// A game that never saves leaves no record.
	auto loaded = Load(disc, "oscar");
	if (!loaded.ok()) std::fprintf(stderr, "save-memory load failed: %s (phase=%s)\n", loaded.message.c_str(), loaded.phase.c_str());
	assert(loaded.ok() && !bridge.endpoint.held && core.restored == FesDe25SaveMemoryRestoreBlank);
	assert(runtime.Stop().ok() && Record(disc, "oscar").state == "absent");
	// What the machine wrote is there at the next launch, whichever area held it.
	for (unsigned writes = 1; writes <= 2; ++writes) {
		assert(Load(disc, "oscar").ok());
		for (unsigned n = 0; n < writes; ++n) core.Write(16 * n, static_cast<std::uint8_t>(0x40 + writes + n));
		const auto written = core.memory;
		assert(runtime.Stop().ok() && Record(disc, "oscar").state == "present");
		assert(Load(disc, "oscar").ok() && core.restored == FesDe25SaveMemoryRestoreImage && core.memory == written);
		const auto kept = Record(disc, "oscar").revision;
		assert(runtime.Stop().ok() && Record(disc, "oscar").revision == kept);
	}
	// Relaunching the running game restores what it saved a moment before.
	assert(Load(disc, "oscar").ok());
	core.Write(100, 0x99);
	assert(Load(disc, "oscar").ok() && core.memory[100] == 0x99);
	// Another game, or another disc, has its own.
	assert(Load(other, "oscar").ok() && core.restored == FesDe25SaveMemoryRestoreBlank);
	assert(Load(disc, "diggers").ok() && core.restored == FesDe25SaveMemoryRestoreBlank);
	// An area rewritten while it is read is read again.
	core.Write(5, 0x11);
	const auto quiet = base.disk_operations.on_save_revoke;
	bool moved = false;
	base.disk_operations.on_save_revoke = [&] {
		quiet();
		if (moved || base.disk_operations.save_offset != FesDe25SaveMemoryOddImageOffset) return;
		moved = true;
		core.Write(6, 0x22);
	};
	const auto moving = core.memory;
	assert(runtime.Stop().ok() && moved);
	base.disk_operations.on_save_revoke = quiet;
	assert(Load(disc, "diggers").ok() && core.memory != moving && core.memory[5] == 0x11 && core.memory[6] == 0x22);
	// A save that cannot be published stops nothing; the retry succeeds.
	core.Write(7, 0x33);
	const std::string ns = media.path + "/" + MediaDataNamespace({d.core.id, "diggers", disc.base_media_id, 0});
	assert(rename((ns + "/record.bin").c_str(), (ns + "/held").c_str()) == 0 && mkdir((ns + "/record.bin").c_str(), 0700) == 0);
	assert(!runtime.Stop().ok() && runtime.status().state == State::running_development && !bridge.endpoint.held);
	assert(rmdir((ns + "/record.bin").c_str()) == 0 && rename((ns + "/held").c_str(), (ns + "/record.bin").c_str()) == 0);
	assert(runtime.Stop().ok() && Load(disc, "diggers").ok() && core.memory[7] == 0x33);
	assert(runtime.Stop().ok());
	// A save that ends after the flush, just before the machine is held, counts too.
	assert(Load(disc, "diggers").ok());
	owner.observed = [&] {
		if (!bridge.endpoint.held || core.memory[8] == 0x44) return;
		owner.grant.status &= ~std::uint32_t(FesDe25HpsWindowStatusDrained);
		core.Write(8, 0x44);
		owner.grant.status |= FesDe25HpsWindowStatusDrained;
	};
	assert(runtime.Stop().ok() && core.memory[8] == 0xff);
	owner.observed = nullptr;
	assert(Load(disc, "diggers").ok() && core.memory[7] == 0x33 && core.memory[8] == 0x44);
	// If that last save cannot be published, the held core keeps it for the retry,
	// after Stop and after a replacement, and nothing is programmed over it.
	for (const bool replace : {false, true}) {
		const std::uint8_t value = replace ? 0x66 : 0x55;
		owner.observed = [&] {
			if (!bridge.endpoint.held || core.memory[9] == value) return;
			core.Write(9, value);
			assert(rename((ns + "/record.bin").c_str(), (ns + "/held").c_str()) == 0 &&
				mkdir((ns + "/record.bin").c_str(), 0700) == 0);
		};
		const Error failed = replace ? Load(other, "oscar") : runtime.Stop();
		owner.observed = nullptr;
		assert(!failed.ok() && runtime.status().state == State::reboot_required && core.memory[9] == value);
		assert(!runtime.RecoverIdle().ok() && runtime.status().state == State::reboot_required);
		assert(window.IsOpen() && core.memory[9] == value);
		assert(rmdir((ns + "/record.bin").c_str()) == 0 && rename((ns + "/held").c_str(), (ns + "/record.bin").c_str()) == 0);
		assert(runtime.RecoverIdle().ok() && runtime.status().state == State::idle);
		assert(Load(disc, "diggers").ok() && core.memory[8] == 0x44 && core.memory[9] == value);
	}
	// Nothing written since: the record keeps its revision.
	const auto settled = Record(disc, "diggers").revision;
	assert(runtime.Stop().ok() && Record(disc, "diggers").revision == settled);
	// A record of another size is refused and stays; so is a core that never answers.
	const auto kept = Record(disc, "diggers").revision;
	core.size = 2048;
	assert(Load(disc, "diggers").code == ErrorCode::incompatible_data && Record(disc, "diggers").revision == kept);
	core.size = 1024;
	core.mute = true;
	assert(!Load(disc, "diggers").ok() && Record(disc, "diggers").revision == kept);
	core.mute = false;
	assert(Load(disc, "diggers").ok() && core.memory[7] == 0x33 && runtime.Stop().ok());
	const auto rm_dir = [](const std::string& path) {
		(void)unlink((path + "/record.bin").c_str());
		(void)rmdir(path.c_str());
	};
	for (const auto& cd : {disc, other})
		for (const char* title : {"oscar", "diggers"})
			rm_dir(media.path + "/" + MediaDataNamespace({d.core.id, title, cd.base_media_id, 0}));
	rm_dir(data.path + "/" + CoreDataNamespace(d.core.id));
}

void TestDe25FirmwareMachines() {
 for(const bool atari_st:{false,true}) {
  TestDe25FirmwareMachineUploadsBeforeRelease(atari_st);
  if(atari_st)TestDe25FirmwareMachineUploadsBeforeRelease(atari_st,FirmwareTrial::launch,true);
  for(const auto trial:{FirmwareTrial::short_file,FirmwareTrial::wrong_digest,FirmwareTrial::wrong_link_size,
   FirmwareTrial::patched_identity,FirmwareTrial::no_source,FirmwareTrial::linked_bitstream,
   FirmwareTrial::held_rom_map,FirmwareTrial::endpoint_without_upload,FirmwareTrial::endpoint_other_size})
   TestDe25FirmwareMachineUploadsBeforeRelease(atari_st,trial);
 }
}

void TestStaticDispatch() {
 for(auto trial:{StaticTrial::empty,StaticTrial::ram16k,StaticTrial::missing_backend,
  StaticTrial::changed_empty,StaticTrial::changed_ram,StaticTrial::program_failure})
  TestDe25StandardComputerUsesSharedDriverAndAllocatedSession(trial);
}

static void TestDreamcastControllerWord()
{
 using namespace mister::native;
 assert(EncodeDreamcastInput(0, 0, 0) == 0);
 assert(EncodeDreamcastInput(generated::FesGpButtonA, -128, 0) == 0x00800004u);
 assert(EncodeDreamcastInput(0, 0, -128) == 0x80000000u);
 assert(EncodeDreamcastInput(kDreamcastInputX | kDreamcastInputY, 127, 127) == 0x5b5b0600u);
}
namespace mister { namespace native {
std::string Zx81CaptureDirectoryErrorForTest(const std::string&, std::string*);
bool HasSessionDisplayForTest(const mister::CoreDescriptor&);
}}

static void TestCpsRequiresRomZero(mister::Runtime& runtime, RecordingDriver& shell,
	const std::string& package_id, const std::string& core_id)
{
	using namespace mister;
	using namespace mister::native;
	TempDirectory saves, upload;
	std::string stream(kMisterArcadeHeaderBytes, 0);
	std::memcpy(&stream[0], kMisterArcadeMagic, 8);
	for (const std::string name : {"empty", "aux-only", "zero-length"}) {
		if (name == "aux-only") {
			stream[8] = 1;
			stream.resize(kMisterArcadeHeaderBytes + 8 + 1);
			stream[32] = 1;
			stream[36] = 1;
		} else if (name == "zero-length") {
			stream[32] = stream[36] = 0;
			stream.pop_back();
		}
		const auto path = upload.File(name, stream);
		Sha256 hash;
		hash.Update(stream.data(), stream.size());
		const MediaDataQuery binding{saves.path, core_id, "a-game", Sha256Hex(hash.Final()), 0, {}};
		for (const auto& query : {MediaDataQuery{}, binding}) {
			const Error error = runtime.LoadComputerMediaStream(path, package_id,
				runtime.status().generation, stream.size(), query);
			assert(error.code == ErrorCode::invalid_request && error.message.find("arcade launch") != std::string::npos);
		}
	}
	assert(!shell.media_calls && !shell.cartridge_calls);
}

static void TestCps2BoundArcadeStream(mister::Runtime& runtime, RecordingDriver& shell,
	const std::string& package_id)
{
	using namespace mister;
	using namespace mister::native;
	TempDirectory saves, upload;
	assert(runtime.status().capabilities.media_stream.max_bytes == kMisterCps2MaximumBytes);

	// One synthetic download larger than both the 32 MiB raw limit and
	// the 36 MiB boot envelope path. The digest covers the entire stream.
	std::string stream(kMisterArcadeHeaderBytes + 8, 0);
	std::memcpy(&stream[0], kMisterArcadeMagic, 8);
	stream[8] = 1;
	constexpr std::uint32_t rom_size = 37u << 20;
	for (int i = 0; i < 4; ++i) stream[36 + i] = char(rom_size >> (i * 8));
	stream.append(rom_size, 'a');
	const auto path = upload.File("game", stream);
	Sha256 hash;
	hash.Update(stream.data(), stream.size());
	const MediaDataQuery binding{saves.path, kMisterCps2CoreId, "a-game", Sha256Hex(hash.Final()), 0, {}};
	const auto launch = [&](const MediaDataQuery& query, std::uint32_t size) {
		return runtime.LoadComputerMediaStream(path, package_id, runtime.status().generation, size, query);
	};
	auto wrong = binding;
	wrong.base_media_id = std::string(64, '0');
	assert(!launch({}, stream.size()).ok());
	assert(!launch(binding, kMisterCps2MaximumBytes + 1).ok());
	assert(launch(wrong, stream.size()).phase == "media_data");
	assert(!shell.media_calls && !shell.cartridge_calls);
	assert(launch(binding, stream.size()).ok() && shell.media_calls == 1);
	assert(shell.media.size() == stream.size() && !std::memcmp(shell.media.data(), stream.data(), stream.size()));
	const std::string raw = "not an MRA";
	Sha256 raw_hash;
	raw_hash.Update(raw.data(), raw.size());
	wrong.base_media_id = Sha256Hex(raw_hash.Final());
	assert(!runtime.LoadComputerMediaStream(upload.File("raw", raw), package_id,
		runtime.status().generation, raw.size(), wrong).ok() && shell.media_calls == 1);
}

static void TestPceDiscBinding(mister::Runtime& runtime, RecordingDriver& shell, const std::string& package_id)
{
	using namespace mister;
	using namespace mister::native;
	TempDirectory saves, upload;
	assert(runtime.status().capabilities.media_stream.max_bytes == kPceCdMaximumBytes);
	std::string stream = std::string("FESBOOT1") + std::string("\1\0\0\0\0\0\0\0\0\0\4\0", 12);
	stream.append(kPceCdBiosBytes, 'C');
	const auto base = stream.size();
	stream.append(37u << 20, 'I'); // Above the generic shell cap.
	const auto path = upload.File("disc", stream);
	Sha256 hash;
	hash.Update(stream.data() + base, stream.size() - base);
	MediaDataQuery binding{saves.path, kMisterPceCoreId, "a-game", Sha256Hex(hash.Final()), 0, "iso"};
	const auto launch = [&](const MediaDataQuery& query, std::uint32_t size) {
		return runtime.LoadComputerMediaStream(path, package_id, runtime.status().generation, size, query);
	};
	auto wrong = binding;
	wrong.game_id.clear();
	assert(!launch(wrong, stream.size()).ok());
	assert(!launch(binding, kPceCdMaximumBytes + 1).ok());
	wrong = binding;
	wrong.extension = "pce";
	assert(!launch(wrong, stream.size()).ok()); // No larger cartridges.
	wrong.extension = "pcd";
	assert(!launch(wrong, stream.size()).ok()); // Raw tracks only.
	wrong = binding;
	wrong.base_media_id.assign(64, '0');
	assert(launch(wrong, stream.size()).code == ErrorCode::invalid_request);
	// A verified disc needs the actual shell. Never send it to the fallback
	// cartridge or disk loader, even if a driver offers backups.
	shell.keeps_save = true;
	assert(launch(binding, stream.size()).code == ErrorCode::unsupported_interface);
	assert(!shell.media_calls && !shell.cartridge_calls);
	shell.keeps_save = false;
	const auto cart = upload.File("card", "a-cart");
	for (const char* extension : {"pce", "sgx"}) {
		MediaDataQuery query;
		query.extension = extension;
		assert(runtime.LoadComputerMediaStream(cart, package_id, runtime.status().generation, 6, query).ok());
		assert(shell.extension == extension);
	}
	assert(shell.media_calls == 2 && !shell.cartridge_calls);

	// A future cartridge with backup RAM must finish its save before a disc
	// can take over, and retain its binding if the drive refuses the disc.
	shell.keeps_save = true;
	Sha256 cart_hash;
	cart_hash.Update("a-cart", 6);
	MediaDataQuery previous{saves.path, kMisterPceCoreId, "a-cart", Sha256Hex(cart_hash.Final()), 0, "pce"};
	assert(runtime.LoadComputerMediaStream(cart, package_id, runtime.status().generation, 6, previous).ok());
	shell.control_error = {ErrorCode::save_failed, "unavailable"};
	assert(launch(binding, stream.size()).code == ErrorCode::save_failed);
	shell.control_error = {};
	shell.backup.assign(512, 0x71);
	assert(launch(binding, stream.size()).code == ErrorCode::unsupported_interface);
	const MediaDataIdentity identity{previous.core_id, previous.game_id, previous.base_media_id, 0};
	MediaDataInspection saved;
	assert(InspectMediaData(saves.path, identity, &saved).ok() && saved.state == "present");
	shell.control_error = {ErrorCode::save_failed, "unavailable"};
	assert(launch(binding, stream.size()).code == ErrorCode::save_failed);
	shell.control_error = {};
	assert(runtime.Stop().ok());
	assert(DiscardMediaData(saves.path, identity, saved.revision, &saved).ok());
}

// LoadCore binds the session display, and SetSessionDisplay accepts the
// running package, only for the ABIs this recognizes: a MiSTer core behind
// fes.mister-shell is one, as are the FES computers.
// A MiSTer port that declares the file pair runs with the stream active and
// offered up to the stream's own limit, on the DE25 as on the host model.
static void TestDe25MisterShellPortOffersItsFileStream()
{
 using namespace mister;using namespace mister::native;using namespace mister::native::generated;
 namespace dm=mister_test::de25_menu;
 for(bool windowed:{false,true}) {
  for(const std::string file_core:{"","mister.nes",kMisterCps1CoreId,kMisterCps15CoreId,kMisterCps2CoreId,kMisterPceCoreId}) {
   const bool files=!file_core.empty();
   const bool cps=file_core==kMisterCps1CoreId||file_core==kMisterCps15CoreId||file_core==kMisterCps2CoreId;
   if((cps||file_core==kMisterPceCoreId)&&!windowed)continue;
   Fixture base;dm::Operations operations;
   LinuxDe25Menu presenter(operations.clock,operations,5);De25MenuCoreDriver menu_driver(presenter);
   dm::SessionControl shell_display(operations);presenter.SetMisterShellEndpoint(shell_display);
   RecordingDriver computer(base.events),shell(base.events);De25VideoBringup video;
   NativeHardware hardware(base.opener,base.fpga,video,video,base.input,base.input_identity,
    operations.clock,base.log,base.idle,{},nullptr,{"/tmp"},SplashIdle(),&presenter,&presenter,nullptr,
    NativePlatform::de25_nano,&computer,&menu_driver,nullptr,nullptr,nullptr,nullptr,nullptr,nullptr,nullptr,
    nullptr,nullptr,&shell);
   struct MisterWindowOwner final : De25WindowOperations {
    explicit MisterWindowOwner(const std::string& build) {
     assert(De25BuildWords(build,&grant.build_id).ok());
     grant.generation=3;grant.version=FesDe25HpsWindowVersion;grant.span=FesDe25HpsWindowSpan;
     grant.status=FesDe25HpsWindowStatusGranted|FesDe25HpsWindowStatusHeld|FesDe25HpsWindowStatusDrained;
    }
    bool Available() override { return true; }
    Error Allocate(int* w) override { *w=40; return {}; }
    Error Info(int,De25WindowGrant* out) override { *out=grant; return {}; }
    Error Grant(int,std::uint64_t,std::uint64_t,int* fd) override { *fd=41; return {}; }
    Error Map(int,std::size_t,void**) override { return {}; }
    void Unmap(void*,std::size_t) override {}
    Error Revoke(int) override { return {}; }
    Error Release(int) override { return {}; }
    void Close(int) override {}
    De25WindowGrant grant;
   } owner("0123456789abcdeffedcba9876543210");
   De25HpsWindow window(owner);
   if(windowed)hardware.SetHpsWindow(&window);
   TempDirectory menu,port;
   auto manifest=ReadText("tests/fixtures/core-bundle-v2/manifests/valid-basic.toml");
   ReplaceAll(&manifest,"de10_nano","de25_nano");ReplaceAll(&manifest,"5CSEBA6U23I7","A5EB013BB23BE4SCS");
   auto menu_manifest=manifest;
   ReplaceAll(&menu_manifest,"fes.pong","fes.menu");ReplaceAll(&menu_manifest,"fes-gp-v1","de25-linux-menu-v1");
   ReplaceAll(&menu_manifest,"fes.simple-game","fes.application");ReplaceAll(&menu_manifest,"fes.gamepad","fes.video.menu-display");
   ReplaceAll(&menu_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
   menu_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
   auto port_manifest=manifest;
   ReplaceAll(&port_manifest,"fes.pong",files?file_core:"mister.nes");ReplaceAll(&port_manifest,"fes-gp-v1","de25-mister-shell-v1");
   ReplaceAll(&port_manifest,"fes.simple-game","fes.mister-shell");ReplaceAll(&port_manifest,"fes.gamepad","fes.audio.pcm-s16-stereo-48k");
   const std::uint16_t minor=windowed?generated::FesMisterShellABIMinor:2;
   ReplaceAll(&port_manifest,"id = \"fes.mister-shell\"\nmajor = 1\nminor = 0",
    "id = \"fes.mister-shell\"\nmajor = 1\nminor = "+std::to_string(minor));
   ReplaceAll(&port_manifest,"0123456789abcdef0123456789abcdef","0123456789abcdeffedcba9876543210");
   for(const char* id:{"fes.video.session-display","fes.fabric.video.display-plane","fes.gamepad"})
    port_manifest+=std::string("\n[[interfaces]]\nid=\"")+id+"\"\nmajor=1\nminor=0\nrequired=true\n";
   port_manifest+="\n[[interfaces]]\nid=\"fes.fabric.de25-scanout\"\nmajor=1\nminor=3\nrequired=true\n";
   if(windowed) {
    for(const char* id:{"fes.fabric.de25-hps-window","fes.memory.hps-ddr"})
     port_manifest+=std::string("\n[[interfaces]]\nid=\"")+id+"\"\nmajor=1\nminor=0\nrequired=true\n";
    port_manifest+="\n[[interfaces]]\nid=\"fes.capture.de25-native\"\nmajor=1\nminor=0\nrequired=false\n";
   }
   if(files)
    for(const char* id:{"fes.media.blob","fes.media.blob-stream"})
     port_manifest+=std::string("\n[[interfaces]]\nid=\"")+id+"\"\nmajor=1\nminor=0\nrequired=true\n";
   menu.File("manifest.toml",menu_manifest);port.File("manifest.toml",port_manifest);
   const auto payload=ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
   menu.File("core.rbf",payload);port.File("core.rbf",payload);
   OpenedCorePackage menu_package,port_package;
   assert(OpenCorePackage(menu.path,"",&menu_package).ok()&&OpenCorePackage(port.path,"",&port_package).ok());
   Runtime runtime(hardware,base.log);
   assert(runtime.Start(menu.path,menu_package.package_id).ok());
   const auto loaded=runtime.LoadCore(port.path,port_package.package_id);
   if(!loaded.ok())fprintf(stderr,"DE25 MiSTer shell port: %s (%s)\n",loaded.message.c_str(),loaded.phase.c_str());
   assert(loaded.ok()&&runtime.status().state==State::running_development);
   const auto& capabilities=runtime.status().capabilities;
   assert(capabilities.active_interfaces.size()==(windowed?(files?11U:9U):(files?8U:6U)));
   const bool streams=std::any_of(capabilities.active_interfaces.begin(),capabilities.active_interfaces.end(),
    [](const SupportedInterface& item){return item.id=="fes.media.blob-stream";});
   assert(streams==files);
   const bool cap=std::any_of(capabilities.active_interfaces.begin(),capabilities.active_interfaces.end(),
    [](const SupportedInterface& item){return item.id=="fes.capture.de25-native"&&item.major==1&&item.minor==0;});
   assert(cap==windowed);
   assert(capabilities.media_stream.interface.id==(files?"fes.media.blob-stream":""));
   if(file_core==kMisterPceCoreId) {
    TestPceDiscBinding(runtime,shell,port_package.package_id);
    continue;
   }
   if(cps) {
    TestCpsRequiresRomZero(runtime,shell,port_package.package_id,file_core);
    if(file_core==kMisterCps2CoreId)TestCps2BoundArcadeStream(runtime,shell,port_package.package_id);
    assert(runtime.Stop().ok());
    continue;
   }
   if(files)
    assert(capabilities.media_stream.max_bytes==
     generated::FesSimpleComputerMediaStreamMaxBytes+mister::native::kMisterBootOverheadBytes&&
     capabilities.media_stream.min_bytes==generated::FesSimpleComputerMediaStreamMinBytes);
   if(files&&!windowed) {
    // A library cartridge: the file behind the user's boot ROM is the one its
    // digest names, and its save is kept from one launch to the next.
    TempDirectory saves,upload;
    const std::string rom="cartridge";
    std::string stream=std::string("FESBOOT1")+std::string("\1\0\0\0\0\0\0\0\4\0\0\0",12)+"BIOS"+rom;
    upload.File("stream",stream);
    Sha256 hash;hash.Update(rom.data(),rom.size());
    MediaDataQuery binding{saves.path,"mister.nes","a-game",Sha256Hex(hash.Final()),0,{}};
    const auto launch=[&](const MediaDataQuery& query) {
     return runtime.LoadComputerMediaStream(upload.path+"/stream",port_package.package_id,
      runtime.status().generation,std::uint32_t(stream.size()),query);
    };
    assert(launch(binding).ok()&&shell.media_calls==1&&shell.cartridge_calls==0);
    assert(shell.extension.empty());
    // The PCE disc marker must not divert extensions belonging to other ports.
    auto other_port=binding;other_port.extension="pcd";
    assert(launch(other_port).ok()&&shell.extension=="pcd");
    shell.keeps_save=true;binding.extension="fds";
    auto other=binding;other.base_media_id=std::string(64,'a');
    assert(launch(other).code==mister::ErrorCode::invalid_request&&shell.cartridge_calls==0);
    assert(launch(binding).ok()&&shell.cartridge_calls==1&&shell.backup.empty()&&shell.extension=="fds");
    assert(shell.media==std::vector<std::uint8_t>(stream.begin(),stream.end()));
    const MediaDataIdentity identity{binding.core_id,binding.game_id,binding.base_media_id,0};
    MediaDataInspection saved;
    // Stop leaves no record for a game that never saved.
    assert(runtime.Stop().ok()&&InspectMediaData(saves.path,identity,&saved).ok()&&saved.state=="absent");
    assert(runtime.LoadCore(port.path,port_package.package_id).ok()&&launch(binding).ok());
    // A launch that is refused leaves the running game its save.
    shell.backup.assign(1536,0x5a);
    assert(launch(other).code==mister::ErrorCode::invalid_request);
    shell.admit={mister::ErrorCode::unsupported_interface,"refused","request"};
    assert(launch(binding).code==mister::ErrorCode::unsupported_interface);
    shell.admit={};
    shell.backup.assign(1536,0x5b);
    // The same game again gets what it had saved by then.
    assert(launch(binding).ok()&&shell.backup==std::vector<std::uint8_t>(1536,0x5b));
    shell.admit={mister::ErrorCode::unsupported_interface,"refused","request"};
    assert(!launch(binding).ok());
    shell.admit={};
    shell.backup.assign(1536,0x5a);
    assert(runtime.Stop().ok()&&InspectMediaData(saves.path,identity,&saved).ok()&&saved.state=="present");
    assert(runtime.LoadCore(port.path,port_package.package_id).ok()&&launch(binding).ok());
    assert(shell.backup==std::vector<std::uint8_t>(1536,0x5a));
    assert(runtime.Stop().ok()&&DiscardMediaData(saves.path,identity,saved.revision,&saved).ok());
    // Boot-ROM overhead is bounded separately from the 32 MiB game payload (#724).
    assert(runtime.LoadCore(port.path,port_package.package_id).ok());
    const std::size_t max_game=generated::FesSimpleComputerMediaStreamMaxBytes;
    const std::string game_payload(max_game,'g');
    Sha256 game_hash;game_hash.Update(game_payload.data(),game_payload.size());
    const MediaDataQuery bound_query{saves.path,"mister.nes","full-game",Sha256Hex(game_hash.Final()),0,{}};
    const std::string big_raw=upload.path+"/big-raw";
    {
     std::string raw_over(max_game+1,'r');
     upload.File("big-raw",raw_over);
     assert(runtime.LoadComputerMediaStream(big_raw,port_package.package_id,
      runtime.status().generation,std::uint32_t(raw_over.size()),bound_query).code==mister::ErrorCode::invalid_request);
    }
    {
     std::string boot(16u<<10,'b');
     std::uint32_t bios_size=std::uint32_t(boot.size());
     std::string header("FESBOOT1",8);
     header.append("\1\0\0\0\0\0\0\0",8);
     header.append(reinterpret_cast<const char*>(&bios_size),4);
     std::string full=header+boot+game_payload;
     upload.File("boot-full",full);
     shell.keeps_save=false;
     assert(runtime.LoadComputerMediaStream(upload.path+"/boot-full",port_package.package_id,
      runtime.status().generation,std::uint32_t(full.size()),bound_query).ok());
     full.push_back('x');
     upload.File("boot-over",full);
     assert(runtime.LoadComputerMediaStream(upload.path+"/boot-over",port_package.package_id,
      runtime.status().generation,std::uint32_t(full.size()),bound_query).code==mister::ErrorCode::invalid_request);
    }
    assert(runtime.Stop().ok());
    continue;
   }
   assert(runtime.Stop().ok());
  }
 }
}

static void TestSessionDisplayIsRecognizedForTheMisterShell()
{
 using mister::native::HasSessionDisplayForTest;
 auto shell=mister_test::De25MisterShellDescriptor();
 assert(HasSessionDisplayForTest(shell));
 assert(HasSessionDisplayForTest(mister_test::De25StandardDescriptor()));
 auto without=shell;
 without.interfaces.erase(std::remove_if(without.interfaces.begin(),without.interfaces.end(),
  [](const mister::CoreInterface& i){return i.id=="fes.video.session-display";}),without.interfaces.end());
 assert(without.interfaces.size()+1==shell.interfaces.size()&&!HasSessionDisplayForTest(without));
 auto other=shell;other.abi.id="fes.simple-game";
 assert(!HasSessionDisplayForTest(other));
}

// A MiSTer port that loads files declares the media blob and its stream,
// both required, beside the shell's interfaces; never one without the other.
static void TestMisterShellContractTakesTheFilePair()
{
 using mister::native::CheckDe25MisterShellContract;
 auto shell=mister_test::De25MisterShellDescriptor();
 assert(CheckDe25MisterShellContract(shell).ok());
 auto files=shell;
 files.interfaces.push_back({"fes.media.blob",1,0,true});
 files.interfaces.push_back({"fes.media.blob-stream",1,0,true});
 assert(CheckDe25MisterShellContract(files).ok());
 auto blob=shell;blob.interfaces.push_back({"fes.media.blob",1,0,true});
 auto stream=shell;stream.interfaces.push_back({"fes.media.blob-stream",1,0,true});
 auto optional=files;optional.interfaces.back().required=false;
 auto other=files;other.interfaces.back().id="fes.media.zx81-tape";
 for(const auto& bad:{blob,stream,optional,other})
  assert(CheckDe25MisterShellContract(bad).code==mister::ErrorCode::unsupported_interface);
 auto cap=mister_test::De25MisterShellCaptureDescriptor();
 assert(CheckDe25MisterShellContract(cap).ok());
 auto cap_files=cap;
 cap_files.interfaces.push_back({"fes.media.blob",1,0,true});
 cap_files.interfaces.push_back({"fes.media.blob-stream",1,0,true});
 assert(CheckDe25MisterShellContract(cap_files).ok());
 auto old_win=cap;old_win.abi.minor=2;
 auto req_cap=cap;req_cap.interfaces.back().required=true;
 auto no_win=cap;no_win.interfaces.pop_back();no_win.interfaces.pop_back();
 auto legacy_cap=shell;legacy_cap.interfaces.push_back({"fes.capture.de25-native",1,0,false});
 for(const auto& bad:{old_win,req_cap,no_win,legacy_cap})
  assert(CheckDe25MisterShellContract(bad).code==mister::ErrorCode::unsupported_interface);
 // A core that reads the PS/2 keyboard declares fes.keyboard.hid 1.0, required.
 // An arcade core turned by its games' MRAs declares fes.arcade.rotation 1.0, required.
 auto turned=cap_files;turned.interfaces.push_back({"fes.arcade.rotation",1,0,true});
 assert(CheckDe25MisterShellContract(turned).ok());
 auto optional_turn=turned;optional_turn.interfaces.back().required=false;
 auto newer_turn=turned;newer_turn.interfaces.back().minor=1;
 for(const auto& bad:{optional_turn,newer_turn})
  assert(CheckDe25MisterShellContract(bad).code==mister::ErrorCode::unsupported_interface);
 // A core that takes a pad's sticks declares fes.gamepad.analog 1.0, required.
 auto sticks=cap_files;sticks.interfaces.push_back({"fes.gamepad.analog",1,0,true});
 assert(CheckDe25MisterShellContract(sticks).ok());
 auto optional_sticks=sticks;optional_sticks.interfaces.back().required=false;
 auto newer_sticks=sticks;newer_sticks.interfaces.back().minor=1;
 for(const auto& bad:{optional_sticks,newer_sticks})
  assert(CheckDe25MisterShellContract(bad).code==mister::ErrorCode::unsupported_interface);
 for(auto keyed:{shell,files,cap,cap_files,turned}) {
  keyed.interfaces.push_back({"fes.keyboard.hid",1,0,true});
  assert(CheckDe25MisterShellContract(keyed).ok());
  auto optional_keys=keyed;optional_keys.interfaces.back().required=false;
  auto newer=keyed;newer.interfaces.back().minor=1;
  auto events=keyed;events.interfaces.back().id="fes.keyboard.events";
  auto twice=keyed;twice.interfaces.push_back(twice.interfaces.back());
  for(const auto& bad:{optional_keys,newer,events,twice})
   assert(CheckDe25MisterShellContract(bad).code==mister::ErrorCode::unsupported_interface);
 }
}

static void TestZx81CaptureDestinationDiagnostics()
{
 using mister::native::Zx81CaptureDirectoryErrorForTest;
 char canonical_tmp[PATH_MAX];
 assert(realpath("/tmp", canonical_tmp) != nullptr);
 const std::string root_template = std::string(canonical_tmp) + "/fogcast-zx81-tape-test-XXXXXX";
 std::vector<char> root_buffer(root_template.begin(), root_template.end());
 root_buffer.push_back('\0');
 char* root = mkdtemp(root_buffer.data());
 assert(root != nullptr);
 std::string dir(root);
 std::string out = "unchanged";
 const auto reject = [&](const std::string& path, const char* expected) {
  out = "unchanged";
  const std::string error = Zx81CaptureDirectoryErrorForTest(path, &out);
  assert(error.find(expected) != std::string::npos);
  assert(error.find(dir) == std::string::npos);
  assert(out == "unchanged");
 };
 assert(chmod(dir.c_str(), 0700) == 0);
 reject("", "invalid path length");
 reject(std::string(4096, 'a'), "invalid path length");
 reject(std::string("abc\0def", 7), "embedded NUL");
 reject(dir + "/other.p", "invalid filename");
 reject("/tmp/wrong-prefix/program.p", "invalid directory prefix");
 reject(dir + "-missing/program.p", "realpath failed (errno ");
 assert(chmod(dir.c_str(), 0000) == 0);
 reject(dir + "/program.p", "permissions are not 0700");
 assert(chmod(dir.c_str(), 0700) == 0);
 const std::string link = dir + "-link";
 assert(symlink(dir.c_str(), link.c_str()) == 0);
 reject(link + "/program.p", "not canonical");
 assert(unlink(link.c_str()) == 0);
 const std::string file = dir + "-file";
 const int fd = open(file.c_str(), O_CREAT | O_WRONLY | O_EXCL, 0600);
 assert(fd >= 0 && close(fd) == 0);
 reject(file + "/program.p", "not a directory");
 assert(unlink(file.c_str()) == 0);
 assert(Zx81CaptureDirectoryErrorForTest(dir + "/program.p", &out).empty());
 assert(out == dir);
 assert(rmdir(dir.c_str()) == 0);
}

void TestPersistentShellDriverAttachDetachAndFloppyIO()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	Fixture fixture;
	assert(fixture.hardware.capabilities().media_units.empty());

	auto make_interface = [](const char* id) {
		CoreInterface iface;
		iface.id = id;
		iface.major = 1;
		iface.minor = 0;
		iface.required = true;
		return iface;
	};
	auto has_unit = [](const mister::Capabilities& caps, std::uint8_t unit_id, mister::MediaUnitState state) {
		for (const auto& unit : caps.media_units) {
			if (unit.unit == unit_id && unit.state == state) return true;
		}
		return false;
	};
	auto find_unit = [](const mister::Capabilities& caps, std::uint8_t unit_id) -> const mister::MediaUnitCapability* {
		for (const auto& unit : caps.media_units) {
			if (unit.unit == unit_id) return &unit;
		}
		return nullptr;
	};

	// 1. ZX81 PR persona attached through SetPrShellDriver + AttachPersistentShellDriver.
	FixedClock clock(100);
	const std::uint16_t zx81_caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMediaZx81Tape |
		FesComputerCapabilityMediaZx81TapeWrite;
	mister_test::ComputerEndpoint zx81_ep(zx81_caps, {{0, {1, FesComputerZx81TapeMaxBytes}}},
		"000000000000000000000000c0030002");
	FesGp zx81_tp(zx81_ep, clock);
	FesGpCoreDriver zx81_driver(zx81_tp);
	CoreDescriptor zx81_desc;
	zx81_desc.format = 2;
	zx81_desc.core.id = "fes.zx81";
	zx81_desc.core.system = "zx81";
	zx81_desc.abi = {FesComputerABIID, 1, 0};
	zx81_desc.build.id = "000000000000000000000000c0030002";
	zx81_desc.interfaces = std::vector<mister::CoreInterface>{
		make_interface(FesComputerInterfaceAudioPcmS16Stereo48kID),
		make_interface(FesComputerInterfaceGamepadPortsID),
		make_interface(FesComputerInterfaceKeyboardHidID),
		make_interface(FesComputerInterfaceMediaZx81TapeID),
		make_interface(FesComputerInterfaceMediaZx81TapeWriteID),
		make_interface(FesComputerInterfaceVideoFixed720p60ID),
	};
	CoreDriverContext zx81_ctx{&zx81_desc, zx81_desc.core.id, 1, {}};
	zx81_driver.BeginSession();
	assert(zx81_driver.Identify(zx81_ctx, 1000).error.ok());
	assert(zx81_driver.Start(zx81_ctx, 1000).error.ok());

	fixture.hardware.SetPrShellDriver(&zx81_driver);
	assert(fixture.hardware.capabilities().media_units.empty());
	assert(fixture.hardware.AttachPersistentShellDriver(&zx81_driver, zx81_desc, 11).ok());
	const auto zx81_hw_caps = fixture.hardware.capabilities();
	assert(has_unit(zx81_hw_caps, 0, mister::MediaUnitState::empty));

	mister::KeyboardHidRows keys{};
	keys[2] = 0x1e;
	assert(fixture.hardware.SetKeyboardHid(keys).ok());
	assert(fixture.hardware.SetController(0, 0x05, 0).ok());
	assert(std::any_of(zx81_ep.requests.begin(), zx81_ep.requests.end(),
		[](const mister_test::ComputerEndpoint::Request& r) { return r.opcode == FesComputerOpcodeKeyboardHid; }));
	assert(std::any_of(zx81_ep.requests.begin(), zx81_ep.requests.end(),
		[](const mister_test::ComputerEndpoint::Request& r) { return r.opcode == FesComputerOpcodeControllerButtons; }));

	const std::string tape_bytes = "ZX81TAPE1234";
	const std::string tape_path = fixture.temporary.File("demo.p", tape_bytes);
	assert(fixture.hardware.InsertComputerMedia(0, tape_path, static_cast<std::uint32_t>(tape_bytes.size())).ok());
	assert(std::any_of(zx81_ep.requests.begin(), zx81_ep.requests.end(),
		[](const mister_test::ComputerEndpoint::Request& r) { return r.opcode == FesComputerOpcodeMediaCommit; }));
	assert(has_unit(fixture.hardware.capabilities(), 0, mister::MediaUnitState::ready));
	assert(fixture.hardware.EjectComputerMedia(0).ok());
	assert(has_unit(fixture.hardware.capabilities(), 0, mister::MediaUnitState::empty));

	// 2. Switching to 486SX attaches fes.pc386, exposes ATA + floppy A/B, and supports read-only floppy I/O.
	const std::uint32_t pc386_caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityAudioPcmS16Stereo48k |
		FesComputerCapabilityMouseRelative | FesComputerCapabilityMemoryHpsDdr |
		FesComputerCapabilityMediaAtaDisk | FesComputerCapabilityPersistenceWords |
		FesComputerCapabilityPc386Machine | FesComputerCapabilityRtcWallClock |
		FesComputerCapabilityMediaPcFloppy;
	mister_test::ComputerEndpoint pc386_ep(pc386_caps, {}, "000000000000000000000000c0030003");
	pc386_ep.abi_minor = 1;
	pc386_ep.verify_reads = 0;
	auto& window = fixture.disk_operations;
	window.region.assign(4u << 20, 0xee);
	window.floppy.assign(2 * FesComputerPcFloppyWindowStride, 0xee);
	pc386_ep.window = &window.region;
	for (unsigned k = 0; k < 2; ++k) {
		pc386_ep.floppies[k].region = &window.floppy;
		pc386_ep.floppies[k].offset = k * FesComputerPcFloppyWindowStride;
	}
	FesGp pc386_tp(pc386_ep, clock);
	FesGpCoreDriver pc386_driver(pc386_tp);
	CoreDescriptor pc386_desc;
	pc386_desc.format = 2;
	pc386_desc.core.id = "fes.pc386";
	pc386_desc.core.system = "pc386";
	pc386_desc.abi = {FesComputerABIID, 1, 1};
	pc386_desc.build.id = "000000000000000000000000c0030003";
	pc386_desc.interfaces = std::vector<mister::CoreInterface>{
		make_interface(FesComputerInterfaceAudioPcmS16Stereo48kID),
		make_interface(FesComputerInterfaceKeyboardHidID),
		make_interface(FesComputerInterfaceMediaAtaDiskID),
		make_interface(FesComputerInterfaceMediaPcFloppyID),
		make_interface(FesComputerInterfaceMemoryHpsDdrID),
		make_interface(FesComputerInterfaceMouseRelativeID),
		make_interface(FesComputerInterfacePc386MachineID),
		make_interface(FesComputerInterfacePersistenceWordsID),
		make_interface(FesComputerInterfaceRtcWallClockID),
		make_interface(FesComputerInterfaceVideoFixed720p60ID),
	};
	CoreDriverContext pc386_ctx{&pc386_desc, pc386_desc.core.id, 2, {}};
	pc386_driver.BeginSession();
	assert(pc386_driver.Identify(pc386_ctx, 1000).error.ok());
	assert(pc386_driver.Start(pc386_ctx, 1000).error.ok());

	fixture.hardware.SetPrShellDriver(&pc386_driver);
	assert(fixture.hardware.AttachPersistentShellDriver(&pc386_driver, pc386_desc, 12).ok());
	const auto pc386_hw_caps = fixture.hardware.capabilities();
	const auto* unit_a = find_unit(pc386_hw_caps, FesComputerPcFloppyUnitA);
	const auto* unit_b = find_unit(pc386_hw_caps, FesComputerPcFloppyUnitB);
	assert(unit_a != nullptr && unit_a->max_bytes == 2949120 && unit_a->state == mister::MediaUnitState::empty);
	assert(unit_b != nullptr && unit_b->max_bytes == 2949120 && unit_b->state == mister::MediaUnitState::empty);

	assert(fixture.hardware.SetKeyboardHid(keys).ok());
	assert(fixture.hardware.SendMouseRelative(12, -7, 0x01).ok());
	assert(std::any_of(pc386_ep.requests.begin(), pc386_ep.requests.end(),
		[](const mister_test::ComputerEndpoint::Request& r) { return r.opcode == FesComputerOpcodeMouseRelative; }));

	std::string floppy_bytes(1474560, '\0');
	for (std::size_t i = 0; i < floppy_bytes.size(); ++i) floppy_bytes[i] = static_cast<char>((i * 13 + 7) & 0xff);
	const std::string floppy_path = fixture.temporary.File("boot144.img", floppy_bytes);
	const std::string bad_size_path = fixture.temporary.File("bad360.img", std::string(368640, 'x'));
	assert(fixture.hardware.InsertComputerMedia(FesComputerPcFloppyUnitA, bad_size_path, 368640).code ==
		mister::ErrorCode::invalid_request);
	assert(fixture.hardware.InsertComputerMedia(FesComputerPcFloppyUnitA, floppy_path, 1474560).ok());
	assert(pc386_ep.floppies[0].state == 3 && pc386_ep.floppies[0].write_protect);
	assert(std::equal(floppy_bytes.begin(), floppy_bytes.end(), window.floppy.begin(),
		[](char a, std::uint8_t b) { return static_cast<std::uint8_t>(a) == b; }));
	assert(fixture.hardware.EjectComputerMedia(FesComputerPcFloppyUnitA).ok());
	assert(pc386_ep.floppies[0].state == 1);

	// 3. Simple-game / application gamepad persona starts USB input delivery.
	std::vector<std::string> pong_events;
	RecordingDriver pong_driver(pong_events);
	CoreDescriptor pong_desc;
	pong_desc.format = 2;
	pong_desc.core.id = "fes.pong";
	pong_desc.core.system = "pong";
	pong_desc.abi = {FesGpABIID, 1, 0};
	pong_desc.build.id = "000000000000000000000000c0030004";
	pong_desc.interfaces = std::vector<mister::CoreInterface>{
		make_interface(FesGpInterfaceGamepadID),
		make_interface(FesGpInterfaceVideoFixed720p60ID),
	};
	fixture.hardware.SetPrShellDriver(&pong_driver);
	assert(fixture.hardware.AttachPersistentShellDriver(&pong_driver, pong_desc, 13).ok());
	assert(fixture.input.open_calls >= 1 && fixture.input.start_calls >= 1);
	assert(fixture.input.Deliver(FesGpButtonUp, 1000).ok());
	assert(pong_driver.button_maps == std::vector<std::uint16_t>({0, FesGpButtonUp}));
	const auto shell_input = fixture.input.writers.back();
	assert(shell_input({FesGpButtonA, -32, 63}, 1000).ok());
	assert(pong_driver.button_maps == std::vector<std::uint16_t>({0, FesGpButtonUp, FesGpButtonA}));

	// 4. Detach clears PR-shell active driver, interfaces, and media state cleanly.
	assert(fixture.hardware.DetachPersistentShellDriver(1000).ok());
	const std::vector<std::uint16_t> retired_maps = {0, FesGpButtonUp, FesGpButtonA, 0};
	assert(pong_driver.button_maps == retired_maps);
	assert(shell_input({FesGpButtonUp, -32, 63}, 1000).ok());
	assert(shell_input({}, 1000).ok());
	assert(pong_driver.button_maps == retired_maps);
	assert(fixture.hardware.capabilities().media_units.empty());
	assert(fixture.hardware.SetKeyboardHid(keys).code == mister::ErrorCode::unsupported_interface);
	assert(fixture.hardware.InsertComputerMedia(FesComputerPcFloppyUnitA, floppy_path, 1474560).code ==
		mister::ErrorCode::unsupported_interface);
}

void TestPersistentShellReportsMediaStreamCapability()
{
	using namespace mister::native;
	using namespace mister::native::generated;

	struct StreamMmio final : Mmio {
		std::uint32_t gpo = 0;
		bool ack = false;
		std::uint16_t abi_tag = FesSimpleComputerAbiTag;
		std::uint32_t caps = FesSimpleComputerCapabilityKeyboard |
			FesSimpleComputerCapabilityVideoFixed720p60 |
			FesSimpleComputerCapabilityMediaBlob |
			FesSimpleComputerCapabilityMediaBlobStream |
			FesSimpleComputerCapabilityAudioPcmS16Stereo48k |
			FesSimpleComputerCapabilityMemoryHpsDdr |
			FesSimpleComputerCapabilityVideoSessionDisplay;
		const std::uint16_t build_words[8] = {0, 0, 0, 0, 0, 0, 0x03c0, 0x0e00};
		mister::Error Read32(std::uint32_t addr, std::uint32_t* val) override
		{
			if (addr != kSpiGpiAddress) return {mister::ErrorCode::io_failed, "bad read", "test"};
			const std::uint8_t opcode = static_cast<std::uint8_t>((gpo & FesGpOpcodeMask) >> 24);
			const std::uint8_t index = static_cast<std::uint8_t>((gpo & FesGpIndexMask) >> 16);
			std::uint16_t rsp = 0;
			bool err = false;
			if (opcode == FesGpOpcodeIdentity) {
				if (index == 0) rsp = FesGpIdentityMagic0;
				else if (index == 1) rsp = FesGpIdentityMagic1;
				else if (index == 2) rsp = FesGpTransportMajor;
				else if (index == 3) rsp = FesGpTransportMinor;
				else if (index == 4) rsp = abi_tag;
				else if (index == 5) rsp = 1;
				else if (index == 6) rsp = 0;
				else if (index == 7) rsp = static_cast<std::uint16_t>(caps);
				else if (index >= 8 && index < 16) rsp = build_words[index - 8];
			} else if (opcode == FesSimpleComputerOpcodeMediaStreamInfo) {
				const std::uint16_t vals[5] = {
					FesSimpleComputerMediaStreamMinBytes, 0,
					32768u, 0,
					FesSimpleComputerMediaStreamChunkMaxBytes};
				rsp = index < 5 ? vals[index] : 0;
			} else if (opcode == FesGpOpcodeGameplay ||
				opcode == FesSimpleComputerOpcodeKeyboard ||
				opcode == FesSimpleComputerOpcodeMenuControl) {
				rsp = 0;
			} else if (opcode == FesSimpleComputerOpcodeMenuInfo &&
				index == FesSimpleComputerMenuInfoStateIndex) {
				rsp = FesSimpleComputerMenuStateQuiesced;
			} else {
				err = true;
				rsp = FesComputerErrorInvalidOpcode;
			}
			*val = FesGpSignature | (ack ? FesGpAckMask : 0u) | (err ? FesGpErrorMask : 0u) | rsp;
			return {};
		}
		mister::Error Write32(std::uint32_t addr, std::uint32_t val) override
		{
			if (addr != kSpiGpoAddress) return {mister::ErrorCode::io_failed, "bad write", "test"};
			gpo = val;
			ack = (val & FesGpRequestMask) != 0;
			return {};
		}
	};

	Fixture base;
	De25VideoBringup video;
	NativeHardware hw(base.opener, base.fpga, video, video, base.input, base.input_identity,
		base.clock, base.log, base.idle, {30000, 10000, 10000}, nullptr, {"/tmp"},
		SplashIdle(), nullptr, nullptr, nullptr, NativePlatform::de25_nano);
	StreamMmio mmio;
	FesGp tp(mmio, base.clock);
	FesGpCoreDriver sms_driver(tp);
	CoreDescriptor sms_desc;
	sms_desc.format = 2;
	sms_desc.core.id = "fes.sms";
	sms_desc.core.system = "sms";
	sms_desc.abi = {FesSimpleComputerABIID, 1, 0};
	sms_desc.build.id = "000000000000000000000000c003000e";
	sms_desc.interfaces = {
		{FesSimpleComputerInterfaceAudioPcmS16Stereo48kID, 1, 0, true},
		{FesSimpleComputerInterfaceKeyboardID, 1, 0, true},
		{FesSimpleComputerInterfaceMediaBlobID, 1, 0, true},
		{FesSimpleComputerInterfaceMediaBlobStreamID, 1, 0, true},
		{FesSimpleComputerInterfaceMemoryHpsDdrID, 1, 0, true},
		{FesSimpleComputerInterfaceVideoFixed720p60ID, 1, 0, true},
		{FesSimpleComputerInterfaceVideoSessionDisplayID, 1, 0, true},
	};
	CoreDriverContext ctx{&sms_desc, sms_desc.core.id, 1, {}};
	sms_driver.BeginSession();
	const auto id_res = sms_driver.Identify(ctx, 1000);
	if (!id_res.error.ok()) {
		std::fprintf(stderr, "sms_driver.Identify failed: %s\n", id_res.error.message.c_str());
	}
	assert(id_res.error.ok());
	assert(sms_driver.Start(ctx, 1000).error.ok());
	hw.SetPrShellDriver(&sms_driver);
	assert(hw.AttachPersistentShellDriver(&sms_driver, sms_desc, 14).ok());
	const auto hw_caps = hw.capabilities();
	assert(hw_caps.media_stream.interface.id == FesSimpleComputerInterfaceMediaBlobStreamID);
	assert(hw_caps.media_stream.interface.major == FesSimpleComputerInterfaceMediaBlobStreamMajor);
	assert(hw_caps.media_stream.interface.minor == FesSimpleComputerInterfaceMediaBlobStreamMinor);
	assert(hw_caps.media_stream.min_bytes == FesSimpleComputerMediaStreamMinBytes);
	assert(hw_caps.media_stream.max_bytes == 32768u);
	assert(hw_caps.media_stream.chunk_bytes == FesSimpleComputerMediaStreamChunkMaxBytes);
	assert(hw.DetachPersistentShellDriver(1000).ok());
	assert(hw.capabilities().media_stream.interface.id.empty());
}

void TestPersistentShellCaptureSessionDisplayAndCapabilities()
{
	using namespace mister::native;
	using namespace mister::native::generated;

	struct PersistentDisplay final : MenuDisplay {
		mister::MenuDisplayInfo info;
		int quiesce_calls = 0;
		int submit_calls = 0;
		int poll_calls = 0;
		bool read_fail = false;
		PersistentDisplay()
		{
			info.geometry = {1280, 720, 5120, 1280u * 720u * 4u, 1280u * 720u * 4u};
			info.configured = true;
			info.enabled = true;
			info.displayed_slot = 1;
			info.displayed_sequence = 7;
		}
		mister::Error ReadInfo(std::uint64_t, mister::MenuDisplayInfo* out) override
		{
			if (read_fail) return {mister::ErrorCode::io_failed, "display down", "menu"};
			*out = info;
			return {};
		}
		mister::Error PollScanout(std::uint64_t, mister::MenuDisplayInfo* out) override
		{
			++poll_calls;
			*out = info;
			return {};
		}
		mister::Error Configure(std::uint64_t) override { return {}; }
		mister::Error Enable(std::uint64_t) override { return {}; }
		mister::Error Submit(std::uint8_t slot, std::uint32_t seq, std::uint64_t) override
		{
			++submit_calls;
			info.displayed_slot = slot;
			info.displayed_sequence = seq;
			info.pending = false;
			return {};
		}
		mister::Error Quiesce(std::uint64_t, const mister::CoreDescriptor*, mister::MenuDisplayInfo*) override
		{
			++quiesce_calls;
			return {};
		}
		mister::Error RunBlit(std::uint32_t, std::uint32_t, std::uint8_t, std::uint64_t) override { return {}; }
		mister::Error ReadBlit(std::uint64_t, MenuBlitState*) override { return {}; }
	};
	struct PersistentMemory final : MenuMemory {
		int share_calls = 0;
		int revoke_calls = 0;
		int clean_calls = 0;
		mister::Error Activate(bool, bool) override { return {}; }
		mister::Error Revoke() override { ++revoke_calls; return {}; }
		mister::Error Share(int* fd) const override
		{
			++const_cast<PersistentMemory*>(this)->share_calls;
			*fd = 42;
			return {};
		}
		mister::Error Clean(std::uint8_t, const std::vector<mister::MenuRect>&) const override
		{
			++const_cast<PersistentMemory*>(this)->clean_calls;
			return {};
		}
		mister::Error CleanBlit(std::uint32_t, std::uint32_t, const std::vector<mister::MenuSpan>&) const override { return {}; }
	};

	Fixture base;
	PersistentDisplay display;
	PersistentMemory memory;
	De25VideoBringup video;
	RecordingDriver driver(base.events);
	NativeHardware hw(base.opener, base.fpga, video, video, base.input, base.input_identity,
		base.clock, base.log, base.idle, {30000, 10000, 10000}, nullptr, {"/tmp"},
		SplashIdle(), &display, &memory, nullptr, NativePlatform::de25_nano);
	hw.SetPrShellDriver(&driver);

	auto make_iface = [](const char* id, std::uint16_t major, std::uint16_t minor, bool req) {
		CoreInterface i;
		i.id = id; i.major = major; i.minor = minor; i.required = req;
		return i;
	};
	auto has_cap_iface = [](const mister::Capabilities& caps, const std::string& abi_id,
		const char* iface_id, std::uint16_t major, std::uint16_t minor) {
		for (const auto& abi : caps.abis) {
			if (abi.id != abi_id) continue;
			for (const auto& iface : abi.interfaces) {
				if (iface.id == iface_id && iface.major == major && iface.minor == minor) return true;
			}
		}
		return false;
	};

	const std::string pkg_id(64, 'a');

	// 1. fes.simple-game capture persona binds live scanout slot/sequence & capabilities.
	CoreDescriptor pong;
	pong.format = 2;
	pong.core.id = "fes.pong";
	pong.core.system = "pong";
	pong.target.platform = "de25_nano";
	pong.target.programming_profile = "de25-hdmi-pr-shell-v1";
	pong.abi = {FesGpABIID, 1, 0};
	pong.build.id = "000000000000000000000000c0030004";
	pong.interfaces = {
		make_iface(FesGpInterfaceGamepadID, 1, 0, true),
		make_iface(FesComputerInterfaceMemoryHpsDdrID, 1, 0, true),
		make_iface(kDe25HpsWindowInterfaceID, 1, 0, true),
		make_iface("fes.fabric.de25-scanout", 1, 3, true),
		make_iface(FesComputerInterfaceVideoSessionDisplayID, 1, 0, true),
		make_iface("fes.capture.de25-native", 1, 0, false),
	};
	assert(hw.AttachPersistentShellDriver(&driver, pong, 21, pkg_id).ok());
	assert(hw.menu_display().available && hw.menu_display().session);
	assert(hw.menu_display().core_generation == 21 && hw.menu_display().package_id == pkg_id);
	assert(hw.menu_display().displayed_sequence == 7);
	assert(hw.menu_display().picture.w > 0 && hw.menu_display().picture.h > 0);
	assert(hw.menu_display().picture.x + hw.menu_display().picture.w <= hw.menu_display().geometry.width);
	assert(hw.menu_display().picture.y + hw.menu_display().picture.h <= hw.menu_display().geometry.height);

	int fd = -1;
	assert(hw.ShareMenuWindow(&fd).ok() && fd == 42 && memory.share_calls == 1);
	std::uint8_t back = 99;
	assert(hw.MenuBackSlot(&back).ok() && back == 0);
	mister::MenuDisplayInfo info;
	assert(hw.PresentMenuSlotPaced(back, 50, &info).ok());
	assert(display.submit_calls == 1 && info.displayed_sequence == 8 && memory.clean_calls == 1);
	assert(hw.PollMenuScanout(&info).ok() && display.poll_calls >= 1);

	// SetSessionDisplay(true, true) neutralizes input; hide clears focus WITHOUT revoke/quiesce.
	assert(hw.SetSessionDisplay(true, true).ok() && hw.menu_display().launcher_focus);
	assert(hw.SetSessionDisplay(false, false).ok());
	assert(!hw.menu_display().launcher_focus && hw.menu_display().available);
	assert(memory.revoke_calls == 0 && display.quiesce_calls == 0);

	const auto pong_caps = hw.capabilities();
	assert(has_cap_iface(pong_caps, FesGpABIID, FesComputerInterfaceVideoSessionDisplayID, 1, 0));
	assert(has_cap_iface(pong_caps, FesGpABIID, "fes.fabric.de25-scanout", 1, 3));
	assert(has_cap_iface(pong_caps, FesGpABIID, kDe25HpsWindowInterfaceID, 1, 0));

	// 2. fes.simple-computer capture persona publishes required interfaces in capabilities().
	CoreDescriptor sms;
	sms.format = 2;
	sms.core.id = "fes.sms";
	sms.core.system = "sms";
	sms.target.platform = "de25_nano";
	sms.target.programming_profile = "de25-hdmi-pr-shell-v1";
	sms.abi = {FesSimpleComputerABIID, 1, 0};
	sms.build.id = "000000000000000000000000c003000e";
	sms.interfaces = {
		make_iface(FesSimpleComputerInterfaceKeyboardID, 1, 0, true),
		make_iface(FesSimpleComputerInterfaceMemoryHpsDdrID, 1, 0, true),
		make_iface(kDe25HpsWindowInterfaceID, 1, 0, true),
		make_iface("fes.fabric.de25-scanout", 1, 3, true),
		make_iface(FesSimpleComputerInterfaceVideoSessionDisplayID, 1, 0, true),
		make_iface("fes.capture.de25-native", 1, 0, false),
	};
	assert(hw.AttachPersistentShellDriver(&driver, sms, 22, pkg_id).ok());
	const auto sms_caps = hw.capabilities();
	assert(has_cap_iface(sms_caps, FesSimpleComputerABIID, FesSimpleComputerInterfaceVideoSessionDisplayID, 1, 0));
	assert(has_cap_iface(sms_caps, FesSimpleComputerABIID, "fes.fabric.de25-scanout", 1, 3));
	assert(has_cap_iface(sms_caps, FesSimpleComputerABIID, kDe25HpsWindowInterfaceID, 1, 0));

	// 3. Detach clears menu_status_ without revoking persistent scanout.
	assert(hw.DetachPersistentShellDriver(1000).ok());
	assert(!hw.menu_display().available && !hw.menu_display().session);
	assert(memory.revoke_calls == 0 && display.quiesce_calls == 0);

	// 4. Failed ReadInfo during attach rolls back cleanly.
	display.read_fail = true;
	assert(!hw.AttachPersistentShellDriver(&driver, sms, 23, pkg_id).ok());
	assert(!hw.menu_display().available && !hw.menu_display().session);
}

void TestNdsSession()
{
	using namespace mister::native;
	using namespace mister::native::generated;
	const char* tmp = std::getenv("TMPDIR");
	TempDirectory workspace(tmp ? tmp : "/tmp");
	workspace.File("OWNER", "owner: fes-nds / lifecycle test\npurpose: synthetic MENU and DS images\nwhen: after test\n");
	TempDirectory package(workspace.path), menu(workspace.path);
	const std::string rbf = ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
	const auto rbf_hash = mister::native::Sha256Hex([&] {
		mister::native::Sha256 h; h.Update(rbf.data(), rbf.size()); return h.Final();
	}());
	std::string manifest =
		"format = 2\n\n[core]\nid = \"fes.nds\"\nname = \"DS\"\n"
		"description = \"Synthetic DS test fixture; never deploy.\"\nversion = \"0.1.0\"\n\n"
		"[target]\nplatform = \"de25_nano\"\ndevice = \"A5EB013BB23BE4SCS\"\n"
		"programming_profile = \"de25-linux-computer-v1\"\n\n"
		"[payload]\nfile = \"core.rbf\"\nsize = " + std::to_string(rbf.size()) + "\nsha256 = \"" + rbf_hash + "\"\n\n"
		"[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 0\n\n";
	for (const char* id : {"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.gamepad.ports",
		"fes.audio.pcm-s16-stereo-48k", "fes.video.session-display", "fes.fabric.video.display-plane",
		"fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.fabric.de25-nds-loader"})
		manifest += "[[interfaces]]\nid = \"" + std::string(id) + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest += "[[interfaces]]\nid = \"fes.fabric.de25-scanout\"\nmajor = 1\nminor = 3\nrequired = true\n";
	manifest += "[[interfaces]]\nid = \"fes.capture.de25-native\"\nmajor = 1\nminor = 0\nrequired = false\n";
	manifest += "\n[build]\nid = \"0123456789abcdeffedcba9876543210\"\nrepository = \"https://github.com/fes-system/fes-nds\"\n"
		"revision = \"a17e1f472e650d38057e29b4a4ec6232dbe7d8bd\"\nrecipe_sha256 = \"" + std::string(64, 'a') + "\"\n"
		"toolchain = \"Quartus\"\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", rbf);
	OpenedCorePackage opened;
	const auto open_err = OpenCorePackage(package.path, "", &opened);
	if (!open_err.ok()) fprintf(stderr, "nds open_err: %s\n", open_err.message.c_str());
	assert(open_err.ok());

	assert(DeclaresDe25NdsLoader(opened.descriptor));
	assert(CheckDe25StandardComputerContract(opened.descriptor).ok());
	auto alt = opened.descriptor;
	alt.core.id = "org.custom-nds";
	assert(DeclaresDe25NdsLoader(alt));
	assert(CheckDe25StandardComputerContract(alt).ok());
	auto bad = opened.descriptor;
	bad.core.id = "";
	assert(!DeclaresDe25NdsLoader(bad));
	assert(!CheckDe25StandardComputerContract(bad).ok());
	bad = opened.descriptor;
	bad.interfaces.push_back({kDe25Model3LoaderInterfaceID, 1, 0, true});
	assert(!CheckDe25StandardComputerContract(bad).ok());
	for (const char* id : {kDe25NdsLoaderInterfaceID, kDe25HpsWindowInterfaceID, FesComputerInterfaceMemoryHpsDdrID}) {
		bad = opened.descriptor;
		auto it = std::find_if(bad.interfaces.begin(), bad.interfaces.end(),
			[id](const auto& entry) { return entry.id == id; });
		assert(it != bad.interfaces.end());
		it->minor = 1;
		assert(!CheckDe25StandardComputerContract(bad).ok());
		bad.interfaces.erase(it);
		if (std::string(id) == kDe25NdsLoaderInterfaceID) {
			assert(!DeclaresDe25NdsLoader(bad));
		} else {
			assert(!CheckDe25StandardComputerContract(bad).ok());
		}
	}
	bad = opened.descriptor;
	auto capture = std::find_if(bad.interfaces.begin(), bad.interfaces.end(),
		[](const auto& entry) { return entry.id == kDe25RawCaptureInterfaceID; });
	assert(capture != bad.interfaces.end());
	capture->required = true;
	assert(!CheckDe25StandardComputerContract(bad).ok());
	bad.interfaces.erase(capture);
	assert(!CheckDe25StandardComputerContract(bad).ok());

	// Exercise the real DE25 idle replacement path, including a failed
	// save followed by another attempt at the configured MENU.
	auto menu_manifest = manifest.substr(0, manifest.find("[[interfaces]]"));
	ReplaceAll(&menu_manifest, "fes.nds", "fes.menu");
	ReplaceAll(&menu_manifest, "fes.computer", "fes.application");
	ReplaceAll(&menu_manifest, "de25-linux-computer-v1", "de25-linux-menu-v1");
	for (const char* id : {"fes.video.fixed-720p60", "fes.video.menu-display"})
		menu_manifest += "[[interfaces]]\nid = \"" + std::string(id) + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	menu_manifest += "[[interfaces]]\nid = \"fes.fabric.de25-scanout\"\nmajor = 1\nminor = 3\nrequired = true\n";
	menu_manifest += manifest.substr(manifest.find("[build]"));
	menu.File("manifest.toml", menu_manifest);
	menu.File("core.rbf", rbf);
	OpenedCorePackage menu_package;
	assert(OpenCorePackage(menu.path, "", &menu_package).ok());

	TempDirectory media(workspace.path);
	const auto guest = mister_test::nds::Guest(1);
	const auto card = media.File("guest.nds", std::string(guest.begin(), guest.end()));
	const auto parent = media.path + "/fes.nds";
	const auto dir = parent + "/" + GameDataNamespace("fes.nds", "guest");
	const auto path = mister_test::nds::BackupFile(dir, guest);
	// An installed agent provides the data root, even on a title's first boot.
	assert(access(parent.c_str(), F_OK) != 0 && errno == ENOENT);
	const mister::NdsLaunchFiles files{card, 512, "", "", "", media.path, "guest"};
	std::vector<std::string> events;
	RecordingOpener opener(events);
	RecordingFpga fpga(events);
	fpga.boot_hps_ddr_layout = false;
	mister_test::nds::TestClock clock;
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMemoryHpsDdr |
		FesComputerCapabilityVideoSessionDisplay;
	mister_test::AtomicComputerBridge bridge(caps, opened.descriptor.build.id, {0, 0});
	bridge.display = [](unsigned op, unsigned index, unsigned) -> std::pair<unsigned, std::uint16_t> {
		if (op == FesApplicationOpcodeMenuInfo && index == FesApplicationMenuInfoStateIndex)
			return {0, static_cast<std::uint16_t>(FesApplicationMenuStateConfigured | FesApplicationMenuStateQuiesced)};
		return {0, 0};
	};
	De25ComputerMmio registers(bridge);
	FesGp gp(registers, clock, FesGpTransport::de25_computer);
	FesGpCoreDriver driver(gp);
	mister_test::de25_menu::Operations operations;
	mister_test::de25_menu::SessionControl control(operations);
	LinuxDe25Menu presenter(clock, operations, control, 5);
	De25MenuCoreDriver menu_driver(presenter);
	fpga.on_program = [&] { control.enabled = false; control.quiesced = true; };
	RecordingVideo idle_video(events);
	LedgerLog log(events);
	UnitDe25CoreVideo video;
	RecordingInput input(events, clock);
	TempDirectory splash(workspace.path);
	const auto idle = splash.File("idle.rbf", "idle");
	const InputDeviceIdentity identity = {"test", 0, 0, 0, 0};

	WindowOwner owner(events, opened.descriptor.build.id);
	De25HpsWindow window(owner);
	mister_test::nds::LoaderPort port(clock);
	port.grant = true;
	De25NdsLoader loader(port, clock);
	NativeHardware hardware(opener, fpga, idle_video, video, input, identity, clock, log,
		idle, {30000, 10000, 10000, 10000}, &driver, {workspace.path},
		SplashIdle(), &presenter, &presenter, nullptr, NativePlatform::de25_nano, nullptr, &menu_driver);
	hardware.SetHpsWindow(&window);
	auto admit = [&] {
		std::unique_ptr<mister::AdmittedCorePackage> pkg;
		assert(hardware.AdmitCorePackage(package.path, opened.package_id, &pkg).ok());
		return pkg;
	};
	auto next = admit();
	assert(!hardware.PrepareNds(next.get(), files).ok());
	hardware.SetNdsLoader(&loader);
	assert(!hardware.LoadCore(std::move(next), 1).error.ok());
	assert(!port.writes && !window.IsOpen());
	auto launch = [&](unsigned generation) {
		auto pkg = admit();
		const auto prepared = hardware.PrepareNds(pkg.get(), files);
		if (!prepared.ok()) fprintf(stderr, "DS preflight: %s\\n", prepared.message.c_str());
		assert(prepared.ok());
		return hardware.LoadCore(std::move(pkg), generation).error;
	};
	assert(hardware.ConfigureMenuPackage(menu.path, menu_package.package_id).error.ok());
	const auto first = launch(2);
	if (!first.ok()) fprintf(stderr, "DS load: %s\\n", first.message.c_str());
	assert(first.ok());
	assert(hardware.SetNdsTouch(64, 64, true).ok() && port.reg[9] == 0x85800480);
	mister::KeyboardHidRows hid{};
	hid[0] = 0x10; // USB A independently holds the DS X button.
	assert(hardware.SetKeyboardHid(hid).ok());
	const auto gp_writes = bridge.writes;
	// Each pad alone can reach all twelve DS buttons. Exercise single-bit
	// replacement snapshots so a swapped direction or retained bit is visible.
	const unsigned expected[] = {0x40,0x80,0x20,0x10,0x02,0x01,0x04,0x08,0x800,0x400,0x200,0x100};
	for (unsigned pad : {0, 1}) {
		unsigned button = 1;
		for (auto keys : expected) {
			const auto writes = port.writes;
			assert(hardware.SetController(pad, button, 0).ok());
			assert(port.writes == writes + 1 && port.reg[8] == keys && port.reg[9] == 0x85800480);
			button <<= 1;
		}
		assert(hardware.SetController(pad, 0, 0).ok() && !port.reg[8]);
	}
	assert(bridge.writes == gp_writes && bridge.endpoint.rows[0] == 0x10);
	assert(hardware.SetController(0, 0x110, 0).ok() && port.reg[8] == 0x802); // pad A + X are the DS's B + Y
	assert(hardware.SetController(1, 0x900, 0).ok() && port.reg[8] == 0x902); // pad X + R are the DS's Y + R
	assert(hardware.SetController(0, 0, 0).ok() && port.reg[8] == 0x900);
	const auto pad_writes = port.writes;
	assert(hardware.SetController(1, 0, 1).code == mister::ErrorCode::unsupported_interface);
	assert(hardware.SetController(2, 0, 0).code == mister::ErrorCode::invalid_request);
	assert(hardware.SetController(1, 0x1000, 0).code == mister::ErrorCode::invalid_request);
	assert(port.writes == pad_writes && port.reg[8] == 0x900 && port.reg[9] == 0x85800480);
	assert(hardware.SetController(0, 0xfff, 0).ok() && port.reg[8] == 0xfff);
	assert(hardware.SetSessionDisplay(true, true).ok() && !port.reg[8] && !port.reg[9]);
	assert(!bridge.endpoint.rows[0]);
	assert(hardware.SetController(1, 0xfff, 0).ok() && !port.reg[8]);
	assert(hardware.SetNdsTouch(64, 64, true).ok() && !port.reg[9]);
	assert(hardware.SetSessionDisplay(true, false).ok());
	assert(hardware.SetController(0, 0x400, 0).ok() && port.reg[8] == 0x200);
	assert(hardware.SetNdsTouch(255, 191, true).ok() && port.reg[9] == 0x8e6e0ef2);
	assert(hardware.SetNdsTouch(0, 0, false).ok() && !port.reg[9] && port.reg[8] == 0x200);
	assert(loader.active() && port.running && window.IsOpen());
	assert(port.ram.at(0x800000) == 0xff);
	port.ram.at(0x800000) = 0xa5;
	// Unprepared replacement must leave both the old game and its save intact.
	assert(!hardware.LoadCore(admit(), 3).error.ok());
	assert(port.running && port.starts == 1 && window.IsOpen() && port.reg[8] == 0x200);
	// An invalid destination must not stop the old guest or follow a link.
	auto rejected = files;
	rejected.game_id = "second";
	const auto link = parent + "/" + GameDataNamespace("fes.nds", rejected.game_id);
	assert(!symlink(dir.c_str(), link.c_str()));
	auto blocked = admit();
	assert(hardware.PrepareNds(blocked.get(), rejected).code == mister::ErrorCode::save_failed);
	assert(!unlink(link.c_str()) && port.running && port.starts == 1 && window.IsOpen());
#if defined(__linux__)
	// Probe the destination before allowing a replacement. A failed
	// directory sync must leave this guest running with no new backup.
	fail_media_directory_sync = true;
	auto unwritable = admit();
	assert(hardware.PrepareNds(unwritable.get(), files).code == mister::ErrorCode::save_failed);
	assert(!fail_media_directory_sync && port.running && port.starts == 1 && window.IsOpen());
	assert(access(path.c_str(), F_OK) != 0 && errno == ENOENT);
#endif
	port.fail_stop = true;
	assert(!launch(4).ok() && loader.active() && port.starts == 1 && window.IsOpen());
	port.fail_stop = false;
	assert(launch(5).ok());
	assert(port.starts == 2 && port.running && port.ram.at(0x800000) == 0xa5);
	assert(!port.reg[8] && hardware.SetController(1, 0x200, 0).ok() && port.reg[8] == 0x400);
	port.ram.at(0x800001) = 0x64;
	// Direct process handoff requires idle MENU. A failed snapshot and
	// then a conflicting writer must retain the grant and the MENU target.
	assert(hardware.Shutdown().code == mister::ErrorCode::busy);
	const int programs = fpga.calls;
	port.fail_addr = 0x40800020;
	assert(hardware.LoadIdle().error.code == mister::ErrorCode::io_failed);
	assert(loader.active() && !port.running && window.IsOpen() && fpga.calls == programs);
	port.fail_addr = 0;
	const auto before = mister_test::nds::ReadFile(path);
	const mister_test::nds::Bytes conflict(512, 0x77);
	mister_test::nds::WriteFile(path, conflict);
	assert(hardware.LoadIdle().error.code == mister::ErrorCode::stale_revision);
	assert(mister_test::nds::ReadFile(path) == conflict && loader.active() && window.IsOpen());
	assert(fpga.calls == programs);
	mister_test::nds::WriteFile(path, before);
	// Once captured, a retry publishes the original snapshot without
	// reading the device again.
	port.block_mmio = true;
	assert(hardware.LoadIdle().error.ok() && hardware.menu_display().available);
	assert(!window.IsOpen() && !loader.active() && fpga.calls == programs + 1);
	port.block_mmio = false;
	// A loader alone does not advertise controller ports.
	TempDirectory no_pads(workspace.path);
	auto no_pads_manifest = manifest;
	ReplaceAll(&no_pads_manifest, "[[interfaces]]\nid = \"fes.gamepad.ports\"\nmajor = 1\nminor = 0\nrequired = true\n", "");
	no_pads.File("manifest.toml", no_pads_manifest);
	no_pads.File("core.rbf", rbf);
	OpenedCorePackage no_pads_package;
	assert(OpenCorePackage(no_pads.path, "", &no_pads_package).ok());
	bridge.endpoint.set_capabilities(caps & ~FesComputerCapabilityGamepadPorts);
	assert(hardware.AdmitCorePackage(no_pads.path, no_pads_package.package_id, &next).ok());
	assert(hardware.PrepareNds(next.get(), files).ok() && hardware.LoadCore(std::move(next), 6).error.ok());
	assert(hardware.SetController(0, 0x100, 0).code == mister::ErrorCode::unsupported_interface && !port.reg[8]);
	assert(hardware.LoadIdle().error.ok());
	bridge.endpoint.set_capabilities(caps);
	assert(launch(7).ok() && port.ram.at(0x800001) == 0x64);
	// The outgoing game saves even when its replacement fails to program.
	port.ram.at(0x800002) = 0x35;
	fpga.fail_call = fpga.calls + 1;
	assert(!launch(8).ok() && fpga.calls == fpga.fail_call);
	assert(!window.IsOpen() && !port.running && !loader.active());
	auto backup = mister_test::nds::ReadFile(path);
	assert(backup.size() == 512 && backup[0] == 0xa5 && backup[1] == 0x64 && backup[2] == 0x35);
	assert(unlink(path.c_str()) == 0);
	assert(rmdir(dir.c_str()) == 0 && rmdir(parent.c_str()) == 0);
}

void TestModel3PersistenceRetryAndReloadRefresh()
{
	using namespace mister::native;
	using namespace mister::native::generated;

	struct LocalModel3Bridge final : Mmio {
		std::uint32_t cursor = 0;
		std::uint32_t status = FesDe25Model3LoaderStatusMemoryReady;
		std::uint32_t bridge_status = FesDe25Model3LoaderBridgeStatusMemoryReady;
		std::uint32_t clear_status = 0;
		std::uint32_t eep_ctrl = 0;
		std::uint32_t eep_wdata = 0;
		std::array<std::uint16_t, FesDe25Model3LoaderEepromWords> eeprom{};
		std::vector<std::uint8_t> backup_ram = std::vector<std::uint8_t>(FesDe25Model3LoaderBackupRamBytes, 0);
		std::map<std::uint32_t, std::uint32_t> bank_b;

		mister::Error Read32(std::uint32_t offset, std::uint32_t* value) override
		{
			switch (offset) {
			case FesDe25Model3LoaderBridgeIdOffset: *value = FesDe25Model3LoaderBridgeId; return {};
			case FesDe25Model3LoaderAddrOffset: *value = cursor; return {};
			case FesDe25Model3LoaderBridgeStatusOffset: *value = bridge_status; return {};
			case FesDe25Model3LoaderDataOffset:
			case FesDe25Model3LoaderDataNoincOffset:
				if (cursor & FesDe25Model3LoaderRegPageBit) {
					const std::uint32_t r = cursor & 0xFFu;
					if (r == FesDe25Model3LoaderIdOffset) *value = FesDe25Model3LoaderId;
					else if (r == FesDe25Model3LoaderStatusOffset) *value = status;
					else if (r == FesDe25Model3LoaderClearStatusOffset) *value = clear_status;
					else if (r == FesDe25Model3LoaderEepDataOffset) *value = eeprom[eep_ctrl & 0x3Fu];
					else *value = 0;
				} else if (cursor >= FesDe25Model3LoaderBackupRamOffset &&
					cursor + 4 <= FesDe25Model3LoaderBackupRamOffset + FesDe25Model3LoaderBackupRamBytes) {
					const std::size_t off = cursor - FesDe25Model3LoaderBackupRamOffset;
					*value = static_cast<std::uint32_t>(backup_ram[off]) |
						(static_cast<std::uint32_t>(backup_ram[off + 1]) << 8) |
						(static_cast<std::uint32_t>(backup_ram[off + 2]) << 16) |
						(static_cast<std::uint32_t>(backup_ram[off + 3]) << 24);
					if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
				} else {
					auto it = bank_b.find(cursor);
					*value = (it == bank_b.end()) ? 0u : it->second;
					if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
				}
				return {};
			default: return {mister::ErrorCode::io_failed, "unexpected read"};
			}
		}

		mister::Error Write32(std::uint32_t offset, std::uint32_t value) override
		{
			switch (offset) {
			case FesDe25Model3LoaderAddrOffset: cursor = value & 0x1FFFFFFCu; return {};
			case FesDe25Model3LoaderDataOffset:
			case FesDe25Model3LoaderDataNoincOffset:
				if (cursor & FesDe25Model3LoaderRegPageBit) {
					const std::uint32_t r = cursor & 0xFFu;
					if (r == FesDe25Model3LoaderCmdOffset) {
						if (value == FesDe25Model3LoaderCmdClr) {
							std::fill(backup_ram.begin(), backup_ram.end(), std::uint8_t{0});
							eeprom.fill(0);
							clear_status = FesDe25Model3LoaderClearStatusDone;
						} else if (value == FesDe25Model3LoaderCmdRun) {
							status |= FesDe25Model3LoaderStatusRunning;
							bridge_status |= FesDe25Model3LoaderBridgeStatusRunning;
						} else if (value == FesDe25Model3LoaderCmdStop) {
							status &= ~FesDe25Model3LoaderStatusRunning;
							bridge_status &= ~FesDe25Model3LoaderBridgeStatusRunning;
						}
					} else if (r == FesDe25Model3LoaderEepDataOffset) {
						eep_wdata = value & 0xFFFFu;
					} else if (r == FesDe25Model3LoaderEepCtrlOffset) {
						eep_ctrl = value;
						if (value & 0x80000000u) eeprom[value & 0x3Fu] = static_cast<std::uint16_t>(eep_wdata);
					}
				} else if (cursor >= FesDe25Model3LoaderBackupRamOffset &&
					cursor + 4 <= FesDe25Model3LoaderBackupRamOffset + FesDe25Model3LoaderBackupRamBytes) {
					const std::size_t off = cursor - FesDe25Model3LoaderBackupRamOffset;
					backup_ram[off] = static_cast<std::uint8_t>(value & 0xFFu);
					backup_ram[off + 1] = static_cast<std::uint8_t>((value >> 8) & 0xFFu);
					backup_ram[off + 2] = static_cast<std::uint8_t>((value >> 16) & 0xFFu);
					backup_ram[off + 3] = static_cast<std::uint8_t>((value >> 24) & 0xFFu);
					if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
				} else {
					bank_b[cursor] = value;
					if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
				}
				return {};
			default: return {mister::ErrorCode::io_failed, "unexpected write"};
			}
		}
	};

	TempDirectory package;
	const std::string rbf = ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
	const auto rbf_hash = mister::native::Sha256Hex([&] {
		mister::native::Sha256 h; h.Update(rbf.data(), rbf.size()); return h.Final();
	}());
	std::string manifest =
		"format = 2\n\n[core]\nid = \"fes.model3\"\nname = \"Model 3\"\n"
		"description = \"Synthetic Model 3 test fixture; never deploy.\"\nversion = \"0.1.0\"\n\n"
		"[target]\nplatform = \"de25_nano\"\ndevice = \"A5EB013BB23BE4SCS\"\n"
		"programming_profile = \"de25-linux-computer-v1\"\n\n"
		"[payload]\nfile = \"core.rbf\"\nsize = " + std::to_string(rbf.size()) + "\nsha256 = \"" + rbf_hash + "\"\n\n"
		"[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 0\n\n";
	for (const char* id : {"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.gamepad.ports",
		"fes.audio.pcm-s16-stereo-48k", "fes.video.session-display", "fes.fabric.video.display-plane",
		"fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.fabric.de25-model3-loader"})
		manifest += "[[interfaces]]\nid = \"" + std::string(id) + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest += "[[interfaces]]\nid = \"fes.fabric.de25-scanout\"\nmajor = 1\nminor = 3\nrequired = true\n";
	manifest += "[[interfaces]]\nid = \"fes.capture.de25-native\"\nmajor = 1\nminor = 0\nrequired = false\n";
	manifest += "\n[build]\nid = \"0123456789abcdeffedcba9876543210\"\nrepository = \"https://github.com/fes-system/fes-model3\"\n"
		"revision = \"a17e1f472e650d38057e29b4a4ec6232dbe7d8bd\"\nrecipe_sha256 = \"" + std::string(64, 'a') + "\"\n"
		"toolchain = \"Quartus\"\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", rbf);
	OpenedCorePackage opened;
	const auto open_err = OpenCorePackage(package.path, "", &opened);
	if (!open_err.ok()) fprintf(stderr, "model3 open_err: %s\n", open_err.message.c_str());
	assert(open_err.ok());

	TempDirectory stream_dir;
	std::vector<std::uint8_t> stream(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
	std::memcpy(stream.data(), "FESM3R1\0", 8);
	const auto put32 = [&](std::size_t off, std::uint32_t v) {
		stream[off] = v & 0xFFu; stream[off + 1] = (v >> 8) & 0xFFu;
		stream[off + 2] = (v >> 16) & 0xFFu; stream[off + 3] = (v >> 24) & 0xFFu;
	};
	put32(8, FesDe25Model3LoaderStreamVersion);
	put32(12, FesDe25Model3LoaderInputModeVf3);
	put32(16, 0xFFFFFFFFu); put32(20, 0x000000FFu); put32(24, 0x80808080u); put32(28, 0x80808080u);
	put32(32, 1u); put32(64, 0x06200000u); put32(68, 16u);
	const std::string stream_path = stream_dir.File("vf3.fesm3", std::string(stream.begin(), stream.end()));

	TempDirectory data_parent;
	const std::string data_root = data_parent.path + "/core-data";
	assert(mkdir(data_root.c_str(), 0700) == 0);

	std::vector<std::string> events;
	RecordingOpener opener(events);
	RecordingFpga fpga(events);
	fpga.boot_hps_ddr_layout = false;
	FixedClock clock(100);
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMemoryHpsDdr |
		FesComputerCapabilityVideoSessionDisplay;
	mister_test::AtomicComputerBridge bridge(caps, opened.descriptor.build.id, {0, 0});
	bridge.display = [](unsigned op, unsigned index, unsigned) -> std::pair<unsigned, std::uint16_t> {
		if (op == FesApplicationOpcodeMenuInfo && index == FesApplicationMenuInfoStateIndex)
			return {0, static_cast<std::uint16_t>(FesApplicationMenuStateConfigured | FesApplicationMenuStateQuiesced)};
		return {0, 0};
	};
	De25ComputerMmio registers(bridge);
	FesGp gp(registers, clock, FesGpTransport::de25_computer);
	FesGpCoreDriver driver(gp);
	struct FakeMenuDisplay final : MenuDisplay {
		mister::Error ReadInfo(std::uint64_t, mister::MenuDisplayInfo* out) override
		{
			if (out) {
				*out = {};
				out->configured = true;
				out->enabled = false;
				out->quiesced = true;
				out->pixel_format = FesDisplayPlanePixelFormatPremultipliedRgba;
			}
			return {};
		}
		mister::Error Configure(std::uint64_t) override { return {}; }
		mister::Error Enable(std::uint64_t) override { return {}; }
		mister::Error Submit(std::uint8_t, std::uint32_t, std::uint64_t) override { return {}; }
		mister::Error Quiesce(std::uint64_t, const mister::CoreDescriptor*, mister::MenuDisplayInfo* out) override
		{ if (out) { *out = {}; out->quiesced = true; } return {}; }
		mister::Error RunBlit(std::uint32_t, std::uint32_t, std::uint8_t, std::uint64_t) override { return {}; }
		mister::Error ReadBlit(std::uint64_t, MenuBlitState* out) override { if (out) *out = {}; return {}; }
	} display;
	struct FakeMenuMemory final : MenuMemory {
		mister::Error BindSession(const mister::CoreDescriptor&, std::uint64_t) override { return {}; }
		mister::Error Activate(bool, bool) override { return {}; }
		mister::Error Revoke() override { return {}; }
		mister::Error StopExposure(std::uint64_t) override { return {}; }
		mister::Error Share(int*) const override { return {mister::ErrorCode::unsupported_interface, "unused"}; }
		mister::Error Clean(std::uint8_t, const std::vector<mister::MenuRect>&) const override { return {}; }
		mister::Error CleanBlit(std::uint32_t, std::uint32_t, const std::vector<mister::MenuSpan>&) const override { return {}; }
	} memory;
	RecordingVideo idle_video(events);
	LedgerLog log(events);
	UnitDe25CoreVideo video;
	RecordingInput input(events, clock);
	TempDirectory splash;
	const auto idle = splash.File("idle.rbf", "idle");
	const InputDeviceIdentity identity = {"test", 0, 0, 0, 0};

	WindowOwner owner(events, opened.descriptor.build.id);
	De25HpsWindow window(owner);
	LocalModel3Bridge m3_bridge;
	De25Model3Loader m3_loader(m3_bridge, clock);

	NativeHardware hardware(opener, fpga, idle_video, video, input, identity, clock, log,
		idle, {30000, 10000, 10000, 10000}, &driver, {"/tmp"},
		SplashIdle(), &display, &memory, nullptr, NativePlatform::de25_nano);
	hardware.SetHpsWindow(&window);
	hardware.SetModel3Loader(&m3_loader);

	const mister::Model3LaunchFiles files{stream_path, data_root, "vf3"};

	// 1. Initial launch of vf3.
	std::unique_ptr<mister::AdmittedCorePackage> a1;
	const auto adm1 = hardware.AdmitCorePackage(package.path, opened.package_id, &a1);
	if (!adm1.ok()) fprintf(stderr, "model3 adm1: %s\n", adm1.message.c_str());
	assert(adm1.ok());
	assert(hardware.PrepareModel3(a1.get(), files).ok());
	auto r1 = hardware.LoadCore(std::move(a1), 1);
	if (!r1.error.ok()) fprintf(stderr, "model3 load1: %s\n", r1.error.message.c_str());
	assert(r1.error.ok());
	assert(m3_loader.active());

	// Mutate running guest's EEPROM word 0 and Backup RAM byte 0.
	m3_bridge.eeprom[0] = 0x2222u;
	m3_bridge.backup_ram[0] = 0x77u;

	// 2. Reload the SAME game while running (PrepareModel3 runs before QuiesceForReplacement).
	std::unique_ptr<mister::AdmittedCorePackage> a2;
	assert(hardware.AdmitCorePackage(package.path, opened.package_id, &a2).ok());
	assert(hardware.PrepareModel3(a2.get(), files).ok());
	auto r2 = hardware.LoadCore(std::move(a2), 2);
	if (!r2.error.ok()) fprintf(stderr, "model3 load2: %s\n", r2.error.message.c_str());
	assert(r2.error.ok());
	assert(m3_bridge.eeprom[0] == 0x2222u);
	assert(m3_bridge.backup_ram[0] == 0x77u);

	// 3. Block persistence directory so SavePersistenceFiles fails on replacement,
	//    then confirm subsequent replacements retry the retained save instead of losing it.
	m3_bridge.eeprom[1] = 0x3333u;
	m3_bridge.backup_ram[1] = 0x88u;
	const std::string save_dir = data_root + "/fes.model3/vf3";
	const std::string moved = data_root + "/fes.model3-moved";
	assert(rename((data_root + "/fes.model3").c_str(), moved.c_str()) == 0);
	const int block_fd = open((data_root + "/fes.model3").c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
	assert(block_fd >= 0);
	close(block_fd);

	std::unique_ptr<mister::AdmittedCorePackage> a3;
	assert(hardware.AdmitCorePackage(package.path, opened.package_id, &a3).ok());
	assert(hardware.PrepareModel3(a3.get(), {stream_path, "", ""}).ok());
	auto fail1 = hardware.LoadCore(std::move(a3), 3);
	assert(fail1.error.code == mister::ErrorCode::save_failed);
	assert(!m3_loader.active());

	// Second replacement while still blocked must keep failing (pending save retained).
	std::unique_ptr<mister::AdmittedCorePackage> a4;
	assert(hardware.AdmitCorePackage(package.path, opened.package_id, &a4).ok());
	assert(hardware.PrepareModel3(a4.get(), {stream_path, "", ""}).ok());
	auto fail2 = hardware.LoadCore(std::move(a4), 4);
	assert(fail2.error.code == mister::ErrorCode::save_failed);

	// Unblock persistence directory and confirm pending save flushes and reloads cleanly.
	assert(unlink((data_root + "/fes.model3").c_str()) == 0);
	assert(rename(moved.c_str(), (data_root + "/fes.model3").c_str()) == 0);
	std::unique_ptr<mister::AdmittedCorePackage> a5;
	assert(hardware.AdmitCorePackage(package.path, opened.package_id, &a5).ok());
	assert(hardware.PrepareModel3(a5.get(), files).ok());
	auto ok3 = hardware.LoadCore(std::move(a5), 5);
	if (!ok3.error.ok()) fprintf(stderr, "model3 retry load: %s\n", ok3.error.message.c_str());
	assert(ok3.error.ok());
	assert(m3_bridge.eeprom[0] == 0x2222u && m3_bridge.eeprom[1] == 0x3333u);
	assert(m3_bridge.backup_ram[0] == 0x77u && m3_bridge.backup_ram[1] == 0x88u);

	Model3Persistence disk;
	assert(De25Model3Loader::LoadPersistenceFiles(save_dir, &disk).ok());
	assert(disk.has_eeprom && disk.eeprom[0] == 0x2222u && disk.eeprom[1] == 0x3333u);
	assert(disk.has_backup_ram && disk.backup_ram[0] == 0x77u && disk.backup_ram[1] == 0x88u);

	assert(unlink((save_dir + "/backup_ram.bin").c_str()) == 0);
	assert(unlink((save_dir + "/eeprom.bin").c_str()) == 0);
	assert(rmdir(save_dir.c_str()) == 0);
	assert(rmdir((data_root + "/fes.model3").c_str()) == 0);
	assert(rmdir(data_root.c_str()) == 0);
}

void TestModel3VehicleAnalogInputDelivery()
{
	using namespace mister::native;
	using namespace mister::native::generated;

	struct VehicleModel3Bridge final : Mmio {
		std::mutex mu;
		std::condition_variable cv;
		std::uint32_t cursor = 0;
		std::uint32_t status = FesDe25Model3LoaderStatusMemoryReady;
		std::uint32_t bridge_status = FesDe25Model3LoaderBridgeStatusMemoryReady;
		std::uint32_t clear_status = 0;
		std::uint32_t cfg = 0;
		std::uint32_t sys_p1 = 0xFFFFFFFFu;
		std::uint32_t sys_b1 = 0x000000FFu;
		std::uint32_t adc_lo = 0x80808080u;
		std::uint32_t adc_hi = 0x80808080u;
		std::uint32_t eep_ctrl = 0;
		std::uint32_t eep_wdata = 0;
		std::array<std::uint16_t, FesDe25Model3LoaderEepromWords> eeprom{};
		std::map<std::uint32_t, std::uint32_t> bank_b;

		bool WaitFor(const std::function<bool()>& pred)
		{
			std::unique_lock<std::mutex> lock(mu);
			return cv.wait_for(lock, std::chrono::seconds(2), pred);
		}

		mister::Error Read32(std::uint32_t offset, std::uint32_t* value) override
		{
			std::lock_guard<std::mutex> lock(mu);
			switch (offset) {
			case FesDe25Model3LoaderBridgeIdOffset: *value = FesDe25Model3LoaderBridgeId; return {};
			case FesDe25Model3LoaderAddrOffset: *value = cursor; return {};
			case FesDe25Model3LoaderBridgeStatusOffset: *value = bridge_status; return {};
			case FesDe25Model3LoaderDataOffset:
			case FesDe25Model3LoaderDataNoincOffset:
				if (cursor & FesDe25Model3LoaderRegPageBit) {
					const std::uint32_t r = cursor & 0xFFu;
					if (r == FesDe25Model3LoaderIdOffset) *value = FesDe25Model3LoaderId;
					else if (r == FesDe25Model3LoaderStatusOffset) *value = status;
					else if (r == FesDe25Model3LoaderClearStatusOffset) *value = clear_status;
					else if (r == FesDe25Model3LoaderCfgOffset) *value = cfg;
					else if (r == FesDe25Model3LoaderInputSysP1Offset) *value = sys_p1;
					else if (r == FesDe25Model3LoaderInputSysB1Offset) *value = sys_b1;
					else if (r == FesDe25Model3LoaderInputAdcLoOffset) *value = adc_lo;
					else if (r == FesDe25Model3LoaderInputAdcHiOffset) *value = adc_hi;
					else if (r == FesDe25Model3LoaderEepDataOffset) *value = eeprom[eep_ctrl & 0x3Fu];
					else *value = 0;
				} else {
					auto it = bank_b.find(cursor);
					*value = (it == bank_b.end()) ? 0u : it->second;
					if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
				}
				return {};
			default: return {mister::ErrorCode::io_failed, "unexpected read"};
			}
		}

		mister::Error Write32(std::uint32_t offset, std::uint32_t value) override
		{
			{
				std::lock_guard<std::mutex> lock(mu);
				switch (offset) {
				case FesDe25Model3LoaderAddrOffset: cursor = value & 0x1FFFFFFCu; break;
				case FesDe25Model3LoaderDataOffset:
				case FesDe25Model3LoaderDataNoincOffset:
					if (cursor & FesDe25Model3LoaderRegPageBit) {
						const std::uint32_t r = cursor & 0xFFu;
						if (r == FesDe25Model3LoaderCmdOffset) {
							if (value == FesDe25Model3LoaderCmdClr) {
								eeprom.fill(0);
								clear_status = FesDe25Model3LoaderClearStatusDone;
							} else if (value == FesDe25Model3LoaderCmdRun) {
								status |= FesDe25Model3LoaderStatusRunning;
								bridge_status |= FesDe25Model3LoaderBridgeStatusRunning;
							} else if (value == FesDe25Model3LoaderCmdStop) {
								status &= ~FesDe25Model3LoaderStatusRunning;
								bridge_status &= ~FesDe25Model3LoaderBridgeStatusRunning;
							}
						} else if (r == FesDe25Model3LoaderCfgOffset) {
							cfg = value & FesDe25Model3LoaderCfgStep15;
						} else if (r == FesDe25Model3LoaderInputSysP1Offset) {
							sys_p1 = value;
						} else if (r == FesDe25Model3LoaderInputSysB1Offset) {
							sys_b1 = value;
						} else if (r == FesDe25Model3LoaderInputAdcLoOffset) {
							adc_lo = value;
						} else if (r == FesDe25Model3LoaderInputAdcHiOffset) {
							adc_hi = value;
						} else if (r == FesDe25Model3LoaderEepDataOffset) {
							eep_wdata = value & 0xFFFFu;
						} else if (r == FesDe25Model3LoaderEepCtrlOffset) {
							eep_ctrl = value;
							if (value & 0x80000000u) eeprom[value & 0x3Fu] = static_cast<std::uint16_t>(eep_wdata);
						}
					} else {
						bank_b[cursor] = value;
						if (offset == FesDe25Model3LoaderDataOffset) cursor += 4u;
					}
					break;
				default: return {mister::ErrorCode::io_failed, "unexpected write"};
				}
			}
			cv.notify_all();
			return {};
		}
	};

	TempDirectory package;
	const std::string rbf = ReadText("tests/fixtures/core-bundle-v2/payloads/fes-fixture.rbf");
	const auto rbf_hash = mister::native::Sha256Hex([&] {
		mister::native::Sha256 h; h.Update(rbf.data(), rbf.size()); return h.Final();
	}());
	std::string manifest =
		"format = 2\n\n[core]\nid = \"fes.model3\"\nname = \"Model 3\"\n"
		"description = \"Synthetic Model 3 test fixture; never deploy.\"\nversion = \"0.1.0\"\n\n"
		"[target]\nplatform = \"de25_nano\"\ndevice = \"A5EB013BB23BE4SCS\"\n"
		"programming_profile = \"de25-linux-computer-v1\"\n\n"
		"[payload]\nfile = \"core.rbf\"\nsize = " + std::to_string(rbf.size()) + "\nsha256 = \"" + rbf_hash + "\"\n\n"
		"[abi]\nid = \"fes.computer\"\nmajor = 1\nminor = 0\n\n";
	for (const char* id : {"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.gamepad.ports",
		"fes.audio.pcm-s16-stereo-48k", "fes.video.session-display", "fes.fabric.video.display-plane",
		"fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.fabric.de25-model3-loader"})
		manifest += "[[interfaces]]\nid = \"" + std::string(id) + "\"\nmajor = 1\nminor = 0\nrequired = true\n";
	manifest += "[[interfaces]]\nid = \"fes.fabric.de25-scanout\"\nmajor = 1\nminor = 3\nrequired = true\n";
	manifest += "[[interfaces]]\nid = \"fes.capture.de25-native\"\nmajor = 1\nminor = 0\nrequired = false\n";
	manifest += "\n[build]\nid = \"0123456789abcdeffedcba9876543210\"\nrepository = \"https://github.com/fes-system/fes-model3\"\n"
		"revision = \"a17e1f472e650d38057e29b4a4ec6232dbe7d8bd\"\nrecipe_sha256 = \"" + std::string(64, 'a') + "\"\n"
		"toolchain = \"Quartus\"\n";
	package.File("manifest.toml", manifest);
	package.File("core.rbf", rbf);
	OpenedCorePackage opened;
	assert(OpenCorePackage(package.path, "", &opened).ok());

	TempDirectory stream_dir;
	auto write_stream = [&](const std::string& name, std::uint32_t input_mode,
		std::uint32_t stepping, std::uint32_t init_sys_p1, std::uint32_t init_adc_lo) {
		std::vector<std::uint8_t> stream(FesDe25Model3LoaderStreamHeaderBytes + 16, 0);
		std::memcpy(stream.data(), "FESM3R1\0", 8);
		const auto put32 = [&](std::size_t off, std::uint32_t v) {
			stream[off] = v & 0xFFu; stream[off + 1] = (v >> 8) & 0xFFu;
			stream[off + 2] = (v >> 16) & 0xFFu; stream[off + 3] = (v >> 24) & 0xFFu;
		};
		put32(8, FesDe25Model3LoaderStreamVersion);
		put32(12, input_mode);
		put32(16, init_sys_p1); put32(20, 0x000000FFu); put32(24, init_adc_lo); put32(28, 0x80808080u);
		put32(32, 1u); put32(36, stepping); put32(64, 0x06200000u); put32(68, 16u);
		return stream_dir.File(name, std::string(stream.begin(), stream.end()));
	};

	std::vector<std::string> events;
	RecordingOpener opener(events);
	RecordingFpga fpga(events);
	fpga.boot_hps_ddr_layout = false;
	FixedClock clock(100);
	const std::uint32_t caps = FesComputerCapabilityVideoFixed720p60 |
		FesComputerCapabilityKeyboardHid | FesComputerCapabilityGamepadPorts |
		FesComputerCapabilityAudioPcmS16Stereo48k | FesComputerCapabilityMemoryHpsDdr |
		FesComputerCapabilityVideoSessionDisplay;
	mister_test::AtomicComputerBridge bridge(caps, opened.descriptor.build.id, {0, 0});
	bridge.display = [](unsigned op, unsigned index, unsigned) -> std::pair<unsigned, std::uint16_t> {
		if (op == FesApplicationOpcodeMenuInfo && index == FesApplicationMenuInfoStateIndex)
			return {0, static_cast<std::uint16_t>(FesApplicationMenuStateConfigured | FesApplicationMenuStateQuiesced)};
		return {0, 0};
	};
	De25ComputerMmio registers(bridge);
	FesGp gp(registers, clock, FesGpTransport::de25_computer);
	FesGpCoreDriver driver(gp);
	struct FakeMenuDisplay final : MenuDisplay {
		mister::Error ReadInfo(std::uint64_t, mister::MenuDisplayInfo* out) override
		{
			if (out) {
				*out = {};
				out->configured = true;
				out->enabled = false;
				out->quiesced = true;
				out->pixel_format = FesDisplayPlanePixelFormatPremultipliedRgba;
			}
			return {};
		}
		mister::Error Configure(std::uint64_t) override { return {}; }
		mister::Error Enable(std::uint64_t) override { return {}; }
		mister::Error Submit(std::uint8_t, std::uint32_t, std::uint64_t) override { return {}; }
		mister::Error Quiesce(std::uint64_t, const mister::CoreDescriptor*, mister::MenuDisplayInfo* out) override
		{ if (out) { *out = {}; out->quiesced = true; } return {}; }
		mister::Error RunBlit(std::uint32_t, std::uint32_t, std::uint8_t, std::uint64_t) override { return {}; }
		mister::Error ReadBlit(std::uint64_t, MenuBlitState* out) override { if (out) *out = {}; return {}; }
	} display;
	struct FakeMenuMemory final : MenuMemory {
		mister::Error BindSession(const mister::CoreDescriptor&, std::uint64_t) override { return {}; }
		mister::Error Activate(bool, bool) override { return {}; }
		mister::Error Revoke() override { return {}; }
		mister::Error StopExposure(std::uint64_t) override { return {}; }
		mister::Error Share(int*) const override { return {mister::ErrorCode::unsupported_interface, "unused"}; }
		mister::Error Clean(std::uint8_t, const std::vector<mister::MenuRect>&) const override { return {}; }
		mister::Error CleanBlit(std::uint32_t, std::uint32_t, const std::vector<mister::MenuSpan>&) const override { return {}; }
	} memory;
	RecordingVideo idle_video(events);
	LedgerLog log(events);
	UnitDe25CoreVideo video;
	mister_test::FakeInputDevice device;
	RetainingNativeInput input(device, clock);
	TempDirectory splash;
	const auto idle = splash.File("idle.rbf", "idle");
	const InputDeviceIdentity identity = {"FogCast Virtual Gamepad", 0x0006, 0x0000, 0x0001, 0x0001};

	WindowOwner owner(events, opened.descriptor.build.id);
	De25HpsWindow window(owner);
	VehicleModel3Bridge m3_bridge;
	De25Model3Loader m3_loader(m3_bridge, clock);

	NativeHardware hardware(opener, fpga, idle_video, video, input, identity, clock, log,
		idle, {30000, 10000, 10000, 10000}, &driver, {"/tmp"},
		SplashIdle(), &display, &memory, nullptr, NativePlatform::de25_nano);
	hardware.SetHpsWindow(&window);
	hardware.SetModel3Loader(&m3_loader);

	auto launch = [&](const std::string& path, std::uint64_t gen) {
		std::unique_ptr<mister::AdmittedCorePackage> admitted;
		assert(hardware.AdmitCorePackage(package.path, opened.package_id, &admitted).ok());
		assert(hardware.PrepareModel3(admitted.get(), {path, "", ""}).ok());
		assert(hardware.LoadCore(std::move(admitted), gen).error.ok());
		assert(m3_loader.active());
	};

	// 1. VehicleShift4: analog stick delivers partial steering/throttle/brake without shifting gears.
	const std::string shift4_path = write_stream(
		"scud.fesm3", FesDe25Model3LoaderInputModeVehicleShift4,
		FesDe25Model3LoaderStepping15, 0xFFFFAFFFu, 0x00000080u);
	launch(shift4_path, 1);
	device.Push({InputControl::horizontal, -16384});
	device.Push({InputControl::vertical, -20480});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return (m3_bridge.adc_lo & 0xFFu) == 64u &&
			((m3_bridge.adc_lo >> 8) & 0xFFu) == 160u &&
			((m3_bridge.adc_lo >> 16) & 0xFFu) == 0u;
	}));
	{
		std::lock_guard<std::mutex> lock(m3_bridge.mu);
		assert(((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0xAFu);
	}
	device.Push({InputControl::vertical, 20480});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return ((m3_bridge.adc_lo >> 8) & 0xFFu) == 0u &&
			((m3_bridge.adc_lo >> 16) & 0xFFu) == 160u;
	}));
	{
		std::lock_guard<std::mutex> lock(m3_bridge.mu);
		assert(((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0xAFu);
	}
	device.Push({InputControl::r, 1});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return ((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0x9Fu;
	}));

	// 2. VehicleShiftUpDown: analog stick delivers partial steering/throttle/brake without shifting.
	const std::string shiftud_path = write_stream(
		"lemans24.fesm3", FesDe25Model3LoaderInputModeVehicleShiftUpDown,
		FesDe25Model3LoaderStepping15, 0xFFFFFFFFu, 0x00000080u);
	launch(shiftud_path, 2);
	device.Push({InputControl::horizontal, 16384});
	device.Push({InputControl::vertical, -20480});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return (m3_bridge.adc_lo & 0xFFu) == 192u &&
			((m3_bridge.adc_lo >> 8) & 0xFFu) == 160u &&
			((m3_bridge.adc_lo >> 16) & 0xFFu) == 0u;
	}));
	{
		std::lock_guard<std::mutex> lock(m3_bridge.mu);
		assert(((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0xFFu);
	}
	device.Push({InputControl::l, 1});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return ((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0x9Fu;
	}));

	// 3. AnalogGun: analog stick delivers P1 X/Y without triggering digital fighter bits.
	const std::string gun_path = write_stream(
		"lostwsga.fesm3", FesDe25Model3LoaderInputModeAnalogGun,
		FesDe25Model3LoaderStepping15, 0xFFFFFFFFu, 0x80808080u);
	launch(gun_path, 3);
	device.Push({InputControl::horizontal, -16384});
	device.Push({InputControl::vertical, 16384});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return (m3_bridge.adc_lo & 0xFFu) == 64u &&
			((m3_bridge.adc_lo >> 8) & 0xFFu) == 192u &&
			((m3_bridge.adc_lo >> 16) & 0xFFu) == 0x80u &&
			((m3_bridge.adc_lo >> 24) & 0xFFu) == 0x80u;
	}));
	device.Push({InputControl::a, 1});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return ((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0xFEu;
	}));

	// 4. VF3 (digital fighter): analog_stick stays false and stick deflection maps to D-pad Up+Left.
	const std::string vf3_path = write_stream(
		"vf3.fesm3", FesDe25Model3LoaderInputModeVf3,
		0u, 0xFFFFFFFFu, 0x80808080u);
	launch(vf3_path, 4);
	device.Push({InputControl::horizontal, -20480});
	device.Push({InputControl::vertical, -20480});
	device.Push({InputControl::synchronize, 0});
	assert(m3_bridge.WaitFor([&] {
		return ((m3_bridge.sys_p1 >> 8) & 0xFFu) == 0x5Fu;
	}));

	assert(hardware.Shutdown().code == mister::ErrorCode::busy);
}

int main(int argc,char** argv)
{
 if(argc==2&&std::strcmp(argv[1],"--nds")==0) { TestNdsSession(); puts("PASS DS session replacement and save");return 0; }
 if(argc==2&&std::strcmp(argv[1],"--dreamcast-input")==0) {
  TestDreamcastControllerWord();return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--zx81-capture-diagnostics")==0) {
  TestZx81CaptureDestinationDiagnostics();return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--menu-interface-records")==0) {
  TestMenuInterfaceRecordsMatchMenuAdmission();return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--configuration-timeout-fault")==0) {
  TestDe25StandardComputerUsesSharedDriverAndAllocatedSession(StaticTrial::ordinary,true,true);return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--configuration-timeout")==0) {
  TestDe25StandardComputerUsesSharedDriverAndAllocatedSession(StaticTrial::ordinary,true);return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--firmware-upload")==0) {
  TestDe25FirmwareMachines();
  puts("native_hardware_test: DE25 Spectrum and Atari ST firmware upload cases passed");return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--static-dispatch")==0) {
  TestStaticDispatch();
  puts(mister::native::De25StaticEnabled()?"static dispatch: enabled cases passed":"static dispatch: default refusal passed");return 0;
 }
 if(argc==2&&std::strcmp(argv[1],"--session-display")==0) {
  TestDe25StandardComputerUsesSharedDriverAndAllocatedSession();
  puts("native_hardware_test: allocated MENU lifecycle");fflush(stdout);
  TestDe25AllocatedMenuLaunchStopAndPinnedPeer();
  TestDe25AllocatedMenuLaunchStopAndPinnedPeer(true);
  puts("native_hardware_test: retained session display");fflush(stdout);
  TestSessionDisplayPreservesMachineOnCloseAndPlaneFailure();
  puts("native_hardware_test: fresh-slot session display");fflush(stdout);
  TestSessionDisplayPreservesMachineOnCloseAndPlaneFailure(true);
  TestSessionDisplayRejectsPlaneWithoutBlend();
  puts("native_hardware_test: session-display cases passed");return 0;
 }
 assert(argc==1);
 TestDreamcastControllerWord();
 TestZx81CaptureDestinationDiagnostics();
 TestSessionDisplayIsRecognizedForTheMisterShell();
 TestMisterShellContractTakesTheFilePair();
 TestDe25MisterShellPortOffersItsFileStream();
 TestStaticDispatch();
 TestDe25FirmwareMachines();
 TestDe25Pc386PagedAtaAndFloppyLifecycle();
 TestDe25Pc386PagedAtaAndFloppyLifecycle(true);
 TestDe25Pc386PagedAtaAndFloppyLifecycle(true,true);
 TestDe25SaveMemory();
 TestDe25StandardComputerUsesSharedDriverAndAllocatedSession();
 TestDe25AllocatedMenuLaunchStopAndPinnedPeer();
 TestDe25AllocatedMenuLaunchStopAndPinnedPeer(true);
 {Fixture de10;assert(de10.hardware.Shutdown().ok()&&de10.fpga.release_calls==0);}
 TestDe25SelectedPlatformLifecycle();
	TestZx81ComputerDisplayPackageAdmittedWhenAdvertised();
	TestFirmwareLinkedVideoPartsLoad();
 TestSessionDisplayPreservesMachineOnCloseAndPlaneFailure();
 TestSessionDisplayPreservesMachineOnCloseAndPlaneFailure(true);
 TestSessionDisplayRejectsPlaneWithoutBlend();
 TestApplicationSessionDisplayReleasesControllers();
 TestApplicationSessionDisplayMutesSingleGamepad();
 TestApplicationSessionDisplaySuppressesOppositeDirections();
 TestMenuInterfaceRecordsMatchMenuAdmission();
 TestNativeMenuActivationAndCompletion();
	TestDe25MenuDevelopmentCoreLoad();
 TestNativeMenuBlitterPresent(0);
 TestNativeMenuBlitterPresent(1);
 TestMenuUnderflowPolicyReactivatesThenSplashes();
 TestIdleDisplayHealthDetectsLostScanoutWithinBudget();
 TestIdleDisplayHealthPublishesWhenItStopsRecovering();
 TestIdleDisplayHealthPublishesTheCommittedFrameVerdict();
 TestIdleDisplayHealthVerdictFollowsTheSequenceNotTheLossReason();
 TestIdleDisplayHealthLogsTheFirstUnreadableSample();
	TestComputerLiveMediaLifecycleThroughRuntime();
	TestPcxtFloppyLifecycleThroughRuntime();
	TestPcxtDosPackageInspectionAcceptsRuntimeFloppyContract();
	TestZx81CleanMachineStopsWithoutFreeze();
	TestInitialSTDiskBeforeExecution();
    TestInitialSTDiskBeforeExecution(409600);
    TestInitialSTDiskBeforeExecution(839680);
    TestInitialSTRawTracks(true);
    TestInitialSTRawTracks(false);
	TestInitialSTDiskAmbiguousReleaseSavesOrRetainsOwner();
	TestDiskBindingRetiresAfterProgramming();
	TestWritableLibraryDiskCaptureRestoreAndFailedSave();
    TestGeometryDiskBaseAdmissionAndRestoredLength();
	TestWritableDiskInputFaultSavesBeforeIdleOrRetainsRAM();
	TestComputerSlotCompositionActivatesLinkedPayload();
	TestFormat4TwoSourceAdmissionBeforeMutation();
	TestFormat3InspectionAndLoadGateBeforeMutation();
	TestApplicationVideoOnlyLifecycleNeedsNoInput();
	TestSimpleComputerAudioIsEnabledOnlyAfterIdentity();
	TestComputerControlsDispatchThroughSelectedCoreDriver();
	TestComputerSnapshotInterfacesBecomeActiveThroughRuntime();
	TestHpsDdrPortsReleaseAfterIdentityBeforeExecution();
	TestHpsDdrReleaseFailureRecoversBeforeExecution();
	TestDe25WindowIsGrantedPerSession();
	TestHpsDdrNeedsTheBootLayout();
	TestNativeStreamSnapshotSizeCleanupAndObservedCapabilities();
	TestProductionFactoryForwardsCoreDataWithoutHardwareMutation();
	TestProductionFactoryForwardsProgrammedBitstreamWithoutHardwareMutation();
	TestPc286AtaDiskLaunchSaveAndRestore();
	TestPc386AtaDiskLaunchSaveAndRestore();
	TestPc386FloppySwapSaveAndResume();
	TestPc386FloppySwapSaveAndResume(true);
	TestPc386FloppyLaunch();
	TestPc386CdLaunchAndLiveSwap();
	TestPc386MidiLaunch();
	TestPc386WindowFaultRefusesTheDiskSave();
	TestDe25WindowOpensAfterTheSessionDisplayBinds();
	TestPc386DiskFaultSaveRealignsMailbox();
	TestPongInputFaultDoesNotCapture();
	TestPc386LibraryRecordAndWallClock();
	TestPcxtLibraryRecordAndSettings();
	TestMachineModelLibraryRecordAndSettings();
	TestPersistentReplacementRefreshAndSaveFailureResume();
	TestPersistenceUnsafeResumeRetainsRecoveryOwnership();
	TestPersistenceContractAdmissionAndVolatileIsolation();
	TestFesGpPackageUsesSelectedDriverAndReturnsToMenuThroughThatDriver();
	TestProductionFesInputDisconnectAndGenerationRetirement();
	TestOnlyVerifiedFesGpMismatchIsQuiescedDuringIdleRecovery();
	TestUnknownAndContainedFabricReceiveNoMisterQuiesceWords();
	TestDriverIdentifyStartAndQuiesceFailuresHaveOneRecoveryDecision();
	TestPackageReplacementQuiesceFailureRespectsMutationBoundary();
	TestMutatingProgramFailureForgetsOutgoingDriverBeforeRecovery();
	TestDriverFaultCallbackRejectsOldPackageGeneration();
	TestIdleRequiresVideo();
	TestMenuRevocationFailureBlocksIdleAndReplacement();
	TestSplashIdleProgramsWithoutProbeOrFramebuffer();
	TestIdlePreflightFailureCallsNeitherFpgaNorVideo();
	TestIdleFpgaFailureAfterQuiesceReportsHardwareMutation();
	TestIdleVideoFailureIsAttemptedIoFailureWithoutCleanup();
	TestUnavailableHardwareRemainsFailureOnly();
	TestMisterCartridgeCapabilitiesAreSorted();
	TestInspectionReportsActualDriverCompatibilityWithoutMutation();
	TestCompositionProgramsRetainedLinkedArtifactAndRechecksBeforeMutation();
	TestActivationRechecksRetainedPayloadIdentityBeforeMutation();
	TestC64DiskAndTapeLifecycle();
	TestLiveComputerStatusResponsesMatchRuntime();
	TestPersistentShellDriverAttachDetachAndFloppyIO();
	TestPersistentShellReportsMediaStreamCapability();
	TestPersistentShellCaptureSessionDisplayAndCapabilities();
	TestDe25MenuOutlastsRepeatedTransientUnderflows();
	TestDe25IdleDisplayHealthRecoversFaultedAllocation();
	TestDe25ShareFailureClearsUnreadyMenuAvailability();
	TestDe25QuiesceFailureAfterMenuRevokeRecoversIdleMenu();
	TestNdsSession();
	TestModel3PersistenceRetryAndReloadRefresh();
	TestModel3VehicleAnalogInputDelivery();
	puts("native_hardware_test: passed");
	return 0;
}
