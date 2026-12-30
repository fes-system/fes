package tenfoot

import (
	"archive/zip"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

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
	slices.SortStableFunc(disks, func(a, b zipDisk) int { return compareDiskNames(a.Name, b.Name) })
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

var (
	lastBracketRE = regexp.MustCompile(`\(([^()]*)\)[^()]*$`)
	countedDiskRE = regexp.MustCompile(`(?i)\b(?:disk|disc|tape)\s*(?:\d{1,2}(?:\s*of\s*\d{1,2})?|[a-z])$`)
	startDiskRE   = regexp.MustCompile(`(?i)\b(?:boot|start[- ]?up|program|main|master|system|game)\b`)
)

// diskNameRank sorts a game's disks by what their names say: "(Boot Disk)" or
// "(Program Disk)" starts the game, then come "(Disk 1)" or "(Disk A)", then
// "(Data Disk)" and every other name.
func diskNameRank(name string) int {
	part := strings.TrimSuffix(name, path.Ext(name))
	bracket := lastBracketRE.FindStringSubmatch(part)
	if bracket != nil {
		part = strings.TrimSpace(bracket[1])
	}
	switch {
	case countedDiskRE.MatchString(part):
		return 1
	case bracket != nil && startDiskRE.MatchString(part):
		return 0
	}
	return 2
}

func compareDiskNames(a, b string) int {
	return cmp.Or(cmp.Compare(diskNameRank(a), diskNameRank(b)), compareNumbered(strings.ToLower(a), strings.ToLower(b)))
}

var digitsRE = regexp.MustCompile(`\d+|\D+`)

// compareNumbered compares two names with the numbers in them as numbers.
func compareNumbered(a, b string) int {
	return slices.CompareFunc(digitsRE.FindAllString(a, -1), digitsRE.FindAllString(b, -1), func(x, y string) int {
		m, errX := strconv.ParseUint(x, 10, 64)
		n, errY := strconv.ParseUint(y, 10, 64)
		if errX == nil && errY == nil {
			return cmp.Compare(m, n)
		}
		return cmp.Compare(x, y)
	})
}
