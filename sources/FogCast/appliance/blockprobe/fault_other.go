//go:build !linux

package blockprobe

// MediaFault needs the Linux error numbers.
func MediaFault(error) bool { return false }
