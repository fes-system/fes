// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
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

// A sleeping machine stops publishing FV56 frames until the lid opens.
// A stale picture can sustain a confirmed close but cannot start input.
func TestNDSSleepLid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sequence atomic.Uint32
		a := ndsInputFixture(t, &sequence)
		defer a.cancel()
		a.session.CoreKeyboardHID = true
		a.nds.session = a.session
		frames := a.client.PreviewHTTPClient()
		var reports []remoteinput.Event
		closed := false
		requests := 0
		a.client = NewClient("http://bench", &http.Client{Transport: launcherAuthTransport{targetID: "paired", token: "test", base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == ndsframe.Path {
				return frames.Do(r)
			}
			requests++
			resp, start := io.Pipe()
			go func() {
				defer start.Close()
				defer r.Body.Close()
				fmt.Fprintln(start, `{"ready":true,"receipts":true,"session_id":"ab"}`)
				decoder := json.NewDecoder(r.Body)
				for {
					var item struct {
						Sequence int
						Event    remoteinput.Event
					}
					if decoder.Decode(&item) != nil {
						closed = true
						return
					}
					if item.Sequence == 0 {
						continue
					}
					reports = append(reports, item.Event)
					fmt.Fprintf(start, "{\"sequence\":%d,\"status\":\"accepted\"}\n", item.Sequence)
				}
			}()
			return &http.Response{StatusCode: 200, Body: resp}, nil
		})}})
		go a.runNDSPreview(a.ctx, a.previewGen, a.nds)
		show := func() {
			synctest.Wait()
			now := time.Now()
			a.healthObservedAt, a.sessionObservedAt, a.sessionRuntimeInputReportedAt = now, now, now
			snap := Snapshot{GPUParked: true, Screen: a.screen, Preview: a.previewSnapshotLocked()}
			a.ndsPresented(snap, gpuTexture{src: snap.Preview.Image})
		}
		show()
		a.handlePlayHIDScancode(1, "l", 15, true, time.Now())
		for i := 0; i < 8; i++ {
			time.Sleep(300 * time.Millisecond)
			show()
		}
		down, _ := hidkeys.Event(15, true)
		up, _ := hidkeys.Event(15, false)
		if closed || len(reports) != 1 || reports[0] != down || a.ndsPenReadyLocked(a.nds, time.Now()) {
			t.Fatalf("sleep released the lid or armed stale input: closed=%v %+v", closed, reports)
		}
		a.handlePlayHIDScancode(1, "m", 16, true, time.Now())
		a.handlePlayHIDScancode(1, "l", 15, true, time.Now())
		r := ndsLCDs(a.screen)
		a.ndsPointer(1, r.Min.X, r.Max.Y-1, true, true)
		a.ndsButtonsLocked([]remoteinput.Event{remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionPress)})
		time.Sleep(320 * time.Millisecond)
		show()
		if closed || len(reports) != 1 {
			t.Fatal("stale input escaped", closed, reports)
		}
		a.handlePlayHIDScancode(1, "l", 15, false, time.Now())
		time.Sleep(320 * time.Millisecond)
		show()
		if !closed || requests != 1 || len(reports) != 2 || reports[1] != up {
			t.Fatalf("lost lid release or reopened input: closed=%v streams=%d %+v", closed, requests, reports)
		}
		sequence.Add(1)
		time.Sleep(200 * time.Millisecond)
		show()
		if !a.ndsPenReadyLocked(a.nds, time.Now()) {
			t.Fatal("wake did not restore input")
		}
	})
}

// Delay the first lift receipt independently of when the user lets go.
type ndsInputRecord struct {
	streams [][]remoteinput.Event
	times   []time.Time
}

func ndsDelayLift(a *App, receipt <-chan struct{}, dropLift bool) *ndsInputRecord {
	record := new(ndsInputRecord)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		id := len(record.streams)
		record.streams = append(record.streams, nil)
		reader, writer := io.Pipe()
		go func() {
			defer r.Body.Close()
			defer writer.Close()
			fmt.Fprintln(writer, `{"ready":true,"receipts":true,"session_id":"ab"}`)
			decoder := json.NewDecoder(r.Body)
			for {
				var msg struct {
					Sequence int
					Event    remoteinput.Event
				}
				if decoder.Decode(&msg) != nil {
					return
				}
				// These short streams should need no keepalives.
				if msg.Sequence == 0 {
					return
				}
				record.streams[id] = append(record.streams[id], msg.Event)
				record.times = append(record.times, time.Now())
				if id == 0 && msg.Event.Kind == remoteinput.KindNDSTouch && msg.Event.Code == 0 {
					select {
					case <-receipt:
					case <-r.Context().Done():
						return
					}
					if dropLift {
						return
					}
				}
				fmt.Fprintf(writer, "{\"sequence\":%d,\"status\":\"accepted\"}\n", msg.Sequence)
			}
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: reader}, nil
	})
	a.client = NewClient("http://bench", &http.Client{Transport: launcherAuthTransport{targetID: "paired", token: "test", base: transport}})
	return record
}

func TestNDSQuickTaps(t *testing.T) {
	for _, loseFocus := range []bool{false, true} {
		t.Run(fmt.Sprintf("focus-lost=%v", loseFocus), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := ndsInputFixture(t, nil)
				defer a.cancel()
				receipt := make(chan struct{})
				record := ndsDelayLift(a, receipt, false)
				a.nds.shown = time.Now()
				r := ndsLCDs(a.screen)
				tap := func(x int) {
					for _, down := range []bool{true, false} {
						if !a.ndsPointer(1, x, r.Max.Y-1, true, down) {
							t.Fatal("tap rejected")
						}
					}
				}
				tap(r.Min.X)
				time.Sleep(15 * time.Millisecond)
				tap(r.Max.X - 1)
				time.Sleep(80 * time.Millisecond)
				synctest.Wait()
				if len(record.times) != 2 || len(record.streams) != 1 {
					t.Fatal("second press overtook lift", record.streams)
				}
				if record.times[1].Sub(record.times[0]) < 50*time.Millisecond {
					t.Fatal("first tap too short")
				}
				close(receipt)
				lifted := time.Now()
				if loseFocus {
					time.Sleep(10 * time.Millisecond)
					a.releaseNDSPen(0, true)
				}
				time.Sleep(260 * time.Millisecond)
				synctest.Wait()
				if a.nds.pen != nil || a.nds.failed || len(record.streams) != 1 {
					t.Fatal("stream did not drain", record.streams)
				}
				events := record.streams[0]
				if loseFocus {
					if len(events) != 2 {
						t.Fatal("queued tap survived focus loss", events)
					}
					return
				}
				if len(events) != 4 || events[0].Code != 1 || events[1].Code != 0 || events[2].Code != 1 || events[3].Code != 0 || events[0].Value == events[2].Value {
					t.Fatal("wrong taps", events)
				}
				if gap := record.times[2].Sub(lifted); gap < 20*time.Millisecond || gap >= 40*time.Millisecond {
					t.Fatalf("next press sent %s after lift receipt", gap)
				}
				if record.times[3].Sub(record.times[2]) < 50*time.Millisecond {
					t.Fatal("second tap too short")
				}
			})
		})
	}
}

// A focus round-trip can finish before the host acknowledges the previous
// pen's lift. Keep the same preview and delay the receipt on the wire.
func TestNDSInputDuringCanceledLift(t *testing.T) {
	for _, scenario := range []string{"resume", "focus lost again", "lease changed", "input replaced", "missing receipt"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := ndsInputFixture(t, nil)
				defer a.cancel()
				receipt := make(chan struct{})
				record := ndsDelayLift(a, receipt, scenario == "missing receipt")
				a.nds.shown = time.Now()
				r := ndsLCDs(a.screen)
				a.handlePlayHIDScancode(1, "z", 29, true, time.Now())
				a.ndsPointer(1, r.Min.X, r.Min.Y+r.Dy()/2, true, true)
				time.Sleep(20 * time.Millisecond)
				synctest.Wait()
				a.mu.Lock()
				a.ndsUnfocused = true
				a.mu.Unlock()
				a.releaseNDSPen(0, true)
				synctest.Wait()
				down := remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionPress)
				lift := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute}
				touch := lift
				touch.Code, touch.Value = 1, 400|360<<16
				if len(record.streams) != 1 || !slices.Equal(record.streams[0], []remoteinput.Event{down, touch, lift}) {
					t.Fatalf("expected a pending lift, got %+v", record.streams)
				}
				a.mu.Lock()
				a.ndsUnfocused = false
				a.mu.Unlock()
				// Queue the pen first so button spacing cannot mask a
				// missing release interval during a stream handover.
				a.ndsPointer(2, r.Min.X+r.Dx()/2, r.Max.Y-r.Dy()/4, true, true)
				// Return and Z contribute to A. The old Z release must not
				// lift the new Return press or mask either of its edges.
				a.handlePlayHIDScancode(1, "return", 40, true, time.Now())
				a.handlePlayHIDScancode(1, "z", 29, false, time.Now())
				a.handlePlayHIDScancode(1, "return", 40, false, time.Now())
				pad := []remoteinput.Event{
					remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionPress),
					remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionRelease),
				}
				a.mu.Lock()
				a.ndsButtonsLocked(pad)
				a.mu.Unlock()
				a.ndsPointer(2, r.Min.X+r.Dx()/2, r.Max.Y-r.Dy()/4, true, false)
				time.Sleep(180 * time.Millisecond)
				synctest.Wait()
				if len(record.streams) != 1 || len(record.streams[0]) != 3 {
					t.Fatalf("input overtook the final lift: %+v", record.streams)
				}
				switch scenario {
				case "focus lost again":
					a.releaseNDSPen(0, true)
				case "lease changed":
					a.mu.Lock()
					a.kitLease.Generation = "replacement"
					a.mu.Unlock()
				case "input replaced":
					a.mu.Lock()
					a.session.Input = &hostclient.SessionInput{State: "attached", SessionID: "ac"}
					a.mu.Unlock()
				}
				close(receipt)
				lifted := time.Now()
				time.Sleep(400 * time.Millisecond)
				synctest.Wait()
				if scenario != "resume" {
					if len(record.streams) != 1 || a.nds.pen != nil {
						t.Fatalf("unexpected successor after %s: %+v", scenario, record.streams)
					}
					return
				}
				touch.Value = 640 | 540<<16
				want := []remoteinput.Event{touch, down, remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionRelease), pad[0], pad[1], lift}
				if len(record.streams) != 2 || !slices.Equal(record.streams[1], want) || a.nds.pen != nil || a.nds.failed {
					t.Fatalf("fresh input lost or duplicated: got %+v, want successor %+v", record.streams, want)
				}
				if gap := record.times[len(record.streams[0])].Sub(lifted); gap < 20*time.Millisecond || gap >= 40*time.Millisecond {
					t.Errorf("fresh stream hid final lift after %s", gap)
				}
			})
		})
	}
}

// Buttons can arrive while a stroke is being acknowledged. The launcher
// must preserve their edges even if the entire chord is already queued.
func TestNDSQueuedButtons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := ndsInputFixture(t, nil)
		defer a.cancel()
		a.nds.shown = time.Now()
		record := ndsDelayLift(a, nil, false)
		down := remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionPress)
		up := remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionRelease)
		b := remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionPress)
		events := []remoteinput.Event{down, b, up, down, up, remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionRelease)}
		a.mu.Lock()
		a.ndsButtonsLocked(events)
		a.mu.Unlock()
		time.Sleep(260 * time.Millisecond)
		synctest.Wait()
		if a.nds.pen != nil || a.nds.failed || len(record.streams) != 1 || !slices.Equal(record.streams[0], events) {
			t.Fatal("wrong button sequence", record.streams)
		}
		if !record.times[0].Equal(record.times[1]) {
			t.Fatal("presses on distinct buttons were delayed")
		}
		last := record.times[0]
		for _, edge := range record.times[2:5] {
			if elapsed := edge.Sub(last); elapsed < 20*time.Millisecond || elapsed >= 40*time.Millisecond {
				t.Fatalf("A changed again after %s", elapsed)
			}
			last = edge
		}
	})
}
