// Package flashsetup changes a DE25-Nano's boot flash to the FES contents, from
// a running Linux: from Terasic's factory contents, or, only if the user asks
// for exactly that, from contents that it does not know.
//
// It keeps a verified copy of the old contents on the card first, reads back
// everything it writes, and puts the old contents back if a write fails. It
// never restarts the board.
package flashsetup

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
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

// Backup keeps old contents in files. Save returns only after the saved copy
// was read back from the card and matches. Unknown lists the SHA-256 of each
// saved copy that is not the factory's.
type Backup interface {
	Load(name, sha string) ([]byte, error)
	Save(name string, data []byte, sha string) error
	Unknown() []string
}

const factoryName = "factory-flash.bin"

func unknownName(sha string) string { return "flash-" + sha + ".bin" }

// Manifest comes from scripts/de25_flash_table.py. The parts hold every block
// that differs, in the order in which they are written; the first part is the
// new main image. For unknown contents the setup makes one itself, with those
// contents in the place of the factory's.
type Manifest struct {
	Format        int    `json:"format"`
	FactorySHA256 string `json:"factory_sha256"`
	TargetSHA256  string `json:"target_sha256"`
	Parts         []Part `json:"parts"`
}

// Part is a range that changes together. With HeaderLast, the last block in
// the list is the first one of a firmware copy: it is made blank before the
// others change and written after them.
type Part struct {
	HeaderLast bool `json:"header_last"`
	// First and End are the whole range, with the blocks that do not differ.
	First  int             `json:"first"`
	End    int             `json:"end"`
	Blocks []ManifestBlock `json:"blocks"`
}

// ManifestBlock names one block and what the factory put there.
type ManifestBlock struct {
	Block         int    `json:"block"`
	FactorySHA256 string `json:"factory_sha256"`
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
	// Unknown is anything else, such as older FES contents. It is written only
	// if the user asked to replace it.
	Unknown State = "unknown"
	// Unsure is a quick look that needs the full check.
	Unsure State = "unsure"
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
	// Safe is asked right before the first write. An error stops the change there.
	Safe func() error
	// Resume says that the user allowed a change which has not ended. Only then
	// is a mixture of unknown contents and ours finished without a new yes.
	Resume bool

	known    Manifest        // from the factory contents
	manifest Manifest        // from the contents that are being changed
	blocks   []ManifestBlock // of all parts
	headers  map[int]bool    // blocks that may be blank during the change
	target   []byte
	began    bool // this process has started writing
	resumed  bool // a change from unknown contents that an earlier start began
}

// New checks that the manifest and the new contents belong together.
func New(manifest io.Reader, target []byte) (*Setup, error) {
	s := &Setup{target: target, Progress: func(string, int, int) {}, Safe: func() error { return nil }}
	decoder := json.NewDecoder(io.LimitReader(manifest, 4<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s.known); err != nil {
		return nil, fmt.Errorf("flash manifest: %w", err)
	}
	s.use(s.known)
	if s.known.Format != 2 || len(s.blocks) == len(s.headers) || s.known.Parts[0].HeaderLast {
		return nil, errors.New("flash manifest: unknown format or no blocks")
	}
	seen := map[int]bool{}
	ranged := map[int]bool{}
	for _, part := range s.known.Parts {
		if part.First < 0 || part.End > flashSize/blockSize || part.First >= part.End {
			return nil, fmt.Errorf("flash manifest: bad range %d to %d", part.First, part.End)
		}
		for n := part.First; n < part.End; n++ {
			if ranged[n] {
				return nil, fmt.Errorf("flash manifest: block %d is in two ranges", n)
			}
			ranged[n] = true
		}
		for _, b := range part.Blocks {
			if b.Block < part.First || b.Block >= part.End || seen[b.Block] {
				return nil, fmt.Errorf("flash manifest: bad block %d", b.Block)
			}
			seen[b.Block] = true
		}
		if part.HeaderLast && (len(part.Blocks) == 0 || part.Blocks[len(part.Blocks)-1].Block != part.First) {
			return nil, fmt.Errorf("flash manifest: the first block of the copy at %d is not last", part.First)
		}
	}
	if len(target) != flashSize || digest(target) != s.manifest.TargetSHA256 {
		return nil, errors.New("new flash contents do not match the manifest")
	}
	return s, nil
}

// use selects the change to make.
func (s *Setup) use(manifest Manifest) {
	s.manifest, s.blocks, s.headers = manifest, nil, map[int]bool{}
	for _, part := range manifest.Parts {
		s.blocks = append(s.blocks, part.Blocks...)
		if part.HeaderLast && len(part.Blocks) > 0 {
			s.headers[part.Blocks[len(part.Blocks)-1].Block] = true
		}
	}
}

// from describes the change from unknown contents. They can differ from ours
// anywhere. First comes the new main image with everything above it, so that it
// is complete before a firmware copy names it. Then the copies as usual. What
// lies outside the copies below the new main image comes last: the old main
// image is usually there, and it is of use as long as the old copy 1 is.
func (s *Setup) from(old []byte) Manifest {
	change := Manifest{FactorySHA256: digest(old), TargetSHA256: s.known.TargetSHA256}
	inCopy := map[int]bool{}
	for _, part := range s.known.Parts[1:] {
		for n := part.First; n < part.End; n++ {
			inCopy[n] = true
		}
	}
	collect := func(first, end int, copies bool) (blocks []ManifestBlock) {
		for n := first; n < end; n++ {
			if inCopy[n] == copies && !bytes.Equal(at(old, n), at(s.target, n)) {
				blocks = append(blocks, ManifestBlock{n, digest(at(old, n))})
			}
		}
		return blocks
	}
	start := s.known.Parts[0].First
	add := func(headerLast bool, blocks []ManifestBlock) {
		if len(blocks) > 0 {
			change.Parts = append(change.Parts, Part{HeaderLast: headerLast, Blocks: blocks})
		}
	}
	add(false, collect(start, flashSize/blockSize, false))
	for _, part := range s.known.Parts[1:] {
		blocks := collect(part.First, part.End, true)
		if part.HeaderLast && len(blocks) > 0 {
			// Also if the first block stays the same: it is blank meanwhile.
			if blocks[0].Block == part.First {
				blocks = blocks[1:]
			}
			blocks = append(blocks, ManifestBlock{part.First, digest(at(old, part.First))})
		}
		add(part.HeaderLast, blocks)
	}
	add(false, collect(0, start, false))
	return change
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var blank = bytes.Repeat([]byte{0xff}, blockSize)

func at(image []byte, block int) []byte {
	return image[block*blockSize : (block+1)*blockSize]
}

func gone(err error) bool {
	return errors.Is(err, syscall.ETIMEDOUT) || errors.Is(err, syscall.ESHUTDOWN)
}

func (s *Setup) read(block int) ([]byte, error) {
	data := make([]byte, blockSize)
	var err error
	for try := 0; try < tries; try++ {
		if err = s.Flash.ReadBlock(block, data); err == nil || gone(err) {
			break
		}
	}
	return data, err
}

// Look reads a few blocks, for every start of every board. The parts are
// written in order and put back in reverse, so a change that was cut off is
// always new blocks, at most one damaged one, then old ones. Anything else is
// not ours to change: older FES contents, for example, already hold the new
// firmware copies but not the new main image. The full check still decides
// before any write.
func (s *Setup) Look() (State, error) {
	const samples = 8
	next := byte('n')
	for i := range samples {
		b := s.blocks[i*(len(s.blocks)-1)/(samples-1)]
		if s.headers[b.Block] {
			continue // blank for part of the change
		}
		data, err := s.read(b.Block)
		if err != nil {
			return failed(err), err
		}
		is := byte('d') // damaged, or something else
		if bytes.Equal(data, at(s.target, b.Block)) {
			is = 'n'
		} else if digest(data) == b.FactorySHA256 {
			is = 'o'
		}
		if next == 'o' && is != 'o' {
			return Unknown, nil
		}
		if is != 'n' {
			next = 'o'
		}
	}
	if next == 'n' {
		return Installed, nil
	}
	return Unsure, nil
}

// FPGAFirst says whether the flash starts the FPGA before the processor. Then
// Linux can't load cores. The first firmware copy may name the main image's
// address; the main image names its first section.
func (s *Setup) FPGAFirst() bool {
	const pointer, usual, name = 0x1f08, 0x200000, 12
	first, err := s.read(pointer / blockSize)
	if err != nil {
		return false
	}
	address := binary.LittleEndian.Uint64(first[pointer%blockSize:])
	if address == 0 {
		address = usual
	}
	if address%blockSize != 0 || address >= flashSize {
		return false
	}
	main, err := s.read(int(address / blockSize))
	return err == nil && string(main[name:name+4]) == "IO\x00\x00"
}

func (s *Setup) readAll(step string) ([]byte, error) {
	image := make([]byte, flashSize)
	for n := 0; n < flashSize/blockSize; n++ {
		if n%64 == 0 {
			s.Progress(step, n, flashSize/blockSize)
		}
		data, err := s.read(n)
		if err != nil {
			return nil, fmt.Errorf("read flash block %d: %w", n, err)
		}
		copy(at(image, n), data)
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
	state := s.classify(first)
	if state == Unknown && s.Resume {
		state = s.resume(first)
	}
	return state, first, nil
}

// resume looks for the saved contents from which an unfinished change began.
func (s *Setup) resume(image []byte) State {
	before := s.manifest
	for _, sha := range s.Backup.Unknown() {
		old, err := s.Backup.Load(unknownName(sha), sha)
		if err != nil {
			continue
		}
		s.use(s.from(old))
		if s.classify(image) == Interrupted {
			s.resumed = true
			return Interrupted
		}
	}
	s.use(before)
	return Unknown
}

func failed(err error) State {
	if gone(err) {
		return NoReply
	}
	return Unknown
}

func (s *Setup) classify(image []byte) State {
	switch digest(image) {
	case s.known.FactorySHA256:
		return Factory
	case s.known.TargetSHA256:
		return Installed
	case s.manifest.FactorySHA256:
		return Unknown // whole, and nothing of ours in it
	}
	overlay := bytes.Clone(image)
	for _, b := range s.blocks {
		copy(at(overlay, b.Block), at(s.target, b.Block))
	}
	// Every block outside the change must still be as we know it.
	if digest(overlay) != s.manifest.TargetSHA256 || !s.began && !s.cutOff(image) {
		return Unknown
	}
	return Interrupted
}

// cutOff says whether a power cut can have left this. An unfinished change goes
// on without a new yes, so nothing else may pass for one. Writes go one block at
// a time in a fixed order, and back in reverse: first new blocks, then at most
// one damaged one, then old ones. While a firmware copy is a mixture, its first
// block is blank. If no block is new, only the note on the card tells a change of
// ours from other contents that differ in one block.
func (s *Setup) cutOff(image []byte) bool {
	begun, behind, damaged := false, false, 0 // behind: past the last new block
	for _, part := range s.manifest.Parts {
		partNew, partOther, partDamaged, before := false, false, false, behind
		for i, b := range part.Blocks {
			now := at(image, b.Block)
			isNew, isOld := bytes.Equal(now, at(s.target, b.Block)), digest(now) == b.FactorySHA256
			header := part.HeaderLast && i == len(part.Blocks)-1
			if header {
				// It is touched only after every part before this one is new.
				if before && !isOld {
					return false
				}
				if bytes.Equal(now, blank) {
					behind = true
					continue
				}
				if partNew && partOther || partDamaged || partNew && isOld && !isNew {
					return false
				}
			}
			switch {
			case isNew && isOld:
			case isNew:
				if behind {
					return false
				}
				begun, partNew = true, true
			case isOld:
				behind, partOther = true, true
			default:
				damaged++
				if behind && !header || damaged > 1 {
					return false
				}
				behind, partOther, partDamaged = true, true, true
			}
		}
	}
	return begun || s.Resume
}

// Install makes the change. It checks the flash again itself, so it can't act
// on an old answer. Unknown contents are changed only with replace, which
// stands for the user's yes to exactly that. The error says why the state is not
// Installed.
func (s *Setup) Install(replace bool) (State, error) {
	state, image, err := s.check()
	if err != nil {
		return state, err
	}
	var old []byte
	switch {
	case state == Installed:
		return Installed, nil
	case state == Factory || state == Unknown && replace:
		if state == Factory {
			s.use(s.known)
		} else {
			s.use(s.from(image))
		}
		s.resumed = false
		s.Progress("Saving the old contents on the card", 0, 1)
		if err := s.Backup.Save(s.backupName(), image, s.manifest.FactorySHA256); err != nil {
			return state, fmt.Errorf("save the old contents: %w", err)
		}
		old = image
	case state == Interrupted:
		// Going on is the safe direction, so a lost backup does not stop it.
		// Without one there is no way back if a write then fails. Nor is there
		// one from an earlier start to unknown contents: the driver only takes
		// back what it has seen itself, and stopping halfway is worse than
		// leaving a firmware copy that is whole.
		if !s.resumed {
			if old, err = s.Backup.Load(s.backupName(), s.manifest.FactorySHA256); err != nil {
				old = nil
			}
		}
	default:
		return state, errors.New("the flash holds something this setup does not know")
	}

	if err := s.Safe(); err != nil {
		return state, fmt.Errorf("nothing was written: %w", err)
	}
	s.began = true
	done := 0
	for _, part := range s.manifest.Parts {
		if err := s.change(part, s.target, "Writing", &done); err != nil {
			return s.restore(old, err)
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

func (s *Setup) backupName() string {
	if s.manifest.FactorySHA256 == s.known.FactorySHA256 {
		return factoryName
	}
	return unknownName(s.manifest.FactorySHA256)
}

// change writes one part, unless the flash already holds it.
func (s *Setup) change(part Part, to []byte, step string, done *int) error {
	same := true
	for _, b := range part.Blocks {
		now, err := s.read(b.Block)
		if gone(err) {
			return err
		}
		same = same && err == nil && bytes.Equal(now, at(to, b.Block))
	}
	if same {
		*done += len(part.Blocks)
		return nil
	}
	if part.HeaderLast {
		if err := s.write(part.Blocks[len(part.Blocks)-1].Block, blank); err != nil {
			return err
		}
	}
	for _, b := range part.Blocks {
		s.Progress(step, *done, len(s.blocks))
		if err := s.write(b.Block, at(to, b.Block)); err != nil {
			return err
		}
		*done++
	}
	return nil
}

func (s *Setup) write(block int, data []byte) error {
	var err error
	for try := 0; try < tries; try++ {
		if err = s.Flash.WriteBlock(block, data); err == nil {
			return nil
		} else if gone(err) {
			break
		}
	}
	return fmt.Errorf("write flash block %d: %w", block, err)
}

// restore puts the old contents back in reverse order, so the parts that were
// changed last, and that need the others, are whole again first.
func (s *Setup) restore(old []byte, cause error) (State, error) {
	if gone(cause) {
		return NoReply, cause
	}
	if old == nil {
		return Broken, fmt.Errorf("%w; the old contents can't be put back", cause)
	}
	done := 0
	for _, part := range slices.Backward(s.manifest.Parts) {
		// In reverse, but the first block of a copy still comes last.
		part.Blocks = slices.Clone(part.Blocks)
		if part.HeaderLast {
			slices.Reverse(part.Blocks[:len(part.Blocks)-1])
		} else {
			slices.Reverse(part.Blocks)
		}
		if err := s.change(part, old, "Putting the old contents back", &done); err != nil {
			if gone(err) {
				return NoReply, fmt.Errorf("%w; then %w", cause, err)
			}
			// Leave the parts before this one alone: they still belong to
			// the new contents, which may be whole on another copy.
			return Broken, fmt.Errorf("%w; then %w", cause, err)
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
