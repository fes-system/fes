package catalog

import (
	"context"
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
				zips++
				game := builtinArcade(name)
				if game == nil || game.title+".mra" != entry.Name() {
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
	for _, name := range []string{"ARKANOID.zip", "mame/arkatayt.zip", "mame/unknown.zip", "ponpoko.zip", "timeplt.zip", "old/timeplt.zip", "mame/ladybug.zip"} {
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
	// Pilot and the broken Lady Bug are not games of their own.
	want := []string{"ARKANOID.zip = Arkanoid (W) available", "mame/ladybug.zip = Lady Bug available", "Ponpoko.mra = Ponpoko available",
		"old/timeplt.zip = Time Pilot available", "pengo.zip = Pengo (Set 1, Rev C) invalid"}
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
		image, err := OpenArcade(context.Background(), root, "mame/fes-test.zip", "mister.test", false)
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
		{zipMember{"prog.1", []byte("another")}, "prog.1 in fes-test.zip is from a different MAME version"},
		{zipMember{"readme", nil}, "prog.1 is not in fes-test.zip"},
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
	image, err := OpenArcade(context.Background(), root, "FES-CLONE.ZIP", "mister.test", false)
	if err != nil {
		t.Fatal(err)
	}
	_ = image.Close()
}

func TestBuiltinArcadeGamesReadRealSets(t *testing.T) {
	roms := os.Getenv("FES_ARCADE_ROMS")
	if roms == "" {
		t.Skip("set FES_ARCADE_ROMS to a folder of MAME set zips")
	}
	seen := map[*builtinArcadeGame]bool{}
	for _, game := range builtinArcadeGames() {
		if seen[game] {
			continue
		}
		seen[game] = true
		t.Run(game.title, func(t *testing.T) {
			for _, name := range game.zips {
				if _, err := os.Stat(filepath.Join(roms, name)); err != nil {
					continue
				}
				image, err := OpenArcade(context.Background(), roms, name, "", true)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				t.Logf("%s: %d bytes", name, image.Size)
				_ = image.Close()
				return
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
	if got := ArcadeSets("mister.jtcps1"); len(got) != 0 {
		t.Fatalf("CPS-1 sets = %+v", got)
	}
}
