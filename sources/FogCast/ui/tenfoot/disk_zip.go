package tenfoot

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
)

// zipDisk is one disk or tape image in a zip.
type zipDisk struct {
	Name string
	Size int64
	file *zip.File
}

// readZipDisks lists the images in a zip of size bytes that admit takes, the
// one a game starts from first. Other files in the zip are passed over.
func readZipDisks(f io.Reader, size int64, admit func(name string, size int64) error) ([]zipDisk, error) {
	if size < 1 || size > storage.MaxFileBytes {
		return nil, fmt.Errorf("this zip is too big")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, fmt.Errorf("couldn't read this zip: %w", err)
	}
	r, err := zip.NewReader(bytes.NewReader(raw), size)
	if err != nil {
		return nil, fmt.Errorf("this zip is damaged: %w", err)
	}
	var disks []zipDisk
	for _, m := range r.File {
		name := path.Base(strings.ReplaceAll(m.Name, `\`, "/"))
		// macOS adds "._" files that carry the image's own name.
		if !m.Mode().IsRegular() || strings.HasPrefix(name, ".") || m.UncompressedSize64 > uint64(storage.MaxFileBytes) {
			continue
		}
		if admit(name, int64(m.UncompressedSize64)) == nil {
			disks = append(disks, zipDisk{Name: name, Size: int64(m.UncompressedSize64), file: m})
		}
	}
	slices.SortStableFunc(disks, func(a, b zipDisk) int { return protocol.CompareDiskNames(a.Name, b.Name) })
	return disks, nil
}

// read unpacks the image. The zip's checksum covers it.
func (d zipDisk) read() ([]byte, error) {
	in, err := d.file.Open()
	if err != nil {
		return nil, fmt.Errorf("%s can't be unpacked: %w", d.Name, err)
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, d.Size+1))
	if err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", d.Name, err)
	}
	if int64(len(data)) != d.Size {
		return nil, fmt.Errorf("%s is damaged", d.Name)
	}
	return data, nil
}
