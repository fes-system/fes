//go:build !unix

package fogcast

// diskSpace is unknown on this platform.
func diskSpace(string) (free, total int64) { return 0, 0 }
