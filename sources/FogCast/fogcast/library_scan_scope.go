package fogcast

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// libraryScanScope says which library roots a scan reads. The zero value
// reads none, which still drops the games of roots no longer configured.
type libraryScanScope struct {
	all     bool
	rootIDs []string
	// settings marks a scan that follows a change of the configured roots:
	// it moves the library revision whatever it finds, because games of a
	// removed or moved root go before anything is read.
	settings bool
}

func (scope libraryScanScope) empty() bool {
	return !scope.all && len(scope.rootIDs) == 0 && !scope.settings
}

func (scope libraryScanScope) reads(rootID string) bool {
	return scope.all || slices.Contains(scope.rootIDs, rootID)
}

// covers reports whether a scan of scope under way does all that want asks
// for. It never covers a change of the configured roots, which it read before.
func (scope libraryScanScope) covers(want libraryScanScope) bool {
	if want.settings || want.all && !scope.all {
		return false
	}
	return !slices.ContainsFunc(want.rootIDs, func(id string) bool { return !scope.reads(id) })
}

func (scope libraryScanScope) plus(other libraryScanScope) libraryScanScope {
	merged := libraryScanScope{all: scope.all || other.all, settings: scope.settings || other.settings}
	merged.rootIDs = append(merged.rootIDs, scope.rootIDs...)
	for _, id := range other.rootIDs {
		if !slices.Contains(merged.rootIDs, id) {
			merged.rootIDs = append(merged.rootIDs, id)
		}
	}
	return merged
}

func (scope libraryScanScope) roots(configured []catalog.Root) []catalog.Root {
	roots := make([]catalog.Root, 0, len(configured))
	for _, root := range configured {
		if scope.reads(root.ID) {
			roots = append(roots, root)
		}
	}
	return roots
}

// changedLibraryRoots is the scan that follows a change of the configured
// roots: the added ones, those that moved or changed system, and the ones
// that hold such a folder or a removed one, because a scan leaves the other
// games folders inside a folder out.
func changedLibraryRoots(previous, next []catalog.Root) libraryScanScope {
	scope := libraryScanScope{settings: true}
	for _, root := range next {
		holds := func(other catalog.Root) bool {
			return other.Path != root.Path && insideFolder(root.Path, other.Path)
		}
		if !slices.Contains(previous, root) ||
			slices.ContainsFunc(previous, func(old catalog.Root) bool { return holds(old) && !slices.Contains(next, old) }) ||
			slices.ContainsFunc(next, func(added catalog.Root) bool { return holds(added) && !slices.Contains(previous, added) }) {
			scope.rootIDs = append(scope.rootIDs, root.ID)
		}
	}
	return scope
}

// insideFolder reports whether path is folder or below it.
func insideFolder(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

// libraryScanQueue is what is still to be scanned. A folder the player just
// changed or asked for goes first; a full scan it interrupted comes after.
type libraryScanQueue struct {
	first libraryScanScope
	rest  libraryScanScope
}

func (queue libraryScanQueue) empty() bool { return queue.first.empty() && queue.rest.empty() }

func (queue libraryScanQueue) reads(rootID string) bool {
	return queue.first.reads(rootID) || queue.rest.reads(rootID)
}

// StartLibraryRootScan is StartLibraryScan for one configured root. A scan
// that is running reads this root next and then goes on.
func (s *Service) StartLibraryRootScan(ctx context.Context, rootID string) (LibraryScanStatus, error) {
	if _, ok := s.libraryRoot(rootID); !ok {
		return LibraryScanStatus{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	return s.startLibraryScan(ctx, libraryScanScope{rootIDs: []string{rootID}})
}

// queueLibraryScanLocked adds scope to what is to be scanned, unless the
// scan under way reads it anyway. Anything but a full scan goes first and
// interrupts a scan that holds it up. The caller holds scanMu.
func (s *Service) queueLibraryScanLocked(scope libraryScanScope) {
	if s.interruptScan != nil && s.scanRound.covers(scope) {
		return
	}
	if scope.all {
		s.scanQueue.rest = s.scanQueue.rest.plus(scope)
		return
	}
	s.scanQueue.first = s.scanQueue.first.plus(scope)
	if s.interruptScan != nil {
		s.interruptScan()
	}
}

// showQueuedLibraryScanLocked marks the queued roots of the running scan's
// status as waiting, and adds the configured ones it does not have yet. The
// caller holds scanMu and scanStatusMu.
func (s *Service) showQueuedLibraryScanLocked(configured []LibraryScanRoot) {
	for _, row := range configured {
		if !slices.ContainsFunc(s.scanStatus.Roots, func(shown LibraryScanRoot) bool { return shown.RootID == row.RootID }) {
			s.scanStatus.Roots = append(s.scanStatus.Roots, row)
		}
	}
	for i := range s.scanStatus.Roots {
		row := &s.scanStatus.Roots[i]
		if s.scanQueue.reads(row.RootID) && row.State != "scanning" {
			row.State = "waiting"
		}
	}
}

// beginScanRoundLocked makes scope the scan under way, one that a more
// urgent request can interrupt. The caller holds scanMu.
func (s *Service) beginScanRoundLocked(ctx context.Context, scope libraryScanScope) context.Context {
	round, cancel := context.WithCancel(ctx)
	s.scanRound, s.interruptScan = scope, cancel
	return round
}

func (s *Service) endScanRound() {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.interruptScan != nil {
		s.interruptScan()
	}
	s.scanRound, s.interruptScan = libraryScanScope{}, nil
}

// takeQueuedLibraryScan starts the next round of the background scan.
func (s *Service) takeQueuedLibraryScan(ctx context.Context, generation int64) (context.Context, libraryScanScope) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	scope := s.scanQueue.first
	if !scope.empty() {
		s.scanQueue.first = libraryScanScope{}
	} else {
		scope, s.scanQueue.rest = s.scanQueue.rest, libraryScanScope{}
	}
	s.replaceAsyncScanRoots(generation, s.scanRootsStatusLocked(scope))
	return s.beginScanRoundLocked(ctx, scope), scope
}

// oweLibraryScan keeps what a scan did not read for later.
func (s *Service) oweLibraryScan(scope libraryScanScope) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.scanQueue.rest = s.scanQueue.rest.plus(scope)
}

// scanRoots reads the roots of scope and remembers what it found. It
// returns the last result of every configured root. A scan that a more
// urgent one interrupts leaves the roots it did not finish for later, which
// is not an error. The caller holds scan admission; round is the context
// of beginScanRoundLocked, ctx the one it came from.
func (s *Service) scanRoots(ctx, round context.Context, scope libraryScanScope, onProgress func(catalog.ScanProgress)) (catalog.ScanReport, error) {
	fail := func(err error) (catalog.ScanReport, error) {
		s.oweLibraryScan(scope)
		return catalog.ScanReport{}, err
	}
	if err := s.retireSupersededLibrariesWithAdmission(ctx); err != nil {
		return fail(err)
	}
	roots := scope.roots(s.libraryRootsSnapshot())
	var report catalog.ScanReport
	var err error
	if progress, ok := s.scanner.(progressServiceScanner); ok && onProgress != nil {
		report, err = progress.ScanWithProgress(round, roots, onProgress)
	} else {
		report, err = s.scanner.Scan(round, roots)
	}
	if err != nil {
		if ctx.Err() != nil || round.Err() == nil {
			return fail(err)
		}
		s.oweLibraryScan(unreadLibraryRoots(roots, report))
		scope = libraryScanScope{rootIDs: readLibraryRoots(report), settings: scope.settings}
	}
	if !scope.all {
		report = s.keepUnscannedRoots(report)
	}
	s.dropOwedRoots(scope)
	s.rememberScan(report)
	if scope.settings {
		s.libraryChanged()
	}
	s.rememberArcadeCores(ctx)
	_ = s.ScanMedia(ctx)
	return report, nil
}

// dropOwedRoots takes the roots a scan has read off the list for later.
func (s *Service) dropOwedRoots(read libraryScanScope) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.scanQueue.rest.rootIDs = slices.DeleteFunc(slices.Clone(s.scanQueue.rest.rootIDs), read.reads)
}

func readLibraryRoots(report catalog.ScanReport) []string {
	ids := make([]string, 0, len(report.Roots))
	for _, root := range report.Roots {
		ids = append(ids, root.RootID)
	}
	return ids
}

func unreadLibraryRoots(roots []catalog.Root, report catalog.ScanReport) libraryScanScope {
	var unread libraryScanScope
	for _, root := range roots {
		if !slices.ContainsFunc(report.Roots, func(done catalog.RootReport) bool { return done.RootID == root.ID }) {
			unread.rootIDs = append(unread.rootIDs, root.ID)
		}
	}
	return unread
}

// keepUnscannedRoots completes the report of a scan that read some roots
// with the last result of the others, so their game counts stay.
func (s *Service) keepUnscannedRoots(report catalog.ScanReport) catalog.ScanReport {
	scanned := make(map[string]catalog.RootReport, len(report.Roots))
	for _, root := range report.Roots {
		scanned[root.RootID] = root
	}
	s.libraryMu.RLock()
	defer s.libraryMu.RUnlock()
	var full catalog.ScanReport
	for _, root := range s.roots {
		if got, ok := scanned[root.ID]; ok {
			full.Roots = append(full.Roots, got)
		} else if kept, ok := keptRootReport(s.lastScan, root.ID); ok {
			full.Roots = append(full.Roots, kept)
		}
	}
	return full
}

// keptRootReport is a root's last result as seen by a scan that leaves the
// root out: the same games, none of them new.
func keptRootReport(last catalog.ScanReport, rootID string) (catalog.RootReport, bool) {
	for _, root := range last.Roots {
		if root.RootID == rootID {
			root.Unchanged += root.Added + root.Updated
			root.Added, root.Updated = 0, 0
			return root, true
		}
	}
	return catalog.RootReport{}, false
}

// scanRootsStatus lists every configured root as a scan of scope starts:
// waiting, or with its last result when no scan is to read it.
// The caller holds scanMu.
func (s *Service) scanRootsStatusLocked(scope libraryScanScope) []LibraryScanRoot {
	s.libraryMu.RLock()
	defer s.libraryMu.RUnlock()
	rows := initialScanRoots(s.roots, "waiting")
	for i := range rows {
		if scope.reads(rows[i].RootID) || s.scanQueue.reads(rows[i].RootID) {
			continue
		}
		rows[i].State = ""
		if kept, ok := keptRootReport(s.lastScan, rows[i].RootID); ok {
			rows[i] = rootStatusFromReport(kept)
		}
	}
	return rows
}
