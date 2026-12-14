package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/fes-system/fes/sources/software/protocol"
)

type recordingCommand struct {
	Action    string `json:"action"`
	CaptureID string `json:"capture_id,omitempty"`
}

type recordingStatus struct {
	State     string `json:"state"`
	CaptureID string `json:"capture_id,omitempty"`
	Filename  string `json:"filename,omitempty"`
	Error     string `json:"error,omitempty"`
}

func recordingCommandValid(args []string) bool {
	switch {
	case len(args) == 1:
		return args[0] == "start" || args[0] == "status"
	case len(args) == 2:
		return (args[0] == "status" || args[0] == "stop") && protocol.ValidateDigest(args[1]) == nil
	default:
		return false
	}
}

func recordingThroughHostAPI(ctx context.Context, origin string, args []string) commandResult {
	fail := func(err error) commandResult { return commandResult{err: err, exit: 1} }
	observed := callHostSession(ctx, origin, http.MethodGet, "/api/v1/session", nil)
	if observed.err != nil {
		return fail(observed.err)
	}
	session, ok := observed.jsonValue.(hostSession)
	if !ok || session.ID == "" || session.State != protocol.StateActive || session.CorePackage == nil {
		// The service and the agent check the package's capture interface.
		return fail(errors.New("native recording requires an active pc386 session"))
	}
	binding := protocol.DevelopmentMediaBinding{Target: session.Target, TargetID: session.TargetID,
		PackageID: session.CorePackage.PackageID, Generation: session.CorePackage.Generation}
	if session.Target == "" || !binding.Valid() {
		return fail(errors.New("active pc386 session has no capture binding"))
	}
	command := recordingCommand{Action: args[0]}
	if len(args) == 2 {
		command.CaptureID = args[1]
	}
	data, err := json.Marshal(command)
	if err != nil {
		return fail(err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/session/recording", bytes.NewReader(data))
	if err != nil {
		return fail(err)
	}
	binding.SetHeaders(request.Header)
	request.Header.Set(protocol.HostSessionIDHeader, session.ID)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := hostMutationClient().Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return fail(errors.New("FogCast recording request did not complete"))
	}
	defer response.Body.Close()
	const limit = 16 << 10
	payload, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(payload) > limit {
		return fail(errors.New("invalid FogCast recording response"))
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		var envelope protocol.ErrorEnvelope
		if json.Unmarshal(payload, &envelope) == nil && envelope.Error.Code != "" {
			return fail(&envelope.Error)
		}
		return fail(errors.New("FogCast recording request failed"))
	}
	var result recordingStatus
	if json.Unmarshal(payload, &result) != nil || !result.valid(command.CaptureID) {
		return fail(errors.New("invalid FogCast recording response"))
	}
	result.Error = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, result.Error)
	exit := 0
	if result.State == "failed" {
		exit = 1
	}
	return commandResult{jsonValue: result, exit: exit, human: func(w io.Writer) error {
		_, err := fmt.Fprintln(w, strings.TrimSpace(strings.Join([]string{
			"recording", result.State, result.CaptureID, result.Filename, result.Error,
		}, " ")))
		return err
	}}
}

func (s recordingStatus) valid(expectedID string) bool {
	if s.State == "idle" {
		return expectedID == "" && s.CaptureID == "" && s.Filename == "" && s.Error == ""
	}
	if protocol.ValidateDigest(s.CaptureID) != nil || (expectedID != "" && s.CaptureID != expectedID) {
		return false
	}
	switch s.State {
	case "recording", "stopping", "encoding":
		return s.Filename == "" && s.Error == ""
	case "complete":
		return s.Error == "" && s.Filename == filepath.Base(s.Filename) && strings.HasSuffix(s.Filename, ".mkv") &&
			!strings.ContainsFunc(s.Filename, unicode.IsControl)
	case "failed":
		return s.Filename == "" && s.Error != ""
	default:
		return false
	}
}
