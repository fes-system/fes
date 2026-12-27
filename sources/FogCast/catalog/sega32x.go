// SPDX-License-Identifier: GPL-3.0-or-later
package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
)

// OpenSega32X snapshots a linear, big-endian cartridge. Only the cartridge
// contributes to the library digest. The console firmware is added later.
func OpenSega32X(ctx context.Context, libraryRoot, name string) (*PceCDImage, error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := openPceRegular(root, name)
	if err != nil {
		return nil, errors.New("could not open a regular 32X cartridge file in the library")
	}
	defer file.Close()
	const maximum = 4 << 20 // The port maps one unbanked 4 MiB cartridge.
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx, file}, maximum+1))
	if err != nil {
		return nil, err
	}
	if len(data) < 1024 || len(data) > maximum || len(data)%2 != 0 || !bytes.HasPrefix(data[0x100:], []byte("SEGA 32X")) {
		return nil, errors.New("expected a raw 32X cartridge with an even size from 1 KiB to 4 MiB")
	}
	sum := sha256.Sum256(data)
	return &PceCDImage{Reader: bytes.NewReader(data), Size: int64(len(data)), Digest: hex.EncodeToString(sum[:])}, nil
}
