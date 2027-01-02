package misterruntime

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// de25SpectrumResponse rewrites the DE25 standard ZX81 status into a running
// Spectrum whose firmware the runtime uploaded: a format-3 package, the
// firmware-upload interface in the computer ABI, the receipt, and no
// rom_linking capability. upload=false leaves the interface out of the ABI.
func de25SpectrumResponse(t *testing.T, upload bool) (string, corepackage.ROMLinkIdentity) {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(currentDE25Fixture(t, fixtureLines(t, "protocol-v2-de25-standard-computer.jsonl")[0])), &root); err != nil {
		t.Fatal(err)
	}
	iface := func(id string, major, minor int) map[string]any {
		return map[string]any{"id": id, "major": major, "minor": minor}
	}
	// Ascending identities, as the runtime reports them.
	live := []any{iface("fes.audio.pcm-s16-stereo-48k", 1, 0), iface("fes.fabric.de25-scanout", 1, 3),
		iface("fes.fabric.firmware-upload", 1, 0), iface("fes.fabric.video.display-plane", 1, 0),
		iface("fes.gamepad.ports", 1, 0), iface("fes.keyboard.hid", 1, 0), iface("fes.media.spectrum-tape", 2, 0),
		iface("fes.video.fixed-720p60", 1, 0), iface("fes.video.session-display", 1, 0)}
	supported := live
	if !upload {
		supported = append(append([]any{}, live[:2]...), live[3:]...)
	}
	capabilities := root["capabilities"].(map[string]any)
	capabilities["abis"].([]any)[1].(map[string]any)["interfaces"] = supported
	capabilities["active_interfaces"] = live
	capabilities["media_units"] = []any{map[string]any{"unit": 0, "interface": iface("fes.media.spectrum-tape", 2, 0),
		"min_bytes": protocol.SpectrumTapeMinBytes, "max_bytes": protocol.SpectrumTapeMaxBytes, "chunk_bytes": 512, "state": "empty"}}
	root["core"] = "fes.spectrum"
	active := root["active_package"].(map[string]any)
	descriptor := active["descriptor"].(map[string]any)
	descriptor["format"] = 3
	descriptor["core"].(map[string]any)["id"] = "fes.spectrum"
	var declared []any
	for _, id := range []string{"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.gamepad.ports", "fes.audio.pcm-s16-stereo-48k",
		"fes.video.session-display", "fes.fabric.video.display-plane"} {
		declared = append(declared, map[string]any{"id": id, "major": 1, "minor": 0, "required": true})
	}
	declared = append(declared, map[string]any{"id": "fes.fabric.de25-scanout", "major": 1, "minor": 3, "required": true},
		map[string]any{"id": "fes.media.spectrum-tape", "major": 2, "minor": 0, "required": true},
		map[string]any{"id": "fes.fabric.firmware-upload", "major": 1, "minor": 0, "required": true})
	descriptor["interfaces"] = declared
	payload := descriptor["payload"].(map[string]any)
	link := corepackage.ROMLinkIdentity{ROMID: "machine-rom", Role: "firmware", MapSHA256: strings.Repeat("a", 64),
		SourceSHA256: strings.Repeat("b", 64), SourceSize: 16384,
		ProgrammedSHA256: payload["sha256"].(string), ProgrammedSize: int64(payload["size"].(float64))}
	descriptor["rom"] = map[string]any{"id": link.ROMID, "role": link.Role, "source_size": link.SourceSize,
		"file": "rom-map.json", "size": 178, "sha256": link.MapSHA256}
	active["rom_link"] = map[string]any{"rom_id": link.ROMID, "map_sha256": link.MapSHA256, "source_sha256": link.SourceSHA256,
		"source_size": link.SourceSize, "programmed_sha256": link.ProgrammedSHA256, "programmed_size": link.ProgrammedSize}
	encoded, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded), link
}

// A DE25 runtime reports no linker. An active firmware-upload package is
// valid there because its computer ABI lists the upload interface, and only
// with a receipt naming the unpatched payload.
func TestFirmwareUploadStatusNeedsTheInterfaceNotALinker(t *testing.T) {
	line, link := de25SpectrumResponse(t, true)
	response, err := decodeProtocol2Response([]byte(line))
	if err != nil || response.ActivePackage == nil || response.ActivePackage.ROMLink == nil ||
		*response.ActivePackage.ROMLink != link || response.Capabilities.ROMLinking != 0 ||
		!corepackage.FirmwareUpload(response.ActivePackage.Descriptor) {
		t.Fatalf("DE25 firmware-upload status refused: %v", err)
	}
	status := computerMediaStatus(response)
	binding := protocol.MediaUnitBinding{PackageID: response.ActivePackage.PackageID, Generation: *response.Generation, Unit: protocol.SpectrumTapeUnit}
	if !protocol.SessionDisplayCapable(status.CorePackage) || !binding.AcceptsSize(status, protocol.SpectrumTapeMaxBytes) ||
		binding.AcceptsSize(status, protocol.SpectrumTapeMaxBytes+1) {
		t.Fatal("DE25 Spectrum tape or session display differs from the shared computer contract")
	}
	without, _ := de25SpectrumResponse(t, false)
	var unbound map[string]any
	if err := json.Unmarshal([]byte(line), &unbound); err != nil {
		t.Fatal(err)
	}
	delete(unbound["active_package"].(map[string]any), "rom_link")
	noReceipt, err := json.Marshal(unbound)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"interface absent from the ABI": without,
		"patched programmed digest":     strings.Replace(line, `"programmed_sha256":"`+link.ProgrammedSHA256, `"programmed_sha256":"`+strings.Repeat("c", 64), 1),
		"patched programmed size":       strings.Replace(line, `"programmed_size":12`, `"programmed_size":13`, 1),
		"no receipt":                    string(noReceipt),
	} {
		if bad == line {
			t.Fatal("fixture edit did not apply:", name)
		}
		if _, err := decodeProtocol2Response([]byte(bad)); !errors.Is(err, errInvalidRuntimeResponse) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func TestFirmwareUploadClientSendsTheSourcePath(t *testing.T) {
	line, link := de25SpectrumResponse(t, true)
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	id := active.ActivePackage.PackageID
	for _, root := range []string{"", "/tmp/data"} {
		fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
		response, err := NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", id, root, "/tmp/firmware.rom", link, nil, "")
		if err != nil || response.ActivePackage == nil || *response.ActivePackage.ROMLink != link {
			t.Fatalf("round trip: %+v %v", response, err)
		}
		requests := fixture.wait(t)
		var request map[string]json.RawMessage
		if err := json.Unmarshal([]byte(requests[1]), &request); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"protocol": "2", "operation": `"load_rom_core"`, "package_path": `"/tmp/package"`,
			"package_id": `"` + id + `"`, "firmware_path": `"/tmp/firmware.rom"`}
		if root != "" {
			want["operation"], want["data_root"] = `"load_rom_library_core"`, `"/tmp/data"`
		}
		var sent protocol2ROMLink
		if err := json.Unmarshal(request["rom_link"], &sent); err != nil || sent != protocol2ROMLinkFromIdentity(link) || len(request) != len(want)+1 {
			t.Fatalf("request shape: %s %v", requests[1], err)
		}
		for key, value := range want {
			if string(request[key]) != value {
				t.Fatalf("%s = %s, want %s", key, request[key], value)
			}
		}
	}
	// Another source in the reply is not this launch.
	wrong := strings.Replace(line, link.SourceSHA256, strings.Repeat("f", 64), 1)
	fixture := newSequenceSocketFixture(t, []string{line + "\n", wrong + "\n"})
	if _, err = NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", id, "", "/tmp/firmware.rom", link, nil, ""); err == nil {
		t.Fatal("accepted a reply naming another ROM")
	}
	fixture.wait(t)
}

func TestFirmwareUploadClientRefusesBeforeMutation(t *testing.T) {
	line, link := de25SpectrumResponse(t, true)
	without, _ := de25SpectrumResponse(t, false)
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	id := active.ActivePackage.PackageID
	// The ZX81-only DE25 runtime and a Cyclone V linker both lack the interface.
	for name, status := range map[string]string{
		"DE25 without upload": currentDE25Fixture(t, fixtureLines(t, "protocol-v2-de25-standard-computer.jsonl")[0]),
		"linker":              fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")[1],
	} {
		fixture := newSequenceSocketFixture(t, []string{status + "\n"})
		if _, err := NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", id, "", "/tmp/firmware.rom", link, nil, ""); err == nil {
			t.Fatal("firmware load sent to a runtime without the interface:", name)
		}
		if requests := fixture.wait(t); len(requests) != 1 || requests[0] != `{"protocol":2,"operation":"status"}` {
			t.Fatalf("%s mutated without capability: %v", name, requests)
		}
	}
	// A linked bitstream is not accepted where only upload is offered.
	fixture := newSequenceSocketFixture(t, []string{without + "\n"})
	if _, err := NewClient(fixture.path).LoadROMLinkedCore(context.Background(), "/tmp/package", id, "", "", "", nil, "/tmp/programmed.rbf", link); err == nil {
		t.Fatal("linked load sent to a runtime with no linker")
	}
	if requests := fixture.wait(t); len(requests) != 1 {
		t.Fatalf("mutated without a linker: %v", requests)
	}
	cartridge := link
	cartridge.Role = "cartridge"
	for name, call := range map[string]func(*Client) error{
		"relative source path": func(c *Client) error {
			_, err := c.LoadFirmwareCore(context.Background(), "/tmp/package", id, "", "firmware.rom", link, nil, "")
			return err
		},
		"no source path": func(c *Client) error {
			_, err := c.LoadFirmwareCore(context.Background(), "/tmp/package", id, "", "", link, nil, "")
			return err
		},
		"cartridge role": func(c *Client) error {
			_, err := c.LoadFirmwareCore(context.Background(), "/tmp/package", id, "", "/tmp/firmware.rom", cartridge, nil, "")
			return err
		},
	} {
		if err := call(NewClient("/nonexistent/fes-runtime.sock")); !errors.Is(err, errInvalidRuntimeRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// de25PCXTResponse is the DE25 PC/XT running after a firmware upload, as the
// runtime reports it: a fes.computer 1.1 package (the PC/XT floppy is a 1.1
// interface), the 64 KiB system ROM plus 4 KiB CGA font as one image, and the
// empty writable 360 KiB floppy unit. abiMinor sets the declared and observed
// computer minor.
func de25PCXTResponse(t *testing.T, abiMinor int) (string, corepackage.ROMLinkIdentity) {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(currentDE25Fixture(t, fixtureLines(t, "protocol-v2-de25-standard-computer.jsonl")[0])), &root); err != nil {
		t.Fatal(err)
	}
	iface := func(id string, major, minor int) map[string]any {
		return map[string]any{"id": id, "major": major, "minor": minor}
	}
	// Ascending identities, as the runtime reports them.
	live := []any{iface("fes.audio.pcm-s16-stereo-48k", 1, 0), iface("fes.fabric.de25-scanout", 1, 3),
		iface("fes.fabric.firmware-upload", 1, 0), iface("fes.fabric.video.display-plane", 1, 0),
		iface("fes.gamepad.ports", 1, 0), iface("fes.keyboard.hid", 1, 0),
		iface("fes.media.pcxt-floppy", 1, 0), iface("fes.media.pcxt-floppy-write", 1, 0),
		iface("fes.video.fixed-720p60", 1, 0), iface("fes.video.session-display", 1, 0)}
	capabilities := root["capabilities"].(map[string]any)
	computer := capabilities["abis"].([]any)[1].(map[string]any)
	computer["minor"], computer["interfaces"] = 1, live
	capabilities["active_interfaces"] = live
	capabilities["media_units"] = []any{map[string]any{"unit": 0, "interface": iface("fes.media.pcxt-floppy", 1, 0),
		"min_bytes": protocol.PcxtFloppyBytes, "max_bytes": protocol.PcxtFloppyBytes, "chunk_bytes": 512, "state": "empty"}}
	root["core"] = "fes.pcxt-dos"
	active := root["active_package"].(map[string]any)
	active["observed"].(map[string]any)["abi"].(map[string]any)["minor"] = abiMinor
	descriptor := active["descriptor"].(map[string]any)
	descriptor["format"] = 3
	descriptor["abi"].(map[string]any)["minor"] = abiMinor
	descriptor["core"].(map[string]any)["id"] = "fes.pcxt-dos"
	var declared []any
	for _, id := range []string{"fes.video.fixed-720p60", "fes.keyboard.hid", "fes.gamepad.ports", "fes.audio.pcm-s16-stereo-48k",
		"fes.video.session-display", "fes.fabric.video.display-plane", "fes.media.pcxt-floppy", "fes.media.pcxt-floppy-write",
		"fes.fabric.firmware-upload"} {
		declared = append(declared, map[string]any{"id": id, "major": 1, "minor": 0, "required": true})
	}
	declared = append(declared, map[string]any{"id": "fes.fabric.de25-scanout", "major": 1, "minor": 3, "required": true})
	descriptor["interfaces"] = declared
	payload := descriptor["payload"].(map[string]any)
	link := corepackage.ROMLinkIdentity{ROMID: "pcxt-firmware", Role: "firmware", MapSHA256: strings.Repeat("a", 64),
		SourceSHA256: strings.Repeat("b", 64), SourceSize: 73728,
		ProgrammedSHA256: payload["sha256"].(string), ProgrammedSize: int64(payload["size"].(float64))}
	descriptor["rom"] = map[string]any{"id": link.ROMID, "role": link.Role, "source_size": link.SourceSize,
		"file": "rom-map.json", "size": 177, "sha256": link.MapSHA256}
	active["rom_link"] = map[string]any{"rom_id": link.ROMID, "map_sha256": link.MapSHA256, "source_sha256": link.SourceSHA256,
		"source_size": link.SourceSize, "programmed_sha256": link.ProgrammedSHA256, "programmed_size": link.ProgrammedSize}
	encoded, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded), link
}

// The PC/XT runs fes.computer 1.1 on the DE25 computer profile. Its launch
// reply is accepted with exactly that contract, the one package admission
// requires, and refused at 1.0, as a 1.0 machine is refused at 1.1.
func TestFirmwareUploadPCXTRunsItsComputerMinor(t *testing.T) {
	line, link := de25PCXTResponse(t, 1)
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil {
		t.Fatalf("DE25 PC/XT status refused: %v", err)
	}
	floppy := protocol.MediaUnitBinding{PackageID: active.ActivePackage.PackageID, Generation: *active.Generation, Unit: protocol.PcxtFloppyUnit}
	if status := computerMediaStatus(active); !floppy.AcceptsSize(status, protocol.PcxtFloppyBytes) || floppy.AcceptsSize(status, protocol.PcxtFloppyBytes-512) {
		t.Fatal("PC/XT floppy unit differs from its exact 360 KiB contract")
	}
	fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	response, err := NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, "", "/tmp/firmware.rom", link, nil, "")
	if err != nil || response.ActivePackage == nil || *response.ActivePackage.ROMLink != link {
		t.Fatalf("PC/XT firmware launch reply refused: %+v %v", response, err)
	}
	fixture.wait(t)
	if old, _ := de25PCXTResponse(t, 0); decodeOK(old) {
		t.Fatal("PC/XT accepted at fes.computer 1.0")
	}
	// A minor bump is compatible: a Spectrum rebuilt at 1.1 needs no
	// per-core admission change.
	if raised, _ := de25Spectrum11Response(t); !decodeOK(raised) {
		t.Fatal("Spectrum refused at fes.computer 1.1")
	}
}

func decodeOK(line string) bool {
	_, err := decodeProtocol2Response([]byte(line))
	return err == nil
}

// de25Spectrum11Response is the Spectrum's reply rebuilt at fes.computer 1.1.
func de25Spectrum11Response(t *testing.T) (string, corepackage.ROMLinkIdentity) {
	t.Helper()
	spectrum, link := de25SpectrumResponse(t, true)
	var root map[string]any
	if err := json.Unmarshal([]byte(spectrum), &root); err != nil {
		t.Fatal(err)
	}
	active := root["active_package"].(map[string]any)
	active["descriptor"].(map[string]any)["abi"].(map[string]any)["minor"] = 1
	active["observed"].(map[string]any)["abi"].(map[string]any)["minor"] = 1
	root["capabilities"].(map[string]any)["abis"].([]any)[1].(map[string]any)["minor"] = 1
	raised, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return string(raised), link
}

// A family core's launch names its library game, uploads its firmware, and
// is persistent by its fes.machine.model record alone.
func TestDE25MachineModelFirmwareLaunch(t *testing.T) {
	base, link := de25Spectrum11Response(t)
	line := withMachineRecord(t, base, "fes.machine.model", true)
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil || active.ActivePackage == nil || active.ActivePackage.PersistenceMode != "persistent" {
		t.Fatalf("family core status refused: %+v %v", active, err)
	}
	fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	if _, err := NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, CoreDataRoot, "/tmp/firmware.rom", link, nil, "maze-game"); err != nil {
		t.Fatalf("family core launch reply refused: %v", err)
	}
	requests := fixture.wait(t)
	var sent map[string]any
	if len(requests) != 2 || json.Unmarshal([]byte(requests[1]), &sent) != nil ||
		sent["operation"] != "load_rom_library_core" || sent["data_root"] != CoreDataRoot || sent["game_id"] != "maze-game" {
		t.Fatalf("unexpected load request sequence: %v", requests)
	}
	assertTargetClientAcceptsStatus(t, computerMediaStatus(active))
	if decodeOK(withMachineRecord(t, base, "", true)) {
		t.Fatal("accepted a persistent status with no machine record")
	}
}

func de25PCXTDisklessMachineResponse(t *testing.T, withMachine, withFloppyUnit bool) (string, corepackage.ROMLinkIdentity) {
	t.Helper()
	line, link := de25PCXTResponse(t, 1)
	layout := ""
	if withMachine {
		layout = "fes.pcxt.machine"
	}
	return withMachineRecord(t, line, layout, withFloppyUnit), link
}

// withMachineRecord makes an active 1.1 response persistent by a per-game record.
func withMachineRecord(t *testing.T, line, layout string, withUnits bool) string {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(line), &root); err != nil {
		t.Fatal(err)
	}
	iface := func(id string, major, minor int) map[string]any {
		return map[string]any{"id": id, "major": major, "minor": minor}
	}
	extra := []map[string]any{iface("fes.persistence.words", 1, 0)}
	if layout != "" {
		extra = append(extra, iface(layout, 1, 0))
	}
	active := root["active_package"].(map[string]any)
	active["persistence_mode"] = "persistent"
	descriptor := active["descriptor"].(map[string]any)
	declared := descriptor["interfaces"].([]any)
	for _, item := range extra {
		declared = append(declared, map[string]any{
			"id": item["id"], "major": item["major"], "minor": item["minor"], "required": true,
		})
	}
	descriptor["interfaces"] = declared

	capabilities := root["capabilities"].(map[string]any)
	sortInterfaces := func(items []any) []any {
		sort.Slice(items, func(i, j int) bool {
			return items[i].(map[string]any)["id"].(string) < items[j].(map[string]any)["id"].(string)
		})
		return items
	}
	supported := capabilities["abis"].([]any)[1].(map[string]any)["interfaces"].([]any)
	live := capabilities["active_interfaces"].([]any)
	for _, item := range extra {
		supported = append(supported, item)
		live = append(live, item)
	}
	capabilities["abis"].([]any)[1].(map[string]any)["interfaces"] = sortInterfaces(supported)
	capabilities["active_interfaces"] = sortInterfaces(live)
	if !withUnits {
		capabilities["media_units"] = []any{}
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// A DE25 fes.pcxt-dos launch with a per-game fes.pcxt.machine record and no
// floppy disk is persistent with an empty unit 0. Rejecting it wedges kit
// cleanup because StopReady also validates status via decodeProtocol2Response.
func TestDE25PCXTDisklessMachineRecordStatusDecodesStopsAndPassesTargetClient(t *testing.T) {
	line, link := de25PCXTDisklessMachineResponse(t, true, true)
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil || active.ActivePackage == nil || active.ActivePackage.PersistenceMode != "persistent" ||
		len(active.Capabilities.MediaUnits) != 1 || active.Capabilities.MediaUnits[0].State != protocol.MediaUnitEmpty ||
		active.Capabilities.MediaUnits[0].Persistence != nil {
		t.Fatalf("DE25 diskless PC/XT machine-record status refused: %+v %v", active, err)
	}
	fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	response, err := NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, CoreDataRoot, "/tmp/firmware.rom", link, nil, "dos-entry")
	if err != nil || response.ActivePackage == nil || response.ActivePackage.PersistenceMode != "persistent" {
		t.Fatalf("LoadFirmwareCore diskless PC/XT library reply refused: %+v %v", response, err)
	}
	requests := fixture.wait(t)
	var sent map[string]any
	if len(requests) != 2 || json.Unmarshal([]byte(requests[1]), &sent) != nil ||
		sent["operation"] != "load_rom_library_core" || sent["data_root"] != CoreDataRoot || sent["game_id"] != "dos-entry" {
		t.Fatalf("unexpected load request sequence: %v", requests)
	}
	rt := NewRuntime(pc386FixtureControl{response: active}, "", time.Millisecond, time.Second)
	if !rt.StopReady() {
		t.Fatal("StopReady returned false for active DE25 diskless PC/XT session")
	}
	assertTargetClientAcceptsStatus(t, computerMediaStatus(active))

	noUnit, _ := de25PCXTDisklessMachineResponse(t, true, false)
	if decodeOK(noUnit) {
		t.Fatal("accepted DE25 PC/XT persistent status with missing unit 0")
	}
	noMachine, _ := de25PCXTDisklessMachineResponse(t, false, true)
	if decodeOK(noMachine) {
		t.Fatal("accepted recordless diskless DE25 PC/XT status as persistent")
	}
}

// A hard disk, floppies and a CD travel beside the ROM source, bound to the game.
func TestFirmwareUploadClientSendsTheDisks(t *testing.T) {
	line, link := de25SpectrumResponse(t, true)
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	id := active.ActivePackage.PackageID
	image := func(digit string) string { return DiskImageRoot + "/" + strings.Repeat(digit, 64) + ".img" }
	disk := &ataDiskRequest{Path: image("c"), Size: 64 << 20, BaseMediaID: strings.Repeat("c", 64), DataRoot: MediaDataRoot,
		Cylinders: 130, Heads: 16, SectorsPerTrack: 63}
	adf := floppyRequest{Unit: 1, Path: image("d"), Size: 901120, DataRoot: MediaDataRoot, BaseMediaID: strings.Repeat("d", 64)}
	cd := &cdImageRequest{Path: image("e"), Size: 416937360, BaseMediaID: strings.Repeat("e", 64), DataRoot: MediaDataRoot}
	loadCD := func(client *Client, game string, cd *cdImageRequest) error {
		_, err := client.LoadFirmwareDisksCore(context.Background(), "/tmp/package", id, CoreDataRoot, "/tmp/firmware.rom", link, game, nil, nil, cd)
		return err
	}
	load := func(client *Client, game string, disk *ataDiskRequest, floppies ...floppyRequest) error {
		_, err := client.LoadFirmwareDisksCore(context.Background(), "/tmp/package", id, CoreDataRoot, "/tmp/firmware.rom", link, game, disk, floppies, nil)
		return err
	}
	fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	if err := load(NewClient(fixture.path), "workbench", disk, adf); err != nil {
		t.Fatal(err)
	}
	var request struct {
		Operation    string          `json:"operation"`
		GameID       string          `json:"game_id"`
		DataRoot     string          `json:"data_root"`
		FirmwarePath string          `json:"firmware_path"`
		Disk         *ataDiskRequest `json:"ata_disk"`
		Floppies     []floppyRequest `json:"floppies"`
	}
	sent := fixture.wait(t)[1]
	if err := json.Unmarshal([]byte(sent), &request); err != nil {
		t.Fatal(err)
	}
	if request.Operation != "load_rom_library_core" || request.GameID != "workbench" || request.DataRoot != CoreDataRoot ||
		request.FirmwarePath != "/tmp/firmware.rom" || request.Disk == nil || *request.Disk != *disk ||
		len(request.Floppies) != 1 || request.Floppies[0] != adf {
		t.Fatalf("request %s", sent)
	}
	fixture = newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	if err := loadCD(NewClient(fixture.path), "lemmings", cd); err != nil {
		t.Fatal(err)
	}
	var disc struct {
		GameID string          `json:"game_id"`
		CD     *cdImageRequest `json:"cd_image"`
		Disk   any             `json:"ata_disk"`
	}
	sent = fixture.wait(t)[1]
	if err := json.Unmarshal([]byte(sent), &disc); err != nil || disc.GameID != "lemmings" || disc.CD == nil || *disc.CD != *cd || disc.Disk != nil {
		t.Fatalf("request %s: %v", sent, err)
	}
	// None of these reaches the socket.
	offline := NewClient("/absent.sock")
	odd := *disk
	odd.Size++
	for name, err := range map[string]error{
		"no disks":            load(offline, "workbench", nil),
		"no game":             load(offline, "", disk),
		"part of a sector":    load(offline, "workbench", &odd),
		"a CD without a size": loadCD(offline, "lemmings", &cdImageRequest{Path: cd.Path, BaseMediaID: cd.BaseMediaID}),
		"a CD's other data":   loadCD(offline, "lemmings", &cdImageRequest{Path: cd.Path, Size: cd.Size, BaseMediaID: cd.BaseMediaID, DataRoot: "/tmp"}),
		"two disks in a DF0":  load(offline, "workbench", nil, adf, adf),
	} {
		if err != errInvalidRuntimeRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An uploaded source may reach the upload endpoint's 1 MiB, past a linker's
// 256 KiB (the CD-i 490's 640 KiB image): the client's own identity check,
// which holds no sealed interfaces, must not refuse it before the request.
func TestFirmwareUploadClientSendsASourcePastTheLinkerBound(t *testing.T) {
	small, link := de25SpectrumResponse(t, true)
	link.SourceSize = 655360
	line := strings.ReplaceAll(small, `"source_size":16384`, `"source_size":655360`)
	if line == small {
		t.Fatal("fixture edit did not apply")
	}
	active, err := decodeProtocol2Response([]byte(line))
	if err != nil || active.ActivePackage == nil || *active.ActivePackage.ROMLink != link {
		t.Fatalf("640 KiB firmware status refused: %v", err)
	}
	fixture := newSequenceSocketFixture(t, []string{line + "\n", line + "\n"})
	response, err := NewClient(fixture.path).LoadFirmwareCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, "/tmp/data", "/tmp/firmware.rom", link, nil, "")
	if err != nil || response.ActivePackage == nil || *response.ActivePackage.ROMLink != link {
		t.Fatalf("640 KiB firmware launch refused: %+v %v", response, err)
	}
	fixture.wait(t)
	// No upload passes 1 MiB.
	link.SourceSize = corepackage.MaxUploadROMSize + 1024
	over := newSequenceSocketFixture(t, []string{line + "\n"})
	if _, err := NewClient(over.path).LoadFirmwareCore(context.Background(), "/tmp/package", active.ActivePackage.PackageID, "", "/tmp/firmware.rom", link, nil, ""); err == nil {
		t.Fatal("an upload over 1 MiB was sent")
	}
}
