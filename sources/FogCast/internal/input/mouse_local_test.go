package input

import (
	"context"
	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"net"
	"testing"
	"time"
)

func TestLocalMouseStrictSequence(t *testing.T) {
	writes := make(chan mouseWrite, 8)
	mouse := &mouseSink{poster: func(_ context.Context, _ string, g uint64, x, y int16, b uint8) error {
		writes <- mouseWrite{x, y, b, g}
		return nil
	}}
	sink := &controllerPortsSink{mouse: mouse}
	c := newTargetControllerWithSink("127.0.0.1:0", sink)
	c.ports = sink
	c.ObserveCore(func(context.Context) (CoreObservation, error) {
		return CoreObservation{Active: true, Mouse: &MouseBinding{"pkg", 7}}, nil
	})
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { c.readLocal(ctx, a, false); close(done) }()
	f := protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1}, Seq: 1, Device: 2, Kind: 4, Action: 3, Value: 9}
	for _, seq := range []uint32{1, 1, 0, 2} {
		f.Seq = seq
		if err := bridge.WriteFrame(b, f); err != nil {
			t.Fatal(err)
		}
	}
	// A ping ordered after the inputs proves the duplicate checks have completed.
	f = protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypePing, Session: 1}, Seq: 3}
	if err := bridge.WriteFrame(b, f); err != nil {
		t.Fatal(err)
	}
	b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := protocol.DecodeInputFrame(b, 1024); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 {
		t.Fatalf("local duplicates delivered %d", len(writes))
	}
	b.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("local close")
	}
}

// While one report is on its way to the core, those behind it wait. They must
// go out as one, in order around a change of buttons, with no motion lost.
func TestLocalMouseMergesReportsThatWaited(t *testing.T) {
	writes := make(chan mouseWrite, 128)
	entered, release := make(chan struct{}, 128), make(chan struct{})
	mouse := &mouseSink{poster: func(_ context.Context, _ string, g uint64, x, y int16, b uint8) error {
		entered <- struct{}{}
		<-release
		writes <- mouseWrite{x, y, b, g}
		return nil
	}}
	sink := &controllerPortsSink{mouse: mouse}
	c := newTargetControllerWithSink("127.0.0.1:0", sink)
	c.ports = sink
	c.ObserveCore(func(context.Context) (CoreObservation, error) {
		return CoreObservation{Active: true, Mouse: &MouseBinding{"pkg", 7}}, nil
	})
	path := localSocketPath(t, "mouse.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			c.readLocal(ctx, conn, false)
		}
	}()
	peer, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	seq := uint32(0)
	send := func(dx, dy int16, buttons uint8) {
		t.Helper()
		seq++
		e := remoteinput.MouseEvent(dx, dy, buttons)
		if err := bridge.WriteFrame(peer, protocol.InputFrame{
			Header: protocol.InputHeader{Type: protocol.InputTypeInput, Session: 1}, Seq: seq,
			Device: uint8(e.Device), Kind: uint8(e.Kind), Action: uint8(e.Action), Code: uint16(e.Code), Value: e.Value,
		}); err != nil {
			t.Fatal(err)
		}
	}
	send(1, 0, 0)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first report not delivered")
	}
	for i := 0; i < 20; i++ {
		send(2, -1, 0)
	}
	send(0, 0, 1)
	send(0, 0, 0)
	for i := 0; i < 10; i++ {
		send(-3, 1, 0)
	}
	close(release)
	want := []mouseWrite{{1, 0, 0, 7}, {40, -20, 0, 7}, {0, 0, 1, 7}, {-30, 10, 0, 7}}
	for i, w := range want {
		select {
		case got := <-writes:
			if got != w {
				t.Fatalf("report %d: got %v want %v", i, got, w)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("report %d missing", i)
		}
	}
	select {
	case extra := <-writes:
		t.Fatalf("extra report %v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}
