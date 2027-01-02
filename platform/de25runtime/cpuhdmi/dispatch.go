// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import "github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"

// Executor completes each batch before returning. A second band is optional.
type Executor interface {
	ScaleCpuHdmiBands(*kernels.CpuHdmiScaleBandArgs, *kernels.CpuHdmiScaleBandArgs) error
	CopyCpuHdmiBands(*kernels.CpuHdmiCopyArgs, *kernels.CpuHdmiCopyArgs) error
	CompositeOverlayBand(*kernels.CpuHdmiCompositeBandArgs) error
	CompositeFullFrameBands(*kernels.CpuHdmiCompositeFullFrameArgs, *kernels.CpuHdmiCompositeFullFrameArgs) error
}

type Pool interface {
	Executor
	CortexA76Workers() []int
}

type SlotSession interface {
	Executor
	HasHDMIScanout() bool
	HasHDMIHelper() bool
}
