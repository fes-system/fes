// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	stdimage "image"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/atapaged"
	"github.com/fes-system/fes/platform/de25runtime/atapicd"
	"github.com/fes-system/fes/platform/de25runtime/audiotap"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/model3loader"
	"github.com/fes-system/fes/platform/de25runtime/mpu401"
	"github.com/fes-system/fes/platform/de25runtime/ndsloader"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/pc386net"
	"github.com/fes-system/fes/platform/de25runtime/pc386serial"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Enclosing configuration budget; shorter control/command limits remain separate.
// Kept equal to firmware NANO_SDM_TRANSFER_US by the profile contract test.
const sourceOperationTimeout = 25 * time.Second

type ProgramServiceState string

const (
	ProgramReady          ProgramServiceState = "ready"
	ProgramLoading        ProgramServiceState = "loading"
	ProgramRunning        ProgramServiceState = "running"
	ProgramReturning      ProgramServiceState = "returning"
	ProgramParked         ProgramServiceState = "parked"
	ProgramRebootRequired ProgramServiceState = "reboot_required"
)

var (
	ErrProgramBusy    = errors.New("native program service: another operation is active")
	ErrProgramSession = errors.New("native program service: stale session or generation")
	ErrProgramRetired = errors.New("native program service: reboot required; resources retained")
)

// Status is a cached application view. Owner identifies this boot, Generation
// identifies this service's requests; neither is a hardware permission.
type ProgramServiceStatus struct {
	State            ProgramServiceState
	Owner            uint64
	Generation       uint64
	Identity         fabricmodel.PackageIdentity
	ROMReceiptSHA256 string `json:"rom_receipt_sha256,omitempty"`
	TapeSHA256       string `json:"tape_sha256,omitempty"`
	TapeBytes        int    `json:"tape_bytes,omitempty"`
	DiskSHA256       string `json:"disk_sha256,omitempty"`
	DiskBytes        int    `json:"disk_bytes,omitempty"`
	Held             bool
	Error            string
}

// A later frontend call must not replace the cached failure with the generic
// retired sentinel. This formats observations only; it never queries hardware.
func (v ProgramServiceStatus) retiredError() error {
	if v.State == ProgramRebootRequired && v.Error != "" {
		return fmt.Errorf("%w: %s", ErrProgramRetired, v.Error)
	}
	return ErrProgramRetired
}

// ProgramSession can only be minted by Launch. Copies refer to the same private
// service; a returned, foreign or fabricated handle cannot perform control I/O.
type ProgramSession struct {
	service    *programService
	generation uint64
}

func (s ProgramSession) Generation() uint64 { return s.generation }

// ProgramService serializes request-driven retained loads and control-only
// computer sessions. Its actual platform calls are the same ProgramLoader,
// transfer, ComputerSession and SD-return operations as the bounded diagnostic.
// It supplies no normal programming profile, display grant or boot proof.
// Keep this handle (including after constructor errors) and its platform arena
// until reboot. Copies share all mutable state and cannot replay a transition.
type ProgramService struct{ state *programService }

type programService struct {
	operation      sync.Mutex
	storageMu      sync.Mutex
	presentMu      sync.Mutex
	presentDone    chan struct{}
	presentWaiters int
	bulkTransfers  int
	viewMu         sync.Mutex
	view           ProgramServiceStatus
	loader         *ProgramLoader
	store          *packagestore.Store
	reserve        func([]byte) (*Region, error)
	limits         computer.Limits
	plan           *StoredConfigurationPlan
	transfer       *ConfigurationTransfer
	computer       *ComputerSession
	closed         bool
	rearm          bool
	backendClaimed            bool
	capabilities              uint32
	machineModel              uint16 // Last acknowledged fes.machine.model commit for this launch, under viewMu.
	coreV2Active              bool
	coreV2Capabilities        uint64
	coreV2KeyEvents           bool
	coreV2LastAnalog          [cg.FesCoreGamepadPortCount][2]int8
	misterLastAnalog          [4][4]int8
	misterKeyboard            mistershell.Keyboard
	misterKeyboardPending     atomic.Bool
	misterShellActive         bool
	scanoutDMAReady           bool
	execution                 ProgramFetchObservation
	launchTrace    func(ProgramServiceStatus, string, error)
	menu               *programServiceMenu
	workerPool         *smp.Pool
	gic                *gic.Controller
	cpuHdmi                   programCpuHdmi
	appCoreMedia              appCoreMediaState
	loadingMu                 sync.Mutex
	loadingLastFrame          *stdimage.RGBA
	loadingPicture            *stdimage.RGBA
	cpuHdmiBackendOpen        func(context.Context, *programService, ProgramServiceStatus) (cpuhdmi.Backend, error)
	prShellCpuHdmiBackendOpen func(context.Context, *programService) (cpuhdmi.Backend, error)
	sessionDisplay            programSessionDisplay
	sessionDisplayBackendOpen func(context.Context, *programService, ProgramServiceStatus) (sessionDisplayBackend, error)
	preferences     *ProgramPreferences
	optionLibrary   optionLibrary
	settings        launchSettings
	gamepadAttached func() bool
	network        *network.Controller
	networkStartup *network.Controller // Retain a partial startup; never reuse it after failure.
	networkCancel  context.CancelFunc  // Stops owned workers only; never a DMA fence.
	watchdogKick   func() error
	hpsWindowOpen  func(ctx context.Context, generation uint64, span uint64) (*hpswindow.Window, error)
	coherentOpen   func(ctx context.Context, bytes uint64, generation uint64) (*activeCoherentArena, error)
	coherent       *activeCoherentArena
	wallClockNow   func() time.Time
	window         *hpswindow.Window
	audioMu           sync.Mutex
	audioTap          *audiotap.Tap
	audioPCM1         audiotap.PCM1Source
	audioDriverMu     sync.Mutex
	misterShellDriver *mistershell.Driver
	misterDirectSystem  protocol.System
	misterDiscCleanup   func()
	misterBackupID      protocol.MediaRecordIdentity
	misterBackupLayout  string
	misterBackupRev     string
	misterBackupInitial []byte
	ataServer      *atapaged.Server
	atapiCdServer  *atapicd.Service
	mpu401Server   *mpu401.Service
	pc386NetServer       *pc386net.Service
	pc386NetHost         atomic.Pointer[func() pc386net.HostNet]
	pc386SerialServer    *pc386serial.Service
	pc386SerialPending   *protocol.SerialSettings
	pc386SerialTransport atomic.Pointer[func() pc386serial.Transport]
	model3Loader   *model3loader.Loader
	model3Saved    *model3loader.Persistence
	model3GameID   string
	ndsLoader      *ndsloader.Loader
	ndsGameID      string
	ndsCardSHA256  string
	saveMemory     *saveMemory

	prShellStore          *prshell.Store
	prShellSession        *prshell.Session
	prShellPresentFrame   func(context.Context, *stdimage.RGBA) error
	prShellActive         bool
	prShellRunning        bool
	prShellAtaState       programMediaUnitState
	prShellGen            uint64
	prShellDesc           corepackage.Descriptor
	prShellCaps           uint32
	prShellBusy           atomic.Bool
	prShellPackageID      string
	prShellLoadingPkgID    string
	prShellLoadingBuildID  string
	prShellLoadingCoherent bool
	prShellBridges        *FirmwareBridges
	prShellOpened         BridgeSnapshot
	prShellOpenedKnown    bool
	ataBaseCloser     io.Closer
	dataLayout        computer.DataLayout
	dataSaveKey       string
	dataCoreID        string
	dataGameID        string
	dataLayoutID      string
	dataRevision      string
	launchOptions        *LibraryLaunchOptions
	pendingZX81Tape      []byte
	pendingZX81Frozen    bool
	pendingMu            sync.Mutex
	pendingFlushMu       sync.Mutex
	pendingCoreCaptures   []pendingCoreCapture
	pendingMediaCaptures  []pendingMediaCapture
	pendingModel3Captures []pendingModel3Capture
	pendingNDSCaptures    []pendingNDSCapture
	mediaUnits           [cg.FesCoreMediaUnitCount]programMediaUnitState
	skipPersistence   bool
	devMode           bool
	devPersistent     bool
	activeDesc        corepackage.Descriptor
	activeROMLink     *corepackage.ROMLinkIdentity
	activeMediaPaths  [2]string
	activeTrackPaths      []string

	misterPadActions map[string]string // replaced on each arcade load; never mutate in place
}

// StagedATADiskLaunch describes a staged hard-disk image and CHS geometry for library launch.
type StagedATADiskLaunch struct {
	Path     string
	Size     int64
	SHA256   string
	Geometry protocol.DiskGeometry
}

// StagedFloppyLaunch describes a pre-resolved floppy image and persistence binding for pc386 launch.
type StagedFloppyLaunch struct {
	Unit           uint8
	Data           []byte
	BaseMediaID    string
	WriteProtected bool
}

// StagedCDLaunch describes a staged ISO CD-ROM image for library launch.
type StagedCDLaunch struct {
	Path   string
	Size   int64
	SHA256 string
}

// StagedMidiLaunch carries per-launch MPU-401 synth enablement and an optional
// pre-parsed SoundFont admitted before the FPGA is quiesced or reprogrammed.
type StagedMidiLaunch struct {
	Enabled   bool
	SoundFont *mpu401.SoundFont
}

// LibraryLaunchOptions supplies optional persistent library bindings for uploaded core launches.
type LibraryLaunchOptions struct {
	Persistent bool
	GameID     string
	ATADisk    *StagedATADiskLaunch
	Floppies   []StagedFloppyLaunch
	CD         *StagedCDLaunch
	Midi       *StagedMidiLaunch
	Serial     *protocol.SerialSettings
	Net        *protocol.NetSettings
	Model3     *StagedModel3Launch
	NDS        *StagedNDSLaunch
}

// SetPC386NetHost registers the dynamic host-network provider for DE25 pc386
// paravirt Ethernet launches. Passing nil clears the provider.
func (s *ProgramService) SetPC386NetHost(provider func() pc386net.HostNet) {
	if s == nil || s.state == nil {
		return
	}
	if provider == nil {
		s.state.pc386NetHost.Store(nil)
		return
	}
	s.state.pc386NetHost.Store(&provider)
}

func (p *programService) currentPC386NetHost() pc386net.HostNet {
	if p == nil {
		return nil
	}
	fn := p.pc386NetHost.Load()
	if fn == nil || *fn == nil {
		return nil
	}
	return (*fn)()
}

// SetPC386SerialTransport registers the dynamic TCP transport provider for DE25
// pc386 COM1 serial bridge launches. Passing nil clears the provider.
func (s *ProgramService) SetPC386SerialTransport(provider func() pc386serial.Transport) {
	if s == nil || s.state == nil {
		return
	}
	if provider == nil {
		s.state.pc386SerialTransport.Store(nil)
		return
	}
	s.state.pc386SerialTransport.Store(&provider)
}

func (p *programService) currentPC386SerialTransport() pc386serial.Transport {
	if p == nil {
		return nil
	}
	fn := p.pc386SerialTransport.Load()
	if fn == nil || *fn == nil {
		return nil
	}
	return (*fn)()
}

type pendingCoreCapture struct {
	coreID      string
	gameID      string
	layoutID    string
	expectedRev string
	words       []uint16
}

type pendingMediaCapture struct {
	id          protocol.MediaRecordIdentity
	layoutID    string
	expectedRev string
	data        []byte
}

func (p *programService) enqueuePendingCoreCapture(cap pendingCoreCapture) {
	cap.words = slices.Clone(cap.words)
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for i, existing := range p.pendingCoreCaptures {
		if existing.coreID == cap.coreID && existing.gameID == cap.gameID && existing.layoutID == cap.layoutID {
			p.pendingCoreCaptures[i] = cap
			return
		}
	}
	p.pendingCoreCaptures = append(p.pendingCoreCaptures, cap)
}

func (p *programService) enqueuePendingMediaCapture(cap pendingMediaCapture) {
	cap.data = bytes.Clone(cap.data)
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for i, existing := range p.pendingMediaCaptures {
		if existing.id == cap.id {
			p.pendingMediaCaptures[i] = cap
			return
		}
	}
	p.pendingMediaCaptures = append(p.pendingMediaCaptures, cap)
}

func (p *programService) hasPendingCoreCaptureFor(coreID, gameID string) bool {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for _, c := range p.pendingCoreCaptures {
		if c.coreID == coreID && (gameID == "" || c.gameID == gameID) {
			return true
		}
	}
	return false
}

func (p *programService) hasPendingMediaCaptureFor(id protocol.MediaRecordIdentity) bool {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	for _, m := range p.pendingMediaCaptures {
		if m.id == id {
			return true
		}
	}
	return false
}

func (p *programService) flushPendingPersistenceLocked(ctx context.Context) error {
	if p == nil || p.store == nil {
		return nil
	}
	p.pendingFlushMu.Lock()
	defer p.pendingFlushMu.Unlock()
	p.pendingMu.Lock()
	cores := append([]pendingCoreCapture(nil), p.pendingCoreCaptures...)
	media := append([]pendingMediaCapture(nil), p.pendingMediaCaptures...)
	m3 := append([]pendingModel3Capture(nil), p.pendingModel3Captures...)
	nds := append([]pendingNDSCapture(nil), p.pendingNDSCaptures...)
	p.pendingMu.Unlock()
	if len(cores) == 0 && len(media) == 0 && len(m3) == 0 && len(nds) == 0 {
		return nil
	}
	var remCores []pendingCoreCapture
	var remMedia []pendingMediaCapture
	var remM3 []pendingModel3Capture
	var remNDS []pendingNDSCapture
	var firstErr error
	for _, c := range cores {
		var saveErr error
		if c.gameID != "" {
			_, saveErr = p.store.WriteGameCoreData(ctx, c.coreID, c.gameID, c.layoutID, c.expectedRev, c.words)
		} else if len(c.words) >= 2 {
			_, saveErr = p.store.WriteCoreData(ctx, c.coreID, c.expectedRev, protocol.PaddleSpeed(c.words[0]), c.words[1])
		}
		if saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
			remCores = append(remCores, c)
			if firstErr == nil {
				firstErr = saveErr
			}
		}
	}
	for _, m := range media {
		_, saveErr := p.store.SaveMediaRecord(ctx, m.id, m.layoutID, m.expectedRev, m.data)
		if saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
			remMedia = append(remMedia, m)
			if firstErr == nil {
				firstErr = saveErr
			}
		}
	}
	for _, c := range m3 {
		saveErr := p.store.SaveModel3Persistence(ctx, c.gameID, c.saved)
		if saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
			remM3 = append(remM3, c)
			if firstErr == nil {
				firstErr = saveErr
			}
		}
	}
	for _, c := range nds {
		saveErr := p.store.SaveNDSBackup(ctx, c.gameID, c.cardSHA256, c.data)
		if saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
			remNDS = append(remNDS, c)
			if firstErr == nil {
				firstErr = saveErr
			}
		}
	}
	p.pendingMu.Lock()
	p.pendingCoreCaptures = remCores
	p.pendingMediaCaptures = remMedia
	p.pendingModel3Captures = remM3
	p.pendingNDSCaptures = remNDS
	p.pendingMu.Unlock()
	if len(remCores) == 0 && len(remMedia) == 0 && len(remM3) == 0 && len(remNDS) == 0 {
		p.viewMu.Lock()
		if p.view.State == ProgramReady {
			p.view.Error = ""
		}
		p.viewMu.Unlock()
	}
	return firstErr
}

// FlushPendingPersistence retries publishing any unsaved canonical core or media
// captures retained across a prior recoverable storage failure during Stop.
func (s *ProgramService) FlushPendingPersistence(ctx context.Context) error {
	if s == nil || s.state == nil {
		return ErrProgramSession
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p := s.state
	unlock := p.lockSharedStorage()
	defer unlock()
	err := p.flushPendingPersistenceLocked(ctx)
	if err != nil {
		if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
			return errors.Join(err, leaseErr)
		}
	}
	return err
}

// ErrMediaBusy reports that a media path is currently held by the active core session.
var ErrMediaBusy = errors.New("native program service: media is in use")

func mediaPathMatches(active, candidate string) bool {
	if active == "" || candidate == "" {
		return false
	}
	active = strings.TrimPrefix(active, "/")
	candidate = strings.TrimPrefix(candidate, "/")
	if active == "" || candidate == "" {
		return false
	}
	prefix := FESData3MountPrefix + "/"
	if strings.HasPrefix(active, prefix) || strings.HasPrefix(candidate, prefix) {
		return active == candidate || strings.HasPrefix(active, candidate+"/")
	}
	if strings.EqualFold(active, candidate) {
		return true
	}
	return len(active) > len(candidate) && active[len(candidate)] == '/' && strings.EqualFold(active[:len(candidate)], candidate)
}

func (p *programService) isMediaInUse(path string) bool {
	if p == nil || path == "" {
		return false
	}
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	for _, name := range p.activeTrackPaths {
		if mediaPathMatches(name, path) {
			return true
		}
	}
	return mediaPathMatches(p.activeMediaPaths[0], path) || mediaPathMatches(p.activeMediaPaths[1], path)
}

// RunWithStorageIfMediaIdle acquires the SD storage lock and runs action
// only if fesPath is not held by the running core or an open base image.
func (s *ProgramService) RunWithStorageIfMediaIdle(ctx context.Context, fesPath string, action func(context.Context) error) error {
	return s.RunWithStorageIfAllMediaIdle(ctx, []string{fesPath}, action)
}

// RunWithStorageIfAllMediaIdle acquires the SD storage lock and runs action
// only if none of fesPaths (or their descendants) are held by the running core.
func (s *ProgramService) RunWithStorageIfAllMediaIdle(ctx context.Context, fesPaths []string, action func(context.Context) error) error {
	if s == nil || s.state == nil || ctx == nil || action == nil {
		return ErrProgramSession
	}
	return s.RunWithStorage(ctx, func(runCtx context.Context) error {
		for _, fesPath := range fesPaths {
			if s.state.isMediaInUse(fesPath) {
				return ErrMediaBusy
			}
		}
		return action(runCtx)
	})
}

// NewProgramService takes exclusive lifecycle ownership of this verifier once.
// The caller supplies the owned store, permanent arena and bounded platform
// clock/yield hooks. A package cannot choose any of those resources.
func NewProgramService(loader *ProgramLoader, store *packagestore.Store, reserve func([]byte) (*Region, error), limits computer.Limits) (*ProgramService, error) {
	if loader == nil || loader.boot == nil || store == nil || reserve == nil ||
		limits.Now == nil || limits.Yield == nil || limits.Timeout <= 0 || limits.Timeout > time.Second || limits.MaxPolls == 0 || limits.MaxPolls > 64 {
		return nil, errors.New("native program service: owned loader/store/arena and bounded limits required")
	}
	v := loader.boot
	v.computerMu.Lock()
	if v.computerServiceClaimed || v.computerGeneration != 0 {
		v.computerMu.Unlock()
		return nil, errors.New("native program service: lifecycle already claimed")
	}
	v.computerServiceClaimed = true
	v.computerMu.Unlock()
	p := &programService{loader: loader, store: store, reserve: reserve, limits: limits,
		view: ProgramServiceStatus{State: ProgramReady, Held: true}}
	s := &ProgramService{p}
	receipt, err := store.ActiveReceipt()
	if err != nil {
		return s, p.fail(err)
	}
	// The real SiP context service rejects an active SD device lease. This
	// cached owner is only the application's request token. NewTransfer still
	// verifies the immutable boot source and exact owner after SD containment.
	p.view.Owner = receipt.Owner
	return s, nil
}

// SetGamepadAttached registers a nonblocking callback reporting whether any
// physical or virtual gamepad is currently attached.
func (s *ProgramService) SetGamepadAttached(fn func() bool) {
	if s == nil || s.state == nil {
		return
	}
	p := s.state
	p.viewMu.Lock()
	p.gamepadAttached = fn
	p.viewMu.Unlock()
}

func (p *programService) isGamepadAttached() bool {
	if p == nil {
		return false
	}
	p.viewMu.Lock()
	fn := p.gamepadAttached
	p.viewMu.Unlock()
	return fn != nil && fn()
}

// SharedStorage reports whether the service uses a concurrent PIO SD lease.
func (s *ProgramService) SharedStorage() bool {
	return s != nil && s.state != nil && s.state.store != nil && s.state.store.Shared()
}

func (p *programService) lockSharedStorage() func() {
	if p == nil || p.store == nil || !p.store.Shared() {
		return func() {}
	}
	p.storageMu.Lock()
	return p.storageMu.Unlock
}

func (s *ProgramService) Status() ProgramServiceStatus {
	if s == nil || s.state == nil {
		return ProgramServiceStatus{State: ProgramRebootRequired, Error: ErrProgramRetired.Error()}
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	return p.view
}

// Capabilities returns the advertised fes.computer capability bitmap for the
// active running session, or 0 if session is inactive or stale.
func (s *ProgramService) Capabilities(session ProgramSession) uint32 {
	if s == nil || s.state == nil || session.Generation() == 0 {
		return 0
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning || session.service != p || session.generation != p.view.Generation {
		return 0
	}
	return p.capabilities
}

// RunningMachineModel returns the active fes.machine.model word for this
// presentation. Reading the published view needs no storage or guest traffic.
func (s *ProgramService) RunningMachineModel(coreID, packageID string, generation uint64) (uint16, bool) {
	if s == nil || s.state == nil {
		return 0, false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	v := &p.view
	if v.State != ProgramRunning || v.Identity.CoreID != coreID || v.Identity.PackageID != packageID ||
		v.Generation != generation || p.capabilities&cg.FesComputerCapabilityMachineModel == 0 {
		return 0, false
	}
	return p.machineModel, true
}

// GamepadCapable reports whether controller button inputs should route to the
// active session (via fes.gamepad.ports on fes.computer, fes.input.gamepad on
// fes.core 2.0, or fes.gamepad 1.0 on fes.mister-shell).
func (s *ProgramService) GamepadCapable(session ProgramSession) bool {
	if s == nil || s.state == nil || session.Generation() == 0 {
		return false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning || session.service != p || session.generation != p.view.Generation {
		return false
	}
	if p.coreV2Active {
		return p.coreV2Capabilities&cg.FesCoreCapabilityInputGamepad != 0
	}
	return p.capabilities&cg.FesComputerCapabilityGamepadPorts != 0 || p.misterShellActive || p.model3Loader != nil || p.ndsLoader != nil || p.view.Identity.CoreID == protocol.DreamcastCore || p.view.Identity.CoreID == protocol.Model3Core || p.view.Identity.CoreID == protocol.NDSCore
}

// KeyboardUsesEvents reports whether the active running session accepts keyboard
// input via the event queue instead of HID rows.
func (s *ProgramService) KeyboardUsesEvents(session ProgramSession) bool {
	if s == nil || s.state == nil || session.Generation() == 0 {
		return false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning || session.service != p || session.generation != p.view.Generation {
		return false
	}
	if p.coreV2Active {
		return p.coreV2KeyEvents
	}
	return p.capabilities&cg.FesComputerCapabilityKeyboardEvents != 0
}

// PointerCapable reports whether the active running session accepts relative pointer input.
func (s *ProgramService) PointerCapable(session ProgramSession) bool {
	if s == nil || s.state == nil || session.Generation() == 0 {
		return false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning || session.service != p || session.generation != p.view.Generation {
		return false
	}
	if p.coreV2Active {
		return p.coreV2Capabilities&cg.FesCoreCapabilityInputPointer != 0
	}
	return p.capabilities&cg.FesComputerCapabilityMouseRelative != 0
}

// HasMultiMedia reports whether the active running session exposes multi-unit or removable media.
func (s *ProgramService) HasMultiMedia(session ProgramSession) bool {
	if s == nil || s.state == nil || session.Generation() == 0 {
		return false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning || session.service != p || session.generation != p.view.Generation {
		return false
	}
	if p.coreV2Active {
		return p.coreV2Capabilities&(cg.FesCoreCapabilityStorageRemovable|cg.FesCoreCapabilityStorageBlock) != 0
	}
	return p.capabilities&(cg.FesComputerCapabilityMediaC64Disk|
		cg.FesComputerCapabilityMediaAtariStFloppy|
		cg.FesComputerCapabilityMediaSpectrumDisk|
		cg.FesComputerCapabilityMediaPcxtFloppy|
		cg.FesComputerCapabilityMediaPcFloppy|
		cg.FesComputerCapabilityMediaAtaDisk) != 0
}

// IsMisterShell reports whether session is running on fes.mister-shell.
func (s *ProgramService) IsMisterShell(session ProgramSession) bool {
	if s == nil || s.state == nil || session.Generation() == 0 {
		return false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	return p.view.State == ProgramRunning && session.service == p && session.generation == p.view.Generation && p.misterShellActive
}

func (p *programService) publish(view ProgramServiceStatus) {
	p.viewMu.Lock()
	p.view = view
	if view.State != ProgramRunning {
		p.capabilities = 0
		p.machineModel = 0 // Fresh configuration starts at model zero, including volatile launches.
		p.coreV2Active = false
		p.coreV2Capabilities = 0
		p.coreV2KeyEvents = false
		p.coreV2LastAnalog = [cg.FesCoreGamepadPortCount][2]int8{}
		p.misterLastAnalog = [4][4]int8{}
		p.misterKeyboard.Reset()
		p.misterKeyboardPending.Store(false)
		p.misterShellActive = false
		p.scanoutDMAReady = false
	}
	p.viewMu.Unlock()
}

func (s *ProgramService) begin(ctx context.Context) (*programService, ProgramServiceStatus, error) {
	if s == nil || s.state == nil || ctx == nil {
		return nil, ProgramServiceStatus{}, ErrProgramSession
	}
	if err := ctx.Err(); err != nil {
		return nil, ProgramServiceStatus{}, err
	}
	p := s.state
	waiting := false
	defer func() {
		if waiting {
			p.presentMu.Lock()
			p.presentWaiters--
			p.presentMu.Unlock()
		}
	}()
	for {
		p.presentMu.Lock()
		if p.operation.TryLock() {
			if waiting {
				p.presentWaiters--
				waiting = false
			}
			p.presentMu.Unlock()
			break
		}
		done := p.presentDone
		if done == nil {
			if waiting {
				p.presentWaiters--
				waiting = false
			}
			p.presentMu.Unlock()
			return nil, ProgramServiceStatus{}, ErrProgramBusy
		}
		if !waiting {
			p.presentWaiters++
			waiting = true
		}
		p.presentMu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ProgramServiceStatus{}, ctx.Err()
		case <-done:
		}
	}
	view := s.Status()
	if view.State == ProgramRebootRequired || view.State == ProgramParked {
		p.operation.Unlock()
		return nil, view, view.retiredError()
	}
	return p, view, nil
}

// fail is terminal. Close is attempted at most once if control was opened;
// failed transfers/regions and plans stay retained and SD is never resumed.
func (p *programService) fail(err error) error {
	if p.network != nil {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		networkErr := p.pauseNetwork(cleanup)
		done()
		if networkErr != nil {
			return p.networkFailure(errors.Join(err, networkErr))
		}
	}
	if p.networkCancel != nil {
		p.networkCancel()
	}
	if p.computer != nil && !p.closed && p.computer.dreamcast != nil {
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err = errors.Join(err, p.computer.dreamcast.stop(stop))
		cancel()
	}
	err = errors.Join(err, p.stopCpuHdmi(context.Background()))
	err = errors.Join(err, p.stopSessionDisplay(context.Background()))
	p.stopAudioTap()
	p.preferences.seal(err)
	if p.ataServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.ataServer.Stop(ctx)
		cancel()
		p.ataServer = nil
	}
	if p.model3Loader != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, stopErr := p.stopModel3(ctx, false)
		err = errors.Join(err, stopErr)
		cancel()
	}
	if p.ndsLoader != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, _, stopErr := p.stopNDS(ctx, false)
		err = errors.Join(err, stopErr)
		cancel()
	}
	p.pc386SerialPending = nil
	if p.pc386SerialServer != nil {
		p.pc386SerialServer.Stop()
		p.pc386SerialServer = nil
	}
	if p.pc386NetServer != nil {
		p.pc386NetServer.Stop()
		p.pc386NetServer = nil
	}
	if p.mpu401Server != nil {
		p.mpu401Server.Stop()
		p.mpu401Server = nil
	}
	if p.atapiCdServer != nil {
		p.atapiCdServer.Stop()
		p.atapiCdServer = nil
	}
	p.saveMemory = nil
	if p.ataBaseCloser != nil {
		_ = p.ataBaseCloser.Close()
		p.ataBaseCloser = nil
	}
	p.viewMu.Lock()
	p.activeMediaPaths = [2]string{}
	p.activeTrackPaths = nil
	p.viewMu.Unlock()
	p.clearMisterShellAudio()
	if p.window != nil || p.coherent != nil {
		p.clearAudioPCM1()
		if p.computer != nil && !p.closed {
			holdCtx, holdCancel := context.WithTimeout(context.Background(), time.Second)
			if c := p.computer.Computer(); c != nil {
				_ = c.Hold(holdCtx)
			} else if v2 := p.computer.CoreV2(); v2 != nil {
				_ = v2.Hold(holdCtx)
			} else if m := p.computer.MisterShell(); m != nil {
				_ = m.Quiesce(holdCtx)
			}
			holdCancel()
		}
		if p.coherent != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			cErr := p.releaseCoherentArena(ctx)
			cancel()
			err = errors.Join(err, cErr)
		}
		if p.window != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			wErr := p.window.ReleaseAfterQuiesce(ctx)
			cancel()
			p.window = nil
			err = errors.Join(err, wErr)
		}
	}
	if p.computer != nil && !p.closed {
		p.closed = true
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, cleanup := p.computer.Close(ctx)
		cancel()
		err = errors.Join(err, cleanup)
	}
	if p.menu != nil && p.menu.session != nil && !p.menu.closed {
		p.menu.closed = true
		_, cleanup := p.menu.session.Close()
		err = errors.Join(err, cleanup)
	}
	p.dataLayout = computer.DataLayout{}
	p.dataSaveKey = ""
	p.dataCoreID = ""
	p.dataGameID = ""
	p.dataLayoutID = ""
	p.dataRevision = ""
	p.launchOptions = nil
	p.settings = launchSettings{}
	p.pendingZX81Tape = nil
	p.pendingZX81Frozen = false
	p.mediaUnits = [cg.FesCoreMediaUnitCount]programMediaUnitState{}
	p.skipPersistence = false
	p.viewMu.Lock()
	p.view.State, p.view.Error = ProgramRebootRequired, err.Error()
	p.capabilities = 0
	p.coreV2Active = false
	p.coreV2Capabilities = 0
	p.coreV2KeyEvents = false
	p.coreV2LastAnalog = [cg.FesCoreGamepadPortCount][2]int8{}
	p.misterLastAnalog = [4][4]int8{}
	p.misterKeyboard.Reset()
	p.misterKeyboardPending.Store(false)
	p.misterShellActive = false
	p.devMode = false
	p.devPersistent = false
	p.activeDesc = corepackage.Descriptor{}
	p.activeROMLink = nil
	p.activeMediaPaths = [2]string{}
	p.viewMu.Unlock()
	return errors.Join(ErrProgramRetired, err)
}

// Launch checks the caller's last Ready generation before any file/firmware I/O.
// Content rejection leaves healthy SD usable. After containment, any uncertainty
// retires the service. Success requires live identity, stable held fetch samples
// and independent fetch-counter progress after one Run, within the existing bound.
func (s *ProgramService) Launch(ctx context.Context, generation uint64, request packagestore.Request) (ProgramSession, error) {
	return s.launchEntry(ctx, generation, ProgramEntry{Request: request})
}

func (s *ProgramService) launchEntry(ctx context.Context, generation uint64, entry ProgramEntry) (ProgramSession, error) {
	request := entry.Request
	reqCopy := request
	reqCopy.Sources = append([]packagestore.Source(nil), request.Sources...)
	reqCopy.Parts = append([]packagestore.Part(nil), request.Parts...)
	preloaded, preloadedSizes, mediaPaths, err := s.prestageSMBMedia(ctx, generation, reqCopy)
	if err != nil {
		return ProgramSession{}, err
	}
	return s.launchWithRetainer(ctx, generation, func(rctx context.Context) (*packagestore.Selection, error) {
		if len(preloaded) > 0 || len(preloadedSizes) > 0 {
			return s.state.store.RetainWithPreloadedSizes(rctx, reqCopy, preloaded, preloadedSizes)
		}
		return pStoreRetain(s, rctx, reqCopy)
	}, mediaPaths, true, false, nil, entry.ID)
}

// prestageSMBMedia stages any smb0/-backed media while networking is still
// active, before launchWithRetainer pauses Ethernet DMA:
//   - ATA/CD images: Stat-only size validation (demand-paged via ReadAt later)
//   - Dreamcast GDIs: read descriptor into RAM and cache sibling tracks on FESDATA3
//   - All other media: read full bytes into memory for RetainWithPreloadedSizes
func (s *ProgramService) prestageSMBMedia(ctx context.Context, generation uint64, req packagestore.Request) (map[string][]byte, map[string]int64, [2]string, error) {
	mediaPaths := [2]string{req.Tape.Path, req.Disk.Path}
	slots := []struct {
		idx   int
		media packagestore.TapeRequest
	}{
		{idx: 0, media: req.Tape},
		{idx: 1, media: req.Disk},
	}
	hasSMB := false
	for _, slot := range slots {
		if strings.HasPrefix(slot.media.Path, SMBMountPrefix+"/") {
			hasSMB = true
			break
		}
	}
	if !hasSMB {
		return nil, nil, mediaPaths, nil
	}
	if s == nil || s.state == nil || s.state.store == nil || ctx == nil {
		return nil, nil, mediaPaths, ErrProgramSession
	}
	if st := s.Status(); st.State != ProgramReady || st.Generation != generation {
		return nil, nil, mediaPaths, ErrProgramSession
	}
	var preloaded map[string][]byte
	var preloadedSizes map[string]int64
	err := s.RunWithStorage(ctx, func(rCtx context.Context) error {
		for _, slot := range slots {
			media := slot.media
			if !strings.HasPrefix(media.Path, SMBMountPrefix+"/") {
				continue
			}
			switch media.Format {
			case packagestore.AtaDiskFormat, packagestore.AtapiCdFormat:
				info, statErr := s.state.store.StatDataFile(rCtx, media.Path)
				if statErr != nil {
					return statErr
				}
				if !info.Mode().IsRegular() || info.Size() != media.Size {
					return fmt.Errorf("smb media %q size %d != %d or not regular", media.Path, info.Size(), media.Size)
				}
				if preloadedSizes == nil {
					preloadedSizes = make(map[string]int64)
				}
				preloadedSizes[media.Path] = media.Size
			case packagestore.DreamcastGDIFormat:
				data, readErr := s.state.store.ReadDataFile(rCtx, media.Path, int64(media.InputLimit()))
				if readErr != nil {
					return readErr
				}
				stagedGDI, stageErr := stageSMBDreamcastDisc(rCtx, s.state.store, media.Path, data)
				if stageErr != nil {
					return stageErr
				}
				if preloaded == nil {
					preloaded = make(map[string][]byte)
				}
				preloaded[media.Path] = data
				mediaPaths[slot.idx] = stagedGDI
			default:
				data, readErr := s.state.store.ReadDataFile(rCtx, media.Path, int64(media.InputLimit()))
				if readErr != nil {
					return readErr
				}
				if preloaded == nil {
					preloaded = make(map[string][]byte)
				}
				preloaded[media.Path] = data
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, mediaPaths, err
	}
	return preloaded, preloadedSizes, mediaPaths, nil
}

func pStoreRetain(s *ProgramService, ctx context.Context, req packagestore.Request) (*packagestore.Selection, error) {
	return s.state.store.Retain(ctx, req)
}

// LaunchUploaded launches an in-memory validated core package and optional
// linked ROM / initial unit-0 media over the same hardware ownership and
// containment pipeline as Launch.
func (s *ProgramService) LaunchUploaded(ctx context.Context, generation uint64, uploaded packagestore.UploadedSelection, persistent bool) (ProgramSession, error) {
	return s.LaunchUploadedWithOptions(ctx, generation, uploaded, LibraryLaunchOptions{Persistent: persistent})
}

// LaunchUploadedWithOptions launches an uploaded core package with optional
// durable library machine, ATA disk, floppy, and ATAPI CD bindings.
func (s *ProgramService) LaunchUploadedWithOptions(ctx context.Context, generation uint64, uploaded packagestore.UploadedSelection, opts LibraryLaunchOptions) (ProgramSession, error) {
	var mediaPaths [2]string
	if opts.ATADisk != nil && opts.ATADisk.Path != "" {
		mediaPaths[1] = opts.ATADisk.Path
	} else if opts.CD != nil && opts.CD.Path != "" {
		mediaPaths[1] = opts.CD.Path
	}
	optsCopy := opts
	optsCopy.Floppies = append([]StagedFloppyLaunch(nil), opts.Floppies...)
	return s.launchWithRetainer(ctx, generation, func(rctx context.Context) (*packagestore.Selection, error) {
		return s.state.store.RetainUploaded(rctx, uploaded)
	}, mediaPaths, opts.Persistent, true, &optsCopy, opts.GameID)
}

func (s *ProgramService) launchWithRetainer(
	ctx context.Context,
	generation uint64,
	retain func(context.Context) (*packagestore.Selection, error),
	mediaPaths [2]string,
	persistent bool,
	development bool,
	opts *LibraryLaunchOptions,
	gameID string,
) (sess ProgramSession, result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return ProgramSession{}, err
	}
	defer p.operation.Unlock()
	if view.State != ProgramReady || p.prShellActive || view.Generation != generation || generation > math.MaxUint64-2 {
		return ProgramSession{}, ErrProgramSession
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return ProgramSession{}, err
	}
	trace := p.launchTrace
	defer func() {
		p.finishNetwork(&result)
		if result == nil && p.pc386SerialPending != nil {
			if serErr := p.startPendingPC386Serial(); serErr != nil {
				sess = ProgramSession{}
				result = p.fail(serErr)
			}
		} else {
			p.pc386SerialPending = nil
		}
		if trace != nil {
			trace(s.Status(), "complete", result)
		}
	}()
	if trace != nil {
		trace(view, "loading", nil)
	}
	view.State, view.Error = ProgramLoading, ""
	p.publish(view)
	if p.menu != nil {
		if err := p.closeMenu(true); err != nil {
			return ProgramSession{}, p.fail(err)
		}
	}
	if trace := p.launchTrace; trace != nil {
		trace(view, "menu-closed", nil)
	}
	releaseStorage := sync.OnceFunc(p.lockSharedStorage())
	defer releaseStorage()
	err = p.checkpointPreferences(ctx)
	if err == nil {
		err = p.flushPendingPersistenceLocked(ctx)
	}
	if trace := p.launchTrace; trace != nil {
		trace(view, "preferences-complete", err)
	}
	var selection *packagestore.Selection
	if err == nil {
		selection, err = retain(ctx)
	}
	if trace := p.launchTrace; trace != nil {
		trace(view, "retention-complete", err)
	}
	var plan *StoredConfigurationPlan
	if err == nil {
		plan, err = p.loader.Preflight(selection)
	}
	if err == nil && plan.state.program != nil && plan.state.program.role == programRoleMenu {
		err = errors.New("native program service: menu package is not a playable computer")
	}
	if err == nil && plan.state.program != nil && plan.state.program.dreamcast {
		err = p.prepareDreamcast(ctx, plan.state.program, selection.Tape(), mediaPaths[0])
	}
	if err == nil && plan.state.program != nil && plan.state.program.identity.CoreID == protocol.MisterN64Core && len(plan.state.program.tape) > 0 {
		err = prepareMisterN64(ctx, p.store, plan.state.program)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if _, storageErr := p.store.ActiveReceipt(); storageErr != nil {
			return ProgramSession{}, p.fail(errors.Join(err, storageErr))
		}
		releaseStorage()
		if p.menu != nil {
			if restoreErr := p.restoreMenu(); restoreErr != nil {
				return ProgramSession{}, p.fail(errors.Join(err, restoreErr))
			}
		}
		view.State, view.Error = ProgramReady, err.Error()
		p.publish(view)
		return ProgramSession{}, err
	}
	if trace := p.launchTrace; trace != nil {
		trace(view, "preflight-complete", nil)
	}
	p.plan = plan // Pin the plan before containment or a possibly partial reservation.
	p.skipPersistence = !persistent
	p.launchOptions = opts
	if gameID == "" {
		gameID = selection.InitialGameID()
	}
	p.prepareOptions(plan.state.program, gameID)
	view.Generation++
	view.Identity = plan.Identity()
	view.ROMReceiptSHA256 = plan.ROMReceiptSHA256()
	p.viewMu.Lock()
	p.activeMediaPaths = mediaPaths
	if program := plan.state.program; program != nil && program.disc != nil {
		for name := range program.disc.sizes {
			p.activeTrackPaths = append(p.activeTrackPaths, program.disc.dir+"/"+name)
		}
	}
	if plan.state.program != nil && plan.state.program.media1Req.Path != "" && p.activeMediaPaths[1] == "" {
		p.activeMediaPaths[1] = plan.state.program.media1Req.Path
	}
	p.viewMu.Unlock()
	p.publish(view)
	if selection != nil {
		p.keepLoadingPicture(selection.Inspection().Descriptor)
	} else {
		p.clearLoadingPicture()
	}
	handoff, err := p.store.Contain(selection)
	if err != nil {
		return ProgramSession{}, p.fail(err)
	}
	if trace := p.launchTrace; trace != nil {
		trace(view, "storage-contained", nil)
	}
	p.transfer, err = p.newTransfer(plan, handoff)
	if err != nil {
		return ProgramSession{}, p.fail(err)
	}
	if err = p.configure(ctx); err != nil {
		return ProgramSession{}, p.fail(err)
	}
	if trace := p.launchTrace; trace != nil {
		trace(view, "configuration-complete", nil)
	}
	const controlTimeout = 5 * time.Second
	openCtx, openCancel := context.WithTimeout(ctx, controlTimeout)
	p.computer, err = p.loader.OpenComputer(openCtx, p.transfer, p.limits)
	openCancel()
	p.closed = false
	if err != nil {
		return ProgramSession{}, p.fail(err)
	}
	var activeDesc corepackage.Descriptor
	if selection != nil {
		activeDesc = selection.Inspection().Descriptor
	}
	if c := p.computer.Computer(); c != nil {
		c.SetAtariStTracks(corepackage.DeclaresAtariStTracks(activeDesc))
	}
	standardSharedResumed := false
	if plan.state.program != nil && plan.state.program.standardCore && p.store.Shared() {
		if err := p.store.Resume(); err != nil {
			return ProgramSession{}, p.fail(err)
		}
		standardSharedResumed = true
	}
	execTimeout := controlTimeout
	if prog := plan.state.program; prog != nil && prog.standardCore && (len(prog.firmware) > 0 || len(prog.tape) > 0 || len(prog.disk) > 0 ||
		(p.launchOptions != nil && (p.launchOptions.ATADisk != nil || len(p.launchOptions.Floppies) > 0 || p.launchOptions.CD != nil || p.launchOptions.Model3 != nil))) {
		execTimeout = 30 * time.Second
		if p.launchOptions != nil && p.launchOptions.Model3 != nil {
			execTimeout = 120 * time.Second
		}
		if len(prog.tape) > 0 {
			if tb, tbErr := standardMediaTransferBudget(prog.media0Format, len(prog.tape), p.limits.Timeout); tbErr == nil && tb+controlTimeout > execTimeout {
				execTimeout = tb + controlTimeout
			}
		}
		if prog.media1Format == packagestore.C64TapeFormat {
			// A full TAP transfers after the D64. Neither transfer extends
			// the other's ACK deadline.
			if tb, err := computer.C64TapeTransferBudget(len(prog.disk), p.limits.Timeout); err == nil {
				execTimeout += tb
			}
		}
	}
	controlDeadline := p.limits.Now().Add(execTimeout)
	control, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	execution, err := p.startExecution(control, view, controlDeadline)
	if err != nil {
		return ProgramSession{}, p.fail(err)
	}
	if p.store.Shared() && !standardSharedResumed {
		if err := p.store.Resume(); err != nil {
			return ProgramSession{}, p.fail(err)
		}
	}
	releaseStorage()
	view.State, view.Held = ProgramRunning, false
	if program := plan.state.program; program != nil && len(program.tape) != 0 && program.media0Format != packagestore.C64DiskFormat {
		sum := sha256.Sum256(program.tape)
		view.TapeSHA256, view.TapeBytes = hex.EncodeToString(sum[:]), len(program.tape)
	}
	if program := plan.state.program; program != nil && len(program.disk) != 0 && program.media1Format != packagestore.C64TapeFormat {
		sum := sha256.Sum256(program.disk)
		view.DiskSHA256, view.DiskBytes = hex.EncodeToString(sum[:]), len(program.disk)
	}
	var romLink *corepackage.ROMLinkIdentity
	if selection != nil && selection.Linked() != nil && selection.Linked().Receipt().ROMLink != nil {
		cp := *selection.Linked().Receipt().ROMLink
		romLink = &cp
	}
	p.viewMu.Lock()
	// A restored D64 can differ from the immutable image in the launch plan.
	if program := plan.state.program; program != nil && program.standardCore {
		if disk := p.mediaUnits[protocol.C64DiskUnit]; disk.format == packagestore.C64DiskFormat {
			view.DiskSHA256, view.DiskBytes = disk.sha256, disk.bytes
		}
		if tape := p.mediaUnits[protocol.C64TapeUnit]; tape.format == packagestore.C64TapeFormat {
			view.TapeSHA256, view.TapeBytes = tape.sha256, tape.bytes
		}
	}
	p.execution, p.view = execution, view
	if c := p.computer.Computer(); c != nil {
		p.capabilities = c.Capabilities()
		p.coreV2Active = false
		p.coreV2Capabilities = 0
		p.coreV2KeyEvents = false
		p.coreV2LastAnalog = [cg.FesCoreGamepadPortCount][2]int8{}
	} else if v2 := p.computer.CoreV2(); v2 != nil {
		p.capabilities = 0
		p.coreV2Active = true
		p.coreV2Capabilities = v2.Capabilities()
		p.coreV2KeyEvents = v2.KeyboardUsesEvents()
		p.coreV2LastAnalog = [cg.FesCoreGamepadPortCount][2]int8{}
	} else {
		p.capabilities = 0
		p.coreV2Active = false
		p.coreV2Capabilities = 0
		p.coreV2KeyEvents = false
		p.coreV2LastAnalog = [cg.FesCoreGamepadPortCount][2]int8{}
	}
	ms := p.computer.MisterShell()
	p.misterShellActive = ms != nil
	p.misterPadActions = nil
	if ms != nil {
		p.misterPadActions = ms.PadActions()
	}
	p.misterLastAnalog = [4][4]int8{}
	p.misterKeyboard.Reset()
	p.misterKeyboardPending.Store(false)
	p.scanoutDMAReady = p.computer != nil && p.computer.port != nil &&
		p.computer.port.want.ResetMask&scanoutDataBridgeResetBit == 0
	p.devMode = development
	p.devPersistent = persistent
	p.activeDesc = activeDesc
	if t := p.settings.target; t.CoreID != "" && (p.misterShellActive || p.launchOptions != nil) {
		p.optionLibrary.last, p.optionLibrary.lastPkg = t, view.Identity.PackageID
	}
	p.activeROMLink = romLink
	p.viewMu.Unlock()
	p.setMisterShellAudio(ms)
	var appcoreELF []byte
	if selection != nil && selection.Archive() != nil {
		appcoreELF = selection.Archive().AppCoreELF()
	}
	if activeDesc.CPU != nil && selection != nil && len(selection.Tape()) > 0 {
		p.setAppCoreUnit0Media(selection.Tape())
	} else {
		p.clearAppCoreMedia()
	}
	p.startCoreAppSlots(activeDesc, hasDE25CaptureInterface(activeDesc), appcoreELF)
	return ProgramSession{p, view.Generation}, nil
}

func (p *programService) configure(ctx context.Context) error {
	return p.configureTransfer(ctx, p.transfer)
}

// SetWatchdogKick registers an optional hardware watchdog reload hook called
// before long EL3 FPGA configuration and MAC acquire transitions.
func (s *ProgramService) SetWatchdogKick(kick func() error) {
	if s == nil || s.state == nil {
		return
	}
	p := s.state
	p.viewMu.Lock()
	p.watchdogKick = kick
	p.viewMu.Unlock()
}

func (p *programService) kickWatchdog() {
	if p == nil {
		return
	}
	p.viewMu.Lock()
	kick := p.watchdogKick
	p.viewMu.Unlock()
	if kick != nil {
		_ = kick()
	}
}

func (p *programService) configureTransfer(ctx context.Context, transfer *ConfigurationTransfer) error {
	p.kickWatchdog()
	clock := newConfigurationClock(p.limits.Now, "native program service")
	busyDelay := time.Millisecond
	for {
		phase := transfer.phase
		if err := clock.check(ctx, transfer, phase, false); err != nil {
			return transfer.reject(err)
		}
		p.kickWatchdog()
		done, busy, err := transfer.Advance()
		if late := clock.check(ctx, transfer, phase, true); late != nil {
			return transfer.reject(late)
		}
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		p.limits.Yield()
		if busy {
			time.Sleep(busyDelay)
			if busyDelay < 10*time.Millisecond {
				busyDelay = min(busyDelay*2, 10*time.Millisecond)
			}
		} else {
			busyDelay = time.Millisecond
		}
	}
}

func (p *programService) session(view ProgramServiceStatus, session ProgramSession) bool {
	return view.State == ProgramRunning && session.service == p && session.generation == view.Generation && p.computer != nil && !p.closed
}

// Return completes Hold/closure and fresh SD resumption before publishing Ready.
// Once accepted, cleanup has its own bounded context and finishes even if the
// requester disconnects. An unknown return or SD grant is never retried.
func (s *ProgramService) Return(ctx context.Context, session ProgramSession) (ComputerObservation, error) {
	return s.finish(ctx, session, true)
}

// Park is the terminal bounded-test handoff from a running session. It closes
// that core once and leaves SD contained; no subsequent request can reactivate it.
func (s *ProgramService) Park(ctx context.Context, session ProgramSession) (ComputerObservation, error) {
	return s.finish(ctx, session, false)
}

func (s *ProgramService) finish(ctx context.Context, session ProgramSession, resume bool) (_ ComputerObservation, result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return ComputerObservation{}, err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ComputerObservation{}, ErrProgramSession
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return ComputerObservation{}, err
	}
	defer p.finishNetwork(&result)
	view.State = ProgramReturning
	p.publish(view)
	finishTimeout := 5 * time.Second
	if !p.skipPersistence {
		if p.model3Loader != nil || p.ndsLoader != nil {
			finishTimeout = 30 * time.Second
		}
		for u := 0; u <= 2; u++ {
			if p.mediaUnits[u].mounted && !p.mediaUnits[u].writeProtected {
				finishTimeout = 30 * time.Second
				break
			}
		}
	}
	control, cancel := context.WithTimeout(context.Background(), finishTimeout)
	defer cancel()
	if p.computer != nil && p.computer.dreamcast != nil {
		if err := p.computer.dreamcast.stop(control); err != nil {
			return ComputerObservation{}, p.fail(err)
		}
	}
	if stopErr := p.stopCpuHdmi(control); stopErr != nil {
		return ComputerObservation{}, p.fail(stopErr)
	}
	if stopErr := p.stopSessionDisplay(control); stopErr != nil {
		return ComputerObservation{}, p.fail(stopErr)
	}

	// Before holding execution, capture dirty machine persistence words (which
	// require unheld execution) and any writable PC floppies over the still-open
	// HPS window. Then hold the core to capture legacy writable media.
	var capturedWords []uint16
	capturedLayout := p.dataLayout
	capturedSaveKey := p.dataSaveKey
	capturedDataCoreID := p.dataCoreID
	capturedDataGameID := p.dataGameID
	capturedDataLayoutID := p.dataLayoutID
	capturedDataRev := p.dataRevision
	var capturedMedia [cg.FesCoreMediaUnitCount][]byte
	var capturedMediaKeys [cg.FesCoreMediaUnitCount]string
	type capturedCanonicalMedia struct {
		present bool
		id      protocol.MediaRecordIdentity
		layout  string
		rev     string
		data    []byte
	}
	var capturedCanonical [cg.FesCoreMediaUnitCount]capturedCanonicalMedia
	var capturedModel3GameID string
	var capturedModel3Saved *model3loader.Persistence
	var capturedNDSGameID string
	var capturedNDSCardSHA string
	var capturedNDSBackup []byte
	var capturedMisterBackup []byte
	var capturedMisterID protocol.MediaRecordIdentity
	var capturedMisterLayout string
	var capturedMisterRev string
	var capturedMisterInitial []byte
	// Model 3 requires execution to remain outside reset while capturing EEPROM.
	if p.model3Loader != nil {
		var stopErr error
		capturedModel3GameID, capturedModel3Saved, stopErr = p.stopModel3(control, true)
		if stopErr != nil {
			return ComputerObservation{}, p.fail(stopErr)
		}
	}
	// DS requires execution and the HPS window grant to remain live while draining backup RAM.
	if p.ndsLoader != nil {
		var stopErr error
		capturedNDSGameID, capturedNDSCardSHA, capturedNDSBackup, stopErr = p.stopNDS(control, true)
		if stopErr != nil {
			return ComputerObservation{}, p.fail(stopErr)
		}
	}
	if p.computer != nil && !p.closed {
		if m := p.computer.MisterShell(); m != nil {
			if m.HasActiveDisc() {
				if !p.skipPersistence && p.misterBackupLayout != "" {
					snap, bErr := m.ReadBackup(control)
					if bErr != nil {
						m.StopDisc()
						if p.misterDiscCleanup != nil {
							p.misterDiscCleanup()
							p.misterDiscCleanup = nil
						}
						return ComputerObservation{}, p.fail(bErr)
					}
					capturedMisterBackup = snap
					capturedMisterID = p.misterBackupID
					capturedMisterLayout = p.misterBackupLayout
					capturedMisterRev = p.misterBackupRev
					capturedMisterInitial = p.misterBackupInitial
				}
				m.StopDisc()
			}
			if p.misterDiscCleanup != nil {
				p.misterDiscCleanup()
				p.misterDiscCleanup = nil
			}
			if qErr := m.Quiesce(control); qErr != nil {
				return ComputerObservation{}, p.fail(qErr)
			}
		} else if v2 := p.computer.CoreV2(); v2 != nil {
			if !p.skipPersistence && capturedLayout.WordCount > 0 && capturedSaveKey != "" &&
				v2.Capabilities()&cg.FesCoreCapabilityPersistState != 0 {
				words, capErr := v2.CapturePersist(control)
				if capErr != nil {
					return ComputerObservation{}, p.fail(fmt.Errorf("native program service: fes.core persistence capture failed: %w", capErr))
				}
				capturedWords = words
			}
			if qErr := v2.Hold(control); qErr != nil {
				return ComputerObservation{}, p.fail(qErr)
			}
			if !p.skipPersistence && v2.Capabilities()&cg.FesCoreCapabilityStorageRemovable != 0 {
				for u := uint8(0); u < uint8(len(capturedMedia)); u++ {
					if !p.mediaUnits[u].mounted {
						continue
					}
					data, dirty, capErr := v2.CaptureWritableMedia(control, u)
					if capErr != nil {
						if errors.Is(capErr, computer.ErrArgument) {
							continue
						}
						return ComputerObservation{}, p.fail(capErr)
					}
					if dirty && len(data) > 0 {
						capturedMedia[u] = data
						capturedMediaKeys[u] = p.coreV2MediaSaveKey(view.Identity.CoreID, u, p.mediaUnits[u].baseSHA256)
					}
				}
			}
		} else if c := p.computer.Computer(); c != nil {
			if !p.skipPersistence && capturedLayout.WordCount > 0 && (capturedSaveKey != "" || capturedDataCoreID != "") {
				words, capErr := c.CaptureData(control, capturedLayout)
				if capErr != nil {
					return ComputerObservation{}, p.fail(fmt.Errorf("native program service: persistence capture failed: %w", capErr))
				}
				p.settings.removeOverrides(words)
				capturedWords = words
			}
			if !p.skipPersistence && p.window != nil && c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 {
				for _, u := range []uint8{protocol.PcFloppyUnitA, protocol.PcFloppyUnitB} {
					st := p.mediaUnits[u]
					if !st.mounted || st.writeProtected {
						continue
					}
					data, dirty, capErr := capturePCFloppyLocked(control, p, c, u)
					if capErr != nil {
						return ComputerObservation{}, p.fail(capErr)
					}
					if dirty && len(data) > 0 {
						if st.persistent && st.gameID != "" {
							capturedCanonical[u] = capturedCanonicalMedia{
								present: true,
								id: protocol.MediaRecordIdentity{
									CoreID:      view.Identity.CoreID,
									GameID:      st.gameID,
									BaseMediaID: st.baseSHA256,
									Unit:        protocol.PcFloppyRecordUnit,
								},
								layout: st.recordLayout,
								rev:    st.revision,
								data:   data,
							}
						} else {
							capturedMedia[u] = data
							capturedMediaKeys[u] = p.mediaSaveKey(view.Identity, protocol.PcFloppyRecordUnit, st.baseSHA256)
						}
					}
				}
			}
			if holdErr := c.Hold(control); holdErr != nil {
				return ComputerObservation{}, p.fail(holdErr)
			}
			if p.saveMemory != nil {
				// The core copies a last write before it reports its window drained.
				if qErr := p.window.WaitForQuiesce(control); qErr != nil {
					return ComputerObservation{}, p.fail(qErr)
				}
				image, capErr := p.saveMemory.capture()
				if capErr != nil {
					return ComputerObservation{}, p.fail(capErr)
				}
				if image != nil {
					capturedCanonical[cg.FesComputerAtapiCdUnit] = capturedCanonicalMedia{
						present: true,
						id:      p.saveMemory.id,
						layout:  packagestore.LayoutSaveMemory,
						rev:     p.saveMemory.revision,
						data:    image,
					}
				}
			}
			if !p.skipPersistence {
				for u := uint8(0); u < uint8(len(capturedMedia)); u++ {
					st := p.mediaUnits[u]
					if !st.mounted {
						continue
					}
					if c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 && protocol.PcFloppyUnit(u) {
						continue
					}
					if c.Capabilities()&cg.FesComputerCapabilityMediaAtaDisk != 0 && u == uint8(cg.FesComputerAtaDiskUnit) {
						continue
					}
					if c.Capabilities()&cg.FesComputerCapabilityMediaZx81TapeWrite != 0 && u == 0 && p.pendingZX81Frozen {
						continue
					}
					data, dirty, capErr := c.CaptureWritableMedia(control, u)
					if capErr != nil {
						if errors.Is(capErr, computer.ErrArgument) {
							continue
						}
						return ComputerObservation{}, p.fail(capErr)
					}
					if st.persistent && st.gameID != "" {
						saveBytes := data
						if (!dirty || len(saveBytes) == 0) && st.revision == protocol.MediaRecordAbsent && len(st.lastImage) > 0 {
							saveBytes = st.lastImage
						}
						if len(saveBytes) > 0 {
							capturedCanonical[u] = capturedCanonicalMedia{
								present: true,
								id: protocol.MediaRecordIdentity{
									CoreID:      view.Identity.CoreID,
									GameID:      st.gameID,
									BaseMediaID: st.baseSHA256,
									Unit:        0,
								},
								layout: st.recordLayout,
								rev:    st.revision,
								data:   saveBytes,
							}
						}
					} else if dirty && len(data) > 0 {
						capturedMedia[u] = data
						capturedMediaKeys[u] = p.mediaSaveKey(view.Identity, u, st.baseSHA256)
					}
				}
			}
		}
	}
	if p.ataServer != nil {
		if stopErr := p.ataServer.Stop(control); stopErr != nil {
			p.ataServer = nil
			return ComputerObservation{}, p.fail(stopErr)
		}
		p.ataServer = nil
	}
	p.pc386SerialPending = nil
	if p.pc386SerialServer != nil {
		p.pc386SerialServer.Stop()
		p.pc386SerialServer = nil
	}
	if p.pc386NetServer != nil {
		p.pc386NetServer.Stop()
		p.pc386NetServer = nil
	}
	if p.mpu401Server != nil {
		p.mpu401Server.Stop()
		p.mpu401Server = nil
	}
	if p.atapiCdServer != nil {
		p.atapiCdServer.Stop()
		p.atapiCdServer = nil
	}
	p.saveMemory = nil
	if p.ataBaseCloser != nil {
		_ = p.ataBaseCloser.Close()
		p.ataBaseCloser = nil
	}
	p.viewMu.Lock()
	p.activeMediaPaths = [2]string{}
	p.activeTrackPaths = nil
	p.viewMu.Unlock()

	p.clearMisterShellAudio()
	if p.coherent != nil {
		if cErr := p.releaseCoherentArena(control); cErr != nil {
			return ComputerObservation{}, p.fail(cErr)
		}
	}
	if p.window != nil {
		p.clearAudioPCM1()
		if wErr := p.window.ReleaseAfterQuiesce(control); wErr != nil {
			p.window = nil
			return ComputerObservation{}, p.fail(wErr)
		}
		p.window = nil
	}
	p.closed = true
	observed, err := p.computer.Close(control)
	if err != nil || !observed.HoldAcknowledged {
		return observed, p.fail(errors.Join(err, errors.New("native program service: owned Hold/return incomplete")))
	}
	p.dataLayout = computer.DataLayout{}
	p.dataSaveKey = ""
	p.dataCoreID = ""
	p.dataGameID = ""
	p.dataLayoutID = ""
	p.dataRevision = ""
	p.launchOptions = nil
	p.settings = launchSettings{}
	p.pendingZX81Tape = nil
	p.pendingZX81Frozen = false
	p.mediaUnits = [cg.FesCoreMediaUnitCount]programMediaUnitState{}
	p.misterBackupID = protocol.MediaRecordIdentity{}
	p.misterBackupLayout = ""
	p.misterBackupRev = ""
	p.misterBackupInitial = nil
	p.skipPersistence = false
	p.viewMu.Lock()
	p.misterDirectSystem = ""
	p.devMode = false
	p.devPersistent = false
	p.activeDesc = corepackage.Descriptor{}
	p.activeROMLink = nil
	p.viewMu.Unlock()
	if err = control.Err(); err != nil {
		return observed, p.fail(err)
	}
	releaseStorage := sync.OnceFunc(p.lockSharedStorage())
	defer releaseStorage()
	var firstSaveErr error
	if resume {
		if p.store.Shared() {
			active, err := p.store.ActiveReceipt()
			if err != nil || !active.Shared || active.Owner != observed.After.Owner {
				return observed, p.fail(errors.Join(err, errors.New("native program service: shared SD lost the owned return")))
			}
		} else {
			if err = p.loader.boot.ResumeStorageAfterReturn(p.store); err != nil {
				return observed, p.fail(err)
			}
			if err = control.Err(); err != nil {
				return observed, p.fail(err)
			}
			active, err := p.store.ActiveReceipt()
			if err != nil || active.Owner != observed.After.Owner || observed.After.Generation > math.MaxUint64-2 || active.Generation != observed.After.Generation+2 {
				return observed, p.fail(errors.Join(err, errors.New("native program service: SD lost the owned return")))
			}
		}
		// Flush any previously retained captures, then publish newly captured state.
		if pendingErr := p.flushPendingPersistenceLocked(control); pendingErr != nil {
			if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
				return observed, p.fail(errors.Join(pendingErr, leaseErr))
			}
			firstSaveErr = pendingErr
		}
		if len(capturedWords) > 0 && capturedDataCoreID != "" {
			var saveErr error
			if capturedDataGameID != "" {
				_, saveErr = p.store.WriteGameCoreData(control, capturedDataCoreID, capturedDataGameID, capturedDataLayoutID, capturedDataRev, capturedWords)
			} else if len(capturedWords) >= 2 {
				_, saveErr = p.store.WriteCoreData(control, capturedDataCoreID, capturedDataRev, protocol.PaddleSpeed(capturedWords[0]), capturedWords[1])
			}
			if saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
				if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
					return observed, p.fail(errors.Join(saveErr, leaseErr))
				}
				p.enqueuePendingCoreCapture(pendingCoreCapture{
					coreID:      capturedDataCoreID,
					gameID:      capturedDataGameID,
					layoutID:    capturedDataLayoutID,
					expectedRev: capturedDataRev,
					words:       capturedWords,
				})
				if firstSaveErr == nil {
					firstSaveErr = saveErr
				}
			}
		} else if len(capturedWords) > 0 && capturedSaveKey != "" {
			if saveErr := p.store.SaveMachineWords(control, capturedSaveKey, capturedWords); saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
				if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
					return observed, p.fail(errors.Join(saveErr, leaseErr))
				}
			}
		}
		for u := uint8(0); u < uint8(len(capturedMedia)); u++ {
			if capturedCanonical[u].present {
				cm := capturedCanonical[u]
				if _, saveErr := p.store.SaveMediaRecord(control, cm.id, cm.layout, cm.rev, cm.data); saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
					if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
						return observed, p.fail(errors.Join(saveErr, leaseErr))
					}
					p.enqueuePendingMediaCapture(pendingMediaCapture{
						id:          cm.id,
						layoutID:    cm.layout,
						expectedRev: cm.rev,
						data:        cm.data,
					})
					if firstSaveErr == nil {
						firstSaveErr = saveErr
					}
				}
				continue
			}
			if len(capturedMedia[u]) > 0 && capturedMediaKeys[u] != "" {
				if saveErr := p.store.SaveMedia(control, capturedMediaKeys[u], capturedMedia[u]); saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
					if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
						return observed, p.fail(errors.Join(saveErr, leaseErr))
					}
				}
			}
		}
		if capturedModel3Saved != nil && capturedModel3GameID != "" {
			if saveErr := p.store.SaveModel3Persistence(control, capturedModel3GameID, capturedModel3Saved); saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
				if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
					return observed, p.fail(errors.Join(saveErr, leaseErr))
				}
				p.enqueuePendingModel3Capture(capturedModel3GameID, capturedModel3Saved)
				if firstSaveErr == nil {
					firstSaveErr = saveErr
				}
			}
		}
		if len(capturedNDSBackup) > 0 && capturedNDSGameID != "" && capturedNDSCardSHA != "" {
			if saveErr := p.store.SaveNDSBackup(control, capturedNDSGameID, capturedNDSCardSHA, capturedNDSBackup); saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
				if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
					return observed, p.fail(errors.Join(saveErr, leaseErr))
				}
				p.enqueuePendingNDSCapture(capturedNDSGameID, capturedNDSCardSHA, capturedNDSBackup)
				if firstSaveErr == nil {
					firstSaveErr = saveErr
				}
			}
		}
		if len(capturedMisterBackup) > 0 && capturedMisterLayout != "" && !bytes.Equal(capturedMisterBackup, capturedMisterInitial) {
			if _, saveErr := p.store.SaveMediaRecord(control, capturedMisterID, capturedMisterLayout, capturedMisterRev, capturedMisterBackup); saveErr != nil && !errors.Is(saveErr, block.ErrReadOnly) {
				if _, leaseErr := p.store.ActiveReceipt(); leaseErr != nil {
					return observed, p.fail(errors.Join(saveErr, leaseErr))
				}
				p.enqueuePendingMediaCapture(pendingMediaCapture{
					id:          capturedMisterID,
					layoutID:    capturedMisterLayout,
					expectedRev: capturedMisterRev,
					data:        capturedMisterBackup,
				})
				if firstSaveErr == nil {
					firstSaveErr = saveErr
				}
			}
		}
		view.State = ProgramReady
		if firstSaveErr != nil {
			view.Error = firstSaveErr.Error()
		}
		p.rearm = true
		releaseStorage()
		if p.menu != nil {
			// The known core close/SD return keeps its original five-second
			// bound. A fresh menu load has the existing request budget; its
			// configuration and frame operations retain their own strict limits.
			err = p.restoreMenu()
			if err != nil {
				return observed, p.fail(err)
			}
		}
	} else {
		if p.store.Shared() {
			if len(capturedWords) > 0 && capturedSaveKey != "" {
				_ = p.store.SaveMachineWords(control, capturedSaveKey, capturedWords)
			}
			for u := uint8(0); u < uint8(len(capturedMedia)); u++ {
				if len(capturedMedia[u]) > 0 && capturedMediaKeys[u] != "" {
					_ = p.store.SaveMedia(control, capturedMediaKeys[u], capturedMedia[u])
				}
			}
			if capturedModel3Saved != nil && capturedModel3GameID != "" {
				_ = p.store.SaveModel3Persistence(control, capturedModel3GameID, capturedModel3Saved)
			}
			if len(capturedNDSBackup) > 0 && capturedNDSGameID != "" && capturedNDSCardSHA != "" {
				_ = p.store.SaveNDSBackup(control, capturedNDSGameID, capturedNDSCardSHA, capturedNDSBackup)
			}
			if err := p.store.Quiesce(); err != nil {
				return observed, p.fail(err)
			}
		}
		view.State = ProgramParked
		releaseStorage()
		p.preferences.seal(errors.New("native program UI: storage remains contained at shutdown"))
	}
	view.Generation++
	view.Identity, view.Held = fabricmodel.PackageIdentity{}, true
	view.ROMReceiptSHA256 = ""
	view.TapeSHA256, view.TapeBytes = "", 0
	view.DiskSHA256, view.DiskBytes = "", 0
	if d := p.computer.dreamcast; d != nil && d.fault != nil {
		view.Error = d.fault.Error()
	}
	p.rearm = true
	p.publish(view)
	return observed, firstSaveErr
}

// Activity, Execution and Keyboard keep live control behind the session token.
// They cannot expose a raw computer pointer outside this serialized owner.
func (s *ProgramService) Activity(ctx context.Context, session ProgramSession) (computer.FetchActivity, error) {
	var activity computer.FetchActivity
	err := s.control(ctx, session, func(c *computer.Computer) error {
		var err error
		activity, err = c.Activity(ctx)
		return err
	}, nil)
	return activity, err
}
func (s *ProgramService) Execution(ctx context.Context, session ProgramSession, run bool) error {
	return s.controlService(ctx, session, func(p *programService) error {
		if v2 := p.computer.CoreV2(); v2 != nil {
			if run {
				return v2.Run(ctx)
			}
			return v2.Hold(ctx)
		}
		c := p.computer.Computer()
		if c == nil {
			return computer.ErrArgument
		}
		if run {
			return c.Run(ctx)
		}
		return c.Hold(ctx)
	}, &run)
}

// MisterKeyboardPending reports whether unsent PS/2 key edges remain queued
// for the active MiSTer-shell core due to FIFO pacing.
func (s *ProgramService) MisterKeyboardPending() bool {
	if s == nil || s.state == nil {
		return false
	}
	return s.state.misterKeyboardPending.Load()
}

func (s *ProgramService) Keyboard(ctx context.Context, session ProgramSession, rows [9]uint16) error {
	return s.controlService(ctx, session, func(p *programService) error {
		if m := p.computer.MisterShell(); m != nil {
			p.misterKeyboard.SetDesired(rows)
			now := p.limits.Now()
			err := p.misterKeyboard.Service(ctx, m, uint64(now.UnixMilli()), now.Add(250*time.Millisecond))
			p.misterKeyboardPending.Store(p.misterKeyboard.Pending())
			return err
		}
		if v2 := p.computer.CoreV2(); v2 != nil {
			if v2.Capabilities()&cg.FesCoreCapabilityInputKeyboard == 0 {
				return nil
			}
			return v2.Keyboard(ctx, rows)
		}
		if p.computer.Computer() == nil {
			return nil
		}
		return p.computer.Computer().Keyboard(ctx, rows)
	}, nil)
}
func (s *ProgramService) KeyboardEvents(ctx context.Context, session ProgramSession, rows [9]uint16) error {
	return s.controlService(ctx, session, func(p *programService) error {
		if m := p.computer.MisterShell(); m != nil {
			p.misterKeyboard.SetDesired(rows)
			p.misterKeyboardPending.Store(p.misterKeyboard.Pending())
			return nil
		}
		if v2 := p.computer.CoreV2(); v2 != nil {
			if !v2.KeyboardUsesEvents() {
				return nil
			}
			return v2.KeyboardEvents(ctx, rows)
		}
		if p.computer.Computer() == nil {
			return nil
		}
		return p.computer.Computer().KeyboardEvents(ctx, rows)
	}, nil)
}
func (s *ProgramService) ServiceKeyboard(ctx context.Context, session ProgramSession) (bool, error) {
	var pending bool
	err := s.controlService(ctx, session, func(p *programService) error {
		if m := p.computer.MisterShell(); m != nil {
			now := p.limits.Now()
			err := p.misterKeyboard.Service(ctx, m, uint64(now.UnixMilli()), now.Add(250*time.Millisecond))
			pending = p.misterKeyboard.Pending()
			p.misterKeyboardPending.Store(pending)
			return err
		}
		if v2 := p.computer.CoreV2(); v2 != nil {
			if !v2.KeyboardUsesEvents() {
				return nil
			}
			var e error
			pending, e = v2.ServiceKeyboard(ctx)
			return e
		}
		if p.computer.Computer() == nil {
			return nil
		}
		var e error
		pending, e = p.computer.Computer().ServiceKeyboard(ctx)
		return e
	}, nil)
	return pending, err
}
func (s *ProgramService) ControllerButtons(ctx context.Context, session ProgramSession, port uint8, mask uint16) error {
	return s.controllerInput(ctx, session, port, mask, [2]int8{})
}

func (s *ProgramService) controllerInput(ctx context.Context, session ProgramSession, port uint8, mask uint16, stick [2]int8) error {
	return s.controllerSticks(ctx, session, port, mask, [4]int8{stick[0], stick[1]})
}

// controllerSticks sends one pad: its buttons, then the left and the right
// stick (x, y). Only a MiSTer core with fes.gamepad.analog gets the right one.
func (s *ProgramService) controllerSticks(ctx context.Context, session ProgramSession, port uint8, mask uint16, sticks [4]int8) error {
	stick := [2]int8{sticks[0], sticks[1]}
	return s.controlService(ctx, session, func(p *programService) error {
		if d := p.computer.dreamcast; d != nil {
			if port != 0 {
				return nil
			}
			return d.pad(dreamcastInput(mask, stick), nil)
		}
		if p.model3Loader != nil {
			if port > 1 {
				return nil
			}
			return p.model3Loader.ApplyController(port, mask, stick)
		}
		if p.ndsLoader != nil {
			if port > 1 {
				return nil
			}
			return p.ndsLoader.ApplyController(port, mask)
		}
		if m := p.computer.MisterShell(); m != nil {
			if port > 3 {
				return nil
			}
			if err := m.SetPadForPort(ctx, port, mask, sticks[2], sticks[3]); err != nil {
				return err
			}
			if sticks != p.misterLastAnalog[port] {
				if err := m.SetAnalog(ctx, port, sticks[0], sticks[1], sticks[2], sticks[3]); err != nil {
					return err
				}
				p.misterLastAnalog[port] = sticks
			}
			return nil
		}
		if v2 := p.computer.CoreV2(); v2 != nil {
			if err := v2.GamepadButtons(ctx, port, mask); err != nil {
				return err
			}
			if int(port) < len(p.coreV2LastAnalog) && stick != p.coreV2LastAnalog[port] {
				if stick[0] != p.coreV2LastAnalog[port][0] {
					if err := v2.GamepadAnalog(ctx, port, 0, int16(stick[0])*256); err != nil {
						return err
					}
				}
				if stick[1] != p.coreV2LastAnalog[port][1] {
					if err := v2.GamepadAnalog(ctx, port, 1, int16(stick[1])*256); err != nil {
						return err
					}
				}
				p.coreV2LastAnalog[port] = stick
			}
			return nil
		}
		return p.computer.Computer().ControllerButtons(ctx, port, mask)
	}, nil)
}
func (s *ProgramService) MouseRelative(ctx context.Context, session ProgramSession, dx, dy int8, buttons uint8) error {
	return s.controlService(ctx, session, func(p *programService) error {
		if v2 := p.computer.CoreV2(); v2 != nil {
			return v2.PointerRelative(ctx, 0, dx, dy, buttons)
		}
		c := p.computer.Computer()
		if c == nil {
			return computer.ErrArgument
		}
		return c.MouseRelative(ctx, dx, dy, buttons)
	}, nil)
}

// loadMisterN64 prepares and sends an N64 cartridge (with optional FESBOOT1
// boot ROMs) to an active N64 fes.mister-shell session.
func (s *ProgramService) loadMisterN64(ctx context.Context, session ProgramSession, cartridge mistershell.Cartridge, binding protocol.DevelopmentMediaBinding) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	data := cartridge.Game()
	sum := binding.BaseMediaID
	if sum == "" {
		sum = sha256HexBytes(data)
	}
	next := p.settings
	var resolve mistershell.OptionResolver
	if next.target.CoreID != "" {
		if binding.GameID == "" {
			setCartridgeID(&next.target, sum)
		} else {
			next.target.GameID, next.target.Title = binding.GameID, binding.GameID
		}
		resolve = next.resolveMisterOptions
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := m.LoadN64(bounded, cartridge, binding.Extension, resolve); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.settings = next
	if p.settings.target.CoreID != "" {
		if err := p.applyMisterOptions(bounded, m, view.Identity.PackageID, true); err != nil {
			return p.fail(err)
		}
	}
	p.viewMu.Lock()
	if p.settings.target.CoreID != "" {
		p.optionLibrary.last, p.optionLibrary.lastPkg = p.settings.target, view.Identity.PackageID
	}
	p.mediaUnits[0] = programMediaUnitState{
		mounted:    true,
		bytes:      len(data),
		sha256:     sum,
		baseSHA256: sum,
	}
	p.viewMu.Unlock()
	return nil
}

// loadMisterNeoGeo sends an FESNEO1 container to an active Neo Geo
// fes.mister-shell session, latching MVS/SDRAM state in reset.
func (s *ProgramService) loadMisterNeoGeo(ctx context.Context, session ProgramSession, container []byte, binding protocol.DevelopmentMediaBinding) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	sum := binding.BaseMediaID
	if sum == "" {
		sum = sha256HexBytes(container)
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := m.LoadNeoGeo(bounded, container); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.viewMu.Lock()
	p.mediaUnits[0] = programMediaUnitState{
		mounted:    true,
		bytes:      len(container),
		sha256:     sum,
		baseSHA256: sum,
	}
	p.viewMu.Unlock()
	return nil
}

// loadMisterArcade sends a FESMRA1 arcade launch stream to an active
// fes.mister-shell session, holding reset across all downloads.
func (s *ProgramService) loadMisterArcade(ctx context.Context, session ProgramSession, stream []byte, binding protocol.DevelopmentMediaBinding) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	sum := binding.BaseMediaID
	if sum == "" {
		sum = sha256HexBytes(stream)
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := m.LoadArcade(bounded, stream, nil); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	actions := m.PadActions()
	// An MRA can arrive after the presenter has started. Apply it only to
	// this generation; the next game may select the opposite orientation.
	p.cpuHdmi.mu.Lock()
	if w := p.cpuHdmi.worker; w != nil {
		w.SetArcadeTurn(m.DisplayTurn())
	}
	p.cpuHdmi.mu.Unlock()
	p.viewMu.Lock()
	p.misterPadActions = actions
	p.mediaUnits[0] = programMediaUnitState{
		mounted:    true,
		bytes:      len(stream),
		sha256:     sum,
		baseSHA256: sum,
	}
	p.viewMu.Unlock()
	return nil
}

// LoadMisterShellMedia sends a file over FileIO (0x55/0x56/0x53/0x54/0x53) to an
// active fes.mister-shell session that declares fes.media.blob.
func (s *ProgramService) LoadMisterShellMedia(ctx context.Context, session ProgramSession, data []byte) error {
	cartridge, err := mistershell.ParseCartridge(data)
	if err != nil {
		return err
	}
	return s.loadMisterShellMedia(ctx, session, cartridge, protocol.DevelopmentMediaBinding{})
}

// The upload endpoint verifies a supplied library binding against the bytes
// before taking the operation lock. A direct upload has no library binding.
func (s *ProgramService) loadMisterShellMedia(ctx context.Context, session ProgramSession, cartridge mistershell.Cartridge, binding protocol.DevelopmentMediaBinding) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	data := cartridge.Game()
	sum := binding.BaseMediaID
	if sum == "" {
		sum = sha256HexBytes(data)
	}
	// Stage the identity until the driver admits the swap. In particular,
	// an incompatible memory clock must leave the running session usable.
	next := p.settings
	var resolve mistershell.OptionResolver
	if next.target.CoreID != "" {
		if binding.GameID == "" {
			setCartridgeID(&next.target, sum)
		} else {
			next.target.GameID, next.target.Title = binding.GameID, binding.GameID
		}
		resolve = next.resolveMisterOptions
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := m.LoadCartridge(bounded, cartridge, binding.Extension, resolve); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.settings = next
	if p.settings.target.CoreID != "" {
		if err := p.applyMisterOptions(bounded, m, view.Identity.PackageID, true); err != nil {
			return p.fail(err)
		}
	}
	p.viewMu.Lock()
	if p.settings.target.CoreID != "" {
		p.optionLibrary.last, p.optionLibrary.lastPkg = p.settings.target, view.Identity.PackageID
	}
	p.mediaUnits[0] = programMediaUnitState{
		mounted:    true,
		bytes:      len(data),
		sha256:     sum,
		baseSHA256: sum,
	}
	view.TapeSHA256, view.TapeBytes = sum, len(data)
	p.view = view
	p.viewMu.Unlock()
	return nil
}

func (s *ProgramService) control(ctx context.Context, session ProgramSession, perform func(*computer.Computer) error, running *bool) error {
	return s.controlService(ctx, session, func(p *programService) error {
		c := p.computer.Computer()
		if c == nil {
			return computer.ErrArgument
		}
		return perform(c)
	}, running)
}

func (s *ProgramService) controlService(ctx context.Context, session ProgramSession, perform func(*programService) error, running *bool) error {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	if err := perform(p); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err // Driver argument validation precedes I/O.
		}
		return p.fail(err)
	}
	if running != nil {
		view.Held = !*running
		p.publish(view)
	}
	return nil
}
