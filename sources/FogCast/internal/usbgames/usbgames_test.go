package usbgames

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/storage"
)

type fakeBackend struct {
	mu      sync.Mutex
	drives  []storage.Drive
	mounted map[string]string
	fail    error
}

func (f *fakeBackend) Discover(context.Context) ([]storage.Drive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]storage.Drive(nil), f.drives...), nil
}

func (f *fakeBackend) Mount(_ context.Context, d storage.Drive, target string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		return "", err
	}
	if f.mounted == nil {
		f.mounted = map[string]string{}
	}
	f.mounted[d.Source] = target
	return target, nil
}

func (f *fakeBackend) plug(drives ...storage.Drive) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drives = drives
}

func newManager(t *testing.T, state string, backend Backend) (*Manager, *[]string) {
	t.Helper()
	m, err := Open(state, filepath.Join(t.TempDir(), "usb"), backend)
	if err != nil {
		t.Fatal(err)
	}
	var unmounted []string
	m.unmount = func(path string) error { unmounted = append(unmounted, path); return nil }
	return m, &unmounted
}

func TestManagerMountsAChosenDriveAndRemembersIt(t *testing.T) {
	ctx := context.Background()
	backend := &fakeBackend{}
	backend.plug(storage.Drive{Kind: "usb", Source: "AAAA-1111", Label: "SANDISK"}, storage.Drive{Kind: "usb", Source: "BBBB-2222", Label: "Photos"})
	state := t.TempDir()
	m, unmounted := newManager(t, state, backend)
	m.Refresh(ctx)
	if list := m.List(); len(list) != 2 || list[0].Games || !list[0].Present {
		t.Fatalf("plugged-in drives %+v", list)
	}
	d, err := m.Use(ctx, "AAAA-1111")
	if err != nil || !d.Mounted || d.Path == "" || d.Label != "SANDISK" {
		t.Fatalf("use %+v %v", d, err)
	}
	if list := m.List(); list[0].ID != "AAAA-1111" || !list[0].Games || !list[0].Mounted {
		t.Fatalf("games drive not first %+v", list)
	}

	// Pulled out: unmounted and its folder gone.
	backend.plug(storage.Drive{Kind: "usb", Source: "BBBB-2222", Label: "Photos"})
	m.Refresh(ctx)
	if len(*unmounted) != 1 || (*unmounted)[0] != d.Path {
		t.Fatalf("unmounted %v", *unmounted)
	}
	if _, err := os.Stat(d.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("folder of a pulled-out drive stays: %v", err)
	}
	if list := m.List(); !list[0].Games || list[0].Present || list[0].Mounted {
		t.Fatalf("pulled-out drive %+v", list[0])
	}

	// A new manager (host restart) remembers it and mounts it when it is
	// plugged back in, then says so.
	again, _ := newManager(t, state, backend)
	mounted := 0
	again.OnMount = func() { mounted++ }
	backend.plug(storage.Drive{Kind: "usb", Source: "AAAA-1111", Label: "SANDISK"})
	again.Refresh(ctx)
	if list := again.List(); len(list) != 1 || !list[0].Mounted || mounted != 1 {
		t.Fatalf("after restart %+v mounted=%d", list, mounted)
	}
	again.Refresh(ctx)
	if mounted != 1 {
		t.Fatalf("mounted again while still mounted: %d", mounted)
	}

	if err := again.Forget("AAAA-1111"); err != nil {
		t.Fatal(err)
	}
	if err := again.Forget("AAAA-1111"); !errors.Is(err, ErrUnknownDrive) {
		t.Fatalf("forget twice %v", err)
	}
	if list := again.List(); len(list) != 1 || list[0].Games || list[0].Mounted {
		t.Fatalf("after forget %+v", list)
	}
}

func TestManagerRefusesADriveThatIsNotPluggedIn(t *testing.T) {
	m, _ := newManager(t, t.TempDir(), &fakeBackend{})
	if _, err := m.Use(context.Background(), "nope"); !errors.Is(err, ErrUnknownDrive) {
		t.Fatalf("use of a missing drive: %v", err)
	}
}

func TestManagerKeepsAMountFailureForTheList(t *testing.T) {
	backend := &fakeBackend{fail: errors.New("could not mount USB drive")}
	backend.plug(storage.Drive{Kind: "usb", Source: "AAAA-1111", Label: "SANDISK"})
	m, _ := newManager(t, t.TempDir(), backend)
	m.Refresh(context.Background())
	if _, err := m.Use(context.Background(), "AAAA-1111"); err == nil {
		t.Fatal("a failed mount was used")
	}
	if list := m.List(); list[0].Error == "" || list[0].Games {
		t.Fatalf("failure not shown or remembered %+v", list)
	}
}
