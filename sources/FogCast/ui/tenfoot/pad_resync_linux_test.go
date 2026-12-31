//go:build linux

package tenfoot

import (
	"maps"
	"os"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/controller"
	"golang.org/x/sys/unix"
)

// A pad read too late loses events. It used to be dropped and found again
// about a second later, and every press meanwhile did nothing.
func TestPadSurvivesDroppedEvents(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	fd := int(r.Fd())
	unix.SetNonblock(fd, true)
	device := controller.Device{Axes: map[uint16]controller.Range{16: {Min: -1, Max: 1}, 17: {Min: -1, Max: 1}}}
	in := &nativeInput{fd: fd, kind: InputGamepad, player: noLocalPlayer, mapper: controller.NewMapper(device), device: device}
	down := map[int]bool{}
	hat := map[uint16]int32{16: 0, 17: 0}
	ins := &nativeInputs{automatic: true, devices: []*nativeInput{in},
		heldKeys: func(_ int, _ uintptr, bitmap []byte) (int, error) {
			for code := range down {
				bitmap[code/8] |= 1 << (code % 8)
			}
			return len(bitmap), nil
		},
		padAxes: func(int) map[uint16]int32 { return maps.Clone(hat) },
	}
	a := newTestApp(nil, 1280, 720)
	ins.seed(a)
	poll := func(events ...[3]int32) {
		t.Helper()
		for _, v := range events {
			w.Write(nativeTestEvent(uint16(v[0]), uint16(v[1]), v[2]))
		}
		if quit, err := ins.poll(a, time.Now()); err != nil || quit {
			t.Fatalf("poll = %v, %v", quit, err)
		}
		if len(ins.devices) != 1 {
			t.Fatal("dropped events unplugged the pad")
		}
	}
	want := func(when string, cmds ...Command) {
		t.Helper()
		if len(ins.held) != len(cmds) {
			t.Fatalf("%s: held %v, want %v", when, ins.held, cmds)
		}
		for _, cmd := range cmds {
			if !ins.held[cmd] {
				t.Fatalf("%s: held %v, want %v", when, ins.held, cmds)
			}
		}
	}
	poll([3]int32{1, 311, 1}, [3]int32{3, 17, 1}, [3]int32{0, 0, 0})
	want("before", CmdFilterNext, CmdDown)
	// Lost: the shoulder and Down came up, and Right went down. What is
	// still queued, more than one read of it, is older than the answer.
	hat[16], hat[17] = 1, 0
	old := [][3]int32{{0, 3, 0}, {1, 310, 1}, {0, 0, 0}}
	for i := 0; i < 100; i++ {
		old = append(old, [3]int32{3, 17, -1}, [3]int32{0, 0, 0})
	}
	poll(old...)
	want("after", CmdRight)
	// Lost: another shoulder press, still held.
	hat[16] = 0
	down[310] = true
	poll([3]int32{0, 3, 0}, [3]int32{0, 0, 0})
	want("pressed meanwhile", CmdFilterPrev)
	poll([3]int32{1, 310, 0}, [3]int32{0, 0, 0})
	want("released")
}
