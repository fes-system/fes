// SPDX-License-Identifier: GPL-3.0-or-later

package pc386net

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

func loadU64(buf []byte, off uint32) uint64 {
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&buf[off])))
}

func storeU64(buf []byte, off uint32, v uint64) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&buf[off])), v)
}

func TestConfigValidation(t *testing.T) {
	cases := []struct {
		cfg protocol.NetSettings
		ok  bool
	}{
		{protocol.NetSettings{}, true},
		{protocol.NetSettings{Mode: "nat", Mac: "02:fe:53:12:34:56"}, true},
		{protocol.NetSettings{Mode: "nat", Mac: "01:02:03:04:05:06"}, false},
		{protocol.NetSettings{Mode: "nat", Mac: "00:00:00:00:00:00"}, false},
		{protocol.NetSettings{Mode: "nat", ListenPort: 1234}, false},
		{protocol.NetSettings{Mode: "ipx_client", Remote: "127.0.0.1:213"}, true},
		{protocol.NetSettings{Mode: "ipx_server", ListenPort: 2130}, true},
		{protocol.NetSettings{Mode: "udp_l2", Remote: "127.0.0.1:4001", ListenPort: 4000}, true},
	}
	for _, tc := range cases {
		_, err := tc.cfg.Normalized()
		if (err == nil) != tc.ok {
			t.Fatalf("cfg=%+v err=%v wantOK=%v", tc.cfg, err, tc.ok)
		}
	}
	if _, _, ok := ParseHostPort("[::1]:2130", 0); !ok {
		t.Fatal("expected IPv6 host:port to parse")
	}
	if mac := DefaultMac("nat::0"); mac[0]&1 != 0 || mac == (MacAddr{}) {
		t.Fatalf("invalid default mac: %v", mac)
	} else if parsed, ok := ParseMacAddress(FormatMacAddress(mac)); !ok || parsed != mac {
		t.Fatalf("FormatMacAddress round-trip failed for %v", mac)
	}
}

func TestNetWindowRings(t *testing.T) {
	mem := make([]byte, RequiredRegionBytes)
	reg, err := newRegionMem(mem, nil)
	if err != nil {
		t.Fatalf("newRegionMem: %v", err)
	}
	var win Window
	mac := MacAddr{0x02, 0xFE, 0x53, 0x10, 0x20, 0x30}
	if err := win.Init(reg, 7, mac, true); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !win.Active() {
		t.Fatal("expected Active")
	}
	ctl := loadU64(mem, cg.FesPc386NetHostCtlOffset)
	if uint32(ctl) != cg.FesPc386NetMagic || uint16(ctl>>32) != 7 {
		t.Fatalf("unexpected HostCtl: %#x", ctl)
	}

	var coreRxConsumed uint32
	for i := uint32(0); i < 20; i++ {
		f := make([]byte, 61+int(i%7))
		for j := range f {
			f[j] = byte(0x30 + i)
		}
		if !win.PushRxFrame(f) {
			t.Fatalf("PushRxFrame %d failed", i)
		}
		slot := i % cg.FesPc386NetRxRingSlots
		off := cg.FesPc386NetRxRingOffset + slot*cg.FesPc386NetRxRingSlotBytes
		hdr := loadU64(mem, off)
		if int(hdr&0xFFFF) != len(f) || uint32(hdr>>32) != i {
			t.Fatalf("slot %d bad header %#x", slot, hdr)
		}
		if mem[off+8] != f[0] || mem[off+8+uint32(len(f))-1] != f[len(f)-1] {
			t.Fatalf("slot %d payload mismatch", slot)
		}
		coreRxConsumed++
		storeU64(mem, cg.FesPc386NetCoreRxConsumedOffset, uint64(coreRxConsumed)|(7<<32))
	}

	txFrame := make([]byte, 1518)
	for i := range txFrame {
		txFrame[i] = byte(i*7 + 3)
	}
	txOff := cg.FesPc386NetTxRingOffset
	storeU64(mem, txOff, uint64(len(txFrame)))
	copy(mem[txOff+8:], txFrame)
	storeU64(mem, cg.FesPc386NetCoreTxProducedOffset, 1|(7<<32)|(1<<48))

	got, txOvf, rxOvf, acked, ok := win.PollTxFrame(nil)
	if !ok || !acked || !txOvf || rxOvf {
		t.Fatalf("PollTxFrame = (ok=%v acked=%v txOvf=%v rxOvf=%v)", ok, acked, txOvf, rxOvf)
	}
	if !bytes.Equal(got, txFrame) {
		t.Fatal("TX frame bytes mismatch")
	}
	if _, _, _, _, ok := win.PollTxFrame(nil); ok {
		t.Fatal("expected empty TX ring")
	}
	win.Shutdown()
	if loadU64(mem, cg.FesPc386NetHostCtlOffset) != 0 {
		t.Fatal("expected HostCtl zero after Shutdown")
	}
}

func TestIpxEthernetCodec(t *testing.T) {
	var codec IpxEthernetCodec
	guestMac := MacAddr{0x02, 0xFE, 0x53, 0x01, 0x02, 0x03}
	assigned := MacAddr{192, 168, 1, 10, 0x12, 0x34}
	peer := MacAddr{192, 168, 1, 20, 0x56, 0x78}

	ipx := make([]byte, 46)
	ipx[0], ipx[1] = 0xFF, 0xFF
	binary.BigEndian.PutUint16(ipx[2:4], 46)
	for i := 0; i < 6; i++ {
		ipx[10+i] = 0xFF
	}
	copy(ipx[22:28], guestMac[:])
	binary.BigEndian.PutUint16(ipx[16:18], 0x4545)
	binary.BigEndian.PutUint16(ipx[28:30], 0x4545)

	// Ethernet II
	eth2 := make([]byte, 60)
	for i := 0; i < 6; i++ {
		eth2[i] = 0xFF
	}
	copy(eth2[6:12], guestMac[:])
	binary.BigEndian.PutUint16(eth2[12:14], 0x8137)
	copy(eth2[14:], ipx)
	out, ok := codec.Unwrap(eth2, guestMac, assigned)
	if !ok || codec.LastEncap() != IpxEncapEthernetII || !bytes.Equal(out[22:28], assigned[:]) {
		t.Fatalf("eth2 unwrap failed: ok=%v encap=%d", ok, codec.LastEncap())
	}
	copy(out[10:16], assigned[:])
	copy(out[22:28], peer[:])
	wrapped, ok := codec.Wrap(out, guestMac, assigned)
	if !ok || !bytes.Equal(wrapped[0:6], guestMac[:]) || !bytes.Equal(wrapped[24:30], guestMac[:]) {
		t.Fatal("eth2 wrap rewrite failed")
	}

	// Raw Novell 802.3
	raw := make([]byte, 60)
	binary.BigEndian.PutUint16(raw[12:14], 46)
	copy(raw[14:], ipx)
	out, ok = codec.Unwrap(raw, guestMac, assigned)
	if !ok || codec.LastEncap() != IpxEncapRaw8023 {
		t.Fatal("raw 802.3 unwrap failed")
	}
	wrapped, ok = codec.Wrap(out, guestMac, assigned)
	if !ok || wrapped[14] != 0xFF || wrapped[15] != 0xFF {
		t.Fatal("raw 802.3 wrap failed")
	}

	// IEEE 802.2 LLC
	llc := make([]byte, 63)
	binary.BigEndian.PutUint16(llc[12:14], 49)
	llc[14], llc[15], llc[16] = 0xE0, 0xE0, 0x03
	copy(llc[17:], ipx)
	out, ok = codec.Unwrap(llc, guestMac, assigned)
	if !ok || codec.LastEncap() != IpxEncapLLC8022 {
		t.Fatal("802.2 LLC unwrap failed")
	}
	wrapped, ok = codec.Wrap(out, guestMac, assigned)
	if !ok || wrapped[14] != 0xE0 || wrapped[15] != 0xE0 || wrapped[16] != 0x03 {
		t.Fatal("802.2 LLC wrap failed")
	}
}

func TestDosboxIpxHub(t *testing.T) {
	hub := NewDosboxIpxHub()
	hub.SetLocalNode(MacAddr{0x02, 0xFE, 0x53, 0x00, 0x00, 0x01})
	p1 := IpxEndpoint{IP: IPv4Addr{192, 168, 1, 10}, Port: 10001}
	p2 := IpxEndpoint{IP: IPv4Addr{192, 168, 1, 20}, Port: 10002}
	reg := BuildIpxRegistrationRequest()
	if !IsIpxRegistrationPacket(reg) {
		t.Fatal("expected registration packet")
	}

	out, _ := hub.OnUdpDatagram(p1, reg, 1000)
	if len(out) != 1 {
		t.Fatalf("expected 1 reg reply, got %d", len(out))
	}
	n1, ok := ParseIpxRegistrationReply(out[0].Payload)
	if !ok || n1 != NodeFromEndpoint(p1) {
		t.Fatalf("bad assigned node: %v ok=%v", n1, ok)
	}
	out, _ = hub.OnUdpDatagram(p2, reg, 1000)
	if len(out) != 1 || hub.PeerCount() != 2 {
		t.Fatalf("expected 2 peers, got %d", hub.PeerCount())
	}

	bcast := make([]byte, 40)
	bcast[0], bcast[1] = 0xFF, 0xFF
	binary.BigEndian.PutUint16(bcast[2:4], 40)
	for i := 0; i < 6; i++ {
		bcast[10+i] = 0xFF
	}
	copy(bcast[22:28], n1[:])
	out, local := hub.OnUdpDatagram(p1, bcast, 1100)
	if len(out) != 1 || out[0].To != p2 || len(local) != 40 {
		t.Fatalf("broadcast routing mismatch: out=%d local=%d", len(out), len(local))
	}

	uni := append([]byte(nil), bcast...)
	copy(uni[10:16], n1[:])
	out = hub.OnLocalIpx(uni, 1200)
	if len(out) != 1 || out[0].To != p1 {
		t.Fatalf("local unicast routing mismatch: %+v", out)
	}

	hub.ExpirePeers(1000 + IpxPeerTTLMs + 1000)
	if hub.PeerCount() != 0 {
		t.Fatalf("expected 0 peers after expiry, got %d", hub.PeerCount())
	}
}

func makeGuestTCPFrame(seq, ack uint32, flags byte, win uint16, payload []byte) []byte {
	n := 54 + len(payload)
	if n < 60 {
		n = 60
	}
	f := make([]byte, n)
	binary.BigEndian.PutUint16(f[12:14], 0x0800)
	f[14] = 0x45
	binary.BigEndian.PutUint16(f[16:18], uint16(40+len(payload)))
	f[22], f[23] = 64, 6
	copy(f[26:30], NatGuestIP[:])
	copy(f[30:34], []byte{9, 8, 7, 6})
	binary.BigEndian.PutUint16(f[34:36], 51000)
	binary.BigEndian.PutUint16(f[36:38], 443)
	binary.BigEndian.PutUint32(f[38:42], seq)
	binary.BigEndian.PutUint32(f[42:46], ack)
	f[46], f[47] = 0x50, flags
	binary.BigEndian.PutUint16(f[48:50], win)
	copy(f[54:], payload)
	return f
}

func TestUserNetStackAndTcpWindowing(t *testing.T) {
	gmac := MacAddr{0x02, 0xFE, 0x53, 0xAA, 0xBB, 0xCC}
	var emitted [][]byte
	var sawUDP, sawSyn, sawData, sawFin bool
	var lastKey TcpKey

	stack := NewUserNetStack(gmac, NatCallbacks{
		EmitFrame: func(f []byte) { emitted = append(emitted, f) },
		OnUdpTx: func(dst IPv4Addr, sp, dp uint16, p []byte) {
			sawUDP = dst == (IPv4Addr{1, 2, 3, 4}) && sp == 40000 && dp == 9999 && string(p) == "PING"
		},
		OnTcpSyn: func(k TcpKey) { lastKey = k; sawSyn = true },
		OnTcpData: func(_ TcpKey, d []byte) (int, uint16) {
			sawData = string(d) == "HELLO"
			return len(d), 65530
		},
		OnTcpFin: func(TcpKey) { sawFin = true },
	})

	// ARP
	arp := make([]byte, 60)
	for i := 0; i < 6; i++ {
		arp[i] = 0xFF
	}
	copy(arp[6:12], gmac[:])
	binary.BigEndian.PutUint16(arp[12:14], 0x0806)
	binary.BigEndian.PutUint16(arp[14:16], 1)
	binary.BigEndian.PutUint16(arp[16:18], 0x0800)
	arp[18], arp[19] = 6, 4
	binary.BigEndian.PutUint16(arp[20:22], 1)
	copy(arp[22:28], gmac[:])
	copy(arp[28:32], NatGuestIP[:])
	copy(arp[38:42], NatGatewayIP[:])
	stack.OnGuestFrame(arp, 0)
	if len(emitted) != 1 || emitted[0][12] != 0x08 || emitted[0][13] != 0x06 || emitted[0][21] != 2 {
		t.Fatal("ARP reply failed")
	}
	emitted = nil

	// DHCP DISCOVER -> OFFER
	dhcp := make([]byte, 314)
	for i := 0; i < 6; i++ {
		dhcp[i] = 0xFF
	}
	copy(dhcp[6:12], gmac[:])
	binary.BigEndian.PutUint16(dhcp[12:14], 0x0800)
	dhcp[14] = 0x45
	binary.BigEndian.PutUint16(dhcp[16:18], 300)
	dhcp[22], dhcp[23] = 64, 17
	copy(dhcp[30:34], []byte{255, 255, 255, 255})
	binary.BigEndian.PutUint16(dhcp[34:36], 68)
	binary.BigEndian.PutUint16(dhcp[36:38], 67)
	binary.BigEndian.PutUint16(dhcp[38:40], 280)
	dhcp[42], dhcp[43], dhcp[44] = 1, 1, 6
	copy(dhcp[70:76], gmac[:])
	binary.BigEndian.PutUint32(dhcp[42+236:42+240], 0x63825363)
	dhcp[42+240], dhcp[42+241], dhcp[42+242], dhcp[42+243] = 53, 1, 1, 255
	stack.OnGuestFrame(dhcp, 0)
	if len(emitted) != 1 || emitted[0][42+242] != 2 || !bytes.Equal(emitted[0][42+16:42+20], NatGuestIP[:]) {
		t.Fatal("DHCP OFFER failed")
	}
	emitted = nil

	// ICMP Echo Request -> Reply
	icmp := make([]byte, 60)
	binary.BigEndian.PutUint16(icmp[12:14], 0x0800)
	icmp[14] = 0x45
	binary.BigEndian.PutUint16(icmp[16:18], 32)
	icmp[22], icmp[23] = 64, 1
	copy(icmp[26:30], NatGuestIP[:])
	copy(icmp[30:34], NatGatewayIP[:])
	icmp[34] = 8
	binary.BigEndian.PutUint16(icmp[38:40], 0x1234)
	binary.BigEndian.PutUint16(icmp[40:42], 1)
	stack.OnGuestFrame(icmp, 0)
	if len(emitted) != 1 || emitted[0][34] != 0 {
		t.Fatal("ICMP echo reply failed")
	}
	emitted = nil

	// UDP TX
	udp := make([]byte, 60)
	binary.BigEndian.PutUint16(udp[12:14], 0x0800)
	udp[14] = 0x45
	binary.BigEndian.PutUint16(udp[16:18], 32)
	udp[22], udp[23] = 64, 17
	copy(udp[26:30], NatGuestIP[:])
	copy(udp[30:34], []byte{1, 2, 3, 4})
	binary.BigEndian.PutUint16(udp[34:36], 40000)
	binary.BigEndian.PutUint16(udp[36:38], 9999)
	binary.BigEndian.PutUint16(udp[38:40], 12)
	copy(udp[42:46], "PING")
	stack.OnGuestFrame(udp, 0)
	if !sawUDP {
		t.Fatal("UDP TX callback not called")
	}

	// TCP SYN -> SYN+ACK -> DATA -> FIN
	stack.OnGuestFrame(makeGuestTCPFrame(1000, 0, 0x02, 65535, nil), 100)
	if !sawSyn {
		t.Fatal("TCP SYN callback not called")
	}
	stack.InjectTcpSynAck(lastKey, 100)
	if len(emitted) != 1 || emitted[0][47] != 0x12 {
		t.Fatal("TCP SYN-ACK missing")
	}
	emitted = nil
	stack.OnGuestFrame(makeGuestTCPFrame(1001, 0, 0x18, 65535, []byte("HELLO")), 110)
	if !sawData || len(emitted) != 1 || emitted[0][47] != 0x10 {
		t.Fatal("TCP data ACK failed")
	}
	emitted = nil
	stack.OnGuestFrame(makeGuestTCPFrame(1006, 0, 0x11, 65535, nil), 120)
	if !sawFin {
		t.Fatal("TCP FIN callback not called")
	}

	// Duplicate data and duplicate FIN must re-ACK without duplicate callbacks.
	emitted = nil
	sawData, sawFin = false, false
	stack.OnGuestFrame(makeGuestTCPFrame(1001, 0, 0x18, 65535, []byte("HELLO")), 130)
	if sawData || len(emitted) != 1 || emitted[0][47] != 0x10 || binary.BigEndian.Uint32(emitted[0][42:46]) != 1007 {
		t.Fatalf("duplicate data re-ACK failed: sawData=%v count=%d", sawData, len(emitted))
	}
	emitted = nil
	stack.OnGuestFrame(makeGuestTCPFrame(1006, 0, 0x11, 65535, nil), 140)
	if sawFin || len(emitted) != 1 || emitted[0][47] != 0x10 || binary.BigEndian.Uint32(emitted[0][42:46]) != 1007 {
		t.Fatalf("duplicate FIN re-ACK failed: sawFin=%v count=%d", sawFin, len(emitted))
	}
}

func TestTcpWindowingRetransmitAndZeroWindowProbe(t *testing.T) {
	gmac := MacAddr{0x02, 0xFE, 0x53, 0x11, 0x22, 0x44}
	var emitted [][]byte
	txLimit := 5
	txUsed := 0
	var sawFin bool
	var key TcpKey

	stack := NewUserNetStack(gmac, NatCallbacks{
		EmitFrame: func(f []byte) { emitted = append(emitted, f) },
		OnTcpSyn:  func(k TcpKey) { key = k },
		OnTcpData: func(_ TcpKey, d []byte) (int, uint16) {
			room := txLimit - txUsed
			if room < 0 {
				room = 0
			}
			take := len(d)
			if take > room {
				take = room
			}
			txUsed += take
			return take, uint16(txLimit - txUsed)
		},
		OnTcpFin: func(TcpKey) { sawFin = true },
	})

	stack.OnGuestFrame(makeGuestTCPFrame(100, 0, 0x02, 4, nil), 1000)
	stack.InjectTcpSynAck(key, 1000)
	hostISN := binary.BigEndian.Uint32(emitted[0][38:42])
	emitted = nil

	// Partial ACK + FIN deferred
	stack.OnGuestFrame(makeGuestTCPFrame(101, hostISN+1, 0x19, 4, []byte("ABCDEFGH")), 1010)
	if txUsed != 5 || sawFin || binary.BigEndian.Uint32(emitted[0][42:46]) != 106 || binary.BigEndian.Uint16(emitted[0][48:50]) != 0 {
		t.Fatalf("partial ACK failed: txUsed=%d sawFin=%v ack=%d win=%d",
			txUsed, sawFin, binary.BigEndian.Uint32(emitted[0][42:46]), binary.BigEndian.Uint16(emitted[0][48:50]))
	}
	emitted = nil

	// Windowed inbound + RTO retransmit
	if stack.InjectTcpData(key, []byte("0123456789"), 1020) != 10 {
		t.Fatal("InjectTcpData failed")
	}
	stack.TickTcp(1020, 10)
	if len(emitted) != 1 || string(emitted[0][54:58]) != "0123" {
		t.Fatal("expected first 4-byte window chunk")
	}
	emitted = nil
	stack.TickTcp(1020+TcpRtoMs+10, 10)
	if len(emitted) != 1 || string(emitted[0][54:58]) != "0123" {
		t.Fatal("expected RTO retransmit")
	}
	emitted = nil
	stack.OnGuestFrame(makeGuestTCPFrame(106, hostISN+5, 0x10, 16, nil), 1300)
	stack.TickTcp(1300, 10)
	if len(emitted) != 1 || string(emitted[0][54:60]) != "456789" {
		t.Fatal("expected remaining 6 bytes after ACK")
	}
	emitted = nil
	stack.OnGuestFrame(makeGuestTCPFrame(106, hostISN+11, 0x10, 0, nil), 1310)
	if stack.TcpHasPendingInbound(key) {
		t.Fatal("expected inbound drained")
	}

	// Zero-window persist probe
	baseSeq := hostISN + 11
	if stack.InjectTcpData(key, []byte("PROBE!"), 2000) != 6 {
		t.Fatal("InjectTcpData probe failed")
	}
	stack.TickTcp(2000, 10)
	if len(emitted) != 0 {
		t.Fatal("expected no immediate send on win=0")
	}
	stack.TickTcp(2000+TcpZeroWinProbeMs, 10)
	if len(emitted) != 1 || binary.BigEndian.Uint32(emitted[0][38:42]) != baseSeq || emitted[0][54] != 'P' {
		t.Fatal("expected 1-byte zero-window probe")
	}
	emitted = nil
	stack.OnGuestFrame(makeGuestTCPFrame(106, baseSeq+1, 0x10, 16, nil), 2600)
	stack.TickTcp(2600, 10)
	if len(emitted) != 1 || string(emitted[0][54:59]) != "ROBE!" {
		t.Fatal("expected ROBE! after reopen")
	}
}

// ============================================================================
// Fake HostNet hub for end-to-end Service tests
// ============================================================================

type fakeNetHub struct {
	mu      sync.Mutex
	nextEph uint16
	sockets map[netip.AddrPort]*fakeUDPSock
	tcpSrv  func(ctx context.Context, addr netip.AddrPort) (net.Conn, error)
	dnsIP   netip.Addr
}

func newFakeNetHub() *fakeNetHub {
	return &fakeNetHub{
		nextEph: 49152,
		sockets: make(map[netip.AddrPort]*fakeUDPSock),
		dnsIP:   netip.MustParseAddr("192.0.2.53"),
	}
}

type fakeHostNet struct {
	hub *fakeNetHub
	ip  netip.Addr
}

type fakeUDPSock struct {
	hub  *fakeNetHub
	addr netip.AddrPort
	rxCh chan struct {
		from netip.AddrPort
		data []byte
	}
}

func (s *fakeUDPSock) LocalPort() uint16 { return s.addr.Port() }
func (s *fakeUDPSock) TryReadFrom() (netip.AddrPort, []byte, bool) {
	select {
	case p := <-s.rxCh:
		return p.from, p.data, true
	default:
		return netip.AddrPort{}, nil, false
	}
}
func (s *fakeUDPSock) SendTo(_ context.Context, dst netip.AddrPort, payload []byte) error {
	s.hub.mu.Lock()
	target := s.hub.sockets[dst]
	s.hub.mu.Unlock()
	if target != nil {
		cp := append([]byte(nil), payload...)
		select {
		case target.rxCh <- struct {
			from netip.AddrPort
			data []byte
		}{from: s.addr, data: cp}:
		default:
		}
	}
	return nil
}
func (s *fakeUDPSock) Close() error {
	s.hub.mu.Lock()
	delete(s.hub.sockets, s.addr)
	s.hub.mu.Unlock()
	return nil
}

func (h fakeHostNet) OpenUDP(localPort uint16) (UDPSocket, error) {
	h.hub.mu.Lock()
	defer h.hub.mu.Unlock()
	if localPort == 0 {
		localPort = h.hub.nextEph
		h.hub.nextEph++
	}
	ap := netip.AddrPortFrom(h.ip, localPort)
	s := &fakeUDPSock{
		hub:  h.hub,
		addr: ap,
		rxCh: make(chan struct {
			from netip.AddrPort
			data []byte
		}, 64),
	}
	h.hub.sockets[ap] = s
	return s, nil
}
func (h fakeHostNet) DialTCP(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
	if h.hub.tcpSrv != nil {
		return h.hub.tcpSrv(ctx, addr)
	}
	return nil, net.ErrClosed
}
func (h fakeHostNet) ResolveIPv4(context.Context, string) ([]netip.Addr, error) {
	return []netip.Addr{h.hub.dnsIP}, nil
}
func (h fakeHostNet) DNSServers() []netip.Addr { return []netip.Addr{h.hub.dnsIP} }
func (h fakeHostNet) ExchangeICMP(_ context.Context, _ netip.Addr, _, _ uint16, payload []byte) ([]byte, bool, error) {
	return append([]byte(nil), payload...), true, nil
}

func pushFakeCoreTx(mem []byte, gen uint16, seq uint32, frame []byte) {
	slot := seq % cg.FesPc386NetTxRingSlots
	off := cg.FesPc386NetTxRingOffset + slot*cg.FesPc386NetTxRingSlotBytes
	storeU64(mem, off, uint64(len(frame))|(uint64(seq)<<32))
	copy(mem[off+8:], frame)
	storeU64(mem, cg.FesPc386NetCoreTxProducedOffset, uint64(seq+1)|(uint64(gen)<<32))
}

func pollFakeCoreRx(mem []byte, gen uint16, consumed *uint32) ([]byte, bool) {
	prod := loadU64(mem, cg.FesPc386NetHostRxProducedOffset)
	if uint16(prod>>32) != gen {
		return nil, false
	}
	if *consumed == uint32(prod) {
		return nil, false
	}
	slot := *consumed % cg.FesPc386NetRxRingSlots
	off := cg.FesPc386NetRxRingOffset + slot*cg.FesPc386NetRxRingSlotBytes
	hdr := loadU64(mem, off)
	n := int(hdr & 0xFFFF)
	out := append([]byte(nil), mem[off+8:off+8+uint32(n)]...)
	*consumed++
	storeU64(mem, cg.FesPc386NetCoreRxConsumedOffset, uint64(*consumed)|(uint64(gen)<<32))
	return out, true
}

func TestServiceIpxClientServerAndUdpL2(t *testing.T) {
	hub := newFakeNetHub()
	srvMem := make([]byte, RequiredRegionBytes)
	cliMem := make([]byte, RequiredRegionBytes)

	srv, err := Open(srvMem, nil, protocol.NetSettings{Mode: "ipx_server", ListenPort: 2130}, fakeHostNet{hub: hub, ip: netip.MustParseAddr("192.0.2.1")})
	if err != nil {
		t.Fatalf("open ipx_server: %v", err)
	}
	defer srv.Stop()
	if srv.BoundListenPort() != 2130 {
		t.Fatalf("BoundListenPort = %d, want 2130", srv.BoundListenPort())
	}

	cli, err := Open(cliMem, nil, protocol.NetSettings{Mode: "ipx_client", Remote: "192.0.2.1:2130"}, fakeHostNet{hub: hub, ip: netip.MustParseAddr("192.0.2.2")})
	if err != nil {
		t.Fatalf("open ipx_client: %v", err)
	}
	defer cli.Stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cli.Stats().LinkUp {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cli.Stats().LinkUp {
		t.Fatal("ipx_client did not register with ipx_server")
	}

	// Send broadcast IPX frame from client -> server guest RX ring.
	srvGen := uint16(loadU64(srvMem, cg.FesPc386NetHostCtlOffset) >> 32)
	cliGen := uint16(loadU64(cliMem, cg.FesPc386NetHostCtlOffset) >> 32)
	var srvRxConsumed uint32
	ipxFrame := make([]byte, 60)
	for i := 0; i < 6; i++ {
		ipxFrame[i] = 0xFF
		ipxFrame[14+10+i] = 0xFF
	}
	copy(ipxFrame[6:12], cli.mac[:])
	binary.BigEndian.PutUint16(ipxFrame[12:14], 0x8137)
	ipxFrame[14], ipxFrame[15] = 0xFF, 0xFF
	binary.BigEndian.PutUint16(ipxFrame[16:18], 36)
	copy(ipxFrame[14+22:14+28], cli.mac[:])
	copy(ipxFrame[14+30:], []byte("IPX!"))
	pushFakeCoreTx(cliMem, cliGen, 0, ipxFrame)

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rx, ok := pollFakeCoreRx(srvMem, srvGen, &srvRxConsumed); ok {
			if bytes.Contains(rx, []byte("IPX!")) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("ipx_server did not receive broadcast IPX frame from client")
}

func TestServiceUdpL2AndNatEndToEnd(t *testing.T) {
	hub := newFakeNetHub()
	// TCP echo server via net.Pipe.
	hub.tcpSrv = func(_ context.Context, _ netip.AddrPort) (net.Conn, error) {
		c, s := net.Pipe()
		go func() {
			defer s.Close()
			buf := make([]byte, 64)
			n, err := s.Read(buf)
			if err == nil && n > 0 {
				_, _ = s.Write(buf[:n])
			}
		}()
		return c, nil
	}

	// udp_l2 loopback between two services.
	aMem := make([]byte, RequiredRegionBytes)
	bMem := make([]byte, RequiredRegionBytes)
	svcA, err := Open(aMem, nil, protocol.NetSettings{Mode: "udp_l2", ListenPort: 4000, Remote: "192.0.2.2:4001"}, fakeHostNet{hub: hub, ip: netip.MustParseAddr("192.0.2.1")})
	if err != nil {
		t.Fatalf("open udp_l2 A: %v", err)
	}
	defer svcA.Stop()
	svcB, err := Open(bMem, nil, protocol.NetSettings{Mode: "udp_l2", ListenPort: 4001, Remote: "192.0.2.1:4000"}, fakeHostNet{hub: hub, ip: netip.MustParseAddr("192.0.2.2")})
	if err != nil {
		t.Fatalf("open udp_l2 B: %v", err)
	}
	defer svcB.Stop()

	aGen := uint16(loadU64(aMem, cg.FesPc386NetHostCtlOffset) >> 32)
	bGen := uint16(loadU64(bMem, cg.FesPc386NetHostCtlOffset) >> 32)
	l2Frame := make([]byte, 60)
	copy(l2Frame[14:], []byte("RAW-L2-FRAME"))
	pushFakeCoreTx(aMem, aGen, 0, l2Frame)
	var bConsumed uint32
	deadline := time.Now().Add(2 * time.Second)
	gotL2 := false
	for time.Now().Before(deadline) {
		if rx, ok := pollFakeCoreRx(bMem, bGen, &bConsumed); ok && bytes.Contains(rx, []byte("RAW-L2-FRAME")) {
			gotL2 = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !gotL2 {
		t.Fatal("udp_l2 frame did not arrive")
	}

	// NAT service end-to-end ARP + TCP SYN-ACK + data echo + clean Stop.
	nMem := make([]byte, RequiredRegionBytes)
	natSvc, err := Open(nMem, nil, protocol.NetSettings{Mode: "nat"}, fakeHostNet{hub: hub, ip: netip.MustParseAddr("192.0.2.3")})
	if err != nil {
		t.Fatalf("open nat: %v", err)
	}
	nGen := uint16(loadU64(nMem, cg.FesPc386NetHostCtlOffset) >> 32)
	var nConsumed uint32
	var txSeq uint32
	pushFakeCoreTx(nMem, nGen, txSeq, makeGuestTCPFrame(100, 0, 0x02, 4096, nil))
	txSeq++

	var hostISN uint32
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rx, ok := pollFakeCoreRx(nMem, nGen, &nConsumed); ok && len(rx) >= 54 && rx[23] == 6 && rx[47] == 0x12 {
			hostISN = binary.BigEndian.Uint32(rx[38:42])
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if hostISN == 0 {
		natSvc.Stop()
		t.Fatal("NAT did not emit TCP SYN-ACK")
	}
	pushFakeCoreTx(nMem, nGen, txSeq, makeGuestTCPFrame(101, hostISN+1, 0x18, 4096, []byte("ECHO!")))
	deadline = time.Now().Add(2 * time.Second)
	gotEcho := false
	for time.Now().Before(deadline) {
		if rx, ok := pollFakeCoreRx(nMem, nGen, &nConsumed); ok && len(rx) >= 59 && bytes.Contains(rx[54:], []byte("ECHO!")) {
			gotEcho = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !gotEcho {
		natSvc.Stop()
		t.Fatal("NAT TCP echo failed")
	}
	natSvc.Stop()
	if natSvc.Running() || loadU64(nMem, cg.FesPc386NetHostCtlOffset) != 0 {
		t.Fatal("NAT Stop did not shut down cleanly")
	}
}

type eofThenWriteConn struct {
	net.Conn
}

func (c *eofThenWriteConn) Read([]byte) (int, error) {
	return 0, io.EOF
}

func TestServiceNatRemoteHalfCloseAllowsGuestSend(t *testing.T) {
	hub := newFakeNetHub()
	gotAfter := make(chan string, 1)
	hub.tcpSrv = func(_ context.Context, _ netip.AddrPort) (net.Conn, error) {
		c, s := net.Pipe()
		go func() {
			defer s.Close()
			buf := make([]byte, 64)
			if n, err := s.Read(buf); err == nil && n > 0 {
				gotAfter <- string(buf[:n])
			}
		}()
		return &eofThenWriteConn{Conn: c}, nil
	}
	nMem := make([]byte, RequiredRegionBytes)
	natSvc, err := Open(nMem, nil, protocol.NetSettings{Mode: "nat"}, fakeHostNet{hub: hub, ip: netip.MustParseAddr("192.0.2.4")})
	if err != nil {
		t.Fatalf("open nat: %v", err)
	}
	defer natSvc.Stop()

	nGen := uint16(loadU64(nMem, cg.FesPc386NetHostCtlOffset) >> 32)
	var nConsumed uint32
	var txSeq uint32
	pushFakeCoreTx(nMem, nGen, txSeq, makeGuestTCPFrame(100, 0, 0x02, 4096, nil))
	txSeq++

	var hostISN uint32
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rx, ok := pollFakeCoreRx(nMem, nGen, &nConsumed); ok && len(rx) >= 54 && rx[23] == 6 && rx[47] == 0x12 {
			hostISN = binary.BigEndian.Uint32(rx[38:42])
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if hostISN == 0 {
		t.Fatal("NAT did not emit TCP SYN-ACK")
	}

	// Wait for host FIN (triggered by remote EOF) and ACK it without guest sending FIN.
	var finSeq uint32
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rx, ok := pollFakeCoreRx(nMem, nGen, &nConsumed); ok && len(rx) >= 54 && rx[23] == 6 && rx[47]&0x01 != 0 {
			finSeq = binary.BigEndian.Uint32(rx[38:42])
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if finSeq == 0 {
		t.Fatal("NAT did not emit remote FIN")
	}
	pushFakeCoreTx(nMem, nGen, txSeq, makeGuestTCPFrame(101, finSeq+1, 0x10, 4096, nil))
	txSeq++
	time.Sleep(20 * time.Millisecond)

	// Guest sends data AFTER acknowledging remote FIN.
	pushFakeCoreTx(nMem, nGen, txSeq, makeGuestTCPFrame(101, finSeq+1, 0x18, 4096, []byte("AFTER-FIN!")))
	txSeq++
	select {
	case got := <-gotAfter:
		if got != "AFTER-FIN!" {
			t.Fatalf("got %q want AFTER-FIN!", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for guest data after remote half-close")
	}
	// Guest sends FIN to finish closing cleanly.
	pushFakeCoreTx(nMem, nGen, txSeq, makeGuestTCPFrame(111, finSeq+1, 0x11, 4096, nil))
}
