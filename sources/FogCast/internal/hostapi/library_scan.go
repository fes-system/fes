package hostapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type libraryScanService interface {
	StartLibraryScan(context.Context) (fogcast.LibraryScanStatus, error)
	StartLibraryRootScan(context.Context, string) (fogcast.LibraryScanStatus, error)
	LibraryScanStatus() fogcast.LibraryScanStatus
}

type librarySuggestionsService interface {
	SuggestLibraryFolders(context.Context, protocol.System, []string) ([]fogcast.LibraryFolderSuggestion, error)
}

type gamesFolderPlanService interface {
	PlanGamesFolder(context.Context, string) (fogcast.GamesFolderPlan, error)
	PlanFilesSeen(root string) (int, bool)
}

func registerLibraryScan(mux *http.ServeMux, service Service) {
	mux.HandleFunc("POST /api/v1/library/scan", func(w http.ResponseWriter, r *http.Request) {
		handleStartLibraryScan(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/scan", func(w http.ResponseWriter, r *http.Request) {
		handleLibraryScanStatus(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/suggestions", func(w http.ResponseWriter, r *http.Request) {
		handleLibrarySuggestions(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/folder-plan", func(w http.ResponseWriter, r *http.Request) {
		handleGamesFolderPlan(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/folder-plan/progress", func(w http.ResponseWriter, r *http.Request) {
		handleGamesFolderPlanProgress(w, r, service)
	})
}

// handleGamesFolderPlan answers GET /api/v1/library/folder-plan?root=<folder>:
// which systems' games one folder holds, sorted by folder name and file
// type. It changes nothing.
// It takes as long as the folder's disk or share takes; the caller follows
// the count of files seen with GET /api/v1/library/folder-plan/progress and
// ends the request to stop it.
func handleGamesFolderPlan(w http.ResponseWriter, r *http.Request, service Service) {
	planner, root, ok := gamesFolderPlanRequest(w, r, service)
	if !ok {
		return
	}
	plan, err := planner.PlanGamesFolder(r.Context(), root)
	if err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case protocol.CodeBadRequest:
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", "the games folder must be a whole path to a folder")
				return
			case protocol.CodeSourceUnavailable:
				writeError(w, http.StatusNotFound, "SOURCE_UNAVAILABLE", "FES can't open that folder")
				return
			}
		}
		writeSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func handleGamesFolderPlanProgress(w http.ResponseWriter, r *http.Request, service Service) {
	planner, root, ok := gamesFolderPlanRequest(w, r, service)
	if !ok {
		return
	}
	files, running := planner.PlanFilesSeen(root)
	writeJSON(w, http.StatusOK, map[string]any{"files": files, "running": running})
}

func gamesFolderPlanRequest(w http.ResponseWriter, r *http.Request, service Service) (gamesFolderPlanService, string, bool) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "folder plan request body must be empty")
		return nil, "", false
	}
	query := r.URL.Query()
	roots, ok := query["root"]
	if len(query) != 1 || !ok || len(roots) != 1 || strings.TrimSpace(roots[0]) == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "folder plan needs one root parameter")
		return nil, "", false
	}
	planner, ok := service.(gamesFolderPlanService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "this FES can't sort a games folder")
		return nil, "", false
	}
	return planner, roots[0], true
}

// handleStartLibraryScan answers POST /api/v1/library/scan, which scans every
// games folder, and POST /api/v1/library/scan?root_id=<id>, which scans one.
func handleStartLibraryScan(w http.ResponseWriter, r *http.Request, service Service) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library scan request body must be empty")
		return
	}
	scanner, ok := service.(libraryScanService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "library scan is unavailable")
		return
	}
	var status fogcast.LibraryScanStatus
	var err error
	if query := r.URL.Query(); len(query) == 0 {
		status, err = scanner.StartLibraryScan(r.Context())
	} else {
		ids := query["root_id"]
		if len(query) != 1 || len(ids) != 1 || strings.TrimSpace(ids[0]) == "" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library scan takes one root_id parameter at most")
			return
		}
		status, err = scanner.StartLibraryRootScan(r.Context(), ids[0])
	}
	if err != nil {
		writeSessionError(w, err)
		return
	}
	if status.Roots == nil {
		status.Roots = []fogcast.LibraryScanRoot{}
	}
	code := http.StatusOK
	if status.Running {
		code = http.StatusAccepted
	}
	writeJSON(w, code, status)
}

func handleLibraryScanStatus(w http.ResponseWriter, r *http.Request, service Service) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library scan request body must be empty")
		return
	}
	scanner, ok := service.(libraryScanService)
	if !ok {
		writeJSON(w, http.StatusOK, fogcast.LibraryScanStatus{Roots: []fogcast.LibraryScanRoot{}})
		return
	}
	status := scanner.LibraryScanStatus()
	if status.Roots == nil {
		status.Roots = []fogcast.LibraryScanRoot{}
	}
	writeJSON(w, http.StatusOK, status)
}

func handleLibrarySuggestions(w http.ResponseWriter, r *http.Request, service Service) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library suggestions request body must be empty")
		return
	}
	query := r.URL.Query()
	for key := range query {
		if key != "system" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "unsupported library suggestions query parameter")
			return
		}
	}
	var system protocol.System
	if values, hasSystem := query["system"]; hasSystem {
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library suggestions system parameter is invalid")
			return
		}
		system = protocol.System(strings.TrimSpace(values[0]))
	}
	suggester, ok := service.(librarySuggestionsService)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"suggestions": []fogcast.LibraryFolderSuggestion{}})
		return
	}
	suggestions, err := suggester.SuggestLibraryFolders(r.Context(), system, nil)
	if err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeBadRequest {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "library suggestions system is invalid")
			return
		}
		writeSessionError(w, err)
		return
	}
	if suggestions == nil {
		suggestions = []fogcast.LibraryFolderSuggestion{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"suggestions": suggestions})
}
