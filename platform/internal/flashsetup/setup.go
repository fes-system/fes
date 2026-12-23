// Package flashsetup changes a new DE25-Nano's boot flash from Terasic's
// factory contents to the FES contents, once, from a running Linux.
//
// It accepts only the known factory contents, keeps a verified copy of them on
// the card first, reads back everything it writes, and puts the old contents
// back if a write fails. It never restarts the board.
package flashsetup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"syscall"
)

const (
	flashSize = 16 << 20
	blockSize = 4096
	tries     = 3
)

// Flash reads and writes whole blocks. WriteBlock returns only after the
// block was read back and matches.
type Flash interface {
	ReadBlock(block int, to []byte) error
	WriteBlock(block int, data []byte) error
}

// Backup keeps the factory contents. Save returns only after the saved copy
// was read back from the card and matches.
type Backup interface {
	Load(sha string) ([]byte, error)
	Save(data []byte, sha string) error
}

// Manifest comes from scripts/de25_flash_table.py. Blocks holds every block
// that differs, in the order in which they are written.
type Manifest struct {
	Format        int    `json:"format"`
	FactorySHA256 string `json:"factory_sha256"`
	TargetSHA256  string `json:"target_sha256"`
	Blocks        []struct {
		Block         int    `json:"block"`
		FactorySHA256 string `json:"factory_sha256"`
	} `json:"blocks"`
}

// State is what the flash holds, or how a change ended.
type State string

const (
	// Factory is exactly the known factory contents.
	Factory State = "factory"
	// Installed is exactly the FES contents.
	Installed State = "installed"
	// Interrupted is a change that was cut off part way.
	Interrupted State = "interrupted"
	// Unknown is anything else. It is never written.
	Unknown State = "unknown"
	// Restored means the change failed and the old contents are back, verified.
	Restored State = "restored"
	// Broken means the flash holds neither set and the board must stay on.
	Broken State = "broken"
	// NoReply means the flash stopped answering and can't be used until the
	// next power-on. Its contents are not known.
	NoReply State = "no-reply"
)

// Setup runs the check and the change. It is not safe for concurrent use.
type Setup struct {
	Flash    Flash
	Backup   Backup
	Progress func(step string, done, total int)

	manifest Manifest
	target   []byte
	began    bool // this process has started writing
}

// New checks that the manifest and the new contents belong together.
func New(manifest io.Reader, target []byte) (*Setup, error) {
	s := &Setup{target: target, Progress: func(string, int, int) {}}
	decoder := json.NewDecoder(io.LimitReader(manifest, 4<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s.manifest); err != nil {
		return nil, fmt.Errorf("flash manifest: %w", err)
	}
	if s.manifest.Format != 1 || len(s.manifest.Blocks) == 0 {
		return nil, errors.New("flash manifest: unknown format or no blocks")
	}
	seen := map[int]bool{}
	for _, b := range s.manifest.Blocks {
		if b.Block < 0 || b.Block >= flashSize/blockSize || seen[b.Block] {
			return nil, fmt.Errorf("flash manifest: bad block %d", b.Block)
		}
		seen[b.Block] = true
	}
	if len(target) != flashSize || digest(target) != s.manifest.TargetSHA256 {
		return nil, errors.New("new flash contents do not match the manifest")
	}
	return s, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func at(image []byte, block int) []byte {
	return image[block*blockSize : (block+1)*blockSize]
}

func gone(err error) bool {
	return errors.Is(err, syscall.ETIMEDOUT) || errors.Is(err, syscall.ESHUTDOWN)
}

func (s *Setup) readAll(step string) ([]byte, error) {
	image := make([]byte, flashSize)
	for n := 0; n < flashSize/blockSize; n++ {
		if n%64 == 0 {
			s.Progress(step, n, flashSize/blockSize)
		}
		var err error
		for try := 0; try < tries; try++ {
			if err = s.Flash.ReadBlock(n, at(image, n)); err == nil || gone(err) {
				break
			}
		}
		if err != nil {
			return nil, fmt.Errorf("read flash block %d: %w", n, err)
		}
	}
	return image, nil
}

// Check reads the whole flash twice and says what it holds.
func (s *Setup) Check() (State, error) {
	state, _, err := s.check()
	return state, err
}

func (s *Setup) check() (State, []byte, error) {
	first, err := s.readAll("Reading the flash")
	if err != nil {
		return failed(err), nil, err
	}
	second, err := s.readAll("Reading the flash again")
	if err != nil {
		return failed(err), nil, err
	}
	if !bytes.Equal(first, second) {
		return Unknown, nil, errors.New("two reads of the flash differ")
	}
	return s.classify(first), first, nil
}

func failed(err error) State {
	if gone(err) {
		return NoReply
	}
	return Unknown
}

// classify allows one damaged block: writes go one block at a time, so a
// power cut can damage only the block in hand.
func (s *Setup) classify(image []byte) State {
	switch digest(image) {
	case s.manifest.FactorySHA256:
		return Factory
	case s.manifest.TargetSHA256:
		return Installed
	}
	overlay := bytes.Clone(image)
	damaged := 0
	for _, b := range s.manifest.Blocks {
		now := at(image, b.Block)
		if !bytes.Equal(now, at(s.target, b.Block)) && digest(now) != b.FactorySHA256 {
			damaged++
		}
		copy(at(overlay, b.Block), at(s.target, b.Block))
	}
	// Every block outside the change must still be as we know it.
	if digest(overlay) != s.manifest.TargetSHA256 || damaged > 1 && !s.began {
		return Unknown
	}
	return Interrupted
}

// Install makes the change. It checks the flash again itself, so it can't act
// on an old answer. The error says why the state is not Installed.
func (s *Setup) Install() (State, error) {
	state, image, err := s.check()
	if err != nil {
		return state, err
	}
	var old []byte
	switch state {
	case Installed:
		return Installed, nil
	case Factory:
		s.Progress("Saving the old contents on the card", 0, 1)
		if err := s.Backup.Save(image, s.manifest.FactorySHA256); err != nil {
			return Factory, fmt.Errorf("save the old contents: %w", err)
		}
		old = bytes.Clone(image)
	case Interrupted:
		// Going on is the safe direction, so a lost backup does not stop it.
		// Without one there is no way back if a write then fails.
		if old, err = s.Backup.Load(s.manifest.FactorySHA256); err != nil {
			old = nil
		}
	default:
		return state, errors.New("the flash holds something this setup does not know")
	}

	s.began = true
	for i, b := range s.manifest.Blocks {
		s.Progress("Writing", i, len(s.manifest.Blocks))
		if bytes.Equal(at(image, b.Block), at(s.target, b.Block)) {
			continue
		}
		if err := s.write(b.Block, s.target); err != nil {
			return s.restore(old, fmt.Errorf("write flash block %d: %w", b.Block, err))
		}
	}
	after, err := s.readAll("Checking everything")
	if err != nil {
		return s.restore(old, err)
	}
	if digest(after) != s.manifest.TargetSHA256 {
		return s.restore(old, errors.New("the flash differs after writing"))
	}
	return Installed, nil
}

func (s *Setup) write(block int, from []byte) error {
	var err error
	for try := 0; try < tries; try++ {
		if err = s.Flash.WriteBlock(block, at(from, block)); err == nil || gone(err) {
			break
		}
	}
	return err
}

// restore puts the old contents back in reverse order, so the parts that were
// changed last, and that need the others, are whole again first.
func (s *Setup) restore(old []byte, cause error) (State, error) {
	if gone(cause) {
		return NoReply, cause
	}
	if old == nil {
		return Broken, fmt.Errorf("%w; no copy of the old contents on the card", cause)
	}
	total := len(s.manifest.Blocks)
	for i := total - 1; i >= 0; i-- {
		s.Progress("Putting the old contents back", total-1-i, total)
		if err := s.write(s.manifest.Blocks[i].Block, old); err != nil {
			if gone(err) {
				return NoReply, fmt.Errorf("%w; then %w", cause, err)
			}
			// Go on: the final check decides.
		}
	}
	after, err := s.readAll("Checking the old contents")
	if err != nil {
		if gone(err) {
			return NoReply, fmt.Errorf("%w; then %w", cause, err)
		}
		return Broken, fmt.Errorf("%w; then %w", cause, err)
	}
	if digest(after) != s.manifest.FactorySHA256 {
		return Broken, fmt.Errorf("%w; the old contents could not be put back", cause)
	}
	s.began = false
	return Restored, cause
}
