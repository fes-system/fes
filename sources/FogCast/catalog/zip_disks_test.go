package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// A zip with several disks is one game, which starts from its first disk. One
// that older software refused is looked at again.
func TestScanTakesAZipWithSeveralDisks(t *testing.T) {
	ctx := context.Background()
	pack := func(names ...string) []byte {
		var out bytes.Buffer
		w := zip.NewWriter(&out)
		for _, name := range names {
			f, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte(name)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	var many []string
	for i := range MaxCoreEntryDisks + 1 {
		many = append(many, fmt.Sprintf("Game (Disk %d).adf", i+1))
	}
	amiga := Root{ID: "amiga", System: "amiga", Path: t.TempDir()}
	c64 := Root{ID: "c64", System: "c64", Path: t.TempDir()}
	for path, data := range map[string][]byte{
		filepath.Join(amiga.Path, "set.zip"):   pack("Game/Game (Disk 2).adf", "__MACOSX/Game/._Game (Disk 1).adf", "Game/Game (Disk 1).ADF", "read.me"),
		filepath.Join(amiga.Path, "ipf.zip"):   pack("Game (Disk 2).ipf", "Game (Disk 1).ipf"),
		filepath.Join(amiga.Path, "many.zip"):  pack(many...),
		filepath.Join(amiga.Path, "mixed.zip"): pack("Game.adf", "Game.lha"),
		filepath.Join(c64.Path, "sides.zip"):   pack("Game (Disk B).d64", "Game (Disk A).d64"),
		filepath.Join(c64.Path, "tapes.zip"):   pack("Game 1.tap", "Game 2.tap"),
	} {
		mustWriteScannerFile(t, path, data)
	}
	store := openScannerStore(t)
	scan := func() {
		t.Helper()
		if _, err := (Scanner{Store: store}).Scan(ctx, []Root{amiga, c64}); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{"ipf.zip": "Game (Disk 1).ipf", "set.zip": "Game/Game (Disk 1).ADF", "sides.zip": "Game (Disk A).d64"} {
			if game := scannerGameByPath(t, store, path); game.State != SourceStateAvailable || game.Kind != SourceKindZIP || game.Fingerprint.ZIPMember != want {
				t.Fatalf("%s = %+v, want it to start from %s", path, game, want)
			}
		}
		for _, path := range []string{"many.zip", "mixed.zip", "tapes.zip"} {
			if game := scannerGameByPath(t, store, path); game.Reason != reasonZIPMultipleROMs {
				t.Fatalf("%s = %+v", path, game)
			}
		}
	}
	scan()
	for path, reason := range map[string]string{"set.zip": reasonZIPMultipleROMs, "ipf.zip": reasonZIPNoROM} {
		if _, err := store.db.ExecContext(ctx, `UPDATE games SET source_state = ?, reason = ?, zip_member = '', zip_size = 0, zip_crc32 = 0 WHERE relative_path = ?`,
			SourceStateInvalid, reason, path); err != nil {
			t.Fatal(err)
		}
	}
	scan()
}
