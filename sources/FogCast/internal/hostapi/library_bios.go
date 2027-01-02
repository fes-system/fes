package hostapi

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/fes-system/fes/sources/software/contentpage"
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

func (p *ContentPage) addBIOS(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	name := query.Get("name")
	// Reject bad requests before asking the kit for its package inventory.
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
	needs := contentpage.BIOSPickerNeeds(all, query["core"])
	data, problem := contentpage.ReadBIOSPick(name, r.ContentLength, http.MaxBytesReader(w, r.Body, r.ContentLength), needs)
	if problem != nil {
		writeError(w, problem.Status, problem.Code, problem.Message)
		return
	}
	files, err := contentpage.MatchBIOSPick(name, data, needs, p.biosItems(r.Context(), needs))
	if err != nil {
		writeError(w, http.StatusBadRequest, "WRONG_FILE", err.Error())
		return
	}
	if amiga, ok := p.service.(contentAmigaBIOS); ok {
		for _, file := range files {
			if file.Need.Part == nil && !slices.ContainsFunc(needs, func(need contentpage.BIOSNeed) bool {
				return slices.Contains(need.Sizes, int64(len(file.Data))) && !amiga.ForAnotherAmiga(need.CoreID, file.Data)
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
		names = append(names, file.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"names": names})
}

// keepBIOS writes file into its system's BIOS folder on the card, over one
// of the same name. code is "" when it is there.
func (p *ContentPage) keepBIOS(ctx context.Context, file contentpage.PickedBIOS) (code string, status int, message string) {
	games, err := p.systemFolder(ctx, file.Need.System)
	if err != nil {
		return "INTERNAL", http.StatusInternalServerError, "could not make the games folder"
	}
	folder := filepath.Join(games, contentBIOSFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "INTERNAL", http.StatusInternalServerError, "could not make the BIOS folder"
	}
	size := int64(len(file.Data))
	if free, ok := contentFreeBytes(folder); ok && size > free-contentReserveBytes {
		return "NO_SPACE", http.StatusInsufficientStorage, "the card does not have room for this file"
	}
	if err := p.writeContentFile(folder, file.Name, bytes.NewReader(file.Data), size, true); err != nil {
		return "UPLOAD_FAILED", http.StatusInternalServerError, "the file could not be saved"
	}
	return "", 0, ""
}
