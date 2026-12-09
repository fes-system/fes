// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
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
