package corepackage

import "slices"

// Geometry is an opt-in extension of the raw ST image contract. Its physical
// shape is determined by length; compressed and flux images are not admitted.
const AtariStGeometryInterfaceID = "fes.media.atari-st-floppy-geometry"
const AtariStGeometryMinBytes = 80 * 1 * 9 * 512
const AtariStGeometryMaxBytes = 82 * 2 * 10 * 512

// AtariStTracksInterfaceID is the optional interface of a drive that also takes
// an image of raw tracks (amigatracks), which holds a copy-protected disk.
// Nothing writes to one. The drive reports the limits of a sector image alone.
const AtariStTracksInterfaceID = "fes.media.atari-st-floppy-tracks"

// AtariStTrackImageBytes is such an image: 84 cylinders, 2 sides and 16 KiB for
// each track.
const AtariStTrackImageBytes = 84 * 2 * 16 * 1024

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

// DeclaresAtariStTracks reports a drive that takes raw tracks.
func DeclaresAtariStTracks(d Descriptor) bool {
	return DeclaresAtariStGeometry(d) && slices.ContainsFunc(d.Interfaces, func(i Interface) bool {
		return i.ID == AtariStTracksInterfaceID && i.Major == 1 && i.Minor == 0
	})
}

// AdmitsAtariStDisk reports whether the drive of a package takes a stored disk
// of size bytes: a sector image or one of raw tracks.
func AdmitsAtariStDisk(d Descriptor, size int64) bool {
	return AdmitsAtariStSize(size, DeclaresAtariStGeometry(d)) || size == AtariStTrackImageBytes && DeclaresAtariStTracks(d)
}

// AdmitsAtariStSize reports whether a package takes a raw ST image of size
// bytes: 720 KiB, or with the geometry extension any of the twelve layouts.
// The size alone gives the layout. A boot sector need not name it: games that
// load by themselves keep what they like there.
func AdmitsAtariStSize(size int64, extended bool) bool {
	_, ok := AtariStGeometryForSize(size)
	return size == InitialMediaBytes || extended && ok
}
