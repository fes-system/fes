// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include "libmister-runtime/runtime.h"

#include <cstddef>
#include <cstdint>
#include <map>
#include <string>
#include <vector>

namespace mister {
namespace native {

constexpr std::uint32_t kAppCoreABIVersion = 1;
constexpr std::size_t kAppCoreMaxELFBytes = 4u * 1024u * 1024u;
constexpr std::size_t kAppCoreMaxImageBytes = 8u * 1024u * 1024u;
constexpr std::size_t kAppCorePageSize = 4096u;
constexpr std::uint64_t kAppCoreMaxCombinedArenaBytes = 16ull * 1024ull * 1024ull;

enum class AppCorePagePerm : std::uint8_t {
	ro = 1,
	rx = 2,
	rw = 3,
};

struct AppCoreSegment {
	std::uint64_t offset = 0;
	std::uint64_t vaddr = 0;
	std::uint64_t filesz = 0;
	std::uint64_t memsz = 0;
	std::uint32_t flags = 0;
};

struct AppCoreReloc {
	std::uint64_t offset = 0;
	std::int64_t addend = 0;
};

struct AppCoreExport {
	std::string name;
	std::uint32_t flags = 0;
	std::uint64_t init = 0;
	std::uint64_t run = 0;
	std::uint64_t step = 0;
	std::uint64_t quiesce = 0;
	std::uint64_t on_irq = 0;
};

struct AppCorePageSpan {
	std::uint64_t offset = 0;
	std::uint64_t bytes = 0;
	AppCorePagePerm perm = AppCorePagePerm::ro;
};

struct ParsedAppCoreELF {
	std::vector<std::uint8_t> raw;
	std::uint64_t min_vaddr = 0;
	std::uint64_t max_vaddr = 0;
	std::uint64_t mem_span = 0;
	std::vector<AppCoreSegment> segments;
	std::vector<AppCoreReloc> relocs;
	std::map<std::string, AppCoreExport> exports;
};

struct RelocatedAppCore {
	std::uint64_t load_base = 0;
	std::uint64_t mem_span = 0;
	std::vector<AppCorePageSpan> pages;
	std::map<std::string, AppCoreExport> routines;
};

bool IsCustomAppCoreRoutine(const std::string& routine);
bool ExtractCustomAppCoreName(const std::string& routine, std::string* out_name);

Error ValidateAppCoreELF(const std::uint8_t* data, std::size_t size, ParsedAppCoreELF* out);
Error RelocateAppCoreELF(const ParsedAppCoreELF& parsed, std::uint64_t load_base,
	std::uint8_t* dst, std::size_t dst_size, RelocatedAppCore* out);
Error ValidateAppCoreExportsForDescriptor(const CoreDescriptor& descriptor,
	const ParsedAppCoreELF& parsed);

} // namespace native
} // namespace mister
