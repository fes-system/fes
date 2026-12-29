// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestNDSPanelGeometry(t *testing.T) {
	for _, s := range []Screen{
		{Width: 1280, Height: 720, HeaderHeight: 116, Safe: SafeArea{65, 38, 65, 38}},
		{Width: 1057, Height: 651, HeaderHeight: 80},
		{Width: 1920, Height: 1080, Safe: SafeArea{103, 40, 47, 51}},
	} {
		r := ndsLCDs(s)
		if r.Empty() || r.Dx()*3 != r.Dy()*2 || r.Min.X < s.contentLeft()+404 || r.Min.Y < s.contentTop() || r.Max.X > s.Width-s.Safe.Right || r.Max.Y > s.Height-s.Safe.Bottom {
			t.Fatal(s, r)
		}
		for y := r.Min.Y - 1; y <= r.Max.Y; y++ {
			for x := r.Min.X - 1; x <= r.Max.X; x++ {
				p, ok := ndsPosition(s, x, y)
				expected := image.Pt((x-r.Min.X)*256/r.Dx(), (y-r.Min.Y)*384/r.Dy()-192)
				inside := image.Pt(x, y).In(r) && expected.Y >= 0
				if ok != inside || ok && expected != p {
					t.Fatal(s, p, x, y, ok)
				}
			}
		}
	}
	if r := ndsLCDs(Screen{Width: 300, Height: 150}); !r.Empty() {
		t.Fatal(r)
	}
}

func TestNDSPairedKeyboardStop(t *testing.T) {
	a := NewApp(NewClient("http://localhost", launcherHTTPClient("pen-only", "paired")), 1280, 720)
	a.session = hostclient.SessionResult{
		Target: "bench", TargetID: "paired", State: "active", System: "fpga",
		CoreKeyboardHID: true,
		Input:           &hostclient.SessionInput{State: "attached"},
		CorePackage: &hostclient.SessionCorePackage{
			CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile,
			ABI: hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1},
			ActiveInterfaces: []hostclient.SessionCoreInterface{
				{ID: protocol.NDSLoaderInterface, Major: 1},
				{ID: "fes.memory.hps-ddr", Major: 1},
				{ID: "fes.fabric.de25-hps-window", Major: 1},
			},
		},
	}
	// Queue the bound Stop as if the previous input were still in flight.
	a.inputBusy = true
	if a.ForwardsCoreKeyboard() || !a.HandlePlayHIDScancode("backspace", 0x2a, true, time.Now()) ||
		!a.stopQueued || !a.stopCaptured || !a.stopExpected.CoreKeyboardHID {
		t.Fatal("paired DS Backspace should stop the negotiated HID session")
	}
}

func TestNDSPairedPlayMatchesInterfacesNotCoreID(t *testing.T) {
	a := NewApp(NewClient("http://localhost", launcherHTTPClient("pen-only", "paired")), 1280, 720)
	play := hostclient.SessionResult{
		State: "active",
		CorePackage: &hostclient.SessionCorePackage{
			CoreID: "org.custom-nds", ProgrammingProfile: protocol.NDSProfile,
			ABI: hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1},
			ActiveInterfaces: []hostclient.SessionCoreInterface{
				{ID: protocol.NDSLoaderInterface, Major: 1},
				{ID: "fes.memory.hps-ddr", Major: 1},
				{ID: "fes.fabric.de25-hps-window", Major: 1},
			},
		},
	}
	if !a.pairedDSPlayLocked(play) {
		t.Fatal("expected alternate core ID with DS interfaces accepted")
	}
	play.CorePackage.ActiveInterfaces = nil
	if a.pairedDSPlayLocked(play) {
		t.Fatal("expected package without DS interfaces rejected")
	}
}

func TestNDSPairedStroke(t *testing.T) {
	id := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: strings.Repeat("1", 64), Generation: 17}
	binding := ndsframe.Binding{Target: "bench", TargetID: "paired", Session: "game", Input: "ab", Runtime: id}
	events := make(chan remoteinput.Event, 16)
	var opens atomic.Int32
	var sequence atomic.Uint32
	rebound := make(chan struct{}, 1)
	next := binding
	next.Input = "ac"
	ping := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pen-only" || r.Header.Get("X-FogCast-Target-ID") != binding.TargetID {
			t.Error("wrong pairing")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case ndsframe.Path:
			if next.Matches(r.Header) {
				select {
				case rebound <- struct{}{}:
				default:
				}
				w.WriteHeader(http.StatusConflict)
				return
			}
			if !binding.Matches(r.Header) {
				t.Error("frame escaped session")
				w.WriteHeader(409)
				return
			}
			binding.SetHeaders(w.Header())
			protocol.SetDisplayFrameHeaders(w.Header(), protocol.DisplayFrameMetadata{
				Source: protocol.DisplayFrameSourceRaw, CaptureFormat: "fv56", PixelFormat: protocol.DisplayFramePixelFormatRGB24,
				Width: 256, Height: 384, Sequence: sequence.Add(1), CoreID: protocol.NDSCore, PackageID: id.PackageID, Generation: id.Generation,
			})
			w.Header().Set("Content-Length", strconv.Itoa(ndsframe.Bytes))
			w.Header().Set("Content-Type", ndsframe.ContentType)
			pixels := make([]byte, ndsframe.Bytes)
			for i := 0; i < len(pixels)/2; i += 3 {
				pixels[i+1] = 119
				pixels[len(pixels)/2+i] = 153
			}
			w.Write(pixels)
		case "/api/v1/launcher/input":
			if r.Method != "POST" || r.URL.Query().Get("receipts") != "1" || r.URL.Query().Get("session_id") != binding.Input {
				t.Error("wrong pen")
				w.WriteHeader(409)
				return
			}
			n := opens.Add(1)
			ctl := http.NewResponseController(w)
			if err := ctl.EnableFullDuplex(); err != nil {
				t.Error(err)
				return
			}
			fmt.Fprintln(w, `{"ready":true,"receipts":true,"session_id":"ab"}`)
			ctl.Flush()
			dec := json.NewDecoder(r.Body)
			for i := 1; ; i++ {
				var msg struct {
					Sequence int
					Event    remoteinput.Event
				}
				if dec.Decode(&msg) != nil {
					return
				}
				if msg.Sequence == 0 && msg.Event == (remoteinput.Event{}) {
					select {
					case ping <- struct{}{}:
					default:
					}
					i--
					continue
				}
				if msg.Sequence != i || (!remoteinput.ValidNDSTouch(msg.Event) && msg.Event.Kind != remoteinput.KindButton && msg.Event.Kind != remoteinput.KindKey) {
					t.Error(msg)
					return
				}
				events <- msg.Event
				if n == 3 {
					return
				}
				fmt.Fprintf(w, "{\"sequence\":%d,\"status\":\"accepted\"}\n", i)
				ctl.Flush()
			}
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a := NewApp(NewClient(server.URL, launcherHTTPClient("pen-only", binding.TargetID)), 1280, 720)
	a.ctx, a.cancel = context.WithCancel(context.Background())
	defer a.cancel()
	a.gpuParked = true
	a.session = hostclient.SessionResult{
		Target: binding.Target, TargetID: binding.TargetID, ID: binding.Session, State: "active", RuntimeInput: &id,
		System: "fpga", CoreKeyboardHID: true,
		Input: &hostclient.SessionInput{State: "attached", SessionID: binding.Input},
		CorePackage: &hostclient.SessionCorePackage{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, PackageID: id.PackageID, Generation: id.Generation,
			ABI:              hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1},
			ActiveInterfaces: []hostclient.SessionCoreInterface{{ID: "fes.keyboard.hid", Major: 1}, {ID: protocol.NDSLoaderInterface, Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.fabric.de25-hps-window", Major: 1}},
		},
	}
	a.kitLeaseHave = true
	a.kitLease = KitLeaseStatus{TargetReachable: true, TargetReady: false, State: "held", Owner: "fogcast@host", Generation: "same"}
	now := time.Now()
	a.sessionObservedAt, a.healthObservedAt, a.sessionRuntimeInputReportedAt = now, now, now
	r := ndsLCDs(a.screen)
	x, y := r.Min.X, r.Min.Y+r.Dy()/2
	a.mu.Lock()
	a.syncPreviewLocked()
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.stopPreviewLocked(); a.mu.Unlock() }()
	deadline := time.Now().Add(4 * time.Second)
	snap := Snapshot{GPUParked: true, Screen: a.screen}
	for {
		a.mu.Lock()
		snap.Preview = a.previewSnapshotLocked()
		a.mu.Unlock()
		if snap.Preview.Image != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no frame")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if snap.Preview.Image.RGBAAt(0, 192).R != 153 {
		t.Fatal("not stacked")
	}
	press := func(x, y int) bool { return a.ndsPointer(7, x, y, true, true) }
	if press(x, y) {
		t.Fatal("armed before present")
	}
	dev, err := gfx.NewSoftware(snap.Screen.Width, snap.Screen.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	textures, labels := map[string]gpuTexture{}, map[string]gpuTexture{}
	defer destroyTextures(dev, textures)
	defer destroyTextures(dev, labels)
	presentFrame(dev, snap, textures, labels, false)
	fb := dev.Framebuffer()
	if rgba(fb, x, y-1) != [4]uint8{0, 119, 0, 255} || rgba(fb, x, y) != [4]uint8{153, 0, 0, 255} || rgba(fb, r.Max.X-1, r.Max.Y-1) != [4]uint8{153, 0, 0, 255} {
		t.Fatal("draw and touch rectangles disagree")
	}
	a.ndsPresented(snap, textures["preview"])
	// The production render loop presents fresh frames throughout play.
	// Keep the one-second stale-image guard active across these three
	// independent strokes, even when the race detector slows the renderer.
	presentNext := func() {
		a.mu.Lock()
		snap.Preview = a.previewSnapshotLocked()
		a.mu.Unlock()
		// The first presentation checked the framebuffer and both
		// panel boundaries. Subsequent strokes only need its binding.
		a.ndsPresented(snap, gpuTexture{src: snap.Preview.Image})
	}
	if press(x, y-1) || press(r.Max.X, y) || press(x, r.Max.Y) {
		t.Fatal("contact outside screen")
	}
	check := func(code uint16, x, y int) {
		t.Helper()
		select {
		case e := <-events:
			if int(e.Code) != int(code) || code == 1 && ((int(e.Value&65535)-400)*256/480 != x || (int(e.Value>>16)-360)*192/360 != y) {
				t.Fatalf("expected %d (%d,%d), got %+v", code, x, y, e)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing report")
		}
	}
	wait := func(failed bool) {
		t.Helper()
		for i := 0; i < 1000; i++ {
			a.mu.Lock()
			done := a.nds != nil && a.nds.pen == nil && a.nds.failed == failed
			a.mu.Unlock()
			if done {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatal("pen did not drain")
	}
	if !press(x, y) {
		t.Fatal("first press")
	}
	check(1, 0, 0)
	a.ndsPointer(5, x, y, true, false)
	a.ndsPointer(7, x+r.Dx()/2, y+(r.Dy()+3)/4, false, false)
	check(1, 128, 96)
	select {
	case <-ping:
	case <-time.After(2 * time.Second):
		t.Fatal("no stationary heartbeat")
	}
	a.releaseNDSPen(0, true)
	check(0, 0, 0)
	wait(false)
	// A keyboard shortcut and a gamepad can contribute to one DS button.
	// Neither may drop the other contributor or the concurrent pen input.
	down := remoteinput.Event{Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Code: remoteinput.ButtonA, Action: remoteinput.ActionPress}
	up := down
	up.Action = remoteinput.ActionRelease
	expectButton := func(want remoteinput.Event) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %+v want %+v", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing %+v", want)
		}
	}
	presentNext()
	if !a.handlePlayHIDScancode(1, "z", 29, true, time.Now()) {
		t.Fatal("DS key press")
	}
	expectButton(down)
	a.mu.Lock()
	a.ndsButtonsLocked([]remoteinput.Event{down})
	a.mu.Unlock()
	press(x, y)
	a.ndsPointer(7, x, y, true, false)
	if !a.handlePlayHIDScancode(1, "z", 29, false, time.Now()) {
		t.Fatal("DS key release")
	}
	check(1, 0, 0)
	check(0, 0, 0)
	a.mu.Lock()
	a.ndsButtonsLocked([]remoteinput.Event{up})
	a.mu.Unlock()
	expectButton(up)
	for _, key := range []struct {
		name  string
		usage uint8
		guest uint8
	}{
		{"c", 6, 4}, {"v", 25, 22}, {"q", 20, 20}, {"e", 8, 26},
		{"l", 15, 15}, {"m", 16, 16},
	} {
		// The extra buttons, lid and simulated mic use the board's HID rows.
		down, _ := hidkeys.Event(key.guest, true)
		up, _ := hidkeys.Event(key.guest, false)
		if !a.handlePlayHIDScancode(1, key.name, key.usage, true, time.Now()) || !a.handlePlayHIDScancode(1, key.name, key.usage, false, time.Now()) {
			t.Fatal(key)
		}
		expectButton(down)
		expectButton(up)
	}
	wait(false)
	if opens.Load() != 2 {
		t.Fatal("expected one combined stream")
	}
	presentNext()
	if !press(x, y) {
		t.Fatal("third press")
	}
	check(1, 0, 0)
	wait(true)
	a.ndsPointer(7, x, y, false, false)
	a.mu.Lock()
	a.screen.Width++
	a.mu.Unlock()
	if press(x, y) {
		t.Fatal("resize did not invalidate contact")
	}
	a.mu.Lock()
	a.screen = snap.Screen
	a.kitLease.State = "busy"
	a.mu.Unlock()
	if press(x, y) {
		t.Fatal("foreign kit grant")
	}
	a.mu.Lock()
	a.kitLease.State = "held"
	a.sessionRuntimeInputReportedAt = time.Now().Add(-runtimeInputRetention)
	a.mu.Unlock()
	if press(x, y) {
		t.Fatal("stale runtime")
	}
	a.mu.Lock()
	now = time.Now()
	a.sessionObservedAt, a.healthObservedAt, a.sessionRuntimeInputReportedAt = now, now, now
	a.session.Input = &hostclient.SessionInput{SessionID: next.Input, State: "attached"}
	a.syncPreviewLocked()
	a.mu.Unlock()
	a.ndsPresented(snap, gpuTexture{src: snap.Preview.Image})
	if press(x, y) || opens.Load() != 3 {
		t.Fatal("stale frame or replay")
	}
	select {
	case <-rebound:
	case <-time.After(2 * time.Second):
		t.Fatal("no frame request for the replacement input")
	}
}
