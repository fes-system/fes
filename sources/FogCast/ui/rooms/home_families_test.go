package rooms

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/testwait"
)

// homeServices answers Home's admitted computer and library reads.
type homeServices struct {
	fakeServices
	computers   []hostclient.ShelfComputer
	hardwareErr error
	recents     []hostclient.Game
	builtIn     []string
	biosSizes   map[string][]int64
	missingBIOS []string
}

func (s *homeServices) Hardware(context.Context) (hostclient.HardwareSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return hostclient.HardwareSnapshot{Computers: append([]hostclient.ShelfComputer(nil), s.computers...), BuiltInFirmware: append([]string(nil), s.builtIn...), BIOSSizes: s.biosSizes, MissingBIOS: s.missingBIOS}, s.hardwareErr
}

func (*homeServices) SelectCoreEntryExpansion(context.Context, string, string, string, string) (hostclient.CoreEntryExpansion, error) {
	return hostclient.CoreEntryExpansion{}, errors.New("Home must not change hardware")
}

func computerEntry(id, coreID, reason string) hostclient.ShelfComputer {
	return hostclient.ShelfComputer{GameID: id, CoreID: coreID, PackageID: coreZXID, Ready: reason == "", UnavailableReason: reason}
}

func (s *homeServices) setLibraryError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *homeServices) QueryGames(ctx context.Context, q hostclient.GameListQuery, max int) ([]hostclient.Game, bool, error) {
	if q.Collection == "recents" {
		games := make([]hostclient.Game, 0, len(s.recents))
		if len(q.CoreIDs) > 0 {
			wanted := make(map[string]struct{}, len(q.CoreIDs))
			for _, coreID := range q.CoreIDs {
				wanted[coreID] = struct{}{}
			}
			for _, game := range s.recents {
				if _, ok := wanted[game.CoreID]; ok {
					games = append(games, game)
				}
			}
		} else {
			games = append(games, s.recents...)
		}
		if max > 0 && len(games) > max {
			games = games[:max]
		}
		return games, false, nil
	}
	return s.fakeServices.QueryGames(ctx, q, max)
}

// homeSettled waits for both the data and the completed Home picture.
func homeSettled(r *Instance) bool {
	d := r.Destination()
	if (d.Kind != KindFamily && d.Kind != KindGame) || d.Availability == AvailChecking || d.Availability == "" {
		return false
	}
	// An admitted family can now be usable before the kit shelf finishes.
	// Tests waiting for the fully settled picture must wait for every source.
	work := r.work
	r.work = nil
	err := r.CheckGlobal(`require("families").settled()`)
	r.work = work
	if err != nil {
		return false
	}
	// The probe draws every family; there are at least the six defaults.
	families := 0
	for _, h := range r.frame.Hits {
		if strings.HasPrefix(h.ID, "family:") {
			families++
		}
	}
	return families >= 6
}

// machineEntry and titleEntry provide library rows for title counts, not machine admission.
func machineEntry(id, coreID string, block string) hostclient.Game {
	g := hostclient.Game{ID: id, Title: id, System: "fpga", CoreID: coreID, State: "available", RootOnline: true, Launchable: true}
	switch block {
	case "rom":
		g.ROMRequired = true
	case "offline":
		g.RootOnline = false
	}
	return g
}

func titleEntry(id, coreID string) hostclient.Game {
	g := machineEntry(id, coreID, "")
	g.Media = []hostclient.SlotMedia{{Unit: 0, Role: "cassette", MediaID: strings.Repeat("a", 64)}}
	return g
}

// familiesProbePack is testdata/families-probe: a bare room over stdlib
// families, the module the Home's SYSTEMS wall is built on.
func familiesProbePack(t testing.TB) Pack {
	t.Helper()
	p := LoadPackFS(os.DirFS("testdata/families-probe"), "testdata/families-probe")
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	return p
}

func loadHome(t *testing.T, opts Options) *Instance {
	t.Helper()
	if opts.Width == 0 {
		opts.Width, opts.Height = 1280, 720
	}
	r := newRoom(t, familiesProbePack(t), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestHomeShowsReleaseAndPCFamiliesWithLibraryState(t *testing.T) {
	svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", ""), computerEntry("spectrum", "fes.spectrum", ""), computerEntry("st", "fes.atari-st", "")}, fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("zx81", "fes.zx81", ""),
		titleEntry("zx81-a", "fes.zx81"),
		titleEntry("zx81-b", "fes.ts1000"),
		machineEntry("spectrum", "fes.spectrum", ""),
		machineEntry("st", "fes.atari-st", ""),
		machineEntry("c64", "fes.c64", "rom"),
		machineEntry("pong", "fes.pong", ""),
	}}}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased, Local: &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware"}}}})
	f := stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
	text := frameText(f)
	for _, want := range []string{"Sinclair ZX81\n", "ZX Spectrum\n", "Atari ST\n", "Commodore 64\n", "2 games\n", "No games yet\n", "Add your ROM files\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Home is missing %q:\n%s", want, text)
		}
	}
	for _, gone := range []string{"Pong"} {
		if strings.Contains(text, gone) {
			t.Fatalf("release Home shows %q:\n%s", gone, text)
		}
	}

	d := r.Destination()
	if d.Kind != KindFamily || d.Label != "Sinclair ZX81" || d.Availability != AvailReady || d.Status != "2 games" ||
		d.Models != "4 models: ZX81, ZX80, TS1000, TS1500" || d.RoomID != "example.core" || d.CoreID != "fes.zx81" || d.GameID != "zx81" ||
		d.Confirm() != ConfirmEnterRoom {
		t.Fatalf("opening family %+v confirm %v", d, d.Confirm())
	}
	if len(d.Details) != 3 || d.Details[0] != "Ready: ZX81" || d.Details[1] != "Not on this FES: ZX80, TS1000, TS1500" || d.Details[2] != "In your library: 2 games" {
		t.Fatalf("ZX81 details %q", d.Details)
	}

	r.Input("right")
	if d := r.Destination(); d.Label != "ZX Spectrum" || d.Status != "No games yet" || d.RoomID != "example.core" || d.CoreID != "fes.spectrum" {
		t.Fatalf("Spectrum %+v", d)
	}
	r.Input("right")
	r.Input("right")
	d = r.Destination()
	if d.Label != "Commodore 64" || d.Availability != AvailUnavailable || d.FamilyNeeds != "firmware" ||
		d.Status != "Add your Commodore 64 ROM files to play" || d.Confirm() != ConfirmEnterRoom || d.CoreID != "fes.c64" || d.GameID != "" {
		t.Fatalf("C64 %+v confirm %v", d, d.Confirm())
	}
	// Every family opens the system view, with or without its own copy.
	for _, pc := range []struct{ id, label, room string }{{"fes.pcxt-dos", "PC/XT", "example.core"}, {"fes.pc386", "PC 386", "example.core"}} {
		r.Input("right")
		f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), pc.label+"\n") })
		if d := r.Destination(); d.Label != pc.label || d.CoreID != pc.id || d.RoomID != pc.room || d.Availability != AvailUnavailable || d.Status != "Not installed on this FES" {
			t.Fatalf("PC family %+v", d)
		}
	}
	if r.Input("right") {
		t.Log("right past the last family is consumed")
	}
	if got := r.Destination().Label; got != "PC 386" {
		t.Fatalf("right moved past the last family to %q", got)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestHomeFallsBackToTheKitWhenTheLibraryFails(t *testing.T) {
	svc := &homeServices{fakeServices: fakeServices{err: errors.New("host unreachable")}}
	fake := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: coreZXID, CoreID: "fes.zx81", Name: "ZX81", Needs: "firmware", Block: "Needs firmware"},
		{PackageID: corePongID, CoreID: "fes.spectrum", Name: "Spectrum", Needs: "none", Launchable: true},
	}}
	r := loadHome(t, Options{Services: svc, Local: fake, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
	if d := r.Destination(); d.Label != "Sinclair ZX81" || d.FamilyNeeds != "firmware" {
		t.Fatalf("kit fallback firmware %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.Label != "ZX Spectrum" || d.Availability != AvailReady || d.Status != "Ready to open" || d.GameID != "" {
		t.Fatalf("kit fallback ready %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.Label != "Atari ST" || d.Status != "Not installed on this FES" || d.Availability != AvailUnavailable {
		t.Fatalf("missing family %+v", d)
	}
}

func TestHomeFailedRefreshClearsStaleHostData(t *testing.T) {
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("stale-machine", "fes.zx81", ""),
		titleEntry("old-title-a", "fes.zx81"),
		titleEntry("old-title-b", "fes.zx81"),
	}}}
	svc.computers = []hostclient.ShelfComputer{computerEntry("stale-machine", "fes.zx81", "")}
	local := &fakeLocalCores{cores: []localcores.Core{{
		PackageID: coreZXID, CoreID: "fes.zx81", Name: "ZX81", Needs: "none", Launchable: true,
	}}}
	r := loadHome(t, Options{Services: svc, Local: local, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return homeSettled(r) && d.GameID == "stale-machine" && d.Status == "2 games"
	})

	svc.setLibraryError(errors.New("host unreachable"))
	svc.mu.Lock()
	svc.hardwareErr = errors.New("host unreachable")
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return d.Kind == KindFamily && d.Label == "Sinclair ZX81" && d.GameID == "" && d.Status == "Ready to open"
	})
}

func TestHomeChecksUntilTheLibraryAnswers(t *testing.T) {
	held := blockingLocalCores{fakeLocalCores: &fakeLocalCores{}, release: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-held.release:
		default:
			close(held.release)
		}
	})
	// No library: the kit decides, and it has not answered yet.
	r := loadHome(t, Options{Local: held, ReleaseOnly: true, Released: testReleased})
	r.Step(time.Now())
	if d := r.Destination(); d.Kind != KindFamily || d.Availability != AvailChecking || d.Confirm() != ConfirmWait {
		t.Fatalf("Home before any answer %+v confirm %v", d, d.Confirm())
	}
	close(held.release)
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
}

func TestHomeCanOpenAdmittedMachineWhileKitShelfWarms(t *testing.T) {
	held := blockingLocalCores{fakeLocalCores: &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.spectrum", Launchable: true}}}, release: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-held.release:
		default:
			close(held.release)
		}
	})
	svc := &homeServices{
		computers:    []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")},
		fakeServices: fakeServices{games: []hostclient.Game{machineEntry("zx81", "fes.zx81", "")}},
	}
	r := loadHome(t, Options{Services: svc, Local: held, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return d.Label == "Sinclair ZX81" && d.Availability == AvailReady
	})
	if d := r.Destination(); d.GameID != "zx81" || d.Confirm() != ConfirmEnterRoom || !strings.Contains(strings.Join(d.Details, " "), "Ready: ZX81") {
		t.Fatalf("admitted machine while kit warms: %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.Label != "ZX Spectrum" || d.Availability != AvailChecking || d.Confirm() != ConfirmWait {
		t.Fatalf("unknown kit model while warming: %+v", d)
	}
	close(held.release)
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return d.Label == "ZX Spectrum" && d.Availability == AvailReady
	})
}

func TestHomeResumeAfterEarlyOpenKeepsSelectedFamily(t *testing.T) {
	held := blockingLocalCores{fakeLocalCores: &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.spectrum", Launchable: true}}}, release: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-held.release:
		default:
			close(held.release)
		}
	})
	svc := &homeServices{
		computers:    []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")},
		fakeServices: fakeServices{games: []hostclient.Game{machineEntry("zx81", "fes.zx81", "")}},
	}
	r := loadHome(t, Options{Services: svc, Local: held, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return d.Label == "Sinclair ZX81" && d.Availability == AvailReady
	})
	// The family was opened before the kit inventory answered. On returning,
	// the host has lost that entry and the kit answers with another ready family.
	svc.mu.Lock()
	svc.computers = nil
	svc.mu.Unlock()
	r.Resume()
	close(held.release)
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
	if d := r.Destination(); d.Label != "Sinclair ZX81" {
		t.Fatalf("resume moved focus after early open: %+v", d)
	}
}

func TestHomeResumeWithoutRegisteredFamilies(t *testing.T) {
	held := blockingLocalCores{fakeLocalCores: &fakeLocalCores{}, release: make(chan struct{})}
	t.Cleanup(func() { close(held.release) })
	r := loadHome(t, Options{Local: held, ReleaseOnly: true, Released: testReleased})
	// The built-in system registry normally has families. Exercise the
	// existing empty-list fallback before the initial reads have settled.
	if err := r.CheckGlobal(`(function() local f = require("families").list; for i = #f, 1, -1 do f[i] = nil end; return true end)()`); err != nil {
		t.Fatal(err)
	}
	r.Resume()
	if err := r.Err(); err != nil {
		t.Fatalf("resume without families: %v", err)
	}
	if d := r.Destination(); d.Kind != KindUnresolved || d.Status != "No computers are registered." {
		t.Fatalf("empty Home destination: %+v", d)
	}
}

// The system view lists each edition of a title as its own row.
func TestHomeCountsEachEditionOfATitle(t *testing.T) {
	uk, us := titleEntry("game-uk", "fes.spectrum"), titleEntry("game-us", "fes.spectrum")
	grouped := uk
	grouped.VariantCount = 2
	grouped.Variants = []hostclient.Game{uk, us}
	svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("spectrum", "fes.spectrum", "")}, fakeServices: fakeServices{games: []hostclient.Game{machineEntry("spectrum", "fes.spectrum", ""), grouped}}}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
	r.Input("right")
	if d := r.Destination(); d.Label != "ZX Spectrum" || d.Status != "2 games" {
		t.Fatalf("Spectrum %+v", d)
	}
}

func TestHomeUsesAdmittedComputerWithSelectedCassetteAndIndependentLocalShelf(t *testing.T) {
	const gameID = "fpga-sinclair-zx81-1b16a527befc"
	const packageID = "bef84629d9ab7a9e64521987484b5b90384e15a01e6f10fff3dba166913322b2"
	for _, tc := range []struct {
		name         string
		computers    []hostclient.ShelfComputer
		local        []localcores.Core
		want         Availability
		game, status string
	}{
		{name: "selected cassette", computers: []hostclient.ShelfComputer{{GameID: gameID, CoreID: "fes.zx81", PackageID: packageID, Ready: true}}, want: AvailReady, game: gameID, status: "1 game"},
		{name: "independent package block", computers: []hostclient.ShelfComputer{{GameID: gameID, CoreID: "fes.zx81", PackageID: packageID, UnavailableReason: "Needs a software update"}}, want: AvailUnavailable, game: gameID, status: "Needs a software update"},
		{name: "title alone is not a machine", want: AvailUnavailable, status: "Not installed on this FES"},
		{name: "independent local shelf", local: []localcores.Core{{CoreID: "fes.zx81", PackageID: coreZXID, Launchable: true, Needs: "none"}}, want: AvailReady, status: "1 game"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			title := titleEntry(gameID, "fes.zx81")
			title.PackageID = packageID
			svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{title}}, computers: tc.computers}
			local := &fakeLocalCores{cores: tc.local}
			r := loadHome(t, Options{Services: svc, Local: local, ReleaseOnly: true, Released: testReleased})
			stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
			d := r.Destination()
			if d.Availability != tc.want || d.GameID != tc.game || d.Status != tc.status {
				t.Fatalf("Home %+v", d)
			}
			if !strings.Contains(strings.Join(d.Details, "\n"), "In your library: 1 game") {
				t.Fatalf("selected cassette title count lost: %v", d.Details)
			}
		})
	}
}

func TestHomeFamilyCapKeepsMachineAndReportsOnlyActualOverflow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		titleCount int
		want       string
	}{
		{name: "exact combined cap", titleCount: 1999, want: "1999 games"},
		{name: "titles exceed combined cap", titleCount: 2000, want: "1999+ games"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			games := make([]hostclient.Game, 0, tc.titleCount+1)
			for i := 0; i < tc.titleCount; i++ {
				games = append(games, titleEntry(fmt.Sprintf("a-%04d", i), "fes.zx81"))
			}
			// This machine sorts after every title in the unfiltered catalog.
			games = append(games, machineEntry("z-machine", "fes.zx81", ""))
			svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("z-machine", "fes.zx81", "")}, fakeServices: fakeServices{games: games}}
			r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
			stepUntil(t, r, func(Frame) bool {
				d := r.Destination()
				return homeSettled(r) && d.GameID == "z-machine"
			})
			if d := r.Destination(); d.Availability != AvailReady || d.Status != tc.want {
				t.Fatalf("destination = %+v, want ready machine and %q", d, tc.want)
			}
		})
	}
}

func TestHomeFamilyBatchesDiscardUnfinishedReadOnReload(t *testing.T) {
	games := []hostclient.Game{machineEntry("old-machine", "fes.zx81", "")}
	for i := 0; i < 512; i++ {
		games = append(games, titleEntry(fmt.Sprintf("old-%04d", i), "fes.zx81"))
	}
	svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("old-machine", "fes.zx81", "")}, fakeServices: fakeServices{games: games}}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
	deadline := time.Now().Add(testwait.Timeout)
	for {
		r.pendingMu.Lock()
		ready := false
		for _, result := range r.pending {
			if result.titleCount != nil && *result.titleCount == 512 && result.games == nil {
				ready = true
				break
			}
		}
		queued := len(r.pending)
		r.pendingMu.Unlock()
		// Six family queries and recents are queued. With
		// every input present, Checking after one Step can only be a
		// queued summary still awaiting delivery, not a missing asynchronous reply.
		if ready && queued >= 7 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("large family response was not delivered")
		}
		time.Sleep(time.Millisecond)
	}
	r.Step(time.Now())
	// An admitted host machine may already be named, but its family must
	// remain Checking until the bounded title answer is complete.
	if d := r.Destination(); d.Availability != AvailChecking {
		t.Fatalf("partial family answer published: %+v", d)
	}
	svc.mu.Lock()
	svc.games = []hostclient.Game{machineEntry("new-machine", "fes.zx81", ""), titleEntry("new-title", "fes.zx81")}
	svc.computers = []hostclient.ShelfComputer{computerEntry("new-machine", "fes.zx81", "")}
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return homeSettled(r) && d.GameID == "new-machine" && d.Status == "1 game"
	})
	for i := 0; i < 20; i++ {
		r.Step(time.Now())
	}
	if d := r.Destination(); d.GameID != "new-machine" || d.Status != "1 game" {
		t.Fatalf("unfinished old answer replaced refreshed data: %+v", d)
	}
	if _, ok := r.games["old-machine"]; ok {
		t.Fatal("cancelled partial answer entered the game cache")
	}
}

func TestHomeFamilyCountSkipsMachineEditions(t *testing.T) {
	group := machineEntry("blocked", "fes.zx81", "offline")
	for i := 0; i < 600; i++ {
		group.Variants = append(group.Variants, machineEntry(fmt.Sprintf("blocked-%03d", i), "fes.zx81", "offline"))
	}
	group.Variants = append(group.Variants, machineEntry("ready-edition", "fes.zx81", ""))
	group.VariantCount = len(group.Variants)
	svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("ready-edition", "fes.zx81", "")}, fakeServices: fakeServices{games: []hostclient.Game{group, titleEntry("game", "fes.zx81")}}}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
	deadline := time.Now().Add(testwait.Timeout)
	for {
		r.pendingMu.Lock()
		queued := len(r.pending)
		r.pendingMu.Unlock()
		if queued >= 7 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("machine editions were not delivered")
		}
		time.Sleep(time.Millisecond)
	}
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return homeSettled(r) && d.GameID == "ready-edition" && d.Status == "1 game"
	})
}

func TestHomeFamilyBatchesKeepAdmissionSeparateFromEditionCache(t *testing.T) {
	group := machineEntry("blocked", "fes.zx81", "offline")
	group.Variants = []hostclient.Game{machineEntry("edition", "fes.zx81", "")}
	group.VariantCount = 1
	svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("edition", "fes.zx81", "Host rejected this edition")}, fakeServices: fakeServices{games: []hostclient.Game{group}}}
	r := newRoom(t, familiesProbePack(t), Options{
		Services: svc, ReleaseOnly: true, Released: testReleased,
	})
	r.RefreshCachedGames([]hostclient.Game{machineEntry("edition", "fes.zx81", "offline")})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return homeSettled(r) && d.GameID == "edition" && d.Availability == AvailUnavailable && d.Status == "Host rejected this edition"
	})
}

func TestHomeFamilyBatchesPreserveNewerCacheRefresh(t *testing.T) {
	for _, phase := range []string{"before_delivery", "during_delivery"} {
		t.Run(phase, func(t *testing.T) {
			games := []hostclient.Game{machineEntry("machine", "fes.zx81", "")}
			for i := 0; i < 400; i++ {
				games = append(games, titleEntry(fmt.Sprintf("game-%04d", i), "fes.zx81"))
			}
			svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("machine", "fes.zx81", "Host rejected this machine")}, fakeServices: fakeServices{games: games}}
			r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
			newer := machineEntry("machine", "fes.zx81", "offline")
			newer.Title = "newer refresh"
			if phase == "before_delivery" {
				r.RefreshCachedGames([]hostclient.Game{newer})
			}
			deadline := time.Now().Add(testwait.Timeout)
			for {
				r.pendingMu.Lock()
				queued := len(r.pending)
				r.pendingMu.Unlock()
				if queued >= 7 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("family responses were not delivered")
				}
				time.Sleep(time.Millisecond)
			}
			r.Step(time.Now())
			if phase != "before_delivery" {
				r.RefreshCachedGames([]hostclient.Game{newer})
			}
			stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
			if d := r.Destination(); d.Availability == AvailReady || d.Status != "Host rejected this machine" {
				t.Fatalf("old family answer exposed stale readiness: %+v", d)
			}
			got, ok := r.CachedGame("machine")
			if !ok || got.Title != newer.Title || got.RootOnline != newer.RootOnline {
				t.Fatalf("old family answer replaced newer cache entry: %+v", got)
			}
		})
	}
}

func TestHomeFamilyFullPagesSettleAcrossBoundedFrames(t *testing.T) {
	cores := []string{"fes.zx81", "fes.spectrum", "fes.atari-st", "fes.c64", "fes.pcxt-dos", "fes.pc386"}
	games := make([]hostclient.Game, 0, len(cores)*2000)
	for _, core := range cores {
		games = append(games, machineEntry(core+"-machine", core, ""))
		for i := 0; i < 1999; i++ {
			games = append(games, titleEntry(fmt.Sprintf("%s-%04d", core, i), core))
		}
	}
	computers := make([]hostclient.ShelfComputer, 0, len(cores))
	for _, core := range cores {
		computers = append(computers, computerEntry(core+"-machine", core, ""))
	}
	svc := &homeServices{computers: computers, fakeServices: fakeServices{games: games}}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
	deadline := time.Now().Add(testwait.Timeout)
	for {
		r.pendingMu.Lock()
		queued := len(r.pending)
		r.pendingMu.Unlock()
		if queued >= len(cores)+1 { // families and recents; no kit is configured
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("full family answers were not delivered")
		}
		time.Sleep(time.Millisecond)
	}
	steps := 0
	now := time.Now()
	var first StepTiming
	var maxAsync, maxUpdate, maxTotal time.Duration
	// Count delivery depends only on the number of families.
	for steps < (len(cores)+familyCountsPerStep-1)/familyCountsPerStep && !homeSettled(r) {
		steps++
		now = now.Add(16 * time.Millisecond)
		r.Step(now)
		timing := r.LastStep()
		maxAsync = max(maxAsync, timing.Async)
		maxUpdate = max(maxUpdate, timing.Update)
		maxTotal = max(maxTotal, timing.Total)
		if steps == 1 {
			first = r.LastStep()
			r.pendingMu.Lock()
			queued := 0
			for _, result := range r.pending {
				if result.homeFamily {
					queued++
					if result.titleCount == nil || *result.titleCount != 1999 || result.games != nil {
						t.Error("expected a count without game rows")
					}
				}
			}
			r.pendingMu.Unlock()
			if queued != len(cores)-familyCountsPerStep {
				t.Fatalf("got %d queued summaries", queued)
			}
		}
		if r.Err() != nil {
			t.Fatalf("room failed: %v", r.Err())
		}
	}
	if steps <= 1 || !homeSettled(r) {
		t.Fatalf("full pages settled after %d frames, destination %+v", steps, r.Destination())
	}
	t.Logf("six full family pages settled in %d update frames (first async %s, update %s; max async %s, update %s, total %s)",
		steps, first.Async, first.Update, maxAsync, maxUpdate, maxTotal)
	for i, core := range cores {
		if i > 0 {
			r.Input("right")
		}
		if d := r.Destination(); d.GameID != core+"-machine" || d.Status != "1999 games" {
			t.Fatalf("family %s lost or reordered results: %+v", core, d)
		}
	}
	// The module must release full response pages once all family summaries
	// have been published; otherwise Home retains thousands of Lua rows.
	module, ok := r.modules["families"].(*lua.LTable)
	if !ok {
		t.Fatal("families module missing")
	}
	update, ok := module.RawGetString("update").(*lua.LFunction)
	if !ok {
		t.Fatal("families update missing")
	}
	var requests *lua.LTable
	for _, upvalue := range update.Upvalues {
		table, ok := upvalue.Value().(*lua.LTable)
		if !ok {
			continue
		}
		first, ok := table.RawGetInt(1).(*lua.LTable)
		if ok && first.RawGetString("family") != lua.LNil {
			requests = table
			break
		}
	}
	if requests == nil {
		t.Fatal("family request state missing")
	}
	requests.ForEach(func(_, value lua.LValue) {
		request, ok := value.(*lua.LTable)
		if !ok || request.RawGetString("data") != lua.LNil || request.RawGetString("pending") != lua.LNil {
			t.Errorf("completed family retained a full response: %v", value)
		}
	})
}

func TestHomeFamilyMachineOverflowFailsClosed(t *testing.T) {
	games := make([]hostclient.Game, 0, 2001)
	for i := 0; i < 2001; i++ {
		games = append(games, machineEntry(fmt.Sprintf("machine-%04d", i), "fes.zx81", ""))
	}
	svc := &homeServices{fakeServices: fakeServices{games: games}}
	local := &fakeLocalCores{cores: []localcores.Core{{PackageID: coreZXID, CoreID: "fes.zx81", Launchable: true}}}
	r := loadHome(t, Options{Services: svc, Local: local, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
	d := r.Destination()
	if d.Availability == AvailReady || d.GameID != "" || d.Status != "Too many systems to check" {
		t.Fatalf("overflow must not guess a launchable machine: %+v", d)
	}
}

func TestHomeFamilyMachineBudgetDoesNotHideTitleExistence(t *testing.T) {
	games := make([]hostclient.Game, 0, 2001)
	for i := 0; i < 2000; i++ {
		games = append(games, machineEntry(fmt.Sprintf("machine-%04d", i), "fes.zx81", ""))
	}
	games = append(games, titleEntry("a-title", "fes.zx81"))
	svc := &homeServices{computers: []hostclient.ShelfComputer{computerEntry("machine-0000", "fes.zx81", "")}, fakeServices: fakeServices{games: games}}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: true, Released: testReleased})
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) && r.Destination().GameID != "" })
	if d := r.Destination(); d.Status != "1+ games" || d.Availability != AvailReady {
		t.Fatalf("bounded result hid known title: %+v", d)
	}
}

type staggerQueryServices struct {
	homeServices
	qMu     sync.Mutex
	queries int
}

func (s *staggerQueryServices) QueryGames(ctx context.Context, q hostclient.GameListQuery, max int) ([]hostclient.Game, bool, error) {
	if q.HomeFamily {
		s.qMu.Lock()
		s.queries++
		s.qMu.Unlock()
	}
	return s.homeServices.QueryGames(ctx, q, max)
}

func (s *staggerQueryServices) familyQueries() int {
	s.qMu.Lock()
	defer s.qMu.Unlock()
	return s.queries
}

func (s *staggerQueryServices) resetFamilyQueries() {
	s.qMu.Lock()
	defer s.qMu.Unlock()
	s.queries = 0
}

// Resuming an all-cores Home must not launch every family's library query
// inside on_resume(); update() dispatches at most eight family queries per
// frame and still settles with updated title counts (#1770).
func TestHomeResumeStaggersFamilyQueries(t *testing.T) {
	svc := &staggerQueryServices{
		homeServices: homeServices{
			computers: []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")},
			fakeServices: fakeServices{
				games: []hostclient.Game{
					machineEntry("zx81", "fes.zx81", ""),
					titleEntry("zx81-a", "fes.zx81"),
				},
			},
		},
	}
	r := loadHome(t, Options{Services: svc, ReleaseOnly: false})
	stepUntil(t, r, func(Frame) bool { return homeSettled(r) })
	initialTotal := svc.familyQueries()
	if initialTotal < 6 {
		t.Fatalf("expected all-cores Home to query all families initially, got %d", initialTotal)
	}

	svc.games = append(svc.games, titleEntry("zx81-b", "fes.zx81"))
	svc.resetFamilyQueries()
	r.Resume()
	if err := r.Err(); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if got := svc.familyQueries(); got != 0 {
		t.Fatalf("on_resume launched %d family queries synchronously, want 0", got)
	}

	steps := 0
	now := time.Now()
	deadline := now.Add(testwait.Timeout)
	for !homeSettled(r) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for Home to settle after resume (steps=%d, queries=%d)", steps, svc.familyQueries())
		}
		steps++
		r.Step(now.Add(time.Duration(steps) * 16 * time.Millisecond))
		if err := r.Err(); err != nil {
			t.Fatalf("step %d failed: %v", steps, err)
		}
		if got := svc.familyQueries(); got > 8*steps {
			t.Fatalf("after %d steps after resume, %d family queries started (want at most 8 per step)", steps, got)
		}
		time.Sleep(time.Millisecond)
	}
	if got := svc.familyQueries(); got != initialTotal {
		t.Fatalf("settled with %d family queries after resume, want %d", got, initialTotal)
	}
	if d := r.Destination(); d.Status != "2 games" || d.Availability != AvailReady {
		t.Fatalf("unexpected destination after staggered resume: %+v", d)
	}
}

// A core installed while Home is open (Get More) joins its family once Home
// resumes: systems rebuilds from the saved catalog entries on reload.
func TestHomeResumePicksUpNewPresentations(t *testing.T) {
	var mu sync.Mutex
	installed := false
	presented := func() []corecatalog.CoreV2 {
		mu.Lock()
		defer mu.Unlock()
		var out []corecatalog.CoreV2
		for _, c := range coreinfotest.Cores() {
			if c.CoreID == "fes.atari-st" && !installed {
				continue
			}
			out = append(out, c)
		}
		coreinfo.SortPresented(out)
		return out
	}
	r := loadHome(t, Options{CorePresentations: presented})
	if err := r.CheckGlobal(`require("systems").by_id["fes.atari-st"] == nil`); err != nil {
		t.Fatalf("Atari ST listed before install: %v", err)
	}
	mu.Lock()
	installed = true
	mu.Unlock()
	r.Resume()
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckGlobal(`(function()
		if require("systems").by_id["fes.atari-st"] == nil then return false end
		for _, f in ipairs(require("families").list) do
			if f.id == "fes.atari-st" then return true end
		end
		return false
	end)()`); err != nil {
		t.Fatalf("Atari ST missing after resume: %v", err)
	}
}

// An installed computer with no catalog presentation keeps a family tile of
// its own and a computer room, not the console browser.
func TestHomeListsBareComputersAsFamilies(t *testing.T) {
	local := &fakeLocalCores{cores: []localcores.Core{
		{CoreID: "community.zx-clone", PackageID: strings.Repeat("a", 64), Name: "ZX Clone", ABI: "fes.computer", Needs: "none", Launchable: true},
		{CoreID: "community.console", PackageID: strings.Repeat("b", 64), Name: "Console", ABI: "fes.application", Needs: "none", Launchable: true},
	}}
	none := func() []corecatalog.CoreV2 { return nil }
	r := loadHome(t, Options{Local: local, CorePresentations: none})
	stepUntil(t, r, func(Frame) bool {
		return r.CheckGlobal(`require("systems").by_id["community.zx-clone"] ~= nil`) == nil
	})
	if err := r.CheckGlobal(`(function()
		local systems, F = require("systems"), require("families")
		if systems.by_id["community.console"] ~= nil then return false end
		local found = false
		for _, f in ipairs(F.list) do
			if f.id == "community.zx-clone" and f.label == "ZX Clone" then found = true end
		end
		if not found then return false end
		local consoles = F.extra_cores()
		local console = false
		for _, c in ipairs(consoles) do
			if c.core_id == "community.zx-clone" then return false end
			-- A core outside every family opens the system view too.
			if c.core_id == "community.console" then console = c.room_id == "example.core" end
		end
		return console
	end)()`); err != nil {
		t.Fatalf("bare computer family: %v", err)
	}
}

// A family whose model's catalog entry names an icon draws the icon the kit
// stored for that core.
func TestHomeFamilyDrawsCatalogIcon(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	presented := func() []corecatalog.CoreV2 {
		cores := coreinfotest.Cores()
		for i := range cores {
			if cores[i].CoreID == "fes.zx81" {
				cores[i].Icon = &corecatalog.BlobRef{URL: "blobs/zx81.png", SHA256: strings.Repeat("a", 64), Size: int64(buf.Len())}
			}
		}
		coreinfo.SortPresented(cores)
		return cores
	}
	icon := func(coreID string) ([]byte, bool) {
		if coreID == "fes.zx81" {
			return buf.Bytes(), true
		}
		return nil, false
	}
	r := loadHome(t, Options{CorePresentations: presented, CoreIcon: icon})
	stepUntil(t, r, func(Frame) bool {
		return r.CheckGlobal(`(function()
			local h = require("families").icon_for("fes.zx81")
			return h ~= nil and tostring(h) == "core-icon:fes.zx81@" .. string.rep("a", 64)
		end)()`) == nil
	})

	// On the actual SYSTEMS wall, hold the download until the frame with
	// the family mark has settled. No cursor blink or input forces a draw.
	download := make(chan struct{}, 1)
	defer close(download)
	opts := homeWorkOptions(filepath.Join(t.TempDir(), "home.json"))
	opts.Height = 1440 // Keep the Sinclair row in view below the other makers.
	opts.CorePresentations, opts.ReducedMotion = presented, true
	opts.CoreIcon = func(id string) ([]byte, bool) {
		<-download
		return icon(id)
	}
	wall := newRoom(t, examplePack(t, "example.home"), opts)
	if err := wall.Load(); err != nil {
		t.Fatal(err)
	}
	wall.Input("filter_next")
	key := coreIconPrefix + "fes.zx81@" + strings.Repeat("a", 64)
	var prev Frame
	stepUntil(t, wall, func(f Frame) bool {
		same := len(prev.Ops) > 0 && len(f.Ops) > 0 && &prev.Ops[0] == &f.Ops[0]
		prev = f
		return same && wall.images[key] != nil && wall.CheckGlobal(`require("families").settled()`) == nil
	})
	download <- struct{}{}
	stepUntil(t, wall, func(f Frame) bool {
		for _, op := range f.Ops {
			if op.Image == key {
				return true
			}
		}
		return false
	})
}

// An icon that was not stored when Home first asked appears once the kit
// has downloaded it.
func TestHomeFamilyRetriesMissingCatalogIcon(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	presented := func() []corecatalog.CoreV2 {
		cores := coreinfotest.Cores()
		for i := range cores {
			if cores[i].CoreID == "fes.zx81" {
				cores[i].Icon = &corecatalog.BlobRef{URL: "blobs/zx81.png", SHA256: strings.Repeat("b", 64), Size: int64(buf.Len())}
			}
		}
		coreinfo.SortPresented(cores)
		return cores
	}
	var mu sync.Mutex
	asked := 0
	icon := func(coreID string) ([]byte, bool) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if coreID == "fes.zx81" && asked > 1 {
			return buf.Bytes(), true
		}
		return nil, false
	}
	r := loadHome(t, Options{CorePresentations: presented, CoreIcon: icon})
	stepUntil(t, r, func(Frame) bool {
		return r.CheckGlobal(`(function()
			local h = require("families").icon_for("fes.zx81")
			return h ~= nil and tostring(h) == "core-icon:fes.zx81@" .. string.rep("b", 64)
		end)()`) == nil
	})
}

// Maker and year from a core's catalog presentation reach Lua rows.
func TestCorePresentationsCarryMakerAndYear(t *testing.T) {
	r := loadHome(t, Options{})
	if err := r.CheckGlobal(`(function()
		local row = require("systems").by_id["fes.spectrum128"]
		return row ~= nil and row.maker == "Sinclair" and row.year == "1985"
	end)()`); err != nil {
		t.Fatalf("maker/year missing from systems row: %v", err)
	}
}

// presentationsWithPort adds a MiSTer port to the fixture cores. Its catalog
// presentation names only the family, as the ports' forks have it.
func presentationsWithPort() []corecatalog.CoreV2 {
	out := append(coreinfotest.Cores(), corecatalog.CoreV2{
		CoreID: "mister.nes", Label: "Nintendo Entertainment System", System: "nes", FamilyID: "mister.nes",
		CoreClass: corecatalog.ClassConsole, Origin: corecatalog.OriginMiSTerPort,
		Presentation: &corecatalog.PresentationV2{FamilyLabel: "NES"},
	})
	coreinfo.SortPresented(out)
	return out
}

// A port's catalog presentation names no mark yet: the SYSTEMS wall draws
// its tile with the core id's short name instead of failing the room (seen
// on a DE25 kit with mister.nes installed).
func TestHomeSystemsWallDrawsAPortWithoutAMark(t *testing.T) {
	opts := homeWorkOptions(filepath.Join(t.TempDir(), "home.json"))
	opts.CorePresentations, opts.ReducedMotion = presentationsWithPort, true
	wall := newRoom(t, examplePack(t, "example.home"), opts)
	if err := wall.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(wall.Close)
	wall.Input("filter_next")
	for i := 0; i < 20; i++ {
		wall.Step(time.Now())
		if err := wall.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := wall.CheckGlobal(`require("systems").by_id["mister.nes"].mark == "NES"`); err != nil {
		t.Fatal(err)
	}
}

// A room requesting rows still receives all editions in bounded batches.
// A later refresh must win even when it arrives partway through conversion.
func TestFamilyRowQueryPreservesLateEditionAndNewerCache(t *testing.T) {
	group := machineEntry("machine", "fes.zx81", "")
	for i := 0; i < 600; i++ {
		group.Variants = append(group.Variants, machineEntry(fmt.Sprintf("edition-%d", i), "fes.zx81", ""))
	}
	group.VariantCount = len(group.Variants)
	p := memPack(t, "family-rows", `
function load()
  library.query({platform="fpga", core_ids={"fes.zx81"}, home_family=true}, function(rows)
    assert(#rows == 1 and #rows[1].variants == 600)
    done = true
  end)
end`, nil)
	r := newRoom(t, p, Options{Services: &fakeServices{games: []hostclient.Game{group}}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool {
		r.pendingMu.Lock()
		defer r.pendingMu.Unlock()
		return len(r.pending) == 1 && r.pending[0].variantIndex == familyResultBatch-1
	})
	newer := machineEntry("machine", "fes.zx81", "")
	newer.Title = "refreshed"
	r.RefreshCachedGames([]hostclient.Game{newer})
	stepUntil(t, r, func(Frame) bool { return r.L.GetGlobal("done") == lua.LTrue })
	if g, ok := r.CachedGame("machine"); !ok || g.Title != newer.Title {
		t.Fatal("family rows overwrote newer refresh")
	}
}

// Each installed model of a family with two or more on this FES has its own
// tile, with or without games, that opens the system view on that model; the
// family has one tile otherwise.
func TestHomeGivesEachInstalledModelATile(t *testing.T) {
	model := func(id, model string) corecatalog.CoreV2 {
		return corecatalog.CoreV2{CoreID: id, System: "amiga", FamilyID: "fes.amiga", Label: "Amiga " + model, CoreClass: corecatalog.ClassComputer,
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Mark: model, Model: model, Maker: "Commodore"}}
	}
	installed := func(id string) localcores.Core {
		return localcores.Core{PackageID: coreZXID, CoreID: id, Name: id, ABI: "fes.computer", Needs: "firmware"}
	}
	local := &fakeLocalCores{cores: []localcores.Core{installed("fes.amiga")}}
	r := newRoom(t, examplePack(t, "example.home"), Options{Services: &homeServices{}, Local: local, Width: 1280, Height: 720,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"), CorePresentations: func() []corecatalog.CoreV2 {
			return []corecatalog.CoreV2{model("fes.amiga", "A500"), model("fes.amiga-600", "A600"), model("fes.amiga-1200", "A1200")}
		}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	shows := func(core, label string) {
		t.Helper()
		stepUntil(t, r, func(f Frame) bool {
			d := r.Destination()
			return d.Kind == KindFamily && d.CoreID == core && d.Label == label && d.Availability != AvailChecking && frameHas(f, "Computers")
		})
	}
	set := func(cores ...localcores.Core) {
		local.mu.Lock()
		local.cores = cores
		local.mu.Unlock()
		r.Resume()
	}
	r.Input("filter_next")
	shows("fes.amiga", "Amiga")

	// The A1200 arrives: the selection stays on the Amigas.
	set(installed("fes.amiga"), installed("fes.amiga-1200"))
	shows("fes.amiga", "Amiga A500")
	r.Input("right")
	shows("fes.amiga-1200", "Amiga A1200")
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "Computers  2") && !frameHas(f, "Amiga A600") && frameHas(f, "A1200")
	})

	// Coming back from a game reads the shelf again and keeps the tile, also
	// while the answer is on its way and when the read fails.
	r.Resume()
	if d := r.Destination(); d.Label != "Amiga A1200" {
		t.Fatalf("reload moved the selection to %q", d.Label)
	}
	shows("fes.amiga-1200", "Amiga A1200")
	local.mu.Lock()
	local.listErr = errors.New("offline")
	local.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(Frame) bool { return r.Destination().Status == "Can't check this FES" })
	shows("fes.amiga-1200", "Amiga A1200")
	local.mu.Lock()
	local.listErr = nil
	local.mu.Unlock()

	set(installed("fes.amiga-1200"))
	shows("fes.amiga-1200", "Amiga")
}

// A removed core keeps its catalog entry, and its games stay in the library,
// but its tile leaves the systems wall. A read that fails changes nothing.
func TestHomeDropsARemovedCoresTile(t *testing.T) {
	zx81 := localcores.Core{CoreID: "fes.zx81", PackageID: coreZXID, Name: "ZX81", ABI: "fes.computer", Needs: "none", Launchable: true}
	st := localcores.Core{CoreID: "fes.atari-st", PackageID: strings.Repeat("b", 64), Name: "Atari ST", ABI: "fes.computer", Needs: "none", Launchable: true}
	local := &fakeLocalCores{cores: []localcores.Core{zx81, st}}
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{titleEntry("st-game", "fes.atari-st")}}}
	r := newRoom(t, examplePack(t, "example.home"), Options{Services: svc, Local: local, CorePresentations: coreinfotest.Cores, Width: 1280, Height: 720, ReducedMotion: true})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	r.Input("filter_next")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Atari ST") && frameHas(f, "Computers  2") })
	shelf := func(cores []localcores.Core, err error) {
		local.mu.Lock()
		defer local.mu.Unlock()
		local.cores, local.listErr = cores, err
	}
	shelf([]localcores.Core{zx81}, nil)
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "Atari ST") && frameHas(f, "Computers  1") })
	shelf(nil, errors.New("shelf away"))
	r.Resume()
	f := stepUntil(t, r, func(Frame) bool { return r.CheckGlobal(`require("families").settled()`) == nil })
	if frameHas(f, "Atari ST") || !frameHas(f, "Computers  1") {
		t.Fatalf("a failed read changed the wall:\n%s", frameText(f))
	}
}
