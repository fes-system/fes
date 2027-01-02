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
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// OpenNDSCard hashes the selected raw file and streams the same open handle.
// The kit independently checks the bytes against this digest before use.
func OpenNDSCard(ctx context.Context, root Root, g Game, sha string) (*PceCDImage, error) {
	if protocol.ValidateDigest(sha) != nil || (g.Content != nil && g.Content.SHA256 != sha) {
		return nil, errors.New("invalid DS card selection")
	}
	image, err := hashNDSCard(ctx, root, g)
	if err != nil {
		return nil, err
	}
	if image.Digest != sha {
		image.Close()
		return nil, errors.New("DS card differs from selection")
	}
	return image, nil
}

// NDSCardSHA256 reads one selected raw card without staging it or changing
// the catalog. Launch independently reopens the card and verifies the digest.
func NDSCardSHA256(ctx context.Context, root Root, g Game) (string, error) {
	image, err := hashNDSCard(ctx, root, g)
	if err != nil {
		return "", err
	}
	return image.Digest, image.Close()
}

func hashNDSCard(ctx context.Context, root Root, g Game) (*PceCDImage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if root.ID != g.LibraryID || root.System != protocol.NDSPlatform || g.System != root.System ||
		g.Kind != SourceKindRaw || !g.RootOnline || g.State != SourceStateAvailable ||
		!strings.EqualFold(path.Ext(g.RelativePath), ".nds") || !protocol.AdmitNDSCardSize(g.Fingerprint.SourceSize) ||
		(g.Content != nil && g.Content.Size != g.Fingerprint.SourceSize) {
		return nil, errors.New("invalid DS card selection")
	}
	dir, err := os.OpenRoot(root.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := openPceRegular(dir, g.RelativePath)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || st.Size() != g.Fingerprint.SourceSize || st.ModTime().UnixNano() != g.Fingerprint.ModifiedNS {
		f.Close()
		return nil, errors.New("DS card changed since scan")
	}
	image := &PceCDImage{Size: st.Size(), files: []*os.File{f}}
	_, err = hashDisc(ctx, image, func() io.Reader { return io.NewSectionReader(f, 0, st.Size()) })
	if err != nil {
		image.Close()
		return nil, err
	}
	if g.Content != nil && image.Digest != g.Content.SHA256 {
		image.Close()
		return nil, errors.New("DS card differs from prepared content")
	}
	return image, nil
}

// ReadNDSSystem takes a bounded snapshot before any upload. No paths from a
// library entry or a launch request participate in this selection.
func ReadNDSSystem(directory string) (protocol.NDSSystem, []*PceCDImage, error) {
	var ids protocol.NDSSystem
	if directory == "" {
		return ids, nil, nil
	}
	dir, err := os.OpenRoot(directory)
	if err != nil {
		return ids, nil, err
	}
	defer dir.Close()
	var images []*PceCDImage
	for _, slot := range []struct {
		name   string
		size   int64
		digest *string
	}{
		{"bios7.bin", protocol.NDSBIOS7Bytes, &ids.BIOS7},
		{"bios9.bin", protocol.NDSBIOS9Bytes, &ids.BIOS9},
		{"firmware.bin", protocol.NDSFirmwareBytes, &ids.Firmware},
	} {
		file, err := openPceRegular(dir, slot.name)
		if err != nil {
			return protocol.NDSSystem{}, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, slot.size+1))
		closeErr := file.Close()
		if err != nil || closeErr != nil || int64(len(data)) != slot.size {
			return protocol.NDSSystem{}, nil, errors.New("invalid DS system file " + slot.name)
		}
		sum := sha256.Sum256(data)
		*slot.digest = hex.EncodeToString(sum[:])
		images = append(images, &PceCDImage{Reader: bytes.NewReader(data), Size: slot.size, Digest: *slot.digest})
	}
	return ids, images, nil
}
