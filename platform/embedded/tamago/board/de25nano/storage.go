//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"fmt"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/dmaops"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"sync"
	"time"
)

type registers struct{}

func load32(addr uintptr) uint32
func store32(addr uintptr, value uint32)
func (registers) Read32(offset uint32) uint32  { return load32(0x10808000 + uintptr(offset)) }
func (registers) Write32(offset, value uint32) { store32(0x10808000+uintptr(offset), value) }
func (registers) Now() time.Time               { return time.Now() }

var storageLock sync.Mutex
var attempted bool

// Retain an unresolved lease and DMA pool even when initialization returns an error.
var storageSession *sdcontrol.Session
var ownedSDDMAPool *dmaops.Pool

// StorageOptions configures opt-in SDHCI throughput modes forwarded through
// sdcontrol. Zero values preserve the conservative 1-bit, single-sector,
// identification-clock PIO transport. UseADMA2 requires a firmware-admitted
// uncached DMA window and EL3 SMMU SD-DMA bypass support.
type StorageOptions struct {
	TransferClockHz uint32
	BusWidth4Bit    bool
	MultiBlock      bool
	UseCMD23        bool
	UseADMA2        bool
	Shared          bool
	BootOwner       uint64
}

func OpenStorage() (block.Device, error) {
	return OpenStorageWithOptions(StorageOptions{})
}

// OpenStorageWithOptions opens read-only Nano storage with explicit opt-in
// SDHCI clock, 4-bit bus width, and multi-block modes.
func OpenStorageWithOptions(opts StorageOptions) (block.Device, error) {
	return openStorage(sdhci.Identity{}, false, opts)
}

// OpenWritableStorage is used only by separately bound SD write diagnostics.
// It shares the one-attempt ownership boundary with ordinary read-only access.
func OpenWritableStorage(expected sdhci.Identity) (*sdcontrol.Session, error) {
	return OpenWritableStorageWithOptions(expected, StorageOptions{})
}

// OpenWritableStorageAtClock selects the trusted default-speed experiment.
// Card discovery/PHY preparation and the firmware stop boundary stay slow.
func OpenWritableStorageAtClock(expected sdhci.Identity, transferClockHz uint32) (*sdcontrol.Session, error) {
	return OpenWritableStorageWithOptions(expected, StorageOptions{TransferClockHz: transferClockHz})
}

// OpenWritableStorageWithOptions opens bounded writable Nano storage with
// explicit opt-in SDHCI clock, 4-bit bus width, and multi-block modes.
func OpenWritableStorageWithOptions(expected sdhci.Identity, opts StorageOptions) (*sdcontrol.Session, error) {
	if expected == (sdhci.Identity{}) {
		return nil, fmt.Errorf("de25-nano: expected writable card required")
	}
	return openStorage(expected, false, opts)
}

// OpenApplianceWritableStorageWithOptions opens bounded writable Nano storage
// using the discovered card's CID and CSD v2 capacity. Callers must still bind
// the returned session through storagepolicy.MountAppliance.
func OpenApplianceWritableStorageWithOptions(opts StorageOptions) (*sdcontrol.Session, error) {
	return openStorage(sdhci.Identity{}, true, opts)
}

func openStorage(writeCard sdhci.Identity, allowApplianceWrites bool, opts StorageOptions) (*sdcontrol.Session, error) {
	if opts.TransferClockHz != 0 && opts.TransferClockHz != 25000000 && opts.TransferClockHz != 50000000 {
		return nil, fmt.Errorf("de25-nano: unsupported SD transfer clock")
	}
	if !profileSDControlEnabled || profileSDInputClockHz == 0 {
		return nil, fmt.Errorf("de25-nano: SD is disabled by the firmware handoff")
	}
	if opts.UseADMA2 && (profileSDDMABase == 0 || profileSDDMABytes < 256<<10) {
		return nil, fmt.Errorf("de25-nano: SD ADMA2 requires an admitted uncached DMA window")
	}
	if opts.Shared && opts.BootOwner == 0 {
		return nil, fmt.Errorf("de25-nano: shared SD requires trusted boot owner")
	}
	storageLock.Lock()
	defer storageLock.Unlock()
	if attempted {
		return nil, fmt.Errorf("de25-nano: storage initialization already attempted")
	}
	attempted = true
	var err error
	var dmaPool *dmaops.Pool
	if opts.UseADMA2 {
		if ownedSDDMAPool == nil {
			ownedSDDMAPool, err = NewUncachedPool(profileSDDMABase, profileSDDMABytes)
			if err != nil {
				return nil, err
			}
		}
		dmaPool = ownedSDDMAPool
	}
	// DE25-Nano manual revB, Figure 3-28/Table 3-23: microSD CLK/CMD/DAT[3:0]
	// pass through the level translator; no socket write-protect input exists.
	// This board property does not enable writes without the expected identity or
	// an explicit AllowApplianceWrites policy.
	storageSession, err = sdcontrol.Open(FabricCPUTransport{}, registers{}, sdcontrol.Config{
		InputClockHz:         profileSDInputClockHz,
		TransferClockHz:      opts.TransferClockHz,
		BusWidth4Bit:         opts.BusWidth4Bit,
		MultiBlock:           opts.MultiBlock,
		UseCMD23:             opts.UseCMD23,
		UseADMA2:             opts.UseADMA2,
		DMAPool:              dmaPool,
		WriteCard:            writeCard,
		AllowApplianceWrites: allowApplianceWrites,
		NoSocketWriteProtect: true,
		Shared:               opts.Shared,
		BootOwner:            opts.BootOwner,
	})
	return storageSession, err
}
