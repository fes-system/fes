package hostapi

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// contentSystemBIOSMaxBytes bounds one system BIOS upload, a plain file or a
// ZIP such as MAME's neogeo.zip, which is read whole.
const contentSystemBIOSMaxBytes = 64 << 20

// uploadSystemBIOS takes a file for a system whose BIOS the host reads from
// the BIOS folder by itself (protocol.SystemBIOSes). A plain file must have
// one of the part's names, when it has names, and one of its sizes. A ZIP is
// unpacked: every file in it that is a part of the same system's BIOS is
// kept, under the name the host looks for, so neogeo.zip fills all three
// Neo Geo parts at once. A file already there is replaced.
func (p *ContentPage) uploadSystemBIOS(w http.ResponseWriter, r *http.Request, need contentBIOSNeed, needs []contentBIOSNeed, name string, zipped bool) {
	if r.ContentLength > contentSystemBIOSMaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "this file is too big to be a BIOS")
		return
	}
	part := *need.part
	type keep struct {
		name string
		data []byte
	}
	var files []keep
	if !zipped {
		if !slices.Contains(part.Sizes, r.ContentLength) {
			writeError(w, http.StatusBadRequest, "WRONG_SIZE", fmt.Sprintf("this file is %s; the %s %s is %s", contentSize(r.ContentLength), need.core, part.Label, contentSizes(part.Sizes)))
			return
		}
		target := name
		if len(part.Names) > 0 {
			target = systemBIOSName(part, name)
			if target == "" {
				writeError(w, http.StatusBadRequest, "WRONG_NAME", fmt.Sprintf("the %s %s must be named %s", need.core, part.Label, strings.Join(part.Names, " or ")))
				return
			}
		}
		data := make([]byte, r.ContentLength)
		if _, err := io.ReadFull(http.MaxBytesReader(w, r.Body, r.ContentLength), data); err != nil {
			writeError(w, http.StatusBadRequest, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
			return
		}
		files = append(files, keep{target, data})
	} else {
		raw := make([]byte, r.ContentLength)
		if _, err := io.ReadFull(http.MaxBytesReader(w, r.Body, r.ContentLength), raw); err != nil {
			writeError(w, http.StatusBadRequest, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
			return
		}
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_ZIP", "this ZIP is damaged")
			return
		}
		var wanted []string
		for _, other := range needs {
			if other.coreID != need.coreID || other.part == nil {
				continue
			}
			wanted = append(wanted, systemBIOSWanted(*other.part))
			member, target := systemBIOSMember(zr, *other.part)
			if member == nil {
				continue
			}
			rc, err := member.Open()
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(rc, int64(member.UncompressedSize64)+1))
			rc.Close()
			if err != nil || int64(len(data)) != int64(member.UncompressedSize64) {
				writeError(w, http.StatusBadRequest, "BAD_ZIP", "this ZIP is damaged")
				return
			}
			files = append(files, keep{target, data})
		}
		if len(files) == 0 {
			writeError(w, http.StatusBadRequest, "WRONG_ZIP", fmt.Sprintf("this ZIP holds none of the files the %s BIOS is made of (%s)", need.core, strings.Join(wanted, "; ")))
			return
		}
	}
	games, err := p.systemFolder(r.Context(), need.system)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the games folder")
		return
	}
	folder := filepath.Join(games, contentBIOSFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the BIOS folder")
		return
	}
	total := int64(0)
	for _, f := range files {
		total += int64(len(f.data))
	}
	if free, ok := contentFreeBytes(folder); ok && total > free-contentReserveBytes {
		writeError(w, http.StatusInsufficientStorage, "NO_SPACE", "the card does not have room for this file")
		return
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		if err := p.writeContentFileChecked(folder, f.name, bytes.NewReader(f.data), int64(len(f.data)), true, func(string) error { return nil }); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish")
			return
		}
		names = append(names, f.name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": strings.Join(names, ", "), "names": names, "folder": folder, "auto": true})
}

// systemBIOSName is the name of part's that name matches, ignoring case, or
// "".
func systemBIOSName(part protocol.SystemBIOSPart, name string) string {
	for _, want := range part.Names {
		if strings.EqualFold(want, name) {
			return want
		}
	}
	return ""
}

// systemBIOSMember is the file in zr that fills part, and the name to keep
// it under: by name when part has names, else the one file of a fitting
// size.
func systemBIOSMember(zr *zip.Reader, part protocol.SystemBIOSPart) (*zip.File, string) {
	var fits []*zip.File
	for _, f := range zr.File {
		if f.Mode().IsRegular() && slices.Contains(part.Sizes, int64(f.UncompressedSize64)) {
			fits = append(fits, f)
		}
	}
	if len(part.Names) > 0 {
		for _, want := range part.Names {
			for _, f := range fits {
				if strings.EqualFold(path.Base(f.Name), want) {
					return f, want
				}
			}
		}
		return nil, ""
	}
	if len(fits) != 1 {
		return nil, ""
	}
	base := path.Base(fits[0].Name)
	if strings.HasPrefix(base, ".") || strings.ContainsAny(base, "\\\x00") || len(base) > 200 {
		return nil, ""
	}
	return fits[0], base
}

func systemBIOSWanted(part protocol.SystemBIOSPart) string {
	if len(part.Names) > 0 {
		return strings.Join(part.Names, " or ")
	}
	return "a " + contentSizes(part.Sizes) + " " + part.Label
}
