package sharemount

import (
	"errors"
	"os"
	"runtime"
)

// DevicePath is the FUSE device. Kits whose kernel has no FUSE built in (the
// DE25 cards made before the kernel gained it) have none, and kit software
// updates never change the kernel, so callers ask Supported first.
const DevicePath = "/dev/fuse"

// ErrUnsupported means this kit's kernel cannot mount network shares.
var ErrUnsupported = errors.New("this kit's system can't open network shares; a new SD card image adds it")

// Supported reports whether this kit can mount shares.
func Supported() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	info, err := os.Stat(DevicePath)
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
