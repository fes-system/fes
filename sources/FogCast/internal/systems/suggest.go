package systems

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

const defaultMaxSuggestedGameCount = 500

// FolderMatch describes an existing directory under a searched root matching a
// system's suggested folders, along with a bounded count of matching games.
type FolderMatch struct {
	Path      string
	RelPath   string
	GameCount int
}

// extraFolderAliases are the names people and collections give a system's
// folder. sameFolder ignores case, spaces, hyphens and a maker's name in
// front, so one spelling of each is enough. A name with a slash is a folder
// inside another.
var extraFolderAliases = map[protocol.System][]string{
	protocol.SystemMegaDrive:       {"Genesis", "MegaDrive", "MD", "Mega Drive Genesis"},
	protocol.SystemSNES:            {"SNES", "SFC", "Super Nintendo", "Super NES", "Super Famicom", "Super Nintendo Entertainment System"},
	protocol.SystemNES:             {"NES", "FC", "Famicom", "Nintendo Entertainment System"},
	protocol.SystemGameBoy:         {"GB", "GameBoy"},
	protocol.SystemGameBoyColor:    {"GBC", "Game Boy Color"},
	protocol.SystemGBA:             {"GBA", "Game Boy Advance"},
	protocol.N64Platform:           {"N64", "Nintendo 64"},
	protocol.NDSPlatform:           {"NDS", "Nintendo DS"},
	protocol.SystemSMS:             {"SMS", "MasterSystem", "Master System Mark III"},
	protocol.SystemGameGear:        {"GameGear", "GG"},
	protocol.MegaCDPlatform:        {"Sega CD", "Mega CD", "Mega CD Sega CD"},
	protocol.Sega32XPlatform:       {"32X", "S32X"},
	protocol.SystemPCE:             {"TGFX16", "PCE", "PC Engine", "TurboGrafx 16", "TG16", "PC Engine TurboGrafx 16"},
	protocol.PceCDPlatform:         {"PC Engine CD", "PCE CD", "TurboGrafx CD", "TGFX16 CD", "PC Engine CD TurboGrafx CD"},
	protocol.NeoGeoPlatform:        {"NeoGeo", "Neo Geo AES", "Neo Geo MVS"},
	protocol.DreamcastPlatform:     {"Dreamcast"},
	protocol.SystemAtari2600:       {"Atari2600", "A2600"},
	protocol.SystemAtari7800:       {"Atari7800", "A7800"},
	protocol.SystemColecoVision:    {"ColecoVision", "Coleco"},
	protocol.SystemSG1000:          {"SG-1000"},
	protocol.SystemAtariLynx:       {"AtariLynx", "Lynx"},
	protocol.SystemWonderSwan:      {"WonderSwan", "WS"},
	protocol.SystemWonderSwanColor: {"WonderSwan Color", "WSC"},
	protocol.SystemIntellivision:   {"Intellivision"},
	"ngp":                          {"Neo Geo Pocket", "NGP", "Neo Geo Pocket Color", "NGPC"},
	"psp":                          {"PSP", "PlayStation Portable"},
	"saturn":                       {"Saturn"},
	protocol.PsxPlatform:           {"PSX", "PlayStation", "PS1"},
	"arcade":                       {"Arcade", "_Arcade", "MAME"},
	"zx81":                         {"ZX81", "ZX80", "TS1000", "TS1500", "Timex/TS1000", "Timex/TS1500", "Sinclair/ZX81", "Sinclair/ZX80", "Sinclair/TS1000", "Sinclair/TS1500"},
	"spectrum":                     {"Spectrum", "ZX Spectrum", "Sinclair/Spectrum", "Sinclair/ZX Spectrum"},
	"atari-st":                     {"AtariST", "ST"},
	"c64":                          {"C64", "Commodore 64"},
	"amiga":                        {"Amiga", "Minimig"},
	"amiga-cd32":                   {"Amiga CD32", "CD32"},
	"pcxt":                         {"PCXT", "PC DOS", "MS-DOS", "DOS", "AO486"},
}

// noCoreFolders are the folder names of well-known systems that are too
// large for FES's boards, by label. Collections hold them beside the systems
// FES plays, and some of their file types (an .iso) are ones FES reads.
var noCoreFolders = map[string][]string{
	"PlayStation 2":    {"PS2", "PlayStation 2"},
	"PlayStation 3":    {"PS3", "PlayStation 3"},
	"PlayStation 4":    {"PS4", "PlayStation 4"},
	"PlayStation Vita": {"PSVita", "PS Vita", "PlayStation Vita"},
	"Nintendo 3DS":     {"3DS", "Nintendo 3DS"},
	"GameCube":         {"GameCube", "GC", "NGC"},
	"Wii":              {"Wii"},
	"Wii U":            {"Wii U"},
	"Switch":           {"Switch"},
	"Xbox":             {"Xbox", "Microsoft Xbox"},
	"Xbox 360":         {"Xbox 360", "Microsoft Xbox 360"},
}

// NoCoreSystem names the system a folder called name is for when it is a
// well-known one that FES has no core for, and is "" otherwise.
func NoCoreSystem(name string) string {
	for label, folders := range noCoreFolders {
		for _, folder := range folders {
			if sameFolder(name, folder) {
				return label
			}
		}
	}
	return ""
}

// makerPrefixes are the makers that collections put before a system's name
// ("Sony PlayStation", "Nintendo - Game Boy").
var makerPrefixes = []string{"nintendo", "sega", "sony", "atari", "commodore", "sinclair", "snk", "nec", "bandai", "mattel", "coleco"}

// folderKey is a folder name in lower case without spaces and the marks
// that spellings of one name differ in.
func folderKey(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '_', '.':
			return -1
		}
		return r
	}, strings.ToLower(name))
}

// sameFolder reports whether a folder called name is the one alias names.
func sameFolder(name, alias string) bool {
	key, want := folderKey(name), folderKey(alias)
	if key == "" || want == "" {
		return false
	}
	if key == want {
		return true
	}
	for _, maker := range makerPrefixes {
		if rest, ok := strings.CutPrefix(key, maker); ok && rest == want {
			return true
		}
	}
	return false
}

// collectionFolders are the folders that hold a folder for each system.
var collectionFolders = []string{"games", "roms"}

var defaultComputerFamilies = []protocol.System{"zx81", "spectrum", "atari-st", "c64", "amiga", "pcxt"}

// computerFamilyLabels names the computer families, which the platform table
// does not list (their cores load their own media).
var computerFamilyLabels = map[protocol.System]string{
	"zx81": "ZX81", "spectrum": "ZX Spectrum", "atari-st": "Atari ST", "c64": "Commodore 64", "amiga": "Amiga", "pcxt": "PC/XT",
}

// Label is a system's display name ("Atari ST" for atari-st, "Master System"
// for sms), or "" when the system is not known here.
func Label(id protocol.System) string {
	if row, ok := Lookup(id); ok && row.Label != "" {
		return row.Label
	}
	return computerFamilyLabels[id]
}

// ComputerFamilies returns the ordered default computer-family system IDs for
// games-folder suggestions.
func ComputerFamilies() []protocol.System {
	return append([]protocol.System(nil), defaultComputerFamilies...)
}

// SuggestionSystems returns the systems games-folder suggestions look for:
// the computer families first, then every other system in the table that
// reads game files, in table order, so a kit's consoles and MiSTer ports get
// suggestions too.
func SuggestionSystems() []protocol.System {
	out := ComputerFamilies()
	seen := make(map[protocol.System]struct{}, len(out))
	for _, id := range out {
		seen[id] = struct{}{}
	}
	for _, row := range table {
		if len(row.Extensions) == 0 {
			continue
		}
		if _, ok := seen[row.PlatformID]; ok {
			continue
		}
		seen[row.PlatformID] = struct{}{}
		out = append(out, row.PlatformID)
	}
	return out
}

// SuggestedFolders returns deduplicated folder names (case-insensitively)
// ordered with any primary FolderAlias from the system table first, followed
// by canonical MiSTer/FES aliases and caller-supplied catalog suggestions.
func SuggestedFolders(system protocol.System, extra []string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	if row, ok := Lookup(system); ok && row.FolderAlias != "" {
		add(row.FolderAlias)
	}
	for _, alias := range extraFolderAliases[system] {
		add(alias)
	}
	for _, s := range extra {
		add(s)
	}
	return out
}

// MatchExistingFolders inspects immediate subdirectories under rootDir and
// returns full paths whose names match SuggestedFolders(system, extra)
// case-insensitively. Missing or unreadable roots return nil.
func MatchExistingFolders(rootDir string, system protocol.System, extra []string) []string {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil
	}
	suggestions := SuggestedFolders(system, extra)
	if len(suggestions) == 0 {
		return nil
	}
	byLower := make(map[string]string, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if _, exists := byLower[lower]; !exists {
			byLower[lower] = filepath.Join(rootDir, e.Name())
		}
	}
	var matched []string
	for _, s := range suggestions {
		if path, ok := byLower[strings.ToLower(s)]; ok {
			matched = append(matched, path)
		}
	}
	return matched
}

// MatchSuggestedFolders inspects rootDir for existing immediate and nested
// directories (including MiSTer-style games/<folder> layouts and caller-supplied
// relative paths in extra) matching system case-insensitively, counting
// matching game files up to maxCount.
func MatchSuggestedFolders(rootDir string, system protocol.System, extra []string, extensions []string, maxCount int) []FolderMatch {
	return matchSuggestedFolders(listOnce{osFolders{}, map[string][]os.DirEntry{}}, rootDir, system, extra, extensions, maxCount)
}

// folderReader lists folders and looks up paths. PlanFolder passes one that
// reads each folder once and stops waiting when its time runs out;
// MatchSuggestedFolders reads the disk directly.
type folderReader interface {
	ReadDir(dir string) ([]os.DirEntry, error)
	Stat(path string) (os.FileInfo, error)
}

type osFolders struct{}

func (osFolders) ReadDir(dir string) ([]os.DirEntry, error) { return os.ReadDir(dir) }
func (osFolders) Stat(path string) (os.FileInfo, error)     { return os.Stat(path) }

// listOnce keeps the listings of one search: every alias looks through the
// same few folders.
type listOnce struct {
	folderReader
	listed map[string][]os.DirEntry
}

func (l listOnce) ReadDir(dir string) ([]os.DirEntry, error) {
	if entries, ok := l.listed[dir]; ok {
		return entries, nil
	}
	entries, err := l.folderReader.ReadDir(dir)
	if err == nil {
		l.listed[dir] = entries
	}
	return entries, err
}

func matchSuggestedFolders(fsys folderReader, rootDir string, system protocol.System, extra []string, extensions []string, maxCount int) []FolderMatch {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return nil
	}
	rootInfo, err := fsys.Stat(rootDir)
	if err != nil || !rootInfo.IsDir() {
		return nil
	}
	if maxCount <= 0 {
		maxCount = defaultMaxSuggestedGameCount
	}
	candidates := buildSuggestedRelCandidates(SuggestedFolders(system, extra))
	if len(candidates) == 0 {
		return nil
	}
	extSet := normalizeExtensions(extensions)

	var matches []FolderMatch
	var seenInfos []os.FileInfo
	seenPaths := make(map[string]struct{})
	for _, segments := range candidates {
		for _, found := range resolveRelDirs(fsys, rootDir, segments) {
			if _, dup := seenPaths[found.path]; dup {
				continue
			}
			if slices.ContainsFunc(seenInfos, func(prev os.FileInfo) bool { return os.SameFile(prev, found.info) }) {
				continue
			}
			seenPaths[found.path] = struct{}{}
			seenInfos = append(seenInfos, found.info)
			matches = append(matches, FolderMatch{
				Path:      found.path,
				RelPath:   found.rel,
				GameCount: countMatchingGames(fsys, found.path, extSet, maxCount, 0),
			})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].GameCount != matches[j].GameCount {
			return matches[i].GameCount > matches[j].GameCount
		}
		if len(matches[i].RelPath) != len(matches[j].RelPath) {
			return len(matches[i].RelPath) < len(matches[j].RelPath)
		}
		return matches[i].Path < matches[j].Path
	})
	return matches
}

func buildSuggestedRelCandidates(suggestions []string) [][]string {
	var out [][]string
	seen := make(map[string]struct{})
	add := func(segments []string) {
		key := strings.ToLower(strings.Join(segments, "/"))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, segments)
	}
	for _, raw := range suggestions {
		segs, ok := parseSafeRelSegments(raw)
		if !ok {
			continue
		}
		add(segs)
		if isCollectionFolder(segs[0]) {
			continue
		}
		for _, collection := range collectionFolders {
			add(append([]string{collection}, segs...))
		}
	}
	return out
}

func isCollectionFolder(name string) bool {
	return slices.ContainsFunc(collectionFolders, func(c string) bool { return strings.EqualFold(c, name) })
}

func parseSafeRelSegments(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\x00') {
		return nil, false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) {
		return nil, false
	}
	if len(s) >= 2 && s[1] == ':' {
		return nil, false
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, false
		}
		out = append(out, p)
	}
	return out, len(out) > 0
}

type relDir struct {
	path, rel string
	info      os.FileInfo
}

// resolveRelDirs lists the folders under rootDir that segments name, however
// they are spelled (sameFolder): both "Neo Geo" and "NeoGeo" when both are
// there. Links are not followed, and hidden folders don't count.
func resolveRelDirs(fsys folderReader, rootDir string, segments []string) []relDir {
	dirs := []relDir{{path: filepath.Clean(rootDir)}}
	for _, segment := range segments {
		var next []relDir
		for _, dir := range dirs {
			entries, err := fsys.ReadDir(dir.path)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.Type()&os.ModeSymlink == 0 && e.IsDir() && !strings.HasPrefix(e.Name(), ".") && sameFolder(e.Name(), segment) {
					next = append(next, relDir{path: filepath.Join(dir.path, e.Name()), rel: path.Join(dir.rel, e.Name())})
				}
			}
		}
		dirs = next
	}
	out := dirs[:0]
	for _, dir := range dirs {
		if info, err := fsys.Stat(dir.path); err == nil && info.IsDir() {
			dir.info = info
			out = append(out, dir)
		}
	}
	return out
}

func normalizeExtensions(extensions []string) map[string]struct{} {
	if len(extensions) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(extensions))
	for _, raw := range extensions {
		ext := strings.ToLower(strings.TrimSpace(raw))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		out[ext] = struct{}{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func countMatchingGames(fsys folderReader, dir string, extSet map[string]struct{}, maxCount, depth int) int {
	if maxCount <= 0 {
		return 0
	}
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, e := range entries {
		name := e.Name()
		if name == "" || strings.HasPrefix(name, ".") || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if e.IsDir() {
			if depth < 2 {
				count += countMatchingGames(fsys, filepath.Join(dir, name), extSet, maxCount-count, depth+1)
				if count >= maxCount {
					return maxCount
				}
			}
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		if len(extSet) > 0 {
			if _, ok := extSet[strings.ToLower(filepath.Ext(name))]; !ok {
				continue
			}
		}
		count++
		if count >= maxCount {
			return maxCount
		}
	}
	return count
}
