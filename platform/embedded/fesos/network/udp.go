// SPDX-License-Identifier: GPL-3.0-or-later
package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

const (
	udpMaxPayloadLen    = 1472 // 1500 MTU - 20 IPv4 - 8 UDP
	udpRXQueueDepth     = 64
	udpEphemeralStart   = 49152
	udpEphemeralCount   = 16384
	arpCacheMaxEntries  = 64
	arpCacheTTL         = 60 * time.Second
	udpARPLookupTimeout = 500 * time.Millisecond
	udpARPRetryInterval = 100 * time.Millisecond
)

var (
	// ErrUDPPortInUse is returned when OpenUDP requests an already bound local port.
	ErrUDPPortInUse = errors.New("network: UDP port already in use")
	// ErrUDPInvalidConfig is returned for invalid UDP endpoints or payloads.
	ErrUDPInvalidConfig = errors.New("network: invalid UDP configuration")
	// ErrUDPClosed is returned when using a closed UDPConn.
	ErrUDPClosed = errors.New("network: UDP socket closed")
)

type arpCacheEntry struct {
	mac       [6]byte
	expiresAt time.Time
}

// UDPPacket represents one received IPv4 UDP datagram.
type UDPPacket struct {
	From    netip.AddrPort
	Payload []byte
}

// UDPConn is a lightweight raw-frame IPv4 UDP socket layered over *Link.
// It shares the link's pause gate and ARP cache and never blocks Link.Start's
// receive goroutine.
type UDPConn struct {
	link      *Link
	localPort uint16
	rxCh      chan UDPPacket
	removeTap func()
	ipID      atomic.Uint32
	closed    atomic.Bool
	closeOnce sync.Once
	closeCh   chan struct{}
}

// OpenUDP binds localPort (or picks an unused ephemeral port in 49152..65535
// when localPort == 0) for IPv4 UDP datagrams over l. It intentionally allows
// binding while l is paused so services configured during FPGA quiesce can
// begin serving as soon as the link resumes.
func (l *Link) OpenUDP(localPort uint16) (*UDPConn, error) {
	if l == nil || l.state == nil || l.device == nil {
		return nil, ErrControl
	}
	if !l.prefix.IsValid() || !l.prefix.Addr().Is4() {
		return nil, fmt.Errorf("%w: link missing IPv4 prefix", ErrUDPInvalidConfig)
	}
	if err := l.Err(); err != nil {
		return nil, err
	}

	port, err := l.claimUDPPort(localPort)
	if err != nil {
		return nil, err
	}

	conn := &UDPConn{
		link:      l,
		localPort: port,
		rxCh:      make(chan UDPPacket, udpRXQueueDepth),
		closeCh:   make(chan struct{}),
	}
	localIP := l.prefix.Addr().As4()
	conn.removeTap = l.AddTap(func(frame []byte) {
		if mac, ip, ok := parseARPOpReplyAny(frame, l.mac); ok {
			l.storeARP(ip, mac)
			return
		}
		pkt, ok := parseInboundUDPv4(frame, l.mac, localIP, port)
		if !ok {
			return
		}
		select {
		case conn.rxCh <- pkt:
		default:
			// Drop on backpressure; never block Link.Start RX goroutine.
		}
	})
	return conn, nil
}

func (l *Link) claimUDPPort(requested uint16) (uint16, error) {
	l.state.udpMu.Lock()
	defer l.state.udpMu.Unlock()
	if l.state.udpPorts == nil {
		l.state.udpPorts = make(map[uint16]bool)
	}
	if requested != 0 {
		if l.state.udpPorts[requested] {
			return 0, fmt.Errorf("%w: %d", ErrUDPPortInUse, requested)
		}
		l.state.udpPorts[requested] = true
		return requested, nil
	}
	start := int(randomUint16() % udpEphemeralCount)
	for i := 0; i < udpEphemeralCount; i++ {
		p := uint16(udpEphemeralStart + (start+i)%udpEphemeralCount)
		if !l.state.udpPorts[p] {
			l.state.udpPorts[p] = true
			return p, nil
		}
	}
	return 0, ErrUDPPortInUse
}

func (l *Link) releaseUDPPort(port uint16) {
	l.state.udpMu.Lock()
	delete(l.state.udpPorts, port)
	l.state.udpMu.Unlock()
}

func (l *Link) lookupARP(ip [4]byte) ([6]byte, bool) {
	now := time.Now()
	l.state.arpMu.Lock()
	defer l.state.arpMu.Unlock()
	entry, ok := l.state.arpCache[ip]
	if !ok {
		return [6]byte{}, false
	}
	if now.After(entry.expiresAt) {
		delete(l.state.arpCache, ip)
		return [6]byte{}, false
	}
	return entry.mac, true
}

func (l *Link) storeARP(ip [4]byte, mac [6]byte) {
	if mac == ([6]byte{}) || mac[0]&1 != 0 {
		return
	}
	now := time.Now()
	l.state.arpMu.Lock()
	defer l.state.arpMu.Unlock()
	if l.state.arpCache == nil {
		l.state.arpCache = make(map[[4]byte]arpCacheEntry)
	}
	if _, exists := l.state.arpCache[ip]; !exists && len(l.state.arpCache) >= arpCacheMaxEntries {
		var oldestIP [4]byte
		var oldestExp time.Time
		evicted := false
		for k, v := range l.state.arpCache {
			if now.After(v.expiresAt) {
				delete(l.state.arpCache, k)
				evicted = true
				break
			}
			if oldestExp.IsZero() || v.expiresAt.Before(oldestExp) {
				oldestIP = k
				oldestExp = v.expiresAt
			}
		}
		if !evicted && !oldestExp.IsZero() {
			delete(l.state.arpCache, oldestIP)
		}
	}
	l.state.arpCache[ip] = arpCacheEntry{mac: mac, expiresAt: now.Add(arpCacheTTL)}
}

func (l *Link) resolveNextHopMAC(ctx context.Context, target netip.Addr) ([6]byte, error) {
	nextHop := target
	if !l.prefix.Contains(target) {
		if !l.gw.IsValid() || !l.gw.Is4() {
			return [6]byte{}, fmt.Errorf("%w: off-subnet target %s requires gateway", ErrUDPInvalidConfig, target)
		}
		nextHop = l.gw
	}
	ip := nextHop.As4()
	if mac, ok := l.lookupARP(ip); ok {
		return mac, nil
	}
	if l.state.paused.Load() {
		return [6]byte{}, ErrPaused
	}
	arpCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		arpCtx, cancel = context.WithTimeout(ctx, udpARPLookupTimeout)
		defer cancel()
	}
	mac, err := resolveARP(arpCtx, l, l.mac, l.prefix.Addr().As4(), ip, udpARPRetryInterval)
	if err != nil {
		return [6]byte{}, err
	}
	l.storeARP(ip, mac)
	return mac, nil
}

// LocalPort returns the bound UDP port.
func (c *UDPConn) LocalPort() uint16 {
	if c == nil {
		return 0
	}
	return c.localPort
}

// TryReadFrom returns one queued datagram without blocking, if available.
func (c *UDPConn) TryReadFrom() (UDPPacket, bool) {
	if c == nil || c.closed.Load() {
		return UDPPacket{}, false
	}
	select {
	case pkt := <-c.rxCh:
		return pkt, true
	default:
		return UDPPacket{}, false
	}
}

// ReadFrom blocks until a datagram arrives, ctx is cancelled, or the socket is closed.
func (c *UDPConn) ReadFrom(ctx context.Context) (UDPPacket, error) {
	if c == nil || c.closed.Load() {
		return UDPPacket{}, ErrUDPClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case pkt := <-c.rxCh:
		return pkt, nil
	case <-c.closeCh:
		return UDPPacket{}, ErrUDPClosed
	case <-ctx.Done():
		return UDPPacket{}, ctx.Err()
	}
}

// SendTo sends one IPv4 UDP datagram to dst. When the link is paused it returns
// ErrPaused without disturbing link error state.
func (c *UDPConn) SendTo(ctx context.Context, dst netip.AddrPort, payload []byte) error {
	if c == nil || c.closed.Load() {
		return ErrUDPClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !dst.IsValid() || !dst.Addr().Is4() || dst.Port() == 0 {
		return fmt.Errorf("%w: invalid destination %q", ErrUDPInvalidConfig, dst)
	}
	if len(payload) > udpMaxPayloadLen {
		return fmt.Errorf("%w: payload length %d exceeds %d", ErrUDPInvalidConfig, len(payload), udpMaxPayloadLen)
	}
	if err := c.link.Err(); err != nil {
		return err
	}
	if c.link.state.paused.Load() {
		return ErrPaused
	}
	dstMAC, err := c.link.resolveNextHopMAC(ctx, dst.Addr())
	if err != nil {
		return err
	}
	ipID := uint16(c.ipID.Add(1))
	frame := buildUDPv4Frame(c.link.mac, dstMAC, c.link.prefix.Addr().As4(), dst.Addr().As4(), c.localPort, dst.Port(), ipID, payload)
	return c.link.SendRawFrame(frame)
}

// Close detaches the receive tap and releases the bound UDP port. It is idempotent.
func (c *UDPConn) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		close(c.closeCh)
		if c.removeTap != nil {
			c.removeTap()
		}
		if c.link != nil {
			c.link.releaseUDPPort(c.localPort)
		}
	})
	return nil
}

// ExchangeICMP sends an ICMPv4 Echo Request carrying payload to target and waits
// for the matching Echo Reply, returning its echoed payload.
func (l *Link) ExchangeICMP(ctx context.Context, target netip.Addr, id, seq uint16, payload []byte) ([]byte, bool, error) {
	if l == nil || l.state == nil || l.device == nil {
		return nil, false, ErrControl
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !target.IsValid() || !target.Is4() || target.IsUnspecified() {
		return nil, false, fmt.Errorf("%w: target must be a valid IPv4 address", ErrPingInvalidConfig)
	}
	if len(payload) > 1400 {
		payload = payload[:1400]
	}
	if target == l.prefix.Addr() {
		return append([]byte(nil), payload...), true, nil
	}
	if err := l.Err(); err != nil {
		return nil, false, err
	}
	if l.state.paused.Load() {
		return nil, false, ErrPaused
	}
	dstMAC, err := l.resolveNextHopMAC(ctx, target)
	if err != nil {
		return nil, false, err
	}
	localIP := l.prefix.Addr().As4()
	targetIP := target.As4()
	frame := buildICMPv4EchoFrame(l.mac, dstMAC, localIP, targetIP, id, seq, payload)

	replyCh := make(chan []byte, 1)
	remove := l.AddTap(func(rxFrame []byte) {
		body, ok := parseICMPv4EchoReplyPayload(rxFrame, l.mac, targetIP, localIP, id, seq)
		if !ok {
			return
		}
		select {
		case replyCh <- body:
		default:
		}
	})
	defer remove()

	if err := l.SendRawFrame(frame); err != nil {
		return nil, false, err
	}
	select {
	case body := <-replyCh:
		return body, true, nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, false, nil
		}
		return nil, false, ctx.Err()
	}
}

func parseARPOpReplyAny(frame []byte, localMAC [6]byte) ([6]byte, [4]byte, bool) {
	if len(frame) < ethHeaderLen+arpHeaderLen {
		return [6]byte{}, [4]byte{}, false
	}
	if binary.BigEndian.Uint16(frame[12:14]) != ethTypeARP {
		return [6]byte{}, [4]byte{}, false
	}
	if !bytes.Equal(frame[0:6], localMAC[:]) && !bytes.Equal(frame[0:6], broadcastMAC[:]) {
		return [6]byte{}, [4]byte{}, false
	}
	arp := frame[ethHeaderLen : ethHeaderLen+arpHeaderLen]
	if binary.BigEndian.Uint16(arp[0:2]) != 1 || binary.BigEndian.Uint16(arp[2:4]) != ethTypeIPv4 ||
		arp[4] != 6 || arp[5] != 4 || binary.BigEndian.Uint16(arp[6:8]) != arpOpReply {
		return [6]byte{}, [4]byte{}, false
	}
	var mac [6]byte
	copy(mac[:], arp[8:14])
	if mac == ([6]byte{}) || mac[0]&1 != 0 {
		return [6]byte{}, [4]byte{}, false
	}
	var ip [4]byte
	copy(ip[:], arp[14:18])
	return mac, ip, true
}

func parseInboundUDPv4(frame []byte, localMAC [6]byte, localIP [4]byte, localPort uint16) (UDPPacket, bool) {
	if len(frame) < ethHeaderLen+ipv4MinLen+udpHeaderLen {
		return UDPPacket{}, false
	}
	if !bytes.Equal(frame[0:6], localMAC[:]) && !bytes.Equal(frame[0:6], broadcastMAC[:]) {
		return UDPPacket{}, false
	}
	if binary.BigEndian.Uint16(frame[12:14]) != ethTypeIPv4 {
		return UDPPacket{}, false
	}
	ip := frame[ethHeaderLen:]
	if ip[0]>>4 != 4 {
		return UDPPacket{}, false
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < ipv4MinLen || ihl > len(ip) {
		return UDPPacket{}, false
	}
	totalLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if totalLen < ihl+udpHeaderLen || totalLen > len(ip) {
		return UDPPacket{}, false
	}
	if binary.BigEndian.Uint16(ip[6:8])&0x3fff != 0 || ip[9] != ipProtoUDP {
		return UDPPacket{}, false
	}
	if !bytes.Equal(ip[16:20], localIP[:]) {
		return UDPPacket{}, false
	}
	if internetChecksum(ip[:ihl]) != 0 {
		return UDPPacket{}, false
	}
	udp := ip[ihl:totalLen]
	srcPort := binary.BigEndian.Uint16(udp[0:2])
	dstPort := binary.BigEndian.Uint16(udp[2:4])
	udpLen := int(binary.BigEndian.Uint16(udp[4:6]))
	if dstPort != localPort || udpLen < udpHeaderLen || udpLen > len(udp) {
		return UDPPacket{}, false
	}
	udp = udp[:udpLen]
	if binary.BigEndian.Uint16(udp[6:8]) != 0 && udpChecksum(ip[12:16], ip[16:20], udp) != 0 {
		return UDPPacket{}, false
	}
	var srcIP [4]byte
	copy(srcIP[:], ip[12:16])
	payload := append([]byte(nil), udp[udpHeaderLen:]...)
	return UDPPacket{
		From:    netip.AddrPortFrom(netip.AddrFrom4(srcIP), srcPort),
		Payload: payload,
	}, true
}

func parseICMPv4EchoReplyPayload(frame []byte, localMAC [6]byte, expectedSrcIP, expectedDstIP [4]byte, expectedID, expectedSeq uint16) ([]byte, bool) {
	if len(frame) < ethHeaderLen+ipv4MinLen+icmpHeaderLen {
		return nil, false
	}
	if !bytes.Equal(frame[0:6], localMAC[:]) && !bytes.Equal(frame[0:6], broadcastMAC[:]) {
		return nil, false
	}
	if binary.BigEndian.Uint16(frame[12:14]) != ethTypeIPv4 {
		return nil, false
	}
	ip := frame[ethHeaderLen:]
	if ip[0]>>4 != 4 {
		return nil, false
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < ipv4MinLen || len(ip) < ihl+icmpHeaderLen {
		return nil, false
	}
	ipLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if ipLen < ihl+icmpHeaderLen || ipLen > len(ip) {
		return nil, false
	}
	if ip[9] != ipProtoICMP {
		return nil, false
	}
	if !bytes.Equal(ip[12:16], expectedSrcIP[:]) || !bytes.Equal(ip[16:20], expectedDstIP[:]) {
		return nil, false
	}
	icmp := ip[ihl:ipLen]
	if icmp[0] != icmpTypeEchoReply || icmp[1] != 0 {
		return nil, false
	}
	if binary.BigEndian.Uint16(icmp[4:6]) != expectedID || binary.BigEndian.Uint16(icmp[6:8]) != expectedSeq {
		return nil, false
	}
	return append([]byte(nil), icmp[icmpHeaderLen:]...), true
}
