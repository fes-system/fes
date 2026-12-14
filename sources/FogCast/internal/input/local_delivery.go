package input

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func (c *TargetController) retryLocalDeparture(ctx context.Context, frame protocol.InputFrame, leaseCtx context.Context) bool {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil && !c.localIsClosed() {
		if kitlease.InputCleanupConfirmed(leaseCtx) {
			attempt, cancel := context.WithTimeout(ctx, localCoreWriteTimeout)
			retired := c.ports.retireConfirmedDeparture(attempt, frame.Player)
			cancel()
			if retired {
				return false // close the old reader after its exact lease cleanup
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
		if c.deliverLocal(ctx, frame) == nil {
			return true
		}
	}
	return false
}

// deliverLocal binds and writes one kit-local frame. Host attach and core
// replacement already hold lifecycle across that work. BeginCoreReplacement
// keeps the lock from ReleaseAll until its finish callback. TryLock drops a
// frame that arrives in that window, so the frame cannot observe the retired
// package and rebind it. The status read under this lock uses
// localCoreObserveTimeout rather than the process-lifetime reader context.
// The following set_keyboard or set_controller post uses localCoreWriteTimeout
// for the same reason: the poster must not keep this lock with a context
// that has no deadline.
func (c *TargetController) deliverLocal(ctx context.Context, frame protocol.InputFrame) (err error) {
	if c == nil {
		return errNoCore
	}
	defer func() {
		if err != nil {
			c.localDrops.Add(1)
		}
	}()
	epoch := c.transitionEpoch.Load()
	if c.transitionPending.Load() != 0 || !c.lifecycle.TryLock() {
		c.localDrops.Add(1)
		if remoteinput.IsLocalPlayerDeparture(frameEvent(frame)) {
			return errNoCore
		}
		return nil
	}
	defer c.lifecycle.Unlock()
	if c.onLocalLifecycleLocked != nil {
		c.onLocalLifecycleLocked()
	}
	guard := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.transitionPending.Load() != 0 || c.transitionEpoch.Load() != epoch {
			return errNoCore
		}
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return errNoCore
		}
		return nil
	}
	if err := guard(ctx); err != nil {
		return err
	}
	ctx = withMatrixGuard(ctx, guard)
	if err := c.ensureLocalCore(ctx); err != nil {
		// The socket has already taken this frame. A press still waits for a
		// confirmed generation. A release for the HID generation an
		// unconfirmed probe kept must be posted now, or the key stays down
		// with no later release left to send.
		if !errors.Is(err, errNoCore) || c.ports == nil || !c.ports.retainedHIDRelease(frame) {
			return err
		}
	}
	if c.ports == nil {
		return errNoCore
	}
	writeCtx, cancel := context.WithTimeout(ctx, localCoreWriteTimeout)
	defer cancel()
	return c.ports.applyContext(writeCtx, sourceLocal, frame)
}

// LocalInputDrops counts local frames dropped during core replacement or
// rejected by observation or delivery, including idle and unavailable ports.
func (c *TargetController) LocalInputDrops() uint64 {
	if c == nil {
		return 0
	}
	return c.localDrops.Load()
}

func (c *TargetController) warnLocalDrops() {
	total := c.LocalInputDrops()
	now := time.Now()
	c.localMu.Lock()
	if total == c.localReported || (!c.localWarning.IsZero() && now.Sub(c.localWarning) < time.Second) {
		c.localMu.Unlock()
		return
	}
	c.localReported = total
	c.localWarning = now
	c.localMu.Unlock()
	slog.Warn("kit-local input frames dropped", "total", total)
}

func (c *TargetController) ensureLocalCore(ctx context.Context) error {
	if c == nil || c.ports == nil {
		return errNoCore
	}
	// Controller ports skip later probes, and a fresh active observation does
	// too. A release whose replay failed stays unconfirmed until its post
	// succeeds; these frames are what can send it. The frame still applies
	// when the retry fails.
	if c.ports.hasBinding() {
		c.retryUnconfirmedLocalHID(ctx)
		return nil
	}
	if active, fresh := c.ports.cachedObservation(); fresh {
		if active {
			c.retryUnconfirmedLocalHID(ctx)
			return nil
		}
		return errNoCore
	}
	c.mu.Lock()
	observe := c.observe
	c.mu.Unlock()
	if observe == nil {
		return errNoCore
	}
	observeCtx, cancel := context.WithTimeout(ctx, localCoreObserveTimeout)
	defer cancel()
	obs, err := observe(observeCtx)
	if err != nil {
		writeCtx, cancelWrite := context.WithTimeout(ctx, localCoreWriteTimeout)
		defer cancelWrite()
		if retireErr := c.ports.invalidateObservationContext(writeCtx); retireErr != nil {
			return retireErr
		}
		return errNoCore
	}
	if err := c.setLocalObservation(ctx, obs); err != nil {
		return err
	}
	if !obs.Active {
		return errNoCore
	}
	if obs.Binding != nil {
		if err := c.ports.bind(obs.Binding); err != nil {
			// An observed ports contract whose binding failed must be retried;
			// it cannot become a fresh active cache for the legacy route.
			c.ports.mu.Lock()
			c.ports.observed = false
			c.ports.mu.Unlock()
			return err
		}
	}
	return nil
}

func (c *TargetController) setLocalObservation(ctx context.Context, obs CoreObservation) error {
	// Refresh can retire a held joystick-to-matrix route. Its neutral post
	// sits under the lifecycle lock too, so it needs the local write budget.
	writeCtx, cancel := context.WithTimeout(ctx, localCoreWriteTimeout)
	defer cancel()
	if err := c.ports.setObservationContext(writeCtx, obs); err != nil {
		return err
	}
	// The release that met the failed probe is already in the sink. If that
	// post did not land, send it once this same generation is confirmed.
	// Replacement clears the unconfirmed state first, so the old keys are
	// not written to the new core. A sink already posting skips the retry.
	// The error stays unconfirmed: failing this observation would drop the
	// frame, and a later local frame retries it. postLocked clears
	// unconfirmed only after the poster succeeds.
	if obs.Active && obs.KeyboardHID != nil && c.ports.hid != nil {
		_ = c.ports.hid.replayUnconfirmed(writeCtx, obs.KeyboardHID)
	}
	return nil
}

// retryUnconfirmedLocalHID reposts a kit-local HID union whose last write
// failed. deliverLocal holds the lifecycle lock across this call. A miss
// leaves the union unconfirmed for the next frame.
func (c *TargetController) retryUnconfirmedLocalHID(ctx context.Context) {
	if c == nil || c.ports == nil || c.ports.hid == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, localCoreWriteTimeout)
	defer cancel()
	_ = c.ports.replayUnconfirmedHID(writeCtx)
}
