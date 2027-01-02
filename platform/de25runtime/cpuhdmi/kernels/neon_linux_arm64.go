// SPDX-License-Identifier: GPL-3.0-or-later
package kernels

//go:noescape
func ScaleBand(arg *CpuHdmiScaleBandArgs) uint64

//go:noescape
func CompositeBand(arg *CpuHdmiCompositeBandArgs) uint64

//go:noescape
func Copy(arg *CpuHdmiCopyArgs) uint64

//go:noescape
func CompositeFullFrame(arg *CpuHdmiCompositeFullFrameArgs) uint64

//go:noescape
func OverlayConvert(arg *CpuHdmiOverlayConvertArgs) uint64
