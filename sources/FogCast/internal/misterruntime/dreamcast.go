package misterruntime

import (
	"context"
	"os"

	"github.com/fes-system/fes/sources/software/protocol"
)

type dreamcastControl interface {
	LoadDreamcastCore(context.Context, string, string, string) (Protocol2Response, error)
}

func (r *Runtime) resolveDreamcastImage(sha string) (string, *protocol.APIError) {
	size, ok := r.stagedDiskImage(sha)
	if !ok || !protocol.AdmitDreamcastSize(size) {
		return "", &protocol.APIError{Code: protocol.CodeBadRequest, Message: "Dreamcast image is missing or has an invalid size", Phase: "admission"}
	}
	path := r.diskImagePath(sha)
	if !stagedImageMatches(path, sha) {
		_ = os.Remove(path)
		return "", &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "staged Dreamcast image was corrupt and removed", Phase: "admission"}
	}
	return path, nil
}

// LoadDreamcastCore uses only agent-resolved paths. The GD-ROM worker retains
// its read-only file and services sectors until this generation retires.
func (client *Client) LoadDreamcastCore(ctx context.Context, path, id, image string) (Protocol2Response, error) {
	if !validRuntimePath(path) || !validRuntimePath(image) || !protocol2Hex64.MatchString(id) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	line, attempted, err := client.callRawTracked(ctx, struct {
		Protocol    int    `json:"protocol"`
		Operation   string `json:"operation"`
		PackagePath string `json:"package_path"`
		PackageID   string `json:"package_id"`
		ImagePath   string `json:"image_path"`
	}{2, "load_dreamcast_core", path, id, image})
	if err != nil {
		return Protocol2Response{}, protocol2MutationError{error: err, attempted: attempted}
	}
	resp, err := decodeProtocol2Response(line)
	a := resp.ActivePackage
	if err != nil || resp.InspectedPackage != nil || (resp.OK && (resp.State != "running_development" || resp.Execution != "development" || a == nil || a.PackageID != id || !protocol.DeclaresDreamcast(a.Descriptor) || a.Composition != nil || a.StaticComposition != nil || a.SlotComposition != nil)) {
		return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeResponse, attempted: true}
	}
	return resp, nil
}
