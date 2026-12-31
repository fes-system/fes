// SPDX-License-Identifier: GPL-3.0-or-later

package pc386serial

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	serviceTickInterval = time.Millisecond
	dialTimeout         = 5 * time.Second
	maxBufferBytes      = 64 * 1024
	reconnectDelay      = 2 * time.Second
)

var nextGeneration atomic.Uint32

func allocGeneration() uint16 {
	for {
		v := uint16(nextGeneration.Add(1))
		if v != 0 {
			return v
		}
	}
}

// Transport abstracts TCP dialing and listening for Service (pure stdlib net by default).
type Transport interface {
	DialTCP(ctx context.Context, host string, port uint16) (net.Conn, error)
	ListenTCP(port uint16) (net.Listener, error)
}

// StdTransport implements Transport using Go's standard net package.
type StdTransport struct{}

// DialTCP dials host:port over TCP with a bounded timeout.
func (StdTransport) DialTCP(ctx context.Context, host string, port uint16) (net.Conn, error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	return dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
}

// ListenTCP opens a TCP listener on :port (port 0 chooses an ephemeral port).
func (StdTransport) ListenTCP(port uint16) (net.Listener, error) {
	return net.Listen("tcp", fmt.Sprintf(":%d", port))
}

type dialOutcome struct {
	conn net.Conn
	err  error
}

// Service bridges a fes.fabric.pc386-serial HPS DDR window to either a virtual
// Hayes AT modem or raw TCP null-modem peer.
type Service struct {
	mem       hpswindow.Memory
	transport Transport

	mu        sync.Mutex
	running   bool
	cfg       protocol.SerialSettings
	window    Window
	modem     *HayesModem
	listener  net.Listener
	boundPort uint16
	stats     Stats
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup

	// Active peer connection state (owned by worker goroutine under peerMu for safe Stop).
	peerMu      sync.Mutex
	peer        net.Conn
	pendingConn net.Conn
	peerRxCh    chan []byte
	peerErrCh   chan struct{}
	acceptCh    chan net.Conn
	dialCh      chan dialOutcome
	dialCancel  context.CancelFunc
	connecting  bool
	nextDialAt  time.Time
	clientHost  string
	clientPort  uint16
	haveDTR     bool
	lastDTR     bool
	peerTxBuf   []byte
	guestRxBuf  []byte
}

// NewService constructs a Service backed by mem and transport (defaulting to StdTransport).
func NewService(mem hpswindow.Memory, transport Transport) *Service {
	if transport == nil {
		transport = StdTransport{}
	}
	return &Service{
		mem:       mem,
		transport: transport,
		modem:     NewHayesModem(),
		stats:     Stats{State: "off"},
	}
}

// Start validates cfg and starts the serial bridge worker unless cfg.Mode == "off".
func (s *Service) Start(cfg protocol.SerialSettings) error {
	norm, err := cfg.Normalized()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if norm.Mode == "off" {
		return nil
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return ErrAlreadyRunning
	}
	if s.mem == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: nil HPS window memory", ErrInvalidRegion)
	}
	region, err := s.mem.Slice(uint64(cg.FesPc386SerialWindowOffset), uint64(RequiredRegionBytes))
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %v", ErrInvalidRegion, err)
	}

	var ln net.Listener
	var boundPort uint16
	if norm.Mode == "tcp_listen" || (norm.Mode == "modem" && norm.ListenPort > 0) {
		ln, err = s.transport.ListenTCP(norm.ListenPort)
		if err != nil {
			s.mu.Unlock()
			return fmt.Errorf("pc386serial: listen port %d: %w", norm.ListenPort, err)
		}
		if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
			boundPort = uint16(tcpAddr.Port)
		} else {
			boundPort = norm.ListenPort
		}
	}

	gen := allocGeneration()
	cts, dsr, ri, dcd := true, true, false, false
	s.modem.Reset(uint64(time.Now().UnixMilli()))
	if norm.Mode == "modem" {
		cts, dsr, ri, dcd = s.modem.ModemLines()
	} else {
		dcd = false
	}

	if err := s.window.Init(region, s.mem.Barrier, gen, norm.TurboBaud, cts, dsr, ri, dcd); err != nil {
		if ln != nil {
			_ = ln.Close()
		}
		s.mu.Unlock()
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.cfg = norm
	s.listener = ln
	s.boundPort = boundPort
	s.ctx = ctx
	s.cancel = cancel
	s.running = true
	s.peer = nil
	s.pendingConn = nil
	s.peerRxCh = make(chan []byte, 64)
	s.peerErrCh = make(chan struct{}, 1)
	s.acceptCh = make(chan net.Conn, 4)
	s.dialCh = make(chan dialOutcome, 1)
	s.connecting = false
	s.nextDialAt = time.Time{}
	s.haveDTR = false
	s.lastDTR = false
	s.peerTxBuf = s.peerTxBuf[:0]
	s.guestRxBuf = s.guestRxBuf[:0]

	if norm.Mode == "tcp_client" {
		host, port, _ := ParseHostPort(norm.Remote, 0)
		s.clientHost = host
		s.clientPort = port
	} else {
		s.clientHost = ""
		s.clientPort = 0
	}
	s.refreshStatsLocked()

	if ln != nil {
		s.wg.Add(1)
		go s.acceptLoop(ctx, ln)
	}
	s.wg.Add(1)
	go s.workerLoop(ctx)
	s.mu.Unlock()
	return nil
}

// Stop stops the worker, closes listener/peer connections, and disables HostCtl.
func (s *Service) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	cancel := s.cancel
	ln := s.listener
	s.listener = nil
	s.running = false
	s.mu.Unlock()

	cancel()
	if ln != nil {
		_ = ln.Close()
	}
	s.closePeerAndPending()
	s.wg.Wait()

	s.mu.Lock()
	s.window.Shutdown()
	s.boundPort = 0
	s.stats = Stats{State: "off"}
	s.mu.Unlock()
}

// Running reports whether the service worker is currently active.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// BoundListenPort returns the active TCP listener port (or 0 if not listening).
func (s *Service) BoundListenPort() uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boundPort
}

// Stats returns a snapshot of the service statistics.
func (s *Service) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *Service) refreshStatsLocked() {
	st := s.window.Stats()
	s.peerMu.Lock()
	connected := s.peer != nil
	s.peerMu.Unlock()
	st.Connected = connected
	if s.cfg.Mode == "modem" {
		st.State = s.modem.State().String()
	} else if connected {
		st.State = "connected"
	} else if s.cfg.Mode == "tcp_listen" {
		st.State = "listening"
	} else {
		st.State = "connecting"
	}
	s.stats = st
}

func (s *Service) acceptLoop(ctx context.Context, ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case s.acceptCh <- conn:
		case <-ctx.Done():
			_ = conn.Close()
			return
		}
	}
}

func (s *Service) startPeerReader(ctx context.Context, conn net.Conn) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var buf [2048]byte
		for {
			n, err := conn.Read(buf[:])
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case s.peerRxCh <- cp:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case s.peerErrCh <- struct{}{}:
				default:
				}
				return
			}
		}
	}()
}

func (s *Service) beginDial(ctx context.Context, host string, port uint16) {
	s.peerMu.Lock()
	if s.dialCancel != nil {
		s.dialCancel()
	}
	dctx, dcancel := context.WithTimeout(ctx, dialTimeout)
	s.dialCancel = dcancel
	s.connecting = true
	s.peerMu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer dcancel()
		conn, err := s.transport.DialTCP(dctx, host, port)
		select {
		case s.dialCh <- dialOutcome{conn: conn, err: err}:
		case <-ctx.Done():
			if conn != nil {
				_ = conn.Close()
			}
		}
	}()
}

func (s *Service) closePeerAndPending() {
	s.peerMu.Lock()
	peer := s.peer
	pending := s.pendingConn
	dcancel := s.dialCancel
	s.peer = nil
	s.pendingConn = nil
	s.dialCancel = nil
	s.connecting = false
	s.peerMu.Unlock()

	if dcancel != nil {
		dcancel()
	}
	if peer != nil {
		_ = peer.Close()
	}
	if pending != nil {
		_ = pending.Close()
	}
}

func (s *Service) closePeer() {
	s.peerMu.Lock()
	peer := s.peer
	dcancel := s.dialCancel
	s.peer = nil
	s.dialCancel = nil
	s.connecting = false
	s.peerMu.Unlock()

	if dcancel != nil {
		dcancel()
	}
	if peer != nil {
		_ = peer.Close()
	}
}

func (s *Service) queuePeerTx(data []byte) {
	if len(data) == 0 {
		return
	}
	avail := maxBufferBytes - len(s.peerTxBuf)
	if avail <= 0 {
		return
	}
	if len(data) > avail {
		data = data[:avail]
	}
	s.peerTxBuf = append(s.peerTxBuf, data...)
}

func (s *Service) queueGuestRx(data []byte) {
	if len(data) == 0 {
		return
	}
	avail := maxBufferBytes - len(s.guestRxBuf)
	if avail <= 0 {
		return
	}
	if len(data) > avail {
		data = data[:avail]
	}
	s.guestRxBuf = append(s.guestRxBuf, data...)
}

func (s *Service) applyModemActions(ctx context.Context, actions *ModemActions, nowMs uint64) {
	s.queueGuestRx(actions.GuestRx)
	s.queuePeerTx(actions.PeerTx)
	if actions.Hangup {
		s.closePeerAndPending()
		s.peerTxBuf = s.peerTxBuf[:0]
	}
	if actions.Answer {
		s.peerMu.Lock()
		pending := s.pendingConn
		s.pendingConn = nil
		if pending != nil {
			s.peer = pending
		}
		s.peerMu.Unlock()
		if pending != nil {
			s.startPeerReader(ctx, pending)
		}
	}
	if actions.Dial {
		s.closePeerAndPending()
		s.beginDial(ctx, actions.DialHost, actions.DialPort)
		_ = nowMs
	}
}

func (s *Service) workerLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(serviceTickInterval)
	defer ticker.Stop()

	var scratch [1024]byte
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		now := time.Now()
		nowMs := uint64(now.UnixMilli())

		s.mu.Lock()
		mode := s.cfg.Mode

		// Handle completed outbound dials.
		select {
		case out := <-s.dialCh:
			s.peerMu.Lock()
			s.connecting = false
			s.peerMu.Unlock()
			if out.err == nil && out.conn != nil {
				s.peerMu.Lock()
				s.peer = out.conn
				s.peerMu.Unlock()
				s.startPeerReader(ctx, out.conn)
				if mode == "modem" {
					var act ModemActions
					s.modem.OnConnected(nowMs, &act)
					s.applyModemActions(ctx, &act, nowMs)
				}
			} else if mode == "modem" {
				var act ModemActions
				s.modem.OnDisconnected(nowMs, &act)
				s.applyModemActions(ctx, &act, nowMs)
			} else if mode == "tcp_client" {
				s.nextDialAt = now.Add(reconnectDelay)
			}
		default:
		}

		// Handle incoming listener connections.
		select {
		case conn := <-s.acceptCh:
			if mode == "modem" {
				s.peerMu.Lock()
				busy := s.peer != nil || s.pendingConn != nil || s.connecting
				if !busy {
					s.pendingConn = conn
				}
				s.peerMu.Unlock()
				if busy {
					_ = conn.Close()
				} else {
					var act ModemActions
					s.modem.OnIncomingCall(nowMs, &act)
					s.applyModemActions(ctx, &act, nowMs)
				}
			} else {
				s.closePeer()
				s.peerMu.Lock()
				s.peer = conn
				s.peerMu.Unlock()
				s.startPeerReader(ctx, conn)
			}
		default:
		}

		// Auto-reconnect in tcp_client mode.
		if mode == "tcp_client" {
			s.peerMu.Lock()
			needDial := s.peer == nil && !s.connecting
			s.peerMu.Unlock()
			if needDial && (s.nextDialAt.IsZero() || !now.Before(s.nextDialAt)) {
				s.beginDial(ctx, s.clientHost, s.clientPort)
			}
		}

		// Drain peer reads.
		for {
			select {
			case chunk := <-s.peerRxCh:
				if mode == "modem" {
					var act ModemActions
					s.modem.OnPeerRx(chunk, nowMs, &act)
					s.applyModemActions(ctx, &act, nowMs)
				} else {
					s.queueGuestRx(chunk)
				}
			default:
				goto drainedPeerRx
			}
		}
	drainedPeerRx:

		// Handle peer disconnects.
		select {
		case <-s.peerErrCh:
			s.closePeer()
			if mode == "modem" {
				var act ModemActions
				s.modem.OnDisconnected(nowMs, &act)
				s.applyModemActions(ctx, &act, nowMs)
			} else if mode == "tcp_client" {
				s.nextDialAt = now.Add(reconnectDelay)
			}
		default:
		}

		// Poll guest TX ring and update modem DTR transitions.
		n, dtr, _, _, genAcked := s.window.PollTx(scratch[:])
		if mode == "modem" {
			if genAcked && (!s.haveDTR || dtr != s.lastDTR) {
				s.haveDTR = true
				s.lastDTR = dtr
				var act ModemActions
				s.modem.OnDtrChanged(dtr, nowMs, &act)
				s.applyModemActions(ctx, &act, nowMs)
			}
			if n > 0 {
				var act ModemActions
				s.modem.OnGuestTx(scratch[:n], nowMs, &act)
				s.applyModemActions(ctx, &act, nowMs)
			}
			var act ModemActions
			s.modem.Tick(nowMs, &act)
			s.applyModemActions(ctx, &act, nowMs)
			cts, dsr, ri, dcd := s.modem.ModemLines()
			s.window.SetModemLines(cts, dsr, ri, dcd)
		} else {
			if n > 0 {
				s.queuePeerTx(scratch[:n])
			}
			s.peerMu.Lock()
			connected := s.peer != nil
			s.peerMu.Unlock()
			s.window.SetModemLines(true, true, false, connected)
		}

		// Flush queued peer TX.
		s.peerMu.Lock()
		peer := s.peer
		s.peerMu.Unlock()
		if peer != nil && len(s.peerTxBuf) > 0 {
			written, err := peer.Write(s.peerTxBuf)
			if written > 0 {
				s.peerTxBuf = append(s.peerTxBuf[:0], s.peerTxBuf[written:]...)
			}
			if err != nil {
				s.closePeer()
				if mode == "modem" {
					var act ModemActions
					s.modem.OnDisconnected(nowMs, &act)
					s.applyModemActions(ctx, &act, nowMs)
				}
			}
		}

		// Flush queued guest RX.
		if len(s.guestRxBuf) > 0 {
			pushed := s.window.PushRx(s.guestRxBuf)
			if pushed > 0 {
				s.guestRxBuf = append(s.guestRxBuf[:0], s.guestRxBuf[pushed:]...)
			}
		}

		s.refreshStatsLocked()
		s.mu.Unlock()
	}
}
