// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"net"
	"net/netip"
	"testing"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/ethernet"
	"github.com/soypat/lneto/ipv4"
	"github.com/soypat/lneto/tcp"
)

// probePeer is a hand-driven TCP client, because lneto itself never probes.
type probePeer struct {
	t        *testing.T
	e        *lnetoEngine
	seq, ack tcp.Value
	window   uint16
}

var (
	probeKitMAC  = [6]byte{2, 0, 0, 0, 0, 1}
	probePeerMAC = [6]byte{2, 0, 0, 0, 0, 2}
)

func (p *probePeer) send(seq tcp.Value, flags tcp.Flags, payload []byte) error {
	b := make([]byte, tcpAckFrameSize+len(payload))
	copy(b[tcpAckFrameSize:], payload)
	eth, _ := ethernet.NewFrame(b)
	*eth.DestinationHardwareAddr(), *eth.SourceHardwareAddr() = probeKitMAC, probePeerMAC
	eth.SetEtherType(ethernet.TypeIPv4)
	ip, _ := ipv4.NewFrame(b[14:])
	ip.SetVersionAndIHL(4, 5)
	ip.SetTotalLength(uint16(len(b) - 14))
	ip.SetTTL(64)
	ip.SetProtocol(lneto.IPProtoTCP)
	*ip.SourceAddr(), *ip.DestinationAddr() = [4]byte{192, 0, 2, 20}, [4]byte{192, 0, 2, 10}
	ip.SetCRC(ip.CalculateHeaderCRC())
	seg, _ := tcp.NewFrame(b[34:])
	seg.SetSourcePort(40000)
	seg.SetDestinationPort(8080)
	seg.SetSeq(seq)
	seg.SetAck(p.ack)
	seg.SetOffsetAndFlags(5, flags)
	seg.SetWindowSize(65535)
	var crc lneto.CRC791
	ip.CRCWriteTCPPseudo(&crc)
	seg.SetCRC(crc.PayloadSum16(seg.RawData()))
	return p.e.RecvInboundPacket(b)
}

// receive returns the next TCP segment from the engine and checks its sums.
func (p *probePeer) receive() (seg tcp.Frame, ok bool) {
	p.t.Helper()
	buf := make([]byte, 1518)
	n, err := p.e.WriteOutboundPacket(buf)
	if err != nil {
		p.t.Fatal(err)
	}
	if n == 0 {
		return seg, false
	}
	eth, ip, seg, ok := tcpIPv4Segment(buf[:n])
	if !ok || *eth.DestinationHardwareAddr() != probePeerMAC || *eth.SourceHardwareAddr() != probeKitMAC {
		p.t.Fatalf("bad frame % x", buf[:n])
	}
	var crc lneto.CRC791
	ip.CRCWriteTCPPseudo(&crc)
	if ip.CalculateHeaderCRC() != 0 || crc.PayloadSum16(seg.RawData()) != 0 && crc.PayloadSum16(seg.RawData()) != 0xffff {
		p.t.Fatal("bad checksum")
	}
	return seg, true
}

func newProbePeer(t *testing.T) (*probePeer, *tcp.Conn) {
	t.Helper()
	e := newLnetoEngine(nil)
	if err := e.Configure(net.HardwareAddr(probeKitMAC[:]), netip.MustParsePrefix("192.0.2.10/24"), netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.stop)
	ln, pool, _, err := e.listenTCP(8080)
	if err != nil {
		t.Fatal(err)
	}
	p := &probePeer{t: t, e: e, seq: 1000}
	if err := p.send(p.seq, tcp.FlagSYN, nil); err != nil {
		t.Fatal(err)
	}
	synack, ok := p.receive()
	if !ok {
		t.Fatal("no SYN-ACK")
	}
	p.seq++
	p.ack = synack.Seq() + 1
	if err := p.send(p.seq, tcp.FlagACK, nil); err != nil {
		t.Fatal(err)
	}
	conn, _, _, _, err := e.tryAccept(ln, pool)
	if err != nil || conn == nil {
		t.Fatalf("accept: %v %v", conn, err)
	}
	// Fill the receive buffer until the window is closed.
	for p.window = synack.WindowSize(); p.window != 0; {
		n := min(int(p.window), 1460)
		if err := p.send(p.seq, tcp.FlagACK|tcp.FlagPSH, make([]byte, n)); err != nil {
			t.Fatal(err)
		}
		p.seq += tcp.Value(n)
		for seg, ok := p.receive(); ok; seg, ok = p.receive() {
			p.window = seg.WindowSize()
		}
	}
	return p, conn
}

func TestWindowProbeRecoversLostWindowUpdate(t *testing.T) {
	p, conn := newProbePeer(t)

	// A probe before the application reads gets the closed window again.
	if err := p.send(p.seq-1, tcp.FlagACK, nil); err != nil {
		t.Fatal(err)
	}
	if seg, ok := p.receive(); !ok || seg.WindowSize() != 0 || seg.Ack() != p.seq {
		t.Fatal("closed window was not confirmed")
	}

	buf := make([]byte, 8192)
	if n, err := conn.Read(buf); err != nil || n == 0 {
		t.Fatalf("read: %d %v", n, err)
	}
	update, ok := p.receive()
	if !ok || update.WindowSize() == 0 {
		t.Fatal("no window update")
	}
	// The peer never sees that update. Only its probes can recover.
	for range 20 {
		if err := p.send(p.seq-1, tcp.FlagACK, nil); err != nil {
			t.Fatal(err)
		}
		seg, ok := p.receive()
		if !ok {
			t.Fatal("window probe was not answered")
		}
		_, flags := seg.OffsetAndFlags()
		if flags != tcp.FlagACK || seg.Seq() != p.ack || seg.Ack() != p.seq || seg.WindowSize() != update.WindowSize() {
			t.Fatalf("reply %v, want ack %d window %d", seg, p.seq, update.WindowSize())
		}
		if _, more := p.receive(); more {
			t.Fatal("more than one reply to one probe")
		}
	}
	// The transfer goes on.
	if err := p.send(p.seq, tcp.FlagACK|tcp.FlagPSH, []byte("more")); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Read(buf); err != nil || string(buf[:n]) != "more" {
		t.Fatalf("read after recovery: %q %v", buf[:n], err)
	}
}

func TestWindowProbeOnAbortedConnectionIsReset(t *testing.T) {
	p, conn := newProbePeer(t)
	conn.Abort()
	_ = p.send(p.seq-1, tcp.FlagACK, nil)
	for seg, ok := p.receive(); ok; seg, ok = p.receive() {
		if _, flags := seg.OffsetAndFlags(); !flags.HasAny(tcp.FlagRST) {
			t.Fatalf("aborted connection was kept alive: %v", seg)
		}
	}
	if len(p.e.probes.sent) != 0 {
		t.Fatal("reset connection is still remembered")
	}
}

func TestOrdinaryAcknowledgementGetsNoReply(t *testing.T) {
	p, _ := newProbePeer(t)
	if err := p.send(p.seq, tcp.FlagACK, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.receive(); ok {
		t.Fatal("plain acknowledgement was answered")
	}
}

func TestProbeRepliesStayBounded(t *testing.T) {
	p, _ := newProbePeer(t)
	for range 3 * maxProbeReplies {
		_ = p.send(p.seq-1, tcp.FlagACK, nil)
	}
	if len(p.e.probes.replies) != maxProbeReplies {
		t.Fatalf("%d replies queued", len(p.e.probes.replies))
	}
}
