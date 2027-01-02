package catalog

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestIsModel3Set(t *testing.T) {
	for _, okName := range []string{
		"vf3.zip", "VF3TB.ZIP", "vf3.zip#vf3tb", "bassdx.zip", "bassdx.zip#getbassur", "getbass.zip",
		"vs2.zip", "vs2.zip#vs215", "vs2.zip#vs215o", "vs298.zip", "vs298.zip#vs29815",
		"vs2v991.zip", "vs2v991.zip#vs299", "vs2v991.zip#vs299a", "vs2v991.zip#vs299j", "vs2v991.zip#vs29915", "vs215.zip",
		"scud.zip", "scud.zip#scudau", "scud.zip#scuddx", "scud.zip#scudplus", "scud.zip#scudplusa", "lemans24.zip",
		"lostwsga.zip", "lostwsga.zip#lostwsgp",
		"fvipers2.zip", "fvipers2.zip#fvipers2o",
		"oceanhun.zip", "oceanhun.zip#oceanhuna",
		"lamachin.zip",
		"eca.zip", "eca.zip#ecaj", "eca.zip#ecau", "eca.zip#ecap",
		"harley.zip", "harley.zip#harleya",
		"von2.zip", "von2.zip#von2a", "von2.zip#von2o", "von2.zip#von254g",
		"skichamp.zip", "magtruck.zip",
		"srally2.zip", "srally2.zip#srally2dx", "srally2.zip#srally2p", "srally2.zip#srally2pa",
		"daytona2.zip", "daytona2.zip#dayto2pe", "dayto2pe.zip",
		"swtrilgy.zip", "swtrilgy.zip#swtrilgya", "swtrilgy.zip#swtrilgyp",
		"spikeout.zip", "spikeofe.zip",
		"dirtdvls.zip", "dirtdvls.zip#dirtdvlsu", "dirtdvls.zip#dirtdvlsau", "dirtdvls.zip#dirtdvlsj", "dirtdvls.zip#dirtdvlsg",
	} {
		if !IsModel3Set(okName) {
			t.Errorf("IsModel3Set(%q) = false, want true", okName)
		}
	}
	for _, badName := range []string{"vf3.bin", "unknown.zip", "vf3.zip#getbass", "vf3.zip#unknown", "vf3.zip#", "bassdx.zip#vf3tb", "vs2.zip#vs29815", "scud.zip#vf3tb", "dirtdvls.zip#vf3tb"} {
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
	// Unknown zip in model3 library -> ignored (not a supported set).
	if err := os.WriteFile(filepath.Join(dir, "unknown_m3.zip"), []byte("ignored"), 0o600); err != nil {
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
	if _, ok := byPath["unknown_m3.zip"]; ok {
		t.Fatalf("unknown_m3.zip should not be listed as a supported game")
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
	if hdr.InputMode != model3.InputModeBass || hdr.InitSysP1 != model3.BassInitSysP1 || hdr.InitAdcLo != model3.BassInitAdcLo {
		t.Fatalf("unexpected header: %+v", hdr)
	}
}

func TestModel3MergedScanAndOpenAllStep1Sets(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	for _, name := range []string{"vf3.zip", "bassdx.zip"} {
		if _, err := os.Stat(filepath.Join(romDir, name)); err != nil {
			t.Skipf("real ROM %s absent: %v", name, err)
		}
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "m3", System: protocol.Model3Platform, Path: romDir}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	byPath := map[string]Game{}
	for _, g := range games {
		byPath[g.RelativePath] = g
	}
	want := []struct {
		relPath   string
		mode      uint32
		initP1    uint32
		initAdcLo uint32
	}{
		{"vf3.zip", model3.InputModeVF3, model3.VF3InitSysP1, model3.DefaultAdcLo},
		{"vf3.zip#vf3a", model3.InputModeVF3, model3.VF3InitSysP1, model3.DefaultAdcLo},
		{"vf3.zip#vf3c", model3.InputModeVF3, model3.VF3InitSysP1, model3.DefaultAdcLo},
		{"vf3.zip#vf3tb", model3.InputModeVF3, model3.VF3InitSysP1, model3.DefaultAdcLo},
		{"bassdx.zip", model3.InputModeBass, model3.BassInitSysP1, model3.BassInitAdcLo},
		{"bassdx.zip#getbass", model3.InputModeBass, model3.BassInitSysP1, model3.BassInitAdcLo},
		{"bassdx.zip#getbassdx", model3.InputModeBass, model3.BassInitSysP1, model3.BassInitAdcLo},
		{"bassdx.zip#getbassur", model3.InputModeBassUpright, model3.BassUprightInitSysP1, model3.BassInitAdcLo},
	}
	for _, tc := range want {
		g, ok := byPath[tc.relPath]
		if !ok || g.Kind != SourceKindRaw || g.State != SourceStateAvailable {
			t.Fatalf("missing/invalid %s: %+v (ok=%v)", tc.relPath, g, ok)
		}
		img, err := OpenModel3(ctx, romDir, tc.relPath)
		if err != nil {
			t.Fatalf("OpenModel3(%s): %v", tc.relPath, err)
		}
		hdrBuf := make([]byte, model3.HeaderSize)
		_, readErr := io.ReadFull(img, hdrBuf)
		_ = img.Close()
		if readErr != nil {
			t.Fatalf("read header %s: %v", tc.relPath, readErr)
		}
		hdr, err := model3.ParseHeader(hdrBuf)
		if err != nil {
			t.Fatalf("ParseHeader(%s): %v", tc.relPath, err)
		}
		if hdr.InputMode != tc.mode || hdr.InitSysP1 != tc.initP1 || hdr.InitAdcLo != tc.initAdcLo {
			t.Fatalf("%s header = (%d, 0x%08x, 0x%08x), want (%d, 0x%08x, 0x%08x)",
				tc.relPath, hdr.InputMode, hdr.InitSysP1, hdr.InitAdcLo, tc.mode, tc.initP1, tc.initAdcLo)
		}
	}
	// RemoveScannedGame must refuse deleting merged parent or clone entries.
	if err := store.RemoveScannedGame(ctx, byPath["vf3.zip"].ID, root); !errors.Is(err, ErrScannedGameShared) {
		t.Fatalf("remove merged parent error = %v, want ErrScannedGameShared", err)
	}
	if err := store.RemoveScannedGame(ctx, byPath["vf3.zip#vf3tb"].ID, root); !errors.Is(err, ErrScannedGameShared) {
		t.Fatalf("remove merged clone error = %v, want ErrScannedGameShared", err)
	}
}

func TestModel3RescanDiscoversMissingMergedClones(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	vf3Src := filepath.Join(romDir, "vf3.zip")
	if _, err := os.Stat(vf3Src); err != nil {
		t.Skipf("real ROM vf3.zip absent: %v", err)
	}
	dir := t.TempDir()
	vf3Dst := filepath.Join(dir, "vf3.zip")
	if err := os.Link(vf3Src, vf3Dst); err != nil {
		data, err := os.ReadFile(vf3Src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vf3Dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "m3", System: protocol.Model3Platform, Path: dir}
	scanner := Scanner{Store: store, Platforms: DefaultPlatforms()}
	if _, err := scanner.Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("initial Scan: %v", err)
	}
	// Simulate a pre-upgrade catalog (or post-standalone removal) where only
	// vf3.zip is cached and merged clone rows are absent, with unchanged file metadata.
	if _, err := store.db.ExecContext(ctx, `DELETE FROM games WHERE relative_path LIKE '%#%'`); err != nil {
		t.Fatalf("delete clone rows: %v", err)
	}
	if _, err := scanner.Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	byPath := map[string]Game{}
	for _, g := range games {
		byPath[g.RelativePath] = g
	}
	for _, want := range []string{"vf3.zip", "vf3.zip#vf3a", "vf3.zip#vf3c", "vf3.zip#vf3tb"} {
		if g, ok := byPath[want]; !ok || g.State != SourceStateAvailable {
			t.Fatalf("rescan missing/invalid %s: %+v (ok=%v)", want, g, ok)
		}
	}
}

func TestModel3MergedStep15VS2ScanAndOpen(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	for _, name := range []string{"vs2.zip", "vs298.zip", "vs2v991.zip"} {
		if _, err := os.Stat(filepath.Join(romDir, name)); err != nil {
			t.Skipf("real ROM %s absent: %v", name, err)
		}
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "m3-vs2", System: protocol.Model3Platform, Path: romDir}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	byPath := map[string]Game{}
	for _, g := range games {
		byPath[g.RelativePath] = g
	}
	// Unknown/unsupported zips must not be listed.
	for _, badParent := range []string{"unknown_m3.zip"} {
		if g, ok := byPath[badParent]; ok {
			t.Fatalf("unsupported parent %s should not be scanned: %+v", badParent, g)
		}
	}
	if g, ok := byPath["vs2.zip"]; !ok || g.Kind != SourceKindRaw || g.State != SourceStateAvailable {
		t.Fatalf("missing/invalid vs2.zip: %+v (ok=%v)", g, ok)
	}
	vs2Img, err := OpenModel3(ctx, romDir, "vs2.zip")
	if err != nil {
		t.Fatalf("OpenModel3(vs2.zip): %v", err)
	}
	vs2HdrBuf := make([]byte, model3.HeaderSize)
	_, vs2ReadErr := io.ReadFull(vs2Img, vs2HdrBuf)
	_ = vs2Img.Close()
	if vs2ReadErr != nil {
		t.Fatalf("read header vs2.zip: %v", vs2ReadErr)
	}
	vs2Hdr, err := model3.ParseHeader(vs2HdrBuf)
	if err != nil {
		t.Fatalf("ParseHeader(vs2.zip): %v", err)
	}
	if vs2Hdr.Stepping != model3.Stepping20 || vs2Hdr.EncryptionKey != 0 || vs2Hdr.InputMode != model3.InputModeSoccer {
		t.Fatalf("vs2.zip header = (step=%d, key=0x%08x, mode=%d), want Step 2.0 unencrypted Soccer", vs2Hdr.Stepping, vs2Hdr.EncryptionKey, vs2Hdr.InputMode)
	}
	encCases := []struct {
		relPath string
		step    uint32
		key     uint32
	}{
		{"vs298.zip", model3.Stepping20, 0x29234e96},
		{"vs2v991.zip", model3.Stepping21, 0x29222ac8},
		{"vs2v991.zip#vs299", model3.Stepping21, 0x29222ac8},
		{"vs2v991.zip#vs299a", model3.Stepping21, 0x29222ac8},
		{"vs2v991.zip#vs299j", model3.Stepping21, 0x29222ac8},
	}
	for _, tc := range encCases {
		g, ok := byPath[tc.relPath]
		if !ok || g.Kind != SourceKindRaw || g.State != SourceStateAvailable {
			t.Fatalf("missing/invalid %s: %+v (ok=%v)", tc.relPath, g, ok)
		}
		img, err := OpenModel3(ctx, romDir, tc.relPath)
		if err != nil {
			t.Fatalf("OpenModel3(%s): %v", tc.relPath, err)
		}
		hdrBuf := make([]byte, model3.HeaderSize)
		_, readErr := io.ReadFull(img, hdrBuf)
		_ = img.Close()
		if readErr != nil {
			t.Fatalf("read header %s: %v", tc.relPath, readErr)
		}
		hdr, err := model3.ParseHeader(hdrBuf)
		if err != nil {
			t.Fatalf("ParseHeader(%s): %v", tc.relPath, err)
		}
		if hdr.Stepping != tc.step || hdr.EncryptionKey != tc.key || hdr.InputMode != model3.InputModeSoccer {
			t.Fatalf("%s header = (step=%d, key=0x%08x, mode=%d), want (step=%d, key=0x%08x, Soccer)",
				tc.relPath, hdr.Stepping, hdr.EncryptionKey, hdr.InputMode, tc.step, tc.key)
		}
	}
	for _, relPath := range []string{"vs2.zip#vs215", "vs2.zip#vs215o", "vs298.zip#vs29815", "vs2v991.zip#vs29915"} {
		g, ok := byPath[relPath]
		if !ok || g.Kind != SourceKindRaw || g.State != SourceStateAvailable {
			t.Fatalf("missing/invalid %s: %+v (ok=%v)", relPath, g, ok)
		}
		img, err := OpenModel3(ctx, romDir, relPath)
		if err != nil {
			t.Fatalf("OpenModel3(%s): %v", relPath, err)
		}
		hdrBuf := make([]byte, model3.HeaderSize)
		_, readErr := io.ReadFull(img, hdrBuf)
		_ = img.Close()
		if readErr != nil {
			t.Fatalf("read header %s: %v", relPath, readErr)
		}
		hdr, err := model3.ParseHeader(hdrBuf)
		if err != nil {
			t.Fatalf("ParseHeader(%s): %v", relPath, err)
		}
		if hdr.Stepping != model3.Stepping15 || hdr.InputMode != model3.InputModeSoccer {
			t.Fatalf("%s stepping/mode = (%d, %d), want (%d, %d)", relPath, hdr.Stepping, hdr.InputMode, model3.Stepping15, model3.InputModeSoccer)
		}
	}
}

func TestModel3MergedStep15RacingScanAndOpen(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	for _, name := range []string{"scud.zip", "lemans24.zip"} {
		if _, err := os.Stat(filepath.Join(romDir, name)); err != nil {
			t.Skipf("real ROM %s absent: %v", name, err)
		}
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "m3-racing", System: protocol.Model3Platform, Path: romDir}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	byPath := map[string]Game{}
	for _, g := range games {
		byPath[g.RelativePath] = g
	}
	// MAME 0.256 scud.zip omits 5 scuddxo CROMs, so scuddxo must not be emitted.
	if g, ok := byPath["scud.zip#scuddxo"]; ok {
		t.Fatalf("incomplete scud.zip#scuddxo should not be scanned: %+v", g)
	}
	cases := []struct {
		relPath string
		mode    uint32
		initP1  uint32
	}{
		{"scud.zip", model3.InputModeVehicleShift4, model3.VehicleShift4InitSysP1},
		{"scud.zip#scudau", model3.InputModeVehicleShift4, model3.VehicleShift4InitSysP1},
		{"scud.zip#scuddx", model3.InputModeVehicleShift4, model3.VehicleShift4InitSysP1},
		{"scud.zip#scudplus", model3.InputModeVehicleShift4, model3.VehicleShift4InitSysP1},
		{"scud.zip#scudplusa", model3.InputModeVehicleShift4, model3.VehicleShift4InitSysP1},
		{"lemans24.zip", model3.InputModeVehicleShiftUpDown, model3.VehicleShiftUpDownInitSysP1},
	}
	for _, tc := range cases {
		g, ok := byPath[tc.relPath]
		if !ok || g.Kind != SourceKindRaw || g.State != SourceStateAvailable {
			t.Fatalf("missing/invalid %s: %+v (ok=%v)", tc.relPath, g, ok)
		}
		img, err := OpenModel3(ctx, romDir, tc.relPath)
		if err != nil {
			t.Fatalf("OpenModel3(%s): %v", tc.relPath, err)
		}
		hdrBuf := make([]byte, model3.HeaderSize)
		_, readErr := io.ReadFull(img, hdrBuf)
		_ = img.Close()
		if readErr != nil {
			t.Fatalf("read header %s: %v", tc.relPath, readErr)
		}
		hdr, err := model3.ParseHeader(hdrBuf)
		if err != nil {
			t.Fatalf("ParseHeader(%s): %v", tc.relPath, err)
		}
		if hdr.Stepping != model3.Stepping15 || hdr.InputMode != tc.mode || hdr.InitSysP1 != tc.initP1 || hdr.InitAdcLo != model3.VehicleInitAdcLo {
			t.Fatalf("%s header = (step=%d, mode=%d, p1=0x%08x, adcLo=0x%08x)", tc.relPath, hdr.Stepping, hdr.InputMode, hdr.InitSysP1, hdr.InitAdcLo)
		}
	}
}

func TestModel3MergedStep15LostWorldScanAndOpen(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	if _, err := os.Stat(filepath.Join(romDir, "lostwsga.zip")); err != nil {
		t.Skipf("real ROM lostwsga.zip absent: %v", err)
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "m3-lostworld", System: protocol.Model3Platform, Path: romDir}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	byPath := map[string]Game{}
	for _, g := range games {
		byPath[g.RelativePath] = g
	}
	for _, relPath := range []string{"lostwsga.zip", "lostwsga.zip#lostwsgp"} {
		g, ok := byPath[relPath]
		if !ok || g.Kind != SourceKindRaw || g.State != SourceStateAvailable {
			t.Fatalf("missing/invalid %s: %+v (ok=%v)", relPath, g, ok)
		}
		img, err := OpenModel3(ctx, romDir, relPath)
		if err != nil {
			t.Fatalf("OpenModel3(%s): %v", relPath, err)
		}
		hdrBuf := make([]byte, model3.HeaderSize)
		_, readErr := io.ReadFull(img, hdrBuf)
		_ = img.Close()
		if readErr != nil {
			t.Fatalf("read header %s: %v", relPath, readErr)
		}
		hdr, err := model3.ParseHeader(hdrBuf)
		if err != nil {
			t.Fatalf("ParseHeader(%s): %v", relPath, err)
		}
		if hdr.Stepping != model3.Stepping15 || hdr.InputMode != model3.InputModeAnalogGun ||
			hdr.InitSysP1 != model3.AnalogGunInitSysP1 || hdr.InitAdcLo != model3.AnalogGunInitAdcLo {
			t.Fatalf("%s header = (step=%d, mode=%d, p1=0x%08x, adcLo=0x%08x)",
				relPath, hdr.Stepping, hdr.InputMode, hdr.InitSysP1, hdr.InitAdcLo)
		}
	}
}

func TestRemoveScannedGameAllowsHashOnNonModel3(t *testing.T) {
	dir := t.TempDir()
	romPath := filepath.Join(dir, "Sonic #1.sms")
	if err := os.WriteFile(romPath, make([]byte, 32*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "sms", System: protocol.System("sms"), Path: dir}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatalf("Games: %v", err)
	}
	if len(games) != 1 || games[0].RelativePath != "Sonic #1.sms" {
		t.Fatalf("unexpected games: %+v", games)
	}
	if err := store.RemoveScannedGame(ctx, games[0].ID, root); err != nil {
		t.Fatalf("RemoveScannedGame(%q) error = %v, want nil", games[0].RelativePath, err)
	}
	if _, err := os.Stat(romPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file removed, stat err = %v", err)
	}
}

// A MAME collection is an arcade folder, and holds the Model 3 sets among
// its other zips: they are Model 3 games there, and the rest stay as they are.
func TestArcadeFolderListsModel3Sets(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"mame/scud.zip", "mame/unknown_m3.zip", "timeplt.zip", "unknown.zip"} {
		writeArcadeZip(t, filepath.Join(dir, name), zipMember{"rom", []byte(name)})
	}
	if err := os.WriteFile(filepath.Join(dir, "vf3.zip"), []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := openScannerStore(t)
	root := Root{ID: "arcade", System: protocol.ArcadePlatform, Path: dir}
	for range 2 { // The second scan reuses what the first one read.
		report, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root})
		if err != nil || report.Roots[0].Missing != 0 {
			t.Fatalf("Scan = %+v, %v", report, err)
		}
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Game{}
	for _, game := range games {
		got[game.RelativePath] = game
	}
	if len(got) != 3 || got["mame/scud.zip"].System != protocol.Model3Platform || got["mame/scud.zip"].State != SourceStateAvailable ||
		got["vf3.zip"].System != protocol.Model3Platform || got["vf3.zip"].State != SourceStateInvalid ||
		got["timeplt.zip"].System != protocol.ArcadePlatform {
		t.Fatalf("games = %+v", got)
	}
	page, err := store.QueryGames(ctx, Query{Platforms: []protocol.System{protocol.Model3Platform}, Limit: 10})
	if err != nil || len(page.Games) != 2 {
		t.Fatalf("Model 3 games = %+v, %v", page.Games, err)
	}
	platforms, err := store.Platforms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[protocol.System]int{}
	for _, platform := range platforms {
		counts[platform.ID] = platform.GameCount
		if !platform.Online {
			t.Errorf("%s is offline", platform.ID)
		}
	}
	if counts[protocol.Model3Platform] != 2 || counts[protocol.ArcadePlatform] != 1 {
		t.Fatalf("platforms = %+v", platforms)
	}
	if err := store.RemoveScannedGame(ctx, got["mame/scud.zip"].ID, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mame/scud.zip")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scud.zip after its removal: %v", err)
	}
}

// It needs a real collection, and is skipped without one.
func TestArcadeFolderListsRealModel3Clones(t *testing.T) {
	romDir := "/mnt/emuhd/Games/Arcade/MAME/0.256/roms"
	if _, err := os.Stat(filepath.Join(romDir, "vf3.zip")); err != nil {
		t.Skipf("real ROM vf3.zip absent: %v", err)
	}
	ctx := context.Background()
	store := openScannerStore(t)
	arcade := Root{ID: "arcade", System: protocol.ArcadePlatform, Path: romDir}
	scan := func() map[string]Game {
		if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{arcade}); err != nil {
			t.Fatal(err)
		}
		games, err := store.Games(ctx)
		if err != nil {
			t.Fatal(err)
		}
		listed := map[string]Game{}
		for _, game := range games {
			if game.System == protocol.Model3Platform {
				listed[game.RelativePath] = game
			}
		}
		return listed
	}
	first := scan()
	for _, name := range []string{"vf3.zip", "vf3.zip#vf3tb", "scud.zip", "daytona2.zip", "dirtdvls.zip", "dirtdvls.zip#dirtdvlsu"} {
		game, ok := first[name]
		if !ok || game.State != SourceStateAvailable {
			t.Fatalf("%s = %+v (listed %v)", name, game, ok)
		}
	}
	if again := scan(); len(again) != len(first) {
		t.Fatalf("second scan lists %d Model 3 games, the first %d", len(again), len(first))
	}
	if err := store.RemoveScannedGame(ctx, first["vf3.zip"].ID, arcade); !errors.Is(err, ErrScannedGameShared) {
		t.Fatalf("remove a merged set = %v, want ErrScannedGameShared", err)
	}
	t.Logf("%d Model 3 games", len(first))
}

// A zip is one system's game: no Model 3 set is also a built-in arcade game.
func TestModel3SetsAreNoBuiltinArcadeGames(t *testing.T) {
	for name := range builtinArcadeGames() {
		if model3.LookupSet(name) != nil || model3.HasMergedClones(name) {
			t.Errorf("%s is an arcade game and a Model 3 set", name)
		}
	}
}
