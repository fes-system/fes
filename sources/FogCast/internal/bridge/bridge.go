// Package bridge implements the MiSTer-side remote input listener.
package bridge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	MaxHandshakeBytes = 4096
	MaxFrameBytes     = 4096
	HeartbeatTimeout  = 750 * time.Millisecond
	MaxHandshakeConns = 16
)

type Sink interface {
	Apply(protocol.InputFrame) error
	ReleaseAll() error
	Close() error
}

// ContextSink and ContextReleaseSink let the owner cancel in-flight work and
// bound cleanup without abandoning a handler that can still touch the sink.
// A legacy sink is still drained synchronously before successor admission.
type ContextSink interface {
	ApplyContext(context.Context, protocol.InputFrame) error
}
type ContextReleaseSink interface{ ReleaseAllContext(context.Context) error }

// CloseError separates a fully drained source-release failure from other
// close failures. Only the owner may supersede Release by confirmed neutral.
type CloseError struct{ Listener, Release, Sink error }

func (e *CloseError) Error() string {
	if e == nil {
		return "bridge close failed"
	}
	if joined := errors.Join(e.Listener, e.Release, e.Sink); joined != nil {
		return joined.Error()
	}
	return "bridge close failed"
}
func (e *CloseError) Unwrap() []error { return []error{e.Listener, e.Release, e.Sink} }
func (e *CloseError) OnlyRelease() bool {
	return e != nil && e.Listener == nil && e.Release != nil && e.Sink == nil
}

// TimedTapSink applies both edges on the target and returns only after the
// release is accepted. It must attempt release even when press is uncertain.
// A receipt is sink acceptance, not proof that the guest consumed the tap.
type TimedTapSink interface {
	Tap(context.Context, protocol.InputFrame) error
}

// TimedTapChordSink adds an atomic key plus modifier tap.
type TimedTapChordSink interface {
	TapChord(context.Context, protocol.InputFrame) error
}

// errRejectedInputFrame marks validation failures that occur before a sink
// can mutate its device. The stream may reject these frames and keep serving;
// all other Apply errors are treated as possibly partial device writes.
var errRejectedInputFrame = errors.New("rejected input frame")

// ErrTapRefused marks a timed tap or chord that a sink rejected before any
// press reached the target device. The bridge replies with
// InputFlagReceiptRefused and keeps serving the stream; any other Tap error
// may have partially reached the sink and closes the stream.
var ErrTapRefused = errors.New("timed tap refused before post")

type Config struct {
	Addr             string
	Token            []byte
	Session          uint64
	Core             string
	HeartbeatTimeout time.Duration
	Logger           *slog.Logger
	OnDisconnect     func()
	Listen           func(network, address string) (net.Listener, error)
}
type Metrics struct{ Accepted, Applied, Rejected, SequenceGaps, Releases atomic.Uint64 }

func (m *Metrics) Snapshot() map[string]uint64 {
	return map[string]uint64{"accepted": m.Accepted.Load(), "applied": m.Applied.Load(), "rejected": m.Rejected.Load(), "sequence_gaps": m.SequenceGaps.Load(), "releases": m.Releases.Load()}
}

type hello struct {
	Version uint8  `json:"version"`
	Session uint64 `json:"session"`
	Core    string `json:"core"`
	Proof   string `json:"proof"`
}
type Server struct {
	cfg         Config
	sink        Sink
	ln          net.Listener
	ready       chan struct{}
	metrics     Metrics
	stopOnce    sync.Once
	closeErr    error
	wg          sync.WaitGroup
	activeMu    sync.Mutex
	active      bool
	activeConn  net.Conn
	handshakes  chan struct{}
	releaseMu   sync.Mutex
	releaseErr  error
	listenerMu  sync.Mutex
	closed      bool
	startup     chan error
	startupOnce sync.Once
}

func New(cfg Config, sink Sink) (*Server, error) {
	if len(cfg.Token) < 16 || cfg.Session == 0 || sink == nil {
		return nil, errors.New("bridge requires token, session, and sink")
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = HeartbeatTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Listen == nil {
		cfg.Listen = net.Listen
	}
	return &Server{cfg: cfg, sink: sink, ready: make(chan struct{}), startup: make(chan error, 1), handshakes: make(chan struct{}, MaxHandshakeConns)}, nil
}
func (s *Server) Ready() <-chan struct{} { return s.ready }
func (s *Server) Startup() <-chan error  { return s.startup }
func (s *Server) Addr() net.Addr {
	s.listenerMu.Lock()
	defer s.listenerMu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}
func (s *Server) Metrics() *Metrics { return &s.metrics }
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := s.cfg.Listen("tcp", s.cfg.Addr)
	if err != nil {
		s.reportStartup(err)
		return err
	}
	s.listenerMu.Lock()
	if s.closed {
		s.listenerMu.Unlock()
		_ = ln.Close()
		s.reportStartup(net.ErrClosed)
		return net.ErrClosed
	}
	s.ln = ln
	// Keep the accept loop counted before Close can wait. It may register
	// a handler after Accept returns concurrently with listener shutdown.
	s.wg.Add(1)
	defer s.wg.Done()
	s.listenerMu.Unlock()
	s.reportStartup(nil)
	go func() { <-ctx.Done(); s.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		select {
		case s.handshakes <- struct{}{}:
		default:
			_ = c.Close()
			s.metrics.Rejected.Add(1)
			continue
		}
		s.metrics.Accepted.Add(1)
		s.wg.Add(1)
		go func() { defer s.wg.Done(); defer func() { <-s.handshakes }(); s.handle(ctx, c) }()
	}
}

func (s *Server) reportStartup(err error) {
	s.startupOnce.Do(func() {
		s.startup <- err
		close(s.startup)
		if err == nil {
			close(s.ready)
		}
	})
}

func (s *Server) Close() error {
	s.stopOnce.Do(func() {
		var listenerErr error
		s.listenerMu.Lock()
		s.closed = true
		listener := s.ln
		s.listenerMu.Unlock()
		s.reportStartup(net.ErrClosed)
		if listener != nil {
			listenerErr = listener.Close()
		}
		s.activeMu.Lock()
		if s.activeConn != nil {
			_ = s.activeConn.Close()
		}
		s.activeMu.Unlock()
		s.wg.Wait()
		_ = s.releaseAll()
		releaseErr, sinkErr := s.recordedReleaseError(), s.sink.Close()
		if listenerErr != nil || releaseErr != nil || sinkErr != nil {
			s.closeErr = &CloseError{Listener: listenerErr, Release: releaseErr, Sink: sinkErr}
		}
	})
	return s.closeErr
}

func (s *Server) releaseAll() error {
	var err error
	if sink, ok := s.sink.(ContextReleaseSink); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err = sink.ReleaseAllContext(ctx)
		cancel()
	} else {
		err = s.sink.ReleaseAll()
	}
	s.metrics.Releases.Add(1)
	if err != nil {
		s.releaseMu.Lock()
		if s.releaseErr == nil {
			s.releaseErr = err
		}
		s.releaseMu.Unlock()
	}
	return err
}

func (s *Server) recordedReleaseError() error {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	return s.releaseErr
}
func (s *Server) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReaderSize(conn, MaxHandshakeBytes)
	line, err := readHandshake(br)
	if err != nil {
		s.metrics.Rejected.Add(1)
		return
	}
	var h hello
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(&h) != nil || dec.Decode(&struct{}{}) != io.EOF || h.Version != protocol.InputVersion || h.Session != s.cfg.Session || h.Core != s.cfg.Core || !validProof(h.Proof, s.cfg.Token) {
		s.metrics.Rejected.Add(1)
		return
	}
	s.activeMu.Lock()
	if s.active || s.recordedReleaseError() != nil {
		s.activeMu.Unlock()
		s.metrics.Rejected.Add(1)
		return
	}
	s.active = true
	s.activeConn = conn
	s.activeMu.Unlock()
	defer func() {
		// Keep the old connection as owner until its releases finish. Otherwise
		// a reconnect can replay held state and then be erased by old cleanup.
		_ = s.releaseAll()
		s.activeMu.Lock()
		s.active = false
		s.activeConn = nil
		s.activeMu.Unlock()
		if s.cfg.OnDisconnect != nil {
			s.cfg.OnDisconnect()
		}
	}()
	_ = conn.SetReadDeadline(time.Time{})
	welcome := "{\"ok\":true}\n"
	if n, err := io.WriteString(conn, welcome); err != nil || n != len(welcome) {
		return
	}
	tracker := protocol.SequenceTracker{}
	rejectedSinceReceipt := false
	tapProbed := false
	chordProbed := false
	last := time.Now()
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if time.Since(last) > s.cfg.HeartbeatTimeout {
				return
			}
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		f, e := protocol.DecodeInputFrame(br, MaxFrameBytes)
		if e != nil {
			if ne, ok := e.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		last = time.Now()
		if f.Header.Type == protocol.InputTypePing {
			if f.Header.Session != s.cfg.Session {
				return
			}
			probeTap := f.Header.Flags == protocol.InputFlagTapProbe
			probeChord := f.Header.Flags == protocol.InputFlagTapChordProbe
			wantsReceipt := f.Header.Flags == protocol.InputFlagReceiptRequested || probeTap || probeChord
			if wantsReceipt {
				f.Header.Type = protocol.InputTypeReceipt
				f.Header.Flags = 0
				if probeTap {
					_, tapProbed = s.sink.(TimedTapSink)
					if tapProbed {
						f.Header.Flags = protocol.InputFlagTapSupported
					}
				}
				if probeChord {
					_, chordProbed = s.sink.(TimedTapChordSink)
					if chordProbed {
						f.Header.Flags = protocol.InputFlagTapChordSupported
					}
				}
				if rejectedSinceReceipt {
					f.Header.Flags |= protocol.InputFlagReceiptRejected
				}
			} else {
				f.Header.Type = protocol.InputTypePong
			}
			f.ServerMonoNS = uint64(time.Now().UnixNano())
			wire, err := protocol.EncodeInputFrame(f)
			if err != nil {
				return
			}
			if n, err := conn.Write(wire); err != nil || n != len(wire) {
				return
			}
			if wantsReceipt {
				rejectedSinceReceipt = false
			}
			continue
		}
		if f.Header.Type == protocol.InputTypeTap || f.Header.Type == protocol.InputTypeTapChord {
			if f.Header.Session != s.cfg.Session || (f.Header.Type == protocol.InputTypeTap && !tapProbed) || (f.Header.Type == protocol.InputTypeTapChord && !chordProbed) {
				return
			}
			accepted, gap := tracker.ObserveTransient(f.Seq)
			if gap {
				s.metrics.SequenceGaps.Add(1)
			}
			if !accepted {
				return
			}
			// Tap is serialized with all other events on this connection. The
			// target sink owns the two edges and must release on cancellation.
			var err error
			if f.Header.Type == protocol.InputTypeTap {
				err = s.sink.(TimedTapSink).Tap(ctx, f)
			} else {
				err = s.sink.(TimedTapChordSink).TapChord(ctx, f)
			}
			last = time.Now()
			refused := err != nil && errors.Is(err, ErrTapRefused) && ctx.Err() == nil
			reply := protocol.InputFrame{Header: protocol.InputHeader{Type: protocol.InputTypeReceipt, Session: s.cfg.Session}, Seq: f.Seq, ClientMonoNS: f.ClientMonoNS, ServerMonoNS: uint64(time.Now().UnixNano())}
			if refused {
				reply.Header.Flags = protocol.InputFlagReceiptRefused
				s.metrics.Rejected.Add(1)
				s.cfg.Logger.Debug("remote tap refused before post", "session", s.cfg.Session, "seq", f.Seq, "reason", err.Error())
			} else if err != nil {
				reply.Header.Flags = protocol.InputFlagReceiptRejected
				s.metrics.Rejected.Add(1)
				s.cfg.Logger.Warn("remote tap failed; closing input stream", "session", s.cfg.Session, "seq", f.Seq, "err", err)
			} else {
				s.metrics.Applied.Add(1)
			}
			wire, encodeErr := protocol.EncodeInputFrame(reply)
			if encodeErr != nil {
				return
			}
			if n, writeErr := conn.Write(wire); writeErr != nil || n != len(wire) {
				return
			}
			if err != nil && !refused {
				// A failed tap can have partially reached the sink. Close the
				// stream so its remote source is released rather than replayed.
				return
			}
			continue
		}
		// Replies are only sent by the bridge, never applied as input.
		if f.Header.Type != protocol.InputTypeInput {
			return
		}
		if f.Header.Session != s.cfg.Session {
			s.metrics.Rejected.Add(1)
			rejectedSinceReceipt = true
			continue
		}
		var accepted, gap bool
		if f.Device == 2 || f.Device == protocol.InputDeviceNDSTouch {
			accepted, gap = tracker.ObserveTransient(f.Seq)
		} else {
			accepted, gap = tracker.Observe(f.Seq)
		}
		if gap {
			s.metrics.SequenceGaps.Add(1)
		}
		if !accepted {
			s.metrics.Rejected.Add(1)
			rejectedSinceReceipt = true
			continue
		}
		var applyErr error
		if sink, ok := s.sink.(ContextSink); ok {
			applyErr = sink.ApplyContext(ctx, f)
		} else {
			applyErr = s.sink.Apply(f)
		}
		// A sink may block while the runtime processes an input. That is active
		// work, not idle time: leave the sender a full heartbeat interval to
		// receive a receipt or send the next frame once processing finishes.
		last = time.Now()
		if applyErr != nil {
			s.metrics.Rejected.Add(1)
			rejectedSinceReceipt = true
			if errors.Is(applyErr, errRejectedInputFrame) {
				continue
			}
			return
		}
		s.metrics.Applied.Add(1)
	}
}
func readHandshake(r *bufio.Reader) ([]byte, error) {
	line := make([]byte, 0, 256)
	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > MaxHandshakeBytes {
			return nil, errors.New("handshake too large")
		}
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}
func validProof(encoded string, token []byte) bool {
	b, err := hex.DecodeString(encoded)
	return err == nil && len(b) == len(token) && subtle.ConstantTimeCompare(b, token) == 1
}
func WriteFrame(w io.Writer, f protocol.InputFrame) error {
	b, err := protocol.EncodeInputFrame(f)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
