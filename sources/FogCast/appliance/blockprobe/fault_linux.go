//go:build linux

package blockprobe

import (
	"errors"

	"golang.org/x/sys/unix"
)

// MediaFault reports whether err is one of the kernel's errors for a file
// system or device whose contents cannot be read or written: a failed checksum,
// a broken structure or an I/O error.
func MediaFault(err error) bool {
	for _, fault := range []error{unix.EIO, unix.EBADMSG, unix.EUCLEAN} {
		if errors.Is(err, fault) {
			return true
		}
	}
	return false
}
