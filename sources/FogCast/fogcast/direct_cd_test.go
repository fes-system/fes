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

type discKitClient struct {
	*fakeServiceClient
	profiles []string
}

func (c discKitClient) Capabilities(context.Context) (protocol.TargetCapabilities, error) {
	return protocol.TargetCapabilities{ProgrammingProfiles: c.profiles}, nil
}

func TestMegaCDChoosesPackageOnBoundKit(t *testing.T) {
	ctx := context.Background()
	de10 := misterShellPort("de10", protocol.MisterMegaCDCore, true)
	de10.Descriptor.ABI = corepackage.Contract{ID: "fes.application", Major: 1}
	de10.Descriptor.Target.ProgrammingProfile = protocol.MegaCDProfile
	de25 := misterShellPort("de25", protocol.MisterMegaCDCore, true)
	de25.Descriptor.ABI.Minor = 6
	old := de25
	old.Descriptor.ABI.Minor = 5
	game := catalog.Game{ID: "sega-disc", Title: "Disc", System: protocol.MegaCDPlatform, RelativePath: "Disc/Disc.cue",
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true}
	kit := func(profiles ...string) serviceClient {
		return discKitClient{fakeServiceClient: &fakeServiceClient{}, profiles: profiles}
	}
	s := &Service{megaCDBIOS: "/firmware/bios.bin", selectedTarget: "de10", targetClients: map[string]serviceClient{
		"de10": kit(protocol.MegaCDProfile), "de25": kit("de25-linux-menu-v1", protocol.MisterShellProfile),
		"neither": kit("other"), "both": kit(protocol.MegaCDProfile, protocol.MisterShellProfile),
	}}
	for _, list := range [][]corepackage.Inspection{{de10}, {de25}, {de10, de25}, {de25, de10}} {
		s.corePackages = directCDPackages{list: list}
		disc, err := s.directCDEntry(ctx, game)
		if err != nil {
			t.Fatal(err)
		}
		for _, packageInfo := range list {
			s.boundKitTarget = packageInfo.PackageID
			got, err := s.boundDiscEntry(ctx, &disc)
			if err != nil || got.PackageID != s.boundKitTarget || got.GameID != game.ID || got.CoreID != protocol.MisterMegaCDCore {
				t.Fatalf("bound to %s, got %+v, %v", s.boundKitTarget, got, err)
			}
		}
		if len(list) == 2 {
			for _, target := range []string{"neither", "both"} {
				s.boundKitTarget = target
				if _, err := s.boundDiscEntry(ctx, &disc); apiCode(err) != protocol.CodeUnsupportedOperation {
					t.Fatalf("target %s: %v", target, err)
				}
			}
		}
	}
	for _, list := range [][]corepackage.Inspection{{old}, {de25, de25}, {de10, de10}, {de10, de25, de10}} {
		s.corePackages = directCDPackages{list: list}
		if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeUnsupportedOperation {
			t.Fatalf("invalid packages accepted: %v", err)
		}
	}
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

	// The package selected from the MRA must also be the one whose
	// transfer rules are used when the host reopens it for launch.
	cps := misterShellPort("cps", "mister.jtcps2", true)
	s.corePackages = directCDPackages{list: []corepackage.Inspection{cps}}
	if err := os.WriteFile(filepath.Join(library, "Game.mra"),
		[]byte(`<x><rbf>jtcps2</rbf><rom index="0" address="0x30000000"><part>01 02</part></rom></x>`), 0o644); err != nil {
		t.Fatal(err)
	}
	entry, err = s.directCDEntry(ctx, games[0])
	if err != nil || entry.PackageID != "cps" {
		t.Fatalf("entry = %+v, %v", entry, err)
	}
	media, _, err := s.readDirectCD(ctx, games[0].ID, cps.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	media.Close()
	if _, _, err := s.readDirectCD(ctx, games[0].ID, core); apiCode(err) != protocol.CodeBadRequest {
		t.Fatalf("arcade staging address on a different board: %v", err)
	}
}
