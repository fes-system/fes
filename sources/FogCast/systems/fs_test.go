package systems

import (
	"context"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestSortBIOSFolderFS(t *testing.T) {
	fsys := fstest.MapFS{
		"BIOS/PSX/scph5501.bin":             {Data: []byte("1")},
		"BIOS/Sinclair/ZX81/zx81.rom":       {Data: []byte("2")},
		"BIOS/C64/C64 Forever/kernal.rom":   {Data: []byte("3")},
		"BIOS/.hidden/psx/ignore.bin":       {Data: []byte("4")},
		"BIOS/Unrelated/skip.bin":           {Data: []byte("5")},
		"BIOS/Neo Geo/neogeo.zip":           {Data: []byte("6")},
	}
	got, err := SortBIOSFolderFS(fsys, "BIOS")
	if err != nil {
		t.Fatalf("SortBIOSFolderFS: %v", err)
	}
	if !slices.Contains(got[protocol.PsxPlatform], "BIOS/PSX") {
		t.Fatalf("expected BIOS/PSX in %v", got[protocol.PsxPlatform])
	}
	if !slices.Contains(got[protocol.NeoGeoPlatform], "BIOS/Neo Geo") {
		t.Fatalf("expected BIOS/Neo Geo in %v", got[protocol.NeoGeoPlatform])
	}
	if !slices.Contains(got["zx81"], "BIOS/Sinclair/ZX81") {
		t.Fatalf("expected BIOS/Sinclair/ZX81 in %v", got["zx81"])
	}
	if !slices.Contains(got["c64"], "BIOS/C64") || !slices.Contains(got["c64"], "BIOS/C64/C64 Forever") {
		t.Fatalf("expected C64 and nested C64 Forever in %v", got["c64"])
	}
	if slices.Contains(got[protocol.PsxPlatform], "BIOS/.hidden/psx") {
		t.Fatalf("hidden dir should be skipped: %v", got[protocol.PsxPlatform])
	}
}

func TestIndexerIndexFS(t *testing.T) {
	fsys := fstest.MapFS{
		"games/SNES/Super Mario.sfc":     {Data: []byte("rom")},
		"games/SNES/BIOS/dsp1.bin":       {Data: []byte("bios")},
		"games/NES/Mario.nes":            {Data: []byte("rom")},
		"games/.hidden/Secret.nes":       {Data: []byte("rom")},
	}
	idx := (&Indexer{Sorter: FileSorter{}}).IndexFS(context.Background(), fsys, "games")
	if !idx.Complete {
		t.Fatalf("expected Complete index")
	}
	var paths []string
	for _, f := range idx.Folders {
		paths = append(paths, f.Path)
	}
	if !slices.Contains(paths, "SNES") || !slices.Contains(paths, "NES") {
		t.Fatalf("unexpected folders: %v", paths)
	}
	if slices.Contains(paths, "SNES/BIOS") || slices.Contains(paths, ".hidden") {
		t.Fatalf("expected BIOS and hidden folders skipped: %v", paths)
	}
	if idx.Files() != 2 {
		t.Fatalf("Files() = %d, want 2 (folders=%+v)", idx.Files(), idx.Folders)
	}
}
