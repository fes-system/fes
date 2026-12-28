// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"bytes"
	"context"
	"hash/crc32"
	"time"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// InitialTapeRequest supplies one private source copy and selected identity.
// The trusted platform owns fixed publication memory, complete live framing,
// per-CSR CPU/reset guards, execution-held checks and the secure lifecycle lock.
// It must finish synchronously within the operation's bound and retain any
// ambiguous publication. No physical address or timeout is supplied here.
type InitialTapeRequest struct {
	Image      []byte
	Identity   Identity
	GPO, CRC32 uint32
}

// TapeTransferBudget reserves one bounded step per 512-byte chunk and four
// setup/final-control allowances. File size cannot choose an unbounded timer.
func TapeTransferBudget(size int, step time.Duration) (time.Duration, error) {
	return tapeTransferBudget(size, int(g.FesComputerZx81TapeMinBytes), int(g.FesDe25ComputerZx81TapeMaxBytes), step)
}

// MaxInitialSpectrumTapeBytes bounds the first native mailbox delivery path.
const MaxInitialSpectrumTapeBytes = 64 << 10

// SpectrumTapeTransferBudget bounds an initial cassette upload.
func SpectrumTapeTransferBudget(size int, step time.Duration) (time.Duration, error) {
	return tapeTransferBudget(size, int(g.FesComputerSpectrumTapeMinBytes), MaxInitialSpectrumTapeBytes, step)
}

func tapeTransferBudget(size, minimum, maximum int, step time.Duration) (time.Duration, error) {
	if size < minimum || size > maximum || step <= 0 {
		return 0, ErrArgument
	}
	count := time.Duration((size+511)/512 + 4)
	if step > time.Duration(1<<63-1)/count {
		return 0, ErrArgument
	}
	return count * step, nil
}

type InitialTapeReceipt struct{ GPO, Bytes, CRC32 uint32 }
type InitialTapeLoader func(context.Context, InitialTapeRequest) (InitialTapeReceipt, error)

// ValidateInitialTapeReceipt checks metadata only; it grants no physical
// completion or ownership. A trusted supplier must obtain its receipt from
// the actual bounded engine before releasing a publication lease.
func ValidateInitialTapeReceipt(request InitialTapeRequest, receipt InitialTapeReceipt) error {
	if len(request.Image) < int(g.FesComputerZx81TapeMinBytes) || len(request.Image) > int(g.FesDe25ComputerZx81TapeMaxBytes) ||
		request.Identity.Minor != 0 || request.Identity.Build == [16]byte{} || request.Identity.Capabilities>>16 != 0 ||
		request.Identity.Capabilities&g.FesComputerCapabilityMediaZx81Tape == 0 ||
		request.GPO & ^g.FesComputerRequestMask != g.FesComputerOpcodeExecution<<24|g.FesComputerControlIndex<<16|g.FesComputerExecutionHoldReset ||
		crc32.ChecksumIEEE(request.Image) != request.CRC32 {
		return ErrArgument
	}
	commands := 2*int(g.FesComputerIdentityWordCount) + 12 + 4 + 1 + 3*((len(request.Image)+int(g.FesComputerMediaChunkMaxBytes)-1)/int(g.FesComputerMediaChunkMaxBytes)) + (len(request.Image)+1)/2
	bit := request.GPO & g.FesComputerRequestMask
	if commands%2 != 0 {
		bit ^= g.FesComputerRequestMask
	}
	want := bit | g.FesComputerOpcodeIdentity<<24 | (g.FesComputerIdentityWordCount-1)<<16
	if receipt.GPO != want || receipt.Bytes != uint32(len(request.Image)) || receipt.CRC32 != request.CRC32 {
		return ErrProtocol
	}
	return nil
}

// LoadInitialTape uses only an explicitly selected secure loader, or the
// ordinary protocol when no loader was selected at construction. It requires
// the acknowledged Hold established by the caller; it never issues Hold/Run.
func (c *Computer) LoadInitialTape(ctx context.Context, data []byte) error {
	return c.loadTape(ctx, data, true)
}

func (o *operation) mediaState(minimum, maximum uint32) (uint16, error) {
	var info [6]uint16
	for i := range info {
		v, err := o.exchange(g.FesComputerOpcodeMediaInfo, uint32(i), 0)
		if err != nil {
			return 0, err
		}
		info[i] = v
	}
	if uint32(info[0])|uint32(info[1])<<16 != minimum ||
		uint32(info[2])|uint32(info[3])<<16 != maximum ||
		uint32(info[4]) != g.FesComputerMediaChunkMaxBytes ||
		(info[5] != uint16(g.FesComputerMediaStateEmpty) && info[5] != uint16(g.FesComputerMediaStateReady)) {
		return 0, ErrProtocol
	}
	return info[5], nil
}

// LoadTape replaces the diagnostic board's unit-0 ZX81 tape. The board limit
// (16375 bytes) is intentionally stricter than the generic ABI's 16384 bytes.
// CRC, offset, ordinal and odd-byte padding use the shared media protocol. This
// method does not implement persistent media writes or package ROM linking.
func (c *Computer) LoadTape(ctx context.Context, data []byte) (err error) {
	return c.loadTape(ctx, data, false)
}

func (c *Computer) loadTape(ctx context.Context, data []byte, initial bool) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaZx81Tape == 0 ||
		len(data) < int(g.FesComputerZx81TapeMinBytes) || len(data) > int(g.FesDe25ComputerZx81TapeMaxBytes) {
		return ErrArgument
	}
	o, err := c.begin(ctx, "load-tape")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	o.timeout, err = TapeTransferBudget(len(data), c.limits.Timeout)
	if err != nil {
		return err
	}
	if initial && c.gpo & ^g.FesComputerRequestMask != g.FesComputerOpcodeExecution<<24|g.FesComputerControlIndex<<16|g.FesComputerExecutionHoldReset {
		return ErrProtocol
	}
	if initial && c.initialTape != nil {
		image := bytes.Clone(data)
		request := InitialTapeRequest{Image: bytes.Clone(image), Identity: c.identity, GPO: c.gpo, CRC32: crc32.ChecksumIEEE(image)}
		o.phase = "before-initial-tape"
		if err = o.check(); err != nil {
			return err
		}
		var receipt InitialTapeReceipt
		receipt, err = c.initialTape(ctx, request)
		if err != nil {
			return err
		}
		o.phase = "after-initial-tape"
		if err = o.check(); err != nil {
			return err
		}
		// The secure engine queries 16 identity words at both ends, six media
		// words at both ends, four begin words, three per chunk, data and commit.
		if ValidateInitialTapeReceipt(request, receipt) != nil || !bytes.Equal(request.Image, image) {
			return ErrProtocol
		}
		c.gpo = receipt.GPO
		return nil
	}
	return o.transferMedia(data, g.FesComputerZx81TapeMinBytes, g.FesDe25ComputerZx81TapeMaxBytes, false, nil)
}

// LoadInitialSpectrumTape uploads prepared PZX into the Spectrum board SDRAM
// over the unit-0 media protocol. Call immediately after an acknowledged Hold.
func (c *Computer) LoadInitialSpectrumTape(ctx context.Context, pzx []byte) (err error) {
	budget, err := SpectrumTapeTransferBudget(len(pzx), c.limits.Timeout)
	if err != nil || c.identity.Capabilities&g.FesComputerCapabilityMediaSpectrumTape == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "initial-spectrum-tape")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	o.timeout = budget
	if c.gpo & ^g.FesComputerRequestMask != g.FesComputerOpcodeExecution<<24|g.FesComputerControlIndex<<16|g.FesComputerExecutionHoldReset {
		return ErrProtocol
	}
	batch, _ := c.io.(MediaChunkBatcher)
	var send func(func(IO) error) error
	if batch != nil {
		send = batch.WithMediaChunkBatch
	}
	return o.transferMedia(pzx, g.FesComputerSpectrumTapeMinBytes, g.FesComputerSpectrumTapeMaxBytes, true, send)
}

// C64DiskTransferBudget bounds one standard 35-track D64 transfer.
func C64DiskTransferBudget(size int, step time.Duration) (time.Duration, error) {
	const disk = int(g.FesComputerC64DiskBytes)
	return tapeTransferBudget(size, disk, disk, step)
}

// C64TapeTransferBudget covers the complete TAP, including its 20-byte header.
func C64TapeTransferBudget(size int, step time.Duration) (time.Duration, error) {
	return tapeTransferBudget(size, int(g.FesComputerC64TapeMinBytes), int(g.FesComputerC64TapeMaxBytes), step)
}

// LoadInitialC64Disk commits a D64 over the unit-0 media mailbox.
func (c *Computer) LoadInitialC64Disk(ctx context.Context, image []byte, deadline time.Time) (err error) {
	budget, err := C64DiskTransferBudget(len(image), c.limits.Timeout)
	if err != nil || c.identity.Capabilities&g.FesComputerCapabilityMediaC64Disk == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "initial-c64-disk")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	// The caller's monotonic launch deadline remains authoritative even if
	// runtime timer delivery is delayed while the mailbox is busy.
	o.timeout = min(budget, deadline.Sub(o.start))
	if o.timeout <= 0 {
		return ErrLimit
	}
	if c.gpo & ^g.FesComputerRequestMask != g.FesComputerOpcodeExecution<<24|g.FesComputerControlIndex<<16|g.FesComputerExecutionHoldReset {
		return ErrProtocol
	}
	batch, _ := c.io.(MediaChunkBatcher)
	var send func(func(IO) error) error
	if batch != nil {
		send = batch.WithMediaChunkBatch
	}
	return o.transferMedia(image, g.FesComputerC64DiskBytes, g.FesComputerC64DiskBytes, true, send)
}

// ReplaceC64Disk publishes one complete D64 through the running drive's
// mailbox. The caller owns the active C64 session. Loading withdraws disk
// readiness until Commit, and this operation never changes execution state.
func (c *Computer) ReplaceC64Disk(ctx context.Context, image []byte, deadline time.Time) (err error) {
	budget, err := C64DiskTransferBudget(len(image), c.limits.Timeout)
	if err != nil || c.identity.Capabilities&g.FesComputerCapabilityMediaC64Disk == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "replace-c64-disk")
	if err != nil {
		return err
	}
	o.timeout = min(budget, deadline.Sub(o.start))
	if o.timeout <= 0 {
		o.finish(nil)
		return ErrLimit
	}
	defer func() { o.finish(err) }()
	batch, _ := c.io.(interface{ WithLiveMediaChunkBatch(func(IO) error) error })
	var send func(func(IO) error) error
	if batch != nil {
		send = batch.WithLiveMediaChunkBatch
	}
	return o.transferMedia(image, g.FesComputerC64DiskBytes, g.FesComputerC64DiskBytes, false, send)
}

// MediaChunkBatcher owns one chunk header and its consecutive Data words.
type MediaChunkBatcher interface {
	WithMediaChunkBatch(func(IO) error) error
}

// Unit zero uses the same chunk, CRC and commit protocol across media types.
func (o *operation) transferMedia(data []byte, minimum, maximum uint32, requireEmpty bool, batch func(func(IO) error) error) (err error) {
	state, err := o.mediaState(minimum, maximum)
	if err != nil {
		return err
	}
	if requireEmpty && uint32(state) != g.FesComputerMediaStateEmpty {
		return ErrProtocol
	}
	// Keep a caller mutation from changing bytes after their CRC is computed.
	image := append([]byte(nil), data...)
	crc := crc32.ChecksumIEEE(image)
	for i, word := range [...]uint16{uint16(len(image)), uint16(len(image) >> 16), uint16(crc), uint16(crc >> 16)} {
		if err = o.mutate(g.FesComputerOpcodeMediaBegin, uint32(i), word); err != nil {
			return err
		}
	}
	for offset := 0; offset < len(image); {
		length := min(int(g.FesComputerMediaChunkMaxBytes), len(image)-offset)
		send := func(port IO) error {
			o.io = port
			defer func() { o.io = o.c.io }()
			for i, word := range [...]uint16{uint16(offset), uint16(offset >> 16), uint16(length)} {
				if err := o.mutate(g.FesComputerOpcodeMediaChunk, uint32(i), word); err != nil {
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
	}
	if err = o.mutate(g.FesComputerOpcodeMediaCommit, 0, 0); err != nil {
		return err
	}
	state, err = o.mediaState(minimum, maximum)
	if err != nil {
		return err
	}
	if uint32(state) != g.FesComputerMediaStateReady {
		return ErrProtocol
	}
	return nil
}

func (c *Computer) EjectTape(ctx context.Context) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityMediaZx81Tape == 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "eject-tape")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	if _, err = o.mediaState(g.FesComputerZx81TapeMinBytes, g.FesDe25ComputerZx81TapeMaxBytes); err != nil {
		return err
	}
	if err = o.mutate(g.FesComputerOpcodeMediaEject, g.FesComputerZx81TapeUnit, 0); err != nil {
		return err
	}
	state, err := o.mediaState(g.FesComputerZx81TapeMinBytes, g.FesDe25ComputerZx81TapeMaxBytes)
	if err != nil {
		return err
	}
	if uint32(state) != g.FesComputerMediaStateEmpty {
		return ErrProtocol
	}
	return nil
}
