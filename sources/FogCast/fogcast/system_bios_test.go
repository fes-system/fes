package fogcast

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

func writeSized(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSystemBIOSComesFromTheGamesFolderWithoutASetting(t *testing.T) {
	games := t.TempDir()
	neo := filepath.Join(games, "neogeo")
	psx := filepath.Join(games, "psx")
	s := &Service{roots: []catalog.Root{
		{ID: "neo", System: protocol.NeoGeoPlatform, Path: neo},
		{ID: "psx", System: protocol.PsxPlatform, Path: psx},
	}}

	// No BIOS folder yet: launchable all the same, so the launch says what
	// to put where instead of the kit starting the core without a BIOS.
	if !s.PlatformLaunchable(protocol.NeoGeoPlatform) || s.neoGeoBIOSDir() != "" {
		t.Fatalf("Neo Geo games folder without a BIOS folder: launchable=%v dir=%q", s.PlatformLaunchable(protocol.NeoGeoPlatform), s.neoGeoBIOSDir())
	}
	if s.PlatformLaunchable(protocol.N64Platform) {
		t.Fatal("N64 launchable with no N64 games folder and no setting")
	}
	var admission *protocol.APIError
	err := MissingSystemBIOS(protocol.NeoGeoPlatform)
	if !errors.As(err, &admission) || !strings.Contains(err.Error(), "sp-s2.sp1 or neo-epo.sp1, 000-lo.lo, sfix.sfix or sfix.sfx") ||
		!strings.Contains(err.Error(), "BIOS folder of your Neo Geo games folder") {
		t.Fatalf("missing BIOS error = %v", err)
	}

	// A BIOS folder with only part of the set: launchable, so the launch can
	// name the missing file; the folder is still the one used.
	bios := filepath.Join(neo, catalog.BIOSFolder)
	writeSized(t, filepath.Join(bios, "sp-s2.sp1"), 128<<10)
	if !s.PlatformLaunchable(protocol.NeoGeoPlatform) || s.neoGeoBIOSDir() != bios {
		t.Fatalf("partial set: launchable=%v dir=%q", s.PlatformLaunchable(protocol.NeoGeoPlatform), s.neoGeoBIOSDir())
	}
	writeSized(t, filepath.Join(bios, "000-lo.lo"), 128<<10)
	writeSized(t, filepath.Join(bios, "sfix.sfix"), 128<<10)
	if got := s.neoGeoBIOSDir(); got != bios {
		t.Fatalf("neoGeoBIOSDir = %q, want %q", got, bios)
	}

	// A setting still wins.
	s.neoGeoBIOS = "/firmware/neogeo"
	if got := s.neoGeoBIOSDir(); got != "/firmware/neogeo" {
		t.Fatalf("configured neoGeoBIOSDir = %q", got)
	}

	// A file-sized BIOS: any name of the right size, plain files only.
	writeSized(t, filepath.Join(psx, catalog.BIOSFolder, "notes.txt"), 12)
	if s.psxBIOSFile() != "" {
		t.Fatal("PSX BIOS from a file of the wrong size")
	}
	writeSized(t, filepath.Join(psx, catalog.BIOSFolder, "scph5501.bin"), 512<<10)
	if got, want := s.psxBIOSFile(), filepath.Join(psx, catalog.BIOSFolder, "scph5501.bin"); got != want {
		t.Fatalf("psxBIOSFile = %q, want %q", got, want)
	}
}

func TestSystemBIOSPrefersAFolderWithTheWholeSet(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	s := &Service{roots: []catalog.Root{
		{ID: "a", System: protocol.N64Platform, Path: first},
		{ID: "b", System: protocol.N64Platform, Path: second},
	}}
	writeSized(t, filepath.Join(first, catalog.BIOSFolder, "readme.txt"), 3)
	writeSized(t, filepath.Join(second, catalog.BIOSFolder, "pif.ntsc.rom"), 2<<10)
	if got, want := s.n64BootDir(), filepath.Join(second, catalog.BIOSFolder); got != want {
		t.Fatalf("n64BootDir = %q, want %q", got, want)
	}
}

func TestMisterBootROMsComeFromTheGamesFolder(t *testing.T) {
	gba, other := t.TempDir(), t.TempDir()
	s := &Service{roots: []catalog.Root{
		{ID: "gba", System: "gba", Path: gba},
		{ID: "x", System: "c64", Path: other},
	}}
	port := corepackage.Descriptor{Core: corepackage.Core{ID: "mister.gba", Name: "Game Boy Advance"}}
	if got := s.misterBootFiles(port); got["gba_bios"] != "" {
		t.Fatalf("boot ROMs with no BIOS folder = %v", got)
	}
	_, err := misterBootPrefix(corepackage.Descriptor{Core: corepackage.Core{ID: "mister.nes", Name: "NES"}, ABI: corepackage.Contract{ID: "fes.mister-shell"}}, s.misterBootFiles(port), "fds")
	if err == nil || !strings.Contains(err.Error(), "BIOS folder of its games folder") {
		t.Fatalf("missing FDS BIOS error = %v", err)
	}
	// Outside the port's own folders, a nameless file counts only when it is
	// the only one of its size.
	writeSized(t, filepath.Join(other, catalog.BIOSFolder, "a.rom"), 16<<10)
	if got := s.misterBootFiles(port)["gba_bios"]; got != filepath.Join(other, catalog.BIOSFolder, "a.rom") {
		t.Fatalf("lone 16 KiB file elsewhere = %q", got)
	}
	writeSized(t, filepath.Join(other, catalog.BIOSFolder, "b.rom"), 16<<10)
	if got := s.misterBootFiles(port)["gba_bios"]; got != "" {
		t.Fatalf("two 16 KiB files elsewhere = %q, want none", got)
	}
	writeSized(t, filepath.Join(gba, catalog.BIOSFolder, "gba_bios.bin"), 16<<10)
	if got := s.misterBootFiles(port)["gba_bios"]; got != filepath.Join(gba, catalog.BIOSFolder, "gba_bios.bin") {
		t.Fatalf("gba_bios = %q", got)
	}
	s.misterBootROMs = map[string]string{"gba_bios": "/firmware/gba.bin"}
	if got := s.misterBootFiles(port)["gba_bios"]; got != "/firmware/gba.bin" {
		t.Fatalf("configured gba_bios = %q", got)
	}

	// A slot of several named files resolves to the folder holding them all.
	cd := t.TempDir()
	s = &Service{roots: []catalog.Root{{ID: "32x", System: protocol.Sega32XPlatform, Path: cd}}}
	tower := corepackage.Descriptor{Format: 6, Core: corepackage.Core{ID: protocol.MisterMegaCDCore}, Firmware: &corepackage.FirmwareDeclaration{
		Slots: []corepackage.FirmwareSlotDescriptor{{ID: "sega32xcart", Required: true, Delivery: "mister-ioctl", Files: []corepackage.FirmwareFileDescriptor{
			{Role: "master", Candidates: []string{"32X_M_BIOS.BIN"}, Sizes: []int64{2048}},
			{Role: "slave", Candidates: []string{"32X_S_BIOS.BIN"}, Sizes: []int64{1024}},
		}}}}}
	bios := filepath.Join(cd, catalog.BIOSFolder)
	writeSized(t, filepath.Join(bios, "32X_M_BIOS.BIN"), 2048)
	if got := s.misterBootFiles(tower)["sega32xcart"]; got != "" {
		t.Fatalf("half a 32X set = %q", got)
	}
	if !s.PlatformLaunchable(protocol.Sega32XPlatform) {
		t.Fatal("32X not launchable with a games folder")
	}
	writeSized(t, filepath.Join(bios, "32X_S_BIOS.BIN"), 1024)
	if got := s.misterBootFiles(tower)["sega32xcart"]; got != bios {
		t.Fatalf("sega32xcart = %q, want %q", got, bios)
	}
	if parts := MisterBootROMParts(tower); len(parts) != 2 || parts[0].Label != "32X boot ROM (master)" || parts[0].Optional {
		t.Fatalf("parts = %+v", parts)
	}
}

func TestDreamcastAndDSFirmwareComeFromTheGamesFolder(t *testing.T) {
	dc, nds := t.TempDir(), t.TempDir()
	s := &Service{roots: []catalog.Root{
		{ID: "dc", System: protocol.DreamcastPlatform, Path: dc},
		{ID: "nds", System: protocol.NDSPlatform, Path: nds},
	}}
	writeSized(t, filepath.Join(dc, catalog.BIOSFolder, "dc_boot.bin"), 2<<20)
	writeSized(t, filepath.Join(dc, catalog.BIOSFolder, "dc_flash.bin"), 128<<10)
	if s.dreamcastBIOSFile() != filepath.Join(dc, catalog.BIOSFolder, "dc_boot.bin") || s.dreamcastFlashFile() != filepath.Join(dc, catalog.BIOSFolder, "dc_flash.bin") {
		t.Fatalf("dreamcast = %q %q", s.dreamcastBIOSFile(), s.dreamcastFlashFile())
	}
	if !s.PlatformLaunchable(protocol.DreamcastPlatform) {
		t.Fatal("Dreamcast not launchable with its BIOS")
	}
	writeSized(t, filepath.Join(nds, catalog.BIOSFolder, "bios7.bin"), int(protocol.NDSBIOS7Bytes))
	writeSized(t, filepath.Join(nds, catalog.BIOSFolder, "bios9.bin"), int(protocol.NDSBIOS9Bytes))
	writeSized(t, filepath.Join(nds, catalog.BIOSFolder, "firmware.bin"), int(protocol.NDSFirmwareBytes))
	if got := s.ndsSystemFolder(); got != filepath.Join(nds, catalog.BIOSFolder) {
		t.Fatalf("nds = %q", got)
	}
}

// slowShare gives s a games folder on a network share whose BIOS folders are
// still being read, for longer than a menu waits; the read ends soon, and
// then folders are found.
func slowShare(s *Service, system protocol.System, folders map[protocol.System][]string) {
	root := catalog.Root{ID: "share", System: system, Path: catalog.NetworkShareMountDir + "/nas/Games/" + string(system)}
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	_, far := s.biosPlaces()
	c, reading := &s.shareBIOSFolders, make(chan struct{})
	c.mu.Lock()
	c.reading, c.began, c.at = reading, time.Now().Add(-sharedBIOSWait), time.Time{}
	c.mu.Unlock()
	time.AfterFunc(100*time.Millisecond, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.key, c.at, c.reading = far.key(), time.Now(), nil
		c.index = biosIndex{folders: folders}
		close(reading)
	})
}

// A launch that finds no BIOS waits for a share that is still being read,
// and doesn't say that a BIOS is missing which is there.
func TestALaunchWaitsForTheBIOSOnASlowShare(t *testing.T) {
	ctx := context.Background()
	for system, file := range map[protocol.System]string{
		protocol.NeoGeoPlatform: "Game.neo", protocol.N64Platform: "Game.z64", protocol.PsxPlatform: "Game.cue",
		protocol.MegaCDPlatform: "Game.cue", protocol.PceCDPlatform: "Game.cue", protocol.DreamcastPlatform: "Game.gdi",
	} {
		t.Run(string(system), func(t *testing.T) {
			spec, _ := protocol.SystemBIOSFor(system)
			dir := t.TempDir()
			for i, part := range spec.Parts {
				if part.Optional {
					continue // an optional part is not waited for
				}
				name := fmt.Sprintf("part%d.bin", i)
				if len(part.Names) > 0 {
					name = part.Names[0]
				}
				writeSized(t, filepath.Join(dir, name), int(part.Sizes[0]))
			}
			s := &Service{}
			game := catalog.Game{ID: "game", System: system, RelativePath: file, Kind: catalog.SourceKindRaw}
			missing := MissingSystemBIOS(system).Error()
			// The file itself is offline, so the launch stops right after the BIOS.
			slowShare(s, system, map[protocol.System][]string{system: {dir}})
			if _, err := s.directCDEntry(ctx, game); err == nil || err.Error() == missing {
				t.Fatalf("with the BIOS on a slow share: %v", err)
			}
			slowShare(s, system, nil)
			if _, err := s.directCDEntry(ctx, game); err == nil || err.Error() != missing {
				t.Fatalf("with no BIOS there: %v", err)
			}
		})
	}
}

// Of the boot ROMs of a MiSTer port, only one that the launched file needs is
// waited for.
func TestALaunchWaitsForARequiredBootROMOnASlowShare(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	writeSized(t, filepath.Join(dir, "disksys.rom"), 8<<10)
	nes := misterShellPort("p", "mister.nes", true).Descriptor
	s := &Service{}
	found := map[protocol.System][]string{"fds": {dir}}
	slowShare(s, "fds", found)
	if files := s.awaitMisterBootFiles(ctx, nes, "nes"); len(files) != 0 {
		t.Fatalf("a cartridge waited for the disk system's BIOS: %v", files)
	}
	if files := s.awaitMisterBootFiles(ctx, nes, "fds"); files["nes_fds_bios"] != filepath.Join(dir, "disksys.rom") {
		t.Fatalf("boot ROMs = %v", files)
	}
}

// A Dreamcast BIOS may lie in a ZIP, and one that starts Japanese discs only
// comes after any other.
func TestDreamcastBIOSInAZIP(t *testing.T) {
	games := t.TempDir()
	s := &Service{roots: []catalog.Root{{ID: "dc", System: protocol.DreamcastPlatform, Path: games}}}
	folder := filepath.Join(games, catalog.BIOSFolder)
	bios := func(version string) []byte {
		data := make([]byte, dreamcast.BIOSSize)
		copy(data[dreamcast.BIOSTitleOffset:], "SEGA SEGAKATANA  KABUTO Ver."+version)
		return data
	}
	writeSized(t, filepath.Join(folder, "a.bin"), dreamcast.BIOSSize)
	if err := os.WriteFile(filepath.Join(folder, "a.bin"), bios("1.004"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.dreamcastBIOSFile(); got != filepath.Join(folder, "a.bin") {
		t.Fatalf("the only BIOS = %q", got)
	}
	file, err := os.Create(filepath.Join(folder, "b.ZIP"))
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	member, err := archive.Create("US/boot.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(bios("1.01d")); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(archive.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	if got := s.dreamcastBIOSFile(); got != filepath.Join(folder, "b.ZIP") {
		t.Fatalf("BIOS = %q", got)
	}
	if got := s.dreamcastFlashFile(); got != "" {
		t.Fatalf("flash = %q", got)
	}
	if err := os.Remove(filepath.Join(folder, "a.bin")); err != nil {
		t.Fatal(err)
	}
	if !s.hasSystemBIOS(protocol.DreamcastPlatform) || !slices.Contains(biosFileSizes(protocol.DreamcastPlatform, folder), dreamcast.BIOSSize) {
		t.Fatal("a ZIP alone counts as no BIOS")
	}
}
