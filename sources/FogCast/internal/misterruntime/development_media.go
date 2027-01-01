package misterruntime

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (c *Client) LoadMedia(ctx context.Context, path string) (Protocol2Response, error) {
	if !validRuntimePath(path) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	line, _, err := c.callRawTracked(ctx, struct {
		Protocol  int    `json:"protocol"`
		Operation string `json:"operation"`
		Path      string `json:"path"`
	}{2, "load_media", path})
	if err != nil {
		return Protocol2Response{}, err
	}
	response, err := decodeProtocol2Response(line)
	if err == nil && (response.InspectedPackage != nil || response.CoreData != nil) {
		err = errInvalidRuntimeResponse
	}
	return response, err
}

type protocol2MediaControl interface {
	protocol2StatusControl
	LoadMedia(context.Context, string) (Protocol2Response, error)
}

type protocol2MediaStreamControl interface {
	LoadMediaStream(context.Context, string, protocol.DevelopmentMediaBinding, uint32) (Protocol2Response, error)
}

func (c *Client) LoadMediaStream(ctx context.Context, path string, b protocol.DevelopmentMediaBinding, size uint32) (Protocol2Response, error) {
	if !validRuntimePath(path) || !b.Valid() || size < 1 || int64(size) > b.StreamTransportLimit() {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	root := ""
	if b.GameID != "" {
		root = MediaDataRoot
	}
	line, _, err := c.callRawTracked(ctx, struct {
		Protocol           int    `json:"protocol"`
		Operation          string `json:"operation"`
		Path               string `json:"path"`
		ExpectedPackageID  string `json:"expected_package_id"`
		ExpectedGeneration uint64 `json:"expected_generation"`
		Size               uint32 `json:"size"`
		DataRoot           string `json:"data_root,omitempty"`
		GameID             string `json:"game_id,omitempty"`
		BaseMediaID        string `json:"base_media_id,omitempty"`
		Extension          string `json:"extension,omitempty"`
	}{2, "load_media_stream", path, b.PackageID, b.Generation, size, root, b.GameID, b.BaseMediaID, b.Extension})
	if err != nil {
		return Protocol2Response{}, err
	}
	response, err := decodeProtocol2Response(line)
	if err == nil && (response.InspectedPackage != nil || response.CoreData != nil) {
		err = errInvalidRuntimeResponse
	}
	return response, err
}

func mediaResponseMatches(response Protocol2Response, b protocol.DevelopmentMediaBinding) bool {
	if !response.OK || response.Error != nil || response.State != "running_development" || response.Execution != "development" || response.ActivePackage == nil || response.Generation == nil {
		return false
	}
	p := response.ActivePackage
	activation := activationFromProtocol2(p.PackageID, p.Descriptor, response)
	return b.Matches(protocol.Status{State: protocol.StateActive, Development: true, CorePackage: corePackageStatus(activation)})
}

// LoadDevelopmentMedia runs under the target coordinator's existing lifecycle
// admission. Only this adapter supplies a local path; callers supply raw bytes.
func (r *Runtime) LoadDevelopmentMedia(ctx context.Context, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (apiErr *protocol.APIError) {
	return r.LoadDevelopmentMediaOwned(ctx, ctx, size, body, b)
}

func (r *Runtime) LoadDevelopmentMediaOwned(ctx, owner context.Context, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (apiErr *protocol.APIError) {
	if !b.Valid() {
		return protocol.DevelopmentMediaRequestError()
	}
	if b.Stream {
		if size < 1 || size > b.StreamTransportLimit() || (body == nil && !b.Staged) {
			return protocol.DevelopmentMediaRequestError()
		}
	} else {
		data, err := protocol.ReadDevelopmentMedia(size, body)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	if ctx.Err() != nil {
		return &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "media upload cancelled", Phase: "admission", Cause: ctx.Err()}
	}
	control, ok := r.control.(protocol2MediaControl)
	if !ok {
		return unsupportedOperationError()
	}
	// Keyboard posters bypass coordinator admission. Keep them off the busy
	// runtime until transfer and restoration of held keys have completed.
	if err := r.lockComputer(ctx); err != nil {
		return &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "media upload cancelled before dispatch", Phase: "admission", Cause: err}
	}
	defer r.computerMu.Unlock()
	before, err := control.Protocol2Status(ctx)
	if err != nil {
		return unavailableError()
	}
	if !mediaResponseMatches(before, b) || before.RuntimeInstance == nil {
		return protocol.DevelopmentMediaIdentityError()
	}
	instance := *before.RuntimeInstance
	if r.keyboardUncertain != nil || r.keyboardMediaUncertain != nil {
		return &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "keyboard state is unconfirmed; media transfer cannot start", Phase: "input"}
	}
	mediaWitness := localhid.MatrixMediaWitness{RuntimeInstance: instance, PackageID: b.PackageID, Generation: b.Generation}
	if _, err := rand.Read(mediaWitness.Operation[:]); err != nil || mediaWitness.Operation == ([16]byte{}) {
		return &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "keyboard state cannot be tracked; media transfer cannot start", Phase: "input"}
	}
	if b.Stream && (!before.Capabilities.MediaStream.ValidForProfile(before.ActivePackage.Descriptor.Target.ProgrammingProfile) || size < int64(before.Capabilities.MediaStream.MinBytes) || size > int64(before.Capabilities.MediaStream.MaxBytes)) {
		return protocol.DevelopmentMediaRequestError()
	}
	streamControl, streamOK := r.control.(protocol2MediaStreamControl)
	if b.Stream && !streamOK {
		return unsupportedOperationError()
	}
	var path string
	if b.Staged {
		held, ok := r.stagedDisc(b.BaseMediaID)
		if !ok || held != size {
			return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game disc is not staged on the kit", Phase: "admission"}
		}
		path = r.diskImagePath(b.BaseMediaID)
		defer func() {
			// The copy was checked when it was made, so a launch does not read
			// it all again. One that the runtime refuses because it changed on
			// the card goes, so the next launch makes a new one.
			if apiErr != nil && apiErr.Code == protocol.CodeBadRequest && !stagedImageMatches(path, b.BaseMediaID) {
				r.removeDiskImage(b.BaseMediaID)
			}
		}()
	} else {
		dir, err := r.developmentMediaDir(ctx, b.Stream && size > protocol.MaxMediaStreamBytes)
		if err != nil {
			return err
		}
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				var cause error = err
				if apiErr != nil {
					cause = errors.Join(apiErr, err)
				}
				apiErr = &protocol.APIError{Code: protocol.CodeInternal, Message: "development media staging cleanup failed", Phase: "recovery", Cause: cause}
			}
		}()
		path = filepath.Join(dir, "media.bin")
		if err := writeDevelopmentMedia(ctx, path, body, size); err != nil {
			return err
		}
	}
	// Recheck after staging, immediately before the one local mutation.
	before, err = control.Protocol2Status(ctx)
	if err != nil {
		return unavailableError()
	}
	if !mediaResponseMatches(before, b) || before.RuntimeInstance == nil || *before.RuntimeInstance != instance {
		return protocol.DevelopmentMediaIdentityError()
	}
	if b.Stream && (!before.Capabilities.MediaStream.ValidForProfile(before.ActivePackage.Descriptor.Target.ProgrammingProfile) || size < int64(before.Capabilities.MediaStream.MinBytes) || size > int64(before.Capabilities.MediaStream.MaxBytes)) {
		return protocol.DevelopmentMediaRequestError()
	}
	if ctx.Err() != nil {
		return &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "media upload cancelled", Phase: "admission", Cause: ctx.Err()}
	}
	var response Protocol2Response
	operation := "load_media"
	coreID := before.ActivePackage.Descriptor.Core.ID
	shell := before.ActivePackage.Descriptor.Target.ProgrammingProfile == protocol.MisterShellProfile
	var picks coreOptionPicks
	previous := r.activeOptionGame(instance, b)
	switched := previous != "" && previous != b.GameID
	if b.Stream {
		var cancel context.CancelFunc
		// The daemon media worker owns up to 120s; leave time for its reply
		// and recovery before releasing this adapter's lifecycle admission.
		ctx, cancel = context.WithTimeout(owner, 135*time.Second)
		defer cancel()
		operation = "load_media_stream"
		if shell {
			picks = r.optionPicks(coreID, b.GameID)
			r.applySavedCoreOptions(ctx, coreID, instance, b, picks, switched, false)
		}
		response, err = streamControl.LoadMediaStream(ctx, path, b, uint32(size))
	} else {
		response, err = control.LoadMedia(ctx, path)
	}
	r.noteDispatch(operation, err == nil)
	if err != nil {
		return &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "media delivery is unconfirmed; inspect the session before retrying", Phase: "transfer"}
	}
	if !response.OK || response.Error != nil {
		// A refused FileIO transfer leaves the prior title bound. Undo
		// its pre-transfer option changes while that generation still owns
		// the port. Never issue follow-up writes for an unconfirmed transfer.
		if shell && b.Stream && previous != b.GameID && (switched || len(picks.game) != 0) {
			r.applySavedCoreOptions(ctx, coreID, instance, b, r.optionPicks(coreID, previous), true, false)
		}
		return mapProtocol2Error(response.Error)
	}
	if !mediaResponseMatches(response, b) || response.RuntimeInstance == nil || *response.RuntimeInstance != instance {
		return unavailableError()
	}
	if b.Stream && shell {
		r.optionGame = coreOptionGame{instance: instance, packageID: b.PackageID, generation: b.Generation, gameID: b.GameID}
		r.applySavedCoreOptions(ctx, coreID, instance, b, picks, switched, true)
	} else {
		r.optionGame = coreOptionGame{}
	}
	for _, contract := range response.Capabilities.ActiveInterfaces {
		if contract.ID == "fes.keyboard" && contract.Major == 1 && contract.Minor == 0 {
			matrix := uint64(0xffffffffff)
			if r.keyboardInstance == instance && r.keyboardPackageID == b.PackageID && r.keyboardGeneration == b.Generation {
				matrix = r.keyboardMatrix
			}
			if err := r.setKeyboardLocked(ctx, instance, b.PackageID, b.Generation, matrix, nil, &mediaWitness); err != nil {
				return &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "media loaded but keyboard restoration failed", Phase: "input"}
			}
			break
		}
	}
	return nil
}

// developmentMediaDir makes a private directory for one media transfer. A
// disc needs the verified data storage, as it doesn't fit in memory.
func (r *Runtime) developmentMediaDir(ctx context.Context, disc bool) (string, *protocol.APIError) {
	stageRoot := os.TempDir()
	if disc {
		if r.discStaging == nil {
			return "", unavailableError()
		}
		var err error
		stageRoot, err = r.discStaging(ctx)
		if err != nil {
			return "", &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "disc staging needs mounted FESDATA3 storage", Phase: "admission", Cause: err}
		}
		if err := os.MkdirAll(stageRoot, 0700); err != nil {
			return "", unavailableError()
		}
	}
	root, err := filepath.Abs(stageRoot)
	if err != nil {
		return "", unavailableError()
	}
	dir, err := os.MkdirTemp(root, "fogcast-development-media-")
	if err != nil {
		return "", unavailableError()
	}
	return dir, nil
}

func writeDevelopmentMedia(ctx context.Context, path string, body io.Reader, size int64) *protocol.APIError {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return unavailableError()
	}
	writeErr := stageMediaStream(ctx, file, body, size)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil || ctx.Err() != nil {
		return &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "media staging failed", Phase: "admission", Cause: errors.Join(writeErr, closeErr, ctx.Err())}
	}
	return nil
}

func stageMediaStream(ctx context.Context, dst io.Writer, src io.Reader, size int64) error {
	buf := make([]byte, 32<<10)
	remaining := size
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := src.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
			remaining -= int64(n)
		}
		if err != nil {
			if err == io.EOF && remaining == 0 {
				break
			}
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var extra [1]byte
	n, err := src.Read(extra[:])
	if err != nil && err != io.EOF {
		return err
	}
	if n != 0 || err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return ctx.Err()
}
