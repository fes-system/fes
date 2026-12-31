package flashsetup

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The test layout: a firmware copy of two blocks at 0, 512K, 1M and 1.5M, the
// factory main image at 2M and the new one at 4M. The main image is written
// first, then copy 1 with its first block last, then the other copies.
var (
	copies  = []int{0, 128, 256, 384}
	newMain = []int{1024, 1025, 1026, 1027}
	oldMain = []int{512, 513, 514}
)

// Four for the main image, three for copy 1 and six for the others. Contents
// without the factory's main image erase that one last, in three more.
const (
	allWrites    = 13
	allWithErase = allWrites + 3
)

func fill(image []byte, block int, seed byte) {
	for i := range at(image, block) {
		at(image, block)[i] = seed + byte(i*7) + byte(block)
	}
}

func fixture(t testing.TB) (factory, target []byte, manifest string) {
	t.Helper()
	return layout(t, false)
}

// layout also makes the contents without the factory's main image.
func layout(t testing.TB, eraseOldMain bool) (factory, target []byte, manifest string) {
	t.Helper()
	factory = bytes.Repeat([]byte{0xff}, flashSize)
	for _, c := range copies {
		fill(factory, c, 1)
		fill(factory, c+1, 2)
	}
	for _, b := range oldMain {
		fill(factory, b, 3)
	}
	target = bytes.Clone(factory)
	for _, b := range newMain {
		fill(target, b, 4)
	}
	for _, c := range copies {
		fill(target, c, 5)
		fill(target, c+1, 6)
	}
	part := func(headerLast bool, first, end int, blocks ...int) Part {
		p := Part{HeaderLast: headerLast, First: first, End: end}
		for _, b := range blocks {
			p.Blocks = append(p.Blocks, ManifestBlock{b, digest(at(factory, b))})
		}
		return p
	}
	parts := []Part{
		part(false, 1024, 1030, newMain...),
		part(true, 0, 128, 1, 0),
		part(false, 128, 512, 128, 129, 256, 257, 384, 385),
	}
	if eraseOldMain {
		for _, b := range oldMain {
			copy(at(target, b), blank)
		}
		parts = append(parts, part(false, 512, 838, oldMain...))
	}
	raw, err := json.Marshal(Manifest{2, digest(factory), digest(target), parts})
	if err != nil {
		t.Fatal(err)
	}
	return factory, target, string(raw)
}

type powerCut struct{}

// simFlash cuts the power at one of four points inside write number cutAt.
type simFlash struct {
	image      []byte
	factory    []byte
	target     []byte
	writes     int
	cutAt      int // 1 is the first write; 0 never
	cutPhase   int
	fail       func(block, write int, data []byte) error
	readErr    func(block int) error
	badWrites  []int
	everyWrite func()
	before     map[int][]byte // what the driver saw before its first change; a restart forgets it
}

func (f *simFlash) ReadBlock(block int, to []byte) error {
	if f.readErr != nil {
		if err := f.readErr(block); err != nil {
			return err
		}
	}
	copy(to, at(f.image, block))
	return nil
}

func (f *simFlash) WriteBlock(block int, data []byte) error {
	now := at(f.image, block)
	if bytes.Equal(now, data) {
		return nil
	}
	// The same rule as the driver's.
	if !bytes.Equal(data, at(f.factory, block)) && !bytes.Equal(data, at(f.target, block)) && !(block == 0 && bytes.Equal(data, blank)) &&
		(f.before[block] == nil || !bytes.Equal(data, f.before[block])) {
		f.badWrites = append(f.badWrites, block)
		return syscall.EPERM
	}
	if f.before == nil {
		f.before = map[int][]byte{}
	}
	if f.before[block] == nil {
		f.before[block] = bytes.Clone(now)
	}
	f.writes++
	for phase := range 4 {
		switch phase {
		case 0:
			copy(now[:blockSize/2], bytes.Repeat([]byte{0xff}, blockSize/2))
		case 1:
			copy(now, bytes.Repeat([]byte{0xff}, blockSize))
		case 2:
			copy(now[:blockSize/2], data)
		case 3:
			copy(now, data)
		}
		if f.everyWrite != nil {
			f.everyWrite()
		}
		if f.writes == f.cutAt && f.cutPhase == phase {
			panic(powerCut{})
		}
		if phase == 1 && f.fail != nil {
			if err := f.fail(block, f.writes, data); err != nil {
				return err
			}
		}
	}
	return nil
}

type memBackup struct {
	name    string
	data    []byte
	saveErr error
}

func (b *memBackup) Unknown() []string {
	if b.data == nil || b.name == factoryName {
		return nil
	}
	return []string{digest(b.data)}
}

func (b *memBackup) Load(name, sha string) ([]byte, error) {
	if b.data == nil || name != b.name || digest(b.data) != sha {
		return nil, errors.New("no copy")
	}
	return bytes.Clone(b.data), nil
}

func (b *memBackup) Save(name string, data []byte, sha string) error {
	if b.saveErr != nil {
		return b.saveErr
	}
	b.name, b.data = name, bytes.Clone(data)
	return nil
}

func newSetup(t testing.TB, flash Flash, backup Backup, target []byte, manifest string) *Setup {
	t.Helper()
	s, err := New(strings.NewReader(manifest), target)
	if err != nil {
		t.Fatal(err)
	}
	s.Flash, s.Backup = flash, backup
	return s
}

func install(s *Setup, replace bool) (state State, err error, cut bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(powerCut); !ok {
				panic(r)
			}
			cut = true
		}
	}()
	state, err = s.Install(replace)
	return state, err, false
}

// starts says whether one whole set is on the flash, if the board can fall
// back to a later firmware copy.
func starts(f *simFlash) bool {
	same := func(from []byte, blocks ...int) bool {
		for _, b := range blocks {
			if !bytes.Equal(at(f.image, b), at(from, b)) {
				return false
			}
		}
		return true
	}
	for _, c := range copies {
		if same(f.factory, c, c+1) && same(f.factory, oldMain...) || same(f.target, c, c+1) && same(f.target, newMain...) {
			return true
		}
	}
	return false
}

// half says whether copy 1 has a whole first block and other contents that do
// not belong to it.
func half(f *simFlash) bool {
	for _, from := range [][]byte{f.factory, f.target} {
		if bytes.Equal(at(f.image, 0), at(from, 0)) && !bytes.Equal(at(f.image, 1), at(from, 1)) {
			return true
		}
	}
	return false
}

func TestInstall(t *testing.T) {
	factory, target, manifest := fixture(t)
	flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target}
	backup := &memBackup{}
	flash.everyWrite = func() {
		if !bytes.Equal(backup.data, factory) {
			t.Fatal("wrote before the backup was complete")
		}
	}
	s := newSetup(t, flash, backup, target, manifest)
	if state, err := s.Check(); state != Factory || err != nil || flash.writes != 0 {
		t.Fatal(state, err, flash.writes)
	}
	if state, err := s.Install(false); state != Installed || err != nil || !bytes.Equal(flash.image, target) {
		t.Fatal(state, err)
	}
	writes := flash.writes
	if state, err := s.Install(false); state != Installed || err != nil || flash.writes != writes {
		t.Fatal("a second run must change nothing", state, err)
	}
}

func TestPowerCutAtEveryStep(t *testing.T) {
	t.Run("factory main image stays", func(t *testing.T) { cutAtEveryStep(t, false, allWrites) })
	t.Run("factory main image erased last", func(t *testing.T) { cutAtEveryStep(t, true, allWithErase) })
}

func cutAtEveryStep(t *testing.T, eraseOldMain bool, last int) {
	factory, target, manifest := layout(t, eraseOldMain)
	for write := 1; write <= last; write++ {
		for phase := range 4 {
			// A last block that stays empty is complete once it is erased.
			whole := write == last && (phase == 3 || eraseOldMain && phase >= 1)
			t.Run(fmt.Sprintf("write %d phase %d", write, phase), func(t *testing.T) {
				t.Parallel()
				flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target, cutAt: write, cutPhase: phase}
				flash.everyWrite = func() {
					if !starts(flash) {
						t.Error("no whole set on the flash")
					}
					if half(flash) {
						t.Error("copy 1 looks usable but is not whole")
					}
				}
				backup := &memBackup{}
				if _, _, cut := install(newSetup(t, flash, backup, target, manifest), false); !cut {
					t.Fatal("no cut")
				}
				s := newSetup(t, flash, backup, target, manifest)
				if look, err := s.Look(); err != nil || look != Unsure && !(whole && look == Installed) {
					t.Fatal("quick look:", look, err)
				}
				s.Resume = true // the note on the card, made before the first write
				if whole != bytes.Equal(flash.image, target) {
					t.Fatal("complete too early or too late")
				}
				state, err := s.Check()
				want := Interrupted
				if write == 1 && phase < 2 {
					want = Factory // the first block was empty before too
				} else if whole {
					want = Installed
				}
				if state != want || err != nil {
					t.Fatal(state, err)
				}
				if state, err := s.Install(false); state != Installed || err != nil || !bytes.Equal(flash.image, target) {
					t.Fatal(state, err)
				}
			})
		}
	}
}

func TestInterruptedWithoutBackupGoesOn(t *testing.T) {
	factory, target, manifest := fixture(t)
	flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target, cutAt: 5, cutPhase: 2}
	install(newSetup(t, flash, &memBackup{}, target, manifest), false)
	if state, err := newSetup(t, flash, &memBackup{}, target, manifest).Install(false); state != Installed || err != nil {
		t.Fatal(state, err)
	}
}

func TestFailedWriteRestores(t *testing.T) {
	factory, target, manifest := fixture(t)
	for _, block := range []int{newMain[0], newMain[3], copies[0], copies[1] + 1, copies[3] + 1} {
		flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target}
		flash.fail = func(b, _ int, data []byte) error {
			if b == block && bytes.Equal(data, at(target, b)) {
				return syscall.EILSEQ
			}
			return nil
		}
		s := newSetup(t, flash, &memBackup{}, target, manifest)
		if state, err := s.Install(false); state != Restored || !errors.Is(err, syscall.EILSEQ) || !bytes.Equal(flash.image, factory) {
			t.Fatal(block, state, err)
		}
		flash.fail = nil
		if state, err := s.Install(false); state != Installed || err != nil {
			t.Fatal("try again:", state, err)
		}
	}
}

func TestPowerCutDuringRestore(t *testing.T) {
	factory, target, manifest := fixture(t)
	failAt := copies[1]
	for write := 11; write <= 18; write++ { // 8 to 10 are the failing tries
		flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target, cutAt: write, cutPhase: 2}
		flash.fail = func(b, _ int, data []byte) error {
			if b == failAt && bytes.Equal(data, at(target, b)) {
				return syscall.EIO
			}
			return nil
		}
		flash.everyWrite = func() {
			if !starts(flash) || half(flash) {
				t.Error("no whole set on the flash, or a half copy 1")
			}
		}
		backup := &memBackup{}
		if _, _, cut := install(newSetup(t, flash, backup, target, manifest), false); !cut {
			t.Fatal("no cut", write)
		}
		flash.fail = nil
		if state, err := newSetup(t, flash, backup, target, manifest).Install(false); state != Installed || err != nil {
			t.Fatal(write, state, err)
		}
	}
}

func TestOneBadWriteIsRetried(t *testing.T) {
	factory, target, manifest := fixture(t)
	flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target}
	flash.fail = func(_, write int, _ []byte) error {
		if write == 3 || write == 7 || write == 8 {
			return syscall.EILSEQ
		}
		return nil
	}
	if state, err := newSetup(t, flash, &memBackup{}, target, manifest).Install(false); state != Installed || err != nil {
		t.Fatal(state, err)
	}
}

func TestRestoreFailsThenTryAgain(t *testing.T) {
	factory, target, manifest := fixture(t)
	flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target}
	flash.fail = func(_, write int, _ []byte) error {
		if write > 6 {
			return syscall.EIO
		}
		return nil
	}
	backup := &memBackup{}
	s := newSetup(t, flash, backup, target, manifest)
	if state, err := s.Install(false); state != Broken || err == nil {
		t.Fatal(state, err)
	}
	flash.fail = nil
	if state, err := s.Install(false); state != Installed || err != nil {
		t.Fatal(state, err)
	}
}

func TestNoReplyStopsAtOnce(t *testing.T) {
	factory, target, manifest := fixture(t)
	flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target}
	flash.fail = func(_, write int, _ []byte) error {
		if write == 6 {
			return syscall.ETIMEDOUT
		}
		return nil
	}
	if state, err := newSetup(t, flash, &memBackup{}, target, manifest).Install(false); state != NoReply || err == nil || flash.writes != 6 {
		t.Fatal(state, err, flash.writes)
	}
}

func TestLook(t *testing.T) {
	factory, target, manifest := fixture(t)
	// Older FES contents: the new firmware copies, their own main image at 2M.
	older := bytes.Clone(target)
	for _, b := range newMain {
		copy(at(older, b), blank)
	}
	fill(older, oldMain[0], 70)
	// The next FES contents differ from ours in every block.
	next := bytes.Clone(target)
	for _, b := range append(slices.Clone(newMain), copies...) {
		fill(next, b, 100)
		fill(next, b+1, 101)
	}
	for name, c := range map[string]struct {
		image []byte
		want  State
	}{
		"factory": {factory, Unsure}, "ours": {target, Installed}, "older": {older, Unknown}, "next": {next, Unknown},
		"empty": {bytes.Repeat([]byte{0xff}, flashSize), Unknown},
	} {
		reads := 0
		flash := &simFlash{image: c.image, factory: factory, target: target, readErr: func(int) error { reads++; return nil }}
		if state, err := newSetup(t, flash, nil, target, manifest).Look(); state != c.want || err != nil || reads > 8 {
			t.Fatal(name, state, err, reads)
		}
	}
	flash := &simFlash{image: target, readErr: func(int) error { return syscall.ETIMEDOUT }}
	if state, err := newSetup(t, flash, nil, target, manifest).Look(); state != NoReply || err == nil {
		t.Fatal(state, err)
	}
}

func TestFPGAFirst(t *testing.T) {
	factory, target, manifest := fixture(t)
	for _, c := range []struct {
		address int
		name    string
		want    bool
	}{{0, "IO\x00\x00", true}, {0, "HPIO", false}, {0x400000, "IO\x00\x00", true}, {0x400000, "HPIO", false}, {0x400001, "IO\x00\x00", false}, {1 << 30, "IO\x00\x00", false}} {
		image := bytes.Clone(factory)
		clear(image[0x1f08:0x1f10])
		binary.LittleEndian.PutUint64(image[0x1f08:], uint64(c.address))
		if c.address == 0 {
			copy(image[0x20000c:], c.name)
		} else if c.address < flashSize {
			copy(image[c.address+12:], c.name)
		}
		flash := &simFlash{image: image}
		if got := newSetup(t, flash, nil, target, manifest).FPGAFirst(); got != c.want {
			t.Fatal(c, got)
		}
	}
}

// TestSavedContents uses real flash contents, which can't be in the repo.
// The directory has manifest.json, target.bin and one NAME.STATE.ORDER.bin
// for each board: j8g.unknown.hps.bin, factory.unsure.fpga.bin.
func TestSavedContents(t *testing.T) {
	directory := os.Getenv("FES_FLASH_CONTENTS")
	if directory == "" {
		t.Skip("FES_FLASH_CONTENTS is not set")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	files, err := filepath.Glob(filepath.Join(directory, "*.*.*.bin"))
	if err != nil || len(files) == 0 {
		t.Fatal("no contents", err)
	}
	target, manifest := read("target.bin"), string(read("manifest.json"))
	for _, file := range files {
		part := strings.Split(filepath.Base(file), ".")
		flash := &simFlash{image: read(filepath.Base(file))}
		s := newSetup(t, flash, &memBackup{}, target, manifest)
		state, err := s.Look()
		if string(state) != part[1] || err != nil || s.FPGAFirst() != (part[2] == "fpga") {
			t.Error(file, state, err, s.FPGAFirst())
		}
		if state == Unknown {
			if state, err := s.Install(false); state != Unknown || err == nil || flash.writes != 0 {
				t.Error(file, state, err, flash.writes)
			}
			flash.factory, flash.target = target, target
			if state, err := s.Install(true); state != Installed || err != nil || flash.badWrites != nil {
				t.Error(file, "replace:", state, err, flash.badWrites)
			}
		}
		t.Log(filepath.Base(file), state)
	}
}

func TestRefusals(t *testing.T) {
	factory, target, manifest := fixture(t)
	change := func(edit func([]byte)) []byte {
		image := bytes.Clone(factory)
		edit(image)
		return image
	}
	for name, image := range map[string][]byte{
		"one bit outside the change":  change(func(i []byte) { i[oldMain[1]*blockSize+9] ^= 1 }),
		"one bit in empty space":      change(func(i []byte) { i[flashSize-1] ^= 1 }),
		"two foreign blocks":          change(func(i []byte) { fill(i, copies[0], 90); fill(i, copies[1], 90) }),
		"one foreign block in copy 1": change(func(i []byte) { fill(i, copies[0]+1, 90) }),
		"one foreign block, no note":  change(func(i []byte) { fill(i, newMain[0], 90) }),
		"our copies without our main image": change(func(i []byte) {
			copy(i[:oldMain[0]*blockSize], target)
			fill(i, copies[0]+1, 90)
		}),
		"our main image and half a copy 1 that looks whole": change(func(i []byte) {
			copy(i[newMain[0]*blockSize:], target[newMain[0]*blockSize:])
			copy(at(i, 1), at(target, 1))
		}),
		"half our main image and a blank copy 1": change(func(i []byte) {
			copy(at(i, newMain[0]), at(target, newMain[0]))
			copy(at(i, 0), blank)
		}),
		"our main image with a hole": change(func(i []byte) {
			copy(i[newMain[0]*blockSize:], target[newMain[0]*blockSize:])
			copy(at(i, newMain[1]), blank)
		}),
		"empty flash": bytes.Repeat([]byte{0xff}, flashSize),
	} {
		flash := &simFlash{image: image, factory: factory, target: target}
		if state, err := newSetup(t, flash, &memBackup{}, target, manifest).Install(false); state != Unknown || err == nil || flash.writes != 0 {
			t.Fatal(name, state, err, flash.writes)
		}
	}

	flash := &simFlash{image: bytes.Clone(factory), factory: factory, target: target}
	backup := &memBackup{saveErr: syscall.ENOSPC}
	if state, err := newSetup(t, flash, backup, target, manifest).Install(false); state != Factory || !errors.Is(err, syscall.ENOSPC) || flash.writes != 0 {
		t.Fatal("full card:", state, err, flash.writes)
	}

	flash.readErr = func(block int) error {
		if block == 77 {
			return syscall.EREMOTEIO
		}
		return nil
	}
	if state, err := newSetup(t, flash, &memBackup{}, target, manifest).Install(false); state != Unknown || err == nil || flash.writes != 0 {
		t.Fatal("read error:", state, err)
	}

	// Two reads that differ: the flash can't be trusted.
	reads := 0
	flash.readErr = func(block int) error {
		if block == 5 {
			reads++
			if reads == 2 {
				flash.image[3000*blockSize] ^= 1
			}
		}
		return nil
	}
	if state, err := newSetup(t, flash, &memBackup{}, target, manifest).Install(false); state != Unknown || err == nil || flash.writes != 0 {
		t.Fatal("unstable reads:", state, err)
	}

	if _, err := New(strings.NewReader(manifest), factory); err == nil {
		t.Fatal("wrong new contents accepted")
	}
	if _, err := New(strings.NewReader(`{"format":1}`), target); err == nil {
		t.Fatal("unknown format accepted")
	}
}
