// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"fmt"
	"io"

	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"golang.org/x/sys/unix"
)

const sealedMemfdSeals = unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE | unix.F_SEAL_SEAL

// SetAudioTap installs or replaces the Engine's AudioCapturer safely under e.mu.
func (e *Engine) SetAudioTap(tap AudioCapturer) {
	e.mu.Lock()
	e.cfg.AudioTap = tap
	e.mu.Unlock()
}

// ReadAudioCapturePCM reads stereo s16le samples from the active MiSTer shell
// audio capture FIFO without blocking Stop() or racing shell teardown.
func (e *Engine) ReadAudioCapturePCM(dst []int16, clearFirst bool) (int, prshell.AudioCaptureStatus) {
	if !e.mu.TryLock() {
		return 0, prshell.AudioCaptureBusy
	}
	defer e.mu.Unlock()
	if e.shell == nil {
		return 0, prshell.AudioCaptureUnavailable
	}
	return e.shell.ReadAudioCapturePCM(dst, clearFirst)
}

// ActiveCoreMeta returns the active core's ID, package ID, and generation for
// audiotap chunk metadata.
func (e *Engine) ActiveCoreMeta() (coreID, packageID string, generation uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activePackage != nil {
		coreID = e.activePackage.Descriptor.Core.ID
		packageID = e.activePackage.PackageID
	}
	return coreID, packageID, e.generation
}

// CaptureAudio captures one bounded 48 kHz stereo s16le audio chunk and
// returns its Protocol-2 metadata response alongside the raw PCM payload.
func (e *Engine) CaptureAudio(ctx context.Context, req Request) (Response, []byte) {
	e.mu.Lock()
	tap := e.cfg.AudioTap
	e.mu.Unlock()
	if tap == nil {
		return e.errorResponse("unsupported_interface", "audio capture is unavailable", "capture"), nil
	}
	chunk, apiErr := tap.CaptureAudio(ctx, req.AfterSeq)
	if apiErr != nil {
		return e.errorResponse(string(apiErr.Code), apiErr.Message, apiErr.Phase), nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.AudioCapture = &AudioCapture{
		Source:        chunk.Meta.Source,
		SampleRate:    chunk.Meta.SampleRate,
		Channels:      chunk.Meta.Channels,
		SampleFormat:  chunk.Meta.SampleFormat,
		Frames:        chunk.Meta.Frames,
		ByteCount:     len(chunk.Data),
		FirstSequence: chunk.Meta.FirstSequence,
		Sequence:      chunk.Meta.Sequence,
		MonotonicNS:   chunk.Meta.MonotonicNS,
	}
	return resp, chunk.Data
}

// SaveMedia reads the active core's backup RAM via ShellSession.ReadBackup and
// persists it through Config.SaveBackup, updating Capabilities.MediaUnits.
func (e *Engine) SaveMedia(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "media_data"); err != nil {
		return e.snapshotLocked(err)
	}
	if e.cfg.SaveBackup == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "unsupported_interface",
			Message: "media has no library data binding",
			Phase:   "compatibility",
		})
	}
	data, err := e.shell.ReadBackup(ctx)
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "io_failed",
			Message: fmt.Sprintf("read backup: %v", err),
			Phase:   "save",
		})
	}
	coreID := e.activePackage.Descriptor.Core.ID
	pkgID := e.activePackage.PackageID
	gen := e.generation
	status, saveErr := e.cfg.SaveBackup(ctx, coreID, pkgID, gen, req.Unit, data)
	if saveErr != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "save_failed",
			Message: fmt.Sprintf("save backup: %v", saveErr),
			Phase:   "save",
		})
	}
	updated := false
	for i := range e.mediaUnits {
		if e.mediaUnits[i].Unit == status.Unit {
			e.mediaUnits[i] = status
			updated = true
			break
		}
	}
	if !updated {
		e.mediaUnits = append(e.mediaUnits, status)
	}
	return e.snapshotLocked(nil)
}

func createSealedMemfd(name string, payload []byte) (int, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return -1, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = unix.Close(fd)
		}
	}()
	written := 0
	for written < len(payload) {
		n, wErr := unix.Write(fd, payload[written:])
		if wErr != nil {
			return -1, wErr
		}
		written += n
	}
	if _, err := unix.Seek(fd, 0, io.SeekStart); err != nil {
		return -1, err
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, sealedMemfdSeals); err != nil {
		return -1, err
	}
	ok = true
	return fd, nil
}
