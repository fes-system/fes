package systems

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

var planOrder = []protocol.System{protocol.SystemMegaDrive, protocol.SystemSNES, protocol.SystemNES, protocol.SystemAtari2600}

var planExts = map[protocol.System][]string{
	protocol.SystemMegaDrive: {".md", ".gen", ".bin"},
	protocol.SystemSNES:      {".sfc", ".smc", ".bin"},
	protocol.SystemNES:       {".nes"},
	protocol.SystemAtari2600: {".a26", ".bin"},
}

func planTree(t *testing.T, rels ...string) string {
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

func TestPlanFolderSortsByFolderNameThenFileType(t *testing.T) {
	root := planTree(t, "Genesis/sonic.md", "Genesis/streets.bin", "Genesis/zipped.zip",
		"misc/zelda.nes", "mario.nes", "unknown.bin", "BIOS/tos.nes", ".hidden/x.nes")
	plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if len(plan.Systems) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	// The zip in Genesis is a Mega Drive game: the scanner reads it so.
	md := plan.Systems[0]
	if md.System != protocol.SystemMegaDrive || md.Loose || md.GameCount != 3 || md.Path != filepath.Join(root, "Genesis") {
		t.Fatalf("mega drive = %+v", md)
	}
	// unknown.bin names no one system, and the loose NES games can't be
	// added by adding the root: the scanner would read BIOS/tos.nes and
	// .hidden/x.nes as NES games too.
	if plan.Unplaced != 3 {
		t.Fatalf("unplaced = %d", plan.Unplaced)
	}
	if plan.Unknown != 0 || !slices.Equal(plan.LeftTypes, []string{".nes", ".bin"}) {
		t.Fatalf("unknown = %d, left types %v", plan.Unknown, plan.LeftTypes)
	}
	if got := PlanFolder(t.Context(), filepath.Join(root, "missing"), planOrder, planExts, 100, nil); len(got.Systems) != 0 || got.Unplaced != 0 {
		t.Fatalf("missing root planned %+v", got)
	}
}

func TestPlanFolderAddsTheRootOnlyWhenTheScannerWouldReadNothingElse(t *testing.T) {
	// Loose NES games beside an NES folder: the whole root is NES's.
	root := planTree(t, "NES/mario.nes", "zelda.nes", "Genesis/sonic.md")
	plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if len(plan.Systems) != 2 || plan.Unplaced != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if nes := plan.Systems[0]; nes.System != protocol.SystemNES || !nes.Loose || nes.Path != root || nes.GameCount != 2 {
		t.Fatalf("nes = %+v", nes)
	}

	// game.a26 at the top with Genesis/sonic.bin: adding the root for
	// the Atari 2600 would read sonic.bin as an Atari game.
	root = planTree(t, "game.a26", "Genesis/sonic.bin")
	plan = PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if len(plan.Systems) != 1 || plan.Systems[0].System != protocol.SystemMegaDrive || plan.Unplaced != 1 {
		t.Fatalf("atari beside genesis = %+v", plan)
	}

	// A zip anywhere outside the system's folder rules the root out too.
	root = planTree(t, "zelda.nes", "pack.zip")
	if plan = PlanFolder(t.Context(), root, planOrder, planExts, 100, nil); len(plan.Systems) != 0 || plan.Unplaced != 2 {
		t.Fatalf("loose beside a zip = %+v", plan)
	}

	// A folder of zipped games only is still that system's folder.
	root = planTree(t, "NES/one.zip", "NES/two.zip")
	plan = PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if len(plan.Systems) != 1 || plan.Systems[0].System != protocol.SystemNES || plan.Systems[0].GameCount != 2 || plan.Systems[0].Loose {
		t.Fatalf("zipped nes = %+v", plan)
	}
}

func TestPlanFolderCountsEveryFolderPastAHugeOne(t *testing.T) {
	rels := []string{"NES/mario.nes"}
	for i := 0; i < planWalkLimit+10; i++ {
		rels = append(rels, filepath.Join("Genesis", "g"+strconv.Itoa(i)+".md"))
	}
	plan := PlanFolder(t.Context(), planTree(t, rels...), planOrder, planExts, 100, nil)
	got := map[protocol.System]int{}
	for _, p := range plan.Systems {
		got[p.System] = p.GameCount
	}
	if got[protocol.SystemNES] != 1 || got[protocol.SystemMegaDrive] != 100 {
		t.Fatalf("plan = %+v", plan)
	}
}

func TestPlanFolderCountsANestedFolderPastAHugeOne(t *testing.T) {
	rels := []string{"games/NES/mario.nes"}
	for i := 0; i < planWalkLimit+10; i++ {
		rels = append(rels, filepath.Join("aaa", "f"+strconv.Itoa(i)+".txt"))
	}
	plan := PlanFolder(t.Context(), planTree(t, rels...), planOrder, planExts, 100, nil)
	if len(plan.Systems) != 1 || plan.Systems[0].System != protocol.SystemNES || plan.Systems[0].GameCount != 1 {
		t.Fatalf("plan = %+v", plan)
	}
}

// A folder picked from inside a collection, named for its system, is that
// system's folder, zips and all.
func TestPlanFolderTakesAFolderNamedForASystem(t *testing.T) {
	root := filepath.Join(planTree(t, "Genesis/sonic.md", "Genesis/zipped.zip", "Genesis/more/streets.bin"), "Genesis")
	plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if len(plan.Systems) != 1 || plan.Unplaced != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if md := plan.Systems[0]; md.System != protocol.SystemMegaDrive || md.Path != root || md.Loose || md.GameCount != 3 {
		t.Fatalf("mega drive = %+v", md)
	}
}

// A plan that runs out of time covers what it listed and never adds a whole
// root, whose other files it did not see.
func TestPlanFolderStopsListingWhenTimeRunsOut(t *testing.T) {
	root := planTree(t, "mario.nes", "zelda.nes")
	if plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil); len(plan.Systems) != 1 || !plan.Systems[0].Loose {
		t.Fatalf("plan = %+v", plan)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if plan := PlanFolder(ctx, root, planOrder, planExts, 100, nil); len(plan.Systems) != 0 {
		t.Fatalf("plan after time ran out = %+v", plan)
	}
}

func TestPlanFolderSaysWhenItRanOutOfTime(t *testing.T) {
	root := planTree(t, "NES/mario.nes")
	if plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil); plan.TimedOut {
		t.Fatalf("plan = %+v", plan)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if plan := PlanFolder(ctx, root, planOrder, planExts, 100, nil); !plan.TimedOut {
		t.Fatalf("plan after time ran out = %+v", plan)
	}
}

func TestPlanFolderStopsWaitingForAStalledListing(t *testing.T) {
	root := planTree(t, "NES/mario.nes", "SNES/mario.sfc")
	stall := make(chan struct{})
	defer close(stall)
	planReadDir = func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "SNES" {
			<-stall // a share that stops answering
		}
		return os.ReadDir(dir)
	}
	defer func() { planReadDir = os.ReadDir }()
	limit := planStallLimit
	planStallLimit = 200 * time.Millisecond
	defer func() { planStallLimit = limit }()
	start := time.Now()
	plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("plan waited %v for a stalled listing", took)
	}
	if !plan.TimedOut {
		t.Fatalf("plan = %+v, want TimedOut", plan)
	}
}

// A big folder on a slow share has no time limit while listings keep
// coming, and the count of files seen goes up with each.
func TestPlanFolderHasNoLimitWhileListingsCome(t *testing.T) {
	root := planTree(t, "NES/a/1.nes", "NES/b/2.nes", "NES/c/3.nes", "NES/d/4.nes")
	limit := planStallLimit
	planStallLimit = 500 * time.Millisecond
	planReadDir = func(dir string) ([]os.DirEntry, error) {
		time.Sleep(120 * time.Millisecond)
		return os.ReadDir(dir)
	}
	defer func() { planReadDir, planStallLimit = os.ReadDir, limit }()
	var counts []int
	plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, func(files int) { counts = append(counts, files) })
	if plan.TimedOut || len(plan.Systems) != 1 || plan.Systems[0].GameCount != 4 {
		t.Fatalf("plan = %+v", plan)
	}
	if !slices.IsSorted(counts) || counts[len(counts)-1] != 4 {
		t.Fatalf("counts = %v", counts)
	}
}

// A folder of games for a system FES doesn't know says what it held: the
// zips it can't place, the types nothing reads, and not the papers.
func TestPlanFolderSaysWhatItCouldNotUse(t *testing.T) {
	root := planTree(t, "Amiga/a.zip", "Amiga/b.ZIP", "Amiga/c.zip", "Amiga/d.adf", "Amiga/set/e.adf", "Amiga/f.adz",
		"Amiga/readme.txt", "Amiga/cover.jpg", "Amiga/.hidden.adf", "Amiga/BIOS/kick.rom", "NES/mario.nes", "NES/map.xyz")
	plan := PlanFolder(t.Context(), filepath.Join(root, "Amiga"), planOrder, planExts, 100, nil)
	if len(plan.Systems) != 0 || plan.Unplaced != 3 || plan.Unknown != 3 || !slices.Equal(plan.LeftTypes, []string{".zip", ".adf", ".adz"}) {
		t.Fatalf("Amiga plan = %+v", plan)
	}
	// The counts are of all the files, past the limit on a system's count.
	plan = PlanFolder(t.Context(), root, planOrder, planExts, 1, nil)
	if len(plan.Systems) != 1 || plan.Unplaced != 3 || plan.Unknown != 3 {
		t.Fatalf("root plan = %+v", plan)
	}
}

func TestFileSorterTellsWhatFESCanSort(t *testing.T) {
	sorter := NewFileSorter(planOrder, planExts)
	for _, c := range []struct {
		dir, name string
		want      bool
	}{
		{"/s/Amiga", "a.adf", false}, {"/s/Amiga", "a.zip", false}, {"/s/Amiga", "a.NES", true}, {"/s/Amiga", "a.bin", true},
		{"/s/NES", "a.zip", true}, {"/s/nes/A-F", "a.ZIP", true}, {"/s/NES", "a.7z", false}, {"/s/NES", "a.txt", false},
	} {
		if got := sorter.Usable(sorter.Named(c.dir))(c.name); got != c.want {
			t.Errorf("%s in %s: usable = %v", c.name, c.dir, got)
		}
	}
}

// A system named here as one without a core must not be one FES plays.
func TestNoCoreSystemIsNoSystemFESPlays(t *testing.T) {
	for label, names := range noCoreFolders {
		for _, name := range names {
			if sys, ok := folderNameSystem(name, SuggestionSystems()); ok {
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

// The folder names of a real collection drive: Games beside BIOS and much
// else, with two folders for one system and makers' names in some.
func TestPlanFolderKnowsACollectionsFolderNames(t *testing.T) {
	want := map[string]protocol.System{
		"Amiga/a.adf": "amiga", "Arcade/MAME/pacman.zip": "arcade", "Atari2600/a.bin": protocol.SystemAtari2600,
		"Atari7800/a.a78": protocol.SystemAtari7800, "AtariLynx/a.lnx": protocol.SystemAtariLynx, "AtariST/a.zip": "atari-st",
		"C64/a.d64": "c64", "ColecoVision/a.col": protocol.SystemColecoVision, "Dreamcast/a.chd": protocol.DreamcastPlatform,
		"Game Boy/a.gb": protocol.SystemGameBoy, "Game Boy Color/a.gbc": protocol.SystemGameBoyColor,
		"Game Gear/a.gg": protocol.SystemGameGear, "GBA/a.gba": protocol.SystemGBA, "Genesis/a.gen": protocol.SystemMegaDrive,
		"Intellivision/a.int": protocol.SystemIntellivision, "Neo Geo/a.zip": protocol.NeoGeoPlatform,
		"Neo Geo Pocket/a.ngc": "ngp", "NES/a.nes": protocol.SystemNES, "Nintendo 64/a.z64": protocol.N64Platform,
		"Nintendo DS/a.nds": protocol.NDSPlatform, "PC DOS/a.img": "pcxt", "PC Engine/a.pce": protocol.SystemPCE,
		"PC Engine CD/a.chd": protocol.PceCDPlatform, "PSX/a.chd": protocol.PsxPlatform, "Sony PlayStation/a.cue": protocol.PsxPlatform,
		"Sega 32X/a.32x": protocol.Sega32XPlatform, "Sega CD/a.chd": protocol.MegaCDPlatform, "Sega Saturn/a.cue": "saturn",
		"SMS/a.sms": protocol.SystemSMS, "SNES/a.smc": protocol.SystemSNES, "Spectrum/a.tap": "spectrum",
		"Timex/TS1000/a.p": "zx81", "WonderSwan/a.ws": protocol.SystemWonderSwan,
		"WonderSwan Color/a.wsc": protocol.SystemWonderSwanColor, "ZX80/a.o": "zx81", "ZX81/a.p": "zx81",
		"Nintendo - Super Nintendo Entertainment System/a.sfc": protocol.SystemSNES, "Sega - Mega Drive - Genesis/a.md": protocol.SystemMegaDrive,
	}
	files := []string{"BIOS/Genesis/bios.bin", "_Staging/new.nes", "Manuals/a.pdf",
		"Games/PC-FX/a.zip", "Games/PS3/a.iso", "Games/Wii/a.iso"}
	folders := map[string]protocol.System{}
	for file, sys := range want {
		files = append(files, "Games/"+file)
		dir := filepath.Dir(file)
		if dir == "Arcade/MAME" {
			dir = "Arcade"
		}
		folders["Games/"+dir] = sys
	}
	exts := map[protocol.System][]string{}
	order := SuggestionSystems()
	for _, sys := range order {
		row, _ := Lookup(sys)
		exts[sys] = row.Extensions
	}
	root := planTree(t, files...)
	plan := PlanFolder(t.Context(), root, order, exts, 100, nil)
	got := map[string]protocol.System{}
	for _, p := range plan.Systems {
		if p.Loose || p.GameCount != 1 || p.Path != filepath.Join(root, p.RelPath) {
			t.Errorf("planned %+v", p)
		}
		got[p.RelPath] = p.System
	}
	if !maps.Equal(got, folders) {
		t.Fatalf("planned %v\nwant %v", got, folders)
	}
	// Only Games is looked through for files without a system.
	if plan.Unplaced != 3 || plan.Unknown != 0 {
		t.Errorf("left out %d + %d %v", plan.Unplaced, plan.Unknown, plan.LeftTypes)
	}
	// Picking Games itself finds the same folders.
	if inside := PlanFolder(t.Context(), filepath.Join(root, "Games"), order, exts, 100, nil); len(inside.Systems) != len(folders) {
		t.Errorf("Games alone: %d folders, want %d", len(inside.Systems), len(folders))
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

func TestPlanFolderLeavesHiddenFoldersAlone(t *testing.T) {
	root := planTree(t, "NES/zelda.nes", ".NES/mario.nes", ".Games/NES/kirby.nes")
	plan := PlanFolder(t.Context(), root, planOrder, planExts, 100, nil)
	if len(plan.Systems) != 1 || plan.Systems[0].Path != filepath.Join(root, "NES") || plan.Systems[0].GameCount != 1 {
		t.Fatalf("plan = %+v", plan)
	}
}
