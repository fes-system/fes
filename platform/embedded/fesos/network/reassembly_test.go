// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"bytes"
	"testing"

	"github.com/soypat/lneto/tcp"
)

// A segment that arrives ahead of a lost one waits in the receive buffer.
// lneto v0.3.2 delivered other bytes in its place if the application had
// emptied the buffer before the lost segment came again.
func TestSegmentBehindLostOneSurvivesEmptiedBuffer(t *testing.T) {
	p, conn := newProbePeer(t)
	buf := make([]byte, 8192)
	for conn.BufferedInput() > 0 { // newProbePeer filled the buffer
		if _, err := conn.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	p.receive() // window update

	first, lost, ahead := bytes.Repeat([]byte{1}, 100), bytes.Repeat([]byte{2}, 200), bytes.Repeat([]byte{3}, 300)
	send := func(offset int, data []byte) {
		t.Helper()
		if err := p.send(p.seq+tcp.Value(offset), tcp.FlagACK, data); err != nil {
			t.Fatal(err)
		}
	}
	send(0, first)
	send(300, ahead)
	n, err := conn.Read(buf)
	if err != nil || !bytes.Equal(buf[:n], first) {
		t.Fatalf("read before the gap: %d bytes, %v", n, err)
	}
	send(100, lost)
	n, err = conn.Read(buf)
	if err != nil || !bytes.Equal(buf[:n], append(lost, ahead...)) {
		t.Fatalf("read after the gap: %d bytes %v, %v", n, buf[:n], err)
	}
}
