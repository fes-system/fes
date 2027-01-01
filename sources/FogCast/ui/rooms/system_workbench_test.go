package rooms

import (
	"context"
	"encoding/json"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
)

func loadSystemWorkbench(t *testing.T, svc Services, gameID, coreID string) *Instance {
	t.Helper()
	if _, ok := svc.(HardwareServices); !ok {
		svc = c64ServicesWithEmptyHardware{Services: svc}
	}
	r := newRoom(t, examplePack(t, "example.system"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: gameID, InitialCoreID: coreID,
	})
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSystemWorkbenchEmptyLibrarySetsUpEveryPlayableModel(t *testing.T) {
	r := loadSystemWorkbench(t, &fakeServices{}, "", "")
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Set up ZX81") })
	families := [][]string{
		{"fes.zx81", "fes.zx80", "fes.ts1000", "fes.ts1500"},
		{"fes.spectrum", "fes.spectrum128", "fes.spectrum-plus3", "fes.pentagon"},
		{"fes.atari-st"},
		{"fes.c64", "fes.c64-early-ntsc", "fes.c64-ntsc", "fes.c64-pal-n", "fes.c64c", "fes.c64c-ntsc"},
		{"fes.pcxt-dos"}, {"fes.pc386"}, {"fes.apple2"}, {"fes.coleco"}, {"fes.sms"}, {"fes.sg1000"},
		{"fes.pong"}, {"fes.ramtest"}, {"fes.riscv"},
	}
	for familyIndex, variants := range families {
		for i, id := range variants {
			r.Activate("setup")
			acts := r.TakeActions()
			if len(acts) != 1 || acts[0].Kind != ActionHardwareSetup || acts[0].CoreID != id {
				t.Fatalf("setup %s: %+v", id, acts)
			}
			r.Activate("start")
			if acts := r.TakeActions(); len(acts) != 0 {
				t.Fatalf("empty system %s launched %+v", id, acts)
			}
			if i+1 < len(variants) {
				r.Activate("variant")
				want := workbenchSetupLabel(variants[i+1])
				stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), want) })
			}
		}
		r.Activate("system")
		want := "Set up system"
		if familyIndex == len(families)-1 {
			want = "Set up TS1500" // The last selected Sinclair variant is retained.
		}
		stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), want) })
	}
	// Returning to a family restores its last browsed variant.
	r.Activate("setup")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].CoreID != "fes.ts1500" {
		t.Fatalf("ZX81 family forgot its variant: %+v", acts)
	}
}

func workbenchSetupLabel(coreID string) string {
	switch coreID {
	case "fes.zx81":
		return "Set up ZX81"
	case "fes.zx80":
		return "Set up ZX80"
	case "fes.ts1000":
		return "Set up TS1000"
	case "fes.ts1500":
		return "Set up TS1500"
	default:
		return "Set up system"
	}
}

func TestSystemWorkbenchSelectedModelMediaAndEditionKeepExactEntry(t *testing.T) {
	pkg, media := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	base := preparedComputer("spectrum-title", "Spectrum title", "fes.spectrum-plus3")
	base.PackageID, base.VariantCount = pkg, 2
	base.Media = []hostclient.SlotMedia{{Unit: 1, Role: "disk", MediaID: media}}
	edition := base
	edition.ID, edition.Region, edition.VariantCount = "spectrum-edition", "Europe", 0
	base.Variants = []hostclient.Game{edition}
	first := preparedComputer("apple-title", "Apple title", "fes.apple2")
	r := loadSystemWorkbench(t, &fakeServices{games: []hostclient.Game{first, base}}, edition.ID, base.CoreID)
	frame := stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Europe") && strings.Contains(frameText(f), "Media for next start")
	})
	text := frameText(frame)
	for _, want := range []string{"ZX Spectrum +3", "Disk .dsk", media[:8], "Europe"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, ".trd") || strings.Contains(text, "Apple title") {
		t.Fatalf("wrong model/media guidance\n%s", text)
	}
	r.Activate("media")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionHardwareMedia || acts[0].GameID != edition.ID || acts[0].CoreID != base.CoreID || acts[0].PackageID != pkg || acts[0].ExpectedMediaID != media {
		t.Fatalf("media binding %+v", acts)
	}
	r.Activate("expansions")
	acts = r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionHardwareExpansions || acts[0].GameID != edition.ID || acts[0].PackageID != pkg {
		t.Fatalf("expansion binding %+v", acts)
	}
	r.Activate("start")
	acts = r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != edition.ID {
		t.Fatalf("edition launch %+v", acts)
	}
}

func TestSystemWorkbenchNamesSavedMediaByRole(t *testing.T) {
	for _, tc := range []struct{ core, role, label string }{
		{"fes.spectrum-plus3", "disk", "Disk .dsk"},
		{"fes.pentagon", "disk", "Disk .trd"},
		{"fes.c64", "disk", "Disk .d64"},
		{"fes.c64-ntsc", "disk", "Disk .d64"},
		{"fes.pcxt-dos", "disk", "Disk .img"},
		{"fes.pc386", "hard-disk", "Hard disk .img"},
		{"fes.spectrum", "cassette", "Tape or snapshot"},
		{"fes.spectrum-plus3", "cassette", "Tape or snapshot"},
		{"fes.zx81", "blob", "Cassette .p"},
		{"fes.coleco", "blob", "Linked cartridge"},
	} {
		t.Run(tc.core+"/"+tc.role, func(t *testing.T) {
			game := preparedComputer("saved-media", "Saved machine", tc.core)
			game.PackageID = strings.Repeat("a", 64)
			game.Media = []hostclient.SlotMedia{{Unit: 0, Role: tc.role, MediaID: strings.Repeat("b", 64)}}
			r := loadSystemWorkbench(t, &fakeServices{games: []hostclient.Game{game}}, game.ID, tc.core)
			want := tc.label + "  ·  " + game.Media[0].MediaID[:8]
			frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Saved machine") && frameHas(f, workbenchSetupLabel(tc.core)) })
			if !frameHas(frame, want) {
				t.Fatalf("saved %s media lacks its own label %q:\n%s", tc.role, want, frameText(frame))
			}
			if tc.core == "fes.pc386" && (!frameHas(frame, "Choose a machine setup and hard disk image") || frameHas(frame, "In development")) {
				t.Fatalf("PC 386 setup has stale guidance:\n%s", frameText(frame))
			}
		})
	}
}

// A port's catalog presentation names no media and no hint. The workbench
// opens over its running game all the same (it failed on a DE25 kit when
// Select was pressed in a Game Boy game).
func TestSystemWorkbenchOpensOverARunningPort(t *testing.T) {
	// The kit host's entry for a scanned cartridge is not in library pages.
	entry := preparedComputer("fpga-cartridge", "Scanned cartridge", "mister.nes")
	entry.Media = []hostclient.SlotMedia{{Unit: 0, Role: "blob", MediaID: strings.Repeat("b", 64)}}
	open := func(t *testing.T, svc Services, gameID string) *Instance {
		r := newRoom(t, examplePack(t, "example.system"), Options{
			Services: svc, Width: 1280, Height: 720, InitialGameID: gameID, InitialCoreID: entry.CoreID, CorePresentations: presentationsWithPort,
		})
		r.SetSessionState("active")
		r.SetOverlay(true)
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		return r
	}
	host := &c64Host{fakeServices: fakeServices{details: map[string]hostclient.Game{entry.ID: entry}}}
	host.snap.Session = &hostclient.SessionResult{ID: "port-session", State: "active", GameID: entry.ID}
	r := open(t, host, entry.ID)
	frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Stop machine") })
	for _, want := range []string{"NES SETUP", "Scanned cartridge", "Media  ·  bbbbbbbb"} {
		if !frameHas(frame, want) {
			t.Fatalf("in-game menu of a port lacks %q:\n%s", want, frameText(frame))
		}
	}
	r.Activate("resume")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionResumeSession {
		t.Fatalf("resume %+v", acts)
	}
	// Without an entry the page still says what the system would take.
	r = open(t, c64ServicesWithEmptyHardware{Services: &fakeServices{}}, "")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Media  ·  none saved") && frameHas(f, "Return to play") })
}

func TestSystemWorkbenchShowsMultipleSavedMediaSlots(t *testing.T) {
	game := preparedComputer("multi-slot", "Multi PC", "fes.pc386")
	game.PackageID = strings.Repeat("a", 64)
	hdd := strings.Repeat("1", 64)
	floppyA := strings.Repeat("2", 64)
	cd := strings.Repeat("3", 64)
	game.Media = []hostclient.SlotMedia{
		{Unit: 0, Role: "hard-disk", MediaID: hdd},
		{Unit: 1, Role: "floppy", MediaID: floppyA},
		{Unit: 3, Role: "cd", MediaID: cd},
	}
	r := loadSystemWorkbench(t, &fakeServices{games: []hostclient.Game{game}}, game.ID, "fes.pc386")
	frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Multi PC") && frameHas(f, workbenchSetupLabel("fes.pc386")) })
	for _, want := range []string{"Hard disk .img  ·  " + hdd[:8], "Floppy A:  ·  " + floppyA[:8], "CD-ROM  ·  " + cd[:8]} {
		if !frameHas(frame, want) {
			t.Fatalf("workbench missing slot %q:\n%s", want, frameText(frame))
		}
	}
}

// amigaPresentations adds an Amiga, whose media profile takes .adf disks.
func amigaPresentations() []corecatalog.CoreV2 {
	out := append(coreinfotest.Cores(), corecatalog.CoreV2{
		CoreID: "fes.amiga", Label: "Amiga 500", System: "amiga", FamilyID: "fes.amiga",
		CoreClass:    corecatalog.ClassComputer,
		MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".adf"}},
		Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Mark: "A500", Model: "A500", Media: "Disk .adf"},
	})
	coreinfo.SortPresented(out)
	return out
}

// An Amiga's floppy slots carry its own drive names on both screens.
func TestAmigaFloppySlotsNameTheirDrives(t *testing.T) {
	game := preparedComputer("two-disks", "Two disks", "fes.amiga")
	game.PackageID = strings.Repeat("a", 64)
	df0, df1 := strings.Repeat("2", 64), strings.Repeat("3", 64)
	game.Media = []hostclient.SlotMedia{
		{Unit: 1, Role: "floppy", MediaID: df0},
		{Unit: 2, Role: "floppy", MediaID: df1},
	}
	svc := c64ServicesWithEmptyHardware{Services: &fakeServices{games: []hostclient.Game{game}}}
	for _, tc := range []struct {
		pack string
		want []string
	}{
		{"example.system", []string{"Floppy DF0:  ·  " + df0[:8], "Floppy DF1:  ·  " + df1[:8]}},
		{"example.core", []string{"Choose a disk for DF0:\n", "Choose a disk for DF1:\n"}},
	} {
		r := newRoom(t, examplePack(t, tc.pack), Options{
			Services: svc, Width: 1280, Height: 720, InitialGameID: game.ID, InitialCoreID: "fes.amiga",
			CorePresentations: amigaPresentations,
		})
		r.SetSessionState("idle")
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		if tc.pack == "example.core" {
			stepUntil(t, r, coreScreenSettled)
			r.Input("details")
		}
		frame := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), tc.want[0]) })
		for _, want := range tc.want {
			if !strings.Contains(frameText(frame), want) {
				t.Fatalf("%s lacks %q:\n%s", tc.pack, want, frameText(frame))
			}
		}
		if text := frameText(frame); strings.Contains(text, "Floppy A") || strings.Contains(text, "Floppy B") {
			t.Fatalf("%s names a PC drive:\n%s", tc.pack, text)
		}
	}
}

func TestSystemWorkbenchKeepsRunningMachineForLiveMediaAndResume(t *testing.T) {
	game := preparedComputer("c64-game", "C64 game", "fes.c64")
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
	host.snap.Session = c64DiskSession(game.ID)
	r := loadSystemWorkbench(t, host, game.ID, game.CoreID)
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Stop machine") })
	r.Activate("disk")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionOpenTape || acts[0].SessionID != "c64-session" || acts[0].MediaBinding.Generation != 7 {
		t.Fatalf("live picker binding %+v", acts)
	}
	r.Activate("resume")
	acts = r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionResumeSession {
		t.Fatalf("resume %+v", acts)
	}
	r.Activate("setup")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("active machine offered next setup %+v", acts)
	}
}

func TestSystemWorkbenchResumeRefreshesAddedLibraryEntries(t *testing.T) {
	game := preparedComputer("new-title", "New title", "fes.apple2")
	svc := &fakeServices{details: map[string]hostclient.Game{}}
	r := loadSystemWorkbench(t, svc, "", game.CoreID)
	stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Set up this system to begin") && strings.Contains(frameText(f), "Set up system")
	})
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareSetup || acts[0].CoreID != game.CoreID {
		t.Fatalf("empty workbench Confirm must offer setup for this system: %+v", acts)
	}
	// A setup operation adds an entry while the workbench is covered by its
	// native picker. Resuming must reread library entries as well as hardware.
	svc.mu.Lock()
	svc.games = []hostclient.Game{game}
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), game.Title) })
	r.Activate("start")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != game.ID {
		t.Fatalf("new entry launch %+v", acts)
	}
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	r.Step(time.Unix(3, 0))
}

type delayedFirstWorkbenchQueryServices struct {
	*fakeServices
	firstResult []hostclient.Game
	started     chan struct{}
	release     chan struct{}
	mu          sync.Mutex
	calls       int
	releaseOnce sync.Once
}

func (s *delayedFirstWorkbenchQueryServices) QueryGames(ctx context.Context, q hostclient.GameListQuery, limit int) ([]hostclient.Game, bool, error) {
	s.mu.Lock()
	s.calls++
	first := s.calls == 1
	s.mu.Unlock()
	if first {
		close(s.started)
		select {
		case <-s.release:
			return append([]hostclient.Game(nil), s.firstResult...), false, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	return s.fakeServices.QueryGames(ctx, q, limit)
}

func (s *delayedFirstWorkbenchQueryServices) releaseFirst() {
	s.releaseOnce.Do(func() { close(s.release) })
}

type delayedWorkbenchGameServices struct {
	*fakeServices
	blockedID   string
	detail      hostclient.Game
	started     chan struct{}
	release     chan struct{}
	returned    chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func (s *delayedWorkbenchGameServices) Game(ctx context.Context, id string) (hostclient.Game, error) {
	if id != s.blockedID {
		return s.fakeServices.Game(ctx, id)
	}
	s.startOnce.Do(func() { close(s.started) })
	select {
	case <-s.release:
		close(s.returned)
		return s.detail, nil
	case <-ctx.Done():
		close(s.returned)
		return hostclient.Game{}, ctx.Err()
	}
}

func (s *delayedWorkbenchGameServices) releaseDetail() {
	s.releaseOnce.Do(func() { close(s.release) })
}

func stepUntilWorkbenchSignal(t *testing.T, r *Instance, signal <-chan struct{}, description string) {
	t.Helper()
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		r.Step(time.Now())
		select {
		case <-signal:
			return
		default:
			time.Sleep(time.Millisecond)
		}
	}
	t.Fatalf("%s did not arrive", description)
}

func waitForWorkbenchPending(t *testing.T, r *Instance, game bool) {
	t.Helper()
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		r.pendingMu.Lock()
		found := false
		for _, result := range r.pending {
			if (game && result.game != nil) || (!game && result.games != nil) {
				found = true
				break
			}
		}
		r.pendingMu.Unlock()
		if found {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("workbench library result did not reach the room")
}

func TestSystemWorkbenchIgnoresStaleLibraryQuery(t *testing.T) {
	old := preparedComputer("old-catalog-title", "Old catalog title", "fes.apple2")
	newer := preparedComputer("new-catalog-title", "New catalog title", "fes.apple2")
	svc := &delayedFirstWorkbenchQueryServices{
		fakeServices: &fakeServices{games: []hostclient.Game{newer}},
		firstResult:  []hostclient.Game{old},
		started:      make(chan struct{}),
		release:      make(chan struct{}),
	}
	defer svc.releaseFirst()
	r := loadSystemWorkbench(t, svc, "", "fes.apple2")
	stepUntilWorkbenchSignal(t, r, svc.started, "initial library query")
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, newer.Title) })
	svc.releaseFirst()
	waitForWorkbenchPending(t, r, false)
	frame := r.Step(time.Now())
	if !frameHas(frame, newer.Title) || frameHas(frame, old.Title) {
		t.Fatalf("stale query replaced the refreshed workbench:\n%s", frameText(frame))
	}
}

func TestSystemWorkbenchIgnoresStaleEditionCallback(t *testing.T) {
	old := preparedComputer("old-grouped-title", "Old grouped title", "fes.apple2")
	old.VariantCount = 2
	detail := old
	detail.Title = "Old grouped detail"
	newer := preparedComputer("new-edition-title", "New edition title", "fes.apple2")
	svc := &delayedWorkbenchGameServices{
		fakeServices: &fakeServices{games: []hostclient.Game{old}},
		blockedID:    old.ID,
		detail:       detail,
		started:      make(chan struct{}),
		release:      make(chan struct{}),
		returned:     make(chan struct{}),
	}
	defer svc.releaseDetail()
	r := loadSystemWorkbench(t, svc, "", "fes.apple2")
	stepUntilWorkbenchSignal(t, r, svc.started, "grouped-edition lookup")
	svc.mu.Lock()
	svc.games = []hostclient.Game{newer}
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, newer.Title) })
	svc.releaseDetail()
	select {
	case <-svc.returned:
	case <-time.After(testwait.Timeout):
		t.Fatal("grouped-edition lookup did not return")
	}
	waitForWorkbenchPending(t, r, true)
	frame := r.Step(time.Now())
	if !frameHas(frame, newer.Title) || frameHas(frame, old.Title) || frameHas(frame, detail.Title) {
		t.Fatalf("stale edition callback replaced the refreshed workbench:\n%s", frameText(frame))
	}
}

func TestSystemWorkbenchLibraryErrorSurvivesModelNavigation(t *testing.T) {
	old := preparedComputer("old-spectrum-title", "Old Spectrum title", "fes.spectrum")
	svc := &fakeServices{games: []hostclient.Game{old}}
	r := loadSystemWorkbench(t, svc, "", old.CoreID)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, old.Title) })
	svc.mu.Lock()
	svc.err = context.DeadlineExceeded
	svc.mu.Unlock()
	r.Resume()
	frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, context.DeadlineExceeded.Error()) })
	if frameHas(frame, old.Title) {
		t.Fatalf("failed refresh kept the old catalog:\n%s", frameText(frame))
	}
	r.Activate("variant")
	frame = r.Step(time.Now())
	if !frameHas(frame, context.DeadlineExceeded.Error()) || frameHas(frame, old.Title) {
		t.Fatalf("variant navigation hid the library error:\n%s", frameText(frame))
	}
	r.Activate("system")
	frame = r.Step(time.Now())
	if !frameHas(frame, context.DeadlineExceeded.Error()) || frameHas(frame, old.Title) {
		t.Fatalf("Next system hid the library error:\n%s", frameText(frame))
	}
}

func TestSystemWorkbenchSuccessfulRefreshClearsLibraryError(t *testing.T) {
	game := preparedComputer("recovered-title", "Recovered title", "fes.apple2")
	svc := &fakeServices{games: []hostclient.Game{game}}
	r := loadSystemWorkbench(t, svc, "", game.CoreID)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, game.Title) })

	svc.mu.Lock()
	svc.err = context.DeadlineExceeded
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, context.DeadlineExceeded.Error()) })

	svc.mu.Lock()
	svc.err = nil
	svc.mu.Unlock()
	r.Resume()
	frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, game.Title) })
	if frameHas(frame, context.DeadlineExceeded.Error()) {
		t.Fatalf("successful refresh left the previous library error visible:\n%s", frameText(frame))
	}
}

func TestSystemWorkbenchFailedRefreshPreservesSelectionOnUnload(t *testing.T) {
	game := preparedComputer("saved-after-error", "Saved after error", "fes.apple2")
	path := filepath.Join(t.TempDir(), "room.json")
	svc := &fakeServices{games: []hostclient.Game{game}}
	r := newRoom(t, examplePack(t, "example.system"), Options{
		Services:  c64ServicesWithEmptyHardware{Services: svc},
		StorePath: path, Width: 1280, Height: 720, InitialGameID: game.ID, InitialCoreID: game.CoreID,
	})
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, game.Title) })

	svc.mu.Lock()
	svc.err = context.DeadlineExceeded
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, context.DeadlineExceeded.Error()) })
	r.Close()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Navigation struct {
			CoreID      string `json:"core_id"`
			GameID      string `json:"game_id"`
			EditionID   string `json:"edition_id"`
			CoreChoices map[string]struct {
				GameID    string `json:"game_id"`
				EditionID string `json:"edition_id"`
			} `json:"core_choices"`
		} `json:"navigation"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	choice := state.Navigation.CoreChoices[game.CoreID]
	if state.Navigation.CoreID != game.CoreID || state.Navigation.GameID != game.ID || state.Navigation.EditionID != game.ID || choice.GameID != game.ID || choice.EditionID != game.ID {
		t.Fatalf("failed refresh erased saved selection: navigation=%+v core choice=%+v", state.Navigation, choice)
	}
}

func TestSystemWorkbenchSavesPlacedSelectionOnUnload(t *testing.T) {
	game := preparedComputer("placed-setup", "Placed setup", "fes.apple2")
	path := filepath.Join(t.TempDir(), "room.json")
	r := newRoom(t, examplePack(t, "example.system"), Options{
		Services:  c64ServicesWithEmptyHardware{Services: &fakeServices{games: []hostclient.Game{game}}},
		StorePath: path, Width: 1280, Height: 720, InitialGameID: game.ID, InitialCoreID: game.CoreID,
	})
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, game.Title) })
	r.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Navigation struct {
			CoreID    string `json:"core_id"`
			GameID    string `json:"game_id"`
			EditionID string `json:"edition_id"`
		} `json:"navigation"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Navigation.CoreID != game.CoreID || state.Navigation.GameID != game.ID || state.Navigation.EditionID != game.ID {
		t.Fatalf("unload did not save the placed selection: %+v", state.Navigation)
	}
}

func TestSystemWorkbenchUnknownCoreDoesNotImpersonateZX81(t *testing.T) {
	const unknown = "fes.future-system"
	r := newRoom(t, examplePack(t, "example.system"), Options{
		Services: c64ServicesWithEmptyHardware{Services: &fakeServices{}},
		Width:    1280, Height: 720, InitialCoreID: unknown,
	})
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, unknown) })
	if frameHas(frame, "ZX81") {
		t.Fatalf("unknown core used the ZX81 setup:\n%s", frameText(frame))
	}
	r.Activate("setup")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("unknown core offered setup %+v", acts)
	}
}

func TestSystemWorkbenchRefreshRetainsChangedMachineAndEdition(t *testing.T) {
	for _, action := range []string{"machine", "edition"} {
		t.Run(action, func(t *testing.T) {
			first := preparedComputer("first-title", "First title", "fes.c64")
			second := preparedComputer("second-title", "Second title", "fes.c64")
			if action == "edition" {
				first.VariantCount = 2
				first.Variants = []hostclient.Game{second}
			}
			r := loadSystemWorkbench(t, &fakeServices{games: []hostclient.Game{first, second}}, first.ID, first.CoreID)
			stepUntil(t, r, func(f Frame) bool {
				return strings.Contains(frameText(f), first.Title) && strings.Contains(frameText(f), "Start machine")
			})
			r.Activate(action)
			stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), second.Title) })
			r.Resume()
			// Wait for the refreshed library reply before drawing: the old
			// frame still contains the second title while that reply is in flight.
			deadline := time.Now().Add(testwait.Timeout)
			for {
				r.pendingMu.Lock()
				ready := false
				for _, result := range r.pending {
					ready = ready || result.games != nil
				}
				r.pendingMu.Unlock()
				if ready {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("library refresh did not complete")
				}
				time.Sleep(time.Millisecond)
			}
			frame := stepUntil(t, r, func(f Frame) bool {
				return strings.Contains(frameText(f), second.Title) && strings.Contains(frameText(f), "Start machine")
			})
			if strings.Contains(frameText(frame), "no longer available") {
				t.Fatalf("changed selection was treated as missing: %s", frameText(frame))
			}
			r.Activate("start")
			acts := r.TakeActions()
			if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != second.ID {
				t.Fatalf("refreshed selection %+v", acts)
			}
		})
	}
}

func preparedComputer(id, title, coreID string) hostclient.Game {
	return hostclient.Game{
		ID: id, Title: title, System: "fpga", CoreID: coreID,
		State: "available", RootOnline: true, Launchable: true,
	}
}

func assertRowContrast(t *testing.T, frame Frame) {
	t.Helper()
	var rows int
	for _, op := range frame.Ops {
		if op.Kind != OpText || op.Text == "" {
			continue
		}
		plate := frame.Clear
		for _, under := range frame.Ops {
			if under.Kind != OpRect {
				continue
			}
			if op.X >= under.X && op.Y >= under.Y && op.X < under.X+under.W && op.Y < under.Y+under.H {
				plate = under.Color
			}
		}
		ratio := ContrastRatio(op.Color, plate)
		if ratio < 7 {
			t.Fatalf("text %q contrast %.2f against plate #%02x%02x%02x", op.Text, ratio, plate.R, plate.G, plate.B)
		}
		if op.Size >= 22 {
			rows++
		}
	}
	if rows == 0 && !strings.Contains(frameText(frame), "No prepared") {
		t.Fatal("no row text to check")
	}
}
