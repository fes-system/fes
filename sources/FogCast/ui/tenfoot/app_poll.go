package tenfoot

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func (a *App) pollSession(ctx context.Context) {
	a.fetchSession(ctx)
	a.fetchSessionEvents(ctx)
	a.fetchHealth(ctx)
	ticker := time.NewTicker(sessionPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.fetchSession(ctx)
			a.fetchSessionEvents(ctx)
			a.fetchHealth(ctx)
		case <-a.sessionKick:
			a.fetchSession(ctx)
			a.fetchSessionEvents(ctx)
			a.fetchHealth(ctx)
		}
	}
}

func (a *App) fetchSession(ctx context.Context) {
	a.mu.Lock()
	gen := a.sessionGen
	if a.sessionFetchExhausted || a.sessionFetchSequence == ^uint64(0) {
		a.sessionFetchExhausted = true
		a.nativePadRevokeConnectionLocked()
		a.sessionObservedAt = time.Time{}
		a.clearSessionReadyLocked()
		a.requestNativeKeyboardQuarantineLocked(nativeFaultOverflow)
		a.mu.Unlock()
		return
	}
	a.sessionFetchSequence++
	sequence := a.sessionFetchSequence
	requestStarted := time.Now()
	a.mu.Unlock()
	result, err := a.client.Session(ctx)
	if ctx.Err() != nil {
		a.mu.Lock()
		if gen == a.sessionGen && sequence > a.sessionFetchApplied {
			a.sessionFetchApplied = sequence
			a.sessionObservedAt = time.Time{}
			a.nativePadRevokeConnectionLocked()
			a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
		}
		a.mu.Unlock()
		return
	}
	if err != nil {
		a.mu.Lock()
		if gen != a.sessionGen || sequence <= a.sessionFetchApplied {
			a.mu.Unlock()
			return
		}
		a.sessionFetchApplied = sequence
		a.sessionObservedAt = time.Time{}
		a.nativePadRevokeConnectionLocked()
		a.clearSessionReadyLocked()
		a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
		a.mu.Unlock()
		a.noteKitMenuSessionObservation(result, err)
		return
	}
	a.mu.Lock()
	if gen != a.sessionGen || sequence <= a.sessionFetchApplied {
		a.mu.Unlock()
		return
	}
	a.sessionFetchApplied = sequence
	if a.launch.Phase == "launching" || a.stopPhase == "stopping" || a.inputBusy || a.sessionDisplayBusy || a.developmentLoadingLocked() {
		a.mu.Unlock()
		a.noteKitMenuSessionObservation(result, nil)
		return
	}
	menuAvailable := result.ErrorCode == "" && (result.State == "idle" || result.State == "failed")
	if a.hostAwaitStatus && (menuAvailable || (result.ErrorCode == "" && result.State == "active")) {
		a.hostAwaitStatus = false
		a.hostPresentsPaused = false
	}
	a.applySessionLocked(result)
	if a.roomStartup.awaitHost && menuAvailable {
		a.roomStartup = roomStartup{}
		if !a.displayShuttingDown && a.room == nil && !a.roomPickerOpen {
			a.showHomeLocked()
		}
	}
	if result.ErrorCode == "" {
		a.sessionObservedAt = requestStarted
		if result.RuntimeInput != nil {
			a.sessionRuntimeInputReportedAt = requestStarted
		}
	}
	a.mu.Unlock()
	a.noteKitMenuSessionObservation(result, nil)
}

func (a *App) noteKitMenuSessionObservation(session hostclient.SessionResult, sessionErr error) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.kitHost {
		a.kitMenuSessionSeen = true
		a.kitMenuSessionState = session.State
		a.kitMenuSessionHTTPStatus = session.HTTPStatus
		a.kitMenuSessionError = ""
		if sessionErr != nil {
			a.kitMenuSessionError = sessionErr.Error()
		} else if session.ErrorCode != "" {
			a.kitMenuSessionError = session.ErrorCode + ": " + session.ErrorMessage
		}
	}
	a.mu.Unlock()
	a.logKitMenuReadiness()
}

// pollKitMenuReadiness reports startup readiness independently of Session and
// Health requests. Those requests can be slow or fail while the menu is held.
func (a *App) pollKitMenuReadiness(ctx context.Context) {
	if a == nil {
		return
	}
	a.mu.Lock()
	enabled := a.kitHost && a.menuDisplay != nil
	a.mu.Unlock()
	if !enabled {
		return
	}
	a.logKitMenuReadiness()
	ticker := time.NewTicker(kitMenuReadinessLogPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.logKitMenuReadiness()
		}
	}
}

func (a *App) logKitMenuReadiness() {
	if a == nil {
		return
	}
	a.mu.Lock()
	if !a.kitHost {
		a.mu.Unlock()
		return
	}
	display := a.menuDisplay
	startedAt := a.kitMenuStartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
		a.kitMenuStartedAt = startedAt
	}
	sessionSeen, sessionState, sessionHTTPStatus, sessionError := a.kitMenuSessionSeen, a.kitMenuSessionState, a.kitMenuSessionHTTPStatus, a.kitMenuSessionError
	healthSeen, healthError := a.kitMenuHealthSeen, a.kitMenuHealthError
	health, hostUnreachable := a.health, a.hostUnreachable
	hostAwaitStatus, hostPresentsPaused, kitHostPreparing := a.hostAwaitStatus, a.hostPresentsPaused, a.kitHostPreparing
	baseURL := ""
	if a.client != nil && a.client.Client != nil {
		baseURL = a.client.BaseURL()
	}
	logf := a.kitMenuReadyLogf
	a.mu.Unlock()
	if display == nil {
		return
	}
	readiness := display.ReadinessDiagnostic()
	healthReady := healthSeen && healthError == "" && health.Ready && health.TargetReachable && health.TargetReady
	pending := !readiness.Ready || !healthReady || !sessionSeen || sessionError != "" || hostAwaitStatus || hostPresentsPaused || kitHostPreparing
	if !pending {
		a.mu.Lock()
		a.kitMenuReadyLogKey = ""
		a.mu.Unlock()
		return
	}
	now := time.Now()
	elapsed := now.Sub(startedAt).Round(time.Millisecond)
	key := fmt.Sprintf("host_api=%q session_endpoint=%q host_session_seen=%t host_session_http_status=%d host_session_state=%q host_session_error=%q host_await_status=%t host_presents_paused=%t kit_host_preparing=%t host_unreachable=%t health_endpoint=%q host_health_seen=%t host_health_error=%q host_health_ready=%t target_reachable=%t target_ready=%t target_id=%q target_state=%q runtime_status_known=%t runtime_ready=%t runtime_available=%t runtime_generation=%d presented_generation=%d has_presented=%t display_paused=%t display_closed=%t underflows=%d recovery_abandoned=%t last_err=%q",
		baseURL, strings.TrimRight(baseURL, "/")+"/api/v1/session", sessionSeen, sessionHTTPStatus, sessionState, sessionError, hostAwaitStatus, hostPresentsPaused, kitHostPreparing, hostUnreachable,
		strings.TrimRight(baseURL, "/")+"/api/v1/health", healthSeen, healthError, health.Ready, health.TargetReachable, health.TargetReady, health.Connection.TargetID, health.Connection.State,
		readiness.StatusKnown, readiness.Ready, readiness.Available, readiness.Generation, readiness.PresentedGen, readiness.HasPresented,
		readiness.Paused, readiness.Closed, readiness.Underflows, readiness.RecoveryAbandoned, readiness.LastErr)
	a.mu.Lock()
	if key == a.kitMenuReadyLogKey && now.Sub(a.kitMenuReadyLogAt) < kitMenuReadinessLogPeriod {
		a.mu.Unlock()
		return
	}
	a.kitMenuReadyLogKey = key
	a.kitMenuReadyLogAt = now
	a.mu.Unlock()
	if logf == nil {
		logf = func(format string, args ...any) { _, _ = fmt.Fprintf(os.Stderr, format, args...) }
	}
	logf("%s", fmt.Sprintf("tenfoot: kit menu readiness pending elapsed=%s %s\n", elapsed, key))
}

func (a *App) bumpSessionGenLocked() {
	a.sessionGen++
}

func (a *App) kickSessionPollLocked() {
	if a.sessionKick == nil {
		return
	}
	select {
	case a.sessionKick <- struct{}{}:
	default:
	}
}

func (a *App) fetchSessionEvents(ctx context.Context) {
	a.mu.Lock()
	after := a.sessionEventAfter
	a.mu.Unlock()
	events, err := a.client.SessionEvents(ctx, after)
	if err != nil || ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionEvents, a.sessionEventAfter = mergeSessionEvents(a.sessionEvents, events, after)
	a.rememberFlightsFromEventsLocked(events)
	retain, ev := eventsRetainRetryStop(a.sessionEvents)
	if !retain || !a.sessionLiveLocked() {
		return
	}
	msg := ""
	if ev.Progress != nil {
		msg = ev.Progress.Message
	}
	a.lockRetryStopLocked(ev.Event, msg)
	a.syncGPUParkLocked()
}
