// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"fmt"
	stdimage "image"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// Bit 3 in FirmwareBridges ResetMask holds F2SDRAM in reset when set.
const scanoutDataBridgeResetBit uint32 = 8

// Bit 2 in FirmwareBridges ResetMask holds FPGA2SOC in reset when set.
const coherentArenaBridgeResetBit uint32 = 4

type sessionDisplayBackend interface {
	Open(ctx context.Context) (stdimage.Rectangle, error)
	Present(ctx context.Context, frame *stdimage.RGBA, pool *smp.Pool) error
	Close(ctx context.Context) error
}

type programSessionDisplay struct {
	mu      sync.Mutex
	state   protocol.SessionDisplay
	picture stdimage.Rectangle
	direct  sessionDisplayBackend
}

func validateOverlayFrame(frame *stdimage.RGBA) error {
	if frame == nil || frame.Bounds() != stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight) ||
		frame.Stride != cpuhdmi.OutWidth*4 || len(frame.Pix) < cpuhdmi.OutWidth*cpuhdmi.OutHeight*4 {
		return errors.New("native program session display: tightly packed 1280x720 RGBA overlay frame required")
	}
	return nil
}

// convertRGBAToPremultARGB converts a validated 1280x720 tightly packed
// premultiplied RGBA8888 framebuffer into packed ARGB8888 words using smp.Pool
// when available or the scalar fallback otherwise.
func convertRGBAToPremultARGB(pool *smp.Pool, frame *stdimage.RGBA, dst []uint32, rowMask *[cpuhdmi.OutHeight]uint8) (left, right, center bool, err error) {
	if len(dst) < cpuhdmi.OutWidth*cpuhdmi.OutHeight {
		return false, false, false, errors.New("native program session display: destination buffer too small")
	}
	srcPtr := unsafe.Pointer(&frame.Pix[0])
	dstPtr := unsafe.Pointer(&dst[0])
	smp.RegisterCpuHdmiHostBuffer(srcPtr, uintptr(len(frame.Pix)))
	defer smp.UnregisterCpuHdmiHostBuffer(srcPtr)

	if pool != nil {
		left, right, center, err = pool.ConvertRGBAToPremultARGB(
			uintptr(srcPtr), frame.Stride,
			uintptr(dstPtr), cpuhdmi.OutWidth*4,
			rowMask,
		)
	} else {
		var summary [4]uint32
		sumPtr := unsafe.Pointer(&summary[0])
		maskPtr := unsafe.Pointer(&rowMask[0])
		smp.RegisterCpuHdmiHostBuffer(sumPtr, unsafe.Sizeof(summary))
		smp.RegisterCpuHdmiHostBuffer(maskPtr, uintptr(len(rowMask)))
		args := smp.CpuHdmiOverlayConvertArgs{
			Src:        uint64(uintptr(srcPtr)),
			Dst:        uint64(uintptr(dstPtr)),
			SrcStride:  uint64(frame.Stride),
			DstStride:  cpuhdmi.OutWidth * 4,
			RowMaskOut: uint64(uintptr(maskPtr)),
			SummaryOut: uint64(uintptr(sumPtr)),
			Width:      cpuhdmi.OutWidth,
			Height:     cpuhdmi.OutHeight,
		}
		argsPtr := unsafe.Pointer(&args)
		smp.RegisterCpuHdmiHostBuffer(argsPtr, unsafe.Sizeof(args))
		smp.ExecuteCpuHdmiOverlayConvertScalar(&args)
		smp.UnregisterCpuHdmiHostBuffer(argsPtr)
		smp.UnregisterCpuHdmiHostBuffer(sumPtr)
		smp.UnregisterCpuHdmiHostBuffer(maskPtr)
		left = summary[0] != 0
		right = summary[1] != 0
		center = summary[2] != 0
	}
	runtime.KeepAlive(frame.Pix)
	return left, right, center, err
}

func sessionDisplayPictureRect(info computer.SessionDisplayInfo) stdimage.Rectangle {
	if info.PictureWidth == 0 || info.PictureHeight == 0 {
		return stdimage.Rectangle{}
	}
	return stdimage.Rect(
		int(info.PictureLeft),
		int(info.PictureTop),
		int(info.PictureLeft+info.PictureWidth),
		int(info.PictureTop+info.PictureHeight),
	)
}

type de25SessionDisplayBackend struct {
	comp           sessionDisplayEndpoint
	scanBytes      []byte
	scanSess       *scanout.SessionScanout
	scanCfg        scanout.SessionScanoutConfig
	order          func()
	enabledDisplay bool
	rowMask        [cpuhdmi.OutHeight]uint8
}

func (p *programService) scanoutLimits() (now func() time.Time, yield func(), timeout time.Duration, maxPolls uint32) {
	now = p.limits.Now
	yield = p.limits.Yield
	timeout = p.limits.Timeout
	if p != nil && p.menu != nil {
		rl := p.menu.limits.ReaderLimits
		if rl.Now != nil {
			now = rl.Now
		}
		if rl.Yield != nil {
			yield = rl.Yield
		}
		if rl.Timeout > 0 {
			timeout = rl.Timeout
		}
		if rl.MaxPolls > 0 {
			maxPolls = rl.MaxPolls
		}
	}
	return now, yield, timeout, maxPolls
}

func defaultOpenDE25SessionDisplayBackend(_ context.Context, p *programService, view ProgramServiceStatus) (sessionDisplayBackend, error) {
	if p == nil || p.computer == nil || p.closed || p.loader == nil || p.loader.boot == nil {
		return nil, errors.New("native program session display: active core session required")
	}
	if p.computer.port == nil || p.computer.port.want.ResetMask&scanoutDataBridgeResetBit != 0 {
		return nil, errors.New("native program session display: F2SDRAM scanout bridge held in reset")
	}
	boot := p.loader.boot
	if boot.cpu == nil || boot.readerMemoryRegion == nil ||
		uint64(len(boot.readerMemoryRegion.Bytes)) < uint64(cg.FesDe25ScanoutAllocationBytes) ||
		boot.menuMemory.ArenaBytes < uint64(cg.FesDe25ScanoutAllocationBytes) ||
		boot.menuMemory.BusBase == 0 {
		return nil, errors.New("native program session display: scanout memory arena unavailable")
	}
	cpu, ok := boot.cpu.(CPUTransport)
	if !ok {
		return nil, errors.New("native program session display: CPU transport required")
	}
	var orderFn func()
	if boot.readerMemoryRegion.OrderFrameStores != nil {
		rawOrder := boot.readerMemoryRegion.OrderFrameStores
		orderFn = func() { _ = rawOrder() }
	}
	buildID, err := BuildWords(view.Identity.BuildID)
	if err != nil {
		return nil, err
	}
	scanBase := p.loader.control.ArchitecturalLWBase + p.loader.control.BridgeBase + uint64(cg.FesDe25ScanoutPeripheralOffset)
	nowFn, yieldFn, timeout, maxPolls := p.scanoutLimits()
	return &de25SessionDisplayBackend{
		comp:      p.computer.SessionDisplay(),
		scanBytes: boot.readerMemoryRegion.Bytes[:cg.FesDe25ScanoutAllocationBytes],
		order:     orderFn,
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

func (b *de25SessionDisplayBackend) Open(ctx context.Context) (stdimage.Rectangle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var pic stdimage.Rectangle
	if b.comp != nil {
		info, err := b.comp.ReadSessionDisplayInfo(ctx)
		if err != nil {
			_ = b.Close(ctx)
			return stdimage.Rectangle{}, err
		}
		if info.Faulted {
			_ = b.Close(ctx)
			return stdimage.Rectangle{}, errors.New("native program session display: plane faulted")
		}
		pic = sessionDisplayPictureRect(info)
		if !info.Configured {
			if err := b.comp.ConfigureSessionDisplay(ctx); err != nil {
				_ = b.Close(ctx)
				return stdimage.Rectangle{}, err
			}
		}
		if !info.Enabled || info.Quiesced {
			if err := b.comp.EnableSessionDisplay(ctx); err != nil {
				_ = b.Close(ctx)
				return stdimage.Rectangle{}, err
			}
			b.enabledDisplay = true
		}
	}
	sess, err := scanout.OpenSessionScanout(b.scanCfg)
	if err != nil {
		_ = b.Close(ctx)
		return stdimage.Rectangle{}, err
	}
	b.scanSess = sess
	return pic, nil
}

func (b *de25SessionDisplayBackend) Present(ctx context.Context, frame *stdimage.RGBA, pool *smp.Pool) error {
	if err := validateOverlayFrame(frame); err != nil {
		return err
	}
	if b.scanSess == nil {
		return errors.New("native program session display: scanout session not open")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	slot := b.scanSess.BackSlot()
	off := int(slot) * cpuhdmi.ScanoutSlotBytes
	if off+cpuhdmi.OutWidth*cpuhdmi.OutHeight*4 > len(b.scanBytes) {
		return errors.New("native program session display: scanout slot out of range")
	}
	dst := unsafe.Slice((*uint32)(unsafe.Pointer(&b.scanBytes[off])), cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	dstPtr := unsafe.Pointer(&dst[0])
	smp.RegisterCpuHdmiHostBuffer(dstPtr, uintptr(len(dst))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(dstPtr)

	if _, _, _, err := convertRGBAToPremultARGB(pool, frame, dst, &b.rowMask); err != nil {
		return err
	}
	if b.order != nil {
		b.order()
	}
	_, err := b.scanSess.Publish(ctx, slot)
	return err
}

func (b *de25SessionDisplayBackend) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	if b.scanSess != nil {
		err = errors.Join(err, b.scanSess.Stop(ctx))
		b.scanSess = nil
	}
	if b.enabledDisplay && b.comp != nil {
		b.enabledDisplay = false
		_, qErr := b.comp.QuiesceSessionDisplay(ctx)
		err = errors.Join(err, qErr)
	}
	return err
}

func (p *programService) openDirectSessionDisplay(ctx context.Context, view ProgramServiceStatus) (sessionDisplayBackend, stdimage.Rectangle, error) {
	openFn := p.sessionDisplayBackendOpen
	if openFn == nil {
		openFn = defaultOpenDE25SessionDisplayBackend
	}
	backend, err := openFn(ctx, p, view)
	if err != nil {
		return nil, stdimage.Rectangle{}, err
	}
	pic, err := backend.Open(ctx)
	if err != nil {
		_ = backend.Close(ctx)
		return nil, stdimage.Rectangle{}, err
	}
	return backend, pic, nil
}

// SetSessionDisplay opens, focuses, or closes the launcher display plane on
// the active generation, cooperating cleanly with an active CpuHdmi worker.
func (s *ProgramService) SetSessionDisplay(ctx context.Context, target protocol.SessionDisplay, binding protocol.DevelopmentMediaBinding) *protocol.APIError {
	if s == nil || s.state == nil || !target.Valid() || !binding.Valid() || binding.Stream {
		return protocol.SessionDisplayRequestError()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return &protocol.APIError{Code: protocol.CodeBusy, Message: err.Error(), Phase: "admission"}
	}
	defer p.operation.Unlock()

	cps, isPRShell, ok := s.activeCpuHdmiTarget(view, binding)
	if !ok || !protocol.SessionDisplayCapable(cps) {
		return protocol.SessionDisplayIdentityError()
	}

	p.cpuHdmi.mu.Lock()
	w := p.cpuHdmi.worker
	cpuHdmiRunning := w != nil && w.Status().State == "running"
	sess := p.cpuHdmi.slotSess
	hasCustomPresenter := sess != nil && sess.HasCustomPresenter()
	p.sessionDisplay.mu.Lock()
	if cpuHdmiRunning || hasCustomPresenter {
		if !isPRShell && p.sessionDisplay.picture.Empty() && p.computer != nil && !p.closed {
			if sd := p.computer.SessionDisplay(); sd != nil {
				if info, iErr := sd.ReadSessionDisplayInfo(ctx); iErr == nil {
					p.sessionDisplay.picture = sessionDisplayPictureRect(info)
				}
			}
		}
		p.sessionDisplay.state = target
		if !target.Visible {
			p.cpuHdmi.forgetOverlayLocked()
			if w != nil {
				w.SetOverlay(nil)
			}
			if hasCustomPresenter {
				_ = sess.SetPresenterOverlay(nil)
			}
		}
		p.sessionDisplay.mu.Unlock()
		p.cpuHdmi.mu.Unlock()
		if target == protocol.SessionDisplayFocused && p.ndsLoader != nil {
			_ = p.ndsLoader.SetTouch(0, 0, false)
		}
		return nil
	}

	if isPRShell {
		if target.Visible {
			p.sessionDisplay.mu.Unlock()
			p.cpuHdmi.mu.Unlock()
			return &protocol.APIError{
				Code:    protocol.CodeUnavailable,
				Message: "PR-shell session display requires active CPU-HDMI worker",
				Phase:   "display",
			}
		}
		p.sessionDisplay.state = protocol.SessionDisplayClosed
		p.cpuHdmi.forgetOverlayLocked()
		if w != nil {
			w.SetOverlay(nil)
		}
		p.sessionDisplay.mu.Unlock()
		p.cpuHdmi.mu.Unlock()
		return nil
	}

	var apiErr *protocol.APIError
	if target.Visible {
		if p.sessionDisplay.direct == nil {
			backend, pic, bErr := p.openDirectSessionDisplay(ctx, view)
			if bErr != nil {
				apiErr = &protocol.APIError{Code: protocol.CodeUnavailable, Message: bErr.Error(), Phase: "display"}
			} else {
				p.sessionDisplay.direct = backend
				p.sessionDisplay.picture = pic
				p.sessionDisplay.state = target
			}
		} else {
			p.sessionDisplay.state = target
		}
	} else {
		var closeErr error
		if p.sessionDisplay.direct != nil {
			closeErr = p.sessionDisplay.direct.Close(ctx)
			p.sessionDisplay.direct = nil
		}
		p.sessionDisplay.state = protocol.SessionDisplayClosed
		if closeErr != nil {
			apiErr = &protocol.APIError{Code: protocol.CodeUnavailable, Message: closeErr.Error(), Phase: "display"}
		}
	}
	p.sessionDisplay.mu.Unlock()
	p.cpuHdmi.mu.Unlock()
	if apiErr == nil && target == protocol.SessionDisplayFocused && p.ndsLoader != nil {
		_ = p.ndsLoader.SetTouch(0, 0, false)
	}
	if apiErr != nil {
		fmt.Printf("FES_NATIVE_SESSION_DISPLAY_ERR visible=%t focus=%s code=%s err=%s\n", target.Visible, target.Focus, apiErr.Code, apiErr.Message)
	}
	return apiErr
}

// ProgrammingPicture is available only on a running, resizable capture
// path. Direct FPGA scanout cannot reserve space below the guest picture.
func (s *ProgramService) ProgrammingPicture(coreID, packageID string, generation uint64) stdimage.Rectangle {
	v := s.Status()
	if v.State == ProgramRunning && v.Identity.CoreID == coreID && v.Identity.PackageID == packageID && v.Generation == generation {
		if _, ok := s.state.activeCpuHdmiConfig(); ok {
			return cpuhdmi.ProgrammingPicture(coreID)
		}
	}
	return stdimage.Rectangle{}
}

// PresentSessionDisplay submits a 1280x720 RGBA8888 Tenfoot UI frame to either
// the active CpuHdmi worker (as a software-composited overlay) or the direct
// FPGA session-display scanout plane.
func (s *ProgramService) PresentSessionDisplay(ctx context.Context, frame *stdimage.RGBA, revision uint64, dock tenfoot.ProgrammingKeyboard) error {
	if s == nil || s.state == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	p := s.state
	p.cpuHdmi.mu.Lock()
	w := p.cpuHdmi.worker
	running := w != nil && w.Status().State == "running"
	sess := p.cpuHdmi.slotSess
	hasCustomPresenter := sess != nil && sess.HasCustomPresenter()
	p.sessionDisplay.mu.Lock()
	display, direct := p.sessionDisplay.state, p.sessionDisplay.direct
	p.sessionDisplay.mu.Unlock()
	if hasCustomPresenter && !running {
		defer p.cpuHdmi.mu.Unlock()
		if !display.Visible {
			_ = sess.SetPresenterOverlay(nil)
			return nil
		}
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
		left, right, center, err := convertRGBAToPremultARGB(p.workerPool, frame, dst, &p.cpuHdmi.overlayMask)
		if err != nil {
			return err
		}
		if !left && !right && !center {
			_ = sess.SetPresenterOverlay(nil)
			return nil
		}
		ov := &smp.AppPresenterOverlay{
			Pixels:            uintptr(unsafe.Pointer(&dst[0])),
			StrideWords:       cpuhdmi.OutWidth,
			LeftNonEmpty:      left,
			RightNonEmpty:     right,
			CenterNonEmpty:    center,
			RowCenterNonEmpty: p.cpuHdmi.overlayMask,
			Focused:           display == protocol.SessionDisplayFocused,
			PictureWidth:      cpuhdmi.OutWidth,
			PictureHeight:     cpuhdmi.OutHeight,
		}
		return sess.SetPresenterOverlay(ov)
	}
	if running {
		defer p.cpuHdmi.mu.Unlock()
		if !display.Visible {
			if p.cpuHdmi.hasOverlay && !p.cpuHdmi.loadingOverlayShown {
				p.cpuHdmi.forgetOverlayLocked()
				w.SetOverlay(nil)
			}
			return nil
		}
		var picture stdimage.Rectangle
		if dock.Machine != "" {
			// A completed frame can outlive a session or focus transition.
			v := s.Status()
			picture = cpuhdmi.ProgrammingPicture(v.Identity.CoreID)
			if display != protocol.SessionDisplayShown || picture.Empty() || v.State != ProgramRunning ||
				v.Identity.CoreID != "fes."+dock.Machine || v.Identity.PackageID != dock.PackageID || v.Generation != dock.Generation {
				return nil
			}
		}
		// Avoid converting and publishing 720p on every idle input poll.
		if revision != 0 && p.cpuHdmi.hasOverlay && p.cpuHdmi.lastRevision == revision && p.cpuHdmi.lastView.Picture == picture {
			return nil
		}
		if err := p.presentOverlayLocked(frame, picture); err != nil {
			return err
		}
		p.cpuHdmi.loadingOverlayShown = false
		p.cpuHdmi.lastRevision = revision
		return nil
	}
	p.cpuHdmi.mu.Unlock()

	if dock.Machine != "" || !display.Visible || direct == nil {
		return nil
	}
	p.sessionDisplay.mu.Lock()
	defer p.sessionDisplay.mu.Unlock()
	if !p.sessionDisplay.state.Visible || p.sessionDisplay.direct == nil {
		return nil
	}
	return p.sessionDisplay.direct.Present(ctx, frame, p.workerPool)
}

func (p *programService) resetSessionDisplayState() {
	p.clearLoadingPicture()
	p.sessionDisplay.mu.Lock()
	p.sessionDisplay.state = protocol.SessionDisplayClosed
	p.sessionDisplay.picture = stdimage.Rectangle{}
	p.sessionDisplay.mu.Unlock()
}

// SessionDisplay returns the current launcher session-display plane state.
func (s *ProgramService) SessionDisplay() protocol.SessionDisplay {
	if s == nil || s.state == nil {
		return protocol.SessionDisplayClosed
	}
	p := s.state
	p.sessionDisplay.mu.Lock()
	defer p.sessionDisplay.mu.Unlock()
	return p.sessionDisplay.state
}

// SessionDisplayFocused reports whether the launcher display plane currently holds input focus.
func (s *ProgramService) SessionDisplayFocused() bool {
	return s.SessionDisplay() == protocol.SessionDisplayFocused
}

// SessionDisplayPicture returns the active machine picture rectangle reported by
// the CPU-HDMI compositor when running, or the FPGA runtime otherwise.
func (s *ProgramService) SessionDisplayPicture() stdimage.Rectangle {
	if s == nil || s.state == nil {
		return stdimage.Rectangle{}
	}
	p := s.state
	p.cpuHdmi.mu.Lock()
	w := p.cpuHdmi.worker
	running := w != nil && w.Status().State == "running"
	p.cpuHdmi.mu.Unlock()
	if running {
		return w.Picture()
	}
	p.sessionDisplay.mu.Lock()
	defer p.sessionDisplay.mu.Unlock()
	return p.sessionDisplay.picture
}

func (p *programService) stopSessionDisplay(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.sessionDisplay.mu.Lock()
	direct := p.sessionDisplay.direct
	p.sessionDisplay.direct = nil
	p.sessionDisplay.state = protocol.SessionDisplayClosed
	p.sessionDisplay.picture = stdimage.Rectangle{}
	p.sessionDisplay.mu.Unlock()
	if direct != nil {
		return direct.Close(ctx)
	}
	return nil
}

// SetSessionDisplay opens, focuses, or closes the launcher display plane on the
// active core generation for HTTP POST /v1/session/display requests.
func (t controllableProgramTarget) SetSessionDisplay(ctx context.Context, display protocol.SessionDisplay, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if t.backend == nil || t.service == nil {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native backend is unavailable"}
	}
	if err := t.backend.lockOperation(ctx); err != nil {
		return t.Status(), apiBusyOrLockError(err)
	}
	defer t.backend.unlockAndPublish()

	v := t.service.Status()
	if v.Owner != t.owner {
		return t.Status(), &protocol.APIError{Code: protocol.CodeUnavailable, Message: "native boot ownership unavailable"}
	}
	st := t.Status()
	if !binding.MatchesSessionDisplay(st) {
		return st, protocol.SessionDisplayIdentityError()
	}
	if apiErr := t.service.SetSessionDisplay(ctx, display, binding); apiErr != nil {
		return t.Status(), apiErr
	}
	return t.Status(), nil
}
