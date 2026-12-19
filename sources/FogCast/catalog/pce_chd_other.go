//go:build !linux || android

package catalog

import "context"

func openPceCHD(context.Context, string, string, string, rawCDKind) (*PceCDImage, error) {
	return nil, ErrPceCHDUnavailable
}
