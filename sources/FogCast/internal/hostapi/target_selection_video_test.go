package hostapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type targetSelectionAndVideoService struct {
	pairedPackageSelectionAPIService
	caps             protocol.TargetCapabilities
	packages         protocol.KitCorePackages
	selections       []protocol.KitCoreSelection
	uploadedCore     []byte
	uploadedParts    []fogcast.CoreVideoPartUpload
	selectedCoreID   string
	selectedPkgID    string
	deselectedCoreID string
	deselectedExpID  string
	removedPkgID     string
	prunedIDs        []string
	pruneCalled      bool
	removeErr        error
	readTarget       string
	selectTarget     string
}

func (s *targetSelectionAndVideoService) ImportCorePackageWithVideoParts(_ context.Context, archive []byte, parts []fogcast.CoreVideoPartUpload) (corepackage.Inspection, bool, error) {
	s.uploadedCore = bytes.Clone(archive)
	s.uploadedParts = append([]fogcast.CoreVideoPartUpload(nil), parts...)
	return corepackage.Inspection{
		PackageID:  strings.Repeat("a", 64),
		Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.coleco"}},
	}, true, nil
}

func (s *targetSelectionAndVideoService) TargetCapabilities(ctx context.Context) (protocol.TargetCapabilities, error) {
	s.readTarget = fogcast.SessionTargetFromContext(ctx)
	return s.caps, nil
}

func (s *targetSelectionAndVideoService) TargetCoreSelections(ctx context.Context) ([]protocol.KitCoreSelection, error) {
	s.readTarget = fogcast.SessionTargetFromContext(ctx)
	return s.selections, nil
}

func (s *targetSelectionAndVideoService) TargetCorePackages(ctx context.Context) (protocol.KitCorePackages, error) {
	s.readTarget = fogcast.SessionTargetFromContext(ctx)
	return s.packages, nil
}

func (s *targetSelectionAndVideoService) SelectTargetCorePackage(ctx context.Context, coreID, packageID string) (protocol.KitCoreSelection, error) {
	s.selectTarget = fogcast.SessionTargetFromContext(ctx)
	s.selectedCoreID = coreID
	s.selectedPkgID = packageID
	return protocol.KitCoreSelection{CoreID: coreID, PackageID: packageID}, nil
}

func (s *targetSelectionAndVideoService) DeselectTargetCorePackage(ctx context.Context, coreID, expectedPackageID string) (protocol.KitCoreDeselectResult, error) {
	s.selectTarget = fogcast.SessionTargetFromContext(ctx)
	s.deselectedCoreID = coreID
	s.deselectedExpID = expectedPackageID
	return protocol.KitCoreDeselectResult{CoreID: coreID, Removed: true}, nil
}

func (s *targetSelectionAndVideoService) RemoveTargetCorePackage(ctx context.Context, packageID string) error {
	s.selectTarget = fogcast.SessionTargetFromContext(ctx)
	s.removedPkgID = packageID
	return s.removeErr
}

func (s *targetSelectionAndVideoService) PruneTargetCorePackages(ctx context.Context) (protocol.KitCorePruneResult, error) {
	s.selectTarget = fogcast.SessionTargetFromContext(ctx)
	s.pruneCalled = true
	return protocol.KitCorePruneResult{RemovedPackageIDs: s.prunedIDs}, nil
}

func TestHostAPIVideoPartsImportAndPairedTargetSelection(t *testing.T) {
	pkgID := strings.Repeat("a", 64)
	svc := &targetSelectionAndVideoService{
		pairedPackageSelectionAPIService: pairedPackageSelectionAPIService{
			settings: fogcast.LibraryConfig{SelectedTarget: "kit-a", Targets: []fogcast.TargetConfig{
				{Name: "kit-a", Enabled: true, TargetID: launcherID},
				{Name: "kit-b", Enabled: true, TargetID: launcherIDB},
			}},
		},
		caps: protocol.TargetCapabilities{
			Platform:            "de25_nano",
			ProgrammingProfiles: []string{"de25-linux-menu-v1"},
			ABIs:                []protocol.RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0}},
		},
		packages: protocol.KitCorePackages{
			Packages:   []corepackage.Inspection{{PackageID: pkgID, Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.coleco"}}}},
			Selections: []protocol.KitCoreSelection{{CoreID: "fes.coleco", PackageID: pkgID}},
		},
		selections: []protocol.KitCoreSelection{{CoreID: "fes.coleco", PackageID: pkgID}},
	}

	handler, err := hostapi.NewLauncherHandler(hostapi.New(svc), hostapi.LauncherConfig{Pairings: []hostapi.LauncherPairing{
		{Token: launcherToken, TargetID: launcherID},
		{Token: launcherTokenB, TargetID: launcherIDB},
	}})
	if err != nil {
		t.Fatal(err)
	}

	var mpBody bytes.Buffer
	mw := multipart.NewWriter(&mpBody)
	cw, _ := mw.CreateFormFile("core", "core.fcore")
	_, _ = cw.Write([]byte("core-archive"))
	vw, _ := mw.CreateFormFile("video_part:direct", "direct.tar")
	_, _ = vw.Write([]byte("video-direct"))
	_ = mw.Close()

	req := launcherRequest(http.MethodPost, "http://192.0.2.1:8789/api/v1/core-packages/with-video-parts", &mpBody)
	req.ContentLength = int64(mpBody.Len())
	req.Header.Set("Authorization", "Bearer "+launcherTokenB)
	req.Header.Set("X-FogCast-Target-ID", launcherIDB)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || string(svc.uploadedCore) != "core-archive" || len(svc.uploadedParts) != 1 || svc.uploadedParts[0].Profile != "direct" {
		t.Fatalf("with-video-parts code=%d body=%s parts=%+v", rec.Code, rec.Body.String(), svc.uploadedParts)
	}

	capReq := launcherRequest(http.MethodGet, "http://192.0.2.1:8789/api/v1/target/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
	capReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
	capRec := httptest.NewRecorder()
	handler.ServeHTTP(capRec, capReq)
	var gotCaps protocol.TargetCapabilities
	if capRec.Code != http.StatusOK || json.Unmarshal(capRec.Body.Bytes(), &gotCaps) != nil || !reflect.DeepEqual(gotCaps, svc.caps) || svc.readTarget != "kit-b" {
		t.Fatalf("capabilities code=%d target=%q caps=%+v body=%s", capRec.Code, svc.readTarget, gotCaps, capRec.Body.String())
	}

	svc.readTarget = ""
	pkgsReq := launcherRequest(http.MethodGet, "http://192.0.2.1:8789/api/v1/target/core-packages", nil)
	pkgsReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
	pkgsReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
	pkgsRec := httptest.NewRecorder()
	handler.ServeHTTP(pkgsRec, pkgsReq)
	var gotPkgs protocol.KitCorePackages
	if pkgsRec.Code != http.StatusOK || json.Unmarshal(pkgsRec.Body.Bytes(), &gotPkgs) != nil || !reflect.DeepEqual(gotPkgs, svc.packages) || svc.readTarget != "kit-b" {
		t.Fatalf("target core-packages code=%d target=%q pkgs=%+v body=%s", pkgsRec.Code, svc.readTarget, gotPkgs, pkgsRec.Body.String())
	}

	selReq := launcherRequest(http.MethodPut, "http://192.0.2.1:8789/api/v1/target/core-selections/fes.coleco", strings.NewReader(`{"package_id":"`+pkgID+`"}`))
	selReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
	selReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
	selReq.Header.Set("Content-Type", "application/json")
	selRec := httptest.NewRecorder()
	handler.ServeHTTP(selRec, selReq)
	if selRec.Code != http.StatusOK || svc.selectTarget != "kit-b" || svc.selectedCoreID != "fes.coleco" || svc.selectedPkgID != pkgID {
		t.Fatalf("target selection code=%d target=%q core=%q pkg=%q body=%s", selRec.Code, svc.selectTarget, svc.selectedCoreID, svc.selectedPkgID, selRec.Body.String())
	}

	svc.selectTarget = ""
	deselReq := launcherRequest(http.MethodDelete, "http://192.0.2.1:8789/api/v1/target/core-selections/fes.coleco", strings.NewReader(`{"expected_package_id":"`+pkgID+`"}`))
	deselReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
	deselReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
	deselReq.Header.Set("Content-Type", "application/json")
	deselRec := httptest.NewRecorder()
	handler.ServeHTTP(deselRec, deselReq)
	if deselRec.Code != http.StatusOK || svc.selectTarget != "kit-b" || svc.deselectedCoreID != "fes.coleco" || svc.deselectedExpID != pkgID {
		t.Fatalf("target deselect code=%d target=%q core=%q exp=%q body=%s", deselRec.Code, svc.selectTarget, svc.deselectedCoreID, svc.deselectedExpID, deselRec.Body.String())
	}

	svc.selectTarget = ""
	delReq := launcherRequest(http.MethodDelete, "http://192.0.2.1:8789/api/v1/target/core-packages/"+pkgID, nil)
	delReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
	delReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent || svc.selectTarget != "kit-b" || svc.removedPkgID != pkgID {
		t.Fatalf("target delete package code=%d target=%q pkg=%q body=%s", delRec.Code, svc.selectTarget, svc.removedPkgID, delRec.Body.String())
	}

	for _, tc := range []struct {
		code       protocol.ErrorCode
		wantStatus int
		wantMsg    string
	}{
		{protocol.CodeCorePackageInUse, http.StatusConflict, "core package is currently in use"},
		{protocol.CodeCorePackageNotFound, http.StatusNotFound, "core package is not installed"},
		{protocol.CodeCorePackageSelected, http.StatusConflict, "core package is currently selected"},
		{protocol.CodeCoreSelectionConflict, http.StatusConflict, "core selection changed; refresh before selecting"},
		{protocol.CodeKitLeaseBusy, http.StatusConflict, "Another session is using this FES; release it from that session before retrying."},
		{protocol.CodeKitLeaseDenied, http.StatusForbidden, "kit lease is foreign; HID is fail-closed"},
	} {
		svc.removeErr = &protocol.APIError{Code: tc.code, Message: tc.wantMsg}
		errReq := launcherRequest(http.MethodDelete, "http://192.0.2.1:8789/api/v1/target/core-packages/"+pkgID, nil)
		errReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
		errReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
		errRec := httptest.NewRecorder()
		handler.ServeHTTP(errRec, errReq)
		body := errRec.Body.String()
		if errRec.Code != tc.wantStatus || !strings.Contains(body, string(tc.code)) || !strings.Contains(body, tc.wantMsg) || strings.Contains(body, "failed internally") {
			t.Fatalf("target delete %s: code=%d body=%s", tc.code, errRec.Code, body)
		}
	}
	svc.removeErr = nil

	svc.selectTarget = ""
	svc.prunedIDs = []string{pkgID}
	pruneReq := launcherRequest(http.MethodPost, "http://192.0.2.1:8789/api/v1/target/core-packages/prune", nil)
	pruneReq.Header.Set("Authorization", "Bearer "+launcherTokenB)
	pruneReq.Header.Set("X-FogCast-Target-ID", launcherIDB)
	pruneRec := httptest.NewRecorder()
	handler.ServeHTTP(pruneRec, pruneReq)
	var pruneResp protocol.KitCorePruneResult
	if pruneRec.Code != http.StatusOK || svc.selectTarget != "kit-b" || !svc.pruneCalled || json.Unmarshal(pruneRec.Body.Bytes(), &pruneResp) != nil || len(pruneResp.RemovedPackageIDs) != 1 || pruneResp.RemovedPackageIDs[0] != pkgID {
		t.Fatalf("target prune code=%d target=%q resp=%+v body=%s", pruneRec.Code, svc.selectTarget, pruneResp, pruneRec.Body.String())
	}
}
