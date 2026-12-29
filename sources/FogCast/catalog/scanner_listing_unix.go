//go:build unix

package catalog

import (
	"os"

	"golang.org/x/sys/unix"
)

// plainListing opens folder a second time by its descriptor, as a file that
// lists names and types only.
func plainListing(folder *os.File) (*os.File, error) {
	raw, err := folder.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var dupErr error
	if err := raw.Control(func(from uintptr) { fd, dupErr = unix.FcntlInt(from, unix.F_DUPFD_CLOEXEC, 0) }); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, os.NewSyscallError("dup", dupErr)
	}
	return os.NewFile(uintptr(fd), folder.Name()), nil
}
