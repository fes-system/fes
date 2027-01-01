package corepackage

// Geometry is an opt-in extension of the raw ST image contract. Its physical
// shape is determined by length; compressed and flux images are not admitted.
const AtariStGeometryInterfaceID = "fes.media.atari-st-floppy-geometry"
const AtariStGeometryMinBytes = 80 * 1 * 9 * 512
const AtariStGeometryMaxBytes = 82 * 2 * 10 * 512

type AtariStGeometry struct{ Tracks, Heads, Sectors int }

func AtariStGeometryForSize(size int64) (AtariStGeometry, bool) {
	for tracks := 80; tracks <= 82; tracks++ {
		for heads := 1; heads <= 2; heads++ {
			for sectors := 9; sectors <= 10; sectors++ {
				if size == int64(tracks*heads*sectors*512) {
					return AtariStGeometry{tracks, heads, sectors}, true
				}
			}
		}
	}
	return AtariStGeometry{}, false
}

func DeclaresAtariStGeometry(d Descriptor) bool {
	if !SupportedComputerABI(d.ABI) {
		return false
	}
	for _, i := range d.Interfaces {
		if i.ID == AtariStGeometryInterfaceID && i.Major == 1 && i.Minor == 0 && i.Required {
			return true
		}
	}
	return false
}

// AdmitsAtariStSize reports whether a package takes a raw ST image of size
// bytes: 720 KiB, or with the geometry extension any of the twelve layouts.
// The size alone gives the layout. A boot sector need not name it: games that
// load by themselves keep what they like there.
func AdmitsAtariStSize(size int64, extended bool) bool {
	_, ok := AtariStGeometryForSize(size)
	return size == InitialMediaBytes || extended && ok
}
