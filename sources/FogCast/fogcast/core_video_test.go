package fogcast

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const videoFirmwareID = "atari-st-firmware"

// libraryVideoFixture is an Atari ST package with a linkable firmware ROM, its
// firmware, and parts sealed for it: Direct, Scanlines, and a slot 1 card.
// These are valid encoded FPGA fixtures, so tests exercise the actual frame
// linker and canonical transport, without depending on a local Quartus build.
func libraryVideoFixture(t *testing.T) (raw, firmware []byte, assets []expansion.Asset) {
	t.Helper()
	raw, firmware = apple2LibraryPackageFixture(t, true, func(text string) string {
		return strings.ReplaceAll(text, "apple2", "atari-st") + "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n\n[[interfaces]]\nid = \"fes.fabric.video.raster-rgb888\"\nmajor = 1\nminor = 0\nrequired = false\n"
	})
	staged, err := corepackage.Stage(context.Background(), t.TempDir(), int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	cart := misterossROMFixture(t, "blank.rbf")
	sha := staged.Descriptor.Payload.SHA256
	for i := 0; i < 3; i++ {
		slot, mapping, index := expansion.VideoSlot, expansion.AtariStVideoMap, 0
		if i == 2 {
			slot, mapping, index = expansion.AtariStSlot, expansion.AtariStMap, 1
		}
		asset, err := expansion.NewAsset(expansion.Manifest{CartSHA256: sha, CartSize: int64(len(cart)), Device: expansion.Device, Format: 1,
			Map: mapping, RecipeSHA256: strings.Repeat(fmt.Sprintf("%x", i+10), 64), Revision: strings.Repeat("c", 40), ShellBuildID: staged.Descriptor.Build.ID,
			ShellPackageID: staged.PackageID, ShellSHA256: sha, Slot: slot, SlotIndex: index, SlotMajor: 1}, cart)
		if err != nil {
			t.Fatal(err)
		}
		assets = append(assets, asset)
	}
	return raw, firmware, assets
}

// libraryVideoClient stages a launch as the kit does and reports what it got.
type libraryVideoClient struct {
	*defaultMediaPackageClient
	generation   uint64
	firmware     string
	lostResponse bool
	wrongReceipt bool
}

func newLibraryVideoClient(t *testing.T, base *defaultMediaPackageClient, inspection corepackage.Inspection, generation uint64) *libraryVideoClient {
	t.Helper()
	c := &libraryVideoClient{defaultMediaPackageClient: base, generation: generation}
	root := t.TempDir()
	base.coreLoad = func(ctx context.Context, size int64, body io.Reader) (protocol.Status, error) {
		staged, err := corepackage.StageROMInput(ctx, root, size, body)
		if err != nil {
			return protocol.Status{}, err
		}
		defer staged.Cleanup()
		if staged.PackageID != inspection.PackageID || staged.ROMLink == nil {
			return protocol.Status{}, errors.New("wrong parts identity")
		}
		status := coreEntryActiveStatus(inspection, c.generation, false)
		pkg := status.CorePackage
		pkg.CoreID, pkg.PersistenceMode = inspection.Descriptor.Core.ID, "volatile"
		pkg.ROMLink, pkg.PartsComposition = staged.ROMLink, staged.PartsComposition
		pkg.ActiveInterfaces = append(pkg.ActiveInterfaces, protocol.RuntimeInterface{ID: protocol.AtariStFloppyInterface().ID, Major: 1},
			protocol.RuntimeInterface{ID: protocol.AtariStFloppyWriteInterface().ID, Major: 1})
		pkg.MediaUnits = []protocol.MediaUnitStatus{{Interface: protocol.AtariStFloppyInterface(), MinBytes: uint32(protocol.AtariStFloppyBytes),
			MaxBytes: uint32(protocol.AtariStFloppyBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty}}
		c.firmware = staged.ROMLink.SourceSHA256
		if c.wrongReceipt {
			tuple := *pkg.PartsComposition
			tuple.PayloadSHA256 = strings.Repeat("f", 64)
			pkg.PartsComposition = &tuple
		}
		c.statusResult, c.mediaStatus = status, status
		if c.lostResponse {
			return protocol.Status{}, errors.New("load response lost")
		}
		return status, nil
	}
	base.stopFn = func(context.Context) (protocol.Status, error) {
		c.statusResult = protocol.Status{State: protocol.StateIdle}
		return c.statusResult, nil
	}
	return c
}

func importVideoFixture(t *testing.T, s *Service, asset expansion.Asset, profile string) catalog.CoreVideoPart {
	t.Helper()
	var buf bytes.Buffer
	if err := asset.Write(&buf); err != nil {
		t.Fatal(err)
	}
	row, err := s.ImportCoreVideoPart(context.Background(), int64(buf.Len()), &buf, profile)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func importVideoCPUFixture(t *testing.T, s *Service, asset expansion.Asset) {
	t.Helper()
	var archive bytes.Buffer
	if err := asset.Write(&archive); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportCoreExpansion(context.Background(), int64(archive.Len()), &archive); err != nil {
		t.Fatal(err)
	}
}

func bindVideoFirmware(t *testing.T, s *Service, entry catalog.CoreEntry, firmware []byte) string {
	t.Helper()
	m, _, err := s.ImportCoreMedia(context.Background(), int64(len(firmware)), bytes.NewReader(firmware))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryROM(context.Background(), entry.GameID, entry.PackageID, videoFirmwareID, "", m.MediaID); err != nil {
		t.Fatal(err)
	}
	return m.MediaID
}

func TestLibraryVideoPreferenceLaunchesExactPartsWithCard(t *testing.T) {
	ctx := context.Background()
	raw, firmware, assets := libraryVideoFixture(t)
	s, base, entry, inspection := newCoreEntryLaunchFixture(t, raw, "Video library fixture", 30*time.Second)
	s.targets[0].Enabled = true
	s.targets[0].Address = "http://example.invalid:8182"
	s.targets[0].Agent = "test-token"
	c := newLibraryVideoClient(t, base, inspection, 9)
	video := importVideoFixture(t, s, assets[1], "scanlines")
	importVideoCPUFixture(t, s, assets[2])
	if _, err := s.SelectCoreEntrySlotExpansion(ctx, entry.GameID, entry.PackageID, 1, "", assets[2].ID); err != nil {
		t.Fatal(err)
	}
	firmwareID := bindVideoFirmware(t, s, entry, firmware)
	profile := "scanlines"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	s.targetClients[s.selectedTarget] = c
	choices, err := s.CoreEntryVideo(ctx, entry.GameID)
	if err != nil || choices.PartID != video.PartID || choices.Builtin || choices.EffectiveProfile != profile {
		t.Fatalf("choices=%+v err=%v", choices, err)
	}
	c.lostResponse = true
	response, err := s.Launch(ctx, entry.GameID, nil)
	if err != nil {
		t.Fatalf("launch: %v core=%d stop=%d status=%+v", err, c.coreCalls, c.stopCalls, c.statusResult)
	}
	want, err := corepackage.ComposePartsArchive(ctx, raw, []expansion.Asset{assets[1], assets[2]})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(response.Status.CorePackage.PartsComposition, &want.Composition) || c.coreCalls != 1 || c.firmware != firmwareID {
		t.Fatalf("wrong library composition: %+v calls=%d firmware=%s", response.Status.CorePackage, c.coreCalls, c.firmware)
	}
	profile = "direct"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	if c.coreCalls != 1 || c.stopCalls != 0 || c.statusResult.CorePackage.PartsComposition.ID != want.Composition.ID {
		t.Fatal("preference change modified the active session")
	}
	if _, err := s.Stop(ctx); err != nil {
		t.Fatalf("stop: %v clients=%T targets=%+v", err, s.targetClients[s.selectedTarget], s.targets)
	}
	if c.stopCalls != 1 {
		t.Fatalf("Stop calls=%d", c.stopCalls)
	}
	importVideoFixture(t, s, assets[0], "direct")
	c.generation = 10
	response, err = s.Launch(ctx, entry.GameID, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err = corepackage.ComposePartsArchive(ctx, raw, []expansion.Asset{assets[0], assets[2]})
	if err != nil {
		t.Fatal(err)
	}
	if c.coreCalls != 2 || response.Status.CorePackage.Generation != 10 ||
		!reflect.DeepEqual(response.Status.CorePackage.PartsComposition, &want.Composition) {
		t.Fatalf("relaunch did not apply the saved preference: %+v", response.Status)
	}
}

func TestLibraryVideoRejectsUnsupportedShellMarkers(t *testing.T) {
	const marker = "id = \"fes.fabric.video.raster-rgb888\"\nmajor = 1\nminor = 0\nrequired = false\n"
	for name, change := range map[string][2]string{
		"major":    {marker, strings.Replace(marker, "major = 1", "major = 2", 1)},
		"required": {marker, strings.Replace(marker, "required = false", "required = true", 1)},
		"no bus":   {"fes.expansion.atari-st-bus", "fes.expansion.unknown-bus"},
	} {
		t.Run(name, func(t *testing.T) {
			raw, firmware := apple2LibraryPackageFixture(t, true, func(text string) string {
				return strings.Replace(strings.ReplaceAll(text, "apple2", "atari-st")+"\n[[interfaces]]\n"+marker, change[0], change[1], 1)
			})
			s, client, entry, _ := newCoreEntryLaunchFixture(t, raw, "Unsupported video contract")
			bindVideoFirmware(t, s, entry, firmware)
			if _, err := s.CoreEntryVideo(context.Background(), entry.GameID); err == nil {
				t.Fatal("unsupported video contract advertised built-in output")
			}
			if _, err := s.Launch(context.Background(), entry.GameID, nil); err == nil || client.coreCalls != 0 || client.stopCalls != 0 || client.mediaCalls != 0 {
				t.Fatalf("unsupported video contract reached target mutation: %v", err)
			}
		})
	}
}

type damagedVideoCatalog struct {
	*catalog.Store
	damaged string
}

func (c *damagedVideoCatalog) ReadCoreVideoPart(ctx context.Context, id string) (expansion.Asset, error) {
	if id == c.damaged {
		return expansion.Asset{}, catalog.ErrInvalidCoreVideoPart
	}
	return c.Store.ReadCoreVideoPart(ctx, id)
}

func TestLibraryVideoFallbackAndDamagedSelectedPartPreserveOwner(t *testing.T) {
	ctx := context.Background()
	raw, firmware, assets := libraryVideoFixture(t)
	s, base, entry, inspection := newCoreEntryLaunchFixture(t, raw, "Video admission", 30*time.Second)
	bindVideoFirmware(t, s, entry, firmware)
	profile := "scanlines"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	v, err := s.CoreEntryVideo(ctx, entry.GameID)
	if err != nil || !v.Builtin || !v.Choices[0].Available || v.EffectiveProfile != "direct" || v.FallbackReason == "" {
		t.Fatalf("missing build fallback=%+v err=%v", v, err)
	}
	direct := importVideoFixture(t, s, assets[0], "direct")
	v, err = s.CoreEntryVideo(ctx, entry.GameID)
	if err != nil || v.Builtin || v.PartID != direct.PartID || v.FallbackReason == "" {
		t.Fatalf("part fallback=%+v err=%v", v, err)
	}
	c := newLibraryVideoClient(t, base, inspection, 3)
	s.targetClients[s.selectedTarget] = c
	if _, err := s.Launch(ctx, entry.GameID, nil); err != nil {
		t.Fatal(err)
	}
	prior := c.statusResult
	s.catalog = &damagedVideoCatalog{Store: s.catalog.(*catalog.Store), damaged: direct.PartID}
	if _, err := s.Launch(ctx, entry.GameID, nil); err == nil {
		t.Fatal("damaged part silently fell back")
	}
	if c.coreCalls != 1 || c.stopCalls != 0 || !reflect.DeepEqual(c.statusResult, prior) {
		t.Fatal("rejected launch modified the retained owner")
	}
	v, err = s.CoreEntryVideo(ctx, entry.GameID)
	if err != nil || v.Choices[0].Available || v.Choices[0].Reason == "" {
		t.Fatalf("damaged choice=%+v err=%v", v, err)
	}
	// An installed but damaged preferred Scanlines must not fall back
	// to a healthy Direct part either.
	scanlines := importVideoFixture(t, s, assets[1], "scanlines")
	s.catalog.(*damagedVideoCatalog).damaged = scanlines.PartID
	if _, err := s.Launch(ctx, entry.GameID, nil); err == nil || c.coreCalls != 1 || c.stopCalls != 0 || !reflect.DeepEqual(c.statusResult, prior) {
		t.Fatalf("damaged preferred part substituted Direct or changed owner: %v", err)
	}
}

func TestLibraryVideoRejectsDifferentFullTupleAndCleansUp(t *testing.T) {
	ctx := context.Background()
	raw, firmware, assets := libraryVideoFixture(t)
	s, base, entry, inspection := newCoreEntryLaunchFixture(t, raw, "Wrong video receipt", 30*time.Second)
	bindVideoFirmware(t, s, entry, firmware)
	importVideoFixture(t, s, assets[0], "direct")
	c := newLibraryVideoClient(t, base, inspection, 4)
	c.wrongReceipt = true
	s.targetClients[s.selectedTarget] = c
	if _, err := s.Launch(ctx, entry.GameID, nil); err == nil {
		t.Fatal("accepted changed parts tuple")
	}
	if c.coreCalls != 1 || c.stopCalls != 1 || c.mediaCalls != 0 {
		t.Fatalf("mismatch cleanup calls core=%d stop=%d media=%d", c.coreCalls, c.stopCalls, c.mediaCalls)
	}
}

func TestLibraryVideoUnmarkedCoreUsesBuiltinDirect(t *testing.T) {
	s, _, entry, _ := newCoreEntryLaunchFixture(t, libraryPackageFixture(t, "0.1.0"), "Pong")
	profile := "scanlines"
	if err := s.PatchLibrarySettings(context.Background(), LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	v, err := s.CoreEntryVideo(context.Background(), entry.GameID)
	if err != nil || !v.Builtin || v.EffectiveProfile != "direct" || v.Choices[1].Available || v.FallbackReason == "" {
		t.Fatalf("unmarked core=%+v err=%v", v, err)
	}
}

func TestLibraryVideoSettingsPersistValidateAndPreservePartialPatches(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "library-settings.json")
	newSettingsService := func() *Service {
		return newService(Config{}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{}, WithLibraryOverlayPath(path))
	}
	s := newSettingsService()
	if s.LibrarySettings().VideoProfile != "direct" {
		t.Fatal("default is not direct")
	}
	profile := "scanlines"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	seconds := 17
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{AttractIdleSeconds: &seconds}); err != nil {
		t.Fatal(err)
	}
	if got := newSettingsService().LibrarySettings(); got.VideoProfile != profile || got.AttractIdleSeconds != seconds {
		t.Fatalf("reloaded=%+v", got)
	}
	before, _ := os.ReadFile(path)
	profile = "crt"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err == nil {
		t.Fatal("unsupported profile accepted")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) || s.LibrarySettings().VideoProfile != "scanlines" {
		t.Fatal("invalid settings changed persisted preference")
	}
	if _, _, err := loadLibraryOverlay(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"video_profile":"crt"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadLibraryOverlay(path); err == nil {
		t.Fatal("invalid persisted profile accepted")
	}
}
