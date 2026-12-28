// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/targetclient"
)

// Keep the mock frames small in source. Distinct states still require an
// exact full-frame match, including pixels unrelated to the score.
func picture(score int) []byte {
	return bytes.Repeat([]byte{77, byte(score), 12}, 512*192)
}

func TestUnclaimed(t *testing.T) {
	for _, key := range []string{"DE25_POOL_HELD", "DE25_SERIAL", "DE25_CLAIM_TOKEN", "SERIAL", "KIT"} {
		t.Run(key, func(t *testing.T) {
			for _, name := range []string{"DE25_POOL_HELD", "DE25_SERIAL", "DE25_CLAIM_TOKEN", "SERIAL", "KIT"} {
				t.Setenv(name, "1")
			}
			t.Setenv(key, "")
			if err := run(inputs{}, nil); err == nil || !strings.Contains(err.Error(), "pool claim") {
				t.Fatal(err)
			}
		})
	}
}

// Exercise the real targetclient and KitLease over an in-memory RoundTripper.
// Changes to the guest only happen in response to accepted pad events.
type guest struct {
	revoking                         bool
	t                                *testing.T
	active                           protocol.Status
	fault                            string
	sequence                         uint32
	running, held, attached, claimed bool
	score, loads                     int
	saveGame                         string
	events                           []string
}

func (g *guest) AttachInput(_ context.Context, a host.RemoteInputAttachment) error {
	want := host.RemoteInputAttachment{Core: protocol.NDSCore, Ports: true, NDSTouch: *g.active.RuntimeInput}
	if a.Core != want.Core || !a.Ports || a.NDSTouch != want.NDSTouch || !g.running || !g.held || g.loads != 1 {
		g.t.Fatal("bad attachment")
	}
	g.attached = true
	return nil
}
func (g *guest) Status() host.RemoteInputStatus { return host.RemoteInputStatus{SessionID: "1234"} }
func (g *guest) ClaimSource(id string) (host.RemoteInputEventSource, error) {
	if !g.attached || id != "1234" || g.claimed {
		g.t.Fatal("invalid source")
	}
	g.claimed = true
	return g, nil
}
func (g *guest) Check() error { return nil }
func (g *guest) Close() error { g.claimed = false; return nil }
func (g *guest) Detach(_ context.Context, _ string) error {
	if g.claimed {
		g.t.Fatal("source still attached")
	}
	g.attached = false
	return nil
}
func (g *guest) SendEvent(_ context.Context, e remoteinput.Event, _ time.Time) error {
	if !g.claimed || e.Player != 0 {
		g.t.Fatal("unbound event")
	}
	if e.Device == remoteinput.DeviceNDSTouch {
		if !remoteinput.ValidNDSTouch(e) {
			g.t.Fatal(e)
		}
		if e.Code == 1 {
			if g.score != 1 || e.Value != 600*65536+760 {
				g.t.Fatal("wrong pen target")
			}
			g.score = 2
			g.events = append(g.events, "down")
		} else {
			g.events = append(g.events, "up")
			if g.fault == "lift" {
				return io.ErrUnexpectedEOF
			}
		}
		return nil
	}
	if e.Device != remoteinput.DeviceGamepad {
		g.t.Fatal(e)
	}
	g.events = append(g.events, fmt.Sprintf("%d:%d", e.Code, e.Action))
	if e.Action == remoteinput.ActionPress {
		if e.Code == remoteinput.ButtonA {
			g.score = 1
		} else {
			g.score = 0
		}
	}
	return nil
}

func (g *guest) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	reply := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			g.t.Fatal(err)
		}
	}
	if r.Method == "POST" && r.URL.Path != "/v1/kit/claim" && (!g.held || r.Header.Get(targetclient.KitLeaseHeader) != "owned") {
		g.t.Fatal("unleased mutation", r.URL.Path)
	}
	idle := protocol.Status{State: protocol.StateIdle}
	switch r.URL.Path {
	case "/v1/kit/lease":
		if g.revoking {
			g.revoking = false
			reply(map[string]string{"state": "revoking"})
		} else if g.fault == "foreign" {
			reply(map[string]string{"state": "held", "generation": "other"})
		} else {
			reply(map[string]string{"state": "free"})
		}
	case "/v1/kit/claim":
		g.held = true
		fmt.Fprint(w, `{"token":"owned","status":{"state":"held","generation":"our","expires_in_ms":60000}}`)
	case "/v1/status":
		if g.running {
			s := g.active
			if g.fault == "restart" {
				id := *s.RuntimeInput
				id.RuntimeInstance = strings.Repeat("b", 32)
				s.RuntimeInput = &id
			}
			reply(s)
		} else {
			reply(idle)
		}
	case "/v1/library/disk-images":
		digest := beaconSHA
		if g.loads > 0 {
			digest = saveSHA
		}
		if g.running || r.Header.Get(protocol.ImageRoleHeader) != "nds" || r.Header.Get(protocol.DiskImageHeader) != digest {
			g.t.Fatal("wrong media or no intervening Stop")
		}
		reply(protocol.DiskImageStatus{Size: r.ContentLength, Staged: true, SHA256: digest})
	case "/v1/library/core/load":
		body, _ := io.ReadAll(r.Body)
		if string(body) != "package" || r.Header.Get("X-FogCast-Package-ID") != g.active.CorePackage.PackageID {
			g.t.Fatal("wrong package")
		}
		game, card := r.Header.Get(protocol.LibraryGameHeader), r.Header.Get(protocol.NDSCardHeader)
		if g.loads == 0 {
			if card != beaconSHA+":512" || game != "hil-beacon-"+beaconSHA {
				g.t.Fatal("wrong Beacon binding")
			}
		} else {
			if g.loads == 1 {
				g.saveGame = game
			}
			if card != saveSHA+":65536" || !strings.HasPrefix(game, "hil-save-") || !protocol.ValidMediaGameID(game) || g.saveGame != game {
				g.t.Fatal("wrong backup binding")
			}
			if !(g.fault == "generation" && g.loads == 2) {
				g.active.RuntimeInput.Generation++
				g.active.CorePackage.Generation++
			}
			if g.fault == "restarted" && g.loads == 2 {
				g.active.RuntimeInput.RuntimeInstance = strings.Repeat("b", 32)
			}
		}
		g.sequence = 0
		g.loads++
		g.running = true
		if g.fault == "lost" {
			return nil, io.ErrUnexpectedEOF
		}
		reply(g.active)
	case "/v1/display/frame":
		if (g.loads == 1 && !g.claimed) || !g.running || r.URL.Query().Get("source") != "raw" || r.URL.Query().Get("format") != "raw" {
			g.t.Fatal("wrong capture")
		}
		g.sequence++
		m := protocol.DisplayFrameMetadata{CoreID: "fes.nds", PackageID: g.active.CorePackage.PackageID, Generation: g.active.RuntimeInput.Generation, Source: "raw", CaptureFormat: "fv56", PixelFormat: "rgb24", Width: 512, Height: 192, Sequence: g.sequence}
		if g.score == 1 && g.fault == "stale" {
			m.Generation++
		}
		if g.fault == "scaled" {
			m.Source = "display"
		}
		protocol.SetDisplayFrameHeaders(w.Header(), m)
		data := picture(g.score)
		if g.fault == "dirty" && g.sequence >= 4 {
			data[0]++
		}
		if g.loads == 2 || (g.loads == 3 && g.fault == "unsaved") {
			data = bytes.Repeat([]byte{0, 255, 0}, 512*192)
		} else if g.loads == 3 {
			data = bytes.Repeat([]byte{0, 0, 255}, 512*192)
		}
		if g.loads == 2 && g.fault == "red" {
			data = bytes.Repeat([]byte{255, 0, 0}, 512*192)
		}
		w.Write(data)
	case "/v1/stop":
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) < 149*time.Second {
			g.t.Fatal("DS Stop deadline truncates the backup readback budget", deadline)
		}
		if g.attached {
			g.t.Fatal("stopped with attached pad")
		}
		g.events = append(g.events, "stop")
		if g.fault == "stop" {
			reply(g.active)
		} else {
			g.running = false
			reply(idle)
		}
	case "/v1/kit/release":
		g.events = append(g.events, "release")
		g.held = false
		g.revoking = g.fault == "ok"
		if g.fault == "lease" {
			return nil, io.ErrUnexpectedEOF
		}
		reply(map[string]string{"state": "free"})
	default:
		g.t.Fatal(r.URL.Path)
	}
	return w.Result(), nil
}

func TestRun(t *testing.T) {
	saved := beaconRGB
	t.Cleanup(func() { beaconRGB = saved })
	for i := range beaconRGB {
		beaconRGB[i] = digestOf(picture(i))
	}
	for _, fault := range []string{"ok", "foreign", "lost", "scaled", "stale", "restart", "dirty", "lift", "red", "unsaved", "generation", "restarted", "stop", "lease"} {
		t.Run(fault, func(t *testing.T) {
			var in inputs
			in.PackageID = strings.Repeat("c", 64)
			in.Descriptor.Build.ID = strings.Repeat("a", 32)
			in.archive = []byte("package")
			in.card = make([]byte, 513)
			in.save = make([]byte, 515)
			p := &protocol.CorePackageStatus{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, Gamepad: true, PackageID: in.PackageID, Generation: 7, ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1}, BuildID: in.Descriptor.Build.ID, PersistenceMode: "persistent"}
			for _, id := range []string{"fes.fabric.de25-hps-window", protocol.NDSLoaderInterface, "fes.gamepad.ports", "fes.memory.hps-ddr"} {
				p.ActiveInterfaces = append(p.ActiveInterfaces, protocol.RuntimeInterface{ID: id, Major: 1})
			}
			g := &guest{t: t, fault: fault, active: protocol.Status{State: protocol.StateActive, Development: true, CorePackage: p, RuntimeInput: &protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: in.PackageID, Generation: 7}}}
			base := &url.URL{Scheme: "http", Host: "fixture.invalid"}
			client := &http.Client{Transport: g}
			lease := targetclient.NewKitLease(base, "fixture", client, "nds", "test")
			s := smoke{targetclient.NewClient(base, "fixture", client).WithKitLease(lease), g, in, t.TempDir(), map[string]any{}}
			ctx := t.Context()
			if fault == "dirty" || fault == "red" || fault == "unsaved" {
				deadline, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
				defer cancel()
				ctx = deadline
			}
			err := s.play(ctx)
			if (err == nil) != (fault == "ok") || g.held || g.attached {
				t.Fatalf("err=%v, events=%v", err, g.events)
			}
			events := strings.Join(g.events, " ")
			if fault == "foreign" {
				if events != "" {
					t.Fatal(events)
				}
				return
			}
			if !strings.HasSuffix(events, "stop release") {
				t.Fatal(events)
			}
			if fault == "stale" && events != "104:1 104:0 stop release" {
				t.Fatal(events)
			}
			if (fault == "generation" || fault == "restarted" || fault == "unsaved") && g.loads != 3 {
				t.Fatal("reload not reached")
			}
			if fault == "red" && g.loads != 2 {
				t.Fatal("failed write must prevent reload")
			}
			if fault == "ok" {
				if events != "104:1 104:0 down up 105:1 105:0 stop stop stop release" || s.report["stopped_idle"] != true || s.report["lease_free"] != true {
					t.Fatal(events)
				}
				for _, name := range []string{"boot", "a-score", "pen-score", "b-reset", "save-write", "save-reload"} {
					if _, err := os.Stat(filepath.Join(s.out, name+".ppm")); err != nil || s.report[name] == nil {
						t.Fatal(name)
					}
				}
				raw, err := os.ReadFile(filepath.Join(s.out, "a-score.ppm"))
				if err != nil || !bytes.Equal(raw, append([]byte("P6\n512 192\n255\n"), picture(1)...)) {
					t.Fatal("missing raw frame")
				}
			}
		})
	}
}
