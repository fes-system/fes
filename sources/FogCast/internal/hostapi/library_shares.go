package hostapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/smbdiscover"
)

// shareFinder and shareLister are smbdiscover's, swapped in tests.
var (
	shareFinder = smbdiscover.Find
	shareLister = smbdiscover.Shares
)

// shareFindWait is how long GET /api/v1/library/shares listens for answers.
const shareFindWait = 2 * time.Second

func registerLibraryShares(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/library/shares", handleFindShareServers)
	mux.HandleFunc("POST /api/v1/library/shares/list", handleListShares)
}

// handleFindShareServers answers GET /api/v1/library/shares: the file
// servers that answered on the local network within about two seconds.
func handleFindShareServers(w http.ResponseWriter, r *http.Request) {
	if err := rejectBody(w, r); err != nil || len(r.URL.Query()) != 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "finding file servers takes no parameters")
		return
	}
	servers := shareFinder(r.Context(), shareFindWait)
	if servers == nil {
		servers = []smbdiscover.Server{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

type listSharesRequest struct {
	Address  string `json:"address"`
	Username string `json:"username"`
	Password string `json:"password"`
	Domain   string `json:"domain"`
}

// handleListShares answers POST /api/v1/library/shares/list with a server's
// disk shares. The password is used for this one request and not kept.
func handleListShares(w http.ResponseWriter, r *http.Request) {
	var req listSharesRequest
	if err := decodeSingleJSON(w, r, &req); err != nil {
		return
	}
	address := strings.TrimSpace(req.Address)
	host := address
	if h, _, err := net.SplitHostPort(address); err == nil {
		host = h
	}
	if host == "" || strings.ContainsAny(host, "/\\ ") {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "give the server's name or address")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	shares, err := shareLister(ctx, address, req.Username, req.Password, req.Domain)
	if err != nil {
		if errors.Is(err, smbdiscover.ErrShares) {
			writeError(w, http.StatusForbidden, "SHARE_LOGIN_FAILED", err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
		return
	}
	if shares == nil {
		shares = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
}
