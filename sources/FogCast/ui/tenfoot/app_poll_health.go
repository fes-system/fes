package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func (a *App) acceptHealthObservationLocked(sequence uint64) bool {
	if sequence < a.healthFetchApplied {
		return false
	}
	a.healthFetchApplied = sequence
	return true
}

func (a *App) invalidateCanceledHealthObservation(sequence uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if sequence < a.healthFetchApplied {
		return
	}
	a.healthFetchApplied = sequence
	a.healthObservedAt = time.Time{}
	a.nativePadRevokeConnectionLocked()
	a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
}

func (a *App) fetchHealth(ctx context.Context) {
	a.mu.Lock()
	if a.healthFetchExhausted || a.healthFetchSequence == ^uint64(0) {
		a.healthFetchExhausted = true
		a.healthObservedAt = time.Time{}
		a.nativePadRevokeConnectionLocked()
		a.requestNativeKeyboardQuarantineLocked(nativeFaultOverflow)
		a.mu.Unlock()
		return
	}
	a.healthFetchSequence++
	sequence := a.healthFetchSequence
	requestStarted := time.Now()
	a.mu.Unlock()
	var paired KitLeaseStatus
	var pairedErr error
	pairedHave := a.client != nil && a.client.paired
	if pairedHave {
		paired, pairedErr = a.client.PairedKitLease(ctx)
		if ctx.Err() != nil {
			a.invalidateCanceledHealthObservation(sequence)
			return
		}
	}
	result, err := a.client.Health(ctx)
	if ctx.Err() != nil {
		a.invalidateCanceledHealthObservation(sequence)
		return
	}
	if err == nil {
		lease := kitLeaseFromConnection(result.Connection)
		if pairedHave {
			if pairedErr == nil {
				lease = paired
				result.TargetReachable = paired.TargetReachable
				result.TargetReady = paired.TargetReady
				result.Connection = hostclient.TargetConnection{}
			} else {
				lease = KitLeaseStatus{Unavailable: true, Reason: "paired kit lease status unavailable"}
				result.TargetReachable = false
				result.TargetReady = false
			}
		}
		a.mu.Lock()
		if !a.acceptHealthObservationLocked(sequence) {
			a.mu.Unlock()
			return
		}
		wasForeign := a.foreignKitLeaseLocked()
		wasReady := a.healthHave && !a.hostUnreachable && a.kitMenuHealthError == "" && a.health.Ready && a.health.TargetReachable && a.health.TargetReady
		if a.delegatedV2Active && (!a.healthHave || !result.Ready || !result.TargetReachable ||
			result.Connection.State != a.health.Connection.State || result.Connection.Owner != a.health.Connection.Owner || result.Connection.LeaseOwned != a.health.Connection.LeaseOwned ||
			a.health.Connection.TargetID == "" || a.health.Connection.BootID == "" || a.health.Connection.LeaseGeneration == "" ||
			result.Connection.TargetID != a.health.Connection.TargetID || result.Connection.BootID != a.health.Connection.BootID ||
			result.Connection.LeaseGeneration != a.health.Connection.LeaseGeneration || lease.Unavailable ||
			lease.Generation != result.Connection.LeaseGeneration) {
			a.nativePadRevokeConnectionLocked()
			a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
		}
		if binding, ok := a.localKeyboardBindingLocked(); ok &&
			(!result.Ready || !result.TargetReachable ||
				result.Connection.State != a.health.Connection.State || result.Connection.Owner != a.health.Connection.Owner || result.Connection.LeaseOwned != a.health.Connection.LeaseOwned ||
				result.Connection.TargetID != a.health.Connection.TargetID || result.Connection.BootID != a.health.Connection.BootID ||
				result.Connection.LeaseGeneration != binding.LeaseGeneration || lease.Unavailable || lease.Generation != binding.LeaseGeneration) {
			a.retireLocalKeyboardLocked()
		}
		a.hostUnreachable = false
		a.healthHave = true
		a.health = result
		a.healthObservedAt = requestStarted
		a.kitLeaseHave = true
		a.kitLease = lease
		a.nativePadObserveLeaseLocked()
		a.localKeyboardUncertain = false
		a.clearLeaseRefusalAfterTransitionLocked(wasForeign)
		if a.kitHost && !wasReady && result.Ready && result.TargetReachable && result.TargetReady {
			a.refreshKitInventoryLocked(ctx)
		}
		a.mu.Unlock()
		a.noteKitMenuHealthObservation(nil)
		return
	}
	a.mu.Lock()
	if !a.acceptHealthObservationLocked(sequence) {
		a.mu.Unlock()
		return
	}
	a.retireLocalKeyboardLocked()
	a.healthObservedAt = time.Time{}
	a.nativePadRevokeConnectionLocked()
	a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
	a.mu.Unlock()
	if pairedHave && pairedErr == nil {
		// Paired target status remains useful when the host's selected target
		// cannot be observed. The authenticated projection belongs to this kit.
		a.mu.Lock()
		if !a.acceptHealthObservationLocked(sequence) {
			a.mu.Unlock()
			return
		}
		wasForeign := a.foreignKitLeaseLocked()
		a.hostUnreachable = false
		a.healthHave = true
		health := hostclient.HealthResult{Ready: true, TargetReachable: paired.TargetReachable, TargetReady: paired.TargetReady}
		a.health = health
		a.kitLeaseHave = true
		a.kitLease = paired
		a.clearLeaseRefusalAfterTransitionLocked(wasForeign)
		a.mu.Unlock()
		a.noteKitMenuHealthObservation(err)
		return
	}
	if pairedHave && pairedErr != nil {
		// Keep the scoped status failure visible even when the selected host's
		// health endpoint is also unreachable.
		a.mu.Lock()
		if !a.acceptHealthObservationLocked(sequence) {
			a.mu.Unlock()
			return
		}
		a.kitLeaseHave = true
		a.kitLease = KitLeaseStatus{Unavailable: true, Reason: "paired kit lease status unavailable"}
		a.mu.Unlock()
	}
	if isHostTransportError(err) {
		a.mu.Lock()
		if !a.acceptHealthObservationLocked(sequence) {
			a.mu.Unlock()
			return
		}
		a.hostUnreachable = true
		a.mu.Unlock()
		a.noteKitMenuHealthObservation(err)
		return
	}
	status, statusErr := a.client.Status(ctx)
	if ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	if !a.acceptHealthObservationLocked(sequence) {
		a.mu.Unlock()
		return
	}
	if statusErr == nil && status.Unavailable {
		a.hostUnreachable = false
		a.healthHave = true
		a.health = hostclient.HealthResult{Ready: true, TargetReachable: false, TargetReady: false}
	}
	a.mu.Unlock()
	if statusErr != nil {
		err = fmt.Errorf("host health: %v; host status: %w", err, statusErr)
	}
	a.noteKitMenuHealthObservation(err)
}

func (a *App) noteKitMenuHealthObservation(healthErr error) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.kitHost {
		a.kitMenuHealthSeen = true
		a.kitMenuHealthError = ""
		if healthErr != nil {
			a.kitMenuHealthError = healthErr.Error()
		}
	}
	a.mu.Unlock()
	a.logKitMenuReadiness()
}

func (a *App) clearLeaseRefusalAfterTransitionLocked(wasForeign bool) {
	if !wasForeign || a.foreignKitLeaseLocked() {
		return
	}
	if a.statusLeaseRefusal && a.status == localInUseCopy {
		a.status = ""
	}
	a.statusLeaseRefusal = false
	if a.launchLeaseRefusal {
		a.launch.Message = ""
		a.launch.Phase = "idle"
		a.launchLeaseRefusal = false
	}
}

func (a *App) healthSnapshotLocked() HealthSnapshot {
	line := kitHealthLine(a.hostUnreachable, a.healthHave, a.health)
	return HealthSnapshot{
		HostUnreachable: a.hostUnreachable,
		Ready:           a.health.Ready,
		TargetReachable: a.health.TargetReachable,
		TargetReady:     a.health.TargetReady,
		Line:            line,
		Connection:      a.health.Connection,
	}
}

func kitHealthLine(hostUnreachable, have bool, health hostclient.HealthResult) string {
	if hostUnreachable {
		return "host unreachable"
	}
	if !have {
		return ""
	}
	if !health.Ready {
		return "host not ready"
	}
	if health.Connection.State != "" {
		return connectionLine(health.Connection)
	}
	if !health.TargetReachable {
		return "kit unreachable"
	}
	if !health.TargetReady {
		return "kit not ready"
	}
	return ""
}

func connectionLine(connection hostclient.TargetConnection) string {
	state := strings.TrimSpace(connection.State)
	label := strings.ReplaceAll(state, "-", " ")
	parts := []string{label}
	if state == "busy" && strings.TrimSpace(connection.Owner) != "" {
		parts = append(parts, "owned by "+strings.TrimSpace(connection.Owner))
	} else if strings.TrimSpace(connection.Message) != "" {
		parts = append(parts, strings.TrimSpace(connection.Message))
	}
	if (state == "ready" || state == "active") && strings.TrimSpace(connection.Address) != "" {
		parts = append(parts, strings.TrimSpace(connection.Address))
	}
	return strings.Join(parts, " · ")
}
