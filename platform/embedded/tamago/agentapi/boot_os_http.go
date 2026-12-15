// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
)

const (
	maxBootOSBodyBytes   = 4096
	bootUploadChunkBytes = 64 << 10
)

// ErrBootUploadBusy indicates hot-deploy upload is rejected while a session or reboot is active.
var ErrBootUploadBusy = errors.New("boot upload unavailable while session or reboot is active")

// BootTrialStatus reports A/B upload trial and rollback state on GET /v1/boot/os.
type BootTrialStatus struct {
	State          string `json:"state"`
	Attempts       int    `json:"attempts,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	RestoredSHA256 string `json:"restored_sha256,omitempty"`
	Error          string `json:"error,omitempty"`
}

// BootOSStatus describes the dual-boot selector state visible from TamaGo.
type BootOSStatus struct {
	Active          string           `json:"active"`
	Default         string           `json:"default"`
	Next            string           `json:"next"`
	Source          string           `json:"source,omitempty"`
	Error           string           `json:"error,omitempty"`
	BackupAvailable bool             `json:"backup_available,omitempty"`
	Trial           *BootTrialStatus `json:"trial,omitempty"`
}

// BootOSRequest selects linux or tamago for the next reboot or persistently.
type BootOSRequest struct {
	Target  string `json:"target"`
	Persist bool   `json:"persist"`
	Reboot  bool   `json:"reboot"`
}

// BootOSResult reports the updated selector state after POST /v1/boot/os.
type BootOSResult struct {
	BootOSStatus
	Selected  string `json:"selected"`
	Persist   bool   `json:"persist"`
	Rebooting bool   `json:"rebooting"`
}

// BootSwitcher persists dual-boot selector queries and updates on writable storage.
type BootSwitcher interface {
	BootOSStatus(ctx context.Context) (BootOSStatus, error)
	SelectBootOS(ctx context.Context, req BootOSRequest) (BootOSResult, error)
}

// BootUploadResult reports the verified dual-boot hot-deploy write and optional reboot state.
type BootUploadResult struct {
	Path      string       `json:"path"`
	Bytes     int64        `json:"bytes"`
	SHA256    string       `json:"sha256"`
	Verified  bool         `json:"verified"`
	Rebooting bool         `json:"rebooting"`
	BootOS    BootOSStatus `json:"boot_os"`
}

// BootImageUploader atomically replaces the dual-boot FIT payload (FES/UPLOAD.BIN)
// and optionally stages a one-shot Tamago reboot.
type BootImageUploader interface {
	UploadBootImage(ctx context.Context, payload []byte, reboot bool) (BootUploadResult, error)
}

// ChunkedBootImageUploader accepts 64 KiB chunked uploads so implementations can
// defer building a contiguous buffer until exclusive storage access is active.
type ChunkedBootImageUploader interface {
	UploadBootImageChunks(ctx context.Context, chunks [][]byte, total int64, reboot bool) (BootUploadResult, error)
}

// FlattenBootUploadChunks concatenates uploaded chunks into one contiguous slice
// of size total and releases chunk references as it goes.
func FlattenBootUploadChunks(chunks [][]byte, total int64) []byte {
	if total <= 0 {
		return nil
	}
	if len(chunks) == 1 && int64(len(chunks[0])) == total {
		out := chunks[0]
		chunks[0] = nil
		return out
	}
	out := make([]byte, total)
	off := 0
	for i, chunk := range chunks {
		off += copy(out[off:], chunk)
		chunks[i] = nil
	}
	return out
}

func readBootUploadChunks(w http.ResponseWriter, r *http.Request) ([][]byte, int64, [32]byte, error) {
	if r.ContentLength > storagepolicy.MaxDualBootUploadBytes {
		return nil, 0, [32]byte{}, &http.MaxBytesError{Limit: storagepolicy.MaxDualBootUploadBytes}
	}
	r.Body = http.MaxBytesReader(w, r.Body, storagepolicy.MaxDualBootUploadBytes)
	hasher := sha256.New()
	var (
		chunks [][]byte
		total  int64
	)
	for {
		buf := make([]byte, bootUploadChunkBytes)
		n, err := io.ReadFull(r.Body, buf)
		if n > 0 {
			chunks = append(chunks, buf[:n])
			total += int64(n)
			hasher.Write(buf[:n])
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return nil, 0, [32]byte{}, err
		}
	}
	var sum [32]byte
	copy(sum[:], hasher.Sum(nil))
	return chunks, total, sum, nil
}

type bootOSHandler struct {
	switcher             BootSwitcher
	uploader             BootImageUploader
	onReboot             func()
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newBootOSMux(fallback http.Handler, switcher BootSwitcher, onReboot func(), token string, allowUnauthenticated bool) http.Handler {
	uploader, _ := switcher.(BootImageUploader)
	h := &bootOSHandler{
		switcher:             switcher,
		uploader:             uploader,
		onReboot:             onReboot,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/boot/os", h.authenticate(http.HandlerFunc(h.handleStatus)))
	mux.Handle("POST /v1/boot/os", h.authenticate(http.HandlerFunc(h.handleSelect)))
	if h.uploader != nil {
		mux.Handle("POST /v1/boot/upload", h.authenticate(http.HandlerFunc(h.handleUpload)))
	}
	mux.Handle("/", fallback)
	return mux
}

func (h *bootOSHandler) isAuthenticated(r *http.Request) bool {
	if h.allowUnauthenticated {
		return true
	}
	if !h.hasToken {
		return false
	}
	authz := r.Header.Values("Authorization")
	if len(authz) != 1 {
		return false
	}
	provided, ok := parseBearerToken(authz[0])
	if !ok {
		return false
	}
	actual := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(actual[:], h.tokenDigest[:]) == 1
}

func (h *bootOSHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.isAuthenticated(r) {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "valid bearer token required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *bootOSHandler) handleStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.switcher.BootOSStatus(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "boot_switch_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *bootOSHandler) handleSelect(w http.ResponseWriter, r *http.Request) {
	var req BootOSRequest
	hasBody, ok := decodeOptionalJSON(w, r, maxBootOSBodyBytes, &req)
	if !ok {
		return
	}
	if !hasBody || !bootconfig.ValidTarget(req.Target) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "target must be linux or tamago")
		return
	}
	res, err := h.switcher.SelectBootOS(r.Context(), req)
	if err != nil {
		if errors.Is(err, bootconfig.ErrInvalidTarget) || errors.Is(err, bootconfig.ErrInvalidConfig) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "boot_switch_error", err.Error())
		return
	}
	res.Rebooting = req.Reboot && h.onReboot != nil
	writeJSON(w, http.StatusOK, res)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if res.Rebooting {
		h.onReboot()
	}
}

func parseBootUploadBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true":
		return true, nil
	case "0", "false":
		return false, nil
	default:
		return false, errors.New("reboot flag must be 0, 1, true, or false")
	}
}

func parseBootUploadReboot(r *http.Request) (bool, error) {
	qVals := r.URL.Query()["reboot"]
	if len(qVals) > 1 {
		return false, errors.New("multiple reboot query parameters")
	}
	hVals := r.Header.Values("X-FES-Reboot")
	if len(hVals) > 1 {
		return false, errors.New("multiple X-FES-Reboot headers")
	}
	var rebootQ, hasQ bool
	if len(qVals) == 1 {
		v, err := parseBootUploadBool(qVals[0])
		if err != nil {
			return false, err
		}
		rebootQ, hasQ = v, true
	}
	var rebootH, hasH bool
	if len(hVals) == 1 {
		v, err := parseBootUploadBool(hVals[0])
		if err != nil {
			return false, err
		}
		rebootH, hasH = v, true
	}
	if hasQ && hasH && rebootQ != rebootH {
		return false, errors.New("conflicting reboot query and X-FES-Reboot header values")
	}
	if hasQ {
		return rebootQ, nil
	}
	if hasH {
		return rebootH, nil
	}
	return false, nil
}

func (h *bootOSHandler) handleUpload(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	if !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Content-Type application/octet-stream without Transfer-Encoding required")
		return
	}
	reboot, err := parseBootUploadReboot(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	expectedSHA := strings.TrimSpace(r.Header.Get("X-FES-SHA256"))
	if expectedSHA != "" && !devPackageIDRE.MatchString(expectedSHA) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "X-FES-SHA256 must be 64 lowercase hex characters")
		return
	}

	chunks, total, sum, err := readBootUploadChunks(w, r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "dual-boot upload exceeds 16 MiB limit (limit "+strconv.FormatInt(storagepolicy.MaxDualBootUploadBytes, 10)+")")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if total == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "empty dual-boot upload payload")
		return
	}
	if expectedSHA != "" && hex.EncodeToString(sum[:]) != expectedSHA {
		writeAPIError(w, http.StatusBadRequest, "sha256_mismatch", "dual-boot upload SHA-256 mismatch")
		return
	}
	if err := storagepolicy.ValidateDualBootFITChunks(chunks, total); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_boot_image", err.Error())
		return
	}

	var res BootUploadResult
	if cu, ok := h.uploader.(ChunkedBootImageUploader); ok {
		res, err = cu.UploadBootImageChunks(r.Context(), chunks, total, reboot)
	} else {
		res, err = h.uploader.UploadBootImage(r.Context(), FlattenBootUploadChunks(chunks, total), reboot)
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrBootUploadBusy):
			writeAPIError(w, http.StatusConflict, "busy", err.Error())
		case errors.Is(err, storagepolicy.ErrInvalidBootUpload):
			writeAPIError(w, http.StatusBadRequest, "invalid_boot_image", err.Error())
		case errors.Is(err, storagepolicy.ErrBootUploadUnsupported):
			writeAPIError(w, http.StatusNotImplemented, "boot_upload_unsupported", err.Error())
		default:
			writeAPIError(w, http.StatusInternalServerError, "boot_upload_failed", err.Error())
		}
		return
	}
	res.Rebooting = reboot && h.onReboot != nil
	writeJSON(w, http.StatusOK, res)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if res.Rebooting {
		h.onReboot()
	}
}
