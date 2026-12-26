package protocol

import "github.com/fes-system/fes/sources/software/model3"

const (
	Model3Platform        System = "model3"
	Model3Core                   = "fes.model3"
	Model3LoaderInterface        = "fes.fabric.de25-model3-loader"
	Model3ImageHeader            = "X-FogCast-Model3-Image"
)

// AdmitModel3Size checks that a FESM3R1 stream fits inside DE25 Bank B and is
// 512-byte aligned.
func AdmitModel3Size(n int64) bool {
	return n >= model3.HeaderSize && n <= model3.MaxImageBytes && n%512 == 0
}
