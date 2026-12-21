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
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreLibraryAPIService struct {
	fakeService
	imports   int
	selection []string
}

func (s *coreLibraryAPIService) ImportCorePackage(context.Context, int64, io.Reader) (corepackage.Inspection, bool, error) {
	s.imports++
	return corepackage.Inspection{PackageID: strings.Repeat("a", 64)}, true, nil
}
func (s *coreLibraryAPIService) CorePackages(context.Context) ([]fogcast.InstalledCorePackage, error) {
	return []fogcast.InstalledCorePackage{}, nil
}
func (s *coreLibraryAPIService) CorePackage(context.Context, string) (corepackage.Inspection, error) {
	return corepackage.Inspection{}, nil
}
func (s *coreLibraryAPIService) CorePackageCompatibility(context.Context, string) (fogcast.CoreCompatibility, error) {
	return fogcast.CoreCompatibility{}, nil
}
func (s *coreLibraryAPIService) CoreEntries(context.Context) ([]catalog.CoreEntry, error) {
	return []catalog.CoreEntry{}, nil
}
func (s *coreLibraryAPIService) CoreEntry(context.Context, string) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}
func (s *coreLibraryAPIService) CreateCoreEntry(context.Context, string, string) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{}, nil
}
func (s *coreLibraryAPIService) SelectCoreEntry(_ context.Context, game, expected, id string) (catalog.CoreEntry, error) {
	s.selection = []string{game, expected, id}
	return catalog.CoreEntry{GameID: game, PackageID: id}, nil
}
func TestCorePackageImportAndSelectionAPI(t *testing.T) {
	s := &coreLibraryAPIService{}
	handler := hostapi.New(s)
	for _, tc := range []struct {
		method, path, body, content string
		want                        int
	}{
		{"POST", "/api/v1/core-packages", "archive", "text/plain", 400},
		{"POST", "/api/v1/core-packages", "archive", "application/octet-stream", 201},
		{"GET", "/api/v1/core-packages", "", "", 200},
		{"PUT", "/api/v1/library/core-entries/core-pong", `{"package_id":"` + strings.Repeat("b", 64) + `","expected_package_id":"` + strings.Repeat("a", 64) + `"}`, "application/json", 200},
		{"PUT", "/api/v1/library/core-entries/core-pong", `{"package_id":"bad","extra":true}`, "application/json", 400},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Host = "127.0.0.1"
		if tc.content != "" {
			req.Header.Set("Content-Type", tc.content)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.want {
			t.Fatalf("%s %s = %d %s", tc.method, tc.path, response.Code, response.Body.String())
		}
	}
	if s.imports != 1 || len(s.selection) != 3 || s.selection[1] != strings.Repeat("a", 64) {
		t.Fatalf("imports=%d selection=%v", s.imports, s.selection)
	}
}

type pairedPackageSelectionAPIService struct {
	coreLibraryAPIService
	settings fogcast.LibraryConfig
	target   string
}

func (s *pairedPackageSelectionAPIService) LibrarySettings() fogcast.LibraryConfig { return s.settings }
func (s *pairedPackageSelectionAPIService) SelectCoreEntry(ctx context.Context, game, expected, id string) (catalog.CoreEntry, error) {
	s.target = fogcast.SessionTargetFromContext(ctx)
	return catalog.CoreEntry{GameID: game, PackageID: id}, nil
}

func TestPairedLauncherPackageSelectionCarriesItsKitTarget(t *testing.T) {
	packageID := strings.Repeat("a", 64)
	service := &pairedPackageSelectionAPIService{
		settings: fogcast.LibraryConfig{SelectedTarget: "kit-a", Targets: []fogcast.TargetConfig{
			{Name: "kit-a", Enabled: true, TargetID: launcherID},
			{Name: "kit-b", Enabled: true, TargetID: launcherIDB},
		}},
	}
	handler, err := hostapi.NewLauncherHandler(hostapi.New(service), hostapi.LauncherConfig{Pairings: []hostapi.LauncherPairing{
		{Token: launcherToken, TargetID: launcherID},
		{Token: launcherTokenB, TargetID: launcherIDB},
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := launcherRequest(http.MethodPut, "http://192.0.2.1:8789/api/v1/library/core-entries/fpga-zx81",
		strings.NewReader(`{"package_id":"`+packageID+`","expected_package_id":"`+strings.Repeat("b", 64)+`"}`))
	request.Header.Set("Authorization", "Bearer "+launcherTokenB)
	request.Header.Set("X-FogCast-Target-ID", launcherIDB)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || service.target != "kit-b" {
		t.Fatalf("paired selection: status=%d target=%q body=%s", response.Code, service.target, response.Body.String())
	}
}

func TestCorePackageReadRoutesRejectBodies(t *testing.T) {
	s := &coreLibraryAPIService{}
	handler := hostapi.New(s)
	id := strings.Repeat("a", 64)
	for _, test := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/core-packages"},
		{http.MethodGet, "/api/v1/core-packages/" + id},
		{http.MethodPost, "/api/v1/core-packages/" + id + "/compatibility"},
		{http.MethodGet, "/api/v1/library/core-entries"},
		{http.MethodGet, "/api/v1/library/core-entries/core-pong"},
	} {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, strings.NewReader("unexpected"))
			request.Host = "127.0.0.1"
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"BAD_REQUEST"`) {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		})
	}
}

type unavailableCoreLibraryService struct{ coreLibraryAPIService }

func (s *unavailableCoreLibraryService) CorePackages(context.Context) ([]fogcast.InstalledCorePackage, error) {
	return nil, &protocol.APIError{Code: protocol.CodeCorePackageStoreUnavailable, Message: "core package storage is unavailable"}
}

// A kit host whose durable store is not open reports 503, as mister-agent does.
func TestCorePackageStoreUnavailableIsServiceUnavailable(t *testing.T) {
	handler := hostapi.New(&unavailableCoreLibraryService{})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/core-packages", nil)
	request.Host = "127.0.0.1"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"CORE_PACKAGE_STORE_UNAVAILABLE"`) || !strings.Contains(response.Body.String(), "core package storage is unavailable") {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

type coreDataAPIService struct {
	coreLibraryAPIService
	updates int
	update  protocol.CoreSettingsUpdate
}

func (s *coreDataAPIService) CoreSettings(context.Context, string) (fogcast.CoreDataResult, error) {
	return fogcast.CoreDataResult{}, nil
}
func (s *coreDataAPIService) CoreProgress(context.Context, string) (fogcast.CoreDataResult, error) {
	return fogcast.CoreDataResult{}, nil
}
func (s *coreDataAPIService) SetCoreSettings(_ context.Context, _ string, u protocol.CoreSettingsUpdate) (fogcast.CoreDataResult, error) {
	s.updates++
	s.update = u
	return fogcast.CoreDataResult{}, nil
}
func TestCoreDataAPIRequiresCompleteTypedCASAndEmptyReads(t *testing.T) {
	s := &coreDataAPIService{}
	handler := hostapi.New(s)
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "settings", "", 200}, {"GET", "progress", "", 200}, {"GET", "progress", "{}", 400},
		{"PUT", "settings", `{"expected_package_id":"` + strings.Repeat("a", 64) + `","expected_revision":"absent","paddle_speed":2}`, 200},
		{"PUT", "settings", `{"expected_package_id":"` + strings.Repeat("a", 64) + `","expected_revision":"absent"}`, 400},
		{"PUT", "settings", `{"expected_package_id":"` + strings.Repeat("a", 64) + `","expected_revision":"absent","paddle_speed":null}`, 400},
		{"PUT", "settings", `{"expected_package_id":"` + strings.Repeat("a", 64) + `","expected_revision":"absent","paddle_speed":3}`, 400},
		{"PUT", "settings", `{"expected_package_id":"` + strings.Repeat("a", 64) + `","expected_revision":"absent","paddle_speed":1,"data_root":"/tmp"}`, 400},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/library/core-entries/core-pong/"+tc.path, strings.NewReader(tc.body))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != tc.code {
			t.Fatalf("%s %s %s got %d %s", tc.method, tc.path, tc.body, out.Code, out.Body)
		}
	}
	if s.updates != 1 || s.update.PaddleSpeed != 2 {
		t.Fatalf("updates=%d update=%+v", s.updates, s.update)
	}
}

type coreFirmwareAPIService struct{ coreLibraryAPIService }

func (s *coreFirmwareAPIService) CreateCoreEntryWithFirmware(_ context.Context, _ string, _ string, media []catalog.SlotMedia, _ bool) (catalog.CoreEntry, error) {
	return catalog.CoreEntry{Title: "Frogger", Media: media, FirmwareRequired: true}, nil
}

type bundledFirmwareAPIService struct {
	coreFirmwareAPIService
	list protocol.BundledFirmwareList
}

func (s *bundledFirmwareAPIService) BundledFirmware(context.Context) (protocol.BundledFirmwareList, error) {
	return s.list, nil
}

func TestBundledFirmwareAPI(t *testing.T) {
	list := protocol.BundledFirmwareList{Firmware: []protocol.BundledFirmware{{
		ID: "emutos-192us", Name: "EmuTOS", CoreID: "fes.atari-st", ROMID: "atari-st-firmware",
		Size: 196608, MediaID: strings.Repeat("e", 64), Licence: "GPL-2.0-only",
	}}}
	handler := hostapi.New(&bundledFirmwareAPIService{list: list})
	get := httptest.NewRequest(http.MethodGet, "/api/v1/library/firmware/bundled", nil)
	get.Host = "127.0.0.1"
	got := httptest.NewRecorder()
	handler.ServeHTTP(got, get)
	var decoded protocol.BundledFirmwareList
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &decoded) != nil || len(decoded.Firmware) != 1 || decoded.Firmware[0] != list.Firmware[0] {
		t.Fatalf("get = %d %s", got.Code, got.Body.String())
	}
	without := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/library/firmware/bundled", nil)
	request.Host = "127.0.0.1"
	hostapi.New(&coreFirmwareAPIService{}).ServeHTTP(without, request)
	if without.Code != http.StatusNotImplemented {
		t.Fatalf("service without bundled firmware = %d %s", without.Code, without.Body.String())
	}
}

func TestHouseholdFirmwareEndpointsRemoved(t *testing.T) {
	handler := hostapi.New(&coreFirmwareAPIService{})
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		req := httptest.NewRequest(method, "/api/v1/library/firmware", nil)
		req.Host = "127.0.0.1"
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != http.StatusNotFound {
			t.Fatalf("%s household firmware = %d %s", method, out.Code, out.Body.String())
		}
	}
}

func TestCreateCoreEntryWithFirmwareRequirement(t *testing.T) {
	handler := hostapi.New(&coreFirmwareAPIService{})
	create := httptest.NewRequest(http.MethodPost, "/api/v1/library/core-entries", strings.NewReader(`{"title":"Frogger","package_id":"`+strings.Repeat("a", 64)+`","firmware_required":true}`))
	create.Host = "127.0.0.1"
	create.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, create)
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"firmware_required":true`) {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
}

type pcxtCoreDataService struct {
	fakeService
	update protocol.CoreSettingsUpdate
}

func (s *pcxtCoreDataService) CoreSettings(context.Context, string) (fogcast.CoreDataResult, error) {
	return fogcast.CoreDataResult{}, nil
}
func (s *pcxtCoreDataService) CoreProgress(context.Context, string) (fogcast.CoreDataResult, error) {
	return fogcast.CoreDataResult{}, nil
}
func (s *pcxtCoreDataService) SetCoreSettings(_ context.Context, _ string, u protocol.CoreSettingsUpdate) (fogcast.CoreDataResult, error) {
	s.update = u
	return fogcast.CoreDataResult{}, nil
}

func TestPutCoreEntryPcxtSettings(t *testing.T) {
	svc := &pcxtCoreDataService{}
	handler := hostapi.New(svc)
	pkgID := strings.Repeat("a", 64)
	body := `{"expected_package_id":"` + pkgID + `","expected_revision":"absent","pcxt_machine":{"video_card":2,"mono_tint":1}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/library/core-entries/beast-1984/settings", strings.NewReader(body))
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != http.StatusOK || svc.update.PcxtMachine == nil || svc.update.PcxtMachine.VideoCard != 2 || svc.update.PcxtMachine.MonoTint != 1 || svc.update.GameID != "beast-1984" {
		t.Fatalf("put pcxt settings = %d %s update=%+v", out.Code, out.Body.String(), svc.update)
	}
	badBody := `{"expected_package_id":"` + pkgID + `","expected_revision":"absent","paddle_speed":1,"pcxt_machine":{"video_card":2,"mono_tint":1}}`
	badReq := httptest.NewRequest(http.MethodPut, "/api/v1/library/core-entries/beast-1984/settings", strings.NewReader(badBody))
	badReq.Host = "127.0.0.1"
	badReq.Header.Set("Content-Type", "application/json")
	badOut := httptest.NewRecorder()
	handler.ServeHTTP(badOut, badReq)
	if badOut.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for mixed settings, got %d %s", badOut.Code, badOut.Body.String())
	}
}

type catalogFirmwareAPIService struct {
	coreFirmwareAPIService
	id   string
	body []byte
	err  error
}

func (s *catalogFirmwareAPIService) InstallCatalogFirmware(_ context.Context, id string, size int64, body io.Reader) error {
	if s.err != nil {
		return s.err
	}
	data, err := io.ReadAll(body)
	if err != nil || int64(len(data)) != size {
		return err
	}
	s.id, s.body = id, data
	return nil
}

func TestCatalogFirmwareInstallRoute(t *testing.T) {
	svc := &catalogFirmwareAPIService{}
	put := func(h http.Handler, contentType string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/library/firmware/catalog/emutos-192us", strings.NewReader(body))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", contentType)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}
	if got := put(hostapi.New(svc), "application/x-tar", "archive"); got.Code != http.StatusNoContent || svc.id != "emutos-192us" || string(svc.body) != "archive" {
		t.Fatalf("install = %d %s (%q)", got.Code, got.Body.String(), svc.id)
	}
	if got := put(hostapi.New(svc), "application/json", "archive"); got.Code != http.StatusBadRequest {
		t.Fatalf("wrong type = %d", got.Code)
	}
	if got := put(hostapi.New(&coreFirmwareAPIService{}), "application/x-tar", "archive"); got.Code != http.StatusNotImplemented {
		t.Fatalf("host without catalog firmware = %d", got.Code)
	}
	// A damaged archive is the sender's fault, and says so.
	bad := &catalogFirmwareAPIService{err: &protocol.APIError{Code: protocol.CodeInvalidArchive}}
	if got := put(hostapi.New(bad), "application/x-tar", "archive"); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), `"archive is invalid"`) {
		t.Fatalf("damaged archive = %d %s", got.Code, got.Body.String())
	}
}
