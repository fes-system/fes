// Package dreamcast describes a GD-ROM independently of its storage backend.
package dreamcast

import (
	"errors"
	"strconv"
	"strings"
)

const (
	// The Linux staging file uses one 4 KiB table, firmware and track sections.
	HeaderSize    = 4096
	MaxImageBytes = 2 << 30
	BIOSSize      = 2 << 20
	FlashSize     = 128 << 10
	MaxGDIBytes   = 65536
	firstFAD      = 150
	highFAD       = 45150
	maxFAD        = 0xffffff
)

// Track covers absolute frame addresses [Start, End). Offset counts bytes from
// the beginning of Name. GDI sources name a sibling of the descriptor.
type Track struct {
	Start, End, Control, Stride uint32
	Name                        string
	Offset                      int64
}

var badGDI = errors.New("invalid Dreamcast GDI descriptor")

func field(s *string) string {
	raw := strings.TrimLeft(*s, " \t\r\v\f")
	i := strings.IndexAny(raw, " \t\r\v\f")
	if i < 0 {
		*s = ""
		return raw
	}
	*s = raw[i:]
	return raw[:i]
}

func number(s *string) int64 {
	n, err := strconv.ParseInt(field(s), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// The low-density session begins with data then audio. The first
// high-density data track starts at LBA 45000.
func validDensity(i int, start, ctrl uint32) bool {
	switch i {
	case 0:
		return ctrl == 4 && start == firstFAD
	case 1:
		return ctrl == 0 && start < highFAD
	case 2:
		return ctrl == 4 && start == highFAD
	}
	return true
}

// ParseGDI checks both density areas, adjacent track names, offsets and
// complete sectors before launching. fileSize must resolve regular files
// under the selected game's directory. A file may hold several tracks.
func ParseGDI(data []byte, fileSize func(string) (int64, error)) ([]Track, error) {
	if len(data) == 0 || len(data) > MaxGDIBytes || fileSize == nil {
		return nil, badGDI
	}
	s := string(data)
	if strings.IndexByte(s, 0) >= 0 {
		return nil, badGDI
	}
	header, s, _ := strings.Cut(s, "\n")
	count := number(&header)
	if count < 3 || count > 99 || strings.TrimSpace(header) != "" {
		return nil, badGDI
	}
	tracks := make([]Track, int(count))
	for i := range tracks {
		row, rest, _ := strings.Cut(s, "\n")
		s = rest
		n, lba, ctrl, stride := number(&row), number(&row), number(&row), number(&row)
		if n != int64(i+1) || lba < 0 || lba > maxFAD-firstFAD || (ctrl != 0 && ctrl != 4) || (stride != 2352 && !(ctrl == 4 && stride == 2048)) {
			return nil, badGDI
		}
		start := uint32(lba) + firstFAD
		if (i > 0 && start <= tracks[i-1].Start) || !validDensity(i, start, uint32(ctrl)) {
			return nil, badGDI
		}
		row = strings.TrimLeft(row, " \t")
		var name string
		if len(row) > 0 && row[0] == '"' {
			var ok bool
			name, row, ok = strings.Cut(row[1:], "\"")
			if !ok || len(row) == 0 || (row[0] != ' ' && row[0] != '\t') {
				return nil, badGDI
			}
		} else {
			name = field(&row)
		}
		off := number(&row)
		if off < 0 || strings.TrimSpace(row) != "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\r\n\"") {
			return nil, badGDI
		}
		tracks[i] = Track{Start: start, Control: uint32(ctrl), Stride: uint32(stride), Name: name, Offset: off}
	}
	if strings.TrimSpace(s) != "" {
		return nil, badGDI
	}

	sizes := make(map[string]int64)
	for i, t := range tracks {
		end, ok := sizes[t.Name]
		if !ok {
			size, err := fileSize(t.Name)
			if err != nil {
				return nil, err
			}
			sizes[t.Name] = size
			end = size
		}
		for j, u := range tracks {
			if i == j || u.Name != t.Name {
				continue
			}
			if u.Offset == t.Offset {
				return nil, badGDI
			}
			if u.Offset > t.Offset && u.Offset < end {
				end = u.Offset
			}
		}
		boundary := uint32(maxFAD)
		if i+1 < len(tracks) {
			boundary = tracks[i+1].Start
		}
		if end <= t.Offset || (end-t.Offset)%int64(t.Stride) != 0 || (end-t.Offset)/int64(t.Stride) > int64(boundary-t.Start) {
			return nil, badGDI
		}
		tracks[i].End = t.Start + uint32((end-t.Offset)/int64(t.Stride))
	}
	return tracks, nil
}
