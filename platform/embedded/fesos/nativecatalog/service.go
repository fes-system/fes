// SPDX-License-Identifier: GPL-3.0-or-later

// Package nativecatalog implements an in-memory Catalog v2 client, verifier,
// and job manager suitable for bare-metal FesOS without POSIX temporary files
// or os.OpenRoot.
package nativecatalog

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

const (
	// SupportedUIAPI matches catalogmanager.SupportedUIAPI.
	SupportedUIAPI = 1

	sourcesRelPath     = "fesos/catalog-sources.json"
	coreRecordsRelPath = "fesos/core-records.json"
	roomDigestsRelPath = "fesos/room-digests.json"
	roomsRelDir        = "rooms"
	themesRelDir       = "themes"

	maxRoomZipBytes      = 16 << 20
	maxRoomExtractedFile = 2 << 20
	maxRoomExtractedAll  = 8 << 20
	maxRoomEntries       = 256
	maxThemeBytes        = 64 << 10
	maxRetainedJobs      = 32
	sourceFetchTimeout   = 20 * time.Second
)

var (
	validThemeIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)
	validSourceRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

// CoreStore abstracts target core-package inspection, installation, and removal.
type CoreStore interface {
	InstalledCores(ctx context.Context) (map[string]string, error)
	InstallAndSelect(ctx context.Context, coreID string, archive []byte, ins corepackage.Inspection) error
	RemoveCore(ctx context.Context, coreID string) error
}

// FileStore abstracts bounded persistent storage (FESDATA3 ext4 on DE25, or an
// in-memory map in host unit tests).
type FileStore interface {
	ReadFile(ctx context.Context, relPath string) ([]byte, error)
	WriteFile(ctx context.Context, relPath string, data []byte) error
	RemoveFile(ctx context.Context, relPath string) error
	RemoveAll(ctx context.Context, relDir string) error
	Rename(ctx context.Context, oldPath, newPath string) error
}

// Config configures a bare-metal Catalog v2 Service.
type Config struct {
	Remote               func() (*corecatalog.RemoteClient, error)
	WallClockReady       func() bool
	Channel              func() string
	Capabilities         func(context.Context) (corecatalog.RuntimeCapabilities, error)
	Cores                CoreStore
	Files                FileStore
	ActiveThemeName      func() string
	ApplyThemeBySpec     func(string) error
	ActiveRoomID         func() string
	InitialRooms         []rooms.Pack
	InitialThemes        []theme.InstalledTheme
	InitialCoreRecords   []corecatalog.CoreRecord
	OnRoomsChanged       func([]rooms.Pack)
	OnThemesChanged      func([]theme.InstalledTheme)
	OnCoreRecordsChanged func([]corecatalog.CoreRecord)
	Log                  func(format string, args ...any)
}

type sourceState struct {
	source    corecatalog.Source
	index     *corecatalog.IndexV2
	fromCache bool
	lastErr   string
}

type persistedSourceEntry struct {
	ID           string            `json:"id"`
	Label        string            `json:"label,omitempty"`
	BaseURL      string            `json:"base_url,omitempty"`
	ChannelURLs  map[string]string `json:"channel_urls,omitempty"`
	Channel      string            `json:"channel,omitempty"`
	PublicKeyHex string            `json:"public_key_hex,omitempty"`
	Official     bool              `json:"official"`
	Enabled      bool              `json:"enabled"`
}

type persistedSourcesDoc struct {
	Version int                    `json:"version"`
	Sources []persistedSourceEntry `json:"sources"`
}

type jobRecord struct {
	snap   rooms.CatalogJobItem
	cancel context.CancelFunc
}

// Service implements rooms.CatalogService and tenfoot.CatalogSourcesService
// without POSIX temporary files or os.OpenRoot.
type Service struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	publishMu   sync.Mutex // orders core metadata writes and notifications, never taken under mu
	mu          sync.Mutex
	closed      bool
	sources     []sourceState
	roomsByID   map[string]rooms.Pack
	roomDigests map[string]string // roomID -> sha256 of installed zip
	themesByID  map[string]theme.InstalledTheme
	coreRecords map[string]corecatalog.CoreRecord // coreID -> record
	nextJobSeq  uint64
	jobs        []*jobRecord
}

var (
	_ rooms.CatalogService          = (*Service)(nil)
	_ tenfoot.CatalogSourcesService = (*Service)(nil)
)

// New loads optional persisted sources, room digests and core metadata.
// OnCoreRecordsChanged may run here when the cache matches installed packages
// or an installed core's record was not marked yet.
func New(ctx context.Context, cfg Config) *Service {
	if ctx == nil {
		ctx = context.Background()
	}
	sctx, cancel := context.WithCancel(ctx)
	s := &Service{
		cfg:         cfg,
		ctx:         sctx,
		cancel:      cancel,
		roomsByID:   make(map[string]rooms.Pack),
		roomDigests: make(map[string]string),
		themesByID:  make(map[string]theme.InstalledTheme),
		coreRecords: make(map[string]corecatalog.CoreRecord),
	}
	for _, rm := range cfg.InitialRooms {
		if rm.Valid() {
			s.roomsByID[rm.ID] = rm
		}
	}
	for _, th := range cfg.InitialThemes {
		if th.ID != "" {
			s.themesByID[th.ID] = th
		}
	}
	for _, rec := range cfg.InitialCoreRecords {
		if rec.Core.CoreID != "" {
			s.coreRecords[rec.Core.CoreID] = rec
		}
	}
	ch := normalizeChannel(s.defaultChannel())
	s.sources = []sourceState{{source: corecatalog.DefaultOfficialSource(ch)}}
	s.loadPersisted(sctx)
	s.loadCoreRecords(sctx)
	return s
}

// Close cancels active jobs and waits for background goroutines to exit.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancels := make([]context.CancelFunc, 0, len(s.jobs))
	for _, j := range s.jobs {
		if isActivePhase(j.snap.Phase) && j.cancel != nil {
			cancels = append(cancels, j.cancel)
		}
	}
	s.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	s.cancel()
	s.wg.Wait()
	return nil
}

func (s *Service) defaultChannel() string {
	if s.cfg.Channel != nil {
		return normalizeChannel(s.cfg.Channel())
	}
	return "stable"
}

func normalizeChannel(ch string) string {
	switch strings.ToLower(strings.TrimSpace(ch)) {
	case "nightly":
		return "nightly"
	case "experimental":
		return "experimental"
	default:
		return "stable"
	}
}

func (s *Service) logf(format string, args ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log(format, args...)
	}
}

func (s *Service) loadPersisted(ctx context.Context) {
	if s.cfg.Files == nil {
		return
	}
	if raw, err := s.cfg.Files.ReadFile(ctx, sourcesRelPath); err == nil {
		var doc persistedSourcesDoc
		if json.Unmarshal(raw, &doc) == nil {
			s.applyPersistedSources(doc.Sources)
		}
	}
	if raw, err := s.cfg.Files.ReadFile(ctx, roomDigestsRelPath); err == nil {
		var digests map[string]string
		if json.Unmarshal(raw, &digests) == nil {
			for id, sha := range digests {
				if rooms.ValidRoomID(id) && len(sha) == 64 {
					s.roomDigests[id] = strings.ToLower(sha)
				}
			}
		}
	}
}

func (s *Service) applyPersistedSources(entries []persistedSourceEntry) {
	ch := normalizeChannel(s.defaultChannel())
	official := corecatalog.DefaultOfficialSource(ch)
	next := make([]sourceState, 0, 1+len(entries))
	officialSeen := false
	seen := map[string]bool{}
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == corecatalog.OfficialSourceID || e.Official {
			if !officialSeen {
				official.Enabled = e.Enabled
				next = append(next, sourceState{source: official})
				officialSeen = true
				seen[corecatalog.OfficialSourceID] = true
			}
			continue
		}
		if id == "" || seen[id] || !validSourceRE.MatchString(id) {
			continue
		}
		pub, err := hex.DecodeString(strings.TrimSpace(e.PublicKeyHex))
		if err != nil || len(pub) != ed25519.PublicKeySize {
			continue
		}
		baseURL := strings.TrimSpace(e.BaseURL)
		if !validRemoteURL(baseURL) {
			continue
		}
		seen[id] = true
		next = append(next, sourceState{
			source: corecatalog.Source{
				ID:          id,
				Label:       strings.TrimSpace(e.Label),
				BaseURL:     baseURL,
				ChannelURLs: e.ChannelURLs,
				Channel:     normalizeChannel(e.Channel),
				PublicKey:   ed25519.PublicKey(pub),
				Official:    false,
				Enabled:     e.Enabled,
			},
		})
	}
	if !officialSeen {
		next = append([]sourceState{{source: official}}, next...)
	}
	s.sources = next
}

func (s *Service) persistSourcesLocked() error {
	if s.cfg.Files == nil {
		return nil
	}
	entries := make([]persistedSourceEntry, 0, len(s.sources))
	for _, st := range s.sources {
		entries = append(entries, persistedSourceEntry{
			ID:           st.source.ID,
			Label:        st.source.Label,
			BaseURL:      st.source.BaseURL,
			ChannelURLs:  st.source.ChannelURLs,
			Channel:      st.source.Channel,
			PublicKeyHex: hex.EncodeToString(st.source.PublicKey),
			Official:     st.source.Official,
			Enabled:      st.source.Enabled,
		})
	}
	raw, err := json.MarshalIndent(persistedSourcesDoc{Version: 1, Sources: entries}, "", "  ")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	return s.cfg.Files.WriteFile(ctx, sourcesRelPath, append(raw, '\n'))
}

func (s *Service) persistRoomDigestsLocked() error {
	if s.cfg.Files == nil {
		return nil
	}
	raw, err := json.MarshalIndent(s.roomDigests, "", "  ")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	return s.cfg.Files.WriteFile(ctx, roomDigestsRelPath, append(raw, '\n'))
}

// ListSources implements tenfoot.CatalogSourcesService.
func (s *Service) ListSources() []tenfoot.CatalogSourceInfo {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]tenfoot.CatalogSourceInfo, 0, len(s.sources))
	for _, st := range s.sources {
		out = append(out, tenfoot.CatalogSourceInfo{
			ID:           st.source.ID,
			Label:        st.source.Label,
			BaseURL:      st.source.BaseURL,
			Channel:      st.source.Channel,
			PublicKeyHex: hex.EncodeToString(st.source.PublicKey),
			Official:     st.source.Official,
			Enabled:      st.source.Enabled,
			Error:        st.lastErr,
		})
	}
	return out
}

// SetChannel switches the official source's channel and clears its cached index
// so the next Snapshot fetches the new channel.
func (s *Service) SetChannel(channel string) {
	if s == nil {
		return
	}
	ch := normalizeChannel(channel)
	s.mu.Lock()
	for i := range s.sources {
		if !s.sources[i].source.Official {
			continue
		}
		enabled := s.sources[i].source.Enabled
		if s.sources[i].source.Channel == ch {
			continue
		}
		next := corecatalog.DefaultOfficialSource(ch)
		next.Enabled = enabled
		s.sources[i] = sourceState{source: next}
	}
	s.mu.Unlock()
}

// AddSource implements tenfoot.CatalogSourcesService.
func (s *Service) AddSource(info tenfoot.CatalogSourceInfo) error {
	if s == nil {
		return errors.New("catalog service unavailable")
	}
	id := strings.TrimSpace(info.ID)
	if !validSourceRE.MatchString(id) || id == corecatalog.OfficialSourceID {
		return fmt.Errorf("invalid catalog source id %q", id)
	}
	baseURL := strings.TrimSpace(info.BaseURL)
	if !validRemoteURL(baseURL) {
		return fmt.Errorf("invalid catalog source URL %q", baseURL)
	}
	pub, err := hex.DecodeString(strings.TrimSpace(info.PublicKeyHex))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("public key must be 64 hexadecimal characters")
	}
	ch := strings.TrimSpace(info.Channel)
	if ch == "" {
		ch = s.defaultChannel()
	}
	ch = normalizeChannel(ch)
	label := strings.TrimSpace(info.Label)
	if label == "" {
		label = id
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.sources {
		if st.source.ID == id {
			return fmt.Errorf("catalog source %q already exists", id)
		}
	}
	prev := append([]sourceState(nil), s.sources...)
	s.sources = append(s.sources, sourceState{
		source: corecatalog.Source{
			ID:        id,
			Label:     label,
			BaseURL:   baseURL,
			Channel:   ch,
			PublicKey: ed25519.PublicKey(pub),
			Official:  false,
			Enabled:   info.Enabled,
		},
	})
	if err := s.persistSourcesLocked(); err != nil {
		s.sources = prev
		return err
	}
	return nil
}

// SetSourceEnabled implements tenfoot.CatalogSourcesService.
func (s *Service) SetSourceEnabled(id string, enabled bool) error {
	if s == nil {
		return errors.New("catalog service unavailable")
	}
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sources {
		if s.sources[i].source.ID != id {
			continue
		}
		prev := s.sources[i]
		s.sources[i].source.Enabled = enabled
		if !enabled {
			s.sources[i].index = nil
			s.sources[i].fromCache = false
			s.sources[i].lastErr = ""
		}
		if err := s.persistSourcesLocked(); err != nil {
			s.sources[i] = prev
			return err
		}
		return nil
	}
	return fmt.Errorf("unknown catalog source %q", id)
}

// RemoveSource implements tenfoot.CatalogSourcesService.
func (s *Service) RemoveSource(id string) error {
	if s == nil {
		return errors.New("catalog service unavailable")
	}
	id = strings.TrimSpace(id)
	if id == corecatalog.OfficialSourceID {
		return errors.New("the official catalog source cannot be removed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sources {
		if s.sources[i].source.ID != id {
			continue
		}
		prev := append([]sourceState(nil), s.sources...)
		s.sources = append(s.sources[:i], s.sources[i+1:]...)
		if err := s.persistSourcesLocked(); err != nil {
			s.sources = prev
			return err
		}
		return nil
	}
	return fmt.Errorf("unknown catalog source %q", id)
}

func (s *Service) refreshSources(ctx context.Context, force bool) {
	s.mu.Lock()
	targets := make([]corecatalog.Source, 0, len(s.sources))
	for _, st := range s.sources {
		if !st.source.Enabled {
			continue
		}
		if force || (st.index == nil && st.lastErr == "") {
			targets = append(targets, st.source)
		}
	}
	s.mu.Unlock()
	if len(targets) == 0 {
		return
	}

	if s.cfg.WallClockReady != nil && !s.cfg.WallClockReady() {
		s.mu.Lock()
		for i := range s.sources {
			for _, t := range targets {
				if s.sources[i].source.ID == t.ID && s.sources[i].index == nil {
					s.sources[i].lastErr = "wall clock not synchronized yet"
				}
			}
		}
		s.mu.Unlock()
		return
	}

	if s.cfg.Remote == nil {
		s.mu.Lock()
		for i := range s.sources {
			for _, t := range targets {
				if s.sources[i].source.ID == t.ID {
					s.sources[i].lastErr = "catalog network client unavailable"
				}
			}
		}
		s.mu.Unlock()
		return
	}

	remote, err := s.cfg.Remote()
	if err != nil {
		s.mu.Lock()
		for i := range s.sources {
			for _, t := range targets {
				if s.sources[i].source.ID == t.ID {
					s.sources[i].lastErr = err.Error()
				}
			}
		}
		s.mu.Unlock()
		return
	}

	for _, src := range targets {
		fctx, cancel := context.WithTimeout(ctx, sourceFetchTimeout)
		idx, fromCache, fetchErr := remote.FetchIndex(fctx, src)
		cancel()
		s.mu.Lock()
		for i := range s.sources {
			if s.sources[i].source.ID != src.ID || s.sources[i].source.Channel != src.Channel {
				continue
			}
			if fetchErr != nil {
				s.sources[i].lastErr = fetchErr.Error()
				s.logf("source=%s channel=%s fetch_err=%v", src.ID, src.Channel, fetchErr)
			} else {
				cp := idx
				s.sources[i].index = &cp
				s.sources[i].fromCache = fromCache
				s.sources[i].lastErr = ""
				s.logf("source=%s channel=%s cores=%d rooms=%d themes=%d",
					src.ID, src.Channel, len(idx.Cores), len(idx.Rooms), len(idx.Themes))
			}
		}
		s.mu.Unlock()
	}
}

// Snapshot implements rooms.CatalogService.
func (s *Service) Snapshot(ctx context.Context, refresh bool) (rooms.CatalogSnapshot, error) {
	if s == nil {
		return rooms.CatalogSnapshot{}, errors.New("catalog service unavailable")
	}
	if ctx == nil {
		ctx = s.ctx
	}
	if !refresh {
		s.mu.Lock()
		for _, st := range s.sources {
			if st.source.Enabled && st.index == nil && st.lastErr == "" {
				refresh = true
				break
			}
		}
		s.mu.Unlock()
	}
	if refresh {
		s.refreshSources(ctx, true)
	}

	var caps corecatalog.RuntimeCapabilities
	capsOK := true
	if s.cfg.Capabilities != nil {
		c, err := s.cfg.Capabilities(ctx)
		if err != nil {
			capsOK = false
		} else {
			caps = c
		}
	}

	installedCores := map[string]string{}
	if s.cfg.Cores != nil {
		if m, err := s.cfg.Cores.InstalledCores(ctx); err == nil && m != nil {
			installedCores = m
		}
	}

	activeTheme := ""
	if s.cfg.ActiveThemeName != nil {
		activeTheme = s.cfg.ActiveThemeName()
	}
	activeRoom := ""
	if s.cfg.ActiveRoomID != nil {
		activeRoom = s.cfg.ActiveRoomID()
	}

	recordsChanged := false
	s.mu.Lock()
	snap := rooms.CatalogSnapshot{
		CanRemoveCore: s.cfg.Cores != nil,
		Sources:       make([]rooms.CatalogSourceItem, 0, len(s.sources)),
		Cores:         make([]rooms.CatalogCoreItem, 0),
		Rooms:         make([]rooms.CatalogPackItem, 0),
		Themes:        make([]rooms.CatalogPackItem, 0),
		Jobs:          make([]rooms.CatalogJobItem, 0, len(s.jobs)),
	}
	for _, st := range s.sources {
		snap.Sources = append(snap.Sources, rooms.CatalogSourceItem{
			ID:        st.source.ID,
			Label:     st.source.Label,
			Channel:   st.source.Channel,
			Official:  st.source.Official,
			FromCache: st.fromCache,
			Error:     st.lastErr,
		})
		if st.index == nil {
			continue
		}
		if capsOK {
			compatCores := corecatalog.FilterCoresForRuntime(*st.index, caps, false)
			for _, cc := range compatCores {
				c := cc.Core
				origin, standing := "", ""
				if st.source.Official {
					origin = string(c.Origin)
					standing = string(c.Standing)
				}
				pkgID, installed := installedCores[c.CoreID]
				updateAvail := false
				if installed && c.Artifact.Kind == corecatalog.ArtifactFCore && c.Artifact.PackageID != "" && pkgID != c.Artifact.PackageID {
					updateAvail = true
				}
				size := c.Artifact.Size
				if c.Artifact.Kind == corecatalog.ArtifactMiSTerRBFRecipe {
					size = c.Artifact.RBFSize
				}
				var source corecatalog.SourceV2
				if c.Source != nil {
					source = *c.Source
				}
				snap.Cores = append(snap.Cores, rooms.CatalogCoreItem{
					SourceID:           st.source.ID,
					CoreID:             c.CoreID,
					System:             c.System,
					Extensions:         c.MediaProfile.Extensions,
					FamilyID:           c.FamilyID,
					Label:              c.Label,
					Description:        c.Description,
					CoreClass:          string(c.CoreClass),
					SystemGroup:        c.SystemGroup,
					Origin:             origin,
					Standing:           standing,
					Version:            c.Version,
					License:            c.License,
					Homepage:           c.Homepage,
					SourceRepo:         source.Repo,
					SourceCommit:       source.Commit,
					UpstreamRepo:       source.UpstreamRepo,
					UpstreamCommit:     source.UpstreamCommit,
					Credits:            c.Credits,
					Size:               size,
					SupportsSaves:      c.MediaProfile.SupportsSaves,
					RequiresMedia:      c.MediaProfile.RequiresMedia,
					SystemMenuLabel:    c.MediaProfile.SystemMenuLabel,
					Status:             string(cc.Status),
					StatusReason:       cc.Reason,
					Installed:          installed,
					InstalledPackageID: pkgID,
					UpdateAvailable:    updateAvail,
					ArtifactKind:       string(c.Artifact.Kind),
				})
				if refresh && st.source.Enabled && st.lastErr == "" && installed {
					next := corecatalog.CoreRecord{SourceID: st.source.ID, PackageID: pkgID, Core: c}
					if s.updateCoreRecordLocked(next, pkgID) {
						recordsChanged = true
					}
				}
			}
		}
		for _, rm := range st.index.Rooms {
			if rm.MinUIAPI > SupportedUIAPI {
				continue
			}
			_, installed := s.roomsByID[rm.ID]
			updateAvail := false
			if installed && rm.SHA256 != "" {
				if digest := s.roomDigests[rm.ID]; digest != "" {
					updateAvail = !strings.EqualFold(digest, rm.SHA256)
				}
			}
			snap.Rooms = append(snap.Rooms, rooms.CatalogPackItem{
				SourceID:        st.source.ID,
				ID:              rm.ID,
				Title:           rm.Title,
				Author:          rm.Author,
				Version:         rm.Version,
				Description:     rm.Description,
				Size:            rm.Size,
				Installed:       installed,
				Active:          activeRoom != "" && activeRoom == rm.ID,
				UpdateAvailable: updateAvail,
			})
		}
		for _, th := range st.index.Themes {
			if th.MinUIAPI > SupportedUIAPI {
				continue
			}
			installedTheme, installed := s.themesByID[th.ID]
			snap.Themes = append(snap.Themes, rooms.CatalogPackItem{
				SourceID:        st.source.ID,
				ID:              th.ID,
				Title:           th.Title,
				Author:          th.Author,
				Version:         th.Version,
				Description:     th.Description,
				Size:            th.Size,
				Installed:       installed,
				Active:          activeTheme != "" && activeTheme == th.ID,
				UpdateAvailable: installed && th.SHA256 != "" && !strings.EqualFold(installedTheme.SHA256, th.SHA256),
			})
		}
	}
	for _, j := range s.jobs {
		snap.Jobs = append(snap.Jobs, j.snap)
	}
	s.mu.Unlock()
	if recordsChanged {
		s.publishCoreRecords()
	}
	return snap, nil
}

// CatalogJobs are the jobs alone, without the catalog. The launcher's bottom
// bar asks for them while a menu shows.
func (s *Service) CatalogJobs() []rooms.CatalogJobItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := make([]rooms.CatalogJobItem, 0, len(s.jobs))
	for _, j := range s.jobs {
		jobs = append(jobs, j.snap)
	}
	return jobs
}

// A publisher can revise option descriptions without rebuilding the core.
// Only the exact installed archive qualifies, and a second source mirroring
// it must not replace the selected publisher's settings at every refresh.
func (s *Service) updateCoreRecordLocked(r corecatalog.CoreRecord, installed string) bool {
	if installed == "" || installed != r.PackageID || installed != r.Core.Artifact.PackageID {
		return false
	}
	prev := s.coreRecords[r.Core.CoreID]
	r.Installed = true
	if prev.PackageID == installed && prev.SourceID != "" && prev.SourceID != r.SourceID {
		return false
	}
	if reflect.DeepEqual(prev, r) {
		return false
	}
	s.coreRecords[r.Core.CoreID] = r
	return true
}

// loadCoreRecords adds the cached records and marks every installed core's
// record, so a staged or no longer published core is listed offline too.
func (s *Service) loadCoreRecords(ctx context.Context) {
	if s.cfg.Cores == nil {
		return
	}
	installed, err := s.cfg.Cores.InstalledCores(ctx)
	if err != nil {
		return
	}
	changed := false
	for _, r := range s.cachedCoreRecords(ctx) {
		if s.updateCoreRecordLocked(r, installed[r.Core.CoreID]) {
			changed = true
		}
	}
	for id, r := range s.coreRecords {
		if installed[id] != "" && !r.Installed {
			r.Installed = true
			s.coreRecords[id] = r
			changed = true
		}
	}
	if changed && s.cfg.OnCoreRecordsChanged != nil {
		s.cfg.OnCoreRecordsChanged(s.sortedCoreRecordsLocked())
	}
}

// The cache supplements staged records only for the selected package. A
// staged record matched by platform alone cannot grant settings to a kit.
func (s *Service) cachedCoreRecords(ctx context.Context) []corecatalog.CoreRecord {
	if s.cfg.Files == nil {
		return nil
	}
	raw, err := s.cfg.Files.ReadFile(ctx, coreRecordsRelPath)
	if err != nil {
		return nil
	}
	records, err := corecatalog.DecodeCoreRecords(raw)
	if err != nil {
		s.logf("ignoring cached core records: %v", err)
		return nil
	}
	return records
}

// A failed cache write cannot undo a successful install. Publish the exact
// in-memory record anyway and leave the previous on-disk snapshot intact.
func (s *Service) publishCoreRecords() {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	s.mu.Lock()
	records := s.sortedCoreRecordsLocked()
	s.mu.Unlock()

	if s.cfg.Files != nil {
		var cache []corecatalog.CoreRecord
		for _, r := range records {
			if r.PackageID != "" && r.PackageID == r.Core.Artifact.PackageID {
				cache = append(cache, r)
			}
		}
		raw, err := corecatalog.EncodeCoreRecords(cache)
		if err == nil {
			ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
			err = s.cfg.Files.WriteFile(ctx, coreRecordsRelPath, raw)
			cancel()
		}
		if err != nil {
			s.logf("could not cache core records: %v", err)
		}
	}
	if s.cfg.OnCoreRecordsChanged != nil {
		s.cfg.OnCoreRecordsChanged(records)
	}
}

func (s *Service) sortedCoreRecordsLocked() []corecatalog.CoreRecord {
	out := make([]corecatalog.CoreRecord, 0, len(s.coreRecords))
	for _, rec := range s.coreRecords {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Core.CoreID < out[j].Core.CoreID })
	return out
}

func (s *Service) sortedRoomsLocked() []rooms.Pack {
	out := make([]rooms.Pack, 0, len(s.roomsByID))
	for _, rm := range s.roomsByID {
		out = append(out, rm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Service) sortedThemesLocked() []theme.InstalledTheme {
	out := make([]theme.InstalledTheme, 0, len(s.themesByID))
	for _, th := range s.themesByID {
		out = append(out, th)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Service) lookupSourceIndex(sourceID string) (corecatalog.Source, corecatalog.IndexV2, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.sources {
		if st.source.ID == sourceID && st.index != nil {
			return st.source, *st.index, true
		}
	}
	return corecatalog.Source{}, corecatalog.IndexV2{}, false
}

// InstallCore implements rooms.CatalogService.
func (s *Service) InstallCore(ctx context.Context, sourceID, coreID string) (rooms.CatalogJobItem, error) {
	if s == nil || s.cfg.Cores == nil {
		return rooms.CatalogJobItem{}, errors.New("core installation is unavailable on this kit")
	}
	src, idx, ok := s.lookupSourceIndex(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	var entry *corecatalog.CoreV2
	if s.cfg.Capabilities != nil {
		caps, err := s.cfg.Capabilities(ctx)
		if err != nil {
			return rooms.CatalogJobItem{}, fmt.Errorf("read target capabilities: %w", err)
		}
		for _, cc := range corecatalog.FilterCoresForRuntime(idx, caps, false) {
			if cc.Core.CoreID == coreID {
				if cc.Status != corecatalog.CompatReady {
					if cc.Reason != "" {
						return rooms.CatalogJobItem{}, fmt.Errorf("core %q is not ready: %s", coreID, cc.Reason)
					}
					return rooms.CatalogJobItem{}, fmt.Errorf("core %q is not compatible with this kit", coreID)
				}
				cp := cc.Core
				entry = &cp
				break
			}
		}
	} else {
		for _, c := range idx.Cores {
			if c.CoreID == coreID {
				cp := c
				entry = &cp
				break
			}
		}
	}
	if entry == nil {
		return rooms.CatalogJobItem{}, fmt.Errorf("core %q not found in source %q", coreID, sourceID)
	}
	target := *entry
	return s.startJob("core", sourceID, target.CoreID, target.Label, func(jctx context.Context, jobID string) error {
		remote, err := s.remoteForJob()
		if err != nil {
			return err
		}
		var (
			archive []byte
			ins     corepackage.Inspection
		)
		switch target.Artifact.Kind {
		case corecatalog.ArtifactFCore:
			archive, err = remote.FetchVerifiedBlob(jctx, src, target.Artifact.URL, target.Artifact.SHA256, target.Artifact.Size, func(d, tot int64) {
				s.updateJob(jobID, "downloading", d, tot)
			})
			if err != nil {
				return err
			}
			s.updateJob(jobID, "verifying", target.Artifact.Size, target.Artifact.Size)
			retained, err := corepackage.RetainArchive(jctx, int64(len(archive)), bytes.NewReader(archive))
			if err != nil {
				return err
			}
			ins = retained.Inspection()
			if err := corecatalog.VerifyFCoreDescriptor(ins, target); err != nil {
				return err
			}
		case corecatalog.ArtifactMiSTerRBFRecipe:
			urls := append([]string{target.Artifact.UpstreamURL}, target.Artifact.MirrorURLs...)
			var rbf []byte
			var lastErr error
			for _, ref := range urls {
				if strings.TrimSpace(ref) == "" {
					continue
				}
				rbf, lastErr = remote.FetchVerifiedBlob(jctx, src, ref, target.Artifact.RBFSHA256, target.Artifact.RBFSize, func(d, tot int64) {
					s.updateJob(jobID, "downloading", d, tot)
				})
				if lastErr == nil {
					break
				}
				if jctx.Err() != nil {
					return jctx.Err()
				}
			}
			if lastErr != nil {
				return lastErr
			}
			s.updateJob(jobID, "wrapping", target.Artifact.RBFSize, target.Artifact.RBFSize)
			archive, ins, err = corecatalog.WrapMiSTerRBF(target, rbf)
			if err != nil {
				return err
			}
		default:
			return errors.New("unsupported catalog core artifact kind")
		}
		s.updateJob(jobID, "installing", int64(len(archive)), int64(len(archive)))
		if err := s.cfg.Cores.InstallAndSelect(jctx, target.CoreID, archive, ins); err != nil {
			return err
		}
		s.mu.Lock()
		s.setJobPackageIDLocked(jobID, ins.PackageID)
		s.coreRecords[target.CoreID] = corecatalog.CoreRecord{
			SourceID:  sourceID,
			PackageID: ins.PackageID,
			Installed: true,
			Core:      target,
		}
		s.mu.Unlock()
		s.publishCoreRecords()
		return nil
	})
}

// RemoveCore implements rooms.CatalogService.
func (s *Service) RemoveCore(ctx context.Context, coreID string) error {
	if s == nil || s.cfg.Cores == nil {
		return errors.New("core removal is unavailable on this kit")
	}
	if err := s.cfg.Cores.RemoveCore(ctx, coreID); err != nil {
		return err
	}
	s.mu.Lock()
	r := s.coreRecords[coreID]
	wasInstalled := r.Installed
	if wasInstalled {
		r.Installed = false
		s.coreRecords[coreID] = r
	}
	s.mu.Unlock()
	if wasInstalled {
		s.publishCoreRecords()
	}
	return nil
}

// InstallRoom implements rooms.CatalogService.
func (s *Service) InstallRoom(ctx context.Context, sourceID, roomID string) (rooms.CatalogJobItem, error) {
	if s == nil {
		return rooms.CatalogJobItem{}, errors.New("catalog service unavailable")
	}
	src, idx, ok := s.lookupSourceIndex(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	var target *corecatalog.RoomV2
	for _, rm := range idx.Rooms {
		if rm.ID == roomID {
			cp := rm
			target = &cp
			break
		}
	}
	if target == nil {
		return rooms.CatalogJobItem{}, fmt.Errorf("room %q not found in source %q", roomID, sourceID)
	}
	if target.MinUIAPI > SupportedUIAPI {
		return rooms.CatalogJobItem{}, fmt.Errorf("room %q requires newer launcher API %d", roomID, target.MinUIAPI)
	}
	if target.Size < 1 || target.Size > maxRoomZipBytes {
		return rooms.CatalogJobItem{}, fmt.Errorf("room %q archive size %d exceeds limit", roomID, target.Size)
	}
	rm := *target
	return s.startJob("room", sourceID, rm.ID, rm.Title, func(jctx context.Context, jobID string) error {
		remote, err := s.remoteForJob()
		if err != nil {
			return err
		}
		rawZip, err := remote.FetchVerifiedBlob(jctx, src, rm.URL, rm.SHA256, rm.Size, func(d, tot int64) {
			s.updateJob(jobID, "downloading", d, tot)
		})
		if err != nil {
			return err
		}
		s.updateJob(jobID, "verifying", rm.Size, rm.Size)
		files, pack, err := unpackAndVerifyRoomZip(rawZip, rm.ID)
		if err != nil {
			return err
		}
		s.updateJob(jobID, "installing", rm.Size, rm.Size)
		if s.cfg.Files != nil {
			roomDir := path.Join(roomsRelDir, rm.ID)
			stageDir := path.Join(roomsRelDir, ".stage-"+rm.ID+"-"+jobID)
			prevDir := path.Join(roomsRelDir, ".prev-"+rm.ID+"-"+jobID)
			_ = s.cfg.Files.RemoveAll(jctx, stageDir)
			names := make([]string, 0, len(files))
			for rel := range files {
				names = append(names, rel)
			}
			sort.Strings(names)
			for _, rel := range names {
				if err := s.cfg.Files.WriteFile(jctx, path.Join(stageDir, rel), files[rel]); err != nil {
					_ = s.cfg.Files.RemoveAll(context.WithoutCancel(jctx), stageDir)
					return err
				}
			}
			if err := jctx.Err(); err != nil {
				_ = s.cfg.Files.RemoveAll(context.WithoutCancel(jctx), stageDir)
				return err
			}
			_ = s.cfg.Files.RemoveAll(jctx, prevDir)
			movedPrev := false
			if err := s.cfg.Files.Rename(jctx, roomDir, prevDir); err == nil {
				movedPrev = true
			} else if !errors.Is(err, fs.ErrNotExist) {
				_ = s.cfg.Files.RemoveAll(context.WithoutCancel(jctx), stageDir)
				return err
			}
			if err := s.cfg.Files.Rename(jctx, stageDir, roomDir); err != nil {
				if movedPrev {
					_ = s.cfg.Files.Rename(context.WithoutCancel(jctx), prevDir, roomDir)
				}
				_ = s.cfg.Files.RemoveAll(context.WithoutCancel(jctx), stageDir)
				return err
			}
			if movedPrev {
				_ = s.cfg.Files.RemoveAll(context.WithoutCancel(jctx), prevDir)
			}
		}
		s.mu.Lock()
		s.roomsByID[rm.ID] = pack
		if rm.SHA256 != "" {
			s.roomDigests[rm.ID] = strings.ToLower(rm.SHA256)
			_ = s.persistRoomDigestsLocked()
		}
		roomsCopy := s.sortedRoomsLocked()
		s.mu.Unlock()
		if s.cfg.OnRoomsChanged != nil {
			s.cfg.OnRoomsChanged(roomsCopy)
		}
		return nil
	})
}

func unpackAndVerifyRoomZip(raw []byte, expectedID string) (map[string][]byte, rooms.Pack, error) {
	if !rooms.ValidRoomID(expectedID) {
		return nil, rooms.Pack{}, fmt.Errorf("invalid room id %q", expectedID)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, rooms.Pack{}, fmt.Errorf("open room zip: %w", err)
	}
	if len(zr.File) > maxRoomEntries {
		return nil, rooms.Pack{}, errors.New("room zip contains too many entries")
	}
	rawEntries := make(map[string][]byte, len(zr.File))
	var totalBytes int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&fs.ModeSymlink != 0 {
			return nil, rooms.Pack{}, fmt.Errorf("room zip contains symlink %q", f.Name)
		}
		clean := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		if clean == "." || clean == "/" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
			return nil, rooms.Pack{}, fmt.Errorf("room zip contains unsafe path %q", f.Name)
		}
		if f.UncompressedSize64 > maxRoomExtractedFile {
			return nil, rooms.Pack{}, fmt.Errorf("room zip file %q exceeds size limit", clean)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, rooms.Pack{}, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxRoomExtractedFile+1))
		_ = rc.Close()
		if err != nil {
			return nil, rooms.Pack{}, err
		}
		if int64(len(data)) > maxRoomExtractedFile {
			return nil, rooms.Pack{}, fmt.Errorf("room zip file %q exceeds size limit", clean)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxRoomExtractedAll {
			return nil, rooms.Pack{}, errors.New("room zip exceeds extracted size limit")
		}
		rawEntries[clean] = data
	}

	// Support both manifest at zip root (room.toml) and inside a single top-level directory.
	prefix := ""
	if _, ok := rawEntries[rooms.ManifestName]; !ok {
		for name := range rawEntries {
			dir, base := path.Split(name)
			if base == rooms.ManifestName && dir != "" && strings.Count(strings.TrimSuffix(dir, "/"), "/") == 0 {
				if prefix != "" {
					return nil, rooms.Pack{}, errors.New("room zip contains multiple room.toml manifests")
				}
				prefix = dir
			}
		}
		if prefix == "" {
			return nil, rooms.Pack{}, errors.New("room zip is missing room.toml")
		}
	}
	files := make(map[string][]byte, len(rawEntries))
	memFS := fstest.MapFS{}
	for name, data := range rawEntries {
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			return nil, rooms.Pack{}, fmt.Errorf("room zip file %q sits outside %q", name, prefix)
		}
		rel := strings.TrimPrefix(name, prefix)
		files[rel] = data
		memFS[path.Join(expectedID, rel)] = &fstest.MapFile{Data: data, Mode: 0o644}
	}
	packs, err := rooms.LoadFS(memFS, "")
	if err != nil {
		return nil, rooms.Pack{}, fmt.Errorf("validate room pack: %w", err)
	}
	if len(packs) != 1 || !packs[0].Valid() {
		return nil, rooms.Pack{}, errors.New("room zip did not contain one valid room pack")
	}
	if packs[0].ID != expectedID {
		return nil, rooms.Pack{}, fmt.Errorf("room manifest id %q does not match expected %q", packs[0].ID, expectedID)
	}
	return files, packs[0], nil
}

// InstallTheme implements rooms.CatalogService.
func (s *Service) InstallTheme(ctx context.Context, sourceID, themeID string) (rooms.CatalogJobItem, error) {
	if s == nil {
		return rooms.CatalogJobItem{}, errors.New("catalog service unavailable")
	}
	src, idx, ok := s.lookupSourceIndex(sourceID)
	if !ok {
		return rooms.CatalogJobItem{}, fmt.Errorf("catalog source %q is not loaded", sourceID)
	}
	var target *corecatalog.ThemeV2
	for _, th := range idx.Themes {
		if th.ID == themeID {
			cp := th
			target = &cp
			break
		}
	}
	if target == nil {
		return rooms.CatalogJobItem{}, fmt.Errorf("theme %q not found in source %q", themeID, sourceID)
	}
	if target.MinUIAPI > SupportedUIAPI {
		return rooms.CatalogJobItem{}, fmt.Errorf("theme %q requires newer launcher API %d", themeID, target.MinUIAPI)
	}
	if !validThemeIDRE.MatchString(target.ID) {
		return rooms.CatalogJobItem{}, fmt.Errorf("invalid theme id %q", target.ID)
	}
	if target.Size < 1 || target.Size > maxThemeBytes {
		return rooms.CatalogJobItem{}, fmt.Errorf("theme %q size %d exceeds limit", themeID, target.Size)
	}
	th := *target
	return s.startJob("theme", sourceID, th.ID, th.Title, func(jctx context.Context, jobID string) error {
		remote, err := s.remoteForJob()
		if err != nil {
			return err
		}
		ext := ".toml"
		if parsed, err := url.Parse(th.URL); err == nil && strings.EqualFold(path.Ext(parsed.Path), ".json") {
			ext = ".json"
		}
		data, err := remote.FetchVerifiedBlob(jctx, src, th.URL, th.SHA256, th.Size, func(d, tot int64) {
			s.updateJob(jobID, "downloading", d, tot)
		})
		if err != nil {
			return err
		}
		s.updateJob(jobID, "verifying", th.Size, th.Size)
		parsed, err := theme.Decode(bytes.NewReader(data), ext)
		if err != nil {
			return err
		}
		if strings.TrimSpace(parsed.Name) == "" {
			parsed.Name = th.ID
		}
		completed := parsed.Complete()
		sum := sha256.Sum256(data)
		s.updateJob(jobID, "installing", th.Size, th.Size)
		dest := path.Join(themesRelDir, th.ID+ext)
		if s.cfg.Files != nil {
			if err := s.cfg.Files.WriteFile(jctx, dest, data); err != nil {
				return err
			}
			otherExt := ".json"
			if ext == ".json" {
				otherExt = ".toml"
			}
			_ = s.cfg.Files.RemoveFile(jctx, path.Join(themesRelDir, th.ID+otherExt))
		}
		s.mu.Lock()
		s.themesByID[th.ID] = theme.InstalledTheme{
			ID:     th.ID,
			Name:   completed.Name,
			Path:   dest,
			SHA256: hex.EncodeToString(sum[:]),
			Theme:  completed,
		}
		themesCopy := s.sortedThemesLocked()
		s.mu.Unlock()
		if s.cfg.OnThemesChanged != nil {
			s.cfg.OnThemesChanged(themesCopy)
		}
		return nil
	})
}

// ApplyTheme implements rooms.CatalogService.
func (s *Service) ApplyTheme(_ context.Context, themeID string) error {
	if s == nil || s.cfg.ApplyThemeBySpec == nil {
		return errors.New("theme application is unavailable on this kit")
	}
	return s.cfg.ApplyThemeBySpec(themeID)
}

// CancelJob implements rooms.CatalogService.
func (s *Service) CancelJob(_ context.Context, jobID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	var cancel context.CancelFunc
	for _, j := range s.jobs {
		if j.snap.ID == jobID && isActivePhase(j.snap.Phase) {
			cancel = j.cancel
			break
		}
	}
	s.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (s *Service) remoteForJob() (*corecatalog.RemoteClient, error) {
	if s.cfg.WallClockReady != nil && !s.cfg.WallClockReady() {
		return nil, errors.New("wall clock not synchronized yet")
	}
	if s.cfg.Remote == nil {
		return nil, errors.New("catalog network client unavailable")
	}
	return s.cfg.Remote()
}

func (s *Service) startJob(kind, sourceID, targetID, label string, run func(context.Context, string) error) (rooms.CatalogJobItem, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return rooms.CatalogJobItem{}, errors.New("catalog service closed")
	}
	for _, j := range s.jobs {
		if isActivePhase(j.snap.Phase) && j.snap.Kind == kind && j.snap.TargetID == targetID {
			snap := j.snap
			s.mu.Unlock()
			return snap, nil
		}
	}
	s.nextJobSeq++
	id := fmt.Sprintf("native-job-%d", s.nextJobSeq)
	jctx, cancel := context.WithCancel(s.ctx)
	rec := &jobRecord{
		snap: rooms.CatalogJobItem{
			ID:       id,
			Kind:     kind,
			SourceID: sourceID,
			TargetID: targetID,
			Label:    label,
			Phase:    "queued",
		},
		cancel: cancel,
	}
	s.jobs = append(s.jobs, rec)
	s.pruneJobsLocked()
	initial := rec.snap
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer cancel()
		err := run(jctx, id)
		s.mu.Lock()
		for _, j := range s.jobs {
			if j.snap.ID != id {
				continue
			}
			switch {
			case err == nil:
				j.snap.Phase = "done"
				if j.snap.Total > 0 {
					j.snap.Downloaded = j.snap.Total
				}
			case errors.Is(err, context.Canceled) || jctx.Err() != nil:
				j.snap.Phase = "cancelled"
				j.snap.Error = "cancelled"
			default:
				j.snap.Phase = "failed"
				j.snap.Error = err.Error()
			}
			j.cancel = nil
			break
		}
		s.mu.Unlock()
		if err != nil {
			s.logf("job=%s kind=%s target=%s err=%v", id, kind, targetID, err)
		}
	}()
	return initial, nil
}

func (s *Service) updateJob(jobID, phase string, downloaded, total int64) {
	s.mu.Lock()
	for _, j := range s.jobs {
		if j.snap.ID == jobID {
			j.snap.Phase = phase
			j.snap.Downloaded = downloaded
			j.snap.Total = total
			break
		}
	}
	s.mu.Unlock()
}

func (s *Service) setJobPackageIDLocked(jobID, pkgID string) {
	for _, j := range s.jobs {
		if j.snap.ID == jobID {
			j.snap.PackageID = pkgID
			break
		}
	}
}

func (s *Service) pruneJobsLocked() {
	if len(s.jobs) <= maxRetainedJobs {
		return
	}
	drop := len(s.jobs) - maxRetainedJobs
	next := make([]*jobRecord, 0, len(s.jobs))
	for _, j := range s.jobs {
		if drop > 0 && !isActivePhase(j.snap.Phase) {
			drop--
			continue
		}
		next = append(next, j)
	}
	s.jobs = next
}

func isActivePhase(phase string) bool {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "queued", "downloading", "verifying", "wrapping", "installing":
		return true
	default:
		return false
	}
}

func validRemoteURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
