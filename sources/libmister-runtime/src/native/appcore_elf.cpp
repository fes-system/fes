// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#include "native/appcore_elf.hpp"

#include <algorithm>
#include <cstring>
#include <set>

namespace mister {
namespace native {
namespace {

constexpr std::uint32_t kPTLoad = 1;
constexpr std::uint32_t kPTDynamic = 2;
constexpr std::uint32_t kPTInterp = 3;
constexpr std::uint32_t kPFX = 1;
constexpr std::uint32_t kPFW = 2;
constexpr std::uint32_t kSHTSymtab = 2;
constexpr std::uint32_t kSHTRela = 4;
constexpr std::uint32_t kSHTNobits = 8;
constexpr std::uint32_t kSHTRel = 9;
constexpr std::uint32_t kSHTDynsym = 11;
constexpr std::int64_t kDTNull = 0;
constexpr std::int64_t kDTNeeded = 1;
constexpr std::int64_t kDTRela = 7;
constexpr std::int64_t kDTRelaSz = 8;
constexpr std::int64_t kDTRelaEnt = 9;
constexpr std::int64_t kDTTextRel = 22;
constexpr std::int64_t kDTFlags = 30;
constexpr std::uint64_t kDFTextRel = 0x4;
constexpr std::uint32_t kRAArch64None = 0;
constexpr std::uint32_t kRAArch64Relative = 1027;
constexpr std::size_t kExportEntrySize = 16;
constexpr std::size_t kVtableSize = 48;
constexpr std::size_t kMaxExports = 64;
constexpr std::size_t kMaxExportName = 64;

Error BadELF(const std::string& msg)
{
	return {ErrorCode::invalid_package, "appcore: " + msg, "admission"};
}

std::uint16_t ReadLE16(const std::uint8_t* p)
{
	return static_cast<std::uint16_t>(p[0]) | (static_cast<std::uint16_t>(p[1]) << 8);
}

std::uint32_t ReadLE32(const std::uint8_t* p)
{
	return static_cast<std::uint32_t>(p[0]) |
		(static_cast<std::uint32_t>(p[1]) << 8) |
		(static_cast<std::uint32_t>(p[2]) << 16) |
		(static_cast<std::uint32_t>(p[3]) << 24);
}

std::uint64_t ReadLE64(const std::uint8_t* p)
{
	std::uint64_t v = 0;
	for (int i = 0; i < 8; ++i) v |= static_cast<std::uint64_t>(p[i]) << (i * 8);
	return v;
}

void WriteLE64(std::uint8_t* p, std::uint64_t v)
{
	for (int i = 0; i < 8; ++i) p[i] = static_cast<std::uint8_t>((v >> (i * 8)) & 0xffu);
}

std::uint64_t AlignUp(std::uint64_t v, std::uint64_t a)
{
	return (v + a - 1u) & ~(a - 1u);
}

std::uint64_t AlignDown(std::uint64_t v, std::uint64_t a)
{
	return v & ~(a - 1u);
}

AppCorePagePerm SegPerm(std::uint32_t flags)
{
	if (flags & kPFX) return AppCorePagePerm::rx;
	if (flags & kPFW) return AppCorePagePerm::rw;
	return AppCorePagePerm::ro;
}

bool ValidExportName(const std::string& name)
{
	if (name.empty() || name.size() > kMaxExportName) return false;
	const char c0 = name[0];
	if (!((c0 >= 'a' && c0 <= 'z') || c0 == '_')) return false;
	for (std::size_t i = 1; i < name.size(); ++i) {
		const char c = name[i];
		if (!((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_')) return false;
	}
	return true;
}

const AppCoreSegment* FindSegment(const std::vector<AppCoreSegment>& segments,
	std::uint64_t vaddr, std::uint64_t size)
{
	const std::uint64_t end = vaddr + size;
	if (end < vaddr) return nullptr;
	for (const auto& s : segments) {
		if (vaddr >= s.vaddr && end <= s.vaddr + s.memsz) return &s;
	}
	return nullptr;
}

bool VaddrToFileOffset(const std::vector<AppCoreSegment>& segments,
	std::uint64_t vaddr, std::uint64_t size, std::uint64_t* out_off)
{
	const std::uint64_t end = vaddr + size;
	if (end < vaddr) return false;
	for (const auto& s : segments) {
		if (vaddr >= s.vaddr && end <= s.vaddr + s.filesz) {
			*out_off = s.offset + (vaddr - s.vaddr);
			return true;
		}
	}
	return false;
}

struct ElfSection {
	std::string name;
	std::uint32_t type = 0;
	std::uint64_t addr = 0;
	std::uint64_t offset = 0;
	std::uint64_t size = 0;
	std::uint64_t entsize = 0;
};

} // namespace

bool IsCustomAppCoreRoutine(const std::string& routine)
{
	std::string name;
	return ExtractCustomAppCoreName(routine, &name);
}

bool ExtractCustomAppCoreName(const std::string& routine, std::string* out_name)
{
	static const char kPrefix[] = "custom:";
	constexpr std::size_t kPrefixLen = sizeof(kPrefix) - 1;
	if (routine.size() <= kPrefixLen || routine.compare(0, kPrefixLen, kPrefix) != 0) return false;
	const std::string tail = routine.substr(kPrefixLen);
	if (!ValidExportName(tail)) return false;
	if (out_name != nullptr) *out_name = tail;
	return true;
}

Error ValidateAppCoreELF(const std::uint8_t* data, std::size_t size, ParsedAppCoreELF* out)
{
	if (data == nullptr || out == nullptr) return BadELF("null input");
	if (size < 64) return BadELF("ELF truncated (<64 bytes)");
	if (size > kAppCoreMaxELFBytes) return BadELF("ELF exceeds 4 MiB limit");
	if (data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' || data[3] != 'F')
		return BadELF("missing ELF magic");
	if (data[4] != 2 || data[5] != 1) return BadELF("ELF must be ELF64 little-endian");

	const std::uint16_t e_type = ReadLE16(data + 16);
	const std::uint16_t e_machine = ReadLE16(data + 18);
	if (e_machine != 183 || e_type != 3) return BadELF("ELF must be EM_AARCH64 ET_DYN");

	const std::uint64_t e_phoff = ReadLE64(data + 32);
	const std::uint64_t e_shoff = ReadLE64(data + 40);
	const std::uint64_t e_phentsize = ReadLE16(data + 54);
	const std::uint64_t e_phnum = ReadLE16(data + 56);
	const std::uint64_t e_shentsize = ReadLE16(data + 58);
	const std::uint64_t e_shnum = ReadLE16(data + 60);
	const std::uint64_t e_shstrndx = ReadLE16(data + 62);

	if (e_phnum == 0 || e_phentsize < 56) return BadELF("missing program headers");
	if (e_phoff > size || e_phnum * e_phentsize > size - e_phoff)
		return BadELF("program headers out of bounds");

	std::vector<AppCoreSegment> segments;
	bool has_dyn = false;
	AppCoreSegment dyn_seg;
	for (std::uint64_t i = 0; i < e_phnum; ++i) {
		const std::uint8_t* ph = data + e_phoff + i * e_phentsize;
		const std::uint32_t p_type = ReadLE32(ph);
		const std::uint32_t p_flags = ReadLE32(ph + 4);
		const std::uint64_t p_offset = ReadLE64(ph + 8);
		const std::uint64_t p_vaddr = ReadLE64(ph + 16);
		const std::uint64_t p_filesz = ReadLE64(ph + 32);
		const std::uint64_t p_memsz = ReadLE64(ph + 40);
		if (p_type == kPTInterp) return BadELF("PT_INTERP is forbidden");
		if (p_type == kPTLoad) {
			if ((p_flags & (kPFW | kPFX)) == (kPFW | kPFX))
				return BadELF("PT_LOAD violates W^X (PF_W|PF_X)");
			if (p_filesz > p_memsz) return BadELF("PT_LOAD filesz > memsz");
			if (p_offset > size || p_filesz > size - p_offset)
				return BadELF("PT_LOAD file range out of bounds");
			if (p_vaddr + p_memsz < p_vaddr) return BadELF("PT_LOAD virtual range overflow");
			if (p_memsz == 0) continue;
			AppCoreSegment seg;
			seg.offset = p_offset;
			seg.vaddr = p_vaddr;
			seg.filesz = p_filesz;
			seg.memsz = p_memsz;
			seg.flags = p_flags;
			segments.push_back(seg);
		} else if (p_type == kPTDynamic) {
			if (p_offset > size || p_filesz > size - p_offset)
				return BadELF("PT_DYNAMIC out of bounds");
			has_dyn = true;
			dyn_seg.offset = p_offset;
			dyn_seg.vaddr = p_vaddr;
			dyn_seg.filesz = p_filesz;
			dyn_seg.memsz = p_memsz;
			dyn_seg.flags = p_flags;
		}
	}
	if (segments.empty()) return BadELF("no PT_LOAD segments");

	std::sort(segments.begin(), segments.end(), [](const AppCoreSegment& a, const AppCoreSegment& b) {
		return a.vaddr < b.vaddr;
	});
	const std::uint64_t min_vaddr = segments[0].vaddr;
	if ((min_vaddr % kAppCorePageSize) != 0)
		return BadELF("lowest PT_LOAD vaddr is not 4 KiB aligned");

	std::uint64_t max_vaddr = 0;
	std::map<std::uint64_t, AppCorePagePerm> page_perms;
	for (std::size_t i = 0; i < segments.size(); ++i) {
		const AppCoreSegment& seg = segments[i];
		if (i > 0 && seg.vaddr < segments[i - 1].vaddr + segments[i - 1].memsz)
			return BadELF("overlapping PT_LOAD segments");
		if (seg.vaddr + seg.memsz > max_vaddr) max_vaddr = seg.vaddr + seg.memsz;
		const AppCorePagePerm perm = SegPerm(seg.flags);
		const std::uint64_t p_start = AlignDown(seg.vaddr, kAppCorePageSize);
		const std::uint64_t p_end = AlignUp(seg.vaddr + seg.memsz, kAppCorePageSize);
		if (p_end - min_vaddr > kAppCoreMaxImageBytes)
			return BadELF("virtual span exceeds 8 MiB");
		for (std::uint64_t p = p_start; p < p_end; p += kAppCorePageSize) {
			auto it = page_perms.find(p);
			if (it != page_perms.end() && it->second != perm)
				return BadELF("page shared by PT_LOAD segments with conflicting permissions");
			page_perms[p] = perm;
		}
	}
	const std::uint64_t mem_span = AlignUp(max_vaddr - min_vaddr, kAppCorePageSize);
	if (mem_span == 0 || mem_span > kAppCoreMaxImageBytes) return BadELF("invalid image span");

	std::vector<ElfSection> sections;
	if (e_shnum > 0) {
		if (e_shentsize < 64 || e_shoff > size || e_shnum * e_shentsize > size - e_shoff)
			return BadELF("section headers out of bounds");
		if (e_shstrndx >= e_shnum) return BadELF("invalid shstrndx");
		const std::uint8_t* str_sh = data + e_shoff + e_shstrndx * e_shentsize;
		const std::uint64_t str_off = ReadLE64(str_sh + 24);
		const std::uint64_t str_sz = ReadLE64(str_sh + 32);
		if (str_off > size || str_sz > size - str_off) return BadELF("shstrtab out of bounds");
		const char* shstr = reinterpret_cast<const char*>(data + str_off);
		sections.reserve(static_cast<std::size_t>(e_shnum));
		for (std::uint64_t i = 0; i < e_shnum; ++i) {
			const std::uint8_t* sh = data + e_shoff + i * e_shentsize;
			ElfSection sec;
			const std::uint32_t name_off = ReadLE32(sh);
			sec.type = ReadLE32(sh + 4);
			sec.addr = ReadLE64(sh + 16);
			sec.offset = ReadLE64(sh + 24);
			sec.size = ReadLE64(sh + 32);
			sec.entsize = ReadLE64(sh + 56);
			if (sec.type != kSHTNobits && (sec.offset > size || sec.size > size - sec.offset))
				return BadELF("section out of bounds");
			if (name_off < str_sz) {
				const void* nul = std::memchr(shstr + name_off, '\0', static_cast<std::size_t>(str_sz - name_off));
				if (nul != nullptr) {
					sec.name.assign(shstr + name_off, static_cast<const char*>(nul) - (shstr + name_off));
				}
			}
			sections.push_back(std::move(sec));
		}
	}

	std::map<std::uint64_t, std::int64_t> reloc_map;
	std::vector<AppCoreReloc> relocs;
	auto add_rela = [&](std::uint64_t r_off, std::uint64_t r_info, std::int64_t r_addend) -> Error {
		const std::uint32_t r_type = static_cast<std::uint32_t>(r_info & 0xffffffffu);
		if (r_type == kRAArch64None) return {};
		if (r_type != kRAArch64Relative)
			return BadELF("forbidden relocation type (only R_AARCH64_RELATIVE allowed)");
		if ((r_off % 8u) != 0) return BadELF("unaligned relocation offset");
		const AppCoreSegment* seg = FindSegment(segments, r_off, 8);
		if (seg == nullptr || (seg->flags & kPFW) == 0 || (seg->flags & kPFX) != 0)
			return BadELF("relocation targets non-writable or executable segment");
		if (r_addend < 0 || static_cast<std::uint64_t>(r_addend) < min_vaddr ||
			static_cast<std::uint64_t>(r_addend) >= max_vaddr)
			return BadELF("relocation addend outside image bounds");
		if (reloc_map.find(r_off) == reloc_map.end()) {
			reloc_map[r_off] = r_addend;
			relocs.push_back({r_off, r_addend});
		}
		return {};
	};

	std::uint64_t dyn_rela_addr = 0, dyn_rela_sz = 0, dyn_rela_ent = 0;
	if (has_dyn) {
		if ((dyn_seg.filesz % 16u) != 0) return BadELF("malformed PT_DYNAMIC size");
		for (std::uint64_t pos = dyn_seg.offset; pos < dyn_seg.offset + dyn_seg.filesz; pos += 16) {
			const std::int64_t tag = static_cast<std::int64_t>(ReadLE64(data + pos));
			const std::uint64_t val = ReadLE64(data + pos + 8);
			if (tag == kDTNull) break;
			if (tag == kDTNeeded) return BadELF("DT_NEEDED is forbidden");
			if (tag == kDTTextRel) return BadELF("DT_TEXTREL is forbidden");
			if (tag == kDTFlags && (val & kDFTextRel) != 0) return BadELF("DF_TEXTREL is forbidden");
			if (tag == kDTRela) dyn_rela_addr = val;
			else if (tag == kDTRelaSz) dyn_rela_sz = val;
			else if (tag == kDTRelaEnt) dyn_rela_ent = val;
		}
	}
	if (dyn_rela_sz > 0) {
		if (dyn_rela_ent != 24 || (dyn_rela_sz % 24u) != 0) return BadELF("malformed DT_RELA");
		std::uint64_t foff = 0;
		if (!VaddrToFileOffset(segments, dyn_rela_addr, dyn_rela_sz, &foff))
			return BadELF("DT_RELA not backed by PT_LOAD file bytes");
		for (std::uint64_t pos = foff; pos < foff + dyn_rela_sz; pos += 24) {
			Error err = add_rela(ReadLE64(data + pos), ReadLE64(data + pos + 8),
				static_cast<std::int64_t>(ReadLE64(data + pos + 16)));
			if (!err.ok()) return err;
		}
	}

	const ElfSection* export_sec = nullptr;
	for (const auto& sec : sections) {
		if (sec.type == kSHTRel) return BadELF("SHT_REL is forbidden");
		if (sec.type == kSHTRela && sec.size > 0) {
			const std::uint64_t ent = sec.entsize == 0 ? 24 : sec.entsize;
			if (ent != 24 || (sec.size % 24u) != 0) return BadELF("malformed SHT_RELA");
			for (std::uint64_t pos = sec.offset; pos < sec.offset + sec.size; pos += 24) {
				Error err = add_rela(ReadLE64(data + pos), ReadLE64(data + pos + 8),
					static_cast<std::int64_t>(ReadLE64(data + pos + 16)));
				if (!err.ok()) return err;
			}
		} else if (sec.type == kSHTSymtab || sec.type == kSHTDynsym) {
			const std::uint64_t ent = sec.entsize == 0 ? 24 : sec.entsize;
			if (ent != 24 || (sec.size % 24u) != 0) return BadELF("malformed symtab");
			for (std::uint64_t pos = sec.offset + 24; pos < sec.offset + sec.size; pos += 24) {
				if (ReadLE16(data + pos + 6) == 0) return BadELF("undefined external symbol");
			}
		}
		if (sec.name == ".fes_appcore_exports") {
			if (export_sec != nullptr) return BadELF("duplicate .fes_appcore_exports");
			export_sec = &sec;
		}
	}
	if (export_sec == nullptr) return BadELF("missing .fes_appcore_exports section");
	if (export_sec->size == 0 || (export_sec->size % kExportEntrySize) != 0 ||
		export_sec->size / kExportEntrySize > kMaxExports)
		return BadELF("invalid .fes_appcore_exports size");
	std::uint64_t exp_foff = 0;
	if (!VaddrToFileOffset(segments, export_sec->addr, export_sec->size, &exp_foff))
		return BadELF(".fes_appcore_exports not backed by file bytes");

	auto resolve_ptr = [&](std::uint64_t field_va, std::uint64_t* out_va) -> Error {
		auto it = reloc_map.find(field_va);
		if (it != reloc_map.end()) {
			*out_va = static_cast<std::uint64_t>(it->second);
			return {};
		}
		std::uint64_t foff = 0;
		if (!VaddrToFileOffset(segments, field_va, 8, &foff))
			return BadELF("pointer field out of file bounds");
		*out_va = ReadLE64(data + foff);
		return {};
	};

	std::map<std::string, AppCoreExport> exports;
	for (std::uint64_t i = 0; i < export_sec->size / kExportEntrySize; ++i) {
		const std::uint64_t ea = export_sec->addr + i * kExportEntrySize;
		std::uint64_t name_va = 0, vt_va = 0;
		Error err = resolve_ptr(ea, &name_va);
		if (!err.ok()) return err;
		err = resolve_ptr(ea + 8, &vt_va);
		if (!err.ok()) return err;
		const AppCoreSegment* nseg = FindSegment(segments, name_va, 1);
		if (nseg == nullptr || name_va >= nseg->vaddr + nseg->filesz)
			return BadELF("export name pointer out of bounds");
		const std::uint64_t noff = nseg->offset + (name_va - nseg->vaddr);
		const std::uint64_t nlim = std::min<std::uint64_t>(nseg->offset + nseg->filesz, noff + kMaxExportName + 1);
		const void* nul = std::memchr(data + noff, '\0', static_cast<std::size_t>(nlim - noff));
		if (nul == nullptr) return BadELF("unterminated export name");
		const std::string name(reinterpret_cast<const char*>(data + noff),
			static_cast<const std::uint8_t*>(nul) - (data + noff));
		if (!ValidExportName(name)) return BadELF("invalid export name");
		if (exports.count(name) != 0) return BadELF("duplicate export name");

		std::uint64_t voff = 0;
		if (!VaddrToFileOffset(segments, vt_va, kVtableSize, &voff))
			return BadELF("export vtable out of bounds");
		const std::uint32_t abi_ver = ReadLE32(data + voff);
		if (abi_ver != kAppCoreABIVersion) return BadELF("unsupported export abi_version");
		AppCoreExport exp;
		exp.name = name;
		exp.flags = ReadLE32(data + voff + 4);
		std::uint64_t* fns[5] = {&exp.init, &exp.run, &exp.step, &exp.quiesce, &exp.on_irq};
		for (int k = 0; k < 5; ++k) {
			std::uint64_t fn = 0;
			err = resolve_ptr(vt_va + 8 + static_cast<std::uint64_t>(k) * 8, &fn);
			if (!err.ok()) return err;
			if (fn != 0) {
				if ((fn % 4u) != 0) return BadELF("unaligned routine pointer");
				const AppCoreSegment* fseg = FindSegment(segments, fn, 4);
				if (fseg == nullptr || (fseg->flags & kPFX) == 0)
					return BadELF("routine pointer outside executable PT_LOAD");
			}
			*fns[k] = fn;
		}
		exports[name] = std::move(exp);
	}

	ParsedAppCoreELF parsed;
	parsed.raw.assign(data, data + size);
	parsed.min_vaddr = min_vaddr;
	parsed.max_vaddr = max_vaddr;
	parsed.mem_span = mem_span;
	parsed.segments = std::move(segments);
	parsed.relocs = std::move(relocs);
	parsed.exports = std::move(exports);
	*out = std::move(parsed);
	return {};
}

Error RelocateAppCoreELF(const ParsedAppCoreELF& parsed, std::uint64_t load_base,
	std::uint8_t* dst, std::size_t dst_size, RelocatedAppCore* out)
{
	if (dst == nullptr || out == nullptr) return BadELF("null relocate output");
	if ((load_base % kAppCorePageSize) != 0) return BadELF("load_base not page aligned");
	if (dst_size < parsed.mem_span) return BadELF("destination buffer too small");
	std::memset(dst, 0, static_cast<std::size_t>(parsed.mem_span));
	for (const auto& seg : parsed.segments) {
		const std::uint64_t rel_off = seg.vaddr - parsed.min_vaddr;
		if (seg.filesz > 0) {
			std::memcpy(dst + rel_off, parsed.raw.data() + seg.offset, static_cast<std::size_t>(seg.filesz));
		}
	}
	for (const auto& rel : parsed.relocs) {
		const std::uint64_t rel_off = rel.offset - parsed.min_vaddr;
		const std::uint64_t target = load_base + static_cast<std::uint64_t>(rel.addend) - parsed.min_vaddr;
		WriteLE64(dst + rel_off, target);
	}
	const std::size_t page_count = static_cast<std::size_t>(parsed.mem_span / kAppCorePageSize);
	std::vector<AppCorePagePerm> perms(page_count, AppCorePagePerm::ro);
	for (const auto& seg : parsed.segments) {
		const std::size_t p_start = static_cast<std::size_t>((AlignDown(seg.vaddr, kAppCorePageSize) - parsed.min_vaddr) / kAppCorePageSize);
		const std::size_t p_end = static_cast<std::size_t>((AlignUp(seg.vaddr + seg.memsz, kAppCorePageSize) - parsed.min_vaddr) / kAppCorePageSize);
		const AppCorePagePerm perm = SegPerm(seg.flags);
		for (std::size_t p = p_start; p < p_end && p < page_count; ++p) perms[p] = perm;
	}
	RelocatedAppCore reloc;
	reloc.load_base = load_base;
	reloc.mem_span = parsed.mem_span;
	for (std::size_t i = 0; i < page_count;) {
		std::size_t j = i + 1;
		while (j < page_count && perms[j] == perms[i]) ++j;
		reloc.pages.push_back({static_cast<std::uint64_t>(i) * kAppCorePageSize,
			static_cast<std::uint64_t>(j - i) * kAppCorePageSize, perms[i]});
		i = j;
	}
	auto rebase = [&](std::uint64_t va) -> std::uint64_t {
		return va == 0 ? 0 : (load_base + (va - parsed.min_vaddr));
	};
	for (const auto& kv : parsed.exports) {
		AppCoreExport r = kv.second;
		r.init = rebase(r.init);
		r.run = rebase(r.run);
		r.step = rebase(r.step);
		r.quiesce = rebase(r.quiesce);
		r.on_irq = rebase(r.on_irq);
		reloc.routines[kv.first] = std::move(r);
	}
	*out = std::move(reloc);
	return {};
}

Error ValidateAppCoreExportsForDescriptor(const CoreDescriptor& descriptor,
	const ParsedAppCoreELF& parsed)
{
	const ResolvedCoreCpuTopology resolved = ResolveCoreCpuTopology(descriptor);
	std::set<std::string> vector_slots;
	if (descriptor.has_cpu && descriptor.cpu.has_fpga_coupling) {
		for (const auto& irq : descriptor.cpu.fpga_coupling.fpga_irqs) {
			if (irq.mode == "vector") vector_slots.insert(irq.target);
		}
	}
	const std::pair<const char*, const CoreCpuSlot*> all[3] = {
		{"perf1", &resolved.perf1},
		{"perf0", &resolved.perf0},
		{"eff0", &resolved.eff0},
	};
	for (const auto& entry : all) {
		const std::string slot_name = entry.first;
		const CoreCpuSlot& slot = *entry.second;
		if (slot.mode == "exclusive") {
			std::string exp_name;
			if (ExtractCustomAppCoreName(slot.routine, &exp_name)) {
				auto it = parsed.exports.find(exp_name);
				if (it == parsed.exports.end() || it->second.run == 0)
					return BadELF("missing exclusive run() export " + exp_name);
				if (vector_slots.count(slot_name) != 0 && it->second.on_irq == 0)
					return BadELF("export " + exp_name + " missing on_irq() for vector IRQ");
			}
		} else if (slot.mode == "pipeline") {
			for (const auto& r : slot.routines) {
				std::string exp_name;
				if (ExtractCustomAppCoreName(r, &exp_name)) {
					auto it = parsed.exports.find(exp_name);
					if (it == parsed.exports.end() || it->second.step == 0)
						return BadELF("missing pipeline step() export " + exp_name);
					if (vector_slots.count(slot_name) != 0 && it->second.on_irq == 0)
						return BadELF("export " + exp_name + " missing on_irq() for vector IRQ");
				}
			}
		}
	}
	return {};
}

} // namespace native
} // namespace mister
