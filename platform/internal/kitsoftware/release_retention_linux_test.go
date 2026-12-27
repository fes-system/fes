package kitsoftware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
)

type retentionFixture struct {
	t         *testing.T
	repo      *FileRepository
	store     *software.Store
	retention *ReleaseRetention
	active    string
	busy      bool
	now       time.Time
	ids       []string // in install order
}

// newRetentionFixture installs count releases, oldest first. The first one is
// this image's factory and the initial selection.
func newRetentionFixture(t *testing.T, count int) *retentionFixture {
	t.Helper()
	f := &retentionFixture{t: t, now: time.Unix(1000, 0)}
	root := filepath.Join(t.TempDir(), "store")
	compatibility := software.Compatibility{Board: "test", Architecture: "test", BaseContract: "test", Interfaces: map[string]string{"test": "1"}}
	var err error
	if f.store, err = software.New(root, compatibility); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		f.install(i)
	}
	if f.repo, err = OpenRepository(filepath.Join(root, "control"), f.ids[0]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.repo.Close() })
	f.active = f.ids[0]
	f.retention = &ReleaseRetention{Repository: f.repo, Store: f.store, Factory: f.ids[0],
		Active: func() string { return f.active }, Idle: func(context.Context) bool { return !f.busy },
		Now: func() time.Time { return f.now }}
	return f
}

func (f *retentionFixture) install(n int) string {
	f.t.Helper()
	files := fstest.MapFS{}
	m := software.Manifest{Format: 1, Board: "test", Architecture: "test", BaseContract: "test",
		Version: fmt.Sprintf("1.%d", n), Interfaces: map[string]string{"test": "1"}}
	for _, path := range software.RequiredExecutables {
		data := []byte(path)
		sum := sha256.Sum256(data)
		m.Files = append(m.Files, software.File{Path: path, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)), Mode: 0555})
		files[path] = &fstest.MapFile{Data: data}
	}
	var archive bytes.Buffer
	if err := software.WriteBundle(&archive, m, files); err != nil {
		f.t.Fatal(err)
	}
	release, _, err := f.store.Install(context.Background(), &archive)
	if err != nil {
		f.t.Fatal(err)
	}
	f.ids = append(f.ids, release.ID)
	return release.ID
}

// selects accepts ids[n] as the next selection.
func (f *retentionFixture) selects(n int) {
	f.t.Helper()
	state, err := f.repo.Read()
	if err != nil {
		f.t.Fatal(err)
	}
	request := Request{ID: retentionID(1000 + int(state.Generation)), Candidate: f.ids[n], Requester: "retention-test", Generation: state.Generation}
	if err := Queue(f.repo, request); err != nil {
		f.t.Fatal(err)
	}
	state, _ = f.repo.Read()
	if err := complete(f.repo, *state.Pending, "queued", "accepted", ""); err != nil {
		f.t.Fatal(err)
	}
	if err := f.repo.Update(func(s *State) error { s.Unreleased = nil; return nil }); err != nil {
		f.t.Fatal(err)
	}
	f.active = f.ids[n]
}

func (f *retentionFixture) step() {
	f.t.Helper()
	if err := f.retention.Step(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *retentionFixture) wantInstalled(want ...int) {
	f.t.Helper()
	installed, err := f.store.Installed(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	var got []int
	for _, id := range installed {
		got = append(got, slices.Index(f.ids, id))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		f.t.Fatalf("installed releases = %v, want %v", got, want)
	}
	if listed, err := f.store.List(context.Background()); err != nil || len(listed) != len(want) {
		f.t.Fatalf("inventory lists %d releases, want %d: %v", len(listed), len(want), err)
	}
}

func TestReleaseRetentionKeepsRecentSelectionsFactoryAndNewestInstalls(t *testing.T) {
	f := newRetentionFixture(t, 16)
	// 2 was selected longest ago; 3 and 4 alternate as a test kit's baseline and
	// candidates do, so they count once each.
	for _, n := range []int{2, 3, 4, 3, 5, 6, 3, 7} {
		f.selects(n)
	}
	before, _ := f.store.Installed(context.Background())
	f.step()
	after, _ := f.store.Installed(context.Background())
	if len(before)-len(after) != 1 {
		t.Fatalf("one step removed %d releases, want 1", len(before)-len(after))
	}
	for range 20 {
		f.step()
	}
	f.wantInstalled(0, 3, 4, 5, 6, 7, 13, 14, 15)
}

func TestReleaseRetentionKeepsActiveReleaseAndCatalogHelpers(t *testing.T) {
	f := newRetentionFixture(t, 9)
	host := filepath.Join(t.TempDir(), "fogcast-host")
	catalogs, err := OpenCatalogTransitions(f.repo, host, f.ids[2], func(context.Context, string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	writeRetentionRecord(t, catalogs, 1, retentionID(1), f.ids[1], 1, "")
	f.retention.Catalogs = catalogs
	f.active = f.ids[4]
	for range 10 {
		f.step()
	}
	f.wantInstalled(0, 2, 4, 6, 7, 8)
}

func TestReleaseRetentionWaitsForIdleAndUnfinishedActivation(t *testing.T) {
	f := newRetentionFixture(t, 5)
	f.busy = true
	f.step()
	f.busy = false
	f.step() // still inside the busy delay
	f.wantInstalled(0, 1, 2, 3, 4)
	f.now = f.now.Add(retentionBusyDelay)

	request := Request{ID: retentionID(1), Candidate: f.ids[1], Requester: "retention-test"}
	if err := Queue(f.repo, request); err != nil {
		t.Fatal(err)
	}
	f.step()
	f.wantInstalled(0, 1, 2, 3, 4)
	if err := Cancel(f.repo, request.ID, 0); err != nil {
		t.Fatal(err)
	}
	f.step()
	f.wantInstalled(0, 2, 3, 4)
}

func TestReleaseRetentionResumesAfterTheNextSelection(t *testing.T) {
	f := newRetentionFixture(t, 4)
	for range 3 {
		f.step()
	}
	f.wantInstalled(0, 1, 2, 3)
	f.install(4)
	f.step()
	f.wantInstalled(0, 1, 2, 3, 4)
	f.selects(4)
	for range 3 {
		f.step()
	}
	f.wantInstalled(0, 2, 3, 4)
}

func TestReleaseRetentionReportsAFailureOnce(t *testing.T) {
	f := newRetentionFixture(t, 5)
	foreign := filepath.Join(f.store.Root(), "releases", "foreign")
	if err := os.Mkdir(foreign, 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.retention.Step(context.Background()); err == nil {
		t.Fatal("unreadable inventory was not reported")
	}
	f.step()
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	f.wantInstalled(0, 1, 2, 3, 4)
}
