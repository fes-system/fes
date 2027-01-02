// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/sdhci"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

type testIdentityDevice struct {
	block.Device
	id sdhci.Identity
}

func (d testIdentityDevice) Identity() sdhci.Identity { return d.id }

type fesData3Lease struct{ receipt sdcontrol.Receipt }

func (l *fesData3Lease) LastReceipt() (sdcontrol.Receipt, bool) { return l.receipt, true }
func (l *fesData3Lease) Quiesce() error                         { return nil }
func (l *fesData3Lease) Resume() error                          { return nil }

func TestReadFESData3CoreLibraryMergesAndDeduplicates(t *testing.T) {
	ctx := context.Background()
	newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		payload := launcherStaging(t, f)
		for name, data := range payload {
			f.r.f.files.files[name] = &fstest.MapFile{Data: data}
		}

		// 1. Absent FESDATA3 manifest is a clean no-op.
		baseStartup, err := ReadProgramStartup(ctx, f.r.f.store, true, true)
		if err != nil {
			t.Fatalf("ReadProgramStartup without fesdata3: %v", err)
		}

		// 2. Add a valid format-2 DE25 standard core package (fes.zx81), a format-3
		// firmware-upload core (fes.c64) whose archive exists but lacks firmware sources,
		// a non-playable menu core (fes.menu), and a missing-archive selection.
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
		if !ok {
			t.Fatal("missing fes.zx81 spec")
		}
		req, files, _, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		f.r.f.files.files[FESData3MountPrefix+"/core-library/archives/"+req.PackageID+".fcore"] = &fstest.MapFile{Data: files[req.Path]}

		c64Spec, ok := runtimeadmission.FindDE25StandardCore("fes.c64")
		if !ok {
			t.Fatal("missing fes.c64 spec")
		}
		c64Req, c64Files, _, _ := standardPackageFixture(t, loader, c64Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		f.r.f.files.files[FESData3MountPrefix+"/core-library/archives/"+c64Req.PackageID+".fcore"] = &fstest.MapFile{Data: c64Files[c64Req.Path]}

		missingPkg := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		menuPkg := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		f.r.f.files.files[FESData3MountPrefix+"/core-library/archives/"+menuPkg+".fcore"] = &fstest.MapFile{Data: []byte("menu")}

		manifest, _ := json.Marshal(map[string]any{
			"version": 1,
			"selections": []map[string]string{
				{"core_id": "fes.menu", "package_id": menuPkg},
				{"core_id": "fes.ramtest", "package_id": missingPkg},
				{"core_id": "fes.c64", "package_id": c64Req.PackageID},
				{"core_id": "fes.zx81", "package_id": req.PackageID},
			},
		})
		f.r.f.files.files[FESData3CoreLibrarySelections] = &fstest.MapFile{Data: manifest}

		startup, err := ReadProgramStartup(ctx, f.r.f.store, true, true)
		if err != nil {
			t.Fatalf("ReadProgramStartup with fesdata3: %v", err)
		}
		if len(startup.Entries) != len(baseStartup.Entries)+1 {
			t.Fatalf("entries len=%d, want %d: %+v", len(startup.Entries), len(baseStartup.Entries)+1, startup.Entries)
		}
		got := startup.Entries[len(startup.Entries)-1]
		wantPath := FESData3MountPrefix + "/core-library/archives/" + req.PackageID + ".fcore"
		if got.ID != "zx81" || got.Title != "ZX81" || got.Request.PackageID != req.PackageID || got.Request.Path != wantPath {
			t.Fatalf("unexpected merged FESDATA3 entry: %+v", got)
		}

		// Verify duplicate ID/PackageID is skipped when already present in initial entries.
		again, err := ReadFESData3CoreLibrary(ctx, f.r.f.store, startup.Entries)
		if err != nil {
			t.Fatalf("ReadFESData3CoreLibrary dedup: %v", err)
		}
		if len(again) != len(startup.Entries) {
			t.Fatalf("expected deduplication, got len=%d want %d", len(again), len(startup.Entries))
		}
	})
}

func TestEndToEndFESData3Ext4RetainViaStoragePolicy(t *testing.T) {
	mformat, err1 := exec.LookPath("mformat")
	mmd, err2 := exec.LookPath("mmd")
	mcopy, err3 := exec.LookPath("mcopy")
	if err1 != nil || err2 != nil || err3 != nil {
		t.Skip("mtools (mformat/mmd/mcopy) not installed")
	}
	var mke2fs string
	if p, err := exec.LookPath("mke2fs"); err == nil {
		mke2fs = p
	} else if _, err := os.Stat("/usr/sbin/mke2fs"); err == nil {
		mke2fs = "/usr/sbin/mke2fs"
	} else {
		t.Skip("mke2fs not installed")
	}

	ctx := context.Background()
	f := newProgramMenuFixtureContext(t, ctx, "")
	loader, err := f.r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	req, files, _, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})

	// 1. Build a real mke2fs 4K-block ext4 image labeled FESDATA3 containing core-library.
	ext4Src := t.TempDir()
	archRel := filepath.Join("core-library", "archives", req.PackageID+".fcore")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(ext4Src, archRel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ext4Src, archRel), files[req.Path], 0o644); err != nil {
		t.Fatal(err)
	}
	selBytes, _ := json.Marshal(map[string]any{
		"version": 1,
		"selections": []map[string]string{
			{"core_id": "fes.zx81", "package_id": req.PackageID},
		},
	})
	if err := os.WriteFile(filepath.Join(ext4Src, "core-library", "selections.json"), selBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	p3Path := filepath.Join(tmpDir, "p3.ext4")
	pf, err := os.OpenFile(p3Path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_ = pf.Truncate(16 << 20)
	_ = pf.Close()
	if out, err := exec.Command(mke2fs, "-t", "ext4", "-F", "-m", "0", "-L", "FESDATA3", "-O", "^orphan_file", "-b", "4096", "-d", ext4Src, p3Path).CombinedOutput(); err != nil {
		t.Fatalf("mke2fs failed: %v\n%s", err, string(out))
	}
	p3Bytes, err := os.ReadFile(p3Path)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Build a dual-boot MBR disk image: p1 FAT32 (66600 sectors) + p3 FESDATA3 ext4.
	const p1Start = uint32(2048)
	const p1Count = uint32(66600)
	p3Start := p1Start + p1Count
	p3Count := uint32(len(p3Bytes) / block.SectorSize)
	totalSectors := uint64(p3Start + p3Count)
	diskPath := filepath.Join(tmpDir, "disk.img")
	df, err := os.OpenFile(diskPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := df.Truncate(int64(totalSectors) * block.SectorSize); err != nil {
		_ = df.Close()
		t.Fatal(err)
	}
	var mbr [512]byte
	mbr[446+4] = 0x0c
	binary.LittleEndian.PutUint32(mbr[446+8:446+12], p1Start)
	binary.LittleEndian.PutUint32(mbr[446+12:446+16], p1Count)
	mbr[462+4] = 0x83
	binary.LittleEndian.PutUint32(mbr[462+8:462+12], p3Start)
	binary.LittleEndian.PutUint32(mbr[462+12:462+16], p3Count)
	mbr[510], mbr[511] = 0x55, 0xAA
	if _, err := df.WriteAt(mbr[:], 0); err != nil {
		t.Fatal(err)
	}
	if _, err := df.WriteAt(p3Bytes, int64(p3Start)*block.SectorSize); err != nil {
		t.Fatal(err)
	}
	_ = df.Close()

	p1ImgSpec := fmt.Sprintf("%s@@%d", diskPath, uint64(p1Start)*block.SectorSize)
	if out, err := exec.Command(mformat, "-i", p1ImgSpec, "-F", "-T", fmt.Sprintf("%d", p1Count), "-v", "FESBOOT", "::").CombinedOutput(); err != nil {
		t.Fatalf("mformat failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(mmd, "-i", p1ImgSpec, "::/FES").CombinedOutput(); err != nil {
		t.Fatalf("mmd failed: %v\n%s", err, string(out))
	}
	seedFile := func(dosPath string, data []byte) {
		p := filepath.Join(tmpDir, filepath.Base(dosPath))
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(mcopy, "-i", p1ImgSpec, p, "::/"+dosPath).CombinedOutput(); err != nil {
			t.Fatalf("mcopy %s failed: %v\n%s", dosPath, err, string(out))
		}
	}
	seedFile("u-boot.itb", []byte("selector-fit"))
	seedFile("FES/UPLOAD.BIN", []byte("tamago-fit"))
	seedFile("FES/CORESEL.JSN", []byte("{\"format\":1,\"programs\":[],\"scope\":\"nano-program-selection-v1\"}\n"))
	seedFile("FES/UI.JSON", []byte("{\"entries\":[],\"format\":1,\"scope\":\"nano-tenfoot-catalog-v1\"}\n"))
	prefs := bytes.Repeat([]byte(" "), packagestore.MaxPreferencesBytes)
	copy(prefs, "{}\n")
	seedFile("FES/PREFS.JSON", prefs)

	bf, err := block.OpenFile(diskPath, true)
	if err != nil {
		t.Fatal(err)
	}
	defer bf.Close()

	id := sdhci.Identity{Sectors: bf.SectorCount()}
	id.CID[0] = 0x1b
	media := testIdentityDevice{Device: bf, id: id}
	vol, err := storagepolicy.MountAppliance(ctx, media, storagepolicy.DualBootAppliancePolicy())
	if err != nil {
		t.Fatalf("MountAppliance: %v", err)
	}
	ext4Vol, err := ext4.MountPartitionByLabel(bf, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatalf("MountPartitionByLabel(FESDATA3): %v", err)
	}
	if err := vol.AttachReadOnlyMount(FESData3MountPrefix, ext4Vol); err != nil {
		t.Fatalf("AttachReadOnlyMount: %v", err)
	}

	lease := &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}}
	store, err := packagestore.New(vol, lease)
	if err != nil {
		t.Fatalf("packagestore.New: %v", err)
	}

	startup, err := ReadProgramStartup(ctx, store, true, false)
	if err != nil {
		t.Fatalf("ReadProgramStartup over dual-partition disk: %v", err)
	}
	if len(startup.Entries) != 1 || startup.Entries[0].ID != "zx81" {
		t.Fatalf("expected 1 zx81 entry from FESDATA3 ext4, got %+v", startup.Entries)
	}

	// Retain, preflight, launch to ProgramRunning, and return cleanly to ProgramReady
	// using the discovered FESDATA3 request (no pre-generated shell metadata file).
	sel, err := store.Retain(ctx, startup.Entries[0].Request)
	if err != nil {
		t.Fatalf("store.Retain from FESDATA3 ext4: %v", err)
	}
	if sel.Archive().Inspection().PackageID != req.PackageID {
		t.Fatalf("Retain PackageID = %s, want %s", sel.Archive().Inspection().PackageID, req.PackageID)
	}
	if len(sel.Metadata()) != 0 {
		t.Fatalf("expected empty Metadata on raw FESDATA3 archive selection, got %d bytes", len(sel.Metadata()))
	}

	plan, err := loader.Preflight(sel)
	if err != nil {
		t.Fatalf("loader.Preflight(FESDATA3 selection) failed: %v", err)
	}
	if plan.Identity().CoreID != "fes.zx81" {
		t.Fatalf("Preflight CoreID = %s, want fes.zx81", plan.Identity().CoreID)
	}

	// Drive full ProgramService.Launch -> ProgramRunning -> Return on mock standard port.
	f2 := newProgramMenuFixtureContext(t, ctx, "", func(f2 *programMenuFixture) {
		var err error
		f2.r.f.loader, err = f2.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		f2.cpu.configuration.sharedShell = true
		f2.r.f.files.files[startup.Entries[0].Request.Path] = &fstest.MapFile{
			Data: files[req.Path],
		}
	})
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	f2.r.f.cpu.port = newStandardMockPort(f2.r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	svc := f2.s
	if svc.Status().State != ProgramReady {
		t.Fatalf("expected ProgramReady, got %s", svc.Status().State)
	}
	sess, err := svc.Launch(ctx, svc.Status().Generation, startup.Entries[0].Request)
	if err != nil {
		t.Fatalf("ProgramService.Launch(FESDATA3 entry) failed: %v", err)
	}
	if st := svc.Status(); st.State != ProgramRunning || st.Identity.CoreID != "fes.zx81" {
		t.Fatalf("post-launch status = %+v, want ProgramRunning fes.zx81", st)
	}
	if _, err := svc.Return(ctx, sess); err != nil {
		t.Fatalf("ProgramService.Return failed: %v", err)
	}
	if st := svc.Status(); st.State != ProgramReady {
		t.Fatalf("post-return status = %s, want ProgramReady", st.State)
	}
	if _, err := fs.ReadFile(vol, "fesdata3/core-library/selections.json"); err != nil {
		t.Fatalf("fs.ReadFile fesdata3: %v", err)
	}
}

func TestReadFESData3GamesLibraryAndBackendPlatforms(t *testing.T) {
	ctx := context.Background()
	var entries []ProgramEntry
	var wantDosSum [32]byte
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		zxSpec, _ := runtimeadmission.FindDE25StandardCore("fes.zx81")
		zxReq, zxFiles, _, _ := standardPackageFixture(t, loader, zxSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		c64Spec, _ := runtimeadmission.FindDE25StandardCore("fes.c64")
		c64Req, c64Files, _, _ := standardPackageFixture(t, loader, c64Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		pc386Spec, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
		pc386Req, pc386Files, _, _ := standardPackageFixture(t, loader, pc386Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})

		for k, data := range zxFiles {
			f.r.f.files.files[k] = &fstest.MapFile{Data: data}
		}
		for k, data := range c64Files {
			f.r.f.files.files[k] = &fstest.MapFile{Data: data}
		}
		for k, data := range pc386Files {
			f.r.f.files.files[k] = &fstest.MapFile{Data: data}
		}

		// Media files on FESDATA3: two ZX81 tapes that collide after slugification,
		// one hidden file, one oversized tape, one valid C64 D64, one invalid-size D64,
		// and one PC386 VHD in fesdata3/disk-images.
		zxTapeA := []byte{0x01, 0x02, 0x03, 0x04}
		zxTapeB := []byte{0x05, 0x06, 0x07, 0x08}
		c64Disk := make([]byte, cg.FesComputerC64DiskBytes)
		c64Disk[0] = 0x42
		c64Tape := []byte("C64-TAPE-RAW\001\000\000\000\001\000\000\000\056")
		pc386Disk := make([]byte, packagestore.MinAtaDiskBytes)
		pc386Disk[511] = 0x55
		wantDosSum = sha256.Sum256(pc386Disk)

		f.r.f.files.files[FESData3GamesRoot+"/zx81/3D_Maze!.p"] = &fstest.MapFile{Data: zxTapeA}
		f.r.f.files.files[FESData3GamesRoot+"/zx81/3D-Maze.p"] = &fstest.MapFile{Data: zxTapeB}
		f.r.f.files.files[FESData3GamesRoot+"/zx81/.hidden.p"] = &fstest.MapFile{Data: zxTapeA}
		f.r.f.files.files[FESData3GamesRoot+"/zx81/too_big.p"] = &fstest.MapFile{Data: make([]byte, packagestore.MaxRetainedTapeBytes+1)}
		f.r.f.files.files[FESData3GamesRoot+"/c64/Boulder_Dash.d64"] = &fstest.MapFile{Data: c64Disk}
		f.r.f.files.files[FESData3GamesRoot+"/c64/Hello.tap"] = &fstest.MapFile{Data: c64Tape}
		f.r.f.files.files[FESData3GamesRoot+"/c64/bad_size.d64"] = &fstest.MapFile{Data: []byte("short")}
		f.r.f.files.files[FESData3DiskImagesRoot+"/FreeDOS_13.vhd"] = &fstest.MapFile{Data: pc386Disk}

		initial := []ProgramEntry{
			{ID: "zx81", Title: "ZX81", System: "zx81", Request: zxReq},
			{ID: "c64", Title: "Commodore 64", Request: c64Req},
			{ID: "pc386", Title: "PC 386", System: "pc386", Request: pc386Req},
		}
		entries, err = ReadFESData3GamesLibrary(ctx, f.r.f.store, initial)
		if err != nil {
			t.Fatalf("ReadFESData3GamesLibrary: %v", err)
		}
	})
	// Expect 3 initial + 2 zx81 + 2 c64 + 1 pc386 = 8 entries.
	if len(entries) != 8 {
		t.Fatalf("entries len = %d, want 8: %+v", len(entries), entries)
	}
	byID := map[string]ProgramEntry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	maze, ok := byID["zx81-3d-maze"]
	if !ok || maze.Title != "3D-Maze" || maze.System != "zx81" || maze.Request.Tape.Path != FESData3GamesRoot+"/zx81/3D-Maze.p" {
		t.Fatalf("unexpected zx81-3d-maze entry: %+v (ok=%t)", maze, ok)
	}
	if _, hasC64 := byID["c64-boulder-dash"]; !hasC64 || byID["c64-boulder-dash"].Request.Tape.Format != packagestore.C64DiskFormat {
		t.Fatalf("unexpected c64 entry: %+v", byID["c64-boulder-dash"])
	}
	if tap, ok := byID["c64-hello"]; !ok || tap.Request.Disk.Format != packagestore.C64TapeFormat || tap.Request.Tape != (packagestore.TapeRequest{}) {
		t.Fatalf("C64 tape should use unit 1: %+v", tap)
	}
	dosEntry, ok := byID["pc386-freedos-13"]
	if !ok || dosEntry.Request.Disk.Format != packagestore.AtaDiskFormat ||
		dosEntry.Request.Disk.SHA256 != hex.EncodeToString(wantDosSum[:]) ||
		dosEntry.Request.Tape != (packagestore.TapeRequest{}) {
		t.Fatalf("unexpected pc386 entry: %+v (ok=%t)", dosEntry, ok)
	}

	backend, err := NewProgramBackend(f.s, entries)
	if err != nil {
		t.Fatalf("NewProgramBackend: %v", err)
	}
	client := &http.Client{Transport: backend}
	resp, err := client.Get("http://native.invalid/api/v1/games")
	if err != nil {
		t.Fatalf("GET /api/v1/games: %v", err)
	}
	var gamesDoc struct {
		Games []hostclient.Game `json:"games"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&gamesDoc)
	_ = resp.Body.Close()
	foundMaze := false
	for _, g := range gamesDoc.Games {
		if g.ID == "zx81-3d-maze" && g.System == "zx81" {
			foundMaze = true
		}
	}
	if !foundMaze {
		t.Fatalf("missing zx81-3d-maze with System=zx81 in /api/v1/games: %+v", gamesDoc.Games)
	}

	presp, err := client.Get("http://native.invalid/api/v1/platforms")
	if err != nil {
		t.Fatalf("GET /api/v1/platforms: %v", err)
	}
	var platsDoc struct {
		Platforms []hostclient.Platform `json:"platforms"`
	}
	_ = json.NewDecoder(presp.Body).Decode(&platsDoc)
	_ = presp.Body.Close()
	if len(platsDoc.Platforms) != 3 ||
		platsDoc.Platforms[0].ID != "c64" || platsDoc.Platforms[0].GameCount != 2 ||
		platsDoc.Platforms[1].ID != "pc386" || platsDoc.Platforms[1].GameCount != 2 ||
		platsDoc.Platforms[2].ID != "zx81" || platsDoc.Platforms[2].GameCount != 3 {
		t.Fatalf("unexpected platforms response: %+v", platsDoc.Platforms)
	}
}

func TestEndToEndFESData3WritableGamesSavesAndPreferencesWithE2fsck(t *testing.T) {
	mformat, err1 := exec.LookPath("mformat")
	mmd, err2 := exec.LookPath("mmd")
	mcopy, err3 := exec.LookPath("mcopy")
	if err1 != nil || err2 != nil || err3 != nil {
		t.Skip("mtools (mformat/mmd/mcopy) not installed")
	}
	var mke2fs, e2fsck string
	for _, p := range []string{"mke2fs", "/usr/sbin/mke2fs"} {
		if found, err := exec.LookPath(p); err == nil {
			mke2fs = found
			break
		}
	}
	for _, p := range []string{"e2fsck", "/usr/sbin/e2fsck"} {
		if found, err := exec.LookPath(p); err == nil {
			e2fsck = found
			break
		}
	}
	if mke2fs == "" || e2fsck == "" {
		t.Skip("mke2fs/e2fsck not installed")
	}

	ctx := context.Background()
	f := newProgramMenuFixtureContext(t, ctx, "")
	loader, err := f.r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81 spec")
	}
	req, files, _, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})

	// Build ext4 source tree with core-library and a ZX81 user game.
	ext4Src := t.TempDir()
	archRel := filepath.Join("core-library", "archives", req.PackageID+".fcore")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(ext4Src, archRel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ext4Src, archRel), files[req.Path], 0o644); err != nil {
		t.Fatal(err)
	}
	selBytes, _ := json.Marshal(map[string]any{
		"version":    1,
		"selections": []map[string]string{{"core_id": "fes.zx81", "package_id": req.PackageID}},
	})
	if err := os.WriteFile(filepath.Join(ext4Src, "core-library", "selections.json"), selBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ext4Src, "games", "zx81"), 0o755); err != nil {
		t.Fatal(err)
	}
	zxTape := []byte{0x10, 0x20, 0x30, 0x40, 0x50}
	if err := os.WriteFile(filepath.Join(ext4Src, "games", "zx81", "Orbiter.p"), zxTape, 0o644); err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	p3Path := filepath.Join(tmpDir, "p3.ext4")
	pf, err := os.OpenFile(p3Path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_ = pf.Truncate(16 << 20)
	_ = pf.Close()
	if out, err := exec.Command(mke2fs, "-t", "ext4", "-F", "-m", "0", "-L", "FESDATA3", "-O", "^orphan_file", "-b", "4096", "-d", ext4Src, p3Path).CombinedOutput(); err != nil {
		t.Fatalf("mke2fs failed: %v\n%s", err, string(out))
	}
	p3Bytes, err := os.ReadFile(p3Path)
	if err != nil {
		t.Fatal(err)
	}

	const p1Start = uint32(2048)
	const p1Count = uint32(66600)
	p3Start := p1Start + p1Count
	p3Count := uint32(len(p3Bytes) / block.SectorSize)
	totalSectors := uint64(p3Start + p3Count)
	diskPath := filepath.Join(tmpDir, "disk.img")
	df, err := os.OpenFile(diskPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := df.Truncate(int64(totalSectors) * block.SectorSize); err != nil {
		_ = df.Close()
		t.Fatal(err)
	}
	var mbr [512]byte
	mbr[446+4] = 0x0c
	binary.LittleEndian.PutUint32(mbr[446+8:446+12], p1Start)
	binary.LittleEndian.PutUint32(mbr[446+12:446+16], p1Count)
	mbr[462+4] = 0x83
	binary.LittleEndian.PutUint32(mbr[462+8:462+12], p3Start)
	binary.LittleEndian.PutUint32(mbr[462+12:462+16], p3Count)
	mbr[510], mbr[511] = 0x55, 0xAA
	if _, err := df.WriteAt(mbr[:], 0); err != nil {
		t.Fatal(err)
	}
	if _, err := df.WriteAt(p3Bytes, int64(p3Start)*block.SectorSize); err != nil {
		t.Fatal(err)
	}
	_ = df.Close()

	p1ImgSpec := fmt.Sprintf("%s@@%d", diskPath, uint64(p1Start)*block.SectorSize)
	if out, err := exec.Command(mformat, "-i", p1ImgSpec, "-F", "-T", fmt.Sprintf("%d", p1Count), "-v", "FESBOOT", "::").CombinedOutput(); err != nil {
		t.Fatalf("mformat: %v\n%s", err, string(out))
	}
	for _, dir := range []string{"::/FES", "::/fogcast", "::/fogcast/state", "::/fogcast/state/FogCast"} {
		if out, err := exec.Command(mmd, "-i", p1ImgSpec, dir).CombinedOutput(); err != nil {
			t.Fatalf("mmd %s: %v\n%s", dir, err, string(out))
		}
	}
	seedFile := func(dosPath string, data []byte) {
		p := filepath.Join(tmpDir, filepath.Base(dosPath))
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(mcopy, "-i", p1ImgSpec, p, "::/"+dosPath).CombinedOutput(); err != nil {
			t.Fatalf("mcopy %s: %v\n%s", dosPath, err, string(out))
		}
	}
	seedFile("u-boot.itb", []byte("selector-fit"))
	seedFile("FES/UPLOAD.BIN", []byte("tamago-fit"))
	seedFile("FES/CORESEL.JSN", []byte("{\"format\":1,\"programs\":[],\"scope\":\"nano-program-selection-v1\"}\n"))
	seedFile("FES/UI.JSON", []byte("{\"entries\":[],\"format\":1,\"scope\":\"nano-tenfoot-catalog-v1\"}\n"))
	// Seed Linux Tenfoot prefs (without FES/PREFS.JSON on FAT32) to verify fallback + FESDATA3 creation.
	linuxPrefs := []byte(`{"layout":"shelf","attract_enabled":true}`)
	seedFile("fogcast/state/FogCast/tenfoot.json", linuxPrefs)

	bf, err := block.OpenFile(diskPath, true)
	if err != nil {
		t.Fatal(err)
	}
	id := sdhci.Identity{Sectors: bf.SectorCount()}
	id.CID[0] = 0x1b
	vol, err := storagepolicy.MountAppliance(ctx, testIdentityDevice{Device: bf, id: id}, storagepolicy.DualBootAppliancePolicy())
	if err != nil {
		bf.Close()
		t.Fatalf("MountAppliance: %v", err)
	}
	ext4Vol, err := ext4.MountPartitionByLabel(bf, "FESDATA3", ext4.Options{Writable: true})
	if err != nil {
		bf.Close()
		t.Fatalf("MountPartitionByLabel writable: %v", err)
	}
	if err := vol.AttachWritableMount(FESData3MountPrefix, ext4Vol); err != nil {
		bf.Close()
		t.Fatalf("AttachWritableMount: %v", err)
	}

	lease := &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}}
	store, err := packagestore.New(vol, lease)
	if err != nil {
		bf.Close()
		t.Fatal(err)
	}
	if err := store.SetSavesRoot(packagestore.FESData3SavesRoot); err != nil {
		bf.Close()
		t.Fatal(err)
	}
	if err := store.SetPreferencesPath(packagestore.FESData3PreferencesPath, true); err != nil {
		bf.Close()
		t.Fatal(err)
	}

	startup, err := ReadProgramStartup(ctx, store, true, false)
	if err != nil {
		bf.Close()
		t.Fatalf("ReadProgramStartup: %v", err)
	}
	if len(startup.Entries) != 2 || startup.Entries[1].ID != "zx81-orbiter" {
		bf.Close()
		t.Fatalf("expected [zx81 zx81-orbiter], got %+v", startup.Entries)
	}
	if gotSeed, err := startup.Preferences.ReadPreferences(); err != nil || !bytes.Equal(gotSeed, linuxPrefs) {
		bf.Close()
		t.Fatalf("seeded prefs = %q err=%v, want %q", string(gotSeed), err, string(linuxPrefs))
	}

	// Retain user game entry (backed by FESDATA3 core + FESDATA3 tape).
	sel, err := store.Retain(ctx, startup.Entries[1].Request)
	if err != nil {
		bf.Close()
		t.Fatalf("Retain user game: %v", err)
	}
	if !bytes.Equal(sel.Tape(), zxTape) {
		bf.Close()
		t.Fatalf("Retained tape mismatch: %v vs %v", sel.Tape(), zxTape)
	}

	// Write a save and updated preferences onto writable FESDATA3 ext4.
	savePayload := []byte("SAVE-STATE-ORB")
	if err := store.SaveMedia(ctx, "ORB_01", savePayload); err != nil {
		bf.Close()
		t.Fatalf("SaveMedia on FESDATA3: %v", err)
	}
	newPrefs := []byte(`{"layout":"list","attract_enabled":false}`)
	if err := store.WritePreferences(ctx, newPrefs); err != nil {
		bf.Close()
		t.Fatalf("WritePreferences on FESDATA3: %v", err)
	}
	if err := bf.Close(); err != nil {
		t.Fatal(err)
	}

	// Extract partition 3 and run e2fsck -fn to prove ext4 filesystem integrity.
	rawDisk, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	p3Out := filepath.Join(tmpDir, "p3-after.ext4")
	startOff := int(p3Start) * block.SectorSize
	if err := os.WriteFile(p3Out, rawDisk[startOff:startOff+len(p3Bytes)], 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(e2fsck, "-fn", p3Out).CombinedOutput(); err != nil {
		t.Fatalf("e2fsck -fn failed after TamaGo ext4 writes: %v\n%s", err, string(out))
	}

	// Remount cleanly and read back saved state + prefs from FESDATA3.
	bf2, err := block.OpenFile(diskPath, false)
	if err != nil {
		t.Fatal(err)
	}
	defer bf2.Close()
	vol2, err := storagepolicy.MountAppliance(ctx, testIdentityDevice{Device: bf2, id: id}, storagepolicy.DualBootAppliancePolicy())
	if err != nil {
		t.Fatal(err)
	}
	ext4Ro, err := ext4.MountPartitionByLabel(bf2, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := vol2.AttachReadOnlyMount(FESData3MountPrefix, ext4Ro); err != nil {
		t.Fatal(err)
	}
	store2, err := packagestore.New(vol2, lease)
	if err != nil {
		t.Fatal(err)
	}
	_ = store2.SetSavesRoot(packagestore.FESData3SavesRoot)
	_ = store2.SetPreferencesPath(packagestore.FESData3PreferencesPath, false)
	gotSave, ok, err := store2.LoadSavedMedia(ctx, "ORB_01", 1024)
	if err != nil || !ok || !bytes.Equal(gotSave, savePayload) {
		t.Fatalf("remount LoadSavedMedia = (%q, %t, %v)", string(gotSave), ok, err)
	}
	gotPrefs, err := store2.ReadPreferences(ctx)
	if err != nil || !bytes.Equal(gotPrefs, newPrefs) {
		t.Fatalf("remount ReadPreferences = (%q, %v)", string(gotPrefs), err)
	}
}

func TestFESData3SystemsValidateAndScanAndRefresh(t *testing.T) {
	systems := FESData3Systems()
	if len(systems) != len(fesData3SystemScans) {
		t.Fatalf("FESData3Systems len = %d, want %d", len(systems), len(fesData3SystemScans))
	}
	for i := 1; i < len(systems); i++ {
		if systems[i-1].Label >= systems[i].Label {
			t.Fatalf("systems not sorted by Label at %d: %q >= %q", i, systems[i-1].Label, systems[i].Label)
		}
	}

	dir, rel, err := ValidateFESData3Upload("zx81", "Mazogs.P", 1024)
	if err != nil || dir != "fesdata3/games/zx81" || rel != "games/zx81/Mazogs.P" {
		t.Fatalf("ValidateFESData3Upload valid = (%q, %q, %v)", dir, rel, err)
	}
	dir, rel, err = ValidateFESData3Upload("neogeo", "mslug.neo", 1024)
	if err != nil || dir != "fesdata3/games/neogeo" || rel != "games/neogeo/mslug.neo" {
		t.Fatalf("ValidateFESData3Upload neogeo .neo = (%q, %q, %v)", dir, rel, err)
	}
	dir, rel, err = ValidateFESData3Upload("neogeo", "mslug.zip", 1024)
	if err != nil || dir != "fesdata3/games/neogeo" || rel != "games/neogeo/mslug.zip" {
		t.Fatalf("ValidateFESData3Upload neogeo .zip = (%q, %q, %v)", dir, rel, err)
	}
	foundNeo := false
	for _, sys := range systems {
		if sys.ID == "neogeo" && sys.Label == "Neo Geo" {
			foundNeo = true
			break
		}
	}
	if !foundNeo {
		t.Fatalf("FESData3Systems missing neogeo / Neo Geo: %+v", systems)
	}
	wantConsoles := map[string]struct {
		label string
		dir   string
		file  string
	}{
		"megadrive": {"Mega Drive", "fesdata3/games/megadrive", "sonic.md"},
		"snes":      {"SNES", "fesdata3/games/snes", "smw.sfc"},
		"nes":       {"NES", "fesdata3/games/nes", "mario.nes"},
		"gb":        {"Game Boy", "fesdata3/games/gb", "tetris.gb"},
		"gbc":       {"Game Boy Color", "fesdata3/games/gbc", "zelda.gbc"},
		"gba":       {"Game Boy Advance", "fesdata3/games/gba", "metroid.gba"},
		"sms":       {"Sega Master System", "fesdata3/games/sms", "alex.sms"},
		"gg":        {"Game Gear", "fesdata3/games/gg", "ggshinobi.gg"},
		"pce":       {"PC Engine", "fesdata3/games/pce", "bonk.pce"},
		"a2600":     {"Atari 2600", "fesdata3/games/a2600", "pitfall.a26"},
		"a7800":     {"Atari 7800", "fesdata3/games/a7800", "asteroids.a78"},
		"coleco":    {"ColecoVision", "fesdata3/games/coleco", "donkey.col"},
		"sg1000":    {"SG-1000", "fesdata3/games/sg1000", "flicky.sg"},
		"lynx":      {"Atari Lynx", "fesdata3/games/lynx", "klax.lnx"},
		"ws":        {"WonderSwan", "fesdata3/games/ws", "gunpey.ws"},
		"wsc":       {"WonderSwan Color", "fesdata3/games/wsc", "ff.wsc"},
		"intv":      {"Intellivision", "fesdata3/games/intv", "tron.int"},
	}
	byID := make(map[string]FESData3SystemSpec, len(systems))
	for _, sys := range systems {
		byID[sys.ID] = sys
	}
	for id, want := range wantConsoles {
		got, ok := byID[id]
		if !ok || got.Label != want.label || got.Dir != want.dir {
			t.Fatalf("FESData3Systems[%q] = %+v (ok=%v), want label=%q dir=%q", id, got, ok, want.label, want.dir)
		}
		if d, r, err := ValidateFESData3Upload(id, want.file, 4096); err != nil || d != want.dir || r != "games/"+id+"/"+want.file {
			t.Fatalf("ValidateFESData3Upload(%q, %q) = (%q, %q, %v)", id, want.file, d, r, err)
		}
		if _, _, err := ValidateFESData3Upload(id, want.file, (32<<20)+1); err == nil {
			t.Fatalf("expected >32 MiB rejection for %s/%s", id, want.file)
		}
	}
	// Verify N64 (up to 64 MiB + 8 KiB) and Amiga ADF (exact 901120 bytes).
	if got, ok := byID["n64"]; !ok || got.Dir != "fesdata3/games/n64" {
		t.Fatalf("FESData3Systems[n64] = %+v (ok=%v)", got, ok)
	}
	for _, ext := range []string{"mario.z64", "mario.n64", "mario.v64"} {
		if d, r, err := ValidateFESData3Upload("n64", ext, (32<<20)+4096); err != nil || d != "fesdata3/games/n64" || r != "games/n64/"+ext {
			t.Fatalf("ValidateFESData3Upload(n64, %s) = (%q, %q, %v)", ext, d, r, err)
		}
	}
	if _, _, err := ValidateFESData3Upload("n64", "huge.z64", (64<<20)+(8<<10)+1); err == nil {
		t.Fatalf("expected >64 MiB + 8 KiB rejection for n64/huge.z64")
	}
	if got, ok := byID["amiga"]; !ok || got.Dir != "fesdata3/games/amiga" || got.Label != "Amiga" {
		t.Fatalf("FESData3Systems[amiga] = %+v (ok=%v)", got, ok)
	}
	if d, r, err := ValidateFESData3Upload("amiga", "turrican.adf", protocol.AdfBytes); err != nil || d != "fesdata3/games/amiga" || r != "games/amiga/turrican.adf" {
		t.Fatalf("ValidateFESData3Upload(amiga, turrican.adf) = (%q, %q, %v)", d, r, err)
	}
	if _, _, err := ValidateFESData3Upload("amiga", "short.adf", protocol.AdfBytes-1); err == nil {
		t.Fatalf("expected wrong-size rejection for amiga/short.adf")
	}
	if idx, ok := smbSystemFolderAliases["genesis"]; !ok || fesData3SystemScans[idx].system != "megadrive" {
		t.Fatalf("expected SMB alias genesis -> megadrive, got idx=%d ok=%v", idx, ok)
	}
	t.Run("mister selection maps shared systems end-to-end", func(t *testing.T) {
		ctx := context.Background()
		newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
			mdPkg := "1111111111111111111111111111111111111111111111111111111111111111"
			gbPkg := "2222222222222222222222222222222222222222222222222222222222222222"
			n64Pkg := "3333333333333333333333333333333333333333333333333333333333333333"
			amigaPkg := "4444444444444444444444444444444444444444444444444444444444444444"
			bigROM := bytes.Repeat([]byte{0x11}, 24<<10) // > 16 KiB legacy tape limit
			adfBytes := bytes.Repeat([]byte{0x22}, int(protocol.AdfBytes))
			adfHash := fmt.Sprintf("%x", sha256.Sum256(adfBytes))
			f.r.f.files.files[FESData3CoreLibraryArchives+"/"+mdPkg+".fcore"] = &fstest.MapFile{Data: []byte("md-core")}
			f.r.f.files.files[FESData3CoreLibraryArchives+"/"+gbPkg+".fcore"] = &fstest.MapFile{Data: []byte("gb-core")}
			f.r.f.files.files[FESData3CoreLibraryArchives+"/"+n64Pkg+".fcore"] = &fstest.MapFile{Data: []byte("n64-core")}
			f.r.f.files.files[FESData3CoreLibraryArchives+"/"+amigaPkg+".fcore"] = &fstest.MapFile{Data: []byte("amiga-core")}
			manifest, _ := json.Marshal(map[string]any{
				"version": 1,
				"selections": []map[string]string{
					{"core_id": "mister.megadrive", "package_id": mdPkg},
					{"core_id": "mister.gameboy", "package_id": gbPkg},
					{"core_id": protocol.MisterN64Core, "package_id": n64Pkg},
					{"core_id": "fes.amiga", "package_id": amigaPkg},
				},
			})
			f.r.f.files.files[FESData3CoreLibrarySelections] = &fstest.MapFile{Data: manifest}
			f.r.f.files.files[FESData3GamesRoot+"/megadrive/sonic.md"] = &fstest.MapFile{Data: bigROM}
			f.r.f.files.files[FESData3GamesRoot+"/megadrive/README.md"] = &fstest.MapFile{Data: []byte("# readme")}
			f.r.f.files.files[FESData3GamesRoot+"/gb/tetris.gb"] = &fstest.MapFile{Data: []byte("tetris-rom")}
			f.r.f.files.files[FESData3GamesRoot+"/gbc/zelda.gbc"] = &fstest.MapFile{Data: []byte("zelda-rom")}
			f.r.f.files.files[FESData3GamesRoot+"/n64/mario.z64"] = &fstest.MapFile{Data: bigROM}
			f.r.f.files.files[FESData3GamesRoot+"/amiga/turrican.adf"] = &fstest.MapFile{Data: adfBytes}
			f.r.f.files.files[SMBMountPrefix+"/Games/Genesis/sonic.md"] = &fstest.MapFile{Data: []byte("sonic-smb")}
			f.r.f.files.files[SMBMountPrefix+"/Games/Genesis/README.md"] = &fstest.MapFile{Data: []byte("# readme")}
			f.r.f.files.files[SMBMountPrefix+"/Games/amiga/turrican.adf"] = &fstest.MapFile{Data: adfBytes}

			cores, err := ReadFESData3CoreLibrary(ctx, f.r.f.store, nil)
			if err != nil {
				t.Fatalf("ReadFESData3CoreLibrary: %v", err)
			}
			if len(cores) != 4 {
				t.Fatalf("expected 4 admitted cores, got %d: %+v", len(cores), cores)
			}
			games, err := ReadFESData3GamesLibrary(ctx, f.r.f.store, cores)
			if err != nil {
				t.Fatalf("ReadFESData3GamesLibrary: %v", err)
			}
			gotPkg := map[string]string{}
			for _, e := range games {
				if e.Request.Tape.Path != "" {
					if e.Request.Tape.Validate() != nil {
						t.Fatalf("invalid TapeRequest for %s: %+v", e.ID, e.Request.Tape)
					}
					gotPkg[e.System+":"+e.Request.Tape.Path] = e.Request.PackageID
				}
				if e.Request.Disk.Path != "" {
					if e.Request.Disk.Format != packagestore.PcFloppyFormat || e.Request.Disk.SHA256 != adfHash || e.Request.Disk.Validate() != nil {
						t.Fatalf("unexpected DiskRequest for %s: %+v", e.ID, e.Request.Disk)
					}
					gotPkg[e.System+":"+e.Request.Disk.Path] = e.Request.PackageID
				}
			}
			want := map[string]string{
				"megadrive:" + FESData3GamesRoot + "/megadrive/sonic.md": mdPkg,
				"gb:" + FESData3GamesRoot + "/gb/tetris.gb":              gbPkg,
				"gbc:" + FESData3GamesRoot + "/gbc/zelda.gbc":            gbPkg,
				"n64:" + FESData3GamesRoot + "/n64/mario.z64":            n64Pkg,
				"amiga:" + FESData3GamesRoot + "/amiga/turrican.adf":     amigaPkg,
			}
			for k, wantPkg := range want {
				if gotPkg[k] != wantPkg {
					t.Fatalf("game %q bound to %q, want %q (all=%+v)", k, gotPkg[k], wantPkg, gotPkg)
				}
			}
			if _, leaked := gotPkg["megadrive:"+FESData3GamesRoot+"/megadrive/README.md"]; leaked {
				t.Fatalf("ReadFESData3GamesLibrary admitted README.md: %+v", gotPkg)
			}
			smbGames, _, err := ReadSMBGamesLibrary(ctx, f.r.f.store, cores, []string{"/smb0/Games"})
			if err != nil {
				t.Fatalf("ReadSMBGamesLibrary: %v", err)
			}
			gotSMB := map[string]string{}
			for _, e := range smbGames {
				if e.Request.Tape.Path != "" {
					gotSMB[e.System+":"+e.Request.Tape.Path] = e.Request.PackageID
				}
				if e.Request.Disk.Path != "" {
					if e.Request.Disk.Format != packagestore.PcFloppyFormat || e.Request.Disk.SHA256 != adfHash {
						t.Fatalf("SMB Amiga ADF must use full-file SHA256, got %+v", e.Request.Disk)
					}
					gotSMB[e.System+":"+e.Request.Disk.Path] = e.Request.PackageID
				}
			}
			if gotSMB["megadrive:"+SMBMountPrefix+"/Games/Genesis/sonic.md"] != mdPkg {
				t.Fatalf("ReadSMBGamesLibrary missing sonic.md: %+v", gotSMB)
			}
			if gotSMB["amiga:"+SMBMountPrefix+"/Games/amiga/turrican.adf"] != amigaPkg {
				t.Fatalf("ReadSMBGamesLibrary missing turrican.adf: %+v", gotSMB)
			}
			if _, leaked := gotSMB["megadrive:"+SMBMountPrefix+"/Games/Genesis/README.md"]; leaked {
				t.Fatalf("ReadSMBGamesLibrary admitted README.md: %+v", gotSMB)
			}
		})
	})
	for _, bad := range []struct {
		sys, name string
		size      int64
	}{
		{"unknown", "a.p", 10},
		{"zx81", ".hidden.p", 10},
		{"zx81", "../bad.p", 10},
		{"zx81", "wrong.tap", 10},
		{"zx81", "zero.p", 0},
		{"c64", "bad_size.d64", 100},
		{"pc386", "unaligned.img", (1 << 20) + 1},
	} {
		if _, _, err := ValidateFESData3Upload(bad.sys, bad.name, bad.size); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}

	ctx := context.Background()
	var baseEntry ProgramEntry
	f := newProgramMenuFixtureContext(t, ctx, "", func(f *programMenuFixture) {
		// Seed a ZX81 base core so RefreshFESData3Games can bind uploaded user files.
		loader, err := f.r.f.loader.WithDE25StandardCores()
		if err != nil {
			t.Fatal(err)
		}
		spec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
		if !ok {
			t.Fatal("missing fes.zx81 spec")
		}
		req, files, _, _ := standardPackageFixture(t, loader, spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		for name, data := range files {
			f.r.f.files.files[name] = &fstest.MapFile{Data: data}
		}
		baseEntry = ProgramEntry{ID: "zx81", Title: "ZX81", System: "zx81", Request: req}
	})

	b, err := NewProgramBackend(f.s, []ProgramEntry{baseEntry})
	if err != nil {
		t.Fatalf("NewProgramBackend: %v", err)
	}

	// Add two FESDATA3 user games: one ZX81 .p, one ZX80 .o in its own folder.
	f.r.f.files.files["fesdata3/games/zx81/Manic.p"] = &fstest.MapFile{Data: []byte("manic-bytes")}
	f.r.f.files.files["fesdata3/games/zx80/Quirks.o"] = &fstest.MapFile{Data: []byte("quirks-bytes")}

	var scanned []FESData3UserGame
	if err := f.s.RunWithStorage(ctx, func(runCtx context.Context) error {
		var scanErr error
		scanned, scanErr = ScanFESData3UserGames(runCtx, f.r.f.store)
		if scanErr != nil {
			return scanErr
		}
		return b.RefreshFESData3Games(runCtx, f.r.f.store)
	}); err != nil {
		t.Fatalf("RunWithStorage(scan+refresh): %v", err)
	}
	if len(scanned) != 2 {
		t.Fatalf("ScanFESData3UserGames len = %d, want 2 (%+v)", len(scanned), scanned)
	}
	client := &http.Client{Transport: b}
	gamesResp, err := client.Get("http://native.invalid/api/v1/games")
	if err != nil {
		t.Fatalf("GET /api/v1/games: %v", err)
	}
	defer gamesResp.Body.Close()
	var list struct {
		Games []hostclient.Game `json:"games"`
	}
	if err := json.NewDecoder(gamesResp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	var sawManic, sawQuirks bool
	for _, g := range list.Games {
		if g.ID == "zx81-manic" {
			sawManic = true
		}
		sawQuirks = sawQuirks || g.ID == "zx81-quirks"
	}
	if !sawManic || !sawQuirks {
		t.Fatalf("expected zx81-manic and zx81-quirks after RefreshFESData3Games, got %+v", list.Games)
	}

	// Remove both and refresh: stale user entries must disappear while base entry stays.
	delete(f.r.f.files.files, "fesdata3/games/zx81/Manic.p")
	delete(f.r.f.files.files, "fesdata3/games/zx80/Quirks.o")
	if err := f.s.RunWithStorage(ctx, func(runCtx context.Context) error {
		return b.RefreshFESData3Games(runCtx, f.r.f.store)
	}); err != nil {
		t.Fatalf("RefreshFESData3Games(after delete): %v", err)
	}
	if len(b.entries) != 1 || b.entries[0].ID != "zx81" {
		t.Fatalf("expected only base zx81 entry after deleting user file, got %+v", b.entries)
	}
}
