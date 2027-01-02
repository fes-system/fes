package tenfoot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func plus3SessionPackage(pkg string, tapeState, diskState string) *hostclient.SessionCorePackage {
	tape := protocol.SpectrumTapeInterface()
	disk := protocol.SpectrumDiskInterface()
	return &hostclient.SessionCorePackage{
		PackageID: pkg, Generation: 3, ABI: hostclient.SessionCoreABI{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []hostclient.SessionCoreInterface{
			{ID: tape.ID, Major: tape.Major, Minor: tape.Minor},
			{ID: disk.ID, Major: disk.Major, Minor: disk.Minor},
		},
		MediaUnits: []protocol.MediaUnitStatus{
			{Unit: protocol.SpectrumTapeUnit, Interface: tape, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: tapeState},
			{Unit: protocol.SpectrumDiskUnit, Interface: disk, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: diskState},
		},
	}
}

func pc386SessionPackage(pkg string) *hostclient.SessionCorePackage {
	ata := protocol.AtaDiskInterface()
	floppy := protocol.PcFloppyInterface()
	cd := protocol.AtapiCdInterface()
	noSave := false
	return &hostclient.SessionCorePackage{
		PackageID: pkg, Generation: 4, ABI: hostclient.SessionCoreABI{ID: "fes.computer", Major: 1, Minor: 1},
		ActiveInterfaces: []hostclient.SessionCoreInterface{
			{ID: ata.ID, Major: ata.Major, Minor: ata.Minor},
			{ID: floppy.ID, Major: floppy.Major, Minor: floppy.Minor},
			{ID: cd.ID, Major: cd.Major, Minor: cd.Minor},
		},
		MediaUnits: []protocol.MediaUnitStatus{
			{Unit: protocol.AtaDiskUnit, Interface: ata, MinBytes: uint32(protocol.AtaDiskMinBytes), MaxBytes: uint32(protocol.AtaDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady, Saveable: &noSave},
			{Unit: protocol.PcFloppyUnitA, Interface: floppy, MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &noSave},
			{Unit: protocol.PcFloppyUnitB, Interface: floppy, MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &noSave},
			{Unit: protocol.AtapiCdUnit, Interface: cd, MinBytes: uint32(protocol.AtapiCdMinBytes), MaxBytes: uint32(protocol.AtapiCdMaxBytes), ChunkBytes: uint32(protocol.AtapiCdSectorBytes), State: protocol.MediaUnitEmpty},
		},
	}
}

func TestSpectrumPlus3LivePickerShowsSlotsFiltersPerUnitAndPreservesOtherUnit(t *testing.T) {
	dir := t.TempDir()
	tapeFile := filepath.Join(dir, "loader.tzx")
	diskFile := filepath.Join(dir, "side1.dsk")
	if err := os.WriteFile(tapeFile, []byte("tape-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(diskFile, []byte("disk-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	pkg := strings.Repeat("a", 64)
	disk1ID := strings.Repeat("1", 64)
	disk2ID := strings.Repeat("2", 64)
	var mu sync.Mutex
	var lastUnit uint8
	var lastPath string
	failUnit1 := false

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/core-media":
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: hex.EncodeToString(sum[:]), Size: int64(len(body))})
		case "/api/v1/library/core-entries/plus3-game":
			json.NewEncoder(w).Encode(hostclient.CoreEntry{
				GameID: "plus3-game", CoreID: "fes.spectrum-plus3", PackageID: pkg,
				Media: []hostclient.SlotMedia{
					{Unit: 0, Role: protocol.CassetteRole, MediaID: strings.Repeat("9", 64), Name: "loader.tzx"},
					{Unit: 1, Role: protocol.DiskRole, MediaID: disk1ID, Name: "SIDE1.DSK",
						More: []hostclient.SetMedia{{MediaID: disk2ID, MediaName: "SIDE2.DSK"}}},
				},
			})
		case "/api/v1/session/live-media":
			var req protocol.LiveMediaRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			lastUnit = *req.Unit
			lastPath = r.URL.Path
			if failUnit1 && *req.Unit == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, `{"error":{"code":"MISTER_UNAVAILABLE","message":"disk reply lost"}}`)
				return
			}
			names := map[uint8]string{0: "loader.tzx"}
			if *req.Unit == 1 {
				names[1] = req.Name
			} else {
				names[0] = req.Name
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id": "s1", "state": "active", "target": "kit-a", "game_id": "plus3-game",
				"media_name": names[0], "media_names": names,
				"core_package": plus3SessionPackage(pkg, protocol.MediaUnitReady, protocol.MediaUnitReady),
			})
		case "/api/v1/session/live-media/clear":
			var req protocol.LiveMediaClearRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			lastUnit = *req.Unit
			lastPath = r.URL.Path
			json.NewEncoder(w).Encode(map[string]any{
				"id": "s1", "state": "active", "target": "kit-a", "game_id": "plus3-game",
				"media_name": "loader.tzx", "media_names": map[uint8]string{0: "loader.tzx"},
				"core_package": plus3SessionPackage(pkg, protocol.MediaUnitReady, protocol.MediaUnitEmpty),
			})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.ctx = context.Background()
	app.session = hostclient.SessionResult{
		ID: "s1", State: "active", Target: "kit-a", GameID: "plus3-game",
		MediaName: "loader.tzx", MediaNames: map[uint8]string{0: "loader.tzx", 1: "SIDE1.DSK"},
		CorePackage: plus3SessionPackage(pkg, protocol.MediaUnitReady, protocol.MediaUnitReady),
	}
	app.mu.Lock()
	app.openTapePickerLocked()
	if !app.tapePickerAtSlots || len(app.tapePickerRows) != 2 {
		t.Fatalf("expected 2-slot picker list, got atSlots=%v rows=%+v", app.tapePickerAtSlots, app.tapePickerRows)
	}
	if !strings.Contains(app.tapePickerRows[0].Name, "Cassette") || !strings.Contains(app.tapePickerRows[0].Name, "loader.tzx") {
		t.Fatalf("slot 0 label = %q", app.tapePickerRows[0].Name)
	}
	if !strings.Contains(app.tapePickerRows[1].Name, "Disk") || !strings.Contains(app.tapePickerRows[1].Name, "SIDE1.DSK") {
		t.Fatalf("slot 1 label = %q", app.tapePickerRows[1].Name)
	}
	// Enter unit 0 and verify only tape files appear.
	app.enterTapePickerSlotLocked(0)
	app.showTapePickerDirLocked(dir, "")
	for _, row := range app.tapePickerRows {
		if row.Kind == tapePickerKindFile && row.Name != "loader.tzx" {
			t.Fatalf("unit 0 listed non-tape file: %+v", row)
		}
	}
	// Back from roots returns to slot list.
	app.showTapePickerRootsLocked("")
	app.tapePickerBackLocked()
	if !app.tapePickerAtSlots {
		t.Fatalf("expected Back from roots to return to slot list")
	}
	// Enter unit 1 and verify only disk files appear, plus unit 1's set disks.
	app.enterTapePickerSlotLocked(1)
	app.showTapePickerDirLocked(dir, "")
	for _, row := range app.tapePickerRows {
		if row.Kind == tapePickerKindFile && row.Name != "side1.dsk" {
			t.Fatalf("unit 1 listed non-disk file: %+v", row)
		}
	}
	app.mu.Unlock()
	// Wait briefly for fetchSetDisks to complete on unit 1.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		st := app.tapePickerSlots[1]
		loaded := st != nil && len(st.Set) == 2
		app.mu.Unlock()
		if loaded {
			break
		}
		time.Sleep(time.Millisecond)
	}
	app.mu.Lock()
	if app.tapePickerSlots[1] == nil || len(app.tapePickerSlots[1].Set) != 2 {
		t.Fatalf("unit 1 set disks missing: %+v", app.tapePickerSlots[1])
	}
	// Uncertain error on unit 1 clears unit 1's cached name without clearing unit 0's.
	failUnit1 = true
	gen, prior := app.tapePickerGen, app.tapePickerSession
	app.mu.Unlock()
	app.finishTapeArm(gen, prior, 1, hostclient.SessionResult{}, true, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "disk reply lost"})
	app.mu.Lock()
	if app.session.MediaNameForUnit(0) != "loader.tzx" || app.session.MediaNameForUnit(1) != "" {
		t.Fatalf("uncertain unit 1 error corrupted unit 0: media=%q names=%+v", app.session.MediaName, app.session.MediaNames)
	}
	// Eject unit 1 sends explicit unit 1 and leaves unit 0 alone.
	app.startTapeEjectLocked()
	app.mu.Unlock()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		busy := app.tapePickerBusy
		app.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	gotUnit, gotPath := lastUnit, lastPath
	mu.Unlock()
	if gotUnit != 1 || gotPath != "/api/v1/session/live-media/clear" {
		t.Fatalf("eject unit 1 sent path=%q unit=%d", gotPath, gotUnit)
	}
	app.mu.Lock()
	if app.session.MediaNameForUnit(0) != "loader.tzx" {
		t.Fatalf("unit 0 lost after unit 1 eject: %+v", app.session)
	}
	// Reopen, return to slot list, Back closes picker.
	app.openTapePickerLocked()
	app.tapePickerBackLocked()
	if app.tapePickerOpen {
		t.Fatal("Back from slot list did not close picker")
	}
	app.mu.Unlock()
}

func TestPc386LivePickerUsesFloppyAndCdEndpoints(t *testing.T) {
	dir := t.TempDir()
	floppyA := filepath.Join(dir, "boot144.img")
	floppyB := filepath.Join(dir, "data120.ima")
	cdISO := filepath.Join(dir, "setup.iso")
	if err := os.WriteFile(floppyA, make([]byte, 1474560), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(floppyB, make([]byte, 1228800), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cdISO, make([]byte, protocol.AtapiCdMinBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	pkg := strings.Repeat("b", 64)
	var mu sync.Mutex
	var routes, names []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/storage/drives" {
			mu.Lock()
			routes = append(routes, r.URL.Path+":"+r.Header.Get(protocol.MediaUnitHeader))
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/core-media", "/api/v1/core-media/cd":
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: hex.EncodeToString(sum[:]), Size: int64(len(body))})
		case "/api/v1/session/disk/insert":
			var req struct {
				GameID string `json:"game_id"`
				BaseID string `json:"base_media_id"`
				Name   string `json:"media_name"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			names = append(names, req.Name)
			mu.Unlock()
			cp := pc386SessionPackage(pkg)
			cp.MediaUnits[1].State = protocol.MediaUnitReady
			cp.MediaUnits[1].Persistence = &protocol.MediaDataStatus{Mode: "persistent", GameID: req.GameID, BaseMediaID: req.BaseID, Revision: strings.Repeat("c", 64)}
			json.NewEncoder(w).Encode(map[string]any{"id": "pc-s1", "state": "active", "target": "kit-a", "game_id": "pc-game", "core_package": cp})
		case "/api/v1/session/disk/eject":
			cp := pc386SessionPackage(pkg)
			json.NewEncoder(w).Encode(map[string]any{"id": "pc-s1", "state": "active", "target": "kit-a", "game_id": "pc-game", "core_package": cp})
		case "/api/v1/session/cd/insert":
			cp := pc386SessionPackage(pkg)
			cp.MediaUnits[3].State = protocol.MediaUnitReady
			json.NewEncoder(w).Encode(map[string]any{"id": "pc-s1", "state": "active", "target": "kit-a", "game_id": "pc-game", "core_package": cp})
		case "/api/v1/session/cd/eject":
			cp := pc386SessionPackage(pkg)
			json.NewEncoder(w).Encode(map[string]any{"id": "pc-s1", "state": "active", "target": "kit-a", "game_id": "pc-game", "core_package": cp})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()

	prior := hostclient.SessionResult{
		ID: "pc-s1", State: "active", Target: "kit-a", GameID: "pc-game",
		CorePackage: pc386SessionPackage(pkg),
	}
	client := NewClient(server.URL, server.Client())
	// Check slot list excludes ATA HDD (unit 0).
	app := newTestApp(client, 1280, 720)
	app.session = prior
	app.mu.Lock()
	app.openTapePickerLocked()
	if !app.tapePickerAtSlots || len(app.tapePickerRows) != 3 {
		t.Fatalf("expected 3 pc386 live slots (A:, B:, CD-ROM), got %+v", app.tapePickerRows)
	}
	if app.tapePickerRows[0].Unit != 1 || app.tapePickerRows[1].Unit != 2 || app.tapePickerRows[2].Unit != 3 {
		t.Fatalf("unexpected pc386 slot order: %+v", app.tapePickerRows)
	}
	// Verify per-drive size admission in listTapePickerDir.
	rowsA, err := listTapePickerDir(prior.CorePackage, 1, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rowsA {
		if row.Kind == tapePickerKindFile && row.Name != "boot144.img" {
			t.Fatalf("drive A: listed wrong file %+v", row)
		}
	}
	rowsB, err := listTapePickerDir(prior.CorePackage, 2, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rowsB {
		if row.Kind == tapePickerKindFile && row.Name != "data120.ima" {
			t.Fatalf("drive B: listed wrong file %+v", row)
		}
	}
	app.mu.Unlock()

	if _, _, err := importAndArmUnit(context.Background(), client, prior, 1, floppyA, nil); err != nil {
		t.Fatalf("insert floppy A: %v", err)
	}
	if _, err := clearUnitMediaWithRetry(context.Background(), client, prior, 1); err != nil {
		t.Fatalf("eject floppy A: %v", err)
	}
	// Next disk of a floppy set takes the drive's own route.
	if _, err := putSetDisk(context.Background(), client, prior, 1, strings.Repeat("d", 64), "setup2.img"); err != nil {
		t.Fatalf("next floppy: %v", err)
	}
	// A zip goes in when one disk in it fits; two leave the choice open.
	image := string(make([]byte, 1474560))
	single := writeZip(t, "one.zip", map[string]string{"README.TXT": "", "setup.img": image})
	if _, _, err := importAndArmUnit(context.Background(), client, prior, 1, single, nil); err != nil {
		t.Fatalf("insert zipped floppy: %v", err)
	}
	double := writeZip(t, "two.zip", map[string]string{"setup1.img": image, "setup2.img": image})
	if _, dispatched, err := importAndArmUnit(context.Background(), client, prior, 1, double, nil); err == nil || dispatched || !strings.Contains(err.Error(), "holds 2 images") {
		t.Fatalf("zip of two floppies: dispatched=%v err=%v", dispatched, err)
	}
	if !listsSessionUnitFile(prior.CorePackage, 1, "one.zip", 100) || listsSessionUnitFile(prior.CorePackage, 3, "one.zip", 100) {
		t.Fatal("a zip is for the floppy drives, not the CD drive")
	}
	if _, _, err := importAndArmUnit(context.Background(), client, prior, 3, cdISO, nil); err != nil {
		t.Fatalf("insert CD: %v", err)
	}
	if _, err := clearUnitMediaWithRetry(context.Background(), client, prior, 3); err != nil {
		t.Fatalf("eject CD: %v", err)
	}
	if want := []string{"boot144.img", "setup2.img", "setup.img"}; !slices.Equal(names, want) {
		t.Fatalf("inserted disk names = %q, want %q", names, want)
	}
	want := []string{
		"/api/v1/core-media:", "/api/v1/session/disk/insert:1",
		"/api/v1/session/disk/eject:1", "/api/v1/session/disk/insert:1",
		"/api/v1/core-media:", "/api/v1/session/disk/insert:1",
		"/api/v1/core-media/cd:", "/api/v1/session/cd/insert:3",
		"/api/v1/session/cd/eject:3",
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(routes, ",") != strings.Join(want, ",") {
		t.Fatalf("routes=%v want=%v", routes, want)
	}
}

func TestCoreSetupPreservesMultipleSlotsForSpectrumPlus3AndPc386(t *testing.T) {
	t.Run("spectrum-plus3", func(t *testing.T) {
		pkg := strings.Repeat("c", 64)
		unit0, unit1 := uint8(0), uint8(1)
		var gotReq hostclient.CoreSetupRequest
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/core-media":
				body, _ := io.ReadAll(r.Body)
				sum := sha256.Sum256(body)
				json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: hex.EncodeToString(sum[:]), Size: int64(len(body))})
			case "/api/v1/core-catalog/entries":
				json.NewDecoder(r.Body).Decode(&gotReq)
				json.NewEncoder(w).Encode(hostclient.CoreSetupResult{
					SourceID: "lib", PublicationSourceID: "pub",
					Entry: hostclient.CoreEntry{GameID: "plus3-combo", CoreID: "fes.spectrum-plus3", PackageID: pkg, Media: gotReq.Media},
				})
			case "/api/v1/library/core-entries/plus3-combo/media-name":
				var req struct {
					Unit      uint8  `json:"unit"`
					MediaName string `json:"media_name"`
				}
				json.NewDecoder(r.Body).Decode(&req)
				json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "plus3-combo", CoreID: "fes.spectrum-plus3", PackageID: pkg, Media: gotReq.Media})
			case "/api/v1/games":
				io.WriteString(w, `{"games":[]}`)
			default:
				http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			}
		}))
		defer server.Close()

		dir := t.TempDir()
		tape := filepath.Join(dir, "loader.tzx")
		disk := filepath.Join(dir, "side1.dsk")
		os.WriteFile(tape, []byte("tape"), 0o600)
		os.WriteFile(disk, []byte("disk"), 0o600)

		ref := hostclient.CoreReference{LibrarySourceID: "lib", SourceID: "pub", CoreID: "fes.spectrum-plus3", PackageID: pkg}
		setup := hostclient.CoreSetup{
			CoreReference: ref,
			Capabilities: protocol.CoreMediaCapabilities{Media: []protocol.CoreMediaCapability{
				{Unit: &unit0, Role: protocol.CassetteRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".tzx"}},
				{Unit: &unit1, Role: protocol.DiskRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".dsk"}},
			}},
		}
		a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
		a.ctx = context.Background()
		a.coreLibrary = coreLibraryState{Open: true, Online: true, Ref: &ref, Setup: &setup, Title: "Plus3 Combo"}

		for _, pick := range []struct{ id, path string }{
			{"media:0:cassette", tape},
			{"media:1:disk", disk},
		} {
			a.mu.Lock()
			a.coreLibrary.PickID = pick.id
			a.importCoreLibraryFileLocked(pick.path)
			a.mu.Unlock()
			waitCoreLibrary(t, a)
		}
		a.mu.Lock()
		a.createCoreLibraryGameLocked()
		a.mu.Unlock()
		waitCoreLibrary(t, a)
		if len(gotReq.Media) != 2 || gotReq.Media[0].Unit != 0 || gotReq.Media[0].Role != protocol.CassetteRole ||
			gotReq.Media[1].Unit != 1 || gotReq.Media[1].Role != protocol.DiskRole {
			t.Fatalf("spectrum +3 submitted media slots = %+v, want unit 0 cassette and unit 1 disk", gotReq.Media)
		}
	})

	t.Run("pc386", func(t *testing.T) {
		pkg := strings.Repeat("a", 64)
		unit0, unit1, unit2, unit3 := uint8(0), uint8(1), uint8(2), uint8(3)
		var gotReq hostclient.CoreSetupRequest
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/core-media", "/api/v1/core-media/hard-disk", "/api/v1/core-media/cd":
				body, _ := io.ReadAll(r.Body)
				sum := sha256.Sum256(body)
				json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: hex.EncodeToString(sum[:]), Size: int64(len(body))})
			case "/api/v1/core-catalog/entries":
				json.NewDecoder(r.Body).Decode(&gotReq)
				json.NewEncoder(w).Encode(hostclient.CoreSetupResult{
					SourceID: "lib", PublicationSourceID: "pub",
					Entry: hostclient.CoreEntry{GameID: "pc-combo", CoreID: "fes.pc386", PackageID: pkg, Media: gotReq.Media},
				})
			case "/api/v1/games":
				io.WriteString(w, `{"games":[]}`)
			default:
				http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			}
		}))
		defer server.Close()

		dir := t.TempDir()
		hdd := filepath.Join(dir, "disk.img")
		flA := filepath.Join(dir, "boot.img")
		flB := filepath.Join(dir, "extra.ima")
		cd := filepath.Join(dir, "disc.iso")
		os.WriteFile(hdd, make([]byte, protocol.AtaDiskMinBytes), 0o600)
		os.WriteFile(flA, make([]byte, 1474560), 0o600)
		os.WriteFile(flB, make([]byte, 1228800), 0o600)
		os.WriteFile(cd, make([]byte, protocol.AtapiCdMinBytes), 0o600)

		ref := hostclient.CoreReference{LibrarySourceID: "lib", SourceID: "pub", CoreID: "fes.pc386", PackageID: pkg}
		setup := hostclient.CoreSetup{
			CoreReference: ref,
			Capabilities: protocol.CoreMediaCapabilities{Media: []protocol.CoreMediaCapability{
				{Unit: &unit0, Role: protocol.HardDiskRole, MinBytes: protocol.AtaDiskMinBytes, MaxBytes: protocol.AtaDiskMaxBytes, Extensions: []string{".img"}},
				{Unit: &unit1, Role: protocol.FloppyRole, MinBytes: protocol.PcFloppyMinBytes, MaxBytes: protocol.PcFloppyMaxBytes, Extensions: []string{".img", ".ima"}},
				{Unit: &unit2, Role: protocol.FloppyRole, MinBytes: protocol.PcFloppyMinBytes, MaxBytes: protocol.PcFloppyMaxBytes, Extensions: []string{".img", ".ima"}},
				{Unit: &unit3, Role: protocol.CDRole, MinBytes: protocol.AtapiCdMinBytes, MaxBytes: protocol.AtapiCdMaxBytes, Extensions: []string{".iso"}},
			}},
		}
		a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
		a.ctx = context.Background()
		a.coreLibrary = coreLibraryState{Open: true, Online: true, Ref: &ref, Setup: &setup, Title: "PC Combo"}

		// All four slots must appear with distinct PickIDs.
		rows := a.coreLibraryRowsLocked()
		kinds := map[string]bool{}
		for _, r := range rows {
			kinds[r.Kind] = true
		}
		for _, want := range []string{"media:0:hard-disk", "media:1:floppy", "media:2:floppy", "media:3:cd"} {
			if !kinds[want] {
				t.Fatalf("core setup missing slot %q in %+v", want, rows)
			}
		}
		for _, pick := range []struct {
			id, path string
		}{
			{"media:0:hard-disk", hdd},
			{"media:1:floppy", flA},
			{"media:2:floppy", flB},
			{"media:3:cd", cd},
		} {
			a.mu.Lock()
			a.coreLibrary.PickID = pick.id
			a.importCoreLibraryFileLocked(pick.path)
			a.mu.Unlock()
			waitCoreLibrary(t, a)
		}
		a.mu.Lock()
		a.createCoreLibraryGameLocked()
		a.mu.Unlock()
		waitCoreLibrary(t, a)
		if len(gotReq.Media) != 4 || gotReq.Media[0].Unit != 0 || gotReq.Media[1].Unit != 1 || gotReq.Media[2].Unit != 2 || gotReq.Media[3].Unit != 3 {
			t.Fatalf("submitted media slots = %+v, want units 0,1,2,3", gotReq.Media)
		}
	})
}

func TestSystemMediaPerSlotClearAndAddDiskTargetsExplicitUnit(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	tapeID := strings.Repeat("1", 64)
	diskID := strings.Repeat("2", 64)
	unit0, unit1 := uint8(0), uint8(1)
	entry := hostclient.CoreEntry{
		GameID: "plus3-multi", CoreID: "fes.spectrum-plus3", PackageID: pkg,
		Media: []hostclient.SlotMedia{
			{Unit: 0, Role: protocol.CassetteRole, MediaID: tapeID, Name: "GAME.TZX"},
			{Unit: 1, Role: protocol.DiskRole, MediaID: diskID, Name: "DISC1.DSK"},
		},
	}
	var gotClearUnit uint8
	var gotSetUnit uint8
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/library/core-entries/plus3-multi":
			json.NewEncoder(w).Encode(entry)
		case "/api/v1/core-packages":
			io.WriteString(w, `{"packages":[]}`)
		case "/api/v1/library/core-entries":
			io.WriteString(w, `{"entries":[]}`)
		case "/api/v1/core-packages/" + pkg:
			json.NewEncoder(w).Encode(map[string]any{"package_id": pkg, "descriptor": map[string]any{"core": map[string]any{"id": "fes.spectrum-plus3"}, "abi": map[string]any{"id": "fes.computer", "major": 1}}})
		case "/api/v1/core-packages/" + pkg + "/media-capabilities":
			json.NewEncoder(w).Encode(protocol.CoreMediaCapabilities{PackageID: pkg, Media: []protocol.CoreMediaCapability{
				{Unit: &unit0, Role: protocol.CassetteRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".tzx"}},
				{Unit: &unit1, Role: protocol.DiskRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".dsk"}},
			}})
		case "/api/v1/library/core-entries/plus3-multi/media":
			var req struct {
				Unit uint8 `json:"unit"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			gotClearUnit = req.Unit
			json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "plus3-multi", CoreID: "fes.spectrum-plus3", PackageID: pkg, Media: []hostclient.SlotMedia{entry.Media[0]}})
		case "/api/v1/core-media":
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: hex.EncodeToString(sum[:]), Size: int64(len(body))})
		case "/api/v1/library/core-entries/plus3-multi/media-set":
			var req struct {
				Unit uint8                 `json:"unit"`
				More []hostclient.SetMedia `json:"more_media"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			gotSetUnit = req.Unit
			updated := entry
			updated.Media = append([]hostclient.SlotMedia(nil), entry.Media...)
			updated.Media[1].More = req.More
			json.NewEncoder(w).Encode(updated)
		case "/api/v1/games":
			io.WriteString(w, `{"games":[]}`)
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()

	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.mu.Lock()
	a.openSystemMediaLocked(rooms.Action{GameID: "plus3-multi", CoreID: "fes.spectrum-plus3", PackageID: pkg, HasMediaUnit: true, MediaUnit: 1, ExpectedMediaID: diskID})
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	rows := a.systemMediaRowsLocked()
	hasClear0, hasClear1 := false, false
	for _, r := range rows {
		if r.Kind == "clear-media:0" {
			hasClear0 = true
		}
		if r.Kind == "clear-media:1" {
			hasClear1 = true
		}
	}
	if !hasClear0 || !hasClear1 {
		t.Fatalf("expected per-slot clear rows, got %+v", rows)
	}
	a.handleSystemMediaLocked(FirmwarePickerRow{Kind: "clear-media:1", Selectable: true})
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	if gotClearUnit != 1 {
		t.Fatalf("clear unit = %d, want 1", gotClearUnit)
	}

	disc2 := filepath.Join(t.TempDir(), "DISC2.DSK")
	os.WriteFile(disc2, []byte("second-disk"), 0o600)
	a.mu.Lock()
	a.openAddDiskLocked(rooms.Action{GameID: "plus3-multi", CoreID: "fes.spectrum-plus3", PackageID: pkg, HasMediaUnit: true, MediaUnit: 1, ExpectedMediaID: diskID})
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	a.coreLibrary.PickID = "media:1:disk"
	a.importSystemMediaLocked(disc2)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	if gotSetUnit != 1 {
		t.Fatalf("add disk set unit = %d, want 1", gotSetUnit)
	}
}
