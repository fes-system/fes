// SPDX-License-Identifier: GPL-3.0-or-later

package network

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type mockPingPort struct {
	mu       sync.Mutex
	localMAC [6]byte
	gwMAC    [6]byte
	peerMAC  [6]byte
	sent     [][]byte
	taps     map[int]func([]byte)
	nextTap  int
}

func newMockPingPort() *mockPingPort {
	return &mockPingPort{
		localMAC: [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01},
		gwMAC:    [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0xfe},
		peerMAC:  [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x02},
		taps:     make(map[int]func([]byte)),
	}
}

func (m *mockPingPort) Err() error { return nil }

func (m *mockPingPort) AddTap(fn func([]byte)) func() {
	m.mu.Lock()
	id := m.nextTap
	m.nextTap++
	m.taps[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.taps, id)
		m.mu.Unlock()
	}
}

func (m *mockPingPort) deliver(frame []byte) {
	m.mu.Lock()
	fns := make([]func([]byte), 0, len(m.taps))
	for _, fn := range m.taps {
		fns = append(fns, fn)
	}
	m.mu.Unlock()
	for _, fn := range fns {
		fn(frame)
	}
}

func (m *mockPingPort) SendRawFrame(frame []byte) error {
	cp := append([]byte(nil), frame...)
	m.mu.Lock()
	m.sent = append(m.sent, cp)
	m.mu.Unlock()

	if len(cp) >= 42 && binary.BigEndian.Uint16(cp[12:14]) == ethTypeARP && binary.BigEndian.Uint16(cp[20:22]) == 1 {
		var reply [42]byte
		copy(reply[0:6], m.localMAC[:])
		targetIP := netip.AddrFrom4([4]byte(cp[38:42]))
		srcMAC := m.gwMAC
		if targetIP == netip.MustParseAddr("192.168.1.2") {
			srcMAC = m.peerMAC
		}
		copy(reply[6:12], srcMAC[:])
		binary.BigEndian.PutUint16(reply[12:14], ethTypeARP)
		binary.BigEndian.PutUint16(reply[14:16], 1)
		binary.BigEndian.PutUint16(reply[16:18], ethTypeIPv4)
		reply[18] = 6
		reply[19] = 4
		binary.BigEndian.PutUint16(reply[20:22], 2)
		copy(reply[22:28], srcMAC[:])
		copy(reply[28:32], cp[38:42])
		copy(reply[32:38], m.localMAC[:])
		copy(reply[38:42], cp[28:32])
		go m.deliver(reply[:])
		return nil
	}
	if len(cp) >= ethHeaderLen+ipv4MinLen+icmpHeaderLen &&
		binary.BigEndian.Uint16(cp[12:14]) == ethTypeIPv4 &&
		cp[ethHeaderLen+9] == ipProtoICMP &&
		cp[ethHeaderLen+ipv4MinLen] == icmpTypeEchoReq {
		bad := append([]byte(nil), cp...)
		copy(bad[0:6], cp[6:12])
		copy(bad[6:12], cp[0:6])
		copy(bad[ethHeaderLen+12:ethHeaderLen+16], cp[ethHeaderLen+16:ethHeaderLen+20])
		copy(bad[ethHeaderLen+16:ethHeaderLen+20], cp[ethHeaderLen+12:ethHeaderLen+16])
		bad[ethHeaderLen+8] = 57
		bad[ethHeaderLen+ipv4MinLen] = icmpTypeEchoReply
		binary.BigEndian.PutUint16(bad[ethHeaderLen+ipv4MinLen+4:ethHeaderLen+ipv4MinLen+6], 0xdead)

		rep := append([]byte(nil), cp...)
		copy(rep[0:6], cp[6:12])
		copy(rep[6:12], cp[0:6])
		copy(rep[ethHeaderLen+12:ethHeaderLen+16], cp[ethHeaderLen+16:ethHeaderLen+20])
		copy(rep[ethHeaderLen+16:ethHeaderLen+20], cp[ethHeaderLen+12:ethHeaderLen+16])
		rep[ethHeaderLen+8] = 57
		rep[ethHeaderLen+ipv4MinLen] = icmpTypeEchoReply
		binary.BigEndian.PutUint16(rep[ethHeaderLen+ipv4MinLen+2:ethHeaderLen+ipv4MinLen+4], 0)
		binary.BigEndian.PutUint16(rep[ethHeaderLen+ipv4MinLen+2:ethHeaderLen+ipv4MinLen+4], internetChecksum(rep[ethHeaderLen+ipv4MinLen:]))
		go func() {
			m.deliver(bad)
			m.deliver(rep)
		}()
	}
	return nil
}

func TestPingOnceOnSubnetOffSubnetAndSelf(t *testing.T) {
	cfg := PingConfig{
		LocalMAC:    "02:00:00:00:00:01",
		LocalPrefix: "192.168.1.10/24",
		Gateway:     "192.168.1.1",
		Timeout:     time.Second,
		Retry:       50 * time.Millisecond,
	}

	p1 := newMockPingPort()
	res, err := PingOnce(context.Background(), p1, cfg, netip.MustParseAddr("192.168.1.2"), 0x1234, 1)
	if err != nil {
		t.Fatalf("on-subnet ping: %v", err)
	}
	if res.TTL != 57 || res.Seq != 1 || res.Bytes != 40 {
		t.Fatalf("unexpected on-subnet result: %+v", res)
	}

	p2 := newMockPingPort()
	res2, err := PingOnce(context.Background(), p2, cfg, netip.MustParseAddr("8.8.8.8"), 0x1234, 2)
	if err != nil {
		t.Fatalf("off-subnet ping: %v", err)
	}
	if res2.Target != netip.MustParseAddr("8.8.8.8") || res2.TTL != 57 {
		t.Fatalf("unexpected off-subnet result: %+v", res2)
	}

	p3 := newMockPingPort()
	res3, err := PingOnce(context.Background(), p3, cfg, netip.MustParseAddr("192.168.1.10"), 1, 1)
	if err != nil {
		t.Fatalf("self ping: %v", err)
	}
	if res3.TTL != 64 || len(p3.sent) != 0 {
		t.Fatalf("expected loopback self-ping without frames, got %+v sent=%d", res3, len(p3.sent))
	}
}

type silentPingPort struct{}

func (silentPingPort) SendRawFrame([]byte) error       { return nil }
func (silentPingPort) AddTap(func([]byte)) func()      { return func() {} }
func (silentPingPort) Err() error                      { return nil }

func TestPingOnceTimeout(t *testing.T) {
	cfg := PingConfig{
		LocalMAC:    "02:00:00:00:00:01",
		LocalPrefix: "192.168.1.10/24",
		Gateway:     "192.168.1.1",
		Timeout:     120 * time.Millisecond,
		Retry:       40 * time.Millisecond,
	}
	if _, err := PingOnce(context.Background(), silentPingPort{}, cfg, netip.MustParseAddr("192.168.1.10"), 1, 1); err != nil {
		t.Fatalf("self ping should not time out: %v", err)
	}
	_, err := PingOnce(context.Background(), silentPingPort{}, cfg, netip.MustParseAddr("192.168.1.99"), 1, 1)
	if err == nil || (!errors.Is(err, ErrPingTimeout) && !errors.Is(err, context.DeadlineExceeded)) {
		t.Fatalf("expected timeout error, got %v", err)
	}
}
