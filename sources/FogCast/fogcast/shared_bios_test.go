package fogcast

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func writeBytes(t *testing.T, path string, size int, at map[int]string) {
	t.Helper()
	data := make([]byte, size)
	for offset, text := range at {
		copy(data[offset:], text)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writePSXBIOS(t *testing.T, path, version string) {
	writeBytes(t, path, 512<<10, map[int]string{0x108: "Sony Computer Entertainment Inc.", 0x7ff32: "System ROM Version " + version})
}

// A collection laid out as Games/<system> beside BIOS/<system> needs no
// setting: the games folders lead to the BIOS folder.
func TestABIOSFolderBesideTheGamesFolderServesEverySystem(t *testing.T) {
	drive := t.TempDir()
	games, bios := filepath.Join(drive, "Games"), filepath.Join(drive, "BIOS")
	writeSized(t, filepath.Join(bios, "Neo Geo", "sp-s2.sp1"), 128<<10)
	writeSized(t, filepath.Join(bios, "Neo Geo", "000-lo.lo"), 128<<10)
	writeSized(t, filepath.Join(bios, "Neo Geo", "sfix.sfix"), 128<<10)
	writeSized(t, filepath.Join(bios, "C64", "C64 Forever", "kernal.rom"), 20480)
	writePSXBIOS(t, filepath.Join(bios, "PSX", "scph5500.bin"), "3.0 09/09/96 J")
	writePSXBIOS(t, filepath.Join(bios, "PSX", "scph5501.bin"), "3.0 11/18/96 A")
	writeSized(t, filepath.Join(bios, "PSX", "notes.txt"), 10)
	writeSized(t, filepath.Join(bios, "MAME devices", "qsound.zip"), 100)
	elsewhere := t.TempDir() // the Neo Geo games on the card
	s := &Service{roots: []catalog.Root{
		{ID: "psx", System: protocol.PsxPlatform, Path: filepath.Join(games, "Sony PlayStation")},
		{ID: "neo", System: protocol.NeoGeoPlatform, Path: elsewhere},
	}}
	if got := s.neoGeoBIOSDir(); got != filepath.Join(bios, "Neo Geo") {
		t.Fatalf("neoGeoBIOSDir = %q", got)
	}
	if got := s.psxBIOSFile(); got != filepath.Join(bios, "PSX", "scph5501.bin") {
		t.Fatalf("psxBIOSFile = %q, want the American one", got)
	}
	if got := s.arcadeBIOSFolders(); !slices.Equal(got, []string{filepath.Join(bios, "MAME devices"), bios}) {
		t.Fatalf("arcadeBIOSFolders = %q", got)
	}
	sizes := s.SystemBIOSFileSizes()
	if !slices.Equal(sizes["c64"], []int64{20480}) || !slices.Equal(sizes[protocol.PsxPlatform], []int64{10, 512 << 10}) {
		t.Fatalf("sizes = %v", sizes)
	}

	// The player's own upload, which FES doesn't recognise, comes first.
	own := filepath.Join(games, "Sony PlayStation", catalog.BIOSFolder, "patched.bin")
	writeSized(t, own, 512<<10)
	if got := s.psxBIOSFile(); got != own {
		t.Fatalf("psxBIOSFile = %q, want %q", got, own)
	}
}

func TestLooseFilesInTheSharedBIOSFolderCountWhenFESKnowsThem(t *testing.T) {
	drive := t.TempDir()
	bios := filepath.Join(drive, "bios")
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: filepath.Join(drive, "psx")}}}
	writeSized(t, filepath.Join(bios, "amiga.rom"), 512<<10)
	if got := s.psxBIOSFile(); got != "" {
		t.Fatalf("an Amiga Kickstart was taken for a PlayStation BIOS: %q", got)
	}
	writePSXBIOS(t, filepath.Join(bios, "scph1001.bin"), "2.2 12/04/95 A")
	if got := s.psxBIOSFile(); got != filepath.Join(bios, "scph1001.bin") {
		t.Fatalf("psxBIOSFile = %q", got)
	}
}

func TestDiscsGetTheBIOSOfTheirRegion(t *testing.T) {
	drive := t.TempDir()
	games, bios := filepath.Join(drive, "Games", "PSX"), filepath.Join(drive, "BIOS")
	files := map[string]string{"usa": "scph7001.bin", "europe": "scph7502.bin", "japan": "scph7000.bin"}
	writePSXBIOS(t, filepath.Join(bios, "PSX", files["usa"]), "4.1 12/16/97 A")
	writePSXBIOS(t, filepath.Join(bios, "PSX", files["europe"]), "4.1 12/16/97 E")
	writePSXBIOS(t, filepath.Join(bios, "PSX", files["japan"]), "4.0 08/18/97 J")
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: games}}}
	pregap := func(name, licence string) string {
		writeBytes(t, filepath.Join(games, name+".bin"), 170*2352, map[int]string{(150+4)*2352 + 24: licence})
		cue := `FILE "` + name + `.bin" BINARY` + "\n  TRACK 01 MODE2/2352\n    INDEX 00 00:00:00\n    INDEX 01 00:02:00\n"
		if err := os.WriteFile(filepath.Join(games, name+".cue"), []byte(cue), 0o644); err != nil {
			t.Fatal(err)
		}
		return name + ".cue"
	}
	disc := func(name, licence string) string {
		writeBytes(t, filepath.Join(games, name+".bin"), 20*2352, map[int]string{4*2352 + 24: licence})
		cue := `FILE "` + name + `.bin" BINARY` + "\n  TRACK 01 MODE2/2352\n    INDEX 01 00:00:00\n"
		if err := os.WriteFile(filepath.Join(games, name+".cue"), []byte(cue), 0o644); err != nil {
			t.Fatal(err)
		}
		return name + ".cue"
	}
	for _, c := range []struct{ name, licence, want string }{
		{"a", "Sony Computer Entertainment Amer  ica ", "usa"},
		{"b", "Sony Computer Entertainment Euro pe", "europe"},
		{"c", "Sony Computer Entertainment Inc.", "japan"},
		{"Game (Europe)", "", "europe"},
		{"Game (Japan)", "", "japan"},
		{"unknown", "", "usa"},
	} {
		got := s.discBIOSFile(protocol.PsxPlatform, "", games, disc(c.name, c.licence))
		if want := filepath.Join(bios, "PSX", files[c.want]); got != want {
			t.Errorf("%s: BIOS = %q, want %q", c.name, got, want)
		}
	}
	if got := s.discBIOSFile(protocol.PsxPlatform, "", games, pregap("pregap", "Sony Computer Entertainment Euro pe")); got != filepath.Join(bios, "PSX", files["europe"]) {
		t.Errorf("disc with a pregap: BIOS = %q", got)
	}
	if got := s.discBIOSFile(protocol.PsxPlatform, "/set.bin", games, "a.cue"); got != "/set.bin" {
		t.Errorf("configured BIOS = %q", got)
	}
}

func TestMegaCDDiscsGetTheBIOSOfTheirRegion(t *testing.T) {
	drive := t.TempDir()
	games, bios := filepath.Join(drive, "Games", "Sega CD"), filepath.Join(drive, "BIOS", "Genesis")
	for name, letter := range map[string]string{"BIOS_CD_E.BIN": "E", "BIOS_CD_J.BIN": "J", "BIOS_CD_U.BIN": "U"} {
		writeBytes(t, filepath.Join(bios, name), 128<<10, map[int]string{0x100: "SEGA MEGA DRIVE ", 0x120: "MEGA-CD BOOT ROM", 0x1f0: letter})
	}
	s := &Service{roots: []catalog.Root{{ID: "cd", System: protocol.MegaCDPlatform, Path: games}}}
	for code, want := range map[string]string{"\x7a": "BIOS_CD_U.BIN", "\x64": "BIOS_CD_E.BIN", "\xa1": "BIOS_CD_J.BIN"} {
		writeBytes(t, filepath.Join(games, "x.bin"), 20*2352, map[int]string{16: "SEGADISCSYSTEM", 16 + 0x20b: code})
		if err := os.WriteFile(filepath.Join(games, "x.cue"), []byte("FILE \"x.bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := s.discBIOSFile(protocol.MegaCDPlatform, "", games, "x.cue"); got != filepath.Join(bios, want) {
			t.Errorf("security code %x: BIOS = %q, want %s", code, got, want)
		}
	}
}

func TestPCEngineCDTakesTheNewestSystemCard(t *testing.T) {
	files := []string{}
	dir := t.TempDir()
	for _, name := range []string{"syscard1.pce", "syscard2.pce", "syscard3.pce"} {
		path := filepath.Join(dir, name)
		writeBytes(t, path, 256<<10, map[int]string{0: name})
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		// The real cards can't be in the repository.
		version := int(name[len("syscard")] - '0')
		biosImages.Store(biosImageKey{protocol.PceCDPlatform, path}, biosImageRead{info.Size(), info.ModTime(), biosImage{known: true, version: version}})
		files = append(files, path)
	}
	if got := chooseSystemBIOS(protocol.PceCDPlatform, files, ""); got != files[2] {
		t.Fatalf("System Card = %q", got)
	}
	if got := chooseSystemBIOS(protocol.PceCDPlatform, files[:2], ""); got != files[1] {
		t.Fatalf("System Card without version 3 = %q", got)
	}
}

// While a share doesn't answer, callers wait together, once.
func TestAStuckShareHoldsUpALaunchOnce(t *testing.T) {
	s := &Service{}
	far := biosPlaces{tops: []string{t.TempDir()}}
	s.shareBIOSFolders.reading = make(chan struct{})
	s.shareBIOSFolders.began = time.Now().Add(-sharedBIOSWait)
	start := time.Now()
	if got := s.shareBIOS(far, true); len(got.folders) != 0 || time.Since(start) > time.Second {
		t.Fatalf("got %v after %v", got, time.Since(start))
	}
}

func TestShareBIOSFoldersAreReadAgainWhenOld(t *testing.T) {
	s := &Service{}
	top := t.TempDir()
	far := biosPlaces{tops: []string{top}}
	if got := s.shareBIOS(far, true); len(got.shared) != 0 {
		t.Fatalf("got %v", got)
	}
	writeSized(t, filepath.Join(top, "BIOS", "GBA", "gba.bin"), 16<<10)
	if got := s.shareBIOS(far, true); len(got.shared) != 0 {
		t.Fatal("a listing seconds old was read again")
	}
	s.shareBIOSFolders.at = time.Now().Add(-2 * sharedBIOSMaxAge)
	if got := s.shareBIOS(far, true); !slices.Equal(got.sizes["gba"], []int64{16 << 10}) {
		t.Fatalf("got %v", got)
	}
}

// Choosing a BIOS on a share reads nothing there but the background's listing.
func TestABIOSOnAShareIsChosenFromItsListing(t *testing.T) {
	dir := catalog.NetworkShareMountDir + "/listing-test/BIOS/Neo Geo"
	shareBIOSListings.Store(dir, []biosFile{{path: dir + "/SP-S2.SP1", size: 128 << 10}, {path: dir + "/notes.txt", size: 5}})
	t.Cleanup(func() { shareBIOSListings.Delete(dir) })
	spec, _ := protocol.SystemBIOSFor(protocol.NeoGeoPlatform)
	if got := FindSystemBIOSPart(dir, spec.Parts[0]); got != dir+"/SP-S2.SP1" {
		t.Fatalf("BIOS part = %q", got)
	}
	if got := sizedBIOSFiles(dir, []int64{5}); !slices.Equal(got, []string{dir + "/notes.txt"}) {
		t.Fatalf("sized files = %q", got)
	}
}

// A share whose server is off holds up the games that lack firmware together,
// until sharedBIOSLaunchWait after its read began.
func TestAGameWaitsForAShareThatDoesNotAnswerOnlyOnce(t *testing.T) {
	s := &Service{}
	s.shareBIOSFolders.reading = make(chan struct{})
	s.shareBIOSFolders.began = time.Now().Add(-sharedBIOSLaunchWait)
	start := time.Now()
	if s.awaitShareBIOS(context.Background()) || time.Since(start) > time.Second {
		t.Fatalf("waited %v", time.Since(start))
	}
}

// The other systems' BIOS counts before the Amiga's files have been read,
// which on a busy share takes minutes.
func TestOtherSystemsDoNotWaitForTheAmigasFiles(t *testing.T) {
	top := t.TempDir()
	writeSized(t, filepath.Join(top, "BIOS", "N64", "boot.rom"), 2<<10)
	writeSized(t, filepath.Join(top, "BIOS", "Amiga", "kick.rom"), 512<<10)
	var first biosIndex
	all := biosPlaces{tops: []string{top}}.readInParts(true, func(some biosIndex) { first = some })
	if !first.partial || !slices.Equal(first.sizes[protocol.N64Platform], []int64{2 << 10}) || !(biosLookup{first}).has(protocol.N64Platform) {
		t.Fatalf("first part = %+v", first)
	}
	if len(first.folders[amigaSystem]) != 0 || len(first.sizes[amigaSystem]) != 0 {
		t.Fatalf("the Amiga is in the first part: %+v", first)
	}
	if all.partial || len(all.folders[amigaSystem]) != 1 || len(all.sizes[amigaSystem]) == 0 || len(all.sizes[protocol.N64Platform]) != 1 {
		t.Fatalf("whole read = %+v", all)
	}

	// A caller that gives up waiting gets that part, for its own places only.
	s := &Service{}
	far := biosPlaces{tops: []string{top}}
	c := &s.shareBIOSFolders
	c.reading, c.began = make(chan struct{}), time.Now().Add(-sharedBIOSWait)
	c.first, c.firstKey = first, far.key()
	if got := s.shareBIOS(far, true); len(got.sizes[protocol.N64Platform]) != 1 {
		t.Fatalf("got %+v", got)
	}
	if got := s.shareBIOS(biosPlaces{tops: []string{t.TempDir()}}, true); got.folders != nil {
		t.Fatalf("other places got %+v", got)
	}
}
