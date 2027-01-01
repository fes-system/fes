// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
)

// PickedBIOS is one validated file and its destination. A single selection
// can fill several parts of a system, for example a Neo Geo ZIP.
type PickedBIOS struct {
	Need BIOSNeed
	Name string
	Data []byte
}

// BIOSPickerNeeds restricts a pick to the installed cores on the open card.
func BIOSPickerNeeds(all []BIOSNeed, cores []string) []BIOSNeed {
	var needs []BIOSNeed
	for _, need := range all {
		if slices.Contains(cores, need.CoreID) {
			needs = append(needs, need)
		}
	}
	return needs
}

// ReadBIOSPick checks the size before allocating. The caller can release a
// storage lease once this returns, before scanning and writing the result.
func ReadBIOSPick(name string, size int64, r io.Reader, needs []BIOSNeed) ([]byte, *BIOSError) {
	if !ValidateBIOSFilename(name) {
		return nil, &BIOSError{http.StatusBadRequest, "BAD_NAME", "this file name can't be used"}
	}
	if size <= 0 {
		return nil, &BIOSError{http.StatusLengthRequired, "LENGTH_REQUIRED", "upload needs its length"}
	}
	if len(needs) == 0 {
		return nil, &BIOSError{http.StatusBadRequest, "BAD_REQUEST", "no installed system here takes a BIOS file"}
	}
	var limit int64
	for _, n := range needs {
		for _, v := range n.Sizes {
			limit = max(limit, v)
		}
	}
	if romfiles.IsZIP(name) {
		limit = SystemBIOSMaxBytes
	}
	if size > limit {
		return nil, &BIOSError{http.StatusRequestEntityTooLarge, "TOO_LARGE", "this file is too big to be a BIOS"}
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, &BIOSError{http.StatusBadRequest, "UPLOAD_FAILED", "the file could not be read; nothing was changed"}
	}
	return data, nil
}

// MatchBIOSPick matches a bounded file read by ReadBIOSPick to the missing
// parts. The existing inventory resolves otherwise ambiguous plain files.
func MatchBIOSPick(name string, data []byte, needs []BIOSNeed, items []BIOSItem) ([]PickedBIOS, error) {
	held := make([]bool, len(needs))
	for i, need := range needs {
		held[i] = slices.ContainsFunc(items, func(item BIOSItem) bool {
			return item.CoreID == need.CoreID && item.ROMID == need.ROMID && len(item.Files) > 0
		})
	}
	if romfiles.IsZIP(name) {
		return biosFromZIP(data, needs, held)
	}
	file, err := biosFromFile(name, data, needs, held)
	if err != nil {
		return nil, err
	}
	return []PickedBIOS{file}, nil
}

// biosFromFile finds which of needs a plain file fills: by its name, else
// by its size. Of several that take its size, one whose id is in the file's
// name wins (pif_pal.bin is the N64's "pal" part), then the only one that is
// required and still missing. A part with fixed names keeps the file under
// its first one, because the host looks for it by name.
func biosFromFile(name string, data []byte, needs []BIOSNeed, held []bool) (PickedBIOS, error) {
	var fits, named, missing []int
	for i, need := range needs {
		if !slices.Contains(need.Sizes, int64(len(data))) {
			continue
		}
		if need.Part != nil {
			if want := SystemBIOSName(*need.Part, name); want != "" {
				return PickedBIOS{need, want, data}, nil
			}
		}
		fits = append(fits, i)
		if need.Part != nil && strings.Contains(strings.ToLower(name), need.Part.ID) {
			named = append(named, i)
		}
		if !held[i] && (need.Part == nil || !need.Part.Optional) {
			missing = append(missing, i)
		}
	}
	if len(fits) == 0 {
		var wanted []string
		for _, need := range needs {
			if text := biosNeedText(need); !slices.Contains(wanted, text) {
				wanted = append(wanted, text)
			}
		}
		return PickedBIOS{}, fmt.Errorf("this file is %s; FES needs %s", FormatSize(int64(len(data))), strings.Join(wanted, "; "))
	}
	pick := -1
	switch {
	case len(fits) == 1:
		pick = fits[0]
	case len(named) == 1:
		pick = named[0]
	case len(missing) == 1:
		pick = missing[0]
	default:
		// A package's firmware file has no fixed name, and every model that
		// takes its size finds it in the same folder.
		pick = fits[0]
		for _, i := range fits {
			if needs[i].Part != nil || needs[i].System != needs[pick].System {
				pick = -1
				break
			}
		}
	}
	if pick < 0 {
		var wanted []string
		for _, i := range fits {
			wanted = append(wanted, biosNeedText(needs[i]))
		}
		return PickedBIOS{}, fmt.Errorf("FES can't tell which file this is. Give it the right name first: %s", strings.Join(wanted, "; "))
	}
	need := needs[pick]
	if need.Part != nil && len(need.Part.Names) > 0 {
		name = need.Part.Names[0]
	}
	return PickedBIOS{need, name, data}, nil
}

func biosNeedText(need BIOSNeed) string {
	if need.Part != nil {
		return SystemBIOSWanted(*need.Part)
	}
	return "a " + FormatSizes(need.Sizes) + " file for " + need.Core
}

// biosFromZIP takes every file out of a ZIP that fills one of needs, such as
// the three Neo Geo files in MAME's neogeo.zip. A ZIP with a single file is
// that file.
func biosFromZIP(raw []byte, needs []BIOSNeed, held []bool) ([]PickedBIOS, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("this ZIP is damaged")
	}
	var files []PickedBIOS
	keep := func(need BIOSNeed, member *zip.File, name string) error {
		if slices.ContainsFunc(files, func(f PickedBIOS) bool { return f.Name == name && f.Need.System == need.System }) {
			return nil
		}
		data, err := readBIOSMember(member)
		if err == nil {
			files = append(files, PickedBIOS{need, name, data})
		}
		return err
	}
	var wanted []string
	for _, need := range needs {
		if text := biosNeedText(need); !slices.Contains(wanted, text) {
			wanted = append(wanted, text)
		}
		part := protocol.SystemBIOSPart{Sizes: need.Sizes}
		if need.Part != nil {
			part = *need.Part
		}
		if member, name := SystemBIOSMember(zr, part); member != nil {
			if err := keep(need, member, name); err != nil {
				return nil, err
			}
		}
	}
	if len(files) > 0 {
		return files, nil
	}
	var only []*zip.File
	for _, member := range zr.File {
		if member.Mode().IsRegular() {
			only = append(only, member)
		}
	}
	if len(only) == 1 {
		name := path.Base(only[0].Name)
		fits := slices.ContainsFunc(needs, func(n BIOSNeed) bool {
			return slices.Contains(n.Sizes, int64(only[0].UncompressedSize64))
		})
		if fits && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "\\\x00") && len(name) <= 200 {
			data, err := readBIOSMember(only[0])
			if err != nil {
				return nil, err
			}
			file, err := biosFromFile(name, data, needs, held)
			return []PickedBIOS{file}, err
		}
	}
	return nil, fmt.Errorf("this ZIP holds none of the files FES needs: %s", strings.Join(wanted, "; "))
}

// readBIOSMember reads a member whose size is one a BIOS part has.
func readBIOSMember(member *zip.File) ([]byte, error) {
	in, err := member.Open()
	if err != nil {
		return nil, fmt.Errorf("this ZIP can't be read")
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, int64(member.UncompressedSize64)+1))
	if err != nil || uint64(len(data)) != member.UncompressedSize64 {
		return nil, fmt.Errorf("this ZIP is damaged")
	}
	return data, nil
}
