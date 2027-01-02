// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func testM13Hex64(ch string) string { return strings.Repeat(ch, 64) }
func m13BoolPtr(v bool) *bool      { return &v }

type fakeAdvancedLoader struct {
	last     AdvancedLoaderRequest
	inserted AdvancedLoaderRequest
	session  *AdvancedLoadSession
	err      *ErrorPayload
}

func (f *fakeAdvancedLoader) HandleAdvancedLoad(_ context.Context, req AdvancedLoaderRequest) (*AdvancedLoadSession, *ErrorPayload) {
	f.last = req
	if f.err != nil {
		return nil, f.err
	}
	if f.session != nil {
		return f.session, nil
	}
	return &AdvancedLoadSession{
		ActivePackage: &ActivePackage{
			PackageID:  req.PackageID,
			Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.test"}},
		},
	}, nil
}

func (f *fakeAdvancedLoader) InsertLibraryMedia(_ context.Context, req AdvancedLoaderRequest) *ErrorPayload {
	f.inserted = req
	return f.err
}

func validROMLinkJSON() json.RawMessage {
	return json.RawMessage(`{"rom_id":"bios","map_sha256":"` + testM13Hex64("1") + `","source_sha256":"` + testM13Hex64("2") + `","programmed_sha256":"` + testM13Hex64("3") + `","source_size":1024,"programmed_size":2048}`)
}

func validROMLinksJSON() json.RawMessage {
	return json.RawMessage(`{"sources":[{"id":"coleco-bios","role":"firmware","source_sha256":"` + testM13Hex64("1") + `","source_size":8192},{"id":"cart","role":"cartridge","source_sha256":"` + testM13Hex64("2") + `","source_size":32768}],"map_sha256":"` + testM13Hex64("3") + `","programmed_sha256":"` + testM13Hex64("4") + `","programmed_size":40960}`)
}

func TestAdvancedLoadersUnsupportedWithoutBackend(t *testing.T) {
	ctx := context.Background()
	eng, err := New(Config{FPGA: newFakeFPGA(), SkipBoardCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testM13Hex64("a")
	eng.generation = 3
	eng.activePackage = &ActivePackage{PackageID: pkgID}
	comp := json.RawMessage(`{"base_sha256":"` + testM13Hex64("9") + `"}`)

	cases := []Request{
		{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, Composition: comp},
		{Protocol: ProtocolVersion, Operation: "load_rom_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ROMLink: validROMLinkJSON()},
		{Protocol: ProtocolVersion, Operation: "load_rom_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", ProgrammedPath: "/tmp/p", ROMLink: validROMLinkJSON()},
		{Protocol: ProtocolVersion, Operation: "load_rom_composed_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ROMLink: validROMLinkJSON(), Composition: json.RawMessage(`{"id":"x"}`), ExpansionPath: "/opt/e"},
		{Protocol: ProtocolVersion, Operation: "load_initialized_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ProgrammedSHA256: testM13Hex64("4")},
		{Protocol: ProtocolVersion, Operation: "load_initialized_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", ProgrammedPath: "/tmp/p", ProgrammedSHA256: testM13Hex64("4")},
		{Protocol: ProtocolVersion, Operation: "load_initialized_composed_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ProgrammedSHA256: testM13Hex64("4"), Composition: json.RawMessage(`{"id":"x"}`), ExpansionPath: "/opt/e", PayloadPath: "/tmp/pay"},
		{Protocol: ProtocolVersion, Operation: "load_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d"},
		{Protocol: ProtocolVersion, Operation: "insert_library_media", ExpectedPackageID: pkgID, ExpectedGeneration: 3, Path: "/tmp/d.d64", Unit: 0, Size: int64(cg.FesComputerC64DiskBytes), DataRoot: "/var/d", GameID: "elite", BaseMediaID: testM13Hex64("5")},
	}
	for _, r := range cases {
		resp := eng.Handle(ctx, r)
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" {
			t.Fatalf("%s: got %+v, want unsupported_interface", r.Operation, resp)
		}
	}
}

func TestAdvancedLoadersValidationAndDispatch(t *testing.T) {
	ctx := context.Background()
	al := &fakeAdvancedLoader{}
	eng, err := New(Config{FPGA: newFakeFPGA(), SkipBoardCheck: true, AdvancedLoaders: al})
	if err != nil {
		t.Fatal(err)
	}
	pkgID := testM13Hex64("a")
	baseID := testM13Hex64("b")

	reset := func() {
		if resp := eng.Stop(ctx); !resp.OK {
			t.Fatalf("Stop failed: %+v", resp)
		}
	}

	// 1. load_composed_core: static, slot, single
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, Composition: json.RawMessage(`{"base_sha256":"` + testM13Hex64("9") + `"}`), PayloadPath: "/tmp/p"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("static with payload_path: got %+v", resp)
	}
	al.session = &AdvancedLoadSession{ActivePackage: &ActivePackage{PackageID: testM13Hex64("f")}}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, Composition: json.RawMessage(`{"base_sha256":"` + testM13Hex64("9") + `"}`)}); resp.OK || resp.Error.Code != "core_mismatch" || resp.State != "idle" {
		t.Fatalf("mismatched session package: got %+v", resp)
	}
	al.session = nil
	// Verify negotiated ActiveInterfaces are published in load and status responses.
	wantIfaces := []Interface{{ID: "fes.gamepad", Major: 1, Minor: 0}}
	al.session = &AdvancedLoadSession{
		ActivePackage: &ActivePackage{
			PackageID:  pkgID,
			Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.test"}},
		},
		ActiveInterfaces: wantIfaces,
	}
	resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, Composition: json.RawMessage(`{"base_sha256":"` + testM13Hex64("9") + `"}`)})
	al.session = nil
	if !resp.OK || resp.State != "running_development" || resp.Generation == nil || *resp.Generation != 1 || resp.ActivePackage == nil || resp.ActivePackage.PackageID != pkgID {
		t.Fatalf("static composed failed: %+v", resp)
	}
	if len(resp.Capabilities.ActiveInterfaces) != 1 || resp.Capabilities.ActiveInterfaces[0] != wantIfaces[0] {
		t.Fatalf("load active_interfaces = %+v, want %+v", resp.Capabilities.ActiveInterfaces, wantIfaces)
	}
	if st := eng.Status(ctx); len(st.Capabilities.ActiveInterfaces) != 1 || st.Capabilities.ActiveInterfaces[0] != wantIfaces[0] {
		t.Fatalf("status active_interfaces = %+v, want %+v", st.Capabilities.ActiveInterfaces, wantIfaces)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d"}); resp.OK || resp.Error.Code != "busy" {
		t.Fatalf("busy load_library_core after load: got %+v", resp)
	}
	reset()

	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, Expansions: json.RawMessage(`[{}]`), Composition: json.RawMessage(`{"id":"slot"}`)}).OK {
		t.Fatal("slot composed failed")
	}
	reset()
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, ExpansionPath: "/opt/e", Composition: json.RawMessage(`{"id":"single"}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("single composed missing payload_path: got %+v", resp)
	}

	// 2. load_rom_* including two-source object schema
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_core", PackagePath: "/opt/c", PackageID: pkgID, FirmwarePath: "/tmp/fw", ProgrammedPath: "/tmp/p", ROMLink: validROMLinkJSON()}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("both firmware and programmed: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_core", PackagePath: "/opt/c", PackageID: pkgID, FirmwarePath: "/tmp/fw", ROMLinks: validROMLinksJSON()}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("firmware with rom_links: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ROMLinks: json.RawMessage(`[` + string(validROMLinkJSON()) + `]`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("array rom_links rejected: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ROMLinks: validROMLinksJSON()}); !resp.OK || resp.State != "running_development" {
		t.Fatalf("valid two-source rom_links object failed: %+v", resp)
	}
	reset()
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", FirmwarePath: "/tmp/fw", ROMLink: validROMLinkJSON(), InitialMedia: json.RawMessage(`{"game_id":"doom"}`), ATADisk: json.RawMessage(`{}`), GameID: "doom"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("initial_media + ata_disk: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", ProgrammedPath: "/tmp/p", ROMLink: validROMLinkJSON(), InitialMedia: json.RawMessage(`{"game_id":"other"}`), GameID: "doom"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("mismatched initial_media game_id: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ROMLink: json.RawMessage(`{"rom_id":"x","extra":1}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("unknown rom_link field: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_rom_composed_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", GameID: "doom", ProgrammedPath: "/tmp/p", ROMLink: validROMLinkJSON(), Expansions: json.RawMessage(`[{}]`), Composition: json.RawMessage(`{"id":"s"}`)}).OK || al.last.Operation != "load_rom_composed_core" {
		t.Fatal("valid load_rom_composed_core slot-game failed")
	}
	reset()

	// 3. load_initialized_*
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_initialized_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ProgrammedSHA256: "short"}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad sha256: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_initialized_library_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ProgrammedSHA256: testM13Hex64("4")}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("missing data_root: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_initialized_composed_core", PackagePath: "/opt/c", PackageID: pkgID, ProgrammedPath: "/tmp/p", ProgrammedSHA256: testM13Hex64("4"), ExpansionPath: "/opt/e", PayloadPath: "/tmp/pay", Composition: json.RawMessage(`{"id":"x"}`)}).OK {
		t.Fatal("valid load_initialized_composed_core failed")
	}
	reset()

	// 4. load_library_core + insert_library_media against the published active package/generation
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", GameID: "doom", InitialMedia: json.RawMessage(`{"game_id":"doom"}`), Net: json.RawMessage(`{}`)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("initial_media + net: got %+v", resp)
	}
	libResp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_library_core", PackagePath: "/opt/c", PackageID: pkgID, DataRoot: "/var/d", GameID: "doom-1993", InitialMedia: json.RawMessage(`{"game_id":"doom-1993"}`)})
	if !libResp.OK || libResp.Generation == nil || al.last.GameID != "doom-1993" {
		t.Fatalf("valid load_library_core failed: %+v", libResp)
	}
	gen := *libResp.Generation

	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "insert_library_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Path: "/tmp/d.d64", Unit: 0, Size: int64(cg.FesComputerC64DiskBytes), DataRoot: "/var/d", GameID: "elite", BaseMediaID: baseID, WriteProtected: m13BoolPtr(true)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("write_protected on unit 0: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "insert_library_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Path: "/tmp/f.img", Unit: uint8(cg.FesComputerPcFloppyUnitA), Size: 12345, DataRoot: "/var/d", GameID: "dos", BaseMediaID: baseID}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad pc floppy size: got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "insert_library_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen - 1, Path: "/tmp/f.img", Unit: uint8(cg.FesComputerPcFloppyUnitA), Size: 1474560, DataRoot: "/var/d", GameID: "dos", BaseMediaID: baseID}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale generation insert_library_media: got %+v", resp)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "insert_library_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Path: "/tmp/f.img", Unit: uint8(cg.FesComputerPcFloppyUnitA), Size: 1474560, DataRoot: "/var/d", GameID: "dos", BaseMediaID: baseID, WriteProtected: m13BoolPtr(true)}).OK || !al.inserted.WriteProtected || al.inserted.Unit != 1 {
		t.Fatalf("valid pc floppy insert failed: %+v", al.inserted)
	}
	if !eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "insert_library_media", ExpectedPackageID: pkgID, ExpectedGeneration: gen, Path: "/tmp/g.st", Unit: 0, Size: 737280, DataRoot: "/var/d", GameID: "dungeon", BaseMediaID: baseID}).OK || al.inserted.Size != 737280 {
		t.Fatalf("valid atari st insert failed: %+v", al.inserted)
	}

	// reboot_required gate
	eng.rebootRequired = true
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_composed_core", PackagePath: "/opt/c", PackageID: pkgID, Composition: json.RawMessage(`{"base_sha256":"` + testM13Hex64("9") + `"}`)}); resp.OK || resp.Error.Code != "idle_failed" {
		t.Fatalf("reboot_required load_composed_core: got %+v", resp)
	}
}
