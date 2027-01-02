package protocol

import (
	"encoding/binary"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/spectrumdisks"
	"github.com/fes-system/fes/sources/software/spectrumsnapshots"
	"github.com/fes-system/fes/sources/software/spectrumtapes"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

// Home-computer ABI (fes.computer 1.0 and 1.1) contracts. Values come from the
// mister-packages emitter; FogCast never infers them from a core ID.
const (
	ComputerABIID         = generated.FesComputerABIID
	ComputerExtendedMinor = int64(generated.FesComputerExtendedAbiMinor)
	// KeyboardHIDRows is the fes.keyboard.hid 1.0 row count: eight
	// Keyboard/Keypad usage rows followed by the modifier row.
	KeyboardHIDRows = int(generated.FesComputerKeyboardRowCount)
	// MaxComputerMediaBytes bounds one media unit under this ABI. A unit's
	// own limits come only from its interface and the live runtime report.
	MaxComputerMediaBytes int64 = int64(generated.FesComputerMediaMaxBytes)
	// ComputerMediaChunkBytes is the only chunk size the ABI admits.
	ComputerMediaChunkBytes uint32 = generated.FesComputerMediaChunkMaxBytes
	// DiskRole is the library media role of a home-computer floppy image.
	DiskRole = "disk"
	// Apple2FloppyBytes is the exact DOS 3.3 order image size.
	Apple2FloppyBytes int64 = int64(generated.FesComputerApple2FloppyBytes)
	// Apple2FloppyUnit is the media unit fes.media.apple2-floppy occupies.
	Apple2FloppyUnit uint8 = uint8(generated.FesComputerApple2FloppyUnit)
	// CassetteRole is the library media role of a home-computer cassette image.
	CassetteRole = "cassette"
	// SpectrumTapeMinBytes is the smallest fes.media.spectrum-tape PZX stream.
	SpectrumTapeMinBytes int64 = int64(generated.FesComputerSpectrumTapeMinBytes)
	// SpectrumTapeMaxBytes is the largest fes.media.spectrum-tape PZX stream.
	SpectrumTapeMaxBytes int64 = int64(generated.FesComputerSpectrumTapeMaxBytes)
	// SpectrumTapeImageMaxBytes is the largest .tzx, .tap, .pzx or .csw image
	// the host converts into that stream.
	SpectrumTapeImageMaxBytes int64 = spectrumtapes.MaxInputBytes
	// SpectrumTapeUnit is the media unit fes.media.spectrum-tape occupies.
	SpectrumTapeUnit uint8 = uint8(generated.FesComputerSpectrumTapeUnit)
	// SpectrumDiskUnit is the media unit fes.media.spectrum-disk occupies,
	// beside the unit-0 cassette.
	SpectrumDiskUnit uint8 = uint8(generated.FesComputerSpectrumDiskUnit)
	// SpectrumDiskMinBytes and MaxBytes bound the raw track image the unit
	// holds (spectrumdisks).
	SpectrumDiskMinBytes int64 = int64(generated.FesComputerSpectrumDiskMinBytes)
	SpectrumDiskMaxBytes int64 = int64(generated.FesComputerSpectrumDiskMaxBytes)
	// SpectrumDiskImageMaxBytes is the largest .trd or .scl image the host
	// converts into that raw track image.
	SpectrumDiskImageMaxBytes int64 = spectrumdisks.MaxInputBytes
	// Zx81TapeMinBytes is the smallest fes.media.zx81-tape image, including
	// ZX81 .p and ZX80 .o files.
	Zx81TapeMinBytes int64 = int64(generated.FesComputerZx81TapeMinBytes)
	// Zx81TapeMaxBytes is the largest fes.media.zx81-tape image, including
	// ZX81 .p and ZX80 .o files.
	Zx81TapeMaxBytes int64 = int64(generated.FesComputerZx81TapeMaxBytes)
	// Zx81TapeUnit is the media unit fes.media.zx81-tape occupies.
	Zx81TapeUnit uint8 = uint8(generated.FesComputerZx81TapeUnit)
	// C64DiskBytes is the exact 35-track D64 image size.
	C64DiskBytes    int64 = int64(generated.FesComputerC64DiskBytes)
	C64TapeUnit     uint8 = uint8(generated.FesComputerC64TapeUnit)
	C64TapeMinBytes int64 = int64(generated.FesComputerC64TapeMinBytes)
	C64TapeMaxBytes int64 = int64(generated.FesComputerC64TapeMaxBytes)
	// C64DiskUnit is the media unit fes.media.c64-disk occupies.
	C64DiskUnit uint8 = uint8(generated.FesComputerC64DiskUnit)
	// AtariStFloppyBytes is an 80-track, two-sided, nine-sector raw ST image.
	AtariStFloppyBytes int64 = int64(generated.FesComputerAtariStFloppyBytes)
	// AtariStFloppyGeometryMinBytes and MaxBytes bound the opt-in layouts.
	AtariStFloppyGeometryMinBytes int64 = int64(generated.FesComputerAtariStFloppyGeometryMinBytes)
	AtariStFloppyGeometryMaxBytes int64 = int64(generated.FesComputerAtariStFloppyGeometryMaxBytes)
	// AtariStFloppyUnit is the media unit fes.media.atari-st-floppy occupies.
	AtariStFloppyUnit uint8 = uint8(generated.FesComputerAtariStFloppyUnit)
	// PcxtFloppyBytes is the exact size of a 40-track double-sided XT floppy.
	PcxtFloppyBytes int64 = int64(generated.FesComputerPcxtFloppyBytes)
	PcxtFloppyUnit  uint8 = uint8(generated.FesComputerPcxtFloppyUnit)
	// ComputerMediaTransport names the fes.computer media-unit delivery.
	ComputerMediaTransport = "fes-computer-media-unit-v1"
	// MediaUnitHeader carries the addressed unit on target media requests.
	MediaUnitHeader = "X-FogCast-Media-Unit"
)

// MediaUnitStates are the runtime's reported unit states.
const (
	MediaUnitEmpty   = "empty"
	MediaUnitLoading = "loading"
	MediaUnitReady   = "ready"
)

// KeyboardHIDInterface is the exact USB HID key-state contract.
func KeyboardHIDInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceKeyboardHidID, Major: generated.FesComputerInterfaceKeyboardHidMajor, Minor: generated.FesComputerInterfaceKeyboardHidMinor}
}

// KeyboardEventsInterface is the key press and release contract. The runtime
// takes the same key state for it as for KeyboardHIDInterface.
func KeyboardEventsInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceKeyboardEventsID, Major: generated.FesComputerInterfaceKeyboardEventsMajor, Minor: generated.FesComputerInterfaceKeyboardEventsMinor}
}

// Apple2FloppyInterface is the unit-0 Apple II DOS-order floppy contract.
func Apple2FloppyInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaApple2FloppyID, Major: generated.FesComputerInterfaceMediaApple2FloppyMajor, Minor: generated.FesComputerInterfaceMediaApple2FloppyMinor}
}

// ConvertSpectrumTape encodes a cassette image as the shared FPGA PZX stream.
// Delivery backends can enforce a smaller stream bound than the FPGA deck.
func ConvertSpectrumTape(data []byte, limit int) ([]byte, error) {
	return spectrumtapes.ConvertBounded(data, limit)
}

// SpectrumTapeInterface is the unit-0 ZX Spectrum cassette contract.
func SpectrumTapeInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaSpectrumTapeID, Major: generated.FesComputerInterfaceMediaSpectrumTapeMajor, Minor: generated.FesComputerInterfaceMediaSpectrumTapeMinor}
}

// Spectrum snapshot interfaces. A package whose cassette unit also runs
// restore streams (spectrumsnapshots) declares them as optional
// interfaces: fes.media.spectrum-snapshot 1.0 for 48K snapshots, plus
// -128 1.0 for 128K ones and -plus3 1.0 for +2A/+3 ones. They add no unit
// and no capability bit; the unit still carries fes.media.spectrum-tape.
const (
	SpectrumSnapshotInterfaceID      = "fes.media.spectrum-snapshot"
	SpectrumSnapshot128InterfaceID   = "fes.media.spectrum-snapshot-128"
	SpectrumSnapshotPlus3InterfaceID = "fes.media.spectrum-snapshot-plus3"
)

// SpectrumSnapshotRuns reports whether the descriptor's Spectrum cassette
// unit runs restore streams of machine.
func SpectrumSnapshotRuns(descriptor corepackage.Descriptor, machine spectrumsnapshots.Machine) bool {
	if !DeclaresSpectrumTape(descriptor) {
		return false
	}
	declared := func(id string) bool {
		for _, i := range descriptor.Interfaces {
			if i.ID == id && i.Major == 1 && i.Minor == 0 {
				return true
			}
		}
		return false
	}
	switch machine {
	case spectrumsnapshots.Machine48K:
		return declared(SpectrumSnapshotInterfaceID)
	case spectrumsnapshots.Machine128K:
		return declared(SpectrumSnapshotInterfaceID) && declared(SpectrumSnapshot128InterfaceID)
	case spectrumsnapshots.MachinePlus3:
		return declared(SpectrumSnapshotInterfaceID) && declared(SpectrumSnapshot128InterfaceID) &&
			declared(SpectrumSnapshotPlus3InterfaceID)
	}
	return false
}

// SpectrumDiskInterface is the unit-1 Spectrum raw track disk contract.
func SpectrumDiskInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaSpectrumDiskID, Major: generated.FesComputerInterfaceMediaSpectrumDiskMajor, Minor: generated.FesComputerInterfaceMediaSpectrumDiskMinor}
}

// SpectrumDiskTrdosInterfaceID and SpectrumDiskPlus3InterfaceID name the
// disk unit's controller: a package whose unit-1 disk is a Beta 128 running
// TR-DOS, or the +3's uPD765A, declares one as an optional 1.0 interface, and
// the host then converts .trd and .scl, or .dsk, images for it. They add no
// unit and no capability bit.
const (
	SpectrumDiskTrdosInterfaceID = "fes.media.spectrum-disk-trdos"
	SpectrumDiskPlus3InterfaceID = "fes.media.spectrum-disk-plus3"
)

// SpectrumDiskSystems reports the disk systems of the descriptor's unit-1
// Spectrum disk: the controllers it declares beside the cassette. Two need the
// model setting that chooses between them.
func SpectrumDiskSystems(descriptor corepackage.Descriptor) []spectrumdisks.System {
	if !ComputerMediaABI(descriptor.ABI.ID, descriptor.ABI.Major, descriptor.ABI.Minor) {
		return nil
	}
	tape, disk, trdos, plus3 := false, false, false, false
	wantTape, wantDisk := SpectrumTapeInterface(), SpectrumDiskInterface()
	for _, i := range descriptor.Interfaces {
		if i.ID == wantTape.ID && i.Major == int64(wantTape.Major) && i.Minor == int64(wantTape.Minor) {
			tape = true
		}
		if i.ID == wantDisk.ID && i.Major == int64(wantDisk.Major) && i.Minor == int64(wantDisk.Minor) && i.Required {
			disk = true
		}
		if i.Major == 1 && i.Minor == 0 {
			trdos = trdos || i.ID == SpectrumDiskTrdosInterfaceID
			plus3 = plus3 || i.ID == SpectrumDiskPlus3InterfaceID
		}
	}
	if !tape || !disk || trdos && plus3 && !DeclaresMachineModel(descriptor) {
		return nil
	}
	var systems []spectrumdisks.System
	if trdos {
		systems = append(systems, spectrumdisks.TRDOS)
	}
	if plus3 {
		systems = append(systems, spectrumdisks.Plus3)
	}
	return systems
}

// Zx81TapeInterface is the unit-0 ZX81 .p contract.
func Zx81TapeInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaZx81TapeID, Major: generated.FesComputerInterfaceMediaZx81TapeMajor, Minor: generated.FesComputerInterfaceMediaZx81TapeMinor}
}

// Zx81TapeWriteInterface is the snapshot contract for a ROM SAVE .p.
func Zx81TapeWriteInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaZx81TapeWriteID, Major: generated.FesComputerInterfaceMediaZx81TapeWriteMajor, Minor: generated.FesComputerInterfaceMediaZx81TapeWriteMinor}
}

// Zx81TapeWriteCapable reports an active computer that can publish a SAVE image
// even when the cassette unit itself is empty.
func Zx81TapeWriteCapable(p *CorePackageStatus) bool {
	return p != nil && ComputerMediaABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) &&
		activeInterface(p, Zx81TapeInterface()) && activeInterface(p, Zx81TapeWriteInterface())
}

func C64TapeInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaC64TapeID, Major: generated.FesComputerInterfaceMediaC64TapeMajor, Minor: generated.FesComputerInterfaceMediaC64TapeMinor}
}

func C64DiskWriteInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaC64DiskWriteID, Major: generated.FesComputerInterfaceMediaC64DiskWriteMajor, Minor: generated.FesComputerInterfaceMediaC64DiskWriteMinor}
}

// C64DiskInterface is the unit-0 Commodore D64 contract.
func C64DiskInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaC64DiskID, Major: generated.FesComputerInterfaceMediaC64DiskMajor, Minor: generated.FesComputerInterfaceMediaC64DiskMinor}
}

// AtariStFloppyInterface is the unit-0 Atari ST raw floppy contract.
func AtariStFloppyInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaAtariStFloppyID, Major: generated.FesComputerInterfaceMediaAtariStFloppyMajor, Minor: generated.FesComputerInterfaceMediaAtariStFloppyMinor}
}

// PcxtFloppyInterface is the unit-0 raw PC/XT floppy contract.
func PcxtFloppyInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaPcxtFloppyID, Major: generated.FesComputerInterfaceMediaPcxtFloppyMajor, Minor: generated.FesComputerInterfaceMediaPcxtFloppyMinor}
}

func AtariStFloppyGeometryInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaAtariStFloppyGeometryID, Major: generated.FesComputerInterfaceMediaAtariStFloppyGeometryMajor, Minor: generated.FesComputerInterfaceMediaAtariStFloppyGeometryMinor}
}
func AtariStFloppyGeometryCapable(p *CorePackageStatus) bool {
	return p != nil && ComputerMediaABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) &&
		activeInterface(p, AtariStFloppyInterface()) && activeInterface(p, AtariStFloppyGeometryInterface())
}
func AdmitAtariStFloppySize(size int64) bool {
	_, ok := corepackage.AtariStGeometryForSize(size)
	return ok
}

// AtariStTracksCapable reports a running ST whose drive takes raw tracks.
func AtariStTracksCapable(p *CorePackageStatus) bool {
	return AtariStFloppyGeometryCapable(p) && activeInterface(p, RuntimeContract{ID: corepackage.AtariStTracksInterfaceID, Major: 1})
}

// AtariStDriveTakes reports whether a running ST's drive takes a stored disk of
// size bytes: a sector image within its limits, or one of raw tracks.
func AtariStDriveTakes(p *CorePackageStatus, unit MediaUnitStatus, size int64) bool {
	return size >= int64(unit.MinBytes) && size <= int64(unit.MaxBytes) && AdmitAtariStFloppySize(size) ||
		size == TrackImageBytes && AtariStTracksCapable(p)
}

// AdmitLibraryFloppySize is the union for transport boundaries without a live
// interface. The active unit must still validate its own geometry.
func AdmitLibraryFloppySize(size int64) bool {
	return size == C64DiskBytes || size == PcxtFloppyBytes || size == TrackImageBytes || AdmitAtariStFloppySize(size)
}

// ComputerABI reports a fes.computer contract FogCast speaks: 1.0, or 1.1,
// which adds identity word 16 and extended capabilities for ATA, persistence,
// the wall clock, the pc386 machine and PC/XT floppy media on bits 16..21.
func ComputerABI(id string, major, minor int64) bool {
	return id == ComputerABIID && major == int64(generated.FesComputerABIMajor) && minor >= 0 && minor <= int64(generated.FesComputerABIMinor)
}

// ComputerMediaABI recognizes every supported computer minor for runtime media status.
func ComputerMediaABI(id string, major, minor int64) bool {
	return ComputerABI(id, major, minor)
}

// ComputerAtaDiskABI reports a supported fes.computer minor that includes ATA disks.
func ComputerAtaDiskABI(id string, major, minor int64) bool {
	return ComputerABI(id, major, minor) && minor >= 1
}

func activeComputer(p *CorePackageStatus) bool {
	return p != nil && ComputerABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor))
}

func activeInterface(p *CorePackageStatus, want RuntimeContract) bool {
	if p == nil {
		return false
	}
	for _, i := range p.ActiveInterfaces {
		if (RuntimeContract{ID: i.ID, Major: i.Major, Minor: i.Minor}) == want {
			return true
		}
	}
	return false
}

func MouseRelativeInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMouseRelativeID, Major: generated.FesComputerInterfaceMouseRelativeMajor, Minor: generated.FesComputerInterfaceMouseRelativeMinor}
}

func MouseRelativeCapable(p *CorePackageStatus) bool {
	if activeCoreV2(p) {
		return activeInterface(p, CoreInputPointerInterface())
	}
	return activeComputer(p) && activeInterface(p, MouseRelativeInterface())
}

// KeyboardHIDABI reports an ABI whose sessions take key state as USB HID
// usages: a supported fes.computer, fes.core 2.0, or the MiSTer shell, where
// the runtime turns the state into hps_io's PS/2 keys.
func KeyboardHIDABI(id string, major, minor int64) bool {
	return ComputerABI(id, major, minor) || CoreV2ABI(id, major, minor) || (id == MisterShellABIID && major == 1)
}

// KeyboardHIDCapable reports an active generation of a KeyboardHIDABI that
// negotiated fes.keyboard.hid 1.0, fes.keyboard.events 1.0, or fes.input.keyboard
// 1.0. Such sessions forward physical key state as USB HID usages; the core
// owns every character mapping.
func KeyboardHIDCapable(p *CorePackageStatus) bool {
	if p == nil || !KeyboardHIDABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) {
		return false
	}
	if activeCoreV2(p) {
		return activeInterface(p, CoreInputKeyboardInterface())
	}
	return activeInterface(p, KeyboardHIDInterface()) || activeInterface(p, KeyboardEventsInterface())
}

// MediaUnitStatus is one runtime-reported media unit. The runtime reads its
// live state while a fes.computer generation is active.
type MediaUnitStatus struct {
	Unit        uint8            `json:"unit"`
	Interface   RuntimeContract  `json:"interface"`
	MinBytes    uint32           `json:"min_bytes"`
	MaxBytes    uint32           `json:"max_bytes"`
	ChunkBytes  uint32           `json:"chunk_bytes"`
	State       string           `json:"state"`
	Saveable    *bool            `json:"saveable,omitempty"`
	Persistence *MediaDataStatus `json:"persistence,omitempty"`
}

// CanSave reports whether this unit supports an explicit in-session save.
// Older status responses omit the field and retain their existing behavior.
func (u MediaUnitStatus) CanSave() bool { return u.Saveable == nil || *u.Saveable }

// Valid checks the unit against the ABI and, for known media interfaces, the
// exact unit and known capacity the interface defines. The native decoder
// additionally binds the ZX81 capacity variant to its selected target.
func (u MediaUnitStatus) Valid() bool {
	if u.Interface == AtaDiskInterface() && u.CanSave() {
		return false
	}
	if u.Persistence != nil {
		if u.Unit >= uint8(generated.FesComputerMediaUnitCount) || u.State != MediaUnitReady || !u.Persistence.Valid() {
			return false
		}
		switch u.Interface {
		case C64DiskInterface(), AtariStFloppyInterface(), PcxtFloppyInterface():
			if u.Unit != AtariStFloppyUnit {
				return false
			}
		case AtaDiskInterface():
			if u.Unit != AtaDiskUnit || u.CanSave() {
				return false
			}
		case PcFloppyInterface():
			// A writable disk is saved at Stop and on swap, never live.
			if !PcFloppyUnit(u.Unit) || u.CanSave() {
				return false
			}
		default:
			return false
		}
	}
	maxBytes := MaxComputerMediaBytes
	chunkBytes := ComputerMediaChunkBytes
	if u.Interface.ID == AtaDiskInterface().ID || u.Interface.ID == StorageBlockInterface().ID {
		maxBytes = AtaDiskPagedMaxBytes
		chunkBytes = AtaDiskChunkBytes
	} else if u.Interface.ID == AtapiCdInterface().ID {
		maxBytes = AtapiCdMaxBytes
		chunkBytes = AtapiCdSectorBytes
	} else if u.Interface.ID == StorageRomLoadInterface().ID || u.Interface.ID == StorageRemovableInterface().ID {
		maxBytes = CoreMediaMaxBytes
		chunkBytes = CoreMediaChunkBytes
	}
	if u.Unit >= uint8(generated.FesComputerMediaUnitCount) || u.MinBytes < generated.FesComputerMediaMinBytes ||
		u.MinBytes > u.MaxBytes || int64(u.MaxBytes) > maxBytes || u.ChunkBytes != chunkBytes ||
		u.Interface.ID == "" || u.Interface.Major == 0 {
		return false
	}
	switch u.State {
	case MediaUnitEmpty, MediaUnitLoading, MediaUnitReady:
	default:
		return false
	}
	switch u.Interface.ID {
	case Apple2FloppyInterface().ID:
		return u.Interface == Apple2FloppyInterface() && u.Unit == Apple2FloppyUnit &&
			int64(u.MinBytes) == Apple2FloppyBytes && int64(u.MaxBytes) == Apple2FloppyBytes
	case C64TapeInterface().ID:
		return u.Interface == C64TapeInterface() && u.Unit == C64TapeUnit &&
			int64(u.MinBytes) == C64TapeMinBytes && int64(u.MaxBytes) == C64TapeMaxBytes
	case C64DiskInterface().ID:
		return u.Interface == C64DiskInterface() && u.Unit == C64DiskUnit &&
			int64(u.MinBytes) == C64DiskBytes && int64(u.MaxBytes) == C64DiskBytes
	case AtariStFloppyInterface().ID:
		return u.Interface == AtariStFloppyInterface() && u.Unit == AtariStFloppyUnit &&
			((int64(u.MinBytes) == AtariStFloppyBytes && int64(u.MaxBytes) == AtariStFloppyBytes) ||
				(int64(u.MinBytes) == AtariStFloppyGeometryMinBytes && int64(u.MaxBytes) == AtariStFloppyGeometryMaxBytes))
	case PcxtFloppyInterface().ID:
		return u.Interface == PcxtFloppyInterface() && u.Unit == PcxtFloppyUnit &&
			int64(u.MinBytes) == PcxtFloppyBytes && int64(u.MaxBytes) == PcxtFloppyBytes
	case PcFloppyInterface().ID:
		return u.Interface == PcFloppyInterface() && PcFloppyUnit(u.Unit) && !u.CanSave() &&
			(pcFloppyUnitAdf(u) || int64(u.MinBytes) == PcFloppyMinBytes && int64(u.MaxBytes) == PcFloppyMaxBytes) &&
			(u.Persistence == nil || u.State == MediaUnitReady)
	case AtapiCdInterface().ID:
		return u.Interface == AtapiCdInterface() && u.Unit == AtapiCdUnit && u.Persistence == nil &&
			int64(u.MinBytes) == AtapiCdMinBytes && int64(u.MaxBytes) == AtapiCdMaxBytes
	case AtaDiskInterface().ID:
		return u.Interface == AtaDiskInterface() && u.Unit == AtaDiskUnit &&
			int64(u.MinBytes) == AtaDiskMinBytes &&
			(int64(u.MaxBytes) == AtaDiskMaxBytes || int64(u.MaxBytes) == AtaDiskPagedMaxBytes) &&
			u.ChunkBytes == AtaDiskChunkBytes &&
			((u.State == MediaUnitReady && u.Persistence != nil) ||
				(u.Persistence == nil && (u.State == MediaUnitEmpty || u.State == MediaUnitLoading)))
	}
	if u.Interface.ID == SpectrumTapeInterface().ID {
		return u.Interface == SpectrumTapeInterface() && u.Unit == SpectrumTapeUnit &&
			int64(u.MinBytes) == SpectrumTapeMinBytes && int64(u.MaxBytes) == SpectrumTapeMaxBytes
	}
	if u.Interface.ID == Zx81TapeInterface().ID {
		return u.Interface == Zx81TapeInterface() && u.Unit == Zx81TapeUnit &&
			int64(u.MinBytes) == Zx81TapeMinBytes &&
			(int64(u.MaxBytes) == Zx81TapeMaxBytes || int64(u.MaxBytes) == Zx81TapeMaxBytes-1 || u.MaxBytes == generated.FesDe25ComputerZx81TapeMaxBytes)
	}
	if u.Interface.ID == SpectrumDiskInterface().ID {
		return u.Interface == SpectrumDiskInterface() && u.Unit == SpectrumDiskUnit &&
			int64(u.MinBytes) == SpectrumDiskMinBytes && int64(u.MaxBytes) == SpectrumDiskMaxBytes
	}
	if u.Interface.ID == StorageRomLoadInterface().ID {
		return u.Interface == StorageRomLoadInterface() &&
			u.MinBytes >= CoreMediaMinBytes && int64(u.MaxBytes) <= CoreMediaMaxBytes
	}
	if u.Interface.ID == StorageRemovableInterface().ID {
		return u.Interface == StorageRemovableInterface() &&
			u.MinBytes >= CoreMediaMinBytes && int64(u.MaxBytes) <= CoreMediaMaxBytes
	}
	if u.Interface.ID == StorageBlockInterface().ID {
		return u.Interface == StorageBlockInterface() &&
			u.MinBytes >= CoreMediaMinBytes && int64(u.MaxBytes) <= AtaDiskPagedMaxBytes &&
			u.ChunkBytes == AtaDiskChunkBytes
	}
	return true
}

// MediaUnit returns the observed unit of an active fes.computer or fes.core 2.0
// generation when its interface is also active. Unknown or absent units return false.
func MediaUnit(p *CorePackageStatus, unit uint8) (MediaUnitStatus, bool) {
	if !activeComputer(p) && !activeCoreV2(p) {
		return MediaUnitStatus{}, false
	}
	for _, u := range p.MediaUnits {
		if u.Unit == unit && u.Valid() && activeInterface(p, u.Interface) {
			if (u.Interface == C64TapeInterface() || u.Interface == PcxtFloppyInterface() || u.Interface == AtapiCdInterface()) && uint32(p.ABI.Minor) < generated.FesComputerExtendedAbiMinor {
				continue
			}
			if u.Interface == C64TapeInterface() && !activeInterface(p, C64DiskInterface()) {
				continue
			}
			if u.Interface == AtaDiskInterface() {
				if !ComputerAtaDiskABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) {
					continue
				}
				wantMax := AtaDiskMaxBytes
				if activeInterface(p, De25AtaPagedInterface()) {
					wantMax = AtaDiskPagedMaxBytes
				}
				if int64(u.MaxBytes) != wantMax {
					continue
				}
			}
			if u.Interface == AtariStFloppyInterface() && int64(u.MaxBytes) != AtariStFloppyBytes && !AtariStFloppyGeometryCapable(p) {
				continue
			}
			return u, true
		}
	}
	return MediaUnitStatus{}, false
}

// declaredComputerMedia projects known media interfaces of a fes.computer
// descriptor. The shared ZX81 tape unit has machine-specific source images:
// ZX80 packages use raw .o images, while the ZX81 and Timex packages use .p
// images.
func declaredComputerMedia(descriptor corepackage.Descriptor) []CoreMediaCapability {
	result := make([]CoreMediaCapability, 0)
	if !ComputerMediaABI(descriptor.ABI.ID, descriptor.ABI.Major, descriptor.ABI.Minor) {
		return result
	}
	if DeclaresAtaDisk(descriptor) {
		unit := AtaDiskUnit
		transport := AtaDiskTransport
		if DeclaresDe25AtaPaged(descriptor) {
			transport = AtaDiskPagedTransport
		}
		extensions := []string{".img"}
		if DeclaredFloppyDisks(descriptor).Amiga() {
			// Amiga tools and emulators name the same raw image .hdf.
			extensions = append(extensions, ".hdf")
		}
		result = append(result, CoreMediaCapability{Role: HardDiskRole, Format: "ata-disk-raw",
			MinBytes: AtaDiskMinBytes, MaxBytes: AtaDiskMaxBytesFor(descriptor), Interface: AtaDiskInterface(),
			Transport: transport, Unit: &unit, Extensions: extensions})
	}
	if DeclaresPcFloppy(descriptor) {
		format, disks := "pc-floppy-raw", DeclaredFloppyDisks(descriptor)
		if disks.Amiga() {
			format = "adf"
		}
		minimum, maximum := PcFloppyLimits(disks)
		for _, unit := range []uint8{PcFloppyUnitA, PcFloppyUnitB} {
			u := unit
			result = append(result, CoreMediaCapability{Role: FloppyRole, Format: format,
				MinBytes: minimum, MaxBytes: maximum, Interface: PcFloppyInterface(),
				Transport: ComputerMediaTransport, Unit: &u, Extensions: PcFloppyExtensions(disks)})
		}
	}
	if DeclaresAtapiCd(descriptor) {
		unit := AtapiCdUnit
		result = append(result, CoreMediaCapability{Role: CDRole, Format: "atapi-cd",
			MinBytes: AtapiCdMinBytes, MaxBytes: AtapiCdMaxBytes, Interface: AtapiCdInterface(),
			Transport: ComputerMediaTransport, Unit: &unit, Extensions: []string{".iso"}})
	}
	floppy := Apple2FloppyInterface()
	tape := SpectrumTapeInterface()
	disk := C64DiskInterface()
	stFloppy := AtariStFloppyInterface()
	pcxtFloppy := PcxtFloppyInterface()
	for _, contract := range descriptor.Interfaces {
		switch {
		case contract.ID == floppy.ID && contract.Major == int64(floppy.Major) && contract.Minor == int64(floppy.Minor):
			unit := Apple2FloppyUnit
			result = append(result, CoreMediaCapability{Role: DiskRole, Format: "apple2-dos-order",
				MinBytes: Apple2FloppyBytes, MaxBytes: Apple2FloppyBytes, Interface: floppy,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: []string{".dsk", ".do"}})
		case contract.ID == C64TapeInterface().ID && corepackage.DeclaresC64Tape(descriptor):
			unit := C64TapeUnit
			result = append(result, CoreMediaCapability{Role: CassetteRole, Format: "c64-tap",
				MinBytes: C64TapeMinBytes, MaxBytes: C64TapeMaxBytes, Interface: C64TapeInterface(),
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: []string{".tap"}})
		case contract.ID == disk.ID && contract.Major == int64(disk.Major) && contract.Minor == int64(disk.Minor):
			unit := C64DiskUnit
			result = append(result, CoreMediaCapability{Role: DiskRole, Format: "c64-d64",
				MinBytes: C64DiskBytes, MaxBytes: C64DiskBytes, Interface: disk,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: []string{".d64"}})
		case contract.ID == stFloppy.ID && contract.Major == int64(stFloppy.Major) && contract.Minor == int64(stFloppy.Minor):
			unit := AtariStFloppyUnit
			minBytes, maxBytes := AtariStFloppyBytes, AtariStFloppyBytes
			if corepackage.DeclaresAtariStGeometry(descriptor) {
				minBytes, maxBytes = AtariStFloppyGeometryMinBytes, AtariStFloppyGeometryMaxBytes
			}
			result = append(result, CoreMediaCapability{Role: DiskRole, Format: "atari-st-floppy",
				MinBytes: minBytes, MaxBytes: maxBytes, Interface: stFloppy,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: []string{".st"}})
		case descriptor.ABI.Minor >= int64(generated.FesComputerExtendedAbiMinor) && contract.Required && contract.ID == pcxtFloppy.ID && contract.Major == int64(pcxtFloppy.Major) && contract.Minor == int64(pcxtFloppy.Minor):
			unit := PcxtFloppyUnit
			result = append(result, CoreMediaCapability{Role: DiskRole, Format: "pcxt-floppy",
				MinBytes: PcxtFloppyBytes, MaxBytes: PcxtFloppyBytes, Interface: pcxtFloppy,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: []string{".img", ".ima"}})
		}
		if contract.ID == tape.ID && contract.Major == int64(tape.Major) && contract.Minor == int64(tape.Minor) {
			// The library holds tape images, and snapshots where the package
			// runs them; the host converts one to the unit's PZX or restore
			// stream when it is inserted.
			unit := SpectrumTapeUnit
			extensions := append([]string(nil), spectrumtapes.Extensions...)
			if declaresSpectrumSnapshots(descriptor) {
				extensions = append(extensions, spectrumsnapshots.Extensions...)
			}
			result = append(result, CoreMediaCapability{Role: CassetteRole, Format: "spectrum-tape",
				MinBytes: 1, MaxBytes: SpectrumTapeImageMaxBytes, Interface: tape,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: extensions})
		}
		spectrumDisk := SpectrumDiskInterface()
		systems := SpectrumDiskSystems(descriptor)
		if contract.ID == spectrumDisk.ID && contract.Major == int64(spectrumDisk.Major) &&
			contract.Minor == int64(spectrumDisk.Minor) && len(systems) != 0 {
			// The library holds each system's .trd and .scl, or .dsk, images;
			// the host converts one to the unit's raw track image when it is
			// inserted.
			unit := SpectrumDiskUnit
			format := "spectrum-disk-trdos"
			if len(systems) == 2 {
				format = "spectrum-disk"
			} else if systems[0] == spectrumdisks.Plus3 {
				format = "spectrum-disk-plus3"
			}
			var extensions []string
			for _, system := range systems {
				extensions = append(extensions, system.Extensions()...)
			}
			result = append(result, CoreMediaCapability{Role: DiskRole, Format: format,
				MinBytes: 1, MaxBytes: SpectrumDiskImageMaxBytes, Interface: spectrumDisk,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: extensions})
		}
		zx81 := Zx81TapeInterface()
		if contract.ID == zx81.ID && contract.Major == int64(zx81.Major) && contract.Minor == int64(zx81.Minor) {
			unit := Zx81TapeUnit
			format, extensions := "zx81-p", []string{".p"}
			// The family core runs the ZX80 too. Named exception
			// (docs/core-packages.md): fes.media.zx81-tape 1.0 carries no
			// image format, so an installed ZX80-only core is known by id.
			if DeclaresMachineModel(descriptor) {
				extensions = append(extensions, ".o")
			} else if descriptor.Core.ID == "fes.zx80" {
				format, extensions = "zx80-o", []string{".o"}
			}
			result = append(result, CoreMediaCapability{Role: CassetteRole, Format: format,
				MinBytes: Zx81TapeMinBytes, MaxBytes: Zx81TapeMaxBytesFor(descriptor), Interface: zx81,
				Transport: ComputerMediaTransport, Unit: &unit, Extensions: extensions})
		}
	}
	return result
}

// Zx81TapeMaxBytesFor binds the declared limit to the known DE25 BRAM target;
// other implementations retain the shared computer ABI's full-size window.
// Named exception (docs/core-packages.md): the tape interface declares no
// size, so the DE25 limit is keyed by core id. Installed packages of the
// retired single-machine cores keep theirs.
func Zx81TapeMaxBytesFor(descriptor corepackage.Descriptor) int64 {
	de25 := descriptor.Target.Platform == "de25_nano" && descriptor.Target.Device == "A5EB013BB23BE4SCS"
	if de25 && descriptor.Target.ProgrammingProfile == "de25-hps-first-v1" && descriptor.Core.ID == "fes.zx81" {
		return int64(generated.FesDe25ComputerZx81TapeMaxBytes)
	}
	if de25 && descriptor.Target.ProgrammingProfile == "de25-linux-computer-v1" &&
		(descriptor.Core.ID == "fes.zx81" || descriptor.Core.ID == "fes.ts1000" || descriptor.Core.ID == "fes.ts1500") {
		return int64(generated.FesDe25ComputerZx81TapeMaxBytes)
	}
	if de25 && descriptor.Target.ProgrammingProfile == "de25-linux-computer-v1" && descriptor.Core.ID == "fes.zx80" {
		return Zx81TapeMaxBytes - 1
	}
	return Zx81TapeMaxBytes
}

func declaresSpectrumSnapshots(descriptor corepackage.Descriptor) bool {
	for _, i := range descriptor.Interfaces {
		if i.ID == SpectrumSnapshotInterfaceID && i.Major == 1 && i.Minor == 0 {
			return true
		}
	}
	return false
}

// DeclaresDiskMedia reports whether the descriptor has a disk unit (Apple II
// floppy, C64 D64 or Atari ST floppy on unit 0, or a TR-DOS disk on unit 1).
func DeclaresDiskMedia(descriptor corepackage.Descriptor) bool {
	for _, capability := range declaredComputerMedia(descriptor) {
		if capability.Role == DiskRole {
			return true
		}
	}
	return false
}

// DeclaresC64Disk reports whether the descriptor has the C64 disk unit.
func DeclaresC64Disk(descriptor corepackage.Descriptor) bool {
	for _, capability := range declaredComputerMedia(descriptor) {
		if capability.Interface == C64DiskInterface() {
			return true
		}
	}
	return false
}

// DeclaresSpectrumTape reports whether the descriptor has the Spectrum cassette unit.
func DeclaresSpectrumTape(descriptor corepackage.Descriptor) bool {
	for _, capability := range declaredComputerMedia(descriptor) {
		if capability.Format == "spectrum-tape" {
			return true
		}
	}
	return false
}

// DeclaresZx81Tape reports whether the descriptor declares the
// fes.media.zx81-tape unit.
func DeclaresZx81Tape(descriptor corepackage.Descriptor) bool {
	for _, capability := range declaredComputerMedia(descriptor) {
		if capability.Format == "zx81-p" || capability.Format == "zx80-o" {
			return true
		}
	}
	return false
}

// ReadsZX81ProgramTapes reports whether the package's cassette unit is the
// declared fes.media.zx81-tape unit taking ZX81 .p programs. Starter tapes
// and shared library cassettes follow this, not the core id.
func ReadsZX81ProgramTapes(descriptor corepackage.Descriptor) bool {
	for _, capability := range DeclaredCoreMediaCapabilities(descriptor) {
		if capability.Role == CassetteRole && capability.Format == "zx81-p" && capability.Interface == Zx81TapeInterface() {
			return true
		}
	}
	return false
}

// ZX81FamilyTapeSelectionRole is the library role for a ZX81-family cassette
// image. A declared fes.media.zx81-tape unit uses cassette. A legacy
// fes.media.blob declaration uses blob. The tape unit wins when a package
// declares both.
func ZX81FamilyTapeSelectionRole(media []CoreMediaCapability) (string, bool) {
	blob := RuntimeContract{ID: "fes.media.blob", Major: 1}
	legacy := false
	for _, cap := range media {
		if cap.Role == CassetteRole && (cap.Format == "zx81-p" || cap.Format == "zx80-o") && cap.Interface == Zx81TapeInterface() {
			return CassetteRole, true
		}
		if cap.Role == "blob" && cap.Interface == blob {
			legacy = true
		}
	}
	if legacy {
		return "blob", true
	}
	return "", false
}

// AdmitDiskMediaName accepts only DOS-order .dsk/.do basenames. ProDOS-order
// .po and nibble .nib images are different formats and are refused.
func AdmitDiskMediaName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".dsk", ".do":
		return true
	default:
		return false
	}
}

// AdmitSpectrumTapeName accepts a ZX Spectrum .tzx, .tap, .pzx or .csw
// basename.
func AdmitSpectrumTapeName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	return spectrumtapes.Admit(name)
}

// AdmitSpectrumSnapshotName accepts a Spectrum .z80, .sna or .szx snapshot basename.
func AdmitSpectrumSnapshotName(name string) bool {
	if name == "" || strings.ContainsAny(name, "/\\") || name != filepath.Base(name) {
		return false
	}
	return spectrumsnapshots.Admit(name)
}

// AdmitSpectrumCassetteName accepts a Spectrum tape image or a .z80, .sna or .szx
// snapshot basename; the active package decides whether it runs snapshots.
func AdmitSpectrumCassetteName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	return spectrumtapes.Admit(name) || spectrumsnapshots.Admit(name)
}

// AdmitSpectrumDiskName accepts a TR-DOS .trd or .scl, or +3 .dsk, basename.
// A .dsk is also an Apple II disk name; the active package decides which.
func AdmitSpectrumDiskName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	return spectrumdisks.Admit(name)
}

// AdmitSpectrumDiskSize reports whether a Spectrum disk image may be converted.
func AdmitSpectrumDiskSize(size int64) bool {
	return size >= 1 && size <= SpectrumDiskImageMaxBytes
}

// AdmitSpectrumTapeSize reports whether a Spectrum tape image may be
// converted; the converted stream must then fit the unit.
func AdmitSpectrumTapeSize(size int64) bool {
	return spectrumtapes.AdmitSize(size)
}

// AdmitZx81TapeSize reports whether a .p image fits the ZX81 tape unit.
func AdmitZx81TapeSize(size int64) bool {
	return size >= Zx81TapeMinBytes && size <= Zx81TapeMaxBytes
}

// A C64 TAP is a pulse stream. It never uses the Spectrum TAP converter.
func AdmitC64TapeName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\") && strings.EqualFold(filepath.Ext(name), ".tap")
}

func AdmitC64TapeSize(size int64) bool {
	return size >= C64TapeMinBytes && size <= C64TapeMaxBytes
}

// ValidC64Tape checks every extended pulse before a live insert or a launch.
// The size in the header excludes the header itself.
func ValidC64Tape(data []byte) bool {
	if !AdmitC64TapeSize(int64(len(data))) || string(data[:12]) != "C64-TAPE-RAW" ||
		data[12] > 1 || data[13] != 0 || data[14] > 3 || data[15] != 0 ||
		binary.LittleEndian.Uint32(data[16:]) != uint32(len(data)-20) {
		return false
	}
	if data[12] == 1 {
		for at := 20; at < len(data); at++ {
			if data[at] == 0 {
				if at+4 > len(data) || data[at+1]|data[at+2]|data[at+3] == 0 {
					return false
				}
				at += 3
			}
		}
	}
	return true
}

func C64TapeRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "insert a C64 .tap image (version 0 or 1, up to 16 MiB)", Phase: "request"}
}

// AdmitC64DiskName accepts a Commodore D64 basename.
func AdmitC64DiskName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	return strings.ToLower(filepath.Ext(name)) == ".d64"
}

// AdmitAtariStFloppyName accepts a raw Atari ST .st basename.
func AdmitAtariStFloppyName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	return strings.ToLower(filepath.Ext(name)) == ".st"
}

// AdmitPcxtFloppyName accepts raw PC floppy image basenames.
func AdmitPcxtFloppyName(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name != filepath.Base(name) {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".img", ".ima":
		return true
	default:
		return false
	}
}

// AdmitComputerDiskName accepts a supported home-computer disk image name.
func AdmitComputerDiskName(name string) bool {
	return AdmitDiskMediaName(name) || AdmitC64DiskName(name) || AdmitAtariStFloppyName(name) || AdmitPcxtFloppyName(name)
}

// AdmitLiveMediaName accepts the names of every live media form: ZX81 tapes,
// home-computer disks, Spectrum cassettes and snapshots, TR-DOS disks, and PC
// and Amiga floppies.
// The active package then chooses the exact contract.
func AdmitLiveMediaName(name string) bool {
	return AdmitTapeMediaName(name) || AdmitComputerDiskName(name) || AdmitSpectrumCassetteName(name) ||
		AdmitSpectrumDiskName(name) || AdmitAtapiCdName(name) ||
		AdmitPcFloppyName(name, PcDisks) || AdmitPcFloppyName(name, AmigaDisks)
}

// MediaUnitBinding names one unit of the already active target package
// generation. Target and TargetID are host-only bindings.
type MediaUnitBinding struct {
	PackageID  string
	Generation uint64
	Unit       uint8
	Target     string
	TargetID   string
}

func (b MediaUnitBinding) Valid() bool {
	return ValidateDigest(b.PackageID) == nil && b.Generation != 0 && b.Unit < uint8(generated.FesComputerMediaUnitCount)
}

// Matches requires the exact active, error-free generation and an observed
// unit whose interface is active.
func (b MediaUnitBinding) Matches(s Status) bool {
	if !b.Valid() || s.State != StateActive || !s.Development || s.Recovery != "" || s.LastError != nil ||
		s.CorePackage == nil || s.CorePackage.PackageID != b.PackageID || s.CorePackage.Generation != b.Generation {
		return false
	}
	// The fixed hard disk takes no live insert, eject or save; Stop saves it.
	unit, ok := MediaUnit(s.CorePackage, b.Unit)
	return ok && unit.Interface != AtaDiskInterface()
}

// AcceptsSize checks the exact byte count against the observed unit limits.
func (b MediaUnitBinding) AcceptsSize(s Status, size int64) bool {
	if !b.Matches(s) {
		return false
	}
	unit, _ := MediaUnit(s.CorePackage, b.Unit)
	if size == TrackImageBytes && LiveFloppyDisks(s.CorePackage, unit) == AmigaDisks {
		return true
	}
	if unit.Interface == AtariStFloppyInterface() {
		return AtariStDriveTakes(s.CorePackage, unit, size)
	}
	return size >= int64(unit.MinBytes) && size <= int64(unit.MaxBytes)
}

func (b MediaUnitBinding) SetHeaders(h http.Header) {
	DevelopmentMediaBinding{PackageID: b.PackageID, Generation: b.Generation, Target: b.Target, TargetID: b.TargetID}.SetHeaders(h)
	h.Set(MediaUnitHeader, strconv.FormatUint(uint64(b.Unit), 10))
}

// MediaUnitHeaders parses the exact binding headers of a target media request.
func MediaUnitHeaders(h http.Header) (MediaUnitBinding, bool) {
	base, ok := DevelopmentMediaHeaders(h)
	units := h.Values(MediaUnitHeader)
	if !ok || len(units) != 1 {
		return MediaUnitBinding{}, false
	}
	unit, err := strconv.ParseUint(units[0], 10, 8)
	b := MediaUnitBinding{PackageID: base.PackageID, Generation: base.Generation, Unit: uint8(unit), Target: base.Target, TargetID: base.TargetID}
	return b, err == nil && strconv.FormatUint(unit, 10) == units[0] && b.Valid()
}

func MediaUnitRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "media unit delivery requires an exact-size image for a declared unit and a package generation", Phase: "request"}
}

func MediaUnitIdentityError() *APIError {
	return &APIError{Code: CodeBusy, Message: "media unit delivery requires the current active computer package generation with that unit", Phase: "admission"}
}

// DiskMediaRequestError is the live-media refusal for home-computer disks.
func DiskMediaRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "live disk media requires .dsk/.do (143360 bytes), .d64 (174848 bytes), .img/.ima (368640 bytes), or raw .st (720 KiB, or a declared 80..82-track, 1..2-head, 9..10-sector layout)", Phase: "request"}
}

// CassetteMediaRequestError is the live-media refusal for Spectrum tapes.
func CassetteMediaRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "live cassette media requires a .tzx, .tap, .pzx or .csw image of at most 32 MiB, or a .z80, .sna or .szx snapshot", Phase: "request"}
}

// CassetteConversionError reports a Spectrum tape image the host could not
// convert to the unit's PZX stream.
func CassetteConversionError(err error) *APIError {
	return &APIError{Code: CodeBadRequest, Message: "Spectrum tape image: " + err.Error(), Phase: "request"}
}

// SpectrumDiskRequestError is the live-media refusal for Spectrum disks.
func SpectrumDiskRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "live Spectrum disk media requires a .trd or .scl image on a package with a TR-DOS drive, or a .dsk image on one with a +3 drive, of at most 1 MiB", Phase: "request"}
}

// SpectrumDiskConversionError reports a disk image the host could not
// convert to the unit's raw track image.
func SpectrumDiskConversionError(err error) *APIError {
	return &APIError{Code: CodeBadRequest, Message: "Spectrum disk image: " + err.Error(), Phase: "request"}
}

// SnapshotConversionError reports a Spectrum snapshot the host could not
// convert to a restore stream, or one the active package does not run.
func SnapshotConversionError(err error) *APIError {
	return &APIError{Code: CodeBadRequest, Message: "Spectrum snapshot: " + err.Error(), Phase: "request"}
}
