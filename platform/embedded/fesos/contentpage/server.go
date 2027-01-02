// SPDX-License-Identifier: GPL-3.0-or-later

// Package contentpage serves the DE25 FesOS LAN browser upload UI (:8080)
// sharing the HTML page and API contract with FogCast while persisting user
// games to writable FESDATA3 ext4 storage under the native SD lease.
package contentpage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	uploadChunkSize = 256 << 10
)

// ErrGameBusy indicates that a requested write/delete targets a currently running game.
var ErrGameBusy = errors.New("contentpage: game is being played")

func isGameBusyError(err error) bool {
	return errors.Is(err, ErrGameBusy) || errors.Is(err, nativefabric.ErrMediaBusy)
}

// Endpoint creates a TCP-backed HTTP server on the TamaGo network stack.
type Endpoint interface {
	NewHTTPServer(network.ServerConfig) (*network.HTTPServer, error)
}

// Storage abstracts serialized FESDATA3 operations needed by the content page.
// Every relative path (relPath/relDir) is relative to the FESDATA3 mount root
// (for example "games/zx81/manic.p").
type Storage interface {
	StorageStatus(ctx context.Context) (hostclient.LibraryStorage, error)
	ScanUserGames(ctx context.Context) ([]nativefabric.FESData3UserGame, error)
	RefreshLibrary(ctx context.Context) error
	PlayingGameID() string
	StatFile(ctx context.Context, relPath string) (exists bool, isDir bool, err error)
	MkdirAll(ctx context.Context, relDir string) error
	AppendPart(ctx context.Context, partRel string, offset int64, data []byte) error
	PublishPart(ctx context.Context, partRel, targetRel string, replace bool) error
	RemoveFile(ctx context.Context, relPath string) error
	CleanupParts(ctx context.Context) (deletedCount int64, deletedBytes int64, err error)
}

// Config configures a TamaGo LAN content page server.
type Config struct {
	Storage      Storage
	BIOS         BIOSProvider
	Shares       SharesProvider
	Maintenance  *Maintenance
	Now          func() time.Time
	FailureDelay time.Duration // Override wrong-PIN delay in tests; <=0 uses default 1s.
}

// Server serves the PIN-authenticated LAN upload HTML page and JSON/upload APIs.
type Server struct {
	*BIOSStore
	auth    *contentpage.Auth
	shares  SharesProvider
	maint   *contentpage.MaintenanceHandler

	mu      sync.Mutex
	port    int
	httpSrv *network.HTTPServer

	scanMu                sync.Mutex
	scannedOnce           bool
	scanning              bool
	scanPending           bool
	refreshBackendPending bool
	games                 []nativefabric.FESData3UserGame
	folders     map[string]string
	scanCtx     context.Context
	scanCancel  context.CancelFunc
	scanWG      sync.WaitGroup
}

// NewServer creates a content page Server with a fresh cryptographic 6-digit PIN.
func NewServer(ctx context.Context, cfg Config) (*Server, error) {
	if cfg.Storage == nil {
		return nil, errors.New("contentpage: nil storage")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	delay := cfg.FailureDelay
	if delay < 0 {
		delay = 0
	} else if delay == 0 {
		delay = contentpage.DefaultFailureDelay
	}
	auth, err := contentpage.NewAuth(contentpage.AuthConfig{
		Now:          cfg.Now,
		FailureDelay: func() time.Duration { return delay },
	})
	if err != nil {
		return nil, err
	}
	scanCtx, scanCancel := context.WithCancel(ctx)
	return &Server{
		BIOSStore: NewBIOSStore(cfg.Storage, cfg.BIOS),
		auth:      auth,
		shares:    cfg.Shares,
		folders:   make(map[string]string),
		maint: contentpage.NewMaintenanceHandler(cfg.Maintenance, func(err error) bool {
			return errors.Is(err, shell.ErrInvalidBackup)
		}),
		scanCtx:    scanCtx,
		scanCancel: scanCancel,
	}, nil
}

// SetPort records the bound port so ContentPageInfo reports it to Tenfoot.
func (s *Server) SetPort(port int) {
	s.mu.Lock()
	s.port = port
	s.mu.Unlock()
}

// ContentPageInfo returns the active port and current 6-digit PIN for Tenfoot UI.
func (s *Server) ContentPageInfo() hostclient.ContentPage {
	if s == nil {
		return hostclient.ContentPage{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return hostclient.ContentPage{Port: s.port, PIN: s.auth.PIN()}
}

// Addr returns the bound listener address once started, or "".
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	srv := s.httpSrv
	s.mu.Unlock()
	if srv == nil {
		return ""
	}
	return srv.Addr()
}

// Start binds an HTTP server on ep:port and starts serving the content page.
func (s *Server) Start(ctx context.Context, ep Endpoint, port uint16) error {
	if s == nil || ep == nil || port == 0 {
		return errors.New("contentpage: endpoint and non-zero port required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	srv, err := ep.NewHTTPServer(network.ServerConfig{
		Port:              port,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxConns:          8,
	})
	if err != nil {
		return err
	}
	if err := srv.Start(ctx); err != nil {
		_ = srv.Close()
		return err
	}
	s.mu.Lock()
	s.httpSrv = srv
	s.port = int(port)
	s.mu.Unlock()
	s.requestScan(false)
	return nil
}

// Stop shuts down the HTTP server and waits for background scans to finish.
func (s *Server) Stop(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if s.scanCancel != nil {
		s.scanCancel()
	}
	s.mu.Lock()
	srv := s.httpSrv
	s.httpSrv = nil
	s.port = 0
	s.mu.Unlock()
	var err error
	if srv != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		err = srv.Shutdown(ctx)
	}
	s.scanWG.Wait()
	return err
}

// Handler returns the HTTP handler for the LAN upload page and its API routes.
func (s *Server) Handler() http.Handler {
	var uploadBIOS http.HandlerFunc
	if s.bios != nil {
		uploadBIOS = s.uploadBIOS
	}
	routes := contentpage.Routes{
		State:       s.state,
		Upload:      s.upload,
		UploadBIOS:  uploadBIOS,
		DeleteGame:  s.deleteGame,
		Cleanup:     s.cleanup,
		Maintenance: s.maint,
	}
	if s.shares != nil {
		routes.FindShareServers = s.findShareServers
		routes.ListShares = s.listShares
		routes.AddShare = s.addShare
		routes.RemoveShare = s.removeShare
	}
	return contentpage.NewHandler(s.auth, routes)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	contentpage.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	contentpage.WriteError(w, status, code, message)
}

type stateSystem struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Extensions []string `json:"extensions"`
	Folder     string   `json:"folder,omitempty"`
}

type stateGame struct {
	ID           string `json:"id"`
	System       string `json:"system"`
	Title        string `json:"title"`
	RelativePath string `json:"relative_path"`
	Folder       string `json:"folder"`
	SizeBytes    int64  `json:"size_bytes"`
}

type statePayload struct {
	Storage       hostclient.LibraryStorage `json:"storage"`
	Systems       []stateSystem             `json:"systems"`
	Games         []stateGame               `json:"games"`
	NetworkShares *NetworkSharesState       `json:"network_shares,omitempty"`
	BIOS          []contentpage.BIOSItem    `json:"bios,omitempty"`
	Scanning      bool                      `json:"scanning"`
	Maintenance   *maintenanceCaps          `json:"maintenance,omitempty"`
}

func (s *Server) refreshOnce(ctx context.Context, refreshBackend bool) error {
	games, err := s.storage.ScanUserGames(ctx)
	if err != nil {
		return err
	}

	folders := make(map[string]string)
	for _, sys := range nativefabric.FESData3Systems() {
		relDir := strings.TrimPrefix(sys.Dir, nativefabric.FESData3MountPrefix+"/")
		exists, isDir, statErr := s.storage.StatFile(ctx, relDir)
		if statErr == nil && exists && isDir {
			folders[sys.ID] = sys.Dir
		}
	}

	s.scanMu.Lock()
	s.games = games
	s.folders = folders
	s.scannedOnce = true
	s.scanMu.Unlock()

	if refreshBackend {
		_ = s.storage.RefreshLibrary(ctx)
	}
	return nil
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	storage, err := s.storage.StorageStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STORAGE_ERROR", err.Error())
		return
	}

	s.scanMu.Lock()
	needInitial := !s.scannedOnce && !s.scanning
	s.scanMu.Unlock()
	if needInitial {
		if err := s.refreshOnce(r.Context(), false); err != nil {
			writeError(w, http.StatusInternalServerError, "SCAN_ERROR", err.Error())
			return
		}
	}

	s.scanMu.Lock()
	gamesSnap := append([]nativefabric.FESData3UserGame(nil), s.games...)
	foldersSnap := make(map[string]string, len(s.folders))
	for k, v := range s.folders {
		foldersSnap[k] = v
	}
	scanning := s.scanning || s.scanPending
	s.scanMu.Unlock()

	specs := nativefabric.FESData3Systems()
	out := statePayload{
		Storage:     storage,
		Systems:     make([]stateSystem, 0, len(specs)),
		Games:       make([]stateGame, 0, len(gamesSnap)),
		Scanning:    scanning,
		Maintenance: s.maint.Caps(),
	}
	if s.bios != nil {
		if biosItems, err := s.biosState(r.Context()); err == nil {
			out.BIOS = biosItems
		}
	}
	if s.shares != nil {
		shares := s.shares.ListConfiguredShares(r.Context())
		if shares == nil {
			shares = []ConfiguredShare{}
		}
		out.NetworkShares = &NetworkSharesState{
			Supported: true,
			Shares:    shares,
		}
	}
	for _, spec := range specs {
		out.Systems = append(out.Systems, stateSystem{
			ID:         spec.ID,
			Label:      spec.Label,
			Extensions: spec.Extensions,
			Folder:     foldersSnap[spec.ID],
		})
	}
	for _, g := range gamesSnap {
		out.Games = append(out.Games, stateGame{
			ID:           g.ID,
			System:       g.System,
			Title:        g.Title,
			RelativePath: g.RelativePath,
			Folder:       g.Folder,
			SizeBytes:    g.SizeBytes,
		})
	}
	sort.Slice(out.Games, func(i, j int) bool {
		if out.Games[i].System != out.Games[j].System {
			return out.Games[i].System < out.Games[j].System
		}
		return strings.ToLower(out.Games[i].Title) < strings.ToLower(out.Games[j].Title)
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) lookupUserGame(ctx context.Context, gameID string) (nativefabric.FESData3UserGame, bool, error) {
	s.scanMu.Lock()
	for _, g := range s.games {
		if g.ID == gameID {
			s.scanMu.Unlock()
			return g, true, nil
		}
	}
	s.scanMu.Unlock()

	games, err := s.storage.ScanUserGames(ctx)
	if err != nil {
		return nativefabric.FESData3UserGame{}, false, err
	}
	s.scanMu.Lock()
	s.games = games
	s.scannedOnce = true
	s.scanMu.Unlock()
	for _, g := range games {
		if g.ID == gameID {
			return g, true, nil
		}
	}
	return nativefabric.FESData3UserGame{}, false, nil
}

func (s *Server) lookupGameByRel(ctx context.Context, relPath string) (nativefabric.FESData3UserGame, bool, error) {
	wantPath := nativefabric.FESData3MountPrefix + "/" + relPath
	s.scanMu.Lock()
	for _, g := range s.games {
		if g.Path == wantPath {
			s.scanMu.Unlock()
			return g, true, nil
		}
	}
	s.scanMu.Unlock()

	games, err := s.storage.ScanUserGames(ctx)
	if err != nil {
		return nativefabric.FESData3UserGame{}, false, err
	}
	s.scanMu.Lock()
	s.games = games
	s.scannedOnce = true
	s.scanMu.Unlock()
	for _, g := range games {
		if g.Path == wantPath {
			return g, true, nil
		}
	}
	return nativefabric.FESData3UserGame{}, false, nil
}

func randomPartToken() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength <= 0 {
		writeError(w, http.StatusLengthRequired, "LENGTH_REQUIRED", "upload needs its length")
		return
	}
	query := r.URL.Query()
	replace := query.Get("replace") == "1"
	var targetRel, targetName string

	if gameID := query.Get("game"); gameID != "" {
		if protocol.ValidateGameID(gameID) != nil {
			writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "that game is no longer on the card; reload")
			return
		}
		cur, ok, err := s.lookupUserGame(r.Context(), gameID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read library state")
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "that game is no longer on the card; reload")
			return
		}
		curName := path.Base(cur.Path)
		if !strings.EqualFold(path.Ext(query.Get("name")), path.Ext(curName)) {
			writeError(w, http.StatusBadRequest, "BAD_NAME", "the new file must be the same kind ("+path.Ext(curName)+") as the old one")
			return
		}
		if _, _, err := nativefabric.ValidateFESData3Upload(cur.System, curName, r.ContentLength); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		targetRel = strings.TrimPrefix(cur.Path, nativefabric.FESData3MountPrefix+"/")
		targetName = curName
		replace = true
		if playing := s.storage.PlayingGameID(); playing != "" && playing == gameID {
			writeError(w, http.StatusConflict, "BUSY", "this game is being played; stop it first")
			return
		}
	} else {
		system := query.Get("system")
		name := query.Get("name")
		var err error
		_, targetRel, err = nativefabric.ValidateFESData3Upload(system, name, r.ContentLength)
		if err != nil {
			code := "BAD_NAME"
			if strings.HasPrefix(err.Error(), "unknown system") {
				code = "BAD_REQUEST"
			}
			writeError(w, http.StatusBadRequest, code, err.Error())
			return
		}
		targetName = name
		if replace {
			if playing := s.storage.PlayingGameID(); playing != "" {
				if cur, ok, err := s.lookupGameByRel(r.Context(), targetRel); err == nil && ok && cur.ID == playing {
					writeError(w, http.StatusConflict, "BUSY", "this game is being played; stop it first")
					return
				}
			}
		}
	}

	if st, err := s.storage.StorageStatus(r.Context()); err == nil && st.DiskTotalBytes > 0 {
		if r.ContentLength > st.DiskFreeBytes-contentpage.ReserveBytes {
			writeError(w, http.StatusInsufficientStorage, "NO_SPACE", "the card does not have room for this file")
			return
		}
	}

	exists, isDir, err := s.storage.StatFile(r.Context(), targetRel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not check the games folder")
		return
	}
	if exists {
		if !replace || isDir {
			msg := "a file with this name is already on the card"
			if isDir {
				msg = "a folder or link with this name is in the way"
			}
			writeError(w, http.StatusConflict, "EXISTS", msg)
			return
		}
	}

	targetDir := path.Dir(targetRel)
	if err := s.storage.MkdirAll(r.Context(), targetDir); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the games folder")
		return
	}

	tok, err := randomPartToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not stage upload")
		return
	}
	partRel := targetDir + "/.fes-upload-" + tok + ".part"
	cleanPart := true
	defer func() {
		if cleanPart {
			_ = s.storage.RemoveFile(context.Background(), partRel)
		}
	}()

	limited := http.MaxBytesReader(w, r.Body, r.ContentLength)
	buf := make([]byte, uploadChunkSize)
	var offset int64
	for {
		n, readErr := readFullOrEOF(limited, buf)
		if n > 0 {
			if err := s.storage.AppendPart(r.Context(), partRel, offset, buf[:n]); err != nil {
				writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
				return
			}
			offset += int64(n)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
			return
		}
	}
	if offset != r.ContentLength {
		writeError(w, http.StatusBadRequest, "UPLOAD_FAILED", "the upload stopped before every byte arrived; nothing was changed")
		return
	}

	s.publishMu.Lock()
	pubErr := s.storage.PublishPart(r.Context(), partRel, targetRel, replace)
	s.publishMu.Unlock()
	if pubErr != nil {
		if isGameBusyError(pubErr) {
			writeError(w, http.StatusConflict, "BUSY", "this game is being played; stop it first")
			return
		}
		if errors.Is(pubErr, fs.ErrExist) {
			writeError(w, http.StatusConflict, "EXISTS", "a file with this name is already on the card")
			return
		}
		writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
		return
	}
	cleanPart = false
	s.requestScan(true)
	writeJSON(w, http.StatusOK, map[string]any{"name": targetName, "replaced": replace})
}

func readFullOrEOF(r io.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (s *Server) deleteGame(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if protocol.ValidateGameID(id) != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "game ID is invalid")
		return
	}
	if playing := s.storage.PlayingGameID(); playing == id {
		writeError(w, http.StatusConflict, "BUSY", "this game is being played; stop it first")
		return
	}
	g, ok, err := s.lookupUserGame(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read library state")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "that game is no longer on the card")
		return
	}
	relPath := strings.TrimPrefix(g.Path, nativefabric.FESData3MountPrefix+"/")
	if err := s.storage.RemoveFile(r.Context(), relPath); err != nil {
		if isGameBusyError(err) {
			writeError(w, http.StatusConflict, "BUSY", "this game is being played; stop it first")
			return
		}
		if errors.Is(err, fs.ErrNotExist) {
			writeError(w, http.StatusNotFound, "GAME_NOT_FOUND", "that game is no longer on the card")
			return
		}
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not delete file from card")
		return
	}
	s.scanMu.Lock()
	filtered := s.games[:0]
	for _, item := range s.games {
		if item.ID != id {
			filtered = append(filtered, item)
		}
	}
	s.games = append([]nativefabric.FESData3UserGame(nil), filtered...)
	s.scanMu.Unlock()
	s.requestScan(true)
	writeJSON(w, http.StatusOK, map[string]string{"game_id": id})
}

func (s *Server) cleanup(w http.ResponseWriter, r *http.Request) {
	deletedCount, deletedBytes, err := s.storage.CleanupParts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "CLEANUP_FAILED", err.Error())
		return
	}
	st, err := s.storage.StorageStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STORAGE_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, hostclient.UnusedMediaCleanup{
		DeletedObjects: deletedCount,
		DeletedBytes:   deletedBytes,
		Storage:        st,
	})
}

func (s *Server) requestScan(refreshBackend bool) {
	s.scanMu.Lock()
	if s.scanCtx.Err() != nil {
		s.scanMu.Unlock()
		return
	}
	if refreshBackend {
		s.refreshBackendPending = true
	}
	if s.scanning {
		s.scanPending = true
		s.scanMu.Unlock()
		return
	}
	s.scanning = true
	doRefresh := s.refreshBackendPending
	s.refreshBackendPending = false
	s.scanWG.Add(1)
	s.scanMu.Unlock()
	go s.runScans(doRefresh)
}

func (s *Server) runScans(refreshBackend bool) {
	defer s.scanWG.Done()
	for {
		if s.scanCtx.Err() == nil {
			_ = s.refreshOnce(s.scanCtx, refreshBackend)
		}
		s.scanMu.Lock()
		if !s.scanPending || s.scanCtx.Err() != nil {
			s.scanning, s.scanPending, s.refreshBackendPending = false, false, false
			s.scanMu.Unlock()
			return
		}
		s.scanPending = false
		refreshBackend = s.refreshBackendPending
		s.refreshBackendPending = false
		s.scanMu.Unlock()
	}
}
