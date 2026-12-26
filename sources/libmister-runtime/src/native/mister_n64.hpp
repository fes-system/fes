// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

namespace mister { namespace native {

constexpr const char* kMisterN64CoreId = "mister.n64";
// The largest cartridge, behind the boot ROMs of its FESBOOT1 stream.
constexpr std::uint32_t kMisterN64MaximumBytes = (64u << 20) + (8u << 10);

// What Main_MiSTer works out for the N64 core from a ROM (support/n64/n64.cpp):
// the core cannot read the console's region, boot chip (CIC), save hardware
// or controller paks from the cartridge itself.
struct MisterN64Game {
	// The core's settings, by the values of its own menu.
	unsigned save = 0;       // 0 none, 1 and 2 EEPROM, 3 and 4 SRAM, 5 flash
	unsigned cic = 0;        // 0 6101, 1 6102, 2 7101, ... 14 5101
	bool pal = false;
	bool small_ram = false;  // 4 MiB of RDRAM, for a game that fails with 8
	bool controller_pak = false, rumble_pak = false, transfer_pak = false;
	bool clock = false;      // the cartridge's real-time clock
	// The ROM is in MiSTer's database, by its bytes or its cartridge ID.
	bool known = false;
};
// Puts a .z64, .n64 or .v64 image in the cartridge's own byte order, reads its
// settings, and applies the database's patches for it as Main does by default.
Error MisterN64Prepare(std::vector<std::uint8_t>* rom, MisterN64Game* game);

// The core saves every battery-backed part as one image: the cartridge's own
// save, then 128 KiB of controller paks if the game uses any.
constexpr std::size_t kMisterN64PaksBytes = 128u << 10;
std::size_t MisterN64SaveBytes(const MisterN64Game&);
// A new game's image: erased cartridge memory and formatted, empty paks.
std::vector<std::uint8_t> MisterN64BlankSave(const MisterN64Game&);

// The console's stick moves inside an octagon: 85 steps along an axis and 69
// on each axis along a diagonal. A pad's stick moves in a circle or a square,
// so its position is stretched onto that octagon and a game sees full tilt in
// every direction. x and y are fes.gamepad.analog axes; the result is what the
// core's joystick_l_analog takes, right and down positive.
void MisterN64Stick(std::int16_t x, std::int16_t y, std::int8_t* out_x, std::int8_t* out_y);

class Clock;
// Reads a library cartridge's FESBOOT1 stream whole from the agent's staged
// file. The 32 MiB stream snapshot cannot hold the larger cartridges; the
// caller checks the game in it against the library's digest.
Error MisterN64ReadBound(const std::string& path, std::uint32_t size, Clock& clock, std::uint64_t deadline,
	std::vector<std::uint8_t>* stream);

} } // namespace mister::native
