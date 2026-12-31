// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package mmio

import (
	"fmt"
	"sync"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
)

var (
	_ computer.IO    = (*ComputerIO)(nil)
	_ hpswindow.IO   = (*HPSWindowIO)(nil)
	_ mistershell.IO = (*RegionIO)(nil)
)

// ComputerIO binds a Mapper to the DE25 fes.computer mailbox register window
// and implements computer.IO.
type ComputerIO struct {
	mapper *Mapper
	base   uint64
}

// NewComputerIO returns a bounded adapter for the DE25 computer peripheral.
func NewComputerIO(mapper *Mapper) *ComputerIO {
	return &ComputerIO{
		mapper: mapper,
		base:   DE25LWH2FBase + uint64(generated.FesDe25ComputerPeripheralOffset),
	}
}

// Read32 reads a mailbox register at offset <= FesDe25ComputerFetchAddressOffset.
func (c *ComputerIO) Read32(offset uint32) (uint32, error) {
	if offset&3 != 0 || offset > generated.FesDe25ComputerFetchAddressOffset {
		return 0, fmt.Errorf("%w: computer read %#x", ErrOutOfBounds, offset)
	}
	return c.mapper.Read32(c.base + uint64(offset))
}

// Write32 writes the command mailbox register (FesDe25ComputerGpoOffset only).
func (c *ComputerIO) Write32(offset uint32, value uint32) error {
	if offset != generated.FesDe25ComputerGpoOffset {
		return fmt.Errorf("%w: computer write %#x", ErrOutOfBounds, offset)
	}
	return c.mapper.Write32(c.base+uint64(offset), value)
}

// RegionIO provides bounded resource-relative 32-bit MMIO access with optional allowlists.
type RegionIO struct {
	mapper     *Mapper
	base       uint64
	span       uint32
	allowRead  func(offset uint32) bool
	allowWrite func(offset, value uint32) bool
}

// NewRegionIO returns a bounded read/write adapter over [base, base+span).
func NewRegionIO(mapper *Mapper, base uint64, span uint32) *RegionIO {
	return &RegionIO{
		mapper: mapper,
		base:   base,
		span:   span,
	}
}

// NewModel3LoaderIO returns a bounded adapter for the Model 3 loader bridge.
func NewModel3LoaderIO(mapper *Mapper) *RegionIO {
	return NewRegionIO(
		mapper,
		DE25LWH2FBase+uint64(generated.FesDe25Model3LoaderPeripheralOffset),
		generated.FesDe25Model3LoaderSpan,
	)
}

// NewNDSLoaderIO returns a bounded adapter for the Nintendo DS loader bridge.
func NewNDSLoaderIO(mapper *Mapper) *RegionIO {
	return NewRegionIO(
		mapper,
		DE25LWH2FBase+uint64(generated.FesDe25NdsLoaderPeripheralOffset),
		generated.FesDe25NdsLoaderSpan,
	)
}

// NewMisterShellIO returns a bounded adapter for the DE25 fes.mister-shell
// peripheral aperture (0x00..0x3c), implementing mistershell.IO.
func NewMisterShellIO(mapper *Mapper) *RegionIO {
	return NewRegionIO(
		mapper,
		DE25LWH2FBase+uint64(generated.FesMisterShellPeripheralOffset),
		generated.FesMisterShellSpan,
	)
}

// NewPRBridgeIO returns the allowlisted adapter matching native/linux/de25_pr_bridge_mmio.hpp.
func NewPRBridgeIO(mapper *Mapper) *RegionIO {
	return &RegionIO{
		mapper: mapper,
		base:   DE25LWH2FBase + uint64(generated.FesDe25ComputerPeripheralOffset),
		span:   0x30,
		allowRead: func(offset uint32) bool {
			return offset <= 0x1c || offset == 0x28 || offset == 0x2c
		},
		allowWrite: func(offset, value uint32) bool {
			return offset == 0x00 ||
				(offset == 0x08 && value == 0x01) ||
				offset == 0x0c ||
				(offset == 0x28 && value == 0x01)
		},
	}
}

// NewPRControlIO returns the allowlisted adapter matching native/linux/de25_pr_mmio.hpp.
func NewPRControlIO(mapper *Mapper) *RegionIO {
	return &RegionIO{
		mapper: mapper,
		base:   uint64(generated.FesDe25ScanoutArchitecturalLwBase) + uint64(generated.FesDe25PrControlPeripheralOffset),
		span:   generated.FesDe25PrControlSpan,
		allowRead: func(offset uint32) bool {
			switch offset {
			case generated.FesDe25PrControlIdOffset,
				generated.FesDe25PrControlVersionOffset,
				generated.FesDe25PrControlStatusOffset,
				generated.FesDe25PrControlFaultOffset,
				generated.FesDe25PrControlCompletedSeqOffset,
				generated.FesDe25PrControlPersonaIdOffset,
				generated.FesDe25PrControlBuildId0Offset,
				generated.FesDe25PrControlBuildId1Offset,
				generated.FesDe25PrControlBuildId2Offset,
				generated.FesDe25PrControlBuildId3Offset,
				generated.FesDe25PrControlTimeoutCyclesOffset:
				return true
			default:
				return false
			}
		},
		allowWrite: func(offset, _ uint32) bool {
			return offset == generated.FesDe25PrControlArgumentOffset ||
				offset == generated.FesDe25PrControlCommandOffset
		},
	}
}

// Read32 reads an aligned 32-bit word if offset is within span and allowed.
func (r *RegionIO) Read32(offset uint32) (uint32, error) {
	if offset&3 != 0 || offset >= r.span || (r.allowRead != nil && !r.allowRead(offset)) {
		return 0, fmt.Errorf("%w: region read %#x", ErrOutOfBounds, offset)
	}
	return r.mapper.Read32(r.base + uint64(offset))
}

// Write32 writes an aligned 32-bit word if offset (and value) is within span and allowed.
func (r *RegionIO) Write32(offset, value uint32) error {
	if offset&3 != 0 || offset >= r.span || (r.allowWrite != nil && !r.allowWrite(offset, value)) {
		return fmt.Errorf("%w: region write %#x", ErrOutOfBounds, offset)
	}
	return r.mapper.Write32(r.base+uint64(offset), value)
}

// HPSWindowIO implements hpswindow.IO over a bounded Mapper region and records
// the first bus or bounds error for inspection via Err.
type HPSWindowIO struct {
	mu     sync.Mutex
	mapper *Mapper
	base   uint64
	span   uint32
	err    error
}

// NewHPSWindowIO returns an hpswindow.IO adapter over [base, base+span).
func NewHPSWindowIO(mapper *Mapper, base uint64, span uint32) *HPSWindowIO {
	return &HPSWindowIO{
		mapper: mapper,
		base:   base,
		span:   span,
	}
}

// Read32 implements hpswindow.IO.
func (h *HPSWindowIO) Read32(offset uint32) uint32 {
	if offset&3 != 0 || offset >= h.span {
		h.recordErr(fmt.Errorf("%w: hpswindow read %#x", ErrOutOfBounds, offset))
		return 0
	}
	v, err := h.mapper.Read32(h.base + uint64(offset))
	if err != nil {
		h.recordErr(err)
		return 0
	}
	return v
}

// Write32 implements hpswindow.IO.
func (h *HPSWindowIO) Write32(offset uint32, value uint32) {
	if offset&3 != 0 || offset >= h.span {
		h.recordErr(fmt.Errorf("%w: hpswindow write %#x", ErrOutOfBounds, offset))
		return
	}
	if err := h.mapper.Write32(h.base+uint64(offset), value); err != nil {
		h.recordErr(err)
	}
}

// Err returns the first sticky bus or bounds error encountered, if any.
func (h *HPSWindowIO) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

func (h *HPSWindowIO) recordErr(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err == nil {
		h.err = err
	}
}
