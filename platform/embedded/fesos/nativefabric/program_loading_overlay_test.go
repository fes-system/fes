// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	stdimage "image"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func testLoadingDesc(capture, blobStream bool) corepackage.Descriptor {
	var ifaces []corepackage.Interface
	if capture {
		ifaces = append(ifaces, corepackage.Interface{ID: "fes.capture.de25-native", Major: 1})
	}
	if blobStream {
		ifaces = append(ifaces, corepackage.Interface{ID: protocol.MediaStreamInterface().ID, Major: 1})
	}
	return corepackage.Descriptor{Interfaces: ifaces}
}

func makeSolidMenuFrame(r, g, b, a uint8) *stdimage.RGBA {
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = r
		img.Pix[i+1] = g
		img.Pix[i+2] = b
		img.Pix[i+3] = a
	}
	return img
}

func TestKeepLoadingPictureRequiresBothInterfacesAndNonBlackFrame(t *testing.T) {
	p := &programService{}
	colorFrame := makeSolidMenuFrame(10, 20, 30, 0x00)
	p.recordLoadingMenuFrame(colorFrame)

	// Missing blob-stream -> discarded.
	p.keepLoadingPicture(testLoadingDesc(true, false))
	if p.loadingPicture != nil {
		t.Fatal("expected nil loadingPicture without fes.media.blob-stream")
	}

	// Missing capture -> discarded.
	p.keepLoadingPicture(testLoadingDesc(false, true))
	if p.loadingPicture != nil {
		t.Fatal("expected nil loadingPicture without fes.capture.de25-native")
	}

	// All-black frame -> discarded.
	p.recordLoadingMenuFrame(makeSolidMenuFrame(0, 0, 0, 0xff))
	p.keepLoadingPicture(testLoadingDesc(true, true))
	if p.loadingPicture != nil {
		t.Fatal("expected nil loadingPicture for all-black menu frame")
	}

	// Both interfaces + non-black frame -> opaque copy saved.
	p.recordLoadingMenuFrame(colorFrame)
	p.keepLoadingPicture(testLoadingDesc(true, true))
	if p.loadingPicture == nil {
		t.Fatal("expected loadingPicture to be retained")
	}
	if p.loadingPicture.Pix[0] != 10 || p.loadingPicture.Pix[1] != 20 || p.loadingPicture.Pix[2] != 30 || p.loadingPicture.Pix[3] != 0xff {
		t.Fatalf("expected opaque pixel copy (10,20,30,255), got (%d,%d,%d,%d)",
			p.loadingPicture.Pix[0], p.loadingPicture.Pix[1], p.loadingPicture.Pix[2], p.loadingPicture.Pix[3])
	}
	// Mutating source frame after capture does not affect retained copy.
	colorFrame.Pix[0] = 99
	if p.loadingPicture.Pix[0] != 10 {
		t.Fatalf("loadingPicture aliased source frame: got R=%d", p.loadingPicture.Pix[0])
	}
}

func TestLoadingPictureLifecycleAndTakeover(t *testing.T) {
	ctx := context.Background()
	backend := newTestCaptureBackend(t)
	worker := cpuhdmi.NewWorker(nil, backend)
	cfg := cpuhdmi.DefaultConfig()
	cfg.PollUS = 500
	if err := worker.Start(ctx, cfg); err != nil {
		t.Fatalf("worker.Start: %v", err)
	}
	defer func() { _ = worker.Stop(ctx) }()

	p := &programService{
		cpuHdmi: programCpuHdmi{worker: worker},
	}
	svc := &ProgramService{state: p}
	p.recordLoadingMenuFrame(makeSolidMenuFrame(20, 40, 60, 0x80))
	p.keepLoadingPicture(testLoadingDesc(true, true))

	// First call publishes the overlay.
	if !svc.showLoadingPicture(ctx) {
		t.Fatal("expected showLoadingPicture to return true")
	}
	if !p.cpuHdmi.hasOverlay || !p.cpuHdmi.loadingOverlayShown {
		t.Fatalf("expected overlay active and marked loadingOverlayShown, got has=%v loading=%v",
			p.cpuHdmi.hasOverlay, p.cpuHdmi.loadingOverlayShown)
	}
	// Second call is a no-op (only first stream gets the loading box).
	if svc.showLoadingPicture(ctx) {
		t.Fatal("expected second showLoadingPicture to return false")
	}

	// Idle menu PresentSessionDisplay with display.Visible == false must NOT erase loading overlay.
	if err := svc.PresentSessionDisplay(ctx, nil, 0, tenfoot.ProgrammingKeyboard{}); err != nil {
		t.Fatalf("PresentSessionDisplay(hidden): %v", err)
	}
	if !p.cpuHdmi.hasOverlay || !p.cpuHdmi.loadingOverlayShown {
		t.Fatal("hidden PresentSessionDisplay erased loading overlay")
	}

	// hideLoadingPicture clears the loading overlay.
	svc.hideLoadingPicture()
	if p.cpuHdmi.hasOverlay || p.cpuHdmi.loadingOverlayShown {
		t.Fatalf("hideLoadingPicture did not clear overlay: has=%v loading=%v",
			p.cpuHdmi.hasOverlay, p.cpuHdmi.loadingOverlayShown)
	}

	// If a real session-display overlay takes over, hideLoadingPicture must preserve it.
	p.recordLoadingMenuFrame(makeSolidMenuFrame(20, 40, 60, 0xff))
	p.keepLoadingPicture(testLoadingDesc(true, true))
	if !svc.showLoadingPicture(ctx) {
		t.Fatal("expected second cycle showLoadingPicture to return true")
	}
	p.sessionDisplay.state = protocol.SessionDisplayShown
	if err := svc.PresentSessionDisplay(ctx, makeSolidMenuFrame(5, 5, 5, 0xff), 1, tenfoot.ProgrammingKeyboard{}); err != nil {
		t.Fatalf("PresentSessionDisplay(shown): %v", err)
	}
	if p.cpuHdmi.loadingOverlayShown || !p.cpuHdmi.hasOverlay {
		t.Fatalf("expected real overlay takeover, got has=%v loading=%v",
			p.cpuHdmi.hasOverlay, p.cpuHdmi.loadingOverlayShown)
	}
	svc.hideLoadingPicture()
	if !p.cpuHdmi.hasOverlay {
		t.Fatal("hideLoadingPicture cleared a real Tenfoot session-display overlay")
	}
}

func TestShowLoadingPictureStartsStoppedCpuHdmiWorker(t *testing.T) {
	ctx := context.Background()
	opened := 0
	p := &programService{
		view: ProgramServiceStatus{State: ProgramRunning},
		cpuHdmiBackendOpen: func(_ context.Context, _ *programService, _ ProgramServiceStatus) (cpuhdmi.Backend, error) {
			opened++
			return newTestCaptureBackend(t), nil
		},
	}
	svc := &ProgramService{state: p}
	p.recordLoadingMenuFrame(makeSolidMenuFrame(30, 50, 70, 0x80))
	p.keepLoadingPicture(testLoadingDesc(true, true))

	if !svc.showLoadingPicture(ctx) {
		t.Fatal("expected showLoadingPicture to start CPU HDMI worker and publish loading overlay")
	}
	defer func() {
		if p.cpuHdmi.worker != nil {
			_ = p.cpuHdmi.worker.Stop(ctx)
		}
	}()
	if opened != 1 || p.cpuHdmi.worker == nil || p.cpuHdmi.worker.Status().State != "running" {
		t.Fatalf("expected worker started once, opened=%d worker=%v", opened, p.cpuHdmi.worker)
	}
	if !p.cpuHdmi.hasOverlay || !p.cpuHdmi.loadingOverlayShown {
		t.Fatalf("expected loading overlay active, has=%v loading=%v",
			p.cpuHdmi.hasOverlay, p.cpuHdmi.loadingOverlayShown)
	}
	svc.hideLoadingPicture()
	if p.cpuHdmi.hasOverlay || p.cpuHdmi.loadingOverlayShown {
		t.Fatalf("expected loading overlay cleared, has=%v loading=%v",
			p.cpuHdmi.hasOverlay, p.cpuHdmi.loadingOverlayShown)
	}
}
