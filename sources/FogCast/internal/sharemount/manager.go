package sharemount

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// retryEvery is how often the manager tries again to mount a saved share
// that is not mounted, for example after the server was switched off.
const retryEvery = time.Minute

// saved is one remembered share. The password is kept because the kit
// mounts the share again after every restart; the file lives on storage
// with file permissions (FESDATA3), never on the FAT volume.
type saved struct {
	ID       string `json:"id"`
	Server   string `json:"server"`
	Name     string `json:"share"`
	Username string `json:"username,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Password string `json:"password,omitempty"`
}

func (s saved) share() Share {
	return Share{Server: s.Server, Name: s.Name, Username: s.Username, Password: s.Password, Domain: s.Domain}
}

// Status is a remembered share as callers see it: no password.
type Status struct {
	ID       string `json:"id"`
	Server   string `json:"server"`
	Name     string `json:"share"`
	Username string `json:"username,omitempty"`
	Domain   string `json:"domain,omitempty"`
	// Path is the local folder the share is served at while Mounted.
	Path    string `json:"path"`
	Mounted bool   `json:"mounted"`
	Error   string `json:"error,omitempty"`
}

// ShareID names a share by its server and share name, case blind as SMB is.
func ShareID(server, name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(server)) + "\x00" + strings.ToLower(strings.TrimSpace(name))))
	return hex.EncodeToString(sum[:8])
}

// Manager remembers network shares and keeps each mounted under MountDir.
type Manager struct {
	stateFile string
	mountDir  string
	mount     func(context.Context, Share, string) (*Mount, error)
	supported func() bool
	// OnMount, when set, runs after a remembered share is mounted again
	// (at start or after an outage), not after Add.
	OnMount func()

	mu     sync.Mutex
	saved  []saved
	mounts map[string]*Mount
	errs   map[string]string
	stop   context.CancelFunc
	done   chan struct{}
}

// OpenManager reads the shares remembered in stateDir. Nothing is mounted
// until Start.
func OpenManager(stateDir, mountDir string) (*Manager, error) {
	if !filepath.IsAbs(stateDir) || !filepath.IsAbs(mountDir) {
		return nil, errors.New("network share folders must be absolute paths")
	}
	m := &Manager{stateFile: filepath.Join(stateDir, "shares.json"), mountDir: mountDir,
		mount: MountShare, supported: Supported, mounts: map[string]*Mount{}, errs: map[string]string{}}
	data, err := os.ReadFile(m.stateFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, &m.saved); err != nil {
			return nil, fmt.Errorf("read %s: %w", m.stateFile, err)
		}
	}
	return m, nil
}

// Supported reports whether this kit can mount shares at all.
func (m *Manager) Supported() bool { return m.supported() }

// Start mounts every remembered share and keeps trying the ones that fail.
func (m *Manager) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	if m.stop != nil {
		m.mu.Unlock()
		cancel()
		return
	}
	m.stop, m.done = cancel, make(chan struct{})
	m.mu.Unlock()
	go func() {
		defer close(m.done)
		for {
			m.mountMissing(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryEvery):
			}
		}
	}()
}

func (m *Manager) mountMissing(ctx context.Context) {
	if !m.supported() {
		return
	}
	m.mu.Lock()
	var todo []saved
	for _, s := range m.saved {
		if m.mounts[s.ID] == nil {
			todo = append(todo, s)
		}
	}
	m.mu.Unlock()
	for _, s := range todo {
		mount, err := m.mountAt(ctx, s)
		m.mu.Lock()
		if !m.isSaved(s.ID) || m.mounts[s.ID] != nil {
			// Forgotten or mounted by Add while this one was connecting.
			m.mu.Unlock()
			if mount != nil {
				m.unmount(mount)
			}
			continue
		}
		if err != nil {
			m.errs[s.ID] = err.Error()
			m.mu.Unlock()
			continue
		}
		delete(m.errs, s.ID)
		m.mounts[s.ID] = mount
		m.mu.Unlock()
		if m.OnMount != nil {
			m.OnMount()
		}
	}
}

func (m *Manager) isSaved(id string) bool {
	for _, s := range m.saved {
		if s.ID == id {
			return true
		}
	}
	return false
}

// mountAt mounts the share at its folder. The folder exists only while
// mounted, so a scan of an unmounted share finds its root missing and keeps
// its games rather than finding an empty folder.
func (m *Manager) mountAt(ctx context.Context, s saved) (*Mount, error) {
	dir := filepath.Join(m.mountDir, s.ID)
	if err := os.MkdirAll(m.mountDir, 0o755); err != nil {
		return nil, err
	}
	// A folder left by a host that was killed, with its dead mount, goes
	// first; the mount makes the folder again once the server answers.
	detachStale(dir)
	_ = os.Remove(dir)
	mount, err := m.mount(ctx, s.share(), dir)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	return mount, nil
}

func (m *Manager) unmount(mount *Mount) {
	_ = mount.Close()
	_ = os.Remove(mount.Dir)
}

// List returns the remembered shares, sorted by server and share.
func (m *Manager) List() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.saved))
	for _, s := range m.saved {
		out = append(out, m.statusLocked(s))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *Manager) statusLocked(s saved) Status {
	st := Status{ID: s.ID, Server: s.Server, Name: s.Name, Username: s.Username, Domain: s.Domain,
		Path: filepath.Join(m.mountDir, s.ID), Mounted: m.mounts[s.ID] != nil, Error: m.errs[s.ID]}
	if !st.Mounted && st.Error == "" && !m.supported() {
		st.Error = ErrUnsupported.Error()
	}
	return st
}

// Add mounts share and, once that worked, remembers it. Adding a share that
// is already remembered replaces its account.
func (m *Manager) Add(ctx context.Context, share Share) (Status, error) {
	if !m.supported() {
		return Status{}, ErrUnsupported
	}
	share.Server, share.Name = strings.TrimSpace(share.Server), strings.Trim(strings.TrimSpace(share.Name), `/\`)
	if share.Server == "" || share.Name == "" || strings.ContainsAny(share.Server+share.Name, "/\\\x00\r\n") ||
		strings.ContainsAny(share.Username+share.Password+share.Domain, "\x00\r\n") {
		return Status{}, ErrBadShare
	}
	s := saved{ID: ShareID(share.Server, share.Name), Server: share.Server, Name: share.Name,
		Username: share.Username, Domain: share.Domain, Password: share.Password}
	m.mu.Lock()
	old := m.mounts[s.ID]
	delete(m.mounts, s.ID)
	m.mu.Unlock()
	if old != nil {
		m.unmount(old)
	}
	mount, err := m.mountAt(ctx, s)
	if err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := []saved{}
	for _, have := range m.saved {
		if have.ID != s.ID {
			next = append(next, have)
		}
	}
	next = append(next, s)
	if err := m.writeLocked(next); err != nil {
		go m.unmount(mount)
		return Status{}, err
	}
	m.saved = next
	m.mounts[s.ID] = mount
	delete(m.errs, s.ID)
	return m.statusLocked(s), nil
}

// ErrBadShare means the server or share name can't name a share.
var ErrBadShare = errors.New("give a server and a share name")

// ErrUnknownShare means no remembered share has that id.
var ErrUnknownShare = errors.New("no network share has that id")

// Remove unmounts a share and forgets it and its password. Games folders
// inside it stay listed and show as offline.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	next := []saved{}
	for _, have := range m.saved {
		if have.ID != id {
			next = append(next, have)
		}
	}
	if len(next) == len(m.saved) {
		m.mu.Unlock()
		return ErrUnknownShare
	}
	if err := m.writeLocked(next); err != nil {
		m.mu.Unlock()
		return err
	}
	m.saved = next
	mount := m.mounts[id]
	delete(m.mounts, id)
	delete(m.errs, id)
	m.mu.Unlock()
	if mount != nil {
		m.unmount(mount)
	}
	return nil
}

func (m *Manager) writeLocked(shares []saved) error {
	dir := filepath.Dir(m.stateFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(shares, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".shares-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), m.stateFile)
}

// Close stops retrying and unmounts every share.
func (m *Manager) Close() error {
	m.mu.Lock()
	stop, done := m.stop, m.done
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
	m.unmountAll()
	if done != nil {
		<-done
		m.unmountAll() // one that was connecting meanwhile
	}
	return nil
}

func (m *Manager) unmountAll() {
	m.mu.Lock()
	mounts := m.mounts
	m.mounts = map[string]*Mount{}
	m.mu.Unlock()
	var wait sync.WaitGroup
	for _, mount := range mounts {
		wait.Go(func() { m.unmount(mount) })
	}
	wait.Wait()
}

// Account is the remembered share id's server and account, password
// included, so FES can open another share of that server the same way.
func (m *Manager) Account(id string) (Share, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.saved {
		if s.ID == id {
			return s.share(), true
		}
	}
	return Share{}, false
}
