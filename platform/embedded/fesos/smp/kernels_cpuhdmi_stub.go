//go:build !(tamago && arm64)

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"
)

func cpuHdmiOverlayConvertEntry() uintptr     { return 0x43505501 }
func cpuHdmiCompositeBandEntry() uintptr      { return 0x43505502 }
func cpuHdmiCompositeFullFrameEntry() uintptr { return 0x43505504 }
func cpuHdmiCopyEntry() uintptr               { return 0x43505505 }
func cpuHdmiScaleBandEntry() uintptr          { return 0x43505503 }

type cpuHdmiHostRegion struct {
	base uintptr
	end  uintptr
	ptr  unsafe.Pointer
}

var (
	hostRegionMu  sync.Mutex
	hostRegionPtr atomic.Pointer[[]cpuHdmiHostRegion]
)

// RegisterCpuHdmiHostBuffer records a Go allocation backing range so host
// scalar emulation can derive checkptr-safe interior unsafe.Pointers from flat
// uint64 addresses.
func RegisterCpuHdmiHostBuffer(ptr unsafe.Pointer, byteLen uintptr) {
	if ptr == nil || byteLen == 0 {
		return
	}
	base := uintptr(ptr)
	end := base + byteLen
	hostRegionMu.Lock()
	defer hostRegionMu.Unlock()
	var next []cpuHdmiHostRegion
	if cur := hostRegionPtr.Load(); cur != nil {
		for _, r := range *cur {
			if r.base == base && r.end >= end {
				return
			}
			// Drop stale smaller entry with the same base before re-adding.
			if r.base == base {
				continue
			}
			next = append(next, r)
		}
	}
	next = append(next, cpuHdmiHostRegion{base: base, end: end, ptr: ptr})
	hostRegionPtr.Store(&next)
}

// UnregisterCpuHdmiHostBuffer removes a previously registered host buffer.
func UnregisterCpuHdmiHostBuffer(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	base := uintptr(ptr)
	hostRegionMu.Lock()
	defer hostRegionMu.Unlock()
	cur := hostRegionPtr.Load()
	if cur == nil {
		return
	}
	next := make([]cpuHdmiHostRegion, 0, len(*cur))
	for _, r := range *cur {
		if r.base != base {
			next = append(next, r)
		}
	}
	hostRegionPtr.Store(&next)
}

func registerCpuHdmiHostValue(ptr unsafe.Pointer, byteLen uintptr) {
	RegisterCpuHdmiHostBuffer(ptr, byteLen)
}

func resolveHostPtr(addr uint64) unsafe.Pointer {
	if addr == 0 {
		return nil
	}
	target := uintptr(addr)
	if cur := hostRegionPtr.Load(); cur != nil {
		for _, r := range *cur {
			if target >= r.base && target < r.end {
				return unsafe.Add(r.ptr, target-r.base)
			}
		}
	}
	panic(fmt.Sprintf("smp: unregistered host CPU-HDMI buffer address %#x", addr))
}

// ResolveCpuHdmiPointer converts a flat uint64 address inside a registered
// CPU-HDMI buffer into a checkptr-safe unsafe.Pointer on host test builds.
func ResolveCpuHdmiPointer(addr uint64) unsafe.Pointer {
	return resolveHostPtr(addr)
}
