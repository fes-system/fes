package hostapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
)

// biosFolderService keeps the BIOS folders a player picks, in setup's games
// step or Settings › Firmware.
type biosFolderService interface {
	ListBIOSFolders(ctx context.Context, offers bool) (fogcast.BIOSFolders, error)
	ChooseBIOSFolder(path string) error
	ForgetBIOSFolder(path string) error
	UseBIOSShare(ctx context.Context, from, share string) (sharemount.Status, error)
}

func registerBIOSFolders(mux *http.ServeMux, service any) {
	mux.HandleFunc("/api/v1/library/bios/folders", func(w http.ResponseWriter, r *http.Request) {
		handleBIOSFolderChoice(w, r, service)
	})
	mux.HandleFunc("POST /api/v1/library/bios/shares", func(w http.ResponseWriter, r *http.Request) {
		handleUseBIOSShare(w, r, service)
	})
}

func biosFolderChoice(w http.ResponseWriter, service any) (biosFolderService, bool) {
	bios, ok := service.(biosFolderService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", fogcast.ErrNoGamesPlaces.Error())
	}
	return bios, ok
}

// handleBIOSFolderChoice answers /api/v1/library/bios/folders: GET lists the
// shared BIOS folders FES reads (?offers=1 also asks the open shares' servers
// for a share named BIOS), POST {path} keeps a folder the player picked, and
// DELETE ?path= drops one.
func handleBIOSFolderChoice(w http.ResponseWriter, r *http.Request, service any) {
	bios, ok := biosFolderChoice(w, service)
	if !ok {
		return
	}
	query := r.URL.Query()
	bad := func(message string) { writeError(w, http.StatusBadRequest, "BAD_REQUEST", message) }
	switch r.Method {
	case http.MethodGet:
		offers := query.Get("offers") == "1"
		if err := rejectBody(w, r); err != nil || len(query) > 1 || len(query) == 1 && !offers {
			bad("listing BIOS folders takes only offers=1")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		list, err := bios.ListBIOSFolders(ctx, offers)
		if err != nil {
			writeBIOSFolderError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		var body struct {
			Path string `json:"path"`
		}
		if err := decodeSingleJSON(w, r, &body); err != nil {
			return
		}
		if err := bios.ChooseBIOSFolder(body.Path); err != nil {
			writeBIOSFolderError(w, err)
			return
		}
		writeBIOSFolderList(w, r, bios, http.StatusCreated)
	case http.MethodDelete:
		if err := rejectBody(w, r); err != nil || len(query) != 1 || len(query["path"]) != 1 {
			bad("give the folder's path")
			return
		}
		if err := bios.ForgetBIOSFolder(query.Get("path")); err != nil {
			writeBIOSFolderError(w, err)
			return
		}
		writeBIOSFolderList(w, r, bios, http.StatusOK)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET, POST or DELETE")
	}
}

func writeBIOSFolderList(w http.ResponseWriter, r *http.Request, bios biosFolderService, status int) {
	list, err := bios.ListBIOSFolders(r.Context(), false)
	if err != nil {
		writeBIOSFolderError(w, err)
		return
	}
	writeJSON(w, status, list)
}

func writeBIOSFolderError(w http.ResponseWriter, err error) {
	if errors.Is(err, fogcast.ErrUnknownBIOSFolder) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	writeGamesPlaceError(w, err)
}

// handleUseBIOSShare answers POST /api/v1/library/bios/shares {from, share}:
// it opens another share of the server of the open share from, with its
// account: one named BIOS, or one with a folder named BIOS at its top (404
// without; FES doesn't keep it then).
func handleUseBIOSShare(w http.ResponseWriter, r *http.Request, service any) {
	bios, ok := biosFolderChoice(w, service)
	if !ok {
		return
	}
	var body struct {
		From  string `json:"from"`
		Share string `json:"share"`
	}
	if err := decodeSingleJSON(w, r, &body); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	status, err := bios.UseBIOSShare(ctx, body.From, body.Share)
	if errors.Is(err, fogcast.ErrNoBIOSFolderInShare) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	}
	if err != nil {
		writeNetworkShareError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, status)
}
