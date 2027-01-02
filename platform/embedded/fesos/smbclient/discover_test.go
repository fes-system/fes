// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestParseServerAddress(t *testing.T) {
	valid := []struct {
		raw  string
		host string
		port uint16
	}{
		{"nas.local", "nas.local", DefaultPort},
		{"192.168.1.10", "192.168.1.10", DefaultPort},
		{"192.168.1.10:4450", "192.168.1.10", 4450},
		{`\\fileserver`, "fileserver", DefaultPort},
		{"smb://nas.home:1445/", "nas.home", 1445},
	}
	for _, tc := range valid {
		host, port, err := ParseServerAddress(tc.raw)
		if err != nil {
			t.Fatalf("ParseServerAddress(%q) unexpected error: %v", tc.raw, err)
		}
		if host != tc.host || port != tc.port {
			t.Fatalf("ParseServerAddress(%q) = (%q, %d), want (%q, %d)", tc.raw, host, port, tc.host, tc.port)
		}
	}

	invalid := []string{
		"",
		"   ",
		"nas\n.local",
		"nas/share",
		`nas\share`,
		"nas server",
		"nas:0",
		"nas:70000",
		"nas:abc",
	}
	for _, raw := range invalid {
		if _, _, err := ParseServerAddress(raw); err == nil {
			t.Fatalf("ParseServerAddress(%q) expected error", raw)
		}
	}
}

func TestManagerListSharesValidationAndOverride(t *testing.T) {
	var gotHost string
	var gotPort uint16
	var gotReq ListSharesRequest
	mgr := NewManager(Config{
		ListShares: func(_ context.Context, req ListSharesRequest, host string, port uint16) ([]string, error) {
			gotReq, gotHost, gotPort = req, host, port
			return []string{"Games", "ROMs"}, nil
		},
	})

	shares, err := mgr.ListShares(context.Background(), ListSharesRequest{
		Address:  `\\192.168.1.25:4450`,
		Username: " alice ",
		Password: "secret",
		Domain:   " WORK ",
	})
	if err != nil {
		t.Fatalf("ListShares: %v", err)
	}
	if !reflect.DeepEqual(shares, []string{"Games", "ROMs"}) {
		t.Fatalf("shares = %v, want [Games ROMs]", shares)
	}
	if gotHost != "192.168.1.25" || gotPort != 4450 || gotReq.Username != "alice" || gotReq.Domain != "WORK" {
		t.Fatalf("unexpected override args: host=%q port=%d req=%+v", gotHost, gotPort, gotReq)
	}

	if _, err := mgr.ListShares(context.Background(), ListSharesRequest{Address: "nas/bad"}); err == nil {
		t.Fatal("expected error for invalid address")
	}
	if _, err := mgr.ListShares(context.Background(), ListSharesRequest{Address: "nas", Password: "bad\x00pw"}); err == nil {
		t.Fatal("expected error for control char in password")
	}
}

func buildNetBIOSNodeStatusResponse(id uint16, entries []struct {
	name   string
	suffix byte
	flags  uint16
}) []byte {
	pkt := make([]byte, 0, 128)
	pkt = append(pkt, byte(id>>8), byte(id), 0x84, 0x00, 0, 0, 0, 1, 0, 0, 0, 0)
	// Encoded wildcard name "*" (32 bytes + length byte + terminator)
	pkt = append(pkt, 0x20)
	var rawName [16]byte
	rawName[0] = '*'
	for _, c := range rawName {
		pkt = append(pkt, 'A'+(c>>4), 'A'+(c&0x0f))
	}
	pkt = append(pkt, 0x00)
	// NBSTAT(0x0021), IN(0x0001), TTL(0), RDLENGTH, numNames
	rdLen := 1 + len(entries)*18
	pkt = append(pkt, 0x00, 0x21, 0x00, 0x01, 0, 0, 0, 0, byte(rdLen>>8), byte(rdLen), byte(len(entries)))
	for _, e := range entries {
		var rec [18]byte
		copy(rec[:15], "               ")
		copy(rec[:15], e.name)
		rec[15] = e.suffix
		binary.BigEndian.PutUint16(rec[16:18], e.flags)
		pkt = append(pkt, rec[:]...)
	}
	return pkt
}

func TestNetBIOSNodeStatusQueryAndParse(t *testing.T) {
	q := netbiosNodeStatusQuery(netbiosQueryID)
	if len(q) != 50 || q[0] != 0x46 || q[1] != 0x45 || q[46] != 0x00 || q[47] != 0x21 {
		t.Fatalf("unexpected NetBIOS query len=%d bytes=%x", len(q), q)
	}

	resp := buildNetBIOSNodeStatusResponse(netbiosQueryID, []struct {
		name   string
		suffix byte
		flags  uint16
	}{
		{name: "WORKGROUP", suffix: 0x00, flags: 0x8000}, // group name
		{name: "FILESRV", suffix: 0x20, flags: 0x8000},   // group 0x20 ignored
		{name: "MYNAS", suffix: 0x20, flags: 0x0000},     // unique 0x20 accepted
	})
	name, ok := parseNetBIOSNodeStatus(resp, netbiosQueryID)
	if !ok || name != "MYNAS" {
		t.Fatalf("parseNetBIOSNodeStatus = (%q, %t), want (\"MYNAS\", true)", name, ok)
	}
	if _, ok := parseNetBIOSNodeStatus(resp, netbiosQueryID+1); ok {
		t.Fatal("expected wrong txid rejected")
	}
	if _, ok := parseNetBIOSNodeStatus(resp[:20], netbiosQueryID); ok {
		t.Fatal("expected truncated response rejected")
	}
}

func encodeDNSLabel(dst []byte, labels ...string) []byte {
	for _, l := range labels {
		dst = append(dst, byte(len(l)))
		dst = append(dst, l...)
	}
	return append(dst, 0x00)
}

func TestMDNSSMBQueryAndParse(t *testing.T) {
	q := mdnsSMBQuery()
	if len(q) < 12 || q[0] != 0 || q[1] != 0 || q[5] != 1 {
		t.Fatalf("unexpected mDNS query: %x", q)
	}
	if binary.BigEndian.Uint16(q[len(q)-4:len(q)-2]) != 12 || binary.BigEndian.Uint16(q[len(q)-2:]) != 0x8001 {
		t.Fatalf("expected PTR IN|QU tail, got %x", q[len(q)-4:])
	}

	// Build PTR -> SRV -> A response using DNS compression pointers.
	msg := []byte{
		0x00, 0x00, 0x84, 0x00, // ID=0, QR=1, AA=1
		0x00, 0x00, // QDCOUNT=0
		0x00, 0x01, // ANCOUNT=1 (PTR)
		0x00, 0x00, // NSCOUNT=0
		0x00, 0x02, // ARCOUNT=2 (SRV + A)
	}
	// Offset 12: _smb._tcp.local.
	svcOff := len(msg)
	msg = encodeDNSLabel(msg, "_smb", "_tcp", "local")
	// PTR record pointing to "Deano\'s\ Mac" + pointer to svcOff
	msg = binary.BigEndian.AppendUint16(msg, 12) // PTR
	msg = binary.BigEndian.AppendUint16(msg, 1)  // IN
	msg = binary.BigEndian.AppendUint32(msg, 120)
	instStart := len(msg) + 2
	instBody := append([]byte{byte(len(`Deano\'s\ Mac`))}, `Deano\'s\ Mac`...)
	instBody = append(instBody, 0xc0|byte(svcOff>>8), byte(svcOff))
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(instBody)))
	msg = append(msg, instBody...)

	// SRV record for instance pointing to target "macnas.local."
	msg = append(msg, 0xc0|byte(instStart>>8), byte(instStart))
	msg = binary.BigEndian.AppendUint16(msg, 33) // SRV
	msg = binary.BigEndian.AppendUint16(msg, 1)  // IN
	msg = binary.BigEndian.AppendUint32(msg, 120)
	targetOff := len(msg) + 2 + 6
	srvTarget := encodeDNSLabel(nil, "macnas", "local")
	msg = binary.BigEndian.AppendUint16(msg, uint16(6+len(srvTarget)))
	msg = append(msg, 0, 0, 0, 0, 0x01, 0xbd) // prio, weight, port 445
	msg = append(msg, srvTarget...)

	// A record for "macnas.local." -> 192.168.1.42
	msg = append(msg, 0xc0|byte(targetOff>>8), byte(targetOff))
	msg = binary.BigEndian.AppendUint16(msg, 1) // A
	msg = binary.BigEndian.AppendUint16(msg, 1) // IN
	msg = binary.BigEndian.AppendUint32(msg, 120)
	msg = binary.BigEndian.AppendUint16(msg, 4)
	msg = append(msg, 192, 168, 1, 42)

	matches := parseMDNSSMBResponse(msg, netip.MustParseAddr("192.168.1.99"))
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1: %+v", len(matches), matches)
	}
	if matches[0].name != "Deano's Mac" || matches[0].addr != netip.MustParseAddr("192.168.1.42") {
		t.Fatalf("unexpected mDNS match: %+v", matches[0])
	}

	// Fallback to source IP when A record is omitted.
	ptrOnly := []byte{
		0x00, 0x00, 0x84, 0x00,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00,
	}
	ptrOnly = encodeDNSLabel(ptrOnly, "_smb", "_tcp", "local")
	ptrOnly = binary.BigEndian.AppendUint16(ptrOnly, 12)
	ptrOnly = binary.BigEndian.AppendUint16(ptrOnly, 1)
	ptrOnly = binary.BigEndian.AppendUint32(ptrOnly, 120)
	rdata := encodeDNSLabel(nil, "DiskStation", "_smb", "_tcp", "local")
	ptrOnly = binary.BigEndian.AppendUint16(ptrOnly, uint16(len(rdata)))
	ptrOnly = append(ptrOnly, rdata...)

	fb := parseMDNSSMBResponse(ptrOnly, netip.MustParseAddr("192.168.1.77"))
	if len(fb) != 1 || fb[0].name != "DiskStation" || fb[0].addr != netip.MustParseAddr("192.168.1.77") {
		t.Fatalf("unexpected fallback mDNS match: %+v", fb)
	}

	// Compression pointer loop must fail closed.
	loopMsg := []byte{0x00, 0x00, 0x84, 0x00, 0, 1, 0, 0, 0, 0, 0, 0, 0xc0, 0x0c}
	if _, _, ok := decodeDNSName(loopMsg, 12); ok {
		t.Fatal("expected compression loop rejected")
	}
}

type fakeDiscPacket struct {
	from    netip.AddrPort
	payload []byte
}

type fakeUDPSocket struct {
	mu      sync.Mutex
	sent    []netip.AddrPort
	rx      chan fakeDiscPacket
	onSend  func(netip.AddrPort)
	closed  bool
	closeCh chan struct{}
	once    sync.Once
}

func newFakeUDPSocket(onSend func(netip.AddrPort, chan fakeDiscPacket)) *fakeUDPSocket {
	s := &fakeUDPSocket{
		rx:      make(chan fakeDiscPacket, 8),
		closeCh: make(chan struct{}),
	}
	if onSend != nil {
		s.onSend = func(dst netip.AddrPort) { onSend(dst, s.rx) }
	}
	return s
}

func (s *fakeUDPSocket) SendTo(_ context.Context, dst netip.AddrPort, _ []byte) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("closed")
	}
	s.sent = append(s.sent, dst)
	cb := s.onSend
	s.mu.Unlock()
	if cb != nil {
		cb(dst)
	}
	return nil
}

func (s *fakeUDPSocket) ReadFrom(ctx context.Context) (netip.AddrPort, []byte, error) {
	select {
	case p := <-s.rx:
		return p.from, p.payload, nil
	case <-s.closeCh:
		return netip.AddrPort{}, nil, io.EOF
	case <-ctx.Done():
		return netip.AddrPort{}, nil, ctx.Err()
	}
}

func (s *fakeUDPSocket) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.closeCh)
	})
	return nil
}

func TestManagerDiscoverServersMergesAndSorts(t *testing.T) {
	nbResp := buildNetBIOSNodeStatusResponse(netbiosQueryID, []struct {
		name   string
		suffix byte
		flags  uint16
	}{
		{name: "AlphaNAS", suffix: 0x20, flags: 0},
	})
	buildMDNSPTR := func(name string) []byte {
		resp := []byte{
			0x00, 0x00, 0x84, 0x00,
			0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00,
		}
		resp = encodeDNSLabel(resp, "_smb", "_tcp", "local")
		resp = binary.BigEndian.AppendUint16(resp, 12)
		resp = binary.BigEndian.AppendUint16(resp, 1)
		resp = binary.BigEndian.AppendUint32(resp, 120)
		rdata := encodeDNSLabel(nil, name, "_smb", "_tcp", "local")
		resp = binary.BigEndian.AppendUint16(resp, uint16(len(rdata)))
		return append(resp, rdata...)
	}
	mdnsResp1 := buildMDNSPTR("AlphaNAS")
	mdnsResp2 := buildMDNSPTR("BetaBox")

	mgr := NewManager(Config{
		SubnetBroadcast: func() (netip.Addr, bool) {
			return netip.MustParseAddr("192.168.1.255"), true
		},
		OpenUDP: func(uint16) (UDPSocket, error) {
			return newFakeUDPSocket(func(dst netip.AddrPort, rx chan fakeDiscPacket) {
				switch dst.Port() {
				case netbiosPort:
					if dst.Addr() == netip.MustParseAddr("192.168.1.255") {
						rx <- fakeDiscPacket{from: netip.MustParseAddrPort("192.168.1.10:137"), payload: nbResp}
					}
				case mdnsPort:
					rx <- fakeDiscPacket{from: netip.MustParseAddrPort("192.168.1.10:5353"), payload: mdnsResp1}
					rx <- fakeDiscPacket{from: netip.MustParseAddrPort("192.168.1.20:5353"), payload: mdnsResp2}
				}
			}), nil
		},
	})

	servers := mgr.DiscoverServers(context.Background(), 50*time.Millisecond)
	if len(servers) != 2 {
		t.Fatalf("got %d servers, want 2: %+v", len(servers), servers)
	}
	if servers[0].Name != "AlphaNAS" || servers[1].Name != "BetaBox" {
		t.Fatalf("unexpected server order/names: %+v", servers)
	}
	if servers[0].Address != "192.168.1.10" || servers[1].Address != "192.168.1.20" {
		t.Fatalf("unexpected server addresses: %+v", servers)
	}
	if !reflect.DeepEqual(servers[0].Via, []string{"mdns", "netbios"}) {
		t.Fatalf("unexpected Via for merged AlphaNAS: %+v", servers[0].Via)
	}
	if !reflect.DeepEqual(servers[1].Via, []string{"mdns"}) {
		t.Fatalf("unexpected Via for BetaBox: %+v", servers[1].Via)
	}
}
