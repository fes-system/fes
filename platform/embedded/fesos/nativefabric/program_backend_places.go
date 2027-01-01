// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// ErrGamesPlaceNotFound indicates that the requested games place is not configured.
var ErrGamesPlaceNotFound = errors.New("nativefabric: games place not found")

// GamesPlacesProvider connects ProgramBackend's /api/v1/library/places endpoints
// to persistent /smb0 place storage and live library rescans.
type GamesPlacesProvider interface {
	ListGamesPlaces(ctx context.Context) (hostclient.GamesPlaces, error)
	AddGamesPlace(ctx context.Context, path string) (hostclient.GamesPlaces, error)
	RemoveGamesPlace(ctx context.Context, path string) error
	ScanGamesPlace(ctx context.Context, path string) (hostclient.GamesPlaces, error)
}

// SetGamesPlaces attaches or clears the games-places handler on ProgramBackend.
func (b *ProgramBackend) SetGamesPlaces(provider GamesPlacesProvider) {
	if b == nil {
		return
	}
	b.viewMu.Lock()
	b.gamesPlaces = provider
	b.viewMu.Unlock()
}

func (b *ProgramBackend) getGamesPlaces() GamesPlacesProvider {
	b.viewMu.RLock()
	p := b.gamesPlaces
	b.viewMu.RUnlock()
	return p
}

// SetSMBPlaces updates the normalized /smb0 games places used during library rescans.
func (b *ProgramBackend) SetSMBPlaces(places []string) {
	if b == nil {
		return
	}
	norm, err := normalizeSMBPlaces(places)
	if err != nil {
		return
	}
	b.viewMu.Lock()
	b.smbPlaces = norm
	b.viewMu.Unlock()
}

func (b *ProgramBackend) smbPlacesSnapshot() []string {
	b.viewMu.RLock()
	out := append([]string(nil), b.smbPlaces...)
	b.viewMu.RUnlock()
	return out
}

// SMBPlaceStates returns the latest scanned GamesPlace summaries for configured /smb0 places.
func (b *ProgramBackend) SMBPlaceStates() []hostclient.GamesPlace {
	if b == nil {
		return nil
	}
	b.viewMu.RLock()
	out := append([]hostclient.GamesPlace(nil), b.smbPlaceStates...)
	b.viewMu.RUnlock()
	return out
}

// DefaultCardGamesPlace returns the fixed FESDATA3 games place entry shown on FesOS.
func DefaultCardGamesPlace() hostclient.GamesPlace {
	return hostclient.GamesPlace{
		Path:    "/" + FESData3GamesRoot,
		Fixed:   true,
		State:   "ready",
		Systems: []hostclient.GamesPlaceSystem{},
		Left:    []hostclient.GamesPlaceLeft{},
		NoCore:  []hostclient.GamesPlaceNoCore{},
	}
}

func (b *ProgramBackend) gamesPlacesRequest(r *http.Request) (*http.Response, bool, error) {
	reqPath := r.URL.Path
	switch reqPath {
	case "/api/v1/library/places":
		switch r.Method {
		case http.MethodGet:
			resp, err := b.handleListGamesPlaces(r)
			return resp, true, err
		case http.MethodPost:
			resp, err := b.handleAddGamesPlace(r)
			return resp, true, err
		case http.MethodDelete:
			resp, err := b.handleRemoveGamesPlace(r)
			return resp, true, err
		}
	case "/api/v1/library/places/scan":
		if r.Method == http.MethodPost {
			resp, err := b.handleScanGamesPlace(r)
			return resp, true, err
		}
	}
	return nil, false, nil
}

func (b *ProgramBackend) handleListGamesPlaces(r *http.Request) (*http.Response, error) {
	if len(r.URL.Query()) != 0 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "listing games places takes no parameters")
	}
	p := b.getGamesPlaces()
	if p == nil {
		return programResponse(r, http.StatusOK, hostclient.GamesPlaces{
			Places: []hostclient.GamesPlace{DefaultCardGamesPlace()},
			Offers: []string{},
			Chosen: []string{},
		})
	}
	list, err := p.ListGamesPlaces(r.Context())
	if err != nil {
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	return programResponse(r, http.StatusOK, normalizeGamesPlacesResponse(list))
}

func decodePlacePathBody(r *http.Request) (string, *http.Response, error) {
	var data []byte
	var err error
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, maxShareRequestBytes+1))
		if err != nil {
			return "", nil, err
		}
	}
	if len(data) > maxShareRequestBytes {
		resp, err := programError(r, http.StatusBadRequest, "BAD_REQUEST", "request too large")
		return "", resp, err
	}
	var req struct {
		Path string `json:"path"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		resp, err := programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid JSON request")
		return "", resp, err
	}
	req.Path = strings.TrimSpace(req.Path)
	if req.Path == "" {
		resp, err := programError(r, http.StatusBadRequest, "BAD_REQUEST", "games place path is required")
		return "", resp, err
	}
	return req.Path, nil, nil
}

func (b *ProgramBackend) handleAddGamesPlace(r *http.Request) (*http.Response, error) {
	p := b.getGamesPlaces()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "games places unavailable")
	}
	placePath, errResp, err := decodePlacePathBody(r)
	if errResp != nil || err != nil {
		return errResp, err
	}
	clean, _, ok := cleanSMBPath(placePath)
	if !ok {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "pick a folder on /smb0")
	}
	list, addErr := p.AddGamesPlace(r.Context(), clean)
	if addErr != nil {
		if errors.Is(addErr, ErrInvalidShareRequest) {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", addErr.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", addErr.Error())
	}
	return programResponse(r, http.StatusCreated, normalizeGamesPlacesResponse(list))
}

func (b *ProgramBackend) handleRemoveGamesPlace(r *http.Request) (*http.Response, error) {
	query := r.URL.Query()
	if len(query) != 1 || len(query["path"]) != 1 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "give one games place path to remove")
	}
	rawPath := strings.TrimSpace(query.Get("path"))
	if rawPath == "/"+FESData3GamesRoot {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "the card's games folder cannot be removed")
	}
	clean, _, ok := cleanSMBPath(rawPath)
	if !ok {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "pick a folder on /smb0")
	}
	p := b.getGamesPlaces()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "games places unavailable")
	}
	if err := p.RemoveGamesPlace(r.Context(), clean); err != nil {
		if errors.Is(err, ErrGamesPlaceNotFound) {
			return programError(r, http.StatusNotFound, "NOT_FOUND", err.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	return programResponse(r, http.StatusNoContent, nil)
}

func (b *ProgramBackend) handleScanGamesPlace(r *http.Request) (*http.Response, error) {
	p := b.getGamesPlaces()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "games places unavailable")
	}
	placePath, errResp, err := decodePlacePathBody(r)
	if errResp != nil || err != nil {
		return errResp, err
	}
	if placePath != "/"+FESData3GamesRoot {
		clean, _, ok := cleanSMBPath(placePath)
		if !ok {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", "pick a folder on /smb0")
		}
		placePath = clean
	}
	list, scanErr := p.ScanGamesPlace(r.Context(), placePath)
	if scanErr != nil {
		if errors.Is(scanErr, ErrGamesPlaceNotFound) {
			return programError(r, http.StatusNotFound, "NOT_FOUND", scanErr.Error())
		}
		if errors.Is(scanErr, ErrInvalidShareRequest) {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", scanErr.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", scanErr.Error())
	}
	return programResponse(r, http.StatusOK, normalizeGamesPlacesResponse(list))
}

func normalizeGamesPlacesResponse(list hostclient.GamesPlaces) hostclient.GamesPlaces {
	if list.Places == nil {
		list.Places = []hostclient.GamesPlace{}
	}
	if list.Offers == nil {
		list.Offers = []string{}
	}
	if list.Chosen == nil {
		list.Chosen = []string{}
	}
	return list
}
