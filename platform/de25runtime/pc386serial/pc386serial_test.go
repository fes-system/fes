// SPDX-License-Identifier: GPL-3.0-or-later

package pc386serial

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

func allocAlignedWindow(size uint32) []byte {
	words := make([]uint64, (size+7)/8)
	return unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), len(words)*8)
}

type fakeHPSMem struct {
	buf []byte
}

func newFakeHPSMem() *fakeHPSMem {
	total := cg.FesPc386SerialWindowOffset + RequiredRegionBytes
	return &fakeHPSMem{buf: allocAlignedWindow(total)}
}

func (f *fakeHPSMem) Slice(offset, length uint64) ([]byte, error) {
	if offset+length > uint64(len(f.buf)) {
		return nil, errors.New("out of bounds")
	}
	return f.buf[offset : offset+length], nil
}

func (f *fakeHPSMem) Barrier() {}

// testCoreSim writes/reads the FPGA side of the pc386-serial ring buffer.
type testCoreSim struct {
	buf         []byte
	txProduced  uint32
	rxConsumed  uint32
	dtr         bool
	rts         bool
	txOverflow  bool
}

func newTestCoreSim(buf []byte) *testCoreSim {
	return &testCoreSim{buf: buf, dtr: true, rts: true}
}

func (c *testCoreSim) load64(off uint32) uint64 {
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&c.buf[off])))
}

func (c *testCoreSim) store64(off uint32, v uint64) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&c.buf[off])), v)
}

func (c *testCoreSim) hostGen() (uint16, bool) {
	ctl := c.load64(cg.FesPc386SerialControlOffset + cg.FesPc386SerialHostCtlOffset)
	if uint32(ctl&0xffffffff) != cg.FesPc386SerialMagic {
		return 0, false
	}
	flags := uint32((ctl >> 48) & 0xffff)
	if flags&cg.FesPc386SerialHostCtlEnableBit == 0 {
		return 0, false
	}
	return uint16((ctl >> 32) & 0xffff), true
}

func (c *testCoreSim) ackGen() uint16 {
	gen, ok := c.hostGen()
	if !ok {
		return 0
	}
	var flags uint32
	if c.dtr {
		flags |= cg.FesPc386SerialCoreTxProducedDtrBit
	}
	if c.rts {
		flags |= cg.FesPc386SerialCoreTxProducedRtsBit
	}
	if c.txOverflow {
		flags |= cg.FesPc386SerialCoreTxProducedTxOverflowBit
	}
	c.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialCoreTxProducedOffset,
		uint64(c.txProduced)|(uint64(gen)<<32)|(uint64(flags)<<48))
	c.store64(cg.FesPc386SerialControlOffset+cg.FesPc386SerialCoreRxConsumedOffset,
		uint64(c.rxConsumed)|(uint64(gen)<<32))
	return gen
}

func (c *testCoreSim) sendTx(data []byte) {
	mask := txRingSlots - 1
	for _, b := range data {
		slot := c.txProduced & mask
		c.store64(cg.FesPc386SerialTxRingOffset+slot*8, uint64(b))
		c.txProduced++
	}
	c.ackGen()
}

func (c *testCoreSim) recvRx() []byte {
	gen, ok := c.hostGen()
	if !ok {
		return nil
	}
	rxpWord := c.load64(cg.FesPc386SerialControlOffset + cg.FesPc386SerialHostRxProducedOffset)
	if uint16((rxpWord>>32)&0xffff) != gen {
		return nil
	}
	rxProduced := uint32(rxpWord & 0xffffffff)
	avail := rxProduced - c.rxConsumed
	if avail == 0 {
		return nil
	}
	out := make([]byte, avail)
	mask := rxRingSlots - 1
	for i := uint32(0); i < avail; i++ {
		slot := (c.rxConsumed + i) & mask
		out[i] = byte(c.load64(cg.FesPc386SerialRxRingOffset+slot*8) & 0xff)
	}
	c.rxConsumed += avail
	c.ackGen()
	return out
}

func TestParseHostPort(t *testing.T) {
	valid := []struct {
		raw     string
		defPort uint16
		host    string
		port    uint16
	}{
		{"example.com:2323", 0, "example.com", 2323},
		{"  127.0.0.1:23  ", 0, "127.0.0.1", 23},
		{"bbs.example.org", 23, "bbs.example.org", 23},
		{"[::1]:2323", 0, "::1", 2323},
		{"[fe80::1]", 23, "fe80::1", 23},
	}
	for _, tc := range valid {
		h, p, ok := ParseHostPort(tc.raw, tc.defPort)
		if !ok || h != tc.host || p != tc.port {
			t.Errorf("ParseHostPort(%q,%d)=(%q,%d,%v), want (%q,%d,true)", tc.raw, tc.defPort, h, p, ok, tc.host, tc.port)
		}
	}
	invalid := []struct {
		raw     string
		defPort uint16
	}{
		{"", 23},
		{"example.com", 0},
		{"example.com:0", 0},
		{"example.com:023", 0},
		{"example.com:65536", 0},
		{"::1:23", 0},
		{"[bad[host]:23", 0},
		{"bad host:23", 0},
		{"[::1]23", 0},
	}
	for _, tc := range invalid {
		if _, _, ok := ParseHostPort(tc.raw, tc.defPort); ok {
			t.Errorf("ParseHostPort(%q,%d) unexpectedly succeeded", tc.raw, tc.defPort)
		}
	}
}

func TestWindowLifecycleAndRings(t *testing.T) {
	var w Window
	buf := allocAlignedWindow(RequiredRegionBytes)
	if err := w.Init(buf[:16], nil, 1, false, true, true, false, false); !errors.Is(err, ErrInvalidRegion) {
		t.Fatalf("expected ErrInvalidRegion, got %v", err)
	}
	if err := w.Init(buf, nil, 0, false, true, true, false, false); !errors.Is(err, ErrInvalidGen) {
		t.Fatalf("expected ErrInvalidGen, got %v", err)
	}
	if err := w.Init(buf, func() {}, 7, true, true, true, false, false); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !w.Active() {
		t.Fatal("expected active window")
	}

	core := newTestCoreSim(buf)
	core.sendTx([]byte("ATZ\r"))
	var rx [64]byte
	n, dtr, rts, ovf, acked := w.PollTx(rx[:])
	if n != 4 || string(rx[:n]) != "ATZ\r" || !dtr || !rts || ovf || !acked {
		t.Fatalf("PollTx=(%d,%q,%v,%v,%v,%v)", n, rx[:n], dtr, rts, ovf, acked)
	}

	// Overrun clamps to txRingSlots.
	core.txProduced += txRingSlots + 10
	core.txOverflow = true
	core.ackGen()
	big := make([]byte, txRingSlots+32)
	n, _, _, ovf, _ = w.PollTx(big)
	if n != int(txRingSlots) || !ovf {
		t.Fatalf("overrun PollTx n=%d ovf=%v, want %d true", n, ovf, txRingSlots)
	}

	// PushRx and wraparound.
	if space := w.RxSpace(); space != int(rxRingSlots) {
		t.Fatalf("RxSpace=%d, want %d", space, rxRingSlots)
	}
	payload := bytes.Repeat([]byte("AB"), 16)
	if wrote := w.PushRx(payload); wrote != len(payload) {
		t.Fatalf("PushRx=%d, want %d", wrote, len(payload))
	}
	if got := core.recvRx(); !bytes.Equal(got, payload) {
		t.Fatalf("core.recvRx mismatch: %q", got)
	}

	w.SetModemLines(true, true, true, true)
	st := w.Stats()
	if !st.GenAcked || !st.RI || !st.DCD || st.RxBytes != uint64(len(payload)) {
		t.Fatalf("unexpected stats: %+v", st)
	}
	w.Shutdown()
	if w.Active() {
		t.Fatal("expected inactive window after Shutdown")
	}
}

func TestHayesModemATAndEscape(t *testing.T) {
	m := NewHayesModem()
	if m.State() != StateCommand || m.State().String() != "command" {
		t.Fatalf("unexpected initial state: %v", m.State())
	}

	var act ModemActions
	m.OnGuestTx([]byte("AT\r"), 100, &act)
	if !strings.Contains(string(act.GuestRx), "OK") {
		t.Fatalf("AT reply: %q", act.GuestRx)
	}

	// S-register set & query, numeric mode, quiet mode, dial with A/ repeat.
	act = ModemActions{}
	m.OnGuestTx([]byte("ATS12=10\r"), 200, &act)
	m.OnGuestTx([]byte("ATS12?\r"), 210, &act)
	if !strings.Contains(string(act.GuestRx), "010") {
		t.Fatalf("ATS12? reply: %q", act.GuestRx)
	}
	act = ModemActions{}
	m.OnGuestTx([]byte("ATE0V0\r"), 220, &act)
	if !strings.Contains(string(act.GuestRx), "0\r") {
		t.Fatalf("expected numeric OK, got %q", act.GuestRx)
	}
	act = ModemActions{}
	m.OnGuestTx([]byte("ATDT 127.0.0.1:2323\r"), 300, &act)
	if !act.Dial || act.DialHost != "127.0.0.1" || act.DialPort != 2323 || m.State() != StateDialing {
		t.Fatalf("dial failed: state=%v act=%+v", m.State(), act)
	}
	// Keypress aborts dialing.
	act = ModemActions{}
	m.OnGuestTx([]byte("x"), 310, &act)
	if !act.Hangup || m.State() != StateCommand {
		t.Fatalf("dial abort failed: state=%v act=%+v", m.State(), act)
	}

	// Connected -> +++ escape (guard time S12=10 -> 200ms) -> ATO -> DTR drop.
	m.OnConnected(1000, &act)
	if m.State() != StateOnline {
		t.Fatalf("expected online, got %v", m.State())
	}
	act = ModemActions{}
	m.OnPeerRx([]byte("hi"), 1010, &act)
	if string(act.GuestRx) != "hi" {
		t.Fatalf("OnPeerRx: %q", act.GuestRx)
	}
	act = ModemActions{}
	m.OnGuestTx([]byte("+++"), 1500, &act)
	m.Tick(1800, &act)
	if m.State() != StateOnlineCommand {
		t.Fatalf("expected online_command after +++, got %v", m.State())
	}
	act = ModemActions{}
	m.OnGuestTx([]byte("ATO\r"), 1850, &act)
	if m.State() != StateOnline {
		t.Fatalf("expected online after ATO, got %v", m.State())
	}
	// DTR drop with default &D2 hangs up.
	act = ModemActions{}
	m.OnDtrChanged(false, 1900, &act)
	if !act.Hangup || m.State() != StateCommand {
		t.Fatalf("expected DTR drop hangup, state=%v act=%+v", m.State(), act)
	}
	m.OnDtrChanged(true, 1950, &act)

	// Incoming RING + ATA + AT&D1 + DTR drop + ATH.
	act = ModemActions{}
	m.OnIncomingCall(2000, &act)
	if m.State() != StateRinging {
		t.Fatalf("expected ringing, got %v", m.State())
	}
	_, _, ri, _ := m.ModemLines()
	if !ri {
		t.Fatal("expected RI asserted during ring pulse")
	}
	m.Tick(3100, &act)
	if _, _, ri, _ = m.ModemLines(); ri {
		t.Fatal("expected RI cleared after 1s pulse")
	}
	act = ModemActions{}
	m.OnGuestTx([]byte("ATA\r"), 3200, &act)
	if !act.Answer || m.State() != StateOnline {
		t.Fatalf("ATA failed: state=%v act=%+v", m.State(), act)
	}
	m.OnDisconnected(3300, &act)
	if m.State() != StateCommand {
		t.Fatalf("expected command after disconnect, got %v", m.State())
	}

	// Auto-answer S0=1.
	m.OnGuestTx([]byte("ATS0=1\r"), 4000, &act)
	act = ModemActions{}
	m.OnIncomingCall(4100, &act)
	if !act.Answer || m.State() != StateOnline {
		t.Fatalf("S0=1 auto-answer failed: state=%v act=%+v", m.State(), act)
	}
	m.OnGuestTx([]byte("+++"), 5000, &act)
	m.Tick(5500, &act)
	act = ModemActions{}
	m.OnGuestTx([]byte("ATH\r"), 5600, &act)
	if !act.Hangup || m.State() != StateCommand {
		t.Fatalf("ATH failed: state=%v act=%+v", m.State(), act)
	}
	m.OnGuestTx([]byte("ATZ\r"), 5700, &act)
}

func waitForRx(t *testing.T, core *testCoreSim, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var acc []byte
	for time.Now().Before(deadline) {
		acc = append(acc, core.recvRx()...)
		if strings.Contains(string(acc), want) {
			return string(acc)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q, got %q", want, string(acc))
	return ""
}

func TestServiceLoopbackModes(t *testing.T) {
	// Mode "off" does not start.
	mem := newFakeHPSMem()
	svc := NewService(mem, nil)
	if err := svc.Start(protocol.SerialSettings{Mode: "off"}); err != nil {
		t.Fatalf("off Start: %v", err)
	}
	if svc.Running() || svc.BoundListenPort() != 0 {
		t.Fatal("expected service idle for mode off")
	}

	// Mode "tcp_listen": peer connects and exchanges bytes with core.
	if err := svc.Start(protocol.SerialSettings{Mode: "tcp_listen", ListenPort: 0}); err == nil {
		t.Fatal("expected ListenPort=0 rejection for tcp_listen")
	}
	// Pick a free ephemeral port via StdTransport.
	probe, err := (StdTransport{}).ListenTCP(0)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(probe.Addr().(*net.TCPAddr).Port)
	_ = probe.Close()

	region, _ := mem.Slice(uint64(cg.FesPc386SerialWindowOffset), uint64(RequiredRegionBytes))
	core := newTestCoreSim(region)
	if err := svc.Start(protocol.SerialSettings{Mode: "tcp_listen", ListenPort: port}); err != nil {
		t.Fatalf("tcp_listen Start: %v", err)
	}
	if !svc.Running() || svc.BoundListenPort() != port {
		t.Fatalf("unexpected running=%v port=%d", svc.Running(), svc.BoundListenPort())
	}
	if err := svc.Start(protocol.SerialSettings{Mode: "modem"}); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning, got %v", err)
	}
	peer, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), 2*time.Second)
	if err != nil {
		t.Fatalf("dial tcp_listen: %v", err)
	}
	core.ackGen()
	_, _ = peer.Write([]byte("HELLO_GUEST"))
	waitForRx(t, core, "HELLO_GUEST", 2*time.Second)
	core.sendTx([]byte("HELLO_PEER"))
	gotPeer := make([]byte, len("HELLO_PEER"))
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(peer, gotPeer); err != nil || string(gotPeer) != "HELLO_PEER" {
		t.Fatalf("peer read=(%q,%v)", gotPeer, err)
	}
	if st := svc.Stats(); !st.Connected || st.State != "connected" {
		t.Fatalf("unexpected tcp_listen stats: %+v", st)
	}
	_ = peer.Close()
	svc.Stop()

	// Mode "modem": dial a local echo listener via ATDT.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = echoLn.Close() }()
	echoPort := uint16(echoLn.Addr().(*net.TCPAddr).Port)
	go func() {
		c, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = io.Copy(c, c)
	}()

	if err := svc.Start(protocol.SerialSettings{Mode: "modem"}); err != nil {
		t.Fatalf("modem Start: %v", err)
	}
	defer svc.Stop()
	core.txProduced = 0
	core.rxConsumed = 0
	core.ackGen()
	core.sendTx([]byte("ATS12=5\r"))
	waitForRx(t, core, "OK", 2*time.Second)
	core.sendTx([]byte("ATDT 127.0.0.1:" + itoa(echoPort) + "\r"))
	waitForRx(t, core, "CONNECT 115200", 3*time.Second)
	core.sendTx([]byte("PING"))
	waitForRx(t, core, "PING", 2*time.Second)
}

func TestServiceReplacesPeerAndClearsPendingDisconnect(t *testing.T) {
	// 1. Replacing a connected tcp_listen peer must not let the old peer's EOF
	// tear down the new peer.
	mem := newFakeHPSMem()
	svc := NewService(mem, nil)
	region, _ := mem.Slice(uint64(cg.FesPc386SerialWindowOffset), uint64(RequiredRegionBytes))
	core := newTestCoreSim(region)

	probe, err := (StdTransport{}).ListenTCP(0)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(probe.Addr().(*net.TCPAddr).Port)
	_ = probe.Close()

	if err := svc.Start(protocol.SerialSettings{Mode: "tcp_listen", ListenPort: port}); err != nil {
		t.Fatalf("tcp_listen Start: %v", err)
	}
	peer1, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !svc.Stats().Connected {
		time.Sleep(2 * time.Millisecond)
	}
	if !svc.Stats().Connected {
		t.Fatal("peer1 did not connect")
	}

	peer2, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer2.Close() }()
	_ = peer1.Close()

	time.Sleep(30 * time.Millisecond)
	if !svc.Stats().Connected {
		t.Fatal("stale EOF from peer1 disconnected peer2")
	}
	_, _ = peer2.Write([]byte("PEER2_OK"))
	waitForRx(t, core, "PEER2_OK", 2*time.Second)
	svc.Stop()

	// 2. Disconnecting an unanswered incoming modem call must clear pending/RING
	// and allow a subsequent caller to connect.
	probe2, err := (StdTransport{}).ListenTCP(0)
	if err != nil {
		t.Fatal(err)
	}
	mport := uint16(probe2.Addr().(*net.TCPAddr).Port)
	_ = probe2.Close()

	if err := svc.Start(protocol.SerialSettings{Mode: "modem", ListenPort: mport}); err != nil {
		t.Fatalf("modem Listen Start: %v", err)
	}
	defer svc.Stop()
	core.txProduced = 0
	core.rxConsumed = 0
	core.ackGen()

	caller1, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(mport), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	waitForRx(t, core, "RING", 2*time.Second)
	_ = caller1.Close()

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && svc.Stats().State != "command" {
		time.Sleep(2 * time.Millisecond)
	}
	if got := svc.Stats().State; got != "command" {
		t.Fatalf("expected modem back in command after caller1 hung up, got %q", got)
	}

	// Clear prior RX bytes so we confirm caller2 triggers a fresh RING.
	_ = core.recvRx()
	caller2, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(mport), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = caller2.Close() }()
	waitForRx(t, core, "RING", 2*time.Second)
	core.sendTx([]byte("ATA\r"))
	waitForRx(t, core, "CONNECT 115200", 2*time.Second)
}

func TestServiceBackpressurePreservesBytes(t *testing.T) {
	mem := newFakeHPSMem()
	svc := NewService(mem, nil)
	region, _ := mem.Slice(uint64(cg.FesPc386SerialWindowOffset), uint64(RequiredRegionBytes))
	core := newTestCoreSim(region)

	probe, err := (StdTransport{}).ListenTCP(0)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(probe.Addr().(*net.TCPAddr).Port)
	_ = probe.Close()

	if err := svc.Start(protocol.SerialSettings{Mode: "tcp_listen", ListenPort: port}); err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	peer, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	core.ackGen()

	// Send > (rxRingSlots + maxBufferBytes) bytes before the guest drains.
	want := make([]byte, 80*1024)
	for i := range want {
		want[i] = byte(i%251 + 1)
	}
	doneWrite := make(chan error, 1)
	go func() {
		_, err := peer.Write(want)
		doneWrite <- err
	}()

	time.Sleep(40 * time.Millisecond)
	var got []byte
	deadline := time.Now().Add(5 * time.Second)
	for len(got) < len(want) && time.Now().Before(deadline) {
		chunk := core.recvRx()
		if len(chunk) > 0 {
			got = append(got, chunk...)
		} else {
			time.Sleep(2 * time.Millisecond)
		}
	}
	if err := <-doneWrite; err != nil {
		t.Fatalf("peer write failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("backpressure corrupted stream: got %d bytes, want %d bytes", len(got), len(want))
	}
}

func itoa(v uint16) string {
	var buf [6]byte
	i := len(buf)
	if v == 0 {
		return "0"
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
