package fogcast

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
)

func testModel3Descriptor() corepackage.Descriptor {
	return corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: protocol.Model3Core, Name: "Sega Model 3", Version: "0.1.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: protocol.Model3Profile},
		ABI:    corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
			{ID: "fes.keyboard.hid", Major: 1, Minor: 0, Required: true},
			{ID: "fes.gamepad.ports", Major: 1, Minor: 0, Required: true},
			{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0, Required: true},
			{ID: "fes.video.session-display", Major: 1, Minor: 0, Required: true},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0, Required: true},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3, Required: true},
			{ID: "fes.memory.hps-ddr", Major: 1, Minor: 0, Required: true},
			{ID: "fes.fabric.de25-hps-window", Major: 1, Minor: 0, Required: true},
			{ID: protocol.Model3LoaderInterface, Major: 1, Minor: 0, Required: true},
			{ID: "fes.capture.de25-native", Major: 1, Minor: 0, Required: false},
		},
	}
}

func TestModel3ContractAndHeaders(t *testing.T) {
	desc := testModel3Descriptor()
	if !protocol.DeclaresModel3(desc) {
		t.Fatalf("expected DeclaresModel3=true for %+v", desc)
	}
	// The core's page and tile list scanned games only for such a core.
	if !localcores.FromInspection(corepackage.Inspection{Descriptor: desc}, "").Cartridge {
		t.Fatal("a Model 3 core plays no scanned games")
	}
	alt := desc
	alt.Core.ID = "org.model3-alt"
	if !protocol.DeclaresModel3(alt) || !directCDPackageTakesDisc(alt) {
		t.Fatal("expected non-fes.model3 core ID with Model 3 profile and loader interface accepted")
	}
	emptyID := desc
	emptyID.Core.ID = ""
	if protocol.DeclaresModel3(emptyID) || directCDPackageTakesDisc(emptyID) {
		t.Fatal("expected empty core ID rejected for Model 3")
	}
	if !directCDPackageTakesDisc(desc) {
		t.Fatal("expected directCDPackageTakesDisc=true for model3 package")
	}
	if !protocol.IsDirectMediaPlatform(protocol.Model3Platform) {
		t.Fatal("expected IsDirectMediaPlatform(model3)=true")
	}
	if !(&Service{}).PlatformLaunchable(protocol.Model3Platform) {
		t.Fatal("expected PlatformLaunchable(model3)=true")
	}
	for _, okZip := range []string{"vf3.zip", "scud.zip", "lemans24.zip", "daytona2.zip", "dayto2pe.zip", "swtrilgy.zip", "spikeout.zip", "spikeofe.zip", "dirtdvls.zip"} {
		if !directMediaFile(catalog.Game{System: protocol.Model3Platform, RelativePath: okZip}) {
			t.Fatalf("expected %s admitted", okZip)
		}
	}
	if directMediaFile(catalog.Game{System: protocol.Model3Platform, RelativePath: "unknown_m3.zip"}) {
		t.Fatal("expected unknown_m3.zip rejected")
	}
	// Missing loader interface must be rejected.
	withoutLoader := desc
	withoutLoader.Interfaces = withoutLoader.Interfaces[:9]
	if protocol.DeclaresModel3(withoutLoader) || directCDPackageTakesDisc(withoutLoader) {
		t.Fatal("expected package without de25-model3-loader rejected")
	}
	// LibraryMachineBinding round-trip and mutual exclusion.
	sha := fmt.Sprintf("%x", sha256.Sum256([]byte("fesm3r1")))
	binding := protocol.LibraryMachineBinding{GameID: "vf3", Model3Image: sha}
	if !binding.Valid() {
		t.Fatalf("expected valid binding: %+v", binding)
	}
	h := http.Header{}
	binding.SetHeaders(h)
	parsed, ok := protocol.LibraryMachineHeaders(h)
	if !ok || parsed == nil || parsed.GameID != "vf3" || parsed.Model3Image != sha {
		t.Fatalf("round-trip got (%+v, %v)", parsed, ok)
	}
	h.Set(protocol.DreamcastImageHeader, sha)
	if _, ok := protocol.LibraryMachineHeaders(h); ok {
		t.Fatal("expected Model3Image + DreamcastImage rejected")
	}
	both := protocol.LibraryMachineBinding{GameID: "vf3", Model3Image: sha, DreamcastImage: sha}
	if both.Valid() {
		t.Fatal("expected Model3Image + DreamcastImage Valid()=false")
	}
}

// A Model 3 set in an arcade folder is read from there for its launch.
func TestModel3ReadsASetInAnArcadeFolder(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(filepath.Join(t.TempDir(), "catalog.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	folder := t.TempDir()
	emptyZIP := "PK\x05\x06" + strings.Repeat("\x00", 18)
	if err := os.WriteFile(filepath.Join(folder, "scud.zip"), []byte(emptyZIP), 0o644); err != nil {
		t.Fatal(err)
	}
	root := catalog.Root{ID: "arcade", System: protocol.ArcadePlatform, Path: folder}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, s.roots); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 || games[0].System != protocol.Model3Platform {
		t.Fatalf("games = %+v, %v", games, err)
	}
	// The set is opened: what stops it is its missing ROMs, not its folder.
	_, err = s.readModel3(ctx, games[0].ID)
	if err == nil || !strings.Contains(err.Error(), "epr-") && !strings.Contains(err.Error(), "mpr-") {
		t.Fatalf("read the set: %v", err)
	}
}
