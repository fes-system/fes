// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"errors"
	"fmt"
	"time"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

// IsInvalidState reports whether err is a clean protocol InvalidState rejection
// from the core mailbox without transport corruption.
func IsInvalidState(err error) bool {
	var rej *gpRejectionError
	return errors.As(err, &rej) && rej.code == uint16(g.FesComputerErrorInvalidState)
}

// DiskInfo describes the live state of unit 0 (ATA) or units 1..2 (PC floppy).
type DiskInfo struct {
	Minimum      uint32
	Maximum      uint32
	ChunkSectors uint16
	State        uint16
	Flags        uint16
	Epoch        uint16
}

func (o *operation) readDiskInfo(unit uint8) (DiskInfo, error) {
	var words [8]uint16
	base := uint32(unit) * g.FesComputerDiskInfoStride
	for f := uint32(0); f < uint32(len(words)); f++ {
		v, err := o.exchange(g.FesComputerOpcodeDiskInfo, base+f, 0)
		if err != nil {
			return DiskInfo{}, err
		}
		words[f] = v
	}
	return DiskInfo{
		Minimum:      uint32(words[g.FesComputerDiskInfoMinLoField]) | uint32(words[g.FesComputerDiskInfoMinHiField])<<16,
		Maximum:      uint32(words[g.FesComputerDiskInfoMaxLoField]) | uint32(words[g.FesComputerDiskInfoMaxHiField])<<16,
		ChunkSectors: words[g.FesComputerDiskInfoChunkSectorsField],
		State:        words[g.FesComputerDiskInfoStateField],
		Flags:        words[g.FesComputerDiskInfoFlagsField],
		Epoch:        words[g.FesComputerDiskInfoEpochField],
	}, nil
}

// ReadAtaDiskInfo reads DiskInfo for unit 0 (fes.media.ata-disk).
func (c *Computer) ReadAtaDiskInfo(ctx context.Context) (info DiskInfo, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtaDisk == 0 {
		return DiskInfo{}, ErrArgument
	}
	o, err := c.begin(ctx, "ata-disk-info")
	if err != nil {
		return DiskInfo{}, err
	}
	defer func() { o.finish(err) }()
	return o.readDiskInfo(uint8(g.FesComputerAtaDiskUnit))
}

// AtaDiskControl sends a DiskControl command to unit 0.
func (c *Computer) AtaDiskControl(ctx context.Context, argument uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtaDisk == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "ata-disk-control")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesComputerOpcodeDiskControl, g.FesComputerAtaDiskUnit, argument)
}

// CommitAtaDisk writes the 8 DiskCommit words, issues Commit, and polls until
// the core reports Ready (returning an error on CRC failure or timeout).
func (c *Computer) CommitAtaDisk(ctx context.Context, sectors uint32, cylinders, heads, sectorsPerTrack uint16, crc uint32, flags uint16, deadline time.Time) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtaDisk == 0 || sectors == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "commit-ata-disk")
	if err != nil {
		return err
	}
	if !deadline.IsZero() {
		o.timeout = deadline.Sub(o.start)
		if o.timeout <= 0 {
			o.finish(nil)
			return ErrLimit
		}
	}
	defer func() { o.finish(err) }()
	words := [8]uint16{
		uint16(sectors), uint16(sectors >> 16),
		cylinders, heads, sectorsPerTrack,
		uint16(crc), uint16(crc >> 16), flags,
	}
	for idx, w := range words {
		if err := o.mutate(g.FesComputerOpcodeDiskCommit, uint32(idx), w); err != nil {
			return err
		}
	}
	if err := o.mutate(g.FesComputerOpcodeDiskControl, g.FesComputerAtaDiskUnit, uint16(g.FesComputerDiskControlCommit)); err != nil {
		return err
	}
	for {
		state, err := o.exchange(g.FesComputerOpcodeDiskInfo, g.FesComputerDiskInfoStateField, 0)
		if err != nil {
			return err
		}
		if uint32(state) == g.FesComputerMediaStateReady {
			return nil
		}
		if uint32(state) != g.FesComputerDiskStateVerifying {
			f, err := o.exchange(g.FesComputerOpcodeDiskInfo, g.FesComputerDiskInfoFlagsField, 0)
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: ATA disk commit ended with state=%d flags=%#x", ErrProtocol, state, f)
		}
		c.limits.Yield()
		if err := o.check(); err != nil {
			return err
		}
	}
}

// ReadAtaDirty reads the 128-word dirty chunk bitmap for fes.media.ata-disk.
func (c *Computer) ReadAtaDirty(ctx context.Context) (chunks []uint32, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtaDisk == 0 {
		return nil, ErrArgument
	}
	o, err := c.begin(ctx, "read-ata-dirty")
	if err != nil {
		return nil, err
	}
	defer func() { o.finish(err) }()
	for word := uint32(0); word < g.FesComputerAtaDiskDirtyWordCount; word++ {
		bits, err := o.exchange(g.FesComputerOpcodeDiskDirty, word, 0)
		if err != nil {
			return nil, err
		}
		for bit := uint32(0); bit < g.FesComputerAtaDiskDirtyChunksPerWord; bit++ {
			if bits&(1<<bit) != 0 {
				chunks = append(chunks, word*g.FesComputerAtaDiskDirtyChunksPerWord+bit)
			}
		}
	}
	return chunks, nil
}

// FloppyControl sends a DiskControl command to PC floppy unit 1 (A:) or 2 (B:).
func (c *Computer) FloppyControl(ctx context.Context, unit uint8, argument uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaPcFloppy == 0 ||
		(uint32(unit) != g.FesComputerPcFloppyUnitA && uint32(unit) != g.FesComputerPcFloppyUnitB) {
		return ErrArgument
	}
	o, err := c.begin(ctx, "pc-floppy-control")
	if err != nil {
		return err
	}
	err = o.mutate(g.FesComputerOpcodeDiskControl, uint32(unit), argument)
	if IsInvalidState(err) {
		// Clean protocol InvalidState leaves the handshake settled; keep transport live for recovery probes.
		o.finish(nil)
		return err
	}
	o.finish(err)
	return err
}

// ReadFloppyFlags reads DiskInfo field 6 (flags) for PC floppy unit 1 or 2.
func (c *Computer) ReadFloppyFlags(ctx context.Context, unit uint8) (flags uint16, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaPcFloppy == 0 ||
		(uint32(unit) != g.FesComputerPcFloppyUnitA && uint32(unit) != g.FesComputerPcFloppyUnitB) {
		return 0, ErrArgument
	}
	o, err := c.begin(ctx, "pc-floppy-flags")
	if err != nil {
		return 0, err
	}
	defer func() { o.finish(err) }()
	return o.exchange(g.FesComputerOpcodeDiskInfo, uint32(unit)*g.FesComputerDiskInfoStride+g.FesComputerDiskInfoFlagsField, 0)
}

// AtapiCdControl sends a DiskControl command to unit 3 (fes.media.atapi-cd).
func (c *Computer) AtapiCdControl(ctx context.Context, argument uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtapiCd == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "atapi-cd-control")
	if err != nil {
		return err
	}
	err = o.mutate(g.FesComputerOpcodeDiskControl, g.FesComputerAtapiCdUnit, argument)
	if IsInvalidState(err) {
		o.finish(nil)
		return err
	}
	o.finish(err)
	return err
}

// ReadAtapiCdInfo reads DiskInfo for unit 3 (fes.media.atapi-cd).
func (c *Computer) ReadAtapiCdInfo(ctx context.Context) (info DiskInfo, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtapiCd == 0 {
		return DiskInfo{}, ErrArgument
	}
	o, err := c.begin(ctx, "atapi-cd-info")
	if err != nil {
		return DiskInfo{}, err
	}
	defer func() { o.finish(err) }()
	return o.readDiskInfo(uint8(g.FesComputerAtapiCdUnit))
}

// CommitFloppy writes the 8 DiskCommit words for unit 1/2, issues Commit, and polls until Ready.
func (c *Computer) CommitFloppy(ctx context.Context, unit uint8, sectors uint32, cylinders, heads, sectorsPerTrack uint16, crc uint32, writeProtected bool, deadline time.Time) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaPcFloppy == 0 ||
		(uint32(unit) != g.FesComputerPcFloppyUnitA && uint32(unit) != g.FesComputerPcFloppyUnitB) || sectors == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "commit-pc-floppy")
	if err != nil {
		return err
	}
	if !deadline.IsZero() {
		o.timeout = deadline.Sub(o.start)
		if o.timeout <= 0 {
			o.finish(nil)
			return ErrLimit
		}
	}
	defer func() { o.finish(err) }()
	var flags uint16
	if writeProtected {
		flags = uint16(g.FesComputerDiskCommitWriteProtectMask)
	}
	words := [8]uint16{
		uint16(sectors), uint16(sectors >> 16),
		cylinders, heads, sectorsPerTrack,
		uint16(crc), uint16(crc >> 16), flags,
	}
	baseCommit := uint32(unit) * g.FesComputerDiskCommitWordCount
	for idx, w := range words {
		if err := o.mutate(g.FesComputerOpcodeDiskCommit, baseCommit+uint32(idx), w); err != nil {
			return err
		}
	}
	if err := o.mutate(g.FesComputerOpcodeDiskControl, uint32(unit), uint16(g.FesComputerDiskControlCommit)); err != nil {
		return err
	}
	stateIdx := uint32(unit)*g.FesComputerDiskInfoStride + g.FesComputerDiskInfoStateField
	flagsIdx := uint32(unit)*g.FesComputerDiskInfoStride + g.FesComputerDiskInfoFlagsField
	for {
		state, err := o.exchange(g.FesComputerOpcodeDiskInfo, stateIdx, 0)
		if err != nil {
			return err
		}
		if uint32(state) == g.FesComputerMediaStateReady {
			return nil
		}
		if uint32(state) != g.FesComputerDiskStateVerifying {
			f, err := o.exchange(g.FesComputerOpcodeDiskInfo, flagsIdx, 0)
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: PC floppy commit unit %d ended with state=%d flags=%#x", ErrProtocol, unit, state, f)
		}
		c.limits.Yield()
		if err := o.check(); err != nil {
			return err
		}
	}
}
