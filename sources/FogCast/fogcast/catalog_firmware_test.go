package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
)

// catalogArchive packs the object in a bundledFirmwareFixture root as a
// catalog archive.
func catalogArchive(t *testing.T, root string) (string, []byte) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("fixture root: %v", err)
	}
	fw, err := bundledfirmware.LoadDir(filepath.Join(root, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	data, err := bundledfirmware.Archive(fw)
	if err != nil {
		t.Fatal(err)
	}
	return fw.ID, data
}

func TestCatalogFirmwareReplacesTheBundledImage(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	bundled := bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x42}, 8192))
	catalogDir := filepath.Join(t.TempDir(), "firmware")
	s.LoadFirmware(ctx, bundled, catalogDir)

	newer := bytes.Repeat([]byte{0x43}, 8192)
	id, data := catalogArchive(t, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", newer))
	if err := s.InstallCatalogFirmware(ctx, id, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	list, err := s.BundledFirmware(ctx)
	if err != nil || len(list.Firmware) != 1 {
		t.Fatalf("list %+v err=%v", list, err)
	}
	if fw := list.Firmware[0]; !fw.Catalog || fw.MediaID != fmt.Sprintf("%x", sha256.Sum256(newer)) {
		t.Fatalf("listed %+v, want the catalog image", fw)
	}
	// A restarted host finds it again on its data partition.
	s.LoadFirmware(ctx, bundled, catalogDir)
	if list, _ := s.BundledFirmware(ctx); len(list.Firmware) != 1 || !list.Firmware[0].Catalog {
		t.Fatalf("after restart %+v", list)
	}

	// A bad archive leaves the installed copy as it was.
	bad := append([]byte(nil), data...)
	bad[len(bad)/2] ^= 0xff
	if err := s.InstallCatalogFirmware(ctx, id, int64(len(bad)), bytes.NewReader(bad)); err == nil {
		t.Fatal("installed a damaged archive")
	}
	if fw, err := bundledfirmware.LoadDir(filepath.Join(catalogDir, id)); err != nil || !bytes.Equal(fw.Image, newer) {
		t.Fatalf("installed copy after a bad archive: %v", err)
	}
	// An archive under another id is refused.
	if err := s.InstallCatalogFirmware(ctx, "other-rom", int64(len(data)), bytes.NewReader(data)); err == nil {
		t.Fatal("installed an archive under another id")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(catalogDir, ".incoming-*")); len(leftovers) != 0 {
		t.Fatalf("left %v", leftovers)
	}
}

func TestCatalogFirmwareNeedsACatalogDir(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	s.LoadFirmware(ctx, "", "")
	id, data := catalogArchive(t, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x43}, 8192)))
	if err := s.InstallCatalogFirmware(ctx, id, int64(len(data)), bytes.NewReader(data)); err == nil {
		t.Fatal("a host with no catalog_dir took catalog firmware")
	}
}
