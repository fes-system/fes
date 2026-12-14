//go:build tamago

// SPDX-License-Identifier: GPL-3.0-or-later

package qemuvirt

import (
	"fmt"
	"sync"

	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/tamago/dmaops"
	"github.com/usbarmory/tamago/dma"
)

// QEMU's interactive profile supplies 512 MiB RAM. Go owns the first 256 MiB;
// device buffers occupy a disjoint, non-executable, normal uncached range.
// These addresses describe QEMU virt only, never DE25 HPS DDR reservations.
const (
	DMABase      = 0x50000000
	DMABytes     = 64 << 20
	DMAPoolBytes = 16 << 20
	DisplayBase  = DMABase + DMABytes
	DisplayBytes = 8 << 20
)

var deviceOnce sync.Once
var displayMemory *dma.Region
var deviceError error

var dmaPoolOnce sync.Once
var sharedDMAPool *dmaops.Pool
var dmaPoolError error

// InitDevices reserves the global disk/network DMA arena exactly once, then
// returns a separate framebuffer arena. No driver may reinitialize global DMA.
func InitDevices() (*dma.Region, error) {
	deviceOnce.Do(func() {
		deviceError = normalUncached(DMABase, 128<<20)
		if deviceError != nil {
			return
		}
		deviceError = dma.Init(DMABase, DMABytes)
		if deviceError == nil {
			displayMemory, deviceError = dma.NewRegion(DisplayBase, DisplayBytes, false)
		}
	})
	return displayMemory, deviceError
}

// DMAPool returns the shared uncached dmaops.Pool carved out of QEMU's
// Normal-NonCacheable DMA arena. The slice is reserved once from tamago/dma so
// it remains disjoint from legacy VirtIO/xHCI allocations.
func DMAPool() (*dmaops.Pool, error) {
	if _, err := InitDevices(); err != nil {
		return nil, err
	}
	dmaPoolOnce.Do(func() {
		addr, buf := dma.Reserve(DMAPoolBytes, 4096)
		if len(buf) != DMAPoolBytes {
			dmaPoolError = fmt.Errorf("qemuvirt: failed to reserve %d-byte DMA pool", DMAPoolBytes)
			return
		}
		sharedDMAPool, dmaPoolError = dmaops.NewPool(uint64(addr), buf, dmaops.Uncached, dmaops.Native())
	})
	return sharedDMAPool, dmaPoolError
}

// This wrapper retains the QEMU-specific resource policy. The shared mapper
// never discovers or invents physical RAM/DMA reservations.
func normalUncached(base, size uint64) error {
	if base < 0x50000000 || size == 0 || base+size > 0x60000000 {
		return fmt.Errorf("invalid QEMU DMA mapping")
	}
	return arm64map.NormalUncached(base, size, 0x40000000, 256<<20)
}
