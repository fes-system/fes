// SPDX-License-Identifier: GPL-3.0-or-later
package runtimeadmission

import (
	"strings"

	c "github.com/fes-system/fes/platform/de25runtime/generated"
	de25gen "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/de25generated"
	g "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/generated"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	DE25LinuxMenuProfile           = "de25-linux-menu-v1"
	DE25LinuxDreamcastProfile      = "de25-linux-dreamcast-v1"
	DE25LinuxComputerProfile       = "de25-linux-computer-v1"
	DE25LinuxStaticComputerProfile = "de25-linux-static-computer-v1"
	DE25MisterShellProfile         = "de25-mister-shell-v1"
	DE25CoreV2Profile              = "de25-core-v2"
	DE25CoreV2ABIID                = g.FesCoreABIID
	DE25CoreV2ABIMajor             = g.FesCoreABIMajor
	DE25CoreV2ABIMinor             = g.FesCoreABIMinor
	DE25MisterShellABIID           = c.FesMisterShellABIID
	DE25MisterShellABIMajor        = c.FesMisterShellABIMajor
	DE25MisterShellMaxMinor        = c.FesMisterShellABIMinor

	FirmwareUploadInterfaceID        = "fes.fabric.firmware-upload"
	DE25ScanoutInterfaceID           = "fes.fabric.de25-scanout"
	DE25HPSWindowInterfaceID         = "fes.fabric.de25-hps-window"
	DE25CoherentArenaInterfaceID     = "fes.fabric.de25-coherent-arena"
	DE25AtaPagedInterfaceID          = "fes.fabric.de25-ata-paged"
	DE25Model3LoaderInterfaceID      = protocol.Model3LoaderInterface
	DE25NDSLoaderInterfaceID         = protocol.NDSLoaderInterface
	DE25StaticBusInterfaceID         = "fes.expansion.zx81-bus"
	DE25SpectrumDiskPlus3InterfaceID = "fes.media.spectrum-disk-plus3"
	DE25SpectrumDiskTrdosInterfaceID = "fes.media.spectrum-disk-trdos"
	PC386NativeCaptureID             = "fes.capture.pc386-native"
	DE25NativeCaptureID              = "fes.capture.de25-native"
	GamepadInterfaceID               = "fes.gamepad"
	GamepadAnalogInterfaceID         = protocol.GamepadAnalogInterfaceID
)

// DE25StandardInterface describes one declared interface on a DE25 standard core.
type DE25StandardInterface struct {
	ID       string
	Major    uint16
	Minor    uint16
	Required bool
}

// DE25MachineInterface mirrors libmister-runtime's De25MachineInterface entry
// for one registered DE25 standard machine interface.
type DE25MachineInterface struct {
	Contract DE25StandardInterface
	ABIMinor uint16
	Extends  []string
	Window   bool
}

// DE25StandardCore mirrors libmister-runtime's De25StandardCore table for all 13
// registered DE25 standard machines.
type DE25StandardCore struct {
	ID            string
	Interfaces    []DE25StandardInterface
	FirmwareBytes [2]int64
	StaticBus     string
	ABIMinor      uint16
	Gamepad       bool
	HPSWindow     bool
	KeyEvents     bool
}

var de25StandardShell = []DE25StandardInterface{
	{ID: c.FesComputerInterfaceVideoFixed720p60ID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceKeyboardHidID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceGamepadPortsID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0, Required: true},
	{ID: displayPlane, Major: 1, Minor: 0, Required: true},
	{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
}

// de25MachineInterfaces mirrors kDe25MachineInterfaces in
// sources/libmister-runtime/src/native/de25_core_contract.hpp.
var de25MachineInterfaces = []DE25MachineInterface{
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaZx81TapeID, Major: 1, Minor: 0, Required: true}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaZx81TapeWriteID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMediaZx81TapeID}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaSpectrumTapeID, Major: c.FesComputerInterfaceMediaSpectrumTapeMajor, Minor: c.FesComputerInterfaceMediaSpectrumTapeMinor, Required: true}},
	{Contract: DE25StandardInterface{ID: "fes.media.spectrum-snapshot", Major: 1, Minor: 0, Required: false}, Extends: []string{c.FesComputerInterfaceMediaSpectrumTapeID}},
	{Contract: DE25StandardInterface{ID: "fes.media.spectrum-snapshot-128", Major: 1, Minor: 0, Required: false}, Extends: []string{"fes.media.spectrum-snapshot"}},
	{Contract: DE25StandardInterface{ID: "fes.media.spectrum-snapshot-plus3", Major: 1, Minor: 0, Required: false}, Extends: []string{"fes.media.spectrum-snapshot-128"}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaSpectrumDiskID, Major: c.FesComputerInterfaceMediaSpectrumDiskMajor, Minor: c.FesComputerInterfaceMediaSpectrumDiskMinor, Required: true}},
	{Contract: DE25StandardInterface{ID: DE25SpectrumDiskPlus3InterfaceID, Major: 1, Minor: 0, Required: false}, Extends: []string{c.FesComputerInterfaceMediaSpectrumDiskID}},
	{Contract: DE25StandardInterface{ID: DE25SpectrumDiskTrdosInterfaceID, Major: 1, Minor: 0, Required: false}, Extends: []string{c.FesComputerInterfaceMediaSpectrumDiskID}},
	{Contract: DE25StandardInterface{ID: FirmwareUploadInterfaceID, Major: 1, Minor: 0, Required: true}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMouseRelativeID, Major: 1, Minor: 0, Required: true}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaAtariStFloppyID, Major: 1, Minor: 0, Required: true}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaAtariStFloppyWriteID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMediaAtariStFloppyID}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaAtariStFloppyGeometryID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMediaAtariStFloppyID}},
	{Contract: DE25StandardInterface{ID: corepackage.AtariStTracksInterfaceID, Major: 1, Minor: 0, Required: false}, Extends: []string{c.FesComputerInterfaceMediaAtariStFloppyGeometryID}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaC64DiskID, Major: 1, Minor: 0, Required: true}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaC64DiskWriteID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{c.FesComputerInterfaceMediaC64DiskID}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaC64TapeID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{c.FesComputerInterfaceMediaC64DiskID}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaPcxtFloppyID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaPcxtFloppyWriteID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{c.FesComputerInterfaceMediaPcxtFloppyID}},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfacePersistenceWordsID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfacePcxtMachineID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMachineModelID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true}, Extends: []string{DE25HPSWindowInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMemoryHpsDdrID}, Window: true},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaAtaDiskID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{DE25AtaPagedInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: DE25AtaPagedInterfaceID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMediaAtaDiskID, DE25HPSWindowInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: protocol.De25AtaPagedLargeInterfaceID, Major: 1, Minor: 0, Required: false}, Extends: []string{DE25AtaPagedInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceRtcWallClockID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfacePc386MachineID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{DE25HPSWindowInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: protocol.PcFloppyAdfInterfaceID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{c.FesComputerInterfaceMediaPcFloppyID}, Window: true},
	{Contract: DE25StandardInterface{ID: protocol.PcFloppyTracksInterfaceID, Major: 1, Minor: 0, Required: false}, ABIMinor: 1, Extends: []string{protocol.PcFloppyAdfInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: c.FesComputerInterfaceMediaAtapiCdID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{DE25HPSWindowInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: protocol.SaveMemoryInterfaceID, Major: 1, Minor: 0, Required: true}, ABIMinor: 1, Extends: []string{c.FesComputerInterfaceMediaAtapiCdID}, Window: true},
	{Contract: DE25StandardInterface{ID: DE25Model3LoaderInterfaceID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMemoryHpsDdrID, DE25HPSWindowInterfaceID}, Window: true},
	{Contract: DE25StandardInterface{ID: DE25NDSLoaderInterfaceID, Major: 1, Minor: 0, Required: true}, Extends: []string{c.FesComputerInterfaceMemoryHpsDdrID, DE25HPSWindowInterfaceID}, Window: true},
}

// DE25MachineInterfaces returns the registered DE25 standard machine contracts.
func DE25MachineInterfaces() []DE25StandardInterface {
	out := make([]DE25StandardInterface, len(de25MachineInterfaces))
	for i, m := range de25MachineInterfaces {
		out[i] = m.Contract
	}
	return out
}

func findDE25MachineInterface(id string) (DE25MachineInterface, bool) {
	for _, m := range de25MachineInterfaces {
		if m.Contract.ID == id {
			return m, true
		}
	}
	return DE25MachineInterface{}, false
}

var de25StandardCores = []DE25StandardCore{
	{
		ID: "fes.zx81",
		Interfaces: []DE25StandardInterface{
			{ID: c.FesComputerInterfaceMediaZx81TapeID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaZx81TapeWriteID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfacePersistenceWordsID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMachineModelID, Major: 1, Minor: 0, Required: true},
		},
		StaticBus: "fes.expansion.zx81-bus",
		ABIMinor:  1,
		Gamepad:   true,
	},
	{
		ID: "fes.spectrum",
		Interfaces: []DE25StandardInterface{
			{ID: c.FesComputerInterfaceMediaSpectrumTapeID, Major: c.FesComputerInterfaceMediaSpectrumTapeMajor, Minor: c.FesComputerInterfaceMediaSpectrumTapeMinor, Required: true},
			{ID: "fes.media.spectrum-snapshot", Major: 1, Minor: 0, Required: false},
			{ID: "fes.media.spectrum-snapshot-128", Major: 1, Minor: 0, Required: false},
			{ID: "fes.media.spectrum-snapshot-plus3", Major: 1, Minor: 0, Required: false},
			{ID: c.FesComputerInterfaceMediaSpectrumDiskID, Major: c.FesComputerInterfaceMediaSpectrumDiskMajor, Minor: c.FesComputerInterfaceMediaSpectrumDiskMinor, Required: true},
			{ID: "fes.media.spectrum-disk-plus3", Major: 1, Minor: 0, Required: false},
			{ID: "fes.media.spectrum-disk-trdos", Major: 1, Minor: 0, Required: false},
			{ID: c.FesComputerInterfacePersistenceWordsID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMachineModelID, Major: 1, Minor: 0, Required: true},
			{ID: FirmwareUploadInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		FirmwareBytes: [2]int64{163840, 0},
		ABIMinor:      1,
		Gamepad:       true,
	},
	{
		ID: "fes.atari-st",
		Interfaces: []DE25StandardInterface{
			{ID: c.FesComputerInterfaceMouseRelativeID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaAtariStFloppyID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaAtariStFloppyWriteID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaAtariStFloppyGeometryID, Major: 1, Minor: 0, Required: true},
			{ID: corepackage.AtariStTracksInterfaceID, Major: 1, Minor: 0, Required: false},
			{ID: FirmwareUploadInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		FirmwareBytes: [2]int64{196608, 0},
		Gamepad:       true,
	},
	{
		ID: "fes.c64",
		Interfaces: []DE25StandardInterface{
			{ID: c.FesComputerInterfaceMediaC64DiskID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaC64DiskWriteID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaC64TapeID, Major: 1, Minor: 0, Required: true},
			{ID: FirmwareUploadInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		FirmwareBytes: [2]int64{36864, 0},
		ABIMinor:      1,
		Gamepad:       true,
	},
	{
		ID: "fes.pcxt-dos",
		Interfaces: []DE25StandardInterface{
			{ID: c.FesComputerInterfaceMediaPcxtFloppyID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaPcxtFloppyWriteID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfacePersistenceWordsID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfacePcxtMachineID, Major: 1, Minor: 0, Required: true},
			{ID: FirmwareUploadInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		FirmwareBytes: [2]int64{73728, 0},
		ABIMinor:      1,
		Gamepad:       true,
	},
	{
		ID:      "fes.ramtest",
		Gamepad: true,
	},
	{
		ID: "fes.pc386",
		Interfaces: []DE25StandardInterface{
			{ID: c.FesComputerInterfaceMouseRelativeID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceMediaAtaDiskID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfacePersistenceWordsID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceRtcWallClockID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfacePc386MachineID, Major: 1, Minor: 0, Required: true},
			{ID: c.FesComputerInterfaceKeyboardEventsID, Major: 1, Minor: 0, Required: true},
			{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			{ID: DE25AtaPagedInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		ABIMinor:  1,
		Gamepad:   false,
		HPSWindow: true,
		KeyEvents: true,
	},
}

// DE25StandardCores returns a copy of all 13 registered DE25 standard core descriptors.
func DE25StandardCores() []DE25StandardCore {
	out := make([]DE25StandardCore, len(de25StandardCores))
	for i, core := range de25StandardCores {
		core.Interfaces = append([]DE25StandardInterface(nil), core.Interfaces...)
		out[i] = core
	}
	return out
}

// FindDE25StandardCore looks up a registered DE25 standard machine by core ID.
func FindDE25StandardCore(id string) (DE25StandardCore, bool) {
	for _, core := range de25StandardCores {
		if core.ID == id {
			core.Interfaces = append([]DE25StandardInterface(nil), core.Interfaces...)
			return core, true
		}
	}
	return DE25StandardCore{}, false
}

// DE25BuildWords validates a 32-character hexadecimal 128-bit nonzero build ID.
func DE25BuildWords(text string) ([4]uint32, bool) {
	var words [4]uint32
	if len(text) != 32 {
		return words, false
	}
	nonzero := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		var digit uint32
		switch {
		case ch >= '0' && ch <= '9':
			digit = uint32(ch - '0')
		case ch >= 'a' && ch <= 'f':
			digit = uint32(ch - 'a' + 10)
		case ch >= 'A' && ch <= 'F':
			digit = uint32(ch - 'A' + 10)
		default:
			return [4]uint32{}, false
		}
		words[3-i/8] = (words[3-i/8] << 4) | digit
		nonzero = nonzero || digit != 0
	}
	if !nonzero {
		return [4]uint32{}, false
	}
	return words, true
}

// DeclaresFirmwareUpload reports whether the descriptor declares fes.fabric.firmware-upload 1.0.
func DeclaresFirmwareUpload(d corepackage.Descriptor) bool {
	for _, i := range d.Interfaces {
		if i.ID == FirmwareUploadInterfaceID {
			return true
		}
	}
	return false
}

// DeclaresDE25AtaPaged reports whether the descriptor requires fes.fabric.de25-ata-paged 1.0.
func DeclaresDE25AtaPaged(d corepackage.Descriptor) bool {
	for _, i := range d.Interfaces {
		if i.ID == DE25AtaPagedInterfaceID && i.Required && i.Major == 1 && i.Minor == 0 {
			return true
		}
	}
	return false
}

// DeclaresDE25HPSWindow reports whether the descriptor requires fes.fabric.de25-hps-window 1.0.
func DeclaresDE25HPSWindow(d corepackage.Descriptor) bool {
	return declaresRequiredV10(d, DE25HPSWindowInterfaceID)
}

// DeclaresDE25Model3Loader reports whether the descriptor requires fes.fabric.de25-model3-loader 1.0.
func DeclaresDE25Model3Loader(d corepackage.Descriptor) bool {
	return declaresRequiredV10(d, DE25Model3LoaderInterfaceID)
}

// DeclaresDE25NDSLoader reports whether the descriptor requires fes.fabric.de25-nds-loader 1.0.
func DeclaresDE25NDSLoader(d corepackage.Descriptor) bool {
	return declaresRequiredV10(d, DE25NDSLoaderInterfaceID)
}

func declaresRequiredV10(d corepackage.Descriptor, id string) bool {
	for _, i := range d.Interfaces {
		if i.ID == id && i.Required && i.Major == 1 && i.Minor == 0 {
			return true
		}
	}
	return false
}

func declaresAny(d corepackage.Descriptor, id string) bool {
	for _, i := range d.Interfaces {
		if i.ID == id {
			return true
		}
	}
	return false
}

func capabilityBitForInterface(ifaceID string) uint32 {
	switch ifaceID {
	case c.FesComputerInterfaceVideoFixed720p60ID:
		return c.FesComputerCapabilityVideoFixed720p60
	case c.FesComputerInterfaceKeyboardHidID:
		return c.FesComputerCapabilityKeyboardHid
	case c.FesComputerInterfaceGamepadPortsID:
		return c.FesComputerCapabilityGamepadPorts
	case c.FesComputerInterfaceAudioPcmS16Stereo48kID:
		return c.FesComputerCapabilityAudioPcmS16Stereo48k
	case c.FesComputerInterfaceVideoSessionDisplayID:
		return c.FesComputerCapabilityVideoSessionDisplay
	case c.FesComputerInterfaceMediaSpectrumTapeID:
		return c.FesComputerCapabilityMediaSpectrumTape
	case c.FesComputerInterfaceMediaC64DiskWriteID:
		return c.FesComputerCapabilityMediaC64DiskWrite
	case c.FesComputerInterfaceMediaC64TapeID:
		return c.FesComputerCapabilityMediaC64Tape
	case c.FesComputerInterfaceMediaC64DiskID:
		return c.FesComputerCapabilityMediaC64Disk
	case c.FesComputerInterfaceMediaAtariStFloppyID:
		return c.FesComputerCapabilityMediaAtariStFloppy
	case c.FesComputerInterfaceMouseRelativeID:
		return c.FesComputerCapabilityMouseRelative
	case c.FesComputerInterfaceMediaAtariStFloppyWriteID:
		return c.FesComputerCapabilityMediaAtariStFloppyWrite
	case c.FesComputerInterfaceMediaAtariStFloppyGeometryID:
		return c.FesComputerCapabilityMediaAtariStFloppyGeometry
	case c.FesComputerInterfaceMediaZx81TapeID:
		return c.FesComputerCapabilityMediaZx81Tape
	case c.FesComputerInterfaceMemoryHpsDdrID:
		return c.FesComputerCapabilityMemoryHpsDdr
	case c.FesComputerInterfaceMediaZx81TapeWriteID:
		return c.FesComputerCapabilityMediaZx81TapeWrite
	case c.FesComputerInterfaceMediaSpectrumDiskID:
		return c.FesComputerCapabilityMediaSpectrumDisk
	case c.FesComputerInterfaceMediaAtaDiskID:
		return c.FesComputerCapabilityMediaAtaDisk
	case c.FesComputerInterfacePersistenceWordsID:
		return c.FesComputerCapabilityPersistenceWords
	case c.FesComputerInterfaceRtcWallClockID:
		return c.FesComputerCapabilityRtcWallClock
	case c.FesComputerInterfacePc386MachineID:
		return c.FesComputerCapabilityPc386Machine
	case c.FesComputerInterfaceMediaPcxtFloppyID:
		return c.FesComputerCapabilityMediaPcxtFloppy
	case c.FesComputerInterfaceMediaPcxtFloppyWriteID:
		return c.FesComputerCapabilityMediaPcxtFloppyWrite
	case c.FesComputerInterfaceMediaPcFloppyID:
		return c.FesComputerCapabilityMediaPcFloppy
	case c.FesComputerInterfaceMediaAtapiCdID:
		return c.FesComputerCapabilityMediaAtapiCd
	case c.FesComputerInterfacePcxtMachineID:
		return c.FesComputerCapabilityPcxtMachine
	case c.FesComputerInterfaceMachineModelID:
		return c.FesComputerCapabilityMachineModel
	case c.FesComputerInterfaceKeyboardEventsID:
		return c.FesComputerCapabilityKeyboardEvents
	default:
		return 0
	}
}

// DE25StandardCoreCapabilities derives the expected fes.computer ABI minor and
// capability bitmap for a registered DE25 standard core.
func DE25StandardCoreCapabilities(id string) (uint16, uint32, bool) {
	core, ok := FindDE25StandardCore(id)
	if !ok {
		return 0, 0, false
	}
	var caps uint32
	for _, s := range de25StandardShell {
		if (!core.Gamepad && s.ID == c.FesComputerInterfaceGamepadPortsID) ||
			(core.KeyEvents && s.ID == c.FesComputerInterfaceKeyboardHidID) {
			continue
		}
		caps |= capabilityBitForInterface(s.ID)
	}
	for _, s := range core.Interfaces {
		caps |= capabilityBitForInterface(s.ID)
	}
	return core.ABIMinor, caps, true
}

// DE25StandardCoreDescriptorCapabilities derives the expected fes.computer ABI
// minor and capability bitmap directly from an admitted DE25 standard core
// descriptor's declared interfaces.
func DE25StandardCoreDescriptorCapabilities(d corepackage.Descriptor) (uint16, uint32, bool) {
	if checkDE25StandardComputerContract(d, true) != nil {
		return 0, 0, false
	}
	var caps uint32
	for _, iface := range d.Interfaces {
		caps |= capabilityBitForInterface(iface.ID)
	}
	return uint16(d.ABI.Minor), caps, true
}

// CheckDE25MenuContract verifies a DE25 Linux allocated scanout MENU package.
func CheckDE25MenuContract(d corepackage.Descriptor) error {
	return checkDE25AllocatedApplication(d, false)
}

func checkDE25AllocatedApplication(d corepackage.Descriptor, dreamcast bool) error {
	if err := corepackage.ValidateDescriptor(d); err != nil {
		return reject("invalid_package", err.Error())
	}
	wantProfile := DE25LinuxMenuProfile
	wantCore := "fes.menu"
	wantSystem := ""
	if dreamcast {
		wantProfile = DE25LinuxDreamcastProfile
		wantCore = "fes.dreamcast"
		wantSystem = "dc"
	}
	if d.Target.Platform != de25gen.De25NanoProgrammingPlatform ||
		d.Target.Device != de25gen.De25NanoProgrammingDevice ||
		d.Target.ProgrammingProfile != wantProfile {
		return reject("unsupported_target", "DE25 allocated application target/profile differs")
	}
	if dreamcast && DeclaresDE25HPSWindow(d) {
		if !protocol.DeclaresDreamcast(d) {
			return incompatible("DE25 Dreamcast CPU HDMI interfaces differ")
		}
		if _, ok := DE25BuildWords(d.Build.ID); !ok {
			return reject("core_mismatch", "DE25 requires a valid nonzero 128-bit build identity")
		}
		return nil
	}
	if d.Format != 2 || d.Core.ID != wantCore || d.Core.System != wantSystem ||
		d.ABI.ID != g.FesApplicationABIID || d.ABI.Major != 1 || d.ABI.Minor != 0 ||
		len(d.Interfaces) != 3 {
		return reject("unsupported_abi", "DE25 package requires the allocated scanout application contract")
	}
	if _, ok := DE25BuildWords(d.Build.ID); !ok {
		return reject("core_mismatch", "DE25 requires a valid nonzero 128-bit build identity")
	}
	var seen uint32
	for _, iface := range d.Interfaces {
		var bit uint32
		switch iface.ID {
		case g.FesApplicationInterfaceVideoFixed720p60ID:
			bit = 1
		case g.FesApplicationInterfaceVideoMenuDisplayID:
			if !dreamcast {
				bit = 2
			}
		case DE25ScanoutInterfaceID:
			bit = 4
		case g.FesApplicationInterfaceGamepadPortsID:
			if dreamcast {
				bit = 8
			}
		}
		wantMinor := int64(0)
		if bit == 4 {
			wantMinor = 3
		}
		if bit == 0 || seen&bit != 0 || !iface.Required || iface.Major != 1 || iface.Minor != wantMinor {
			return incompatible("DE25 allocated display interfaces do not match the selected profile")
		}
		seen |= bit
	}
	return nil
}

// CheckDE25DeclaredInterfaces mirrors CheckDe25DeclaredInterfaces from
// libmister-runtime/src/native/de25_core_contract.hpp.
func CheckDE25DeclaredInterfaces(d corepackage.Descriptor) (uint16, error) {
	staticProfile := d.Target.ProgrammingProfile == DE25LinuxStaticComputerProfile
	differ := func() error {
		return incompatible("DE25 standard computer interfaces differ")
	}
	seen := make(map[string]bool, len(d.Interfaces))
	for _, iface := range d.Interfaces {
		if seen[iface.ID] {
			return 0, differ()
		}
		seen[iface.ID] = true
	}
	keyEvents := declaresAny(d, c.FesComputerInterfaceKeyboardEventsID)
	abiMinor := uint16(0)
	if keyEvents {
		abiMinor = 1
	}
	staticBus := false
	for _, iface := range d.Interfaces {
		matches := func(contract DE25StandardInterface) bool {
			return iface.Required == contract.Required &&
				iface.Major == int64(contract.Major) &&
				iface.Minor == int64(contract.Minor)
		}
		switch iface.ID {
		case c.FesComputerInterfaceKeyboardEventsID:
			if !matches(DE25StandardInterface{ID: c.FesComputerInterfaceKeyboardEventsID, Major: 1, Minor: 0, Required: true}) {
				return 0, differ()
			}
			continue
		case DE25StaticBusInterfaceID:
			if !staticProfile || !matches(DE25StandardInterface{ID: DE25StaticBusInterfaceID, Major: 2, Minor: 0, Required: false}) {
				return 0, differ()
			}
			staticBus = true
			continue
		case PC386NativeCaptureID:
			if staticProfile || !matches(DE25StandardInterface{ID: PC386NativeCaptureID, Major: 1, Minor: 0, Required: false}) ||
				!declaresAny(d, c.FesComputerInterfacePc386MachineID) {
				return 0, differ()
			}
			continue
		case DE25NativeCaptureID:
			if staticProfile || !matches(DE25StandardInterface{ID: DE25NativeCaptureID, Major: 1, Minor: 0, Required: false}) ||
				!DeclaresDE25HPSWindow(d) {
				return 0, differ()
			}
			continue
		}
		var shell *DE25StandardInterface
		for idx := range de25StandardShell {
			if iface.ID == de25StandardShell[idx].ID {
				shell = &de25StandardShell[idx]
				break
			}
		}
		if shell != nil {
			if !matches(*shell) || (keyEvents && iface.ID == c.FesComputerInterfaceKeyboardHidID) {
				return 0, differ()
			}
			continue
		}
		machine, ok := findDE25MachineInterface(iface.ID)
		if !ok {
			if iface.Required {
				return 0, differ()
			}
			continue
		}
		if !matches(machine.Contract) {
			return 0, differ()
		}
		for _, needed := range machine.Extends {
			if needed != "" && !declaresAny(d, needed) {
				return 0, differ()
			}
		}
		if machine.ABIMinor > abiMinor {
			abiMinor = machine.ABIMinor
		}
	}
	type mediaUnit struct {
		id   string
		unit uint32
	}
	units := []mediaUnit{
		{c.FesComputerInterfaceMediaSpectrumTapeID, c.FesComputerSpectrumTapeUnit},
		{c.FesComputerInterfaceMediaSpectrumDiskID, c.FesComputerSpectrumDiskUnit},
		{c.FesComputerInterfaceMediaZx81TapeID, c.FesComputerZx81TapeUnit},
		{c.FesComputerInterfaceMediaC64DiskID, c.FesComputerC64DiskUnit},
		{c.FesComputerInterfaceMediaC64TapeID, c.FesComputerC64TapeUnit},
		{c.FesComputerInterfaceMediaPcxtFloppyID, c.FesComputerPcxtFloppyUnit},
		{c.FesComputerInterfaceMediaAtariStFloppyID, c.FesComputerAtariStFloppyUnit},
	}
	for i := range units {
		for j := 0; j < i; j++ {
			if units[i].unit == units[j].unit && declaresAny(d, units[i].id) && declaresAny(d, units[j].id) {
				return 0, differ()
			}
		}
	}
	layouts := 0
	for _, id := range []string{c.FesComputerInterfacePcxtMachineID, c.FesComputerInterfacePc386MachineID,
		c.FesComputerInterfaceMachineModelID} {
		if declaresAny(d, id) {
			layouts++
		}
	}
	if layouts > 1 || declaresAny(d, c.FesComputerInterfacePersistenceWordsID) != (layouts == 1) {
		return 0, differ()
	}
	if staticProfile && !staticBus {
		return 0, differ()
	}
	return abiMinor, nil
}

// CheckDE25StandardComputerContract mirrors CheckDe25StandardComputerContract
// from libmister-runtime/src/native/de25_core_contract.hpp.
func CheckDE25StandardComputerContract(d corepackage.Descriptor) error {
	return checkDE25StandardComputerContract(d, false)
}

func checkDE25StandardComputerContract(d corepackage.Descriptor, allowStatic bool) error {
	if err := corepackage.ValidateDescriptor(d); err != nil {
		return reject("invalid_package", err.Error())
	}
	staticProfile := d.Target.ProgrammingProfile == DE25LinuxStaticComputerProfile
	if d.Target.Platform != de25gen.De25NanoProgrammingPlatform ||
		d.Target.Device != de25gen.De25NanoProgrammingDevice ||
		(d.Target.ProgrammingProfile != DE25LinuxComputerProfile && !(staticProfile && allowStatic)) {
		return reject("unsupported_target", "DE25 standard computer target/profile differs")
	}
	neededMinor, err := CheckDE25DeclaredInterfaces(d)
	if err != nil {
		return err
	}
	keyEvents := declaresAny(d, c.FesComputerInterfaceKeyboardEventsID)
	for _, candidate := range de25StandardShell {
		if candidate.ID == c.FesComputerInterfaceGamepadPortsID {
			continue
		}
		if keyEvents && candidate.ID == c.FesComputerInterfaceKeyboardHidID {
			continue
		}
		if !declaresAny(d, candidate.ID) {
			return incompatible("DE25 standard computer interfaces differ")
		}
	}
	plus3 := declaresAny(d, DE25SpectrumDiskPlus3InterfaceID)
	trdos := declaresAny(d, DE25SpectrumDiskTrdosInterfaceID)
	if plus3 && trdos && !declaresAny(d, c.FesComputerInterfaceMachineModelID) {
		return incompatible("DE25 standard computer interfaces differ")
	}
	if declaresAny(d, c.FesComputerInterfaceMediaSpectrumDiskID) && !plus3 && !trdos {
		return incompatible("DE25 standard computer interfaces differ")
	}
	if staticProfile && !declaresAny(d, c.FesComputerInterfaceMediaZx81TapeID) {
		return incompatible("DE25 standard computer interfaces differ")
	}
	firmware := DeclaresFirmwareUpload(d)
	formatOK := d.Format == 2 || d.Format == 6
	if staticProfile {
		formatOK = d.Format == 5
	} else if firmware {
		formatOK = d.Format == 3
	}
	if !formatOK || d.Core.ID == "" || d.Core.System != "" ||
		d.ABI.ID != c.FesComputerABIID || d.ABI.Major != 1 ||
		d.ABI.Minor < int64(neededMinor) || d.ABI.Minor > int64(c.FesComputerABIMinor) {
		return reject("unsupported_abi", "DE25 standard profile requires a supported computer contract")
	}
	if firmware && (d.ROM == nil || d.ROM.Role != "firmware" || d.ROM.SourceSize <= 0 || d.ROM.SourceSize > int64(c.FesFirmwareUploadMaxBytes)) {
		return reject("unsupported_abi", "DE25 machine firmware differs from its upload endpoint")
	}
	if _, ok := DE25BuildWords(d.Build.ID); !ok {
		return reject("core_mismatch", "DE25 requires a valid nonzero 128-bit build identity")
	}
	return nil
}

var de25MisterShellRequired = []DE25StandardInterface{
	{ID: c.FesComputerInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
	{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
	{ID: displayPlane, Major: 1, Minor: 0, Required: true},
	{ID: GamepadInterfaceID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceVideoFixed720p60ID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0, Required: true},
}

var de25MisterShellWindow = []DE25StandardInterface{
	{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
	{ID: c.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
}

var de25MisterShellMedia = []DE25StandardInterface{
	{ID: g.FesSimpleComputerInterfaceMediaBlobID, Major: 1, Minor: 0, Required: true},
	{ID: g.FesSimpleComputerInterfaceMediaBlobStreamID, Major: 1, Minor: 0, Required: true},
}

// DE25MisterShellInterfaces returns the supported fes.mister-shell 1.3
// interface set advertised by DE25 /v1/capabilities.
func DE25MisterShellInterfaces() []DE25StandardInterface {
	out := make([]DE25StandardInterface, 0, len(de25MisterShellRequired)+len(de25MisterShellWindow)+len(de25MisterShellMedia)+3)
	out = append(out, de25MisterShellRequired...)
	out = append(out, de25MisterShellWindow...)
	out = append(out, de25MisterShellMedia...)
	out = append(out, DE25StandardInterface{ID: DE25NativeCaptureID, Major: 1, Minor: 0})
	out = append(out, DE25StandardInterface{ID: GamepadAnalogInterfaceID, Major: 1, Minor: 0, Required: true})
	out = append(out, DE25StandardInterface{ID: protocol.ArcadeRotationInterfaceID, Major: 1, Minor: 0, Required: true})
	return out
}

// CheckDE25MisterShellContract mirrors CheckDe25MisterShellContract from
// libmister-runtime/src/native/de25_core_contract.hpp.
func CheckDE25MisterShellContract(d corepackage.Descriptor) error {
	if err := corepackage.ValidateDescriptor(d); err != nil {
		return reject("invalid_package", err.Error())
	}
	if d.Target.Platform != de25gen.De25NanoProgrammingPlatform ||
		d.Target.Device != de25gen.De25NanoProgrammingDevice ||
		d.Target.ProgrammingProfile != DE25MisterShellProfile {
		return reject("unsupported_target", "DE25 MiSTer shell target/profile differs")
	}
	if (d.Format != 2 && d.Format != 6) || !strings.HasPrefix(d.Core.ID, "mister.") || len(d.Core.ID) <= len("mister.") ||
		d.Core.System != "" ||
		d.ABI.ID != DE25MisterShellABIID || d.ABI.Major != int64(DE25MisterShellABIMajor) ||
		d.ABI.Minor < 0 || d.ABI.Minor > int64(DE25MisterShellMaxMinor) {
		return reject("unsupported_abi", "DE25 MiSTer shell profile requires the fes.mister-shell contract")
	}
	declares := func(id string, major, minor uint16, required bool) bool {
		for _, iface := range d.Interfaces {
			if iface.ID == id && iface.Required == required &&
				iface.Major == int64(major) && iface.Minor == int64(minor) {
				return true
			}
		}
		return false
	}
	files := 0
	if declares(g.FesSimpleComputerInterfaceMediaBlobID, 1, 0, true) {
		files = len(de25MisterShellMedia)
	}
	window := 0
	if d.ABI.Minor >= 3 {
		window = len(de25MisterShellWindow)
	}
	capture := 0
	if d.ABI.Minor >= 3 && declares(DE25NativeCaptureID, 1, 0, false) {
		capture = 1
	}
	// A core that takes a pad with its sticks declares it, required.
	sticks := 0
	if declares(GamepadAnalogInterfaceID, 1, 0, true) {
		sticks = 1
	}
	turn := 0
	if protocol.DeclaresArcadeRotation(d) {
		turn = 1
	}
	if len(d.Interfaces) != len(de25MisterShellRequired)+files+window+capture+sticks+turn {
		return incompatible("DE25 MiSTer shell interfaces differ")
	}
	for _, want := range de25MisterShellRequired {
		if !declares(want.ID, want.Major, want.Minor, want.Required) {
			return incompatible("DE25 MiSTer shell interfaces differ")
		}
	}
	if d.ABI.Minor >= 3 {
		for _, want := range de25MisterShellWindow {
			if !declares(want.ID, want.Major, want.Minor, want.Required) {
				return incompatible("DE25 MiSTer shell interfaces differ")
			}
		}
	}
	for i := 0; i < files; i++ {
		want := de25MisterShellMedia[i]
		if !declares(want.ID, want.Major, want.Minor, want.Required) {
			return incompatible("DE25 MiSTer shell interfaces differ")
		}
	}
	if _, ok := DE25BuildWords(d.Build.ID); !ok {
		return reject("core_mismatch", "DE25 requires a valid nonzero 128-bit build identity")
	}
	return nil
}

// DE25CoreV2Interfaces returns the fes.core 2.0 interface set advertised by DE25 /v1/capabilities.
func DE25CoreV2Interfaces() []DE25StandardInterface {
	return []DE25StandardInterface{
		{ID: g.FesCoreInterfaceAudioHostPcmID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0},
		{ID: DE25NativeCaptureID, Major: 1, Minor: 0},
		{ID: DE25CoherentArenaInterfaceID, Major: 1, Minor: 0},
		{ID: DE25HPSWindowInterfaceID, Major: 1, Minor: 0},
		{ID: DE25ScanoutInterfaceID, Major: 1, Minor: 3},
		{ID: displayPlane, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceInputGamepadID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceInputKeyboardID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceInputKeypadID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceInputPointerID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceMemoryHpsDdrID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfacePersistStateID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceRtcWallClockID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceStorageBlockID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceStorageRemovableID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceStorageRomLoadID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceVideoBlitterID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0},
		{ID: g.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0},
	}
}

func checkCoreV2Slots(d corepackage.Descriptor, hasRomLoad, hasRemovable, hasBlock bool) error {
	var mediaUnits, fwRomLoadUnits uint64
	if d.Media != nil {
		for _, slot := range d.Media.Slots {
			switch slot.Transport {
			case "rom-load":
				if !hasRomLoad {
					return incompatible("media slot rom-load requires fes.storage.rom-load")
				}
			case "removable":
				if !hasRemovable {
					return incompatible("media slot removable requires fes.storage.removable")
				}
			case "block":
				if !hasBlock {
					return incompatible("media slot block requires fes.storage.block")
				}
			}
			if slot.TargetIndex >= 0 && slot.TargetIndex < 64 {
				bit := uint64(1) << uint(slot.TargetIndex)
				if mediaUnits&bit != 0 {
					return reject("invalid_package", "duplicate fes.core media slot target_index")
				}
				mediaUnits |= bit
			}
		}
	}
	if d.Firmware != nil {
		for _, slot := range d.Firmware.Slots {
			if slot.Delivery != "rom-load" {
				continue
			}
			if !hasRomLoad {
				return incompatible("firmware slot rom-load requires fes.storage.rom-load")
			}
			for _, f := range slot.Files {
				if f.TargetIndex >= 0 && f.TargetIndex < 64 {
					bit := uint64(1) << uint(f.TargetIndex)
					if mediaUnits&bit != 0 || fwRomLoadUnits&bit != 0 {
						return reject("invalid_package", "firmware rom-load target_index collides with media slot")
					}
					fwRomLoadUnits |= bit
				}
			}
		}
	}
	return nil
}

// CheckDE25CoreV2Contract mirrors CheckDe25CoreV2Contract from
// libmister-runtime/src/native/de25_core_contract.hpp.
func CheckDE25CoreV2Contract(d corepackage.Descriptor) error {
	if err := corepackage.ValidateDescriptor(d); err != nil {
		return reject("invalid_package", err.Error())
	}
	if d.Target.Platform != de25gen.De25NanoProgrammingPlatform ||
		d.Target.Device != de25gen.De25NanoProgrammingDevice ||
		d.Target.ProgrammingProfile != DE25CoreV2Profile {
		return reject("unsupported_target", "DE25 fes.core 2.0 target/profile differs")
	}
	if (d.Format != 2 && d.Format != 6) || d.Core.ID == "" || d.Core.System != "" ||
		d.ABI.ID != DE25CoreV2ABIID || d.ABI.Major != int64(DE25CoreV2ABIMajor) ||
		d.ABI.Minor > int64(DE25CoreV2ABIMinor) {
		return reject("unsupported_abi", "DE25 fes.core 2.0 requires format 2 or 6 and fes.core 2.0 ABI")
	}
	seen := make(map[string]bool, len(d.Interfaces))
	var scanout, overlay, blitter, hpsDDR, audio, hostPCM bool
	var romLoad, removable, block, plane, de25Scanout, hpsWindow, rawCapture bool
	for _, iface := range d.Interfaces {
		if seen[iface.ID] {
			return incompatible("duplicate fes.core 2.0 interface")
		}
		seen[iface.ID] = true
		exact10 := iface.Major == 1 && iface.Minor == 0
		switch iface.ID {
		case g.FesCoreInterfaceVideoScanoutID:
			if !iface.Required || !exact10 {
				return incompatible("fes.video.scanout must be required 1.0")
			}
			scanout = true
		case g.FesCoreInterfaceVideoOverlayID:
			if !iface.Required || !exact10 {
				return incompatible("fes.video.overlay must be required 1.0")
			}
			overlay = true
		case g.FesCoreInterfaceVideoBlitterID:
			if !iface.Required || !exact10 {
				return incompatible("fes.video.blitter must be required 1.0")
			}
			blitter = true
		case g.FesCoreInterfaceMemoryHpsDdrID:
			if !iface.Required || !exact10 {
				return incompatible("fes.memory.hps-ddr must be required 1.0")
			}
			hpsDDR = true
		case g.FesCoreInterfaceAudioPcmS16Stereo48kID:
			if !iface.Required || !exact10 {
				return incompatible("fes.audio.pcm-s16-stereo-48k must be required 1.0")
			}
			audio = true
		case g.FesCoreInterfaceAudioHostPcmID:
			if !iface.Required || !exact10 {
				return incompatible("fes.audio.host-pcm must be required 1.0")
			}
			hostPCM = true
		case g.FesCoreInterfaceInputGamepadID, g.FesCoreInterfaceInputKeypadID,
			g.FesCoreInterfaceInputKeyboardID, g.FesCoreInterfaceInputPointerID,
			g.FesCoreInterfacePersistStateID, g.FesCoreInterfaceRtcWallClockID:
			if !iface.Required || !exact10 {
				return incompatible("fes.core 2.0 operational interface must be required 1.0")
			}
		case g.FesCoreInterfaceStorageRomLoadID:
			if !iface.Required || !exact10 {
				return incompatible("fes.storage.rom-load must be required 1.0")
			}
			romLoad = true
		case g.FesCoreInterfaceStorageRemovableID:
			if !iface.Required || !exact10 {
				return incompatible("fes.storage.removable must be required 1.0")
			}
			removable = true
		case g.FesCoreInterfaceStorageBlockID:
			if !iface.Required || !exact10 {
				return incompatible("fes.storage.block must be required 1.0")
			}
			block = true
		case displayPlane:
			if !iface.Required || !exact10 {
				return incompatible("display-plane must be required 1.0")
			}
			plane = true
		case DE25ScanoutInterfaceID:
			if !iface.Required || iface.Major != 1 || iface.Minor != 3 {
				return incompatible("de25-scanout must be required 1.3")
			}
			de25Scanout = true
		case DE25HPSWindowInterfaceID:
			if !iface.Required || !exact10 {
				return incompatible("de25-hps-window must be required 1.0")
			}
			hpsWindow = true
		case DE25CoherentArenaInterfaceID:
			if !iface.Required || !exact10 {
				return incompatible("de25-coherent-arena must be required 1.0")
			}
		case DE25NativeCaptureID:
			if iface.Required || !exact10 {
				return incompatible("de25-native capture must be optional 1.0")
			}
			rawCapture = true
		default:
			if iface.Required {
				return incompatible("required fes.core 2.0 interface is unsupported")
			}
		}
	}
	if !scanout {
		return incompatible("fes.core 2.0 requires fes.video.scanout")
	}
	if overlay && (!plane || !de25Scanout) {
		return incompatible("fes.video.overlay requires display-plane 1.0 and de25-scanout 1.3")
	}
	if blitter && !overlay {
		return incompatible("fes.video.blitter requires fes.video.overlay")
	}
	if hostPCM && !audio {
		return incompatible("fes.audio.host-pcm requires fes.audio.pcm-s16-stereo-48k")
	}
	if hpsDDR != hpsWindow {
		return incompatible("fes.memory.hps-ddr and fes.fabric.de25-hps-window must be declared together")
	}
	if block && !hpsDDR {
		return incompatible("fes.storage.block requires fes.memory.hps-ddr")
	}
	if rawCapture && !hpsWindow {
		return incompatible("de25-native capture requires fes.fabric.de25-hps-window")
	}
	if d.CPU != nil && d.CPU.FPGACoupling != nil && d.CPU.FPGACoupling.CoherentBytes > 0 && !seen[DE25CoherentArenaInterfaceID] {
		return incompatible("cpu.fpga_coupling.coherent_bytes requires fes.fabric.de25-coherent-arena 1.0")
	}
	if err := checkCoreV2Slots(d, romLoad, removable, block); err != nil {
		return err
	}
	if _, ok := DE25BuildWords(d.Build.ID); !ok {
		return reject("core_mismatch", "DE25 requires a valid nonzero 128-bit build identity")
	}
	return nil
}

// DE25CoreV2Capabilities computes the 64-bit fes.core 2.0 capability mask
// implied by a validated descriptor's declared interfaces.
func DE25CoreV2Capabilities(d corepackage.Descriptor) uint64 {
	var caps uint64
	for _, iface := range d.Interfaces {
		if iface.Major != 1 || iface.Minor != 0 {
			continue
		}
		switch iface.ID {
		case g.FesCoreInterfaceVideoScanoutID:
			caps |= g.FesCoreCapabilityVideoScanout
		case g.FesCoreInterfaceVideoOverlayID:
			caps |= g.FesCoreCapabilityVideoOverlay
		case g.FesCoreInterfaceVideoBlitterID:
			caps |= g.FesCoreCapabilityVideoBlitter
		case g.FesCoreInterfaceMemoryHpsDdrID:
			caps |= g.FesCoreCapabilityMemoryHpsDdr
		case g.FesCoreInterfaceAudioPcmS16Stereo48kID:
			caps |= g.FesCoreCapabilityAudioPcmS16Stereo48k
		case g.FesCoreInterfaceAudioHostPcmID:
			caps |= g.FesCoreCapabilityAudioHostPcm
		case g.FesCoreInterfaceInputGamepadID:
			caps |= g.FesCoreCapabilityInputGamepad
		case g.FesCoreInterfaceInputKeypadID:
			caps |= g.FesCoreCapabilityInputKeypad
		case g.FesCoreInterfaceInputKeyboardID:
			caps |= g.FesCoreCapabilityInputKeyboard
		case g.FesCoreInterfaceInputPointerID:
			caps |= g.FesCoreCapabilityInputPointer
		case g.FesCoreInterfaceStorageRomLoadID:
			caps |= g.FesCoreCapabilityStorageRomLoad
		case g.FesCoreInterfaceStorageRemovableID:
			caps |= g.FesCoreCapabilityStorageRemovable
		case g.FesCoreInterfaceStorageBlockID:
			caps |= g.FesCoreCapabilityStorageBlock
		case g.FesCoreInterfacePersistStateID:
			caps |= g.FesCoreCapabilityPersistState
		case g.FesCoreInterfaceRtcWallClockID:
			caps |= g.FesCoreCapabilityRtcWallClock
		}
	}
	return caps
}
