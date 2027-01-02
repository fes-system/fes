// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/hostclient"
)

func TestEncodeDecodeSMBPlaces(t *testing.T) {
	raw, err := EncodeSMBPlaces([]string{"/smb0/Games", "/smb0/Alpha", "/smb0/Games"})
	if err != nil {
		t.Fatalf("EncodeSMBPlaces: %v", err)
	}
	got, err := DecodeSMBPlaces(raw)
	if err != nil {
		t.Fatalf("DecodeSMBPlaces: %v", err)
	}
	want := []string{"/smb0/Alpha", "/smb0/Games"}
	if !slices.Equal(got, want) {
		t.Fatalf("decoded places = %v, want %v", got, want)
	}
	for _, bad := range [][]string{{"/usb0/Games"}, {"/smb0/../etc"}, {"/smb01/Games"}} {
		if _, err := EncodeSMBPlaces(bad); err == nil {
			t.Fatalf("expected EncodeSMBPlaces(%v) to fail", bad)
		}
	}
	if _, err := DecodeSMBPlaces([]byte(`{"places":["/smb0"],"extra":true}`)); err == nil {
		t.Fatal("expected unknown JSON field rejected")
	}
}

func TestReadSMBGamesLibrary(t *testing.T) {
	ctx := context.Background()
	var (
		entries []ProgramEntry
		states  []hostclient.GamesPlace
		wantSum [32]byte
	)
	newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}

		zxSpec, _ := runtimeadmission.FindDE25StandardCore("fes.zx81")
		zxReq, zxFiles, _, _ := standardPackageFixture(t, loader, zxSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		for k, data := range zxFiles {
			f.r.f.files.files[k] = &fstest.MapFile{Data: data}
		}
		f.r.f.files.files[SMBMountPrefix+"/Games/zx81/maze.p"] = &fstest.MapFile{Data: []byte("maze-zx81-rom")}
		wantSum = sha256.Sum256([]byte("maze-zx81-rom"))
		f.r.f.files.files[SMBMountPrefix+"/Games/zx81/readme.txt"] = &fstest.MapFile{Data: []byte("ignore")}
		f.r.f.files.files[SMBMountPrefix+"/Games/neogeo/mslug.zip"] = &fstest.MapFile{Data: []byte("no-core-installed")}
		f.r.f.files.files[SMBMountPrefix+"/Games/bios/skip.p"] = &fstest.MapFile{Data: []byte("skip")}
		f.r.f.files.files[SMBMountPrefix+"/Games/dc/game/disc.gdi"] = &fstest.MapFile{Data: []byte("gdi")}
		f.r.f.files.files[SMBMountPrefix+"/Games/pc386/dos.vhd"] = &fstest.MapFile{Data: make([]byte, packagestore.MinAtaDiskBytes)}
		f.r.f.files.files[SMBMountPrefix+"/Games/pcp5/win95.img"] = &fstest.MapFile{Data: make([]byte, packagestore.MinAtaDiskBytes)}

		initial := []ProgramEntry{
			{ID: "zx81", Title: "ZX81", System: "zx81", Request: zxReq},
		}
		entries, states, err = ReadSMBGamesLibrary(ctx, f.r.f.store, initial, []string{"/smb0/Games", "/smb0/Missing"})
		if err != nil {
			t.Fatalf("ReadSMBGamesLibrary: %v", err)
		}
	})

	if len(entries) != 2 {
		t.Fatalf("entries len = %d, want 2: %+v", len(entries), entries)
	}
	game := entries[1]
	if game.System != "zx81" || game.Title != "maze" || game.Request.Tape.Path != "smb0/Games/zx81/maze.p" {
		t.Fatalf("unexpected SMB game entry: %+v", game)
	}
	if game.Request.Tape.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("SHA256 = %q, want %q", game.Request.Tape.SHA256, hex.EncodeToString(wantSum[:]))
	}
	if !isFESData3UserGameEntry(game) {
		t.Fatal("expected SMB game entry to be treated as managed user-game entry during refresh")
	}

	if len(states) != 2 {
		t.Fatalf("states len = %d, want 2: %+v", len(states), states)
	}
	if states[0].Path != "/smb0/Games" || states[0].State != "ready" || states[0].Files != 5 || len(states[0].Systems) != 5 {
		t.Fatalf("unexpected /smb0/Games place state: %+v", states[0])
	}
	if states[1].Path != "/smb0/Missing" || states[1].State != "offline" {
		t.Fatalf("unexpected /smb0/Missing place state: %+v", states[1])
	}
	var sawZX, sawNG, sawDC, sawPC386, sawPCP5 bool
	for _, sys := range states[0].Systems {
		if sys.System == "zx81" && sys.Path == "zx81" && sys.Files == 1 && sys.RootID == "/smb0/Games/zx81" {
			sawZX = true
		}
		if sys.System == "neogeo" && sys.Path == "neogeo" && sys.Files == 1 && sys.RootID == "" {
			sawNG = true
		}
		if sys.System == "dreamcast" && sys.Path == "dc" && sys.Files == 1 && sys.RootID == "" {
			sawDC = true
		}
		if sys.System == "pc386" && sys.Path == "pc386" && sys.Files == 1 && sys.RootID == "" {
			sawPC386 = true
		}
		if sys.System == "pcp5" && sys.Path == "pcp5" && sys.Files == 1 && sys.RootID == "" {
			sawPCP5 = true
		}
	}
	if !sawZX || !sawNG || !sawDC || !sawPC386 || !sawPCP5 {
		t.Fatalf("unexpected systems in /smb0/Games: %+v", states[0].Systems)
	}
}

type fakeGamesPlacesProvider struct {
	places []string
}

func (f *fakeGamesPlacesProvider) list() hostclient.GamesPlaces {
	out := []hostclient.GamesPlace{DefaultCardGamesPlace()}
	for _, p := range f.places {
		out = append(out, hostclient.GamesPlace{
			Path:    p,
			State:   "ready",
			Systems: []hostclient.GamesPlaceSystem{},
			Left:    []hostclient.GamesPlaceLeft{},
			NoCore:  []hostclient.GamesPlaceNoCore{},
		})
	}
	return hostclient.GamesPlaces{Places: out, Offers: []string{}, Chosen: []string{}}
}

func (f *fakeGamesPlacesProvider) ListGamesPlaces(context.Context) (hostclient.GamesPlaces, error) {
	return f.list(), nil
}

func (f *fakeGamesPlacesProvider) AddGamesPlace(_ context.Context, path string) (hostclient.GamesPlaces, error) {
	if !slices.Contains(f.places, path) {
		f.places = append(f.places, path)
	}
	return f.list(), nil
}

func (f *fakeGamesPlacesProvider) RemoveGamesPlace(_ context.Context, path string) error {
	idx := slices.Index(f.places, path)
	if idx < 0 {
		return ErrGamesPlaceNotFound
	}
	f.places = append(f.places[:idx], f.places[idx+1:]...)
	return nil
}

func (f *fakeGamesPlacesProvider) ScanGamesPlace(_ context.Context, path string) (hostclient.GamesPlaces, error) {
	if path != "/"+FESData3GamesRoot && !slices.Contains(f.places, path) {
		return hostclient.GamesPlaces{}, ErrGamesPlaceNotFound
	}
	return f.list(), nil
}

func TestProgramBackendGamesPlacesRoutes(t *testing.T) {
	_, b, _ := backendFixture(t)

	// Unwired provider still returns fixed card place on GET.
	rInit := doBackendReq(t, b, http.MethodGet, "/api/v1/library/places", "")
	defer rInit.Body.Close()
	if rInit.StatusCode != http.StatusOK {
		t.Fatalf("GET places (nil) status = %d, want 200", rInit.StatusCode)
	}
	var initList hostclient.GamesPlaces
	if err := json.NewDecoder(rInit.Body).Decode(&initList); err != nil {
		t.Fatal(err)
	}
	if len(initList.Places) != 1 || !initList.Places[0].Fixed || initList.Places[0].Path != "/"+FESData3GamesRoot {
		t.Fatalf("unexpected default places: %+v", initList)
	}

	b.SetGamesPlaces(&fakeGamesPlacesProvider{})

	// Reject paths outside /smb0 and deleting the fixed card place.
	if r := doBackendReq(t, b, http.MethodPost, "/api/v1/library/places", `{"path":"/usb0/Games"}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST invalid place status = %d, want 400", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodDelete, "/api/v1/library/places?path=/fesdata3/games", ""); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("DELETE fixed card place status = %d, want 400", r.StatusCode)
	}

	// Add, scan, list, and delete /smb0/Games.
	rAdd := doBackendReq(t, b, http.MethodPost, "/api/v1/library/places", `{"path":"/smb0/Games"}`)
	defer rAdd.Body.Close()
	if rAdd.StatusCode != http.StatusCreated {
		t.Fatalf("POST /smb0/Games status = %d, want 201", rAdd.StatusCode)
	}
	var added hostclient.GamesPlaces
	if err := json.NewDecoder(rAdd.Body).Decode(&added); err != nil {
		t.Fatal(err)
	}
	if len(added.Places) != 2 || added.Places[1].Path != "/smb0/Games" {
		t.Fatalf("unexpected added places: %+v", added)
	}
	if r := doBackendReq(t, b, http.MethodPost, "/api/v1/library/places/scan", `{"path":"/smb0/Games"}`); r.StatusCode != http.StatusOK {
		t.Fatalf("POST scan status = %d, want 200", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodPost, "/api/v1/library/places/scan", `{"path":"/smb0/Missing"}`); r.StatusCode != http.StatusNotFound {
		t.Fatalf("POST scan missing status = %d, want 404", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodDelete, "/api/v1/library/places?path=/smb0/Games", ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /smb0/Games status = %d, want 204", r.StatusCode)
	}
	if r := doBackendReq(t, b, http.MethodDelete, "/api/v1/library/places?path=/smb0/Games", ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE missing status = %d, want 404", r.StatusCode)
	}
}

func TestLaunchSMBEntryPrestagesBeforeNetworkPause(t *testing.T) {
	ctx := context.Background()
	newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		zxSpec, _ := runtimeadmission.FindDE25StandardCore("fes.zx81")
		zxReq, zxFiles, _, _ := standardPackageFixture(t, loader, zxSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		for k, data := range zxFiles {
			f.r.f.files.files[k] = &fstest.MapFile{Data: data}
		}
		tapeBytes := []byte("maze-zx81-rom")
		tapePath := SMBMountPrefix + "/Games/zx81/maze.p"
		f.r.f.files.files[tapePath] = &fstest.MapFile{Data: tapeBytes}

		entries, states, err := ReadSMBGamesLibrary(ctx, f.r.f.store, []ProgramEntry{
			{ID: "zx81", Title: "ZX81", System: "zx81", Request: zxReq},
		}, []string{"/smb0/Games"})
		if err != nil || len(entries) != 2 || len(states) != 1 {
			t.Fatalf("ReadSMBGamesLibrary: entries=%d states=%d err=%v", len(entries), len(states), err)
		}
		gameReq := entries[1].Request
		preloaded, err := f.r.f.store.ReadDataFile(ctx, tapePath, int64(gameReq.Tape.InputLimit()))
		if err != nil {
			t.Fatalf("ReadDataFile prestage: %v", err)
		}
		// Simulate Ethernet pause making smb0 unreadable during Retain.
		delete(f.r.f.files.files, tapePath)
		if _, err := f.r.f.store.Retain(ctx, gameReq); err == nil {
			t.Fatal("expected plain Retain to fail once smb0 file is unreachable")
		}
		sel, err := f.r.f.store.RetainWithPreloaded(ctx, gameReq, map[string][]byte{tapePath: preloaded})
		if err != nil {
			t.Fatalf("RetainWithPreloaded: %v", err)
		}
		if got := sel.Tape(); string(got) != string(tapeBytes) {
			t.Fatalf("retained tape = %q, want %q", string(got), string(tapeBytes))
		}
	})
}

func TestPrestageSMBMediaATAUsesSizeOverlayAndDeferredOpen(t *testing.T) {
	ctx := context.Background()
	f := newProgramMenuFixtureContext(t, ctx, "")
	ataBytes := make([]byte, packagestore.MinAtaDiskBytes)
	ataBytes[512] = 0x77
	ataPath := SMBMountPrefix + "/Games/pc386/dos.img"
	f.r.f.files.files[ataPath] = &fstest.MapFile{Data: ataBytes}
	sum := sha256.Sum256(ataBytes)
	req := packagestore.Request{
		Disk: packagestore.TapeRequest{
			Path:   ataPath,
			Format: packagestore.AtaDiskFormat,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(ataBytes)),
		},
	}
	preloaded, preloadedSizes, mediaPaths, err := f.s.prestageSMBMedia(ctx, f.s.Status().Generation, req)
	if err != nil {
		t.Fatalf("prestageSMBMedia: %v", err)
	}
	if len(preloaded) != 0 {
		t.Fatalf("expected ATA image not loaded into RAM, got %d preloaded entries", len(preloaded))
	}
	if preloadedSizes[ataPath] != int64(len(ataBytes)) || mediaPaths[1] != ataPath {
		t.Fatalf("unexpected preloadedSizes=%v mediaPaths=%v", preloadedSizes, mediaPaths)
	}
	// Simulate Ethernet paused while opening the deferred base image handle.
	if err := f.s.RunWithStorage(ctx, func(rCtx context.Context) error {
		delete(f.r.f.files.files, ataPath)
		img, closer, openErr := f.r.f.store.OpenDeferredBaseImage(rCtx, req.Disk)
		if openErr != nil {
			return openErr
		}
		defer func() { _ = closer.Close() }()
		// Simulate Ethernet resumed for demand-paged ReadAt.
		f.r.f.files.files[ataPath] = &fstest.MapFile{Data: ataBytes}
		buf := make([]byte, 512)
		if n, readErr := img.ReadAt(buf, 512); readErr != nil || n != 512 || buf[0] != 0x77 {
			t.Fatalf("deferred ReadAt = (%d, 0x%x, %v)", n, buf[0], readErr)
		}
		return nil
	}); err != nil {
		t.Fatalf("RunWithStorage deferred ATA check: %v", err)
	}
}

func TestSMBATAScanFingerprintsDistinctByPath(t *testing.T) {
	ctx := context.Background()
	var entries []ProgramEntry
	newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		pcSpec, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
		pcReq, pcFiles, _, _ := standardPackageFixture(t, loader, pcSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		for k, data := range pcFiles {
			f.r.f.files.files[k] = &fstest.MapFile{Data: data}
		}
		// Two same-sized images with identical first 64 KiB but different tail data.
		imgA := make([]byte, packagestore.MinAtaDiskBytes)
		imgB := make([]byte, packagestore.MinAtaDiskBytes)
		imgA[len(imgA)-1] = 0x11
		imgB[len(imgB)-1] = 0x22
		f.r.f.files.files[SMBMountPrefix+"/Games/pc386/disk-a.img"] = &fstest.MapFile{Data: imgA}
		f.r.f.files.files[SMBMountPrefix+"/Games/pc386/disk-b.img"] = &fstest.MapFile{Data: imgB}

		initial := []ProgramEntry{
			{ID: "pc386", Title: "PC386", System: "pc386", Request: pcReq},
		}
		entries, _, err = ReadSMBGamesLibrary(ctx, f.r.f.store, initial, []string{"/smb0/Games"})
		if err != nil {
			t.Fatalf("ReadSMBGamesLibrary: %v", err)
		}
	})
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries (base + 2 disks), got %d: %+v", len(entries), entries)
	}
	if entries[1].ID == entries[2].ID {
		t.Fatalf("expected distinct IDs, both got %q", entries[1].ID)
	}
	if entries[1].Request.Disk.SHA256 == entries[2].Request.Disk.SHA256 {
		t.Fatalf("expected distinct scan fingerprints, both got %q", entries[1].Request.Disk.SHA256)
	}
}
