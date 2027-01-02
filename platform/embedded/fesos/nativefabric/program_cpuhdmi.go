// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	stdimage "image"
	"sync"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/coherentarena"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	ec "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type programCpuHdmi struct {
	mu               sync.Mutex
	worker           *cpuhdmi.Worker
	slotSess         *smp.SlotSession
	mediaStopCh      chan struct{}
	mediaDoneCh      chan struct{}
	presenterAdapter *de25PresenterAdapter
	overlayBufs      [2][]uint32
	overlaySlot      int
	overlayMask      [cpuhdmi.OutHeight]uint8
	hasOverlay          bool
	loadingOverlayShown bool
	lastView            cpuhdmi.OverlayView
	lastRevision     uint64
	hasLastConfig    bool
	lastConfig       cpuhdmi.Config
}

func (s *ProgramService) activeCpuHdmiTarget(view ProgramServiceStatus, binding protocol.DevelopmentMediaBinding) (cps *protocol.CorePackageStatus, isPRShell bool, ok bool) {
	if view.State == ProgramRunning {
		cps = buildCorePackageStatus(s, view)
		if cps == nil || view.Identity.PackageID != binding.PackageID || view.Generation != binding.Generation {
			return nil, false, false
		}
		return cps, false, true
	}
	if view.State == ProgramReady {
		if desc, pkgID, _, gen, prOK := s.prShellCoreStatus(); prOK {
			cps = buildPRShellCorePackageStatus(desc, pkgID, gen)
			if cps == nil || pkgID != binding.PackageID || gen != binding.Generation {
				return nil, true, false
			}
			return cps, true, true
		}
	}
	return nil, false, false
}

// CpuHdmi handles POST /v1/session/cpu-hdmi and /api/v1/session/cpu-hdmi control
// requests on the active DE25 capture-capable native session or PR-shell persona.
func (s *ProgramService) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, binding protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	if s == nil || s.state == nil || !req.Valid() || !binding.Valid() || binding.Stream {
		return protocol.CpuHdmiStatus{}, protocol.CpuHdmiRequestError()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	view := s.Status()
	cps, _, ok := s.activeCpuHdmiTarget(view, binding)
	if !ok || !protocol.CpuHdmiCapable(cps) {
		return protocol.CpuHdmiStatus{}, protocol.CpuHdmiIdentityError()
	}

	p := s.state
	switch req.Action {
	case "status":
		p.cpuHdmi.mu.Lock()
		w := p.cpuHdmi.worker
		p.cpuHdmi.mu.Unlock()
		if w == nil {
			def := cpuhdmi.DefaultConfig()
			return protocol.CpuHdmiStatus{
				State:   "idle",
				Scale:   def.Scale.String(),
				Mode:    def.Mode.String(),
				Stripes: def.Stripes,
				CRT:     def.CRT.String(),
				PollUS:  def.PollUS,
			}, nil
		}
		return toProtocolCpuHdmiStatus(w.Status()), nil

	case "stop":
		lockedP, lockedView, bErr := s.begin(ctx)
		if bErr != nil {
			return protocol.CpuHdmiStatus{}, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: bErr.Error(),
				Phase:   "admission",
			}
		}
		defer lockedP.operation.Unlock()
		cps, isPRShell, ok := s.activeCpuHdmiTarget(lockedView, binding)
		if !ok || !protocol.CpuHdmiCapable(cps) {
			return protocol.CpuHdmiStatus{}, protocol.CpuHdmiIdentityError()
		}
		view = lockedView
		p.cpuHdmi.mu.Lock()
		w := p.cpuHdmi.worker
		p.cpuHdmi.mu.Unlock()
		if w == nil {
			def := cpuhdmi.DefaultConfig()
			return protocol.CpuHdmiStatus{
				State:   "stopped",
				Scale:   def.Scale.String(),
				Mode:    def.Mode.String(),
				Stripes: def.Stripes,
				CRT:     def.CRT.String(),
				PollUS:  def.PollUS,
			}, nil
		}
		stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := w.Stop(stopCtx)
		cancel()
		if err != nil {
			return protocol.CpuHdmiStatus{}, &protocol.APIError{
				Code:    protocol.CodeUnavailable,
				Message: err.Error(),
				Phase:   "display",
			}
		}
		p.cpuHdmi.mu.Lock()
		if p.cpuHdmi.worker == w && w.Status().State != "running" {
			p.cpuHdmi.hasLastConfig = false
			if !p.cpuHdmi.lastView.Picture.Empty() {
				p.cpuHdmi.forgetOverlayLocked()
				w.SetOverlay(nil)
			}
			p.sessionDisplay.mu.Lock()
			if isPRShell {
				p.sessionDisplay.state = protocol.SessionDisplayClosed
				p.sessionDisplay.picture = stdimage.Rectangle{}
				p.cpuHdmi.forgetOverlayLocked()
			} else if p.sessionDisplay.state.Visible && p.sessionDisplay.direct == nil {
				if backend, pic, bErr := p.openDirectSessionDisplay(ctx, view); bErr == nil {
					p.sessionDisplay.direct = backend
					if !pic.Empty() {
						p.sessionDisplay.picture = pic
					}
				}
			}
			p.sessionDisplay.mu.Unlock()
		}
		p.cpuHdmi.mu.Unlock()
		return toProtocolCpuHdmiStatus(w.Status()), nil

	case "start":
		cfg, err := parseCpuHdmiConfig(req)
		if err != nil {
			return protocol.CpuHdmiStatus{}, protocol.CpuHdmiRequestError()
		}
		lockedP, lockedView, bErr := s.begin(ctx)
		if bErr != nil {
			return protocol.CpuHdmiStatus{}, &protocol.APIError{
				Code:    protocol.CodeBusy,
				Message: bErr.Error(),
				Phase:   "admission",
			}
		}
		defer lockedP.operation.Unlock()
		cps, isPRShell, ok := s.activeCpuHdmiTarget(lockedView, binding)
		if !ok || !protocol.CpuHdmiCapable(cps) {
			return protocol.CpuHdmiStatus{}, protocol.CpuHdmiIdentityError()
		}
		view = lockedView
	var prDesc corepackage.Descriptor
	if isPRShell {
		p.viewMu.Lock()
		prDesc = p.prShellDesc
		p.viewMu.Unlock()
	}
	p.cpuHdmi.mu.Lock()
	defer p.cpuHdmi.mu.Unlock()
	if !isPRShell {
		p.sessionDisplay.mu.Lock()
		prevDirect := p.sessionDisplay.direct
		p.sessionDisplay.direct = nil
		p.sessionDisplay.mu.Unlock()
		if prevDirect != nil {
			if closeErr := prevDirect.Close(ctx); closeErr != nil {
				return protocol.CpuHdmiStatus{}, &protocol.APIError{
					Code:    protocol.CodeUnavailable,
					Message: closeErr.Error(),
					Phase:   "display",
				}
			}
		}
	}
	if !isPRShell && runtimeadmission.DeclaresDE25NDSLoader(p.activeDesc) {
		cfg.NDSLayout = cpuhdmi.NDSLayoutStacked
	}
	if err := p.startCpuHdmiLocked(ctx, view, isPRShell, cfg, prDesc); err != nil {
		return protocol.CpuHdmiStatus{}, &protocol.APIError{Code: protocol.CodeUnavailable, Message: err.Error(), Phase: "display"}
	}
	return toProtocolCpuHdmiStatus(p.cpuHdmi.worker.Status()), nil

	default:
		return protocol.CpuHdmiStatus{}, protocol.CpuHdmiRequestError()
	}
}

func (c *programCpuHdmi) forgetOverlayLocked() {
	c.hasOverlay = false
	c.loadingOverlayShown = false
	c.lastView = cpuhdmi.OverlayView{}
	c.lastRevision = 0
}

// presentOverlayLocked publishes the scaler geometry and premultiplied
// pixels together. Hold cpuHdmi.mu until the worker has taken the view.
func (p *programService) presentOverlayLocked(frame *stdimage.RGBA, picture stdimage.Rectangle) error {
	w := p.cpuHdmi.worker
	if err := validateOverlayFrame(frame); err != nil {
		return err
	}

	slot := p.cpuHdmi.overlaySlot
	if len(p.cpuHdmi.overlayBufs[slot]) != cpuhdmi.OutWidth*cpuhdmi.OutHeight {
		buf := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
		smp.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&buf[0]), uintptr(len(buf))*4)
		p.cpuHdmi.overlayBufs[slot] = buf
	}
	dst := p.cpuHdmi.overlayBufs[slot]
	p.cpuHdmi.overlaySlot = slot ^ 1

	dstPtr := unsafe.Pointer(&dst[0])
	var (
		left, right, center bool
		err                 error
	)
	if p.cpuHdmi.slotSess != nil && p.cpuHdmi.slotSess.HasHDMIScanout() {
		srcPtr := unsafe.Pointer(&frame.Pix[0])
		smp.RegisterCpuHdmiHostBuffer(srcPtr, uintptr(len(frame.Pix)))
		left, right, center, err = p.cpuHdmi.slotSess.ConvertRGBAToPremultARGB(
			uintptr(srcPtr), frame.Stride, uintptr(dstPtr), cpuhdmi.OutWidth*4, &p.cpuHdmi.overlayMask)
		smp.UnregisterCpuHdmiHostBuffer(srcPtr)
	} else {
		left, right, center, err = convertRGBAToPremultARGB(p.workerPool, frame, dst, &p.cpuHdmi.overlayMask)
	}
	if err != nil {
		return err
	}

	if !left && !right && !center {
		p.cpuHdmi.forgetOverlayLocked()
		w.SetOverlay(nil)
		return nil
	}
	view := cpuhdmi.OverlayView{
		Picture:           picture,
		Pixels:            uintptr(dstPtr),
		StrideWords:       cpuhdmi.OutWidth,
		LeftNonEmpty:      left,
		RightNonEmpty:     right,
		CenterNonEmpty:    center,
		RowCenterNonEmpty: p.cpuHdmi.overlayMask,
	}
	p.cpuHdmi.hasOverlay = true
	p.cpuHdmi.lastView = view
	w.SetOverlay(&view)
	return nil
}

func cpuSlotConfigFromCorePackage(s corepackage.CPUSlotDescriptor) smp.SlotConfig {
	switch s.Mode {
	case corepackage.CPUSlotModeExclusive:
		return smp.SlotConfig{Mode: smp.SlotModeExclusive, Routines: []string{s.Routine}}
	case corepackage.CPUSlotModePipeline:
		return smp.SlotConfig{
			Mode:      smp.SlotModePipeline,
			Routines:  append([]string(nil), s.Routines...),
			MaxStepUS: uint64(s.MaxStepUS),
		}
	default:
		return smp.SlotConfig{Mode: smp.SlotModeOff}
	}
}

func hasDE25CaptureInterface(desc corepackage.Descriptor) bool {
	for _, iface := range desc.Interfaces {
		if iface.ID == "fes.capture.de25-native" {
			return true
		}
	}
	return false
}

func (p *programService) preparePresenterTopology(topo *smp.TopologyConfig, cpuHdmiCapable bool) *de25PresenterAdapter {
	topo.Perf1ScanoutPresenter = true
	if p.loader == nil || p.loader.boot == nil ||
		p.loader.boot.readerMemoryRegion == nil ||
		uint64(len(p.loader.boot.readerMemoryRegion.Bytes)) < uint64(cg.FesDe25ScanoutAllocationBytes) ||
		p.loader.boot.menuMemory.ArenaBytes < uint64(cg.FesDe25ScanoutAllocationBytes) ||
		p.loader.boot.menuMemory.BusBase == 0 || p.computer == nil ||
		(p.computer.port != nil && p.computer.port.want.ResetMask&scanoutDataBridgeResetBit != 0) {
		return nil
	}
	scanBytes := p.loader.boot.readerMemoryRegion.Bytes[:cg.FesDe25ScanoutAllocationBytes]
	topo.PresenterScanoutSlots[0] = uintptr(unsafe.Pointer(&scanBytes[0]))
	topo.PresenterScanoutSlots[1] = uintptr(unsafe.Pointer(&scanBytes[cpuhdmi.ScanoutSlotBytes]))
	if p.window != nil {
		if capSlice, capErr := p.window.GrantSlice(cpuhdmi.CaptureWindowOffset, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes); capErr == nil {
			for i := 0; i < cpuhdmi.CaptureSlotCount; i++ {
				topo.PresenterCaptureSlots[i] = uintptr(unsafe.Pointer(&capSlice[i*cpuhdmi.CaptureSlotBytes]))
			}
		}
	}
	cpu, ok := p.loader.boot.cpu.(CPUTransport)
	if !ok {
		return nil
	}
	view := sViewFromService(p)
	if view.Identity.BuildID == "" {
		return nil
	}
	buildID, err := BuildWords(view.Identity.BuildID)
	if err != nil {
		return nil
	}
	scanBase := p.loader.control.ArchitecturalLWBase + p.loader.control.BridgeBase + uint64(cg.FesDe25ScanoutPeripheralOffset)
	nowFn, yieldFn, timeout, maxPolls := p.scanoutLimits()
	var orderFn func()
	if p.loader.boot.readerMemoryRegion.OrderFrameStores != nil {
		rawOrder := p.loader.boot.readerMemoryRegion.OrderFrameStores
		orderFn = func() { _ = rawOrder() }
	}
	cand := &de25PresenterAdapter{
		comp:              p.computer.SessionDisplay(),
		order:             orderFn,
		limits:            p.limits,
		suppressPresenter: cpuHdmiCapable,
		scanCfg: scanout.SessionScanoutConfig{
			IO:          scanoutCPUIO{cpu: cpu, base: scanBase},
			BuildID:     buildID,
			GrantBase:   uint64(p.loader.boot.menuMemory.BusBase),
			GrantSpan:   cg.FesDe25ScanoutAllocationBytes,
			Generation:  view.Generation,
			OrderStores: orderFn,
			Now:         nowFn,
			Yield:       yieldFn,
			Timeout:     timeout,
			MaxPolls:    maxPolls,
			Output:      &scanout.HDMIOutput,
		},
	}
	if err := cand.Open(); err != nil {
		return nil
	}
	topo.PresenterBackend = cand
	return cand
}

// startCoreAppSlots leases the core's App Core slots when a DE25 core launches.
// For legacy cores without [cpu] overrides or CPU-HDMI capture, perf1/perf0 stay
// unleased so direct-scanout RGBA conversion keeps access to the Cortex-A76 pair.
func (p *programService) startCoreAppSlots(desc corepackage.Descriptor, cpuHdmiCapable bool, appcoreELF ...[]byte) {
	if p == nil || p.workerPool == nil || desc.Target.Platform != "de25_nano" {
		return
	}
	p.cpuHdmi.mu.Lock()
	defer p.cpuHdmi.mu.Unlock()
	if p.cpuHdmi.slotSess != nil {
		return
	}
	topo := topologyFromDescriptor(desc)
	topo.GIC = p.gic
	if desc.CPU == nil && !cpuHdmiCapable {
		topo.Perf1 = smp.SlotConfig{Mode: smp.SlotModeOff}
		topo.Perf0 = smp.SlotConfig{Mode: smp.SlotModeOff}
	}
	if len(appcoreELF) > 0 && len(appcoreELF[0]) > 0 {
		topo.AppCoreELF = appcoreELF[0]
	}
	if desc.CPU != nil && desc.CPU.Binary != nil {
		topo.ScratchBytes = uint64(desc.CPU.Binary.ScratchBytes)
		topo.SharedBytes = uint64(desc.CPU.Binary.SharedBytes)
		topo.JITBytes = uint64(desc.CPU.Binary.JITBytes)
		for _, es := range desc.CPU.Binary.JITExecSlots {
			switch es {
			case "eff0":
				topo.JITExecSlots[smp.SlotEff0] = true
			case "perf0":
				topo.JITExecSlots[smp.SlotPerf0] = true
			case "perf1":
				topo.JITExecSlots[smp.SlotPerf1] = true
			}
		}
	}
	var adapter *de25PresenterAdapter
	if desc.CPU != nil && desc.CPU.Slots != nil && desc.CPU.Slots.Perf1 != nil &&
		desc.CPU.Slots.Perf1.ScanoutRole == corepackage.ScanoutRolePresenter {
		adapter = p.preparePresenterTopology(&topo, cpuHdmiCapable)
	}
	if desc.CPU != nil && desc.CPU.FPGACoupling != nil {
		topo.MMIOCore64K = desc.CPU.FPGACoupling.MMIOAperture == corepackage.MMIOApertureCore64K
		if ws := desc.CPU.FPGACoupling.HPSWindowSlice; ws != nil {
			topo.HPSWindowOffset = uint64(ws.Offset)
			topo.HPSWindowBytes = uint64(ws.Bytes)
		}
		if desc.CPU.FPGACoupling.CoherentBytes > 0 {
			topo.CoherentBytes = uint64(desc.CPU.FPGACoupling.CoherentBytes)
			if p.coherent != nil && !p.coherent.poisoned && uint64(len(p.coherent.backing)) == topo.CoherentBytes {
				topo.CoherentPreallocated = p.coherent.backing
				topo.CoherentPreallocatedPA = p.coherent.pa
			}
		}
	}
	sess, err := p.workerPool.AcquireSlotSession(topo)
	if err == nil {
		p.cpuHdmi.slotSess = sess
		p.cpuHdmi.presenterAdapter = adapter
		p.startAppCoreMediaPollerLocked(sess, desc)
	} else if adapter != nil {
		adapter.Close()
	}
}

type activeCoherentArena struct {
	backing  []byte
	pa       uintptr
	release  func(ctx context.Context) error
	poisoned bool
	err      error
}

func (p *programService) openCoherentArenaWhileHeld(ctx context.Context, program *selectedProgram, generation uint64) error {
	if p == nil || program == nil || !program.coherentArena {
		return nil
	}
	if program.descriptor.CPU == nil || program.descriptor.CPU.FPGACoupling == nil || program.descriptor.CPU.FPGACoupling.CoherentBytes <= 0 {
		return nil
	}
	if p.coherent != nil {
		return errors.New("native program service: coherent arena already active")
	}
	span := uint64(program.descriptor.CPU.FPGACoupling.CoherentBytes)
	if p.coherentOpen != nil {
		coh, err := p.coherentOpen(ctx, span, generation)
		if err != nil {
			return err
		}
		p.coherent = coh
		return nil
	}
	if p.loader == nil || p.loader.boot == nil {
		return errors.New("native program service: loader required for coherent arena")
	}
	cpu, ok := p.loader.boot.cpu.(CPUTransport)
	if !ok {
		return errors.New("native program service: CPU transport required for coherent arena")
	}
	sl, pa, err := smp.CoherentArenaBacking(span)
	if err != nil {
		return err
	}
	smp.CleanAndReleaseCoherentBacking(sl, pa, true)

	base := p.loader.control.ArchitecturalLWBase + p.loader.control.BridgeBase + uint64(cg.FesDe25CoherentArenaPeripheralOffset)
	gen := generation
	if gen == 0 {
		gen = 1
	}
	invokeCoherentGrant := func(grantPA uint64, grantSpan uint64) error {
		var owner, bridgeGen uint64
		src := "none"
		switch {
		case p.prShellOpenedKnown:
			owner = p.prShellOpened.Owner
			bridgeGen = p.prShellOpened.Generation
			src = "pr"
		case p.computer != nil && p.computer.port != nil &&
			p.computer.port.want.Owner != 0 && p.computer.port.want.Generation != 0:
			owner = p.computer.port.want.Owner
			bridgeGen = p.computer.port.want.Generation
			src = "want"
		default:
			fmt.Printf("FES_NATIVE_COHERENT_GRANT src=none pa=0x%x span=0x%x\n", grantPA, grantSpan)
			return nil
		}
		op := (grantPA << 32) | ((grantSpan >> 12) << 16) | uint64(ec.FesEmbeddedBridgeCoherentArena)
		res, invErr := cpu.Invoke([7]uint64{
			uint64(ec.FesEmbeddedBridgeCall),
			op,
			owner,
			uint64(ec.FesEmbeddedBridgeCookie),
			bridgeGen,
			0,
			0,
		})
		fmt.Printf("FES_NATIVE_COHERENT_GRANT src=%s pa=0x%x span=0x%x owner=%x bgen=%d status=%d tag=0x%x err=%v\n",
			src, grantPA, grantSpan, owner, bridgeGen, res[0], res[1]>>32, invErr)
		if invErr != nil {
			return invErr
		}
		if res[0] != 0 || (res[1]>>32) != uint64(ec.FesEmbeddedBridgeCoherentTag) {
			return fmt.Errorf("coherent arena EL3 STE[14] grant failed (status=%d tag=%#x)", res[0], res[1]>>32)
		}
		return nil
	}
	if err := invokeCoherentGrant(uint64(pa), span); err != nil {
		return err
	}
	cohIO := coherentArenaCPUIO{cpu: cpu, base: base}
	arena, err := coherentarena.Open(cohIO, coherentarena.GrantConfig{
		Base:       uint64(pa),
		Span:       span,
		Generation: gen,
	})
	if err != nil {
		revokeErr := invokeCoherentGrant(0, 0)
		smp.CleanAndReleaseCoherentBacking(sl, pa, revokeErr == nil)
		return errors.Join(err, revokeErr)
	}
	fmt.Printf("FES_NATIVE_COHERENT_OPEN pa=0x%x span=0x%x gen=%d status=0x%x fault=0x%x\n",
		uint64(pa), span, gen,
		cohIO.Read32(cg.FesDe25CoherentArenaStatusOffset),
		cohIO.Read32(cg.FesDe25CoherentArenaFaultOffset))
	p.coherent = &activeCoherentArena{
		backing: sl,
		pa:      pa,
		release: func(relCtx context.Context) error {
			fmt.Printf("FES_NATIVE_COHERENT_CLOSE status=0x%x fault=0x%x doorbells=%d\n",
				cohIO.Read32(cg.FesDe25CoherentArenaStatusOffset),
				cohIO.Read32(cg.FesDe25CoherentArenaFaultOffset),
				cohIO.Read32(cg.FesDe25CoherentArenaDoorbellCountOffset))
			relErr := arena.ReleaseAfterQuiesce(relCtx)
			if relErr != nil {
				return relErr
			}
			return invokeCoherentGrant(0, 0)
		},
	}
	return nil
}

func (p *programService) releaseCoherentArena(ctx context.Context) error {
	if p == nil || p.coherent == nil {
		return nil
	}
	coh := p.coherent
	if coh.poisoned {
		return coh.err
	}
	var err error
	if coh.release != nil {
		err = coh.release(ctx)
	}
	if err != nil {
		coh.poisoned = true
		coh.err = err
		smp.CleanAndReleaseCoherentBacking(coh.backing, coh.pa, false)
		return err
	}
	smp.CleanAndReleaseCoherentBacking(coh.backing, coh.pa, true)
	p.coherent = nil
	return nil
}

type de25PresenterAdapter struct {
	comp                sessionDisplayEndpoint
	scanSess            *scanout.SessionScanout
	scanCfg             scanout.SessionScanoutConfig
	order               func()
	limits              computer.Limits
	enabledDisplay      bool
	suppressPresenter   bool
	presenterSuppressed bool
}

func (a *de25PresenterAdapter) opCtx() (context.Context, context.CancelFunc) {
	to := a.limits.Timeout
	if to <= 0 {
		to = time.Second
	}
	return context.WithTimeout(context.Background(), to)
}

func (a *de25PresenterAdapter) Open() error {
	ctx, cancel := a.opCtx()
	defer cancel()
	if a.comp != nil {
		info, err := a.comp.ReadSessionDisplayInfo(ctx)
		if err != nil {
			return err
		}
		if info.Faulted {
			return errors.New("presenter scanout: session display faulted")
		}
		if !info.Configured {
			if err := a.comp.ConfigureSessionDisplay(ctx); err != nil {
				return err
			}
		}
		if !info.Enabled || info.Quiesced {
			if err := a.comp.EnableSessionDisplay(ctx); err != nil {
				return err
			}
			a.enabledDisplay = true
		}
	}
	sess, err := scanout.OpenSessionScanout(a.scanCfg)
	if err != nil {
		a.Close()
		return err
	}
	a.scanSess = sess
	if a.comp != nil && a.suppressPresenter {
		if err := a.comp.SetSessionDisplayPresenterSuppressed(ctx, true); err != nil {
			a.Close()
			return err
		}
		a.presenterSuppressed = true
	}
	return nil
}

func (a *de25PresenterAdapter) Close() {
	if a.presenterSuppressed && a.comp != nil {
		a.presenterSuppressed = false
		ctx, cancel := a.opCtx()
		_ = a.comp.SetSessionDisplayPresenterSuppressed(ctx, false)
		cancel()
	}
	if a.scanSess != nil {
		ctx, cancel := a.opCtx()
		_ = a.scanSess.Stop(ctx)
		cancel()
		a.scanSess = nil
	}
	if a.enabledDisplay && a.comp != nil {
		a.enabledDisplay = false
		ctx, cancel := a.opCtx()
		_, _ = a.comp.QuiesceSessionDisplay(ctx)
		cancel()
	}
}

func (a *de25PresenterAdapter) BackSlot() (uint8, error) {
	if a.scanSess == nil {
		return 0, errors.New("presenter scanout closed")
	}
	return a.scanSess.BackSlot(), nil
}

func (a *de25PresenterAdapter) PublishScanoutSlot(slot uint8) (uint32, error) {
	if a.scanSess == nil {
		return 0, errors.New("presenter scanout closed")
	}
	ctx, cancel := a.opCtx()
	defer cancel()
	info, err := a.scanSess.Publish(ctx, slot)
	if err != nil {
		return 0, err
	}
	return info.DisplayedSequence, nil
}

func (a *de25PresenterAdapter) SetScanoutCrop(crop960 bool) error {
	if a.comp == nil || !a.suppressPresenter {
		if crop960 {
			return cpuhdmi.ErrCropUnsupported
		}
		return nil
	}
	ctx, cancel := a.opCtx()
	defer cancel()
	return a.comp.SetSessionDisplayScanoutCrop(ctx, crop960)
}

func (a *de25PresenterAdapter) OrderStores() {
	if a.order != nil {
		a.order()
	}
}

func sViewFromService(p *programService) ProgramServiceStatus {
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	return p.view
}

func (p *programService) feedAppCoreKeyboard(rep [8]byte) {
	if p == nil {
		return
	}
	p.cpuHdmi.mu.Lock()
	sess := p.cpuHdmi.slotSess
	p.cpuHdmi.mu.Unlock()
	if sess != nil && sess.HasUSBInput() {
		sess.InputFeed().PushKeyboard(rep)
	}
}

func (p *programService) feedAppCoreGamepad(port uint8, buttons uint32) {
	if p == nil || port >= 4 {
		return
	}
	p.cpuHdmi.mu.Lock()
	sess := p.cpuHdmi.slotSess
	p.cpuHdmi.mu.Unlock()
	if sess != nil && sess.HasUSBInput() {
		sess.InputFeed().PushPad(uint32(port), buttons)
	}
}

func topologyFromDescriptor(desc corepackage.Descriptor) smp.TopologyConfig {
	res := corepackage.ResolveCPUTopology(desc)
	return smp.TopologyConfig{
		Perf1: cpuSlotConfigFromCorePackage(res.Perf1),
		Perf0: cpuSlotConfigFromCorePackage(res.Perf0),
		Eff0:  cpuSlotConfigFromCorePackage(res.Eff0),
	}
}

// startCpuHdmiLocked starts the same presentation worker for automatic
// Dreamcast launch and for a requested display configuration.
func (p *programService) startCpuHdmiLocked(ctx context.Context, view ProgramServiceStatus, isPRShell bool, cfg cpuhdmi.Config, prDesc ...corepackage.Descriptor) error {
	var createdWorker bool
	var createdSlotSess bool
	var openedBackend cpuhdmi.Backend
	if p.cpuHdmi.worker == nil {
		var (
			backend cpuhdmi.Backend
			bErr    error
		)
		if isPRShell {
			openFn := p.prShellCpuHdmiBackendOpen
			if openFn == nil {
				openFn = defaultOpenPRShellCpuHdmiBackend
			}
			backend, bErr = openFn(ctx, p)
		} else {
			openFn := p.cpuHdmiBackendOpen
			if openFn == nil {
				openFn = defaultOpenDE25CpuHdmiBackend
			}
			backend, bErr = openFn(ctx, p, view)
		}
		if bErr != nil {
			return bErr
		}
		openedBackend = backend
		if p.workerPool != nil {
			desc := p.activeDesc
			if isPRShell {
				if len(prDesc) > 0 {
					desc = prDesc[0]
				} else {
					desc = corepackage.Descriptor{}
				}
			}
			if p.cpuHdmi.slotSess != nil && !p.cpuHdmi.slotSess.HasHDMIScanout() {
				if desc.CPU != nil {
					backend.Close()
					return smp.ErrHDMISlotDisabled
				}
				mStop, mDone := p.takeAppCoreMediaPollerLocked()
				stopAppCoreMediaPoller(mStop, mDone)
				p.clearAppCoreMedia()
				_ = p.cpuHdmi.slotSess.Stop()
				p.cpuHdmi.slotSess = nil
			}
			if p.cpuHdmi.slotSess == nil {
				topo := topologyFromDescriptor(desc)
	topo.GIC = p.gic
				sess, sErr := p.workerPool.AcquireSlotSession(topo)
				if sErr != nil && !errors.Is(sErr, smp.ErrSlotsActive) {
					backend.Close()
					return sErr
				}
				if sErr == nil {
					if !sess.HasHDMIScanout() {
						if desc.CPU != nil {
							p.cpuHdmi.slotSess = sess
							p.startAppCoreMediaPollerLocked(sess, desc)
						} else {
							_ = sess.Stop()
						}
						backend.Close()
						return smp.ErrHDMISlotDisabled
					}
					p.cpuHdmi.slotSess = sess
					createdSlotSess = true
				}
			}
		}
		w := cpuhdmi.NewWorker(p.workerPool, backend)
		if p.computer != nil && !isPRShell && protocol.DeclaresArcadeRotation(p.activeDesc) {
			if d := p.computer.MisterShell(); d != nil {
				w.SetArcadeTurn(d.DisplayTurn())
			}
		}
		if p.cpuHdmi.slotSess != nil {
			w.SetSlotSession(p.cpuHdmi.slotSess)
		}
		if p.cpuHdmi.hasOverlay {
			ov := p.cpuHdmi.lastView
			w.SetOverlay(&ov)
		} else {
			w.SetOverlay(nil)
		}
		p.cpuHdmi.worker = w
		createdWorker = true
	}
	if err := p.cpuHdmi.worker.Start(ctx, cfg); err != nil {
		if createdWorker {
			p.cpuHdmi.worker = nil
			if openedBackend != nil {
				openedBackend.Close()
			}
		}
		if createdSlotSess && p.cpuHdmi.slotSess != nil {
			mStop, mDone := p.takeAppCoreMediaPollerLocked()
			stopAppCoreMediaPoller(mStop, mDone)
			p.clearAppCoreMedia()
			_ = p.cpuHdmi.slotSess.Stop()
			p.cpuHdmi.slotSess = nil
		}
		return err
	}
	p.cpuHdmi.lastConfig = cfg
	p.cpuHdmi.hasLastConfig = true
	return nil
}

func (p *programService) stopCpuHdmi(ctx context.Context) error {
	p.cpuHdmi.mu.Lock()
	w := p.cpuHdmi.worker
	p.cpuHdmi.mu.Unlock()
	if w != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := w.Stop(stopCtx)
		cancel()
		if err != nil {
			return err
		}
	}

	p.cpuHdmi.mu.Lock()
	if p.cpuHdmi.worker != w {
		p.cpuHdmi.mu.Unlock()
		return nil
	}
	p.cpuHdmi.worker = nil
	sess := p.cpuHdmi.slotSess
	p.cpuHdmi.slotSess = nil
	mStop, mDone := p.takeAppCoreMediaPollerLocked()
	presAdapter := p.cpuHdmi.presenterAdapter
	p.cpuHdmi.presenterAdapter = nil
	p.cpuHdmi.forgetOverlayLocked()
	p.cpuHdmi.hasLastConfig = false
	bufs := p.cpuHdmi.overlayBufs
	p.cpuHdmi.overlayBufs = [2][]uint32{}
	p.cpuHdmi.mu.Unlock()

	stopAppCoreMediaPoller(mStop, mDone)
	p.clearAppCoreMedia()
	if sess != nil {
		stopErr := sess.Stop()
		for _, st := range sess.Status() {
			fmt.Printf("FES_NATIVE_APPCORE_SLOT slot=%s mode=%d loops=%d faulted=%v esr=0x%x elr=0x%x far=0x%x fuse=%d forced=%v svc_logs=%d svc_pres=%d irqs=%d stats=%+v\n",
				st.Slot, st.Mode, st.Loops, st.Faulted, st.FaultESR, st.FaultELR, st.FaultFAR,
				st.FuseTrips, st.ForcedPark, st.SVCLogs, st.SVCPresents, st.IRQCount, st.Stats)
		}
		if appLog := sess.DrainAppCoreLog(); appLog != "" {
			fmt.Printf("FES_NATIVE_APPCORE_LOG %q\n", appLog)
		}
		if stopErr != nil {
			if presAdapter != nil {
				presAdapter.Close()
			}
			return stopErr
		}
	}
	if presAdapter != nil {
		presAdapter.Close()
	}

	for _, b := range bufs {
		if len(b) > 0 {
			smp.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&b[0]))
		}
	}
	return nil
}

func parseCpuHdmiConfig(req protocol.CpuHdmiRequest) (cpuhdmi.Config, error) {
	cfg := cpuhdmi.DefaultConfig()
	mode, err := cpuhdmi.ParsePresentMode(req.Mode)
	if err != nil {
		return cfg, err
	}
	scale, err := cpuhdmi.ParseScaleMode(req.Scale)
	if err != nil {
		return cfg, err
	}
	crt, err := cpuhdmi.ParseCRTMode(req.CRT)
	if err != nil {
		return cfg, err
	}
	cfg.Mode = mode
	cfg.Scale = scale
	cfg.CRT = crt
	if req.Stripes != 0 {
		cfg.Stripes = req.Stripes
	}
	if req.PollUS != 0 {
		cfg.PollUS = req.PollUS
	}
	if req.CPU != nil {
		cfg.CPU = *req.CPU
	}
	if req.Realtime != nil {
		cfg.Realtime = *req.Realtime
	}
	return cfg, nil
}

func toProtocolCpuHdmiStatus(s cpuhdmi.Status) protocol.CpuHdmiStatus {
	convertStats := func(st cpuhdmi.StageStats) protocol.CpuHdmiStageStats {
		return protocol.CpuHdmiStageStats{
			Calls:   st.Calls,
			TotalNS: st.TotalNS,
			MinNS:   st.MinNS,
			MaxNS:   st.MaxNS,
		}
	}
	return protocol.CpuHdmiStatus{
		State:                  s.State,
		Error:                  s.Error,
		Scale:                  s.Scale,
		Mode:                   s.Mode,
		Stripes:                s.Stripes,
		CRT:                    s.CRT,
		CPU:                    s.CPU,
		RealtimeActive:         s.RealtimeActive,
		HardwareStripeProgress: s.HardwareStripeProgress,
		HardwareRasterBeacon:   s.HardwareRasterBeacon,
		PollUS:                 s.PollUS,
		SourceWidth:            s.SourceWidth,
		SourceHeight:           s.SourceHeight,
		WallNS:                 s.WallNS,
		FramesPresented:        s.FramesPresented,
		SourceFramesObserved:   s.SourceFramesObserved,
		SourceFramesSkipped:    s.SourceFramesSkipped,
		SlotRaces:              s.SlotRaces,
		Underflows:             s.Underflows,
		StripesRendered:        s.StripesRendered,
		BeamWaits:              s.BeamWaits,
		MinBeamMarginLines:     s.MinBeamMarginLines,
		LastSourceSequence:     s.LastSourceSequence,
		LastDisplayedSequence:  s.LastDisplayedSequence,
		LastRasterV:            s.LastRasterV,
		CaptureWait:            convertStats(s.CaptureWait),
		ScaleWrite:             convertStats(s.ScaleWrite),
		Publish:                convertStats(s.Publish),
		ScanoutWait:            convertStats(s.ScanoutWait),
		CaptureToPublish:       convertStats(s.CaptureToPublish),
		CaptureToDisplayed:     convertStats(s.CaptureToDisplayed),
		FrameInterval:          convertStats(s.FrameInterval),
		StripeWait:             convertStats(s.StripeWait),
		BeamWait:               convertStats(s.BeamWait),
		StripeToScanout:        convertStats(s.StripeToScanout),
	}
}

type scanoutCPUIO struct {
	cpu  CPUTransport
	base uint64
}

func (io scanoutCPUIO) Read32(offset uint32) (uint32, error) {
	return io.cpu.ReadPhysical32(io.base + uint64(offset))
}

func (io scanoutCPUIO) Write32(offset, value uint32) error {
	return io.cpu.WritePhysical32(io.base+uint64(offset), value)
}

type coherentArenaCPUIO struct {
	cpu  CPUTransport
	base uint64
}

func (io coherentArenaCPUIO) Read32(offset uint32) uint32 {
	v, err := io.cpu.ReadPhysical32(io.base + uint64(offset))
	if err != nil {
		return 0
	}
	return v
}

func (io coherentArenaCPUIO) Write32(offset, value uint32) {
	_ = io.cpu.WritePhysical32(io.base+uint64(offset), value)
}

type de25CpuHdmiBackend struct {
	comp                sessionDisplayEndpoint
	window              *hpswindow.Window
	capSlice            []byte
	direct              []byte
	scanBytes           []byte
	scanSess            *scanout.SessionScanout
	scanCfg             scanout.SessionScanoutConfig
	order               func()
	limits              computer.Limits
	enabledDisplay      bool
	presenterSuppressed bool
}

func (b *de25CpuHdmiBackend) opContext() (context.Context, context.CancelFunc) {
	timeout := b.limits.Timeout
	if timeout <= 0 {
		timeout = time.Second
	}
	return context.WithTimeout(context.Background(), timeout)
}

func (b *de25CpuHdmiBackend) ensureDisplayPlane(ctx context.Context) error {
	if b.comp == nil {
		return nil
	}
	info, err := b.comp.ReadSessionDisplayInfo(ctx)
	if err != nil {
		return err
	}
	if info.Faulted {
		return errors.New("native program cpuhdmi: session display faulted")
	}
	if !info.Configured {
		if err := b.comp.ConfigureSessionDisplay(ctx); err != nil {
			return err
		}
	}
	if !info.Enabled || info.Quiesced {
		if err := b.comp.EnableSessionDisplay(ctx); err != nil {
			return err
		}
		b.enabledDisplay = true
	}
	return nil
}

func defaultOpenDE25CpuHdmiBackend(_ context.Context, p *programService, view ProgramServiceStatus) (cpuhdmi.Backend, error) {
	if p == nil || p.computer == nil || p.closed || p.window == nil || p.loader == nil || p.loader.boot == nil {
		return nil, errors.New("native program cpuhdmi: active core session and HPS window required")
	}
	if p.computer.port == nil || p.computer.port.want.ResetMask&scanoutDataBridgeResetBit != 0 {
		return nil, errors.New("native program cpuhdmi: F2SDRAM scanout bridge held in reset")
	}
	boot := p.loader.boot
	if boot.cpu == nil || boot.readerMemoryRegion == nil ||
		uint64(len(boot.readerMemoryRegion.Bytes)) < uint64(cg.FesDe25ScanoutAllocationBytes) ||
		boot.menuMemory.ArenaBytes < uint64(cg.FesDe25ScanoutAllocationBytes) ||
		boot.menuMemory.BusBase == 0 {
		return nil, errors.New("native program cpuhdmi: scanout memory arena unavailable")
	}
	cpu, ok := boot.cpu.(CPUTransport)
	if !ok {
		return nil, errors.New("native program cpuhdmi: CPU transport required")
	}
	var orderFn func()
	if boot.readerMemoryRegion.OrderFrameStores != nil {
		rawOrder := boot.readerMemoryRegion.OrderFrameStores
		orderFn = func() { _ = rawOrder() }
	}
	capSlice, err := p.window.GrantSlice(cpuhdmi.CaptureWindowOffset, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes)
	if err != nil {
		return nil, err
	}
	direct, err := p.window.GrantSlice(cpuhdmi.DirectWindowOffset, cpuhdmi.DirectWindowBytes)
	if err != nil {
		return nil, err
	}
	buildID, err := BuildWords(view.Identity.BuildID)
	if err != nil {
		return nil, err
	}
	scanBase := p.loader.control.ArchitecturalLWBase + p.loader.control.BridgeBase + uint64(cg.FesDe25ScanoutPeripheralOffset)
	nowFn, yieldFn, timeout, maxPolls := p.scanoutLimits()
	return &de25CpuHdmiBackend{
		comp:      p.computer.SessionDisplay(),
		window:    p.window,
		capSlice:  capSlice,
		direct:    direct,
		scanBytes: boot.readerMemoryRegion.Bytes[:cg.FesDe25ScanoutAllocationBytes],
		order:     orderFn,
		limits:    p.limits,
		scanCfg: scanout.SessionScanoutConfig{
			IO:          scanoutCPUIO{cpu: cpu, base: scanBase},
			BuildID:     buildID,
			GrantBase:   uint64(boot.menuMemory.BusBase),
			GrantSpan:   cg.FesDe25ScanoutAllocationBytes,
			Generation:  view.Generation,
			OrderStores: orderFn,
			Now:         nowFn,
			Yield:       yieldFn,
			Timeout:     timeout,
			MaxPolls:    maxPolls,
			Output:      &scanout.HDMIOutput,
		},
	}, nil
}

func (b *de25CpuHdmiBackend) Open() (cpuhdmi.Mapping, error) {
	ctx, cancel := b.opContext()
	defer cancel()
	if err := b.ensureDisplayPlane(ctx); err != nil {
		b.Close()
		return cpuhdmi.Mapping{}, err
	}
	sess, err := scanout.OpenSessionScanout(b.scanCfg)
	if err != nil {
		b.Close()
		return cpuhdmi.Mapping{}, err
	}
	b.scanSess = sess
	var m cpuhdmi.Mapping
	if len(b.direct) != 0 {
		m.DirectFrames = uintptr(unsafe.Pointer(&b.direct[0]))
	}
	for i := 0; i < cpuhdmi.CaptureSlotCount; i++ {
		m.CaptureSlots[i] = uintptr(unsafe.Pointer(&b.capSlice[i*cpuhdmi.CaptureSlotBytes]))
	}
	for i := 0; i < cpuhdmi.ScanoutSlotCount; i++ {
		m.ScanoutSlots[i] = uintptr(unsafe.Pointer(&b.scanBytes[i*cpuhdmi.ScanoutSlotBytes]))
	}
	return m, nil
}

func (b *de25CpuHdmiBackend) Close() {
	if b.presenterSuppressed && b.comp != nil {
		b.presenterSuppressed = false
		ctx, cancel := b.opContext()
		_ = b.comp.SetSessionDisplayPresenterSuppressed(ctx, false)
		cancel()
	}
	if b.scanSess != nil {
		ctx, cancel := b.opContext()
		_ = b.scanSess.Stop(ctx)
		cancel()
		b.scanSess = nil
	}
	if b.enabledDisplay && b.comp != nil {
		b.enabledDisplay = false
		ctx, cancel := b.opContext()
		_, _ = b.comp.QuiesceSessionDisplay(ctx)
		cancel()
	}
}

func (b *de25CpuHdmiBackend) ReadTrailerWord(slot, wordIdx int) uint32 {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || wordIdx < 0 || wordIdx >= 16 {
		return 0
	}
	off := slot*cpuhdmi.CaptureSlotBytes + cpuhdmi.CaptureTrailerOffset + wordIdx*4
	if off+4 > len(b.capSlice) {
		return 0
	}
	v := binary.LittleEndian.Uint32(b.capSlice[off : off+4])
	b.window.Barrier()
	return v
}

func (b *de25CpuHdmiBackend) ReadPalette(slot int, dst *[256]uint32) {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || dst == nil {
		return
	}
	b.window.Barrier()
	base := slot*cpuhdmi.CaptureSlotBytes + cpuhdmi.CapturePaletteByteOffset
	if base+256*4 > len(b.capSlice) {
		return
	}
	for i := 0; i < 256; i++ {
		off := base + i*4
		dst[i] = binary.LittleEndian.Uint32(b.capSlice[off : off+4])
	}
}

func (b *de25CpuHdmiBackend) BackSlot() (uint8, error) {
	if b.scanSess == nil {
		return 0, errors.New("cpuhdmi backend: scanout session not open")
	}
	return b.scanSess.BackSlot(), nil
}

func (b *de25CpuHdmiBackend) PublishScanoutSlot(slot uint8) (cpuhdmi.ScanoutInfo, error) {
	if b.scanSess == nil {
		return cpuhdmi.ScanoutInfo{}, errors.New("cpuhdmi backend: scanout session not open")
	}
	ctx, cancel := b.opContext()
	defer cancel()
	info, err := b.scanSess.Publish(ctx, slot)
	if err != nil {
		return cpuhdmi.ScanoutInfo{}, err
	}
	return cpuhdmi.ScanoutInfo{
		DisplayedSequence: info.DisplayedSequence,
		Underflows:        info.Underflows,
		SubmitUS:          info.SubmitUS,
		ScanoutWaitUS:     info.ScanoutWaitUS,
	}, nil
}

func (b *de25CpuHdmiBackend) PollScanout() (cpuhdmi.ScanoutInfo, error) {
	if b.scanSess == nil {
		return cpuhdmi.ScanoutInfo{}, errors.New("cpuhdmi backend: scanout session not open")
	}
	ctx, cancel := b.opContext()
	defer cancel()
	info, err := b.scanSess.Poll(ctx)
	if err != nil {
		return cpuhdmi.ScanoutInfo{}, err
	}
	return cpuhdmi.ScanoutInfo{
		DisplayedSequence: info.DisplayedSequence,
		Underflows:        info.Underflows,
		SubmitUS:          info.SubmitUS,
		ScanoutWaitUS:     info.ScanoutWaitUS,
	}, nil
}

func (b *de25CpuHdmiBackend) SetScanoutCrop(crop960 bool) error {
	if b.comp == nil {
		return nil
	}
	ctx, cancel := b.opContext()
	defer cancel()
	return b.comp.SetSessionDisplayScanoutCrop(ctx, crop960)
}

func (b *de25CpuHdmiBackend) RefreshHz() uint32 {
	return scanout.HDMIOutput.Hz()
}

func (b *de25CpuHdmiBackend) SetPresenterSuppressed(suppressed bool) error {
	if b.comp == nil {
		return nil
	}
	ctx, cancel := b.opContext()
	defer cancel()
	err := b.comp.SetSessionDisplayPresenterSuppressed(ctx, suppressed)
	if err == nil {
		b.presenterSuppressed = suppressed
	}
	return err
}

func (b *de25CpuHdmiBackend) CleanScanoutRange(int, uintptr) {
	if b.order != nil {
		b.order()
	}
}

func (b *de25CpuHdmiBackend) WriteFence() {
	if b.order != nil {
		b.order()
	}
}

func (b *de25CpuHdmiBackend) Now() time.Time {
	return b.limits.Now()
}

func (p *programService) activeCpuHdmiConfig() (cpuhdmi.Config, bool) {
	p.cpuHdmi.mu.Lock()
	defer p.cpuHdmi.mu.Unlock()
	if p.cpuHdmi.worker == nil || p.cpuHdmi.worker.Status().State != "running" {
		return cpuhdmi.Config{}, false
	}
	if p.cpuHdmi.hasLastConfig {
		return p.cpuHdmi.lastConfig, true
	}
	return cpuhdmi.DefaultConfig(), true
}

func (p *programService) startPRShellCpuHdmiLocked(ctx context.Context, cfg cpuhdmi.Config) error {
	p.viewMu.Lock()
	prDesc := p.prShellDesc
	p.viewMu.Unlock()
	p.cpuHdmi.mu.Lock()
	defer p.cpuHdmi.mu.Unlock()
	var createdWorker bool
	var createdSlotSess bool
	var openedBackend cpuhdmi.Backend
	if p.cpuHdmi.worker == nil {
		openFn := p.prShellCpuHdmiBackendOpen
		if openFn == nil {
			openFn = defaultOpenPRShellCpuHdmiBackend
		}
		backend, err := openFn(ctx, p)
		if err != nil {
			return err
		}
		openedBackend = backend
		if p.workerPool != nil {
			if p.cpuHdmi.slotSess != nil && !p.cpuHdmi.slotSess.HasHDMIScanout() {
				if prDesc.CPU != nil {
					backend.Close()
					return smp.ErrHDMISlotDisabled
				}
				mStop, mDone := p.takeAppCoreMediaPollerLocked()
				stopAppCoreMediaPoller(mStop, mDone)
				p.clearAppCoreMedia()
				_ = p.cpuHdmi.slotSess.Stop()
				p.cpuHdmi.slotSess = nil
			}
			if p.cpuHdmi.slotSess == nil {
				topo := topologyFromDescriptor(prDesc)
				sess, sErr := p.workerPool.AcquireSlotSession(topo)
				if sErr != nil && !errors.Is(sErr, smp.ErrSlotsActive) {
					backend.Close()
					return sErr
				}
				if sErr == nil {
					if !sess.HasHDMIScanout() {
						if prDesc.CPU != nil {
							p.cpuHdmi.slotSess = sess
							p.startAppCoreMediaPollerLocked(sess, prDesc)
						} else {
							_ = sess.Stop()
						}
						backend.Close()
						return smp.ErrHDMISlotDisabled
					}
					p.cpuHdmi.slotSess = sess
					createdSlotSess = true
				}
			}
		}
		w := cpuhdmi.NewWorker(p.workerPool, backend)
		if p.cpuHdmi.slotSess != nil {
			w.SetSlotSession(p.cpuHdmi.slotSess)
		}
		if p.cpuHdmi.hasOverlay {
			ov := p.cpuHdmi.lastView
			w.SetOverlay(&ov)
		} else {
			w.SetOverlay(nil)
		}
		p.cpuHdmi.worker = w
		createdWorker = true
	}
	if err := p.cpuHdmi.worker.Start(ctx, cfg); err != nil {
		if createdWorker {
			p.cpuHdmi.worker = nil
			if openedBackend != nil {
				openedBackend.Close()
			}
		}
		if createdSlotSess && p.cpuHdmi.slotSess != nil {
			mStop, mDone := p.takeAppCoreMediaPollerLocked()
			stopAppCoreMediaPoller(mStop, mDone)
			p.clearAppCoreMedia()
			_ = p.cpuHdmi.slotSess.Stop()
			p.cpuHdmi.slotSess = nil
		}
		return err
	}
	p.cpuHdmi.lastConfig = cfg
	p.cpuHdmi.hasLastConfig = true
	return nil
}

type prShellCpuHdmiBackend struct {
	scanout      prshell.ScanoutBackend
	scanProvider prshell.CpuHdmiScanoutProvider
	capProvider  prshell.CpuHdmiCaptureProvider
	capSlice     []byte
	scanBytes    []byte
	order        func()
	limits       computer.Limits
}

func defaultOpenPRShellCpuHdmiBackend(_ context.Context, p *programService) (cpuhdmi.Backend, error) {
	if p == nil {
		return nil, errors.New("native pr-shell cpuhdmi: program service unavailable")
	}
	p.viewMu.Lock()
	sess := p.prShellSession
	active := p.prShellActive && p.prShellRunning
	p.viewMu.Unlock()
	if !active || sess == nil {
		return nil, errors.New("native pr-shell cpuhdmi: active PR-shell persona required")
	}
	scanBackend, winBackend, ok := sess.CpuHdmiBackends()
	if !ok {
		return nil, errors.New("native pr-shell cpuhdmi: scanout and HPS window backends unavailable")
	}
	scanProvider, ok := scanBackend.(prshell.CpuHdmiScanoutProvider)
	if !ok {
		return nil, errors.New("native pr-shell cpuhdmi: scanout backend does not expose CPU-HDMI arena")
	}
	capProvider, ok := winBackend.(prshell.CpuHdmiCaptureProvider)
	if !ok {
		return nil, errors.New("native pr-shell cpuhdmi: HPS window backend does not expose capture slice")
	}
	return &prShellCpuHdmiBackend{
		scanout:      scanBackend,
		scanProvider: scanProvider,
		capProvider:  capProvider,
		limits:       p.limits,
	}, nil
}

func (b *prShellCpuHdmiBackend) opContext() (context.Context, context.CancelFunc) {
	timeout := b.limits.Timeout
	if timeout <= 0 {
		timeout = time.Second
	}
	return context.WithTimeout(context.Background(), timeout)
}

func (b *prShellCpuHdmiBackend) Open() (cpuhdmi.Mapping, error) {
	capSlice, err := b.capProvider.CpuHdmiCaptureSlice(
		cpuhdmi.CaptureWindowOffset,
		cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes,
	)
	if err != nil {
		return cpuhdmi.Mapping{}, err
	}
	scanBytes, orderFn, ok := b.scanProvider.CpuHdmiScanoutArena()
	if !ok || uint64(len(scanBytes)) < uint64(cg.FesDe25ScanoutAllocationBytes) {
		return cpuhdmi.Mapping{}, errors.New("native pr-shell cpuhdmi: persistent scanout arena unavailable")
	}
	b.capSlice = capSlice
	b.scanBytes = scanBytes
	b.order = orderFn
	var m cpuhdmi.Mapping
	for i := 0; i < cpuhdmi.CaptureSlotCount; i++ {
		m.CaptureSlots[i] = uintptr(unsafe.Pointer(&b.capSlice[i*cpuhdmi.CaptureSlotBytes]))
	}
	for i := 0; i < cpuhdmi.ScanoutSlotCount; i++ {
		m.ScanoutSlots[i] = uintptr(unsafe.Pointer(&b.scanBytes[i*cpuhdmi.ScanoutSlotBytes]))
	}
	return m, nil
}

// Close releases only local references. The persistent PR shell retains
// ownership of fes_de25_scanout across persona switches and idle returns.
func (b *prShellCpuHdmiBackend) Close() {
	b.capSlice = nil
	b.scanBytes = nil
	b.order = nil
}

func (b *prShellCpuHdmiBackend) ReadTrailerWord(slot, wordIdx int) uint32 {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || wordIdx < 0 || wordIdx >= 16 {
		return 0
	}
	off := slot*cpuhdmi.CaptureSlotBytes + cpuhdmi.CaptureTrailerOffset + wordIdx*4
	if off+4 > len(b.capSlice) {
		return 0
	}
	v := binary.LittleEndian.Uint32(b.capSlice[off : off+4])
	if b.order != nil {
		b.order()
	}
	return v
}

func (b *prShellCpuHdmiBackend) ReadPalette(slot int, dst *[256]uint32) {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || dst == nil {
		return
	}
	if b.order != nil {
		b.order()
	}
	base := slot*cpuhdmi.CaptureSlotBytes + cpuhdmi.CapturePaletteByteOffset
	if base+256*4 > len(b.capSlice) {
		return
	}
	for i := 0; i < 256; i++ {
		off := base + i*4
		dst[i] = binary.LittleEndian.Uint32(b.capSlice[off : off+4])
	}
}

func (b *prShellCpuHdmiBackend) BackSlot() (uint8, error) {
	return b.scanProvider.BackSlot()
}

func (b *prShellCpuHdmiBackend) PublishScanoutSlot(slot uint8) (cpuhdmi.ScanoutInfo, error) {
	ctx, cancel := b.opContext()
	defer cancel()
	info, err := b.scanout.PublishSlot(ctx, slot)
	if err != nil {
		return cpuhdmi.ScanoutInfo{}, err
	}
	return cpuhdmi.ScanoutInfo{
		DisplayedSequence: info.DisplayedSequence,
		Underflows:        info.Underflows,
		SubmitUS:          info.SubmitUS,
		ScanoutWaitUS:     info.ScanoutWaitUS,
	}, nil
}

func (b *prShellCpuHdmiBackend) PollScanout() (cpuhdmi.ScanoutInfo, error) {
	ctx, cancel := b.opContext()
	defer cancel()
	info, err := b.scanout.PollScanout(ctx)
	if err != nil {
		return cpuhdmi.ScanoutInfo{}, err
	}
	return cpuhdmi.ScanoutInfo{
		DisplayedSequence: info.DisplayedSequence,
		Underflows:        info.Underflows,
		SubmitUS:          info.SubmitUS,
		ScanoutWaitUS:     info.ScanoutWaitUS,
	}, nil
}

func (b *prShellCpuHdmiBackend) SetScanoutCrop(bool) error {
	return cpuhdmi.ErrCropUnsupported
}

func (b *prShellCpuHdmiBackend) RefreshHz() uint32 {
	return scanout.HDMIOutput.Hz()
}

func (b *prShellCpuHdmiBackend) SetPresenterSuppressed(bool) error {
	return nil
}

func (b *prShellCpuHdmiBackend) CleanScanoutRange(int, uintptr) {
	if b.order != nil {
		b.order()
	}
}

func (b *prShellCpuHdmiBackend) WriteFence() {
	if b.order != nil {
		b.order()
	}
}

func (b *prShellCpuHdmiBackend) Now() time.Time {
	return b.limits.Now()
}
