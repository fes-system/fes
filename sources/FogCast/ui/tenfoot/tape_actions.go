package tenfoot

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
)

func (a *App) startTapeArmLocked(path string) {
	if a.tapePickerBusy {
		return
	}
	if a.client == nil {
		a.tapePickerStatus = "host API is unavailable"
		a.status = a.tapePickerStatus
		return
	}
	if !a.sessionMediaOfferedLocked() {
		a.tapePickerStatus = protocol.LiveMediaIdentityError().Message
		a.status = a.tapePickerStatus
		return
	}
	a.tapePickerBusy = true
	a.tapePickerGen++
	gen := a.tapePickerGen
	a.tapePickerStatus = "Inserting media…"
	if a.sessionCartridgeLocked() {
		a.tapePickerStatus = "Changing cartridge…"
	}
	a.status = a.tapePickerStatus
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.doTapeArm(ctx, gen, a.tapePickerSession, path, a.driveManagerLocked())
}

func (a *App) startTapeEjectLocked() {
	if a.tapePickerBusy {
		return
	}
	if a.client == nil {
		a.tapePickerStatus = "host API is unavailable"
		a.status = a.tapePickerStatus
		return
	}
	if !a.sessionMediaOfferedLocked() {
		a.tapePickerStatus = protocol.LiveMediaIdentityError().Message
		a.status = a.tapePickerStatus
		return
	}
	a.tapePickerBusy = true
	a.tapePickerGen++
	gen := a.tapePickerGen
	a.tapePickerStatus = "Ejecting media…"
	a.status = a.tapePickerStatus
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.doTapeEject(ctx, gen, a.tapePickerSession)
}

func (a *App) doTapeArm(ctx context.Context, gen int, prior hostclient.SessionResult, path string, manager *storage.Manager) {
	result, replacementDispatched, err := importAndArmTape(ctx, a.client, prior, path, manager)
	a.finishTapeArm(gen, prior, result, replacementDispatched, err)
}

func (a *App) startStarterTapeArmLocked(tape hostclient.HardwareTape) {
	if a.tapePickerBusy || a.client == nil || !a.sessionMediaOfferedLocked() {
		return
	}
	a.tapePickerBusy = true
	a.tapePickerGen++
	gen, prior := a.tapePickerGen, a.tapePickerSession
	a.tapePickerStatus = "Arming " + tape.Name + "…"
	a.status = a.tapePickerStatus
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		mediaID := tape.MediaID
		if mediaID != "" && (protocol.ValidateDigest(mediaID) != nil || mediaID != tape.SHA256) {
			a.finishTapeArm(gen, prior, hostclient.SessionResult{}, false, fmt.Errorf("invalid saved cassette identity"))
			return
		}
		if mediaID == "" {
			media, err := a.client.ImportZX81Tape(ctx, tape)
			if err != nil {
				a.finishTapeArm(gen, prior, hostclient.SessionResult{}, false, err)
				return
			}
			mediaID = media.MediaID
		}
		var result hostclient.SessionResult
		replacementDispatched := true
		result, err := a.client.ReplaceRemovableMediaForSession(ctx, prior, mediaID, tape.Filename)
		a.finishTapeArm(gen, prior, result, replacementDispatched, err)
	}()
}

func (a *App) finishTapeArm(gen int, prior hostclient.SessionResult, result hostclient.SessionResult, replacementDispatched bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tapePickerGen != gen {
		return
	}
	a.tapePickerBusy = false
	// A cartridge change is a new load of the title: the reply is the new
	// generation, which a session poll may already have applied.
	cartridge := hostclient.CartridgeSwapCapable(prior.CorePackage)
	if !samePlayHIDSession(a.session, prior) && !(cartridge && err == nil && samePlayHIDSession(a.session, result)) {
		a.tapePickerStatus = "The running machine changed. Close the picker and choose tape again."
		a.status = a.tapePickerStatus
		return
	}
	if err != nil {
		if replacementDispatched && !protocol.LiveMediaNoChange(err) {
			a.session.MediaName = ""
			a.session.MediaEjected = false
		}
		a.tapePickerStatus = liveMediaStatusMessage(err)
		a.status = a.tapePickerStatus
		return
	}
	a.applySessionLocked(result)
	if cartridge {
		// The new generation retired the old plane and its focus; play
		// resumes on the new machine without a return through the plane.
		a.closeTapePickerLocked()
		a.status = "Cartridge changed."
		return
	}
	a.dismissMediaControlsLocked()
	a.status = "Media inserted."
	if hostclient.LiveMediaCapable(prior.CorePackage) {
		a.status = "Tape armed."
	}
}

func (a *App) doTapeEject(ctx context.Context, gen int, prior hostclient.SessionResult) {
	result, err := clearLiveMediaWithRetry(ctx, a.client, prior)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tapePickerGen != gen {
		return
	}
	a.tapePickerBusy = false
	if !samePlayHIDSession(a.session, prior) {
		a.tapePickerStatus = "The running machine changed. Close the picker and choose tape again."
		a.status = a.tapePickerStatus
		return
	}
	if err != nil {
		// Eject failure never stops the active session. Clear cached media state
		// only when the mutation outcome is uncertain.
		if !protocol.LiveMediaNoChange(err) {
			a.session.MediaName = ""
			a.session.MediaEjected = false
		}
		a.tapePickerStatus = liveMediaStatusMessage(err)
		a.status = a.tapePickerStatus
		return
	}
	a.applySessionLocked(result)
	a.dismissMediaControlsLocked()
	a.status = "Media ejected."
	if hostclient.LiveMediaCapable(prior.CorePackage) {
		a.status = "Tape ejected."
	}
}

func clearLiveMediaWithRetry(ctx context.Context, client *Client, prior hostclient.SessionResult) (hostclient.SessionResult, error) {
	if client == nil {
		return hostclient.SessionResult{}, fmt.Errorf("host API is unavailable")
	}
	var result hostclient.SessionResult
	var err error
	uncertain := false
	waits := []time.Duration{0, 40 * time.Millisecond, 80 * time.Millisecond}
	for _, wait := range waits {
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				if err != nil {
					return result, protocol.LiveMediaRetryError(err, uncertain)
				}
				return result, ctx.Err()
			case <-timer.C:
			}
		}
		result, err = client.ClearRemovableMediaForSession(ctx, prior)
		if err != nil && !protocol.LiveMediaNoChange(err) {
			uncertain = true
		}
		if err == nil || !ejectRetryable(err) {
			return result, protocol.LiveMediaRetryError(err, uncertain)
		}
	}
	return result, protocol.LiveMediaRetryError(err, uncertain)
}

func ejectRetryable(err error) bool {
	api, ok := err.(*protocol.APIError)
	if !ok || api == nil {
		return false
	}
	if api.Code == protocol.CodeBusy && (api.Phase == "input" || strings.Contains(strings.ToLower(api.Message), "tape loader")) {
		return true
	}
	// A phase-less or input unavailable report is retried, then kept as a
	// status line. It must not be applied as a new session.
	return api.Code == protocol.CodeMiSTerUnavailable
}

func importAndArmTape(ctx context.Context, client *Client, prior hostclient.SessionResult, path string, manager *storage.Manager) (hostclient.SessionResult, bool, error) {
	if client == nil {
		return hostclient.SessionResult{}, false, fmt.Errorf("host API is unavailable")
	}
	file, size, name, err := openPickerFile(ctx, manager, client, path, storage.MaxFileBytes)
	if err != nil {
		return hostclient.SessionResult{}, false, err
	}
	defer file.Close()
	if !admitSessionMedia(prior.CorePackage, name, size) {
		return hostclient.SessionResult{}, false, sessionMediaAdmissionError(prior.CorePackage, name)
	}
	media, err := client.ImportCoreMedia(ctx, size, io.LimitReader(file, size))
	if err != nil {
		return hostclient.SessionResult{}, false, err
	}
	if media.Size != size || !admitSessionMedia(prior.CorePackage, name, media.Size) {
		return hostclient.SessionResult{}, false, sessionMediaAdmissionError(prior.CorePackage, name)
	}
	if hostclient.CartridgeSwapCapable(prior.CorePackage) {
		result, err := client.ReplaceCartridgeForSession(ctx, prior, media.MediaID, name)
		return result, true, err
	}
	result, err := client.ReplaceRemovableMediaForSession(ctx, prior, media.MediaID, name)
	return result, true, err
}
