package catalog

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/third_party/mameneogeo"
)

const defaultMaxZIPEntries = 4096

const scanLeaseRetryInterval = 25 * time.Millisecond

const (
	reasonRootOffline       = "root_offline"
	reasonSourceDisappeared = "source_disappeared"
	reasonSourceUnreadable  = "source_unreadable"
	reasonZIPCorrupt        = "zip_corrupt"
	reasonZIPEncrypted      = "zip_encrypted"
	reasonZIPMultipleROMs   = "zip_multiple_roms"
	reasonZIPNested         = "zip_nested"
	reasonZIPNoROM          = "zip_no_rom"
	reasonZIPTooManyEntries = "zip_too_many_entries"
)

var errRemoteRootUnmounted = errors.New("catalog root is a remote UNC path; mount an absolute local path")

// ScanProgress describes incremental traversal and completion state for one
// library root during Scanner.ScanWithProgress.
type ScanProgress struct {
	RootID       string
	System       protocol.System
	State        string
	Checked      int
	Unrecognised int
	// Games counts the playable games found so far. Saved says that this
	// event follows a save of some of them to the library.
	Games  int
	Saved  bool
	Report *RootReport
}

type Scanner struct {
	Store         *Store
	Platforms     PlatformRegistry
	MaxZIPEntries int
	Debug         func(string)
	OnProgress    func(ScanProgress)
	// Configured, when set, gives every games folder of the library. A
	// games folder inside another is read for its own system alone.
	Configured func() []Root
	admit      func(context.Context) (func(), error)

	walkDir  func(fs.FS, string, fs.WalkDirFunc) error
	lstat    func(string) (fs.FileInfo, error)
	openFile func(*os.Root, string) (scannerSourceFile, error)
	now      func() time.Time
	openers  int // files opened at once; 0 lets the root decide
}

// ScanWithProgress runs Scan while streaming ScanProgress events to onProgress.
func (s Scanner) ScanWithProgress(ctx context.Context, roots []Root, onProgress func(ScanProgress)) (ScanReport, error) {
	s.OnProgress = onProgress
	return s.Scan(ctx, roots)
}

// SetAdmissionGate conditions catalog mutation without holding the gate while
// the scanner traverses and fingerprints the source tree.
func (s *Scanner) SetAdmissionGate(admit func(context.Context) (func(), error)) {
	s.admit = admit
}

type scannerSourceFile interface {
	io.Reader
	io.ReaderAt
	io.Closer
	Stat() (fs.FileInfo, error)
}

type scannerRoot struct {
	directory *os.Root
	info      fs.FileInfo
}

type scannerTraversalFS struct {
	ctx         context.Context
	root        *os.Root
	mu          sync.RWMutex
	directories map[string]fs.FileInfo
	ahead       *foldersAhead // nil: each folder is listed when the walk gets there
}

func newScannerTraversalFS(ctx context.Context, root *os.Root) *scannerTraversalFS {
	return &scannerTraversalFS{ctx: ctx, root: root, directories: make(map[string]fs.FileInfo)}
}

func (s *scannerTraversalFS) rememberDirectory(name string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.directories[name] = info
	s.mu.Unlock()
	return nil
}

func (s *scannerTraversalFS) expectedDirectory(name string) fs.FileInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.directories[name]
}

func (s *scannerTraversalFS) Open(name string) (fs.File, error) {
	checkedInfo, err := s.validateTraversalPath(name)
	if err != nil {
		return nil, err
	}
	file, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (fs.File, error) {
		_ = file.Close()
		return nil, err
	}
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(checkedInfo, openedInfo) {
		return fail(errors.Join(err, errors.New("traversal entry identity changed while opening")))
	}
	recheckedInfo, err := s.validateTraversalPath(name)
	if err != nil || !os.SameFile(openedInfo, recheckedInfo) {
		return fail(errors.Join(err, errors.New("traversal entry identity changed after opening")))
	}
	return file, nil
}

func (s *scannerTraversalFS) validateTraversalPath(name string) (fs.FileInfo, error) {
	if name == "." {
		info, err := s.root.Lstat(name)
		if err == nil {
			err = s.validateExpectedDirectory(name, info)
		}
		return info, err
	}
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrInvalid}
	}
	current := ""
	components := strings.Split(name, "/")
	var info fs.FileInfo
	for index, component := range components {
		current = pathpkg.Join(current, component)
		var err error
		info, err = s.root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if err := s.validateExpectedDirectory(current, info); err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, &fs.PathError{Op: "lstat", Path: current, Err: errors.New("symbolic link traversal is disabled")}
		}
		if index < len(components)-1 && !info.IsDir() {
			return nil, &fs.PathError{Op: "lstat", Path: current, Err: errors.New("traversal component is not a directory")}
		}
	}
	return info, nil
}

func (s *scannerTraversalFS) validateExpectedDirectory(name string, info fs.FileInfo) error {
	expected := s.expectedDirectory(name)
	if expected != nil && !os.SameFile(expected, info) {
		return &fs.PathError{Op: "lstat", Path: name, Err: errors.New("directory identity changed after parent enumeration")}
	}
	return nil
}

func (s Scanner) Scan(ctx context.Context, roots []Root) (ScanReport, error) {
	if s.Store == nil {
		return ScanReport{}, errors.New("catalog scanner requires a store")
	}
	if s.MaxZIPEntries < 0 || s.MaxZIPEntries > defaultMaxZIPEntries {
		return ScanReport{}, fmt.Errorf("catalog scanner MaxZIPEntries must be between 0 and %d", defaultMaxZIPEntries)
	}
	maximumZIPEntries := s.MaxZIPEntries
	if maximumZIPEntries == 0 {
		maximumZIPEntries = defaultMaxZIPEntries
	}

	report := ScanReport{Roots: make([]RootReport, 0, len(roots))}
	for _, root := range roots {
		if err := rejectCorePackageRoot(root); err != nil {
			return report, err
		}
		if s.Debug != nil {
			s.Debug(fmt.Sprintf("scan root start: %s (%s)", root.ID, root.System))
		}
		if err := ctx.Err(); err != nil {
			return report, err
		}
		extensions, ok := s.extensions(root.System)
		if !ok {
			return report, fmt.Errorf("scan root %q: system %q is not registered", root.ID, root.System)
		}
		releaseLease, err := s.Store.acquireRootScanLease(ctx, root)
		if err != nil {
			return report, err
		}
		if s.OnProgress != nil {
			s.OnProgress(ScanProgress{RootID: root.ID, System: root.System, State: "scanning"})
		}
		heldRoot, err := openScannerRoot(root.Path)
		if err != nil {
			rootReport, scanErr := s.Store.MarkRootOffline(ctx, root, reasonRootOffline)
			leaseErr := releaseLease()
			err := errors.Join(scanErr, leaseErr)
			if err != nil {
				return report, err
			}
			report.Roots = append(report.Roots, rootReport)
			if s.OnProgress != nil {
				copyReport := rootReport
				s.OnProgress(ScanProgress{RootID: root.ID, System: root.System, State: "offline", Report: &copyReport})
			}
			if s.Debug != nil {
				s.Debug(fmt.Sprintf("scan root offline: %s", root.ID))
			}
			continue
		}
		rootReport, checked, scanErr := s.scanRoot(ctx, root, heldRoot, extensions, maximumZIPEntries)
		closeErr := heldRoot.directory.Close()
		leaseErr := releaseLease()
		if scanErr != nil || closeErr != nil || leaseErr != nil {
			err := errors.Join(scanErr, closeErr, leaseErr)
			return report, err
		}
		report.Roots = append(report.Roots, rootReport)
		if s.OnProgress != nil {
			state := "done"
			if rootReport.Offline {
				state = "offline"
			}
			copyReport := rootReport
			s.OnProgress(ScanProgress{
				RootID: root.ID, System: root.System, State: state,
				Checked: checked, Unrecognised: rootReport.Unrecognised, Report: &copyReport,
			})
		}
		if s.Debug != nil {
			s.Debug(fmt.Sprintf("scan root complete: %s added=%d updated=%d unchanged=%d invalid=%d missing=%d unrecognised=%d", root.ID, rootReport.Added, rootReport.Updated, rootReport.Unchanged, rootReport.Invalid, rootReport.Missing, rootReport.Unrecognised))
		}
	}
	return report, nil
}

func (s Scanner) beginRootScanAfterContention(ctx context.Context, root Root) (*ScanSession, error) {
	for {
		session, err := s.Store.BeginRootScan(ctx, root)
		if err == nil {
			return session, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !isSQLiteLockContention(err) {
			return nil, err
		}
		timer := time.NewTimer(scanLeaseRetryInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func isSQLiteLockContention(err error) bool {
	var coded interface{ Code() int }
	if !errors.As(err, &coded) {
		return false
	}
	switch coded.Code() & 0xff {
	case 5, 6: // SQLITE_BUSY or SQLITE_LOCKED, including their extended codes.
		return true
	default:
		return false
	}
}

func (s *Scanner) SetDebug(debug func(string)) {
	s.Debug = debug
}

func (s *Scanner) extensions(system protocol.System) (map[string]struct{}, bool) {
	platforms := s.Platforms
	if platforms.byID == nil {
		platforms = DefaultPlatforms()
	}
	if platform, ok := platforms.Lookup(system); ok {
		return platform.Extensions, true
	}
	return nil, false
}

func isRemoteUNCPath(path string) bool {
	unified := strings.ReplaceAll(strings.TrimSpace(path), `\`, "/")
	if !strings.HasPrefix(unified, "//") || strings.HasPrefix(unified, "///") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(unified, "//"), "/")
	return len(parts) >= 2 && parts[0] != "" && parts[1] != ""
}

func openScannerRoot(path string) (*scannerRoot, error) {
	if isRemoteUNCPath(path) {
		return nil, errRemoteRootUnmounted
	}
	if blockprobe.Skips(path) {
		return nil, errors.New("catalog root is on an optical or no-media block device")
	}
	entryInfo, err := os.Lstat(path)
	if err != nil || entryInfo.Mode()&fs.ModeSymlink != 0 || !entryInfo.IsDir() {
		return nil, errors.Join(err, errors.New("catalog root is not a real directory"))
	}
	directory, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	openedInfo, err := directory.Stat(".")
	if err != nil || !openedInfo.IsDir() || !os.SameFile(entryInfo, openedInfo) {
		_ = directory.Close()
		return nil, errors.Join(err, errors.New("catalog root identity changed while opening"))
	}
	return &scannerRoot{directory: directory, info: openedInfo}, nil
}

func (s Scanner) scanRoot(ctx context.Context, root Root, heldRoot *scannerRoot, extensions map[string]struct{}, maximumZIPEntries int) (RootReport, int, error) {
	walk := s.walkDir
	if walk == nil {
		walk = fs.WalkDir
	}
	lstat := s.lstat
	if lstat == nil {
		lstat = os.Lstat
	}
	openFile := s.openFile
	if openFile == nil {
		openFile = func(root *os.Root, name string) (scannerSourceFile, error) { return root.Open(name) }
	}

	previous, err := s.Store.sourceIndexForRoot(ctx, root.ID)
	if err != nil {
		return RootReport{}, 0, err
	}
	traversal := newScannerTraversalFS(ctx, heldRoot.directory)
	openers := s.openers
	if openers == 0 {
		openers = 1
		if OnNetworkShare(root.Path) {
			openers = shareOpeners
		}
	}
	leftOut := s.foldersLeftOut(root)
	if openers > 1 {
		traversal.ahead = newFoldersAhead(ctx, openers, traversal.list, leftOut)
		traversal.ahead.walksAgain(!companionSkipWalk(extensions))
		defer traversal.ahead.stop()
	}
	skipped, err := s.collectSkippedCompanions(ctx, walk, traversal, heldRoot, leftOut, extensions, openers)
	if err != nil {
		if ctx.Err() == nil && !heldRoot.answers() {
			offlineReport, offlineErr := s.Store.MarkRootOffline(ctx, root, reasonRootOffline)
			return offlineReport, 0, offlineErr
		}
		return RootReport{}, 0, err
	}
	if traversal.ahead != nil {
		traversal.ahead.walksAgain(false)
	}
	var progressFn func(checked, unrecognised int)
	if s.OnProgress != nil {
		progressFn = func(checked, unrecognised int) {
			s.OnProgress(ScanProgress{
				RootID: root.ID, System: root.System, State: "scanning",
				Checked: checked, Unrecognised: unrecognised,
			})
		}
	}
	saver := s.newScanSaver(root, previous)
	candidates, checked, unrecognised, err := s.collectRootCandidates(ctx, walk, lstat, openFile, traversal, heldRoot, root, leftOut, extensions, maximumZIPEntries, skipped, previous, openers, saver, progressFn)
	if err != nil {
		if !heldRoot.matchesConfiguredPath(root.Path) {
			offlineReport, offlineErr := s.Store.MarkRootOffline(ctx, root, reasonRootOffline)
			return offlineReport, checked, offlineErr
		}
		if saveErr := saver.keep(ctx, candidates); saveErr != nil && s.Debug != nil {
			s.Debug(fmt.Sprintf("scan root %s: keep an unfinished scan's games: %v", root.ID, saveErr))
		}
		// A share that went away is still mounted, but can't be listed.
		if ctx.Err() == nil && !heldRoot.answers() {
			offlineReport, offlineErr := s.Store.MarkRootOffline(ctx, root, reasonRootOffline)
			return offlineReport, checked, offlineErr
		}
		return RootReport{}, 0, fmt.Errorf("scan root %q: %w", root.ID, err)
	}
	if !heldRoot.matchesConfiguredPath(root.Path) {
		offlineReport, offlineErr := s.Store.MarkRootOffline(ctx, root, reasonRootOffline)
		return offlineReport, checked, offlineErr
	}
	release := func() {}
	if s.admit != nil {
		release, err = s.admit(ctx)
		if err != nil {
			return RootReport{}, 0, err
		}
	}
	defer release()

	session, err := s.beginRootScanAfterContention(ctx, root)
	if err != nil {
		return RootReport{}, 0, err
	}
	defer session.Rollback()
	for _, candidate := range candidates {
		if _, err := session.Observe(ctx, candidate); err != nil {
			return RootReport{}, 0, err
		}
	}
	report, err := session.Complete(ctx)
	if err != nil {
		return RootReport{}, 0, err
	}
	report.Unrecognised = unrecognised
	report.Unread = skipped.unread
	for _, candidate := range candidates {
		if readFailed(candidate.Reason) {
			report.Unread++
		}
	}
	saver.count(&report)
	return report, checked, nil
}

func (s Scanner) collectRootCandidates(
	ctx context.Context,
	walk func(fs.FS, string, fs.WalkDirFunc) error,
	lstat func(string) (fs.FileInfo, error),
	openFile func(*os.Root, string) (scannerSourceFile, error),
	traversal *scannerTraversalFS,
	heldRoot *scannerRoot,
	root Root,
	leftOut func(string) bool,
	extensions map[string]struct{},
	maximumZIPEntries int,
	skipped skippedCompanions,
	previous map[string]sourceIndex,
	openers int,
	saver *scanSaver,
	onProgress func(checked, unrecognised int),
) ([]Candidate, int, int, error) {
	var found foundCandidates
	var checked, unrecognised int
	emitProgress := func() {
		if onProgress != nil && (checked == 1 || checked%16 == 0) {
			onProgress(checked, unrecognised)
		}
	}
	var ahead *openAhead
	if openers > 1 {
		ahead = newOpenAhead(ctx, openers)
		defer ahead.stop()
	}
	settle := func(file openedFile) {
		found.add(file.slot, file.found...)
		checked++
		emitProgress()
	}
	err := walk(traversal, ".", func(fsPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		for ahead != nil {
			file, ok := ahead.ready()
			if !ok {
				break
			}
			settle(file)
		}
		if err := saver.save(ctx, found.list, checked, unrecognised); err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if leftOut(fsPath) {
				return fs.SkipDir
			}
			return traversal.rememberDirectory(fsPath, entry)
		}
		name := entry.Name()
		if name == ".DS_Store" || strings.HasPrefix(name, "._") {
			return nil
		}
		extension := strings.ToLower(filepath.Ext(name))
		m3Set := model3SetCandidate(root.System, name)
		m3Container := HoldsModel3(root.System) && extension == ".zip" && m3Set == nil && model3.HasMergedClones(name)
		var arcadeSet *builtinArcadeGame
		if root.System == protocol.ArcadePlatform && extension == ".zip" && m3Set == nil && !m3Container {
			if arcadeSet = builtinArcade(name); arcadeSet == nil {
				checked++
				emitProgress()
				return nil // The .mra files that read this MAME set are the games.
			}
		}
		if root.System == protocol.Model3Platform && extension == ".zip" && m3Set == nil && !m3Container {
			checked++
			emitProgress()
			return nil // Only supported Model 3 sets or merged containers hosting them.
		}
		if m3Container {
			relativePath, err := NormalizeRelativePath(fsPath)
			if err != nil {
				return fmt.Errorf("normalize candidate in root %q: %w", root.ID, err)
			}
			sourcePath := filepath.Join(root.Path, filepath.FromSlash(relativePath))
			info, err := lstat(sourcePath)
			if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() || skipped.contains(relativePath, info) {
				return nil
			}
			checked++
			emitProgress()
			clones := model3.MergedClones(name)
			var reusedClones []Candidate
			allCached := true
			for _, clone := range clones {
				cloneRelPath := relativePath + "#" + clone.Name
				prevClone, ok := previous[cloneRelPath]
				if !ok || prevClone.Kind != SourceKindRaw ||
					prevClone.Fingerprint.SourceSize != info.Size() ||
					prevClone.Fingerprint.ModifiedNS != info.ModTime().UnixNano() {
					allCached = false
					break
				}
				reusedClones = append(reusedClones, Candidate{
					ID:           GameID(protocol.Model3Platform, root.ID, cloneRelPath, clone.Title),
					Title:        clone.Title,
					RelativePath: cloneRelPath,
					System:       protocol.Model3Platform,
					Kind:         SourceKindRaw,
					State:        SourceStateAvailable,
					Fingerprint: Fingerprint{
						SourceSize: info.Size(),
						ModifiedNS: info.ModTime().UnixNano(),
						ZIPMember:  clone.Name,
					},
				})
			}
			if allCached {
				found.add(found.slot(), reusedClones...)
				return nil
			}
			source, openedInfo, err := openVerifiedCandidate(heldRoot.directory, relativePath, info, openFile)
			if err != nil {
				return nil
			}
			for _, clone := range mergedModel3Clones(source, openedInfo.Size(), name) {
				cloneRelPath := relativePath + "#" + clone.Name
				found.add(found.slot(), Candidate{
					ID:           GameID(protocol.Model3Platform, root.ID, cloneRelPath, clone.Title),
					Title:        clone.Title,
					RelativePath: cloneRelPath,
					System:       protocol.Model3Platform,
					Kind:         SourceKindRaw,
					State:        SourceStateAvailable,
					Fingerprint: Fingerprint{
						SourceSize: openedInfo.Size(),
						ModifiedNS: openedInfo.ModTime().UnixNano(),
						ZIPMember:  clone.Name,
					},
				})
			}
			_ = source.Close()
			return nil
		}
		kind := SourceKindRaw
		recognised := true
		set := neoGeoSetCandidate(root.System, name)
		if extension == ".zip" && set == nil && m3Set == nil && arcadeSet == nil {
			kind = SourceKindZIP
		} else if _, ok := extensions[extension]; !ok && set == nil && m3Set == nil && arcadeSet == nil {
			recognised = false
		}

		relativePath, err := NormalizeRelativePath(fsPath)
		if err != nil {
			return fmt.Errorf("normalize candidate in root %q: %w", root.ID, err)
		}
		sourcePath := filepath.Join(root.Path, filepath.FromSlash(relativePath))
		if !recognised {
			if isHiddenRelativePath(relativePath) || skipped.contains(relativePath, nil) {
				return nil
			}
			info, err := lstat(sourcePath)
			if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() || skipped.contains(relativePath, info) {
				return nil
			}
			unrecognised++
			checked++
			emitProgress()
			return nil
		}
		title := strings.TrimSuffix(name, filepath.Ext(name))
		if set != nil {
			title = set.Title
		} else if m3Set != nil {
			title = m3Set.Title
		} else if arcadeSet != nil {
			title = arcadeSet.title
		}
		system := root.System
		if m3Set != nil {
			system = protocol.Model3Platform
		}
		candidate := Candidate{
			ID: GameID(system, root.ID, relativePath, title), Title: title,
			RelativePath: relativePath, System: system, Kind: kind,
		}

		info, err := lstat(sourcePath)
		if err != nil {
			if skipped.contains(relativePath, nil) {
				return nil
			}
			checked++
			emitProgress()
			candidate.State = SourceStateInvalid
			candidate.Reason = sourceFailureReason(err)
			found.add(found.slot(), candidate)
			return nil
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil
		}
		if skipped.contains(relativePath, info) {
			return nil
		}
		sourceKind := kind
		_, packages := extensions[whdloadExtension]
		if packages && kind == SourceKindZIP && previous[relativePath].Kind == SourceKindRaw {
			sourceKind = SourceKindRaw // a WHDLoad package, if it is unchanged
		}
		// Older software took no WHDLoad package with more than
		// defaultMaxZIPEntries files, so such a zip is looked at again.
		// It took no zip with several disks or with IPF files either.
		_, ipf := extensions[".ipf"]
		again := packages && previous[relativePath].Reason == reasonZIPTooManyEntries ||
			previous[relativePath].Reason == reasonZIPMultipleROMs && holdsDiskImages(extensions) ||
			ipf && previous[relativePath].Reason == reasonZIPNoROM
		if !again && reuseUnchangedSource(previous, sourceKind, relativePath, info, &candidate) {
			candidate.Kind = sourceKind
			if m3Set == nil || candidate.State != SourceStateAvailable {
				checked++
				emitProgress()
				found.add(found.slot(), candidate)
				return nil
			}
			clones := model3.MergedClones(m3Set.Name)
			var reusedClones []Candidate
			allCached := true
			for _, clone := range clones {
				cloneRelPath := relativePath + "#" + clone.Name
				prevClone, ok := previous[cloneRelPath]
				if !ok || prevClone.Kind != SourceKindRaw ||
					prevClone.Fingerprint.SourceSize != info.Size() ||
					prevClone.Fingerprint.ModifiedNS != info.ModTime().UnixNano() {
					allCached = false
					break
				}
				reusedClones = append(reusedClones, Candidate{
					ID:           GameID(protocol.Model3Platform, root.ID, cloneRelPath, clone.Title),
					Title:        clone.Title,
					RelativePath: cloneRelPath,
					System:       protocol.Model3Platform,
					Kind:         SourceKindRaw,
					State:        SourceStateAvailable,
					Fingerprint: Fingerprint{
						SourceSize: info.Size(),
						ModifiedNS: info.ModTime().UnixNano(),
						ZIPMember:  clone.Name,
					},
				})
			}
			if allCached {
				checked++
				emitProgress()
				found.add(found.slot(), append([]Candidate{candidate}, reusedClones...)...)
				return nil
			}
			// Fall through to inspect the parent ZIP when any merged clone is
			// missing or stale (e.g. pre-upgrade catalog or removed standalone zip).
			candidate.Reason = ""
			candidate.Fingerprint = Fingerprint{}
		}
		candidate.State = SourceStateAvailable
		if ahead != nil && kind == SourceKindRaw && set == nil && arcadeSet == nil && m3Set == nil {
			// Opening the file would only show that it opens, which the
			// start of the game does too.
			candidate.Fingerprint.SourceSize = info.Size()
			candidate.Fingerprint.ModifiedNS = info.ModTime().UnixNano()
			checked++
			emitProgress()
			found.add(found.slot(), candidate)
			return nil
		}
		open := func() []Candidate {
			return inspectCandidate(heldRoot.directory, root.ID, info, openFile, extensions, maximumZIPEntries, candidate, set, arcadeSet != nil, m3Set)
		}
		if ahead != nil {
			ahead.hand(found.slot(), open)
			return nil
		}
		checked++
		emitProgress()
		found.add(found.slot(), open()...)
		return nil
	})
	for err == nil && ahead != nil && ahead.waiting > 0 {
		var file openedFile
		if file, err = ahead.wait(); err == nil {
			settle(file)
			err = saver.save(ctx, found.list, checked, unrecognised)
		}
	}
	if err != nil {
		return found.list, checked, unrecognised, err
	}
	candidates := found.sorted()
	if root.System == protocol.ArcadePlatform {
		candidates = dropRepeatedArcadeGames(candidates)
	}
	if HoldsModel3(root.System) {
		standalone := make(map[string]struct{}, len(candidates))
		for _, c := range candidates {
			if c.System != protocol.Model3Platform || strings.Contains(c.RelativePath, "#") {
				continue
			}
			key := strings.ToLower(pathpkg.Join(pathpkg.Dir(c.RelativePath), strings.TrimSuffix(pathpkg.Base(c.RelativePath), pathpkg.Ext(c.RelativePath))))
			standalone[key] = struct{}{}
		}
		filtered := candidates[:0]
		for _, c := range candidates {
			if zipRel, cloneName, hasClone := strings.Cut(c.RelativePath, "#"); hasClone && c.System == protocol.Model3Platform {
				key := strings.ToLower(pathpkg.Join(pathpkg.Dir(zipRel), cloneName))
				if _, exists := standalone[key]; exists {
					continue
				}
			}
			filtered = append(filtered, c)
		}
		candidates = filtered
	}
	return candidates, checked, unrecognised, nil
}

// inspectCandidate opens a file and tells from what is in it whether it is a
// game, or which ones a merged Model 3 set adds. It may run beside others.
func inspectCandidate(directory *os.Root, libraryID string, info fs.FileInfo, openFile func(*os.Root, string) (scannerSourceFile, error),
	extensions map[string]struct{}, maximumZIPEntries int, candidate Candidate, set *mameneogeo.Set, arcade bool, m3Set *model3.Set) []Candidate {
	var found []Candidate
	relativePath := candidate.RelativePath
	source, openedInfo, err := openVerifiedCandidate(directory, relativePath, info, openFile)
	if err != nil {
		candidate.Fingerprint.SourceSize = info.Size()
		candidate.Fingerprint.ModifiedNS = info.ModTime().UnixNano()
		candidate.State = SourceStateInvalid
		candidate.Reason = sourceFailureReason(err)
	} else {
		candidate.Fingerprint.SourceSize = openedInfo.Size()
		candidate.Fingerprint.ModifiedNS = openedInfo.ModTime().UnixNano()
		if candidate.Kind == SourceKindZIP {
			classifyZIP(source, openedInfo.Size(), extensions, maximumZIPEntries, &candidate)
		} else if set != nil {
			classifyNeoGeoSet(source, openedInfo.Size(), set, &candidate)
		} else if arcade {
			// Missing ROMs are found at launch: another zip may hold them.
			if _, err := zip.NewReader(source, openedInfo.Size()); err != nil {
				invalidateZIP(&candidate, reasonZIPCorrupt)
			}
		} else if m3Set != nil {
			classifyModel3Set(source, openedInfo.Size(), &candidate)
			if candidate.State == SourceStateAvailable {
				for _, clone := range mergedModel3Clones(source, openedInfo.Size(), m3Set.Name) {
					cloneRelPath := relativePath + "#" + clone.Name
					found = append(found, Candidate{
						ID:           GameID(candidate.System, libraryID, cloneRelPath, clone.Title),
						Title:        clone.Title,
						RelativePath: cloneRelPath,
						System:       candidate.System,
						Kind:         SourceKindRaw,
						State:        SourceStateAvailable,
						Fingerprint: Fingerprint{
							SourceSize: openedInfo.Size(),
							ModifiedNS: openedInfo.ModTime().UnixNano(),
							ZIPMember:  clone.Name,
						},
					})
				}
			}
		}
		if err := source.Close(); err != nil && candidate.State == SourceStateAvailable {
			candidate.State = SourceStateInvalid
			candidate.Reason = reasonSourceUnreadable
		}
	}
	return append(found, candidate)
}

func isHiddenRelativePath(relativePath string) bool {
	return strings.HasPrefix(relativePath, ".") || strings.Contains(relativePath, "/.")
}

type skippedCompanions struct {
	paths map[string]struct{}
	infos []os.FileInfo
	// unread counts the sheets that could not be opened, whose tracks show
	// as games of their own.
	unread int
}

func (s skippedCompanions) contains(relativePath string, info os.FileInfo) bool {
	if _, ok := s.paths[relativePath]; ok {
		return true
	}
	if info == nil {
		return false
	}
	for _, skipped := range s.infos {
		if os.SameFile(skipped, info) {
			return true
		}
	}
	return false
}

func reuseUnchangedSource(previous map[string]sourceIndex, kind SourceKind, relativePath string, info fs.FileInfo, candidate *Candidate) bool {
	if previous == nil || candidate == nil || info == nil {
		return false
	}
	prev, ok := previous[relativePath]
	if !ok || prev.Kind != kind {
		return false
	}
	if readFailed(prev.Reason) {
		return false // It may read now: the disk or share may be back.
	}
	if prev.Fingerprint.SourceSize != info.Size() || prev.Fingerprint.ModifiedNS != info.ModTime().UnixNano() {
		return false
	}
	candidate.Fingerprint = prev.Fingerprint
	if prev.State == SourceStateMissing {
		candidate.State = SourceStateAvailable
		candidate.Reason = ""
		return true
	}
	candidate.State = prev.State
	candidate.Reason = prev.Reason
	return true
}

func companionSkipWalk(extensions map[string]struct{}) bool {
	if _, ok := extensions[".cue"]; ok {
		return false
	}
	_, ok := extensions[".gdi"]
	return !ok
}

func (s Scanner) collectSkippedCompanions(ctx context.Context, walk func(fs.FS, string, fs.WalkDirFunc) error, traversal *scannerTraversalFS, heldRoot *scannerRoot, leftOut func(string) bool, extensions map[string]struct{}, openers int) (skippedCompanions, error) {
	skipped := skippedCompanions{paths: make(map[string]struct{})}
	if companionSkipWalk(extensions) {
		return skipped, nil
	}
	var sheets []string
	err := walk(traversal, ".", func(fsPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if leftOut(fsPath) {
				return fs.SkipDir
			}
			return traversal.rememberDirectory(fsPath, entry)
		}
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if extension != ".cue" && extension != ".gdi" {
			return nil
		}
		if _, ok := extensions[extension]; !ok {
			return nil
		}
		relativePath, err := NormalizeRelativePath(fsPath)
		if err != nil {
			return nil
		}
		sheets = append(sheets, relativePath)
		return nil
	})
	if err != nil {
		return skipped, err
	}
	var found sync.Mutex
	err = eachAhead(ctx, openers, len(sheets), func(i int) {
		source, err := heldRoot.directory.Open(sheets[i])
		if err != nil {
			found.Lock()
			skipped.unread++
			found.Unlock()
			return
		}
		names := ReferencedMediaNames(pathpkg.Base(sheets[i]), source)
		_ = source.Close()
		for _, name := range names {
			companion, err := NormalizeRelativePath(pathpkg.Join(pathpkg.Dir(sheets[i]), name))
			if err != nil || ctx.Err() != nil {
				continue
			}
			info, err := heldRoot.directory.Lstat(companion)
			found.Lock()
			skipped.paths[companion] = struct{}{}
			if err == nil && info.Mode().IsRegular() {
				skipped.infos = append(skipped.infos, info)
			}
			found.Unlock()
		}
	})
	return skipped, err
}

func (r *scannerRoot) matchesConfiguredPath(path string) bool {
	configuredInfo, err := os.Lstat(path)
	if err != nil || configuredInfo.Mode()&fs.ModeSymlink != 0 || !configuredInfo.IsDir() || !os.SameFile(r.info, configuredInfo) {
		return false
	}
	openedInfo, err := r.directory.Stat(".")
	return err == nil && openedInfo.IsDir() && os.SameFile(r.info, openedInfo)
}

// answers reports whether the root can still be listed.
func (r *scannerRoot) answers() bool {
	folder, err := r.directory.Open(".")
	if err != nil {
		return false
	}
	defer folder.Close()
	_, err = folder.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}

func openVerifiedCandidate(root *os.Root, relativePath string, expected fs.FileInfo, openFile func(*os.Root, string) (scannerSourceFile, error)) (scannerSourceFile, fs.FileInfo, error) {
	directoryPath, base := pathpkg.Split(relativePath)
	directoryPath = strings.TrimSuffix(directoryPath, "/")
	if directoryPath == "" {
		directoryPath = "."
	}

	checkedDirectory, err := validateCandidateDirectory(root, directoryPath)
	if err != nil {
		return nil, nil, err
	}
	candidateRoot := root
	if directoryPath != "." {
		candidateRoot, err = root.OpenRoot(directoryPath)
		if err != nil {
			return nil, nil, err
		}
		defer candidateRoot.Close()
		openedDirectory, err := candidateRoot.Stat(".")
		if err != nil || !os.SameFile(checkedDirectory, openedDirectory) {
			return nil, nil, errors.Join(err, errors.New("candidate directory identity changed"))
		}
	}

	currentInfo, err := root.Lstat(relativePath)
	if err != nil || currentInfo.Mode()&fs.ModeSymlink != 0 || !currentInfo.Mode().IsRegular() || !os.SameFile(expected, currentInfo) {
		return nil, nil, errors.Join(err, errors.New("candidate identity changed before opening"))
	}
	source, err := openFile(candidateRoot, base)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (scannerSourceFile, fs.FileInfo, error) {
		_ = source.Close()
		return nil, nil, err
	}
	openedInfo, err := source.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(expected, openedInfo) {
		return fail(errors.Join(err, errors.New("candidate identity changed while opening")))
	}
	recheckedDirectory, err := validateCandidateDirectory(root, directoryPath)
	if err != nil || !os.SameFile(checkedDirectory, recheckedDirectory) {
		return fail(errors.Join(err, errors.New("candidate directory identity changed after opening")))
	}
	recheckedInfo, err := root.Lstat(relativePath)
	if err != nil || recheckedInfo.Mode()&fs.ModeSymlink != 0 || !recheckedInfo.Mode().IsRegular() || !os.SameFile(openedInfo, recheckedInfo) {
		return fail(errors.Join(err, errors.New("candidate identity changed after opening")))
	}
	return source, openedInfo, nil
}

func validateCandidateDirectory(root *os.Root, directoryPath string) (fs.FileInfo, error) {
	if directoryPath == "." {
		return root.Stat(".")
	}
	current := ""
	var info fs.FileInfo
	for _, component := range strings.Split(directoryPath, "/") {
		current = pathpkg.Join(current, component)
		var err error
		info, err = root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return nil, errors.New("candidate parent is not a real directory")
		}
	}
	return info, nil
}

func sourceFailureReason(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return reasonSourceDisappeared
	}
	return reasonSourceUnreadable
}

// whdloadExtension is the type of WHDLoad packages, Amiga games installed for
// a hard disk. A system that takes them takes a zip of the same files too.
const whdloadExtension = ".lha"

// maxWHDLoadZIPEntries bounds a zip of a WHDLoad game's files: the most that
// a zip without the Zip64 extension holds. CD games made into packages have
// many small files, Emerald Mines 50,467.
const maxWHDLoadZIPEntries = 1<<16 - 1

func classifyZIP(source io.ReaderAt, sourceSize int64, extensions map[string]struct{}, maximumEntries int, candidate *Candidate) {
	reader, err := zip.NewReader(source, sourceSize)
	if err != nil {
		invalidateZIP(candidate, zipFailureReason(err))
		return
	}

	candidate.Fingerprint.ZIPEntryCount = len(reader.File)
	if _, ok := extensions[whdloadExtension]; ok && len(reader.File) <= maxWHDLoadZIPEntries && slices.ContainsFunc(reader.File, func(f *zip.File) bool {
		return f.Flags&1 == 0 && strings.EqualFold(filepath.Ext(f.Name), ".slave")
	}) {
		// All its files are the game.
		candidate.Kind = SourceKindRaw
		candidate.Fingerprint.ZIPEntryCount = 0
		return
	}
	if len(reader.File) > maximumEntries {
		invalidateZIP(candidate, reasonZIPTooManyEntries)
		return
	}

	var selected *zip.File
	several, mixed := false, false
	for _, member := range reader.File {
		if member.Flags&1 != 0 {
			invalidateZIP(candidate, reasonZIPEncrypted)
			return
		}
		if member.FileInfo().IsDir() || strings.HasSuffix(member.Name, "/") {
			continue
		}
		extension := strings.ToLower(filepath.Ext(member.Name))
		if extension == ".zip" {
			invalidateZIP(candidate, reasonZIPNested)
			return
		}
		if _, ok := extensions[extension]; !ok {
			continue
		}
		if selected != nil {
			several = true
			mixed = mixed || !strings.EqualFold(extension, filepath.Ext(selected.Name))
			continue
		}
		selected = member
	}
	if several {
		var disks []*zip.File
		if !mixed {
			disks = ZIPDisks(reader.File, filepath.Ext(selected.Name))
		}
		if len(disks) == 0 {
			invalidateZIP(candidate, reasonZIPMultipleROMs)
			return
		}
		selected = disks[0]
	}
	if selected == nil {
		invalidateZIP(candidate, reasonZIPNoROM)
		return
	}
	if selected.UncompressedSize64 > math.MaxInt64 {
		invalidateZIP(candidate, reasonZIPCorrupt)
		return
	}
	candidate.Fingerprint.ZIPMember = selected.Name
	candidate.Fingerprint.ZIPSize = int64(selected.UncompressedSize64)
	candidate.Fingerprint.ZIPCRC32 = selected.CRC32
}

func invalidateZIP(candidate *Candidate, reason string) {
	candidate.State = SourceStateInvalid
	candidate.Reason = reason
}

// BIOSFolder is the folder in a library root that holds the system's BIOS
// files (the LAN games page puts uploads there). The scan skips it, so a
// BIOS is never listed as a broken game; the launcher's ROM finder still
// looks in it.
const BIOSFolder = "BIOS"

// foldersLeftOut tells which folders a scan of root does not enter, by their
// path below it: its BIOS folder, hidden folders, and the other games folders
// inside it.
func (s Scanner) foldersLeftOut(root Root) func(string) bool {
	inside := map[string]bool{}
	if s.Configured != nil {
		for _, other := range s.Configured() {
			if rel, err := filepath.Rel(root.Path, other.Path); err == nil && rel != "." && filepath.IsLocal(rel) {
				inside[filepath.ToSlash(rel)] = true
			}
		}
	}
	return func(fsPath string) bool {
		return IsBIOSFolder(fsPath) || inside[fsPath] || fsPath != "." && strings.HasPrefix(pathpkg.Base(fsPath), ".")
	}
}

// IsBIOSFolder reports whether fsPath, relative to a library root, is that
// root's BIOS folder (any letter case).
func IsBIOSFolder(fsPath string) bool {
	return strings.EqualFold(fsPath, BIOSFolder)
}
