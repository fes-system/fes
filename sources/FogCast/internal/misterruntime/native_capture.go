package misterruntime

import (
	"context"
	"encoding/json"
	"net/netip"

	"github.com/fes-system/fes/sources/software/protocol"
)

type nativeCaptureControl interface {
	NativeCapture(context.Context, protocol.NativeCaptureRequest, string, string) (Protocol2Response, protocol.NativeCaptureResult, error)
}

func (client *Client) NativeCapture(ctx context.Context, req protocol.NativeCaptureRequest, address, instance string) (Protocol2Response, protocol.NativeCaptureResult, error) {
	var receipt protocol.NativeCaptureResult
	peer, err := netip.ParseAddr(address)
	if !req.Valid() || !protocol.ValidInputAgentInstance(instance) || (req.Action == "start" && (err != nil || !peer.Is4() || !peer.IsPrivate())) {
		return Protocol2Response{}, receipt, errInvalidRuntimeRequest
	}
	if req.Action != "start" {
		address = ""
	}
	request := struct {
		Protocol        int    `json:"protocol"`
		Operation       string `json:"operation"`
		RuntimeInstance string `json:"runtime_instance"`
		CaptureID       string `json:"capture_id"`
		PackageID       string `json:"package_id"`
		CoreGeneration  uint64 `json:"core_generation"`
		Address         string `json:"address,omitempty"`
		Port            uint16 `json:"port,omitempty"`
		Ticket          string `json:"ticket,omitempty"`
	}{2, "native_capture_" + req.Action, instance, req.CaptureID, req.PackageID, req.CoreGeneration, address, req.Port, req.Ticket}
	line, _, err := client.callRawTracked(ctx, request)
	if err != nil {
		return Protocol2Response{}, receipt, err
	}
	return decodeNativeCaptureResponse(line, req, instance)
}

// These operations alone can append a capture receipt to a protocol-2 status.
func decodeNativeCaptureResponse(line []byte, req protocol.NativeCaptureRequest, instance string) (Protocol2Response, protocol.NativeCaptureResult, error) {
	var envelope map[string]json.RawMessage
	var receipt protocol.NativeCaptureResult
	if rejectDuplicateJSONNames(line) != nil || json.Unmarshal(line, &envelope) != nil {
		return Protocol2Response{}, receipt, errInvalidRuntimeResponse
	}
	for key, field := range map[string]*string{"capture_id": &receipt.CaptureID, "capture_state": &receipt.CaptureState, "capture_error": &receipt.CaptureError} {
		if raw, ok := envelope[key]; ok {
			if json.Unmarshal(raw, field) != nil || *field == "" {
				return Protocol2Response{}, receipt, errInvalidRuntimeResponse
			}
			delete(envelope, key)
		}
	}
	base, err := json.Marshal(envelope)
	if err != nil {
		return Protocol2Response{}, receipt, err
	}
	response, err := decodeProtocol2Response(base)
	if err != nil {
		return Protocol2Response{}, receipt, err
	}
	if response.OK {
		if !receipt.Matches(req.CaptureID) || response.RuntimeInstance == nil || *response.RuntimeInstance != instance ||
			response.Generation == nil || *response.Generation != req.CoreGeneration || response.ActivePackage == nil ||
			response.ActivePackage.PackageID != req.PackageID || response.State != "running_development" {
			return Protocol2Response{}, receipt, errInvalidRuntimeResponse
		}
	} else if receipt != (protocol.NativeCaptureResult{}) {
		return Protocol2Response{}, receipt, errInvalidRuntimeResponse
	}
	return response, receipt, nil
}

func (r *Runtime) NativeCapture(ctx context.Context, req protocol.NativeCaptureRequest, address, instance string) (protocol.NativeCaptureResult, *protocol.APIError) {
	control, ok := r.control.(nativeCaptureControl)
	if !ok {
		return protocol.NativeCaptureResult{}, unsupportedOperationError()
	}
	response, receipt, err := control.NativeCapture(ctx, req, address, instance)
	if err != nil {
		return protocol.NativeCaptureResult{}, unavailableError()
	}
	if !response.OK {
		return protocol.NativeCaptureResult{}, mapProtocol2Error(response.Error)
	}
	return receipt, nil
}
