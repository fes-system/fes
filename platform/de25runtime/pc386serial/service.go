// SPDX-License-Identifier: GPL-3.0-or-later

package pc386serial

import (
	"context"
	"errors"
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
	peerWriteDeadline   = 20 * time.Millisecond
	peerReadChunkBytes  = 2048
	peerRxQueueChunks   = 4
	maxBufferBytes      = 64 * 1024
	reconnectDelay      = 2 * time.Second
)

var (
	nextGeneration atomic.Uint32
	nextPeerID     atomic.Uint64
)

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
	id   uint64
	conn net.Conn
	err  error
}

// peerSession owns one TCP connection's isolated reader goroutine and channels.
// Keeping channels per-connection prevents stale events from a replaced peer
// from affecting a newly installed peer, and lets the worker leave rxCh unread
// whenever guestRxBuf is full so TCP receive backpressure propagates cleanly.
type peerSession struct {
	id    uint64
	conn  net.Conn
	stop  chan struct{}
	rxCh  chan []byte
	errCh chan struct{}
	once  sync.Once
}

func newPeerSession(conn net.Conn) *peerSession {
	return &peerSession{
		id:    nextPeerID.Add(1),
		conn:  conn,
		stop:  make(chan struct{}),
		rxCh:  make(chan []byte, peerRxQueueChunks),
		errCh: make(chan struct{}, 1),
	}
}

func (p *peerSession) close() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		close(p.stop)
		_ = p.conn.Close()
	})
}

// Service bridges a fes.fabric.pc386-serial HPS DDR window to either a virtual
// Hayes AT modem or raw TCP null-modem peer.
type Service struct {
	mem       hpswindow.Memory
	transport Transport

	mu         sync.Mutex
	running    bool
	cfg        protocol.SerialSettings
	window     Window
	modem      *HayesModem
	listener   net.Listener
	boundPort  uint16
	stats      Stats
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup

	// Active/pending peer state guarded by peerMu so Stop() never blocks on writes.
	peerMu      sync.Mutex
	active      *peerSession
	pending     *peerSession
	acceptCh    chan net.Conn
	dialCh      chan dialOutcome
	dialCancel  context.CancelFunc
	dialID      uint64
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

	s.peerMu.Lock()
	s.active = nil
	s.pending = nil
	s.dialCancel = nil
	s.dialID = 0
	s.connecting = false
	s.peerMu.Unlock()

	s.acceptCh = make(chan net.Conn, 4)
	s.dialCh = make(chan dialOutcome, 1)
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
	s.closeActiveAndPending()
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
	connected := s.active != nil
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

func (s *Service) startPeerReader(ctx context.Context, p *peerSession) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var buf [peerReadChunkBytes]byte
		for {
			n, err := p.conn.Read(buf[:])
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case p.rxCh <- cp:
				case <-p.stop:
					return
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case p.errCh <- struct{}{}:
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
	id := nextPeerID.Add(1)
	s.dialCancel = dcancel
	s.dialID = id
	s.connecting = true
	s.peerMu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer dcancel()
		conn, err := s.transport.DialTCP(dctx, host, port)
		select {
		case s.dialCh <- dialOutcome{id: id, conn: conn, err: err}:
		case <-ctx.Done():
			if conn != nil {
				_ = conn.Close()
			}
		}
	}()
}

func (s *Service) closeActiveAndPending() {
	s.peerMu.Lock()
	active := s.active
	pending := s.pending
	dcancel := s.dialCancel
	s.active = nil
	s.pending = nil
	s.dialCancel = nil
	s.dialID = 0
	s.connecting = false
	s.peerMu.Unlock()

	if dcancel != nil {
		dcancel()
	}
	active.close()
	pending.close()
}

func (s *Service) closeActive() {
	s.peerMu.Lock()
	active := s.active
	dcancel := s.dialCancel
	s.active = nil
	s.dialCancel = nil
	s.dialID = 0
	s.connecting = false
	s.peerMu.Unlock()

	if dcancel != nil {
		dcancel()
	}
	active.close()
}

func (s *Service) closePending() {
	s.peerMu.Lock()
	pending := s.pending
	s.pending = nil
	s.peerMu.Unlock()
	pending.close()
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
	// Caller checks capacity before pulling from peer rxCh so TCP data is
	// backpressured instead of discarded; modem-generated replies still stay
	// bounded to maxBufferBytes.
	avail := maxBufferBytes - len(s.guestRxBuf)
	if avail <= 0 {
		return
	}
	if len(data) > avail {
		data = data[:avail]
	}
	s.guestRxBuf = append(s.guestRxBuf, data...)
}

func (s *Service) applyModemActions(ctx context.Context, actions *ModemActions) {
	s.queueGuestRx(actions.GuestRx)
	s.queuePeerTx(actions.PeerTx)
	if actions.Hangup {
		s.closeActiveAndPending()
		s.peerTxBuf = s.peerTxBuf[:0]
	}
	if actions.Answer {
		s.peerMu.Lock()
		if s.pending != nil {
			s.active = s.pending
			s.pending = nil
		}
		s.peerMu.Unlock()
	}
	if actions.Dial {
		s.closeActiveAndPending()
		s.beginDial(ctx, actions.DialHost, actions.DialPort)
	}
}

func (s *Service) handleActiveDisconnect(mode string, now time.Time, nowMs uint64) {
	s.closeActive()
	if mode == "modem" {
		var act ModemActions
		s.modem.OnDisconnected(nowMs, &act)
		s.queueGuestRx(act.GuestRx)
		s.queuePeerTx(act.PeerTx)
		s.peerTxBuf = s.peerTxBuf[:0]
	} else if mode == "tcp_client" {
		s.nextDialAt = now.Add(reconnectDelay)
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

		// Handle completed outbound dials (ignoring stale cancelled dials).
		select {
		case out := <-s.dialCh:
			s.peerMu.Lock()
			matches := s.dialID == out.id
			if matches {
				s.connecting = false
				s.dialID = 0
				s.dialCancel = nil
			}
			s.peerMu.Unlock()
			if !matches {
				if out.conn != nil {
					_ = out.conn.Close()
				}
			} else if out.err == nil && out.conn != nil {
				ps := newPeerSession(out.conn)
				s.peerMu.Lock()
				s.active = ps
				s.peerMu.Unlock()
				s.startPeerReader(ctx, ps)
				if mode == "modem" {
					var act ModemActions
					s.modem.OnConnected(nowMs, &act)
					s.applyModemActions(ctx, &act)
				}
			} else if mode == "modem" {
				var act ModemActions
				s.modem.OnDisconnected(nowMs, &act)
				s.applyModemActions(ctx, &act)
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
				busy := s.active != nil || s.pending != nil || s.connecting
				s.peerMu.Unlock()
				if busy {
					_ = conn.Close()
				} else {
					ps := newPeerSession(conn)
					s.peerMu.Lock()
					s.pending = ps
					s.peerMu.Unlock()
					// Start monitoring immediately so caller disconnects clear
					// pending/RING state without waiting for ATA.
					s.startPeerReader(ctx, ps)
					var act ModemActions
					s.modem.OnIncomingCall(nowMs, &act)
					s.applyModemActions(ctx, &act)
				}
			} else {
				s.closeActive()
				ps := newPeerSession(conn)
				s.peerMu.Lock()
				s.active = ps
				s.peerMu.Unlock()
				s.startPeerReader(ctx, ps)
			}
		default:
		}

		// Auto-reconnect in tcp_client mode.
		if mode == "tcp_client" {
			s.peerMu.Lock()
			needDial := s.active == nil && !s.connecting
			s.peerMu.Unlock()
			if needDial && (s.nextDialAt.IsZero() || !now.Before(s.nextDialAt)) {
				s.beginDial(ctx, s.clientHost, s.clientPort)
			}
		}

		// Detect disconnect of an unanswered incoming modem call.
		s.peerMu.Lock()
		pending := s.pending
		s.peerMu.Unlock()
		if pending != nil {
			select {
			case <-pending.errCh:
				s.closePending()
				if mode == "modem" && s.modem.State() == StateRinging {
					var act ModemActions
					s.modem.OnDisconnected(nowMs, &act)
					s.applyModemActions(ctx, &act)
				}
			default:
			}
		}

		// Drain active peer reads ONLY while guestRxBuf has room for a full
		// reader chunk, so excess data stays in the kernel TCP receive buffer
		// (real backpressure, zero silently discarded bytes).
		s.peerMu.Lock()
		active := s.active
		s.peerMu.Unlock()
		if active != nil {
			for maxBufferBytes-len(s.guestRxBuf) >= peerReadChunkBytes {
				select {
				case chunk := <-active.rxCh:
					if mode == "modem" {
						var act ModemActions
						s.modem.OnPeerRx(chunk, nowMs, &act)
						s.applyModemActions(ctx, &act)
					} else {
						s.queueGuestRx(chunk)
					}
				default:
					goto drainedPeerRx
				}
			}
		drainedPeerRx:
			// Check active peer disconnect only after any queued chunks are drained.
			if len(active.rxCh) == 0 {
				select {
				case <-active.errCh:
					s.handleActiveDisconnect(mode, now, nowMs)
				default:
				}
			}
		}

		// Poll guest TX ring and update modem DTR transitions.
		n, dtr, _, _, genAcked := s.window.PollTx(scratch[:])
		if mode == "modem" {
			if genAcked && (!s.haveDTR || dtr != s.lastDTR) {
				s.haveDTR = true
				s.lastDTR = dtr
				var act ModemActions
				s.modem.OnDtrChanged(dtr, nowMs, &act)
				s.applyModemActions(ctx, &act)
			}
			if n > 0 {
				var act ModemActions
				s.modem.OnGuestTx(scratch[:n], nowMs, &act)
				s.applyModemActions(ctx, &act)
			}
			var act ModemActions
			s.modem.Tick(nowMs, &act)
			s.applyModemActions(ctx, &act)
			cts, dsr, ri, dcd := s.modem.ModemLines()
			s.window.SetModemLines(cts, dsr, ri, dcd)
		} else {
			if n > 0 {
				s.queuePeerTx(scratch[:n])
			}
			s.peerMu.Lock()
			connected := s.active != nil
			s.peerMu.Unlock()
			s.window.SetModemLines(true, true, false, connected)
		}

		// Flush queued guest RX.
		if len(s.guestRxBuf) > 0 {
			pushed := s.window.PushRx(s.guestRxBuf)
			if pushed > 0 {
				s.guestRxBuf = append(s.guestRxBuf[:0], s.guestRxBuf[pushed:]...)
			}
		}

		// Snapshot any pending peer write so peer.Write runs outside s.mu with
		// a bounded write deadline — Stop()/Stats()/Running() never block on
		// a stalled TCP peer.
		var writePeer *peerSession
		var writeCopy []byte
		s.peerMu.Lock()
		active = s.active
		s.peerMu.Unlock()
		if active != nil && len(s.peerTxBuf) > 0 {
			writePeer = active
			writeCopy = make([]byte, len(s.peerTxBuf))
			copy(writeCopy, s.peerTxBuf)
		}

		s.refreshStatsLocked()
		s.mu.Unlock()

		if writePeer != nil {
			_ = writePeer.conn.SetWriteDeadline(time.Now().Add(peerWriteDeadline))
			written, err := writePeer.conn.Write(writeCopy)
			var netErr net.Error
			isTimeout := errors.As(err, &netErr) && netErr.Timeout()

			s.mu.Lock()
			s.peerMu.Lock()
			stillSame := s.active != nil && s.active.id == writePeer.id
			s.peerMu.Unlock()
			if stillSame {
				if written > 0 {
					if written >= len(s.peerTxBuf) {
						s.peerTxBuf = s.peerTxBuf[:0]
					} else {
						s.peerTxBuf = append(s.peerTxBuf[:0], s.peerTxBuf[written:]...)
					}
				}
				if err != nil && !isTimeout {
					s.handleActiveDisconnect(mode, time.Now(), uint64(time.Now().UnixMilli()))
				}
				s.refreshStatsLocked()
			}
			s.mu.Unlock()
		}
	}
}
