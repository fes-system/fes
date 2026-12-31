// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include <assert.h>
#include <algorithm>
#include <unistd.h>

#include <fstream>
#include <iostream>
#include <limits>
#include <string>
#include <vector>

#include "daemon/json.hpp"
#include "native/pc386_machine.hpp"
#include "daemon/protocol.hpp"
#include "native/core_package.hpp"
#include "native/sha256.hpp"

namespace {

using mister::Error;
using mister::ErrorCode;
using mister::Execution;
using mister::State;
using mister::Status;
using mister::daemon::Operation;
using mister::daemon::ParseRequest;
using mister::daemon::Request;

std::vector<std::string> ReadLines(const std::string& path)
{
	std::ifstream fixture(path);
	assert(fixture.good());
	std::vector<std::string> lines;
	std::string line;
	while (std::getline(fixture, line)) lines.push_back(line);
	return lines;
}

Error Parse(const std::string& text, Request* request)
{
	return ParseRequest(text, request);
}

void ExpectError(const std::string& text, ErrorCode code)
{
	Request request;
	assert(Parse(text, &request).code == code);
}

void TestCaptureFrameProtocol()
{
	Request parsed;
	assert(Parse(R"({"protocol":2,"operation":"capture_frame"})", &parsed).ok());
	assert(parsed.operation == Operation::capture_frame &&
		parsed.capture_source == mister::FrameCaptureSource::auto_select);
	assert(Parse(R"({"protocol":2,"operation":"capture_frame","source":"raw"})", &parsed).ok());
	assert(parsed.capture_source == mister::FrameCaptureSource::raw);
	assert(Parse(R"({"protocol":2,"operation":"capture_frame","source":"display"})", &parsed).ok());
	assert(parsed.capture_source == mister::FrameCaptureSource::display);
	assert(Parse(R"({"protocol":2,"operation":"capture_frame","source":"auto"})", &parsed).ok());
	assert(parsed.capture_source == mister::FrameCaptureSource::auto_select);
	ExpectError(R"({"protocol":2,"operation":"capture_frame","source":"menu"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"capture_frame","source":1})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"capture_frame","extra":true})", ErrorCode::invalid_request);

	Status current;
	mister::daemon::FrameCaptureReply reply;
	reply.source = "raw";
	reply.capture_format = "fvi1";
	reply.width = 320;
	reply.height = 200;
	reply.stride = 960;
	reply.byte_count = 192000;
	reply.sequence = 42;
	reply.monotonic_ns = 987654321ull;
	const auto encoded = mister::daemon::EncodeResponse(2, true, current, "test",
		nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &reply);
	assert(encoded.find(R"("frame_capture":{"source":"raw","capture_format":"fvi1","pixel_format":"rgb24","width":320,"height":200,"stride":960,"byte_count":192000,"sequence":42,"monotonic_ns":987654321})") != std::string::npos);
}

void TestCaptureAudioProtocol()
{
	Request parsed;
	assert(Parse(R"({"protocol":2,"operation":"capture_audio"})", &parsed).ok());
	assert(parsed.operation == Operation::capture_audio && parsed.audio_after_seq == 0);
	assert(Parse(R"({"protocol":2,"operation":"capture_audio","after_seq":17})", &parsed).ok());
	assert(parsed.audio_after_seq == 17);
	ExpectError(R"({"protocol":2,"operation":"capture_audio","after_seq":-1})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"capture_audio","after_seq":"1"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"capture_audio","extra":true})", ErrorCode::invalid_request);

	Status current;
	mister::daemon::AudioCaptureReply reply;
	reply.source = "silence";
	reply.sample_rate = 48000;
	reply.channels = 2;
	reply.frames = 960;
	reply.byte_count = 3840;
	reply.first_sequence = 8;
	reply.sequence = 9;
	reply.monotonic_ns = 123456789ull;
	const auto encoded = mister::daemon::EncodeResponse(2, true, current, "test",
		nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &reply);
	assert(encoded.find(R"("audio_capture":{"source":"silence","sample_rate":48000,"channels":2,"sample_format":"s16le","frames":960,"byte_count":3840,"first_sequence":8,"sequence":9,"monotonic_ns":123456789})") != std::string::npos);
}

void TestNativeCaptureProtocol()
{
	const std::string id(64,'a'), package(64,'b'), ticket(64,'c');
	const std::string fields = "\",\"capture_id\":\"" + id + "\",\"package_id\":\"" + package +
		"\",\"core_generation\":7,\"runtime_instance\":\"" + std::string(32,'d') + "\"";
	const auto start = "{\"protocol\":2,\"operation\":\"native_capture_start" + fields;
	const auto endpoint = ",\"address\":\"192.168.1.14\",\"port\":5,\"ticket\":\"" + ticket + "\"}";
	Request parsed;
	assert(Parse(start + endpoint, &parsed).ok());
	assert(parsed.operation == Operation::native_capture && parsed.capture.address == "192.168.1.14" &&
		parsed.capture.id == id && parsed.capture.generation == 7 && parsed.capture.port == 5 && parsed.capture.ticket == ticket);
	ExpectError(start + "}", ErrorCode::invalid_request);
	ExpectError(start + ",\"address\":\"192.168.1.14\",\"port\":65536,\"ticket\":\"" + ticket + "\"}", ErrorCode::invalid_request);
	for (const std::string name : {"status", "stop", "abort"}) {
		auto bound = "{\"protocol\":2,\"operation\":\"native_capture_" + name + fields;
		assert(Parse(bound + "}", &parsed).ok() && parsed.capture.port == 0 && parsed.capture.ticket.empty());
		ExpectError(bound + endpoint, ErrorCode::invalid_request);
	}
	Status current;
	mister::NativeCaptureStatus capture{id, "failed", "capture reader exited 19"};
	auto result = mister::daemon::EncodeResponse(2,true,current,"test",nullptr,nullptr,nullptr,nullptr,&capture);
	assert(result.find("\"capture_id\":\"" + id + "\"") != std::string::npos);
	assert(result.find("\"capture_state\":\"failed\",\"capture_error\":\"capture reader exited 19\"") != std::string::npos);
	capture = {id,"complete",{}};
	result = mister::daemon::EncodeResponse(2,true,current,"test",nullptr,nullptr,nullptr,nullptr,&capture);
	assert(result.find("\"capture_error\":") == std::string::npos);
}

void TestControllerSnapshotRequest()
{
	const std::string prefix = "{\"protocol\":2,\"operation\":\"set_controller\",\"package_id\":\"" + std::string(64, 'a') + "\",\"expected_generation\":7,";
	Request request;
	assert(Parse(prefix + "\"port\":1,\"buttons\":4095,\"keypad\":4095}", &request).ok());
	assert(request.operation == Operation::set_controller && request.controller_port == 1);
	assert(request.controller_buttons == 4095 && request.controller_keypad == 4095);
	assert(request.expected_generation == 7);
	for (const auto& fields : {"\"port\":2,\"buttons\":0,\"keypad\":0}",
		"\"port\":0,\"buttons\":4096,\"keypad\":0}",
		"\"port\":0,\"buttons\":0,\"keypad\":4096}",
		"\"port\":-1,\"buttons\":0,\"keypad\":0}",
		"\"port\":0,\"buttons\":0}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"extra\":1}"})
		ExpectError(prefix + fields, ErrorCode::invalid_request);
	// axes makes it a snapshot with sticks: four values, and buttons up to bit 15.
	assert(!request.controller_analog);
	Request analog;
	assert(Parse(prefix + "\"port\":1,\"buttons\":65535,\"keypad\":0,\"axes\":[32767,-32767,0,-1]}", &analog).ok());
	assert(analog.operation == Operation::set_controller && analog.controller_analog);
	assert(analog.controller_port == 1 && analog.controller_buttons == 65535 && analog.controller_keypad == 0);
	assert((analog.controller_axes == mister::ControllerAxes{32767, -32767, 0, -1}));
	for (const auto& fields : {"\"port\":0,\"buttons\":65536,\"keypad\":0,\"axes\":[0,0,0,0]}",
		"\"port\":0,\"buttons\":0,\"keypad\":1,\"axes\":[0,0,0,0]}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"axes\":[0,0,0]}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"axes\":[0,0,0,0,0]}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"axes\":[0,0,0,32768]}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"axes\":[-32768,0,0,0]}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"axes\":[0,0,0,\"1\"]}",
		"\"port\":0,\"buttons\":0,\"keypad\":0,\"axes\":7}"})
		ExpectError(prefix + fields, ErrorCode::invalid_request);
}



mister::CoreDescriptor FixtureDescriptor()
{
	mister::CoreDescriptor descriptor;
	descriptor.format = 2;
	descriptor.core = {"fes.pong", "FES Pong",
		"Synthetic test-only core bundle fixture; never deploy.", "0.1.0", ""};
	descriptor.target = {"de10_nano", "5CSEBA6U23I7", "fes-gp-v1"};
	descriptor.payload = {"core.rbf", 12,
		"e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1"};
	descriptor.abi = {"fes.simple-game", 1, 0};
	descriptor.interfaces = {
		{"fes.gamepad", 1, 0, true},
		{"fes.video.fixed-720p60", 1, 0, true}};
	descriptor.build = {"0123456789abcdef0123456789abcdef",
		"https://example.invalid/fes-pong",
		"1111111111111111111111111111111111111111",
		"2222222222222222222222222222222222222222222222222222222222222222",
		"synthetic fixture generator 1.0 (test-only)"};
	return descriptor;
}

mister::Capabilities FixtureCapabilities()
{
	mister::Capabilities capabilities;
	capabilities.programming_profiles = {
		"development-contained-v1", "fes-gp-v1"};
	capabilities.abis = {
		{"fes.simple-game", 1, 0,
			{{"fes.gamepad", 1, 0},
			 {"fes.video.fixed-720p60", 1, 0}}}};
	return capabilities;
}

void TestProtocol2GoldenRequestsAndResponses()
{
	const std::vector<std::string> lines =
		ReadLines("tests/fixtures/protocol-v2.jsonl");
	assert(lines.size() == 10);
	Request request;
	assert(Parse(lines[0], &request).ok());
	assert(request.protocol == 2 && request.operation == Operation::status);
	assert(Parse(R"({"protocol":2,"operation":"sst1_status"})", &request).ok());
	assert(request.operation == Operation::sst1_status);
	const auto stage = R"({"protocol":2,"operation":"sst1_stage","runtime_instance":")" +
		std::string(32,'b') + R"(","package_id":")" + std::string(64,'a') + R"(","expected_generation":17)";
	assert(Parse(stage + "}", &request).ok());
	assert(request.operation == Operation::sst1_stage && request.expected_generation == 17);
	assert(!Parse(stage + R"(,"offset":0})", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"sst1_stage"})", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"sst1_status","extra":0})", &request).ok());
	assert(Parse(lines[2], &request).ok());
	assert(request.operation == Operation::inspect_core);
	assert(request.package_path ==
		"/tmp/fogcast-development/core-packages/fixture");
	assert(request.package_id ==
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0");
	assert(Parse(lines[4], &request).ok());
	assert(request.operation == Operation::load_core);
	assert(Parse(lines[6], &request).ok());
	assert(request.operation == Operation::load_development_rbf);
	assert(request.programming_profile == "development-contained-v1");
	assert(Parse(lines[8], &request).ok() && request.operation == Operation::stop);

	Status status;
	status.state = State::idle;
	status.capabilities = FixtureCapabilities();
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == lines[1]);

	mister::CorePackageInspection inspection;
	inspection.package_id = request.package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	inspection.descriptor = FixtureDescriptor();
	inspection.compatible = true;
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture", &inspection) ==
		lines[3]);

	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.pong";
	status.generation = 1;
	status.active_package.package_id = inspection.package_id;
	status.active_package.descriptor = inspection.descriptor;
	status.active_package.observed.abi = {"fes.simple-game", 1, 0};
	status.active_package.observed.build_id =
		"0123456789abcdef0123456789abcdef";
	status.capabilities.active_interfaces = {
		{"fes.gamepad", 1, 0}, {"fes.video.fixed-720p60", 1, 0}};
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == lines[5]);

	status.core.clear();
	status.generation = 2;
	status.active_package = {};
	status.capabilities.active_interfaces.clear();
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == lines[7]);
	status = {};
	status.state = State::idle;
	status.capabilities = FixtureCapabilities();
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == lines[9]);
}

void TestProtocolResponseEdgeFixtures()
{
	Status status;
	const std::vector<std::string> edges =
		ReadLines("tests/fixtures/protocol-v2-edge-responses.jsonl");
	assert(edges.size() == 5);
	status = {};
	status.state = State::idle;
	status.capabilities = FixtureCapabilities();
	mister::CorePackageInspection inspection;
	inspection.package_id =
		"b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0";
	inspection.descriptor = FixtureDescriptor();
	inspection.compatibility_error = {ErrorCode::unsupported_abi,
		"incompatible core package: ABI driver is unavailable", "compatibility"};
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture", &inspection) ==
		edges[0]);
	status.error = {ErrorCode::unsupported_target, "unsupported board",
		"compatibility", "de10_nano", "vendor.board"};
	assert(mister::daemon::EncodeResponse(2, false, status, "fixture") == edges[1]);
	status.error = {ErrorCode::invalid_package,
		"package identity mismatch", "admission"};
	assert(mister::daemon::EncodeResponse(2, false, status, "fixture") == edges[2]);

	status = {};
	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.pong";
	status.generation = 9;
	status.capabilities = FixtureCapabilities();
	status.active_package.package_id = inspection.package_id;
	status.active_package.descriptor = FixtureDescriptor();
 status.active_package.observed = {{"fes.simple-game", 1, 0}, "0123456789abcdef0123456789abcdef"};
 status.capabilities.active_interfaces = {{"fes.gamepad", 1, 0}, {"fes.video.fixed-720p60", 1, 0}};
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == edges[3]);
	status = {};
	status.state = State::running_development;
	status.execution = Execution::development;
	status.capabilities = FixtureCapabilities();
	status.generation = std::numeric_limits<std::uint64_t>::max();
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == edges[4]);
}

void TestProtocol2RequestBoundaries()
{
	const std::string id(64, 'a');
	const std::vector<std::string> invalid = {
		"{\"protocol\":2,\"operation\":\"inspect_core\",\"package_id\":\"" + id + "\"}",
		"{\"protocol\":2,\"operation\":\"inspect_core\",\"package_path\":3,\"package_id\":\"" + id + "\"}",
		"{\"protocol\":2,\"operation\":\"inspect_core\",\"package_path\":\"relative\",\"package_id\":\"" + id + "\"}",
		"{\"protocol\":2,\"operation\":\"inspect_core\",\"package_path\":\"/tmp/x\\u0000y\",\"package_id\":\"" + id + "\"}",
		"{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"/tmp/x\",\"package_id\":\"abc\"}",
		"{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"/tmp/x\",\"package_id\":\"" + std::string(64, 'A') + "\"}",
		"{\"protocol\":2,\"operation\":\"load_development_rbf\",\"rbf\":\"/tmp/core.rbf\"}",
		"{\"protocol\":2,\"operation\":\"load_development_rbf\",\"rbf\":\"/tmp/core.rbf\",\"programming_profile\":3}",
		"{\"protocol\":2,\"operation\":\"load_development_rbf\",\"rbf\":\"/tmp/core.rbf\",\"programming_profile\":\"mister-v1\"}",
		"{\"protocol\":2,\"operation\":\"load_development_rbf\",\"rbf\":\"relative\",\"programming_profile\":\"development-contained-v1\"}"};
	for (const std::string& request : invalid)
		ExpectError(request, ErrorCode::invalid_request);
}



void TestJsonAcceptedValueKinds()
{
	mister::daemon::json::Value value;
	std::string message;
	assert(mister::daemon::json::Parse("{\"text\":\"\\u00e9\",\"integer\":-3,\"boolean\":false,\"nothing\":null}", &value, &message));
	assert(value.object.size() == 4);
	assert(value.object[0].second.string_value == "\xc3\xa9");
	assert(!mister::daemon::json::Parse(std::string(65537, ' '), &value, &message));
}


void TestSyntaxAndShapeFailures()
{
	ExpectError("{\"protocol\":1,\"protocol\":1,\"operation\":\"status\"}", ErrorCode::invalid_request);
	ExpectError("[]", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":1,\"operation\":\"status\",\"x\":1.1}", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":1,\"operation\":\"status\"} trailing", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":1,\"operation\":\"status\\q\"}", ErrorCode::invalid_request);
	ExpectError(std::string("{\"protocol\":1,\"operation\":\"") + static_cast<char>(0xff) + "\"}", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":1,\"operation\":\"status\",\"x\":{\"a\":{\"b\":{\"c\":{\"d\":1}}}}}", ErrorCode::invalid_request);
}





void TestErrorCodeNames()
{
	const ErrorCode codes[] = {
		ErrorCode::invalid_request, ErrorCode::unsupported_protocol,
		ErrorCode::unknown_system, ErrorCode::missing_media, ErrorCode::busy,
		ErrorCode::program_failed, ErrorCode::core_mismatch,
		ErrorCode::io_failed, ErrorCode::idle_failed,
	};
	const char* names[] = {
		"invalid_request", "unsupported_protocol", "unknown_system", "missing_media",
		"busy", "program_failed", "core_mismatch", "io_failed", "idle_failed",
	};
	for (std::size_t index = 0; index < sizeof(codes) / sizeof(codes[0]); ++index) {
		Status status;
		status.error = {codes[index], "failure"};
		const std::string encoded = mister::daemon::EncodeResponse(2, false, status, "version");
		assert(encoded.find(std::string("\"code\":\"") + names[index] + "\"") != std::string::npos);
	}
}

void TestStatusErrorIsIndependentOfResponseOk()
{
	Status status;
	status.state = State::idle;
	status.execution = Execution::none;
	status.error = {ErrorCode::io_failed, "prior failure"};
	const std::string response = mister::daemon::EncodeResponse(2, true, status, "version");
	assert(response.find("\"ok\":true") != std::string::npos);
	assert(response.find("\"error\":{\"code\":\"io_failed\",\"message\":\"prior failure\",\"phase\":\"lifecycle\"}") != std::string::npos);
}


// A running pc386 package with its fixed disk bound to a game.
mister::Status Pc386RunningStatus()
{
	mister::Status status;
	status.state = mister::State::running_development;
	status.execution = mister::Execution::development;
	status.core = "fes.pc386";
	status.generation = 1;
	status.capabilities.programming_profiles = {"development-contained-v1", "fes-gp-v1"};
	const std::vector<mister::SupportedInterface> computer_10_interfaces = {
		{"fes.audio.pcm-s16-stereo-48k", 1, 0}, {"fes.expansion.apple2-bus", 1, 0},
		{"fes.expansion.atari-st-bus", 1, 0}, {"fes.expansion.c64-bus", 1, 0},
		{"fes.gamepad.ports", 1, 0}, {"fes.keyboard.hid", 1, 0},
		{"fes.media.apple2-floppy", 1, 0}, {"fes.media.atari-st-floppy", 1, 0},
		{"fes.media.atari-st-floppy-geometry", 1, 0}, {"fes.media.atari-st-floppy-write", 1, 0},
		{"fes.media.c64-disk", 1, 0}, {"fes.media.spectrum-disk", 1, 0},
		{"fes.media.spectrum-snapshot", 1, 0}, {"fes.media.spectrum-snapshot-128", 1, 0},
		{"fes.media.spectrum-snapshot-plus3", 1, 0}, {"fes.media.spectrum-tape", 2, 0},
		{"fes.media.zx81-tape", 1, 0}, {"fes.media.zx81-tape-write", 1, 0},
		{"fes.memory.hps-ddr", 1, 0}, {"fes.mouse.relative", 1, 0},
		{"fes.video.fixed-720p60", 1, 0}};
	std::vector<mister::SupportedInterface> computer_11_interfaces = computer_10_interfaces;
	computer_11_interfaces.insert(computer_11_interfaces.end(), {
		{"fes.media.ata-disk", 1, 0}, {"fes.pc386.machine", 1, 0},
		{"fes.persistence.words", 1, 0}, {"fes.rtc.wall-clock", 1, 0}});
	std::sort(computer_11_interfaces.begin(), computer_11_interfaces.end(),
		[](const auto& a, const auto& b) { return a.id < b.id; });
	status.capabilities.abis = {
		{"fes.computer", 1, 0, computer_10_interfaces},
		{"fes.computer", 1, 1, computer_11_interfaces}};
	status.capabilities.active_interfaces = {{"fes.media.ata-disk", 1, 0}, {"fes.memory.hps-ddr", 1, 0},
		{"fes.video.fixed-720p60", 1, 0}};
	mister::MediaUnitCapability unit;
	unit.unit = 0;
	unit.interface = {"fes.media.ata-disk", 1, 0};
	unit.min_bytes = 1048576;
	unit.max_bytes = 134217728;
	unit.chunk_bytes = 65536;
	unit.state = mister::MediaUnitState::ready;
	unit.saveable = false;
	unit.persistence_mode = "persistent";
	unit.game_id = "ultima-vi";
	unit.base_media_id = std::string(64, 'c');
	unit.revision = "absent";
	status.capabilities.media_units = {unit};
	status.core_data.mode = "persistent";
	status.active_package.package_id = std::string(64, 'a');
	auto& d = status.active_package.descriptor;
	d.format = 2;
	d.core = {"fes.pc386", "FES pc386", "Synthetic test-only core bundle fixture; never deploy.", "0.1.0", ""};
	d.target = {"de10_nano", "5CSEBA6U23I7", "fes-gp-v1"};
	d.payload = {"core.rbf", 12, "e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1"};
	d.abi = {"fes.computer", 1, 1};
	d.interfaces = {{"fes.video.fixed-720p60", 1, 0, true}, {"fes.memory.hps-ddr", 1, 0, true},
		{"fes.media.ata-disk", 1, 0, true}};
	d.build = {"0123456789abcdef0123456789abcdef", "https://example.invalid/fes-pc386",
		"1111111111111111111111111111111111111111",
		"2222222222222222222222222222222222222222222222222222222222222222",
		"synthetic fixture generator 1.0 (test-only)"};
	status.active_package.observed = {d.abi, d.build.id};
	return status;
}

mister::Status Pc386EmptyDiskStatus()
{
	auto status = Pc386RunningStatus();
	auto& unit = status.capabilities.media_units.front();
	unit.state = mister::MediaUnitState::empty;
	unit.persistence_mode.clear();
	unit.game_id.clear();
	unit.base_media_id.clear();
	unit.revision.clear();
	return status;
}

// fes.pc386: a per-game record keyed by game_id, and machine settings in
// place of Pong's paddle speed. The response lines are the agent's fixture.
void TestPc386CoreDataProtocol()
{
	const std::string fields = "\"package_path\":\"/tmp/p\",\"package_id\":\"" +
		std::string(64, 'a') + "\",\"data_root\":\"/tmp/data\"";
	Request request;
	for (const auto* operation : {"load_library_core", "inspect_core_data"}) {
		assert(Parse("{\"protocol\":2,\"operation\":\"" + std::string(operation) + "\"," + fields +
			",\"game_id\":\"ultima-vi\"}", &request).ok());
		assert(request.game_id == "ultima-vi");
		for (const auto* game : {"\"\"", "\"Ultima\"", "\"-vi\"", "\"a--b\"", "7"})
			assert(!Parse("{\"protocol\":2,\"operation\":\"" + std::string(operation) + "\"," + fields +
				",\"game_id\":" + game + "}", &request).ok());
		assert(!Parse("{\"protocol\":2,\"operation\":\"" + std::string(operation) + "\"," + fields +
			",\"machine\":{}}", &request).ok());
	}
	const std::string update = "{\"protocol\":2,\"operation\":\"update_core_settings\"," + fields +
		",\"game_id\":\"ultima-vi\",\"expected_revision\":\"absent\",\"machine\":";
	const std::string machine = "{\"preset\":3,\"frequency\":250,\"code_profile\":1,\"turbo\":0,"
		"\"sb_base\":576,\"sb_irq\":5,\"sb_dma\":1}";
	assert(Parse(update + machine + "}", &request).ok());
	assert(request.operation == Operation::update_core_settings && request.settings.pc386 &&
		request.game_id == "ultima-vi" && request.settings.machine.preset == 3 &&
		request.settings.machine.frequency == 250 && request.settings.machine.sb_base == 576 &&
		request.settings.machine.sb_irq == 5 && request.settings.machine.gameport == 0);
	assert(Parse(update + machine.substr(0, machine.size() - 1) + ",\"gameport\":2}}", &request).ok());
	assert(request.settings.machine.gameport == 2);
	assert(!Parse(update + machine.substr(0, machine.size() - 1) + ",\"gameport\":65536}}", &request).ok());
	// The record checks value sets; the wire takes any 16-bit word, exact keys only.
	assert(!Parse(update + "{\"preset\":3}}", &request).ok());
	assert(!Parse(update + machine.substr(0, machine.size() - 1) + ",\"extra\":1}}", &request).ok());
	assert(!Parse(update + "{\"preset\":65536,\"frequency\":0,\"code_profile\":0,\"turbo\":0,"
		"\"sb_base\":544,\"sb_irq\":7,\"sb_dma\":1}}", &request).ok());
	assert(!Parse(update + machine + ",\"paddle_speed\":1}", &request).ok());

	// load_library_core binds an ATA disk to its game.
	const std::string disk = ",\"game_id\":\"ultima-vi\",\"ata_disk\":{\"path\":\"/media/fat/fogcast/disk-images/a.img\","
		"\"size\":2098688,\"base_media_id\":\"" + std::string(64, 'c') + "\",\"data_root\":"
		"\"/media/fat/fogcast/core-data/media\",\"cylinders\":4,\"heads\":16,\"sectors_per_track\":63";
	const std::string load = "{\"protocol\":2,\"operation\":\"load_library_core\"," + fields;
	assert(Parse(load + disk + "}}", &request).ok() && request.has_ata_disk);
	assert(request.ata_disk.size == 2098688 && request.ata_disk.cylinders == 4 && request.ata_disk.heads == 16 &&
		request.ata_disk.sectors_per_track == 63 && request.ata_disk.translation == 0 &&
		request.ata_disk.base_media_id == std::string(64, 'c') &&
		request.ata_disk.data_root == "/media/fat/fogcast/core-data/media");
	// 2 GiB DE25 paged ATA disk with BIOS LARGE translation (2).
	const std::string disk_2g = ",\"game_id\":\"doom-2g\",\"ata_disk\":{\"path\":\"/media/fat/fogcast/disk-images/b.img\","
		"\"size\":2147483648,\"base_media_id\":\"" + std::string(64, 'c') + "\",\"data_root\":"
		"\"/media/fat/fogcast/core-data/media\",\"cylinders\":4161,\"heads\":16,\"sectors_per_track\":63,"
		"\"translation\":2";
	assert(Parse(load + disk_2g + "}}", &request).ok() && request.has_ata_disk);
	assert(request.ata_disk.size == 0x80000000u && request.ata_disk.cylinders == 4161 &&
		request.ata_disk.heads == 16 && request.ata_disk.sectors_per_track == 63 &&
		request.ata_disk.translation == 2);
	// A hard disk past 4 GiB with more than 16,383 cylinders.
	std::string disk_10g = disk_2g;
	disk_10g.replace(disk_10g.find("2147483648"), 10, "10277535744");
	disk_10g.replace(disk_10g.find("4161"), 4, "19914");
	assert(Parse(load + disk_10g + "}}", &request).ok() && request.ata_disk.size == 10277535744ull &&
		request.ata_disk.cylinders == 19914);
	for (const auto& bad : {std::string("\"cylinders\":5"), std::string("\"heads\":17"),
		std::string("\"sectors_per_track\":0"), std::string("\"size\":2098689"), std::string("\"size\":524288"),
		std::string("\"size\":137438953472"), std::string("\"translation\":4"), std::string("\"extra\":1")}) {
		std::string changed = disk;
		const auto key = bad.substr(0, bad.find(':') + 1);
		const auto at = changed.find(key);
		if (at == std::string::npos) changed += "," + bad;
		else changed.replace(at, changed.find_first_of(",}", at) - at, bad);
		assert(!Parse(load + changed + "}}", &request).ok());
	}
	// The disk needs the request's game and is a launch field only.
	assert(!Parse(load + disk.substr(disk.find(",\"ata_disk\"")) + "}}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_core_data\"," + fields + disk + "}}", &request).ok());
	// load_library_core's launch disks for A: (unit 1) and B: (unit 2).
	const auto Floppy = [](int unit, int size, const std::string& extra) {
		return "{\"unit\":" + std::to_string(unit) + ",\"path\":\"/media/fat/fogcast/disk-images/f" +
			std::to_string(unit) + ".img\",\"size\":" + std::to_string(size) + ",\"data_root\":"
			"\"/media/fat/fogcast/core-data/media\",\"base_media_id\":\"" +
			std::string(64, 'd') + "\"" + extra + "}";
	};
	const std::string game = ",\"game_id\":\"freedos\"";
	assert(Parse(load + game + ",\"floppies\":[" + Floppy(1, 1474560, "") + "," +
		Floppy(2, 1228800, ",\"write_protected\":true") + "]}", &request).ok());
	assert(request.floppies.size() == 2 && request.floppies[0].binding.unit == 1 &&
		!request.floppies[0].binding.write_protected && request.floppies[0].size == 1474560 &&
		request.floppies[1].binding.unit == 2 && request.floppies[1].binding.write_protected &&
		request.floppies[1].binding.game_id == "freedos" && request.floppies[1].binding.base_media_id == std::string(64, 'd'));
	for (const std::string& bad : {std::string("[]"), "[" + Floppy(1, 1474560, "") + "," + Floppy(1, 737280, "") + "]",
		"[" + Floppy(1, 1474560, "") + "," + Floppy(2, 1228800, "") + "," + Floppy(2, 368640, "") + "]"})
		assert(!Parse(load + game + ",\"floppies\":" + bad + "}", &request).ok());
	for (const auto& bad : {Floppy(0, 1474560, ""), Floppy(3, 1474560, ""), Floppy(1, 1474561, ""),
		Floppy(1, 2949120 * 2, ""), Floppy(1, 1474560, ",\"write_protected\":1"), Floppy(1, 1474560, ",\"extra\":1"),
		Floppy(1, 1474560, ",\"game_id\":\"freedos\"")})
		assert(!Parse(load + game + ",\"floppies\":[" + bad + "]}", &request).ok());
	// The disks bind the request's game, which they need.
	assert(!Parse(load + ",\"floppies\":[" + Floppy(1, 1474560, "") + "]}", &request).ok());
	// A launch field only.
	assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_core_data\"," + fields + game + ",\"floppies\":[" +
		Floppy(1, 1474560, "") + "]}", &request).ok());

	// load_library_core optional MIDI synth configuration.
	assert(Parse(load + game + ",\"midi\":{\"enabled\":true,\"soundfont_path\":\"/media/fat/fogcast/soundfonts/default.sf2\"}}", &request).ok());
	assert(request.has_midi && request.midi.enabled &&
		request.midi.soundfont_path == "/media/fat/fogcast/soundfonts/default.sf2");
	assert(Parse(load + game + ",\"midi\":{\"enabled\":false}}", &request).ok());
	assert(request.has_midi && !request.midi.enabled && request.midi.soundfont_path.empty());
	assert(Parse(load + game + ",\"midi\":{}}", &request).ok());
	assert(request.has_midi && request.midi.enabled && request.midi.soundfont_path.empty());
	assert(Parse(load + game + ",\"midi\":{\"soundfont_path\":\"\"}}", &request).ok());
	assert(request.has_midi && request.midi.enabled && request.midi.soundfont_path.empty());
	for (const std::string& bad : {
		std::string("\"midi\":true"),
		std::string("\"midi\":{\"enabled\":1}"),
		std::string("\"midi\":{\"soundfont_path\":1}"),
		std::string("\"midi\":{\"soundfont_path\":\"relative.sf2\"}"),
		std::string("\"midi\":{\"extra\":true}"),
	}) {
		assert(!Parse(load + game + "," + bad + "}", &request).ok());
	}
	assert(!Parse(load + game + ",\"initial_media\":{\"path\":\"/d.img\",\"size\":368640,\"unit\":0,"
		"\"data_root\":\"/tmp/m\",\"game_id\":\"freedos\",\"base_media_id\":\"" + std::string(64, 'a') +
		"\"},\"midi\":{\"enabled\":false}}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_core_data\"," + fields + game +
		",\"midi\":{\"enabled\":false}}", &request).ok());

	// load_library_core optional serial bridge configuration.
	assert(Parse(load + game + ",\"serial\":{\"mode\":\"modem\",\"listen_port\":2323,\"turbo_baud\":true}}", &request).ok());
	assert(request.has_serial && request.serial.mode == "modem" &&
		request.serial.listen_port == 2323 && request.serial.turbo_baud);
	assert(Parse(load + game + ",\"serial\":{\"mode\":\"tcp_client\",\"remote\":\"127.0.0.1:2323\"}}", &request).ok());
	assert(request.has_serial && request.serial.mode == "tcp_client" &&
		request.serial.remote == "127.0.0.1:2323" && request.serial.listen_port == 0);
	assert(Parse(load + game + ",\"serial\":{\"mode\":\"off\"}}", &request).ok());
	assert(request.has_serial && request.serial.mode == "off");
		// load_library_core optional paravirt Ethernet configuration.
	assert(Parse(load + game + ",\"net\":{\"mode\":\"nat\",\"mac\":\"02:fe:53:11:22:33\"}}", &request).ok());
	assert(request.has_net && request.net.mode == "nat" && request.net.mac == "02:fe:53:11:22:33");
	assert(Parse(load + game + ",\"net\":{\"mode\":\"ipx_client\",\"remote\":\"127.0.0.1:213\"}}", &request).ok());
	assert(request.has_net && request.net.mode == "ipx_client" && request.net.remote == "127.0.0.1:213");
	assert(Parse(load + game + ",\"net\":{\"mode\":\"ipx_server\",\"listen_port\":2130}}", &request).ok());
	assert(request.has_net && request.net.mode == "ipx_server" && request.net.listen_port == 2130);
	assert(Parse(load + game + ",\"net\":{\"mode\":\"udp_l2\",\"listen_port\":3000,\"remote\":\"127.0.0.1:3001\"}}", &request).ok());
	assert(request.has_net && request.net.mode == "udp_l2");
	assert(Parse(load + game + ",\"net\":{\"mode\":\"off\"}}", &request).ok());
	for (const std::string& bad : {
		std::string("\"serial\":true"),
		std::string("\"serial\":{}"),
		std::string("\"serial\":{\"mode\":\"bogus\"}"),
		std::string("\"serial\":{\"mode\":\"off\",\"turbo_baud\":true}"),
		std::string("\"serial\":{\"mode\":\"tcp_client\"}"),
		std::string("\"serial\":{\"mode\":\"tcp_client\",\"remote\":\"127.0.0.1\"}"),
		std::string("\"serial\":{\"mode\":\"tcp_listen\",\"listen_port\":0}"),
		std::string("\"serial\":{\"mode\":\"modem\",\"listen_port\":70000}"),
		std::string("\"serial\":{\"mode\":\"modem\",\"extra\":1}"),
		std::string("\"net\":true"),
		std::string("\"net\":{}"),
		std::string("\"net\":{\"mode\":\"bogus\"}"),
		std::string("\"net\":{\"mode\":\"off\",\"mac\":\"02:fe:53:00:00:01\"}"),
		std::string("\"net\":{\"mode\":\"nat\",\"mac\":\"01:02:03:04:05:06\"}"),
		std::string("\"net\":{\"mode\":\"nat\",\"listen_port\":213}"),
		std::string("\"net\":{\"mode\":\"ipx_client\"}"),
		std::string("\"net\":{\"mode\":\"ipx_server\",\"listen_port\":0}"),
		std::string("\"net\":{\"mode\":\"udp_l2\",\"listen_port\":3000}"),
		std::string("\"net\":{\"mode\":\"nat\",\"extra\":1}"),
	}) {
		assert(!Parse(load + game + "," + bad + "}", &request).ok());
	}
	assert(!Parse(load + game + ",\"initial_media\":{\"path\":\"/d.img\",\"size\":368640,\"unit\":0,"
		"\"data_root\":\"/tmp/m\",\"game_id\":\"freedos\",\"base_media_id\":\"" + std::string(64, 'a') +
		"\"},\"serial\":{\"mode\":\"modem\"}}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_core_data\"," + fields + game +
		",\"serial\":{\"mode\":\"modem\"}}", &request).ok());
	assert(!Parse(load + game + ",\"initial_media\":{\"path\":\"/d.img\",\"size\":368640,\"unit\":0,"
		"\"data_root\":\"/tmp/m\",\"game_id\":\"freedos\",\"base_media_id\":\"" + std::string(64, 'a') +
		"\"},\"net\":{\"mode\":\"nat\"}}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_core_data\"," + fields + game +
		",\"net\":{\"mode\":\"nat\"}}", &request).ok());

	const std::string pcxt_update = "{\"protocol\":2,\"operation\":\"update_core_settings\"," + fields +
		",\"game_id\":\"beast-1984\",\"expected_revision\":\"absent\",\"pcxt_machine\":";
	assert(Parse(pcxt_update + "{\"video_card\":2,\"mono_tint\":2}}", &request).ok());
	assert(request.operation == Operation::update_core_settings && request.settings.pcxt && !request.settings.pc386 &&
		request.game_id == "beast-1984" && request.settings.pcxt_machine.video_card == 2 &&
		request.settings.pcxt_machine.mono_tint == 2);
	assert(!Parse(pcxt_update + "{\"video_card\":3,\"mono_tint\":0}}", &request).ok());
	assert(!Parse(pcxt_update + "{\"video_card\":1}}", &request).ok());
	assert(!Parse(pcxt_update + "{\"video_card\":1,\"mono_tint\":1},\"machine\":" + machine + "}", &request).ok());
	const std::string model_update = "{\"protocol\":2,\"operation\":\"update_core_settings\"," + fields +
		",\"game_id\":\"3d-monster-maze\",\"expected_revision\":\"absent\",\"machine_model\":";
	assert(Parse(model_update + "{\"model\":3,\"memory\":1}}", &request).ok());
	assert(request.settings.model && !request.settings.pcxt && !request.settings.pc386 &&
		request.settings.machine_model.model == 3 && request.settings.machine_model.memory == 1);
	assert(!Parse(model_update + "{\"model\":16,\"memory\":0}}", &request).ok());
	assert(!Parse(model_update + "{\"model\":1}}", &request).ok());
	assert(!Parse(model_update + "{\"model\":1,\"memory\":1},\"pcxt_machine\":{\"video_card\":1,\"mono_tint\":1}}", &request).ok());

	const std::string rom_lib = "{\"protocol\":2,\"operation\":\"load_rom_library_core\"," + fields +
		",\"game_id\":\"beast-1984\",\"firmware_path\":\"/tmp/bios.bin\",\"rom_link\":{\"rom_id\":\"pcxt-bios\","
		"\"map_sha256\":\"" + std::string(64, 'b') + "\",\"source_sha256\":\"" + std::string(64, 'c') +
		"\",\"programmed_sha256\":\"" + std::string(64, 'd') + "\",\"source_size\":73728,\"programmed_size\":1}}";
	assert(Parse(rom_lib, &request).ok() && request.operation == Operation::load_rom_library_core &&
		request.game_id == "beast-1984" && request.firmware_path == "/tmp/bios.bin");
	auto linked_lib = rom_lib;
	linked_lib.replace(linked_lib.find("firmware_path"), 13, "programmed_path");
	assert(Parse(linked_lib, &request).ok() && request.game_id == "beast-1984" && request.firmware_path.empty() &&
		request.programmed_path == "/tmp/bios.bin");
	const std::string rom_lib_media = "{\"path\":\"/disk.img\",\"size\":368640,\"unit\":0,\"data_root\":\"/tmp/media\","
		"\"game_id\":\"beast-1984\",\"base_media_id\":\"" + std::string(64, 'e') + "\"}";
	assert(Parse(rom_lib.substr(0, rom_lib.size() - 1) + ",\"initial_media\":" + rom_lib_media + "}", &request).ok() &&
		request.has_initial_media && request.initial_media.binding.game_id == "beast-1984");
	// An uploaded ROM may come with the game's hard disk and floppies.
	const std::string rom_disks = ",\"ata_disk\":{\"path\":\"/hd.img\",\"size\":2097152,\"base_media_id\":\"" +
		std::string(64, 'e') + "\",\"data_root\":\"/tmp/media\",\"cylinders\":4,\"heads\":16,\"sectors_per_track\":63}"
		",\"floppies\":[{\"unit\":1,\"path\":\"/df0.adf\",\"size\":901120,\"data_root\":\"/tmp/media\","
		"\"base_media_id\":\"" + std::string(64, 'f') + "\"}]";
	assert(Parse(rom_lib.substr(0, rom_lib.size() - 1) + rom_disks + "}", &request).ok() && request.has_ata_disk &&
		request.ata_disk.size == 2097152 && request.floppies.size() == 1 && request.floppies[0].size == 901120 &&
		request.floppies[0].binding.game_id == "beast-1984");
	assert(!Parse(rom_lib.substr(0, rom_lib.size() - 1) + rom_disks + ",\"initial_media\":" + rom_lib_media + "}", &request).ok());
	// Or with its CD.
	const std::string rom_cd = ",\"cd_image\":{\"path\":\"/disc.img\",\"size\":416937360,\"base_media_id\":\"" +
		std::string(64, 'e') + "\"}";
	assert(Parse(rom_lib.substr(0, rom_lib.size() - 1) + rom_cd + "}", &request).ok() && request.has_cd_image &&
		!request.has_ata_disk && request.cd_image.path == "/disc.img" && request.cd_image.size == 416937360);
	assert(!Parse(rom_lib.substr(0, rom_lib.size() - 1) + rom_cd + ",\"initial_media\":" + rom_lib_media + "}", &request).ok());
	// The CD of a machine with save memory names the root of its saves.
	assert(request.cd_image.data_root.empty());
	auto saving_cd = rom_lib.substr(0, rom_lib.size() - 1) + rom_cd.substr(0, rom_cd.size() - 1) + ",\"data_root\":\"/tmp/media\"}}";
	assert(Parse(saving_cd, &request).ok() && request.cd_image.data_root == "/tmp/media");
	saving_cd.replace(saving_cd.rfind("/tmp/media"), 10, "tmp/media");
	assert(!Parse(saving_cd, &request).ok());
	auto linked_cd = rom_lib.substr(0, rom_lib.size() - 1) + rom_cd + "}";
	linked_cd.replace(linked_cd.find("firmware_path"), 13, "programmed_path");
	assert(!Parse(linked_cd, &request).ok());
	auto linked_disks = rom_lib.substr(0, rom_lib.size() - 1) + rom_disks + "}";
	linked_disks.replace(linked_disks.find("firmware_path"), 13, "programmed_path");
	assert(!Parse(linked_disks, &request).ok());
	auto bad_rom_lib_media = rom_lib_media;
	bad_rom_lib_media.replace(bad_rom_lib_media.find("beast-1984"), 10, "other-game");
	assert(!Parse(rom_lib.substr(0, rom_lib.size() - 1) + ",\"initial_media\":" + bad_rom_lib_media + "}", &request).ok());

	const auto lines = ReadLines("tests/fixtures/protocol-v2-pc386-responses.jsonl");
	assert(lines.size() == 4);
	assert(lines[2].find("\"saveable\":false") != std::string::npos);
	assert(lines[3].find("\"saveable\":false") != std::string::npos);
	assert(lines[3].find("\"state\":\"empty\"") != std::string::npos);
	assert(lines[3].find("\"persistence\"") == std::string::npos);
	Status status;
	status.state = State::idle;
	status.capabilities = FixtureCapabilities();
	mister::CoreData data;
	data.package_id = std::string(64, 'a');
	data.core_id = "fes.pc386";
	data.game_id = "ultima-vi";
	data.layout = {"fes.pc386.machine", 1, 0};
	data.mode = "persistent";
	data.words = mister::native::Pc386MachineDefaults();
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture", nullptr, &data) == lines[0]);
	data.words[0] = 3;
	data.words[1] = 250;
	data.words[2] = 1;
	data.words[4] = 576;
	data.words[5] = 5;
	data.revision = std::string(64, 'b');
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture", nullptr, &data) == lines[1]);
	assert(mister::daemon::EncodeResponse(2, true, Pc386RunningStatus(), "fixture") == lines[2]);
	assert(mister::daemon::EncodeResponse(2, true, Pc386EmptyDiskStatus(), "fixture") == lines[3]);
	data.core_id = "fes.pcxt-dos";
	data.game_id = "beast-1984";
	data.layout = {"fes.pcxt.machine", 1, 0};
	data.words = {2, 1, 0, 0};
	const std::string pcxt_encoded = mister::daemon::EncodeResponse(2, true, status, "fixture", nullptr, &data);
	assert(pcxt_encoded.find(R"("game_id":"beast-1984","pcxt_machine":{"video_card":2,"mono_tint":1})") != std::string::npos);
	data.core_id = "fes.zx81";
	data.layout = {"fes.machine.model", 1, 0};
	data.words = {3, 1, 0, 0};
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture", nullptr, &data).find(
		R"("machine_model":{"model":3,"memory":1})") != std::string::npos);
}

// The record's CMOS clock: BCD or binary, 12- or 24-hour by register B, the
// century from 32h, and every field checked.
void TestPc386RecordClock()
{
	using mister::native::Pc386RecordClock;
	const auto record = [](std::vector<std::pair<unsigned, unsigned>> bytes) {
		auto words = mister::native::Pc386MachineDefaults();
		for (const auto& b : bytes) {
			auto& word = words[8 + b.first / 2];
			const unsigned shift = 8 * (b.first & 1);
			word = static_cast<std::uint16_t>((word & ~(0xffu << shift)) | (b.second << shift));
		}
		return words;
	};
	const std::vector<std::pair<unsigned, unsigned>> bcd = {{0x00, 0x59}, {0x02, 0x07}, {0x04, 0x12},
		{0x07, 0x29}, {0x08, 0x02}, {0x09, 0x28}, {0x0b, 0x02}, {0x32, 0x20}};
	std::tm time{};
	assert(Pc386RecordClock(record(bcd), &time));
	assert(time.tm_year == 128 && time.tm_mon == 1 && time.tm_mday == 29 && time.tm_hour == 12 &&
		time.tm_min == 7 && time.tm_sec == 59 && time.tm_wday == 2);  // 2028-02-29, a Tuesday
	// 12-hour form: 12 AM is hour 0, 12 PM is hour 12.
	auto twelve = bcd;
	twelve[6].second = 0x00;
	assert(Pc386RecordClock(record(twelve), &time) && time.tm_hour == 0);
	twelve[2].second = 0x92;
	assert(Pc386RecordClock(record(twelve), &time) && time.tm_hour == 12);
	const std::vector<std::pair<unsigned, unsigned>> broken[] = {
		{{0x00, 0x5a}},  // not BCD
		{{0x08, 0x13}},  // month 13
		{{0x09, 0x27}},  // 2027-02-29
		{{0x32, 0x21}},  // 2128, past the range
		{{0x0b, 0x00}, {0x04, 0x00}},  // 12-hour hour 0
	};
	for (const auto& change : broken) {
		auto bytes = bcd;
		for (const auto& c : change)
			for (auto& b : bytes)
				if (b.first == c.first) b.second = c.second;
		assert(!Pc386RecordClock(record(bytes), &time));
	}
	// The defaults hold zeros, and a short record is not a record.
	assert(!Pc386RecordClock(mister::native::Pc386MachineDefaults(), &time));
	assert(!Pc386RecordClock(std::vector<std::uint16_t>(8, 0), &time));
}

void TestPersistenceRequestsAndResponseFixtures()
{
	const auto lines = ReadLines("tests/fixtures/protocol-v2-persistence-responses.jsonl");
	assert(lines.size() == 6);
	const std::string fields = "\"package_path\":\"/tmp/p\",\"package_id\":\"" +
							   std::string(64, 'a') + "\",\"data_root\":\"/tmp/data\"";
	Request request;
	for (const auto* operation : {"load_library_core", "inspect_core_data"})
		assert(Parse(
			"{\"protocol\":2,\"operation\":\"" + std::string(operation) + "\"," + fields + "}",
			&request)
				   .ok());
	const std::string update = "{\"protocol\":2,\"operation\":\"update_core_settings\"," + fields +
							   ",\"expected_revision\":\"absent\",\"paddle_speed\":";
	assert(Parse(update + "2}", &request).ok() && request.settings.paddle_speed == 2 && !request.settings.pc386 &&
		   request.expected_revision == "absent");
	assert(Parse(R"({"protocol":2,"operation":"set_keyboard","runtime_instance":"123456789abcdef0123456789abcdef0","package_id":"","expected_generation":1,"matrix":1099511627775})",
		&request)
			   .ok());
	assert(request.operation == Operation::set_keyboard &&
		request.keyboard_matrix == 0xffffffffffull);
	assert(!Parse(R"({"protocol":2,"operation":"set_keyboard","package_id":"","expected_generation":1,"matrix":0})", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"set_keyboard","runtime_instance":"00000000000000000000000000000000","package_id":"","expected_generation":1,"matrix":0})", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"set_keyboard","runtime_instance":"123456789abcdef0123456789abcdef0","package_id":null,"expected_generation":1,"matrix":0})", &request).ok());
	assert(Parse(R"({"protocol":2,"operation":"load_media","path":"/tmp/a.p"})",
		&request)
			   .ok());
	assert(request.operation == Operation::load_media && request.media_path == "/tmp/a.p");
	assert(request.expected_package_id.empty() && request.expected_generation == 0);
	const std::string bound_media =
		R"({"protocol":2,"operation":"load_media","path":"/tmp/a.p","expected_package_id":")" +
		std::string(64, 'a') + R"(","expected_generation":3})";
	assert(Parse(bound_media, &request).ok());
	assert(request.operation == Operation::load_media &&
		request.expected_package_id == std::string(64, 'a') &&
		request.expected_generation == 3);
	const std::string live =
		R"({"protocol":2,"operation":"replace_live_media","path":"/tmp/b.p","expected_package_id":")" +
		std::string(64, 'a') + R"(","expected_generation":4})";
	assert(Parse(live, &request).ok());
	assert(request.operation == Operation::replace_live_media &&
		request.media_path == "/tmp/b.p" && request.expected_generation == 4);
	const std::string clear =
		R"({"protocol":2,"operation":"clear_media","expected_package_id":")" +
		std::string(64, 'a') + R"(","expected_generation":5})";
	assert(Parse(clear, &request).ok());
	assert(request.operation == Operation::clear_media &&
		request.expected_generation == 5);
	assert(!Parse(
		R"({"protocol":2,"operation":"replace_live_media","path":"/tmp/b.p"})",
		&request)
				.ok());
	assert(!Parse(R"({"protocol":2,"operation":"clear_media"})", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"load_firmware","path":"/tmp/bios.bin"})",
		&request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"set_keyboard","runtime_instance":"123456789abcdef0123456789abcdef0","package_id":"","expected_generation":1,"matrix":1099511627776})",
		&request)
				.ok());
	assert(!Parse(R"({"protocol":2,"operation":"load_media","path":"a.p"})", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"load_firmware","path":"bios.bin"})",
		&request)
				.ok());
	for (const auto* invalid : {"-1", "3", "true", "\"1\"", "1.0", "null"})
		assert(!Parse(update + invalid + "}", &request).ok());
	assert(!Parse(
		"{\"protocol\":2,\"operation\":\"update_core_settings\"," + fields + ",\"paddle_speed\":1}",
		&request)
				.ok());
	Status status;
	status.state = State::idle;
	status.capabilities = FixtureCapabilities();
	for (const auto* id : {"fes.persistence.words", "fes.pong.progress"})
		status.capabilities.abis[0].interfaces.push_back({id, 1, 0});
	std::sort(status.capabilities.abis[0].interfaces.begin(),
		status.capabilities.abis[0].interfaces.end(),
		[](const mister::SupportedInterface& a, const mister::SupportedInterface& b) {
			return a.id < b.id;
		});
	mister::CoreData data;
	data.package_id = std::string(64, 'a');
	data.core_id = "fes.pong";
	data.layout = {"fes.pong.progress", 1, 0};
	data.mode = "persistent";
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture", nullptr, &data) == lines[0]);
	status.error = {ErrorCode::corrupt_data, "core-data checksum mismatch", "core_data"};
	assert(mister::daemon::EncodeResponse(2, false, status, "fixture") == lines[4]);
	status.error = {ErrorCode::stale_revision, "core-data revision changed", "core_data"};
	assert(mister::daemon::EncodeResponse(2, false, status, "fixture") == lines[5]);
	status.error = {};
	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.pong";
	status.generation = 1;
	status.core_data = data;
	status.active_package.package_id = data.package_id;
	status.active_package.descriptor = FixtureDescriptor();
	for (const auto* id : {"fes.persistence.words", "fes.pong.progress"})
		status.active_package.descriptor.interfaces.push_back({id, 1, 0, true});
	status.active_package.observed = {
		status.active_package.descriptor.abi, status.active_package.descriptor.build.id};
	status.capabilities.active_interfaces = {{"fes.gamepad", 1, 0}, {"fes.persistence.words", 1, 0},
		{"fes.pong.progress", 1, 0}, {"fes.video.fixed-720p60", 1, 0}};
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture") == lines[1]);
	status.error = {ErrorCode::save_failed, "core-data publication failed", "save"};
	assert(mister::daemon::EncodeResponse(2, false, status, "fixture") == lines[2]);
	status.state = State::reboot_required;
	status.error = {ErrorCode::idle_failed, "ambiguous persistence resume", "recovery"};
	assert(mister::daemon::EncodeResponse(2, false, status, "fixture") == lines[3]);
}

} // namespace

void TestMediaStreamRequestAndObservedResponse()
{
	const std::string prefix = R"({"protocol":2,"operation":"load_media_stream","path":"/media","expected_package_id":")" +
		std::string(64, 'a') + R"(","expected_generation":)";
	Request request;
	for (const auto& generation : {"1", "9223372036854775808", "18446744073709551615"}) {
		assert(Parse(prefix + generation + ",\"size\":32768}", &request).ok());
		assert(request.operation == Operation::load_media_stream);
		assert(request.expected_generation == std::stoull(generation));
		assert(request.media_size == 32768 && request.expected_package_id == std::string(64, 'a'));
	}
	for (const auto& generation : {"0", "-1", "1.5", "true", "\"1\"", "18446744073709551616"})
		assert(!Parse(prefix + generation + ",\"size\":1}", &request).ok());
	for (const auto& size : {"0", "-1", "33554433", "4294967296", "1.5", "null"})
		assert(!Parse(prefix + "1,\"size\":" + size + "}", &request).ok());
	assert(!Parse(prefix + "1}", &request).ok());
	assert(!Parse(prefix + "1,\"size\":1,\"extra\":0}", &request).ok());
	assert(Parse(prefix + "1,\"size\":33554432}", &request).ok() && request.media_query.extension.empty());
	assert(Parse(prefix + "1,\"size\":1,\"extension\":\"fds\"}", &request).ok() && request.media_query.extension == "fds");
	for (const auto& extension : {"\"\"", "\"FDS\"", "\".fds\"", "\"f/s\"", "\"ninechars\"", "1"})
		assert(!Parse(prefix + "1,\"size\":1,\"extension\":" + extension + "}", &request).ok());
	mister::Status status;
	status.capabilities.media_stream = {{"fes.media.blob-stream", 1, 0}, 1, 32768, 512};
	status.state = State::running_development;
	status.generation = 1;
	status.active_package.package_id = std::string(64, 'a');
	const auto encoded = mister::daemon::EncodeResponse(2, true, status, "test");
	assert(encoded.find(R"("media_stream":{"interface":{"id":"fes.media.blob-stream","major":1,"minor":0},"min_bytes":1,"max_bytes":32768,"chunk_bytes":512})") != std::string::npos);
}

std::vector<std::string> MediaStreamResponseFixtures()
{
	Status status;
	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.sms";
	status.generation = 7;
	status.active_package.package_id = std::string(64, 'a');
	auto& descriptor = status.active_package.descriptor;
	descriptor = FixtureDescriptor();
	descriptor.core.id = "fes.sms";
	descriptor.core.name = "Synthetic FES SMS";
	descriptor.abi = {"fes.simple-computer", 1, 0};
	descriptor.interfaces = {{"fes.keyboard", 1, 0, true},
		{"fes.media.blob", 1, 0, true}, {"fes.media.blob-stream", 1, 0, true},
		{"fes.video.fixed-720p60", 1, 0, true}};
	status.active_package.observed = {descriptor.abi, descriptor.build.id};
	status.core_data.mode = "volatile";
	status.capabilities.programming_profiles = {"development-contained-v1", "fes-gp-v1"};
	status.capabilities.active_interfaces = {{"fes.keyboard", 1, 0},
		{"fes.media.blob", 1, 0}, {"fes.media.blob-stream", 1, 0},
		{"fes.video.fixed-720p60", 1, 0}};
	status.capabilities.abis = {{"fes.simple-computer", 1, 0, status.capabilities.active_interfaces}};
	status.capabilities.media_stream = {{"fes.media.blob-stream", 1, 0}, 1, 32768, 512};
	std::vector<std::string> lines;
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));
	// Legacy package on the same stream-capable runtime: registry support must
	// not fabricate an observed endpoint capability.
	status.active_package.package_id = std::string(64, 'b');
	status.generation = 8;
	descriptor.interfaces.erase(descriptor.interfaces.begin() + 2);
	status.capabilities.active_interfaces.erase(status.capabilities.active_interfaces.begin() + 2);
	status.capabilities.media_stream = {};
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));
	status.state = State::idle;
	status.execution = Execution::none;
	status.core.clear();
	status.generation = 0;
	status.active_package = {};
	status.capabilities.active_interfaces.clear();
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));
	return lines;
}

void TestMediaStreamResponseFixtures()
{
	std::ifstream input("tests/fixtures/protocol-v2-media-stream-responses.jsonl");
	assert(input.good());
	const auto expected = MediaStreamResponseFixtures();
	std::string line;
	for (const auto& serialized : expected) {
		assert(static_cast<bool>(std::getline(input, line)));
		assert(serialized == line);
	}
	assert(!std::getline(input, line));
	assert(expected[0].find("\"media_stream\":") != std::string::npos);
	assert(expected[1].find("\"media_stream\":") == std::string::npos);
	assert(expected[2].find("\"media_stream\":") == std::string::npos);
}

std::vector<std::string> ApplicationResponseFixtures()
{
	Status status;
	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.application-demo";
	status.active_package.package_id = std::string(64, 'a');
	auto& descriptor = status.active_package.descriptor;
	descriptor = FixtureDescriptor();
	descriptor.core.id = status.core;
	descriptor.core.name = "Synthetic FES application";
	descriptor.abi = {"fes.application", 1, 0};
	status.active_package.observed = {descriptor.abi, descriptor.build.id};
	status.core_data.mode = "volatile";
	status.capabilities.programming_profiles = {"development-contained-v1", "fes-gp-v1"};
	status.capabilities.abis = {
		{"fes.application", 1, 0, {{"fes.audio.pcm-s16-stereo-48k", 1, 0},
			{"fes.gamepad", 1, 0}, {"fes.gamepad.ports", 1, 0},
			{"fes.keypad.ports", 1, 0}, {"fes.media.blob", 1, 0},
			{"fes.media.blob-stream", 1, 0}, {"fes.memory.hps-ddr", 1, 0},
			{"fes.video.fixed-720p60", 1, 0}}},
		{"fes.simple-computer", 1, 0, {{"fes.keyboard", 1, 0}, {"fes.media.blob", 1, 0},
			{"fes.media.blob-stream", 1, 0}, {"fes.video.fixed-720p60", 1, 0}}},
		{"fes.simple-game", 1, 0, {{"fes.gamepad", 1, 0}, {"fes.persistence.words", 1, 0},
			{"fes.pong.progress", 1, 0}, {"fes.video.fixed-720p60", 1, 0}}}};
	std::vector<std::string> lines;
	for (unsigned mode = 0; mode < 6; ++mode) {
		status.generation = mode + 1;
		descriptor.interfaces.clear();
		status.capabilities.active_interfaces.clear();
		status.capabilities.media_stream = {};
		if (mode == 3)
			descriptor.interfaces.push_back({"fes.audio.pcm-s16-stereo-48k", 1, 0, true});
		if (mode > 0 && mode < 4) {
			descriptor.interfaces.push_back({"fes.gamepad", 1, 0, true});
			if (mode < 3) descriptor.interfaces.push_back({"fes.media.blob", 1, 0, true});
		}
		if (mode == 2) {
			descriptor.interfaces.push_back({"fes.media.blob-stream", 1, 0, true});
			status.capabilities.media_stream = {{"fes.media.blob-stream", 1, 0}, 1, 32768, 512};
		}
		if (mode >= 4) {
			descriptor.interfaces.push_back({"fes.gamepad.ports", 1, 0, true});
			descriptor.interfaces.push_back({"fes.keypad.ports", 1, 0, true});
		}
		if (mode == 5) {
			descriptor.interfaces.push_back({"fes.media.blob", 1, 0, true});
			descriptor.interfaces.push_back({"fes.media.blob-stream", 1, 0, true});
			status.capabilities.media_stream = {{"fes.media.blob-stream", 1, 0}, 1, 32768, 512};
		}
		descriptor.interfaces.push_back({"fes.video.fixed-720p60", 1, 0, true});
		for (const auto& interface : descriptor.interfaces)
			status.capabilities.active_interfaces.push_back({interface.id, interface.major, interface.minor});
		std::sort(status.capabilities.active_interfaces.begin(),
			status.capabilities.active_interfaces.end(),
			[](const mister::SupportedInterface& left, const mister::SupportedInterface& right) {
				return left.id < right.id;
			});
		lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));
	}
	return lines;
}

void TestApplicationResponseFixtures()
{
	assert(ReadLines("tests/fixtures/protocol-v2-application-responses.jsonl") ==
		ApplicationResponseFixtures());
}

void TestROMLoadProtocol()
{
	const std::string digest(64, 'a');
	const std::string tuple = "{\"rom_id\":\"bios.main\",\"map_sha256\":\"" + digest +
		"\",\"source_sha256\":\"" + digest + "\",\"source_size\":8192,\"programmed_sha256\":\"" + digest +
		"\",\"programmed_size\":40408}";
	for (const auto& op : {"load_rom_core", "load_rom_library_core"}) {
		const std::string input = "{\"protocol\":2,\"operation\":\"" + std::string(op) +
			"\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
			"\",\"programmed_path\":\"/programmed.rbf\",\"rom_link\":" + tuple +
			(std::string(op) == "load_rom_library_core" ? ",\"data_root\":\"/data\"}" : "}");
		Request request;
		assert(Parse(input, &request).ok());
		assert(request.rom_link.source_size == 8192);
		assert(!request.has_initial_media);
		const std::string initial = "{\"path\":\"/disk.st\",\"size\":737280,\"unit\":0,\"data_root\":\"/media-data\","
			"\"game_id\":\"st-game\",\"base_media_id\":\"" + digest + "\"}";
		const auto with_disk = input.substr(0, input.size() - 1) + ",\"initial_media\":" + initial + "}";
		assert(Parse(with_disk, &request).ok() && request.has_initial_media);
		assert(request.initial_media.path == "/disk.st" && request.initial_media.size == 737280);
		assert(request.initial_media.data_root == "/media-data" && request.initial_media.binding.unit == 0);
		assert(request.initial_media.binding.game_id == "st-game" && request.initial_media.binding.base_media_id == digest);
		for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
			{"737280", "737279"}, {"737280", "737280.0"}, {"\"unit\":0", "\"unit\":1"},
			{"/disk.st", "disk.st"}, {"/media-data", "media-data"}, {"st-game", "st--game"},
			{"st-game", "-game"}, {"st-game", "game-"}, {"base_media_id", "unknown"}}) {
			auto bad = with_disk;
			bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
			assert(!Parse(bad, &request).ok());
		}
		assert(!Parse(input.substr(0, input.size() - 1) + ",\"initial_media\":null}", &request).ok());
		assert(!Parse(input.substr(0, input.size() - 1) + ",\"initial_media\":{}}", &request).ok());
		for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
			{"8192", "-1"}, {"40408", "1.5"}, {"bios.main", ""},
			{"source_sha256", "unknown"}, {"8192", "0"}}) {
			auto bad = input;
			bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
			assert(!Parse(bad, &request).ok());
		}
	}
}

void TestDreamcastWipProtocol()
{
	const std::string id(64, 'b');
	const std::string launch = mister::daemon::EncodeDreamcastLaunch("/package", id,
		{"/bios boot.bin", "/media/\"disc\".gdi", ""});
	Request request;
	assert(Parse(launch, &request).ok());
	const auto staged = R"({"protocol":2,"operation":"load_dreamcast_core","package_path":"/pkg","package_id":")" +
		id + R"(","image_path":"/games/disc.img")";
	Request image;
	assert(Parse(staged + "}", &image).ok() && image.dreamcast.image_path == "/games/disc.img");
	assert(!Parse(staged + R"(,"bios_path":"/extra"})", &image).ok());
	assert(request.operation == Operation::load_dreamcast_core && request.package_id == id);
	assert(request.dreamcast.bios_path == "/bios boot.bin");
	assert(request.dreamcast.gdi_path == "/media/\"disc\".gdi" && request.dreamcast.flash_path.empty());
	assert(Parse(mister::daemon::EncodeDreamcastLaunch("/package", id,
		{"/boot.bin", "/disc.gdi", "/flash.bin"}), &request).ok());
	assert(request.dreamcast.flash_path == "/flash.bin");
	assert(Parse(mister::daemon::EncodeDreamcastLaunch("/package", id,
		{"/boot.bin", "--no-disc", "/flash.bin"}), &request).ok());
	assert(request.dreamcast.no_disc() && request.dreamcast.flash_path == "/flash.bin");
	assert(!Parse(mister::daemon::EncodeDreamcastLaunch("/package", id,
		{"/boot.bin", "", "/flash.bin"}), &request).ok());
	assert(!Parse(mister::daemon::EncodeDreamcastLaunch("/package", id,
		{"boot.bin", "/disc.gdi", ""}), &request).ok());
	assert(!Parse(launch.substr(0, launch.size()-1) + ",\"writable\":true}", &request).ok());
	assert(Parse("{\"protocol\":2,\"operation\":\"stop_dreamcast\"}", &request).ok());
	assert(request.operation == Operation::stop_dreamcast);
	const auto prefix = std::string(R"({"protocol":2,"operation":"dreamcast_framebuffer","runtime_instance":")")
		+ std::string(32,'1') + R"(","package_id":")" + id + R"(","expected_generation":)";
	assert(Parse(prefix+"2}", &request).ok());
	assert(request.operation == Operation::dreamcast_framebuffer && request.package_id == id &&
		request.expected_generation == 2 && request.runtime_instance == std::string(32,'1'));
	assert(!Parse(prefix+"0}", &request).ok());
	assert(!Parse(prefix+"2,\"address\":0}", &request).ok());
	assert(!Parse(R"({"protocol":2,"operation":"dreamcast_framebuffer"})", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"stop_dreamcast\",\"force\":true}", &request).ok());
}

// A launch-time upload load names the ROM source where a linked load names
// its programmed bitstream: the same closed link, exactly one of the paths.
void TestFirmwareUploadLoadProtocol()
{
	const std::string digest(64, 'a');
	const std::string tuple = "{\"rom_id\":\"machine-rom\",\"map_sha256\":\"" + digest +
		"\",\"source_sha256\":\"" + digest + "\",\"source_size\":196608,\"programmed_sha256\":\"" + digest +
		"\",\"programmed_size\":40408}";
	for (const auto& op : {"load_rom_core", "load_rom_library_core"}) {
		const bool library = std::string(op) == "load_rom_library_core";
		const std::string input = "{\"protocol\":2,\"operation\":\"" + std::string(op) +
			"\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
			"\",\"firmware_path\":\"/roms/tos.img\",\"rom_link\":" + tuple +
			(library ? ",\"data_root\":\"/data\"}" : "}");
		Request request;
		assert(Parse(input, &request).ok());
		assert(request.operation == (library ? Operation::load_rom_library_core : Operation::load_rom_core));
		assert(request.firmware_path == "/roms/tos.img" && request.programmed_path.empty());
		assert(request.rom_link.rom_id == "machine-rom" && request.rom_link.source_size == 196608);
		assert(request.data_root == (library ? "/data" : ""));
		const std::string initial = "{\"path\":\"/disk.st\",\"size\":737280,\"unit\":0,\"data_root\":\"/media-data\","
			"\"game_id\":\"st-game\",\"base_media_id\":\"" + digest + "\"}";
		assert(Parse(input.substr(0, input.size() - 1) + ",\"initial_media\":" + initial + "}", &request).ok() &&
			request.has_initial_media && request.firmware_path == "/roms/tos.img");
		// Both paths, a relative source, or no path at all.
		assert(!Parse(input.substr(0, input.size() - 1) + ",\"programmed_path\":\"/programmed.rbf\"}", &request).ok());
		for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
			{"/roms/tos.img", "roms/tos.img"}, {"/roms/tos.img", ""}, {"\"firmware_path\":\"/roms/tos.img\",", ""},
			{"196608", "0"}, {"machine-rom", ""}}) {
			auto bad = input;
			bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
			assert(!Parse(bad, &request).ok());
		}
	}
	// One source only, and no composition: neither has an upload endpoint.
	Request request;
	const std::string prefix = "{\"protocol\":2,\"operation\":\"";
	assert(!Parse(prefix + "load_rom_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"firmware_path\":\"/roms/tos.img\",\"rom_links\":{}}", &request).ok());
	assert(!Parse(prefix + "load_rom_composed_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"expansion_path\":\"/cart\",\"payload_path\":\"/cart.rbf\",\"composition\":{},\"firmware_path\":\"/roms/tos.img\",\"rom_link\":" +
		tuple + "}", &request).ok());
}

void TestPcxtInitialLoadProtocol()
{
	const std::string digest(64, 'a');
	const std::string input = "{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"initial_media\":{\"path\":\"/disk.img\",\"size\":368640,\"unit\":0,\"data_root\":\"/media-data\",\"game_id\":\"dos-game\",\"base_media_id\":\"" + digest + "\"}}";
	Request request;
	assert(Parse(input, &request).ok() && request.has_initial_media && request.initial_media.size == 368640);
	const std::string lib_input = "{\"protocol\":2,\"operation\":\"load_library_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"data_root\":\"/core-data\",\"game_id\":\"dos-game\",\"initial_media\":{\"path\":\"/disk.img\",\"size\":368640,\"unit\":0,\"data_root\":\"/media-data\",\"game_id\":\"dos-game\",\"base_media_id\":\"" + digest + "\"}}";
	assert(Parse(lib_input, &request).ok() && request.operation == Operation::load_library_core &&
		request.game_id == "dos-game" && request.has_initial_media && request.initial_media.size == 368640);
	const std::string lib_mismatch = "{\"protocol\":2,\"operation\":\"load_library_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"data_root\":\"/core-data\",\"game_id\":\"game-a\",\"initial_media\":{\"path\":\"/disk.img\",\"size\":368640,\"unit\":0,\"data_root\":\"/media-data\",\"game_id\":\"game-b\",\"base_media_id\":\"" + digest + "\"}}";
	assert(!Parse(lib_mismatch, &request).ok());
	const std::string lib_missing_game = "{\"protocol\":2,\"operation\":\"load_library_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"data_root\":\"/core-data\",\"initial_media\":{\"path\":\"/disk.img\",\"size\":368640,\"unit\":0,\"data_root\":\"/media-data\",\"game_id\":\"dos-game\",\"base_media_id\":\"" + digest + "\"}}";
	assert(!Parse(lib_missing_game, &request).ok());
	for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
		{"368640", "368639"}, {"\"unit\":0", "\"unit\":1"}, {"/disk.img", "disk.img"},
		{"dos-game", "dos--game"}, {"load_core", "inspect_core"}}) {
		auto bad = input;
		bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
		assert(!Parse(bad, &request).ok());
	}
	const std::string ro_input = "{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"initial_media\":{\"path\":\"/cart0.bin\",\"size\":256,\"unit\":0,\"base_media_id\":\"" + digest + "\"}}";
	Request ro_request;
	assert(Parse(ro_input, &ro_request).ok() && ro_request.has_initial_media &&
		ro_request.initial_media.size == 256 && ro_request.initial_media.binding.unit == 0 &&
		ro_request.initial_media.data_root.empty() && ro_request.initial_media.binding.base_media_id == digest &&
		ro_request.initial_media.binding.write_protected);
	const std::string library_ro = "{\"protocol\":2,\"operation\":\"load_library_core\",\"package_path\":\"/package\",\"package_id\":\"" +
		digest + "\",\"data_root\":\"/core-data\",\"initial_media\":{\"path\":\"/cart0.bin\",\"size\":60088,\"unit\":0,\"base_media_id\":\"" + digest + "\"}}";
	assert(Parse(library_ro, &ro_request).ok() && ro_request.has_initial_media &&
		ro_request.initial_media.binding.write_protected && ro_request.initial_media.size == 60088 &&
		ro_request.data_root == "/core-data" && ro_request.initial_media.data_root.empty());
	for (const auto& change : std::vector<std::pair<std::string, std::string>>{
		{"60088", "33554433"}, {"\"unit\":0", "\"unit\":1"}, {"/cart0.bin", "relative"},
		{"\"initial_media\":", "\"game_id\":\"game-a\",\"initial_media\":"},
		{"load_library_core", "inspect_core_data"}, {"\"unit\":0", "\"data_root\":\"/disk\",\"unit\":0"}}) {
		auto bad = library_ro;
		bad.replace(bad.find(change.first), change.first.size(), change.second);
		assert(!Parse(bad, &ro_request).ok());
	}
	assert(!Parse(ro_input.substr(0, ro_input.size() - 2) + ",\"game_id\":\"g\"}}", &ro_request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"load_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"initial_media\":{\"path\":\"/cart0.bin\",\"size\":0,\"unit\":0,\"base_media_id\":\"" + digest + "\"}}", &ro_request).ok());
}

void TestTwoSourceROMLoadProtocol()
{
	const std::string digest(64, 'a');
	const std::string link = "{\"sources\":[{\"id\":\"coleco-bios\",\"role\":\"firmware\",\"source_sha256\":\"" + digest +
		"\",\"source_size\":8192},{\"id\":\"coleco-cart\",\"role\":\"cartridge\",\"source_sha256\":\"" + digest +
		"\",\"source_size\":131072}],\"map_sha256\":\"" + digest + "\",\"programmed_sha256\":\"" + digest +
		"\",\"programmed_size\":40408}";
	const std::string input = "{\"protocol\":2,\"operation\":\"load_rom_core\",\"package_path\":\"/package\",\"package_id\":\"" + digest +
		"\",\"programmed_path\":\"/programmed.rbf\",\"rom_links\":" + link + "}";
	Request request;
	assert(Parse(input, &request).ok());
	assert(request.rom_links.sources.size() == 2);
	assert(!Parse(input.substr(0, input.size() - 1) + ",\"initial_media\":{\"path\":\"/disk.st\",\"size\":737280,"
		"\"unit\":0,\"data_root\":\"/media-data\",\"game_id\":\"st-game\",\"base_media_id\":\"" + digest + "\"}}", &request).ok());
	for (const auto& changed : {"131072", "source_sha256", "cartridge"}) {
		auto bad = input;
		const auto at = bad.find(changed);
		bad.replace(at, std::string(changed).size(), "bad");
		assert(!Parse(bad, &request).ok());
	}
}

void TestCompositionProtocol()
{
 const std::string id(64, 'a');
 const std::string tuple = "{\"composition_id\":\""+id+"\",\"package_id\":\""+id+
 "\",\"expansion_id\":\""+id+"\",\"shell_sha256\":\""+id+"\",\"payload_sha256\":\""+id+"\",\"payload_size\":40408}";
 const std::string input = "{\"protocol\":2,\"operation\":\"load_composed_core\",\"package_path\":\"/base\",\"package_id\":\""+id+
 "\",\"expansion_path\":\"/expansion\",\"payload_path\":\"/composition/linked.rbf\",\"composition\":"+tuple+"}";
 Request request;
 assert(Parse(input, &request).ok());
 assert(request.operation == Operation::load_composed_core);
 assert(request.composition_request.composition.payload_size == 40408);
 for (const auto& replacement : std::vector<std::pair<std::string,std::string>>{
   {"40408", "-1"}, {"40408", "33554433"}, {"40408", "1.5"},
   {"\"protocol\":2", "\"protocol\":1"}, {"\"payload_size\":40408", "\"unknown\":40408"},
   {"/expansion", "\\u0000/expansion"}}) {
   auto bad=input;bad.replace(bad.find(replacement.first),replacement.first.size(),replacement.second);
   assert(!Parse(bad,&request).ok());
 }
 Status status;
 status.active_package.package_id=id;
 status.active_package.composition=request.composition_request.composition;
 status.active_package.composition.id=id;
 auto encoded=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(encoded.find("\"composition_id\":\""+id+"\"")!=std::string::npos);
 status.active_package.composition={};
 assert(mister::daemon::EncodeResponse(2,true,status,"test").find("\"composition\"")==std::string::npos);
}

void TestRetiredProtocolRejected()
{
 for (const auto& operation : {"status", "stop", "recover_idle", "launch", "load_development_rbf"})
  ExpectError(std::string("{\"protocol\":1,\"operation\":\"") + operation + "\"}", ErrorCode::unsupported_protocol);
 Request recover;
 assert(Parse(R"({"protocol":2,"operation":"recover_idle"})", &recover).ok());
 assert(recover.operation == Operation::recover_idle);
 assert(!Parse(R"({"protocol":2,"operation":"recover_idle","rbf":"/idle.rbf"})", &recover).ok());
 ExpectError(R"({"protocol":2,"operation":"launch"})", ErrorCode::invalid_request);
}
std::vector<std::string> RomPackageResponseFixtures()
{
	char pattern[] = "/tmp/libmister-protocol-rom.XXXXXX";
	const char* created = mkdtemp(pattern);
	assert(created != nullptr);
	const std::string directory(created);
	const std::string root = "tests/fixtures/core-bundle-v3/";
	for (const auto& member : std::vector<std::pair<std::string, std::string>>{
		{"manifest.toml", "manifests/valid-basic.toml"},
		{"core.rbf", "payloads/fes-fixture.rbf"},
		{"rom-map.json", "maps/valid-basic.json"}}) {
		std::ifstream input(root + member.second, std::ios::binary);
		std::ofstream output(directory + "/" + member.first, std::ios::binary);
		assert(input.good() && output.good());
		output << input.rdbuf();
		output.close();
		assert(output.good());
	}
	mister::native::OpenedCorePackage opened;
	assert(mister::native::OpenCorePackage(directory,
		"4485543fd9c97cee6177e17300e6d6f5fe46aed9ac90a2ba0dc4663c042ee752", &opened).ok());
	mister::CorePackageInspection inspection;
	inspection.package_id = opened.package_id;
	inspection.descriptor = opened.descriptor;
	inspection.compatibility_error = mister::native::CheckCoreCompatibility(opened.descriptor);
	inspection.compatible = inspection.compatibility_error.ok();
	assert(inspection.compatible && inspection.compatibility_error.ok());
	Status status;
	status.state = State::idle;
	status.capabilities = FixtureCapabilities();
	status.capabilities.rom_linking = 1;
	const std::string response = mister::daemon::EncodeResponse(2, true, status, "fixture", &inspection);
	status.state = State::running_development;
	status.execution = mister::Execution::development;
	status.package_id = opened.package_id;
	status.declared_core = opened.descriptor.core.id;
	status.core = status.declared_core;
	status.generation = 1;
	status.active_package.package_id = opened.package_id;
	status.active_package.descriptor = opened.descriptor;
	status.capabilities.active_interfaces = {{"fes.gamepad", 1, 0}, {"fes.video.fixed-720p60", 1, 0}};
	status.active_package.observed.abi = opened.descriptor.abi;
	status.active_package.observed.build_id = opened.descriptor.build.id;
	auto& link = status.active_package.rom_link;
	link.rom_id = opened.descriptor.rom.id;
	link.map_sha256 = opened.descriptor.rom.sha256;
	link.source_sha256 = std::string(64, 'a');
	link.source_size = opened.descriptor.rom.source_size;
	link.programmed_sha256 = opened.descriptor.payload.sha256;
	link.programmed_size = opened.descriptor.payload.size;
	const std::string running = mister::daemon::EncodeResponse(2, true, status, "fixture");
	for (const auto& member : {"manifest.toml", "core.rbf", "rom-map.json"})
		assert(unlink((directory + "/" + member).c_str()) == 0);
	assert(rmdir(directory.c_str()) == 0);
	return {response, running};
}

void TestFormat3InspectionSerialization()
{
	assert(ReadLines("tests/fixtures/protocol-v2-rom-package-responses.jsonl") ==
		RomPackageResponseFixtures());
}

void TestStaticCompositionProtocol()
{
    const std::string id(64,'a');
    const std::string tuple=R"({"composition_id":")"+id+R"(","package_id":")"+id+
        R"(","base_sha256":")"+id+R"(","base_size":12,"persona_sha256":")"+id+
        R"(","persona_size":26,"control_build_id":")"+std::string(32,'b')+R"(","hardware_id":3221331969})";
    const std::string prefix=R"({"protocol":2,"operation":"load_composed_core","package_path":"/base","package_id":")"+id+R"(","composition":)";
    const std::string input=prefix+tuple+"}";
    Request request;assert(Parse(input,&request).ok());
    assert(request.operation==Operation::load_composed_core && request.composition_request.has_static_selection);
    assert(request.composition_request.static_selection.composition.hardware_id==0xc001a001u);
    assert(request.composition_request.composition.id.empty() && request.composition_request.payload_path.empty());
    const std::string selected=prefix+tuple.substr(0,tuple.size()-1)+R"(,"expansion_id":")"+id+R"("},"expansion_path":"/partial"})";
    assert(Parse(selected,&request).ok() && request.composition_request.static_selection.expansion_path=="/partial");
    for (const auto& edit:std::vector<std::pair<std::string,std::string>>{
        {R"("base_size":12)",R"("base_size":0)"},{R"("persona_size":26)",R"("persona_size":33554433)"},
        {"3221331969","3221401602"},{"3221331969","4294967295"},{"3221331969","3221331969.0"},
        {R"("base_size":12)",R"("base_size":true)"},{R"("base_size":12)",R"("base_size":12,"extra":0)"},
        {std::string(32,'b'),std::string(32,'0')},{R"("package_path":"/base")",R"("package_path":"base")"}}) {
        auto bad=input;const auto at=bad.find(edit.first);assert(at!=std::string::npos);bad.replace(at,edit.first.size(),edit.second);
        assert(!Parse(bad,&request).ok());
    }
    assert(!Parse(input.substr(0,input.size()-1)+R"(,"payload_path":"/linked.rbf"})",&request).ok());
    assert(!Parse(input.substr(0,input.size()-1)+R"(,"expansion_path":"/partial"})",&request).ok());
    auto missing=selected;const std::string path=R"(,"expansion_path":"/partial")";missing.erase(missing.find(path),path.size());
    assert(!Parse(missing,&request).ok());
    Status status;status.active_package.package_id=id;
    assert(Parse(input,&request).ok());status.active_package.static_composition=request.composition_request.static_selection.composition;
    const auto response=mister::daemon::EncodeResponse(2,true,status,"fixture");
    assert(response.find(R"("composition":)"+tuple)!=std::string::npos);
}

void TestStaticPackageInspectionSerialization()
{
	mister::CorePackageInspection inspection;
	inspection.package_id = std::string(64, 'a');
	inspection.descriptor = FixtureDescriptor();
	auto& d = inspection.descriptor;
	d.format = 5;
	d.target = {"de25_nano", "A5EB013BB23BE4SCS", "de25-linux-static-computer-v1"};
	auto& s = d.static_expansion;
	s.file = "persona.rbf"; s.size = 26; s.sha256 = std::string(64, 'a');
	s.control_build_id = std::string(32, '1'); s.hardware_id = 0xc001a001u;
	s.root_qdb_sha256 = std::string(64, '2'); s.interface_sha256 = std::string(64, '3');
	s.clock_reset_sha256 = std::string(64, '4'); s.pof0_hash = std::string(64, '5');
	inspection.compatibility_error = {ErrorCode::unsupported_programming_profile, "static profile not registered", "admission"};
	const auto response = mister::daemon::EncodeResponse(2, true, Status{}, "fixture", &inspection);
	mister::daemon::json::Value parsed; std::string message;
	assert(mister::daemon::json::ParseResponse(response, &parsed, &message));
	const std::string fields = "\"static_expansion\":{\"file\":\"persona.rbf\",\"size\":26,\"sha256\":\"" +
		s.sha256 + "\",\"control_build_id\":\"" + s.control_build_id + "\",\"hardware_id\":3221331969," +
		"\"root_qdb_sha256\":\"" + s.root_qdb_sha256 + "\",\"interface_sha256\":\"" + s.interface_sha256 +
		"\",\"clock_reset_sha256\":\"" + s.clock_reset_sha256 + "\",\"pof0_hash\":\"" + s.pof0_hash + "\"}";
	assert(response.find(fields) != std::string::npos);
	assert(response.find("unsupported_programming_profile") != std::string::npos);
	d.format = 2;
	assert(mister::daemon::EncodeResponse(2, true, Status{}, "fixture", &inspection).find("static_expansion") == std::string::npos);
}

void TestSourceProvenanceSerialization()
{
	mister::CorePackageInspection inspection;
	inspection.package_id = std::string(64, 'a');
	inspection.descriptor = FixtureDescriptor();
	const auto plain = mister::daemon::EncodeResponse(2, true, Status{}, "fixture", &inspection);
	assert(plain.find("\"source\"") == std::string::npos);
	auto& d = inspection.descriptor;
	d.has_source = true;
	d.source = {"GPL-2.0-or-later", "https://example.invalid/port", std::string(40, '3'), "", "", "Source: port\nCopyright"};
	auto response = mister::daemon::EncodeResponse(2, true, Status{}, "fixture", &inspection);
	mister::daemon::json::Value parsed; std::string message;
	assert(mister::daemon::json::ParseResponse(response, &parsed, &message));
	assert(response.find("\"toolchain\":\"" + d.build.toolchain + "\"},\"source\":{\"license\":\"GPL-2.0-or-later\","
		"\"repository\":\"https://example.invalid/port\",\"revision\":\"" + std::string(40, '3') +
		"\",\"notice\":\"Source: port\\nCopyright\"}}") != std::string::npos);
	d.source.upstream_repository = "https://example.invalid/upstream";
	d.source.upstream_revision = std::string(40, '4');
	response = mister::daemon::EncodeResponse(2, true, Status{}, "fixture", &inspection);
	assert(mister::daemon::json::ParseResponse(response, &parsed, &message));
	assert(response.find("\"upstream_repository\":\"https://example.invalid/upstream\",\"upstream_revision\":\"" +
		std::string(40, '4') + "\",\"notice\"") != std::string::npos);
	// The largest admitted notice (16 KiB once escaped) on both the running
	// package and an inspected one still fits one response.
	d.source.license = std::string(512, 'L');
	d.source.notice = std::string(8u * 1024u, '\\');
	Status running;
	running.state = State::running_development;
	running.execution = Execution::development;
	running.core = "fes.pong";
	running.generation = 1;
	running.active_package.package_id = std::string(64, 'b');
	running.active_package.descriptor = d;
	running.active_package.observed.abi = {"fes.simple-game", 1, 0};
	running.active_package.observed.build_id = "0123456789abcdef0123456789abcdef";
	response = mister::daemon::EncodeResponse(2, true, running, "fixture", &inspection);
	assert(response.size() <= 65536u);
	assert(mister::daemon::json::ParseResponse(response, &parsed, &message));
	assert(response.find("io_failed") == std::string::npos);
	const std::string echoed = "\"notice\":\"" + std::string(16u * 1024u, '\\') + "\"}";
	const auto first = response.find(echoed);
	assert(first != std::string::npos && response.find(echoed, first + 1) != std::string::npos);
}

void TestMouseRelativeRequests()
{
	Request r;
	const std::string prefix = R"({"protocol":2,"operation":"send_mouse_relative","package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expected_generation":7,)";
	assert(Parse(prefix + R"("dx":-32768,"dy":32767,"buttons":3})", &r).ok());
	assert(r.operation==Operation::send_mouse_relative && r.mouse_dx==-32768 && r.mouse_dy==32767 && r.mouse_buttons==3);
	for(const auto& fields : {R"("dx":32768,"dy":0,"buttons":0})",R"("dx":0,"dy":-32769,"buttons":0})",R"("dx":true,"dy":0,"buttons":0})",R"("dx":0,"dy":0,"buttons":4})",R"("dx":0,"buttons":0})",R"("dx":0,"dy":0,"buttons":0,"extra":0})"})
		assert(!Parse(prefix+fields,&r).ok());
}

void TestComputerOperationRequests()
{
	const std::string id(64, 'a');
	const std::string hid_prefix = "{\"protocol\":2,\"operation\":\"set_keyboard_hid\",\"runtime_instance\":\"123456789abcdef0123456789abcdef0\",\"package_id\":\"" +
		id + "\",\"expected_generation\":7,\"rows\":";
	Request request;
	assert(Parse(hid_prefix + "[16,0,256,0,0,0,0,32768,2]}", &request).ok());
	assert(request.operation == Operation::set_keyboard_hid && request.package_id == id &&
		request.expected_generation == 7);
	assert(request.keyboard_rows == (mister::KeyboardHidRows{{16, 0, 256, 0, 0, 0, 0, 32768, 2}}));
	assert(Parse(hid_prefix + "[65520,65535,65535,65535,65535,65535,65535,65535,255]}", &request).ok());
	for (const auto* rows : {"[0,0,0,0,0,0,0,0]", "[0,0,0,0,0,0,0,0,0,0]", "[1,0,0,0,0,0,0,0,0]",
			"[8,0,0,0,0,0,0,0,0]", "[0,0,0,0,0,0,0,0,256]", "[0,65536,0,0,0,0,0,0,0]",
			"[0,-1,0,0,0,0,0,0,0]", "[0,\"1\",0,0,0,0,0,0,0]", "[0,true,0,0,0,0,0,0,0]",
			"[0,null,0,0,0,0,0,0,0]", "{}", "0"})
		ExpectError(hid_prefix + rows + "}", ErrorCode::invalid_request);
	ExpectError(hid_prefix + "[0,0,0,0,0,0,0,0,0],\"extra\":0}", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":2,\"operation\":\"set_keyboard_hid\",\"runtime_instance\":\"123456789abcdef0123456789abcdef0\",\"package_id\":\"" + id +
		"\",\"expected_generation\":0,\"rows\":[0,0,0,0,0,0,0,0,0]}", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":2,\"operation\":\"set_keyboard_hid\",\"runtime_instance\":\"123456789abcdef0123456789abcdef0\",\"package_id\":\"" + id +
		"\",\"rows\":[0,0,0,0,0,0,0,0,0]}", ErrorCode::invalid_request);
	ExpectError("{\"protocol\":2,\"operation\":\"set_keyboard_hid\",\"runtime_instance\":\"123456789abcdef0123456789abcdef0\",\"package_id\":\"" +
		std::string(64, 'A') + "\",\"expected_generation\":1,\"rows\":[0,0,0,0,0,0,0,0,0]}",
		ErrorCode::invalid_request);

	const std::string insert = "{\"protocol\":2,\"operation\":\"insert_media\",\"path\":\"/media/dos33.dsk\","
		"\"expected_package_id\":\"" + id + "\",\"expected_generation\":9,\"unit\":0,\"size\":143360}";
	assert(Parse(insert, &request).ok());
	assert(request.operation == Operation::insert_media && request.media_path == "/media/dos33.dsk");
	assert(request.expected_package_id == id && request.expected_generation == 9);
	assert(request.media_unit == 0 && request.media_size == 143360);
	for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
		{"\"unit\":0", "\"unit\":8"}, {"\"unit\":0", "\"unit\":-1"}, {"\"unit\":0", "\"unit\":\"0\""},
		{"\"size\":143360", "\"size\":0"}, {"\"size\":143360", "\"size\":33554433"},
		{"\"size\":143360", "\"size\":1.5"}, {",\"size\":143360", ""}, {",\"unit\":0", ""},
		{"/media/dos33.dsk", "media/dos33.dsk"}, {"\"expected_generation\":9", "\"expected_generation\":0"},
		{"\"size\":143360", "\"size\":143360,\"extra\":1"}}) {
		auto bad = insert;
		bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
		ExpectError(bad, ErrorCode::invalid_request);
	}
	assert(Parse(std::string(insert).replace(insert.find("\"unit\":0"), 8, "\"unit\":7"), &request).ok());
	assert(request.media_unit == 7);
	assert(Parse(std::string(insert).replace(insert.find("\"size\":143360"), 13, "\"size\":33554432"),
		&request).ok());
	const std::string eject = "{\"protocol\":2,\"operation\":\"eject_media\",\"expected_package_id\":\"" +
		id + "\",\"expected_generation\":18446744073709551615,\"unit\":0}";
	assert(Parse(eject, &request).ok());
	assert(request.operation == Operation::eject_media && request.media_unit == 0);
	assert(request.expected_generation == 18446744073709551615ull);
	for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
		{"\"unit\":0", "\"unit\":8"}, {",\"unit\":0", ""},
		{"\"unit\":0", "\"unit\":0,\"path\":\"/media/a.dsk\""},
		{"\"unit\":0", "\"unit\":0,\"size\":143360"}}) {
		auto bad = eject;
		bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
		ExpectError(bad, ErrorCode::invalid_request);
	}
}

void TestCoreOptionsAreReadAndSet()
{
	const std::string id(64, 'a');
	Request request;
	const std::string read = "{\"protocol\":2,\"operation\":\"core_options\",\"expected_package_id\":\"" + id +
		"\",\"expected_generation\":7}";
	assert(Parse(read, &request).ok() && request.operation == Operation::core_options);
	assert(request.expected_package_id == id && request.expected_generation == 7);
	const std::string set = "{\"protocol\":2,\"operation\":\"set_core_option\",\"expected_package_id\":\"" + id +
		"\",\"expected_generation\":7,\"id\":70,\"value\":4}";
	assert(Parse(set, &request).ok() && request.operation == Operation::set_core_option);
	assert(request.core_option.id == 70 && request.core_option.value == 4);
	for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
		{"\"id\":70", "\"id\":0"}, {"\"id\":70", "\"id\":128"}, {"\"value\":4", "\"value\":256"},
		{"\"value\":4", "\"value\":-1"}, {",\"value\":4", ""}, {"set_core_option", "core_options"},
		{"\"expected_generation\":7", "\"expected_generation\":0"}}) {
		auto bad = set;
		bad.replace(bad.find(replacement.first), replacement.first.size(), replacement.second);
		ExpectError(bad, ErrorCode::invalid_request);
	}

	mister::CoreOption first, second;
	first.id = 70; first.value = 1; first.label = "System \"Type\""; first.values = {"Auto", "PAL"};
	second.id = 47; second.page = "Audio & Video"; second.label = "Palette"; second.values = {"A", "B"};
	second.disabled = second.next_launch = true;
	const std::vector<mister::CoreOption> options = {first, second};
	const std::string encoded = mister::daemon::EncodeResponse(2, true, Status{}, "v1", nullptr, nullptr, nullptr, nullptr, nullptr,
		nullptr, nullptr, nullptr, nullptr, &options);
	assert(encoded.find(",\"core_options\":[{\"id\":70,\"label\":\"System \\\"Type\\\"\",\"values\":[\"Auto\",\"PAL\"],\"value\":1},"
		"{\"id\":47,\"page\":\"Audio & Video\",\"label\":\"Palette\",\"values\":[\"A\",\"B\"],\"value\":0,\"disabled\":true,\"next_launch\":true}]") !=
		std::string::npos);
	assert(mister::daemon::EncodeResponse(2, true, Status{}, "v1").find("core_options") == std::string::npos);
}

std::string SlotTuple(const std::string& package, const std::string& slots)
{
	const std::string digest(64, 'e');
	return "{\"composition_id\":\"" + digest + "\",\"package_id\":\"" + package +
		"\",\"expansions\":" + slots + ",\"shell_sha256\":\"" + digest + "\",\"payload_sha256\":\"" +
		digest + "\",\"payload_size\":40408}";
}

void TestSlotCompositionProtocol()
{
	const std::string id(64, 'a');
	const std::string card4(64, '4'), card6(64, '6');
	const std::string paths = "[{\"slot\":4,\"path\":\"/cards/4\"},{\"slot\":6,\"path\":\"/cards/6\"}]";
	const std::string slots = "[{\"slot\":4,\"expansion_id\":\"" + card4 + "\"},{\"slot\":6,\"expansion_id\":\"" +
		card6 + "\"}]";
	const std::string prefix = "{\"protocol\":2,\"operation\":\"load_composed_core\",\"package_path\":\"/base\","
		"\"package_id\":\"" + id + "\",";
	const std::string composed = prefix + "\"expansions\":" + paths +
		",\"payload_path\":\"/composition/linked.rbf\",\"composition\":" + SlotTuple(id, slots) + "}";
	Request request;
	assert(Parse(composed, &request).ok());
	assert(request.operation == Operation::load_composed_core && request.package_id == id);
	const auto& parsed = request.composition_request;
	assert(parsed.expansion_path.empty() && parsed.payload_path == "/composition/linked.rbf");
	assert(parsed.expansions.size() == 2 && parsed.expansions[0].slot == 4 &&
		parsed.expansions[0].path == "/cards/4" && parsed.expansions[1].slot == 6);
	assert(parsed.composition.expansion_id.empty() && parsed.composition.expansions.size() == 2);
	assert(parsed.composition.expansions[1].slot == 6 &&
		parsed.composition.expansions[1].expansion_id == card6);
	assert(parsed.composition.id == std::string(64, 'e') && parsed.composition.payload_size == 40408);
	const std::string link = "{\"rom_id\":\"apple2-firmware\",\"map_sha256\":\"" + id + "\",\"source_sha256\":\"" +
		id + "\",\"source_size\":16384,\"programmed_sha256\":\"" + id + "\",\"programmed_size\":40408}";
	const std::string rom = "{\"protocol\":2,\"operation\":\"load_rom_composed_core\",\"package_path\":\"/base\","
		"\"package_id\":\"" + id + "\",\"expansions\":" + paths + ",\"payload_path\":\"/composition/linked.rbf\","
		"\"composition\":" + SlotTuple(id, slots) + ",\"programmed_path\":\"/programmed.rbf\",\"rom_link\":" + link + "}";
	assert(Parse(rom, &request).ok());
	assert(request.operation == Operation::load_rom_composed_core);
	assert(request.composition_request.expansions.size() == 2 && request.rom_link.source_size == 16384);
	const auto with_disk = rom.substr(0, rom.size() - 1) + ",\"initial_media\":{\"path\":\"/disk.st\",\"size\":737280,"
		"\"unit\":0,\"data_root\":\"/media-data\",\"game_id\":\"st-game\",\"base_media_id\":\"" + id + "\"}}";
	assert(Parse(with_disk, &request).ok() && request.has_initial_media);
	assert(request.operation == Operation::load_rom_composed_core && request.composition_request.expansions.size() == 2);

	// A slotted family machine binds its settings to the same game as
	// its optional initial disk. A half binding is never a plain load.
	auto bind = [](const std::string& base, const std::string& fields) {
		return base.substr(0, base.size() - 1) + "," + fields + "}";
	};
	const std::string root = R"("data_root":"/core-data")";
	const std::string game = R"("game_id":"st-game")";
	assert(Parse(bind(rom, root + "," + game), &request).ok());
	assert(request.operation == Operation::load_rom_composed_core && request.data_root == "/core-data" &&
		request.game_id == "st-game" && request.composition_request.expansions.size() == 2);
	assert(Parse(bind(with_disk, root + "," + game), &request).ok() && request.has_initial_media);
	assert(request.initial_media.binding.game_id == request.game_id);
	for (const auto& fields : {root, game, root + R"(,"game_id":"other-game")",
			root + R"(,"game_id":"../bad")", R"("data_root":"relative",)" + game})
		assert(!Parse(bind(with_disk, fields), &request).ok());
	assert(!Parse(bind(composed, root + "," + game), &request).ok());

	const std::string initialized = "{\"protocol\":2,\"operation\":\"load_initialized_composed_core\","
		"\"package_path\":\"/base\",\"package_id\":\"" + id + "\",\"expansions\":" + paths +
		",\"payload_path\":\"/composition/linked.rbf\",\"composition\":" + SlotTuple(id, slots) +
		",\"programmed_path\":\"/programmed.rbf\",\"programmed_sha256\":\"" + id + "\"}";
	assert(Parse(initialized, &request).ok());
	assert(request.operation == Operation::load_initialized_composed_core);
	assert(request.composition_request.composition.expansions.size() == 2);
	// Non-composed operations never accept expansions.
	ExpectError("{\"protocol\":2,\"operation\":\"load_rom_core\",\"package_path\":\"/base\",\"package_id\":\"" + id +
		"\",\"expansions\":" + paths + ",\"programmed_path\":\"/p.rbf\",\"rom_link\":" + link + "}",
		ErrorCode::invalid_request);
	for (const auto& replacement : std::vector<std::pair<std::string, std::string>>{
		{paths, "[]"},
		{paths, "[{\"slot\":6,\"path\":\"/cards/6\"},{\"slot\":4,\"path\":\"/cards/4\"}]"},
		{paths, "[{\"slot\":4,\"path\":\"/cards/4\"},{\"slot\":4,\"path\":\"/cards/6\"}]"},
		{paths, "[{\"slot\":0,\"path\":\"/cards/4\"},{\"slot\":6,\"path\":\"/cards/6\"}]"},
		{paths, "[{\"slot\":4,\"path\":\"/cards/4\"},{\"slot\":8,\"path\":\"/cards/6\"}]"},
		{paths, "[{\"slot\":4,\"path\":\"cards/4\"},{\"slot\":6,\"path\":\"/cards/6\"}]"},
		{paths, "[{\"slot\":4},{\"slot\":6,\"path\":\"/cards/6\"}]"},
		{paths, "[{\"slot\":4,\"path\":\"/cards/4\",\"id\":1},{\"slot\":6,\"path\":\"/cards/6\"}]"},
		{paths, "{\"slot\":4,\"path\":\"/cards/4\"}"},
		{slots, "[{\"slot\":4,\"expansion_id\":\"" + card4 + "\"}]"},
		{slots, "[{\"slot\":4,\"expansion_id\":\"" + card4 + "\"},{\"slot\":7,\"expansion_id\":\"" + card6 + "\"}]"},
		{slots, "[{\"slot\":4,\"expansion_id\":\"" + card4 + "\"},{\"slot\":6,\"expansion_id\":\"" +
			std::string(64, 'G') + "\"}]"},
		{slots, "[{\"slot\":4,\"expansion_id\":\"" + card4 + "\"},{\"slot\":6}]"},
		{"\"expansions\":" + slots, "\"expansion_id\":\"" + card4 + "\""},
		{"\"payload_size\":40408", "\"payload_size\":40407"},
		{"\"payload_size\":40408", "\"payload_size\":33554433"},
		{"\"payload_path\":\"/composition/linked.rbf\"", "\"payload_path\":\"relative.rbf\""},
		{"\"payload_path\":\"/composition/linked.rbf\",", ""},
		{"\"expansions\":" + paths, "\"expansions\":" + paths + ",\"expansion_path\":\"/cards/4\""}}) {
		auto bad = composed;
		const auto at = bad.find(replacement.first);
		assert(at != std::string::npos);
		bad.replace(at, replacement.first.size(), replacement.second);
		ExpectError(bad, ErrorCode::invalid_request);
	}
	// The tuple binds the requested package.
	auto other = composed;
	other.replace(other.rfind(id), id.size(), std::string(64, 'b'));
	ExpectError(other, ErrorCode::invalid_request);
	// Slot compositions serialize the same tuple under active_package.composition.
	Status status;
	status.active_package.package_id = id;
	status.active_package.composition = parsed.composition;
	const auto encoded = mister::daemon::EncodeResponse(2, true, status, "test");
	assert(encoded.find("\"composition\":{\"composition_id\":\"" + std::string(64, 'e') +
		"\",\"package_id\":\"" + id + "\",\"expansions\":" + slots + ",\"shell_sha256\":\"" +
		std::string(64, 'e') + "\",\"payload_sha256\":\"" + std::string(64, 'e') +
		"\",\"payload_size\":40408}") != std::string::npos);
	assert(encoded.find("\"expansion_id\":\"\"") == std::string::npos);
}

mister::CoreDescriptor ComputerFixtureDescriptor(bool media)
{
	mister::CoreDescriptor descriptor = FixtureDescriptor();
	descriptor.format = 3;
	descriptor.core.id = "fes.apple2";
	descriptor.core.name = "Synthetic FES Apple II";
	descriptor.abi = {"fes.computer", 1, 0};
	descriptor.rom = {"apple2-firmware", "firmware", 16384, "rom-map.json", 72424,
		"6dee28d88fbd574c21abc83e2b2a24ebc5c4685215cfd363ee122f6f01ba33fe"};
	descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true},
		{"fes.keyboard.hid", 1, 0, true}};
	if (media) {
		descriptor.interfaces.push_back({"fes.gamepad.ports", 1, 0, true});
		descriptor.interfaces.push_back({"fes.audio.pcm-s16-stereo-48k", 1, 0, true});
		descriptor.interfaces.push_back({"fes.media.apple2-floppy", 1, 0, true});
		descriptor.interfaces.push_back({"fes.expansion.apple2-bus", 1, 0, false});
	}
	return descriptor;
}

// Emitted with the production serializer; fixture updates are never hand JSON.
std::vector<std::string> ComputerResponseFixtures()
{
	Status status;
	status.state = State::idle;
	status.capabilities.programming_profiles = {"development-contained-v1", "fes-gp-v1"};
	status.capabilities.rom_linking = 1;
	status.capabilities.abis = {
		{"fes.application", 1, 0, {{"fes.audio.pcm-s16-stereo-48k", 1, 0},
			{"fes.expansion.coleco-bus", 1, 0},
			{"fes.gamepad", 1, 0}, {"fes.gamepad.ports", 1, 0}, {"fes.keypad.ports", 1, 0},
			{"fes.media.blob", 1, 0}, {"fes.media.blob-stream", 1, 0},
			{"fes.memory.hps-ddr", 1, 0}, {"fes.video.fixed-720p60", 1, 0}}},
		{"fes.computer", 1, 0, {{"fes.audio.pcm-s16-stereo-48k", 1, 0},
			{"fes.expansion.apple2-bus", 1, 0}, {"fes.gamepad.ports", 1, 0},
			{"fes.keyboard.hid", 1, 0}, {"fes.media.apple2-floppy", 1, 0},
			{"fes.media.atari-st-floppy", 1, 0},
			{"fes.video.fixed-720p60", 1, 0}}},
		{"fes.simple-computer", 1, 0, {{"fes.expansion.zx81-bus", 1, 0}, {"fes.keyboard", 1, 0},
			{"fes.media.blob", 1, 0}, {"fes.media.blob-stream", 1, 0},
			{"fes.video.fixed-720p60", 1, 0}}},
		{"fes.simple-game", 1, 0, {{"fes.gamepad", 1, 0}, {"fes.persistence.words", 1, 0},
			{"fes.pong.progress", 1, 0}, {"fes.video.fixed-720p60", 1, 0}}}};
	std::vector<std::string> lines;
	// Idle runtime advertises the computer ABI and its interfaces.
	auto computer_11 = status.capabilities.abis[1];
	computer_11.minor = 1;
	computer_11.interfaces.insert(computer_11.interfaces.end(), {
		{"fes.pc386.machine", 1, 0}, {"fes.persistence.words", 1, 0}, {"fes.rtc.wall-clock", 1, 0}});
	std::sort(computer_11.interfaces.begin(), computer_11.interfaces.end(),
		[](const auto& a, const auto& b) { return a.id < b.id; });
	status.capabilities.abis.insert(status.capabilities.abis.begin() + 2, computer_11);
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));

	// Running Apple II loaded with load_rom_core: unit 0 discovered empty.
	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.apple2";
	status.generation = 3;
	status.core_data.mode = "volatile";
	status.active_package.package_id = std::string(64, 'a');
	status.active_package.descriptor = ComputerFixtureDescriptor(true);
	status.active_package.observed = {status.active_package.descriptor.abi,
		status.active_package.descriptor.build.id};
	auto& link = status.active_package.rom_link;
	link.rom_id = "apple2-firmware";
	link.map_sha256 = status.active_package.descriptor.rom.sha256;
	link.source_sha256 = std::string(64, 'f');
	link.source_size = 16384;
	link.programmed_sha256 = std::string(64, '9');
	link.programmed_size = 1816338;
	status.capabilities.active_interfaces = {{"fes.audio.pcm-s16-stereo-48k", 1, 0},
		{"fes.expansion.apple2-bus", 1, 0}, {"fes.gamepad.ports", 1, 0}, {"fes.keyboard.hid", 1, 0},
		{"fes.media.apple2-floppy", 1, 0}, {"fes.video.fixed-720p60", 1, 0}};
	mister::MediaUnitCapability unit;
	unit.unit = 0;
	unit.interface = {"fes.media.apple2-floppy", 1, 0};
	unit.min_bytes = 143360;
	unit.max_bytes = 143360;
	unit.chunk_bytes = 512;
	unit.state = mister::MediaUnitState::empty;
	unit.saveable = false;
	status.capabilities.media_units = {unit};
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));

	// insert_media succeeded: unit 0 ready.
	status.capabilities.media_units[0].state = mister::MediaUnitState::ready;
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));

	// insert_media failed and its single eject also failed: not known ready,
	// execution still released and the generation still active.
	status.capabilities.media_units[0].state = mister::MediaUnitState::loading;
	status.error = {ErrorCode::io_failed,
		"FES GP command rejected with response 3; media eject failed: FES GP exchange "
		"deadline exceeded: opcode=10 index=0 request=1 ack=0", "input"};
	lines.push_back(mister::daemon::EncodeResponse(2, false, status, "fixture"));
	status.error = {};

	// Multi-slot composition loaded with load_rom_composed_core.
	status.generation = 4;
	status.capabilities.media_units[0].state = mister::MediaUnitState::empty;
	auto& composition = status.active_package.composition;
	composition.package_id = status.active_package.package_id;
	composition.expansions = {{4, std::string(64, '4')}, {7, std::string(64, '7')}};
	composition.shell_sha256 = status.active_package.descriptor.payload.sha256;
	composition.payload_sha256 = std::string(64, 'd');
	composition.payload_size = 1816338;
	// Physical sockets and the canonical misteross SlotCompositionID, so host
	// decoders that recompute the identity accept this status.
	std::string canonical("fes-composition-v2\0", 19);
	canonical += composition.package_id + std::string(1, '\0');
	for (const auto& slot : composition.expansions)
		canonical += std::to_string(slot.slot) + ":" + slot.expansion_id + std::string(1, '\0');
	canonical += composition.payload_sha256;
	mister::native::Sha256 hasher;
	hasher.Update(canonical.data(), canonical.size());
	composition.id = mister::native::Sha256Hex(hasher.Final());
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));

	// A computer without media interfaces still reports an empty unit list.
	status.generation = 5;
	status.active_package.composition = {};
	status.active_package.descriptor = ComputerFixtureDescriptor(false);
	status.capabilities.active_interfaces = {{"fes.keyboard.hid", 1, 0},
		{"fes.video.fixed-720p60", 1, 0}};
	status.capabilities.media_units.clear();
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));

	// A keyboard snapshot for a package without fes.keyboard.hid is rejected.
	status.error = {ErrorCode::unsupported_interface,
		"keyboard HID requires fes.computer with fes.keyboard.hid", "compatibility"};
	status.generation = 6;
	status.core = "fes.application-demo";
	status.active_package.descriptor = FixtureDescriptor();
	status.active_package.descriptor.core.id = "fes.application-demo";
	status.active_package.descriptor.core.name = "Synthetic FES application";
	status.active_package.descriptor.abi = {"fes.application", 1, 0};
	status.active_package.descriptor.interfaces = {{"fes.video.fixed-720p60", 1, 0, true}};
	status.active_package.observed = {status.active_package.descriptor.abi,
		status.active_package.descriptor.build.id};
	status.active_package.rom_link = {};
	status.capabilities.active_interfaces = {{"fes.video.fixed-720p60", 1, 0}};
	lines.push_back(mister::daemon::EncodeResponse(2, false, status, "fixture"));

	// A live Atari ST keeps its 1.0 package ABI while runtime advertises 1.0
	// and 1.1 as distinct supported versions of fes.computer.
	status.error = {};
	status.state = State::running_development;
	status.execution = Execution::development;
	status.core = "fes.atari-st";
	status.generation = 7;
	status.active_package.package_id = std::string(64, 'd');
	status.active_package.descriptor = FixtureDescriptor();
	status.active_package.descriptor.format = 2;
	status.active_package.descriptor.core = {"fes.atari-st", "Synthetic FES Atari ST",
		"Synthetic test-only core bundle fixture; never deploy.", "0.1.0", ""};
	status.active_package.descriptor.abi = {"fes.computer", 1, 0};
	status.active_package.descriptor.interfaces = {
		{"fes.video.fixed-720p60", 1, 0, true}, {"fes.keyboard.hid", 1, 0, true},
		{"fes.media.atari-st-floppy", 1, 0, true}};
	status.active_package.descriptor.build.repository = "https://example.invalid/fes-atari-st";
	status.active_package.observed = {status.active_package.descriptor.abi,
		status.active_package.descriptor.build.id};
	status.capabilities.active_interfaces = {{"fes.keyboard.hid", 1, 0},
		{"fes.media.atari-st-floppy", 1, 0}, {"fes.video.fixed-720p60", 1, 0}};
	status.capabilities.media_units.clear();
	unit = mister::MediaUnitCapability{};
	unit.unit = 0;
	unit.interface = {"fes.media.atari-st-floppy", 1, 0};
	unit.min_bytes = 737280;
	unit.max_bytes = 737280;
	unit.chunk_bytes = 512;
	unit.state = mister::MediaUnitState::empty;
	unit.saveable = false;
	status.capabilities.media_units = {unit};
	lines.push_back(mister::daemon::EncodeResponse(2, true, status, "fixture"));
	return lines;
}

void TestComputerResponseFixtures()
{
	const auto lines = ComputerResponseFixtures();
	assert(ReadLines("tests/fixtures/protocol-v2-computer-responses.jsonl") == lines);
	assert(lines[0].find("\"media_units\"") == std::string::npos);
	assert(lines[1].find("\"media_units\":[{\"unit\":0,\"interface\":{\"id\":\"fes.media.apple2-floppy\","
		"\"major\":1,\"minor\":0},\"min_bytes\":143360,\"max_bytes\":143360,\"chunk_bytes\":512,"
		"\"state\":\"empty\",\"saveable\":false}]") != std::string::npos);
	assert(lines[2].find("\"state\":\"ready\"") != std::string::npos);
	assert(lines[3].find("\"state\":\"loading\"") != std::string::npos);
	assert(lines[4].find("\"expansions\":[{\"slot\":4,") != std::string::npos);
	assert(lines[5].find("\"media_units\":[]") != std::string::npos);
	assert(lines[6].find("\"media_units\"") == std::string::npos);
	assert(lines.size() == 8);
	assert(lines[7].find("\"core\":\"fes.atari-st\"") != std::string::npos);
	assert(lines[7].find("\"id\":\"fes.computer\",\"major\":1,\"minor\":0") != std::string::npos);
	assert(lines[7].find("\"id\":\"fes.computer\",\"major\":1,\"minor\":1") != std::string::npos);
	for (const auto& line : lines) {
		const auto v10 = line.find("{\"id\":\"fes.computer\",\"major\":1,\"minor\":0");
		const auto v11 = line.find("{\"id\":\"fes.computer\",\"major\":1,\"minor\":1");
		assert(v10 != std::string::npos && v11 != std::string::npos && v10 < v11);
	}
}

void TestMenuProtocolRequestsAndStatus()
{
 mister::daemon::json::Value deep;std::string message;
 const std::string nested=R"({"a":{"b":{"c":{"d":{"e":1}}}}})";
 assert(!mister::daemon::json::Parse(nested,&deep,&message));
 assert(mister::daemon::json::ParseResponse(nested,&deep,&message));

 mister::Status status;status.menu_display.available=true;status.menu_display.generation=2;status.menu_display.displayed_sequence=9;
 // Status names the slot format the client draws, not a staging format.
 const auto listed=mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,nullptr);
 assert(listed.find("\"slots\":2,\"format\":\"bgrx8888\"")!=std::string::npos);
 assert(listed.find("staging_format")==std::string::npos&&listed.find("\"damage\"")==std::string::npos);
 mister::daemon::MenuFrameReply reply;reply.generation=1;reply.slot=1;reply.displayed_sequence=3;
 // A completed present reports where its time went.
 reply.clean_us=700;reply.blit_us=8100;reply.submit_us=12;reply.scanout_wait_us=9000;
 const auto response=mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,&reply);
 assert(response.find("\"menu_frame\":{\"generation\":1,\"slot\":1,\"displayed_sequence\":3,\"underflows\":0,"
  "\"timing\":{\"clean_us\":700,\"blit_us\":8100,\"submit_us\":12,\"scanout_wait_us\":9000}}")!=std::string::npos);
 // Status does not report the blitter; the grant does.
 status.menu_display.blitter=true;
 assert(mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,nullptr).find("blitter")==std::string::npos);
 mister::daemon::MenuFrameReply prepared;prepared.kind=mister::daemon::MenuFrameReply::Kind::prepared;prepared.generation=1;prepared.slot=0;prepared.preparation=4;
 const auto begun=mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,&prepared);
 assert(begun.find("\"menu_frame\":{\"generation\":1,\"slot\":0,\"preparation\":4}")!=std::string::npos);
 mister::daemon::MenuFrameReply granted;granted.kind=mister::daemon::MenuFrameReply::Kind::granted;granted.generation=1;
 const auto window=mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,&granted);
 assert(window.find("\"menu_frame\":{\"generation\":1,\"format\":\"bgrx8888\",\"slots\":2,\"slot_bytes\":4194304}")!=std::string::npos);
 // A blitter grant also names its firmware's menu-blitter minor and where
 // its lists and heap lie in the window.
 granted.blitter=true;granted.blitter_minor=1;
 const auto blitter=mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,&granted);
 assert(blitter.find("\"menu_frame\":{\"generation\":1,\"format\":\"bgrx8888\",\"slots\":2,\"slot_bytes\":4194304,"
  "\"blitter\":{\"minor\":1,\"list_offset\":8388608,\"commands\":32768,\"command_bytes\":32,\"heap_offset\":16777216,\"heap_bytes\":67108864}}")!=std::string::npos);

 // The live re-read is absent until a health check has measured something,
 // so a client cannot mistake "not measured" for a healthy display. The
 // transmitter reads are present only when the board owns the ADV7513.
 assert(listed.find("\"live\"")==std::string::npos);
 mister::Status live_status=status;
 live_status.menu_display.live.read=true;live_status.menu_display.live.enabled=true;
 live_status.menu_display.live.displayed_sequence=9;live_status.menu_display.live.underflows_total=3;
 const auto display_only=mister::daemon::EncodeResponse(2,true,live_status,"test",nullptr,nullptr,nullptr);
 // An unmeasured verdict says so rather than leaving the client to compare
 // the sampled sequence with its own present, which are two instants apart.
 assert(display_only.find("\"live\":{\"enabled\":true,\"faulted\":false,\"quiesced\":false,"
  "\"displayed_sequence\":9,\"scanout_frame\":\"unknown\",\"underflows_total\":3,"
  "\"recovery_abandoned\":false}")!=std::string::npos);
 // The two measured verdicts travel beside the sample they were made from.
 live_status.menu_display.live.scanout_frame=mister::MenuScanoutFrame::matching;
 const auto matching=mister::daemon::EncodeResponse(2,true,live_status,"test",nullptr,nullptr,nullptr);
 assert(matching.find("\"displayed_sequence\":9,\"scanout_frame\":\"matching\",")!=std::string::npos);
 live_status.menu_display.live.scanout_frame=mister::MenuScanoutFrame::mismatched;
 const auto mismatched=mister::daemon::EncodeResponse(2,true,live_status,"test",nullptr,nullptr,nullptr);
 assert(mismatched.find("\"displayed_sequence\":9,\"scanout_frame\":\"mismatched\",")!=std::string::npos);
 live_status.menu_display.live.scanout_frame=mister::MenuScanoutFrame::unknown;
 // A loss the runtime has stopped recovering travels with the sample that
 // describes it: a client must not present to force recovery it withheld.
 live_status.menu_display.live.recovery_abandoned=true;
 const auto abandoned=mister::daemon::EncodeResponse(2,true,live_status,"test",nullptr,nullptr,nullptr);
 assert(abandoned.find("\"underflows_total\":3,\"recovery_abandoned\":true}")!=std::string::npos);
 live_status.menu_display.live.recovery_abandoned=false;
 live_status.menu_display.live.link=true;live_status.menu_display.live.hot_plug=true;
 live_status.menu_display.live.rx_sense=true;live_status.menu_display.live.pll_lock=true;
 live_status.menu_display.live.vic=4;
 const auto with_link=mister::daemon::EncodeResponse(2,true,live_status,"test",nullptr,nullptr,nullptr);
 assert(with_link.find("\"live\":{\"enabled\":true,\"faulted\":false,\"quiesced\":false,"
  "\"displayed_sequence\":9,\"scanout_frame\":\"unknown\",\"underflows_total\":3,\"recovery_abandoned\":false,"
  "\"transmitter\":{\"hot_plug\":true,\"rx_sense\":true,"
  "\"pll_lock\":true,\"vic\":4}}")!=std::string::npos);

 status.menu_display.frame_mapping=true;granted.frame_mapping=true;granted.blitter=false;
 const auto frame_mapping=mister::daemon::EncodeResponse(2,true,status,"test",nullptr,nullptr,&granted);
 const auto marker=frame_mapping.find("\"frame_mapping\":true");
 assert(marker!=std::string::npos&&frame_mapping.find("\"frame_mapping\":true",marker+1)!=std::string::npos);

 Request request;
 assert(Parse(R"({"protocol":2,"operation":"menu_frame_grant","expected_generation":7})",&request).ok());
 assert(request.operation==mister::daemon::Operation::menu_frame_grant&&request.expected_generation==7);
 assert(!request.frame_mapping);
 assert(Parse(R"({"protocol":2,"operation":"menu_frame_grant","expected_generation":7,"frame_mapping":true})",&request).ok()&&request.frame_mapping);
 assert(!Parse(R"({"protocol":2,"operation":"menu_frame_grant","expected_generation":7,"frame_mapping":1})",&request).ok());
 assert(!Parse(R"({"protocol":2,"operation":"menu_frame_begin","expected_generation":7,"frame_mapping":true})",&request).ok());

 assert(Parse(R"({"protocol":2,"operation":"menu_frame_begin","expected_generation":18446744073709551615})",&request).ok());
 assert(request.operation==mister::daemon::Operation::menu_frame_begin&&request.expected_generation==UINT64_MAX);
 assert(Parse(R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":1})",&request).ok());
 assert(request.operation==mister::daemon::Operation::menu_frame_commit&&request.menu_slot==1&&request.menu_draw.written.empty());
 // A commit may name the regions it wrote, which the runtime writes back.
 assert(Parse(R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":0,"written":[[0,0,1280,720],[13,40,101,30]]})",&request).ok());
 assert(request.menu_draw.written.size()==2&&request.menu_draw.written[1].x==13&&request.menu_draw.written[1].y==40&&
  request.menu_draw.written[1].w==101&&request.menu_draw.written[1].h==30);
 // A list commit names the commands the blitter draws the slot from, and
 // the heap bytes uploaded since the last frame, which the runtime writes back.
 assert(Parse(R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":1,"list":{"first":32760,"count":8}})",&request).ok());
 assert(request.menu_draw.blit&&request.menu_draw.first==32760&&request.menu_draw.count==8&&
  request.menu_draw.written.empty()&&request.menu_draw.uploaded.empty());
 assert(Parse(R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":1,"list":{"first":0,"count":32768},)"
  R"("uploaded":[[16777216,4],[83886076,4]]})",&request).ok());
 assert(request.menu_draw.count==32768&&request.menu_draw.uploaded.size()==2&&request.menu_draw.uploaded[0].offset==16777216&&
  request.menu_draw.uploaded[1].offset==83886076&&request.menu_draw.uploaded[1].bytes==4);
 std::string spans;for(int i=0;i<17;++i)spans+=std::string(i?",":"")+"[16777216,4]";
 const std::string listed_commit=R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":0,)";
 for(const auto& tail:{R"("list":{"first":0,"count":0}})",R"("list":{"first":32768,"count":1}})",R"("list":{"first":32760,"count":9}})",
  R"("list":{"first":0}})",R"("list":{"first":0,"count":1,"slot":1}})",R"("list":[0,1]})",R"("list":{"first":-1,"count":1}})",
  R"("list":{"first":0,"count":1},"written":[[0,0,8,8]]})",R"("uploaded":[[16777216,4]]})",
  R"("list":{"first":0,"count":1},"uploaded":[]})",R"("list":{"first":0,"count":1},"uploaded":[[16777212,4]]})",
  R"("list":{"first":0,"count":1},"uploaded":[[83886076,5]]})",R"("list":{"first":0,"count":1},"uploaded":[[83886080,1]]})",
  R"("list":{"first":0,"count":1},"uploaded":[[16777216,0]]})",R"("list":{"first":0,"count":1},"uploaded":[[16777216]]})",
  R"("list":{"first":0,"count":1},"uploaded":{}})"})
  ExpectError(listed_commit+tail,ErrorCode::invalid_request);
 ExpectError(listed_commit+R"("list":{"first":0,"count":1},"uploaded":[)"+spans+"]}",ErrorCode::invalid_request);
 std::string many;for(int i=0;i<17;++i)many+=std::string(i?",":"")+"[0,0,8,8]";
 const std::string commit=R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":0,"written":)";
 for(const auto& written:{std::string("[]"),std::string("[[0,0,0,8]]"),std::string("[[1273,0,8,8]]"),std::string("[[0,713,8,8]]"),
  std::string("[[0,0,8]]"),std::string("[[0,0,8,\"8\"]]"),std::string("{}"),"["+many+"]"})
  ExpectError(commit+written+"}",ErrorCode::invalid_request);
 for(const auto& line:{R"({"protocol":2,"operation":"menu_frame_grant","expected_generation":0})",
  R"({"protocol":2,"operation":"menu_frame_begin","expected_generation":1,"byte_count":3686400})",
  R"({"protocol":2,"operation":"menu_frame_commit","generation":1})",
  R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":2})",
  R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":-1})",
  R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":0,"damage":{"base_sequence":9,"rects":[[0,0,8,8]]}})",
  R"({"protocol":2,"operation":"menu_frame_begin","expected_generation":1,"written":[[0,0,8,8]]})",
  R"({"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":0,"address":805306368})"})
  ExpectError(line,ErrorCode::invalid_request);
}

void TestSessionDisplayRequestAndBoundStatus()
{
 const std::string prefix="{\"protocol\":2,\"operation\":\"session_display\",\"expected_package_id\":\""+std::string(64,'a')+"\",\"expected_generation\":7,";
 Request request;
 assert(Parse(prefix+"\"visible\":true,\"focus\":\"launcher\"}",&request).ok());
 assert(request.operation==Operation::session_display&&request.visible&&request.launcher_focus&&request.expected_generation==7);
 assert(request.expected_package_id==std::string(64,'a'));
 assert(Parse(prefix+"\"visible\":true,\"focus\":\"machine\"}",&request).ok()&&request.visible&&!request.launcher_focus);
 assert(Parse(prefix+"\"visible\":false,\"focus\":\"machine\"}",&request).ok()&&!request.visible&&!request.launcher_focus);
 for(const auto& suffix:{"\"visible\":0,\"focus\":\"machine\"}","\"visible\":\"true\",\"focus\":\"machine\"}",
  "\"visible\":null,\"focus\":\"machine\"}","\"visible\":true,\"focus\":\"machine\",\"extra\":1}","\"other\":true}",
  "\"visible\":true}","\"visible\":true,\"focus\":null}","\"visible\":true,\"focus\":\"menu\"}",
  "\"visible\":true,\"focus\":true}","\"visible\":false,\"focus\":\"launcher\"}"})
  ExpectError(prefix+suffix,ErrorCode::invalid_request);
 ExpectError(R"({"protocol":2,"operation":"session_display","expected_package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expected_generation":0,"visible":true,"focus":"launcher"})",ErrorCode::invalid_request);
 Status status;status.menu_display.session=true;status.menu_display.core_generation=7;status.menu_display.package_id=std::string(64,'a');
 status.menu_display.picture={312,90,656,540};
 auto response=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(response.find("\"session\":true,\"core_generation\":7,\"focus\":\"machine\",\"picture\":[312,90,656,540]")!=std::string::npos);
 assert(response.find("\"paused\"")==std::string::npos);
 status.menu_display.paused="l";
 assert(mister::daemon::EncodeResponse(2,true,status,"test").find("\"picture\":[312,90,656,540],\"paused\":\"l\",")!=std::string::npos);
 status.menu_display.launcher_focus=true;
 response=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(response.find("\"core_generation\":7,\"focus\":\"launcher\",")!=std::string::npos);
 status.menu_display.launcher_focus=false;
 assert(response.find("\"menu_display\":{\"available\":false")!=std::string::npos);
 status.menu_display.session=false;status.menu_display.core_generation=0;status.menu_display.available=true;
 const auto idle=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(idle.find("\"session\"")==std::string::npos&&idle.find("\"core_generation\"")==std::string::npos&&
  idle.find("\"picture\"")==std::string::npos&&idle.find("\"focus\"")==std::string::npos);
 status.menu_display.session=true;status.menu_display.core_generation=8;status.menu_display.picture={0,0,0,0};
 const auto no_picture=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(no_picture.find("\"session\":true,\"core_generation\":8,\"focus\":\"machine\"")!=std::string::npos&&
  no_picture.find("\"picture\"")==std::string::npos);
}

std::vector<std::string> PartsResponseFixtures() {
 Status status;status.state=State::running_development;status.execution=Execution::development;
 status.core="fes.coleco";status.generation=1;status.core_data.mode="volatile";
 status.active_package.package_id=std::string(64,'a');
 auto& d=status.active_package.descriptor;d=FixtureDescriptor();d.core.id=status.core;d.abi={"fes.application",1,0};
 d.interfaces={{"fes.video.fixed-720p60",1,0,true},{"fes.expansion.coleco-bus",2,0,false},{"fes.fabric.video.raster-rgb888",1,0,false}};
 status.active_package.observed={d.abi,d.build.id};
 status.capabilities.programming_profiles={"development-contained-v1","fes-gp-v1"};
 status.capabilities.abis={{"fes.application",1,0,{{"fes.video.fixed-720p60",1,0}}}};
 status.capabilities.active_interfaces={{"fes.video.fixed-720p60",1,0}};
 auto& c=status.active_package.composition;c.package_id=status.active_package.package_id;c.layout="fes.coleco-video.parts/1";
 c.shell_sha256=d.payload.sha256;c.payload_sha256=std::string(64,'d');c.payload_size=40408;
 c.parts={{"video",std::string(64,'c')}};
 std::vector<std::string> output;
 for(bool with_cpu:{false,true}) {
  if(with_cpu)c.parts.insert(c.parts.begin(),{"expansion",std::string(64,'b')});
  std::string material="fes-parts-composition-v1"+std::string(1,'\0')+c.package_id+std::string(1,'\0')+c.layout+std::string(1,'\0');
  for(const auto& p:c.parts)material+=p.role+":"+p.part_id+std::string(1,'\0');
  material+=c.payload_sha256;
  mister::native::Sha256 hash;hash.Update(material.data(),material.size());c.id=mister::native::Sha256Hex(hash.Final());
  output.push_back(mister::daemon::EncodeResponse(2,true,status,"fixture"));
 }
 return output;
}

void TestLibraryDiskProtocol()
{
 const std::string a(64,'a'),b(64,'b');Request parsed;
 const std::string prefix="{\"protocol\":2,\"operation\":\"insert_library_media\",\"path\":\"/disk.st\",\"expected_package_id\":\""+a+"\",\"expected_generation\":7,\"unit\":0,\"size\":737280,\"data_root\":\"/data\",\"game_id\":\"atari-st-desktop\",\"base_media_id\":\""+b+"\"}";
 assert(Parse(prefix,&parsed).ok()&&parsed.operation==Operation::insert_library_media&&parsed.media_binding.game_id=="atari-st-desktop");
 auto pcxt=prefix;pcxt.replace(pcxt.find("737280"),6,"368640");
 assert(Parse(pcxt,&parsed).ok()&&parsed.media_size==mister::native::generated::FesComputerPcxtFloppyBytes);
 pcxt.replace(pcxt.find("368640"),6,"368639");assert(!Parse(pcxt,&parsed).ok());
 for(const auto& pair:std::vector<std::pair<std::string,std::string>>{{"737280","737279"},{"atari-st-desktop","../escape"},{"/data","relative"},{b,std::string(64,'B')}}){auto bad=prefix;bad.replace(bad.find(pair.first),pair.first.size(),pair.second);assert(!Parse(bad,&parsed).ok());}
 const std::string save="{\"protocol\":2,\"operation\":\"save_media\",\"expected_package_id\":\""+a+"\",\"expected_generation\":7,\"unit\":0}";
 assert(Parse(save,&parsed).ok()&&parsed.operation==Operation::save_media);
 const std::string tape="{\"protocol\":2,\"operation\":\"capture_zx81_tape\",\"path\":\"/tmp/program.p\",\"expected_package_id\":\""+a+"\",\"expected_generation\":7}";
 assert(Parse(tape,&parsed).ok()&&parsed.operation==Operation::capture_zx81_tape&&parsed.media_path=="/tmp/program.p");
 assert(!Parse(std::string("{\"protocol\":2,\"operation\":\"capture_zx81_tape\",\"path\":\"relative.p\",\"expected_package_id\":\"")+a+"\",\"expected_generation\":7}",&parsed).ok());
 const std::string acknowledge="{\"protocol\":2,\"operation\":\"acknowledge_zx81_tape\",\"expected_package_id\":\""+a+"\",\"expected_generation\":7}";
 assert(Parse(acknowledge,&parsed).ok()&&parsed.operation==Operation::acknowledge_zx81_tape&&parsed.expected_package_id==a&&parsed.expected_generation==7);
 assert(!Parse(std::string("{\"protocol\":2,\"operation\":\"acknowledge_zx81_tape\",\"expected_package_id\":\"")+a+"\",\"expected_generation\":7,\"path\":\"/tmp/other\"}",&parsed).ok());
 auto extra=save;extra.insert(extra.size()-1,",\"path\":\"/unused\"");assert(!Parse(extra,&parsed).ok());
 Status status;status.generation=7;status.active_package.package_id=a;status.active_package.descriptor.abi={"fes.computer",1,0};status.capabilities.media_units.resize(1);auto& u=status.capabilities.media_units[0];u.persistence_mode="persistent";u.game_id="atari-st-desktop";u.base_media_id=b;u.revision=a;
 const auto encoded=mister::daemon::EncodeResponse(2,true,status,"test");assert(encoded.find("\"persistence\":{\"mode\":\"persistent\"")!=std::string::npos);
}

void TestDeveloperPartsProtocol() {
 const std::string a(64,'a'),b(64,'b'),c(64,'c');
 const std::string tuple="{\"composition_id\":\""+a+"\",\"package_id\":\""+a+
  "\",\"layout\":\"fes.coleco-video.parts/1\",\"parts\":[{\"role\":\"video\",\"part_id\":\""+b+
  "\"}],\"shell_sha256\":\""+b+"\",\"payload_sha256\":\""+c+"\",\"payload_size\":40408}";
 const auto request=[&](const std::string& operation) {
  return "{\"protocol\":2,\"operation\":\""+operation+"\",\"package_path\":\"/tmp/p\",\"package_id\":\""+a+
   "\",\"parts\":[{\"role\":\"video\",\"path\":\"/tmp/v\"}],\"payload_path\":\"/tmp/l/linked.rbf\",\"composition\":"+tuple+"}";
 };
 Request parsed;assert(Parse(request("load_parts_core"),&parsed).ok());
 std::string st=request("load_rom_composed_core");const std::string old="fes.coleco-video.parts/1";st.replace(st.find(old),old.size(),"fes.atari-st-video.parts/1");
 st.insert(st.size()-1,",\"programmed_path\":\"/tmp/rom/programmed.rbf\",\"rom_link\":{\"rom_id\":\"atari-st-firmware\",\"map_sha256\":\""+a+"\",\"source_sha256\":\""+b+"\",\"source_size\":196608,\"programmed_sha256\":\""+c+"\",\"programmed_size\":50000}");
 assert(Parse(st,&parsed).ok()&&parsed.operation==Operation::load_rom_composed_core&&parsed.composition_request.parts.size()==1&&parsed.composition_request.composition.layout=="fes.atari-st-video.parts/1"&&parsed.rom_link.source_size==196608);
 assert(!Parse(request("load_rom_composed_core"),&parsed).ok());auto invalidst=st;invalidst.insert(invalidst.size()-1,",\"expansions\":[]");assert(!Parse(invalidst,&parsed).ok());invalidst=st;invalidst.replace(invalidst.find("fes.atari-st-video.parts/1"),25,"fes.atari-st-video.parts/2");assert(!Parse(invalidst,&parsed).ok());
 assert(Parse(request("load_parts_core"),&parsed).ok());

 assert(parsed.operation==mister::daemon::Operation::load_parts_core&&parsed.data_root.empty()&&parsed.composition_request.parts.size()==1);
 assert(Parse(request("inspect_parts_core"),&parsed).ok());
 assert(parsed.operation==mister::daemon::Operation::inspect_parts_core);
 std::string persistent=request("load_parts_core");persistent.insert(1,"\"data_root\":\"/tmp/data\",");
 assert(!Parse(persistent,&parsed).ok());
 assert(!Parse(request("load_parts_library_core"),&parsed).ok());
 std::string library=request("load_parts_library_core");library.insert(1,"\"data_root\":\"/tmp/data\",");
 assert(Parse(library,&parsed).ok());
 assert(parsed.operation==mister::daemon::Operation::load_parts_library_core&&parsed.data_root=="/tmp/data");
 library.replace(library.find("/tmp/data"),9,"relative");assert(!Parse(library,&parsed).ok());
 assert(!Parse(request("load_composed_core"),&parsed).ok());
 std::string unknown=request("load_parts_core");
 unknown.replace(unknown.find("\"role\":\"video\""),14,"\"role\":\"other\"");assert(!Parse(unknown,&parsed).ok());
 mister::Status status;status.state=mister::State::running_development;status.execution=mister::Execution::development;
 status.active_package.package_id=a;status.active_package.composition.id=a;status.active_package.composition.package_id=a;
 status.active_package.composition.layout="fes.coleco-video.parts/1";status.active_package.composition.parts={{"video",b}};
 status.active_package.composition.shell_sha256=b;status.active_package.composition.payload_sha256=c;status.active_package.composition.payload_size=40408;
 const std::string encoded=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(encoded.find("\"parts\":[{\"role\":\"video\",\"part_id\":")!=std::string::npos);
 assert(encoded.find("\"expansion_id\":")==std::string::npos);
 for (const auto& operation:{"load_parts_core","inspect_parts_core","load_parts_library_core"}) {
  std::string native=request(operation);
  native.replace(native.find("fes.coleco-video.parts/1"),24,"fes.coleco-native-video.parts/1");
  if (std::string(operation)=="load_parts_library_core") native.insert(1,"\"data_root\":\"/tmp/data\",");
  assert(Parse(native,&parsed).ok());
  assert(parsed.composition_request.composition.layout=="fes.coleco-native-video.parts/1");
  native.replace(native.find("native-video.parts/1"),20,"native-video.parts/2");
  assert(!Parse(native,&parsed).ok());
 }
 status.active_package.composition.layout="fes.coleco-native-video.parts/1";
 const std::string native_encoded=mister::daemon::EncodeResponse(2,true,status,"test");
 assert(native_encoded.find("\"layout\":\"fes.coleco-native-video.parts/1\"")!=std::string::npos);
}

// inspect_media_data and discard_media_data name one saved record.
void TestMediaDataRecordProtocol()
{
	const std::string base(64, 'a'), revision(64, 'b');
	const std::string identity = "\"data_root\":\"/data/media\",\"core_id\":\"fes.atari-st\","
		"\"game_id\":\"atari-st-desktop\",\"base_media_id\":\"" + base + "\",\"unit\":0";
	Request request;
	assert(Parse("{\"protocol\":2,\"operation\":\"inspect_media_data\"," + identity + "}", &request).ok());
	assert(request.operation == Operation::inspect_media_data && request.media_query.data_root == "/data/media" &&
		request.media_query.core_id == "fes.atari-st" && request.media_query.game_id == "atari-st-desktop" &&
		request.media_query.base_media_id == base && request.media_query.unit == 0);
	assert(Parse("{\"protocol\":2,\"operation\":\"discard_media_data\"," + identity +
		",\"expected_revision\":\"" + revision + "\"}", &request).ok());
	assert(request.operation == Operation::discard_media_data && request.expected_revision == revision);
	assert(Parse("{\"protocol\":2,\"operation\":\"export_media_data\"," + identity +
		",\"expected_revision\":\"" + revision + "\",\"path\":\"/tmp/export.st\"}", &request).ok());
	assert(request.operation == Operation::export_media_data && request.expected_revision == revision &&
		request.media_path == "/tmp/export.st" && request.media_query.game_id == "atari-st-desktop");
	assert(!Parse("{\"protocol\":2,\"operation\":\"export_media_data\"," + identity +
		",\"expected_revision\":\"" + revision + "\"}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"export_media_data\"," + identity +
		",\"expected_revision\":\"" + revision + "\",\"path\":\"export.st\"}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"discard_media_data\"," + identity +
		",\"expected_revision\":\"" + revision + "\",\"path\":\"/tmp/export.st\"}", &request).ok());
	// Inspect takes no revision; discard needs a real one.
	assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_media_data\"," + identity +
		",\"expected_revision\":\"" + revision + "\"}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"discard_media_data\"," + identity + "}", &request).ok());
	assert(!Parse("{\"protocol\":2,\"operation\":\"discard_media_data\"," + identity +
		",\"expected_revision\":\"absent\"}", &request).ok());
	for (const std::string& bad : std::vector<std::string>{
			"\"data_root\":\"data\",\"core_id\":\"fes.atari-st\",\"game_id\":\"g\",\"base_media_id\":\"" + base + "\",\"unit\":0",
			"\"data_root\":\"/d\",\"core_id\":\"Fes\",\"game_id\":\"g\",\"base_media_id\":\"" + base + "\",\"unit\":0",
			"\"data_root\":\"/d\",\"core_id\":\"fes.atari-st\",\"game_id\":\"-g\",\"base_media_id\":\"" + base + "\",\"unit\":0",
			"\"data_root\":\"/d\",\"core_id\":\"fes.atari-st\",\"game_id\":\"g\",\"base_media_id\":\"abc\",\"unit\":0",
			"\"data_root\":\"/d\",\"core_id\":\"fes.atari-st\",\"game_id\":\"g\",\"base_media_id\":\"" + base + "\",\"unit\":1",
			"\"data_root\":\"/d\",\"core_id\":\"fes.atari-st\",\"game_id\":\"g\",\"base_media_id\":\"" + base + "\""})
		assert(!Parse("{\"protocol\":2,\"operation\":\"inspect_media_data\"," + bad + "}", &request).ok());
	mister::MediaDataInspection state;
	const std::string absent = mister::daemon::EncodeResponse(2, true, Status{}, "fixture", nullptr, nullptr, nullptr, &state);
	assert(absent.find(",\"media_data\":{\"state\":\"absent\",\"revision\":\"absent\",\"bytes\":0,\"changed\":false}}") != std::string::npos);
	state.state = "present";
	state.revision = revision;
	state.bytes = 737453;
	state.changed = true;
	const std::string present = mister::daemon::EncodeResponse(2, true, Status{}, "fixture", nullptr, nullptr, nullptr, &state);
	assert(present.find(",\"media_data\":{\"state\":\"present\",\"revision\":\"" + revision + "\",\"bytes\":737453,\"changed\":true}}") != std::string::npos);
	assert(mister::daemon::EncodeResponse(2, true, Status{}, "fixture").find("media_data") == std::string::npos);
}

void TestCpuHdmiProtocolParsingAndEncoding()
{
	Request req;
	assert(Parse(R"({"protocol":2,"operation":"cpu_hdmi_start"})", &req).ok());
	assert(req.operation == Operation::cpu_hdmi &&
		req.cpu_hdmi.action == mister::CpuHdmiAction::start &&
		req.cpu_hdmi.scale == mister::CpuHdmiScaleMode::bilinear &&
		req.cpu_hdmi.mode == mister::CpuHdmiDeliveryMode::frame &&
		req.cpu_hdmi.stripes == 8 &&
		req.cpu_hdmi.crt == mister::CpuHdmiCrtMode::none &&
		req.cpu_hdmi.cpu == -1 && req.cpu_hdmi.realtime && req.cpu_hdmi.poll_us == 100);
	assert(Parse(R"({"protocol":2,"operation":"cpu_hdmi_start","scale":"nearest","mode":"beam","stripes":12,"crt":"crt_full","cpu":3,"realtime":false,"poll_us":250})", &req).ok());
	assert(req.cpu_hdmi.scale == mister::CpuHdmiScaleMode::nearest &&
		req.cpu_hdmi.mode == mister::CpuHdmiDeliveryMode::beam &&
		req.cpu_hdmi.stripes == 12 &&
		req.cpu_hdmi.crt == mister::CpuHdmiCrtMode::crt_full &&
		req.cpu_hdmi.cpu == 3 && !req.cpu_hdmi.realtime && req.cpu_hdmi.poll_us == 250);
	assert(Parse(R"({"protocol":2,"operation":"cpu_hdmi_start","mode":"stripe","crt":"shadow_mask"})", &req).ok());
	assert(req.cpu_hdmi.mode == mister::CpuHdmiDeliveryMode::stripe &&
		req.cpu_hdmi.crt == mister::CpuHdmiCrtMode::shadow_mask);
	assert(Parse(R"({"protocol":2,"operation":"cpu_hdmi_status"})", &req).ok());
	assert(req.cpu_hdmi.action == mister::CpuHdmiAction::status);
	assert(Parse(R"({"protocol":2,"operation":"cpu_hdmi_stop"})", &req).ok());
	assert(req.cpu_hdmi.action == mister::CpuHdmiAction::stop);

	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","scale":"cubic"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","mode":"tear"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","stripes":0})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","stripes":17})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","crt":"phosphor"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","cpu":64})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","poll_us":5})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_start","unknown":1})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"cpu_hdmi_status","scale":"nearest"})", ErrorCode::invalid_request);

	Status status;
	status.state = State::running_development;
	assert(mister::daemon::EncodeResponse(2, true, status, "fixture").find("\"cpu_hdmi\"") == std::string::npos);
	mister::CpuHdmiStatus cpu_hdmi;
	cpu_hdmi.state = "running";
	cpu_hdmi.scale = mister::CpuHdmiScaleMode::nearest;
	cpu_hdmi.mode = mister::CpuHdmiDeliveryMode::beam;
	cpu_hdmi.stripes = 8;
	cpu_hdmi.crt = mister::CpuHdmiCrtMode::crt_full;
	cpu_hdmi.hardware_stripe_progress = true;
	cpu_hdmi.hardware_raster_beacon = true;
	cpu_hdmi.stripes_rendered = 160;
	cpu_hdmi.beam_waits = 3;
	cpu_hdmi.min_beam_margin_lines = 12;
	cpu_hdmi.last_raster_v = 725;
	cpu_hdmi.cpu = 3;
	cpu_hdmi.poll_us = 100;
	cpu_hdmi.frames_presented = 42;
	const std::string encoded = mister::daemon::EncodeResponse(2, true, status, "fixture",
		nullptr, nullptr, nullptr, nullptr, nullptr, &cpu_hdmi);
	assert(encoded.find("\"cpu_hdmi\":{\"state\":\"running\"") != std::string::npos);
	assert(encoded.find("\"scale\":\"nearest\"") != std::string::npos);
	assert(encoded.find("\"mode\":\"beam\"") != std::string::npos);
	assert(encoded.find("\"stripes\":8") != std::string::npos);
	assert(encoded.find("\"crt\":\"crt_full\"") != std::string::npos);
	assert(encoded.find("\"hardware_stripe_progress\":true") != std::string::npos);
	assert(encoded.find("\"hardware_raster_beacon\":true") != std::string::npos);
	assert(encoded.find("\"stripes_rendered\":160") != std::string::npos);
	assert(encoded.find("\"beam_waits\":3") != std::string::npos);
	assert(encoded.find("\"min_beam_margin_lines\":12") != std::string::npos);
	assert(encoded.find("\"last_raster_v\":725") != std::string::npos);
	assert(encoded.find("\"stripe_to_scanout\":{") != std::string::npos);
	assert(encoded.find("\"frames_presented\":42") != std::string::npos);
}

void TestHdmiPrShellProtocolParsingAndEncoding()
{
	Request parsed;
	assert(Parse(R"({"protocol":2,"operation":"hdmi_pr_shell_status"})", &parsed).ok());
	assert(parsed.operation == Operation::hdmi_pr_shell);
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::status);

	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_status","extra":1})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_start"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_start","bundle_path":"relative/path"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_start","package_id":"not-hex"})", ErrorCode::invalid_request);

	assert(Parse(R"({"protocol":2,"operation":"hdmi_pr_shell_start","bundle_path":"/tmp/pr-shell"})", &parsed).ok());
	assert(parsed.operation == Operation::hdmi_pr_shell);
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::start);
	assert(parsed.hdmi_pr_shell.bundle_path == "/tmp/pr-shell");
	assert(parsed.hdmi_pr_shell.package_id.empty());

	const std::string pkg_hex(64, 'a');
	assert(Parse(std::string(R"({"protocol":2,"operation":"hdmi_pr_shell_start","package_id":")") + pkg_hex + "\"}", &parsed).ok());
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::start);
	assert(parsed.hdmi_pr_shell.bundle_path.empty());
	assert(parsed.hdmi_pr_shell.package_id == pkg_hex);

	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"bad persona"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"zx81","requires_hps_window":"yes"})", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"spectrum","firmware_path":"relative/rom"})", ErrorCode::invalid_request);

	assert(Parse(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"486sx","requires_hps_window":true})", &parsed).ok());
	assert(parsed.operation == Operation::hdmi_pr_shell);
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::switch_persona);
	assert(parsed.hdmi_pr_shell.persona == "486sx");
	assert(parsed.hdmi_pr_shell.firmware_path.empty());
	assert(parsed.hdmi_pr_shell.requires_hps_window);

	assert(Parse(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"spectrum","firmware_path":"/tmp/spec.rom"})", &parsed).ok());
	assert(parsed.operation == Operation::hdmi_pr_shell);
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::switch_persona);
	assert(parsed.hdmi_pr_shell.persona == "spectrum");
	assert(parsed.hdmi_pr_shell.firmware_path == "/tmp/spec.rom");
	assert(!parsed.hdmi_pr_shell.requires_hps_window);

	const std::string ata_json = std::string(R"({"path":"/tmp/dos.img","size":1048576,"base_media_id":")") +
		pkg_hex + R"(","data_root":"/tmp/saves","cylinders":2,"heads":16,"sectors_per_track":63})";
	const std::string ata_request = std::string(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"pc286","game_id":"dos","ata_disk":)") + ata_json + "}";
	assert(Parse(ata_request, &parsed).ok());
	assert(parsed.hdmi_pr_shell.has_ata_disk && parsed.hdmi_pr_shell.game_id == "dos");
	assert(parsed.hdmi_pr_shell.ata_disk.path == "/tmp/dos.img" && parsed.hdmi_pr_shell.ata_disk.size == 1048576);
	ExpectError(std::string(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"pc286","ata_disk":)") + ata_json + "}", ErrorCode::invalid_request);
	ExpectError(R"({"protocol":2,"operation":"hdmi_pr_shell_switch","persona":"pc286","game_id":"dos"})", ErrorCode::invalid_request);

	assert(Parse(R"({"protocol":2,"operation":"hdmi_pr_shell_stop_to_idle"})", &parsed).ok());
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::stop_to_idle);
	assert(Parse(R"({"protocol":2,"operation":"hdmi_pr_shell_shutdown"})", &parsed).ok());
	assert(parsed.hdmi_pr_shell.action == mister::HdmiPrShellAction::shutdown);

	Status current;
	mister::HdmiPrShellStatus shell;
	shell.supported = true;
	shell.active = true;
	shell.scanout_active = true;
	shell.window_open = true;
	shell.core_running = true;
	shell.active_persona_id = 0xc0030003u;
	shell.observed_caps = 0x3109u;
	shell.hot_swap_count = 3;
	shell.build_id = "b8945449396e8f537747ebbf29d00108";
	shell.control_build_id = "fbd02415e0fcabcdf0bd290d81aadb20";
	shell.package_id = pkg_hex;
	shell.signature_key_id = "0123456789abcdef";
	shell.active_persona = "486sx";
	shell.active_core_id = "fes.pc386";
	shell.personas = {"idle", "zx81", "486sx"};
	const auto encoded = mister::daemon::EncodeResponse(
		2, true, current, "test", nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &shell);
	assert(encoded.find("\"hdmi_pr_shell\":{\"supported\":true,\"active\":true,\"poisoned\":false") != std::string::npos);
	assert(encoded.find("\"active_persona_id\":3221422083") != std::string::npos);
	assert(encoded.find("\"observed_caps\":12553") != std::string::npos);
	assert(encoded.find("\"package_id\":\"" + pkg_hex + "\"") != std::string::npos);
	assert(encoded.find("\"signature_key_id\":\"0123456789abcdef\"") != std::string::npos);
	assert(encoded.find("\"personas\":[\"idle\",\"zx81\",\"486sx\"]") != std::string::npos);
}

static void NdsTouch()
{
	const std::string instance(32, 'f'), package(64, 'b');
	const std::string op = R"({"protocol":2,"operation":"set_nds_touch","runtime_instance":")";
	const std::string prefix = op + instance + R"(","package_id":")" + package + R"(","expected_generation":)";
	Request request;
	assert(Parse(prefix + R"(7,"x":1279,"y":719,"down":true})", &request).ok());
	assert(request.operation == Operation::set_nds_touch && request.runtime_instance == instance &&
		request.package_id == package && request.expected_generation == 7 &&
		request.nds_x == 1279 && request.nds_y == 719 && request.nds_down);
	assert(Parse(prefix + R"(7,"x":0,"y":0,"down":false})", &request).ok() && !request.nds_down);
	for (const char* invalid : {
		R"(0,"x":0,"y":0,"down":false})", R"(1,"x":0,"y":0})", R"(1,"x":0,"down":false})",
		R"(1,"x":-1,"y":0,"down":true})", R"(1,"x":1280,"y":0,"down":true})",
		R"(1,"x":0,"y":720,"down":false})", R"(1,"x":0,"y":0,"down":1})",
		R"(1,"x":0,"y":0,"down":false,"extra":1})"})
		assert(!Parse(prefix + invalid, &request).ok());
	assert(!Parse(op + "bad" + prefix.substr(op.size() + instance.size()) +
		R"(1,"x":0,"y":0,"down":true})", &request).ok());
}

static void NdsLaunch()
{
	const std::string prefix = R"({"protocol":2,"operation":"load_nds_core","package_path":"/pkg","package_id":")" +
		std::string(64, 'b') + R"(","image_path":"/games/probe.nds","save_bytes":)";
	Request request;
	assert(Parse(prefix + "512}", &request).ok());
	assert(request.operation == Operation::load_nds_core && request.nds.save_bytes == 512);
	assert(request.nds.image_path == "/games/probe.nds" && request.nds.game_id.empty());
	assert(Parse(prefix + R"(8192,"bios7_path":"/7","bios9_path":"/9","firmware_path":"/f","data_root":"/s","game_id":"test-game"})",
		&request).ok());
	assert(request.nds.game_id == "test-game" && request.nds.firmware_path == "/f");
	for (const char* invalid : {"0}", "513}", "16384}", "1048577}", R"(512,"bios7_path":"/7"})",
		R"(512,"bios9_path":"/9"})", R"(512,"firmware_path":"relative"})",
		R"(512,"data_root":"/s"})", R"(512,"game_id":"test-game"})",
		R"(512,"game_id":"a--b","data_root":"/s"})", R"(512,"junk":1})"})
		assert(!Parse(prefix + invalid, &request).ok());
}

int main(int argc, char** argv)
{
	NdsTouch();
	NdsLaunch();
	TestCoreOptionsAreReadAndSet();
 TestDreamcastWipProtocol();
 TestNativeCaptureProtocol();
 TestCaptureFrameProtocol();
 TestCaptureAudioProtocol();
 TestCpuHdmiProtocolParsingAndEncoding();
 TestHdmiPrShellProtocolParsingAndEncoding();
 TestMediaDataRecordProtocol();
 TestDeveloperPartsProtocol();
 TestLibraryDiskProtocol();
 TestSessionDisplayRequestAndBoundStatus();
 TestRetiredProtocolRejected();
 TestMenuProtocolRequestsAndStatus();
	if (argc == 2 && std::string(argv[1]) == "--emit-parts-fixtures") {
		for (const auto& line : PartsResponseFixtures()) std::cout << line << '\n';
		return 0;
	}
	if (argc == 2 && std::string(argv[1]) == "--emit-application-fixtures") {
		for (const auto& line : ApplicationResponseFixtures()) std::cout << line << '\n';
		return 0;
	}
	// Emit with the production serializer; fixture updates are never hand JSON.
	if (argc == 2 && std::string(argv[1]) == "--emit-media-stream-fixtures") {
		for (const auto& line : MediaStreamResponseFixtures()) std::cout << line << '\n';
		return 0;
	}
	if (argc == 2 && std::string(argv[1]) == "--emit-rom-package-fixtures") {
		for (const auto& line : RomPackageResponseFixtures()) std::cout << line << '\n';
		return 0;
	}
	if (argc == 2 && std::string(argv[1]) == "--emit-computer-fixtures") {
		for (const auto& line : ComputerResponseFixtures()) std::cout << line << '\n';
		return 0;
	}
	assert(argc == 1);
	assert(ReadLines("tests/fixtures/protocol-v2-parts-responses.jsonl")==PartsResponseFixtures());
	TestMouseRelativeRequests();
	TestComputerOperationRequests();
	TestSlotCompositionProtocol();
	TestComputerResponseFixtures();
	TestFormat3InspectionSerialization();
	TestStaticCompositionProtocol();
	TestStaticPackageInspectionSerialization();
	TestSourceProvenanceSerialization();
	TestROMLoadProtocol();
	TestFirmwareUploadLoadProtocol();
	TestPcxtInitialLoadProtocol();
	TestTwoSourceROMLoadProtocol();
	TestCompositionProtocol();
	TestControllerSnapshotRequest();
	TestApplicationResponseFixtures();
	TestMediaStreamResponseFixtures();
	TestMediaStreamRequestAndObservedResponse();
	Request persistent;
	assert(Parse(
		R"({"protocol":2,"operation":"inspect_core_data","package_path":"/tmp/p","package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","data_root":"/tmp/data"})",
		&persistent)
			   .ok());

	TestPersistenceRequestsAndResponseFixtures();
	TestPc386CoreDataProtocol();
	TestPc386RecordClock();
	TestProtocol2GoldenRequestsAndResponses();
	TestProtocolResponseEdgeFixtures();
	TestProtocol2RequestBoundaries();
	TestJsonAcceptedValueKinds();
	TestSyntaxAndShapeFailures();
	TestErrorCodeNames();
	TestStatusErrorIsIndependentOfResponseOk();
	// menu_audio base64 decoding & bounds validation.
	{
		Request req;
		// LE int16 pairs: (-32768, 32767) = 00 80 ff 7f -> "AID/fw=="
		assert(Parse(R"({"protocol":2,"operation":"menu_audio","pcm_b64":"AID/fw=="})", &req).ok());
		assert(req.operation == Operation::menu_audio);
		assert(req.menu_audio_pcm.size() == 2u);
		assert(req.menu_audio_pcm[0] == -32768);
		assert(req.menu_audio_pcm[1] == 32767);
		// Invalid base64, extra field, wrong alignment (2 bytes), empty, oversized (>8192 bytes).
		assert(!Parse(R"({"protocol":2,"operation":"menu_audio","pcm_b64":"not!b64"})", &req).ok());
		assert(!Parse(R"({"protocol":2,"operation":"menu_audio","pcm_b64":"AID/fw==","extra":1})", &req).ok());
		assert(!Parse(R"({"protocol":2,"operation":"menu_audio","pcm_b64":"AAA="})", &req).ok());
		assert(!Parse(R"({"protocol":2,"operation":"menu_audio","pcm_b64":""})", &req).ok());
		const std::string too_big((8196u / 3u) * 4u, 'A');
		assert(!Parse(std::string(R"({"protocol":2,"operation":"menu_audio","pcm_b64":")") + too_big + R"("})", &req).ok());
	}
	// display_refresh takes exactly the two rates the 720p raster has.
	{
		Request req;
		assert(Parse(R"({"protocol":2,"operation":"display_refresh","refresh_hz":50})", &req).ok());
		assert(req.operation == Operation::display_refresh && req.refresh_hz == 50u);
		assert(Parse(R"({"protocol":2,"operation":"display_refresh","refresh_hz":60})", &req).ok());
		assert(req.refresh_hz == 60u);
		assert(!Parse(R"({"protocol":2,"operation":"display_refresh","refresh_hz":70})", &req).ok());
		assert(!Parse(R"({"protocol":2,"operation":"display_refresh","refresh_hz":"50"})", &req).ok());
		assert(!Parse(R"({"protocol":2,"operation":"display_refresh"})", &req).ok());
		assert(!Parse(R"({"protocol":2,"operation":"display_refresh","refresh_hz":50,"x":1})", &req).ok());
	}
	// display_edid takes nothing, and returns bytes only when they are whole.
	{
		Request req;
		assert(Parse(R"({"protocol":2,"operation":"display_edid"})", &req).ok());
		assert(req.operation == Operation::display_edid);
		assert(!Parse(R"({"protocol":2,"operation":"display_edid","x":1})", &req).ok());
		mister::DisplayEdid edid;
		const auto encode = [&] {
			return mister::daemon::EncodeResponse(2, true, Status(), "test", nullptr, nullptr, nullptr, nullptr,
				nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, &edid);
		};
		assert(encode().find(R"("display_edid":{"result":"reading"}})") != std::string::npos);
		edid.result = mister::DisplayEdid::Result::none;
		assert(encode().find(R"("display_edid":{"result":"none"}})") != std::string::npos);
		edid.result = mister::DisplayEdid::Result::complete;
		edid.bytes[1] = 0xff;
		edid.bytes[255] = 0x16;
		const std::string reply = encode();
		assert(reply.find(R"("display_edid":{"result":"complete","edid_hex":"00ff00)") != std::string::npos);
		assert(reply.find(R"(0016"}})") != std::string::npos);
	}
	std::cout << "protocol_test: all groups passed\n";
}
