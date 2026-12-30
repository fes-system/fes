package fogcast

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

type cd32DiscClient struct {
	*firmwareDisksClient
	discs   map[string]protocol.DiskImageStatus
	uploads int
	delay   time.Duration
}

func (c *cd32DiscClient) DiscImage(_ context.Context, source string) (protocol.DiskImageStatus, error) {
	return c.discs[source], nil
}

func (c *cd32DiscClient) StageDiscImage(_ context.Context, source string, _ int64, body io.Reader) (protocol.DiskImageStatus, error) {
	c.uploads++
	time.Sleep(c.delay)
	data, err := io.ReadAll(body)
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	sum := sha256.Sum256(data)
	status := protocol.DiskImageStatus{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)), Staged: true}
	c.staged[status.SHA256] = data
	c.discs[source] = status
	return status, nil
}

// A disc in the CD32 games folder starts the CD32 core: its image is copied
// to the kit once, and the two ROMs, which are separate files, are taken from
// the other Amigas' BIOS folder as one firmware.
func TestACD32DiscStartsFromItsFolder(t *testing.T) {
	ctx := t.Context()
	s, store, disks, _, _ := amigaTitle(t, "fes.amiga-cd32")
	client := &cd32DiscClient{firmwareDisksClient: disks, discs: map[string]protocol.DiskImageStatus{}}
	s.targetClients[s.sessionTargetNameLocked()] = client
	s.kitHost = true
	s.preparer = &romsource.Preparer{StagingRoot: t.TempDir()}

	kickstart, extended := bytes.Repeat([]byte{0x11}, 131072), bytes.Repeat([]byte{0x22}, 131072)
	sum := func(data []byte) string { return fmt.Sprintf("%x", sha1.Sum(data)) }
	saved := cd32ROMs
	cd32ROMs = [2]string{sum(kickstart), sum(extended)}
	t.Cleanup(func() { cd32ROMs = saved })

	discs := catalog.Root{ID: "cd32", System: protocol.AmigaCD32Platform, Path: t.TempDir()}
	floppies := catalog.Root{ID: "amiga", System: amigaSystem, Path: t.TempDir()}
	s.roots = []catalog.Root{discs, floppies}
	s.rootsByID = map[string]catalog.Root{discs.ID: discs, floppies.ID: floppies}
	iso, data, audio := bytes.Repeat([]byte{0xcd}, 32*2048), bytes.Repeat([]byte{0xda}, 20*2048), bytes.Repeat([]byte{0xaa}, 300*2352)
	for name, content := range map[string][]byte{
		filepath.Join(discs.Path, "Plain", "Plain.iso"):                   iso,
		filepath.Join(discs.Path, "Tracks", "Tracks.iso"):                 data,
		filepath.Join(discs.Path, "Tracks", "02.bin"):                     audio,
		filepath.Join(discs.Path, "Tracks", "Tracks.cue"):                 []byte("FILE \"Tracks.iso\" BINARY\n TRACK 01 MODE1/2048\n  INDEX 01 00:00:00\nFILE \"02.bin\" BINARY\n TRACK 02 AUDIO\n  INDEX 01 00:00:00\n"),
		filepath.Join(floppies.Path, catalog.BIOSFolder, "a-ext.rom"):     extended,
		filepath.Join(floppies.Path, catalog.BIOSFolder, "kick cd32.rom"): kickstart,
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, s.roots); err != nil {
		t.Fatal(err)
	}
	var pkg corepackage.Inspection
	packages, err := s.corePackages.List(ctx)
	if err != nil || len(packages) != 1 {
		t.Fatalf("packages %+v: %v", packages, err)
	}
	pkg = packages[0]
	if !protocol.StartsFromCD(pkg.Descriptor) {
		t.Fatal("the CD32 does not start from a CD")
	}
	s.kitHostInventory = func(context.Context) ([]localcores.Core, error) {
		return []localcores.Core{{CoreID: pkg.Descriptor.Core.ID, PackageID: pkg.PackageID}}, nil
	}
	all, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	games := map[string]catalog.Game{}
	for _, game := range all {
		if game.System == protocol.AmigaCD32Platform {
			games[game.RelativePath] = game
		}
	}
	if len(games) != 2 {
		t.Fatalf("games=%+v, want the plain disc and the CUE", games)
	}

	entries := map[string]string{}
	for path, size := range map[string]int64{"Plain/Plain.iso": int64(len(iso)), "Tracks/Tracks.cue": 0} {
		game := games[path]
		if err := s.PrepareDisc(ctx, game.ID); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		uploads := client.uploads
		entry, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
		if err != nil || entry.HasMedia() {
			t.Fatalf("%s: entry %+v: %v", path, entry, err)
		}
		entries[entry.GameID] = path
		again, err := s.KitHostEntry(ctx, pkg.PackageID, game.ID)
		if err != nil || again.GameID != entry.GameID {
			t.Fatalf("%s: a second entry %+v: %v", path, again, err)
		}
		loads := client.loads
		_, err = s.Launch(ctx, entry.GameID, nil)
		b := client.binding
		if client.loads != loads+1 || b.GameID != entry.GameID || b.CD == nil || b.Disk != nil || len(b.Floppies) != 0 {
			t.Fatalf("%s: loads=%d binding %+v: %v", path, client.loads, b, err)
		}
		if client.uploads != uploads {
			t.Errorf("%s: the launch copied the disc again", path)
		}
		image := client.staged[b.CD.SHA256]
		if int64(len(image)) != b.CD.Size || (size > 0 && !bytes.Equal(image, iso)) || (size == 0 && !bytes.HasPrefix(image, []byte("FESCD01"))) {
			t.Errorf("%s: %d bytes staged, binding %+v", path, len(image), b.CD)
		}
		staged, err := corepackage.StageROMInputBytes(ctx, t.TempDir(), client.body)
		if err != nil {
			t.Fatal(err)
		}
		sent, err := os.ReadFile(staged.FirmwarePath)
		staged.Cleanup()
		if err != nil || !bytes.Equal(sent, append(bytes.Clone(kickstart), extended...)) {
			t.Errorf("%s: wrong firmware sent: %v", path, err)
		}
	}
	if len(entries) != 2 || client.uploads != 2 {
		t.Errorf("%d entries and %d copies for two discs", len(entries), client.uploads)
	}

	// The kit keeps few discs: one that it dropped is copied again.
	// An entry that the person edits is their own, and keeps its disc. The copy
	// may take longer than the rest of a launch.
	clear(client.discs)
	s.uploadTimeout = 200 * time.Millisecond
	client.delay = 2 * s.uploadTimeout
	for id := range entries {
		if err := store.DetachKitHostEntry(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for id, path := range entries {
		client.binding = protocol.LibraryMachineBinding{}
		if _, err := s.Launch(ctx, id, nil); client.binding.GameID != id || client.binding.CD == nil {
			t.Errorf("%s: no disc after the kit dropped it: %v", path, err)
		}
	}
	// A disc that changed is another disc, also when its size stays.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(discs.Path, "Plain", "Plain.iso"), later, later); err != nil {
		t.Fatal(err)
	}
	uploads := client.uploads
	if err := s.PrepareDisc(ctx, games["Plain/Plain.iso"].ID); err != nil || client.uploads != uploads+1 {
		t.Errorf("copies %d after a change, want %d: %v", client.uploads, uploads+1, err)
	}
}
