// Package usbgames keeps the USB drives a person chose as games folders
// mounted on a kit, so the library scan and game starts read them like any
// other folder. A drive that is unplugged is unmounted and its folder
// removed, so a scan marks its games folders offline instead of finding
// them empty; plugged back in, it is mounted again and the library rescans.
package usbgames

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/storage"
)

// pollEvery is how often the manager looks for drives plugged in or pulled
// out. It runs lsblk, so not much more often than this.
const pollEvery = 5 * time.Second

// ErrUnknownDrive is a drive id that is neither plugged in nor remembered.
var ErrUnknownDrive = errors.New("that USB drive is not plugged in")

// Backend finds and mounts USB volumes: the storage package's on a kit.
type Backend interface {
	Discover(context.Context) ([]storage.Drive, error)
	Mount(context.Context, storage.Drive, string) (string, error)
}

// Drive is one USB drive as callers see it.
type Drive struct {
	// ID is the volume's UUID.
	ID    string `json:"id"`
	Label string `json:"label"`
	// Path is where the drive is mounted while Mounted.
	Path    string `json:"path"`
	Mounted bool   `json:"mounted"`
	// Present is set while the drive is plugged in.
	Present bool `json:"present"`
	// Games is set for a drive the person chose for games.
	Games bool   `json:"games"`
	Error string `json:"error,omitempty"`
}

type saved struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Manager remembers games drives and mounts them under MountDir.
type Manager struct {
	stateFile string
	mountDir  string
	backend   Backend
	unmount   func(string) error
	bind      func(source, target string) error
	// OnMount, when set, runs after a remembered drive is mounted again
	// (plugged back in, or at start), not after Use.
	OnMount func()

	// mountMu serialises mountDrive, so two refreshes never mount or bind
	// the same drive twice. Taken before mu, never while holding it.
	mountMu sync.Mutex

	mu      sync.Mutex
	saved   []saved
	present map[string]storage.Drive
	mounts  map[string]string
	errs    map[string]string
	stop    context.CancelFunc
	done    chan struct{}
}

// Open reads the drives remembered in stateDir. Nothing is mounted until
// Start or Use.
func Open(stateDir, mountDir string, backend Backend) (*Manager, error) {
	if !filepath.IsAbs(stateDir) || !filepath.IsAbs(mountDir) {
		return nil, errors.New("USB games folders must be absolute paths")
	}
	m := &Manager{stateFile: filepath.Join(stateDir, "drives.json"), mountDir: mountDir, backend: backend, unmount: detach, bind: bind,
		present: map[string]storage.Drive{}, mounts: map[string]string{}, errs: map[string]string{}}
	data, err := os.ReadFile(m.stateFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		var state struct {
			Drives []saved `json:"drives"`
		}
		if err := json.Unmarshal(data, &state); err != nil {
			return nil, fmt.Errorf("read %s: %w", m.stateFile, err)
		}
		m.saved = state.Drives
	}
	return m, nil
}

// Start mounts the remembered drives that are plugged in, then keeps
// watching for drives coming and going until ctx ends or Close.
func (m *Manager) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.stop, m.done = cancel, make(chan struct{})
	m.mu.Unlock()
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(pollEvery)
		defer ticker.Stop()
		for {
			m.Refresh(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Refresh looks for drives once: it mounts remembered drives that came
// back and unmounts the ones that were pulled out.
func (m *Manager) Refresh(ctx context.Context) {
	found, err := m.backend.Discover(ctx)
	if err != nil {
		return
	}
	present := map[string]storage.Drive{}
	for _, d := range found {
		if d.Kind == "usb" && d.Source != "" {
			present[d.Source] = d
		}
	}
	m.mu.Lock()
	m.present = present
	var gone []string
	for id, path := range m.mounts {
		if _, ok := present[id]; !ok {
			gone = append(gone, path)
			delete(m.mounts, id)
		}
	}
	var missing []storage.Drive
	for _, s := range m.saved {
		if d, ok := present[s.ID]; ok && m.mounts[s.ID] == "" {
			missing = append(missing, d)
		}
	}
	m.mu.Unlock()
	for _, path := range gone {
		m.release(path)
	}
	mounted := false
	for _, d := range missing {
		if _, err := m.mountDrive(ctx, d, true); err == nil {
			mounted = true
		}
	}
	if mounted && m.OnMount != nil {
		m.OnMount()
	}
}

// errForgotten is mountDrive's answer when the drive was forgotten while
// its mount was under way.
var errForgotten = errors.New("that drive is no longer used for games")

// mountDrive mounts d at its own folder under mountDir and records it. When
// the storage package already has the volume mounted elsewhere it answers
// that mount; the drive is then bound at its own folder too, so games
// folders on it keep one path however it was mounted. With mustBeSaved
// (remounting a remembered drive), a drive forgotten meanwhile is let go.
func (m *Manager) mountDrive(ctx context.Context, d storage.Drive, mustBeSaved bool) (string, error) {
	m.mountMu.Lock()
	defer m.mountMu.Unlock()
	m.mu.Lock()
	if path := m.mounts[d.Source]; path != "" {
		m.mu.Unlock()
		return path, nil
	}
	m.mu.Unlock()
	target := filepath.Join(m.mountDir, d.Source)
	path, err := m.backend.Mount(ctx, d, target)
	if err == nil && path != target {
		if err = os.MkdirAll(target, 0o700); err == nil {
			err = m.bind(path, target)
		}
		if err != nil {
			_ = os.Remove(target)
		}
		path = target
	}
	m.mu.Lock()
	if err != nil {
		m.errs[d.Source] = err.Error()
		m.mu.Unlock()
		return "", err
	}
	if mustBeSaved && !m.savedLocked(d.Source) {
		m.mu.Unlock()
		m.release(path)
		return "", errForgotten
	}
	defer m.mu.Unlock()
	delete(m.errs, d.Source)
	m.mounts[d.Source] = path
	return path, nil
}

func (m *Manager) savedLocked(id string) bool {
	for _, s := range m.saved {
		if s.ID == id {
			return true
		}
	}
	return false
}

// release unmounts a drive that was pulled out and removes its folder when
// it is one of the manager's own.
func (m *Manager) release(path string) {
	_ = m.unmount(path)
	if filepath.Dir(path) == m.mountDir {
		_ = os.Remove(path)
	}
}

// List returns the plugged-in drives and the remembered ones, games drives
// first.
func (m *Manager) List() []Drive {
	m.mu.Lock()
	defer m.mu.Unlock()
	games := map[string]bool{}
	var out []Drive
	for _, s := range m.saved {
		games[s.ID] = true
		d := Drive{ID: s.ID, Label: s.Label, Games: true, Error: m.errs[s.ID]}
		if p, ok := m.present[s.ID]; ok {
			d.Present, d.Label = true, p.Label
		}
		d.Path, d.Mounted = m.mounts[s.ID], m.mounts[s.ID] != ""
		out = append(out, d)
	}
	var others []Drive
	for id, p := range m.present {
		if !games[id] {
			others = append(others, Drive{ID: id, Label: p.Label, Present: true, Error: m.errs[id]})
		}
	}
	sort.Slice(others, func(i, j int) bool { return others[i].Label < others[j].Label })
	return append(out, others...)
}

// Use remembers a plugged-in drive for games and mounts it, returning it
// with its path.
func (m *Manager) Use(ctx context.Context, id string) (Drive, error) {
	m.mu.Lock()
	d, ok := m.present[id]
	m.mu.Unlock()
	if !ok {
		m.Refresh(ctx)
		m.mu.Lock()
		d, ok = m.present[id]
		m.mu.Unlock()
		if !ok {
			return Drive{}, ErrUnknownDrive
		}
	}
	path, err := m.mountDrive(ctx, d, false)
	if err != nil {
		return Drive{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := append([]saved(nil), m.saved...)
	known := false
	for i := range next {
		if next[i].ID == id {
			next[i].Label, known = d.Label, true
		}
	}
	if !known {
		next = append(next, saved{ID: id, Label: d.Label})
	}
	if err := m.writeLocked(next); err != nil {
		return Drive{}, err
	}
	m.saved = next
	return Drive{ID: id, Label: d.Label, Path: path, Mounted: true, Present: true, Games: true}, nil
}

// Forget stops using a drive for games and unmounts it. Games folders on
// it stay and show as offline until they are removed too.
func (m *Manager) Forget(id string) error {
	m.mu.Lock()
	next := make([]saved, 0, len(m.saved))
	for _, s := range m.saved {
		if s.ID != id {
			next = append(next, s)
		}
	}
	if len(next) == len(m.saved) {
		m.mu.Unlock()
		return ErrUnknownDrive
	}
	if err := m.writeLocked(next); err != nil {
		m.mu.Unlock()
		return err
	}
	m.saved = next
	path := m.mounts[id]
	delete(m.mounts, id)
	delete(m.errs, id)
	m.mu.Unlock()
	if path != "" {
		m.release(path)
	}
	return nil
}

func (m *Manager) writeLocked(drives []saved) error {
	if err := os.MkdirAll(filepath.Dir(m.stateFile), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		Drives []saved `json:"drives"`
	}{drives}, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.stateFile + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.stateFile)
}

// Close stops watching. Mounted drives stay mounted: a host restart finds
// them and keeps using them.
func (m *Manager) Close() error {
	m.mu.Lock()
	stop, done := m.stop, m.done
	m.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
	return nil
}
