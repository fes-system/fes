// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// RemoteInputSpec configures one attached remote input bridge session.
type RemoteInputSpec struct {
	Session  uint64
	Token    []byte
	Core     string
	NDSTouch *protocol.RuntimeInputIdentity
}

// LocalKeyboardBinding identifies the local runtime instance and active
// fes.keyboard.hid generation eligible for /v1/input/local-keyboard grants.
type LocalKeyboardBinding struct {
	RuntimeInstance string `json:"runtime_instance"`
	PackageID       string `json:"package_id"`
	Generation      uint64 `json:"core_generation"`
}

// RemoteInputController serves /v1/input/attach, /v1/input/local-keyboard,
// /v1/input/detach, and CONNECT /v1/input/stream on FesOS targets.
type RemoteInputController interface {
	Attach(ctx context.Context, spec RemoteInputSpec) (*LocalKeyboardBinding, error)
	GrantLocalKeyboard(ctx context.Context, session uint64, binding LocalKeyboardBinding) error
	Detach(ctx context.Context, session uint64) error
	ValidateStream(session uint64) error
	ServeStream(ctx context.Context, session uint64, conn net.Conn, buffered *bufio.Reader) error
}

func decodeRemoteInputJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if len(r.TransferEncoding) != 0 {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

func writeRemoteInputUnavailable(w http.ResponseWriter) {
	writeProtocolError(w, http.StatusServiceUnavailable, &protocol.APIError{
		Code:    protocol.CodeMiSTerUnavailable,
		Message: "remote input is unavailable",
	})
}

func newRemoteInputMux(
	fallback http.Handler,
	ctrl RemoteInputController,
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	if ctrl == nil || readOnly {
		return fallback
	}
	auth := newBearerAuth(token, allowUnauthenticated)
	mux := http.NewServeMux()
	mux.Handle("POST /v1/input/attach", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Session  uint64                        `json:"session"`
			Token    string                        `json:"token"`
			Core     string                        `json:"core"`
			NDSTouch *protocol.RuntimeInputIdentity `json:"nds_touch,omitempty"`
		}
		if !decodeRemoteInputJSON(w, r, 8<<10, &req) {
			writeProtocolBadRequest(w, "input attach requires one valid lease object")
			return
		}
		if req.NDSTouch != nil && (req.NDSTouch.Kind != protocol.RuntimeInputDescribed || req.NDSTouch.Validate() != nil) {
			writeProtocolBadRequest(w, "DS touch binding is invalid")
			return
		}
		leaseToken, err := hex.DecodeString(req.Token)
		if err != nil || req.Session == 0 || len(leaseToken) < 16 {
			writeProtocolBadRequest(w, "input lease is invalid")
			return
		}
		binding, err := ctrl.Attach(r.Context(), RemoteInputSpec{
			Session:  req.Session,
			Token:    leaseToken,
			Core:     req.Core,
			NDSTouch: req.NDSTouch,
		})
		if err != nil {
			writeRemoteInputUnavailable(w)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Ready         bool                  `json:"ready"`
			LocalKeyboard *LocalKeyboardBinding `json:"local_keyboard,omitempty"`
		}{Ready: true, LocalKeyboard: binding})
	})))
	mux.Handle("POST /v1/input/local-keyboard", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Session         uint64 `json:"session"`
			RuntimeInstance string `json:"runtime_instance"`
			PackageID       string `json:"package_id"`
			Generation      uint64 `json:"core_generation"`
		}
		if !decodeRemoteInputJSON(w, r, 1024, &req) || req.Session == 0 ||
			!protocol.ValidInputAgentInstance(req.RuntimeInstance) || req.PackageID == "" || req.Generation == 0 {
			writeProtocolBadRequest(w, "local keyboard admission requires an input session")
			return
		}
		if err := ctrl.GrantLocalKeyboard(r.Context(), req.Session, LocalKeyboardBinding{
			RuntimeInstance: req.RuntimeInstance,
			PackageID:       req.PackageID,
			Generation:      req.Generation,
		}); err != nil {
			writeRemoteInputUnavailable(w)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Ready bool `json:"ready"`
		}{Ready: true})
	})))
	mux.Handle("POST /v1/input/detach", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Session uint64 `json:"session"`
			Reason  string `json:"reason"`
		}
		if !decodeRemoteInputJSON(w, r, 4<<10, &req) || req.Session == 0 {
			writeProtocolBadRequest(w, "input detach requires one valid session object")
			return
		}
		if err := ctrl.Detach(r.Context(), req.Session); err != nil {
			writeRemoteInputUnavailable(w)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Ready bool `json:"ready"`
		}{Ready: false})
	})))
	mux.Handle("/v1/input/stream", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.Header().Set("Allow", http.MethodConnect)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		session, err := strconv.ParseUint(r.Header.Get("X-FogCast-Input-Session"), 10, 64)
		if err != nil || session == 0 {
			writeProtocolBadRequest(w, "input stream session is invalid")
			return
		}
		if err := ctrl.ValidateStream(session); err != nil {
			writeRemoteInputUnavailable(w)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			writeRemoteInputUnavailable(w)
			return
		}
		_ = conn.SetDeadline(time.Time{})
		if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || rw.Flush() != nil {
			_ = conn.Close()
			return
		}
		var br *bufio.Reader
		if rw != nil {
			br = rw.Reader
		}
		_ = ctrl.ServeStream(r.Context(), session, conn, br)
		_ = conn.Close()
	})))
	mux.Handle("/", fallback)
	return mux
}
