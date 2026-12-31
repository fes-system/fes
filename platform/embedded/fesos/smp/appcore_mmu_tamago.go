//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unsafe"

	"github.com/fes-system/fes/sources/software/appcore"
)

// Fixed EL0t virtual address layout inside [0x3000_0000, 0x3800_0000).
// Unused on both Agilex 5 (peripherals 0x1080_0000..0x20ff_ffff, RAM 0x8400_0000)
// and QEMU virt (RAM 0x4000_0000, DMA 0x5000_0000..0x6000_0000).
const (
	appVATrampoline  uint64 = 0x3000_0000 // 4 KiB RO+EL0 UXN=0 PXN=1
	appVACtx         uint64 = 0x3001_0000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAStopReq     uint64 = 0x3001_1000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAInputSnap   uint64 = 0x3001_2000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAViewport    uint64 = 0x3001_3000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAELFBase     uint64 = 0x3002_0000 // relocated W^X ELF image (<= 1.875 MiB)
	appVAStackBase   uint64 = 0x3100_0000 // 64 KiB RW+EL0 guarded stack
	appVAStackTop    uint64 = 0x3101_0000
	appVAScratchBase uint64 = 0x3200_0000 // scratch_bytes RW+EL0 WB
	appVASharedBase  uint64 = 0x3300_0000 // shared_bytes + MediaRing RW+EL0 WB
	appVAMMIOCore    uint64 = 0x2002_0000 // optional 64 KiB Device-nGnRE RW+EL0
	appVAHPSWindow   uint64 = 0x3400_0000 // optional Normal-NC RW+EL0 slice

	appTrampHostAPI  uint64 = appVATrampoline + 0x100
	appTrampRet      uint64 = appVATrampoline + 0x000
	appTrampLog      uint64 = appVATrampoline + 0x004
	appTrampPresent  uint64 = appVATrampoline + 0x00c
	appTrampJitFlush uint64 = appVATrampoline + 0x014
	appTrampSubmit   uint64 = appVATrampoline + 0x020
	appTrampPoll     uint64 = appVATrampoline + 0x080

	appMaxScratchArena = 1 << 20 // 1 MiB per slot in static noptrbss pool
	appMaxSharedArena  = 1 << 20 // 1 MiB shared across slots (includes MediaRing at offset 0)
	appMaxELFArena     = 1 << 20 // 1 MiB relocated ELF image
	appStackBytes      = 64 << 10
	appPageBytes       = 4096

	// ARM64 stage-1 descriptor bits (4 KiB granule, 39-bit VA).
	descValid = uint64(1)
	descTable = uint64(3)
	descBlock = uint64(1)
	descPage  = uint64(3)
	descAF    = uint64(1 << 10)
	descPXN   = uint64(1 << 53)
	descUXN   = uint64(1 << 54)
	descSHOut = uint64(2 << 8)
	descSHIn  = uint64(3 << 8)
	descAttr0 = uint64(0 << 2) // Device-nGnRE (MAIR[0]=0x00)
	descAttr1 = uint64(1 << 2) // Normal-WB    (MAIR[1]=0xff)
	descAttr2 = uint64(2 << 2) // Normal-NC    (MAIR[2]=0x44)
	descAPRW1 = uint64(0 << 6) // EL1 RW, EL0 none
	descAPRO1 = uint64(2 << 6) // EL1 RO, EL0 none
	descAPRW0 = uint64(1 << 6) // EL1+EL0 RW
	descAPRO0 = uint64(3 << 6) // EL1+EL0 RO
	descAddrM = uint64(0x0000_00ff_ffff_f000)
	descBlockM = uint64(0x0000_00ff_ffe0_0000)

	// DE25 default HPS window physical base (pr_shell.go:45).
	de25HPSWindowPhysBase uint64 = 0xa000_0000
)

// Static 4 KiB-aligned noptrbss backing pool for per-slot EL0t page tables and arenas.
// Never scanned or moved by Go GC, and never modifies Core 0's 5 pinned table pages.
type appPageTable [512]uint64

type appSlotTables struct {
	l1        appPageTable
	l2Zero    appPageTable
	l2RAM     appPageTable
	l3LowZero appPageTable
	l3RAMLeaf appPageTable
	l3User0   appPageTable
	l3Stack   appPageTable
	l3Scratch appPageTable
	l3Shared  appPageTable
	l3MMIO    appPageTable
	l3HPSWin  appPageTable
}

var (
	// Over-allocate by 4096 bytes so each sub-table is guaranteed 4 KiB aligned.
	appTablesRaw     [SlotCount*unsafe.Sizeof(appSlotTables{}) + appPageBytes]byte
	appTrampPageRaw  [appPageBytes*2]byte
	appCtxPagesRaw   [SlotCount*appPageBytes + appPageBytes]byte
	appStopPagesRaw  [SlotCount*appPageBytes + appPageBytes]byte
	appViewPageRaw   [appPageBytes*2]byte
	appSnapPageRaw   [appPageBytes*2]byte
	appELFArenaRaw   [appMaxELFArena + appPageBytes]byte
	appStacksRaw     [SlotCount*appStackBytes + appPageBytes]byte
	appScratchRaw    [SlotCount*appMaxScratchArena + appPageBytes]byte
	appSharedRaw     [appMaxSharedArena + appPageBytes]byte
	appLogRing       AppLogRing
)

func alignPage(p uintptr) uintptr {
	return (p + appPageBytes - 1) &^ (appPageBytes - 1)
}

func appSlotTablePtr(sid SlotID) *appSlotTables {
	base := alignPage(uintptr(unsafe.Pointer(&appTablesRaw[0])))
	return (*appSlotTables)(unsafe.Pointer(base + uintptr(sid)*unsafe.Sizeof(appSlotTables{})))
}

func appTrampolinePtr() *[appPageBytes]byte {
	return (*[appPageBytes]byte)(unsafe.Pointer(alignPage(uintptr(unsafe.Pointer(&appTrampPageRaw[0])))))
}

func appCtxPagePtr(sid SlotID) *[appPageBytes]byte {
	base := alignPage(uintptr(unsafe.Pointer(&appCtxPagesRaw[0])))
	return (*[appPageBytes]byte)(unsafe.Pointer(base + uintptr(sid)*appPageBytes))
}

func appStopPagePtr(sid SlotID) *[appPageBytes]byte {
	base := alignPage(uintptr(unsafe.Pointer(&appStopPagesRaw[0])))
	return (*[appPageBytes]byte)(unsafe.Pointer(base + uintptr(sid)*appPageBytes))
}

func appViewportPagePtr() *[appPageBytes]byte {
	return (*[appPageBytes]byte)(unsafe.Pointer(alignPage(uintptr(unsafe.Pointer(&appViewPageRaw[0])))))
}

func appSnapAliasPagePtr() *[appPageBytes]byte {
	return (*[appPageBytes]byte)(unsafe.Pointer(alignPage(uintptr(unsafe.Pointer(&appSnapPageRaw[0])))))
}

func appELFArenaSlice() []byte {
	base := alignPage(uintptr(unsafe.Pointer(&appELFArenaRaw[0])))
	return unsafe.Slice((*byte)(unsafe.Pointer(base)), appMaxELFArena)
}

func appSlotStackPtr(sid SlotID) uintptr {
	base := alignPage(uintptr(unsafe.Pointer(&appStacksRaw[0])))
	return base + uintptr(sid)*appStackBytes
}

func appSlotScratchPtr(sid SlotID) uintptr {
	base := alignPage(uintptr(unsafe.Pointer(&appScratchRaw[0])))
	return base + uintptr(sid)*appMaxScratchArena
}

func appSharedArenaSlice() []byte {
	base := alignPage(uintptr(unsafe.Pointer(&appSharedRaw[0])))
	return unsafe.Slice((*byte)(unsafe.Pointer(base)), appMaxSharedArena)
}

func writeTrampoline() {
	page := appTrampolinePtr()
	clear(page[:])
	put := func(off uint64, insn uint32) {
		binary.LittleEndian.PutUint32(page[off:off+4], insn)
	}
	// 0x000: return stub (SVC #0)
	put(0x000, 0xd4000001)
	// 0x004: log_utf8(ptr, len) -> SVC #1; RET
	put(0x004, 0xd4000021)
	put(0x008, 0xd65f03c0)
	// 0x00c: scanout_present(slot, crop) -> SVC #2; RET
	put(0x00c, 0xd4000041)
	put(0x010, 0xd65f03c0)
	// 0x014: jit_flush_all() -> SVC #3; RET
	put(0x014, 0xd4000061)
	put(0x018, 0xd65f03c0)

	// 0x020: int media_try_submit(const fes_media_req_t *req)
	// Matches appcore.MediaRing offsets:
	//   0x000 req_head, 0x040 req_tail, 0x080 resp_head, 0x0c0 resp_tail
	//   0x100 reqs[16] (32B each), 0x300 resps[16] (16B each)
	submit := []uint32{
		0xd2800001, // movz x1, #0x0000
		0xf2a66001, // movk x1, #0x3300, lsl #16   (x1 = 0x3300_0000)
		0xf9400022, // ldr  x2, [x1, #0x00]       (req_head)
		0xc8dffc23, // ldar x3, [x1, #0x40]? wait: load addr first
	}
	_ = submit
	// Encode clean exact AArch64 without offset mistakes:
	// x1 = 0x3300_0000 (ring base)
	// x4 = x1 + 0x40 (&req_tail), ldar x3, [x4]
	subInsns := []uint32{
		0xd2800001,             // movz x1, #0
		0xf2a66001,             // movk x1, #0x3300, lsl #16
		0xf9400022,             // ldr  x2, [x1, #0x0]     (head)
		0x91010024,             // add  x4, x1, #0x40
		0xc8dffc83,             // ldar x3, [x4]           (tail)
		0xcb030045,             // sub  x5, x2, x3         (used)
		0xf10040bf,             // cmp  x5, #16
		0x54000182,             // b.hs full (+48 -> 12 insns)
		0x92400c45,             // and  x5, x2, #15        (slot = head & 15)
		0x91040024,             // add  x4, x1, #0x100     (reqs base)
		0x8b051484,             // add  x4, x4, x5, lsl #5 (&reqs[slot])
		0xa9401805,             // ldp  x5, x6, [x0, #0]
		0xa9001885,             // stp  x5, x6, [x4, #0]
		0xa9411805,             // ldp  x5, x6, [x0, #16]
		0xa9011885,             // stp  x5, x6, [x4, #16]
		0x91000442,             // add  x2, x2, #1
		0xc89ffc22,             // stlr x2, [x1]           (req_head = head+1)
		0x52800000,             // mov  w0, #0
		0xd65f03c0,             // ret
		0x12800000,             // full: mov w0, #-1
		0xd65f03c0,             // ret
	}
	for i, insn := range subInsns {
		put(0x020+uint64(i)*4, insn)
	}

	// 0x080: int media_try_poll(fes_media_resp_t *out)
	pollInsns := []uint32{
		0xd2800001,             // movz x1, #0
		0xf2a66001,             // movk x1, #0x3300, lsl #16
		0x91020024,             // add  x4, x1, #0x80      (&resp_head)
		0xc8dffc82,             // ldar x2, [x4]           (resp_head)
		0xf9406023,             // ldr  x3, [x1, #0xc0]    (resp_tail)
		0xeb03005f,             // cmp  x2, x3
		0x54000120,             // b.eq empty (+36 -> 9 insns)
		0x92400c65,             // and  x5, x3, #15        (slot = tail & 15)
		0x910c0024,             // add  x4, x1, #0x300     (resps base)
		0x8b051084,             // add  x4, x4, x5, lsl #4 (&resps[slot])
		0xa9401885,             // ldp  x5, x6, [x4, #0]
		0xa9001805,             // stp  x5, x6, [x0, #0]
		0x91000463,             // add  x3, x3, #1
		0x91030024,             // add  x4, x1, #0xc0      (&resp_tail)
		0xc89ffc83,             // stlr x3, [x4]           (resp_tail = tail+1)
		0x52800000,             // mov  w0, #0
		0xd65f03c0,             // ret
		0x12800000,             // empty: mov w0, #-1
		0xd65f03c0,             // ret
	}
	for i, insn := range pollInsns {
		put(0x080+uint64(i)*4, insn)
	}

	// 0x100: fes_host_api_v1_t (64 bytes, matches fes_appcore.h exactly).
	binary.LittleEndian.PutUint32(page[0x100:0x104], 64)
	binary.LittleEndian.PutUint32(page[0x104:0x108], appcore.ABIVersion)
	binary.LittleEndian.PutUint64(page[0x108:0x110], appVAInputSnap)
	binary.LittleEndian.PutUint64(page[0x110:0x118], appVAViewport)
	binary.LittleEndian.PutUint64(page[0x118:0x120], appTrampSubmit)
	binary.LittleEndian.PutUint64(page[0x120:0x128], appTrampPoll)
	binary.LittleEndian.PutUint64(page[0x128:0x130], appTrampLog)
	binary.LittleEndian.PutUint64(page[0x130:0x138], appTrampPresent)
	binary.LittleEndian.PutUint64(page[0x138:0x140], appTrampJitFlush)

	syncICacheRange(uintptr(unsafe.Pointer(&page[0])), appPageBytes)
}

func sanitizeEL1Only(desc uint64) uint64 {
	if desc&descValid == 0 {
		return 0
	}
	// Clear AP[1] (bit 7) so EL0 cannot read/write; set UXN (bit 54).
	return (desc &^ (1 << 7)) | descUXN
}

func makeL3Desc(pa uint64, attrs uint64) uint64 {
	return (pa & descAddrM) | attrs | descAF | descPage
}

func makeTableDesc(tablePtr uintptr) uint64 {
	return (uint64(tablePtr) & descAddrM) | descTable
}

func buildSlotPageTables(sid SlotID, core0TTBR0 uint64, elfImage *appcore.RelocatedImage, elfPA uintptr, scratchBytes, sharedBytes uint64, mapMMIOCore bool, hpsSliceOffset, hpsSliceBytes uint64) (uint64, error) {
	if core0TTBR0 == 0 {
		return 0, errors.New("smp: zero Core 0 TTBR0_EL1")
	}
	if scratchBytes > appMaxScratchArena || sharedBytes > appMaxSharedArena {
		return 0, fmt.Errorf("smp: appcore arena exceeds static pool (scratch=%d shared=%d)", scratchBytes, sharedBytes)
	}
	t := appSlotTablePtr(sid)
	*t = appSlotTables{}

	// Clone Core 0 L1 (read-only) -> private L1/L2/L3 tables with AP[1]=0, UXN=1.
	c0L1 := (*appPageTable)(unsafe.Pointer(uintptr(core0TTBR0)))
	for i := 0; i < 512; i++ {
		d := c0L1[i]
		if d&descValid == 0 {
			continue
		}
		if d&3 == descTable {
			srcL2 := (*appPageTable)(unsafe.Pointer(uintptr(d & descAddrM)))
			var dstL2 *appPageTable
			var dstL3 *appPageTable
			if i == 0 {
				dstL2 = &t.l2Zero
				dstL3 = &t.l3LowZero
			} else {
				dstL2 = &t.l2RAM
				dstL3 = &t.l3RAMLeaf
			}
			for j := 0; j < 512; j++ {
				ed := srcL2[j]
				if ed&descValid == 0 {
					continue
				}
				if ed&3 == descTable {
					srcL3 := (*appPageTable)(unsafe.Pointer(uintptr(ed & descAddrM)))
					for k := 0; k < 512; k++ {
						dstL3[k] = sanitizeEL1Only(srcL3[k])
					}
					dstL2[j] = makeTableDesc(uintptr(unsafe.Pointer(dstL3)))
				} else {
					dstL2[j] = sanitizeEL1Only(ed)
				}
			}
			t.l1[i] = makeTableDesc(uintptr(unsafe.Pointer(dstL2)))
		} else {
			t.l1[i] = sanitizeEL1Only(d)
		}
	}

	// Ensure L2[0x3000_0000..0x35ff_ffff] are unmapped before placing EL0 pages.
	const l2User0Idx = int((appVATrampoline >> 21) & 511)
	const l2StackIdx = int((appVAStackBase >> 21) & 511)
	const l2ScratchIdx = int((appVAScratchBase >> 21) & 511)
	const l2SharedIdx = int((appVASharedBase >> 21) & 511)
	const l2MMIOIdx = int((appVAMMIOCore >> 21) & 511)
	const l2HPSWinIdx = int((appVAHPSWindow >> 21) & 511)

	// Map L3_User0: trampoline, RO ctx/stop/input/viewport, and W^X relocated ELF.
	t.l3User0[0] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appTrampolinePtr()))), descAPRO0|descPXN|descSHIn|descAttr1)
	t.l3User0[0x10] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appCtxPagePtr(sid)))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	t.l3User0[0x11] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appStopPagePtr(sid)))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	t.l3User0[0x12] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appSnapAliasPagePtr()))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	t.l3User0[0x13] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appViewportPagePtr()))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)

	if elfImage != nil {
		if elfImage.MemSpan > appMaxELFArena {
			return 0, fmt.Errorf("smp: appcore ELF span %d exceeds %d", elfImage.MemSpan, appMaxELFArena)
		}
		for _, span := range elfImage.Pages {
			var attrs uint64
			switch span.Perm {
			case appcore.PageRX:
				attrs = descAPRO0 | descPXN | descSHIn | descAttr1
			case appcore.PageRW:
				attrs = descAPRW0 | descPXN | descUXN | descSHIn | descAttr1
			default:
				attrs = descAPRO0 | descPXN | descUXN | descSHIn | descAttr1
			}
			for off := uint64(0); off < span.Bytes; off += appPageBytes {
				va := appVAELFBase + span.Offset + off
				l3Idx := int((va >> 12) & 511)
				if int((va>>21)&511) != l2User0Idx {
					return 0, fmt.Errorf("smp: appcore ELF page %#x overflows 2MiB user window", va)
				}
				t.l3User0[l3Idx] = makeL3Desc(uint64(elfPA)+span.Offset+off, attrs)
			}
		}
	}
	t.l2Zero[l2User0Idx] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3User0)))

	// Map L3_Stack: 64 KiB RW+EL0 guarded by unmapped pages on both sides.
	stackPA := uint64(appSlotStackPtr(sid))
	for off := uint64(0); off < appStackBytes; off += appPageBytes {
		t.l3Stack[int(off/appPageBytes)] = makeL3Desc(stackPA+off, descAPRW0|descPXN|descUXN|descSHIn|descAttr1)
	}
	t.l2Zero[l2StackIdx] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Stack)))

	// Map L3_Scratch: scratch_bytes RW+EL0 WB.
	if scratchBytes > 0 {
		scrPA := uint64(appSlotScratchPtr(sid))
		for off := uint64(0); off < scratchBytes; off += appPageBytes {
			t.l3Scratch[int(off/appPageBytes)] = makeL3Desc(scrPA+off, descAPRW0|descPXN|descUXN|descSHIn|descAttr1)
		}
		t.l2Zero[l2ScratchIdx] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Scratch)))
	} else {
		t.l2Zero[l2ScratchIdx] = 0
	}

	// Map L3_Shared: shared_bytes (at least 1 page for MediaRing at offset 0).
	mapShared := sharedBytes
	if mapShared < appPageBytes {
		mapShared = appPageBytes
	}
	sharedPA := uint64(uintptr(unsafe.Pointer(&appSharedArenaSlice()[0])))
	for off := uint64(0); off < mapShared; off += appPageBytes {
		t.l3Shared[int(off/appPageBytes)] = makeL3Desc(sharedPA+off, descAPRW0|descPXN|descUXN|descSHIn|descAttr1)
	}
	t.l2Zero[l2SharedIdx] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Shared)))

	// Optional Tier A core-64k MMIO isolation: split 0x2000_0000 2MiB block into 4KiB L3 pages.
	// Only 0x2002_0000..0x2002_FFFF (16 pages) is EL0-accessible; system CSRs stay EL1-only!
	if mapMMIOCore {
		for p := 0; p < 512; p++ {
			pa := uint64(0x2000_0000) + uint64(p)*appPageBytes
			attrs := descAPRW1 | descPXN | descUXN | descSHOut | descAttr0
			if pa >= appVAMMIOCore && pa < appVAMMIOCore+0x10000 {
				attrs = descAPRW0 | descPXN | descUXN | descSHOut | descAttr0
			}
			t.l3MMIO[p] = makeL3Desc(pa, attrs)
		}
		t.l2Zero[l2MMIOIdx] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3MMIO)))
	}

	// Optional Tier A hps_window_slice mapped Normal-NC RW+EL0 at 0x3400_0000.
	if hpsSliceBytes > 0 {
		if hpsSliceBytes > 2<<20 {
			return 0, fmt.Errorf("smp: hps_window_slice %d exceeds 2MiB slot mapping", hpsSliceBytes)
		}
		paBase := de25HPSWindowPhysBase + hpsSliceOffset
		for off := uint64(0); off < hpsSliceBytes; off += appPageBytes {
			t.l3HPSWin[int(off/appPageBytes)] = makeL3Desc(paBase+off, descAPRW0|descPXN|descUXN|descSHOut|descAttr2)
		}
		t.l2Zero[l2HPSWinIdx] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3HPSWin)))
	} else {
		t.l2Zero[l2HPSWinIdx] = 0
	}

	cleanCacheRange(uintptr(unsafe.Pointer(t)), unsafe.Sizeof(*t))
	return uint64(uintptr(unsafe.Pointer(&t.l1))), nil
}

func populateCtxPage(sid SlotID, cntfrq, scratchBytes, sharedBytes, hpsBytes uint64, mapMMIOCore bool) {
	p := appCtxPagePtr(sid)
	clear(p[:])
	// Exact offsets matching fes_routine_ctx_t in fes_appcore.h:
	//   0x00 abi_version (u32), 0x04 slot_id (u32)
	//   0x08 stop_req*, 0x10 cntfrq_hz
	//   0x18 scratch_mem, 0x20 scratch_bytes
	//   0x28 shared_mem,  0x30 shared_bytes
	//   0x38 hps_window_mem, 0x40 hps_window_bytes
	//   0x70 mmio_core, 0x78 mmio_core_bytes
	//   0xc0 host*
	binary.LittleEndian.PutUint32(p[0x00:0x04], appcore.ABIVersion)
	binary.LittleEndian.PutUint32(p[0x04:0x08], uint32(sid))
	binary.LittleEndian.PutUint64(p[0x08:0x10], appVAStopReq)
	binary.LittleEndian.PutUint64(p[0x10:0x18], cntfrq)
	if scratchBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x18:0x20], appVAScratchBase)
		binary.LittleEndian.PutUint64(p[0x20:0x28], scratchBytes)
	}
	if sharedBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x28:0x30], appVASharedBase)
		binary.LittleEndian.PutUint64(p[0x30:0x38], sharedBytes)
	}
	if hpsBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x38:0x40], appVAHPSWindow)
		binary.LittleEndian.PutUint64(p[0x40:0x48], hpsBytes)
	}
	if mapMMIOCore {
		binary.LittleEndian.PutUint64(p[0x70:0x78], appVAMMIOCore)
		binary.LittleEndian.PutUint64(p[0x78:0x80], 0x10000)
	}
	binary.LittleEndian.PutUint64(p[0xc0:0xc8], appTrampHostAPI)
	cleanCacheRange(uintptr(unsafe.Pointer(&p[0])), appPageBytes)
}

func readTTBR0() uint64
func syncICacheRange(addr, size uintptr)
func appSlotVectorsAddr() uintptr
func appCallEL0Entry() uintptr
