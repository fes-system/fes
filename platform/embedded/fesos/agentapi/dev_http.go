// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const devUploadDeadline = 5 * time.Minute

// CapabilitiesProvider reports the runtime platform, programming profiles, and
// ABI/interface contracts for GET /v1/capabilities.
type CapabilitiesProvider interface {
	Capabilities(ctx context.Context) (protocol.TargetCapabilities, *protocol.APIError)
}

// DevelopmentController serves FogCast development package inspection, upload/run,
// library core/ROM launch, and development reboot routes.
type DevelopmentController interface {
	InspectCore(ctx context.Context, size int64, r io.Reader) (protocol.CoreInspection, *protocol.APIError)
	LoadCore(ctx context.Context, size int64, r io.Reader) (protocol.Status, *protocol.APIError)
	LoadLibraryCore(ctx context.Context, size int64, r io.Reader, packageID string) (protocol.Status, *protocol.APIError)
	RebootDevelopment(ctx context.Context) (protocol.Status, *protocol.APIError)
}

// MediaUnitDevelopmentController serves live removable-media unit insertion and ejection
// for active fes.computer sessions (/v1/development/insert-media and eject-media).
type MediaUnitDevelopmentController interface {
	InsertMedia(ctx context.Context, size int64, r io.Reader, binding protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError)
	EjectMedia(ctx context.Context, binding protocol.MediaUnitBinding) (protocol.Status, *protocol.APIError)
}

// LiveMediaDevelopmentController serves live tape replacement and clearing routes
// (/v1/development/live-media and clear-media).
type LiveMediaDevelopmentController interface {
	ReplaceLiveMedia(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError)
	ClearLiveMedia(ctx context.Context, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError)
}

// DevelopmentMediaController serves development blob and blob-stream upload
// routes (/v1/development/media and /v1/development/media-stream).
type DevelopmentMediaController interface {
	LoadDevelopmentMedia(ctx context.Context, size int64, r io.Reader, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError)
}

// CpuHdmiController serves DE25 CPU-driven HDMI capture-to-scanout control
// (POST /v1/session/cpu-hdmi).
type CpuHdmiController interface {
	CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, binding protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError)
}

// PartsDevelopmentController serves /v1/development/core/parts and
// /v1/development/core/parts/inspect.
type PartsDevelopmentController interface {
	LoadPartsCore(ctx context.Context, size int64, r io.Reader) (protocol.Status, *protocol.APIError)
	InspectPartsCore(ctx context.Context, size int64, r io.Reader) (protocol.PartsInspection, *protocol.APIError)
}

// LibraryPartsController serves /v1/library/core/parts.
type LibraryPartsController interface {
	LoadLibraryPartsCore(ctx context.Context, size int64, r io.Reader, packageID string) (protocol.Status, *protocol.APIError)
}

var devPackageIDRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

type devHandler struct {
	dev                  DevelopmentController
	caps                 CapabilitiesProvider
	onReboot             func()
	readOnly             bool
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
	maxInspectBytes      int64
}

func newDevMux(
	fallback http.Handler,
	dev DevelopmentController,
	caps CapabilitiesProvider,
	onReboot func(),
	readOnly bool,
	token string,
	allowUnauthenticated bool,
	maxUploadBytes int64,
) http.Handler {
	inspectLimit := int64(corepackage.MaxArchiveSize)
	if maxUploadBytes > 0 && maxUploadBytes < inspectLimit {
		inspectLimit = maxUploadBytes
	}
	h := &devHandler{
		dev:                  dev,
		caps:                 caps,
		onReboot:             onReboot,
		readOnly:             readOnly,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
		maxInspectBytes:      inspectLimit,
	}
	mux := http.NewServeMux()
	if caps != nil {
		mux.Handle("GET /v1/capabilities", h.authenticate(http.HandlerFunc(h.handleCapabilities)))
	}
	if dev != nil {
		mux.Handle("POST /v1/development/core/inspect", h.authenticate(http.HandlerFunc(h.handleInspectCore)))
		mux.Handle("POST /v1/development/core/parts/inspect", h.authenticate(http.HandlerFunc(h.handleInspectPartsCore)))
		mux.Handle("POST /v1/library/core/data/inspect", h.authenticate(http.HandlerFunc(h.handleInspectCoreData)))
		mux.Handle("POST /v1/library/media/record", h.authenticate(http.HandlerFunc(h.handleInspectMediaRecord)))
		mux.Handle("POST /v1/library/media/records", h.authenticate(http.HandlerFunc(h.handleInspectMediaRecords)))
		mux.Handle("POST /v1/library/media/record/export", h.authenticate(http.HandlerFunc(h.handleExportMediaRecord)))
		mux.Handle("POST /v1/library/disk-images/probe", h.authenticate(http.HandlerFunc(h.handleDiskImageProbe)))
		mux.Handle("POST /v1/library/disc-images/probe", h.authenticate(http.HandlerFunc(h.handleDiscImageProbe)))
		mux.Handle("POST /v1/library/soundfonts/probe", h.authenticate(http.HandlerFunc(h.handleSoundFontProbe)))
		if !readOnly {
			mux.Handle("POST /v1/development/core", h.authenticate(http.HandlerFunc(h.handleLoadCore)))
			mux.Handle("POST /v1/development/core/parts", h.authenticate(http.HandlerFunc(h.handleLoadPartsCore)))
			mux.Handle("POST /v1/library/core/load", h.authenticate(http.HandlerFunc(h.handleLoadLibraryCore)))
			mux.Handle("POST /v1/library/core/parts", h.authenticate(http.HandlerFunc(h.handleLoadLibraryPartsCore)))
			mux.Handle("POST /v1/library/core/settings", h.authenticate(http.HandlerFunc(h.handleUpdateCoreSettings)))
			mux.Handle("POST /v1/library/disk-images", h.authenticate(http.HandlerFunc(h.handleDiskImageStage)))
			mux.Handle("POST /v1/library/disc-images", h.authenticate(http.HandlerFunc(h.handleDiscImageStage)))
			mux.Handle("POST /v1/library/soundfonts", h.authenticate(http.HandlerFunc(h.handleSoundFontStage)))
			mux.Handle("POST /v1/library/media/insert", h.authenticate(http.HandlerFunc(h.handleInsertLibraryMedia)))
			mux.Handle("POST /v1/library/media/save", h.authenticate(http.HandlerFunc(h.handleSaveMedia)))
			mux.Handle("POST /v1/library/media/record/discard", h.authenticate(http.HandlerFunc(h.handleDiscardMediaRecord)))
			mux.Handle("POST /v1/zx81-tape/capture", h.authenticate(http.HandlerFunc(h.handleCaptureZX81Tape)))
			mux.Handle("POST /v1/zx81-tape/acknowledge", h.authenticate(http.HandlerFunc(h.handleAcknowledgeZX81Tape)))
			mux.Handle("POST /v1/development/reboot", h.authenticate(http.HandlerFunc(h.handleReboot)))
			mux.Handle("POST /v1/development/insert-media", h.authenticate(http.HandlerFunc(h.handleInsertMedia)))
			mux.Handle("POST /v1/development/eject-media", h.authenticate(http.HandlerFunc(h.handleEjectMedia)))
			mux.Handle("POST /v1/development/media", h.authenticate(http.HandlerFunc(h.handleDevelopmentMedia)))
			mux.Handle("POST /v1/development/media-stream", h.authenticate(http.HandlerFunc(h.handleDevelopmentMedia)))
			mux.Handle("POST /v1/development/live-media", h.authenticate(http.HandlerFunc(h.handleReplaceLiveMedia)))
			mux.Handle("POST /v1/development/clear-media", h.authenticate(http.HandlerFunc(h.handleClearLiveMedia)))
			mux.Handle("POST /v1/session/cpu-hdmi", h.authenticate(http.HandlerFunc(h.handleCpuHdmi)))
		}
	}
	mux.Handle("/", fallback)
	return mux
}

func (h *devHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBearerAuthorized(r, h.allowUnauthenticated, h.hasToken, h.tokenDigest) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *devHandler) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	caps, apiErr := h.caps.Capabilities(r.Context())
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, caps)
}

func (h *devHandler) handleInspectCore(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	if !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > h.maxInspectBytes {
		writeProtocolBadRequest(w, "development core inspection requires a bounded application/octet-stream body")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.maxInspectBytes)
	inspection, apiErr := h.dev.InspectCore(r.Context(), r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, inspection)
}

func (h *devHandler) handleLoadCore(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	if !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > corepackage.MaxROMInputSize {
		writeProtocolBadRequest(w, "development core upload requires a bounded application/octet-stream body")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, corepackage.MaxROMInputSize)
	status, apiErr := h.dev.LoadCore(r.Context(), r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleLoadLibraryCore(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	ids := r.Header.Values(protocol.CorePackageIDHeader)
	if r.URL.RawQuery != "" || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > corepackage.MaxROMInputSize || len(ids) != 1 || !devPackageIDRE.MatchString(ids[0]) {
		writeProtocolBadRequest(w, "library core load requires an exact package identity and bounded archive")
		return
	}
	machine, valid := protocol.LibraryMachineHeaders(r.Header)
	if !valid {
		writeProtocolBadRequest(w, "library game or disk binding is invalid")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, corepackage.MaxROMInputSize)
	var status protocol.Status
	var apiErr *protocol.APIError
	if machine != nil {
		games, ok := h.dev.(MachineCoreController)
		if !ok {
			writeProtocolUnsupported(w)
			return
		}
		status, apiErr = games.LoadLibraryMachineCore(r.Context(), r.ContentLength, r.Body, ids[0], *machine)
	} else {
		status, apiErr = h.dev.LoadLibraryCore(r.Context(), r.ContentLength, r.Body, ids[0])
	}
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleInspectPartsCore(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	parts, ok := h.dev.(PartsDevelopmentController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	if r.URL.RawQuery != "" || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > corepackage.MaxPartsArchiveSize || len(r.Header.Values(protocol.CorePackageIDHeader)) != 0 {
		writeProtocolBadRequest(w, "developer parts require a bounded archive and no library context")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, corepackage.MaxPartsArchiveSize)
	inspection, apiErr := parts.InspectPartsCore(r.Context(), r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, inspection)
}

func (h *devHandler) handleLoadPartsCore(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	parts, ok := h.dev.(PartsDevelopmentController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	if r.URL.RawQuery != "" || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > corepackage.MaxPartsArchiveSize || len(r.Header.Values(protocol.CorePackageIDHeader)) != 0 {
		writeProtocolBadRequest(w, "developer parts require a bounded archive and no library context")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, corepackage.MaxPartsArchiveSize)
	status, apiErr := parts.LoadPartsCore(r.Context(), r.ContentLength, r.Body)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleLoadLibraryPartsCore(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	parts, ok := h.dev.(LibraryPartsController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	ids := r.Header.Values(protocol.CorePackageIDHeader)
	if r.URL.RawQuery != "" || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > corepackage.MaxPartsArchiveSize || len(ids) != 1 || !devPackageIDRE.MatchString(ids[0]) {
		writeProtocolBadRequest(w, "library parts require an exact package identity and bounded archive")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, corepackage.MaxPartsArchiveSize)
	status, apiErr := parts.LoadLibraryPartsCore(r.Context(), r.ContentLength, r.Body, ids[0])
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleReboot(w http.ResponseWriter, r *http.Request) {
	if !requireProtocolEmptyBody(r) {
		writeProtocolBadRequest(w, "development reboot request body must be empty")
		return
	}
	status, apiErr := h.dev.RebootDevelopment(r.Context())
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if h.onReboot != nil {
		h.onReboot()
	}
}

func (h *devHandler) handleInsertMedia(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	maxBytes := protocol.MaxComputerMediaBytes
	if binding.Unit == protocol.AtapiCdUnit {
		maxBytes = protocol.AtapiCdMaxBytes
	}
	if !valid || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		r.ContentLength < 1 || r.ContentLength > maxBytes {
		writeProtocolError(w, http.StatusBadRequest, protocol.MediaUnitRequestError())
		return
	}
	units, ok := h.dev.(MediaUnitDevelopmentController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, r.ContentLength)
	status, apiErr := units.InsertMedia(r.Context(), r.ContentLength, r.Body, binding)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleEjectMedia(w http.ResponseWriter, r *http.Request) {
	binding, valid := protocol.MediaUnitHeaders(r.Header)
	if !valid || len(r.TransferEncoding) != 0 || !requireProtocolEmptyBody(r) {
		writeProtocolError(w, http.StatusBadRequest, protocol.MediaUnitRequestError())
		return
	}
	units, ok := h.dev.(MediaUnitDevelopmentController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	status, apiErr := units.EjectMedia(r.Context(), binding)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleReplaceLiveMedia(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	if !valid || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		!protocol.AdmitTapeMediaSize(r.ContentLength) {
		writeProtocolError(w, http.StatusBadRequest, protocol.LiveMediaRequestError())
		return
	}
	live, ok := h.dev.(LiveMediaDevelopmentController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxDevelopmentMediaBytes)
	status, apiErr := live.ReplaceLiveMedia(r.Context(), r.ContentLength, r.Body, binding)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleClearLiveMedia(w http.ResponseWriter, r *http.Request) {
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	if !valid || len(r.TransferEncoding) != 0 || !requireProtocolEmptyBody(r) {
		writeProtocolError(w, http.StatusBadRequest, protocol.LiveMediaRequestError())
		return
	}
	live, ok := h.dev.(LiveMediaDevelopmentController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	status, apiErr := live.ClearLiveMedia(r.Context(), binding)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleDevelopmentMedia(w http.ResponseWriter, r *http.Request) {
	extendDevDeadlines(w, devUploadDeadline)
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	limit := protocol.MaxDevelopmentMediaBytes
	size := r.ContentLength
	binding.Stream = r.URL.Path == "/v1/development/media-stream"
	if binding.Stream {
		games, bases := r.Header.Values(protocol.MediaGameHeader), r.Header.Values(protocol.MediaBaseHeader)
		if len(games) != 0 || len(bases) != 0 {
			if len(games) != 1 || len(bases) != 1 || !protocol.ValidMediaGameID(games[0]) || protocol.ValidateDigest(bases[0]) != nil {
				valid = false
			} else {
				binding.GameID, binding.BaseMediaID = games[0], bases[0]
			}
		}
		if extensions := r.Header.Values(protocol.MediaExtensionHeader); len(extensions) != 0 {
			binding.Extension = extensions[0]
			valid = valid && len(extensions) == 1 && binding.Extension != "" && binding.Valid()
		}
		if staged := r.Header.Values(protocol.StagedMediaHeader); len(staged) != 0 {
			var err error
			size, err = strconv.ParseInt(staged[0], 10, 64)
			binding.Staged = true
			valid = valid && len(staged) == 1 && err == nil && r.ContentLength == 0 && binding.Valid()
		}
		limit = binding.StreamTransportLimit()
	}
	if !valid || !exactDevContentType(r, "application/octet-stream") || len(r.TransferEncoding) != 0 ||
		size < 1 || size > limit {
		writeProtocolError(w, http.StatusBadRequest, protocol.DevelopmentMediaRequestError())
		return
	}
	media, ok := h.dev.(DevelopmentMediaController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	if binding.Stream && !binding.Staged && size > protocol.MaxMediaStreamBytes {
		extendDevDeadlines(w, diskImageUploadBudget(size))
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	status, apiErr := media.LoadDevelopmentMedia(r.Context(), size, r.Body, binding)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devHandler) handleCpuHdmi(w http.ResponseWriter, r *http.Request) {
	binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
	if !valid || binding.Stream || !exactDevContentType(r, "application/json") || len(r.TransferEncoding) != 0 {
		writeProtocolError(w, http.StatusBadRequest, protocol.CpuHdmiRequestError())
		return
	}
	ctrl, ok := h.dev.(CpuHdmiController)
	if !ok {
		writeProtocolUnsupported(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req protocol.CpuHdmiRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || !req.Valid() {
		writeProtocolError(w, http.StatusBadRequest, protocol.CpuHdmiRequestError())
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeProtocolError(w, http.StatusBadRequest, protocol.CpuHdmiRequestError())
		return
	}
	status, apiErr := ctrl.CpuHdmi(r.Context(), req, binding)
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func extendDevDeadlines(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(d)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)
}

func requireProtocolEmptyBody(r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	var buf [1]byte
	n, err := r.Body.Read(buf[:])
	return n == 0 && err == io.EOF
}

func exactDevContentType(r *http.Request, want string) bool {
	values := r.Header.Values("Content-Type")
	if len(values) != 1 {
		return false
	}
	mediaType := strings.TrimSpace(strings.Split(values[0], ";")[0])
	return strings.EqualFold(mediaType, want)
}

func writeProtocolBadRequest(w http.ResponseWriter, msg string) {
	writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
		Code:    protocol.CodeBadRequest,
		Message: msg,
	})
}

func writeProtocolUnsupported(w http.ResponseWriter) {
	writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
		Code:    protocol.CodeUnsupportedOperation,
		Message: "requested operation is unsupported",
	})
}

func writeProtocolError(w http.ResponseWriter, status int, apiErr *protocol.APIError) {
	writeJSON(w, status, protocol.ErrorEnvelope{Error: *apiErr})
}

func statusForProtocolError(apiErr *protocol.APIError) int {
	if apiErr.StatusCode >= 400 && apiErr.StatusCode <= 599 {
		return apiErr.StatusCode
	}
	switch apiErr.Code {
	case protocol.CodeBadRequest, protocol.CodeTransferFailed:
		return http.StatusBadRequest
	case protocol.CodeUnauthorized:
		return http.StatusUnauthorized
	case protocol.CodeROMNotFound, protocol.CodeContentNotCached, protocol.CodeTargetNotFound, protocol.CodeCorePackageNotFound, protocol.CodeHdmiPrShellNotFound:
		return http.StatusNotFound
	case protocol.CodeBusy, protocol.CodeKitLeaseBusy, protocol.CodeCoreSelectionConflict,
		protocol.CodeCorePackageSelected, protocol.CodeCorePackageInUse,
		protocol.CodeStaleRevision, protocol.CodeIncompatibleData, protocol.CodeCorruptData,
		protocol.CodeKitLeaseDenied, protocol.CodeHdmiPrShellSelected, protocol.CodeHdmiPrShellInUse:
		return http.StatusConflict
	case protocol.CodeUnsupportedSystem, protocol.CodeUnsupportedOperation, protocol.CodeInvalidROMPath,
		protocol.CodeSourceUnavailable, protocol.CodeInvalidArchive, protocol.CodeDigestMismatch:
		return http.StatusUnprocessableEntity
	case protocol.CodeCacheFull:
		return http.StatusInsufficientStorage
	case protocol.CodeUnavailable, protocol.CodeMiSTerUnavailable, protocol.CodeCoreTimeout,
		protocol.CodeCorePackageStoreUnavailable, protocol.CodeHdmiPrShellStoreUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
