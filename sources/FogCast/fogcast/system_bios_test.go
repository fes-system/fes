package fogcast

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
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

	// Nothing yet: not launchable, and the launch says what to put where.
	if s.PlatformLaunchable(protocol.NeoGeoPlatform) || s.neoGeoBIOSDir() != "" {
		t.Fatal("Neo Geo launchable with no BIOS folder")
	}
	var admission *protocol.APIError
	err := missingSystemBIOS(protocol.NeoGeoPlatform)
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
