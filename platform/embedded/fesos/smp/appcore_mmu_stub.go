//go:build !(tamago && arm64)

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"fmt"
	"unsafe"

	"github.com/fes-system/fes/sources/software/appcore"
)

const (
	appVATrampoline          uint64 = 0x3000_0000
	appVACtx                 uint64 = 0x3001_0000
	appVAStopReq             uint64 = 0x3001_1000
	appVAELFBase             uint64 = 0x3002_0000
	appVAStackTop            uint64 = 0x3101_0000
	appVAJITRW               uint64 = 0x3600_0000
	appVAJITRX               uint64 = 0x3700_0000
	appVAScanout0            uint64 = 0x3800_0000
	appVAScanout1            uint64 = 0x3840_0000
	appVACoherent            uint64 = 0x3900_0000
	appTrampRet              uint64 = appVATrampoline
	appMaxScratchArena              = 8 << 20
	appMaxSharedArena               = 4 << 20
	appMaxJITArena                  = 16 << 20
	appMinCoherentArena             = 256 << 10
	appMaxCoherentArena             = 2 << 20
	appArenaPoolBytes               = 32 << 20
	appPresenterStagingBytes        = 4 << 20
	appCaptureSlotBytes             = 2 << 20
	appPageBytes                    = 4096
)

type appSlotTables struct {
	l2Zero [512]uint64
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

var (
	hostSharedArena      [appMaxSharedArena]byte
	hostArenaPool        [1 << 20]byte
	hostCoherentPool     [appMaxCoherentArena]byte
	hostPresenterStaging [appPresenterStagingBytes]byte
	hostViewPage         [appPageBytes]byte
	hostStopWords        [SlotCount]uint32
	hostSlotTables       [SlotCount]appSlotTables
	appLogRing           AppLogRing
	appActiveSharedSlice []byte
)

func appSharedArenaSlice() []byte {
	if len(appActiveSharedSlice) > 0 {
		return appActiveSharedSlice
	}
	return hostSharedArena[:]
}
func appArenaPoolSlice() []byte        { return hostArenaPool[:] }
func CoherentArenaBacking(span uint64) ([]byte, uintptr, error) {
	if span < appMinCoherentArena || span > appMaxCoherentArena || (span&(span-1)) != 0 {
		return nil, 0, fmt.Errorf("smp: invalid coherent_bytes %d (must be power-of-two in 256KiB..2MiB)", span)
	}
	sl := hostCoherentPool[:span]
	return sl, uintptr(unsafe.Pointer(&sl[0])), nil
}
func appPresenterStagingSlice() []byte { return hostPresenterStaging[:] }
func appELFArenaSlice() []byte         { return nil }
func appSlotTablePtr(sid SlotID) *appSlotTables {
	return &hostSlotTables[sid]
}
func appViewportPagePtr() *[appPageBytes]byte { return &hostViewPage }
func appStopPagePtr(sid SlotID) *[appPageBytes]byte {
	return (*[appPageBytes]byte)(unsafe.Pointer(&hostStopWords[sid]))
}
func writeTrampoline() {}
func computePresenterL2Descs(_ *appSlotTables, _ uint8, _ bool) [4]uint64 {
	return [4]uint64{}
}
func applyPresenterL2Descs(_ SlotID, _ [4]uint64) {}
func buildSlotPageTables(_ slotMappingParams) (uint64, [4]uint64, error) {
	return 0, [4]uint64{}, nil
}
func clearSlotJITMappings(_ SlotID)       {}
func clearSlotCoherentMappings(_ SlotID)  {}
func clearSlotPresenterMappings(_ SlotID) {}
func populateCtxPage(_ ctxPageParams)     {}
func readTTBR0() uint64                   { return 0 }
func syncICacheRange(_, _ uintptr)        {}
func cleanCacheRange(_, _ uintptr)        {}
func flushICacheAllIS()                   {}
func secondaryVectorsAddr() uintptr       { return 0 }
