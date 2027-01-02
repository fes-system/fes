package kitsoftware

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
)

// Controller must verify that all former processes have exited before returning
// from Stop. Healthy verifies exact executable identities, native idle and actual
// launcher readiness. It must not treat process existence alone as readiness.
// Verify wraps software.ErrIncompatible for a release this base cannot run.
// Active is the release whose group was last started, or empty after Stop.
type Controller interface {
	Verify(context.Context, string) error
	Stop(context.Context) error
	Start(context.Context, string, Request) error
	Healthy(context.Context, string) error
	Active() string
}

// Admission owns the target lease reservation. Acquire never takes over a live
// execution owner. It is idempotent across agent restart and supervisor restart.
// Release is called only after durable completion, including failed-candidate
// recovery. Errors must retain the reservation and block execution.
type Admission interface {
	Acquire(context.Context, Request) error
	Release(context.Context, Request) error
}

// CatalogTransition preserves the stopped kit host's catalog across a software
// operation. Calls run under the existing activation worker and maintenance
// reservation, after every former process has exited. Process-only restarts do
// not call this interface.
type CatalogTransition interface {
	Apply(context.Context, Operation, string) error
	Recover(context.Context, Operation, string) error
}

type Engine struct {
	Repository Repository
	Controller Controller
	Admission  Admission
	Catalogs   CatalogTransition
	// ActivationReady supplements the service-group probe during Engine
	// startup. It does not change independent host or accepted-group recovery.
	ActivationReady func(context.Context, string) error
	// Gate rejects activation during appliance trial/pending/corrupt state.
	Gate func(context.Context) error
	// Factory is this image's own software. It runs in place of a selection
	// the image cannot run; empty keeps such a selection's verification error.
	Factory string
	// TrialStorageRefreshRequest is the persisted successor installed when an
	// appliance trial opens durable storage. That exact queued request must
	// reopen the bootstrap processes even if its held-back selection resolves
	// to the factory already running. It is not persisted or an activation.
	TrialStorageRefreshRequest string
	// HeldBack is the committed selection this image cannot run, and
	// HeldBackReason says why. The selection stays recorded for an image that
	// can run it.
	HeldBack, HeldBackReason string
	// blockedMaintenanceID tracks the failed operation whose agent maintenance
	// reservation has already been fenced to blocked, so Run retries /block on
	// transient failures without repeating it after success.
	blockedMaintenanceID string
	// Candidate startup and the first healthy observation share a 180-second
	// deadline, which begins after any catalog work. Readiness must then hold
	// for 10 seconds uninterrupted, polled every 250ms. A launcher that never
	// presents cannot be accepted.
	// Tests can use a virtual clock.
	Deadline, Stable, Poll time.Duration
	Now                    func() time.Time
	Wait                   func(context.Context, time.Duration) error
}

func (e *Engine) defaults() {
	if e.Deadline == 0 {
		e.Deadline = 180 * time.Second
	}
	if e.Stable == 0 {
		e.Stable = 10 * time.Second
	}
	if e.Poll == 0 {
		e.Poll = 250 * time.Millisecond
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.Wait == nil {
		e.Wait = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
}

func (e *Engine) health(ctx context.Context, id string, deadline time.Time) error {
	var since time.Time
	var last error
	var (
		probes             int
		healthyFailures    int
		activationFailures int
		maxHealthy         time.Duration
		maxActivation      time.Duration
		lastPhase          string
		lastLoggedPhase    string
		lastLoggedAt       time.Time
	)
	// Once readiness is observed before the startup deadline, allow that
	// observation its full stability interval. Polling and one bounded probe
	// need a little additional time to observe the end of the interval.
	end := deadline.Add(e.Stable + 5*e.Poll)
	for e.Now().Before(end) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if since.IsZero() && !e.Now().Before(deadline) {
			break
		}
		probes++
		probeCtx, cancel := context.WithTimeout(ctx, e.Poll*4)
		phase := "healthy"
		healthyStart := time.Now()
		err := e.Controller.Healthy(probeCtx, id)
		healthyDur := time.Since(healthyStart)
		if healthyDur > maxHealthy {
			maxHealthy = healthyDur
		}
		var activationDur time.Duration
		if err != nil {
			healthyFailures++
		} else if e.ActivationReady != nil {
			phase = "activation_ready"
			activationStart := time.Now()
			err = e.ActivationReady(probeCtx, id)
			activationDur = time.Since(activationStart)
			if activationDur > maxActivation {
				maxActivation = activationDur
			}
			if err != nil {
				activationFailures++
			}
		}
		probeErr := probeCtx.Err()
		if probeDeadline, ok := probeCtx.Deadline(); probeErr == nil && ok && !time.Now().Before(probeDeadline) {
			// The deadline has passed even if timer delivery is delayed.
			probeErr = context.DeadlineExceeded
		}
		cancel()
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		// A probe that returned after its own deadline cannot establish or
		// extend readiness, even if its final context-unaware step succeeded.
		// Retain process-exit identity if the probe also reported an exit.
		if probeErr != nil {
			err = errors.Join(err, probeErr)
		}
		if !e.Now().Before(end) {
			break
		}
		if err == nil {
			if since.IsZero() {
				if !e.Now().Before(deadline) {
					break
				}
				since = e.Now()
			}
			if e.Now().Sub(since) >= e.Stable {
				return nil
			}
		} else {
			since = time.Time{}
			last = err
			lastPhase = phase
			now := e.Now()
			if phase != lastLoggedPhase || lastLoggedAt.IsZero() || now.Sub(lastLoggedAt) >= 10*time.Second {
				log.Printf("software readiness probe failed for %s: phase=%s healthy=%s activation=%s err=%v",
					id, phase, healthyDur.Round(time.Millisecond), activationDur.Round(time.Millisecond), err)
				lastLoggedPhase = phase
				lastLoggedAt = now
			}
			// A dead process will not become ready by waiting. Let startup
			// replace it before the readiness deadline.
			if errors.Is(err, ErrProcessExited) {
				return err
			}
		}
		if err := e.Wait(ctx, e.Poll); err != nil {
			return err
		}
	}
	log.Printf("software readiness deadline exceeded for %s: probes=%d healthy_failures=%d activation_failures=%d max_healthy=%s max_activation=%s last_phase=%s last_err=%v",
		id, probes, healthyFailures, activationFailures, maxHealthy.Round(time.Millisecond), maxActivation.Round(time.Millisecond), lastPhase, last)
	return fmt.Errorf("software readiness deadline exceeded: %w", errors.Join(last, context.DeadlineExceeded))
}

func (e *Engine) switchTo(ctx context.Context, id string, request Request) error {
	// Hashing immutable release bytes is preparation, not service startup. Keep
	// the existing group running while it completes and honor caller cancellation.
	if err := e.Controller.Verify(ctx, id); err != nil {
		return err
	}
	return e.switchPrepared(ctx, id, request)
}

// prepareSelection verifies the release this image runs for the committed
// selection. A selection the image cannot run is held back and the image's
// factory software is prepared in its place. Other failures are returned.
func (e *Engine) prepareSelection(ctx context.Context, id string) (string, error) {
	err := e.Controller.Verify(ctx, id)
	if err == nil {
		e.HeldBack, e.HeldBackReason = "", ""
		return id, nil
	}
	if !errors.Is(err, software.ErrIncompatible) || e.Factory == "" || id == e.Factory {
		return id, err
	}
	e.HeldBack, e.HeldBackReason = id, err.Error()
	return e.Factory, e.Controller.Verify(ctx, e.Factory)
}

func (e *Engine) switchPrepared(ctx context.Context, id string, request Request) error {
	return e.switchPreparedAfterStop(ctx, id, request, nil)
}

func (e *Engine) switchPreparedAfterStop(ctx context.Context, id string, request Request, afterStop func(context.Context) error) error {
	if afterStop != nil {
		// Catalog work grows with the library and bounds itself. The startup
		// deadline below begins once it is done, so a large library leaves the
		// software its whole startup time.
		stopCtx, cancelStop := context.WithTimeout(ctx, e.Deadline)
		err := e.Controller.Stop(stopCtx)
		cancelStop()
		if err != nil {
			return fmt.Errorf("old processes did not exit: %w", err)
		}
		if err := afterStop(ctx); err != nil {
			return fmt.Errorf("prepare kit catalog: %w", err)
		}
	}
	startupCtx, cancelStartup := context.WithTimeout(ctx, e.Deadline)
	defer cancelStartup()
	healthCtx, cancelHealth := context.WithTimeout(ctx, e.Deadline+e.Stable+5*e.Poll)
	defer cancelHealth()
	deadline := e.Now().Add(e.Deadline)
	if afterStop == nil {
		if err := e.Controller.Stop(startupCtx); err != nil {
			return fmt.Errorf("old processes did not exit: %w", err)
		}
	}
	// Restart only until the first accepted readiness window. An exit during
	// native initialization and an exit observed by health share this deadline.
	// An exit after health returns is left for the supervisor tick. That tick
	// restarts a dead launcher without stopping the runtime or agent, and
	// restarts the whole group when the runtime or agent exits. The replacement
	// stays in recovery until this same readiness check holds. A runtime that
	// is already executing a finished session is accepted once the recovery
	// fence is confirmed. A confirmed session whose fence cannot be closed
	// stays running, and new execution claims stay closed until the group is
	// accepted. Every other Start error ends the attempt unchanged.
	var last error
	for e.Now().Before(deadline) {
		if err := startupCtx.Err(); err != nil {
			return err
		}
		err := e.Controller.Start(startupCtx, id, request)
		if err == nil {
			err = e.health(healthCtx, id, deadline)
		}
		if err == nil || !errors.Is(err, ErrProcessExited) {
			if err == nil && e.TrialStorageRefreshRequest == request.ID {
				e.TrialStorageRefreshRequest = ""
			}
			return err
		}
		last = err
		if err := e.Controller.Stop(startupCtx); err != nil {
			return fmt.Errorf("old processes did not exit: %w", err)
		}
		if err := e.Wait(startupCtx, e.Poll); err != nil {
			return err
		}
	}
	return fmt.Errorf("software readiness deadline exceeded: %w", errors.Join(last, context.DeadlineExceeded))
}

// Run advances at most one durable request. A process-wide worker lock prevents
// a concurrent poller mistaking a live activation for an interrupted one.
func (e *Engine) Run(ctx context.Context) error {
	unlock, err := e.Repository.WorkerLock()
	if err != nil {
		return err
	}
	defer unlock()
	e.defaults()
	s, err := e.Repository.Read()
	if err != nil {
		return err
	}
	if s.Pending == nil || s.Pending.ID != e.TrialStorageRefreshRequest || s.Pending.Phase != "queued" {
		// A cancelled, replaced or already completed successor cannot authorize
		// a bootstrap refresh. Spent recovery keeps its existing failure policy.
		e.TrialStorageRefreshRequest = ""
	}
	if s.Unreleased != nil {
		return e.release(ctx, *s.Unreleased)
	}
	if s.Pending == nil {
		return nil
	}
	op := *s.Pending
	if op.Phase == "blocked" {
		e.blockMaintenance(ctx, op.Request, op.Reason)
		return fmt.Errorf("software activation blocked: %s", op.Reason)
	}
	if e.Gate != nil {
		if err := e.Gate(ctx); err != nil {
			if op.Phase == "queued" {
				_ = transition(e.Repository, op, "queued", "queued", err.Error())
			}
			return err
		}
	}
	if err := e.Admission.Acquire(ctx, op.Request); err != nil {
		if op.Phase == "queued" {
			_ = transition(e.Repository, op, "queued", "queued", err.Error())
		}
		return err
	}
	if op.Phase == "recovering" {
		reason := "supervisor interrupted after recovery attempt was consumed"
		if err := transition(e.Repository, op, "recovering", "blocked", reason); err != nil {
			return err
		}
		e.blockMaintenance(ctx, op.Request, reason)
		return errors.New(reason)
	}
	reason := "interrupted software activation"
	// An interrupted applying operation has no live pre-stop source to inspect.
	// Its journal must prove whether catalog work was authorized. A fresh
	// request can skip catalog work when it restarts the actual active bundle.
	needsCatalog := op.Phase != "queued"
	if op.Phase == "queued" {
		err := e.Controller.Verify(ctx, op.Candidate)
		switch {
		case errors.Is(err, software.ErrIncompatible):
			return e.holdBack(ctx, op, "held back: "+err.Error())
		case err != nil:
			// No service was stopped. Preserve a diagnosable blocked request and its
			// reservation rather than repeatedly attempting an invalid artifact.
			if save := transition(e.Repository, op, "queued", "blocked", err.Error()); save != nil {
				return save
			}
			e.blockMaintenance(ctx, op.Request, err.Error())
			return err
		default:
			if err := transition(e.Repository, op, "queued", "applying", ""); err != nil {
				return err
			}
			var catalog func(context.Context) error
			source := e.Controller.Active()
			needsCatalog = op.Candidate != source
			if e.Catalogs != nil && needsCatalog {
				catalog = func(ctx context.Context) error { return e.Catalogs.Apply(ctx, op, source) }
			}
			err = e.switchPreparedAfterStop(ctx, op.Candidate, op.Request, catalog)
			if err == nil {
				if err = complete(e.Repository, op, "applying", "accepted", ""); err != nil {
					return err
				}
				e.HeldBack, e.HeldBackReason = "", ""
				return e.release(ctx, op.Request)
			}
			reason = err.Error()
		}
	}
	// A shutdown during candidate activation leaves applying durable. Spending
	// recovery with a cancelled context would prevent the next boot recovering.
	if err := ctx.Err(); err != nil {
		return err
	}
	// Persist the spent recovery attempt BEFORE stopping or starting anything.
	if err := transition(e.Repository, op, "applying", "recovering", reason); err != nil {
		return err
	}
	// The selection is the recovery target. If this image cannot run it, the
	// factory software takes its place and the selection is held back.
	id, err := e.prepareSelection(ctx, op.Previous)
	if err == nil {
		var catalog func(context.Context) error
		if e.Catalogs != nil && needsCatalog {
			catalog = func(ctx context.Context) error { return e.Catalogs.Recover(ctx, op, id) }
		}
		err = e.switchPreparedAfterStop(ctx, id, op.Request, catalog)
	}
	if err != nil {
		failure := fmt.Sprintf("candidate failed (%s); recovery failed: %v", reason, err)
		if save := transition(e.Repository, op, "recovering", "blocked", failure); save != nil {
			return save
		}
		e.blockMaintenance(ctx, op.Request, failure)
		return errors.New(failure)
	}
	if err := complete(e.Repository, op, "recovering", "recovered", reason); err != nil {
		return err
	}
	return e.release(ctx, op.Request)
}

// holdBack completes a queued activation whose candidate this image cannot
// run. The candidate never starts and no recovery attempt is spent. The
// selection keeps running and no service is touched, unless something else
// runs, as the factory software still does after an image change. Then the
// selection starts first while the request stays queued, so an interruption
// leaves Boot to start the selection exactly as it would anyway. Only a
// selection that fails to start blocks. The receipt reuses "recovered" so a
// supervisor from an older image can still read this state after a rollback.
func (e *Engine) holdBack(ctx context.Context, op Operation, reason string) error {
	id, err := e.prepareSelection(ctx, op.Previous)
	if err == nil && (id != e.Controller.Active() || e.TrialStorageRefreshRequest == op.ID) {
		err = e.switchPrepared(ctx, id, op.Request)
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		failure := fmt.Sprintf("%s; starting the selection failed: %v", reason, err)
		if save := transition(e.Repository, op, "queued", "blocked", failure); save != nil {
			return save
		}
		e.blockMaintenance(ctx, op.Request, failure)
		return errors.New(failure)
	}
	if err := complete(e.Repository, op, "queued", "recovered", reason); err != nil {
		return err
	}
	return e.release(ctx, op.Request)
}

func (e *Engine) blockMaintenance(ctx context.Context, req Request, reason string) {
	if req.ID == "" || e.blockedMaintenanceID == req.ID {
		return
	}
	if blocker, ok := e.Admission.(interface {
		Block(context.Context, Request, string) error
	}); ok {
		if err := blocker.Block(ctx, req, reason); err == nil {
			e.blockedMaintenanceID = req.ID
		}
	}
}

func (e *Engine) release(ctx context.Context, req Request) error {
	if err := e.Admission.Release(ctx, req); err != nil {
		return err
	}
	return e.Repository.Update(func(s *State) error {
		if s.Unreleased == nil || *s.Unreleased != req {
			return ErrConflict
		}
		s.Unreleased = nil
		return nil
	})
}

// Boot starts the committed selection while the agent queues admission before
// exposing sessions. Interrupted candidate activation consumes its one recovery
// before starting the prior release. A spent recovery never starts again.
func (e *Engine) Boot(ctx context.Context, boot Request) error {
	unlock, err := e.Repository.WorkerLock()
	if err != nil {
		return err
	}
	defer unlock()
	e.defaults()
	s, err := e.Repository.Read()
	if err != nil {
		return err
	}
	if s.Pending != nil && (s.Pending.Phase == "recovering" || s.Pending.Phase == "blocked") {
		op := *s.Pending
		if s.Pending.Phase == "recovering" {
			reason := "recovery interrupted by reboot"
			if err := transition(e.Repository, op, "recovering", "blocked", reason); err != nil {
				return err
			}
			op.Reason = reason
		}
		e.blockMaintenance(ctx, op.Request, op.Reason)
		return errors.New("software recovery exhausted; operator intervention required")
	}
	req := boot
	if s.Pending != nil {
		req = s.Pending.Request
	} else if s.Unreleased != nil {
		req = *s.Unreleased
	}
	recovering := s.Pending != nil && s.Pending.Phase == "applying"
	if recovering {
		if err := transition(e.Repository, *s.Pending, "applying", "recovering", "activation interrupted by reboot"); err != nil {
			return err
		}
	}
	// A selection this image cannot run is held back, and the image's factory
	// software starts in its place instead of blocking startup.
	id, err := e.prepareSelection(ctx, s.Selected)
	if err == nil {
		var catalog func(context.Context) error
		if recovering && e.Catalogs != nil {
			op := *s.Pending
			catalog = func(ctx context.Context) error { return e.Catalogs.Recover(ctx, op, id) }
		}
		err = e.switchPreparedAfterStop(ctx, id, req, catalog)
	}
	if err != nil {
		if recovering {
			_ = transition(e.Repository, *s.Pending, "recovering", "blocked", err.Error())
			e.blockMaintenance(ctx, req, err.Error())
		}
		return err
	}
	if err := e.Admission.Acquire(ctx, req); err != nil {
		return err
	}
	if recovering {
		if err := complete(e.Repository, *s.Pending, "recovering", "recovered", "activation interrupted by reboot"); err != nil {
			return err
		}
		return e.release(ctx, req)
	}
	if s.Unreleased != nil {
		return e.release(ctx, req)
	}
	if s.Pending != nil {
		return nil
	}
	return e.Admission.Release(ctx, req)
}

// StartFactory uses the same verified preparation and bounded startup as a
// selected release. Appliance-trial startup deliberately creates no software
// maintenance reservation so the OS confirmation lease remains available.
func (e *Engine) StartFactory(ctx context.Context, id string) error {
	e.defaults()
	return e.switchTo(ctx, id, Request{})
}
