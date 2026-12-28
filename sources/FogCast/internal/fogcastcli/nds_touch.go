// SPDX-License-Identifier: GPL-3.0-or-later
package fogcastcli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/launcherconfig"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// A gesture is complete before claiming a source. No stdin prompts while
// attached and no missing mouse-up to repair in a subsequent invocation.
func ndsTouchPath(args []string) ([]image.Point, bool) {
	if len(args) == 3 && args[1] != "" && args[2] == "status" {
		return nil, true
	}
	if len(args) < 6 || len(args) > 14 || len(args)%2 != 0 || args[1] == "" ||
		!((args[3] == "tap" && len(args) == 6) || (args[3] == "drag" && len(args) >= 8)) {
		return nil, false
	}
	id, err := strconv.ParseUint(args[2], 16, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 16) != args[2] {
		return nil, false
	}
	var path []image.Point
	for i := 4; i < len(args); i += 2 {
		x, xerr := strconv.ParseUint(args[i], 10, 8)
		y, yerr := strconv.ParseUint(args[i+1], 10, 8)
		if xerr != nil || yerr != nil || y >= 192 {
			return nil, false
		}
		dest := image.Pt(int(x), int(y))
		if len(path) > 0 {
			from := path[len(path)-1]
			delta := dest.Sub(from)
			// At most eight LCD pixels per report, up to four full-width segments.
			n := (max(delta.X, -delta.X, delta.Y, -delta.Y) + 7) / 8
			for j := 1; j < n; j++ {
				path = append(path, from.Add(delta.Mul(j).Div(n)))
			}
		}
		path = append(path, dest)
	}
	return path, true
}

// Only fixed messages cross the CLI boundary. Pairing data and HTTP errors
// must stay private.
type ndsTouchError commandError

func (e *ndsTouchError) Error() string { return e.Message }
func ndsTouchFailure(code protocol.ErrorCode, message string) error {
	return &ndsTouchError{Code: code, Message: message, Phase: "nds-touch"}
}

func ndsRequest(ctx context.Context, cfg launcherconfig.Config, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, cfg.API+path, body)
	if err != nil {
		return nil, ndsTouchFailure(protocol.CodeBadRequest, "Invalid launcher origin")
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("X-FogCast-Target-ID", cfg.TargetID)
	if body != nil {
		req.Close = true
		req.Header.Set("Content-Type", "application/x-ndjson")
	}
	resp, err := hostJSONClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ndsTouchFailure(protocol.CodeMiSTerUnavailable, "Could not reach the paired launcher")
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ndsTouchFailure(protocol.CodeUnauthorized, "Check the launcher pairing and target")
	case http.StatusConflict:
		return nil, ndsTouchFailure(protocol.CodeBusy, "The input session changed or is already owned")
	default:
		return nil, ndsTouchFailure(protocol.CodeMiSTerUnavailable, "The paired launcher input is unavailable")
	}
}

func runNDSTouch(ctx context.Context, args []string) commandResult {
	points, _ := ndsTouchPath(args)
	cfg, err := launcherconfig.Load(args[1])
	if err != nil {
		return commandResult{err: ndsTouchFailure(protocol.CodeBadRequest, "Cannot load the paired launcher.json")}
	}
	resp, err := ndsRequest(ctx, cfg, http.MethodGet, "/api/v1/session", nil)
	if err != nil {
		return commandResult{err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	var s struct {
		hostSession
		Runtime *protocol.RuntimeInputIdentity `json:"runtime_input"`
	}
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &s) != nil ||
		s.TargetID != cfg.TargetID || s.State != protocol.StateActive || !protocol.NDSActive(s.CorePackage) ||
		s.Runtime == nil || s.Runtime.Kind != protocol.RuntimeInputDescribed || s.Runtime.Validate() != nil ||
		s.Runtime.PackageID != s.CorePackage.PackageID || s.Runtime.Generation != s.CorePackage.Generation ||
		s.Input == nil || s.Input.SessionID == "" || (s.Input.State != host.RemoteInputAttached && s.Input.State != host.RemoteInputReconnecting) {
		return commandResult{err: ndsTouchFailure(protocol.CodeUnsupportedOperation, "No active DS input attachment on the paired target")}
	}
	result := struct {
		SessionID string `json:"session_id"`
		Source    string `json:"source,omitempty"`
		Accepted  int    `json:"accepted,omitempty"`
	}{SessionID: s.Input.SessionID, Source: s.Input.Source}
	if len(points) > 0 {
		if s.Input.SessionID != args[2] || s.Input.Source != "" {
			return commandResult{err: ndsTouchFailure(protocol.CodeBusy, "The input session changed or is already owned")}
		}
		if err := sendNDSTouch(ctx, cfg, args[2], points); err != nil {
			return commandResult{err: err}
		}
		result.Accepted = len(points) + 1
	}
	return commandResult{jsonValue: result, human: func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "DS input session_id=%s source=%q accepted=%d\n", result.SessionID, result.Source, result.Accepted)
		return err
	}}
}

// The presenter is stacked on the physical 1280x720 canvas. Use the first
// texel that the runtime's inverse (floor) map resolves to this LCD pixel.
func ndsPen(p image.Point, down bool) remoteinput.Event {
	e := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute}
	if down {
		x := 400 + (p.X*480+255)/256
		y := 360 + (p.Y*360+191)/192
		e.Code, e.Value = 1, int32(x|y<<16)
	}
	return e
}

func sendNDSTouch(ctx context.Context, cfg launcherconfig.Config, id string, points []image.Point) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Allow a short explicit lift after Ctrl-C on a healthy stream. Close on
	// uncertainty so the original source releases, with no retry or reconnect.
	stream, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(300*time.Millisecond, cancel) })
	defer stop()
	reader, writer := io.Pipe()
	defer writer.Close()
	unblock := context.AfterFunc(stream, func() { reader.Close() })
	defer unblock()
	resp, err := ndsRequest(stream, cfg, http.MethodPost, "/api/v1/launcher/input?receipts=1&session_id="+id, reader)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	lines := bufio.NewReaderSize(resp.Body, 4096)
	read := func(value any) bool {
		line, err := lines.ReadSlice('\n')
		return err == nil && json.Unmarshal(line, value) == nil
	}
	var ready struct {
		Ready, Receipts bool
		SessionID       string `json:"session_id"`
	}
	if !read(&ready) || !ready.Ready || !ready.Receipts || ready.SessionID != id {
		return ndsTouchFailure(protocol.CodeUnsupportedOperation, "The launcher did not confirm the requested input session with receipts")
	}
	encode := json.NewEncoder(writer)
	sequence := 0
	send := func(e remoteinput.Event) error {
		sequence++
		var ack struct {
			Sequence int
			Status   string
		}
		if encode.Encode(struct {
			Sequence int               `json:"sequence"`
			Event    remoteinput.Event `json:"event"`
		}{sequence, e}) != nil || !read(&ack) || ack.Sequence != sequence || ack.Status != "accepted" {
			return ndsTouchFailure("INPUT_UNCONFIRMED", "Touch or release was not confirmed. The stream closed without replay")
		}
		return nil
	}
	for i, p := range points {
		if ctx.Err() != nil {
			break
		}
		if err := send(ndsPen(p, true)); err != nil {
			return err
		}
		delay := 20 * time.Millisecond
		if i == 0 || i == len(points)-1 {
			delay = 60 * time.Millisecond
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
	if sequence > 0 {
		if err := send(ndsPen(image.Point{}, false)); err != nil {
			return err
		}
	}
	// Finish the request and let the host release ownership before returning.
	writer.Close()
	if _, err := lines.ReadByte(); err != io.EOF {
		return ndsTouchFailure("INPUT_UNCONFIRMED", "Could not confirm input stream closure")
	}
	return ctx.Err()
}
