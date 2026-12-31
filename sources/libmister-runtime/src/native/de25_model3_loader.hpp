// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"
#include "native/generated/fes_de25_model3_loader.hpp"
#include "native/hardware.hpp"
#include "native/input.hpp"

#include <array>
#include <cstdint>
#include <mutex>
#include <string>
#include <vector>

namespace mister { namespace native {

constexpr std::uint16_t kModel3InputX = 0x0100u;
constexpr std::uint16_t kModel3InputY = 0x0200u;
constexpr std::uint16_t kModel3InputL = 0x0400u;
constexpr std::uint16_t kModel3InputR = 0x0800u;

struct Model3Region {
	std::uint32_t bank_b_offset = 0;
	std::uint32_t byte_len = 0;
	std::uint32_t mirror_offset = 0;
	std::uint32_t flags = 0;
};

struct Model3Header {
	std::uint32_t version = 0;
	std::uint32_t input_mode = 0;
	std::uint32_t stepping = 0;
	std::uint32_t encryption_key = 0;
	std::uint32_t init_sys_p1 = 0xFFFFFFFFu;
	std::uint32_t init_sys_b1 = 0x000000FFu;
	std::uint32_t init_adc_lo = 0x80808080u;
	std::uint32_t init_adc_hi = 0x80808080u;
	std::vector<Model3Region> regions;
};

struct Model3Persistence {
	bool has_backup_ram = false;
	std::array<std::uint8_t, generated::FesDe25Model3LoaderBackupRamBytes> backup_ram{};
	bool has_eeprom = false;
	std::array<std::uint16_t, generated::FesDe25Model3LoaderEepromWords> eeprom{};
};

// Opens and validates a FESM3R1\0 stream file before FPGA programming.
class De25Model3Image final {
public:
	De25Model3Image() = default;
	~De25Model3Image();
	De25Model3Image(const De25Model3Image&) = delete;
	De25Model3Image& operator=(const De25Model3Image&) = delete;

	Error Open(const std::string& path);
	void Close();

	const Model3Header& header() const { return header_; }
	const std::string& path() const { return path_; }
	std::uint64_t file_size() const { return file_size_; }
	int fd() const { return fd_; }

	// Reads exact bytes from [file_offset, file_offset + length).
	Error ReadExact(std::uint64_t file_offset, std::uint8_t* out, std::size_t length) const;

	// Decodes and strictly validates a 4096-byte FESM3R1\0 header.
	static Error ParseHeader(const std::uint8_t* bytes, std::size_t size, Model3Header* out);

private:
	int fd_ = -1;
	std::string path_;
	std::uint64_t file_size_ = 0;
	Model3Header header_;
};

struct Model3InputWords {
	std::uint32_t sys_p1 = 0xFFFFFFFFu;
	std::uint32_t adc_lo = 0x80808080u;
	std::uint32_t adc_hi = 0x80808080u;
};

// Pure host-side input mapper shared by unit tests and De25Model3Loader.
Model3InputWords EncodeModel3Input(
	std::uint32_t input_mode,
	std::uint32_t base_sys_p1,
	std::uint32_t base_adc_lo,
	std::uint32_t base_adc_hi,
	std::uint16_t p1_buttons,
	std::uint16_t p2_buttons,
	std::int8_t stick_x,
	std::int8_t stick_y,
	std::uint8_t gear = 1);

// Loads, starts, feeds live inputs to, and saves/stops a Sega Model 3 core
// behind the m3_hps_loader_bridge (M3H1) / m3_de25_loader (M3L1) interface.
//
// Startup sequence matches m3_de25_loader.sv:
//   1. LoadImage() while FesGpCoreDriver is held (guest_hold == 1)
//   2. FesGpCoreDriver::Start() releases mailbox_exec_reset
//   3. StartGuest() waits for ExecHold == 0, writes RUN!, waits for running,
//      then writes saved 93C46 EEPROM words outside guest_rst.
class De25Model3Loader final {
public:
	De25Model3Loader(Mmio& mmio, Clock& clock);

	// Runs while guest_hold == 1. Verifies M3H1/M3L1, clears guest RAM,
	// streams every FESM3R1 region (and mirror), readback-verifies first/last
	// words, initializes Backup RAM, and applies initial input defaults.
	Error LoadImage(const De25Model3Image& image, std::uint64_t deadline_ms,
		const Model3Persistence* saved = nullptr);

	// Runs immediately after FesGpCoreDriver::Start() releases exec_hold.
	// Waits for ExecHold == 0, issues RUN!, waits for STATUS.running == 1,
	// and writes optional 93C46 EEPROM words.
	Error StartGuest(std::uint64_t deadline_ms, const Model3Persistence* saved = nullptr);

	// Updates active-low M3L1 INPUT_SYS_P1 (preserving DSW) and ADC registers.
	Error ApplyInputSnapshot(const InputSnapshot& input, std::uint64_t deadline_ms);
	Error ApplyController(std::uint8_t port, std::uint16_t buttons, std::uint64_t deadline_ms);

	// Reads 64x16 EEPROM while running (if save_out != nullptr), issues STOP,
	// waits for running == 0, and reads 128 KiB Backup RAM.
	Error StopAndSave(std::uint64_t deadline_ms, Model3Persistence* save_out);

	bool active() const { return active_; }
	std::uint32_t input_mode() const { return input_mode_; }

	static Error LoadPersistenceFiles(const std::string& dir, Model3Persistence* out);
	static Error SavePersistenceFiles(const std::string& dir, const Model3Persistence& state);

private:
	Error RegRead(std::uint32_t reg_offset, std::uint32_t* value);
	Error RegWrite(std::uint32_t reg_offset, std::uint32_t value);
	Error BankRead32(std::uint32_t addr, std::uint32_t* value);
	Error BankWrite32(std::uint32_t addr, std::uint32_t value);
	Error WriteSpan(std::uint32_t dst_addr, const De25Model3Image& image,
		std::uint64_t file_offset, std::uint32_t byte_len, std::uint64_t deadline_ms);
	Error ReadBankBytes(std::uint32_t bank_offset, std::uint8_t* out,
		std::size_t length, std::uint64_t deadline_ms);
	// A null data pointer writes zeroes throughout the Backup RAM window.
	Error WriteBackupRam(const std::uint8_t* data, std::uint64_t deadline_ms);
	Error FlushInputsLocked();
	Error WaitBridgeIdle(std::uint64_t deadline_ms, std::uint32_t* status_out);

	Mmio& mmio_;
	Clock& clock_;
	std::mutex mutex_;
	bool active_ = false;
	std::uint32_t input_mode_ = 0;
	std::uint32_t base_sys_p1_ = 0xFFFFFFFFu;
	std::uint32_t base_sys_b1_ = 0x000000FFu;
	std::uint32_t base_adc_lo_ = 0x80808080u;
	std::uint32_t base_adc_hi_ = 0x80808080u;
	std::uint16_t p1_buttons_ = 0;
	std::uint16_t p2_buttons_ = 0;
	std::int8_t stick_x_ = 0;
	std::int8_t stick_y_ = 0;
	std::uint8_t gear_ = 1;
	std::uint16_t prev_shift_buttons_ = 0;
	Model3InputWords last_written_;
	bool inputs_initialized_ = false;
};

} } // namespace mister::native
