package httpapi

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/protocol"
)

type Controller interface {
	Health(string) protocol.Health
	Status() protocol.Status
	Stop(context.Context) (protocol.Status, *protocol.APIError)
}

type InputController interface {
	Attach(context.Context, input.Spec) error
	Detach(context.Context, uint64) error
	OpenStream(context.Context, uint64) (net.Conn, error)
	Close() error
}

func New(controller Controller, token string, version string, logger *slog.Logger, options ...Option) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	settings := serverOptions{}
	for _, option := range options {
		if option != nil {
			option(&settings)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		health := controller.Health(version)
		health.TargetID = ""
		health.Software = nil
		if authenticatedRequest(r, token) {
			health.TargetID = settings.targetID
			if settings.kitSoftwareSocket != "" {
				health.Software = kitSoftwareHealth(r.Context(), settings.kitSoftwareSocket)
			}
		}
		writeJSON(w, http.StatusOK, health)
	})
	mux.Handle("GET /v1/status", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := controller.Status()
		// A cached status cannot establish that the runtime has not restarted.
		// Controllers that support input identity must make a fresh, bounded
		// observation; all others report that identity unavailable.
		status.RuntimeInput = nil
		if observer, ok := controller.(interface {
			StatusWithRuntimeInput(context.Context) protocol.Status
		}); ok {
			status = observer.StatusWithRuntimeInput(r.Context())
		}
		if settings.quietJob != nil {
			status.QuietJob = settings.quietJob()
		}
		setRequestState(r, status)
		writeStatus(w, r, status)
	})))
	mux.Handle("GET /v1/capabilities", authenticate(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider, ok := controller.(interface {
			Capabilities(context.Context) (protocol.TargetCapabilities, *protocol.APIError)
		})
		if !ok {
			writeAPIError(w, http.StatusNotImplemented, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "target capabilities are unavailable"})
			return
		}
		caps, apiErr := provider.Capabilities(r.Context())
		if apiErr != nil {
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, caps)
	})))
	mux.Handle("GET /v1/display/frame", authenticate(token, displayFrameHandler(controller)))
	mux.Handle("GET /v1/display/stream", authenticate(token, heldWhileStarting(settings.kitStarting, pausedWhenQuiet(settings.quietJob, displayStreamHandler(controller)))))
	mux.Handle("GET /v1/audio/stream", authenticate(token, heldWhileStarting(settings.kitStarting, pausedWhenQuiet(settings.quietJob, audioStreamHandler(controller)))))
	mux.Handle("POST /v1/stop", authenticate(token, stopHandler(controller)))
	if settings.launcherPairingPath != "" && settings.targetID != "" && settings.kitLease != nil {
		mux.Handle("POST /v1/launcher/pairing", authenticate(token, launcherPairingHandler(controller, token, settings)))
	}
	if settings.corePackagesEnabled {
		protected := func() map[string]struct{} {
			st := controller.Status()
			if st.CorePackage != nil && st.CorePackage.PackageID != "" {
				return map[string]struct{}{st.CorePackage.PackageID: {}}
			}
			return nil
		}
		registerCorePackageRoutes(mux, token, settings.corePackages, settings.corePackageInspect, protected)
	}
	if settings.hdmiPrShellStoreEnabled {
		activeShell := func() string {
			if tracker, ok := controller.(interface{ ActiveHdmiPrShellPackageID() string }); ok {
				return tracker.ActiveHdmiPrShellPackageID()
			}
			return ""
		}
		registerHdmiPrShellStoreRoutes(mux, token, settings.hdmiPrShellStore, activeShell)
	}
	if settings.content != nil {
		registerContentRoutes(mux, token, settings.content)
	}
	if settings.meshContent != nil {
		registerMeshContentRoutes(mux, token, settings.meshContent, logger)
	}
	if settings.development != nil {
		registerDevelopmentRoutes(mux, token, settings.development)
	}
	if settings.kitReboot != nil {
		registerKitRebootRoutes(mux, token, settings.kitReboot)
	}
	if settings.kitShutdown != nil {
		registerKitShutdownRoutes(mux, token, settings.kitShutdown)
	}
	if settings.diagnostics != nil {
		registerDiagnosticRoutes(mux, token, settings.diagnostics, settings.kitLease)
	}
	if settings.input != nil {
		registerInputRoutes(mux, token, settings.input)
	}
	var handler http.Handler = mux
	if settings.kitSoftwareSocket != "" {
		registerKitSoftwareRoutes(mux, token, settings.kitSoftwareSocket)
	}
	if settings.update != nil {
		registerUpdateRoutes(mux, token, settings.update, settings.kitLease != nil, logger)
		handler = guardUpdateAdmission(handler, token, settings.update)
	}
	if settings.kitLease != nil {
		mux.Handle("POST /v1/session/recording", authenticate(token, nativeCaptureHandler(controller)))
		registerKitLeaseRoutes(mux, token, settings.kitLease)
		handler = guardKitLease(handler, token, settings.kitLease)
	}
	// The instance source wraps the logger, not the mux: a request copied
	// inside the logger would carry the matched route to a copy it never sees.
	return withInputAgentInstance(requestLogger(logger, rejectInvalidV2RouteShapes(protocol.WrapReadOnlyMonitorCORS(handler))), settings.input)
}

type inputAgentSourceKey struct{}

type localAgentInstanceSource interface{ LocalAgentInstance() (string, error) }

// withInputAgentInstance lets every status reply name this agent's input
// authority, as GET /v1/status does. A client that applies a mutation reply
// (session display, media, Stop) would otherwise read the missing value as a
// different agent and end its play.
func withInputAgentInstance(next http.Handler, input InputController) http.Handler {
	source, ok := input.(localAgentInstanceSource)
	if !ok {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), inputAgentSourceKey{}, source)))
	})
}

// writeStatus answers 200 with status. The input agent instance is never
// taken from the controller: it is read fresh and validated, or omitted.
func writeStatus(w http.ResponseWriter, r *http.Request, status protocol.Status) {
	status.InputAgentInstance = ""
	if source, ok := r.Context().Value(inputAgentSourceKey{}).(localAgentInstanceSource); ok {
		if id, err := source.LocalAgentInstance(); err == nil && protocol.ValidInputAgentInstance(id) {
			status.InputAgentInstance = id
		}
	}
	writeJSON(w, http.StatusOK, status)
}

func registerInputRoutes(mux *http.ServeMux, token string, controller InputController) {
	mux.Handle("/v1/input/attach", authenticate(token, exactMethod(http.MethodPost, inputAttachHandler(controller))))
	mux.Handle("/v1/input/local-keyboard", authenticate(token, exactMethod(http.MethodPost, localKeyboardGrantHandler(controller))))
	mux.Handle("/v1/input/detach", authenticate(token, exactMethod(http.MethodPost, inputDetachHandler(controller))))
	mux.Handle("/v1/input/stream", authenticate(token, inputStreamHandler(controller)))
}

type localKeyboardGranter interface {
	GrantLocalKeyboard(context.Context, uint64, input.KeyboardHIDBinding) error
	LocalKeyboardBinding() (input.KeyboardHIDBinding, bool)
}

type localKeyboardOffer struct {
	RuntimeInstance string `json:"runtime_instance"`
	PackageID       string `json:"package_id"`
	Generation      uint64 `json:"core_generation"`
}

func localKeyboardGrantHandler(controller InputController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		granter, ok := controller.(localKeyboardGranter)
		if !ok {
			writeInputError(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request struct {
			Session         uint64 `json:"session"`
			RuntimeInstance string `json:"runtime_instance"`
			PackageID       string `json:"package_id"`
			Generation      uint64 `json:"core_generation"`
		}
		if err := decoder.Decode(&request); err != nil || request.Session == 0 || !protocol.ValidInputAgentInstance(request.RuntimeInstance) || request.PackageID == "" || request.Generation == 0 || decoder.Decode(&struct{}{}) != io.EOF {
			writeBadRequest(w, r, "local keyboard admission requires an input session")
			return
		}
		if err := granter.GrantLocalKeyboard(r.Context(), request.Session, input.KeyboardHIDBinding{RuntimeInstance: request.RuntimeInstance, PackageID: request.PackageID, Generation: request.Generation}); err != nil {
			writeInputError(w, r)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Ready bool `json:"ready"`
		}{Ready: true})
	})
}

func inputAttachHandler(controller InputController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request struct {
			Session  uint64                         `json:"session"`
			Token    string                         `json:"token"`
			Core     string                         `json:"core"`
			NDSTouch *protocol.RuntimeInputIdentity `json:"nds_touch,omitempty"`
		}
		if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeBadRequest(w, r, "input attach requires one valid lease object")
			return
		}
		leaseToken, err := hex.DecodeString(request.Token)
		if err != nil || request.Session == 0 || len(leaseToken) < 16 {
			writeBadRequest(w, r, "input lease is invalid")
			return
		}
		if err := controller.Attach(r.Context(), input.Spec{Session: request.Session, Token: leaseToken, Core: request.Core, NDSTouch: request.NDSTouch}); err != nil {
			writeInputError(w, r)
			return
		}
		var localKeyboard *localKeyboardOffer
		if granter, supported := controller.(localKeyboardGranter); supported {
			if binding, ok := granter.LocalKeyboardBinding(); ok {
				localKeyboard = &localKeyboardOffer{RuntimeInstance: binding.RuntimeInstance, PackageID: binding.PackageID, Generation: binding.Generation}
			}
		}
		writeJSON(w, http.StatusOK, struct {
			Ready         bool                `json:"ready"`
			LocalKeyboard *localKeyboardOffer `json:"local_keyboard,omitempty"`
		}{Ready: true, LocalKeyboard: localKeyboard})
	})
}

func inputDetachHandler(controller InputController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request struct {
			Session uint64 `json:"session"`
			Reason  string `json:"reason"`
		}
		if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF || request.Session == 0 {
			writeBadRequest(w, r, "input detach requires one valid session object")
			return
		}
		if err := controller.Detach(r.Context(), request.Session); err != nil {
			writeInputError(w, r)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Ready bool `json:"ready"`
		}{Ready: false})
	})
}

func inputStreamHandler(controller InputController) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.Header().Set("Allow", http.MethodConnect)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		session, err := strconv.ParseUint(r.Header.Get("X-FogCast-Input-Session"), 10, 64)
		if err != nil || session == 0 {
			writeError(w, http.StatusBadRequest, string(protocol.CodeBadRequest), "input stream session is invalid")
			return
		}
		backend, err := controller.OpenStream(r.Context(), session)
		if err != nil {
			writeInputError(w, r)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			_ = backend.Close()
			writeInputError(w, r)
			return
		}
		client, buffered, err := hijacker.Hijack()
		if err != nil {
			_ = backend.Close()
			return
		}
		if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buffered.Flush() != nil {
			_ = client.Close()
			_ = backend.Close()
			return
		}
		closeConnections := func() { _ = client.Close(); _ = backend.Close() }
		stopCancellation := context.AfterFunc(r.Context(), closeConnections)
		defer stopCancellation()
		defer closeConnections()
		var wait sync.WaitGroup
		wait.Add(2)
		go func() { defer wait.Done(); defer closeConnections(); _, _ = io.Copy(backend, client) }()
		go func() { defer wait.Done(); defer closeConnections(); _, _ = io.Copy(client, backend) }()
		wait.Wait()
		_ = client.Close()
		_ = backend.Close()
	})
}

func writeInputError(w http.ResponseWriter, r *http.Request) {
	setRequestError(r, protocol.CodeMiSTerUnavailable)
	writeError(w, http.StatusServiceUnavailable, string(protocol.CodeMiSTerUnavailable), "remote input is unavailable")
}

func rejectInvalidV2RouteShapes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if invalidV2RoutePath(r.URL) {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func invalidV2RoutePath(requestURL *url.URL) bool {
	acceptedEscapedPath := requestURL.EscapedPath()
	escapedPath := acceptedEscapedPath
	if requestURL.RawPath != "" {
		escapedPath = requestURL.RawPath
	}
	decodedPath, err := url.PathUnescape(escapedPath)
	candidate := v2RouteCandidate(requestURL.Path) || v2RouteCandidate(escapedPath)
	if err == nil {
		candidate = candidate || v2RouteCandidate(decodedPath)
	}
	if !candidate {
		return false
	}
	if (requestURL.RawPath != "" && requestURL.RawPath != acceptedEscapedPath) || err != nil || decodedPath != requestURL.Path {
		return true
	}
	return !validV2RouteShape(escapedPath, decodedPath)
}

func v2RouteCandidate(pathValue string) bool {
	return v2Path(pathValue) || v2Path(path.Clean(pathValue))
}

func v2Path(pathValue string) bool {
	return pathValue == "/v2" || strings.HasPrefix(pathValue, "/v2/")
}

func validV2RouteShape(escapedPath string, decodedPath string) bool {
	if strings.Contains(escapedPath, "\\") || strings.Contains(decodedPath, "\\") || decodedPath != path.Clean(decodedPath) {
		return false
	}
	escapedSegments := strings.Split(escapedPath, "/")
	decodedSegments := strings.Split(decodedPath, "/")
	for _, segment := range escapedSegments {
		decodedSegment, err := url.PathUnescape(segment)
		if err != nil || decodedSegment == "." || decodedSegment == ".." || strings.Contains(decodedSegment, "/") {
			return false
		}
	}
	if len(decodedSegments) == 3 && decodedSegments[0] == "" && decodedSegments[1] == "v2" && decodedSegments[2] == "launch" {
		return len(escapedSegments) == 3 && escapedSegments[0] == "" && escapedSegments[1] == "v2" && escapedSegments[2] == "launch"
	}
	if len(decodedSegments) == 3 && decodedSegments[0] == "" && decodedSegments[1] == "v2" && decodedSegments[2] == "cache" {
		return len(escapedSegments) == 3 && escapedSegments[0] == "" && escapedSegments[1] == "v2" && escapedSegments[2] == "cache"
	}
	if len(decodedSegments) == 5 && decodedSegments[0] == "" && decodedSegments[1] == "v2" && decodedSegments[2] == "cache" && decodedSegments[3] != "" && decodedSegments[4] != "" {
		return len(escapedSegments) == 5 && escapedSegments[0] == "" && escapedSegments[1] == "v2" && escapedSegments[2] == "cache"
	}
	if len(decodedSegments) == 5 && decodedSegments[0] == "" && decodedSegments[1] == "v2" && decodedSegments[2] == "hostless" && decodedSegments[3] == "identity" && decodedSegments[4] != "" {
		return len(escapedSegments) == 5 && escapedSegments[0] == "" && escapedSegments[1] == "v2" && escapedSegments[2] == "hostless" && escapedSegments[3] == "identity"
	}
	return false
}

func authenticate(token string, next http.Handler) http.Handler {
	expected := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorizations := r.Header.Values("Authorization")
		if len(authorizations) != 1 {
			setRequestError(r, protocol.CodeUnauthorized)
			writeAPIError(w, http.StatusUnauthorized, &protocol.APIError{Code: protocol.CodeUnauthorized, Message: "missing or incorrect bearer token"})
			return
		}
		provided, ok := parseBearerToken(authorizations[0])
		if !ok {
			setRequestError(r, protocol.CodeUnauthorized)
			writeAPIError(w, http.StatusUnauthorized, &protocol.APIError{Code: protocol.CodeUnauthorized, Message: "missing or incorrect bearer token"})
			return
		}
		actual := sha256.Sum256([]byte(provided))
		if subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			setRequestError(r, protocol.CodeUnauthorized)
			writeAPIError(w, http.StatusUnauthorized, &protocol.APIError{Code: protocol.CodeUnauthorized, Message: "missing or incorrect bearer token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func authenticatedRequest(r *http.Request, token string) bool {
	authorizations := r.Header.Values("Authorization")
	if len(authorizations) != 1 {
		return false
	}
	provided, ok := parseBearerToken(authorizations[0])
	if !ok {
		return false
	}
	expected := sha256.Sum256([]byte(token))
	actual := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(actual[:], expected[:]) == 1
}

func parseBearerToken(authorization string) (string, bool) {
	const bearerPrefix = "Bearer "
	if !strings.HasPrefix(authorization, bearerPrefix) {
		return "", false
	}
	token := authorization[len(bearerPrefix):]
	if token == "" {
		return "", false
	}
	hasData := false
	padding := false
	for i := 0; i < len(token); i++ {
		character := token[i]
		if character == '=' {
			padding = true
			continue
		}
		valid := character >= 'a' && character <= 'z' ||
			character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' ||
			strings.ContainsRune("-._~+/", rune(character))
		if padding || !valid {
			return "", false
		}
		hasData = true
	}
	return token, hasData
}

func stopHandler(controller Controller) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1)
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 {
			writeBadRequest(w, r, "stop request body must be empty")
			return
		}
		status, apiErr := controller.Stop(r.Context())
		setRequestState(r, status)
		if apiErr != nil {
			setRequestError(r, apiErr.Code)
			writeAPIError(w, statusForError(apiErr.Code), apiErr)
			return
		}
		writeStatus(w, r, status)
	})
}

func writeBadRequest(w http.ResponseWriter, r *http.Request, message string) {
	setRequestError(r, protocol.CodeBadRequest)
	writeAPIError(w, http.StatusBadRequest, &protocol.APIError{Code: protocol.CodeBadRequest, Message: message})
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeAPIError(w, status, &protocol.APIError{Code: protocol.ErrorCode(code), Message: message})
}

func statusForError(code protocol.ErrorCode) int {
	switch code {
	case protocol.CodeBadRequest:
		return http.StatusBadRequest
	case protocol.CodeUnauthorized:
		return http.StatusUnauthorized
	case protocol.CodeROMNotFound, protocol.CodeContentNotCached, protocol.CodeHdmiPrShellNotFound:
		return http.StatusNotFound
	case protocol.CodeBusy, protocol.CodeStaleRevision, protocol.CodeIncompatibleData, protocol.CodeCorruptData, protocol.CodeHdmiPrShellSelected, protocol.CodeHdmiPrShellInUse:
		return http.StatusConflict
	case protocol.CodeUnsupportedSystem, protocol.CodeUnsupportedOperation, protocol.CodeInvalidROMPath, protocol.CodeSourceUnavailable, protocol.CodeInvalidArchive, protocol.CodeDigestMismatch:
		return http.StatusUnprocessableEntity
	case protocol.CodeTransferFailed:
		return http.StatusBadRequest
	case protocol.CodeCacheFull:
		return http.StatusInsufficientStorage
	case protocol.CodeMiSTerUnavailable, protocol.CodeCoreTimeout, protocol.CodeHdmiPrShellStoreUnavailable, protocol.CodeKitQuiet, protocol.CodeKitStarting:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func writeAPIError(w http.ResponseWriter, status int, apiErr *protocol.APIError) {
	writeJSON(w, status, protocol.ErrorEnvelope{Error: *apiErr})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type requestMetadata struct {
	gameID    string
	system    protocol.System
	state     protocol.State
	digest    string
	size      int64
	hasSize   bool
	errorCode protocol.ErrorCode
}

type requestMetadataKey struct{}

func metadata(r *http.Request) *requestMetadata {
	value, _ := r.Context().Value(requestMetadataKey{}).(*requestMetadata)
	return value
}

func setRequestState(r *http.Request, status protocol.Status) {
	if value := metadata(r); value != nil {
		value.state = status.State
		if status.GameID != nil {
			value.gameID = *status.GameID
		}
		if status.System != nil {
			value.system = *status.System
		}
	}
}

func setRequestError(r *http.Request, code protocol.ErrorCode) {
	if value := metadata(r); value != nil {
		value.errorCode = code
	}
}

func setRequestContent(r *http.Request, system protocol.System, digest string, size int64, hasSize bool) {
	if value := metadata(r); value != nil {
		value.system = system
		value.digest = digest
		value.size = size
		value.hasSize = hasSize
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("HTTP server does not support connection hijacking")
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return hijacker.Hijack()
}

func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		meta := &requestMetadata{}
		r = r.WithContext(context.WithValue(r.Context(), requestMetadataKey{}, meta))
		wrapped := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(wrapped, r)
		route := routePath(r.Pattern)
		attributes := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", route),
			slog.String("route", route),
			slog.Int("status", wrapped.status),
			slog.Duration("duration", time.Since(started)),
		}
		if meta.gameID != "" {
			attributes = append(attributes, slog.String("game_id", meta.gameID))
		}
		if meta.system != "" {
			attributes = append(attributes, slog.String("system", string(meta.system)))
		}
		if meta.digest != "" {
			attributes = append(attributes, slog.String("digest", meta.digest))
		}
		if meta.hasSize {
			attributes = append(attributes, slog.Int64("size", meta.size))
		}
		if meta.state != "" {
			attributes = append(attributes, slog.String("state", string(meta.state)))
		}
		if meta.errorCode != "" {
			attributes = append(attributes, slog.String("error_code", string(meta.errorCode)))
		}
		level := slog.LevelInfo
		// The target's logs live in RAM. Routine successful reads (including
		// status polling) must not consume its memory throughout an idle boot.
		// Keep mutations and failed reads visible at the default log level.
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && wrapped.status >= 200 && wrapped.status < 300 {
			level = slog.LevelDebug
		}
		logger.LogAttrs(r.Context(), level, "request", attributes...)
	})
}

func routePath(pattern string) string {
	if _, route, ok := strings.Cut(pattern, " "); ok {
		return route
	}
	if pattern == "" {
		return "unmatched"
	}
	return pattern
}
