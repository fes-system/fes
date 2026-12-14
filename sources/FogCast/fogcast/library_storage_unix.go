//go:build unix

package fogcast

import (
	"math"

	"golang.org/x/sys/unix"
)

// diskSpace returns the free and total bytes of the volume holding dir, or
// zeros when it cannot be read.
func diskSpace(dir string) (free, total int64) {
	var stats unix.Statfs_t
	if err := unix.Statfs(dir, &stats); err != nil {
		return 0, 0
	}
	size := uint64(stats.Bsize)
	clamp := func(blocks uint64) int64 {
		if size != 0 && blocks > uint64(math.MaxInt64)/size {
			return math.MaxInt64
		}
		return int64(blocks * size)
	}
	return clamp(uint64(stats.Bavail)), clamp(uint64(stats.Blocks))
}
