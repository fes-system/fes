package protocol

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

// fes.media.pc-floppy 1.0: pc386's drive A: (unit 1, 3.5" 1.44M) and B:
// (unit 2, 5.25" 1.2M). A raw image's exact size names its format; no PC size
// fits both drives. A machine that also declares fes.media.pc-floppy-adf 1.0
// reads Amiga disks in both drives and no PC disk. A writable disk's saved
// image is keyed by core, game, base digest and PcFloppyRecordUnit, whichever
// drive holds it.
const (
	// FloppyRole is the library media role of a raw PC floppy image.
	FloppyRole         = "floppy"
	PcFloppyUnitA      = uint8(generated.FesComputerPcFloppyUnitA)
	PcFloppyUnitB      = uint8(generated.FesComputerPcFloppyUnitB)
	PcFloppyMinBytes   = int64(generated.FesComputerPcFloppyMinBytes)
	PcFloppyMaxBytes   = int64(generated.FesComputerPcFloppyMaxBytes)
	PcFloppyRecordUnit = uint8(1)
	// PcFloppyAdfInterfaceID names the drives' disks as ADF images. It has no
	// capability bit: the package declares it.
	PcFloppyAdfInterfaceID = "fes.media.pc-floppy-adf"
	// AdfBytes is an Amiga double-density disk: 80 cylinders, 2 heads, 11 sectors.
	AdfBytes = int64(901120)
	// FloppyImageHeader carries one launch disk: unit, digest and, for a
	// write-protected disk, "wp", as "1:<sha256>" or "2:<sha256>:wp".
	FloppyImageHeader = "X-FogCast-Floppy-Image"
	// MediaWriteProtectHeader marks a live pc386 floppy insert write-protected.
	MediaWriteProtectHeader = "X-FogCast-Media-Write-Protect"
)

// PcFloppyFormat is one admitted image size, its geometry and the drives that
// read it: A: and B: of a PC, or both drives of an Amiga (Adf).
// scripts/consistency.py checks this table against the runtime's.
type PcFloppyFormat struct {
	Bytes                     int64
	Cylinders, Heads, Sectors int
	DriveA, DriveB, Adf       bool
}

var pcFloppyFormats = []PcFloppyFormat{
	{163840, 40, 1, 8, false, true, false},
	{184320, 40, 1, 9, false, true, false},
	{327680, 40, 2, 8, false, true, false},
	{368640, 40, 2, 9, false, true, false},
	{737280, 80, 2, 9, true, false, false},
	{901120, 80, 2, 11, false, false, true},
	{1228800, 80, 2, 15, false, true, false},
	{1474560, 80, 2, 18, true, false, false},
	{1720320, 80, 2, 21, true, false, false},
	{2949120, 80, 2, 36, false, false, false},
}

func PcFloppyInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaPcFloppyID, Major: generated.FesComputerInterfaceMediaPcFloppyMajor, Minor: generated.FesComputerInterfaceMediaPcFloppyMinor}
}

// DeclaresPcFloppy reports a fes.computer 1.1 descriptor with drives A: and B:.
func DeclaresPcFloppy(descriptor corepackage.Descriptor) bool {
	return descriptor.ABI.ID == ComputerABIID && descriptor.ABI.Major == 1 && descriptor.ABI.Minor == 1 &&
		declaresRequired(descriptor, PcFloppyInterface())
}

// DeclaresPcFloppyAdf reports drives that hold Amiga disks.
func DeclaresPcFloppyAdf(descriptor corepackage.Descriptor) bool {
	return DeclaresPcFloppy(descriptor) &&
		declaresRequired(descriptor, RuntimeContract{ID: PcFloppyAdfInterfaceID, Major: 1})
}

// PcFloppyFormatFor returns the format of an image of size bytes.
func PcFloppyFormatFor(size int64) (PcFloppyFormat, bool) {
	for _, f := range pcFloppyFormats {
		if f.Bytes == size {
			return f, true
		}
	}
	return PcFloppyFormat{}, false
}

// AdmitPcFloppySize reports an image size some machine's drive reads.
func AdmitPcFloppySize(size int64) bool {
	return PcFloppyUnitTakes(PcFloppyUnitA, size) || PcFloppyUnitTakes(PcFloppyUnitB, size)
}

// PcFloppyUnitTakes reports a size that some machine reads in this drive.
// PcFloppyDriveReads answers for one machine.
func PcFloppyUnitTakes(unit uint8, size int64) bool {
	return PcFloppyDriveReads(unit, size, false) || PcFloppyDriveReads(unit, size, true)
}

// PcFloppyDriveReads reports a size this machine's drive reads. adf is
// whether the machine's drives hold Amiga disks.
func PcFloppyDriveReads(unit uint8, size int64, adf bool) bool {
	f, ok := PcFloppyFormatFor(size)
	if !ok || !PcFloppyUnit(unit) || adf {
		return ok && PcFloppyUnit(unit) && f.Adf
	}
	return unit == PcFloppyUnitA && f.DriveA || unit == PcFloppyUnitB && f.DriveB
}

// PcFloppyLimits are the image sizes a machine's drives report.
func PcFloppyLimits(adf bool) (minimum, maximum int64) {
	if adf {
		return AdfBytes, AdfBytes
	}
	return PcFloppyMinBytes, PcFloppyMaxBytes
}

// PcFloppyUnitAdf reports a live drive that holds Amiga disks.
func PcFloppyUnitAdf(u MediaUnitStatus) bool {
	return u.Interface == PcFloppyInterface() && int64(u.MinBytes) == AdfBytes && int64(u.MaxBytes) == AdfBytes
}

// AdmitStagedDiskImageSize reports a size the disk-image store holds: a hard
// disk (AtaDiskLargeMaxBytes at most), a PC floppy, or an ATAPI CD-ROM image
// (up to 900 MiB). Each launch path checks its own package's and role's bounds after.
func AdmitStagedDiskImageSize(size int64) bool {
	return AdmitAtaDiskSizeFor(size, AtaDiskLargeMaxBytes) || AdmitPcFloppySize(size) || AdmitAtapiCdSize(size)
}

// PcFloppyDrive is the one PC drive that reads an image of size bytes.
func PcFloppyDrive(size int64) (uint8, bool) {
	f, ok := PcFloppyFormatFor(size)
	switch {
	case ok && f.DriveA:
		return PcFloppyUnitA, true
	case ok && f.DriveB:
		return PcFloppyUnitB, true
	}
	return 0, false
}

// PcFloppyExtensions are the image names a machine's drives take.
func PcFloppyExtensions(adf bool) []string {
	if adf {
		return []string{".adf"}
	}
	return []string{".img", ".ima", ".vfd"}
}

// AdmitPcFloppyName accepts a floppy image's file name for one machine.
func AdmitPcFloppyName(name string, adf bool) bool {
	return name != "" && !strings.ContainsAny(name, `/\`) &&
		slices.Contains(PcFloppyExtensions(adf), strings.ToLower(filepath.Ext(name)))
}

// PcFloppyUnit reports unit 1 or 2.
func PcFloppyUnit(unit uint8) bool { return unit == PcFloppyUnitA || unit == PcFloppyUnitB }

// PcFloppyDriveName is "A:" or "B:", or "DF0:" or "DF1:" on an Amiga.
func PcFloppyDriveName(unit uint8, adf bool) string {
	if adf {
		return "DF" + strconv.Itoa(int(unit-PcFloppyUnitA)) + ":"
	}
	if unit == PcFloppyUnitB {
		return "B:"
	}
	return "A:"
}

// PcFloppySizeError refuses an image the chosen drive cannot read, naming
// the drive it needs.
func PcFloppySizeError(unit uint8, size int64, adf bool) *APIError {
	if adf {
		return &APIError{Code: CodeBadRequest, Message: "an Amiga floppy image must be an ADF of 901120 bytes exactly", Phase: "admission"}
	}
	message := "a PC floppy image must be 160K, 180K, 320K, 360K, 720K, 1.2M, 1.44M or 1.68M exactly"
	if drive, ok := PcFloppyDrive(size); ok && drive != unit {
		message = fmt.Sprintf("drive %s cannot read this disk; put it in %s", PcFloppyDriveName(unit, false), PcFloppyDriveName(drive, false))
	} else if f, known := PcFloppyFormatFor(size); known && !f.DriveA && !f.DriveB {
		message = "neither drive reads a 2.88M disk"
	}
	return &APIError{Code: CodeBadRequest, Message: message, Phase: "admission"}
}

// StagedFloppy names a launch disk the kit holds by digest, the drive it
// goes in and whether the guest may write it. Size is the staged file's.
type StagedFloppy struct {
	Unit           uint8  `json:"unit"`
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size"`
	WriteProtected bool   `json:"write_protected"`
}

func (f StagedFloppy) Valid() bool {
	return ValidateDigest(f.SHA256) == nil && PcFloppyUnitTakes(f.Unit, f.Size)
}

func (f StagedFloppy) header() string {
	value := strconv.Itoa(int(f.Unit)) + ":" + f.SHA256
	if f.WriteProtected {
		value += ":wp"
	}
	return value
}

func parseFloppyHeader(value string) (StagedFloppy, bool) {
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 || (len(parts) == 3 && parts[2] != "wp") ||
		(parts[0] != "1" && parts[0] != "2") || ValidateDigest(parts[1]) != nil {
		return StagedFloppy{}, false
	}
	return StagedFloppy{Unit: uint8(parts[0][0] - '0'), SHA256: parts[1], WriteProtected: len(parts) == 3}, true
}
