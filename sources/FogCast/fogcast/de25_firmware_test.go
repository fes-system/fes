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
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// de25UploadPackageFixture is the shared mailbox-upload fixture rewritten into
// the descriptor the DE25 runtime admits for one standard machine. Nothing
// exports such a package yet.
func de25UploadPackageFixture(t *testing.T, core string, size int) []byte {
	t.Helper()
	root := "../corepackage/testdata/core-bundle-v3/"
	read := func(name string) []byte {
		raw, err := os.ReadFile(root + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// The PC/XT's 72 KiB image has no shared fixture: it is the 64 KiB one
	// with the size, and the map's length and digest, rewritten.
	source := size
	if size == 73728 {
		source = 65536
	}
	text := string(read(fmt.Sprintf("manifests/valid-nano-upload-%d.toml", source)))
	mapping := read(fmt.Sprintf("maps/valid-nano-upload-%d.json", source))
	if source != size {
		before := fmt.Sprintf("\"source_size\":%d}\n", source)
		if !bytes.HasSuffix(mapping, []byte(before)) {
			t.Fatal("fixture map layout changed")
		}
		original := mapping
		mapping = append(bytes.TrimSuffix(append([]byte(nil), mapping...), []byte(before)), fmt.Sprintf("\"source_size\":%d}\n", size)...)
		for old, replacement := range map[string]string{
			fmt.Sprintf("source_size = %d\n", source):               fmt.Sprintf("source_size = %d\n", size),
			fmt.Sprintf("size = %d\n", len(original)):               fmt.Sprintf("size = %d\n", len(mapping)),
			fmt.Sprintf("sha256 = \"%x\"", sha256.Sum256(original)): fmt.Sprintf("sha256 = \"%x\"", sha256.Sum256(mapping)),
		} {
			if strings.Count(text, old) != 1 {
				t.Fatal("fixture manifest lacks", old)
			}
			text = strings.Replace(text, old, replacement, 1)
		}
	}
	start, end := strings.Index(text, "[[interfaces]]"), strings.Index(text, "[build]")
	if start < 0 || end < start {
		t.Fatal("fixture manifest layout changed")
	}
	interfaces := ""
	add := func(id string, major, minor int) {
		interfaces += fmt.Sprintf("[[interfaces]]\nid = %q\nmajor = %d\nminor = %d\nrequired = true\n\n", id, major, minor)
	}
	for _, id := range []string{"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.gamepad.ports",
		"fes.audio.pcm-s16-stereo-48k", "fes.video.session-display", "fes.fabric.video.display-plane"} {
		add(id, 1, 0)
	}
	add("fes.fabric.de25-scanout", 1, 3)
	if core == "fes.atari-st" {
		for _, id := range []string{"fes.mouse.relative", "fes.media.atari-st-floppy", "fes.media.atari-st-floppy-write",
			"fes.media.atari-st-floppy-geometry"} {
			add(id, 1, 0)
		}
	} else if core == pcxtCoreID {
		add("fes.media.pcxt-floppy", 1, 0)
		add("fes.media.pcxt-floppy-write", 1, 0)
	} else if core == "fes.amiga" {
		for _, id := range []string{"fes.mouse.relative", "fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.fabric.de25-ata-paged",
			"fes.media.ata-disk", "fes.media.pc-floppy", "fes.media.pc-floppy-adf"} {
			add(id, 1, 0)
		}
	} else if core == "fes.amiga-cd32" {
		for _, id := range []string{"fes.memory.hps-ddr", "fes.fabric.de25-hps-window", "fes.media.atapi-cd"} {
			add(id, 1, 0)
		}
	} else {
		add("fes.media.spectrum-tape", 2, 0)
	}
	text = text[:start] + interfaces + text[end:]
	// The PC/XT's floppy and the Amiga's disks are fes.computer 1.1
	// interfaces; the other fixture machines are built at 1.0.
	if core == "fes.pcxt-dos" || strings.HasPrefix(core, "fes.amiga") {
		text = strings.Replace(text, "id = \"fes.simple-game\"\nmajor = 1\nminor = 0\n", "id = \"fes.simple-game\"\nmajor = 1\nminor = 1\n", 1)
	}
	for old, replacement := range map[string]string{
		`id = "fes.pong"`:                   fmt.Sprintf("id = %q", core),
		`programming_profile = "fes-gp-v1"`: `programming_profile = "de25-linux-computer-v1"`,
		`id = "fes.simple-game"`:            `id = "fes.computer"`,
	} {
		if !strings.Contains(text, old) {
			t.Fatal("fixture manifest lacks", old)
		}
		text = strings.Replace(text, old, replacement, 1)
	}
	return libraryROMPackageArchive(t, []byte(text), read("payloads/fes-fixture.rbf"), mapping)
}

// A DE25 Spectrum or Atari ST needs its ROM like the DE10 packages do: the
// title is blocked until one of the sealed size is chosen, and the launch
// then sends the ROM source, which the kit stages for the runtime to upload.
func TestDE25FirmwareUploadTitleNeedsItsROMThenSendsTheSource(t *testing.T) {
	for _, machine := range []struct {
		core string
		size int
	}{{"fes.spectrum", 16384}, {"fes.spectrum", 32768}, {"fes.atari-st", 196608}} {
		t.Run(fmt.Sprint(machine.core, "-", machine.size), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
			if err != nil {
				t.Fatal(err)
			}
			client := &defaultMediaPackageClient{packageLibraryClient: &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}}
			s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
			s.corePackages = packages
			linker := &forbiddenHostROMLinker{}
			s.SetMachineROMLinker(linker)
			archive := de25UploadPackageFixture(t, machine.core, machine.size)
			installed, _, err := s.ImportCorePackage(ctx, int64(len(archive)), bytes.NewReader(archive))
			if err != nil {
				t.Fatal(err)
			}
			d := installed.Descriptor
			if !corepackage.FirmwareUpload(d) {
				t.Fatal("fixture is not a firmware-upload package")
			}
			entry, err := s.CreateCoreEntry(ctx, "DE25 title", installed.PackageID)
			if err != nil {
				t.Fatal(err)
			}
			readiness, err := s.CoreCompositions(ctx, []string{entry.GameID})
			missing := readiness[entry.GameID]
			if err != nil || !missing.FirmwareRequired || missing.FirmwareReady || missing.ROMRequired ||
				missing.ROMRole != protocol.FirmwareRole || missing.ROMSourceSize != int64(machine.size) {
				t.Fatalf("readiness without a ROM: %+v %v", missing, err)
			}
			game := hostclient.Game{State: "available", RootOnline: true, Launchable: true, FirmwareRequired: missing.FirmwareRequired, FirmwareReady: missing.FirmwareReady, ROMRole: missing.ROMRole}
			if game.LaunchBlock() != hostclient.LaunchMissingFirmware {
				t.Fatalf("title without its ROM is not blocked on firmware: %q", game.LaunchBlock())
			}
			if _, err = s.Launch(ctx, entry.GameID, nil); err == nil || client.coreCalls != 0 {
				t.Fatal("title without its ROM launched or contacted the kit", err)
			}
			// Another machine's image size is not this package's ROM.
			other := 32768
			if machine.size == other {
				other = 16384
			}
			wrong, _, err := store.ImportCoreMedia(ctx, bytes.Repeat([]byte{0x33}, other))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, d.ROM.ID, "", wrong.MediaID); err == nil {
				t.Fatal("wrong-size ROM selected")
			}
			rom := bytes.Repeat([]byte{0x5a}, machine.size)
			media, _, err := store.ImportCoreMedia(ctx, rom)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, d.ROM.ID, "", media.MediaID); err != nil {
				t.Fatal(err)
			}
			readiness, err = s.CoreCompositions(ctx, []string{entry.GameID})
			selected := readiness[entry.GameID]
			if err != nil || !selected.FirmwareRequired || !selected.FirmwareReady || selected.ROMMediaID != media.MediaID {
				t.Fatalf("readiness with a ROM: %+v %v", selected, err)
			}
			staging := t.TempDir()
			var link corepackage.ROMLinkIdentity
			client.coreLoad = func(_ context.Context, size int64, r io.Reader) (protocol.Status, error) {
				body, err := io.ReadAll(r)
				if err != nil || int64(len(body)) != size {
					t.Fatal("transport size mismatch", err)
				}
				// The kit's own staging of this envelope: the ROM source
				// beside the unchanged package, and no programmed bitstream.
				staged, err := corepackage.StageROMInputBytes(ctx, staging, body)
				if err != nil {
					t.Fatal(err)
				}
				defer staged.Cleanup()
				delivered, err := os.ReadFile(staged.FirmwarePath)
				if err != nil || !bytes.Equal(delivered, rom) || staged.ProgrammedPath != "" || staged.PackageID != entry.PackageID {
					t.Fatal("kit did not stage the selected ROM source", err)
				}
				link = *staged.ROMLink
				core := d.Core.ID
				return protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core, CorePackage: &protocol.CorePackageStatus{
					PackageID: entry.PackageID, Generation: 4, ABI: protocol.RuntimeContract{ID: d.ABI.ID, Major: 1}, BuildID: d.Build.ID, ROMLink: &link}}, nil
			}
			response, err := s.Launch(ctx, entry.GameID, nil)
			if err != nil || response.Status.GameID == nil || *response.Status.GameID != entry.GameID {
				t.Fatalf("launch %+v %v", response, err)
			}
			if client.coreCalls != 1 || linker.calls != 0 || link.SourceSHA256 != media.MediaID ||
				link.ProgrammedSHA256 != d.Payload.SHA256 || link.ProgrammedSize != d.Payload.Size {
				t.Fatalf("loads=%d host links=%d receipt=%+v", client.coreCalls, linker.calls, link)
			}
		})
	}
}

// The DE25 PC/XT uploads its BIOS. A title with no disk of its own starts
// from the bundled FreeDOS disk, which rides in the firmware launch bound to
// the title, as the format-2 PC/XT's does in its own transport.
func TestDE25PcxtTitleStartsFromTheBundledDiskBesideItsFirmware(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	client := &defaultMediaPackageClient{packageLibraryClient: &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages
	s.SetMachineROMLinker(&forbiddenHostROMLinker{})
	archive := de25UploadPackageFixture(t, pcxtCoreID, 73728)
	installed, _, err := s.ImportCorePackage(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if !corepackage.FirmwareUpload(installed.Descriptor) || installed.Descriptor.ABI != (corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 1}) {
		t.Fatalf("fixture is not the DE25 PC/XT: %+v", installed.Descriptor.ABI)
	}
	entry, err := s.CreateCoreEntry(ctx, "DE25 PC/XT", installed.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	rom, _, err := store.ImportCoreMedia(ctx, bytes.Repeat([]byte{0x5a}, 73728))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, installed.Descriptor.ROM.ID, "", rom.MediaID); err != nil {
		t.Fatal(err)
	}
	boot := freeDOSLike(t)
	bundle := t.TempDir()
	addBundledDisk(t, bundle, pcxtCoreID, boot)
	s.LoadFirmware(ctx, bundle, "")
	var body []byte
	client.coreLoad = func(_ context.Context, _ int64, r io.Reader) (protocol.Status, error) {
		body, _ = io.ReadAll(r)
		return protocol.Status{}, errors.New("test kit loads nothing")
	}
	_, _ = s.Launch(ctx, entry.GameID, nil)
	if body == nil {
		t.Fatal("nothing was sent to the kit")
	}
	staged, err := corepackage.StageROMInputBytes(ctx, t.TempDir(), body)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	if staged.FirmwarePath == "" || staged.InitialMedia == nil {
		t.Fatalf("the firmware launch carried no start disk: %+v", staged.InitialMedia)
	}
	disk, err := os.ReadFile(staged.InitialMedia.Path)
	if err != nil || !bytes.Equal(disk, boot) {
		t.Fatalf("start disk is not the bundled one: %v", err)
	}
	want := corepackage.StagedInitialMedia{InterfaceID: protocol.PcxtFloppyInterface().ID, GameID: entry.GameID,
		BaseMediaID: fmt.Sprintf("%x", sha256.Sum256(boot)), Unit: protocol.PcxtFloppyUnit, Path: staged.InitialMedia.Path, Size: protocol.PcxtFloppyBytes}
	if *staged.InitialMedia != want {
		t.Fatalf("start disk binding %+v, want %+v", *staged.InitialMedia, want)
	}
}

// firmwareDisksClient records the ROM transport of a machine launch.
type firmwareDisksClient struct {
	*floppyMachineClient
	body []byte
}

func (c *firmwareDisksClient) LoadLibraryMachineCore(_ context.Context, _ int64, r io.Reader, _ string, b protocol.LibraryMachineBinding) (protocol.Status, error) {
	c.loads++
	c.binding = b
	c.body, _ = io.ReadAll(r)
	return protocol.Status{}, errors.New("test kit loads nothing")
}

// amigaTitle is a library title of an uploaded-ROM Amiga package with its Kickstart selected.
func amigaTitle(t *testing.T, core string) (*Service, *catalog.Store, *firmwareDisksClient, catalog.CoreEntry, []byte) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenContext(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	packages, err := corepackage.NewStore(filepath.Join(root, "packages"))
	if err != nil {
		t.Fatal(err)
	}
	base := &defaultMediaPackageClient{packageLibraryClient: &packageLibraryClient{fakeServiceClient: &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateIdle}}}}
	client := &firmwareDisksClient{floppyMachineClient: &floppyMachineClient{defaultMediaPackageClient: base, staged: map[string][]byte{}}}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.corePackages = packages
	s.SetMachineROMLinker(&forbiddenHostROMLinker{})
	archive := de25UploadPackageFixture(t, core, 262144)
	installed, _, err := s.ImportCorePackage(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.CreateCoreEntry(ctx, "Workbench", installed.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	rom := bytes.Repeat([]byte{0x5a}, 262144)
	kickstart, _, err := store.ImportCoreMedia(ctx, rom)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, installed.Descriptor.ROM.ID, "", kickstart.MediaID); err != nil {
		t.Fatal(err)
	}
	return s, store, client, entry, rom
}

// An Amiga title sends its Kickstart in the ROM transport, and its hard disk
// and floppies as staged images bound to the game. Without disks it is an
// ordinary uploaded-ROM launch.
func TestDE25UploadedROMLaunchCarriesTheHardDiskAndFloppies(t *testing.T) {
	ctx := context.Background()
	s, store, client, entry, rom := amigaTitle(t, "fes.amiga")
	plain := false
	client.coreLoad = func(_ context.Context, _ int64, r io.Reader) (protocol.Status, error) {
		plain = true
		return protocol.Status{}, errors.New("test kit loads nothing")
	}
	_, err := s.Launch(ctx, entry.GameID, nil)
	if !plain || client.loads != 0 {
		t.Fatalf("a launch without disks: plain=%v machine loads=%d: %v", plain, client.loads, err)
	}
	// An Amiga hard disk starts with a rigid disk block, not a PC partition table.
	drive := make([]byte, 4<<20)
	copy(drive, "RDSK")
	hard, _, err := store.ImportHardDiskMediaStream(ctx, int64(len(drive)), bytes.NewReader(drive))
	if err != nil {
		t.Fatal(err)
	}
	adf := bytes.Repeat([]byte{0xf6}, 901120)
	copy(adf, "DOS")
	floppy, _, err := s.ImportCoreMedia(ctx, int64(len(adf)), bytes.NewReader(adf))
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range []struct {
		unit     uint8
		role, id string
	}{{protocol.AtaDiskUnit, protocol.HardDiskRole, hard.MediaID}, {protocol.PcFloppyUnitB, protocol.FloppyRole, floppy.MediaID}} {
		if _, err = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, slot.unit, "", slot.role, slot.id); err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.Launch(ctx, entry.GameID, nil)
	b := client.binding
	if client.loads != 1 || b.GameID != entry.GameID || b.Disk == nil || b.Disk.SHA256 != hard.MediaID || b.CD != nil ||
		len(b.Floppies) != 1 || b.Floppies[0] != (protocol.StagedFloppy{Unit: protocol.PcFloppyUnitB, SHA256: floppy.MediaID, Size: 901120}) {
		t.Fatalf("loads=%d binding %+v: %v", client.loads, b, err)
	}
	if !bytes.Equal(client.staged[hard.MediaID], drive) || !bytes.Equal(client.staged[floppy.MediaID], adf) {
		t.Fatal("the disks were not staged on the kit")
	}
	staged, err := corepackage.StageROMInputBytes(ctx, t.TempDir(), client.body)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	sent, err := os.ReadFile(staged.FirmwarePath)
	if err != nil || !bytes.Equal(sent, rom) || staged.InitialMedia != nil {
		t.Fatalf("the launch did not carry the ROM alone: %v", err)
	}
}

// A CD32 has a CD drive and no hard disk. Its disc is staged and bound to the
// game too, and is not sent as media after the start.
func TestDE25UploadedROMLaunchCarriesTheCD(t *testing.T) {
	ctx := context.Background()
	s, _, client, entry, rom := amigaTitle(t, "fes.amiga-cd32")
	iso := bytes.Repeat([]byte{0xcd}, 4096)
	disc, _, err := s.ImportCdMedia(ctx, int64(len(iso)), bytes.NewReader(iso))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtapiCdUnit, "", protocol.CDRole, disc.MediaID); err != nil {
		t.Fatal(err)
	}
	_, err = s.Launch(ctx, entry.GameID, nil)
	b := client.binding
	if client.loads != 1 || b.GameID != entry.GameID || b.Disk != nil || len(b.Floppies) != 0 || b.CD == nil ||
		*b.CD != (protocol.StagedCD{SHA256: disc.MediaID, Size: 4096}) || !bytes.Equal(client.staged[disc.MediaID], iso) {
		t.Fatalf("loads=%d binding %+v: %v", client.loads, b, err)
	}
	staged, err := corepackage.StageROMInputBytes(ctx, t.TempDir(), client.body)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	if sent, err := os.ReadFile(staged.FirmwarePath); err != nil || !bytes.Equal(sent, rom) {
		t.Fatalf("the launch did not carry the ROM: %v", err)
	}
}
