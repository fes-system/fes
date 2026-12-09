package misterruntime

import (
	"context"
	"encoding/json"

	"github.com/fes-system/fes/sources/software/protocol"
)

type protocol2CpuHdmiControl interface {
	protocol2StatusControl
	CpuHdmi(context.Context, protocol.CpuHdmiRequest) (Protocol2Response, protocol.CpuHdmiStatus, error)
}

func (c *Client) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest) (Protocol2Response, protocol.CpuHdmiStatus, error) {
	var status protocol.CpuHdmiStatus
	if !req.Valid() {
		return Protocol2Response{}, status, errInvalidRuntimeRequest
	}
	var payload any
	if req.Action == "start" {
		payload = struct {
			Protocol  int    `json:"protocol"`
			Operation string `json:"operation"`
			Mode      string `json:"mode,omitempty"`
			Scale     string `json:"scale,omitempty"`
			CRT       string `json:"crt,omitempty"`
			Stripes   uint32 `json:"stripes,omitempty"`
			CPU       *int   `json:"cpu,omitempty"`
			Realtime  *bool  `json:"realtime,omitempty"`
			PollUS    uint32 `json:"poll_us,omitempty"`
		}{2, "cpu_hdmi_start", req.Mode, req.Scale, req.CRT, req.Stripes, req.CPU, req.Realtime, req.PollUS}
	} else {
		payload = struct {
			Protocol  int    `json:"protocol"`
			Operation string `json:"operation"`
		}{2, "cpu_hdmi_" + req.Action}
	}
	line, _, err := c.callRawTracked(ctx, payload)
	if err != nil {
		return Protocol2Response{}, status, err
	}
	return decodeCpuHdmiResponse(line)
}

func decodeCpuHdmiResponse(line []byte) (Protocol2Response, protocol.CpuHdmiStatus, error) {
	var envelope map[string]json.RawMessage
	var status protocol.CpuHdmiStatus
	if rejectDuplicateJSONNames(line) != nil || json.Unmarshal(line, &envelope) != nil {
		return Protocol2Response{}, status, errInvalidRuntimeResponse
	}
	rawStatus, hasStatus := envelope["cpu_hdmi"]
	if hasStatus {
		if json.Unmarshal(rawStatus, &status) != nil {
			return Protocol2Response{}, protocol.CpuHdmiStatus{}, errInvalidRuntimeResponse
		}
		delete(envelope, "cpu_hdmi")
	}
	base, err := json.Marshal(envelope)
	if err != nil {
		return Protocol2Response{}, protocol.CpuHdmiStatus{}, err
	}
	response, err := decodeProtocol2Response(base)
	if err != nil {
		return Protocol2Response{}, protocol.CpuHdmiStatus{}, err
	}
	if response.OK && (!hasStatus || !status.Valid()) {
		return Protocol2Response{}, protocol.CpuHdmiStatus{}, errInvalidRuntimeResponse
	}
	return response, status, nil
}

func cpuHdmiResponseMatches(response Protocol2Response, b protocol.DevelopmentMediaBinding) bool {
	if !response.OK || response.Error != nil || response.State != "running_development" || response.Execution != "development" || response.ActivePackage == nil || response.Generation == nil {
		return false
	}
	p := response.ActivePackage
	activation := activationFromProtocol2(p.PackageID, p.Descriptor, response)
	return b.MatchesCpuHdmi(protocol.Status{State: protocol.StateActive, Development: true, CorePackage: corePackageStatus(activation)})
}

func (r *Runtime) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, b protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	var empty protocol.CpuHdmiStatus
	if !b.Valid() || b.Stream || !req.Valid() {
		return empty, protocol.CpuHdmiRequestError()
	}
	control, ok := r.control.(protocol2CpuHdmiControl)
	if !ok {
		return empty, unsupportedOperationError()
	}
	before, err := control.Protocol2Status(ctx)
	if err != nil {
		return empty, unavailableError()
	}
	if !cpuHdmiResponseMatches(before, b) {
		return empty, protocol.CpuHdmiIdentityError()
	}
	r.computerMu.Lock()
	defer r.computerMu.Unlock()
	response, status, err := control.CpuHdmi(ctx, req)
	r.noteDispatch("cpu_hdmi_"+req.Action, err == nil)
	if err != nil {
		return empty, unavailableError()
	}
	if !response.OK || response.Error != nil {
		return empty, mapProtocol2Error(response.Error)
	}
	if !cpuHdmiResponseMatches(response, b) || !status.Valid() {
		return empty, unavailableError()
	}
	return status, nil
}
