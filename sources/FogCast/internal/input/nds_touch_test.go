package input

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSTouchAcrossAuthenticatedBridge(t *testing.T) {
	ctx := t.Context()
	obs := CoreObservation{Active: true, NDSTouch: true, CoreID: protocol.NDSCore, RuntimeInstance: strings.Repeat("3", 32),
		PackageID: strings.Repeat("7", 64), Generation: 1<<53 + 9}
	target := obs.ndsTarget()
	ports := &controllerPortsSink{}
	c := newTargetControllerWithSink("127.0.0.1:0", ports)
	c.ports, c.keyboard = ports, NewKeyboardSink()
	c.ObserveCore(func(context.Context) (CoreObservation, error) { return obs, nil })
	type sample struct {
		x, y int
		down bool
	}
	calls := make(chan sample, 12)
	c.SetNDSTouchPoster(func(ctx context.Context, id protocol.RuntimeInputIdentity, x, y int, down bool) error {
		if id != target {
			t.Errorf("wrong target %+v", id)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("unbounded input")
		}
		calls <- sample{x, y, down}
		return nil
	})
	t.Cleanup(func() { _ = c.Close() })
	expect := func(want sample) {
		t.Helper()
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing sample %+v", want)
		}
	}
	starter := host.BridgeStarterFunc(func(ctx context.Context, s host.BridgeSpec) (host.BridgeHandle, error) {
		if s.NDSTouch == nil || *s.NDSTouch != target {
			t.Fatal("missing host identity")
		}
		if err := c.Attach(ctx, Spec{Session: s.Session, Token: s.Token, Core: s.Core, NDSTouch: s.NDSTouch}); err != nil {
			return nil, err
		}
		ready := make(chan struct{})
		close(ready)
		return &localTapBridge{controller: c, session: s.Session, ready: ready}, nil
	})
	r, err := host.NewRemoteInput(host.RemoteInputConfig{Starter: starter, HeartbeatInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if err := r.AttachInput(ctx, host.RemoteInputAttachment{Core: protocol.NDSCore, NDSTouch: target}); err != nil {
		t.Fatal(err)
	}
	src, err := r.ClaimSource(r.Status().SessionID)
	if err != nil {
		t.Fatal(err)
	}
	press := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute, Code: 1, Value: 719<<16 | 1279}
	release := press
	release.Value, release.Code = 0, 0
	send := func(e remoteinput.Event) {
		t.Helper()
		if err := src.SendEvent(ctx, e, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	send(press)
	expect(sample{1279, 719, true})
	move := press
	move.Value = 88<<16 | 99
	send(move)
	expect(sample{99, 88, true})
	send(release)
	expect(sample{})
	send(press)
	expect(sample{1279, 719, true})
	finish, err := c.BeginSessionDisplay(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	finish(true)
	expect(sample{})
	finish, err = c.BeginSessionDisplay(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	finish(false)
	send(press)
	expect(sample{1279, 719, true})
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	expect(sample{})
	if err := src.SendEvent(ctx, press, time.Now()); err == nil {
		t.Fatal("source still owns input")
	}
}

func TestNDSTouchGuardsAndUncertainPress(t *testing.T) {
	ctx := t.Context()
	obs := CoreObservation{Active: true, NDSTouch: true, CoreID: protocol.NDSCore, RuntimeInstance: strings.Repeat("3", 32),
		PackageID: strings.Repeat("7", 64), Generation: 9}
	target := obs.ndsTarget()
	ports := &controllerPortsSink{}
	c := newTargetControllerWithSink("127.0.0.1:0", ports)
	c.ports = ports
	c.ObserveCore(func(context.Context) (CoreObservation, error) { return obs, nil })
	var calls int
	c.SetNDSTouchPoster(func(_ context.Context, id protocol.RuntimeInputIdentity, x, y int, down bool) error {
		calls++
		if id != target || x != 0 || y != 0 || down != (calls == 1) {
			t.Fatalf("unexpected call %d: %+v %d %d %v", calls, id, x, y, down)
		}
		if calls < 3 {
			return errors.New("unconfirmed")
		}
		return nil
	})
	t.Cleanup(func() { _ = c.Close() })
	for _, change := range []func(*protocol.RuntimeInputIdentity){
		func(id *protocol.RuntimeInputIdentity) { id.Generation++ },
		func(id *protocol.RuntimeInputIdentity) { id.RuntimeInstance = strings.Repeat("4", 32) },
		func(id *protocol.RuntimeInputIdentity) { id.PackageID = strings.Repeat("8", 64) },
	} {
		stale := target
		change(&stale)
		if err := c.Attach(ctx, Spec{Session: 2, Core: obs.CoreID, Token: make([]byte, 16), NDSTouch: &stale}); err == nil {
			t.Fatal("admitted stale session")
		}
	}
	f := protocol.InputFrame{Device: protocol.InputDeviceNDSTouch, Kind: protocol.InputKindNDSTouch, Action: 2, Code: 1, ServerMonoNS: 9}
	ports.setObservation(obs)
	s := remoteSourceSink{ports: ports, controller: c, ndsTouch: target}
	validate := func(context.Context) error { return nil }
	if ports.apply(sourceLocal, f) == nil {
		t.Fatal("raw local touch passed")
	}
	f.ServerMonoNS++
	if s.applyTouch(ctx, f, validate) == nil {
		t.Fatal("wrong generation passed")
	}
	f.ServerMonoNS--
	ports.setDisplayFocus(true)
	if s.applyTouch(ctx, f, validate) == nil {
		t.Fatal("touch passed under launcher focus")
	}
	ports.setDisplayFocus(false)
	obs.RuntimeInstance = strings.Repeat("4", 32)
	ports.setObservation(obs)
	if s.applyTouch(ctx, f, validate) == nil || calls != 0 {
		t.Fatal("touch reached new instance")
	}
	obs.RuntimeInstance = target.RuntimeInstance
	ports.setObservation(obs)
	if s.applyTouch(ctx, f, validate) == nil || s.ReleaseAllContext(ctx) == nil {
		t.Fatal("lost transport error")
	}
	if err := ports.ReleaseAll(); err != nil || calls != 3 {
		t.Fatalf("neutral retry %d %v", calls, err)
	}
	if err := ports.ReleaseAll(); err != nil || calls != 3 {
		t.Fatal("released neutral input again")
	}
}
