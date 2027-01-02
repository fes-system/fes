// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/linux/de25/fpgamgr"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	defaultOverlayName      = "fes-runtime"
	defaultFirmwareName     = fpgamgr.DefaultFirmwareName
	defaultMaxFirmwareBytes = 32 * 1024 * 1024
	defaultLeaseTimeout     = 10 * time.Second
	containedDevProfile     = "development-contained-v1"
)

// Engine owns the DE25 Linux runtime state machine and hardware backend lifecycle.
type Engine struct {
	idleDisplay       IdleDisplay
	displayEpoch      uint64
	frames            frameWindow
	arcadeDisplay     ArcadeDisplay
	mu                sync.Mutex
	cfg               Config
	instance          string
	state             string
	execution         string
	generation        uint64
	activeOverlay     string
	activePackage     *ActivePackage
	activeCore        *string
	activeInterfaces  []Interface
	mediaUnits        []protocol.MediaUnitStatus
	shell             ShellSession
	keyboard          mistershell.Keyboard
	kbDrainRunning    bool
	kbDrainCancel     context.CancelFunc
	lastAnalog        [4][4]int8
	lastError         *ErrorPayload
	rebootRequired    bool
	hasActiveBitmap   bool
	specializedActive bool
}

// New constructs and validates an Engine instance.
func New(cfg Config) (*Engine, error) {
	if cfg.FPGA == nil {
		return nil, errors.New("de25engine: FPGA backend is required")
	}
	if cfg.OverlayName == "" {
		cfg.OverlayName = defaultOverlayName
	}
	if cfg.FirmwareName == "" {
		cfg.FirmwareName = defaultFirmwareName
	}
	if cfg.MaxFirmwareBytes <= 0 {
		cfg.MaxFirmwareBytes = defaultMaxFirmwareBytes
	}
	if cfg.InspectPackage == nil {
		cfg.InspectPackage = corepackage.InspectPackage
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	instance := cfg.RuntimeInstanceID
	if instance == "" {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, fmt.Errorf("de25engine: generate instance ID: %w", err)
		}
		if raw == ([16]byte{}) {
			raw[15] = 1
		}
		instance = hex.EncodeToString(raw[:])
	}
	if len(instance) != 32 || instance == strings.Repeat("0", 32) {
		return nil, errors.New("de25engine: invalid runtime instance ID")
	}
	if !cfg.SkipBoardCheck {
		if err := cfg.FPGA.VerifyBoardModel(); err != nil {
			return nil, err
		}
	}
	return &Engine{
		cfg:       cfg,
		instance:  instance,
		state:     "idle",
		execution: "none",
	}, nil
}

// InstanceID returns the engine's non-zero 32-hex runtime instance identifier.
func (e *Engine) InstanceID() string {
	return e.instance
}

func defaultCapabilities() Capabilities {
	// Strictly sorted and unique to satisfy misterruntime.validCapabilities.
	return Capabilities{
		ProgrammingProfiles: []string{"de25-linux-menu-v1", "de25-mister-shell-v1", containedDevProfile},
		ABIs: []ABI{
			{
				ID:    "fes.mister-shell",
				Major: 1,
				Minor: 12,
				Interfaces: []Interface{
					{ID: "fes.arcade.rotation", Major: 1, Minor: 0},
					{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0},
					{ID: "fes.capture.de25-native", Major: 1, Minor: 0},
					{ID: "fes.fabric.de25-hps-window", Major: 1, Minor: 0},
					{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
					{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0},
					{ID: "fes.gamepad", Major: 1, Minor: 0},
					{ID: "fes.gamepad.analog", Major: 1, Minor: 0},
					{ID: "fes.keyboard.hid", Major: 1, Minor: 0},
					{ID: "fes.media.blob", Major: 1, Minor: 0},
					{ID: "fes.media.blob-stream", Major: 1, Minor: 0},
					{ID: "fes.memory.hps-ddr", Major: 1, Minor: 0},
					{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
					{ID: "fes.video.session-display", Major: 1, Minor: 0},
				},
			},
		},
		ActiveInterfaces: []Interface{},
	}
}

func (e *Engine) snapshotLocked(errPayload *ErrorPayload) Response {
	inst := e.instance
	caps := defaultCapabilities()
	if len(e.activeInterfaces) > 0 {
		caps.ActiveInterfaces = append([]Interface(nil), e.activeInterfaces...)
	}
	if e.activePackage != nil && e.shell != nil && e.activePackage.Descriptor.Target.ProgrammingProfile == protocol.MisterShellProfile {
		// The shell also maps triggers and stick directions. Keep their input
		// bindings without emitting keys the Protocol 2 guide cannot represent.
		caps.PadActions = make(map[string]string)
		for key, label := range e.shell.PadActions() {
			if protocol.ValidPadAction(key, label) {
				caps.PadActions[key] = label
			}
		}
		for _, iface := range caps.ActiveInterfaces {
			if iface.ID == protocol.MediaStreamInterface().ID {
				caps.MediaStream = shellStream(e.activePackage.Descriptor)
				break
			}
		}
	}
	if len(e.mediaUnits) > 0 {
		caps.MediaUnits = append([]protocol.MediaUnitStatus(nil), e.mediaUnits...)
	}
	resp := Response{
		RuntimeInstance: &inst,
		Protocol:        ProtocolVersion,
		OK:              errPayload == nil,
		State:           e.state,
		Execution:       e.execution,
		Core:            e.activeCore,
		Error:           errPayload,
		Version:         EngineVersion,
		Capabilities:    caps,
		ActivePackage:   e.activePackage,
	}
	if e.state == "running_development" {
		gen := e.generation
		resp.Generation = &gen
	}
	if e.arcadeDisplay != nil {
		resp.MenuDisplay = e.menuStatusLocked()
	}
	return resp
}

// Status returns the current runtime state snapshot and optional live transmitter health.
func (e *Engine) Status(ctx context.Context) Response {
	e.mu.Lock()
	lastErr := e.lastError
	resp := e.snapshotLocked(lastErr)
	txReader := e.cfg.ReadTransmitter
	e.mu.Unlock()

	if txReader != nil {
		if tx, err := txReader(ctx); err == nil && tx != nil {
			if resp.MenuDisplay == nil {
				resp.MenuDisplay = &MenuDisplay{}
			}
			if resp.MenuDisplay.Live == nil {
				resp.MenuDisplay.Live = &MenuDisplayLive{}
			}
			resp.MenuDisplay.Live.Transmitter = tx
		}
	}
	return resp
}

// Handle dispatches one Protocol-2 request to the engine.
func (e *Engine) Handle(ctx context.Context, req Request) Response {
	if req.Protocol != ProtocolVersion {
		return e.errorResponse("unsupported_protocol", fmt.Sprintf("protocol %d unsupported (want %d)", req.Protocol, ProtocolVersion), "request")
	}
	switch req.Operation {
	case "status":
		return e.Status(ctx)
	case "stop":
		return e.Stop(ctx)
	case "recover_idle":
		return e.RecoverIdle(ctx)
	case "clear_media":
		return e.ClearMedia(ctx, req)
	case "replace_live_media":
		return e.ReplaceLiveMedia(ctx, req)
	case "load_development_rbf":
		if req.ProgrammingProfile != containedDevProfile {
			return e.errorResponse("unsupported_programming_profile", fmt.Sprintf("programming profile %q unsupported (want %q)", req.ProgrammingProfile, containedDevProfile), "compatibility")
		}
		return e.LoadDevelopmentRBF(ctx, req.RBF)
	case "inspect_core":
		return e.InspectCore(req)
	case "load_core":
		return e.LoadCore(ctx, req)
	case "load_media":
		return e.LoadMedia(ctx, req)
	case "load_media_stream":
		return e.LoadMediaStream(ctx, req)
	case "core_options":
		return e.CoreOptions(ctx, req)
	case "set_core_option":
		return e.SetCoreOption(ctx, req)
	case "set_controller":
		return e.SetController(ctx, req)
	case "set_keyboard":
		return e.SetKeyboard(ctx, req)
	case "send_mouse_relative":
		return e.SendMouseRelative(ctx, req)
	case "set_nds_touch":
		return e.SetNDSTouch(ctx, req)
	case "set_keyboard_hid":
		return e.SetKeyboardHID(ctx, req)
	case "capture_zx81_tape":
		return e.CaptureZX81Tape(ctx, req)
	case "acknowledge_zx81_tape":
		return e.AcknowledgeZX81Tape(ctx, req)
	case "set_osd":
		return e.SetOSD(ctx, req)
	case "capture_audio":
		resp, _ := e.CaptureAudio(ctx, req)
		return resp
	case "capture_frame":
		resp, _ := e.CaptureFrame(ctx, req)
		return resp
	case "display_edid":
		return e.DisplayEDID(ctx)
	case "insert_media":
		return e.InsertMedia(ctx, req)
	case "eject_media":
		return e.EjectMedia(ctx, req)
	case "save_media":
		return e.SaveMedia(ctx, req)
	case "inspect_media_data":
		return e.InspectMediaData(ctx, req)
	case "discard_media_data":
		return e.DiscardMediaData(ctx, req)
	case "export_media_data":
		return e.ExportMediaData(ctx, req)
	case "inspect_core_data":
		return e.InspectCoreData(ctx, req)
	case "update_core_settings":
		return e.UpdateCoreSettings(ctx, req)
	case "load_composed_core":
		return e.LoadComposedCore(ctx, req)
	case "load_rom_core", "load_rom_library_core", "load_rom_composed_core":
		return e.LoadROMCore(ctx, req)
	case "load_initialized_core", "load_initialized_library_core", "load_initialized_composed_core":
		return e.LoadInitializedCore(ctx, req)
	case "load_library_core":
		return e.LoadLibraryCore(ctx, req)
	case "insert_library_media":
		return e.InsertLibraryMedia(ctx, req)
	case "load_dreamcast_core":
		return e.LoadDreamcastCore(ctx, req)
	case "load_nds_core":
		return e.LoadNDSCore(ctx, req)
	case "load_model3_core":
		return e.LoadModel3Core(ctx, req)
	case "dreamcast_framebuffer":
		resp, _ := e.DreamcastFramebuffer(ctx, req)
		return resp
	case "stop_dreamcast":
		return e.StopDreamcast(ctx)
	case "native_capture_start", "native_capture_status", "native_capture_stop", "native_capture_abort":
		return e.HandleNativeCapture(ctx, req)
	case "cpu_hdmi_start", "cpu_hdmi_status", "cpu_hdmi_stop":
		return e.HandleCPUHDMI(ctx, req)
	case "hdmi_pr_shell_status", "hdmi_pr_shell_start", "hdmi_pr_shell_switch", "hdmi_pr_shell_stop_to_idle", "hdmi_pr_shell_shutdown":
		return e.HandleHDMIPRShell(ctx, req)
	case "configure_menu":
		return e.ConfigureMenu(ctx, req)
	case "menu_frame_grant":
		return e.MenuFrameGrant(ctx, req)
	case "menu_frame_begin":
		return e.MenuFrameBegin(ctx, req)
	case "menu_frame_commit":
		return e.MenuFrameCommit(ctx, req)
	case "menu_audio":
		return e.MenuAudio(ctx, req)
	case "session_display":
		if e.hasDisplay() {
			return e.sessionDisplay(req)
		}
		return e.SessionDisplay(ctx, req)
	case "display_refresh":
		return e.DisplayRefresh(ctx, req)
	default:
		return e.errorResponse("unsupported_interface", fmt.Sprintf("operation %q not yet implemented in de25engine", req.Operation), "request")
	}
}

func (e *Engine) errorResponse(code, msg, phase string) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked(&ErrorPayload{
		Code:    code,
		Message: msg,
		Phase:   phase,
	})
}

// rollbackLocked attempts to remove the overlay and release the lease. If
// removal fails (and is not os.ErrNotExist), ownership stays latched in
// reboot_required so subsequent loads cannot race a partially applied overlay.
func (e *Engine) rollbackLocked(origCode, origMsg, origPhase string) Response {
	remErr := e.cfg.FPGA.RemoveOverlay(e.cfg.OverlayName)
	if remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
		errPayload := &ErrorPayload{
			Code:    "idle_failed",
			Message: fmt.Sprintf("%s (overlay rollback failed: %v)", origMsg, remErr),
			Phase:   "recovery",
		}
		e.activeOverlay = e.cfg.OverlayName
		e.hasActiveBitmap = true
		e.activePackage = nil
		e.activeCore = nil
		e.activeInterfaces = nil
		e.mediaUnits = nil
		e.shell = nil
		e.resetInputLocked()
		e.state = "reboot_required"
		e.execution = "none"
		e.rebootRequired = true
		e.lastError = errPayload
		return e.snapshotLocked(errPayload)
	}
	_ = e.cfg.FPGA.ReleaseLease()
	return e.snapshotLocked(&ErrorPayload{
		Code:    origCode,
		Message: origMsg,
		Phase:   origPhase,
	})
}

// LoadDevelopmentRBF validates, stages, applies an overlay for rbfPath, and
// optionally opens a MiSTer shell session if configured.
func (e *Engine) LoadDevelopmentRBF(ctx context.Context, rbfPath string) Response {
	if rbfPath == "" || !filepath.IsAbs(rbfPath) || strings.ContainsRune(rbfPath, 0) {
		return e.errorResponse("invalid_request", "load_development_rbf requires an absolute rbf path", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rebootRequired {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "idle_failed",
			Message: "runtime requires reboot before loading another core",
			Phase:   "recovery",
		})
	}
	if e.hasActiveBitmap {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "busy",
			Message: "stop the active runtime session before loading a development RBF",
			Phase:   "request",
		})
	}

	rbf, err := e.readFileBounded(rbfPath, int64(e.cfg.MaxFirmwareBytes))
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "missing_media",
			Message: fmt.Sprintf("read RBF %q: %v", rbfPath, err),
			Phase:   "request",
		})
	}
	if len(rbf) == 0 || len(rbf) > e.cfg.MaxFirmwareBytes {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("RBF size %d outside [1, %d]", len(rbf), e.cfg.MaxFirmwareBytes),
			Phase:   "request",
		})
	}
	if e.cfg.BuildOverlay == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "unsupported_interface",
			Message: "overlay builder not configured",
			Phase:   "programming",
		})
	}
	dtbo, err := e.cfg.BuildOverlay()
	if err != nil || len(dtbo) == 0 {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "program_failed",
			Message: fmt.Sprintf("build overlay: %v", err),
			Phase:   "programming",
		})
	}
	leaseCtx, leaseCancel := context.WithTimeout(ctx, defaultLeaseTimeout)
	defer leaseCancel()
	if err := e.cfg.FPGA.AcquireLease(leaseCtx); err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "busy",
			Message: fmt.Sprintf("acquire FPGA lease: %v", err),
			Phase:   "programming",
		})
	}
	if err := e.cfg.FPGA.StageFirmware(e.cfg.FirmwareName, rbf); err != nil {
		_ = e.cfg.FPGA.ReleaseLease()
		return e.snapshotLocked(&ErrorPayload{
			Code:    "program_failed",
			Message: fmt.Sprintf("stage firmware: %v", err),
			Phase:   "programming",
		})
	}
	if err := e.cfg.FPGA.ApplyOverlay(e.cfg.OverlayName, dtbo); err != nil {
		return e.rollbackLocked("program_failed", fmt.Sprintf("apply overlay: %v", err), "programming")
	}
	state, err := e.cfg.FPGA.State()
	if err != nil || strings.TrimSpace(state) != "operating" {
		return e.rollbackLocked("program_failed", fmt.Sprintf("fpga_manager state=%q err=%v", state, err), "programming")
	}

	var shell ShellSession
	if e.cfg.OpenShell != nil {
		shell, err = e.cfg.OpenShell(ctx)
		if err != nil {
			return e.rollbackLocked("core_mismatch", fmt.Sprintf("open MiSTer shell: %v", err), "identity")
		}
		if shell != nil {
			if err := shell.Start(ctx); err != nil {
				_ = shell.Quiesce(ctx)
				return e.rollbackLocked("io_failed", fmt.Sprintf("start MiSTer shell: %v", err), "lifecycle")
			}
		}
	}

	e.activeOverlay = e.cfg.OverlayName
	e.hasActiveBitmap = true
	e.activePackage = nil
	e.activeCore = nil
	e.activeInterfaces = nil
	e.mediaUnits = nil
	e.shell = shell
	e.resetInputLocked()
	e.generation++
	e.state = "running_development"
	e.execution = "development"
	e.lastError = nil
	return e.snapshotLocked(nil)
}

// Stop quiesces any active shell session, removes the owned overlay, and returns to idle.
// On quiesce or overlay removal failure it latches reboot_required (idle_failed/recovery).
func (e *Engine) Stop(ctx context.Context) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rebootRequired {
		return e.snapshotLocked(e.lastError)
	}
	if e.idleDisplay != nil {
		return e.snapshotLocked(nil)
	}
	if !e.hasActiveBitmap && !e.specializedActive && e.shell == nil && e.activeOverlay == "" {
		e.state = "idle"
		e.execution = "none"
		e.lastError = nil
		return e.bootMenuLocked(ctx)
	}
	_, arcade := e.arcadeDisplay.(ArcadeSession)
	stopErr := e.closeDisplayLocked()
	if e.specializedActive {
		if e.cfg.SpecializedCores == nil {
			stopErr = errors.New("stop specialized core: backend unavailable")
		} else if ep := e.cfg.SpecializedCores.StopDreamcast(ctx); ep != nil {
			stopErr = fmt.Errorf("stop specialized core: %s", ep.Message)
		} else {
			e.specializedActive = false
		}
	}
	if e.shell != nil {
		if !arcade {
			if err := e.shell.Quiesce(ctx); err != nil {
				stopErr = errors.Join(stopErr, fmt.Errorf("quiesce shell: %w", err))
			}
		}
		e.shell = nil
		e.resetInputLocked()
	}
	if e.activeOverlay != "" {
		if err := e.cfg.FPGA.RemoveOverlay(e.activeOverlay); err != nil && stopErr == nil {
			stopErr = fmt.Errorf("remove overlay: %w", err)
		}
		e.activeOverlay = ""
	}
	if err := e.cfg.FPGA.ReleaseLease(); err != nil && stopErr == nil {
		stopErr = fmt.Errorf("release FPGA lease: %w", err)
	}
	e.hasActiveBitmap = false
	e.activePackage = nil
	e.activeCore = nil
	e.activeInterfaces = nil
	e.mediaUnits = nil
	if stopErr != nil {
		errPayload := &ErrorPayload{
			Code:    "idle_failed",
			Message: stopErr.Error(),
			Phase:   "recovery",
		}
		e.state = "reboot_required"
		e.execution = "none"
		e.rebootRequired = true
		e.lastError = errPayload
		return e.snapshotLocked(errPayload)
	}
	e.state = "idle"
	e.execution = "none"
	e.lastError = nil
	return e.bootMenuLocked(ctx)
}

// RecoverIdle tears down any active shell, overlay, and FPGA lease—including
// after a prior reboot_required fault—and returns to idle when teardown succeeds.
func (e *Engine) RecoverIdle(ctx context.Context) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.rebootRequired && !e.hasActiveBitmap && !e.specializedActive && e.shell == nil && e.activeOverlay == "" {
		e.state = "idle"
		e.execution = "none"
		e.lastError = nil
		return e.snapshotLocked(nil)
	}
	_, arcade := e.arcadeDisplay.(ArcadeSession)
	recErr := e.closeDisplayLocked()
	if e.specializedActive {
		if e.cfg.SpecializedCores == nil {
			recErr = errors.New("stop specialized core: backend unavailable")
		} else if ep := e.cfg.SpecializedCores.StopDreamcast(ctx); ep != nil {
			recErr = fmt.Errorf("stop specialized core: %s", ep.Message)
		} else {
			e.specializedActive = false
		}
	}
	if e.shell != nil {
		e.shell.StopDisc()
		if !arcade {
			recErr = errors.Join(recErr, e.shell.Quiesce(ctx))
		}
		e.shell = nil
		e.resetInputLocked()
	}
	overlay := e.activeOverlay
	if overlay == "" && e.rebootRequired {
		overlay = e.cfg.OverlayName
	}
	if overlay != "" {
		leaseCtx, leaseCancel := context.WithTimeout(ctx, defaultLeaseTimeout)
		leaseErr := e.cfg.FPGA.AcquireLease(leaseCtx)
		leaseCancel()
		if leaseErr != nil {
			errPayload := &ErrorPayload{
				Code:    "idle_failed",
				Message: fmt.Sprintf("acquire FPGA lease: %v", leaseErr),
				Phase:   "recovery",
			}
			e.state = "reboot_required"
			e.execution = "none"
			e.rebootRequired = true
			e.lastError = errPayload
			return e.snapshotLocked(errPayload)
		}
		if err := e.cfg.FPGA.RemoveOverlay(overlay); err != nil && !errors.Is(err, os.ErrNotExist) && recErr == nil {
			recErr = fmt.Errorf("remove overlay: %w", err)
		}
		e.activeOverlay = ""
	}
	if err := e.cfg.FPGA.ReleaseLease(); err != nil && recErr == nil {
		recErr = fmt.Errorf("release FPGA lease: %w", err)
	}
	e.hasActiveBitmap = false
	e.activePackage = nil
	e.activeCore = nil
	e.activeInterfaces = nil
	e.mediaUnits = nil
	if recErr != nil {
		errPayload := &ErrorPayload{
			Code:    "idle_failed",
			Message: recErr.Error(),
			Phase:   "recovery",
		}
		e.state = "reboot_required"
		e.execution = "none"
		e.rebootRequired = true
		e.lastError = errPayload
		return e.snapshotLocked(errPayload)
	}
	e.rebootRequired = false
	e.state = "idle"
	e.execution = "none"
	e.lastError = nil
	return e.bootMenuLocked(ctx)
}

// SetController forwards gamepad button state to the active MiSTer shell session.
func (e *Engine) SetController(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != "running_development" || e.shell == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: "no active MiSTer shell session",
			Phase:   "input",
		})
	}
	if req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "stale_revision",
			Message: "generation mismatch",
			Phase:   "input",
		})
	}
	if req.Port > 3 {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("controller port %d out of range [0, 3]", req.Port),
			Phase:   "input",
		})
	}
	if e.frames.focus == "launcher" && e.arcadeDisplay != nil {
		return e.snapshotLocked(nil)
	}
	port := uint8(req.Port)
	if err := e.shell.SetButtonsForPort(ctx, port, req.Buttons); err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "io_failed",
			Message: fmt.Sprintf("set buttons: %v", err),
			Phase:   "input",
		})
	}
	if req.Axes != nil {
		var next [4]int8
		for i, axis := range *req.Axes {
			if axis == -32768 {
				return e.snapshotLocked(&ErrorPayload{
					Code:    "invalid_request",
					Message: fmt.Sprintf("controller axis %d value -32768 out of range [-32767, 32767]", i),
					Phase:   "input",
				})
			}
			next[i] = int8((int32(axis) * 127) / 32767)
		}
		if next != e.lastAnalog[port] {
			if err := e.shell.SetAnalog(ctx, port, next[0], next[1], next[2], next[3]); err != nil {
				return e.snapshotLocked(&ErrorPayload{
					Code:    "io_failed",
					Message: fmt.Sprintf("set analog: %v", err),
					Phase:   "input",
				})
			}
			e.lastAnalog[port] = next
		}
	}
	return e.snapshotLocked(nil)
}

func (e *Engine) resetInputLocked() {
	if e.kbDrainCancel != nil {
		e.kbDrainCancel()
		e.kbDrainCancel = nil
	}
	e.kbDrainRunning = false
	e.keyboard.Reset()
	e.lastAnalog = [4][4]int8{}
}

func (e *Engine) serviceKeyboardLocked(ctx context.Context) (bool, error) {
	now := e.cfg.Now()
	nowMs := uint64(now.UnixMilli())
	deadline := now.Add(250 * time.Millisecond)
	if e.cfg.ServiceKeyboard != nil {
		if err := e.cfg.ServiceKeyboard(ctx, &e.keyboard, nowMs, deadline); err != nil {
			return false, err
		}
		return true, nil
	}
	if drv, ok := e.shell.(*mistershell.Driver); ok {
		if err := e.keyboard.Service(ctx, drv, nowMs, deadline); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (e *Engine) startKeyboardDrainLocked(gen uint64) {
	if e.kbDrainRunning || !e.keyboard.Pending() {
		return
	}
	drainCtx, cancel := context.WithCancel(context.Background())
	e.kbDrainCancel = cancel
	e.kbDrainRunning = true
	go func() {
		clearLocked := func() {
			if e.generation == gen {
				e.kbDrainRunning = false
				if e.kbDrainCancel != nil {
					e.kbDrainCancel()
					e.kbDrainCancel = nil
				}
			}
		}
		timer := time.NewTimer(5 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-drainCtx.Done():
				e.mu.Lock()
				clearLocked()
				e.mu.Unlock()
				return
			case <-timer.C:
			}
			e.mu.Lock()
			if e.generation != gen || e.state != "running_development" || e.shell == nil || !e.keyboard.Pending() {
				clearLocked()
				e.mu.Unlock()
				return
			}
			_, err := e.serviceKeyboardLocked(drainCtx)
			pending := e.keyboard.Pending()
			if err != nil || !pending {
				clearLocked()
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
			timer.Reset(5 * time.Millisecond)
		}
	}()
}

// SetKeyboardHID applies a 9-row HID matrix (operation "set_keyboard_hid")
// via mistershell.Keyboard PS/2 pacing and drains remaining edges in the
// background if the estimated 31-byte FIFO saturates.
func (e *Engine) SetKeyboardHID(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != "running_development" || e.shell == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: "no active MiSTer shell session",
			Phase:   "input",
		})
	}
	if req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "stale_revision",
			Message: "generation mismatch",
			Phase:   "input",
		})
	}
	if e.frames.focus == "launcher" && e.arcadeDisplay != nil {
		return e.snapshotLocked(nil)
	}
	e.keyboard.SetDesired(req.Rows)
	handled, err := e.serviceKeyboardLocked(ctx)
	if !handled {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "unsupported_interface",
			Message: "keyboard service requires *mistershell.Driver",
			Phase:   "input",
		})
	}
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "io_failed",
			Message: fmt.Sprintf("set keyboard hid: %v", err),
			Phase:   "input",
		})
	}
	if e.keyboard.Pending() {
		e.startKeyboardDrainLocked(e.generation)
	}
	return e.snapshotLocked(nil)
}

// SetOSD toggles the core's on-screen display flag via mistershell.SetOsd.
func (e *Engine) SetOSD(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != "running_development" || e.shell == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: "no active MiSTer shell session",
			Phase:   "input",
		})
	}
	if req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "stale_revision",
			Message: "generation mismatch",
			Phase:   "input",
		})
	}
	if e.arcadeDisplay != nil && e.idleDisplay == nil {
		e.frames.visible = req.Open
		if !req.Open {
			e.frames.visible = false
			e.frames.focus = "machine"
			if err := e.arcadeDisplay.Submit(ctx, nil); err != nil {
				return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"})
			}
		}
		return e.snapshotLocked(nil)
	}
	if err := e.shell.SetOsd(ctx, req.Open); err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "io_failed",
			Message: fmt.Sprintf("set osd: %v", err),
			Phase:   "input",
		})
	}
	return e.snapshotLocked(nil)
}

// ReadUart drains up to maxBytes from the active MiSTer shell UART FIFO, if any.
func (e *Engine) ReadUart(maxBytes int) ([]byte, bool, error) {
	e.mu.Lock()
	shell := e.shell
	e.mu.Unlock()
	if shell == nil {
		return nil, false, nil
	}
	return shell.ReadUart(maxBytes)
}

// Close releases any held FPGA lease without tearing down an active overlay.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.idleDisplay != nil {
		return e.releaseMenuLocked()
	}
	if err := e.closeDisplayLocked(); err != nil {
		return err
	}
	return e.cfg.FPGA.ReleaseLease()
}

func (e *Engine) closeDisplayLocked() error {
	if e.arcadeDisplay == nil {
		return nil
	}
	e.frames.close()
	err := e.arcadeDisplay.Close()
	e.arcadeDisplay = nil
	e.idleDisplay = nil
	return err
}

// All declared slots must share the negotiated stream (Protocol 2).
func shellStream(desc corepackage.Descriptor) *protocol.MediaStreamCapability {
	slots := protocol.DeclaredCoreMediaCapabilities(desc)
	if len(slots) == 0 {
		return nil
	}
	for _, slot := range slots {
		if slot.Interface != protocol.MediaStreamInterface() {
			return nil
		}
	}
	return &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(), MinBytes: 1, MaxBytes: uint32(min(mediaSizeLimit(desc.Core.ID), protocol.MaxMediaStreamBytes+protocol.MaxMisterBootOverheadBytes)), ChunkBytes: 512}
}
