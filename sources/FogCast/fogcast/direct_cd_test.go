package fogcast

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type directCDPackages struct{ list []corepackage.Inspection }

func (p directCDPackages) Import(context.Context, int64, io.Reader) (corepackage.Inspection, bool, error) {
	return corepackage.Inspection{}, false, errors.New("unused")
}
func (p directCDPackages) List(context.Context) ([]corepackage.Inspection, error) { return p.list, nil }
func (p directCDPackages) Inspect(context.Context, string) (corepackage.Inspection, error) {
	return corepackage.Inspection{}, errors.New("unused")
}
func (p directCDPackages) Read(context.Context, string) (corepackage.Inspection, []byte, error) {
	return corepackage.Inspection{}, nil, errors.New("unused")
}

func misterShellPort(id, core string, files bool) corepackage.Inspection {
	d := corepackage.Descriptor{Format: 2, Core: corepackage.Core{ID: core},
		Target: corepackage.Target{ProgrammingProfile: protocol.MisterShellProfile},
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 4}}
	if files {
		d.Interfaces = []corepackage.Interface{{ID: "fes.media.blob", Major: 1, Required: true},
			{ID: "fes.media.blob-stream", Major: 1, Required: true}}
	}
	return corepackage.Inspection{PackageID: id, Descriptor: d}
}

func TestAPsxDiscLaunchesOnTheMisterShellPsxPort(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	game := catalog.Game{ID: "psx-disc", Title: "Disc", System: protocol.PsxPlatform, RelativePath: "Disc/Disc.cue",
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true}
	s.corePackages = directCDPackages{list: []corepackage.Inspection{
		misterShellPort("snes", "mister.snes", true),
		misterShellPort("menu-only", protocol.MisterPsxCore, false),
		misterShellPort("psx", protocol.MisterPsxCore, true),
	}}

	if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeBadRequest || s.PlatformLaunchable(protocol.PsxPlatform) {
		t.Fatalf("a PSX disc launched without psx_bios: %v", err)
	}
	s.psxBIOS = "/firmware/psx.bin"
	if !s.PlatformLaunchable(protocol.PsxPlatform) {
		t.Fatal("PSX discs are not launchable with psx_bios")
	}
	entry, err := s.directCDEntry(ctx, game)
	if err != nil || entry.PackageID != "psx" || entry.CoreID != protocol.MisterPsxCore || entry.GameID != game.ID {
		t.Fatalf("entry = %+v, %v", entry, err)
	}
	chd := game
	chd.RelativePath = "Disc.chd"
	if _, err := s.directCDEntry(ctx, chd); err != nil {
		t.Fatalf("CHD disc: %v", err)
	}
	iso := game
	iso.RelativePath = "Disc.iso"
	if _, err := s.directCDEntry(ctx, iso); apiCode(err) != protocol.CodeROMNotFound {
		t.Fatalf("an ISO launched as a PSX disc: %v", err)
	}
	s.corePackages = directCDPackages{list: []corepackage.Inspection{misterShellPort("psx", protocol.MisterPsxCore, true),
		misterShellPort("psx-2", protocol.MisterPsxCore, true)}}
	if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("two PSX packages: %v", err)
	}
	s.corePackages = directCDPackages{}
	if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("no PSX package: %v", err)
	}
}

func TestAnN64CartridgeLaunchesOnTheMisterShellN64Port(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	s.corePackages = directCDPackages{list: []corepackage.Inspection{
		misterShellPort("menu-only", protocol.MisterN64Core, false),
		misterShellPort("n64", protocol.MisterN64Core, true),
	}}
	game := catalog.Game{ID: "n64-cart", Title: "Game", System: protocol.N64Platform, RelativePath: "Game.z64",
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true}
	if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeBadRequest || s.PlatformLaunchable(protocol.N64Platform) {
		t.Fatalf("a cartridge launched without n64_boot: %v", err)
	}
	s.n64Boot = "/firmware/n64"
	if !s.PlatformLaunchable(protocol.N64Platform) {
		t.Fatal("cartridges are not launchable with n64_boot")
	}
	for _, name := range []string{"Game.z64", "Game.N64", "Game.v64"} {
		game.RelativePath = name
		entry, err := s.directCDEntry(ctx, game)
		if err != nil || entry.PackageID != "n64" || entry.CoreID != protocol.MisterN64Core || entry.GameID != game.ID {
			t.Fatalf("%s: entry = %+v, %v", name, entry, err)
		}
	}
	game.RelativePath = "Game.bin"
	if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeROMNotFound {
		t.Fatalf("a .bin launched as a cartridge: %v", err)
	}
}

func TestAnArcadeGameLaunchesOnTheCoreItsMRANames(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	library := t.TempDir()
	if err := os.WriteFile(filepath.Join(library, "Game.mra"),
		[]byte(`<x><rbf>Pacman</rbf><rotation>vertical (ccw)</rotation><rom index="0"><part>01 02</part></rom></x>`), 0o644); err != nil {
		t.Fatal(err)
	}
	root := catalog.Root{ID: "arcade", System: protocol.ArcadePlatform, Path: library}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 1 {
		t.Fatalf("games %+v, %v", games, err)
	}
	if !s.PlatformLaunchable(protocol.ArcadePlatform) {
		t.Fatal("arcade games are not launchable")
	}
	s.corePackages = directCDPackages{list: []corepackage.Inspection{misterShellPort("nes", "mister.nes", true)}}
	if _, err := s.directCDEntry(ctx, games[0]); apiCode(err) != protocol.CodeUnsupportedOperation || !strings.Contains(err.Error(), "mister.pacman") {
		t.Fatalf("without its core: %v", err)
	}
	s.corePackages = directCDPackages{list: []corepackage.Inspection{misterShellPort("nes", "mister.nes", true),
		misterShellPort("pacman", "mister.pacman", true)}}
	entry, err := s.directCDEntry(ctx, games[0])
	if err != nil || entry.PackageID != "pacman" || entry.CoreID != "mister.pacman" {
		t.Fatalf("entry = %+v, %v", entry, err)
	}
	core := misterShellPort("pacman", "mister.pacman", true).Descriptor
	turning := core
	turning.Interfaces = append(slices.Clone(core.Interfaces), corepackage.Interface{ID: "fes.arcade.rotation", Major: 1, Required: true})
	for turn, d := range map[byte]corepackage.Descriptor{0: core, 3: turning} {
		media, digest, err := s.readDirectCD(ctx, games[0].ID, d)
		if err != nil {
			t.Fatal(err)
		}
		defer media.Close()
		data, err := io.ReadAll(media)
		if err != nil || int64(len(data)) != media.size || !media.stream || digest == "" || string(data[:7]) != "FESMRA1" || data[28] != turn {
			t.Fatalf("media %q (%d), turn %d, %v", data, media.size, turn, err)
		}
	}
}
