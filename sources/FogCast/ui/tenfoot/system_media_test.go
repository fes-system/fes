package tenfoot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestSystemMediaImportSavesNextStartWithCapturedSelection(t *testing.T) {
	for _, tc := range []struct {
		name, core, role, format, ext string
		size                          int64
		oldHost                       bool
	}{
		{"c64 disk", "fes.c64", "disk", "", ".d64", 174848, false},
		{"Apple II disk", "fes.apple2", "disk", "", ".do", 143360, false},
		{"Atari ST disk", "fes.atari-st", "disk", "", ".st", 737280, false},
		{"PC/XT disk", "fes.pcxt-dos", "disk", "", ".img", 368640, false},
		{"Spectrum tape", "fes.spectrum128", "cassette", "", ".tap", 16, false},
		{"ZX81 tape", "fes.zx81", "cassette", "zx81-p", ".p", 16, false},
		{"ZX80 tape", "fes.zx80", "cassette", "zx80-o", ".o", 16, false},
		{"ZX81 tape on old host", "fes.zx81", "cassette", "zx81-p", ".p", 16, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkg, prior, next := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
			var selected map[string]any
			var named map[string]any
			nameRequests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/core-media":
					if r.ContentLength != tc.size {
						t.Errorf("import size %d", r.ContentLength)
					}
					io.Copy(io.Discard, r.Body)
					json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: next, Size: tc.size})
				case "/api/v1/library/core-entries/my-machine/media":
					json.NewDecoder(r.Body).Decode(&selected)
					json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "my-machine", CoreID: tc.core, PackageID: pkg, Media: []hostclient.SlotMedia{{Unit: 0, Role: tc.role, MediaID: next}}})
				case "/api/v1/library/core-entries/my-machine/media-name":
					nameRequests++
					json.NewDecoder(r.Body).Decode(&named)
					if tc.oldHost {
						http.NotFound(w, r)
						return
					}
					id, _ := named["media_id"].(string)
					name, _ := named["media_name"].(string)
					json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "my-machine", PackageID: pkg, Media: []hostclient.SlotMedia{{Unit: 0, Role: tc.role, MediaID: id, Name: name}}})
				case "/api/v1/games":
					io.WriteString(w, `{"games":[]}`)
				default:
					t.Errorf("unexpected lifecycle or API request: %s %s", r.Method, r.URL)
					http.Error(w, "unexpected", 500)
				}
			}))
			defer server.Close()
			a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			a.ctx = context.Background()
			a.coreLibrary = coreLibraryState{Open: true, Online: true, HardwareMode: "system-media", HardwareGameID: "my-machine", HardwarePackageID: pkg, ExpectedMediaID: prior, PickID: "media:" + tc.role,
				Setup: &hostclient.CoreSetup{Capabilities: protocol.CoreMediaCapabilities{Media: []protocol.CoreMediaCapability{{Role: tc.role, Format: tc.format, MinBytes: tc.size, MaxBytes: tc.size, Extensions: []string{tc.ext}}}}}}
			path := filepath.Join(t.TempDir(), "game"+strings.ToUpper(tc.ext))
			if err := os.WriteFile(path, make([]byte, tc.size), 0600); err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			a.importCoreLibraryFileLocked(path)
			a.mu.Unlock()
			waitCoreLibrary(t, a)
			a.mu.Lock()
			defer a.mu.Unlock()
			if selected["expected_package_id"] != pkg || selected["expected_media_id"] != prior || selected["media_id"] != next || selected["media_role"] != tc.role {
				t.Fatalf("selection identity: %+v", selected)
			}
			// Every disk and tape keeps its file name: a disk set's Next disk
			// needs it to put the disk back.
			if nameRequests != 1 || named["expected_package_id"] != pkg || named["media_id"] != next || named["media_name"] != "game"+strings.ToUpper(tc.ext) {
				t.Fatalf("name selection: requests=%d body=%+v", nameRequests, named)
			}
			if a.coreLibrary.ExpectedMediaID != next || a.coreLibrary.PickID != "" {
				t.Fatalf("save did not finish: %+v", a.coreLibrary)
			}
		})
	}
}

func TestSystemMediaRefusesStaleEntryBeforeOfferingImports(t *testing.T) {
	pkg, prior := strings.Repeat("a", 64), strings.Repeat("b", 64)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/core-entries/my-machine" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "my-machine", CoreID: "fes.c64", PackageID: pkg, Media: []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("c", 64)}}})
	}))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	a.mu.Lock()
	a.openSystemMediaLocked(rooms.Action{GameID: "my-machine", CoreID: "fes.c64", PackageID: pkg, ExpectedMediaID: prior})
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if requests != 1 || a.coreLibrary.Setup != nil || !strings.Contains(a.coreLibrary.Status, "changed") {
		t.Fatalf("stale setup offered: requests=%d state=%+v", requests, a.coreLibrary)
	}
}

func TestSetupMediaRowsIncludeDeclaredCassetteAndDisk(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	a.coreLibrary = coreLibraryState{Open: true, InstalledSetup: true, Ref: &hostclient.CoreReference{}, Setup: &hostclient.CoreSetup{Capabilities: protocol.CoreMediaCapabilities{Media: []protocol.CoreMediaCapability{
		{Role: "cassette", Extensions: []string{".tap", ".z80"}},
		{Role: "disk", Extensions: []string{".dsk"}},
	}}}}
	seen := map[string]bool{}
	for _, row := range a.coreLibraryRowsLocked() {
		seen[row.Kind] = true
	}
	if !seen["media:0:cassette"] || !seen["media:0:disk"] {
		t.Fatalf("missing media choices: %+v", a.coreLibraryRowsLocked())
	}
	if admitSetupMedia(protocol.CoreMediaCapability{MinBytes: 1, MaxBytes: 32, Extensions: []string{".d64"}}, "tape.tap", 16) {
		t.Fatal("wrong media format offered")
	}
	drive := protocol.PcFloppyUnitA
	amiga := protocol.CoreMediaCapability{Role: protocol.FloppyRole, Unit: &drive, MinBytes: protocol.AdfBytes, MaxBytes: protocol.TrackImageBytes,
		Extensions: protocol.PcFloppyExtensions(protocol.AmigaDisks)}
	if !admitSetupMedia(amiga, "Game.ipf", 700000) || !admitSetupMedia(amiga, "Game.adf", protocol.AdfBytes) || admitSetupMedia(amiga, "Game.adf", 700000) {
		t.Fatal("an Amiga drive's files")
	}
	if text := setupMediaText(amiga); text != "floppy DF0: · .adf / .ipf: an IPF file, or an ADF of 901120 bytes" {
		t.Fatal(text)
	}
}

func TestSystemMediaClearAndImportUseDestinationUnit(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	tapeID := strings.Repeat("1", 64)
	diskID := strings.Repeat("2", 64)
	disk2ID := strings.Repeat("3", 64)
	unit0, unit1 := uint8(0), uint8(1)
	type selReq struct {
		Unit              uint8  `json:"unit"`
		ExpectedPackageID string `json:"expected_package_id"`
		ExpectedMediaID   string `json:"expected_media_id"`
		MediaRole         string `json:"media_role"`
		MediaID           string `json:"media_id"`
	}

	t.Run("clear disk-only spectrum setup clears unit 1", func(t *testing.T) {
		var got selReq
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/library/core-entries/spec-disk":
				if r.Method == http.MethodGet {
					json.NewEncoder(w).Encode(hostclient.CoreEntry{
						GameID: "spec-disk", CoreID: "fes.spectrum-plus3", PackageID: pkg,
						Media: []hostclient.SlotMedia{{Unit: 1, Role: protocol.DiskRole, MediaID: diskID}},
					})
					return
				}
			case "/api/v1/core-packages":
				io.WriteString(w, `{"packages":[]}`)
			case "/api/v1/library/core-entries":
				io.WriteString(w, `{"entries":[]}`)
			case "/api/v1/core-packages/" + pkg:
				json.NewEncoder(w).Encode(map[string]any{"package_id": pkg, "descriptor": map[string]any{"core": map[string]any{"id": "fes.spectrum-plus3"}, "abi": map[string]any{"id": "fes.computer", "major": 1}}})
			case "/api/v1/core-packages/" + pkg + "/media-capabilities":
				json.NewEncoder(w).Encode(protocol.CoreMediaCapabilities{PackageID: pkg, Media: []protocol.CoreMediaCapability{
					{Unit: &unit0, Role: protocol.CassetteRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".tap"}},
					{Unit: &unit1, Role: protocol.DiskRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".dsk"}},
				}})
			case "/api/v1/library/core-entries/spec-disk/media":
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
				}
				json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "spec-disk", CoreID: "fes.spectrum-plus3", PackageID: pkg})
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
		a.openSystemMediaLocked(rooms.Action{GameID: "spec-disk", CoreID: "fes.spectrum-plus3", PackageID: pkg, ExpectedMediaID: diskID})
		a.mu.Unlock()
		waitCoreLibrary(t, a)
		a.mu.Lock()
		a.handleSystemMediaLocked(FirmwarePickerRow{Kind: "clear-media", Selectable: true})
		a.mu.Unlock()
		waitCoreLibrary(t, a)
		if got.Unit != 1 || got.ExpectedMediaID != diskID || got.MediaID != "" || got.MediaRole != "" {
			t.Fatalf("clear request = %+v, want unit=1 expected=%s cleared", got, diskID)
		}
	})

	t.Run("import disk on unit 1 when tape occupies unit 0 uses empty expected digest", func(t *testing.T) {
		var gotSel selReq
		var gotNameUnit uint8
		var gotSetUnit uint8
		imports := 0
		entry := hostclient.CoreEntry{
			GameID: "spec-combo", CoreID: "fes.spectrum-plus3", PackageID: pkg,
			Media: []hostclient.SlotMedia{{Unit: 0, Role: protocol.CassetteRole, MediaID: tapeID}},
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/library/core-entries/spec-combo":
				json.NewEncoder(w).Encode(entry)
			case "/api/v1/core-packages":
				io.WriteString(w, `{"packages":[]}`)
			case "/api/v1/library/core-entries":
				io.WriteString(w, `{"entries":[]}`)
			case "/api/v1/core-packages/" + pkg:
				json.NewEncoder(w).Encode(map[string]any{"package_id": pkg, "descriptor": map[string]any{"core": map[string]any{"id": "fes.spectrum-plus3"}, "abi": map[string]any{"id": "fes.computer", "major": 1}}})
			case "/api/v1/core-packages/" + pkg + "/media-capabilities":
				json.NewEncoder(w).Encode(protocol.CoreMediaCapabilities{PackageID: pkg, Media: []protocol.CoreMediaCapability{
					{Unit: &unit0, Role: protocol.CassetteRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".tap"}},
					{Unit: &unit1, Role: protocol.DiskRole, MinBytes: 1, MaxBytes: 1024, Extensions: []string{".dsk"}},
				}})
			case "/api/v1/core-media":
				io.Copy(io.Discard, r.Body)
				id := diskID
				if imports > 0 {
					id = disk2ID
				}
				imports++
				json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: id, Size: 16})
			case "/api/v1/library/core-entries/spec-combo/media":
				if err := json.NewDecoder(r.Body).Decode(&gotSel); err != nil {
					t.Error(err)
				}
				entry.Media = append(entry.Media, hostclient.SlotMedia{Unit: gotSel.Unit, Role: gotSel.MediaRole, MediaID: gotSel.MediaID})
				json.NewEncoder(w).Encode(entry)
			case "/api/v1/library/core-entries/spec-combo/media-name":
				var body struct {
					Unit      uint8  `json:"unit"`
					MediaName string `json:"media_name"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				gotNameUnit = body.Unit
				for i := range entry.Media {
					if entry.Media[i].Unit == body.Unit {
						entry.Media[i].Name = body.MediaName
					}
				}
				json.NewEncoder(w).Encode(entry)
			case "/api/v1/library/core-entries/spec-combo/media-set":
				var body struct {
					Unit uint8                 `json:"unit"`
					More []hostclient.SetMedia `json:"more_media"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				gotSetUnit = body.Unit
				for i := range entry.Media {
					if entry.Media[i].Unit == body.Unit {
						entry.Media[i].More = body.More
					}
				}
				json.NewEncoder(w).Encode(entry)
			case "/api/v1/games":
				io.WriteString(w, `{"games":[]}`)
			default:
				http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			}
		}))
		defer server.Close()
		dir := t.TempDir()
		p1 := filepath.Join(dir, "Game (Disk 1 of 2).dsk")
		p2 := filepath.Join(dir, "Game (Disk 2 of 2).dsk")
		if err := os.WriteFile(p1, make([]byte, 16), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p2, make([]byte, 16), 0o600); err != nil {
			t.Fatal(err)
		}
		a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
		a.ctx = context.Background()
		a.mu.Lock()
		a.openSystemMediaLocked(rooms.Action{GameID: "spec-combo", CoreID: "fes.spectrum-plus3", PackageID: pkg, ExpectedMediaID: tapeID})
		a.mu.Unlock()
		waitCoreLibrary(t, a)
		a.mu.Lock()
		a.coreLibrary.PickID = "media:disk"
		a.coreLibrary.Files = []FirmwarePickerRow{
			{Name: filepath.Base(p1), Path: p1, Kind: firmwarePickerKindFile, Selectable: true},
			{Name: filepath.Base(p2), Path: p2, Kind: firmwarePickerKindFile, Selectable: true},
		}
		a.importSystemMediaLocked(p1)
		a.mu.Unlock()
		waitCoreLibrary(t, a)
		if gotSel.Unit != 1 || gotSel.ExpectedMediaID != "" || gotSel.MediaID != diskID || gotSel.MediaRole != protocol.DiskRole {
			t.Fatalf("disk set select = %+v, want unit=1 expected=\"\" media=%s", gotSel, diskID)
		}
		if gotNameUnit != 1 || gotSetUnit != 1 {
			t.Fatalf("disk set name/set units = %d/%d, want 1/1", gotNameUnit, gotSetUnit)
		}
	})
}
