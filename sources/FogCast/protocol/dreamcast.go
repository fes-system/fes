package protocol

import (
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/dreamcast"
)

const (
	DreamcastPlatform    System = "dc"
	DreamcastCore               = "fes.dreamcast"
	DreamcastProfile            = "de25-linux-dreamcast-v1"
	DreamcastImageHeader        = "X-FogCast-Dreamcast-Image"
)

// DeclaresDreamcast selects the allocated CPU HDMI package. The standalone
// scanout diagnostic shares its name but cannot present a library session.
func DeclaresDreamcast(d corepackage.Descriptor) bool {
	if d.Format != 2 || d.Target.ProgrammingProfile != DreamcastProfile ||
		d.Target.Platform != "de25_nano" || d.Core.ID != DreamcastCore || d.Core.System != "dc" ||
		d.ABI != (corepackage.Contract{ID: "fes.application", Major: 1}) {
		return false
	}
	required := []RuntimeContract{
		{ID: "fes.video.fixed-720p60", Major: 1},
		{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		{ID: "fes.gamepad.ports", Major: 1},
		{ID: "fes.memory.hps-ddr", Major: 1},
		{ID: "fes.fabric.de25-hps-window", Major: 1},
		{ID: "fes.video.session-display", Major: 1},
	}
	for _, i := range required {
		if !declaresRequired(d, i) {
			return false
		}
	}
	for _, i := range d.Interfaces {
		if i.ID == "fes.capture.de25-native" && i.Major == 1 && i.Minor == 0 && !i.Required {
			return len(d.Interfaces) == len(required)+1
		}
	}
	return false
}

// A Dreamcast image binds the private firmware and all read-only tracks at
// once. The receiver obtains its size from the opened file.
func AdmitDreamcastSize(n int64) bool {
	return n >= dreamcast.HeaderSize+dreamcast.BIOSSize+dreamcast.FlashSize && n <= dreamcast.MaxImageBytes && n%512 == 0
}
