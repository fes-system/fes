//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import "unsafe"

func cpuHdmiOverlayConvertEntry() uintptr
func cpuHdmiCompositeBandEntry() uintptr
func cpuHdmiScaleBandEntry() uintptr

// RegisterCpuHdmiHostBuffer is a no-op on bare-metal TamaGo targets.
func RegisterCpuHdmiHostBuffer(unsafe.Pointer, uintptr) {}

// UnregisterCpuHdmiHostBuffer is a no-op on bare-metal TamaGo targets.
func UnregisterCpuHdmiHostBuffer(unsafe.Pointer) {}

func registerCpuHdmiHostValue(unsafe.Pointer, uintptr) {}

func resolveHostPtr(addr uint64) unsafe.Pointer {
	if addr == 0 {
		return nil
	}
	return unsafe.Add(nil, uintptr(addr))
}

// ResolveCpuHdmiPointer converts a flat uint64 physical address into an
// unsafe.Pointer on bare-metal TamaGo targets.
func ResolveCpuHdmiPointer(addr uint64) unsafe.Pointer {
	return resolveHostPtr(addr)
}
