// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/adv7513"
	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/mdns"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/rtc"
	"github.com/fes-system/fes/platform/embedded/fesos/wdt"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targethttp"
)

// programTarget observes the single local launcher. Its immutable owner came
// from cold admission before MENU or SD started. A package cannot supply it.
type programTarget struct {
	service *ProgramService
	owner   uint64
	bootID  string
}

var (
	_ agentapi.CoreDataInspector           = programTarget{}
	_ agentapi.GameCoreDataInspector       = programTarget{}
	_ agentapi.MediaRecordReadController   = programTarget{}
	_ agentapi.DiskImageProbeController    = programTarget{}
	_ agentapi.DiscImageProbeController    = programTarget{}
	_ agentapi.DevelopmentMediaController  = controllableProgramTarget{}
	_ agentapi.CoreSettingsController      = controllableProgramTarget{}
	_ agentapi.MachineCoreController       = controllableProgramTarget{}
	_ agentapi.DiskImageStageController    = controllableProgramTarget{}
	_ agentapi.DiscImageStageController    = controllableProgramTarget{}
	_ agentapi.LibraryMediaController      = controllableProgramTarget{}
	_ agentapi.MediaRecordDiscardController = controllableProgramTarget{}
	_ agentapi.ZX81TapeController           = controllableProgramTarget{}
	_ agentapi.SessionDisplayController     = controllableProgramTarget{}
)

// TargetServiceOptions configures optional platform handlers attached to NewTargetServiceWithOptions.
type TargetServiceOptions struct {
	Packages           targethttp.PackageStore
	BootSwitch         agentapi.BootSwitcher
	OnBootSwitchReboot func()
	StorageExpander    agentapi.StorageExpander
	ConsoleLog         agentapi.ConsoleLogReader
	OnDevReboot        func()
	HDMI               *adv7513.HDMIController
	Storage            *block.Metrics
	Watchdog           *wdt.Supervisor
	Clock              *rtc.Clock
	SNTP               *network.SNTPSyncer
	GIC                *gic.Controller
	Input              agentapi.InputDiagnosticsProvider
	RemoteInput        agentapi.RemoteInputController
	DevInput           agentapi.DevelopmentInputController
	HdmiPrShell         agentapi.HdmiPrShellController
	HdmiPrShellStore    agentapi.HdmiPrShellStore
	KitLeaseManager     *agentapi.KitLeaseManager
	FlightDiag          *agentapi.FlightRecorder
	FlightSnapshotStore agentapi.FlightSnapshotStore
	ContentCache        *agentapi.ContentCache
	MeshContent         *agentapi.MeshContentStore
	MenuFrameCapture    agentapi.MenuFrameCapturer
	OnKitReboot         func()
	ContentPage         func() (port int, pin string)
}

// NewTargetService publishes the running native launcher on its controlled
// Ethernet interface. The SD record supplies its host-paired identity only.
func (s *ProgramService) NewTargetService(endpoint agentapi.Endpoint, config agentapi.Provisioning, bootOwner uint64, bootID string, onError func(error)) (*agentapi.Service, error) {
	return s.NewTargetServiceWithOptions(endpoint, config, bootOwner, bootID, TargetServiceOptions{}, onError)
}

// NewTargetServiceWithOptions publishes the running native launcher with optional
// platform handlers (such as dual-boot OS switching).
func (s *ProgramService) NewTargetServiceWithOptions(endpoint agentapi.Endpoint, config agentapi.Provisioning, bootOwner uint64, bootID string, opts TargetServiceOptions, onError func(error)) (*agentapi.Service, error) {
	if s == nil || s.state == nil || bootOwner == 0 || !mdns.ValidID(bootID) {
		return nil, ErrProgramSession
	}
	s.state.operation.Lock()
	defer s.state.operation.Unlock()
	view := s.Status()
	if s.state.network == nil || view.Owner != bootOwner || view.State != ProgramReady || view.Generation != 0 {
		return nil, ErrProgramSession
	}
	target := programTarget{s, bootOwner, bootID}
	return agentapi.NewService(agentapi.ServiceConfig{
		Endpoint: endpoint, Port: config.Port, TargetID: config.TargetID, Token: config.Token,
		Controller: target, Packages: opts.Packages, KitLease: programKitLease{target}, ReadOnly: true,
		BootSwitch: opts.BootSwitch, OnBootSwitchReboot: opts.OnBootSwitchReboot,
		StorageExpander: opts.StorageExpander,
		ConsoleLog:      opts.ConsoleLog,
		Capabilities:    target,
		Development:     controllableProgramTarget{programTarget: target},
		DisplayFrame:    programDisplayFrame{service: s, menuCapture: opts.MenuFrameCapture},
		AudioStream:     programAudioStream{service: s},
		HdmiPrShell:     opts.HdmiPrShell,
		HdmiPrShellStore: opts.HdmiPrShellStore,
		FlightDiag:      opts.FlightDiag,
		ContentCache:    opts.ContentCache,
		MeshContent:     opts.MeshContent,
		ContentPage:     opts.ContentPage,
		HDMI:            opts.HDMI,
		Storage:         opts.Storage,
		Watchdog:        opts.Watchdog,
		Clock:           opts.Clock,
		SNTP:            opts.SNTP,
		GIC:             opts.GIC,
		Input:           opts.Input,
		RemoteInput:     opts.RemoteInput,
		AdvertiseMDNS:   true, OnError: onError,
	})
}

// A running core with an explicitly selected scoped MAC receipt needs a fresh
// protected observation for each remote read. Briefly retry TryLock before
// reporting busy so normal core poll/control ticks do not drop status reads.
func (t programTarget) observe() (ProgramServiceStatus, bool) {
	view := t.service.Status()
	p := t.service.state
	if p.menu == nil || (p.menu.c64MACReceipt == nil && p.menu.standardMACReceipt == nil) || view.State != ProgramRunning {
		return view, true
	}
	locked := false
	for attempt := 0; attempt < 20; attempt++ {
		if p.operation.TryLock() {
			locked = true
			break
		}
		if cur := t.service.Status(); cur.State != ProgramRunning {
			return cur, true
		}
		time.Sleep(time.Millisecond)
	}
	if !locked {
		return view, false
	}
	defer p.operation.Unlock()
	view = t.service.Status()
	if view.State != ProgramRunning {
		return view, true
	}
	if _, ok := p.menu.scopedMACReceipt(view.Identity); !ok || view.Owner != t.owner || p.computer == nil || p.closed {
		return view, false
	}
	active, retired := p.computer.port.scopedState()
	if !active || retired {
		return view, false
	}
	if err := p.computer.port.observeRunningC64(); err != nil {
		p.networkFailure(err)
		return t.service.Status(), false
	}
	return view, true
}

func (t programTarget) Health(version string) protocol.Health {
	// Anonymous health is a local readiness read. Protected status and lease
	// observations perform the full fresh, role-bound hardware check.
	v := t.service.Status()
	return protocol.Health{APIVersion: "v1", AgentVersion: version,
		BootID: t.bootID,
		Ready:  v.Owner == t.owner && (v.State == ProgramReady || v.State == ProgramRunning)}
}

func (t programTarget) Status() protocol.Status {
	v, observed := t.observe()
	if !observed {
		return protocol.Status{State: protocol.StateFailed, LastError: &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native C64 observation unavailable"}}
	}
	if v.Owner != t.owner {
		return protocol.Status{State: protocol.StateFailed, LastError: &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native boot ownership changed"}}
	}
	switch v.State {
	case ProgramReady:
		if cps, ok := t.service.prShellPackageStatus(); ok {
			coreID := cps.CoreID
			return protocol.Status{
				State:              protocol.StateActive,
				ObservedCore:       &coreID,
				CorePackage:        cps,
				InputAgentInstance: InputAgentInstanceID(t.bootID),
			}
		}
		return protocol.Status{State: protocol.StateIdle, InputAgentInstance: InputAgentInstanceID(t.bootID)}
	case ProgramLoading:
		return protocol.Status{State: protocol.StateLaunching, InputAgentInstance: InputAgentInstanceID(t.bootID)}
	case ProgramReturning:
		return protocol.Status{State: protocol.StateStopping, InputAgentInstance: InputAgentInstanceID(t.bootID)}
	case ProgramRunning:
		id := v.Identity
		t.service.state.viewMu.Lock()
		devMode := t.service.state.devMode
		t.service.state.viewMu.Unlock()
		return protocol.Status{
			State:              protocol.StateActive,
			Development:        devMode,
			ObservedCore:       &id.CoreID,
			CorePackage:        buildCorePackageStatus(t.service, v),
			InputAgentInstance: InputAgentInstanceID(t.bootID),
		}
	default:
		return protocol.Status{State: protocol.StateFailed, LastError: &protocol.APIError{Code: protocol.CodeUnavailable, Message: string(v.State)}}
	}
}

// Stop never grants network callers control of the locally held session.
func (t programTarget) Stop(context.Context) (protocol.Status, *protocol.APIError) {
	return t.Status(), &protocol.APIError{Code: protocol.CodeKitLeaseDenied, Message: "native launcher owns this session"}
}

// NewControllableTargetService publishes the running native launcher with remote
// launch/stop control enabled over ProgramBackend (ReadOnly: false).
func (b *ProgramBackend) NewControllableTargetService(endpoint agentapi.Endpoint, config agentapi.Provisioning, bootOwner uint64, bootID string, onError func(error)) (*agentapi.Service, error) {
	return b.NewControllableTargetServiceWithOptions(endpoint, config, bootOwner, bootID, TargetServiceOptions{}, onError)
}

// NewControllableTargetServiceWithOptions publishes the running native launcher with remote
// launch/stop control enabled over ProgramBackend (ReadOnly: false) plus optional platform handlers.
func (b *ProgramBackend) NewControllableTargetServiceWithOptions(endpoint agentapi.Endpoint, config agentapi.Provisioning, bootOwner uint64, bootID string, opts TargetServiceOptions, onError func(error)) (*agentapi.Service, error) {
	if b == nil || b.service == nil || b.service.state == nil || bootOwner == 0 || !mdns.ValidID(bootID) {
		return nil, ErrProgramSession
	}
	b.operation.Lock()
	defer b.operation.Unlock()
	view := b.service.Status()
	if b.service.state.network == nil || view.Owner != bootOwner || view.State != ProgramReady || view.Generation != 0 {
		return nil, ErrProgramSession
	}
	target := controllableProgramTarget{
		programTarget: programTarget{b.service, bootOwner, bootID},
		backend:       b,
	}
	flightDiag := opts.FlightDiag
	if flightDiag == nil {
		flightDiag = agentapi.NewFlightRecorder(agentapi.FlightRecorderConfig{
			ConsoleLog: opts.ConsoleLog,
			Store:      opts.FlightSnapshotStore,
		})
	}
	leaseMgr := opts.KitLeaseManager
	if leaseMgr == nil {
		leaseMgr = agentapi.NewKitLeaseManager(agentapi.KitLeaseManagerConfig{
			BootID: bootID,
			Base:   controllableKitLease{target: target.programTarget, backend: b},
			Events: flightDiag,
			Cleanup: func(ctx context.Context) error {
				st := target.Status()
				if st.State == protocol.StateIdle {
					return nil
				}
				_, apiErr := target.Stop(ctx)
				if apiErr != nil {
					return fmt.Errorf("%s: %s", apiErr.Code, apiErr.Message)
				}
				return nil
			},
		})
	}
	return agentapi.NewService(agentapi.ServiceConfig{
		Endpoint:           endpoint,
		Port:               config.Port,
		TargetID:           config.TargetID,
		Token:              config.Token,
		Controller:         target,
		Packages:           opts.Packages,
		Launcher:           target,
		KitLease:           controllableKitLease{target: target.programTarget, backend: b},
		KitLeaseManager:    leaseMgr,
		FlightDiag:         flightDiag,
		ContentCache:       opts.ContentCache,
		MeshContent:        opts.MeshContent,
		OnKitReboot:        opts.OnKitReboot,
		ReadOnly:           false,
		BootSwitch:         opts.BootSwitch,
		OnBootSwitchReboot: opts.OnBootSwitchReboot,
		StorageExpander:    opts.StorageExpander,
		ConsoleLog:         opts.ConsoleLog,
		Capabilities:       target,
		Development:        target,
		DisplayFrame:       programDisplayFrame{service: b.service, menuCapture: opts.MenuFrameCapture},
		AudioStream:        programAudioStream{service: b.service},
		OnDevReboot:        opts.OnDevReboot,
		HdmiPrShell:        opts.HdmiPrShell,
		HdmiPrShellStore:   opts.HdmiPrShellStore,
		ContentPage:        opts.ContentPage,
		HDMI:               opts.HDMI,
		Storage:            opts.Storage,
		Watchdog:           opts.Watchdog,
		Clock:              opts.Clock,
		SNTP:               opts.SNTP,
		GIC:                opts.GIC,
		Input:              opts.Input,
		RemoteInput:        opts.RemoteInput,
		DevInput:           opts.DevInput,
		AdvertiseMDNS:      true,
		OnError:            onError,
	})
}

type pendingMenuLaunch struct {
	cancel    context.CancelFunc
	settled   chan struct{}
	cancelled bool
	started   bool
}

type controllableProgramTarget struct {
	programTarget
	backend *ProgramBackend
}

func (t controllableProgramTarget) Status() protocol.Status {
	st := t.programTarget.Status()
	if st.State == protocol.StateIdle && t.backend.hasPendingLaunch() {
		return protocol.Status{State: protocol.StateLaunching}
	}
	return st
}

func (t controllableProgramTarget) Launch(ctx context.Context, req targethttp.LaunchRequest) (protocol.Status, *protocol.APIError) {
	var gameID string
	t.backend.viewMu.RLock()
	for _, entry := range t.backend.entries {
		if req.GameID != "" && entry.ID != req.GameID {
			continue
		}
		if req.PackageID != "" && entry.Request.PackageID != req.PackageID {
			continue
		}
		if req.GameID != "" || req.PackageID != "" || (req.CoreID != "" && entry.ID == req.CoreID) {
			gameID = entry.ID
			break
		}
	}
	t.backend.viewMu.RUnlock()
	if gameID == "" {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: "requested game or core package is not in native catalog"}
	}
	body, _ := json.Marshal(map[string]string{"game_id": gameID})
	if t.backend.service.state.menu != nil && t.backend.service.state.menu.networkInMenuOnly {
		t.backend.pendingMu.Lock()
		if t.backend.pendingLaunch != nil {
			t.backend.pendingMu.Unlock()
			return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "launch already pending"}
		}
		if view := t.backend.service.Status(); view.State != ProgramReady {
			t.backend.pendingMu.Unlock()
			return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("launch unavailable in state %s", view.State)}
		}
		launchCtx, cancel := context.WithCancel(context.Background())
		pl := &pendingMenuLaunch{cancel: cancel, settled: make(chan struct{})}
		t.backend.pendingLaunch = pl
		t.backend.pendingMu.Unlock()
		go func() {
			defer func() {
				cancel()
				t.backend.pendingMu.Lock()
				if t.backend.pendingLaunch == pl {
					t.backend.pendingLaunch = nil
				}
				t.backend.pendingMu.Unlock()
				close(pl.settled)
			}()
			timer := time.NewTimer(250 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-launchCtx.Done():
				return
			case <-timer.C:
			}
			t.backend.pendingMu.Lock()
			cancelled := pl.cancelled || launchCtx.Err() != nil
			if !cancelled {
				pl.started = true
			}
			t.backend.pendingMu.Unlock()
			if cancelled {
				return
			}
			reqCtx, reqCancel := context.WithTimeout(context.Background(), 100*time.Second)
			defer reqCancel()
			httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://native.invalid/api/v1/session/launch", bytes.NewReader(body))
			if err != nil {
				return
			}
			resp, err := t.backend.RoundTrip(httpReq)
			if resp != nil && resp.Body != nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		return protocol.Status{State: protocol.StateLaunching}, nil
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/launch", bytes.NewReader(body))
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()}
	}
	resp, err := t.backend.RoundTrip(httpReq)
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if resp.StatusCode != http.StatusOK {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("launch rejected with HTTP %d", resp.StatusCode)}
	}
	return t.Status(), nil
}

func (t controllableProgramTarget) Stop(ctx context.Context) (protocol.Status, *protocol.APIError) {
	if t.backend != nil {
		t.backend.pendingMu.Lock()
		pl := t.backend.pendingLaunch
		if pl != nil && !pl.started {
			pl.cancelled = true
			pl.cancel()
		}
		t.backend.pendingMu.Unlock()
		if pl != nil {
			select {
			case <-pl.settled:
			case <-ctx.Done():
				return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: ctx.Err().Error()}
			}
		}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://native.invalid/api/v1/session/stop", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()}
	}
	resp, err := t.backend.RoundTrip(httpReq)
	if err != nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	if resp != nil && resp.Body != nil {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			var env protocol.ErrorEnvelope
			if json.Unmarshal(body, &env) == nil && env.Error.Code == protocol.CodeSaveFailed {
				return t.Status(), &protocol.APIError{Code: protocol.CodeSaveFailed, Message: env.Error.Message, Phase: "save"}
			}
			return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("stop rejected with HTTP %d (%s)", resp.StatusCode, bytes.TrimSpace(body))}
		}
	}
	if resp.StatusCode != http.StatusOK {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("stop rejected with HTTP %d", resp.StatusCode)}
	}
	return t.Status(), nil
}

type controllableKitLease struct {
	target  programTarget
	backend *ProgramBackend
}

func (l controllableKitLease) Status() kitlease.Status {
	v, observed := l.target.observe()
	result := kitlease.Status{State: "blocked", TargetReachable: true}
	if !observed {
		result.Reason = "native observation unavailable"
		return result
	}
	if v.Owner != l.target.owner {
		result.Reason = "native boot ownership changed"
		return result
	}
	result.Generation = fmt.Sprintf("%s-%016x-%d", l.target.bootID, v.Owner, v.Generation)
	switch v.State {
	case ProgramReady:
		if l.backend.hasPendingLaunch() {
			result.State = "held"
			result.Owner = "fogcast-agent"
			result.Purpose = "remote-session"
			result.TargetReady = false
		} else {
			result.State = "free"
			result.TargetReady = true
		}
	case ProgramRunning, ProgramLoading, ProgramReturning:
		result.State = "held"
		result.Owner = "fogcast-agent"
		result.Purpose = "remote-session"
		result.TargetReady = v.State == ProgramRunning
	case ProgramRebootRequired:
		result.State = "recovery-required"
		result.Reason = string(v.State)
	default:
		result.Reason = string(v.State)
	}
	return result
}

type programKitLease struct{ target programTarget }

func (l programKitLease) Status() kitlease.Status {
	v, observed := l.target.observe()
	result := kitlease.Status{State: "blocked", TargetReachable: true}
	if !observed {
		result.Reason = "native C64 observation unavailable"
		return result
	}
	if v.Owner != l.target.owner {
		result.Reason = "native boot ownership changed"
		return result
	}
	result.Generation = fmt.Sprintf("%s-%016x-%d", l.target.bootID, v.Owner, v.Generation)
	// The local launcher retains lifecycle authority even when MENU is idle.
	// Held in ProgramServiceStatus describes the emulated CPU's reset state.
	switch v.State {
	case ProgramReady, ProgramRunning, ProgramLoading, ProgramReturning:
		result.State = "held"
		result.Owner = "native-tenfoot"
		result.Purpose = "local-launcher"
		result.TargetReady = v.State == ProgramReady || v.State == ProgramRunning
	case ProgramRebootRequired:
		result.State = "recovery-required"
		result.Reason = string(v.State)
	default:
		result.Reason = string(v.State)
	}
	return result
}
