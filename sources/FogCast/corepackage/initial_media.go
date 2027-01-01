package corepackage

import (
	"errors"
	"regexp"

	"github.com/fes-system/fes/sources/software/corepackage/internal/generated"
)

// InitialMediaBytes is the legacy ST drive-A image size.
const InitialMediaBytes = 737280

var initialMediaGameID = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// InitialMedia transports the immutable library base disk with a ROM launch.
// The runtime restores any durable revision before releasing the new CPU.
// It carries no generation: the runtime assigns the new launch generation.
type InitialMedia struct {
	InterfaceID string
	GameID      string
	BaseMediaID string
	Unit        uint8
	Bytes       []byte
}

// StagedInitialMedia names a sealed source disk retained with the ROM input.
// It is private staging metadata, not a caller-selected runtime storage path.
type StagedInitialMedia struct {
	InterfaceID string
	GameID      string
	BaseMediaID string
	Unit        uint8
	Path        string
	Size        int64
}

type initialMediaReceipt struct {
	GameID      string `json:"game_id"`
	BaseMediaID string `json:"base_media_id"`
	Unit        uint8  `json:"unit"`
	Size        int64  `json:"size"`
}

func inspectInitialMedia(d Descriptor, media *InitialMedia) (*initialMediaReceipt, error) {
	if media == nil {
		return nil, nil
	}
	if len(media.GameID) > 256 || !initialMediaGameID.MatchString(media.GameID) || media.Unit != 0 || !hex64RE.MatchString(media.BaseMediaID) || romDigest(media.Bytes) != media.BaseMediaID {
		return nil, errors.New("initial disk requires exact immutable base bytes and library identity")
	}
	if DeclaresWritableC64Disk(d) {
		if d.Format != 3 || d.ROM == nil || d.ROM.Role != "firmware" || len(d.ROMs) != 0 ||
			(media.InterfaceID != "" && media.InterfaceID != generated.FesComputerInterfaceMediaC64DiskID) ||
			len(media.Bytes) != int(generated.FesComputerC64DiskBytes) {
			return nil, errors.New("initial C64 disk requires firmware and an exact 35-track D64")
		}
		media.InterfaceID = generated.FesComputerInterfaceMediaC64DiskID
	} else if DeclaresWritablePcxtFloppy(d) {
		// The DE25 PC/XT's start disk rides with its uploaded firmware. The
		// receiver learns the interface from the package, not the sender.
		if (media.InterfaceID != "" && media.InterfaceID != pcxtFloppyInterfaceID) || len(media.Bytes) != pcxtFloppyBytes {
			return nil, errors.New("initial disk requires an exact 360 KiB PC/XT base")
		}
		if err := ValidateWritablePcxtFirmwareDiskPackage(d); err != nil {
			return nil, err
		}
		media.InterfaceID = pcxtFloppyInterfaceID
	} else {
		if media.InterfaceID != "" || !AdmitsAtariStSize(int64(len(media.Bytes)), DeclaresAtariStGeometry(d)) {
			return nil, errors.New("initial disk requires exact immutable ST base bytes and library identity")
		}
		if err := ValidateWritableAtariStLibraryDiskPackage(d); err != nil {
			return nil, err
		}
	}
	return &initialMediaReceipt{GameID: media.GameID, BaseMediaID: media.BaseMediaID, Unit: media.Unit, Size: int64(len(media.Bytes))}, nil
}

// ValidateWritableAtariStLibraryDiskPackage checks the descriptor contract
// required to bind and persist a library drive-A disk.
func ValidateWritableAtariStLibraryDiskPackage(d Descriptor) error {
	if d.Format != 3 || d.ROM == nil || d.ROM.Role != "firmware" || !SupportedComputerABI(d.ABI) {
		return errors.New("initial disk requires a format-3 ST computer firmware package")
	}
	if !DeclaresWritableAtariStFloppy(d) {
		return errors.New("initial library disk requires the writable ST floppy contract")
	}
	return nil
}

const (
	atariStFloppyInterfaceID      = "fes.media.atari-st-floppy"
	atariStFloppyWriteInterfaceID = "fes.media.atari-st-floppy-write"
	pcxtFloppyInterfaceID         = "fes.media.pcxt-floppy"
	pcxtFloppyWriteInterfaceID    = "fes.media.pcxt-floppy-write"
	pcxtFloppyBytes               = 368640
)

// DeclaresAtariStFloppy reports a package that requires the ST floppy
// interface 1.0. The interface, not the core id, says which drive it has.
func DeclaresAtariStFloppy(d Descriptor) bool {
	return declaresRequired10(d, atariStFloppyInterfaceID)
}

// DeclaresWritableAtariStFloppy reports a package that requires the ST
// floppy and its write extension, both 1.0.
func DeclaresWritableAtariStFloppy(d Descriptor) bool {
	return declaresRequired10(d, atariStFloppyInterfaceID) && declaresRequired10(d, atariStFloppyWriteInterfaceID)
}

// DeclaresWritablePcxtFloppy reports a package that requires the PC/XT
// floppy and its write extension, both 1.0.
func DeclaresWritablePcxtFloppy(d Descriptor) bool {
	return declaresRequired10(d, pcxtFloppyInterfaceID) && declaresRequired10(d, pcxtFloppyWriteInterfaceID)
}

func c64Extension(d Descriptor, id string) bool {
	return SupportedComputerABI(d.ABI) && d.ABI.Minor >= int64(generated.FesComputerExtendedAbiMinor) &&
		declaresRequired10(d, generated.FesComputerInterfaceMediaC64DiskID) && declaresRequired10(d, id)
}

// DeclaresWritableC64Disk requires a unit-0 D64 and its write companion.
func DeclaresWritableC64Disk(d Descriptor) bool {
	return c64Extension(d, generated.FesComputerInterfaceMediaC64DiskWriteID)
}

// DeclaresC64Tape places a Datassette beside the unit-0 disk.
func DeclaresC64Tape(d Descriptor) bool {
	return c64Extension(d, generated.FesComputerInterfaceMediaC64TapeID)
}

func declaresRequired10(d Descriptor, id string) bool {
	for _, i := range d.Interfaces {
		if i.ID == id && i.Required && i.Major == 1 && i.Minor == 0 {
			return true
		}
	}
	return false
}

// ValidateWritablePcxtFirmwareDiskPackage checks the descriptor contract a
// format-3 PC/XT needs to start from a library disk beside its uploaded
// firmware: the writable PC/XT floppy pair.
func ValidateWritablePcxtFirmwareDiskPackage(d Descriptor) error {
	if d.Format != 3 || d.ROM == nil || d.ROM.Role != "firmware" || !SupportedComputerABI(d.ABI) {
		return errors.New("initial disk requires a format-3 PC/XT computer firmware package")
	}
	if !DeclaresWritablePcxtFloppy(d) {
		return errors.New("initial library disk requires the writable PC/XT floppy contract")
	}
	return nil
}

func stagedInitialMedia(media *InitialMedia, path string) *StagedInitialMedia {
	if media == nil {
		return nil
	}
	return &StagedInitialMedia{InterfaceID: media.InterfaceID, GameID: media.GameID, BaseMediaID: media.BaseMediaID, Unit: media.Unit, Path: path, Size: int64(len(media.Bytes))}
}
