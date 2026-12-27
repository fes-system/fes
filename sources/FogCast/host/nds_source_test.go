// SPDX-License-Identifier: GPL-3.0-or-later
package host

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// An in-memory replacement bridge accepts input and confirms every event.
type ndsReplacement struct {
	confirmedCountingBridge
	frames chan protocol.InputFrame
}

func (b *ndsReplacement) Dial(context.Context) (net.Conn, error) {
	c, peer := net.Pipe()
	go func() {
		defer peer.Close()
		br := bufio.NewReader(peer)
		if _, err := br.ReadBytes('\n'); err != nil {
			return
		}
		if _, err := io.WriteString(peer, "{\"ok\":true}\n"); err != nil {
			return
		}
		for {
			f, err := protocol.DecodeInputFrame(br, 4096)
			if err != nil {
				return
			}
			if f.Header.Type == protocol.InputTypeInput {
				b.frames <- f
				continue
			}
			f.Header.Type = protocol.InputTypePong
			if f.Header.Flags == protocol.InputFlagReceiptRequested {
				f.Header.Type = protocol.InputTypeReceipt
			}
			f.Header.Flags = 0
			f.ServerMonoNS = 1
			wire, err := protocol.EncodeInputFrame(f)
			if err != nil {
				return
			}
			if _, err := peer.Write(wire); err != nil {
				return
			}
		}
	}()
	return c, nil
}

func TestNDSLauncherDisconnectEndsStroke(t *testing.T) {
	for _, loss := range []string{"heartbeat", "drag", "penOnly"} {
		t.Run(loss, func(t *testing.T) {
			r, peer := confirmedRig(t, time.Second)
			defer r.Close()
			next := &ndsReplacement{frames: make(chan protocol.InputFrame, 8)}
			r.core, r.ndsGeneration, r.bridge, r.grace, r.heartbeat = protocol.NDSCore, 3, next, time.Second, time.Hour
			source, err := r.ClaimSource("7")
			if err != nil {
				t.Fatal(err)
			}
			button, _ := remoteinput.NormalizeGamepad("a", true)
			pen := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute, Code: 1, Value: 640 | 540<<16}
			events := []remoteinput.Event{button, pen}
			if loss == "penOnly" {
				events = events[1:]
			}
			for _, e := range events {
				done := make(chan error, 1)
				go func() { done <- source.SendEvent(t.Context(), e, time.Now()) }()
				f := readConfirmedFrame(t, peer)
				if f.Code != uint16(e.Code) || f.Device != uint8(e.Device) {
					t.Fatalf("press = %+v", f)
				}
				replyConfirmed(t, peer, readConfirmedFrame(t, peer))
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			// The old kit stream releases both controls on disconnect. Its next
			// motion would be a fresh contact, even without a new physical press.
			peer.Close()
			if loss == "heartbeat" {
				r.mu.Lock()
				r.heartbeat = 5 * time.Millisecond
				r.startHeartbeatLocked()
				r.mu.Unlock()
				timeout := time.Now().Add(time.Second)
				for source.Check() == nil && r.Status().Metrics.StateResyncs == 0 && time.Now().Before(timeout) {
					time.Sleep(time.Millisecond)
				}
			} else {
				r.closeConnLocked()
			}
			pen.Value++
			err = source.SendEvent(t.Context(), pen, time.Now())
			if err == nil || source.Check() == nil || r.Status().Source != "" || len(next.frames) != 0 {
				for len(next.frames) > 0 {
					f := <-next.frames
					t.Logf("replacement input device=%d code=%d value=%08x generation=%d", f.Device, f.Code, f.Value, f.ServerMonoNS)
				}
				t.Fatalf("disconnected source still usable: send=%v, status=%+v", err, r.Status())
			}
			fresh, err := r.ClaimSource("7")
			if err != nil {
				t.Fatal(err)
			}
			if err := source.Close(); err != nil {
				t.Fatal(err)
			}
			if err := fresh.SendEvent(t.Context(), pen, time.Now()); err != nil {
				t.Fatal(err)
			}
			if len(next.frames) != 1 {
				t.Fatalf("fresh press sent %d frames", len(next.frames))
			}
			if f := <-next.frames; f.Value != pen.Value || f.Device != protocol.InputDeviceNDSTouch || f.ServerMonoNS != 3 {
				t.Fatalf("fresh press = %+v", f)
			}
		})
	}
}
