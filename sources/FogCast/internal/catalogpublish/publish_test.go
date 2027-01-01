package catalogpublish

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func buildTestVideoShellAndPart(t *testing.T) ([]byte, corepackage.Inspection, []byte, corepackage.FactoryVideoReference) {
	t.Helper()
	read := func(name string) []byte {
		t.Helper()
		packed, err := os.ReadFile("../../../misteross/expansion/testdata/rom/" + name + ".gz")
		if err != nil {
			t.Fatal(err)
		}
		gr, err := gzip.NewReader(bytes.NewReader(packed))
		if err != nil {
			t.Fatal(err)
		}
		defer gr.Close()
		data, err := io.ReadAll(gr)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	payload, mapping, firmware := read("blank.rbf"), read("map.json"), read("ramp.rom")
	payloadSum, mapSum := sha256.Sum256(payload), sha256.Sum256(mapping)
	payloadSHA := hex.EncodeToString(payloadSum[:])
	manifest, err := os.ReadFile("../../corepackage/testdata/core-bundle-v3/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.simple-game", "fes.computer", "fes.pong", "fes.atari-st",
		"version = \"0.1.0\"", "version = \"0.1.0\"\nsystem = \"atari-st\"",
		"source_size = 1024", fmt.Sprintf("source_size = %d", len(firmware)),
		"\nsize = 12\n", fmt.Sprintf("\nsize = %d\n", len(payload)), "e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1", payloadSHA,
		"\nsize = 72424\n", fmt.Sprintf("\nsize = %d\n", len(mapping)), "6dee28d88fbd574c21abc83e2b2a24ebc5c4685215cfd363ee122f6f01ba33fe", hex.EncodeToString(mapSum[:]),
	).Replace(string(manifest))
	text += "\n[[interfaces]]\nid = \"fes.expansion.atari-st-bus\"\nmajor = 1\nminor = 0\nrequired = false\n\n[[interfaces]]\nid = \"fes.fabric.video.raster-rgb888\"\nmajor = 1\nminor = 0\nrequired = false\n"

	staged, err := corepackage.StageBytes(context.Background(), t.TempDir(), buildTarBytes(t, map[string][]byte{
		"manifest.toml": []byte(text),
		"core.rbf":      payload,
		"rom-map.json":  mapping,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	canonical, err := corepackage.CanonicalArchive(staged.Directory)
	if err != nil {
		t.Fatal(err)
	}
	ins := corepackage.Inspection{PackageID: staged.PackageID, Descriptor: staged.Descriptor}

	asset, err := expansion.NewAsset(expansion.Manifest{
		CartSHA256:     payloadSHA,
		CartSize:       int64(len(payload)),
		Device:         expansion.Device,
		Format:         1,
		Map:            expansion.AtariStVideoMap,
		RecipeSHA256:   strings.Repeat("a", 64),
		Revision:       strings.Repeat("c", 40),
		ShellBuildID:   staged.Descriptor.Build.ID,
		ShellPackageID: staged.PackageID,
		ShellSHA256:    payloadSHA,
		Slot:           expansion.VideoSlot,
		SlotMajor:      1,
	}, payload)
	if err != nil {
		t.Fatal(err)
	}
	var partBuf bytes.Buffer
	if err := asset.Write(&partBuf); err != nil {
		t.Fatal(err)
	}
	partBytes := partBuf.Bytes()
	partSum := sha256.Sum256(partBytes)
	ref := corepackage.FactoryVideoReference{
		Profile:       "direct",
		PartID:        asset.ID,
		ArchivePath:   "video/" + asset.ID + ".tar",
		ArchiveSHA256: hex.EncodeToString(partSum[:]),
		ArchiveSize:   int64(len(partBytes)),
	}
	return canonical, ins, partBytes, ref
}

func buildTarBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	for _, name := range []string{"manifest.toml", "core.rbf", "rom-map.json"} {
		data, present := files[name]
		if !present {
			continue
		}
		h := make([]byte, 512)
		copy(h, name)
		copy(h[100:], "0000644\x00")
		copy(h[108:], "0000000\x00")
		copy(h[116:], "0000000\x00")
		copy(h[124:], fmt.Sprintf("%011o\x00", len(data)))
		copy(h[136:], "00000000000\x00")
		copy(h[148:], "        ")
		h[156] = '0'
		copy(h[257:], "ustar\x00")
		copy(h[263:], "00")
		var sum int
		for _, b := range h {
			sum += int(b)
		}
		copy(h[148:], fmt.Sprintf("%06o\x00 ", sum))
		out.Write(h)
		out.Write(data)
		if rem := len(data) % 512; rem != 0 {
			out.Write(make([]byte, 512-rem))
		}
	}
	out.Write(make([]byte, 1024))
	return out.Bytes()
}

func buildTestSoftwareBundle(t *testing.T, board, version string) (string, []byte) {
	t.Helper()
	files := fstest.MapFS{}
	m := software.Manifest{
		Format:       software.Format,
		Board:        board,
		Architecture: "armv7",
		BaseContract: "fes-base-v1",
		Version:      version,
		Interfaces:   map[string]string{"runtime": "2"},
		Provenance:   map[string]string{"fes": "test"},
	}
	for _, p := range append(append([]string{}, software.RequiredExecutables...), "share/fogcast/assets/test.txt") {
		data := []byte(p)
		h := sha256.Sum256(data)
		mode := uint32(0o444)
		if strings.HasPrefix(p, "bin/") {
			mode = 0o555
		}
		m.Files = append(m.Files, software.File{
			Path:   p,
			SHA256: hex.EncodeToString(h[:]),
			Size:   int64(len(data)),
			Mode:   mode,
		})
		files[p] = &fstest.MapFile{Data: data, Mode: 0o755}
	}
	var buf bytes.Buffer
	if err := software.WriteBundle(&buf, m, files); err != nil {
		t.Fatal(err)
	}
	id, err := m.ID()
	if err != nil {
		t.Fatal(err)
	}
	return id, buf.Bytes()
}

func writeTestRoomDir(t *testing.T, dir, id, title, author, desc string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf("id = %q\ntitle = %q\nauthor = %q\ndescription = %q\nversion = 1\n", id, title, author, desc)
	if err := os.WriteFile(filepath.Join(dir, rooms.ManifestName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.lua"), []byte("function draw(ctx) end\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

type fakeCoreInstaller struct {
	installed []string
	parts     [][]corepackage.FactoryVideoPart
}

func (f *fakeCoreInstaller) InstallAndSelect(_ context.Context, coreID string, _ []byte, ins corepackage.Inspection, vp []corepackage.FactoryVideoPart) error {
	f.installed = append(f.installed, coreID+":"+ins.PackageID)
	f.parts = append(f.parts, vp)
	return nil
}

func TestPublishVerifyAndClientRoundTrip(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	privPath := filepath.Join(work, "keys", "priv.pem")
	pubPath := filepath.Join(work, "keys", "pub.hex")
	keyInfo, err := GenerateKeyPair(privPath, pubPath, false)
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	priv, err := LoadPrivateKey(privPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	pub, err := LoadPublicKey(pubPath)
	if err != nil {
		t.Fatalf("LoadPublicKey(file): %v", err)
	}
	pubFromHex, err := LoadPublicKey(keyInfo.PublicKeyHex)
	if err != nil || !bytes.Equal(pub, pubFromHex) {
		t.Fatalf("LoadPublicKey(hex) mismatch: %v", err)
	}

	artifactsDir := filepath.Join(work, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fcoreBytes, ins, partBytes, _ := buildTestVideoShellAndPart(t)
	fcorePath := filepath.Join(artifactsDir, "atari-st.fcore")
	partPath := filepath.Join(artifactsDir, "atari-st-direct.tar")
	if err := os.WriteFile(fcorePath, fcoreBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partPath, partBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	rbfBytes := []byte("mister-gameboy-raw-rbf-payload")
	rbfPath := filepath.Join(artifactsDir, "Gameboy.rbf")
	if err := os.WriteFile(rbfPath, rbfBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	iconBytes := []byte("png-icon-placeholder")
	previewBytes := []byte("png-preview-placeholder")
	if err := os.WriteFile(filepath.Join(artifactsDir, "icon.png"), iconBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactsDir, "preview.png"), previewBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	roomDirPath := filepath.Join(artifactsDir, "room-dir")
	writeTestRoomDir(t, roomDirPath, "club.dir", "Directory Club", "FES Team", "Exported from dir")
	roomZipSource := filepath.Join(artifactsDir, "room-zip-src")
	writeTestRoomDir(t, roomZipSource, "club.zip", "Archive Club", "FES Team", "Packaged zip")
	roomZipPath := filepath.Join(artifactsDir, "club.zip")
	if err := rooms.Export(roomZipSource, roomZipPath); err != nil {
		t.Fatalf("rooms.Export: %v", err)
	}

	if err := os.WriteFile(filepath.Join(artifactsDir, "amber.toml"), []byte("name = \"Amber CRT\"\nbackground = \"#101010\"\naccent = \"#ffb830\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactsDir, "midnight.json"), []byte(`{"name":"Midnight","background":"#0b1020","accent":"#58a6ff"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	swID, swBytes := buildTestSoftwareBundle(t, "de10_nano", "2.0.0")
	swPath := filepath.Join(artifactsDir, "kit-sw.tar")
	if err := os.WriteFile(swPath, swBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	writeOSImageFixture(t, artifactsDir, "linux", "fes-de10")
	writeOSImageFixture(t, artifactsDir, "fesos", "fes-de25")

	specTOML := fmt.Sprintf(`publisher_id = "org.fes.official"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[cores]]
system = "atari-st"
core_class = "computer"
standing = "tier1"
release_scope = "held-back"
license = "BSD-3-Clause"
icon = "icon.png"
archive = "atari-st.fcore"

  [cores.compatibility]
  platform = %q
  programming_profile = %q

  [cores.media_profile]
  extensions = [".col"]
  requires_media = false
  supports_saves = false
  suggested_folders = ["games/atari-st"]

  [[cores.video_parts]]
  profile = "direct"
  archive = "atari-st-direct.tar"

[[cores]]
core_id = "mister.gameboy"
system = "gb"
label = "Game Boy"
description = "Upstream Game Boy RBF"
core_class = "handheld"
standing = "supported"
version = "2026.6.3"
license = "GPL-2.0-or-later"
upstream_url = "https://github.com/MiSTer-devel/Distribution_MiSTer/raw/main/releases/Gameboy_20260603.rbf"
rbf_file = "Gameboy.rbf"
target_device = "5CSEBA6U23I7"

  [cores.compatibility]
  platform = "de10_nano"
  programming_profile = "mister-gameboy-v1"
  [cores.compatibility.abi]
  id = "fes.application"
  major = 1
  minor = 0
  [[cores.compatibility.required_interfaces]]
  id = "fes.gamepad"
  major = 1
  minor = 0

  [cores.media_profile]
  extensions = [".gb", ".gbc"]
  requires_media = true
  supports_saves = true
  suggested_folders = ["games/Gameboy", "games/gb"]

[[rooms]]
version = "1.0.0"
dir = "room-dir"
preview_images = ["preview.png"]

[[rooms]]
id = "club.zip"
version = "1.0.0"
archive = "club.zip"

[[themes]]
id = "amber"
author = "FES"
version = "1.0.0"
description = "Amber CRT theme"
file = "amber.toml"
preview_images = ["preview.png"]

[[themes]]
id = "midnight"
author = "FES"
version = "1.1.0"
description = "Midnight JSON theme"
file = "midnight.json"

[[kit_software]]
release_notes = "Adds mister-gameboy-v1 bridge"
added_profiles = ["mister-gameboy-v1"]
bundle = "kit-sw.tar"

[[os_images]]
descriptor = "fes-de10.descriptor.json"
payload = "fes-de10.payload"

[[os_images]]
id = "os-de25-fesos"
descriptor = "fes-de25.descriptor.json"
payload = "fes-de25.payload"
`, ins.Descriptor.Target.Platform, ins.Descriptor.Target.ProgrammingProfile)

	specPath := filepath.Join(artifactsDir, "catalog.toml")
	if err := os.WriteFile(specPath, []byte(specTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	feedDir := filepath.Join(work, "feed")
	res, err := Publish(ctx, PublishOptions{
		SpecPath:   specPath,
		OutputDir:  feedDir,
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(res.Index.Cores) != 2 || len(res.Index.Rooms) != 2 || len(res.Index.Themes) != 2 ||
		len(res.Index.KitSoftware) != 1 || len(res.Index.OSImages) != 2 {
		t.Fatalf("unexpected counts: cores=%d rooms=%d themes=%d sw=%d os=%d",
			len(res.Index.Cores), len(res.Index.Rooms), len(res.Index.Themes),
			len(res.Index.KitSoftware), len(res.Index.OSImages))
	}
	if res.Index.Cores[0].ReleaseScope != corecatalog.ReleaseHeldBack || res.Index.Cores[1].ReleaseScope != "" {
		t.Fatalf("release scopes = %q, %q", res.Index.Cores[0].ReleaseScope, res.Index.Cores[1].ReleaseScope)
	}
	if res.Index.KitSoftware[0].ID != swID || res.Index.KitSoftware[0].Version != "2.0.0" {
		t.Fatalf("unexpected software entry: %+v", res.Index.KitSoftware[0])
	}
	if !strings.HasSuffix(res.Index.Themes[0].URL, ".toml") || !strings.HasSuffix(res.Index.Themes[1].URL, ".json") {
		t.Fatalf("theme extensions must be preserved: %s %s", res.Index.Themes[0].URL, res.Index.Themes[1].URL)
	}

	// Verify the raw MiSTer .rbf was NOT copied into blobs/.
	rbfSum := sha256.Sum256(rbfBytes)
	rbfHex := hex.EncodeToString(rbfSum[:])
	if _, err := os.Stat(filepath.Join(feedDir, "blobs", "sha256", rbfHex[:2], rbfHex+".rbf")); !os.IsNotExist(err) {
		t.Fatalf("raw .rbf must not be staged into blobs/, got err=%v", err)
	}

	// Offline verifier check.
	vRes, err := Verify(ctx, VerifyOptions{
		Dir:        feedDir,
		PublicKey:  pub,
		Channel:    "stable",
		CheckBlobs: true,
	})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if vRes.BlobsChecked < 8 {
		t.Fatalf("expected all local blobs checked, got %d", vRes.BlobsChecked)
	}

	// Determinism: publishing a second time produces identical index/sig and reuses all blobs.
	res2, err := Publish(ctx, PublishOptions{
		SpecPath:   specPath,
		OutputDir:  feedDir,
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("Publish(second): %v", err)
	}
	if res2.IndexSHA256 != res.IndexSHA256 || res2.SignatureBase64 != res.SignatureBase64 {
		t.Fatal("second publish did not produce byte-identical output")
	}
	if res2.BlobsWritten != 0 || res2.BlobsReused == 0 {
		t.Fatalf("expected all blobs reused, got written=%d reused=%d", res2.BlobsWritten, res2.BlobsReused)
	}

	// Real RemoteClient + catalogmanager round-trip from the published directory.
	client := &corecatalog.RemoteClient{CacheDir: filepath.Join(work, "cache")}
	src := corecatalog.Source{
		ID:        "org.fes.official",
		Label:     "FES Official",
		BaseURL:   feedDir,
		Channel:   "stable",
		PublicKey: pub,
		Official:  true,
		Enabled:   true,
	}
	fetchedIdx, fromCache, err := client.FetchIndex(ctx, src)
	if err != nil || fromCache {
		t.Fatalf("RemoteClient.FetchIndex: err=%v fromCache=%v", err, fromCache)
	}
	// Cores sorted by core_id: "fes.atari-st" before "mister.gameboy".
	videoEntry := fetchedIdx.Cores[0]
	canonical, gotIns, err := client.FetchAndWrapCore(ctx, src, videoEntry, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("FetchAndWrapCore: %v", err)
	}
	parts, err := client.FetchAndAdmitVideoParts(ctx, src, videoEntry, canonical, t.TempDir(), nil)
	if err != nil || len(parts) != 1 {
		t.Fatalf("FetchAndAdmitVideoParts: parts=%d err=%v", len(parts), err)
	}

	roomsDir := filepath.Join(work, "installed-rooms")
	themesDir := filepath.Join(work, "installed-themes")
	installer := &fakeCoreInstaller{}
	mgr, err := catalogmanager.New(catalogmanager.Config{
		Remote:    client,
		Sources:   []corecatalog.Source{src},
		WorkDir:   filepath.Join(work, "mgr-work"),
		RoomsDir:  roomsDir,
		ThemesDir: themesDir,
		Cores:     installer,
	})
	if err != nil {
		t.Fatalf("catalogmanager.New: %v", err)
	}
	defer mgr.Close()

	mgr.RefreshSources(ctx)
	waitJob := func(jobID string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			snap, ok := mgr.Job(jobID)
			if !ok {
				t.Fatalf("missing job %s", jobID)
			}
			switch snap.Phase {
			case catalogmanager.PhaseReady:
				return
			case catalogmanager.PhaseFailed, catalogmanager.PhaseCanceled:
				t.Fatalf("job %s ended in %s: %s", jobID, snap.Phase, snap.Error)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for job %s", jobID)
	}

	roomJob, err := mgr.EnqueueRoom("org.fes.official", fetchedIdx.Rooms[0])
	if err != nil {
		t.Fatalf("EnqueueRoom: %v", err)
	}
	waitJob(roomJob.ID)

	// Ensure both TOML and JSON themes install properly through catalogmanager.
	for _, th := range fetchedIdx.Themes {
		job, err := mgr.EnqueueTheme("org.fes.official", th)
		if err != nil {
			t.Fatalf("EnqueueTheme(%s): %v", th.ID, err)
		}
		waitJob(job.ID)
	}
	_ = gotIns
}

func TestPublishBlobURLPrefixKeepsVideoPartPathsRelative(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	fcoreBytes, ins, partBytes, _ := buildTestVideoShellAndPart(t)
	if err := os.WriteFile(filepath.Join(work, "atari-st.fcore"), fcoreBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "atari-st-direct.tar"), partBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	spec := Spec{
		PublisherID: "org.fes.official",
		Channel:     "nightly",
		PublishedAt: "2026-12-01T00:00:00Z",
		Cores: []CoreSpec{{
			System:    "atari-st",
			CoreClass: "computer",
			Standing:  "tier1",
			License:   "BSD-3-Clause",
			Archive:   "atari-st.fcore",
			Compatibility: CompatibilitySpec{
				Platform:           ins.Descriptor.Target.Platform,
				ProgrammingProfile: ins.Descriptor.Target.ProgrammingProfile,
			},
			VideoParts: []VideoPartSpec{{Profile: "direct", Archive: "atari-st-direct.tar"}},
		}},
	}
	specData, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(work, "catalog.json")
	if err := os.WriteFile(specPath, specData, 0o644); err != nil {
		t.Fatal(err)
	}

	feedDir := filepath.Join(work, "feed")
	res, err := Publish(ctx, PublishOptions{
		SpecPath:      specPath,
		OutputDir:     feedDir,
		PrivateKey:    priv,
		BlobURLPrefix: "https://cdn.fes-system.org/",
	})
	if err != nil {
		t.Fatalf("Publish(json + prefix): %v", err)
	}
	art := res.Index.Cores[0].Artifact
	if !strings.HasPrefix(art.URL, "https://cdn.fes-system.org/blobs/sha256/") {
		t.Fatalf("expected prefixed URL, got %q", art.URL)
	}
	if len(art.VideoParts) != 1 || strings.HasPrefix(art.VideoParts[0].ArchivePath, "https://") {
		t.Fatalf("video part ArchivePath must remain relative, got %+v", art.VideoParts)
	}
	// Verify still checks the relative video part blob locally.
	vRes, err := Verify(ctx, VerifyOptions{
		Dir:        feedDir,
		PublicKey:  priv.Public().(ed25519.PublicKey),
		Channel:    "nightly",
		CheckBlobs: true,
	})
	if err != nil || vRes.BlobsChecked != 1 {
		t.Fatalf("Verify: res=%+v err=%v", vRes, err)
	}
}

func TestPublishNegativeRejections(t *testing.T) {
	ctx := context.Background()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)

	fcoreBytes, ins, partBytes, _ := buildTestVideoShellAndPart(t)

	writeSpecAndPublish := func(t *testing.T, work string, specBody string, ext string, prefix string) error {
		t.Helper()
		p := filepath.Join(work, "spec"+ext)
		if err := os.WriteFile(p, []byte(specBody), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Publish(ctx, PublishOptions{
			SpecPath:      p,
			OutputDir:     filepath.Join(work, "out"),
			PrivateKey:    priv,
			BlobURLPrefix: prefix,
		})
		return err
	}

	t.Run("unknown toml field", func(t *testing.T) {
		work := t.TempDir()
		err := writeSpecAndPublish(t, work, "publisher_id = \"org.fes.test\"\nchannel = \"stable\"\nunknown_key = true\n", ".toml", "")
		if err == nil {
			t.Fatal("expected error for unknown TOML field")
		}
	})

	t.Run("unknown json field", func(t *testing.T) {
		work := t.TempDir()
		err := writeSpecAndPublish(t, work, `{"publisher_id":"org.fes.test","channel":"stable","bogus":1}`, ".json", "")
		if err == nil {
			t.Fatal("expected error for unknown JSON field")
		}
	})

	t.Run("invalid blob url prefix", func(t *testing.T) {
		work := t.TempDir()
		err := writeSpecAndPublish(t, work, "publisher_id = \"org.fes.test\"\nchannel = \"stable\"\n", ".toml", "http://insecure.example.com")
		if err == nil {
			t.Fatal("expected error for non-https blob_url_prefix")
		}
	})

	t.Run("fcore descriptor mismatch", func(t *testing.T) {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "c.fcore"), fcoreBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		spec := fmt.Sprintf(`publisher_id = "org.fes.test"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[cores]]
core_id = "fes.wrong"
system = "atari-st"
core_class = "computer"
standing = "tier1"
license = "BSD"
archive = "c.fcore"
[cores.compatibility]
platform = %q
programming_profile = %q
`, ins.Descriptor.Target.Platform, ins.Descriptor.Target.ProgrammingProfile)
		if err := writeSpecAndPublish(t, work, spec, ".toml", ""); err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("expected descriptor mismatch error, got %v", err)
		}
	})

	t.Run("tampered video part rejected", func(t *testing.T) {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "c.fcore"), fcoreBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		corrupt := append([]byte(nil), partBytes...)
		corrupt[len(corrupt)-1] ^= 0xff
		if err := os.WriteFile(filepath.Join(work, "bad.tar"), corrupt, 0o644); err != nil {
			t.Fatal(err)
		}
		spec := fmt.Sprintf(`publisher_id = "org.fes.test"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[cores]]
system = "atari-st"
core_class = "computer"
standing = "tier1"
license = "BSD"
archive = "c.fcore"
[cores.compatibility]
platform = %q
programming_profile = %q
[[cores.video_parts]]
profile = "direct"
archive = "bad.tar"
`, ins.Descriptor.Target.Platform, ins.Descriptor.Target.ProgrammingProfile)
		if err := writeSpecAndPublish(t, work, spec, ".toml", ""); err == nil {
			t.Fatal("expected corrupt video part error")
		}
	})

	t.Run("rbf sha mismatch rejected", func(t *testing.T) {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "core.rbf"), []byte("rbf-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := fmt.Sprintf(`publisher_id = "org.fes.test"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[cores]]
core_id = "mister.gameboy"
system = "gb"
label = "Game Boy"
core_class = "handheld"
standing = "supported"
version = "1.0.0"
license = "GPL-2.0"
upstream_url = "https://example.com/gb.rbf"
rbf_file = "core.rbf"
rbf_sha256 = %q
target_device = "5CSEBA6U23I7"
[cores.compatibility]
platform = "de10_nano"
programming_profile = "mister-gameboy-v1"
[cores.compatibility.abi]
id = "fes.application"
major = 1
minor = 0
`, strings.Repeat("b", 64))
		if err := writeSpecAndPublish(t, work, spec, ".toml", ""); err == nil || !strings.Contains(err.Error(), "rbf_sha256") {
			t.Fatalf("expected rbf_sha256 mismatch error, got %v", err)
		}
	})

	t.Run("room id mismatch rejected", func(t *testing.T) {
		work := t.TempDir()
		writeTestRoomDir(t, filepath.Join(work, "rdir"), "actual.id", "Actual", "FES", "desc")
		spec := `publisher_id = "org.fes.test"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[rooms]]
id = "different.id"
version = "1.0.0"
dir = "rdir"
`
		if err := writeSpecAndPublish(t, work, spec, ".toml", ""); err == nil {
			t.Fatal("expected room id mismatch error")
		}
	})

	t.Run("invalid theme syntax rejected", func(t *testing.T) {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "bad.toml"), []byte("background = \"not-a-color\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := `publisher_id = "org.fes.test"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[themes]]
id = "bad"
title = "Bad"
author = "FES"
version = "1.0.0"
file = "bad.toml"
`
		if err := writeSpecAndPublish(t, work, spec, ".toml", ""); err == nil {
			t.Fatal("expected invalid theme error")
		}
	})

	t.Run("verify rejects tampered index, sig, and symlink", func(t *testing.T) {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "ok.toml"), []byte("name = \"OK\"\naccent = \"#ffb830\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		spec := `publisher_id = "org.fes.test"
channel = "stable"
published_at = "2026-12-01T00:00:00Z"

[[themes]]
id = "ok"
author = "FES"
version = "1.0.0"
file = "ok.toml"
`
		feedDir := filepath.Join(work, "feed")
		specPath := filepath.Join(work, "spec.toml")
		if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Publish(ctx, PublishOptions{SpecPath: specPath, OutputDir: feedDir, PrivateKey: priv}); err != nil {
			t.Fatal(err)
		}

		// Tamper signature.
		sigPath := filepath.Join(feedDir, "index.json.sig")
		origSig, err := os.ReadFile(sigPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sigPath, []byte("AAAA"+string(origSig[4:])), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub}); err == nil {
			t.Fatal("expected tampered signature error")
		}
		if err := os.WriteFile(sigPath, origSig, 0o644); err != nil {
			t.Fatal(err)
		}

		// Non-canonical JSON fails Verify even if signed manually.
		idxPath := filepath.Join(feedDir, "index.json")
		rawIdx, err := os.ReadFile(idxPath)
		if err != nil {
			t.Fatal(err)
		}
		pretty := append([]byte(" "), rawIdx...)
		if err := os.WriteFile(idxPath, pretty, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub}); err == nil {
			t.Fatal("expected non-canonical index error")
		}
		if err := os.WriteFile(idxPath, rawIdx, 0o644); err != nil {
			t.Fatal(err)
		}

		// Symlink check inside Verify.
		v, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub, CheckBlobs: true})
		if err != nil {
			t.Fatalf("Verify clean: %v", err)
		}
		blobPath := filepath.Join(feedDir, filepath.FromSlash(v.Index.Themes[0].URL))
		realCopy := filepath.Join(work, "outside.toml")
		data, _ := os.ReadFile(blobPath)
		if err := os.WriteFile(realCopy, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(blobPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realCopy, blobPath); err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub, CheckBlobs: true}); err == nil {
			t.Fatal("expected symlink blob to be rejected")
		}
	})
}

func TestGenerateKeyPairRejectsSameOrSymlinkedPaths(t *testing.T) {
	work := t.TempDir()
	priv := filepath.Join(work, "keys", "publisher.pem")
	if _, err := GenerateKeyPair(priv, priv, false); err == nil {
		t.Fatal("expected error when private and public paths are identical")
	}

	aliasDir := filepath.Join(work, "keys-alias")
	if err := os.MkdirAll(filepath.Join(work, "keys"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(work, "keys"), aliasDir); err != nil {
		t.Fatal(err)
	}
	aliasPub := filepath.Join(aliasDir, "publisher.pem")
	if _, err := GenerateKeyPair(priv, aliasPub, true); err == nil {
		t.Fatal("expected error when private and public paths alias through symlink")
	}
	if _, err := os.Lstat(priv); !os.IsNotExist(err) {
		t.Fatalf("must not write anything on aliased key error, got err=%v", err)
	}
}

func TestPublishGenerationSwapAndNonSymlinkRejection(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)

	if err := os.WriteFile(filepath.Join(work, "amber.toml"), []byte("name = \"Amber\"\naccent = \"#ffb830\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(work, "spec.toml")
	if err := os.WriteFile(specPath, []byte(`publisher_id = "org.fes.test"
channel = "stable"

[[themes]]
id = "amber"
author = "FES"
version = "1.0.0"
file = "amber.toml"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	feedDir := filepath.Join(work, "feed")
	res1, err := Publish(ctx, PublishOptions{
		SpecPath:    specPath,
		OutputDir:   feedDir,
		PrivateKey:  priv,
		PublishedAt: "2026-12-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("Publish(gen1): %v", err)
	}
	target1, err := os.Readlink(feedDir)
	if err != nil {
		t.Fatalf("expected %s to be a generation symlink: %v", feedDir, err)
	}

	res2, err := Publish(ctx, PublishOptions{
		SpecPath:    specPath,
		OutputDir:   feedDir,
		PrivateKey:  priv,
		PublishedAt: "2026-12-01T01:00:00Z",
	})
	if err != nil {
		t.Fatalf("Publish(gen2): %v", err)
	}
	target2, err := os.Readlink(feedDir)
	if err != nil {
		t.Fatalf("Readlink(gen2): %v", err)
	}
	if target1 == target2 || res2.BlobsWritten != 0 || res2.BlobsReused != 1 {
		t.Fatalf("expected atomic generation swap reusing blob: target1=%q target2=%q written=%d reused=%d",
			target1, target2, res2.BlobsWritten, res2.BlobsReused)
	}
	if _, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub, Channel: "stable", CheckBlobs: true}); err != nil {
		t.Fatalf("Verify after generation swap: %v", err)
	}

	plainDir := filepath.Join(work, "plain-dir")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(ctx, PublishOptions{
		SpecPath:    specPath,
		OutputDir:   plainDir,
		PrivateKey:  priv,
		PublishedAt: "2026-12-01T00:00:00Z",
	}); err == nil || !strings.Contains(err.Error(), "non-symlink") {
		t.Fatalf("expected non-symlink output error, got %v", err)
	}
	_ = res1
}

func TestVerifyRejectsAliasedURLWithConflictingMetadata(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)

	blobData := []byte("name = \"A\"\n")
	sum := sha256.Sum256(blobData)
	shaHex := hex.EncodeToString(sum[:])
	relURL := "blobs/sha256/" + shaHex[:2] + "/" + shaHex + ".toml"

	feedDir := filepath.Join(work, "feed")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(feedDir, filepath.FromSlash(relURL))), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDir, filepath.FromSlash(relURL)), blobData, 0o644); err != nil {
		t.Fatal(err)
	}

	idx := corecatalog.IndexV2{
		SchemaVersion: corecatalog.SchemaVersionV2,
		PublisherID:   "org.fes.test",
		Channel:       "stable",
		PublishedAt:   "2026-12-01T00:00:00Z",
		Cores:         []corecatalog.CoreV2{},
		Rooms:         []corecatalog.RoomV2{},
		Themes: []corecatalog.ThemeV2{
			{
				ID:       "theme-a",
				Title:    "Theme A",
				Author:   "FES",
				Version:  "1.0.0",
				MinUIAPI: 1,
				URL:      relURL,
				SHA256:   shaHex,
				Size:     int64(len(blobData)),
			},
			{
				ID:       "theme-b",
				Title:    "Theme B",
				Author:   "FES",
				Version:  "1.0.0",
				MinUIAPI: 1,
				URL:      relURL,
				SHA256:   strings.Repeat("0", 64),
				Size:     int64(len(blobData)),
			},
		},
		KitSoftware: []corecatalog.SoftwareV2{},
		OSImages:    []corecatalog.OSImageV2{},
	}
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := corecatalog.CanonicalizeIndexV2(raw)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := corecatalog.SignIndexV2(canonical, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDir, "index.json"), canonical, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDir, "index.json.sig"), []byte(sig+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub, CheckBlobs: true}); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("expected conflicting metadata error on aliased URL, got %v", err)
	}
}

func TestPublishKeepsPriorBlobsAndSerializesConcurrentRuns(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)

	if err := os.WriteFile(filepath.Join(work, "a.toml"), []byte("name = \"A\"\naccent = \"#ffb830\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "b.toml"), []byte("name = \"B\"\naccent = \"#58a6ff\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	specA := filepath.Join(work, "spec-a.toml")
	if err := os.WriteFile(specA, []byte(`publisher_id = "org.fes.test"
channel = "stable"

[[themes]]
id = "theme-a"
author = "FES"
version = "1.0.0"
file = "a.toml"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	specB := filepath.Join(work, "spec-b.toml")
	if err := os.WriteFile(specB, []byte(`publisher_id = "org.fes.test"
channel = "stable"

[[themes]]
id = "theme-b"
author = "FES"
version = "1.0.0"
file = "b.toml"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	feedDir := filepath.Join(work, "feed")
	resA, err := Publish(ctx, PublishOptions{
		SpecPath:    specA,
		OutputDir:   feedDir,
		PrivateKey:  priv,
		PublishedAt: "2026-12-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("Publish(A): %v", err)
	}
	oldTheme := resA.Index.Themes[0]

	if _, err := Publish(ctx, PublishOptions{
		SpecPath:    specB,
		OutputDir:   feedDir,
		PrivateKey:  priv,
		PublishedAt: "2026-12-01T01:00:00Z",
	}); err != nil {
		t.Fatalf("Publish(B): %v", err)
	}

	client := &corecatalog.RemoteClient{CacheDir: filepath.Join(work, "cache")}
	dst := filepath.Join(work, "downloaded-old.toml")
	if err := client.DownloadBlob(ctx, feedDir, oldTheme.URL, oldTheme.SHA256, oldTheme.Size, dst, nil); err != nil {
		t.Fatalf("expected prior-generation blob %s to remain reachable: %v", oldTheme.URL, err)
	}

	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		ts := fmt.Sprintf("2026-12-01T02:0%d:00Z", i)
		spec := specA
		if i%2 == 1 {
			spec = specB
		}
		go func(specPath, publishedAt string) {
			_, err := Publish(ctx, PublishOptions{
				SpecPath:    specPath,
				OutputDir:   feedDir,
				PrivateKey:  priv,
				PublishedAt: publishedAt,
			})
			errs <- err
		}(spec, ts)
	}
	for i := 0; i < 4; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Publish: %v", err)
		}
	}
	if _, err := Verify(ctx, VerifyOptions{Dir: feedDir, PublicKey: pub, Channel: "stable", CheckBlobs: true}); err != nil {
		t.Fatalf("Verify after concurrent publishes: %v", err)
	}
}

func TestGenerateKeyPairConcurrentNoForceMatchesPair(t *testing.T) {
	work := t.TempDir()
	privPath := filepath.Join(work, "keys", "publisher.pem")
	pubPath := filepath.Join(work, "keys", "publisher.pub")

	const workers = 8
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			_, err := GenerateKeyPair(privPath, pubPath, false)
			errs <- err
		}()
	}

	successes := 0
	for i := 0; i < workers; i++ {
		if err := <-errs; err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly 1 concurrent keygen success without --force, got %d", successes)
	}
	priv, err := LoadPrivateKey(privPath)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	pub, err := LoadPublicKey(pubPath)
	if err != nil {
		t.Fatalf("LoadPublicKey: %v", err)
	}
	if !priv.Public().(ed25519.PublicKey).Equal(pub) {
		t.Fatal("private and public keys do not match after concurrent keygen")
	}
}

func TestPublishAcceptsFCoreWithoutManifestSystemWhenSpecDeclaresIt(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	privPath := filepath.Join(work, "priv.pem")
	pubPath := filepath.Join(work, "pub.hex")
	if _, err := GenerateKeyPair(privPath, pubPath, false); err != nil {
		t.Fatal(err)
	}
	priv, err := LoadPrivateKey(privPath)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte("sealed-zx81-payload")
	payloadSum := sha256.Sum256(payload)
	payloadHex := hex.EncodeToString(payloadSum[:])
	recipeSum := sha256.Sum256([]byte("fes.zx81"))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          "fes.zx81",
			Name:        "ZX81",
			Description: "Sealed DE25 ZX81 omitting core.system per runtime contract",
			Version:     "2.0.0",
		},
		Target: corepackage.Target{
			Platform:           "de25_nano",
			Device:             "A5EB013BB23BE4SCS",
			ProgrammingProfile: "de25-linux-computer-v1",
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: payloadHex},
		ABI:     corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           payloadHex[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     strings.Repeat("a", 40),
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	fcoreBytes, ins, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(work, "artifacts")
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifacts, "zx81.fcore"), fcoreBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	specMissingSystem := filepath.Join(work, "spec-missing.toml")
	if err := os.WriteFile(specMissingSystem, []byte(`publisher_id = "org.fes.official"
channel = "stable"

[[cores]]
core_class = "computer"
standing = "tier1"
license = "GPL-2.0-or-later"
archive = "artifacts/zx81.fcore"

  [cores.compatibility]
  platform = "de25_nano"
  programming_profile = "de25-linux-computer-v1"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(ctx, PublishOptions{
		SpecPath:   specMissingSystem,
		BaseDir:    work,
		OutputDir:  filepath.Join(work, "feed-missing"),
		PrivateKey: priv,
	}); err == nil {
		t.Fatal("expected publish to fail when both spec and fcore omit system")
	}

	specWithSystem := filepath.Join(work, "spec-valid.toml")
	if err := os.WriteFile(specWithSystem, []byte(`publisher_id = "org.fes.official"
channel = "stable"

[[cores]]
system = "zx81"
core_class = "computer"
standing = "tier1"
license = "GPL-2.0-or-later"
archive = "artifacts/zx81.fcore"

  [cores.compatibility]
  platform = "de25_nano"
  programming_profile = "de25-linux-computer-v1"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Publish(ctx, PublishOptions{
		SpecPath:   specWithSystem,
		BaseDir:    work,
		OutputDir:  filepath.Join(work, "feed-valid"),
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("Publish with spec system on core.system-less fcore: %v", err)
	}
	if len(res.Index.Cores) != 1 || res.Index.Cores[0].System != "zx81" || res.Index.Cores[0].Artifact.PackageID != ins.PackageID {
		t.Fatalf("unexpected published core: %+v", res.Index.Cores)
	}
}
