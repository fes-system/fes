//go:build !unix

package hostapi

func contentFreeBytes(string) (int64, bool) { return 0, false }
