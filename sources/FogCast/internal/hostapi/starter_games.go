package hostapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/startergame"
	"github.com/fes-system/fes/sources/software/protocol"
)

// StarterGamesFolder is the folder, inside a system's games folder, that
// starter games from the catalog go in. The scanner finds them there like
// any other game, and Settings › Storage removes them the same way.
const StarterGamesFolder = "Starter games"

// starterLicencesFolder keeps each game's manifest and licence text beside
// it. The scanner skips hidden folders.
const starterLicencesFolder = ".licences"

// StarterGameInstalled is the reply to a starter game install.
type StarterGameInstalled struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// StarterGameHandler installs one starter game archive from the catalog
// (PUT /api/v1/library/starter-games/{id}, application/x-tar) into its
// system's games folder. Mount it only on the loopback API: Tenfoot's
// catalog manager has already checked the archive's digest against the
// signed index. Installing the same game again is a no-op.
func (p *ContentPage) StarterGameHandler() http.Handler {
	return noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		id := r.PathValue("id")
		if !startergame.ValidID(id) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid starter game id")
			return
		}
		if r.Header.Get("Content-Type") != "application/x-tar" {
			writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "send the archive as application/x-tar")
			return
		}
		if r.ContentLength <= 0 || r.ContentLength > startergame.MaxArchiveBytes {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "archive length is out of range")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, r.ContentLength))
		if err != nil || int64(len(data)) != r.ContentLength {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "archive did not arrive whole")
			return
		}
		installed, status, code, err := p.installStarterGame(r, id, data)
		if err != nil {
			writeError(w, status, code, err.Error())
			return
		}
		p.requestScan()
		writeJSON(w, http.StatusOK, installed)
	}))
}

func (p *ContentPage) installStarterGame(r *http.Request, id string, data []byte) (StarterGameInstalled, int, string, error) {
	tmp, err := os.MkdirTemp("", "fes-starter-")
	if err != nil {
		return StarterGameInstalled{}, http.StatusInternalServerError, "INTERNAL", errors.New("could not unpack the game")
	}
	defer os.RemoveAll(tmp)
	game, err := startergame.Extract(data, filepath.Join(tmp, id))
	if err != nil {
		return StarterGameInstalled{}, http.StatusBadRequest, "INVALID_ARCHIVE", fmt.Errorf("starter game archive refused: %v", err)
	}
	system := protocol.System(game.System)
	allowed := false
	for _, candidate := range contentSystems() {
		allowed = allowed || candidate == system
	}
	platform, ok := catalog.DefaultPlatforms().Lookup(system)
	if !allowed || !ok {
		return StarterGameInstalled{}, http.StatusBadRequest, "UNKNOWN_SYSTEM", fmt.Errorf("this kit has no games folder for %s", game.System)
	}
	name, err := contentFileName(game.File, platform)
	if err != nil {
		return StarterGameInstalled{}, http.StatusBadRequest, "BAD_NAME", fmt.Errorf("%s is not a file %s games use", game.File, platform.Label)
	}
	systemFolder, err := p.systemFolder(r.Context(), system)
	if err != nil {
		return StarterGameInstalled{}, http.StatusInternalServerError, "INTERNAL", errors.New("could not make the games folder")
	}
	folder := filepath.Join(systemFolder, StarterGamesFolder)
	licences := filepath.Join(folder, starterLicencesFolder, id)
	if err := os.MkdirAll(licences, 0o755); err != nil {
		return StarterGameInstalled{}, http.StatusInternalServerError, "INTERNAL", errors.New("could not make the starter games folder")
	}
	installed := StarterGameInstalled{Name: name, Folder: folder}
	target := filepath.Join(folder, name)
	if existing, err := os.ReadFile(target); err == nil {
		if sha256.Sum256(existing) == sha256.Sum256(game.Data) {
			return installed, 0, "", nil
		}
		return StarterGameInstalled{}, http.StatusConflict, "EXISTS", fmt.Errorf("a different %s is already in %s", name, folder)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return StarterGameInstalled{}, http.StatusInternalServerError, "INTERNAL", errors.New("could not check the starter games folder")
	}
	if free, ok := contentFreeBytes(folder); ok && int64(len(data)) > free-contentReserveBytes {
		return StarterGameInstalled{}, http.StatusInsufficientStorage, "NO_SPACE", errors.New("the card does not have room for this game")
	}
	// The licence goes down first, so the game never shows without it.
	manifest, err := json.MarshalIndent(game.Manifest, "", "  ")
	if err != nil {
		return StarterGameInstalled{}, http.StatusInternalServerError, "INTERNAL", err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{startergame.ManifestName, append(manifest, '\n')}, {game.LicenceFile, []byte(game.LicenceText)}} {
		if err := p.writeContentFile(licences, f.name, bytes.NewReader(f.data), int64(len(f.data)), true); err != nil {
			return StarterGameInstalled{}, http.StatusInternalServerError, "INSTALL_FAILED", errors.New("could not write the game's licence")
		}
	}
	if err := p.writeContentFile(folder, name, bytes.NewReader(game.Data), int64(len(game.Data)), false); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return StarterGameInstalled{}, http.StatusConflict, "EXISTS", fmt.Errorf("%s is already in %s", name, folder)
		}
		return StarterGameInstalled{}, http.StatusInternalServerError, "INSTALL_FAILED", errors.New("the game did not install; nothing was changed")
	}
	return installed, 0, "", nil
}
