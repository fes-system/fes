package appliance

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	release "github.com/fes-system/fes/sources/software/appliance"
)

// fullCard holds factory, previous and good images on a release volume that has
// room for a new image only once the previous one is gone.
type fullCard struct {
	*Store
	factory, previous, good, next release.Manifest
	nextBytes                     []byte
	previousImage                 string
}

func newFullCard(t *testing.T) *fullCard {
	t.Helper()
	s, factory, raw := fixture(t)
	c := &fullCard{Store: s, factory: factory}
	c.previous = stageDistinct(t, s, raw, 41)
	confirmReleaseWithTicket(t, s, c.previous.ImageSHA256, "full-a")
	c.good = stageDistinct(t, s, raw, 42)
	confirmReleaseWithTicket(t, s, c.good.ImageSHA256, "full-b")
	c.previousImage, _ = releasePaths(t, s, c.previous.ImageSHA256)
	c.nextBytes = bytes.Clone(raw)
	c.nextBytes[0] = 43
	c.next = manifest(c.nextBytes)
	need := releaseStorageNeed(c.next.ImageSize)
	s.availableBytes = func(string) (uint64, error) {
		if _, err := os.Lstat(c.previousImage); err == nil {
			return need - uint64(c.previous.ImageSize), nil
		}
		return need, nil
	}
	s.loopBackings = func() ([]string, error) { return nil, nil }
	s.spillRoot = t.TempDir()
	return c
}

func (c *fullCard) stage() error {
	return c.Stage(context.Background(), c.next, c.next.ImageSize, bytes.NewReader(c.nextBytes))
}

func (c *fullCard) mustKeepPrevious(t *testing.T) {
	t.Helper()
	mustExist(t, c.previousImage)
	status, err := c.Status()
	if err != nil || status.Previous != c.previous.ImageSHA256 {
		t.Fatalf("previous selection = %+v %v", status, err)
	}
	next, _ := releasePaths(t, c.Store, c.next.ImageSHA256)
	mustAbsent(t, next)
	assertSpillEmpty(t, c.spillRoot)
}

func TestStageReleasesPreviousWhenNothingElseMakesRoom(t *testing.T) {
	c := newFullCard(t)
	capacity, err := c.CapacityContext(context.Background(), c.next.ImageSHA256, c.next.ImageSize)
	if err != nil || !capacity.Possible {
		t.Fatalf("capacity = %+v %v", capacity, err)
	}
	mustExist(t, c.previousImage)
	if err := c.stage(); err != nil {
		t.Fatal(err)
	}
	mustAbsent(t, c.previousImage)
	for _, hash := range []string{c.factory.ImageSHA256, c.good.ImageSHA256, c.next.ImageSHA256} {
		image, _ := releasePaths(t, c.Store, hash)
		mustExist(t, image)
	}
	status, err := c.Status()
	if err != nil || status.Good != c.good.ImageSHA256 || status.Previous != "" {
		t.Fatalf("state after staging = %+v %v", status, err)
	}
	ticket, err := c.readBootTicket()
	if err != nil || ticket.BootID != "full-b" || ticket.ImageSHA256 != c.good.ImageSHA256 || ticket.Trial ||
		ticket.FallbackImageSHA256 != c.factory.ImageSHA256 {
		t.Fatalf("boot ticket = %+v %v", ticket, err)
	}

	// An unconfirmed trial still returns to the good image, backed by factory.
	if err := c.Activate(c.next.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	trial, err := c.BeginBoot("full-c")
	if err != nil || !trial.Trial || trial.FallbackImageSHA256 != c.good.ImageSHA256 {
		t.Fatalf("trial = %+v %v", trial, err)
	}
	back, err := c.BeginBoot("full-d")
	if err != nil || back.Trial || back.Manifest.ImageSHA256 != c.good.ImageSHA256 || back.FallbackImageSHA256 != c.factory.ImageSHA256 {
		t.Fatalf("after the failed trial = %+v %v", back, err)
	}
	// A confirmed one makes the good image the previous one, as always.
	confirmRelease(t, c.Store, c.next.ImageSHA256, "full-e")
	status, err = c.Status()
	if err != nil || status.Good != c.next.ImageSHA256 || status.Previous != c.good.ImageSHA256 {
		t.Fatalf("state after confirmation = %+v %v", status, err)
	}
}

func TestStageKeepsPreviousThatHasAnotherUse(t *testing.T) {
	for name, use := range map[string]func(*testing.T, *fullCard){
		"kept": func(t *testing.T, c *fullCard) {
			if err := c.KeepImageContext(context.Background(), c.previous.ImageSHA256); err != nil {
				t.Fatal(err)
			}
		},
		"mounted": func(t *testing.T, c *fullCard) {
			c.loopBackings = func() ([]string, error) { return []string{c.previousImage}, nil }
		},
		"rollback pending": func(t *testing.T, c *fullCard) {
			if err := c.Rollback(); err != nil {
				t.Fatal(err)
			}
		},
		"too small to help": func(t *testing.T, c *fullCard) {
			c.availableBytes = func(string) (uint64, error) { return 0, nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newFullCard(t)
			use(t, c)
			if err := c.stage(); !errors.Is(err, ErrInsufficientStorage) {
				t.Fatalf("got %v", err)
			}
			c.mustKeepPrevious(t)
		})
	}
}

func TestStageKeepsPreviousWhenGoodOrFactoryIsDamaged(t *testing.T) {
	for _, name := range []string{"good", "factory"} {
		t.Run(name, func(t *testing.T) {
			c := newFullCard(t)
			hash := map[string]string{"good": c.good.ImageSHA256, "factory": c.factory.ImageSHA256}[name]
			image, _ := releasePaths(t, c.Store, hash)
			if err := os.WriteFile(image, []byte("damaged"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := c.stage(); err == nil {
				t.Fatal("gave up the previous image without a verified way back")
			}
			c.mustKeepPrevious(t)
		})
	}
}

func TestInterruptedReleaseOfPreviousLeavesABootableSelection(t *testing.T) {
	c := newFullCard(t)
	stop := errors.New("power cut")
	c.syncDirectory = func(dir string) error {
		if dir == filepath.Join(c.root, "images") {
			return stop
		}
		return syncDir(dir)
	}
	if err := c.stage(); !errors.Is(err, stop) {
		t.Fatalf("got %v", err)
	}
	c.syncDirectory = syncDir
	selection, err := c.BeginBoot("full-c")
	if err != nil || selection.Manifest.ImageSHA256 != c.good.ImageSHA256 || selection.FallbackImageSHA256 != c.factory.ImageSHA256 {
		t.Fatalf("selection = %+v %v", selection, err)
	}
	if err := c.stage(); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseOfPreviousCanBeRetriedAfterAFailedWrite(t *testing.T) {
	for _, failed := range []string{"boot fallback", "boot ticket", "selection"} {
		t.Run(failed, func(t *testing.T) {
			c := newFullCard(t)
			// The boot fallback, the boot ticket and the selection are the
			// first three files that a release writes in the store's root.
			failAt := map[string]int{"boot fallback": 1, "boot ticket": 2, "selection": 3}[failed]
			stop := errors.New("card write failed")
			writes := 0
			sync := c.syncFile
			c.syncFile = func(f *os.File) error {
				// After its rename a file no longer has its temporary name.
				if _, err := os.Lstat(f.Name()); err == nil && filepath.Dir(f.Name()) == c.root {
					if writes++; writes == failAt {
						return stop
					}
				}
				return sync(f)
			}
			if err := c.stage(); !errors.Is(err, stop) {
				t.Fatalf("got %v", err)
			}
			c.syncFile = sync
			c.mustKeepPrevious(t)
			if capacity, err := c.CapacityContext(context.Background(), c.next.ImageSHA256, c.next.ImageSize); err != nil || !capacity.Possible {
				t.Fatalf("capacity after the failure = %+v %v", capacity, err)
			}
			if err := c.stage(); err != nil {
				t.Fatal(err)
			}
			mustAbsent(t, c.previousImage)
		})
	}
}
