//go:build !linux || android

package catalog

import "context"

func openPceCHD(context.Context, string, string, string, bool) (*PceCDImage, error) {
	return nil, ErrPceCHDUnavailable
}
