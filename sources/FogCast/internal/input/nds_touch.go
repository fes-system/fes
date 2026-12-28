package input

import (
	"context"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/protocol"
)

type NDSTouchPoster func(context.Context, protocol.RuntimeInputIdentity, int, int, bool) error

// Keep a possibly accepted contact until a neutral post succeeds. Never
// replay coordinates, or send an old release to a replacement generation.
type ndsTouchSink struct {
	mu     sync.Mutex
	poster NDSTouchPoster
	held   protocol.RuntimeInputIdentity
}

func (c *TargetController) SetNDSTouchPoster(post NDSTouchPoster) {
	if c != nil && c.ports != nil {
		t := &c.ports.touch
		t.mu.Lock()
		t.poster = post
		t.mu.Unlock()
	}
}

func (t *ndsTouchSink) ready(ctx context.Context) bool {
	if lockInputMutex(ctx, &t.mu) != nil {
		return false
	}
	defer t.mu.Unlock()
	return t.poster != nil
}

func (o CoreObservation) ndsTarget() protocol.RuntimeInputIdentity {
	if !o.Active || !o.NDSTouch || o.CoreID != protocol.NDSCore {
		return protocol.RuntimeInputIdentity{}
	}
	return protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: o.RuntimeInstance, PackageID: o.PackageID, Generation: o.Generation}
}

func (s *remoteSourceSink) applyTouch(ctx context.Context, f protocol.InputFrame, validate func(context.Context) error) error {
	x, y, down, ok := f.NDSTouch()
	if !ok || s.ndsTouch.Generation == 0 || f.ServerMonoNS != s.ndsTouch.Generation {
		return bridge.RejectInput("invalid DS touch binding")
	}
	t := &s.ports.touch
	if err := lockInputMutex(ctx, &t.mu); err != nil {
		return err
	}
	defer t.mu.Unlock()
	if err := lockInputMutex(ctx, &s.ports.mu); err != nil {
		return err
	}
	allowed := !s.ports.displayFocused && s.ports.ndsTarget == s.ndsTouch
	s.ports.mu.Unlock()
	if err := validate(ctx); err != nil {
		return err
	}
	if !allowed || t.poster == nil || (t.held.Generation != 0 && t.held != s.ndsTouch) {
		return bridge.RejectInput("DS touch is unavailable")
	}
	t.held = s.ndsTouch
	return t.post(ctx, x, y, down)
}

func (t *ndsTouchSink) post(ctx context.Context, x, y int, down bool) error {
	if t.poster == nil {
		return errNoCore
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := t.poster(ctx, t.held, x, y, down); err != nil {
		return err
	}
	if !down {
		t.held = protocol.RuntimeInputIdentity{}
	}
	return nil
}

func (t *ndsTouchSink) release(ctx context.Context, owner protocol.RuntimeInputIdentity) error {
	if err := lockInputMutex(ctx, &t.mu); err != nil {
		return err
	}
	defer t.mu.Unlock()
	if t.held.Generation == 0 || (owner.Generation != 0 && t.held != owner) {
		return nil
	}
	return t.post(ctx, 0, 0, false)
}
