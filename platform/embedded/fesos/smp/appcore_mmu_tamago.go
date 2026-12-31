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

// Fixed EL0t virtual address layout inside L1[0] [0x2000_0000, 0x3900_0000).
// Unused on both Agilex 5 (peripherals 0x1080_0000..0x20ff_ffff, RAM 0x8400_0000)
// and QEMU virt (RAM 0x4000_0000, DMA 0x5000_0000..0x6000_0000).
const (
	appVATrampoline  uint64 = 0x3000_0000 // 4 KiB RO+EL0 UXN=0 PXN=1
	appVACtx         uint64 = 0x3001_0000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAStopReq     uint64 = 0x3001_1000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAInputSnap   uint64 = 0x3001_2000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVAViewport    uint64 = 0x3001_3000 // 4 KiB RO+EL0 UXN=1 PXN=1
	appVARasterAlias uint64 = 0x3001_4000 // 4 KiB RO+EL0 UXN=1 PXN=1 (standalone beacon)
	appVAELFBase     uint64 = 0x3002_0000 // relocated W^X ELF image (<= 1.875 MiB)
	appVAStackBase   uint64 = 0x3100_0000 // 64 KiB RW+EL0 guarded stack
	appVAStackTop    uint64 = 0x3101_0000
	appVAScratchBase uint64 = 0x3200_0000 // scratch_bytes RW+EL0 WB (<= 8 MiB)
	appVASharedBase  uint64 = 0x3300_0000 // shared_bytes + MediaRing RW+EL0 WB (<= 4 MiB)
	appVAMMIOCore    uint64 = 0x2002_0000 // optional 64 KiB Device-nGnRE RW+EL0
	appVAHPSWindow   uint64 = 0x3400_0000 // optional Normal-NC RW+EL0 slice (<= 32 MiB)
	appVAJITRW       uint64 = 0x3600_0000 // optional jit_bytes RW+EL0 UXN=1 PXN=1 WB (<= 16 MiB)
	appVAJITRX       uint64 = 0x3700_0000 // optional jit_bytes RO+EL0 UXN=0 PXN=1 WB (exec slots only)
	appVAScanout0    uint64 = 0x3800_0000 // perf1 presenter slot 0 (4 MiB)
	appVAScanout1    uint64 = 0x3840_0000 // perf1 presenter slot 1 (4 MiB)
	appVACapture0    uint64 = 0x3880_0000 // perf1 presenter capture slots 0..2 (3 x 2 MiB)
	appVACoherent    uint64 = 0x3900_0000 // Tier B coherent arena RW+EL0 UXN=1 PXN=1 WB ISH (256 KiB..2 MiB)

	appTrampHostAPI  uint64 = appVATrampoline + 0x100
	appTrampRet      uint64 = appVATrampoline + 0x000
	appTrampLog      uint64 = appVATrampoline + 0x004
	appTrampPresent  uint64 = appVATrampoline + 0x00c
	appTrampJitFlush uint64 = appVATrampoline + 0x014
	appTrampSubmit   uint64 = appVATrampoline + 0x020
	appTrampPoll     uint64 = appVATrampoline + 0x080

	appMaxScratchArena       = 8 << 20
	appMaxSharedArena        = 4 << 20
	appMaxJITArena           = 16 << 20
	appMinCoherentArena      = 256 << 10
	appMaxCoherentArena      = 2 << 20
	appMaxHPSWinSlice        = 32 << 20
	appMaxELFArena           = 1 << 20
	appArenaPoolBytes        = 32 << 20
	appPresenterStagingBytes = 4 << 20
	appCaptureSlotBytes      = 2 << 20
	appStackBytes            = 64 << 10
	appPageBytes             = 4096

	// L2 indices inside l2Zero (2 MiB per entry).
	l2IdxUser0    = int((appVATrampoline >> 21) & 511)  // 0x180
	l2IdxStack    = int((appVAStackBase >> 21) & 511)   // 0x188
	l2IdxScratch  = int((appVAScratchBase >> 21) & 511) // 0x190..0x193
	l2IdxShared   = int((appVASharedBase >> 21) & 511)  // 0x198..0x199
	l2IdxMMIO     = int((appVAMMIOCore >> 21) & 511)    // 0x100
	l2IdxHPSWin   = int((appVAHPSWindow >> 21) & 511)   // 0x1a0..0x1af
	l2IdxJITRW    = int((appVAJITRW >> 21) & 511)       // 0x1b0..0x1b7
	l2IdxJITRX    = int((appVAJITRX >> 21) & 511)       // 0x1b8..0x1bf
	l2IdxScanout0 = int((appVAScanout0 >> 21) & 511)    // 0x1c0..0x1c1
	l2IdxScanout1 = int((appVAScanout1 >> 21) & 511)    // 0x1c2..0x1c3
	l2IdxCapture0 = int((appVACapture0 >> 21) & 511)    // 0x1c4..0x1c6
	l2IdxCoherent = int((appVACoherent >> 21) & 511)    // 0x1c8

	// ARM64 stage-1 descriptor bits (4 KiB granule, 39-bit VA).
	descValid  = uint64(1)
	descTable  = uint64(3)
	descPage   = uint64(3)
	descAF     = uint64(1 << 10)
	descPXN    = uint64(1 << 53)
	descUXN    = uint64(1 << 54)
	descSHOut  = uint64(2 << 8)
	descSHIn   = uint64(3 << 8)
	descAttr0  = uint64(0 << 2) // Device-nGnRE (MAIR[0]=0x00)
	descAttr1  = uint64(1 << 2) // Normal-WB    (MAIR[1]=0xff)
	descAttr2  = uint64(2 << 2) // Normal-NC    (MAIR[2]=0x44)
	descAPRW1  = uint64(0 << 6) // EL1 RW, EL0 none
	descAPRW0  = uint64(1 << 6) // EL1+EL0 RW
	descAPRO0  = uint64(3 << 6) // EL1+EL0 RO
	descAddrM  = uint64(0x0000_00ff_ffff_f000)
	descBlockM = uint64(0x0000_00ff_ffe0_0000)

	// DE25 default HPS window physical base (pr_shell.go:45).
	de25HPSWindowPhysBase uint64 = 0xa000_0000

	// Capture trailer beacon word index (matches cpuhdmi.beaconWord = 8).
	appCaptureBeaconOffset = appCaptureSlotBytes - 64 + 8*4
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
	l3Scratch [4]appPageTable
	l3Shared  [2]appPageTable
	l3MMIO    appPageTable
	l3HPSWin  [16]appPageTable
	l3JITRW   [8]appPageTable
	l3JITRX   [8]appPageTable
	l3Scanout [4]appPageTable
	l3Staging  [2]appPageTable
	l3Capture  [3]appPageTable
	l3Coherent [1]appPageTable
}

type slotMappingParams struct {
	sid             SlotID
	core0TTBR0      uint64
	elfImage        *appcore.RelocatedImage
	elfPA           uintptr
	scratchPA       uintptr
	scratchBytes    uint64
	sharedPA        uintptr
	sharedBytes     uint64
	jitPA           uintptr
	jitBytes        uint64
	allowJITExec    bool
	coherentPA      uintptr
	coherentBytes   uint64
	mapMMIOCore     bool
	hpsSliceOffset  uint64
	hpsSliceBytes   uint64
	isPresenter     bool
	hwScanoutSlots  [2]uintptr
	captureSlots    [3]uintptr
	rasterBeaconPA  uintptr
	overlayActive   bool
	initialBackSlot uint8
}

var (
	// Over-allocate by 4096 bytes so each sub-table and arena is 4 KiB aligned.
	appTablesRaw           [SlotCount*unsafe.Sizeof(appSlotTables{}) + appPageBytes]byte
	appTrampPageRaw        [appPageBytes * 2]byte
	appCtxPagesRaw         [SlotCount*appPageBytes + appPageBytes]byte
	appStopPagesRaw        [SlotCount*appPageBytes + appPageBytes]byte
	appViewPageRaw         [appPageBytes * 2]byte
	appSnapPageRaw         [appPageBytes * 2]byte
	appELFArenaRaw         [appMaxELFArena + appPageBytes]byte
	appStacksRaw           [SlotCount*appStackBytes + appPageBytes]byte
	appArenaPoolRaw        [appArenaPoolBytes + appPageBytes]byte
	appCoherentPoolRaw     [appMaxCoherentArena * 2]byte
	appPresenterStagingRaw [appPresenterStagingBytes + appPageBytes]byte
	appLogRing             AppLogRing

	appActiveSharedSlice []byte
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

func appArenaPoolSlice() []byte {
	base := alignPage(uintptr(unsafe.Pointer(&appArenaPoolRaw[0])))
	return unsafe.Slice((*byte)(unsafe.Pointer(base)), appArenaPoolBytes)
}

func appPresenterStagingSlice() []byte {
	base := alignPage(uintptr(unsafe.Pointer(&appPresenterStagingRaw[0])))
	return unsafe.Slice((*byte)(unsafe.Pointer(base)), appPresenterStagingBytes)
}

// CoherentArenaBacking returns a 2 MiB-aligned Normal-WB ISH backing slice
// sized to span bytes (256 KiB..2 MiB, power-of-two).
func CoherentArenaBacking(span uint64) ([]byte, uintptr, error) {
	if span < appMinCoherentArena || span > appMaxCoherentArena || (span&(span-1)) != 0 {
		return nil, 0, fmt.Errorf("smp: invalid coherent_bytes %d (must be power-of-two in 256KiB..2MiB)", span)
	}
	mask := uintptr(appMaxCoherentArena - 1)
	base := (uintptr(unsafe.Pointer(&appCoherentPoolRaw[0])) + mask) &^ mask
	sl := unsafe.Slice((*byte)(unsafe.Pointer(base)), span)
	return sl, base, nil
}

func appSharedArenaSlice() []byte {
	if len(appActiveSharedSlice) > 0 {
		return appActiveSharedSlice
	}
	return appArenaPoolSlice()[:appPageBytes]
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
	subInsns := []uint32{
		0xd2800001, // movz x1, #0
		0xf2a66001, // movk x1, #0x3300, lsl #16 (0x3300_0000)
		0xf9400022, // ldr  x2, [x1, #0x0]     (req_head)
		0x91010024, // add  x4, x1, #0x40
		0xc8dffc83, // ldar x3, [x4]           (req_tail)
		0xcb030045, // sub  x5, x2, x3         (used)
		0xf10040bf, // cmp  x5, #16
		0x54000182, // b.hs full
		0x92400c45, // and  x5, x2, #15
		0x91040024, // add  x4, x1, #0x100
		0x8b051484, // add  x4, x4, x5, lsl #5
		0xa9401805, // ldp  x5, x6, [x0, #0]
		0xa9001885, // stp  x5, x6, [x4, #0]
		0xa9411805, // ldp  x5, x6, [x0, #16]
		0xa9011885, // stp  x5, x6, [x4, #16]
		0x91000442, // add  x2, x2, #1
		0xc89ffc22, // stlr x2, [x1]
		0x52800000, // mov  w0, #0
		0xd65f03c0, // ret
		0x12800000, // full: mov w0, #-1
		0xd65f03c0, // ret
	}
	for i, insn := range subInsns {
		put(0x020+uint64(i)*4, insn)
	}

	// 0x080: int media_try_poll(fes_media_resp_t *out)
	pollInsns := []uint32{
		0xd2800001, // movz x1, #0
		0xf2a66001, // movk x1, #0x3300, lsl #16 (0x3300_0000)
		0x91020024, // add  x4, x1, #0x80
		0xc8dffc82, // ldar x2, [x4]           (resp_head)
		0xf9406023, // ldr  x3, [x1, #0xc0]    (resp_tail)
		0xeb03005f, // cmp  x2, x3
		0x54000120, // b.eq empty
		0x92400c65, // and  x5, x3, #15
		0x910c0024, // add  x4, x1, #0x300
		0x8b051084, // add  x4, x4, x5, lsl #4
		0xa9401885, // ldp  x5, x6, [x4, #0]
		0xa9001805, // stp  x5, x6, [x0, #0]
		0x91000463, // add  x3, x3, #1
		0x91030024, // add  x4, x1, #0xc0
		0xc89ffc83, // stlr x3, [x4]
		0x52800000, // mov  w0, #0
		0xd65f03c0, // ret
		0x12800000, // empty: mov w0, #-1
		0xd65f03c0, // ret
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
	return (desc &^ (1 << 7)) | descUXN
}

func makeL3Desc(pa uint64, attrs uint64) uint64 {
	return (pa & descAddrM) | attrs | descAF | descPage
}

func makeTableDesc(tablePtr uintptr) uint64 {
	return (uint64(tablePtr) & descAddrM) | descTable
}

// core0CacheAttr inspects Core 0's translation descriptor for pa so EL0t aliases
// match Core 0's AttrIndx and shareability exactly (avoiding mismatched memory types).
func core0CacheAttr(core0TTBR0 uint64, pa uint64) uint64 {
	if core0TTBR0 == 0 {
		return descAttr1 | descSHIn
	}
	l1 := (*appPageTable)(unsafe.Pointer(uintptr(core0TTBR0)))
	d1 := l1[(pa>>30)&511]
	if d1&descValid == 0 {
		return descAttr2 | descSHOut
	}
	var leaf uint64
	if d1&3 == descTable {
		l2 := (*appPageTable)(unsafe.Pointer(uintptr(d1 & descAddrM)))
		d2 := l2[(pa>>21)&511]
		if d2&descValid == 0 {
			return descAttr2 | descSHOut
		}
		if d2&3 == descTable {
			l3 := (*appPageTable)(unsafe.Pointer(uintptr(d2 & descAddrM)))
			d3 := l3[(pa>>12)&511]
			if d3&descValid == 0 {
				return descAttr2 | descSHOut
			}
			leaf = d3
		} else {
			leaf = d2
		}
	} else {
		leaf = d1
	}
	// Preserve AttrIndx (bits 4:2) and SH (bits 9:8).
	return leaf & ((7 << 2) | (3 << 8))
}

func mapRegionL3(l2 *appPageTable, l3s []appPageTable, l2StartIdx int, paBase uint64, byteLen uint64, attrs uint64) error {
	if byteLen == 0 {
		return nil
	}
	maxBytes := uint64(len(l3s)) * (2 << 20)
	if byteLen > maxBytes {
		return fmt.Errorf("smp: region bytes %d exceeds L3 slot span %d", byteLen, maxBytes)
	}
	for off := uint64(0); off < byteLen; off += appPageBytes {
		tblIdx := int(off >> 21)
		pIdx := int((off >> 12) & 511)
		l3s[tblIdx][pIdx] = makeL3Desc(paBase+off, attrs)
	}
	tablesNeeded := int((byteLen + (2 << 20) - 1) >> 21)
	for i := 0; i < tablesNeeded; i++ {
		l2[l2StartIdx+i] = makeTableDesc(uintptr(unsafe.Pointer(&l3s[i])))
	}
	return nil
}

func computePresenterL2Descs(t *appSlotTables, backSlot uint8, overlayActive bool) [4]uint64 {
	var out [4]uint64
	if backSlot > 1 {
		return out
	}
	base := int(backSlot) * 2
	if overlayActive {
		out[base+0] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Staging[0])))
		out[base+1] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Staging[1])))
	} else {
		out[base+0] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Scanout[base+0])))
		out[base+1] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Scanout[base+1])))
	}
	return out
}

func applyPresenterL2Descs(sid SlotID, descs [4]uint64) {
	t := appSlotTablePtr(sid)
	for i := 0; i < 4; i++ {
		t.l2Zero[l2IdxScanout0+i] = descs[i]
	}
	cleanCacheRange(uintptr(unsafe.Pointer(&t.l2Zero[l2IdxScanout0])), 4*8)
	tlbiVMALLE1IS()
}

func buildSlotPageTables(p slotMappingParams) (uint64, [4]uint64, error) {
	var initDescs [4]uint64
	if p.core0TTBR0 == 0 {
		return 0, initDescs, errors.New("smp: zero Core 0 TTBR0_EL1")
	}
	if p.scratchBytes > appMaxScratchArena || p.sharedBytes > appMaxSharedArena || p.jitBytes > appMaxJITArena {
		return 0, initDescs, fmt.Errorf("smp: appcore arena exceeds limit (scratch=%d shared=%d jit=%d)",
			p.scratchBytes, p.sharedBytes, p.jitBytes)
	}
	t := appSlotTablePtr(p.sid)
	*t = appSlotTables{}

	// Clone Core 0 L1 (read-only) -> private L1/L2/L3 tables with AP[1]=0, UXN=1.
	c0L1 := (*appPageTable)(unsafe.Pointer(uintptr(p.core0TTBR0)))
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

	// Map L3_User0: trampoline, RO ctx/stop/input/viewport/beacon, and W^X relocated ELF.
	t.l3User0[0x00] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appTrampolinePtr()))), descAPRO0|descPXN|descSHIn|descAttr1)
	t.l3User0[0x10] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appCtxPagePtr(p.sid)))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	t.l3User0[0x11] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appStopPagePtr(p.sid)))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	t.l3User0[0x12] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appSnapAliasPagePtr()))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	t.l3User0[0x13] = makeL3Desc(uint64(uintptr(unsafe.Pointer(appViewportPagePtr()))), descAPRO0|descPXN|descUXN|descSHIn|descAttr1)
	if p.isPresenter && p.captureSlots[0] == 0 && p.rasterBeaconPA != 0 {
		beaconPage := uint64(p.rasterBeaconPA) & descAddrM
		beaconAttr := core0CacheAttr(p.core0TTBR0, beaconPage)
		t.l3User0[0x14] = makeL3Desc(beaconPage, descAPRO0|descPXN|descUXN|beaconAttr)
	}

	if p.elfImage != nil {
		if p.elfImage.MemSpan > appMaxELFArena {
			return 0, initDescs, fmt.Errorf("smp: appcore ELF span %d exceeds %d", p.elfImage.MemSpan, appMaxELFArena)
		}
		for _, span := range p.elfImage.Pages {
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
				if int((va>>21)&511) != l2IdxUser0 {
					return 0, initDescs, fmt.Errorf("smp: appcore ELF page %#x overflows 2MiB user window", va)
				}
				t.l3User0[l3Idx] = makeL3Desc(uint64(p.elfPA)+span.Offset+off, attrs)
			}
		}
	}
	t.l2Zero[l2IdxUser0] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3User0)))

	// Guarded 64 KiB EL0t stack.
	stackPA := uint64(appSlotStackPtr(p.sid))
	for off := uint64(0); off < appStackBytes; off += appPageBytes {
		t.l3Stack[int(off/appPageBytes)] = makeL3Desc(stackPA+off, descAPRW0|descPXN|descUXN|descSHIn|descAttr1)
	}
	t.l2Zero[l2IdxStack] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Stack)))

	// scratch_mem (up to 8 MiB, Normal-WB ISH RW+EL0).
	if p.scratchBytes > 0 {
		if err := mapRegionL3(&t.l2Zero, t.l3Scratch[:], l2IdxScratch, uint64(p.scratchPA), p.scratchBytes,
			descAPRW0|descPXN|descUXN|descSHIn|descAttr1); err != nil {
			return 0, initDescs, err
		}
	}

	// shared_mem (at least 1 page for MediaRing at offset 0).
	mapShared := p.sharedBytes
	if mapShared < appPageBytes {
		mapShared = appPageBytes
	}
	if err := mapRegionL3(&t.l2Zero, t.l3Shared[:], l2IdxShared, uint64(p.sharedPA), mapShared,
		descAPRW0|descPXN|descUXN|descSHIn|descAttr1); err != nil {
		return 0, initDescs, err
	}

	// Optional Tier A core-64k MMIO isolation (only 0x2002_0000..0x2002_FFFF EL0-accessible).
	if p.mapMMIOCore {
		for idx := 0; idx < 512; idx++ {
			pa := uint64(0x2000_0000) + uint64(idx)*appPageBytes
			attrs := descAPRW1 | descPXN | descUXN | descSHOut | descAttr0
			if pa >= appVAMMIOCore && pa < appVAMMIOCore+0x10000 {
				attrs = descAPRW0 | descPXN | descUXN | descSHOut | descAttr0
			}
			t.l3MMIO[idx] = makeL3Desc(pa, attrs)
		}
		t.l2Zero[l2IdxMMIO] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3MMIO)))
	}

	// Optional Tier A hps_window_slice (Normal-NC RW+EL0 at 0x3400_0000, up to 32 MiB).
	if p.hpsSliceBytes > 0 {
		if p.hpsSliceBytes > appMaxHPSWinSlice {
			return 0, initDescs, fmt.Errorf("smp: hps_window_slice %d exceeds 32MiB slot mapping", p.hpsSliceBytes)
		}
		if err := mapRegionL3(&t.l2Zero, t.l3HPSWin[:], l2IdxHPSWin, de25HPSWindowPhysBase+p.hpsSliceOffset, p.hpsSliceBytes,
			descAPRW0|descPXN|descUXN|descSHOut|descAttr2); err != nil {
			return 0, initDescs, err
		}
	}

	// Phase 3 opt-in dual-alias strict-W^X dynarec arena (jit_rw always; jit_rx ONLY on jit_exec_slots).
	if p.jitBytes > 0 {
		if err := mapRegionL3(&t.l2Zero, t.l3JITRW[:], l2IdxJITRW, uint64(p.jitPA), p.jitBytes,
			descAPRW0|descPXN|descUXN|descSHIn|descAttr1); err != nil {
			return 0, initDescs, err
		}
		if p.allowJITExec {
			if err := mapRegionL3(&t.l2Zero, t.l3JITRX[:], l2IdxJITRX, uint64(p.jitPA), p.jitBytes,
				descAPRO0|descPXN|descSHIn|descAttr1); err != nil {
				return 0, initDescs, err
			}
		}
	}

	// Phase 4 Tier B coherent arena (256 KiB..2 MiB Normal-WB ISH RW+EL0 UXN=1 PXN=1).
	if p.coherentBytes > 0 {
		if p.coherentBytes < appMinCoherentArena || p.coherentBytes > appMaxCoherentArena ||
			(p.coherentBytes&(p.coherentBytes-1)) != 0 {
			return 0, initDescs, fmt.Errorf("smp: invalid coherent_bytes %d", p.coherentBytes)
		}
		if err := mapRegionL3(&t.l2Zero, t.l3Coherent[:], l2IdxCoherent, uint64(p.coherentPA), p.coherentBytes,
			descAPRW0|descPXN|descUXN|descSHIn|descAttr1); err != nil {
			return 0, initDescs, err
		}
	}

	// Phase 3 custom perf1 presenter scanout + staging + read-only capture slots.
	if p.isPresenter {
		for s := 0; s < 2; s++ {
			if p.hwScanoutSlots[s] == 0 {
				continue
			}
			slotPA := uint64(p.hwScanoutSlots[s])
			attr := core0CacheAttr(p.core0TTBR0, slotPA)
			for off := uint64(0); off < 4<<20; off += appPageBytes {
				tbl := s*2 + int(off>>21)
				idx := int((off >> 12) & 511)
				t.l3Scanout[tbl][idx] = makeL3Desc(slotPA+off, descAPRW0|descPXN|descUXN|attr)
			}
		}
		stagingBase := uint64(uintptr(unsafe.Pointer(&appPresenterStagingSlice()[0])))
		stagingAttr := core0CacheAttr(p.core0TTBR0, stagingBase)
		for off := uint64(0); off < appPresenterStagingBytes; off += appPageBytes {
			tbl := int(off >> 21)
			idx := int((off >> 12) & 511)
			t.l3Staging[tbl][idx] = makeL3Desc(stagingBase+off, descAPRW0|descPXN|descUXN|stagingAttr)
		}
		initDescs = computePresenterL2Descs(t, p.initialBackSlot, p.overlayActive)
		for i := 0; i < 4; i++ {
			t.l2Zero[l2IdxScanout0+i] = initDescs[i]
		}
		for c := 0; c < 3; c++ {
			if p.captureSlots[c] == 0 {
				continue
			}
			capPA := uint64(p.captureSlots[c])
			attr := core0CacheAttr(p.core0TTBR0, capPA)
			for off := uint64(0); off < appCaptureSlotBytes; off += appPageBytes {
				idx := int((off >> 12) & 511)
				t.l3Capture[c][idx] = makeL3Desc(capPA+off, descAPRO0|descPXN|descUXN|attr)
			}
			t.l2Zero[l2IdxCapture0+c] = makeTableDesc(uintptr(unsafe.Pointer(&t.l3Capture[c])))
		}
	}

	cleanCacheRange(uintptr(unsafe.Pointer(t)), unsafe.Sizeof(*t))
	return uint64(uintptr(unsafe.Pointer(&t.l1))), initDescs, nil
}

func clearSlotJITMappings(sid SlotID) {
	t := appSlotTablePtr(sid)
	for i := 0; i < 8; i++ {
		t.l2Zero[l2IdxJITRW+i] = 0
		t.l2Zero[l2IdxJITRX+i] = 0
	}
	cleanCacheRange(uintptr(unsafe.Pointer(&t.l2Zero[l2IdxJITRW])), 16*8)
}

func clearSlotPresenterMappings(sid SlotID) {
	t := appSlotTablePtr(sid)
	for i := 0; i < 7; i++ {
		t.l2Zero[l2IdxScanout0+i] = 0
	}
	cleanCacheRange(uintptr(unsafe.Pointer(&t.l2Zero[l2IdxScanout0])), 7*8)
}

func clearSlotCoherentMappings(sid SlotID) {
	t := appSlotTablePtr(sid)
	t.l2Zero[l2IdxCoherent] = 0
	clear(t.l3Coherent[0][:])
	cleanCacheRange(uintptr(unsafe.Pointer(&t.l2Zero[l2IdxCoherent])), 8)
	cleanCacheRange(uintptr(unsafe.Pointer(&t.l3Coherent[0])), unsafe.Sizeof(t.l3Coherent[0]))
}

type ctxPageParams struct {
	sid            SlotID
	cntfrq         uint64
	scratchBytes   uint64
	sharedBytes    uint64
	hpsBytes       uint64
	jitBytes       uint64
	allowJITExec   bool
	coherentBytes  uint64
	mapMMIOCore    bool
	isPresenter    bool
	capturePresent [3]bool
	hasBeaconAlias bool
	beaconOffset   uint64
}

func populateCtxPage(cp ctxPageParams) {
	p := appCtxPagePtr(cp.sid)
	clear(p[:])
	// Exact offsets matching fes_routine_ctx_t in fes_appcore.h:
	//   0x00 abi_version (u32), 0x04 slot_id (u32)
	//   0x08 stop_req*, 0x10 cntfrq_hz
	//   0x18 scratch_mem, 0x20 scratch_bytes
	//   0x28 shared_mem,  0x30 shared_bytes
	//   0x38 hps_window_mem, 0x40 hps_window_bytes
	//   0x58 jit_rw, 0x60 jit_rx, 0x68 jit_bytes
	//   0x70 mmio_core, 0x78 mmio_core_bytes
	//   0x90 scanout_slots[2], 0xa0 capture_slots[3], 0xb8 raster_beacon
	//   0xc0 host*
	binary.LittleEndian.PutUint32(p[0x00:0x04], appcore.ABIVersion)
	binary.LittleEndian.PutUint32(p[0x04:0x08], uint32(cp.sid))
	binary.LittleEndian.PutUint64(p[0x08:0x10], appVAStopReq)
	binary.LittleEndian.PutUint64(p[0x10:0x18], cp.cntfrq)
	if cp.scratchBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x18:0x20], appVAScratchBase)
		binary.LittleEndian.PutUint64(p[0x20:0x28], cp.scratchBytes)
	}
	if cp.sharedBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x28:0x30], appVASharedBase)
		binary.LittleEndian.PutUint64(p[0x30:0x38], cp.sharedBytes)
	}
	if cp.hpsBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x38:0x40], appVAHPSWindow)
		binary.LittleEndian.PutUint64(p[0x40:0x48], cp.hpsBytes)
	}
	if cp.coherentBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x48:0x50], appVACoherent)
		binary.LittleEndian.PutUint64(p[0x50:0x58], cp.coherentBytes)
	}
	if cp.jitBytes > 0 {
		binary.LittleEndian.PutUint64(p[0x58:0x60], appVAJITRW)
		if cp.allowJITExec {
			binary.LittleEndian.PutUint64(p[0x60:0x68], appVAJITRX)
		}
		binary.LittleEndian.PutUint64(p[0x68:0x70], cp.jitBytes)
	}
	if cp.mapMMIOCore {
		binary.LittleEndian.PutUint64(p[0x70:0x78], appVAMMIOCore)
		binary.LittleEndian.PutUint64(p[0x78:0x80], 0x10000)
	}
	if cp.isPresenter {
		binary.LittleEndian.PutUint64(p[0x90:0x98], appVAScanout0)
		binary.LittleEndian.PutUint64(p[0x98:0xa0], appVAScanout1)
		for c := 0; c < 3; c++ {
			if cp.capturePresent[c] {
				binary.LittleEndian.PutUint64(p[0xa0+c*8:0xa8+c*8], appVACapture0+uint64(c)*appCaptureSlotBytes)
			}
		}
		if cp.capturePresent[0] {
			binary.LittleEndian.PutUint64(p[0xb8:0xc0], appVACapture0+appCaptureBeaconOffset)
		} else if cp.hasBeaconAlias {
			binary.LittleEndian.PutUint64(p[0xb8:0xc0], appVARasterAlias+cp.beaconOffset)
		}
	}
	binary.LittleEndian.PutUint64(p[0xc0:0xc8], appTrampHostAPI)
	cleanCacheRange(uintptr(unsafe.Pointer(&p[0])), appPageBytes)
}

func readTTBR0() uint64
func syncICacheRange(addr, size uintptr)
func flushICacheAllIS()
func tlbiVMALLE1IS()
func appSlotVectorsAddr() uintptr
func appCallEL0Entry() uintptr
