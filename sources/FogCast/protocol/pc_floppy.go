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
// reads Amiga disks in both drives and no PC disk, and with the optional
// fes.media.pc-floppy-tracks 1.0 images of raw tracks too. A writable disk's saved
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
	// PcFloppyTracksInterfaceID is the optional interface of Amiga drives that
	// also take an image of raw tracks (internal/amigatracks), which holds a
	// copy-protected disk. The drives still report the size of an ADF alone.
	PcFloppyTracksInterfaceID = "fes.media.pc-floppy-tracks"
	// TrackImageBytes is such an image: 84 cylinders, 2 heads and 16 KiB for
	// each track.
	TrackImageBytes = int64(84 * 2 * 16 * 1024)
	// IpfMaxBytes bounds an IPF file, which the host turns into an image of raw
	// tracks when it is imported.
	IpfMaxBytes = int64(16 << 20)
	// FloppyImageHeader carries one launch disk: unit, digest and, for a
	// write-protected disk, "wp", as "1:<sha256>" or "2:<sha256>:wp".
	FloppyImageHeader = "X-FogCast-Floppy-Image"
	// MediaWriteProtectHeader marks a live pc386 floppy insert write-protected.
	MediaWriteProtectHeader = "X-FogCast-Media-Write-Protect"
)

// PcFloppyFormat is one admitted image size, its geometry and the drives that
// read it: A: and B: of a PC, or both drives of an Amiga (Adf, and Tracks
// with fes.media.pc-floppy-tracks).
// scripts/consistency.py checks this table against the runtime's.
type PcFloppyFormat struct {
	Bytes                       int64
	Cylinders, Heads, Sectors   int
	DriveA, DriveB, Adf, Tracks bool
}

// FloppyDisks says which disks a machine's floppy drives take.
type FloppyDisks uint8

const (
	// PcDisks are the disks of a PC, each for drive A: or B:.
	PcDisks FloppyDisks = iota
	// AdfDisks are Amiga disks as ADF images.
	AdfDisks
	// AmigaDisks are ADF images and images of raw tracks, which an IPF file
	// becomes.
	AmigaDisks
)

// Amiga reports drives of an Amiga.
func (d FloppyDisks) Amiga() bool { return d != PcDisks }

var pcFloppyFormats = []PcFloppyFormat{
	{163840, 40, 1, 8, false, true, false, false},
	{184320, 40, 1, 9, false, true, false, false},
	{327680, 40, 2, 8, false, true, false, false},
	{368640, 40, 2, 9, false, true, false, false},
	{737280, 80, 2, 9, true, false, false, false},
	{901120, 80, 2, 11, false, false, true, false},
	{1228800, 80, 2, 15, false, true, false, false},
	{1474560, 80, 2, 18, true, false, false, false},
	{1720320, 80, 2, 21, true, false, false, false},
	{2752512, 84, 2, 32, false, false, false, true},
	{2949120, 80, 2, 36, false, false, false, false},
}

func PcFloppyInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaPcFloppyID, Major: generated.FesComputerInterfaceMediaPcFloppyMajor, Minor: generated.FesComputerInterfaceMediaPcFloppyMinor}
}

// DeclaresPcFloppy reports a fes.computer 1.1 descriptor with drives A: and B:.
func DeclaresPcFloppy(descriptor corepackage.Descriptor) bool {
	return descriptor.ABI.ID == ComputerABIID && descriptor.ABI.Major == 1 && descriptor.ABI.Minor == 1 &&
		declaresRequired(descriptor, PcFloppyInterface())
}

// DeclaredFloppyDisks returns the disks that a package's floppy drives take.
func DeclaredFloppyDisks(descriptor corepackage.Descriptor) FloppyDisks {
	if !DeclaresPcFloppy(descriptor) || !declaresRequired(descriptor, RuntimeContract{ID: PcFloppyAdfInterfaceID, Major: 1}) {
		return PcDisks
	}
	if slices.ContainsFunc(descriptor.Interfaces, func(i corepackage.Interface) bool {
		return i.ID == PcFloppyTracksInterfaceID && i.Major == 1 && i.Minor == 0
	}) {
		return AmigaDisks
	}
	return AdfDisks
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
	return PcFloppyDriveReads(unit, size, PcDisks) || PcFloppyDriveReads(unit, size, AmigaDisks)
}

// PcFloppyDriveReads reports a size this machine's drive reads.
func PcFloppyDriveReads(unit uint8, size int64, disks FloppyDisks) bool {
	f, ok := PcFloppyFormatFor(size)
	switch {
	case !ok:
		return false
	case disks.Amiga():
		return PcFloppyUnit(unit) && (f.Adf || f.Tracks && disks == AmigaDisks)
	}
	return unit == PcFloppyUnitA && f.DriveA || unit == PcFloppyUnitB && f.DriveB
}

// PcFloppyLimits are the image sizes a machine's drives take.
func PcFloppyLimits(disks FloppyDisks) (minimum, maximum int64) {
	switch disks {
	case AdfDisks:
		return AdfBytes, AdfBytes
	case AmigaDisks:
		return AdfBytes, TrackImageBytes
	}
	return PcFloppyMinBytes, PcFloppyMaxBytes
}

// FloppyDisks returns the disks that a floppy drive's declared limits stand for.
func (c CoreMediaCapability) FloppyDisks() FloppyDisks {
	switch c.MaxBytes {
	case AdfBytes:
		return AdfDisks
	case TrackImageBytes:
		return AmigaDisks
	}
	return PcDisks
}

// pcFloppyUnitAdf reports a live drive that holds Amiga disks. Its limits are
// an ADF's even if it takes raw tracks as well, so older software can still
// use the drive.
func pcFloppyUnitAdf(u MediaUnitStatus) bool {
	return u.Interface == PcFloppyInterface() && int64(u.MinBytes) == AdfBytes && int64(u.MaxBytes) == AdfBytes
}

// LiveFloppyDisks returns the disks that a running machine's drive u takes.
func LiveFloppyDisks(p *CorePackageStatus, u MediaUnitStatus) FloppyDisks {
	switch {
	case !pcFloppyUnitAdf(u):
		return PcDisks
	case activeInterface(p, RuntimeContract{ID: PcFloppyTracksInterfaceID, Major: 1}):
		return AmigaDisks
	}
	return AdfDisks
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
func PcFloppyExtensions(disks FloppyDisks) []string {
	switch disks {
	case AdfDisks:
		return []string{".adf"}
	case AmigaDisks:
		return []string{".adf", ipfExtension}
	}
	return []string{".img", ".ima", ".vfd"}
}

const ipfExtension = ".ipf"

// AdmitPcFloppyName accepts a floppy image's file name for one machine.
func AdmitPcFloppyName(name string, disks FloppyDisks) bool {
	return name != "" && !strings.ContainsAny(name, `/\`) &&
		slices.Contains(PcFloppyExtensions(disks), strings.ToLower(filepath.Ext(name)))
}

// AdmitPcFloppyFile accepts a file for a drive of one machine by its name and
// size. An IPF file may have any size: the host makes the image from it.
func AdmitPcFloppyFile(unit uint8, name string, size int64, disks FloppyDisks) bool {
	if !AdmitPcFloppyName(name, disks) {
		return false
	}
	if strings.EqualFold(filepath.Ext(name), ipfExtension) {
		return PcFloppyUnit(unit) && size > 0 && size <= IpfMaxBytes
	}
	return size != TrackImageBytes && PcFloppyDriveReads(unit, size, disks)
}

// ImportedAs reports whether a file of size bytes can be the stored medium:
// the same bytes, or the raw tracks that the host made from an IPF file.
func ImportedAs(size, stored int64) bool {
	return stored == size || stored == TrackImageBytes && size <= IpfMaxBytes
}

// PcFloppyUnit reports unit 1 or 2.
func PcFloppyUnit(unit uint8) bool { return unit == PcFloppyUnitA || unit == PcFloppyUnitB }

// PcFloppyDriveName is "A:" or "B:", or "DF0:" or "DF1:" on an Amiga.
func PcFloppyDriveName(unit uint8, disks FloppyDisks) string {
	if disks.Amiga() {
		return "DF" + strconv.Itoa(int(unit-PcFloppyUnitA)) + ":"
	}
	if unit == PcFloppyUnitB {
		return "B:"
	}
	return "A:"
}

// PcFloppySizeError refuses an image the chosen drive cannot read, naming
// the drive it needs.
func PcFloppySizeError(unit uint8, size int64, disks FloppyDisks) *APIError {
	switch {
	case disks == AmigaDisks:
		return &APIError{Code: CodeBadRequest, Message: "an Amiga floppy image must be an IPF file or an ADF of 901120 bytes exactly", Phase: "admission"}
	case size == TrackImageBytes:
		return &APIError{Code: CodeBadRequest, Message: "this core cannot read a disk made from an IPF file; update the core", Phase: "admission"}
	case disks == AdfDisks:
		return &APIError{Code: CodeBadRequest, Message: "an Amiga floppy image must be an ADF of 901120 bytes exactly", Phase: "admission"}
	}
	message := "a PC floppy image must be 160K, 180K, 320K, 360K, 720K, 1.2M, 1.44M or 1.68M exactly"
	if drive, ok := PcFloppyDrive(size); ok && drive != unit {
		message = fmt.Sprintf("drive %s cannot read this disk; put it in %s", PcFloppyDriveName(unit, PcDisks), PcFloppyDriveName(drive, PcDisks))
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
