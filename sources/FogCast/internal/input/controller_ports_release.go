package input

import (
	"context"
	"errors"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/joymatrix"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func (s *controllerPortsSink) releaseSource(source inputSource) error {
	return s.releaseSourceContext(context.Background(), source)
}

func (s *controllerPortsSink) releaseSourceContext(ctx context.Context, source inputSource) error {
	return s.releaseSourceChannels(ctx, source, true)
}

func (s *controllerPortsSink) releaseSourceWithoutHIDContext(ctx context.Context, source inputSource) error {
	return s.releaseSourceChannels(ctx, source, false)
}

func (s *controllerPortsSink) releaseSourceChannels(ctx context.Context, source inputSource, releaseHID bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var mouseErr, hidErr error
	if s.mouse != nil {
		mouseErr = s.mouse.releaseSourceContext(ctx, source)
	}
	if s.hid != nil && releaseHID {
		hidErr = s.hid.releaseSourceContext(ctx, source, nil)
	}
	if err := lockInputMutex(ctx, &s.mu); err != nil {
		return errors.Join(mouseErr, hidErr, err)
	}
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	// A lifecycle drain that timed out keeps this fence closed. Treating its
	// suppressed publisher as successful would falsely acknowledge neutral.
	if s.haltPublish {
		return errors.Join(mouseErr, hidErr, errNoCore)
	}
	if source >= sourceCount {
		source = sourceRemote
	}
	s.sources[source].ReleaseAll()
	if source == sourceLocal {
		// A new raw reader has no source identity or authoritative snapshot.
		// Preserve any held mappings as quarantined, including mappings used
		// by a different later matrix core. Reconnect alone cannot clear them.
		for code := range s.localMatrixKeysLocked() {
			if s.localMatrixOrphans == nil {
				s.localMatrixOrphans = make(map[remoteinput.Code]bool)
			}
			s.localMatrixOrphans[code] = true
		}
		s.localMatrix.ReleaseAll()
		s.localClaim = [controllerPortCount]bool{}
		if s.binding != nil || s.keys == nil {
			s.localKeys = nil
			s.pendingMatrixNeutral = false
			s.localMatrixUnconfirmed = false
		}
	}
	if source == sourceLocal && !releaseHID {
		// A concurrent host post may already contain this local source's old
		// pad union. Do not acknowledge reader retirement until all such
		// posts and their stale-completion republish have drained. New host
		// posts after this removal cannot contain the removed local source.
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for s.inflight[0] != 0 || s.inflight[1] != 0 {
			s.mu.Unlock()
			locked = false
			select {
			case <-ctx.Done():
				return errors.Join(mouseErr, hidErr, ctx.Err())
			case <-tick.C:
			}
			if err := lockInputMutex(ctx, &s.mu); err != nil {
				return errors.Join(mouseErr, hidErr, err)
			}
			locked = true
			if s.haltPublish {
				return errors.Join(mouseErr, hidErr, errNoCore)
			}
		}
	}
	if s.binding == nil {
		var result error
		needMatrixRelease := s.keyboard || s.matrixBinding != nil || s.pendingMatrixNeutral || s.localMatrixUnconfirmed
		var keysCheckErr error
		if s.keys != nil && !needMatrixRelease && releaseHID {
			needMatrixRelease, keysCheckErr = s.keys.hasActiveStateContext(ctx)
		}
		if s.keys != nil && (needMatrixRelease || keysCheckErr != nil) {
			if keysCheckErr != nil {
				result = keysCheckErr
			} else if source == sourceLocal {
				// One full matrix post retires pad and physical-keyboard holds.
				// Disconnect does not prove the core retired, so failure still
				// needs the same observation-driven retry as a local timeout.
				s.pendingMatrixNeutral = true
				result = s.keys.releaseSourcesContext(ctx, sourceLocal, sourceLocalMatrix)
				if result == nil {
					s.localKeys = nil
					s.pendingMatrixNeutral = false
					s.localMatrixUnconfirmed = false
				} else {
					s.observed = false
				}
			} else {
				result = s.keys.releaseSourceContext(ctx, source)
			}
		}
		if s.pads != nil {
			return errors.Join(mouseErr, hidErr, result, s.pads.ReleaseSource(source))
		}
		if s.fallback != nil && s.keys == nil && s.pads == nil {
			return errors.Join(mouseErr, hidErr, s.fallback.ReleaseAll())
		}
		return errors.Join(mouseErr, hidErr, result)
	}
	// Disconnect and local-socket close are not a frame held under the
	// lifecycle lock. The host poster keeps its own deadline.
	return errors.Join(mouseErr, hidErr, s.publishAllLocked(ctx))
}

func (s *controllerPortsSink) ReleaseAll() error {
	return s.releaseAllContext(context.Background())
}

func (s *controllerPortsSink) releaseAllContext(ctx context.Context) error {
	var hidErr error
	var matrixErr error
	var mouseErr error
	if s.mouse != nil {
		mouseErr = s.mouse.releaseAllContext(ctx)
	}
	if err := s.touch.release(ctx, protocol.RuntimeInputIdentity{}); err != nil {
		mouseErr = errors.Join(mouseErr, err)
	}
	if s.hid != nil {
		hidErr = s.hid.releaseAllContext(ctx)
	}
	if s.keys != nil {
		matrixErr = s.keys.releaseAllContext(ctx)
	}
	if err := lockInputMutex(ctx, &s.mu); err != nil {
		return errors.Join(mouseErr, hidErr, matrixErr, err)
	}
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	s.initPublishLocked()
	if s.displayFocused {
		s.displayFocusEpoch++
		if s.hid != nil {
			hidErr = errors.Join(hidErr, s.hid.setDisplayFocus(ctx, false, s.displayFocusEpoch))
		}
	}
	s.displayFocused = false
	if hidErr == nil {
		s.keyboardHID = false
		s.hidBinding = nil
	}
	if s.binding == nil {
		s.resetSourcesLocked()
		s.pendingMatrixNeutral = false
		s.localMatrixUnconfirmed = false
		s.coreActive = false
		s.observed = false
		s.keyboard = false
		s.coreID = ""
		s.matrix = joymatrix.None
		s.coreGeneration = 0
		var padErr error
		if s.pads != nil {
			padErr = s.pads.ReleaseAll()
		}
		if s.fallback == nil {
			return errors.Join(mouseErr, hidErr, matrixErr, padErr)
		}
		if mux, ok := s.fallback.(muxSink); ok && mux.keys == s.keys {
			if pads, ok := mux.pads.(*padMerge); ok && pads == s.pads {
				return errors.Join(mouseErr, hidErr, matrixErr, padErr)
			}
			if mux.pads == nil && s.pads == nil {
				return errors.Join(mouseErr, hidErr, matrixErr, padErr)
			}
		}
		return errors.Join(mouseErr, hidErr, matrixErr, padErr, s.fallback.ReleaseAll())
	}
	// In-flight host posts must finish before zeros, and must not commit
	// over them. Waiting drops mu so kit-local delivery is not stuck behind
	// that set_controller.
	s.haltPublish = true
	defer func() {
		if locked {
			s.haltPublish = false
		}
	}()
	for s.inflight[0] > 0 || s.inflight[1] > 0 {
		s.mu.Unlock()
		locked = false
		select {
		case <-ctx.Done():
			return errors.Join(mouseErr, hidErr, matrixErr, ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
		if err := lockInputMutex(ctx, &s.mu); err != nil {
			return errors.Join(mouseErr, hidErr, matrixErr, err)
		}
		locked = true
	}
	result := errors.Join(mouseErr, hidErr, matrixErr)
	for port := uint8(0); port < controllerPortCount; port++ {
		if !s.dirty[port] {
			continue
		}
		binding := *s.binding
		poster := s.poster
		s.mu.Unlock()
		locked = false
		err := poster(ctx, binding.PackageID, binding.Generation, port, 0, 0)
		if lockErr := lockInputMutex(ctx, &s.mu); lockErr != nil {
			return errors.Join(result, err, lockErr)
		}
		locked = true
		if err != nil {
			result = errors.Join(result, err)
			continue
		}
		s.dirty[port] = false
		s.level[port] = portLevel{known: true}
	}
	if result == nil {
		s.resetSourcesLocked()
		s.pendingMatrixNeutral = false
		s.localMatrixUnconfirmed = false
		s.binding = nil
		s.coreActive = false
		s.observed = false
		s.keyboard = false
		s.coreID = ""
		s.matrix = joymatrix.None
		s.coreGeneration = 0
	}
	if s.pads != nil {
		result = errors.Join(result, s.pads.ReleaseAll())
	}
	return result
}

func (s *controllerPortsSink) Close() error {
	err := s.ReleaseAll()
	if s.fallback == nil {
		return err
	}
	return errors.Join(err, s.fallback.Close())
}

// remoteSourceSink is the host bridge's view of the shared sink. Disconnect
// releases only the remote source, so a kit-local hold survives a host
// reconnect. Lease expiry and core replacement call ReleaseAll on the sink.
type remoteSourceSink struct {
	ndsTouch   protocol.RuntimeInputIdentity
	ports      *controllerPortsSink
	matrix     *MatrixBinding
	hid        *KeyboardHIDBinding
	controller *TargetController
	server     *bridge.Server
}

func (s *remoteSourceSink) Apply(f protocol.InputFrame) error {
	return s.ApplyContext(context.Background(), f)
}

func (s *remoteSourceSink) ApplyContext(ctx context.Context, f protocol.InputFrame) error {
	if s.controller == nil {
		return s.ports.applyWithBinding(ctx, sourceRemote, f, s.matrix, s.hid, nil, false)
	}
	c := s.controller
	epoch := c.transitionEpoch.Load()
	validate := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.transitionPending.Load() != 0 || c.transitionEpoch.Load() != epoch {
			return errNoCore
		}
		c.mu.Lock()
		valid := !c.closed && c.active != nil && c.active.server == s.server
		c.mu.Unlock()
		if !valid {
			return errNoCore
		}
		return nil
	}
	if err := validate(ctx); err != nil {
		return err
	}
	if f.Device == protocol.InputDeviceNDSTouch {
		return s.applyTouch(ctx, f, validate)
	}
	return s.ports.applyWithBinding(ctx, sourceRemote, f, s.matrix, s.hid, validate, true)
}

func (s *remoteSourceSink) ReleaseAll() error {
	return s.ReleaseAllContext(context.Background())
}

func (s *remoteSourceSink) ReleaseAllContext(ctx context.Context) error {
	if s.ndsTouch.Generation != 0 {
		return errors.Join(s.ports.touch.release(ctx, s.ndsTouch), s.ports.releaseSourceContext(ctx, sourceRemote))
	}
	return s.ports.releaseSourceContext(ctx, sourceRemote)
}

func (s *remoteSourceSink) Close() error { return nil }
