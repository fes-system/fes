// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"fmt"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// MediaSnapshotStatus describes the state returned by FesComputerOpcodeMediaSnapshotInfo.
type MediaSnapshotStatus struct {
	Flags       uint16
	LayoutTag   uint16
	LayoutMajor uint16
	LayoutMinor uint16
	Size        uint32
	ChunkMax    uint16
	Epoch       uint16
}

func (s MediaSnapshotStatus) Ready() bool {
	return s.Flags&uint16(g.FesComputerMediaSnapshotReadyMask) != 0
}

func (s MediaSnapshotStatus) Dirty() bool {
	return s.Flags&uint16(g.FesComputerMediaSnapshotDirtyMask) != 0
}

func (s MediaSnapshotStatus) Frozen() bool {
	return s.Flags&uint16(g.FesComputerMediaSnapshotFrozenMask) != 0
}

func (s MediaSnapshotStatus) Busy() bool {
	return s.Flags&uint16(g.FesComputerMediaSnapshotBusyMask) != 0
}

func (o *operation) readMediaSnapshotStatus(unit uint8) (MediaSnapshotStatus, error) {
	var words [8]uint16
	base := uint32(unit) * g.FesComputerMediaSnapshotInfoStride
	for f := uint32(0); f < uint32(len(words)); f++ {
		v, err := o.exchange(g.FesComputerOpcodeMediaSnapshotInfo, base+f, 0)
		if err != nil {
			return MediaSnapshotStatus{}, err
		}
		words[f] = v
	}
	return MediaSnapshotStatus{
		Flags:       words[g.FesComputerMediaSnapshotFlagsField],
		LayoutTag:   words[g.FesComputerMediaSnapshotLayoutTagField],
		LayoutMajor: words[g.FesComputerMediaSnapshotLayoutMajorField],
		LayoutMinor: words[g.FesComputerMediaSnapshotLayoutMinorField],
		Size:        uint32(words[g.FesComputerMediaSnapshotSizeLoField]) | uint32(words[g.FesComputerMediaSnapshotSizeHiField])<<16,
		ChunkMax:    words[g.FesComputerMediaSnapshotChunkMaxField],
		Epoch:       words[g.FesComputerMediaSnapshotEpochField],
	}, nil
}

// MediaSnapshotInfo reads the writable-media snapshot state for unit.
func (c *Computer) MediaSnapshotInfo(ctx context.Context, unit uint8) (st MediaSnapshotStatus, err error) {
	if uint32(unit) >= g.FesComputerMediaUnitCount {
		return MediaSnapshotStatus{}, ErrArgument
	}
	o, err := c.begin(ctx, "media-snapshot-info")
	if err != nil {
		return MediaSnapshotStatus{}, err
	}
	defer func() { o.finish(err) }()
	return o.readMediaSnapshotStatus(unit)
}

// ResumeMedia resumes a frozen writable media snapshot on unit.
func (c *Computer) ResumeMedia(ctx context.Context, unit uint8) (err error) {
	if uint32(unit) >= g.FesComputerMediaUnitCount {
		return ErrArgument
	}
	o, err := c.begin(ctx, "media-snapshot-resume")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesComputerOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesComputerMediaSnapshotResume))
}

// MarkMediaSaved acknowledges a frozen, captured writable media snapshot as durably saved.
func (c *Computer) MarkMediaSaved(ctx context.Context, unit uint8) (err error) {
	if uint32(unit) >= g.FesComputerMediaUnitCount {
		return ErrArgument
	}
	o, err := c.begin(ctx, "media-snapshot-saved")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	return o.mutate(g.FesComputerOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesComputerMediaSnapshotSaved))
}

// CaptureWritableMedia captures a dirty writable medium (ZX81 tape, Atari ST
// floppy, or PC/XT floppy) into a newly allocated byte slice. If the unit has
// no dirty snapshot (e.g. ZX81 flags == 0 or !Dirty()), it returns (nil, false, nil)
// and leaves the unit resumed. If dirty and captured, it returns (data, true, nil)
// with the snapshot frozen awaiting MarkMediaSaved or ResumeMedia.
func (c *Computer) CaptureWritableMedia(ctx context.Context, unit uint8) (data []byte, dirty bool, err error) {
	data, dirty, _, err = c.captureWritableMedia(ctx, unit, false)
	return data, dirty, err
}

// CaptureWritableMediaFrozen behaves like CaptureWritableMedia except that when
// a snapshot exists and is clean (!dirty), the snapshot remains frozen (with
// frozen=true) so a subsequent destructive replace or eject can still block
// concurrent guest writes.
func (c *Computer) CaptureWritableMediaFrozen(ctx context.Context, unit uint8) (data []byte, dirty bool, frozen bool, err error) {
	return c.captureWritableMedia(ctx, unit, true)
}

func (c *Computer) captureWritableMedia(ctx context.Context, unit uint8, keepFrozenOnClean bool) (data []byte, dirty bool, frozen bool, err error) {
	if unit != 0 {
		return nil, false, false, ErrArgument
	}
	caps := c.identity.Capabilities
	zx81 := caps&g.FesComputerCapabilityMediaZx81TapeWrite != 0
	atari := caps&g.FesComputerCapabilityMediaAtariStFloppyWrite != 0
	pcxt := caps&g.FesComputerCapabilityMediaPcxtFloppyWrite != 0
	c64 := caps&g.FesComputerCapabilityMediaC64DiskWrite != 0
	if !zx81 && !atari && !pcxt && !c64 {
		return nil, false, false, ErrArgument
	}
	o, err := c.begin(ctx, "capture-writable-media")
	if err != nil {
		return nil, false, false, err
	}
	defer func() { o.finish(err) }()
	knownFlags := uint16(g.FesComputerMediaSnapshotReadyMask | g.FesComputerMediaSnapshotDirtyMask |
		g.FesComputerMediaSnapshotFrozenMask | g.FesComputerMediaSnapshotBusyMask)
	flags, err := o.exchange(g.FesComputerOpcodeMediaSnapshotInfo, 0, 0)
	if err != nil {
		return nil, false, false, err
	}
	if flags&^knownFlags != 0 {
		return nil, false, false, ErrProtocol
	}
	if flags == 0 {
		return nil, false, false, nil
	}
	if err := o.mutate(g.FesComputerOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesComputerMediaSnapshotFreeze)); err != nil {
		return nil, false, false, err
	}
	info, err := o.readMediaSnapshotStatus(unit)
	if err != nil {
		return nil, false, false, err
	}
	readyFrozen := uint16(g.FesComputerMediaSnapshotReadyMask | g.FesComputerMediaSnapshotFrozenMask)
	if info.Flags&^knownFlags != 0 ||
		info.Flags&(readyFrozen|uint16(g.FesComputerMediaSnapshotBusyMask)) != readyFrozen ||
		uint32(info.ChunkMax) != g.FesComputerMediaChunkMaxBytes {
		return nil, false, false, fmt.Errorf("%w: invalid frozen media snapshot flags=%#x", ErrProtocol, info.Flags)
	}
	var minBytes, maxBytes uint32
	validLayout := false
	switch {
	case zx81:
		validLayout = uint32(info.LayoutTag) == g.FesComputerZx81TapeLayoutTag &&
			uint32(info.LayoutMajor) == g.FesComputerZx81TapeLayoutMajor &&
			uint32(info.LayoutMinor) == g.FesComputerZx81TapeLayoutMinor
		minBytes, maxBytes = g.FesComputerZx81TapeMinBytes, g.FesComputerZx81TapeMaxBytes
	case c64:
		validLayout = uint32(info.LayoutTag) == g.FesComputerC64DiskLayoutTag &&
			uint32(info.LayoutMajor) == g.FesComputerC64DiskLayoutMajor &&
			uint32(info.LayoutMinor) == g.FesComputerC64DiskLayoutMinor &&
			info.Size == g.FesComputerC64DiskBytes
		minBytes, maxBytes = g.FesComputerC64DiskBytes, g.FesComputerC64DiskBytes
	case pcxt:
		validLayout = uint32(info.LayoutTag) == g.FesComputerPcxtFloppyLayoutTag &&
			uint32(info.LayoutMajor) == g.FesComputerPcxtFloppyLayoutMajor &&
			uint32(info.LayoutMinor) == g.FesComputerPcxtFloppyLayoutMinor &&
			info.Size == g.FesComputerPcxtFloppyBytes
		minBytes, maxBytes = g.FesComputerPcxtFloppyBytes, g.FesComputerPcxtFloppyBytes
	case atari:
		wantMinor := uint16(g.FesComputerAtariStFloppyLayoutMinor)
		if info.Size != g.FesComputerAtariStFloppyBytes {
			wantMinor = uint16(g.FesComputerAtariStFloppyGeometryLayoutMinor)
		}
		geom := caps&g.FesComputerCapabilityMediaAtariStFloppyGeometry != 0
		validLayout = uint32(info.LayoutTag) == g.FesComputerAtariStFloppyLayoutTag &&
			uint32(info.LayoutMajor) == g.FesComputerAtariStFloppyLayoutMajor &&
			info.LayoutMinor == wantMinor &&
			AtariStSizeAdmitted(info.Size, geom)
		minBytes, maxBytes = g.FesComputerAtariStFloppyGeometryMinBytes, g.FesComputerAtariStFloppyGeometryMaxBytes
	}
	if !validLayout || info.Size < minBytes || info.Size > maxBytes {
		return nil, false, false, fmt.Errorf("%w: invalid frozen media layout or size=%d", ErrProtocol, info.Size)
	}
	if !info.Dirty() {
		if keepFrozenOnClean {
			return nil, false, true, nil
		}
		if err := o.mutate(g.FesComputerOpcodeMediaSnapshotControl, uint32(unit), uint16(g.FesComputerMediaSnapshotResume)); err != nil {
			return nil, false, false, err
		}
		return nil, false, false, nil
	}
	budget, err := tapeTransferBudget(int(info.Size), int(minBytes), int(maxBytes), c.limits.Timeout)
	if err != nil {
		return nil, false, false, err
	}
	o.timeout = budget
	// The DE25 C64 can observe bridge ownership once around a bounded
	// read of one frozen chunk. Keep freeze, status, epoch and ACK outside
	// that scope. Per-register secure calls over a D64 starve the watchdog.
	var batch func(func(IO) error) error
	if port, ok := c.io.(interface{ WithC64SnapshotBatch(func(IO) error) error }); c64 && ok {
		batch = port.WithC64SnapshotBatch
	}
	out := make([]byte, info.Size)
	headerBase := uint32(unit) * g.FesComputerMediaHeaderStride
	for offset := uint32(0); offset < info.Size; {
		length := min(g.FesComputerMediaChunkMaxBytes, info.Size-offset)
		if length&1 != 0 && length != 1 {
			length--
		}
		dst := out[offset : offset+length]
		if batch == nil {
			err = o.readSnapshotChunk(headerBase, offset, dst)
		} else {
			// A batch must actually finish its read before the bytes can
			// become part of the durable image.
			readErr := ErrProtocol
			err = batch(func(port IO) error {
				prev := o.io
				o.io = port
				defer func() { o.io = prev }()
				readErr = o.readSnapshotChunk(headerBase, offset, dst)
				return readErr
			})
			if err == nil {
				err = readErr
			}
		}
		if err != nil {
			return nil, false, false, err
		}
		offset += length
	}
	base := uint32(unit) * g.FesComputerMediaSnapshotInfoStride
	epoch, err := o.exchange(g.FesComputerOpcodeMediaSnapshotInfo, base+g.FesComputerMediaSnapshotEpochField, 0)
	if err != nil {
		return nil, false, false, err
	}
	endFlags, err := o.exchange(g.FesComputerOpcodeMediaSnapshotInfo, base+g.FesComputerMediaSnapshotFlagsField, 0)
	if err != nil {
		return nil, false, false, err
	}
	if epoch != info.Epoch || endFlags != info.Flags {
		return nil, false, false, ErrProtocol
	}
	return out, true, true, nil
}

func (o *operation) readSnapshotChunk(base, offset uint32, dst []byte) error {
	for i, word := range [...]uint16{uint16(offset), uint16(offset >> 16), uint16(len(dst))} {
		if err := o.mutate(g.FesComputerOpcodeMediaSnapshotChunk, base+uint32(i), word); err != nil {
			return err
		}
	}
	for i := 0; i < len(dst); i += 2 {
		w, err := o.exchange(g.FesComputerOpcodeMediaSnapshotData, uint32(i/2), 0)
		if err != nil {
			return err
		}
		dst[i] = byte(w)
		if i+1 < len(dst) {
			dst[i+1] = byte(w >> 8)
		} else if w>>8 != 0 {
			return ErrProtocol
		}
	}
	return nil
}
