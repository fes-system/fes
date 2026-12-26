// SPDX-License-Identifier: GPL-3.0-or-later
package atapicd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
)

const (
	// RequiredRegionBytes is the contiguous control page, PIO ring and CD-DA ring
	// starting at FesPc386AtapiCdControlOffset (0x02000000..0x02500000).
	RequiredRegionBytes = uint32(generated.FesPc386AtapiCdControlBytes + generated.FesPc386AtapiCdRingBytes +
		generated.FesPc386AtapiCdCddaBytes)
	ringBaseOffset   = uint32(generated.FesPc386AtapiCdRingOffset - generated.FesPc386AtapiCdControlOffset)
	idlePollInterval = 500 * time.Microsecond
)

var (
	ErrInvalidRegion = errors.New("atapicd: invalid HPS window region")
	ErrInactive      = errors.New("atapicd: service is inactive")
	ErrTrayLocked    = errors.New("atapicd: ATAPI CD tray is locked by the guest OS")
	ErrAudioBusy     = errors.New("atapicd: CD-DA player did not stop before the media change")
)

// Stats records ATAPI command throughput and latency observed by Service.
type Stats struct {
	CommandCount   uint64
	MaxLatencyUS   uint64
	TotalLatencyUS uint64
}

type regionMem struct {
	buf     []byte
	barrier func()
}

func newRegionMem(buf []byte, barrier func()) (regionMem, error) {
	if len(buf) < int(RequiredRegionBytes) {
		return regionMem{}, fmt.Errorf("%w: length %d < %d", ErrInvalidRegion, len(buf), RequiredRegionBytes)
	}
	if uintptr(unsafe.Pointer(&buf[0]))%8 != 0 {
		return regionMem{}, fmt.Errorf("%w: region base not 8-byte aligned", ErrInvalidRegion)
	}
	if barrier == nil {
		barrier = func() {}
	}
	return regionMem{buf: buf[:len(buf)], barrier: barrier}, nil
}

func (r regionMem) load64(off uint32) uint64 {
	if off%8 != 0 || int(off)+8 > len(r.buf) {
		return 0
	}
	val := atomic.LoadUint64((*uint64)(unsafe.Pointer(&r.buf[off])))
	r.barrier()
	return val
}

func (r regionMem) store64(off uint32, val uint64) {
	if off%8 != 0 || int(off)+8 > len(r.buf) {
		return
	}
	r.barrier()
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&r.buf[off])), val)
	r.barrier()
}

// WindowService pumps packets and PIO ring data between Device and the FPGA
// control/ring region mapped inside the HPS DDR window.
type WindowService struct {
	device         *Device
	lastSeq        uint32
	lastHostStatus uint64
	haveHostStatus bool
	active         bool
	waitingDataOut bool
	activeCDB      [12]byte
	activeResult   CommandResult
	produced       uint32
	ringPos        uint32
	dataOutBuf     []byte
	streamBuf      [64 << 10]byte
	streamOff      int
	streamLen      int
	streamErr      *CommandResult
	cdda           cddaPump
}

func NewWindowService(device *Device) *WindowService {
	if device == nil {
		device = NewDevice()
	}
	return &WindowService{device: device}
}

func (w *WindowService) Device() *Device     { return w.device }
func (w *WindowService) LastSeq() uint32     { return w.lastSeq }
func (w *WindowService) CommandActive() bool { return w.active }

func (w *WindowService) Init(r regionMem) {
	clear(r.buf[:generated.FesPc386AtapiCdControlBytes])
	var id [256]uint16
	FillIdentifyPacket(&id)
	idBuf := r.buf[generated.FesPc386AtapiCdIdentifyOffset : generated.FesPc386AtapiCdIdentifyOffset+generated.FesPc386AtapiCdIdentifyBytes]
	for i, word := range id {
		binary.LittleEndian.PutUint16(idBuf[i*2:i*2+2], word)
	}
	w.lastSeq = 0
	w.haveHostStatus = false
	w.lastHostStatus = 0
	w.active = false
	w.waitingDataOut = false
	w.produced = 0
	w.ringPos = 0
	w.dataOutBuf = nil
	w.streamOff = 0
	w.streamLen = 0
	w.streamErr = nil
	w.cdda.reset(w.device)
	w.UpdateHostStatus(r)
}

func (w *WindowService) UpdateHostStatus(r regionMem) bool {
	state := uint64(0)
	if w.device.HasDisc() {
		state |= uint64(generated.FesPc386AtapiCdMediaPresentBit)
	}
	if w.device.TrayOpen() {
		state |= uint64(generated.FesPc386AtapiCdMediaTrayOpenBit)
	}
	val := uint64(generated.FesPc386AtapiCdMagic) | (state << 32) | (uint64(w.device.MediaGen()) << 40)
	if w.haveHostStatus && val == w.lastHostStatus {
		return false
	}
	r.store64(generated.FesPc386AtapiCdHostStatusOffset, val)
	w.lastHostStatus = val
	w.haveHostStatus = true
	return true
}

func (w *WindowService) publishFinal(r regionMem, seq uint32, res CommandResult) {
	w1 := uint64(res.ASC) | (uint64(res.ASCQ) << 8)
	r.store64(generated.FesPc386AtapiCdFinalOffset+8, w1)
	w0 := uint64(seq) |
		(uint64(res.Status) << 32) |
		(uint64(res.SenseKey&0x0f) << 40) |
		(uint64(res.ErrorFlags&0x0f) << 48)
	r.store64(generated.FesPc386AtapiCdFinalOffset, w0)
}

func (w *WindowService) copyDataToRing(ring []byte, src []byte) {
	first := generated.FesPc386AtapiCdRingBytes - w.ringPos
	if uint32(len(src)) < first {
		first = uint32(len(src))
	}
	copy(ring[w.ringPos:w.ringPos+first], src[:first])
	if uint32(len(src)) > first {
		rem := uint32(len(src)) - first
		copy(ring[:rem], src[first:first+rem])
	}
	w.ringPos = (w.ringPos + uint32(len(src))) % generated.FesPc386AtapiCdRingBytes
	w.produced += uint32(len(src))
}

func (w *WindowService) zeroDataToRing(ring []byte, count uint32) {
	first := generated.FesPc386AtapiCdRingBytes - w.ringPos
	if count < first {
		first = count
	}
	clear(ring[w.ringPos : w.ringPos+first])
	if count > first {
		rem := count - first
		clear(ring[:rem])
	}
	w.ringPos = (w.ringPos + count) % generated.FesPc386AtapiCdRingBytes
	w.produced += count
}

func (w *WindowService) pumpDataIn(r regionMem) bool {
	consWord := r.load64(generated.FesPc386AtapiCdConsumedOffset)
	consSeq := uint32(consWord >> 32)
	consumed := uint32(0)
	if consSeq == w.lastSeq {
		consumed = uint32(consWord)
	}
	total := w.activeResult.TotalBytes
	progressed := false
	if w.produced < total && w.produced >= consumed {
		ring := r.buf[ringBaseOffset : ringBaseOffset+generated.FesPc386AtapiCdRingBytes]
		copiedAny := false
		if w.activeResult.Stream != nil || w.streamErr != nil {
			for w.produced < total && (w.produced-consumed) < generated.FesPc386AtapiCdRingBytes {
				if w.streamErr != nil {
					freeRing := generated.FesPc386AtapiCdRingBytes - (w.produced - consumed)
					toZero := total - w.produced
					if freeRing < toZero {
						toZero = freeRing
					}
					if toZero == 0 {
						break
					}
					w.zeroDataToRing(ring, toZero)
					copiedAny = true
					continue
				}
				if w.streamOff >= w.streamLen {
					// Publish what is there before reading the disc again, so that a
					// core which aborts long reads never waits for a full ring.
					if copiedAny {
						break
					}
					n, errRes := w.activeResult.Stream.Fill(w.streamBuf[:])
					if errRes != nil {
						// Response already advertised TotalBytes: latch CHECK CONDITION
						// and zero-pad the remainder so pc386_atapi.sv reaches S_WAIT_FINAL0.
						w.streamErr = errRes
						continue
					}
					if n == 0 {
						break
					}
					w.streamOff = 0
					w.streamLen = n
				}
				freeRing := generated.FesPc386AtapiCdRingBytes - (w.produced - consumed)
				avail := uint32(w.streamLen - w.streamOff)
				remTotal := total - w.produced
				toCopy := freeRing
				if avail < toCopy {
					toCopy = avail
				}
				if remTotal < toCopy {
					toCopy = remTotal
				}
				if toCopy == 0 {
					break
				}
				w.copyDataToRing(ring, w.streamBuf[w.streamOff:w.streamOff+int(toCopy)])
				w.streamOff += int(toCopy)
				copiedAny = true
			}
		} else {
			inRing := w.produced - consumed
			if inRing < generated.FesPc386AtapiCdRingBytes {
				freeRing := generated.FesPc386AtapiCdRingBytes - inRing
				toCopy := total - w.produced
				if freeRing < toCopy {
					toCopy = freeRing
				}
				if toCopy > 0 {
					w.copyDataToRing(ring, w.activeResult.DataIn[w.produced:w.produced+toCopy])
					copiedAny = true
				}
			}
		}
		if copiedAny {
			prodWord := uint64(w.produced) | (uint64(w.lastSeq) << 32)
			r.store64(generated.FesPc386AtapiCdProducedOffset, prodWord)
			progressed = true
		}
	}
	if w.produced == total {
		finalRes := w.activeResult
		if w.streamErr != nil {
			finalRes = *w.streamErr
		}
		w.publishFinal(r, w.lastSeq, finalRes)
		w.active = false
		progressed = true
	}
	return progressed
}

func (w *WindowService) pumpDataOut(r regionMem) bool {
	consWord := r.load64(generated.FesPc386AtapiCdConsumedOffset)
	consSeq := uint32(consWord >> 32)
	if consSeq != w.lastSeq {
		return false
	}
	consumed := uint32(consWord)
	total := w.activeResult.TotalBytes
	progressed := false
	if consumed > w.produced && w.produced < total {
		target := consumed
		if total < target {
			target = total
		}
		toCopy := target - w.produced
		ring := r.buf[ringBaseOffset : ringBaseOffset+generated.FesPc386AtapiCdRingBytes]
		first := generated.FesPc386AtapiCdRingBytes - w.ringPos
		if toCopy < first {
			first = toCopy
		}
		copy(w.dataOutBuf[w.produced:w.produced+first], ring[w.ringPos:w.ringPos+first])
		if toCopy > first {
			rem := toCopy - first
			copy(w.dataOutBuf[w.produced+first:w.produced+toCopy], ring[:rem])
		}
		w.ringPos = (w.ringPos + toCopy) % generated.FesPc386AtapiCdRingBytes
		w.produced += toCopy
		prodWord := uint64(w.produced) | (uint64(w.lastSeq) << 32)
		r.store64(generated.FesPc386AtapiCdProducedOffset, prodWord)
		progressed = toCopy > 0
	}
	if w.produced == total {
		res := w.device.FinishDataOut(w.activeCDB, w.dataOutBuf)
		w.publishFinal(r, w.lastSeq, res)
		w.waitingDataOut = false
		w.active = false
		progressed = true
	}
	return progressed
}

// Poll processes a new ATAPI request, continues pumping active ring data and
// keeps the CD-DA ring filled.
func (w *WindowService) Poll(r regionMem) bool {
	progressed := w.pollPackets(r)
	return w.cdda.poll(r, w.device) || progressed
}

func (w *WindowService) pollPackets(r regionMem) bool {
	progressed := w.UpdateHostStatus(r)
	reqW0 := r.load64(generated.FesPc386AtapiCdRequestOffset)
	reqSeq := uint32(reqW0)
	flags := uint8(reqW0 >> 48)

	if reqSeq != w.lastSeq {
		w.lastSeq = reqSeq
		w.active = false
		w.waitingDataOut = false
		w.produced = 0
		w.ringPos = 0
		w.dataOutBuf = nil
		w.streamOff = 0
		w.streamLen = 0
		w.streamErr = nil
		r.store64(generated.FesPc386AtapiCdProducedOffset, uint64(reqSeq)<<32)

		if flags&uint8(generated.FesPc386AtapiCdReqFlagAbort) != 0 {
			w.device.ResetDevice()
			w.UpdateHostStatus(r)
			r.store64(generated.FesPc386AtapiCdResponseOffset+8, 0)
			r.store64(generated.FesPc386AtapiCdResponseOffset, uint64(reqSeq)|(uint64(generated.FesPc386AtapiCdDirNone)<<32))
			w.publishFinal(r, reqSeq, CommandResult{
				Direction: uint8(generated.FesPc386AtapiCdDirNone),
				Status:    uint8(generated.FesPc386AtapiCdStatusGood),
			})
			return true
		}

		pktLo := r.load64(generated.FesPc386AtapiCdRequestOffset + 8)
		pktHi := r.load64(generated.FesPc386AtapiCdRequestOffset + 16)
		for i := 0; i < 8; i++ {
			w.activeCDB[i] = uint8(pktLo >> (i * 8))
		}
		for i := 0; i < 4; i++ {
			w.activeCDB[8+i] = uint8(pktHi >> (i * 8))
		}
		w.activeResult = w.device.ExecutePacket(w.activeCDB)
		if w.activeResult.Stream != nil && w.activeResult.TotalBytes > 0 {
			n, errRes := w.activeResult.Stream.Fill(w.streamBuf[:])
			if errRes != nil {
				w.activeResult = *errRes
			} else {
				w.streamOff = 0
				w.streamLen = n
			}
		}
		w.UpdateHostStatus(r)

		r.store64(generated.FesPc386AtapiCdResponseOffset+8, uint64(w.activeResult.TotalBytes))
		r.store64(generated.FesPc386AtapiCdResponseOffset, uint64(reqSeq)|(uint64(w.activeResult.Direction)<<32))

		if w.activeResult.ExpectsDataOut {
			w.active = true
			w.waitingDataOut = true
			w.dataOutBuf = make([]byte, w.activeResult.TotalBytes)
			w.pumpDataOut(r)
		} else if w.activeResult.Direction == uint8(generated.FesPc386AtapiCdDirIn) && w.activeResult.TotalBytes > 0 {
			w.active = true
			w.pumpDataIn(r)
		} else {
			w.publishFinal(r, reqSeq, w.activeResult)
		}
		return true
	}

	if w.active {
		if w.waitingDataOut {
			if w.pumpDataOut(r) {
				progressed = true
			}
		} else if w.pumpDataIn(r) {
			progressed = true
		}
	}
	return progressed
}

type controlOp struct {
	insert bool
	disc   *Disc
	force  bool
	resp   chan error
}

// Service runs WindowService in a dedicated goroutine and serializes live
// disc swaps and ejects against guest packet handling.
type Service struct {
	region  regionMem
	window  *WindowService
	mu      sync.Mutex
	running bool
	hasDisc bool
	locked  bool
	stats   Stats
	opMu    sync.Mutex
	opCh    chan controlOp
	stopCh  chan struct{}
	done    chan struct{}
}

// OpenFromWindow maps the [0x02000000, 0x02500000) ATAPI CD region from win
// and starts the Service worker loop.
func OpenFromWindow(win *hpswindow.Window, initialDisc *Disc) (*Service, error) {
	if win == nil {
		return nil, hpswindow.ErrPoisoned
	}
	slice, err := win.GrantSlice(uint64(generated.FesComputerAtapiCdWindowOffset), uint64(generated.FesComputerAtapiCdWindowBytes))
	if err != nil {
		return nil, err
	}
	return Open(slice, win.Barrier, initialDisc)
}

// Open initializes the ATAPI CD control page on region and starts the worker goroutine.
func Open(region []byte, barrier func(), initialDisc *Disc) (*Service, error) {
	reg, err := newRegionMem(region, barrier)
	if err != nil {
		return nil, err
	}
	dev := NewDevice()
	dev.EjectDisc()
	if initialDisc != nil {
		dev.InsertDisc(initialDisc)
	}
	ws := NewWindowService(dev)
	ws.Init(reg)

	s := &Service{
		region:  reg,
		window:  ws,
		running: true,
		hasDisc: dev.HasDisc(),
		locked:  dev.Locked(),
		opCh:    make(chan controlOp),
		stopCh:  make(chan struct{}),
		done:    make(chan struct{}),
	}
	go s.workerMain()
	return s, nil
}

func (s *Service) handleOp(op controlOp) {
	if !op.force && s.window.Device().Locked() {
		if op.disc != nil {
			_ = op.disc.Close()
		}
		s.mu.Lock()
		s.hasDisc = s.window.Device().HasDisc()
		s.locked = s.window.Device().Locked()
		s.mu.Unlock()
		op.resp <- ErrTrayLocked
		return
	}
	if !s.window.cdda.stop(s.region, s.window.Device()) {
		if op.disc != nil {
			_ = op.disc.Close()
		}
		op.resp <- ErrAudioBusy
		return
	}
	if op.insert {
		s.window.Device().InsertDisc(op.disc)
	} else {
		s.window.Device().EjectDisc()
	}
	s.window.UpdateHostStatus(s.region)
	s.mu.Lock()
	s.hasDisc = s.window.Device().HasDisc()
	s.locked = s.window.Device().Locked()
	s.mu.Unlock()
	op.resp <- nil
}

func (s *Service) workerMain() {
	defer close(s.done)
	lastSeq := s.window.LastSeq()
	idleSpins := 0

	for {
		select {
		case <-s.stopCh:
			return
		case op := <-s.opCh:
			s.handleOp(op)
			idleSpins = 0
			continue
		default:
		}

		t0 := time.Now()
		progressed := s.window.Poll(s.region)
		seqAfter := s.window.LastSeq()
		newCmd := seqAfter != lastSeq
		lastSeq = seqAfter

		hasDiscNow := s.window.Device().HasDisc()
		lockedNow := s.window.Device().Locked()
		s.mu.Lock()
		changed := newCmd || hasDiscNow != s.hasDisc || lockedNow != s.locked
		if changed {
			s.hasDisc = hasDiscNow
			s.locked = lockedNow
			if newCmd {
				dtUS := uint64(time.Since(t0).Microseconds())
				s.stats.CommandCount++
				s.stats.TotalLatencyUS += dtUS
				if dtUS > s.stats.MaxLatencyUS {
					s.stats.MaxLatencyUS = dtUS
				}
			}
		}
		s.mu.Unlock()

		if progressed || s.window.CommandActive() {
			idleSpins = 0
			continue
		}
		if idleSpins < 64 {
			idleSpins++
			runtime.Gosched()
			continue
		}
		timer := time.NewTimer(idlePollInterval)
		select {
		case <-s.stopCh:
			timer.Stop()
			return
		case op := <-s.opCh:
			timer.Stop()
			s.handleOp(op)
			idleSpins = 0
		case <-timer.C:
		}
	}
}

func (s *Service) runControl(op controlOp) error {
	if s == nil {
		if op.disc != nil {
			_ = op.disc.Close()
		}
		return ErrInactive
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	running := s.running
	stopCh := s.stopCh
	done := s.done
	s.mu.Unlock()
	if !running || stopCh == nil || done == nil {
		if op.disc != nil {
			_ = op.disc.Close()
		}
		return ErrInactive
	}
	op.resp = make(chan error, 1)
	select {
	case <-stopCh:
		if op.disc != nil {
			_ = op.disc.Close()
		}
		return ErrInactive
	case <-done:
		if op.disc != nil {
			_ = op.disc.Close()
		}
		return ErrInactive
	case s.opCh <- op:
	}
	select {
	case err := <-op.resp:
		return err
	case <-done:
		if op.disc != nil {
			_ = op.disc.Close()
		}
		return ErrInactive
	}
}

// InsertDisc hot-swaps a Disc into the drive, failing with ErrTrayLocked if the
// guest locked the medium and force is false.
func (s *Service) InsertDisc(disc *Disc, force bool) error {
	if disc == nil {
		return errors.New("atapicd: missing disc")
	}
	return s.runControl(controlOp{insert: true, disc: disc, force: force})
}

// EjectDisc ejects the active Disc, failing with ErrTrayLocked if locked and !force.
func (s *Service) EjectDisc(force bool) error {
	return s.runControl(controlOp{force: force})
}

// Stop halts the worker loop, ejects/closes the active Disc, and clears running state.
func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	stopCh := s.stopCh
	done := s.done
	s.mu.Unlock()

	close(stopCh)
	if done != nil {
		<-done
	}
	s.mu.Lock()
	_ = s.window.Device().Close()
	s.hasDisc = false
	s.locked = false
	s.mu.Unlock()
}

func (s *Service) Running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Service) HasDisc() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasDisc
}

func (s *Service) IsLocked() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.locked
}

func (s *Service) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}
