// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/hirochachacha/go-smb2"
)

const (
	defaultDialTimeout  = 10 * time.Second
	defaultOpTimeout    = 20 * time.Second
	defaultMaxReadBytes = 64 << 20
)

// DialTCPFunc dials an outbound IPv4 TCP connection.
type DialTCPFunc func(ctx context.Context, addr netip.AddrPort) (net.Conn, error)

// ResolveFunc resolves a hostname into IPv4 addresses.
type ResolveFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// ShareFile is the file handle contract returned by ShareSession.OpenFile.
type ShareFile interface {
	fs.File
	Write([]byte) (int, error)
}

// ShareFSStats describes free/total space on an SMB share.
type ShareFSStats struct {
	TotalBytes uint64
	FreeBytes  uint64
}

// ShareSession abstracts one mounted SMB2/SMB3 share connection for testing.
type ShareSession interface {
	Stat(name string) (fs.FileInfo, error)
	ReadDir(name string) ([]fs.FileInfo, error)
	OpenFile(name string, flag int, perm os.FileMode) (ShareFile, error)
	ReadFile(name string) ([]byte, error)
	WriteFile(name string, data []byte, perm os.FileMode) error
	Remove(name string) error
	MkdirAll(name string, perm os.FileMode) error
	Rename(oldName, newName string) error
	StatFS() (ShareFSStats, error)
	WithContext(ctx context.Context) ShareSession
	Close() error
}

// Config configures a Manager.
type Config struct {
	DialTCP           DialTCPFunc
	Resolve           ResolveFunc
	OpenUDP           func(localPort uint16) (UDPSocket, error)
	SubnetBroadcast   func() (netip.Addr, bool)
	BeginBulkTransfer func() func()
	DialTimeout       time.Duration
	OpTimeout         time.Duration
	MaxReadBytes      int64
	MaxWriteBytes     int64
	// OpenShare overrides SMB2 dialing in unit tests.
	OpenShare func(ctx context.Context, cfg ShareConfig, host string, port uint16, shareName string) (ShareSession, error)
	// ListShares overrides SMB2 share enumeration in unit tests.
	ListShares func(ctx context.Context, req ListSharesRequest, host string, port uint16) ([]string, error)
}

// Status reports the active SMB mount state without exposing the plaintext password.
type Status struct {
	Mounted     bool
	Share       string
	Host        string
	Port        uint16
	ShareName   string
	Username    string
	Domain      string
	HasPassword bool
	ReadOnly    bool
	AutoMount   bool
	LastError   string
	MountCount  uint64
}

// Manager owns the active /smb0 SMB2/SMB3 share session.
type Manager struct {
	cfg Config

	opMu      sync.Mutex
	mu        sync.RWMutex
	active    ShareSession
	activeCfg ShareConfig
	status    Status
	mountedFS *smbFS
}

// NewManager creates an idle SMB share Manager.
func NewManager(cfg Config) *Manager {
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultDialTimeout
	}
	if cfg.OpTimeout <= 0 {
		cfg.OpTimeout = defaultOpTimeout
	}
	if cfg.MaxReadBytes <= 0 {
		cfg.MaxReadBytes = defaultMaxReadBytes
	}
	if cfg.MaxWriteBytes <= 0 {
		cfg.MaxWriteBytes = shell.DefaultMaxWriteBytes
	}
	return &Manager{cfg: cfg}
}

func (m *Manager) beginBulk() func() {
	if m == nil || m.cfg.BeginBulkTransfer == nil {
		return func() {}
	}
	rel := m.cfg.BeginBulkTransfer()
	if rel == nil {
		return func() {}
	}
	return rel
}

// Status returns a snapshot of the current mount state.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{}
	}
	m.mu.RLock()
	st := m.status
	m.mu.RUnlock()
	return st
}

// MountedFS returns the live shell.FS for /smb0 when mounted, or nil when unmounted.
func (m *Manager) MountedFS() shell.FS {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	fsys := m.mountedFS
	m.mu.RUnlock()
	if fsys == nil {
		return nil
	}
	return fsys
}

// Mount connects to cfg.Share, verifies the root directory, and publishes /smb0.
// Any previously mounted share is closed cleanly after the new mount succeeds.
func (m *Manager) Mount(ctx context.Context, raw ShareConfig) (Status, error) {
	if m == nil {
		return Status{}, errors.New("smbclient: manager unavailable")
	}
	norm, err := ValidateConfig(raw)
	if err != nil {
		return m.Status(), err
	}
	host, port, shareName, canonical, err := ParseShareURL(norm.Share)
	if err != nil {
		return m.Status(), err
	}
	norm.Share = canonical
	if ctx == nil {
		ctx = context.Background()
	}

	release := m.beginBulk()
	defer release()

	m.opMu.Lock()
	defer m.opMu.Unlock()

	dialCtx, cancel := context.WithTimeout(ctx, m.cfg.DialTimeout)
	defer cancel()

	sess, err := m.openShare(dialCtx, norm, host, port, shareName)
	if err != nil {
		m.mu.Lock()
		m.status.LastError = err.Error()
		st := m.status
		m.mu.Unlock()
		return st, err
	}
	if _, err := sess.WithContext(dialCtx).Stat(""); err != nil {
		_ = sess.Close()
		wrap := fmt.Errorf("smbclient: share %s root inaccessible: %w", canonical, err)
		m.mu.Lock()
		m.status.LastError = wrap.Error()
		st := m.status
		m.mu.Unlock()
		return st, wrap
	}

	m.mu.Lock()
	prev := m.active
	count := m.status.MountCount + 1
	m.active = sess
	m.activeCfg = norm
	m.mountedFS = &smbFS{
		mgr:       m,
		shareName: shareName,
		readOnly:  norm.ReadOnly,
	}
	m.status = Status{
		Mounted:     true,
		Share:       canonical,
		Host:        host,
		Port:        port,
		ShareName:   shareName,
		Username:    norm.Username,
		Domain:      norm.Domain,
		HasPassword: norm.Password != "",
		ReadOnly:    norm.ReadOnly,
		AutoMount:   norm.AutoMount,
		MountCount:  count,
	}
	st := m.status
	m.mu.Unlock()

	if prev != nil {
		_ = prev.Close()
	}
	return st, nil
}

// Unmount detaches /smb0 and closes the active SMB session.
func (m *Manager) Unmount() error {
	if m == nil {
		return nil
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	prev := m.active
	m.active = nil
	m.activeCfg = ShareConfig{}
	m.mountedFS = nil
	count := m.status.MountCount
	m.status = Status{MountCount: count}
	m.mu.Unlock()

	if prev != nil {
		return prev.Close()
	}
	return nil
}

// Close terminates any active SMB session on shutdown.
func (m *Manager) Close() error {
	return m.Unmount()
}

func (m *Manager) currentSession() (ShareSession, error) {
	m.mu.RLock()
	sess := m.active
	m.mu.RUnlock()
	if sess == nil {
		return nil, fs.ErrNotExist
	}
	return sess, nil
}

func (m *Manager) reconnect(ctx context.Context, stale ShareSession) (ShareSession, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.RLock()
	cur := m.active
	cfg := m.activeCfg
	m.mu.RUnlock()
	if cur == nil {
		return nil, fs.ErrNotExist
	}
	if cur != stale {
		return cur, nil
	}
	host, port, shareName, _, err := ParseShareURL(cfg.Share)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dialCtx, cancel := context.WithTimeout(ctx, m.cfg.DialTimeout)
	defer cancel()
	fresh, err := m.openShare(dialCtx, cfg, host, port, shareName)
	if err != nil {
		m.mu.Lock()
		m.status.LastError = err.Error()
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Lock()
	m.active = fresh
	m.status.LastError = ""
	m.mu.Unlock()
	_ = stale.Close()
	return fresh, nil
}

func (m *Manager) openShare(ctx context.Context, cfg ShareConfig, host string, port uint16, shareName string) (ShareSession, error) {
	if m.cfg.OpenShare != nil {
		return m.cfg.OpenShare(ctx, cfg, host, port, shareName)
	}
	if m.cfg.DialTCP == nil {
		return nil, errors.New("smbclient: network unavailable")
	}
	addr, err := m.resolveIPv4(ctx, host, port)
	if err != nil {
		return nil, err
	}
	conn, err := m.cfg.DialTCP(ctx, addr)
	if err != nil {
		return nil, fmt.Errorf("smbclient: connect %s: %w", addr, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	user := cfg.Username
	if user == "" {
		user = "guest"
	}
	dialer := &smb2.Dialer{
		Initiator: &smb2.NTLMInitiator{
			User:     user,
			Password: cfg.Password,
			Domain:   cfg.Domain,
		},
	}
	session, err := dialer.DialContext(ctx, conn)
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, fmt.Errorf("smbclient: SMB login failed: %w", err)
	}
	share, err := session.WithContext(ctx).Mount(shareName)
	if err != nil {
		stop()
		_ = conn.Close()
		_ = session.Logoff()
		return nil, fmt.Errorf("smbclient: mount share %q failed: %w", shareName, err)
	}
	stop()
	_ = conn.SetDeadline(time.Time{})
	return &smb2ShareSession{
		conn:    conn,
		session: session,
		share:   share,
	}, nil
}

func (m *Manager) resolveIPv4(ctx context.Context, host string, port uint16) (netip.AddrPort, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !ip.Is4() {
			return netip.AddrPort{}, fmt.Errorf("smbclient: only IPv4 addresses supported (%s)", host)
		}
		return netip.AddrPortFrom(ip, port), nil
	}
	if m.cfg.Resolve == nil {
		return netip.AddrPort{}, fmt.Errorf("smbclient: DNS unavailable for %q", host)
	}
	addrs, err := m.cfg.Resolve(ctx, host)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("smbclient: DNS lookup %q: %w", host, err)
	}
	for _, a := range addrs {
		if a.Is4() {
			return netip.AddrPortFrom(a, port), nil
		}
	}
	return netip.AddrPort{}, fmt.Errorf("smbclient: no IPv4 address for %q", host)
}

type smb2ShareSession struct {
	conn    net.Conn
	session *smb2.Session
	share   *smb2.Share
	once    sync.Once
}

func (s *smb2ShareSession) Stat(name string) (fs.FileInfo, error) {
	return s.share.Stat(name)
}

func (s *smb2ShareSession) ReadDir(name string) ([]fs.FileInfo, error) {
	return s.share.ReadDir(name)
}

func (s *smb2ShareSession) OpenFile(name string, flag int, perm os.FileMode) (ShareFile, error) {
	f, err := s.share.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s *smb2ShareSession) ReadFile(name string) ([]byte, error) {
	return s.share.ReadFile(name)
}

func (s *smb2ShareSession) WriteFile(name string, data []byte, perm os.FileMode) error {
	return s.share.WriteFile(name, data, perm)
}

func (s *smb2ShareSession) Remove(name string) error {
	return s.share.Remove(name)
}

func (s *smb2ShareSession) MkdirAll(name string, perm os.FileMode) error {
	return s.share.MkdirAll(name, perm)
}

func (s *smb2ShareSession) Rename(oldName, newName string) error {
	return s.share.Rename(oldName, newName)
}

func (s *smb2ShareSession) StatFS() (ShareFSStats, error) {
	info, err := s.share.Statfs("")
	if err != nil {
		return ShareFSStats{}, err
	}
	block := uint64(info.BlockSize())
	return ShareFSStats{
		TotalBytes: info.TotalBlockCount() * block,
		FreeBytes:  info.AvailableBlockCount() * block,
	}, nil
}

func (s *smb2ShareSession) WithContext(ctx context.Context) ShareSession {
	if ctx == nil {
		ctx = context.Background()
	}
	return &smb2ShareSession{
		conn:    s.conn,
		session: s.session,
		share:   s.share.WithContext(ctx),
	}
}

func (s *smb2ShareSession) Close() error {
	s.once.Do(func() {
		// Close transport first so teardown never stalls on an unresponsive NAS.
		_ = s.conn.Close()
		if s.share != nil {
			_ = s.share.Umount()
		}
		if s.session != nil {
			_ = s.session.Logoff()
		}
	})
	return nil
}
