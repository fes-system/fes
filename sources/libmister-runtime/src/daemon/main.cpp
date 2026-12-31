// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "daemon/controller.hpp"
#include "daemon/json.hpp"
#include "daemon/menu_frame_transport.hpp"
#include "daemon/protocol.hpp"
#include "daemon/server.hpp"
#include "daemon/signal_shutdown.hpp"
#include "linux/appcore_host.hpp"
#include "linux/production_hardware.hpp"
#include "linux/stderr_log.hpp"
#include "native/diagnostic.hpp"

#include <chrono>
#include <cerrno>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

#ifndef MISTER_RUNTIME_VERSION
#define MISTER_RUNTIME_VERSION "unknown"
#endif

namespace {
constexpr char kRuntimeSocket[] = "/run/mister-runtime.sock";

int SendSocketCommand(const std::string& request, std::chrono::steady_clock::duration timeout)
{
	using namespace mister::daemon;
	Request parsed;
	auto e = ParseRequest(request, &parsed);
	if (!e.ok()) {
		std::fprintf(stderr, "%s\n", e.message.c_str());
		return 2;
	}
	const int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
	if (fd < 0) { std::perror("runtime socket"); return 1; }
	sockaddr_un address{};
	address.sun_family = AF_UNIX;
	std::memcpy(address.sun_path, kRuntimeSocket, sizeof(kRuntimeSocket));
	if (connect(fd, reinterpret_cast<const sockaddr*>(&address), sizeof(address)) < 0) {
		std::perror("connect runtime socket");
		close(fd);
		return 1;
	}
	const auto deadline = std::chrono::steady_clock::now() + timeout;
	e = SendFrame(fd, request, -1, deadline);
	ReceivedFrame reply;
	if (e.ok()) e = ReceiveFrame(fd, deadline, &reply);
	close(fd);
	if (!e.ok()) { std::fprintf(stderr, "%s\n", e.message.c_str()); return 1; }
	json::Value response;
	if (!reply.fds.empty() || !json::ParseResponse(reply.line, &response, nullptr)) {
		std::fputs("invalid runtime response\n", stderr);
		return 1;
	}
	std::puts(reply.line.c_str());
	for (const auto& member : response.object)
		if (member.first == "ok" && member.second.type == json::Type::boolean)
			return member.second.boolean_value ? 0 : 1;
	return 1;
}

int DreamcastCommand(int argc, char** argv, bool launch)
{
	using namespace mister::daemon;
	if ((launch && argc != 6 && argc != 7) || (!launch && argc != 2)) {
		std::fputs("usage: mister-runtime dreamcast-launch PACKAGE_DIR PACKAGE_ID BIOS {GDI|--no-disc} [FLASH]\n"
		           "       mister-runtime dreamcast-stop\n", stderr);
		return 2;
	}
	const std::string request = launch ? EncodeDreamcastLaunch(argv[2], argv[3],
		{argv[4], argv[5], argc == 7 ? argv[6] : ""}) : "{\"protocol\":2,\"operation\":\"stop_dreamcast\"}";
	return SendSocketCommand(request, std::chrono::minutes(4));
}

bool ParseUnsignedArg(const char* text, unsigned long min_val, unsigned long max_val, unsigned long* out)
{
	if (!text || !*text) return false;
	errno = 0;
	char* end = nullptr;
	const unsigned long value = std::strtoul(text, &end, 10);
	if (errno != 0 || end == text || *end != '\0' || value < min_val || value > max_val)
		return false;
	*out = value;
	return true;
}

int CpuHdmiCommand(int argc, char** argv, mister::CpuHdmiAction action)
{
	if (action != mister::CpuHdmiAction::start) {
		if (argc != 2) {
			std::fputs("usage: mister-runtime cpu-hdmi-status | cpu-hdmi-stop\n", stderr);
			return 2;
		}
		const std::string op = action == mister::CpuHdmiAction::status ? "cpu_hdmi_status" : "cpu_hdmi_stop";
		return SendSocketCommand("{\"protocol\":2,\"operation\":\"" + op + "\"}",
			std::chrono::seconds(10));
	}
	std::string scale = "bilinear";
	std::string mode = "frame";
	unsigned long stripes = 8;
	std::string crt = "none";
	int cpu = -1;
	bool realtime = true;
	unsigned long poll_us = 100;
	for (int i = 2; i < argc; ++i) {
		const std::string arg = argv[i];
		if (arg == "--scale" && i + 1 < argc) {
			scale = argv[++i];
			if (scale != "nearest" && scale != "bilinear") {
				std::fputs("cpu-hdmi-start: --scale must be nearest or bilinear\n", stderr);
				return 2;
			}
		} else if (arg == "--mode" && i + 1 < argc) {
			mode = argv[++i];
			if (mode != "frame" && mode != "stripe" && mode != "beam") {
				std::fputs("cpu-hdmi-start: --mode must be frame, stripe, or beam\n", stderr);
				return 2;
			}
		} else if (arg == "--stripes" && i + 1 < argc) {
			if (!ParseUnsignedArg(argv[++i], 1, 16, &stripes)) {
				std::fputs("cpu-hdmi-start: --stripes must be 1..16\n", stderr);
				return 2;
			}
		} else if (arg == "--crt" && i + 1 < argc) {
			crt = argv[++i];
			if (crt != "none" && crt != "scanlines" && crt != "grille" &&
				crt != "shadow_mask" && crt != "crt_full") {
				std::fputs("cpu-hdmi-start: --crt must be none, scanlines, grille, shadow_mask, or crt_full\n", stderr);
				return 2;
			}
		} else if (arg == "--cpu" && i + 1 < argc) {
			unsigned long parsed = 0;
			if (!ParseUnsignedArg(argv[++i], 0, 63, &parsed)) {
				std::fputs("cpu-hdmi-start: --cpu must be 0..63\n", stderr);
				return 2;
			}
			cpu = static_cast<int>(parsed);
		} else if (arg == "--no-rt") {
			realtime = false;
		} else if (arg == "--poll-us" && i + 1 < argc) {
			if (!ParseUnsignedArg(argv[++i], 10, 5000, &poll_us)) {
				std::fputs("cpu-hdmi-start: --poll-us must be 10..5000\n", stderr);
				return 2;
			}
		} else {
			std::fputs("usage: mister-runtime cpu-hdmi-start [--scale nearest|bilinear] [--mode frame|stripe|beam] [--stripes N] [--crt none|scanlines|grille|shadow_mask|crt_full] [--cpu N] [--no-rt] [--poll-us N]\n", stderr);
			return 2;
		}
	}
	std::string request = "{\"protocol\":2,\"operation\":\"cpu_hdmi_start\",\"scale\":\"" + scale +
		"\",\"mode\":\"" + mode +
		"\",\"stripes\":" + std::to_string(stripes) +
		",\"crt\":\"" + crt +
		"\",\"realtime\":" + std::string(realtime ? "true" : "false") +
		",\"poll_us\":" + std::to_string(poll_us);
	if (cpu >= 0) request += ",\"cpu\":" + std::to_string(cpu);
	request += "}";
	return SendSocketCommand(request, std::chrono::seconds(10));
}

bool ValidShellToken(const std::string& s)
{
	if (s.empty()) return false;
	for (const unsigned char ch : s) {
		if (ch < 0x20 || ch == '"' || ch == '\\') return false;
	}
	return true;
}

int HdmiPrShellCommand(int argc, char** argv, mister::HdmiPrShellAction action)
{
	if (action == mister::HdmiPrShellAction::status ||
		action == mister::HdmiPrShellAction::stop_to_idle ||
		action == mister::HdmiPrShellAction::shutdown) {
		if (argc != 2) {
			std::fputs("usage: mister-runtime hdmi-pr-shell-status | hdmi-pr-shell-stop-to-idle | hdmi-pr-shell-shutdown\n", stderr);
			return 2;
		}
		const std::string op = action == mister::HdmiPrShellAction::status ? "hdmi_pr_shell_status"
			: (action == mister::HdmiPrShellAction::stop_to_idle ? "hdmi_pr_shell_stop_to_idle" : "hdmi_pr_shell_shutdown");
		return SendSocketCommand("{\"protocol\":2,\"operation\":\"" + op + "\"}",
			std::chrono::seconds(30));
	}
	if (action == mister::HdmiPrShellAction::start) {
		std::string bundle, package_id;
		for (int i = 2; i < argc; ++i) {
			const std::string arg = argv[i];
			if (arg == "--bundle" && i + 1 < argc) {
				bundle = argv[++i];
			} else if (arg == "--package-id" && i + 1 < argc) {
				package_id = argv[++i];
			} else {
				std::fputs("usage: mister-runtime hdmi-pr-shell-start [--bundle DIR] [--package-id SHA256]\n", stderr);
				return 2;
			}
		}
		if ((bundle.empty() && package_id.empty()) ||
			(!bundle.empty() && !ValidShellToken(bundle)) ||
			(!package_id.empty() && !ValidShellToken(package_id))) {
			std::fputs("usage: mister-runtime hdmi-pr-shell-start [--bundle DIR] [--package-id SHA256]\n", stderr);
			return 2;
		}
		std::string payload = "{\"protocol\":2,\"operation\":\"hdmi_pr_shell_start\"";
		if (!bundle.empty()) payload += ",\"bundle_path\":\"" + bundle + "\"";
		if (!package_id.empty()) payload += ",\"package_id\":\"" + package_id + "\"";
		payload += "}";
		return SendSocketCommand(payload, std::chrono::seconds(30));
	}
	std::string persona, firmware;
	bool hps_window = false;
	for (int i = 2; i < argc; ++i) {
		const std::string arg = argv[i];
		if (arg == "--persona" && i + 1 < argc) {
			persona = argv[++i];
		} else if (arg == "--firmware" && i + 1 < argc) {
			firmware = argv[++i];
		} else if (arg == "--hps-window") {
			hps_window = true;
		} else {
			std::fputs("usage: mister-runtime hdmi-pr-shell-switch --persona ID [--firmware PATH] [--hps-window]\n", stderr);
			return 2;
		}
	}
	if (!ValidShellToken(persona) || (!firmware.empty() && !ValidShellToken(firmware))) {
		std::fputs("usage: mister-runtime hdmi-pr-shell-switch --persona ID [--firmware PATH] [--hps-window]\n", stderr);
		return 2;
	}
	std::string payload = "{\"protocol\":2,\"operation\":\"hdmi_pr_shell_switch\",\"persona\":\"" + persona + "\"";
	if (!firmware.empty()) {
		payload += ",\"firmware_path\":\"" + firmware + "\"";
	}
	payload += std::string(",\"requires_hps_window\":") + (hps_window ? "true" : "false") + "}";
	return SendSocketCommand(payload, std::chrono::seconds(30));
}
}

int main(int argc, char** argv)
{
	if (argc >= 2 && std::string(argv[1]) == "--appcore-host") return mister::linux_os::RunAppCoreHostMain(argc, argv);
	if (argc >= 2 && std::string(argv[1]) == "dreamcast-launch") return DreamcastCommand(argc, argv, true);
	if (argc >= 2 && std::string(argv[1]) == "dreamcast-stop") return DreamcastCommand(argc, argv, false);
	if (argc >= 2 && std::string(argv[1]) == "cpu-hdmi-start") return CpuHdmiCommand(argc, argv, mister::CpuHdmiAction::start);
	if (argc >= 2 && std::string(argv[1]) == "cpu-hdmi-status") return CpuHdmiCommand(argc, argv, mister::CpuHdmiAction::status);
	if (argc >= 2 && std::string(argv[1]) == "cpu-hdmi-stop") return CpuHdmiCommand(argc, argv, mister::CpuHdmiAction::stop);
	if (argc >= 2 && std::string(argv[1]) == "hdmi-pr-shell-status") return HdmiPrShellCommand(argc, argv, mister::HdmiPrShellAction::status);
	if (argc >= 2 && std::string(argv[1]) == "hdmi-pr-shell-start") return HdmiPrShellCommand(argc, argv, mister::HdmiPrShellAction::start);
	if (argc >= 2 && std::string(argv[1]) == "hdmi-pr-shell-switch") return HdmiPrShellCommand(argc, argv, mister::HdmiPrShellAction::switch_persona);
	if (argc >= 2 && std::string(argv[1]) == "hdmi-pr-shell-stop-to-idle") return HdmiPrShellCommand(argc, argv, mister::HdmiPrShellAction::stop_to_idle);
	if (argc >= 2 && std::string(argv[1]) == "hdmi-pr-shell-shutdown") return HdmiPrShellCommand(argc, argv, mister::HdmiPrShellAction::shutdown);
	mister::StderrLogSink log;
	if (argc != 1 && (argc != 4 || std::string(argv[1]) != "--menu-package")) {
		log.Write({"daemon_arguments", "", "", "failure",
			{mister::ErrorCode::invalid_request, "expected --menu-package DIRECTORY PACKAGE_ID"}});
		return 2;
	}
	mister::DiagnosticRing ring;
	mister::DiagnosticFileSink events(ring, mister::kDiagnosticEventsPath);
	mister::InstallDiagnosticSink(&events);

	struct stat previous = {};
	const bool restarted = stat(mister::kDiagnosticEventsPath, &previous) == 0 &&
		previous.st_size > 0;
	mister::EmitDiagnostic(mister::kDiagnosticLayerRuntime,
		restarted ? mister::kDiagnosticKindMainAppRestart :
			mister::kDiagnosticKindMainStart,
		restarted ? "warn" : "ok",
		{
			mister::DiagnosticBool("observed", true),
			mister::DiagnosticInt("pid", static_cast<std::int64_t>(getpid())),
		});

	std::unique_ptr<mister::Hardware> hardware;
	const mister::Error construction =
		mister::CreateProductionHardware(log, &hardware);
	if (!construction.ok()) {
		log.Write({"production_hardware", "", "", "failure", construction});
		hardware = mister::CreateUnavailableHardware(construction);
	}
	if (!hardware) {
		const mister::Error unavailable = {
			mister::ErrorCode::io_failed, "production hardware construction returned empty"};
		log.Write({"production_hardware", "", "", "failure", unavailable});
		hardware = mister::CreateUnavailableHardware(unavailable);
	}

	const bool clean_shutdown = mister::RequiresProductionShutdown(*hardware);
	mister::daemon::ShutdownSignals signals(clean_shutdown);
	if (!signals.error().ok()) {
		log.Write({"daemon_start", "", "", "failure", signals.error()});
		return 1;
	}
	mister::Error serving;
	{
		mister::Runtime runtime(*hardware, log);
		const mister::Error startup = argc == 4 ? runtime.Start(argv[2], argv[3]) : runtime.Start();
		if (!startup.ok())
			log.Write({"daemon_start", "", "", "failure", startup});

		mister::daemon::Controller controller(runtime, MISTER_RUNTIME_VERSION);
		mister::daemon::Server server(kRuntimeSocket, controller);
		mister::daemon::ShutdownWatch watch(signals, server);
		serving = watch.start_error().ok() ? server.Serve() : watch.start_error();
		const mister::Error waited = watch.Stop();
		if (serving.ok() && !waited.ok()) serving = waited;
		if (clean_shutdown) {
			const auto stopped = mister::daemon::StopNdsForShutdown(runtime);
			if (!stopped.ok()) {
				log.Write({"nds_shutdown", "", "", "failure", stopped});
				if (serving.ok()) serving = stopped;
			}
		}
	}
	// All socket workers and Runtime frame peers have ended before retiring
	// the owned FPGA context. An uncertain context remains for recovery.
	const mister::Error released = clean_shutdown ? mister::ShutdownProductionHardware(*hardware) : mister::Error{};
	if (!released.ok()) {
		log.Write({"daemon_shutdown", "", "", "failure", released});
		if (serving.ok()) serving = released;
	}
	mister::EmitDiagnostic(mister::kDiagnosticLayerRuntime,
		mister::kDiagnosticKindMainExit, serving.ok() ? "ok" : "warn",
		{
			mister::DiagnosticBool("observed", false),
			mister::DiagnosticInt("pid", static_cast<std::int64_t>(getpid())),
		});
	if (!serving.ok()) {
		log.Write({"serve", "", "", "failure", serving});
		return 1;
	}
	return 0;
}
