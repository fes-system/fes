package hostapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type libraryScanFakeService struct {
	launcherService
	startStatus fogcast.LibraryScanStatus
	startErr    error
	curStatus   fogcast.LibraryScanStatus
	suggestions []fogcast.LibraryFolderSuggestion
	suggestErr  error
	gotSystem   protocol.System
}

func (s *libraryScanFakeService) StartLibraryScan(context.Context) (fogcast.LibraryScanStatus, error) {
	return s.startStatus, s.startErr
}

func (s *libraryScanFakeService) StartLibraryRootScan(_ context.Context, rootID string) (fogcast.LibraryScanStatus, error) {
	if rootID != "lib-spectrum" {
		return fogcast.LibraryScanStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "no such folder"}
	}
	return s.startStatus, s.startErr
}

func (s *libraryScanFakeService) LibraryScanStatus() fogcast.LibraryScanStatus {
	return s.curStatus
}

func (s *libraryScanFakeService) SuggestLibraryFolders(_ context.Context, sys protocol.System, _ []string) ([]fogcast.LibraryFolderSuggestion, error) {
	s.gotSystem = sys
	if s.suggestErr != nil {
		return nil, s.suggestErr
	}
	var out []fogcast.LibraryFolderSuggestion
	for _, item := range s.suggestions {
		if sys == "" || item.System == sys {
			out = append(out, item)
		}
	}
	return out, nil
}

func TestLibraryScanAndSuggestionsRoutes(t *testing.T) {
	service := &libraryScanFakeService{
		startStatus: fogcast.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []fogcast.LibraryScanRoot{{
				RootID: "lib-spectrum",
				System: "spectrum",
				State:  "scanning",
			}},
		},
		curStatus: fogcast.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Roots: []fogcast.LibraryScanRoot{{
				RootID:       "lib-spectrum",
				System:       "spectrum",
				State:        "done",
				Checked:      7,
				Games:        5,
				Added:        5,
				Unrecognised: 2,
			}},
		},
		suggestions: []fogcast.LibraryFolderSuggestion{{
			System:       "spectrum",
			Label:        "media/games/Spectrum",
			Path:         "/media/games/Spectrum",
			RelPath:      "games/Spectrum",
			GameCount:    5,
			AlreadyAdded: true,
		}},
	}
	handler := hostapi.New(service)

	start := serve(t, handler, http.MethodPost, "/api/v1/library/scan")
	if start.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/library/scan status = %d: %s", start.Code, start.Body.String())
	}

	for target, want := range map[string]int{
		"?root_id=lib-spectrum":        http.StatusAccepted,
		"?root_id=gone":                http.StatusBadRequest,
		"?root_id=":                    http.StatusBadRequest,
		"?root_id=a&root_id=b":         http.StatusBadRequest,
		"?root_id=lib-spectrum&all=no": http.StatusBadRequest,
	} {
		if one := serve(t, handler, http.MethodPost, "/api/v1/library/scan"+target); one.Code != want {
			t.Fatalf("POST scan%s status = %d, want %d: %s", target, one.Code, want, one.Body.String())
		}
	}

	poll := serve(t, handler, http.MethodGet, "/api/v1/library/scan")
	if poll.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/library/scan status = %d: %s", poll.Code, poll.Body.String())
	}
	var status fogcast.LibraryScanStatus
	if err := json.Unmarshal(poll.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Running || len(status.Roots) != 1 || status.Roots[0].Games != 5 || status.Roots[0].Unrecognised != 2 {
		t.Fatalf("unexpected poll scan status: %+v", status)
	}

	nonEmpty := serveBody(t, handler, http.MethodPost, "/api/v1/library/scan", `{"bad":1}`)
	if nonEmpty.Code != http.StatusBadRequest {
		t.Fatalf("non-empty body status = %d, want 400", nonEmpty.Code)
	}

	allSuggestions := serve(t, handler, http.MethodGet, "/api/v1/library/suggestions")
	if allSuggestions.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/library/suggestions status = %d: %s", allSuggestions.Code, allSuggestions.Body.String())
	}
	var sugResp struct {
		Suggestions []fogcast.LibraryFolderSuggestion `json:"suggestions"`
	}
	if err := json.Unmarshal(allSuggestions.Body.Bytes(), &sugResp); err != nil {
		t.Fatal(err)
	}
	if len(sugResp.Suggestions) != 1 || sugResp.Suggestions[0].System != "spectrum" || !sugResp.Suggestions[0].AlreadyAdded {
		t.Fatalf("unexpected suggestions response: %+v", sugResp)
	}

	for _, badURL := range []string{
		"/api/v1/library/suggestions?root=/etc",
		"/api/v1/library/suggestions?system=",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+badURL, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (%s)", badURL, rec.Code, rec.Body.String())
		}
	}

	service.suggestErr = &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request", Message: "invalid"}
	badSystem := serve(t, handler, http.MethodGet, "/api/v1/library/suggestions?system=unknown")
	if badSystem.Code != http.StatusBadRequest || service.gotSystem != "unknown" {
		t.Fatalf("unknown system status = %d, gotSystem=%q", badSystem.Code, service.gotSystem)
	}

	unsupported := hostapi.New(&fakeService{})
	if rec := serve(t, unsupported, http.MethodPost, "/api/v1/library/scan"); rec.Code != http.StatusNotImplemented {
		t.Fatalf("unsupported POST scan = %d, want 501", rec.Code)
	}

	pairedHandler, err := hostapi.NewLauncherHandler(handler, hostapi.LauncherConfig{
		Pairings: []hostapi.LauncherPairing{{Token: launcherToken, TargetID: launcherID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/library/scan"},
		{http.MethodGet, "/api/v1/library/scan"},
		{http.MethodGet, "/api/v1/library/suggestions"},
	} {
		req := httptest.NewRequest(tc.method, "https://kit.example"+tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+launcherToken)
		req.Header.Set("X-FogCast-Target-ID", launcherID)
		rec := httptest.NewRecorder()
		pairedHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("paired %s %s status = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}

var _ = catalog.Root{}

type folderPlanFakeService struct {
	launcherService
	gotRoot string
	err     error
}

func (s *folderPlanFakeService) PlanGamesFolder(_ context.Context, root string) (fogcast.GamesFolderPlan, error) {
	s.gotRoot = root
	if s.err != nil {
		return fogcast.GamesFolderPlan{}, s.err
	}
	return fogcast.GamesFolderPlan{Root: root, Unplaced: 3, Systems: []fogcast.GamesFolderPlanned{
		{System: protocol.SystemNES, Path: root + "/NES", RelPath: "NES", GameCount: 12},
	}}, nil
}

func (s *folderPlanFakeService) PlanFilesSeen(root string) (int, bool) {
	return 1698, root == "/media/usb0/games"
}

func TestGamesFolderPlanRoute(t *testing.T) {
	service := &folderPlanFakeService{}
	handler := hostapi.New(service)
	got := serve(t, handler, http.MethodGet, "/api/v1/library/folder-plan?root=%2Fmedia%2Fusb0%2Fgames")
	if got.Code != http.StatusOK || service.gotRoot != "/media/usb0/games" {
		t.Fatalf("plan = %d %s (root %q)", got.Code, got.Body.String(), service.gotRoot)
	}
	var plan fogcast.GamesFolderPlan
	if err := json.Unmarshal(got.Body.Bytes(), &plan); err != nil || plan.Unplaced != 3 || len(plan.Systems) != 1 || plan.Systems[0].GameCount != 12 {
		t.Fatalf("plan body = %s (%v)", got.Body.String(), err)
	}
	for _, path := range []string{"/api/v1/library/folder-plan", "/api/v1/library/folder-plan?root=", "/api/v1/library/folder-plan?root=/a&root=/b", "/api/v1/library/folder-plan?root=/a&system=nes"} {
		if rec := serve(t, handler, http.MethodGet, path); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
	progress := serve(t, handler, http.MethodGet, "/api/v1/library/folder-plan/progress?root=/media/usb0/games")
	if progress.Code != http.StatusOK || strings.TrimSpace(progress.Body.String()) != `{"files":1698,"running":true}` {
		t.Fatalf("progress = %d %s", progress.Code, progress.Body.String())
	}
	if rec := serve(t, handler, http.MethodGet, "/api/v1/library/folder-plan/progress"); rec.Code != http.StatusBadRequest {
		t.Fatalf("progress without a folder = %d", rec.Code)
	}
	service.err = &protocol.APIError{Code: protocol.CodeSourceUnavailable}
	if rec := serve(t, handler, http.MethodGet, "/api/v1/library/folder-plan?root=/gone"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing folder = %d", rec.Code)
	}
}
