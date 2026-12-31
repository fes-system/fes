// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	stdimage "image"
	"math"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol"
	g "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
)

// MenuSession binds one completed compiled-source transfer and the entire
// boot-pinned arena to the existing owned firmware bridge service. It does not
// implement general package admission or infer boot authority from metadata.
type MenuSession struct {
	comparison                *arenaComparison
	self                      *MenuSession
	verifier                  *HPSContextVerifier
	region                    *Region
	bytes                     []byte
	source                    HPSBootObservation
	opened                    BridgeSnapshot
	bridges                   *FirmwareBridges
	port                      *menuIO
	memory                    *menuFrameMemory
	presenter                 *scanout.MenuPresenter
	context, operationContext context.Context
	serviceInput              func(context.Context) error
	active                    atomic.Bool
	known, closed             bool
	fault, closeErr           error
	frames                    uint64
	last                      scanout.MenuFrame
	controlSHA, accessSHA     [32]byte
	returned                  MenuSessionReturn
	storage                   *packagestore.Handoff
	storageAttempted          bool
	storageResumed            bool
	nextAttempted             bool
	skipArenaReadback         bool
}

// MenuSessionReturn exists only after independent secure master-stop, exact
// bridge closure and source/memory revalidation. It grants no arena release,
// physical HDMI acceptance or ordinary programming profile.
type MenuSessionReturn struct {
	Source                            HPSBootObservation
	After                             BridgeSnapshot
	Memory                            MenuMemoryObservation
	LastFrame                         scanout.MenuFrame
	Frames                            uint64
	ControlMapSHA256, AccessMapSHA256 [32]byte
}

func (v *HPSContextVerifier) OpenMenuSession(ctx context.Context, control, access []byte, transfer *ConfigurationTransfer, limits scanout.MenuLimits) (session *MenuSession, err error) {
	return v.openMenuSession(ctx, ctx, control, access, transfer, limits, nil, nil, false)
}

// OpenMenuSessionWithConverter opens a MenuSession wired to an optional
// parallel RGBABandConverter (such as an smp.Pool) for direct slot conversion.
func (v *HPSContextVerifier) OpenMenuSessionWithConverter(ctx context.Context, control, access []byte, transfer *ConfigurationTransfer, limits scanout.MenuLimits, converter scanout.RGBABandConverter) (session *MenuSession, err error) {
	return v.openMenuSession(ctx, ctx, control, access, transfer, limits, nil, converter, false)
}

func (v *HPSContextVerifier) openMenuSession(ctx, lifetime context.Context, control, access []byte, transfer *ConfigurationTransfer, limits scanout.MenuLimits, program *selectedProgram, converter scanout.RGBABandConverter, skipArenaReadback bool) (session *MenuSession, err error) {
	if v == nil || ctx == nil || lifetime == nil || limits.Validate() != nil {
		return nil, scanout.ErrReaderArgument
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = lifetime.Err(); err != nil {
		return nil, err
	}
	var mapping hpsControlMap
	if program == nil {
		mapping, err = v.checkedMenuRead(control, access)
		if err != nil {
			return nil, err
		}
	} else {
		if program.loader == nil || program.loader.boot != v || program.loader.menu == nil || program.role != programRoleMenu || program.menu == nil ||
			transfer == nil || transfer.binding == nil || transfer.binding.program != program ||
			!bytes.Equal(control, program.controlRaw) || !bytes.Equal(access, program.menu.accessRaw) {
			return nil, errors.New("native menu: selected driver binding differs from completion")
		}
		mapping = program.menu.control
	}
	cpu, ok := v.cpu.(CPUTransport)
	if !ok {
		return nil, errors.New("native menu: owned physical transport required")
	}
	if !v.readerMemoryMu.TryLock() {
		return nil, scanout.ErrReaderBusy
	}
	handedOff := false
	defer func() {
		if !handedOff {
			v.readerMemoryMu.Unlock()
		}
	}()
	comparison := new(arenaComparison)
	if !v.readerMemoryReady || v.menuMemory == nil || v.readerMemoryRegion == nil ||
		v.readerMemoryRegion.Address != v.menuMemory.CPUBase || uint64(len(v.readerMemoryRegion.Bytes)) != v.menuMemory.ArenaBytes ||
		v.readerMemoryRegion.OrderFrameStores == nil || len(v.menuExpected) != len(v.readerMemoryRegion.Bytes) ||
		(!skipArenaReadback && !comparison.equal(v.readerMemoryRegion.Bytes, v.menuExpected)) {
		return nil, errors.New("native menu: fresh full pinned arena required")
	}
	if transfer == nil || transfer.binding == nil {
		return nil, errors.New("native menu: fresh completed transfer required")
	}
	b := transfer.binding
	repeat := b.rearm && b.menuReturn != nil && b.menuReturn.self == b.menuReturn && b.menuReturn.verifier == v &&
		v.menuSession == b.menuReturn && b.menuReturn.closed && b.menuReturn.closeErr == nil && b.menuReturn.nextAttempted &&
		(b.menuReturn.storageResumed || b.menuReturn.storage.Receipt().Shared)
	roleReturn := program != nil && b.rearm
	if !transfer.done || transfer.err != nil || transfer.region != nil || transfer.phase != "complete" || len(transfer.source) == 0 || len(transfer.pending) != 0 ||
		transfer.offset != len(transfer.source) || transfer.accepted != len(transfer.source) || b.verifier != v || b.program != program ||
		b.menuOpened || !(roleReturn || repeat && v.ddrReaderAttempted || !b.rearm && !v.ddrReaderAttempted) {
		return nil, errors.New("native menu: completion does not belong to this owned scope")
	}
	v.ddrReaderAttempted = true
	b.menuOpened = true
	source, err := v.Verify(v.Identity())
	if err != nil {
		return nil, err
	}
	held := v.coldSource(source) && source == v.menuPublication.Source
	if repeat {
		closed := b.menuReturn.returned.After
		held = v.reconfigurationSource(source) && source.Digest == b.menuReturn.source.Digest &&
			source.Bridges.Owner == closed.Owner && closed.Generation <= math.MaxUint64-3 && source.Bridges.Generation == closed.Generation+3
	}
	if roleReturn {
		// The private selected plan checked its owned menu or computer return
		// before START. Generic reconfiguration cannot mint this binding.
		held = v.reconfigurationSource(source)
	}
	if !held || source != b.source || source.Bridges.Generation > math.MaxUint64-3 {
		return nil, errors.New("native menu: opening lost closed publication/transfer ownership")
	}
	if repeat || program != nil {
		v.menuPublication.Source = source
		if program != nil {
			v.menuPublication.MapSHA256 = sha256.Sum256(program.menu.memoryRaw)
		}
	}
	s := &MenuSession{storage: b.handoff, comparison: comparison, verifier: v, region: v.readerMemoryRegion, bytes: v.readerMemoryRegion.Bytes, source: source, opened: source.Bridges,
		bridges: &FirmwareBridges{cpu: cpu}, context: lifetime, operationContext: ctx, controlSHA: sha256.Sum256(control), accessSHA: sha256.Sum256(access), skipArenaReadback: skipArenaReadback}
	s.self = s
	session = s
	v.menuSession = s
	handedOff = true
	defer func() {
		if err != nil {
			s.fail(err)
			_, closeErr := s.Close()
			err = errors.Join(err, closeErr)
		}
	}()
	dataMask := uint32(8)
	if program != nil && program.coherentArena {
		dataMask = 12
	}
	for _, mask := range []uint32{2, dataMask} {
		if err = ctx.Err(); err != nil {
			return session, err
		}
		s.known = false
		var opened BridgeSnapshot
		opened, err = s.bridges.OpenBridges(BridgeOpenRequest{Before: s.opened, Mask: mask})
		if err != nil {
			return session, err
		}
		want := s.opened
		want.Generation++
		want.ResetMask &^= mask
		want.NeverEnabled = false
		if mask == 8 || mask == 12 {
			want.MastersContained = false
		}
		if opened != want {
			return session, errors.New("native menu: uncertain bridge opening")
		}
		s.opened = opened
		s.known = true
	}
	buildID := v.context.BuildID
	if program != nil {
		buildID = program.identity.BuildID
	}
	build, err := BuildWords(buildID)
	if err != nil {
		return session, err
	}
	identity := embeddedcontrol.Identity{ABI: scanout.MenuControlABI, Build: build}
	s.port = &menuIO{cpu: cpu, bridges: s.bridges, want: s.opened, base: mapping.CPUBase, command: g.FesEmbeddedCommandEnable}
	endpoint := embeddedcontrol.Control{IO: s.port}
	snapshot, err := endpoint.Snapshot()
	if err != nil {
		return session, err
	}
	if snapshot != (embeddedcontrol.Snapshot{Identity: identity}) {
		return session, errors.New("native menu: endpoint is not fresh and disabled")
	}
	if err = endpoint.Enable(identity, 1); err != nil {
		return session, err
	}
	s.port.set(0, 0, 0)
	s.port.check = func() error { return s.check(s.operationContext) }
	s.memory = &menuFrameMemory{session: s}
	hooks := scanout.MenuHooks{IO: s.port, Memory: s.memory, Owns: func() error { return s.check(s.operationContext) }, BandConverter: converter}
	// The session enforces caller cancellation during frames; independent Close
	// uses a new bounded operation even when that caller context has expired.
	s.presenter, err = scanout.NewMenuPresenter(context.Background(), hooks, identity, 1, uint32(v.menuMemory.BusBase), limits)
	return session, err
}
func (s *MenuSession) fail(err error) {
	if s.fault == nil {
		s.fault = err
	}
}
func (s *MenuSession) checkRegion() error {
	v := s.verifier
	r := v.readerMemoryRegion
	if r == nil || r != s.region || r.Address != v.menuMemory.CPUBase || uint64(len(r.Bytes)) != v.menuMemory.ArenaBytes ||
		len(r.Bytes) != len(s.bytes) || &r.Bytes[0] != &s.bytes[0] || r.OrderFrameStores == nil || len(v.menuExpected) != len(s.bytes) {
		return errors.New("native menu: pinned region changed")
	}
	return nil
}
func (s *MenuSession) check(ctx context.Context) error {
	if ctx == nil {
		return scanout.ErrReaderArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkRegion(); err != nil {
		return err
	}
	before, err := s.bridges.ObserveBridges()
	if err != nil || before != s.opened {
		return errors.New("native menu: lost secure bridge owner")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkRegion(); err != nil {
		return err
	}
	return s.progress()
}

func (s *MenuSession) checkFast(ctx context.Context) error {
	if ctx == nil {
		return scanout.ErrReaderArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkRegion(); err != nil {
		return err
	}
	return s.progress()
}

func (s *MenuSession) progress() error {
	if s.serviceInput == nil {
		return nil
	}
	if err := s.operationContext.Err(); err != nil {
		return err
	}
	return s.serviceInput(s.operationContext)
}
func (s *MenuSession) checkArena() error {
	if err := s.checkRegion(); err != nil {
		return err
	}
	if s.skipArenaReadback {
		return s.progress()
	}
	// Read every arena byte afresh through private scratch, including both
	// slots and their padding. No hash or earlier comparison substitutes for it.
	equal, err := s.comparison.compare(s.bytes, s.verifier.menuExpected, s.progress)
	if err != nil {
		return err
	}
	if !equal {
		return errors.New("native menu: arena bytes differ from private publication")
	}
	return nil
}
func (s *MenuSession) Present(frame *stdimage.RGBA) error {
	if s == nil {
		return scanout.ErrReaderArgument
	}
	_, err := s.PresentFrame(s.context, frame)
	return err
}
func (s *MenuSession) PresentFrame(ctx context.Context, frame *stdimage.RGBA) (result scanout.MenuFrame, err error) {
	return s.presentFrame(ctx, frame, nil)
}

func (s *MenuSession) presentFrame(ctx context.Context, frame *stdimage.RGBA, serviceInput func(context.Context) error) (result scanout.MenuFrame, err error) {
	if s == nil || s.self != s || ctx == nil {
		return result, scanout.ErrReaderArgument
	}
	if !s.active.CompareAndSwap(false, true) {
		return result, scanout.ErrReaderBusy
	}
	defer s.active.Store(false)
	s.serviceInput = serviceInput
	defer func() { s.serviceInput = nil }()
	if s.closed || s.fault != nil || s.presenter == nil {
		return result, scanout.ErrReaderRetired
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if err = s.context.Err(); err != nil {
		return result, err
	}
	if frame == nil || frame.Rect.Dx() != 1280 || frame.Rect.Dy() != 720 || frame.Stride < 5120 || frame.Stride > 1<<30 ||
		uint64(len(frame.Pix)) < uint64(719)*uint64(frame.Stride)+5120 {
		return result, scanout.ErrReaderArgument
	}
	defer func() {
		if err != nil {
			s.fail(err)
			result = scanout.MenuFrame{}
		}
	}()
	s.operationContext = ctx
	selfCheckedFast := s.skipArenaReadback && s.port.SelfCheckedBatch()
	if selfCheckedFast {
		err = s.checkFast(ctx)
	} else {
		err = s.check(ctx)
	}
	if err != nil {
		return result, err
	}
	if err = s.checkArena(); err != nil {
		return result, err
	}
	if s.frames >= math.MaxUint32 {
		return result, scanout.ErrReaderLimit
	}
	slot := uint32(s.frames % 2)
	sequence := uint32(s.frames + 1)
	command := uint32(2)
	if s.frames == 0 {
		command = 1
	}
	s.memory.slot = slot
	s.memory.written = 0
	s.memory.ready = true
	s.port.set(command, sequence, slot)
	result, err = s.presenter.PresentFrame(ctx, frame)
	if err != nil {
		return result, err
	}
	if result.Generation != 1 || result.Sequence != sequence || result.Submitted != sequence || result.Slot != slot ||
		s.memory.ready || s.memory.written != 3686400 {
		return result, errors.New("native menu: incomplete or foreign frame result")
	}
	if selfCheckedFast {
		err = s.checkFast(ctx)
	} else {
		err = s.check(ctx)
	}
	if err != nil {
		return result, err
	}
	if err = s.checkArena(); err != nil {
		return result, err
	}
	s.frames++
	s.last = result
	return result, nil
}

// Close is cached and independent of caller cancellation. Even after a frame
// failure it attempts the known firmware containment once; no failed frame can
// turn that containment into a normal return or allocation-release receipt.
func (s *MenuSession) Close() (MenuSessionReturn, error) {
	if s == nil || s.self != s {
		return MenuSessionReturn{}, scanout.ErrReaderArgument
	}
	if !s.active.CompareAndSwap(false, true) {
		return MenuSessionReturn{}, scanout.ErrReaderBusy
	}
	defer s.active.Store(false)
	if s.closed {
		return s.returned, s.closeErr
	}
	s.closed = true
	defer s.verifier.readerMemoryMu.Unlock()
	if !s.known {
		s.closeErr = s.fault
		if s.closeErr == nil {
			s.closeErr = errors.New("native menu: bridge mutation unknown")
		}
		return MenuSessionReturn{}, s.closeErr
	}
	s.operationContext = context.Background()
	if s.presenter != nil {
		s.port.set(3, uint32(s.frames), uint32(s.frames%2))
		drain, err := s.presenter.Stop(s.operationContext, 1)
		if err != nil {
			s.fail(err)
		} else if drain != (scanout.ReaderDrain{Generation: 1, Cookie: 1}) {
			s.fail(errors.New("native menu: foreign local drain"))
		}
	}
	if s.port != nil {
		s.port.retire()
	}
	held := s.opened.ResetMask&13 == 13
	closure, err := s.bridges.CloseBridges(BridgeCloseRequest{Before: s.opened, PreserveDataContainment: held})
	expected := s.opened
	expected.Generation++
	expected.ResetMask = 15
	expected.MastersContained = true
	if err == nil && (closure.After != expected || !closure.ProducersQuiescent || closure.FabricAcknowledged || closure.DataRemainedContained != held ||
		closure.HardwareDrainedMask != s.opened.Capabilities.HardwareDrainMask&^s.opened.ResetMask) {
		err = errors.New("native menu: incomplete independent firmware closure")
	}
	if err == nil {
		after, e := s.verifier.Verify(s.verifier.Identity())
		if e != nil || after.Digest != s.source.Digest || after.Bridges != expected {
			err = errors.New("native menu: closed source changed")
		} else {
			err = s.checkArena()
		}
	}
	s.closeErr = errors.Join(s.fault, err)
	if s.closeErr == nil {
		s.returned = MenuSessionReturn{s.source, expected, s.verifier.menuPublication, s.last, s.frames, s.controlSHA, s.accessSHA}
	}
	return s.returned, s.closeErr
}

type menuFrameMemory struct {
	session *MenuSession
	slot    uint32
	written uint64
	ready   bool
}

func (m *menuFrameMemory) Size() uint64 { return scanout.MenuArenaBytes }

// DirectSlot exposes the active scanout slot and shadow mirror bases so parallel
// worker CPUs can convert 1280x720 bands in one pass without intermediate scratch.
func (m *menuFrameMemory) DirectSlot(slot uint32) (dstBase uintptr, mirrorBase uintptr, size uint64, ok bool) {
	s := m.session
	if s == nil || !m.ready || slot != m.slot || slot > 1 || m.written != 0 || s.checkRegion() != nil {
		return 0, 0, 0, false
	}
	base := uint64(slot) * (4 << 20)
	if base+3686400 > uint64(len(s.bytes)) || len(s.verifier.menuExpected) != len(s.bytes) {
		return 0, 0, 0, false
	}
	var mirror uintptr
	if !s.skipArenaReadback {
		mirror = uintptr(unsafe.Pointer(&s.verifier.menuExpected[base]))
	}
	return uintptr(unsafe.Pointer(&s.bytes[base])), mirror, 3686400, true
}

// RecordDirectWrite accounts for one completed direct-slot band conversion.
func (m *menuFrameMemory) RecordDirectWrite(slot uint32, n uint64) error {
	if !m.ready || slot != m.slot || n == 0 || n > scanout.MenuDirectBandRows*5120 || m.written+n > 3686400 {
		return errors.New("native menu: direct write outside sequential spare slot")
	}
	m.written += n
	return nil
}

func (m *menuFrameMemory) Write(offset uint64, data []byte) error {
	s := m.session
	base := uint64(m.slot) * (4 << 20)
	if !m.ready || len(data) == 0 || len(data) > scanout.MenuWriteRows*5120 || offset != base+m.written || m.written+uint64(len(data)) > 3686400 {
		return errors.New("native menu: write outside sequential spare slot")
	}
	// The presenter's menuMemory.Write brackets this bounded copy with
	// the session's live ownership check on both sides.
	if !s.skipArenaReadback {
		copy(s.verifier.menuExpected[offset:offset+uint64(len(data))], data)
	}
	copy(s.bytes[offset:offset+uint64(len(data))], data)
	m.written += uint64(len(data))
	return nil
}
func (m *menuFrameMemory) Publish() error {
	s := m.session
	if !m.ready || m.written != 3686400 {
		return errors.New("native menu: incomplete CPU publication")
	}
	m.ready = false
	if err := s.checkFast(s.operationContext); err != nil {
		return err
	}
	if err := s.region.OrderFrameStores(); err != nil {
		return err
	}
	if err := s.check(s.operationContext); err != nil {
		return err
	}
	return s.checkArena()
}

type menuIO struct {
	mu                      sync.Mutex
	cpu                     CPUTransport
	bridges                 *FirmwareBridges
	want                    BridgeSnapshot
	base                    uint64
	command, sequence, slot uint32
	retired                 bool
	check                   func() error
}

// SelfCheckedBatch reports whether Read32Batch and Write32Batch already run
// full session ownership, region, and cancellation checks on entry and exit.
func (p *menuIO) SelfCheckedBatch() bool { return p.check != nil }

func (p *menuIO) checkOwner() error {
	if p.check != nil {
		return p.check()
	}
	obs, err := p.bridges.ObserveBridges()
	if err != nil || obs != p.want {
		return errors.New("native menu: CSR batch lost secure owner")
	}
	return nil
}

func (p *menuIO) set(command, sequence, slot uint32) {
	p.mu.Lock()
	p.command = command
	p.sequence = sequence
	p.slot = slot
	p.mu.Unlock()
}
func (p *menuIO) retire()                              { p.mu.Lock(); p.retired = true; p.mu.Unlock() }
func (p *menuIO) Read32(offset uint32) (uint32, error) { return p.access(offset, false, 0) }
func (p *menuIO) Write32(offset, value uint32) error {
	_, err := p.access(offset, true, value)
	return err
}
type menuCSRBatcher interface {
	WithMenuCSRBatch(base uint64, access func(read func(uint32) (uint32, error), write func(uint32, uint32) error) error) error
}

func menuReadable(offset uint32) bool {
	return offset&3 == 0 && ((offset <= 0x4c && offset != g.FesEmbeddedRegCommand) || offset >= 0x94 && offset <= 0xc8)
}

func (p *menuIO) writable(offset, value uint32) bool {
	return offset == g.FesEmbeddedRegRequestGenerationLo && value == 1 ||
		offset == g.FesEmbeddedRegRequestGenerationHi && value == 0 ||
		offset == g.FesEmbeddedRegRequestCookieLo && value == 1 ||
		offset == g.FesEmbeddedRegRequestCookieHi && value == 0 ||
		offset == g.FesEmbeddedRegCommand && (value == g.FesEmbeddedCommandDisable || p.command == g.FesEmbeddedCommandEnable && value == g.FesEmbeddedCommandEnable) ||
		offset == 0x84 && value == 1 || offset == 0x88 && value == 0 ||
		offset == 0x8c && value == p.sequence || offset == 0x90 && value == p.slot ||
		offset == 0x80 && p.command > 0 && value == p.command
}

// Read32Batch holds the same lock across one identity or result observation.
// Bridge generation is monotonic. Any transition across the sample invalidates
// the entire result, including words read before that transition.
func (p *menuIO) Read32Batch(offsets, values []uint32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retired || len(offsets) == 0 || len(offsets) > 20 || len(values) != len(offsets) {
		return ErrProgramSession
	}
	for _, off := range offsets {
		if !menuReadable(off) {
			return ErrProgramSession
		}
	}
	if err := p.checkOwner(); err != nil {
		p.retired = true
		return err
	}
	var err error
	var sample [20]uint32
	if batcher, ok := p.cpu.(menuCSRBatcher); ok {
		err = batcher.WithMenuCSRBatch(p.base, func(read func(uint32) (uint32, error), _ func(uint32, uint32) error) error {
			for i, off := range offsets {
				v, rErr := read(off)
				if rErr != nil {
					return rErr
				}
				sample[i] = v
			}
			return nil
		})
	} else {
		for i, off := range offsets {
			sample[i], err = p.cpu.ReadPhysical32(p.base + uint64(off))
			if err != nil {
				break
			}
		}
	}
	checkErr := p.checkOwner()
	if err != nil || checkErr != nil {
		p.retired = true
		return errors.New("native menu: uncertain CSR group or changed owner")
	}
	copy(values, sample[:len(offsets)])
	return nil
}

// Write32Batch writes a bounded sequence of owned CSR registers within a
// single bridge-ownership and Device-mapping bracket.
func (p *menuIO) Write32Batch(offsets, values []uint32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retired || len(offsets) == 0 || len(offsets) > 8 || len(values) != len(offsets) {
		return ErrProgramSession
	}
	for i, off := range offsets {
		if !p.writable(off, values[i]) {
			return errors.New("native menu: retired/outside owned CSR contract")
		}
	}
	if err := p.checkOwner(); err != nil {
		p.retired = true
		return err
	}
	var err error
	if batcher, ok := p.cpu.(menuCSRBatcher); ok {
		err = batcher.WithMenuCSRBatch(p.base, func(_ func(uint32) (uint32, error), write func(uint32, uint32) error) error {
			for i, off := range offsets {
				if wErr := write(off, values[i]); wErr != nil {
					return wErr
				}
			}
			return nil
		})
	} else {
		for i, off := range offsets {
			if err = p.cpu.WritePhysical32(p.base+uint64(off), values[i]); err != nil {
				break
			}
		}
	}
	checkErr := p.checkOwner()
	if err != nil || checkErr != nil {
		p.retired = true
		return errors.New("native menu: uncertain CSR batch or changed owner")
	}
	return nil
}

func (p *menuIO) access(offset uint32, write bool, value uint32) (uint32, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	readable := menuReadable(offset)
	if p.retired || write && !p.writable(offset, value) || !write && !readable {
		return 0, errors.New("native menu: retired/outside owned CSR contract")
	}
	before, err := p.bridges.ObserveBridges()
	if err != nil || before != p.want {
		p.retired = true
		return 0, errors.New("native menu: CSR lost secure owner")
	}
	var result uint32
	if write {
		err = p.cpu.WritePhysical32(p.base+uint64(offset), value)
	} else {
		result, err = p.cpu.ReadPhysical32(p.base + uint64(offset))
	}
	after, e := p.bridges.ObserveBridges()
	if err != nil || e != nil || after != p.want {
		p.retired = true
		return 0, errors.New("native menu: uncertain CSR or changed owner")
	}
	return result, nil
}
