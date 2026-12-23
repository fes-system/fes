package misterruntime

import (
	"context"
	"encoding/json"

	"github.com/fes-system/fes/sources/software/protocol"
)

type protocol2HdmiPrShellControl interface {
	HdmiPrShell(context.Context, protocol.HdmiPrShellRequest) (Protocol2Response, protocol.HdmiPrShellStatus, error)
}

type protocol2HdmiPrShellAtaControl interface {
	HdmiPrShellWithDisk(context.Context, protocol.HdmiPrShellRequest, *ataDiskRequest) (Protocol2Response, protocol.HdmiPrShellStatus, error)
}

func hdmiPrShellOperationName(action string) string {
	switch action {
	case "status":
		return "hdmi_pr_shell_status"
	case "start":
		return "hdmi_pr_shell_start"
	case "switch":
		return "hdmi_pr_shell_switch"
	case "stop_to_idle":
		return "hdmi_pr_shell_stop_to_idle"
	case "shutdown":
		return "hdmi_pr_shell_shutdown"
	default:
		return ""
	}
}

func (c *Client) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (Protocol2Response, protocol.HdmiPrShellStatus, error) {
	return c.HdmiPrShellWithDisk(ctx, req, nil)
}

func (c *Client) HdmiPrShellWithDisk(ctx context.Context, req protocol.HdmiPrShellRequest, disk *ataDiskRequest) (Protocol2Response, protocol.HdmiPrShellStatus, error) {
	var status protocol.HdmiPrShellStatus
	op := hdmiPrShellOperationName(req.Action)
	if !req.Valid() || op == "" || (req.ATADisk != nil) != (disk != nil) || (disk != nil && !disk.valid()) {
		return Protocol2Response{}, status, errInvalidRuntimeRequest
	}
	var payload any
	switch req.Action {
	case "start":
		if req.BundlePath == "" && req.PackageID == "" {
			return Protocol2Response{}, status, errInvalidRuntimeRequest
		}
		payload = struct {
			Protocol   int    `json:"protocol"`
			Operation  string `json:"operation"`
			BundlePath string `json:"bundle_path,omitempty"`
			PackageID  string `json:"package_id,omitempty"`
		}{2, op, req.BundlePath, req.PackageID}
	case "switch":
		payload = struct {
			Protocol          int             `json:"protocol"`
			Operation         string          `json:"operation"`
			Persona           string          `json:"persona"`
			FirmwarePath      string          `json:"firmware_path,omitempty"`
			RequiresHpsWindow bool            `json:"requires_hps_window,omitempty"`
			GameID            string          `json:"game_id,omitempty"`
			ATADisk           *ataDiskRequest `json:"ata_disk,omitempty"`
		}{2, op, req.Persona, req.FirmwarePath, req.RequiresHpsWindow, req.GameID, disk}
	default:
		payload = struct {
			Protocol  int    `json:"protocol"`
			Operation string `json:"operation"`
		}{2, op}
	}
	line, _, err := c.callRawTracked(ctx, payload)
	if err != nil {
		return Protocol2Response{}, status, err
	}
	return decodeHdmiPrShellResponse(line)
}

func decodeHdmiPrShellResponse(line []byte) (Protocol2Response, protocol.HdmiPrShellStatus, error) {
	var envelope map[string]json.RawMessage
	var status protocol.HdmiPrShellStatus
	if rejectDuplicateJSONNames(line) != nil || json.Unmarshal(line, &envelope) != nil {
		return Protocol2Response{}, status, errInvalidRuntimeResponse
	}
	rawShell, hasShell := envelope["hdmi_pr_shell"]
	if hasShell {
		if json.Unmarshal(rawShell, &status) != nil {
			return Protocol2Response{}, protocol.HdmiPrShellStatus{}, errInvalidRuntimeResponse
		}
		delete(envelope, "hdmi_pr_shell")
	}
	base, err := json.Marshal(envelope)
	if err != nil {
		return Protocol2Response{}, protocol.HdmiPrShellStatus{}, err
	}
	response, err := decodeProtocol2Response(base)
	if err != nil {
		return Protocol2Response{}, protocol.HdmiPrShellStatus{}, err
	}
	if response.OK && (!hasShell || !status.Valid()) {
		return Protocol2Response{}, protocol.HdmiPrShellStatus{}, errInvalidRuntimeResponse
	}
	return response, status, nil
}

// HdmiPrShell dispatches an opt-in DE25 persistent HDMI+PR shell command to
// mister-runtime, serializing mutating requests against active computer ops.
func (r *Runtime) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	var empty protocol.HdmiPrShellStatus
	if !req.Valid() {
		return empty, protocol.HdmiPrShellRequestError()
	}
	control, ok := r.control.(protocol2HdmiPrShellControl)
	if !ok {
		return empty, unsupportedOperationError()
	}
	if req.Action != "status" {
		r.computerMu.Lock()
		defer r.computerMu.Unlock()
	}
	var response Protocol2Response
	var status protocol.HdmiPrShellStatus
	var err error
	if req.ATADisk != nil {
		if req.Persona != "pc286" && req.Persona != "fes.pc286" {
			return empty, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "hard disk is supported for the pc286 persona", Phase: "admission"}
		}
		diskCopy := *req.ATADisk
		binding := &protocol.LibraryMachineBinding{GameID: req.GameID, Disk: &diskCopy}
		disk, diskErr := r.resolveStagedDisk(binding, protocol.AtaDiskPagedMaxBytes)
		if diskErr != nil {
			return empty, diskErr
		}
		if disk.Size != req.ATADisk.Size {
			return empty, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "hard-disk image size differs from the staged image", Phase: "admission"}
		}
		ataControl, ok := r.control.(protocol2HdmiPrShellAtaControl)
		if !ok {
			return empty, unsupportedOperationError()
		}
		response, status, err = ataControl.HdmiPrShellWithDisk(ctx, req, disk)
	} else {
		response, status, err = control.HdmiPrShell(ctx, req)
	}
	if req.Action != "status" {
		r.noteDispatch("hdmi_pr_shell_"+req.Action, err == nil)
	}
	if err != nil {
		return empty, unavailableError()
	}
	if !response.OK || response.Error != nil {
		return status, mapProtocol2Error(response.Error)
	}
	if !status.Valid() {
		return empty, unavailableError()
	}
	return status, nil
}
