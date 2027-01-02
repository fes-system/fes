// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
)

const (
	sessionScanoutDefaultTimeout  = time.Second
	sessionScanoutDefaultMaxPolls = 512
	sessionScanoutStatusDMAReject = uint32(0x00000100)
	sessionScanoutStatusRetired   = uint32(0x80000000)
)

// SessionScanoutIO accesses the 32-bit CSRs of the DE25 scanout peripheral.
type SessionScanoutIO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

// SessionScanoutConfig binds an active fes_de25_scanout endpoint to a fixed
// 2-slot HPS scanout memory grant and generation.
type SessionScanoutConfig struct {
	IO          SessionScanoutIO
	BuildID     [4]uint32
	GrantBase   uint64
	GrantSpan   uint32
	Generation  uint64
	OrderStores func()
	Now         func() time.Time
	Yield       func()
	Timeout     time.Duration
	MaxPolls    uint32
	// Output, when set, gives the session its refresh rate.
	Output *OutputRefresh
}

// SessionScanoutInfo captures one coherent hardware snapshot from fes_de25_scanout.
type SessionScanoutInfo = prshell.SessionScanoutInfo

// SessionScanout drives in-core DE25 CPU-HDMI frame submissions over the
// fes_de25_scanout Avalon-MM CSR aperture without touching the GP mailbox.
type SessionScanout struct {
	mu            sync.Mutex
	cfg           SessionScanoutConfig
	displayedSlot uint8
	queued        bool
	queuedSlot    uint8
	submittedSeq  uint32
	displayedSeq  uint32
	snapshotSeq   uint32
	started       bool
	stopped       bool
	faulted       bool
}

// CheckSessionIdentity validates the live scanout BUILD_ID before a
// direct-mailbox core opens the data bridge or writes its loader.
func CheckSessionIdentity(io SessionScanoutIO, build [4]uint32) error {
	if io == nil || build == ([4]uint32{}) {
		return ErrReaderArgument
	}
	checks := []struct {
		offset uint32
		want   uint32
	}{
		{cg.FesDe25ScanoutIdOffset, cg.FesDe25ScanoutIdentity},
		{cg.FesDe25ScanoutVersionOffset, cg.FesDe25ScanoutVersion},
		{cg.FesDe25ScanoutBuildId0Offset, build[0]},
		{cg.FesDe25ScanoutBuildId1Offset, build[1]},
		{cg.FesDe25ScanoutBuildId2Offset, build[2]},
		{cg.FesDe25ScanoutBuildId3Offset, build[3]},
	}
	for _, ch := range checks {
		got, err := io.Read32(ch.offset)
		if err != nil {
			return err
		}
		if got != ch.want {
			return fmt.Errorf("%w: register %#x got %#x want %#x", ErrReaderIdentity, ch.offset, got, ch.want)
		}
	}
	return nil
}

// OpenSessionScanout validates the hardware scanout peripheral identity,
// build ID, grant alignment, and initial fault-free status.
func OpenSessionScanout(cfg SessionScanoutConfig) (*SessionScanout, error) {
	if cfg.IO == nil || cfg.Now == nil || cfg.Yield == nil {
		return nil, ErrReaderArgument
	}
	if cfg.Generation == 0 || cfg.GrantSpan != cg.FesDe25ScanoutAllocationBytes ||
		cfg.GrantBase == 0 || cfg.GrantBase%uint64(cg.FesDe25ScanoutGrantAlignment) != 0 {
		return nil, ErrReaderArgument
	}
	if cfg.BuildID == ([4]uint32{}) {
		return nil, ErrReaderArgument
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = sessionScanoutDefaultTimeout
	}
	if cfg.MaxPolls == 0 {
		cfg.MaxPolls = sessionScanoutDefaultMaxPolls
	}

	if err := CheckSessionIdentity(cfg.IO, cfg.BuildID); err != nil {
		return nil, err
	}

	status, err := cfg.IO.Read32(cg.FesDe25ScanoutStatusOffset)
	if err != nil {
		return nil, err
	}
	if status&(cg.FesDe25ScanoutStatusFault|cg.FesDe25ScanoutStatusClockFault|sessionScanoutStatusDMAReject|sessionScanoutStatusRetired) != 0 {
		return nil, fmt.Errorf("%w: scanout faulted on open (status=%#x)", ErrReaderProtocol, status)
	}

	s := &SessionScanout{cfg: cfg}
	if status&cg.FesDe25ScanoutStatusConfigured != 0 {
		s.started = true
		info, err := s.snapshotLocked()
		if err != nil {
			return nil, err
		}
		if info.Faulted {
			return nil, fmt.Errorf("%w: scanout snapshot faulted on open", ErrReaderProtocol)
		}
		if !info.Enabled && !info.Quiesced {
			return nil, fmt.Errorf("%w: scanout not drained on open", ErrReaderProtocol)
		}
		s.displayedSlot = info.DisplayedSlot
		s.displayedSeq = info.DisplayedSequence
		s.submittedSeq = info.AcceptedSequence
		if info.DisplayedSequence > s.submittedSeq {
			s.submittedSeq = info.DisplayedSequence
		}
		s.started = info.Enabled
	}
	if cfg.Output != nil {
		if err := cfg.Output.adopt(s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// BackSlot returns the spare slot (displayedSlot ^ 1) safe for CPU rendering.
func (s *SessionScanout) BackSlot() uint8 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.displayedSlot ^ 1
}

// Publish submits slot to fes_de25_scanout and waits until the frame becomes
// the active displayed frame (respecting ctx and configured Timeout/MaxPolls).
func (s *SessionScanout) Publish(ctx context.Context, slot uint8) (SessionScanoutInfo, error) {
	return s.publish(ctx, slot, false)
}

// Queue returns once the hardware accepts the frame. The producer may
// prepare source pixels, but must call WaitDisplayed before accessing
// either scanout slot again.
func (s *SessionScanout) Queue(ctx context.Context, slot uint8) (SessionScanoutInfo, error) {
	return s.publish(ctx, slot, true)
}

// WaitDisplayed completes a queued flip before either buffer is reused.
func (s *SessionScanout) WaitDisplayed(ctx context.Context) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.faulted {
		return 0, ErrReaderRetired
	}
	if s.queued {
		_, err := s.waitLocked(ctx, s.queuedSlot, false, s.cfg.Now())
		if err != nil {
			return 0, err
		}
	}
	return s.displayedSeq, nil
}

func (s *SessionScanout) publish(ctx context.Context, slot uint8, queue bool) (SessionScanoutInfo, error) {
	if s == nil {
		return SessionScanoutInfo{}, ErrReaderArgument
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SessionScanoutInfo{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.faulted {
		return SessionScanoutInfo{}, ErrReaderRetired
	}
	if s.queued {
		return SessionScanoutInfo{}, fmt.Errorf("%w: previous flip still queued", ErrReaderProtocol)
	}
	if slot > 1 || slot != (s.displayedSlot^1) {
		return SessionScanoutInfo{}, fmt.Errorf("%w: invalid back slot %d (displayed %d)", ErrReaderProtocol, slot, s.displayedSlot)
	}
	if s.submittedSeq == math.MaxUint32 {
		return SessionScanoutInfo{}, ErrReaderLimit
	}

	if s.cfg.OrderStores != nil {
		s.cfg.OrderStores()
	}

	seq := s.submittedSeq + 1
	submitStart := s.cfg.Now()

	// Ensure any previously queued submit has finished before staging a new one.
	if s.started {
		for poll := uint32(0); ; poll++ {
			info, err := s.snapshotLocked()
			if err != nil {
				s.faulted = true
				return SessionScanoutInfo{}, err
			}
			if info.Faulted {
				s.faulted = true
				return SessionScanoutInfo{}, fmt.Errorf("%w: scanout faulted (errors=%#x)", ErrReaderProtocol, info.HardwareErrors)
			}
			if !info.Pending && info.DisplayedSequence == s.submittedSeq {
				s.displayedSeq = info.DisplayedSequence
				s.displayedSlot = info.DisplayedSlot
				if slot != (s.displayedSlot ^ 1) {
					return SessionScanoutInfo{}, fmt.Errorf("%w: slot ownership changed (%d vs %d)", ErrReaderProtocol, slot, s.displayedSlot^1)
				}
				break
			}
			if err := s.checkDeadlineLocked(ctx, submitStart, poll); err != nil {
				s.faulted = true
				return SessionScanoutInfo{}, err
			}
			s.cfg.Yield()
		}
	}

	writes := []struct {
		offset uint32
		value  uint32
	}{
		{cg.FesDe25ScanoutGrantLoOffset, uint32(s.cfg.GrantBase)},
		{cg.FesDe25ScanoutGrantHiOffset, uint32(s.cfg.GrantBase >> 32)},
		{cg.FesDe25ScanoutGrantSpanOffset, s.cfg.GrantSpan},
		{cg.FesDe25ScanoutGenerationLoOffset, uint32(s.cfg.Generation)},
		{cg.FesDe25ScanoutGenerationHiOffset, uint32(s.cfg.Generation >> 32)},
		{cg.FesDe25ScanoutSequenceOffset, seq},
		{cg.FesDe25ScanoutSlotOffset, uint32(slot)},
		{cg.FesDe25ScanoutCommandOffset, cg.FesDe25ScanoutCommandSubmit},
	}
	if err := s.batch(func(io SessionScanoutIO) error {
		for _, w := range writes {
			if err := io.Write32(w.offset, w.value); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		s.faulted = true
		return SessionScanoutInfo{}, err
	}
	afterSubmit := s.cfg.Now()
	submitUS := durationMicros(afterSubmit.Sub(submitStart))

	s.submittedSeq = seq
	s.started = true

	info, err := s.waitLocked(ctx, slot, queue, submitStart)
	if err == nil {
		info.SubmitUS = submitUS
		info.ScanoutWaitUS = durationMicros(s.cfg.Now().Sub(afterSubmit))
	}
	return info, err
}

func (s *SessionScanout) waitLocked(ctx context.Context, slot uint8, queue bool, submitStart time.Time) (SessionScanoutInfo, error) {
	seq := s.submittedSeq
	for poll := uint32(0); ; poll++ {
		info, err := s.snapshotLocked()
		if err != nil {
			s.faulted = true
			return SessionScanoutInfo{}, err
		}
		if info.Faulted {
			s.faulted = true
			return SessionScanoutInfo{}, fmt.Errorf("%w: scanout faulted after submit (errors=%#x)", ErrReaderProtocol, info.HardwareErrors)
		}
		if info.DisplayedSequence == seq && !info.Pending && info.DisplayedSlot == slot {
			s.queued = false
			s.displayedSeq = seq
			s.displayedSlot = slot
			return info, nil
		}
		if queue && info.Configured && info.Pending && info.AcceptedSequence == seq {
			s.queued = true
			s.queuedSlot = slot
			return info, nil
		}
		if err := s.checkDeadlineLocked(ctx, submitStart, poll); err != nil {
			s.faulted = true
			return SessionScanoutInfo{}, err
		}
		s.cfg.Yield()
	}
}

// Poll returns the latest hardware snapshot from fes_de25_scanout.
func (s *SessionScanout) Poll(ctx context.Context) (SessionScanoutInfo, error) {
	if s == nil {
		return SessionScanoutInfo{}, ErrReaderArgument
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SessionScanoutInfo{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return SessionScanoutInfo{}, ErrReaderRetired
	}
	return s.snapshotLocked()
}

// Stop issues COMMAND_STOP and waits until the scanout reader reports DRAINED
// without fault or pending traffic.
func (s *SessionScanout) Stop(ctx context.Context) error {
	if s == nil {
		return ErrReaderArgument
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	start := s.cfg.Now()
	if err := s.cfg.IO.Write32(cg.FesDe25ScanoutCommandOffset, cg.FesDe25ScanoutCommandStop); err != nil {
		s.faulted = true
		return err
	}
	for poll := uint32(0); ; poll++ {
		status, err := s.cfg.IO.Read32(cg.FesDe25ScanoutStatusOffset)
		if err != nil {
			s.faulted = true
			return err
		}
		if status&(cg.FesDe25ScanoutStatusFault|cg.FesDe25ScanoutStatusClockFault) != 0 {
			s.faulted = true
			return fmt.Errorf("%w: scanout faulted during stop (status=%#x)", ErrReaderProtocol, status)
		}
		drainMask := cg.FesDe25ScanoutStatusDrained | cg.FesDe25ScanoutStatusPending | cg.FesDe25ScanoutStatusRunning
		if status&drainMask == cg.FesDe25ScanoutStatusDrained {
			s.stopped = true
			return nil
		}
		if err := s.checkDeadlineLocked(ctx, start, poll); err != nil {
			s.faulted = true
			return err
		}
		s.cfg.Yield()
	}
}

func (s *SessionScanout) checkDeadlineLocked(ctx context.Context, start time.Time, poll uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if poll+1 >= s.cfg.MaxPolls {
		return ErrReaderLimit
	}
	now := s.cfg.Now()
	if now.Before(start) || now.Sub(start) >= s.cfg.Timeout {
		return ErrReaderLimit
	}
	return nil
}

// A batch contains a fixed number of register accesses. Keep all polling,
// deadline checks and yields outside the mapping guard.
func (s *SessionScanout) batch(use func(SessionScanoutIO) error) error {
	if io, ok := s.cfg.IO.(interface {
		WithScanoutBatch(func(SessionScanoutIO) error) error
	}); ok {
		return io.WithScanoutBatch(use)
	}
	return use(s.cfg.IO)
}

func (s *SessionScanout) snapshotLocked() (SessionScanoutInfo, error) {
	var info SessionScanoutInfo
	err := s.batch(func(io SessionScanoutIO) error {
		var err error
		info, err = s.readSnapshot(io)
		return err
	})
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	return info, nil
}

func (s *SessionScanout) readSnapshot(io SessionScanoutIO) (SessionScanoutInfo, error) {
	if err := io.Write32(cg.FesDe25ScanoutCommandOffset, cg.FesDe25ScanoutCommandSnapshot); err != nil {
		return SessionScanoutInfo{}, err
	}
	serial, err := io.Read32(cg.FesDe25ScanoutSnapshotSerialOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	if serial <= s.snapshotSeq {
		return SessionScanoutInfo{}, fmt.Errorf("%w: scanout snapshot serial did not advance (%d <= %d)", ErrReaderProtocol, serial, s.snapshotSeq)
	}
	s.snapshotSeq = serial

	status, err := io.Read32(cg.FesDe25ScanoutSnapshotStatusOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	genLo, err := io.Read32(cg.FesDe25ScanoutSnapshotGenerationLoOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	genHi, err := io.Read32(cg.FesDe25ScanoutSnapshotGenerationHiOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	accSeq, err := io.Read32(cg.FesDe25ScanoutSnapshotAcceptedSequenceOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	dispSeq, err := io.Read32(cg.FesDe25ScanoutSnapshotDisplayedSequenceOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	slotsWord, err := io.Read32(cg.FesDe25ScanoutSnapshotSlotsOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	grantLo, err := io.Read32(cg.FesDe25ScanoutSnapshotGrantLoOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	grantSpan, err := io.Read32(cg.FesDe25ScanoutSnapshotGrantSpanOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	hwErrs, err := io.Read32(cg.FesDe25ScanoutSnapshotErrorsOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}
	underflows, err := io.Read32(cg.FesDe25ScanoutSnapshotUnderflowsOffset)
	if err != nil {
		return SessionScanoutInfo{}, err
	}

	gen := uint64(genHi)<<32 | uint64(genLo)
	if s.started && status&cg.FesDe25ScanoutStatusConfigured != 0 {
		if gen != s.cfg.Generation {
			return SessionScanoutInfo{}, fmt.Errorf("%w: snapshot generation mismatch (%d != %d)", ErrReaderIdentity, gen, s.cfg.Generation)
		}
		if grantLo != uint32(s.cfg.GrantBase) || grantSpan != s.cfg.GrantSpan {
			return SessionScanoutInfo{}, fmt.Errorf("%w: snapshot grant mismatch (%#x/%#x != %#x/%#x)", ErrReaderIdentity, grantLo, grantSpan, uint32(s.cfg.GrantBase), s.cfg.GrantSpan)
		}
	}

	dispSlot := uint8((slotsWord >> cg.FesDe25ScanoutDisplayedSlotShift) & cg.FesDe25ScanoutSlotMask)
	return SessionScanoutInfo{
		Configured:        status&cg.FesDe25ScanoutStatusConfigured != 0,
		Enabled:           status&cg.FesDe25ScanoutStatusRunning != 0,
		Pending:           status&cg.FesDe25ScanoutStatusPending != 0,
		Quiesced:          status&cg.FesDe25ScanoutStatusDrained != 0,
		Faulted:           status&(cg.FesDe25ScanoutStatusFault|cg.FesDe25ScanoutStatusClockFault|sessionScanoutStatusDMAReject|sessionScanoutStatusRetired) != 0 || hwErrs != 0,
		DisplayReady:      status&cg.FesDe25ScanoutStatusDisplayReady != 0,
		AcceptedSequence:  accSeq,
		DisplayedSequence: dispSeq,
		DisplayedSlot:     dispSlot,
		Underflows:        underflows,
		HardwareErrors:    hwErrs,
	}, nil
}

func durationMicros(d time.Duration) uint32 {
	if d <= 0 {
		return 0
	}
	us := d / time.Microsecond
	if us > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(us)
}

var _ = errors.Is
