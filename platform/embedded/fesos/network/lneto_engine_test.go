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

type dropFINDev struct {
	noopDMADev
	droppedFIN atomic.Int32
}

func (d *dropFINDev) Transmit(frame []byte) error {
	if _, ip, ok := tcpIPv4Frame(frame); ok {
		if tfrm, err := tcp.NewFrame(ip.Payload()); err == nil {
			_, flags := tfrm.OffsetAndFlags()
			if flags.HasAny(tcp.FlagFIN) {
				d.droppedFIN.Add(1)
				return nil
			}
		}
	}
	return d.noopDMADev.Transmit(frame)
}

func TestListenerReclaimsStuckClosingPoolSlots(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	aToB := make(chan []byte, 256)
	bToA := make(chan []byte, 256)
	devServer := &dropFINDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x55, 0x01}, in: bToA, out: aToB}}}
	devClient := &dropFINDev{noopDMADev: noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x55, 0x02}, in: aToB, out: bToA}}}

	const poolSize = 4
	cfgServer := gnet.DefaultLnetoStackConfig()
	cfgServer.MaxListenerConns = poolSize
	cfgClient := gnet.DefaultLnetoStackConfig()
	cfgClient.MaxActiveTCPPorts = 16

	linkServer, err := NewLink(cfgServer, devServer, "192.0.2.10/24", "02:11:22:33:55:01", "")
	if err != nil {
		t.Fatalf("NewLink(server): %v", err)
	}
	linkClient, err := NewLink(cfgClient, devClient, "192.0.2.20/24", "02:11:22:33:55:02", "")
	if err != nil {
		t.Fatalf("NewLink(client): %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkServer.Start(ctx) }()
	go func() { defer wg.Done(); _ = linkClient.Start(ctx) }()
	defer func() {
		cancel()
		wg.Wait()
	}()

	const wantBody = `{"ok":true}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, wantBody)
	})

	srv, err := NewHTTPServer(linkServer, ServerConfig{
		Port:     8182,
		Handler:  mux,
		MaxConns: poolSize,
	})
	if err != nil {
		t.Fatalf("NewHTTPServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		_ = srv.Close()
	}()

	serverPool := func() *pinnedTCPPool {
		linkServer.engine.mu.Lock()
		defer linkServer.engine.mu.Unlock()
		for _, pool := range linkServer.engine.pools {
			return pool
		}
		return nil
	}()
	if serverPool == nil {
		t.Fatal("expected listener pool registered in lnetoEngine.pools")
	}

	client, err := NewHTTPClient(linkClient, TransportConfig{
		DialTimeout:   3 * time.Second,
		ClientTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	doHealth := func() error {
		reqCtx, reqCancel := context.WithTimeout(ctx, 3*time.Second)
		defer reqCancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://192.0.2.10:8182/health", nil)
		if err != nil {
			return err
		}
		req.Close = true
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK || string(got) != wantBody {
			t.Fatalf("unexpected response status=%d body=%q", resp.StatusCode, string(got))
		}
		return nil
	}

	// Fill all pool slots with connections whose FINs are dropped so they sit in closing state.
	for i := 0; i < poolSize; i++ {
		if err := doHealth(); err != nil {
			t.Fatalf("initial wave req %d failed: %v", i, err)
		}
	}
	waitFIN := time.Now().Add(2 * time.Second)
	for devServer.droppedFIN.Load() < poolSize && time.Now().Before(waitFIN) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := devServer.droppedFIN.Load(); got < poolSize {
		t.Fatalf("droppedServerFIN=%d, want >= %d", got, poolSize)
	}

	// Wait for CheckTimeouts() to abort and reclaim the stuck closing slots, then send a second wave.
	var fifthErr error
	reclaimDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(reclaimDeadline) {
		fifthErr = doHealth()
		if fifthErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if fifthErr != nil {
		t.Fatalf("5th request never succeeded after closing timeout: %v (acquired=%d)", fifthErr, serverPool.inner.NumberOfAcquired())
	}
	for i := 1; i < poolSize; i++ {
		if err := doHealth(); err != nil {
			t.Fatalf("second wave req %d failed: %v (acquired=%d)", i, err, serverPool.inner.NumberOfAcquired())
		}
	}

	// Confirm the pool drains back to zero acquired slots after the second wave times out.
	drainDeadline := time.Now().Add(5 * time.Second)
	for serverPool.inner.NumberOfAcquired() != 0 && time.Now().Before(drainDeadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if got := serverPool.inner.NumberOfAcquired(); got != 0 {
		t.Fatalf("serverPool NumberOfAcquired = %d, want 0 after closing timeout", got)
	}
}

func TestListenerHandlesManySequentialHTTPConns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	aToB := make(chan []byte, 256)
	bToA := make(chan []byte, 256)
	devServer := noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x56, 0x01}, in: bToA, out: aToB}}
	devClient := noopDMADev{memWireDev{mac: [6]byte{0x02, 0x11, 0x22, 0x33, 0x56, 0x02}, in: aToB, out: bToA}}

	const poolSize = 4
	cfgServer := gnet.DefaultLnetoStackConfig()
	cfgServer.MaxListenerConns = poolSize

	linkServer, err := NewLink(cfgServer, devServer, "192.0.2.10/24", "02:11:22:33:56:01", "")
	if err != nil {
		t.Fatalf("NewLink(server): %v", err)
	}
	linkClient, err := NewLink(nil, devClient, "192.0.2.20/24", "02:11:22:33:56:02", "")
	if err != nil {
		t.Fatalf("NewLink(client): %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkServer.Start(ctx) }()
	go func() { defer wg.Done(); _ = linkClient.Start(ctx) }()
	defer func() {
		cancel()
		wg.Wait()
	}()

	const wantBody = `{"status":"idle"}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, wantBody)
	})

	srv, err := NewHTTPServer(linkServer, ServerConfig{
		Port:     8182,
		Handler:  mux,
		MaxConns: poolSize,
	})
	if err != nil {
		t.Fatalf("NewHTTPServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}

	serverPool := func() *pinnedTCPPool {
		linkServer.engine.mu.Lock()
		defer linkServer.engine.mu.Unlock()
		for _, pool := range linkServer.engine.pools {
			return pool
		}
		return nil
	}()
	if serverPool == nil {
		t.Fatal("expected listener pool registered in lnetoEngine.pools")
	}

	client, err := NewHTTPClient(linkClient, TransportConfig{
		DialTimeout:   3 * time.Second,
		ClientTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	for i := 0; i < 40; i++ {
		reqCtx, reqCancel := context.WithTimeout(ctx, 3*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://192.0.2.10:8182/status", nil)
		if err != nil {
			reqCancel()
			t.Fatalf("req %d NewRequest: %v", i, err)
		}
		req.Close = true
		resp, err := client.Do(req)
		if err != nil {
			reqCancel()
			t.Fatalf("req %d client.Do: %v (acquired=%d)", i, err, serverPool.inner.NumberOfAcquired())
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		reqCancel()
		if err != nil || resp.StatusCode != http.StatusOK || string(got) != wantBody {
			t.Fatalf("req %d unexpected response status=%d body=%q err=%v", i, resp.StatusCode, string(got), err)
		}
	}

	deadline := time.Now().Add(3 * time.Second)
	for serverPool.inner.NumberOfAcquired() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := serverPool.inner.NumberOfAcquired(); got != 0 {
		t.Fatalf("serverPool NumberOfAcquired = %d, want 0", got)
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("srv.Close: %v", err)
	}
	linkServer.engine.mu.Lock()
	remainingPools := len(linkServer.engine.pools)
	linkServer.engine.mu.Unlock()
	if remainingPools != 0 {
		t.Fatalf("remaining registered pools after srv.Close = %d, want 0", remainingPools)
	}
}
