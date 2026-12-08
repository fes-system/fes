package hostapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
)

// KitSoftwareIDHeader carries the release ID an install expects. The target
// refuses a bundle whose manifest identity differs.
const KitSoftwareIDHeader = "X-FES-Kit-Software-ID"

type kitSoftwareInventoryService interface {
	KitSoftwareReleases(context.Context) ([]software.Release, error)
}

type kitSoftwareControlService interface {
	KitSoftwareStatus(context.Context) (softwarecontrol.Status, error)
	InstallKitSoftware(context.Context, int64, io.Reader, string) (software.Release, error)
	QueueKitSoftware(context.Context, string, string) (softwarecontrol.Status, error)
}

// KitSoftwareActivation asks the supervisor to switch to an installed release
// at the next idle boundary. The host chooses the request ID and generation.
type KitSoftwareActivation struct {
	Candidate string `json:"candidate"`
	Requester string `json:"requester"`
}

func validSoftwareRequester(requester string) bool {
	return requester != "" && len(requester) <= 160 && strings.TrimSpace(requester) == requester && !strings.ContainsFunc(requester, unicode.IsControl)
}

func registerKitSoftwareInventory(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/kit/software/releases", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "software inventory does not accept a query or body")
			return
		}
		provider, ok := service.(kitSoftwareInventoryService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "kit software inventory is unavailable")
			return
		}
		releases, err := provider.KitSoftwareReleases(r.Context())
		if err != nil {
			writeSessionError(w, err)
			return
		}
		if releases == nil {
			releases = []software.Release{}
		}
		writeJSON(w, http.StatusOK, releases)
	})
	control := func(w http.ResponseWriter) (kitSoftwareControlService, bool) {
		provider, ok := service.(kitSoftwareControlService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "kit software control is unavailable")
		}
		return provider, ok
	}
	mux.HandleFunc("GET /api/v1/kit/software", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "software status does not accept a query or body")
			return
		}
		provider, ok := control(w)
		if !ok {
			return
		}
		status, err := provider.KitSoftwareStatus(r.Context())
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("POST /api/v1/kit/software/releases", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		ids := r.Header.Values(KitSoftwareIDHeader)
		if r.URL.RawQuery != "" || len(types) != 1 || types[0] != "application/octet-stream" || len(ids) != 1 || !software.ValidID(ids[0]) ||
			len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > software.MaxBundleSize {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "software install requires a bounded application/octet-stream body and its expected release ID")
			return
		}
		provider, ok := control(w)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, software.MaxBundleSize)
		release, err := provider.InstallKitSoftware(r.Context(), r.ContentLength, r.Body, ids[0])
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, release)
	})
	mux.HandleFunc("POST /api/v1/kit/software/activate", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		if r.URL.RawQuery != "" || len(types) != 1 || types[0] != "application/json" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "software activation requires one application/json object")
			return
		}
		provider, ok := control(w)
		if !ok {
			return
		}
		var request KitSoftwareActivation
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if !software.ValidID(request.Candidate) || !validSoftwareRequester(request.Requester) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "software activation requires an installed candidate ID and a requester")
			return
		}
		status, err := provider.QueueKitSoftware(r.Context(), request.Candidate, request.Requester)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}
