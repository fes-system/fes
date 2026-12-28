package input

import (
	"context"
	"crypto/subtle"
	"errors"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

// beginLifecycleTransition announces a queued lifecycle mutation before it
// waits for the lock. A timed tap may wait for a local input write, but must
// not overtake a queued Stop, replacement, attach or display handoff.
func (c *TargetController) beginLifecycleTransition() func() {
	c.transitionPending.Add(1)
	c.transitionEpoch.Add(1)
	var once sync.Once
	return func() { once.Do(func() { c.transitionPending.Add(-1) }) }
}

func (c *TargetController) Attach(ctx context.Context, spec Spec) error {
	if c == nil || ctx == nil || spec.Session == 0 || len(spec.Token) < 16 || !validCore(spec.Core) {
		return errors.New("invalid input lease")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lifetime := kitlease.LeaseLifetime(ctx)
	if lifetime == nil {
		if kitlease.Admitted(ctx) {
			return errors.New("admitted input lease lifetime is unavailable")
		}
		// An unguarded controller has no kit lease to revoke; its existing
		// attachment lifecycle continues to be controlled by Detach or Close.
		lifetime = context.Background()
	}
	done := c.beginLifecycleTransition()
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := lockInputMutex(ctx, &c.lifecycle); err != nil {
		return err
	}
	defer c.lifecycle.Unlock()
	spec.ExecutionGeneration = kitlease.Generation(ctx)
	return c.attachLocked(ctx, spec, lifetime)
}

// releasePersistentLocked performs only confirmed source-neutral recovery while
// the caller owns lifecycle. Each retirement observation follows the failure.
func (c *TargetController) releasePersistentLocked(ctx context.Context, persistent bridge.Sink) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	release := func(ctx context.Context) error {
		if ports, ok := persistent.(*controllerPortsSink); ok {
			return ports.releaseAllContext(ctx)
		}
		return persistent.ReleaseAll()
	}
	releaseErr := release(ctx)
	if releaseErr == nil {
		return nil
	}
	c.mu.Lock()
	observe, query, retire, neutral := c.observe, c.mediaUncertainty, c.mediaRetirer, c.mediaNeutral
	keyboard := c.keyboard
	ports := c.ports
	c.mu.Unlock()
	var hid *keyboardHIDSink
	if persistentPorts, ok := persistent.(*controllerPortsSink); ok {
		hid = persistentPorts.hid
	} else if ports != nil {
		hid = ports.hid
	}
	epoch := c.transitionEpoch.Load()
	validate := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.transitionEpoch.Load() != epoch {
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
	if keyboard != nil {
		if _, err := keyboard.neutralMedia(ctx, query, neutral, validate); err == nil {
			releaseErr = release(ctx)
		}
	}
	if releaseErr != nil {
		if err := retireMediaObserved(ctx, observe, query, retire, validate); err != nil {
			return errors.Join(releaseErr, err)
		}
		releaseErr = release(ctx)
	}
	if releaseErr != nil && keyboard != nil {
		if err := keyboard.retireObserved(ctx, observe, validate); err != nil {
			return errors.Join(releaseErr, err)
		}
		releaseErr = release(ctx)
	}
	if releaseErr != nil && hid != nil {
		retired, err := hid.retireLocalV2Observed(ctx, observe, validate)
		if err != nil {
			return errors.Join(releaseErr, err)
		}
		if retired {
			releaseErr = release(ctx)
		}
	}
	if releaseErr != nil && keyboard != nil {
		if err := keyboard.retireUnboundIdle(ctx, observe, validate); err != nil {
			return errors.Join(releaseErr, err)
		}
		releaseErr = release(context.WithValue(ctx, matrixIdleCleanupKey{}, validate))
	}
	return releaseErr
}

func (c *TargetController) attachLocked(ctx context.Context, spec Spec, lifetime context.Context) error {
	if lifetime == nil || lifetime.Err() != nil {
		return errors.New("input lease lifetime is unavailable")
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("input controller is closed")
	}
	if c.needsRelease {
		persistent := c.persistent
		c.mu.Unlock()
		if persistent == nil {
			return errors.New("input state could not be released")
		}
		if err := c.releasePersistentLocked(ctx, persistent); err != nil {
			return err
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return errors.New("input controller is closed")
		}
		c.needsRelease = false
	}
	current := c.active
	sameLease := current != nil && current.session == spec.Session && current.core == spec.Core &&
		current.executionGeneration == spec.ExecutionGeneration &&
		current.lifetime != nil && current.lifetime.Done() == lifetime.Done() &&
		subtle.ConstantTimeCompare(current.token, spec.Token) == 1
	observe := c.observe
	bindingFn := c.portsBinding
	c.mu.Unlock()

	// A kit lease alone does not mean a core was successfully loaded. Check
	// the runtime before creating or reusing a bridge, while the lifecycle
	// lock excludes a concurrent core replacement. Otherwise a failed load
	// can admit input against an idle runtime and leave cleanup blocked.
	var observation *CoreObservation
	if c.ports != nil && observe != nil {
		obs, err := observe(ctx)
		if err != nil {
			return err
		}
		if !obs.Active || (obs.CoreID != "" && obs.CoreID != spec.Core) {
			return errNoCore
		}
		observation = &obs
	}
	var nds protocol.RuntimeInputIdentity
	if spec.NDSTouch != nil {
		nds = *spec.NDSTouch
		if spec.Core != protocol.NDSCore || observation == nil || nds.Validate() != nil ||
			nds != observation.ndsTarget() || !c.ports.touch.ready(ctx) {
			return errNoCore
		}
	}
	// A repeated attach cannot redirect an existing input stream.
	if current != nil && current.session == spec.Session && current.ndsTouch != nds {
		return errNoCore
	}
	// Runtime observation may block long enough for either the request or
	// the admitting execution lease to end. Never confirm or replace an
	// attachment after that authority has been lost.
	if err := errors.Join(ctx.Err(), lifetime.Err()); err != nil {
		return err
	}
	if sameLease {
		return nil
	}
	c.mu.Lock()
	c.active = nil
	c.mu.Unlock()
	if err := stopLease(current); err != nil {
		c.mu.Lock()
		c.needsRelease = c.persistent != nil
		c.mu.Unlock()
		return err
	}

	var sink bridge.Sink
	var remote *remoteSourceSink
	var keyboardBinding *KeyboardHIDBinding
	var matrixBinding *MatrixBinding
	if c.ports != nil && (observe != nil || bindingFn != nil) {
		if observation != nil {
			obs := *observation
			if err := c.ports.setObservationContext(ctx, obs); err != nil {
				return err
			}
			if err := c.ports.bind(obs.Binding); err != nil {
				return err
			}
			if obs.Active && obs.KeyboardHID != nil {
				copy := *obs.KeyboardHID
				keyboardBinding = &copy
			}
			if obs.Active && obs.Keyboard && obs.RuntimeInstance != "" && obs.Generation != 0 {
				matrixBinding = &MatrixBinding{RuntimeInstance: obs.RuntimeInstance, PackageID: obs.PackageID, Generation: obs.Generation}
			}
		} else {
			binding, err := bindingFn(ctx)
			if err != nil {
				return err
			}
			if err := c.ports.bind(binding); err != nil {
				return err
			}
		}
	}
	if c.ports != nil {
		// The host bridge releases only its own source. The retained sink
		// still receives lease and core-replacement neutralization.
		remote = &remoteSourceSink{ndsTouch: nds, ports: c.ports, matrix: matrixBinding, hid: keyboardBinding, controller: c}
		retained := retainedSink{Sink: remote}
		if c.ports.hid != nil {
			sink = retainedTapSink{retainedSink: retained, controller: c, hid: c.ports.hid, binding: keyboardBinding}
		} else {
			sink = retained
		}
	} else if c.persistent != nil {
		sink = retainedSink{Sink: c.persistent}
	} else {
		var err error
		sink, err = bridge.OpenUInput(c.uinputPath)
		if err != nil {
			return err
		}
	}
	server, err := bridge.New(bridge.Config{
		Addr:    c.listenAddress,
		Token:   append([]byte(nil), spec.Token...),
		Session: spec.Session,
		Core:    spec.Core,
		Listen:  c.listen,
	}, sink)
	if err != nil {
		_ = sink.Close()
		return err
	}
	if remote != nil {
		remote.server = server
	}
	leaseCtx, cancel := context.WithCancel(lifetime)
	candidate := &lease{
		ndsTouch:            nds,
		session:             spec.Session,
		token:               append([]byte(nil), spec.Token...),
		core:                spec.Core,
		server:              server,
		cancel:              cancel,
		executionGeneration: spec.ExecutionGeneration,
		keyboardBinding:     keyboardBinding,
		lifetime:            lifetime,
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.Join(errors.New("input controller is closed"), stopLease(candidate))
	}
	c.pending = candidate
	c.mu.Unlock()
	go func() { _ = server.ListenAndServe(leaseCtx) }()
	var startupErr error
	select {
	case <-ctx.Done():
		startupErr = ctx.Err()
	case <-lifetime.Done():
		startupErr = lifetime.Err()
	case startupErr = <-server.Startup():
	}
	if startupErr == nil {
		startupErr = errors.Join(ctx.Err(), lifetime.Err())
	}
	if startupErr != nil {
		stopErr := stopLease(candidate)
		c.mu.Lock()
		if c.pending == candidate {
			c.pending = nil
		}
		if stopErr != nil {
			c.needsRelease = c.persistent != nil
		}
		c.mu.Unlock()
		return errors.Join(startupErr, stopErr)
	}

	c.mu.Lock()
	if c.pending == candidate {
		c.pending = nil
	}
	if c.closed {
		c.mu.Unlock()
		return errors.Join(errors.New("input controller is closed"), stopLease(candidate))
	}
	if c.active != nil {
		previous := c.active
		c.active = candidate
		c.mu.Unlock()
		stopLease(previous)
		return nil
	}
	c.active = candidate
	c.mu.Unlock()
	return nil
}

// GrantLocalKeyboard is an explicit request by the current execution owner.
// It belongs to the execution lease and HID generation observed now. A remote
// stream detach alone does not revoke a kit-local hold.
func (c *TargetController) LocalKeyboardBinding() (KeyboardHIDBinding, bool) {
	if c == nil {
		return KeyboardHIDBinding{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil || c.active.executionGeneration == "" || c.active.keyboardBinding == nil {
		return KeyboardHIDBinding{}, false
	}
	return *c.active.keyboardBinding, true
}

func (c *TargetController) GrantLocalKeyboard(ctx context.Context, session uint64, expected KeyboardHIDBinding) error {
	if c == nil || ctx == nil || !kitlease.Admitted(ctx) || kitlease.Generation(ctx) == "" || session == 0 {
		return errors.New("local keyboard admission requires the execution owner")
	}
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	c.mu.Lock()
	active, observe := c.active, c.observe
	c.mu.Unlock()
	if active == nil || active.session != session || active.executionGeneration != kitlease.Generation(ctx) ||
		active.keyboardBinding == nil || *active.keyboardBinding != expected || observe == nil {
		return errors.New("local keyboard input session is unavailable")
	}
	probe, cancel := context.WithTimeout(ctx, localCoreObserveTimeout)
	defer cancel()
	obs, err := observe(probe)
	if err != nil || !obs.Active || obs.KeyboardHID == nil || *obs.KeyboardHID != expected || expected.PackageID == "" || expected.Generation == 0 {
		return errors.New("local HID keyboard core is unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active != active || ctx.Err() != nil {
		return errors.New("local keyboard input session changed")
	}
	c.localKeyboardGrant = &localKeyboardGrant{executionGeneration: kitlease.Generation(ctx), binding: *obs.KeyboardHID}
	return nil
}

func (c *TargetController) localKeyboardAdmitted(binding localDelegation) bool {
	if c.localLeases.LocalHostGeneration(binding.LeaseGeneration) {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.localKeyboardGrant != nil && c.localKeyboardGrant.executionGeneration == binding.LeaseGeneration &&
		c.localKeyboardGrant.binding.RuntimeInstance == binding.RuntimeInstance &&
		c.localKeyboardGrant.binding.PackageID == binding.PackageID && c.localKeyboardGrant.binding.Generation == binding.CoreGeneration
}
