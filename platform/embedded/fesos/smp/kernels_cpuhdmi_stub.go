//go:build !(tamago && arm64)

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

func cpuHdmiOverlayConvertEntry() uintptr     { return 0x43505501 }
func cpuHdmiCompositeBandEntry() uintptr      { return 0x43505502 }
func cpuHdmiCompositeFullFrameEntry() uintptr { return 0x43505504 }
func cpuHdmiCopyEntry() uintptr               { return 0x43505505 }
func cpuHdmiScaleBandEntry() uintptr          { return 0x43505503 }
