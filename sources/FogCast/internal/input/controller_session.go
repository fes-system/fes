package input

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/protocol"
)

// BeginCoreReplacement closes the active producer, waits for its in-flight
// writes, and neutralizes the retained sink before the runtime may open a new
// input reader. The lifecycle lock stays held until the returned function
// runs. Kit-local delivery uses that same lock and drops a frame while it is
// held, so the frame cannot rebind the generation ReleaseAll just cleared.
// The returned function must be called exactly once. Passing preserve
// reconstructs the same logical lease after a proven pre-mutation failure;
// false permanently retires it.
func (c *TargetController) BeginCoreReplacement(ctx context.Context) (func(context.Context, bool) error, error) {
	if c == nil || ctx == nil {
		return nil, errors.New("invalid input replacement barrier")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	done := c.beginLifecycleTransition()
	transferred := false
	defer func() {
		if !transferred {
			done()
		}
	}()
	if err := lockInputMutex(ctx, &c.lifecycle); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.lifecycle.Unlock()
		return nil, errors.New("input controller is closed")
	}
	current := c.active
	grant := c.localKeyboardGrant
	c.active = nil
	c.localKeyboardGrant = nil
	c.mu.Unlock()
	stopped := false
	if err := stopLease(current); err != nil {
		closeErr, pureClose := err.(*bridge.CloseError)
		if c.ports != nil && pureClose && closeErr.OnlyRelease() {
			if recoveryErr := c.releasePersistentLocked(ctx, c.ports); recoveryErr == nil {
				stopped = true
			} else {
				err = errors.Join(err, recoveryErr)
			}
		}
		if !stopped {
			c.mu.Lock()
			c.needsRelease = c.persistent != nil
			c.mu.Unlock()
			c.lifecycle.Unlock()
			return nil, err
		}
	}
	if c.ports != nil && !stopped {
		if err := c.releasePersistentLocked(ctx, c.ports); err != nil {
			c.mu.Lock()
			c.needsRelease = true
			c.mu.Unlock()
			c.lifecycle.Unlock()
			return nil, err
		}
	}

	var once sync.Once
	var finishErr error
	finish := func(finishCtx context.Context, preserve bool) error {
		once.Do(func() {
			defer done()
			defer c.lifecycle.Unlock()
			if !preserve || current == nil {
				return
			}
			if finishCtx == nil {
				finishErr = errors.New("invalid input replacement completion")
				return
			}
			finishErr = c.attachLocked(finishCtx, Spec{
				Session:             current.session,
				Token:               append([]byte(nil), current.token...),
				Core:                current.core,
				ExecutionGeneration: current.executionGeneration,
			}, current.lifetime)
			if finishErr == nil {
				c.mu.Lock()
				c.localKeyboardGrant = grant
				c.mu.Unlock()
			}
		})
		return finishErr
	}
	transferred = true
	return finish, nil
}

func (c *TargetController) Detach(ctx context.Context, session uint64) error {
	if c == nil || session == 0 {
		return errors.New("invalid input session")
	}
	done := c.beginLifecycleTransition()
	defer done()
	c.mu.Lock()
	pending := c.pending
	if pending != nil && pending.session == session {
		c.pending = nil
	} else {
		pending = nil
	}
	c.mu.Unlock()
	pendingErr := stopLease(pending)
	if pendingErr != nil {
		c.mu.Lock()
		c.needsRelease = c.persistent != nil
		if c.persistent == nil || !pureReleaseCloseError(pendingErr) {
			c.unrecoveredCloseErr = errors.Join(c.unrecoveredCloseErr, pendingErr)
		}
		c.mu.Unlock()
	}

	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	c.mu.Lock()
	current := c.active
	if current == nil || current.session != session {
		c.mu.Unlock()
		if pending == nil {
			return nil
		}
		if ctx == nil {
			return pendingErr
		}
		return errors.Join(pendingErr, ctx.Err())
	}
	c.active = nil
	c.mu.Unlock()
	stopErr := stopLease(current)
	releaseErr := errors.Join(pendingErr, stopErr)
	if releaseErr != nil {
		c.mu.Lock()
		c.needsRelease = c.persistent != nil
		if stopErr != nil && (c.persistent == nil || !pureReleaseCloseError(stopErr)) {
			c.unrecoveredCloseErr = errors.Join(c.unrecoveredCloseErr, stopErr)
		}
		c.mu.Unlock()
	}
	if ctx == nil {
		return releaseErr
	}
	return errors.Join(releaseErr, ctx.Err())
}

func (c *TargetController) OpenStream(ctx context.Context, session uint64) (net.Conn, error) {
	if c == nil || ctx == nil || session == 0 {
		return nil, errors.New("invalid input session")
	}
	c.mu.Lock()
	current := c.active
	if current == nil || current.session != session || current.server == nil || current.server.Addr() == nil {
		c.mu.Unlock()
		return nil, errors.New("input session is unavailable")
	}
	endpoint := current.server.Addr().String()
	c.mu.Unlock()
	dialer := net.Dialer{Timeout: streamDialTimeout}
	return dialer.DialContext(ctx, "tcp", endpoint)
}

// ReleaseAll ends remote input without destroying the retained uinput device.
// The kit lease calls this only after all admitted HTTP operations finish.
func (c *TargetController) ReleaseAll(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	done := c.beginLifecycleTransition()
	defer done()
	c.mu.Lock()
	pending, current := c.pending, c.active
	c.mu.Unlock()
	var result error
	if pending != nil {
		result = errors.Join(result, c.Detach(ctx, pending.session))
	}
	if current != nil {
		result = errors.Join(result, c.Detach(ctx, current.session))
	}
	if err := lockInputMutex(ctx, &c.lifecycle); err != nil {
		return errors.Join(result, err)
	}
	defer c.lifecycle.Unlock()
	c.mu.Lock()
	c.localKeyboardGrant = nil
	persistent := c.persistent
	unrecovered := c.unrecoveredCloseErr
	c.mu.Unlock()
	result = errors.Join(result, unrecovered)
	if persistent != nil {
		releaseErr := c.releasePersistentLocked(ctx, persistent)
		result = errors.Join(result, releaseErr)
		c.mu.Lock()
		c.needsRelease = releaseErr != nil
		c.mu.Unlock()
	}
	return result
}

func (c *TargetController) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		done := c.beginLifecycleTransition()
		defer done()
		c.closeLocal()
		c.mu.Lock()
		c.closed = true
		pending := c.pending
		c.pending = nil
		c.mu.Unlock()
		pendingErr := stopLease(pending)

		c.lifecycle.Lock()
		defer c.lifecycle.Unlock()
		c.mu.Lock()
		current := c.active
		c.active = nil
		persistent := c.persistent
		c.persistent = nil
		needsRelease := c.needsRelease
		c.needsRelease = false
		c.mu.Unlock()
		stopErr := stopLease(current)
		var releaseErr error
		var persistentErr error
		if persistent != nil {
			if needsRelease {
				releaseErr = persistent.ReleaseAll()
			}
			persistentErr = persistent.Close()
		}
		c.closeErr = errors.Join(pendingErr, stopErr, releaseErr, persistentErr)
	})
	return c.closeErr
}

type retainedSink struct {
	bridge.Sink
}

func (retainedSink) Close() error { return nil }

func (s retainedSink) ApplyContext(ctx context.Context, frame protocol.InputFrame) error {
	if sink, ok := s.Sink.(bridge.ContextSink); ok {
		return sink.ApplyContext(ctx, frame)
	}
	return s.Sink.Apply(frame)
}

func (s retainedSink) ReleaseAllContext(ctx context.Context) error {
	if sink, ok := s.Sink.(bridge.ContextReleaseSink); ok {
		return sink.ReleaseAllContext(ctx)
	}
	return s.Sink.ReleaseAll()
}

// Only the native HID sink offers target-timed taps. Other bridges continue
// their existing input behavior and decline the optional tap probe.
type retainedTapSink struct {
	retainedSink
	controller *TargetController
	hid        *keyboardHIDSink
	binding    *KeyboardHIDBinding
}

func (s retainedTapSink) TapChord(ctx context.Context, f protocol.InputFrame) error {
	return s.Tap(ctx, f)
}

func (s retainedTapSink) Tap(ctx context.Context, f protocol.InputFrame) error {
	// Match kit-local admission: no new press may race core replacement or
	// an unconfirmed active generation. Do not hold lifecycle over the tap
	// interval, because doing so would drop unrelated kit-local input.
	if ctx == nil {
		ctx = context.Background()
	}
	refuse := func(reason string, cause error) error {
		if ctx.Err() != nil {
			return errors.Join(errTapUnavailable, ctx.Err())
		}
		return tapRefused(reason, cause)
	}
	if s.hid == nil {
		return refuse("session hid sink unavailable", nil)
	}
	if s.hid.focusFence.Load() {
		return refuse("session display focused", nil)
	}
	focusEpoch := s.hid.fenceEpoch.Load()
	transitionEpoch := s.controller.transitionEpoch.Load()
	if s.controller.transitionPending.Load() != 0 {
		return refuse("session transition pending", nil)
	}
	s.controller.mu.Lock()
	admittedLease, closed := s.controller.active, s.controller.closed
	s.controller.mu.Unlock()
	if closed {
		return errTapUnavailable
	}
	// A kit-local key may be in its bounded status/read and HID write while
	// this independent remote tap arrives. Wait for that short operation,
	// then observe the core again under the lifecycle fence. Cancellation or
	// a longer-running replacement still rejects without dispatching a tap.
	wait, cancelWait := context.WithTimeout(ctx, localCoreObserveTimeout+localCoreWriteTimeout)
	defer cancelWait()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := wait.Err(); err != nil {
			return refuse("session lifecycle busy", err)
		}
		if s.controller.lifecycle.TryLock() {
			if err := wait.Err(); err != nil {
				s.controller.lifecycle.Unlock()
				return refuse("session lifecycle busy", err)
			}
			break
		}
		select {
		case <-wait.Done():
			return refuse("session lifecycle busy", wait.Err())
		case <-ticker.C:
		}
	}
	locked := true
	defer func() {
		if locked {
			s.controller.lifecycle.Unlock()
		}
	}()
	// A waiter admitted before a focus handoff, detach or replacement must
	// never dispatch into the resulting session, even if its core generation
	// later happens to match again.
	s.controller.mu.Lock()
	sameLease := s.controller.active == admittedLease && !s.controller.closed
	s.controller.mu.Unlock()
	if !sameLease {
		return errTapUnavailable
	}
	if s.controller.transitionPending.Load() != 0 || s.controller.transitionEpoch.Load() != transitionEpoch ||
		s.hid.focusFence.Load() || s.hid.fenceEpoch.Load() != focusEpoch {
		return refuse("session focus or transition changed", nil)
	}
	observeCtx, cancel := context.WithTimeout(ctx, localCoreObserveTimeout)
	s.controller.mu.Lock()
	observe := s.controller.observe
	s.controller.mu.Unlock()
	if observe == nil {
		cancel()
		return refuse("session observer unavailable", nil)
	}
	obs, err := observe(observeCtx)
	if err == nil && observeCtx.Err() != nil {
		err = observeCtx.Err()
	}
	if err != nil || !obs.Active || s.binding == nil || obs.KeyboardHID == nil || *obs.KeyboardHID != *s.binding || obs.KeyboardHID.Generation != f.ServerMonoNS {
		cancel()
		return refuse("session core generation mismatch", err)
	}
	err = s.controller.setLocalObservation(observeCtx, obs)
	cancel()
	if err != nil {
		return refuse("session observation update failed", err)
	}
	return s.hid.tap(ctx, f, func() {
		locked = false
		s.controller.lifecycle.Unlock()
	})
}

func pureReleaseCloseError(err error) bool {
	if err == nil {
		return false
	}
	closeErr, ok := err.(*bridge.CloseError)
	return ok && closeErr.OnlyRelease()
}

func stopLease(current *lease) error {
	if current == nil {
		return nil
	}
	if current.cancel != nil {
		current.cancel()
	}
	if current.server != nil {
		return current.server.Close()
	}
	return nil
}
