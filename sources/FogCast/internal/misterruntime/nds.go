// SPDX-License-Identifier: GPL-3.0-or-later
package misterruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"slices"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/protocol"
)

// NDSLaunchFiles names files resolved by a trusted local launcher. DataRoot
// and GameID together select persistent backup. Omit both for volatile saves.
type NDSLaunchFiles struct {
	ImagePath    string `json:"image_path"`
	SaveBytes    uint32 `json:"save_bytes"`
	FirmwarePath string `json:"firmware_path,omitempty"`
	BIOS7Path    string `json:"bios7_path,omitempty"`
	BIOS9Path    string `json:"bios9_path,omitempty"`
	DataRoot     string `json:"data_root,omitempty"`
	GameID       string `json:"game_id,omitempty"`
}

func (f NDSLaunchFiles) valid() bool {
	if !protocol.ValidNDSSaveBytes(f.SaveBytes) {
		return false
	}
	if f.ImagePath == "" || (f.BIOS7Path == "") != (f.BIOS9Path == "") ||
		(f.DataRoot == "") != (f.GameID == "") || (f.GameID != "" && !protocol.ValidMediaGameID(f.GameID)) {
		return false
	}
	for _, path := range []string{f.ImagePath, f.FirmwarePath, f.BIOS7Path, f.BIOS9Path, f.DataRoot} {
		if path != "" && (!utf8.ValidString(path) || !validRuntimePath(path)) {
			return false
		}
	}
	return true
}

// LoadNDSCore launches one prepared local card. The runtime admits the image
// and system files and owns the save through stop or replacement.
func (client *Client) LoadNDSCore(ctx context.Context, path, id string, files NDSLaunchFiles) (Protocol2Response, error) {
	if !utf8.ValidString(path) || !validRuntimePath(path) || !protocol2Hex64.MatchString(id) || !files.valid() {
		return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeRequest}
	}
	req := struct {
		Protocol    int    `json:"protocol"`
		Operation   string `json:"operation"`
		PackagePath string `json:"package_path"`
		PackageID   string `json:"package_id"`
		NDSLaunchFiles
	}{2, "load_nds_core", path, id, files}
	// JSON escaping can push several individually valid paths past the
	// daemon's line limit. Check the actual wire bytes before dialing.
	payload, err := json.Marshal(req)
	if err != nil || len(payload)+1 > MaximumLineBytes {
		return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeRequest}
	}
	resp, err := client.ndsMutation(ctx, json.RawMessage(payload), id, nil)
	if err == nil && resp.OK {
		mode := "volatile"
		if files.DataRoot != "" {
			mode = "persistent"
		}
		if resp.ActivePackage.PersistenceMode != mode {
			return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeResponse, attempted: true}
		}
	}
	return resp, err
}

// SetNDSTouch sends a stylus position in physical 1280x720 HDMI pixels.
// Release with (0, 0, false) using the same identity as the press.
func (client *Client) SetNDSTouch(ctx context.Context, target protocol.RuntimeInputIdentity, x, y int, down bool) (Protocol2Response, error) {
	if target.Kind != protocol.RuntimeInputDescribed || target.Validate() != nil ||
		x < 0 || x >= 1280 || y < 0 || y >= 720 || (!down && (x != 0 || y != 0)) {
		return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeRequest}
	}
	req := struct {
		Protocol           int    `json:"protocol"`
		Operation          string `json:"operation"`
		RuntimeInstance    string `json:"runtime_instance"`
		PackageID          string `json:"package_id"`
		ExpectedGeneration uint64 `json:"expected_generation"`
		X                  int    `json:"x"`
		Y                  int    `json:"y"`
		Down               bool   `json:"down"`
	}{2, "set_nds_touch", target.RuntimeInstance, target.PackageID, target.Generation, x, y, down}
	return client.ndsMutation(ctx, req, target.PackageID, &target)
}

// A launch establishes a session. An input may only acknowledge that session.
// Preserve explicit daemon failures even when a different core is now active.
func (client *Client) ndsMutation(ctx context.Context, req any, id string, target *protocol.RuntimeInputIdentity) (Protocol2Response, error) {
	line, attempted, err := client.callRawTracked(ctx, req)
	if err != nil {
		return Protocol2Response{}, protocol2MutationError{error: err, attempted: attempted}
	}
	resp, err := decodeProtocol2Response(line)
	invalid := protocol2MutationError{error: errInvalidRuntimeResponse, attempted: true}
	if err != nil || resp.InspectedPackage != nil || resp.CoreData != nil || resp.MediaData != nil {
		return Protocol2Response{}, invalid
	}
	if resp.OK {
		active, session := resp.ActivePackage, runtimeInputIdentity(resp)
		if active == nil || session == nil || session.PackageID != id || (target != nil && *session != *target) ||
			!resp.NDSTouchActive() {
			return Protocol2Response{}, invalid
		}
	}
	return resp, nil
}

type ndsControl interface {
	LoadNDSCore(context.Context, string, string, NDSLaunchFiles) (Protocol2Response, error)
}

func (f NDSLaunchFiles) removeSnapshots() {
	for _, path := range []string{f.ImagePath, f.BIOS7Path, f.BIOS9Path, f.FirmwarePath} {
		if path != "" {
			_ = os.Remove(path)
		}
	}
}

// A large card needs space for a second copy until the loader returns.
// Only evict stale cache entries. Keep the backup headroom even on a hit.
func (r *Runtime) reserveNDS(card protocol.NDSCard, n int64) bool {
	if card.System != (protocol.NDSSystem{}) {
		n += protocol.NDSBIOS7Bytes + protocol.NDSBIOS9Bytes + protocol.NDSFirmwareBytes
	}
	free, ok := diskImageSpace(r.diskImageRoot)
	if !ok {
		return false
	}
	if free >= n+diskImageHeadroom {
		return true
	}
	images := r.otherDiskImages(card.SHA256)
	stale := slices.DeleteFunc(images, func(image stagedImage) bool {
		return image.sha == card.System.BIOS7 || image.sha == card.System.BIOS9 || image.sha == card.System.Firmware
	})
	return r.reserveDiskBytes(stale, n)
}

// Verify all images before dispatch. A failure in a later slot must not
// leave an earlier private snapshot behind.
func (r *Runtime) ndsFiles(ctx context.Context, binding protocol.LibraryMachineBinding) (NDSLaunchFiles, *protocol.APIError) {
	card := binding.NDSCard
	n, ok := r.stagedDiskImage(card.SHA256)
	if !ok || !protocol.AdmitNDSCardSize(n) {
		return NDSLaunchFiles{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "missing or invalid DS card", Phase: "admission"}
	}
	if !r.reserveNDS(*card, n) {
		return NDSLaunchFiles{}, &protocol.APIError{Code: protocol.CodeCacheFull, Message: protocol.DiskImageStorageFullMessage, Phase: "admission"}
	}
	files := NDSLaunchFiles{SaveBytes: card.SaveBytes, DataRoot: CoreDataRoot, GameID: binding.GameID}
	for _, slot := range []struct {
		sha  string
		size int64
		path *string
	}{
		{card.System.BIOS7, protocol.NDSBIOS7Bytes, &files.BIOS7Path},
		{card.System.BIOS9, protocol.NDSBIOS9Bytes, &files.BIOS9Path},
		{card.System.Firmware, protocol.NDSFirmwareBytes, &files.FirmwarePath},
		{card.SHA256, n, &files.ImagePath},
	} {
		if slot.sha == "" {
			continue
		}
		path, err := r.ndsSnapshot(ctx, slot.sha, slot.size)
		if err != nil {
			files.removeSnapshots()
			return NDSLaunchFiles{}, err
		}
		*slot.path = path
	}
	return files, nil
}

// Copy and hash the exact bytes given to the daemon so changing the
// digest cache entry cannot retarget this launch.
func (r *Runtime) ndsSnapshot(ctx context.Context, digest string, size int64) (string, *protocol.APIError) {
	n, ok := r.stagedDiskImage(digest)
	if !ok || n != size {
		return "", &protocol.APIError{Code: protocol.CodeBadRequest, Message: "missing or invalid DS image", Phase: "admission"}
	}
	source, err := os.Open(r.diskImagePath(digest))
	if err != nil {
		return "", diskImageStorageError()
	}
	defer source.Close()
	snapshot, err := os.CreateTemp(r.diskImageRoot, ".nds-*")
	if err != nil {
		return "", diskImageStorageError()
	}
	path := snapshot.Name()
	hash := sha256.New()
	file := &stageWriter{Writer: snapshot, sync: snapshot.Sync, syncEvery: diskImageSyncInterval}
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(&contextReader{ctx: ctx, reader: source}, n+1))
	if err == nil {
		err = snapshot.Sync()
	}
	if err == nil {
		err = protectNDSSnapshot(snapshot)
	}
	closeErr := snapshot.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(path)
		if err != nil {
			return "", diskImageWriteError(err)
		}
		return "", diskImageStorageError()
	}
	if written != n || hex.EncodeToString(hash.Sum(nil)) != digest {
		_ = os.Remove(path)
		r.removeDiskImage(digest)
		return "", &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "staged DS image differs from selection", Phase: "admission"}
	}
	return path, nil
}

// On the DE25 noexec VFAT volume preserve the synthetic owner execute
// bit. A successful chmod alone does not establish a read-only snapshot.
func protectNDSSnapshot(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	mode := 0400 | info.Mode().Perm()&0100
	if err = f.Chmod(mode); err != nil {
		return err
	}
	info, err = f.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm() != mode {
		return os.ErrPermission
	}
	return nil
}

func ndsReady(before *Protocol2Response) bool {
	return before != nil && before.OK && before.Error == nil && before.RuntimeInstance != nil &&
		protocol.ValidInputAgentInstance(*before.RuntimeInstance) && (before.State == "idle" || runtimeInputIdentity(*before) != nil)
}

// NDSTouchActive requires the active DS interfaces and the matching package.
func (r Protocol2Response) NDSTouchActive() bool {
	p := r.ActivePackage
	return p != nil && protocol.DeclaresNDS(p.Descriptor) && protocol.NDSActive(protocol2MediaStatus(*p, r.Capabilities)) &&
		(r.Core == nil || *r.Core == protocol.NDSCore) && p.Composition == nil && p.SlotComposition == nil && p.StaticComposition == nil && p.PartsComposition == nil
}

// SetNDSTouch never retargets a contact or retries uncertain coordinates.
// As for controllers, an already retired session needs no neutral write.
func (r *Runtime) SetNDSTouch(ctx context.Context, target protocol.RuntimeInputIdentity, x, y int, down bool) error {
	control, ok := r.control.(interface {
		SetNDSTouch(context.Context, protocol.RuntimeInputIdentity, int, int, bool) (Protocol2Response, error)
	})
	if !ok {
		return unsupportedOperationError()
	}
	response, err := control.SetNDSTouch(ctx, target, x, y, down)
	if err == nil && !response.OK {
		err = mapProtocol2Error(response.Error)
	}
	if err != nil && !down && x == 0 && y == 0 && target.Kind == protocol.RuntimeInputDescribed && target.Validate() == nil {
		if status, statusErr := r.ControllerStatus(ctx); statusErr == nil && status.OK && status.Error == nil {
			current := runtimeInputIdentity(status)
			if (status.State == "idle" && status.ActivePackage == nil && status.Generation == nil) ||
				(current != nil && *current != target) {
				return nil
			}
		}
	}
	return err
}
