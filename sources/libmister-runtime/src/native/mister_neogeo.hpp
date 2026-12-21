// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "libmister-runtime/runtime.h"

#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

namespace mister { namespace native {

// A Neo Geo launch as the host sends it to the DE25 MiSTer shell's NEOGEO
// core: a 32-byte FESNEO1 header, then the user's system ROM (128 KiB), LO
// ROM (64 KiB) and SFIX ROM (128 KiB), then a .neo cartridge. The header is
// little-endian: the magic "FESNEO1\0", flags (bit 0: the system ROM is an
// MVS one, so the core runs as an MVS), the four sizes in that order and a
// zero word. The BIOS stays the user's: the host reads it from its own
// firmware folder for each launch.
constexpr char kMisterNeoGeoMagic[8] = {'F', 'E', 'S', 'N', 'E', 'O', '1', '\0'};
constexpr std::size_t kMisterNeoGeoHeaderBytes = 32;
constexpr std::uint32_t kMisterNeoGeoMvs = 1u << 0;
constexpr std::uint32_t kMisterNeoGeoSystemBytes = 128u << 10, kMisterNeoGeoLoBytes = 64u << 10,
	kMisterNeoGeoSfixBytes = 128u << 10;
// Each of the board's SDRAM chips holds 64 MiB. A shell built with one chip
// gives the core 64 MiB, one built with both (fes.mister-shell 1.7,
// SDRAM_CHIPS 2) 128 MiB: P and the sprites must end inside it.
constexpr std::uint32_t kMisterNeoGeoSdramChipBytes = 64u << 20;
// The Neo Geo port behind the DE25 MiSTer shell. A launch bound to a library
// game streams its container past the stream's 32 MiB: P and sprites fill
// up to the 128 MiB of two SDRAM chips and the ADPCM ROMs (at most 32 MiB)
// come on top, so 160 MiB holds every set the plan can place. The binding
// carries no save: the core has none.
constexpr const char* kMisterNeoGeoCoreId = "mister.neogeo";
constexpr std::uint32_t kMisterNeoGeoMaximumBytes = 160u << 20;

class Clock;
// Reads a bound container whole from the agent's staged file. The 32 MiB
// stream snapshot cannot hold one, so the bytes are checked against the
// library media digest instead.
Error MisterNeoGeoReadBound(const std::string& path, std::uint32_t size, const std::string& digest,
	Clock& clock, std::uint64_t deadline, std::vector<std::uint8_t>* container);

// How a section's bytes become the core's download words.
enum class MisterNeoGeoKind : std::uint8_t {
	words,   // two bytes a word, low byte first
	bytes,   // one byte a word (the LO ROM)
	fix,     // FIX order, then two bytes a word
	sprite,  // .neo sprite order (bytes 1 and 2 of each 32-bit word swapped), then the core's burst order
};

// One download to the core's file port: index, then size bytes of the
// container from offset, padded to padded bytes with fill.
struct MisterNeoGeoSection {
	std::uint8_t index = 0;
	MisterNeoGeoKind kind = MisterNeoGeoKind::words;
	std::size_t offset = 0, size = 0, padded = 0;
	std::uint8_t fill = 0;
};

// What Main_MiSTer sends the core for a .neo file and its system ROMs
// (support/neogeo/neogeo_loader.cpp, load_neo and neogeo_romset_tx), sent
// over the file port rather than through shared DDR: the cartridge's
// sections, the system ROM, SFIX and LO, and the configuration word the core
// takes from a record on index 10 (its .neo quirks).
struct MisterNeoGeoLoad {
	bool mvs = false;
	std::uint32_t config = 0;
	std::vector<MisterNeoGeoSection> sections;
};
// sdram_bytes is the SDRAM the image gives the core: kMisterNeoGeoSdramChipBytes
// times its chips.
Error MisterNeoGeoPlan(const std::vector<std::uint8_t>& container, std::uint32_t sdram_bytes,
	MisterNeoGeoLoad* load);

// The words for bytes [at, at + count) of a section, count a multiple of 128
// (or the section's end), converted as its kind says.
void MisterNeoGeoWords(const std::vector<std::uint8_t>& container, const MisterNeoGeoSection& section,
	std::size_t at, std::size_t count, std::vector<std::uint16_t>* words);

// The index-10 record that sets the core's configuration word.
std::vector<std::uint16_t> MisterNeoGeoConfigRecord(std::uint32_t config);

} } // namespace mister::native
