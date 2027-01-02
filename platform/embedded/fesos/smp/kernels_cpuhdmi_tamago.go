//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import "github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"

func cpuHdmiOverlayConvertEntry() uintptr     { return kernels.CpuHdmiOverlayConvertEntry() }
func cpuHdmiCompositeBandEntry() uintptr      { return kernels.CpuHdmiCompositeBandEntry() }
func cpuHdmiCompositeFullFrameEntry() uintptr { return kernels.CpuHdmiCompositeFullFrameEntry() }
func cpuHdmiCopyEntry() uintptr               { return kernels.CpuHdmiCopyEntry() }
func cpuHdmiScaleBandEntry() uintptr          { return kernels.CpuHdmiScaleBandEntry() }

func copyWordsEntry() uintptr { return kernels.CopyWordsEntry() }
