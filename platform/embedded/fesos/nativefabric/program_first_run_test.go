// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

type firstRunStorageStub struct {
	mu          sync.Mutex
	canExpand   bool
	expandCalls int
	statusCalls int
}

func (s *firstRunStorageStub) StorageStatus(context.Context) (hostclient.LibraryStorage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusCalls++
	const (
		cur    = uint64(8 << 30)
		target = uint64(32 << 30)
		disk   = uint64(32 << 30)
	)
	if s.canExpand {
		return hostclient.LibraryStorage{
			DiskTotalBytes: int64(cur),
			DiskFreeBytes:  int64(4 << 30),
			DataPartition: &hostclient.DataPartitionStatus{
				Available:       true,
				Action:          "expand",
				CanExpand:       true,
				CurrentBytes:    cur,
				TargetBytes:     target,
				DiskBytes:       disk,
				ExpandableBytes: target - cur,
			},
		}, nil
	}
	return hostclient.LibraryStorage{
		DiskTotalBytes: int64(target),
		DiskFreeBytes:  int64(28 << 30),
		DataPartition: &hostclient.DataPartitionStatus{
			Available:    true,
			Action:       "none",
			CurrentBytes: target,
			TargetBytes:  target,
			DiskBytes:    disk,
		},
	}, nil
}

func (s *firstRunStorageStub) ExpandDataPartition(context.Context) (hostclient.DataPartitionExpandResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expandCalls++
	s.canExpand = false
	const target = uint64(32 << 30)
	return hostclient.DataPartitionExpandResult{
		Action: "expand",
		Storage: hostclient.LibraryStorage{
			DiskTotalBytes: int64(target),
			DiskFreeBytes:  int64(28 << 30),
			DataPartition: &hostclient.DataPartitionStatus{
				Available:    true,
				Action:       "none",
				CurrentBytes: target,
				TargetBytes:  target,
				DiskBytes:    target,
			},
		},
	}, nil
}

type firstRunOSImageStub struct {
	view tenfoot.OSImageView
}

func (s *firstRunOSImageStub) Offer(context.Context, bool) (tenfoot.OSImageView, error) {
	return s.view, nil
}

func (s *firstRunOSImageStub) Download(context.Context) error { return nil }
func (s *firstRunOSImageStub) Apply(context.Context) error    { return nil }

type firstRunAppHarness struct {
	app       *tenfoot.App
	presenter *tenfoot.Presenter
	storage   *firstRunStorageStub
	prefs     *ProgramPreferences
	stop      func()
}

func startFirstRunHarness(t *testing.T, prefs *ProgramPreferences, wired string, storage *firstRunStorageStub, osImg tenfoot.OSImageService) *firstRunAppHarness {
	t.Helper()
	_, b, _ := roomsBackendFixture(t)
	if storage != nil {
		b.SetStorageHandler(storage)
	}
	client := tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b, Timeout: 10 * time.Second})
	device, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	renderDevice := gfx.NewFrameCache(device)
	presenter, err := tenfoot.NewPresenter(renderDevice)
	if err != nil {
		device.Close()
		t.Fatal(err)
	}
	app := tenfoot.NewApp(client, 1280, 720, 400)
	if err := app.SetPreferenceStore(prefs); err != nil {
		presenter.Close()
		device.Close()
		t.Fatal(err)
	}
	app.SetCoreRecords(DefaultDE25CoreRecords())
	rooms.PrepareDrawAssets()
	if look, err := theme.ResolveWithDir("", theme.NameRetro); err == nil {
		app.SetTheme(look)
	}
	app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
	app.EnableNativeLocalCores()
	allCores := prefs.ResolveAllCores(true)
	app.SetAllCores(allCores)
	app.SetKitWiredStatus(func() string { return wired })
	if osImg != nil {
		app.SetOSImageService(osImg)
	}
	if useRooms, homeRoom := prefs.ResolveNativeHome(); useRooms {
		prefs.PromoteBootstrapHome(homeRoom, allCores)
		app.SetHomeRooms(true)
		app.SetFirstRun(true)
		if homeRoom != "" {
			app.SetHomeRoom(homeRoom)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	app.Start(ctx)
	stop := sync.OnceFunc(func() {
		app.Stop()
		cancel()
		presenter.Close()
		device.Close()
	})
	t.Cleanup(stop)
	return &firstRunAppHarness{
		app:       app,
		presenter: presenter,
		storage:   storage,
		prefs:     prefs,
		stop:      stop,
	}
}

func (h *firstRunAppHarness) waitUntil(t *testing.T, desc string, cond func(tenfoot.Snapshot) bool) tenfoot.Snapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.app.Tick(time.Now())
		snap := h.app.Snapshot()
		if err := h.presenter.Draw(snap); err != nil {
			t.Fatalf("Draw(%s): %v", desc, err)
		}
		if cond(snap) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; status=%q roomOpen=%t roomID=%q roomErr=%q dest=%+v",
				desc, snap.Status, snap.Room.Open, snap.Room.ID, snap.Room.Err, snap.Room.Destination)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *firstRunAppHarness) waitAction(t *testing.T, action string) tenfoot.Snapshot {
	t.Helper()
	for range 8 {
		snap := h.waitUntil(t, "destination settled", func(s tenfoot.Snapshot) bool {
			return s.Room.Open && s.Room.Err == "" && s.Room.Destination.LauncherAction != ""
		})
		if snap.Room.Destination.LauncherAction == action {
			return snap
		}
		h.app.HandleCommand(tenfoot.CmdRight, time.Now())
		prev := snap.Room.Destination.LauncherAction
		h.waitUntil(t, "focus moved from "+prev, func(s tenfoot.Snapshot) bool {
			return s.Room.Destination.LauncherAction != "" && s.Room.Destination.LauncherAction != prev
		})
	}
	t.Fatalf("action %q not reached in room %q (last dest=%+v)", action, h.app.Snapshot().Room.ID, h.app.Snapshot().Room.Destination)
	return tenfoot.Snapshot{}
}

func (h *firstRunAppHarness) triggerAction(t *testing.T, action string) {
	t.Helper()
	h.waitAction(t, action)
	h.app.HandleCommand(tenfoot.CmdSelect, time.Now())
}

func decodePrefsMap(t *testing.T, p *ProgramPreferences) map[string]any {
	t.Helper()
	raw, err := p.ReadPreferences()
	if err != nil {
		t.Fatalf("ReadPreferences: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal prefs %q: %v", raw, err)
	}
	return out
}

func TestProgramFirstRunWiredManualAndAutoExpand(t *testing.T) {
	prefs := &ProgramPreferences{}
	storage := &firstRunStorageStub{canExpand: true}
	osImg := &firstRunOSImageStub{view: tenfoot.OSImageView{State: "current", RunningVersion: "1.2.3"}}
	h := startFirstRunHarness(t, prefs, "Connected  ·  192.168.1.50", storage, osImg)

	// Fresh prefs open Controls instead of Home, and trigger automatic data-partition expansion once.
	h.waitUntil(t, "setup-controllers open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-controllers" && s.Room.Err == ""
	})
	h.waitUntil(t, "data partition auto-expanded", func(tenfoot.Snapshot) bool {
		storage.mu.Lock()
		defer storage.mu.Unlock()
		return storage.expandCalls == 1 && !storage.canExpand
	})

	// Wired IP skips Network and opens Update.
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-update open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-update" && s.Room.Err == ""
	})
	if m := decodePrefsMap(t, prefs); m["setup_step"] != "update" || m["setup_done"] == true {
		t.Fatalf("prefs at update step = %+v", m)
	}

	// Toggle Stable -> Nightly and verify update_channel persists.
	h.triggerAction(t, "setup_channel")
	h.waitUntil(t, "update_channel persisted", func(tenfoot.Snapshot) bool {
		m := decodePrefsMap(t, prefs)
		return m["update_channel"] == "nightly"
	})

	// Continue -> Start -> Set up myself -> Ready -> Finish -> Home.
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-start open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-start" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_manual")
	h.waitUntil(t, "setup-ready open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-ready" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_finish")
	h.waitUntil(t, "home open after finish", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.home" && s.Room.Err == ""
	})
	m := decodePrefsMap(t, prefs)
	if m["setup_done"] != true {
		t.Fatalf("setup_done = %v, want true (%+v)", m["setup_done"], m)
	}
	if m["all_cores"] != true || !prefs.ResolveAllCores(true) {
		t.Fatalf("all_cores not preserved after setup finish (%+v)", m)
	}
	if _, hasStep := m["setup_step"]; hasStep {
		t.Fatalf("setup_step should be cleared after finish (%+v)", m)
	}
}

func TestProgramFirstRunGuidedFoldersPath(t *testing.T) {
	prefs := &ProgramPreferences{}
	storage := &firstRunStorageStub{}
	h := startFirstRunHarness(t, prefs, "Connected  ·  192.168.1.50", storage, nil)

	h.waitUntil(t, "setup-controllers open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-controllers" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-update open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-update" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-start open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-start" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_guided")
	// This harness has no catalog service, so Pick your systems only says
	// it can't reach the catalog; Continue goes on to Folders.
	h.waitUntil(t, "setup-systems open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-systems" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-folders open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-folders" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-ready open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-ready" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_finish")
	h.waitUntil(t, "home open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.home" && s.Room.Err == ""
	})
	m := decodePrefsMap(t, prefs)
	if m["setup_done"] != true || m["setup_guided"] != true {
		t.Fatalf("prefs after guided finish = %+v", m)
	}
}

func TestProgramFirstRunOfflineSkipsUpdate(t *testing.T) {
	prefs := &ProgramPreferences{}
	h := startFirstRunHarness(t, prefs, "Not connected", nil, nil)

	h.waitUntil(t, "setup-controllers open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-controllers" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_continue")
	h.waitUntil(t, "setup-network open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-network" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_offline")
	h.waitUntil(t, "setup-start open after offline", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-start" && s.Room.Err == ""
	})
}

func TestProgramFirstRunResumeMidSetup(t *testing.T) {
	prefs := &ProgramPreferences{}
	h1 := startFirstRunHarness(t, prefs, "Connected  ·  192.168.1.50", &firstRunStorageStub{}, nil)
	h1.waitUntil(t, "setup-controllers open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-controllers" && s.Room.Err == ""
	})
	h1.triggerAction(t, "setup_continue")
	h1.waitUntil(t, "setup-update open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-update" && s.Room.Err == ""
	})
	h1.stop()

	// Fresh App instance with the same prefs resumes straight back at Update.
	h2 := startFirstRunHarness(t, prefs, "Connected  ·  192.168.1.50", &firstRunStorageStub{}, nil)
	h2.waitUntil(t, "setup-update resumed", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-update" && s.Room.Err == ""
	})
	if !prefs.ResolveAllCores(true) {
		t.Fatalf("all_cores dropped on mid-setup resume: %+v", decodePrefsMap(t, prefs))
	}
}

func TestProgramFirstRunSkipAndAlreadyDone(t *testing.T) {
	prefs := &ProgramPreferences{}
	h := startFirstRunHarness(t, prefs, "Connected  ·  192.168.1.50", nil, nil)
	h.waitUntil(t, "setup-controllers open", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.setup-controllers" && s.Room.Err == ""
	})
	h.triggerAction(t, "setup_skip")
	h.waitUntil(t, "home open after skip", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.home" && s.Room.Err == ""
	})
	m := decodePrefsMap(t, prefs)
	skipped, _ := m["setup_skipped"].([]any)
	if m["setup_done"] != true || len(skipped) == 0 {
		t.Fatalf("prefs after skip = %+v", m)
	}

	donePrefs := &ProgramPreferences{data: []byte(`{"setup_done":true}`)}
	h2 := startFirstRunHarness(t, donePrefs, "Connected  ·  192.168.1.50", nil, nil)
	h2.waitUntil(t, "home open directly when setup_done", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.home" && s.Room.Err == ""
	})
}

func TestProgramPreferencesPromoteBootstrapHome(t *testing.T) {
	// Zero-value (nil data) promotes to rooms with all_cores without marking SD writes pending.
	volatile := &ProgramPreferences{}
	volatile.PromoteBootstrapHome("example.home", true)
	if volatile.PreferenceSaveState().Pending {
		t.Fatal("PromoteBootstrapHome unexpectedly marked volatile prefs pending")
	}
	if m := decodePrefsMap(t, volatile); m["home"] != "rooms" || m["home_room"] != "example.home" || m["all_cores"] != true {
		t.Fatalf("promoted volatile prefs = %+v", m)
	}
	if !volatile.ResolveAllCores(false) {
		t.Fatal("promoted volatile prefs lost all_cores=true")
	}

	// NUL-padded bootstrap sentinel promotes cleanly without marking pending.
	padded := append([]byte(`{"home":"library","attract_enabled":false}`), make([]byte, 64)...)
	sentinel := &ProgramPreferences{data: padded}
	sentinel.PromoteBootstrapHome("example.home", true)
	if sentinel.PreferenceSaveState().Pending {
		t.Fatal("PromoteBootstrapHome unexpectedly marked sentinel prefs pending")
	}
	if m := decodePrefsMap(t, sentinel); m["home"] != "rooms" || m["home_room"] != "example.home" || m["all_cores"] != true {
		t.Fatalf("promoted sentinel prefs = %+v", m)
	}
	if !sentinel.ResolveAllCores(false) {
		t.Fatal("promoted sentinel prefs lost all_cores=true")
	}

	// Explicit user-saved library preference is preserved.
	explicitLib := &ProgramPreferences{data: []byte(`{"safe_area_pct":0.05,"layout":"grid","home":"library","attract_enabled":false}`)}
	explicitLib.PromoteBootstrapHome("example.home", true)
	if useRooms, room := explicitLib.ResolveNativeHome(); useRooms || room != "" {
		t.Fatalf("explicitLib ResolveNativeHome = (%t, %q), want (false, \"\")", useRooms, room)
	}
	if explicitLib.ResolveAllCores(true) {
		t.Fatal("explicitLib should not gain all_cores=true")
	}

	// Explicit custom rooms preference (including all_cores:false) is preserved unchanged.
	custom := &ProgramPreferences{data: []byte(`{"home":"rooms","home_room":"example.computers","all_cores":false}`)}
	custom.PromoteBootstrapHome("example.home", true)
	if m := decodePrefsMap(t, custom); m["home"] != "rooms" || m["home_room"] != "example.computers" || m["all_cores"] != false {
		t.Fatalf("custom prefs modified: %+v", m)
	}
}
