// Package coreinfo keeps the catalog entry of each core installed from a
// signed catalog, so the launcher can present a core (name, family, release
// scope, firmware copy) from data instead of tables keyed by core id. Entries
// are written after the catalog verified the index and the package installed,
// and read back offline. A core with no entry was sideloaded: callers fall
// back to its package descriptor.
package coreinfo

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// Same shape the catalog accepts for core_id; it is also a safe file name.
var coreIDRE = regexp.MustCompile(`^(?:fes|mister|community)\.[a-z0-9][a-z0-9.-]{0,63}$`)

// Entry is one installed core's catalog entry and where it came from.
type Entry = corecatalog.CoreRecord

// Store is a directory of entries, one file per core id. Reads are cached in
// memory, because the launcher asks for release scope while drawing; this
// process is the only writer.
type Store struct {
	dir string

	// io serializes writes with cache-miss reads, so a read that started
	// before a write cannot cache the older file over the newer entry.
	io    sync.Mutex
	mu    sync.Mutex
	cache map[string]cached
	// ids is every core id with an entry, read from the directory once and
	// kept current by Put.
	ids map[string]bool
}

type cached struct {
	entry Entry
	ok    bool
}

// New returns a store rooted at dir. The directory is created on first Put.
func New(dir string) *Store {
	return &Store{dir: dir, cache: map[string]cached{}}
}

// FromRecords returns a read-only store holding records, for a launcher with
// no catalog client that reads the records its host staged beside the cores
// (corecatalog.DecodeCoreRecords). Put on it fails; Get answers from records.
func FromRecords(records []corecatalog.CoreRecord) *Store {
	s := &Store{cache: map[string]cached{}, ids: map[string]bool{}}
	for _, r := range records {
		if !coreIDRE.MatchString(r.Core.CoreID) {
			continue
		}
		s.cache[r.Core.CoreID] = cached{entry: r, ok: true}
		s.ids[r.Core.CoreID] = true
	}
	return s
}

func (s *Store) path(coreID string) (string, error) {
	if s == nil || s.dir == "" {
		return "", errors.New("coreinfo: store has no directory")
	}
	if !coreIDRE.MatchString(coreID) {
		return "", fmt.Errorf("coreinfo: invalid core id %q", coreID)
	}
	return filepath.Join(s.dir, coreID+".json"), nil
}

// Put records the entry for an installed core, replacing any earlier one.
func (s *Store) Put(e Entry) error {
	if _, err := s.path(e.Core.CoreID); err != nil {
		return err
	}
	s.io.Lock()
	defer s.io.Unlock()
	return s.putLocked(e)
}

// Update changes coreID's entry in one step, so no other write lands between
// the read and the write. change gets what Get would return and reports
// whether to save the entry it returns.
func (s *Store) Update(coreID string, change func(e Entry, ok bool, err error) (Entry, bool)) error {
	if _, err := s.path(coreID); err != nil {
		return err
	}
	s.io.Lock()
	defer s.io.Unlock()
	next, save := change(s.getLocked(coreID))
	if !save {
		return nil
	}
	if next.Core.CoreID != coreID {
		return fmt.Errorf("coreinfo: update of %s names core %q", coreID, next.Core.CoreID)
	}
	return s.putLocked(next)
}

// putLocked is Put with io held.
func (s *Store) putLocked(e Entry) error {
	p, err := s.path(e.Core.CoreID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".entry-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmp.Name(), p); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache[e.Core.CoreID] = cached{entry: e, ok: true}
	if s.ids != nil {
		s.ids[e.Core.CoreID] = true
	}
	s.mu.Unlock()
	return nil
}

// Get returns the recorded entry for coreID. ok is false when the core has
// no entry. Unknown fields are ignored, so entries written by newer kit
// software stay readable after a rollback.
func (s *Store) Get(coreID string) (Entry, bool, error) {
	if s != nil && s.dir == "" && s.ids != nil {
		if !coreIDRE.MatchString(coreID) {
			return Entry{}, false, fmt.Errorf("coreinfo: invalid core id %q", coreID)
		}
		c, _ := s.cached(coreID)
		return c.entry, c.ok, nil
	}
	if _, err := s.path(coreID); err != nil {
		return Entry{}, false, err
	}
	if c, hit := s.cached(coreID); hit {
		return c.entry, c.ok, nil
	}
	s.io.Lock()
	defer s.io.Unlock()
	return s.getLocked(coreID)
}

// getLocked is Get with io held.
func (s *Store) getLocked(coreID string) (Entry, bool, error) {
	p, err := s.path(coreID)
	if err != nil {
		return Entry{}, false, err
	}
	if c, hit := s.cached(coreID); hit {
		return c.entry, c.ok, nil
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		s.remember(coreID, Entry{}, false)
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, err
	}
	var e Entry
	if err := json.Unmarshal(data, &e); err != nil {
		return Entry{}, false, fmt.Errorf("coreinfo: %s: %w", coreID, err)
	}
	if e.Core.CoreID != coreID {
		return Entry{}, false, fmt.Errorf("coreinfo: %s: entry names core %q", coreID, e.Core.CoreID)
	}
	s.remember(coreID, e, true)
	return e, true, nil
}

func (s *Store) cached(coreID string) (cached, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cache[coreID]
	return c, ok
}

func (s *Store) remember(coreID string, e Entry, ok bool) {
	s.mu.Lock()
	s.cache[coreID] = cached{entry: e, ok: ok}
	s.mu.Unlock()
}

// Released reports whether a core's recorded catalog entry puts it in a
// planned release (v1 or v2). A core with no entry is held back: it was
// sideloaded, or its catalog sets no scope. A nil store holds nothing.
func (s *Store) Released(coreID string) bool {
	if s == nil {
		return false
	}
	e, ok, err := s.Get(coreID)
	if err != nil || !ok {
		return false
	}
	switch e.Core.ReleaseScope {
	case corecatalog.ReleaseV1, corecatalog.ReleaseV2:
		return true
	default:
		return false
	}
}

// Listed reports whether a launcher lists a core by default: one in a planned
// release, or a held-back one that is installed.
func (s *Store) Listed(coreID string) bool {
	if s.Released(coreID) {
		return true
	}
	if s == nil {
		return false
	}
	e, ok, err := s.Get(coreID)
	return err == nil && ok && e.Installed
}

// Uninstalled records that a core was removed, so a held-back one is no
// longer listed. A core with no entry has nothing to change.
func (s *Store) Uninstalled(coreID string) error {
	var readErr error
	err := s.Update(coreID, func(e Entry, ok bool, err error) (Entry, bool) {
		readErr = err
		if err != nil || !ok || !e.Installed {
			return Entry{}, false
		}
		e.Installed = false
		return e, true
	})
	return errors.Join(readErr, err)
}
