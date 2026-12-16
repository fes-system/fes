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
	stdimg "image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func encodeTestPNGBytes(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := stdimg.NewRGBA(stdimg.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestAssetsDiskStore(t *testing.T, ext4Files map[string][]byte, fatFiles map[string][]byte) *packagestore.Store {
	t.Helper()
	var mke2fs string
	for _, p := range []string{"mke2fs", "/usr/sbin/mke2fs"} {
		if found, err := exec.LookPath(p); err == nil {
			mke2fs = found
			break
		}
	}
	if mke2fs == "" {
		t.Skip("mke2fs unavailable")
	}
	mformat, err := exec.LookPath("mformat")
	if err != nil {
		t.Skip("mformat unavailable")
	}
	mmd, err := exec.LookPath("mmd")
	if err != nil {
		t.Skip("mmd unavailable")
	}
	mcopy, err := exec.LookPath("mcopy")
	if err != nil {
		t.Skip("mcopy unavailable")
	}

	tmpDir := t.TempDir()
	ext4Src := filepath.Join(tmpDir, "ext4root")
	if err := os.MkdirAll(ext4Src, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, data := range ext4Files {
		dst := filepath.Join(ext4Src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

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
	createdDirs := map[string]bool{"::": true}
	var ensureFATDir func(dirPath string)
	ensureFATDir = func(dirPath string) {
		if createdDirs[dirPath] {
			return
		}
		if slash := strings.LastIndexByte(dirPath, '/'); slash > 0 {
			ensureFATDir(dirPath[:slash])
		}
		if out, err := exec.Command(mmd, "-i", p1ImgSpec, dirPath).CombinedOutput(); err != nil {
			t.Fatalf("mmd %s: %v\n%s", dirPath, err, string(out))
		}
		createdDirs[dirPath] = true
	}
	for dosPath, data := range fatFiles {
		if slash := strings.LastIndexByte(dosPath, '/'); slash > 0 {
			ensureFATDir("::/" + dosPath[:slash])
		}
		tmpFile := filepath.Join(tmpDir, "seed-"+filepath.Base(dosPath))
		if err := os.WriteFile(tmpFile, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(mcopy, "-i", p1ImgSpec, tmpFile, "::/"+dosPath).CombinedOutput(); err != nil {
			t.Fatalf("mcopy %s: %v\n%s", dosPath, err, string(out))
		}
	}

	bf, err := block.OpenFile(diskPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bf.Close() })
	id := sdhci.Identity{Sectors: bf.SectorCount()}
	id.CID[0] = 0x1b
	ctx := context.Background()
	vol, err := storagepolicy.MountAppliance(ctx, testIdentityDevice{Device: bf, id: id}, storagepolicy.DualBootAppliancePolicy())
	if err != nil {
		t.Fatalf("MountAppliance: %v", err)
	}
	ext4Vol, err := ext4.MountPartitionByLabel(bf, "FESDATA3", ext4.Options{Writable: false})
	if err != nil {
		t.Fatalf("MountPartitionByLabel: %v", err)
	}
	if err := vol.AttachReadOnlyMount(FESData3MountPrefix, ext4Vol); err != nil {
		t.Fatalf("AttachReadOnlyMount: %v", err)
	}
	lease := &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}}
	store, err := packagestore.New(vol, lease)
	if err != nil {
		t.Fatalf("packagestore.New: %v", err)
	}
	return store
}

func TestReadStartupRoomsThemesArtworkAndThumbCache(t *testing.T) {
	ctx := context.Background()
	rev := strings.Repeat("b", 64)
	coverPNG := encodeTestPNGBytes(t, 64, 96, color.RGBA{R: 12, G: 180, B: 90, A: 255})
	coverSum := sha256.Sum256(coverPNG)
	coverHandle := hex.EncodeToString(coverSum[:])

	coreArtworkPNG := encodeTestPNGBytes(t, 48, 48, color.RGBA{R: 220, G: 40, B: 40, A: 255})
	coreArtSum := sha256.Sum256(coreArtworkPNG)
	coreArtHandle := hex.EncodeToString(coreArtSum[:])

	thumbHandle := strings.Repeat("c", 64)
	thumbPNG := encodeTestPNGBytes(t, 120, 160, color.RGBA{R: 30, G: 90, B: 240, A: 255})

	ext4Files := map[string][]byte{
		"rooms/shared-arcade/room.toml":           []byte("id = 'shared-arcade'\ntitle = 'FESDATA3 Arcade'\n"),
		"rooms/shared-arcade/main.lua":            []byte("function draw() end\n"),
		"rooms/override-me/room.toml":             []byte("id = 'override-me'\ntitle = 'Shared Override'\n"),
		"rooms/override-me/main.lua":              []byte("function draw() end\n"),
		"themes/fes-shared.toml":                  []byte("name = \"Shared Slate\"\nbackground = \"#12161b\"\nhighlight = \"#55aaff\"\n"),
		"games/zx81/Orbiter.p":                    []byte{0x10, 0x20, 0x30},
		"games/zx81/Orbiter.png":                  coverPNG,
		"artwork/zx81.png":                        coreArtworkPNG,
	}
	fatFiles := map[string][]byte{
		"u-boot.itb": []byte("fit"),
		"FES/UPLOAD.BIN": []byte("tamago"),
		"fogcast/state/FogCast/rooms/override-me/room.toml":                []byte("id = 'override-me'\ntitle = 'Loose User'\n"),
		"fogcast/state/FogCast/rooms/override-me/main.lua":                 []byte("function draw() end\n"),
		"fogcast/state/FogCast/rooms/.installed/selected.json":             []byte(`{"override-me":{"current":"` + rev + `"}}`),
		"fogcast/state/FogCast/rooms/.installed/" + rev + "/room.toml":     []byte("id = 'override-me'\ntitle = 'Installed User Override'\n"),
		"fogcast/state/FogCast/rooms/.installed/" + rev + "/main.lua":      []byte("function draw() end\n"),
		"fogcast/state/FogCast/themes/hil-amber.toml":                      []byte("name = \"HIL Amber\"\nbackground = \"#1a1004\"\nhighlight = \"#ffb000\"\n"),
		"fogcast/state/FogCast/catalog-cache/thumbnails/" + thumbHandle + "_256x320.png": thumbPNG,
	}

	store := buildTestAssetsDiskStore(t, ext4Files, fatFiles)

	// Rooms discovery and precedence over FESDATA3 and rooms.Examples().
	packs, label, err := ReadStartupRooms(ctx, store)
	if err != nil {
		t.Fatalf("ReadStartupRooms: %v", err)
	}
	if label != LinuxTenfootRoomsDir {
		t.Fatalf("RoomsLabel = %q, want %q", label, LinuxTenfootRoomsDir)
	}
	idx := rooms.NewIndex(rooms.Examples(), packs)
	if p, ok := idx.Find("shared-arcade"); !ok || p.Title != "FESDATA3 Arcade" || p.Err != nil {
		t.Fatalf("shared-arcade = %+v (ok=%v)", p, ok)
	}
	if p, ok := idx.Find("override-me"); !ok || p.Title != "Installed User Override" || p.Err != nil {
		t.Fatalf("override-me = %+v (ok=%v)", p, ok)
	}

	// Themes discovery + restore into tenfoot.App via SetInstalledThemes.
	themes, err := ReadStartupThemes(ctx, store)
	if err != nil {
		t.Fatalf("ReadStartupThemes: %v", err)
	}
	if len(themes) != 2 || themes[0].ID != "fes-shared" || themes[1].ID != "hil-amber" {
		t.Fatalf("themes = %#v", themes)
	}
	app := tenfoot.NewApp(tenfoot.NewClient("http://127.0.0.1:0", nil), 1280, 720, 100)
	app.SetInstalledThemes(themes)
	if err := app.SetPreferenceStore(&ProgramPreferences{data: []byte(`{"theme":"hil-amber"}`)}); err != nil {
		t.Fatalf("SetPreferenceStore: %v", err)
	}
	if snap := app.Snapshot(); snap.Theme.Name != "HIL Amber" {
		t.Fatalf("restored Theme = %q, want %q", snap.Theme.Name, "HIL Amber")
	}

	// Sidecar + FESDATA3 artwork discovery and ProgramBackend presentation routes.
	entries := []ProgramEntry{
		{
			ID: "zx81", Title: "ZX81", System: "zx81",
			Request: packagestore.Request{PackageID: strings.Repeat("1", 64)},
		},
		{
			ID: "orbiter", Title: "Orbiter", System: "zx81",
			Request: packagestore.Request{
				PackageID: strings.Repeat("1", 64),
				Tape:      packagestore.TapeRequest{Path: "fesdata3/games/zx81/Orbiter.p"},
			},
		},
		{
			ID: "noart", Title: "No Art", System: "zx81",
			Request: packagestore.Request{PackageID: strings.Repeat("1", 64)},
		},
	}
	covers, assets, err := ReadStartupArtwork(ctx, store, entries)
	if err != nil {
		t.Fatalf("ReadStartupArtwork: %v", err)
	}
	if covers["orbiter"] != coverHandle || covers["zx81"] != coreArtHandle {
		t.Fatalf("covers = %#v", covers)
	}

	r, _ := mixedMenuTest(t)
	backend, err := NewProgramBackend(r.f.s, entries)
	if err != nil {
		t.Fatalf("NewProgramBackend: %v", err)
	}
	backend.AttachPresentationArtwork(covers, assets)

	reqPres := httptest.NewRequest(http.MethodGet, "http://native.invalid/api/v1/presentation/games/orbiter", nil)
	respPres, err := backend.RoundTrip(reqPres)
	if err != nil || respPres.StatusCode != 200 {
		t.Fatalf("presentation ready: resp=%+v err=%v", respPres, err)
	}
	var pres hostclient.Presentation
	if err := json.NewDecoder(respPres.Body).Decode(&pres); err != nil {
		t.Fatal(err)
	}
	_ = respPres.Body.Close()
	if pres.State != "ready" || pres.Presentation == nil || pres.Presentation.CoverArtworkID != coverHandle {
		t.Fatalf("unexpected presentation payload: %+v", pres)
	}

	reqArt := httptest.NewRequest(http.MethodGet, "http://native.invalid/api/v1/presentation/artwork/"+coverHandle, nil)
	respArt, err := backend.RoundTrip(reqArt)
	if err != nil || respArt.StatusCode != 200 || respArt.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("artwork response = %+v err=%v", respArt, err)
	}
	gotArt, _ := io.ReadAll(respArt.Body)
	_ = respArt.Body.Close()
	if !bytes.Equal(gotArt, coverPNG) {
		t.Fatalf("artwork bytes mismatch len=%d want=%d", len(gotArt), len(coverPNG))
	}

	reqUnconf := httptest.NewRequest(http.MethodGet, "http://native.invalid/api/v1/presentation/games/noart", nil)
	respUnconf, err := backend.RoundTrip(reqUnconf)
	if err != nil || respUnconf.StatusCode != 200 {
		t.Fatalf("presentation unconfigured: %+v err=%v", respUnconf, err)
	}
	_ = respUnconf.Body.Close()

	reqMiss := httptest.NewRequest(http.MethodGet, "http://native.invalid/api/v1/presentation/games/missing", nil)
	respMiss, err := backend.RoundTrip(reqMiss)
	if err != nil || respMiss.StatusCode != 404 {
		t.Fatalf("presentation missing = %+v err=%v", respMiss, err)
	}
	_ = respMiss.Body.Close()

	// Preloaded thumbnail cache + Put/Get/LRU eviction.
	tc, err := LoadStartupThumbCache(ctx, store)
	if err != nil {
		t.Fatalf("LoadStartupThumbCache: %v", err)
	}
	if img, ok := tc.Get(thumbHandle, 256, 320); !ok || img == nil {
		t.Fatal("expected preloaded thumbnail hit in ProgramThumbCache")
	}
	app.SetThumbCache(tc)
}

func TestProgramThumbCacheLRUEvictionAndDownscale(t *testing.T) {
	// 100x100 RGBA is 40,000 bytes; limit 50,000 bytes holds 1 downscaled 50x50 (10,000 bytes) or evicts at 50x50 capacity.
	cache := NewProgramThumbCache(12000)
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("b", 64)
	src := stdimg.NewRGBA(stdimg.Rect(0, 0, 100, 100))

	img1, err := cache.Put(h1, 50, 50, src)
	if err != nil || img1.Bounds().Dx() != 50 || img1.Bounds().Dy() != 50 {
		t.Fatalf("Put h1 = %v, %v", img1, err)
	}
	// 50*50*4 = 10,000 bytes <= 12,000 -> kept.
	if _, ok := cache.Get(h1, 50, 50); !ok {
		t.Fatal("expected h1 hit")
	}
	// Adding h2 (another 10,000 bytes) evicts h1 to stay <= 12,000 bytes.
	if _, err := cache.Put(h2, 50, 50, src); err != nil {
		t.Fatalf("Put h2: %v", err)
	}
	if _, ok := cache.Get(h1, 50, 50); ok {
		t.Fatal("expected h1 evicted on LRU budget overflow")
	}
	if _, ok := cache.Get(h2, 50, 50); !ok {
		t.Fatal("expected h2 retained")
	}
}
