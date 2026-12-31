// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"context"
	"fmt"
	"sync"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	rag "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/generated"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// SessionScanoutInfo captures one coherent hardware snapshot from fes_de25_scanout.
type SessionScanoutInfo struct {
	Configured        bool
	Enabled           bool
	Pending           bool
	Quiesced          bool
	Faulted           bool
	DisplayReady      bool
	AcceptedSequence  uint32
	DisplayedSequence uint32
	DisplayedSlot     uint8
	Underflows        uint32
	HardwareErrors    uint32
	SubmitUS          uint32
	ScanoutWaitUS     uint32
}

// WallClockFloor is returned when the platform clock has not yet synced (matching FesGp WallClockSyncedFloor).
var WallClockFloor = time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)

// FPGABackend performs full static-shell load, partial persona load, and shutdown.
type FPGABackend interface {
	ProgramStaticShell(ctx context.Context, shell []byte, buildWords [4]uint32) error
	ProgramPersona(ctx context.Context, persona Persona) error
	ReleaseConfiguration(ctx context.Context) error
}

// ScanoutBackend owns the persistent 720p60 fes_de25_scanout endpoint across PR swaps.
type ScanoutBackend interface {
	Start(ctx context.Context, buildWords [4]uint32) error
	PollScanout(ctx context.Context) (SessionScanoutInfo, error)
	PublishSlot(ctx context.Context, slot uint8) (SessionScanoutInfo, error)
	Revoke(ctx context.Context) error
}

// HPSWindowBackend owns the bounded 256 MiB HPS DDR window for personas like 486sx.
type HPSWindowBackend interface {
	IsOpen() bool
	Open(ctx context.Context, buildWords [4]uint32) error
	ZeroPc386GuestMemory(ctx context.Context) error
	ReleaseAfterQuiesce(ctx context.Context) error
}

// CpuHdmiScanoutProvider is optionally implemented by ScanoutBackend to expose
// the persistent dual-slot scanout arena for CPU-HDMI rendering.
type CpuHdmiScanoutProvider interface {
	CpuHdmiScanoutArena() (arena []byte, orderStores func(), ok bool)
	BackSlot() (uint8, error)
}

// CpuHdmiCaptureProvider is optionally implemented by HPSWindowBackend to expose
// the bounded raw-capture ring inside the open HPS DDR window.
type CpuHdmiCaptureProvider interface {
	CpuHdmiCaptureSlice(offset, length uint64) ([]byte, error)
}

// PersonaMedia owns a persona's storage while its HPS window is open.
// Prepare runs with the new machine held; Save fences its writes while it is
// running; Stop runs after it is held and the slot frozen, before revocation.
type PersonaMedia interface {
	Prepare(context.Context, corepackage.Descriptor, uint32, *BridgeGP, HPSWindowBackend) error
	Save(context.Context, *BridgeGP) error
	Stop(context.Context) error
}

// SessionConfig wires hardware or mock backends for a persistent HDMI+PR shell session.
type SessionConfig struct {
	FPGA      FPGABackend
	PRControl *Controller
	Scanout   ScanoutBackend
	HPSWindow HPSWindowBackend
	GP        *BridgeGP
	WallClock func() time.Time
}

// Session coordinates persistent 720p60 HDMI scanout and live PR slot transitions.
type Session struct {
	mu            sync.Mutex
	audioStreamMu sync.Mutex

	fpga      FPGABackend
	prControl *Controller
	scanout   ScanoutBackend
	hpsWindow HPSWindowBackend
	gp        *BridgeGP
	wallClock func() time.Time

	bundle          *Bundle
	buildWords      [4]uint32
	active          bool
	poisoned        bool
	scanoutBound    bool
	scanoutActive   bool
	windowOpen      bool
	coreRunning     bool
	hasDescriptor   bool
	activeDesc      corepackage.Descriptor
	activePersonaID uint32
	activePersona   string
	activeCoreID    string
	observedCaps    uint16
	observedCaps32  uint32
	hotSwapCount    uint64
	activeMedia     PersonaMedia
}

// NewSession constructs an idle Session controller over cfg.
func NewSession(cfg SessionConfig) (*Session, error) {
	if cfg.FPGA == nil || cfg.PRControl == nil || cfg.Scanout == nil {
		return nil, fmt.Errorf("%w: FPGA, PRControl, and Scanout backends are required", ErrInvalidRequest)
	}
	wc := cfg.WallClock
	if wc == nil {
		wc = func() time.Time { return WallClockFloor }
	}
	return &Session{
		fpga:      cfg.FPGA,
		prControl: cfg.PRControl,
		scanout:   cfg.Scanout,
		hpsWindow: cfg.HPSWindow,
		gp:        cfg.GP,
		wallClock: wc,
	}, nil
}

// SetFirmwareWatchdogKick sets an optional watchdog reload hook before serving requests.
func (s *Session) SetFirmwareWatchdogKick(kick func() error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gp != nil {
		s.gp.kick = kick
	}
}

// Start loads bundle's static base bitstream, opens persistent 720p60 scanout,
// and performs the initial cold freeze+reconfig into the idle persona (0xc0030001).
func (s *Session) Start(ctx context.Context, bundle *Bundle) error {
	if s == nil {
		return fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	if bundle == nil || len(bundle.ShellPayload) == 0 {
		return fmt.Errorf("%w: verified PR shell bundle is required", ErrInvalidRequest)
	}
	idle, ok := bundle.FindPersona("idle")
	if !ok || idle.HardwareID != IdlePersonaID || len(idle.Payload) == 0 {
		return fmt.Errorf("%w: sealed bundle lacks idle persona %#x", ErrInvalidBundle, IdlePersonaID)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.poisoned {
		return fmt.Errorf("%w: persistent HDMI+PR session is poisoned", ErrPoisoned)
	}
	if s.active {
		return fmt.Errorf("%w: persistent HDMI+PR shell is already active", ErrBusy)
	}

	if err := s.fpga.ProgramStaticShell(ctx, bundle.ShellPayload, bundle.ControlWords); err != nil {
		s.poisoned = true
		return err
	}

	id, err := s.prControl.Identify(ctx, bundle.ControlBuildID)
	if err != nil {
		s.poisoned = true
		return err
	}
	if !id.Frozen || id.CompletedSequence != 0 || id.PersonaID != 0 {
		s.poisoned = true
		return fmt.Errorf("%w: new static base not in cold frozen state (seq=%d persona=%#x frozen=%t)",
			ErrCoreMismatch, id.CompletedSequence, id.PersonaID, id.Frozen)
	}

	if err := s.prControl.Reconfigure(ctx, idle.HardwareID, func() error {
		return s.fpga.ProgramPersona(ctx, *idle)
	}); err != nil {
		s.poisoned = true
		return err
	}

	s.scanoutBound = true
	if err := s.scanout.Start(ctx, bundle.ControlWords); err != nil {
		s.poisoned = true
		return err
	}

	s.bundle = bundle
	s.buildWords = bundle.ControlWords
	s.active = true
	s.scanoutActive = true
	s.windowOpen = false
	s.coreRunning = false
	s.hasDescriptor = false
	s.activeDesc = corepackage.Descriptor{}
	s.activePersonaID = idle.HardwareID
	s.activePersona = idle.ID
	s.activeCoreID = idle.CoreID
	s.observedCaps = 0
	s.observedCaps32 = 0
	s.hotSwapCount = 0
	return nil
}

// SwitchPersona cleanly quiesces any active persona, releases any open HPS window,
// partially reconfigures the PR slot into personaIDOrCoreID while 720p60 HDMI scanout
// remains live, discovers the new GP persona, and releases execution.
func (s *Session) SwitchPersona(ctx context.Context, personaIDOrCoreID string, requiresHPSWindow bool) (protocol.HdmiPrShellStatus, error) {
	return s.SwitchPersonaWithFirmware(ctx, personaIDOrCoreID, requiresHPSWindow, nil)
}

func (s *Session) SwitchPersonaWithFirmware(ctx context.Context, personaIDOrCoreID string, requiresHPSWindow bool, firmware []byte) (protocol.HdmiPrShellStatus, error) {
	return s.SwitchPersonaWithMedia(ctx, personaIDOrCoreID, requiresHPSWindow, firmware, nil)
}

// SwitchPersonaWithMedia installs media before releasing the selected machine.
func (s *Session) SwitchPersonaWithMedia(ctx context.Context, personaIDOrCoreID string, requiresHPSWindow bool, firmware []byte, media PersonaMedia) (protocol.HdmiPrShellStatus, error) {
	if s == nil {
		return protocol.HdmiPrShellStatus{}, fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.poisoned {
		return s.statusLocked(), fmt.Errorf("%w: persistent HDMI+PR session is poisoned", ErrPoisoned)
	}
	if !s.active || s.bundle == nil {
		return s.statusLocked(), fmt.Errorf("%w: persistent HDMI+PR shell is not active", ErrInvalidRequest)
	}
	target, ok := s.bundle.FindPersona(personaIDOrCoreID)
	if !ok {
		return s.statusLocked(), fmt.Errorf("%w: unknown PR persona %q", ErrInvalidRequest, personaIDOrCoreID)
	}
	needsWindow := requiresHPSWindow || target.Capture != "" || media != nil
	if media != nil && s.gp == nil {
		return s.statusLocked(), fmt.Errorf("%w: persona media requires a GP bridge", ErrInvalidRequest)
	}
	if target.HardwareID == IdlePersonaID && needsWindow {
		return s.statusLocked(), fmt.Errorf("%w: idle persona cannot claim an HPS DDR window", ErrInvalidRequest)
	}
	if target.HardwareID == IdlePersonaID && len(firmware) != 0 {
		return s.statusLocked(), fmt.Errorf("%w: idle persona cannot accept firmware", ErrInvalidRequest)
	}
	if target.HardwareID == IdlePersonaID && media != nil {
		return s.statusLocked(), fmt.Errorf("%w: idle persona cannot accept media", ErrInvalidRequest)
	}
	// Validate the snapshot before disturbing the currently running persona.
	required := map[string]int{"fes.spectrum": 16384, "fes.c64": 36864, "fes.pcxt-dos": 73728, "fes.atari-st": 196608, "fes.apple2": 16384}[target.CoreID]
	if required == 0 && len(firmware) != 0 {
		return s.statusLocked(), fmt.Errorf("%w: persona does not accept firmware", ErrInvalidRequest)
	}
	if required != 0 && len(firmware) != required {
		return s.statusLocked(), fmt.Errorf("%w: persona requires %d firmware bytes, got %d", ErrInvalidRequest, required, len(firmware))
	}
	if needsWindow && s.hpsWindow == nil {
		return s.statusLocked(), fmt.Errorf("%w: HPS DDR window is unavailable", ErrInvalidRequest)
	}

	// Step A: hold outgoing core reset and release any open HPS window while frozen.
	s.hasDescriptor = false
	s.activeDesc = corepackage.Descriptor{}
	if s.coreRunning && s.activeMedia != nil {
		if err := s.activeMedia.Save(ctx, s.gp); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
	}
	if s.coreRunning && s.gp != nil {
		if err := s.gp.HoldReset(ctx); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
		s.coreRunning = false
	}
	if s.hpsWindow != nil && s.hpsWindow.IsOpen() {
		if err := s.prControl.Freeze(ctx); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
	}
	if s.activeMedia != nil {
		if err := s.activeMedia.Stop(ctx); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
		s.activeMedia = nil
	}
	if s.hpsWindow != nil && s.hpsWindow.IsOpen() {
		if err := s.hpsWindow.ReleaseAfterQuiesce(ctx); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
		s.windowOpen = false
	}

	// Step B: partial reconfigure while frozen; grant HPS window before PR_RESUME if requested.
	if err := s.prControl.Reconfigure(ctx, target.HardwareID, func() error {
		if err := s.fpga.ProgramPersona(ctx, *target); err != nil {
			return err
		}
		if needsWindow {
			return s.hpsWindow.Open(ctx, s.buildWords)
		}
		return nil
	}); err != nil {
		s.poisoned = true
		return s.statusLocked(), err
	}
	s.windowOpen = needsWindow

	// Step C: validate GP identity and start non-idle personas.
	s.observedCaps = 0
	s.observedCaps32 = 0
	if target.HardwareID != IdlePersonaID && s.gp != nil {
		desc, caps, err := DiscoverPersona(ctx, s.gp, *target, s.windowOpen)
		if err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
		if err := s.gp.HoldReset(ctx); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
		if desc.ABI.ID == cg.FesComputerABIID && caps&cg.FesComputerCapabilityPc386Machine != 0 {
			if s.hpsWindow == nil || !s.hpsWindow.IsOpen() {
				s.poisoned = true
				return s.statusLocked(), fmt.Errorf("%w: pc386 persona requires an open HPS DDR window", ErrInvalidRequest)
			}
			if err := s.hpsWindow.ZeroPc386GuestMemory(ctx); err != nil {
				s.poisoned = true
				return s.statusLocked(), err
			}
		}
		if desc.ABI.ID == cg.FesComputerABIID && caps&cg.FesComputerCapabilityRtcWallClock != 0 {
			now := s.wallClock()
			if now.Year() < WallClockFloor.Year() {
				now = WallClockFloor
			}
			if err := s.gp.SetWallClock(ctx, now); err != nil {
				s.poisoned = true
				return s.statusLocked(), err
			}
		}
		started := time.Now()
		progress := func(step string, off int) {
			fmt.Println(firmwareProgressMarker(step, target.ID, off, len(firmware), time.Since(started)))
		}
		if err := s.gp.loadFirmware(ctx, firmware, progress); err != nil {
			s.poisoned = true
			return s.statusLocked(), err
		}
		if media != nil {
			s.activeMedia = media
			if err := media.Prepare(ctx, desc, caps, s.gp, s.hpsWindow); err != nil {
				// The machine has not been released, but the window's Held bit
				// reflects the PR slot, not the execution reset. Freeze first.
				if s.prControl.Freeze(ctx) == nil && media.Stop(ctx) == nil {
					s.activeMedia = nil
				}
				s.poisoned = true
				return s.statusLocked(), err
			}
		}
		defersReleaseForMedia := (desc.ABI.ID == rag.FesApplicationABIID && caps&rag.FesApplicationCapabilityMediaBlob != 0) ||
			(desc.ABI.ID == rag.FesSimpleComputerABIID && caps&rag.FesSimpleComputerCapabilityMediaBlobStream != 0)
		if !defersReleaseForMedia {
			progress("release", len(firmware))
			// A failed exchange can still have released the guest. Shutdown
			// must hold it before stopping media or revoking its window.
			s.coreRunning = true
			if err := s.gp.Release(ctx); err != nil {
				s.poisoned = true
				return s.statusLocked(), err
			}
		}
		s.activeDesc = desc
		s.hasDescriptor = true
		s.coreRunning = true
		s.observedCaps = uint16(caps)
		s.observedCaps32 = caps
	}

	s.activePersonaID = target.HardwareID
	s.activePersona = target.ID
	s.activeCoreID = target.CoreID
	s.hotSwapCount++
	return s.statusLocked(), nil
}

// StopToIdle hot-swaps back to the idle persona without dropping HDMI sync.
func (s *Session) StopToIdle(ctx context.Context) (protocol.HdmiPrShellStatus, error) {
	return s.SwitchPersona(ctx, "idle", false)
}

// PollScanout returns a coherent telemetry snapshot from persistent fes_de25_scanout.
func (s *Session) PollScanout(ctx context.Context) (SessionScanoutInfo, error) {
	if s == nil {
		return SessionScanoutInfo{}, fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	active := s.active && s.scanoutActive
	sc := s.scanout
	s.mu.Unlock()
	if !active || sc == nil {
		return SessionScanoutInfo{}, fmt.Errorf("%w: persistent HDMI scanout is not active", ErrInvalidRequest)
	}
	return sc.PollScanout(ctx)
}

// PublishScanoutSlot flips the persistent HDMI scanout backbuffer while idle.
func (s *Session) PublishScanoutSlot(ctx context.Context, slot uint8) (SessionScanoutInfo, error) {
	if s == nil {
		return SessionScanoutInfo{}, fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	poisoned := s.poisoned
	active := s.active && s.scanoutActive
	sc := s.scanout
	s.mu.Unlock()
	if poisoned {
		return SessionScanoutInfo{}, fmt.Errorf("%w: persistent HDMI+PR session is poisoned", ErrPoisoned)
	}
	if !active || sc == nil {
		return SessionScanoutInfo{}, fmt.Errorf("%w: persistent HDMI scanout is not active", ErrInvalidRequest)
	}
	return sc.PublishSlot(ctx, slot)
}

// Shutdown cleanly quiesces cores, releases HPS DDR windows, freezes PR slot,
// revokes scanout, and releases full FPGA configuration.
func (s *Session) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active && !s.poisoned && !s.scanoutBound {
		return nil
	}
	s.hasDescriptor = false
	s.activeDesc = corepackage.Descriptor{}
	if s.coreRunning && s.activeMedia != nil {
		if err := s.activeMedia.Save(ctx, s.gp); err != nil {
			s.poisoned = true
			return err
		}
	}
	if s.coreRunning && s.gp != nil {
		if err := s.gp.HoldReset(ctx); err != nil {
			s.poisoned = true
			return err
		}
		s.coreRunning = false
	}
	if s.hpsWindow != nil && s.hpsWindow.IsOpen() {
		if err := s.prControl.Freeze(ctx); err != nil {
			s.poisoned = true
			return err
		}
	}
	if s.activeMedia != nil {
		if err := s.activeMedia.Stop(ctx); err != nil {
			s.poisoned = true
			return err
		}
		s.activeMedia = nil
	}
	if s.hpsWindow != nil && s.hpsWindow.IsOpen() {
		if err := s.hpsWindow.ReleaseAfterQuiesce(ctx); err != nil {
			s.poisoned = true
			return err
		}
		s.windowOpen = false
	}
	if s.active && !s.poisoned {
		if err := s.prControl.Freeze(ctx); err != nil {
			s.poisoned = true
			return err
		}
	}
	if s.scanoutActive || s.scanoutBound {
		if err := s.scanout.Revoke(ctx); err != nil {
			s.poisoned = true
			return err
		}
		s.scanoutActive = false
		s.scanoutBound = false
	}
	if err := s.fpga.ReleaseConfiguration(ctx); err != nil {
		s.poisoned = true
		return err
	}
	s.prControl.Reset()
	s.active = false
	s.poisoned = false
	s.bundle = nil
	s.buildWords = [4]uint32{}
	s.activePersonaID = 0
	s.activePersona = ""
	s.activeCoreID = ""
	s.observedCaps = 0
	s.observedCaps32 = 0
	return nil
}

// Status returns the FogCast-compatible status snapshot for this session.
func (s *Session) Status() protocol.HdmiPrShellStatus {
	if s == nil {
		return protocol.HdmiPrShellStatus{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

// ActiveDescriptor returns the GP-discovered descriptor of the currently running non-idle persona.
func (s *Session) ActiveDescriptor() (corepackage.Descriptor, bool) {
	if s == nil {
		return corepackage.Descriptor{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasDescriptor {
		return corepackage.Descriptor{}, false
	}
	return s.activeDesc, true
}

// ActiveCaps returns the ABI ID and 32-bit capability mask for the active running persona.
func (s *Session) ActiveCaps() (string, uint32, bool) {
	if s == nil {
		return "", 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.coreRunning || !s.hasDescriptor {
		return "", 0, false
	}
	return s.activeDesc.ABI.ID, s.observedCaps32, true
}

func (s *Session) requireRunningGPLocked() error {
	if s.poisoned {
		return fmt.Errorf("%w: persistent HDMI+PR session is poisoned", ErrPoisoned)
	}
	if !s.active || !s.coreRunning || !s.hasDescriptor || s.gp == nil {
		return fmt.Errorf("%w: no running PR persona accepts GP input", ErrInvalidRequest)
	}
	return nil
}

func (s *Session) recordGPErrorLocked(err error) error {
	if err != nil && s.gp != nil && s.gp.Poisoned() {
		s.poisoned = true
	}
	return err
}

// Keyboard delivers a 9-row USB HID bitmap to an active fes.computer persona
// (choosing fes.keyboard.events over fes.keyboard.hid when advertised).
func (s *Session) Keyboard(ctx context.Context, rows [9]uint16) error {
	if s == nil {
		return fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRunningGPLocked(); err != nil {
		return err
	}
	if s.activeDesc.ABI.ID != cg.FesComputerABIID {
		return nil
	}
	if s.observedCaps32&cg.FesComputerCapabilityKeyboardEvents != 0 {
		return s.recordGPErrorLocked(s.gp.KeyboardEvents(ctx, rows))
	}
	if s.observedCaps32&cg.FesComputerCapabilityKeyboardHid != 0 {
		return s.recordGPErrorLocked(s.gp.KeyboardHID(ctx, rows))
	}
	return nil
}

// ServiceKeyboard advances pending fes.keyboard.events transitions on the active persona.
func (s *Session) ServiceKeyboard(ctx context.Context) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRunningGPLocked(); err != nil {
		return false, err
	}
	if s.activeDesc.ABI.ID != cg.FesComputerABIID || s.observedCaps32&cg.FesComputerCapabilityKeyboardEvents == 0 {
		return false, nil
	}
	pending, err := s.gp.ServiceKeyboard(ctx)
	return pending, s.recordGPErrorLocked(err)
}

// ControllerButtons updates one controller port on the active PR persona matching its ABI.
func (s *Session) ControllerButtons(ctx context.Context, port uint8, mask uint16) error {
	if s == nil {
		return fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRunningGPLocked(); err != nil {
		return err
	}
	switch s.activeDesc.ABI.ID {
	case cg.FesComputerABIID:
		if s.observedCaps32&cg.FesComputerCapabilityGamepadPorts != 0 {
			return s.recordGPErrorLocked(s.gp.ControllerButtons(ctx, port, mask))
		}
	case rag.FesApplicationABIID:
		if s.observedCaps32&rag.FesApplicationCapabilityGamepadPorts != 0 {
			return s.recordGPErrorLocked(s.gp.ApplicationControllerButtons(ctx, port, mask))
		}
		if s.observedCaps32&rag.FesApplicationCapabilityGamepad != 0 && port == 0 {
			return s.recordGPErrorLocked(s.gp.SinglePadButtons(ctx, mask))
		}
	case rag.FesGpABIID:
		if s.observedCaps32&rag.FesGpCapabilityGamepad != 0 && port == 0 {
			return s.recordGPErrorLocked(s.gp.SinglePadButtons(ctx, mask))
		}
	}
	return nil
}

// MouseRelative delivers one signed 8-bit relative motion and button update to the active persona.
func (s *Session) MouseRelative(ctx context.Context, dx, dy int8, buttons uint8) error {
	if s == nil {
		return fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRunningGPLocked(); err != nil {
		return err
	}
	if s.activeDesc.ABI.ID != cg.FesComputerABIID || s.observedCaps32&cg.FesComputerCapabilityMouseRelative == 0 {
		return nil
	}
	return s.recordGPErrorLocked(s.gp.MouseRelative(ctx, dx, dy, buttons))
}

// NeutralizeInput clears keyboard, controller, and mouse inputs on the active persona.
func (s *Session) NeutralizeInput(ctx context.Context) error {
	if s == nil {
		return fmt.Errorf("%w: nil session", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRunningGPLocked(); err != nil {
		return err
	}
	switch s.activeDesc.ABI.ID {
	case cg.FesComputerABIID:
		if s.observedCaps32&cg.FesComputerCapabilityKeyboardEvents != 0 {
			if err := s.gp.KeyboardEvents(ctx, [9]uint16{}); err != nil {
				return s.recordGPErrorLocked(err)
			}
		} else if s.observedCaps32&cg.FesComputerCapabilityKeyboardHid != 0 {
			if err := s.gp.KeyboardHID(ctx, [9]uint16{}); err != nil {
				return s.recordGPErrorLocked(err)
			}
		}
		if s.observedCaps32&cg.FesComputerCapabilityGamepadPorts != 0 {
			for port := uint8(0); port < uint8(cg.FesComputerControllerPortCount); port++ {
				if err := s.gp.ControllerButtons(ctx, port, 0); err != nil {
					return s.recordGPErrorLocked(err)
				}
			}
		}
		if s.observedCaps32&cg.FesComputerCapabilityMouseRelative != 0 {
			if err := s.gp.MouseRelative(ctx, 0, 0, 0); err != nil {
				return s.recordGPErrorLocked(err)
			}
		}
	case rag.FesApplicationABIID:
		if s.observedCaps32&rag.FesApplicationCapabilityGamepadPorts != 0 {
			for port := uint8(0); port < uint8(rag.FesApplicationControllerPortCount); port++ {
				if err := s.gp.ApplicationControllerButtons(ctx, port, 0); err != nil {
					return s.recordGPErrorLocked(err)
				}
			}
		} else if s.observedCaps32&rag.FesApplicationCapabilityGamepad != 0 {
			if err := s.gp.SinglePadButtons(ctx, 0); err != nil {
				return s.recordGPErrorLocked(err)
			}
		}
	case rag.FesGpABIID:
		if s.observedCaps32&rag.FesGpCapabilityGamepad != 0 {
			if err := s.gp.SinglePadButtons(ctx, 0); err != nil {
				return s.recordGPErrorLocked(err)
			}
		}
	case rag.FesSimpleComputerABIID:
		if s.observedCaps32&rag.FesSimpleComputerCapabilityKeyboard != 0 {
			if err := s.gp.NeutralizeSimpleComputerKeyboard(ctx); err != nil {
				return s.recordGPErrorLocked(err)
			}
		}
	}
	return nil
}

// CpuHdmiBackends returns the active scanout and HPS-window backends while a
// non-idle PR persona is running with an open HPS DDR window.
func (s *Session) CpuHdmiBackends() (ScanoutBackend, HPSWindowBackend, bool) {
	if s == nil {
		return nil, nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.poisoned || !s.coreRunning || !s.windowOpen || s.scanout == nil || s.hpsWindow == nil {
		return nil, nil, false
	}
	return s.scanout, s.hpsWindow, true
}

func (s *Session) statusLocked() protocol.HdmiPrShellStatus {
	st := protocol.HdmiPrShellStatus{
		Supported:       true,
		Active:          s.active,
		Poisoned:        s.poisoned,
		ScanoutActive:   s.scanoutActive,
		WindowOpen:      s.windowOpen,
		CoreRunning:     s.coreRunning,
		ActivePersonaID: s.activePersonaID,
		ObservedCaps:    s.observedCaps,
		HotSwapCount:    s.hotSwapCount,
		ActivePersona:   s.activePersona,
		ActiveCoreID:    s.activeCoreID,
	}
	if s.bundle != nil {
		st.BuildID = s.bundle.BuildID
		st.ControlBuildID = s.bundle.ControlBuildID
		st.PackageID = s.bundle.PackageID
		st.SignatureKeyID = s.bundle.Info.SignatureKeyID
		st.Personas = append([]string(nil), s.bundle.Info.Personas...)
	} else {
		st.Personas = []string{}
	}
	return st
}

func firmwareProgressMarker(step, id string, off, size int, elapsed time.Duration) string {
	ms := elapsed.Milliseconds()
	if step == "ready" {
		rate := int64(0)
		if elapsed > 0 {
			rate = int64(float64(off) / elapsed.Seconds())
		}
		return fmt.Sprintf("FES_NATIVE_PR_SHELL_FIRMWARE step=%s id=%s off=%d bytes=%d elapsed_ms=%d bytes_per_s=%d", step, id, off, size, ms, rate)
	}
	return fmt.Sprintf("FES_NATIVE_PR_SHELL_FIRMWARE step=%s id=%s off=%d bytes=%d elapsed_ms=%d", step, id, off, size, ms)
}
