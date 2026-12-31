// SPDX-License-Identifier: GPL-3.0-or-later
package appcore

import (
	"encoding/binary"
)

// FixtureRoutineSpec defines one synthetic exported AArch64 routine built by BuildTestELF.
type FixtureRoutineSpec struct {
	Name    string
	Init    []uint32
	Run     []uint32
	Step    []uint32
	Quiesce []uint32
	OnIRQ   []uint32
}

// FixtureOptions controls valid and intentionally malformed AArch64 ELF generation
// for unit tests, QEMU CI, and DE25 on-silicon EL0t negative security tests.
type FixtureOptions struct {
	Routines   []FixtureRoutineSpec
	MakeWX     bool // Emit PF_W|PF_X on text segment
	AddInterp  bool // Add forbidden PT_INTERP header
	AddNeeded  bool // Add forbidden DT_NEEDED entry
	AddUndef   bool // Add forbidden SHN_UNDEF symbol
	BadReloc   bool // Emit non-RELATIVE relocation type
	TextWrite  bool // Emit relocation targeting RX segment
	DropExport bool // Omit .fes_appcore_exports section
}

// Minimal AArch64 instruction encoders for deterministic test binaries.
const (
	InsnRET    uint32 = 0xd65f03c0
	InsnWFE    uint32 = 0xd503205f
	InsnSVC0   uint32 = 0xd4000001
	InsnLoop   uint32 = 0x14000000 // b .
	InsnRet0   uint32 = 0x52800000 // mov w0, #0
	InsnNOP    uint32 = 0xd503201f
)

// BuildTestELF builds a deterministic ELF64 AArch64 ET_DYN binary containing
// the requested machine-code routines (and optional security-test defects).
func BuildTestELF(opts FixtureOptions) []byte {
	const (
		textVaddr = uint64(0x0000)
		textOff   = uint64(0x1000)
		roVaddr   = uint64(0x1000)
		roOff     = uint64(0x2000)
		rwVaddr   = uint64(0x2000)
		rwOff     = uint64(0x3000)
	)

	var textBuf []byte
	// Reserve offset 0 so every valid function pointer is strictly non-zero.
	textBuf = make([]byte, 4)
	binary.LittleEndian.PutUint32(textBuf, InsnNOP)
	appendInsns := func(insns []uint32) uint64 {
		if len(insns) == 0 {
			return 0
		}
		addr := textVaddr + uint64(len(textBuf))
		for _, insn := range insns {
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], insn)
			textBuf = append(textBuf, b[:]...)
		}
		return addr
	}

	type builtExp struct {
		nameOff   uint64
		vtableOff uint64
		initAddr  uint64
		runAddr   uint64
		stepAddr  uint64
		quiAddr   uint64
		irqAddr   uint64
	}

	var roBuf []byte
	var rwBuf []byte
	type relocItem struct {
		off    uint64
		typ    uint64
		addend int64
	}
	var relocs []relocItem

	appendBytes := func(dst *[]byte, base uint64, b []byte) uint64 {
		addr := base + uint64(len(*dst))
		*dst = append(*dst, b...)
		return addr
	}
	alignBuf := func(dst *[]byte, align int) {
		for len(*dst)%align != 0 {
			*dst = append(*dst, 0)
		}
	}

	var built []builtExp
	for _, r := range opts.Routines {
		initA := appendInsns(r.Init)
		runA := appendInsns(r.Run)
		stepA := appendInsns(r.Step)
		quiA := appendInsns(r.Quiesce)
		irqA := appendInsns(r.OnIRQ)
		nameA := appendBytes(&roBuf, roVaddr, append([]byte(r.Name), 0))
		alignBuf(&rwBuf, 8)
		vt := make([]byte, vtableSize)
		binary.LittleEndian.PutUint32(vt[0:4], ABIVersion)
		vtA := appendBytes(&rwBuf, rwVaddr, vt)
		for idx, fn := range []uint64{initA, runA, stepA, quiA, irqA} {
			if fn != 0 {
				relocs = append(relocs, relocItem{off: vtA + 8 + uint64(idx)*8, typ: rAArch64Relative, addend: int64(fn)})
			}
		}
		built = append(built, builtExp{
			nameOff:   nameA,
			vtableOff: vtA,
			initAddr:  initA,
			runAddr:   runA,
			stepAddr:  stepA,
			quiAddr:   quiA,
			irqAddr:   irqA,
		})
	}
	if len(textBuf) == 0 {
		appendInsns([]uint32{InsnRET})
	}

	// Place .fes_appcore_exports inside RW so R_AARCH64_RELATIVE populates name/vtable pointers.
	alignBuf(&rwBuf, 8)
	expVaddr := rwVaddr + uint64(len(rwBuf))
	expSize := uint64(len(built) * exportEntrySize)
	for _, b := range built {
		slotAddr := rwVaddr + uint64(len(rwBuf))
		rwBuf = append(rwBuf, make([]byte, exportEntrySize)...)
		relocs = append(relocs, relocItem{off: slotAddr, typ: rAArch64Relative, addend: int64(b.nameOff)})
		relocs = append(relocs, relocItem{off: slotAddr + 8, typ: rAArch64Relative, addend: int64(b.vtableOff)})
	}

	if opts.BadReloc {
		alignBuf(&rwBuf, 8)
		badAddr := rwVaddr + uint64(len(rwBuf))
		rwBuf = append(rwBuf, make([]byte, 8)...)
		relocs = append(relocs, relocItem{off: badAddr, typ: 257 /* R_AARCH64_ABS64 */, addend: int64(textVaddr)})
	}
	if opts.TextWrite {
		relocs = append(relocs, relocItem{off: textVaddr, typ: rAArch64Relative, addend: int64(textVaddr)})
	}

	// Dynamic section in RW.
	alignBuf(&roBuf, 8)
	relaVaddr := roVaddr + uint64(len(roBuf))
	var relaBuf []byte
	for _, rel := range relocs {
		var entry [24]byte
		binary.LittleEndian.PutUint64(entry[0:8], rel.off)
		binary.LittleEndian.PutUint64(entry[8:16], rel.typ)
		binary.LittleEndian.PutUint64(entry[16:24], uint64(rel.addend))
		relaBuf = append(relaBuf, entry[:]...)
	}
	roBuf = append(roBuf, relaBuf...)

	alignBuf(&rwBuf, 8)
	dynVaddr := rwVaddr + uint64(len(rwBuf))
	dynStartInRW := uint64(len(rwBuf))
	writeDyn := func(tag int64, val uint64) {
		var e [16]byte
		binary.LittleEndian.PutUint64(e[0:8], uint64(tag))
		binary.LittleEndian.PutUint64(e[8:16], val)
		rwBuf = append(rwBuf, e[:]...)
	}
	if opts.AddNeeded {
		writeDyn(dtNeeded, 1)
	}
	if len(relaBuf) > 0 {
		writeDyn(dtRela, relaVaddr)
		writeDyn(dtRelaSz, uint64(len(relaBuf)))
		writeDyn(dtRelaEnt, 24)
	}
	writeDyn(dtNull, 0)
	dynSize := uint64(len(rwBuf)) - dynStartInRW

	// Optional undefined symbol table (non-allocated section).
	var symBuf []byte
	if opts.AddUndef {
		symBuf = make([]byte, 48) // null + 1 SHN_UNDEF symbol
		symBuf[24+4] = 0x10       // STB_GLOBAL
	}

	// Optional PT_INTERP string.
	var interpOff uint64
	interpStr := []byte("/lib/ld-linux-aarch64.so.1\x00")

	// Section names string table.
	shstr := []byte("\x00.text\x00.rodata\x00.data\x00.rela.dyn\x00.fes_appcore_exports\x00.symtab\x00.shstrtab\x00")
	nameIdx := func(s string) uint32 {
		target := []byte(s + "\x00")
		for i := 0; i+len(target) <= len(shstr); i++ {
			match := true
			for j := range target {
				if shstr[i+j] != target[j] {
					match = false
					break
				}
			}
			if match && (i == 0 || shstr[i-1] == 0) {
				return uint32(i)
			}
		}
		return 0
	}

	// Layout:
	//   0x0000: ELF header + program headers
	//   0x1000: .text (<= 4 KiB)
	//   0x2000: .rodata + .rela.dyn (<= 4 KiB)
	//   0x3000: .data + .fes_appcore_exports + .dynamic (<= 4 KiB)
	//   0x4000: non-alloc (.symtab, .shstrtab, interp, section headers)
	textFileSize := alignUp(uint64(len(textBuf)), 16)
	roFileSize := alignUp(uint64(len(roBuf)), 16)
	rwFileSize := alignUp(uint64(len(rwBuf)), 16)
	if textFileSize > PageSize || roFileSize > PageSize || rwFileSize > PageSize {
		panic("appcore.BuildTestELF: fixture segment exceeds 4 KiB")
	}

	totalPh := 4 // 3 PT_LOAD + PT_DYNAMIC
	if opts.AddInterp {
		totalPh++
	}

	const auxOff = uint64(0x4000)
	var auxBuf []byte
	symOff := auxOff
	auxBuf = append(auxBuf, symBuf...)
	if opts.AddInterp {
		interpOff = auxOff + uint64(len(auxBuf))
		auxBuf = append(auxBuf, interpStr...)
	}
	shstrOff := auxOff + uint64(len(auxBuf))
	auxBuf = append(auxBuf, shstr...)
	for len(auxBuf)%8 != 0 {
		auxBuf = append(auxBuf, 0)
	}
	shOff := auxOff + uint64(len(auxBuf))

	type shDef struct {
		name      uint32
		typ       uint32
		flags     uint64
		addr      uint64
		off       uint64
		size      uint64
		entsize   uint64
	}
	shdrs := []shDef{{}} // null section
	shdrs = append(shdrs, shDef{name: nameIdx(".text"), typ: 1, flags: 6, addr: textVaddr, off: textOff, size: uint64(len(textBuf))})
	shdrs = append(shdrs, shDef{name: nameIdx(".rodata"), typ: 1, flags: 2, addr: roVaddr, off: roOff, size: uint64(len(roBuf))})
	shdrs = append(shdrs, shDef{name: nameIdx(".data"), typ: 1, flags: 3, addr: rwVaddr, off: rwOff, size: uint64(len(rwBuf))})
	if len(relaBuf) > 0 {
		shdrs = append(shdrs, shDef{name: nameIdx(".rela.dyn"), typ: shtRela, flags: 2, addr: relaVaddr, off: roOff + (relaVaddr - roVaddr), size: uint64(len(relaBuf)), entsize: 24})
	}
	if !opts.DropExport {
		shdrs = append(shdrs, shDef{name: nameIdx(SectionNameExports), typ: 1, flags: 3, addr: expVaddr, off: rwOff + (expVaddr - rwVaddr), size: expSize})
	}
	if opts.AddUndef {
		shdrs = append(shdrs, shDef{name: nameIdx(".symtab"), typ: shtSymtab, off: symOff, size: uint64(len(symBuf)), entsize: 24})
	}
	shstrIdx := uint16(len(shdrs))
	shdrs = append(shdrs, shDef{name: nameIdx(".shstrtab"), typ: 3, off: shstrOff, size: uint64(len(shstr))})

	out := make([]byte, int(shOff)+len(shdrs)*64)
	// ELF header.
	copy(out[0:4], []byte{0x7f, 'E', 'L', 'F'})
	out[4] = elfClass64
	out[5] = elfDataLSB
	out[6] = 1
	binary.LittleEndian.PutUint16(out[16:18], elfTypeDyn)
	binary.LittleEndian.PutUint16(out[18:20], emAArch64)
	binary.LittleEndian.PutUint32(out[20:24], 1)
	binary.LittleEndian.PutUint64(out[32:40], 64)
	binary.LittleEndian.PutUint64(out[40:48], shOff)
	binary.LittleEndian.PutUint16(out[52:54], 64)
	binary.LittleEndian.PutUint16(out[54:56], 56)
	binary.LittleEndian.PutUint16(out[56:58], uint16(totalPh))
	binary.LittleEndian.PutUint16(out[58:60], 64)
	binary.LittleEndian.PutUint16(out[60:62], uint16(len(shdrs)))
	binary.LittleEndian.PutUint16(out[62:64], shstrIdx)

	writePh := func(idx int, typ, flags uint32, off, vaddr, sz uint64) {
		p := 64 + idx*56
		binary.LittleEndian.PutUint32(out[p:p+4], typ)
		binary.LittleEndian.PutUint32(out[p+4:p+8], flags)
		binary.LittleEndian.PutUint64(out[p+8:p+16], off)
		binary.LittleEndian.PutUint64(out[p+16:p+24], vaddr)
		binary.LittleEndian.PutUint64(out[p+24:p+32], vaddr)
		binary.LittleEndian.PutUint64(out[p+32:p+40], sz)
		binary.LittleEndian.PutUint64(out[p+40:p+48], sz)
		binary.LittleEndian.PutUint64(out[p+48:p+56], PageSize)
	}
	textFlags := uint32(pfR | pfX)
	if opts.MakeWX {
		textFlags |= pfW
	}
	phIdx := 0
	writePh(phIdx, ptLoad, textFlags, textOff, textVaddr, uint64(len(textBuf)))
	phIdx++
	writePh(phIdx, ptLoad, pfR, roOff, roVaddr, uint64(len(roBuf)))
	phIdx++
	writePh(phIdx, ptLoad, pfR|pfW, rwOff, rwVaddr, uint64(len(rwBuf)))
	phIdx++
	writePh(phIdx, ptDynamic, pfR|pfW, rwOff+dynStartInRW, dynVaddr, dynSize)
	phIdx++
	if opts.AddInterp {
		writePh(phIdx, ptInterp, pfR, interpOff, 0, uint64(len(interpStr)))
	}

	copy(out[textOff:], textBuf)
	copy(out[roOff:], roBuf)
	copy(out[rwOff:], rwBuf)
	copy(out[auxOff:], auxBuf)

	for i, s := range shdrs {
		p := int(shOff) + i*64
		binary.LittleEndian.PutUint32(out[p:p+4], s.name)
		binary.LittleEndian.PutUint32(out[p+4:p+8], s.typ)
		binary.LittleEndian.PutUint64(out[p+8:p+16], s.flags)
		binary.LittleEndian.PutUint64(out[p+16:p+24], s.addr)
		binary.LittleEndian.PutUint64(out[p+24:p+32], s.off)
		binary.LittleEndian.PutUint64(out[p+32:p+40], s.size)
		binary.LittleEndian.PutUint64(out[p+56:p+64], s.entsize)
	}
	return out
}
