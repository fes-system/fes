package hostapi

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
)

// Settings › Firmware on the TV shows and fills the same BIOS files as the
// games page (contentBIOS). The player picks a file for a system there, not
// for one of its parts, so the host works out which part the file is.

// BIOSHandler answers GET /api/v1/library/bios, the BIOS files of the
// installed cores, and PUT /api/v1/library/bios?core=<id>...&name=<file>,
// which keeps one file in the BIOS folder of those cores' system. Mount it
// only on the loopback API.
func (p *ContentPage) BIOSHandler() http.Handler {
	return noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			p.addBIOS(w, r)
			return
		}
		needs, err := p.biosNeeds(r.Context(), true)
		if err != nil {
			writeSessionError(w, err)
			return
		}
		items := p.biosItems(r.Context(), needs)
		reading := false
		if shares, ok := p.service.(interface{ ReadingSharedBIOS() bool }); ok {
			reading = shares.ReadingSharedBIOS()
		}
		writeJSON(w, http.StatusOK, map[string]any{"bios": items, "reading": reading})
	}))
}

// biosUpload is one file to keep: data, for the need it fills, under name.
type biosUpload struct {
	need contentpage.BIOSNeed
	name string
	data []byte
}

func (p *ContentPage) addBIOS(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	name := query.Get("name")
	if !contentpage.ValidateBIOSFilename(name) {
		writeError(w, http.StatusBadRequest, "BAD_NAME", "this file name can't be used")
		return
	}
	if r.ContentLength <= 0 {
		writeError(w, http.StatusLengthRequired, "LENGTH_REQUIRED", "upload needs its length")
		return
	}
	all, err := p.biosNeeds(r.Context(), true)
	if err != nil {
		writeSessionError(w, err)
		return
	}
	var needs []contentpage.BIOSNeed
	limit := int64(0)
	for _, need := range all {
		if slices.Contains(query["core"], need.CoreID) {
			needs = append(needs, need)
			limit = max(limit, slices.Max(need.Sizes))
		}
	}
	if len(needs) == 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "no installed system here takes a BIOS file")
		return
	}
	zipped := romfiles.IsZIP(name)
	if zipped {
		limit = contentpage.SystemBIOSMaxBytes
	}
	if r.ContentLength > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "this file is too big to be a BIOS")
		return
	}
	data := make([]byte, r.ContentLength)
	if _, err := io.ReadFull(http.MaxBytesReader(w, r.Body, r.ContentLength), data); err != nil {
		writeError(w, http.StatusBadRequest, "UPLOAD_FAILED", "the file could not be read; nothing was changed")
		return
	}
	held := p.biosHeld(r.Context(), needs)
	var files []biosUpload
	if zipped {
		files, err = biosFromZIP(data, needs, held)
	} else {
		var file biosUpload
		file, err = biosFromFile(name, data, needs, held)
		files = []biosUpload{file}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "WRONG_FILE", err.Error())
		return
	}
	if amiga, ok := p.service.(contentAmigaBIOS); ok {
		for _, file := range files {
			if file.need.Part == nil && !slices.ContainsFunc(needs, func(need contentpage.BIOSNeed) bool {
				return slices.Contains(need.Sizes, int64(len(file.data))) && !amiga.ForAnotherAmiga(need.CoreID, file.data)
			}) {
				writeError(w, http.StatusBadRequest, "WRONG_FILE", "this Kickstart is for an Amiga model that isn't installed; nothing was changed")
				return
			}
		}
	}
	var names []string
	for _, file := range files {
		if code, status, message := p.keepBIOS(r.Context(), file); code != "" {
			writeError(w, status, code, message)
			return
		}
		names = append(names, file.name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"names": names})
}

// biosHeld tells for each of needs whether FES has a file for it.
func (p *ContentPage) biosHeld(ctx context.Context, needs []contentpage.BIOSNeed) []bool {
	held := make([]bool, len(needs))
	items := p.biosItems(ctx, needs)
	for i, need := range needs {
		held[i] = slices.ContainsFunc(items, func(item contentpage.BIOSItem) bool {
			return item.CoreID == need.CoreID && item.ROMID == need.ROMID && len(item.Files) > 0
		})
	}
	return held
}

// biosFromFile finds which of needs a plain file fills: by its name, else
// by its size. Of several that take its size, one whose id is in the file's
// name wins (pif_pal.bin is the N64's "pal" part), then the only one that is
// required and still missing. A part with fixed names keeps the file under
// its first one, because the host looks for it by name.
func biosFromFile(name string, data []byte, needs []contentpage.BIOSNeed, held []bool) (biosUpload, error) {
	var fits, named, missing []int
	for i, need := range needs {
		if !slices.Contains(need.Sizes, int64(len(data))) {
			continue
		}
		if need.Part != nil {
			if want := contentpage.SystemBIOSName(*need.Part, name); want != "" {
				return biosUpload{need, want, data}, nil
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
		return biosUpload{}, fmt.Errorf("this file is %s; FES needs %s", contentpage.FormatSize(int64(len(data))), strings.Join(wanted, "; "))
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
		return biosUpload{}, fmt.Errorf("FES can't tell which file this is. Give it the right name first: %s", strings.Join(wanted, "; "))
	}
	need := needs[pick]
	if need.Part != nil && len(need.Part.Names) > 0 {
		name = need.Part.Names[0]
	}
	return biosUpload{need, name, data}, nil
}

func biosNeedText(need contentpage.BIOSNeed) string {
	if need.Part != nil {
		return contentpage.SystemBIOSWanted(*need.Part)
	}
	return "a " + contentpage.FormatSizes(need.Sizes) + " file for " + need.Core
}

// biosFromZIP takes every file out of a ZIP that fills one of needs, such as
// the three Neo Geo files in MAME's neogeo.zip. A ZIP with a single file is
// that file.
func biosFromZIP(raw []byte, needs []contentpage.BIOSNeed, held []bool) ([]biosUpload, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("this ZIP is damaged")
	}
	var files []biosUpload
	keep := func(need contentpage.BIOSNeed, member *zip.File, name string) error {
		if slices.ContainsFunc(files, func(f biosUpload) bool { return f.name == name && f.need.System == need.System }) {
			return nil
		}
		data, err := readBIOSMember(member)
		if err == nil {
			files = append(files, biosUpload{need, name, data})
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
		if member, name := contentpage.SystemBIOSMember(zr, part); member != nil {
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
		fits := slices.ContainsFunc(needs, func(n contentpage.BIOSNeed) bool {
			return slices.Contains(n.Sizes, int64(only[0].UncompressedSize64))
		})
		if fits && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "\\\x00") && len(name) <= 200 {
			data, err := readBIOSMember(only[0])
			if err != nil {
				return nil, err
			}
			file, err := biosFromFile(name, data, needs, held)
			return []biosUpload{file}, err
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

// keepBIOS writes file into its system's BIOS folder on the card, over one
// of the same name. code is "" when it is there.
func (p *ContentPage) keepBIOS(ctx context.Context, file biosUpload) (code string, status int, message string) {
	games, err := p.systemFolder(ctx, file.need.System)
	if err != nil {
		return "INTERNAL", http.StatusInternalServerError, "could not make the games folder"
	}
	folder := filepath.Join(games, contentBIOSFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "INTERNAL", http.StatusInternalServerError, "could not make the BIOS folder"
	}
	size := int64(len(file.data))
	if free, ok := contentFreeBytes(folder); ok && size > free-contentReserveBytes {
		return "NO_SPACE", http.StatusInsufficientStorage, "the card does not have room for this file"
	}
	if err := p.writeContentFile(folder, file.name, bytes.NewReader(file.data), size, true); err != nil {
		return "UPLOAD_FAILED", http.StatusInternalServerError, "the file could not be saved"
	}
	return "", 0, ""
}
