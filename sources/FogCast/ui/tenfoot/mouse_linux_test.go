//go:build linux

package tenfoot

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/sys/unix"
)

func TestFramebufferMouseSYNAtomicCapture(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	fd := int(r.Fd())
	unix.SetNonblock(fd, true)
	a := newTestApp(NewClient("http://not-used", nil), 1280, 720)
	feed := &localPadRecorder{}
	a.localFeed = feed
	a.session = hostclient.SessionResult{State: "active", CoreMouse: true, Input: &hostclient.SessionInput{State: "attached", Ready: true}}
	// The normal hardware-room path selects the same local socket feed.
	a.localCores = &fakeLocalCores{}
	in := &nativeInput{fd: fd, kind: InputMouse, mapper: controller.NewMouseMapper()}
	ins := &nativeInputs{devices: []*nativeInput{in}}
	for _, v := range [][3]int32{{2, 0, 7}, {2, 1, -4}, {1, 272, 1}} {
		w.Write(nativeTestEvent(uint16(v[0]), uint16(v[1]), v[2]))
	}
	if _, err := ins.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	if a.playHIDTail != nil {
		t.Fatal("partial mouse packet")
	}
	w.Write(nativeTestEvent(0, 0, 0))
	if _, err := ins.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	tail := a.playHIDTail
	a.mu.Unlock()
	select {
	case <-tail:
	case <-time.After(testwait.Timeout):
		t.Fatal("mouse queue")
	}
	// No real HTTP server or evdev device is involved; held state is inspected
	// independently of the async delivery adapter.
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.playHIDHeld) != 1 {
		t.Fatal(a.playHIDHeld)
	}
	for _, e := range a.playHIDHeld {
		_, _, b, ok := remoteinput.MouseVector(e)
		if !ok || b != 1 {
			t.Fatal(e)
		}
	}
}

// playingMouse is a mouse on a pipe in front of a machine that takes one.
func playingMouse(t *testing.T) (*App, *localPadRecorder, *nativeInputs, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	fd := int(r.Fd())
	unix.SetNonblock(fd, true)
	a := newTestApp(NewClient("http://not-used", nil), 1280, 720)
	feed := &localPadRecorder{}
	a.localFeed = feed
	a.session = hostclient.SessionResult{State: "active", CoreMouse: true, Input: &hostclient.SessionInput{State: "attached", Ready: true}}
	a.localCores = &fakeLocalCores{}
	in := &nativeInput{fd: fd, kind: InputMouse, mapper: controller.NewMouseMapper()}
	return a, feed, &nativeInputs{automatic: true, devices: []*nativeInput{in}}, w
}

type mouseVector struct {
	x, y    int16
	buttons uint8
}

func sentMouse(t *testing.T, a *App, feed *localPadRecorder) []mouseVector {
	t.Helper()
	a.mu.Lock()
	tail := a.playHIDTail
	a.mu.Unlock()
	if tail != nil {
		select {
		case <-tail:
		case <-time.After(testwait.Timeout):
			t.Fatal("mouse queue")
		}
	}
	var got []mouseVector
	for _, e := range feed.events {
		x, y, b, ok := remoteinput.MouseVector(e)
		if !ok {
			t.Fatalf("not a mouse event: %+v", e)
		}
		got = append(got, mouseVector{x, y, b})
	}
	return got
}

func TestFramebufferMouseSendsOneVectorPerReadAndButtonState(t *testing.T) {
	a, feed, ins, w := playingMouse(t)
	report := func(dx, dy int32) {
		w.Write(nativeTestEvent(2, 0, dx))
		w.Write(nativeTestEvent(2, 1, dy))
		w.Write(nativeTestEvent(0, 0, 0))
	}
	for i := 0; i < 20; i++ {
		report(3, -2)
	}
	w.Write(nativeTestEvent(1, 272, 1))
	report(1, 1)
	report(1, 1)
	w.Write(nativeTestEvent(1, 272, 0))
	report(5, 0)
	if _, err := ins.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	want := []mouseVector{{60, -40, 0}, {2, 2, 1}, {5, 0, 0}}
	if got := sentMouse(t, a, feed); !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
}

func TestFramebufferMouseSurvivesDroppedEvents(t *testing.T) {
	a, feed, ins, w := playingMouse(t)
	// The left button is down by the time the launcher asks.
	ins.mouseKeys = func(_ int, _ uintptr, bitmap []byte) (int, error) {
		bitmap[272/8] |= 1 << (272 % 8)
		return len(bitmap), nil
	}
	write := func(events ...[3]int32) {
		for _, v := range events {
			w.Write(nativeTestEvent(uint16(v[0]), uint16(v[1]), v[2]))
		}
	}
	poll := func() {
		if _, err := ins.poll(a, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// A report cut short, then one that is older than the answer: its right
	// button has been released since, and that release is no longer queued.
	write([3]int32{2, 0, 9}, [3]int32{0, 3, 0}, [3]int32{1, 273, 1}, [3]int32{2, 1, 50}, [3]int32{0, 0, 0})
	poll()
	if len(ins.devices) != 1 {
		t.Fatal("dropped events unplugged the mouse")
	}
	write([3]int32{2, 0, 4}, [3]int32{0, 0, 0}, [3]int32{1, 272, 0}, [3]int32{0, 0, 0})
	poll()
	if got, want := sentMouse(t, a, feed), []mouseVector{{0, 0, 1}, {4, 0, 1}, {0, 0, 0}}; !slices.Equal(got, want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
}

func TestFramebufferLoopReadsPlayInputFasterThanItDraws(t *testing.T) {
	const reads = 60 // two seconds at the display's rate
	a, _, ins, _ := playingMouse(t)
	dev, err := gfx.NewSoftware(320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	n := 0
	var first, last time.Time
	err = framebufferLoop(context.Background(), Options{}, a, dev, func(app *App, now time.Time) (bool, error) {
		if n++; n == 1 {
			first = time.Now()
		}
		last = time.Now()
		if quit, err := ins.poll(app, now); quit || err != nil {
			return quit, err
		}
		return n == reads, nil
	}, "play-input")
	if err != nil {
		t.Fatal(err)
	}
	if took := last.Sub(first); took > time.Second {
		t.Fatalf("%d reads took %v", reads, took)
	}
}
