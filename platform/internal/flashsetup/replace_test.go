package flashsetup

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
)

// foreign is another project's flash: its own firmware copies and main image,
// something where our main image goes, and something far above it.
func foreign(factory []byte) []byte {
	image := bytes.Clone(factory)
	for _, c := range copies {
		fill(image, c, 40)
		fill(image, c+1, 41)
	}
	for _, b := range append([]int{newMain[1], 1029, 700, 3000}, oldMain...) {
		fill(image, b, 42)
	}
	return image
}

func TestReplaceNeedsAYes(t *testing.T) {
	factory, target, manifest := fixture(t)
	old := foreign(factory)
	flash := &simFlash{image: bytes.Clone(old), factory: factory, target: target}
	backup := &memBackup{}
	s := newSetup(t, flash, backup, target, manifest)
	s.Resume = true
	if state, err := s.Install(false); state != Unknown || err == nil || flash.writes != 0 || backup.data != nil {
		t.Fatal(state, err, flash.writes)
	}
	flash.everyWrite = func() {
		if !bytes.Equal(backup.data, old) || backup.name != unknownName(digest(old)) {
			t.Fatal("wrote before the backup was complete")
		}
	}
	if state, err := s.Install(true); state != Installed || err != nil || !bytes.Equal(flash.image, target) {
		t.Fatal(state, err)
	}
	full := &simFlash{image: bytes.Clone(old), factory: factory, target: target}
	if state, err := newSetup(t, full, &memBackup{saveErr: syscall.ENOSPC}, target, manifest).Install(true); state != Unknown || !errors.Is(err, syscall.ENOSPC) || full.writes != 0 {
		t.Fatal("full card:", state, err)
	}
}

// ready says whether some firmware copy and its main image are whole, for old
// contents whose main image is where the factory's is.
func ready(image, old, target []byte) bool {
	same := func(from []byte, blocks ...int) bool {
		for _, b := range blocks {
			if !bytes.Equal(at(image, b), at(from, b)) {
				return false
			}
		}
		return true
	}
	for _, c := range copies {
		if same(old, c, c+1) && same(old, oldMain...) || same(target, c, c+1) && same(target, 1024, 1025, 1026, 1027, 1028, 1029) {
			return true
		}
	}
	return false
}

func TestReplacePowerCutAtEveryStep(t *testing.T) {
	factory, target, manifest := fixture(t)
	old := foreign(factory)
	same := bytes.Clone(old) // copy 1 already starts with our first block
	copy(at(same, 0), at(target, 0))
	for name, old := range map[string][]byte{"other": old, "same first block": same} {
		count := &simFlash{image: bytes.Clone(old), factory: factory, target: target}
		if state, err := newSetup(t, count, &memBackup{}, target, manifest).Install(true); state != Installed || err != nil {
			t.Fatal(state, err)
		}
		for write := 1; write <= count.writes; write++ {
			for phase := range 4 {
				if name != "other" && phase != 2 {
					continue // half a block is the hardest, and enough here
				}
				t.Run(fmt.Sprintf("%s, write %d phase %d", name, write, phase), func(t *testing.T) {
					t.Parallel()
					flash := &simFlash{image: bytes.Clone(old), factory: factory, target: target, cutAt: write, cutPhase: phase}
					flash.everyWrite = func() {
						if !ready(flash.image, old, target) {
							t.Error("no whole set on the flash")
						}
						for _, from := range [][]byte{old, target} {
							if bytes.Equal(at(flash.image, 0), at(from, 0)) && !bytes.Equal(at(flash.image, 1), at(old, 1)) && !bytes.Equal(at(flash.image, 1), at(target, 1)) {
								t.Error("copy 1 looks usable but is not whole")
							}
						}
					}
					backup := &memBackup{}
					if _, _, cut := install(newSetup(t, flash, backup, target, manifest), true); !cut {
						t.Fatal("no cut")
					}
					flash.before = nil
					// The first block was empty before, and the last one is empty after.
					last := write == count.writes && phase > 0
					nothing := write == 1 && phase < 2
					// Without the note on the card it is not finished without a new yes.
					if state, err := newSetup(t, flash, backup, target, manifest).Check(); err != nil || state != Unknown && !last {
						t.Fatal(state, err)
					}
					s := newSetup(t, flash, backup, target, manifest)
					s.Resume = true
					state, err := s.Check()
					if want := map[bool]State{true: Unknown, false: Interrupted}[nothing]; err != nil || state != want && !last {
						t.Fatal(state, err)
					}
					if state, err := s.Install(nothing); state != Installed || err != nil || !bytes.Equal(flash.image, target) {
						t.Fatal(state, err)
					}
				})
			}
		}
	}
}

func TestReplaceFailedWriteRestores(t *testing.T) {
	factory, target, manifest := fixture(t)
	old := foreign(factory)
	for _, block := range []int{newMain[0], newMain[1], copies[0], copies[1] + 1, oldMain[1]} {
		flash := &simFlash{image: bytes.Clone(old), factory: factory, target: target}
		flash.fail = func(b, _ int, data []byte) error {
			if b == block && bytes.Equal(data, at(target, b)) {
				return syscall.EILSEQ
			}
			return nil
		}
		s := newSetup(t, flash, &memBackup{}, target, manifest)
		if state, err := s.Install(true); state != Restored || !errors.Is(err, syscall.EILSEQ) || !bytes.Equal(flash.image, old) || flash.badWrites != nil {
			t.Fatal(block, state, err, flash.badWrites)
		}
		flash.fail = nil
		if state, err := s.Install(true); state != Installed || err != nil || !bytes.Equal(flash.image, target) {
			t.Fatal("try again:", state, err)
		}
	}
}

// After a restart the driver no longer takes the old contents, so a write that
// then fails must not start to put them back: that would only destroy copy 1.
func TestReplaceFailsAfterARestart(t *testing.T) {
	factory, target, manifest := fixture(t)
	flash := &simFlash{image: foreign(factory), factory: factory, target: target}
	bad := copies[2]
	cut := false
	flash.everyWrite = func() {
		if !cut && bytes.Equal(at(flash.image, copies[1]), at(target, copies[1])) {
			cut = true
			panic(powerCut{})
		}
	}
	backup := &memBackup{}
	install(newSetup(t, flash, backup, target, manifest), true)
	if !cut {
		t.Fatal("no cut")
	}
	flash.before = nil
	flash.fail = func(b, _ int, _ []byte) error {
		if b == bad {
			return syscall.EIO
		}
		return nil
	}
	s := newSetup(t, flash, backup, target, manifest)
	s.Resume = true
	if state, err := s.Install(false); state != Broken || !errors.Is(err, syscall.EIO) || !bytes.Equal(at(flash.image, 0), at(target, 0)) || flash.badWrites != nil {
		t.Fatal(state, err, flash.badWrites)
	}
	flash.fail = nil
	if state, err := s.Install(false); state != Installed || err != nil {
		t.Fatal("try again:", state, err)
	}
}

func TestManifestRefusals(t *testing.T) {
	_, target, manifest := fixture(t)
	for name, edit := range map[string][2]string{
		"overlap":         {`"first":1024,"end":1030`, `"first":100,"end":1030`},
		"outside":         {`"first":1024,"end":1030`, `"first":1025,"end":1030`},
		"past the end":    {`"first":1024,"end":1030`, `"first":1024,"end":4097`},
		"header not last": {`"header_last":false,"first":128`, `"header_last":true,"first":128`},
		"copy first":      {`"header_last":false,"first":1024`, `"header_last":true,"first":1024`},
	} {
		changed := strings.Replace(manifest, edit[0], edit[1], 1)
		if changed == manifest {
			t.Fatal(name, "changes nothing in", manifest[:200])
		}
		if _, err := New(strings.NewReader(changed), target); err == nil {
			t.Error(name, "accepted")
		}
	}
}
