package hostapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func (a *applicationHandler) launcherInput(w http.ResponseWriter, r *http.Request, targetID string) {
	receipts := r.URL.Query().Get("receipts") == "1"
	a.targetMu.Lock()
	if _, ok := a.kitTarget(targetID); !ok {
		a.targetMu.Unlock()
		writeError(w, http.StatusForbidden, "TARGET_MISMATCH", "launcher target does not match the selected target")
		return
	}
	name, _ := a.kitTarget(targetID)
	input := a.session.forTarget(name).remoteInput
	if a.session.remoteInputFactory == nil {
		input = a.remoteInput
	}
	provider, ok := input.(interface {
		ClaimSource(string) (host.RemoteInputEventSource, error)
	})
	if !ok {
		a.targetMu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "INPUT_UNAVAILABLE", "remote input is unavailable")
		return
	}
	source, err := provider.ClaimSource(r.URL.Query().Get("session_id"))
	a.targetMu.Unlock()
	if err != nil {
		if errors.Is(err, host.ErrRemoteInputNoStream) {
			writeError(w, http.StatusServiceUnavailable, "INPUT_UNAVAILABLE", "no live input stream")
			return
		}
		writeError(w, http.StatusConflict, "INPUT_BUSY", "input session is stale or already owned")
		return
	}
	defer source.Close()
	control := http.NewResponseController(w)
	if err = control.EnableFullDuplex(); err != nil {
		writeError(w, http.StatusInternalServerError, "INPUT_UNAVAILABLE", "streaming is unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Connection", "close")
	_ = control.SetWriteDeadline(time.Now().Add(time.Second))
	ready := map[string]any{"ready": true, "session_id": r.URL.Query().Get("session_id")}
	if receipts {
		ready["receipts"] = true
	}
	if err = json.NewEncoder(w).Encode(ready); err != nil {
		return
	}
	if err = control.Flush(); err != nil {
		return
	}
	_ = control.SetWriteDeadline(time.Time{})
	reader := bufio.NewReaderSize(r.Body, 4096)
	// Streaming requests are never reused. Bound any body drain after an
	// invalid packet or timeout instead of clearing its read deadline.
	defer func() { _ = control.SetReadDeadline(time.Now()) }()
	var lastSequence uint64
	for {
		if err = control.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			return
		}
		line, readErr := reader.ReadSlice('\n')
		if readErr != nil {
			return
		}
		// A receipt can take longer than the idle-body timeout. Do not leave
		// that deadline armed while dispatching a complete event.
		if err = control.SetReadDeadline(time.Time{}); err != nil {
			return
		}
		if source.Check() != nil {
			return
		}
		var packet struct {
			Event    *remoteinput.Event `json:"event,omitempty"`
			Sequence *uint64            `json:"sequence,omitempty"`
		}
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&packet) != nil {
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			return
		}
		if packet.Event != nil {
			if receipts {
				if packet.Sequence == nil || *packet.Sequence <= lastSequence {
					return
				}
				lastSequence = *packet.Sequence
			} else if packet.Sequence != nil {
				return
			}
			if !launcherPlayHIDEvent(*packet.Event) {
				return
			}
			err = source.SendEvent(r.Context(), *packet.Event, time.Now())
			if receipts {
				status := "accepted"
				if err != nil {
					status = "unconfirmed"
				}
				_ = control.SetWriteDeadline(time.Now().Add(time.Second))
				if json.NewEncoder(w).Encode(map[string]any{"sequence": *packet.Sequence, "status": status}) != nil || control.Flush() != nil {
					return
				}
				_ = control.SetWriteDeadline(time.Time{})
			}
			if err != nil {
				return
			}
		} else if packet.Sequence != nil {
			return
		}
	}
}

func launcherPlayHIDEvent(e remoteinput.Event) bool {
	if e.Device == remoteinput.DeviceNDSTouch {
		return remoteinput.ValidNDSTouch(e)
	}
	if e.Device == remoteinput.DeviceMouse {
		_, _, _, ok := remoteinput.MouseVector(e)
		return ok
	}
	if e.Player > 1 || (e.Player != 0 && e.Device != remoteinput.DeviceGamepad) {
		return false
	}
	if launcherKeyboardEvent(e) {
		return true
	}
	return launcherGamepadEvent(e)
}

func launcherKeyboardEvent(e remoteinput.Event) bool {
	if e.Device != remoteinput.DeviceKeyboard || e.Kind != remoteinput.KindKey || e.Value != 0 {
		return false
	}
	return e.Action == remoteinput.ActionPress || e.Action == remoteinput.ActionRelease
}

func launcherGamepadEvent(e remoteinput.Event) bool {
	if e.Device != remoteinput.DeviceGamepad {
		return false
	}
	// The right stick, the triggers and the stick clicks pass here for every
	// core. The host refuses them unless the running core takes a pad with its
	// sticks (fes.gamepad.analog).
	if e.Kind == remoteinput.KindAxis {
		return e.Action == remoteinput.ActionAbsolute && e.Value >= -32768 && e.Value <= 32767 &&
			(e.Code == remoteinput.AxisLeftX || e.Code == remoteinput.AxisLeftY || e.Code == remoteinput.AxisRightX || e.Code == remoteinput.AxisRightY)
	}
	if e.Kind != remoteinput.KindButton || (e.Action != remoteinput.ActionPress && e.Action != remoteinput.ActionRelease) || e.Value != 0 {
		return false
	}
	if e.Code >= remoteinput.Keypad0 && e.Code <= remoteinput.KeypadHash {
		return true
	}
	switch e.Code {
	case remoteinput.ButtonDPadUp, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft, remoteinput.ButtonDPadRight, remoteinput.ButtonA, remoteinput.ButtonB, remoteinput.ButtonC, remoteinput.ButtonX, remoteinput.ButtonY, remoteinput.ButtonL, remoteinput.ButtonR, remoteinput.ButtonStart, remoteinput.ButtonSelect,
		remoteinput.ButtonL2, remoteinput.ButtonR2, remoteinput.ButtonL3, remoteinput.ButtonR3:
		return true
	}
	return false
}
