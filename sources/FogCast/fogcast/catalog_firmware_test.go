package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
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

// A new object for the same core and ROM under another id takes the old
// one's place: the host loads only one per core and ROM.
func TestCatalogFirmwareSupersedesAnotherIDForTheSameROM(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	catalogDir := filepath.Join(t.TempDir(), "firmware")
	s.LoadFirmware(ctx, "", catalogDir)
	id, data := catalogArchive(t, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x43}, 8192)))
	if err := s.InstallCatalogFirmware(ctx, id, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	fw, err := bundledfirmware.LoadDir(filepath.Join(catalogDir, id))
	if err != nil {
		t.Fatal(err)
	}
	newer := bytes.Repeat([]byte{0x44}, 8192)
	fw.ID, fw.Image, fw.SHA256 = "zz-zx81-rom", newer, fmt.Sprintf("%x", sha256.Sum256(newer))
	other, err := bundledfirmware.Archive(fw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallCatalogFirmware(ctx, fw.ID, int64(len(other)), bytes.NewReader(other)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(catalogDir, id)); !os.IsNotExist(err) {
		t.Fatalf("the superseded object is still there: %v", err)
	}
	if list, _ := s.BundledFirmware(ctx); len(list.Firmware) != 1 || list.Firmware[0].ID != "zz-zx81-rom" || list.Firmware[0].MediaID != fw.SHA256 {
		t.Fatalf("listed %+v", list.Firmware)
	}
}

type failingMediaImport struct {
	serviceCatalog
	media coreMediaCatalog
}

func (f failingMediaImport) ImportCoreMediaStream(context.Context, int64, io.Reader) (catalog.CoreMedia, bool, error) {
	return catalog.CoreMedia{}, false, errors.New("store is full")
}
func (f failingMediaImport) CoreMediaInfo(ctx context.Context, id string) (catalog.CoreMedia, error) {
	return f.media.CoreMediaInfo(ctx, id)
}
func (f failingMediaImport) OpenCoreMedia(ctx context.Context, id string) (catalog.CoreMedia, io.ReadCloser, error) {
	return f.media.OpenCoreMedia(ctx, id)
}
func (f failingMediaImport) CreateCoreMediaEntry(ctx context.Context, a, b, c string, media []catalog.SlotMedia) (catalog.CoreEntry, error) {
	return f.media.CreateCoreMediaEntry(ctx, a, b, c, media)
}
func (f failingMediaImport) SelectCoreEntryMedia(ctx context.Context, a, b string, unit uint8, c, d, e string) (catalog.CoreEntry, error) {
	return f.media.SelectCoreEntryMedia(ctx, a, b, unit, c, d, e)
}

// An object the host can't import is not installed: the install fails and
// the store keeps what it had.
func TestCatalogFirmwareThatDoesNotImportIsUndone(t *testing.T) {
	ctx := context.Background()
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	catalogDir := filepath.Join(t.TempDir(), "firmware")
	s.LoadFirmware(ctx, "", catalogDir)
	s.catalog = failingMediaImport{serviceCatalog: s.catalog, media: s.catalog.(coreMediaCatalog)}
	id, data := catalogArchive(t, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x43}, 8192)))
	if err := s.InstallCatalogFirmware(ctx, id, int64(len(data)), bytes.NewReader(data)); err == nil {
		t.Fatal("reported an object the host could not import as installed")
	}
	if entries, _ := os.ReadDir(catalogDir); len(entries) != 0 {
		t.Fatalf("store holds %v after a failed import", entries)
	}
}

// cancelAtEOF cancels the request once the whole body has been read, as a
// client that gives up while the host imports.
type cancelAtEOF struct {
	r      io.Reader
	cancel context.CancelFunc
}

func (c cancelAtEOF) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err == io.EOF {
		c.cancel()
	}
	return n, err
}

// A request that goes away after its archive arrived does not cut the
// import short: the store has changed, so the host finishes it and keeps a
// firmware list.
func TestCatalogFirmwareFinishesAfterTheRequestIsGone(t *testing.T) {
	archive, _ := hardwareZX81ContractFixtureWithROMMapAndImage(t, true, true, "fes.computer", "fes.media.zx81-tape", strings.Repeat("6", 40), nil, bytes.Repeat([]byte{0x00}, 8192))
	s, _, _, _ := newCoreEntryLaunchFixture(t, archive, "Workshop ZX81")
	bundled := bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x42}, 8192))
	s.LoadFirmware(context.Background(), bundled, filepath.Join(t.TempDir(), "firmware"))

	id, data := catalogArchive(t, bundledFirmwareFixture(t, "fes.zx81", "machine-rom", bytes.Repeat([]byte{0x43}, 8192)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.InstallCatalogFirmware(ctx, id, int64(len(data)), cancelAtEOF{bytes.NewReader(data), cancel}); err != nil {
		t.Fatal(err)
	}
	if list, err := s.BundledFirmware(context.Background()); err != nil || len(list.Firmware) != 1 || !list.Firmware[0].Catalog {
		t.Fatalf("list %+v err=%v", list, err)
	}
}
