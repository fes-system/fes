package protocol

import "github.com/fes-system/fes/sources/software/corepackage"

// DescriptorMediaWrite requires the base unit and its write companion together.
func DescriptorMediaWrite(d corepackage.Descriptor, medium RuntimeContract) bool {
	if !ComputerMediaABI(d.ABI.ID, d.ABI.Major, d.ABI.Minor) {
		return false
	}
	switch medium {
	case C64DiskInterface():
		return corepackage.DeclaresWritableC64Disk(d)
	case AtariStFloppyInterface():
		return corepackage.DeclaresWritableAtariStFloppy(d)
	case PcxtFloppyInterface():
		return d.ABI.Minor >= ComputerExtendedMinor && corepackage.DeclaresWritablePcxtFloppy(d)
	}
	return false
}

// CoreMediaSaves reports whether what the computer writes to this media role
// is kept: a writable floppy, or the pc386 hard disk, whose changes are kept
// per game. Every other unit only reads its medium. A ZX81 SAVE makes a new
// cassette and leaves the one in the drive unchanged, so its cassette does
// not save either.
func CoreMediaSaves(d corepackage.Descriptor, c CoreMediaCapability) bool {
	if c.Interface == AtaDiskInterface() {
		return c.Role == HardDiskRole && DeclaresAtaDisk(d)
	}
	return DescriptorMediaWrite(d, c.Interface)
}
