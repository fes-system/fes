package kitsoftware

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	DiagnosticPongTargetID  = "73dc9f5f-1a12-4a95-a820-a9b4e600769a"
	DiagnosticPongPackageID = "185e40df05c9efb15901bbf521c529a0121403c5b0bbee0ca5c613d6728ff433"
	serviceFogCastKit       = "fogcast-kit"
	serviceTenfoot          = "fogcast-tenfoot"
)

var errNamedRestartSuperseded = errors.New("named service restart was superseded by existing supervisor recovery")

type namedRestartTarget struct {
	child *child
	path  string
	args  []string
	env   []string
}

func (c *ProcessController) RestartNamedService(
	ctx context.Context,
	request ServiceRestartRequest,
	state State,
	admission *UnixAdmission,
	checkpoint func(ServiceRestartRecord) error,
	record ServiceRestartRecord,
) ServiceRestartRecord {
	started := time.Now()
	finish := func(outcome, phase, reason string) ServiceRestartRecord {
		now := time.Now().UTC()
		record.Outcome = outcome
		record.Phase = phase
		record.Reason = reason
		record.UpdatedAt = now
		record.FinishedAt = &now
		record.ElapsedMS = time.Since(started).Milliseconds()
		if checkpoint != nil {
			if err := checkpoint(record); err != nil {
				record.Outcome = "failed"
				record.Phase = "failed"
				record.Reason = appendRestartReason(record.Reason, "persist final restart result: "+err.Error())
			}
		}
		return record
	}
	refuse := func(reason string) ServiceRestartRecord { return finish("refused", "refused", reason) }
	fail := func(reason string) ServiceRestartRecord { return finish("failed", "failed", reason) }

	if request.Service != serviceFogCastKit && request.Service != serviceTenfoot {
		return refuse("service is not allowlisted")
	}
	if checkpoint == nil {
		return fail("service restart result ledger is unavailable")
	}
	if state.Pending != nil || state.Unreleased != nil {
		return refuse("software activation or recovery is pending")
	}
	if state.Selected == "" || c == nil || admission == nil {
		return refuse("active selected bundle or admission status is unavailable")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pendingGroup != "" || acceptedServiceFailed(c.children) {
		return refuse("service group recovery is active")
	}
	if c.active == "" || c.active != state.Selected || c.prepared == nil || c.prepared.id != c.active {
		return refuse("selected active bundle is not the supervisor's verified running bundle")
	}
	root, err := c.preparedPath(ctx, c.active)
	if err != nil {
		return refuse("active bundle verification failed: " + err.Error())
	}
	current, err := os.Readlink(filepath.Join(c.RunDir, "current"))
	if err != nil || filepath.Clean(current) != root {
		return refuse("current release link does not identify the active selected bundle")
	}
	if len(c.children) != 3 || c.children[0].role != roleRuntime || c.children[1].role != roleAgent || c.children[2].role != roleLauncher {
		return refuse("supervised service membership is incomplete")
	}
	if c.host == nil || c.host.role != roleHost || c.hostPlan == nil {
		return refuse("supervised host service is unavailable")
	}
	if filepath.Clean(c.children[2].path) != filepath.Join(root, "bin/fogcast-tenfoot") ||
		filepath.Clean(c.host.path) != filepath.Join(root, hostExecutable) ||
		filepath.Clean(c.hostPlan.path) != filepath.Join(root, hostExecutable) {
		return refuse("allowlisted service executable is outside the active selected bundle")
	}
	if err := c.ensureNamedSiblingsAlive(nil); err != nil {
		return refuse(err.Error())
	}
	target, err := c.namedRestartTarget(request.Service)
	if err != nil {
		return refuse(err.Error())
	}
	oldIdentity, err := processIdentity(target.child)
	if err != nil {
		return refuse("named service identity is stale: " + err.Error())
	}
	if oldIdentity.ProcessGroupID != oldIdentity.PID {
		return refuse("named service is not in its supervisor-owned process group")
	}
	siblings, err := c.captureNamedSiblings(request.Service)
	if err != nil {
		return refuse(err.Error())
	}
	session, err := c.readNamedRestartSession(ctx, admission, c.active)
	if err != nil {
		return refuse("cannot establish runtime/session status: " + err.Error())
	}
	if err := authorizeNamedRestartSession(request, session); err != nil {
		return refuse(err.Error())
	}
	if request.Service == serviceFogCastKit && c.serviceRestartHostProbe == nil {
		// The production host probe is never optional. This check also catches
		// a missing or unreadable target identity before the old host is stopped.
		if session.TargetID == "" {
			return refuse("target identity is unavailable for host health verification")
		}
	}

	record.BundleID = c.active
	record.Old = &oldIdentity
	record.SessionBefore = &session
	record.Phase = "stopping"
	record.UpdatedAt = time.Now().UTC()
	if err := checkpoint(record); err != nil {
		return fail("persist old service identity before stop: " + err.Error())
	}
	if err := stopChild(ctx, target.child); err != nil {
		record.StopResult = "old-process-exit-or-process-group-empty-not-proven"
		return fail("old service did not stop cleanly: " + err.Error())
	}
	record.StopResult = "old-process-exited-and-process-group-empty"
	record.Phase = "stopped"
	record.UpdatedAt = time.Now().UTC()
	if err := checkpoint(record); err != nil {
		return fail("persist old process exit proof: " + err.Error())
	}
	if err := c.ensureNamedSiblingsAlive(siblings); err != nil {
		return finish("superseded", "superseded", err.Error())
	}
	afterStop, err := c.readNamedRestartSession(ctx, admission, c.active)
	if err != nil || afterStop != session {
		reason := "runtime session changed while stopping named service"
		if err != nil {
			reason += ": " + err.Error()
		}
		return finish("superseded", "superseded", reason)
	}
	if err := authorizeNamedRestartSession(request, afterStop); err != nil {
		return finish("superseded", "superseded", err.Error())
	}
	record.Phase = "starting"
	record.UpdatedAt = time.Now().UTC()
	if err := checkpoint(record); err != nil {
		return fail("persist replacement-start phase: " + err.Error())
	}
	if request.Service == serviceTenfoot {
		if err := os.Remove(filepath.Join(c.RunDir, "launcher-ready.json.session")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail("remove stale Tenfoot session marker: " + err.Error())
		}
		if err := os.Remove(filepath.Join(c.RunDir, "launcher-ready.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail("remove stale Tenfoot readiness marker: " + err.Error())
		}
	}
	replacement, err := c.spawn(target.path, target.args, target.env, target.child.role)
	if err != nil {
		target.child.failedReadiness = true
		return fail("replacement process did not start: " + err.Error())
	}
	if request.Service == serviceFogCastKit {
		c.host = replacement
		c.hostRestart = time.Now()
		if c.hostDelay < launcherRestartMin {
			c.hostDelay = launcherRestartMin
		}
	} else {
		c.children[2] = replacement
		c.launcherRestart = time.Now()
		if c.launcherDelay < launcherRestartMin {
			c.launcherDelay = launcherRestartMin
		}
	}
	replacementIdentity, err := processIdentity(replacement)
	if err != nil {
		replacement.failedReadiness = true
		record.ReplacementStart = "started-identity-unavailable"
		_ = stopChild(ctx, replacement)
		return fail("replacement process identity unavailable: " + err.Error())
	}
	record.Replacement = &replacementIdentity
	record.ReplacementStart = "started"
	if replacementIdentity.PID == oldIdentity.PID && replacementIdentity.StartTime == oldIdentity.StartTime {
		replacement.failedReadiness = true
		_ = stopChild(ctx, replacement)
		return fail("replacement process identity did not change")
	}
	if err := c.ensureNamedSiblingsAlive(siblings); err != nil {
		return finish("superseded", "superseded", err.Error())
	}
	if err := checkpoint(func() ServiceRestartRecord {
		record.Phase = "readiness"
		record.UpdatedAt = time.Now().UTC()
		return record
	}()); err != nil {
		replacement.failedReadiness = true
		_ = stopChild(ctx, replacement)
		return fail("persist replacement process identity: " + err.Error())
	}
	probeName := "tenfoot-frame-ack-marker"
	if request.Service == serviceTenfoot && session.LeaseState == "held" {
		probeName = "tenfoot-paused-session-adoption"
	}
	if request.Service == serviceFogCastKit {
		probeName = "fogcast-kit-local-health-api"
	}
	record.ReadinessProbe = probeName
	if err := c.waitNamedServiceReady(ctx, request.Service, replacement, c.active, session, admission, siblings); err != nil {
		if errors.Is(err, errNamedRestartSuperseded) {
			return finish("superseded", "superseded", err.Error())
		}
		replacement.failedReadiness = true
		cleanupCtx, cancel := context.WithTimeout(context.Background(), StopGroupTimeout)
		cleanupErr := stopChild(cleanupCtx, replacement)
		cancel()
		record.ReadinessResult = "failed"
		record.Reason = appendRestartReason(err.Error(), cleanupErrorText(cleanupErr))
		return finish("failed", "failed", record.Reason)
	}
	confirmedReplacement, err := processIdentity(replacement)
	if err != nil || !sameProcessIdentity(replacementIdentity, confirmedReplacement) {
		replacement.failedReadiness = true
		cleanupCtx, cancel := context.WithTimeout(context.Background(), StopGroupTimeout)
		cleanupErr := stopChild(cleanupCtx, replacement)
		cancel()
		reason := "replacement process identity changed after readiness"
		if err != nil {
			reason += ": " + err.Error()
		}
		reason = appendRestartReason(reason, cleanupErrorText(cleanupErr))
		record.ReadinessResult = "failed"
		return finish("failed", "failed", reason)
	}
	finalSession, err := c.readNamedRestartSession(ctx, admission, c.active)
	if err != nil || finalSession != session {
		replacement.failedReadiness = true
		cleanupCtx, cancel := context.WithTimeout(context.Background(), StopGroupTimeout)
		cleanupErr := stopChild(cleanupCtx, replacement)
		cancel()
		reason := "runtime session changed before named-service restart completed"
		if err != nil {
			reason += ": " + err.Error()
		}
		reason = appendRestartReason(reason, cleanupErrorText(cleanupErr))
		return finish("superseded", "superseded", reason)
	}
	if err := c.ensureNamedSiblingsAlive(siblings); err != nil {
		return finish("superseded", "superseded", err.Error())
	}
	record.SessionAfter = &finalSession
	record.SiblingIdentitiesOK = true
	record.ReadinessResult = "positive-functional-readiness-stable"
	return finish("succeeded", "complete", "")
}

func appendRestartReason(left, right string) string {
	if right == "" {
		return left
	}
	if left == "" {
		return right
	}
	return left + "; " + right
}

func cleanupErrorText(err error) string {
	if err == nil {
		return ""
	}
	return "replacement cleanup failed: " + err.Error()
}

func (c *ProcessController) namedRestartTarget(service string) (namedRestartTarget, error) {
	switch service {
	case serviceFogCastKit:
		if c.host == nil || c.hostPlan == nil {
			return namedRestartTarget{}, errors.New("fogcast-kit is not a running supervisor child")
		}
		return namedRestartTarget{child: c.host, path: c.hostPlan.path, args: append([]string(nil), c.hostPlan.args...), env: append([]string(nil), c.hostPlan.env...)}, nil
	case serviceTenfoot:
		if len(c.children) != 3 || c.children[2] == nil || c.children[2].role != roleLauncher {
			return namedRestartTarget{}, errors.New("fogcast-tenfoot is not a running supervisor child")
		}
		launcher := c.children[2]
		return namedRestartTarget{child: launcher, path: launcher.path, args: append([]string(nil), launcher.args...), env: append([]string(nil), launcher.env...)}, nil
	default:
		return namedRestartTarget{}, errors.New("service is not allowlisted")
	}
}
