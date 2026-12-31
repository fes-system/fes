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

// Names that collections, MiSTer and other launchers give the systems'
// folders.
func TestFolderNamesOfEverySystem(t *testing.T) {
	sorter := allSystemsSorter()
	for sys, names := range map[protocol.System][]string{
		protocol.SystemMegaDrive: {"Genesis", "genesis", "Sega Genesis", "MegaDrive", "Mega Drive", "Mega-Drive", "mega_drive", "Sega Mega Drive", "MD",
			"Sega Mega Drive - Genesis", "Sega - Mega Drive - Genesis", "Sega Genesis (Mega Drive)", "Genesis & Mega Drive", "Genesis ROMs", "Sega Genesis (USA)", "MD Games", "megadrivejapan"},
		protocol.SystemSNES: {"SNES", "Super NES", "Super Nintendo", "Nintendo - Super Nintendo Entertainment System", "Super Famicom", "SFC", "Nintendo Super Famicom",
			"SNES - Super Famicom", "Super Nintendo (SNES)", "SNES (Europe)"},
		protocol.SystemNES:             {"NES", "Nintendo Entertainment System", "Nintendo - Nintendo Entertainment System", "Famicom", "Nintendo - Famicom", "Family Computer", "NES (Famicom)", "NES-Famicom"},
		protocol.SystemGameBoy:         {"GB", "Game Boy", "GAMEBOY", "Nintendo - Game Boy", "Nintendo Game Boy", "Game Boy (GB)", "SGB"},
		protocol.SystemGameBoyColor:    {"GBC", "Game Boy Color", "gameboycolor", "Nintendo - Game Boy Color", "Game Boy Color (GBC)", "Game Boy Colour"},
		protocol.SystemGBA:             {"GBA", "Game Boy Advance", "Nintendo - Game Boy Advance", "GBA Roms"},
		protocol.N64Platform:           {"N64", "Nintendo 64", "Nintendo - Nintendo 64", "Nintendo 64 (N64)"},
		protocol.NDSPlatform:           {"NDS", "Nintendo DS", "Nintendo - Nintendo DS"},
		protocol.SystemSMS:             {"SMS", "Master System", "mastersystem", "Sega Master System", "Sega - Master System - Mark III", "Sega Mark III"},
		protocol.SystemGameGear:        {"GG", "Game Gear", "gamegear", "Sega - Game Gear", "Sega Game Gear"},
		protocol.MegaCDPlatform:        {"Sega CD", "segacd", "Mega CD", "MegaCD", "Sega - Mega-CD - Sega CD", "Sega Mega-CD", "Sega CD (Mega CD)"},
		protocol.Sega32XPlatform:       {"32X", "Sega 32X", "sega32x", "S32X", "Sega - 32X", "Mega Drive 32X", "Genesis 32X"},
		protocol.SystemPCE:             {"PC Engine", "pcengine", "PCE", "TurboGrafx-16", "TurboGrafx 16", "TGFX16", "TG16", "NEC - PC Engine - TurboGrafx 16", "NEC PC Engine", "PC Engine (TurboGrafx-16)", "TurboGrafx-16 & PC Engine"},
		protocol.PceCDPlatform:         {"PC Engine CD", "pcenginecd", "TGFX16-CD", "TurboGrafx-CD", "NEC - PC Engine CD - TurboGrafx-CD", "TurboGrafx-16 CD", "tg-cd", "PC Engine CD-ROM"},
		protocol.NeoGeoPlatform:        {"NEOGEO", "Neo Geo", "Neo-Geo", "SNK - Neo Geo", "Neo Geo AES", "Neo Geo MVS", "Neo Geo (MVS & AES)"},
		protocol.DreamcastPlatform:     {"Dreamcast", "Sega Dreamcast", "Sega - Dreamcast"},
		protocol.SystemAtari2600:       {"Atari2600", "Atari 2600", "Atari - 2600", "Atari VCS", "Atari 2600 (VCS)"},
		protocol.SystemAtari7800:       {"Atari7800", "Atari 7800", "Atari - 7800"},
		protocol.SystemColecoVision:    {"Coleco", "ColecoVision", "Coleco - ColecoVision"},
		protocol.SystemSG1000:          {"SG1000", "SG-1000", "Sega SG-1000", "Sega - SG-1000"},
		protocol.SystemAtariLynx:       {"AtariLynx", "Lynx", "Atari - Lynx", "Atari Lynx"},
		protocol.SystemWonderSwan:      {"WonderSwan", "Bandai - WonderSwan", "wswan"},
		protocol.SystemWonderSwanColor: {"WonderSwanColor", "WonderSwan Color", "Bandai - WonderSwan Color", "wswanc"},
		protocol.SystemIntellivision:   {"Intellivision", "Mattel - Intellivision", "Mattel Intellivision", "intv"},
		"ngp":                          {"NGP", "NGPC", "Neo Geo Pocket", "SNK - Neo Geo Pocket", "SNK - Neo Geo Pocket Color", "Neo Geo Pocket & Neo Geo Pocket Color"},
		"psp":                          {"PSP", "PlayStation Portable", "Sony - PlayStation Portable"},
		"saturn":                       {"Saturn", "Sega Saturn", "Sega - Saturn", "Saturn (Japan)"},
		protocol.PsxPlatform:           {"PSX", "PS1", "PlayStation", "Sony PlayStation", "Sony - PlayStation", "PlayStation 1", "PSOne", "Sony PlayStation (PSX)"},
		"arcade":                       {"Arcade", "_Arcade", "MAME", "FBNeo", "Arcade (MAME)", "CPS1", "CPS-2"},
		"zx81":                         {"ZX81", "Sinclair ZX81", "Sinclair - ZX 81", "ZX80", "TS1000"},
		"spectrum":                     {"Spectrum", "ZX Spectrum", "zxspectrum", "Sinclair - ZX Spectrum", "Sinclair ZX Spectrum 48K"},
		"atari-st":                     {"AtariST", "Atari ST", "Atari - ST"},
		"c64":                          {"C64", "Commodore 64", "Commodore - 64", "Commodore C64", "Commodore 64 (C64)"},
		"amiga":                        {"Amiga", "Commodore Amiga", "Commodore - Amiga", "Minimig", "Amiga 500", "amiga1200"},
		"amiga-cd32":                   {"Amiga CD32", "CD32", "Commodore Amiga CD32", "amigacd32"},
		"pcxt":                         {"PCXT", "DOS", "MS-DOS", "PC DOS", "AO486", "DOS Games"},
	} {
		for _, name := range names {
			if got, _ := sorter.system(name); got != sys {
				t.Errorf("%q is for %q, want %q", name, got, sys)
			}
		}
	}
	for _, name := range []string{"", "Games", "ROMs", "USA", "Japan (Europe)", "Sega", "Nintendo", "Atari", "Atari 5200", "Atari Jaguar", "Nintendo 3DS", "Nintendo DSi",
		"Virtual Boy", "PlayStation 2", "PS3", "Sony PlayStation 3", "PC-FX", "PC Windows", "Vectrex", "Wii", "GameCube", "Action Games", "Genesis Manuals", "Mega Man", "Sega CD BIOS"} {
		if got, ok := sorter.system(name); ok {
			t.Errorf("%q is for %q, want none", name, got)
		}
	}
}
