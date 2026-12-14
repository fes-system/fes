package targetclient

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// NativeCapture controls the native writer under an already-held session lease.
// The request connection carries control messages only.
func (c *Client) NativeCapture(ctx context.Context, req protocol.NativeCaptureRequest) (protocol.NativeCaptureResult, error) {
	var result protocol.NativeCaptureResult
	if c == nil || c.kitLease == nil {
		return result, ErrKitLeaseLost
	}
	if !req.Valid() {
		return result, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "invalid native capture request"}
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/session/recording", req, &result); err != nil {
		return protocol.NativeCaptureResult{}, err
	}
	if !result.Matches(req.CaptureID) {
		return protocol.NativeCaptureResult{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "invalid native capture response"}
	}
	return result, nil
}
