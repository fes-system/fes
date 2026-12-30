package systems

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// A MatchedFolder is one system's games folder in a place. The library scan
// reads everything below it, except the folders matched to be read on their
// own.
type MatchedFolder struct {
	System protocol.System `json:"system"`
	// Path is relative to the place; "" is the place itself.
	Path string `json:"path"`
	// Files counts the files in it that the system reads, and zips.
	Files int `json:"files"`
	// Loose folders are not named for the system: they hold files of a type
	// that only this system reads.
	Loose bool `json:"loose,omitempty"`
}

// A LeftFolder is a folder with files that FES could not match.
type LeftFolder struct {
	Path string `json:"path"`
	// System is set when the folder is named for a system that reads none
	// of its files (a PC Engine CD folder of .7z files).
	System protocol.System `json:"system,omitempty"`
	Files  int             `json:"files"`
	// Types are the commonest file types, at most leftTypesLimit.
	Types []string `json:"types"`
}

// A NoCoreFolder is a folder named for a system FES has no core for.
type NoCoreFolder struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// FolderMatches sorts a place's folders into systems.
type FolderMatches struct {
	Systems []MatchedFolder `json:"systems"`
	Left    []LeftFolder    `json:"left"`
	NoCore  []NoCoreFolder  `json:"no_core"`
}

// archiveExt are file types that hold another file; the type says nothing
// about the system.
var archiveExt = map[string]bool{".zip": true, ".7z": true}

// leftTypesLimit is how many file types a LeftFolder names.
const leftTypesLimit = 3

// companionExt are papers, pictures and lists kept beside games: never a
// game FES left out.
var companionExt = map[string]bool{
	"": true, ".txt": true, ".nfo": true, ".diz": true, ".pdf": true, ".htm": true, ".html": true, ".xml": true, ".dat": true,
	".json": true, ".url": true, ".ini": true, ".db": true, ".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".bmp": true,
}

// A FileSorter tells which system a file is for from its type and the names
// of the folders it is in.
type FileSorter struct {
	order  []protocol.System
	owners map[string][]protocol.System
	names  map[string]protocol.System // by folderKey of a folder name
	// parts are each system's names, the folderKey of each.
	parts map[protocol.System][]string
}

// NewFileSorter sorts for the systems in order, with each one's file types.
func NewFileSorter(order []protocol.System, extensions map[protocol.System][]string) FileSorter {
	s := FileSorter{order: order, owners: map[string][]protocol.System{}, names: map[string]protocol.System{}, parts: map[protocol.System][]string{}}
	for _, sys := range order {
		for ext := range normalizeExtensions(extensions[sys]) {
			s.owners[ext] = append(s.owners[ext], sys)
		}
		for _, alias := range SuggestedFolders(sys, nil) {
			// A longer one ("Timex/TS1000") has its last name as an alias too.
			if key := folderKey(alias); !strings.Contains(alias, "/") && s.names[key] == "" {
				s.names[key] = sys
				s.parts[sys] = append(s.parts[sys], key)
			}
		}
	}
	return s
}

// Names reports whether a folder called name is named for a system.
func (s FileSorter) Names(name string) bool {
	_, named := s.system(name)
	return named
}

// Named reports whether dir or a folder above it is named for a system.
func (s FileSorter) Named(dir string) bool {
	_, named := s.namedFor(dir)
	return named
}

// namedFor is the system that dir, or the nearest folder above it, is named
// for.
func (s FileSorter) namedFor(dir string) (protocol.System, bool) {
	for d := filepath.Clean(dir); d != filepath.Dir(d); d = filepath.Dir(d) {
		if sys, ok := s.system(filepath.Base(d)); ok {
			return sys, true
		}
	}
	return "", false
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
		return len(s.owners[ext]) > 0
	}
}

func (s FileSorter) reads(sys protocol.System, ext string) bool {
	return slices.Contains(s.owners[ext], sys)
}

// system is the system that a folder called name is named for: as sameFolder
// compares names, with words of a collection around it ("SNES ROMs"), or by
// several of the system's names ("Sega Genesis (Mega Drive)").
func (s FileSorter) system(name string) (protocol.System, bool) {
	key := folderKey(name)
	if sys, ok := s.named(key); ok {
		return sys, true
	}
	short := key
	for cut := true; cut; {
		cut = false
		for _, word := range setWords {
			if rest, ok := strings.CutSuffix(short, word); ok {
				short, cut = rest, true
			}
		}
	}
	if sys, ok := s.named(short); ok {
		return sys, true
	}
	for _, sys := range s.order {
		if madeOf(short, s.parts[sys], false) {
			return sys, true
		}
	}
	return "", false
}

// madeOf reports whether key is one of names, or several, with nothing but
// makers and setWords between them. held says that one came before key;
// initials of two letters say something only then.
func madeOf(key string, names []string, held bool) bool {
	if key == "" {
		return held
	}
	follows := func(words []string, shortest int, holds bool) bool {
		return slices.ContainsFunc(words, func(word string) bool {
			rest, ok := strings.CutPrefix(key, word)
			return ok && len(word) >= shortest && madeOf(rest, names, holds)
		})
	}
	shortest := 3
	if held {
		shortest = 1 // "Game Boy (GB)"
	}
	return follows(names, shortest, true) || follows(makerPrefixes, 1, held) || follows(setWords, 1, held)
}

func (s FileSorter) named(key string) (protocol.System, bool) {
	if sys, ok := s.names[key]; ok {
		return sys, true
	}
	for _, maker := range makerPrefixes {
		if rest, ok := strings.CutPrefix(key, maker); ok {
			if sys, ok := s.names[rest]; ok {
				return sys, true
			}
		}
	}
	return "", false
}

// Holds reports whether the folder at rel in the place, or one below it, has
// a file that sys reads or a zip.
func (s FileSorter) Holds(index FolderIndex, rel string, sys protocol.System) bool {
	if rel == "." {
		rel = ""
	}
	outer := &matchFolder{IndexedFolder: IndexedFolder{Path: rel}}
	return slices.ContainsFunc(index.Folders, func(folder IndexedFolder) bool {
		if !(&matchFolder{IndexedFolder: folder}).isIn(outer) {
			return false
		}
		for ext := range folder.Types {
			if ext == ".zip" || s.reads(sys, ext) {
				return true
			}
		}
		return false
	})
}

// matchFolder is a folder of the index while it is being matched.
type matchFolder struct {
	IndexedFolder
	parent *matchFolder
	below  []*matchFolder
	// all counts the files in it and below it by type.
	all map[string]int
	// left are the files in it that no system has yet.
	left map[string]int
	// system owns the folder and all in it, because of start's name. A loose
	// games folder has a start alone.
	system protocol.System
	start  *MatchedFolder
}

// MatchFolders sorts the folders of the place at root, as index lists them:
//
//   - A folder named for a system (one of its folder aliases, a maker's name
//     in front or not) is that system's, with everything below it. A folder
//     further down that is named for another system is that one's only when
//     its files say so: titles and initials below a system's folder often
//     equal another system's name.
//   - Elsewhere a file type that only one system reads names the system. The
//     folder is matched when the scan of it would read nothing else.
//
// What is left is reported by folder. An index that is not Complete gives
// only the folders matched by name.
func (s FileSorter) MatchFolders(root string, index FolderIndex) FolderMatches {
	matches := FolderMatches{Systems: []MatchedFolder{}, Left: []LeftFolder{}, NoCore: []NoCoreFolder{}}
	folders := make([]*matchFolder, 0, len(index.Folders))
	byPath := make(map[string]*matchFolder, len(index.Folders))
	for _, indexed := range index.Folders {
		folder := &matchFolder{IndexedFolder: indexed, all: map[string]int{}, left: maps.Clone(indexed.Types)}
		if indexed.Path != "" {
			up := path.Dir(indexed.Path)
			if up == "." {
				up = ""
			}
			if folder.parent = byPath[up]; folder.parent == nil {
				continue
			}
			folder.parent.below = append(folder.parent.below, folder)
		}
		byPath[indexed.Path] = folder
		folders = append(folders, folder)
		if indexed.NoCore != "" {
			matches.NoCore = append(matches.NoCore, NoCoreFolder{Path: indexed.Path, Name: indexed.NoCore})
		}
	}
	for _, folder := range slices.Backward(folders) {
		for ext, n := range folder.Types {
			folder.all[ext] += n
		}
		if folder.parent != nil {
			for ext, n := range folder.all {
				folder.parent.all[ext] += n
			}
		}
	}
	var starts []*matchFolder
	begin := func(folder *matchFolder, sys protocol.System, loose bool) {
		if !loose {
			folder.system = sys
		}
		folder.start = &MatchedFolder{System: sys, Path: folder.Path, Loose: loose}
		starts = append(starts, folder)
	}
	for _, folder := range folders {
		var named protocol.System
		if folder.parent == nil {
			named, _ = s.namedFor(root)
		} else {
			folder.system, folder.start = folder.parent.system, folder.parent.start
			named, _ = s.system(path.Base(folder.Path))
		}
		if named != "" && named != folder.system && s.holds(folder, named) {
			begin(folder, named, false)
		}
	}
	if index.Complete {
		s.matchLoose(folders, begin)
	}
	for _, folder := range folders {
		if folder.system == "" {
			continue
		}
		for ext, n := range folder.Types {
			if ext == ".zip" || s.reads(folder.system, ext) {
				folder.start.Files += n
			}
		}
	}
	for _, folder := range starts {
		if folder.start.Files > 0 {
			matches.Systems = append(matches.Systems, *folder.start)
		}
	}
	matches.Left = s.leftFolders(folders)
	sort.SliceStable(matches.Systems, func(i, j int) bool { return matches.Systems[i].Path < matches.Systems[j].Path })
	return matches
}

// holds reports whether folder, named for sys, holds games of sys.
func (s FileSorter) holds(folder *matchFolder, sys protocol.System) bool {
	outer := folder.system
	zips := folder.all[".zip"] > 0
	own := false
	for ext := range folder.all {
		if !archiveExt[ext] && s.reads(sys, ext) && (outer == "" || !s.reads(outer, ext)) {
			own = true
		}
	}
	if outer == "" {
		return own || zips
	}
	// Directly in the other system's folder, a full name is enough for zips
	// (Arcade/Neo Geo); a short one is as likely a country or a publisher.
	return own || zips && folder.parent.start.Path == folder.parent.Path && len(folderKey(path.Base(folder.Path))) > 3
}

// matchLoose finds games folders for the files outside every system's
// folder whose type only one system reads, the system with most files first.
// It takes the files it places out of left.
//
// A scan leaves out a games folder inside the one it reads, so two loose
// folders are never put one in the other when that would hide a file.
func (s FileSorter) matchLoose(folders []*matchFolder, begin func(*matchFolder, protocol.System, bool)) {
	loose := map[protocol.System]int{}
	// free counts the files below each folder outside the systems' folders.
	free := map[*matchFolder]map[string]int{}
	for _, folder := range slices.Backward(folders) {
		if folder.system != "" {
			continue
		}
		for ext, n := range folder.Types {
			addType(free, folder, ext, n)
			if owners := s.owners[ext]; len(owners) == 1 && !archiveExt[ext] {
				loose[owners[0]] += n
			}
		}
		for ext, n := range free[folder] {
			if folder.parent != nil {
				addType(free, folder.parent, ext, n)
			}
		}
	}
	var starts []*matchFolder
	games := func(folder *matchFolder, sys protocol.System) int {
		n := 0
		for ext, files := range free[folder] {
			if s.reads(sys, ext) {
				n += files
			}
		}
		return n
	}
	fits := func(folder *matchFolder, sys protocol.System) bool {
		for ext := range free[folder] {
			// The scan would open every zip as this system's.
			if ext == ".zip" || s.reads(sys, ext) && len(s.owners[ext]) > 1 {
				return false
			}
		}
		return !slices.ContainsFunc(starts, func(start *matchFolder) bool {
			return start.isIn(folder) && games(start, sys) > 0 || folder.isIn(start) && games(folder, start.start.System) > 0
		})
	}
	var match func(folder *matchFolder, sys protocol.System)
	match = func(folder *matchFolder, sys protocol.System) {
		direct := 0
		for ext, n := range folder.Types {
			if s.reads(sys, ext) {
				direct += n
			}
		}
		var with []*matchFolder
		for _, below := range folder.below {
			if below.system == "" && games(below, sys) > 0 {
				with = append(with, below)
			}
		}
		if (direct > 0 || len(with) > 1) && fits(folder, sys) {
			begin(folder, sys, true)
			folder.start.Files = games(folder, sys)
			starts = append(starts, folder)
			for _, f := range folders {
				if f.system == "" && f.isIn(folder) {
					maps.DeleteFunc(f.left, func(ext string, _ int) bool { return s.reads(sys, ext) })
				}
			}
			return
		}
		for _, below := range with {
			match(below, sys)
		}
	}
	systems := make([]protocol.System, 0, len(loose))
	for _, sys := range s.order {
		if loose[sys] > 0 {
			systems = append(systems, sys)
		}
	}
	sort.SliceStable(systems, func(i, j int) bool { return loose[systems[i]] > loose[systems[j]] })
	if len(folders) > 0 && folders[0].system == "" {
		for _, sys := range systems {
			match(folders[0], sys)
		}
	}
}

func addType(to map[*matchFolder]map[string]int, folder *matchFolder, ext string, n int) {
	if to[folder] == nil {
		to[folder] = map[string]int{}
	}
	to[folder][ext] += n
}

// isIn reports whether folder is outer or below it.
func (folder *matchFolder) isIn(outer *matchFolder) bool {
	return outer.Path == "" || folder.Path == outer.Path || strings.HasPrefix(folder.Path, outer.Path+"/")
}

// leftFolders reports the files no system reads, papers and pictures left
// out, each under the highest folder that has no system's folder in it.
func (s FileSorter) leftFolders(folders []*matchFolder) []LeftFolder {
	matched := map[*matchFolder]bool{} // It is, or holds, a system's folder.
	for _, folder := range folders {
		if folder.start != nil && folder.start.Path == folder.Path {
			for f := folder; f != nil && !matched[f]; f = f.parent {
				matched[f] = true
			}
		}
	}
	types := map[*matchFolder]map[string]int{}
	for _, folder := range folders {
		if folder.system != "" {
			continue
		}
		at := folder
		for at.parent != nil && at.parent.parent != nil && !matched[at.parent] && !isCollectionFolder(at.parent.Path) {
			at = at.parent
		}
		for ext, n := range folder.left {
			if !companionExt[ext] {
				addType(types, at, ext, n)
			}
		}
	}
	left := []LeftFolder{}
	for _, folder := range folders {
		counts := types[folder]
		if len(counts) == 0 {
			continue
		}
		row := LeftFolder{Path: folder.Path}
		for ext, n := range counts {
			row.Files += n
			row.Types = append(row.Types, ext)
		}
		if folder.Path != "" {
			row.System, _ = s.system(path.Base(folder.Path))
		}
		sort.Slice(row.Types, func(i, j int) bool {
			a, b := row.Types[i], row.Types[j]
			if counts[a] != counts[b] {
				return counts[a] > counts[b]
			}
			return a < b
		})
		row.Types = row.Types[:min(len(row.Types), leftTypesLimit)]
		left = append(left, row)
	}
	sort.SliceStable(left, func(i, j int) bool { return left[i].Files > left[j].Files })
	return left
}
