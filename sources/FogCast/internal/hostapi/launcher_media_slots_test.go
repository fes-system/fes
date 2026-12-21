package hostapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type pairedSlotMediaService struct {
	settingsFake
	calls []string
}

func (s *pairedSlotMediaService) TargetIDForName(name string) string {
	for _, target := range s.settings.Targets {
		if target.Name == name {
			return target.TargetID
		}
	}
	return ""
}

func (s *pairedSlotMediaService) ImportCoreMedia(_ context.Context, _ int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	n, _ := io.Copy(io.Discard, body)
	s.calls = append(s.calls, "import-media")
	return catalog.CoreMedia{MediaID: strings.Repeat("b", 64), Size: n}, false, nil
}

func (s *pairedSlotMediaService) ImportCdMedia(_ context.Context, _ int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	n, _ := io.Copy(io.Discard, body)
	s.calls = append(s.calls, "import-cd")
	return catalog.CoreMedia{MediaID: strings.Repeat("c", 64), Size: n}, true, nil
}

func (s *pairedSlotMediaService) CoreMedia(context.Context, string) (catalog.CoreMedia, error) {
	return catalog.CoreMedia{}, nil
}

func (s *pairedSlotMediaService) CreateCoreMediaEntry(context.Context, string, string, []catalog.SlotMedia) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}

func (s *pairedSlotMediaService) SelectCoreEntryMedia(context.Context, string, string, uint8, string, string, string) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}

func (s *pairedSlotMediaService) ImportHardDiskMedia(_ context.Context, _ int64, body io.Reader) (fogcast.HardDiskMedia, bool, error) {
	n, _ := io.Copy(io.Discard, body)
	s.calls = append(s.calls, "import-hdd")
	return fogcast.HardDiskMedia{CoreMedia: catalog.CoreMedia{MediaID: strings.Repeat("d", 64), Size: n}}, true, nil
}

func (s *pairedSlotMediaService) SetCoreEntryDiskGeometry(context.Context, string, string, string, *protocol.DiskGeometry) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}

func (s *pairedSlotMediaService) InsertLibraryDisk(_ context.Context, b protocol.LibraryMediaBinding) (protocol.Status, error) {
	s.calls = append(s.calls, "disk-insert")
	return s.status, nil
}

func (s *pairedSlotMediaService) SaveMedia(_ context.Context, _ protocol.MediaUnitBinding) (protocol.Status, error) {
	s.calls = append(s.calls, "disk-save")
	return s.status, nil
}

func (s *pairedSlotMediaService) EjectPcFloppy(_ context.Context, _ protocol.MediaUnitBinding) (protocol.Status, error) {
	s.calls = append(s.calls, "disk-eject")
	return s.status, nil
}

func (s *pairedSlotMediaService) InsertPcCd(_ context.Context, _ protocol.MediaUnitBinding, _, _ string) (protocol.Status, error) {
	s.calls = append(s.calls, "cd-insert")
	return s.status, nil
}

func (s *pairedSlotMediaService) EjectPcCd(_ context.Context, _ protocol.MediaUnitBinding) (protocol.Status, error) {
	s.calls = append(s.calls, "cd-eject")
	return s.status, nil
}

func TestPairedLauncherAdmitsPc386MediaImportsAndMutationsWithTargetBinding(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	noSave := false
	ata := protocol.AtaDiskInterface()
	floppy := protocol.PcFloppyInterface()
	cd := protocol.AtapiCdInterface()
	status := protocol.Status{
		State: protocol.StateActive,
		CorePackage: &protocol.CorePackageStatus{
			PackageID: pkg, Generation: 4,
			ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: ata.ID, Major: ata.Major, Minor: ata.Minor},
				{ID: floppy.ID, Major: floppy.Major, Minor: floppy.Minor},
				{ID: cd.ID, Major: cd.Major, Minor: cd.Minor},
			},
			MediaUnits: []protocol.MediaUnitStatus{
				{Unit: protocol.AtaDiskUnit, Interface: ata, MinBytes: uint32(protocol.AtaDiskMinBytes), MaxBytes: uint32(protocol.AtaDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady, Saveable: &noSave},
				{Unit: protocol.PcFloppyUnitA, Interface: floppy, MinBytes: uint32(protocol.PcFloppyMinBytes), MaxBytes: uint32(protocol.PcFloppyMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &noSave},
				{Unit: protocol.AtapiCdUnit, Interface: cd, MinBytes: uint32(protocol.AtapiCdMinBytes), MaxBytes: uint32(protocol.AtapiCdMaxBytes), ChunkBytes: uint32(protocol.AtapiCdSectorBytes), State: protocol.MediaUnitEmpty},
			},
		},
	}
	svc := &pairedSlotMediaService{
		settingsFake: settingsFake{
			fakeService: fakeService{
				status:        status,
				sessionTarget: "kit-a",
			},
			settings: fogcast.LibraryConfig{
				SelectedTarget: "kit-a",
				Targets: []fogcast.TargetConfig{
					{Name: "kit-a", Enabled: true, TargetID: launcherID},
					{Name: "kit-b", Enabled: true, TargetID: launcherIDB},
				},
			},
		},
	}
	api := hostapi.New(svc)
	launcher, err := hostapi.NewLauncherHandler(api, hostapi.LauncherConfig{
		Pairings: []hostapi.LauncherPairing{{Token: launcherToken, TargetID: launcherID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var session struct{ ID string }
	gw := serve(t, api, http.MethodGet, "/api/v1/session?target=kit-a")
	if err := json.Unmarshal(gw.Body.Bytes(), &session); err != nil || session.ID == "" {
		t.Fatalf("session: code=%d err=%v body=%s", gw.Code, err, gw.Body)
	}

	// Import 1.44 MB floppy, CD ISO, and minimum ATA hard disk through paired launcher.
	for _, tc := range []struct {
		name, path string
		size, want int
	}{
		{"floppy-144m", "/api/v1/core-media", 1474560, http.StatusOK},
		{"cd-valid", "/api/v1/core-media/cd", 4096, http.StatusCreated},
		{"cd-too-small", "/api/v1/core-media/cd", 2047, http.StatusBadRequest},
		{"hdd-valid", "/api/v1/core-media/hard-disk", int(protocol.AtaDiskMinBytes), http.StatusCreated},
		{"hdd-unaligned", "/api/v1/core-media/hard-disk", int(protocol.AtaDiskMinBytes) + 1, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := launcherRequest(http.MethodPost, "http://192.0.2.1:8789"+tc.path, strings.NewReader(strings.Repeat("x", tc.size)))
			r.Header.Set("Content-Type", "application/octet-stream")
			w := httptest.NewRecorder()
			launcher.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("%s status=%d want=%d body=%s", tc.name, w.Code, tc.want, w.Body)
			}
		})
	}

	// Paired disk/cd live mutations succeed for kit-a and fail closed for kit-b.
	postUnit := func(path, body string, unit uint8, target, targetID string) *httptest.ResponseRecorder {
		var r *http.Request
		if body == "" {
			r = launcherRequest(http.MethodPost, "http://192.0.2.1:8789"+path, http.NoBody)
		} else {
			r = launcherRequest(http.MethodPost, "http://192.0.2.1:8789"+path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set(protocol.HostSessionIDHeader, session.ID)
		protocol.MediaUnitBinding{PackageID: pkg, Generation: 4, Unit: unit, Target: target, TargetID: targetID}.SetHeaders(r.Header)
		w := httptest.NewRecorder()
		launcher.ServeHTTP(w, r)
		return w
	}

	floppyBody := `{"game_id":"pc-game","base_media_id":"` + strings.Repeat("b", 64) + `"}`
	cdBody := `{"game_id":"pc-game","media_id":"` + strings.Repeat("c", 64) + `"}`
	for _, tc := range []struct {
		path, body string
		unit       uint8
	}{
		{"/api/v1/session/disk/insert", floppyBody, protocol.PcFloppyUnitA},
		{"/api/v1/session/disk/eject", "", protocol.PcFloppyUnitA},
		{"/api/v1/session/cd/insert", cdBody, protocol.AtapiCdUnit},
		{"/api/v1/session/cd/eject", "", protocol.AtapiCdUnit},
	} {
		if w := postUnit(tc.path, tc.body, tc.unit, "kit-b", launcherIDB); w.Code != http.StatusForbidden {
			t.Fatalf("wrong target %s: status=%d body=%s", tc.path, w.Code, w.Body)
		}
		if w := postUnit(tc.path, tc.body, tc.unit, "kit-a", launcherID); w.Code != http.StatusOK {
			t.Fatalf("paired target %s: status=%d body=%s", tc.path, w.Code, w.Body)
		}
	}
	wantCalls := "import-media,import-cd,import-hdd,disk-insert,disk-eject,cd-insert,cd-eject"
	if got := strings.Join(svc.calls, ","); got != wantCalls {
		t.Fatalf("calls=%s want=%s", got, wantCalls)
	}
}
