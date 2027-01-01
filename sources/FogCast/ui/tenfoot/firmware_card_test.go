package tenfoot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

var (
	testEmuTOS = protocol.BundledFirmware{ID: "emutos-192us", Name: "EmuTOS", Version: "1.4", CoreID: "fes.atari-st", ROMID: "atari-st-firmware",
		Size: 196608, MediaID: strings.Repeat("e", 64), Licence: "GPL-2.0-only", LicenceName: "GNU General Public License v2",
		LicenceText: "GNU GENERAL PUBLIC LICENSE\nVersion 2", Notice: "EmuTOS is free software.", OriginURL: "https://example.invalid/emutos.zip",
		SourceURL: "https://example.invalid/emutos-src.tar.gz", SourceSHA256: strings.Repeat("f", 64), FitsInstalled: true}
	amstradNotice = "Amstrad have kindly given their permission for the redistribution of their copyrighted material but retain that copyright."
)

func testSpectrumROM(coreID, name string) protocol.BundledFirmware {
	return protocol.BundledFirmware{ID: coreID, Name: name, Version: "1", CoreID: coreID, ROMID: coreID + "-firmware", Size: 16384, FitsInstalled: true, MediaID: strings.Repeat("a", 64),
		Licence: "LicenseRef-Amstrad-ROM-permission", LicenceName: "Amstrad's permission to redistribute", Notice: amstradNotice, OriginURL: "https://example.invalid/roms.tar.gz"}
}

func spectrumModels() []firmwareCardModel {
	return []firmwareCardModel{
		firmwareCardModel{CoreID: "fes.spectrum", Label: "ZX Spectrum 48K", FirmwareFile: firmwareFixture["fes.spectrum"]},
		firmwareCardModel{CoreID: "fes.spectrum128", Label: "ZX Spectrum 128K", FirmwareFile: firmwareFixture["fes.spectrum128"]},
		firmwareCardModel{CoreID: "fes.spectrum-plus3", Label: "ZX Spectrum +3", FirmwareFile: firmwareFixture["fes.spectrum-plus3"]},
		firmwareCardModel{CoreID: "fes.pentagon", Label: "Pentagon 128", FirmwareFile: firmwareFixture["fes.pentagon"]},
	}
}

func TestFirmwareCardCopyBuiltIn(t *testing.T) {
	c, ok := firmwareCardCopy("Atari ST", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.atari-st", Label: "Atari ST", FirmwareFile: firmwareFixture["fes.atari-st"]}}, []protocol.BundledFirmware{testEmuTOS}, true)
	if !ok || c.Title != "Built-in firmware: EmuTOS" || c.Kicker != "First time on the Atari ST" || c.Primary != "Continue to Atari ST" || c.Secondary != "Licence" {
		t.Fatalf("card %+v", c)
	}
	if len(c.Licence) != 1 || !strings.Contains(c.Licence[0], "GNU General Public License v2") {
		t.Fatalf("licence %q", c.Licence)
	}
	view := strings.Join(c.LicenceView, "\n")
	for _, want := range []string{"GPL-2.0-only", "Source code: https://example.invalid/emutos-src.tar.gz", "Version 2"} {
		if !strings.Contains(view, want) {
			t.Fatalf("licence page lacks %q:\n%s", want, view)
		}
	}
	if !strings.Contains(strings.Join(c.Footnote, " "), "Shown once") {
		t.Fatalf("first-use footnote %q", c.Footnote)
	}
	again, _ := firmwareCardCopy("Atari ST", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.atari-st", Label: "Atari ST", FirmwareFile: firmwareFixture["fes.atari-st"]}}, []protocol.BundledFirmware{testEmuTOS}, false)
	if again.Primary != "Close" || strings.Contains(strings.Join(again.Footnote, " "), "Shown once") {
		t.Fatalf("reopened card %+v", again)
	}
}

func TestFirmwareCardCopyMixedFamilyShowsAmstradNoticeOnce(t *testing.T) {
	bundled := []protocol.BundledFirmware{testSpectrumROM("fes.spectrum", "48K ROM"), testSpectrumROM("fes.spectrum128", "128K ROMs"), testSpectrumROM("fes.spectrum-plus3", "+3 ROMs")}
	c, ok := firmwareCardCopy("ZX Spectrum", "Set up system", spectrumModels(), bundled, true)
	if !ok || c.Title != "Built-in firmware for most models" {
		t.Fatalf("card %+v", c)
	}
	body := strings.Join(c.Body, " ")
	if !strings.Contains(body, "Pentagon 128 needs a 48 KiB image") || strings.Contains(body, "ZX Spectrum 48K needs") {
		t.Fatalf("body %q", body)
	}
	if len(c.Licence) != 1 || !strings.Contains(c.Licence[0], amstradNotice) {
		t.Fatalf("Amstrad notice must show once: %q", c.Licence)
	}
	licencePage := strings.Join(c.LicenceView, "\n")
	for _, want := range []string{"48K ROM", "128K ROMs", "+3 ROMs"} {
		if !strings.Contains(licencePage, want) {
			t.Fatalf("licence page lacks bundled image %q:\n%s", want, licencePage)
		}
	}
}

func TestFirmwareCardOnlyClaimsFirmwareTheHostSaysFits(t *testing.T) {
	model := firmwareCardModel{CoreID: "fes.spectrum128", Label: "ZX Spectrum 128K", FirmwareFile: firmwareFixture["fes.spectrum128"]}
	// The host sets fits_installed only when an installed package names the
	// image's ROM id at its exact size; an image it does not vouch for is
	// never claimed as built in.
	wrong := testSpectrumROM(model.CoreID, "128K ROMs")
	wrong.FitsInstalled = false
	card, ok := firmwareCardCopy("ZX Spectrum", "Set up system", []firmwareCardModel{model}, []protocol.BundledFirmware{wrong}, true)
	if !ok || card.Title != "The ZX Spectrum needs your firmware" {
		t.Fatalf("firmware the host does not fit was claimed as built in: %+v", card)
	}
}

func TestFirmwareSetupActionMatchesTheWorkbenchButton(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	for core, want := range map[string]string{
		"fes.zx81": "Set up ZX81", "fes.zx80": "Set up ZX80", "fes.ts1000": "Set up TS1000", "fes.ts1500": "Set up TS1500",
		"fes.c64": "Set up system", "fes.unrecorded": "Set up system",
	} {
		if got := app.firmwareSetupAction(core); got != want {
			t.Errorf("%s: %q, want %q", core, got, want)
		}
	}
}

func TestFirmwareCardCopyUserSupplied(t *testing.T) {
	c, ok := firmwareCardCopy("Commodore 64", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.c64", Label: "Commodore 64", FirmwareFile: firmwareFixture["fes.c64"]}}, []protocol.BundledFirmware{testEmuTOS}, true)
	if !ok || c.Title != "The Commodore 64 needs your firmware" || c.Secondary != "Set up system" || len(c.Licence) != 0 {
		t.Fatalf("card %+v", c)
	}
	if !strings.Contains(strings.Join(c.Body, " "), "36 KiB") {
		t.Fatalf("body %q", c.Body)
	}
	zx81, ok := firmwareCardCopy("Sinclair ZX81", "Set up ZX81", []firmwareCardModel{{CoreID: "fes.zx81", Label: "ZX81", FirmwareFile: firmwareFixture["fes.zx81"]}}, nil, true)
	if !ok || zx81.Secondary != "Set up ZX81" || !strings.Contains(strings.Join(zx81.Body, " "), "Sinclair ZX81 › Set up ZX81") {
		t.Fatalf("ZX81 setup copy does not match the room button: %+v", zx81)
	}
	for _, tc := range []struct{ coreID, mark string }{
		{"fes.zx80", "ZX80"}, {"fes.ts1000", "TS1000"}, {"fes.ts1500", "TS1500"},
	} {
		card, ok := firmwareCardCopy("Sinclair ZX81", "Set up "+tc.mark, []firmwareCardModel{{CoreID: tc.coreID, Label: tc.mark, FirmwareFile: firmwareFixture[tc.coreID]}}, nil, true)
		if !ok || card.Secondary != "Set up "+tc.mark || !strings.Contains(strings.Join(card.Body, " "), "Sinclair ZX81 › Set up "+tc.mark) {
			t.Fatalf("%s setup copy does not match the room button: %+v", tc.coreID, card)
		}
	}
	// An older host lists nothing, so nothing is claimed as built in.
	old, ok := firmwareCardCopy("ZX Spectrum", "Set up system", spectrumModels(), nil, true)
	if !ok || old.Title != "The ZX Spectrum needs your firmware" || len(old.Body) != 5 {
		t.Fatalf("older host card %+v", old)
	}
	if _, ok := firmwareCardCopy("Pong", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.pong", Label: "Pong", FirmwareFile: firmwareFixture["fes.pong"]}}, nil, true); ok {
		t.Fatal("a family without firmware got a card")
	}
}

func firmwareCardHost(t *testing.T, status int, list []protocol.BundledFirmware) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/hardware" {
			// The card reads what the BIOS folders hold; nothing here.
			_, _ = w.Write([]byte(`{"machines":[]}`))
			return
		}
		if r.URL.Path != "/api/v1/library/firmware/bundled" {
			t.Errorf("unexpected %s", r.URL.Path)
			http.Error(w, "unexpected", 500)
			return
		}
		calls.Add(1)
		w.WriteHeader(status)
		if status == http.StatusOK {
			_ = json.NewEncoder(w).Encode(protocol.BundledFirmwareList{Firmware: list})
		}
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func waitFirmwareCard(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		loading := a.firmwareCard.Loading
		a.mu.Unlock()
		if !loading {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("firmware card request did not finish")
}

func stAction(firstUse bool) rooms.Action {
	return rooms.Action{Kind: rooms.ActionFirmwareInfo, CoreID: "fes.atari-st", CoreIDs: []string{"fes.atari-st"}, FamilyID: "fes.atari-st", FamilyLabel: "Atari ST", FirstUse: firstUse}
}

func TestFirmwareCardIsShownOncePerFamily(t *testing.T) {
	server, calls := firmwareCardHost(t, http.StatusOK, []protocol.BundledFirmware{testEmuTOS})
	prefs := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(prefs, tenfootPrefs{SafeAreaPct: 0.05, Theme: "night"}); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.SetPrefsPath(prefs)
	a.mu.Lock()
	a.openFirmwareCardLocked(stAction(true))
	a.mu.Unlock()
	waitFirmwareCard(t, a)
	a.mu.Lock()
	if !a.firmwareCard.Open || a.firmwareCardSnapshotLocked().Content.Title != "Built-in firmware: EmuTOS" {
		t.Fatalf("card not open: %+v", a.firmwareCard)
	}
	a.handleFirmwareCardLocked(CmdDetails)
	if !a.firmwareCard.LicenceView {
		t.Fatal("Y did not open the licence page")
	}
	a.handleFirmwareCardLocked(CmdBack)
	if !a.firmwareCard.Open || a.firmwareCard.LicenceView {
		t.Fatal("B on the licence page must return to the card")
	}
	a.handleFirmwareCardLocked(CmdSelect)
	open := a.firmwareCard.Open
	a.mu.Unlock()
	if open {
		t.Fatal("A did not close the card")
	}
	saved, err := loadTenfootPrefs(prefs)
	if err != nil || len(saved.FirmwareInfoSeen) != 1 || saved.FirmwareInfoSeen[0] != "fes.atari-st" || saved.Theme != "night" {
		t.Fatalf("saved prefs %+v err=%v", saved, err)
	}

	// A later launch reads the record and asks the host nothing.
	b := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	b.ctx = context.Background()
	b.SetPrefsPath(prefs)
	before := calls.Load()
	b.mu.Lock()
	b.openFirmwareCardLocked(stAction(true))
	loading := b.firmwareCard.Loading
	b.mu.Unlock()
	if loading || calls.Load() != before {
		t.Fatal("a seen family's first-use card was requested again")
	}
	// The Firmware button still reopens it.
	b.mu.Lock()
	b.openFirmwareCardLocked(stAction(false))
	b.mu.Unlock()
	waitFirmwareCard(t, b)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.firmwareCard.Open || b.firmwareCard.Content.Primary != "Close" {
		t.Fatalf("reopened card %+v", b.firmwareCard)
	}
}

func TestFirmwareCardBackDoesNotRecordFamily(t *testing.T) {
	server, _ := firmwareCardHost(t, http.StatusOK, []protocol.BundledFirmware{testEmuTOS})
	prefs := filepath.Join(t.TempDir(), "tenfoot.json")
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.SetPrefsPath(prefs)
	a.mu.Lock()
	a.openFirmwareCardLocked(stAction(true))
	a.mu.Unlock()
	waitFirmwareCard(t, a)
	a.mu.Lock()
	a.handleFirmwareCardLocked(CmdBack)
	open, seen := a.firmwareCard.Open, a.firmwareCardSeenLocked("fes.atari-st")
	a.mu.Unlock()
	if open || seen {
		t.Fatalf("B closed=%v recorded=%v", !open, seen)
	}
	if _, err := os.Stat(prefs); !os.IsNotExist(err) {
		t.Fatalf("B wrote prefs: %v", err)
	}
}

func TestFirmwareCardFailsClosed(t *testing.T) {
	// An older host has no route: the card names the user's file and claims
	// no built-in firmware.
	server, _ := firmwareCardHost(t, http.StatusNotFound, nil)
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	a.mu.Lock()
	a.openFirmwareCardLocked(stAction(true))
	a.mu.Unlock()
	waitFirmwareCard(t, a)
	a.mu.Lock()
	if !a.firmwareCard.Open || a.firmwareCard.Content.Title != "The Atari ST needs your firmware" {
		t.Fatalf("older host card %+v", a.firmwareCard)
	}
	a.mu.Unlock()

	// A host that cannot be asked shows nothing, and nothing is recorded.
	failing, _ := firmwareCardHost(t, http.StatusInternalServerError, nil)
	b := newTestApp(NewClient(failing.URL, failing.Client()), 1280, 720)
	b.ctx = context.Background()
	b.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	b.mu.Lock()
	b.openFirmwareCardLocked(stAction(true))
	b.mu.Unlock()
	waitFirmwareCard(t, b)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.firmwareCard.Open || b.firmwareCardSeenLocked("fes.atari-st") {
		t.Fatalf("failed request opened or recorded the card: %+v", b.firmwareCard)
	}
}

func TestPCFirmwareNeedsNoSeparateROMSelection(t *testing.T) {
	for _, tc := range []struct{ coreID, label string }{{"fes.pcxt-dos", "PC/XT"}, {"fes.pc386", "PC 386"}} {
		t.Run(tc.coreID, func(t *testing.T) {
			server, _ := firmwareCardHost(t, http.StatusOK, nil)
			a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			t.Cleanup(a.Stop)
			a.ctx = context.Background()
			a.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
			a.mu.Lock()
			a.openFirmwareCardLocked(rooms.Action{Kind: rooms.ActionFirmwareInfo, CoreID: tc.coreID, FamilyID: tc.coreID, FamilyLabel: tc.label})
			a.mu.Unlock()
			waitFirmwareCard(t, a)
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.firmwareCard.Open || a.status != tc.label+" has its firmware built in. There is nothing to add." {
				t.Fatalf("PC firmware selection: card=%+v status=%q", a.firmwareCard, a.status)
			}
		})
	}
}

func TestFirmwareCardRequestIsDroppedAfterRoomChanges(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_ = json.NewEncoder(w).Encode(protocol.BundledFirmwareList{Firmware: []protocol.BundledFirmware{testEmuTOS}})
	}))
	defer func() {
		releaseOnce.Do(func() { close(release) })
		server.Close()
	}()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	a.room = &rooms.Instance{}
	a.mu.Lock()
	a.openFirmwareCardLocked(stAction(true))
	a.mu.Unlock()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("firmware request did not start")
	}

	// This is the state after leaving the requesting room. The lookup must not
	// open its first-use card over the room picker when the host responds.
	a.mu.Lock()
	a.room = nil
	a.mu.Unlock()
	releaseOnce.Do(func() { close(release) })
	waitFirmwareCard(t, a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.firmwareCard.Open || a.firmwareCard.Loading {
		t.Fatalf("stale firmware reply changed the current screen: %+v", a.firmwareCard)
	}
}

func TestFirmwareCardPointerBlocksRoomTargetsAndOutsideClickBacksOut(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	content, ok := firmwareCardCopy("Atari ST", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.atari-st", Label: "Atari ST", FirmwareFile: firmwareFixture["fes.atari-st"]}}, []protocol.BundledFirmware{testEmuTOS}, false)
	if !ok {
		t.Fatal("firmware card copy unavailable")
	}
	card := FirmwareCardSnapshot{Open: true, Content: content}
	snap := Snapshot{Screen: a.Snapshot().Screen, FirmwareCard: card}
	cardRect := firmwareCardRect(snap)
	x, y := cardRect.X+cardRect.W/2, cardRect.Y+cardRect.H/2
	snap.Room = RoomSnapshot{Open: true, Width: snap.Screen.Width, Height: snap.Screen.Height, Frame: rooms.Frame{Hits: []rooms.Hit{{ID: "hidden-room-action", X: float32(x), Y: float32(y), W: 1, H: 1}}}}
	if underlying := HitTest(Snapshot{Screen: snap.Screen, Room: snap.Room}, x, y); underlying.Kind != PointerRoom || underlying.KeyID != "hidden-room-action" {
		t.Fatalf("test point does not hit the hidden room action: %+v", underlying)
	}
	if hit := HitTest(snap, x, y); hit.Kind != PointerNone {
		t.Fatalf("open firmware card forwarded a pointer into the room: %+v", hit)
	}

	a.firmwareCard = firmwareCardState{Open: true, Content: content}
	a.PointerClick(x, y, time.Now())
	if !a.firmwareCard.Open {
		t.Fatal("click inside the card should be ignored")
	}
	outsideX, outsideY := snap.Screen.contentLeft()+2, snap.Screen.contentTop()+2
	if firmwareCardRect(snap).contains(outsideX, outsideY) {
		t.Fatal("outside click test point lies inside the card")
	}
	if hit := HitTest(snap, outsideX, outsideY); hit.Kind != PointerBackdrop {
		t.Fatalf("outside click hit = %+v, want modal backdrop", hit)
	}
	a.PointerClick(outsideX, outsideY, time.Now())
	if a.firmwareCard.Open {
		t.Fatal("click outside the card should act as Back")
	}
}

func TestFirmwareCardRender(t *testing.T) {
	bundled := []protocol.BundledFirmware{testEmuTOS, testSpectrumROM("fes.spectrum", "48K ROM"), testSpectrumROM("fes.spectrum128", "128K ROMs"), testSpectrumROM("fes.spectrum-plus3", "+3 ROMs")}
	scenes := map[string]FirmwareCardSnapshot{}
	st, _ := firmwareCardCopy("Atari ST", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.atari-st", Label: "Atari ST", FirmwareFile: firmwareFixture["fes.atari-st"]}}, bundled, true)
	scenes["built-in"] = FirmwareCardSnapshot{Open: true, Content: st}
	scenes["licence"] = FirmwareCardSnapshot{Open: true, LicenceView: true, Content: st}
	spectrum, _ := firmwareCardCopy("ZX Spectrum", "Set up system", spectrumModels(), bundled, true)
	scenes["mixed"] = FirmwareCardSnapshot{Open: true, Content: spectrum}
	c64, _ := firmwareCardCopy("Commodore 64", "Set up system", []firmwareCardModel{firmwareCardModel{CoreID: "fes.c64", Label: "Commodore 64", FirmwareFile: firmwareFixture["fes.c64"]}}, bundled, true)
	scenes["your-rom"] = FirmwareCardSnapshot{Open: true, Content: c64}
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		for name, card := range scenes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				app := renderApp(t, size[0], size[1])
				snap := app.Snapshot()
				snap.Screen.Safe = insetsFromPct(size[0], size[1], DefaultSafeAreaPct)
				snap.Screen.Layout(size[0], size[1])
				snap.FirmwareCard = card
				r := firmwareCardRect(snap)
				// The panel's shadow falls 4 logical pixels right and down.
				shadow := 4 * retroLookFor(snap).s
				if r.X < snap.Screen.contentLeft() || r.Y < snap.Screen.contentTop() || r.X+r.W+shadow > snap.Screen.Width-snap.Screen.Safe.Right || r.Y+r.H+shadow > snap.Screen.Height-snap.Screen.Safe.Bottom {
					t.Fatalf("card escapes the safe area: %+v safe %+v", r, snap.Screen.Safe)
				}
				dev, err := gfx.NewSoftware(size[0], size[1])
				if err != nil {
					t.Fatal(err)
				}
				presentFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
				if out := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR")); out != "" {
					path := filepath.Join(out, fmt.Sprintf("firmware-card-%s-%dx%d.png", name, size[0], size[1]))
					file, err := os.Create(path)
					if err != nil {
						t.Fatal(err)
					}
					if err := png.Encode(file, dev.Snapshot()); err != nil {
						t.Fatal(err)
					}
					if err := file.Close(); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

// The catalog's firmware file is per core id: a DE25 ZX81 package carries its
// ROM in the bitstream, so a kit whose inventory says it needs no firmware
// shows no "needs your firmware" card for it. The inventory is read when the
// card opens, so a core installed since startup counts, and a failed read
// shows no card rather than a guess.
func TestFirmwareCardSkipsInstalledPackagesThatTakeNoFirmware(t *testing.T) {
	for _, tc := range []struct {
		name  string
		needs string
		err   error
		open  bool
	}{
		{name: "ROM in the bitstream", needs: "unsupported"},
		{name: "takes a ROM", needs: "firmware", open: true},
		{name: "inventory unreadable", needs: "firmware", err: errors.New("kit busy")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := firmwareCardHost(t, http.StatusOK, nil)
			a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			a.ctx = context.Background()
			a.SetCoreRecords([]corecatalog.CoreRecord{{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{
				CoreID: "fes.zx81", Label: "ZX81", MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "an 8 KiB ZX81 BASIC ROM"},
			}}})
			cores := &fakeLocalCores{}
			a.SetKitLocal(cores, nil)
			cores.cores = []localcores.Core{{CoreID: "fes.zx81", Needs: tc.needs}}
			cores.listErr = tc.err
			a.mu.Lock()
			a.openFirmwareCardLocked(rooms.Action{Kind: rooms.ActionFirmwareInfo, CoreID: "fes.zx81", CoreIDs: []string{"fes.zx81"}, FamilyID: "zx81", FamilyLabel: "ZX81"})
			a.mu.Unlock()
			waitFirmwareCard(t, a)
			a.mu.Lock()
			open := a.firmwareCard.Open
			a.mu.Unlock()
			if open != tc.open {
				t.Fatalf("card open = %v", open)
			}
		})
	}
}

// The card's own words are never cut: a family's longest text says where to
// put a file and ends with the setup action's name.
func TestFirmwareCardShowsItsWholeText(t *testing.T) {
	card, _ := firmwareCardCopy("Commodore Amiga", "Set up system", []firmwareCardModel{{CoreID: "fes.amiga-1200", Label: "Amiga 1200", FirmwareFile: "a 512 KiB Kickstart 3.1 ROM for the Amiga 1200"}}, nil, false)
	card = card.withAddFile()
	for _, size := range [][2]int{{1280, 720}, {1024, 600}, {1920, 1080}} {
		app := renderApp(t, size[0], size[1])
		snap := app.Snapshot()
		snap.Screen.Safe = insetsFromPct(size[0], size[1], DefaultSafeAreaPct)
		snap.Screen.Layout(size[0], size[1])
		snap.FirmwareCard = FirmwareCardSnapshot{Open: true, Content: card}
		l := retroLookFor(snap)
		r := firmwareCardRect(snap)
		inner := r.W - 2*firmwareCardPad*l.s
		p := planFirmwareCard(snap, card, inner, l)
		for i, lines := range p.body {
			if got := strings.Join(lines, " "); got != card.Body[i] {
				t.Errorf("%v: %q, want %q", size, got, card.Body[i])
			}
		}
		if p.height(l) > r.H {
			t.Errorf("%v: text %d high on a card of %d", size, p.height(l), r.H)
		}
	}
}

// Both actions stay inside the card for every input kind: when the
// keyboard's prompts make them too wide for one row, the secondary goes under
// the primary.
func TestFirmwareCardActionsFitThePanel(t *testing.T) {
	c64, _ := firmwareCardCopy("Commodore 64", "Set up system", []firmwareCardModel{{CoreID: "fes.c64", Label: "Commodore 64", FirmwareFile: firmwareFixture["fes.c64"]}}, nil, true)
	for _, size := range [][2]int{{1280, 720}, {1024, 600}, {1920, 1080}} {
		for _, kind := range []InputKind{InputKeyboard, InputGamepad, InputMouse} {
			t.Run(fmt.Sprintf("%dx%d-%v", size[0], size[1], kind), func(t *testing.T) {
				app := renderApp(t, size[0], size[1])
				snap := app.Snapshot()
				snap.Screen.Safe = insetsFromPct(size[0], size[1], DefaultSafeAreaPct)
				snap.Screen.Layout(size[0], size[1])
				snap.Affinity = kind
				snap.FirmwareCard = FirmwareCardSnapshot{Open: true, Content: c64}
				l := retroLookFor(snap)
				r := firmwareCardRect(snap)
				inner := r.W - 2*firmwareCardPad*l.s
				p := planFirmwareCard(snap, c64, inner, l)
				if len(p.buttons) != 2 {
					t.Fatalf("%d actions, want 2", len(p.buttons))
				}
				for i, b := range p.buttons {
					if firmwareCardButtonInset*l.s+b.X+b.W > inner || b.Y+b.H > p.buttonsHeight(l) {
						t.Fatalf("action %d at %+v leaves the card's %d x %d", i, b, inner, p.buttonsHeight(l))
					}
				}
				if p.buttons[1].X < p.buttons[0].W && p.buttons[1].Y < p.buttons[0].H {
					t.Fatalf("actions overlap: %+v", p.buttons)
				}
			})
		}
	}
}

// The person's own C64 firmware in the C64 games folder's BIOS folder is
// what the host starts with, so the card says so instead of asking for it.
func TestFirmwareCardSaysTheBIOSFolderFileIsUsed(t *testing.T) {
	models := []firmwareCardModel{{CoreID: "fes.c64", Label: "Commodore 64", FirmwareFile: "c64 kernal + basic + chargen (20 KiB)", Systems: []protocol.System{"c64"}}}
	installed := []localcores.Core{{CoreID: "fes.c64", Needs: "firmware", FirmwareSize: 20480}}
	markFirmwareInBIOS(models, installed, map[string][]int64{"c64": {512, 20480}, "zx81": {8192}})
	c, ok := firmwareCardCopy("Commodore 64", "Set up system", models, nil, false)
	if !ok || c.Title != "Firmware from your BIOS folder" || strings.Contains(strings.Join(c.Body, " "), "needs") {
		t.Fatalf("card = %+v ok=%v", c, ok)
	}
	if _, ok := firmwareCardCopy("Commodore 64", "Set up system", models, nil, true); ok {
		t.Fatal("first use shows a card with nothing to do")
	}
	// Without the file, the card asks for it and points at the BIOS folder.
	models[0].InBIOS = false
	markFirmwareInBIOS(models, installed, map[string][]int64{"c64": {512}})
	c, ok = firmwareCardCopy("Commodore 64", "Set up system", models, nil, false)
	if !ok || c.Title != "The Commodore 64 needs your firmware" || !strings.Contains(strings.Join(c.Body, " "), "BIOS folder") {
		t.Fatalf("card without the file = %+v ok=%v", c, ok)
	}
}

// A pad's Y (triangle) does what the card's second button says.
func TestFirmwareCardPadYRunsTheSecondAction(t *testing.T) {
	y := CommandFromButton(ButtonNorth)
	a := newTestApp(NewClient("http://127.0.0.1:1", nil), 1280, 720)
	a.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	now := time.Now()
	open := func(secondary string) {
		a.mu.Lock()
		a.firmwareCard = firmwareCardState{Open: true, FirstUse: true, Family: "amiga", CoreID: "fes.amiga",
			Content: firmwareCardContent{Primary: "Continue to Amiga", Secondary: secondary, LicenceView: []string{"text"}}}
		a.mu.Unlock()
	}

	open("Licence")
	a.HandleCommand(y, now)
	if !a.Snapshot().FirmwareCard.LicenceView {
		t.Fatal("Y did not open the licence page")
	}
	a.HandleCommand(y, now)
	if snap := a.Snapshot().FirmwareCard; !snap.Open || snap.LicenceView {
		t.Fatalf("Y on the licence page must return to the card: %+v", snap)
	}

	open("Set up system")
	a.HandleCommand(y, now)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.firmwareCard.Open || !a.coreLibrary.Open || a.coreLibrary.FilterCoreID != "fes.amiga" {
		t.Fatalf("Y did not open system setup: card=%v setup=%v core=%q", a.firmwareCard.Open, a.coreLibrary.Open, a.coreLibrary.FilterCoreID)
	}
	if !a.firmwareCardSeen["amiga"] {
		t.Fatal("setup from the card must record it as seen")
	}

	// Setup waits for a running machine, and says so.
	a.coreLibrary.Open = false
	a.session.State = "active"
	a.firmwareCard = firmwareCardState{Open: true, Family: "amiga", CoreID: "fes.amiga", Content: firmwareCardContent{Secondary: "Set up system"}}
	a.handleFirmwareCardLocked(y)
	if a.coreLibrary.Open || !strings.HasPrefix(a.status, "Stop the running machine") {
		t.Fatalf("with a machine running: setup=%v status=%q", a.coreLibrary.Open, a.status)
	}
}
