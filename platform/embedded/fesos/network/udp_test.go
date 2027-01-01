// SPDX-License-Identifier: GPL-3.0-or-later
package network

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeUDPDevice struct {
	mu      sync.Mutex
	mac     string
	txCh    chan []byte
	rxCh    chan []byte
	autoARP map[[4]byte][6]byte
	onTX    func([]byte)
}

func newFakeUDPDevice(mac string) *fakeUDPDevice {
	return &fakeUDPDevice{
		mac:     mac,
		txCh:    make(chan []byte, 64),
		rxCh:    make(chan []byte, 64),
		autoARP: make(map[[4]byte][6]byte),
	}
}

func (d *fakeUDPDevice) MAC() string       { return d.mac }
func (d *fakeUDPDevice) Err() error        { return nil }
func (d *fakeUDPDevice) Statistics() Stats { return Stats{} }
func (d *fakeUDPDevice) Transmit(frame []byte) error {
	cp := append([]byte(nil), frame...)
	d.mu.Lock()
	arp := d.autoARP
	onTX := d.onTX
	d.mu.Unlock()

	if len(cp) >= ethHeaderLen+arpHeaderLen && binary.BigEndian.Uint16(cp[12:14]) == ethTypeARP {
		if binary.BigEndian.Uint16(cp[20:22]) == arpOpRequest {
			var tpa [4]byte
			copy(tpa[:], cp[38:42])
			if mac, ok := arp[tpa]; ok {
				reply := make([]byte, 60)
				copy(reply[0:6], cp[6:12])
				copy(reply[6:12], mac[:])
				binary.BigEndian.PutUint16(reply[12:14], ethTypeARP)
				binary.BigEndian.PutUint16(reply[14:16], 1)
				binary.BigEndian.PutUint16(reply[16:18], ethTypeIPv4)
				reply[18] = 6
				reply[19] = 4
				binary.BigEndian.PutUint16(reply[20:22], arpOpReply)
				copy(reply[22:28], mac[:])
				copy(reply[28:32], tpa[:])
				copy(reply[32:38], cp[22:28])
				copy(reply[38:42], cp[28:32])
				select {
				case d.rxCh <- reply:
				default:
				}
			}
		}
	}
	if onTX != nil {
		onTX(cp)
	}
	select {
	case d.txCh <- cp:
	default:
	}
	return nil
}

func (d *fakeUDPDevice) Receive(buf []byte) (int, error) {
	select {
	case frame := <-d.rxCh:
		return copy(buf, frame), nil
	default:
		return 0, nil
	}
}

func TestLinkOpenUDPPausedAndRoundTrip(t *testing.T) {
	const (
		localMAC  = "02:fe:53:00:01:02"
		localCIDR = "10.10.0.15/24"
		gwIP      = "10.10.0.1"
	)
	dev := newFakeUDPDevice(localMAC)
	peerMAC := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	gwMAC := [6]byte{0x02, 0xaa, 0xbb, 0xcc, 0xdd, 0xee}
	dev.autoARP[[4]byte{10, 10, 0, 20}] = peerMAC
	dev.autoARP[[4]byte{10, 10, 0, 1}] = gwMAC

	link, err := NewLink(nil, dev, localCIDR, localMAC, gwIP)
	if err != nil {
		t.Fatalf("NewLink: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = link.Start(ctx) }()

	// OpenUDP MUST succeed while link is paused.
	link.state.paused.Store(true)
	c1, err := link.OpenUDP(5555)
	if err != nil {
		t.Fatalf("OpenUDP while paused failed: %v", err)
	}
	defer c1.Close()
	if c1.LocalPort() != 5555 {
		t.Fatalf("LocalPort = %d, want 5555", c1.LocalPort())
	}
	// Duplicate port must fail with ErrUDPPortInUse.
	if _, err := link.OpenUDP(5555); !errors.Is(err, ErrUDPPortInUse) {
		t.Fatalf("duplicate OpenUDP err = %v, want ErrUDPPortInUse", err)
	}
	// Ephemeral port allocation.
	cEph, err := link.OpenUDP(0)
	if err != nil {
		t.Fatalf("OpenUDP(0): %v", err)
	}
	defer cEph.Close()
	if cEph.LocalPort() < udpEphemeralStart {
		t.Fatalf("ephemeral port %d below %d", cEph.LocalPort(), udpEphemeralStart)
	}
	// SendTo while paused returns ErrPaused immediately.
	if err := c1.SendTo(ctx, netip.MustParseAddrPort("10.10.0.20:9999"), []byte("hi")); !errors.Is(err, ErrPaused) {
		t.Fatalf("SendTo while paused err = %v, want ErrPaused", err)
	}

	// Resume link and send on-subnet + off-subnet (via gateway).
	link.state.paused.Store(false)
	var mu sync.Mutex
	var gotFrames [][]byte
	dev.mu.Lock()
	dev.onTX = func(f []byte) {
		if len(f) >= 14 && binary.BigEndian.Uint16(f[12:14]) == ethTypeIPv4 {
			mu.Lock()
			gotFrames = append(gotFrames, f)
			mu.Unlock()
		}
	}
	dev.mu.Unlock()

	if err := c1.SendTo(ctx, netip.MustParseAddrPort("10.10.0.20:9999"), []byte("hello")); err != nil {
		t.Fatalf("SendTo on-subnet: %v", err)
	}
	// Second send to same peer should hit ARP cache (no extra ARP).
	if err := c1.SendTo(ctx, netip.MustParseAddrPort("8.8.8.8:53"), []byte("dnsq")); err != nil {
		t.Fatalf("SendTo off-subnet: %v", err)
	}

	mu.Lock()
	if len(gotFrames) != 2 {
		t.Fatalf("got %d IPv4 frames, want 2", len(gotFrames))
	}
	if !bytes.Equal(gotFrames[0][0:6], peerMAC[:]) || !bytes.Equal(gotFrames[1][0:6], gwMAC[:]) {
		t.Fatalf("unexpected dst MACs: %x / %x", gotFrames[0][0:6], gotFrames[1][0:6])
	}
	mu.Unlock()

	// Inject inbound UDP frame to port 5555 and verify delivery.
	var localMACArr [6]byte
	copy(localMACArr[:], link.mac[:])
	inbound := buildUDPv4Frame(peerMAC, localMACArr, [4]byte{10, 10, 0, 20}, [4]byte{10, 10, 0, 15}, 9999, 5555, 42, []byte("world"))
	dev.rxCh <- inbound

	rctx, rcancel := context.WithTimeout(ctx, time.Second)
	defer rcancel()
	pkt, err := c1.ReadFrom(rctx)
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if pkt.From != netip.MustParseAddrPort("10.10.0.20:9999") || string(pkt.Payload) != "world" {
		t.Fatalf("unexpected packet: from=%s payload=%q", pkt.From, pkt.Payload)
	}

	// Verify port is released after Close.
	_ = c1.Close()
	c1b, err := link.OpenUDP(5555)
	if err != nil {
		t.Fatalf("rebind after Close failed: %v", err)
	}
	_ = c1b.Close()
}

func TestLinkExchangeICMPPayload(t *testing.T) {
	const (
		localMAC  = "02:fe:53:00:01:03"
		localCIDR = "10.10.0.15/24"
		gwIP      = "10.10.0.1"
	)
	dev := newFakeUDPDevice(localMAC)
	gwMAC := [6]byte{0x02, 0xaa, 0xbb, 0xcc, 0xdd, 0x01}
	dev.autoARP[[4]byte{10, 10, 0, 1}] = gwMAC

	link, err := NewLink(nil, dev, localCIDR, localMAC, gwIP)
	if err != nil {
		t.Fatalf("NewLink: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = link.Start(ctx) }()

	// Echo back any ICMP Echo Request with the exact payload.
	dev.mu.Lock()
	dev.onTX = func(f []byte) {
		if len(f) >= 42 && binary.BigEndian.Uint16(f[12:14]) == ethTypeIPv4 && f[23] == ipProtoICMP && f[34] == icmpTypeEchoReq {
			reply := append([]byte(nil), f...)
			copy(reply[0:6], f[6:12])
			copy(reply[6:12], f[0:6])
			copy(reply[26:30], f[30:34])
			copy(reply[30:34], f[26:30])
			reply[34] = icmpTypeEchoReply
			reply[36], reply[37] = 0, 0
			binary.BigEndian.PutUint16(reply[36:38], internetChecksum(reply[34:]))
			reply[24], reply[25] = 0, 0
			binary.BigEndian.PutUint16(reply[24:26], internetChecksum(reply[14:34]))
			dev.rxCh <- reply
		}
	}
	dev.mu.Unlock()

	pctx, pcancel := context.WithTimeout(ctx, time.Second)
	defer pcancel()
	want := []byte("pc386-icmp-echo!")
	got, ok, err := link.ExchangeICMP(pctx, netip.MustParseAddr("1.1.1.1"), 0x1234, 7, want)
	if err != nil || !ok || !bytes.Equal(got, want) {
		t.Fatalf("ExchangeICMP = (%q, %v, %v), want (%q, true, nil)", got, ok, err, want)
	}
}

func TestInterfaceUDPAndICMPCoverage(t *testing.T) {
	const (
		localMAC  = "02:fe:53:00:01:04"
		localCIDR = "10.10.0.15/24"
		gwIP      = "10.10.0.1"
	)
	dev := newFakeUDPDevice(localMAC)
	gwMAC := [6]byte{0x02, 0xaa, 0xbb, 0xcc, 0xdd, 0x02}
	dev.autoARP[[4]byte{10, 10, 0, 1}] = gwMAC
	dev.mu.Lock()
	dev.onTX = func(f []byte) {
		if len(f) >= 42 && binary.BigEndian.Uint16(f[12:14]) == ethTypeIPv4 && f[23] == ipProtoICMP && f[34] == icmpTypeEchoReq {
			reply := append([]byte(nil), f...)
			copy(reply[0:6], f[6:12])
			copy(reply[6:12], f[0:6])
			copy(reply[26:30], f[30:34])
			copy(reply[30:34], f[26:30])
			reply[34] = icmpTypeEchoReply
			reply[36], reply[37] = 0, 0
			binary.BigEndian.PutUint16(reply[36:38], internetChecksum(reply[34:]))
			reply[24], reply[25] = 0, 0
			binary.BigEndian.PutUint16(reply[24:26], internetChecksum(reply[14:34]))
			dev.rxCh <- reply
		}
	}
	dev.mu.Unlock()

	cfg, err := staticConfig(localCIDR, gwIP)
	if err != nil {
		t.Fatalf("staticConfig: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var current atomic.Pointer[Interface]
	iface, err := newInterface(ctx, cfg, dev, DHCPLease{DNS: []string{"1.1.1.1", "8.8.8.8"}, LeaseDuration: time.Hour}, time.Now(), true, &current)
	if err != nil {
		t.Fatalf("newInterface: %v", err)
	}
	dns := iface.DNSServers()
	if len(dns) != 2 || dns[0] != netip.MustParseAddr("1.1.1.1") {
		t.Fatalf("DNSServers = %v, want [1.1.1.1 8.8.8.8]", dns)
	}
	conn, err := iface.OpenUDP(0)
	if err != nil {
		t.Fatalf("Interface.OpenUDP: %v", err)
	}
	_ = conn.Close()

	pctx, pcancel := context.WithTimeout(ctx, time.Second)
	defer pcancel()
	want := []byte("iface-icmp")
	got, ok, err := iface.ExchangeICMP(pctx, netip.MustParseAddr("8.8.8.8"), 0x2222, 3, want)
	if err != nil || !ok || !bytes.Equal(got, want) {
		t.Fatalf("Interface.ExchangeICMP = (%q, %v, %v), want (%q, true, nil)", got, ok, err, want)
	}
}

func TestLinkUDPFragmentationFullEthernetFrame(t *testing.T) {
	const (
		localMAC  = "02:fe:53:00:01:05"
		localCIDR = "10.10.0.15/24"
		gwIP      = "10.10.0.1"
	)
	dev := newFakeUDPDevice(localMAC)
	peerMAC := [6]byte{0x02, 0x33, 0x44, 0x55, 0x66, 0x77}
	dev.autoARP[[4]byte{10, 10, 0, 20}] = peerMAC

	link, err := NewLink(nil, dev, localCIDR, localMAC, gwIP)
	if err != nil {
		t.Fatalf("NewLink: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = link.Start(ctx) }()

	// Open a sibling socket first to ensure per-UDPConn reassembly cannot be stolen.
	sibling, err := link.OpenUDP(4002)
	if err != nil {
		t.Fatalf("OpenUDP(4002): %v", err)
	}
	defer sibling.Close()

	conn, err := link.OpenUDP(4000)
	if err != nil {
		t.Fatalf("OpenUDP: %v", err)
	}
	defer conn.Close()

	var mu sync.Mutex
	var txFrags [][]byte
	dev.mu.Lock()
	dev.onTX = func(f []byte) {
		if len(f) >= ethHeaderLen+ipv4MinLen && binary.BigEndian.Uint16(f[12:14]) == ethTypeIPv4 && f[23] == ipProtoUDP {
			mu.Lock()
			txFrags = append(txFrags, append([]byte(nil), f...))
			mu.Unlock()
		}
	}
	dev.mu.Unlock()

	payload := make([]byte, 1518)
	for i := range payload {
		payload[i] = byte(i*13 + 7)
	}
	if err := conn.SendTo(ctx, netip.MustParseAddrPort("10.10.0.20:4001"), payload); err != nil {
		t.Fatalf("SendTo 1518B: %v", err)
	}
	mu.Lock()
	if len(txFrags) != 2 {
		t.Fatalf("expected 2 IPv4 fragments for 1518B payload, got %d", len(txFrags))
	}
	mu.Unlock()

	// Feed the 2 fragments back in reverse order to test out-of-order reassembly.
	rxFrames := buildUDPv4Frames(peerMAC, link.mac, [4]byte{10, 10, 0, 20}, [4]byte{10, 10, 0, 15}, 4001, 4000, 99, payload)
	if len(rxFrames) != 2 {
		t.Fatalf("expected 2 RX fragments, got %d", len(rxFrames))
	}
	dev.rxCh <- rxFrames[1]
	dev.rxCh <- rxFrames[0]

	rctx, rcancel := context.WithTimeout(ctx, time.Second)
	defer rcancel()
	pkt, err := conn.ReadFrom(rctx)
	if err != nil {
		t.Fatalf("ReadFrom reassembled: %v", err)
	}
	if !bytes.Equal(pkt.Payload, payload) {
		t.Fatalf("reassembled payload mismatch: got len=%d want %d", len(pkt.Payload), len(payload))
	}
}

func TestUDPSendToBroadcastAndMulticastSkipsARP(t *testing.T) {
	const localMAC = "02:11:22:33:44:55"
	dev := newFakeUDPDevice(localMAC)
	link, err := NewLink(nil, dev, "10.0.2.15/24", localMAC, "10.0.2.2")
	if err != nil {
		t.Fatalf("NewLink: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = link.Start(ctx) }()

	conn, err := link.OpenUDP(0)
	if err != nil {
		t.Fatalf("OpenUDP: %v", err)
	}
	defer conn.Close()

	var mu sync.Mutex
	var arpCount int
	type capturedFrame struct {
		dstMAC   [6]byte
		ttl      uint8
		checksum uint16
	}
	var gotFrames []capturedFrame
	dev.mu.Lock()
	dev.onTX = func(f []byte) {
		if len(f) < 14 {
			return
		}
		et := binary.BigEndian.Uint16(f[12:14])
		mu.Lock()
		defer mu.Unlock()
		switch et {
		case ethTypeARP:
			arpCount++
		case ethTypeIPv4:
			if len(f) >= ethHeaderLen+ipv4MinLen && f[23] == ipProtoUDP {
				var mac [6]byte
				copy(mac[:], f[0:6])
				ip := f[ethHeaderLen : ethHeaderLen+ipv4MinLen]
				gotFrames = append(gotFrames, capturedFrame{
					dstMAC:   mac,
					ttl:      ip[8],
					checksum: internetChecksum(ip),
				})
			}
		}
	}
	dev.mu.Unlock()

	targets := []struct {
		addr    string
		want    [6]byte
		wantTTL uint8
	}{
		{"255.255.255.255:137", [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, 64},
		{"10.0.2.255:137", [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, 64},
		{"224.0.0.251:5353", [6]byte{0x01, 0x00, 0x5e, 0x00, 0x00, 0xfb}, 255},
	}
	for _, tc := range targets {
		if err := conn.SendTo(ctx, netip.MustParseAddrPort(tc.addr), []byte("hi")); err != nil {
			t.Fatalf("SendTo(%s): %v", tc.addr, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if arpCount != 0 {
		t.Fatalf("expected 0 ARP requests for broadcast/multicast, got %d", arpCount)
	}
	if len(gotFrames) != len(targets) {
		t.Fatalf("got %d UDP frames, want %d", len(gotFrames), len(targets))
	}
	for i, tc := range targets {
		if gotFrames[i].dstMAC != tc.want {
			t.Fatalf("target %s dstMAC = %x, want %x", tc.addr, gotFrames[i].dstMAC, tc.want)
		}
		if gotFrames[i].ttl != tc.wantTTL {
			t.Fatalf("target %s ttl = %d, want %d", tc.addr, gotFrames[i].ttl, tc.wantTTL)
		}
		if gotFrames[i].checksum != 0 {
			t.Fatalf("target %s bad IPv4 header checksum residue %#04x", tc.addr, gotFrames[i].checksum)
		}
	}
}
