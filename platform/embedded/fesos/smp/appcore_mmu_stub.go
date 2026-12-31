//go:build !(tamago && arm64)

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"unsafe"

	"github.com/fes-system/fes/sources/software/appcore"
)

const (
	appVATrampoline  uint64 = 0x3000_0000
	appVACtx         uint64 = 0x3001_0000
	appVAStopReq     uint64 = 0x3001_1000
	appVAELFBase     uint64 = 0x3002_0000
	appVAStackTop    uint64 = 0x3101_0000
	appTrampRet      uint64 = appVATrampoline
	appMaxSharedArena        = 1 << 20
	appPageBytes             = 4096
)

var (
	hostSharedArena [appMaxSharedArena]byte
	hostStopWords   [SlotCount]uint32
	appLogRing      AppLogRing
)

func appSharedArenaSlice() []byte { return hostSharedArena[:] }
func appELFArenaSlice() []byte    { return nil }
func appStopPagePtr(sid SlotID) *[appPageBytes]byte {
	return (*[appPageBytes]byte)(unsafe.Pointer(&hostStopWords[sid]))
}
func writeTrampoline() {}
func buildSlotPageTables(_ SlotID, _ uint64, _ *appcore.RelocatedImage, _ uintptr, _, _ uint64, _ bool, _, _ uint64) (uint64, error) {
	return 0, nil
}
func populateCtxPage(_ SlotID, _, _, _, _ uint64, _ bool) {}
func readTTBR0() uint64                                   { return 0 }
func syncICacheRange(_, _ uintptr)                        {}
func secondaryVectorsAddr() uintptr                       { return 0 }
