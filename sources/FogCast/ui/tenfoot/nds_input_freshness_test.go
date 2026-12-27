// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func ndsInputFixture(t *testing.T, sequence *atomic.Uint32) *App {
	t.Helper()
	id := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: strings.Repeat("b", 64), Generation: 7}
	b := ndsframe.Binding{Target: "bench", TargetID: "paired", Session: "play", Input: "ab", Runtime: id}
	frames := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if sequence == nil || r.URL.Path != ndsframe.Path || !b.Matches(r.Header) {
			t.Errorf("unexpected request %s", r.URL.Path)
			return nil, hostclient.ErrNDSPenSession
		}
		h := make(http.Header)
		b.SetHeaders(h)
		h.Set("Content-Type", ndsframe.ContentType)
		protocol.SetDisplayFrameHeaders(h, protocol.DisplayFrameMetadata{
			Source: protocol.DisplayFrameSourceRaw, CaptureFormat: "fv56", PixelFormat: protocol.DisplayFramePixelFormatRGB24,
			Width: ndsframe.Width, Height: ndsframe.Height, Sequence: sequence.Load(), CoreID: protocol.NDSCore, PackageID: id.PackageID, Generation: id.Generation,
		})
		return &http.Response{StatusCode: http.StatusOK, Header: h, ContentLength: ndsframe.Bytes, Body: io.NopCloser(bytes.NewReader(make([]byte, ndsframe.Bytes)))}, nil
	})
	client := NewClient("http://bench", &http.Client{Transport: launcherAuthTransport{base: frames, targetID: b.TargetID, token: "test"}})
	a := NewApp(client, 1280, 720)
	a.ctx, a.cancel = context.WithCancel(t.Context())
	t.Cleanup(a.cancel)
	a.gpuParked = true
	a.session = hostclient.SessionResult{
		Target: b.Target, TargetID: b.TargetID, ID: b.Session, State: "active", RuntimeInput: &id,
		Input: &hostclient.SessionInput{State: "attached", SessionID: b.Input},
		CorePackage: &hostclient.SessionCorePackage{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, PackageID: id.PackageID, Generation: id.Generation,
			ABI:              hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1},
			ActiveInterfaces: []hostclient.SessionCoreInterface{{ID: protocol.NDSLoaderInterface, Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.fabric.de25-hps-window", Major: 1}},
		},
	}
	a.kitLeaseHave = true
	a.kitLease = KitLeaseStatus{TargetReachable: true, State: "held", Owner: "fogcast@host", Generation: "same"}
	now := time.Now()
	a.sessionObservedAt, a.healthObservedAt, a.sessionRuntimeInputReportedAt = now, now, now
	a.nds = &ndsPreview{session: a.session, lease: a.kitLease.Generation, screen: a.screen}
	if !a.ndsReadyLocked(now) {
		t.Fatal("DS attachment unavailable")
	}
	return a
}

// Install the input queue without a worker, so a release and the next
// presentation can occur between two worker checks.
func ndsInputQueue(a *App) context.Context {
	ctx, cancel := context.WithCancel(a.ctx)
	a.nds.shown = time.Now()
	a.nds.pen = &ndsStroke{buttons: make(map[remoteinput.Code]uint8), cancel: cancel}
	return ctx
}

func TestNDSReleaseOnExpiredFrame(t *testing.T) {
	a := ndsInputFixture(t, nil)
	ctx := ndsInputQueue(a)
	a.handlePlayHIDScancode(1, "z", 29, true, time.Now())
	if a.nds.pen.buttons[remoteinput.ButtonA] != ndsKeyboard || ctx.Err() != nil {
		t.Fatal("missing initial A hold")
	}
	a.nds.shown = time.Now().Add(-ndsFrameAge)
	a.handlePlayHIDScancode(1, "z", 29, false, time.Now())
	a.nds.shown = time.Now()
	if ctx.Err() == nil {
		t.Fatal("lost release left the old input stream alive")
	}
}

func TestNDSFreshKeyboardAlias(t *testing.T) {
	for _, scenario := range []string{"before presentation", "after cancellation"} {
		t.Run(scenario, func(t *testing.T) {
			a := ndsInputFixture(t, nil)
			if scenario == "before presentation" {
				a.handlePlayHIDScancode(1, "z", 29, true, time.Now())
			} else {
				ctx := ndsInputQueue(a)
				a.handlePlayHIDScancode(1, "z", 29, true, time.Now())
				if a.nds.pen.buttons[remoteinput.ButtonA] != ndsKeyboard {
					t.Fatal("missing initial A hold")
				}
				a.releaseNDSPen(0, true)
				a.runNDSPen(ctx, a.nds, a.nds.pen)
			}
			// Z remains physically held but contributes nothing to this
			// stream. Return also maps to A and must send both edges.
			ndsInputQueue(a)
			a.handlePlayHIDScancode(1, "return", 40, true, time.Now())
			if len(a.nds.pen.pending) != 1 {
				t.Fatal("fresh Return did not press A")
			}
			a.handlePlayHIDScancode(1, "z", 29, false, time.Now())
			if len(a.nds.pen.pending) != 1 {
				t.Fatal("old Z release lifted the active Return press")
			}
			a.handlePlayHIDScancode(1, "return", 40, false, time.Now())
			got := a.nds.pen.pending
			if len(got) != 2 || got[0].button.Code != remoteinput.ButtonA || got[0].button.Action != remoteinput.ActionPress ||
				got[1].button.Code != remoteinput.ButtonA || got[1].button.Action != remoteinput.ActionRelease {
				t.Fatalf("Return was coalesced with an inactive Z hold: %+v", got)
			}
		})
	}
}

func TestNDSRepeatedCaptureDoesNotRefreshInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sequence atomic.Uint32
		a := ndsInputFixture(t, &sequence)
		defer a.cancel()
		go a.runNDSPreview(a.ctx, a.previewGen, a.nds)
		presented := func() bool {
			synctest.Wait()
			s := Snapshot{GPUParked: true, Screen: a.screen, Preview: a.previewSnapshotLocked()}
			a.ndsPresented(s, gpuTexture{src: s.Preview.Image})
			return a.ndsPenReadyLocked(a.nds, time.Now())
		}
		if !presented() {
			t.Fatal("first sequence zero did not arm input")
		}
		// Every poll returns a successful response for the last frame.
		time.Sleep(ndsFrameAge + 100*time.Millisecond)
		if presented() {
			t.Fatal("repeated sequence zero refreshed input")
		}
		sequence.Add(1)
		time.Sleep(200 * time.Millisecond)
		if !presented() {
			t.Fatal("new capture with identical pixels did not rearm input")
		}
	})
}
