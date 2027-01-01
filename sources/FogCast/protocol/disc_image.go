package protocol

import "github.com/fes-system/fes/sources/software/dreamcast"

// DiscSourceHeader names a staged game disc by the key its host derived from
// the disc's files. The kit finds a disc it already holds by that key, before
// anyone has read the whole disc for its digest.
const DiscSourceHeader = "X-FogCast-Disc-Source"

// StagedMediaHeader replaces a media stream's body with the size of the image
// the kit already holds under the stream's base media digest.
const StagedMediaHeader = "X-FogCast-Staged-Media"

// AdmitDiscImageSize reports a size a staged game disc may have. A Dreamcast
// disc is the largest.
func AdmitDiscImageSize(size int64) bool {
	return size > 0 && size <= dreamcast.MaxImageBytes
}
