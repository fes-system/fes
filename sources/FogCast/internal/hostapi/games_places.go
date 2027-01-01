package hostapi

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/usbgames"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Games places: the USB drives a kit uses for games, and browsing the
// kit's games places folder by folder, so the TV can walk to a games
// folder with a pad.

type gamesPlacesService interface {
	USBGameDrives(context.Context) ([]usbgames.Drive, error)
	UseUSBGameDrive(context.Context, string) (usbgames.Drive, error)
	ForgetUSBGameDrive(string) error
	BrowseGamesFolder(context.Context, string) (fogcast.GamesFolderListing, error)
}

// gamesPlaceSettings are the folders FES keeps looking through for games.
type gamesPlaceSettings interface {
	ListGamesPlaces() (fogcast.GamesPlaces, error)
	AddGamesPlace(string) (fogcast.GamesPlaces, error)
	RemoveGamesPlace(context.Context, string) error
	ScanGamesPlace(context.Context, string) error
	IgnoreGamesFolder(string) error
	SetGamesFoldersAutomatic(context.Context, protocol.System, bool) error
}

func registerGamesPlaces(mux *http.ServeMux, service any) {
	mux.HandleFunc("/api/v1/library/places", func(w http.ResponseWriter, r *http.Request) {
		handleGamesPlaces(w, r, service)
	})
	mux.HandleFunc("POST /api/v1/library/places/scan", func(w http.ResponseWriter, r *http.Request) {
		handleGamesPlaceChange(w, r, service, func(places gamesPlaceSettings, change gamesPlaceChange) error {
			return places.ScanGamesPlace(r.Context(), change.Path)
		})
	})
	mux.HandleFunc("POST /api/v1/library/places/ignore", func(w http.ResponseWriter, r *http.Request) {
		handleGamesPlaceChange(w, r, service, func(places gamesPlaceSettings, change gamesPlaceChange) error {
			return places.IgnoreGamesFolder(change.Path)
		})
	})
	mux.HandleFunc("PUT /api/v1/library/places/systems/{system}", func(w http.ResponseWriter, r *http.Request) {
		handleGamesPlaceChange(w, r, service, func(places gamesPlaceSettings, change gamesPlaceChange) error {
			return places.SetGamesFoldersAutomatic(r.Context(), protocol.System(r.PathValue("system")), change.Automatic)
		})
	})
	mux.HandleFunc("GET /api/v1/library/usb-drives", func(w http.ResponseWriter, r *http.Request) {
		handleUSBGameDrives(w, r, service)
	})
	mux.HandleFunc("POST /api/v1/library/usb-drives/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleUseUSBGameDrive(w, r, service)
	})
	mux.HandleFunc("DELETE /api/v1/library/usb-drives/{id}", func(w http.ResponseWriter, r *http.Request) {
		handleForgetUSBGameDrive(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/browse", func(w http.ResponseWriter, r *http.Request) {
		handleBrowseGamesFolder(w, r, service)
	})
	mux.HandleFunc("GET /api/v1/library/bios-folders", func(w http.ResponseWriter, r *http.Request) {
		handleBIOSFolders(w, r, service)
	})
}

func gamesPlaces(w http.ResponseWriter, service any) (gamesPlacesService, bool) {
	places, ok := service.(gamesPlacesService)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", fogcast.ErrUSBGamesUnavailable.Error())
	}
	return places, ok
}

func writeGamesPlaceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fogcast.ErrUSBGamesUnavailable), errors.Is(err, fogcast.ErrNoGamesPlaces):
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", err.Error())
	case errors.Is(err, usbgames.ErrUnknownDrive), errors.Is(err, fs.ErrNotExist), errors.Is(err, fogcast.ErrUnknownGamesPlace):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, fogcast.ErrBrowseOutside), errors.Is(err, fogcast.ErrGamesPlace), errors.Is(err, fogcast.ErrFixedGamesPlace), errors.Is(err, fogcast.ErrGamesSystem):
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	default:
		writeError(w, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
}

// handleGamesPlaces answers /api/v1/library/places: GET lists the games
// places and what FES found in each, POST {path} adds one, and
// DELETE ?path= removes one.
func handleGamesPlaces(w http.ResponseWriter, r *http.Request, service any) {
	places, ok := service.(gamesPlaceSettings)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", fogcast.ErrNoGamesPlaces.Error())
		return
	}
	query := r.URL.Query()
	var body struct {
		Path string `json:"path"`
	}
	bad := func(message string) { writeError(w, http.StatusBadRequest, "BAD_REQUEST", message) }
	switch r.Method {
	case http.MethodGet:
		if err := rejectBody(w, r); err != nil || len(query) != 0 {
			bad("listing games places takes no parameters")
			return
		}
		list, err := places.ListGamesPlaces()
		if err != nil {
			writeGamesPlaceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	case http.MethodPost:
		if err := decodeSingleJSON(w, r, &body); err != nil {
			return
		}
		list, err := places.AddGamesPlace(body.Path)
		if err != nil {
			writeGamesPlaceError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, list)
	case http.MethodDelete:
		if err := rejectBody(w, r); err != nil || len(query) != 1 || len(query["path"]) != 1 {
			bad("give the one games place to remove")
			return
		}
		if err := places.RemoveGamesPlace(r.Context(), query.Get("path")); err != nil {
			writeGamesPlaceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET, POST or DELETE")
	}
}

// gamesPlaceChange is the body of the calls that change what FES does with a
// place: path for scan and ignore, automatic for a system.
type gamesPlaceChange struct {
	Path      string `json:"path"`
	Automatic bool   `json:"automatic"`
}

// handleGamesPlaceChange makes one change and answers with the places as
// they are then.
func handleGamesPlaceChange(w http.ResponseWriter, r *http.Request, service any, apply func(gamesPlaceSettings, gamesPlaceChange) error) {
	places, ok := service.(gamesPlaceSettings)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", fogcast.ErrNoGamesPlaces.Error())
		return
	}
	var change gamesPlaceChange
	if err := decodeSingleJSON(w, r, &change); err != nil {
		return
	}
	err := apply(places, change)
	var list fogcast.GamesPlaces
	if err == nil {
		list, err = places.ListGamesPlaces()
	}
	if err != nil {
		writeGamesPlaceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// handleUSBGameDrives answers GET /api/v1/library/usb-drives.
func handleUSBGameDrives(w http.ResponseWriter, r *http.Request, service any) {
	if err := rejectBody(w, r); err != nil || len(r.URL.Query()) != 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "listing USB drives takes no parameters")
		return
	}
	places, ok := gamesPlaces(w, service)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	drives, err := places.USBGameDrives(ctx)
	if err != nil {
		writeGamesPlaceError(w, err)
		return
	}
	if drives == nil {
		drives = []usbgames.Drive{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"drives": drives})
}

// handleUseUSBGameDrive answers POST /api/v1/library/usb-drives/{id}: it
// mounts the drive and remembers it for games.
func handleUseUSBGameDrive(w http.ResponseWriter, r *http.Request, service any) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "using a USB drive takes no body")
		return
	}
	places, ok := gamesPlaces(w, service)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	drive, err := places.UseUSBGameDrive(ctx, r.PathValue("id"))
	if err != nil {
		writeGamesPlaceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, drive)
}

// handleForgetUSBGameDrive answers DELETE /api/v1/library/usb-drives/{id}.
func handleForgetUSBGameDrive(w http.ResponseWriter, r *http.Request, service any) {
	if err := rejectBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "forgetting a USB drive takes no body")
		return
	}
	places, ok := gamesPlaces(w, service)
	if !ok {
		return
	}
	if err := places.ForgetUSBGameDrive(r.PathValue("id")); err != nil {
		writeGamesPlaceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleBrowseGamesFolder answers GET /api/v1/library/browse?path=<folder>.
func handleBrowseGamesFolder(w http.ResponseWriter, r *http.Request, service any) {
	query := r.URL.Query()
	if err := rejectBody(w, r); err != nil || len(query) != 1 || len(query["path"]) != 1 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "give one path to browse")
		return
	}
	places, ok := gamesPlaces(w, service)
	if !ok {
		return
	}
	listing, err := places.BrowseGamesFolder(r.Context(), query.Get("path"))
	if err != nil {
		writeGamesPlaceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

// handleBIOSFolders answers GET /api/v1/library/bios-folders?system=<system>:
// the folders the host takes that system's BIOS files from.
func handleBIOSFolders(w http.ResponseWriter, r *http.Request, service any) {
	query := r.URL.Query()
	if err := rejectBody(w, r); err != nil || len(query) != 1 || len(query["system"]) != 1 || query.Get("system") == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "give one system")
		return
	}
	bios, ok := service.(contentBIOSFolders)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "this host has no BIOS folders")
		return
	}
	folders := bios.SystemBIOSFolders(protocol.System(query.Get("system")))
	if folders == nil {
		folders = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}
