package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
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

func TestPceCDChoosesCoreAndPackageOnBoundKit(t *testing.T) {
	de10 := misterShellPort("de10", "mister.pce", true)
	de10.Descriptor.ABI = corepackage.Contract{ID: "fes.application", Major: 1}
	de10.Descriptor.Target.ProgrammingProfile = "mister-pce-v1"
	de25 := misterShellPort("de25", protocol.MisterFesPCECore, true)
	game := catalog.Game{ID: "pcecd-disc", Title: "Disc", System: protocol.PceCDPlatform,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true}
	s := &Service{pceCDSystemCard: "/firmware/syscard.pce", targetClients: make(map[string]serviceClient)}
	for _, p := range []corepackage.Inspection{de10, de25} {
		s.targetClients[p.PackageID] = discKitClient{fakeServiceClient: &fakeServiceClient{}, profiles: []string{p.Descriptor.Target.ProgrammingProfile}}
	}
	for _, name := range []string{"disc.cue", "disc.CHD"} {
		game.RelativePath = name
		for _, list := range [][]corepackage.Inspection{{de10}, {de25}, {de10, de25}, {de25, de10}} {
			s.corePackages = directCDPackages{list: list}
			disc, err := s.directCDEntry(t.Context(), game)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range list {
				s.boundKitTarget = p.PackageID
				got, err := s.boundDiscEntry(t.Context(), &disc)
				if err != nil || got.GameID != game.ID || got.PackageID != p.PackageID || got.CoreID != p.Descriptor.Core.ID {
					t.Fatalf("%s on %s: entry %+v, %v", name, p.PackageID, got, err)
				}
			}
		}
	}
	game.RelativePath = "disc.iso"
	for _, list := range [][]corepackage.Inspection{{de10}, {de25, de25}, {misterShellPort("no-stream", protocol.MisterFesPCECore, false)}} {
		s.corePackages = directCDPackages{list: list}
		if _, err := s.directCDEntry(t.Context(), game); apiCode(err) != protocol.CodeUnsupportedOperation || !strings.Contains(err.Error(), "DE25") {
			t.Fatalf("invalid ISO selection accepted: %v", err)
		}
	}
}

func TestPceCDScannedDE25DiscStreams(t *testing.T) {
	ctx := t.Context()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	root := catalog.Root{ID: "discs", System: protocol.PceCDPlatform, Path: t.TempDir()}
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	p := misterShellPort("de25", protocol.MisterFesPCECore, true)
	s.corePackages = directCDPackages{list: []corepackage.Inspection{p}}
	if _, err := s.readCoreEntrySlot(ctx, p.Descriptor, 0, "blob", strings.Repeat("b", 64), "Disc.iso"); apiCode(err) != protocol.CodeUnsupportedOperation {
		t.Fatalf("a cartridge entry bypassed the disc library: %v", err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	card := bytes.Repeat([]byte{74}, 256<<10)
	iso := bytes.Repeat([]byte{42}, 4*2048)
	raw := bytes.Repeat([]byte{99}, 3*2352)
	write(filepath.Join(root.Path, "One.ISO"), iso)
	write(filepath.Join(root.Path, "Two.img"), raw)
	write(filepath.Join(root.Path, "Two.cue"), []byte(`FILE "Two.img" BINARY
 TRACK 01 AUDIO
  INDEX 01 00:00:00
 TRACK 02 MODE1/2352
  INDEX 01 00:00:01
`))
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, s.roots); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil || len(games) != 2 {
		t.Fatalf("scanned %+v, %v", games, err)
	}
	if _, err := s.directCDEntry(ctx, games[0]); apiCode(err) != protocol.CodeBadRequest || !strings.Contains(err.Error(), "BIOS folder of your PC Engine CD games folder") {
		t.Fatalf("launched without System Card: %v", err)
	}
	// The games folder alone makes the discs launchable, so Play reaches
	// the host and that error names the System Card.
	if !s.PlatformLaunchable(protocol.PceCDPlatform) {
		t.Fatal("PC Engine CD games folder is not launchable without a System Card")
	}
	s.pceCDSystemCard = filepath.Join(t.TempDir(), "syscard.pce")
	write(s.pceCDSystemCard, card)
	if !s.PlatformLaunchable(protocol.PceCDPlatform) {
		t.Fatal("configured PC Engine CD library is unavailable")
	}
	for _, game := range games {
		selection, err := s.directCDEntry(ctx, game)
		if err != nil || selection.CoreID != p.Descriptor.Core.ID || selection.PackageID != p.PackageID {
			t.Fatalf("%s: selected %+v, %v", game.RelativePath, selection, err)
		}
		media, digest, err := s.readDirectCD(ctx, game.ID, p.Descriptor)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(media)
		if err = errors.Join(err, media.Close()); err != nil || int64(len(body)) != media.size || !misterTypedMedia(p.Descriptor, []*coreEntryMedia{media}) {
			t.Fatalf("%s: untyped or incomplete media: %v", game.RelativePath, err)
		}
		switch game.RelativePath {
		case "One.ISO":
			if media.extension != "iso" || digest != fmt.Sprintf("%x", sha256.Sum256(iso)) || len(body) != 20+len(card)+len(iso) ||
				string(body[:8]) != "FESBOOT1" || binary.LittleEndian.Uint32(body[8:]) != 1 || binary.LittleEndian.Uint32(body[12:]) != 0 ||
				binary.LittleEndian.Uint32(body[16:]) != uint32(len(card)) || !bytes.Equal(body[20:20+len(card)], card) || !bytes.Equal(body[20+len(card):], iso) {
				t.Fatal("incorrect slot 0 System Card, ISO payload or binding")
			}
			write(s.pceCDSystemCard, card[1:])
			if _, _, err := s.readDirectCD(ctx, game.ID, p.Descriptor); apiCode(err) != protocol.CodeBadRequest {
				t.Fatalf("short System Card accepted: %v", err)
			}
			write(s.pceCDSystemCard, card)
		case "Two.cue":
			if media.extension != "pcd" || digest != fmt.Sprintf("%x", sha256.Sum256(body)) || len(body) != 40+len(card)+len(raw) ||
				string(body[:8]) != "FESPCD2\x00" || binary.LittleEndian.Uint32(body[8:]) != 2 || binary.LittleEndian.Uint32(body[12:]) != 3 ||
				!bytes.Equal(body[40:40+len(card)], card) || !bytes.Equal(body[40+len(card):], raw) {
				t.Fatal("incorrect mixed-mode envelope or binding")
			}
		default:
			t.Fatalf("unexpected game %s", game.RelativePath)
		}
	}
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

// An N64 games folder with no boot ROM yet: its cartridges go to the host,
// whose launch names the file, and a boot ROM put in the BIOS folder later
// (as the games page does) is used at the next Play, with no restart.
func TestAnN64GamesFolderNamesTheMissingBootROMAndTakesItLater(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	s.corePackages = directCDPackages{list: []corepackage.Inspection{misterShellPort("n64", protocol.MisterN64Core, true)}}
	folder := filepath.Join(t.TempDir(), "N64")
	root := catalog.Root{ID: "n64", System: protocol.N64Platform, Path: folder}
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	game := catalog.Game{ID: "n64-cart", Title: "Game", System: protocol.N64Platform, RelativePath: "Game.z64",
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true}

	if !s.PlatformLaunchable(protocol.N64Platform) {
		t.Fatal("an N64 games folder without a boot ROM is not launchable, so Play would skip the host")
	}
	if _, err := s.directCDEntry(ctx, game); apiCode(err) != protocol.CodeBadRequest ||
		!strings.Contains(err.Error(), "boot.rom or pif.ntsc.rom") || !strings.Contains(err.Error(), "BIOS folder of your N64 games folder") {
		t.Fatalf("launch without a boot ROM: %v", err)
	}
	writeSized(t, filepath.Join(folder, catalog.BIOSFolder, "boot.rom"), 2<<10)
	entry, err := s.directCDEntry(ctx, game)
	if err != nil || entry.PackageID != "n64" {
		t.Fatalf("launch after the boot ROM arrived: %+v, %v", entry, err)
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

// An arcade game whose MAME zip is missing says which zip to add, in words
// the launch box shows; names an MRA gives that are not plain file names
// stay behind the general answer.
func TestAnArcadeGameWithoutItsZipNamesTheZip(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	library := t.TempDir()
	writeMRA := func(zip string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(library, "Pac-Man.mra"),
			[]byte(`<x><rbf>Pacman</rbf><rom index="0" zip="`+zip+`"><part name="pacman.6e"/></rom></x>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeMRA("pacman.zip|puckman.zip")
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
	core := misterShellPort("pacman", "mister.pacman", true).Descriptor
	_, _, err = s.readDirectCD(ctx, games[0].ID, core)
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || !apiErr.ForUser || apiErr.Phase != "admission" {
		t.Fatalf("launch without the zip: %#v", err)
	}
	want := "this game needs its MAME zip pacman.zip or puckman.zip: add it to Arcade on the games page"
	if message, _ := SafeTargetDiagnostic(apiErr); message != want {
		t.Fatalf("the player reads %q, want %q", message, want)
	}

	// Only the file name of a zip shows, and only a plain one.
	writeMRA("../private/secret.zip")
	_, _, err = s.readDirectCD(ctx, games[0].ID, core)
	if !errors.As(err, &apiErr) || strings.Contains(apiErr.Message, "private") {
		t.Fatalf("a zip's folder reached the player: %#v", err)
	}
	writeMRA("pac man <b>.zip")
	_, _, err = s.readDirectCD(ctx, games[0].ID, core)
	if !errors.As(err, &apiErr) || apiErr.ForUser {
		t.Fatalf("a zip name that is not plain reached the player: %#v", err)
	}
}

// A zip of another MAME version is named too, not "request is invalid".
func TestAnArcadeZipOfAnotherMAMEVersionIsNamed(t *testing.T) {
	err := arcadeZipRefusal(fmt.Errorf("launch: %w", &catalog.ArcadeZipVersionError{Zips: []string{"1941.zip"}, Part: "41em_30.11f"}))
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("no refusal: %v", err)
	}
	want := "1941.zip is from a different MAME version: add the one from a current MAME set to Arcade on the games page"
	if message, phase := SafeTargetDiagnostic(apiErr); message != want || phase != "admission" {
		t.Fatalf("the player reads %q in %q, want %q", message, phase, want)
	}
}

func TestMegaCDOptional32XBoot(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	master, slave := make([]byte, 2048), make([]byte, 1024)
	master[0], master[2047], slave[0], slave[1023] = 0x11, 0x22, 0x33, 0x44
	write("32x_m_bios.bin", master)
	fw := map[string]string{"sega32x": dir}
	core := misterShellPort("de25", protocol.MisterMegaCDCore, true).Descriptor
	core.ABI.Minor = 6
	disc := func(size int64) *coreEntryMedia {
		return &coreEntryMedia{ReadCloser: io.NopCloser(strings.NewReader("FESMCD1\x00disc")), mediaID: "original-disc", size: size, stream: true}
	}
	plain := func(d corepackage.Descriptor, files map[string]string, name string) {
		t.Helper()
		input := disc(12)
		got, err := withMegaCDBootROMs(d, files, name, input)
		if err != nil || got != input {
			t.Fatalf("plain launch changed: %v", err)
		}
		got.Close()
	}
	plain(core, fw, "game.cue")
	core.Format = 6
	core.Firmware = &corepackage.FirmwareDeclaration{Slots: []corepackage.FirmwareSlotDescriptor{{
		ID: "sega32x", Delivery: "mister-ioctl", WhenExtensions: []string{".cue", ".chd"},
		Files: []corepackage.FirmwareFileDescriptor{
			{Role: "master", TargetIndex: 6, Candidates: []string{"32x_m_bios.bin"}, Sizes: []int64{2048}},
			{Role: "slave", TargetIndex: 6, Candidates: []string{"32x_s_bios.bin"}, Sizes: []int64{1024}},
		},
	}}}
	plain(core, nil, "game.cue")
	plain(core, fw, "game.bin")
	de10 := core
	de10.Target.ProgrammingProfile = protocol.MegaCDProfile
	plain(de10, fw, "game.cue")
	bad := func(size int64) {
		t.Helper()
		input := disc(size)
		defer input.Close()
		if got, err := withMegaCDBootROMs(core, fw, "game.chd", input); err == nil || got != nil {
			t.Fatal("invalid 32X launch accepted")
		}
	}
	bad(12) // no slave
	write("32x_s_bios.bin", slave[:1023])
	bad(12)
	write("32x_s_bios.bin", slave)
	bad(protocol.PceCDMaxBytes - 3099)
	want := []byte("FESBOOT1")
	for _, v := range []uint32{2, 6, 2048, 6, 1024} {
		want = binary.LittleEndian.AppendUint32(want, v)
	}
	want = append(want, master...)
	want = append(want, slave...)
	want = append(want, "FESMCD1\x00disc"...)
	for _, name := range []string{"Game.CUE", "dir/Game.chd"} {
		input := disc(protocol.PceCDMaxBytes - 3100) // The disc is streamed, independent of the cartridge limit.
		got, err := withMegaCDBootROMs(core, fw, name, input)
		if err != nil || got.mediaID != input.mediaID || got.size != protocol.PceCDMaxBytes || !got.stream {
			t.Fatalf("boot binding or size: %v %v", got, err)
		}
		payload, err := io.ReadAll(got)
		if err != nil || !slices.Equal(payload, want) {
			t.Fatalf("wrong boot file order or bytes for %s: %v", name, err)
		}
		got.Close()
	}
	core.Firmware.Slots[0].Files[1].TargetIndex = 5
	bad(12)
}
