// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	stdimage "image"
	"strings"
	"sync"

	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *ProgramService) SetHdmiPrShell(
	store *prshell.Store,
	session *prshell.Session,
	presentFrame func(context.Context, *stdimage.RGBA) error,
) error {
	if s == nil || s.state == nil || store == nil || session == nil || presentFrame == nil {
		return ErrProgramSession
	}
	p := s.state
	p.operation.Lock()
	defer p.operation.Unlock()
	if p.prShellActive {
		return ErrProgramBusy
	}
	p.viewMu.Lock()
	p.prShellStore = store
	p.prShellSession = session
	p.prShellPresentFrame = presentFrame
	p.viewMu.Unlock()
	return nil
}

// PRShellStaticCallbacks returns the serialized static PR shell loader and
// release callbacks for de25nano.NewPRShellSession.
func (s *ProgramService) PRShellStaticCallbacks() (
	programStatic func(context.Context, []byte, [4]uint32) (uint64, uint64, error),
	releaseStatic func(context.Context) error,
) {
	return func(ctx context.Context, shell []byte, buildWords [4]uint32) (uint64, uint64, error) {
			if s == nil || s.state == nil {
				return 0, 0, ErrProgramSession
			}
			return s.state.programPRShellStatic(ctx, shell, buildWords)
		}, func(ctx context.Context) error {
			if s == nil || s.state == nil {
				return ErrProgramSession
			}
			return s.state.releasePRShellStatic(ctx)
		}
}

// ActiveHdmiPrShellPackageID implements agentapi.HdmiPrShellController.
func (s *ProgramService) ActiveHdmiPrShellPackageID() string {
	if s == nil || s.state == nil {
		return ""
	}
	s.state.viewMu.Lock()
	defer s.state.viewMu.Unlock()
	if !s.state.prShellActive {
		return ""
	}
	return s.state.prShellPackageID
}

// HdmiPrShell implements agentapi.HdmiPrShellController.
func (s *ProgramService) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	var empty protocol.HdmiPrShellStatus
	if s == nil || s.state == nil || ctx == nil {
		return empty, &protocol.APIError{Code: protocol.CodeUnavailable, Message: "program service unavailable"}
	}
	if req.Action == "" {
		req.Action = "status"
	}
	if !req.Valid() {
		return empty, protocol.HdmiPrShellRequestError()
	}

	p := s.state
	p.viewMu.Lock()
	session := p.prShellSession
	store := p.prShellStore
	activePkg := p.prShellPackageID
	p.viewMu.Unlock()

	if session == nil {
		if req.Action == "status" {
			return protocol.HdmiPrShellStatus{Supported: false}, nil
		}
		return empty, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "persistent HDMI+PR shell is not enabled on this build"}
	}

	if req.Action == "status" {
		st := session.Status()
		st.Supported = true
		if st.PackageID == "" && activePkg != "" {
			st.PackageID = activePkg
		}
		return st, nil
	}

	p, view, err := s.begin(ctx)
	if err != nil {
		if errors.Is(err, ErrProgramBusy) {
			return session.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "another native session is active"}
		}
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	defer p.operation.Unlock()
	p.prShellBusy.Store(true)
	defer p.prShellBusy.Store(false)

	switch req.Action {
	case "start":
		return p.hdmiPrShellStartLocked(ctx, s, view, store, session, req)
	case "switch":
		return p.hdmiPrShellSwitchLocked(ctx, session, req)
	case "stop_to_idle":
		return p.hdmiPrShellStopToIdleLocked(ctx, session)
	case "shutdown":
		return p.hdmiPrShellShutdownLocked(ctx, s, session)
	default:
		return empty, protocol.HdmiPrShellRequestError()
	}
}

func (p *programService) hdmiPrShellStartLocked(
	ctx context.Context,
	s *ProgramService,
	view ProgramServiceStatus,
	store *prshell.Store,
	session *prshell.Session,
	req protocol.HdmiPrShellRequest,
) (_ protocol.HdmiPrShellStatus, apiErr *protocol.APIError) {
	if view.State != ProgramReady || p.prShellActive {
		return session.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "another native session is active"}
	}
	if store == nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeHdmiPrShellStoreUnavailable, Message: "persistent HDMI+PR shell store is unavailable"}
	}
	if p.menu == nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "persistent HDMI+PR shell requires native MENU lifecycle"}
	}

	resolveBundle := func() (*prshell.Bundle, error) {
		switch {
		case req.BundlePath != "":
			return store.ResolvePath(ctx, req.BundlePath)
		case req.PackageID != "":
			return store.Resolve(ctx, req.PackageID)
		default:
			return store.Selected(ctx)
		}
	}

	shared := p.store != nil && p.store.Shared()
	fmt.Printf("FES_NATIVE_PR_SHELL_START step=enter pkg=%s path=%s shared=%t\n", req.PackageID, req.BundlePath, shared)
	var releaseStorage func()
	if shared {
		releaseStorage = sync.OnceFunc(p.lockSharedStorage())
		defer releaseStorage()
	}

	if shared || p.store == nil {
		preInfo, preErr := store.Precheck(ctx, req.PackageID, req.BundlePath)
		if preErr != nil {
			fmt.Printf("FES_NATIVE_PR_SHELL_START_ERR step=precheck err=%v\n", preErr)
			return session.Status(), prShellBundleAPIError(preErr)
		}
		fmt.Printf("FES_NATIVE_PR_SHELL_START step=precheck_done pkg=%s\n", preInfo.PackageID)
	}

	if err := p.pauseNetwork(ctx); err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_START_ERR step=pause_network err=%v\n", err)
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	fmt.Println("FES_NATIVE_PR_SHELL_START step=network_paused")
	var opErr error
	defer func() {
		if releaseStorage != nil {
			releaseStorage()
		}
		p.finishNetwork(&opErr)
		if apiErr == nil && opErr != nil {
			st := session.Status()
			st.Supported = true
			apiErr = &protocol.APIError{Code: protocol.CodeUnavailable, Message: opErr.Error()}
		}
	}()

	view.State, view.Error = ProgramLoading, ""
	p.publish(view)
	if err := p.closeMenu(true); err != nil {
		opErr = p.fail(err)
		fmt.Printf("FES_NATIVE_PR_SHELL_START_ERR step=close_menu err=%v\n", err)
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: opErr.Error()}
	}
	fmt.Println("FES_NATIVE_PR_SHELL_START step=menu_closed")

	bundle, err := resolveBundle()
	if err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_START_ERR step=resolve_post_menu err=%v\n", err)
		if restoreErr := p.restoreMenu(); restoreErr != nil {
			opErr = p.fail(errors.Join(err, restoreErr))
			return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: opErr.Error()}
		}
		p.viewMu.Lock()
		p.view.State = ProgramReady
		p.view.Error = err.Error()
		p.viewMu.Unlock()
		return session.Status(), prShellBundleAPIError(err)
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_START step=resolve_done pkg=%s\n", bundle.PackageID)

	p.prShellLoadingPkgID = bundle.PackageID
	p.prShellLoadingBuildID = bundle.ControlBuildID
	p.prShellLoadingCoherent = bundle.HasCoherentArena
	defer func() {
		p.prShellLoadingPkgID = ""
		p.prShellLoadingBuildID = ""
		p.prShellLoadingCoherent = false
	}()

	if err := session.Start(ctx, bundle); err != nil {
		opErr = p.fail(err)
		fmt.Printf("FES_NATIVE_PR_SHELL_START_ERR step=session_start err=%v\n", err)
		return session.Status(), prShellSessionAPIError(err)
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_START step=done pkg=%s\n", bundle.PackageID)

	p.viewMu.Lock()
	p.prShellActive = true
	p.prShellRunning = false
	p.prShellAtaState = programMediaUnitState{}
	p.prShellDesc = corepackage.Descriptor{}
	p.prShellCaps = 0
	p.prShellGen++
	p.prShellPackageID = bundle.PackageID
	p.view.State = ProgramReady
	p.view.Generation++
	p.view.Error = ""
	p.viewMu.Unlock()

	st := session.Status()
	st.Supported = true
	if st.PackageID == "" {
		st.PackageID = bundle.PackageID
	}
	return st, nil
}

func (p *programService) hdmiPrShellSwitchLocked(
	ctx context.Context,
	session *prshell.Session,
	req protocol.HdmiPrShellRequest,
) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	if !p.prShellActive {
		return session.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "persistent HDMI+PR shell is not active"}
	}
	requiresWindow := req.RequiresHpsWindow
	if strings.EqualFold(req.Persona, "486sx") || strings.EqualFold(req.Persona, "fes.pc386") ||
		strings.EqualFold(req.Persona, "atari_st") || strings.EqualFold(req.Persona, "fes.atari-st") {
		requiresWindow = true
	}
	var firmware []byte
	if req.FirmwarePath != "" {
		if p.prShellStore == nil {
			return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "firmware store unavailable"}
		}
		var unlock func()
		if p.store != nil && p.store.Shared() {
			unlock = p.lockSharedStorage()
		}
		var err error
		firmware, err = p.prShellStore.ReadFirmware(ctx, req.FirmwarePath)
		if unlock != nil {
			unlock()
		}
		if err != nil {
			return session.Status(), prShellSessionAPIError(err)
		}
	}
	ata, err := p.preparePRShellAta(ctx, req)
	if err != nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "admission"}
	}
	var media prshell.PersonaMedia
	if ata != nil {
		media = ata
		defer func() {
			if !ata.owned {
				_ = ata.Stop(context.Background())
			}
		}()
	}
	p.viewMu.Lock()
	prevRunning := p.prShellRunning
	p.viewMu.Unlock()
	prevCfg, prevCpuHdmi := p.activeCpuHdmiConfig()
	if stopErr := p.stopCpuHdmi(ctx); stopErr != nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: stopErr.Error(), Phase: "display"}
	}
	st, err := session.SwitchPersonaWithMedia(ctx, req.Persona, requiresWindow, firmware, media)
	st.Supported = true
	desc, hasDesc := session.ActiveDescriptor()
	_, caps32, capsOK := session.ActiveCaps()
	nowRunning := st.Active && !st.Poisoned && st.CoreRunning && hasDesc && capsOK
	p.viewMu.Lock()
	if st.PackageID == "" {
		st.PackageID = p.prShellPackageID
	}
	pkgID := p.prShellPackageID
	changed := err == nil || p.prShellRunning != nowRunning || (nowRunning && (p.prShellDesc.Build.ID != desc.Build.ID || p.prShellCaps != caps32))
	if nowRunning {
		p.prShellRunning = true
		p.prShellDesc = desc
		p.prShellCaps = caps32
		if err == nil {
			p.prShellAtaState = programMediaUnitState{}
			if ata != nil {
				p.prShellAtaState = programMediaUnitState{mounted: true, persistent: true,
					format: packagestore.AtaDiskFormat, gameID: req.GameID, bytes: int(ata.disk.Size),
					sha256: ata.disk.SHA256, baseSHA256: ata.disk.SHA256, revision: protocol.MediaRecordAbsent}
			}
		}
	} else {
		p.prShellRunning = false
		p.prShellAtaState = programMediaUnitState{}
		p.prShellDesc = corepackage.Descriptor{}
		p.prShellCaps = 0
	}
	if changed {
		p.prShellGen++
	}
	gen := p.prShellGen
	p.viewMu.Unlock()
	// A refused switch leaves the previous generation and its input focus
	// intact. Tenfoot will present the next frame to the restored worker.
	if changed {
		p.resetSessionDisplayState()
	}
	if err != nil {
		if nowRunning && !changed && prevRunning && prevCpuHdmi {
			_ = p.startPRShellCpuHdmiLocked(ctx, prevCfg)
		}
		return st, prShellSessionAPIError(err)
	}
	if nowRunning {
		if cps := buildPRShellCorePackageStatus(desc, pkgID, gen); protocol.CpuHdmiCapable(cps) {
			if startErr := p.startPRShellCpuHdmiLocked(ctx, cpuhdmi.DefaultConfig()); startErr != nil {
				fmt.Printf("FES_NATIVE_PR_SHELL_CPU_HDMI_ERR persona=%s err=%v\n", req.Persona, startErr)
				return st, &protocol.APIError{Code: protocol.CodeUnavailable, Message: startErr.Error(), Phase: "display"}
			}
		}
	}
	return st, nil
}

func (p *programService) hdmiPrShellStopToIdleLocked(ctx context.Context, session *prshell.Session) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	if !p.prShellActive {
		return session.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "persistent HDMI+PR shell is not active"}
	}
	prevCfg, prevCpuHdmi := p.activeCpuHdmiConfig()
	if stopErr := p.stopCpuHdmi(ctx); stopErr != nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: stopErr.Error(), Phase: "display"}
	}
	st, err := session.StopToIdle(ctx)
	st.Supported = true
	desc, hasDesc := session.ActiveDescriptor()
	_, caps32, capsOK := session.ActiveCaps()
	nowRunning := st.Active && !st.Poisoned && st.CoreRunning && hasDesc && capsOK
	p.viewMu.Lock()
	if st.PackageID == "" {
		st.PackageID = p.prShellPackageID
	}
	changed := err == nil || p.prShellRunning != nowRunning || (nowRunning && (p.prShellDesc.Build.ID != desc.Build.ID || p.prShellCaps != caps32))
	if nowRunning {
		p.prShellRunning = true
		p.prShellDesc = desc
		p.prShellCaps = caps32
	} else {
		p.prShellRunning = false
		p.prShellAtaState = programMediaUnitState{}
		p.prShellDesc = corepackage.Descriptor{}
		p.prShellCaps = 0
	}
	if changed {
		p.prShellGen++
	}
	p.viewMu.Unlock()
	if changed {
		p.resetSessionDisplayState()
	}
	if err != nil {
		if nowRunning && !changed && prevCpuHdmi {
			_ = p.startPRShellCpuHdmiLocked(ctx, prevCfg)
		}
		return st, prShellSessionAPIError(err)
	}
	return st, nil
}

func (p *programService) hdmiPrShellShutdownLocked(ctx context.Context, s *ProgramService, session *prshell.Session) (_ protocol.HdmiPrShellStatus, apiErr *protocol.APIError) {
	if !p.prShellActive {
		return session.Status(), &protocol.APIError{Code: protocol.CodeBusy, Message: "persistent HDMI+PR shell is not active"}
	}
	if stopErr := p.stopCpuHdmi(ctx); stopErr != nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: stopErr.Error(), Phase: "display"}
	}
	p.resetSessionDisplayState()
	if err := p.pauseNetwork(ctx); err != nil {
		return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	var opErr error
	defer func() {
		p.finishNetwork(&opErr)
		if apiErr == nil && opErr != nil {
			apiErr = &protocol.APIError{Code: protocol.CodeUnavailable, Message: opErr.Error()}
		}
	}()

	view := s.Status()
	view.State, view.Error = ProgramReturning, ""
	p.publish(view)

	if err := session.Shutdown(ctx); err != nil {
		p.viewMu.Lock()
		p.prShellRunning = false
		p.prShellAtaState = programMediaUnitState{}
		p.prShellDesc = corepackage.Descriptor{}
		p.prShellCaps = 0
		p.prShellGen++
		p.viewMu.Unlock()
		opErr = p.fail(err)
		return session.Status(), prShellSessionAPIError(err)
	}

	p.viewMu.Lock()
	p.prShellActive = false
	p.prShellRunning = false
	p.prShellAtaState = programMediaUnitState{}
	p.prShellDesc = corepackage.Descriptor{}
	p.prShellCaps = 0
	p.prShellGen++
	p.prShellPackageID = ""
	p.viewMu.Unlock()

	if p.menu != nil {
		if err := p.restoreMenu(); err != nil {
			opErr = p.fail(err)
			return session.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: opErr.Error()}
		}
	}

	p.viewMu.Lock()
	p.view.State = ProgramReady
	p.view.Generation++
	p.view.Error = ""
	p.viewMu.Unlock()

	st := session.Status()
	st.Supported = true
	return st, nil
}

func (p *programService) programPRShellStatic(ctx context.Context, shell []byte, buildWords [4]uint32) (uint64, uint64, error) {
	if p == nil || p.loader == nil || p.loader.boot == nil {
		return 0, 0, ErrProgramSession
	}
	if len(shell) == 0 || len(shell) > MaxProgramBytes || len(shell)%4 != 0 {
		return 0, 0, errors.New("native pr-shell: invalid static shell size")
	}
	l := p.loader
	v := l.boot
	if p.menu != nil {
		// Consume the menu return marker so restoreMenu() reconfigures via
		// HPSContextVerifier's verified PR shell return record instead.
		p.menu.returned = nil
	}

	pkgID := p.prShellLoadingPkgID
	if !nonzeroDigest(pkgID) {
		sum := sha256.Sum256(shell)
		pkgID = hex.EncodeToString(sum[:])
	}
	buildID := p.prShellLoadingBuildID
	if buildID == "" {
		buildID = fmt.Sprintf("%08x%08x%08x%08x", buildWords[0], buildWords[1], buildWords[2], buildWords[3])
	}
	sum256 := sha256.Sum256(shell)
	config := l.configuration
	config.PackageID = pkgID
	config.BuildID = buildID
	config.CoreSHA256 = hex.EncodeToString(sum256[:])
	config.CoreSize = len(shell)
	if err := populateProgramConfiguration(&config, shell); err != nil {
		return 0, 0, err
	}
	configRaw, err := canonicalProgramRecord(config)
	if err != nil {
		return 0, 0, err
	}
	controlRaw := append([]byte(nil), configRaw...)
	prog := &selectedProgram{
		role:             programRolePRShell,
		loader:           l,
		configuration:    config,
		configurationRaw: configRaw,
		controlRaw:       controlRaw,
	}

	if p.store != nil {
		if err := p.store.Quiesce(); err != nil {
			return 0, 0, err
		}
		fmt.Println("FES_NATIVE_PR_SHELL_STATIC step=static_quiesced")
	}

	source, err := v.Verify(v.Identity())
	if err != nil {
		return 0, 0, err
	}
	rearm := v.reconfigurationSource(source)
	region, err := v.reserveStoredSource(shell, source, rearm, p.reserve)
	if err != nil {
		return 0, 0, err
	}
	transfer, err := v.newSourceConfigurationTransfer(controlRaw, configRaw, region, source, rearm, prog, shell, &sum256)
	if err != nil {
		return 0, 0, err
	}
	if err := p.configureTransfer(ctx, transfer); err != nil {
		return 0, 0, err
	}
	fmt.Println("FES_NATIVE_PR_SHELL_STATIC step=static_configured")

	cpu, ok := v.cpu.(CPUTransport)
	if !ok {
		return 0, 0, errors.New("native pr-shell: owned CPU transport required")
	}
	bridges := &FirmwareBridges{cpu: cpu}
	opened := source.Bridges
	dataMask := uint32(8)
	if p.prShellLoadingCoherent {
		dataMask = 12
	}
	for _, mask := range []uint32{2, dataMask} {
		next, err := bridges.OpenBridges(BridgeOpenRequest{Before: opened, Mask: mask})
		if err != nil {
			return 0, 0, err
		}
		want := opened
		want.Generation++
		want.ResetMask &^= mask
		want.NeverEnabled = false
		if mask == 8 || mask == 12 {
			want.MastersContained = false
		}
		if next != want {
			return 0, 0, errors.New("native pr-shell: uncertain bridge opening")
		}
		opened = next
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_STATIC step=static_bridges_open owner=%#x gen=%d\n", opened.Owner, opened.Generation)

	v.computerMu.Lock()
	v.prShellGeneration = source.Bridges.Generation
	v.prShellClosed = false
	v.prShellReturn = BridgeSnapshot{}
	v.prShellSDResumed = false
	v.computerMu.Unlock()

	p.prShellBridges = bridges
	p.prShellOpened = opened
	p.prShellOpenedKnown = true
	if p.store != nil && p.store.Shared() {
		if err := p.store.Resume(); err != nil {
			return 0, 0, err
		}
		fmt.Println("FES_NATIVE_PR_SHELL_STATIC step=static_sd_resumed")
	}
	return opened.Owner, opened.Generation, nil
}

func (p *programService) releasePRShellStatic(_ context.Context) error {
	if p == nil || p.loader == nil || p.loader.boot == nil || !p.prShellOpenedKnown || p.prShellBridges == nil {
		return errors.New("native pr-shell: no open static shell bridges")
	}
	v := p.loader.boot
	closure, err := p.prShellBridges.CloseBridges(BridgeCloseRequest{
		Before:                  p.prShellOpened,
		PreserveDataContainment: false,
	})
	p.prShellBridges = nil
	p.prShellOpenedKnown = false
	if err != nil {
		return err
	}
	expected := p.prShellOpened
	expected.Generation++
	expected.ResetMask = expected.Capabilities.Mask
	expected.MastersContained = true
	if closure.After != expected || !closure.ProducersQuiescent || closure.FabricAcknowledged || closure.DataRemainedContained {
		return errors.New("native pr-shell: incomplete static bridge closure")
	}
	after, err := v.Verify(v.Identity())
	if err != nil || after.Bridges != expected || !v.reconfigurationSource(after) {
		return errors.Join(err, errors.New("native pr-shell: static shell closure lost source ownership"))
	}

	v.readerMemoryMu.Lock()
	if v.readerMemoryRegion != nil && len(v.menuExpected) == len(v.readerMemoryRegion.Bytes) {
		copy(v.menuExpected, v.readerMemoryRegion.Bytes)
	}
	v.readerMemoryMu.Unlock()

	v.computerMu.Lock()
	v.prShellClosed = true
	v.prShellReturn = after.Bridges
	v.prShellSDResumed = false
	v.computerMu.Unlock()
	p.rearm = true
	if p.store != nil && !p.store.Shared() {
		if err := v.ResumeStorageAfterPRShellReturn(p.store); err != nil {
			return err
		}
	}
	return nil
}

func (s *ProgramService) shouldPaceFastMenu() bool {
	if s == nil || s.state == nil {
		return false
	}
	p := s.state
	if p.prShellBusy.Load() {
		return false
	}
	p.viewMu.Lock()
	ready := p.view.State == ProgramReady
	prActive := p.prShellActive
	sess := p.prShellSession
	p.viewMu.Unlock()
	if !ready {
		return false
	}
	if prActive {
		if sess == nil {
			return false
		}
		st := sess.Status()
		return st.Active && !st.Poisoned && st.ActivePersonaID == prshell.IdlePersonaID
	}
	return true
}

func (p *programService) presentPRShellMenuFrame(ctx context.Context, frame *stdimage.RGBA) error {
	p.viewMu.Lock()
	sess := p.prShellSession
	present := p.prShellPresentFrame
	p.viewMu.Unlock()
	if sess == nil || present == nil {
		return nil
	}
	st := sess.Status()
	if !st.Active || st.Poisoned || st.ActivePersonaID != prshell.IdlePersonaID {
		return nil
	}
	if frame == nil || frame.Bounds() != stdimage.Rect(0, 0, 1280, 720) || frame.Stride != 5120 || len(frame.Pix) < 5120*720 {
		return errors.New("native pr-shell: complete tightly packed 1280x720 frame required")
	}
	return present(ctx, frame)
}

func (s *ProgramService) prShellCoreStatus() (corepackage.Descriptor, string, uint32, uint64, bool) {
	if s == nil || s.state == nil {
		return corepackage.Descriptor{}, "", 0, 0, false
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if !p.prShellActive || !p.prShellRunning {
		return corepackage.Descriptor{}, "", 0, 0, false
	}
	return p.prShellDesc, p.prShellPackageID, p.prShellCaps, p.prShellGen, true
}

// PRShellBusy reports whether a PR-shell lifecycle transition currently holds the service.
func (s *ProgramService) PRShellBusy() bool {
	return s != nil && s.state != nil && s.state.prShellBusy.Load()
}

// PRShellInputState returns a non-blocking snapshot of the active PR-shell persona
// input state for ProgramMultiInputPlatform and ProgramBackend.
func (s *ProgramService) PRShellInputState() (active bool, generation uint64, abiID string, caps uint32) {
	if s == nil || s.state == nil {
		return false, 0, "", 0
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if !p.prShellActive || !p.prShellRunning {
		return false, 0, "", 0
	}
	return true, p.prShellGen, p.prShellDesc.ABI.ID, p.prShellCaps
}

func (s *ProgramService) withPRShellSession(ctx context.Context, fn func(*prshell.Session) error) error {
	p, _, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	p.viewMu.Lock()
	sess := p.prShellSession
	active := p.prShellActive && p.prShellRunning
	p.viewMu.Unlock()
	if !active || sess == nil {
		return ErrProgramSession
	}
	return fn(sess)
}

// PRShellKeyboard delivers a 9-row USB HID bitmap to the active PR-shell persona.
func (s *ProgramService) PRShellKeyboard(ctx context.Context, rows [9]uint16) error {
	return s.withPRShellSession(ctx, func(sess *prshell.Session) error {
		return sess.Keyboard(ctx, rows)
	})
}

// PRShellServiceKeyboard advances pending fes.keyboard.events on the active PR-shell persona.
func (s *ProgramService) PRShellServiceKeyboard(ctx context.Context) (bool, error) {
	var pending bool
	err := s.withPRShellSession(ctx, func(sess *prshell.Session) error {
		var e error
		pending, e = sess.ServiceKeyboard(ctx)
		return e
	})
	return pending, err
}

// PRShellControllerButtons updates one controller port on the active PR-shell persona.
func (s *ProgramService) PRShellControllerButtons(ctx context.Context, port uint8, mask uint16) error {
	return s.withPRShellSession(ctx, func(sess *prshell.Session) error {
		return sess.ControllerButtons(ctx, port, mask)
	})
}

// PRShellMouseRelative submits one relative mouse update to the active PR-shell persona.
func (s *ProgramService) PRShellMouseRelative(ctx context.Context, dx, dy int8, buttons uint8) error {
	return s.withPRShellSession(ctx, func(sess *prshell.Session) error {
		return sess.MouseRelative(ctx, dx, dy, buttons)
	})
}

// PRShellNeutralizeInput clears keyboard, controller, and mouse inputs on the active PR-shell persona.
func (s *ProgramService) PRShellNeutralizeInput(ctx context.Context) error {
	return s.withPRShellSession(ctx, func(sess *prshell.Session) error {
		return sess.NeutralizeInput(ctx)
	})
}

// Recheck after pausing input, with persona switches now excluded.
func (s *ProgramService) stopPRShellPlay(ctx context.Context, play programPlay) error {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	p.prShellBusy.Store(true)
	defer p.prShellBusy.Store(false)
	p.viewMu.Lock()
	active := p.prShellActive && p.prShellRunning && play == prShellPlay(view.Owner, p.prShellPackageID, p.prShellGen)
	sess := p.prShellSession
	p.viewMu.Unlock()
	if !active || sess == nil {
		return ErrProgramSession
	}
	_, apiErr := p.hdmiPrShellStopToIdleLocked(ctx, sess)
	if apiErr != nil {
		return errors.New(apiErr.Message)
	}
	return nil
}

func prShellBundleAPIError(err error) *protocol.APIError {
	switch {
	case errors.Is(err, prshell.ErrBundleNotFound), errors.Is(err, prshell.ErrNoSelection):
		return &protocol.APIError{Code: protocol.CodeHdmiPrShellNotFound, Message: err.Error()}
	case errors.Is(err, prshell.ErrInvalidBundle), errors.Is(err, prshell.ErrSignatureRequired), errors.Is(err, prshell.ErrInvalidSignature):
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()}
	default:
		return &protocol.APIError{Code: protocol.CodeHdmiPrShellStoreUnavailable, Message: err.Error()}
	}
}

func prShellSessionAPIError(err error) *protocol.APIError {
	switch {
	case errors.Is(err, prshell.ErrInvalidRequest), errors.Is(err, prshell.ErrInvalidBundle):
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error()}
	case errors.Is(err, prshell.ErrBusy):
		return &protocol.APIError{Code: protocol.CodeBusy, Message: err.Error()}
	case errors.Is(err, prshell.ErrPoisoned), errors.Is(err, prshell.ErrCoreMismatch), errors.Is(err, prshell.ErrProgramFailed):
		return &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	default:
		return &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
}
