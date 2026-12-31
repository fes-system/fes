package hostapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
	"github.com/fes-system/fes/sources/software/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The content page is a small web page a kit serves on the LAN so a person
// can add, replace and delete games on the kit's card from a browser. It is
// for a game console on a home network: a six-digit PIN that the TV shows
// opens a session cookie, and that is all the protection it has. The person
// can turn the PIN off on the kit's screen; the page then opens for anyone
// on the network. That choice is saved on the card.

const (
	contentSessionCookie = contentpage.SessionCookie
	contentHeader        = contentpage.Header
	// contentReserveBytes is left free on the card after an upload, so the
	// catalog, saves and the host's own state still have room.
	contentReserveBytes = contentpage.ReserveBytes
)

// contentPageFailureDelay slows wrong PINs; tests shorten it.
var contentPageFailureDelay = time.Second

// ContentPageService is what the content page needs from the host.
type ContentPageService interface {
	LibrarySettings() fogcast.LibraryConfig
	PatchLibrarySettings(context.Context, fogcast.LibraryConfigPatch) error
	Scan(context.Context) (catalog.ScanReport, error)
	Games(context.Context) ([]catalog.Game, error)
	Game(context.Context, string) (catalog.Game, error)
	RemoveScannedGame(context.Context, string) error
	LibraryStorage(context.Context) (fogcast.LibraryStorage, error)
	RemoveUnusedMedia(context.Context) (fogcast.UnusedMediaCleanup, error)
}

// ContentPage holds the PIN and sessions of the kit's LAN content page.
type ContentPage struct {
	service ContentPageService
	// gamesRoot is where a system's new games folder is made when the kit
	// has none for it yet.
	gamesRoot string
	port      int

	// settingsPath saves whether the page asks for the PIN; "" keeps the
	// choice in memory only.
	settingsPath string

	auth *contentpage.Auth

	mu sync.Mutex
	// offered are the systems the kit's installed cores play, as the
	// launcher last sent them; offeredKnown is false until it has.
	offered      []protocol.System
	offeredKnown bool
	// coreSystems maps installed core ids to the system their catalog
	// entry names, as the launcher sent them, for the BIOS part.
	coreSystems map[string]protocol.System

	// publishMu makes the no-overwrite check and the rename one step, and
	// makes adding a system's library one read-modify-write, among this
	// page's requests. FAT (the fallback games store) has no hard links, so
	// a link cannot do the first.
	publishMu sync.Mutex

	scanMu      sync.Mutex
	scanning    bool
	scanPending bool
	scanCtx     context.Context
}

// NewContentPage makes a content page with a fresh PIN. ctx bounds the
// library scans it starts after uploads. settingsPath is where the PIN
// choice is saved ("" for none); a missing or unreadable file asks for the
// PIN.
func NewContentPage(ctx context.Context, service ContentPageService, gamesRoot, settingsPath string) (*ContentPage, error) {
	if service == nil || !filepath.IsAbs(gamesRoot) {
		return nil, errors.New("content page needs the host service and an absolute games folder")
	}
	pinOff := false
	if settings, err := readContentPageSettings(settingsPath); err == nil {
		pinOff = !settings.PINRequired
	} else if !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "fogcast-api: content page settings: %v; asking for the PIN\n", err)
	}
	auth, err := contentpage.NewAuth(contentpage.AuthConfig{
		FailureDelay: func() time.Duration { return contentPageFailureDelay },
		PINOff:       pinOff,
	})
	if err != nil {
		return nil, err
	}
	return &ContentPage{service: service, gamesRoot: filepath.Clean(gamesRoot), auth: auth,
		settingsPath: settingsPath, scanCtx: ctx}, nil
}

// ContentPageSettings is the saved choice: whether the page asks for the PIN.
type ContentPageSettings struct {
	PINRequired bool `json:"pin_required"`
}

func readContentPageSettings(path string) (ContentPageSettings, error) {
	if path == "" {
		return ContentPageSettings{}, fs.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return ContentPageSettings{}, err
	}
	defer f.Close()
	var settings ContentPageSettings
	if err := json.NewDecoder(io.LimitReader(f, 4096)).Decode(&settings); err != nil {
		return ContentPageSettings{}, fmt.Errorf("read %s: %w", path, err)
	}
	return settings, nil
}

// SetPINRequired saves and applies whether the page asks for the PIN.
// Turning the PIN back on ends every open session, so a browser that came in
// without it has to enter it.
func (p *ContentPage) SetPINRequired(required bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.settingsPath != "" {
		data, err := json.Marshal(ContentPageSettings{PINRequired: required})
		if err != nil {
			return err
		}
		if err := atomicwrite.WriteFile(p.settingsPath, append(data, '\n'), 0o600); err != nil {
			return fmt.Errorf("save the games page PIN choice: %w", err)
		}
	}
	p.auth.SetPINRequired(required)
	return nil
}

// SetSystems sets the systems the page offers games for: those the kit's
// installed cores play. Systems the library cannot scan are left out, and
// the page lists them in label order.
func (p *ContentPage) SetSystems(ids []protocol.System) {
	want := map[protocol.System]bool{}
	for _, id := range ids {
		want[id] = true
	}
	offered := []protocol.System{}
	for _, system := range contentSystems() {
		if want[system] {
			offered = append(offered, system)
		}
	}
	p.mu.Lock()
	p.offered, p.offeredKnown = offered, true
	p.mu.Unlock()
}

// pageSystems are the systems the page offers. Until the launcher has said
// which systems its cores play, those are the systems that already have a
// games folder.
func (p *ContentPage) pageSystems() []protocol.System {
	p.mu.Lock()
	offered, known := p.offered, p.offeredKnown
	p.mu.Unlock()
	if known {
		return offered
	}
	folders := map[protocol.System]bool{}
	for _, root := range p.service.LibrarySettings().Libraries {
		folders[root.System] = true
	}
	var result []protocol.System
	for _, system := range contentSystems() {
		if folders[system] {
			result = append(result, system)
		}
	}
	return result
}

// SetPort records the port the page is served on. Until it is set the kit's
// screen is told there is no page.
func (p *ContentPage) SetPort(port int) {
	p.mu.Lock()
	p.port = port
	p.mu.Unlock()
}

// ContentPageInfo is what the kit's own screen shows.
type ContentPageInfo struct {
	Port int    `json:"port"`
	PIN  string `json:"pin"`
	// PINRequired is false when the person turned the PIN off.
	PINRequired bool `json:"pin_required"`
}

// LoopbackHandler serves the PIN to the kit's own screen. PUT
// {"pin_required": bool} turns the PIN on or off, and PUT {"systems": [...]}
// sets the systems the page offers (the launcher sends those its installed
// cores play). Mount it only on the loopback API.
func (p *ContentPage) LoopbackHandler() http.Handler {
	return noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		if r.Method == http.MethodPut {
			var body struct {
				PINRequired *bool                      `json:"pin_required"`
				Systems     *[]protocol.System         `json:"systems"`
				CoreSystems map[string]protocol.System `json:"core_systems"`
			}
			if decodeSingleJSON(w, r, &body) != nil {
				return
			}
			if body.PINRequired == nil && body.Systems == nil {
				writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "pin_required or systems is needed")
				return
			}
			if body.Systems != nil {
				p.SetSystems(*body.Systems)
				p.mu.Lock()
				p.coreSystems = body.CoreSystems
				p.mu.Unlock()
			}
			if body.PINRequired != nil {
				if err := p.SetPINRequired(*body.PINRequired); err != nil {
					writeError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
					return
				}
			}
		}
		p.mu.Lock()
		info := ContentPageInfo{Port: p.port, PIN: p.auth.PIN(), PINRequired: p.auth.PINRequired()}
		p.mu.Unlock()
		if info.Port == 0 {
			writeError(w, http.StatusNotFound, "CONTENT_PAGE_UNAVAILABLE", "the content page is not running")
			return
		}
		writeJSON(w, http.StatusOK, info)
	}))
}

// Handler serves the page and its API on the LAN listener.
func (p *ContentPage) Handler() http.Handler {
	return contentpage.NewHandler(p.auth, contentpage.Routes{
		State:            p.state,
		Upload:           p.upload,
		UploadBIOS:       p.uploadBIOS,
		DeleteGame:       p.deleteGame,
		Cleanup:          p.cleanup,
		FindShareServers: p.findShareServers,
		ListShares:       p.listShares,
		AddShare:         p.addShare,
		RemoveShare:      p.removeShare,
	})
}

type contentSystem struct {
	ID         protocol.System `json:"id"`
	Label      string          `json:"label"`
	Extensions []string        `json:"extensions"`
	Folder     string          `json:"folder,omitempty"`
}

type contentGame struct {
	ID           string          `json:"id"`
	System       protocol.System `json:"system"`
	Title        string          `json:"title"`
	RelativePath string          `json:"relative_path"`
	Folder       string          `json:"folder"`
	SizeBytes    int64           `json:"size_bytes"`
}

type contentState struct {
	Storage  fogcast.LibraryStorage `json:"storage"`
	Systems  []contentSystem        `json:"systems"`
	Games    []contentGame          `json:"games"`
	Scanning bool                   `json:"scanning"`
	// PINOff is set when the page opens without the PIN, so it offers no
	// Sign out.
	PINOff bool `json:"pin_off,omitempty"`
	// NetworkShares is set on a kit host, which mounts shares itself: the
	// page then has a Network share tab.
	NetworkShares *fogcast.NetworkShares `json:"network_shares,omitempty"`
	// BIOS lists the firmware files the installed cores take.
	BIOS []contentpage.BIOSItem `json:"bios"`
}

func (p *ContentPage) state(w http.ResponseWriter, r *http.Request) {
	storage, err := p.service.LibraryStorage(r.Context())
	if err != nil {
		writeCoreLibraryError(w, err)
		return
	}
	games, err := p.service.Games(r.Context())
	if err != nil {
		writeSessionError(w, err)
		return
	}
	roots := map[string]catalog.Root{}
	folders := map[protocol.System]string{}
	for _, root := range p.service.LibrarySettings().Libraries {
		roots[root.ID] = root
		if _, ok := folders[root.System]; !ok {
			folders[root.System] = root.Path
		}
	}
	state := contentState{Storage: storage, Systems: []contentSystem{}, Games: []contentGame{}, PINOff: !p.auth.PINRequired()}
	platforms := catalog.DefaultPlatforms()
	for _, system := range p.pageSystems() {
		platform, _ := platforms.Lookup(system)
		state.Systems = append(state.Systems, contentSystem{ID: system, Label: platform.Label,
			Extensions: contentExtensions(platform), Folder: folders[system]})
	}
	for _, game := range games {
		root, ok := roots[game.LibraryID]
		if !ok || (game.Kind != catalog.SourceKindRaw && game.Kind != catalog.SourceKindZIP) {
			continue
		}
		var size int64
		if info, err := os.Lstat(filepath.Join(root.Path, filepath.FromSlash(game.RelativePath))); err == nil {
			size = info.Size()
		}
		state.Games = append(state.Games, contentGame{ID: game.ID, System: game.System, Title: game.Title,
			RelativePath: game.RelativePath, Folder: root.Path, SizeBytes: size})
	}
	sort.Slice(state.Games, func(i, j int) bool {
		if state.Games[i].System != state.Games[j].System {
			return state.Games[i].System < state.Games[j].System
		}
		return strings.ToLower(state.Games[i].Title) < strings.ToLower(state.Games[j].Title)
	})
	if shares, ok := p.service.(networkShareService); ok {
		if list, err := shares.ListNetworkShares(); err == nil {
			if list.Shares == nil {
				list.Shares = []sharemount.Status{}
			}
			state.NetworkShares = &list
		}
	}
	if state.BIOS, err = p.biosState(r.Context()); err != nil {
		writeSessionError(w, err)
		return
	}
	p.scanMu.Lock()
	state.Scanning = p.scanning || p.scanPending
	p.scanMu.Unlock()
	writeJSON(w, http.StatusOK, state)
}

// contentSystems are the systems the library can scan game files for: every
// row of the system table with file extensions, in label order. The page
// offers those of them the kit's cores play (pageSystems).
func contentSystems() []protocol.System {
	rows := systems.Rows()
	sort.Slice(rows, func(i, j int) bool { return rows[i].Label < rows[j].Label })
	var result []protocol.System
	for _, row := range rows {
		if len(row.Extensions) == 0 || row.PlatformID == protocol.SystemPong {
			continue
		}
		result = append(result, row.PlatformID)
	}
	return result
}

// contentExtensions are the file kinds the scanner reads for a platform: its
// own extensions, ZIP, and for disc systems the track files a sheet names.
func contentExtensions(platform catalog.Platform) []string {
	set := map[string]struct{}{".zip": {}}
	for extension := range platform.Extensions {
		set[extension] = struct{}{}
	}
	_, cue := platform.Extensions[".cue"]
	_, gdi := platform.Extensions[".gdi"]
	if cue || gdi {
		for _, extension := range []string{".bin", ".img", ".iso", ".raw", ".wav"} {
			set[extension] = struct{}{}
		}
	}
	extensions := make([]string, 0, len(set))
	for extension := range set {
		extensions = append(extensions, extension)
	}
	sort.Strings(extensions)
	return extensions
}

var errContentName = errors.New("content file name is not allowed")

func contentFileName(name string, platform catalog.Platform) (string, error) {
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") ||
		name != strings.TrimSpace(name) {
		return "", errContentName
	}
	extension := strings.ToLower(path.Ext(name))
	for _, allowed := range contentExtensions(platform) {
		if extension == allowed {
			return name, nil
		}
	}
	return "", errContentName
}

func (p *ContentPage) upload(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength <= 0 {
		writeError(w, http.StatusLengthRequired, "LENGTH_REQUIRED", "upload needs its length")
		return
	}
	query := r.URL.Query()
	var folder, name string
	replace := query.Get("replace") == "1"
	if gameID := query.Get("game"); gameID != "" {
		// Replace one game's file in place, keeping its name and so its
		// identity, favourite and play history.
		var ok bool
		if folder, name, ok = p.gameFile(r.Context(), gameID); !ok {
			writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "that game is no longer on the card; reload")
			return
		}
		if !strings.EqualFold(path.Ext(query.Get("name")), path.Ext(name)) {
			writeError(w, http.StatusBadRequest, "BAD_NAME", "the new file must be the same kind ("+path.Ext(name)+") as the old one")
			return
		}
		replace = true
	} else {
		system := protocol.System(query.Get("system"))
		allowed := false
		for _, candidate := range p.pageSystems() {
			allowed = allowed || candidate == system
		}
		platform, ok := catalog.DefaultPlatforms().Lookup(system)
		if !allowed || !ok {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "pick a system")
			return
		}
		var err error
		if name, err = contentFileName(query.Get("name"), platform); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_NAME", "this file type is not one "+platform.Label+" games use")
			return
		}
		if folder, err = p.systemFolder(r.Context(), system); err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the games folder")
			return
		}
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		writeError(w, http.StatusConflict, "FOLDER_MISSING", "the games folder "+folder+" is missing")
		return
	}
	if free, ok := contentFreeBytes(folder); ok && r.ContentLength > free-contentReserveBytes {
		writeError(w, http.StatusInsufficientStorage, "NO_SPACE", "the card does not have room for this file")
		return
	}
	target := filepath.Join(folder, name)
	if info, err := os.Lstat(target); err == nil {
		if !replace {
			writeError(w, http.StatusConflict, "EXISTS", "a file with this name is already on the card")
			return
		}
		if !info.Mode().IsRegular() {
			writeError(w, http.StatusConflict, "EXISTS", "a folder or link with this name is in the way")
			return
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not check the games folder")
		return
	}
	if err := p.writeContentFile(folder, name, http.MaxBytesReader(w, r.Body, r.ContentLength), r.ContentLength, replace); err != nil {
		if errors.Is(err, fs.ErrExist) {
			writeError(w, http.StatusConflict, "EXISTS", "a file with this name is already on the card")
			return
		}
		writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
		return
	}
	p.requestScan()
	result := map[string]any{"name": name, "replaced": replace}
	if query.Get("system") == string(protocol.ArcadePlatform) && !catalog.IsArcadeGame(name) {
		result["note"] = name + " is not a game FES knows, so it will not be listed on its own. " +
			"Add the .mra file of a game that uses it."
		if catalog.IsArcadeDeviceZIP(name) {
			result["note"] = name + " is not a game: it holds a sound chip's ROM that some games need, and is used with them."
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// gameFile is the folder and file name of a scanned game in a library
// folder.
func (p *ContentPage) gameFile(ctx context.Context, gameID string) (string, string, bool) {
	if protocol.ValidateGameID(gameID) != nil {
		return "", "", false
	}
	game, err := p.service.Game(ctx, gameID)
	if err != nil || (game.Kind != catalog.SourceKindRaw && game.Kind != catalog.SourceKindZIP) {
		return "", "", false
	}
	relative, err := catalog.NormalizeRelativePath(game.RelativePath)
	if err != nil {
		return "", "", false
	}
	for _, root := range p.service.LibrarySettings().Libraries {
		if root.ID == game.LibraryID {
			full := filepath.Join(root.Path, filepath.FromSlash(relative))
			return filepath.Dir(full), filepath.Base(full), true
		}
	}
	return "", "", false
}

// writeContentFile writes a hidden temporary file beside the target and
// renames it into place only once every byte is on the card, so a broken
// upload never leaves a half game where the scanner would read it.
func (p *ContentPage) writeContentFile(folder, name string, body io.Reader, length int64, replace bool) error {
	return p.writeContentFileChecked(folder, name, body, length, replace, func(string) error { return nil })
}

// writeContentFileChecked writes like writeContentFile, and runs check on the
// finished temporary file before publishing it; an error from check keeps
// nothing.
func (p *ContentPage) writeContentFileChecked(folder, name string, body io.Reader, length int64, replace bool, check func(string) error) (err error) {
	temp, err := os.CreateTemp(folder, ".fes-upload-*.part")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tempName)
		}
	}()
	written, err := io.Copy(temp, body)
	if err == nil && written != length {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := check(tempName); err != nil {
		return err
	}
	if err := os.Chmod(tempName, 0o644); err != nil {
		return err
	}
	target := filepath.Join(folder, name)
	p.publishMu.Lock()
	defer p.publishMu.Unlock()
	if !replace {
		if _, err := os.Lstat(target); err == nil {
			return fs.ErrExist
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.Rename(tempName, target)
}

// systemFolder is the folder a system's uploads go to: its first library
// folder, or a new one under the games folder that it adds atomically to the
// library.
func (p *ContentPage) systemFolder(ctx context.Context, system protocol.System) (string, error) {
	p.publishMu.Lock()
	defer p.publishMu.Unlock()
	if folder, ok, err := p.existingSystemFolder(system); err != nil {
		return "", err
	} else if ok {
		return folder, nil
	}
	folder := filepath.Join(p.gamesRoot, string(system))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	// The system may have folders already, all on shares or drives.
	if err := p.service.PatchLibrarySettings(ctx, fogcast.LibraryConfigPatch{
		AddLibrary: &fogcast.LibraryAddition{System: system, Path: folder},
	}); err != nil {
		return "", err
	}
	if actual, ok, err := p.existingSystemFolder(system); err != nil {
		return "", err
	} else if ok {
		return actual, nil
	}
	return folder, nil
}

// existingSystemFolder is the games folder of system that uploads go into:
// the first on the card, else the first that is not on a network share or a
// USB games drive, which are read-only.
func (p *ContentPage) existingSystemFolder(system protocol.System) (string, bool, error) {
	folder := ""
	for _, root := range p.service.LibrarySettings().Libraries {
		if root.System != system || catalog.OnNetworkShare(root.Path) || catalog.OnUSBDrive(root.Path) {
			continue
		}
		if contentWithin(p.gamesRoot, root.Path) {
			// A kit's configured folder may not exist yet (the image ships
			// sms-main before any game). Make it only inside the kit's games
			// folder; elsewhere a missing folder may be an unmounted disk.
			if _, err := os.Stat(root.Path); errors.Is(err, fs.ErrNotExist) {
				if err := os.MkdirAll(root.Path, 0o755); err != nil {
					return "", false, err
				}
			}
			return root.Path, true, nil
		}
		if folder == "" {
			folder = root.Path
		}
	}
	return folder, folder != "", nil
}

func contentWithin(parent, child string) bool {
	if !filepath.IsAbs(parent) || !filepath.IsAbs(child) {
		return false
	}
	resolvedParent, err := resolvePathAllowMissing(parent)
	if err != nil {
		return false
	}
	resolvedChild, err := resolvePathAllowMissing(child)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(resolvedParent, resolvedChild)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// resolvePathAllowMissing resolves symlinks in the deepest existing ancestor of
// path (failing closed on dangling symlinks) and reattaches missing children.
func resolvePathAllowMissing(path string) (string, error) {
	cur := filepath.Clean(path)
	var tail []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", err
	}
	for i := len(tail) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, tail[i])
	}
	return resolved, nil
}

func (p *ContentPage) deleteGame(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if protocol.ValidateGameID(id) != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
		return
	}
	if err := p.service.RemoveScannedGame(r.Context(), id); err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case protocol.CodeBusy:
				writeError(w, http.StatusConflict, "BUSY", "this game is being played; stop it first")
				return
			case protocol.CodeStaleRevision:
				writeError(w, http.StatusConflict, "CHANGED", "the file changed since the last scan; reload and retry")
				return
			case protocol.CodeUnsupportedOperation:
				writeError(w, http.StatusBadRequest, "SHARED", "this game shares files with another game")
				return
			}
		}
		writeSessionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"game_id": id})
}

func (p *ContentPage) cleanup(w http.ResponseWriter, r *http.Request) {
	result, err := p.service.RemoveUnusedMedia(r.Context())
	if err != nil {
		writeCoreLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// requestScan runs one library scan after an upload. Uploads during a scan
// ask for one more scan when it ends, so the last file is always picked up.
func (p *ContentPage) requestScan() {
	p.scanMu.Lock()
	defer p.scanMu.Unlock()
	if p.scanning {
		p.scanPending = true
		return
	}
	p.scanning = true
	go p.runScans()
}

func (p *ContentPage) runScans() {
	for {
		if p.scanCtx.Err() == nil {
			_, _ = p.service.Scan(p.scanCtx)
		}
		p.scanMu.Lock()
		if !p.scanPending || p.scanCtx.Err() != nil {
			p.scanning, p.scanPending = false, false
			p.scanMu.Unlock()
			return
		}
		p.scanPending = false
		p.scanMu.Unlock()
	}
}
