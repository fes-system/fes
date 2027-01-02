// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
	"golang.org/x/sys/unix"
)

// NEON owns one worker thread and, on dual A76 boards, a second thread
// for the other half of a scale operation. No DMA address outlives a call.
type NEON struct {
	jobs    chan *kernels.CpuHdmiScaleBandArgs
	results chan uint64
}

var _ cpuhdmi.SlotSession = (*NEON)(nil)

func (*NEON) HasHDMIScanout() bool  { return true }
func (n *NEON) HasHDMIHelper() bool { return n.jobs != nil }

func a76(cpu int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/sys/devices/system/cpu/cpu%d/regs/identification/midr_el1", cpu))
	if err != nil {
		return false
	}
	midr, err := strconv.ParseUint(strings.TrimSpace(string(data)), 0, 64)
	return err == nil && midr>>24 == 0x41 && midr>>4&0xfff == 0xd0b
}

// Both goroutines own their OS thread until exit. Go retires the locked
// threads so affinity and scheduling policy cannot leak into other work.
func bindThread(cpu int, realtime bool) (int, bool) {
	runtime.LockOSThread()
	var mask unix.CPUSet
	if cpu < 0 {
		return -1, false
	}
	mask.Set(cpu)
	if unix.SchedSetaffinity(0, &mask) != nil {
		return -1, false
	}
	return cpu, realtime && unix.SchedSetAttr(0, &unix.SchedAttr{Policy: unix.SCHED_FIFO, Priority: 50}, 0) == nil
}

func (n *NEON) ConfigureThread(cfg cpuhdmi.Config) (int, bool, func()) {
	var allowed unix.CPUSet
	cpu, helper, last := cfg.CPU, -1, -1
	if unix.SchedGetaffinity(0, &allowed) == nil {
		for i := 63; i >= 0; i-- {
			if !allowed.IsSet(i) {
				continue
			}
			if last < 0 {
				last = i
			}
			if i == cpu || !a76(i) {
				continue
			}
			if cpu < 0 {
				cpu = i
			} else {
				helper = i
				break
			}
		}
	}
	if cpu < 0 {
		cpu = last
	}
	if helper >= 0 {
		jobs, results := make(chan *kernels.CpuHdmiScaleBandArgs), make(chan uint64)
		ready := make(chan bool)
		go func() {
			defer close(results)
			id, _ := bindThread(helper, cfg.Realtime)
			ready <- id >= 0
			if id < 0 {
				return
			}
			for args := range jobs {
				results <- kernels.ScaleBand(args)
			}
		}()
		if <-ready {
			n.jobs, n.results = jobs, results
		}
	}
	id, rt := bindThread(cpu, cfg.Realtime)
	return id, rt, func() {
		if n.jobs != nil {
			close(n.jobs)
			<-n.results
			n.jobs, n.results = nil, nil
		}
	}
}

func runBands[T any](run func(*T) uint64, first, second *T) error {
	if first == nil || run(first) == 0 || (second != nil && run(second) == 0) {
		return errors.New("scanout: NEON kernel rejected band")
	}
	return nil
}

func (n *NEON) ScaleCpuHdmiBands(a, b *kernels.CpuHdmiScaleBandArgs) error {
	if n.jobs == nil || b == nil {
		return runBands(kernels.ScaleBand, a, b)
	}
	n.jobs <- b
	err := runBands(kernels.ScaleBand, a, nil)
	if <-n.results == 0 {
		return errors.New("scanout: NEON helper rejected band")
	}
	return err
}
func (*NEON) CompositeOverlayBand(a *kernels.CpuHdmiCompositeBandArgs) error {
	return runBands(kernels.CompositeBand, a, nil)
}
func (*NEON) CompositeFullFrameBands(a, b *kernels.CpuHdmiCompositeFullFrameArgs) error {
	return runBands(kernels.CompositeFullFrame, a, b)
}
func (*NEON) CopyCpuHdmiBands(a, b *kernels.CpuHdmiCopyArgs) error {
	return runBands(kernels.Copy, a, b)
}
