// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func ndsSetupApp(t *testing.T, server *httptest.Server) *App {
	t.Helper()
	return ndsSetupSource(t, server, "raw")
}

func ndsSetupSource(t *testing.T, server *httptest.Server, kind string) *App {
	t.Helper()
	instance, err := rooms.New(testRoomPack(t, "nds-setup", fmt.Sprintf(`
function load()
  destination.set{ kind = "game", label = "Beacon", game_id = "nds-beacon", system = "nds", matches = {
    { id = "nds-beacon", title = "Beacon", system = "nds", source_kind = %q, launchable = false, state = "available", root_online = true }
  }}
end
function draw() end
`, kind)), rooms.Options{Width: 1280, Height: 720})
	if err != nil {
		t.Fatal(err)
	}
	a := newTestApp(NewClient(server.URL, launcherHTTPClient("sofa", "paired")), 1280, 720)
	a.ctx = t.Context()
	a.room = instance
	a.kitLeaseHave = true
	a.kitLease = KitLeaseStatus{State: "free", TargetReady: true, TargetReachable: true}
	if err := instance.Load(); err != nil {
		t.Fatal(err)
	}
	if !a.applyRoomDestinationConfirmLocked() || !a.detailOpen || a.roomDetail.ID != "nds-beacon" || a.ndsSetup != nil {
		t.Fatalf("ordinary Confirm must show exact card Details first: %+v", a.roomDestinationLocked())
	}
	return a
}

func TestNDSSetupRequiresRawSource(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	for _, kind := range []string{"raw", "zip", ""} {
		a := ndsSetupSource(t, server, kind)
		a.mu.Lock()
		canSetUp := a.detailSnapshotLocked().ndsAvailable
		a.mu.Unlock()
		if canSetUp != (kind == "raw") {
			t.Errorf("source %q, Set up DS offered = %t", kind, canSetUp)
		}
	}
}

func ndsSetupFixture() (protocol.RuntimeABI, corepackage.Descriptor) {
	abi := protocol.RuntimeABI{ID: protocol.ComputerABIID, Major: 1, Minor: 1}
	d := corepackage.Descriptor{Format: 2, Core: corepackage.Core{ID: protocol.NDSCore, Version: "demo"}, Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: protocol.NDSProfile}, ABI: corepackage.Contract{ID: protocol.ComputerABIID, Major: 1}}
	for _, id := range []string{protocol.NDSLoaderInterface, "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.gamepad.ports"} {
		abi.Interfaces = append(abi.Interfaces, protocol.RuntimeInterface{ID: id, Major: 1})
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: id, Major: 1, Required: true})
	}
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.capture.de25-native", Major: 1})
	return abi, d
}

func TestNDSSetupRequiresExplicitChoices(t *testing.T) {
	card := strings.Repeat("a", 64)
	pkg := strings.Repeat("b", 64)
	abi, d := ndsSetupFixture()
	pkgs := []corepackage.Inspection{{PackageID: strings.Repeat("f", 64), Descriptor: d}, {PackageID: pkg, Descriptor: d}}
	var reads, launches atomic.Int32
	var replacement atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sofa" || r.Header.Get("X-FogCast-Target-ID") != "paired" {
			t.Error("lost pairing")
			w.WriteHeader(403)
			return
		}
		out := json.NewEncoder(w)
		switch r.URL.RequestURI() {
		case "/api/v1/games/nds-beacon?nds_card=1":
			reads.Add(1)
			digest := card
			if replacement.Load() {
				digest = strings.Repeat("a", 63) + "e"
			}
			fmt.Fprintf(w, `{"id":"nds-beacon","kind":"raw","system":"nds","state":"available","root_online":true,"nds_card_sha256":"%s"}`, digest)
		case "/api/v1/target/capabilities":
			out.Encode(protocol.TargetCapabilities{Platform: "de25_nano", ProgrammingProfiles: []string{protocol.NDSProfile}, ABIs: []protocol.RuntimeABI{abi}})
		case "/api/v1/library/core-entries":
			fmt.Fprint(w, `{"entries":[]}`)
		case "/api/v1/core-packages":
			out.Encode(map[string]any{"packages": pkgs})
		case "/api/v1/core-packages/" + pkgs[0].PackageID:
			out.Encode(pkgs[0])
		case "/api/v1/core-packages/" + pkg:
			out.Encode(pkgs[1])
		case "/api/v1/session/launch":
			var body struct {
				GameID string                `json:"game_id"`
				NDS    protocol.NDSSelection `json:"nds"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != "POST" || body.GameID != "nds-beacon" || body.NDS.PackageID != pkg || body.NDS.SHA256 != card || body.NDS.SaveBytes != 262144 {
				t.Errorf("wrong launch %+v (%v)", body, err)
			}
			if launches.Add(1) == 1 {
				w.WriteHeader(409)
				fmt.Fprint(w, `{"error":{"code":"DIGEST_MISMATCH"}}`)
				return
			}
			fmt.Fprintf(w, `{"state":"active","target":"kit","target_id":"paired","game_id":"nds-beacon","core_package":{"core_id":"fes.nds","package_id":"%s","generation":7}}`, pkg)
		default:
			if strings.Contains(r.URL.Path, "/session/") || r.Method == http.MethodPut {
				t.Error(r.URL.Path)
			}
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	a := ndsSetupApp(t, server)
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	a.SetPrefsPath(path)
	a.mu.Lock()
	defer a.mu.Unlock()
	wait := func(a *App, done func() bool) {
		t.Helper()
		until := time.Now().Add(4 * time.Second)
		for !done() {
			if time.Now().After(until) {
				t.Fatalf("picker %+v launch %+v", a.ndsSetup, a.launch)
			}
			a.mu.Unlock()
			time.Sleep(time.Millisecond)
			a.mu.Lock()
		}
	}
	if !a.detailSnapshotLocked().ndsAvailable || a.roomDetail.LaunchEligible() || reads.Load() != 0 {
		t.Fatal("wrong catalog gate")
	}
	a.handleRoomDetailLocked(CmdSelect)
	for attempt := int32(0); attempt < 2; attempt++ {
		wait(a, func() bool { return a.ndsSetup != nil && a.ndsSetup.step == ndsCore })
		a.handleRoomDetailLocked(CmdDown)
		a.handleRoomDetailLocked(CmdSelect)
		snap := a.pointerSnapshotLocked()
		v := snap.Detail.nds
		if len(v.rows) != 6 || a.ndsSetup.step != ndsSave {
			t.Fatal(v)
		}
		p := v.panel(snap)
		hit := HitTest(snap, p.X+p.W/2, p.Y+p.HeaderH+3*p.RowH+p.RowH/2)
		if hit.Kind != PointerNDSChoice || hit.Index != 3 {
			t.Fatal(hit)
		}
		a.applyPointerFocusLocked(hit)
		a.activatePointerHitLocked(hit, time.Now())
		if a.ndsSetup.step != ndsConfirm || launches.Load() != attempt || reads.Load() != attempt+1 {
			t.Fatal("early launch or stale digest")
		}
		a.pointerBackdropLocked(time.Now())
		if a.ndsSetup.step != ndsSave || a.ndsSetup.index != 3 {
			t.Fatal("lost save size")
		}
		a.handleRoomDetailLocked(CmdSelect)
		a.handleRoomDetailLocked(CmdSelect)
		wait(a, func() bool { return a.launch.Phase != "launching" })
		if attempt == 0 {
			if a.launch.ErrorCode != "DIGEST_MISMATCH" || a.ndsSetup != nil {
				t.Fatal(a.launch)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("refused launch persisted a choice: %v", err)
			}
			a.retryLaunchOverlayLocked()
		}
	}
	if a.launch.Phase != "ok" || a.session.GameID != "nds-beacon" || a.detailOpen || launches.Load() != 2 {
		t.Fatal(a.launch)
	}
	// A new launcher, even with a different package selected. Replacing
	// the card in the same library entry must not inherit its hint.
	for _, changed := range []bool{false, true} {
		replacement.Store(changed)
		b := ndsSetupApp(t, server)
		b.SetPrefsPath(path)
		b.mu.Lock()
		defer b.mu.Unlock()
		b.handleRoomDetailLocked(CmdSelect)
		wait(b, func() bool { return b.ndsSetup != nil && b.ndsSetup.step == ndsCore })
		b.handleRoomDetailLocked(CmdSelect)
		v := b.pointerSnapshotLocked().Detail.nds
		want := 3
		if changed {
			want = 0
		}
		if b.ndsSetup.step != ndsSave || v.index != want || strings.Contains(v.rows[3], "Last used") == changed {
			t.Fatalf("replaced %t, save picker %+v", changed, v)
		}
		b.handleRoomDetailLocked(CmdSelect)
		if b.ndsSetup.step != ndsConfirm || launches.Load() != 2 {
			t.Fatal("remembered choice bypassed Play")
		}
	}
}

func TestNDSSetupCancelAndGates(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(4 * time.Second):
			t.Error("request survived cancel")
		}
	}))
	defer server.Close()
	a := ndsSetupApp(t, server)
	a.mu.Lock()
	defer a.mu.Unlock()
	saved := a.roomDetail
	no := false
	for _, change := range []func(*hostclient.Game){
		func(g *hostclient.Game) { g.ReadyHere = &no },
		func(g *hostclient.Game) { g.System = "gba" },
		func(g *hostclient.Game) { g.State = "missing" },
		func(g *hostclient.Game) { g.PackageID = "existing" },
		func(g *hostclient.Game) { g.RootOnline = false },
		func(g *hostclient.Game) { g.Placement = hostclient.PlacementFailClosed },
	} {
		change(&a.roomDetail)
		if a.canSetUpNDSLocked() {
			t.Fatal(a.roomDetail)
		}
		a.roomDetail = saved
	}
	a.client.paired = false
	if a.canSetUpNDSLocked() {
		t.Fatal("unpaired")
	}
	a.client.paired = true
	a.kitLease.State = "busy"
	a.openNDSSetupLocked()
	if a.ndsSetup != nil {
		t.Fatal("foreign lease")
	}
	a.kitLease.State = "free"
	a.openNDSSetupLocked()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("read never started")
	}
	a.handleRoomDetailLocked(CmdSelect)
	a.openRoomDetailsForLocked(removeEntries[0])
	select {
	case <-cancelled:
	case <-time.After(4 * time.Second):
		t.Fatal("read not cancelled")
	}
	if a.ndsSetup != nil || a.roomDetail.ID != removeEntries[0].ID {
		t.Fatal("wrong edition")
	}
}

func TestNDSHomeSetupLabel(t *testing.T) {
	for _, tc := range []struct {
		name, kind, platform    string
		paired, local, eligible bool
	}{
		{"paired", "raw", "de25_nano", true, false, true},
		{"mixed editions", "raw", "de25_nano", true, false, true},
		{"archive", "zip", "de25_nano", true, false, false},
		{"unpaired", "raw", "de25_nano", false, false, false},
		{"kit display", "raw", "de25_nano", true, true, false},
		{"other board", "raw", "de10_nano", true, false, false},
		{"missing loader", "raw", "de25_nano", true, false, false},
		{"no package", "raw", "de25_nano", true, false, false},
		{"blocked placement", "raw", "de25_nano", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRoomHost(t)
			h.pairedLease = tc.paired
			h.pairedLeaseBody = `{"state":"free","target_ready":true,"target_reachable":true}`
			h.noCovers = true
			h.games = []hostclient.Game{
				{ID: "beacon", GameKey: "beacon", Title: "Beacon", System: "nds", Kind: tc.kind, State: "available", RootOnline: true},
				{ID: "ribbons", GameKey: "ribbons", Title: "Ribbons", System: "nds", Kind: tc.kind, State: "available", RootOnline: true},
			}
			if tc.name == "mixed editions" {
				h.games[0].Kind, h.games[0].Region, h.games[0].VariantCount = "zip", "usa", 4
			}
			if tc.name == "blocked placement" {
				h.games[0].Placement = hostclient.PlacementFailClosed
			}
			abi, d := ndsSetupFixture()
			if tc.name == "missing loader" {
				abi.Interfaces = abi.Interfaces[1:]
			}
			pkg := corepackage.Inspection{PackageID: strings.Repeat("b", 64), Descriptor: d}
			var checks atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Has("nds_card") {
					t.Error("browsing hashed the card")
				}
				out := json.NewEncoder(w)
				switch r.URL.Path {
				case "/api/v1/games/beacon":
					if tc.name != "mixed editions" {
						h.server.Config.Handler.ServeHTTP(w, r)
						return
					}
					// Releases lists just the preferred archive. The grouped
					// detail lists all editions, including a blocked card.
					zip := h.games[0]
					eu, jp, blocked := zip, zip, zip
					eu.ID, eu.Kind, eu.Region, eu.Title = "beacon-eu", "raw", "europe", "Beacon (Europe)"
					jp.ID, jp.Kind, jp.Region, jp.Title = "beacon-jp", "raw", "japan", "Beacon (Japan)"
					blocked.ID, blocked.Kind, blocked.Placement = "beacon-us", "raw", hostclient.PlacementFailClosed
					zip.Variants = []hostclient.Game{zip, eu, jp, blocked}
					out.Encode(zip)
				case "/api/v1/target/capabilities":
					checks.Add(1)
					if r.Header.Get("X-FogCast-Target-ID") != "paired" || r.Header.Get("Authorization") != "Bearer sofa" {
						t.Error("lost pairing")
					}
					out.Encode(protocol.TargetCapabilities{Platform: tc.platform, ProgrammingProfiles: []string{protocol.NDSProfile}, ABIs: []protocol.RuntimeABI{abi}})
				case "/api/v1/library/core-entries":
					fmt.Fprint(w, `{"entries":[]}`)
				case "/api/v1/core-packages":
					if tc.name == "no package" {
						fmt.Fprint(w, `{"packages":[]}`)
						return
					}
					out.Encode(map[string]any{"packages": []corepackage.Inspection{pkg}})
				case "/api/v1/core-packages/" + pkg.PackageID:
					out.Encode(pkg)
				default:
					h.server.Config.Handler.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(server.Close)
			client := server.Client()
			if tc.paired {
				client = launcherHTTPClient("sofa", "paired")
			}
			a := newTestApp(NewClient(server.URL, client), 1024, 600)
			a.SetPrefsPath(t.TempDir() + "/tenfoot.json")
			a.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
			a.SetHomeRoom(defaultHomeID)
			if tc.local {
				a.SetKitDisplay("paired")
			}
			a.Start(t.Context())
			t.Cleanup(a.Stop)
			want := "Unavailable"
			if tc.eligible {
				want = "Set up DS"
			}
			s := waitFor(t, a, "Beacon Home shelf", func(s Snapshot) bool {
				return homeFamilySettled(s) && s.Room.Destination.Label == "Beacon" && (roomTextHas(s, "○ Unavailable") || roomTextHas(s, "○ Set up DS"))
			})
			if !roomTextHas(s, "○ "+want) || s.Room.Destination.Status != want || s.Room.Destination.Kind == "game" {
				t.Fatalf("want %q, got %+v", want, s.Room.Destination)
			}
			if (!tc.paired || tc.local || tc.kind != "raw") && checks.Load() != 0 {
				t.Fatal("looked up a DS package for an ineligible room")
			}
			if !tc.eligible {
				return
			}
			if tc.name == "mixed editions" {
				a.HandleCommand(CmdSelect, time.Now())
				waitFor(t, a, "European card", func(s Snapshot) bool {
					return s.Room.ID == gameInfoRoomID && s.Room.Destination.GameID == "beacon-eu" &&
						roomTextHas(s, "Nintendo DS · Europe") && roomTextHas(s, "Nintendo DS · Japan") &&
						roomTextHas(s, "USA · ZIP") && roomTextHas(s, "A Details")
				})
				a.HandleCommand(CmdDown, time.Now())
				waitFor(t, a, "Japanese card", func(s Snapshot) bool {
					return s.Room.Destination.GameID == "beacon-jp" && s.Room.Destination.Label == "Beacon (Japan)"
				})
				a.HandleCommand(CmdSelect, time.Now())
				waitFor(t, a, "Japanese card details", func(s Snapshot) bool { return s.Detail.ndsAvailable })
				a.mu.Lock()
				defer a.mu.Unlock()
				if a.roomDetail.ID != "beacon-jp" || a.roomDetail.LaunchEligible() || h.launchCount() != 0 {
					t.Fatal("wrong raw edition, archive or implicit launch")
				}
				return
			}
			a.HandleCommand(CmdRight, time.Now())
			waitFor(t, a, "second card", func(s Snapshot) bool { return s.Room.Destination.Label == "Ribbons" && roomTextHas(s, "○ Set up DS") })
			if checks.Load() != 1 {
				t.Fatalf("checked target %d times for one shelf", checks.Load())
			}
			a.HandleCommand(CmdSelect, time.Now())
			waitFor(t, a, "Game info", func(s Snapshot) bool { return s.Room.ID == gameInfoRoomID && roomTextHas(s, "○ Set up DS") })
			a.HandleCommand(CmdSelect, time.Now())
			waitFor(t, a, "Details", func(s Snapshot) bool { return s.Detail.ndsAvailable })
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.roomDetail.ID != "ribbons" || a.roomDetail.LaunchEligible() || a.ndsSetup != nil || h.launchCount() != 0 {
				t.Fatal("Confirm must open Details for the exact browse-only card")
			}
		})
	}
}

func TestNDSSaveHints(t *testing.T) {
	first := protocol.NDSCard{SHA256: strings.Repeat("a", 64), SaveBytes: 8192}
	sibling := protocol.NDSCard{SHA256: strings.Repeat("b", 64), SaveBytes: 65536}
	data, err := encodeTenfootPrefs(tenfootPrefs{
		ReducedMotion: true,
		NDSSaves:      []protocol.NDSCard{{SHA256: first.SHA256, SaveBytes: 42}, sibling},
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &queuedPreferenceStore{data: data}
	a := &App{preferenceStore: store}
	if a.ndsSaveHintLocked(first.SHA256) != 0 {
		t.Fatal("invalid capacity suggested")
	}
	a.rememberNDSSaveLocked(first)
	if !store.state.Pending || a.prefsWriteWarned || a.ndsSaveHintLocked(first.SHA256) != 8192 || a.ndsSaveHintLocked(sibling.SHA256) != 65536 {
		t.Fatal("queued hints missing or treated as a failed write")
	}
	first.SaveBytes = 512
	a.rememberNDSSaveLocked(first)
	prefs, err := a.readPreferencesLocked()
	if err != nil || !prefs.ReducedMotion || len(prefs.NDSSaves) != 2 || prefs.NDSSaves[0] != first || prefs.NDSSaves[1] != sibling {
		t.Fatalf("preferences lost or duplicated: %+v, %v", prefs, err)
	}
	// A failed read must never trigger a write of just the new card.
	broken := &testPreferenceStore{data: []byte("{")}
	a.preferenceStore = broken
	a.rememberNDSSaveLocked(sibling)
	if a.ndsSaveHintLocked(sibling.SHA256) != 0 || broken.writeCalls != 0 {
		t.Fatal("overwrote unreadable settings")
	}
}

func TestNDSSaveHintHistory(t *testing.T) {
	prefs := tenfootPrefs{NDSSaves: make([]protocol.NDSCard, ndsSaveHistoryLimit)}
	for i := range prefs.NDSSaves {
		prefs.NDSSaves[i] = protocol.NDSCard{SHA256: fmt.Sprintf("%064x", i+1), SaveBytes: 512}
	}
	data, err := encodeTenfootPrefs(prefs)
	if err != nil {
		t.Fatal(err)
	}
	store := &testPreferenceStore{data: data}
	a := &App{preferenceStore: store}
	newest := protocol.NDSCard{SHA256: strings.Repeat("d", 64), SaveBytes: 1048576}
	a.rememberNDSSaveLocked(newest)
	a.rememberNDSSaveLocked(newest)
	got, err := a.readPreferencesLocked()
	if err != nil || store.writeCalls != 1 || len(got.NDSSaves) != ndsSaveHistoryLimit || got.NDSSaves[0] != newest || got.NDSSaves[ndsSaveHistoryLimit-1] != prefs.NDSSaves[ndsSaveHistoryLimit-2] {
		t.Fatalf("history length %d, writes %d, err %v", len(got.NDSSaves), store.writeCalls, err)
	}
}
