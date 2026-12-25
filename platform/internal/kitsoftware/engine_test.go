package kitsoftware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
)

const testFactoryID = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
const testCandidateID = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

type fakeControl struct {
	starts, stops int
	active        string
	fail          map[string]bool
	stopErr       bool
	// incompatible names releases this base cannot run.
	incompatible map[string]bool
}

type timedHealthController struct {
	fakeControl
	health func() error
}

func (c *timedHealthController) Healthy(context.Context, string) error { return c.health() }

type contextHealthController struct {
	fakeControl
	health func(context.Context) error
}

func (c *contextHealthController) Healthy(ctx context.Context, _ string) error {
	return c.health(ctx)
}

func TestExpiredReadinessProbeNeverCountsAsHealthy(t *testing.T) {
	for _, lateWindow := range []bool{false, true} {
		t.Run(fmt.Sprintf("late_window=%v", lateWindow), func(t *testing.T) {
			start := time.Unix(100, 0)
			now := start
			var startedWindow bool
			c := &contextHealthController{}
			c.health = func(ctx context.Context) error {
				if lateWindow && now.Sub(start) < 59*time.Second {
					return errors.New("not ready")
				}
				if lateWindow && !startedWindow {
					startedWindow = true
					return nil
				}
				// Model a context-unaware final step returning success after the
				// bounded probe has expired, with enough elapsed time that the
				// expired sample would otherwise complete the stability window.
				<-ctx.Done()
				now = now.Add(10 * time.Second)
				return nil
			}
			e := &Engine{Controller: c, Poll: time.Millisecond, Now: func() time.Time { return now }, Wait: func(ctx context.Context, _ time.Duration) error {
				now = now.Add(time.Second)
				return ctx.Err()
			}}
			e.defaults()
			err := e.health(context.Background(), testCandidateID, start.Add(time.Minute))
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expired probe was accepted: %v", err)
			}
			if lateWindow && !startedWindow {
				t.Fatal("test did not begin the late stability window")
			}
		})
	}
}

func TestExpiredReadinessProbePreservesProcessExit(t *testing.T) {
	start := time.Unix(100, 0)
	c := &contextHealthController{health: func(ctx context.Context) error {
		<-ctx.Done()
		return ErrProcessExited
	}}
	e := &Engine{Controller: c, Poll: time.Millisecond, Now: func() time.Time { return start }}
	e.defaults()
	if err := e.health(context.Background(), testCandidateID, start.Add(time.Minute)); !errors.Is(err, ErrProcessExited) {
		t.Fatalf("expired probe hid the process exit: %v", err)
	}
}

func TestStartupDeadlineAndContinuousReadiness(t *testing.T) {
	for _, tc := range []struct {
		name       string
		readyAt    time.Duration
		failAt     time.Duration
		lateProbe  bool
		wantErr    bool
		wantFinish time.Duration
	}{
		{name: "ready at 179 seconds completes stability", readyAt: 179 * time.Second, wantFinish: 189 * time.Second},
		{name: "not ready by deadline", readyAt: 180 * time.Second, wantErr: true, wantFinish: 180 * time.Second},
		{name: "slow first probe ends after deadline", readyAt: 179 * time.Second, lateProbe: true, wantErr: true, wantFinish: 181 * time.Second},
		{name: "late readiness failure cannot restart window", readyAt: 179 * time.Second, failAt: 184 * time.Second, wantErr: true, wantFinish: 185 * time.Second},
		{name: "early readiness failure restarts window", readyAt: 175 * time.Second, failAt: 178 * time.Second, wantFinish: 189 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(100, 0)
			now := start
			c := &timedHealthController{}
			c.health = func() error {
				elapsed := now.Sub(start)
				if elapsed < tc.readyAt || (tc.failAt != 0 && elapsed == tc.failAt) {
					return errors.New("not ready")
				}
				if tc.lateProbe {
					now = now.Add(2 * time.Second)
				}
				return nil
			}
			e := &Engine{Controller: c, Poll: time.Second, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }}
			e.defaults()
			if e.Deadline != 180*time.Second || e.Stable != 10*time.Second {
				t.Fatalf("unexpected startup and stability defaults: %v %v", e.Deadline, e.Stable)
			}
			err := e.switchPrepared(context.Background(), testCandidateID, req())
			if (err != nil) != tc.wantErr {
				t.Fatalf("switch error = %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected readiness deadline error: %v", err)
			}
			if got := now.Sub(start); got != tc.wantFinish {
				t.Fatalf("finished at %v, want %v", got, tc.wantFinish)
			}
			if c.starts != 1 {
				t.Fatalf("started %d times", c.starts)
			}
		})
	}
}

func TestReadinessStabilityHonorsCallerCancellation(t *testing.T) {
	start := time.Unix(100, 0)
	now := start
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &timedHealthController{health: func() error {
		if now.Sub(start) < 59*time.Second {
			return errors.New("not ready")
		}
		return nil
	}}
	e := &Engine{Controller: c, Deadline: time.Minute, Poll: time.Second, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error {
		now = now.Add(d)
		if now.Sub(start) == 62*time.Second {
			cancel()
		}
		return ctx.Err()
	}}
	e.defaults()
	if err := e.switchPrepared(ctx, testCandidateID, req()); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancellation was not honored: %v", err)
	}
}

func TestLateReadinessFailureKeepsFailedRecoveryFenced(t *testing.T) {
	r, e, _, admission := setup(t)
	start := time.Unix(100, 0)
	now := start
	c := &timedHealthController{}
	c.health = func() error {
		elapsed := now.Sub(start)
		if c.active != testCandidateID || elapsed < 59*time.Second || elapsed >= 64*time.Second {
			return errors.New("not ready")
		}
		return nil
	}
	e.Controller = c
	e.Deadline = time.Minute
	e.Stable = 10 * time.Second
	e.Poll = time.Second
	e.Now = func() time.Time { return now }
	e.Wait = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
	if err := Queue(r, req()); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(context.Background()); err == nil {
		t.Fatal("failed candidate and recovery were accepted")
	}
	state, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending == nil || state.Pending.Phase != "blocked" || state.Selected != testFactoryID || admission.releases != 0 {
		t.Fatalf("failed recovery lost its fence: state=%+v releases=%d", state, admission.releases)
	}
}

func (f *fakeControl) Verify(_ context.Context, id string) error {
	if f.incompatible[id] {
		return fmt.Errorf("%w: release does not accept required interface menu.fes.video.menu-blitter 1.0", software.ErrIncompatible)
	}
	return nil
}
func (f *fakeControl) Active() string { return f.active }
func (f *fakeControl) Stop(context.Context) error {
	f.stops++
	if f.stopErr {
		return errors.New("stuck process")
	}
	return nil
}
func (f *fakeControl) Start(_ context.Context, id string, _ Request) error {
	f.starts++
	f.active = id
	return nil
}
func (f *fakeControl) Healthy(_ context.Context, id string) error {
	if f.fail[id] {
		return errors.New("not ready")
	}
	return nil
}

type fakeAdmission struct {
	busy, failRelease  bool
	acquires, releases int
}

func (f *fakeAdmission) Acquire(context.Context, Request) error {
	f.acquires++
	if f.busy {
		return ErrBusy
	}
	return nil
}
func (f *fakeAdmission) Release(context.Context, Request) error {
	f.releases++
	if f.failRelease {
		return errors.New("agent down")
	}
	return nil
}
func setup(t *testing.T) (*FileRepository, *Engine, *fakeControl, *fakeAdmission) {
	t.Helper()
	r, err := OpenRepository(filepath.Join(t.TempDir(), "state"), testFactoryID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	c := &fakeControl{fail: map[string]bool{}}
	a := &fakeAdmission{}
	now := time.Unix(100, 0)
	e := &Engine{Repository: r, Controller: c, Admission: a, Deadline: time.Second, Stable: 200 * time.Millisecond, Poll: 100 * time.Millisecond, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }}
	return r, e, c, a
}
func req() Request {
	return Request{ID: strings.Repeat("a", 64), Candidate: testCandidateID, Requester: "host1", Generation: 0}
}

// slowAgentStartControl models the agent's persistent core-library recovery,
// which finishes before its HTTP listener can answer readiness checks.
type slowAgentStartControl struct {
	*fakeControl
	now, startAt, firstHealthyAt *time.Time
	verifyDelay                  time.Duration
}

func (c *slowAgentStartControl) Start(ctx context.Context, id string, request Request) error {
	*c.startAt = *c.now
	*c.now = c.now.Add(c.verifyDelay)
	return c.fakeControl.Start(ctx, id, request)
}

func (c *slowAgentStartControl) Healthy(ctx context.Context, id string) error {
	if c.firstHealthyAt.IsZero() {
		*c.firstHealthyAt = *c.now
	}
	return c.fakeControl.Healthy(ctx, id)
}

func TestBootAndActivationAllowCoreLibraryVerificationBeforeHealthy(t *testing.T) {
	for _, operation := range []string{"boot", "activation"} {
		t.Run(operation, func(t *testing.T) {
			r, err := OpenRepository(filepath.Join(t.TempDir(), "state"), testFactoryID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { r.Close() })

			now := time.Unix(100, 0)
			startAt := time.Time{}
			firstHealthyAt := time.Time{}
			control := &slowAgentStartControl{
				fakeControl:    &fakeControl{fail: map[string]bool{}},
				now:            &now,
				startAt:        &startAt,
				firstHealthyAt: &firstHealthyAt,
				verifyDelay:    75 * time.Second,
			}
			e := &Engine{
				Repository: r,
				Controller: control,
				Admission:  &fakeAdmission{},
				Now:        func() time.Time { return now },
				Wait: func(ctx context.Context, d time.Duration) error {
					now = now.Add(d)
					return ctx.Err()
				},
			}

			if operation == "activation" {
				if err := Queue(r, req()); err != nil {
					t.Fatal(err)
				}
				err = e.Run(context.Background())
			} else {
				err = e.Boot(context.Background(), req())
			}
			if err != nil {
				t.Fatalf("startup failed after pre-health verification: %v", err)
			}
			if e.Deadline != 3*time.Minute {
				t.Fatalf("startup deadline = %s, want 3m", e.Deadline)
			}
			if firstHealthyAt.Sub(startAt) < control.verifyDelay {
				t.Fatalf("health checked before verification finished: start=%s first health=%s", startAt, firstHealthyAt)
			}
			if now.Sub(firstHealthyAt) < 10*time.Second {
				t.Fatalf("readiness was not stable for 10 seconds: first health=%s return=%s", firstHealthyAt, now)
			}
		})
	}
}

// Issue #1469: after an image rollback is confirmed, the supervisor queues a
// refresh of the selection so the agent reopens the now-bound durable library.
// On Kit A that cold library verification held the agent's listener for about
// a minute, so the refresh missed the former 60-second startup budget twice
// (candidate, then its one recovery) and left the kit fenced with the selected
// group healthy. This replays that timeline through the reconcile path.
func TestPostRollbackReconcileWithDurableLibraryIsAccepted(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deadline time.Duration
		blocked  bool
	}{
		{name: "former 60s budget reproduces the fence", deadline: time.Minute, blocked: true},
		{name: "current budget accepts the refresh", blocked: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := OpenRepository(filepath.Join(t.TempDir(), "state"), testFactoryID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { r.Close() })
			now := time.Unix(100, 0)
			startAt, firstHealthyAt := time.Time{}, time.Time{}
			// The trial boot already runs the selection without durable storage.
			control := &slowAgentStartControl{
				fakeControl:    &fakeControl{fail: map[string]bool{}, active: testFactoryID},
				now:            &now,
				startAt:        &startAt,
				firstHealthyAt: &firstHealthyAt,
				// Kit A: restart at 00:01:41, storage bound at 00:01:46, the
				// first attempt was still not ready when stopped at 00:02:48.
				verifyDelay: 62 * time.Second,
			}
			admission := &fakeAdmission{}
			refresh := Request{ID: strings.Repeat("c", 64), Candidate: testFactoryID, Requester: "host1"}
			e := &Engine{
				Repository:                 r,
				Controller:                 control,
				Admission:                  admission,
				Deadline:                   tc.deadline,
				TrialStorageRefreshRequest: refresh.ID,
				Now:                        func() time.Time { return now },
				Wait: func(ctx context.Context, d time.Duration) error {
					now = now.Add(d)
					return ctx.Err()
				},
			}
			if err := Queue(r, refresh); err != nil {
				t.Fatal(err)
			}
			runErr := e.Run(context.Background())
			state, err := r.Read()
			if err != nil {
				t.Fatal(err)
			}
			if tc.blocked {
				if runErr == nil || !strings.Contains(runErr.Error(), "recovery failed") || state.Pending == nil || state.Pending.Phase != "blocked" || admission.releases != 0 {
					t.Fatalf("former budget did not reproduce #1469: err=%v state=%+v releases=%d", runErr, state.Pending, admission.releases)
				}
				return
			}
			if runErr != nil {
				t.Fatalf("post-rollback refresh failed: %v", runErr)
			}
			if state.Pending != nil || state.Unreleased != nil || state.Selected != testFactoryID || admission.releases != 1 {
				t.Fatalf("refresh left the kit fenced: pending=%+v unreleased=%+v selected=%s releases=%d", state.Pending, state.Unreleased, state.Selected, admission.releases)
			}
			if receipt := state.Receipts[refresh.ID]; receipt.Result != "accepted" {
				t.Fatalf("refresh receipt = %+v, want accepted without spending recovery", receipt)
			}
			if control.starts != 1 || e.TrialStorageRefreshRequest != "" {
				t.Fatalf("starts=%d refresh=%q, want one start and a consumed refresh", control.starts, e.TrialStorageRefreshRequest)
			}
			if now.Sub(firstHealthyAt) < 10*time.Second {
				t.Fatalf("readiness was not stable for 10 seconds: first health=%s return=%s", firstHealthyAt, now)
			}
		})
	}
}

func TestQueuePersistenceAndCAS(t *testing.T) {
	r, _, _, _ := setup(t)
	if err := Queue(r, req()); err != nil {
		t.Fatal(err)
	}
	r2, err := OpenRepository(r.root, strings.Repeat("d", 64))
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if err := Queue(r2, req()); err != nil {
		t.Fatal(err)
	}
	other := req()
	other.ID = strings.Repeat("b", 64)
	if !errors.Is(Queue(r2, other), ErrConflict) {
		t.Fatal("competing request accepted")
	}
	if !errors.Is(Cancel(r2, strings.Repeat("a", 64), 1), ErrConflict) {
		t.Fatal("stale cancellation accepted")
	}
	if err := Cancel(r2, strings.Repeat("a", 64), 0); err != nil {
		t.Fatal(err)
	}
	if err := Queue(r2, req()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if s.Pending != nil || s.Receipts[strings.Repeat("a", 64)].Result != "cancelled" {
		t.Fatal(s)
	}
}
func TestBusyDoesNotStopAndSuccessPersists(t *testing.T) {
	r, e, c, a := setup(t)
	Queue(r, req())
	a.busy = true
	if !errors.Is(e.Run(context.Background()), ErrBusy) || c.stops != 0 {
		t.Fatal("busy activation touched services")
	}
	a.busy = false
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if s.Selected != testCandidateID || s.Previous != testFactoryID || s.Generation != 1 || s.Pending != nil || a.releases != 1 {
		t.Fatal(s)
	}
	if err := Queue(r, req()); err != nil {
		t.Fatal("lost reply not idempotent", err)
	}
}
func TestFailedCandidateRecoversOnlyOnce(t *testing.T) {
	r, e, c, _ := setup(t)
	Queue(r, req())
	c.fail[testCandidateID] = true
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if s.Selected != testFactoryID || s.Receipts[strings.Repeat("a", 64)].Result != "recovered" || c.starts != 2 {
		t.Fatal(s, c)
	}
	e.Run(context.Background())
	if c.starts != 2 {
		t.Fatal("candidate retried")
	}
}
func TestInterruptedCandidateAndSpentRecovery(t *testing.T) {
	for _, phase := range []string{"applying", "recovering"} {
		t.Run(phase, func(t *testing.T) {
			r, e, c, _ := setup(t)
			Queue(r, req())
			r.Update(func(s *State) error { s.Pending.Phase = phase; return nil })
			err := e.Run(context.Background())
			s, _ := r.Read()
			if phase == "applying" {
				if err != nil || c.active != testFactoryID || c.starts != 1 {
					t.Fatal(err, c)
				}
			} else {
				if err == nil || c.starts != 0 || s.Pending.Phase != "blocked" {
					t.Fatal(err, c, s)
				}
			}
		})
	}
}
func TestStuckOldProcessNeverStartsReplacement(t *testing.T) {
	r, e, c, _ := setup(t)
	Queue(r, req())
	c.stopErr = true
	if e.Run(context.Background()) == nil {
		t.Fatal("stuck old processes accepted")
	}
	s, _ := r.Read()
	if c.starts != 0 || s.Pending.Phase != "blocked" {
		t.Fatal(c, s)
	}
}
func TestReleaseFailureResumesAfterDurableAcceptance(t *testing.T) {
	r, e, c, a := setup(t)
	Queue(r, req())
	a.failRelease = true
	if e.Run(context.Background()) == nil {
		t.Fatal("release error lost")
	}
	s, _ := r.Read()
	if s.Selected != testCandidateID || s.Unreleased == nil {
		t.Fatal(s)
	}
	a.failRelease = false
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ = r.Read()
	if s.Unreleased != nil || c.starts != 1 {
		t.Fatal(s, c)
	}
}
func TestCorruptStateFailsClosed(t *testing.T) {
	r, _, _, _ := setup(t)
	if err := r.Update(func(s *State) error { s.Selected = ""; return nil }); err == nil {
		t.Fatal("invalid state persisted")
	}
}
func TestConcurrentWorkerRejected(t *testing.T) {
	r, e, _, _ := setup(t)
	unlock, err := r.WorkerLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if !errors.Is(e.Run(context.Background()), ErrBusy) {
		t.Fatal("concurrent worker admitted")
	}
}

type cancellingControl struct {
	*fakeControl
	cancel context.CancelFunc
}

func (c *cancellingControl) Start(ctx context.Context, id string, r Request) error {
	err := c.fakeControl.Start(ctx, id, r)
	c.cancel()
	return err
}
func TestShutdownDoesNotSpendRecoveryWithCancelledContext(t *testing.T) {
	r, e, c, _ := setup(t)
	if err := Queue(r, req()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Controller = &cancellingControl{fakeControl: c, cancel: cancel}
	if !errors.Is(e.Run(ctx), context.Canceled) {
		t.Fatal("shutdown cancellation lost")
	}
	s, _ := r.Read()
	if s.Pending == nil || s.Pending.Phase != "applying" || c.starts != 1 {
		t.Fatal("shutdown spent recovery", s, c)
	}
}

type exitingControl struct {
	*fakeControl
	remaining int
}

func (c *exitingControl) Healthy(context.Context, string) error {
	if c.remaining > 0 {
		c.remaining--
		return fmt.Errorf("agent exited: %w", ErrProcessExited)
	}
	return nil
}

func TestStartupRestartsExitedProcessBeforeAcceptance(t *testing.T) {
	_, e, c, _ := setup(t)
	control := &exitingControl{fakeControl: c, remaining: 1}
	e.Controller = control
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	if control.starts != 2 {
		t.Fatal(control.starts)
	}
}

// nativeInitExitControl reports the runtime dying inside Start, which is how
// waitNativeInitialization surfaces an exit before the protocol socket answers.
type nativeInitExitControl struct {
	*fakeControl
	exits   int
	now     func() time.Time
	at      []time.Time
	order   []string
	other   error
	healths int
}

func (c *nativeInitExitControl) Stop(ctx context.Context) error {
	c.order = append(c.order, "stop")
	return c.fakeControl.Stop(ctx)
}
func (c *nativeInitExitControl) Start(_ context.Context, id string, _ Request) error {
	c.order = append(c.order, "start")
	c.at = append(c.at, c.now())
	c.starts++
	c.active = id
	if c.other != nil {
		return c.other
	}
	if c.exits != 0 {
		if c.exits > 0 {
			c.exits--
		}
		return fmt.Errorf("runtime exited during native initialization: %w", ErrProcessExited)
	}
	return nil
}
func (c *nativeInitExitControl) Healthy(ctx context.Context, id string) error {
	c.healths++
	return c.fakeControl.Healthy(ctx, id)
}

func TestNativeInitializationExitRetriesWithinStartupDeadline(t *testing.T) {
	t.Run("once", func(t *testing.T) {
		_, e, c, _ := setup(t)
		control := &nativeInitExitControl{fakeControl: c, exits: 1, now: e.Now}
		e.Controller = control
		if err := e.StartFactory(context.Background(), testFactoryID); err != nil {
			t.Fatal(err)
		}
		if control.starts != 2 || control.healths == 0 {
			t.Fatalf("starts=%d healths=%d", control.starts, control.healths)
		}
		if strings.Join(control.order, ",") != "stop,start,stop,start" {
			t.Fatal(control.order)
		}
		if control.at[1].Sub(control.at[0]) >= e.Deadline {
			t.Fatal("retry reset startup deadline")
		}
	})
	t.Run("deadline", func(t *testing.T) {
		_, e, c, _ := setup(t)
		control := &nativeInitExitControl{fakeControl: c, exits: -1, now: e.Now}
		e.Controller = control
		err := e.StartFactory(context.Background(), testFactoryID)
		if err == nil || !errors.Is(err, ErrProcessExited) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "software readiness deadline exceeded") {
			t.Fatal(err)
		}
		if control.starts < 2 || control.healths != 0 || control.stops != control.starts+1 {
			t.Fatalf("starts=%d stops=%d healths=%d", control.starts, control.stops, control.healths)
		}
		for _, at := range control.at {
			if !at.Before(control.at[0].Add(e.Deadline)) {
				t.Fatal("retry reset startup deadline", control.at)
			}
		}
	})
	t.Run("other", func(t *testing.T) {
		_, e, c, _ := setup(t)
		sentinel := errors.New("menu selection missing")
		control := &nativeInitExitControl{fakeControl: c, other: sentinel, now: e.Now}
		e.Controller = control
		err := e.StartFactory(context.Background(), testFactoryID)
		if err != sentinel || control.starts != 1 || control.healths != 0 || strings.Join(control.order, ",") != "stop,start" {
			t.Fatal(err, control.starts, control.healths, control.order)
		}
	})
}

type slowVerifiedController struct {
	fakeControl
	t                 *testing.T
	now               *time.Time
	verificationCount map[string]int
	startsAt          map[string][]time.Time
	neverReady        bool
}

func (c *slowVerifiedController) Verify(ctx context.Context, id string) error {
	if _, ok := ctx.Deadline(); ok {
		c.t.Fatal("verification shares startup deadline")
	}
	c.verificationCount[id]++
	*c.now = c.now.Add(2 * time.Minute)
	return nil
}
func (c *slowVerifiedController) Start(ctx context.Context, id string, r Request) error {
	if _, ok := ctx.Deadline(); !ok {
		c.t.Fatal("startup has no deadline")
	}
	c.startsAt[id] = append(c.startsAt[id], *c.now)
	*c.now = c.now.Add(15 * time.Second)
	return c.fakeControl.Start(ctx, id, r)
}
func (c *slowVerifiedController) Healthy(ctx context.Context, id string) error {
	if id == testCandidateID || c.neverReady {
		return ErrProcessExited
	}
	return nil
}
func TestSlowPreparationDoesNotStarveSingleRecoveryReadiness(t *testing.T) {
	for _, failRecovery := range []bool{false, true} {
		t.Run(fmt.Sprint(failRecovery), func(t *testing.T) {
			r, e, _, a := setup(t)
			now := time.Unix(100, 0)
			c := &slowVerifiedController{t: t, now: &now, verificationCount: map[string]int{}, startsAt: map[string][]time.Time{}, neverReady: failRecovery}
			e.Controller = c
			e.Deadline = time.Minute
			e.Stable = 10 * time.Second
			e.Poll = time.Second
			e.Now = func() time.Time { return now }
			e.Wait = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
			if err := Queue(r, req()); err != nil {
				t.Fatal(err)
			}
			err := e.Run(context.Background())
			if (err != nil) != failRecovery {
				t.Fatalf("failure=%v: %v", failRecovery, err)
			}
			state, _ := r.Read()
			if state.Selected != testFactoryID || state.Generation != 0 {
				t.Fatal("selection changed", state)
			}
			for _, id := range []string{testCandidateID, testFactoryID} {
				if c.verificationCount[id] != 1 {
					t.Fatalf("%s verified %d times", id, c.verificationCount[id])
				}
				starts := c.startsAt[id]
				for _, started := range starts {
					if started.Sub(starts[0]) >= time.Minute {
						t.Fatal("retry reset startup deadline")
					}
				}
			}
			if failRecovery {
				if state.Pending == nil || state.Pending.Phase != "blocked" || a.releases != 0 {
					t.Fatal(state, a)
				}
			} else if state.Pending != nil || state.Receipts[req().ID].Result != "recovered" || a.releases != 1 {
				t.Fatal(state, a)
			}
			starts := c.starts
			_ = e.Run(context.Background())
			if c.starts != starts {
				t.Fatal("spent recovery retried")
			}
		})
	}
}

func TestFactoryPreparationUsesSharedStartupDeadlineWithoutAdmission(t *testing.T) {
	for _, neverReady := range []bool{false, true} {
		t.Run(fmt.Sprint(neverReady), func(t *testing.T) {
			now := time.Unix(100, 0)
			c := &slowVerifiedController{t: t, now: &now, verificationCount: map[string]int{}, startsAt: map[string][]time.Time{}, neverReady: neverReady}
			e := &Engine{Controller: c, Deadline: time.Minute, Stable: 10 * time.Second, Poll: time.Second, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }}
			err := e.StartFactory(context.Background(), testFactoryID)
			if (err != nil) != neverReady {
				t.Fatalf("neverReady=%v: %v", neverReady, err)
			}
			if c.verificationCount[testFactoryID] != 1 {
				t.Fatal("factory retries reverified")
			}
			starts := c.startsAt[testFactoryID]
			for _, start := range starts {
				if start.Sub(starts[0]) >= time.Minute {
					t.Fatal("factory retry reset deadline")
				}
			}
		})
	}
}

const testSelectedID = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

// selectRelease commits id as the selection, as an earlier image accepted it.
func selectRelease(t *testing.T, r *FileRepository, id string) {
	t.Helper()
	if err := r.Update(func(s *State) error { s.Previous, s.Selected = s.Selected, id; s.Generation++; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestBootHoldsBackSelectionThisImageCannotRun(t *testing.T) {
	r, e, c, a := setup(t)
	selectRelease(t, r, testSelectedID)
	c.incompatible = map[string]bool{testSelectedID: true}
	if err := e.Boot(context.Background(), req()); err == nil || !errors.Is(err, software.ErrIncompatible) {
		t.Fatal("without a factory the incompatible selection must keep its error", err)
	}
	if c.starts != 0 {
		t.Fatal("incompatible selection started", c)
	}
	e.Factory = testFactoryID
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if c.active != testFactoryID || c.starts != 1 || s.Selected != testSelectedID || a.releases != 1 {
		t.Fatal("factory software did not replace the held-back selection", c, s, a)
	}
	if e.HeldBack != testSelectedID || !strings.Contains(e.HeldBackReason, "menu.fes.video.menu-blitter") {
		t.Fatal("held-back selection not reported", e.HeldBack, e.HeldBackReason)
	}
	c.incompatible = nil
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	if c.active != testSelectedID || e.HeldBack != "" || e.HeldBackReason != "" {
		t.Fatal("a runnable selection stayed held back", c, e.HeldBack)
	}
}

func TestQueuedCandidateThisImageCannotRunIsHeldBack(t *testing.T) {
	r, e, c, a := setup(t)
	e.Factory = testFactoryID
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	starts, stops, releases := c.starts, c.stops, a.releases
	c.incompatible = map[string]bool{testCandidateID: true}
	if err := Queue(r, req()); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	receipt := s.Receipts[req().ID]
	if receipt.Result != "recovered" || !strings.HasPrefix(receipt.Reason, "held back: ") || !strings.Contains(receipt.Reason, "menu.fes.video.menu-blitter 1.0") {
		t.Fatal("held-back candidate not recorded", receipt)
	}
	if s.Pending != nil || s.Unreleased != nil || s.Selected != testFactoryID || s.Generation != 0 {
		t.Fatal("held-back candidate changed the selection or kept the request", s)
	}
	if c.starts != starts || c.stops != stops || a.releases != releases+1 {
		t.Fatal("held-back candidate touched services or kept its reservation", c, a)
	}
	if e.HeldBack != "" {
		t.Fatal("a refused candidate is not a held-back selection", e.HeldBack)
	}
}

func TestRestoreAfterImageChangeKeepsFactoryForHeldBackSelection(t *testing.T) {
	r, e, c, a := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	// The trial boot ran the factory software. Confirmation queues the
	// committed selection again, which the new image cannot run.
	c.active = testFactoryID
	c.incompatible = map[string]bool{testSelectedID: true}
	state, _ := r.Read()
	restore := Request{ID: strings.Repeat("b", 64), Candidate: testSelectedID, Requester: "kit-software-supervisor", Generation: state.Generation}
	if err := Queue(r, restore); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if c.starts != 0 || c.stops != 0 || c.active != testFactoryID || s.Selected != testSelectedID || a.releases != 1 {
		t.Fatal("restore of a held-back selection replaced the factory software", c, s, a)
	}
	if s.Receipts[restore.ID].Result != "recovered" || e.HeldBack != testSelectedID {
		t.Fatal("held-back restore not recorded", s.Receipts[restore.ID], e.HeldBack)
	}
}

func TestHeldBackCandidateAfterImageChangeStartsRunnableSelection(t *testing.T) {
	r, e, c, a := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	c.active = testFactoryID
	c.incompatible = map[string]bool{testCandidateID: true}
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if c.active != testSelectedID || c.starts != 1 || s.Selected != testSelectedID || a.releases != 1 {
		t.Fatal("the runnable selection did not replace the factory software", c, s, a)
	}
	if receipt := s.Receipts[queued.ID]; receipt.Result != "recovered" || !strings.HasPrefix(receipt.Reason, "held back: ") {
		t.Fatal("held-back candidate not recorded", receipt)
	}
}

func TestRecoveryRunsFactoryWhenSelectionIsHeldBack(t *testing.T) {
	r, e, c, a := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	c.incompatible = map[string]bool{testSelectedID: true}
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	c.fail[testCandidateID] = true
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if c.active != testFactoryID || s.Selected != testSelectedID || s.Previous != testFactoryID || s.Generation != queued.Generation || s.Receipts[queued.ID].Result != "recovered" || a.releases != 2 {
		t.Fatal("failed candidate did not recover to the factory software", c, s, a)
	}
	if e.HeldBack != testSelectedID || !strings.Contains(e.HeldBackReason, "menu.fes.video.menu-blitter") {
		t.Fatal("held-back selection not reported after recovery", e.HeldBack, e.HeldBackReason)
	}
}

func TestInterruptedActivationBootPreservesHeldBackSelection(t *testing.T) {
	r, e, c, a := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	c.incompatible = map[string]bool{testSelectedID: true}
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	if err := transition(r, *mustStatePending(t, r), "queued", "applying", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	state, _ = r.Read()
	if state.Selected != testSelectedID || state.Previous != testFactoryID || state.Generation != queued.Generation || state.Pending != nil || state.Receipts[queued.ID].Result != "recovered" || a.releases != 2 || c.active != testFactoryID {
		t.Fatal("interrupted activation did not preserve the held-back selection", state, c, a)
	}
	if e.HeldBack != testSelectedID || !strings.Contains(e.HeldBackReason, "menu.fes.video.menu-blitter") {
		t.Fatal("interrupted activation lost held-back status", e.HeldBack, e.HeldBackReason)
	}
}

func mustStatePending(t *testing.T, r Repository) *Operation {
	t.Helper()
	s, err := r.Read()
	if err != nil || s.Pending == nil {
		t.Fatalf("pending operation unavailable: %+v, %v", s, err)
	}
	return s.Pending
}

func TestBlockedCancelKeepsExactMaintenanceForSupervisorRelease(t *testing.T) {
	r, e, _, a := setup(t)
	selectRelease(t, r, testSelectedID)
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	if err := transition(r, *mustStatePending(t, r), "queued", "blocked", "candidate and recovery failed"); err != nil {
		t.Fatal(err)
	}
	if err := cancelBlocked(r, queued.ID, queued.Generation, softwarecontrol.ReasonBlockedCancel); err != nil {
		t.Fatal(err)
	}
	state, _ = r.Read()
	if state.Selected != testSelectedID || state.Previous != testFactoryID || state.Generation != queued.Generation || state.Pending != nil || state.Unreleased == nil || *state.Unreleased != queued || state.Receipts[queued.ID].Result != "recovered" || state.Receipts[queued.ID].Reason != softwarecontrol.ReasonBlockedCancel {
		t.Fatal("blocked cancellation did not preserve the selection and exact maintenance release", state)
	}
	if err := validateState(state); err != nil {
		t.Fatal("cancelled unreleased completion is invalid", err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatal("supervisor could not release blocked cancellation", err)
	}
	state, _ = r.Read()
	if state.Unreleased != nil || state.Selected != testSelectedID || state.Generation != queued.Generation || a.releases != 1 {
		t.Fatal("supervisor did not finish the exact reservation", state, a)
	}
}

func TestAcceptedCandidateEndsHoldBack(t *testing.T) {
	r, e, c, _ := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	c.incompatible = map[string]bool{testSelectedID: true}
	if err := e.Boot(context.Background(), req()); err != nil {
		t.Fatal(err)
	}
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Read()
	if c.active != testCandidateID || s.Selected != testCandidateID || e.HeldBack != "" || e.HeldBackReason != "" {
		t.Fatal("accepted candidate left the old selection held back", c, s, e.HeldBack)
	}
}

func TestHeldBackCandidateInterruptedWhileSelectionStartsStaysQueued(t *testing.T) {
	r, e, c, a := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	c.active = testFactoryID
	c.incompatible = map[string]bool{testCandidateID: true}
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	// Shutdown arrives while the selection replaces the factory software.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Controller = &cancellingControl{fakeControl: c, cancel: cancel}
	if !errors.Is(e.Run(ctx), context.Canceled) {
		t.Fatal("shutdown cancellation lost")
	}
	s, _ := r.Read()
	if s.Pending == nil || s.Pending.Phase != "queued" {
		t.Fatal("an interrupted hold-back spent recovery", s.Pending)
	}
	// The next boot starts the selection, as it would anyway, and the request
	// then completes without touching services again.
	e.Controller = c
	if err := e.Boot(context.Background(), Request{ID: strings.Repeat("9", 64), Candidate: testFactoryID, Requester: "kit-software-supervisor"}); err != nil {
		t.Fatal(err)
	}
	if c.active != testSelectedID {
		t.Fatal("boot did not start the selection", c)
	}
	starts := c.starts
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, _ = r.Read()
	if s.Pending != nil || s.Receipts[queued.ID].Result != "recovered" || c.starts != starts || c.active != testSelectedID || a.releases == 0 {
		t.Fatal("held-back request did not complete after the reboot", s, c, a)
	}
}

func TestHeldBackCandidateBlocksOnlyWhenSelectionFailsToStart(t *testing.T) {
	r, e, c, _ := setup(t)
	e.Factory = testFactoryID
	selectRelease(t, r, testSelectedID)
	c.active = testFactoryID
	c.incompatible = map[string]bool{testCandidateID: true}
	c.fail[testSelectedID] = true
	state, _ := r.Read()
	queued := req()
	queued.Generation = state.Generation
	if err := Queue(r, queued); err != nil {
		t.Fatal(err)
	}
	if e.Run(context.Background()) == nil {
		t.Fatal("a selection that never became ready was accepted")
	}
	s, _ := r.Read()
	if s.Pending == nil || s.Pending.Phase != "blocked" || !strings.HasPrefix(s.Pending.Reason, "held back: ") || !strings.Contains(s.Pending.Reason, "starting the selection failed") {
		t.Fatal("failed selection start not recorded", s.Pending)
	}
}

// contractCheckingControl exercises the real release compatibility check while
// Engine.Boot decides whether to start the selection or the image's factory.
type contractCheckingControl struct {
	*fakeControl
	base     software.Compatibility
	releases map[string]software.Manifest
}

func (c *contractCheckingControl) Verify(_ context.Context, id string) error {
	return c.releases[id].Compatible(c.base)
}

func TestBootHoldsBackLauncherABIMismatchInBothDirections(t *testing.T) {
	old, _, _ := softwareFixture(t, "fes-kit-base-v1-old")
	newRelease, _, _ := softwareFixture(t, "fes-kit-base-v2-new")
	for _, tc := range []struct {
		name              string
		factory, selected software.Release
	}{
		{"old image with new launcher", old, newRelease},
		{"new image with old launcher", newRelease, old},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, engine, fake, _ := setup(t)
			selectRelease(t, r, tc.selected.ID)
			control := &contractCheckingControl{
				fakeControl: fake,
				base:        software.Compatibility{Board: "de10-nano", Architecture: "armv7", BaseContract: tc.factory.Manifest.BaseContract, Interfaces: map[string]string{"runtime": "1"}},
				releases:    map[string]software.Manifest{tc.factory.ID: tc.factory.Manifest, tc.selected.ID: tc.selected.Manifest},
			}
			engine.Controller, engine.Factory = control, tc.factory.ID
			if err := engine.Boot(context.Background(), req()); err != nil {
				t.Fatal(err)
			}
			state, err := r.Read()
			if err != nil || fake.active != tc.factory.ID || fake.starts != 1 || state.Selected != tc.selected.ID || engine.HeldBack != tc.selected.ID || !strings.Contains(engine.HeldBackReason, "base contract") {
				t.Fatalf("active=%s starts=%d state=%+v held=%s reason=%s err=%v", fake.active, fake.starts, state, engine.HeldBack, engine.HeldBackReason, err)
			}
		})
	}
}

func TestBootHoldsBackDE25ScanoutCohortInBothDirections(t *testing.T) {
	const key = "menu.fes.fabric.de25-scanout"
	release := func(base, minor string) software.Release {
		r, _, _ := softwareFixture(t, base)
		r.Manifest.Board = "de25-nano"
		r.Manifest.Architecture = "aarch64"
		r.Manifest.Interfaces[key] = minor
		var err error
		r.ID, err = r.Manifest.ID()
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	old := release("fes-kit-base-v2-pre-scanout13", "1.2")
	current := release("fes-kit-base-v2-scanout13", "1.3")
	for _, tc := range []struct {
		name              string
		factory, selected software.Release
		minor             string
	}{
		{"new image retains old selection", current, old, "1.3"},
		{"old image retains new selection", old, current, "1.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, engine, fake, _ := setup(t)
			selectRelease(t, r, tc.selected.ID)
			before, err := r.Read()
			if err != nil {
				t.Fatal(err)
			}
			control := &contractCheckingControl{fakeControl: fake,
				base: software.Compatibility{Board: "de25-nano", Architecture: "aarch64", BaseContract: tc.factory.Manifest.BaseContract,
					Interfaces: map[string]string{"runtime": "1"}, Requires: map[string]string{key: tc.minor}},
				releases: map[string]software.Manifest{tc.factory.ID: tc.factory.Manifest, tc.selected.ID: tc.selected.Manifest}}
			engine.Controller, engine.Factory = control, tc.factory.ID
			if err := engine.Boot(context.Background(), req()); err != nil {
				t.Fatal(err)
			}
			after, err := r.Read()
			if err != nil || fake.active != tc.factory.ID || fake.starts != 1 || after.Selected != before.Selected || after.Previous != before.Previous ||
				after.Generation != before.Generation || after.Pending != nil || after.Unreleased != nil || len(after.Receipts) != len(before.Receipts) ||
				engine.HeldBack != tc.selected.ID || !strings.Contains(engine.HeldBackReason, "base contract") {
				t.Fatalf("active=%s state=%+v before=%+v held=%s reason=%s err=%v", fake.active, after, before, engine.HeldBack, engine.HeldBackReason, err)
			}
		})
	}
}

type blockingAdmission struct {
	*fakeAdmission
	blockedReq    Request
	blockedReason string
	blocks        int
	failBlocks    int
}

func (b *blockingAdmission) Block(_ context.Context, r Request, reason string) error {
	b.blocks++
	b.blockedReq = r
	b.blockedReason = reason
	if b.failBlocks > 0 {
		b.failBlocks--
		return ErrBusy
	}
	return nil
}

func TestExhaustedRecoveryBlocksMaintenanceReservation(t *testing.T) {
	r, e, c, a := setup(t)
	ba := &blockingAdmission{fakeAdmission: a, failBlocks: 1}
	e.Admission = ba
	c.fail[testCandidateID] = true
	c.fail[testFactoryID] = true
	request := req()
	if err := Queue(r, request); err != nil {
		t.Fatal(err)
	}
	if err := e.Run(context.Background()); err == nil {
		t.Fatal("expected recovery failure")
	}
	if ba.blocks != 1 || ba.blockedReq != request || !strings.Contains(ba.blockedReason, "recovery failed") {
		t.Fatalf("first Block calls=%d req=%+v reason=%q", ba.blocks, ba.blockedReq, ba.blockedReason)
	}
	// A transient /block failure is retried on the next Run tick for the blocked op.
	if err := e.Run(context.Background()); err == nil {
		t.Fatal("expected blocked operation error")
	}
	if ba.blocks != 2 {
		t.Fatalf("retry Block calls=%d, want 2", ba.blocks)
	}
	// Once /block succeeds, subsequent ticks do not repeat it.
	if err := e.Run(context.Background()); err == nil {
		t.Fatal("expected blocked operation error")
	}
	if ba.blocks != 2 {
		t.Fatalf("post-success Block calls=%d, want 2", ba.blocks)
	}
}

func TestBootInterruptedRecoveryBlocksMaintenanceAcrossRestart(t *testing.T) {
	r, e, c, a := setup(t)
	request := req()
	if err := Queue(r, request); err != nil {
		t.Fatal(err)
	}
	if err := r.Update(func(s *State) error { s.Pending.Phase = "recovering"; return nil }); err != nil {
		t.Fatal(err)
	}

	ba := &blockingAdmission{fakeAdmission: a, failBlocks: 1}
	e.Admission = ba
	boot := Request{ID: strings.Repeat("b", 64), Candidate: testFactoryID, Requester: "kit-software-supervisor"}
	if err := e.Boot(context.Background(), boot); err == nil || err.Error() != "software recovery exhausted; operator intervention required" {
		t.Fatalf("interrupted recovery boot error = %v", err)
	}
	state, err := r.Read()
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending == nil || state.Pending.Phase != "blocked" || state.Pending.Reason != "recovery interrupted by reboot" {
		t.Fatalf("interrupted recovery state = %+v", state.Pending)
	}
	if ba.blocks != 1 || ba.blockedReq != request || ba.blockedReason != state.Pending.Reason {
		t.Fatalf("initial Block calls=%d req=%+v reason=%q", ba.blocks, ba.blockedReq, ba.blockedReason)
	}

	// A supervisor restart clears the in-memory success cache. Boot must retry
	// /block for the already-blocked operation before returning to startup.
	restarted := &Engine{Repository: r, Controller: c, Admission: ba}
	if err := restarted.Boot(context.Background(), boot); err == nil || err.Error() != "software recovery exhausted; operator intervention required" {
		t.Fatalf("blocked recovery restart error = %v", err)
	}
	if ba.blocks != 2 || ba.blockedReq != request || ba.blockedReason != state.Pending.Reason {
		t.Fatalf("restart Block calls=%d req=%+v reason=%q", ba.blocks, ba.blockedReq, ba.blockedReason)
	}
	if err := restarted.Boot(context.Background(), boot); err == nil {
		t.Fatal("blocked recovery boot unexpectedly succeeded")
	}
	if ba.blocks != 2 {
		t.Fatalf("successful Block repeated on same supervisor: calls=%d", ba.blocks)
	}
	if c.starts != 0 {
		t.Fatalf("blocked recovery started software %d times", c.starts)
	}
}

func TestHealthLogsProbeBreakdownOnDeadline(t *testing.T) {
	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	start := time.Unix(100, 0)
	now := start
	c := &timedHealthController{health: func() error { return nil }}
	e := &Engine{
		Controller: c,
		ActivationReady: func(context.Context, string) error {
			return errors.New(`Get "http://127.0.0.1:8787/api/v1/health": context deadline exceeded`)
		},
		Now: func() time.Time { return now },
		Wait: func(ctx context.Context, d time.Duration) error {
			now = now.Add(d)
			return ctx.Err()
		},
	}
	e.defaults()
	if e.Deadline != 180*time.Second || e.Stable != 10*time.Second || e.Poll != 250*time.Millisecond {
		t.Fatalf("unexpected defaults: deadline=%v stable=%v poll=%v", e.Deadline, e.Stable, e.Poll)
	}
	err := e.health(context.Background(), testCandidateID, start.Add(e.Deadline))
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("health error = %v, want deadline exceeded", err)
	}
	logged := buf.String()
	for _, want := range []string{
		"software readiness deadline exceeded",
		"activation_failures=",
		"last_phase=activation_ready",
		"healthy_failures=0",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("missing %q in log output:\n%s", want, logged)
		}
	}
}
