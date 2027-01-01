// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/sources/software/appcore"
)

// SlotID identifies one of the 3 core-allocatable DE25 App Core slots (ADR 0020).
type SlotID uint8

const (
	SlotEff0  SlotID = 0 // Cortex-A55 #1 (0x100)
	SlotPerf0 SlotID = 1 // Cortex-A76 #0 (0x200)
	SlotPerf1 SlotID = 2 // Cortex-A76 #1 (0x300)
	SlotCount        = 3
)

func (s SlotID) String() string {
	switch s {
	case SlotEff0:
		return "eff0"
	case SlotPerf0:
		return "perf0"
	case SlotPerf1:
		return "perf1"
	default:
		return fmt.Sprintf("SlotID(%d)", s)
	}
}

// SlotMode selects off, exclusive, or cooperative pipeline execution on an App Core slot.
const (
	SlotModeOff       uint64 = 0
	SlotModeExclusive uint64 = 1
	SlotModePipeline  uint64 = 2

	MaxSlotRoutines = 8

	// Built-in Phase 1 routine IDs matching corepackage.Routine*.
	BuiltinHDMIScanout = "fes.routine.hdmi_scanout"
	BuiltinHDMIHelper  = "fes.routine.hdmi_helper"
	BuiltinUSBInput    = "fes.routine.usb_input"
	BuiltinAudioFIFO   = "fes.routine.audio_fifo"
	BuiltinATAPaged    = "fes.routine.ata_paged"
	BuiltinATAPICD     = "fes.routine.atapi_cd"

	// Reserved chord flags published into InputSnapshot.ChordFlags.
	InputChordReturn  uint32 = 1 << 0
	InputChordOverlay uint32 = 1 << 1

	// InputFeedEvent kinds pushed from Core 0 (or IRQ) to eff0's usb_input routine.
	inputEventKeyboard uint32 = 1
	inputEventPad      uint32 = 2
	inputEventArm      uint32 = 3

	inputFeedCapacity = 64
	audioFifoCapacity = 2048

	cpuHdmiOpScaleBand      uint64 = 0
	cpuHdmiOpCompositeBand  uint64 = 1
	cpuHdmiOpOverlayConvert uint64 = 2
	cpuHdmiOpFullFrame      uint64 = 3
	cpuHdmiOpCopy           uint64 = 4

	// AppCore custom routine prefix & SGI force-park interrupt number.
	CustomRoutinePrefix = "custom:"
	AppCoreStopSGI      = uint32(1)
	AppCorePhysTimerPPI = uint32(30)
	AppCoreFuseMS       = uint64(2)
	AppCoreStopGraceMS  = 5 * time.Millisecond
	AppLogRingBytes     = 4096
)

// AppSlotControl.el1ReturnStatus values (kept in sync with appcore_tamago.s):
// 0 = OK, 1 = fault, 2 = 2 ms fuse trip, 3 = 5 ms SGI 1 forced park.

var (
	// ErrSlotsActive is returned when AcquireSlotSession is called while another session is active.
	ErrSlotsActive = errors.New("smp: app core slot session already active")
	// ErrHDMISlotDisabled is returned when scaling is requested without fes.routine.hdmi_scanout allocated.
	ErrHDMISlotDisabled = errors.New("smp: fes.routine.hdmi_scanout is not allocated in current [cpu] topology")
)

// SlotConfig configures one App Core slot for a core session.
type SlotConfig struct {
	Mode      uint64
	Routines  []string
	MaxStepUS uint64
}

// AppLogRing is a pointer-free ring capturing SVC #1 log_utf8 output from EL0t slots.
// Offsets are fixed by appcore_tamago.s: head(0x00), tail(0x40), buf(0x80).
type AppLogRing struct {
	head atomic.Uint64         // 0x00
	_    [7]uint64             // 0x08..0x3f
	tail atomic.Uint64         // 0x40
	_    [7]uint64             // 0x48..0x7f
	buf  [AppLogRingBytes]byte // 0x80
}

// ReadAll drains any pending UTF-8 bytes from AppLogRing.
func (r *AppLogRing) ReadAll() string {
	head := r.head.Load()
	tail := r.tail.Load()
	if head == tail {
		return ""
	}
	if head-tail > AppLogRingBytes {
		tail = head - AppLogRingBytes
	}
	out := make([]byte, 0, head-tail)
	for tail != head {
		out = append(out, r.buf[tail%AppLogRingBytes])
		tail++
	}
	r.tail.Store(tail)
	return string(out)
}

// PresenterBackend abstracts the DE25 scanout peripheral for custom perf1 presenters.
type PresenterBackend interface {
	BackSlot() (uint8, error)
	PublishScanoutSlot(slot uint8) (displayedSeq uint32, err error)
	SetScanoutCrop(crop960 bool) error
	OrderStores()
}

// AppPresenterOverlay describes a premultiplied ARGB8888 1280x720 overlay for custom perf1 presenters.
type AppPresenterOverlay struct {
	Pixels            uintptr
	StrideWords       uint32
	LeftNonEmpty      bool
	RightNonEmpty     bool
	CenterNonEmpty    bool
	RowCenterNonEmpty [CpuHdmiOutHeight]uint8
	Focused           bool
	PictureX          uint16
	PictureY          uint16
	PictureWidth      uint16
	PictureHeight     uint16
}

// AppPresenterFrame holds an RGB24 frame captured from a custom perf1 presenter.
type AppPresenterFrame struct {
	Source        string
	CaptureFormat string
	Width         uint32
	Height        uint32
	Stride        uint32
	Sequence      uint32
	RGB24         []byte
}

// AppPresenterMailbox is the pointer-free mailbox between perf1's EL0t SVC #2
// (scanout_present) and Core 0's scanout flip service.
// Offsets are fixed by appcore_tamago.s and verified by TestAppCoreStructOffsets.
type AppPresenterMailbox struct {
	reqSeq         atomic.Uint64                 // 0x00
	doneSeq        atomic.Uint64                 // 0x08
	slotIndex      uint64                        // 0x10
	crop960        uint64                        // 0x18
	backSlot       atomic.Uint64                 // 0x20
	cropAllowed    atomic.Uint64                 // 0x28
	overlayActive  atomic.Uint64                 // 0x30
	result         int64                         // 0x38
	l2TableAddr    uint64                        // 0x40 (&t.l2Zero[l2IdxScanout0])
	slotL2Desc     [4]uint64                     // 0x48..0x67
	hwScanoutSlots [2]uint64                     // 0x68..0x77
	stagingAddr    uint64                        // 0x78
	compArgs       CpuHdmiCompositeFullFrameArgs // 0x80..0xc7
	didComposite   uint64                        // 0xc8
}

// TopologyConfig holds the resolved allocation for all 3 App Core slots.
type TopologyConfig struct {
	Perf1                 SlotConfig
	Perf0                 SlotConfig
	Eff0                  SlotConfig
	AppCoreELF            []byte
	ScratchBytes          uint64
	SharedBytes           uint64
	JITBytes              uint64
	JITExecSlots          [SlotCount]bool
	CoherentBytes         uint64
	CoherentPreallocated  []byte
	CoherentPreallocatedPA uintptr
	OnCoherentGrant       func(base uintptr, bytes uint64) error
	OnCoherentRelease     func() error
	MMIOCore64K           bool
	HPSWindowOffset       uint64
	HPSWindowBytes        uint64
	Perf1ScanoutPresenter bool
	PresenterBackend      PresenterBackend
	PresenterScanoutSlots [2]uintptr
	PresenterCaptureSlots [3]uintptr
	PresenterRasterBeacon uintptr
	GIC                   *gic.Controller
}

// DefaultTopologyConfig returns ADR 0020's default 2-HDMI + eff0 [usb_input, audio_fifo] layout.
func DefaultTopologyConfig() TopologyConfig {
	return TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeExclusive, Routines: []string{BuiltinHDMIScanout}},
		Perf0: SlotConfig{Mode: SlotModeExclusive, Routines: []string{BuiltinHDMIHelper}},
		Eff0:  SlotConfig{Mode: SlotModePipeline, Routines: []string{BuiltinUSBInput, BuiltinAudioFIFO}, MaxStepUS: 100},
	}
}

// AppSlotEntry mirrors the assembly entry table read by appSlotLoopEntry (0x20 bytes each).
type AppSlotEntry struct {
	InitFn    uint64
	StepFn    uint64
	QuiesceFn uint64
	CtxAddr   uint64
}

// AppSlotStats holds per-routine CNTPCT_EL0 timing telemetry (0x40 bytes, cache-line aligned).
type AppSlotStats struct {
	Calls        atomic.Uint64
	WorkSteps    atomic.Uint64
	TotalTicks   atomic.Uint64
	MaxStepTicks atomic.Uint64
	Overruns     atomic.Uint64
	_            [3]uint64
}

// AppSlotControl is the pointer-free control block for one leased App Core slot.
// Offsets are fixed by appcore_tamago.s and verified by TestAppCoreStructOffsets.
type AppSlotControl struct {
	stopReq     atomic.Uint64 // 0x00
	mode        uint64        // 0x08
	maxStepTick uint64        // 0x10
	numRoutines uint64        // 0x18
	ready       atomic.Uint64 // 0x20
	parked      atomic.Uint64 // 0x28
	loops       atomic.Uint64 // 0x30
	_           uint64        // 0x38
	entries     [MaxSlotRoutines]AppSlotEntry
	stats       [MaxSlotRoutines]AppSlotStats

	// Phase 2 EL0t sandbox & preemption fields (fixed offsets from 0x340).
	isCustom          uint64                     // 0x340
	slotTTBR0         uint64                     // 0x348
	core0TTBR0        uint64                     // 0x350
	core0VBAR         uint64                     // 0x358
	fuseTicks         uint64                     // 0x360
	userStackTop      uint64                     // 0x368
	userTrampRet      uint64                     // 0x370
	faulted           atomic.Uint64              // 0x378
	faultESR          uint64                     // 0x380
	faultELR          uint64                     // 0x388
	faultFAR          uint64                     // 0x390
	fuseTrips         atomic.Uint64              // 0x398
	forcedPark        atomic.Uint64              // 0x3a0
	svcLogs           atomic.Uint64              // 0x3a8
	irqCount          atomic.Uint64              // 0x3b0
	el1SP             uint64                     // 0x3b8
	el1ReturnPC       uint64                     // 0x3c0
	el1ReturnStatus   uint64                     // 0x3c8
	el0RetVal         uint64                     // 0x3d0
	inEL0             uint64                     // 0x3d8
	logRingAddr       uint64                     // 0x3e0
	activeRoutineIdx  uint64                     // 0x3e8
	activeIsExclusive uint64                     // 0x3f0
	curOnIRQ          uint64                     // 0x3f8
	curCtxVA          uint64                     // 0x400
	entryIsEL0        [MaxSlotRoutines]uint64    // 0x408..0x447
	entryRetired      [MaxSlotRoutines]uint64    // 0x448..0x487
	entryIsExclusive  [MaxSlotRoutines]uint64    // 0x488..0x4c7
	entryOnIRQ        [MaxSlotRoutines]uint64    // 0x4c8..0x507
	el1Callee         [12]uint64                 // 0x508..0x567
	stopPagePtr       uint64                     // 0x568
	isPresenter       uint64                     // 0x570
	svcPresents       atomic.Uint64              // 0x578
	presenterMBAddr   uint64                     // 0x580
	_                 uint64                     // 0x588
}

// InputFeedEvent is a pointer-free event sent from Core 0 to eff0's usb_input routine.
type InputFeedEvent struct {
	kind    uint32
	padIdx  uint32
	buttons uint32
	aux     uint32
	data    [8]byte
}

// InputFeedRing is a lock-free SPSC ring feeding raw input updates to eff0 (fixed offsets for asm).
type InputFeedRing struct {
	head   atomic.Uint64 // 0x00 (producer)
	_pad0  [7]uint64
	tail   atomic.Uint64 // 0x40 (consumer)
	_pad1  [7]uint64
	events [inputFeedCapacity]InputFeedEvent // 0x80
}

// InputSnapshot is the seqlocked L1-cached snapshot written by eff0's usb_input routine.
// Offsets are fixed by appcore_tamago.s and verified by TestAppCoreStructOffsets.
type InputSnapshot struct {
	Seq          uint64     // 0x00 (odd while updating, even when stable)
	Armed        uint32     // 0x08
	ChordFlags   uint32     // 0x0c
	PadCount     uint32     // 0x10
	_pad0        uint32     // 0x14
	PadButtons   [4]uint32  // 0x18
	PadAxes      [4][6]int16 // 0x28
	KbdHID       [8]uint8   // 0x58
	MouseDX      int16      // 0x60
	MouseDY      int16      // 0x62
	MouseButtons uint16     // 0x64
	_pad1        uint16     // 0x66
	GunX         uint16     // 0x68
	GunY         uint16     // 0x6a
	GunFlags     uint32     // 0x6c
	_pad2        [2]uint64  // 0x70 (pad to 0x80)
}

// AudioFifoRing is a pointer-free SPSC stereo s16le ring serviced by fes.routine.audio_fifo.
type AudioFifoRing struct {
	head    atomic.Uint64 // 0x00
	_       [7]uint64
	tail    atomic.Uint64 // 0x40
	_       [7]uint64
	drops   atomic.Uint64 // 0x80
	_       [7]uint64     // 0x88..0xbf reserved for future PCM1 DMA source binding
	samples [audioFifoCapacity]uint32 // 0xc0
}

// CpuHdmiHelperMailbox is the direct peer mailbox from hdmi_scanout slot to hdmi_helper slot.
type CpuHdmiHelperMailbox struct {
	reqSeq   atomic.Uint64 // 0x00
	argsAddr uint64        // 0x08
	opKind   uint64        // 0x10
	_        [5]uint64
	doneSeq  atomic.Uint64 // 0x40
	result   uint64        // 0x48
	_        [6]uint64
}

// CpuHdmiPrimaryMailbox is the mailbox from caller to hdmi_scanout slot.
type CpuHdmiPrimaryMailbox struct {
	reqSeq       atomic.Uint64 // 0x00
	bandAAddr    uint64        // 0x08
	bandBAddr    uint64        // 0x10
	helperActive uint64        // 0x18
	helperMBAddr uint64        // 0x20
	opKind       uint64        // 0x28
	_            [2]uint64
	doneSeq      atomic.Uint64 // 0x40
	result       uint64        // 0x48
	_            [6]uint64
}

// Static pointer-free BSS arenas for bare-metal secondary cores (never moved or scanned by GC).
var (
	appSlotCtrls        [SlotCount]AppSlotControl
	appInputFeed        InputFeedRing
	appInputSnap        InputSnapshot
	appAudioRing        AudioFifoRing
	appHelperMB         CpuHdmiHelperMailbox
	appPrimaryMB        CpuHdmiPrimaryMailbox
	appPresenterMB      AppPresenterMailbox
	appUSBCtx           [2]uint64 // [0]=&appInputFeed, [1]=&appInputSnap
	appInputNotify           atomic.Pointer[func()]
	appJITTeardownCount      atomic.Uint64
	appCoherentTeardownCount atomic.Uint64
	appCoherentQuarantineMu  sync.Mutex
	appCoherentQuarantine    [][]byte
)

// CleanAndReleaseCoherentBacking zeros and cleans backing memory once hardware
// revocation succeeded. When revoked is false, backing is permanently retained
// in a quarantine slice so GC cannot reclaim or reuse active DMA target pages.
func CleanAndReleaseCoherentBacking(backing []byte, pa uintptr, revoked bool) {
	if len(backing) == 0 {
		return
	}
	if !revoked {
		appCoherentQuarantineMu.Lock()
		appCoherentQuarantine = append(appCoherentQuarantine, backing)
		appCoherentQuarantineMu.Unlock()
		return
	}
	clear(backing)
	if pa == 0 {
		pa = uintptr(unsafe.Pointer(&backing[0]))
	}
	cleanCacheRange(pa, uintptr(len(backing)))
	appCoherentTeardownCount.Add(1)
}

// JITTeardownCount returns how many times a JIT arena has been zeroed and flushed on Stop.
func JITTeardownCount() uint64 { return appJITTeardownCount.Load() }

func notifyAppInput() {
	if fn := appInputNotify.Load(); fn != nil && *fn != nil {
		(*fn)()
	}
}

// AppSlotStatus captures live telemetry for one leased App Core slot.
type AppSlotStatus struct {
	Slot        SlotID
	WorkerIndex int
	Mode        uint64
	Routines    []string
	Loops       uint64
	Stats       []RoutineStats
	Faulted     bool
	FaultESR    uint64
	FaultELR    uint64
	FaultFAR    uint64
	FuseTrips   uint64
	ForcedPark  bool
	SVCLogs     uint64
	SVCPresents uint64
	IRQCount    uint64
}

// RoutineStats is a value snapshot of AppSlotStats.
type RoutineStats struct {
	Name         string
	Calls        uint64
	WorkSteps    uint64
	TotalTicks   uint64
	MaxStepTicks uint64
	Overruns     uint64
}

// SlotSession owns a leased set of secondary worker CPUs running App Core routines.
type SlotSession struct {
	pool          *Pool
	gic           *gic.Controller
	mu            sync.Mutex
	stopped       bool
	workerBySlot  [SlotCount]int
	cfgBySlot     [SlotCount]SlotConfig
	activeBySlot  [SlotCount]bool
	customBySlot  [SlotCount]bool
	hasHDMI       bool
	hdmiSlot      SlotID
	hasHelper     bool
	helperSlot    SlotID
	hasUSB        bool
	hasAudio      bool
	primaryReqSeq uint64
	hostStoppers  []func()
	hostWG        sync.WaitGroup

	// Phase 3 JIT teardown state.
	jitBytes   uint64
	jitBacking []byte

	// Phase 4 Tier B coherent arena state.
	coherentBytes           uint64
	coherentPA              uintptr
	coherentBacking         []byte
	coherentExternallyOwned bool
	onCoherentRelease       func() error

	// Phase 3 custom perf1 presenter state.
	isPresenter        bool
	presenterMu        sync.Mutex
	presenterBackend   PresenterBackend
	presenterSlots     [2]uintptr
	presenterCaptures  [3]uintptr
	presenterOverlayOn bool
	presenterOverlay   AppPresenterOverlay
	presenterDispSlot  uint8
	presenterDispSeq   uint32
	presenterCropped   bool
	presenterCropOK    bool
	presenterStopCh    chan struct{}
	presenterWG        sync.WaitGroup
}

// MediaHandler services asynchronous MediaRing requests posted by EL0t custom routines.
type MediaHandler func(req appcore.MediaReq, shared []byte) (status int32, transferred uint32)

// IsCustomRoutine reports whether name uses the "custom:<export>" prefix.
func IsCustomRoutine(name string) bool {
	return strings.HasPrefix(name, CustomRoutinePrefix) && len(name) > len(CustomRoutinePrefix)
}

// PollMediaRing drains pending requests from the shared MediaRing, invokes handler,
// and posts responses. Returns the number of requests processed.
func (s *SlotSession) PollMediaRing(handler MediaHandler) int {
	if s == nil || handler == nil {
		return 0
	}
	shared := appSharedArenaSlice()
	if len(shared) < appcore.MediaRingSize {
		return 0
	}
	ring := (*appcore.MediaRing)(unsafe.Pointer(&shared[0]))
	return ring.Service(uint64(len(shared)), func(req appcore.MediaReq) appcore.MediaResp {
		st, xfer := handler(req, shared)
		return appcore.MediaResp{
			Tag:              req.Tag,
			Status:           st,
			BytesTransferred: xfer,
		}
	})
}

// DrainAppCoreLog returns and clears buffered UTF-8 text written via SVC #1 log_utf8.
func (s *SlotSession) DrainAppCoreLog() string {
	return appLogRing.ReadAll()
}

// ResolveWorkerForSlot maps logical DE25 App Core slots onto online Pool worker indices.
// Exact Agilex 5 MPIDRs (0x300->perf1, 0x200->perf0, 0x100->eff0) take precedence.
func (p *Pool) ResolveWorkerForSlot(slot SlotID) (int, bool) {
	if p == nil {
		return -1, false
	}
	wantMPIDR := map[SlotID]uint64{
		SlotPerf1: 0x300,
		SlotPerf0: 0x200,
		SlotEff0:  0x100,
	}[slot]
	for i, s := range p.slots {
		if s.state.Load() == StateOnline && atomic.LoadUint64(&s.mpidr)&mpidrAffMask == wantMPIDR {
			return i, true
		}
	}
	// Deterministic fallback (e.g. QEMU virt flat Aff0 targets 1, 2, 3):
	// collect online workers, A76 first, map index 0->perf1, 1->perf0, 2->eff0.
	a76 := make([]int, 0, len(p.slots))
	others := make([]int, 0, len(p.slots))
	for i, s := range p.slots {
		if s.state.Load() != StateOnline {
			continue
		}
		if IsCortexA76(atomic.LoadUint64(&s.midr)) {
			a76 = append(a76, i)
		} else {
			others = append(others, i)
		}
	}
	ordered := append(a76, others...)
	pos := map[SlotID]int{SlotPerf1: 0, SlotPerf0: 1, SlotEff0: 2}[slot]
	if pos < len(ordered) {
		return ordered[pos], true
	}
	return -1, false
}

func (p *Pool) AcquireSlotSession(topo TopologyConfig) (*SlotSession, error) {
	if p == nil {
		return nil, ErrPoolClosed
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrPoolClosed
	}
	if p.activeSlots != nil {
		return nil, ErrSlotsActive
	}

	sess := &SlotSession{
		pool:         p,
		gic:          topo.GIC,
		workerBySlot: [SlotCount]int{-1, -1, -1},
		cfgBySlot: [SlotCount]SlotConfig{
			SlotEff0:  topo.Eff0,
			SlotPerf0: topo.Perf0,
			SlotPerf1: topo.Perf1,
		},
	}

	// Reset shared pointer-free mailboxes and rings before launching slots.
	appInputFeed = InputFeedRing{}
	appInputSnap = InputSnapshot{Armed: 1}
	appAudioRing = AudioFifoRing{}
	appHelperMB = CpuHdmiHelperMailbox{}
	appPrimaryMB = CpuHdmiPrimaryMailbox{}
	appPresenterMB = AppPresenterMailbox{}
	appLogRing = AppLogRing{}
	appActiveSharedSlice = nil
	appUSBCtx[0] = uint64(uintptr(unsafe.Pointer(&appInputFeed)))
	appUSBCtx[1] = uint64(uintptr(unsafe.Pointer(&appInputSnap)))
	if p.backend != nil {
		notifyFn := p.backend.SendEvent
		appInputNotify.Store(&notifyFn)
	}

	var parsedELF *appcore.ParsedELF
	var relocELF *appcore.RelocatedImage
	var elfPA uintptr
	usesCustom := false
	for sid := SlotID(0); sid < SlotCount; sid++ {
		cfg := sess.cfgBySlot[sid]
		if cfg.Mode == SlotModeOff || len(cfg.Routines) == 0 {
			continue
		}
		for _, r := range cfg.Routines {
			if IsCustomRoutine(r) {
				usesCustom = true
				sess.customBySlot[sid] = true
			}
			switch r {
			case BuiltinHDMIScanout:
				sess.hasHDMI = true
				sess.hdmiSlot = sid
			case BuiltinHDMIHelper:
				sess.hasHelper = true
				sess.helperSlot = sid
			case BuiltinUSBInput:
				sess.hasUSB = true
			case BuiltinAudioFIFO:
				sess.hasAudio = true
			}
		}
	}

	if topo.Perf1ScanoutPresenter && sess.customBySlot[SlotPerf1] {
		sess.isPresenter = true
		sess.presenterBackend = topo.PresenterBackend
		sess.presenterSlots = topo.PresenterScanoutSlots
		sess.presenterCaptures = topo.PresenterCaptureSlots
		sess.presenterCropOK = true
		sess.presenterDispSlot = 0
		if topo.PresenterBackend != nil {
			if back, bErr := topo.PresenterBackend.BackSlot(); bErr == nil && back <= 1 {
				sess.presenterDispSlot = back ^ 1
			}
		}
	}

	// Bump-allocate session arenas from the static 4 KiB-aligned noptrbss pool.
	poolSlice := appArenaPoolSlice()
	var poolOff uint64
	allocArena := func(bytes uint64) ([]byte, uintptr, error) {
		if bytes == 0 {
			return nil, 0, nil
		}
		aligned := (bytes + appPageBytes - 1) &^ (appPageBytes - 1)
		if poolOff+aligned > uint64(len(poolSlice)) {
			return nil, 0, fmt.Errorf("smp: appcore arena pool exhausted (need %d at %d / %d)", aligned, poolOff, len(poolSlice))
		}
		sl := poolSlice[poolOff : poolOff+aligned]
		poolOff += aligned
		clear(sl)
		return sl, uintptr(unsafe.Pointer(&sl[0])), nil
	}
	var sharedPA, jitPA, coherentPA uintptr
	var scratchPAs [SlotCount]uintptr
	sharedNeed := topo.SharedBytes
	if usesCustom && sharedNeed < appPageBytes {
		sharedNeed = appPageBytes
	}
	if sharedNeed > 0 && uint64(len(poolSlice)) >= sharedNeed {
		sl, pa, err := allocArena(sharedNeed)
		if err != nil {
			return nil, err
		}
		appActiveSharedSlice = sl
		sharedPA = pa
	}
	if usesCustom && topo.JITBytes > 0 {
		if topo.JITBytes > appMaxJITArena || topo.JITBytes%appPageBytes != 0 {
			return nil, fmt.Errorf("smp: invalid jit_bytes %d", topo.JITBytes)
		}
		sl, pa, err := allocArena(topo.JITBytes)
		if err != nil {
			return nil, err
		}
		sess.jitBytes = topo.JITBytes
		sess.jitBacking = sl
		jitPA = pa
	}
	if usesCustom && topo.CoherentBytes > 0 {
		if len(topo.CoherentPreallocated) > 0 {
			if uint64(len(topo.CoherentPreallocated)) != topo.CoherentBytes {
				return nil, fmt.Errorf("smp: preallocated coherent backing size %d != %d", len(topo.CoherentPreallocated), topo.CoherentBytes)
			}
			pa := topo.CoherentPreallocatedPA
			if pa == 0 {
				pa = uintptr(unsafe.Pointer(&topo.CoherentPreallocated[0]))
			}
			sess.coherentBytes = topo.CoherentBytes
			sess.coherentPA = pa
			sess.coherentBacking = topo.CoherentPreallocated
			sess.coherentExternallyOwned = true
			coherentPA = pa
		} else {
			sl, pa, err := CoherentArenaBacking(topo.CoherentBytes)
			if err != nil {
				return nil, err
			}
			clear(sl)
			cleanCacheRange(pa, uintptr(topo.CoherentBytes))
			sess.coherentBytes = topo.CoherentBytes
			sess.coherentPA = pa
			sess.coherentBacking = sl
			sess.onCoherentRelease = topo.OnCoherentRelease
			coherentPA = pa
			if topo.OnCoherentGrant != nil {
				if err := topo.OnCoherentGrant(pa, topo.CoherentBytes); err != nil {
					clear(sl)
					cleanCacheRange(pa, uintptr(topo.CoherentBytes))
					sess.coherentBacking = nil
					sess.onCoherentRelease = nil
					return nil, err
				}
			}
		}
	}
	if usesCustom && topo.ScratchBytes > 0 {
		for _, sid := range []SlotID{SlotPerf0, SlotPerf1, SlotEff0} {
			if !sess.customBySlot[sid] {
				continue
			}
			_, pa, err := allocArena(topo.ScratchBytes)
			if err != nil {
				return nil, err
			}
			scratchPAs[sid] = pa
		}
	}

	if usesCustom {
		if len(topo.AppCoreELF) == 0 {
			return nil, errors.New("smp: custom routine requested without AppCoreELF")
		}
		var err error
		parsedELF, err = appcore.ValidateELF(topo.AppCoreELF)
		if err != nil {
			return nil, err
		}
		if arena := appELFArenaSlice(); arena != nil {
			if int(parsedELF.MemSpan) > len(arena) {
				return nil, fmt.Errorf("smp: appcore ELF span %d exceeds arena %d", parsedELF.MemSpan, len(arena))
			}
			elfPA = uintptr(unsafe.Pointer(&arena[0]))
			relocELF, err = appcore.RelocateELF(parsedELF, appVAELFBase, arena)
			if err != nil {
				return nil, err
			}
			syncICacheRange(elfPA, uintptr(parsedELF.MemSpan))
			writeTrampoline()
		}
	}

	if sess.isPresenter {
		initBack := sess.presenterDispSlot ^ 1
		vp := appViewportPagePtr()
		clear(vp[:])
		binary.LittleEndian.PutUint16(vp[4:6], CpuHdmiOutWidth)
		binary.LittleEndian.PutUint16(vp[6:8], CpuHdmiOutHeight)
		binary.LittleEndian.PutUint32(vp[12:16], 1) // crop_960_allowed = 1 initially
		binary.LittleEndian.PutUint32(vp[16:20], uint32(initBack))
		cleanCacheRange(uintptr(unsafe.Pointer(&vp[0])), appPageBytes)

		appPresenterMB.backSlot.Store(uint64(initBack))
		appPresenterMB.cropAllowed.Store(1)
		appPresenterMB.overlayActive.Store(0)
		appPresenterMB.hwScanoutSlots[0] = uint64(sess.presenterSlots[0])
		appPresenterMB.hwScanoutSlots[1] = uint64(sess.presenterSlots[1])
		staging := appPresenterStagingSlice()
		clear(staging)
		appPresenterMB.stagingAddr = uint64(uintptr(unsafe.Pointer(&staging[0])))
		appPresenterMB.compArgs = CpuHdmiCompositeFullFrameArgs{
			Src:                appPresenterMB.stagingAddr,
			Dst:                uint64(sess.presenterSlots[initBack]),
			SrcStrideWords:     CpuHdmiOutWidth,
			OverlayStrideWords: CpuHdmiOutWidth,
			DstStrideWords:     CpuHdmiOutWidth,
			Height:             CpuHdmiOutHeight,
		}
	}

	appPrimaryMB.helperMBAddr = uint64(uintptr(unsafe.Pointer(&appHelperMB)))
	if sess.hasHelper {
		appPrimaryMB.helperActive = 1
	}

	freq := appCounterFreqHz()
	if freq == 0 {
		freq = 24_000_000
	}
	fuseTicks := (AppCoreFuseMS * freq) / 1000
	core0TTBR0 := readTTBR0()

	for _, sid := range []SlotID{SlotPerf0, SlotPerf1, SlotEff0} {
		cfg := sess.cfgBySlot[sid]
		if cfg.Mode == SlotModeOff || len(cfg.Routines) == 0 {
			continue
		}
		wIdx, ok := p.ResolveWorkerForSlot(sid)
		if !ok {
			continue
		}
		if p.leased[wIdx] {
			continue
		}
		ctrl := &appSlotCtrls[sid]
		*ctrl = AppSlotControl{
			mode:        cfg.Mode,
			numRoutines: uint64(len(cfg.Routines)),
			fuseTicks:   fuseTicks,
			logRingAddr: uint64(uintptr(unsafe.Pointer(&appLogRing))),
		}
		if cfg.MaxStepUS > 0 {
			ctrl.maxStepTick = (cfg.MaxStepUS * freq) / 1_000_000
		}
		if sess.customBySlot[sid] {
			stopPage := appStopPagePtr(sid)
			clear(stopPage[:])
			slotIsPresenter := sess.isPresenter && sid == SlotPerf1
			ctrl.isCustom = 1
			ctrl.core0TTBR0 = core0TTBR0
			ctrl.core0VBAR = uint64(secondaryVectorsAddr())
			ctrl.userStackTop = appVAStackTop
			ctrl.userTrampRet = appTrampRet
			ctrl.curCtxVA = appVACtx
			ctrl.stopPagePtr = uint64(uintptr(unsafe.Pointer(&stopPage[0])))
			if slotIsPresenter {
				ctrl.isPresenter = 1
				ctrl.presenterMBAddr = uint64(uintptr(unsafe.Pointer(&appPresenterMB)))
			}
			allowExec := topo.JITExecSlots[sid]
			if core0TTBR0 != 0 && relocELF != nil {
				ttbr, initDescs, err := buildSlotPageTables(slotMappingParams{
					sid:             sid,
					core0TTBR0:      core0TTBR0,
					elfImage:        relocELF,
					elfPA:           elfPA,
					scratchPA:       scratchPAs[sid],
					scratchBytes:    topo.ScratchBytes,
					sharedPA:        sharedPA,
					sharedBytes:     sharedNeed,
					jitPA:           jitPA,
					jitBytes:        topo.JITBytes,
					allowJITExec:    allowExec,
					coherentPA:      coherentPA,
					coherentBytes:   topo.CoherentBytes,
					mapMMIOCore:     topo.MMIOCore64K,
					hpsSliceOffset:  topo.HPSWindowOffset,
					hpsSliceBytes:   topo.HPSWindowBytes,
					isPresenter:     slotIsPresenter,
					hwScanoutSlots:  sess.presenterSlots,
					captureSlots:    sess.presenterCaptures,
					rasterBeaconPA:  topo.PresenterRasterBeacon,
					overlayActive:   false,
					initialBackSlot: sess.presenterDispSlot ^ 1,
				})
				if err != nil {
					p.activeSlots = sess
					p.mu.Unlock()
					_ = sess.Stop()
					p.mu.Lock()
					return nil, err
				}
				ctrl.slotTTBR0 = ttbr
				var capPresent [3]bool
				for c := 0; c < 3; c++ {
					capPresent[c] = sess.presenterCaptures[c] != 0
				}
				if slotIsPresenter {
					appPresenterMB.slotL2Desc = initDescs
					tPtr := appSlotTablePtr(sid)
					appPresenterMB.l2TableAddr = uint64(uintptr(unsafe.Pointer(&tPtr.l2Zero[0]))) + uint64(0x1c0*8)
				}
				populateCtxPage(ctxPageParams{
					sid:            sid,
					cntfrq:         freq,
					scratchBytes:   topo.ScratchBytes,
					sharedBytes:    sharedNeed,
					hpsBytes:       topo.HPSWindowBytes,
					jitBytes:       topo.JITBytes,
					allowJITExec:   allowExec,
					coherentBytes:  topo.CoherentBytes,
					mapMMIOCore:    topo.MMIOCore64K,
					isPresenter:    slotIsPresenter,
					capturePresent: capPresent,
					hasBeaconAlias: slotIsPresenter && !capPresent[0] && topo.PresenterRasterBeacon != 0,
					beaconOffset:   uint64(topo.PresenterRasterBeacon) & (appPageBytes - 1),
				})
			}
			if sess.gic != nil {
				targetMPIDR := atomic.LoadUint64(&p.slots[wIdx].mpidr)
				_ = sess.gic.InitSecondaryRedistributor(targetMPIDR, 1<<AppCoreStopSGI, 1<<AppCorePhysTimerPPI)
			}
		}
		for i, r := range cfg.Routines {
			if IsCustomRoutine(r) {
				expName := r[len(CustomRoutinePrefix):]
				if relocELF != nil {
					exp, ok := relocELF.Routines[expName]
					if !ok {
						p.activeSlots = sess
						p.mu.Unlock()
						_ = sess.Stop()
						p.mu.Lock()
						return nil, fmt.Errorf("smp: appcore.elf missing export %q", expName)
					}
					fn := exp.Step
					isExcl := uint64(0)
					if cfg.Mode == SlotModeExclusive {
						fn = exp.Run
						isExcl = 1
					}
					if fn == 0 {
						p.activeSlots = sess
						p.mu.Unlock()
						_ = sess.Stop()
						p.mu.Lock()
						return nil, fmt.Errorf("smp: appcore.elf export %q missing required entry", expName)
					}
					ctrl.entries[i] = AppSlotEntry{
						InitFn:    exp.Init,
						StepFn:    fn,
						QuiesceFn: exp.Quiesce,
						CtxAddr:   appVACtx,
					}
					ctrl.entryIsEL0[i] = 1
					ctrl.entryIsExclusive[i] = isExcl
					ctrl.entryOnIRQ[i] = exp.OnIRQ
				} else {
					ctrl.entryIsEL0[i] = 1
					if cfg.Mode == SlotModeExclusive {
						ctrl.entryIsExclusive[i] = 1
					}
				}
			} else {
				ctrl.entries[i] = appBuiltinEntry(r)
			}
		}

		p.leased[wIdx] = true
		sess.workerBySlot[sid] = wIdx
		sess.activeBySlot[sid] = true

		if err := sess.launchSlotLocked(sid, wIdx, ctrl); err != nil {
			p.activeSlots = sess
			p.mu.Unlock()
			_ = sess.Stop()
			p.mu.Lock()
			return nil, err
		}
	}

	if sess.isPresenter && sess.activeBySlot[SlotPerf1] {
		sess.presenterStopCh = make(chan struct{})
		sess.presenterWG.Add(1)
		go sess.servicePresenterLoop()
	}

	p.activeSlots = sess
	return sess, nil
}

// HasCustomPresenter reports whether perf1 owns a custom scanout_role="presenter" loop.
func (s *SlotSession) HasCustomPresenter() bool { return s != nil && s.isPresenter }

const (
	presenterTouchRectMagic  uint32 = 0x46544348 // "FTCH"
	presenterTouchRectOffset        = 0x400
	presenterTouchRectBytes         = 16
)

// DecodePresenterTouchBottomRect reads a seqlocked fes_presenter_touch_rect_t from
// shared[0x400..0x410), returning ok=false if absent, invalid, or out of 1280x720 bounds.
func DecodePresenterTouchBottomRect(shared []byte) (x, y, w, h int, ok bool) {
	if len(shared) < presenterTouchRectOffset+presenterTouchRectBytes {
		return 0, 0, 0, 0, false
	}
	rec := shared[presenterTouchRectOffset : presenterTouchRectOffset+presenterTouchRectBytes]
	for attempt := 0; attempt < 4; attempt++ {
		seq1 := atomic.LoadUint32((*uint32)(unsafe.Pointer(&rec[4])))
		if seq1 == 0 || (seq1&1) != 0 {
			return 0, 0, 0, 0, false
		}
		magic := binary.LittleEndian.Uint32(rec[0:4])
		rx := int(binary.LittleEndian.Uint16(rec[8:10]))
		ry := int(binary.LittleEndian.Uint16(rec[10:12]))
		rw := int(binary.LittleEndian.Uint16(rec[12:14]))
		rh := int(binary.LittleEndian.Uint16(rec[14:16]))
		seq2 := atomic.LoadUint32((*uint32)(unsafe.Pointer(&rec[4])))
		if seq1 == seq2 {
			if magic == presenterTouchRectMagic && rw > 0 && rh > 0 &&
				rx+rw <= CpuHdmiOutWidth && ry+rh <= CpuHdmiOutHeight {
				return rx, ry, rw, rh, true
			}
			return 0, 0, 0, 0, false
		}
	}
	return 0, 0, 0, 0, false
}

// PresenterTouchBottomRect returns the active bottom-LCD touch hitbox published by
// a custom perf1 presenter in shared_mem+0x400, or the default stacked bottom rect.
func (s *SlotSession) PresenterTouchBottomRect() (x, y, w, h int, ok bool) {
	if s == nil || !s.isPresenter {
		return 0, 0, 0, 0, false
	}
	if rx, ry, rw, rh, found := DecodePresenterTouchBottomRect(appActiveSharedSlice); found {
		return rx, ry, rw, rh, true
	}
	return 400, 360, 480, 360, true
}

// SetPresenterOverlay updates Tenfoot overlay state for a custom perf1 presenter.
// When overlay becomes active, hardware scanout slots are immediately revoked from
// EL0t, back slot writes are redirected to presenter_staging, crop_960 is disabled,
// and the current uncomposited frame is immediately composited with the overlay.
func (s *SlotSession) SetPresenterOverlay(view *AppPresenterOverlay) error {
	if s == nil || !s.isPresenter {
		return nil
	}
	s.presenterMu.Lock()
	defer s.presenterMu.Unlock()

	wasActive := s.presenterOverlayOn
	active := view != nil && view.Pixels != 0
	s.presenterOverlayOn = active
	if active {
		s.presenterOverlay = *view
		if s.presenterOverlay.StrideWords == 0 {
			s.presenterOverlay.StrideWords = CpuHdmiOutWidth
		}
	} else {
		s.presenterOverlay = AppPresenterOverlay{}
	}

	vp := appViewportPagePtr()
	writeViewport := func() {
		if active {
			picW := s.presenterOverlay.PictureWidth
			picH := s.presenterOverlay.PictureHeight
			if picW == 0 {
				picW = CpuHdmiOutWidth
			}
			if picH == 0 {
				picH = CpuHdmiOutHeight
			}
			binary.LittleEndian.PutUint16(vp[0:2], s.presenterOverlay.PictureX)
			binary.LittleEndian.PutUint16(vp[2:4], s.presenterOverlay.PictureY)
			binary.LittleEndian.PutUint16(vp[4:6], picW)
			binary.LittleEndian.PutUint16(vp[6:8], picH)
			var foc uint32
			if s.presenterOverlay.Focused {
				foc = 1
			}
			binary.LittleEndian.PutUint32(vp[8:12], foc)
			binary.LittleEndian.PutUint32(vp[12:16], 0) // crop_960_allowed = 0 while overlay visible
		} else {
			binary.LittleEndian.PutUint16(vp[0:2], 0)
			binary.LittleEndian.PutUint16(vp[2:4], 0)
			binary.LittleEndian.PutUint16(vp[4:6], CpuHdmiOutWidth)
			binary.LittleEndian.PutUint16(vp[6:8], CpuHdmiOutHeight)
			binary.LittleEndian.PutUint32(vp[8:12], 0)
			var allow uint32
			if s.presenterCropOK {
				allow = 1
			}
			binary.LittleEndian.PutUint32(vp[12:16], allow)
		}
		binary.LittleEndian.PutUint32(vp[16:20], uint32(appPresenterMB.backSlot.Load()&1))
		cleanCacheRange(uintptr(unsafe.Pointer(&vp[0])), appPageBytes)
	}

	if active {
		appPresenterMB.cropAllowed.Store(0)
	} else {
		writeViewport()
		var allow uint64
		if s.presenterCropOK {
			allow = 1
		}
		appPresenterMB.cropAllowed.Store(allow)
	}

	// Prepare compArgs for EL1 / Core 0 NEON compositing.
	var flags uint64
	if active {
		if s.presenterOverlay.LeftNonEmpty {
			flags |= CpuHdmiFullFrameLeftNonEmpty
		}
		if s.presenterOverlay.RightNonEmpty {
			flags |= CpuHdmiFullFrameRightNonEmpty
		}
		appPresenterMB.compArgs.Overlay = uint64(s.presenterOverlay.Pixels)
		appPresenterMB.compArgs.OverlayStrideWords = uint64(s.presenterOverlay.StrideWords)
		appPresenterMB.compArgs.RowMask = uint64(uintptr(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0])))
		appPresenterMB.compArgs.Flags = flags
	} else {
		appPresenterMB.compArgs.Overlay = 0
		appPresenterMB.compArgs.RowMask = 0
		appPresenterMB.compArgs.Flags = 0
	}

	var ovFlag uint64
	if active {
		ovFlag = 1
	}
	appPresenterMB.overlayActive.Store(ovFlag)

	// Immediately revoke both hardware scanout slots when transitioning into active overlay.
	if active && !wasActive {
		// Snapshot current uncomposited front slot into presenter_staging for raw capture & instant re-composite.
		if s.presenterSlots[s.presenterDispSlot] != 0 {
			s.snapshotFrontToStagingLocked()
		}
	}
	nextBack := uint8(appPresenterMB.backSlot.Load())
	if nextBack > 1 {
		nextBack = s.presenterDispSlot ^ 1
	}
	descs := computePresenterL2Descs(appSlotTablePtr(SlotPerf1), nextBack, active)
	appPresenterMB.slotL2Desc = descs
	applyPresenterL2Descs(SlotPerf1, descs)

	// Immediately composite & present the overlay over the last uncomposited frame.
	if active && s.presenterBackend != nil && s.presenterSlots[0] != 0 && s.presenterSlots[1] != 0 {
		hwBack := s.presenterDispSlot ^ 1
		if s.presenterCropped {
			_ = s.presenterBackend.SetScanoutCrop(false)
		}
		comp := CpuHdmiCompositeFullFrameArgs{
			Src:                appPresenterMB.stagingAddr,
			Overlay:            uint64(s.presenterOverlay.Pixels),
			Dst:                uint64(s.presenterSlots[hwBack]),
			SrcStrideWords:     CpuHdmiOutWidth,
			OverlayStrideWords: uint64(s.presenterOverlay.StrideWords),
			DstStrideWords:     CpuHdmiOutWidth,
			RowMask:            uint64(uintptr(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0]))),
			Flags:              flags,
			Height:             CpuHdmiOutHeight,
		}
		stagingSlice := appPresenterStagingSlice()
		registerCpuHdmiHostValue(unsafe.Pointer(&comp), unsafe.Sizeof(comp))
		registerCpuHdmiHostValue(unsafe.Pointer(&stagingSlice[0]), uintptr(len(stagingSlice)))
		registerCpuHdmiHostValue(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0]), uintptr(len(s.presenterOverlay.RowCenterNonEmpty)))
		s.pool.backend.ExecLocal(KernelCpuHdmiCompositeFullFrame(), uint64(uintptr(unsafe.Pointer(&comp))), 0, 0, 0)
		UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0]))
		UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&stagingSlice[0]))
		UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&comp))
		s.presenterBackend.OrderStores()
		if dispSeq, err := s.presenterBackend.PublishScanoutSlot(hwBack); err == nil {
			s.presenterDispSlot = hwBack
			s.presenterDispSeq = dispSeq
			s.presenterCropped = false
			appPresenterMB.compArgs.Dst = uint64(s.presenterSlots[hwBack^1])
		}
	}
	if active {
		// Publish overlay_focused=1 only after L2 revocation/redirection,
		// compArgs.Dst, and initial composited flip are all complete.
		writeViewport()
	}
	return nil
}

func (s *SlotSession) snapshotFrontToStagingLocked() {
	frontPA := s.presenterSlots[s.presenterDispSlot]
	if frontPA == 0 {
		return
	}
	staging := appPresenterStagingSlice()
	dst := unsafe.Slice((*uint32)(unsafe.Pointer(&staging[0])), CpuHdmiOutWidth*CpuHdmiOutHeight)
	if s.presenterCropped {
		for y := 0; y < CpuHdmiOutHeight; y++ {
			srcRow := unsafe.Slice((*uint32)(resolveHostPtr(uint64(frontPA)+uint64(y)*CpuHdmiPictureWidth*4)), CpuHdmiPictureWidth)
			row := dst[y*CpuHdmiOutWidth : (y+1)*CpuHdmiOutWidth]
			for x := 0; x < CpuHdmiPictureLeft; x++ {
				row[x] = cpuHdmiOpaqueAlphaMask
			}
			copy(row[CpuHdmiPictureLeft:CpuHdmiPictureLeft+CpuHdmiPictureWidth], srcRow)
			for x := CpuHdmiPictureLeft + CpuHdmiPictureWidth; x < CpuHdmiOutWidth; x++ {
				row[x] = cpuHdmiOpaqueAlphaMask
			}
		}
	} else {
		src := unsafe.Slice((*uint32)(resolveHostPtr(uint64(frontPA))), CpuHdmiOutWidth*CpuHdmiOutHeight)
		copy(dst, src)
	}
}

func (s *SlotSession) servicePresenterLoop() {
	defer s.presenterWG.Done()
	var handled uint64
	for {
		req := appPresenterMB.reqSeq.Load()
		if req != handled {
			s.presenterMu.Lock()
			slotIdx := uint8(appPresenterMB.slotIndex)
			crop := appPresenterMB.crop960 != 0
			ovActive := s.presenterOverlayOn
			didComp := appPresenterMB.didComposite != 0
			appPresenterMB.didComposite = 0

			var res int64
			targetHWSlot := slotIdx
			if s.presenterBackend == nil || slotIdx > 1 {
				res = -22 // -EINVAL
			} else if ovActive {
				targetHWSlot = s.presenterDispSlot ^ 1
				if !didComp && s.presenterSlots[targetHWSlot] != 0 {
					// Race guard: overlay turned on just after perf1 checked overlayActive.
					// Snapshot slotIdx into staging and composite before publishing.
					if s.presenterSlots[slotIdx] != 0 {
						src := unsafe.Slice((*uint32)(resolveHostPtr(uint64(s.presenterSlots[slotIdx]))), CpuHdmiOutWidth*CpuHdmiOutHeight)
						staging := appPresenterStagingSlice()
						dst := unsafe.Slice((*uint32)(unsafe.Pointer(&staging[0])), CpuHdmiOutWidth*CpuHdmiOutHeight)
						copy(dst, src)
					}
					var flags uint64
					if s.presenterOverlay.LeftNonEmpty {
						flags |= CpuHdmiFullFrameLeftNonEmpty
					}
					if s.presenterOverlay.RightNonEmpty {
						flags |= CpuHdmiFullFrameRightNonEmpty
					}
					comp := CpuHdmiCompositeFullFrameArgs{
						Src:                appPresenterMB.stagingAddr,
						Overlay:            uint64(s.presenterOverlay.Pixels),
						Dst:                uint64(s.presenterSlots[targetHWSlot]),
						SrcStrideWords:     CpuHdmiOutWidth,
						OverlayStrideWords: uint64(s.presenterOverlay.StrideWords),
						DstStrideWords:     CpuHdmiOutWidth,
						RowMask:            uint64(uintptr(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0]))),
						Flags:              flags,
						Height:             CpuHdmiOutHeight,
					}
					stagingSlice := appPresenterStagingSlice()
					registerCpuHdmiHostValue(unsafe.Pointer(&comp), unsafe.Sizeof(comp))
					registerCpuHdmiHostValue(unsafe.Pointer(&stagingSlice[0]), uintptr(len(stagingSlice)))
					registerCpuHdmiHostValue(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0]), uintptr(len(s.presenterOverlay.RowCenterNonEmpty)))
					s.pool.backend.ExecLocal(KernelCpuHdmiCompositeFullFrame(), uint64(uintptr(unsafe.Pointer(&comp))), 0, 0, 0)
					UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.presenterOverlay.RowCenterNonEmpty[0]))
					UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&stagingSlice[0]))
					UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&comp))
				}
				_ = s.presenterBackend.SetScanoutCrop(false)
				s.presenterBackend.OrderStores()
				dispSeq, err := s.presenterBackend.PublishScanoutSlot(targetHWSlot)
				if err != nil {
					res = -5 // -EIO
				} else {
					s.presenterDispSlot = targetHWSlot
					s.presenterDispSeq = dispSeq
					s.presenterCropped = false
				}
			} else {
				if err := s.presenterBackend.SetScanoutCrop(crop); err != nil {
					if crop {
						s.presenterCropOK = false
						appPresenterMB.cropAllowed.Store(0)
						crop = false
					}
				}
				s.presenterBackend.OrderStores()
				dispSeq, err := s.presenterBackend.PublishScanoutSlot(targetHWSlot)
				if err != nil {
					res = -5 // -EIO
				} else {
					s.presenterDispSlot = targetHWSlot
					s.presenterDispSeq = dispSeq
					s.presenterCropped = crop
				}
			}

			nextBack := slotIdx ^ 1
			appPresenterMB.result = res
			appPresenterMB.backSlot.Store(uint64(nextBack))
			vp := appViewportPagePtr()
			atomic.StoreUint32((*uint32)(unsafe.Pointer(&vp[16])), uint32(nextBack))
			nextHWBack := s.presenterDispSlot ^ 1
			appPresenterMB.compArgs.Dst = uint64(s.presenterSlots[nextHWBack])
			appPresenterMB.slotL2Desc = computePresenterL2Descs(appSlotTablePtr(SlotPerf1), nextBack, ovActive)
			handled = req
			appPresenterMB.doneSeq.Store(handled)
			s.pool.backend.SendEvent()
			s.presenterMu.Unlock()
			continue
		}
		select {
		case <-s.presenterStopCh:
			return
		default:
			runtime.Gosched()
		}
	}
}

// CapturePresenterFrame returns an RGB24 frame from a custom perf1 presenter.
// source="display" reads the host-owned front hardware scanout slot (including overlay);
// source="raw" (and "auto") first reads a committed FPGA capture slot when present,
// falling back to uncomposited presenter_staging when overlay is active, or the
// uncomposited front hardware scanout slot otherwise.
func (s *SlotSession) CapturePresenterFrame(source string) (AppPresenterFrame, error) {
	if s == nil || !s.isPresenter {
		return AppPresenterFrame{}, errors.New("smp: custom perf1 presenter not active")
	}
	if source == "" {
		source = "auto"
	}
	if source != "auto" && source != "raw" && source != "display" {
		return AppPresenterFrame{}, errors.New("smp: frame source must be auto, raw, or display")
	}
	s.presenterMu.Lock()
	defer s.presenterMu.Unlock()

	if source != "display" {
		if cf, ok := s.tryCaptureRawSlotLocked(); ok {
			return cf, nil
		}
	}

	rgb := make([]byte, CpuHdmiOutWidth*CpuHdmiOutHeight*3)
	if source != "display" && s.presenterOverlayOn {
		staging := appPresenterStagingSlice()
		words := unsafe.Slice((*uint32)(unsafe.Pointer(&staging[0])), CpuHdmiOutWidth*CpuHdmiOutHeight)
		for i, px := range words {
			rgb[i*3+0] = byte(px >> 16)
			rgb[i*3+1] = byte(px >> 8)
			rgb[i*3+2] = byte(px)
		}
		return AppPresenterFrame{
			Source:        "raw",
			CaptureFormat: "bgrx8888",
			Width:         CpuHdmiOutWidth,
			Height:        CpuHdmiOutHeight,
			Stride:        CpuHdmiOutWidth * 3,
			Sequence:      s.presenterDispSeq,
			RGB24:         rgb,
		}, nil
	}

	frontPA := s.presenterSlots[s.presenterDispSlot]
	if frontPA == 0 {
		return AppPresenterFrame{}, errors.New("smp: presenter front slot unavailable")
	}
	if s.presenterCropped {
		for y := 0; y < CpuHdmiOutHeight; y++ {
			words := unsafe.Slice((*uint32)(resolveHostPtr(uint64(frontPA)+uint64(y)*CpuHdmiPictureWidth*4)), CpuHdmiPictureWidth)
			dst := rgb[(y*CpuHdmiOutWidth+CpuHdmiPictureLeft)*3 : (y*CpuHdmiOutWidth+CpuHdmiPictureLeft+CpuHdmiPictureWidth)*3]
			for x, px := range words {
				dst[x*3+0] = byte(px >> 16)
				dst[x*3+1] = byte(px >> 8)
				dst[x*3+2] = byte(px)
			}
		}
	} else {
		words := unsafe.Slice((*uint32)(resolveHostPtr(uint64(frontPA))), CpuHdmiOutWidth*CpuHdmiOutHeight)
		for i, px := range words {
			rgb[i*3+0] = byte(px >> 16)
			rgb[i*3+1] = byte(px >> 8)
			rgb[i*3+2] = byte(px)
		}
	}
	outSrc := "display"
	if source == "raw" {
		outSrc = "raw"
	}
	return AppPresenterFrame{
		Source:        outSrc,
		CaptureFormat: "bgrx8888",
		Width:         CpuHdmiOutWidth,
		Height:        CpuHdmiOutHeight,
		Stride:        CpuHdmiOutWidth * 3,
		Sequence:      s.presenterDispSeq,
		RGB24:         rgb,
	}, nil
}

const (
	presenterCapMagicBGRX   uint32 = 0x31435646 // "FVC1"
	presenterCapMagicRGB565 uint32 = 0x36355646 // "FV56"
	presenterCapMagicIndex8 uint32 = 0x31495646 // "FVI1"
	presenterCapMagicBGR888 uint32 = 0x34325646 // "FV24"
	presenterCapTrailerOff         = appCaptureSlotBytes - 64
	presenterCapPaletteOff         = 0x1FF800
)

func (s *SlotSession) tryCaptureRawSlotLocked() (AppPresenterFrame, bool) {
	bestIdx := -1
	var bestSeq uint32
	var bestDims uint32
	var bestMagic uint32
	for i := 0; i < 3; i++ {
		base := s.presenterCaptures[i]
		if base == 0 {
			continue
		}
		trailer := unsafe.Slice((*uint32)(resolveHostPtr(uint64(base)+presenterCapTrailerOff)), 16)
		seq := trailer[0]
		dims := trailer[1]
		magic := trailer[4]
		if seq == 0 {
			continue
		}
		switch magic {
		case presenterCapMagicBGRX, presenterCapMagicRGB565, presenterCapMagicIndex8, presenterCapMagicBGR888:
		default:
			continue
		}
		w := int(dims & 0x3FF)
		h := int((dims >> 16) & 0x3FF)
		if w <= 0 || w > CpuHdmiMaxSrcWidth || h <= 0 || h > CpuHdmiMaxSrcHeight {
			continue
		}
		if bestIdx < 0 || seq-bestSeq < 0x80000000 && seq != bestSeq {
			bestIdx = i
			bestSeq = seq
			bestDims = dims
			bestMagic = magic
		}
	}
	if bestIdx < 0 {
		return AppPresenterFrame{}, false
	}
	base := uint64(s.presenterCaptures[bestIdx])
	w := int(bestDims & 0x3FF)
	h := int((bestDims >> 16) & 0x3FF)
	rgb := make([]byte, w*h*3)
	var fmtName string
	switch bestMagic {
	case presenterCapMagicBGR888:
		fmtName = "fv24"
		for y := 0; y < h; y++ {
			src := unsafe.Slice((*byte)(resolveHostPtr(base+uint64(y)*600*4)), w*3)
			dst := rgb[y*w*3 : (y+1)*w*3]
			copy(dst, src)
			for x := 0; x < len(dst); x += 3 {
				dst[x], dst[x+2] = dst[x+2], dst[x]
			}
		}
	case presenterCapMagicRGB565:
		fmtName = "fv56"
		packed := (w + 1) >> 1
		for y := 0; y < h; y++ {
			words := unsafe.Slice((*uint32)(resolveHostPtr(base+uint64(y)*400*4)), packed)
			dst := rgb[y*w*3 : (y+1)*w*3]
			for x := 0; x < w; x++ {
				v := uint16(words[x>>1] >> ((x & 1) * 16))
				r5, g6, b5 := (v>>11)&0x1F, (v>>5)&0x3F, v&0x1F
				dst[x*3+0] = byte((r5 << 3) | (r5 >> 2))
				dst[x*3+1] = byte((g6 << 2) | (g6 >> 4))
				dst[x*3+2] = byte((b5 << 3) | (b5 >> 2))
			}
		}
	case presenterCapMagicIndex8:
		fmtName = "fvi1"
		pal := unsafe.Slice((*uint32)(resolveHostPtr(base+presenterCapPaletteOff)), 256)
		packed := (w + 3) >> 2
		for y := 0; y < h; y++ {
			words := unsafe.Slice((*uint32)(resolveHostPtr(base+uint64(y)*200*4)), packed)
			dst := rgb[y*w*3 : (y+1)*w*3]
			for x := 0; x < w; x++ {
				idx := byte(words[x>>2] >> ((x & 3) * 8))
				px := pal[idx]
				dst[x*3+0] = byte(px >> 16)
				dst[x*3+1] = byte(px >> 8)
				dst[x*3+2] = byte(px)
			}
		}
	default:
		fmtName = "fvc1"
		for y := 0; y < h; y++ {
			words := unsafe.Slice((*uint32)(resolveHostPtr(base+uint64(y)*800*4)), w)
			dst := rgb[y*w*3 : (y+1)*w*3]
			for x := 0; x < w; x++ {
				px := words[x]
				dst[x*3+0] = byte(px >> 16)
				dst[x*3+1] = byte(px >> 8)
				dst[x*3+2] = byte(px)
			}
		}
	}
	// Post-check sequence and magic for tear-free snapshot.
	trailer := unsafe.Slice((*uint32)(resolveHostPtr(base+presenterCapTrailerOff)), 16)
	if trailer[0] != bestSeq || trailer[4] != bestMagic {
		return AppPresenterFrame{}, false
	}
	return AppPresenterFrame{
		Source:        "raw",
		CaptureFormat: fmtName,
		Width:         uint32(w),
		Height:        uint32(h),
		Stride:        uint32(w * 3),
		Sequence:      bestSeq,
		RGB24:         rgb,
	}, true
}

// HasHDMIScanout reports whether fes.routine.hdmi_scanout is allocated in this topology.
func (s *SlotSession) HasHDMIScanout() bool { return s != nil && s.hasHDMI }

// HasHDMIHelper reports whether fes.routine.hdmi_helper is allocated on a dedicated slot.
func (s *SlotSession) HasHDMIHelper() bool { return s != nil && s.hasHelper }

// HasUSBInput reports whether fes.routine.usb_input is allocated.
func (s *SlotSession) HasUSBInput() bool { return s != nil && s.hasUSB }

// HasAudioFIFO reports whether fes.routine.audio_fifo is allocated.
func (s *SlotSession) HasAudioFIFO() bool { return s != nil && s.hasAudio }

// IsSlotActive reports whether sid is running on a leased hardware worker.
func (s *SlotSession) IsSlotActive(sid SlotID) bool {
	return s != nil && sid < SlotCount && s.activeBySlot[sid]
}

// WorkerForSlot returns the leased worker index for sid, or (-1, false).
func (s *SlotSession) WorkerForSlot(sid SlotID) (int, bool) {
	if s == nil || sid >= SlotCount || !s.activeBySlot[sid] {
		return -1, false
	}
	return s.workerBySlot[sid], true
}

// InputFeed returns the SPSC ring feeding raw input updates to eff0's usb_input routine.
func (s *SlotSession) InputFeed() *InputFeedRing { return &appInputFeed }

// AudioRing returns the SPSC stereo audio ring serviced by audio_fifo.
func (s *SlotSession) AudioRing() *AudioFifoRing { return &appAudioRing }

// PushKeyboard queues a boot-protocol 8-byte keyboard report for eff0's usb_input routine.
func (r *InputFeedRing) PushKeyboard(rep [8]byte) bool {
	head := r.head.Load()
	tail := r.tail.Load()
	if head-tail >= inputFeedCapacity {
		return false
	}
	r.events[head%inputFeedCapacity] = InputFeedEvent{
		kind: inputEventKeyboard,
		data: rep,
	}
	r.head.Store(head + 1)
	notifyAppInput()
	return true
}

// PushPad queues a controller state update for eff0's usb_input routine.
func (r *InputFeedRing) PushPad(padIdx uint32, buttons uint32) bool {
	if padIdx >= 4 {
		return false
	}
	head := r.head.Load()
	tail := r.tail.Load()
	if head-tail >= inputFeedCapacity {
		return false
	}
	r.events[head%inputFeedCapacity] = InputFeedEvent{
		kind:    inputEventPad,
		padIdx:  padIdx,
		buttons: buttons,
	}
	r.head.Store(head + 1)
	notifyAppInput()
	return true
}

// SetArmed queues an arm/disarm update for guest input forwarding.
func (r *InputFeedRing) SetArmed(armed bool) bool {
	head := r.head.Load()
	tail := r.tail.Load()
	if head-tail >= inputFeedCapacity {
		return false
	}
	var flag uint32
	if armed {
		flag = 1
	}
	r.events[head%inputFeedCapacity] = InputFeedEvent{
		kind:    inputEventArm,
		buttons: flag,
	}
	r.head.Store(head + 1)
	notifyAppInput()
	return true
}

// InputSnapshot reads a consistent snapshot using the seqlock protocol (or host mutex under -race).
func (s *SlotSession) InputSnapshot() InputSnapshot {
	return readInputSnapshot()
}

// PushSample appends one packed stereo s16le frame (L in low 16, R in high 16) to the audio ring.
func (r *AudioFifoRing) PushSample(stereo uint32) bool {
	head := r.head.Load()
	tail := r.tail.Load()
	if head-tail >= audioFifoCapacity {
		r.drops.Add(1)
		return false
	}
	r.samples[head%audioFifoCapacity] = stereo
	r.head.Store(head + 1)
	return true
}

// ScaleCpuHdmiBands runs bandA (and optional bandB concurrently via direct peer
// CpuHdmiHelperMailbox if hdmi_helper is leased) on the allocated hdmi_scanout slot.
func (s *SlotSession) ScaleCpuHdmiBands(bandA, bandB *CpuHdmiScaleBandArgs) error {
	return s.runCpuHdmiBands(KernelCpuHdmiScaleBand(), cpuHdmiOpScaleBand, unsafe.Pointer(bandA), unsafe.Pointer(bandB), unsafe.Sizeof(*bandA))
}

// CompositeFullFrameBands is ScaleCpuHdmiBands for KernelCpuHdmiCompositeFullFrame:
// each band is a full-width part of the picture.
func (s *SlotSession) CompositeFullFrameBands(bandA, bandB *CpuHdmiCompositeFullFrameArgs) error {
	return s.runCpuHdmiBands(KernelCpuHdmiCompositeFullFrame(), cpuHdmiOpFullFrame, unsafe.Pointer(bandA), unsafe.Pointer(bandB), unsafe.Sizeof(*bandA))
}

// CopyCpuHdmiBands is ScaleCpuHdmiBands for KernelCpuHdmiCopy.
func (s *SlotSession) CopyCpuHdmiBands(bandA, bandB *CpuHdmiCopyArgs) error {
	return s.runCpuHdmiBands(KernelCpuHdmiCopy(), cpuHdmiOpCopy, unsafe.Pointer(bandA), unsafe.Pointer(bandB), unsafe.Sizeof(*bandA))
}

func (s *SlotSession) runCpuHdmiBands(k Kernel, op uint64, bandA, bandB unsafe.Pointer, argBytes uintptr) error {
	if s == nil {
		return ErrPoolClosed
	}
	if !s.hasHDMI {
		return ErrHDMISlotDisabled
	}
	if bandA == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return ErrPoolClosed
	}

	registerCpuHdmiHostValue(bandA, argBytes)
	defer UnregisterCpuHdmiHostBuffer(bandA)
	if bandB != nil {
		registerCpuHdmiHostValue(bandB, argBytes)
		defer UnregisterCpuHdmiHostBuffer(bandB)
	}

	// Hardware fallback when the target has fewer than 3 secondary cores (e.g. single-core QEMU).
	if !s.activeBySlot[s.hdmiSlot] {
		s.pool.backend.ExecLocal(k, uint64(uintptr(bandA)), 0, 0, 0)
		if bandB != nil {
			s.pool.backend.ExecLocal(k, uint64(uintptr(bandB)), 0, 0, 0)
		}
		s.pool.backend.WindowWriteFence()
		runtime.KeepAlive(bandA)
		runtime.KeepAlive(bandB)
		return nil
	}

	nextSeq := s.primaryReqSeq + 1
	appPrimaryMB.opKind = op
	appPrimaryMB.bandAAddr = uint64(uintptr(bandA))
	if bandB != nil {
		appPrimaryMB.bandBAddr = uint64(uintptr(bandB))
	} else {
		appPrimaryMB.bandBAddr = 0
	}
	if s.hasHelper && s.activeBySlot[s.helperSlot] {
		appPrimaryMB.helperActive = 1
	} else {
		appPrimaryMB.helperActive = 0
	}
	s.primaryReqSeq = nextSeq
	appPrimaryMB.reqSeq.Store(nextSeq)
	s.pool.backend.SendEvent()

	for appPrimaryMB.doneSeq.Load() != nextSeq {
		if s.stopped {
			return ErrPoolClosed
		}
		s.pool.backend.WaitEvent()
		runtime.Gosched()
	}
	runtime.KeepAlive(bandA)
	runtime.KeepAlive(bandB)
	return nil
}

// CompositeOverlayBand executes an ARGB8888 overlay composite (or black fill)
// on the leased hdmi_scanout slot (splitting across hdmi_helper when active and
// height >= 48) so CPU 0 stays off steady-state scanout DDR writes.
func (s *SlotSession) CompositeOverlayBand(args *CpuHdmiCompositeBandArgs) error {
	if s == nil {
		return ErrPoolClosed
	}
	if !s.hasHDMI {
		return ErrHDMISlotDisabled
	}
	if args == nil || args.OyBegin >= args.OyEnd {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return ErrPoolClosed
	}

	bandA := *args
	rows := args.OyEnd - args.OyBegin
	split := rows >= 48 && s.hasHelper && s.activeBySlot[s.helperSlot]
	var bandB CpuHdmiCompositeBandArgs
	if split {
		mid := args.OyBegin + rows/2
		bandA.OyEnd = mid
		bandB = *args
		bandB.OyBegin = mid
	}

	registerCpuHdmiHostValue(unsafe.Pointer(&bandA), unsafe.Sizeof(bandA))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&bandA))
	if split {
		registerCpuHdmiHostValue(unsafe.Pointer(&bandB), unsafe.Sizeof(bandB))
		defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&bandB))
	}

	if !s.activeBySlot[s.hdmiSlot] {
		s.pool.backend.ExecLocal(KernelCpuHdmiCompositeBand(), uint64(uintptr(unsafe.Pointer(&bandA))), 0, 0, 0)
		s.pool.backend.WindowWriteFence()
		runtime.KeepAlive(&bandA)
		return nil
	}

	nextSeq := s.primaryReqSeq + 1
	appPrimaryMB.opKind = cpuHdmiOpCompositeBand
	appPrimaryMB.bandAAddr = uint64(uintptr(unsafe.Pointer(&bandA)))
	if split {
		appPrimaryMB.bandBAddr = uint64(uintptr(unsafe.Pointer(&bandB)))
		appPrimaryMB.helperActive = 1
	} else {
		appPrimaryMB.bandBAddr = 0
		appPrimaryMB.helperActive = 0
	}
	s.primaryReqSeq = nextSeq
	appPrimaryMB.reqSeq.Store(nextSeq)
	s.pool.backend.SendEvent()

	for appPrimaryMB.doneSeq.Load() != nextSeq {
		if s.stopped {
			return ErrPoolClosed
		}
		s.pool.backend.WaitEvent()
		runtime.Gosched()
	}
	runtime.KeepAlive(&bandA)
	runtime.KeepAlive(&bandB)
	return nil
}

// ConvertRGBAToPremultARGB converts a 1280x720 packed RGBA8888 framebuffer into
// premultiplied ARGB8888 on the leased hdmi_scanout Cortex-A76 slot.
func (s *SlotSession) ConvertRGBAToPremultARGB(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, rowMask *[CpuHdmiOutHeight]uint8) (leftNonEmpty, rightNonEmpty, centerNonEmpty bool, err error) {
	if s == nil {
		return false, false, false, ErrPoolClosed
	}
	if !s.hasHDMI {
		return false, false, false, ErrHDMISlotDisabled
	}
	if srcBase == 0 || dstBase == 0 || rowMask == nil || srcStride < CpuHdmiOutWidth*4 || dstStride < CpuHdmiOutWidth*4 {
		return false, false, false, errors.New("smp: invalid CPU HDMI overlay conversion geometry")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false, false, false, ErrPoolClosed
	}

	var summary [4]uint32
	convArgs := CpuHdmiOverlayConvertArgs{
		Src:        uint64(srcBase),
		Dst:        uint64(dstBase),
		SrcStride:  uint64(srcStride),
		DstStride:  uint64(dstStride),
		RowMaskOut: uint64(uintptr(unsafe.Pointer(&rowMask[0]))),
		SummaryOut: uint64(uintptr(unsafe.Pointer(&summary[0]))),
		Width:      CpuHdmiOutWidth,
		Height:     CpuHdmiOutHeight,
	}
	registerCpuHdmiHostValue(unsafe.Pointer(&convArgs), unsafe.Sizeof(convArgs))
	registerCpuHdmiHostValue(unsafe.Pointer(&summary[0]), unsafe.Sizeof(summary))
	registerCpuHdmiHostValue(unsafe.Pointer(&rowMask[0]), uintptr(len(rowMask)))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&convArgs))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&summary[0]))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&rowMask[0]))

	if !s.activeBySlot[s.hdmiSlot] {
		s.pool.backend.ExecLocal(KernelCpuHdmiOverlayConvert(), uint64(uintptr(unsafe.Pointer(&convArgs))), 0, 0, 0)
		s.pool.backend.WindowWriteFence()
		runtime.KeepAlive(&convArgs)
		runtime.KeepAlive(&summary)
		runtime.KeepAlive(rowMask)
		return summary[0] != 0, summary[1] != 0, summary[2] != 0, nil
	}

	nextSeq := s.primaryReqSeq + 1
	appPrimaryMB.opKind = cpuHdmiOpOverlayConvert
	appPrimaryMB.bandAAddr = uint64(uintptr(unsafe.Pointer(&convArgs)))
	appPrimaryMB.bandBAddr = 0
	appPrimaryMB.helperActive = 0
	s.primaryReqSeq = nextSeq
	appPrimaryMB.reqSeq.Store(nextSeq)
	s.pool.backend.SendEvent()

	for appPrimaryMB.doneSeq.Load() != nextSeq {
		if s.stopped {
			return false, false, false, ErrPoolClosed
		}
		s.pool.backend.WaitEvent()
		runtime.Gosched()
	}
	runtime.KeepAlive(&convArgs)
	runtime.KeepAlive(&summary)
	runtime.KeepAlive(rowMask)
	return summary[0] != 0, summary[1] != 0, summary[2] != 0, nil
}

// Status returns per-slot telemetry snapshots for all leased slots.
func (s *SlotSession) Status() []AppSlotStatus {
	if s == nil {
		return nil
	}
	var out []AppSlotStatus
	for sid := SlotID(0); sid < SlotCount; sid++ {
		if !s.activeBySlot[sid] {
			continue
		}
		ctrl := &appSlotCtrls[sid]
		cfg := s.cfgBySlot[sid]
		stats := make([]RoutineStats, len(cfg.Routines))
		for i, name := range cfg.Routines {
			st := &ctrl.stats[i]
			stats[i] = RoutineStats{
				Name:         name,
				Calls:        st.Calls.Load(),
				WorkSteps:    st.WorkSteps.Load(),
				TotalTicks:   st.TotalTicks.Load(),
				MaxStepTicks: st.MaxStepTicks.Load(),
				Overruns:     st.Overruns.Load(),
			}
		}
		out = append(out, AppSlotStatus{
			Slot:        sid,
			WorkerIndex: s.workerBySlot[sid],
			Mode:        cfg.Mode,
			Routines:    append([]string(nil), cfg.Routines...),
			Loops:       ctrl.loops.Load(),
			Stats:       stats,
			Faulted:     ctrl.faulted.Load() != 0,
			FaultESR:    ctrl.faultESR,
			FaultELR:    ctrl.faultELR,
			FaultFAR:    ctrl.faultFAR,
			FuseTrips:   ctrl.fuseTrips.Load(),
			ForcedPark:  ctrl.forcedPark.Load() != 0,
			SVCLogs:     ctrl.svcLogs.Load(),
			SVCPresents: ctrl.svcPresents.Load(),
			IRQCount:    ctrl.irqCount.Load(),
		})
	}
	return out
}

// Stop signals all leased App Core slots to quiesce, waits for exit, and returns
// their hardware workers to Pool. Idempotent.
func (s *SlotSession) Stop() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	for _, fn := range s.hostStoppers {
		fn()
	}
	s.mu.Unlock()

	// Signal every active hardware slot concurrently, then wake via SEV.
	for sid := SlotID(0); sid < SlotCount; sid++ {
		if s.activeBySlot[sid] {
			ctrl := &appSlotCtrls[sid]
			ctrl.stopReq.Store(1)
			if ctrl.stopPagePtr != 0 {
				atomic.StoreUint32((*uint32)(unsafe.Pointer(&appStopPagePtr(sid)[0])), 1)
			}
		}
	}
	s.pool.backend.SendEvent()

	// Wait up to 5 ms for cooperative exit; force-park any unparked custom slot via GIC SGI 1.
	deadline := s.pool.backend.Now().Add(AppCoreStopGraceMS)
	for s.pool.backend.Now().Before(deadline) {
		allParked := true
		for sid := SlotID(0); sid < SlotCount; sid++ {
			if s.activeBySlot[sid] && appSlotCtrls[sid].parked.Load() == 0 {
				allParked = false
				break
			}
		}
		if allParked {
			break
		}
		runtime.Gosched()
	}
	if s.gic != nil {
		for sid := SlotID(0); sid < SlotCount; sid++ {
			if s.activeBySlot[sid] && s.customBySlot[sid] && appSlotCtrls[sid].parked.Load() == 0 {
				wIdx := s.workerBySlot[sid]
				if wIdx >= 0 && wIdx < len(s.pool.slots) {
					targetMPIDR := atomic.LoadUint64(&s.pool.slots[wIdx].mpidr)
					s.gic.SendSGITo(targetMPIDR, AppCoreStopSGI)
				}
			}
		}
	}

	var firstErr error
	for sid := SlotID(0); sid < SlotCount; sid++ {
		if !s.activeBySlot[sid] {
			continue
		}
		wIdx := s.workerBySlot[sid]
		if err := s.waitSlotStopped(sid, wIdx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.hostWG.Wait()
	if s.presenterStopCh != nil {
		close(s.presenterStopCh)
		s.presenterWG.Wait()
		s.presenterStopCh = nil
	}

	// Phase 4 Tier B coherent arena teardown order:
	// 1. unmap EL0t coherent aliases once workers park,
	// 2. if owned by SlotSession, release controller grant (drain + clear + hold),
	// 3. zero backing RAM and clean D-cache only when revocation succeeded;
	//    otherwise quarantine backing permanently.
	coherentRevoked := true
	if !s.coherentExternallyOwned && s.onCoherentRelease != nil {
		if err := s.onCoherentRelease(); err != nil {
			coherentRevoked = false
			if firstErr == nil {
				firstErr = err
			}
		}
		s.onCoherentRelease = nil
	}
	// Phase 3 clean teardown: unmap JIT/presenter/coherent aliases, zero JIT and
	// coherent backing pages, clean D-cache, and broadcast IC IALLUIS so no
	// generated code survives Stop().
	for sid := SlotID(0); sid < SlotCount; sid++ {
		if s.activeBySlot[sid] && s.customBySlot[sid] {
			clearSlotJITMappings(sid)
			clearSlotCoherentMappings(sid)
			if s.isPresenter && sid == SlotPerf1 {
				clearSlotPresenterMappings(sid)
			}
		}
	}
	if !s.coherentExternallyOwned && len(s.coherentBacking) > 0 {
		CleanAndReleaseCoherentBacking(s.coherentBacking, s.coherentPA, coherentRevoked)
	}
	s.coherentBacking = nil
	s.coherentPA = 0
	s.coherentBytes = 0
	if len(s.jitBacking) > 0 {
		clear(s.jitBacking)
		cleanCacheRange(uintptr(unsafe.Pointer(&s.jitBacking[0])), uintptr(len(s.jitBacking)))
		flushICacheAllIS()
		appJITTeardownCount.Add(1)
		s.jitBacking = nil
	}

	s.pool.mu.Lock()
	for sid := SlotID(0); sid < SlotCount; sid++ {
		if s.activeBySlot[sid] {
			wIdx := s.workerBySlot[sid]
			if wIdx >= 0 && wIdx < len(s.pool.leased) {
				s.pool.leased[wIdx] = false
			}
		}
	}
	if s.pool.activeSlots == s {
		appInputNotify.Store(nil)
		s.pool.activeSlots = nil
	}
	s.pool.mu.Unlock()
	return firstErr
}
