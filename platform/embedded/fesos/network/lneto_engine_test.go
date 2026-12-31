// SPDX-License-Identifier: GPL-3.0-or-later
package network

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/soypat/lneto"
	"github.com/soypat/lneto/ethernet"
	"github.com/soypat/lneto/ipv4"
	"github.com/soypat/lneto/tcp"
	gnet "github.com/usbarmory/go-net"
)

func TestSocketDialPreservesLocalTCPPort(t *testing.T) {
	linkA, linkB, _, cleanup := setupLnetoPair(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	listener, err := linkB.ListenTCP(ctx, 9093)
	if err != nil {
		t.Fatalf("linkB.ListenTCP: %v", err)
	}
	stopAccept := startAcceptDrain(listener)
	defer stopAccept()

	const localPort = 10443
	raw, err := linkA.engine.Socket(ctx, "tcp4", syscall.AF_INET, syscall.SOCK_STREAM,
		&net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: localPort},
		&net.TCPAddr{IP: net.ParseIP("192.0.2.20"), Port: 9093},
	)
	if err != nil {
		t.Fatalf("Socket dial: %v", err)
	}
	conn, ok := raw.(net.Conn)
	if !ok {
		t.Fatalf("Socket returned %T, want net.Conn", raw)
	}
	defer conn.Close()

	localAddr, ok := conn.LocalAddr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("LocalAddr returned %T, want *net.TCPAddr", conn.LocalAddr())
	}
	if localAddr.Port != localPort {
		t.Fatalf("LocalAddr port = %d, want %d", localAddr.Port, localPort)
	}
}

func TestListenerRepliesToOnLinkPeer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		gateway [6]byte
	}{
		{name: "without gateway"},
		{name: "with distinct router", gateway: [6]byte{2, 0x11, 0x22, 0x33, 0x44, 0xff}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server, _, cleanup := setupLnetoPair(t)
			defer cleanup()
			if tc.gateway != ([6]byte{}) {
				server.engine.stack.SetGatewayHardwareAddr(tc.gateway)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			listener, err := server.ListenTCP(ctx, 9093)
			if err != nil {
				t.Fatal(err)
			}
			defer startAcceptDrain(listener)()
			dest := make(chan [6]byte, 1)
			remove := client.AddTap(func(frame []byte) {
				if eth, _, ok := tcpIPv4Frame(frame); ok {
					select {
					case dest <- *eth.DestinationHardwareAddr():
					default:
					}
				}
			})
			defer remove()
			con, err := client.DialTCP(ctx, netip.AddrPortFrom(server.Prefix().Addr(), 9093))
			if err != nil {
				t.Fatalf("on-link client could not connect: %v", err)
			}
			defer con.Close()
			want := [6]byte{2, 0x11, 0x22, 0x33, 0x44, 1}
			select {
			case mac := <-dest:
				if mac != want {
					t.Fatalf("SYN-ACK MAC %x, want on-link peer %x", mac, want)
				}
			case <-ctx.Done():
				t.Fatal("client never received the SYN-ACK")
			}
		})
	}
}

func TestTCPPeerTurnover(t *testing.T) {
	e := lnetoEngine{subnet: netip.MustParsePrefix("192.0.2.1/24"), tcpPeers: make([]tcpPeer, 2)}
	one := tcpPeer{ip: [4]byte{192, 0, 2, 2}, mac: [6]byte{2, 0, 0, 0, 0, 2}}
	two := tcpPeer{ip: [4]byte{192, 0, 2, 3}, mac: [6]byte{2, 0, 0, 0, 0, 3}}
	three := tcpPeer{ip: [4]byte{192, 0, 2, 4}, mac: [6]byte{2, 0, 0, 0, 0, 4}}
	replaced := tcpPeer{ip: one.ip, mac: [6]byte{2, 0, 0, 0, 0, 10}}
	remote := tcpPeer{ip: [4]byte{198, 51, 100, 1}, mac: three.mac}
	frame := make([]byte, 54)
	eth, _ := ethernet.NewFrame(frame)
	eth.SetEtherType(ethernet.TypeIPv4)
	ip, _ := ipv4.NewFrame(eth.Payload())
	ip.SetProtocol(lneto.IPProtoTCP)
	*ip.DestinationAddr() = e.subnet.Addr().As4()
	for _, peer := range []tcpPeer{one, two, replaced, three, remote} {
		*eth.SourceHardwareAddr() = peer.mac
		*ip.SourceAddr() = peer.ip
		e.learnTCPPeer(frame)
	}
	if !slices.Equal(e.tcpPeers, []tcpPeer{three, replaced}) {
		t.Fatalf("recent on-link clients = %+v", e.tcpPeers)
	}
}

type dropFirstDataDev struct {
	noopDMADev
	dropped atomic.Int32
}

func (d *dropFirstDataDev) Transmit(frame []byte) error {
	if _, ip, ok := tcpIPv4Frame(frame); ok {
		if tfrm, err := tcp.NewFrame(ip.Payload()); err == nil && len(tfrm.Payload()) > 0 {
			if d.dropped.CompareAndSwap(0, 1) {
				return nil
			}
		}
	}
	return d.noopDMADev.Transmit(frame)
}

func setupLnetoPairDrop(t *testing.T, dropServer, dropClient bool) (linkA, linkB *Link, droppedA, droppedB *atomic.Int32, cleanup func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	aToB := make(chan []byte, 256)
	bToA := make(chan []byte, 256)

	devA := &dropFirstDataDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x01}, in: bToA, out: aToB}}}
	devB := &dropFirstDataDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x02}, in: aToB, out: bToA}}}
	if !dropServer {
		devA.dropped.Store(1)
	}
	if !dropClient {
		devB.dropped.Store(1)
	}

	var err error
	linkA, err = NewLink(nil, devA, "192.0.2.10/24", "02:11:22:33:44:01", "")
	if err != nil {
		t.Fatal(err)
	}
	linkB, err = NewLink(nil, devB, "192.0.2.20/24", "02:11:22:33:44:02", "")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = linkA.Start(ctx)
	}()
	go func() {
		defer wg.Done()
		_ = linkB.Start(ctx)
	}()

	return linkA, linkB, &devA.dropped, &devB.dropped, func() {
		cancel()
		wg.Wait()
	}
}

func TestHTTPServerRetransmitsDroppedResponseOnClose(t *testing.T) {
	linkServer, linkClient, droppedServer, _, cleanup := setupLnetoPairDrop(t, true, false)
	defer cleanup()

	const wantBody = `{"state":"active","development":true,"core":"fes.zx81"}`
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/development/core", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, wantBody)
	})

	srv, err := NewHTTPServer(linkServer, ServerConfig{
		Port:     8080,
		Handler:  mux,
		MaxConns: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
		_ = srv.Close()
	}()

	client, err := NewHTTPClient(linkClient, TransportConfig{
		DialTimeout:   5 * time.Second,
		ClientTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://192.0.2.10:8080/v1/development/core", bytes.NewReader([]byte("fcore")))
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do failed after dropped HTTP response: %v", err)
	}
	got, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(got) != wantBody {
		t.Fatalf("response status=%d body=%q, want 200 %q", resp.StatusCode, string(got), wantBody)
	}
	if gotDrops := droppedServer.Load(); gotDrops != 1 {
		t.Fatalf("droppedServer=%d, want 1", gotDrops)
	}
}

func TestDialTCPRetransmitsDroppedSegment(t *testing.T) {
	linkServer, linkClient, _, droppedClient, cleanup := setupLnetoPairDrop(t, false, true)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ln, err := linkServer.ListenTCP(ctx, 9094)
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer ln.Close()

	want := []byte("dial-tcp-rto-retransmit-payload")
	recvCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			errCh <- aerr
			return
		}
		defer c.Close()
		buf := make([]byte, len(want))
		if _, rerr := io.ReadFull(c, buf); rerr != nil {
			errCh <- rerr
			return
		}
		recvCh <- buf
	}()

	conn, err := linkClient.DialTCP(ctx, netip.AddrPortFrom(linkServer.Prefix().Addr(), 9094))
	if err != nil {
		t.Fatalf("DialTCP: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(want); err != nil {
		t.Fatalf("conn.Write: %v", err)
	}

	select {
	case got := <-recvCh:
		if !bytes.Equal(got, want) {
			t.Fatalf("received %q, want %q", got, want)
		}
	case aerr := <-errCh:
		t.Fatalf("server error: %v", aerr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for retransmitted DialTCP segment")
	}
	if gotDrops := droppedClient.Load(); gotDrops != 1 {
		t.Fatalf("droppedClient=%d, want 1", gotDrops)
	}
}

type dropPortFilterDev struct {
	noopDMADev
	mu      sync.Mutex
	blocked map[uint16]bool
}

func (d *dropPortFilterDev) block(port uint16) {
	d.mu.Lock()
	if d.blocked == nil {
		d.blocked = make(map[uint16]bool)
	}
	d.blocked[port] = true
	d.mu.Unlock()
}

func (d *dropPortFilterDev) Transmit(frame []byte) error {
	if _, ip, ok := tcpIPv4Frame(frame); ok {
		if tfrm, err := tcp.NewFrame(ip.Payload()); err == nil {
			d.mu.Lock()
			drop := d.blocked[tfrm.SourcePort()] || d.blocked[tfrm.DestinationPort()]
			d.mu.Unlock()
			if drop {
				return nil
			}
		}
	}
	return d.noopDMADev.Transmit(frame)
}

func TestListenerReclaimsStuckClosingSlots(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	aToB := make(chan []byte, 256)
	bToA := make(chan []byte, 256)
	devServer := &dropPortFilterDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x55, 0x01}, in: bToA, out: aToB}}}
	devClient := &dropPortFilterDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x55, 0x02}, in: aToB, out: bToA}}}

	cfgServer := gnet.DefaultLnetoStackConfig()
	cfgServer.MaxListenerConns = 2
	linkServer, err := NewLink(cfgServer, devServer, "192.0.2.10/24", "02:11:22:33:55:01", "")
	if err != nil {
		t.Fatal(err)
	}
	linkClient, err := NewLink(nil, devClient, "192.0.2.20/24", "02:11:22:33:55:02", "")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkServer.Start(ctx) }()
	go func() { defer wg.Done(); _ = linkClient.Start(ctx) }()
	defer func() {
		cancel()
		wg.Wait()
	}()

	ln, err := linkServer.ListenTCP(ctx, 9095)
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer func() { _ = ln.Close() }()

	acceptCh := make(chan net.Conn, 4)
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			acceptCh <- c
		}
	}()

	target := netip.MustParseAddrPort("192.0.2.10:9095")
	// Fill both pool slots, then drop all traffic for those two client ports so
	// server Close() leaves them stuck in FIN-WAIT-1 until ClosingTimeout reclaims them.
	for i := 0; i < 2; i++ {
		cli, derr := linkClient.DialTCP(ctx, target)
		if derr != nil {
			t.Fatalf("DialTCP(%d): %v", i, derr)
		}
		srv := <-acceptCh
		if _, werr := cli.Write([]byte("hi")); werr != nil {
			t.Fatalf("cli.Write(%d): %v", i, werr)
		}
		var b [4]byte
		if _, rerr := io.ReadFull(srv, b[:2]); rerr != nil {
			t.Fatalf("srv.Read(%d): %v", i, rerr)
		}
		cport := uint16(cli.LocalAddr().(*net.TCPAddr).Port)
		devClient.block(cport)
		devServer.block(cport)
		_ = srv.Close()
		_ = cli.Close()
	}

	// Wait for ClosingTimeout (~2s) + periodic reclamation sweep to free a slot.
	dialCtx, dialCancel := context.WithTimeout(ctx, 6*time.Second)
	defer dialCancel()
	var cli3 net.Conn
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		attemptCtx, attemptCancel := context.WithTimeout(dialCtx, 500*time.Millisecond)
		c, derr := linkClient.DialTCP(attemptCtx, target)
		attemptCancel()
		if derr == nil {
			cli3 = c
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if cli3 == nil {
		t.Fatal("third connection failed: stuck closing listener pool slots were not reclaimed")
	}
	defer func() { _ = cli3.Close() }()
	select {
	case srv3 := <-acceptCh:
		defer func() { _ = srv3.Close() }()
		if _, werr := cli3.Write([]byte("ok")); werr != nil {
			t.Fatalf("cli3.Write: %v", werr)
		}
		var b [4]byte
		if _, rerr := io.ReadFull(srv3, b[:2]); rerr != nil || string(b[:2]) != "ok" {
			t.Fatalf("srv3.Read = (%q, %v), want (%q, nil)", string(b[:2]), rerr, "ok")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server to accept third connection")
	}
}

func TestListenerDoesNotAbortHalfClosedActiveWrapper(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	aToB := make(chan []byte, 256)
	bToA := make(chan []byte, 256)
	devA := &dropPortFilterDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x56, 0x01}, in: bToA, out: aToB}}}
	devB := &dropPortFilterDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x56, 0x02}, in: aToB, out: bToA}}}

	linkA, err := NewLink(nil, devA, "192.0.2.10/24", "02:11:22:33:56:01", "")
	if err != nil {
		t.Fatal(err)
	}
	linkB, err := NewLink(nil, devB, "192.0.2.20/24", "02:11:22:33:56:02", "")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkA.Start(ctx) }()
	go func() { defer wg.Done(); _ = linkB.Start(ctx) }()
	defer func() {
		cancel()
		wg.Wait()
	}()

	ln, err := linkB.ListenTCP(ctx, 9096)
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srvCh := make(chan net.Conn, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr == nil {
			srvCh <- c
		}
	}()

	cli, err := linkA.DialTCP(ctx, netip.MustParseAddrPort("192.0.2.20:9096"))
	if err != nil {
		t.Fatalf("DialTCP: %v", err)
	}
	srv := <-srvCh
	defer func() { _ = srv.Close() }()

	if _, err := cli.Write([]byte("req")); err != nil {
		t.Fatalf("cli.Write: %v", err)
	}
	var req [3]byte
	if _, err := io.ReadFull(srv, req[:]); err != nil {
		t.Fatalf("srv.Read: %v", err)
	}

	// Verify active ESTABLISHED wrapper is never aborted by checkTimeouts.
	wrapped := ln.(*lnetoListener)
	linkB.engine.mu.Lock()
	abortedEst := wrapped.pool.checkTimeouts(linkB.engine.nanotime()+int64(10*time.Second), lnetoEstablishedTO, lnetoClosingTO)
	linkB.engine.mu.Unlock()
	if abortedEst {
		t.Fatal("checkTimeouts aborted an active established wrapper")
	}
	if _, err := srv.Write([]byte("resp")); err != nil {
		t.Fatalf("srv.Write after established checkTimeouts: %v", err)
	}
	var resp [4]byte
	if _, err := io.ReadFull(cli, resp[:]); err != nil || string(resp[:]) != "resp" {
		t.Fatalf("cli.Read = (%q, %v), want (%q, nil)", string(resp[:]), err, "resp")
	}

	// Block client->server ACKs after cli.Close() so server stays in a closing
	// state (CLOSE-WAIT / LAST-ACK) while its wrapper is still open; verify
	// checkTimeouts still refuses to abort it until wrapper.Close() runs.
	cport := uint16(cli.LocalAddr().(*net.TCPAddr).Port)
	devB.block(cport)
	if err := cli.Close(); err != nil {
		t.Fatalf("cli.Close: %v", err)
	}
	raw := srv.(*lnetoConn).LnetoConn()
	deadline := time.Now().Add(2 * time.Second)
	for raw.State() == tcp.StateEstablished && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if raw.State() != tcp.StateCloseWait && raw.State() != tcp.StateLastAck {
		t.Fatalf("server conn state = %s, want CLOSE-WAIT or LAST-ACK", raw.State())
	}

	linkB.engine.mu.Lock()
	abortedClosing := wrapped.pool.checkTimeouts(linkB.engine.nanotime()+int64(10*time.Second), lnetoEstablishedTO, lnetoClosingTO)
	linkB.engine.mu.Unlock()
	if abortedClosing {
		t.Fatalf("checkTimeouts aborted an active wrapper in %s", raw.State())
	}
}

func TestListenerReclaimsStuckPreestablishedSlot(t *testing.T) {
	linkA, linkB, _, cleanup := setupLnetoPair(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ln, err := linkB.ListenTCP(ctx, 9097)
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer func() { _ = ln.Close() }()
	_ = linkA

	wrapped := ln.(*lnetoListener)
	conn, _, iss := wrapped.pool.GetTCP()
	if conn == nil {
		t.Fatal("GetTCP returned nil")
	}
	if err := conn.OpenListen(9097, iss); err != nil {
		t.Fatalf("OpenListen: %v", err)
	}
	now := linkB.engine.nanotime()
	if wrapped.pool.checkTimeouts(now+int64(lnetoEstablishedTO/2), lnetoEstablishedTO, lnetoClosingTO) {
		t.Fatal("checkTimeouts aborted pre-established slot before EstablishedTimeout")
	}
	if !wrapped.pool.checkTimeouts(now+int64(lnetoEstablishedTO+time.Second), lnetoEstablishedTO, lnetoClosingTO) {
		t.Fatal("checkTimeouts did not abort pre-established slot after EstablishedTimeout")
	}
	wrapped.pool.PutTCP(conn)
	if got := wrapped.pool.inner.NumberOfAcquired(); got != 0 {
		t.Fatalf("NumberOfAcquired = %d, want 0", got)
	}
}

func TestInterfaceLnetoConfigUsesMaxUnscaledTCPWindow(t *testing.T) {
	cfg := interfaceLnetoConfig()
	if cfg.TCPBufferSize != fesosTCPBufSize {
		t.Fatalf("TCPBufferSize = %d, want %d", cfg.TCPBufferSize, fesosTCPBufSize)
	}
	if cfg.TCPBufferSize > 65535 || cfg.TCPBufferSize%(gnet.MTU-40) != 0 {
		t.Fatalf("TCPBufferSize = %d is not a multiple of MSS fitting in 16-bit unscaled window", cfg.TCPBufferSize)
	}
	if cfg.TCPQueueSize != fesosTCPQueueLen {
		t.Fatalf("TCPQueueSize = %d, want %d", cfg.TCPQueueSize, fesosTCPQueueLen)
	}
	engine := newLnetoEngine(cfg)
	if engine.tcpBufSize != fesosTCPBufSize || engine.tcpQueueSize != fesosTCPQueueLen {
		t.Fatalf("newLnetoEngine got buf=%d queue=%d, want %d/%d", engine.tcpBufSize, engine.tcpQueueSize, fesosTCPBufSize, fesosTCPQueueLen)
	}
}
