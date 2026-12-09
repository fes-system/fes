package tenfoot

import (
	"context"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func remoteInputCanAttach(session hostclient.SessionResult) bool {
	state := remoteInputState(session)
	if !remoteInputOffered(session) || state == "" {
		return false
	}
	if remoteInputTransitioning(state) {
		return false
	}
	return state != "attached"
}

func remoteInputCanDetach(session hostclient.SessionResult) bool {
	return remoteInputOffered(session) && remoteInputState(session) == "attached"
}

func remoteInputOffered(session hostclient.SessionResult) bool {
	return session.State == "active" && session.Execution == "fpga_native" && session.Input != nil
}

func remoteInputState(session hostclient.SessionResult) string {
	if session.Input == nil {
		return ""
	}
	return strings.TrimSpace(session.Input.State)
}

func remoteInputTransitioning(state string) bool {
	return state == "starting" || state == "reconnecting"
}

func remoteInputHint(session hostclient.SessionResult, busy bool, action string, kind InputKind) string {
	west := westWord(kind)
	if busy {
		switch action {
		case "detach":
			return west + " detaching"
		default:
			return west + " attaching"
		}
	}
	if remoteInputCanDetach(session) {
		return west + " detach"
	}
	if remoteInputCanAttach(session) {
		return west + " attach"
	}
	return ""
}

func (a *App) startInputToggleLocked() {
	if a.inputBusy || a.stopPhase == "stopping" {
		return
	}
	if !remoteInputOffered(a.session) {
		return
	}
	state := remoteInputState(a.session)
	if remoteInputTransitioning(state) {
		a.inputMessage = "input busy"
		return
	}
	action := "attach"
	if remoteInputCanDetach(a.session) {
		action = "detach"
	} else if !remoteInputCanAttach(a.session) {
		a.inputMessage = "input busy"
		return
	}
	a.inputBusy = true
	a.inputAction = action
	if action == "detach" {
		a.inputMessage = "detaching remote input"
	} else {
		a.inputMessage = "attaching remote input"
	}
	a.bumpSessionGenLocked()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.doInputMutation(ctx, action)
}

func (a *App) doInputMutation(ctx context.Context, action string) {
	var result hostclient.SessionResult
	var err error
	if action == "detach" {
		result, err = a.client.DetachInput(ctx)
	} else {
		result, err = a.client.AttachInput(ctx)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inputAction != action || !a.inputBusy {
		return
	}
	a.bumpSessionGenLocked()
	a.inputBusy = false
	a.inputAction = ""
	if err != nil || result.ErrorCode != "" {
		a.inputMessage = inputFailureStatus(action)
		a.kickSessionPollLocked()
		a.flushQueuedStopLocked()
		return
	}
	a.applySessionLocked(result)
	if action == "detach" {
		a.inputMessage = "input detached"
	} else {
		a.inputMessage = "input attached"
	}
	a.kickSessionPollLocked()
	a.flushQueuedStopLocked()
}

func (a *App) flushQueuedStopLocked() {
	if !a.stopQueued {
		return
	}
	a.stopQueued = false
	a.startStopModeLocked(a.stopReleasesLease)
}

func inputFailureStatus(action string) string {
	if action == "detach" {
		return "input detach failed"
	}
	return "input attach failed"
}
