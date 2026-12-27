package usbgames

import "syscall"

// detach unmounts lazily: a pulled-out drive's open files cannot finish.
func detach(path string) error { return syscall.Unmount(path, syscall.MNT_DETACH) }

// bind shows an existing mount at target too, so a games drive keeps one
// path when the storage package had already mounted it elsewhere.
func bind(source, target string) error {
	return syscall.Mount(source, target, "", syscall.MS_BIND, "")
}
