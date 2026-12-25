package appliancedata

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDetachLeavesNothingOnTheDataPartition(t *testing.T) {
	mounter := &recordingMounter{mounted: map[string]string{}, boundSources: map[string]*os.File{}}
	t.Cleanup(func() { _ = mounter.Close() })
	cfg := testConfig(t, mounter)
	cfg.DamagedMarker = filepath.Join(t.TempDir(), "damaged")
	if _, err := Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	if len(mounter.mounted) < 3 {
		t.Fatalf("test needs binds, has %v", mounter.mounted)
	}
	if err := Detach(cfg); err != nil {
		t.Fatal(err)
	}
	if len(mounter.mounted) != 0 {
		t.Fatalf("still mounted: %v", mounter.mounted)
	}
	for name, mount := range map[string]func(Config) (Result, error){"Mount": Mount, "Prepare": Prepare} {
		if result, err := mount(cfg); err != nil || result.Skipped != SkipDamaged || len(mounter.mounted) != 0 {
			t.Fatalf("%s after Detach: %+v, %v, %v", name, result, err, mounter.mounted)
		}
	}
	if err := Detach(cfg); err != nil {
		t.Fatalf("second Detach: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.LibraryFATRoot, gamesFallbackMarker)); err != nil {
		if _, err := os.Stat(filepath.Join(filepath.Dir(cfg.LibraryFATRoot), gamesFallbackMarker)); err != nil {
			t.Fatal("games added while the partition is away would not be copied back")
		}
	}
}

func TestDamagedIsOnlyForTheVolumeItself(t *testing.T) {
	for _, err := range []error{unix.EBADMSG, unix.EUCLEAN, unix.EIO, fmt.Errorf("mount: %w", ErrVolumeDamaged)} {
		if !Damaged(fmt.Errorf("prepare: %w", err)) {
			t.Errorf("Damaged(%v) = false", err)
		}
	}
	for _, err := range []error{nil, unix.ENOSPC, unix.EROFS, unix.EACCES, errors.New("verify existing FESDATA3 mount: wrong device")} {
		if Damaged(err) {
			t.Errorf("Damaged(%v) = true", err)
		}
	}
}
