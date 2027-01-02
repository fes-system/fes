//go:build (tamago || linux) && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package kernels

func CpuHdmiOverlayConvertEntry() uintptr
func CpuHdmiCompositeBandEntry() uintptr
func CpuHdmiCompositeFullFrameEntry() uintptr
func CpuHdmiCopyEntry() uintptr
func CpuHdmiScaleBandEntry() uintptr

func CopyWordsEntry() uintptr
