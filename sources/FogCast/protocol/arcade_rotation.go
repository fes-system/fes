package protocol

import "github.com/fes-system/fes/sources/software/corepackage"

// ArcadeRotationInterfaceID lets each arcade game override the core’s orientation.
const ArcadeRotationInterfaceID = "fes.arcade.rotation"

// DeclaresArcadeRotation reports whether a core leaves its picture's turn to
// each game's MRA (libmister-runtime de25_core_contract.hpp).
func DeclaresArcadeRotation(d corepackage.Descriptor) bool {
	for _, i := range d.Interfaces {
		if i.ID == ArcadeRotationInterfaceID {
			return i.Required && i.Major == 1 && i.Minor == 0
		}
	}
	return false
}
