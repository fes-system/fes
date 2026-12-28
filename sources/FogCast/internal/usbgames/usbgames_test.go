package usbgames

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/storage"
)

type fakeBackend struct {
	mu      sync.Mutex
	drives  []storage.Drive
	mounted map[string]string
	fail    error
	// elsewhere, when set, is where the volume is already mounted: Mount
	// answers it rather than the target, as the storage package does.
	elsewhere string
	// hold, when set, makes Mount wait until it is closed.
	hold chan struct{}
	// started gets a value each time a held Mount begins.
	started chan struct{}
}

func (f *fakeBackend) Discover(context.Context) ([]storage.Drive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]storage.Drive(nil), f.drives...), nil
}

func (f *fakeBackend) Mount(_ context.Context, d storage.Drive, target string) (string, error) {
	if f.hold != nil {
		f.started <- struct{}{}
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.elsewhere != "" {
		return f.elsewhere, nil
	}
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
	m.bind = func(string, string) error { return nil }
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

// A volume the storage package already mounted elsewhere is still shown at
// the drive's own folder, so its games folders keep one path.
func TestManagerKeepsItsOwnPathWhenTheVolumeIsMountedElsewhere(t *testing.T) {
	backend := &fakeBackend{elsewhere: "/run/fogcast/drives/stick"}
	backend.plug(storage.Drive{Kind: "usb", Source: "1234-ABCD", Label: "SANDISK"})
	m, _ := newManager(t, t.TempDir(), backend)
	var bound [][2]string
	m.bind = func(source, target string) error { bound = append(bound, [2]string{source, target}); return nil }
	m.Refresh(context.Background())
	d, err := m.Use(context.Background(), "1234-ABCD")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(m.mountDir, "1234-ABCD")
	if d.Path != want || len(bound) != 1 || bound[0] != [2]string{"/run/fogcast/drives/stick", want} {
		t.Fatalf("path %q, bound %v", d.Path, bound)
	}
}

// A drive forgotten while its remount is under way is let go, not left
// mounted.
func TestManagerLetsGoOfADriveForgottenDuringItsRemount(t *testing.T) {
	state := t.TempDir()
	backend := &fakeBackend{}
	drive := storage.Drive{Kind: "usb", Source: "1234-ABCD", Label: "SANDISK"}
	backend.plug(drive)
	m, unmounted := newManager(t, state, backend)
	m.Refresh(context.Background())
	if _, err := m.Use(context.Background(), drive.Source); err != nil {
		t.Fatal(err)
	}
	backend.plug()
	m.Refresh(context.Background()) // pulled out
	*unmounted = nil
	backend.plug(drive)
	backend.hold, backend.started = make(chan struct{}), make(chan struct{}, 2)
	done := make(chan struct{})
	go func() { m.Refresh(context.Background()); close(done) }()
	<-backend.started
	if err := m.Forget(drive.Source); err != nil {
		t.Fatal(err)
	}
	close(backend.hold)
	<-done
	for _, d := range m.List() {
		if d.Mounted {
			t.Fatalf("forgotten drive still mounted: %+v", d)
		}
	}
	if len(*unmounted) != 1 {
		t.Fatalf("unmounted %v, want the remount let go", *unmounted)
	}
}

// Two refreshes at once bind a volume mounted elsewhere only once, so one
// release takes it away again.
func TestManagerBindsADriveOnceWhenRefreshesOverlap(t *testing.T) {
	state := t.TempDir()
	drive := storage.Drive{Kind: "usb", Source: "1234-ABCD", Label: "SANDISK"}
	backend := &fakeBackend{}
	backend.plug(drive)
	m, _ := newManager(t, state, backend)
	m.Refresh(context.Background())
	if _, err := m.Use(context.Background(), drive.Source); err != nil {
		t.Fatal(err)
	}
	backend.plug()
	m.Refresh(context.Background()) // pulled out
	var mu sync.Mutex
	binds := 0
	m.bind = func(string, string) error { mu.Lock(); binds++; mu.Unlock(); return nil }
	backend.mu.Lock()
	backend.elsewhere = "/run/fogcast/drives/stick"
	backend.mu.Unlock()
	backend.plug(drive)
	backend.hold, backend.started = make(chan struct{}), make(chan struct{}, 2)
	first := make(chan struct{})
	go func() { m.Refresh(context.Background()); close(first) }()
	<-backend.started
	second := make(chan struct{})
	go func() { m.Refresh(context.Background()); close(second) }()
	time.Sleep(50 * time.Millisecond) // let the second refresh reach the drive
	close(backend.hold)
	<-first
	<-second
	if binds != 1 {
		t.Fatalf("bound %d times, want once", binds)
	}
}
