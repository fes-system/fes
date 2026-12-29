// Package kitdev keeps a kit's developer mode: whether the kit offers itself
// to the shared test pool, and whether the person at the kit is holding it.
//
// Both live in one small JSON file on the card's FAT, so a developer can also
// add the file to a freshly flashed card. The kit is never in the pool without
// that file. The pool reads the same file before it claims the kit, and names
// the job that has it in UserPath, which a restart clears.
package kitdev

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"unicode"

	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
)

const (
	// DefaultPath is the saved choice.
	DefaultPath = "/media/fat/fogcast/dev-mode.json"
	// DefaultUserPath names the pool job using the kit.
	DefaultUserPath = "/run/fogcast/dev-user"
	// poolUpdatesPath is on a kit whose software only the test pool updates.
	poolUpdatesPath = "/media/fat/fogcast/pool-updates"
)

// PoolUpdates reports whether only the test pool updates this kit. The pool
// restores a kit to the software it recorded, so an update the kit takes on its
// own would put it off that record. The pool's updater adds the file. A person
// can still install an update from Settings.
func PoolUpdates() bool {
	_, err := os.Stat(poolUpdatesPath)
	return err == nil
}

const maxFile = 4096

// maxUserRunes bounds a job's name so it fits in Home's footer.
const maxUserRunes = 32

// ErrOff is a hold asked of a kit that is not in developer mode.
var ErrOff = errors.New("the kit is not in developer mode")

// Settings is the saved choice. Hold keeps new pool jobs off the kit; a job
// that already has it finishes first.
type Settings struct {
	Enabled bool `json:"enabled"`
	Hold    bool `json:"hold"`
}

// State is the choice in force and the pool job using the kit, if any.
type State struct {
	Settings
	User string `json:"user,omitempty"`
}

// Store reads and saves developer mode.
type Store struct {
	path, userPath string
	mu             sync.Mutex

	// OnSwitch, when set, runs after developer mode was turned on or off.
	OnSwitch func()
}

// New returns a Store on the given files.
func New(path, userPath string) *Store { return &Store{path: path, userPath: userPath} }

// State reads the files afresh, because the pool writes one of them. A file
// that cannot be read as a choice is an error and leaves developer mode off.
func (s *Store) State() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.read()
	if err != nil || !settings.Enabled {
		return State{}, err
	}
	return State{Settings: settings, User: s.user()}, nil
}

// Set saves the choice. Leaving developer mode also ends a hold.
func (s *Store) Set(settings Settings) (State, error) {
	if settings.Hold && !settings.Enabled {
		return State{}, ErrOff
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return State{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A broken file counts as off, as it does everywhere else.
	before, _ := s.read()
	if err := atomicwrite.WriteFile(s.path, append(data, '\n'), 0o600); err != nil {
		return State{}, fmt.Errorf("save developer mode: %w", err)
	}
	if s.OnSwitch != nil && before.Enabled != settings.Enabled {
		s.OnSwitch()
	}
	if !settings.Enabled {
		return State{}, nil
	}
	return State{Settings: settings, User: s.user()}, nil
}

func (s *Store) read() (Settings, error) {
	data, err := readSmall(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("read developer mode: %w", err)
	}
	var settings Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		return Settings{}, fmt.Errorf("read developer mode: %w", err)
	}
	return settings, nil
}

func (s *Store) user() string {
	data, err := readSmall(s.userPath)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) && r != unicode.ReplacementChar {
			return r
		}
		return -1
	}, line))
	if runes := []rune(line); len(runes) > maxUserRunes {
		line = strings.TrimSpace(string(runes[:maxUserRunes]))
	}
	return line
}

func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxFile))
}
