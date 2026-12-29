package fogcast

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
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
	if s.sega32xBootROMs() != bios || !s.PlatformLaunchable(protocol.Sega32XPlatform) {
		t.Fatal("32X not launchable with a BIOS folder")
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
