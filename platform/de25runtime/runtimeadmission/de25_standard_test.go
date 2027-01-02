// SPDX-License-Identifier: GPL-3.0-or-later
package runtimeadmission

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	c "github.com/fes-system/fes/platform/de25runtime/generated"
	de25gen "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/de25generated"
	g "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/generated"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func standardDescriptorFor(t *testing.T, core DE25StandardCore, fwSize int64) corepackage.Descriptor {
	t.Helper()
	var ifaces []corepackage.Interface
	for _, s := range de25StandardShell {
		if (!core.Gamepad && s.ID == c.FesComputerInterfaceGamepadPortsID) ||
			(core.KeyEvents && s.ID == c.FesComputerInterfaceKeyboardHidID) {
			continue
		}
		ifaces = append(ifaces, corepackage.Interface{ID: s.ID, Major: int64(s.Major), Minor: int64(s.Minor), Required: s.Required})
	}
	for _, s := range core.Interfaces {
		ifaces = append(ifaces, corepackage.Interface{ID: s.ID, Major: int64(s.Major), Minor: int64(s.Minor), Required: s.Required})
	}
	d := corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: core.ID, Name: core.ID, Version: "1.0.0", Description: "standard test"},
		Target: corepackage.Target{
			Platform:           de25gen.De25NanoProgrammingPlatform,
			Device:             de25gen.De25NanoProgrammingDevice,
			ProgrammingProfile: DE25LinuxComputerProfile,
		},
		Payload:    corepackage.Payload{File: "core.rbf", Size: 1024, SHA256: strings.Repeat("a", 64)},
		ABI:        corepackage.Contract{ID: c.FesComputerABIID, Major: 1, Minor: int64(core.ABIMinor)},
		Interfaces: ifaces,
		Build: corepackage.Build{
			ID:           "0123456789abcdef0123456789abcdef",
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
	}
	if fwSize > 0 {
		d.Format = 3
		sum := sha256.Sum256([]byte{1, 2, 3})
		d.ROM = &corepackage.ROM{
			ID:         "firmware",
			Role:       "firmware",
			SourceSize: fwSize,
			File:       "rom-map.json",
			Size:       128,
			SHA256:     hex.EncodeToString(sum[:]),
		}
	}
	return d
}

func TestDE25StandardCoresAdmissionParity(t *testing.T) {
	cores := DE25StandardCores()
	if len(cores) != 7 {
		t.Fatalf("got %d standard cores, want 7", len(cores))
	}
	for _, core := range cores {
		t.Run(core.ID, func(t *testing.T) {
			d := standardDescriptorFor(t, core, core.FirmwareBytes[0])
			if err := CheckDE25StandardComputerContract(d); err != nil {
				t.Fatalf("CheckDE25StandardComputerContract failed: %v", err)
			}
			if err := checkContract(d); err != nil {
				t.Fatalf("checkContract failed: %v", err)
			}
			minor, caps, ok := DE25StandardCoreCapabilities(core.ID)
			if !ok || minor != core.ABIMinor || caps&c.FesComputerCapabilityVideoFixed720p60 == 0 {
				t.Fatalf("invalid derived capabilities: minor=%d caps=%#x ok=%t", minor, caps, ok)
			}
			if core.FirmwareBytes[1] > 0 {
				d2 := standardDescriptorFor(t, core, core.FirmwareBytes[1])
				if err := CheckDE25StandardComputerContract(d2); err != nil {
					t.Fatalf("alternate firmware size %d rejected: %v", core.FirmwareBytes[1], err)
				}
			}
		})
	}
}

func TestDE25StandardContractRejectionsAndPC386Capture(t *testing.T) {
	pc386, ok := FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386")
	}
	d := standardDescriptorFor(t, pc386, 0)
	if !DeclaresDE25HPSWindow(d) || !DeclaresDE25AtaPaged(d) || DeclaresFirmwareUpload(d) {
		t.Fatal("unexpected pc386 interface helpers")
	}
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: PC386NativeCaptureID, Major: 1, Minor: 0, Required: false})
	if err := CheckDE25StandardComputerContract(d); err != nil {
		t.Fatalf("pc386 optional capture addon rejected: %v", err)
	}
	dBad := standardDescriptorFor(t, pc386, 0)
	dBad.Interfaces = append(dBad.Interfaces, corepackage.Interface{ID: c.FesComputerInterfaceKeyboardHidID, Major: 1, Minor: 0, Required: true})
	if got := ErrorCode(checkContract(dBad)); got != "unsupported_interface" {
		t.Fatalf("dual keyboard got %s want unsupported_interface", got)
	}
	// Also test checkContract directly on a non-DE25-standard profile to verify
	// computerContract enforces dual-keyboard rejection.
	dGeneric := standardDescriptorFor(t, pc386, 0)
	dGeneric.Target.Platform = "de10_nano"
	dGeneric.Target.Device = "5CSEBA6U23I7"
	dGeneric.Target.ProgrammingProfile = "fes-gp-v1"
	dGeneric.Interfaces = append(dGeneric.Interfaces, corepackage.Interface{ID: c.FesComputerInterfaceKeyboardHidID, Major: 1, Minor: 0, Required: true})
	if got := ErrorCode(computerContract(dGeneric)); got != "unsupported_interface" {
		t.Fatalf("generic computerContract dual keyboard got %s want unsupported_interface", got)
	}
	if _, err := NewDE25Compatibility(); err != nil {
		t.Fatalf("NewDE25Compatibility: %v", err)
	}

	menu := corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: "fes.menu", Name: "MENU", Version: "1.0.0", Description: "menu"},
		Target: corepackage.Target{
			Platform:           de25gen.De25NanoProgrammingPlatform,
			Device:             de25gen.De25NanoProgrammingDevice,
			ProgrammingProfile: DE25LinuxMenuProfile,
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: 1024, SHA256: strings.Repeat("a", 64)},
		ABI:     corepackage.Contract{ID: g.FesApplicationABIID, Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: g.FesApplicationInterfaceVideoFixed720p60ID, Major: 1, Minor: 0, Required: true},
			{ID: g.FesApplicationInterfaceVideoMenuDisplayID, Major: 1, Minor: 0, Required: true},
			{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
		},
		Build: corepackage.Build{
			ID:           "0123456789abcdef0123456789abcdef",
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
	}
	if err := CheckDE25MenuContract(menu); err != nil {
		t.Fatalf("CheckDE25MenuContract failed: %v", err)
	}
}

func TestDE25NativeCaptureAndHPSWindowAdmission(t *testing.T) {
	for _, coreID := range []string{"fes.spectrum", "fes.zx81"} {
		core, ok := FindDE25StandardCore(coreID)
		if !ok {
			t.Fatalf("missing %s", coreID)
		}
		base := standardDescriptorFor(t, core, core.FirmwareBytes[0])
		_, baseCaps, ok := DE25StandardCoreDescriptorCapabilities(base)
		if !ok || baseCaps&c.FesComputerCapabilityMemoryHpsDdr != 0 {
			t.Fatalf("%s base caps unexpectedly include MemoryHpsDdr: caps=%#x ok=%t", coreID, baseCaps, ok)
		}

		withCapture := standardDescriptorFor(t, core, core.FirmwareBytes[0])
		withCapture.Interfaces = append(withCapture.Interfaces,
			corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: false},
		)
		if err := CheckDE25StandardComputerContract(withCapture); err != nil {
			t.Fatalf("%s DE25 native capture admitted failed: %v", coreID, err)
		}
		if err := checkContract(withCapture); err != nil {
			t.Fatalf("%s checkContract failed: %v", coreID, err)
		}
		_, capCaps, ok := DE25StandardCoreDescriptorCapabilities(withCapture)
		if !ok || capCaps&c.FesComputerCapabilityMemoryHpsDdr == 0 {
			t.Fatalf("%s descriptor caps missing MemoryHpsDdr: caps=%#x ok=%t", coreID, capCaps, ok)
		}

		noWindow := standardDescriptorFor(t, core, core.FirmwareBytes[0])
		noWindow.Interfaces = append(noWindow.Interfaces,
			corepackage.Interface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: false},
		)
		if CheckDE25StandardComputerContract(noWindow) == nil {
			t.Fatalf("%s accepted %s without HPS window", coreID, DE25NativeCaptureID)
		}

		reqCapture := standardDescriptorFor(t, core, core.FirmwareBytes[0])
		reqCapture.Interfaces = append(reqCapture.Interfaces,
			corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: true},
		)
		if CheckDE25StandardComputerContract(reqCapture) == nil {
			t.Fatalf("%s accepted required %s", coreID, DE25NativeCaptureID)
		}

		onlyDdr := standardDescriptorFor(t, core, core.FirmwareBytes[0])
		onlyDdr.Interfaces = append(onlyDdr.Interfaces,
			corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
		)
		if CheckDE25StandardComputerContract(onlyDdr) == nil {
			t.Fatalf("%s accepted HPS DDR without HPS window", coreID)
		}

		onlyWin := standardDescriptorFor(t, core, core.FirmwareBytes[0])
		onlyWin.Interfaces = append(onlyWin.Interfaces,
			corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
		)
		if CheckDE25StandardComputerContract(onlyWin) == nil {
			t.Fatalf("%s accepted HPS window without HPS DDR", coreID)
		}
	}

	zx81, _ := FindDE25StandardCore("fes.zx81")
	staticCapture := standardDescriptorFor(t, zx81, 0)
	staticCapture.Target.ProgrammingProfile = DE25LinuxStaticComputerProfile
	staticCapture.Interfaces = append(staticCapture.Interfaces,
		corepackage.Interface{ID: zx81.StaticBus, Major: 2, Minor: 0, Required: false},
		corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
		corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
		corepackage.Interface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: false},
	)
	if CheckDE25StandardComputerContract(staticCapture) == nil {
		t.Fatal("static profile accepted HPS window / native capture")
	}
}

func TestDE25InterfaceDrivenAdmissionPCP5AndNovelCores(t *testing.T) {
	pc386, ok := FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386")
	}

	// fes.pcp5: adds fes.gamepad.ports and fes.media.pc-floppy alongside PC386-style interfaces.
	pcp5 := standardDescriptorFor(t, pc386, 0)
	pcp5.Core = corepackage.Core{ID: "fes.pcp5", Name: "FES pcp5", Version: "0.1.0", Description: "Pentium-class PC"}
	pcp5.Interfaces = append(pcp5.Interfaces,
		corepackage.Interface{ID: c.FesComputerInterfaceGamepadPortsID, Major: 1, Minor: 0, Required: true},
		corepackage.Interface{ID: c.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true},
		corepackage.Interface{ID: PC386NativeCaptureID, Major: 1, Minor: 0, Required: false},
	)
	if err := CheckDE25StandardComputerContract(pcp5); err != nil {
		t.Fatalf("CheckDE25StandardComputerContract(fes.pcp5) failed: %v", err)
	}
	if err := checkContract(pcp5); err != nil {
		t.Fatalf("checkContract(fes.pcp5) failed: %v", err)
	}
	minor, caps, ok := DE25StandardCoreDescriptorCapabilities(pcp5)
	if !ok || minor != 1 ||
		caps&c.FesComputerCapabilityMediaPcFloppy == 0 ||
		caps&c.FesComputerCapabilityGamepadPorts == 0 ||
		caps&c.FesComputerCapabilityPc386Machine == 0 ||
		caps&c.FesComputerCapabilityKeyboardEvents == 0 {
		t.Fatalf("unexpected fes.pcp5 capabilities: minor=%d caps=%#x ok=%t", minor, caps, ok)
	}

	// Novel standard machine ID (e.g. fes.pc286 / fes.custom-pc) admitted purely by interfaces.
	zx81, _ := FindDE25StandardCore("fes.zx81")
	pc286 := standardDescriptorFor(t, zx81, 0)
	pc286.Core = corepackage.Core{ID: "fes.pc286", Name: "FES pc286", Version: "1.0.0", Description: "PC/286"}
	if err := CheckDE25StandardComputerContract(pc286); err != nil {
		t.Fatalf("CheckDE25StandardComputerContract(fes.pc286) failed: %v", err)
	}

	// Unknown optional interface is ignored; unknown required interface is rejected.
	opt := standardDescriptorFor(t, pc386, 0)
	opt.Interfaces = append(opt.Interfaces, corepackage.Interface{ID: "fes.future.optional", Major: 1, Minor: 0, Required: false})
	if err := CheckDE25StandardComputerContract(opt); err != nil {
		t.Fatalf("unknown optional interface rejected: %v", err)
	}
	req := standardDescriptorFor(t, pc386, 0)
	req.Interfaces = append(req.Interfaces, corepackage.Interface{ID: "fes.future.required", Major: 1, Minor: 0, Required: true})
	if got := ErrorCode(CheckDE25StandardComputerContract(req)); got != "unsupported_interface" {
		t.Fatalf("unknown required interface got %s want unsupported_interface", got)
	}

	// fes.media.pc-floppy-adf adds no capability and needs the drives.
	adf := pcp5
	adf.Interfaces = append(slices.Clone(pcp5.Interfaces), corepackage.Interface{ID: protocol.PcFloppyAdfInterfaceID, Major: 1, Required: true})
	if err := CheckDE25StandardComputerContract(adf); err != nil {
		t.Fatalf("pc-floppy-adf: %v", err)
	}
	if _, adfCaps, ok := DE25StandardCoreDescriptorCapabilities(adf); !ok || adfCaps != caps {
		t.Fatalf("pc-floppy-adf capabilities %#x, want %#x", adfCaps, caps)
	}
	noDrives := adf
	noDrives.Interfaces = slices.DeleteFunc(slices.Clone(adf.Interfaces), func(i corepackage.Interface) bool { return i.ID == c.FesComputerInterfaceMediaPcFloppyID })
	if got := ErrorCode(CheckDE25StandardComputerContract(noDrives)); got != "unsupported_interface" {
		t.Fatalf("pc-floppy-adf without drives got %s want unsupported_interface", got)
	}

	// fes.media.atari-st-floppy-tracks lets the Atari ST drive take raw tracks too.
	// It is optional, adds no capability and needs fes.media.atari-st-floppy-geometry.
	atariSt, _ := FindDE25StandardCore("fes.atari-st")
	stBase := standardDescriptorFor(t, atariSt, 196608)
	stBase.Interfaces = slices.DeleteFunc(slices.Clone(stBase.Interfaces), func(i corepackage.Interface) bool { return i.ID == corepackage.AtariStTracksInterfaceID })
	_, stBaseCaps, ok := DE25StandardCoreDescriptorCapabilities(stBase)
	if !ok {
		t.Fatal("fes.atari-st base capabilities unavailable")
	}
	stTracks := stBase
	stTracks.Interfaces = append(slices.Clone(stBase.Interfaces), corepackage.Interface{ID: corepackage.AtariStTracksInterfaceID, Major: 1})
	if err := CheckDE25StandardComputerContract(stTracks); err != nil {
		t.Fatalf("atari-st-floppy-tracks: %v", err)
	}
	if _, gotCaps, ok := DE25StandardCoreDescriptorCapabilities(stTracks); !ok || gotCaps != stBaseCaps {
		t.Fatalf("atari-st-floppy-tracks capabilities %#x, want %#x", gotCaps, stBaseCaps)
	}
	for _, bad := range [][]corepackage.Interface{
		append(slices.Clone(stBase.Interfaces), corepackage.Interface{ID: corepackage.AtariStTracksInterfaceID, Major: 1, Required: true}),
		append(slices.DeleteFunc(slices.Clone(stBase.Interfaces), func(i corepackage.Interface) bool { return i.ID == c.FesComputerInterfaceMediaAtariStFloppyGeometryID }), corepackage.Interface{ID: corepackage.AtariStTracksInterfaceID, Major: 1}),
	} {
		d := stBase
		d.Interfaces = bad
		if got := ErrorCode(CheckDE25StandardComputerContract(d)); got != "unsupported_interface" {
			t.Fatalf("atari-st-floppy-tracks got %s want unsupported_interface", got)
		}
	}

	// fes.media.pc-floppy-tracks lets those drives take raw tracks too. It is
	// optional, adds no capability and needs fes.media.pc-floppy-adf.
	tracks := adf
	tracks.Interfaces = append(slices.Clone(adf.Interfaces), corepackage.Interface{ID: protocol.PcFloppyTracksInterfaceID, Major: 1})
	if err := CheckDE25StandardComputerContract(tracks); err != nil {
		t.Fatalf("pc-floppy-tracks: %v", err)
	}
	if _, tracksCaps, ok := DE25StandardCoreDescriptorCapabilities(tracks); !ok || tracksCaps != caps {
		t.Fatalf("pc-floppy-tracks capabilities %#x, want %#x", tracksCaps, caps)
	}
	for _, bad := range [][]corepackage.Interface{
		append(slices.Clone(adf.Interfaces), corepackage.Interface{ID: protocol.PcFloppyTracksInterfaceID, Major: 1, Required: true}),
		append(slices.Clone(pcp5.Interfaces), corepackage.Interface{ID: protocol.PcFloppyTracksInterfaceID, Major: 1}),
	} {
		d := adf
		d.Interfaces = bad
		if got := ErrorCode(CheckDE25StandardComputerContract(d)); got != "unsupported_interface" {
			t.Fatalf("pc-floppy-tracks got %s want unsupported_interface", got)
		}
	}

	// fes.fabric.de25-ata-paged-large raises the paged disk's limit. It is
	// optional, adds no capability and needs the paged disk.
	large := pcp5
	large.Interfaces = append(slices.Clone(pcp5.Interfaces), corepackage.Interface{ID: protocol.De25AtaPagedLargeInterfaceID, Major: 1})
	if err := CheckDE25StandardComputerContract(large); err != nil {
		t.Fatalf("de25-ata-paged-large: %v", err)
	}
	if _, largeCaps, ok := DE25StandardCoreDescriptorCapabilities(large); !ok || largeCaps != caps {
		t.Fatalf("de25-ata-paged-large capabilities %#x, want %#x", largeCaps, caps)
	}
	if protocol.AtaDiskMaxBytesFor(pcp5) != protocol.AtaDiskPagedMaxBytes || protocol.AtaDiskMaxBytesFor(large) != protocol.AtaDiskLargeMaxBytes ||
		protocol.AtaDiskStatusMaxBytesFor(large) != protocol.AtaDiskPagedMaxBytes {
		t.Fatal("hard-disk limits")
	}
	required := large
	required.Interfaces = slices.Clone(large.Interfaces)
	required.Interfaces[len(required.Interfaces)-1].Required = true
	if got := ErrorCode(CheckDE25StandardComputerContract(required)); got != "unsupported_interface" {
		t.Fatalf("required de25-ata-paged-large got %s want unsupported_interface", got)
	}

	// fes.fabric.de25-save-memory adds no capability either and needs the CD drive.
	cd := pcp5
	cd.Interfaces = append(slices.Clone(pcp5.Interfaces), corepackage.Interface{ID: c.FesComputerInterfaceMediaAtapiCdID, Major: 1, Required: true})
	_, cdCaps, _ := DE25StandardCoreDescriptorCapabilities(cd)
	saves := cd
	saves.Interfaces = append(slices.Clone(cd.Interfaces), corepackage.Interface{ID: protocol.SaveMemoryInterfaceID, Major: 1, Required: true})
	if err := CheckDE25StandardComputerContract(saves); err != nil {
		t.Fatalf("save memory: %v", err)
	}
	if _, got, ok := DE25StandardCoreDescriptorCapabilities(saves); !ok || got != cdCaps {
		t.Fatalf("save memory capabilities %#x, want %#x", got, cdCaps)
	}
	noCD := pcp5
	noCD.Interfaces = append(slices.Clone(pcp5.Interfaces), corepackage.Interface{ID: protocol.SaveMemoryInterfaceID, Major: 1, Required: true})
	if got := ErrorCode(CheckDE25StandardComputerContract(noCD)); got != "unsupported_interface" {
		t.Fatalf("save memory without a CD drive got %s want unsupported_interface", got)
	}

	// fes.media.pc-floppy requires fes.fabric.de25-hps-window and ABI minor >= 1.
	pcxt, _ := FindDE25StandardCore("fes.pcxt-dos")
	noWinFloppy := standardDescriptorFor(t, pcxt, int64(pcxt.FirmwareBytes[0]))
	noWinFloppy.Interfaces = append(noWinFloppy.Interfaces, corepackage.Interface{ID: c.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true})
	if got := ErrorCode(CheckDE25StandardComputerContract(noWinFloppy)); got != "unsupported_interface" {
		t.Fatalf("pc-floppy without HPS window got %s want unsupported_interface", got)
	}
	lowABI := pcp5
	lowABI.ABI.Minor = 0
	if got := ErrorCode(CheckDE25StandardComputerContract(lowABI)); got != "unsupported_abi" {
		t.Fatalf("pc-floppy with ABI 1.0 got %s want unsupported_abi", got)
	}

	// fes.media.atapi-cd admission, capability bit, HPS window dependency, and ABI >= 1.1 guard.
	pcp5CD := standardDescriptorFor(t, pc386, 0)
	pcp5CD.Core = corepackage.Core{ID: "fes.pcp5", Name: "FES pcp5", Version: "0.1.0", Description: "Pentium-class PC"}
	pcp5CD.Interfaces = append(pcp5CD.Interfaces,
		corepackage.Interface{ID: c.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true},
		corepackage.Interface{ID: c.FesComputerInterfaceMediaAtapiCdID, Major: 1, Minor: 0, Required: true},
	)
	if err := CheckDE25StandardComputerContract(pcp5CD); err != nil {
		t.Fatalf("CheckDE25StandardComputerContract(atapi-cd) failed: %v", err)
	}
	minor, caps, ok = DE25StandardCoreDescriptorCapabilities(pcp5CD)
	if !ok || minor != 1 || caps&c.FesComputerCapabilityMediaAtapiCd == 0 {
		t.Fatalf("expected FesComputerCapabilityMediaAtapiCd in caps: minor=%d caps=%#x ok=%t", minor, caps, ok)
	}
	noWinCD := standardDescriptorFor(t, pcxt, int64(pcxt.FirmwareBytes[0]))
	noWinCD.Interfaces = append(noWinCD.Interfaces, corepackage.Interface{ID: c.FesComputerInterfaceMediaAtapiCdID, Major: 1, Minor: 0, Required: true})
	if got := ErrorCode(CheckDE25StandardComputerContract(noWinCD)); got != "unsupported_interface" {
		t.Fatalf("atapi-cd without HPS window got %s want unsupported_interface", got)
	}
	lowCdABI := pcp5CD
	lowCdABI.ABI.Minor = 0
	if got := ErrorCode(CheckDE25StandardComputerContract(lowCdABI)); got != "unsupported_abi" {
		t.Fatalf("atapi-cd with ABI 1.0 got %s want unsupported_abi", got)
	}

	// fes.fabric.de25-model3-loader admission on Format 2 and Format 6 packages.
	m3Base := func(format int64) corepackage.Descriptor {
		ifaces := make([]corepackage.Interface, 0, len(de25StandardShell)+3)
		for _, s := range de25StandardShell {
			ifaces = append(ifaces, corepackage.Interface{ID: s.ID, Major: int64(s.Major), Minor: int64(s.Minor), Required: s.Required})
		}
		ifaces = append(ifaces,
			corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25Model3LoaderInterfaceID, Major: 1, Minor: 0, Required: true},
		)
		return corepackage.Descriptor{
			Format: format,
			Core:   corepackage.Core{ID: protocol.Model3Core, Name: "Sega Model 3", Version: "1.0.0", Description: "Model 3"},
			Target: corepackage.Target{
				Platform:           de25gen.De25NanoProgrammingPlatform,
				Device:             de25gen.De25NanoProgrammingDevice,
				ProgrammingProfile: DE25LinuxComputerProfile,
			},
			Payload:    corepackage.Payload{File: "core.rbf", Size: 1024, SHA256: strings.Repeat("a", 64)},
			ABI:        corepackage.Contract{ID: c.FesComputerABIID, Major: 1, Minor: 0},
			Interfaces: ifaces,
			Build: corepackage.Build{
				ID:           "0123456789abcdef0123456789abcdef",
				Repository:   "https://example.invalid/fes.git",
				Revision:     strings.Repeat("b", 40),
				RecipeSHA256: strings.Repeat("c", 64),
				Toolchain:    "quartus-pro 26.3",
			},
		}
	}
	for _, format := range []int64{2, 6} {
		desc := m3Base(format)
		if !DeclaresDE25Model3Loader(desc) || !protocol.DeclaresModel3(desc) {
			t.Fatalf("format %d Model 3 descriptor not recognized", format)
		}
		if err := CheckDE25StandardComputerContract(desc); err != nil {
			t.Fatalf("CheckDE25StandardComputerContract(model3 format %d) failed: %v", format, err)
		}
	}
	noWinM3 := m3Base(2)
	noWinM3.Interfaces = append(noWinM3.Interfaces[:len(noWinM3.Interfaces)-2], noWinM3.Interfaces[len(noWinM3.Interfaces)-1])
	if got := ErrorCode(CheckDE25StandardComputerContract(noWinM3)); got != "unsupported_interface" {
		t.Fatalf("model3 without HPS window got %s want unsupported_interface", got)
	}

	ndsBase := func(format int64) corepackage.Descriptor {
		var ifaces []corepackage.Interface
		for _, s := range de25StandardShell {
			ifaces = append(ifaces, corepackage.Interface{ID: s.ID, Major: int64(s.Major), Minor: int64(s.Minor), Required: s.Required})
		}
		ifaces = append(ifaces,
			corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25NDSLoaderInterfaceID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: false},
		)
		return corepackage.Descriptor{
			Format: format,
			Core:   corepackage.Core{ID: protocol.NDSCore, Name: "Nintendo DS", Version: "1.0.0", Description: "NDS"},
			Target: corepackage.Target{
				Platform:           de25gen.De25NanoProgrammingPlatform,
				Device:             de25gen.De25NanoProgrammingDevice,
				ProgrammingProfile: DE25LinuxComputerProfile,
			},
			Payload:    corepackage.Payload{File: "core.rbf", Size: 1024, SHA256: strings.Repeat("a", 64)},
			ABI:        corepackage.Contract{ID: c.FesComputerABIID, Major: 1, Minor: 0},
			Interfaces: ifaces,
			Build: corepackage.Build{
				ID:           "0123456789abcdef0123456789abcdef",
				Repository:   "https://example.invalid/fes.git",
				Revision:     strings.Repeat("b", 40),
				RecipeSHA256: strings.Repeat("c", 64),
				Toolchain:    "quartus-pro 26.3",
			},
		}
	}
	for _, format := range []int64{2, 6} {
		desc := ndsBase(format)
		if !DeclaresDE25NDSLoader(desc) || !protocol.DeclaresNDS(desc) {
			t.Fatalf("format %d NDS descriptor not recognized", format)
		}
		if err := CheckDE25StandardComputerContract(desc); err != nil {
			t.Fatalf("CheckDE25StandardComputerContract(nds format %d) failed: %v", format, err)
		}
	}
	noWinNDS := ndsBase(2)
	noWinNDS.Interfaces = append(noWinNDS.Interfaces[:len(de25StandardShell)+1], noWinNDS.Interfaces[len(de25StandardShell)+2:]...)
	if got := ErrorCode(CheckDE25StandardComputerContract(noWinNDS)); got != "unsupported_interface" {
		t.Fatalf("nds without HPS window got %s want unsupported_interface", got)
	}
	noMemNDS := ndsBase(2)
	noMemNDS.Interfaces = append(noMemNDS.Interfaces[:len(de25StandardShell)], noMemNDS.Interfaces[len(de25StandardShell)+1:]...)
	if got := ErrorCode(CheckDE25StandardComputerContract(noMemNDS)); got != "unsupported_interface" {
		t.Fatalf("nds without HPS DDR got %s want unsupported_interface", got)
	}
}

func misterShellDescriptor(minor int64, withMedia, withCapture bool) corepackage.Descriptor {
	ifaces := []corepackage.Interface{
		{ID: c.FesComputerInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
		{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
		{ID: displayPlane, Major: 1, Minor: 0, Required: true},
		{ID: GamepadInterfaceID, Major: 1, Minor: 0, Required: true},
		{ID: c.FesComputerInterfaceVideoFixed720p60ID, Major: 1, Minor: 0, Required: true},
		{ID: c.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0, Required: true},
	}
	if minor >= 3 {
		ifaces = append(ifaces,
			corepackage.Interface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
		)
	}
	if withMedia {
		ifaces = append(ifaces,
			corepackage.Interface{ID: g.FesSimpleComputerInterfaceMediaBlobID, Major: 1, Minor: 0, Required: true},
			corepackage.Interface{ID: g.FesSimpleComputerInterfaceMediaBlobStreamID, Major: 1, Minor: 0, Required: true},
		)
	}
	if minor >= 3 && withCapture {
		ifaces = append(ifaces, corepackage.Interface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: false})
	}
	return corepackage.Descriptor{
		Format: 2,
		Core:   corepackage.Core{ID: "mister.nes", Name: "NES", Version: "1.0.0", Description: "MiSTer NES"},
		Target: corepackage.Target{
			Platform:           de25gen.De25NanoProgrammingPlatform,
			Device:             de25gen.De25NanoProgrammingDevice,
			ProgrammingProfile: DE25MisterShellProfile,
		},
		Payload:    corepackage.Payload{File: "core.rbf", Size: 1024, SHA256: strings.Repeat("a", 64)},
		ABI:        corepackage.Contract{ID: DE25MisterShellABIID, Major: 1, Minor: minor},
		Interfaces: ifaces,
		Build: corepackage.Build{
			ID:           "0123456789abcdef0123456789abcdef",
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
	}
}

func TestDE25MisterShellContract(t *testing.T) {
	compat, err := NewDE25Compatibility()
	if err != nil {
		t.Fatalf("NewDE25Compatibility: %v", err)
	}
	for _, tc := range []struct {
		name        string
		minor       int64
		withMedia   bool
		withCapture bool
	}{
		{name: "1.0-bare", minor: 0},
		{name: "1.2-media", minor: 2, withMedia: true},
		{name: "1.3-window", minor: 3, withMedia: false, withCapture: false},
		{name: "1.3-full", minor: 3, withMedia: true, withCapture: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := misterShellDescriptor(tc.minor, tc.withMedia, tc.withCapture)
			if err := CheckDE25MisterShellContract(d); err != nil {
				t.Fatalf("CheckDE25MisterShellContract: %v", err)
			}
			if err := compat.checkDescriptor(d); err != nil {
				t.Fatalf("compat.checkDescriptor: %v", err)
			}
		})
	}

	// Reject wrong Core.ID prefix, non-empty system, half media pair, missing window on 1.3, required capture, and extra interface.
	badPrefix := misterShellDescriptor(3, true, true)
	badPrefix.Core.ID = "fes.nes"
	if got := ErrorCode(CheckDE25MisterShellContract(badPrefix)); got != "unsupported_abi" {
		t.Fatalf("badPrefix got %s want unsupported_abi", got)
	}
	badSystem := misterShellDescriptor(3, true, true)
	badSystem.Core.System = "nes"
	if got := ErrorCode(CheckDE25MisterShellContract(badSystem)); got != "unsupported_abi" {
		t.Fatalf("badSystem got %s want unsupported_abi", got)
	}
	noWindow := misterShellDescriptor(2, false, false)
	noWindow.ABI.Minor = 3
	if got := ErrorCode(CheckDE25MisterShellContract(noWindow)); got != "unsupported_interface" {
		t.Fatalf("1.3 without window got %s want unsupported_interface", got)
	}
	halfMedia := misterShellDescriptor(3, true, false)
	halfMedia.Interfaces = halfMedia.Interfaces[:len(halfMedia.Interfaces)-1]
	if got := ErrorCode(CheckDE25MisterShellContract(halfMedia)); got != "unsupported_interface" {
		t.Fatalf("half media got %s want unsupported_interface", got)
	}
	reqCapture := misterShellDescriptor(3, true, true)
	reqCapture.Interfaces[len(reqCapture.Interfaces)-1].Required = true
	if got := ErrorCode(CheckDE25MisterShellContract(reqCapture)); got != "unsupported_interface" {
		t.Fatalf("required capture got %s want unsupported_interface", got)
	}
	extra := misterShellDescriptor(3, false, false)
	extra.Interfaces = append(extra.Interfaces, corepackage.Interface{ID: "fes.extra.iface", Major: 1, Minor: 0, Required: false})
	if got := ErrorCode(CheckDE25MisterShellContract(extra)); got != "unsupported_interface" {
		t.Fatalf("extra interface got %s want unsupported_interface", got)
	}

	// A core that takes a pad with its sticks declares it once, required.
	sticks := misterShellDescriptor(5, true, true)
	sticks.Interfaces = append(sticks.Interfaces, corepackage.Interface{ID: GamepadAnalogInterfaceID, Major: 1, Minor: 0, Required: true})
	if err := CheckDE25MisterShellContract(sticks); err != nil {
		t.Fatalf("sticks: %v", err)
	}
	if err := compat.checkDescriptor(sticks); err != nil {
		t.Fatalf("compat.checkDescriptor(sticks): %v", err)
	}
	sticks.Interfaces[len(sticks.Interfaces)-1].Required = false
	if got := ErrorCode(CheckDE25MisterShellContract(sticks)); got != "unsupported_interface" {
		t.Fatalf("optional sticks got %s want unsupported_interface", got)
	}

	// The arcade contract supplements the shell, alongside media and analog input.
	rotation := corepackage.Interface{ID: protocol.ArcadeRotationInterfaceID, Major: 1, Required: true}
	arcade := misterShellDescriptor(12, true, true)
	arcade.Interfaces = append(arcade.Interfaces, rotation, corepackage.Interface{ID: GamepadAnalogInterfaceID, Major: 1, Required: true})
	if err := CheckDE25MisterShellContract(arcade); err != nil {
		t.Fatal(err)
	}
	if err := compat.checkDescriptor(arcade); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []corepackage.Interface{
		{ID: rotation.ID, Major: 1},
		{ID: rotation.ID, Major: 2, Required: true},
		{ID: rotation.ID, Major: 1, Minor: 1, Required: true},
	} {
		core := misterShellDescriptor(12, true, true)
		core.Interfaces = append(core.Interfaces, bad)
		if got := ErrorCode(CheckDE25MisterShellContract(core)); got != "unsupported_interface" {
			t.Fatalf("bad arcade declaration %+v: %s", bad, got)
		}
	}

	// Format-6 declarative slots are admitted on both MiSTer shell and standard computer contracts.
	f6Shell := misterShellDescriptor(3, true, true)
	f6Shell.Format = 6
	f6Shell.Media = &corepackage.MediaDeclaration{
		Slots: []corepackage.MediaSlotDescriptor{{
			ID: "cart", Kind: "cartridge", Transport: "mister-ioctl",
			TargetIndex: 0, Required: true, Extensions: []string{".gba"},
			MinBytes: 1024, MaxBytes: 32 << 20,
		}},
	}
	f6Shell.Firmware = &corepackage.FirmwareDeclaration{
		Slots: []corepackage.FirmwareSlotDescriptor{{
			ID: "gba_bios", Delivery: "mister-ioctl",
			Files: []corepackage.FirmwareFileDescriptor{{
				Role: "bios", TargetIndex: 0,
				Candidates: []string{"gba_bios.bin"}, Sizes: []int64{16 << 10},
			}},
		}},
	}
	if err := CheckDE25MisterShellContract(f6Shell); err != nil {
		t.Fatalf("CheckDE25MisterShellContract(format6): %v", err)
	}
	if err := compat.checkDescriptor(f6Shell); err != nil {
		t.Fatalf("compat.checkDescriptor(format6): %v", err)
	}

	cores := DE25StandardCores()
	f6Std := standardDescriptorFor(t, cores[0], 0)
	f6Std.Format = 6
	f6Std.Media = &corepackage.MediaDeclaration{
		Slots: []corepackage.MediaSlotDescriptor{{
			ID: "tape", Kind: "cassette", Transport: "removable",
			TargetIndex: 0, Extensions: []string{".p"},
			MinBytes: 1, MaxBytes: 64 << 10,
		}},
	}
	if err := CheckDE25StandardComputerContract(f6Std); err != nil {
		t.Fatalf("CheckDE25StandardComputerContract(format6): %v", err)
	}
}

func TestCoreV2ContractAdmissionAndRejections(t *testing.T) {
	baseV2 := func(profile, platform, device string, ifaces []corepackage.Interface) corepackage.Descriptor {
		return corepackage.Descriptor{
			Format: 2,
			Core:   corepackage.Core{ID: "fes.test-v2", Name: "Test V2", Version: "1.0.0", Description: "core v2 test"},
			Target: corepackage.Target{Platform: platform, Device: device, ProgrammingProfile: profile},
			Payload: corepackage.Payload{File: "core.rbf", Size: 1024, SHA256: strings.Repeat("a", 64)},
			ABI:    corepackage.Contract{ID: DE25CoreV2ABIID, Major: int64(DE25CoreV2ABIMajor), Minor: int64(DE25CoreV2ABIMinor)},
			Interfaces: ifaces,
			Build: corepackage.Build{
				ID:           "0123456789abcdef0123456789abcdef",
				Repository:   "https://example.invalid/fes.git",
				Revision:     strings.Repeat("b", 40),
				RecipeSHA256: strings.Repeat("c", 64),
				Toolchain:    "quartus-pro 26.3",
			},
		}
	}
	de25Compat, err := NewDE25Compatibility()
	if err != nil {
		t.Fatalf("NewDE25Compatibility: %v", err)
	}
	de10Compat, err := NewDE10Compatibility()
	if err != nil {
		t.Fatalf("NewDE10Compatibility: %v", err)
	}

	// Valid Format 6 cartridge (rom-load, unit 0) + disk (removable, unit 1).
	cartDisk := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0, Required: true},
		{ID: displayPlane, Major: 1, Minor: 0, Required: true},
		{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
		{ID: g.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceInputGamepadID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceStorageRomLoadID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceStorageRemovableID, Major: 1, Minor: 0, Required: true},
	})
	cartDisk.Format = 6
	cartDisk.Media = &corepackage.MediaDeclaration{
		Slots: []corepackage.MediaSlotDescriptor{
			{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".col"}},
			{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 1, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
		},
	}
	if err := CheckDE25CoreV2Contract(cartDisk); err != nil {
		t.Fatalf("CheckDE25CoreV2Contract(cart+disk): %v", err)
	}
	if err := de25Compat.checkDescriptor(cartDisk); err != nil {
		t.Fatalf("de25Compat.checkDescriptor(cart+disk): %v", err)
	}
	gotCaps := DE25CoreV2Capabilities(cartDisk)
	wantCaps := g.FesCoreCapabilityVideoScanout | g.FesCoreCapabilityVideoOverlay |
		g.FesCoreCapabilityAudioPcmS16Stereo48k | g.FesCoreCapabilityInputGamepad |
		g.FesCoreCapabilityStorageRomLoad | g.FesCoreCapabilityStorageRemovable
	if gotCaps != wantCaps {
		t.Fatalf("DE25CoreV2Capabilities = %#x, want %#x", gotCaps, wantCaps)
	}

	// Valid DE10 fes.core 2.0 via coreV2Contract.
	de10CartDisk := baseV2("fes-gp-v1", g.De10NanoProgrammingPlatform, g.De10NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0, Required: true},
		{ID: displayPlane, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceStorageRomLoadID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceStorageRemovableID, Major: 1, Minor: 0, Required: true},
	})
	de10CartDisk.Format = 6
	de10CartDisk.Media = cartDisk.Media
	if err := de10Compat.checkDescriptor(de10CartDisk); err != nil {
		t.Fatalf("de10Compat.checkDescriptor(cart+disk): %v", err)
	}

	// Valid Format 2 minimal menu mode.
	menu := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceVideoBlitterID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceAudioHostPcmID, Major: 1, Minor: 0, Required: true},
		{ID: displayPlane, Major: 1, Minor: 0, Required: true},
		{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
	})
	if err := CheckDE25CoreV2Contract(menu); err != nil {
		t.Fatalf("CheckDE25CoreV2Contract(menu): %v", err)
	}

	// Reject missing fes.video.scanout.
	noScanout := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
	})
	if got := ErrorCode(CheckDE25CoreV2Contract(noScanout)); got != "unsupported_interface" {
		t.Fatalf("missing scanout got %s want unsupported_interface", got)
	}

	// Reject blitter without overlay.
	blitOnly := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceVideoBlitterID, Major: 1, Minor: 0, Required: true},
	})
	if got := ErrorCode(CheckDE25CoreV2Contract(blitOnly)); got != "unsupported_interface" {
		t.Fatalf("blitter without overlay got %s want unsupported_interface", got)
	}

	// Reject host-pcm without pcm-s16-stereo-48k.
	hostPcmOnly := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceAudioHostPcmID, Major: 1, Minor: 0, Required: true},
	})
	if got := ErrorCode(CheckDE25CoreV2Contract(hostPcmOnly)); got != "unsupported_interface" {
		t.Fatalf("host-pcm without audio got %s want unsupported_interface", got)
	}

	// Reject storage.block without hps-ddr.
	blockNoDDR := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
		{ID: g.FesCoreInterfaceStorageBlockID, Major: 1, Minor: 0, Required: true},
	})
	if got := ErrorCode(CheckDE25CoreV2Contract(blockNoDDR)); got != "unsupported_interface" {
		t.Fatalf("block without hps-ddr got %s want unsupported_interface", got)
	}

	// Reject slot without matching storage interface.
	missingStorage := baseV2(DE25CoreV2Profile, de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, []corepackage.Interface{
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
	})
	missingStorage.Format = 6
	missingStorage.Media = cartDisk.Media
	if got := ErrorCode(CheckDE25CoreV2Contract(missingStorage)); got != "unsupported_interface" {
		t.Fatalf("missing storage iface got %s want unsupported_interface", got)
	}

	// Reject duplicate media target_index.
	dupMedia := cartDisk
	dupMedia.Media = &corepackage.MediaDeclaration{
		Slots: []corepackage.MediaSlotDescriptor{
			{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20},
			{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 0, MinBytes: 1024, MaxBytes: 1 << 20},
		},
	}
	if got := ErrorCode(CheckDE25CoreV2Contract(dupMedia)); got != "invalid_package" {
		t.Fatalf("dup media target_index got %s want invalid_package", got)
	}

	// Reject firmware rom-load colliding with media slot.
	fwCollide := cartDisk
	fwCollide.Firmware = &corepackage.FirmwareDeclaration{
		Slots: []corepackage.FirmwareSlotDescriptor{{
			ID: "bios", Required: true, Delivery: "rom-load",
			Files: []corepackage.FirmwareFileDescriptor{{Role: "bios", TargetIndex: 0, Sizes: []int64{8192}}},
		}},
	}
	if got := ErrorCode(CheckDE25CoreV2Contract(fwCollide)); got != "invalid_package" {
		t.Fatalf("fw rom-load collision got %s want invalid_package", got)
	}
}

func TestDE25Format6CPUOverridesAdmission(t *testing.T) {
	payload := make([]byte, 128)
	sum := sha256.Sum256(payload)
	valid := corepackage.Descriptor{
		Format:  6,
		Core:    corepackage.Core{ID: "fes.test-cpu", Name: "Test CPU", Version: "1.0.0", Description: "format 6 cpu test"},
		Target:  corepackage.Target{Platform: de25gen.De25NanoProgrammingPlatform, Device: de25gen.De25NanoProgrammingDevice, ProgrammingProfile: DE25CoreV2Profile},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])},
		ABI:     corepackage.Contract{ID: DE25CoreV2ABIID, Major: int64(DE25CoreV2ABIMajor), Minor: int64(DE25CoreV2ABIMinor)},
		Interfaces: []corepackage.Interface{
			{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
			{ID: g.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0, Required: true},
			{ID: displayPlane, Major: 1, Minor: 0, Required: true},
			{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
		},
		Build: corepackage.Build{
			ID:           "0123456789abcdef0123456789abcdef",
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
		CPU: &corepackage.CPUDeclaration{
			ABI: corepackage.AppCoreABI,
			Slots: &corepackage.CPUSlotsDeclaration{
				Perf1: &corepackage.CPUSlotDescriptor{Mode: corepackage.CPUSlotModeExclusive, Routine: corepackage.RoutineHDMIScanout},
				Perf0: &corepackage.CPUSlotDescriptor{Mode: corepackage.CPUSlotModeOff},
				Eff0:  &corepackage.CPUSlotDescriptor{Mode: corepackage.CPUSlotModePipeline, Routines: []string{corepackage.RoutineUSBInput, corepackage.RoutineAudioFIFO}, MaxStepUS: 100},
			},
		},
	}
	archive, insp, err := corepackage.BuildFormat6Archive(valid, payload)
	if err != nil {
		t.Fatalf("BuildFormat6Archive valid [cpu]: %v", err)
	}
	if len(archive) == 0 || insp.Descriptor.CPU == nil {
		t.Fatalf("expected valid Format-6 [cpu] descriptor in inspection")
	}
	if err := CheckDE25CoreV2Contract(insp.Descriptor); err != nil {
		t.Fatalf("CheckDE25CoreV2Contract valid [cpu]: %v", err)
	}
	retained, err := corepackage.RetainArchive(t.Context(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("RetainArchive valid [cpu]: %v", err)
	}
	if got := corepackage.ResolveCPUTopology(retained.Inspection().Descriptor); got.Perf0.Mode != corepackage.CPUSlotModeOff {
		t.Fatalf("resolved Perf0.Mode=%q, want off", got.Perf0.Mode)
	}

	invalid := valid
	invalid.CPU = &corepackage.CPUDeclaration{
		ABI: corepackage.AppCoreABI,
		Slots: &corepackage.CPUSlotsDeclaration{
			Perf1: &corepackage.CPUSlotDescriptor{Mode: corepackage.CPUSlotModeExclusive, Routine: corepackage.RoutineHDMIHelper},
			Perf0: &corepackage.CPUSlotDescriptor{Mode: corepackage.CPUSlotModeOff},
		},
	}
	if _, _, err := corepackage.BuildFormat6Archive(invalid, payload); err == nil {
		t.Fatalf("expected BuildFormat6Archive to reject hdmi_helper without hdmi_scanout")
	}

	// Tier B coherent_bytes requires fes.fabric.de25-coherent-arena 1.0.
	cohNoIface := valid
	cohNoIface.Format = 6
	cohNoIface.CPU = &corepackage.CPUDeclaration{
		ABI: corepackage.AppCoreABI,
		Slots: &corepackage.CPUSlotsDeclaration{
			Perf0: &corepackage.CPUSlotDescriptor{Mode: corepackage.CPUSlotModeExclusive, Routine: "custom:coh_main"},
		},
		Binary: &corepackage.CPUBinaryDeclaration{
			File:         "appcore.elf",
			SHA256:       strings.Repeat("d", 64),
			Size:         4096,
			ScratchBytes: 64 << 10,
			SharedBytes:  64 << 10,
		},
		FPGACoupling: &corepackage.CPUFPGACoupling{CoherentBytes: 256 << 10},
	}
	if got := ErrorCode(CheckDE25CoreV2Contract(cohNoIface)); got != "invalid_package" {
		t.Fatalf("CheckDE25CoreV2Contract(coherent without interface)=%q, want invalid_package", got)
	}
	cohWithIface := cohNoIface
	cohWithIface.Interfaces = append(append([]corepackage.Interface(nil), valid.Interfaces...),
		corepackage.Interface{ID: DE25CoherentArenaInterfaceID, Major: 1, Minor: 0, Required: true})
	if err := CheckDE25CoreV2Contract(cohWithIface); err != nil {
		t.Fatalf("CheckDE25CoreV2Contract(coherent with interface): %v", err)
	}
	foundCohCap := false
	for _, iface := range DE25CoreV2Interfaces() {
		if iface.ID == DE25CoherentArenaInterfaceID && iface.Major == 1 && iface.Minor == 0 {
			foundCohCap = true
			break
		}
	}
	if !foundCohCap {
		t.Fatalf("DE25CoreV2Interfaces missing %s 1.0", DE25CoherentArenaInterfaceID)
	}
}
