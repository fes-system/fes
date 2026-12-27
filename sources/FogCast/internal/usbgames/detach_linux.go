package usbgames

import "syscall"

// detach unmounts lazily: a pulled-out drive's open files cannot finish.
func detach(path string) error { return syscall.Unmount(path, syscall.MNT_DETACH) }
