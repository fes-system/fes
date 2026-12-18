// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/artifacts.hpp"
#include "native/de25_hdmi_pr_shell.hpp"
#include "native/de25_hdmi_pr_shell_session.hpp"
#include "native/de25_hps_window.hpp"
#include "native/fes_gp.hpp"
#include "native/generated/fes_de25_scanout.hpp"
#include "native/generated/fes_simple_computer.hpp"
#include "native/hardware.hpp"
#include "native/linux/de25_fpga_manager.hpp"
#include "native/linux/de25_menu.hpp"
#include "native/linux/de25_pr_bridge_mmio.hpp"
#include "native/linux/mmio.hpp"

#include <algorithm>
#include <array>
#include <chrono>
#include <cstdint>
#include <cstring>
#include <fcntl.h>
#include <fstream>
#include <iostream>
#include <map>
#include <string>
#include <sys/mman.h>
#include <sys/stat.h>
#include <thread>
#include <unistd.h>

namespace {

using namespace mister;
using namespace mister::native;
using namespace mister::native::generated;

class SteadyClock final : public Clock {
public:
	std::uint64_t NowMs() const override
	{
		return static_cast<std::uint64_t>(
			std::chrono::duration_cast<std::chrono::milliseconds>(
				std::chrono::steady_clock::now().time_since_epoch())
				.count());
	}
};

void PaintBars720p(void* mapping)
{
	static const std::uint32_t kColors[8] = {
		0x00ffffffu, 0x00ffff00u, 0x0000ffffu, 0x0000ff00u,
		0x00ff00ffu, 0x00ff0000u, 0x000000ffu, 0x00182430u,
	};
	auto* px = static_cast<std::uint32_t*>(mapping);
	for (std::uint32_t y = 0; y < FesDe25ScanoutFrameHeight; ++y) {
		std::uint32_t* row = px + y * FesDe25ScanoutFrameWidth;
		for (std::uint32_t x = 0; x < FesDe25ScanoutFrameWidth; ++x) {
			const std::uint32_t bar = (x * 8u) / FesDe25ScanoutFrameWidth;
			row[x] = kColors[bar & 7u];
		}
	}
	__sync_synchronize();
}

Error PresentIdleBars(LinuxDe25Menu& menu, De25HdmiPrShellSession& session,
	const Clock& clock, std::uint64_t timeout_ms, std::uint8_t slot, MenuDisplayInfo* info_out)
{
	MenuDisplayInfo info;
	Error error = session.PollScanout(clock.NowMs() + timeout_ms, &info);
	if (!error.ok()) return error;
	int fd = -1;
	error = menu.Share(&fd);
	if (!error.ok()) return error;
	void* map = mmap(nullptr, FesDe25ScanoutFrameBytes, PROT_READ | PROT_WRITE,
		MAP_SHARED, fd, static_cast<off_t>(slot) * FesDe25ScanoutSlotBytes);
	close(fd);
	if (map == MAP_FAILED)
		return {ErrorCode::io_failed, "mmap scanout framebuffer failed", "menu"};
	PaintBars720p(map);
	munmap(map, FesDe25ScanoutFrameBytes);
	const std::uint32_t seq = info.displayed_sequence + 1u;
	error = session.SubmitScanoutFrame(slot, seq, clock.NowMs() + timeout_ms);
	if (!error.ok()) return error;
	const auto deadline = clock.NowMs() + timeout_ms;
	while (clock.NowMs() < deadline) {
		error = session.PollScanout(clock.NowMs() + timeout_ms, &info);
		if (!error.ok()) return error;
		if (info.displayed_sequence >= seq) {
			if (info_out) *info_out = info;
			return {};
		}
		std::this_thread::sleep_for(std::chrono::milliseconds(5));
	}
	return {ErrorCode::io_failed, "timed out waiting for idle scanout frame", "menu"};
}

void WaitStage(const std::string& stage_dir, const std::string& name,
	const std::string& summary, std::uint64_t pause_ms)
{
	if (!stage_dir.empty()) {
		const std::string ready = stage_dir + "/" + name + ".ready";
		const std::string go = stage_dir + "/" + name + ".go";
		std::ofstream out(ready, std::ios::trunc);
		out << summary << '\n';
		out.close();
		const auto limit = std::chrono::steady_clock::now() + std::chrono::seconds(60);
		while (std::chrono::steady_clock::now() < limit) {
			if (access(go.c_str(), F_OK) == 0) break;
			std::this_thread::sleep_for(std::chrono::milliseconds(50));
		}
	}
	if (pause_ms > 0) {
		std::this_thread::sleep_for(std::chrono::milliseconds(pause_ms));
	}
}

void Usage(const char* argv0)
{
	std::cerr << "Usage: " << argv0
		<< " --bundle DIR [--verify-only | --run-cycle] [--firmware PERSONA=PATH]... [--media PERSONA=PATH]... [--pause-ms MS] [--op-timeout-ms MS] [--stage-dir DIR]\n";
}

Error UploadPersonaMediaOverGp(FesGp& gp, const std::string& path,
	const Clock& clock, std::uint64_t deadline)
{
	ComputerMediaSnapshot media;
	Error error = media.Prepare(path, FesSimpleComputerMediaMinBytes,
		FesSimpleComputerMediaStreamGuaranteedMaxBytes, clock, deadline);
	if (!error.ok()) return error;
	std::uint16_t resp = 0;
	error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeExecution),
		static_cast<std::uint8_t>(FesSimpleComputerControlIndex),
		static_cast<std::uint16_t>(FesSimpleComputerExecutionHoldReset), deadline, &resp);
	if (!error.ok()) return error;

	if (media.size() <= FesSimpleComputerMediaMaxBytes) {
		error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaBegin),
			static_cast<std::uint8_t>(FesSimpleComputerControlIndex),
			static_cast<std::uint16_t>(media.size()), deadline, &resp);
		std::array<std::uint8_t, 512> chunk = {};
		for (std::uint32_t offset = 0; offset < media.size() && error.ok();) {
			const auto length = std::min<std::uint32_t>(chunk.size(), media.size() - offset);
			error = media.Read(offset, chunk.data(), length, clock, deadline);
			for (std::uint32_t byte = 0; byte < length && error.ok(); byte += 2) {
				if (byte + 1 < length) {
					const std::uint16_t word = static_cast<std::uint16_t>(chunk[byte]) |
						(static_cast<std::uint16_t>(chunk[byte + 1]) << 8);
					error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaData),
						static_cast<std::uint8_t>(FesSimpleComputerMediaDataPairIndex), word, deadline, &resp);
				} else {
					error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaData),
						static_cast<std::uint8_t>(FesSimpleComputerMediaDataTailIndex),
						static_cast<std::uint16_t>(chunk[byte]), deadline, &resp);
				}
			}
			offset += length;
		}
		if (error.ok()) {
			error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaCommit),
				static_cast<std::uint8_t>(FesSimpleComputerControlIndex), 0, deadline, &resp);
		}
	} else {
		const std::uint16_t header[] = {
			static_cast<std::uint16_t>(media.size()),
			static_cast<std::uint16_t>(media.size() >> 16),
			static_cast<std::uint16_t>(media.crc32()),
			static_cast<std::uint16_t>(media.crc32() >> 16),
		};
		for (std::uint8_t index = 0; index < 4 && error.ok(); ++index) {
			error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaStreamBegin),
				index, header[index], deadline, &resp);
		}
		std::array<std::uint8_t, FesSimpleComputerMediaStreamChunkMaxBytes> chunk = {};
		for (std::uint32_t offset = 0; offset < media.size() && error.ok();) {
			const auto length = std::min<std::uint32_t>(chunk.size(), media.size() - offset);
			error = media.Read(offset, chunk.data(), length, clock, deadline);
			const std::uint16_t meta[] = {
				static_cast<std::uint16_t>(offset),
				static_cast<std::uint16_t>(offset >> 16),
				static_cast<std::uint16_t>(length),
			};
			for (std::uint8_t index = 0; index < 3 && error.ok(); ++index) {
				error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaStreamChunk),
					index, meta[index], deadline, &resp);
			}
			for (std::uint32_t byte = 0; byte < length && error.ok(); byte += 2) {
				const std::uint16_t word = static_cast<std::uint16_t>(chunk[byte]) |
					(byte + 1 < length ? static_cast<std::uint16_t>(chunk[byte + 1]) << 8 : 0u);
				error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaStreamData),
					static_cast<std::uint8_t>(byte / 2), word, deadline, &resp);
			}
			offset += length;
		}
		if (error.ok()) {
			error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeMediaStreamCommit),
				static_cast<std::uint8_t>(FesSimpleComputerControlIndex), 0, deadline, &resp);
		}
	}
	if (error.ok()) {
		error = gp.Exchange(static_cast<std::uint8_t>(FesSimpleComputerOpcodeExecution),
			static_cast<std::uint8_t>(FesSimpleComputerControlIndex),
			static_cast<std::uint16_t>(FesSimpleComputerExecutionRelease), deadline, &resp);
	}
	return error;
}

} // namespace

int main(int argc, char** argv)
{
	std::string bundle_dir, stage_dir;
	std::map<std::string, std::string> firmware_paths, media_paths;
	bool verify_only = false;
	bool run_cycle = false;
	std::uint64_t pause_ms = 0;
	std::uint64_t op_timeout_ms = 20000;

	for (int i = 1; i < argc; ++i) {
		const std::string arg = argv[i];
		if (arg == "--bundle" && i + 1 < argc) {
			bundle_dir = argv[++i];
		} else if (arg == "--firmware" && i + 1 < argc) {
			const std::string spec = argv[++i];
			const std::size_t eq = spec.find('=');
			if (eq == std::string::npos || eq == 0 || eq + 1 >= spec.size()) {
				Usage(argv[0]);
				return 2;
			}
			firmware_paths[spec.substr(0, eq)] = spec.substr(eq + 1);
		} else if (arg == "--media" && i + 1 < argc) {
			const std::string spec = argv[++i];
			const std::size_t eq = spec.find('=');
			if (eq == std::string::npos || eq == 0 || eq + 1 >= spec.size()) {
				Usage(argv[0]);
				return 2;
			}
			media_paths[spec.substr(0, eq)] = spec.substr(eq + 1);
		} else if (arg == "--stage-dir" && i + 1 < argc) {
			stage_dir = argv[++i];
		} else if (arg == "--pause-ms" && i + 1 < argc) {
			pause_ms = static_cast<std::uint64_t>(std::stoull(argv[++i]));
		} else if (arg == "--op-timeout-ms" && i + 1 < argc) {
			op_timeout_ms = static_cast<std::uint64_t>(std::stoull(argv[++i]));
		} else if (arg == "--verify-only") {
			verify_only = true;
		} else if (arg == "--run-cycle") {
			run_cycle = true;
		} else {
			Usage(argv[0]);
			return 2;
		}
	}
	if (bundle_dir.empty() || (!verify_only && !run_cycle)) {
		Usage(argv[0]);
		return 2;
	}

	std::unique_ptr<De25HdmiPrShellBundle> bundle;
	Error error = OpenDe25HdmiPrShellBundle(bundle_dir, &bundle);
	if (!error.ok()) {
		std::cerr << "BUNDLE_ERROR: " << error.message << '\n';
		return 1;
	}
	std::cout << "BUNDLE_OK build_id=" << bundle->build_id
		<< " control_build_id=" << bundle->control_build_id
		<< " personas=" << bundle->personas.size() << '\n';

	SteadyClock clock;
	LinuxDe25Menu menu(clock);
	LinuxDe25FpgaManager fpga(clock, menu, {}, {});
	error = fpga.CheckPlatform(clock.NowMs() + op_timeout_ms);
	if (error.ok()) error = menu.CheckOwnerAbi(clock.NowMs() + op_timeout_ms);
	if (!error.ok()) {
		std::cerr << "PLATFORM_ERROR: " << error.message << '\n';
		return 1;
	}
	if (!fpga.SupportsPersistentHdmiPrShell()) {
		std::cerr << "PLATFORM_ERROR: matched kernel receipt lacks persistent HDMI+PR shell support\n";
		return 1;
	}
	if (verify_only) {
		std::cout << "VERIFY_ONLY_OK\n";
		return 0;
	}

	auto window_kernel = LinuxDe25WindowKernel();
	De25KernelWindowOwner window_owner(*window_kernel);
	De25HpsWindow hps_window(window_owner);
	LinuxMmio phys_mmio;
	De25PrBridgeMmio bridge_mmio(phys_mmio);
	FesGp gp(bridge_mmio, clock, FesGpTransport::de25_pr_bridge);
	LinuxDe25MenuShellScanout scanout(menu);
	De25HdmiPrShellSession session(clock, fpga, scanout, &hps_window, &gp);

	auto die = [&](const char* stage, const Error& err) -> int {
		std::cerr << stage << "_ERROR: " << err.message << '\n';
		(void)session.Shutdown(clock.NowMs() + op_timeout_ms);
		return 1;
	};

	error = session.Start(*bundle, clock.NowMs() + op_timeout_ms);
	if (!error.ok()) return die("START", error);

	// After two black bootstrap frames (slots 1, 0), back slot is 1.
	MenuDisplayInfo info;
	error = PresentIdleBars(menu, session, clock, op_timeout_ms, 1u, &info);
	if (!error.ok()) return die("IDLE_SCANOUT", error);
	std::cout << "STATUS: stage=idle seq=" << info.displayed_sequence
		<< " underflows=" << info.underflows << " faulted=" << info.faulted << '\n';
	WaitStage(stage_dir, "idle", "seq=" + std::to_string(info.displayed_sequence), pause_ms);

	for (const auto& persona : bundle->personas) {
		if (persona.id == "idle") continue;
		const bool needs_window =
			(persona.id == "486sx" || persona.id == "pcxt" || persona.id == "atari_st" || persona.id == "pc286");
		std::string firmware_path;
		if (firmware_paths.count(persona.id)) {
			firmware_path = firmware_paths[persona.id];
		} else if (firmware_paths.count(persona.core_id)) {
			firmware_path = firmware_paths[persona.core_id];
		}
		std::uint16_t caps = 0;
		error = session.SwitchPersona(persona.id, needs_window, clock.NowMs() + op_timeout_ms,
			&caps, nullptr, nullptr, firmware_path);
		if (!error.ok()) return die(("SWITCH_" + persona.id).c_str(), error);
		std::string media_path;
		if (media_paths.count(persona.id)) {
			media_path = media_paths[persona.id];
		} else if (media_paths.count(persona.core_id)) {
			media_path = media_paths[persona.core_id];
		}
		if (!media_path.empty()) {
			error = UploadPersonaMediaOverGp(gp, media_path, clock, clock.NowMs() + op_timeout_ms);
			if (!error.ok()) return die(("MEDIA_" + persona.id).c_str(), error);
		}
		error = session.PollScanout(clock.NowMs() + op_timeout_ms, &info);
		if (!error.ok()) return die((persona.id + "_SCANOUT").c_str(), error);
		std::cout << "STATUS: stage=" << persona.id << " caps=0x" << std::hex << caps << std::dec
			<< " seq=" << info.displayed_sequence
			<< " underflows=" << info.underflows << " faulted=" << info.faulted << '\n';
		WaitStage(stage_dir, persona.id, "caps=" + std::to_string(caps), pause_ms);

		error = session.StopToIdle(clock.NowMs() + op_timeout_ms);
		if (!error.ok()) return die(("STOP_" + persona.id).c_str(), error);
	}

	error = session.PollScanout(clock.NowMs() + op_timeout_ms, &info);
	if (!error.ok()) return die("IDLE_RETURN_SCANOUT", error);
	const auto st = session.Status();
	std::cout << "STATUS: stage=idle_return hot_swaps=" << st.hot_swap_count
		<< " seq=" << info.displayed_sequence
		<< " underflows=" << info.underflows << " faulted=" << info.faulted << '\n';
	WaitStage(stage_dir, "idle_return", "hot_swaps=" + std::to_string(st.hot_swap_count), 0);

	error = session.Shutdown(clock.NowMs() + op_timeout_ms);
	if (!error.ok()) {
		std::cerr << "SHUTDOWN_ERROR: " << error.message << '\n';
		return 1;
	}
	std::cout << "STATUS: stage=shutdown_ok control_build_id=" << bundle->control_build_id << '\n';
	return 0;
}
