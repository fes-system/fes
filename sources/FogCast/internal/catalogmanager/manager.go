// Package catalogmanager coordinates remote Catalog v2 refreshes and
// non-blocking background installations of cores, rooms, and themes.
package catalogmanager

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

type JobKind string

const (
	JobCore  JobKind = "core"
	JobRoom  JobKind = "room"
	JobTheme JobKind = "theme"
)

type JobPhase string

const (
	PhaseQueued      JobPhase = "queued"
	PhaseDownloading JobPhase = "downloading"
	PhaseVerifying   JobPhase = "verifying"
	PhaseWrapping    JobPhase = "wrapping"
	PhaseInstalling  JobPhase = "installing"
	PhaseReady       JobPhase = "ready"
	PhaseFailed      JobPhase = "failed"
	PhaseCanceled    JobPhase = "canceled"
)

type JobSnapshot struct {
	ID         string    `json:"id"`
	Kind       JobKind   `json:"kind"`
	SourceID   string    `json:"source_id,omitempty"`
	TargetID   string    `json:"target_id"`
	Label      string    `json:"label"`
	Phase      JobPhase  `json:"phase"`
	Downloaded int64     `json:"downloaded"`
	Total      int64     `json:"total"`
	Error      string    `json:"error,omitempty"`
	PackageID  string    `json:"package_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type SourceState struct {
	Source    corecatalog.Source
	Index     *corecatalog.IndexV2
	FromCache bool
	Error     string
	UpdatedAt time.Time
}

type CoreInstaller interface {
	InstallAndSelect(ctx context.Context, coreID string, archive []byte, inspection corepackage.Inspection, videoParts []corepackage.FactoryVideoPart) error
}

type Config struct {
	Remote *corecatalog.RemoteClient
	Cores  CoreInstaller
	// CoreInfo, when set, records each installed core's catalog entry.
	CoreInfo    *coreinfo.Store
	RoomsDir    string
	ThemesDir   string
	WorkDir     string
	Sources     []corecatalog.Source
	Concurrency int
	// Software, when set, lets the manager install kit software releases
	// from official sources.
	Software SoftwareKit
	// OSImages and OSImageDir, when both set, let the manager stage OS
	// images from official sources (ADR 0012). Images stream straight into
	// the kit's release store; OSImageDir keeps only the small record of
	// images the kit has tried, on persistent storage.
	OSImages   OSImageKit
	OSImageDir string
	// Firmware, when set, installs each core's catalog firmware with the
	// core (ADR 0014).
	Firmware FirmwareKit
	// StarterGames, when set, installs starter games the person picks.
	StarterGames StarterGameKit
}

type jobEntry struct {
	snap   JobSnapshot
	cancel context.CancelFunc
}

type stagingLock struct {
	mu   sync.Mutex
	refs int
}

type Manager struct {
	remote      *corecatalog.RemoteClient
	cores       CoreInstaller
	software    SoftwareKit
	osImages    OSImageKit
	osImageDir  string
	firmware    FirmwareKit
	starter     StarterGameKit
	osImageMu   sync.Mutex
	coreInfo    *coreinfo.Store
	roomsDir    string
	themesDir   string
	workDir     string
	ownsWorkDir bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	sem    chan struct{}

	nextID atomic.Uint64

	mu        sync.RWMutex
	sourceGen uint64
	sources   []SourceState
	jobs      map[string]*jobEntry
	closed    bool
	// softwareUnusable holds kit software entries whose bundle turned out
	// to be built for another base image.
	softwareUnusable map[string]bool

	stageMu      sync.Mutex
	stageLocks   map[string]*stagingLock
	roomDigestMu sync.Mutex
}

func New(cfg Config) (*Manager, error) {
	remote := cfg.Remote
	if remote == nil {
		remote = &corecatalog.RemoteClient{}
	}
	workDir := strings.TrimSpace(cfg.WorkDir)
	ownsWorkDir := false
	if workDir == "" {
		dir, err := os.MkdirTemp("", "fogcast-catalog-*")
		if err != nil {
			return nil, err
		}
		workDir = dir
		ownsWorkDir = true
	} else if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}
	conc := cfg.Concurrency
	if conc < 1 {
		conc = 2
	}
	states := make([]SourceState, 0, len(cfg.Sources))
	for _, src := range cfg.Sources {
		states = append(states, SourceState{Source: src})
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		remote:      remote,
		cores:       cfg.Cores,
		software:    cfg.Software,
		osImages:    cfg.OSImages,
		osImageDir:  strings.TrimSpace(cfg.OSImageDir),
		firmware:    cfg.Firmware,
		starter:     cfg.StarterGames,
		coreInfo:    cfg.CoreInfo,
		roomsDir:    strings.TrimSpace(cfg.RoomsDir),
		themesDir:   strings.TrimSpace(cfg.ThemesDir),
		workDir:     workDir,
		ownsWorkDir: ownsWorkDir,
		ctx:         ctx,
		cancel:      cancel,
		sem:         make(chan struct{}, conc),
		sources:     states,
		jobs:        make(map[string]*jobEntry),
		stageLocks:  make(map[string]*stagingLock),
	}, nil
}

// RefreshSources fetches and verifies every enabled catalog source, updating
// the manager's in-memory index snapshot.
func (m *Manager) RefreshSources(ctx context.Context) []SourceState {
	m.mu.RLock()
	gen := m.sourceGen
	snapshot := make([]SourceState, len(m.sources))
	copy(snapshot, m.sources)
	m.mu.RUnlock()

	for i := range snapshot {
		st := &snapshot[i]
		if !st.Source.Enabled {
			continue
		}
		idx, fromCache, err := m.remote.FetchIndex(ctx, st.Source)
		st.UpdatedAt = time.Now()
		if err != nil {
			st.Error = err.Error()
			st.FromCache = false
			st.Index = nil
			continue
		}
		idxCopy := idx
		st.Index = &idxCopy
		st.FromCache = fromCache
		st.Error = ""
	}

	m.mu.Lock()
	if m.sourceGen == gen {
		for i := range m.sources {
			for _, updated := range snapshot {
				if m.sources[i].Source.ID == updated.Source.ID && m.sources[i].Source.Channel == updated.Source.Channel {
					m.sources[i] = updated
					break
				}
			}
		}
	}
	out := m.copySourcesLocked()
	m.mu.Unlock()
	return out
}

func (m *Manager) Sources() []SourceState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.copySourcesLocked()
}

// SetChannel updates the active release channel across configured catalog
// sources. The experimental cores feed has one channel and keeps it.
func (m *Manager) SetChannel(channel string) {
	if m == nil {
		return
	}
	ch := normalizeSourceChannel(channel)
	m.mu.Lock()
	m.sourceGen++
	for i := range m.sources {
		if m.sources[i].Source.ID == corecatalog.ExperimentalSourceID {
			continue
		}
		m.sources[i].Source.Channel = ch
		m.sources[i].Index = nil
		m.sources[i].FromCache = false
		m.sources[i].Error = ""
	}
	m.mu.Unlock()
}

var validCustomSourceIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func normalizeSourceChannel(channel string) string {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "experimental", "nightly":
		return strings.ToLower(strings.TrimSpace(channel))
	default:
		return "stable"
	}
}

func validateSourceBaseURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", errors.New("catalog source URL or directory is required")
	}
	if strings.HasPrefix(u, "https://") {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" {
			return "", fmt.Errorf("invalid catalog source URL %q", raw)
		}
		return u, nil
	}
	if !filepath.IsAbs(u) {
		return "", fmt.Errorf("catalog source URL %q must be https:// or an existing absolute directory", raw)
	}
	clean := filepath.Clean(u)
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("catalog source URL %q must be https:// or an existing absolute directory", raw)
	}
	return clean, nil
}

// AddSource registers a non-official signed Catalog v2 source at runtime.
func (m *Manager) AddSource(src corecatalog.Source) error {
	if m == nil {
		return errors.New("catalog manager unavailable")
	}
	id := strings.ToLower(strings.TrimSpace(src.ID))
	if !validCustomSourceIDRE.MatchString(id) {
		return fmt.Errorf("invalid catalog source ID %q", src.ID)
	}
	if id == corecatalog.OfficialSourceID || id == corecatalog.ExperimentalSourceID {
		return errors.New("cannot add or replace a built-in catalog source")
	}
	baseURL, err := validateSourceBaseURL(src.BaseURL)
	if err != nil {
		return err
	}
	if len(src.PublicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("catalog source %q requires a %d-byte Ed25519 public key", id, ed25519.PublicKeySize)
	}
	label := strings.TrimSpace(src.Label)
	if label == "" {
		label = id
	}
	cleanSrc := corecatalog.Source{
		ID:          id,
		Label:       label,
		BaseURL:     baseURL,
		ChannelURLs: src.ChannelURLs,
		Channel:     normalizeSourceChannel(src.Channel),
		PublicKey:   append(ed25519.PublicKey(nil), src.PublicKey...),
		Official:    false,
		Enabled:     src.Enabled,
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("catalog manager is closed")
	}
	for _, st := range m.sources {
		if strings.EqualFold(st.Source.ID, id) {
			return fmt.Errorf("catalog source %q already exists", id)
		}
	}
	m.sourceGen++
	m.sources = append(m.sources, SourceState{Source: cleanSrc})
	return nil
}

// SetSourceEnabled enables or disables a configured catalog source.
func (m *Manager) SetSourceEnabled(id string, enabled bool) error {
	if m == nil {
		return errors.New("catalog manager unavailable")
	}
	id = strings.TrimSpace(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("catalog manager is closed")
	}
	for i := range m.sources {
		if m.sources[i].Source.ID == id {
			m.sourceGen++
			m.sources[i].Source.Enabled = enabled
			m.sources[i].Index = nil
			m.sources[i].FromCache = false
			m.sources[i].Error = ""
			return nil
		}
	}
	return fmt.Errorf("catalog source %q not found", id)
}

// RemoveSource deletes a custom catalog source; official sources are protected.
func (m *Manager) RemoveSource(id string) error {
	if m == nil {
		return errors.New("catalog manager unavailable")
	}
	id = strings.TrimSpace(id)
	if id == corecatalog.OfficialSourceID {
		return errors.New("official catalog source cannot be removed")
	}
	if id == corecatalog.ExperimentalSourceID {
		return errors.New("built-in catalog source can be turned off, not removed")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("catalog manager is closed")
	}
	for i := range m.sources {
		if m.sources[i].Source.ID == id {
			if m.sources[i].Source.Official {
				return errors.New("official catalog source cannot be removed")
			}
			m.sourceGen++
			m.sources = append(m.sources[:i], m.sources[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("catalog source %q not found", id)
}

func (m *Manager) copySourcesLocked() []SourceState {
	out := make([]SourceState, len(m.sources))
	copy(out, m.sources)
	return out
}

func (m *Manager) IndexFor(sourceID string) (corecatalog.IndexV2, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, st := range m.sources {
		if st.Source.ID == sourceID && st.Index != nil {
			return *st.Index, true
		}
	}
	return corecatalog.IndexV2{}, false
}

func (m *Manager) sourceByID(sourceID string) (corecatalog.Source, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, st := range m.sources {
		if st.Source.ID == sourceID {
			return st.Source, true
		}
	}
	return corecatalog.Source{}, false
}

// EnqueueCore schedules a background download/verify/wrap/install for entry.
func (m *Manager) EnqueueCore(sourceID string, entry corecatalog.CoreV2) (JobSnapshot, error) {
	if m.cores == nil {
		return JobSnapshot{}, errors.New("catalog manager: core installer is not configured")
	}
	src, ok := m.sourceByID(sourceID)
	if !ok {
		return JobSnapshot{}, fmt.Errorf("catalog manager: unknown source %q", sourceID)
	}
	return m.startJob(JobCore, sourceID, entry.CoreID, entry.Label, func(ctx context.Context, id string) error {
		tmpDir, releaseStage, err := m.acquireStagingDir(JobCore, sourceID, entry.CoreID, coreArtifactDigest(entry))
		if err != nil {
			return err
		}
		defer releaseStage()

		archive, ins, err := m.remote.FetchAndWrapCore(ctx, src, entry, tmpDir, func(stage string, d, tot int64) {
			phase := PhaseDownloading
			switch stage {
			case "verifying":
				phase = PhaseVerifying
			case "wrapping":
				phase = PhaseWrapping
			}
			m.updateJobProgress(id, phase, d, tot)
		})
		if err != nil {
			return err
		}
		var videoParts []corepackage.FactoryVideoPart
		if len(entry.Artifact.VideoParts) > 0 {
			videoParts, err = m.remote.FetchAndAdmitVideoParts(ctx, src, entry, archive, tmpDir, func(stage string, d, tot int64) {
				phase := PhaseDownloading
				if stage == "verifying" {
					phase = PhaseVerifying
				}
				m.updateJobProgress(id, phase, d, tot)
			})
			if err != nil {
				return err
			}
		}
		m.updateJobProgress(id, PhaseInstalling, ins.Descriptor.Payload.Size, ins.Descriptor.Payload.Size)
		if err := m.cores.InstallAndSelect(ctx, entry.CoreID, archive, ins, videoParts); err != nil {
			return err
		}
		if err := m.recordCoreInfo(sourceID, ins.PackageID, entry); err != nil {
			return err
		}
		if idx, ok := m.IndexFor(sourceID); ok {
			have, wanted, err := m.heldFirmware(ctx, idx, entry.CoreID)
			if err == nil && wanted {
				err = m.installFirmware(ctx, src, idx, entry.CoreID, have)
			}
			if err != nil {
				return fmt.Errorf("catalog manager: core installed but its firmware was not: %w", err)
			}
		}
		m.fetchCoreIcon(ctx, src, entry)
		m.setJobPackageID(id, ins.PackageID)
		_ = os.RemoveAll(tmpDir)
		return nil
	})
}

// recordCoreInfo keeps the verified catalog entry of a core that has just
// installed and been selected. A failed write fails the job, so a ready core
// always has its entry.
func (m *Manager) recordCoreInfo(sourceID, packageID string, entry corecatalog.CoreV2) error {
	if m.coreInfo == nil {
		return nil
	}
	if err := m.coreInfo.Put(coreinfo.Entry{SourceID: sourceID, PackageID: packageID, Installed: true, Core: entry}); err != nil {
		return fmt.Errorf("catalog manager: core installed but its catalog entry was not recorded: %w", err)
	}
	return nil
}

// RecordInstalledCores records the catalog entry of installed cores that
// were not installed through this manager, such as factory cores or cores
// installed before entries were kept. installed maps core id to package id.
// ctx bounds the icon downloads that recording starts.
// platform is the target's platform. A record of the installed package is only
// refreshed from its own source. For another package, or an unrecorded core, a
// source that lists the exact package wins, then the recorded source, then the
// first loaded index with a matching entry (see corecatalog.InstalledEntry).
// A recorded core that no loaded index names is still marked installed.
func (m *Manager) RecordInstalledCores(ctx context.Context, installed map[string]string, platform string) error {
	if m.coreInfo == nil || len(installed) == 0 {
		return nil
	}
	states := m.Sources()
	var errs []error
	// What the kit holds of each source's firmware, read once per call.
	held := map[string]map[string]string{}
	for coreID, packageID := range installed {
		existing, have, err := m.coreInfo.Get(coreID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if have && !existing.Installed {
			marked := existing
			marked.Installed = true
			current, err := m.refreshCoreInfo(existing, true, marked)
			if err != nil {
				errs = append(errs, err)
			}
			if err != nil || !current {
				continue
			}
			existing = marked
		}
		from := ""
		if have {
			from = existing.SourceID
		}
		if !have || existing.PackageID != packageID {
			if exact := sourceListing(states, coreID, packageID, from); exact != "" {
				from = exact
			}
		}
		for _, st := range states {
			if st.Index == nil || (from != "" && from != st.Source.ID) {
				continue
			}
			entry, ok := corecatalog.InstalledEntry(*st.Index, coreID, packageID, platform)
			if !ok {
				continue
			}
			next := coreinfo.Entry{SourceID: st.Source.ID, PackageID: packageID, Installed: true, Core: entry}
			if !have || !reflect.DeepEqual(existing, next) {
				current, err := m.refreshCoreInfo(existing, have, next)
				if err != nil {
					errs = append(errs, err)
				}
				if err != nil || !current {
					break
				}
			}
			m.fetchCoreIcon(ctx, st.Source, entry)
			if err := m.recordedCoreFirmware(ctx, st, coreID, held); err != nil {
				errs = append(errs, err)
			}
			break
		}
	}
	return errors.Join(errs...)
}

// refreshCoreInfo saves next over the entry it was worked out from. When an
// install or removal has written the core's entry since, that newer entry
// stays and current is false.
func (m *Manager) refreshCoreInfo(from coreinfo.Entry, had bool, next coreinfo.Entry) (current bool, err error) {
	err = m.coreInfo.Update(next.Core.CoreID, func(now coreinfo.Entry, ok bool, readErr error) (coreinfo.Entry, bool) {
		current = readErr == nil && ok == had && reflect.DeepEqual(now, from)
		return next, current
	})
	return current, err
}

// sourceListing is the loaded source that lists this exact package of a core,
// preferred when it is one of several, or "" when none does.
func sourceListing(states []SourceState, coreID, packageID, preferred string) string {
	found := ""
	for _, st := range states {
		if st.Index == nil || packageID == "" || (found != "" && st.Source.ID != preferred) {
			continue
		}
		for _, core := range st.Index.Cores {
			if core.CoreID == coreID && core.Artifact.PackageID == packageID {
				found = st.Source.ID
				break
			}
		}
	}
	return found
}

// followedSource is the source whose row of coreID stands for the installed
// package, and whether that source's package is an update when it differs.
// A core follows the source it was installed from while that source lists it.
// Another source's build of the same core is a separate choice, not an update.
// lists maps each loaded source, in order, to the package it lists.
func (m *Manager) followedSource(coreID, packageID string, lists []listedPackage) (sourceID string, updates bool) {
	if len(lists) == 0 {
		return "", false
	}
	if m.coreInfo != nil {
		if e, ok, err := m.coreInfo.Get(coreID); err == nil && ok && e.PackageID == packageID {
			for _, l := range lists {
				if l.sourceID == e.SourceID {
					return l.sourceID, true
				}
			}
			for _, st := range m.Sources() {
				if st.Source.ID == e.SourceID && st.Source.Enabled && st.Index == nil {
					// Its list could not be read now, so another source's
					// package must not be offered over it.
					return lists[0].sourceID, false
				}
			}
		}
	}
	for _, l := range lists {
		if l.packageID == packageID {
			return l.sourceID, true
		}
	}
	return lists[0].sourceID, true
}

type listedPackage struct{ sourceID, packageID string }

// fetchCoreIcon downloads the icon a recorded core's catalog entry names
// into the core info store, where the launcher draws it on Home. An icon is
// decoration: a failure leaves the core drawn by its mark, and the next
// record of the core tries again. A file that already matches is kept.
// Each download is bounded by coreIconTimeout as well as ctx, so a stalled
// icon never holds up a catalog refresh or install job.
func (m *Manager) fetchCoreIcon(ctx context.Context, src corecatalog.Source, entry corecatalog.CoreV2) {
	if m.coreInfo == nil || entry.Icon == nil || ctx == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, coreIconTimeout)
	defer cancel()
	p, err := m.coreInfo.IconPath(entry.CoreID)
	if err != nil {
		return
	}
	_ = m.remote.DownloadBlob(ctx, src.ResolvedBaseURL(), entry.Icon.URL, entry.Icon.SHA256, entry.Icon.Size, p, nil)
}

// coreIconTimeout bounds one core icon download; icons are at most 4 MiB.
const coreIconTimeout = 30 * time.Second

func coreArtifactDigest(entry corecatalog.CoreV2) string {
	if entry.Artifact.Kind == corecatalog.ArtifactMiSTerRBFRecipe {
		return entry.Artifact.RBFSHA256
	}
	return entry.Artifact.SHA256
}

func (m *Manager) acquireStagingDir(kind JobKind, sourceID, targetID, digest string) (string, func(), error) {
	identity := sha256.Sum256([]byte(string(kind) + "\x00" + sourceID + "\x00" + targetID + "\x00" + digest))
	key := hex.EncodeToString(identity[:])
	dir := filepath.Join(m.workDir, "downloads", key)

	m.stageMu.Lock()
	if m.stageLocks == nil {
		m.stageLocks = make(map[string]*stagingLock)
	}
	lock := m.stageLocks[key]
	if lock == nil {
		lock = &stagingLock{}
		m.stageLocks[key] = lock
	}
	lock.refs++
	m.stageMu.Unlock()

	lock.mu.Lock()
	release := func() {
		lock.mu.Unlock()
		m.stageMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(m.stageLocks, key)
		}
		m.stageMu.Unlock()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		release()
		return "", nil, fmt.Errorf("catalog manager: create download staging directory: %w", err)
	}
	return dir, release, nil
}

// EnqueueLocalRBF matches raw .rbf bytes against known mister-rbf-recipe
// entries across loaded catalog sources, wraps them, and installs the core.
func (m *Manager) EnqueueLocalRBF(platform string, rbf []byte) (JobSnapshot, error) {
	if m.cores == nil {
		return JobSnapshot{}, errors.New("catalog manager: core installer is not configured")
	}
	var matched *corecatalog.CoreV2
	var sourceID string
	m.mu.RLock()
	for _, st := range m.sources {
		if st.Index == nil {
			continue
		}
		if entry, ok := corecatalog.MatchLocalRBF(*st.Index, platform, rbf); ok {
			matched = &entry
			sourceID = st.Source.ID
			break
		}
	}
	m.mu.RUnlock()
	if matched == nil {
		return JobSnapshot{}, errors.New("catalog manager: local rbf did not match any known catalog recipe")
	}
	rbfCopy := bytes.Clone(rbf)
	entry := *matched
	return m.startJob(JobCore, sourceID, entry.CoreID, entry.Label, func(ctx context.Context, id string) error {
		m.updateJobProgress(id, PhaseWrapping, int64(len(rbfCopy)), int64(len(rbfCopy)))
		archive, ins, err := corecatalog.WrapMiSTerRBF(entry, rbfCopy)
		if err != nil {
			return err
		}
		m.updateJobProgress(id, PhaseInstalling, int64(len(rbfCopy)), int64(len(rbfCopy)))
		if err := m.cores.InstallAndSelect(ctx, entry.CoreID, archive, ins, nil); err != nil {
			return err
		}
		if err := m.recordCoreInfo(sourceID, ins.PackageID, entry); err != nil {
			return err
		}
		if src, ok := m.sourceByID(sourceID); ok {
			m.fetchCoreIcon(ctx, src, entry)
		}
		m.setJobPackageID(id, ins.PackageID)
		return nil
	})
}

// EnqueueRoom schedules a background room pack download and atomic installation.
func (m *Manager) EnqueueRoom(sourceID string, room corecatalog.RoomV2) (JobSnapshot, error) {
	if m.roomsDir == "" {
		return JobSnapshot{}, errors.New("catalog manager: rooms directory is not configured")
	}
	src, ok := m.sourceByID(sourceID)
	if !ok {
		return JobSnapshot{}, fmt.Errorf("catalog manager: unknown source %q", sourceID)
	}
	return m.startJob(JobRoom, sourceID, room.ID, room.Title, func(ctx context.Context, id string) error {
		tmpDir, releaseStage, err := m.acquireStagingDir(JobRoom, sourceID, room.ID, room.SHA256)
		if err != nil {
			return err
		}
		defer releaseStage()

		zipPath := filepath.Join(tmpDir, room.ID+".zip")
		err = m.remote.DownloadBlob(ctx, src.ResolvedBaseURL(), room.URL, room.SHA256, room.Size, zipPath, func(d, tot int64) {
			m.updateJobProgress(id, PhaseDownloading, d, tot)
		})
		if err != nil {
			return err
		}
		m.updateJobProgress(id, PhaseInstalling, room.Size, room.Size)
		pack, err := rooms.InstallExpected(m.roomsDir, zipPath, room.ID)
		if err != nil {
			return err
		}
		if pack.ID != room.ID {
			return fmt.Errorf("installed room id %q does not match catalog id %q", pack.ID, room.ID)
		}
		if err := m.recordInstalledRoomDigest(pack.ID, pack.Revision, room.SHA256); err != nil {
			return err
		}
		_ = os.RemoveAll(tmpDir)
		return nil
	})
}

// EnqueueTheme schedules a background theme pack download and installation.
func (m *Manager) EnqueueTheme(sourceID string, th corecatalog.ThemeV2) (JobSnapshot, error) {
	if m.themesDir == "" {
		return JobSnapshot{}, errors.New("catalog manager: themes directory is not configured")
	}
	src, ok := m.sourceByID(sourceID)
	if !ok {
		return JobSnapshot{}, fmt.Errorf("catalog manager: unknown source %q", sourceID)
	}
	return m.startJob(JobTheme, sourceID, th.ID, th.Title, func(ctx context.Context, id string) error {
		tmpDir, releaseStage, err := m.acquireStagingDir(JobTheme, sourceID, th.ID, th.SHA256)
		if err != nil {
			return err
		}
		defer releaseStage()

		urlPath := th.URL
		if parsed, err := url.Parse(th.URL); err == nil {
			urlPath = parsed.Path
		}
		ext := strings.ToLower(path.Ext(urlPath))
		if ext != ".json" {
			ext = ".toml"
		}
		themePath := filepath.Join(tmpDir, th.ID+ext)
		err = m.remote.DownloadBlob(ctx, src.ResolvedBaseURL(), th.URL, th.SHA256, th.Size, themePath, func(d, tot int64) {
			m.updateJobProgress(id, PhaseDownloading, d, tot)
		})
		if err != nil {
			return err
		}
		m.updateJobProgress(id, PhaseInstalling, th.Size, th.Size)
		data, err := os.ReadFile(themePath)
		if err != nil {
			return err
		}
		_, err = theme.InstallTheme(m.themesDir, th.ID, data, ext)
		if err == nil {
			_ = os.RemoveAll(tmpDir)
		}
		return err
	})
}

func isActiveJobPhase(phase JobPhase) bool {
	switch phase {
	case PhaseQueued, PhaseDownloading, PhaseVerifying, PhaseWrapping, PhaseInstalling:
		return true
	default:
		return false
	}
}

func (m *Manager) startJob(kind JobKind, sourceID, targetID, label string, run func(context.Context, string) error) (JobSnapshot, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return JobSnapshot{}, errors.New("catalog manager: closed")
	}
	for _, existing := range m.jobs {
		if existing != nil && isActiveJobPhase(existing.snap.Phase) &&
			existing.snap.Kind == kind && existing.snap.TargetID == targetID {
			snap := existing.snap
			m.mu.Unlock()
			return snap, nil
		}
	}
	id := fmt.Sprintf("job-%d", m.nextID.Add(1))
	now := time.Now()
	jobCtx, jobCancel := context.WithCancel(m.ctx)
	entry := &jobEntry{
		snap: JobSnapshot{
			ID:        id,
			Kind:      kind,
			SourceID:  sourceID,
			TargetID:  targetID,
			Label:     label,
			Phase:     PhaseQueued,
			CreatedAt: now,
			UpdatedAt: now,
		},
		cancel: jobCancel,
	}
	m.jobs[id] = entry
	snap := entry.snap
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		defer jobCancel()
		select {
		case m.sem <- struct{}{}:
		case <-jobCtx.Done():
			m.finishJob(id, PhaseCanceled, jobCtx.Err())
			return
		}
		defer func() { <-m.sem }()

		if err := jobCtx.Err(); err != nil {
			m.finishJob(id, PhaseCanceled, err)
			return
		}
		err := run(jobCtx, id)
		if err != nil {
			if errors.Is(err, context.Canceled) || jobCtx.Err() != nil {
				m.finishJob(id, PhaseCanceled, err)
				return
			}
			m.finishJob(id, PhaseFailed, err)
			return
		}
		m.finishJob(id, PhaseReady, nil)
	}()

	return snap, nil
}

func (m *Manager) updateJobProgress(id string, phase JobPhase, downloaded, total int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.jobs[id]; ok {
		j.snap.Phase = phase
		j.snap.Downloaded = downloaded
		j.snap.Total = total
		j.snap.UpdatedAt = time.Now()
	}
}

func (m *Manager) setJobPackageID(id, packageID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.jobs[id]; ok {
		j.snap.PackageID = packageID
		j.snap.UpdatedAt = time.Now()
	}
}

func (m *Manager) finishJob(id string, phase JobPhase, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.jobs[id]; ok {
		j.snap.Phase = phase
		if err != nil {
			j.snap.Error = playerError(err)
		}
		if phase == PhaseFailed {
			// The screen has room for one line of this, and a restart loses it.
			fmt.Fprintf(os.Stderr, "catalog: %s %s from %s failed: %v\n", j.snap.Kind, j.snap.TargetID, j.snap.SourceID, err)
		}
		j.snap.UpdatedAt = time.Now()
	}
}

// playerError is err without the address of a request that got no answer. The
// address of a download is wider than the screen, and the reason follows it.
func playerError(err error) string {
	text := err.Error()
	var request *url.Error
	if errors.As(err, &request) && request.Err != nil {
		text = strings.Replace(text, request.Error(), request.Err.Error(), 1)
	}
	return text
}

func (m *Manager) Cancel(jobID string) bool {
	m.mu.RLock()
	j, ok := m.jobs[jobID]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	j.cancel()
	return true
}

func (m *Manager) Job(jobID string) (JobSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return JobSnapshot{}, false
	}
	return j.snap, true
}

func (m *Manager) Jobs() []JobSnapshot {
	m.mu.RLock()
	out := make([]JobSnapshot, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j.snap)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.wg.Wait()
	if m.ownsWorkDir {
		return os.RemoveAll(m.workDir)
	}
	return nil
}
