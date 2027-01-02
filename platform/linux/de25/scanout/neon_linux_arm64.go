// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"errors"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

// NEON runs synchronously on the calling thread. The Linux slot owner
// supplies the thread affinity. No helper CPU is reserved by this executor.
type NEON struct{}

var _ cpuhdmi.SlotSession = NEON{}

func (NEON) HasHDMIScanout() bool { return true }
func (NEON) HasHDMIHelper() bool  { return false }

func runBands[T any](run func(*T) uint64, first, second *T) error {
	if first == nil || run(first) == 0 || (second != nil && run(second) == 0) {
		return errors.New("scanout: NEON kernel rejected band")
	}
	return nil
}

func (NEON) ScaleCpuHdmiBands(a, b *kernels.CpuHdmiScaleBandArgs) error {
	return runBands(kernels.ScaleBand, a, b)
}
func (NEON) CompositeOverlayBand(a *kernels.CpuHdmiCompositeBandArgs) error {
	return runBands(kernels.CompositeBand, a, nil)
}
func (NEON) CompositeFullFrameBands(a, b *kernels.CpuHdmiCompositeFullFrameArgs) error {
	return runBands(kernels.CompositeFullFrame, a, b)
}
func (NEON) CopyCpuHdmiBands(a, b *kernels.CpuHdmiCopyArgs) error {
	return runBands(kernels.Copy, a, b)
}
