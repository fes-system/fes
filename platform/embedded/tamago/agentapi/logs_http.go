// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"

	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/sources/software/protocol"
)

// ConsoleLogReader exposes incremental and tail reads over the bounded
// console log ring buffer without requiring UART polling.
type ConsoleLogReader interface {
	Snapshot(since uint64, maxBytes int) serial.LogSnapshot
	Tail(tailBytes int) serial.LogSnapshot
	Stats() (totalBytes uint64, bufferedBytes, capacityBytes int, dropped uint64)
}

// ConsoleLogResponse is the JSON payload returned by GET /v1/logs.
type ConsoleLogResponse struct {
	StartOffset uint64 `json:"start_offset"`
	NextOffset  uint64 `json:"next_offset"`
	TotalBytes  uint64 `json:"total_bytes"`
	Dropped     uint64 `json:"dropped"`
	Truncated   bool   `json:"truncated"`
	Text        string `json:"text"`
}

// ConsoleLogDiagnosticsSnapshot summarizes console ring usage in GET /v1/diagnostics.
type ConsoleLogDiagnosticsSnapshot struct {
	TotalBytes    uint64 `json:"total_bytes"`
	BufferedBytes int    `json:"buffered_bytes"`
	CapacityBytes int    `json:"capacity_bytes"`
	Dropped       uint64 `json:"dropped"`
}

type logsHandler struct {
	reader               ConsoleLogReader
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newLogsMux(fallback http.Handler, reader ConsoleLogReader, token string, allowUnauthenticated bool) http.Handler {
	h := &logsHandler{
		reader:               reader,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/logs", h.authenticate(http.HandlerFunc(h.handleLogs)))
	mux.Handle("/", fallback)
	return mux
}

func (h *logsHandler) authenticate(next http.Handler) http.Handler {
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

func (h *logsHandler) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for k := range q {
		switch k {
		case "since", "tail", "limit", "format":
		default:
			writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
				Code:    protocol.CodeBadRequest,
				Message: "unsupported query parameter " + k,
			})
			return
		}
	}

	sinceRaw := strings.TrimSpace(q.Get("since"))
	tailRaw := strings.TrimSpace(q.Get("tail"))
	limitRaw := strings.TrimSpace(q.Get("limit"))
	formatRaw := strings.ToLower(strings.TrimSpace(q.Get("format")))

	if sinceRaw != "" && tailRaw != "" {
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "since and tail parameters are mutually exclusive",
		})
		return
	}

	var maxBytes int
	if limitRaw != "" {
		n, err := strconv.Atoi(limitRaw)
		if err != nil || n < 1 || n > serial.ConsoleLogRingSize {
			writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
				Code:    protocol.CodeBadRequest,
				Message: "limit must be between 1 and " + strconv.Itoa(serial.ConsoleLogRingSize),
			})
			return
		}
		maxBytes = n
	}

	var snap serial.LogSnapshot
	if tailRaw != "" {
		if limitRaw != "" {
			writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
				Code:    protocol.CodeBadRequest,
				Message: "tail and limit parameters are mutually exclusive",
			})
			return
		}
		n, err := strconv.Atoi(tailRaw)
		if err != nil || n < 1 || n > serial.ConsoleLogRingSize {
			writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
				Code:    protocol.CodeBadRequest,
				Message: "tail must be between 1 and " + strconv.Itoa(serial.ConsoleLogRingSize),
			})
			return
		}
		snap = h.reader.Tail(n)
	} else {
		var since uint64
		if sinceRaw != "" {
			parsed, err := strconv.ParseUint(sinceRaw, 10, 64)
			if err != nil {
				writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
					Code:    protocol.CodeBadRequest,
					Message: "since must be a non-negative integer",
				})
				return
			}
			since = parsed
		}
		snap = h.reader.Snapshot(since, maxBytes)
	}

	wantText := false
	switch formatRaw {
	case "", "json":
		if formatRaw == "" && strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/plain") {
			wantText = true
		}
	case "text":
		wantText = true
	default:
		writeProtocolError(w, http.StatusBadRequest, &protocol.APIError{
			Code:    protocol.CodeBadRequest,
			Message: "format must be json or text",
		})
		return
	}

	if wantText {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-FES-Log-Start-Offset", strconv.FormatUint(snap.StartOffset, 10))
		w.Header().Set("X-FES-Log-Next-Offset", strconv.FormatUint(snap.NextOffset, 10))
		w.Header().Set("X-FES-Log-Total-Bytes", strconv.FormatUint(snap.TotalBytes, 10))
		w.Header().Set("X-FES-Log-Dropped", strconv.FormatUint(snap.Dropped, 10))
		w.Header().Set("X-FES-Log-Truncated", strconv.FormatBool(snap.Truncated))
		w.WriteHeader(http.StatusOK)
		if len(snap.Data) > 0 {
			_, _ = w.Write(snap.Data)
		}
		return
	}

	writeJSON(w, http.StatusOK, ConsoleLogResponse{
		StartOffset: snap.StartOffset,
		NextOffset:  snap.NextOffset,
		TotalBytes:  snap.TotalBytes,
		Dropped:     snap.Dropped,
		Truncated:   snap.Truncated,
		Text:        string(snap.Data),
	})
}

func isBearerAuthorized(r *http.Request, allowUnauth, hasToken bool, digest [32]byte) bool {
	if allowUnauth {
		return true
	}
	if !hasToken {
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
	return subtle.ConstantTimeCompare(actual[:], digest[:]) == 1
}
