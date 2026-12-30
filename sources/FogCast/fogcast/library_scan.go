package fogcast

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

const defaultSuggestionMaxCount = 500

// LibraryScanRoot reports the current state and counts of one configured
// library root during or after an async scan.
type LibraryScanRoot struct {
	RootID       string          `json:"root_id"`
	System       protocol.System `json:"system"`
	State        string          `json:"state"`
	Checked      int             `json:"checked"`
	Games        int             `json:"games"`
	Added        int             `json:"added"`
	Updated      int             `json:"updated"`
	Unchanged    int             `json:"unchanged"`
	Invalid      int             `json:"invalid"`
	Missing      int             `json:"missing"`
	Unrecognised int             `json:"unrecognised"`
	Offline      bool            `json:"offline,omitempty"`
	Reason       string          `json:"reason,omitempty"`
}

// LibraryScanStatus describes the active or most recent catalog scan.
type LibraryScanStatus struct {
	Generation  int64             `json:"generation"`
	Running     bool              `json:"running"`
	StartedAt   string            `json:"started_at,omitempty"`
	CompletedAt string            `json:"completed_at,omitempty"`
	Error       string            `json:"error,omitempty"`
	Roots       []LibraryScanRoot `json:"roots"`
	// LibraryRevision moves when a scan adds, updates or loses games, also
	// while it is still reading a folder, or a game is removed. It does not move for a scan that found no change.
	LibraryRevision int64 `json:"library_revision"`
}

// LibraryFolderSuggestion describes an existing directory that matches a
// family's canonical folder aliases and contains matching files.
type LibraryFolderSuggestion struct {
	System       protocol.System `json:"system"`
	Label        string          `json:"label"`
	Path         string          `json:"path"`
	RelPath      string          `json:"rel_path"`
	GameCount    int             `json:"game_count"`
	AlreadyAdded bool            `json:"already_added"`
}

type progressServiceScanner interface {
	ScanWithProgress(context.Context, []catalog.Root, func(catalog.ScanProgress)) (catalog.ScanReport, error)
}

func cloneLibraryScanStatus(status LibraryScanStatus) LibraryScanStatus {
	copy := status
	if status.Roots == nil {
		copy.Roots = []LibraryScanRoot{}
	} else {
		copy.Roots = append([]LibraryScanRoot(nil), status.Roots...)
	}
	return copy
}

func initialScanRoots(roots []catalog.Root, state string) []LibraryScanRoot {
	out := make([]LibraryScanRoot, 0, len(roots))
	for _, root := range roots {
		out = append(out, LibraryScanRoot{
			RootID: root.ID,
			System: root.System,
			State:  state,
		})
	}
	return out
}

func rootStatusFromReport(report catalog.RootReport) LibraryScanRoot {
	state := "done"
	if report.Offline {
		state = "offline"
	}
	games := max(0, report.Added+report.Updated+report.Unchanged-report.Invalid)
	return LibraryScanRoot{
		RootID:       report.RootID,
		System:       report.System,
		State:        state,
		Checked:      report.Added + report.Updated + report.Unchanged + report.Unrecognised,
		Games:        games,
		Added:        report.Added,
		Updated:      report.Updated,
		Unchanged:    report.Unchanged,
		Invalid:      report.Invalid,
		Missing:      report.Missing,
		Unrecognised: report.Unrecognised,
		Offline:      report.Offline,
		Reason:       report.Reason,
	}
}

// StartLibraryScan starts an asynchronous scan of the configured library roots,
// or returns the active scan status if one is already running. The games
// places are listed again too, which can add and remove roots.
func (s *Service) StartLibraryScan(ctx context.Context) (LibraryScanStatus, error) {
	if s.gamesPlaces != nil {
		s.gamesPlaces.refresh()
	}
	return s.startLibraryScan(ctx, libraryScanScope{all: true})
}

// startLibraryScan starts a background scan of scope, or adds scope to the
// one that is running.
func (s *Service) startLibraryScan(ctx context.Context, scope libraryScanScope) (LibraryScanStatus, error) {
	if err := ctx.Err(); err != nil {
		return LibraryScanStatus{}, err
	}
	if s.scanner == nil {
		return LibraryScanStatus{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.libraryMu.RLock()
	configured := len(s.roots) > 0
	var unread libraryScanScope // the other roots, while none has a result yet
	if !s.lastScanOK && !scope.all {
		for _, root := range s.roots {
			if !scope.reads(root.ID) {
				unread.rootIDs = append(unread.rootIDs, root.ID)
			}
		}
	}
	s.libraryMu.RUnlock()

	s.scanMu.Lock()
	if s.closing {
		s.scanMu.Unlock()
		return LibraryScanStatus{}, canonicalError(protocol.CodeInternal, errCatalogClosing)
	}
	if !configured && !scope.settings && !s.scanActive {
		s.scanStatusMu.Lock()
		next := LibraryScanStatus{
			Generation:  s.scanStatus.Generation + 1,
			Running:     false,
			StartedAt:   now,
			CompletedAt: now,
			Roots:       []LibraryScanRoot{},
		}
		s.scanStatus = next
		snapshot := cloneLibraryScanStatus(next)
		s.scanStatusMu.Unlock()
		s.scanMu.Unlock()
		return snapshot, nil
	}
	s.queueLibraryScanLocked(scope)
	if s.scanActive {
		configured := s.scanRootsStatusLocked(libraryScanScope{})
		s.scanStatusMu.Lock()
		s.showQueuedLibraryScanLocked(configured)
		snapshot := cloneLibraryScanStatus(s.scanStatus)
		s.scanStatusMu.Unlock()
		s.scanMu.Unlock()
		return snapshot, nil
	}
	if s.interruptScan == nil {
		s.scanQueue.rest = s.scanQueue.rest.plus(unread)
	}
	bgCtx, cancel := context.WithCancel(context.Background())
	s.scanActive = true
	s.scanCancel = cancel
	s.scanWG.Add(1)
	rows := s.scanRootsStatusLocked(scope)
	s.scanStatusMu.Lock()
	generation := s.scanStatus.Generation + 1
	s.scanGeneration = generation
	s.scanStatus = LibraryScanStatus{
		Generation: generation,
		Running:    true,
		StartedAt:  now,
		Roots:      rows,
	}
	snapshot := cloneLibraryScanStatus(s.scanStatus)
	s.scanStatusMu.Unlock()
	s.scanMu.Unlock()

	go s.runAsyncLibraryScan(bgCtx, cancel, generation)
	return snapshot, nil
}

func (s *Service) runAsyncLibraryScan(bgCtx context.Context, cancel context.CancelFunc, generation int64) {
	defer func() {
		cancel()
		s.scanMu.Lock()
		if s.scanGeneration == generation {
			s.scanActive = false
			s.scanCancel = nil
		}
		s.scanMu.Unlock()
		s.endCatalogScan()
	}()

	release, err := s.acquireScanAdmission(bgCtx)
	if err != nil {
		s.finishAsyncLibraryScanError(generation, err)
		return
	}
	defer release()

	onProgress := func(p catalog.ScanProgress) {
		s.applyAsyncScanProgress(generation, p)
	}
	for {
		round, scope := s.takeQueuedLibraryScan(bgCtx, generation)
		report, err := s.scanRoots(bgCtx, round, scope, onProgress)
		s.endScanRound()
		if err != nil {
			s.finishAsyncLibraryScanError(generation, err)
			return
		}
		if s.finishAsyncLibraryScanSuccess(generation, report) {
			return
		}
	}
}

func (s *Service) replaceAsyncScanRoots(generation int64, roots []LibraryScanRoot) {
	s.scanStatusMu.Lock()
	defer s.scanStatusMu.Unlock()
	if s.scanStatus.Generation != generation {
		return
	}
	s.scanStatus.Roots = roots
}

func (s *Service) applyAsyncScanProgress(generation int64, p catalog.ScanProgress) {
	s.scanStatusMu.Lock()
	defer s.scanStatusMu.Unlock()
	if s.scanStatus.Generation != generation {
		return
	}
	for i := range s.scanStatus.Roots {
		if s.scanStatus.Roots[i].RootID != p.RootID {
			continue
		}
		if p.Report != nil {
			checked := s.scanStatus.Roots[i].Checked
			updated := rootStatusFromReport(*p.Report)
			if p.Checked > updated.Checked {
				updated.Checked = p.Checked
			} else if checked > updated.Checked {
				updated.Checked = checked
			}
			s.scanStatus.Roots[i] = updated
			return
		}
		if p.Saved {
			s.libraryRevision++
		}
		if p.Games > 0 {
			s.scanStatus.Roots[i].Games = p.Games
		}
		if p.State != "" {
			s.scanStatus.Roots[i].State = p.State
		}
		s.scanStatus.Roots[i].Checked = p.Checked
		s.scanStatus.Roots[i].Unrecognised = p.Unrecognised
		return
	}
}

// finishAsyncLibraryScanSuccess ends the scan, unless another root was asked
// for while it ran: then it reports false and the scan goes on.
func (s *Service) finishAsyncLibraryScanSuccess(generation int64, report catalog.ScanReport) bool {
	byID := make(map[string]catalog.RootReport, len(report.Roots))
	for _, r := range report.Roots {
		byID[r.RootID] = r
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.scanStatusMu.Lock()
	defer s.scanStatusMu.Unlock()
	if s.scanStatus.Generation != generation {
		return true
	}
	if !s.scanQueue.empty() {
		return false
	}
	for i := range s.scanStatus.Roots {
		id := s.scanStatus.Roots[i].RootID
		if r, ok := byID[id]; ok {
			prevChecked := s.scanStatus.Roots[i].Checked
			updated := rootStatusFromReport(r)
			if prevChecked > updated.Checked {
				updated.Checked = prevChecked
			}
			s.scanStatus.Roots[i] = updated
		}
	}
	if s.scanGeneration == generation {
		s.scanActive = false
		s.scanCancel = nil
	}
	s.scanStatus.Running = false
	s.scanStatus.CompletedAt = now
	s.scanStatus.Error = ""
	s.favoriteCopies.look()
	return true
}

func (s *Service) finishAsyncLibraryScanError(generation int64, err error) {
	msg := "library scan failed"
	if errors.Is(err, context.Canceled) {
		msg = "library scan canceled"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.scanStatusMu.Lock()
	defer s.scanStatusMu.Unlock()
	if s.scanStatus.Generation != generation {
		return
	}
	for i := range s.scanStatus.Roots {
		if s.scanStatus.Roots[i].State == "scanning" || s.scanStatus.Roots[i].State == "waiting" {
			s.scanStatus.Roots[i].State = "error"
		}
	}
	if s.scanGeneration == generation {
		s.scanActive = false
		s.scanCancel = nil
	}
	s.scanStatus.Running = false
	s.scanStatus.CompletedAt = now
	s.scanStatus.Error = msg
}

func (s *Service) recordSyncScanStatus(report catalog.ScanReport) {
	now := time.Now().UTC().Format(time.RFC3339)
	roots := make([]LibraryScanRoot, 0, len(report.Roots))
	for _, r := range report.Roots {
		roots = append(roots, rootStatusFromReport(r))
	}
	s.scanStatusMu.Lock()
	defer s.scanStatusMu.Unlock()
	if s.scanStatus.Running {
		return
	}
	s.scanStatus = LibraryScanStatus{
		Generation:  s.scanStatus.Generation + 1,
		Running:     false,
		StartedAt:   now,
		CompletedAt: now,
		Roots:       roots,
	}
}

// LibraryScanStatus returns the current async scan status, or projects the
// latest synchronous ScanReport if no async scan has run in this process.
func (s *Service) LibraryScanStatus() LibraryScanStatus {
	s.scanStatusMu.Lock()
	revision := s.libraryRevision
	if s.scanStatus.Generation > 0 {
		snapshot := cloneLibraryScanStatus(s.scanStatus)
		s.scanStatusMu.Unlock()
		snapshot.LibraryRevision = revision
		return snapshot
	}
	s.scanStatusMu.Unlock()

	s.libraryMu.RLock()
	lastScanOK := s.lastScanOK
	lastRoots := append([]catalog.RootReport(nil), s.lastScan.Roots...)
	s.libraryMu.RUnlock()

	if !lastScanOK {
		return LibraryScanStatus{Roots: []LibraryScanRoot{}, LibraryRevision: revision}
	}
	out := make([]LibraryScanRoot, 0, len(lastRoots))
	for _, r := range lastRoots {
		out = append(out, rootStatusFromReport(r))
	}
	return LibraryScanStatus{Roots: out, LibraryRevision: revision}
}

// libraryChanged moves the library revision.
func (s *Service) libraryChanged() {
	s.scanStatusMu.Lock()
	s.libraryRevision++
	s.scanStatusMu.Unlock()
}

// scanChangedLibrary reports whether a scan added, updated or lost games.
// Missing counts every game a root no longer has, also ones gone before
// the previous scan, so only a change in it counts; a game that comes back
// counts as updated.
func scanChangedLibrary(previous, report catalog.ScanReport) bool {
	missing := make(map[string]int, len(previous.Roots))
	for _, r := range previous.Roots {
		missing[r.RootID] = r.Missing
	}
	for _, r := range report.Roots {
		if r.Added > 0 || r.Updated > 0 || r.Missing != missing[r.RootID] {
			return true
		}
	}
	return false
}

// SuggestLibraryFolders searches configured or inferred parent roots for
// directories matching each system's folder aliases (computer families
// first) and returns deduplicated matches.
func (s *Service) SuggestLibraryFolders(ctx context.Context, system protocol.System, searchRoots []string) ([]LibraryFolderSuggestion, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if system != "" {
		if err := catalog.ValidatePlatform(system); err != nil {
			return nil, canonicalError(protocol.CodeBadRequest, nil)
		}
	}
	configured := s.libraryRootsSnapshot()
	targetSystems := systems.SuggestionSystems()
	if system != "" {
		targetSystems = []protocol.System{system}
	}
	roots := s.resolveSuggestionSearchRoots(searchRoots, configured)

	registry := catalog.DefaultPlatforms()
	suggestions := make([]LibraryFolderSuggestion, 0)
	for _, sys := range targetSystems {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		platform, ok := registry.Lookup(sys)
		if !ok {
			continue
		}
		exts := make([]string, 0, len(platform.Extensions))
		for ext := range platform.Extensions {
			exts = append(exts, ext)
		}
		sort.Strings(exts)

		var sysMatches []LibraryFolderSuggestion
		seenPaths := make(map[string]struct{})
		var seenInfos []os.FileInfo

		for _, searchRoot := range roots {
			matches := systems.MatchSuggestedFolders(searchRoot, sys, nil, exts, defaultSuggestionMaxCount)
			rootBase := filepath.Base(searchRoot)
			for _, m := range matches {
				if m.GameCount <= 0 {
					continue
				}
				cleanPath := filepath.Clean(m.Path)
				if _, dup := seenPaths[cleanPath]; dup {
					continue
				}
				info, statErr := os.Stat(cleanPath)
				if statErr != nil || !info.IsDir() || sameFileInSlice(seenInfos, info) {
					continue
				}
				seenPaths[cleanPath] = struct{}{}
				seenInfos = append(seenInfos, info)

				label := m.RelPath
				if rootBase != "" && rootBase != "." && rootBase != "/" {
					label = rootBase + "/" + m.RelPath
				}
				sysMatches = append(sysMatches, LibraryFolderSuggestion{
					System:       sys,
					Label:        label,
					Path:         cleanPath,
					RelPath:      m.RelPath,
					GameCount:    m.GameCount,
					AlreadyAdded: matchesConfiguredRoot(configured, sys, cleanPath, info),
				})
			}
		}
		sort.Slice(sysMatches, func(i, j int) bool {
			if sysMatches[i].AlreadyAdded != sysMatches[j].AlreadyAdded {
				return !sysMatches[i].AlreadyAdded
			}
			if sysMatches[i].GameCount != sysMatches[j].GameCount {
				return sysMatches[i].GameCount > sysMatches[j].GameCount
			}
			if sysMatches[i].Label != sysMatches[j].Label {
				return sysMatches[i].Label < sysMatches[j].Label
			}
			return sysMatches[i].Path < sysMatches[j].Path
		})
		suggestions = append(suggestions, sysMatches...)
	}
	return suggestions, nil
}

func (s *Service) resolveSuggestionSearchRoots(explicit []string, configured []catalog.Root) []string {
	var raw []string
	switch {
	case len(explicit) > 0:
		raw = explicit
	case len(s.suggestionRoots) > 0:
		raw = s.suggestionRoots
	default:
		for _, lib := range configured {
			// A network share answers every listing slowly, and the folder
			// above a share's games folder is often a whole collection:
			// suggestions don't search there.
			if catalog.OnNetworkShare(lib.Path) {
				continue
			}
			if dir := filepath.Dir(filepath.Clean(lib.Path)); dir != "" && dir != "." {
				raw = append(raw, dir)
			}
		}
		if info, err := os.Stat("/media/fat"); err == nil && info.IsDir() {
			raw = append(raw, "/media/fat")
		}
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	var seenInfos []os.FileInfo
	for _, r := range raw {
		clean := filepath.Clean(strings.TrimSpace(r))
		if clean == "" || clean == "." || clean == "/" || !filepath.IsAbs(clean) || blockprobe.Skips(clean) {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() || sameFileInSlice(seenInfos, info) {
			continue
		}
		seen[clean] = struct{}{}
		seenInfos = append(seenInfos, info)
		out = append(out, clean)
	}
	return out
}

func sameFileInSlice(infos []os.FileInfo, target os.FileInfo) bool {
	for _, prev := range infos {
		if os.SameFile(prev, target) {
			return true
		}
	}
	return false
}

func matchesConfiguredRoot(configured []catalog.Root, system protocol.System, cleanPath string, info os.FileInfo) bool {
	for _, lib := range configured {
		if lib.System != system {
			continue
		}
		if filepath.Clean(lib.Path) == cleanPath {
			return true
		}
		if libInfo, err := os.Stat(lib.Path); err == nil && os.SameFile(libInfo, info) {
			return true
		}
	}
	return false
}

// GamesFolderPlan is what one games folder holding many systems holds (see
// systems.MatchFolders): the folder each system's games are in, and how many
// files FES could not place.
type GamesFolderPlan struct {
	Root     string               `json:"root"`
	Systems  []GamesFolderPlanned `json:"systems"`
	Unplaced int                  `json:"unplaced"`
	// LeftTypes names the commonest types among the unplaced files.
	LeftTypes []string `json:"left_types"`
	// TimedOut: the folder stopped answering, and the plan holds only what
	// was read by then.
	TimedOut bool `json:"timed_out,omitempty"`
}

// GamesFolderPlanned is one system's part of a GamesFolderPlan. Path is the
// folder to add as that system's games folder; Loose says the games sit in
// the root by a file type only that system reads.
type GamesFolderPlanned struct {
	System       protocol.System `json:"system"`
	Path         string          `json:"path"`
	RelPath      string          `json:"rel_path"`
	GameCount    int             `json:"game_count"`
	Loose        bool            `json:"loose"`
	AlreadyAdded bool            `json:"already_added"`
}

// PlanFilesSeen is how many files the plan of root under way has seen, and
// whether there is one.
func (s *Service) PlanFilesSeen(root string) (int, bool) {
	seen, ok := s.planFiles.Load(filepath.Clean(strings.TrimSpace(root)))
	if !ok {
		return 0, false
	}
	return int(seen.(*atomic.Int64).Load()), true
}

// PlanGamesFolder sorts one games folder into systems, by folder name and
// then by file type, without changing anything. root must be an absolute
// folder; the caller adds the planned folders as games folders.
func (s *Service) PlanGamesFolder(ctx context.Context, root string) (GamesFolderPlan, error) {
	if err := ctx.Err(); err != nil {
		return GamesFolderPlan{}, err
	}
	clean := filepath.Clean(strings.TrimSpace(root))
	if clean == "" || !filepath.IsAbs(clean) || clean == "/" || blockprobe.Skips(clean) {
		return GamesFolderPlan{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	if info, err := os.Stat(clean); err != nil || !info.IsDir() {
		return GamesFolderPlan{}, canonicalError(protocol.CodeSourceUnavailable, nil)
	}
	sorter := gameFileSorter()
	seen := new(atomic.Int64)
	s.planFiles.Store(clean, seen)
	defer s.planFiles.CompareAndDelete(clean, seen)
	index := (&systems.Indexer{Sorter: sorter, OnFiles: func(files int) { seen.Store(int64(files)) }}).Index(ctx, clean)
	matches := sorter.MatchFolders(clean, index)
	configured := s.libraryRootsSnapshot()
	out := GamesFolderPlan{Root: clean, Systems: make([]GamesFolderPlanned, 0, len(matches.Systems)), LeftTypes: []string{}, TimedOut: !index.Complete}
	for _, left := range matches.Left {
		out.Unplaced += left.Files
		for _, ext := range left.Types {
			if len(out.LeftTypes) < 3 && !slices.Contains(out.LeftTypes, ext) {
				out.LeftTypes = append(out.LeftTypes, ext)
			}
		}
	}
	for _, m := range matches.Systems {
		path := filepath.Join(clean, filepath.FromSlash(m.Path))
		added := false
		if info, err := os.Stat(path); err == nil {
			added = matchesConfiguredRoot(configured, m.System, path, info)
		}
		out.Systems = append(out.Systems, GamesFolderPlanned{System: m.System, Path: path, RelPath: m.Path,
			GameCount: m.Files, Loose: m.Loose, AlreadyAdded: added})
	}
	sort.SliceStable(out.Systems, func(i, j int) bool { return out.Systems[i].GameCount > out.Systems[j].GameCount })
	return out, nil
}

// gameFileTypes is the systems FES sorts a games folder into, in the order
// it tries them, and the file types of each.
func gameFileTypes() ([]protocol.System, map[protocol.System][]string) {
	registry := catalog.DefaultPlatforms()
	order := systems.SuggestionSystems()
	exts := make(map[protocol.System][]string, len(order))
	for _, sys := range order {
		platform, ok := registry.Lookup(sys)
		if !ok {
			continue
		}
		for ext := range platform.Extensions {
			exts[sys] = append(exts[sys], ext)
		}
		sort.Strings(exts[sys])
	}
	return order, exts
}
