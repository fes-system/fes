package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	release "github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/appliance/store"
	"github.com/fes-system/fes/sources/software/internal/applianceupdate"
	"github.com/fes-system/fes/sources/software/protocol"
)

const ReleaseManifestHeader = "X-FogCast-Release-Manifest"

func WithUpdate(service *applianceupdate.Service) Option {
	return func(o *serverOptions) { o.update = service }
}

func updateError(w http.ResponseWriter, err error) {
	status, code, message := http.StatusUnprocessableEntity, "UPDATE_INVALID", "UPDATE_INVALID"
	switch {
	case errors.Is(err, appliance.ErrImageNotFound):
		status, code, message = http.StatusNotFound, "UPDATE_NOT_FOUND", "release image not found"
	case errors.Is(err, appliance.ErrImageProtected):
		status, code, message = http.StatusConflict, "UPDATE_IMAGE_PROTECTED", err.Error()
	case errors.Is(err, appliance.ErrCorruptKeptImages):
		status, code, message = http.StatusUnprocessableEntity, "UPDATE_INVALID", "kept release list is corrupt"
	case errors.Is(err, applianceupdate.ErrBlocked), errors.Is(err, appliance.ErrBusy), errors.Is(err, applianceupdate.ErrIdentity):
		status, code, message = http.StatusConflict, "UPDATE_CONFLICT", "UPDATE_CONFLICT"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		status, code, message = statusClientClosedRequest, "UPDATE_CANCELLED", "UPDATE_CANCELLED"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, appliance.ErrInsufficientStorage):
		status, code, message = http.StatusInsufficientStorage, "UPDATE_NO_SPACE", "insufficient release storage"
	}
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) {
		writeAPIError(w, statusForError(apiErr.Code), apiErr)
		return
	}
	writeError(w, status, code, message)
}

func registerUpdateRoutes(mux *http.ServeMux, token string, s *applianceupdate.Service, leased bool, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	mux.Handle("GET /v1/update", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		status, err := s.Status(ctx)
		if err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})))
	mux.Handle("GET /v1/update/capacity", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		hashes, sizes := q["image_sha256"], q["image_size"]
		if len(q) != 2 || len(hashes) != 1 || len(sizes) != 1 || !release.ValidHash(hashes[0]) {
			writeBadRequest(w, r, "capacity requires one image_sha256 and image_size")
			return
		}
		size, err := strconv.ParseInt(sizes[0], 10, 64)
		if err != nil || size < 2048 || size > release.MaxImageSize {
			writeBadRequest(w, r, "capacity image_size is outside supported bounds")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		capacity, err := s.Capacity(ctx, hashes[0], size)
		if err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, capacity)
	})))
	mux.Handle("GET /v1/update/images", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		images, err := s.Images(ctx)
		if err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, release.StoredImages{Images: images})
	})))
	mutation := func(h http.HandlerFunc) http.Handler {
		return authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !leased {
				writeError(w, http.StatusServiceUnavailable, "KIT_LEASE_REQUIRED", "update mutations require kit lease support")
				return
			}
			h(w, r)
		}))
	}
	imageMutation := func(path string, fn func(context.Context, string) error) {
		mux.Handle(path, mutation(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ImageSHA256 string `json:"image_sha256"`
			}
			if !decodeUpdateJSON(w, r, &req) {
				return
			}
			if !release.ValidHash(req.ImageSHA256) {
				writeBadRequest(w, r, "update request requires valid image_sha256")
				return
			}
			if err := fn(r.Context(), req.ImageSHA256); err != nil {
				updateError(w, err)
				return
			}
			statusCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			status, err := s.Status(statusCtx)
			if err != nil {
				updateError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, status)
		}))
	}
	imageMutation("POST /v1/update/keep", s.KeepImage)
	imageMutation("POST /v1/update/unkeep", s.UnkeepImage)
	imageMutation("POST /v1/update/delete", s.DeleteImage)
	mux.Handle("POST /v1/update/stage", mutation(func(w http.ResponseWriter, r *http.Request) {
		headers := r.Header.Values(ReleaseManifestHeader)
		if !exactContentType(r, "application/octet-stream") || len(headers) != 1 || len(headers[0]) > 16<<10 || len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > release.MaxImageSize {
			writeBadRequest(w, r, "upload requires a bounded raw image and one release manifest header")
			return
		}
		data, err := base64.StdEncoding.Strict().DecodeString(headers[0])
		if err != nil {
			writeBadRequest(w, r, "invalid encoded release manifest")
			return
		}
		m, ignored, err := release.DecodeManifestForBoard(bytes.NewReader(data), s.Board())
		if err != nil || m.ImageSize != r.ContentLength {
			writeBadRequest(w, r, "release manifest or upload length is invalid")
			return
		}
		if len(ignored) > 0 {
			logger.Info("ignoring unknown release manifest fields", "manifest_format", m.ManifestFormat, "fields", strings.Join(ignored, ","))
		}
		r.Body = http.MaxBytesReader(w, r.Body, m.ImageSize+1)
		if err = s.Stage(r.Context(), m, r.ContentLength, r.Body); err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, m)
	}))
	mux.Handle("POST /v1/update/activate", mutation(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ImageSHA256 string `json:"image_sha256"`
		}
		if !decodeUpdateJSON(w, r, &req) {
			return
		}
		finish, err := s.Activate(r.Context(), req.ImageSHA256)
		if err != nil {
			updateError(w, err)
			return
		}
		finishAcceptedResponse(w, r, "rebooting", finish)
	}))
	mux.Handle("POST /v1/update/rollback", mutation(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1)
		b, err := io.ReadAll(r.Body)
		if err != nil || len(b) != 0 {
			writeBadRequest(w, r, "rollback body must be empty")
			return
		}
		finish, err := s.Rollback(r.Context())
		if err != nil {
			updateError(w, err)
			return
		}
		finishAcceptedResponse(w, r, "rebooting", finish)
	}))
	mux.Handle("POST /v1/update/confirm", mutation(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BootID      string `json:"boot_id"`
			ImageSHA256 string `json:"image_sha256"`
		}
		if !decodeUpdateJSON(w, r, &req) {
			return
		}
		if err := s.Confirm(r.Context(), req.BootID, req.ImageSHA256); err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Confirmed bool `json:"confirmed"`
		}{true})
	}))
}

func decodeUpdateJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !exactContentType(r, "application/json") {
		writeBadRequest(w, r, "update request requires application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(&struct{}{}) != io.EOF {
		writeBadRequest(w, r, "update body must contain one valid object")
		return false
	}
	return true
}

// finishAcceptedResponse flushes 202 with accepted set to true, then runs finish.
func finishAcceptedResponse(w http.ResponseWriter, r *http.Request, accepted string, finish func(context.Context) error) {
	body := "{\"" + accepted + "\":true}\n"
	w.Header().Set("Content-Type", "application/json")
	// The length ends the reply here for the caller, not when finish returns.
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusAccepted)
	_, err := io.WriteString(w, body)
	if err == nil {
		err = http.NewResponseController(w).Flush()
	}
	if err != nil {
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		_ = finish(ctx)
		return
	}
	// The response is already committed. A lost reply or reboot failure is
	// resolved by inspecting pending selection and the actual boot identity.
	_ = finish(r.Context())
}

func guardUpdateAdmission(next http.Handler, token string, s *applianceupdate.Service) http.Handler {
	guarded := authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, done, err := s.BeginOperation(r.Context())
		if err != nil {
			updateError(w, err)
			return
		}
		defer done()
		cancelled := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { defer close(cancelled); _ = http.NewResponseController(w).SetReadDeadline(time.Now()) })
		defer func() {
			if !stop() {
				<-cancelled
			}
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodPost && (r.URL.Path == "/v1/core-packages" || r.URL.Path == "/v1/core-packages/prune" || r.URL.Path == "/v1/kit/software/releases" || r.URL.Path == "/v1/session/hdmi-pr-shell" || r.URL.Path == "/v1/hdmi-pr-shells")) ||
			(r.Method == http.MethodPut && (strings.HasPrefix(r.URL.Path, "/v1/core-selections/") || r.URL.Path == "/v1/hdmi-pr-shells/selection")) ||
			(r.Method == http.MethodDelete && (strings.HasPrefix(r.URL.Path, "/v1/core-selections/") || strings.HasPrefix(r.URL.Path, "/v1/core-packages/") || strings.HasPrefix(r.URL.Path, "/v1/hdmi-pr-shells/"))) {
			guarded.ServeHTTP(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/launcher/pairing", "/v1/session/display", "/v1/session/cpu-hdmi", "/v1/session/core-options", "/v1/development/media-stream", "/v1/development/media", "/v1/development/live-media", "/v1/development/clear-media", "/v1/development/insert-media", "/v1/development/eject-media", "/v1/library/media/insert", "/v1/library/media/save", "/v1/library/media/record/discard", "/v1/library/core/load", "/v1/library/core/compose", "/v1/library/core/parts", "/v1/library/core/settings", "/v1/library/disk-images", "/v1/library/disc-images", "/v1/library/soundfonts", "/v1/development/rbf", "/v1/development/core", "/v1/development/core/parts", "/v1/development/reboot", "/v1/kit/reboot", "/v1/kit/shutdown", "/v1/input/attach", "/v1/input/local-keyboard", "/v1/input/detach", "/v1/input/stream":
			guarded.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}
