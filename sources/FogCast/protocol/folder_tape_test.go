package protocol

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestFolderTapesFollowTheCassetteContract(t *testing.T) {
	computer := func(id string, media ...RuntimeContract) corepackage.Descriptor {
		d := corepackage.Descriptor{Core: corepackage.Core{ID: id}, ABI: corepackage.Contract{ID: ComputerABIID, Major: 1}}
		for _, m := range media {
			d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: m.ID, Major: int64(m.Major), Minor: int64(m.Minor), Required: true})
		}
		return d
	}
	zx81 := computer("example.zx81", Zx81TapeInterface())
	if tape, ok := FolderTapeFor(zx81, "P"); !ok || tape.Role != CassetteRole || tape.Unit == nil || *tape.Unit != Zx81TapeUnit {
		t.Fatalf("zx81 .p = %+v %v", tape, ok)
	}
	if _, ok := FolderTapeFor(zx81, "tap"); ok {
		t.Fatal("zx81 takes a Spectrum tape")
	}
	spectrum := computer("example.spectrum", SpectrumTapeInterface())
	if tape, ok := FolderTapeFor(spectrum, "tzx"); !ok || *tape.Unit != SpectrumTapeUnit {
		t.Fatalf("spectrum .tzx = %+v %v", tape, ok)
	}
	if got := FolderTapes(computer("example.c64", C64DiskInterface())); len(got) != 0 {
		t.Fatalf("a disk machine has tapes %+v", got)
	}
}
