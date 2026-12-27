package systems

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestPlanFolderSortsByFolderNameThenFileType(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Genesis/sonic.md")
	write("Genesis/streets.bin")
	write("misc/zelda.nes")
	write("mario.nes")
	write("unknown.bin")
	write("pack.zip")
	write("BIOS/tos.nes")
	write(".hidden/x.nes")
	order := []protocol.System{protocol.SystemMegaDrive, protocol.SystemSNES, protocol.SystemNES}
	exts := map[protocol.System][]string{
		protocol.SystemMegaDrive: {".md", ".gen", ".bin"},
		protocol.SystemSNES:      {".sfc", ".smc", ".bin"},
		protocol.SystemNES:       {".nes", ".zip"},
	}
	plan := PlanFolder(root, order, exts, 100)
	if len(plan.Systems) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	md, nes := plan.Systems[0], plan.Systems[1]
	if md.System != protocol.SystemMegaDrive || md.Loose || md.GameCount != 2 || md.Path != filepath.Join(root, "Genesis") {
		t.Fatalf("mega drive = %+v", md)
	}
	if nes.System != protocol.SystemNES || !nes.Loose || nes.GameCount != 2 || nes.Path != root {
		t.Fatalf("nes = %+v", nes)
	}
	// unknown.bin (Mega Drive or SNES) and pack.zip cannot be placed.
	if plan.Unplaced != 2 {
		t.Fatalf("unplaced = %d", plan.Unplaced)
	}
	if got := PlanFolder(filepath.Join(root, "missing"), order, exts, 100); len(got.Systems) != 0 || got.Unplaced != 0 {
		t.Fatalf("missing root planned %+v", got)
	}
}
