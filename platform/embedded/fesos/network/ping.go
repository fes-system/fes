// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

const (
	ipProtoICMP        = 1
	icmpTypeEchoReply  = 0
	icmpTypeEchoReq    = 8
	icmpHeaderLen      = 8
	defaultPingTimeout = 2 * time.Second
	defaultPingRetry   = 250 * time.Millisecond
)

var (
	// ErrPingInvalidConfig is returned when PingConfig or target address is invalid.
	ErrPingInvalidConfig = errors.New("network: invalid ping configuration")
	// ErrPingTimeout is returned when no matching ICMP echo reply arrives before timeout.
	ErrPingTimeout = errors.New("network: ping timeout")
)

// PingConfig configures an ICMPv4 Echo Request over a RawFramePort.
type PingConfig struct {
	LocalMAC    string
	LocalPrefix string
	Gateway     string
	Timeout     time.Duration
	Retry       time.Duration
	PayloadSize int
}

// PingResult summarizes one received ICMPv4 Echo Reply.
type PingResult struct {
	Target netip.Addr
	Seq    uint16
	Bytes  int
	TTL    uint8
	RTT    time.Duration
}

// PingOnce sends one ICMPv4 Echo Request to target and waits for the matching
// Echo Reply. Self-pings return immediately without sending a wire frame.
func PingOnce(ctx context.Context, port RawFramePort, cfg PingConfig, target netip.Addr, id, seq uint16) (PingResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if port == nil {
		return PingResult{}, fmt.Errorf("%w: nil frame port", ErrPingInvalidConfig)
	}
	if !target.IsValid() || !target.Is4() || target.IsUnspecified() {
		return PingResult{}, fmt.Errorf("%w: target must be a valid IPv4 address", ErrPingInvalidConfig)
	}
	hw, err := net.ParseMAC(cfg.LocalMAC)
	if err != nil || len(hw) != 6 {
		return PingResult{}, fmt.Errorf("%w: invalid LocalMAC %q", ErrPingInvalidConfig, cfg.LocalMAC)
	}
	var localMAC [6]byte
	copy(localMAC[:], hw)

	prefix, err := netip.ParsePrefix(cfg.LocalPrefix)
	if err != nil || !prefix.Addr().Is4() {
		return PingResult{}, fmt.Errorf("%w: invalid LocalPrefix %q", ErrPingInvalidConfig, cfg.LocalPrefix)
	}
	localIP := prefix.Addr().As4()
	targetIP := target.As4()

	payloadSize := cfg.PayloadSize
	if payloadSize <= 0 {
		payloadSize = 32
	}
	if payloadSize > 1400 {
		payloadSize = 1400
	}

	// Handle self-ping without touching the wire.
	if target == prefix.Addr() {
		return PingResult{
			Target: target,
			Seq:    seq,
			Bytes:  icmpHeaderLen + payloadSize,
			TTL:    64,
			RTT:    0,
		}, nil
	}

	nextHop := target
	if !prefix.Contains(target) {
		gw, gwErr := netip.ParseAddr(cfg.Gateway)
		if gwErr != nil || !gw.Is4() || !prefix.Contains(gw) {
			return PingResult{}, fmt.Errorf("%w: off-subnet target %s requires valid gateway", ErrPingInvalidConfig, target)
		}
		nextHop = gw
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultPingTimeout
	}
	retry := cfg.Retry
	if retry <= 0 {
		retry = defaultPingRetry
	}
	pingCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dstMAC, err := resolveARP(pingCtx, port, localMAC, localIP, nextHop.As4(), retry)
	if err != nil {
		return PingResult{}, err
	}

	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = byte('a' + (i % 26))
	}
	frame := buildICMPv4EchoFrame(localMAC, dstMAC, localIP, targetIP, id, seq, payload)

	type icmpOutcome struct {
		ttl   uint8
		bytes int
	}
	replyCh := make(chan icmpOutcome, 1)
	remove := port.AddTap(func(rxFrame []byte) {
		ttl, totalLen, ok := parseICMPv4EchoReply(rxFrame, localMAC, targetIP, localIP, id, seq)
		if !ok {
			return
		}
		select {
		case replyCh <- icmpOutcome{ttl: ttl, bytes: totalLen}:
		default:
		}
	})
	defer remove()

	if err := port.Err(); err != nil {
		return PingResult{}, err
	}
	start := time.Now()
	if err := port.SendRawFrame(frame); err != nil {
		return PingResult{}, err
	}

	select {
	case out := <-replyCh:
		return PingResult{
			Target: target,
			Seq:    seq,
			Bytes:  out.bytes,
			TTL:    out.ttl,
			RTT:    time.Since(start),
		}, nil
	case <-pingCtx.Done():
		if errors.Is(pingCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return PingResult{}, ErrPingTimeout
		}
		return PingResult{}, pingCtx.Err()
	}
}

func buildICMPv4EchoFrame(srcMAC, dstMAC [6]byte, srcIP, dstIP [4]byte, id, seq uint16, payload []byte) []byte {
	icmpLen := icmpHeaderLen + len(payload)
	ipLen := ipv4MinLen + icmpLen
	frame := make([]byte, ethHeaderLen+ipLen)

	copy(frame[0:6], dstMAC[:])
	copy(frame[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(frame[12:14], ethTypeIPv4)

	ip := frame[ethHeaderLen : ethHeaderLen+ipv4MinLen]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
	binary.BigEndian.PutUint16(ip[4:6], seq)
	ip[8] = 64
	ip[9] = ipProtoICMP
	copy(ip[12:16], srcIP[:])
	copy(ip[16:20], dstIP[:])
	binary.BigEndian.PutUint16(ip[10:12], internetChecksum(ip))

	icmp := frame[ethHeaderLen+ipv4MinLen:]
	icmp[0] = icmpTypeEchoReq
	icmp[1] = 0
	binary.BigEndian.PutUint16(icmp[4:6], id)
	binary.BigEndian.PutUint16(icmp[6:8], seq)
	copy(icmp[icmpHeaderLen:], payload)
	binary.BigEndian.PutUint16(icmp[2:4], internetChecksum(icmp))
	return frame
}

func parseICMPv4EchoReply(frame []byte, localMAC [6]byte, expectedSrcIP, expectedDstIP [4]byte, expectedID, expectedSeq uint16) (ttl uint8, icmpBytes int, ok bool) {
	if len(frame) < ethHeaderLen+ipv4MinLen+icmpHeaderLen {
		return 0, 0, false
	}
	if !bytes.Equal(frame[0:6], localMAC[:]) && !bytes.Equal(frame[0:6], broadcastMAC[:]) {
		return 0, 0, false
	}
	if binary.BigEndian.Uint16(frame[12:14]) != ethTypeIPv4 {
		return 0, 0, false
	}
	ip := frame[ethHeaderLen:]
	if ip[0]>>4 != 4 {
		return 0, 0, false
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < ipv4MinLen || len(ip) < ihl+icmpHeaderLen {
		return 0, 0, false
	}
	ipLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if ipLen < ihl+icmpHeaderLen || ipLen > len(ip) {
		return 0, 0, false
	}
	if ip[9] != ipProtoICMP {
		return 0, 0, false
	}
	if !bytes.Equal(ip[12:16], expectedSrcIP[:]) || !bytes.Equal(ip[16:20], expectedDstIP[:]) {
		return 0, 0, false
	}
	icmp := ip[ihl:ipLen]
	if icmp[0] != icmpTypeEchoReply || icmp[1] != 0 {
		return 0, 0, false
	}
	if binary.BigEndian.Uint16(icmp[4:6]) != expectedID || binary.BigEndian.Uint16(icmp[6:8]) != expectedSeq {
		return 0, 0, false
	}
	return ip[8], len(icmp), true
}
