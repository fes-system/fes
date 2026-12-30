package systems

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// A FolderPlan is what one games folder holding many systems holds: the
// folder each system's games are in, and how many files FES could not place.
type FolderPlan struct {
	Systems []PlannedFolder
	// Unplaced counts game files whose type more than one system reads,
	// outside every folder a system's name matched (a .bin or .zip at the
	// top, say).
	Unplaced int
	// Unknown counts the files outside every matched folder whose type no
	// system reads, papers and pictures that come with games left out.
	// LeftTypes lists the types of the unplaced and unknown files, the
	// commonest first, at most leftTypesLimit.
	Unknown   int
	LeftTypes []string
	// TimedOut is set when a folder stopped answering, or ctx ended, before
	// every folder was listed: the plan holds what was read by then.
	TimedOut bool
}

// A PlannedFolder is one system's games in a folder plan. Path is the
// folder whose name matched the system (Loose false), or the plan's root
// when the system's games sit there by a file type no other system reads.
type PlannedFolder struct {
	System    protocol.System
	Path      string
	RelPath   string
	GameCount int
	Loose     bool
}

// archiveExt are file types that hold another file; the type says nothing
// about the system.
var archiveExt = map[string]bool{".zip": true, ".7z": true}

// leftTypesLimit is how many file types FolderPlan.LeftTypes names.
const leftTypesLimit = 3

// companionExt are papers, pictures and lists kept beside games: never a
// game FES left out.
var companionExt = map[string]bool{
	"": true, ".txt": true, ".nfo": true, ".diz": true, ".pdf": true, ".htm": true, ".html": true, ".xml": true, ".dat": true,
	".json": true, ".url": true, ".ini": true, ".db": true, ".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".bmp": true,
}

// planWalkLimit bounds the entries PlanFolder reads in each matched folder
// and in the rest of the tree, so a huge share answers quickly; counts stop
// at maxCount.
const planWalkLimit = 20000

// PlanFolder sorts one games folder into systems, first by folder name (a
// system's folder aliases, as games-folder suggestions match them), then
// by file type: a file only one system reads belongs to that system (an
// archive never does). extensions
// lists each system's file types. Every folder that matches a system is one
// of its folders ("PSX" and "Sony PlayStation" both); a folder two systems
// match goes to the first in order. A folder named BIOS, hidden entries and
// links are skipped.
//
// When the systems' folders are inside a games folder of root (a drive with
// Games beside BIOS, Manuals and the like), only that games folder is looked
// through for files no folder name places.
//
// Each folder is listed once. Listing a big share takes as long as it
// takes, but once ctx ends, or one listing gives no answer for
// planStallLimit, no more are listed: the plan then covers what was read,
// and adding a whole root is ruled out. onFiles, when not nil, gets the
// number of files seen so far after each listing.
func PlanFolder(ctx context.Context, root string, order []protocol.System, extensions map[protocol.System][]string, maxCount int, onFiles func(int)) FolderPlan {
	var plan FolderPlan
	truncated := false
	fsys := &planFolders{ctx: ctx, readDir: planReadDir, stall: planStallLimit, onFiles: onFiles, listed: map[string][]os.DirEntry{}}
	root = filepath.Clean(strings.TrimSpace(root))
	if info, err := fsys.Stat(root); err != nil || !info.IsDir() {
		plan.TimedOut = fsys.timedOut
		return plan
	}
	if maxCount <= 0 {
		maxCount = defaultMaxSuggestedGameCount
	}
	owners := map[string][]protocol.System{}
	for _, sys := range order {
		for ext := range normalizeExtensions(extensions[sys]) {
			owners[ext] = append(owners[ext], sys)
		}
	}
	// Pass 1: the folders whose names match each system. A folder
	// counts when it holds that system's files or archives (a zipped
	// collection is still that system's games).
	folderOf := map[string]protocol.System{}
	collections := map[string]bool{}
	// A folder that is itself named for a system (NES, picked from inside
	// a collection) is that system's games folder.
	if sys, ok := folderNameSystem(filepath.Base(root), order); ok {
		folderOf[root] = sys
		plan.Systems = append(plan.Systems, PlannedFolder{System: sys, Path: root})
		order = nil // no folder below it is another system's
	}
	for _, sys := range order {
		for _, m := range matchSuggestedFolders(fsys, root, sys, nil, extensions[sys], maxCount) {
			if _, taken := folderOf[m.Path]; taken {
				continue
			}
			if m.GameCount <= 0 && !holdsArchive(fsys, m.Path) {
				continue
			}
			folderOf[m.Path] = sys
			plan.Systems = append(plan.Systems, PlannedFolder{System: sys, Path: m.Path, RelPath: m.RelPath})
			top, _, nested := strings.Cut(m.RelPath, "/")
			if !nested || !isCollectionFolder(top) {
				top = ""
			}
			collections[filepath.Join(root, top)] = true
		}
	}
	// Pass 2: every file once. Inside a matched folder it is that
	// system's game when the system reads its type or it is a zip (the
	// scanner reads zips for every system).
	// Outside, a type only one system reads is that system's loose game.
	// Hidden files and BIOS folders are not games here, but the scanner
	// reads them, so they still count against adding a whole root.
	type file struct {
		ext     string
		folder  string // "" outside every matched folder
		ignored bool
	}
	var files []file
	// Each matched folder is walked on its own, with its own budget, and
	// the rest of the tree with another, so one huge folder can't hide the
	// others' games. A walk that stops early only rules out adding a whole
	// root.
	seen := map[string]int{}
	var walk func(dir string, depth int, in string, ignored bool)
	walk = func(dir string, depth int, in string, ignored bool) {
		entries, err := fsys.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if seen[in] >= planWalkLimit {
				truncated = true
				return
			}
			seen[in]++
			name := e.Name()
			if name == "" || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			hidden := ignored || strings.HasPrefix(name, ".")
			path := filepath.Join(dir, name)
			if e.IsDir() {
				if depth >= 4 {
					truncated = true
					continue
				}
				if _, matched := folderOf[path]; matched {
					continue // walked on its own below
				}
				walk(path, depth+1, in, hidden || strings.EqualFold(name, "BIOS"))
				continue
			}
			if e.Type().IsRegular() {
				files = append(files, file{ext: strings.ToLower(filepath.Ext(name)), folder: in, ignored: hidden})
			}
		}
	}
	if _, named := folderOf[root]; !named {
		if len(collections) == 0 || collections[root] {
			walk(root, 0, "", false)
		} else {
			// The rest of root is not looked at, so adding all of it for
			// one system is ruled out.
			truncated = true
			for dir := range collections {
				walk(dir, 0, "", false)
			}
		}
	}
	for path := range folderOf {
		walk(path, 0, path, false)
	}
	reads := func(sys protocol.System, ext string) bool {
		for _, owner := range owners[ext] {
			if owner == sys {
				return true
			}
		}
		return false
	}
	inFolder, inSystem := map[string]int{}, map[protocol.System]int{}
	loose := map[protocol.System]int{}
	unplaced, unknown := 0, 0
	left := map[string]int{}
	for _, f := range files {
		if f.ignored {
			continue
		}
		switch systems := owners[f.ext]; {
		case f.folder != "":
			if sys := folderOf[f.folder]; f.ext == ".zip" || reads(sys, f.ext) {
				inFolder[f.folder]++
				inSystem[sys]++
			}
		case archiveExt[f.ext], len(systems) > 1:
			// A zip may hold any system's game, and a shared type names
			// no system: only a folder name places them.
			unplaced++
			left[f.ext]++
		case len(systems) == 1:
			loose[systems[0]]++
		case !companionExt[f.ext]:
			unknown++
			left[f.ext]++
		}
	}
	// A system's loose games are added by adding the whole root for it.
	// The scanner then reads every file under the root of that system's
	// types and every archive, so that is safe only when each such file is
	// this system's: none in another system's folder, hidden or of a type
	// other systems read too, no zip outside its own folder, and nothing
	// the walk did not reach.
	plan.TimedOut = fsys.timedOut
	safeRoot := func(sys protocol.System) bool {
		if truncated || fsys.timedOut {
			return false
		}
		for _, f := range files {
			if f.folder != "" && folderOf[f.folder] == sys {
				continue
			}
			if f.ext == ".zip" || reads(sys, f.ext) && (f.folder != "" || f.ignored || len(owners[f.ext]) > 1) {
				return false
			}
		}
		return true
	}
	for i := range plan.Systems {
		plan.Systems[i].GameCount = min(inFolder[plan.Systems[i].Path], maxCount)
	}
	for _, sys := range order {
		n := loose[sys]
		if n == 0 {
			continue
		}
		if !safeRoot(sys) {
			unplaced += n
			for _, f := range files {
				if f.folder == "" && !f.ignored && len(owners[f.ext]) == 1 && owners[f.ext][0] == sys && !archiveExt[f.ext] {
					left[f.ext]++
				}
			}
			continue
		}
		whole := PlannedFolder{System: sys, Path: root, GameCount: min(n+inSystem[sys], maxCount), Loose: true}
		plan.Systems = append(slices.DeleteFunc(plan.Systems, func(p PlannedFolder) bool { return p.System == sys }), whole)
	}
	kept := plan.Systems[:0]
	for _, p := range plan.Systems {
		if p.GameCount > 0 {
			kept = append(kept, p)
		}
	}
	plan.Systems = kept
	plan.Unplaced, plan.Unknown = unplaced, unknown
	for ext := range left {
		plan.LeftTypes = append(plan.LeftTypes, ext)
	}
	sort.Slice(plan.LeftTypes, func(i, j int) bool {
		a, b := plan.LeftTypes[i], plan.LeftTypes[j]
		if left[a] != left[b] {
			return left[a] > left[b]
		}
		return a < b
	})
	plan.LeftTypes = plan.LeftTypes[:min(len(plan.LeftTypes), leftTypesLimit)]
	sort.SliceStable(plan.Systems, func(i, j int) bool { return plan.Systems[i].GameCount > plan.Systems[j].GameCount })
	return plan
}

// A FileSorter tells whether FES could use a file from its name and folder
// alone, as PlanFolder sorts it.
type FileSorter struct {
	order  []protocol.System
	owners map[string]bool
}

// NewFileSorter sorts for the systems in order, with each one's file types.
func NewFileSorter(order []protocol.System, extensions map[protocol.System][]string) FileSorter {
	s := FileSorter{order: order, owners: map[string]bool{}}
	for _, sys := range order {
		for ext := range normalizeExtensions(extensions[sys]) {
			s.owners[ext] = true
		}
	}
	return s
}

// Names reports whether a folder called name is named for a system.
func (s FileSorter) Names(name string) bool {
	_, named := folderNameSystem(name, s.order)
	return named
}

// Named reports whether dir or a folder above it is named for a system.
func (s FileSorter) Named(dir string) bool {
	named := false
	for d := filepath.Clean(dir); !named && d != filepath.Dir(d); d = filepath.Dir(d) {
		named = s.Names(filepath.Base(d))
	}
	return named
}

// Usable returns a test for file names: true when a system reads the file's
// type, or for a zip when its folder or one above it is named for a system
// (a zip's own name says nothing about its system).
func (s FileSorter) Usable(named bool) func(name string) bool {
	return func(name string) bool {
		ext := strings.ToLower(filepath.Ext(name))
		if archiveExt[ext] {
			return named && ext == ".zip"
		}
		return s.owners[ext]
	}
}

// folderNameSystem is the first system in order with name as one of its
// folder aliases.
func folderNameSystem(name string, order []protocol.System) (protocol.System, bool) {
	for _, sys := range order {
		for _, alias := range SuggestedFolders(sys, nil) {
			segs, ok := parseSafeRelSegments(alias)
			if ok && len(segs) == 1 && sameFolder(name, segs[0]) {
				return sys, true
			}
		}
	}
	return "", false
}

// holdsArchive reports whether dir holds a zip, up to two levels down: the
// scanner reads a zip in any system's folder.
func holdsArchive(fsys folderReader, dir string) bool {
	found := false
	var look func(string, int)
	look = func(d string, depth int) {
		entries, err := fsys.ReadDir(d)
		if err != nil {
			return
		}
		for _, e := range entries {
			if found || strings.HasPrefix(e.Name(), ".") || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			if e.IsDir() && depth < 2 {
				look(filepath.Join(d, e.Name()), depth+1)
			} else if e.Type().IsRegular() && strings.EqualFold(filepath.Ext(e.Name()), ".zip") {
				found = true
			}
		}
	}
	look(dir, 0)
	return found
}

// planReadDir is os.ReadDir; a test swaps in a listing that stalls.
var planReadDir = os.ReadDir

// planStallLimit is how long one listing may give no answer before the plan
// takes the disk or share for gone. It is shorter than sharemount's own wait
// for a server (30 s), whose error would read as an empty folder.
var planStallLimit = 25 * time.Second

// planFolders reads each folder once and waits for one read no longer than
// stall. A share can stall a listing for a minute or more, so the read runs
// on its own goroutine: when it stalls or ctx ends, the plan goes on without
// it and the read finishes, or fails, by itself.
type planFolders struct {
	ctx      context.Context
	readDir  func(string) ([]os.DirEntry, error)
	stall    time.Duration
	onFiles  func(int)
	files    int
	listed   map[string][]os.DirEntry
	timedOut bool
}

func (p *planFolders) ReadDir(dir string) ([]os.DirEntry, error) {
	if entries, ok := p.listed[dir]; ok {
		return entries, nil
	}
	read := p.readDir
	entries, err := waitFor(p, func() ([]os.DirEntry, error) { return read(dir) })
	if err != nil {
		return nil, err
	}
	p.listed[dir] = entries
	for _, entry := range entries {
		if !entry.IsDir() {
			p.files++
		}
	}
	if p.onFiles != nil {
		p.onFiles(p.files)
	}
	return entries, nil
}

func (p *planFolders) Stat(path string) (os.FileInfo, error) {
	return waitFor(p, func() (os.FileInfo, error) { return os.Stat(path) })
}

var errPlanStalled = errors.New("the folder stopped answering")

func waitFor[T any](p *planFolders, read func() (T, error)) (T, error) {
	var zero T
	if err := p.ctx.Err(); err != nil || p.timedOut {
		p.timedOut = true
		return zero, errors.Join(err, errPlanStalled)
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		v, err := read()
		done <- result{v, err}
	}()
	stalled := time.NewTimer(p.stall)
	defer stalled.Stop()
	select {
	case r := <-done:
		return r.value, r.err
	case <-stalled.C:
		p.timedOut = true
		return zero, errPlanStalled
	case <-p.ctx.Done():
		p.timedOut = true
		return zero, p.ctx.Err()
	}
}
