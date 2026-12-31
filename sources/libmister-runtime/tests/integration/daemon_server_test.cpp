// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "capture_diagnostic.hpp"
#include "daemon/controller.hpp"
#include "daemon/menu_frame_transport.hpp"
#include "daemon/server.hpp"
#include "daemon/signal_shutdown.hpp"
#include "fake_hardware.hpp"
#include "linux/stderr_log.hpp"

#include <assert.h>
#include <errno.h>
#include <dirent.h>
#include <fcntl.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/socket.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <spawn.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstring>
#include <mutex>
#include <string>
#include <thread>
#include <utility>
#include <vector>

extern char** environ;

namespace {

const char kStatus[] = "{\"protocol\":2,\"operation\":\"status\"}";
const char kStop[] = "{\"protocol\":2,\"operation\":\"stop\"}";
const char kDevelopment[] =
	"{\"protocol\":2,\"operation\":\"load_development_rbf\","
	"\"rbf\":\"/tmp/fogcast-development/core.rbf\","
	"\"programming_profile\":\"development-contained-v1\"}";
const char kLoad[] =
	"{\"protocol\":2,\"operation\":\"load_core\","
	"\"package_path\":\"/tmp/fogcast-development/core-packages/test\","
	"\"package_id\":\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"}";
const char kPackageId[] =
	"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";

struct TempDirectory {
	TempDirectory()
	{
		char pattern[] = "/tmp/libmister-daemon.XXXXXX";
		char* created = mkdtemp(pattern);
		assert(created != nullptr);
		path = created;
	}
	~TempDirectory() { assert(rmdir(path.c_str()) == 0); }
	std::string Entry(const char* name) const { return path + "/" + name; }
	std::string path;
};

class TestLog final : public mister::LogSink {
public:
	void Write(const mister::LogRecord& record) override
	{
		{
			std::lock_guard<std::mutex> lock(mutex_);
			records_.push_back(record);
		}
		condition_.notify_all();
	}

	std::vector<mister::LogRecord> Records() const
	{
		std::lock_guard<std::mutex> lock(mutex_);
		return records_;
	}

	void Clear()
	{
		std::lock_guard<std::mutex> lock(mutex_);
		records_.clear();
	}

	bool WaitFor(const std::string& operation, const std::string& phase)
	{
		std::unique_lock<std::mutex> lock(mutex_);
		return condition_.wait_for(lock, std::chrono::seconds(2), [&]() {
			for (const auto& record : records_) {
				if (record.operation == operation && record.phase == phase) return true;
			}
			return false;
		});
	}

private:
	mutable std::mutex mutex_;
	std::condition_variable condition_;
	std::vector<mister::LogRecord> records_;
};

// Controller::Handle hands deferred work back to whoever called it. Tests
// that only read the reply still have to take it, which is what keeps the
// server from quietly dropping the idle display's pacing.
std::string HandleRequest(mister::daemon::Controller& controller, const std::string& line)
{
	mister::daemon::Controller::Deferred deferred = mister::daemon::Controller::Deferred::none;
	return controller.Handle(line, deferred);
}

struct Fixture {
	Fixture() : hardware(), log(), runtime(hardware, log) {}
	void Start() { assert(runtime.Start().ok()); }
	mister_test::FakeHardware hardware;
	TestLog log;
	mister::Runtime runtime;
};

class RunningServer {
public:
	RunningServer(mister::Runtime& runtime, const std::string& path,
		std::string version = "test-version")
		: controller_(runtime, std::move(version)), server_(path, controller_),
		  result_(), finished_(false), thread_([this]() {
			  result_ = server_.Serve();
			  finished_.store(true);
		  }) {}
	~RunningServer()
	{
		server_.RequestStop();
		if (thread_.joinable()) thread_.join();
	}
	void RequestStop() { server_.RequestStop(); }
	void Join()
	{
		assert(thread_.joinable());
		thread_.join();
	}
	bool finished() const { return finished_.load(); }
	const mister::Error& result() const { return result_; }

private:
	mister::daemon::Controller controller_;
	mister::daemon::Server server_;
	mister::Error result_;
	std::atomic<bool> finished_;
	std::thread thread_;
};

sockaddr_un Address(const std::string& path)
{
	assert(path.size() < sizeof(sockaddr_un::sun_path));
	sockaddr_un address;
	std::memset(&address, 0, sizeof(address));
	address.sun_family = AF_UNIX;
	std::memcpy(address.sun_path, path.c_str(), path.size() + 1);
	return address;
}

int Connect(const std::string& path)
{
	const int descriptor = socket(AF_UNIX, SOCK_STREAM, 0);
	assert(descriptor >= 0);
	const sockaddr_un address = Address(path);
	assert(connect(descriptor, reinterpret_cast<const sockaddr*>(&address),
		sizeof(address)) == 0);
	return descriptor;
}

void SendAll(int descriptor, const std::string& bytes)
{
	std::size_t sent = 0;
	while (sent < bytes.size()) {
		const ssize_t count = send(descriptor, bytes.data() + sent,
			bytes.size() - sent, MSG_NOSIGNAL);
		if (count < 0 && errno == EINTR) continue;
		assert(count > 0);
		sent += static_cast<std::size_t>(count);
	}
}

std::string ReadToEof(int descriptor)
{
	std::string bytes;
	char buffer[4096];
	while (true) {
		const ssize_t count = recv(descriptor, buffer, sizeof(buffer), 0);
		if (count < 0 && errno == EINTR) continue;
		assert(count >= 0);
		if (count == 0) break;
		bytes.append(buffer, static_cast<std::size_t>(count));
	}
	return bytes;
}

// A commit reply can precede connection teardown. Bound the wait for the
// peer's close by the same deadline as the frame exchange.
bool WaitForEof(int descriptor, std::chrono::steady_clock::time_point deadline)
{
	for (;;) {
		const auto remaining = std::chrono::duration_cast<std::chrono::milliseconds>(
			deadline - std::chrono::steady_clock::now()).count();
		if (remaining <= 0) return false;
		pollfd state{descriptor, POLLIN, 0};
		const int ready = poll(&state, 1, static_cast<int>(remaining));
		if (ready < 0 && errno == EINTR) continue;
		if (ready <= 0) return false;
		char byte;
		const auto count = recv(descriptor, &byte, 1, MSG_DONTWAIT);
		if (count < 0 && (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK)) continue;
		return count == 0;
	}
}

void TestWaitForEofDeadline()
{
	int sockets[2];
	assert(socketpair(AF_UNIX, SOCK_STREAM, 0, sockets) == 0);
	assert(!WaitForEof(sockets[0], std::chrono::steady_clock::now() + std::chrono::milliseconds(20)));
	assert(close(sockets[1]) == 0);
	assert(WaitForEof(sockets[0], std::chrono::steady_clock::now() + std::chrono::seconds(1)));
	assert(close(sockets[0]) == 0);
}

std::string ReadRejectedFrameResponse(int descriptor)
{
	std::string bytes;
	char buffer[4096];
	while (true) {
		const ssize_t count = recv(descriptor, buffer, sizeof(buffer), 0);
		if (count < 0 && errno == EINTR) continue;
		if (count < 0 && errno == ECONNRESET && !bytes.empty()) break;
		assert(count >= 0);
		if (count == 0) break;
		bytes.append(buffer, static_cast<std::size_t>(count));
	}
	return bytes;
}

std::string ReadFileToEof(int descriptor)
{
	std::string bytes;
	char buffer[4096];
	while (true) {
		const ssize_t count = read(descriptor, buffer, sizeof(buffer));
		if (count < 0 && errno == EINTR) continue;
		assert(count >= 0);
		if (count == 0) break;
		bytes.append(buffer, static_cast<std::size_t>(count));
	}
	return bytes;
}

std::string Exchange(const std::string& path, const std::string& request)
{
	const int descriptor = Connect(path);
	SendAll(descriptor, request + "\n");
	assert(shutdown(descriptor, SHUT_WR) == 0);
	const std::string response = ReadToEof(descriptor);
	assert(close(descriptor) == 0);
	return response;
}

void Contains(const std::string& text, const std::string& expected)
{
	assert(text.find(expected) != std::string::npos);
}

std::size_t Count(const std::string& text, char value)
{
	std::size_t count = 0;
	for (char character : text) count += character == value ? 1 : 0;
	return count;
}

void CreateFile(const std::string& path)
{
	const int descriptor = open(path.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
	assert(descriptor >= 0);
	assert(close(descriptor) == 0);
}

void CreateStaleSocket(const std::string& path)
{
	const int descriptor = socket(AF_UNIX, SOCK_STREAM, 0);
	assert(descriptor >= 0);
	const sockaddr_un address = Address(path);
	assert(bind(descriptor, reinterpret_cast<const sockaddr*>(&address),
		sizeof(address)) == 0);
	assert(close(descriptor) == 0);
}

int CreateListener(const std::string& path, int backlog)
{
	const int descriptor = socket(AF_UNIX, SOCK_STREAM, 0);
	assert(descriptor >= 0);
	const sockaddr_un address = Address(path);
	assert(bind(descriptor, reinterpret_cast<const sockaddr*>(&address),
		sizeof(address)) == 0);
	assert(listen(descriptor, backlog) == 0);
	return descriptor;
}

std::vector<int> FillListenerBacklog(const std::string& path)
{
	std::vector<int> clients;
	for (int attempt = 0; attempt < 32; ++attempt) {
		const int descriptor = socket(AF_UNIX, SOCK_STREAM, 0);
		assert(descriptor >= 0);
		const int flags = fcntl(descriptor, F_GETFL, 0);
		assert(flags >= 0);
		assert(fcntl(descriptor, F_SETFL, flags | O_NONBLOCK) == 0);
		const sockaddr_un address = Address(path);
		if (connect(descriptor, reinterpret_cast<const sockaddr*>(&address),
			sizeof(address)) == 0) {
			clients.push_back(descriptor);
			continue;
		}
		const int error = errno;
		assert(close(descriptor) == 0);
		assert(error == EAGAIN || error == EINPROGRESS);
		return clients;
	}
	return clients;
}

std::vector<mister::LogRecord> OperationRecords(
	const std::vector<mister::LogRecord>& records, const std::string& operation)
{
	std::vector<mister::LogRecord> selected;
	for (const auto& record : records) {
		if (record.operation == operation) selected.push_back(record);
	}
	return selected;
}

void AssertSameRecords(const std::vector<mister::LogRecord>& left,
	const std::vector<mister::LogRecord>& right)
{
	assert(left.size() == right.size());
	for (std::size_t index = 0; index < left.size(); ++index) {
		assert(left[index].operation == right[index].operation);
		assert(left[index].phase == right[index].phase);
		assert(left[index].system == right[index].system);
		assert(left[index].core == right[index].core);
		assert(left[index].error.code == right[index].error.code);
		assert(left[index].error.message == right[index].error.message);
	}
}

void AssertBoundedFallback(const std::string& response)
{
	assert(response.size() <= 65536);
	assert(!response.empty() && response.back() == '\n');
	assert(Count(response, '\n') == 1);
	Contains(response, "\"ok\":false");
	Contains(response, "\"state\":\"idle\"");
	Contains(response, "\"execution\":\"none\"");
	Contains(response, "\"system\":null");
	Contains(response, "\"core\":null");
	Contains(response, "\"code\":\"io_failed\"");
	Contains(response, "\"message\":\"response exceeds 65536 bytes\"");
	Contains(response, "\"version\":\"-\"");
}

std::string CaptureStderr(const mister::LogRecord& record)
{
	int descriptors[2];
	assert(pipe(descriptors) == 0);
	const int saved = dup(STDERR_FILENO);
	assert(saved >= 0);
	assert(fflush(stderr) == 0);
	assert(dup2(descriptors[1], STDERR_FILENO) == STDERR_FILENO);
	assert(close(descriptors[1]) == 0);
	{
		mister::StderrLogSink sink;
		sink.Write(record);
	}
	assert(fflush(stderr) == 0);
	assert(dup2(saved, STDERR_FILENO) == STDERR_FILENO);
	assert(close(saved) == 0);
	const std::string captured = ReadFileToEof(descriptors[0]);
	assert(close(descriptors[0]) == 0);
	return captured;
}

void TestStartupStatusReturnsIdle()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		const std::string response = Exchange(temporary.Entry("runtime.sock"), kStatus);
		Contains(response, "\"ok\":true");
		Contains(response, "\"state\":\"idle\"");
		Contains(response, "\"execution\":\"none\"");
		Contains(response, "\"version\":\"test-version\"");
	}
}

void TestOneRequestGetsOneNewlineResponseAndEof()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		const std::string response = Exchange(temporary.Entry("runtime.sock"), kStatus);
		assert(!response.empty() && response.back() == '\n');
		assert(Count(response, '\n') == 1);
	}
}

void TestSecondRequestOnAConnectionIsNeverProcessed()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		const int descriptor = Connect(temporary.Entry("runtime.sock"));
		SendAll(descriptor, std::string(kDevelopment) + "\n" + kStop + "\n");
		assert(shutdown(descriptor, SHUT_WR) == 0);
		const std::string response = ReadRejectedFrameResponse(descriptor);
		assert(close(descriptor) == 0);
		assert(Count(response, '\n') == 1);
		Contains(response,"\"ok\":false");
		assert(fixture.hardware.development_calls == 0);
		assert(fixture.hardware.idle_calls == 1);
	}
}

void TestIncompleteAndOversizedRequestsAreInvalidThenClose()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		int descriptor = Connect(temporary.Entry("runtime.sock"));
		SendAll(descriptor, "{\"protocol\":2");
		assert(shutdown(descriptor, SHUT_WR) == 0);
		std::string response = ReadToEof(descriptor);
		assert(close(descriptor) == 0);
		Contains(response, "\"ok\":false");
		Contains(response, "\"code\":\"invalid_request\"");
		assert(Count(response, '\n') == 1);

		descriptor = Connect(temporary.Entry("runtime.sock"));
		const std::string maximum_wire_request = std::string(65535, 'x') + "\n";
		assert(maximum_wire_request.size() == 65536);
		SendAll(descriptor, maximum_wire_request);
		assert(shutdown(descriptor, SHUT_WR) == 0);
		response = ReadRejectedFrameResponse(descriptor);
		assert(close(descriptor) == 0);
		Contains(response, "\"ok\":false");
		Contains(response, "\"code\":\"invalid_request\"");
		assert(response.find("frame_too_large") == std::string::npos);
		assert(Count(response, '\n') == 1);

		descriptor = Connect(temporary.Entry("runtime.sock"));
		const std::string oversized_wire_request = std::string(65536, 'x') + "\n";
		assert(oversized_wire_request.size() == 65537);
		SendAll(descriptor, oversized_wire_request);
		assert(shutdown(descriptor, SHUT_WR) == 0);
		response = ReadRejectedFrameResponse(descriptor);
		assert(close(descriptor) == 0);
		Contains(response, "\"ok\":false");
		Contains(response, "\"code\":\"invalid_request\"");
		Contains(response, "frame_too_large");
		assert(Count(response, '\n') == 1);

		response = Exchange(temporary.Entry("runtime.sock"), kStatus);
		Contains(response, "\"ok\":true");
		Contains(response, "\"error\":null");
	}
}

#if defined(__linux__)
void TestSst1StageChecksDescriptors()
{
	TempDirectory tmp;
	Fixture f;
	f.Start();
	f.hardware.core_info.declared_core = f.hardware.core_info.descriptor.core.id = "fes.voodoo";
	const std::string id(64, 'a');
	assert(f.runtime.LoadCore("/package", id).ok());
	const auto observed = f.runtime.status();
	const auto path = tmp.Entry("runtime.sock");
	RunningServer server(f.runtime, path);
	const auto stage = R"({"protocol":2,"operation":"sst1_stage","runtime_instance":")" +
		observed.runtime_instance + R"(","package_id":")" + id + R"(","expected_generation":)" +
		std::to_string(observed.generation) + "}";
	Contains(Exchange(path, stage), "SST-1 needs two descriptors");
	const int file = memfd_create("test-cmd", MFD_ALLOW_SEALING | MFD_CLOEXEC);
	assert(file >= 0 && !ftruncate(file, 8));
	const int writer = open(tmp.Entry("writer").c_str(), O_CREAT | O_RDWR, 0600);
	assert(writer >= 0);
	auto request = [&](std::string line, unsigned count) {
		const int client = Connect(path);
		line += "\n";
		iovec data{&line[0], line.size()};
		int fds[] = {writer, file};
		alignas(cmsghdr) char control[CMSG_SPACE(sizeof(fds))] {};
		msghdr message {};
		message.msg_iov = &data;
		message.msg_iovlen = 1;
		message.msg_control = control;
		message.msg_controllen = CMSG_SPACE(count * sizeof(int));
		auto* header = CMSG_FIRSTHDR(&message);
		header->cmsg_level = SOL_SOCKET;
		header->cmsg_type = SCM_RIGHTS;
		header->cmsg_len = CMSG_LEN(count * sizeof(int));
		memcpy(CMSG_DATA(header), fds, count * sizeof(int));
		assert(sendmsg(client, &message, 0) == static_cast<ssize_t>(line.size()));
		assert(!shutdown(client, SHUT_WR));
		const auto result = ReadToEof(client);
		close(client);
		return result;
	};
	Contains(request(kStatus, 2), "unexpected request descriptors");
	Contains(request(stage, 1), "unexpected request descriptors");
	Contains(request(stage, 2), "invalid sealed SST-1 commands");
	assert(!fcntl(file, F_ADD_SEALS, F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK));
	Contains(request(stage, 2), "no matching SST-1 DMA session");
	assert(f.hardware.commands.empty());
	close(file);
	close(writer);
	assert(!unlink(tmp.Entry("writer").c_str()));
}

void TestSst1StatusKeepsProtocolShape()
{
	Fixture f;
	f.Start();
	mister::daemon::Controller controller(f.runtime, "test-version");
	const char lease[] = R"({"protocol":2,"operation":"sst1_status"})";
	Contains(HandleRequest(controller, lease), "\"ok\":false");
	f.hardware.core_info.declared_core = f.hardware.core_info.descriptor.core.id = "fes.voodoo";
	assert(f.runtime.LoadCore("/package", std::string(64, 'a')).ok());
	const auto admission = HandleRequest(controller, lease);
	Contains(admission, "\"ok\":true");
	assert(admission == HandleRequest(controller, kStatus));
	assert(admission.find("sst1_lease") == std::string::npos);
	assert(f.runtime.Stop().ok());
	Contains(HandleRequest(controller, lease), "\"ok\":false");
}
#endif

void TestIdleStopAcknowledgesSaveAdmissionFailure()
{
	Fixture fixture;
	fixture.Start();
	fixture.hardware.core_result = {{mister::ErrorCode::save_failed, "wrong save size"}, false, ""};
	mister::daemon::Controller controller(fixture.runtime, "save-test");
	const auto rejected = HandleRequest(controller, kLoad);
	Contains(rejected, "\"ok\":false");
	Contains(rejected, "\"state\":\"idle\"");
	Contains(rejected, "\"code\":\"save_failed\"");
	const auto acknowledged = HandleRequest(controller, kStop);
	Contains(acknowledged, "\"ok\":true");
	Contains(acknowledged, "\"state\":\"idle\"");
	Contains(acknowledged, "\"error\":null");
	assert(fixture.hardware.idle_calls == 1 && fixture.hardware.flush_calls == 0);
}

void TestPersistenceMutationsEmitFifoCompletionOnRejection()
{
	mister_test::CaptureDiagnostic capture;
	mister::DiagnosticInstall install(&capture);
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	const std::string fields = std::string(
		",\"package_path\":\"/packages/custom\",\"package_id\":\"") +
		kPackageId + "\",\"data_root\":\"/data\"";
	for (const std::string operation : {"load_library_core", "update_core_settings"}) {
		const std::string settings = operation == "update_core_settings" ?
			",\"expected_revision\":\"absent\",\"paddle_speed\":1" : "";
		Contains(HandleRequest(controller, "{\"protocol\":2,\"operation\":\"" + operation +
			"\"" + fields + settings + "}"), "\"ok\":false");
	}
	Contains(HandleRequest(controller, "{\"protocol\":2,\"operation\":\"inspect_core_data\"" +
		fields + "}"), "\"ok\":false");
	assert(capture.Count("fifo.consume") == 2);
	bool load = false, update = false;
	for (const auto& event : capture.events()) {
		if (event.kind != "fifo.consume") continue;
		assert(mister_test::HasBool(event, "ok", false));
		load |= mister_test::HasString(event, "operation", "load_library_core");
		update |= mister_test::HasString(event, "operation", "update_core_settings");
	}
	assert(load && update);
	assert(fixture.runtime.status().state == mister::State::idle);
}

void TestMutationRequestsEmitFifoConsumeAndOptionalDump()
{
	mister_test::CaptureDiagnostic capture;
	mister::DiagnosticInstall install(&capture);
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	Contains(HandleRequest(controller, kDevelopment), "\"state\":\"running_development\"");
	Contains(HandleRequest(controller,
		std::string("{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"/packages/custom\",\"package_id\":\"") +
		kPackageId + "\"}"),
		"\"ok\":true");
	Contains(HandleRequest(controller, kStop), "\"state\":\"idle\"");
	assert(capture.Count("fifo.consume") >= 3);
	bool launch = false, load_core = false, stop = false;
	for (const auto& event : capture.events()) {
		if (event.kind != "fifo.consume") continue;
		if (mister_test::HasString(event, "operation", "load_development_rbf") &&
			mister_test::HasBool(event, "ok", true))
			launch = true;
		if (mister_test::HasString(event, "operation", "load_core") &&
			mister_test::HasBool(event, "ok", true))
			load_core = true;
		if (mister_test::HasString(event, "operation", "stop") &&
			mister_test::HasBool(event, "ok", true))
			stop = true;
	}
	assert(launch && load_core && stop);

	TempDirectory temporary;
	const std::string dump = temporary.Entry("events.json");
	mister::DiagnosticRing ring;
	mister::DiagnosticFileSink file(ring, dump);
	mister::InstallDiagnosticSink(&file);
	mister::EmitFifoConsume("load_core", true);
	const int descriptor = open(dump.c_str(), O_RDONLY | O_CLOEXEC);
	assert(descriptor >= 0);
	char buffer[4096];
	const ssize_t count = read(descriptor, buffer, sizeof(buffer) - 1);
	assert(count > 0);
	assert(close(descriptor) == 0);
	buffer[count] = 0;
	const std::string body(buffer);
	Contains(body, "\"kind\":\"fifo.consume\"");
	Contains(body, "\"count\":1");
	assert(unlink(dump.c_str()) == 0);
	mister::InstallDiagnosticSink(nullptr);

	const std::string blocked = temporary.Entry("blocked.json");
	assert(mkfifo((blocked + ".tmp").c_str(), 0600) == 0);
	mister::DiagnosticRing blocked_ring;
	mister::DiagnosticFileSink blocked_file(blocked_ring, blocked);
	mister::InstallDiagnosticSink(&blocked_file);
	mister::EmitFifoConsume("stop", true);
	assert(access(blocked.c_str(), F_OK) != 0);
	assert(unlink((blocked + ".tmp").c_str()) == 0);
	mister::InstallDiagnosticSink(nullptr);
}

void TestPackageDevelopmentAndStopMapIdentityAndState()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		std::string response = Exchange(temporary.Entry("runtime.sock"), kLoad);
		Contains(response, "\"state\":\"running_development\"");
		Contains(response, "\"execution\":\"development\"");
		Contains(response, "\"system\":null");
		Contains(response, "\"core\":\"custom-core\"");
		assert(fixture.hardware.core_calls == 1);

		response = Exchange(temporary.Entry("runtime.sock"), kStop);
		Contains(response, "\"state\":\"idle\"");
		assert(fixture.hardware.idle_calls == 2);

		response = Exchange(temporary.Entry("runtime.sock"), kDevelopment);
		Contains(response, "\"state\":\"running_development\"");
		Contains(response, "\"execution\":\"development\"");
		Contains(response, "\"system\":null");
		Contains(response, "\"core\":null");
		assert(fixture.hardware.development_calls == 1);

		response = Exchange(temporary.Entry("runtime.sock"), kStop);
		Contains(response, "\"state\":\"idle\"");
		assert(fixture.hardware.idle_calls == 3);
	}
}

void TestDecodedNulPathIsRejectedBeforeHardwareOverTheSocket()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
	const std::string response = Exchange(temporary.Entry("runtime.sock"),
		"{\"protocol\":2,\"operation\":\"load_development_rbf\","
		"\"rbf\":\"/tmp/fogcast-development/real.rbf\\u0000ignored.rbf\",\"programming_profile\":\"development-contained-v1\"}");
	Contains(response, "\"ok\":false");
	Contains(response, "\"code\":\"invalid_request\"");
	assert(fixture.hardware.development_calls == 0);
}

void TestProtocol2InspectionActivationDiagnosticAndBothStops()
{
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	const std::string path = "/tmp/fogcast-development/core-packages/test";
	const std::string inspect = std::string(
		"{\"protocol\":2,\"operation\":\"inspect_core\",\"package_path\":\"") +
		path + "\",\"package_id\":\"" + kPackageId + "\"}";
	std::string response = HandleRequest(controller, inspect);
	Contains(response, "\"protocol\":2");
	Contains(response, "\"inspected_package\":{\"package_id\":\"");
	Contains(response, "\"compatible\":true");
	Contains(response, "\"generation\":null");
	assert(fixture.hardware.inspection_calls == 1);
	assert(fixture.hardware.core_calls == 0);

	const std::string load = std::string(
		"{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"") +
		path + "\",\"package_id\":\"" + kPackageId + "\"}";
	response = HandleRequest(controller, load);
	Contains(response, "\"active_package\":{\"package_id\":\"");
	Contains(response, "\"build_id\":\"cccccccccccccccccccccccccccccccc\"");
	Contains(response, "\"active_interfaces\":[{\"id\":\"fes.gamepad\",\"major\":1,\"minor\":0},{\"id\":\"fes.video.fixed-720p60\",\"major\":1,\"minor\":0}]");
	Contains(response, "\"generation\":1");
	assert(fixture.hardware.core_generations == std::vector<std::uint64_t>({1}));

	response = HandleRequest(controller, kStatus);
	Contains(response, "\"protocol\":2");
	Contains(response, "\"state\":\"running_development\"");
	Contains(response, "\"system\":null");
	Contains(response, "\"active_package\":{");
	Contains(response, "\"generation\":1");

	response = HandleRequest(controller, "{\"protocol\":2,\"operation\":\"stop\"}");
	Contains(response, "\"state\":\"idle\"");
	Contains(response, "\"generation\":null");
	response = HandleRequest(controller,
		"{\"protocol\":2,\"operation\":\"load_development_rbf\","
		"\"rbf\":\"/tmp/fogcast-development/core.rbf\","
		"\"programming_profile\":\"development-contained-v1\"}");
	Contains(response, "\"active_package\":null");
	Contains(response, "\"active_interfaces\":[]");
	Contains(response, "\"generation\":2");
	assert(fixture.hardware.contained_development_calls == 1);
	response = HandleRequest(controller, "{\"protocol\":2,\"operation\":\"stop\"}");
	Contains(response, "\"protocol\":2");
	Contains(response, "\"state\":\"idle\"");
}

void TestComputerOperationsDispatchThroughController()
{
	Fixture fixture;
	auto& descriptor = fixture.hardware.core_info.descriptor;
	descriptor.abi = {"fes.computer", 1, 0};
	descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true},
		{"fes.keyboard.hid", 1, 0, true}, {"fes.media.apple2-floppy", 1, 0, true}};
	mister::MediaUnitCapability unit;
	unit.interface = {"fes.media.apple2-floppy", 1, 0};
	unit.min_bytes = unit.max_bytes = 143360;
	unit.chunk_bytes = 512;
	fixture.hardware.supported.media_units = {unit};
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	std::string response = HandleRequest(controller, kLoad);
	Contains(response, "\"media_units\":[{\"unit\":0,\"interface\":{\"id\":\"fes.media.apple2-floppy\","
		"\"major\":1,\"minor\":0},\"min_bytes\":143360,\"max_bytes\":143360,\"chunk_bytes\":512,"
		"\"state\":\"empty\"}]");
	response = HandleRequest(controller, std::string("{\"protocol\":2,\"operation\":\"set_keyboard_hid\","
		"\"runtime_instance\":\"") + fixture.runtime.status().runtime_instance + "\",\"package_id\":\"" + kPackageId + "\",\"expected_generation\":1,\"rows\":[16,0,0,0,0,0,0,0,2]}");
	Contains(response, "\"ok\":true");
	assert(fixture.hardware.keyboard_hid_calls == 1 && fixture.hardware.keyboard_hid_rows[8] == 2);
	fixture.hardware.on_insert_media = [&] {
		fixture.hardware.supported.media_units[0].state = mister::MediaUnitState::ready;
	};
	response = HandleRequest(controller, std::string("{\"protocol\":2,\"operation\":\"insert_media\","
		"\"path\":\"/tmp/fogcast-development/media/dos33.dsk\",\"expected_package_id\":\"") + kPackageId +
		"\",\"expected_generation\":1,\"unit\":0,\"size\":143360}");
	Contains(response, "\"ok\":true");
	Contains(response, "\"state\":\"ready\"");
	assert(fixture.hardware.insert_media_path == "/tmp/fogcast-development/media/dos33.dsk");
	fixture.hardware.eject_media_result = {mister::ErrorCode::io_failed, "eject failed", "input"};
	response = HandleRequest(controller, std::string("{\"protocol\":2,\"operation\":\"eject_media\","
		"\"expected_package_id\":\"") + kPackageId + "\",\"expected_generation\":1,\"unit\":0}");
	Contains(response, "\"ok\":false");
	Contains(response, "\"error\":{\"code\":\"io_failed\",\"message\":\"eject failed\",\"phase\":\"input\"}");
	Contains(response, "\"state\":\"running_development\"");
	assert(fixture.hardware.eject_media_calls == 1);
}

void TestProtocol1RequestsAreRejectedWithoutMutation()
{
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	Contains(HandleRequest(controller, kLoad), "\"generation\":1");
	for (const std::string operation : {"status", "stop", "launch", "load_development_rbf"}) {
		const std::string response = HandleRequest(controller,
			"{\"protocol\":1,\"operation\":\"" + operation + "\"}");
		Contains(response, "\"protocol\":2");
		Contains(response, "\"code\":\"unsupported_protocol\"");
		Contains(response, "\"phase\":\"request\"");
		Contains(response, "\"generation\":1");
	}
	assert(fixture.hardware.idle_calls == 1);
	assert(fixture.hardware.core_calls == 1);
	assert(fixture.hardware.development_calls == 0);
}

void TestInvalidProtocol2RequestKeepsTheNegotiatedEnvelope()
{
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	const std::string response = HandleRequest(controller,
		"{\"protocol\":2,\"operation\":\"load_core\","
		"\"package_path\":\"relative\",\"package_id\":\"bad\"}");
	Contains(response, "\"protocol\":2");
	Contains(response, "\"ok\":false");
	Contains(response, "\"code\":\"invalid_request\"");
	Contains(response, "\"phase\":\"request\"");
	Contains(response, "\"inspected_package\":null");
	assert(fixture.hardware.admission_calls == 0);
	const std::string missing_operation = HandleRequest(controller, "{\"protocol\":2}");
	Contains(missing_operation, "\"protocol\":2");
	Contains(missing_operation, "\"phase\":\"request\"");
}

void TestIncompatibleInspectionIsSuccessfulAndDoesNotMutate()
{
	Fixture fixture;
	fixture.Start();
	fixture.hardware.inspection_compatible = false;
	fixture.hardware.compatibility_error = {
		mister::ErrorCode::unsupported_abi, "future ABI", "compatibility",
		"fes.simple-game@1.0", "vendor.future@2.0"};
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	const std::string response = HandleRequest(controller, std::string(
		"{\"protocol\":2,\"operation\":\"inspect_core\","
		"\"package_path\":\"/tmp/fogcast-development/core-packages/test\","
		"\"package_id\":\"") + kPackageId + "\"}");
	Contains(response, "\"ok\":true");
	Contains(response, "\"compatible\":false");
	Contains(response, "\"compatibility_error\":{\"code\":\"unsupported_abi\"");
	Contains(response, "\"expected\":\"fes.simple-game@1.0\"");
	Contains(response, "\"observed\":\"vendor.future@2.0\"");
	Contains(response, "\"generation\":null");
	assert(fixture.hardware.core_calls == 0);
	assert(fixture.hardware.development_calls == 0);
}

void TestStatusFromAnotherConnectionObservesStarting()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.BlockLaunch();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		std::string launch_response;
		std::thread launch([&]() {
			launch_response = Exchange(temporary.Entry("runtime.sock"), kLoad);
		});
		fixture.hardware.WaitUntilLaunchEntered();
		const std::string status = Exchange(temporary.Entry("runtime.sock"), kStatus);
		Contains(status, "\"ok\":true");
		Contains(status, "\"state\":\"starting\"");
		Contains(status, "\"execution\":\"development\"");
		Contains(status, "\"system\":null");
		fixture.hardware.ReleaseLaunch();
		launch.join();
		Contains(launch_response, "\"state\":\"running_development\"");
	}
}

void TestConcurrentMutationReturnsBusy()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.BlockLaunch();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		std::thread launch([&]() {
			Exchange(temporary.Entry("runtime.sock"), kLoad);
		});
		fixture.hardware.WaitUntilLaunchEntered();
		const std::string response = Exchange(temporary.Entry("runtime.sock"),
			kDevelopment);
		Contains(response, "\"ok\":false");
		Contains(response, "\"state\":\"starting\"");
		Contains(response, "\"code\":\"busy\"");
		assert(fixture.hardware.development_calls == 0);
		fixture.hardware.ReleaseLaunch();
		launch.join();
	}
}

void TestCleanupFailureReturnsRebootRequiredIdleFailed()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.core_result = {
		{mister::ErrorCode::io_failed, "launch failed"}, true, ""};
	fixture.hardware.idle_result = {
		{mister::ErrorCode::program_failed, "cleanup failed"}, true, ""};
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		const std::string response = Exchange(temporary.Entry("runtime.sock"), kLoad);
		Contains(response, "\"ok\":false");
		Contains(response, "\"state\":\"reboot_required\"");
		Contains(response, "\"code\":\"idle_failed\"");
		assert(fixture.hardware.idle_calls == 2);
	}
}

void TestProtocol2PublishesRuntimeRecoveryPhase()
{
	Fixture fixture;
	fixture.Start();
	fixture.hardware.core_result = {
		{mister::ErrorCode::program_failed, "package programming failed"},
		true, ""};
	fixture.hardware.idle_result = {
		{mister::ErrorCode::program_failed, "cleanup failed", "programming",
			"MENU", "OTHER"}, true, ""};
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	const std::string response = HandleRequest(controller, std::string(
		"{\"protocol\":2,\"operation\":\"load_core\","
		"\"package_path\":\"/tmp/fogcast-development/core-packages/test\","
		"\"package_id\":\"") + kPackageId + "\"}");
	Contains(response, "\"code\":\"idle_failed\"");
	Contains(response, "\"phase\":\"recovery\"");
	Contains(response, "\"expected\":\"MENU\"");
	Contains(response, "\"observed\":\"OTHER\"");
	const std::string stopped = HandleRequest(controller,
		"{\"protocol\":2,\"operation\":\"stop\"}");
	Contains(stopped, "\"code\":\"idle_failed\"");
	Contains(stopped, "\"phase\":\"recovery\"");
	Contains(stopped, "\"expected\":\"MENU\"");
	Contains(stopped, "\"observed\":\"OTHER\"");

}

void TestSocketStopThenImmediateRelaunchUsesANewGeneration()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
	Contains(Exchange(temporary.Entry("runtime.sock"), kLoad),
		"\"state\":\"running_development\"");
	Contains(Exchange(temporary.Entry("runtime.sock"), kStop),
		"\"state\":\"idle\"");
	const std::string relaunched = Exchange(temporary.Entry("runtime.sock"),
		kLoad);
	Contains(relaunched, "\"state\":\"running_development\"");
	Contains(relaunched, "\"system\":null");
	Contains(relaunched, "\"core\":\"custom-core\"");
	assert(fixture.hardware.core_generations ==
		std::vector<std::uint64_t>({1, 2}));
}

void TestSocketStatusObservesAsynchronousInputFaultCleanup()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
	const std::string load = std::string(
		"{\"protocol\":2,\"operation\":\"load_core\","
		"\"package_path\":\"/tmp/fogcast-development/core-packages/test\","
		"\"package_id\":\"") + kPackageId + "\"}";
	Contains(Exchange(temporary.Entry("runtime.sock"), load),
		"\"state\":\"running_development\"");
	fixture.hardware.BlockNextIdle();
	fixture.hardware.ReportFault(1,
		{mister::ErrorCode::io_failed, "socket input delivery failed"});
	fixture.hardware.WaitUntilIdleEntered();
	const std::string recovering = Exchange(temporary.Entry("runtime.sock"),
		"{\"protocol\":2,\"operation\":\"status\"}");
	Contains(recovering, "\"state\":\"starting\"");
	Contains(recovering, "\"active_interfaces\":[]");
	Contains(recovering, "\"active_package\":null");
	Contains(recovering, "\"generation\":null");
	fixture.hardware.ReleaseIdle();
	assert(fixture.hardware.WaitForIdleCalls(2));
	assert(fixture.log.WaitFor("input_fault", "idle"));
	const std::string status = Exchange(temporary.Entry("runtime.sock"), kStatus);
	Contains(status, "\"ok\":true");
	Contains(status, "\"state\":\"idle\"");
	Contains(status, "\"execution\":\"none\"");
	Contains(status, "\"system\":null");
	Contains(status, "\"core\":null");
	Contains(status, "\"code\":\"io_failed\"");
	Contains(status, "socket input delivery failed");
	assert(fixture.hardware.idle_calls == 2);
}

void TestRetiredLaunchAndUnprofiledRBFDoNotReplacePackage()
{
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	Contains(HandleRequest(controller, kLoad), "\"generation\":1");
	for (const std::string request : {
		"{\"protocol\":2,\"operation\":\"launch\",\"system\":\"pong\"}",
		"{\"protocol\":2,\"operation\":\"load_development_rbf\",\"rbf\":\"/tmp/fogcast-development/core.rbf\"}",
		"{\"protocol\":2,\"operation\":\"load_development_rbf\",\"rbf\":\"/tmp/fogcast-development/core.rbf\",\"programming_profile\":\"mister-v1\"}"}) {
		const std::string response = HandleRequest(controller, request);
		Contains(response, "\"code\":\"invalid_request\"");
		Contains(response, "\"generation\":1");
		Contains(response, "\"core\":\"custom-core\"");
	}
	assert(fixture.hardware.idle_calls == 1);
	assert(fixture.hardware.core_calls == 1);
	assert(fixture.hardware.development_calls == 0);
}

void TestReconstructedRuntimeDoesNotPreserveAGame()
{
	TempDirectory temporary;
	const std::string path = temporary.Entry("runtime.sock");
	{
		Fixture first;
		first.Start();
		RunningServer server(first.runtime, path);
		Contains(Exchange(path, kLoad), "\"state\":\"running_development\"");
	}
	struct stat missing;
	assert(lstat(path.c_str(), &missing) < 0 && errno == ENOENT);
	{
		Fixture second;
		second.Start();
		RunningServer server(second.runtime, path);
		const std::string response = Exchange(path, kStatus);
		Contains(response, "\"state\":\"idle\"");
		Contains(response, "\"execution\":\"none\"");
		Contains(response, "\"system\":null");
		Contains(response, "\"core\":null");
	}
}

void TestLostLaunchResponseIsReconciledByStatus()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.BlockLaunch();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		const int descriptor = Connect(temporary.Entry("runtime.sock"));
		SendAll(descriptor, std::string(kLoad) + "\n");
		assert(close(descriptor) == 0);
		fixture.hardware.WaitUntilLaunchEntered();
		fixture.hardware.ReleaseLaunch();
		assert(fixture.log.WaitFor("load_core", "running"));
		const std::string response = Exchange(temporary.Entry("runtime.sock"), kStatus);
		Contains(response, "\"ok\":true");
		Contains(response, "\"state\":\"running_development\"");
		Contains(response, "\"system\":null");
		Contains(response, "\"core\":\"custom-core\"");
	}
}

void TestRequestStopWaitsAndRemovesOnlyItsOwnSocket()
{
	TempDirectory temporary;
	const std::string path = temporary.Entry("runtime.sock");
	const std::string neighbor = temporary.Entry("keep");
	CreateFile(neighbor);
	{
		Fixture fixture;
		fixture.Start();
		fixture.hardware.BlockLaunch();
		RunningServer server(fixture.runtime, path);
		const int descriptor = Connect(path);
		SendAll(descriptor, std::string(kLoad) + "\n");
		fixture.hardware.WaitUntilLaunchEntered();
		server.RequestStop();
		assert(!server.finished());
		fixture.hardware.ReleaseLaunch();
		Contains(ReadToEof(descriptor), "\"state\":\"running_development\"");
		assert(close(descriptor) == 0);
		server.Join();
		assert(server.result().ok());
		struct stat information;
		assert(lstat(path.c_str(), &information) < 0 && errno == ENOENT);
		assert(lstat(neighbor.c_str(), &information) == 0 && S_ISREG(information.st_mode));
	}
	assert(unlink(neighbor.c_str()) == 0);

	const std::string replaced = temporary.Entry("replaced.sock");
	{
		Fixture fixture;
		fixture.Start();
		RunningServer server(fixture.runtime, replaced);
		assert(unlink(replaced.c_str()) == 0);
		CreateFile(replaced);
		server.RequestStop();
		server.Join();
		struct stat information;
		assert(lstat(replaced.c_str(), &information) == 0 && S_ISREG(information.st_mode));
	}
	assert(unlink(replaced.c_str()) == 0);
}

void TestRequestStopPreventsListenerDescriptorReuseUntilServeReturns()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.BlockLaunch();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	const int listener_slot = open("/dev/null", O_RDONLY);
	assert(listener_slot >= 0);
	assert(close(listener_slot) == 0);
	mister::daemon::Server server(temporary.Entry("runtime.sock"), controller);
	assert(fcntl(listener_slot, F_GETFD) >= 0);
	mister::Error serve_result;
	std::thread serving([&]() { serve_result = server.Serve(); });
	const int client = Connect(temporary.Entry("runtime.sock"));
	SendAll(client, std::string(kLoad) + "\n");
	fixture.hardware.WaitUntilLaunchEntered();

	server.RequestStop();
	const int replacement = open("/dev/null", O_RDONLY);
	assert(replacement >= 0);
	const bool listener_number_was_reused = replacement == listener_slot;
	fixture.hardware.ReleaseLaunch();
	Contains(ReadToEof(client), "\"state\":\"running_development\"");
	assert(close(client) == 0);
	serving.join();
	assert(serve_result.ok());
	assert(close(replacement) == 0);
	assert(!listener_number_was_reused);
}

void TestSecondServerRefusesToStealLiveListener()
{
	TempDirectory temporary;
	const std::string path = temporary.Entry("runtime.sock");
	Fixture owner;
	owner.Start();
	{
		RunningServer running_owner(owner.runtime, path);
		Fixture intruder;
		intruder.Start();
		mister::daemon::Controller controller(intruder.runtime, "intruder");
		mister::daemon::Server second(path, controller);
		const mister::Error refused = second.Serve();
		assert(refused.code == mister::ErrorCode::io_failed);
		Contains(Exchange(path, kStatus), "\"version\":\"test-version\"");
	}
}

void TestFullBacklogLiveOwnerProbeDoesNotBlock()
{
	TempDirectory temporary;
	const std::string path = temporary.Entry("runtime.sock");
	const int owner = CreateListener(path, 0);
	std::vector<int> queued_clients = FillListenerBacklog(path);
	assert(!queued_clients.empty());
	Fixture fixture;
	fixture.Start();
	mister::daemon::Controller controller(fixture.runtime, "test-version");
	std::mutex mutex;
	std::condition_variable condition;
	bool completed = false;
	mister::Error contender_result;
	std::thread contender([&]() {
		mister::daemon::Server server(path, controller);
		contender_result = server.Serve();
		{
			std::lock_guard<std::mutex> lock(mutex);
			completed = true;
		}
		condition.notify_all();
	});
	bool completed_before_backlog_drain = false;
	{
		std::unique_lock<std::mutex> lock(mutex);
		completed_before_backlog_drain = condition.wait_for(lock,
			std::chrono::seconds(2), [&]() { return completed; });
	}
	if (!completed_before_backlog_drain) {
		const int accepted = accept(owner, nullptr, nullptr);
		assert(accepted >= 0);
		assert(close(accepted) == 0);
	}
	contender.join();
	assert(contender_result.code == mister::ErrorCode::io_failed);
	for (int descriptor : queued_clients) assert(close(descriptor) == 0);
	assert(close(owner) == 0);
	assert(unlink(path.c_str()) == 0);
	assert(completed_before_backlog_drain);
}

void TestConfirmedStaleSocketIsRemovedAndReboundOnce()
{
	TempDirectory temporary;
	const std::string path = temporary.Entry("stale.sock");
	CreateStaleSocket(path);
	{
		Fixture fixture;
		fixture.Start();
		RunningServer server(fixture.runtime, path);
		Contains(Exchange(path, kStatus), "\"state\":\"idle\"");
	}

	const std::string regular = temporary.Entry("regular");
	CreateFile(regular);
	{
		Fixture fixture;
		fixture.Start();
		mister::daemon::Controller controller(fixture.runtime, "test");
		mister::daemon::Server server(regular, controller);
		assert(server.Serve().code == mister::ErrorCode::io_failed);
	}
	assert(unlink(regular.c_str()) == 0);

	const std::string directory = temporary.Entry("directory");
	assert(mkdir(directory.c_str(), 0700) == 0);
	{
		Fixture fixture;
		fixture.Start();
		mister::daemon::Controller controller(fixture.runtime, "test");
		mister::daemon::Server server(directory, controller);
		assert(server.Serve().code == mister::ErrorCode::io_failed);
	}
	assert(rmdir(directory.c_str()) == 0);

	const std::string fifo = temporary.Entry("fifo");
	assert(mkfifo(fifo.c_str(), 0600) == 0);
	{
		Fixture fixture;
		fixture.Start();
		mister::daemon::Controller controller(fixture.runtime, "test");
		mister::daemon::Server server(fifo, controller);
		assert(server.Serve().code == mister::ErrorCode::io_failed);
	}
	assert(unlink(fifo.c_str()) == 0);
}

void TestSocketPackageLoadEmitsDirectRuntimeIdentityAndPhases()
{
	Fixture direct;
	direct.Start();
	direct.log.Clear();
	assert(direct.runtime.LoadCore("/tmp/fogcast-development/core-packages/test", kPackageId).ok());

	TempDirectory temporary;
	Fixture socket;
	socket.Start();
	socket.log.Clear();
	{
		RunningServer server(socket.runtime, temporary.Entry("runtime.sock"));
		Contains(Exchange(temporary.Entry("runtime.sock"), kLoad),
			"\"state\":\"running_development\"");
	}
	const auto direct_records = OperationRecords(direct.log.Records(), "load_core");
	const auto socket_records = OperationRecords(socket.log.Records(), "load_core");
	AssertSameRecords(direct_records, socket_records);
	assert(socket_records.size() == 3);
	assert(socket_records[1].phase == "starting");
	assert(socket_records[1].system.empty());
	assert(socket_records[1].core == "custom-core");
	assert(socket_records[2].phase == "running");
}

void TestOversizedHardwareErrorUsesBoundedValidFallback()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.core_result = {
		{mister::ErrorCode::io_failed, std::string(70000, 'x')}, false, ""};
	RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
	AssertBoundedFallback(Exchange(temporary.Entry("runtime.sock"), kLoad));
}

void TestOversizedVersionUsesBoundedValidFallback()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"),
		std::string(70000, 'v'));
	AssertBoundedFallback(Exchange(temporary.Entry("runtime.sock"), kStatus));
}

void TestDevelopmentInventsNoIdentityAndStderrEscapesFields()
{
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.log.Clear();
	{
		RunningServer server(fixture.runtime, temporary.Entry("runtime.sock"));
		Contains(Exchange(temporary.Entry("runtime.sock"), kDevelopment),
			"\"state\":\"running_development\"");
	}
	const auto records = OperationRecords(fixture.log.Records(),
		"load_development_rbf");
	assert(records.size() == 3);
	for (const auto& record : records) {
		assert(record.system.empty());
		assert(record.core.empty());
	}

	mister::LogRecord escaped;
	escaped.operation = "op\n";
	escaped.phase = "phase\r";
	escaped.system = "sys\t";
	escaped.core = "core\b";
	escaped.error = {mister::ErrorCode::io_failed,
		std::string("bad\f") + static_cast<char>(1) + "\\"};
	const std::string output = CaptureStderr(escaped);
	assert(output == "mister-runtime operation=op\\n phase=phase\\r "
		"system=sys\\t core=core\\b error=io_failed "
		"message=bad\\f\\x01\\\\\n");
	assert(Count(output, '\n') == 1);
}

} // namespace

std::string MenuRequest(const char* operation,std::uint64_t generation)
{
 return std::string("{\"protocol\":2,\"operation\":\"")+operation+"\",\"expected_generation\":"+std::to_string(generation)+"}";
}
std::string MenuCommit(std::uint64_t generation,unsigned slot,const std::string& written="")
{
 return std::string("{\"protocol\":2,\"operation\":\"menu_frame_commit\",\"generation\":")+std::to_string(generation)+
  ",\"slot\":"+std::to_string(slot)+(written.empty()?"":",\"written\":"+written)+"}";
}
unsigned SlotOf(const std::string& line)
{
 const auto at=line.find("\"slot\":");assert(at!=std::string::npos);return unsigned(line[at+7]-'0');
}
void TestCaptureFrameSocketExchange()
{
#ifdef __linux__
	using namespace mister::daemon;
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	fixture.hardware.menu_status.available = true;
	fixture.hardware.menu_status.displayed_sequence = 9;
	fixture.hardware.menu_status.geometry = {1280, 720, 5120, 3686400, 4194304};
	fixture.hardware.capture_menu_frame = [](mister::CapturedFrame* dst) -> mister::Error {
		dst->source = "menu";
		dst->capture_format = "bgrx8888";
		dst->width = 2;
		dst->height = 1;
		dst->stride = 6;
		dst->sequence = 9;
		dst->monotonic_ns = 555666777ull;
		dst->rgb24.assign("\xaa\xbb\xcc\x11\x22\x33", 6);
		return {};
	};
	assert(fixture.runtime.ConfigureMenuPackage("/tmp/menu", std::string(64, 'a')).ok());
	const auto path = temporary.Entry("runtime.sock");
	RunningServer server(fixture.runtime, path);
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
	{
		const int socket = Connect(path);
		assert(SendFrame(socket, R"({"protocol":2,"operation":"capture_frame","source":"auto"})", -1, deadline).ok());
		ReceivedFrame frame;
		assert(ReceiveFrame(socket, deadline, &frame).ok());
		assert(close(socket) == 0);
		Contains(frame.line, "\"ok\":true");
		Contains(frame.line, R"("frame_capture":{"source":"menu","capture_format":"bgrx8888","pixel_format":"rgb24","width":2,"height":1,"stride":6,"byte_count":6,"sequence":9,"monotonic_ns":555666777})");
		assert(frame.fds.size() == 1u);
		char buf[16]{};
		assert(read(frame.fds[0], buf, sizeof(buf)) == 6);
		assert(std::string(buf, 6) == std::string("\xaa\xbb\xcc\x11\x22\x33", 6));
		assert(pwrite(frame.fds[0], buf, 1, 0) < 0 && ftruncate(frame.fds[0], 0) < 0);
		close(frame.fds[0]);
	}
	{
		const int socket = Connect(path);
		assert(SendFrame(socket, R"({"protocol":2,"operation":"capture_frame","source":"raw"})", -1, deadline).ok());
		ReceivedFrame frame;
		assert(ReceiveFrame(socket, deadline, &frame).ok());
		assert(close(socket) == 0);
		Contains(frame.line, "\"ok\":false");
		assert(frame.fds.empty());
	}
#endif
}

void TestCaptureAudioSocketExchange()
{
#ifdef __linux__
	using namespace mister::daemon;
	TempDirectory temporary;
	Fixture fixture;
	fixture.Start();
	const auto path = temporary.Entry("runtime.sock");
	RunningServer server(fixture.runtime, path);
	const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
	const int socket = Connect(path);
	assert(SendFrame(socket, R"({"protocol":2,"operation":"capture_audio"})", -1, deadline).ok());
	ReceivedFrame frame;
	assert(ReceiveFrame(socket, deadline, &frame).ok());
	assert(close(socket) == 0);
	Contains(frame.line, "\"ok\":true");
	Contains(frame.line, "\"audio_capture\":");
	Contains(frame.line, "\"sample_format\":\"s16le\"");
	Contains(frame.line, "\"sample_rate\":48000");
	Contains(frame.line, "\"channels\":2");
	Contains(frame.line, "\"first_sequence\":");
	assert(frame.fds.size() == 1u);
	char buf[4096]{};
	const auto n = read(frame.fds[0], buf, sizeof(buf));
	assert(n > 0 && (n % 4) == 0);
	assert(pwrite(frame.fds[0], buf, 1, 0) < 0 && ftruncate(frame.fds[0], 0) < 0);
	close(frame.fds[0]);
#endif
}

void TestDreamcastFrameExchange()
{
#ifdef __linux__
    using namespace mister::daemon;
    TempDirectory temporary;
    Fixture fixture;
    fixture.Start();
    const auto path = temporary.Entry("runtime.sock");
    RunningServer server(fixture.runtime, path);
    auto& hardware = fixture.hardware;
    hardware.core_info.declared_core = hardware.core_info.descriptor.core.id = "fes.dreamcast";
    hardware.core_info.descriptor.core.system = "dc";
    hardware.core_result.observed_core = "fes.dreamcast";
    assert(fixture.runtime.LoadDreamcastCore("/package", kPackageId, {"/bios", "/disc.gdi", ""}).ok());
    const auto active = fixture.runtime.status();
    const auto request = std::string(R"({"protocol":2,"operation":"dreamcast_framebuffer","runtime_instance":")") +
        active.runtime_instance + R"(","package_id":")" + kPackageId + R"(","expected_generation":)" +
        std::to_string(active.generation) + "}";
    const std::string ppm = std::string("P6\n1 1\n255\n") + std::string("\0\xff\0",3);
    hardware.on_dreamcast_frame = [&](std::future<mister::DreamcastFrame>* reply) {
        std::promise<mister::DreamcastFrame> p;
        *reply = p.get_future();
        p.set_value({{}, ppm});
    };
    for (bool running : {true,false}) {
        const int socket = Connect(path);
        const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
        assert(SendFrame(socket, request, -1, deadline).ok());
        ReceivedFrame frame;
        assert(ReceiveFrame(socket, deadline, &frame).ok());
        assert(close(socket) == 0);
        Contains(frame.line, running ? "\"ok\":true" : "\"ok\":false");
        assert(frame.fds.size() == (running ? 1u : 0u));
        if (running) {
            char buffer[64];
            const int fd = frame.fds[0];
            assert(read(fd, buffer, sizeof(buffer)) == ssize_t(ppm.size()));
            assert(std::string(buffer, ppm.size()) == ppm);
            assert(pwrite(fd, buffer, 1, 0) < 0 && ftruncate(fd, 0) < 0);
            assert(fixture.runtime.StopDreamcast().ok());
        }
    }
#endif
}

void TestMenuGrantAndSlotExchange()
{
 using namespace mister::daemon;
 TempDirectory temporary;Fixture fixture;fixture.Start();const auto path=temporary.Entry("runtime.sock");RunningServer server(fixture.runtime,path);
 const auto configured=Exchange(path,std::string("{\"protocol\":2,\"operation\":\"configure_menu\",\"package_path\":\"/menu\",\"package_id\":\"")+kPackageId+"\"}");
 Contains(configured,"\"ok\":true");Contains(configured,"\"format\":\"bgrx8888\"");
 const auto generation=[&]{return fixture.runtime.status().menu_display.generation;};
 // A grant hands over exactly one window descriptor, for the current generation only.
 for(bool current:{true,false}) {
  const int socket=Connect(path);const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
  assert(SendFrame(socket,MenuRequest("menu_frame_grant",generation()+(current?0:1)),-1,deadline).ok());
  ReceivedFrame granted;assert(ReceiveFrame(socket,deadline,&granted).ok());
  Contains(granted.line,current?"\"format\":\"bgrx8888\",\"slots\":2,\"slot_bytes\":4194304":"\"ok\":false");
  assert(granted.fds.size()==(current?1u:0u));
  if(current){struct stat info{};assert(fstat(granted.fds[0],&info)==0&&info.st_size==8388608);assert(close(granted.fds[0])==0);}
  assert(close(socket)==0);
 }
 for(unsigned test=0;test<5;++test){
  const auto shown=generation();
  const int socket=Connect(path);
  const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(7);
  assert(SendFrame(socket,MenuRequest("menu_frame_begin",shown),-1,deadline).ok());ReceivedFrame response;assert(ReceiveFrame(socket,deadline,&response).ok());
  Contains(response.line,"\"ok\":true");assert(response.fds.empty());const unsigned slot=SlotOf(response.line);
  assert(slot==unsigned(fixture.hardware.menu_slot^1));
  if(test==0){assert(shutdown(socket,SHUT_WR)==0);Contains(ReadToEof(socket),"\"ok\":false");assert(close(socket)==0);continue;}
  // A launch waits out the preparation for its bound, then revokes the window.
  if(test==2)Contains(Exchange(path,kLoad),"\"ok\":true");
  const auto commit=MenuCommit(shown,test==3?slot^1:slot,test==4?"[[8,2,16,3]]":"");
  if(test==1){const int fd=open("/dev/null",O_RDONLY);assert(SendFrame(socket,commit,fd,deadline).ok());close(fd);}
  else if(test==4){SendAll(socket,commit.substr(0,10));assert(SendFrame(socket,commit.substr(10),-1,deadline).ok());}
  else assert(SendFrame(socket,commit,-1,deadline).ok());
  ReceivedFrame done;assert(ReceiveFrame(socket,deadline,&done).ok());Contains(done.line,test==4?"\"ok\":true":"\"ok\":false");
  if(test==4)Contains(done.line,"\"timing\":{\"clean_us\":");
  assert(done.fds.empty());assert(ReadToEof(socket).empty());close(socket);
  if(test==2)Contains(Exchange(path,kStop),"\"ok\":true");
 }
 assert(fixture.hardware.menu_present_calls==1);
 assert(fixture.hardware.menu_present_draws.back().written.size()==1&&fixture.hardware.menu_present_draws.back().written[0].x==8&&
  fixture.hardware.menu_present_draws.back().written[0].h==3);
 // Descriptors on ordinary operations are rejected before their mutation.
 const int socket=Connect(path);const int fd=open("/dev/null",O_RDONLY);assert(fd>=0);
 const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
 assert(SendFrame(socket,kLoad,fd,deadline).ok());close(fd);ReceivedFrame rejected;assert(ReceiveFrame(socket,deadline,&rejected).ok());
 Contains(rejected.line,"\"ok\":false");close(socket);assert(fixture.hardware.core_calls==1);
}

// A blitter grant names its firmware's minor, its lists and heap, and covers
// them. Until its first list it takes CPU commits, as tenfoot sends them;
// after that a CPU commit is refused before any hardware access.
void TestMenuBlitterGrantTakesCpuCommitsUntilAList()
{
 using namespace mister::daemon;
 TempDirectory temporary;Fixture fixture;fixture.Start();fixture.hardware.menu_status.blitter=true;fixture.hardware.menu_status.blitter_minor=1;
 const auto path=temporary.Entry("runtime.sock");RunningServer server(fixture.runtime,path);
 Contains(Exchange(path,std::string("{\"protocol\":2,\"operation\":\"configure_menu\",\"package_path\":\"/menu\",\"package_id\":\"")+kPackageId+"\"}"),"\"ok\":true");
 const auto generation=fixture.runtime.status().menu_display.generation;
 {
  const int socket=Connect(path);const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
  assert(SendFrame(socket,MenuRequest("menu_frame_grant",generation),-1,deadline).ok());
  ReceivedFrame granted;assert(ReceiveFrame(socket,deadline,&granted).ok());
  Contains(granted.line,"\"slot_bytes\":4194304,\"blitter\":{\"minor\":1,\"list_offset\":8388608,\"commands\":32768,"
   "\"command_bytes\":32,\"heap_offset\":16777216,\"heap_bytes\":67108864}");
  assert(granted.fds.size()==1u);struct stat info{};assert(fstat(granted.fds[0],&info)==0&&info.st_size==83886080);
  assert(close(granted.fds[0])==0);assert(close(socket)==0);
 }
 // One frame on its own connection: begin, then commit the slot it names.
 const auto frame=[&](const auto& commit){
  const int socket=Connect(path);const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(7);
  assert(SendFrame(socket,MenuRequest("menu_frame_begin",generation),-1,deadline).ok());
  ReceivedFrame begun;assert(ReceiveFrame(socket,deadline,&begun).ok());Contains(begun.line,"\"ok\":true");
  assert(SendFrame(socket,commit(SlotOf(begun.line)),-1,deadline).ok());
  ReceivedFrame done;assert(ReceiveFrame(socket,deadline,&done).ok());
  // EOF follows destruction of the server's MenuFrame. A response alone can
  // arrive while its preparation is still held by the connection handler.
  assert(WaitForEof(socket,deadline));assert(close(socket)==0);
  return done.line;
 };
 const auto whole=[&](unsigned slot){return MenuCommit(generation,slot);};
 const auto damage=[&](unsigned slot){return MenuCommit(generation,slot,"[[8,2,16,3]]");};
 const auto listed=[&](unsigned slot){
  return std::string("{\"protocol\":2,\"operation\":\"menu_frame_commit\",\"generation\":")+std::to_string(generation)+
   ",\"slot\":"+std::to_string(slot)+",\"list\":{\"first\":4,\"count\":12},\"uploaded\":[[16777216,1024]]}";
 };
 Contains(frame(whole),"\"ok\":true");Contains(frame(damage),"\"ok\":true");
 assert(fixture.hardware.menu_present_calls==2&&!fixture.hardware.menu_present_draws[0].blit&&
  fixture.hardware.menu_present_draws[1].written.size()==1&&fixture.hardware.menu_present_draws[1].written[0].x==8);
 const auto blitted=frame(listed);
 Contains(blitted,"\"ok\":true");Contains(blitted,"\"timing\":{\"clean_us\":0,\"blit_us\":0,");
 const auto& draw=fixture.hardware.menu_present_draws.back();
 assert(fixture.hardware.menu_present_calls==3&&draw.blit&&draw.first==4&&draw.count==12&&draw.written.empty()&&
  draw.uploaded.size()==1&&draw.uploaded[0].offset==16777216&&draw.uploaded[0].bytes==1024);
 for(const auto& refused:{frame(whole),frame(damage)}) {
  Contains(refused,"\"ok\":false");Contains(refused,"\"message\":\"menu grant takes only lists after its first list\"");
 }
 assert(fixture.hardware.menu_present_calls==3&&fixture.runtime.status().menu_display.available);
}

void TestSessionDescriptorExchangeDoesNotFollowReopenedPlane()
{
 using namespace mister::daemon;
 TempDirectory temporary;Fixture fixture;
 fixture.hardware.core_info.descriptor.abi={"fes.simple-computer",1,0};
 fixture.hardware.core_info.descriptor.interfaces={
  {"fes.keyboard",1,0,true},{"fes.video.fixed-720p60",1,0,true},
  {"fes.media.blob",1,0,true},{"fes.memory.hps-ddr",1,0,true},{"fes.video.session-display",1,0,true},
  {"fes.fabric.video.display-plane",1,0,true}};
 fixture.hardware.supported.abis={{"fes.simple-computer",1,0,{
  {"fes.keyboard",1,0},{"fes.video.fixed-720p60",1,0},
  {"fes.media.blob",1,0},{"fes.memory.hps-ddr",1,0},{"fes.video.session-display",1,0},
  {"fes.fabric.video.display-plane",1,0}}}};
 fixture.Start();const auto path=temporary.Entry("runtime.sock");RunningServer server(fixture.runtime,path);
 Contains(Exchange(path,kLoad),"\"ok\":true");
 const auto generation=fixture.runtime.status().generation;
 const auto control=[&](bool visible,const char* focus) {
  return std::string("{\"protocol\":2,\"operation\":\"session_display\",\"expected_package_id\":\"")+kPackageId+
   "\",\"expected_generation\":"+std::to_string(generation)+",\"visible\":"+(visible?"true":"false")+
   ",\"focus\":\""+focus+"\"}";
 };
 Contains(Exchange(path,kStatus),"\"session\":true,\"core_generation\":"+std::to_string(generation)+",\"focus\":\"machine\"");
 assert(!fixture.runtime.status().menu_display.available);
 Contains(Exchange(path,control(false,"launcher")),"\"ok\":false");
 // A surround shows the plane with the machine keeping input. Taking and
 // returning focus keeps the display generation that frames bind.
 Contains(Exchange(path,control(true,"machine")),"\"focus\":\"machine\"");
 const auto surround=fixture.runtime.status().menu_display;assert(surround.available&&surround.generation);
 Contains(Exchange(path,control(true,"launcher")),"\"focus\":\"launcher\"");
 assert(fixture.runtime.status().menu_display.generation==surround.generation);
 Contains(Exchange(path,control(true,"machine")),"\"focus\":\"machine\"");
 Contains(Exchange(path,control(true,"launcher")),"\"ok\":true");
 assert(fixture.runtime.status().menu_display.generation==surround.generation);
 for(bool revoked:{true,false}) {
  const auto display=fixture.runtime.status().menu_display.generation;
  const int socket=Connect(path);const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(7);
  assert(SendFrame(socket,MenuRequest("menu_frame_begin",display),-1,deadline).ok());ReceivedFrame prepared;
  assert(ReceiveFrame(socket,deadline,&prepared).ok());Contains(prepared.line,"\"ok\":true");assert(prepared.fds.empty());
  // Hiding waits out the preparation for its bound, then revokes the window.
  if(revoked){Contains(Exchange(path,control(false,"machine")),"\"ok\":true");Contains(Exchange(path,control(true,"launcher")),"\"ok\":true");}
  assert(SendFrame(socket,MenuCommit(display,SlotOf(prepared.line)),-1,deadline).ok());ReceivedFrame completed;
  assert(ReceiveFrame(socket,deadline,&completed).ok());Contains(completed.line,revoked?"\"ok\":false":"\"ok\":true");
  assert(completed.fds.empty());assert(ReadToEof(socket).empty());assert(close(socket)==0);
 }
 assert(fixture.hardware.menu_present_calls==1&&fixture.hardware.idle_calls==1&&fixture.hardware.core_calls==1);
 assert(fixture.runtime.status().generation==generation);
 Contains(Exchange(path,control(false,"machine")),"\"ok\":true");Contains(Exchange(path,kStop),"\"ok\":true");
 assert(fixture.runtime.status().state==mister::State::idle&&!fixture.runtime.status().menu_display.session);
}

void TestMenuPreparationDeadlineAndCommitDisconnect()
{
 using namespace mister::daemon;
 TempDirectory temporary;Fixture fixture;fixture.Start();assert(fixture.runtime.ConfigureMenuPackage("/menu",kPackageId).ok());
 RunningServer server(fixture.runtime,temporary.Entry("runtime.sock"));
 auto begin=[&](int socket,ReceivedFrame* frame){
  const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(7);
  assert(SendFrame(socket,MenuRequest("menu_frame_begin",fixture.runtime.status().menu_display.generation),-1,deadline).ok());
  assert(ReceiveFrame(socket,deadline,frame).ok());assert(frame->fds.empty());
 };
 {const int socket=Connect(temporary.Entry("runtime.sock"));ReceivedFrame frame;begin(socket,&frame);
  const auto started=std::chrono::steady_clock::now();ReceivedFrame expired;
  assert(ReceiveFrame(socket,started+std::chrono::seconds(7),&expired).ok());Contains(expired.line,"deadline exceeded");
  assert(std::chrono::steady_clock::now()-started>=std::chrono::milliseconds(4900));
  assert(ReadToEof(socket).empty());close(socket);assert(fixture.hardware.menu_present_calls==0);
 }
 {const int socket=Connect(temporary.Entry("runtime.sock"));ReceivedFrame frame;begin(socket,&frame);
  const auto before=fixture.runtime.status().menu_display.displayed_sequence;
  fixture.hardware.on_menu_present=[&]{assert(close(socket)==0);};
  const auto commit=MenuCommit(fixture.runtime.status().menu_display.generation,SlotOf(frame.line));
  assert(SendFrame(socket,commit,-1,std::chrono::steady_clock::now()+std::chrono::seconds(2)).ok());
  const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
  while(fixture.runtime.status().menu_display.displayed_sequence==before&&std::chrono::steady_clock::now()<deadline)std::this_thread::sleep_for(std::chrono::milliseconds(1));
  assert(fixture.runtime.status().menu_display.displayed_sequence==before+1);
 }
}

void TestMenuPatternClientAgainstDaemon()
{
 TempDirectory temporary;Fixture fixture;fixture.Start();assert(fixture.runtime.ConfigureMenuPackage("/menu",kPackageId).ok());
 const auto socket=temporary.Entry("runtime.sock");RunningServer server(fixture.runtime,socket);
 const char* client=MISTER_MENU_PATTERN_CLIENT;
 char* args[]={const_cast<char*>(client),const_cast<char*>("--socket"),const_cast<char*>(socket.c_str()),const_cast<char*>("--frames"),const_cast<char*>("3"),const_cast<char*>("--interval-ms"),const_cast<char*>("0"),nullptr};
 pid_t process=0;assert(posix_spawn(&process,client,nullptr,nullptr,args,environ)==0);
 int status=0;assert(waitpid(process,&status,0)==process);assert(WIFEXITED(status)&&WEXITSTATUS(status)==0);
 assert(fixture.runtime.status().menu_display.displayed_sequence==3);
 assert(fixture.hardware.menu_present_calls==3);
}

unsigned OpenDescriptors()
{
 auto directory=opendir("/proc/self/fd");assert(directory);unsigned count=0;
 while(readdir(directory))++count;
 closedir(directory);return count;
}
void TestMenuMultipleAndTruncatedDescriptorsClose()
{
 using namespace mister::daemon;
 TempDirectory temporary;Fixture fixture;fixture.Start();assert(fixture.runtime.ConfigureMenuPackage("/menu",kPackageId).ok());
 for(unsigned size:{2u,32u}){
  const auto baseline=OpenDescriptors();
  {
  RunningServer server(fixture.runtime,temporary.Entry("runtime.sock"));
  const int socket=Connect(temporary.Entry("runtime.sock"));
  const auto generation=fixture.runtime.status().menu_display.generation;
  const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
  assert(SendFrame(socket,MenuRequest("menu_frame_begin",generation),-1,deadline).ok());ReceivedFrame frame;assert(ReceiveFrame(socket,deadline,&frame).ok());assert(frame.fds.empty());
  // A commit carries no descriptors; any it brings are closed, never kept.
  const auto commit=MenuCommit(generation,SlotOf(frame.line))+"\n";
  const int null=open("/dev/null",O_RDONLY);assert(null>=0);
  std::vector<int> descriptors(size,null);std::vector<unsigned char> control(CMSG_SPACE(size*sizeof(int)));
  iovec data{const_cast<char*>(commit.data()),commit.size()};msghdr message{};
  message.msg_iov=&data;message.msg_iovlen=1;message.msg_control=control.data();message.msg_controllen=control.size();
  auto header=CMSG_FIRSTHDR(&message);header->cmsg_level=SOL_SOCKET;header->cmsg_type=SCM_RIGHTS;header->cmsg_len=CMSG_LEN(size*sizeof(int));
  memcpy(CMSG_DATA(header),descriptors.data(),size*sizeof(int));assert(sendmsg(socket,&message,0)==static_cast<ssize_t>(commit.size()));
  ReceivedFrame response;assert(ReceiveFrame(socket,deadline,&response).ok());Contains(response.line,"\"ok\":false");
  assert(response.fds.empty());(void)ReadRejectedFrameResponse(socket);close(socket);close(null);frame=ReceivedFrame{};
  }
  // EOF can arrive between the worker's shutdown and close. Destruction
  // joins Serve and all connections before this exact descriptor census.
  assert(OpenDescriptors()==baseline);
 }
 assert(fixture.hardware.menu_present_calls==0);
}

void TestCleanShutdownSignals()
{
 // Run real process-directed signals in owned children so a broken mask is
 // an observed test failure, rather than killing the test runner or another job.
 for(const bool queued : {true,false}) {
  TempDirectory directory;const auto path=directory.Entry("shutdown.sock");
  int ready[2];assert(pipe(ready)==0);
  const pid_t child=fork();assert(child>=0);
  if(child==0) {
   close(ready[0]);
   {
    mister::daemon::ShutdownSignals signals(true);assert(signals.error().ok()&&signals.enabled());
    Fixture fixture;fixture.Start();
    auto& hardware = fixture.hardware;
    auto& descriptor = hardware.core_info.descriptor;
    hardware.core_info.declared_core = descriptor.core.id = hardware.core_result.observed_core = "org.custom-nds";
    descriptor.target.platform = "de25_nano";
    descriptor.target.programming_profile = "de25-linux-computer-v1";
    descriptor.abi = {"fes.computer", 1, 0};
    descriptor.interfaces = {{"fes.fabric.de25-nds-loader", 1, 0, true},
        {"fes.capture.de25-native", 1, 0, false}};
    assert(fixture.runtime.LoadNdsCore("/package", kPackageId,
        {"/games/homebrew.nds", 512, "", "", "", "/data", "homebrew"}).ok());
    assert(hardware.idle_calls == 1);
    mister::daemon::Controller controller(fixture.runtime,"signal-test");
    mister::daemon::Server server(path,controller);
    if(queued) assert(kill(getpid(),SIGTERM)==0);
    mister::daemon::ShutdownWatch watch(signals,server);assert(watch.start_error().ok());
    assert(write(ready[1],"r",1)==1);close(ready[1]);
    assert(server.Serve().ok());assert(watch.Stop().ok());
    if (queued) hardware.idle_result.error = {mister::ErrorCode::save_failed, "DS backup test"};
    const auto stopped = mister::daemon::StopNdsForShutdown(fixture.runtime);
    assert(queued ? (stopped.code == mister::ErrorCode::idle_failed && stopped.message == "DS backup test") : stopped.ok());
    assert(hardware.idle_calls == 2);
    assert(mister::daemon::StopNdsForShutdown(fixture.runtime).ok());
    assert(hardware.idle_calls == 2);
   }
   assert(access(path.c_str(),F_OK)!=0&&errno==ENOENT);
   _exit(0);
  }
  close(ready[1]);
  // A bounded parent wait also covers a child stuck before reporting ready.
  const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(3);
  assert(fcntl(ready[0],F_SETFL,O_NONBLOCK)==0);
  bool notified=false,finished=false;int status=0;
  while(std::chrono::steady_clock::now()<deadline) {
   char byte=0;
   if(!notified&&read(ready[0],&byte,1)==1) {
    notified=true;if(!queued) assert(kill(child,SIGTERM)==0);
   }
   const auto waited=waitpid(child,&status,WNOHANG);
   assert(waited>=0);if(waited==child) {finished=true;break;}
   std::this_thread::sleep_for(std::chrono::milliseconds(5));
  }
  close(ready[0]);
  if(!finished) {assert(kill(child,SIGKILL)==0);assert(waitpid(child,&status,0)==child);}
  assert(finished&&notified&&WIFEXITED(status)&&WEXITSTATUS(status)==0);
 }
 sigset_t before{},after{};assert(pthread_sigmask(SIG_BLOCK,nullptr,&before)==0);
 {mister::daemon::ShutdownSignals disabled(false);assert(!disabled.enabled()&&disabled.error().ok());}
 assert(pthread_sigmask(SIG_BLOCK,nullptr,&after)==0);
 assert(sigismember(&before,SIGTERM)==sigismember(&after,SIGTERM));
 assert(sigismember(&before,SIGINT)==sigismember(&after,SIGINT));
}


// The once-a-second idle health re-read costs GP and I2C reads, and a lost
// scanout costs a whole reprogram of the FPGA and the video path. The agent
// polls status about every 25 ms, so neither may be on a status caller's
// round trip: the reply leaves the socket first, and the check runs only
// afterwards. Composing the reply is not sending it, so this test holds the
// health call open and insists the reply has already arrived.
void TestStatusReplyIsSentBeforeIdleDisplayHealth()
{
 using namespace mister::daemon;
 TempDirectory temporary;Fixture fixture;fixture.Start();
 assert(fixture.runtime.ConfigureMenuPackage("/menu",kPackageId).ok());
 // The expensive case, and the one the latency argument is really about: the
 // check reports a lost scanout, which reprograms idle through the bounded
 // menu failure path. It is armed before any connection exists, so no
 // hardware field is written while a connection thread reads it.
 fixture.hardware.check_idle_display_result=
  {mister::ErrorCode::io_failed,"menu scanout is disabled","menu"};
 std::mutex mutex;std::condition_variable condition;
 unsigned entered=0;bool released=false;
 // A health call that does not return until this test lets it: a reply that
 // waits for the check never arrives at all, which is the latency fenced off
 // here in its clearest form.
 fixture.hardware.on_check_idle_display=[&]() {
  std::unique_lock<std::mutex> lock(mutex);
  ++entered;condition.notify_all();
  condition.wait(lock,[&]() {return released;});
 };
 const auto path=temporary.Entry("runtime.sock");RunningServer server(fixture.runtime,path);
 const int socket=Connect(path);
 const auto deadline=std::chrono::steady_clock::now()+std::chrono::seconds(2);
 assert(SendFrame(socket,kStatus,-1,deadline).ok());
 ReceivedFrame reply;const auto sent=std::chrono::steady_clock::now();
 // On a build that runs the check before the send, nothing arrives here:
 // the blocked check holds the reply until this deadline expires.
 assert(ReceiveFrame(socket,deadline,&reply).ok());
 assert(std::chrono::steady_clock::now()-sent<std::chrono::seconds(1));
 Contains(reply.line,"\"ok\":true");
 // The reply was answered with the check still inside the hardware, before
 // any of the reprogram it costs. Only one status is ever in flight here, so
 // nothing else can have paced this call or be fenced out by it.
 {
  std::unique_lock<std::mutex> lock(mutex);
  assert(condition.wait_for(lock,std::chrono::seconds(2),[&]() {return entered>=1;}));
  released=true;
 }
 condition.notify_all();
 assert(fixture.log.WaitFor("menu_display_health","failure"));
 assert(close(socket)==0);
}

void TestHdmiPrShellSocketLifecycleAndTier2Handoff()
{
	using namespace mister::daemon;
	TempDirectory temporary;
	Fixture fixture;
	fixture.hardware.hdmi_pr_shell_status.supported = true;
	fixture.Start();
	const auto path = temporary.Entry("runtime.sock");
	RunningServer server(fixture.runtime, path);

	auto rpc = [&](const std::string& req) -> ReceivedFrame {
		const int sock = Connect(path);
		const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(2);
		assert(SendFrame(sock, req, -1, deadline).ok());
		ReceivedFrame reply;
		assert(ReceiveFrame(sock, deadline, &reply).ok());
		assert(close(sock) == 0);
		return reply;
	};

	auto r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_status"})");
	Contains(r.line, "\"ok\":true");
	Contains(r.line, "\"hdmi_pr_shell\":{\"supported\":true,\"active\":false");

	r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_start","bundle_path":"/tmp/pr-shell","package_id":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"})");
	Contains(r.line, "\"ok\":true");
	Contains(r.line, "\"active\":true");
	Contains(r.line, "\"package_id\":\"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc\"");
	Contains(r.line, "\"active_persona\":\"idle\"");

	r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"486sx","requires_hps_window":true})");
	Contains(r.line, "\"ok\":true");
	Contains(r.line, "\"state\":\"running_development\"");
	Contains(r.line, "\"active_persona\":\"486sx\"");
	Contains(r.line, "\"window_open\":true");
	Contains(r.line, "\"fes.mouse.relative\"");
	Contains(r.line, "\"generation\":1");

	r = rpc(R"({"protocol":2,"operation":"send_mouse_relative","package_id":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","expected_generation":1,"dx":5,"dy":-3,"buttons":1})");
	Contains(r.line, "\"ok\":true");
	assert(fixture.hardware.mouse_calls == 1);

	r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"zx81","requires_hps_window":false})");
	Contains(r.line, "\"ok\":true");
	Contains(r.line, "\"generation\":2");
	Contains(r.line, "\"fes.keyboard.hid\"");
	r = rpc(R"({"protocol":2,"operation":"set_keyboard_hid","runtime_instance":")" + fixture.runtime.status().runtime_instance + R"(","package_id":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","expected_generation":2,"rows":[0,2,0,0,0,0,0,0,0]})");
	Contains(r.line, "\"ok\":true");
	assert(fixture.hardware.keyboard_hid_calls == 1);
	r = rpc(R"({"protocol":2,"operation":"set_controller","package_id":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","expected_generation":2,"port":0,"buttons":16,"keypad":0})");
	Contains(r.line, "\"ok\":true");
	assert(fixture.hardware.controller_calls == 1);

	r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_stop_to_idle"})");
	Contains(r.line, "\"ok\":true");
	Contains(r.line, "\"state\":\"idle\"");
	Contains(r.line, "\"active_persona\":\"idle\"");
	Contains(r.line, "\"window_open\":false");

	// Tier-1 -> Tier-2 handoff via LoadCore tears down the shell before loading core.
	r = rpc(kLoad);
	Contains(r.line, "\"ok\":true");
	assert(fixture.hardware.hdmi_pr_shell_shutdown_calls == 1);
	assert(fixture.hardware.core_calls == 1);

	r = rpc(kStop);
	Contains(r.line, "\"ok\":true");

	r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_start","bundle_path":"/tmp/pr-shell"})");
	Contains(r.line, "\"ok\":true");
	r = rpc(R"({"protocol":2,"operation":"hdmi_pr_shell_shutdown"})");
	Contains(r.line, "\"ok\":true");
	Contains(r.line, "\"active\":false");
}

int main()
{
	TestWaitForEofDeadline();
 TestCleanShutdownSignals();
 TestStatusReplyIsSentBeforeIdleDisplayHealth();
 TestSessionDescriptorExchangeDoesNotFollowReopenedPlane();
 TestMenuPatternClientAgainstDaemon();
 TestMenuMultipleAndTruncatedDescriptorsClose();
 TestDreamcastFrameExchange();
 TestCaptureFrameSocketExchange();
 TestCaptureAudioSocketExchange();
 TestMenuGrantAndSlotExchange();
 TestMenuBlitterGrantTakesCpuCommitsUntilAList();
 TestMenuPreparationDeadlineAndCommitDisconnect();
#if defined(__linux__)
	TestSst1StageChecksDescriptors();
	TestSst1StatusKeepsProtocolShape();
#endif
	TestIdleStopAcknowledgesSaveAdmissionFailure();
	TestStartupStatusReturnsIdle();
	TestOneRequestGetsOneNewlineResponseAndEof();
	TestSecondRequestOnAConnectionIsNeverProcessed();
	TestIncompleteAndOversizedRequestsAreInvalidThenClose();
	TestPersistenceMutationsEmitFifoCompletionOnRejection();
	TestMutationRequestsEmitFifoConsumeAndOptionalDump();
	TestPackageDevelopmentAndStopMapIdentityAndState();
	TestProtocol2InspectionActivationDiagnosticAndBothStops();
	TestProtocol1RequestsAreRejectedWithoutMutation();
	TestInvalidProtocol2RequestKeepsTheNegotiatedEnvelope();
	TestIncompatibleInspectionIsSuccessfulAndDoesNotMutate();
	TestDecodedNulPathIsRejectedBeforeHardwareOverTheSocket();
	TestStatusFromAnotherConnectionObservesStarting();
	TestConcurrentMutationReturnsBusy();
	TestCleanupFailureReturnsRebootRequiredIdleFailed();
	TestProtocol2PublishesRuntimeRecoveryPhase();
	TestSocketStopThenImmediateRelaunchUsesANewGeneration();
	TestSocketStatusObservesAsynchronousInputFaultCleanup();
	TestRetiredLaunchAndUnprofiledRBFDoNotReplacePackage();
	TestReconstructedRuntimeDoesNotPreserveAGame();
	TestLostLaunchResponseIsReconciledByStatus();
	TestRequestStopWaitsAndRemovesOnlyItsOwnSocket();
	TestRequestStopPreventsListenerDescriptorReuseUntilServeReturns();
	TestSecondServerRefusesToStealLiveListener();
	TestFullBacklogLiveOwnerProbeDoesNotBlock();
	TestConfirmedStaleSocketIsRemovedAndReboundOnce();
	TestSocketPackageLoadEmitsDirectRuntimeIdentityAndPhases();
	TestOversizedVersionUsesBoundedValidFallback();
	TestOversizedHardwareErrorUsesBoundedValidFallback();
	TestDevelopmentInventsNoIdentityAndStderrEscapesFields();
	TestComputerOperationsDispatchThroughController();
	TestHdmiPrShellSocketLifecycleAndTier2Handoff();
	puts("daemon_server_test: 39 passed");
	return 0;
}
