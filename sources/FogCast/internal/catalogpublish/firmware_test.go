package catalogpublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
)

// writeFirmwareObject stages one object directory as
// scripts/bundled_firmware.py does.
func writeFirmwareObject(t *testing.T, root, id, kind string) bundledfirmware.Manifest {
	t.Helper()
	image := bytes.Repeat([]byte(id[:1]), 2048)
	sum := sha256.Sum256(image)
	m := bundledfirmware.Manifest{
		Format: bundledfirmware.Format, Kind: kind, ID: id, Name: "Test " + kind, Version: "1.0",
		CoreID: "fes.test", File: "image.bin", Size: int64(len(image)), SHA256: hex.EncodeToString(sum[:]),
		Licence: "GPL-2.0-only", LicenceName: "GNU General Public License v2", LicenceFile: "COPYING",
		Notice: "Test notice.", Origins: []bundledfirmware.Location{{URL: "https://example.invalid/a.zip", SHA256: strings.Repeat("a", 64)}},
	}
	if kind == bundledfirmware.KindFirmware {
		m.ROMID = "test-firmware"
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	for name, data := range map[string][]byte{bundledfirmware.ManifestName: raw, m.File: image, "COPYING": []byte("licence")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestPublishFirmwareAsArchives(t *testing.T) {
	dir := t.TempDir()
	writeFirmwareObject(t, filepath.Join(dir, "staged"), "test-rom", bundledfirmware.KindFirmware)
	writeFirmwareObject(t, filepath.Join(dir, "staged"), "boot-disk", bundledfirmware.KindDisk)
	res, pub, err := publishOSImages(t, dir, "[[firmware]]\ndir = \"staged/test-rom\"\n\n[[firmware]]\ndir = \"staged/boot-disk\"\n")
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got := res.Index.Firmware
	if len(got) != 2 || got[0].ID != "boot-disk" || got[1].ID != "test-rom" || got[1].ROMID != "test-firmware" || got[0].Kind != "disk" {
		t.Fatalf("firmware = %+v", got)
	}
	feed := filepath.Join(dir, "feed")
	raw, err := os.ReadFile(filepath.Join(feed, filepath.FromSlash(got[1].URL)))
	if err != nil {
		t.Fatal(err)
	}
	fw, err := bundledfirmware.Extract(raw, filepath.Join(t.TempDir(), "test-rom"))
	if err != nil || fw.MatchesEntry(got[1]) != nil || fw.LicenceText != "licence" {
		t.Fatalf("archive: %v", err)
	}
	if _, err := Verify(context.Background(), VerifyOptions{Dir: feed, PublicKey: pub, Channel: "nightly", CheckBlobs: true}); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestPublishRefusesABadFirmwareObject(t *testing.T) {
	dir := t.TempDir()
	m := writeFirmwareObject(t, filepath.Join(dir, "staged"), "test-rom", bundledfirmware.KindFirmware)
	if err := os.WriteFile(filepath.Join(dir, "staged", "test-rom", m.File), []byte("not the image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := publishOSImages(t, dir, "[[firmware]]\ndir = \"staged/test-rom\"\n"); err == nil {
		t.Fatal("Publish accepted an image that fails its manifest")
	}
}

// A channel with no firmware writes no firmware field, so kits that
// predate it still accept the index.
func TestPublishWithoutFirmwareLeavesTheFieldOut(t *testing.T) {
	dir := t.TempDir()
	writeOSImageFixture(t, dir, corecatalog.OSLinux, "de10")
	if _, _, err := publishOSImages(t, dir, "[[os_images]]\ndescriptor = \"de10.descriptor.json\"\npayload = \"de10.payload\"\n"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "feed", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"firmware"`)) {
		t.Fatalf("index names firmware:\n%s", raw)
	}
}
