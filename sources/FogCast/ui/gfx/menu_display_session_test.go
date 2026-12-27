package gfx

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func settleSessionFrame(t *testing.T, d *MenuDisplay) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for d.FramePending() {
		if time.Now().After(deadline) {
			t.Fatal("session frame did not complete")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestIdlePresenterRejectsSessionPixels(t *testing.T) {
	client := &testMenuClient{generation: 5, session: true, packageID: strings.Repeat("a", 64), coreGeneration: 9}
	d, err := newMenuDisplayWithClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Present()
	settleSessionFrame(t, d)
	if client.snapshotCalls() != 0 || !errors.Is(d.LastError(), ErrSessionDisplayChanged) {
		t.Fatal("unbound idle frame was submitted to a running machine")
	}
}

func TestSessionPresenterPinsPackageCoreAndDisplayGenerations(t *testing.T) {
	for _, change := range []string{"package", "core generation", "display generation", "closed", "idle"} {
		t.Run(change, func(t *testing.T) {
			pkg := strings.Repeat("a", 64)
			client := &testMenuClient{generation: 5, session: true, packageID: pkg, coreGeneration: 9}
			d, err := newMenuDisplayWithClient(client)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			d.BindSession(pkg, 9)
			d.Present()
			settleSessionFrame(t, d)
			if client.snapshotCalls() != 1 || d.LastError() != nil {
				t.Fatal("captured machine could not present")
			}
			client.mu.Lock()
			switch change {
			case "package":
				client.packageID = strings.Repeat("b", 64)
			case "core generation":
				client.coreGeneration++
			case "display generation":
				client.generation++
			case "closed":
				client.unavailable = true
			case "idle":
				client.session = false
			}
			client.mu.Unlock()
			for range 2 {
				d.Present()
				settleSessionFrame(t, d)
				if client.snapshotCalls() != 1 || !errors.Is(d.LastError(), ErrSessionDisplayChanged) {
					t.Fatal("session presenter followed a replacement or closed display")
				}
			}
			if err := d.Pause(context.Background()); err != nil {
				t.Fatal(err)
			}
			client.mu.Lock()
			client.session, client.unavailable, client.generation = false, false, 20
			client.mu.Unlock()
			d.ClearSessionBinding()
			d.Resume()
			d.Present()
			settleSessionFrame(t, d)
			if client.snapshotCalls() != 2 || d.LastError() != nil {
				t.Fatal("returning to idle did not restore idle generation following")
			}
		})
	}
}

func TestSessionProbeNeverReplaysFrameOnReplacement(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	client := &testMenuClient{generation: 5, session: true, packageID: pkg, coreGeneration: 9}
	d, err := newMenuDisplayWithClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.BindSession(pkg, 9)
	d.SetChangeDriven(true)
	clock := time.Unix(1700000000, 0)
	d.now = func() time.Time { return clock }
	d.Present()
	settleSessionFrame(t, d)
	client.mu.Lock()
	client.generation, client.coreGeneration = 6, 10
	client.mu.Unlock()
	clock = clock.Add(menuProbeInterval)
	d.Present()
	settleSessionFrame(t, d)
	if client.snapshotCalls() != 1 || !errors.Is(d.LastError(), ErrSessionDisplayChanged) {
		t.Fatal("change-driven probe redrew a captured frame on another session")
	}
}

// The bound session's picture comes from the runtime status its frames were
// accepted under. A rebind forgets it, and an out-of-frame picture is unknown.
func TestSessionPictureFollowsTheBoundPlane(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	client := &testMenuClient{generation: 5, session: true, packageID: pkg, coreGeneration: 9, picture: []int{312, 90, 656, 540}}
	d, err := newMenuDisplayWithClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Present()
	settleSessionFrame(t, d)
	if got := d.SessionPicture(); !got.Empty() {
		t.Fatalf("idle presenter reported a session picture: %v", got)
	}
	d.BindSession(pkg, 9)
	d.Present()
	settleSessionFrame(t, d)
	if got := d.SessionPicture(); got != image.Rect(312, 90, 968, 630) {
		t.Fatalf("picture = %v", got)
	}
	d.BindSession(pkg, 9)
	if got := d.SessionPicture(); !got.Empty() {
		t.Fatalf("rebind kept the old picture: %v", got)
	}
	client.mu.Lock()
	client.picture = []int{1000, 90, 656, 540}
	client.mu.Unlock()
	d.Present()
	settleSessionFrame(t, d)
	if got := d.SessionPicture(); !got.Empty() {
		t.Fatalf("out-of-frame picture accepted: %v", got)
	}
}

// A paused game's status is probed often enough for its message to go with
// the pause, and a rebind forgets it.
func TestSessionPauseIsProbedFastWhileItLasts(t *testing.T) {
	testSessionPause(t, func(c *testMenuClient) MenuPresenter { return c })
	// With damage, a changed frame goes out under a cached status.
	testSessionPause(t, func(c *testMenuClient) MenuPresenter { return damageMenuClient{c} })
}

type damageMenuClient struct{ *testMenuClient }

func (c damageMenuClient) PresentDamage(ctx context.Context, generation uint64, pixels []byte, _ menudisplay.Damage) (menudisplay.Result, error) {
	return c.Present(ctx, generation, pixels)
}

func testSessionPause(t *testing.T, present func(*testMenuClient) MenuPresenter) {
	t.Helper()
	pkg := strings.Repeat("a", 64)
	client := &testMenuClient{generation: 5, session: true, packageID: pkg, coreGeneration: 9}
	d, err := newMenuDisplayWithClient(present(client))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.BindSession(pkg, 9)
	d.SetChangeDriven(true)
	clock := time.Unix(1700000000, 0)
	d.now = func() time.Time { return clock }
	setPaused := func(button string) {
		client.mu.Lock()
		client.pausedButton = button
		client.mu.Unlock()
	}
	after := func(wait time.Duration) string {
		clock = clock.Add(wait)
		d.Present()
		settleSessionFrame(t, d)
		return d.SessionPaused()
	}
	after(0)
	setPaused("l")
	if got := after(menuPausedProbeInterval); got != "" {
		t.Fatalf("a running game was probed early: %q", got)
	}
	if got := after(menuProbeInterval); got != "l" {
		t.Fatalf("paused = %q", got)
	}
	// The frame that puts the message up.
	d.Clear(RGB(2, 0, 0))
	if got := after(0); got != "l" {
		t.Fatalf("the message's own frame lost the pause: %q", got)
	}
	setPaused("")
	if got := after(menuPausedProbeInterval); got != "" {
		t.Fatalf("the pause outlived the game's: %q", got)
	}
	// The frame that takes the message down goes out right after the probe.
	d.Clear(RGB(1, 0, 0))
	if got := after(0); got != "" {
		t.Fatalf("the next frame brought the pause back: %q", got)
	}
	setPaused("l")
	after(menuProbeInterval)
	d.BindSession(pkg, 9)
	if got := d.SessionPaused(); got != "" {
		t.Fatalf("rebind kept the pause: %q", got)
	}
}
