package fogcast

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A system whose games need a BIOS that isn't there is reported, so the menu
// doesn't call it ready; one file of several, or a setting, is told apart.
func TestCoresMissingBIOS(t *testing.T) {
	psx, neo := t.TempDir(), t.TempDir()
	s := &Service{roots: []catalog.Root{
		{ID: "psx", System: protocol.PsxPlatform, Path: psx},
		{ID: "neo", System: protocol.NeoGeoPlatform, Path: neo},
	}}
	check := func(step, core string, want bool) {
		t.Helper()
		if got := s.CoresMissingBIOS(); slices.Contains(got, core) != want {
			t.Fatalf("%s: missing = %v, want %s in it: %v", step, got, core, want)
		}
	}
	check("nothing there", protocol.MisterPsxCore, true)
	check("nothing there", "mister.neogeo", true)
	check("PC Engine also plays HuCards", "mister.pce", false)

	writeSized(t, filepath.Join(psx, catalog.BIOSFolder, "notes.bin"), 100)
	check("a file of another size", protocol.MisterPsxCore, true)
	writeSized(t, filepath.Join(psx, catalog.BIOSFolder, "bios.bin"), 512<<10)
	check("BIOS added", protocol.MisterPsxCore, false)

	writeSized(t, filepath.Join(neo, catalog.BIOSFolder, "sp-s2.sp1"), 128<<10)
	writeSized(t, filepath.Join(neo, catalog.BIOSFolder, "000-lo.lo"), 128<<10)
	check("one file short", "mister.neogeo", true)
	writeSized(t, filepath.Join(neo, catalog.BIOSFolder, "sfix.sfix"), 128<<10)
	check("whole set", "mister.neogeo", false)

	check("only disc games", protocol.MisterMegaCDCore, true)
	s.roots = append(s.roots, catalog.Root{ID: "32x", System: protocol.Sega32XPlatform, Path: t.TempDir()})
	check("the core also plays the 32X games", protocol.MisterMegaCDCore, false)

	check("no setting", protocol.MisterN64Core, true)
	s.n64Boot = "/firmware/n64"
	check("a setting", protocol.MisterN64Core, false)
}

// While a share has not been read yet its BIOS files are unknown, not missing.
func TestCoresMissingBIOSKnowsNothingBeforeAShareIsRead(t *testing.T) {
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: catalog.NetworkShareMountDir + "/unread/PSX"}}}
	s.shareBIOSFolders.reading = make(chan struct{})
	s.shareBIOSFolders.began = time.Now().Add(-sharedBIOSWait)
	if got := s.CoresMissingBIOS(); len(got) != 0 {
		t.Fatalf("missing = %v before the share was read", got)
	}
}
