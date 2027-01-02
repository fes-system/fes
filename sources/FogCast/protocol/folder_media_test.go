package protocol

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func folderComputer(id string, media ...RuntimeContract) corepackage.Descriptor {
	d := corepackage.Descriptor{Core: corepackage.Core{ID: id}, ABI: corepackage.Contract{ID: ComputerABIID, Major: 1}}
	for _, m := range media {
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: m.ID, Major: int64(m.Major), Minor: int64(m.Minor), Required: true})
	}
	return d
}

func TestFolderMediaFollowTheCassetteContract(t *testing.T) {
	zx81 := folderComputer("example.zx81", Zx81TapeInterface())
	if tape, ok := FolderMediaFor(zx81, "P"); !ok || tape.Role != CassetteRole || tape.Unit == nil || *tape.Unit != Zx81TapeUnit {
		t.Fatalf("zx81 .p = %+v %v", tape, ok)
	}
	if _, ok := FolderMediaFor(zx81, "tap"); ok {
		t.Fatal("zx81 takes a Spectrum tape")
	}
	spectrum := folderComputer("example.spectrum", SpectrumTapeInterface())
	if tape, ok := FolderMediaFor(spectrum, "tzx"); !ok || *tape.Unit != SpectrumTapeUnit {
		t.Fatalf("spectrum .tzx = %+v %v", tape, ok)
	}
}

// A machine's first disk drive takes the disks of its games folder: the
// Atari ST's A:, the C64's drive 8. A hard disk is set up on the machine.
func TestFolderMediaTakeADiskInTheFirstDrive(t *testing.T) {
	st := folderComputer("example.st", AtariStFloppyInterface())
	if disk, ok := FolderMediaFor(st, "st"); !ok || disk.Role != DiskRole || disk.Unit == nil || *disk.Unit != AtariStFloppyUnit {
		t.Fatalf("st .st = %+v %v", disk, ok)
	}
	c64 := folderComputer("example.c64", C64DiskInterface(), C64TapeInterface())
	if disk, ok := FolderMediaFor(c64, "d64"); !ok || disk.Role != DiskRole || *disk.Unit != C64DiskUnit {
		t.Fatalf("c64 .d64 = %+v %v", disk, ok)
	}
	amiga := folderComputer("example.amiga", PcFloppyInterface(), RuntimeContract{ID: PcFloppyAdfInterfaceID, Major: 1}, AtaDiskInterface())
	amiga.ABI.Minor = 1
	if disk, ok := FolderMediaFor(amiga, "adf"); !ok || disk.Role != FloppyRole || disk.Unit == nil || *disk.Unit != PcFloppyUnitA {
		t.Fatalf("amiga .adf = %+v %v", disk, ok)
	}
	pc := folderComputer("example.pc", AtaDiskInterface(), PcFloppyInterface())
	pc.ABI.Minor = 1
	for _, c := range FolderMedia(pc) {
		t.Fatalf("a PC 386 disk starts from a games folder: %+v", c)
	}
}
