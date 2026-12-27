package hostapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
)

type networkShareService interface {
	ListNetworkShares() (fogcast.NetworkShares, error)
	AddNetworkShare(context.Context, sharemount.Share) (sharemount.Status, error)
	RemoveNetworkShare(string) error
}

func registerNetworkShares(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/library/network-shares", func(w http.ResponseWriter, r *http.Request) {
		handleListNetworkShares(w, r, service)
	})
	mux.HandleFunc("POST /api/v1/library/network-shares", func(w http.ResponseWriter, r *http.Request) {
		handleAddNetworkShare(w, r, service)
	})
	mux.HandleFunc("DELETE /api/v1/library/network-shares/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleRemoveNetworkShare(w, r, service)
	})
}

func networkShares(w http.ResponseWriter, service Service) (networkShareService, bool) {
	shares, ok := service.(networkShareService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", fogcast.ErrNetworkSharesUnavailable.Error())
	}
	return shares, ok
}

func writeNetworkShareError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fogcast.ErrNetworkSharesUnavailable):
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", err.Error())
	case errors.Is(err, sharemount.ErrUnsupported):
		writeError(w, http.StatusNotImplemented, "NETWORK_SHARES_UNSUPPORTED", err.Error())
	case errors.Is(err, sharemount.ErrLogin):
		writeError(w, http.StatusForbidden, "SHARE_LOGIN_FAILED", err.Error())
	case errors.Is(err, sharemount.ErrBadShare):
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, sharemount.ErrUnknownShare):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	default:
		writeError(w, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
}

// handleListNetworkShares answers GET /api/v1/library/network-shares.
func handleListNetworkShares(w http.ResponseWriter, r *http.Request, service Service) {
	if err := rejectBody(w, r); err != nil || len(r.URL.Query()) != 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "listing network shares takes no parameters")
		return
	}
	shares, ok := networkShares(w, service)
	if !ok {
		return
	}
	list, err := shares.ListNetworkShares()
	if err != nil {
		writeNetworkShareError(w, err)
		return
	}
	if list.Shares == nil {
		list.Shares = []sharemount.Status{}
	}
	writeJSON(w, http.StatusOK, list)
}

type addNetworkShareRequest struct {
	Server   string `json:"server"`
	Share    string `json:"share"`
	Username string `json:"username"`
	Password string `json:"password"`
	Domain   string `json:"domain"`
}

// handleAddNetworkShare answers POST /api/v1/library/network-shares: it
// mounts the share and remembers it, password included, once that worked.
func handleAddNetworkShare(w http.ResponseWriter, r *http.Request, service Service) {
	var req addNetworkShareRequest
	if err := decodeSingleJSON(w, r, &req); err != nil {
		return
	}
	if strings.TrimSpace(req.Server) == "" || strings.Trim(strings.TrimSpace(req.Share), `/\`) == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "give a server and a share name")
		return
	}
	shares, ok := networkShares(w, service)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	status, err := shares.AddNetworkShare(ctx, sharemount.Share{Server: req.Server, Name: req.Share,
		Username: req.Username, Password: req.Password, Domain: req.Domain})
	if err != nil {
		writeNetworkShareError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, status)
}

// handleRemoveNetworkShare answers DELETE /api/v1/library/network-shares/{id}.
func handleRemoveNetworkShare(w http.ResponseWriter, r *http.Request, service Service) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "removing a network share takes no body")
		return
	}
	shares, ok := networkShares(w, service)
	if !ok {
		return
	}
	if err := shares.RemoveNetworkShare(r.PathValue("id")); err != nil {
		writeNetworkShareError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
