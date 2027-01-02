// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"testing"

	"github.com/soypat/lneto/tcp"
)

// The kit closes a connection, the client closes it too and acknowledges some
// more before the kit has sent its last acknowledgement.
func TestSegmentsInTimeWaitAreDropped(t *testing.T) {
	p, conn := newProbePeer(t)
	buf := make([]byte, 8192)
	for conn.BufferedInput() > 0 { // newProbePeer filled the buffer
		if _, err := conn.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	p.receive() // window update
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	fin, ok := p.receive()
	if !ok {
		t.Fatal("no FIN")
	}
	if _, flags := fin.OffsetAndFlags(); !flags.HasAny(tcp.FlagFIN) {
		t.Fatalf("flags %v, want FIN", flags)
	}
	p.ack++
	if err := p.send(p.seq, tcp.FlagFIN|tcp.FlagACK, nil); err != nil {
		t.Fatal(err)
	}
	p.seq++
	if state := conn.State(); state != tcp.StateTimeWait {
		t.Fatalf("state %v", state)
	}
	for range 3 {
		_ = p.send(p.seq, tcp.FlagACK, nil)
	}
	last, ok := p.receive()
	if !ok || last.Ack() != p.seq {
		t.Fatal("the client's FIN was not acknowledged")
	}
	if _, more := p.receive(); more {
		t.Fatal("more than one acknowledgement")
	}
}
