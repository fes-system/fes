// SPDX-License-Identifier: GPL-3.0-or-later

// Package atapaged serves demand-paged 512-byte ATA sector reads and
// copy-on-write 64 KiB chunk deltas over the DE25-Nano HPS DDR window.
package atapaged

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
)

const (
	MaxResidentDirtyChunks = 16
	maxReadChunks          = 16
	SectorBytes            = int(generated.FesDe25AtaPagedSectorBytes)
	ChunkBytes             = int(generated.FesDe25AtaPagedChunkBytes)
	ChunkSectors           = int(generated.FesDe25AtaPagedChunkSectors)
	idlePollInterval       = 250 * time.Microsecond
)

var (
	ErrInvalidImage   = errors.New("atapaged: invalid ATA image geometry or region")
	ErrServerClosed   = errors.New("atapaged: server stopped")
	ErrDirtyCacheFull = errors.New("atapaged: dirty chunk cache full without backing delta store")
)

// BaseImage provides random-access reads over the read-only base disk image.
type BaseImage interface {
	io.ReaderAt
	Size() int64
}

// BytesBaseImage wraps an in-memory byte slice as a BaseImage.
type BytesBaseImage struct {
	Data []byte
}

func (b BytesBaseImage) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off > int64(len(b.Data)) {
		return 0, io.EOF
	}
	n := copy(p, b.Data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (b BytesBaseImage) Size() int64 {
	return int64(len(b.Data))
}

// CommittedState captures the ATA disk identity and CRC metadata written when
// committing an image to the core or persistence store.
type CommittedState struct {
	Sectors         uint32 `json:"sectors"`
	Cylinders       uint16 `json:"cylinders"`
	Heads           uint16 `json:"heads"`
	SectorsPerTrack uint16 `json:"sectors_per_track"`
	CRC             uint32 `json:"crc"`
	Flags           uint16 `json:"flags"`
	BaseSHA256      string `json:"base_sha256,omitempty"`
}

// DeltaStore persists copy-on-write 64 KiB ATA chunks and committed metadata.
type DeltaStore interface {
	LoadChunk(ctx context.Context, chunkIndex uint32) ([]byte, bool, error)
	SaveChunk(ctx context.Context, chunkIndex uint32, data []byte) error
	LoadCommitted(ctx context.Context) (CommittedState, bool, error)
	SaveCommitted(ctx context.Context, state CommittedState) error
}

// PagedRegion abstracts the 8 KiB shared control + 512-byte sector buffer window.
type PagedRegion interface {
	Read64(offset uint32) uint64
	Write64(offset uint32, value uint64)
	ReadBlock(offset uint32, dst []byte)
	WriteBlock(offset uint32, src []byte)
	Barrier()
}

type sliceRegion struct {
	buf     []byte
	barrier func()
}

// NewSliceRegion wraps a raw >= 8 KiB shared memory slice as a PagedRegion.
func NewSliceRegion(buf []byte, barrier func()) (PagedRegion, error) {
	if len(buf) < int(generated.FesDe25AtaPagedWindowBytes) {
		return nil, fmt.Errorf("%w: region length %d < %d", ErrInvalidImage, len(buf), generated.FesDe25AtaPagedWindowBytes)
	}
	if barrier == nil {
		barrier = func() {}
	}
	return &sliceRegion{buf: buf[:generated.FesDe25AtaPagedWindowBytes], barrier: barrier}, nil
}

func (r *sliceRegion) Read64(offset uint32) uint64 {
	return binary.LittleEndian.Uint64(r.buf[offset : offset+8])
}

func (r *sliceRegion) Write64(offset uint32, value uint64) {
	binary.LittleEndian.PutUint64(r.buf[offset:offset+8], value)
}

func (r *sliceRegion) ReadBlock(offset uint32, dst []byte) {
	copy(dst, r.buf[offset:offset+uint32(len(dst))])
}

func (r *sliceRegion) WriteBlock(offset uint32, src []byte) {
	copy(r.buf[offset:offset+uint32(len(src))], src)
}

func (r *sliceRegion) Barrier() {
	r.barrier()
}

type residentChunk struct {
	index uint32
	data  []byte
	dirty bool
}

// Server services FPGA demand-paged ATA read/write requests over the DE25 HPS window.
type Server struct {
	mu            sync.Mutex
	region        PagedRegion
	base          BaseImage
	sectors       uint32
	store         DeltaStore
	lastSeq       uint32
	hasLastSeq    bool
	chunks        map[uint32]*residentChunk
	dirtyOrder    []uint32
	readChunks    []*residentChunk // unwritten, least recently used first
	lastErr       error
	running       bool
	cancel        context.CancelFunc
	done          chan struct{}
	sectorScratch [SectorBytes]byte
}

// OpenFromWindow maps the 8 KiB ATA control region from win and opens a Server.
func OpenFromWindow(win *hpswindow.Window, base BaseImage, sectors uint32, store DeltaStore) (*Server, error) {
	if win == nil {
		return nil, hpswindow.ErrPoisoned
	}
	slice, err := win.GrantSlice(uint64(generated.FesDe25AtaPagedWindowOffset), uint64(generated.FesDe25AtaPagedWindowBytes))
	if err != nil {
		return nil, err
	}
	return Open(slice, win.Barrier, base, sectors, store)
}

// Open initializes a paged ATA Server over a raw 8 KiB control/data slice.
func Open(region []byte, barrier func(), base BaseImage, sectors uint32, store DeltaStore) (*Server, error) {
	reg, err := NewSliceRegion(region, barrier)
	if err != nil {
		return nil, err
	}
	return OpenRegion(reg, base, sectors, store)
}

// OpenRegion initializes a paged ATA Server over a PagedRegion.
func OpenRegion(region PagedRegion, base BaseImage, sectors uint32, store DeltaStore) (*Server, error) {
	if region == nil || base == nil {
		return nil, fmt.Errorf("%w: region and base image are required", ErrInvalidImage)
	}
	if sectors < generated.FesDe25AtaPagedMinSectors || sectors > generated.FesDe25AtaPagedLargeMaxSectors {
		return nil, fmt.Errorf("%w: sector count %d outside [%d, %d]",
			ErrInvalidImage, sectors, generated.FesDe25AtaPagedMinSectors, generated.FesDe25AtaPagedLargeMaxSectors)
	}
	wantBytes := int64(sectors) * int64(SectorBytes)
	if base.Size() < wantBytes {
		return nil, fmt.Errorf("%w: base image size %d < %d", ErrInvalidImage, base.Size(), wantBytes)
	}

	region.Write64(generated.FesDe25AtaPagedRequestOffset, 0)
	region.Write64(generated.FesDe25AtaPagedResponseOffset, 0)
	magic := (uint64(generated.FesDe25AtaPagedMagic) << 32) | uint64(generated.FesDe25AtaPagedVersion)
	region.Write64(generated.FesDe25AtaPagedMagicOffset, magic)
	region.Barrier()

	return &Server{
		region:  region,
		base:    base,
		sectors: sectors,
		store:   store,
		chunks:  make(map[uint32]*residentChunk),
	}, nil
}

// Sectors returns the configured total number of 512-byte LBA sectors.
func (s *Server) Sectors() uint32 {
	if s == nil {
		return 0
	}
	return s.sectors
}

// DirtyCount returns the number of currently dirty resident 64 KiB chunks.
func (s *Server) DirtyCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, c := range s.chunks {
		if c.dirty {
			count++
		}
	}
	return count
}

// CheckError returns the first asynchronous I/O error observed by the server.
func (s *Server) CheckError() error {
	if s == nil {
		return ErrServerClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// PrefetchSector prepares a read while the guest is held, by reading the
// sector's chunk into memory.
func (s *Server) PrefetchSector(ctx context.Context, lba uint32) error {
	if s == nil {
		return ErrServerClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if lba >= s.sectors {
		return fmt.Errorf("%w: sector %d outside disk", ErrInvalidImage, lba)
	}
	return s.readSectorLocked(ctx, lba, s.sectorScratch[:])
}

// Start launches the background request-servicing loop until ctx is canceled or Stop is called.
func (s *Server) Start(ctx context.Context) error {
	if s == nil {
		return ErrServerClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("atapaged: server already running")
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.running = true
	s.cancel = cancel
	s.done = done
	s.mu.Unlock()

	go func() {
		defer close(done)
		idlePolls := 0
		var pace pollPace
		for {
			if runCtx.Err() != nil {
				return
			}
			handled, _ := s.ServiceOnce(runCtx)
			if again, yield := pace.next(time.Now(), handled); again {
				idlePolls = 0
				if yield {
					runtime.Gosched()
					pace.held = time.Now()
				}
				continue
			}
			idlePolls++
			if idlePolls < 16 {
				runtime.Gosched()
				continue
			}
			timer := time.NewTimer(idlePollInterval)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return nil
}

// Stop stops the background servicing loop (if running), cancels any newly
// observed unresponded request, and flushes dirty chunks to DeltaStore if configured.
func (s *Server) Stop(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.running = false
	s.cancel = nil
	s.done = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	s.mu.Lock()
	s.region.Barrier()
	req := s.region.Read64(generated.FesDe25AtaPagedRequestOffset)
	reqSeq := uint32(req)
	if req != 0 && (!s.hasLastSeq || reqSeq != s.lastSeq) {
		resp := (uint64(generated.FesDe25AtaPagedStatusCancelled) << 32) | uint64(reqSeq)
		s.region.Write64(generated.FesDe25AtaPagedResponseOffset, resp)
		s.region.Barrier()
		s.lastSeq = reqSeq
		s.hasLastSeq = true
	}
	err := s.flushDirtyLocked(ctx)
	s.mu.Unlock()
	return err
}

// FlushDirty writes all dirty 64 KiB chunks to the configured DeltaStore.
func (s *Server) FlushDirty(ctx context.Context) error {
	if s == nil {
		return ErrServerClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushDirtyLocked(ctx)
}

func (s *Server) flushDirtyLocked(ctx context.Context) error {
	if s.store == nil {
		return s.lastErr
	}
	for _, idx := range s.dirtyOrder {
		c, ok := s.chunks[idx]
		if !ok || !c.dirty {
			continue
		}
		if err := s.store.SaveChunk(ctx, idx, c.data); err != nil {
			if s.lastErr == nil {
				s.lastErr = err
			}
			return err
		}
		c.dirty = false
	}
	s.dirtyOrder = nil
	return s.lastErr
}

// CommitPublished flushes dirty chunks and saves the committed metadata state.
func (s *Server) CommitPublished(ctx context.Context, state CommittedState) error {
	if s == nil {
		return ErrServerClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.flushDirtyLocked(ctx); err != nil {
		return err
	}
	if s.store != nil {
		if err := s.store.SaveCommitted(ctx, state); err != nil {
			if s.lastErr == nil {
				s.lastErr = err
			}
			return err
		}
	}
	return nil
}

// ServiceOnce inspects the ATA request mailbox once and services a pending
// request if its sequence number changed.
func (s *Server) ServiceOnce(ctx context.Context) (bool, error) {
	if s == nil {
		return false, ErrServerClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.region.Barrier()
	req := s.region.Read64(generated.FesDe25AtaPagedRequestOffset)
	if req == 0 && !s.hasLastSeq {
		return false, nil
	}
	reqSeq := uint32(req)
	if s.hasLastSeq && reqSeq == s.lastSeq {
		return false, nil
	}

	op := uint32((req >> 32) & 1)
	reserved := (req >> 33) & 7
	lba := req >> 36

	var status uint32
	var opErr error
	if reserved != 0 || lba >= uint64(s.sectors) {
		status = generated.FesDe25AtaPagedStatusOutOfRange
	} else if op == generated.FesDe25AtaPagedOpRead {
		opErr = s.readSectorLocked(ctx, uint32(lba), s.sectorScratch[:])
		if opErr != nil {
			status = generated.FesDe25AtaPagedStatusIoError
			if s.lastErr == nil {
				s.lastErr = opErr
			}
		} else {
			s.region.WriteBlock(generated.FesDe25AtaPagedDataOffset, s.sectorScratch[:])
			s.region.Barrier()
			status = generated.FesDe25AtaPagedStatusOk
		}
	} else {
		s.region.ReadBlock(generated.FesDe25AtaPagedDataOffset, s.sectorScratch[:])
		opErr = s.writeSectorLocked(ctx, uint32(lba), s.sectorScratch[:])
		if opErr != nil {
			status = generated.FesDe25AtaPagedStatusIoError
			if s.lastErr == nil {
				s.lastErr = opErr
			}
		} else {
			status = generated.FesDe25AtaPagedStatusOk
		}
	}

	resp := (uint64(status) << 32) | uint64(reqSeq)
	s.region.Write64(generated.FesDe25AtaPagedResponseOffset, resp)
	s.region.Barrier()
	s.lastSeq = reqSeq
	s.hasLastSeq = true
	return true, opErr
}

func (s *Server) chunkValidBytes(chunkIndex uint32) int {
	totalBytes := int64(s.sectors) * int64(SectorBytes)
	chunkStart := int64(chunkIndex) * int64(ChunkBytes)
	rem := totalBytes - chunkStart
	if rem <= 0 {
		return 0
	}
	if rem > int64(ChunkBytes) {
		return ChunkBytes
	}
	return int(rem)
}

func (s *Server) loadChunkDataLocked(ctx context.Context, chunkIndex uint32) ([]byte, error) {
	if s.store != nil {
		data, ok, err := s.store.LoadChunk(ctx, chunkIndex)
		if err != nil {
			return nil, err
		}
		if ok {
			if len(data) != ChunkBytes {
				return nil, fmt.Errorf("%w: persisted chunk %d size %d != %d", ErrInvalidImage, chunkIndex, len(data), ChunkBytes)
			}
			out := make([]byte, ChunkBytes)
			copy(out, data)
			return out, nil
		}
	}
	buf := make([]byte, ChunkBytes)
	validBytes := s.chunkValidBytes(chunkIndex)
	if validBytes > 0 {
		off := int64(chunkIndex) * int64(ChunkBytes)
		n, err := s.base.ReadAt(buf[:validBytes], off)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if n != validBytes {
			return nil, io.ErrUnexpectedEOF
		}
	}
	return buf, nil
}

func (s *Server) readSectorLocked(ctx context.Context, lba uint32, dst []byte) error {
	chunkIdx := lba / uint32(ChunkSectors)
	sectorInChunk := int(lba % uint32(ChunkSectors))
	off := sectorInChunk * SectorBytes

	if c, ok := s.chunks[chunkIdx]; ok {
		copy(dst, c.data[off:off+SectorBytes])
		return nil
	}
	c, err := s.readChunkLocked(ctx, chunkIdx)
	if err != nil {
		return err
	}
	copy(dst, c.data[off:off+SectorBytes])
	return nil
}

// readChunkLocked returns an unwritten chunk, from memory if a recent read
// left it there. Finding one sector on the card takes a dozen reads of file
// system metadata, so a guest that reads in order must not pay that for each.
func (s *Server) readChunkLocked(ctx context.Context, chunkIdx uint32) (*residentChunk, error) {
	c := s.takeReadChunkLocked(chunkIdx)
	if c == nil {
		data, err := s.loadChunkDataLocked(ctx, chunkIdx)
		if err != nil {
			return nil, err
		}
		c = &residentChunk{index: chunkIdx, data: data}
		if len(s.readChunks) >= maxReadChunks {
			s.readChunks = slices.Delete(s.readChunks, 0, 1)
		}
	}
	s.readChunks = append(s.readChunks, c)
	return c, nil
}

// takeReadChunkLocked removes a chunk from the read cache, or returns nil.
func (s *Server) takeReadChunkLocked(chunkIdx uint32) *residentChunk {
	i := slices.IndexFunc(s.readChunks, func(c *residentChunk) bool { return c.index == chunkIdx })
	if i < 0 {
		return nil
	}
	c := s.readChunks[i]
	s.readChunks = slices.Delete(s.readChunks, i, i+1)
	return c
}

func (s *Server) evictOldestDirtyIfNeededLocked(ctx context.Context) error {
	for s.dirtyCountLocked() >= MaxResidentDirtyChunks && len(s.dirtyOrder) > 0 {
		if s.store == nil {
			return ErrDirtyCacheFull
		}
		victimIdx := s.dirtyOrder[0]
		victim, ok := s.chunks[victimIdx]
		if !ok || !victim.dirty {
			s.dirtyOrder = s.dirtyOrder[1:]
			delete(s.chunks, victimIdx)
			continue
		}
		if err := s.store.SaveChunk(ctx, victimIdx, victim.data); err != nil {
			return err
		}
		victim.dirty = false
		s.dirtyOrder = s.dirtyOrder[1:]
		delete(s.chunks, victimIdx)
	}
	return nil
}

func (s *Server) dirtyCountLocked() int {
	n := 0
	for _, c := range s.chunks {
		if c.dirty {
			n++
		}
	}
	return n
}

func (s *Server) writeSectorLocked(ctx context.Context, lba uint32, src []byte) error {
	chunkIdx := lba / uint32(ChunkSectors)
	sectorInChunk := int(lba % uint32(ChunkSectors))
	off := sectorInChunk * SectorBytes

	c, ok := s.chunks[chunkIdx]
	if !ok {
		if err := s.evictOldestDirtyIfNeededLocked(ctx); err != nil {
			return err
		}
		if c = s.takeReadChunkLocked(chunkIdx); c == nil {
			data, err := s.loadChunkDataLocked(ctx, chunkIdx)
			if err != nil {
				return err
			}
			c = &residentChunk{index: chunkIdx, data: data}
		}
		s.chunks[chunkIdx] = c
	}
	copy(c.data[off:off+SectorBytes], src)
	if !c.dirty {
		c.dirty = true
		s.dirtyOrder = append(s.dirtyOrder, chunkIdx)
	}
	return nil
}
