package misterruntime

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// discSourceSuffix names the file beside a staged game disc that holds the
// key of the disc it was made from.
const discSourceSuffix = ".source"

func discSourcePath(image string) string { return image + discSourceSuffix }

func discSourceError() *protocol.APIError {
	return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disc source is invalid", Phase: "request"}
}

// DiscImage reports the staged disc made from source, and marks it recently
// used.
func (r *Runtime) DiscImage(ctx context.Context, source string) (protocol.DiskImageStatus, *protocol.APIError) {
	if r.diskImageRoot == "" {
		return protocol.DiskImageStatus{}, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(source) {
		return protocol.DiskImageStatus{}, discSourceError()
	}
	paths, err := filepath.Glob(filepath.Join(r.diskImageRoot, "*.img"+discSourceSuffix))
	if err != nil {
		return protocol.DiskImageStatus{}, diskImageStorageError()
	}
	for _, path := range paths {
		held, err := os.ReadFile(path)
		if err != nil || string(held) != source {
			continue
		}
		image := strings.TrimSuffix(path, discSourceSuffix)
		sha := strings.TrimSuffix(filepath.Base(image), ".img")
		size, ok := r.stagedDisc(sha)
		if !ok {
			continue
		}
		now := time.Now()
		_ = os.Chtimes(image, now, now)
		r.noteDiskImage(sha)
		return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
	}
	return protocol.DiskImageStatus{}, nil
}

// StageDiscImage writes a game disc and names it by the digest of what it
// wrote. The host compares that with the digest of what it sent.
func (r *Runtime) StageDiscImage(ctx context.Context, source string, size int64, body io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	if r.diskImageRoot == "" {
		return protocol.DiskImageStatus{}, unsupportedOperationError()
	}
	if !protocol2Hex64.MatchString(source) || !protocol.AdmitDiscImageSize(size) || body == nil {
		return protocol.DiskImageStatus{}, discSourceError()
	}
	status, apiErr := r.stageImage(ctx, "", size, body)
	if apiErr != nil {
		return status, apiErr
	}
	if err := os.WriteFile(discSourcePath(r.diskImagePath(status.SHA256)), []byte(source), 0o600); err != nil {
		return protocol.DiskImageStatus{}, diskImageWriteError(err)
	}
	return status, nil
}

// stagedDisc reports the size of the staged game disc sha.
func (r *Runtime) stagedDisc(sha string) (int64, bool) {
	if r.diskImageRoot == "" || !protocol2Hex64.MatchString(sha) {
		return 0, false
	}
	info, err := os.Lstat(r.diskImagePath(sha))
	if err != nil || !info.Mode().IsRegular() || !protocol.AdmitDiscImageSize(info.Size()) {
		return 0, false
	}
	return info.Size(), true
}
