package gfx

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func recvMenuAck(t *testing.T, acks <-chan MenuPresentAck) MenuPresentAck {
	t.Helper()
	select {
	case ack := <-acks:
		return ack
	case <-time.After(time.Second):
		t.Fatal("present was not acknowledged to the sink")
	}
	return MenuPresentAck{}
}

func TestMenuDisplayPresentAckSinkReportsOrdinaryAndProbePresents(t *testing.T) {
	d, client := newChangeDrivenMenu(t, 3, true)
	clock := newMenuClock()
	d.now = clock.Now
	acks := make(chan MenuPresentAck, 4)
	d.SetPresentAckSink(func(ack MenuPresentAck) { acks <- ack })

	d.Clear(RGB(1, 2, 3))
	presentMenu(t, d, client)
	waitMenuIdle(t, d, client, 1)
	if ack := recvMenuAck(t, acks); ack.Probe || ack.Generation != 3 || ack.Seq == 0 || ack.DisplayedSequence != 1 {
		t.Fatalf("ordinary ack = %+v", ack)
	}

	// Lost scanout sends the unchanged frame from a status probe.
	client.mu.Lock()
	client.live = &menudisplay.Live{Enabled: false}
	client.mu.Unlock()
	clock.Advance(menuProbeInterval)
	d.Present()
	waitMenuIdle(t, d, client, 2)
	if ack := recvMenuAck(t, acks); !ack.Probe || ack.Generation != 3 || ack.DisplayedSequence != 2 {
		t.Fatalf("probe ack = %+v", ack)
	}
}

func TestMenuDisplayPresentAckSinkSkipsFailedPresent(t *testing.T) {
	d, client := newChangeDrivenMenu(t, 3, true)
	acks := make(chan MenuPresentAck, 4)
	d.SetPresentAckSink(func(ack MenuPresentAck) { acks <- ack })
	client.mu.Lock()
	client.fail = true
	client.mu.Unlock()
	d.Clear(RGB(1, 2, 3))
	presentMenu(t, d, client)
	waitMenuIdle(t, d, client, 1)
	select {
	case ack := <-acks:
		t.Fatalf("failed present acknowledged: %+v", ack)
	case <-time.After(50 * time.Millisecond):
	}
}
