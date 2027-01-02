package fogcast

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/kitquiet"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *Service) libraryRootsSnapshot() []catalog.Root {
	s.libraryMu.RLock()
	defer s.libraryMu.RUnlock()
	return append([]catalog.Root(nil), s.roots...)
}

func (s *Service) libraryRoot(id string) (catalog.Root, bool) {
	s.libraryMu.RLock()
	defer s.libraryMu.RUnlock()
	root, ok := s.rootsByID[id]
	return root, ok
}

func (s *Service) catalogCloseTimeout() time.Duration {
	if s.catalogCloseWait > 0 {
		return s.catalogCloseWait
	}
	return catalogCloseScanTimeout
}

func (s *Service) beginCatalogScan() bool {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.closing {
		return false
	}
	s.scanWG.Add(1)
	return true
}

func (s *Service) endCatalogScan() {
	s.scanWG.Done()
}

func (s *Service) closeCatalog() error {
	s.catalogCloseOnce.Do(func() {
		s.catalogCloseErr = s.catalog.Close()
	})
	return s.catalogCloseErr
}

func (s *Service) waitForCatalogScan() bool {
	done := make(chan struct{})
	go func() {
		s.scanWG.Wait()
		close(done)
	}()
	timer := time.NewTimer(s.catalogCloseTimeout())
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// Scan scans every library root. When the player changes a games folder
// meanwhile, that folder goes first: Scan then returns what it has, and the
// background scan reads the rest.
func (s *Service) Scan(ctx context.Context) (catalog.ScanReport, error) {
	return s.scanNow(ctx, libraryScanScope{all: true})
}

// scanNow scans the roots of scope, all of them when no scan has succeeded
// yet, and returns the last result of every configured root.
func (s *Service) scanNow(ctx context.Context, scope libraryScanScope) (catalog.ScanReport, error) {
	release, err := s.acquireScanAdmission(ctx)
	if err != nil {
		s.oweLibraryScan(scope)
		return catalog.ScanReport{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		s.oweLibraryScan(scope)
		return catalog.ScanReport{}, err
	}
	if !s.beginCatalogScan() {
		return catalog.ScanReport{}, canonicalError(protocol.CodeInternal, errCatalogClosing)
	}
	defer s.endCatalogScan()
	s.libraryMu.RLock()
	scope.all = scope.all || !s.lastScanOK
	s.libraryMu.RUnlock()
	s.scanMu.Lock()
	round := s.beginScanRoundLocked(ctx, scope)
	s.scanMu.Unlock()
	defer s.endScanRound()
	report, err := s.scanRoots(ctx, round, scope, nil)
	s.planScanRetriesAfter(report, err)
	if err != nil {
		if ctx.Err() != nil {
			return catalog.ScanReport{}, ctx.Err()
		}
		return catalog.ScanReport{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return report, nil
}

// FolderWatchRoot returns the configured SMB share source of truth.
func (s *Service) FolderWatchRoot() string {
	return s.watchRoot
}

func (s *Service) folderWatchRoots() []catalog.Root {
	return FolderWatchRoots(s.libraryRootsSnapshot())
}

// ReconcileFolderWatch updates the host catalog from every configured root
// mapped by the system table. It does not scan unmapped systems or media.
func (s *Service) ReconcileFolderWatch(ctx context.Context) (catalog.ScanReport, error) {
	release, err := s.acquireScanAdmission(ctx)
	if err != nil {
		return catalog.ScanReport{}, err
	}
	defer release()
	return s.reconcileFolderWatchLocked(ctx)
}

// reconcileFolderWatchLocked scans mapped roots while scan admission is held.
func (s *Service) reconcileFolderWatchLocked(ctx context.Context) (catalog.ScanReport, error) {
	if err := ctx.Err(); err != nil {
		return catalog.ScanReport{}, err
	}
	roots := s.folderWatchRoots()
	if !s.beginCatalogScan() {
		return catalog.ScanReport{}, canonicalError(protocol.CodeInternal, errCatalogClosing)
	}
	defer s.endCatalogScan()
	if err := s.retireSupersededLibrariesWithAdmission(ctx); err != nil {
		if ctx.Err() != nil {
			return catalog.ScanReport{}, ctx.Err()
		}
		return catalog.ScanReport{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	if len(roots) == 0 {
		return catalog.ScanReport{}, canonicalError(protocol.CodeInternal, errFolderWatchRootUnresolved)
	}
	s.scanMu.Lock()
	round := s.beginScanRoundLocked(ctx, libraryScanScope{})
	s.scanMu.Unlock()
	defer s.endScanRound()
	report, err := s.scanner.Scan(round, roots)
	if err != nil && round.Err() != nil && ctx.Err() == nil {
		// A folder the player changed goes first; the next poll reads these.
		// What it read by now is saved.
		s.libraryChanged()
		return report, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return catalog.ScanReport{}, ctx.Err()
		}
		return catalog.ScanReport{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	s.rememberScan(report)
	s.rememberArcadeCores(ctx)
	return report, nil
}

func (s *Service) rememberScan(report catalog.ScanReport) {
	copied := catalog.ScanReport{Roots: append([]catalog.RootReport(nil), report.Roots...)}
	s.libraryMu.Lock()
	changed := scanChangedLibrary(s.lastScan, copied)
	s.lastScan = copied
	s.lastScanOK = true
	s.libraryMu.Unlock()
	s.recordSyncScanStatus(copied)
	if changed {
		s.libraryChanged()
	}
}

type catalogLibraryRetirer interface {
	Libraries(context.Context) ([]catalog.Root, error)
	RebindLibrary(context.Context, catalog.Root) error
	RetireLibrary(context.Context, string) error
}

type catalogLibraryRootReleaser interface {
	ReleaseLibraryRoot(context.Context, catalog.Root) error
}

func (s *Service) retireSupersededLibraries(ctx context.Context) error {
	retirer, ok := s.catalog.(catalogLibraryRetirer)
	if !ok {
		return nil
	}
	keep := make(map[string]catalog.Root)
	keepByID := make(map[string]catalog.Root)
	keepByPath := make(map[string]catalog.Root)
	for _, root := range s.libraryRootsSnapshot() {
		keepByPath[root.Path] = root
		if strings.TrimSpace(root.ID) != "" {
			keepByID[root.ID] = root
			keep[root.ID] = root
		}
	}
	libraries, err := retirer.Libraries(ctx)
	if err != nil {
		return err
	}
	releaser, supportsRelease := retirer.(catalogLibraryRootReleaser)
	for _, library := range libraries {
		root, adopted := keepByPath[library.Path]
		if !adopted || library.ID == root.ID && library.System == root.System {
			root, adopted = keepByID[library.ID]
			adopted = adopted && library.System != root.System
		}
		if !adopted {
			continue
		}
		if !supportsRelease {
			return errors.New("catalog library does not support releasing an adopted root")
		}
		if err := releaser.ReleaseLibraryRoot(ctx, root); err != nil {
			return err
		}
	}
	for _, library := range libraries {
		root, ok := keep[library.ID]
		if !ok || library.Path == root.Path {
			continue
		}
		if err := retirer.RebindLibrary(ctx, root); err != nil {
			return err
		}
	}
	for _, library := range libraries {
		if _, ok := keep[library.ID]; ok {
			continue
		}
		if _, adopted := keepByPath[library.Path]; adopted {
			continue
		}
		if err := retirer.RetireLibrary(ctx, library.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) retireSupersededLibrariesWithAdmission(ctx context.Context) error {
	if _, ok := s.catalog.(catalogLibraryRetirer); !ok {
		return nil
	}
	release, err := s.acquireCatalogAdmission(ctx)
	if err != nil {
		return err
	}
	defer release()
	return s.retireSupersededLibraries(ctx)
}

// RunFolderWatch reconciles every configured table-mapped root immediately
// and then on a poll interval until ctx is cancelled. Polling is SMB-safe.
// With the watch off ([library] folder_watch_seconds = 0) it only waits for
// ctx.
func (s *Service) RunFolderWatch(ctx context.Context) error {
	if s.folderWatchOff {
		<-ctx.Done()
		return nil
	}
	interval := s.folderWatchInterval
	if interval <= 0 {
		interval = catalog.DefaultFolderWatchInterval
	}
	watcher := catalog.FolderWatcher{
		Scan: func(ctx context.Context, _ []catalog.Root) (catalog.ScanReport, error) {
			return s.ReconcileFolderWatch(ctx)
		},
		Roots:    s.folderWatchRoots,
		Interval: interval,
		Paused:   func() bool { return kitquiet.Job() != "" },
		OnError:  s.noteFolderWatchReconcileFailure,
	}
	return watcher.Run(ctx)
}

func (s *Service) noteFolderWatchReconcileFailure() {
	s.folderWatchFailureMu.Lock()
	s.folderWatchFailureCount++
	s.folderWatchFailureMu.Unlock()
}

func (s *Service) acquireCatalogAdmission(ctx context.Context) (func(), error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.catalogAdmission:
		return func() { s.catalogAdmission <- struct{}{} }, nil
	}
}

// acquireScanAdmission waits until no other scan is under way. Library
// settings have their own admission, so a save never waits for a scan.
func (s *Service) acquireScanAdmission(ctx context.Context) (func(), error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.scanAdmission:
		return func() { s.scanAdmission <- struct{}{} }, nil
	}
}

func (s *Service) acquireLibrarySettings(ctx context.Context) (func(), error) {
	s.librarySettingsOnce.Do(func() {
		s.librarySettingsAdmission = make(chan struct{}, 1)
		s.librarySettingsAdmission <- struct{}{}
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.librarySettingsAdmission:
		return func() { s.librarySettingsAdmission <- struct{}{} }, nil
	}
}

// FolderWatchReconcileFailures returns how many non-cancel reconcile
// failures the poller has seen. Transient SMB errors increment this and
// the watcher keeps retrying.
func (s *Service) FolderWatchReconcileFailures() int {
	s.folderWatchFailureMu.Lock()
	defer s.folderWatchFailureMu.Unlock()
	return s.folderWatchFailureCount
}

func (s *Service) Games(ctx context.Context) ([]catalog.Game, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	games, err := s.catalog.Games(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return games, nil
}

func (s *Service) Game(ctx context.Context, gameID string) (catalog.Game, error) {
	if err := ctx.Err(); err != nil {
		return catalog.Game{}, err
	}
	if err := protocol.ValidateGameID(gameID); err != nil {
		return catalog.Game{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	game, err := s.catalog.Game(ctx, gameID)
	if err != nil {
		if ctx.Err() != nil {
			return catalog.Game{}, ctx.Err()
		}
		if errors.Is(err, sql.ErrNoRows) {
			return catalog.Game{}, canonicalError(protocol.CodeROMNotFound, nil)
		}
		return catalog.Game{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return game, nil
}

func (s *Service) Search(ctx context.Context, query string) ([]catalog.Game, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	games, err := s.catalog.Search(ctx, query)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return games, nil
}

func (s *Service) QueryGames(ctx context.Context, query catalog.Query) (catalog.Page, error) {
	if err := ctx.Err(); err != nil {
		return catalog.Page{}, err
	}
	if query.CoreEntryKind != "" && query.Collection != "" {
		return catalog.Page{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	if len(query.PreferredRegions) == 0 {
		query.PreferredRegions = s.currentPreferredRegions()
	}
	switch query.Collection {
	case "favorites":
		ids, err := s.favoriteIDs(ctx)
		if err != nil {
			return catalog.Page{}, err
		}
		query.Restrict = true
		query.RestrictIDs = ids
	case "recents":
		return s.queryRecents(ctx, query)
	case "continue":
		return s.queryContinue(ctx, query)
	case "unplayed":
		ids, err := s.playedIDs(ctx)
		if err != nil {
			return catalog.Page{}, err
		}
		query.ExcludeIDs = ids
	case "recently_added":
		if query.Sort == "" || query.Sort == catalog.SortTitle {
			query.Sort = catalog.SortAdded
		}
	case "":
	default:
		return s.queryCustomCollection(ctx, query)
	}
	page, err := s.catalog.QueryGames(ctx, query)
	if err != nil {
		if ctx.Err() != nil {
			return catalog.Page{}, ctx.Err()
		}
		if errors.Is(err, catalog.ErrInvalidQuery) {
			return catalog.Page{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		return catalog.Page{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	return page, nil
}

type windowCatalog interface {
	QueryWindow(context.Context, catalog.WindowQuery) (catalog.WindowPage, error)
}

func (s *Service) QueryWindow(ctx context.Context, query catalog.WindowQuery) (catalog.WindowPage, error) {
	if err := ctx.Err(); err != nil {
		return catalog.WindowPage{}, err
	}
	if query.CoreEntryKind != "" && query.Collection != "" {
		return catalog.WindowPage{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	if len(query.PreferredRegions) == 0 {
		query.PreferredRegions = s.currentPreferredRegions()
	}
	switch query.Collection {
	case "favorites":
		ids, err := s.favoriteIDs(ctx)
		if err != nil {
			return catalog.WindowPage{}, err
		}
		query.Restrict = true
		query.RestrictIDs = ids
	case "played":
		ids, err := s.playedIDs(ctx)
		if err != nil {
			return catalog.WindowPage{}, err
		}
		query.Restrict = true
		query.RestrictIDs = ids
	case "unplayed":
		ids, err := s.playedIDs(ctx)
		if err != nil {
			return catalog.WindowPage{}, err
		}
		query.ExcludeIDs = ids
	case "recently_added":
		if query.Sort == "" || query.Sort == catalog.SortTitle {
			query.Sort = catalog.SortAdded
		}
	case "":
	default:
		if s.users == nil {
			return catalog.WindowPage{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		if err := libraryuser.ValidateCollectionID(query.Collection); err != nil {
			return catalog.WindowPage{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		if _, err := s.users.Collection(ctx, query.Collection); err != nil {
			if errors.Is(err, libraryuser.ErrNotFound) || errors.Is(err, libraryuser.ErrInvalid) || errors.Is(err, libraryuser.ErrReservedID) {
				return catalog.WindowPage{}, canonicalError(protocol.CodeBadRequest, nil)
			}
			return catalog.WindowPage{}, canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		ids, err := s.users.CollectionGameIDs(ctx, query.Collection)
		if err != nil {
			return catalog.WindowPage{}, canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		query.Restrict = true
		query.RestrictIDs = ids
		query.Collection = ""
	}
	windower, ok := s.catalog.(windowCatalog)
	if !ok {
		return catalog.WindowPage{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if len(query.CoreIDs) != 0 && query.CoreEntryKind == "" &&
		(len(query.Platforms) == 0 || slices.Contains(query.Platforms, protocol.ArcadePlatform)) {
		ids, err := s.arcadeGameIDs(ctx, query.CoreIDs)
		if err != nil {
			return catalog.WindowPage{}, canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		query.CoreGameIDs = ids
	}
	var hides coreHides
	var err error
	if query.HiddenOn != "" {
		if hides, err = s.hidesOn(ctx, query.HiddenOn); err != nil {
			return catalog.WindowPage{}, err
		}
		query.Hidden = hides.games()
	}
	page, err := windower.QueryWindow(ctx, query)
	if err != nil {
		if ctx.Err() != nil {
			return catalog.WindowPage{}, ctx.Err()
		}
		if errors.Is(err, catalog.ErrInvalidQuery) {
			return catalog.WindowPage{}, canonicalError(protocol.CodeBadRequest, nil)
		}
		return catalog.WindowPage{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	if query.ShowHidden {
		page.HiddenWhy = map[string]string{}
		for _, game := range page.Games {
			if why := hides.why(game); why != "" {
				page.HiddenWhy[game.ID] = why
			}
		}
	}
	return page, nil
}

func (s *Service) PlatformLaunchable(system protocol.System) bool {
	switch system {
	case catalog.CorePlatform, protocol.ArcadePlatform, protocol.Model3Platform:
		return true
	}
	configured := map[protocol.System]string{protocol.DreamcastPlatform: s.dreamcastBIOS, protocol.PceCDPlatform: s.pceCDSystemCard, protocol.MegaCDPlatform: s.megaCDBIOS,
		protocol.NeoGeoPlatform: s.neoGeoBIOS, protocol.N64Platform: s.n64Boot, protocol.PsxPlatform: s.psxBIOS,
		protocol.Sega32XPlatform: s.misterBootROMs["sega32xcart"]}
	path, ok := configured[system]
	if !ok {
		return false
	}
	// The BIOS folder of the system's games folder stands in for a setting.
	// A games folder is enough: a launch names any BIOS file still missing,
	// and picks up one uploaded since without a restart. Without this, a
	// scanned game would fall to the kit's plain cartridge start, which
	// starts the core with no BIOS and says nothing.
	return path != "" || s.hasGamesFolder(system)
}

// hasGamesFolder reports whether a games folder is set for system.
func (s *Service) hasGamesFolder(system protocol.System) bool {
	for _, root := range s.LibrarySettings().Libraries {
		if root.System == system {
			return true
		}
	}
	return false
}

func (s *Service) Platforms(ctx context.Context) ([]catalog.PlatformInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	platforms, err := s.catalog.Platforms(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	for index := range platforms {
		platforms[index].Launchable = s.PlatformLaunchable(platforms[index].ID)
	}
	return platforms, nil
}
