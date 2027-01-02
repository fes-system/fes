// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"github.com/soypat/lneto"
	"github.com/soypat/lneto/ethernet"
	"github.com/soypat/lneto/ipv4"
	"github.com/soypat/lneto/tcp"
)

const (
	tcpAckFrameSize = 14 + 20 + 20
	maxProbeReplies = 8
	maxProbeFlows   = 256
)

type tcpFlow struct {
	peer      [4]byte
	peerPort  uint16
	localPort uint16
}

// sentAck is the acknowledgement and window a connection last sent.
type sentAck struct {
	flow   tcpFlow
	ack    tcp.Value
	window uint16
}

// probeResponder answers TCP window probes and keepalives, which lneto drops
// without the acknowledgement that RFC 9293 section 3.8.4 requires. When the
// acknowledgement that reopened a full receive window is lost, the peer's
// probe is the only thing left that can get the connection moving again.
// The reply repeats what the connection last sent, so it claims nothing new.
// The caller serializes access.
type probeResponder struct {
	sent    []sentAck // Most recently used first.
	replies [][]byte
}

func tcpIPv4Segment(b []byte) (eth ethernet.Frame, ip ipv4.Frame, seg tcp.Frame, ok bool) {
	eth, ip, ok = tcpIPv4Frame(b)
	if !ok {
		return eth, ip, seg, false
	}
	var v lneto.Validator
	ip.ValidateSize(&v)
	if v.ErrPop() != nil {
		return eth, ip, seg, false
	}
	seg, err := tcp.NewFrame(ip.Payload())
	if err != nil {
		return eth, ip, seg, false
	}
	seg.ValidateSize(&v)
	return eth, ip, seg, v.ErrPop() == nil
}

func (p *probeResponder) find(flow tcpFlow) int {
	for i := range p.sent {
		if p.sent[i].flow == flow {
			return i
		}
	}
	return -1
}

// noteSent remembers what an outgoing frame told its peer.
func (p *probeResponder) noteSent(frame []byte) {
	_, ip, seg, ok := tcpIPv4Segment(frame)
	if !ok {
		return
	}
	flow := tcpFlow{*ip.DestinationAddr(), seg.DestinationPort(), seg.SourcePort()}
	i := p.find(flow)
	_, flags := seg.OffsetAndFlags()
	if flags.HasAny(tcp.FlagRST) {
		if i >= 0 {
			p.sent = append(p.sent[:i], p.sent[i+1:]...)
		}
		return
	}
	if !flags.HasAny(tcp.FlagACK) {
		return
	}
	if i < 0 {
		if len(p.sent) < maxProbeFlows {
			p.sent = append(p.sent, sentAck{})
		}
		i = len(p.sent) - 1
	}
	p.sent[i] = sentAck{flow: flow, ack: seg.Ack(), window: seg.WindowSize()}
	p.touch(i)
}

func (p *probeResponder) touch(i int) {
	used := p.sent[i]
	copy(p.sent[1:i+1], p.sent[:i])
	p.sent[0] = used
}

// noteReceived queues a reply when frame is a probe that lneto accepted: a bare
// acknowledgement numbered one below the next byte the connection expects.
func (p *probeResponder) noteReceived(frame []byte) {
	eth, ip, seg, ok := tcpIPv4Segment(frame)
	if !ok || len(seg.Payload()) != 0 || len(p.replies) >= maxProbeReplies {
		return
	}
	i := p.find(tcpFlow{*ip.SourceAddr(), seg.SourcePort(), seg.DestinationPort()})
	_, flags := seg.OffsetAndFlags()
	if i < 0 || flags != tcp.FlagACK || seg.Seq() != p.sent[i].ack-1 {
		return
	}
	last := p.sent[i]
	p.touch(i) // A stalled connection must outlast later short ones.

	b := make([]byte, tcpAckFrameSize)
	outEth, _ := ethernet.NewFrame(b)
	*outEth.DestinationHardwareAddr() = *eth.SourceHardwareAddr()
	*outEth.SourceHardwareAddr() = *eth.DestinationHardwareAddr()
	outEth.SetEtherType(ethernet.TypeIPv4)
	outIP, _ := ipv4.NewFrame(b[14:])
	outIP.SetVersionAndIHL(4, 5)
	outIP.SetTotalLength(tcpAckFrameSize - 14)
	outIP.SetTTL(64)
	outIP.SetProtocol(lneto.IPProtoTCP)
	*outIP.SourceAddr() = *ip.DestinationAddr()
	*outIP.DestinationAddr() = *ip.SourceAddr()
	outIP.SetCRC(outIP.CalculateHeaderCRC())
	outSeg, _ := tcp.NewFrame(b[34:])
	outSeg.SetSourcePort(seg.DestinationPort())
	outSeg.SetDestinationPort(seg.SourcePort())
	outSeg.SetSeq(seg.Ack())
	outSeg.SetAck(last.ack)
	outSeg.SetOffsetAndFlags(5, tcp.FlagACK)
	outSeg.SetWindowSize(last.window)
	var crc lneto.CRC791
	outIP.CRCWriteTCPPseudo(&crc)
	outSeg.SetCRC(crc.PayloadSum16(outSeg.RawData()))
	p.replies = append(p.replies, b)
}

// next copies the oldest queued reply into buf.
func (p *probeResponder) next(buf []byte) int {
	if len(p.replies) == 0 || len(buf) < len(p.replies[0]) {
		return 0
	}
	n := copy(buf, p.replies[0])
	p.replies = p.replies[1:]
	return n
}
