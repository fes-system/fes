package protocol

import (
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/model3"
)

const (
	Model3Platform        System = "model3"
	Model3Core                   = "fes.model3"
	Model3Profile                = "de25-linux-computer-v1"
	Model3LoaderInterface        = "fes.fabric.de25-model3-loader"
	Model3ImageHeader            = "X-FogCast-Model3-Image"
)

// DeclaresModel3 reports whether a core descriptor is a DE25 Sega Model 3
// package carrying the required host loader contract.
func DeclaresModel3(d corepackage.Descriptor) bool {
	if (d.Format != 2 && d.Format != 6) ||
		d.Target.Platform != "de25_nano" ||
		d.Target.ProgrammingProfile != Model3Profile ||
		d.Core.ID != Model3Core ||
		d.ABI.ID != "fes.computer" || d.ABI.Major != 1 {
		return false
	}
	for _, req := range []RuntimeContract{
		{ID: Model3LoaderInterface, Major: 1},
		{ID: "fes.memory.hps-ddr", Major: 1},
		{ID: "fes.fabric.de25-hps-window", Major: 1},
	} {
		if !declaresRequired(d, req) {
			return false
		}
	}
	return true
}

// AdmitModel3Size checks that a FESM3R1 stream fits inside DE25 Bank B and is
// 512-byte aligned.
func AdmitModel3Size(n int64) bool {
	return n >= model3.HeaderSize && n <= model3.MaxImageBytes && n%512 == 0
}
