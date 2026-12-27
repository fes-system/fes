package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
)

// bundledFirmwareFixture writes one bundled object for coreID's romID and
// returns its directory root.
func bundledFirmwareFixture(t *testing.T, coreID, romID string, image []byte) string {
	t.Helper()
	root := t.TempDir()
	id := strings.ReplaceAll(strings.TrimPrefix(coreID, "fes."), "_", "-") + "-test"
	m := bundledfirmware.Manifest{
		Format: bundledfirmware.Format, Kind: bundledfirmware.KindFirmware, ID: id, Name: "Test firmware", Version: "1",
		CoreID: coreID, ROMID: romID, File: "firmware.bin", Size: int64(len(image)),
		SHA256:  fmt.Sprintf("%x", sha256.Sum256(image)),
		Licence: "GPL-2.0-only", LicenceName: "GNU General Public License v2", LicenceFile: "LICENSE.txt",
		Notice:  "Test notice.",
		Origins: []bundledfirmware.Location{{URL: "https://example.invalid/firmware.zip", SHA256: strings.Repeat("a", 64)}},
		Sources: []bundledfirmware.Location{{URL: "https://example.invalid/firmware-src.tar.gz", SHA256: strings.Repeat("b", 64)}},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, id)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{bundledfirmware.ManifestName: raw, m.File: image, m.LicenceFile: []byte("GPL text")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLoadBundledFirmwareImportsAndListsValidObjects(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	image := bytes.Repeat([]byte{0x42}, 8192)
	root := bundledFirmwareFixture(t, "fes.zx81", "machine-rom", image)
	// A broken object is skipped and logged; the valid one still loads.
	if err := os.Mkdir(filepath.Join(root, "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	var logged []string
	previous := bundledFirmwareLogf
	bundledFirmwareLogf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	t.Cleanup(func() { bundledFirmwareLogf = previous })

	s.LoadFirmware(ctx, root, "")
	list, err := s.BundledFirmware(ctx)
	if err != nil || len(list.Firmware) != 1 {
		t.Fatalf("list %+v err=%v", list, err)
	}
	fw := list.Firmware[0]
	if fw.CoreID != "fes.zx81" || fw.ROMID != "machine-rom" || fw.MediaID != fmt.Sprintf("%x", sha256.Sum256(image)) ||
		fw.LicenceText != "GPL text" || fw.Notice != "Test notice." || fw.SourceURL == "" || fw.OriginURL == "" {
		t.Fatalf("listed firmware %+v", fw)
	}
	if media, err := s.CoreMedia(ctx, fw.MediaID); err != nil || media.Size != 8192 {
		t.Fatalf("bundled image not in the core-media store: %+v %v", media, err)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "broken") {
		t.Fatalf("logged %q", logged)
	}
}

// addBundledDisk writes a disk object for coreID into a bundled directory.
func addBundledDisk(t *testing.T, root, coreID string, image []byte) {
	t.Helper()
	addNamedBundledDisk(t, root, coreID, "boot-disk-test", image)
}

func addNamedBundledDisk(t *testing.T, root, coreID, id string, image []byte) {
	t.Helper()
	m := bundledfirmware.Manifest{
		Format: bundledfirmware.Format, Kind: bundledfirmware.KindDisk, ID: id, Name: "Test boot disk",
		Version: "1", CoreID: coreID, File: "boot.img", Size: int64(len(image)),
		SHA256:  fmt.Sprintf("%x", sha256.Sum256(image)),
		Licence: "GPL-2.0-only", LicenceName: "GNU General Public License v2", LicenceFile: "LICENSE.txt",
		Notice: "Free boot disk.",
		Origins: []bundledfirmware.Location{{URL: "https://example.invalid/kernel.zip", SHA256: strings.Repeat("a", 64)},
			{URL: "https://example.invalid/shell.zip", SHA256: strings.Repeat("b", 64)}},
		Sources: []bundledfirmware.Location{{URL: "https://example.invalid/kernel.zip", SHA256: strings.Repeat("a", 64)}},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, m.ID)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{bundledfirmware.ManifestName: raw, m.File: image, m.LicenceFile: []byte("GPL text")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadBundledFirmwareKeepsDisksApartFromFirmware(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	firmware := bytes.Repeat([]byte{0x42}, 8192)
	disk := bytes.Repeat([]byte{0xf6}, 368640)
	root := bundledFirmwareFixture(t, "fes.zx81", "machine-rom", firmware)
	addBundledDisk(t, root, "fes.pcxt-dos", disk)

	s.LoadFirmware(ctx, root, "")
	list, err := s.BundledFirmware(ctx)
	if err != nil || len(list.Firmware) != 1 || list.Firmware[0].CoreID != "fes.zx81" || len(list.Disks) != 1 {
		t.Fatalf("list %+v err=%v", list, err)
	}
	got := list.Disks[0]
	if got.CoreID != "fes.pcxt-dos" || got.MediaID != fmt.Sprintf("%x", sha256.Sum256(disk)) || got.Size != 368640 ||
		len(got.Origins) != 2 || len(got.Sources) != 1 || got.LicenceText != "GPL text" {
		t.Fatalf("listed disk %+v", got)
	}
	if media, err := s.CoreMedia(ctx, got.MediaID); err != nil || media.Size != 368640 {
		t.Fatalf("bundled disk not in the core-media store: %+v %v", media, err)
	}
	if d, ok := s.bundledDisk("fes.pcxt-dos"); !ok || d.MediaID != got.MediaID {
		t.Fatalf("bundledDisk = %+v %v", d, ok)
	}
	if _, ok := s.bundledDisk("fes.zx81"); ok {
		t.Fatal("a core with only firmware has a bundled disk")
	}
}

func TestBundledFirmwareListIsEmptyWithoutDirectory(t *testing.T) {
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	s.LoadFirmware(context.Background(), filepath.Join(t.TempDir(), "absent"), "")
	list, err := s.BundledFirmware(context.Background())
	if err != nil || list.Firmware == nil || len(list.Firmware) != 0 {
		t.Fatalf("list %+v err=%v", list, err)
	}
}

func TestBundledFirmwareIgnoresOtherROMContracts(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, entry, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	// Wrong size for the package's machine-rom, and another core's ROM.
	s.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{1}, 4096)), "")
	compositions, err := s.CoreCompositions(ctx, []string{entry.GameID})
	if err != nil || compositions[entry.GameID].FirmwareReady {
		t.Fatalf("a different-size image was selected: %+v %v", compositions[entry.GameID], err)
	}
	s.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.ts1000", "machine-rom", bytes.Repeat([]byte{1}, 8192)), "")
	compositions, err = s.CoreCompositions(ctx, []string{entry.GameID})
	if err != nil || compositions[entry.GameID].FirmwareReady {
		t.Fatalf("another core's image was selected: %+v %v", compositions[entry.GameID], err)
	}
	// The list says which images fit an installed package, so a launcher
	// needs no ROM contract table of its own.
	for _, tc := range []struct {
		core string
		size int
		fits bool
	}{{"fes.zx81", 4096, false}, {"fes.ts1000", 8192, false}, {"fes.zx81", 8192, true}} {
		s.LoadFirmware(ctx, bundledFirmwareFixture(t, tc.core, "machine-rom", bytes.Repeat([]byte{1}, tc.size)), "")
		list, err := s.BundledFirmware(ctx)
		if err != nil || len(list.Firmware) != 1 || list.Firmware[0].FitsInstalled != tc.fits {
			t.Fatalf("%s %d bytes: fits_installed want %v: %+v %v", tc.core, tc.size, tc.fits, list.Firmware, err)
		}
	}
}

func TestBundledFirmwareDefaultTracksBundleUpdatesWithoutSavingSelection(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, entry, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	first := bytes.Repeat([]byte{0x42}, zx81MachineROMBytes)
	s.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", first), "")
	firstID := fmt.Sprintf("%x", sha256.Sum256(first))
	compositions, err := s.CoreCompositions(ctx, []string{entry.GameID})
	if err != nil || !compositions[entry.GameID].FirmwareReady || compositions[entry.GameID].ROMMediaID != firstID {
		t.Fatalf("first bundle default %+v err=%v", compositions[entry.GameID], err)
	}
	stored, err := s.catalog.(coreROMCatalog).CoreEntryROM(ctx, entry.GameID, "machine-rom")
	if err != nil || stored.MediaID != "" {
		t.Fatalf("default was saved as a title selection: %+v err=%v", stored, err)
	}

	next := bytes.Repeat([]byte{0x43}, zx81MachineROMBytes)
	s.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", next), "")
	compositions, err = s.CoreCompositions(ctx, []string{entry.GameID})
	nextID := fmt.Sprintf("%x", sha256.Sum256(next))
	if err != nil || !compositions[entry.GameID].FirmwareReady || compositions[entry.GameID].ROMMediaID != nextID {
		t.Fatalf("updated bundle default %+v err=%v", compositions[entry.GameID], err)
	}
	effective, err := s.CoreEntryROM(ctx, entry.GameID, "machine-rom")
	if err != nil || effective.MediaID != nextID {
		t.Fatalf("effective selection after bundle update %+v err=%v", effective, err)
	}
}

type countingCoreMediaStore struct {
	*catalog.Store
	opens int
}

func (s *countingCoreMediaStore) OpenCoreMedia(ctx context.Context, id string) (catalog.CoreMedia, io.ReadCloser, error) {
	s.opens++
	return s.Store.OpenCoreMedia(ctx, id)
}

func TestBundledFirmwareLibraryReadinessDoesNotRehashImagePerTitle(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, entry, inspection := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	image := bytes.Repeat([]byte{0x42}, zx81MachineROMBytes)
	s.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", image), "")
	counted := &countingCoreMediaStore{Store: s.catalog.(*catalog.Store)}
	s.catalog = counted

	compositions, err := s.CoreCompositions(ctx, []string{entry.GameID})
	if err != nil || !compositions[entry.GameID].FirmwareReady || counted.opens != 0 {
		t.Fatalf("listing composition=%+v opens=%d err=%v", compositions[entry.GameID], counted.opens, err)
	}
	if _, _, err := s.readCoreEntryROM(ctx, entry, inspection.Descriptor); err != nil || counted.opens != 1 {
		t.Fatalf("launch validation opens=%d err=%v; launch should still verify the image", counted.opens, err)
	}
}

func TestServiceOpenLoadsBundledFirmwareFromConfiguredDirectory(t *testing.T) {
	dir := t.TempDir()
	firmwareDir := bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x42}, zx81MachineROMBytes))
	configPath := filepath.Join(dir, "config.toml")
	config := `base_url = "http://127.0.0.1:8182"
token = "test-token"
request_timeout_seconds = 12
upload_timeout_seconds = 60

[firmware]
bundled_dir = "` + firmwareDir + `"
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := Open(context.Background(), Paths{
		Config: configPath, Index: filepath.Join(dir, "state", "catalog.sqlite3"), Staging: filepath.Join(dir, "staging"),
	}, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer service.Close()
	list, err := service.BundledFirmware(context.Background())
	if err != nil || len(list.Firmware) != 1 || list.Firmware[0].CoreID != "fes.zx81" || list.Firmware[0].Size != zx81MachineROMBytes {
		t.Fatalf("startup bundled firmware %+v err=%v", list, err)
	}
}
