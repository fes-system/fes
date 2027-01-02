package fogcast

import (
	"crypto/sha256"
	"fmt"
	"io"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func initialC64Disk(d corepackage.Descriptor, media *coreEntryMedia) bool {
	return d.Format == 3 && media.unit != nil && *media.unit == protocol.C64DiskUnit && corepackage.DeclaresWritableC64Disk(d)
}

func initialSTDisk(d corepackage.Descriptor, media *coreEntryMedia) bool {
	return d.Format == 3 && media.unit != nil && *media.unit == protocol.AtariStFloppyUnit && corepackage.DeclaresWritableAtariStFloppy(d)
}

func initialPcxtDisk(d corepackage.Descriptor, media *coreEntryMedia) bool {
	if media == nil || media.unit == nil || *media.unit != protocol.PcxtFloppyUnit {
		return false
	}
	return pcxtWritableFloppyPackage(d)
}

// pcxtStartDisk is the disk a PC/XT title starts with: its own, or, while
// it has none, the FreeDOS boot disk this host bundles. With an empty drive
// the BIOS has nothing to start. The default is derived at each launch and
// never saved as the title's choice, like bundled firmware; what the
// computer writes to it is kept for the title against the bundled image,
// and the PC/XT shelf lists it once it has changes (shelfEntry).
func (s *Service) pcxtStartDisk(d corepackage.Descriptor, entry catalog.CoreEntry) catalog.CoreEntry {
	if !pcxtWritableFloppyPackage(d) {
		return entry
	}
	return s.shelfEntry(ShelfDrivePcxt, entry)
}

// pcxtWritableFloppyPackage is a PC/XT package whose floppy keeps what is
// written to it: format 2 with its BIOS in the bitstream, or format 3 (DE25)
// with the BIOS uploaded as firmware.
func pcxtWritableFloppyPackage(d corepackage.Descriptor) bool {
	return (d.Format == 2 && d.ROM == nil || d.Format == 3 && d.ROM != nil && d.ROM.Role == "firmware") && len(d.ROMs) == 0 &&
		corepackage.DeclaresWritablePcxtFloppy(d)
}

func snapshotInitialPcxtDisk(gameID string, media *coreEntryMedia) (*corepackage.InitialMedia, error) {
	return snapshotFixedDisk(gameID, media, protocol.PcxtFloppyBytes, protocol.PcxtFloppyInterface())
}

func snapshotFixedDisk(gameID string, media *coreEntryMedia, size int64, iface protocol.RuntimeContract) (*corepackage.InitialMedia, error) {
	if media.size != size {
		return nil, protocol.DiskMediaRequestError()
	}
	data, err := io.ReadAll(io.LimitReader(media, media.size+1))
	if err != nil || int64(len(data)) != media.size || fmt.Sprintf("%x", sha256.Sum256(data)) != media.mediaID {
		return nil, protocol.DiskMediaRequestError()
	}
	return &corepackage.InitialMedia{InterfaceID: iface.ID, GameID: gameID, BaseMediaID: media.mediaID, Unit: *media.unit, Bytes: data}, nil
}

// Snapshot the selected immutable disk before any target mutation. The ROM
// envelope carries explicit library context; the runtime restores saved bytes
// and commits drive A before releasing execution.
func snapshotInitialSTDisk(d corepackage.Descriptor, gameID string, media *coreEntryMedia) (*corepackage.InitialMedia, error) {
	if !corepackage.AdmitsAtariStDisk(d, media.size) {
		return nil, protocol.DiskMediaRequestError()
	}
	data, err := io.ReadAll(io.LimitReader(media, media.size+1))
	if err != nil || int64(len(data)) != media.size || fmt.Sprintf("%x", sha256.Sum256(data)) != media.mediaID {
		return nil, protocol.DiskMediaRequestError()
	}
	return &corepackage.InitialMedia{GameID: gameID, BaseMediaID: media.mediaID, Unit: *media.unit, Bytes: data}, nil
}
