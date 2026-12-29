package rooms

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakeCatalogSvc struct {
	mu           sync.Mutex
	snap         CatalogSnapshot
	installed    []string
	removed      []string
	appliedTheme string
	canceled     []string
}

type fakeOnboardingCatalogSvc struct {
	*fakeCatalogSvc
	foldersByCore  map[string][]CatalogFolderMatch
	detectedCalls  []string
	addedFolders   []string
	addErr         error
}

func (f *fakeOnboardingCatalogSvc) DetectCoreFolders(_ context.Context, sourceID, coreID string) ([]CatalogFolderMatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detectedCalls = append(f.detectedCalls, sourceID+":"+coreID)
	list := f.foldersByCore[coreID]
	out := make([]CatalogFolderMatch, len(list))
	copy(out, list)
	return out, nil
}

func (f *fakeOnboardingCatalogSvc) AddCoreFolder(_ context.Context, system, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addErr != nil {
		return f.addErr
	}
	f.addedFolders = append(f.addedFolders, system+":"+path)
	return nil
}

func (f *fakeCatalogSvc) Snapshot(_ context.Context, _ bool) (CatalogSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, nil
}

func (f *fakeCatalogSvc) InstallCore(_ context.Context, sourceID, coreID string) (CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, "core:"+sourceID+":"+coreID)
	return CatalogJobItem{ID: "job-1", Kind: "core", TargetID: coreID, Label: coreID, Phase: "queued"}, nil
}

func (f *fakeCatalogSvc) UpdateCore(ctx context.Context, sourceID, coreID string) (CatalogJobItem, error) {
	return f.InstallCore(ctx, sourceID, coreID)
}

func (f *fakeCatalogSvc) RemoveCore(_ context.Context, coreID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, coreID)
	return nil
}

func (f *fakeCatalogSvc) InstallRoom(_ context.Context, sourceID, roomID string) (CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, "room:"+sourceID+":"+roomID)
	return CatalogJobItem{ID: "job-2", Kind: "room", TargetID: roomID, Label: roomID, Phase: "queued"}, nil
}

func (f *fakeCatalogSvc) InstallTheme(_ context.Context, sourceID, themeID string) (CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = append(f.installed, "theme:"+sourceID+":"+themeID)
	return CatalogJobItem{ID: "job-3", Kind: "theme", TargetID: themeID, Label: themeID, Phase: "queued"}, nil
}

func (f *fakeCatalogSvc) ApplyTheme(_ context.Context, themeID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appliedTheme = themeID
	return nil
}

func (f *fakeCatalogSvc) CancelJob(_ context.Context, jobID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, jobID)
	return true
}

func TestCatalogLuaAPIAndNilFallback(t *testing.T) {
	svc := &fakeCatalogSvc{
		snap: CatalogSnapshot{
			Sources: []CatalogSourceItem{{ID: "official", Label: "FES", Channel: "stable", Official: true}},
			Cores:   []CatalogCoreItem{{SourceID: "official", CoreID: "mister.gameboy", Label: "Game Boy", CoreClass: "handheld", Status: "ready"}},
			Rooms:   []CatalogPackItem{{SourceID: "official", ID: "example.console", Title: "Console"}},
			Themes:  []CatalogPackItem{{SourceID: "official", ID: "paper-light", Title: "Paper Light", UpdateAvailable: true}},
		},
	}

	luaSrc := `
got_snap = false
got_core = false
got_remove = false
got_room = false
got_theme = false
got_apply = false
got_cancel = false

function load()
  catalog.snapshot(true, function(s, err)
    assert(err == nil and #s.cores == 1 and s.cores[1].core_id == "mister.gameboy")
    assert(s.themes[1].update_available == true)
    got_snap = true
  end)
  catalog.install_core("official", "mister.gameboy", function(job, err)
    assert(err == nil and job.id == "job-1")
    got_core = true
  end)
  catalog.remove_core("mister.gameboy", function(ok, err)
    assert(err == nil and ok == true)
    got_remove = true
  end)
  catalog.install_room("official", "example.console", function(job, err)
    assert(err == nil and job.id == "job-2")
    got_room = true
  end)
  catalog.install_theme("official", "paper-light", function(job, err)
    assert(err == nil and job.id == "job-3")
    got_theme = true
  end)
  catalog.apply_theme("paper-light", function(ok, err)
    assert(err == nil and ok == true)
    got_apply = true
  end)
  got_cancel = catalog.cancel("job-1")
end

function draw()
  gfx.clear("#000000")
  if got_snap and got_core and got_remove and got_room and got_theme and got_apply and got_cancel then
    log("all-done")
  end
end
`
	pack := memPack(t, "test.catalog-api", luaSrc, nil)
	inst, err := New(pack, withPresentations(Options{Width: 640, Height: 360, Catalog: svc}))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	done := false
	for time.Now().Before(deadline) {
		inst.Step(time.Now())
		if inst.Err() != nil {
			t.Fatal(inst.Err())
		}
		for _, line := range inst.Logs() {
			if line == "all-done" {
				done = true
				break
			}
		}
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !done {
		t.Fatal("catalog callbacks did not all complete")
	}

	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.appliedTheme != "paper-light" || len(svc.installed) != 3 || len(svc.removed) != 1 || len(svc.canceled) != 1 {
		t.Fatalf("unexpected service state: %+v", svc)
	}

	// Optional CatalogFolderOnboarding interface dispatches detect_folders / add_folder cleanly.
	onbSvc := &fakeOnboardingCatalogSvc{
		fakeCatalogSvc: &fakeCatalogSvc{
			snap: CatalogSnapshot{CanOnboardFolders: true},
		},
		foldersByCore: map[string][]CatalogFolderMatch{
			"mister.gameboy": {{
				Path:         "/media/usb0/games/Gameboy",
				Label:        "usb0/games/Gameboy",
				System:       "gb",
				GameCount:    42,
				AlreadyAdded: false,
			}},
		},
	}
	onbPack := memPack(t, "test.catalog-onboarding-api", `
done = false
function load()
  catalog.snapshot(false, function(s, err)
    assert(err == nil and s.can_onboard_folders == true)
    catalog.detect_folders("official", "mister.gameboy", function(folders, derr)
      assert(derr == nil and #folders == 1)
      assert(folders[1].path == "/media/usb0/games/Gameboy" and folders[1].game_count == 42 and folders[1].already_added == false)
      catalog.add_folder(folders[1].system, folders[1].path, function(ok, aerr)
        assert(aerr == nil and ok == true)
        done = true
      end)
    end)
  end)
end
function draw()
  gfx.clear("#000000")
  if done then log("onboarding-done") end
end
`, nil)
	onbInst, err := New(onbPack, withPresentations(Options{Width: 640, Height: 360, Catalog: onbSvc}))
	if err != nil {
		t.Fatal(err)
	}
	defer onbInst.Close()
	if err := onbInst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, onbInst, func(Frame) bool {
		for _, line := range onbInst.Logs() {
			if line == "onboarding-done" {
				return true
			}
		}
		return false
	})
	if onbInst.Err() != nil {
		t.Fatal(onbInst.Err())
	}
	onbSvc.mu.Lock()
	if len(onbSvc.detectedCalls) != 1 || onbSvc.detectedCalls[0] != "official:mister.gameboy" {
		onbSvc.mu.Unlock()
		t.Fatalf("unexpected detectedCalls: %v", onbSvc.detectedCalls)
	}
	if len(onbSvc.addedFolders) != 1 || onbSvc.addedFolders[0] != "gb:/media/usb0/games/Gameboy" {
		onbSvc.mu.Unlock()
		t.Fatalf("unexpected addedFolders: %v", onbSvc.addedFolders)
	}
	onbSvc.mu.Unlock()

	// Nil CatalogService delivers a clean error without crashing.
	nilPack := memPack(t, "test.catalog-nil", `
got_err = false
function load()
  catalog.snapshot(false, function(s, err)
    if s == nil and err ~= nil then got_err = true; log("nil-err") end
  end)
end
function draw() gfx.clear("#000000") end
`, nil)
	nilInst, err := New(nilPack, withPresentations(Options{Width: 640, Height: 360}))
	if err != nil {
		t.Fatal(err)
	}
	defer nilInst.Close()
	if err := nilInst.Load(); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		nilInst.Step(time.Now())
		if len(nilInst.Logs()) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected error callback when CatalogService is nil")
}
