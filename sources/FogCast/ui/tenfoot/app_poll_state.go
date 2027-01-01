package tenfoot

import (
	"context"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (a *App) applySessionLocked(result hostclient.SessionResult) {
	a.sessionObservation++
	a.sessionObservedAt = time.Time{}
	// An omitted runtime identity keeps the same play: the agent withholds it
	// during any coordinator transition and after a failed or slow runtime
	// read. Input from a kept identity fails closed after the observation window.
	result, retained := retainSessionRuntimeInput(a.session, result)
	// An identity that this observation cannot carry ends its play.
	same := samePlayHIDSession(a.session, result) && (a.session.RuntimeInput == nil || result.RuntimeInput != nil)
	staleIdentity := retained && !runtimeInputReportFresh(a.sessionRuntimeInputReportedAt, time.Now())
	if result.ErrorCode != "" || !same || staleIdentity {
		a.nativePadRevokeConnectionLocked()
	}
	if a.delegatedV2Active && (result.ErrorCode != "" || result.RuntimeInput == nil || staleIdentity ||
		(result.RuntimeInput != nil && result.RuntimeInput.Validate() != nil) || !protocol.ValidInputAgentInstance(result.InputAgentInstance) || !same) {
		a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
	}
	if result.ErrorCode != "" || !same {
		a.padGuideOpen = false
		a.retireLocalKeyboardLocked()
		a.clearSessionReadyLocked()
	}
	if result.ErrorCode != "" {
		return
	}
	if !same {
		a.sessionTitleRequest++
		a.sessionTitlePending = false
		a.sessionTitleNext = time.Time{}
		a.resolvedSessionTitle = ""
		a.resolvedSessionGameID = ""
		a.clearPlayingSetupLocked()
		a.cancelPlayHIDLocked()
		a.invalidateSessionDisplayLocked()
		a.tapePickerSlots = nil
	}
	a.session = result
	a.sessionRuntimeInputRetained = retained
	if !retained {
		// fetchSession stamps an identity that its read reported.
		a.sessionRuntimeInputReportedAt = time.Time{}
	}
	a.rememberFlightLocked(result.FlightID)
	// Keep retainedIdleLease. Soft-stop of foreground B can promote A, and
	// a later launch can go active, while B's idle grant is still retained.
	// Shell exit releases that grant; this poll does not.
	if result.State != "active" {
		a.session.GameID = ""
		a.session.System = ""
	}
	if a.session.State == "active" && !a.developmentLoadingLocked() && !sessionDevelopmentActive(a.session) {
		a.clearStaleDevelopmentLoadLocked()
	}
	if a.session.State != "active" && a.stopPhase != "stopping" && !a.retryStopLock {
		a.padGuideOpen = false
		a.roomDuringPlay = false
		a.playHIDHeld = nil
		a.stopPhase = "idle"
		a.stopMessage = ""
		if a.launch.Phase == "ok" {
			a.launch.Phase = "idle"
			a.launch.Message = ""
			a.launch.GameID = ""
		}
		a.clearCompletedDevelopmentLoadLocked()
		a.closeTapePickerLocked()
	}
	a.syncGPUParkLocked()
	a.syncDisplayRefreshLocked()
	a.syncCpuHdmiLocked()
	a.resolveKitHostSessionTitleLocked()
}

func (a *App) syncGPUParkLocked() {
	if a.session.State == "active" || a.session.State == "launching" || a.stopPhase == "stopping" || a.retryStopLock || a.developmentLoadingLocked() {
		a.hold.Clear()
	}
	want := a.session.State == "active" && !a.roomDuringPlay || a.stopPhase == "stopping" || a.retryStopLock
	if want == a.gpuParked {
		if want {
			a.closeSettingsLocked()
			a.closeDetailLocked()
		}
		a.syncPreviewLocked()
		return
	}
	a.gpuParked = want
	a.stopPreviewLocked()
	if !want {
		a.syncPreviewLocked()
		return
	}
	a.hideAttractLocked()
	a.closeSettingsLocked()
	a.closeDetailLocked()
	a.replaceWorkContextLocked()
	a.covers = map[string]*coverSlot{}
	a.shots = map[string]*shotSlot{}
	a.shotIDs = map[string][]string{}
	a.syncPreviewLocked()
}

func (a *App) sessionSnapshotLocked() SessionSnapshot {
	title := strings.TrimSpace(a.sessionTitle)
	if a.session.GameID != "" {
		game, found := a.knownGameLocked(a.session.GameID)
		if found {
			title = game.Title
		}
		if !found && (a.launch.GameID != a.session.GameID || title == "") {
			if a.resolvedSessionGameID == a.session.GameID && a.resolvedSessionTitle != "" {
				title = a.resolvedSessionTitle
			} else {
				title = a.session.GameID
			}
		}
		if title == "" {
			title = a.session.GameID
		}
	} else {
		title = ""
	}
	progress := ""
	if a.session.Progress != nil {
		progress = strings.TrimSpace(a.session.Progress.Message)
		if progress == "" {
			progress = strings.TrimSpace(a.session.Progress.Stage)
		}
	}
	inputState := remoteInputState(a.session)
	events := make([]string, 0, len(a.sessionEvents))
	for _, ev := range a.sessionEvents {
		if line := formatSessionEvent(ev); line != "" {
			events = append(events, line)
		}
	}
	retry := a.retryStopLock
	devActive := sessionDevelopmentActive(a.session)
	devState := sessionDevelopmentState(a.session)
	chrome := sessionChromeState(a.session.State, a.session.Execution, a.stopPhase == "stopping", retry)
	diagnostic := chrome == sessionChromeDevelopment || (devActive && (a.session.State == "active" || a.session.State == "launching"))
	return SessionSnapshot{
		State:               a.session.State,
		Chrome:              chrome,
		GameID:              a.session.GameID,
		Title:               title,
		System:              a.session.System,
		CartridgeSwap:       a.cartridgeSwapOfferedLocked(),
		Execution:           a.session.Execution,
		Media:               a.session.Media,
		InputState:          inputState,
		InputHint:           remoteInputHint(a.session, a.inputBusy, a.inputAction, a.affinity.current.Kind),
		InputBusy:           a.inputBusy || remoteInputTransitioning(inputState),
		Progress:            progress,
		Stopping:            a.stopPhase == "stopping",
		RetryStop:           retry,
		RetryHint:           strings.TrimSpace(a.retryStopHint),
		RetryCode:           strings.TrimSpace(a.retryStopCode),
		LaunchLocked:        a.sessionStopOfferedLocked() || a.launch.Phase == "launching" || a.developmentLoadingLocked(),
		Events:              events,
		DevelopmentActive:   devActive,
		DevelopmentState:    devState,
		Diagnostic:          diagnostic,
		LoadTape:            a.sessionLiveMediaOfferedLocked(),
		ControlsNotice:      a.roomSessionNotice,
		ControlsOpen:        a.roomDuringPlay,
		MediaSelector:       a.needsSessionDisplayLocked() && (a.sessionLiveMediaOfferedLocked() || a.mediaControlsDirect),
		KeypadSelect:        a.sessionKeypadLocked(),
		SelectHold:          a.needsSessionDisplayLocked() && !a.sessionKeypadLocked(),
		KeyboardHID:         a.forwardsKeyboardHIDLocked(),
		KeyboardUnavailable: a.kitLocalKeyboardUnavailableLocked(),
		HardwareRoom:        a.playingHardwareRoomAvailableLocked(),
	}
}

func (a *App) kitLeaseSnapshotLocked() KitLeaseSnapshot {
	if !a.kitLeaseHave {
		return KitLeaseSnapshot{}
	}
	status := a.kitLease
	return KitLeaseSnapshot{
		Line:        formatKitLeaseLine(status),
		State:       status.State,
		Owner:       status.Owner,
		Purpose:     status.Purpose,
		Generation:  status.Generation,
		Expires:     formatLeaseExpiry(status),
		Reason:      status.Reason,
		Unreachable: status.Unavailable,
	}
}

func (a *App) sessionLiveLocked() bool {
	switch a.session.State {
	case "active", "failed", "stopping", "launching":
		return true
	}
	switch a.stopPhase {
	case "stopping", "error", "host":
		return true
	}
	return a.retryStopLock
}

func kitLeaseFromConnection(connection hostclient.TargetConnection) KitLeaseStatus {
	status := KitLeaseStatus{State: connection.State, Owner: connection.Owner, Reason: connection.Message, Generation: connection.LeaseGeneration}
	switch connection.State {
	case "busy":
		status.State = "held"
	case "recovery-required":
		status.State = "blocked"
	}
	return status
}

func (a *App) stopStatusLocked() string {
	if strings.TrimSpace(a.stopMessage) == "" {
		return ""
	}
	switch a.stopPhase {
	case "stopping", "error", "host":
		return a.stopMessage
	default:
		return ""
	}
}

func (a *App) nowPlayingStatusLocked() string {
	if a.session.State != "active" {
		return ""
	}
	if a.session.Progress != nil {
		if msg := strings.TrimSpace(a.session.Progress.Message); msg != "" {
			return msg
		}
		if stage := strings.TrimSpace(a.session.Progress.Stage); stage != "" {
			return stage
		}
	}
	return ""
}

// replaceWorkContextLocked drops queued cover, presentation and screenshot
// work and cancels its requests. Results still in flight carry the old
// generation and are discarded.
func (a *App) replaceWorkContextLocked() {
	a.workGen++
	if a.workCancel != nil {
		a.workCancel()
	}
	a.cancelScreenshotContextLocked()
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	a.workCtx, a.workCancel = context.WithCancel(parent)
	a.inflight = map[string]workKind{}
	for drained := false; !drained; {
		select {
		case <-a.jobs:
		default:
			drained = true
		}
	}
}
