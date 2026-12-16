package hostapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/appliance"
)

// KitImageManifestHeader carries the release manifest of a staged image,
// base64-encoded, as the target's own stage route takes it.
const KitImageManifestHeader = "X-FES-Release-Manifest"

// kitImageService is the kit's appliance release store, which a host on the
// kit uses to follow its update channel for the OS image (ADR 0012).
type kitImageService interface {
	ApplianceImageState(context.Context) (appliance.ImageState, error)
	StageApplianceImage(context.Context, appliance.Manifest, io.Reader) error
	ActivateApplianceImage(context.Context, string) error
	ConfirmApplianceImage(context.Context) (appliance.BootStatus, error)
}

// KitImageActivation names the staged image to trial-boot.
type KitImageActivation struct {
	ImageSHA256 string `json:"image_sha256"`
}

func registerKitImage(mux *http.ServeMux, service Service) {
	images := func(w http.ResponseWriter) (kitImageService, bool) {
		provider, ok := service.(kitImageService)
		if !ok {
			writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "kit image updates are unavailable")
		}
		return provider, ok
	}
	mux.HandleFunc("GET /api/v1/kit/image", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "image status does not accept a query or body")
			return
		}
		provider, ok := images(w)
		if !ok {
			return
		}
		state, err := provider.ApplianceImageState(r.Context())
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
	mux.HandleFunc("POST /api/v1/kit/image/stage", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		manifests := r.Header.Values(KitImageManifestHeader)
		if r.URL.RawQuery != "" || len(types) != 1 || types[0] != "application/octet-stream" || len(manifests) != 1 || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "image stage requires an application/octet-stream body and its release manifest")
			return
		}
		raw, err := base64.StdEncoding.DecodeString(manifests[0])
		if err != nil || len(raw) > appliance.MaxManifestSize {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid release manifest header")
			return
		}
		var head struct {
			Board string `json:"board"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid release manifest")
			return
		}
		m, _, err := appliance.DecodeManifestForBoard(bytes.NewReader(raw), head.Board)
		if err == nil {
			err = m.ValidateForBoard(head.Board)
		}
		if err != nil || r.ContentLength != m.ImageSize {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "the body must be exactly the image its release manifest names")
			return
		}
		provider, ok := images(w)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, m.ImageSize)
		if err := provider.StageApplianceImage(r.Context(), m, r.Body); err != nil {
			writeSessionError(w, err)
			return
		}
		state, err := provider.ApplianceImageState(r.Context())
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
	mux.HandleFunc("POST /api/v1/kit/image/activate", func(w http.ResponseWriter, r *http.Request) {
		types := r.Header.Values("Content-Type")
		if r.URL.RawQuery != "" || len(types) != 1 || types[0] != "application/json" {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "image activation requires one application/json object")
			return
		}
		provider, ok := images(w)
		if !ok {
			return
		}
		var request KitImageActivation
		if decodeSingleJSON(w, r, &request) != nil {
			return
		}
		if !appliance.ValidHash(request.ImageSHA256) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "image activation requires a staged image SHA-256")
			return
		}
		if err := provider.ActivateApplianceImage(r.Context(), request.ImageSHA256); err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]bool{"rebooting": true})
	})
	mux.HandleFunc("POST /api/v1/kit/image/confirm", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "image confirmation takes no query or body")
			return
		}
		provider, ok := images(w)
		if !ok {
			return
		}
		status, err := provider.ConfirmApplianceImage(r.Context())
		if err != nil {
			writeSessionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}
