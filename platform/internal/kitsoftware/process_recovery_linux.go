package kitsoftware

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// GroupRestartRequest is the startup admission for a replacement agent.
// A queued activation is installed before that agent accepts claims. Applying,
// recovering and blocked phases already have a maintenance reservation, which
// the new agent reloads, so this returns the zero request for those phases.
// A repository read error makes known false and the supervisor defers the
// group start instead of opening claims first.
func GroupRestartRequest(state State, readErr error) (Request, bool) {
	if readErr != nil {
		return Request{}, false
	}
	if state.Pending != nil && state.Pending.Phase == "queued" {
		return state.Pending.Request, true
	}
	return Request{}, true
}

// RecoverAcceptedExits restarts an accepted launcher when the runtime and agent
// are still alive. An accepted agent or runtime exit stops the remaining group,
// confirms every exited process group is gone, and starts the bundle again.
// A replacement that dies quickly backs off from one second to thirty seconds.
// pending is the durable queued activation, or the zero request when none is
// queued. queueKnown is false when that queue could not be read. The replacement
// stays in recovery until it is ready. New execution claims stay closed until
// then. A runtime that is already executing a session is ready and is not
// stopped. A later activation that replaces its processes ends that wait.
// Called with no controller lock held.
func (c *ProcessController) RecoverAcceptedExits(ctx context.Context, pending Request, queueKnown bool) error {
	c.mu.Lock()
	c.abandonReplacedRecoveryLocked()
	if c.pendingGroup == "" {
		if c.active == "" || !acceptedServiceFailed(c.children) {
			err := c.restartExitedLauncherLocked()
			if hostErr := c.superviseHostLocked(); err == nil {
				err = hostErr
			}
			c.mu.Unlock()
			return err
		}
		c.pendingGroup = c.active
	}
	if c.recoveryOwnedLocked() && !acceptedServiceFailed(c.children) {
		id := c.pendingGroup
		c.mu.Unlock()
		return c.observeGroupReady(ctx, id)
	}
	if err := c.reapExitedGroupsLocked(); err != nil {
		c.mu.Unlock()
		return err
	}
	if !queueKnown {
		c.mu.Unlock()
		return errors.New("software queue unavailable; service group restart deferred")
	}
	reason := c.groupFailureReasonLocked()
	lived := c.failedServiceLifeLocked()
	id := c.pendingGroup
	running := len(c.children) != 0
	if !c.groupRestartDueLocked() {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	if reason != "" {
		log.Printf("restarting service group after %s", reason)
	} else {
		log.Printf("restarting service group for %s", id)
	}
	if running {
		if err := c.Stop(ctx); err != nil {
			return err
		}
	}
	return c.finishGroupStart(ctx, id, lived, pending)
}

func acceptedServiceFailed(children []*child) bool {
	for _, p := range children {
		if p.role != roleRuntime && p.role != roleAgent {
			continue
		}
		select {
		case <-p.done:
			return true
		default:
		}
	}
	return false
}

func (c *ProcessController) reapExitedGroupsLocked() error {
	for _, p := range c.children {
		select {
		case <-p.done:
		default:
			continue
		}
		if err := c.confirmLauncherGroup(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *ProcessController) groupFailureReasonLocked() string {
	var parts []string
	for _, p := range c.children {
		if p.role != roleAgent && p.role != roleRuntime {
			continue
		}
		select {
		case <-p.done:
			parts = append(parts, fmt.Sprintf("%s %s exited: %v", p.role, filepath.Base(p.path), p.err))
		default:
		}
	}
	return strings.Join(parts, "; ")
}

func (c *ProcessController) failedServiceLifeLocked() time.Duration {
	var lived time.Duration
	seen := false
	for _, p := range c.children {
		if p.role != roleAgent && p.role != roleRuntime {
			continue
		}
		select {
		case <-p.done:
			life := time.Since(p.started)
			if !seen || life < lived {
				lived = life
				seen = true
			}
		default:
		}
	}
	if !seen {
		return 0
	}
	return lived
}

func (c *ProcessController) groupRestartDueLocked() bool {
	if c.groupRestart.IsZero() {
		return true
	}
	delay := c.groupDelay
	if delay < launcherRestartMin {
		delay = launcherRestartMin
	}
	return time.Since(c.groupRestart) >= delay
}

func (c *ProcessController) noteGroupRestartLocked(lived time.Duration) {
	c.groupRestart = time.Now()
	if lived >= launcherStableLife {
		c.groupDelay = launcherRestartMin
		return
	}
	if c.groupDelay < launcherRestartMin {
		c.groupDelay = launcherRestartMin
		return
	}
	c.groupDelay *= 2
	if c.groupDelay > launcherRestartMax {
		c.groupDelay = launcherRestartMax
	}
}

func (c *ProcessController) finishGroupStart(ctx context.Context, id string, lived time.Duration, pending Request) error {
	c.mu.Lock()
	c.noteGroupRestartLocked(lived)
	c.holdRecoveryClaims = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.holdRecoveryClaims = false
		c.mu.Unlock()
	}()
	startCtx, startCancel := context.WithTimeout(ctx, groupRestartTimeout)
	err := groupRestartStart(c, startCtx, id, pending)
	startCancel()
	if err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), StopGroupTimeout)
		stopErr := c.Stop(stopCtx)
		cancel()
		if stopErr != nil {
			return fmt.Errorf("service group restart: %w; cleanup: %v", err, stopErr)
		}
		return err
	}
	c.mu.Lock()
	c.armRecoveryLocked(id)
	c.mu.Unlock()
	return c.observeGroupReady(ctx, id)
}

func (c *ProcessController) readyStableDuration() time.Duration {
	if c.readyStable > 0 {
		return c.readyStable
	}
	return groupReadyStable
}

func (c *ProcessController) readyBudgetDuration() time.Duration {
	if c.readyBudget > 0 {
		return c.readyBudget
	}
	return groupReadyBudget
}

func (c *ProcessController) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *ProcessController) armRecoveryLocked(id string) {
	c.recoveryID = id
	c.groupReadyBy = c.currentTime().Add(c.readyBudgetDuration())
	c.groupReadySince = time.Time{}
	c.recoveryPIDs = c.recoveryPIDs[:0]
	for _, p := range c.children {
		if p.cmd != nil && p.cmd.Process != nil {
			c.recoveryPIDs = append(c.recoveryPIDs, p.cmd.Process.Pid)
		}
	}
}

func (c *ProcessController) acceptRecoveryLocked() {
	c.pendingGroup = ""
	c.recoveryID = ""
	c.groupReadyBy = time.Time{}
	c.groupReadySince = time.Time{}
	c.recoveryPIDs = nil
	c.clearLauncherReap()
}

func (c *ProcessController) recoveryOwnedLocked() bool {
	if c.recoveryID == "" || c.groupReadyBy.IsZero() || c.active != c.recoveryID || len(c.recoveryPIDs) == 0 || len(c.children) != len(c.recoveryPIDs) {
		return false
	}
	for i, p := range c.children {
		if p.cmd == nil || p.cmd.Process == nil || p.cmd.Process.Pid != c.recoveryPIDs[i] {
			return false
		}
	}
	return true
}

// abandonReplacedRecoveryLocked drops a readiness wait whose processes are no
// longer the replacement. A healthy group with different processes was started
// by a later activation, so the queued restart is finished. A dead group keeps
// pendingGroup and the normal restart path.
func (c *ProcessController) abandonReplacedRecoveryLocked() {
	if c.recoveryID == "" || len(c.recoveryPIDs) == 0 || c.recoveryOwnedLocked() {
		return
	}
	replaced := c.active != "" && !acceptedServiceFailed(c.children)
	if replaced && c.pendingGroup == c.recoveryID {
		c.pendingGroup = ""
	}
	c.recoveryID = ""
	c.groupReadyBy = time.Time{}
	c.groupReadySince = time.Time{}
	c.recoveryPIDs = nil
}

// nativeSessionActive reports a runtime status for a core that has finished
// loading. execution=development with state=starting is an in-progress load,
// not a session, and stays on the readiness budget.
func nativeSessionActive(status nativeStatus) bool {
	return status.OK && status.State == "running_development" && status.Execution == "development"
}

// confirmRecoveryClaims polls until the execution fence is closed or the start
// context ends. The first dial can fail while the agent is still binding its
// socket. Called with c.mu held.
func (c *ProcessController) confirmRecoveryClaims(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		callCtx, cancel := context.WithTimeout(ctx, time.Second)
		err := closeRecoveryClaims(c, callCtx)
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// runtimeExecuting reports that this replacement's own runtime is in a session.
// An admission status for a different bundle is not this group. An admission
// status that cannot be read does not hide a session the runtime itself reports.
func (c *ProcessController) runtimeExecuting(ctx context.Context, id string) bool {
	c.mu.Lock()
	children := append([]*child(nil), c.children...)
	active := c.active
	c.mu.Unlock()
	if active != id || len(children) != 3 {
		return false
	}
	var runtime *child
	for _, p := range children {
		if p.role == roleRuntime {
			runtime = p
		}
		select {
		case <-p.done:
			return false
		default:
		}
		if p.cmd == nil || p.cmd.Process == nil {
			return false
		}
		actual, err := os.Stat("/proc/" + strconv.Itoa(p.cmd.Process.Pid) + "/exe")
		if err != nil {
			return false
		}
		expected, err := os.Stat(p.path)
		if err != nil || !os.SameFile(actual, expected) {
			return false
		}
	}
	if runtime == nil || runtime.cmd == nil || runtime.cmd.Process == nil {
		return false
	}
	if c.Admission != nil {
		status, err := c.Admission.Status(ctx)
		if err == nil && status.BundleID != id {
			return false
		}
	}
	identity, err := processStartTime(runtime.cmd.Process.Pid)
	if err != nil {
		return false
	}
	native, err := readRecoveryStatus(ctx, "/run/mister-runtime.sock", runtime.cmd.Process.Pid, identity, runtime.path)
	if err != nil {
		return false
	}
	return nativeSessionActive(native)
}

func (c *ProcessController) recoveryOwned(id string) bool {
	return c.recoveryOwnedLocked() && c.recoveryID == id && c.pendingGroup == id
}

// observeGroupReady samples readiness once. The supervisor tick calls it again
// until the stable window holds. New execution claims stay closed until that
// window accepts the group, so a game cannot start and make the idle sample
// fail. A runtime that is already in a finished session is accepted once the
// fence is confirmed. A confirmed session whose fence cannot be closed stays
// running with claims closed; the next tick retries the fence and does not
// stop the runtime. A process exit returns to the restart path. When the
// budget expires first and the group is neither idle-ready nor executing, the
// wedged group is stopped and the next start waits out the backoff.
func (c *ProcessController) observeGroupReady(ctx context.Context, id string) error {
	c.mu.Lock()
	owned := c.recoveryOwned(id)
	c.mu.Unlock()
	if !owned {
		return nil
	}
	claimCtx, claimCancel := context.WithTimeout(ctx, time.Second)
	fenceErr := closeRecoveryClaims(c, claimCtx)
	claimCancel()

	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	probeErr := groupReadyProbe(c, probeCtx, id)
	cancel()

	c.mu.Lock()
	owned = c.recoveryOwned(id)
	expired := owned && !c.currentTime().Before(c.groupReadyBy)
	c.mu.Unlock()
	if !owned {
		return nil
	}
	if errors.Is(probeErr, ErrProcessExited) {
		c.mu.Lock()
		c.recoveryID = ""
		c.groupReadyBy = time.Time{}
		c.groupReadySince = time.Time{}
		c.recoveryPIDs = nil
		c.mu.Unlock()
		return nil
	}
	// A lost or rejected /fence leaves claims open, so that sample is not
	// accepted. A nil error is the only confirmed close. A finished session
	// the runtime itself reports is kept: the fence is retried and the group
	// is not stopped. Opening claims later uses the same rule: an uncertain
	// or rejected clear does not accept the group.
	executing := errors.Is(probeErr, errRecoveryExecuting)
	if fenceErr != nil && executing {
		c.mu.Lock()
		c.groupReadySince = time.Time{}
		c.mu.Unlock()
		return nil
	}
	if fenceErr != nil {
		probeErr = fenceErr
	} else if probeErr == nil || executing {
		return c.acceptReadyRecovery(ctx, id, executing)
	}
	if !expired {
		c.mu.Lock()
		c.groupReadySince = time.Time{}
		c.mu.Unlock()
		return nil
	}
	return c.stopUnreadyRecovery(probeErr)
}

func (c *ProcessController) stopUnreadyRecovery(probeErr error) error {
	stopCtx, stopCancel := context.WithTimeout(context.Background(), StopGroupTimeout)
	stopErr := c.Stop(stopCtx)
	stopCancel()
	c.mu.Lock()
	c.recoveryID = ""
	c.groupReadyBy = time.Time{}
	c.groupReadySince = time.Time{}
	c.recoveryPIDs = nil
	if c.groupRestartDueLocked() {
		c.noteGroupRestartLocked(0)
	}
	c.mu.Unlock()
	if stopErr != nil {
		return fmt.Errorf("service group not ready: %v; cleanup: %w", probeErr, stopErr)
	}
	return fmt.Errorf("service group not ready: %w", probeErr)
}

// acceptReadyRecovery records an idle streak and accepts the group once that
// streak holds, or immediately when the runtime is already executing. Claims
// are opened before acceptance. A failed open leaves the group owned so the
// next sample retries; it does not stop a ready or busy group.
func (c *ProcessController) acceptReadyRecovery(ctx context.Context, id string, executing bool) error {
	c.mu.Lock()
	if !c.recoveryOwned(id) {
		c.mu.Unlock()
		return nil
	}
	if !executing {
		if c.groupReadySince.IsZero() {
			c.groupReadySince = c.currentTime()
		}
		if c.currentTime().Sub(c.groupReadySince) < c.readyStableDuration() {
			c.mu.Unlock()
			return nil
		}
	}
	c.mu.Unlock()
	openCtx, openCancel := context.WithTimeout(ctx, time.Second)
	err := openRecoveryClaims(c, openCtx)
	openCancel()
	if err != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.recoveryOwned(id) {
		return nil
	}
	if executing {
		log.Printf("accepting recovered service group %s during runtime execution", id)
	}
	c.acceptRecoveryLocked()
	return nil
}
