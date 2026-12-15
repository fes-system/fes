package catalogpublish

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

const fixtureRev = "0123456789abcdef0123456789abcdef01234567"

// writeOSImageFixture writes <name>.payload and <name>.descriptor.json for a
// linux (DE10 appliance rootfs) or tamago (DE25 dual-boot FIT) image.
func writeOSImageFixture(t *testing.T, dir, osName, name string) corecatalog.OSImageDescriptor {
	t.Helper()
	payload := []byte("payload for " + name + " " + strings.Repeat("x", 4096))
	if osName == corecatalog.OSTamaGo {
		payload = testFIT(4096 + len(name))
	}
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])
	d := corecatalog.OSImageDescriptor{
		Format: corecatalog.OSImageDescriptorFormat, FormatVersion: "1.0",
		Version: "2026.12.15-" + name, FESRevision: fixtureRev,
		Payload: corecatalog.OSImagePayload{SHA256: sha, Size: int64(len(payload))},
	}
	switch osName {
	case corecatalog.OSLinux:
		kernel := strings.Repeat("b", 64)
		manifest, err := json.Marshal(map[string]any{
			"format": 1, "board": "de10-nano", "boot_abi": "fes-bootstrap-v1", "version": d.Version,
			"kernel_sha256": kernel, "image_sha256": sha, "image_size": len(payload),
			"fes_revision": fixtureRev, "fogcast_revision": fixtureRev, "runtime_revision": fixtureRev,
		})
		if err != nil {
			t.Fatal(err)
		}
		d.Board, d.OS, d.Platform = "de10-nano", corecatalog.OSLinux, "de10-nano.linux"
		d.Payload.Kind = corecatalog.PayloadApplianceRootfs
		d.Requires = corecatalog.OSImageRequires{BootstrapABI: "fes-bootstrap-v1", KernelSHA256: kernel}
		d.Linux = &corecatalog.LinuxImage{ReleaseManifest: manifest, SoftwareBase: corecatalog.SoftwareBase{
			Board: "de10-nano", Architecture: "armv7", BaseContract: "de10-base-1", Interfaces: map[string]string{"kit-host": "1.0"},
		}}
	case corecatalog.OSTamaGo:
		d.Board, d.OS, d.Platform = "de25-nano", corecatalog.OSTamaGo, "de25-nano.tamago"
		d.Payload.Kind = corecatalog.PayloadDualBootFIT
		d.Requires = corecatalog.OSImageRequires{DualBootABI: corecatalog.DualBootABIV1}
	default:
		t.Fatalf("unknown os %q", osName)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".payload"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".descriptor.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func publishOSImages(t *testing.T, dir, osImages string) (PublishResult, ed25519.PublicKey, error) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spec := "publisher_id = \"org.fes.official\"\nchannel = \"nightly\"\npublished_at = \"2026-12-15T00:00:00Z\"\n\n" + osImages
	specPath := filepath.Join(dir, "catalog.toml")
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Publish(context.Background(), PublishOptions{SpecPath: specPath, OutputDir: filepath.Join(dir, "feed"), PrivateKey: priv})
	return res, pub, err
}

func TestPublishOSImagesThroughDescriptors(t *testing.T) {
	dir := t.TempDir()
	linux := writeOSImageFixture(t, dir, corecatalog.OSLinux, "de10")
	tamago := writeOSImageFixture(t, dir, corecatalog.OSTamaGo, "de25")
	res, pub, err := publishOSImages(t, dir, `[[os_images]]
descriptor = "de10.descriptor.json"
payload = "de10.payload"
release_notes = "Linux image"

[[os_images]]
id = "tamago-nightly"
descriptor = "de25.descriptor.json"
payload = "de25.payload"
`)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(res.Index.OSImages) != 2 {
		t.Fatalf("os_images = %+v", res.Index.OSImages)
	}
	feed := filepath.Join(dir, "feed")
	for _, want := range []corecatalog.OSImageDescriptor{linux, tamago} {
		var entry corecatalog.OSImageV2
		for _, e := range res.Index.OSImages {
			if e.Platform == want.Platform {
				entry = e
			}
		}
		if entry.Version != want.Version {
			t.Fatalf("%s entry = %+v", want.Platform, entry)
		}
		raw, err := os.ReadFile(filepath.Join(feed, filepath.FromSlash(entry.URL)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := corecatalog.DecodeOSImageDescriptor(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got.Payload.SHA256 != want.Payload.SHA256 || !strings.HasPrefix(got.Payload.URL, "blobs/sha256/") {
			t.Fatalf("%s payload = %+v", want.Platform, got.Payload)
		}
		if _, err := os.Stat(filepath.Join(feed, filepath.FromSlash(got.Payload.URL))); err != nil {
			t.Fatalf("%s payload blob: %v", want.Platform, err)
		}
	}
	if res.Index.OSImages[0].ID != "de10-nano.linux-2026.12.15-de10" || res.Index.OSImages[1].ID != "tamago-nightly" {
		t.Fatalf("ids = %q, %q", res.Index.OSImages[0].ID, res.Index.OSImages[1].ID)
	}
	if _, err := Verify(context.Background(), VerifyOptions{Dir: feed, PublicKey: pub, Channel: "nightly", CheckBlobs: true}); err != nil {
		t.Fatalf("Verify: %v", err)
	}

	// A payload blob missing from the feed fails verification.
	raw, _ := os.ReadFile(filepath.Join(feed, filepath.FromSlash(res.Index.OSImages[1].URL)))
	desc, _ := corecatalog.DecodeOSImageDescriptor(raw)
	if err := os.Remove(filepath.Join(feed, filepath.FromSlash(desc.Payload.URL))); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(context.Background(), VerifyOptions{Dir: feed, PublicKey: pub, Channel: "nightly", CheckBlobs: true}); err == nil {
		t.Fatal("Verify accepted a feed without the image payload")
	}
}

func TestPublishOSImageRefusesMismatchedPayload(t *testing.T) {
	dir := t.TempDir()
	writeOSImageFixture(t, dir, corecatalog.OSTamaGo, "de25")
	if err := os.WriteFile(filepath.Join(dir, "other.payload"), []byte("not the image"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, spec := range map[string]string{
		"other payload":   "[[os_images]]\ndescriptor = \"de25.descriptor.json\"\npayload = \"other.payload\"\n",
		"no payload":      "[[os_images]]\ndescriptor = \"de25.descriptor.json\"\n",
		"no descriptor":   "[[os_images]]\npayload = \"de25.payload\"\n",
		"payload as desc": "[[os_images]]\ndescriptor = \"de25.payload\"\npayload = \"de25.payload\"\n",
	} {
		if _, _, err := publishOSImages(t, dir, spec); err == nil {
			t.Errorf("%s: published", name)
		}
	}
}

func TestLinuxImageDescriptorReadsReleaseDirectory(t *testing.T) {
	mkfs, err := exec.LookPath("mkfs.ext4")
	if err != nil {
		mkfs = "/usr/sbin/mkfs.ext4"
		if _, statErr := os.Stat(mkfs); statErr != nil {
			t.Skip("mkfs.ext4 is not installed")
		}
	}
	root := t.TempDir()
	base := `{"board":"de25-nano","architecture":"aarch64","base_contract":"de25-base-1","interfaces":{"kit-host":"1.0"},"requires":{"menu.fes.display":"1.1"}}`
	if err := os.MkdirAll(filepath.Join(root, "etc/fes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/fes/software-base.json"), []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	release := t.TempDir()
	image := filepath.Join(release, "rootfs.img")
	if out, err := exec.Command(mkfs, "-q", "-F", "-d", root, image, "8M").CombinedOutput(); err != nil {
		t.Fatalf("mkfs.ext4: %v\n%s", err, out)
	}
	sha, size, err := hashFile(image, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	kernel := strings.Repeat("b", 64)
	manifest, err := json.Marshal(map[string]any{
		"format": 1, "board": "de25-nano", "boot_abi": "fes-bootstrap-v1", "version": "0.2.0-dev.1",
		"kernel_sha256": kernel, "image_sha256": sha, "image_size": size,
		"fes_revision": fixtureRev, "fogcast_revision": fixtureRev, "runtime_revision": fixtureRev,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, "release.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := LinuxImageDescriptor(release)
	if err != nil {
		t.Fatalf("LinuxImageDescriptor: %v", err)
	}
	if d.Platform != "de25-nano.linux" || d.Payload.SHA256 != sha || d.Requires.KernelSHA256 != kernel ||
		d.Linux.SoftwareBase.BaseContract != "de25-base-1" || d.Linux.SoftwareBase.Requires["menu.fes.display"] != "1.1" {
		t.Fatalf("descriptor = %+v", d)
	}

	// The same directory publishes.
	raw, _ := json.Marshal(d)
	if err := os.WriteFile(filepath.Join(release, "desc.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := publishOSImages(t, release, "[[os_images]]\ndescriptor = \"desc.json\"\npayload = \"rootfs.img\"\n"); err != nil {
		t.Fatalf("publish: %v", err)
	}

	// An image that is not the one release.json names is refused.
	f, err := os.OpenFile(image, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte{0})
	f.Close()
	if _, err := LinuxImageDescriptor(release); err == nil {
		t.Fatal("changed rootfs.img accepted")
	}
}

func TestTamaGoImageDescriptorChecksFIT(t *testing.T) {
	dir := t.TempDir()
	fit := testFIT(4096)
	path := filepath.Join(dir, "u-boot.itb")
	if err := os.WriteFile(path, fit, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := TamaGoImageDescriptor(path, "2026.12.15-bc9054e", fixtureRev)
	if err != nil {
		t.Fatal(err)
	}
	if d.Platform != "de25-nano.tamago" || d.Payload.Size != 4096 || d.Requires.DualBootABI != corecatalog.DualBootABIV1 {
		t.Fatalf("descriptor = %+v", d)
	}
	if _, err := TamaGoImageDescriptor(path, "", fixtureRev); err == nil {
		t.Fatal("missing version accepted")
	}
	if _, err := TamaGoImageDescriptor(path, "v", "abc"); err == nil {
		t.Fatal("short revision accepted")
	}
	// The kit's upload check refuses each of these, so the publisher does too.
	for name, spoil := range map[string]func([]byte){
		"magic":         func(b []byte) { b[0] = 0 },
		"zero-filled":   func(b []byte) { clear(b[8:]) },
		"old version":   func(b []byte) { binary.BigEndian.PutUint32(b[20:24], 15) },
		"struct offset": func(b []byte) { binary.BigEndian.PutUint32(b[8:12], 42) },
		"no root node":  func(b []byte) { binary.BigEndian.PutUint32(b[56:60], 9) },
	} {
		bad := testFIT(4096)
		spoil(bad)
		if err := os.WriteFile(path, bad, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := TamaGoImageDescriptor(path, "v", fixtureRev); err == nil {
			t.Fatalf("%s: malformed FIT accepted", name)
		}
	}
}

// testFIT is the smallest FDT the kit's upload check accepts: a header, then
// a struct block that opens the root node, padded to size.
func testFIT(size int) []byte {
	fit := make([]byte, size)
	put := func(off int, v uint32) { binary.BigEndian.PutUint32(fit[off:off+4], v) }
	put(0, fdtMagic)
	put(4, uint32(size))
	put(8, 56)  // off_dt_struct
	put(12, 72) // off_dt_strings
	put(16, 40) // off_mem_rsvmap
	put(20, 17) // version
	put(24, 16) // last_comp_version
	put(32, 0)  // size_dt_strings
	put(36, 16) // size_dt_struct
	put(56, fdtBeginNodeTok)
	return fit
}
