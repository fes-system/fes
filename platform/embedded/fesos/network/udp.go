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
	udpMaxPayloadLen    = 2048 // supports full 1518-byte Ethernet frames via IPv4 fragmentation
	ipv4MaxFragDataLen  = 1480 // 1500 MTU - 20 IPv4 header (multiple of 8)
	ipFragMaxEntries    = 16
	ipFragTTL           = 2 * time.Second
	udpRXQueueDepth     = 64
	udpEphemeralStart   = 49152
	udpEphemeralCount   = 16384
	arpCacheMaxEntries  = 64
	arpCacheTTL         = 60 * time.Second
	udpARPLookupTimeout = 500 * time.Millisecond
	udpARPRetryInterval = 100 * time.Millisecond
)

type ipFragKey struct {
	src [4]byte
	dst [4]byte
	id  uint16
}

type ipFragRange struct {
	start int
	end   int
}

type ipFragEntry struct {
	buf       []byte
	totalLen  int
	hasTotal  bool
	ranges    []ipFragRange
	expiresAt time.Time
}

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
	fragMu    sync.Mutex
	fragBufs  map[ipFragKey]*ipFragEntry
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
		pkt, ok := conn.parseInboundUDPv4Frame(frame, l.mac, localIP, port)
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

func isSubnetBroadcast(pfx netip.Prefix, target netip.Addr) bool {
	if !pfx.IsValid() || !pfx.Addr().Is4() || !target.Is4() || pfx.Bits() <= 0 || pfx.Bits() >= 31 {
		return false
	}
	mask := uint32(0xffffffff) << uint(32-pfx.Bits())
	ip := pfx.Masked().Addr().As4()
	ipVal := uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
	bcastVal := ipVal | ^mask
	tgt := target.As4()
	tgtVal := uint32(tgt[0])<<24 | uint32(tgt[1])<<16 | uint32(tgt[2])<<8 | uint32(tgt[3])
	return tgtVal == bcastVal
}

func (l *Link) resolveNextHopMAC(ctx context.Context, target netip.Addr) ([6]byte, error) {
	if target == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || isSubnetBroadcast(l.prefix, target) {
		return [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, nil
	}
	if target.IsMulticast() {
		b := target.As4()
		return [6]byte{0x01, 0x00, 0x5e, b[1] & 0x7f, b[2], b[3]}, nil
	}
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
	frames := buildUDPv4Frames(c.link.mac, dstMAC, c.link.prefix.Addr().As4(), dst.Addr().As4(), c.localPort, dst.Port(), ipID, payload)
	// RFC 6762 §11: mDNS packets sent to 224.0.0.251:5353 must use IPv4 TTL 255.
	if dst.Addr() == netip.AddrFrom4([4]byte{224, 0, 0, 251}) && dst.Port() == 5353 {
		for _, frame := range frames {
			setIPv4TTL(frame, 255)
		}
	}
	for _, frame := range frames {
		if err := c.link.SendRawFrame(frame); err != nil {
			return err
		}
	}
	return nil
}

func setIPv4TTL(frame []byte, ttl uint8) {
	if len(frame) < ethHeaderLen+ipv4MinLen {
		return
	}
	ip := frame[ethHeaderLen : ethHeaderLen+ipv4MinLen]
	ip[8] = ttl
	ip[10] = 0
	ip[11] = 0
	binary.BigEndian.PutUint16(ip[10:12], internetChecksum(ip))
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

func buildUDPv4Frames(srcMAC, dstMAC [6]byte, srcIP, dstIP [4]byte, srcPort, dstPort, ipID uint16, payload []byte) [][]byte {
	udpLen := udpHeaderLen + len(payload)
	if udpLen <= ipv4MaxFragDataLen {
		return [][]byte{buildUDPv4Frame(srcMAC, dstMAC, srcIP, dstIP, srcPort, dstPort, ipID, payload)}
	}
	l4 := make([]byte, udpLen)
	binary.BigEndian.PutUint16(l4[0:2], srcPort)
	binary.BigEndian.PutUint16(l4[2:4], dstPort)
	binary.BigEndian.PutUint16(l4[4:6], uint16(udpLen))
	copy(l4[udpHeaderLen:], payload)
	csum := udpChecksum(srcIP[:], dstIP[:], l4)
	if csum == 0 {
		csum = 0xffff
	}
	binary.BigEndian.PutUint16(l4[6:8], csum)

	var frames [][]byte
	for off := 0; off < len(l4); off += ipv4MaxFragDataLen {
		end := off + ipv4MaxFragDataLen
		more := uint16(0)
		if end < len(l4) {
			more = 0x2000 // MF
		} else {
			end = len(l4)
		}
		chunk := l4[off:end]
		ipLen := ipv4MinLen + len(chunk)
		frame := make([]byte, ethHeaderLen+ipLen)
		copy(frame[0:6], dstMAC[:])
		copy(frame[6:12], srcMAC[:])
		binary.BigEndian.PutUint16(frame[12:14], ethTypeIPv4)
		ip := frame[ethHeaderLen : ethHeaderLen+ipv4MinLen]
		ip[0] = 0x45
		binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
		binary.BigEndian.PutUint16(ip[4:6], ipID)
		binary.BigEndian.PutUint16(ip[6:8], more|uint16(off/8))
		ip[8] = 64
		ip[9] = ipProtoUDP
		copy(ip[12:16], srcIP[:])
		copy(ip[16:20], dstIP[:])
		binary.BigEndian.PutUint16(ip[10:12], internetChecksum(ip))
		copy(frame[ethHeaderLen+ipv4MinLen:], chunk)
		frames = append(frames, frame)
	}
	return frames
}

func (c *UDPConn) reassembleIPv4UDP(srcIP, dstIP [4]byte, ipID uint16, fragField uint16, frag []byte) (udp []byte, ok bool) {
	mf := fragField&0x2000 != 0
	offset := int(fragField&0x1fff) * 8
	end := offset + len(frag)
	if end > udpHeaderLen+udpMaxPayloadLen || (mf && len(frag)%8 != 0) {
		return nil, false
	}
	now := time.Now()
	key := ipFragKey{src: srcIP, dst: dstIP, id: ipID}

	c.fragMu.Lock()
	defer c.fragMu.Unlock()
	if c.fragBufs == nil {
		c.fragBufs = make(map[ipFragKey]*ipFragEntry)
	}
	for k, e := range c.fragBufs {
		if now.After(e.expiresAt) {
			delete(c.fragBufs, k)
		}
	}
	entry := c.fragBufs[key]
	if entry == nil {
		if len(c.fragBufs) >= ipFragMaxEntries {
			var oldestKey ipFragKey
			var oldestExp time.Time
			for k, e := range c.fragBufs {
				if oldestExp.IsZero() || e.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = e.expiresAt
				}
			}
			delete(c.fragBufs, oldestKey)
		}
		entry = &ipFragEntry{expiresAt: now.Add(ipFragTTL)}
		c.fragBufs[key] = entry
	}
	if end > len(entry.buf) {
		grown := make([]byte, end)
		copy(grown, entry.buf)
		entry.buf = grown
	}
	copy(entry.buf[offset:end], frag)
	entry.ranges = insertFragRange(entry.ranges, ipFragRange{start: offset, end: end})
	if !mf {
		entry.totalLen = end
		entry.hasTotal = true
	}
	if entry.hasTotal && len(entry.ranges) == 1 && entry.ranges[0].start == 0 && entry.ranges[0].end >= entry.totalLen {
		out := append([]byte(nil), entry.buf[:entry.totalLen]...)
		delete(c.fragBufs, key)
		return out, true
	}
	return nil, false
}

func insertFragRange(ranges []ipFragRange, r ipFragRange) []ipFragRange {
	if r.end <= r.start {
		return ranges
	}
	merged := make([]ipFragRange, 0, len(ranges)+1)
	inserted := false
	for _, cur := range ranges {
		if cur.end < r.start {
			merged = append(merged, cur)
		} else if r.end < cur.start {
			if !inserted {
				merged = append(merged, r)
				inserted = true
			}
			merged = append(merged, cur)
		} else {
			if cur.start < r.start {
				r.start = cur.start
			}
			if cur.end > r.end {
				r.end = cur.end
			}
		}
	}
	if !inserted {
		merged = append(merged, r)
	}
	return merged
}

func (c *UDPConn) parseInboundUDPv4Frame(frame []byte, localMAC [6]byte, localIP [4]byte, localPort uint16) (UDPPacket, bool) {
	if len(frame) < ethHeaderLen+ipv4MinLen {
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
	if totalLen < ihl || totalLen > len(ip) {
		return UDPPacket{}, false
	}
	if ip[9] != ipProtoUDP || !bytes.Equal(ip[16:20], localIP[:]) {
		return UDPPacket{}, false
	}
	if internetChecksum(ip[:ihl]) != 0 {
		return UDPPacket{}, false
	}
	var srcIP [4]byte
	copy(srcIP[:], ip[12:16])
	fragField := binary.BigEndian.Uint16(ip[6:8])
	udp := ip[ihl:totalLen]
	if fragField&0x3fff != 0 {
		var ok bool
		udp, ok = c.reassembleIPv4UDP(srcIP, localIP, binary.BigEndian.Uint16(ip[4:6]), fragField, udp)
		if !ok {
			return UDPPacket{}, false
		}
	}
	if len(udp) < udpHeaderLen {
		return UDPPacket{}, false
	}
	srcPort := binary.BigEndian.Uint16(udp[0:2])
	dstPort := binary.BigEndian.Uint16(udp[2:4])
	udpLen := int(binary.BigEndian.Uint16(udp[4:6]))
	if dstPort != localPort || udpLen < udpHeaderLen || udpLen > len(udp) {
		return UDPPacket{}, false
	}
	udp = udp[:udpLen]
	if binary.BigEndian.Uint16(udp[6:8]) != 0 && udpChecksum(srcIP[:], localIP[:], udp) != 0 {
		return UDPPacket{}, false
	}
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
