package fogcast

import (
	"crypto/sha1" // The public Kickstart lists name images by SHA-1.
	"encoding/hex"
	"io"
	"os"
	"slices"
	"strings"
)

// One Amiga BIOS folder holds the Kickstarts of several models, and most are
// 512 KiB: a file's size does not say which machine it starts. These are the
// known images each model starts with, in the order the host takes them.
var amigaKickstarts = map[string][]string{
	"fes.amiga":          {kickstart13, kickstart12},
	"fes.amiga-500plus":  {kickstart204, kickstart31A600},
	"fes.amiga-600":      {kickstart205, kickstart31A600},
	"fes.amiga-1200":     {kickstart31A1200, kickstart30A1200},
	"fes.amiga-1200-030": {kickstart31A1200, kickstart30A1200},
	"fes.amiga-4000":     {kickstart31A4000, kickstart30A4000},
}

const (
	kickstart12      = "11f9e62cf299f72184835b7b2a70a16333fc0d88" // 33.180, A500
	kickstart13      = "891e9a547772fe0c6c19b610baf8bc4ea7fcb785" // 34.5, A500
	kickstart204     = "c5839f5cb98a7a8947065c3ed2f14f5f42e334a1" // 37.175, A500+
	kickstart205     = "02843c4253bbd29aba535b0aa3bd9a85034ecde4" // 37.350, A600
	kickstart31A600  = "3b7f1493b27e212830f989f26ca76c02049f09ca" // 40.63, A500, A500+, A600
	kickstart30A1200 = "70033828182fffc7ed106e5373a8b89dda76faa5" // 39.106, A1200
	kickstart31A1200 = "e21545723fe8374e91342617604f1b3d703094f1" // 40.68, A1200
	kickstart30A4000 = "f0b4e9e29e12218c2d5bd7020e4e785297d91fd7" // 39.106, A4000
	kickstart31A4000 = "5fe04842d04a489720f0f4bb0e46948199406f49" // 40.68, A4000
	kickstart31CD32  = "3525be8887f79b5929e017b42380a79edfee542d" // 40.60, CD32
	extendedROMCD32  = "5bef3d628ce59cc02a66e6e4ae0da48f60e78f7f" // CD32 extended ROM
)

var otherAmigaROMs = []string{kickstart31CD32, extendedROMCD32}

// firmwareFilesFor orders paths, files of the firmware's size, for coreID's
// machine. For an Amiga its own Kickstarts come first, then files that are
// not known, and one known to be for another model is left out. Any other
// core keeps the order it is given.
func firmwareFilesFor(coreID string, paths []string) []string {
	model := strings.TrimSuffix(strings.TrimSuffix(coreID, "-ntsc"), "-fpu")
	own, ok := amigaKickstarts[model]
	if !ok {
		return paths
	}
	fits := make([][]string, len(own))
	var unknown []string
	for _, path := range paths {
		sum := fileSHA1(path)
		if i := slices.Index(own, sum); i >= 0 {
			fits[i] = append(fits[i], path)
		} else if !knownAmigaROM(sum) {
			unknown = append(unknown, path)
		}
	}
	return append(slices.Concat(fits...), unknown...)
}

func knownAmigaROM(sum string) bool {
	if slices.Contains(otherAmigaROMs, sum) {
		return true
	}
	for _, images := range amigaKickstarts {
		if slices.Contains(images, sum) {
			return true
		}
	}
	return false
}

// fileSHA1 is path's SHA-1 in hex, or "" when it can't be read.
func fileSHA1(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	hash := sha1.New()
	if _, err := io.Copy(hash, file); err != nil {
		return ""
	}
	return hex.EncodeToString(hash.Sum(nil))
}
