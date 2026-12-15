// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func roomsBackendFixture(t *testing.T) (*serviceFixture, *ProgramBackend, *hostclient.Client) {
	t.Helper()
	r, _ := mixedMenuTest(t)
	f := r.f
	loader, err := f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	f.loader = loader
	f.s.state.loader = loader
	f.loader.boot.cpu = f.cpu

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	mockPort := newStandardMockPort(f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	mockPort.mediaMin = cg.FesComputerZx81TapeMinBytes
	mockPort.mediaMax = cg.FesDe25ComputerZx81TapeMaxBytes
	mockPort.snapTag = uint16(cg.FesComputerZx81TapeLayoutTag)
	mockPort.snapMajor = uint16(cg.FesComputerZx81TapeLayoutMajor)
	mockPort.snapMinor = uint16(cg.FesComputerZx81TapeLayoutMinor)
	f.cpu.port = mockPort

	zx81Spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	zx80Spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx80")
	if !ok {
		t.Fatal("missing fes.zx80 spec")
	}

	zx81Req, zx81Files, _, _ := standardPackageFixture(t, loader, zx81Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	for k, v := range zx81Files {
		f.files.files[k] = &fstest.MapFile{Data: v}
	}
	zx80Req, zx80Files, _, _ := standardPackageFixture(t, loader, zx80Spec, 1, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	for k, v := range zx80Files {
		f.files.files[k] = &fstest.MapFile{Data: v}
	}

	tapeData := []byte("0123456789abcdef")
	tapeSum := sha256.Sum256(tapeData)
	tapeDigest := hex.EncodeToString(tapeSum[:])

	tapeReq := packagestore.TapeRequest{
		Path:   "fesdata3/games/zx81/Manic_Miner.p",
		SHA256: tapeDigest,
		Size:   int64(len(tapeData)),
	}
	zx81TapeReq, zx81TapeFiles, _, _ := standardPackageFixture(t, loader, zx81Spec, 2, tapeReq, packagestore.TapeRequest{})
	for k, v := range zx81TapeFiles {
		f.files.files[k] = &fstest.MapFile{Data: v}
	}
	f.files.files[zx81TapeReq.Tape.Path] = &fstest.MapFile{Data: tapeData}

	otherTape := packagestore.TapeRequest{
		Path:   "fesdata3/games/zx81/3D_Maze.p",
		SHA256: tapeDigest,
		Size:   int64(len(tapeData)),
	}
	otherReq, otherFiles, _, _ := standardPackageFixture(t, loader, zx81Spec, 3, otherTape, packagestore.TapeRequest{})
	for k, v := range otherFiles {
		f.files.files[k] = &fstest.MapFile{Data: v}
	}
	f.files.files[otherReq.Tape.Path] = &fstest.MapFile{Data: tapeData}

	// Same title on ZX80 to exercise grouped=game & /api/v1/library/releases.
	dupTape := packagestore.TapeRequest{
		Path:   "fesdata3/games/zx80/Manic_Miner.p",
		SHA256: tapeDigest,
		Size:   int64(len(tapeData)),
	}
	dupReq, dupFiles, _, _ := standardPackageFixture(t, loader, zx80Spec, 4, dupTape, packagestore.TapeRequest{})
	for k, v := range dupFiles {
		f.files.files[k] = &fstest.MapFile{Data: v}
	}
	f.files.files[dupReq.Tape.Path] = &fstest.MapFile{Data: tapeData}

	entries := []ProgramEntry{
		{ID: "zx81", Title: "Sinclair ZX81", System: "zx81", Request: zx81Req},
		{ID: "zx80", Title: "Sinclair ZX80", System: "zx80", Request: zx80Req},
		{ID: "zx81-manic-miner", Title: "Manic Miner", System: "zx81", Request: zx81TapeReq},
		{ID: "zx80-manic-miner", Title: "Manic Miner", System: "zx80", Request: dupReq},
		{ID: "zx81-3d-maze", Title: "3D Maze", System: "zx81", Request: otherReq},
	}
	b, err := NewProgramBackend(f.s, entries)
	if err != nil {
		t.Fatal(err)
	}
	return f, b, hostclient.NewClient("http://native.invalid", &http.Client{Transport: b})
}

func TestProgramBackendRoomsAndSettingsEndpoints(t *testing.T) {
	_, b, c := roomsBackendFixture(t)
	ctx := context.Background()

	// 1. Machines vs titles filtering + core_entry_kind echo.
	machines, _, err := c.ListGames(ctx, hostclient.GameListQuery{
		Platform:      "fpga",
		CoreIDs:       []string{"fes.zx81", "fes.zx80"},
		CoreEntryKind: "machine",
	})
	if err != nil {
		t.Fatalf("ListGames(machine): %v", err)
	}
	if len(machines) != 2 {
		t.Fatalf("machines = %+v, want 2", machines)
	}
	if machines[0].CoreEntryKind != "machine" {
		t.Fatalf("CoreEntryKind = %q, want machine", machines[0].CoreEntryKind)
	}

	titles, nextCursor, err := c.ListGames(ctx, hostclient.GameListQuery{
		Platform:      "fpga",
		CoreIDs:       []string{"fes.zx81"},
		CoreEntryKind: "title",
	})
	if err != nil || nextCursor != "" {
		t.Fatalf("ListGames(title): err=%v nextCursor=%q", err, nextCursor)
	}
	if len(titles) != 2 {
		t.Fatalf("zx81 titles = %+v, want 2", titles)
	}

	// Cursor pagination when limit truncates results, plus invalid cursor rejection.
	page1, cursor1, err := c.ListGames(ctx, hostclient.GameListQuery{
		Platform:      "fpga",
		CoreIDs:       []string{"fes.zx81"},
		CoreEntryKind: "title",
		Limit:         1,
	})
	if err != nil || len(page1) != 1 || cursor1 == "" {
		t.Fatalf("ListGames page1 = %+v cursor=%q err=%v", page1, cursor1, err)
	}
	page2, cursor2, err := c.ListGames(ctx, hostclient.GameListQuery{
		Platform:      "fpga",
		CoreIDs:       []string{"fes.zx81"},
		CoreEntryKind: "title",
		Cursor:        cursor1,
		Limit:         1,
	})
	if err != nil || len(page2) != 1 || cursor2 != "" || page2[0].ID == page1[0].ID {
		t.Fatalf("ListGames page2 = %+v cursor=%q err=%v (page1=%+v)", page2, cursor2, err, page1)
	}
	if _, _, err := c.ListGames(ctx, hostclient.GameListQuery{Cursor: "not-a-cursor"}); err == nil {
		t.Fatal("expected error for invalid cursor")
	}

	// 2. Windowed grouped=game query deduplicates by game_key, excludes machines, builds letter offsets.
	win, err := c.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		ByGame: true,
		Query:  hostclient.GameListQuery{Limit: 10},
	})
	if err != nil {
		t.Fatalf("ListGamesWindow(by_game): %v", err)
	}
	if win.Total != 2 || len(win.Games) != 2 {
		t.Fatalf("by_game window = total:%d len:%d (%+v), want 2 titles", win.Total, len(win.Games), win.Games)
	}
	if win.Games[0].Title != "3D Maze" || win.Games[1].Title != "Manic Miner" {
		t.Fatalf("unexpected title order: %+v", win.Games)
	}
	if win.Games[1].VariantCount != 2 {
		t.Fatalf("Manic Miner VariantCount = %d, want 2", win.Games[1].VariantCount)
	}
	if win.LetterOffsets["#"] != 0 || win.LetterOffsets["M"] != 1 {
		t.Fatalf("unexpected letter offsets: %+v", win.LetterOffsets)
	}

	// Letter jump.
	jump, err := c.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		ByGame: true,
		Letter: "m",
		Query:  hostclient.GameListQuery{Limit: 1},
	})
	if err != nil || jump.Offset != 1 || len(jump.Games) != 1 || jump.Games[0].Title != "Manic Miner" {
		t.Fatalf("letter jump M = %+v err=%v", jump, err)
	}

	// 3. Single game lookup + 404.
	g, err := c.Game(ctx, "zx81-manic-miner")
	if err != nil || g.ID != "zx81-manic-miner" || g.GameKey != "manic miner" {
		t.Fatalf("Game = %+v err=%v", g, err)
	}
	if _, err := c.Game(ctx, "missing-game"); err == nil {
		t.Fatal("expected error for missing game")
	}

	// 4. Releases across systems.
	releases, err := c.GameReleases(ctx, "manic miner")
	if err != nil || len(releases) != 2 {
		t.Fatalf("GameReleases = %+v err=%v", releases, err)
	}

	// 5. Hardware snapshot, KitLocalCores, and Health.
	hw, err := c.Hardware(ctx)
	if err != nil || len(hw.Computers) != 2 || !hw.Computers[0].Ready {
		t.Fatalf("Hardware = %+v err=%v", hw, err)
	}
	local, err := c.KitLocalCores(ctx)
	if err != nil || len(local) != 2 {
		t.Fatalf("KitLocalCores = %+v err=%v", local, err)
	}
	health, err := c.Health(ctx)
	if err != nil || !health.Ready || !health.TargetReachable || !health.TargetReady || health.Connection.State != "" {
		t.Fatalf("Health = %+v err=%v", health, err)
	}

	// 6. Library settings GET + PATCH.
	settings, err := c.LibrarySettings(ctx)
	if err != nil || settings.VideoProfile != "direct" || settings.AttractIdleSeconds != 180 {
		t.Fatalf("LibrarySettings = %+v err=%v", settings, err)
	}
	idle := 300
	profile := "scanlines"
	updated, err := c.PatchLibrarySettings(ctx, hostclient.LibrarySettingsPatch{
		AttractIdleSeconds: &idle,
		VideoProfile:       &profile,
	})
	if err != nil || updated.VideoProfile != "scanlines" || updated.AttractIdleSeconds != 300 {
		t.Fatalf("PatchLibrarySettings = %+v err=%v", updated, err)
	}

	// 7. Recents updated after launch.
	res, err := c.Launch(ctx, "zx81-manic-miner")
	if err != nil || res.State != "active" {
		t.Fatalf("Launch = %+v err=%v", res, err)
	}
	recents, _, err := c.ListGames(ctx, hostclient.GameListQuery{Collection: "recents"})
	if err != nil || len(recents) != 1 || recents[0].ID != "zx81-manic-miner" {
		t.Fatalf("recents = %+v err=%v", recents, err)
	}
	_ = b
}

func TestDefaultDE25CoreRecordsCoverage(t *testing.T) {
	records := DefaultDE25CoreRecords()
	seen := make(map[string]bool, len(records))
	for _, r := range records {
		seen[r.Core.CoreID] = true
		if r.Core.Presentation == nil {
			t.Fatalf("%s missing presentation", r.Core.CoreID)
		}
	}
	for _, std := range runtimeadmission.DE25StandardCores() {
		if !seen[std.ID] {
			t.Fatalf("DefaultDE25CoreRecords missing DE25 standard core %s", std.ID)
		}
	}
}

func TestProgramPreferencesResolveNativeHome(t *testing.T) {
	volatile := &ProgramPreferences{}
	if useRooms, room := volatile.ResolveNativeHome(); !useRooms || room != "example.home" {
		t.Fatalf("volatile ResolveNativeHome = (%t, %q), want (true, example.home)", useRooms, room)
	}
	raw, err := volatile.ReadPreferences()
	if err != nil || !strings.Contains(string(raw), `"home":"library"`) {
		t.Fatalf("ReadPreferences default changed: %q err=%v", string(raw), err)
	}

	// Preallocated 64 KiB image bootstrap sentinel defaults to modern Rooms UI.
	padded := append([]byte(`{"home":"library","attract_enabled":false}`), make([]byte, 128)...)
	sentinel := &ProgramPreferences{data: padded}
	if useRooms, room := sentinel.ResolveNativeHome(); !useRooms || room != "example.home" {
		t.Fatalf("sentinel ResolveNativeHome = (%t, %q), want (true, example.home)", useRooms, room)
	}

	// Explicit user-saved preference selecting library must be honored.
	userLib := &ProgramPreferences{}
	if err := userLib.WritePreferences([]byte(`{"safe_area_pct":0.05,"layout":"grid","home":"library","attract_enabled":false}`)); err != nil {
		t.Fatalf("WritePreferences: %v", err)
	}
	if useRooms, room := userLib.ResolveNativeHome(); useRooms || room != "" {
		t.Fatalf("userLib ResolveNativeHome = (%t, %q), want (false, \"\")", useRooms, room)
	}

	// Explicit rooms preference defaults empty home_room to example.home and preserves explicit rooms.
	userRooms := &ProgramPreferences{data: []byte(`{"safe_area_pct":0.05,"layout":"grid","home":"rooms"}`)}
	if useRooms, room := userRooms.ResolveNativeHome(); !useRooms || room != "example.home" {
		t.Fatalf("userRooms ResolveNativeHome = (%t, %q), want (true, example.home)", useRooms, room)
	}
	customRoom := &ProgramPreferences{data: []byte(`{"safe_area_pct":0.05,"layout":"grid","home":"rooms","home_room":"example.computers"}`)}
	if useRooms, room := customRoom.ResolveNativeHome(); !useRooms || room != "example.computers" {
		t.Fatalf("customRoom ResolveNativeHome = (%t, %q), want (true, example.computers)", useRooms, room)
	}
}

func TestReadFATCorePackageLibrary(t *testing.T) {
	ctx := context.Background()
	newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		payload := launcherStaging(t, f)
		for name, data := range payload {
			f.r.f.files.files[name] = &fstest.MapFile{Data: data}
		}
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
		if !ok {
			t.Fatal("missing fes.zx81")
		}
		req, files, _, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		f.r.f.files.files[FATCorePackageArchives+"/"+req.PackageID+".fcore"] = &fstest.MapFile{Data: files[req.Path]}
		selJSON, err := json.Marshal(map[string]any{
			"version": 1,
			"selections": []map[string]string{
				{"core_id": "fes.zx81", "package_id": req.PackageID},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.r.f.files.files[FATCorePackageSelections] = &fstest.MapFile{Data: selJSON}

		startup, err := ReadProgramStartup(ctx, f.r.f.store, true, true)
		if err != nil {
			t.Fatalf("ReadProgramStartup: %v", err)
		}
		var found bool
		for _, e := range startup.Entries {
			if e.ID == "zx81" && e.Request.PackageID == req.PackageID {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("FAT core selection missing from startup entries: %+v", startup.Entries)
		}
	})
}

func TestTenfootRoomsAppEndToEndWithProgramBackend(t *testing.T) {
	f, b, _ := roomsBackendFixture(t)
	client := tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b, Timeout: 10 * time.Second})
	device, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	renderDevice := gfx.NewFrameCache(device)
	presenter, err := tenfoot.NewPresenter(renderDevice)
	if err != nil {
		t.Fatal(err)
	}
	defer presenter.Close()

	app := tenfoot.NewApp(client, 1280, 720, 400)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	prefs := &ProgramPreferences{}
	if err := app.SetPreferenceStore(prefs); err != nil {
		t.Fatal(err)
	}
	app.SetCoreRecords(DefaultDE25CoreRecords())
	rooms.PrepareDrawAssets()
	if look, err := theme.ResolveWithDir("", theme.NameRetro); err != nil {
		t.Fatalf("ResolveWithDir(retro): %v", err)
	} else {
		app.SetTheme(look)
	}
	app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
	app.EnableNativeLocalCores()
	app.SetAllCores(true)
	if useRooms, homeRoom := prefs.ResolveNativeHome(); useRooms {
		app.SetHomeRooms(true)
		if homeRoom != "" {
			app.SetHomeRoom(homeRoom)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	app.Start(ctx)
	defer app.Stop()

	waitUntil := func(desc string, cond func(tenfoot.Snapshot) bool) tenfoot.Snapshot {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			now := time.Now()
			app.Tick(now)
			snap := app.Snapshot()
			if err := presenter.Draw(snap); err != nil {
				t.Fatalf("Draw(%s): %v", desc, err)
			}
			if cond(snap) {
				return snap
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s; snap.Status=%q roomOpen=%t roomID=%q roomErr=%q dest=%+v settings=%+v",
					desc, snap.Status, snap.Room.Open, snap.Room.ID, snap.Room.Err, snap.Room.Destination, snap.Settings)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// 1. example.home opens cleanly, resolves GAMES shelf destination, and reports healthy target.
	snap := waitUntil("example.home GAMES ready", func(s tenfoot.Snapshot) bool {
		return s.Room.Open && s.Room.ID == "example.home" && s.Room.Err == "" &&
			s.Room.Destination.Kind == rooms.KindGame && s.Room.Destination.GameID != "" &&
			s.Health.Ready && !s.Health.HostUnreachable && s.Health.TargetReachable && s.Health.TargetReady
	})
	if snap.Health.Line != "" {
		t.Fatalf("Health.Line = %q, want empty", snap.Health.Line)
	}
	if snap.Room.Destination.Label != "3D Maze" {
		t.Fatalf("first home game = %+v", snap.Room.Destination)
	}

	// 2. Settings opens and hydrates cleanly (no "settings failed").
	app.HandleCommand(tenfoot.CmdSettings, time.Now())
	waitUntil("Settings hydrated", func(s tenfoot.Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading
	})
	if got := app.Snapshot().Settings.Status; got != "" {
		t.Fatalf("Settings.Status = %q, want empty", got)
	}
	app.HandleCommand(tenfoot.CmdBack, time.Now())
	waitUntil("Settings closed", func(s tenfoot.Snapshot) bool {
		return !s.Settings.Open
	})

	// 3. Switch to SYSTEMS tab (RB = CmdFilterNext) and step to the ZX81 family (makers sort alphabetically on separate rows: Atari < Commodore < PC compatible < Sinclair).
	app.HandleCommand(tenfoot.CmdFilterNext, time.Now())
	waitUntil("SYSTEMS tab open", func(s tenfoot.Snapshot) bool {
		return s.Room.Destination.Kind == rooms.KindFamily
	})
	for range 6 {
		if snap = app.Snapshot(); snap.Room.Destination.CoreID == "fes.zx81" {
			break
		}
		if snap.Room.Destination.CoreID == "fes.spectrum" {
			app.HandleCommand(tenfoot.CmdRight, time.Now())
			waitUntil("SYSTEMS ZX81 after Spectrum", func(s tenfoot.Snapshot) bool {
				return s.Room.Destination.CoreID == "fes.zx81"
			})
			break
		}
		app.HandleCommand(tenfoot.CmdDown, time.Now())
		waitUntil("SYSTEMS stepped down", func(s tenfoot.Snapshot) bool {
			return s.Room.Destination.CoreID != snap.Room.Destination.CoreID
		})
	}
	waitUntil("SYSTEMS ZX81 family ready", func(s tenfoot.Snapshot) bool {
		return s.Room.Destination.Kind == rooms.KindFamily &&
			s.Room.Destination.CoreID == "fes.zx81" &&
			s.Room.Destination.Availability == rooms.AvailReady
	})

	// 4. Switch back to GAMES (LB = CmdFilterPrev), select 3D Maze, and launch without session/display error.
	app.HandleCommand(tenfoot.CmdFilterPrev, time.Now())
	waitUntil("back on GAMES", func(s tenfoot.Snapshot) bool {
		return s.Room.Destination.Kind == rooms.KindGame && s.Room.Destination.GameID == "zx81-3d-maze"
	})
	app.HandleCommand(tenfoot.CmdSelect, time.Now())
	waitUntil("active session after launch", func(s tenfoot.Snapshot) bool {
		return s.Session.State == "active" && s.Session.GameID == "zx81-3d-maze"
	})
	if f.s.Status().State != ProgramRunning {
		t.Fatalf("service state = %v, want ProgramRunning", f.s.Status().State)
	}
}
