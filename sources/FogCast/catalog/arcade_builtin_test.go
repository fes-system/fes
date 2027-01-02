package catalog

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestBuiltinArcadeGamesNameACoreAndTheirOwnZips(t *testing.T) {
	entries, err := arcadeMRAFiles.ReadDir("arcademra")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, entry := range entries {
		data, err := arcadeMRAFiles.ReadFile("arcademra/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, entry.Name()), data, 0o644); err != nil {
			t.Fatal(err)
		}
		want, err := ArcadeCoreID(root, entry.Name())
		if err != nil {
			t.Errorf("%s: %v", entry.Name(), err)
			continue
		}
		zips := 0
		for _, match := range mraZIPs.FindAllSubmatch(data, -1) {
			for _, name := range strings.Split(string(match[1]), "|") {
				game := builtinArcade(name)
				if IsArcadeDeviceZIP(name) {
					if game != nil {
						t.Errorf("%s: %s is a game", entry.Name(), name)
					}
					continue
				}
				zips++
				if game == nil || game.title != builtinArcadeTitle(entry.Name()) {
					t.Errorf("%s: %s is another game's zip", entry.Name(), name)
				}
				if core, err := ArcadeCoreID(root, "sub/"+path.Base(name)); err != nil || core != want {
					t.Errorf("%s: core %q %v, want %s", name, core, err, want)
				}
			}
		}
		if zips == 0 {
			t.Errorf("%s names no zip", entry.Name())
		}
	}
}

func scanArcade(t *testing.T, rootPath string) []Game {
	t.Helper()
	store := openScannerStore(t)
	root := Root{ID: "arcade", System: protocol.ArcadePlatform, Path: rootPath}
	// The second scan reuses what the first one read.
	for range 2 {
		if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(context.Background(), []Root{root}); err != nil {
			t.Fatal(err)
		}
	}
	games, err := store.Games(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return games
}

func TestScannerListsKnownArcadeZips(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"ARKANOID.zip", "mame/arkatayt.zip", "mame/unknown.zip", "ponpoko.zip", "timeplt.zip", "old/timeplt.zip", "mame/ladybug.zip",
		"mame/ffight.zip", "mame/dino.zip", "mame/progear.zip", "mame/ghouls.zip", "mame/goldnaxe.zip", "mame/qsound.zip"} {
		writeArcadeZip(t, filepath.Join(root, name), zipMember{"rom", []byte(name)})
	}
	for name, text := range map[string]string{"pengo.zip": "not a zip", "ladybug.zip": "not a zip", "Ponpoko.mra": "<misterromdescription/>"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, game := range scanArcade(t, root) {
		if game.Kind != SourceKindRaw {
			t.Errorf("%s is %s", game.RelativePath, game.Kind)
		}
		got = append(got, fmt.Sprintf("%s = %s %s", game.RelativePath, game.Title, game.State))
	}
	slices.Sort(got)
	// Arkanoid's clone zip, Ponpoko's zip beside its own MRA, the second Time
	// Pilot, the broken Lady Bug and the QSound chip are not games of their own.
	want := []string{"ARKANOID.zip = Arkanoid (W) available", "mame/ladybug.zip = Lady Bug available", "Ponpoko.mra = Ponpoko available",
		"old/timeplt.zip = Time Pilot available", "pengo.zip = Pengo (Set 1, Rev C) invalid",
		"mame/ffight.zip = Final Fight (World, set 1) available", "mame/dino.zip = Cadillacs and Dinosaurs (World 930201) available",
		"mame/progear.zip = Progear (USA 010117) available", "mame/ghouls.zip = Ghouls'n Ghosts (World) available",
		"mame/goldnaxe.zip = Golden Axe (set 6, US) (8751 317-123A) available"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("games %q, want %q", got, want)
	}
}

func TestBuiltinArcadeZipLaunches(t *testing.T) {
	program := []byte("program")
	games := builtinArcadeGames()
	games["fes-test.zip"] = &builtinArcadeGame{title: "Test", zips: []string{"fes-test.zip"}, mra: fmt.Appendf(nil,
		`<misterromdescription><rbf>test</rbf><rom index="0" zip="fes-test.zip"><part name="prog.1" crc="%08x"/></rom></misterromdescription>`,
		crc32.ChecksumIEEE(program))}
	t.Cleanup(func() { delete(games, "fes-test.zip") })
	root := t.TempDir()
	open := func() error {
		image, err := OpenArcade(context.Background(), root, "mame/fes-test.zip", "mister.test", false, nil)
		if err == nil {
			_ = image.Close()
		}
		return err
	}
	file := filepath.Join(root, "mame", "fes-test.zip")
	for _, trial := range []struct {
		member zipMember
		want   string
	}{
		{zipMember{"renamed", program}, ""},
		{zipMember{"prog.1", []byte("another")}, "prog.1 is not in fes-test.zip, which is from a different MAME version"},
		{zipMember{"readme", nil}, "prog.1 is not in fes-test.zip, which is from a different MAME version"},
	} {
		writeArcadeZip(t, file, trial.member)
		if err := open(); trial.want == "" && err != nil || trial.want != "" && (err == nil || err.Error() != trial.want) {
			t.Errorf("%s: %v, want %q", trial.member.name, err, trial.want)
		}
	}
}

func TestBuiltinArcadeZipIsReadWhereItIs(t *testing.T) {
	games := builtinArcadeGames()
	parent, clone := []byte("parent"), []byte("clone")
	game := &builtinArcadeGame{title: "Test", zips: []string{"fes-clone.zip", "fes-parent.zip"}, mra: fmt.Appendf(nil,
		`<misterromdescription><rbf>test</rbf><rom index="0" zip="fes-clone.zip|fes-parent.zip"><part name="c" crc="%08x"/><part name="p" crc="%08x"/></rom></misterromdescription>`,
		crc32.ChecksumIEEE(clone), crc32.ChecksumIEEE(parent))}
	games["fes-clone.zip"], games["fes-parent.zip"] = game, game
	t.Cleanup(func() { delete(games, "fes-clone.zip"); delete(games, "fes-parent.zip") })
	root := t.TempDir()
	// Upper-case names, and a broken zip of the same name where the MRA's
	// lookup would go first.
	writeArcadeZip(t, filepath.Join(root, "FES-CLONE.ZIP"), zipMember{"c", clone})
	writeArcadeZip(t, filepath.Join(root, "Fes-Parent.zip"), zipMember{"p", parent})
	writeArcadeZip(t, filepath.Join(root, "mame", "fes-clone.zip"), zipMember{"c", []byte("wrong")})
	image, err := OpenArcade(context.Background(), root, "FES-CLONE.ZIP", "mister.test", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = image.Close()
}

// A library with sets of two MAME versions lists the game once, from the older
// zip here. Its launch and its copy take the ROMs that zip lacks from the other.
func TestBuiltinArcadeGameReadsTheSetThatHasItsROMs(t *testing.T) {
	sound, program := []byte("sound"), []byte("program")
	games := builtinArcadeGames()
	games["fes-test.zip"] = &builtinArcadeGame{title: "Test", zips: []string{"fes-test.zip"}, mra: fmt.Appendf(nil,
		`<misterromdescription><rbf>test</rbf><rom index="0" zip="fes-test.zip"><part name="s" crc="%08x"/><part name="p" crc="%08x"/></rom></misterromdescription>`,
		crc32.ChecksumIEEE(sound), crc32.ChecksumIEEE(program))}
	t.Cleanup(func() { delete(games, "fes-test.zip") })
	root := t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "fes-test.zip"), zipMember{"s", sound}, zipMember{"p", []byte("older revision")})
	open := func() error {
		image, err := OpenArcade(context.Background(), root, "fes-test.zip", "mister.test", false, nil)
		if err == nil {
			_ = image.Close()
		}
		return err
	}
	var version *ArcadeZipVersionError
	if err := open(); !errors.As(err, &version) || !slices.Equal(version.Zips, []string{"fes-test.zip"}) {
		t.Fatalf("with the older set only: %v", err)
	}
	writeArcadeZip(t, filepath.Join(root, "MAME", "0.256", "roms", "fes-test.zip"), zipMember{"sound", sound}, zipMember{"program", program})
	if err := open(); err != nil {
		t.Fatalf("with both sets: %v", err)
	}
	files, err := GameFiles(Root{Path: root}, Game{System: protocol.ArcadePlatform, RelativePath: "fes-test.zip"})
	if err != nil || len(files) != 2 || files[1].Name != "MAME/0.256/roms/fes-test.zip" {
		t.Fatalf("files to copy: %v, %v", files, err)
	}
}

// A part reads only the zips named for it, so a copy needs those even when
// another part's zip holds the same ROM.
func TestGameFilesFollowsEachPartsZips(t *testing.T) {
	root, rom := t.TempDir(), []byte("rom")
	mra := fmt.Sprintf(`<misterromdescription><rbf>test</rbf><rom index="0" zip="game.zip"><part name="a" crc="%08x"/></rom><rom index="1" zip="qsound.zip"><part name="a" crc="%08[1]x"/></rom></misterromdescription>`, crc32.ChecksumIEEE(rom))
	if err := os.WriteFile(filepath.Join(root, "Game.mra"), []byte(mra), 0o644); err != nil {
		t.Fatal(err)
	}
	writeArcadeZip(t, filepath.Join(root, "game.zip"), zipMember{"a", rom})
	writeArcadeZip(t, filepath.Join(root, "devices", "qsound.zip"), zipMember{"a", rom})
	files, err := GameFiles(Root{Path: root}, Game{System: protocol.ArcadePlatform, RelativePath: "Game.mra"})
	if err != nil || len(files) != 3 || files[1].Name != "game.zip" || files[2].Name != "devices/qsound.zip" {
		t.Fatalf("files to copy: %v, %v", files, err)
	}
}

// A sound chip's zip may be in a BIOS folder or anywhere in the library, and
// one of another MAME version is passed over. When none has the ROM the zip is
// named, although the game's own is there.
func TestArcadeDeviceZipIsFoundWhereItIs(t *testing.T) {
	chip, program := []byte("chip"), []byte("program")
	games := builtinArcadeGames()
	games["fes-test.zip"] = &builtinArcadeGame{title: "Test", zips: []string{"fes-test.zip"}, mra: fmt.Appendf(nil,
		`<misterromdescription><rbf>test</rbf><rom index="0" zip="fes-test.zip|qsound.zip"><part name="p" crc="%08x"/><part name="q" crc="%08x"/></rom></misterromdescription>`,
		crc32.ChecksumIEEE(program), crc32.ChecksumIEEE(chip))}
	t.Cleanup(func() { delete(games, "fes-test.zip") })
	root, bios := t.TempDir(), t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "fes-test.zip"), zipMember{"p", program})
	folders := func() []string { return []string{filepath.Join(bios, "absent"), t.TempDir(), bios} }
	_, err := OpenArcade(context.Background(), root, "fes-test.zip", "mister.test", false, folders)
	var missing *ArcadeZipsMissingError
	if !errors.As(err, &missing) || !slices.Equal(missing.Zips, []string{"qsound.zip"}) {
		t.Fatalf("without the chip's zip: %v", err)
	}
	open := func(where string) {
		t.Helper()
		image, err := OpenArcade(context.Background(), root, "fes-test.zip", "mister.test", false, folders)
		if err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		_ = image.Close()
	}
	inLibrary := filepath.Join(root, "0.202", "bios-devices", "QSOUND.ZIP")
	writeArcadeZip(t, filepath.Join(root, "old", "qsound.zip"), zipMember{"old", []byte("another")})
	writeArcadeZip(t, filepath.Join(bios, "QSound.zip"), zipMember{"old", []byte("another")})
	writeArcadeZip(t, inLibrary, zipMember{"q", chip})
	open("elsewhere in the library")
	files, err := GameFiles(Root{Path: root}, Game{System: protocol.ArcadePlatform, RelativePath: "fes-test.zip"})
	if err != nil || len(files) != 2 || files[1].Name != "0.202/bios-devices/QSOUND.ZIP" {
		t.Fatalf("files to copy: %v, %v", files, err)
	}
	if err := os.Remove(inLibrary); err != nil {
		t.Fatal(err)
	}
	writeArcadeZip(t, filepath.Join(bios, "QSound.zip"), zipMember{"q", chip})
	open("in a BIOS folder")
}

// FES_ARCADE_ROMS is a library with MAME set zips in any of its folders. With
// sets of several MAME versions, a game must start from each of its zips.
func TestBuiltinArcadeGamesReadRealSets(t *testing.T) {
	roms := os.Getenv("FES_ARCADE_ROMS")
	if roms == "" {
		t.Skip("set FES_ARCADE_ROMS to a library with MAME set zips")
	}
	sets := map[string][]string{}
	if err := filepath.WalkDir(roms, func(file string, entry os.DirEntry, err error) error {
		if err == nil && IsBuiltinArcadeGame(entry.Name()) {
			relative, _ := filepath.Rel(roms, file)
			name := strings.ToLower(entry.Name())
			sets[name] = append(sets[name], filepath.ToSlash(relative))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	seen := map[*builtinArcadeGame]bool{}
	for _, game := range builtinArcadeGames() {
		if seen[game] {
			continue
		}
		seen[game] = true
		t.Run(game.title, func(t *testing.T) {
			t.Parallel()
			core, err := mraCoreID(decodeMRA(game.mra))
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range game.zips {
				for _, file := range sets[name] {
					image, err := OpenArcade(context.Background(), roms, file, core, true, nil)
					if err != nil {
						t.Fatalf("%s: %v", file, err)
					}
					t.Logf("%s: %d bytes", file, image.Size)
					_ = image.Close()
				}
				if len(sets[name]) > 0 {
					return
				}
			}
			t.Skipf("none of %v is there", game.zips)
		})
	}
}

func TestArcadeSetsNameTheZipOfEachBuiltInGame(t *testing.T) {
	if got := ArcadeSets("mister.timepilot"); len(got) != 1 || got[0] != (ArcadeSet{Title: "Time Pilot", File: "timeplt.zip"}) {
		t.Fatalf("Time Pilot sets = %+v", got)
	}
	if got := ArcadeSets("mister.ladybug"); len(got) != 4 || got[0].Title != "Cosmic Avenger" {
		t.Fatalf("Lady Bug sets = %+v", got)
	}
	for core, want := range map[string]int{"mister.druaga": 7, "mister.jtcps1": 33, "mister.jtcps15": 6, "mister.jtcps2": 40, "mister.jts16": 9, "mister.jts16b": 25, "mister.jts18": 11, "mister.jtoutrun": 2, "mister.jtharier": 3, "mister.jtshanon": 1, "mister.other": 0} {
		if got := ArcadeSets(core); len(got) != want {
			t.Errorf("%s has %d sets, want %d", core, len(got), want)
		}
	}
}
