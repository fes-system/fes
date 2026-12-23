// SPDX-License-Identifier: GPL-3.0-or-later

package bootconfig

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

const (
	FSCheckReqPath     = "FES/FSCK.REQ"
	FSCheckLogPath     = "FES/FSCK.LOG"
	FSCheckReqMaxBytes = 256
	FSCheckLogMaxBytes = 8192
	FSCheckTargetFAT   = "fat"
	FSCheckTargetAll   = "all"
)

// ErrInvalidFSCheckReq indicates malformed or inconsistent FES/FSCK.REQ contents.
var ErrInvalidFSCheckReq = errors.New("bootconfig: invalid fsck request")

// FSCheckRequest describes a one-shot offline storage repair scheduled in FES/FSCK.REQ.
type FSCheckRequest struct {
	Target string `json:"target"`
	Return string `json:"return"`
}

// ValidFSCheckTarget reports whether target is a supported offline repair scope.
func ValidFSCheckTarget(target string) bool {
	return target == FSCheckTargetFAT || target == FSCheckTargetAll
}

// ParseFSCheckRequest decodes raw FES/FSCK.REQ bytes using strict format=1 validation.
func ParseFSCheckRequest(raw []byte) (FSCheckRequest, error) {
	if len(raw) == 0 || len(raw) > FSCheckReqMaxBytes {
		return FSCheckRequest{}, fmt.Errorf("%w: length %d outside [1, %d]", ErrInvalidFSCheckReq, len(raw), FSCheckReqMaxBytes)
	}
	for i, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\r' && b != '\n') || b >= 0x7f {
			return FSCheckRequest{}, fmt.Errorf("%w: non-ASCII byte at offset %d", ErrInvalidFSCheckReq, i)
		}
	}
	var req FSCheckRequest
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			return FSCheckRequest{}, fmt.Errorf("%w: malformed line %q", ErrInvalidFSCheckReq, trimmed)
		}
		key := strings.TrimSpace(trimmed[:eq])
		val := strings.TrimSpace(trimmed[eq+1:])
		if seen[key] {
			return FSCheckRequest{}, fmt.Errorf("%w: duplicate key %q", ErrInvalidFSCheckReq, key)
		}
		seen[key] = true
		switch key {
		case "format":
			if val != "1" {
				return FSCheckRequest{}, fmt.Errorf("%w: unsupported format %q", ErrInvalidFSCheckReq, val)
			}
		case "target":
			if !ValidFSCheckTarget(val) {
				return FSCheckRequest{}, fmt.Errorf("%w: invalid target %q", ErrInvalidFSCheckReq, val)
			}
			req.Target = val
		case "return":
			if !ValidTarget(val) {
				return FSCheckRequest{}, fmt.Errorf("%w: invalid return target %q", ErrInvalidFSCheckReq, val)
			}
			req.Return = val
		default:
			return FSCheckRequest{}, fmt.Errorf("%w: unknown key %q", ErrInvalidFSCheckReq, key)
		}
	}
	if !seen["format"] || !seen["target"] || !seen["return"] {
		return FSCheckRequest{}, fmt.Errorf("%w: missing required format, target, or return key", ErrInvalidFSCheckReq)
	}
	return req, nil
}

// EncodeFSCheckRequest renders canonical FES/FSCK.REQ text.
func EncodeFSCheckRequest(req FSCheckRequest) ([]byte, error) {
	if !ValidFSCheckTarget(req.Target) {
		return nil, fmt.Errorf("%w: invalid target %q", ErrInvalidFSCheckReq, req.Target)
	}
	if !ValidTarget(req.Return) {
		return nil, fmt.Errorf("%w: invalid return target %q", ErrInvalidFSCheckReq, req.Return)
	}
	encoded := fmt.Sprintf("format=1\ntarget=%s\nreturn=%s\n", req.Target, req.Return)
	if len(encoded) > FSCheckReqMaxBytes {
		return nil, fmt.Errorf("%w: encoded request exceeds %d bytes", ErrInvalidFSCheckReq, FSCheckReqMaxBytes)
	}
	return []byte(encoded), nil
}

// LoadFSCheckRequest reads and validates FES/FSCK.REQ from fsys.
// The boolean result reports whether FES/FSCK.REQ exists on fsys.
func LoadFSCheckRequest(fsys fs.FS) (FSCheckRequest, bool, error) {
	if fsys == nil {
		return FSCheckRequest{}, false, fmt.Errorf("%w: nil filesystem", ErrInvalidFSCheckReq)
	}
	f, err := fsys.Open(FSCheckReqPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return FSCheckRequest{}, false, nil
		}
		return FSCheckRequest{}, true, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, FSCheckReqMaxBytes+1))
	if err != nil {
		return FSCheckRequest{}, true, err
	}
	if len(raw) > FSCheckReqMaxBytes {
		return FSCheckRequest{}, true, fmt.Errorf("%w: request exceeds %d bytes", ErrInvalidFSCheckReq, FSCheckReqMaxBytes)
	}
	req, err := ParseFSCheckRequest(raw)
	if err != nil {
		return FSCheckRequest{}, true, err
	}
	return req, true, nil
}

// SaveFSCheckRequest writes canonical FES/FSCK.REQ bytes to fsys.
func SaveFSCheckRequest(ctx context.Context, fsys WritableFS, req FSCheckRequest) error {
	if ctx == nil || fsys == nil {
		return fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := EncodeFSCheckRequest(req)
	if err != nil {
		return err
	}
	return writeFESFile(ctx, fsys, FSCheckReqPath, raw)
}

// ClearFSCheckRequest removes FES/FSCK.REQ from fsys if present.
func ClearFSCheckRequest(ctx context.Context, fsys TrialFS) (bool, error) {
	if ctx == nil || fsys == nil {
		return false, fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	err := fsys.RemoveFile(ctx, FSCheckReqPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// LoadFSCheckLog reads up to FSCheckLogMaxBytes from FES/FSCK.LOG.
// The boolean result reports whether FES/FSCK.LOG exists on fsys.
func LoadFSCheckLog(fsys fs.FS) (string, bool, error) {
	if fsys == nil {
		return "", false, fmt.Errorf("bootconfig: nil filesystem")
	}
	f, err := fsys.Open(FSCheckLogPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", true, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, FSCheckLogMaxBytes))
	if err != nil {
		return "", true, err
	}
	return string(raw), true, nil
}

// SaveFSCheckLog sanitizes and writes text (bounded to FSCheckLogMaxBytes) to FES/FSCK.LOG.
func SaveFSCheckLog(ctx context.Context, fsys WritableFS, text string) error {
	if ctx == nil || fsys == nil {
		return fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw := sanitizeBoundedLog(text, FSCheckLogMaxBytes)
	return writeFESFile(ctx, fsys, FSCheckLogPath, raw)
}

func writeFESFile(ctx context.Context, fsys WritableFS, path string, raw []byte) error {
	f, err := fsys.Open(path)
	if err == nil {
		_ = f.Close()
		return fsys.ReplaceFile(ctx, path, raw)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := fsys.MkdirAll(ctx, "FES"); err != nil {
		return err
	}
	return fsys.CreateFile(ctx, path, raw)
}

func sanitizeBoundedLog(text string, maxBytes int) []byte {
	var b strings.Builder
	b.Grow(min(len(text)+1, maxBytes))
	limit := maxBytes - 1 // reserve trailing newline
	for i := 0; i < len(text) && b.Len() < limit; i++ {
		c := text[i]
		if (c >= 0x20 && c < 0x7f) || c == '\n' || c == '\t' {
			b.WriteByte(c)
		} else if c == '\r' {
			continue
		} else {
			b.WriteByte('?')
		}
	}
	out := b.String()
	if out == "" || !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if len(out) > maxBytes {
		out = out[:maxBytes-1] + "\n"
	}
	return []byte(out)
}
