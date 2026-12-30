package systems

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

var matchSorter = NewFileSorter(
	[]protocol.System{protocol.SystemMegaDrive, protocol.SystemSNES, protocol.SystemNES, protocol.SystemAtari2600},
	map[protocol.System][]string{
		protocol.SystemMegaDrive: {".md", ".gen", ".bin"},
		protocol.SystemSNES:      {".sfc", ".smc", ".bin"},
		protocol.SystemNES:       {".nes"},
		protocol.SystemAtari2600: {".a26", ".bin"},
	})

func allSystemsSorter() FileSorter {
	exts := map[protocol.System][]string{}
	order := SuggestionSystems()
	for _, sys := range order {
		row, _ := Lookup(sys)
		exts[sys] = row.Extensions
	}
	exts["amiga"] = []string{".adf", ".ipf", ".hdf"}
	exts["c64"] = []string{".d64", ".tap", ".prg"}
	return NewFileSorter(order, exts)
}

func filesTree(t *testing.T, rels ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, rel := range rels {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func matchTree(t *testing.T, sorter FileSorter, rels ...string) FolderMatches {
	t.Helper()
	root := filesTree(t, rels...)
	index := (&Indexer{Sorter: sorter}).Index(t.Context(), root)
	if !index.Complete {
		t.Fatalf("index of %v is not complete", rels)
	}
	return sorter.MatchFolders(root, index)
}

// matched lists a result as "path=system files", with ~ for a loose one.
func matched(matches FolderMatches) []string {
	out := []string{}
	for _, m := range matches.Systems {
		loose := ""
		if m.Loose {
			loose = "~"
		}
		out = append(out, fmt.Sprintf("%s=%s%s %d", m.Path, loose, m.System, m.Files))
	}
	return out
}

func left(matches FolderMatches) []string {
	out := []string{}
	for _, l := range matches.Left {
		out = append(out, fmt.Sprintf("%s:%s %d %v", l.Path, l.System, l.Files, l.Types))
	}
	return out
}

func TestMatchFolders(t *testing.T) {
	for _, c := range []struct {
		name          string
		sorter        FileSorter
		files         []string
		want, wantOut []string
	}{
		{"by folder name, zips and all", matchSorter,
			[]string{"Genesis/sonic.md", "Genesis/a/b/c/d/e/f/streets.bin", "Genesis/zipped.zip", "NES/one.zip", "BIOS/tos.nes", ".hidden/x.nes", "Manuals/m.nes"},
			[]string{"Genesis=megadrive 3", "NES=nes 1"}, nil},
		{"at any depth", matchSorter, []string{"Old drive/roms/Nintendo/NES/mario.nes"}, []string{"Old drive/roms/Nintendo/NES=nes 1"}, nil},
		{"by a type one system reads", matchSorter,
			[]string{"misc/USA/zelda.nes", "misc/Europe/mario.nes", "misc/readme.txt"}, []string{"misc=~nes 2"}, nil},
		{"no higher than the games", matchSorter, []string{"a/b/zelda.nes", "Genesis/sonic.md"}, []string{"Genesis=megadrive 1", "a/b=~nes 1"}, nil},
		{"loose games beside their system's folder", matchSorter, []string{"NES/mario.nes", "zelda.nes"}, []string{"=~nes 1", "NES=nes 1"}, nil},
		{"two systems' games in one folder", matchSorter, []string{"misc/a.nes", "misc/b.nes", "misc/0.nes", "misc/c.sfc", "misc/more/d.sfc"},
			[]string{"misc=~nes 3", "misc/more=~snes 1"}, []string{"misc: 1 [.sfc]"}},
		{"not where the scan would take another's", matchSorter, []string{"misc/a.nes", "misc/b.zip", "misc/x/c.nes", "game.a26", "unknown.bin"},
			[]string{"misc/x=~nes 1"}, []string{": 2 [.a26 .bin]", "misc: 2 [.nes .zip]"}},
		{"what is left, by folder", matchSorter,
			[]string{"Amiga/a.zip", "Amiga/b.ZIP", "Amiga/set/e.adf", "Amiga/readme.txt", "Amiga/cover.jpg", "NES/mario.nes", "NES/map.xyz"},
			[]string{"NES=nes 1"}, []string{"Amiga: 3 [.zip .adf]"}},
		{"a system's folder without a file it reads", matchSorter, []string{"SNES/a.7z", "SNES/more/b.7z"}, []string{}, []string{"SNES:snes 2 [.7z]"}},
		{"a system in another's folder", allSystemsSorter(),
			[]string{"Genesis/a.md", "Genesis/Sega 32X/b.32x", "Arcade/pacman.zip", "Arcade/Neo Geo/mslug.zip", "Game Boy/a.gb", "Game Boy/Color/GBC/b.gbc"},
			[]string{"Arcade=arcade 1", "Arcade/Neo Geo=neogeo 1", "Game Boy=gb 1", "Game Boy/Color/GBC=gbc 1", "Genesis=megadrive 1", "Genesis/Sega 32X=32x 1"}, nil},
		{"titles that equal a system's name", allSystemsSorter(),
			[]string{"C64/Games/S/Saturn/saturn.d64", "Amiga/GB/a.zip", "Amiga/Publishers/Spectrum/b.zip", "Amiga/Switch/c.adf"},
			[]string{"Amiga=amiga 3", "C64=c64 1"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := matchTree(t, c.sorter, c.files...)
			if !slices.Equal(matched(got), c.want) {
				t.Errorf("matched %v, want %v", matched(got), c.want)
			}
			if !slices.Equal(left(got), c.wantOut) && len(left(got))+len(c.wantOut) > 0 {
				t.Errorf("left %q, want %q", left(got), c.wantOut)
			}
		})
	}
}

func TestMatchFoldersTakesAPlaceInsideASystemsFolder(t *testing.T) {
	root := filepath.Join(filesTree(t, "Genesis/Disks/sonic.md", "Genesis/Disks/zipped.zip"), "Genesis", "Disks")
	got := matchSorter.MatchFolders(root, (&Indexer{Sorter: matchSorter}).Index(t.Context(), root))
	if !slices.Equal(matched(got), []string{"=megadrive 2"}) {
		t.Fatalf("matched %v", matched(got))
	}
}

// A system without a core is named, and its folder is not listed.
func TestMatchFoldersNamesSystemsWithoutACore(t *testing.T) {
	root := filesTree(t, "Games/Sony - PlayStation 3/GAME/a.iso", "Games/Wii/a.iso", "Games/PSX/a.iso")
	sorter := allSystemsSorter()
	index := (&Indexer{Sorter: sorter}).Index(t.Context(), root)
	if index.Files() != 1 {
		t.Errorf("index = %+v", index)
	}
	got := sorter.MatchFolders(root, index)
	if want := []NoCoreFolder{{"Games/Sony - PlayStation 3", "PlayStation 3"}, {"Games/Wii", "Wii"}}; !slices.Equal(got.NoCore, want) || !slices.Equal(matched(got), []string{"Games/PSX=psx 1"}) {
		t.Fatalf("matches = %+v", got)
	}
}

// An index that is not finished matches by name alone.
func TestMatchFoldersOfAnUnfinishedIndex(t *testing.T) {
	index := FolderIndex{Folders: []IndexedFolder{{Path: "", Types: map[string]int{".nes": 2}}, {Path: "SNES", Types: map[string]int{".zip": 2}}}}
	if got := matched(matchSorter.MatchFolders("/x", index)); !slices.Equal(got, []string{"SNES=snes 2"}) {
		t.Fatalf("matched %v", got)
	}
	index.Complete = true
	if got := matched(matchSorter.MatchFolders("/x", index)); !slices.Equal(got, []string{"=~nes 2", "SNES=snes 2"}) {
		t.Fatalf("matched %v", got)
	}
}

// The folder names of a real collection drive, with two folders for one
// system and makers' names in some.
func TestMatchFoldersKnowsACollectionsFolderNames(t *testing.T) {
	want := map[string]protocol.System{
		"Amiga/a.adf": "amiga", "Arcade/MAME/pacman.zip": "arcade", "Atari2600/a.bin": protocol.SystemAtari2600,
		"Atari7800/a.a78": protocol.SystemAtari7800, "AtariLynx/a.lnx": protocol.SystemAtariLynx, "AtariST/a.zip": "atari-st",
		"C64/a.d64": "c64", "ColecoVision/a.col": protocol.SystemColecoVision, "Dreamcast/a.chd": protocol.DreamcastPlatform,
		"Game Boy/a.gb": protocol.SystemGameBoy, "Game Boy Color/a.gbc": protocol.SystemGameBoyColor,
		"Game Gear/a.gg": protocol.SystemGameGear, "GBA/a.gba": protocol.SystemGBA, "Genesis/a.gen": protocol.SystemMegaDrive,
		"Intellivision/a.int": protocol.SystemIntellivision, "Neo Geo/a.zip": protocol.NeoGeoPlatform,
		"Neo Geo Pocket/a.ngc": "ngp", "NES/a.nes": protocol.SystemNES, "Nintendo 64/a.z64": protocol.N64Platform,
		"Nintendo DS/a.nds": protocol.NDSPlatform, "PC DOS/a.zip": "pcxt", "PC Engine/a.pce": protocol.SystemPCE,
		"PC Engine CD/a.chd": protocol.PceCDPlatform, "PSX/a.chd": protocol.PsxPlatform, "Sony PlayStation/a.cue": protocol.PsxPlatform,
		"Sega 32X/a.32x": protocol.Sega32XPlatform, "Sega CD/a.chd": protocol.MegaCDPlatform, "Sega Saturn/a.cue": "saturn",
		"SMS/a.sms": protocol.SystemSMS, "SNES/a.smc": protocol.SystemSNES, "Spectrum/a.zip": "spectrum",
		"Timex/TS1000/a.zip": "zx81", "WonderSwan/a.ws": protocol.SystemWonderSwan,
		"WonderSwan Color/a.wsc": protocol.SystemWonderSwanColor, "ZX80/a.zip": "zx81", "ZX81/a.zip": "zx81",
		"Nintendo - Super Nintendo Entertainment System/a.sfc": protocol.SystemSNES, "Sega - Mega Drive - Genesis/a.md": protocol.SystemMegaDrive,
	}
	files := []string{"BIOS/Genesis/bios.bin", "Manuals/a.pdf", "Games/PC-FX/a.zip", "Games/PS3/a.iso", "Games/Wii/a.iso"}
	folders := map[string]protocol.System{}
	for file, sys := range want {
		files = append(files, "Games/"+file)
		dir := filepath.Dir(file)
		if dir == "Arcade/MAME" {
			dir = "Arcade"
		}
		folders["Games/"+dir] = sys
	}
	matches := matchTree(t, allSystemsSorter(), files...)
	got := map[string]protocol.System{}
	for _, m := range matches.Systems {
		if m.Loose || m.Files != 1 {
			t.Errorf("matched %+v", m)
		}
		got[m.Path] = m.System
	}
	if !maps.Equal(got, folders) {
		t.Fatalf("matched %v\nwant %v", got, folders)
	}
	if out := left(matches); !slices.Equal(out, []string{"Games/PC-FX: 1 [.zip]"}) {
		t.Errorf("left %q", out)
	}
}

func TestIndexIsNotCompleteWhenListingEnds(t *testing.T) {
	root := filesTree(t, "NES/mario.nes")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if index := (&Indexer{Sorter: matchSorter}).Index(ctx, root); index.Complete {
		t.Fatalf("stopped index = %+v", index)
	}
	if index := (&Indexer{Sorter: matchSorter}).Index(t.Context(), filepath.Join(root, "missing")); index.Complete || len(index.Folders) != 0 {
		t.Fatalf("missing folder's index = %+v", index)
	}
}

func swapIndexListing(t *testing.T, stall time.Duration, read func(string) ([]os.DirEntry, error)) {
	t.Helper()
	oldRead, oldStall := indexReadDir, indexStallLimit
	indexReadDir, indexStallLimit = read, stall
	t.Cleanup(func() { indexReadDir, indexStallLimit = oldRead, oldStall })
}

func TestIndexStopsWaitingForAStalledListing(t *testing.T) {
	root := filesTree(t, "NES/mario.nes", "SNES/mario.sfc")
	stall := make(chan struct{})
	defer close(stall)
	swapIndexListing(t, 200*time.Millisecond, func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "SNES" {
			<-stall // a share that stops answering
		}
		return os.ReadDir(dir)
	})
	start := time.Now()
	index := (&Indexer{Sorter: matchSorter}).Index(t.Context(), root)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("waited %v for a stalled listing", took)
	}
	if index.Complete || index.Files() != 1 {
		t.Fatalf("index = %+v", index)
	}
}

// A folder FES may not read is passed over; one that fails ends the index,
// so nothing is taken for gone.
func TestIndexTellsAClosedFolderFromAFailedOne(t *testing.T) {
	root := filesTree(t, "NES/mario.nes", "private/a.nes")
	for _, c := range []struct {
		err      error
		complete bool
	}{{fs.ErrPermission, true}, {errors.New("input/output error"), false}} {
		swapIndexListing(t, time.Second, func(dir string) ([]os.DirEntry, error) {
			if filepath.Base(dir) == "private" {
				return nil, c.err
			}
			return os.ReadDir(dir)
		})
		if index := (&Indexer{Sorter: matchSorter}).Index(t.Context(), root); index.Complete != c.complete {
			t.Errorf("%v: complete = %v", c.err, index.Complete)
		}
	}
}

// A big folder on a slow share has no time limit while listings keep
// coming, and the count of files seen goes up with each.
func TestIndexHasNoLimitWhileListingsCome(t *testing.T) {
	var files []string
	for i := range 40 {
		files = append(files, "NES/"+strconv.Itoa(i)+"/game.nes")
	}
	root := filesTree(t, files...)
	swapIndexListing(t, 400*time.Millisecond, func(dir string) ([]os.DirEntry, error) {
		time.Sleep(100 * time.Millisecond)
		return os.ReadDir(dir)
	})
	var counts []int
	index := (&Indexer{Sorter: matchSorter, OnFiles: func(files int) { counts = append(counts, files) }}).Index(t.Context(), root)
	if !index.Complete || index.Files() != 40 {
		t.Fatalf("index = %+v", index)
	}
	if !slices.IsSorted(counts) || counts[len(counts)-1] != 40 {
		t.Fatalf("counts = %v", counts)
	}
}

func TestFileSorterTellsWhatFESCanSort(t *testing.T) {
	for _, c := range []struct {
		dir, name string
		want      bool
	}{
		{"/s/Amiga", "a.adf", false}, {"/s/Amiga", "a.zip", false}, {"/s/Amiga", "a.NES", true}, {"/s/Amiga", "a.bin", true},
		{"/s/NES", "a.zip", true}, {"/s/nes/A-F", "a.ZIP", true}, {"/s/NES", "a.7z", false}, {"/s/NES", "a.txt", false},
	} {
		if got := matchSorter.Usable(matchSorter.Named(c.dir))(c.name); got != c.want {
			t.Errorf("%s in %s: usable = %v", c.name, c.dir, got)
		}
	}
}

// A system named here as one without a core must not be one FES plays.
func TestNoCoreSystemIsNoSystemFESPlays(t *testing.T) {
	for label, names := range noCoreFolders {
		for _, name := range names {
			if sys, ok := allSystemsSorter().system(name); ok {
				t.Errorf("%s (%s) is %s's folder", name, label, sys)
			}
		}
	}
	for name, want := range map[string]string{"Sony - PlayStation 3": "PlayStation 3", "nintendo 3ds": "Nintendo 3DS", "Sony PlayStation": "", "NES": "", "Music": ""} {
		if got := NoCoreSystem(name); got != want {
			t.Errorf("NoCoreSystem(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSameFolder(t *testing.T) {
	for _, c := range []struct {
		name, alias string
		want        bool
	}{
		{"Neo Geo", "NeoGeo", true}, {"neo_geo", "NeoGeo", true}, {"Sony - PlayStation", "PlayStation", true},
		{"Neo Geo Pocket", "NeoGeo", false}, {"PC Engine CD", "PC Engine", false}, {"Sony PlayStation 2", "PlayStation", false},
		{"Amiga CD32", "Amiga", false}, {"Nintendo", "", false}, {"-", "", false},
	} {
		if got := sameFolder(c.name, c.alias); got != c.want {
			t.Errorf("sameFolder(%q, %q) = %v", c.name, c.alias, got)
		}
	}
}
