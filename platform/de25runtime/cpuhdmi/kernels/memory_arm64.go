//go:build (tamago || linux) && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package kernels

import "unsafe"

// RegisterCpuHdmiHostBuffer is a no-op on ARM64 targets with flat buffers.
func RegisterCpuHdmiHostBuffer(unsafe.Pointer, uintptr) {}

// UnregisterCpuHdmiHostBuffer is a no-op on ARM64 targets with flat buffers.
func UnregisterCpuHdmiHostBuffer(unsafe.Pointer) {}

func registerCpuHdmiHostValue(unsafe.Pointer, uintptr) {}

func resolveHostPtr(addr uint64) unsafe.Pointer {
	if addr == 0 {
		return nil
	}
	return unsafe.Add(nil, uintptr(addr))
}

// ResolveCpuHdmiPointer converts a flat uint64 physical address into an
// unsafe.Pointer on ARM64 targets with flat buffers.
func ResolveCpuHdmiPointer(addr uint64) unsafe.Pointer {
	return resolveHostPtr(addr)
}
