// SPDX-License-Identifier: GPL-3.0-or-later

// Package sshd implements a lightweight pure-Go SSH server for bare-metal
// TamaGo, exposing the simple shell (interactive PTY and exec), legacy SCP,
// and a minimal SFTP v3 subsystem over network.Link.ListenTCP.
package sshd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/fes-system/fes/platform/embedded/fesos/shell"
)

const (
	// hangUpDrain bounds the wait for output a client has not taken yet.
	hangUpDrain = time.Second
	// hangUpFlush is the time for the closing packets to leave.
	hangUpFlush = 200 * time.Millisecond
)

// Endpoint creates a TCP listener on the TamaGo network stack (or host net).
type Endpoint interface {
	ListenTCP(ctx context.Context, port uint16) (net.Listener, error)
}

// Server listens for SSH connections and serves shell/exec/scp/sftp sessions.
type Server struct {
	cfg        Config
	sshCfg     *ssh.ServerConfig
	signer     ssh.Signer
	fp         string
	sem        chan struct{}

	mu       sync.Mutex
	running  bool
	listener net.Listener
	addr     string
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	conns    map[net.Conn]struct{}
}

// NewServer validates cfg, enforces the hardware entropy requirement, loads or
// generates the Ed25519 host key, and prepares the SSH server configuration.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	cfg.Username = strings.TrimSpace(cfg.Username)
	if cfg.Username == "" {
		cfg.Username = DefaultUsername
	}
	if cfg.Shell.Username == "" {
		cfg.Shell.Username = cfg.Username
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = DefaultMaxSessions
	}
	if cfg.MaxSessions > 6 {
		cfg.MaxSessions = 6
	}
	if cfg.AuthTimeout <= 0 {
		cfg.AuthTimeout = DefaultAuthTimeout
	}
	if cfg.IdleTimeout < 0 {
		cfg.IdleTimeout = 0
	} else if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.FailureDelay < 0 {
		cfg.FailureDelay = 0
	} else if cfg.FailureDelay == 0 {
		cfg.FailureDelay = DefaultFailureDelay
	}
	if cfg.HostKeyPath == "" {
		cfg.HostKeyPath = DefaultHostKeyPath
	}

	if cfg.EntropySource != nil && !cfg.AllowFallbackEntropy && !cfg.EntropySource().IsHardware() {
		return nil, ErrHardwareEntropyRequired
	}

	if cfg.Password == "" && len(cfg.AuthorizedKeys) == 0 {
		return nil, ErrNoAuthConfigured
	}
	authKeys := make([]ssh.PublicKey, 0, len(cfg.AuthorizedKeys))
	for _, raw := range cfg.AuthorizedKeys {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid authorized key", ErrInvalidConfig)
		}
		authKeys = append(authKeys, pk)
	}
	if cfg.Password == "" && len(authKeys) == 0 {
		return nil, ErrNoAuthConfigured
	}

	signer, err := loadOrCreateHostKey(cfg)
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:    cfg,
		signer: signer,
		fp:     ssh.FingerprintSHA256(signer.PublicKey()),
		sem:    make(chan struct{}, cfg.MaxSessions),
		conns:  make(map[net.Conn]struct{}),
	}

	userBytes := []byte(cfg.Username)
	passBytes := []byte(cfg.Password)
	sshCfg := &ssh.ServerConfig{
		NoClientAuth:  false,
		ServerVersion: "SSH-2.0-FES_TamaGo",
	}
	sshCfg.AddHostKey(signer)

	if cfg.Password != "" {
		sshCfg.PasswordCallback = func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			uOK := subtle.ConstantTimeCompare([]byte(conn.User()), userBytes) == 1
			pOK := subtle.ConstantTimeCompare(password, passBytes) == 1
			if uOK && pOK {
				return nil, nil
			}
			if s.cfg.FailureDelay > 0 {
				time.Sleep(s.cfg.FailureDelay)
			}
			return nil, errors.New("permission denied")
		}
	}
	if len(authKeys) > 0 {
		sshCfg.PublicKeyCallback = func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if subtle.ConstantTimeCompare([]byte(conn.User()), userBytes) != 1 {
				return nil, errors.New("permission denied")
			}
			presented := key.Marshal()
			for _, allowed := range authKeys {
				if subtle.ConstantTimeCompare(presented, allowed.Marshal()) == 1 {
					return nil, nil
				}
			}
			return nil, errors.New("permission denied")
		}
	}
	s.sshCfg = sshCfg
	return s, nil
}

func loadOrCreateHostKey(cfg Config) (ssh.Signer, error) {
	if cfg.HostSigner != nil {
		return cfg.HostSigner, nil
	}
	if cfg.Shell.FS != nil && cfg.HostKeyPath != "" {
		if raw, err := cfg.Shell.FS.ReadFile(cfg.HostKeyPath); err == nil {
			if signer, parseErr := ssh.ParsePrivateKey(raw); parseErr == nil {
				return signer, nil
			}
		}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("sshd: generate host key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("sshd: create host signer: %w", err)
	}
	if cfg.Shell.FS != nil && cfg.Shell.FS.Writable() && cfg.HostKeyPath != "" {
		block, marshalErr := ssh.MarshalPrivateKey(priv, "")
		if marshalErr == nil {
			pemBytes := pem.EncodeToMemory(block)
			if err := cfg.Shell.FS.ReplaceFile(context.Background(), cfg.HostKeyPath, pemBytes); err == nil {
				_ = cfg.Shell.FS.Flush()
			} else if cfg.OnError != nil {
				cfg.OnError(fmt.Errorf("sshd: persist host key: %w", err))
			}
		}
	}
	return signer, nil
}

// Start binds the TCP listener on cfg.Port and begins accepting SSH sessions.
func (s *Server) Start(ctx context.Context, endpoint Endpoint) error {
	if endpoint == nil {
		return ErrInvalidConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return ErrServerRunning
	}
	ln, err := endpoint.ListenTCP(ctx, s.cfg.Port)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.listener = ln
	s.addr = ln.Addr().String()
	s.cancel = cancel
	s.running = true
	s.mu.Unlock()

	s.wg.Add(1)
	go s.acceptLoop(runCtx, ln)
	return nil
}

// Stop closes the listener, interrupts active connections, and waits up to ctx.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = false
	ln := s.listener
	cancel := s.cancel
	s.listener = nil
	s.cancel = nil
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	hangUp(conns)
	if ln != nil {
		_ = ln.Close()
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// hangUp closes conns and leaves the network stack time to say so to the
// clients. It comes before the listener closes, because a closed lneto listener
// sends nothing more for the connections it accepted.
func hangUp(conns []net.Conn) {
	if len(conns) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Go(func() { _ = c.Close() })
	}
	closed := make(chan struct{})
	go func() { wg.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(hangUpDrain): // a client that reads nothing
	}
	time.Sleep(hangUpFlush)
}

// Addr returns the listening address, or empty if not started.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// HostKeyFingerprint returns the SHA-256 fingerprint of the server host key.
func (s *Server) HostKeyFingerprint() string { return s.fp }

func (s *Server) reportError(err error) {
	if err != nil && s.cfg.OnError != nil {
		s.cfg.OnError(err)
	}
}

func (s *Server) acceptLoop(ctx context.Context, ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			s.reportError(err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
			continue
		}
		select {
		case s.sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		s.mu.Lock()
		if !s.running {
			s.mu.Unlock()
			<-s.sem
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
				_ = c.Close()
				<-s.sem
			}()
			s.handleConn(ctx, c)
		}(conn)
	}
}

type idleConn struct {
	net.Conn
	timeout atomic.Int64
}

func (c *idleConn) Read(p []byte) (int, error) {
	if ns := c.timeout.Load(); ns > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(time.Duration(ns)))
	}
	return c.Conn.Read(p)
}

func (s *Server) handleConn(ctx context.Context, raw net.Conn) {
	_ = raw.SetDeadline(time.Now().Add(s.cfg.AuthTimeout))
	wrapped := &idleConn{Conn: raw}
	sshConn, chans, reqs, err := ssh.NewServerConn(wrapped, s.sshCfg)
	if err != nil {
		return
	}
	defer sshConn.Close()
	_ = raw.SetDeadline(time.Time{})

	if s.cfg.IdleTimeout > 0 {
		wrapped.timeout.Store(int64(s.cfg.IdleTimeout))
		_ = raw.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout))
	}

	go ssh.DiscardRequests(reqs)

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var chWG sync.WaitGroup
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "only session channels supported")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		chWG.Add(1)
		go func(ch ssh.Channel, reqs <-chan *ssh.Request) {
			defer chWG.Done()
			defer ch.Close()
			s.handleSession(connCtx, raw, ch, reqs)
		}(ch, requests)
	}
	chWG.Wait()
}

func (s *Server) handleSession(ctx context.Context, raw net.Conn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	hasPTY := false
	started := false
	done := make(chan struct{})
	defer func() {
		if started {
			<-done
		}
	}()

	touchDeadline := func() {
		if s.cfg.IdleTimeout > 0 {
			_ = raw.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout))
		}
	}

	sess := shell.NewSession(s.cfg.Shell)

	for req := range reqs {
		touchDeadline()
		switch req.Type {
		case "pty-req":
			hasPTY = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "window-change", "env":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "shell":
			if started {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			go func() {
				defer close(done)
				defer ch.Close()
				code := sess.RunInteractive(ctx, ch, hasPTY)
				sendExitStatus(ch, code)
			}()
		case "exec":
			if started {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			cmd, ok := parseExecPayload(req.Payload)
			if !ok {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			go func() {
				defer close(done)
				defer ch.Close()
				code := sess.Exec(ctx, cmd, ch, ch, ch.Stderr())
				sendExitStatus(ch, code)
			}()
		case "subsystem":
			if started {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			name, ok := parseExecPayload(req.Payload)
			if !ok || name != "sftp" {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			go func() {
				defer close(done)
				defer ch.Close()
				err := serveSFTP(ctx, ch, s.cfg.Shell.FS, s.cfg.Shell.MaxWriteBytes)
				code := 0
				if err != nil {
					code = 1
				}
				sendExitStatus(ch, code)
			}()
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func parseExecPayload(payload []byte) (string, bool) {
	if len(payload) < 4 {
		return "", false
	}
	n := binary.BigEndian.Uint32(payload[:4])
	if uint64(n) != uint64(len(payload)-4) {
		return "", false
	}
	return string(payload[4:]), true
}

func sendExitStatus(ch ssh.Channel, code int) {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(code))
	_, _ = ch.SendRequest("exit-status", false, b[:])
}
