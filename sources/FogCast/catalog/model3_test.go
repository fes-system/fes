package catalog

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestIsModel3Set(t *testing.T) {
	for _, okName := range []string{"vf3.zip", "VF3TB.ZIP", "bassdx.zip", "getbass.zip"} {
		if !IsModel3Set(okName) {
			t.Errorf("IsModel3Set(%q) = false, want true", okName)
		}
	}
	for _, badName := range []string{"vf3.bin", "scud.zip", "unknown.zip"} {
		if IsModel3Set(badName) {
			t.Errorf("IsModel3Set(%q) = true, want false", badName)
		}
	}
}

func TestModel3ScannerRecognition(t *testing.T) {
	dir := t.TempDir()
	// Valid empty zip named vf3.zip -> recognised as raw game titled with set title.
	vf3Path := filepath.Join(dir, "vf3.zip")
	f, err := os.Create(vf3Path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// Corrupt zip named bassdx.zip -> invalid.
	if err := os.WriteFile(filepath.Join(dir, "bassdx.zip"), []byte("not-a-zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Unknown zip in model3 library -> ignored (not a supported Step 1.0 set).
	if err := os.WriteFile(filepath.Join(dir, "scud.zip"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := openScannerStore(t)
	root := Root{ID: "m3", System: protocol.Model3Platform, Path: dir}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(context.Background(), []Root{root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	games, err := store.Games(context.Background())
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	byPath := map[string]Game{}
	for _, g := range games {
		byPath[g.RelativePath] = g
	}
	c, ok := byPath["vf3.zip"]
	if !ok || c.Kind != SourceKindRaw || c.State != SourceStateAvailable || c.Title != "Virtua Fighter 3 (Revision D)" {
		t.Fatalf("vf3.zip game = %+v (ok=%v)", c, ok)
	}
	b, ok := byPath["bassdx.zip"]
	if !ok || b.State != SourceStateInvalid || b.Reason != reasonZIPCorrupt {
		t.Fatalf("bassdx.zip game = %+v (ok=%v)", b, ok)
	}
	if _, ok := byPath["scud.zip"]; ok {
		t.Fatalf("scud.zip should not be listed as a supported Step 1.0 game")
	}
}

func TestOpenModel3RealROM(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	if _, err := os.Stat(filepath.Join(romDir, "bassdx.zip")); err != nil {
		t.Skipf("real ROM bassdx.zip absent: %v", err)
	}
	img, err := OpenModel3(context.Background(), romDir, "bassdx.zip")
	if err != nil {
		t.Fatalf("OpenModel3(bassdx.zip): %v", err)
	}
	defer img.Close()
	if len(img.Digest) != 64 {
		t.Fatalf("digest len = %d, want 64", len(img.Digest))
	}
	hdrBuf := make([]byte, model3.HeaderSize)
	if _, err := io.ReadFull(img, hdrBuf); err != nil {
		t.Fatalf("read header: %v", err)
	}
	hdr, err := model3.ParseHeader(hdrBuf)
	if err != nil {
		t.Fatalf("ParseHeader: %v", err)
	}
	if hdr.InputMode != model3.InputModeBass || hdr.InitSysP1 != model3.BassInitSysP1 {
		t.Fatalf("unexpected header: %+v", hdr)
	}
}
