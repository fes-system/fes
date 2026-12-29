// SPDX-License-Identifier: GPL-3.0-or-later

package pc386net

import "encoding/binary"

var (
	// NatGatewayIP is the virtual NAT gateway address (10.0.2.2).
	NatGatewayIP = IPv4Addr{10, 0, 2, 2}
	// NatDnsIP is the virtual NAT DNS address (10.0.2.3).
	NatDnsIP = IPv4Addr{10, 0, 2, 3}
	// NatGuestIP is the DHCP-assigned guest IPv4 address (10.0.2.15).
	NatGuestIP = IPv4Addr{10, 0, 2, 15}
	// NatNetmask is the virtual LAN netmask (255.255.255.0).
	NatNetmask = IPv4Addr{255, 255, 255, 0}
	// NatGatewayMac is the virtual NAT gateway MAC address.
	NatGatewayMac = MacAddr{0x02, 0xFE, 0x53, 0x00, 0x00, 0x02}
)

const (
	MaxToGuestBytes  = 65536
	TcpRtoMs         = uint64(250)
	TcpZeroWinProbeMs = uint64(500)
	tcpMss           = 1400
)

// TcpKey uniquely identifies a guest-initiated TCP connection.
type TcpKey struct {
	DstIP   IPv4Addr
	SrcPort uint16
	DstPort uint16
}

// NatCallbacks wires UserNetStack to host transport handlers.
type NatCallbacks struct {
	EmitFrame  func(frame []byte)
	OnUdpTx    func(dstIP IPv4Addr, srcPort, dstPort uint16, payload []byte)
	OnDnsQuery func(srcPort uint16, payload []byte)
	OnIcmpEcho func(dstIP IPv4Addr, id, seq uint16, payload []byte)
	OnTcpSyn   func(key TcpKey)
	OnTcpData  func(key TcpKey, data []byte) (accepted int, newWindow uint16)
	OnTcpFin   func(key TcpKey)
	OnTcpRst   func(key TcpKey)
}

type tcpConn struct {
	key               TcpKey
	guestNextSeq      uint32
	hostUna           uint32
	hostNextSeq       uint32
	hostMaxSeq        uint32
	guestRwnd         uint16
	localRwnd         uint16
	synAcked          bool
	hostFinQueued     bool
	hostFinSent       bool
	hostFinAcked      bool
	dupAcks           uint8
	zeroWinProbing    bool
	lastTxMs          uint64
	lastZeroWinProbeMs uint64
	toGuest           []byte
}

// UserNetStack is a pure user-mode Ethernet + ARP + DHCP + IPv4 + ICMP + UDP/TCP NAT stack.
type UserNetStack struct {
	guestMac MacAddr
	cb       NatCallbacks
	ipID     uint16
	tcpIsn   uint32
	tcpConns []*tcpConn
}

// NewUserNetStack returns a new NAT stack for guestMac.
func NewUserNetStack(guestMac MacAddr, cb NatCallbacks) *UserNetStack {
	return &UserNetStack{
		guestMac: guestMac,
		cb:       cb,
		ipID:     1,
		tcpIsn:   0x10203040,
	}
}

// InternetChecksum computes RFC 1071 ones-complement checksum.
func InternetChecksum(data []byte, initial uint32) uint16 {
	sum := initial
	i := 0
	for i+1 < len(data) {
		sum += (uint32(data[i]) << 8) | uint32(data[i+1])
		i += 2
	}
	if i < len(data) {
		sum += uint32(data[i]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	return uint16(^sum & 0xFFFF)
}

func pseudoHeaderSum(src, dst IPv4Addr, proto byte, l4Len int) uint32 {
	sum := uint32(src[0])<<8 | uint32(src[1])
	sum += uint32(src[2])<<8 | uint32(src[3])
	sum += uint32(dst[0])<<8 | uint32(dst[1])
	sum += uint32(dst[2])<<8 | uint32(dst[3])
	sum += uint32(proto)
	sum += uint32(l4Len)
	return (sum & 0xFFFF) + (sum >> 16)
}

// OnGuestFrame processes one Ethernet frame transmitted by the guest NIC.
func (s *UserNetStack) OnGuestFrame(frame []byte, nowMs uint64) {
	if len(frame) < ethHdrBytes {
		return
	}
	ethType := binary.BigEndian.Uint16(frame[12:14])
	switch ethType {
	case 0x0806:
		s.handleARP(frame[ethHdrBytes:])
	case 0x0800:
		s.handleIPv4(frame[ethHdrBytes:], nowMs)
	}
}

func (s *UserNetStack) handleARP(pkt []byte) {
	if len(pkt) < 28 || s.cb.EmitFrame == nil {
		return
	}
	if binary.BigEndian.Uint16(pkt[0:2]) != 1 || binary.BigEndian.Uint16(pkt[2:4]) != 0x0800 ||
		pkt[4] != 6 || pkt[5] != 4 || binary.BigEndian.Uint16(pkt[6:8]) != 1 {
		return
	}
	var tpa IPv4Addr
	copy(tpa[:], pkt[24:28])
	if tpa != NatGatewayIP && tpa != NatDnsIP {
		return
	}
	out := make([]byte, minEthFrame)
	copy(out[0:6], pkt[8:14])
	copy(out[6:12], NatGatewayMac[:])
	binary.BigEndian.PutUint16(out[12:14], 0x0806)
	a := out[14:]
	binary.BigEndian.PutUint16(a[0:2], 1)
	binary.BigEndian.PutUint16(a[2:4], 0x0800)
	a[4], a[5] = 6, 4
	binary.BigEndian.PutUint16(a[6:8], 2) // ARP Reply
	copy(a[8:14], NatGatewayMac[:])
	copy(a[14:18], tpa[:])
	copy(a[18:24], pkt[8:14])
	copy(a[24:28], pkt[14:18])
	s.cb.EmitFrame(out)
}

func (s *UserNetStack) handleIPv4(pkt []byte, nowMs uint64) {
	if len(pkt) < 20 || pkt[0]>>4 != 4 {
		return
	}
	ihl := int(pkt[0]&0x0F) * 4
	if ihl < 20 || len(pkt) < ihl {
		return
	}
	totalLen := int(binary.BigEndian.Uint16(pkt[2:4]))
	if totalLen < ihl || totalLen > len(pkt) {
		return
	}
	var dst IPv4Addr
	copy(dst[:], pkt[16:20])
	proto := pkt[9]
	l4 := pkt[ihl:totalLen]
	switch proto {
	case 1:
		s.handleICMP(dst, l4)
	case 17:
		s.handleUDP(dst, l4)
	case 6:
		s.handleTCP(dst, l4, nowMs)
	}
}

func (s *UserNetStack) handleICMP(dst IPv4Addr, pkt []byte) {
	if len(pkt) < 8 || pkt[0] != 8 || pkt[1] != 0 {
		return
	}
	id := binary.BigEndian.Uint16(pkt[4:6])
	seq := binary.BigEndian.Uint16(pkt[6:8])
	payload := pkt[8:]
	if dst == NatGatewayIP || dst == NatDnsIP {
		s.InjectIcmpEchoReply(dst, id, seq, payload)
	} else if s.cb.OnIcmpEcho != nil {
		s.cb.OnIcmpEcho(dst, id, seq, append([]byte(nil), payload...))
	}
}

func (s *UserNetStack) handleUDP(dst IPv4Addr, pkt []byte) {
	if len(pkt) < 8 {
		return
	}
	srcPort := binary.BigEndian.Uint16(pkt[0:2])
	dstPort := binary.BigEndian.Uint16(pkt[2:4])
	udpLen := int(binary.BigEndian.Uint16(pkt[4:6]))
	if udpLen < 8 || udpLen > len(pkt) {
		return
	}
	payload := pkt[8:udpLen]
	if dstPort == 67 && srcPort == 68 {
		s.handleDHCP(payload)
		return
	}
	if dst == NatDnsIP && dstPort == 53 {
		if s.cb.OnDnsQuery != nil {
			s.cb.OnDnsQuery(srcPort, append([]byte(nil), payload...))
		}
		return
	}
	if s.cb.OnUdpTx != nil {
		s.cb.OnUdpTx(dst, srcPort, dstPort, append([]byte(nil), payload...))
	}
}

func (s *UserNetStack) handleDHCP(p []byte) {
	if len(p) < 244 || p[0] != 1 {
		return
	}
	if binary.BigEndian.Uint32(p[236:240]) != 0x63825363 {
		return
	}
	var msgType byte
	off := 240
	for off < len(p) {
		opt := p[off]
		off++
		if opt == 255 {
			break
		}
		if opt == 0 {
			continue
		}
		if off >= len(p) {
			break
		}
		olen := int(p[off])
		off++
		if off+olen > len(p) {
			break
		}
		if opt == 53 && olen == 1 {
			msgType = p[off]
		}
		off += olen
	}
	var replyType byte
	switch msgType {
	case 1:
		replyType = 2 // DISCOVER -> OFFER
	case 3:
		replyType = 5 // REQUEST -> ACK
	default:
		return
	}
	d := make([]byte, 300)
	d[0], d[1], d[2] = 2, 1, 6 // BOOTREPLY, Ethernet, hlen=6
	copy(d[4:8], p[4:8])       // xid
	copy(d[16:20], NatGuestIP[:])
	copy(d[20:24], NatGatewayIP[:])
	copy(d[28:44], p[28:44])
	binary.BigEndian.PutUint32(d[236:240], 0x63825363)

	o := 240
	d[o], d[o+1], d[o+2] = 53, 1, replyType
	o += 3
	d[o], d[o+1] = 54, 4
	copy(d[o+2:o+6], NatGatewayIP[:])
	o += 6
	d[o], d[o+1] = 51, 4
	binary.BigEndian.PutUint32(d[o+2:o+6], 86400)
	o += 6
	d[o], d[o+1] = 1, 4
	copy(d[o+2:o+6], NatNetmask[:])
	o += 6
	d[o], d[o+1] = 3, 4
	copy(d[o+2:o+6], NatGatewayIP[:])
	o += 6
	d[o], d[o+1] = 6, 4
	copy(d[o+2:o+6], NatDnsIP[:])
	o += 6
	d[o] = 255

	l4 := make([]byte, 8+len(d))
	binary.BigEndian.PutUint16(l4[0:2], 67)
	binary.BigEndian.PutUint16(l4[2:4], 68)
	binary.BigEndian.PutUint16(l4[4:6], uint16(len(l4)))
	copy(l4[8:], d)
	csum := InternetChecksum(l4, pseudoHeaderSum(NatGatewayIP, IPv4Addr{255, 255, 255, 255}, 17, len(l4)))
	if csum == 0 {
		csum = 0xFFFF
	}
	binary.BigEndian.PutUint16(l4[6:8], csum)
	s.emitIPv4(NatGatewayIP, IPv4Addr{255, 255, 255, 255}, 17, l4, true)
}

func (s *UserNetStack) findTCP(key TcpKey) *tcpConn {
	for _, c := range s.tcpConns {
		if c.key == key {
			return c
		}
	}
	return nil
}

func (s *UserNetStack) removeTCP(key TcpKey) {
	kept := s.tcpConns[:0]
	for _, c := range s.tcpConns {
		if c.key != key {
			kept = append(kept, c)
		}
	}
	s.tcpConns = kept
}

func (s *UserNetStack) handleTCP(dst IPv4Addr, pkt []byte, nowMs uint64) {
	if len(pkt) < 20 {
		return
	}
	hdrLen := int((pkt[12]>>4)&0x0F) * 4
	if hdrLen < 20 || hdrLen > len(pkt) {
		return
	}
	key := TcpKey{
		DstIP:   dst,
		SrcPort: binary.BigEndian.Uint16(pkt[0:2]),
		DstPort: binary.BigEndian.Uint16(pkt[2:4]),
	}
	seq := binary.BigEndian.Uint32(pkt[4:8])
	ackNum := binary.BigEndian.Uint32(pkt[8:12])
	flags := pkt[13]
	guestWin := binary.BigEndian.Uint16(pkt[14:16])
	syn := flags&0x02 != 0
	ack := flags&0x10 != 0
	fin := flags&0x01 != 0
	rst := flags&0x04 != 0
	data := pkt[hdrLen:]

	if rst {
		s.removeTCP(key)
		if s.cb.OnTcpRst != nil {
			s.cb.OnTcpRst(key)
		}
		return
	}
	if syn && !ack {
		s.removeTCP(key)
		conn := &tcpConn{
			key:          key,
			guestNextSeq: seq + 1,
			hostUna:      s.tcpIsn,
			hostNextSeq:  s.tcpIsn,
			hostMaxSeq:   s.tcpIsn,
			guestRwnd:    guestWin,
			localRwnd:    65535,
			lastTxMs:     nowMs,
		}
		s.tcpIsn += 65537
		s.tcpConns = append(s.tcpConns, conn)
		if s.cb.OnTcpSyn != nil {
			s.cb.OnTcpSyn(key)
		}
		return
	}
	conn := s.findTCP(key)
	if conn == nil {
		return
	}
	conn.guestRwnd = guestWin
	if conn.guestRwnd > 0 {
		conn.zeroWinProbing = false
	} else if !conn.zeroWinProbing && len(conn.toGuest) > 0 {
		conn.zeroWinProbing = true
		conn.lastZeroWinProbeMs = nowMs
	}
	if ack && conn.synAcked {
		inFlight := conn.hostMaxSeq - conn.hostUna
		delta := ackNum - conn.hostUna
		if delta > 0 && delta <= inFlight {
			if conn.hostFinSent && delta == inFlight && len(conn.toGuest) == 0 {
				conn.hostFinAcked = true
			}
			ackedBytes := int(delta)
			if ackedBytes > len(conn.toGuest) {
				ackedBytes = len(conn.toGuest)
			}
			if ackedBytes > 0 {
				conn.toGuest = append(conn.toGuest[:0], conn.toGuest[ackedBytes:]...)
			}
			sentAhead := conn.hostNextSeq - conn.hostUna
			conn.hostUna = ackNum
			if sentAhead < delta {
				conn.hostNextSeq = ackNum
			}
			conn.dupAcks = 0
			conn.lastTxMs = nowMs
			if len(conn.toGuest) == 0 {
				conn.zeroWinProbing = false
			}
		} else if delta == 0 && len(data) == 0 && !fin && inFlight > 0 {
			conn.dupAcks++
			if conn.dupAcks >= 3 {
				conn.hostNextSeq = conn.hostUna
				if len(conn.toGuest) == 0 && conn.hostFinSent && !conn.hostFinAcked {
					conn.hostFinSent = false
				}
				conn.dupAcks = 0
			}
		}
	}
	origDataLen := uint32(len(data))
	ackNeeded := false
	if len(data) > 0 {
		diff := int32(seq - conn.guestNextSeq)
		if diff == 0 {
			accepted := len(data)
			newWin := conn.localRwnd
			if s.cb.OnTcpData != nil {
				accepted, newWin = s.cb.OnTcpData(key, data)
				if accepted > len(data) {
					accepted = len(data)
				}
			}
			conn.guestNextSeq += uint32(accepted)
			conn.localRwnd = newWin
			ackNeeded = true
		} else if diff < 0 && int32(seq+origDataLen-conn.guestNextSeq) > 0 {
			// Partially overlapping retransmit: deliver only new tail bytes.
			tail := data[uint32(-diff):]
			accepted := len(tail)
			newWin := conn.localRwnd
			if s.cb.OnTcpData != nil {
				accepted, newWin = s.cb.OnTcpData(key, tail)
				if accepted > len(tail) {
					accepted = len(tail)
				}
			}
			conn.guestNextSeq += uint32(accepted)
			conn.localRwnd = newWin
			ackNeeded = true
		} else {
			// Duplicate or out-of-order segment: re-ACK current cumulative sequence.
			ackNeeded = true
		}
	}
	if fin {
		if seq+origDataLen == conn.guestNextSeq {
			conn.guestNextSeq++
			ackNeeded = true
			s.emitTCPSegment(key, conn.hostNextSeq, conn.guestNextSeq, 0x10, conn.localRwnd, nil)
			if s.cb.OnTcpFin != nil {
				s.cb.OnTcpFin(key)
			}
			return
		}
		// Duplicate or out-of-order FIN: re-ACK without firing OnTcpFin again.
		ackNeeded = true
	}
	if ackNeeded {
		s.emitTCPSegment(key, conn.hostNextSeq, conn.guestNextSeq, 0x10, conn.localRwnd, nil)
	}
}

func (s *UserNetStack) emitIPv4(src, dst IPv4Addr, proto byte, l4 []byte, broadcast bool) {
	if s.cb.EmitFrame == nil {
		return
	}
	ipLen := 20 + len(l4)
	if ethHdrBytes+ipLen > maxEthFrame {
		return
	}
	total := ethHdrBytes + ipLen
	if total < minEthFrame {
		total = minEthFrame
	}
	out := make([]byte, total)
	if broadcast {
		for i := 0; i < 6; i++ {
			out[i] = 0xFF
		}
	} else {
		copy(out[0:6], s.guestMac[:])
	}
	copy(out[6:12], NatGatewayMac[:])
	binary.BigEndian.PutUint16(out[12:14], 0x0800)
	ip := out[14:34]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
	binary.BigEndian.PutUint16(ip[4:6], s.ipID)
	s.ipID++
	ip[8] = 64
	ip[9] = proto
	copy(ip[12:16], src[:])
	copy(ip[16:20], dst[:])
	binary.BigEndian.PutUint16(ip[10:12], InternetChecksum(ip, 0))
	copy(out[34:], l4)
	s.cb.EmitFrame(out)
}

// InjectUdpRx emits a UDPv4 packet toward the guest.
func (s *UserNetStack) InjectUdpRx(srcIP IPv4Addr, srcPort, dstPort uint16, payload []byte) {
	l4 := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(l4[0:2], srcPort)
	binary.BigEndian.PutUint16(l4[2:4], dstPort)
	binary.BigEndian.PutUint16(l4[4:6], uint16(len(l4)))
	copy(l4[8:], payload)
	csum := InternetChecksum(l4, pseudoHeaderSum(srcIP, NatGuestIP, 17, len(l4)))
	if csum == 0 {
		csum = 0xFFFF
	}
	binary.BigEndian.PutUint16(l4[6:8], csum)
	s.emitIPv4(srcIP, NatGuestIP, 17, l4, false)
}

// InjectDnsReply emits a DNS reply from NatDnsIP:53 toward the guest.
func (s *UserNetStack) InjectDnsReply(dstPort uint16, payload []byte) {
	s.InjectUdpRx(NatDnsIP, 53, dstPort, payload)
}

// InjectIcmpEchoReply emits an ICMPv4 Echo Reply toward the guest.
func (s *UserNetStack) InjectIcmpEchoReply(srcIP IPv4Addr, id, seq uint16, payload []byte) {
	l4 := make([]byte, 8+len(payload))
	l4[0], l4[1] = 0, 0
	binary.BigEndian.PutUint16(l4[4:6], id)
	binary.BigEndian.PutUint16(l4[6:8], seq)
	copy(l4[8:], payload)
	binary.BigEndian.PutUint16(l4[2:4], InternetChecksum(l4, 0))
	s.emitIPv4(srcIP, NatGuestIP, 1, l4, false)
}

func (s *UserNetStack) emitTCPSegment(key TcpKey, seq, ack uint32, flags byte, window uint16, data []byte) {
	l4 := make([]byte, 20+len(data))
	binary.BigEndian.PutUint16(l4[0:2], key.DstPort)
	binary.BigEndian.PutUint16(l4[2:4], key.SrcPort)
	binary.BigEndian.PutUint32(l4[4:8], seq)
	binary.BigEndian.PutUint32(l4[8:12], ack)
	l4[12] = 0x50
	l4[13] = flags
	binary.BigEndian.PutUint16(l4[14:16], window)
	copy(l4[20:], data)
	binary.BigEndian.PutUint16(l4[16:18], InternetChecksum(l4, pseudoHeaderSum(key.DstIP, NatGuestIP, 6, len(l4))))
	s.emitIPv4(key.DstIP, NatGuestIP, 6, l4, false)
}

// InjectTcpSynAck sends SYN+ACK for an established host TCP connection.
func (s *UserNetStack) InjectTcpSynAck(key TcpKey, nowMs uint64) {
	conn := s.findTCP(key)
	if conn == nil || conn.synAcked {
		return
	}
	conn.synAcked = true
	s.emitTCPSegment(key, conn.hostUna, conn.guestNextSeq, 0x12, conn.localRwnd, nil)
	conn.hostUna++
	conn.hostNextSeq = conn.hostUna
	conn.hostMaxSeq = conn.hostUna
	conn.lastTxMs = nowMs
}

// InjectTcpData queues inbound TCP bytes for delivery to the guest.
func (s *UserNetStack) InjectTcpData(key TcpKey, data []byte, nowMs uint64) int {
	conn := s.findTCP(key)
	if conn == nil || !conn.synAcked || conn.hostFinQueued || len(data) == 0 {
		return 0
	}
	room := MaxToGuestBytes - len(conn.toGuest)
	if room <= 0 {
		return 0
	}
	n := len(data)
	if n > room {
		n = room
	}
	conn.toGuest = append(conn.toGuest, data[:n]...)
	if conn.guestRwnd == 0 && !conn.zeroWinProbing && nowMs >= conn.lastTxMs {
		conn.zeroWinProbing = true
		conn.lastZeroWinProbeMs = nowMs
	}
	return n
}

// InjectTcpFin queues a graceful FIN to be emitted after buffered data drains.
func (s *UserNetStack) InjectTcpFin(key TcpKey) {
	conn := s.findTCP(key)
	if conn == nil || conn.hostFinQueued {
		return
	}
	conn.hostFinQueued = true
}

// InjectTcpRst immediately resets and removes the TCP connection.
func (s *UserNetStack) InjectTcpRst(key TcpKey) {
	conn := s.findTCP(key)
	if conn != nil {
		s.emitTCPSegment(key, conn.hostNextSeq, conn.guestNextSeq, 0x14, conn.localRwnd, nil)
		s.removeTCP(key)
	}
}

// UpdateTcpLocalWindow advertises a reopened local receive window to the guest.
func (s *UserNetStack) UpdateTcpLocalWindow(key TcpKey, newWindow uint16) {
	conn := s.findTCP(key)
	if conn == nil {
		return
	}
	prev := conn.localRwnd
	conn.localRwnd = newWindow
	if conn.synAcked && prev < tcpMss && (newWindow >= tcpMss || newWindow == 65535) {
		s.emitTCPSegment(key, conn.hostNextSeq, conn.guestNextSeq, 0x10, newWindow, nil)
	}
}

// TcpInboundSpace returns free bytes in the guest-bound TCP buffer.
func (s *UserNetStack) TcpInboundSpace(key TcpKey) int {
	conn := s.findTCP(key)
	if conn == nil || !conn.synAcked || conn.hostFinQueued || len(conn.toGuest) >= MaxToGuestBytes {
		return 0
	}
	return MaxToGuestBytes - len(conn.toGuest)
}

// TcpHasPendingInbound reports whether data or an unacknowledged FIN remains.
func (s *UserNetStack) TcpHasPendingInbound(key TcpKey) bool {
	conn := s.findTCP(key)
	if conn == nil {
		return false
	}
	return len(conn.toGuest) > 0 || (conn.hostFinQueued && !conn.hostFinAcked)
}

// TickTcp drives MSS segmentation, RTO retransmission, zero-window persist
// probes, and deferred FIN emission.
func (s *UserNetStack) TickTcp(nowMs uint64, rxFrameBudget int) {
	for _, conn := range s.tcpConns {
		if !conn.synAcked || rxFrameBudget <= 0 {
			continue
		}
		if conn.guestRwnd > 0 || len(conn.toGuest) == 0 {
			conn.zeroWinProbing = false
		}
		inFlightNow := conn.hostMaxSeq - conn.hostUna
		if inFlightNow > 0 && nowMs >= conn.lastTxMs && nowMs-conn.lastTxMs >= TcpRtoMs {
			conn.hostNextSeq = conn.hostUna
			if len(conn.toGuest) == 0 && conn.hostFinSent && !conn.hostFinAcked {
				conn.hostFinSent = false
			}
		}
		for rxFrameBudget > 0 {
			inFlight := int(conn.hostNextSeq - conn.hostUna)
			if inFlight < len(conn.toGuest) {
				winRoom := int(conn.guestRwnd) - inFlight
				if winRoom <= 0 {
					if conn.guestRwnd == 0 && inFlight == 0 {
						if !conn.zeroWinProbing {
							conn.zeroWinProbing = true
							conn.lastZeroWinProbeMs = nowMs
						} else if nowMs >= conn.lastZeroWinProbeMs && nowMs-conn.lastZeroWinProbeMs >= TcpZeroWinProbeMs {
							probeByte := conn.toGuest[0:1]
							s.emitTCPSegment(conn.key, conn.hostUna, conn.guestNextSeq, 0x10, conn.localRwnd, probeByte)
							if conn.hostMaxSeq == conn.hostUna {
								conn.hostMaxSeq = conn.hostUna + 1
							}
							conn.lastTxMs = nowMs
							conn.lastZeroWinProbeMs = nowMs
							rxFrameBudget--
						}
					}
					break
				}
				chunk := len(conn.toGuest) - inFlight
				if chunk > tcpMss {
					chunk = tcpMss
				}
				if chunk > winRoom {
					chunk = winRoom
				}
				s.emitTCPSegment(conn.key, conn.hostNextSeq, conn.guestNextSeq, 0x18, conn.localRwnd, conn.toGuest[inFlight:inFlight+chunk])
				conn.hostNextSeq += uint32(chunk)
				if (conn.hostNextSeq - conn.hostUna) > (conn.hostMaxSeq - conn.hostUna) {
					conn.hostMaxSeq = conn.hostNextSeq
				}
				conn.lastTxMs = nowMs
				rxFrameBudget--
			} else if conn.hostFinQueued && !conn.hostFinSent && len(conn.toGuest) == 0 {
				s.emitTCPSegment(conn.key, conn.hostNextSeq, conn.guestNextSeq, 0x11, conn.localRwnd, nil)
				conn.hostNextSeq++
				if (conn.hostNextSeq - conn.hostUna) > (conn.hostMaxSeq - conn.hostUna) {
					conn.hostMaxSeq = conn.hostNextSeq
				}
				conn.hostFinSent = true
				conn.lastTxMs = nowMs
				rxFrameBudget--
				break
			} else {
				break
			}
		}
	}
}
