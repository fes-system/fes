// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"time"

	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

// MediaUnitInfo reports the live capability and state of one fes.computer media unit (0..7).
type MediaUnitInfo struct {
	Unit       uint8
	Minimum    uint32
	Maximum    uint32
	ChunkBytes uint16
	State      uint16
}

// AtariStGeometry describes a decoded Atari ST floppy disk geometry.
type AtariStGeometry struct {
	Tracks  uint16
	Heads   uint16
	Sectors uint16
}

// InferAtariStGeometry returns the unique track/head/sector tuple matching size.
func InferAtariStGeometry(size uint32) (AtariStGeometry, bool) {
	var found AtariStGeometry
	matches := 0
	for tr := uint32(g.FesComputerAtariStFloppyGeometryMinTracks); tr <= g.FesComputerAtariStFloppyGeometryMaxTracks; tr++ {
		for h := uint32(g.FesComputerAtariStFloppyGeometryMinHeads); h <= g.FesComputerAtariStFloppyGeometryMaxHeads; h++ {
			for s := uint32(g.FesComputerAtariStFloppyGeometryMinSectors); s <= g.FesComputerAtariStFloppyGeometryMaxSectors; s++ {
				if tr*h*s*g.FesComputerAtariStFloppySectorBytes == size {
					found = AtariStGeometry{Tracks: uint16(tr), Heads: uint16(h), Sectors: uint16(s)}
					matches++
				}
			}
		}
	}
	if matches != 1 {
		return AtariStGeometry{}, false
	}
	return found, true
}

// AtariStSizeAdmitted reports whether size is valid for an Atari ST floppy.
func AtariStSizeAdmitted(size uint32, geometry bool) bool {
	if size == g.FesComputerAtariStFloppyBytes {
		return true
	}
	if !geometry {
		return false
	}
	_, ok := InferAtariStGeometry(size)
	return ok
}

// AtariStBaseBpbValid checks that the immutable BPB matches an inferred non-legacy geometry.
func AtariStBaseBpbValid(data []byte, size uint32) bool {
	if size == g.FesComputerAtariStFloppyBytes {
		return true
	}
	geom, ok := InferAtariStGeometry(size)
	if !ok || len(data) < 28 {
		return false
	}
	bps := binary.LittleEndian.Uint16(data[11:13])
	totalSectors := binary.LittleEndian.Uint16(data[19:21])
	spt := binary.LittleEndian.Uint16(data[24:26])
	heads := binary.LittleEndian.Uint16(data[26:28])
	return uint32(bps) == g.FesComputerAtariStFloppySectorBytes &&
		uint32(totalSectors) == size/g.FesComputerAtariStFloppySectorBytes &&
		spt == geom.Sectors && heads == geom.Heads
}

// SpectrumTapeFullBudget bounds any valid PZX stream up to 16 MiB.
func SpectrumTapeFullBudget(size int, step time.Duration) (time.Duration, error) {
	return tapeTransferBudget(size, int(g.FesComputerSpectrumTapeMinBytes), int(g.FesComputerSpectrumTapeMaxBytes), step)
}

// SpectrumDiskTransferBudget bounds a Spectrum +3 / Pentagon disk transfer up to FesComputerSpectrumDiskMaxBytes.
func SpectrumDiskTransferBudget(size int, step time.Duration) (time.Duration, error) {
	return tapeTransferBudget(size, int(g.FesComputerSpectrumDiskMinBytes), int(g.FesComputerSpectrumDiskMaxBytes), step)
}

// AtariStFloppyTransferBudget bounds an Atari ST floppy transfer.
func AtariStFloppyTransferBudget(size int, step time.Duration) (time.Duration, error) {
	maxB := int(g.FesComputerAtariStFloppyGeometryMaxBytes)
	if size == int(AtariStTrackImageBytes) {
		maxB = int(AtariStTrackImageBytes)
	}
	return tapeTransferBudget(size, int(g.FesComputerAtariStFloppyGeometryMinBytes), maxB, step)
}

// PcxtFloppyTransferBudget bounds a PC/XT 360 KiB floppy transfer.
func PcxtFloppyTransferBudget(size int, step time.Duration) (time.Duration, error) {
	const sz = int(g.FesComputerPcxtFloppyBytes)
	return tapeTransferBudget(size, sz, sz, step)
}

func (o *operation) readMediaUnitInfo(unit uint8) (MediaUnitInfo, error) {
	var words [6]uint16
	base := uint32(unit) * g.FesComputerMediaInfoStride
	for field := uint32(0); field < uint32(len(words)); field++ {
		v, err := o.exchange(g.FesComputerOpcodeMediaInfo, base+field, 0)
		if err != nil {
			return MediaUnitInfo{}, err
		}
		words[field] = v
	}
	info := MediaUnitInfo{
		Unit:       unit,
		Minimum:    uint32(words[g.FesComputerMediaInfoMinLoField]) | uint32(words[g.FesComputerMediaInfoMinHiField])<<16,
		Maximum:    uint32(words[g.FesComputerMediaInfoMaxLoField]) | uint32(words[g.FesComputerMediaInfoMaxHiField])<<16,
		ChunkBytes: words[g.FesComputerMediaInfoChunkMaxField],
		State:      words[g.FesComputerMediaInfoStateField],
	}
	if uint32(info.State) < g.FesComputerMediaStateEmpty || uint32(info.State) > g.FesComputerMediaStateReady {
		return MediaUnitInfo{}, ErrProtocol
	}
	if uint32(info.ChunkBytes) != g.FesComputerMediaChunkMaxBytes ||
		info.Minimum < g.FesComputerMediaMinBytes ||
		info.Minimum > info.Maximum ||
		info.Maximum > g.FesComputerMediaMaxBytes {
		return MediaUnitInfo{}, ErrProtocol
	}
	return info, nil
}

func (o *operation) transferMediaUnit(unit uint8, data []byte, expectedMin, expectedMax uint32, requireEmpty bool, batch func(func(IO) error) error) error {
	info, err := o.readMediaUnitInfo(unit)
	if err != nil {
		return err
	}
	if expectedMin != 0 && (info.Minimum < expectedMin || info.Maximum > expectedMax) {
		return ErrProtocol
	}
	if requireEmpty && uint32(info.State) != g.FesComputerMediaStateEmpty {
		return ErrProtocol
	}
	// Real RTL keeps unit 0's reported maximum at UNIT0_MAX even when raw tracks are enabled.
	allowRawTracks := unit == uint8(g.FesComputerAtariStFloppyUnit) && o.c.atariStTracks && uint32(len(data)) == AtariStTrackImageBytes
	if uint32(len(data)) < info.Minimum || (!allowRawTracks && uint32(len(data)) > info.Maximum) {
		return ErrArgument
	}
	image := append([]byte(nil), data...)
	crc := crc32.ChecksumIEEE(image)
	headerBase := uint32(unit) * g.FesComputerMediaHeaderStride
	for i, word := range [...]uint16{uint16(len(image)), uint16(len(image) >> 16), uint16(crc), uint16(crc >> 16)} {
		if err := o.mutate(g.FesComputerOpcodeMediaBegin, headerBase+uint32(i), word); err != nil {
			return err
		}
	}
	for offset := 0; offset < len(image); {
		length := min(int(g.FesComputerMediaChunkMaxBytes), len(image)-offset)
		send := func(port IO) error {
			o.io = port
			defer func() { o.io = o.c.io }()
			for i, word := range [...]uint16{uint16(offset), uint16(offset >> 16), uint16(length)} {
				if err := o.mutate(g.FesComputerOpcodeMediaChunk, headerBase+uint32(i), word); err != nil {
					return err
				}
			}
			for i := 0; i < length; i += 2 {
				word := uint16(image[offset+i])
				if i+1 < length {
					word |= uint16(image[offset+i+1]) << 8
				}
				if err := o.mutate(g.FesComputerOpcodeMediaData, uint32(i/2), word); err != nil {
					return err
				}
			}
			return nil
		}
		if batch == nil {
			err = send(o.io)
		} else {
			err = batch(send)
		}
		if err != nil {
			return err
		}
		offset += length
		// A fast mailbox can acknowledge every word on the first poll. Give
		// the cooperative scheduler (including the watchdog) a turn between
		// batches, after releasing the mapped port and before the next write.
		if offset < len(image) && offset%(16*int(g.FesComputerMediaChunkMaxBytes)) == 0 {
			o.c.limits.Yield()
			if err := o.check(); err != nil {
				return err
			}
		}
	}
	if err := o.mutate(g.FesComputerOpcodeMediaCommit, uint32(unit), 0); err != nil {
		return err
	}
	state, err := o.exchange(g.FesComputerOpcodeMediaInfo, uint32(unit)*g.FesComputerMediaInfoStride+g.FesComputerMediaInfoStateField, 0)
	if err != nil {
		return err
	}
	if uint32(state) != g.FesComputerMediaStateReady {
		return fmt.Errorf("%w: media unit %d state=%d after commit", ErrProtocol, unit, state)
	}
	return nil
}

// MediaInfo reads live limits and readiness for media unit (0..7).
func (c *Computer) MediaInfo(ctx context.Context, unit uint8) (info MediaUnitInfo, err error) {
	if uint32(unit) >= g.FesComputerMediaUnitCount {
		return MediaUnitInfo{}, ErrArgument
	}
	o, err := c.begin(ctx, "media-info")
	if err != nil {
		return MediaUnitInfo{}, err
	}
	defer func() { o.finish(err) }()
	return o.readMediaUnitInfo(unit)
}

// InsertMedia uploads a media payload to the specified unit using the bounded deadline.
func (c *Computer) InsertMedia(ctx context.Context, unit uint8, data []byte, expectedMin, expectedMax uint32, requireEmpty bool, deadline time.Time) (err error) {
	if uint32(unit) >= g.FesComputerMediaUnitCount || len(data) < int(g.FesComputerMediaMinBytes) || len(data) > int(g.FesComputerMediaMaxBytes) {
		return ErrArgument
	}
	budget, err := tapeTransferBudget(len(data), int(g.FesComputerMediaMinBytes), int(g.FesComputerMediaMaxBytes), c.limits.Timeout)
	if err != nil {
		return err
	}
	o, err := c.begin(ctx, "insert-media")
	if err != nil {
		return err
	}
	o.timeout = budget
	if !deadline.IsZero() {
		o.timeout = min(budget, deadline.Sub(o.start))
		if o.timeout <= 0 {
			o.finish(nil)
			return ErrLimit
		}
	}
	defer func() { o.finish(err) }()
	var send func(func(IO) error) error
	if batch, ok := c.io.(MediaChunkBatcher); ok && c.resetHeld {
		send = batch.WithMediaChunkBatch
	} else if liveBatch, ok := c.io.(interface{ WithLiveMediaChunkBatch(func(IO) error) error }); ok && !c.resetHeld {
		send = liveBatch.WithLiveMediaChunkBatch
	}
	return o.transferMediaUnit(unit, data, expectedMin, expectedMax, requireEmpty, send)
}

// With a live MAC, checking ownership per register for all six info fields
// can consume the eject deadline. Only these read-only queries may share a
// guard. The eject and its empty-state check retain their own observations.
func (o *operation) checkEjectUnit(unit uint8) error {
	if batch, ok := o.io.(interface{ WithMediaInfoBatch(func(IO) error) error }); ok && !o.c.resetHeld {
		return batch.WithMediaInfoBatch(func(port IO) error {
			prev := o.io
			o.io = port
			defer func() { o.io = prev }()
			_, err := o.readMediaUnitInfo(unit)
			return err
		})
	}
	_, err := o.readMediaUnitInfo(unit)
	return err
}

// EjectMedia ejects the medium from the specified unit and verifies empty state.
func (c *Computer) EjectMedia(ctx context.Context, unit uint8) (err error) {
	if uint32(unit) >= g.FesComputerMediaUnitCount {
		return ErrArgument
	}
	o, err := c.begin(ctx, "eject-media")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	if err = o.checkEjectUnit(unit); err != nil {
		return err
	}
	if err = o.mutate(g.FesComputerOpcodeMediaEject, uint32(unit), 0); err != nil {
		return err
	}
	state, err := o.exchange(g.FesComputerOpcodeMediaInfo, uint32(unit)*g.FesComputerMediaInfoStride+g.FesComputerMediaInfoStateField, 0)
	if err != nil {
		return err
	}
	if uint32(state) != g.FesComputerMediaStateEmpty {
		return ErrProtocol
	}
	return nil
}

// LoadSpectrumTape uploads a PZX cassette up to 16 MiB on unit 0.
func (c *Computer) LoadSpectrumTape(ctx context.Context, pzx []byte, requireEmpty bool, deadline time.Time) error {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaSpectrumTape == 0 ||
		len(pzx) < int(g.FesComputerSpectrumTapeMinBytes) || len(pzx) > int(g.FesComputerSpectrumTapeMaxBytes) {
		return ErrArgument
	}
	return c.InsertMedia(ctx, uint8(g.FesComputerSpectrumTapeUnit), pzx, g.FesComputerSpectrumTapeMinBytes, g.FesComputerSpectrumTapeMaxBytes, requireEmpty, deadline)
}

// LoadSpectrumDisk uploads a Spectrum +3 / Pentagon raw disk track image on unit 1.
func (c *Computer) LoadSpectrumDisk(ctx context.Context, disk []byte, requireEmpty bool, deadline time.Time) error {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaSpectrumDisk == 0 ||
		len(disk) < int(g.FesComputerSpectrumDiskMinBytes) || len(disk) > int(g.FesComputerSpectrumDiskMaxBytes) {
		return ErrArgument
	}
	return c.InsertMedia(ctx, uint8(g.FesComputerSpectrumDiskUnit), disk, g.FesComputerSpectrumDiskMinBytes, g.FesComputerSpectrumDiskMaxBytes, requireEmpty, deadline)
}

// AtariStTrackImageBytes is the raw-track Atari ST image size (84 cylinders,
// 2 sides, 16 KiB per track), admitted when fes.media.atari-st-floppy-tracks
// 1.0 is declared.
const AtariStTrackImageBytes uint32 = 2752512

// SetAtariStTracks records whether the active core declares
// fes.media.atari-st-floppy-tracks 1.0.
func (c *Computer) SetAtariStTracks(enabled bool) {
	if c == nil {
		return
	}
	c.atariStTracks = enabled
}

// LoadAtariStFloppy uploads an Atari ST floppy image on unit 0.
func (c *Computer) LoadAtariStFloppy(ctx context.Context, image []byte, requireEmpty bool, deadline time.Time) error {
	geom := c.identity.Capabilities&g.FesComputerCapabilityMediaAtariStFloppyGeometry != 0
	rawTracks := c.atariStTracks && uint32(len(image)) == AtariStTrackImageBytes
	if c.identity.Capabilities&g.FesComputerCapabilityMediaAtariStFloppy == 0 || (!AtariStSizeAdmitted(uint32(len(image)), geom) && !rawTracks) {
		return ErrArgument
	}
	minB, maxB := g.FesComputerAtariStFloppyBytes, g.FesComputerAtariStFloppyBytes
	if geom {
		minB, maxB = g.FesComputerAtariStFloppyGeometryMinBytes, g.FesComputerAtariStFloppyGeometryMaxBytes
	}
	return c.InsertMedia(ctx, uint8(g.FesComputerAtariStFloppyUnit), image, minB, maxB, requireEmpty, deadline)
}

// LoadPcxtFloppy uploads a PC/XT 360 KiB floppy image on unit 0.
func (c *Computer) LoadPcxtFloppy(ctx context.Context, image []byte, requireEmpty bool, deadline time.Time) error {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaPcxtFloppy == 0 || len(image) != int(g.FesComputerPcxtFloppyBytes) {
		return ErrArgument
	}
	return c.InsertMedia(ctx, uint8(g.FesComputerPcxtFloppyUnit), image, g.FesComputerPcxtFloppyBytes, g.FesComputerPcxtFloppyBytes, requireEmpty, deadline)
}
