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

	"github.com/DeanoC/FogCast/corecatalog"
)

// Same shape the catalog accepts for core_id; it is also a safe file name.
var coreIDRE = regexp.MustCompile(`^(?:fes|mister|community)\.[a-z0-9][a-z0-9.-]{0,63}$`)

// Entry is one installed core's catalog entry and where it came from.
type Entry struct {
	SourceID  string             `json:"source_id"`
	PackageID string             `json:"package_id"`
	Core      corecatalog.CoreV2 `json:"core"`
}

// Store is a directory of entries, one file per core id.
type Store struct {
	dir string
}

// New returns a store rooted at dir. The directory is created on first Put.
func New(dir string) *Store {
	return &Store{dir: dir}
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
	return os.Rename(tmp.Name(), p)
}

// Get returns the recorded entry for coreID. ok is false when the core has
// no entry. Unknown fields are ignored, so entries written by newer kit
// software stay readable after a rollback.
func (s *Store) Get(coreID string) (Entry, bool, error) {
	p, err := s.path(coreID)
	if err != nil {
		return Entry{}, false, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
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
	return e, true, nil
}
