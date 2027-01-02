package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"
	"github.com/fes-system/fes/sources/software/internal/meshplace"
	"github.com/fes-system/fes/sources/software/protocol"
)

// familyCorePackage is a format-3 ZX81-, Spectrum- or C64-family package. A retired core has its
// own ROM requirement; the family core takes the whole image and the model.
func familyCorePackage(t *testing.T, coreID, romID string, romSize int, family bool, extra ...protocol.RuntimeContract) []byte {
	t.Helper()
	payload := misterossROMFixture(t, "blank.rbf")
	mapping := familyROMMap(t, payload, romSize)
	manifest, err := os.ReadFile("../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("format = 2", "format = 3", `id = "fes.pong"`, `id = "`+coreID+`"`, `id = "fes.simple-game"`, `id = "fes.computer"`,
		`id = "fes.gamepad"`, `id = "fes.keyboard"`, "size = 12", fmt.Sprintf("size = %d", len(payload)),
		"e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1", fmt.Sprintf("%x", sha256.Sum256(payload))).Replace(string(manifest))
	interfaces := []protocol.RuntimeContract{protocol.Zx81TapeInterface()}
	if romID == protocol.SpectrumFirmwareROMID {
		interfaces = []protocol.RuntimeContract{protocol.SpectrumTapeInterface(), {ID: protocol.SpectrumSnapshotInterfaceID, Major: 1},
			{ID: protocol.SpectrumSnapshot128InterfaceID, Major: 1}}
		if family {
			interfaces = append(interfaces, protocol.SpectrumDiskInterface(),
				protocol.RuntimeContract{ID: protocol.SpectrumDiskTrdosInterfaceID, Major: 1}, protocol.RuntimeContract{ID: protocol.SpectrumDiskPlus3InterfaceID, Major: 1})
		}
	}
	if romID == "c64-firmware" {
		interfaces = []protocol.RuntimeContract{protocol.C64DiskInterface()}
	}
	if family {
		text = strings.Replace(text, "id = \"fes.computer\"\nmajor = 1\nminor = 0", "id = \"fes.computer\"\nmajor = 1\nminor = 1", 1)
		interfaces = append(interfaces, protocol.PersistenceWordsInterface(), protocol.MachineModelInterface())
	}
	interfaces = append(interfaces, extra...)
	for _, i := range interfaces {
		text += fmt.Sprintf("\n[[interfaces]]\nid = %q\nmajor = %d\nminor = %d\nrequired = true\n", i.ID, i.Major, i.Minor)
	}
	text += fmt.Sprintf("\n[rom]\nid = %q\nrole = \"firmware\"\nsource_size = %d\nfile = \"rom-map.json\"\nsize = %d\nsha256 = \"%x\"\n", romID, romSize, len(mapping), sha256.Sum256(mapping))
	return tarMembers([2][]byte{[]byte("manifest.toml"), []byte(text)}, [2][]byte{[]byte("core.rbf"), payload}, [2][]byte{[]byte("rom-map.json"), mapping})
}

// familyROMMap gives each ROM bit its own place in the configuration data.
func familyROMMap(t *testing.T, payload []byte, size int) []byte {
	t.Helper()
	m := expansion.ROMMap{Format: 1, Device: expansion.Device, Encoding: "m10k-1024x10-v1", BaseSHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), SourceSize: size}
	next := uint32(1 << 20)
	for offset := 0; offset < size; offset += 1024 {
		words := make([][]uint32, 256)
		for w := range words {
			for range 40 {
				words[w] = append(words[w], next)
				next++
			}
		}
		m.Blocks = append(m.Blocks, expansion.ROMBlock{BEL: fmt.Sprintf("fixture-%d", offset), SourceOffset: offset, WordBits: words})
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// familyCoreClient is a kit that keeps one model record for each game.
type familyCoreClient struct {
	*packageLibraryClient
	settings map[string]protocol.MachineModelSettings
	refuse   bool
}

func (c *familyCoreClient) InspectCore(ctx context.Context, n int64, r io.Reader) (protocol.CoreInspection, error) {
	staged, err := corepackage.Stage(ctx, os.TempDir(), n, r)
	if err != nil {
		return protocol.CoreInspection{}, err
	}
	defer staged.Cleanup()
	result := protocol.CoreInspection{PackageID: staged.PackageID, Descriptor: staged.Descriptor, Compatible: true}
	if protocol.DeclaresMachineModel(staged.Descriptor) {
		layout := protocol.MachineModelInterface()
		result.PersistenceLayout = &layout
	}
	return result, nil
}

func (c *familyCoreClient) InspectGameCoreData(ctx context.Context, n int64, r io.Reader, id, game string) (protocol.CoreDataInspection, error) {
	result, err := c.InspectCoreData(ctx, n, r, id)
	if err != nil {
		return result, err
	}
	layout, model := protocol.MachineModelInterface(), c.settings[game]
	result.Mode, result.Layout, result.GameID, result.MachineModel, result.PaddleSpeed = "persistent", &layout, game, &model, 0
	return result, nil
}

func (c *familyCoreClient) UpdateCoreSettings(ctx context.Context, n int64, r io.Reader, u protocol.CoreSettingsUpdate) (protocol.CoreDataInspection, error) {
	if c.refuse {
		return protocol.CoreDataInspection{}, errors.New("the kit refused the setting")
	}
	c.settings[u.GameID] = *u.MachineModel
	return c.InspectGameCoreData(ctx, n, r, u.ExpectedPackageID, u.GameID)
}

func (c *familyCoreClient) Health(context.Context) (protocol.Health, error) {
	return protocol.Health{APIVersion: "v1", TargetID: strings.Repeat("a", 32)}, nil
}

type familyCoreFixture struct {
	*Service
	client      *familyCoreClient
	old, family corepackage.Inspection
	entry       catalog.CoreEntry
}

func newFamilyCoreFixture(t *testing.T, coreID, romID string, romSize int) familyCoreFixture {
	t.Helper()
	familyID, familyROM, familySize := "fes.zx81", protocol.MachineROMID, protocol.Zx81FamilyROMBytes
	if romID == protocol.SpectrumFirmwareROMID && romSize >= 16<<10 {
		familyID, familyROM, familySize = "fes.spectrum", protocol.SpectrumFirmwareROMID, protocol.SpectrumFamilyROMBytes
	}
	if romID == "c64-firmware" {
		familyID, familyROM, familySize = "fes.c64", romID, int64(romSize)
	}
	ctx, root := context.Background(), t.TempDir()
	store, err := catalog.OpenContext(ctx, root+"/catalog.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	packages, err := corepackage.NewStore(root + "/packages")
	if err != nil {
		t.Fatal(err)
	}
	client := &familyCoreClient{settings: map[string]protocol.MachineModelSettings{},
		packageLibraryClient: &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}}
	// A move hashes both packages and the ROM image, about 10 s with the race detector.
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Minute}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages
	f := familyCoreFixture{Service: s, client: client}
	for _, p := range []struct {
		raw  []byte
		into *corepackage.Inspection
	}{
		{familyCorePackage(t, coreID, romID, romSize, false), &f.old},
		{familyCorePackage(t, familyID, familyROM, int(familySize), true), &f.family},
	} {
		if *p.into, _, err = s.ImportCorePackage(ctx, int64(len(p.raw)), bytes.NewReader(p.raw)); err != nil {
			t.Fatal(err)
		}
	}
	if f.entry, err = s.CreateCoreEntry(ctx, "My machine", f.old.PackageID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f familyCoreFixture) chooseROM(t *testing.T, packageID, romID, expected string, fill byte, size int) string {
	t.Helper()
	ctx := context.Background()
	media, _, err := f.ImportCoreMedia(ctx, int64(size), bytes.NewReader(bytes.Repeat([]byte{fill}, size)))
	if err != nil {
		t.Fatal(err)
	}
	selected, err := f.SelectCoreEntryROM(ctx, f.entry.GameID, packageID, romID, expected, media.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	return selected.MediaID
}

func (f familyCoreFixture) launchROM(t *testing.T) []byte {
	t.Helper()
	entry, err := f.CoreEntry(context.Background(), f.entry.GameID)
	if err != nil {
		t.Fatal(err)
	}
	_, data, err := f.readCoreEntryROM(context.Background(), entry, f.family.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func familyImage(zx81, zx80 byte) []byte {
	return append(bytes.Repeat([]byte{zx81}, 8192), bytes.Repeat([]byte{zx80}, 4096)...)
}

func TestTitleOfRetiredCoreMovesToFamilyCore(t *testing.T) {
	for _, test := range []struct {
		coreID, romID string
		romSize       int
		model         uint16
		want          []byte
	}{
		{"fes.zx80", "zx80-rom", 4096, 1, familyImage(0x11, 0x5a)},
		{"fes.ts1000", "ts1000-firmware", 8192, 2, familyImage(0x5a, 0x11)},
		{"fes.ts1500", "ts1500-firmware", 8192, 3, familyImage(0x5a, 0x11)},
	} {
		t.Run(test.coreID, func(t *testing.T) {
			ctx := context.Background()
			f := newFamilyCoreFixture(t, test.coreID, test.romID, test.romSize)
			f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", protocol.MachineROMID, familyImage(0x11, 0x11)), "")
			f.chooseROM(t, f.old.PackageID, test.romID, "", 0x5a, test.romSize)
			tape, _, err := f.ImportCoreMedia(ctx, 64, bytes.NewReader(make([]byte, 64)))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.SelectCoreEntryMedia(ctx, f.entry.GameID, f.old.PackageID, protocol.Zx81TapeUnit, "", protocol.CassetteRole, tape.MediaID); err != nil {
				t.Fatal(err)
			}

			f.moveToFamilyCore(ctx, f.entry)
			moved, err := f.CoreEntry(ctx, f.entry.GameID)
			if err != nil || moved.CoreID != "fes.zx81" || moved.PackageID != f.family.PackageID {
				t.Fatalf("title did not move: %+v %v", moved, err)
			}
			if slot, ok := moved.Slot(protocol.Zx81TapeUnit); !ok || slot.MediaID != tape.MediaID || moved.Title != "My machine" {
				t.Fatalf("title lost its tape or name: %+v", moved)
			}
			if got := f.client.settings[f.entry.GameID]; got != (protocol.MachineModelSettings{Model: test.model}) {
				t.Fatalf("model = %+v, want %d", got, test.model)
			}
			if got := f.launchROM(t); !bytes.Equal(got, test.want) {
				t.Fatalf("moved ROM image starts %x, second part %x", got[0], got[8192])
			}
		})
	}
}

func TestC64TitleMovesToFamilyCoreWithItsROM(t *testing.T) {
	for coreID, model := range map[string]uint16{"fes.c64": 0, "fes.c64-ntsc": 1, "fes.c64-early-ntsc": 2, "fes.c64-pal-n": 3, "fes.c64c": 4, "fes.c64c-ntsc": 5} {
		t.Run(coreID, func(t *testing.T) {
			ctx := context.Background()
			f := newFamilyCoreFixture(t, coreID, "c64-firmware", 36<<10)
			f.chooseROM(t, f.old.PackageID, "c64-firmware", "", 0x5a, 36<<10)
			f.moveToFamilyCore(ctx, f.entry)
			moved, err := f.CoreEntry(ctx, f.entry.GameID)
			if err != nil || moved.CoreID != "fes.c64" || moved.PackageID != f.family.PackageID {
				t.Fatalf("title did not move: %+v %v", moved, err)
			}
			if got := f.client.settings[f.entry.GameID]; got != (protocol.MachineModelSettings{Model: model}) {
				t.Fatalf("model = %+v, want %d", got, model)
			}
			if got := f.launchROM(t); !bytes.Equal(got, bytes.Repeat([]byte{0x5a}, 36<<10)) {
				t.Fatalf("title lost its ROM: starts %x", got[0])
			}
		})
	}
}

func TestTitleStaysOnRetiredCoreWhenItCannotMove(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.ts1000", "ts1000-firmware", 8192)
	f.client.refuse = true
	f.moveToFamilyCore(ctx, f.entry)
	if got, err := f.CoreEntry(ctx, f.entry.GameID); err != nil || got.CoreID != "fes.ts1000" || got.PackageID != f.old.PackageID {
		t.Fatalf("title moved without its model: %+v %v", got, err)
	}

	other := newFamilyCoreFixture(t, "fes.spectrum", "spectrum-firmware", 8192)
	if _, err := other.SelectCoreEntry(ctx, other.entry.GameID, other.old.PackageID, other.family.PackageID); err == nil {
		t.Fatal("an unrelated core's title moved to the ZX81 family")
	}
}

func TestFamilyROMTakesOneMachineAtATime(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.ts1000", "ts1000-firmware", 8192)
	f.moveToFamilyCore(ctx, f.entry)
	first := f.chooseROM(t, f.family.PackageID, protocol.MachineROMID, "", 0x81, 8192)
	if got := f.launchROM(t); !bytes.Equal(got, familyImage(0x81, 0xff)) {
		t.Fatalf("ZX81 ROM alone: starts %x, second part %x", got[0], got[8192])
	}
	second := f.chooseROM(t, f.family.PackageID, protocol.MachineROMID, first, 0x80, 4096)
	if got := f.launchROM(t); !bytes.Equal(got, familyImage(0x81, 0x80)) {
		t.Fatalf("both ROMs: starts %x, second part %x", got[0], got[8192])
	}
	media, _, err := f.ImportCoreMedia(ctx, 2048, bytes.NewReader(make([]byte, 2048)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.SelectCoreEntryROM(ctx, f.entry.GameID, f.family.PackageID, protocol.MachineROMID, second, media.MediaID); err == nil {
		t.Fatal("a ROM file of another size was accepted")
	}
}

func TestFamilyROMCarriesFromSingleROMPackage(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.zx81", protocol.MachineROMID, 8192)
	f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", protocol.MachineROMID, familyImage(0x11, 0x22)), "")
	f.chooseROM(t, f.old.PackageID, protocol.MachineROMID, "", 0x5a, 8192)
	if _, err := f.SelectCoreEntry(ctx, f.entry.GameID, f.old.PackageID, f.family.PackageID); err != nil {
		t.Fatal(err)
	}
	if got := f.launchROM(t); !bytes.Equal(got, familyImage(0x5a, 0x22)) {
		t.Fatalf("carried ROM image starts %x, second part %x", got[0], got[8192])
	}
}

func TestTapeFilePicksAModelThatLoadsIt(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.ts1000", "ts1000-firmware", 8192)
	f.moveToFamilyCore(ctx, f.entry)
	expected := ""
	for i, step := range []struct {
		name  string
		model uint16
	}{{"timex.p", 2}, {"zx80.o", 1}, {"other.o", 1}, {"zx81.P", 0}} {
		tape, _, err := f.ImportCoreMedia(ctx, 64, bytes.NewReader(bytes.Repeat([]byte{byte(i)}, 64)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.SelectCoreEntryMedia(ctx, f.entry.GameID, f.family.PackageID, protocol.Zx81TapeUnit, expected, protocol.CassetteRole, tape.MediaID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.SetCoreEntryMediaName(ctx, f.entry.GameID, f.family.PackageID, protocol.Zx81TapeUnit, tape.MediaID, step.name); err != nil {
			t.Fatal(err)
		}
		if got := f.client.settings[f.entry.GameID].Model; got != step.model {
			t.Fatalf("%s left model %d, want %d", step.name, got, step.model)
		}
		expected = tape.MediaID
	}
}

func TestLaunchPicksTheModelTheKitMissed(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.ts1000", "ts1000-firmware", 8192)
	f.moveToFamilyCore(ctx, f.entry)
	tape, _, err := f.ImportCoreMedia(ctx, 64, bytes.NewReader(make([]byte, 64)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.SelectCoreEntryMedia(ctx, f.entry.GameID, f.family.PackageID, protocol.Zx81TapeUnit, "", protocol.CassetteRole, tape.MediaID); err != nil {
		t.Fatal(err)
	}
	f.client.refuse = true
	if _, err := f.SetCoreEntryMediaName(ctx, f.entry.GameID, f.family.PackageID, protocol.Zx81TapeUnit, tape.MediaID, "zx80.o"); err != nil {
		t.Fatalf("the tape was not kept: %v", err)
	}
	if _, err := f.LaunchOn(ctx, f.entry.GameID, "", nil); err == nil || f.client.settings[f.entry.GameID].Model != 2 {
		t.Fatalf("launch with an unsaved model: %v", err)
	}
	f.client.refuse = false
	_, _ = f.LaunchOn(ctx, f.entry.GameID, "", nil)
	if got := f.client.settings[f.entry.GameID].Model; got != zx80Model {
		t.Fatalf("launch left model %d", got)
	}
}

func TestOldZX81TitleMovesToTheFamilyPackage(t *testing.T) {
	for name, fill := range map[string]byte{"bundled ROM": 0, "chosen ROM": 0x5a} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newFamilyCoreFixture(t, "fes.zx81", protocol.MachineROMID, 8192)
			f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.zx81", protocol.MachineROMID, familyImage(0x11, 0x22)), "")
			want := familyImage(0x11, 0x22)
			if fill != 0 {
				f.chooseROM(t, f.old.PackageID, protocol.MachineROMID, "", fill, 8192)
				want = familyImage(fill, 0x22)
			}
			if moved := f.moveToFamilyCore(ctx, f.entry); moved.PackageID != f.family.PackageID || moved.CoreID != "fes.zx81" {
				t.Fatalf("title did not move: %+v", moved)
			}
			if got := f.client.settings[f.entry.GameID]; got != (protocol.MachineModelSettings{}) {
				t.Fatalf("model = %+v", got)
			}
			if got := f.launchROM(t); !bytes.Equal(got, want) {
				t.Fatalf("moved ROM image starts %x, second part %x", got[0], got[8192])
			}
		})
	}
}

// spectrumImage is the 160 KiB image with one fill byte for each model's ROM.
func spectrumImage(fills [4]byte) []byte {
	var image []byte
	for i, kib := range []int{16, 32, 64, 48} {
		image = append(image, bytes.Repeat([]byte{fills[i]}, kib<<10)...)
	}
	return image
}

func (f familyCoreFixture) chooseMedia(t *testing.T, unit uint8, role, expected, name string, data []byte) string {
	t.Helper()
	ctx := context.Background()
	media, _, err := f.ImportCoreMedia(ctx, int64(len(data)), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.SelectCoreEntryMedia(ctx, f.entry.GameID, f.family.PackageID, unit, expected, role, media.MediaID); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if _, err := f.SetCoreEntryMediaName(ctx, f.entry.GameID, f.family.PackageID, unit, media.MediaID, name); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return media.MediaID
}

func TestSpectrumTitleMovesToFamilyCore(t *testing.T) {
	for _, test := range []struct {
		coreID string
		romKiB int
		model  uint16
		want   [4]byte
	}{
		{"fes.spectrum", 16, 0, [4]byte{0x5a, 2, 3, 0xff}},
		{"fes.spectrum128", 32, 1, [4]byte{1, 0x5a, 3, 0xff}},
		{"fes.spectrum-plus3", 64, 2, [4]byte{1, 2, 0x5a, 0xff}},
		{"fes.pentagon", 48, 3, [4]byte{1, 2, 3, 0x5a}},
	} {
		t.Run(test.coreID, func(t *testing.T) {
			ctx := context.Background()
			f := newFamilyCoreFixture(t, test.coreID, protocol.SpectrumFirmwareROMID, test.romKiB<<10)
			f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.spectrum", protocol.SpectrumFirmwareROMID, spectrumImage([4]byte{1, 2, 3, 0xff})), "")
			f.chooseROM(t, f.old.PackageID, protocol.SpectrumFirmwareROMID, "", 0x5a, test.romKiB<<10)
			f.moveToFamilyCore(ctx, f.entry)
			moved, err := f.CoreEntry(ctx, f.entry.GameID)
			if err != nil || moved.CoreID != "fes.spectrum" || moved.PackageID != f.family.PackageID {
				t.Fatalf("title did not move: %+v %v", moved, err)
			}
			if got := f.client.settings[f.entry.GameID]; got != (protocol.MachineModelSettings{Model: test.model}) {
				t.Fatalf("model = %+v, want %d", got, test.model)
			}
			if !bytes.Equal(f.launchROM(t), spectrumImage(test.want)) {
				t.Fatal("moved title has another ROM image")
			}
		})
	}
}

func TestSpectrumFilePicksAModelThatLoadsIt(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.spectrum128", protocol.SpectrumFirmwareROMID, 32<<10)
	f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.spectrum", protocol.SpectrumFirmwareROMID, spectrumImage([4]byte{1, 2, 3, 0xff})), "")
	f.moveToFamilyCore(ctx, f.entry)
	model := func() uint16 { return f.client.settings[f.entry.GameID].Model }

	f.client.settings[f.entry.GameID] = protocol.MachineModelSettings{}
	first := f.chooseMedia(t, 0, protocol.CassetteRole, "", "game.sna", sna48())
	if model() != 0 {
		t.Fatalf("a 48K snapshot picked model %d", model())
	}
	second := f.chooseMedia(t, 0, protocol.CassetteRole, first, "game128.sna", sna128())
	if model() != 1 {
		t.Fatalf("a 128K snapshot picked model %d", model())
	}
	f.chooseMedia(t, 0, protocol.CassetteRole, second, "game.tap", tap())
	if model() != 1 {
		t.Fatalf("a tape changed the model to %d", model())
	}

	disk := make([]byte, 160*4096)
	disk[8*256+227], disk[8*256+231] = 0x16, 0x10
	entry := func() catalog.CoreEntry {
		e, err := f.CoreEntry(ctx, f.entry.GameID)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	role := protocol.DiskRole
	chosen := f.chooseMedia(t, protocol.SpectrumDiskUnit, role, "", "demo.trd", disk)
	if model() != 1 {
		t.Fatalf("a TR-DOS disk picked model %d with no Pentagon ROM", model())
	}
	if err := mediaModelROM(entry(), f.family.Descriptor, f.launchROM(t)); err == nil || !strings.Contains(err.Error(), "49152-byte ROM") {
		t.Fatalf("a launch without the Pentagon ROM: %v", err)
	}
	if err := f.chosenModelROM(ctx, entry(), pentagonModel); err == nil {
		t.Fatal("the Pentagon was chosen without its ROM")
	}
	f.chooseROM(t, f.family.PackageID, protocol.SpectrumFirmwareROMID, "", 0x5a, 48<<10)
	if err := mediaModelROM(entry(), f.family.Descriptor, f.launchROM(t)); err != nil {
		t.Fatal(err)
	}
	disk[0] = 1
	f.chooseMedia(t, protocol.SpectrumDiskUnit, role, chosen, "demo.trd", disk)
	if model() != pentagonModel {
		t.Fatalf("a TR-DOS disk picked model %d", model())
	}
}

func TestLaunchRefusesASavedModelWhoseROMIsGone(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.spectrum128", protocol.SpectrumFirmwareROMID, 32<<10)
	f.LoadFirmware(ctx, bundledFirmwareFixture(t, "fes.spectrum", protocol.SpectrumFirmwareROMID, spectrumImage([4]byte{1, 2, 3, 0xff})), "")
	entry := f.moveToFamilyCore(ctx, f.entry)
	check := func() error { return f.launchModelROM(ctx, entry, f.family.Descriptor, f.launchROM(t)) }
	if err := check(); err != nil {
		t.Fatalf("the 128K has its ROM: %v", err)
	}
	custom := f.chooseROM(t, f.family.PackageID, protocol.SpectrumFirmwareROMID, "", 0x5a, 48<<10)
	f.client.settings[entry.GameID] = protocol.MachineModelSettings{Model: pentagonModel}
	if err := check(); err != nil {
		t.Fatalf("the Pentagon has its ROM: %v", err)
	}
	if _, err := f.SelectCoreEntryROM(ctx, entry.GameID, f.family.PackageID, protocol.SpectrumFirmwareROMID, custom, ""); err != nil {
		t.Fatal(err)
	}
	if err := check(); err == nil || !strings.Contains(err.Error(), "49152-byte ROM") {
		t.Fatalf("launch of a Pentagon with no ROM: %v", err)
	}
}

func TestLaunchOnNamedKitPreparesTheTitleThere(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.zx81", protocol.MachineROMID, 8192)
	named := &familyCoreClient{settings: map[string]protocol.MachineModelSettings{}, packageLibraryClient: f.client.packageLibraryClient}
	f.targets = append(f.targets, TargetConfig{Name: "kit-b", Address: "192.0.2.2", Enabled: true})
	f.targetClients["kit-b"] = named
	tape, _, err := f.ImportCoreMedia(ctx, 64, bytes.NewReader(make([]byte, 64)))
	if err != nil {
		t.Fatal(err)
	}
	launch := func() catalog.CoreEntry {
		_, _ = f.LaunchOn(ctx, f.entry.GameID, "kit-b", nil)
		entry, err := f.CoreEntry(ctx, f.entry.GameID)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	if entry := launch(); entry.PackageID != f.family.PackageID {
		t.Fatalf("title did not move: %+v", entry)
	}
	if _, err := f.SelectCoreEntryMedia(ctx, f.entry.GameID, f.family.PackageID, protocol.Zx81TapeUnit, "", protocol.CassetteRole, tape.MediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetCoreEntryMediaName(ctx, f.entry.GameID, f.family.PackageID, protocol.Zx81TapeUnit, tape.MediaID, "zx80.o"); err != nil {
		t.Fatal(err)
	}
	selected := f.client.settings[f.entry.GameID]
	launch()
	if got := named.settings[f.entry.GameID].Model; got != zx80Model {
		t.Fatalf("launch left model %d on the named kit", got)
	}
	if f.client.settings[f.entry.GameID] != selected {
		t.Fatal("launch changed the selected kit")
	}
}

func TestPlacedLaunchMovesTheTitleOnTheChosenKit(t *testing.T) {
	ctx := context.Background()
	f := newFamilyCoreFixture(t, "fes.ts1000", "ts1000-firmware", 8192)
	placed := &familyCoreClient{settings: map[string]protocol.MachineModelSettings{},
		packageLibraryClient: &packageLibraryClient{fakeServiceClient: &fakeServiceClient{
			statusResult: protocol.Status{State: protocol.StateIdle}, meshLeaseGeneration: "gen-owned"}}}
	f.targets = append(f.targets, TargetConfig{Name: "kit-b", TargetID: "node-b", Address: "http://192.0.2.2:8182", Enabled: true})
	f.targetClients["kit-b"] = placed
	f.SetMeshExecuteSession(MeshExecuteSession{Entry: func(id string) (meshcontent.Entry, bool) {
		entry, _ := fpgaMeshEntry(id)
		current, err := f.CoreEntry(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		entry.Slots[0] = meshcontent.PackageSlot(meshcontent.PackageABI{PackageID: current.PackageID, ABI: "fes.application", Major: 1})
		return entry, true
	}})
	f.SetMeshPlacementAsk(&MeshPlacementAsk{Candidates: []meshplace.Candidate{placeFPGACandidate("node-b", true)}})
	_, err := f.LaunchOn(ctx, f.entry.GameID, "", nil)
	if errors.Is(err, ErrLaunchSnapshot) || errors.Is(err, meshcontent.ErrUnboundNode) {
		t.Fatalf("the move was refused as drift: %v", err)
	}
	if entry, err := f.CoreEntry(ctx, f.entry.GameID); err != nil || entry.PackageID != f.family.PackageID {
		t.Fatalf("title did not move: %+v, %v", entry, err)
	}
	if got, ok := placed.settings[f.entry.GameID]; !ok || got.Model != 2 {
		t.Fatalf("placed kit has model %+v", got)
	}
	if _, ok := f.client.settings[f.entry.GameID]; ok {
		t.Fatal("the model was saved on the kit placement left")
	}
}
