package hostapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type recordingService interface {
	NativeRecordingTarget(context.Context, protocol.DevelopmentMediaBinding) (fogcast.RecordingSource, fogcast.RecordingControl, error)
}
type recordingResult struct {
	State string `json:"state"`
	ID    string `json:"capture_id,omitempty"`
	File  string `json:"filename,omitempty"`
	Error string `json:"error,omitempty"`
}
type hostRecording struct {
	session     string
	binding     protocol.DevelopmentMediaBinding
	result      recordingResult
	request     protocol.NativeCaptureRequest
	control     fogcast.RecordingControl
	sourceClock string
	rpcMu       sync.Mutex
}
type recordingManager struct {
	dir, encoder string
	mu           sync.Mutex
	current      *hostRecording
}

func registerRecordingRoute(mux *http.ServeMux, root *sessionCoordinator, m *recordingManager) {
	mux.HandleFunc("POST /api/v1/session/recording", func(w http.ResponseWriter, r *http.Request) {
		b, valid := protocol.DevelopmentMediaHeaders(r.Header)
		ids := r.Header.Values(protocol.HostSessionIDHeader)
		types := r.Header.Values("Content-Type")
		if !valid || b.Target == "" || len(ids) != 1 || ids[0] == "" || len(r.Header.Values(protocol.HostTargetHeader)) != 1 || len(r.Header.Values(protocol.HostTargetIDHeader)) > 1 || len(types) != 1 || types[0] != "application/json" || len(r.TransferEncoding) != 0 || r.ContentLength < 1 || r.ContentLength > 256 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "recording requires a bound session and JSON action")
			return
		}
		var req struct {
			Action string `json:"action"`
			ID     string `json:"capture_id"`
		}
		if decodeSingleJSON(w, r, &req) != nil {
			return
		}
		if (req.Action != "start" && req.Action != "status" && req.Action != "stop") || (req.Action == "start" && req.ID != "") || (req.Action == "stop" && req.ID == "") {
			writeError(w, 400, "BAD_REQUEST", "invalid recording action or capture ID")
			return
		}
		s := root.forSessionID(ids[0])
		if s.id != ids[0] || !s.matchesSessionTargetBinding(r.Context(), b) {
			writeError(w, 409, "STALE_SESSION", "recording session binding does not match")
			return
		}
		if !filepath.IsAbs(m.dir) || !filepath.IsAbs(m.encoder) {
			writeError(w, 400, "UNSUPPORTED_OPERATION", "native recording is not configured")
			return
		}
		if !s.begin() {
			writeSessionError(w, busyError())
			return
		}
		defer s.end()
		service, ok := s.service.(recordingService)
		if !ok {
			writeError(w, 400, "UNSUPPORTED_OPERATION", "native recording is unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		target, control, err := service.NativeRecordingTarget(ctx, b)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		switch req.Action {
		case "start":
			result, err := m.start(ctx, ids[0], b, target, control)
			if err != nil {
				writeSessionError(w, err)
				return
			}
			writeJSON(w, 200, result)
		default:
			result, err := m.currentAction(ctx, ids[0], b, req.ID, req.Action)
			if err != nil {
				writeSessionError(w, err)
				return
			}
			writeJSON(w, 200, result)
		}
	})
}

func randomRecordingHex(n int) (string, error) {
	value := make([]byte, n)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

// A failed Stop is terminal for callers. Keep the internal stopping state until
// the receiver has unwound so Start cannot overlap two host spools.
func (r *hostRecording) status() recordingResult {
	result := r.result
	if result.Error != "" {
		result.State = "failed"
	}
	return result
}

func recordingBusy() error {
	return &protocol.APIError{Code: protocol.CodeBusy, Message: "another capture is active or the capture identity changed"}
}
func recordingInternal(msg string) error {
	// These are local, fixed diagnostics. Do not copy a remote error body to
	// the log (or expose the callback ticket).
	slog.Warn("native recording setup failed", "reason", msg)
	return &protocol.APIError{Code: protocol.CodeInternal, Message: msg}
}

// Render only the fixed reasons from the capture reader. Replies from another
// runtime may carry implementation details instead.
func recordingTargetFailure(reason, fallback string) string {
	switch reason {
	case "video_no_publication":
		return "no new native video frame arrived"
	case "video_sequence_gap":
		return "native video frames were missed"
	case "video_token_changed":
		return "native video changed while it was being copied"
	case "video_crc_mismatch":
		return "native video checksum did not match"
	case "video_geometry":
		return "native video geometry differs from the recording mode"
	case "video_clock":
		return "native video clock moved backwards"
	case "audio_ring":
		return "native PCM ring was interrupted"
	case "capture_window":
		return "kit could not map or seal the native DDR views"
	case "video_queue_overflow":
		return "target video sender queue overflowed"
	case "audio_queue_overflow":
		return "target audio sender queue overflowed"
	case "transport_send":
		return "target could not send the recording stream"
	case "transport_timeout":
		return "target recording sender timed out"
	case "transport_connect":
		return "target could not connect to the recording receiver"
	default:
		return fallback
	}
}

func (m *recordingManager) start(ctx context.Context, session string, b protocol.DevelopmentMediaBinding, source fogcast.RecordingSource, control fogcast.RecordingControl) (recordingResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.current; old != nil && old.result.State != "complete" && old.result.State != "failed" {
		if old.binding == b && old.session == session {
			return old.status(), nil
		}
		return recordingResult{}, recordingBusy()
	}
	info, err := os.Stat(m.encoder)
	if err != nil || !info.Mode().IsRegular() {
		return recordingResult{}, recordingInternal("recording encoder unavailable")
	}
	id, err := randomRecordingHex(32)
	if err != nil {
		return recordingResult{}, recordingInternal("cannot create capture ID")
	}
	ticket, err := randomRecordingHex(32)
	if err != nil {
		return recordingResult{}, recordingInternal("cannot create capture ticket")
	}
	folder, err := os.MkdirTemp(m.dir, ".pc386-")
	if err != nil {
		return recordingResult{}, recordingInternal("recording directory unavailable")
	}
	defer func() {
		if err != nil {
			os.RemoveAll(folder)
		}
	}()
	raw, err := os.OpenFile(filepath.Join(folder, "stream"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return recordingResult{}, recordingInternal("cannot create recording spool")
	}
	listener, peer, err := recordingListener(ctx, source.Address)
	if err != nil {
		raw.Close()
		return recordingResult{}, recordingInternal("no private LAN recording endpoint")
	}
	r := &hostRecording{session: session, binding: b, result: recordingResult{State: "recording", ID: id}, control: control, sourceClock: source.SourceClock,
		request: protocol.NativeCaptureRequest{PackageID: b.PackageID, CoreGeneration: b.Generation, CaptureID: id}}
	start := r.request
	start.Action, start.Port, start.Ticket = "start", uint16(listener.Addr().(*net.TCPAddr).Port), ticket
	receipt, err := control(ctx, start)
	startFailure := "target did not confirm recording start"
	if err == nil {
		if !receipt.Matches(id) {
			err = errors.New("mismatched start receipt")
		} else if receipt.CaptureState != "running" {
			startFailure = recordingTargetFailure(receipt.CaptureError, startFailure)
			err = errors.New("unexpected start receipt")
		}
	}
	if err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) {
			slog.Warn("kit rejected native recording start", "code", apiErr.Code)
		}
		listener.Close()
		raw.Close()
		r.abort()
		return recordingResult{}, recordingInternal(startFailure)
	}
	m.current = r
	go m.finish(r, folder, listener, peer, ticket, raw)
	return r.result, nil
}

func (r *hostRecording) command(ctx context.Context, action string) (protocol.NativeCaptureResult, error) {
	r.rpcMu.Lock()
	defer r.rpcMu.Unlock()
	return r.commandLocked(ctx, action)
}

func (r *hostRecording) commandLocked(ctx context.Context, action string) (protocol.NativeCaptureResult, error) {
	q := r.request
	q.Action = action
	v, err := r.control(ctx, q)
	if err == nil && !v.Matches(q.CaptureID) {
		err = errors.New("mismatched target receipt")
	}
	return v, err
}

func (r *hostRecording) disconnectedReason(fallback string) string {
	// Probe for an already-terminal reader before aborting it. An in-flight
	// Stop owns the RPC lock and its result still takes precedence.
	if !r.rpcMu.TryLock() {
		return fallback
	}
	defer r.rpcMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v, err := r.commandLocked(ctx, "status")
	if err != nil || v.CaptureState != "failed" {
		return fallback
	}
	return recordingTargetFailure(v.CaptureError, fallback)
}

func (r *hostRecording) abort() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = r.command(ctx, "abort")
}

func (m *recordingManager) currentAction(ctx context.Context, session string, b protocol.DevelopmentMediaBinding, id, action string) (recordingResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.current
	if r == nil || r.session != session || r.binding != b {
		if action == "status" && id == "" {
			return recordingResult{State: "idle"}, nil
		}
		return recordingResult{}, recordingBusy()
	}
	if id != "" && id != r.result.ID {
		return recordingResult{}, recordingBusy()
	}
	result := r.status()
	if action == "stop" && (result.State == "recording" || result.State == "stopping") {
		r.result.State = "stopping"
		v, err := r.command(ctx, "stop")
		if err != nil {
			// Stop may have reached the target. Latch the failure under the
			// publication lock even if a complete stream and receipt follow.
			r.result.Error = "target did not confirm recording stop"
			go r.abort()
			return recordingResult{}, err
		}
		if v.CaptureState == "failed" {
			r.result.Error = recordingTargetFailure(v.CaptureError, "target reported capture failure")
		}
	}
	return r.status(), nil
}

func (m *recordingManager) finish(r *hostRecording, folder string, listener *net.TCPListener, peer net.IP, ticket string, raw *os.File) {
	defer os.RemoveAll(folder)
	failure := func(msg string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		r.result.State = "failed"
		if r.result.Error == "" {
			r.result.Error = msg
		}
	}
	stats, err := receiveRecording(listener, peer, ticket, raw)
	if closeErr := raw.Close(); err == nil && closeErr != nil {
		err = closeErr
		stats.failureStage = "close"
	}
	stats.log(r.request.CaptureID)
	if err != nil {
		message := "recording stream interrupted or spool failed"
		if stats.failureStage == "accept" || stats.failureStage == "read" {
			message = r.disconnectedReason(message)
		}
		r.abort()
		failure(message)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for {
		v, e := r.command(ctx, "status")
		if e != nil {
			r.abort()
			failure("target did not confirm a lossless capture")
			return
		}
		if v.CaptureState == "failed" {
			r.abort()
			failure(recordingTargetFailure(v.CaptureError, "target did not confirm a lossless capture"))
			return
		}
		if v.CaptureState == "complete" {
			break
		}
		if v.CaptureState != "running" || ctx.Err() != nil {
			r.abort()
			failure("target did not confirm completion")
			return
		}
		select {
		case <-ctx.Done():
			r.abort()
			failure("target completion timed out")
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	m.mu.Lock()
	if r.result.Error != "" {
		r.result.State = "failed"
		m.mu.Unlock()
		return
	}
	r.result.State = "encoding"
	m.mu.Unlock()
	output := filepath.Join(folder, "capture.mkv")
	encode, stop := context.WithTimeout(context.Background(), time.Hour)
	defer stop()
	args := []string{m.encoder, "record", output, "--audio", "--native-rate", "125875/1796", "--max-seconds", "1820",
		"--require-fvc2", "--expect-size", "320", "400", "--require-completion", "--input", raw.Name()}
	if r.sourceClock != "" && r.sourceClock != "de10" {
		args = append(args, "--source-clock", r.sourceClock)
	}
	cmd := exec.CommandContext(encode, "python3", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 512 {
			msg = msg[:512]
		}
		slog.Warn("native recording encoder failed", "capture_id", r.result.ID, "err", err, "stderr", msg)
		failure("recording integrity check or encoding failed")
		return
	}
	info, err := os.Stat(output)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		failure("encoder did not produce a recording")
		return
	}
	name := "pc386-" + r.result.ID + ".mkv"
	if err := os.Chmod(output, 0600); err != nil {
		failure("could not secure recording")
		return
	}
	if err := os.Link(output, filepath.Join(m.dir, name)); err != nil {
		failure("could not publish recording")
		return
	}
	m.mu.Lock()
	r.result.State = "complete"
	r.result.File = name
	m.mu.Unlock()
}
