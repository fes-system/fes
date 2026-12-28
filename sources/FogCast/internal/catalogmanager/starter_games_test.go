package catalogmanager

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/startergame"
)

type fakeStarterKit struct {
	mu        sync.Mutex
	installed map[string][]byte
}

func (f *fakeStarterKit) InstallStarterGame(_ context.Context, id string, archive []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed[id] = archive
	return nil
}

func starterSource(t *testing.T, kit StarterGameKit) (*Manager, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr, err := New(Config{
		Sources:      []corecatalog.Source{{ID: "local.test", Label: "Test", BaseURL: base, PublicKey: pub, Enabled: true}},
		StarterGames: kit,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close() })
	return mgr, base
}

// starterArchive packs a real starter game object for id.
func starterArchive(t *testing.T, id, system string) []byte {
	t.Helper()
	rom := []byte("NES rom of " + id)
	pin := startergame.Location{URL: "https://example.org/" + id + ".zip", SHA256: fmt.Sprintf("%064x", 1)}
	data, err := startergame.Archive(startergame.Game{Manifest: startergame.Manifest{
		Format: startergame.Format, ID: id, Name: id, Version: "1", System: system, Author: "Author",
		File: id + ".nes", Size: int64(len(rom)), SHA256: fmt.Sprintf("%x", sha256.Sum256(rom)),
		Licence: "GPL-3.0-or-later", LicenceName: "GPL v3 or later", LicenceFile: "COPYING",
		Notice: "Copyright Author", Origins: []startergame.Location{pin}, Sources: []startergame.Location{pin},
	}, Data: rom, LicenceText: "GPL text"})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// starterEntry serves data as id's blob and returns the entry describing
// the game in a real archive for system.
func starterEntry(t *testing.T, base, id string, data []byte) corecatalog.StarterGameV2 {
	t.Helper()
	sum := sha256.Sum256(data)
	if err := os.WriteFile(filepath.Join(base, "blobs", id+".tar"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return corecatalog.StarterGameV2{ID: id, Name: id, Version: "1", System: "nes", Author: "Author",
		Licence: "GPL-3.0-or-later", LicenceName: "GPL v3 or later",
		URL: "blobs/" + id + ".tar", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
}

func TestEnqueueStarterGameInstallsTheCheckedArchive(t *testing.T) {
	kit := &fakeStarterKit{installed: map[string][]byte{}}
	mgr, base := starterSource(t, kit)
	archive := starterArchive(t, "thwaite", "nes")
	game := starterEntry(t, base, "thwaite", archive)
	job, err := mgr.EnqueueStarterGame("local.test", game)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseReady || snap.Kind != JobStarterGame {
		t.Fatalf("job = %+v", snap)
	}
	if string(kit.installed["thwaite"]) != string(archive) {
		t.Fatalf("installed %v", kit.installed)
	}

	// A blob that fails its digest never reaches the kit.
	damaged := starterArchive(t, "cheman", "nes")
	bad := starterEntry(t, base, "cheman", damaged)
	damaged[len(damaged)/2] ^= 1
	if err := os.WriteFile(filepath.Join(base, "blobs", "cheman.tar"), damaged, 0o644); err != nil {
		t.Fatal(err)
	}
	job, err = mgr.EnqueueStarterGame("local.test", bad)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseFailed {
		t.Fatalf("damaged archive job = %+v", snap)
	}
	if _, ok := kit.installed["cheman"]; ok {
		t.Fatal("a damaged archive was installed")
	}
}

func TestEnqueueStarterGameRefusesAnArchiveForAnotherEntry(t *testing.T) {
	kit := &fakeStarterKit{installed: map[string][]byte{}}
	mgr, base := starterSource(t, kit)
	// The signed entry lists an NES game; its archive says Game Boy.
	game := starterEntry(t, base, "thwaite", starterArchive(t, "thwaite", "gb"))
	job, err := mgr.EnqueueStarterGame("local.test", game)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseFailed {
		t.Fatalf("mismatched archive job = %+v", snap)
	}
	if len(kit.installed) != 0 {
		t.Fatalf("installed %v", kit.installed)
	}
}

func TestEnqueueStarterGameNeedsAKit(t *testing.T) {
	mgr, base := starterSource(t, nil)
	if _, err := mgr.EnqueueStarterGame("local.test", starterEntry(t, base, "thwaite", []byte("x"))); err == nil {
		t.Fatal("queued a starter game with nowhere to install it")
	}
}

func TestRoomsAdapterListsAndInstallsStarterGames(t *testing.T) {
	kit := &fakeStarterKit{installed: map[string][]byte{}}
	mgr, base := starterSource(t, kit)
	game := starterEntry(t, base, "thwaite", starterArchive(t, "thwaite", "nes"))
	idx := corecatalog.IndexV2{
		StarterGames: []corecatalog.StarterGameV2{game},
		Firmware:     []corecatalog.FirmwareV2{{ID: "emutos-192us", Kind: "firmware", Name: "EmuTOS", CoreID: "fes.atari-st"}},
	}
	mgr.mu.Lock()
	mgr.sources[0].Index = &idx
	mgr.mu.Unlock()
	adapter := &RoomsAdapter{Manager: mgr}
	snap, err := adapter.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.CanInstallStarterGames || len(snap.StarterGames) != 1 || snap.StarterGames[0].ID != "thwaite" || snap.StarterGames[0].SourceID != "local.test" {
		t.Fatalf("snapshot starter games = %+v", snap.StarterGames)
	}
	if items := firmwareItems(idx, "fes.atari-st", nil); len(items) != 1 || items[0].Name != "EmuTOS" {
		t.Fatalf("firmware items = %+v", items)
	}
	job, err := adapter.InstallStarterGame(context.Background(), "local.test", "thwaite")
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, job.ID); snap.Phase != PhaseReady {
		t.Fatalf("job = %+v", snap)
	}
	if _, err := adapter.InstallStarterGame(context.Background(), "local.test", "missing"); err == nil {
		t.Fatal("installed a game the catalog does not list")
	}
}
