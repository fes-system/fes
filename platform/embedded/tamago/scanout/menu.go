// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/embeddedcontrol"
	g "github.com/fes-system/fes/platform/embedded/tamago/embeddedcontrol/generated"
)

const (
	MenuWriteRows          = 16
	MenuDirectBandRows     = 360
	MenuControlABI  uint32 = 0x10203043
	MenuArenaBytes  uint64 = 8 << 20
	menuSlotBytes   uint64 = 4 << 20
	menuCommand     uint32 = 0x80
	menuExpectLo    uint32 = 0x84
	menuSequence    uint32 = 0x8c
	menuSlot        uint32 = 0x90
	menuStatus      uint32 = 0x94
	menuResultLo    uint32 = 0x98
	menuBase        uint32 = 0xb0
	menuReady       uint32 = 1
	menuRunning     uint32 = 2
	menuSubmitReady uint32 = 4
	menuStopped     uint32 = 8
	menuFault       uint32 = 16
	menuDisabled    uint32 = 32
)

// DirectMenuMemory is an optional Memory extension exposing direct pointers
// to the active menu slot (and optional shadow mirror) so parallel worker CPUs
// can convert bands directly while still bracketing every band with Owns().
type DirectMenuMemory interface {
	Memory
	DirectSlot(slot uint32) (dstBase uintptr, mirrorBase uintptr, size uint64, ok bool)
	RecordDirectWrite(slot uint32, bytes uint64) error
}

// MenuHooks are trusted platform services for one already enabled read scope.
// Memory is an exclusive boot-pinned, uncached 8 MiB reservation. Owns checks
// the secure platform owner and mappings before/after every I/O and CPU copy;
// it must still work after this endpoint disables. No hook may release Memory.
// This driver supplies no boot, bridge, physical mapping or HDMI admission.
type MenuHooks struct {
	IO            embeddedcontrol.IO
	Memory        Memory
	Owns          func() error
	BandConverter RGBABandConverter
}

// MenuFrame observes a complete scanned frame within the still-owned scope.
// The old slot may then be updated by this presenter. It is no allocation
// release, all-master drain or physical HDMI/link receipt.
type MenuFrame struct {
	Generation                            uint64
	Sequence, Submitted, Slot, Underflows uint32
}

// MenuLimits bounds CPU copy/publication separately from endpoint I/O. The
// complete spare-slot copy and platform integrity check share one publication
// budget; neither that work nor the subsequent wait may reset its own deadline.
type MenuLimits struct {
	ReaderLimits
	PublicationTimeout time.Duration
}

func (l MenuLimits) Validate() error {
	if l.Now == nil || l.Yield == nil || l.Timeout <= 0 || l.Timeout > time.Second || l.MaxPolls == 0 || l.MaxPolls > 512 ||
		l.PublicationTimeout <= 0 || l.PublicationTimeout > 4*time.Second {
		return ErrReaderArgument
	}
	return nil
}

type MenuFailure struct {
	Cause            error
	Operation, Stage string
	CommandAttempted bool
	CopiedBytes      uint64
	Polls, Flags     uint32
	Last             MenuFrame
}

func (f *MenuFailure) Error() string {
	return fmt.Sprintf("%s at %s (flags=%x, last=%+v): %v", f.Operation, f.Stage, f.Flags, f.Last, f.Cause)
}
func (f *MenuFailure) Unwrap() error { return f.Cause }

// MenuPresenter copies only the spare slot and submits each sequence once.
// It never exposes the mapped arena or replays an uncertain operation. Keep
// the presenter and its platform allocation rooted until reboot on all paths.
type MenuPresenter struct {
	self                       *MenuPresenter
	hooks                      MenuHooks
	want                       embeddedcontrol.Identity
	generation                 uint64
	limits                     MenuLimits
	context                    context.Context
	surfaces                   [2]*Surface
	operation                  *menuOperation
	active                     atomic.Bool
	retired, started           bool
	sequence, slot, underflows uint32
}

type menuOperation struct {
	m                  *MenuPresenter
	ctx                context.Context
	start, last        time.Time
	timeout            time.Duration
	copyTime, ownsTime time.Duration
	failure            MenuFailure
}
type menuMemory struct {
	m    *MenuPresenter
	slot uint32
}

func (v menuMemory) Size() uint64 { return menuSlotBytes }
func (v menuMemory) Write(offset uint64, data []byte) error {
	o := v.m.operation
	if o == nil || offset > menuSlotBytes || uint64(len(data)) > menuSlotBytes-offset {
		return ErrReaderArgument
	}
	if err := o.check(); err != nil {
		return err
	}
	if err := v.m.hooks.Memory.Write(uint64(v.slot)*menuSlotBytes+offset, data); err != nil {
		return err
	}
	o.failure.CopiedBytes += uint64(len(data))
	return o.check()
}
func (v menuMemory) Publish() error {
	o := v.m.operation
	if o == nil {
		return ErrReaderArgument
	}
	var err error
	if o.selfCheckedBatch() {
		err = o.checkMeta()
	} else {
		err = o.check()
	}
	if err != nil {
		return err
	}
	o.copyTime = o.last.Sub(o.start)
	o.failure.Stage = "publish"
	if err := v.m.hooks.Memory.Publish(); err != nil {
		return err
	}
	if o.selfCheckedBatch() {
		return o.checkMeta()
	}
	return o.check()
}

// NewMenuPresenter validates the compiled bus base, geometry and live reader.
// The platform has already enabled this generation and pinned both slots.
// Its reservation remains owned even when construction fails.
func NewMenuPresenter(ctx context.Context, hooks MenuHooks, want embeddedcontrol.Identity, generation uint64, base uint32, limits MenuLimits) (*MenuPresenter, error) {
	if ctx == nil || hooks.IO == nil || hooks.Memory == nil || hooks.Owns == nil ||
		hooks.Memory.Size() != MenuArenaBytes || want.ABI != MenuControlABI || want.Build == ([4]uint32{}) || generation == 0 ||
		base == 0 || base&((2<<20)-1) != 0 || uint64(base)+MenuArenaBytes > 1<<32 ||
		limits.Validate() != nil {
		return nil, ErrReaderArgument
	}
	m := &MenuPresenter{hooks: hooks, want: want, generation: generation, limits: limits, context: ctx}
	m.self = m
	for slot := range m.surfaces {
		surface, err := newSurface(1280, 720, 5120, menuMemory{m, uint32(slot)}, MenuWriteRows)
		if err != nil {
			return nil, err
		}
		m.surfaces[slot] = surface
	}
	o, err := m.begin(ctx, "menu-open")
	if err != nil {
		return nil, err
	}
	defer func() { m.operation = nil; m.active.Store(false) }()
	if err = o.owner(); err != nil {
		return nil, o.failed(err)
	}
	o.failure.Stage = "geometry"
	for i, w := range []uint32{base, uint32(MenuArenaBytes), 5120, 1280, 720, 0x31534d46, 1} {
		v, e := o.Read32(menuBase + uint32(i)*4)
		if e != nil {
			return nil, o.failed(e)
		}
		if v != w {
			return nil, o.failed(ErrReaderIdentity)
		}
	}
	s, flags, err := o.snapshot()
	if err != nil {
		return nil, o.failed(err)
	}
	if flags&menuReady == 0 || flags&(menuRunning|menuFault|menuDisabled) != 0 || s.Generation >= generation || s.Submitted == math.MaxUint32 {
		return nil, o.failed(ErrReaderProtocol)
	}
	if err = o.owner(); err != nil {
		return nil, o.failed(err)
	}
	m.sequence = s.Submitted
	m.underflows = s.Underflows
	return m, nil
}
func (m *MenuPresenter) begin(ctx context.Context, name string) (*menuOperation, error) {
	if m == nil || m.self != m || ctx == nil {
		return nil, ErrReaderArgument
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.active.CompareAndSwap(false, true) {
		return nil, ErrReaderBusy
	}
	if m.retired {
		m.active.Store(false)
		return nil, ErrReaderRetired
	}
	now := m.limits.Now()
	o := &menuOperation{m: m, ctx: ctx, start: now, last: now, timeout: m.limits.Timeout, failure: MenuFailure{Operation: name}}
	m.operation = o
	return o, nil
}
func (o *menuOperation) failed(err error) error {
	o.m.retired = true
	o.failure.Cause = err
	f := o.failure
	return &f
}
func (o *menuOperation) checkMeta() error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if err := o.m.context.Err(); err != nil {
		return err
	}
	if err := o.checkTime(); err != nil {
		return err
	}
	if o.m.hooks.Memory.Size() != MenuArenaBytes {
		return ErrReaderIdentity
	}
	return nil
}

func (o *menuOperation) selfCheckedBatch() bool {
	sc, ok := o.m.hooks.IO.(interface {
		SelfCheckedBatch() bool
	})
	return ok && sc.SelfCheckedBatch()
}

func (o *menuOperation) check() error {
	if err := o.checkMeta(); err != nil {
		return err
	}
	before := o.last
	if err := o.m.hooks.Owns(); err != nil {
		return err
	}
	// A platform callback can cancel the operation or take time itself.
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if err := o.m.context.Err(); err != nil {
		return err
	}
	err := o.checkTime()
	o.ownsTime += o.last.Sub(before)
	return err
}

func (o *menuOperation) checkTime() error {
	now := o.m.limits.Now()
	if now.Before(o.last) {
		return fmt.Errorf("%w: clock moved backwards by %s", ErrReaderLimit, o.last.Sub(now))
	}
	if elapsed := now.Sub(o.start); elapsed >= o.timeout {
		return fmt.Errorf("%w: %s deadline %s, elapsed %s, copy %s, ownership %s, copied %d bytes, polls %d", ErrReaderLimit, o.failure.Stage, o.timeout, elapsed, o.copyTime, o.ownsTime, o.failure.CopiedBytes, o.failure.Polls)
	}
	o.last = now
	return nil
}

// Change phase only after the old deadline, ownership and cancellation checks
// pass. Keep the last clock sample so a phase boundary cannot hide regression.
func (o *menuOperation) phase(timeout time.Duration) error {
	var err error
	if o.selfCheckedBatch() {
		err = o.checkMeta()
	} else {
		err = o.check()
	}
	if err != nil {
		return err
	}
	o.start, o.timeout = o.last, timeout
	o.ownsTime = 0
	return nil
}
func (o *menuOperation) Read32(offset uint32) (uint32, error) {
	if err := o.check(); err != nil {
		return 0, err
	}
	v, err := o.m.hooks.IO.Read32(offset)
	if err != nil {
		return 0, err
	}
	return v, o.check()
}
func (o *menuOperation) Write32(offset, value uint32) error {
	if err := o.check(); err != nil {
		return err
	}
	if err := o.m.hooks.IO.Write32(offset, value); err != nil {
		return err
	}
	return o.check()
}

// readGroup obtains one bounded read-only observation. A live platform may
// bracket the whole group with its ownership check. All command writes still
// use Write32 and have separate before/after checks.
func (o *menuOperation) readGroup(offsets, values []uint32) error {
	if batch, ok := o.m.hooks.IO.(interface {
		Read32Batch([]uint32, []uint32) error
	}); ok {
		selfChecked := o.selfCheckedBatch()
		if selfChecked {
			if err := o.checkMeta(); err != nil {
				return err
			}
			before := o.last
			if err := batch.Read32Batch(offsets, values); err != nil {
				return err
			}
			if err := o.checkMeta(); err != nil {
				return err
			}
			o.ownsTime += o.last.Sub(before)
			return nil
		}
		if err := o.check(); err != nil {
			return err
		}
		if err := batch.Read32Batch(offsets, values); err != nil {
			return err
		}
		return o.check()
	}
	for i, off := range offsets {
		v, err := o.Read32(off)
		if err != nil {
			return err
		}
		values[i] = v
	}
	return nil
}

func menuOwnerOffsets() [13]uint32 {
	return [13]uint32{0, 4, 8, 12, 16, 20, 24,
		g.FesEmbeddedRegGenerationLo, g.FesEmbeddedRegGenerationHi, g.FesEmbeddedRegStatus,
		g.FesEmbeddedRegGenerationLo, g.FesEmbeddedRegGenerationHi, g.FesEmbeddedRegStatus}
}

func menuSnapshotOffsets() [7]uint32 {
	return [7]uint32{menuStatus, menuResultLo, menuResultLo + 4, menuResultLo + 8, menuResultLo + 12, menuResultLo + 16, menuResultLo + 20}
}

func (o *menuOperation) hasRead32Batch() bool {
	_, ok := o.m.hooks.IO.(interface {
		Read32Batch([]uint32, []uint32) error
	})
	return ok
}

func (o *menuOperation) checkOwnerValues(values []uint32) error {
	o.failure.Stage = "owner"
	want := [...]uint32{g.FesEmbeddedMagic, g.FesEmbeddedVersion, o.m.want.ABI,
		o.m.want.Build[0], o.m.want.Build[1], o.m.want.Build[2], o.m.want.Build[3]}
	for i, w := range want {
		if values[i] != w {
			return ErrReaderIdentity
		}
	}
	// Pending traffic normally changes while scanning. Verify stable ownership,
	// not a whole-endpoint double snapshot which would reject normal progress.
	for i := len(want); i < len(values); i += 3 {
		lo, hi, flags := values[i], values[i+1], values[i+2]
		if uint64(hi)<<32|uint64(lo) != o.m.generation {
			return ErrReaderIdentity
		}
		if flags != g.FesEmbeddedStatusEnabled {
			return ErrReaderProtocol
		}
	}
	return nil
}

func (o *menuOperation) owner() error {
	o.failure.Stage = "owner"
	offsets := menuOwnerOffsets()
	var values [len(offsets)]uint32
	if err := o.readGroup(offsets[:], values[:]); err != nil {
		return err
	}
	return o.checkOwnerValues(values[:])
}

func (o *menuOperation) parseSnapshotValues(raw []uint32) (s MenuFrame, flags uint32, err error) {
	o.failure.Stage = "snapshot"
	flags = raw[0]
	o.failure.Flags = flags
	values := raw[1:]
	s = MenuFrame{Generation: uint64(values[1])<<32 | uint64(values[0]), Sequence: values[3], Submitted: values[2], Slot: values[5], Underflows: values[4]}
	o.failure.Last = s
	if flags&^uint32(63) != 0 || flags&(menuFault|menuDisabled) != 0 || values[5] > 1 || values[3] > values[2] ||
		flags&menuReady != 0 && flags&menuRunning != 0 || flags&menuSubmitReady != 0 && flags&menuRunning == 0 ||
		flags&menuStopped != 0 && flags&menuRunning != 0 {
		err = ErrReaderProtocol
	}
	return
}

func (o *menuOperation) snapshot() (s MenuFrame, flags uint32, err error) {
	o.failure.Stage = "snapshot"
	offsets := menuSnapshotOffsets()
	var raw [len(offsets)]uint32
	if err = o.readGroup(offsets[:], raw[:]); err != nil {
		return
	}
	return o.parseSnapshotValues(raw[:])
}

func (o *menuOperation) ownerAndSnapshot() (s MenuFrame, flags uint32, err error) {
	o.failure.Stage = "owner"
	ownerOff := menuOwnerOffsets()
	snapOff := menuSnapshotOffsets()
	var offsets [len(ownerOff) + len(snapOff)]uint32
	var values [len(ownerOff) + len(snapOff)]uint32
	copy(offsets[:], ownerOff[:])
	copy(offsets[len(ownerOff):], snapOff[:])
	if err = o.readGroup(offsets[:], values[:]); err != nil {
		return
	}
	if err = o.checkOwnerValues(values[:len(ownerOff)]); err != nil {
		return
	}
	return o.parseSnapshotValues(values[len(ownerOff):])
}

func (o *menuOperation) snapshotAndOwner() (s MenuFrame, flags uint32, ownerWords [13]uint32, err error) {
	o.failure.Stage = "snapshot"
	snapOff := menuSnapshotOffsets()
	ownerOff := menuOwnerOffsets()
	var offsets [len(snapOff) + len(ownerOff)]uint32
	var values [len(snapOff) + len(ownerOff)]uint32
	copy(offsets[:], snapOff[:])
	copy(offsets[len(snapOff):], ownerOff[:])
	if err = o.readGroup(offsets[:], values[:]); err != nil {
		return
	}
	copy(ownerWords[:], values[len(snapOff):])
	s, flags, err = o.parseSnapshotValues(values[:len(snapOff)])
	return
}
func (o *menuOperation) command(command, sequence, slot uint32) error {
	o.failure.Stage = "prepare"
	offsets := [...]uint32{menuExpectLo, menuExpectLo + 4, menuSequence, menuSlot, menuCommand}
	values := [...]uint32{uint32(o.m.generation), uint32(o.m.generation >> 32), sequence, slot, command}
	if batch, ok := o.m.hooks.IO.(interface {
		Write32Batch([]uint32, []uint32) error
	}); ok {
		selfChecked := o.selfCheckedBatch()
		if selfChecked {
			if err := o.checkMeta(); err != nil {
				return err
			}
			o.failure.CommandAttempted = true
			o.failure.Stage = "command"
			before := o.last
			if err := batch.Write32Batch(offsets[:], values[:]); err != nil {
				return err
			}
			if err := o.checkMeta(); err != nil {
				return err
			}
			o.ownsTime += o.last.Sub(before)
			return nil
		}
		if err := o.check(); err != nil {
			return err
		}
		o.failure.CommandAttempted = true
		o.failure.Stage = "command"
		if err := batch.Write32Batch(offsets[:], values[:]); err != nil {
			return err
		}
		return o.check()
	}
	for i, off := range offsets {
		if off == menuCommand {
			o.failure.CommandAttempted = true
			o.failure.Stage = "command"
		}
		if err := o.Write32(off, values[i]); err != nil {
			return err
		}
	}
	return nil
}
func (o *menuOperation) poll() error {
	if o.failure.Polls >= o.m.limits.MaxPolls {
		return ErrReaderLimit
	}
	o.failure.Polls++
	return o.check()
}
func (o *menuOperation) pollBatch() error {
	if o.failure.Polls >= o.m.limits.MaxPolls {
		return ErrReaderLimit
	}
	o.failure.Polls++
	if o.selfCheckedBatch() {
		return o.checkMeta()
	}
	return o.check()
}
func (o *menuOperation) submitReady() error {
	return o.submitReadyFrom(false)
}
func (o *menuOperation) submitReadyFrom(waited bool) error {
	for {
		if err := o.pollBatch(); err != nil {
			return err
		}
		s, flags, err := o.snapshot()
		if err != nil {
			return err
		}
		m := o.m
		if s.Generation != m.generation || s.Submitted != m.sequence || s.Sequence != m.sequence ||
			s.Slot != m.slot^1 || flags&menuRunning == 0 || flags&menuStopped != 0 {
			return ErrReaderProtocol
		}
		if flags&menuSubmitReady != 0 {
			if !waited {
				return nil
			}
			return o.owner()
		}
		waited = true
		m.limits.Yield()
	}
}

func (m *MenuPresenter) presentDirect(o *menuOperation, frame *image.RGBA) (used bool, err error) {
	if m.hooks.BandConverter == nil {
		return false, nil
	}
	dm, ok := m.hooks.Memory.(DirectMenuMemory)
	if !ok {
		return false, nil
	}
	dstBase, mirrorBase, slotSize, directOK := dm.DirectSlot(m.slot)
	if !directOK || dstBase == 0 || slotSize < 1280*720*4 {
		return false, nil
	}
	dual, hasDual := m.hooks.BandConverter.(DualRGBABandConverter)
	for y := 0; y < 720; y += MenuDirectBandRows {
		rows := min(MenuDirectBandRows, 720-y)
		if y > 0 {
			if err := o.check(); err != nil {
				return true, err
			}
		}
		srcPtr := uintptr(unsafe.Pointer(&frame.Pix[y*frame.Stride]))
		dstPtr := dstBase + uintptr(y*5120)
		if mirrorBase != 0 {
			mirPtr := mirrorBase + uintptr(y*5120)
			if hasDual {
				err = dual.ConvertRGBAToXRGBDual(srcPtr, frame.Stride, dstPtr, 5120, mirPtr, 5120, 1280, rows)
			} else {
				err = m.hooks.BandConverter.ConvertRGBAToXRGB(srcPtr, frame.Stride, dstPtr, 5120, 1280, rows)
				if err == nil {
					err = m.hooks.BandConverter.ConvertRGBAToXRGB(srcPtr, frame.Stride, mirPtr, 5120, 1280, rows)
				}
			}
		} else {
			err = m.hooks.BandConverter.ConvertRGBAToXRGB(srcPtr, frame.Stride, dstPtr, 5120, 1280, rows)
		}
		runtime.KeepAlive(frame.Pix)
		if err != nil {
			return true, err
		}
		copied := uint64(rows * 5120)
		if err := dm.RecordDirectWrite(m.slot, copied); err != nil {
			return true, err
		}
		o.failure.CopiedBytes += copied
	}
	if !o.selfCheckedBatch() {
		if err := o.check(); err != nil {
			return true, err
		}
	}
	return true, (menuMemory{m, m.slot}).Publish()
}

func (m *MenuPresenter) Present(frame *image.RGBA) error {
	if m == nil {
		return ErrReaderArgument
	}
	_, err := m.PresentFrame(m.context, frame)
	return err
}
func (m *MenuPresenter) PresentFrame(ctx context.Context, frame *image.RGBA) (result MenuFrame, err error) {
	o, err := m.begin(ctx, "menu-frame")
	if err != nil {
		return result, err
	}
	defer func() { m.operation = nil; m.active.Store(false) }()
	// Invalid application frames reject without consuming an otherwise usable owner.
	if err = m.surfaces[m.slot].CheckFrame(frame); err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			result = MenuFrame{}
			err = o.failed(err)
		}
	}()
	if m.sequence == math.MaxUint32 {
		return result, ErrReaderLimit
	}
	if err = o.owner(); err != nil {
		return result, err
	}
	if err = o.phase(m.limits.PublicationTimeout); err != nil {
		return result, err
	}
	o.failure.Stage = "copy"
	if usedDirect, err := m.presentDirect(o, frame); err != nil {
		return result, err
	} else if !usedDirect {
		if err = m.surfaces[m.slot].Present(frame); err != nil {
			return result, err
		}
	}
	if err = o.phase(m.limits.Timeout); err != nil {
		return result, err
	}
	batchIO := o.hasRead32Batch()
	if m.started && batchIO {
		if err = o.pollBatch(); err != nil {
			return result, err
		}
		s, flags, err := o.ownerAndSnapshot()
		if err != nil {
			return result, err
		}
		if s.Generation != m.generation || s.Submitted != m.sequence || s.Sequence != m.sequence ||
			s.Slot != m.slot^1 || flags&menuRunning == 0 || flags&menuStopped != 0 {
			return result, ErrReaderProtocol
		}
		if flags&menuSubmitReady == 0 {
			m.limits.Yield()
			if err = o.submitReadyFrom(true); err != nil {
				return result, err
			}
		}
	} else {
		if err = o.owner(); err != nil {
			return result, err
		}
		if m.started {
			if err = o.submitReady(); err != nil {
				return result, err
			}
		}
	}
	sequence := m.sequence + 1
	command := uint32(2)
	if !m.started {
		command = 1
	}
	if err = o.command(command, sequence, m.slot); err != nil {
		return result, err
	}
	for poll := uint32(0); poll < m.limits.MaxPolls; poll++ {
		if err = o.pollBatch(); err != nil {
			return result, err
		}
		var flags uint32
		var ownerWords [13]uint32
		if batchIO {
			result, flags, ownerWords, err = o.snapshotAndOwner()
		} else {
			result, flags, err = o.snapshot()
		}
		if err != nil {
			return MenuFrame{}, err
		}
		if result.Generation != m.generation || result.Underflows < m.underflows || flags&menuRunning == 0 || flags&menuStopped != 0 ||
			result.Submitted != sequence || result.Sequence > sequence || result.Slot != m.slot {
			return MenuFrame{}, ErrReaderProtocol
		}
		if result.Sequence == sequence {
			if batchIO {
				err = o.checkOwnerValues(ownerWords[:])
			} else {
				err = o.owner()
			}
			if err != nil {
				return MenuFrame{}, err
			}
			m.started = true
			m.sequence = sequence
			m.slot ^= 1
			m.underflows = result.Underflows
			return result, nil
		}
		m.limits.Yield()
	}
	return MenuFrame{}, ErrReaderLimit
}

// Stop quiesces this menu once, then disables/drains its exact read generation.
// The caller must still invoke the platform's all-master stop and bridge closure.
// Both slots stay pinned. No further Present or Stop is allowed after an attempt.
func (m *MenuPresenter) Stop(ctx context.Context, cookie uint64) (result ReaderDrain, err error) {
	if cookie == 0 {
		return result, ErrReaderArgument
	}
	o, err := m.begin(ctx, "menu-stop")
	if err != nil {
		return result, err
	}
	defer func() {
		m.retired = true
		m.operation = nil
		m.active.Store(false)
		if err != nil {
			result = ReaderDrain{}
			err = o.failed(err)
		}
	}()
	if err = o.owner(); err != nil {
		return result, err
	}
	if m.started {
		if err = o.command(3, m.sequence, m.slot); err != nil {
			return result, err
		}
		stopped := false
		for poll := uint32(0); poll < m.limits.MaxPolls; poll++ {
			if err = o.poll(); err != nil {
				return result, err
			}
			if err = o.owner(); err != nil {
				return result, err
			}
			var s MenuFrame
			var flags uint32
			if s, flags, err = o.snapshot(); err != nil {
				return result, err
			}
			if s.Generation != m.generation || s.Sequence != m.sequence || s.Submitted != m.sequence {
				return result, ErrReaderProtocol
			}
			if flags&menuStopped != 0 && flags&menuRunning == 0 {
				stopped = true
				break
			}
			m.limits.Yield()
		}
		if !stopped {
			return result, ErrReaderLimit
		}
	} else {
		s, flags, e := o.snapshot()
		if e != nil {
			return result, e
		}
		if flags&menuReady == 0 || flags&menuRunning != 0 || s.Generation >= m.generation || s.Submitted != m.sequence {
			return result, ErrReaderProtocol
		}
	}
	control := embeddedcontrol.Control{IO: o}
	o.failure.Stage = "disable"
	if err = control.Disable(m.want, m.generation, cookie); err != nil {
		return result, err
	}
	o.failure.Stage = "drain"
	for poll := uint32(0); poll < m.limits.MaxPolls; poll++ {
		if err = o.poll(); err != nil {
			return result, err
		}
		err = control.Drained(m.want, m.generation, cookie)
		if err == nil {
			return ReaderDrain{m.generation, cookie}, nil
		}
		if !errors.Is(err, embeddedcontrol.ErrBusy) {
			return result, err
		}
		m.limits.Yield()
	}
	return result, ErrReaderLimit
}
