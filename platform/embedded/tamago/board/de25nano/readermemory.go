//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
)

var readerMemoryMu sync.Mutex
var readerMemoryAttempted bool
var readerMemoryRegion *nativefabric.Region

// ReserveReaderMemory uses only the source-derived arena excluded from the
// heap, FIT, configuration DMA and entry staging. It stays owned until reboot,
// including after a failed mapping or caller check. It supplies no Release.
func ReserveReaderMemory(source []byte) (*nativefabric.Region, error) {
	return reserveReaderMemory(source, 2<<20, 8192)
}

// ReserveMenuMemory retains both compiled 4 MiB slots through reboot. Existing
// fixed-reader profiles reject this request before any mapping or copy.
func ReserveMenuMemory(source []byte) (*nativefabric.Region, error) {
	region, err := reserveReaderMemory(source, 8<<20, 8<<20)
	if err == nil {
		region.OrderFrameStores = func() error { memoryBarrier(); return nil }
	}
	return region, err
}

func reserveReaderMemory(source []byte, arenaBytes uint64, sourceBytes int) (*nativefabric.Region, error) {
	readerMemoryMu.Lock()
	defer readerMemoryMu.Unlock()
	if readerMemoryAttempted || profileReaderMemoryBase != 0x95000000 || profileReaderMemoryArenaBytes != arenaBytes || len(source) != sourceBytes {
		return nil, errors.New("DE25: cold reader reservation unavailable")
	}
	readerMemoryAttempted = true
	if err := InitDevices(); err != nil {
		return nil, err
	}
	ranges := []arm64map.Range{{Base: profileReaderMemoryBase, Bytes: profileReaderMemoryArenaBytes, Kind: arm64map.Uncached}}
	before, err := arm64map.Verify(profileRAMStart, profileRAMSize, ranges)
	if err != nil {
		return nil, err
	}
	data := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(profileReaderMemoryBase))), len(source))
	copy(data, source)
	memoryBarrier()
	readerMemoryRegion = &nativefabric.Region{Address: profileReaderMemoryBase, Bytes: data}
	after, err := arm64map.Verify(profileRAMStart, profileRAMSize, ranges)
	if err != nil {
		return nil, err
	}
	if before != after {
		return nil, errors.New("DE25: reader mapping changed while publishing memory")
	}
	return readerMemoryRegion, nil
}

// MenuArenaBytes returns the pinned 8 MiB dual-slot scanout arena (0x95000000),
// reusing an existing standalone MENU reservation when already initialized.
func MenuArenaBytes() (uint64, []byte, error) {
	readerMemoryMu.Lock()
	defer readerMemoryMu.Unlock()
	if profileReaderMemoryBase != 0x95000000 || profileReaderMemoryArenaBytes != 8<<20 {
		return 0, nil, errors.New("DE25: menu scanout arena unavailable")
	}
	if err := InitDevices(); err != nil {
		return 0, nil, err
	}
	ranges := []arm64map.Range{{Base: profileReaderMemoryBase, Bytes: profileReaderMemoryArenaBytes, Kind: arm64map.Uncached}}
	before, err := arm64map.Verify(profileRAMStart, profileRAMSize, ranges)
	if err != nil {
		return 0, nil, err
	}
	if readerMemoryRegion != nil {
		if uint64(len(readerMemoryRegion.Bytes)) != profileReaderMemoryArenaBytes {
			return 0, nil, errors.New("DE25: existing menu arena size mismatch")
		}
		return readerMemoryRegion.Address, readerMemoryRegion.Bytes, nil
	}
	if readerMemoryAttempted {
		return 0, nil, errors.New("DE25: cold reader reservation unavailable")
	}
	readerMemoryAttempted = true
	data := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(profileReaderMemoryBase))), int(profileReaderMemoryArenaBytes))
	clear(data)
	memoryBarrier()
	readerMemoryRegion = &nativefabric.Region{
		Address:          profileReaderMemoryBase,
		Bytes:            data,
		OrderFrameStores: func() error { memoryBarrier(); return nil },
	}
	after, err := arm64map.Verify(profileRAMStart, profileRAMSize, ranges)
	if err != nil {
		return 0, nil, err
	}
	if before != after {
		return 0, nil, errors.New("DE25: reader mapping changed while publishing memory")
	}
	return readerMemoryRegion.Address, readerMemoryRegion.Bytes, nil
}
