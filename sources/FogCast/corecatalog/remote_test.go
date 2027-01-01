package corecatalog

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func buildRemoteTestFCore(t *testing.T, coreID string, payload []byte) ([]byte, corepackage.Inspection, string) {
	t.Helper()
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	recipeSum := sha256.Sum256([]byte(coreID))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          coreID,
			Name:        "Pong",
			Description: "Remote test core",
			Version:     "1.0.0",
			System:      "pong",
		},
		Target: corepackage.Target{
			Platform:           "de10_nano",
			Device:             "5CSEBA6U23I7",
			ProgrammingProfile: "fes-gp-v1",
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hexSum},
		ABI:     corepackage.Contract{ID: "fes.application", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           hexSum[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     "0123456789abcdef0123456789abcdef01234567",
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	archive, ins, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	archSum := sha256.Sum256(archive)
	return archive, ins, hex.EncodeToString(archSum[:])
}

func TestRemoteFetchIndexCacheAndTamperRejection(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := sampleIndexV2JSON(t)
	sig, err := SignIndexV2(raw, priv)
	if err != nil {
		t.Fatal(err)
	}

	var mode atomic.Int32 // 0 = ok, 1 = offline/503, 2 = tampered
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case 2:
			if r.URL.Path == "/index.json" {
				_, _ = w.Write(bytes.Replace(raw, []byte(`"Game Boy"`), []byte(`"Tampered"`), 1))
				return
			}
		}
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(raw)
		case "/index.json.sig":
			_, _ = w.Write([]byte(sig))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	client := &RemoteClient{HTTPClient: srv.Client(), CacheDir: cacheDir}
	src := Source{ID: "official", Label: "FES", BaseURL: srv.URL, Channel: "stable", PublicKey: pub, Official: true, Enabled: true}

	idx, fromCache, err := client.FetchIndex(context.Background(), src)
	if err != nil || fromCache || len(idx.Cores) != 4 {
		t.Fatalf("FetchIndex(online) = %v, fromCache=%v, cores=%d", err, fromCache, len(idx.Cores))
	}

	// Transport/503 error falls back cleanly to re-verified cache.
	mode.Store(1)
	idx, fromCache, err = client.FetchIndex(context.Background(), src)
	if err != nil || !fromCache || len(idx.Cores) != 4 {
		t.Fatalf("FetchIndex(offline fallback) = %v, fromCache=%v", err, fromCache)
	}

	// Signature failure MUST NOT silently fall back to cache.
	mode.Store(2)
	_, _, err = client.FetchIndex(context.Background(), src)
	if !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("FetchIndex(tampered) = %v, want ErrSignatureInvalid", err)
	}

	// Local mirror directory fetch works identically.
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "index.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "index.json.sig"), []byte(sig), 0o600); err != nil {
		t.Fatal(err)
	}
	localSrc := Source{ID: "usb", Label: "USB", BaseURL: localDir, Channel: "stable", PublicKey: pub, Enabled: true}
	idx, fromCache, err = (&RemoteClient{}).FetchIndex(context.Background(), localSrc)
	if err != nil || fromCache || len(idx.Cores) != 4 {
		t.Fatalf("FetchIndex(local dir) = %v, fromCache=%v", err, fromCache)
	}
}

func TestRemoteFetchIndexSurvivesCacheWriteFailure(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := sampleIndexV2JSON(t)
	sig, err := SignIndexV2(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(raw)
		case "/index.json.sig":
			_, _ = w.Write([]byte(sig))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(cachePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := Source{ID: "official", BaseURL: srv.URL, Channel: "stable", PublicKey: pub}
	idx, fromCache, err := (&RemoteClient{HTTPClient: srv.Client(), CacheDir: cachePath}).FetchIndex(context.Background(), src)
	if err != nil || fromCache || len(idx.Cores) != 4 {
		t.Fatalf("FetchIndex(cache write failure) = %v, fromCache=%v, cores=%d", err, fromCache, len(idx.Cores))
	}
}

func TestRemoteBlobUsesUnboundedClientWhileIndexKeepsTimeout(t *testing.T) {
	blob := []byte("slow artifact body")
	sum := sha256.Sum256(blob)
	var indexRequests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blobs/slow.bin":
			_, _ = w.Write(blob[:5])
			w.(http.Flusher).Flush()
			time.Sleep(250 * time.Millisecond)
			_, _ = w.Write(blob[5:])
		case "/index.json":
			indexRequests.Add(1)
			time.Sleep(500 * time.Millisecond)
			_, _ = w.Write([]byte("{}"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	metadataClient := *srv.Client()
	metadataClient.Timeout = 100 * time.Millisecond
	blobClient := metadataClient
	blobClient.Timeout = 0
	client := &RemoteClient{HTTPClient: &metadataClient, BlobHTTPClient: &blobClient}

	dest := filepath.Join(t.TempDir(), "slow.bin")
	start := time.Now()
	if err := client.DownloadBlob(context.Background(), srv.URL, "blobs/slow.bin", hex.EncodeToString(sum[:]), int64(len(blob)), dest, nil); err != nil {
		t.Fatalf("DownloadBlob(slow body): %v", err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("DownloadBlob completed before delayed body arrived: %v", elapsed)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, blob) {
		t.Fatalf("downloaded blob mismatch: err=%v, got=%q", err, got)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	_, _, err = client.FetchIndex(context.Background(), Source{ID: "official", BaseURL: srv.URL, PublicKey: pub})
	if err == nil {
		t.Fatal("FetchIndex(stalled index) succeeded")
	}
	if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
		t.Fatalf("FetchIndex exceeded short metadata timeout: %v", elapsed)
	}
	if indexRequests.Load() != 1 {
		t.Fatalf("stalled index requests = %d, want 1", indexRequests.Load())
	}
}

func TestDownloadBlobRangeResumeAndFallback(t *testing.T) {
	blob := bytes.Repeat([]byte("0123456789abcdef"), 512)
	sum := sha256.Sum256(blob)
	hexSum := hex.EncodeToString(sum[:])

	var force200 atomic.Bool
	var sawRange atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") && !force200.Load() {
			sawRange.Store(true)
			offStr := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
			off, err := strconv.Atoi(offStr)
			if err != nil || off < 0 || off >= len(blob) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(blob)-1, len(blob)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(blob[off:])
			return
		}
		_, _ = w.Write(blob)
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client()}
	dest := filepath.Join(t.TempDir(), "blob.bin")
	// Seed partial download with exact first 1000 bytes.
	if err := os.WriteFile(dest+".part", blob[:1000], 0o600); err != nil {
		t.Fatal(err)
	}
	var lastProgress int64
	err := client.DownloadBlob(context.Background(), srv.URL, "blobs/blob.bin", hexSum, int64(len(blob)), dest, func(d, tot int64) {
		lastProgress = d
	})
	if err != nil {
		t.Fatalf("DownloadBlob(resume): %v", err)
	}
	if !sawRange.Load() || lastProgress != int64(len(blob)) {
		t.Fatalf("sawRange=%v, lastProgress=%d", sawRange.Load(), lastProgress)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, blob) {
		t.Fatalf("downloaded bytes mismatch: err=%v, len=%d", err, len(got))
	}

	// Server ignoring Range (200 OK) restarts cleanly from offset 0.
	force200.Store(true)
	dest2 := filepath.Join(t.TempDir(), "blob2.bin")
	if err := os.WriteFile(dest2+".part", []byte("stale-partial-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := client.DownloadBlob(context.Background(), srv.URL, "blobs/blob.bin", hexSum, int64(len(blob)), dest2, nil); err != nil {
		t.Fatalf("DownloadBlob(200 restart): %v", err)
	}
	got2, err := os.ReadFile(dest2)
	if err != nil || !bytes.Equal(got2, blob) {
		t.Fatalf("restarted blob mismatch: err=%v", err)
	}
}

func TestFetchAndWrapCoreAndPruneCache(t *testing.T) {
	fcoreBytes, fcoreIns, fcoreArchiveSHA := buildRemoteTestFCore(t, "fes.pong", []byte("pong-rbf"))
	rbf := bytes.Repeat([]byte{0xaa, 0x55, 0x11, 0x22}, 128)
	rbfSum := sha256.Sum256(rbf)
	rbfSHA := hex.EncodeToString(rbfSum[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blobs/pong.fcore":
			_, _ = w.Write(fcoreBytes)
		case "/mirror/Gameboy.rbf":
			_, _ = w.Write(rbf)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client()}
	src := Source{ID: "official", BaseURL: srv.URL}

	// 1. Sealed .fcore fetch & verification.
	fcoreEntry := CoreV2{
		CoreID:  "fes.pong",
		System:  "pong",
		Label:   "Pong",
		Version: "1.0.0",
		Artifact: ArtifactV2{
			Kind:      ArtifactFCore,
			URL:       "blobs/pong.fcore",
			SHA256:    fcoreArchiveSHA,
			Size:      int64(len(fcoreBytes)),
			PackageID: fcoreIns.PackageID,
		},
	}
	gotArchive, gotIns, err := client.FetchAndWrapCore(context.Background(), src, fcoreEntry, t.TempDir(), nil)
	if err != nil || gotIns.PackageID != fcoreIns.PackageID || !bytes.Equal(gotArchive, fcoreBytes) {
		t.Fatalf("FetchAndWrapCore(fcore) = %v, %v", gotIns.PackageID, err)
	}

	// 2. MiSTer RBF recipe with primary 404 falling back to mirror URL.
	rbfEntry := CoreV2{
		CoreID:      "mister.gameboy",
		System:      "gb",
		FamilyID:    "gb",
		Label:       "MiSTer Game Boy",
		Description: "Upstream GB",
		CoreClass:   ClassHandheld,
		Origin:      OriginMiSTerRBF,
		Standing:    StandingSupported,
		Version:     "2026.6.3",
		License:     "GPL-2.0-or-later",
		Compatibility: CompatibilityV2{
			Platform:           "de10_nano",
			ProgrammingProfile: "mister-gameboy-v1",
			ABI:                ABIContract{ID: "fes.application", Major: 1, Minor: 0},
			RequiredInterfaces: []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
		},
		Artifact: ArtifactV2{
			Kind:            ArtifactMiSTerRBFRecipe,
			UpstreamURL:     srv.URL + "/missing/Gameboy.rbf",
			MirrorURLs:      []string{srv.URL + "/mirror/Gameboy.rbf"},
			RBFSHA256:       rbfSHA,
			RBFSize:         int64(len(rbf)),
			TargetDevice:    "5CSEBA6U23I7",
			BuildRepository: "https://github.com/MiSTer-devel/Gameboy_MiSTer",
			BuildRevision:   "fcc79c8772bb5d29996f6ebf6947b1809acd4732",
			Toolchain:       "upstream published RBF 2026.6.3",
		},
	}
	wrapped, wrappedIns, err := client.FetchAndWrapCore(context.Background(), src, rbfEntry, t.TempDir(), nil)
	if err != nil || wrappedIns.Descriptor.Core.ID != "mister.gameboy" || len(wrapped) == 0 {
		t.Fatalf("FetchAndWrapCore(mister-rbf-recipe) = %v, %+v", err, wrappedIns)
	}

	// 3. PruneCache evicts oldest files first.
	cacheDir := t.TempDir()
	blobsDir := filepath.Join(cacheDir, "blobs")
	thumbsDir := filepath.Join(cacheDir, "thumbnails")
	_ = os.MkdirAll(blobsDir, 0o755)
	_ = os.MkdirAll(thumbsDir, 0o755)
	oldFile := filepath.Join(blobsDir, "old.bin")
	newFile := filepath.Join(thumbsDir, "new.png")
	_ = os.WriteFile(oldFile, bytes.Repeat([]byte{1}, 100), 0o600)
	_ = os.WriteFile(newFile, bytes.Repeat([]byte{2}, 60), 0o600)
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(oldFile, past, past)

	reclaimed, err := PruneCache(cacheDir, 80)
	if err != nil || reclaimed != 100 {
		t.Fatalf("PruneCache = %d, %v", reclaimed, err)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatal("expected oldFile to be pruned")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected newFile to remain: %v", err)
	}
	// Ensure json import stays used if sampleIndexV2JSON changes.
	_ = json.Valid
}

func TestRemoteClientRejectsWrongChannelAndIsolatesChannelCache(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	stableRaw, _ := sampleIndexV2JSON(t)
	stableSig, err := SignIndexV2(stableRaw, priv)
	if err != nil {
		t.Fatal(err)
	}
	nightlyRaw := bytes.Replace(stableRaw, []byte(`"channel": "stable"`), []byte(`"channel": "nightly"`), 1)
	nightlySig, err := SignIndexV2(nightlyRaw, priv)
	if err != nil {
		t.Fatal(err)
	}

	var serveNightly atomic.Bool
	var offline atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		raw, sig := stableRaw, stableSig
		if serveNightly.Load() {
			raw, sig = nightlyRaw, nightlySig
		}
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(raw)
		case "/index.json.sig":
			_, _ = w.Write([]byte(sig))
		}
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client(), CacheDir: t.TempDir()}
	stableSrc := Source{ID: "official", BaseURL: srv.URL, Channel: "stable", PublicKey: pub}
	nightlySrc := Source{ID: "official", BaseURL: srv.URL, Channel: "nightly", PublicKey: pub}

	// Cache stable index cleanly.
	if idx, fromCache, err := client.FetchIndex(context.Background(), stableSrc); err != nil || fromCache || idx.Channel != "stable" {
		t.Fatalf("stable FetchIndex = %v, fromCache=%v", err, fromCache)
	}

	// Serving a signed nightly index at a stable source must fail (even though signature is valid),
	// and must not overwrite stable's cache.
	serveNightly.Store(true)
	if _, _, err := client.FetchIndex(context.Background(), stableSrc); err == nil {
		t.Fatal("expected channel mismatch error when server returns nightly for stable source")
	}

	// Switching source to nightly caches nightly separately; going offline never leaks stable's cache into nightly.
	offline.Store(true)
	if _, _, err := client.FetchIndex(context.Background(), nightlySrc); err == nil {
		t.Fatal("expected nightly offline fetch to miss rather than reusing stable cache")
	}
	if idx, fromCache, err := client.FetchIndex(context.Background(), stableSrc); err != nil || !fromCache || idx.Channel != "stable" {
		t.Fatalf("stable offline cache = %v, fromCache=%v", err, fromCache)
	}
}

func TestRemoteClientRejectsMismatchedFCoreMetadata(t *testing.T) {
	fcoreBytes, fcoreIns, fcoreArchiveSHA := buildRemoteTestFCore(t, "fes.pong", []byte("pong-rbf"))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fcoreBytes)
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client()}
	src := Source{ID: "official", BaseURL: srv.URL}
	valid := CoreV2{
		CoreID:  "fes.pong",
		System:  "pong",
		Version: "1.0.0",
		Compatibility: CompatibilityV2{
			Platform:           "de10_nano",
			ProgrammingProfile: "fes-gp-v1",
			ABI:                ABIContract{ID: "fes.application", Major: 1, Minor: 0},
			RequiredInterfaces: []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
		},
		Artifact: ArtifactV2{
			Kind:      ArtifactFCore,
			URL:       "blobs/pong.fcore",
			SHA256:    fcoreArchiveSHA,
			Size:      int64(len(fcoreBytes)),
			PackageID: fcoreIns.PackageID,
		},
	}
	if _, _, err := client.FetchAndWrapCore(context.Background(), src, valid, t.TempDir(), nil); err != nil {
		t.Fatalf("expected valid metadata to pass, got %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*CoreV2)
	}{
		{"platform", func(c *CoreV2) { c.Compatibility.Platform = "de25_nano" }},
		{"profile", func(c *CoreV2) { c.Compatibility.ProgrammingProfile = "other-profile" }},
		{"abi", func(c *CoreV2) { c.Compatibility.ABI.Minor = 1 }},
		{"version", func(c *CoreV2) { c.Version = "9.9.9" }},
		{"system", func(c *CoreV2) { c.System = "sms" }},
		{"interfaces", func(c *CoreV2) {
			c.Compatibility.RequiredInterfaces = []InterfaceContract{
				{ID: "fes.gamepad", Major: 1, Minor: 0},
				{ID: "fes.extra", Major: 1, Minor: 0},
			}
		}},
		{"interface-version", func(c *CoreV2) {
			c.Compatibility.RequiredInterfaces = []InterfaceContract{{ID: "fes.gamepad", Major: 2, Minor: 0}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := valid
			tc.mutate(&entry)
			if _, _, err := client.FetchAndWrapCore(context.Background(), src, entry, t.TempDir(), nil); err == nil {
				t.Fatalf("expected metadata mismatch error for %s", tc.name)
			}
		})
	}
}

func buildRemoteTestVideoShellAndPart(t *testing.T) ([]byte, corepackage.Inspection, []byte, corepackage.FactoryVideoReference) {
	t.Helper()
	read := func(name string) []byte {
		t.Helper()
		packed, err := os.ReadFile("../../misteross/expansion/testdata/rom/" + name + ".gz")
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
	manifest, err := os.ReadFile("../corepackage/testdata/core-bundle-v3/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.simple-game", "fes.computer", "fes.pong", "fes.atari-st",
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
		sum := 0
		for _, value := range h {
			sum += int(value)
		}
		copy(h[148:], fmt.Sprintf("%06o\x00 ", sum))
		out.Write(h)
		out.Write(data)
		out.Write(make([]byte, (512-len(data)%512)%512))
	}
	out.Write(make([]byte, 1024))
	return out.Bytes()
}

func TestDefaultOfficialSourceAndChannelURLs(t *testing.T) {
	stable := DefaultOfficialSource("")
	if stable.ID != OfficialSourceID || !stable.Official || !stable.Enabled || stable.Channel != "stable" {
		t.Fatalf("stable source = %+v", stable)
	}
	if len(stable.PublicKey) != ed25519.PublicKeySize {
		t.Fatalf("public key len = %d", len(stable.PublicKey))
	}
	if got := stable.ResolvedBaseURL(); got != "https://catalog.fes-system.org/v2/stable" {
		t.Fatalf("stable URL = %q", got)
	}
	if got := DefaultOfficialSource("experimental").ResolvedBaseURL(); got != "https://catalog.fes-system.org/v2/experimental" {
		t.Fatalf("experimental URL = %q", got)
	}
	if got := DefaultOfficialSource("NIGHTLY").ResolvedBaseURL(); got != "https://catalog.fes-system.org/v2/nightly" {
		t.Fatalf("nightly URL = %q", got)
	}
}

func TestFetchAndAdmitVideoPartsValidAndReject(t *testing.T) {
	canonical, ins, partBytes, ref := buildRemoteTestVideoShellAndPart(t)
	var serveCorrupt atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+ref.ArchivePath {
			http.NotFound(w, r)
			return
		}
		if serveCorrupt.Load() {
			corrupt := bytes.Clone(partBytes)
			corrupt[len(corrupt)-1] ^= 0xff
			_, _ = w.Write(corrupt)
			return
		}
		_, _ = w.Write(partBytes)
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client()}
	src := Source{ID: "official", BaseURL: srv.URL}
	entry := CoreV2{
		CoreID:  ins.Descriptor.Core.ID,
		System:  ins.Descriptor.Core.System,
		Version: ins.Descriptor.Core.Version,
		Artifact: ArtifactV2{
			Kind:       ArtifactFCore,
			PackageID:  ins.PackageID,
			VideoParts: []corepackage.FactoryVideoReference{ref},
		},
	}

	parts, err := client.FetchAndAdmitVideoParts(context.Background(), src, entry, canonical, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("FetchAndAdmitVideoParts(valid): %v", err)
	}
	if len(parts) != 1 || parts[0].PackageID != ins.PackageID || parts[0].Reference.PartID != ref.PartID {
		t.Fatalf("unexpected admitted video parts: %+v", parts)
	}

	serveCorrupt.Store(true)
	if _, err := client.FetchAndAdmitVideoParts(context.Background(), src, entry, canonical, t.TempDir(), nil); err == nil {
		t.Fatal("expected corrupted video part download to fail admission")
	}
}

func TestRemoteClientAcceptsFCoreOmittingManifestSystem(t *testing.T) {
	payload := []byte("sealed-zx81-rbf")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	recipeSum := sha256.Sum256([]byte("fes.zx81"))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          "fes.zx81",
			Name:        "ZX81",
			Description: "Runtime contract requires omitting core.system",
			Version:     "2.0.0",
		},
		Target: corepackage.Target{
			Platform:           "de25_nano",
			Device:             "A5EB013BB23BE4SCS",
			ProgrammingProfile: "de25-linux-computer-v1",
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hexSum},
		ABI:     corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           hexSum[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     strings.Repeat("a", 40),
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	fcoreBytes, fcoreIns, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	archSum := sha256.Sum256(fcoreBytes)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fcoreBytes)
	}))
	defer srv.Close()

	client := &RemoteClient{HTTPClient: srv.Client()}
	entry := CoreV2{
		CoreID:  "fes.zx81",
		System:  "zx81",
		Version: "2.0.0",
		Compatibility: CompatibilityV2{
			Platform:           "de25_nano",
			ProgrammingProfile: "de25-linux-computer-v1",
			ABI:                ABIContract{ID: "fes.computer", Major: 1, Minor: 0},
			RequiredInterfaces: []InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
		},
		Artifact: ArtifactV2{
			Kind:      ArtifactFCore,
			URL:       "blobs/zx81.fcore",
			SHA256:    hex.EncodeToString(archSum[:]),
			Size:      int64(len(fcoreBytes)),
			PackageID: fcoreIns.PackageID,
		},
	}
	_, ins, err := client.FetchAndWrapCore(context.Background(), Source{ID: "official", BaseURL: srv.URL}, entry, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("expected core.system-less sealed fcore to match catalog system %q: %v", entry.System, err)
	}
	if ins.PackageID != fcoreIns.PackageID {
		t.Fatalf("PackageID = %q, want %q", ins.PackageID, fcoreIns.PackageID)
	}
}
