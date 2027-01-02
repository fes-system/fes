// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/amigatracks"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type atariStZipMember struct {
	name string
	ext  string
	size int64
	file *zip.File
}

func listAtariStZipDisks(raw []byte) ([]atariStZipMember, error) {
	if len(raw) == 0 {
		return nil, errors.New("this zip is empty")
	}
	r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("this zip is damaged: %w", err)
	}
	var disks []atariStZipMember
	for _, m := range r.File {
		name := path.Base(strings.ReplaceAll(m.Name, `\`, "/"))
		if !m.Mode().IsRegular() || strings.HasPrefix(name, ".") {
			continue
		}
		ext := strings.ToLower(path.Ext(name))
		var maxBytes uint64
		switch ext {
		case ".st":
			maxBytes = packagestore.MaxRetainedAtariStFloppyBytes
		case ".ipf":
			maxBytes = packagestore.MaxRetainedAtariStIpfBytes
		default:
			continue
		}
		if m.UncompressedSize64 < 1 || m.UncompressedSize64 > maxBytes {
			continue
		}
		disks = append(disks, atariStZipMember{
			name: name,
			ext:  ext,
			size: int64(m.UncompressedSize64),
			file: m,
		})
	}
	slices.SortStableFunc(disks, func(a, b atariStZipMember) int {
		return protocol.CompareDiskNames(a.name, b.name)
	})
	return disks, nil
}

func atariStZipHasDisk(raw []byte) bool {
	disks, err := listAtariStZipDisks(raw)
	return err == nil && len(disks) > 0
}

func resolveAtariStInitialMedia(format string, raw []byte, d corepackage.Descriptor) ([]byte, error) {
	switch format {
	case packagestore.AtariStFloppyFormat:
		return raw, nil
	case packagestore.AtariStIpfFormat:
		return amigatracks.AtariSTFromIPF(raw, corepackage.DeclaresAtariStTracks(d))
	case packagestore.AtariStZipFormat:
		disks, err := listAtariStZipDisks(raw)
		if err != nil {
			return nil, err
		}
		if len(disks) == 0 {
			return nil, errors.New("this zip holds no Atari ST disk image")
		}
		first := disks[0]
		in, err := first.file.Open()
		if err != nil {
			return nil, fmt.Errorf("%s can't be unpacked: %w", first.name, err)
		}
		defer in.Close()
		data, err := io.ReadAll(io.LimitReader(in, first.size+1))
		if err != nil {
			return nil, fmt.Errorf("%s is damaged: %w", first.name, err)
		}
		if int64(len(data)) != first.size {
			return nil, fmt.Errorf("%s is damaged", first.name)
		}
		if first.ext == ".ipf" {
			return amigatracks.AtariSTFromIPF(data, corepackage.DeclaresAtariStTracks(d))
		}
		return data, nil
	default:
		return nil, fmt.Errorf("native fabric: unsupported Atari ST media format %q", format)
	}
}
