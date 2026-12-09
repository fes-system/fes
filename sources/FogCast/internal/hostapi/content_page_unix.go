//go:build unix

package hostapi

import "golang.org/x/sys/unix"

// contentFreeBytes is the space an unprivileged writer can use in dir.
func contentFreeBytes(dir string) (int64, bool) {
	var stat unix.Statfs_t
	if unix.Statfs(dir, &stat) != nil {
		return 0, false
	}
	free := uint64(stat.Bavail) * uint64(stat.Bsize)
	if free > 1<<62 {
		free = 1 << 62
	}
	return int64(free), true
}
