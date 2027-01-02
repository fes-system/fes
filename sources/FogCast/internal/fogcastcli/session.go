package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hostSession struct {
	ID          string                      `json:"id"`
	Target      string                      `json:"target,omitempty"`
	TargetID    string                      `json:"target_id,omitempty"`
	State       protocol.State              `json:"state"`
	GameID      *string                     `json:"game_id,omitempty"`
	System      *protocol.System            `json:"system,omitempty"`
	Execution   string                      `json:"execution,omitempty"`
	Media       string                      `json:"media,omitempty"`
	Progress    *hostSessionProgress        `json:"progress,omitempty"`
	Input       *host.RemoteInputStatus     `json:"input,omitempty"`
	CorePackage *protocol.CorePackageStatus `json:"core_package,omitempty"`
	FlightID    string                      `json:"flight_id,omitempty"`
}

type hostSessionProgress struct {
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

func runHostSessionCommand(ctx context.Context, origin string, args []string) commandResult {
	method, path := http.MethodGet, "/api/v1/session"
	var body []byte
	switch args[0] {
	case "status":
	case "launch":
		method, path = http.MethodPost, "/api/v1/session/launch"
		var ds *protocol.NDSSelection
		if len(args) == 6 {
			size, err := strconv.ParseUint(args[5], 10, 32)
			ds = &protocol.NDSSelection{PackageID: args[3], NDSCard: protocol.NDSCard{SHA256: args[4], SaveBytes: uint32(size)}}
			if err != nil || !ds.Valid() {
				message := "Use a 64-digit lowercase hexadecimal package ID and card SHA-256."
				if err != nil || !protocol.ValidNDSSaveBytes(ds.SaveBytes) {
					message = "Set the DS save size to 512, 8192, 65536, 262144, 524288 or 1048576 bytes."
				}
				return commandResult{err: &ndsCommandError{Code: protocol.CodeBadRequest, Phase: "nds-launch", Message: message}, exit: 2}
			}
		}
		encoded, err := json.Marshal(struct {
			GameID string                 `json:"game_id"`
			NDS    *protocol.NDSSelection `json:"nds,omitempty"`
		}{GameID: args[1], NDS: ds})
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		body = encoded
	case "stop":
		method, path = http.MethodPost, "/api/v1/session/stop"
	default:
		return commandResult{err: errors.New("invalid command"), exit: 2}
	}
	return callHostSession(ctx, origin, method, path, body)
}

func callHostSession(ctx context.Context, origin, method, path string, body []byte) commandResult {
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, origin+path, reader)
	if err != nil {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "FogCast API request is invalid", Phase: "request"}, exit: 1}
	}
	request.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not accepted")
	}}
	// Mutations use the caller context: an outer fixed deadline must not
	// undercut the host's configured upload/FPGA operation deadline.
	if method == http.MethodGet {
		client.Timeout = 2 * time.Minute
	}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return commandResult{err: err, exit: 1}
		}
		return commandResult{err: &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "running FogCast host API is unavailable", Phase: "request"}, exit: 1}
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "FogCast host API response is unavailable", Phase: "request"}, exit: 1}
	}
	if response.StatusCode != http.StatusOK {
		var envelope protocol.ErrorEnvelope
		if json.Unmarshal(payload, &envelope) == nil && envelope.Error.Code != "" {
			return commandResult{err: hostAPIError(&envelope.Error), exit: 1}
		}
		return commandResult{err: &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "FogCast host session request failed", Phase: "request"}, exit: 1}
	}
	session, err := decodeHostSession(payload)
	if err != nil {
		return commandResult{err: err, exit: 1}
	}
	result := statusResult{State: session.State, GameID: session.GameID, System: session.System, CorePackage: session.CorePackage}
	return commandResult{jsonValue: session, human: func(output io.Writer) error { return writeHumanStatusResult(output, result) }}
}

// hostAPIError keeps the host's message for a refused launch or entry, such as
// which BIOS file is missing: the host sends those only in its own words.
func hostAPIError(err *protocol.APIError) *protocol.APIError {
	err.ForUser = err.Phase == "admission" && err.Message != ""
	return err
}

func decodeHostSession(payload []byte) (hostSession, error) {
	var session hostSession
	if json.Unmarshal(payload, &session) != nil || !validHostSessionState(session.State) {
		return hostSession{}, &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned an invalid session", Phase: "recovery"}
	}
	if session.GameID != nil && (len(*session.GameID) > maxPublicGameIDBytes || protocol.ValidateGameID(*session.GameID) != nil) {
		session.GameID = nil
	}
	if session.System != nil && protocol.ValidateSystem(*session.System) != nil {
		session.System = nil
	}
	return session, nil
}

func validHostSessionState(state protocol.State) bool {
	switch state {
	case protocol.StateIdle, protocol.StateLaunching, protocol.StateActive, protocol.StateStopping, protocol.StateFailed:
		return true
	default:
		return false
	}
}
