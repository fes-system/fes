// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

namespace mister { namespace native {

// An arcade game as the host sends it to a MiSTer arcade core. The host reads
// the game's .mra and its MAME zips (FogCast catalog/mra.go) and assembles the
// core's downloads: "FESMRA1\0", then little-endian u32s for the download
// count, the sizes of the button names and defaults, the NVRAM index and size,
// and the picture's turn; {u32 index, u32 size} per download; the names; the
// defaults; and the downloads in Main_MiSTer's order, ROMs then DIP switches (index 254).
// The NVRAM words are the index the core takes its high scores or settings back
// at and their size; no size means the core keeps none.
// The turn is zero, or one more than a fes.mister-shell ASPECT rotation (0 to
// 3). The host takes it from the MRA's rotation tag, and sends it only to a
// core whose package declares fes.arcade.rotation.
constexpr char kMisterArcadeMagic[8] = {'F', 'E', 'S', 'M', 'R', 'A', '1', '\0'};
constexpr std::size_t kMisterArcadeHeaderBytes = 32;
constexpr const char* kMisterCps1CoreId = "mister.jtcps1";
constexpr const char* kMisterCps15CoreId = "mister.jtcps15";
constexpr const char* kMisterCps2CoreId = "mister.jtcps2";
// A CPS-2 library game can fill most of the board's 64 MiB SDRAM chip.
// The bound applies to the whole FESMRA1 stream, including its header.
constexpr std::uint32_t kMisterCps2MaximumBytes = 64u << 20;

struct MisterArcadeDownload {
	std::uint8_t index = 0;
	std::size_t offset = 0, size = 0;
};
struct MisterArcadeLoad {
	// The MRA's own button list and pad defaults, which replace the core's
	// J1 and jn lines; empty keeps the core's.
	std::string button_names, button_defaults;
	std::vector<MisterArcadeDownload> downloads;
	std::uint8_t turn = 0;
	std::uint8_t nvram_index = 0;
	std::size_t nvram_size = 0;
};
bool MisterArcadeStream(const std::vector<std::uint8_t>& stream);
Error MisterArcadePlan(const std::vector<std::uint8_t>& stream, MisterArcadeLoad* load);

} } // namespace mister::native
