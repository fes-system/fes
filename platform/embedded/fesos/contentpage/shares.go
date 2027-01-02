// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

const maxShareJSONBytes = 16 << 10

// ErrShareNotFound indicates that the requested share ID is not configured.
var ErrShareNotFound = errors.New("contentpage: share not found")

// ErrShareListUnsupported indicates that share enumeration is unavailable and
// the user should enter the full \\server\share path directly.
var ErrShareListUnsupported = errors.New("enter the full share path, such as \\\\nas\\Games")

// ShareServer describes a discovered SMB server on the local network.
type ShareServer struct {
	Name    string   `json:"name"`
	Address string   `json:"address"`
	Via     []string `json:"via"`
}

// ShareListRequest asks a server for its exported disk shares.
type ShareListRequest struct {
	Address  string `json:"address"`
	Username string `json:"username"`
	Password string `json:"password"`
	Domain   string `json:"domain"`
}

// ShareAddRequest mounts and persists an SMB share.
type ShareAddRequest struct {
	Server   string `json:"server"`
	Share    string `json:"share"`
	Username string `json:"username"`
	Password string `json:"password"`
	Domain   string `json:"domain"`
}

// ConfiguredShare is the JSON representation returned in /api/state and POST /api/shares.
type ConfiguredShare struct {
	ID       string `json:"id"`
	Server   string `json:"server"`
	Share    string `json:"share"`
	Username string `json:"username,omitempty"`
	Mounted  bool   `json:"mounted"`
	Error    string `json:"error,omitempty"`
}

// NetworkSharesState matches state.network_shares in content_page.html.
type NetworkSharesState struct {
	Supported bool              `json:"supported"`
	Shares    []ConfiguredShare `json:"shares"`
}

// SharesProvider connects the FesOS LAN content page to smbclient.
type SharesProvider interface {
	ListConfiguredShares(ctx context.Context) []ConfiguredShare
	FindShareServers(ctx context.Context) ([]ShareServer, error)
	ListShareNames(ctx context.Context, req ShareListRequest) ([]string, error)
	AddShare(ctx context.Context, req ShareAddRequest) (ConfiguredShare, error)
	RemoveShare(ctx context.Context, id string) error
}

func decodeShareJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxShareJSONBytes))
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
		return false
	}
	return true
}

func (s *Server) findShareServers(w http.ResponseWriter, r *http.Request) {
	servers, err := s.shares.FindShareServers(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "DISCOVERY_FAILED", err.Error())
		return
	}
	if servers == nil {
		servers = []ShareServer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	var req ShareListRequest
	if !decodeShareJSON(w, r, &req) {
		return
	}
	req.Address = strings.TrimSpace(req.Address)
	if req.Address == "" {
		writeError(w, http.StatusBadRequest, "MISSING_ADDRESS", "server address is required")
		return
	}
	names, err := s.shares.ListShareNames(r.Context(), req)
	if err != nil {
		if errors.Is(err, ErrShareListUnsupported) {
			writeError(w, http.StatusNotImplemented, "LIST_UNSUPPORTED", err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "LIST_FAILED", err.Error())
		return
	}
	if names == nil {
		names = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": names})
}

func (s *Server) addShare(w http.ResponseWriter, r *http.Request) {
	var req ShareAddRequest
	if !decodeShareJSON(w, r, &req) {
		return
	}
	req.Server = strings.TrimSpace(req.Server)
	req.Share = strings.TrimSpace(req.Share)
	if req.Server == "" || req.Share == "" {
		writeError(w, http.StatusBadRequest, "MISSING_SHARE", "server and share name are required")
		return
	}
	added, err := s.shares.AddShare(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "MOUNT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, added)
}

func (s *Server) removeShare(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "MISSING_ID", "share id is required")
		return
	}
	if err := s.shares.RemoveShare(r.Context(), id); err != nil {
		if errors.Is(err, ErrShareNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "REMOVE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
