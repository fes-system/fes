package misterruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// firmwareDisksControl records an uploaded-ROM launch with disks and refuses it.
type firmwareDisksControl struct {
	*machineLoadControl
	firmware []byte
	game     string
	disk     *ataDiskRequest
	floppies []floppyRequest
	cd       *cdImageRequest
	uploads  int
}

func (c *firmwareDisksControl) LoadROMLinkedCore(context.Context, string, string, string, string, string, *expansion.Composition, string, corepackage.ROMLinkIdentity) (Protocol2Response, error) {
	c.t.Fatal("upload package sent as a linked bitstream")
	return Protocol2Response{}, nil
}

func (c *firmwareDisksControl) LoadFirmwareCore(context.Context, string, string, string, string, corepackage.ROMLinkIdentity, *InitialMediaRequest, string) (Protocol2Response, error) {
	c.t.Fatal("the disks were dropped from the launch")
	return Protocol2Response{}, nil
}

func (c *firmwareDisksControl) LoadFirmwareDisksCore(_ context.Context, _, _, _, firmwarePath string, _ corepackage.ROMLinkIdentity, gameID string, disk *ataDiskRequest, floppies []floppyRequest, cd *cdImageRequest) (Protocol2Response, error) {
	c.uploads++
	c.firmware, _ = os.ReadFile(firmwarePath)
	c.game, c.disk, c.floppies, c.cd = gameID, disk, floppies, cd
	refusal := c.refusal
	return Protocol2Response{Protocol: 2, OK: false, State: "idle", Execution: "none", Version: "test", Error: &refusal}, nil
}

// amigaROMInput is the shared 256 KiB mailbox-upload fixture with an Amiga's
// disk interfaces.
func amigaROMInput(t *testing.T, disks ...string) corepackage.ROMInput {
	t.Helper()
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join("..", "..", "corepackage", "testdata", "core-bundle-v3", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	text := string(read("manifests/valid-nano-upload-262144.toml"))
	start, end := strings.Index(text, "[[interfaces]]"), strings.Index(text, "[build]")
	if start < 0 || end < start {
		t.Fatal("fixture manifest layout changed")
	}
	interfaces := ""
	for _, id := range append([]string{"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.memory.hps-ddr"}, disks...) {
		interfaces += fmt.Sprintf("[[interfaces]]\nid = %q\nmajor = 1\nminor = 0\nrequired = true\n\n", id)
	}
	text = text[:start] + interfaces + text[end:]
	for old, replacement := range map[string]string{
		`id = "fes.pong"`:                                  `id = "fes.amiga"`,
		`programming_profile = "fes-gp-v1"`:                `programming_profile = "de25-linux-computer-v1"`,
		"id = \"fes.simple-game\"\nmajor = 1\nminor = 0\n": "id = \"fes.computer\"\nmajor = 1\nminor = 1\n",
	} {
		if strings.Count(text, old) != 1 {
			t.Fatal("fixture manifest lacks", old)
		}
		text = strings.Replace(text, old, replacement, 1)
	}
	return corepackage.ROMInput{ROM: bytes.Repeat([]byte{0x5a}, 262144), Package: pc386TarArchive([]byte(text), read("payloads/fes-fixture.rbf"),
		archiveMember{"rom-map.json", read("maps/valid-nano-upload-262144.json")})}
}

// The kit resolves the game's staged images and hands them to the runtime
// with the ROM source in one launch.
func TestFirmwareTargetLaunchesWithStagedDisks(t *testing.T) {
	ctx := context.Background()
	idle, err := decodeProtocol2Response([]byte(fixtureLines(t, "protocol-v2-pc386-responses.jsonl")[0]))
	if err != nil {
		t.Fatal(err)
	}
	idle.CoreData = nil
	idle.Capabilities.ABIs = append(idle.Capabilities.ABIs, Protocol2ABI{ID: "fes.computer", Major: 1, Minor: 1,
		Interfaces: []Protocol2Interface{{ID: "fes.fabric.firmware-upload", Major: 1}}})
	control := &firmwareDisksControl{machineLoadControl: &machineLoadControl{pc386FixtureControl: pc386FixtureControl{response: idle}, t: t, diskOnly: true,
		refusal: Protocol2Error{Code: "io_failed", Message: "scripted refusal", Phase: "input"}}}
	images := t.TempDir()
	r := NewRuntime(control, "", time.Millisecond, time.Second, WithCorePackageRoot(t.TempDir()), WithDiskImageRoot(images))
	prepare := func(disks ...string) (corepackage.ROMInput, corepackage.ROMTransport, string) {
		input := amigaROMInput(t, disks...)
		transport, err := corepackage.PrepareROMInput(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		staged, err := corepackage.StageROMInputBytes(ctx, t.TempDir(), transport.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { staged.Cleanup() })
		return input, transport, staged.PackageID
	}
	input, transport, packageID := prepare("fes.media.ata-disk", "fes.media.pc-floppy", "fes.media.pc-floppy-adf")
	stage := func(image []byte) string {
		sha := fmt.Sprintf("%x", sha256.Sum256(image))
		if _, err := r.StageDiskImage(ctx, sha, int64(len(image)), bytes.NewReader(image)); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	hard, adf := stage(bytes.Repeat([]byte{0xf6}, 1<<20)), stage(bytes.Repeat([]byte{0xa5}, 901120))
	disk := &protocol.StagedDisk{SHA256: hard, Geometry: protocol.DiskGeometry{Cylinders: 2, Heads: 16, SectorsPerTrack: 63}}
	floppies := []protocol.StagedFloppy{{Unit: protocol.PcFloppyUnitA, SHA256: adf, Size: 901120}}
	for _, binding := range []protocol.LibraryMachineBinding{
		{GameID: "workbench", Disk: disk, Floppies: floppies},
		{GameID: "workbench", Floppies: floppies},
		{GameID: "workbench", Disk: disk},
	} {
		control.uploads = 0
		_, _, apiErr := r.LoadLibraryMachineCoreOwned(ctx, ctx, ctx, transport.Size(), transport.Reader(), packageID, binding)
		if control.uploads != 1 || control.loads != 0 || control.game != "workbench" || !bytes.Equal(control.firmware, input.ROM) {
			t.Fatalf("%+v: uploads=%d other loads=%d: %+v", binding, control.uploads, control.loads, apiErr)
		}
		if (control.disk != nil) != (binding.Disk != nil) || (control.disk != nil && control.disk.Path != filepath.Join(images, hard+".img")) {
			t.Fatalf("hard disk %+v", control.disk)
		}
		if len(control.floppies) != len(binding.Floppies) || (len(control.floppies) == 1 &&
			(control.floppies[0].Unit != protocol.PcFloppyUnitA || control.floppies[0].Path != filepath.Join(images, adf+".img"))) {
			t.Fatalf("floppies %+v", control.floppies)
		}
	}
	// A game alone binds nothing.
	control.uploads = 0
	if _, _, apiErr := r.LoadLibraryMachineCoreOwned(ctx, ctx, ctx, transport.Size(), transport.Reader(), packageID,
		protocol.LibraryMachineBinding{GameID: "workbench"}); apiErr == nil || control.uploads != 0 {
		t.Fatalf("a game without disks: uploads=%d %+v", control.uploads, apiErr)
	}
	// A CD32 has a CD drive and no hard disk.
	disc := stage(bytes.Repeat([]byte{0xcd}, 4096))
	launchCD := func(interfaces ...string) *protocol.APIError {
		control.uploads, control.cd = 0, nil
		_, transport, packageID := prepare(interfaces...)
		_, _, apiErr := r.LoadLibraryMachineCoreOwned(ctx, ctx, ctx, transport.Size(), transport.Reader(), packageID,
			protocol.LibraryMachineBinding{GameID: "lemmings", CD: &protocol.StagedCD{SHA256: disc, Size: 4096}})
		return apiErr
	}
	if apiErr := launchCD("fes.media.atapi-cd"); control.uploads != 1 || control.loads != 0 || control.game != "lemmings" || control.disk != nil ||
		control.cd == nil || *control.cd != (cdImageRequest{Path: filepath.Join(images, disc+".img"), Size: 4096, BaseMediaID: disc}) {
		t.Fatalf("CD launch: uploads=%d cd=%+v: %+v", control.uploads, control.cd, apiErr)
	}
	if apiErr := launchCD("fes.media.atapi-cd", protocol.SaveMemoryInterfaceID); control.uploads != 1 || control.cd == nil || control.cd.DataRoot != MediaDataRoot {
		t.Fatalf("CD launch with a save memory: uploads=%d cd=%+v: %+v", control.uploads, control.cd, apiErr)
	}
	if apiErr := launchCD("fes.media.ata-disk"); apiErr == nil || control.uploads != 0 {
		t.Fatalf("a CD for a package without a drive: uploads=%d %+v", control.uploads, apiErr)
	}
}
