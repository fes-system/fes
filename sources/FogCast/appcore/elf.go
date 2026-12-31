// SPDX-License-Identifier: GPL-3.0-or-later

// Package appcore provides pure-Go (CGO_ENABLED=0, no os/syscall imports)
// ELF validation, relocation, SPSC media ring helpers, and deterministic
// AArch64 fixture builders for fes.appcore.v1 DE25 App Cores (ADR 0020).
package appcore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

const (
	// ABIVersion is the fes.appcore.v1 ABI version integer.
	ABIVersion uint32 = 1

	// Limits shared across Go, Python, and C++ validators.
	MaxELFBytes   = 4 << 20 // 4 MiB on-disk appcore.elf cap
	MaxImageBytes = 8 << 20 // 8 MiB virtual span cap
	PageSize      = 4096

	// ELF64 constants.
	elfClass64  = 2
	elfDataLSB  = 1
	elfTypeDyn  = 3
	emAArch64   = 183
	ptLoad      = 1
	ptDynamic   = 2
	ptInterp    = 3
	pfX         = 1
	pfW         = 2
	pfR         = 4
	shtSymtab   = 2
	shtRel      = 9
	shtRela     = 4
	shtDynsym   = 11
	shnUndef    = 0
	dtNull      = 0
	dtNeeded    = 1
	dtRela      = 7
	dtRelaSz    = 8
	dtRelaEnt   = 9
	dtTextRel   = 22
	dtFlags     = 30
	dfTextRel   = 0x4
	rAArch64None     = 0
	rAArch64Relative = 1027

	// Export table and vtable sizes matching fes_appcore.h.
	exportEntrySize = 16
	vtableSize      = 48
	maxExports      = 64
	maxExportName   = 64

	// MaxCombinedArenaBytes bounds scratch + shared + jit arenas.
	MaxCombinedArenaBytes = 16 << 20

	// SectionNameExports is the required ELF section holding fes_appcore_export_t entries.
	SectionNameExports = ".fes_appcore_exports"
)

var exportNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,63}$`)

// PagePerm identifies strict W^X stage-1 permissions for one 4 KiB page.
type PagePerm uint8

const (
	PageRO PagePerm = iota + 1
	PageRX
	PageRW
)

// Segment describes one validated PT_LOAD segment.
type Segment struct {
	Offset uint64
	Vaddr  uint64
	Filesz uint64
	Memsz  uint64
	Flags  uint32
}

// Reloc describes one validated R_AARCH64_RELATIVE relocation.
type Reloc struct {
	Offset uint64
	Addend int64
}

// ExportInfo holds validated virtual offsets for one exported routine.
type ExportInfo struct {
	Name    string
	Flags   uint32
	Init    uint64
	Run     uint64
	Step    uint64
	Quiesce uint64
	OnIRQ   uint64
}

// ParsedELF is the immutable result of ValidateELF.
type ParsedELF struct {
	Raw      []byte
	MinVaddr uint64
	MaxVaddr uint64
	MemSpan  uint64 // 4 KiB rounded up
	Segments []Segment
	Relocs   []Reloc
	Exports  map[string]ExportInfo
}

// PageSpan describes a contiguous virtual page range with uniform W^X permission.
type PageSpan struct {
	Offset uint64
	Bytes  uint64
	Perm   PagePerm
}

// RelocatedRoutine holds final relocated virtual addresses for one export.
type RelocatedRoutine struct {
	Name    string
	Flags   uint32
	Init    uint64
	Run     uint64
	Step    uint64
	Quiesce uint64
	OnIRQ   uint64
}

// RelocatedImage holds final page spans and routine addresses after RelocateELF.
type RelocatedImage struct {
	LoadBase uint64
	MemSpan  uint64
	Pages    []PageSpan
	Routines map[string]RelocatedRoutine
}

type elfSection struct {
	name      string
	typ       uint32
	flags     uint64
	addr      uint64
	offset    uint64
	size      uint64
	link      uint32
	info      uint32
	addralign uint64
	entsize   uint64
}

func alignUp(v, align uint64) uint64 {
	return (v + align - 1) &^ (align - 1)
}

func alignDown(v, align uint64) uint64 {
	return v &^ (align - 1)
}

// ValidateELF checks all 7 ADR 0020 §6 admission rules on a freestanding
// position-independent AArch64 ELF64 ET_DYN binary.
func ValidateELF(data []byte) (*ParsedELF, error) {
	if len(data) < 64 {
		return nil, errors.New("appcore: ELF truncated (<64 bytes)")
	}
	if len(data) > MaxELFBytes {
		return nil, fmt.Errorf("appcore: ELF size %d exceeds %d bytes", len(data), MaxELFBytes)
	}
	if data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' || data[3] != 'F' {
		return nil, errors.New("appcore: missing ELF magic")
	}
	if data[4] != elfClass64 || data[5] != elfDataLSB {
		return nil, errors.New("appcore: ELF must be ELF64 little-endian")
	}
	eType := binary.LittleEndian.Uint16(data[16:18])
	eMachine := binary.LittleEndian.Uint16(data[18:20])
	if eMachine != emAArch64 || eType != elfTypeDyn {
		return nil, fmt.Errorf("appcore: ELF must be EM_AARCH64 ET_DYN (got machine=%d type=%d)", eMachine, eType)
	}

	ePhoff := binary.LittleEndian.Uint64(data[32:40])
	eShoff := binary.LittleEndian.Uint64(data[40:48])
	ePhentsize := uint64(binary.LittleEndian.Uint16(data[54:56]))
	ePhnum := uint64(binary.LittleEndian.Uint16(data[56:58]))
	eShentsize := uint64(binary.LittleEndian.Uint16(data[58:60]))
	eShnum := uint64(binary.LittleEndian.Uint16(data[60:62]))
	eShstrndx := uint64(binary.LittleEndian.Uint16(data[62:64]))

	if ePhnum == 0 || ePhentsize < 56 {
		return nil, errors.New("appcore: missing program headers")
	}
	phEnd := ePhoff + ePhnum*ePhentsize
	if phEnd < ePhoff || phEnd > uint64(len(data)) {
		return nil, errors.New("appcore: program headers out of bounds")
	}

	var segments []Segment
	var dynSeg *Segment
	for i := uint64(0); i < ePhnum; i++ {
		off := ePhoff + i*ePhentsize
		pType := binary.LittleEndian.Uint32(data[off : off+4])
		pFlags := binary.LittleEndian.Uint32(data[off+4 : off+8])
		pOffset := binary.LittleEndian.Uint64(data[off+8 : off+16])
		pVaddr := binary.LittleEndian.Uint64(data[off+16 : off+24])
		pFilesz := binary.LittleEndian.Uint64(data[off+32 : off+40])
		pMemsz := binary.LittleEndian.Uint64(data[off+40 : off+48])

		switch pType {
		case ptInterp:
			return nil, errors.New("appcore: PT_INTERP is forbidden")
		case ptLoad:
			if pFlags&(pfW|pfX) == (pfW | pfX) {
				return nil, fmt.Errorf("appcore: PT_LOAD[%d] violates W^X (PF_W|PF_X)", i)
			}
			if pFilesz > pMemsz {
				return nil, fmt.Errorf("appcore: PT_LOAD[%d] filesz > memsz", i)
			}
			if pOffset+pFilesz < pOffset || pOffset+pFilesz > uint64(len(data)) {
				return nil, fmt.Errorf("appcore: PT_LOAD[%d] file range out of bounds", i)
			}
			if pVaddr+pMemsz < pVaddr {
				return nil, fmt.Errorf("appcore: PT_LOAD[%d] virtual range overflow", i)
			}
			if pMemsz == 0 {
				continue
			}
			segments = append(segments, Segment{
				Offset: pOffset,
				Vaddr:  pVaddr,
				Filesz: pFilesz,
				Memsz:  pMemsz,
				Flags:  pFlags,
			})
		case ptDynamic:
			if pOffset+pFilesz < pOffset || pOffset+pFilesz > uint64(len(data)) {
				return nil, errors.New("appcore: PT_DYNAMIC out of bounds")
			}
			s := Segment{Offset: pOffset, Vaddr: pVaddr, Filesz: pFilesz, Memsz: pMemsz, Flags: pFlags}
			dynSeg = &s
		}
	}

	if len(segments) == 0 {
		return nil, errors.New("appcore: ELF has no PT_LOAD segments")
	}

	// Sort segments and enforce non-overlapping spans and page-level W^X.
	sort.Slice(segments, func(i, j int) bool { return segments[i].Vaddr < segments[j].Vaddr })
	pagePerms := make(map[uint64]PagePerm)
	minVaddr := segments[0].Vaddr
	if minVaddr%PageSize != 0 {
		return nil, fmt.Errorf("appcore: lowest PT_LOAD vaddr %#x is not 4 KiB aligned", minVaddr)
	}
	var maxVaddr uint64
	for i, seg := range segments {
		segEnd := seg.Vaddr + seg.Memsz
		if i > 0 && seg.Vaddr < segments[i-1].Vaddr+segments[i-1].Memsz {
			return nil, fmt.Errorf("appcore: overlapping PT_LOAD segments at %#x", seg.Vaddr)
		}
		if segEnd > maxVaddr {
			maxVaddr = segEnd
		}
		perm := segPerm(seg.Flags)
		pStart := alignDown(seg.Vaddr, PageSize)
		pEnd := alignUp(segEnd, PageSize)
		if pEnd-minVaddr > MaxImageBytes {
			return nil, fmt.Errorf("appcore: virtual span exceeds %d bytes", MaxImageBytes)
		}
		for p := pStart; p < pEnd; p += PageSize {
			if prev, exists := pagePerms[p]; exists && prev != perm {
				return nil, fmt.Errorf("appcore: page %#x shared by PT_LOAD segments with conflicting permissions", p)
			}
			pagePerms[p] = perm
		}
	}
	memSpan := alignUp(maxVaddr-minVaddr, PageSize)
	if memSpan == 0 || memSpan > MaxImageBytes {
		return nil, fmt.Errorf("appcore: invalid image span %d", memSpan)
	}

	// Parse section headers when present.
	var sections []elfSection
	if eShnum > 0 {
		if eShentsize < 64 {
			return nil, errors.New("appcore: invalid section header size")
		}
		shEnd := eShoff + eShnum*eShentsize
		if shEnd < eShoff || shEnd > uint64(len(data)) {
			return nil, errors.New("appcore: section headers out of bounds")
		}
		if eShstrndx >= eShnum {
			return nil, errors.New("appcore: invalid shstrndx")
		}
		strOff := eShoff + eShstrndx*eShentsize
		shstrOffset := binary.LittleEndian.Uint64(data[strOff+24 : strOff+32])
		shstrSize := binary.LittleEndian.Uint64(data[strOff+32 : strOff+40])
		if shstrOffset+shstrSize < shstrOffset || shstrOffset+shstrSize > uint64(len(data)) {
			return nil, errors.New("appcore: shstrtab out of bounds")
		}
		shstrtab := data[shstrOffset : shstrOffset+shstrSize]

		sections = make([]elfSection, eShnum)
		for i := uint64(0); i < eShnum; i++ {
			off := eShoff + i*eShentsize
			nameOff := uint64(binary.LittleEndian.Uint32(data[off : off+4]))
			sec := elfSection{
				typ:       binary.LittleEndian.Uint32(data[off+4 : off+8]),
				flags:     binary.LittleEndian.Uint64(data[off+8 : off+16]),
				addr:      binary.LittleEndian.Uint64(data[off+16 : off+24]),
				offset:    binary.LittleEndian.Uint64(data[off+24 : off+32]),
				size:      binary.LittleEndian.Uint64(data[off+32 : off+40]),
				link:      binary.LittleEndian.Uint32(data[off+40 : off+44]),
				info:      binary.LittleEndian.Uint32(data[off+44 : off+48]),
				addralign: binary.LittleEndian.Uint64(data[off+48 : off+56]),
				entsize:   binary.LittleEndian.Uint64(data[off+56 : off+64]),
			}
			if sec.typ != 8 /* SHT_NOBITS */ && (sec.offset+sec.size < sec.offset || sec.offset+sec.size > uint64(len(data))) {
				return nil, fmt.Errorf("appcore: section %d out of bounds", i)
			}
			if nameOff < uint64(len(shstrtab)) {
				end := bytes.IndexByte(shstrtab[nameOff:], 0)
				if end >= 0 {
					sec.name = string(shstrtab[nameOff : nameOff+uint64(end)])
				}
			}
			sections[i] = sec
		}
	}

	// Rule 2: forbid DT_NEEDED, DT_TEXTREL, DF_TEXTREL, and SHT_REL.
	var dynRelaAddr, dynRelaSz, dynRelaEnt uint64
	if dynSeg != nil {
		if dynSeg.Filesz%16 != 0 {
			return nil, errors.New("appcore: malformed PT_DYNAMIC size")
		}
		for pos := dynSeg.Offset; pos < dynSeg.Offset+dynSeg.Filesz; pos += 16 {
			tag := int64(binary.LittleEndian.Uint64(data[pos : pos+8]))
			val := binary.LittleEndian.Uint64(data[pos+8 : pos+16])
			switch tag {
			case dtNull:
				goto dynDone
			case dtNeeded:
				return nil, errors.New("appcore: DT_NEEDED is forbidden")
			case dtTextRel:
				return nil, errors.New("appcore: DT_TEXTREL is forbidden")
			case dtFlags:
				if val&dfTextRel != 0 {
					return nil, errors.New("appcore: DF_TEXTREL is forbidden")
				}
			case dtRela:
				dynRelaAddr = val
			case dtRelaSz:
				dynRelaSz = val
			case dtRelaEnt:
				dynRelaEnt = val
			}
		}
	}
dynDone:

	// Reject undefined symbols in .dynsym / .symtab and forbid SHT_REL.
	relocMap := make(map[uint64]int64)
	var relocs []Reloc
	addRela := func(rOffset uint64, rInfo uint64, rAddend int64) error {
		rType := rInfo & 0xffffffff
		if rType == rAArch64None {
			return nil
		}
		if rType != rAArch64Relative {
			return fmt.Errorf("appcore: forbidden relocation type %d (only R_AARCH64_RELATIVE allowed)", rType)
		}
		if rOffset%8 != 0 {
			return fmt.Errorf("appcore: unaligned relocation offset %#x", rOffset)
		}
		seg := findSegment(segments, rOffset, 8)
		if seg == nil || seg.Flags&pfW == 0 || seg.Flags&pfX != 0 {
			return fmt.Errorf("appcore: relocation offset %#x must target writable non-exec PT_LOAD", rOffset)
		}
		if rAddend < int64(minVaddr) || uint64(rAddend) >= maxVaddr {
			return fmt.Errorf("appcore: relocation addend %#x outside image [%#x, %#x)", rAddend, minVaddr, maxVaddr)
		}
		if _, dup := relocMap[rOffset]; dup {
			return nil
		}
		relocMap[rOffset] = rAddend
		relocs = append(relocs, Reloc{Offset: rOffset, Addend: rAddend})
		return nil
	}

	if dynRelaSz > 0 {
		if dynRelaEnt != 24 || dynRelaSz%24 != 0 {
			return nil, errors.New("appcore: malformed DT_RELA table")
		}
		fileOff, ok := vaddrToFileOffset(segments, dynRelaAddr, dynRelaSz)
		if !ok {
			return nil, errors.New("appcore: DT_RELA range not backed by PT_LOAD file bytes")
		}
		for pos := fileOff; pos < fileOff+dynRelaSz; pos += 24 {
			rOffset := binary.LittleEndian.Uint64(data[pos : pos+8])
			rInfo := binary.LittleEndian.Uint64(data[pos+8 : pos+16])
			rAddend := int64(binary.LittleEndian.Uint64(data[pos+16 : pos+24]))
			if err := addRela(rOffset, rInfo, rAddend); err != nil {
				return nil, err
			}
		}
	}

	var exportSec *elfSection
	for i := range sections {
		sec := &sections[i]
		switch sec.typ {
		case shtRel:
			return nil, errors.New("appcore: SHT_REL is forbidden")
		case shtRela:
			if sec.size == 0 {
				continue
			}
			ent := sec.entsize
			if ent == 0 {
				ent = 24
			}
			if ent != 24 || sec.size%24 != 0 {
				return nil, fmt.Errorf("appcore: malformed SHT_RELA section %q", sec.name)
			}
			for pos := sec.offset; pos < sec.offset+sec.size; pos += 24 {
				rOffset := binary.LittleEndian.Uint64(data[pos : pos+8])
				rInfo := binary.LittleEndian.Uint64(data[pos+8 : pos+16])
				rAddend := int64(binary.LittleEndian.Uint64(data[pos+16 : pos+24]))
				if err := addRela(rOffset, rInfo, rAddend); err != nil {
					return nil, err
				}
			}
		case shtSymtab, shtDynsym:
			ent := sec.entsize
			if ent == 0 {
				ent = 24
			}
			if ent != 24 || sec.size%24 != 0 {
				return nil, fmt.Errorf("appcore: malformed symbol table %q", sec.name)
			}
			for pos := sec.offset + 24; pos < sec.offset+sec.size; pos += 24 {
				shndx := binary.LittleEndian.Uint16(data[pos+6 : pos+8])
				if shndx == shnUndef {
					return nil, fmt.Errorf("appcore: undefined external symbol in %q", sec.name)
				}
			}
		}
		if sec.name == SectionNameExports {
			if exportSec != nil {
				return nil, errors.New("appcore: duplicate .fes_appcore_exports section")
			}
			exportSec = sec
		}
	}

	if exportSec == nil {
		return nil, fmt.Errorf("appcore: missing %s section", SectionNameExports)
	}
	if exportSec.size == 0 || exportSec.size%exportEntrySize != 0 {
		return nil, fmt.Errorf("appcore: invalid %s size %d", SectionNameExports, exportSec.size)
	}
	if exportSec.size/exportEntrySize > maxExports {
		return nil, fmt.Errorf("appcore: too many exports (%d > %d)", exportSec.size/exportEntrySize, maxExports)
	}
	if findSegment(segments, exportSec.addr, exportSec.size) == nil {
		return nil, fmt.Errorf("appcore: %s is not contained in a PT_LOAD segment", SectionNameExports)
	}
	expFileOff, ok := vaddrToFileOffset(segments, exportSec.addr, exportSec.size)
	if !ok {
		return nil, fmt.Errorf("appcore: %s is not backed by file bytes", SectionNameExports)
	}

	resolvePtr := func(fieldVaddr uint64) (uint64, error) {
		if addend, hasReloc := relocMap[fieldVaddr]; hasReloc {
			return uint64(addend), nil
		}
		off, ok := vaddrToFileOffset(segments, fieldVaddr, 8)
		if !ok {
			return 0, fmt.Errorf("appcore: pointer field %#x out of file bounds", fieldVaddr)
		}
		return binary.LittleEndian.Uint64(data[off : off+8]), nil
	}

	exports := make(map[string]ExportInfo)
	for i := uint64(0); i < exportSec.size/exportEntrySize; i++ {
		entryVaddr := exportSec.addr + i*exportEntrySize
		_ = expFileOff
		namePtr, err := resolvePtr(entryVaddr)
		if err != nil {
			return nil, fmt.Errorf("appcore: export[%d].name: %w", i, err)
		}
		vtablePtr, err := resolvePtr(entryVaddr + 8)
		if err != nil {
			return nil, fmt.Errorf("appcore: export[%d].vtable: %w", i, err)
		}
		name, err := readCString(data, segments, namePtr, maxExportName)
		if err != nil {
			return nil, fmt.Errorf("appcore: export[%d] name string: %w", i, err)
		}
		if !exportNameRE.MatchString(name) {
			return nil, fmt.Errorf("appcore: invalid export name %q", name)
		}
		if _, dup := exports[name]; dup {
			return nil, fmt.Errorf("appcore: duplicate export name %q", name)
		}
		vtOff, ok := vaddrToFileOffset(segments, vtablePtr, vtableSize)
		if !ok {
			return nil, fmt.Errorf("appcore: export %q vtable %#x out of bounds", name, vtablePtr)
		}
		abiVer := binary.LittleEndian.Uint32(data[vtOff : vtOff+4])
		if abiVer != ABIVersion {
			return nil, fmt.Errorf("appcore: export %q abi_version=%d, want %d", name, abiVer, ABIVersion)
		}
		flags := binary.LittleEndian.Uint32(data[vtOff+4 : vtOff+8])
		readFn := func(idx uint64, label string) (uint64, error) {
			fnPtr, err := resolvePtr(vtablePtr + 8 + idx*8)
			if err != nil {
				return 0, fmt.Errorf("appcore: export %q.%s: %w", name, label, err)
			}
			if fnPtr == 0 {
				return 0, nil
			}
			if fnPtr%4 != 0 {
				return 0, fmt.Errorf("appcore: export %q.%s address %#x not 4-byte aligned", name, label, fnPtr)
			}
			seg := findSegment(segments, fnPtr, 4)
			if seg == nil || seg.Flags&pfX == 0 {
				return 0, fmt.Errorf("appcore: export %q.%s address %#x not in executable PT_LOAD", name, label, fnPtr)
			}
			return fnPtr, nil
		}
		initFn, err := readFn(0, "init")
		if err != nil {
			return nil, err
		}
		runFn, err := readFn(1, "run")
		if err != nil {
			return nil, err
		}
		stepFn, err := readFn(2, "step")
		if err != nil {
			return nil, err
		}
		quiesceFn, err := readFn(3, "quiesce")
		if err != nil {
			return nil, err
		}
		onIRQFn, err := readFn(4, "on_irq")
		if err != nil {
			return nil, err
		}
		exports[name] = ExportInfo{
			Name:    name,
			Flags:   flags,
			Init:    initFn,
			Run:     runFn,
			Step:    stepFn,
			Quiesce: quiesceFn,
			OnIRQ:   onIRQFn,
		}
	}

	return &ParsedELF{
		Raw:      append([]byte(nil), data...),
		MinVaddr: minVaddr,
		MaxVaddr: maxVaddr,
		MemSpan:  memSpan,
		Segments: segments,
		Relocs:   relocs,
		Exports:  exports,
	}, nil
}

// RelocateELF loads parsed into dst (at least parsed.MemSpan bytes), applies all
// R_AARCH64_RELATIVE relocations relative to loadBase, and returns W^X page spans
// and final virtual entry addresses.
func RelocateELF(parsed *ParsedELF, loadBase uint64, dst []byte) (*RelocatedImage, error) {
	if parsed == nil {
		return nil, errors.New("appcore: nil parsed ELF")
	}
	if loadBase%PageSize != 0 {
		return nil, fmt.Errorf("appcore: loadBase %#x must be 4 KiB aligned", loadBase)
	}
	if uint64(len(dst)) < parsed.MemSpan {
		return nil, fmt.Errorf("appcore: destination buffer %d < image span %d", len(dst), parsed.MemSpan)
	}
	clear(dst[:parsed.MemSpan])
	for _, seg := range parsed.Segments {
		relOff := seg.Vaddr - parsed.MinVaddr
		copy(dst[relOff:relOff+seg.Filesz], parsed.Raw[seg.Offset:seg.Offset+seg.Filesz])
	}
	for _, rel := range parsed.Relocs {
		relOff := rel.Offset - parsed.MinVaddr
		target := loadBase + uint64(rel.Addend) - parsed.MinVaddr
		binary.LittleEndian.PutUint64(dst[relOff:relOff+8], target)
	}

	// Build contiguous W^X page spans.
	pageCount := parsed.MemSpan / PageSize
	perms := make([]PagePerm, pageCount)
	for i := range perms {
		perms[i] = PageRO
	}
	for _, seg := range parsed.Segments {
		pStart := (alignDown(seg.Vaddr, PageSize) - parsed.MinVaddr) / PageSize
		pEnd := (alignUp(seg.Vaddr+seg.Memsz, PageSize) - parsed.MinVaddr) / PageSize
		perm := segPerm(seg.Flags)
		for p := pStart; p < pEnd; p++ {
			perms[p] = perm
		}
	}
	var spans []PageSpan
	for i := uint64(0); i < pageCount; {
		j := i + 1
		for j < pageCount && perms[j] == perms[i] {
			j++
		}
		spans = append(spans, PageSpan{
			Offset: i * PageSize,
			Bytes:  (j - i) * PageSize,
			Perm:   perms[i],
		})
		i = j
	}

	rebase := func(v uint64) uint64 {
		if v == 0 {
			return 0
		}
		return loadBase + (v - parsed.MinVaddr)
	}
	routines := make(map[string]RelocatedRoutine, len(parsed.Exports))
	for name, exp := range parsed.Exports {
		routines[name] = RelocatedRoutine{
			Name:    name,
			Flags:   exp.Flags,
			Init:    rebase(exp.Init),
			Run:     rebase(exp.Run),
			Step:    rebase(exp.Step),
			Quiesce: rebase(exp.Quiesce),
			OnIRQ:   rebase(exp.OnIRQ),
		}
	}
	return &RelocatedImage{
		LoadBase: loadBase,
		MemSpan:  parsed.MemSpan,
		Pages:    spans,
		Routines: routines,
	}, nil
}

func segPerm(flags uint32) PagePerm {
	if flags&pfX != 0 {
		return PageRX
	}
	if flags&pfW != 0 {
		return PageRW
	}
	return PageRO
}

func findSegment(segments []Segment, vaddr, size uint64) *Segment {
	end := vaddr + size
	if end < vaddr {
		return nil
	}
	for i := range segments {
		s := &segments[i]
		if vaddr >= s.Vaddr && end <= s.Vaddr+s.Memsz {
			return s
		}
	}
	return nil
}

func vaddrToFileOffset(segments []Segment, vaddr, size uint64) (uint64, bool) {
	end := vaddr + size
	if end < vaddr {
		return 0, false
	}
	for i := range segments {
		s := &segments[i]
		if vaddr >= s.Vaddr && end <= s.Vaddr+s.Filesz {
			return s.Offset + (vaddr - s.Vaddr), true
		}
	}
	return 0, false
}

func readCString(data []byte, segments []Segment, vaddr, maxLen uint64) (string, error) {
	seg := findSegment(segments, vaddr, 1)
	if seg == nil || vaddr >= seg.Vaddr+seg.Filesz {
		return "", fmt.Errorf("address %#x not in file-backed PT_LOAD", vaddr)
	}
	start := seg.Offset + (vaddr - seg.Vaddr)
	limit := seg.Offset + seg.Filesz
	if start+maxLen+1 < limit {
		limit = start + maxLen + 1
	}
	idx := bytes.IndexByte(data[start:limit], 0)
	if idx < 0 {
		return "", fmt.Errorf("unterminated or overly long string at %#x", vaddr)
	}
	return string(data[start : start+uint64(idx)]), nil
}
