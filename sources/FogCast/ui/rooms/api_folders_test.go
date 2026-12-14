package rooms

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

type fakeFolderServices struct {
	fakeServices
	mu             sync.Mutex
	settings       hostclient.LibrarySettings
	suggestions    []hostclient.LibraryFolderSuggestion
	scan           hostclient.LibraryScanStatus
	startScan      *hostclient.LibraryScanStatus
	saveScan       *hostclient.LibraryScanStatus
	settingsErr    error
	suggestionsErr error
	scanStatusErr  error
	startScanErr   error
	saveErr        error
	savedRoots     [][]hostclient.LibraryRoot
	saveCalls      int
	startCalls     int
}

func (f *fakeFolderServices) LibrarySettings(context.Context) (hostclient.LibrarySettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settingsErr != nil {
		return hostclient.LibrarySettings{}, f.settingsErr
	}
	return f.settings, nil
}

func (f *fakeFolderServices) SaveLibraryRoots(_ context.Context, roots []hostclient.LibraryRoot) (hostclient.LibrarySettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveCalls++
	if f.saveErr != nil {
		return hostclient.LibrarySettings{}, f.saveErr
	}
	cp := append([]hostclient.LibraryRoot(nil), roots...)
	f.savedRoots = append(f.savedRoots, cp)
	f.settings.Libraries = cp
	if f.saveScan != nil {
		f.scan = *f.saveScan
	}
	return f.settings, nil
}

func (f *fakeFolderServices) LibrarySuggestions(context.Context) ([]hostclient.LibraryFolderSuggestion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.suggestionsErr != nil {
		return nil, f.suggestionsErr
	}
	return append([]hostclient.LibraryFolderSuggestion(nil), f.suggestions...), nil
}

func (f *fakeFolderServices) StartLibraryScan(context.Context) (hostclient.LibraryScanStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	if f.startScanErr != nil {
		return hostclient.LibraryScanStatus{}, f.startScanErr
	}
	if f.startScan != nil {
		f.scan = *f.startScan
	}
	return f.scan, nil
}

func (f *fakeFolderServices) LibraryScanStatus(context.Context) (hostclient.LibraryScanStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scanStatusErr != nil {
		return hostclient.LibraryScanStatus{}, f.scanStatusErr
	}
	return f.scan, nil
}

func TestGamesFoldersLauncherActionAllowed(t *testing.T) {
	if !LauncherActionAllowed("games_folders") {
		t.Fatal("LauncherActionAllowed(games_folders) = false, want true")
	}
	d := Destination{Kind: KindAction, LauncherAction: "games_folders"}
	d.FillCopy()
	if d.Status == "" || d.Action == "" || strings.Contains(d.Status, "not available") {
		t.Fatalf("FillCopy for games_folders = %+v", d)
	}
}

func TestLibraryFoldersUnavailableReturnsError(t *testing.T) {
	script := `
done = false
err_msg = ""
function load()
  library.folders_state(function(state, err)
    done = true
    err_msg = err or ""
  end)
end
function draw()
  gfx.text(done and err_msg or "waiting", 10, 10, { size = 18 })
end
`
	r := newRoom(t, memPack(t, "folders.unavailable", script, nil), Options{Services: &fakeServices{}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "not available") })
	if !strings.Contains(frameText(f), "not available") {
		t.Fatalf("unexpected frame: %s", frameText(f))
	}
}

func TestLibraryFoldersReadsAvailableToEveryRoom(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-main", System: "zx81", Root: "/media/fat/games/ZX81"},
			},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "games/Spectrum", Path: "/media/fat/games/Spectrum", RelPath: "games/Spectrum", GameCount: 14},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 2,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "zx81-main", System: "zx81", State: "scanning", Checked: 7, Games: 3, Unrecognised: 1},
			},
		},
	}
	script := `
    status = "init"
function load()
  library.folders_state(function(state, err)
    if err then status = "err:" .. err return end
    local sug = state.suggestions[1]
    local sc = state.scan.by_system.zx81
    library.scan_status(function(direct, scan_err)
      if scan_err then status = "scan_err:" .. scan_err return end
      status = string.format("lib=%s sug=%s:%d scan=%s:%d:%d direct=%d:%s",
        state.libraries[1].system, sug.path, sug.game_count, sc.state, sc.checked, sc.unrecognised,
        direct.generation, tostring(direct.running))
    end)
  end)
end
function draw()
  gfx.text(status, 10, 10, { size = 18 })
end
`
	r := newRoom(t, memPack(t, "folders.roundtrip", script, nil), Options{Services: svc})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "direct=2:true") })
	text := frameText(f)
	for _, want := range []string{
		"lib=zx81",
		"sug=/media/fat/games/Spectrum:14",
		"scan=scanning:7:1",
		"direct=2:true",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if len(svc.savedRoots) != 0 || svc.startCalls != 0 {
		t.Fatalf("savedRoots=%+v startCalls=%d", svc.savedRoots, svc.startCalls)
	}
}

func TestLibrarySaveFoldersDeniedOutsideBuiltInSetupRoom(t *testing.T) {
	script := `
msg = "waiting"
function load()
  library.save_folders({ { system = "spectrum", root = "/games/spectrum" } }, function(_, err)
    msg = err or "saved"
  end)
end
function draw()
  gfx.text(msg, 10, 10, { size = 18 })
end
`
	for _, tc := range []struct {
		name     string
		id       string
		source   string
		revision string
	}{
		{name: "untrusted_room", id: "untrusted.save-folders"},
		{name: "installed_setup_room_override", id: setupFoldersRoomID, source: "/installed/setup-folders", revision: "snapshot-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initialRoot := hostclient.LibraryRoot{ID: "c64", System: "c64", Root: "/games/c64"}
			svc := &fakeFolderServices{
				settings: hostclient.LibrarySettings{Libraries: []hostclient.LibraryRoot{initialRoot}},
				scan:     hostclient.LibraryScanStatus{Generation: 7, Running: true},
			}
			pack := memPack(t, tc.id, script, nil)
			if tc.source != "" {
				pack.Source = tc.source
			}
			pack.Revision = tc.revision
			r := newRoom(t, pack, Options{Services: svc})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			f := stepUntil(t, r, func(f Frame) bool {
				return strings.Contains(frameText(f), "only available in the built-in setup room")
			})
			if !strings.Contains(frameText(f), "only available in the built-in setup room") {
				t.Fatalf("unexpected denial: %s", frameText(f))
			}
			svc.mu.Lock()
			defer svc.mu.Unlock()
			if len(svc.savedRoots) != 0 || svc.startCalls != 0 {
				t.Fatalf("denied call changed roots or started scans: savedRoots=%+v startCalls=%d", svc.savedRoots, svc.startCalls)
			}
			if len(svc.settings.Libraries) != 1 || svc.settings.Libraries[0] != initialRoot || svc.scan.Generation != 7 || !svc.scan.Running {
				t.Fatalf("denied call changed library state: settings=%+v scan=%+v", svc.settings, svc.scan)
			}
		})
	}
}

func TestLibrarySaveFoldersRejectsLooseRoomRootSpoof(t *testing.T) {
	t.Chdir(t.TempDir())
	const source = "embedded:setup-folders"
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ManifestName), manifest(setupFoldersRoomID), 0o600); err != nil {
		t.Fatal(err)
	}
	mainLua := `
msg = "waiting"
function load()
  library.save_folders({ { system = "spectrum", root = "/games/spectrum" } }, function(_, err)
    msg = err or "saved"
  end)
end
function draw()
  gfx.text(msg, 10, 10, { size = 18 })
end
`
	if err := os.WriteFile(filepath.Join(source, "main.lua"), []byte(mainLua), 0o600); err != nil {
		t.Fatal(err)
	}

	loose, err := LoadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	pack, ok := NewIndex(Examples(), loose).Find(setupFoldersRoomID)
	if !ok {
		t.Fatal("room root did not load the spoof pack")
	}
	if pack.Source != source || pack.Revision != "" || pack.embeddedExample {
		t.Fatalf("loaded spoof provenance = source %q revision %q embedded %t", pack.Source, pack.Revision, pack.embeddedExample)
	}

	initialRoot := hostclient.LibraryRoot{ID: "c64", System: "c64", Root: "/games/c64"}
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{Libraries: []hostclient.LibraryRoot{initialRoot}},
		scan:     hostclient.LibraryScanStatus{Generation: 7, Running: true},
	}
	r := newRoom(t, pack, Options{Services: svc})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "only available in the built-in setup room")
	})
	if !strings.Contains(frameText(f), "only available in the built-in setup room") {
		t.Fatalf("unexpected spoof denial: %s", frameText(f))
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.saveCalls != 0 || len(svc.savedRoots) != 0 || svc.startCalls != 0 {
		t.Fatalf("spoofed call reached save or started scans: saveCalls=%d savedRoots=%+v startCalls=%d", svc.saveCalls, svc.savedRoots, svc.startCalls)
	}
	if len(svc.settings.Libraries) != 1 || svc.settings.Libraries[0] != initialRoot || svc.scan.Generation != 7 || !svc.scan.Running {
		t.Fatalf("spoofed call changed library state: settings=%+v scan=%+v", svc.settings, svc.scan)
	}
}

func TestLibrarySaveFoldersAllowedForEmbeddedSetupRoom(t *testing.T) {
	pack := examplePack(t, setupFoldersRoomID)
	if !pack.embeddedExample {
		t.Fatal("built-in setup room lacks embedded provenance")
	}
	svc := &fakeFolderServices{}
	r := newRoom(t, pack, Options{Services: svc})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if err := r.L.DoString(`
save_result = "waiting"
library.save_folders({ { system = "spectrum", root = "/games/spectrum" } }, function(_, err)
  save_result = err or "saved"
end)
`); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool {
		return r.L.GetGlobal("save_result").String() == "saved"
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.saveCalls != 1 || len(svc.savedRoots) != 1 || len(svc.savedRoots[0]) != 1 || svc.savedRoots[0][0].System != "spectrum" || svc.savedRoots[0][0].Root != "/games/spectrum" {
		t.Fatalf("embedded setup save did not reach service: %+v", svc.savedRoots)
	}
}

func TestLibraryFoldersStateAndScanStatusTolerateOptional404ForAnyRoom(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{{ID: "c64", System: "c64", Root: "/games/c64"}},
		},
		suggestionsErr: hostclient.APIStatusError(http.StatusNotFound, nil),
		scanStatusErr:  hostclient.APIStatusError(http.StatusNotFound, nil),
	}
	script := `
msg = "waiting"
function load()
  library.folders_state(function(state, err)
    if err then msg = "err:" .. err return end
    library.scan_status(function(scan, scan_err)
      if scan_err then msg = "scan_err:" .. scan_err return end
      msg = "libs=" .. #state.libraries .. " sugs=" .. #state.suggestions ..
        " state_scan=" .. tostring(state.scan.running) .. " direct_scan=" .. tostring(scan.running)
    end)
  end)
end
function draw()
  gfx.text(msg, 10, 10, { size = 18 })
end
`
	r := newRoom(t, memPack(t, "folders.validate", script, nil), Options{Services: svc})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "libs=1") })
	text := frameText(f)
	if !strings.Contains(text, "libs=1 sugs=0 state_scan=false direct_scan=false") {
		t.Fatalf("unexpected validation output: %s", text)
	}
}

func TestLibraryDirectScanCallsTolerateOptionalRoutesOnly(t *testing.T) {
	for _, method := range []string{"start_scan", "scan_status"} {
		for _, tc := range []struct {
			status   int
			wantText string
		}{
			{status: http.StatusNotFound, wantText: "ok=0:false"},
			{status: http.StatusMethodNotAllowed, wantText: "ok=0:false"},
			{status: http.StatusNotImplemented, wantText: "ok=0:false"},
			{status: http.StatusInternalServerError, wantText: "error"},
		} {
			t.Run(method+"_"+http.StatusText(tc.status), func(t *testing.T) {
				svc := &fakeFolderServices{}
				statusErr := hostclient.APIStatusError(tc.status, nil)
				if method == "start_scan" {
					svc.startScanErr = statusErr
				} else {
					svc.scanStatusErr = statusErr
				}
				script := `
msg = "waiting"
function load()
  library.` + method + `(function(scan, err)
    if err then msg = "error" else msg = string.format("ok=%d:%s", scan.generation, tostring(scan.running)) end
  end)
end
function draw()
  gfx.text(msg, 10, 10, { size = 18 })
end
`
				r := newRoom(t, memPack(t, "folders.optional-scan", script, nil), Options{Services: svc})
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(r.Close)
				f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), tc.wantText) })
				if !strings.Contains(frameText(f), tc.wantText) {
					t.Fatalf("got %q, want %q", frameText(f), tc.wantText)
				}
			})
		}
	}
}
