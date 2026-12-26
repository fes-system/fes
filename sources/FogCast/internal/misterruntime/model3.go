package misterruntime

import (
	"context"
	"os"

	"github.com/fes-system/fes/sources/software/protocol"
)

type model3Control interface {
	LoadModel3Core(context.Context, string, string, string, string, string) (Protocol2Response, error)
}

func (r *Runtime) resolveModel3Image(sha string) (string, *protocol.APIError) {
	size, ok := r.stagedDiskImage(sha)
	if !ok || !protocol.AdmitModel3Size(size) {
		return "", &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Model 3 image is missing or has an invalid size", Phase: "admission"}
	}
	path := r.diskImagePath(sha)
	if !stagedImageMatches(path, sha) {
		_ = os.Remove(path)
		return "", &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "staged Model 3 image was corrupt and removed", Phase: "admission"}
	}
	return path, nil
}

// LoadModel3Core uses only agent-resolved paths. The runtime validates the
// FESM3R1 header, loads Bank B while guest_hold is asserted, starts the guest
// after FesGpCoreDriver::Start releases exec_hold, and persists EEPROM and
// Backup RAM under dataRoot when gameID is provided.
func (client *Client) LoadModel3Core(ctx context.Context, path, id, image, dataRoot, gameID string) (Protocol2Response, error) {
	if !validRuntimePath(path) || !validRuntimePath(image) || !protocol2Hex64.MatchString(id) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	if dataRoot != "" && !validRuntimePath(dataRoot) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	if gameID != "" && !protocol.ValidMediaGameID(gameID) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	req := struct {
		Protocol    int    `json:"protocol"`
		Operation   string `json:"operation"`
		PackagePath string `json:"package_path"`
		PackageID   string `json:"package_id"`
		ImagePath   string `json:"image_path"`
		DataRoot    string `json:"data_root,omitempty"`
		GameID      string `json:"game_id,omitempty"`
	}{2, "load_model3_core", path, id, image, dataRoot, gameID}
	line, attempted, err := client.callRawTracked(ctx, req)
	if err != nil {
		return Protocol2Response{}, protocol2MutationError{error: err, attempted: attempted}
	}
	resp, err := decodeProtocol2Response(line)
	a := resp.ActivePackage
	if err != nil || resp.InspectedPackage != nil || (resp.OK && (resp.State != "running_development" || resp.Execution != "development" || a == nil || a.PackageID != id || !protocol.DeclaresModel3(a.Descriptor) || a.Composition != nil || a.StaticComposition != nil || a.SlotComposition != nil)) {
		return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeResponse, attempted: true}
	}
	return resp, nil
}
